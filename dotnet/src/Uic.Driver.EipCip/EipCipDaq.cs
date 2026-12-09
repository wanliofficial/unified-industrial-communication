using System.Collections.Concurrent;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Codec.EipCip;
using Uic.Domain;
using Uic.Driver;
using Uic.Transport;

namespace Uic.Driver.EipCip;

/// <summary>
/// EtherNet/IP + CIP（罗克韦尔 / Allen-Bradley 及兼容设备）显式信息主站驱动，Snet <c>IDaq</c> 形态。
///
/// 传输面：TCP 44818 上先 RegisterSession 拿会话句柄，此后每条显式请求走 SendRRData
/// （Class 3 unconnected + UCMM）；另有一条 UDP 2222 的裸 CIP 路径（本项目的 UCMM 约定，
/// 无需会话即可读一点）。两种方言（ControlLogix 符号标签 / PLC-5 文件地址）在
/// <see cref="EipAddress"/> 里收敛成统一的 <see cref="EipTarget"/>，驱动不关心差异。
///
/// 范围（v1）：显式读/写标签与对象属性、标量与数组。**不支持** Class 1 I/O 连接、
/// Connected 传输、结构体/定长字符串、以及超过 <see cref="EipConstants.MaxReadElements"/>
/// 元素的分片读（超过即按地址错拒绝，不静默截断）。
/// </summary>
public sealed class EipCipDaq : DaqAbstract<EipCipDaq, EipCipBasics>
{
    private const string Protocol = EipConstants.ProtocolName;

    private readonly EipCipBasics _basics;
    private IByteStream? _stream;   // TCP 显式信息（SendRRData）
    private IByteStream? _udp;      // UDP 裸 CIP（UCMM）
    private uint _sessionHandle;
    private bool _connected;
    private long _roundTrips;

    public EipCipDaq() : this(new EipCipBasics()) { }

    public EipCipDaq(EipCipBasics basics) => _basics = basics ?? new EipCipBasics();

    public long RoundTrips => Interlocked.Read(ref _roundTrips);

    // ── 连接 ────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        try
        {
            await EnsureSessionAsync(token).ConfigureAwait(false);

            // 探活走 Identity 的 GetAttributesAll：一条真正进 CIP 的读，能同时确认
            // RegisterSession、SendRRData 封装、CIP 路由与响应拆解都通，而不只是「连上了 TCP」。
            var reply = await SendRRDataAsync(
                CipMessage.BuildGetAttributesAll(1, 1), token).ConfigureAwait(false);
            if (!reply.IsOk)
                throw CipStatus.ToException(reply.Status, "probe");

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
        await UnregisterAsync(token).ConfigureAwait(false);
        await CloseStreamAsync().ConfigureAwait(false);
        await CloseUdpAsync().ConfigureAwait(false);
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
        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
        if (points.Count == 0)
            return SnetData.OperateResult.CreateSuccessResult("ok", result);

        // 逐点先解析地址与元素数：地址错/超限的点在发帧前拦下，逐点标坏，不连累同名好点。
        var plans = new List<ReadPlan>(points.Count);
        foreach (var point in points)
        {
            if (!EipAddress.TryParse(_basics.Dialect, point.AddressName, out var target, out var error))
            {
                result[point.Id] = Bad(point.Id, QualityType.DataTypeError, error);
                continue;
            }

            var elements = Math.Max(target.Elements, point.Elements);
            if (elements > EipConstants.MaxReadElements)
            {
                result[point.Id] = Bad(point.Id, QualityType.DataTypeError,
                    $"{point.AddressName}: {elements} elements exceed the {EipConstants.MaxReadElements}-element " +
                    "ReadTag limit (fragmented read is not supported in v1)");
                continue;
            }

            plans.Add(new ReadPlan(point, target with { Elements = elements }, elements));
        }

        // 同一标签/对象的多点位合并成一次读：不同标签无法合成一条 ReadTag，但重复引用
        // 同一标签（或同一数组的不同前缀）没必要各发一帧——读出最大元素数后各自切片。
        var groups = plans
            .GroupBy(p => GroupKey(p.Target), StringComparer.Ordinal)
            .Select(g => g.ToArray())
            .ToList();

        if (groups.Count == 0)
            return SnetData.OperateResult.CreateSuccessResult("ok", result);

        // 首次直读（未经 On）也要建会话：会话只在 On/Read/Write 建，漏掉会让「直接 Read
        // 一台新设备」这条最常见的路径永久拿到 Connection 失败。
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

        var linkFailures = 0;
        string? linkError = null;

        foreach (var members in groups)
        {
            var elements = members.Max(m => m.Elements);
            var target = members[0].Target with { Elements = elements };
            try
            {
                var (typeCode, valueBytes) = await ReadGroupAsync(target, elements, token).ConfigureAwait(false);
                foreach (var plan in members)
                {
                    try
                    {
                        result[plan.Point.Id] = ToAddressValue(DecodePoint(plan, typeCode, valueBytes.Span));
                    }
                    catch (DriverException ex)
                    {
                        result[plan.Point.Id] = Bad(plan.Point.Id, QualityMap.From(ex.Kind), ex.Message);
                    }
                    catch (Exception ex)
                    {
                        result[plan.Point.Id] = Bad(plan.Point.Id, QualityType.Exception, ex.Message);
                    }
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
                foreach (var plan in members)
                    result[plan.Point.Id] = Bad(plan.Point.Id, QualityMap.From(ex.Kind), ex.Message);
            }
            catch (DriverException ex)
            {
                // 点级失败（CIP status 0x05 → Address 等）：整组 (同一标签) 落对应质量。
                foreach (var plan in members)
                    result[plan.Point.Id] = Bad(plan.Point.Id, QualityMap.From(ex.Kind), ex.Message);
            }
            catch (Exception ex)
            {
                foreach (var plan in members)
                    result[plan.Point.Id] = Bad(plan.Point.Id, QualityType.Exception, ex.Message);
            }
        }

        // 所有分组都栽在链路级：这一轮读根本没发生，返回 Status=false 交上层重试，
        // 而不是把每个点记成坏值（那会污染缓存、误导界面）。
        if (groups.Count > 0 && linkFailures == groups.Count)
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

                // 用这次请求的地址名覆盖 Id：协议地址名会与内部 Id 分家。
                var point = write.Point with { Id = name };
                var value = DaqSession.ToDataValue(write.Value, point.DataType)
                            ?? throw new DriverException(ErrorKind.Internal, Protocol, "write",
                                "write value is empty");

                if (point.DataType.ElementType() == DataType.String)
                    throw DriverException.Unsupported(Protocol, "write",
                        $"CIP STRING is a structure; v1 does not write fixed-width strings ({point.AddressName})");

                if (!EipAddress.TryParse(_basics.Dialect, point.AddressName, out var target, out var error))
                    throw DriverException.Address(Protocol, "write", error);

                var elements = Math.Max(target.Elements, point.Elements);
                if (elements > EipConstants.MaxWriteElements)
                    throw DriverException.Address(Protocol, "write",
                        $"{point.AddressName}: {elements} elements exceed the {EipConstants.MaxWriteElements}-element " +
                        "WriteTag limit (fragmented write is not supported in v1)");

                var payload = EncodeValue(point, value, elements);
                await EnsureSessionAsync(token).ConfigureAwait(false);

                var cip = CipMessage.BuildWriteTag(target with { Elements = elements }, point.DataType, payload, elements);
                var reply = await SendRRDataAsync(cip, token).ConfigureAwait(false);
                if (!reply.IsOk)
                    throw CipStatus.ToException(reply.Status, "write_tag");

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
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult(
            "ethernet-ip-cip 不支持订阅（轮询采集）"));

    public override Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ok"));

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ethernet-ip-cip 无底层对象", null));

    // ── UCMM（UDP 裸 CIP）────────────────────────────────────────────────

    /// <summary>
    /// 发一条裸 CIP 报文到 UDP 端口并收裸 CIP 响应（本项目的 UCMM 路径：无 24 字节封装头、
    /// 无会话句柄）。公开给回环用例直接验证「不建会话也能读一点」这条路径。
    /// </summary>
    public async Task<CipReply> SendUcmmAsync(byte[] cip, CancellationToken token = default)
    {
        var stream = await EnsureUdpAsync(token).ConfigureAwait(false);
        await stream.WriteAsync(cip, token).ConfigureAwait(false);

        var buffer = new byte[UdpByteStream.MaxDatagram];
        using var cts = CancellationTokenSource.CreateLinkedTokenSource(token);
        cts.CancelAfter(_basics.ConnectTimeout);

        int n;
        try
        {
            n = await stream.ReadAsync(buffer, cts.Token).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (!token.IsCancellationRequested)
        {
            await CloseUdpAsync().ConfigureAwait(false);
            throw DriverException.Timeout(Protocol, "ucmm",
                $"no UCMM reply within {_basics.ConnectTimeout.TotalMilliseconds:0}ms");
        }

        Interlocked.Increment(ref _roundTrips);
        return CipMessage.ParseReply(buffer.AsSpan(0, n));
    }

    // ── 读分组 ──────────────────────────────────────────────────────────

    private readonly record struct ReadPlan(PointRef Point, EipTarget Target, int Elements);

    private async Task<(ushort TypeCode, ReadOnlyMemory<byte> ValueBytes)> ReadGroupAsync(
        EipTarget target, int elements, CancellationToken token)
    {
        var cip = CipMessage.BuildReadTag(target, elements);
        var reply = await SendRRDataAsync(cip, token).ConfigureAwait(false);
        if (!reply.IsOk)
            throw CipStatus.ToException(reply.Status, "read_tag");
        return CipMessage.SplitReadData(reply.Data);
    }

    /// <summary>
    /// 把一个点的切片解成 <see cref="RawSample"/>。
    ///
    /// 用回包里的**真实类型码**决定元素宽度与解码方式，而不是点位声明的类型：设备说这是
    /// DINT、点表却写 REAL，必须当场判地址错，不能拿 4 字节按 REAL 硬解出一个「看起来正常」
    /// 的浮点数。CIP 值是逐元素小端，故交给 <see cref="ValueCodec"/> 的 DCBA 逐元素反转，
    /// 把每个元素还原成大端后再按类型解释——不写第二份字节序。
    /// </summary>
    private static RawSample DecodePoint(ReadPlan plan, ushort typeCode, ReadOnlySpan<byte> valueBytes)
    {
        var point = plan.Point;
        var deviceType = CipTypes.DataTypeFor(typeCode);

        if (deviceType == DataType.String)
            throw DriverException.Unsupported(Protocol, "read_tag",
                $"{point.AddressName}: CIP STRING (0x{typeCode:X2}) is a structure; v1 does not decode it");

        if (point.DataType.ElementType() != deviceType)
            throw DriverException.Address(Protocol, "read_tag",
                $"{point.AddressName}: the device returned CIP type {deviceType} (0x{typeCode:X2}) " +
                $"but the point declares {point.DataType}");

        var elements = plan.Elements;

        if (deviceType == DataType.Bool)
        {
            if (valueBytes.Length < elements)
                throw DriverException.ProtocolError(Protocol, "read_tag",
                    $"{point.AddressName}: CIP BOOL reply carries {valueBytes.Length} bytes for {elements} element(s)");

            if (elements == 1)
                return new RawSample(point.Id, DataValue.Boolean(valueBytes[0] != 0), QualityType.Normal, null);

            var bools = new double[elements];
            for (var i = 0; i < elements; i++) bools[i] = valueBytes[i] != 0 ? 1d : 0d;
            return new RawSample(point.Id, DataValue.Numbers(point.DataType, bools), QualityType.Normal, null);
        }

        var width = ValueCodec.ElementBytes(point.DataType);
        var need = width * elements;
        if (valueBytes.Length < need)
            throw DriverException.ProtocolError(Protocol, "read_tag",
                $"{point.AddressName}: CIP reply carries {valueBytes.Length} value bytes, need {need} for " +
                $"{elements} x {point.DataType}");

        var slice = valueBytes[..need].ToArray();
        var value = ValueCodec.Decode(slice, point.DataType, DataFormat.DCBA, elements);
        return new RawSample(point.Id, value, QualityType.Normal, null);
    }

    /// <summary>
    /// 把点位值编码成 CIP 线上的小端元素序列。
    ///
    /// BOOL / USINT 是 1 字节、不遵循「16 位寄存器」口径，故单独处理；其余类型交给
    /// <see cref="ValueCodec"/>（DCBA 把大端逐元素反转成小端）。不使用 <c>ValueCodec</c>
    /// 的寄存器数推导来处理 BOOL/Byte，因为它按 16 位寄存器对齐，会多写一个 0 字节。
    /// </summary>
    private static byte[] EncodeValue(PointRef point, DataValue value, int elements)
    {
        var scalar = point.DataType.ElementType();

        if (scalar == DataType.Bool)
        {
            var bytes = new byte[Math.Max(1, elements)];
            if (value.Array is { } arr)
                for (var i = 0; i < bytes.Length && i < arr.Count; i++) bytes[i] = arr[i] != 0 ? (byte)1 : (byte)0;
            else
                bytes[0] = value.AsBool() ? (byte)1 : (byte)0;
            return bytes;
        }

        if (scalar == DataType.Byte)
        {
            var bytes = new byte[Math.Max(1, elements)];
            if (value.Array is { } arr)
                for (var i = 0; i < bytes.Length && i < arr.Count; i++) bytes[i] = (byte)arr[i];
            else
                bytes[0] = (byte)value.AsNumber();
            return bytes;
        }

        var width = ValueCodec.ElementBytes(point.DataType);
        var registers = (elements * width + 1) / 2;
        return ValueCodec.Encode(value, point.DataType, DataFormat.DCBA, registers);
    }

    private static string GroupKey(EipTarget t) =>
        $"{t.Dialect}|{t.Kind}|{t.TagPath}|{t.Class}|{t.Instance}|{t.Attribute}";

    // ── 会话与收发 ──────────────────────────────────────────────────────

    private async Task EnsureSessionAsync(CancellationToken token)
    {
        // 已有可用流 + 有效句柄就复用；对端关闭后下一次读自动重连，不依赖 TcpClient.Connected。
        if (_stream is { IsOpen: true } && _sessionHandle != 0) return;

        await CloseStreamAsync().ConfigureAwait(false);
        var stream = await ByteStreams.OpenAsync(_basics.ToChannel(), token).ConfigureAwait(false);
        try
        {
            _sessionHandle = await RegisterSessionAsync(stream, token).ConfigureAwait(false);
        }
        catch
        {
            try { await stream.DisposeAsync().ConfigureAwait(false); } catch { /* 关闭期异常忽略 */ }
            throw;
        }

        _stream = stream;
    }

    private async Task<uint> RegisterSessionAsync(IByteStream stream, CancellationToken token)
    {
        await stream.WriteAsync(EipSession.BuildRegisterRequest(), token).ConfigureAwait(false);
        var frame = await ReadFrameAsync(stream, token).ConfigureAwait(false);
        Interlocked.Increment(ref _roundTrips);

        var reply = EipSession.ParseRegisterResponse(frame);
        if (reply.SessionHandle == 0)
            throw DriverException.ProtocolError(Protocol, "register_session",
                "the device returned session handle 0");

        return reply.SessionHandle;
    }

    /// <summary>发一条 CIP 报文（包进 SendRRData），收回包并取出 CIP 响应。</summary>
    private async Task<CipReply> SendRRDataAsync(byte[] cip, CancellationToken token)
    {
        var stream = _stream ?? throw DriverException.Connection(Protocol, "send_rr_data",
            "connection is not open");
        if (_sessionHandle == 0)
            throw DriverException.Connection(Protocol, "send_rr_data", "no registered session");

        var frame = EipEncap.BuildSendRRData(cip, _sessionHandle, senderContext: 0);
        await stream.WriteAsync(frame, token).ConfigureAwait(false);

        var response = await ReadFrameAsync(stream, token).ConfigureAwait(false);
        Interlocked.Increment(ref _roundTrips);

        return CipMessage.ParseReply(EipEncap.CipPayloadOf(response));
    }

    /// <summary>先读 24B 头，再按头里的 Length 读命令数据；短读由流层按超时失败。</summary>
    private static async Task<byte[]> ReadFrameAsync(IByteStream stream, CancellationToken token)
    {
        var header = new byte[EipConstants.HeaderSize];
        await stream.ReadExactlyAsync(header, token).ConfigureAwait(false);

        var length = EipEncap.DataLength(header);
        var frame = new byte[EipConstants.HeaderSize + length];
        header.CopyTo(frame, 0);
        if (length > 0)
            await stream.ReadExactlyAsync(frame.AsMemory(EipConstants.HeaderSize, length), token).ConfigureAwait(false);

        return frame;
    }

    private async Task UnregisterAsync(CancellationToken token)
    {
        var stream = _stream;
        var handle = _sessionHandle;
        _sessionHandle = 0;
        if (stream is null || !stream.IsOpen || handle == 0) return;

        try
        {
            // UnRegisterSession 无响应：只发不等，失败也不该阻塞关闭。
            await stream.WriteAsync(EipSession.BuildUnregisterRequest(handle), token).ConfigureAwait(false);
        }
        catch
        {
            // 关闭期异常忽略：连接已经要拆掉，报错也没有可恢复的动作。
        }
    }

    private async Task CloseStreamAsync()
    {
        _sessionHandle = 0;
        var stream = Interlocked.Exchange(ref _stream, null);
        if (stream is null) return;

        try { await stream.DisposeAsync().ConfigureAwait(false); }
        catch { /* 关闭期异常忽略 */ }
    }

    private async Task<IByteStream> EnsureUdpAsync(CancellationToken token)
    {
        if (_udp is { IsOpen: true }) return _udp;

        await CloseUdpAsync().ConfigureAwait(false);
        _udp = await ByteStreams.OpenAsync(_basics.ToUdpChannel(), token).ConfigureAwait(false);
        return _udp;
    }

    private async Task CloseUdpAsync()
    {
        var stream = Interlocked.Exchange(ref _udp, null);
        if (stream is null) return;

        try { await stream.DisposeAsync().ConfigureAwait(false); }
        catch { /* 关闭期异常忽略 */ }
    }

    // ── 共用辅助 ────────────────────────────────────────────────────────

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