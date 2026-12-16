using System.Collections.Concurrent;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Codec.Mitsubishi;
using Uic.Domain;
using Uic.Driver;
using Uic.Transport;

namespace Uic.Driver.Mitsubishi;

/// <summary>
/// 三菱 MC 3E（Qna-3E 二进制）主站驱动，Snet <c>IDaq</c> 形态。
///
/// 与 Modbus 相似：**无连接握手**，每帧自含站参数与长度，断线后下一次请求由
/// <see cref="EnsureSessionAsync"/> 自动重连。与 Modbus 的不同在地址模型：软元件
/// （D/M/X…）+ 偏移是 MC 自己的寻址，<c>addressName</c> 由本驱动解释。
///
/// 读路径按软元件分组、首尾相接地合并窗口（每帧上限问 <see cref="IMcCodec"/>：
/// 3E 字 ≤480 / 位 ≤3584，1E 四项都是 256）；
/// 逐点失败不拖垮同窗其它点，整窗链路失败则交上层重试。写路径：字点批量写、位点单帧、
/// 字软元件的 <c>.bit</c> 走读-改-写（非原子，见方法注释）。
///
/// 两种线上编码（3E 二进制 / 3E ASCII）共用这一份驱动：命令、软元件、窗口切分、
/// 逐点解码都相同，差异全部收在 <see cref="IMcCodec"/> 里。codec 输出的回包数据
/// 始终是二进制规范字节（字小端、位 2 点/字节），所以解码路径不需要知道编码。
///
/// 三菱 / 基恩士 / 松下共用帧层，差异在 <see cref="McProfile"/>：软元件名与位寻址口径。
/// 松下的位区按「字号.位号」书写，驱动在分类阶段折成绝对位号（<see cref="McAccess"/>），
/// 之后的窗口切分、组帧、切片解码都只面对线上数字——厂商差异不会漏进这三处。
///
/// 帧代际也是方言的一维：`mitsubishi-a1e` 走 A 兼容 1E（没有长度字段、软元件码 2 字节），
/// 其余走 QnA 兼容 3E。两代的位/字打包完全一致，所以窗口切分与逐点解码共用。
///
/// 明确不支持（本版，配置校验或运行期明确报错，不静默降级）：4E / 2C-4C 帧、
/// 1E 的其它命令、UDP、远程密码、标签通信。
/// </summary>
public sealed class MitsubishiDaq : DaqAbstract<MitsubishiDaq, MitsubishiBasics>
{
    private readonly MitsubishiBasics _basics;
    private readonly IMcCodec _codec;
    private IByteStream? _stream;
    private McSerialBusLease? _bus;
    private bool _connected;

    public MitsubishiDaq() : this(new MitsubishiBasics()) { }

    public MitsubishiDaq(MitsubishiBasics basics)
    {
        _basics = basics ?? new MitsubishiBasics();
        _codec = _basics.Codec();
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

            // 探活读 1 个字（三菱/基恩士 D:0、松下 DT:0）：只探读不探写——写探活会改动
            // 产线设备状态，不可接受。读一个点即确认整条路径（分帧 + 端码 + 值解码）都通。
            var probe = _codec.BuildRead(
                _basics.ToStation(), _basics.Profile.ProbeDevice, 0, 1, bits: false, protocol: Protocol);
            await RoundTripAsync(probe, _codec.WireDataLength(1, bits: false), _basics.ToStation(), token)
                .ConfigureAwait(false);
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

        // 逐点先分类：把「字设备配了非 bool、字设备 bool 缺 .bit、位点配了非 bool、
        // 位设备带 .bit」这类配置错在发帧前拦下，逐点标坏，不连累同窗好点。
        var classified = new List<(PointRef Point, McAccess Access)>(points.Count);
        foreach (var point in points)
        {
            var access = Classify(point);
            if (access.Kind == McAccessKind.Bad)
            {
                result[point.Id] = Bad(point.Id, QualityType.DataTypeError, access.Reason!);
                continue;
            }

            // 单个字点超过 MC 一帧的读上限：切不了窗（AppendWindows 会产出空窗，随后的
            // slice[0] 直接崩）。必须在建窗之前点名拒绝，并把上限写进消息。
            if (access.Kind == McAccessKind.Word && point.Length > _codec.MaxReadWords)
            {
                result[point.Id] = Bad(point.Id, QualityType.DataTypeError,
                    $"{point.AddressName}: {point.Length} registers exceed the {_codec.MaxReadWords}-register " +
                    $"{Protocol} single-request read limit");
                continue;
            }

            classified.Add((point, access));
        }

        var windows = BuildReadWindows(classified.ToArray());
        var linkFailures = 0;
        string? linkError = null;

        // 首次直读（未经 On）也要建会话：会话只在这里与 On/Write 建，漏掉会让
        // 「直接 Read 一台新设备」这条最常见的路径永久拿到 Connection 失败。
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
                    result[point.Id] = ToAddressValue(sample);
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
                // 点级失败（端码 → Address/Protocol/Unsupported 等）：整窗在 MC 批量读里
                // 无法部分成功，逐点落对应质量（Address → DataTypeError）。别落进下面的
                // 泛 catch 变成 Exception——那会把「点表配错」误报成「设备异常」。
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

                // 用这次请求的地址名覆盖 Id：1c 起位配置的协议地址名会与内部 Id 分家。
                var point = write.Point with { Id = name };
                var value = DaqSession.ToDataValue(write.Value, point.DataType)
                            ?? throw new DriverException(ErrorKind.Internal, Protocol, "write",
                                "write value is empty");

                var access = Classify(point);
                if (access.Kind == McAccessKind.Bad)
                {
                    result[name] = Bad(name, QualityType.DataTypeError, access.Reason!);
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

    private enum McAccessKind { Word, Bit, WordBit, Bad }

    /// <summary>分类结果：访问形态 + **线上起点**（位区已折绝对位）+ 字内位号，坏点只带原因。</summary>
    private readonly record struct McAccess(McAccessKind Kind, int Offset, int Bit, string? Reason)
    {
        public static McAccess Ok(McAccessKind kind, int offset, int bit = -1) => new(kind, offset, bit, null);
        public static McAccess Invalid(string reason) => new(McAccessKind.Bad, 0, -1, reason);
    }

    /// <summary>
    /// 按软元件种类 + 类型 + <c>.bit</c> 决定访问形态，并折出线上起点。规则：
    /// <list type="bullet">
    /// <item>绝对位表（三菱/基恩士）：位设备必须 bool 且不带 .bit，起点就是数字；</item>
    /// <item>字号.位号表（松下）：位设备必须 bool 且带 .bit，起点 = 字号×16+位号；</item>
    /// <item>字设备 bool 必须带 .bit（读-改-写）；非 bool 走字读写。</item>
    /// </list>
    /// 折算出错（位号越界、绝对位超 3 字节字段）按点表问题处理，不拖垮同批其它点。
    /// </summary>
    private McAccess Classify(PointRef point)
    {
        // 未知软元件名按点表问题处理：驱动层的其它分类错都落 DataTypeError，
        // 名字错没理由变成一次「设备异常」——它同样没发帧、也不该污染链路状态。
        PointAddress address;
        McDeviceInfo device;
        try
        {
            // 1C 的编号基数按软元件区分（X/Y/B/W 十六进制），不能走共用的
            // AddressText.Parse——那会把 X:10 读成 X000A。
            address = _basics.ParseAddress(point.AddressName);
            device = ResolveDevice(address.Area!);
        }
        catch (DriverException ex)
        {
            return McAccess.Invalid(ex.Message);
        }

        var hasBit = address.Bit != -1;
        var offset = address.Offset;

        if (device.IsBit)
        {
            if (_basics.Profile.BitAddressing == McBitAddressing.WordBit)
            {
                if (!hasBit)
                    return McAccess.Invalid(
                        $"{point.AddressName}: {_basics.Profile.Name} bit region {device.Name} is addressed as " +
                        $"<word>.<bit> (e.g. {device.Name}:10.0)");
                if (point.DataType != DataType.Bool)
                    return McAccess.Invalid(
                        $"{point.AddressName}: bit region {device.Name} only supports bool in this version; " +
                        "word reads of bit regions are not supported");
            }
            else
            {
                if (hasBit)
                    return McAccess.Invalid($"{point.AddressName}: bit device {device.Name} does not take a .bit suffix");
                if (point.DataType != DataType.Bool)
                    return McAccess.Invalid($"{point.AddressName}: bit device {device.Name} must be bool, got {point.DataType}");
            }

            try
            {
                return McAccess.Ok(McAccessKind.Bit,
                    _basics.Profile.BitIndex(offset, hasBit ? address.Bit : -1));
            }
            catch (DriverException ex)
            {
                return McAccess.Invalid(ex.Message);
            }
        }

        if (point.DataType == DataType.Bool)
        {
            if (!hasBit)
                return McAccess.Invalid(
                    $"{point.AddressName}: bool on word device {device.Name} requires a .bit suffix (e.g. {device.Name}:0.3)");
            return McAccess.Ok(McAccessKind.WordBit, offset, address.Bit);
        }

        return McAccess.Ok(McAccessKind.Word, offset);
    }

    // ── 读窗口 ──────────────────────────────────────────────────────────

    /// <summary>一窗点位：同软元件、同访问形态、首尾相接；起点偏移用于切片解码。</summary>
    private sealed record McWindow(
        (PointRef Point, McAccess Access)[] Points, int DeviceCode, bool Bits, int StartOffset);

    /// <summary>
    /// 按软元件码 + 位/字拆成读窗口。位设备（Bit）单独成窗走位子命令；字设备
    /// （Word / WordBit）合成字窗口，按 offset 首尾相接、不超上限切窗；有空洞就另起一窗。
    /// </summary>
    private List<McWindow> BuildReadWindows((PointRef Point, McAccess Access)[] points)
    {
        var windows = new List<McWindow>();

        // 按线上起点排序：松下的位点原点号是「字号」，折成绝对位后才可比、可合并。
        var bitPoints = points
            .Where(p => p.Access.Kind == McAccessKind.Bit)
            .OrderBy(p => p.Access.Offset)
            .ThenBy(p => p.Point.Id, StringComparer.Ordinal)
            .ToArray();
        var wordPoints = points
            .Where(p => p.Access.Kind is McAccessKind.Word or McAccessKind.WordBit)
            .OrderBy(p => p.Access.Offset)
            .ThenBy(p => p.Point.Id, StringComparer.Ordinal)
            .ToArray();

        AppendWindows(windows, bitPoints, bits: true);
        AppendWindows(windows, wordPoints, bits: false);

        return windows;
    }

    private void AppendWindows(
        List<McWindow> windows, (PointRef Point, McAccess Access)[] ordered, bool bits)
    {
        var limit = bits ? _codec.MaxReadBits : _codec.MaxReadWords;
        var i = 0;

        while (i < ordered.Length)
        {
            var startOffset = ordered[i].Access.Offset;
            var deviceCode = ResolveDevice(ordered[i].Point.Address.Area!).Code;
            var used = 0;
            var j = i;

            while (j < ordered.Length)
            {
                var (point, access) = ordered[j];
                var span = bits ? 1 : Math.Max(1, point.Length);
                if (access.Offset != startOffset + used) break; // 非首尾相接
                if (used + span > limit) break;                 // 超上限
                used += span;
                j++;
            }

            var slice = ordered[i..j];
            windows.Add(new McWindow(slice, deviceCode, bits, startOffset));

            i = j;
        }
    }

    private async Task<byte[]> ReadWindowAsync(McWindow window, CancellationToken token)
    {
        var device = ResolveDevice(window.Points[0].Point.Address.Area!);
        var station = _basics.ToStation();

        // 窗口内所有点同一软元件、同子命令（由 BuildWindows 保证）。
        var count = window.Bits
            ? window.Points.Max(p => p.Access.Offset) - window.StartOffset + 1
            : window.Points.Max(p => p.Access.Offset + Math.Max(1, p.Point.Length)) - window.StartOffset;

        var frame = _codec.BuildRead(station, device, window.StartOffset, count, window.Bits, protocol: Protocol);

        // 1C 的回包没有长度字段，只能按「这一窗要多少**数据字符**」推算；3E/1E 的
        // ResponseBodyLength 走头里的长度字段，此值只用于后续长度校验。
        var expected = _codec.WireDataLength(count, window.Bits);
        var response = await RoundTripAsync(frame, expected, station, token).ConfigureAwait(false);
        return _codec.ParseRead(response, count, window.Bits, protocol: Protocol);
    }

    /// <summary>把一个点的窗口切片解成 <see cref="RawSample"/>；切片越界按逐点坏值处理。</summary>
    private RawSample DecodePoint(
        PointRef point, McAccess access, McWindow window, byte[] data)
    {
        try
        {
            if (window.Bits)
            {
                // 位点：窗口起点算位偏移，两点点一字节，先出现的点在高 4 位。
                var bitIndex = access.Offset - window.StartOffset;
                var byteIndex = bitIndex / 2;
                if (byteIndex >= data.Length)
                    throw new DriverException(ErrorKind.Protocol, Protocol, "read",
                        $"{point.AddressName} falls outside the window data");

                var on = McWords.UnpackBit(data[byteIndex], bitIndex % 2);
                return new RawSample(point.Id, DataValue.Boolean(on), QualityType.Normal, null);
            }

            var byteStart = (access.Offset - window.StartOffset) * 2;
            var byteCount = access.Kind == McAccessKind.WordBit ? 2 : Math.Max(2, point.ByteLength);

            if (byteStart + byteCount > data.Length)
                throw new DriverException(ErrorKind.Protocol, Protocol, "read",
                    $"{point.AddressName} falls outside the window data");

            var slice = data[byteStart..(byteStart + byteCount)].ToArray();
            McWords.SwapInPlace(slice); // MC 线上小端寄存器 → 大端寄存器序列

            if (access.Kind == McAccessKind.WordBit)
            {
                var word = McWords.ReadWord(slice);
                var on = McWords.Bit(word, access.Bit);
                return new RawSample(point.Id, DataValue.Boolean(on), QualityType.Normal, null);
            }

            var value = ValueCodec.Decode(slice, point.DataType, point.ByteOrder, point.Elements);
            return new RawSample(point.Id, value, QualityType.Normal, null);
        }
        catch (Exception ex)
        {
            return new RawSample(point.Id, null, QualityType.DataTypeError, null, ex.Message);
        }
    }

    // ── 写单帧 ──────────────────────────────────────────────────────────

    private async Task WriteOneAsync(PointRef point, McAccess access, DataValue value, CancellationToken token)
    {
        var device = DeviceOf(point);
        var station = _basics.ToStation();

        if (access.Kind == McAccessKind.Bit)
        {
            var on = value.Bool ?? throw new DriverException(ErrorKind.Internal, Protocol, "write",
                $"{point.AddressName}: bit write value is not boolean");
            var frame = _codec.BuildWrite(station, device, access.Offset, 1, bits: true,
                new[] { McWords.PackSingleBit(on) }, protocol: Protocol);
            var response = await RoundTripAsync(frame, expectedDataBytes: 0, station, token).ConfigureAwait(false);
            _codec.ParseWrite(response, protocol: Protocol);
            return;
        }

        if (access.Kind == McAccessKind.WordBit)
        {
            await WriteWordBitAsync(point, access, device, value, station, token).ConfigureAwait(false);
            return;
        }

        // 字点：编码成大端寄存器序列 → 每字对调成 MC 线上小端 → 批量写。
        var bytes = ValueCodec.Encode(value, point.DataType, point.ByteOrder, Math.Max(1, point.Length));
        McWords.SwapInPlace(bytes);
        var frameW = _codec.BuildWrite(station, device, access.Offset,
            Math.Max(1, point.Length), bits: false, bytes, protocol: Protocol);
        var responseW = await RoundTripAsync(frameW, expectedDataBytes: 0, station, token).ConfigureAwait(false);
        _codec.ParseWrite(responseW, protocol: Protocol);
    }

    /// <summary>
    /// 写字软元件的某个 bit：读-改-写。
    ///
    /// 非原子——读与写之间设备侧可能改同字的其它位。单设备串行采集下窗口内不会有第二个
    /// MC 写并发，风险可控；此处不锁设备其它连接，限制见《设计》§3.4。
    /// </summary>
    private async Task WriteWordBitAsync(
        PointRef point, McAccess access, McDeviceInfo device, DataValue value,
        McStation station, CancellationToken token)
    {
        var bit = access.Bit;
        var on = value.Bool ?? throw new DriverException(ErrorKind.Internal, Protocol, "write",
            $"{point.AddressName}: .bit write value is not boolean");

        var readFrame = _codec.BuildRead(station, device, access.Offset, 1, bits: false, protocol: Protocol);
        var readResponse = await RoundTripAsync(
            readFrame, _codec.WireDataLength(1, bits: false), station, token).ConfigureAwait(false);
        var wordBytes = _codec.ParseRead(readResponse, 1, bits: false, protocol: Protocol);
        McWords.SwapInPlace(wordBytes); // 线上小端 → 大端寄存器序列
        var word = McWords.ReadWord(wordBytes);

        var next = on
            ? (McWords.Bit(word, bit) ? word : (ushort)(word | (1 << bit)))
            : (McWords.Bit(word, bit) ? (ushort)(word & ~(1 << bit)) : word);

        var payload = new byte[2];
        McWords.WriteWordLittleEndian(payload, next); // MC 线上小端
        var writeFrame = _codec.BuildWrite(station, device, access.Offset, 1, bits: false, payload,
            protocol: Protocol);
        var writeResponse = await RoundTripAsync(
            writeFrame, expectedDataBytes: 0, station, token).ConfigureAwait(false);
        _codec.ParseWrite(writeResponse, protocol: Protocol);
    }

    /// <summary>点位 → 软元件。1C 的编号基数按软元件区分，只有 <see cref="MitsubishiBasics.ParseAddress"/> 解析得对。</summary>
    private McDeviceInfo DeviceOf(PointRef point)
        => ResolveDevice(_basics.ParseAddress(point.AddressName).Area!);

    // ── 会话与分帧 ──────────────────────────────────────────────────────

    private async Task EnsureSessionAsync(CancellationToken token)
    {
        // 已有可用流就复用；对端关闭后下一次读自动重连，不依赖 TcpClient.Connected。
        if (_stream is { IsOpen: true }) return;

        await CloseStreamAsync().ConfigureAwait(false);

        // 1C 是串行帧：串口按路径复用（一条 RS-485 上多台从站），事务互斥与帧间隔
        // 都挂在总线上。3E/1E 走 TCP，各设备自己的流互不相干。
        if (_basics.SerialPort is null)
        {
            _stream = await ByteStreams.OpenAsync(_basics.ToChannel(), token).ConfigureAwait(false);
            return;
        }

        var lease = await McSerialBusTable.AcquireAsync(_basics.ToChannel()).ConfigureAwait(false);
        _bus = lease;
        _stream = lease.Stream;
    }

    /// <summary>
    /// 发一帧收一帧：先读 <see cref="IMcCodec.HeaderLength"/> 字节头，再问 codec
    /// 「头之后还要读多少」。
    ///
    /// 两种口径都在 codec 里：3E 头里有数据长度（二进制 9 字节头、ASCII 18 字符头），
    /// 1E **没有长度字段**，只能按结束码 + 请求点数推算——所以读窗口必须把自己
    /// 期望的字节数（<paramref name="expectedDataBytes"/>）传进来，写帧传 0。
    /// </summary>
    private async Task<byte[]> RoundTripAsync(
        byte[] request, int expectedDataBytes, McStation station, CancellationToken token)
    {
        var bus = _bus;

        // TCP（3E/1E）：一个设备一条流，不需要总线互斥。
        if (bus is null)
            return await ExchangeAsync(_stream, request, expectedDataBytes, station, token).ConfigureAwait(false);

        // 串口（1C）：整条总线串行化，并保证与上一帧之间留够静默——半双工从站
        // 靠它转身，少了这一步会随机丢首字节。
        await bus.Mutex.WaitAsync(token).ConfigureAwait(false);
        try
        {
            await bus.WaitFrameGapAsync(token).ConfigureAwait(false);
            return await ExchangeAsync(bus.Stream, request, expectedDataBytes, station, token).ConfigureAwait(false);
        }
        finally
        {
            bus.MarkFrameEnd();
            bus.Mutex.Release();
        }
    }

    /// <summary>
    /// 一次「写请求 → 读回包」。回包长度完全交给 codec：
    /// 3E/1E 读 9/2 字节头再按长度字段读剩余，1C 读 1 字节控制码再按请求点数读。
    /// 站号回显只有 1C 有（3E/1E 的站参数是二进制且没有「回显」概念）。
    /// </summary>
    private async Task<byte[]> ExchangeAsync(
        IByteStream? stream, byte[] request, int expectedDataBytes, McStation station, CancellationToken token)
    {
        if (stream is null) throw DriverException.Connection(Protocol, "write", "connection is not open");

        await stream.WriteAsync(request, token).ConfigureAwait(false);

        var header = new byte[_codec.HeaderLength];
        await stream.ReadExactlyAsync(header, token).ConfigureAwait(false);
        var dataLength = _codec.ResponseBodyLength(header, expectedDataBytes, Protocol);

        var rest = new byte[dataLength];
        await stream.ReadExactlyAsync(rest, token).ConfigureAwait(false);
        Interlocked.Increment(ref _roundTrips);

        var frame = new byte[_codec.HeaderLength + dataLength];
        Buffer.BlockCopy(header, 0, frame, 0, _codec.HeaderLength);
        Buffer.BlockCopy(rest, 0, frame, _codec.HeaderLength, dataLength);

        if (_basics.Frame == McFrameKind.Mc1C)
            Mc1cCodec.GuardEcho(frame, station, protocol: Protocol);

        return frame;
    }

    private async Task CloseStreamAsync()
    {
        // 串口是共享总线：只还租约，不能 Dispose 底层流（其它从站还在用同一个 fd）。
        var bus = Interlocked.Exchange(ref _bus, null);
        var stream = Interlocked.Exchange(ref _stream, null);

        if (bus is not null)
        {
            try { await McSerialBusTable.ReleaseAsync(bus).ConfigureAwait(false); }
            catch { /* 关闭期异常忽略：连接已经拆掉，报错也没有可恢复的动作 */ }

            return;
        }

        if (stream is null) return;

        try { await stream.DisposeAsync().ConfigureAwait(false); }
        catch { /* 关闭期异常忽略：连接已经拆掉，报错也没有可恢复的动作 */ }
    }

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

    /// <summary>解析软元件名；未知软元件列支持集合，是 address 错（点表问题，不是链路）。</summary>
    private McDeviceInfo ResolveDevice(string area)
        => _basics.Profile.TryResolve(area, out var device)
            ? device
            : throw DriverException.Address(Protocol, "encode",
                $"unsupported device '{area}' for {_basics.Profile.Name} MC; " +
                $"supported: {string.Join(",", _basics.Profile.SupportedDeviceNames)}");

    private static SnetData.AddressValue ToAddressValue(RawSample sample)
        => new(sample.Quality, sample.Value, null, sample.Error)
        {
            AddressName = sample.PointId,
        };

    private static SnetData.AddressValue Bad(string name, QualityType quality, string? message)
        => new(quality, null, null, message) { AddressName = name };
}