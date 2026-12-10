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
    private readonly object _covLock = new();

    private IByteStream? _stream;
    private byte _invokeId;
    private volatile bool _connected;

    private CancellationTokenSource? _pumpCts;
    private Task? _pumpTask;

    /// <summary>收到的、不属于任何在途请求的响应计数。仅用于超时诊断。</summary>
    private long _strayCount;

    /// <summary>
    /// 本实例是否已被证伪「RPM 不支持」：设备 Reject 或回 services 类错误后置位，
    /// 之后同对象的批量读直接逐点回退，不再每次都先撞一条 Reject。
    /// </summary>
    private volatile bool _rpmUnsupported;

    /// <summary>本连接唯一的活动 COV 订阅；通知泵只读这份已预先登记的索引。</summary>
    private CovState? _cov;

    /// <summary>subscriberProcessIdentifier 每连接从 1 分配，0 留作未初始化哨兵。</summary>
    private ushort _nextSubscriberProcessId = 1;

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

    /// <summary>单个活动 COV 订阅：按对象去重发送请求，按属性/数组索引把通知映射回点位。</summary>
    private sealed class CovState
    {
        public CovState(
            ushort subscriberProcessId,
            List<BacnetObjectId> objects,
            Dictionary<(int Type, int Instance, int Property, int Index), List<PointRef>> byValue)
        {
            SubscriberProcessId = subscriberProcessId;
            Objects = objects;
            ByValue = byValue;
        }

        public ushort SubscriberProcessId { get; }
        public IReadOnlyList<BacnetObjectId> Objects { get; }
        public IReadOnlyDictionary<(int Type, int Instance, int Property, int Index), List<PointRef>> ByValue { get; }
        public volatile bool Established;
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
        var cov = Volatile.Read(ref _cov);
        if (cov is not null)
        {
            cov.Established = false;
            await UnsubscribeCovObjectsAsync(cov, CancellationToken.None).ConfigureAwait(false);
            ClearCovState(cov);
        }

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

        // 按对象分组：ReadPropertyMultiple 一次读「同一个对象的多个属性」，跨对象无法合并。
        // 组内 ≥2 个点自动批量；单点组仍走逐点 ReadProperty，与原先行为一致。
        foreach (var group in GroupByObject(points, result))
        {
            var (groupLinkFailures, groupLinkError) =
                await ReadGroupAsync(group, result, token).ConfigureAwait(false);
            linkFailures += groupLinkFailures;
            linkError ??= groupLinkError;
        }

        // 所有点位都栽在链路级（超时/连接）：这一轮读根本没发生。返回 Status=false 让上层
        // 按链路故障处理，而不是把每个点记成坏值（那会污染缓存、误导界面）。
        if (points.Count > 0 && linkFailures == points.Count)
            return SnetData.OperateResult.CreateFailureResult(linkError ?? "read failed");

        return SnetData.OperateResult.CreateSuccessResult("ok", result);
    }

    /// <summary>把点位按对象标识符分组，保持入参顺序（组间、组内都按点位声明顺序）。</summary>
    private static List<List<PointRef>> GroupByObject(
        IReadOnlyList<PointRef> points,
        ConcurrentDictionary<string, SnetData.AddressValue> result)
    {
        var groups = new List<List<PointRef>>();
        var index = new Dictionary<BacnetObjectId, List<PointRef>>();

        foreach (var point in points)
        {
            try
            {
                var objectId = BacnetObjectId.From(point.Address);
                if (!index.TryGetValue(objectId, out var group))
                {
                    group = new List<PointRef>();
                    index[objectId] = group;
                    groups.Add(group);
                }
                group.Add(point);
            }
            catch (DriverException ex)
            {
                // 组键解析发生在网络请求之前，但仍按旧的逐点语义回报配置错误，
                // 不能让一个坏地址中断整批 ReadAsync。
                result[point.Id] = Bad(point.Id, ToSnetQuality(QualityMap.From(ex.Kind)), ex.Message);
            }
            catch (Exception ex)
            {
                result[point.Id] = Bad(point.Id, SnetEnum.QualityType.Exception, ex.Message);
            }
        }

        return groups;
    }

    /// <summary>
    /// 读一个对象的全部点位：≥2 个有效点且允许 RPM 时一条或多条 RPM，否则逐点 ReadProperty。
    ///
    /// 返回本组里「栽在链路级」的点数与首条链路错误，供调用方判断整轮是否根本没发生。
    /// </summary>
    private async Task<(int LinkFailures, string? LinkError)> ReadGroupAsync(
        IReadOnlyList<PointRef> group,
        ConcurrentDictionary<string, SnetData.AddressValue> result,
        CancellationToken ct)
    {
        var linkFailures = 0;
        string? linkError = null;

        // 先逐点做纯构造的地址校验（读带优先级、数组点又带索引）：
        // 这些点根本不该进 RPM，否则「批量」会把一个配置错误混进一次协议请求。
        var valid = new List<PointRef>(group.Count);
        foreach (var point in group)
        {
            try
            {
                ValidateReadPoint(point);
                valid.Add(point);
            }
            catch (DriverException ex)
            {
                result[point.Id] = Bad(point.Id, ToSnetQuality(QualityMap.From(ex.Kind)), ex.Message);
            }
        }

        if (valid.Count == 0) return (0, null);

        var useRpm = valid.Count >= 2 && !_rpmUnsupported && _basics.RpmMode != "off";
        if (!useRpm)
        {
            foreach (var point in valid)
                (linkFailures, linkError) =
                    await ReadOneAsync(point, result, linkFailures, linkError, ct).ConfigureAwait(false);
            return (linkFailures, linkError);
        }

        var objectId = BacnetObjectId.From(valid[0].Address);

        // 同一 (property, index) 被多个点位引用时只请求一次，回填时按同一键共享。
        var refs = new List<(int Property, int Index)>(valid.Count);
        var seen = new HashSet<(int Property, int Index)>();
        foreach (var point in valid)
        {
            var key = (BacnetObjectId.PropertyOf(point.Address), point.Address.PropIndex);
            if (seen.Add(key)) refs.Add(key);
        }

        RpmGroupOutcome outcome;
        try
        {
            outcome = await ReadObjectRpmAsync(objectId, refs, ct).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
            throw;
        }
        catch (DriverException ex)
        {
            // 组级链路失败（超时/连接）：本组每个有效点都按同一错误标坏。
            ApplyGroupFailure(valid, result, ex);
            return ex.Kind is ErrorKind.Timeout or ErrorKind.Connection
                ? (valid.Count, ex.Message)
                : (0, null);
        }

        if (outcome.Unsupported)
        {
            if (_basics.RpmMode == "require")
            {
                // require：不回退到 ReadProperty，逐点报「本应支持却没支持」。
                foreach (var point in valid)
                    result[point.Id] = Bad(point.Id, SnetEnum.QualityType.Exception,
                        $"ReadPropertyMultiple is required (labels.rpm=require) but the device " +
                        $"rejected it: {outcome.Error?.Message ?? "rejected"}");
                return (0, null);
            }

            // auto：记住本实例不支持，本组回退到逐点读。
            _rpmUnsupported = true;
            foreach (var point in valid)
                (linkFailures, linkError) =
                    await ReadOneAsync(point, result, linkFailures, linkError, ct).ConfigureAwait(false);
            return (linkFailures, linkError);
        }

        if (outcome.Error is not null)
        {
            // 组级非「不支持」错误（如未知对象）：整组共享同一个原因，不做逐点回退。
            ApplyGroupFailure(valid, result, outcome.Error);
            return outcome.Error.Kind is ErrorKind.Timeout or ErrorKind.Connection
                ? (valid.Count, outcome.Error.Message)
                : (0, null);
        }

        // 成功：按 (property, index) 回填。缺失或未命中索引 → 该点协议错，不猜别的值。
        foreach (var point in valid)
        {
            var property = BacnetObjectId.PropertyOf(point.Address);
            var key = (property, point.Address.PropIndex);

            if (!outcome.Properties.TryGetValue(key, out var prop))
            {
                result[point.Id] = Bad(point.Id, SnetEnum.QualityType.Exception,
                    $"ReadPropertyMultiple returned no result for " +
                    $"{BacnetConstants.DescribeProperty(property)}");
                continue;
            }

            if (!prop.Ok)
            {
                result[point.Id] = Bad(point.Id, ToSnetQuality(QualityMap.From(prop.Kind)), prop.Describe);
                continue;
            }

            try
            {
                var (tag, body, _) = BacnetTags.DecodeTag(prop.ValueWithTag!);
                var value = BacnetTags.DecodeValue(tag, body, point.DataType);
                result[point.Id] = ToAddressValue(new RawSample(point.Id, value, QualityType.Normal, null));
            }
            catch (Exception ex)
            {
                result[point.Id] = Bad(point.Id, SnetEnum.QualityType.Exception, ex.Message);
            }
        }

        return (0, null);
    }

    /// <summary>读单个点位并把结果写进 <paramref name="result"/>，返回累积的链路失败计数。</summary>
    private async Task<(int LinkFailures, string? LinkError)> ReadOneAsync(
        PointRef point,
        ConcurrentDictionary<string, SnetData.AddressValue> result,
        int linkFailures,
        string? linkError,
        CancellationToken ct)
    {
        try
        {
            result[point.Id] = ToAddressValue(await ReadPointAsync(point, ct).ConfigureAwait(false));
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
            throw;
        }
        catch (DriverException ex)
        {
            if (ex.Kind is ErrorKind.Timeout or ErrorKind.Connection)
            {
                linkFailures++;
                linkError ??= ex.Message;
            }
            result[point.Id] = Bad(point.Id, ToSnetQuality(QualityMap.From(ex.Kind)), ex.Message);
        }
        catch (Exception ex)
        {
            result[point.Id] = Bad(point.Id, SnetEnum.QualityType.Exception, ex.Message);
        }

        return (linkFailures, linkError);
    }

    private static void ApplyGroupFailure(
        IReadOnlyList<PointRef> points,
        ConcurrentDictionary<string, SnetData.AddressValue> result,
        DriverException ex)
    {
        foreach (var point in points)
            result[point.Id] = Bad(point.Id, ToSnetQuality(QualityMap.From(ex.Kind)), ex.Message);
    }

    /// <summary>
    /// 对同一个对象发一条或多条 RPM（按 APDU 预算分片），把所有属性结果合并成一张表。
    ///
    /// 任意一片返回「设备不支持」（Reject 或 services 类错误）→ <see cref="RpmGroupOutcome.Unsupported"/>；
    /// 其它组级失败（未知对象、坏包）→ <see cref="RpmGroupOutcome.Error"/>。
    /// </summary>
    private async Task<RpmGroupOutcome> ReadObjectRpmAsync(
        BacnetObjectId objectId,
        IReadOnlyList<(int Property, int Index)> refs,
        CancellationToken ct)
    {
        var properties = new Dictionary<(int Property, int Index), BacnetApdu.RpmPropertyResult>();

        foreach (var chunk in BuildRpmChunks(objectId, refs))
        {
            var request = await SendRequestAsync(
                invokeId => BacnetApdu.BuildReadPropertyMultiple(objectId, chunk, invokeId),
                $"{objectId.Describe()} rpm", "read", ct).ConfigureAwait(false);

            var ack = BacnetApdu.ParseReadPropertyMultiple(request.Apdu, request.InvokeId, objectId);

            if (!ack.Ok)
            {
                // Reject 或 services 类错误（class 5）＝设备不支持 RPM，需要回退；
                // 其余组级失败（未知对象、坏包）直接把原因交给整组。
                if (ack.Rejected || ack.ErrorClass == 5)
                    return RpmGroupOutcome.UnsupportedByDevice(
                        new DriverException(ack.Kind, Protocol, "read", ack.Describe));

                return RpmGroupOutcome.Failed(
                    new DriverException(ack.Kind, Protocol, "read", ack.Describe));
            }

            foreach (var r in ack.Results)
                properties[(r.Property, r.ArrayIndex)] = r;
        }

        return RpmGroupOutcome.Success(properties);
    }

    /// <summary>
    /// 按 APDU 预算（≤1000 字节，给 1024 的 max-APDU 留头）贪心分片。
    /// 一次请求里属性太多会超过设备可接收的 APDU；拆成多条 RPM 后结果按 (property, index) 合并。
    /// </summary>
    private static List<List<(int Property, int Index)>> BuildRpmChunks(
        BacnetObjectId objectId, IReadOnlyList<(int Property, int Index)> refs)
    {
        const int maxApduBytes = 1000;

        var chunks = new List<List<(int Property, int Index)>>();
        var current = new List<(int Property, int Index)>();

        foreach (var r in refs)
        {
            current.Add(r);
            if (current.Count > 1 &&
                BacnetApdu.BuildReadPropertyMultiple(objectId, current, 0).Length > maxApduBytes)
            {
                current.RemoveAt(current.Count - 1);
                chunks.Add(current);
                current = new List<(int Property, int Index)> { r };
            }
        }

        if (current.Count > 0) chunks.Add(current);
        return chunks;
    }

    /// <summary>RPM 分组读的结果：成功属性表、设备不支持、或组级错误。</summary>
    private readonly record struct RpmGroupOutcome(
        bool Unsupported,
        IReadOnlyDictionary<(int Property, int Index), BacnetApdu.RpmPropertyResult> Properties,
        DriverException? Error)
    {
        public static RpmGroupOutcome Success(
            IReadOnlyDictionary<(int Property, int Index), BacnetApdu.RpmPropertyResult> properties)
            => new(false, properties, null);

        public static RpmGroupOutcome UnsupportedByDevice(DriverException error)
            => new(true, new Dictionary<(int, int), BacnetApdu.RpmPropertyResult>(), error);

        public static RpmGroupOutcome Failed(DriverException error)
            => new(false, new Dictionary<(int, int), BacnetApdu.RpmPropertyResult>(), error);
    }

    private async Task<RawSample> ReadPointAsync(PointRef point, CancellationToken ct)
    {
        var address = point.Address;
        var objectId = BacnetObjectId.From(address);
        var property = BacnetObjectId.PropertyOf(address);
        var label = ReadLabel(objectId, property, address.PropIndex);

        ValidateReadPoint(point);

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

    /// <summary>
    /// 读点位的纯构造校验（不碰网络）：
    /// 读带写优先级、或声明为数组又带元素索引，都是点表错误，逐点拒绝为地址错误。
    /// </summary>
    private static void ValidateReadPoint(PointRef point)
    {
        var address = point.Address;
        var objectId = BacnetObjectId.From(address);
        var property = BacnetObjectId.PropertyOf(address);
        var label = ReadLabel(objectId, property, address.PropIndex);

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
    }

    private static string ReadLabel(BacnetObjectId objectId, int property, int arrayIndex)
    {
        var label = $"{objectId.Describe()} {BacnetConstants.DescribeProperty(property)}";
        if (arrayIndex >= 0) label += $" [{arrayIndex}]";
        return label;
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

    public override async Task<SnetData.OperateResult> SubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
    {
        var points = CollectPoints(address);
        if (points.Count == 0)
            return SnetData.OperateResult.CreateFailureResult("bacnet subscribe has no point metadata");

        CovState state;
        lock (_covLock)
        {
            if (_cov is not null)
                return SnetData.OperateResult.CreateFailureResult(
                    "bacnet already has an active COV subscription; unsubscribe it first");

            try
            {
                var subscriberProcessId = NextSubscriberProcessIdLocked();
                state = BuildCovState(points, subscriberProcessId);
                // 先发布索引，再发 SubscribeCOV：初始通知可能紧跟 SimpleAck 到达。
                Volatile.Write(ref _cov, state);
            }
            catch (DriverException ex)
            {
                return SnetData.OperateResult.CreateFailureResult(ex.Message);
            }
            catch (Exception ex)
            {
                return SnetData.OperateResult.CreateFailureResult(ex.Message);
            }
        }

        var attempted = new List<BacnetObjectId>();
        try
        {
            foreach (var objectId in state.Objects)
            {
                attempted.Add(objectId);
                await SendCovControlAsync(
                    state.SubscriberProcessId, objectId, unsubscribe: false, token).ConfigureAwait(false);
            }

            state.Established = true;
            return SnetData.OperateResult.CreateSuccessResult("subscribed");
        }
        catch (OperationCanceledException) when (token.IsCancellationRequested)
        {
            await UnsubscribeCovObjectsAsync(state, CancellationToken.None, attempted).ConfigureAwait(false);
            ClearCovState(state);
            throw;
        }
        catch (Exception ex)
        {
            // 一部分对象可能已成功订阅；尽力退订这些对象（也含 ACK 丢失的最后一次尝试），
            // 再清空索引，避免留下半活订阅。
            await UnsubscribeCovObjectsAsync(state, CancellationToken.None, attempted).ConfigureAwait(false);
            ClearCovState(state);
            return SnetData.OperateResult.CreateFailureResult(ex.Message);
        }
    }

    public override async Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
    {
        _ = address; // 一条活动订阅对应完整的输入点集，退订按原 state 的对象集合执行。
        var state = Volatile.Read(ref _cov);
        if (state is null)
            return SnetData.OperateResult.CreateSuccessResult("unsubscribed");

        state.Established = false;
        await UnsubscribeCovObjectsAsync(state, token).ConfigureAwait(false);
        ClearCovState(state);
        return SnetData.OperateResult.CreateSuccessResult("unsubscribed");
    }

    private ushort NextSubscriberProcessIdLocked()
    {
        var id = _nextSubscriberProcessId;
        _nextSubscriberProcessId = id == ushort.MaxValue ? (ushort)1 : (ushort)(id + 1);
        return id;
    }

    private static CovState BuildCovState(IReadOnlyList<PointRef> points, ushort subscriberProcessId)
    {
        var objects = new List<BacnetObjectId>();
        var seenObjects = new HashSet<BacnetObjectId>();
        var byValue = new Dictionary<(int Type, int Instance, int Property, int Index), List<PointRef>>();

        foreach (var point in points)
        {
            var address = point.Address;
            if (address.WritePriority > 0)
                throw DriverException.Address(Protocol, "subscribe",
                    $"{point.AddressName}: write priority is only valid for writes");
            if (address.PropIndex < -1)
                throw DriverException.Address(Protocol, "subscribe",
                    $"{point.AddressName}: array index must be -1 or greater");

            var objectId = BacnetObjectId.From(address);
            var property = BacnetObjectId.PropertyOf(address);
            if (seenObjects.Add(objectId)) objects.Add(objectId);

            var key = (objectId.Type, objectId.Instance, property, address.PropIndex);
            if (!byValue.TryGetValue(key, out var matches))
            {
                matches = new List<PointRef>();
                byValue[key] = matches;
            }
            matches.Add(point);
        }

        return new CovState(subscriberProcessId, objects, byValue);
    }

    private async Task SendCovControlAsync(
        ushort subscriberProcessId, BacnetObjectId objectId, bool unsubscribe, CancellationToken ct)
    {
        var label = $"{objectId.Describe()} COV";
        var request = await SendRequestAsync(
            invokeId => unsubscribe
                ? BacnetApdu.BuildUnsubscribeCov(invokeId, subscriberProcessId, objectId)
                : BacnetApdu.BuildSubscribeCov(invokeId, subscriberProcessId, objectId),
            label, unsubscribe ? "unsubscribe" : "subscribe", ct).ConfigureAwait(false);

        var ack = BacnetApdu.ParseSimpleAck(
            request.Apdu, request.InvokeId, BacnetConstants.ServiceSubscribeCov);
        if (!ack.Ok)
            throw new DriverException(ack.Kind, Protocol,
                unsubscribe ? "unsubscribe" : "subscribe", $"{label}: {ack.Describe}");
    }

    private async Task UnsubscribeCovObjectsAsync(
        CovState state, CancellationToken ct, IReadOnlyList<BacnetObjectId>? objects = null)
    {
        foreach (var objectId in objects ?? state.Objects)
        {
            try
            {
                await SendCovControlAsync(state.SubscriberProcessId, objectId, unsubscribe: true, ct)
                    .ConfigureAwait(false);
            }
            catch
            {
                // 退订是 best-effort：链路可能已经断开，对端也可能已过期清理。
            }
        }
    }

    private void ClearCovState(CovState state)
    {
        lock (_covLock)
        {
            if (ReferenceEquals(_cov, state))
                Volatile.Write(ref _cov, null);
        }
    }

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
            if (ReferenceEquals(Volatile.Read(ref _stream), stream))
                await CloseStreamAsync().ConfigureAwait(false);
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

    /// <summary>
    /// 收到一条未确认 COV 通知：只接受当前 subscriber id、已订阅对象，以及可选匹配的设备实例；
    /// 值再按 (object, property, arrayIndex) 找回点位并异步抛给 DaqSession。
    /// </summary>
    private void DispatchCov(byte[] apdu)
    {
        if (!BacnetApdu.TryParseUnconfirmedCovNotification(apdu, out var notification, out _))
            return;

        var state = Volatile.Read(ref _cov);
        if (state is null || state.SubscriberProcessId != notification.SubscriberProcessId)
            return;
        if (!state.Objects.Contains(notification.MonitoredObject))
            return;

        if (_basics.DeviceInstance >= 0 &&
            notification.InitiatingDevice != new BacnetObjectId(
                BacnetConstants.ObjectTypeDevice, _basics.DeviceInstance))
            return;

        var data = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
        foreach (var value in notification.Values)
        {
            var key = (
                notification.MonitoredObject.Type,
                notification.MonitoredObject.Instance,
                value.Property,
                value.ArrayIndex);
            if (!state.ByValue.TryGetValue(key, out var points))
                continue;

            foreach (var point in points)
            {
                try
                {
                    var (tag, body, _) = BacnetTags.DecodeTag(value.ValueWithTag);
                    var decoded = BacnetTags.DecodeValue(tag, body, point.DataType);
                    data[point.AddressName] = ToAddressValue(
                        new RawSample(point.AddressName, decoded, QualityType.Normal, null));
                }
                catch (Exception ex)
                {
                    data[point.AddressName] = Bad(
                        point.AddressName, SnetEnum.QualityType.Exception, ex.Message);
                }
            }
        }

        if (data.Count > 0) _ = PublishCovSamplesAsync(data);
    }

    private async Task PublishCovSamplesAsync(
        ConcurrentDictionary<string, SnetData.AddressValue> data)
    {
        try
        {
            await RaiseDataAsync(SnetData.EventDataResult.CreateSuccessResult("data", data))
                .ConfigureAwait(false);
        }
        catch
        {
            // 消费方异常不得回到 UDP 接收泵。
        }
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
            var cov = Volatile.Read(ref _cov);
            if (cov is { Established: true })
                _ = RestoreCovAsync(cov);
            return stream;
        }
        finally
        {
            _linkLock.Release();
        }
    }

    /// <summary>
    /// 链路重建时恢复已建立的对象订阅。该任务后台运行，不阻塞触发重连的读/写；
    /// 恢复失败则清掉状态，避免驱动假装仍在接收通知。
    /// </summary>
    private async Task RestoreCovAsync(CovState state)
    {
        try
        {
            foreach (var objectId in state.Objects)
            {
                if (!ReferenceEquals(Volatile.Read(ref _cov), state) || !state.Established)
                    return;
                await SendCovControlAsync(
                    state.SubscriberProcessId, objectId, unsubscribe: false, CancellationToken.None)
                    .ConfigureAwait(false);
            }
        }
        catch
        {
            ClearCovState(state);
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
