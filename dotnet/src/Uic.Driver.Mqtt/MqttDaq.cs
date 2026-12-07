using System.Collections.Concurrent;
using Microsoft.Extensions.Logging;
using Microsoft.Extensions.Logging.Abstractions;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Codec.Mqtt;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.Mqtt;

/// <summary>
/// MQTT 南向订阅驱动（Snet <c>IDaq</c> 形态）。
///
/// 与旧 <see cref="MqttConn"/> 的关系：协议栈（CONNACK/SUBSCRIBE/PUBLISH/PUBACK/心跳/
/// 重连退避）、主题匹配、JSON 取值、质量语义完全不变；变的是地址入口与缓存归属。
/// 旧驱动由调度器把点位切成读窗口，1c 起直接拿到一个 <c>Address</c>，
/// 每点的 <c>AddressExtendParam</c> 里装着完整 <see cref="PointRef"/>（主题/字段/类型）。
///
/// 为什么是「订阅 + 缓存」而不是每次读都去问 Broker：MQTT 没有「读一个值」的请求/应答
/// 语义，只有发布/订阅。维持订阅、缓存最近一条，<see cref="ReadAsync"/> 只读缓存。
/// 1b 迁移没有把入站报文转成 <c>OnDataEventAsync</c> 推送：采集主路径仍是调度器轮询，
/// 缓存只负责把「最近一条」留在手边，省掉「为了一个数去 Broker 上等一轮往返」。
///
/// 质量语义（Snet 只有 6 态，收敛规则见 <see cref="ToSnetQuality"/>）：
/// 收到过报文且在新鲜窗口内是 <c>Normal</c>；超过 <c>staleAfterSeconds</c> 没有新报文、
/// 或从未收到报文是 <c>Exception</c>（旧模型的 Stale——「数据面有状况」而非链路故障，
/// 1c 起同样按失败次数计入熔断）；载荷不是 JSON 也是 <c>Exception</c>（发布方的问题，同类）；
/// 字段缺失/类型对不上是 <c>DataTypeError</c>（点表与发布方契约的问题，重试也是同样结果）。
///
/// 明确不支持（与旧驱动一致，解析期明确报错）：QoS2、持久会话、客户端证书、
/// 用户名/口令、写点位（按 MQTT 的语义应当发命令主题，这一版没有南向命令通道）。
/// </summary>
public sealed class MqttDaq : DaqAbstract<MqttDaq, MqttBasics>
{
    private readonly object _gate = new();

    /// <summary>点位 → 订阅视图。构造后只读，消息回调并发遍历是安全的。</summary>
    private readonly Dictionary<string, Watch> _watches = new(StringComparer.Ordinal);

    /// <summary>需要向 Broker 登记的主题（去重后）。绑定点位时算出，重连自动重订阅。</summary>
    private string[] _topics = Array.Empty<string>();

    /// <summary>绑定的点位快照（工厂在 Create 时写入）。单例池按配置复用实例时设备对象每次不同，
    /// 点位表必须跟着当前设备走，否则复用出来的实例会拿上一台设备的主题去订阅。</summary>
    private IReadOnlyList<Point> _points = Array.Empty<Point>();

    /// <summary>点位所属设备。构造 watch 时需要它补点位默认值（ByteOrder 等）。</summary>
    private Device _device = new() { Id = "", ChannelId = "" };

    /// <summary>点位所属通道。探活超时用它（<see cref="Channel.ConnectTimeout"/>）。</summary>
    private Channel _channel = new() { Id = "", Protocol = "" };

    /// <summary>最近一条报文解出来的值。键是点位 id；与旧驱动一致按值整体替换。</summary>
    private readonly Dictionary<string, Entry> _cache = new(StringComparer.Ordinal);

    /// <summary>
    /// 时间来源：过期判定按单调时长算，墙钟校时不能把旧值说成新鲜。
    /// 它与 <c>CoreUnify</c> 注入的 Snet 计时是两个时钟：池按配置复用实例时注入的时钟
    /// 会变，因此每次取用时读当前值，而不是构造期缓存。
    /// </summary>
    private TimeProvider? _time;

    /// <summary>当前生效的配置（单例池按它复用实例，绑定后不再变化）。</summary>
    private MqttBasics _basics = new();

    /// <summary>供 <c>InstanceAsync</c> 的 <c>new()</c> 约束使用；实际实例由带参构造创建。</summary>
    public MqttDaq() : this(new MqttBasics()) { }

    public MqttDaq(MqttBasics basics)
    {
        _basics = basics ?? new MqttBasics();
        ApplyBasics(_basics);
    }

    /// <summary>
    /// 把配置摊平到订阅状态上（订阅主题、缓存、字段默认值）。为什么不是只读属性：
    /// 单例池按配置复用实例，<see cref="InstanceAsync"/> 只会用 basics 调一次构造函数；
    /// 之后每次 Create 拿回的都是同一个对象，若主题只在构造期算一次，第二台设备就会订阅
    /// 第一台设备的主题。因此「应用配置」是一个显式的、可重放的动词。
    /// </summary>
    private void ApplyBasics(MqttBasics basics)
    {
        _watches.Clear();
        _cache.Clear();

        foreach (var point in _points)
        {
            var watch = BuildWatch(PointRef.Of(_device, point));

            // 键必须是协议地址名（AddressName），与 DaqSession 读写/订阅取用的键一致。
            // 用 point.Id 会让「驱动内部编号」与「配置里的协议地址」分家，回包逐点全部查不到，
            // 表现为每个点位都是 DataTypeError「is not in this device's point list」。
            _watches[watch.Point.AddressName] = watch;
        }

        _topics = _watches.Values
            .Where(w => w.Topic is not null)
            .Select(w => w.Topic!)
            .Distinct(StringComparer.Ordinal)
            .ToArray();
    }

    /// <summary>
    /// 设备日志。由工厂在从池里取回实例后注入；默认空实现，单测与 <c>uic check</c>
    /// 不产生日志开销。池按配置复用实例，同一设备的每次建连拿到同一个 logger。
    /// </summary>
    internal ILogger Log { get; set; } = NullLogger.Instance;

    /// <summary>Broker 主机:端口，仅用于探活失败与日志。</summary>
    internal string Endpoint => $"{_basics.Host}:{_basics.Port}";

    /// <summary>绑定设备点位与单调时钟，并把配置应用到订阅状态上。工厂在每次 Create 时调用。</summary>
    internal void Bind(IReadOnlyList<Point> points, TimeProvider? time, Channel? channel = null)
    {
        if (channel is not null) _channel = channel;
        _device = new Device { Id = _basics.DeviceId, ChannelId = _channel.Id };
        _points = points;
        _time = time;

        // 旧客户端订阅的是绑定前那套主题（配置重载或池复用都可能换点位表），
        // 必须先关掉再按新主题重建；关闭失败也不能让重绑失败，下一次 On 自会重连。
        ResetClient();
        ApplyBasics(_basics);
    }

    /// <summary>测试与直接构造场景用：给定点位表建一份实例（生产路径走工厂 + 单例池）。</summary>
    internal static MqttDaq WithPoints(
        MqttBasics basics, IReadOnlyList<Point> points, Device? device = null, TimeProvider? time = null,
        Channel? channel = null)
    {
        var daq = new MqttDaq(basics)
        {
            _device = device ?? new Device { Id = basics.DeviceId, ChannelId = channel?.Id ?? "" },
            _channel = channel ?? new Channel { Id = "", Protocol = "" },
            _points = points,
            _time = time,
        };
        daq.ApplyBasics(basics);

        return daq;
    }

    /// <summary>探活超时：Snet 模型没有通道对象，用设备超时（回退 3s）。</summary>
    internal TimeSpan ProbeTimeout => _device.Timeout ?? _channel.Timeout;

    // ── 连接 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 上线 = 启动客户端 + 等订阅被接受。
    ///
    /// 探活不等到「收到第一条数据」：发布方可能本来就没上线，那属于数据面，
    /// 不是链路故障。这里只验证「连上 Broker」且「订阅被接受」——
    /// SUBACK 0x80 的静默拒绝（ACL 不允许订阅该主题）必须在这里暴露，
    /// 否则现象与「发布方没上线」完全一样。
    /// </summary>
    public override async Task<SnetData.OperateResult> OnAsync(CancellationToken token = default)
    {
        try
        {
            var client = EnsureClient();
            client.Start();

            var timeout = TimeSpan.FromSeconds(Math.Max(1, ProbeTimeout.TotalSeconds));
            using var linked = CancellationTokenSource.CreateLinkedTokenSource(token);
            linked.CancelAfter(timeout);

            while (true)
            {
                var pending = false;
                foreach (var topic in _topics)
                {
                    switch (client.SubscriptionGranted(topic))
                    {
                        case false:
                            return SnetData.OperateResult.CreateFailureResult(
                                $"broker rejected the subscription to '{topic}' (SUBACK 0x80); " +
                                "check the broker ACL for this client");
                        case null:
                            pending = true;
                            break;
                    }
                }

                if (!pending && client.IsConnected)
                    return SnetData.OperateResult.CreateSuccessResult("on");

                await Task.Delay(25, linked.Token).ConfigureAwait(false);
            }
        }
        catch (OperationCanceledException) when (token.IsCancellationRequested)
        {
            throw;
        }
        catch (OperationCanceledException)
        {
            return SnetData.OperateResult.CreateFailureResult(
                $"no usable MQTT session within the channel timeout; check {Endpoint}" +
                (_basics.TlsEnabled ? " and the TLS settings" : string.Empty));
        }
        catch (Exception ex)
        {
            return SnetData.OperateResult.CreateFailureResult(ex.Message);
        }
    }

    /// <summary>
    /// 下线 = 停掉客户端。协议层自己维持重连，若不在这里关掉，设备被停用后它还会
    /// 一直挂着一条到 Broker 的连接、按退避重连——「配置里已经关了」与「网关上还连着」
    /// 对不上。关闭失败不把 off 变成失败：下一次 On 会重新建连。
    /// </summary>
    public override async Task<SnetData.OperateResult> OffAsync(
        bool hardClose = false, CancellationToken token = default)
    {
        await ResetClientAsync().ConfigureAwait(false);
        return SnetData.OperateResult.CreateSuccessResult("off");
    }

    private void ResetClient() => ResetClientAsync().GetAwaiter().GetResult();

    private async Task ResetClientAsync()
    {
        var client = Interlocked.Exchange(ref _client, null);
        if (client is null) return;

        try
        {
            await client.DisposeAsync().ConfigureAwait(false);
        }
        catch
        {
            // 关闭失败不阻塞重绑/下线；下一次 On 会新建客户端。
        }
    }

    private bool IsReady()
    {
        var client = Volatile.Read(ref _client);
        return client is not null && client.IsConnected && _topics.All(t =>
            client.SubscriptionGranted(t) == true);
    }

    public override Task<SnetData.OperateResult> GetStatusAsync(CancellationToken token = default)
        => Task.FromResult(IsReady()
            ? SnetData.OperateResult.CreateSuccessResult("connected")
            : SnetData.OperateResult.CreateFailureResult("disconnected"));

    private MqttClient? _client;

    private MqttClient EnsureClient()
    {
        var existing = Volatile.Read(ref _client);
        if (existing is not null) return existing;

        lock (_gate)
        {
            if (_client is not null) return _client;

            var options = new MqttOptions
            {
                Enabled = true,
                Host = _basics.Host,
                Port = _basics.Port,
                ClientId = string.IsNullOrWhiteSpace(_basics.ClientId)
                    ? $"uic-{_basics.DeviceId}"
                    : _basics.ClientId,
                Qos = _basics.Qos,
                KeepAliveSeconds = _basics.KeepAliveSeconds,
                ReconnectDelayMs = _basics.ReconnectDelayMs,
                Tls = new MqttTlsOptions
                {
                    Enabled = _basics.TlsEnabled,
                    CaFile = _basics.TlsCaFile,
                    InsecureSkipVerify = _basics.TlsInsecureSkipVerify,
                },
                // 南向订阅方不发遗嘱：宣告一个自己从不使用的主题只会往 Broker 上
                // 留一条误导性的遗言（旧 MqttConn 用 announceWill: false 达到同一效果）。
            };

            var client = new MqttClient(options, _basics.DeviceId, Log);

            foreach (var topic in _topics)
                client.Subscribe(topic, _basics.Qos);

            client.OnMessage = OnMessageAsync;

            _client = client;
            return client;
        }
    }

    // ── 读 ──────────────────────────────────────────────────────────────

    /// <summary>
    /// 轮询路径：取缓存，不碰网络。请求里的点位全部按地址名覆盖
    /// <see cref="PointRef.Id"/>（1c 起点位配置的协议地址名会与内部 Id 分家）。
    /// </summary>
    public override Task<SnetData.OperateResult> ReadAsync(
        SnetData.Address address, CancellationToken token = default)
    {
        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);

        foreach (var details in address.AddressArray)
        {
            var name = details.AddressName ?? details.AddressExtendParam switch
            {
                PointRef p => p.Id,
                _ => null,
            };
            if (name is null) continue;

            result[name] = _watches.TryGetValue(name, out var watch) && watch.Error is null
                ? FromCache(name, watch.Topic!)
                : Bad(name, SnetEnum.QualityType.DataTypeError,
                    $"point '{name}' is not in this device's point list" +
                    (watch?.Error is { } e ? $": {e}" : string.Empty));
        }

        return Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ok", result));
    }

    // ── 订阅 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 订阅即客户端启动：MQTT 没有「单独建立订阅会话」这一步，协议层在构造客户端时
    /// 登记主题、在重连时自动重发。因此这里只做 OnAsync（连上并等 SUBACK）。
    /// </summary>
    public override Task<SnetData.OperateResult> SubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => OnAsync(token);

    public override Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("unsubscribed"));

    // ── 写 ──────────────────────────────────────────────────────────────

    /// <summary>MQTT 语义没有「写一个点」：按 MQTT 的语义应当发命令主题，这一版没有南向命令通道。</summary>
    public override Task<SnetData.OperateResult> WriteAsync(
        ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)> values,
        CancellationToken token = default)
    {
        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
        foreach (var name in values.Keys)
        {
            result[name] = new SnetData.AddressValue(
                SnetEnum.QualityType.Exception, null, null,
                "the MQTT southbound driver is read-only; publish a command on the broker instead")
            {
                AddressName = name,
            };
        }

        return Task.FromResult(SnetData.OperateResult.CreateSuccessResult("ok", result));
    }

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("mqtt 无底层对象", null));

    // ── 缓存 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 入站分发。由协议层的单线程 worker 调用，不在读循环里——
    /// 这里只做 JSON 解析和缓存写入，不碰网络。
    /// </summary>
    private Task OnMessageAsync(MqttClient client, MqttMessage message, CancellationToken ct)
    {
        List<Watch>? hits = null;

        // 同一个主题可能被多个点位共用（不同字段），也可能被多个过滤器命中
        // （plant/# 与 plant/line1/temp 同时存在），所以逐条匹配而不是只取第一个。
        foreach (var watch in _watches.Values)
        {
            if (watch.Topic is null) continue;
            if (!MqttTopic.Matches(watch.Topic, message.Topic)) continue;

            (hits ??= new List<Watch>()).Add(watch);
        }

        if (hits is null) return Task.CompletedTask;

        var at = DateTimeOffset.UtcNow;
        var monoAt = MonoNow();

        foreach (var watch in hits)
        {
            var decoded = MqttValues.Decode(
                message.Payload, watch.Field, watch.Point.DataType, watch.Point.Count);

            lock (_gate)
            {
                if (!_cache.TryGetValue(watch.Point.AddressName, out var entry))
                {
                    entry = new Entry();
                    _cache[watch.Point.AddressName] = entry;
                }

                // 坏报文也要刷新 At/MonoAt：链路是通的，问题在载荷。过期判定看的是
                // 「多久没听到发布方」，不是「多久没解出一个好值」。
                entry.At = at;
                entry.MonoAt = monoAt;

                if (decoded.Value is not null) entry.Value = decoded.Value;
                entry.Quality = decoded.Quality;
                entry.Error = decoded.Error;
            }
        }

        return Task.CompletedTask;
    }

    /// <summary>从缓存取一条样本：新鲜 → Normal；过期/未收到 → Exception；契约错保留逐点质量。</summary>
    private SnetData.AddressValue FromCache(string addressName, string topic)
    {
        lock (_gate)
        {
            if (!_cache.TryGetValue(addressName, out var entry))
            {
                // 从未收到报文。旧模型这里是 Stale；Snet 没有 Stale，收敛到 Exception
                // （「数据面有状况」而非链路故障；1c 起同样计入熔断）。
                return Bad(addressName, SnetEnum.QualityType.Exception,
                    $"no message received yet on '{topic}'");
            }

            // 只在值本身是 Good 时判过期：已经报错的点位保留错误原因，
            // 否则「字段缺失」会在过期窗口后被改写成「没有新报文」，把真正的问题藏起来。
            var quality = ToSnetQuality(entry.Quality);
            var error = entry.Error;
            var value = entry.Value;

            if (entry.Quality == QualityType.Normal &&
                _basics.StaleAfterSeconds > 0 &&
                (MonoNow() - entry.MonoAt) / (double)TimeSpan.TicksPerSecond > _basics.StaleAfterSeconds)
            {
                quality = SnetEnum.QualityType.Exception;
                error = $"last message on '{topic}' is older than {_basics.StaleAfterSeconds}s";
            }

            return new SnetData.AddressValue(quality, value, null, error)
            {
                AddressName = addressName,
                Time = entry.At.LocalDateTime,
            };
        }
    }

    /// <summary>当前单调时刻，归一化到 <see cref="TimeSpan.Ticks"/>（与 Sample.MonoAt 同一单位）。</summary>
    private long MonoNow()
    {
        var time = _time ?? TimeProvider.System;
        return (long)(time.GetTimestamp() / (double)time.TimestampFrequency * TimeSpan.TicksPerSecond);
    }

    private Watch BuildWatch(PointRef point)
    {
        if (point.Address.Kind != PointAddressKind.Symbol)
        {
            return new Watch(point, null, string.Empty,
                $"point '{point.Id}' must use symbol addressing (address.path is the MQTT topic)");
        }

        var topic = point.Address.Path?.Trim();
        if (!MqttTopic.TryValidate(topic, out var error))
            return new Watch(point, null, string.Empty, $"point '{point.Id}': {error}");

        // 点位级 address.property 覆盖设备级 payloadField。留空（或 "." / "$"）
        // 表示整个载荷就是值，用于发布方只发裸数字/裸字符串的主题。
        var field = string.IsNullOrWhiteSpace(point.Address.Property)
            ? _basics.PayloadField
            : MqttConnOptions.NormalizeField(point.Address.Property);

        return new Watch(point, topic, field);
    }

    /// <summary>驱动内部判定 → Snet 的 <c>QualityType</c>：沉默/坏值/解析失败都归 Exception（线上 bad）。</summary>
    private static SnetEnum.QualityType ToSnetQuality(QualityType quality) => quality switch
    {
        QualityType.Normal => SnetEnum.QualityType.Normal,
        // 地址/协议级坏值：上层据此把它折成 address_error（1c 起与普通失败一样计入熔断）。
        QualityType.DataTypeError => SnetEnum.QualityType.DataTypeError,
        // 旧模型的 Stale（未收到/过期）与 Bad（载荷坏）都不再是独立的熔断豁免：1c 起
        // 任何失败都按次数计入熔断，区别只在样本 message 里保留原因。质量上仍与 Exception 同义。
        _ => SnetEnum.QualityType.Exception,
    };

    private static SnetData.AddressValue Bad(string name, SnetEnum.QualityType quality, string? message)
        => new(quality, null, null, message) { AddressName = name };

    /// <summary>一个点位的订阅视图。<see cref="Watch.Error"/> 非空表示地址配置有问题，不会订阅。</summary>
    private sealed record Watch(PointRef Point, string? Topic, string Field, string? Error = null);

    /// <summary>缓存项：最近一个好值 + 最近一条报文的质量/时标。</summary>
    private sealed class Entry
    {
        public DataValue? Value { get; set; }

        /// <summary>报文到达的墙钟时刻，作为对外时间戳。</summary>
        public DateTimeOffset At { get; set; }

        /// <summary>报文到达的单调时刻（归一化到 ticks），过期判定用它算「多久没收到」。</summary>
        public long MonoAt { get; set; }

        public QualityType Quality { get; set; } = QualityType.Exception;
        public string? Error { get; set; }
    }
}
