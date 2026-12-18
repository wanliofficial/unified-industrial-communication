using System.Collections.Concurrent;
using System.Text;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Codec.Fins;
using Uic.Codec.HostLink;
using Uic.Domain;
using Uic.Driver;
using Uic.Transport;

namespace Uic.Driver.HostLink;

/// <summary>
/// OMRON Host Link 主站驱动（Snet <c>IDaq</c> 形态），同一份会话同时支持两种负载：
///
/// - <c>mode=fins</c>：FA 帧，正文是一条 ASCII 化的 FINS 帧。支持全部 FINS 内存区与位访问，
///   命令体复用 <see cref="Uic.Codec.Fins.FinsMessage"/>，只有 FINS 头换成直连的四字节形式。
/// - <c>mode=cmode</c>：经典 C-mode 命令（RR/RD/WR/WD）。地址与字数都是 4 位 BCD，
///   所以 CIO 只能到 6143、DM 只能到 9999，而且**没有位命令**。
///
/// 两种负载共用同一套 ASCII 外壳（<c>@</c> + 单元号 + 头代码 + 正文 + FCS + <c>*CR</c>），
/// 差别只在「头代码 + 正文」，因此会话、超时、拆链、质量映射全部共用一份实现。
///
/// 不做自动重试写：Host Link 写没有幂等标记，同一帧重发可能把「ON 再 ON」变成两次副作用。
/// 读在连接级失败上重试一次是安全的——对端关闭后第一次写可能成功、读才失败，
/// 不重试就表现为「一次偶发读失败」。
/// </summary>
public sealed class HostLinkDaq : DaqAbstract<HostLinkDaq, HostLinkBasics>
{
    private const string Protocol = HostLinkConstants.ProtocolName;

    private readonly HostLinkBasics _basics;
    private IByteStream? _stream;

    /// <summary>已经收到但还没被某一帧消费掉的字节。串行链路上迟到的尾巴不能丢给下一帧。</summary>
    private readonly List<byte> _rx = new();

    private int _sid;
    private bool _connected;

    public HostLinkDaq() : this(new HostLinkBasics()) { }

    public HostLinkDaq(HostLinkBasics basics) => _basics = basics ?? new HostLinkBasics();

    // ── 连接 ────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        try
        {
            // 探活读 CIO:0 一个字：只探读不探写——写探活会改动产线设备状态，不可接受。
            // 读一个点即确认整条路径（外壳 + 校验和 + 结束码 + 值解码）都通。
            var access = ResolveAccess(ProbePoint, "probe");
            var data = await ReadWordsAsync(access, 1, token).ConfigureAwait(false);
            _ = ValueCodec.Decode(data, ProbePoint.DataType, ProbePoint.ByteOrder, 1);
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
        // Off 幂等：上层关链路、超时清理、重连前都可能各调一次。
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
        var items = new List<HlReadItem>(points.Count);

        // 先把「类型/地址/单点上限」这类配置错在发帧前逐点拦下，不连累同窗好点。
        foreach (var point in points)
        {
            try
            {
                var access = ResolveAccess(point, "read");
                var span = access.IsBit ? 1 : WordCount(point, "read");
                items.Add(new HlReadItem(point, access, span));
            }
            catch (DriverException ex)
            {
                result[point.Id] = Bad(point.Id, QualityMap.From(ex.Kind), ex.Message);
            }
            catch (Exception ex)
            {
                result[point.Id] = Bad(point.Id, QualityType.Exception, ex.Message);
            }
        }

        var windows = HostLinkReadPlanner.Plan(items, WordLimit);
        var linkFailures = 0;
        string? linkError = null;

        foreach (var window in windows)
        {
            try
            {
                var data = await ReadWindowWithReconnectAsync(window, token).ConfigureAwait(false);
                foreach (var (point, offset) in window.Points)
                    result[point.Id] = ToAddressValue(DecodePoint(point, window, offset, data));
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
                // 点级失败（地址/结束码/协议）：整窗在批量读里无法部分成功，
                // 逐点落对应质量，但不拆链路。
                foreach (var (point, _) in window.Points)
                    result[point.Id] = Bad(point.Id, QualityMap.From(ex.Kind), ex.Message);
            }
            catch (Exception ex)
            {
                foreach (var (point, _) in window.Points)
                    result[point.Id] = Bad(point.Id, QualityType.Exception, ex.Message);
            }
        }

        // 所有窗口都栽在链路级：这一轮读根本没发生，返回 Status=false 交上层重试，
        // 而不是把每个点记成坏值（那会污染缓存、误导界面）。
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

                // 用这次请求的地址名覆盖 Id：位配置的协议地址名会与内部 Id 分家。
                var point = write.Point with { Id = name };
                var value = DaqSession.ToDataValue(write.Value, point.DataType)
                            ?? throw new DriverException(ErrorKind.Internal, Protocol, "write",
                                "write value is empty");

                await WritePointAsync(point, value, token).ConfigureAwait(false);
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
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("host link 不支持订阅（轮询采集）"));

    public override Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ok"));

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("host link 无底层对象", null));

    // ── 单点读写 ────────────────────────────────────────────────────────

    private static readonly PointRef ProbePoint =
        new("probe", "CIO:0", DataType.UInt16, DataFormat.ABCD, 1);

    /// <summary>单请求的字数上限：FA 受 Host Link 响应长度约束，C-mode 受 30 字单帧限制。</summary>
    private int WordLimit => _basics.IsFins
        ? HostLinkConstants.MaxFinsWords
        : HostLinkConstants.MaxCModeWords;

    /// <summary>
    /// 读一个窗口；连接级失败时重建链路再试一次。
    ///
    /// 只重试 <see cref="ErrorKind.Connection"/>：对端关闭后第一次写通常仍成功
    /// （数据进了内核缓冲），真正失败发生在读。超时不重试——重发只会把一次超时拖成两次。
    /// </summary>
    private async Task<byte[]> ReadWindowWithReconnectAsync(HlReadWindow window, CancellationToken token)
    {
        try
        {
            return await ReadWindowAsync(window, token).ConfigureAwait(false);
        }
        catch (DriverException ex) when (ex.Kind == ErrorKind.Connection && !token.IsCancellationRequested)
        {
            await CloseStreamAsync().ConfigureAwait(false);
            return await ReadWindowAsync(window, token).ConfigureAwait(false);
        }
    }

    private async Task<byte[]> ReadWindowAsync(HlReadWindow window, CancellationToken token)
    {
        if (window.IsBit)
        {
            var data = await ExchangeFinsAsync(
                FinsConstants.SubRequestMemoryAreaRead,
                sid => FinsMessage.BuildDirectMemoryAreaRead(
                    sid, ToFinsAddress(window), (ushort)window.ItemCount),
                expectedDataLength: window.ItemCount, token).ConfigureAwait(false);

            for (var i = 0; i < data.Length; i++)
            {
                if (data[i] > 1)
                    throw DriverException.ProtocolError(Protocol, "read",
                        $"FINS bit read returned 0x{data[i]:X2}; only 0x00/0x01 are valid");
            }

            return data;
        }

        if (_basics.IsFins)
        {
            return await ExchangeFinsAsync(
                FinsConstants.SubRequestMemoryAreaRead,
                sid => FinsMessage.BuildDirectMemoryAreaRead(
                    sid, ToFinsAddress(window), (ushort)window.ItemCount),
                expectedDataLength: window.ItemCount * 2, token).ConfigureAwait(false);
        }

        var area = HostLinkCMode.ResolveArea(window.AreaName);
        var words = await ExchangeCModeReadAsync(area, window.StartWord, window.ItemCount, token)
            .ConfigureAwait(false);
        return WordsToBytes(words);
    }

    private async Task<byte[]> ReadWordsAsync(HlAddress access, int count, CancellationToken token)
    {
        var window = new HlReadWindow(
            access.AreaName, access.AreaCode, access.IsBit, access.Word, access.Bit, count,
            Array.Empty<(PointRef, int)>());
        return await ReadWindowAsync(window, token).ConfigureAwait(false);
    }

    /// <summary>把窗口 data 段里属于单个点的一段还原成值。</summary>
    private static RawSample DecodePoint(
        PointRef point, HlReadWindow window, int offsetInWindow, byte[] data)
    {
        if (window.IsBit)
        {
            var bit = data[offsetInWindow];
            return new RawSample(point.Id, DataValue.Boolean(bit == 0x01), QualityType.Normal, null);
        }

        var start = offsetInWindow * 2;
        var byteLength = ValueCodec.ElementBytes(point.DataType) * point.Elements;
        if (start + byteLength > data.Length)
            throw DriverException.ProtocolError(Protocol, "read",
                $"{point.AddressName}: window data is {data.Length} bytes; {point.Id} needs " +
                $"{start}..{start + byteLength}");

        var value = ValueCodec.Decode(
            data.AsSpan(start, byteLength), point.DataType, point.ByteOrder, point.Elements);
        return new RawSample(point.Id, value, QualityType.Normal, null);
    }

    private async Task WritePointAsync(PointRef point, DataValue value, CancellationToken token)
    {
        var access = ResolveAccess(point, "write");

        if (_basics.IsFins)
        {
            if (access.IsBit)
            {
                var on = value.Bool ?? throw DriverException.Address(Protocol, "write",
                    $"{point.AddressName}: a bit write needs a boolean value, got {value.Type}");
                var payload = new[] { on ? (byte)0x01 : (byte)0x00 };

                await ExchangeFinsAsync(
                    FinsConstants.SubRequestMemoryAreaWrite,
                    sid => FinsMessage.BuildDirectMemoryAreaWrite(
                        sid, ToFinsAddress(access), count: 1, payload),
                    expectedDataLength: 0, token).ConfigureAwait(false);
                return;
            }

            var words = WordCount(point, "write");
            var bytes = ValueCodec.Encode(value, point.DataType, point.ByteOrder, words);

            await ExchangeFinsAsync(
                FinsConstants.SubRequestMemoryAreaWrite,
                sid => FinsMessage.BuildDirectMemoryAreaWrite(
                    sid, ToFinsAddress(access), (ushort)words, bytes),
                expectedDataLength: 0, token).ConfigureAwait(false);
            return;
        }

        var area = HostLinkCMode.ResolveArea(access.AreaName);
        var cmodeWords = WordCount(point, "write");
        var encoded = ValueCodec.Encode(value, point.DataType, point.ByteOrder, cmodeWords);

        await ExchangeCModeWriteAsync(area, access.Word, BytesToWords(encoded), token)
            .ConfigureAwait(false);
    }

    /// <summary>
    /// 按地址 + 声明类型决定 word/bit 访问形态。
    ///
    /// 位地址（<c>area:word.bit</c>）在 FINS 里是独立 area code，只能读写一个 bit；
    /// C-mode 根本没有位命令，所以位点在 cmode 下必须在组帧前拒绝——
    /// 静默退化成「读整字再取位」会让一次写把同字的其它 15 位一起覆盖。
    /// </summary>
    private HlAddress ResolveAccess(PointRef point, string op)
    {
        if (_basics.IsFins)
        {
            var fins = FinsAddress.From(point.Address);

            if (fins.IsBit)
            {
                if (point.DataType != DataType.Bool)
                    throw DriverException.Address(Protocol, op,
                        $"{point.AddressName}: bit address {fins.AreaName}:{fins.WordAddress}.{fins.BitAddress} " +
                        $"must be bool, got {point.DataType}");

                if (point.Elements != 1)
                    throw DriverException.Address(Protocol, op,
                        $"{point.AddressName}: a bit address is a single bit; arrays are not supported");
            }
            else if (point.DataType == DataType.Bool)
            {
                throw DriverException.Address(Protocol, op,
                    $"{point.AddressName}: bool on word area {fins.AreaName} requires a .bit suffix " +
                    $"(e.g. {fins.AreaName}:{fins.WordAddress}.0)");
            }

            return new HlAddress(fins.AreaName, fins.AreaCode, fins.WordAddress, fins.BitAddress, fins.IsBit);
        }

        var area = HostLinkCMode.ResolveArea(point.Address.Area);

        if (point.Address.Bit >= 0)
            throw DriverException.Address(Protocol, op,
                $"{point.AddressName}: C-mode has no bit commands; bit points need mode=fins");

        if (point.DataType == DataType.Bool)
            throw DriverException.Address(Protocol, op,
                $"{point.AddressName}: C-mode has no bit commands, so a bool point cannot be expressed; " +
                "use mode=fins");

        if (point.Address.Offset > area.MaxWord)
            throw DriverException.Address(Protocol, op,
                $"{point.AddressName}: C-mode {area.Name} is limited to 0..{area.MaxWord}; " +
                "use mode=fins for larger addresses");

        return new HlAddress(area.Name, 0, point.Address.Offset, 0, IsBit: false);
    }

    /// <summary>word 访问占用多少个 16 位字：元素字节数 × 元素数 ÷ 2。</summary>
    private int WordCount(PointRef point, string op)
    {
        int words;
        try
        {
            words = ValueCodec.ElementBytes(point.DataType) * point.Elements / 2;
        }
        catch (NotSupportedException ex)
        {
            throw DriverException.Address(Protocol, op,
                $"{point.AddressName}: type {point.DataType} has no fixed word width ({ex.Message})");
        }

        if (words < 1 || words > WordLimit)
            throw DriverException.Address(Protocol, op,
                $"{point.AddressName}: {words} word(s) is outside 1..{WordLimit} " +
                $"for a single {(_basics.IsFins ? "FA" : "C-mode")} request");

        return words;
    }

    private static FinsAddress ToFinsAddress(HlReadWindow window)
        => new(window.AreaName, window.AreaCode, window.StartWord, window.StartBit, window.IsBit);

    private static FinsAddress ToFinsAddress(HlAddress address)
        => new(address.AreaName, address.AreaCode, address.Word, address.Bit, address.IsBit);

    // ── 会话与分帧 ──────────────────────────────────────────────────────

    private async Task EnsureLinkAsync(CancellationToken token)
    {
        // 已有可用流就复用；对端关闭后由读路径的 Connection 分支负责重建。
        if (_stream is { IsOpen: true }) return;

        await CloseStreamAsync().ConfigureAwait(false);

        var stream = await ByteStreams.OpenAsync(_basics.ToChannel(), token).ConfigureAwait(false);
        try
        {
            // 半双工链路上，上一轮超时留下的半个响应会顶在这条流的最前面。
            stream.DiscardInBuffer();
            _rx.Clear();
            _stream = stream;
        }
        catch
        {
            try { await stream.DisposeAsync().ConfigureAwait(false); } catch { /* 关闭期异常忽略 */ }
            throw;
        }
    }

    /// <summary>
    /// 发一帧、收一帧、校验外壳。
    ///
    /// 超时预算挂在整次交换上：串口流层虽然有读超时，但写 + 读分两段，
    /// 逐段各算一次会把总时延放大一倍。
    /// </summary>
    private async Task<HostLinkEnvelope> SendAsync(string frame, CancellationToken token)
    {
        if (_stream is not { IsOpen: true })
            await EnsureLinkAsync(token).ConfigureAwait(false);

        var stream = _stream ?? throw DriverException.Connection(Protocol, "write", "connection is not open");

        using var cts = CancellationTokenSource.CreateLinkedTokenSource(token);
        cts.CancelAfter(_basics.Timeout);

        try
        {
            await stream.WriteAsync(Encoding.ASCII.GetBytes(frame), cts.Token).ConfigureAwait(false);
            var line = await ReadLineAsync(stream, cts.Token).ConfigureAwait(false);
            return HostLinkFrame.ParseResponse(line);
        }
        catch (OperationCanceledException) when (!token.IsCancellationRequested)
        {
            throw DriverException.Timeout(Protocol, "read",
                $"no Host Link response from unit {_basics.Unit} within " +
                $"{_basics.Timeout.TotalMilliseconds:0}ms");
        }
        catch (DriverException ex) when (ex.Kind is ErrorKind.Timeout or ErrorKind.Connection)
        {
            await CloseStreamAsync().ConfigureAwait(false);
            throw;
        }
    }

    /// <summary>FA 交换：外壳 → 裸 FINS 帧 → 结束码。</summary>
    private async Task<byte[]> ExchangeFinsAsync(
        byte subRequest, Func<byte, byte[]> build, int expectedDataLength, CancellationToken token)
    {
        var sid = NextSid();
        var fins = build(sid);
        var frame = HostLinkFins.BuildRequest(_basics.Unit, _basics.Wait, fins);

        var envelope = await SendAsync(frame, token).ConfigureAwait(false);
        if (!string.Equals(envelope.HeaderCode, HostLinkConstants.HeaderCodeFins, StringComparison.Ordinal))
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FA response header is '{envelope.HeaderCode}'; expected " +
                $"'{HostLinkConstants.HeaderCodeFins}'");

        var body = HostLinkFins.ParseResponseText(envelope.Text);
        var response = FinsMessage.ParseDirectResponse(
            body, sid, FinsConstants.MainRequestMemoryArea, subRequest, expectedDataLength);

        if (response.EndCode != 0)
            throw new DriverException(
                FinsEndCode.Classify(response.EndCode), Protocol,
                subRequest == FinsConstants.SubRequestMemoryAreaRead ? "read" : "write",
                FinsEndCode.Describe(response.EndCode));

        return response.Data;
    }

    private async Task<ushort[]> ExchangeCModeReadAsync(
        CModeArea area, int startWord, int count, CancellationToken token)
    {
        var frame = HostLinkCMode.BuildRead(_basics.Unit, area, startWord, count);
        var envelope = await SendAsync(frame, token).ConfigureAwait(false);

        var response = HostLinkCMode.ParseResponse(envelope, _basics.Unit, area.ReadCode, count);
        ThrowOnCModeError(response.EndCode, "read");
        return response.Words;
    }

    private async Task ExchangeCModeWriteAsync(
        CModeArea area, int startWord, ushort[] words, CancellationToken token)
    {
        var frame = HostLinkCMode.BuildWrite(_basics.Unit, area, startWord, words);
        var envelope = await SendAsync(frame, token).ConfigureAwait(false);

        var response = HostLinkCMode.ParseResponse(envelope, _basics.Unit, area.WriteCode, expectedWords: 0);
        ThrowOnCModeError(response.EndCode, "write");
    }

    private static void ThrowOnCModeError(ushort endCode, string op)
    {
        if (endCode == 0) return;

        throw new DriverException(
            HostLinkCMode.Classify(endCode), Protocol, op, HostLinkCMode.Describe(endCode));
    }

    /// <summary>
    /// 读一条以 CR 结尾的 ASCII 帧。
    ///
    /// 先查已缓存的字节再读流：一次 <c>ReadAsync</c> 可能带回「本帧 + 下一帧的开头」，
    /// 把多出来的字节丢掉，下一次请求就会从半帧开始解析。
    /// </summary>
    private async Task<string> ReadLineAsync(IByteStream stream, CancellationToken token)
    {
        var buffer = new byte[256];

        while (true)
        {
            var cr = _rx.IndexOf(HostLinkConstants.CarriageReturn);
            if (cr >= 0)
            {
                var line = _rx.GetRange(0, cr).ToArray();
                _rx.RemoveRange(0, cr + 1);
                return Encoding.ASCII.GetString(line);
            }

            if (_rx.Count > HostLinkConstants.MaxResponseChars)
                throw DriverException.ProtocolError(Protocol, "decode",
                    $"Host Link response exceeded {HostLinkConstants.MaxResponseChars} characters " +
                    "without a CR terminator");

            var read = await stream.ReadAsync(buffer, token).ConfigureAwait(false);
            if (read == 0)
                throw DriverException.Connection(Protocol, "read", "Host Link stream closed while reading a response");

            _rx.AddRange(buffer.AsSpan(0, read).ToArray());
        }
    }

    private byte NextSid() => (byte)(Interlocked.Increment(ref _sid) & 0xFF);

    private async Task CloseStreamAsync()
    {
        var stream = Interlocked.Exchange(ref _stream, null);
        _rx.Clear();
        if (stream is null) return;

        try { await stream.DisposeAsync().ConfigureAwait(false); }
        catch { /* 关闭期异常忽略：连接已经拆掉，报错也没有可恢复的动作 */ }
    }

    // ── 共用辅助 ────────────────────────────────────────────────────────

    /// <summary>word 数组按「高字节在前」摊成字节，与 FINS 的线上字节序保持一致。</summary>
    private static byte[] WordsToBytes(ushort[] words)
    {
        var bytes = new byte[words.Length * 2];
        for (var i = 0; i < words.Length; i++)
        {
            bytes[i * 2] = (byte)(words[i] >> 8);
            bytes[i * 2 + 1] = (byte)words[i];
        }

        return bytes;
    }

    private static ushort[] BytesToWords(byte[] bytes)
    {
        if (bytes.Length % 2 != 0)
            throw DriverException.Address(Protocol, "write",
                $"encoded value is {bytes.Length} bytes; Host Link writes whole 16-bit words");

        var words = new ushort[bytes.Length / 2];
        for (var i = 0; i < words.Length; i++)
            words[i] = (ushort)((bytes[i * 2] << 8) | bytes[i * 2 + 1]);

        return words;
    }

    /// <summary>从 <c>AddressExtendParam</c> 取回完整点位；取不到的点不猜、不发包。</summary>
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
