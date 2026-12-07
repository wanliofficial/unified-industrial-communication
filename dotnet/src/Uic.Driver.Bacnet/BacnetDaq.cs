using System.Collections.Concurrent;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Codec.Bacnet;
using Uic.Domain;
using Uic.Driver;
using Uic.Transport;

namespace Uic.Driver.Bacnet;

/// <summary>
/// BACnet/IP 主站驱动（Snet <c>IDaq</c> 形态）。
///
/// 与旧 <see cref="BacnetMasterDriver"/> 的关系：BVLC/NPDU 封拆帧、服务请求/响应、
/// invoke-id 配对、应用标签编解码这些线上语义完全不变；变的是地址入口。旧驱动由调度器
/// 把点位切成 <see cref="ReadSpan"/>；新驱动拿到一个 <c>Address</c>，每点的
/// <c>AddressExtendParam</c> 里装着完整 <see cref="PointRef"/>（对象类型/实例/属性都在这）。
///
/// 与 TCP 驱动的关键差别在会话层：BACnet/IP 跑在 UDP 上，没有「连接」，也没有字节流
/// 可以按长度切帧。因此不缓存会话状态（流被关就重开），每次读都发一个独立请求；
/// 一条数据报就是一条完整报文，读完整个数据报再解析。
///
/// 配对错了，点位质量仍是 good、读到的却是别的点位的值——这是本驱动最重要的正确性保证。
/// BAcnet 每个点位一个请求，没有「一个请求读多个点位」的能力（MultiRead=Unsupported）。
///
/// 明确不支持（与旧驱动一致，配置校验或运行期明确报错）：分段 ComplexAck、
/// ReadPropertyMultiple / COV 订阅 / 写优先级与数组索引、跨路由器（NPDU 控制字节固定 0）。
/// </summary>
public sealed class BacnetDaq : DaqAbstract<BacnetDaq, BacnetBasics>
{
    private const string Protocol = "bacnet";

    private readonly BacnetBasics _basics;

    private IByteStream? _stream;
    private byte _invokeId;
    private bool _connected;

    /// <summary>供 <c>InstanceAsync</c> 的 <c>new()</c> 约束使用；实际实例由带参构造创建。</summary>
    public BacnetDaq() : this(new BacnetBasics()) { }

    public BacnetDaq(BacnetBasics basics) => _basics = basics ?? new BacnetBasics();

    private TimeSpan Timeout => _basics.Timeout;

    // ── 连接 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 探活：Who-Is 广播 + 等 I-Am。
    ///
    /// 为什么不直接读一个属性——属性读要指定对象，而配置里没有「一定存在」的对象；
    /// Who-Is 只要求对面是个 BACnet 设备（协议规定必须响应的服务）。配了 deviceInstance
    /// 时核对实例号：同网段常有多台设备，回错一台同样是「通」。
    ///
    /// UDP 没有会话可建，所以 On 只是「证明这条链路能和一个设备对上话」，成功即视为连接可用。
    /// </summary>
    public override async Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        try
        {
            await ProbeAsync(token).ConfigureAwait(false);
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
            return SnetData.OperateResult.CreateFailureResult(ex.Message);
        }
    }

    private async Task ProbeAsync(CancellationToken ct)
    {
        var stream = await EnsureStreamAsync(ct).ConfigureAwait(false);

        await stream.WriteAsync(
            BacnetFrame.Build(BacnetApdu.BuildWhoIs(), broadcast: true), ct).ConfigureAwait(false);

        var deadline = DateTimeOffset.UtcNow + Timeout;

        while (DateTimeOffset.UtcNow < deadline)
        {
            var remaining = deadline - DateTimeOffset.UtcNow;
            var apdu = await ReceiveApduAsync(stream, remaining, ct).ConfigureAwait(false);
            if (apdu is null) continue;

            if (BacnetApdu.IsIAm(apdu))
            {
                var instance = BacnetApdu.ParseIAmDeviceInstance(apdu);
                if (_basics.DeviceInstance >= 0 && instance != _basics.DeviceInstance)
                    continue; // 同网段的另一台设备：不是我要的那台。

                return;
            }

            // 广播域上还可能有别的报文（其它主站的请求）。按协议类型跳过，不当成失败。
        }

        throw DriverException.Timeout(Protocol, "probe",
            _basics.DeviceInstance >= 0
                ? $"no I-Am from device {_basics.DeviceInstance} at {stream.Remote} within {Timeout.TotalMilliseconds:0}ms"
                : $"no I-Am from any device at {stream.Remote} within {Timeout.TotalMilliseconds:0}ms; " +
                  "check that the port is 47808/UDP and that a BACnet device answers Who-Is on this subnet");
    }

    public override async Task<SnetData.OperateResult> OffAsync(
        bool hardClose = false, CancellationToken token = default)
    {
        _connected = false;
        // Off 必须幂等：上层关链路、超时清理、重连前都可能各调一次。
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
        var linkFailures = 0;
        string? linkError = null;

        foreach (var point in points)
        {
            try
            {
                result[point.Id] = ToAddressValue(await ReadPointAsync(point, token).ConfigureAwait(false));
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (DriverException ex)
            {
                // 一个点位失败不拖垮整轮：地址/协议错误逐点标坏，保留其余好样本。
                if (ex.Kind is ErrorKind.Timeout or ErrorKind.Connection)
                {
                    // UDP 无连接：一次超时不一定代表链路断了，先把这次失败当链路级记下来，
                    // 只有所有点位都栽在链路级才返回 Status=false 交上层重试/熔断。
                    linkFailures++;
                    linkError ??= ex.Message;
                }

                result[point.Id] = Bad(point.Id, ToSnetQuality(QualityMap.From(ex.Kind)), ex.Message);
            }
            catch (Exception ex)
            {
                result[point.Id] = Bad(point.Id, SnetEnum.QualityType.Exception, ex.Message);
            }
        }

        // 所有点位都栽在链路级（超时/连接）：这一轮读根本没发生。返回 Status=false 让上层
        // 按链路故障处理，而不是把每个点记成坏值（那会污染缓存、误导界面）。
        if (points.Count > 0 && linkFailures == points.Count)
            return SnetData.OperateResult.CreateFailureResult(linkError ?? "read failed");

        return SnetData.OperateResult.CreateSuccessResult("ok", result);
    }

    private async Task<RawSample> ReadPointAsync(PointRef point, CancellationToken ct)
    {
        var id = BacnetObjectId.From(point.Address);
        var property = BacnetObjectId.PropertyOf(point.Address);
        var label = $"{id.Describe()} {BacnetConstants.DescribeProperty(property)}";

        var stream = await EnsureStreamAsync(ct).ConfigureAwait(false);

        var invokeId = NextInvokeId();
        var request = BacnetFrame.Build(
            BacnetApdu.BuildReadProperty(id, property, invokeId), broadcast: false);

        await stream.WriteAsync(request, ct).ConfigureAwait(false);

        var response = await AwaitResponseAsync(stream, invokeId, label, "read", ct).ConfigureAwait(false);
        var ack = BacnetApdu.ParseReadProperty(response, invokeId);

        if (!ack.Ok && ack.Kind != ErrorKind.Protocol)
            throw new DriverException(ack.Kind, Protocol, "read", $"{label}: {ack.Describe}");

        if (!ack.Ok)
            throw DriverException.ProtocolError(Protocol, "read", $"{label}: {ack.Describe}");

        var (tag, body, _) = BacnetTags.DecodeTag(ack.ValueWithTag);
        var value = BacnetTags.DecodeValue(tag, body, point.DataType);

        return new RawSample(point.Id, value, QualityType.Normal, null);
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

                // 用这次请求的地址名覆盖 Id：1c 起点位配置的协议地址名会与内部 Id 分家。
                var point = write.Point with { Id = name };

                var value = DaqSession.ToDataValue(write.Value, point.DataType)
                            ?? throw new DriverException(ErrorKind.Internal, Protocol, "write",
                                "write value is empty");

                await WritePointAsync(new WriteCommand(point, value), token).ConfigureAwait(false);

                // 写入成功契约是「Snet 的 SimpleAck 回来了」，值本身是原样回显。
                result[name] = new SnetData.AddressValue(
                    SnetEnum.QualityType.Normal, write.Value, null, null)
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

                result[name] = Bad(name, ToSnetQuality(QualityMap.From(ex.Kind)), ex.Message);
            }
            catch (Exception ex)
            {
                result[name] = Bad(name, SnetEnum.QualityType.Exception, ex.Message);
            }
        }

        return SnetData.OperateResult.CreateSuccessResult("ok", result);
    }

    private async Task WritePointAsync(WriteCommand cmd, CancellationToken ct)
    {
        var point = cmd.Point;
        var id = BacnetObjectId.From(point.Address);
        var property = BacnetObjectId.PropertyOf(point.Address);
        var label = $"{id.Describe()} {BacnetConstants.DescribeProperty(property)}";

        // 数组点位需要「属性标识符 + 数组索引」，本实现不带索引，写下去会写到整个数组上，
        // 设备要么报错要么只改第一个元素——两种结果都不是调用方想要的。
        if (point.IsArray)
            throw DriverException.Unsupported(Protocol, "encode",
                $"{label}: writing arrays is not supported by this build; write a scalar point instead");

        var valueWithTag = BacnetTags.EncodeValue(cmd.Value, point.DataType);

        var stream = await EnsureStreamAsync(ct).ConfigureAwait(false);

        var invokeId = NextInvokeId();
        var request = BacnetFrame.Build(
            BacnetApdu.BuildWriteProperty(id, property, valueWithTag, invokeId), broadcast: false);

        await stream.WriteAsync(request, ct).ConfigureAwait(false);

        var response = await AwaitResponseAsync(stream, invokeId, label, "write", ct).ConfigureAwait(false);
        var ack = BacnetApdu.ParseSimpleAck(response, invokeId, BacnetConstants.ServiceWriteProperty);

        if (!ack.Ok && ack.Kind != ErrorKind.Protocol)
            throw new DriverException(ack.Kind, Protocol, "write", $"{label}: {ack.Describe}");

        if (!ack.Ok)
            throw DriverException.ProtocolError(Protocol, "write", $"{label}: {ack.Describe}");
    }

    public override Task<SnetData.OperateResult> SubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("bacnet 不支持订阅（COV 未实现）"));

    public override Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateFailureResult("bacnet 不支持订阅（COV 未实现）"));

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("bacnet 无底层对象", null));

    // ── 报文收发 ────────────────────────────────────────────────────────

    /// <summary>
    /// 等到一条属于 <paramref name="invokeId"/> 的响应。迟到的响应必须丢弃重读，不能直接返回：
    /// UDP 上「上一条请求超时、它的响应晚到」是常态，把它当成这次的响应就会把 A 点的值写到
    /// B 点上，而质量仍是 good。超时用一条请求的时延预算，不是「等到某条匹配为止」——
    /// 否则一台不回包的设备会让整轮采集挂在这里。
    /// </summary>
    private async Task<byte[]> AwaitResponseAsync(
        IByteStream stream, byte invokeId, string label, string op, CancellationToken ct)
    {
        var deadline = DateTimeOffset.UtcNow + Timeout;
        var seenStray = 0;

        while (DateTimeOffset.UtcNow < deadline)
        {
            var remaining = deadline - DateTimeOffset.UtcNow;
            var apdu = await ReceiveApduAsync(stream, remaining, ct).ConfigureAwait(false);
            if (apdu is null) continue;

            if (MatchesInvokeId(apdu, invokeId)) return apdu;

            seenStray++;
        }

        throw DriverException.Timeout(Protocol, op,
            seenStray == 0
                ? $"{label}: no response within {Timeout.TotalMilliseconds:0}ms"
                : $"{label}: only {seenStray} response(s) with a different invoke-id arrived within " +
                  $"{Timeout.TotalMilliseconds:0}ms");
    }

    /// <summary>
    /// 判断一条响应是否属于本次请求。I-Am 与 Reject 没有 invoke-id 配对语义
    /// （Reject 有，但拒绝本身就说明请求没被接受，交给上层解析报错更清楚）。
    /// </summary>
    private static bool MatchesInvokeId(ReadOnlySpan<byte> apdu, byte invokeId)
    {
        if (apdu.Length < 2) return false;

        var pduType = (byte)(apdu[0] & 0xF0);
        return pduType is BacnetConstants.ApduComplexAck
            or BacnetConstants.ApduSimpleAck
            or BacnetConstants.ApduError
            ? apdu[1] == invokeId
            : pduType == BacnetConstants.ApduReject;
    }

    /// <summary>
    /// 收一条数据报并取出 APDU。UDP 一次读就是一条完整报文，缓冲区必须给到数据报上限；
    /// 给小了内核会静默丢弃多余字节，解析出来的是一条被截断的帧——长度校验会通过，
    /// 但属性值已经少了一截。读超时由调用方的时延预算决定，不由流层。
    /// </summary>
    private static async Task<byte[]?> ReceiveApduAsync(
        IByteStream stream, TimeSpan budget, CancellationToken ct)
    {
        using var cts = CancellationTokenSource.CreateLinkedTokenSource(ct);
        cts.CancelAfter(budget);

        var buffer = new byte[UdpByteStream.MaxDatagram];
        int received;
        try
        {
            received = await stream.ReadAsync(buffer, cts.Token).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (!ct.IsCancellationRequested)
        {
            // 预算内没等到数据报：交给上层的 deadline 循环按错误类/诊断消息收尾。
            return null;
        }

        if (received <= 0) return null;

        var frame = buffer.AsSpan(0, received);

        // 广播域上会收到别的协议流量（BVLL 类型不是 0x81）。这不是错误，跳过即可。
        if (frame.Length < BacnetConstants.BvllHeaderLength || frame[0] != BacnetConstants.BvllTypeBacnetIp)
            return null;

        var payload = BacnetFrame.Payload(frame);
        return payload.IsEmpty ? null : payload.ToArray();
    }

    // ── 链路 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 取一条可用链路。UDP 没有会话状态，这里只处理「流被关了要重开」，不做握手——
    /// 探活就是发 Who-Is，读写直接发请求。
    /// </summary>
    private async Task<IByteStream> EnsureStreamAsync(CancellationToken ct)
    {
        if (_stream is { IsOpen: true }) return _stream;

        await CloseStreamAsync().ConfigureAwait(false);

        _stream = await ByteStreams.OpenAsync(_basics.ToChannel(), ct).ConfigureAwait(false);
        return _stream;
    }

    /// <summary>
    /// 取下一个 invoke-id。BACnet 的 invoke-id 是 0..255 的序号，只要求「在途请求内唯一」。
    /// 每请求递增；<c>0</c> 也合法，不跳过——跳过会让抓包时更难对齐。
    /// </summary>
    private byte NextInvokeId() => _invokeId++;

    private async Task CloseStreamAsync()
    {
        _connected = false;

        var stream = Interlocked.Exchange(ref _stream, null);
        if (stream is null) return;

        try { await stream.DisposeAsync().ConfigureAwait(false); }
        catch { /* 关闭期异常忽略：连接已经拆掉，报错也没有可恢复的动作 */ }
    }

    // ── 点位 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 从 <c>AddressExtendParam</c> 取回完整点位。取不到的点（例如调用方只用
    /// <c>AddressName</c> 构造了 Address）不猜、也不发帧，由上层看到「无数据」。
    /// </summary>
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

    // ── 映射 ────────────────────────────────────────────────────────────

    private static SnetData.AddressValue ToAddressValue(RawSample sample)
        => new(ToSnetQuality(sample.Quality), sample.Value, null, sample.Error)
        {
            AddressName = sample.PointId,
        };

    /// <summary>
    /// 引擎侧 6 态 <c>QualityType</c> → Snet 的 <c>QualityType</c>。Normal / DataTypeError
    /// 原样保留，其余一律收敛到 <c>Exception</c>：这样「点表配错」不会和「设备离线」
    /// 一起参与熔断，而 None/Parse* 这些南向没有的档不会漏进采集结果。
    /// </summary>
    private static SnetEnum.QualityType ToSnetQuality(QualityType quality) => quality switch
    {
        QualityType.Normal => SnetEnum.QualityType.Normal,
        QualityType.DataTypeError => SnetEnum.QualityType.DataTypeError,
        _ => SnetEnum.QualityType.Exception,
    };

    private static SnetData.AddressValue Bad(string name, SnetEnum.QualityType quality, string? message)
        => new(quality, null, null, message) { AddressName = name };
}