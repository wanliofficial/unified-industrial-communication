using System.Collections.Concurrent;
using System.Globalization;
using SnetEnum = Snet.Model.@enum;
using SnetData = Snet.Model.data;
using SnetEvent = Snet.Model.@event;
using SnetInterface = Snet.Model.@interface;
using Uic.Domain;

namespace Uic.Driver;

/// <summary>
/// 引擎侧对「一台设备的协议会话」的唯一抽象。旧模型里它是 <c>IConn</c>，
/// 新模型里它包住 Snet 的 <see cref="SnetInterface.IDaq"/>，把 Snet 的载荷
/// （<c>OperateResult</c> / <c>AddressValue</c> / <c>object</c> 值）翻译成引擎与北向
/// 已经在用的 <see cref="Uic.Domain"/> 模型（<see cref="RawSample"/> / <see cref="WriteResult"/>）。
///
/// 为什么保留这层而不是让 <c>DeviceActor</c> 直接吞 <c>AddressValue</c>：
/// <c>Pipeline</c>/<c>PointCache</c>/<c>Sample</c>/北向都围绕 <see cref="Uic.Domain.DataValue"/>；
/// 适配器把 Snet 的 <c>object</c> 装箱一次性归一，避免把装箱渗进采集热路径与整个北向。
/// 它也是「引擎域模型 ↔ Snet 驱动模型」之间唯一的缝。
/// </summary>
public interface IDeviceSession : IAsyncDisposable
{
    /// <summary>上线：<c>OnAsync</c> + <c>GetStatusAsync</c>，任一失败即抛。</summary>
    Task ProbeAsync(CancellationToken ct);

    Task<IReadOnlyList<RawSample>> ReadAsync(IReadOnlyList<ReadSpan> spans, CancellationToken ct);

    Task<IReadOnlyList<WriteResult>> WriteAsync(IReadOnlyList<WriteCommand> commands, CancellationToken ct);
}

/// <summary>
/// 可选能力：推送式采集。协议会话主动把数据变化推上来，而不是等调度器轮询。
///
/// 单独一个接口而不是并进 <see cref="IDeviceSession"/>：轮询是默认且必须有的路径，
/// 推送只有 OPC UA/MQTT 这类协议才有；合成一个接口会让每个驱动（含旧的
/// <see cref="DriverSession"/>）都写一份「不支持」的空实现。
///
/// 对应旧契约里的 <c>ISubscriptionConn</c>：1c 删旧抽象后，这层就是订阅在引擎侧的入口。
/// </summary>
public interface ISubscriptionSession
{
    /// <summary>
    /// 为这些点位建立订阅。回调可能来自协议栈自己的线程，实现方不得在回调里阻塞；
    /// 返回的句柄释放即退订。发布周期由驱动回报（Snet 没有专门的字段，见实现说明）。
    /// </summary>
    Task<ISubscription> SubscribeAsync(
        IReadOnlyList<PointRef> points,
        Func<RawSample, ValueTask> onSample,
        CancellationToken ct);
}

/// <summary>
/// 过渡期写入载荷：Snet 的 <c>IWrite</c> 只给「地址名 → object」，而 Modbus 这类驱动
/// 还要 area/offset/bit/fileId/ByteOrder/寄存器数才能组帧。把完整 <see cref="PointRef"/>
/// 随值一起放进 tuple 的值位，驱动解包后直接拿到点位声明。
///
/// 为什么用 tuple 值位而不是 <c>WriteModel</c> 重载：<c>DaqAbstract.WriteAsync(WriteModel)</c>
/// 会先经 <c>ByteConverter</c> 归一化，数组会被压成字符串、字符串编码也会被改写；
/// 这里需要的是**原样的 domain 值**，由驱动按点位类型自己转。
/// </summary>
public sealed record PointWrite(PointRef Point, object? Value);

/// <summary>
/// <see cref="IDeviceSession"/> 的默认实现：一个 <see cref="SnetInterface.IDaq"/> + 三段映射。
///
/// 三段（外加一条可选订阅路径）：
/// 1. <c>Point → Address</c>：把一批 <see cref="PointRef"/> 合成一个 Snet <c>Address</c>，
///    每点的 <c>AddressName</c> 取其 <see cref="PointRef.Id"/>（1a 阶段还没有用户配置的协议地址名）。
/// 2. <c>AddressValue → RawSample</c>：逐点取 <c>ResultValue</c>/<c>Quality</c>/<c>Time</c>/<c>Message</c>。
/// 3. <c>WriteCommand → dict</c>：按地址名写入，回包逐键合成 <see cref="WriteResult"/>。
///
/// 另有一条可选路径（<see cref="ISubscriptionSession"/>）：<c>SubscribeAsync(Address)</c> 建档、
/// <c>OnDataEventAsync</c> 推来的 <c>dict&lt;AddressValue&gt;</c> 转样本回调。只有支持推送的协议
/// （OPC UA/MQTT）才走它；轮询仍是采集主路径。
/// </summary>
public sealed class DaqSession : IDeviceSession, ISubscriptionSession
{
    private readonly SnetInterface.IDaq _daq;
    private readonly string _protocol;
    private int _disposed;

    public DaqSession(SnetInterface.IDaq daq, string protocol)
    {
        _daq = daq ?? throw new ArgumentNullException(nameof(daq));
        _protocol = protocol;
    }

    public async Task ProbeAsync(CancellationToken ct)
    {
        var on = await _daq.OnAsync(ct).ConfigureAwait(false);
        if (!on.Status)
            throw DriverException.Connection(_protocol, "probe", on.Message ?? "on failed");

        var status = await _daq.GetStatusAsync(ct).ConfigureAwait(false);
        if (!status.Status)
            throw DriverException.Connection(_protocol, "probe", status.Message ?? "status failed");
    }

    public async Task<IReadOnlyList<RawSample>> ReadAsync(IReadOnlyList<ReadSpan> spans, CancellationToken ct)
    {
        var points = DistinctPoints(spans);
        if (points.Count == 0) return Array.Empty<RawSample>();

        var address = BuildAddress(points);
        var result = await _daq.ReadAsync(address, ct).ConfigureAwait(false);

        // 整批读失败：所有点都必须是坏值。否则界面会保留上一次好值，看起来一切正常。
        if (!result.Status)
        {
            var reason = result.Message ?? "read failed";
            return points.Select(p => new RawSample(p.Id, null, Quality.Bad, null, reason)).ToArray();
        }

        // 成功却没带逐点数据：我们拿不到任何值，只能全部标坏。
        if (!TryIndex(result.ResultData, out var byName))
            return points.Select(p => new RawSample(p.Id, null, Quality.Bad, null, "read.no_value")).ToArray();

        var output = new List<RawSample>(points.Count);
        foreach (var p in points)
        {
            if (!byName.TryGetValue(p.Id, out var av))
            {
                output.Add(new RawSample(p.Id, null, Quality.Bad, null, "read.no_value"));
                continue;
            }

            output.Add(new RawSample(
                p.Id,
                ToDataValue(av.ResultValue, p.DataType),
                ToQuality(av.Quality),
                ToTime(av.Time),
                av.Message));
        }

        return output;
    }

    public async Task<IReadOnlyList<WriteResult>> WriteAsync(IReadOnlyList<WriteCommand> commands, CancellationToken ct)
    {
        if (commands.Count == 0) return Array.Empty<WriteResult>();

        var payload = new ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)>(
            StringComparer.Ordinal);
        foreach (var cmd in commands)
            payload[cmd.Point.Id] = (new PointWrite(cmd.Point, ToObject(cmd.Value)), null);

        var result = await _daq.WriteAsync(payload, ct).ConfigureAwait(false);
        var now = DateTimeOffset.UtcNow;

        if (!result.Status)
        {
            var reason = result.Message ?? "write failed";
            return commands.Select(c => new WriteResult(c.Point.Id, false, Quality.Bad, now, reason)).ToArray();
        }

        // 写入的成功契约是「做完了」，逐点结果是可选的：驱动只回一个成功信封时不逐键判负。
        // 只有当回包确实带了一组逐点结果、却漏了某个键时，才把该键判成失败。
        if (!TryIndex(result.ResultData, out var byName))
            return commands.Select(c => new WriteResult(c.Point.Id, true, Quality.Good, now)).ToArray();

        var output = new List<WriteResult>(commands.Count);
        foreach (var cmd in commands)
        {
            if (!byName.TryGetValue(cmd.Point.Id, out var av))
            {
                output.Add(new WriteResult(cmd.Point.Id, false, Quality.Bad, now, "write.no_result"));
                continue;
            }

            var ok = av.Quality == SnetEnum.QualityType.Normal;
            output.Add(new WriteResult(cmd.Point.Id, ok, ToQuality(av.Quality), now, av.Message));
        }

        return output;
    }

    // ── 订阅 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 把 Snet 的订阅桥到引擎回调：<c>SubscribeAsync(Address)</c> 建档，
    /// <c>OnDataEventAsync</c> 的 <c>ResultData</c>（dict&lt;AddressValue&gt;）逐项转
    /// <see cref="RawSample"/> 投递给 <paramref name="onSample"/>。
    ///
    /// 先挂事件再下发订阅：反过来的话，第一条推送可能在挂上之前就到达并丢掉。
    /// 订阅失败时把事件摘掉，不留一个永远不会被触发的处理程序。
    /// </summary>
    public async Task<ISubscription> SubscribeAsync(
        IReadOnlyList<PointRef> points,
        Func<RawSample, ValueTask> onSample,
        CancellationToken ct)
    {
        if (points.Count == 0)
            throw DriverException.Address(_protocol, "subscribe", "no points to subscribe");

        var address = BuildAddress(points);
        var byId = new Dictionary<string, PointRef>(points.Count, StringComparer.Ordinal);
        foreach (var p in points) byId[p.Id] = p;

        SnetEvent.EventHandlerAsync<SnetData.EventDataResult> handler =
            (_, e) => Deliver(onSample, e, byId);

        _daq.OnDataEventAsync += handler;

        try
        {
            var result = await _daq.SubscribeAsync(address, ct).ConfigureAwait(false);
            if (!result.Status)
                throw DriverException.Connection(_protocol, "subscribe", result.Message ?? "subscribe failed");

            // 驱动若把协商出的发布周期放进 ResultData（OPC UA 会），就回报给调用方；
            // Snet 的 OperateResult 没有专门字段，这是唯一不新增契约的承载点。
            var interval = result.ResultData is TimeSpan negotiated ? negotiated : TimeSpan.Zero;
            return new DaqSubscription(this, handler, address, interval);
        }
        catch
        {
            _daq.OnDataEventAsync -= handler;
            throw;
        }
    }

    private static async Task Deliver(
        Func<RawSample, ValueTask> onSample,
        SnetData.EventDataResult e,
        IReadOnlyDictionary<string, PointRef> points)
    {
        if (!e.Status || e.ResultData is null) return;
        if (!TryIndex(e.ResultData, out var byName)) return;

        foreach (var (name, av) in byName)
        {
            // 推送的值也按点位声明类型归一：驱动的 ResultValue 通常是装箱的 double，
            // 直接透传会让缩放/死区与北向类型名都错。
            var type = points.TryGetValue(name, out var p) ? p.DataType : Uic.Domain.DataType.String;

            var sample = new RawSample(
                name,
                ToDataValue(av.ResultValue, type),
                ToQuality(av.Quality),
                ToTime(av.Time),
                av.Message);

            try
            {
                await onSample(sample).ConfigureAwait(false);
            }
            catch
            {
                // 消费方异常不得回到协议栈的发布线程。
            }
        }
    }

    /// <summary>释放订阅：先摘事件再退订，避免退订过程中还有回调冲进已释放的消费方。</summary>
    private async ValueTask UnsubscribeAsync(
        SnetEvent.EventHandlerAsync<SnetData.EventDataResult> handler, SnetData.Address address)
    {
        try { _daq.OnDataEventAsync -= handler; }
        catch { /* 关闭期异常忽略 */ }

        try { await _daq.UnSubscribeAsync(address).ConfigureAwait(false); }
        catch { /* 关闭期异常忽略 */ }
    }

    /// <summary>一条活的订阅。释放即摘事件并退订；重复释放无操作。</summary>
    private sealed class DaqSubscription : ISubscription
    {
        private readonly DaqSession _session;
        private readonly SnetEvent.EventHandlerAsync<SnetData.EventDataResult> _handler;
        private readonly SnetData.Address _address;
        private int _disposed;

        public DaqSubscription(
            DaqSession session,
            SnetEvent.EventHandlerAsync<SnetData.EventDataResult> handler,
            SnetData.Address address,
            TimeSpan publishingInterval)
        {
            _session = session;
            _handler = handler;
            _address = address;
            PublishingInterval = publishingInterval;
        }

        public TimeSpan PublishingInterval { get; }

        public async ValueTask DisposeAsync()
        {
            if (Interlocked.Exchange(ref _disposed, 1) != 0) return;
            await _session.UnsubscribeAsync(_handler, _address).ConfigureAwait(false);
        }
    }

    // ── 映射 ────────────────────────────────────────────────────────────

    private static List<PointRef> DistinctPoints(IReadOnlyList<ReadSpan> spans)
    {
        var seen = new HashSet<string>(StringComparer.Ordinal);
        var list = new List<PointRef>();
        foreach (var span in spans)
        {
            foreach (var p in span.Points)
            {
                if (seen.Add(p.Id)) list.Add(p);
            }
        }
        return list;
    }

    private static SnetData.Address BuildAddress(IReadOnlyList<PointRef> points)
    {
        var array = new List<SnetData.AddressDetails>(points.Count);
        foreach (var p in points)
        {
            array.Add(new SnetData.AddressDetails
            {
                // 1a：还没有用户配置的协议地址名，用点位 Id 兜底；1c 起 Point.AddressName 才是真身。
                AddressName = p.Id,
                AddressDataType = MapDataType(p.DataType),
                // Snet 的 Length 是「元素个数」，标量为 1（与寄存器数无关，寄存器数随类型变）。
                Length = (ushort)Math.Max(1, p.Elements),
                // Snet 的 AddressDetails 只有名字/类型/元素数，表达不了 area/offset/bit/fileId、
                // ByteOrder 与寄存器数。协议驱动需要这些才能组帧，故把完整点位随请求带走。
                // 这不是「把引擎模型泄漏给 Snet」，而是过渡期唯一的无损承载点；1c 迁完
                // Point.AddressName 后再收口。
                AddressExtendParam = p,
            });
        }
        return new SnetData.Address { AddressArray = array };
    }

    /// <summary>把 Snet 的 40 值数据类型映射回网关的 14 值写入模型。</summary>
    public static SnetEnum.DataType MapDataType(Uic.Domain.DataType type) => type switch
    {
        Uic.Domain.DataType.Bool => SnetEnum.DataType.Bool,
        Uic.Domain.DataType.Int16 => SnetEnum.DataType.Int16,
        Uic.Domain.DataType.UInt16 => SnetEnum.DataType.UInt16,
        Uic.Domain.DataType.Int32 => SnetEnum.DataType.Int32,
        Uic.Domain.DataType.UInt32 => SnetEnum.DataType.UInt32,
        Uic.Domain.DataType.Int64 => SnetEnum.DataType.Int64,
        Uic.Domain.DataType.UInt64 => SnetEnum.DataType.UInt64,
        Uic.Domain.DataType.Float32 => SnetEnum.DataType.Float,
        Uic.Domain.DataType.Float64 => SnetEnum.DataType.Double,
        Uic.Domain.DataType.String => SnetEnum.DataType.String,
        // BCD 在 Snet 里没有独立类型，由驱动按数值类型自行换算。
        Uic.Domain.DataType.Bcd16 => SnetEnum.DataType.UInt16,
        Uic.Domain.DataType.Bcd32 => SnetEnum.DataType.UInt32,
        Uic.Domain.DataType.Bytes => SnetEnum.DataType.ByteArray,
        Uic.Domain.DataType.DateTime => SnetEnum.DataType.DateTime,
        _ => SnetEnum.DataType.String,
    };

    /// <summary>6 态 <c>QualityType</c> → 9 态 <c>Quality</c> 的临时兼容映射（1c 真删 9 态）。</summary>
    public static Quality ToQuality(SnetEnum.QualityType quality) => quality switch
    {
        SnetEnum.QualityType.Normal => Quality.Good,
        SnetEnum.QualityType.None => Quality.Uncertain,
        // 地址/数据类型错误是「这个点配错了」，不是「设备坏了」：必须单独保留，
        // 否则它会和其它坏值一起参与熔断，把一个配错的点位放大成整台设备离线。
        SnetEnum.QualityType.DataTypeError => Quality.AddressError,
        _ => Quality.Bad,
    };

    /// <summary>
    /// Snet 的 <c>AddressValue.ResultValue</c> 是 <c>object</c>；按点位声明的类型归一成
    /// <see cref="DataValue"/>。类型来自点位声明（不是 CLR 装箱类型）：驱动可能用 double
    /// 承载一个 uint16，值的 Type 仍应是 uint16，否则缩放/死区与北向类型名都会错。
    /// </summary>
    public static DataValue? ToDataValue(object? value, Uic.Domain.DataType type)
    {
        switch (value)
        {
            case null:
                return null;
            case PointWrite write:
                return ToDataValue(write.Value, type);
            case DataValue dv:
                return dv;
            case bool b:
                return DataValue.Boolean(b);
            case string s:
                return new DataValue { Type = type, Text = s };
            case DateTime dt:
                return DataValue.DateTime(new DateTimeOffset(dt));
            case DateTimeOffset dto:
                return DataValue.DateTime(dto);
            case byte[] bytes:
                return DataValue.Bytes(bytes);
            case double[] da:
                return DataValue.Numbers(type, da);
            case float[] fa:
                return DataValue.Numbers(type, fa.Select(x => (double)x).ToArray());
            case int[] ia:
                return DataValue.Numbers(type, ia.Select(x => (double)x).ToArray());
            case long[] la:
                return DataValue.Numbers(type, la.Select(x => (double)x).ToArray());
            case Array arr:
                return DataValue.Numbers(type, arr.Cast<object>().Select(ToDouble).ToArray());
            default:
                return IsNumeric(value)
                    ? DataValue.Number(type, ToDouble(value))
                    : new DataValue { Type = type, Text = value.ToString() };
        }
    }

    /// <summary><see cref="DataValue"/> → Snet 写入要的 <c>object</c>。数组写成 <c>double[]</c>。</summary>
    public static object ToObject(DataValue value)
    {
        if (value.Array is { } array) return array.ToArray();
        if (value.Bool is bool b) return b;
        if (value.Type == Uic.Domain.DataType.Bytes && value.Text is string b64)
            return Convert.FromBase64String(b64);
        if (value.Text is string s) return s;
        if (value.Num is double n) return n;
        return value;
    }

    private static bool TryIndex(object? data, out Dictionary<string, SnetData.AddressValue> map)
    {
        switch (data)
        {
            case IDictionary<string, SnetData.AddressValue> d:
                map = new Dictionary<string, SnetData.AddressValue>(d, StringComparer.Ordinal);
                return true;
            case IEnumerable<SnetData.AddressValue> e:
                map = new Dictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
                foreach (var av in e)
                {
                    if (av.AddressName is { } name) map[name] = av;
                }
                return true;
            default:
                map = new Dictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
                return false;
        }
    }

    private static DateTimeOffset? ToTime(DateTime time) => time == default ? null : new DateTimeOffset(time);

    private static bool IsNumeric(object value) => value is
        byte or sbyte or short or ushort or int or uint or long or ulong or float or double or decimal;

    private static double ToDouble(object value) =>
        Convert.ToDouble(value, CultureInfo.InvariantCulture);

    public async ValueTask DisposeAsync()
    {
        if (Interlocked.Exchange(ref _disposed, 1) != 0) return;

        // 只关链路、不销毁单例：IDaq 由 CoreUnify 池持有，On/Off 用来切换连接状态。
        // 每次重连由工厂再取回同一实例、重新 On，符合 Snet 的生命周期模型。
        try { await _daq.OffAsync(hardClose: true).ConfigureAwait(false); }
        catch { /* 关闭期异常忽略 */ }
    }
}