using System.Collections.Concurrent;
using System.Threading.Channels;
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
/// 与旧 BACnet 主站驱动的关系：BVLC/NPDU 封拆帧、服务请求/响应、
/// invoke-id 配对、应用标签编解码这些线上语义完全不变；变的是地址入口。旧驱动由调度器
/// 把点位切成读窗口；1c 起直接拿到一个 <c>Address</c>，每点的
/// <c>AddressExtendParam</c> 里装着完整 <see cref="PointRef"/>（对象类型/实例/属性都在这）。
///
/// 与 TCP 驱动的关键差别在会话层：BACnet/IP 跑在 UDP 上，没有「连接」，也没有字节流
/// 可以按长度切帧；一条数据报就是一条完整报文。为了让「随时到达、不与某个请求成对」的报文
/// （I-Am、COV 通知、分段响应的后续段）也能被处理，收发不再「请求内自收」：链路一打开就起
/// 一个常驻接收泵，按 invoke-id 把响应交给对应的在途请求，其余按类型分发。
///
/// 配对错了，点位质量仍是 good、读到的却是别的点位的值——这是本驱动最重要的正确性保证。
/// 泵只把响应交给在 <c>_pending</c> 里登记过的 invoke-id；迟到的响应（对应请求已超时移除）
/// 一律当杂包丢弃，绝不当成下一次请求的值。
/// </summary>
public sealed class BacnetDaq : DaqAbstract<BacnetDaq, BacnetBasics>
{
    private const string Protocol = "bacnet";

    private readonly BacnetBasics _basics;

    /// <summary>在途请求表：invoke-id → 等待中的响应。泵按这个表路由。</summary>
    private readonly ConcurrentDictionary<byte, PendingRequest> _pending = new();

    /// <summary>I-Am 收件箱：探活从 pump 里异步取，不与某个确认请求成对。</summary>
    private readonly System.Threading.Channels.Channel<byte[]> _iAm =
        System.Threading.Channels.Channel.CreateUnbounded<byte[]>();

    /// <summary>串行化「登记 pending + 写数据报」：响应不能在登记之前到达。</summary>
    private readonly SemaphoreSlim _sendLock = new(1, 1);

    /// <summary>串行化「开流 + 起泵」：两个线程同时发现流没开时不能各起一个泵。</summary>
    private readonly SemaphoreSlim _linkLock = new(1, 1);

    private IByteStream? _stream;
    private byte _invokeId;
    private volatile bool _connected;

    private CancellationTokenSource? _pumpCts;
    private Task? _pumpTask;

    /// <summary>收到的、不属于任何在途请求的响应计数。仅用于超时诊断。</summary>
    private long _strayCount;

    /// <summary>供 <c>InstanceAsync</c> 的 <c>new()</c> 约束使用；实际实例由带参构造创建。</summary>
    public BacnetDaq() : this(new BacnetBasics()) { }

    public BacnetDaq(BacnetBasics basics) => _basics = basics ?? new BacnetBasics();

    private TimeSpan Timeout => _basics.Timeout;

    /// <summary>一条在途请求：响应完成它，分段响应则挂一个重组器逐段喂入。</summary>
    private sealed class PendingRequest
    {
        public TaskCompletionSource<byte[]> Result { get; } =
            new(TaskCreationOptions.RunContinuationsAsynchronously);

        /// <summary>分段响应重组器；首段到达时按段头里的服务码懒创建，普通响应为 null。</summary>
        public BacnetSegmentAssembler? Segments { get; set; }

        /// <summary>最近一次活动时刻（<see cref="Environment.TickCount64"/>）。每收一段就刷新，超时按它续期。</summary>
        public long LastActivityTicks;
    }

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

        // 丢掉上一次探活残留的 I-Am：否则「还没发 Who-Is 就又等到旧的那条」，
        // 设备其实已经下线也会被判定为在线。
        while (_iAm.Reader.TryRead(out _)) { }

        await SendRawAsync(stream, BacnetFrame.Build(BacnetApdu.BuildWhoIs(), broadcast: true), ct)
            .ConfigureAwait(false);

        var deadline = Environment.TickCount64 + (long)Timeout.TotalMilliseconds;

        while (Environment.TickCount64 < deadline)
        {
            if (_iAm.Reader.TryRead(out var apdu))
            {
                int instance;
                try { instance = BacnetApdu.ParseIAmDeviceInstance(apdu); }
                catch (DriverException) { continue; }

                if (_basics.DeviceInstance >= 0 && instance != _basics.DeviceInstance)
                    continue; // 同网段的另一台设备：不是我要的那台。

                return;
            }

            var remaining = deadline - Environment.TickCount64;
            var delay = (int)Math.Min(remaining, 20);
            if (delay <= 0) break;
            await Task.Delay(delay, ct).ConfigureAwait(false);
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
        await StopPumpAsync().ConfigureAwait(false);
        ClearPending();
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
        var address = point.Address;
        var objectId = BacnetObjectId.From(address);
        var property = BacnetObjectId.PropertyOf(address);
        var label = $"{objectId.Describe()} {BacnetConstants.DescribeProperty(property)}";
        if (address.PropIndex >= 0) label += $" [{address.PropIndex}]";

        // 写优先级只对写有意义；读带优先级说明点表把第 6 段写错了。
        if (address.WritePriority > 0)
            throw DriverException.Address(Protocol, "read",
                $"{label}: a write priority is meaningless when reading; remove the 6th address segment");

        // 声明为数组的点不能再带元素索引：两者对「要几个值」的说法互相矛盾，
        // 猜一个（读整段或读第一个元素）都会把错值标成 good。
        if (point.IsArray && address.PropIndex >= 0)
            throw DriverException.Address(Protocol, "read",
                $"{label}: an array point cannot also carry an element index; " +
                "declare a scalar point for a single element");

        var request = await SendRequestAsync(
            invokeId => BacnetApdu.BuildReadProperty(objectId, property, address.PropIndex, invokeId),
            label, "read", ct).ConfigureAwait(false);

        // 回包的数组索引必须与请求一致：设备忽略索引回整段时，不能拿第一个元素冒充第 2 个。
        var ack = BacnetApdu.ParseReadProperty(request.Apdu, request.InvokeId, address.PropIndex);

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
        var address = point.Address;
        var objectId = BacnetObjectId.From(address);
        var property = BacnetObjectId.PropertyOf(address);
        var label = $"{objectId.Describe()} {BacnetConstants.DescribeProperty(property)}";
        if (address.PropIndex >= 0) label += $" [{address.PropIndex}]";

        // 数组点位需要「属性标识符 + 数组索引」。声明成数组（Count>1）却没有索引时，
        // 写下去会落在整个数组属性上：设备要么报错要么只改第一个元素，两种都不是调用方想要的。
        // 这条守卫放在建链路之前：纯构造即可拒绝，不依赖对端在线。
        if (point.IsArray && address.PropIndex < 0)
            throw DriverException.Unsupported(Protocol, "encode",
                $"{label}: writing a whole array is not supported by this build; " +
                "write a scalar point or address a single element");

        var valueWithTag = BacnetTags.EncodeValue(cmd.Value, point.DataType);

        var request = await SendRequestAsync(
            invokeId => BacnetApdu.BuildWriteProperty(
                objectId, property, address.PropIndex, address.WritePriority, valueWithTag, invokeId),
            label, "write", ct).ConfigureAwait(false);

        var ack = BacnetApdu.ParseSimpleAck(
            request.Apdu, request.InvokeId, BacnetConstants.ServiceWriteProperty);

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

    // ── 收发：常驻接收泵 + 按 invoke-id 路由 ─────────────────────────────

    /// <summary>一次请求的配对结果：实际用的 invoke-id 与设备回的那条 APDU。</summary>
    private readonly record struct RequestOutcome(byte InvokeId, byte[] Apdu);

    /// <summary>
    /// 发一条确认请求并等到它的响应。
    ///
    /// 三件事必须原子地做：挑一个不在途的 invoke-id、登记 pending、发出去。反过来的话
    /// 响应可能先到、在登记之前被当成杂包扔掉。等待期间每 50 ms 看一次进展：分段响应
    /// 每收一段都会刷新 <see cref="PendingRequest.LastActivityTicks"/>，据此把 deadline
    /// 往后推；没有进展就按一条请求的时延预算超时，不会「等到某条匹配为止」。
    /// </summary>
    private async Task<RequestOutcome> SendRequestAsync(
        Func<byte, byte[]> buildApdu, string label, string op, CancellationToken ct)
    {
        var stream = await EnsureStreamAsync(ct).ConfigureAwait(false);

        PendingRequest pending;
        byte invokeId;

        await _sendLock.WaitAsync(ct).ConfigureAwait(false);
        try
        {
            invokeId = NextInvokeIdLocked();
            pending = new PendingRequest();
            Volatile.Write(ref pending.LastActivityTicks, Environment.TickCount64);
            _pending[invokeId] = pending;

            var frame = BacnetFrame.Build(buildApdu(invokeId), broadcast: false);
            await stream.WriteAsync(frame, ct).ConfigureAwait(false);
        }
        finally
        {
            _sendLock.Release();
        }

        var strayBefore = Interlocked.Read(ref _strayCount);
        var timeoutMs = (long)Timeout.TotalMilliseconds;
        var deadline = Environment.TickCount64 + timeoutMs;

        try
        {
            while (true)
            {
                if (pending.Result.Task.IsCompleted)
                    return new RequestOutcome(invokeId, await pending.Result.Task.ConfigureAwait(false));

                var remaining = deadline - Environment.TickCount64;
                if (remaining <= 0)
                {
                    var strays = Interlocked.Read(ref _strayCount) - strayBefore;
                    throw DriverException.Timeout(Protocol, op,
                        strays == 0
                            ? $"{label}: no response within {Timeout.TotalMilliseconds:0}ms"
                            : $"{label}: only {strays} response(s) with a different invoke-id arrived within " +
                              $"{Timeout.TotalMilliseconds:0}ms");
                }

                var wait = (int)Math.Min(remaining, 50);
                var completed = await Task.WhenAny(
                    pending.Result.Task, Task.Delay(wait, ct)).ConfigureAwait(false);

                if (completed == pending.Result.Task)
                    return new RequestOutcome(invokeId, await pending.Result.Task.ConfigureAwait(false));

                // 有进展（分段每收一段都会刷新）就把 deadline 推到 now + Timeout；
                // 没有进展时 LastActivityTicks 停在登记时刻，deadline 不动，正常超时。
                var activityDeadline = Volatile.Read(ref pending.LastActivityTicks) + timeoutMs;
                if (activityDeadline > deadline) deadline = activityDeadline;
            }
        }
        finally
        {
            _pending.TryRemove(invokeId, out _);
        }
    }

    private void StartPump(IByteStream stream)
    {
        var cts = new CancellationTokenSource();
        _pumpCts = cts;
        _pumpTask = Task.Run(() => PumpLoopAsync(stream, cts.Token));
    }

    private async Task PumpLoopAsync(IByteStream stream, CancellationToken ct)
    {
        try
        {
            while (!ct.IsCancellationRequested)
            {
                byte[]? apdu;
                try
                {
                    apdu = await ReceiveApduAsync(stream, ct).ConfigureAwait(false);
                }
                catch (OperationCanceledException)
                {
                    return;
                }
                catch (Exception ex)
                {
                    // 读数据报失败＝链路级故障：本轮所有在途请求都不能再等。
                    FailAllPending(new DriverException(ErrorKind.Connection, Protocol, "read",
                        $"BACnet link read failed: {ex.Message}", inner: ex));
                    return;
                }

                if (apdu is null) continue;
                Dispatch(stream, apdu, ct);
            }
        }
        finally
        {
            _connected = false;
            // 泵退出（关流/取消/读失败）后，任何还在等响应的请求都不会再来包了。
            FailAllPending(new DriverException(ErrorKind.Connection, Protocol, "read",
                "BACnet link closed before a response arrived"));
        }
    }

    /// <summary>把一条 APDU 按类型分发：I-Am、COV、分段、确认响应，其余丢弃。</summary>
    private void Dispatch(IByteStream stream, byte[] apdu, CancellationToken ct)
    {
        if (BacnetApdu.IsIAm(apdu))
        {
            _iAm.Writer.TryWrite(apdu);
            return;
        }

        if (apdu.Length < 2) return;
        var pduType = (byte)(apdu[0] & 0xF0);

        if (pduType == BacnetConstants.ApduUnconfirmedRequest)
        {
            // 未确认 COV 通知（任务 6 只占位，任务 10 填实现）。
            DispatchCov(apdu);
            return;
        }

        if (pduType == BacnetConstants.ApduComplexAck && (apdu[0] & BacnetConstants.ApduSegmented) != 0)
        {
            HandleSegment(stream, apdu, ct);
            return;
        }

        if (pduType is BacnetConstants.ApduComplexAck
            or BacnetConstants.ApduSimpleAck
            or BacnetConstants.ApduError
            or BacnetConstants.ApduReject)
        {
            var invokeId = apdu[1];
            if (_pending.TryGetValue(invokeId, out var pending))
            {
                Volatile.Write(ref pending.LastActivityTicks, Environment.TickCount64);
                pending.Result.TrySetResult(apdu);
            }
            else
            {
                // 迟到的响应（对应请求已超时移除）：绝不当成别的请求的值。
                Interlocked.Increment(ref _strayCount);
            }
        }
    }

    /// <summary>分段 ComplexAck：喂给对应 pending 的重组器，回 SegmentACK，末段完成请求。</summary>
    private void HandleSegment(IByteStream stream, byte[] apdu, CancellationToken ct)
    {
        if (apdu.Length < 5) return;

        var invokeId = apdu[1];
        if (!_pending.TryGetValue(invokeId, out var pending))
        {
            Interlocked.Increment(ref _strayCount);
            return;
        }

        var service = apdu[2];
        pending.Segments ??= new BacnetSegmentAssembler(invokeId, service);

        if (!pending.Segments.TryAccept(apdu, out var step))
        {
            pending.Result.TrySetException(
                new DriverException(ErrorKind.Protocol, Protocol, "read", step.Error!));
            return;
        }

        Volatile.Write(ref pending.LastActivityTicks, Environment.TickCount64);

        if (step.Complete)
        {
            pending.Result.TrySetResult(step.Reassembled!);
        }
        else if (step.AckToSend is not null)
        {
            _ = SendSegmentAckAsync(stream, step.AckToSend, ct);
        }
    }

    private async Task SendSegmentAckAsync(IByteStream stream, byte[] apdu, CancellationToken ct)
    {
        try
        {
            await SendRawAsync(stream, BacnetFrame.Build(apdu, broadcast: false), ct).ConfigureAwait(false);
        }
        catch
        {
            // 段确认发不出去，对端会在它的窗口超时后停发，最终由本端请求超时暴露。
        }
    }

    /// <summary>收到一条未确认 COV 通知。任务 6 只占位；任务 10 接入订阅分发。</summary>
    private void DispatchCov(byte[] apdu)
    {
        _ = apdu; // 任务 6 行为不变：COV 尚未接入，丢弃。
    }

    /// <summary>收一条数据报并取出 APDU。读失败向上抛；非 BACnet/BVLL 帧返回 null 让泵继续。</summary>
    private static async Task<byte[]?> ReceiveApduAsync(IByteStream stream, CancellationToken ct)
    {
        var buffer = new byte[UdpByteStream.MaxDatagram];
        var received = await stream.ReadAsync(buffer, ct).ConfigureAwait(false);
        if (received <= 0) return null;

        var frame = buffer.AsSpan(0, received);

        // 广播域上会收到别的协议流量（BVLL 类型不是 0x81）。这不是错误，跳过即可。
        if (frame.Length < BacnetConstants.BvllHeaderLength || frame[0] != BacnetConstants.BvllTypeBacnetIp)
            return null;

        var payload = BacnetFrame.Payload(frame);
        return payload.IsEmpty ? null : payload.ToArray();
    }

    private async Task SendRawAsync(IByteStream stream, byte[] frame, CancellationToken ct)
    {
        await _sendLock.WaitAsync(ct).ConfigureAwait(false);
        try
        {
            await stream.WriteAsync(frame, ct).ConfigureAwait(false);
        }
        finally
        {
            _sendLock.Release();
        }
    }

    private async Task StopPumpAsync()
    {
        var cts = Interlocked.Exchange(ref _pumpCts, null);
        cts?.Cancel();

        var task = Interlocked.Exchange(ref _pumpTask, null);
        if (task is not null)
        {
            try { await task.ConfigureAwait(false); }
            catch { /* 关闭期异常忽略：链路已经要拆掉，报错也没有可恢复的动作 */ }
        }

        cts?.Dispose();
    }

    private void FailAllPending(Exception ex)
    {
        foreach (var key in _pending.Keys)
        {
            if (_pending.TryRemove(key, out var pending))
                pending.Result.TrySetException(ex);
        }
    }

    private void ClearPending()
    {
        foreach (var key in _pending.Keys)
        {
            if (_pending.TryRemove(key, out var pending))
                pending.Result.TrySetException(new DriverException(
                    ErrorKind.Connection, Protocol, "read", "BACnet link closed"));
        }
    }

    // ── 链路 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 取一条可用链路。UDP 没有会话状态，这里只处理「流被关了要重开」并保证接收泵只起一次；
    /// 探活就是发 Who-Is，读写直接发请求。
    /// </summary>
    private async Task<IByteStream> EnsureStreamAsync(CancellationToken ct)
    {
        if (_stream is { IsOpen: true }) return _stream;

        await _linkLock.WaitAsync(ct).ConfigureAwait(false);
        try
        {
            if (_stream is { IsOpen: true }) return _stream;

            await StopPumpAsync().ConfigureAwait(false);
            await CloseStreamAsync().ConfigureAwait(false);

            var stream = await ByteStreams.OpenAsync(_basics.ToChannel(), ct).ConfigureAwait(false);
            _stream = stream;
            StartPump(stream);
            return stream;
        }
        finally
        {
            _linkLock.Release();
        }
    }

    /// <summary>
    /// 取下一个 invoke-id。BACnet 的 invoke-id 是 0..255 的序号，只要求「在途请求内唯一」。
    /// 每请求递增；必须跳过仍在 <c>_pending</c> 里的 id，否则新请求会覆盖前一个的等待者。
    /// 调用方须持有 <see cref="_sendLock"/>。
    /// </summary>
    private byte NextInvokeIdLocked()
    {
        for (var attempt = 0; attempt < 256; attempt++)
        {
            var id = _invokeId++;
            if (!_pending.ContainsKey(id)) return id;
        }

        throw DriverException.ProtocolError(Protocol, "encode",
            "all 256 BACnet invoke-ids are in flight; the link is not returning responses");
    }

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
