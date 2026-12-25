using System.Collections.Concurrent;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Codec.Df1;
using Uic.Domain;
using Uic.Driver;
using Uic.Transport;

namespace Uic.Driver.Df1;

/// <summary>
/// Allen-Bradley DF1 全双工主站驱动，Snet <c>IDaq</c> 形态。
///
/// 链路层是「发命令帧 → 等 <c>DLE ACK</c>（NAK 重发）→ 等回包帧 → 回 <c>DLE ACK</c>」，
/// 与半双工轮询完全不同，见《设计》§2。应用层只实现 <c>0F/A2</c> 读与 <c>0F/AA</a> 写。
///
/// 数据区全小端（p.7-39/p.13-17）：字内低字节先、字序低字先。驱动**固定**按
/// <see cref="DataFormat.DCBA"/> 整段反转解码，忽略点位的 <c>byteOrder</c>——DF1 只有一种
/// 线上布局，让点位随便设字节序只会把「对的值」读成「错的值」，与 MC 处理多编码的方式同策略。
///
/// 明确不支持（本版，配置校验或运行期点名拒绝，不静默降级）：半双工、PLC-2 无保护读写、
/// PLC-5 word range / 逻辑 ASCII 地址、PCCC CIF、符号寻址、<c>0F/A7</c>/<c>AF</c>、typed
/// read/write、read-modify-write 命令、<c>06/*</c> 诊断、位文件 <c>.EN/.DN/.TT</c> 位号、
/// <c>S</c>/<c>R</c>/<c>ST</c>/<c>A</c>/<c>BCD</c> 文件与 <c>I:</c>/<c>O:</c> 槽位。
/// </summary>
public sealed class Df1Daq : DaqAbstract<Df1Daq, Df1Basics>
{
    // 数据区全小端，固定整段反转；忽略点位/设备的 byteOrder（见类注释）。
    private const DataFormat WireOrder = DataFormat.DCBA;

    private readonly Df1Basics _basics;
    private IByteStream? _stream;
    private Df1SerialBusLease? _bus;
    private bool _connected;

    public Df1Daq() : this(new Df1Basics()) { }

    public Df1Daq(Df1Basics basics)
    {
        _basics = basics ?? new Df1Basics();
    }

    private string Protocol => _basics.Protocol;

    private long _roundTrips;

    public long RoundTrips => Interlocked.Read(ref _roundTrips);

    // ── 连接 ────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        try
        {
            await EnsureSessionAsync(token).ConfigureAwait(false);

            // 探活读 1 个字：只探读不探写（写会改动产线设备状态）。读一个点即确认
            // 分帧 + 端码 + 值解码整条路径都通。
            var probe = Df1Commands.BuildRead(
                _basics.Station, _basics.Source, 0, _basics.Probe, 2, protocol: Protocol);
            await TransactAsync(probe, token).ConfigureAwait(false);
            _connected = true;
            return SnetData.OperateResult.CreateSuccessResult("on");
        }
        catch (OperationCanceledException) when (token.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception ex)
        {
            _connected = false;
            await CloseStreamAsync().ConfigureAwait(false);
            return SnetData.OperateResult.CreateFailureResult(ex.Message);
        }
    }

    public override async Task<SnetData.OperateResult> OffAsync(
        bool hardClose = false, CancellationToken token = default)
    {
        _connected = false;
        await CloseStreamAsync().ConfigureAwait(false);
        return SnetData.OperateResult.CreateSuccessResult("off");
    }

    public override Task<SnetData.OperateResult> GetStatusAsync(CancellationToken token = default)
        => Task.FromResult(_connected
            ? SnetData.OperateResult.CreateSuccessResult("connected")
            : SnetData.OperateResult.CreateFailureResult("disconnected"));

    // ── 读 ──────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> ReadAsync(
        SnetData.Address address, CancellationToken token = default)
    {
        var points = CollectPoints(address);
        if (points.Count == 0)
            return SnetData.OperateResult.CreateSuccessResult(
                "ok", new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal));

        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);

        // 逐点先分类：把「表外文件类型、bool 缺 /bit」这类配置错在发帧前拦下，逐点标坏，
        // 不连累同窗好点。地址语法由 Df1Address.Parse 负责，这里只判访问形态。
        var classified = new List<(PointRef Point, Df1Access Access)>(points.Count);
        foreach (var point in points)
        {
            var access = Classify(point);
            if (access.Kind == Df1AccessKind.Bad)
            {
                result[point.Id] = Bad(point.Id, QualityType.DataTypeError, access.Reason!);
                continue;
            }

            // 一个点自己就超过单帧读上限：切不了窗，点名拒绝并把上限写进消息。
            if (access.ByteCount > _basics.MaxReadBytes)
            {
                result[point.Id] = Bad(point.Id, QualityType.DataTypeError,
                    $"{point.AddressName}: {access.ByteCount} bytes exceed the {Protocol} " +
                    $"single-request read limit ({_basics.MaxReadBytes})");
                continue;
            }

            classified.Add((point, access));
        }

        var windows = BuildReadWindows(classified.ToArray());
        var linkFailures = 0;
        string? linkError = null;

        if (windows.Count > 0)
        {
            try
            {
                await EnsureSessionAsync(token).ConfigureAwait(false);
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (Exception ex)
            {
                return SnetData.OperateResult.CreateFailureResult(ex.Message);
            }
        }

        foreach (var window in windows)
        {
            try
            {
                var data = await ReadWindowAsync(window, token).ConfigureAwait(false);
                foreach (var (point, access) in window.Points)
                {
                    var sample = DecodePoint(point, access, window, data);
                    result[sample.PointId] = ToAddressValue(sample);
                }
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (DriverException ex) when (ex.Kind is ErrorKind.Timeout or ErrorKind.Connection)
            {
                // 链路级失败：主动拆流，保证下一次读一定重建会话。
                linkFailures++;
                linkError ??= ex.Message;
                await CloseStreamAsync().ConfigureAwait(false);
                foreach (var (point, _) in window.Points)
                    result[point.Id] = Bad(point.Id, QualityMap.From(ex.Kind), ex.Message);
            }
            catch (DriverException ex)
            {
                // 点级失败（地址越窗、端码 → Address/Protocol/Unsupported 等）：逐点落质量。
                foreach (var (point, _) in window.Points)
                    result[point.Id] = Bad(point.Id, QualityMap.From(ex.Kind), ex.Message);
            }
            catch (Exception ex)
            {
                foreach (var (point, _) in window.Points)
                    result[point.Id] = Bad(point.Id, QualityType.Exception, ex.Message);
            }
        }

        if (windows.Count > 0 && linkFailures == windows.Count)
            return SnetData.OperateResult.CreateFailureResult(linkError ?? "read failed");

        return SnetData.OperateResult.CreateSuccessResult("ok", result);
    }

    // ── 写 ──────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> WriteAsync(
        ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)> values,
        CancellationToken token = default)
    {
        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);

        foreach (var kvp in values)
        {
            var name = kvp.Key;
            try
            {
                if (kvp.Value.value is not PointWrite write)
                    throw new DriverException(ErrorKind.Internal, Protocol, "write",
                        "write value carries no point metadata");

                var point = write.Point with { Id = name };
                var value = DaqSession.ToDataValue(write.Value, point.DataType)
                            ?? throw new DriverException(ErrorKind.Internal, Protocol, "write",
                                "write value is empty");

                var access = Classify(point);
                if (access.Kind == Df1AccessKind.Bad)
                {
                    result[name] = Bad(name, QualityType.DataTypeError, access.Reason!);
                    continue;
                }

                if (access.ByteCount > _basics.MaxWriteBytes)
                {
                    result[name] = Bad(name, QualityType.DataTypeError,
                        $"{point.AddressName}: {access.ByteCount} bytes exceed the {Protocol} " +
                        $"single-request write limit ({_basics.MaxWriteBytes})");
                    continue;
                }

                await EnsureSessionAsync(token).ConfigureAwait(false);
                await WriteOneAsync(point, access, value, token).ConfigureAwait(false);

                result[name] = new SnetData.AddressValue(QualityType.Normal, value, null, null)
                {
                    AddressName = name,
                };
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (DriverException ex)
            {
                if (ex.Kind is ErrorKind.Timeout or ErrorKind.Connection)
                    await CloseStreamAsync().ConfigureAwait(false);

                result[name] = Bad(name, QualityMap.From(ex.Kind), ex.Message);
            }
            catch (Exception ex)
            {
                result[name] = Bad(name, QualityType.Exception, ex.Message);
            }
        }

        return SnetData.OperateResult.CreateSuccessResult("ok", result);
    }

    public override Task<SnetData.OperateResult> SubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult($"{Protocol} 不支持订阅（轮询采集）"));

    public override Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ok"));

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult($"{Protocol} 无底层对象", null));

    // ── 点位分类 ────────────────────────────────────────────────────────

    private enum Df1AccessKind { Bit, Word, Bad }

    /// <summary>访问形态：位点（读整字后本地取位）或字点；坏点只带原因。</summary>
    private readonly record struct Df1Access(Df1AccessKind Kind, int ByteCount, string? Reason)
    {
        public static Df1Access Ok(Df1AccessKind kind, int byteCount) => new(kind, byteCount, null);
        public static Df1Access Invalid(string reason) => new(Df1AccessKind.Bad, 0, reason);
    }

    /// <summary>
    /// 解析地址并判定访问形态。规则：
    /// <list type="bullet">
    /// <item><c>/bit</c>（N/B 字里的某一位）：必须 bool，读整字后本地取位，写走读-改-写；</item>
    /// <item>其它：按点位类型读写整字/元素，字节数 = 点位字节长（至少 2）。</item>
    /// </list>
    /// bool 不带 <c>/bit</c> 直接拒绝——DF1 的位访问一律走 <c>/bit</c>，没有「整个字当 bool」。
    /// </summary>
    private Df1Access Classify(PointRef point)
    {
        Df1Address address;
        try
        {
            address = Df1Address.Parse(point.AddressName, Protocol);
        }
        catch (DriverException ex)
        {
            return Df1Access.Invalid(ex.Message);
        }

        if (address.Bit >= 0)
        {
            if (point.DataType != DataType.Bool)
                return Df1Access.Invalid(
                    $"{point.AddressName}: bit access (/bit) requires bool, got {point.DataType}");
            return Df1Access.Ok(Df1AccessKind.Bit, 2);
        }

        if (point.DataType == DataType.Bool)
            return Df1Access.Invalid(
                $"{point.AddressName}: bool requires a /bit suffix (e.g. {point.AddressName}/3) " +
                "or use a bit file B<n>:<e>/<bit>");

        var bytes = Math.Max(2, point.ByteLength);
        if (bytes % 2 != 0)
            return Df1Access.Invalid(
                $"{point.AddressName}: {point.DataType} needs {bytes} bytes, not word-aligned");
        return Df1Access.Ok(Df1AccessKind.Word, bytes);
    }

    // ── 读窗口 ──────────────────────────────────────────────────────────

    /// <summary>一窗点位：同文件号 + 同文件类型、首尾相接；<see cref="StartWord"/> 用于切片。</summary>
    private sealed record Df1Window(
        (PointRef Point, Df1Access Access)[] Points, int FileNumber, Df1FileKind Kind,
        int StartWord, int ByteCount);

    /// <summary>
    /// 按文件号 + 文件类型拆读窗口：窗口内所有点共享一条 <c>0F/A2</c> 命令，按字偏移首尾相接、
    /// 不超 <see cref="Df1Basics.MaxReadBytes"/> 切窗；有空洞就另起一窗。位点与字点分开。
    /// </summary>
    private List<Df1Window> BuildReadWindows((PointRef Point, Df1Access Access)[] points)
    {
        var windows = new List<Df1Window>();

        var bitPoints = points
            .Where(p => p.Access.Kind == Df1AccessKind.Bit)
            .Select(p => (Point: p.Point, Word: WordOf(p.Point), Access: p.Access))
            .OrderBy(p => p.Word)
            .ThenBy(p => p.Point.Id, StringComparer.Ordinal)
            .ToArray();
        var wordPoints = points
            .Where(p => p.Access.Kind == Df1AccessKind.Word)
            .Select(p => (Point: p.Point, Word: WordOf(p.Point), Access: p.Access))
            .OrderBy(p => p.Word)
            .ThenBy(p => p.Point.Id, StringComparer.Ordinal)
            .ToArray();

        AppendWindows(windows, bitPoints, isBit: true);
        AppendWindows(windows, wordPoints, isBit: false);

        return windows;
    }

    private void AppendWindows(
        List<Df1Window> windows,
        (PointRef Point, int Word, Df1Access Access)[] ordered, bool isBit)
    {
        var limit = _basics.MaxReadBytes;
        var i = 0;

        while (i < ordered.Length)
        {
            var start = ordered[i];
            var startWord = start.Word;
            var used = 0;
            var j = i;

            while (j < ordered.Length)
            {
                // `used` 是字节、`Word` 是字：窗口内所有点都按整字，字节数必为偶数。
                if (ordered[j].Word != startWord + used / 2) break;   // 非首尾相接
                var span = Math.Max(2, ordered[j].Access.ByteCount);
                if (used + span > limit) break;                       // 超上限
                used += span;
                j++;
            }

            var slice = ordered[i..j];
            windows.Add(new Df1Window(
                slice.Select(s => (s.Point, s.Access)).ToArray(),
                FileNumberOf(slice[0].Point), KindOf(slice[0].Point),
                startWord, used));

            i = j;
        }
    }

    private async Task<byte[]> ReadWindowAsync(Df1Window window, CancellationToken token)
    {
        var start = window.StartWord;
        var wordsPerElement = WordsPerElement(KindOf(window.Points[0].Point));
        var startAddress = new Df1Address
        {
            Letter = LetterOf(window.Points[0].Point),
            FileNumber = window.FileNumber,
            Kind = window.Kind,
            Element = start / wordsPerElement,
            SubElement = start % wordsPerElement,
        };

        var frame = Df1Commands.BuildRead(
            _basics.Station, _basics.Source, Transaction(start, window.ByteCount),
            startAddress, window.ByteCount, protocol: Protocol);

        var response = await TransactAsync(frame, token).ConfigureAwait(false);
        return Df1Commands.ParseRead(response, Transaction(start, window.ByteCount),
            window.ByteCount, protocol: Protocol);
    }

    /// <summary>把一个点的窗口切片解成 <see cref="RawSample"/>；切片越界按逐点坏值处理。</summary>
    private RawSample DecodePoint(
        PointRef point, Df1Access access, Df1Window window, byte[] data)
    {
        try
        {
            if (access.Kind == Df1AccessKind.Bit)
            {
                // 位点：窗口起点算字节偏移，读整字后本地取位（DF1 位访问即 /bit）。
                var byteStart = (WordOf(point) - window.StartWord) * 2;
                if (byteStart + 2 > data.Length)
                    throw new DriverException(ErrorKind.Protocol, Protocol, "read",
                        $"{point.AddressName} falls outside the window data");

                var word = (ushort)(data[byteStart] | (data[byteStart + 1] << 8));
                var bit = BitOf(point);
                var on = ((word >> bit) & 1) != 0;
                return new RawSample(point.Id, DataValue.Boolean(on), QualityType.Normal, null);
            }

            var start = (WordOf(point) - window.StartWord) * 2;
            var count = access.ByteCount;
            if (start + count > data.Length)
                throw new DriverException(ErrorKind.Protocol, Protocol, "read",
                    $"{point.AddressName} falls outside the window data");

            var slice = data[start..(start + count)].ToArray();
            var value = ValueCodec.Decode(slice, point.DataType, WireOrder, point.Elements);
            return new RawSample(point.Id, value, QualityType.Normal, null);
        }
        catch (Exception ex)
        {
            return new RawSample(point.Id, null, QualityType.DataTypeError, null, ex.Message);
        }
    }

    // ── 写单帧 ──────────────────────────────────────────────────────────

    private async Task WriteOneAsync(PointRef point, Df1Access access, DataValue value, CancellationToken token)
    {
        var address = Df1Address.Parse(point.AddressName, Protocol);
        var transaction = Transaction(address.WordOffset, access.ByteCount);

        if (access.Kind == Df1AccessKind.Bit)
        {
            await WriteBitAsync(point, address, value, transaction, token).ConfigureAwait(false);
            return;
        }

        // 字点：编码成线上小端（ValueCodec 按 DCBA 整段反转 → 低字节先）→ 单帧写。
        var bytes = ValueCodec.Encode(value, point.DataType, WireOrder, Math.Max(1, point.Length));
        var frame = Df1Commands.BuildWrite(
            _basics.Station, _basics.Source, transaction, address, bytes, protocol: Protocol);
        var response = await TransactAsync(frame, token).ConfigureAwait(false);
        Df1Commands.ParseWrite(response, transaction, protocol: Protocol);
    }

    /// <summary>
    /// 写 N/B 字里的某个 bit：读-改-写。非原子——读与写之间设备侧可能改同字其它位；
    /// 单设备串行采集下窗口内不会有第二个 DF1 写并发，风险可控，见《设计》§3.4。
    /// </summary>
    private async Task WriteBitAsync(
        PointRef point, Df1Address address, DataValue value, ushort transaction, CancellationToken token)
    {
        var bit = address.Bit;
        var on = value.Bool ?? throw new DriverException(ErrorKind.Internal, Protocol, "write",
            $"{point.AddressName}: bit write value is not boolean");

        var readFrame = Df1Commands.BuildRead(
            _basics.Station, _basics.Source, transaction, address, 2, protocol: Protocol);
        var readResponse = await TransactAsync(readFrame, token).ConfigureAwait(false);
        var wordBytes = Df1Commands.ParseRead(readResponse, transaction, 2, protocol: Protocol);
        var word = (ushort)(wordBytes[0] | (wordBytes[1] << 8));

        var next = on
            ? (ushort)(word | (1 << bit))
            : (ushort)(word & ~(1 << bit));

        var payload = new[] { (byte)(next & 0xFF), (byte)(next >> 8) };
        var writeFrame = Df1Commands.BuildWrite(
            _basics.Station, _basics.Source, transaction, address, payload, protocol: Protocol);
        var writeResponse = await TransactAsync(writeFrame, token).ConfigureAwait(false);
        Df1Commands.ParseWrite(writeResponse, transaction, protocol: Protocol);
    }

    // ── 会话与分帧 ──────────────────────────────────────────────────────

    private async Task EnsureSessionAsync(CancellationToken token)
    {
        if (_stream is { IsOpen: true }) return;

        await CloseStreamAsync().ConfigureAwait(false);

        if (_basics.SerialPort is null)
        {
            _stream = await ByteStreams.OpenAsync(_basics.ToChannel(), token).ConfigureAwait(false);
            return;
        }

        var lease = await Df1SerialBusTable.AcquireAsync(_basics.ToChannel()).ConfigureAwait(false);
        _bus = lease;
        _stream = lease.Stream;
    }

    /// <summary>
    /// 发一帧收一帧（全双工链路层，p.4-11）：
    /// <code>命令帧 → 等 DLE ACK（NAK 重发）→ 等回包帧 → 回 DLE ACK</code>。
    /// NAK 或等 ACK / 等回包超时都重发，上限 <see cref="Df1Basics.Retries"/>；仍失败按
    /// <see cref="ErrorKind.Timeout"/> 抛。回包到达后必须回 ACK，否则从站认为没送达。
    /// </summary>
    private async Task<byte[]> TransactAsync(byte[] request, CancellationToken ct)
    {
        var lease = _bus;
        if (lease is null)
            return await ExchangeAsync(_stream, request, ct).ConfigureAwait(false);

        // 串口（全双工从站也常挂在 RS-232/485 上）：整条总线串行化，帧间留静默。
        await lease.Mutex.WaitAsync(ct).ConfigureAwait(false);
        try
        {
            await lease.WaitFrameGapAsync(ct).ConfigureAwait(false);
            return await ExchangeAsync(lease.Stream, request, ct).ConfigureAwait(false);
        }
        finally
        {
            lease.MarkFrameEnd();
            lease.Mutex.Release();
        }
    }

    private async Task<byte[]> ExchangeAsync(IByteStream? stream, byte[] request, CancellationToken ct)
    {
        if (stream is null) throw DriverException.Connection(Protocol, "write", "connection is not open");

        var ack = new[] { Df1Constants.Dle, Df1Constants.Ack };
        var retries = Math.Max(1, _basics.Retries);

        for (var attempt = 0; attempt <= retries; attempt++)
        {
            var parser = new Df1LinkParser(_basics.Checksum);
            var pending = new List<Df1LinkEvent>();

            // 单步超时用配置的 timeoutMs（NAK 重发、ENQ 重发、等回包都算一步）；
            // 底层流还有自己的读超时，先到者生效。
            using var step = CancellationTokenSource.CreateLinkedTokenSource(ct);
            step.CancelAfter(_basics.TimeoutMs);

            try
            {
                // 请求必须先套 DLE STX … DLE ETX BCC/CRC，否则对端分帧层永远等不到帧起。
                var frame = Df1Frame.Encode(request, _basics.Checksum);
                await stream.WriteAsync(frame, step.Token).ConfigureAwait(false);
                await AwaitAckAsync(stream, parser, pending, step.Token).ConfigureAwait(false);
                var reply = await AwaitFrameAsync(stream, parser, pending, step.Token).ConfigureAwait(false);
                await stream.WriteAsync(ack, step.Token).ConfigureAwait(false);
                Interlocked.Increment(ref _roundTrips);
                return reply;
            }
            catch (OperationCanceledException ex) when (!ct.IsCancellationRequested)
            {
                // 本步超时：下一轮重发；最后一次转成 Timeout 交上层。
                if (attempt >= retries)
                    throw DriverException.Timeout(Protocol, "transaction",
                        $"no valid DF1 response after {retries + 1} attempts " +
                        $"({_basics.TimeoutMs}ms per attempt)", ex);
            }
            catch (DriverException) when (attempt < retries)
            {
                // NAK / 坏帧：丢掉半截状态，下一轮从头重发。
                parser.Reset();
                pending.Clear();
            }
        }

        throw DriverException.Timeout(Protocol, "transaction",
            $"no valid DF1 response after {retries + 1} attempts");
    }

    /// <summary>等命令帧的链路层确认：<c>DLE ACK</c> 通过；<c>DLE NAK</c> 抛错触发重发。</summary>
    private static async Task AwaitAckAsync(
        IByteStream stream, Df1LinkParser parser, List<Df1LinkEvent> pending, CancellationToken ct)
    {
        while (true)
        {
            var ev = await ReadEventAsync(stream, parser, pending, ct).ConfigureAwait(false);
            switch (ev.Kind)
            {
                case Df1LinkEventKind.Ack:
                    return;
                case Df1LinkEventKind.Nak:
                    throw DriverException.ProtocolError("df1", "ack", "slave NAKed the command frame");
                case Df1LinkEventKind.Enq:
                    // 从站请求重发上一次的确认；命令阶段还没发过 ACK，忽略并继续等。
                    continue;
                default:
                    continue;
            }
        }
    }

    /// <summary>等回包帧；收到 <c>DLE ENQ</c>（从站要重发响应）时回 ACK 再继续等。</summary>
    private async Task<byte[]> AwaitFrameAsync(
        IByteStream stream, Df1LinkParser parser, List<Df1LinkEvent> pending, CancellationToken ct)
    {
        var ack = new[] { Df1Constants.Dle, Df1Constants.Ack };
        while (true)
        {
            var ev = await ReadEventAsync(stream, parser, pending, ct).ConfigureAwait(false);
            switch (ev.Kind)
            {
                case Df1LinkEventKind.Frame:
                    return ev.Payload ?? Array.Empty<byte>();
                case Df1LinkEventKind.Enq:
                    await stream.WriteAsync(ack, ct).ConfigureAwait(false);
                    continue;
                case Df1LinkEventKind.Nak:
                    throw DriverException.ProtocolError("df1", "frame", "slave NAKed while awaiting the reply");
                default:
                    continue;
            }
        }
    }

    /// <summary>从流里读一段、喂给状态机，返回下一个事件；跨多次读缓冲多余事件。</summary>
    private static async Task<Df1LinkEvent> ReadEventAsync(
        IByteStream stream, Df1LinkParser parser, List<Df1LinkEvent> pending, CancellationToken ct)
    {
        while (pending.Count == 0)
        {
            var buffer = new byte[256];
            var n = await stream.ReadAsync(buffer, ct).ConfigureAwait(false);
            if (n == 0)
                throw DriverException.Connection("df1", "read", "connection closed by the DF1 slave");
            pending.AddRange(parser.Feed(buffer.AsSpan(0, n)));
        }

        var first = pending[0];
        pending.RemoveAt(0);
        return first;
    }

    private async Task CloseStreamAsync()
    {
        var bus = Interlocked.Exchange(ref _bus, null);
        var stream = Interlocked.Exchange(ref _stream, null);

        if (bus is not null)
        {
            try { await Df1SerialBusTable.ReleaseAsync(bus).ConfigureAwait(false); }
            catch { /* 关闭期异常忽略：连接已经拆掉，报错也没有可恢复的动作 */ }

            return;
        }

        if (stream is null) return;

        try { await stream.DisposeAsync().ConfigureAwait(false); }
        catch { /* 关闭期异常忽略：连接已经拆掉，报错也没有可恢复的动作 */ }
    }

    // ── 点位 → 地址字段 ─────────────────────────────────────────────────

    /// <summary>点位地址内的**字**偏移（窗口切分与切片都按它）。</summary>
    private static int WordOf(PointRef point)
        => Df1Address.Parse(point.AddressName, Df1Constants.ProtocolName).WordOffset;

    private static int BitOf(PointRef point)
        => Df1Address.Parse(point.AddressName, Df1Constants.ProtocolName).Bit;

    private static char LetterOf(PointRef point)
        => Df1Address.Parse(point.AddressName, Df1Constants.ProtocolName).Letter;

    private static int FileNumberOf(PointRef point)
        => Df1Address.Parse(point.AddressName, Df1Constants.ProtocolName).FileNumber;

    private static Df1FileKind KindOf(PointRef point)
        => Df1Address.Parse(point.AddressName, Df1Constants.ProtocolName).Kind;

    private static int WordsPerElement(Df1FileKind kind) => kind switch
    {
        Df1FileKind.Float => 2,
        Df1FileKind.Timer or Df1FileKind.Counter => 3,
        _ => 1,
    };

    /// <summary>
    /// 事务号。DF1 是 16 位、每帧独立，驱动只需在同一会话里不撞车即可；用窗口起点字与
    /// 字节数派生一个稳定的低位值，读与写、不同窗之间自然错开。
    /// </summary>
    private static ushort Transaction(int word, int bytes) => (ushort)((word << 3) ^ (bytes * 31) ^ 0x0102);

    // ── 共用辅助 ────────────────────────────────────────────────────────

    /// <summary>从 <c>AddressExtendParam</c> 取回完整点位；取不到的点不猜、不发包，由上层看到「无数据」。</summary>
    private static List<PointRef> CollectPoints(SnetData.Address address)
    {
        var points = new List<PointRef>(address.AddressArray.Count);
        foreach (var details in address.AddressArray)
        {
            if (details.AddressExtendParam is PointRef point)
                points.Add(point with { Id = details.AddressName ?? point.Id });
        }

        return points;
    }

    private static SnetData.AddressValue ToAddressValue(RawSample sample)
        => new(sample.Quality, sample.Value, null, sample.Error)
        {
            AddressName = sample.PointId,
        };

    private static SnetData.AddressValue Bad(string name, QualityType quality, string? message)
        => new(quality, null, null, message) { AddressName = name };
}
