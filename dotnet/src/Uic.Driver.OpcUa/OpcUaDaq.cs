using System.Collections.Concurrent;
using Microsoft.Extensions.Logging;
using Microsoft.Extensions.Logging.Abstractions;
using Opc.Ua;
using Opc.Ua.Client;
using Opc.Ua.Configuration;
using Snet.Core;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Driver.OpcUa;

/// <summary>
/// OPC UA 客户端驱动（Snet <c>IDaq</c> 形态）。
///
/// 与旧 <see cref="OpcUaClientDriver"/> 的关系：会话建立、端点选择、证书处理、
/// 批量读写、监控项订阅这些线上语义完全不变；变的是地址入口。旧驱动由调度器把点位
/// 切成 <see cref="ReadSpan"/>，新驱动拿到一个 <c>Address</c>，每点的
/// <c>AddressExtendParam</c> 里装着完整 <see cref="PointRef"/>。
///
/// 会话是**有状态**的：SecureChannel + Session + 证书都挂在实例上，读、写、订阅复用同一条
/// 会话。单例池按 <see cref="OpcUaBasics"/> 复用实例，所以「同一台设备重连」拿到的是同一条
/// 连接对象：<see cref="OnAsync"/> 建会话，<see cref="OffAsync"/> 拆会话，中间不销毁实例。
///
/// 订阅链路是本驱动与其它寄存器型驱动的根本区别：
/// <see cref="SubscribeAsync"/> 建监控项，服务端推送到达时把样本经
/// <c>OnDataEventAsync</c> 抛给适配器（<c>DaqSession</c> 转成引擎样本）。
/// 轮询与订阅可以同时存在，二者共用一个会话。
///
/// 明确不支持（与旧驱动一致，配置校验或运行期明确报错，不静默降级）：
/// <c>nsu=</c>/<c>svr=</c> 命名空间、用户名/口令身份、结构体/扩展对象、
/// Basic256Sha256 以外的加密策略。
/// </summary>
public sealed class OpcUaDaq : DaqAbstract<OpcUaDaq, OpcUaBasics>
{
    private const string Protocol = OpcUaValues.Protocol;

    /// <summary>
    /// 证书生成与用完就丢的 ApplicationConfiguration 不同：同一目录的证书只能有
    /// 一份，多台设备同时首连会各生成一张，栈会以"证书已被占用"失败。
    /// 初始化串行化，代价只是首连时几十毫秒。
    /// </summary>
    private static readonly SemaphoreSlim CertGate = new(1, 1);

    private readonly OpcUaBasics _basics;
    private readonly OpcUaClientOptions _options;
    private readonly SemaphoreSlim _sessionLock = new(1, 1);

    private ApplicationConfiguration? _appConfig;
    private ISession? _session;
    private Subscription? _subscription;
    private bool _connected;

    /// <summary>供 <c>InstanceAsync</c> 的 <c>new()</c> 约束使用；实际实例由带参构造创建。</summary>
    public OpcUaDaq() : this(new OpcUaBasics()) { }

    public OpcUaDaq(OpcUaBasics basics)
    {
        _basics = basics ?? new OpcUaBasics();
        _options = _basics.ToOptions();
    }

    /// <summary>
    /// 设备日志。由工厂在从池里取回实例后注入；默认空实现，单测与未注入场景不产生日志开销。
    /// 池按配置复用实例，同一设备的每次建连拿到同一个 logger。
    /// </summary>
    internal ILogger Log { get; set; } = NullLogger.Instance;

    /// <summary>一次 Read/Write 里最多带多少个节点；服务端未声明上限、或声明的上限更大时用它。</summary>
    internal const int DefaultBatchNodes = 500;

    /// <summary>
    /// 单次 Read / Write 服务的节点上限：服务端声明的 <c>MaxNodesPerRead</c> 若比默认批量小就用它，
    /// 否则用默认批量。**返回值始终 ≥1**——调用方按这个步长递增偏移，返回 0 会让分片循环原地打转
    /// （不是慢，是永久卡住本轮采集）。服务端根本不声明上限时也必须回落到正的默认值。
    /// </summary>
    internal static int MaxNodes(uint? operationLimit)
    {
        var limit = operationLimit ?? 0;
        return limit is > 0 and < DefaultBatchNodes ? (int)limit : DefaultBatchNodes;
    }

    /// <summary>
    /// 本实例实际发出的每次 Read 服务调用所带的节点数。只给用例读（internal）。
    ///
    /// 协议栈的服务端只「公布」<c>MaxNodesPerRead</c>、并不拒绝超限请求，所以「读成功」
    /// 无法区分「按上限拆成多次」与「一次全打包」。要钉住分片语义，只能在真正的调用点记账。
    /// </summary>
    internal List<int> ReadBatchSizes { get; } = new();

    // ── 连接 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 上线 = 建会话 + 读一次 <c>ServerStatus.CurrentTime</c>。
    ///
    /// 只握手不读会把「能连不能读」的服务端判成健康；CurrentTime 是任何符合规范的
    /// 服务端都有的节点，读它一次同时证明会话与读服务可用。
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
        var session = await EnsureSessionAsync(ct).ConfigureAwait(false);

        var nodes = new ReadValueIdCollection
        {
            new() { NodeId = VariableIds.Server_ServerStatus_CurrentTime, AttributeId = Attributes.Value },
        };

        ReadResponse response;
        try
        {
            response = await session.ReadAsync(null, 0, TimestampsToReturn.Neither, nodes, ct)
                .ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception ex)
        {
            throw Translate(ex, "probe");
        }

        var status = (uint)response.Results[0].StatusCode;
        if (StatusCode.IsBad(status))
        {
            throw DriverException.ProtocolError(Protocol, "probe",
                $"reading ServerStatus.CurrentTime returned {OpcUaValues.DescribeStatus(status)}");
        }
    }

    public override async Task<SnetData.OperateResult> OffAsync(
        bool hardClose = false, CancellationToken token = default)
    {
        _connected = false;

        // Off 必须幂等：上层关链路、重连前、进程退出都可能各调一次。
        // 先删订阅再拆会话：反过来会让协议栈在后台发布线程上继续回调一个已失效的订阅。
        var subscription = Interlocked.Exchange(ref _subscription, null);
        if (subscription is not null) await TryDeleteAsync(subscription).ConfigureAwait(false);

        await CloseSessionAsync().ConfigureAwait(false);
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
        if (points.Count == 0) return SnetData.OperateResult.CreateSuccessResult("ok", result);

        // 先把地址解析一遍：地址写错的点位单独报，不拖累同一轮里正确的点位。
        var pending = new List<(PointRef Point, NodeId Node)>(points.Count);
        foreach (var point in points)
        {
            if (TryResolve(point, out var node, out var error))
                pending.Add((point, node!));
            else
                result[point.Id] = Bad(point.Id, SnetEnum.QualityType.DataTypeError, error);
        }

        if (pending.Count == 0) return SnetData.OperateResult.CreateSuccessResult("ok", result);

        ISession session;
        try
        {
            session = await EnsureSessionAsync(token).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (token.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception ex)
        {
            // 会话建不起来 = 这一轮读根本没发生。返回 Status=false 交给上层重试/熔断，
            // 而不是把每个点记成坏值（那会污染缓存、误导界面）。
            return SnetData.OperateResult.CreateFailureResult(ex.Message);
        }

        var batch = MaxNodes(session.OperationLimits?.MaxNodesPerRead);

        try
        {
            for (var offset = 0; offset < pending.Count; offset += batch)
            {
                var slice = pending.GetRange(offset, Math.Min(batch, pending.Count - offset));

                var nodes = new ReadValueIdCollection(slice.Count);
                foreach (var (_, node) in slice)
                    nodes.Add(new ReadValueId { NodeId = node, AttributeId = Attributes.Value });

                // 记账必须在真正的调用点：服务端不拒绝超限请求，读成功证明不了分片。
                ReadBatchSizes.Add(nodes.Count);

                var response = await session
                    .ReadAsync(null, 0, TimestampsToReturn.Both, nodes, token)
                    .ConfigureAwait(false);

                for (var i = 0; i < slice.Count; i++)
                {
                    result[slice[i].Point.Id] = ToAddressValue(OpcUaValues.ToSample(
                        slice[i].Point.Id, response.Results[i], slice[i].Point));
                }
            }
        }
        catch (OperationCanceledException) when (token.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception ex)
        {
            return SnetData.OperateResult.CreateFailureResult(Translate(ex, "read").Message);
        }

        return SnetData.OperateResult.CreateSuccessResult("ok", result);
    }

    // ── 写 ──────────────────────────────────────────────────────────────

    public override async Task<SnetData.OperateResult> WriteAsync(
        ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)> values,
        CancellationToken token = default)
    {
        var result = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
        var pending = new List<(string Name, PointRef Point, NodeId Node, Variant Value, object? Raw)>(values.Count);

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

                if (!TryResolve(point, out var node, out var error))
                {
                    result[name] = Bad(name, SnetEnum.QualityType.DataTypeError, error);
                    continue;
                }

                var variant = OpcUaValues.Encode(value, point);
                pending.Add((name, point, node!, variant, write.Value));
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                throw;
            }
            catch (DriverException ex)
            {
                result[name] = Bad(name, ToSnetQuality(QualityMap.From(ex.Kind)), ex.Message);
            }
            catch (Exception ex)
            {
                result[name] = Bad(name, SnetEnum.QualityType.Exception, ex.Message);
            }
        }

        if (pending.Count == 0) return SnetData.OperateResult.CreateSuccessResult("ok", result);

        ISession session;
        try
        {
            session = await EnsureSessionAsync(token).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (token.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception ex)
        {
            return SnetData.OperateResult.CreateFailureResult(ex.Message);
        }

        var batch = MaxNodes(session.OperationLimits?.MaxNodesPerRead);

        try
        {
            for (var offset = 0; offset < pending.Count; offset += batch)
            {
                var slice = pending.GetRange(offset, Math.Min(batch, pending.Count - offset));

                var writeValues = new WriteValueCollection(slice.Count);
                foreach (var entry in slice)
                {
                    writeValues.Add(new WriteValue
                    {
                        NodeId = entry.Node,
                        AttributeId = Attributes.Value,
                        Value = new Opc.Ua.DataValue(entry.Value) { StatusCode = StatusCodes.Good },
                    });
                }

                var response = await session.WriteAsync(null, writeValues, token).ConfigureAwait(false);

                for (var i = 0; i < slice.Count; i++)
                {
                    var status = (uint)response.Results[i];
                    var quality = OpcUaValues.FromStatus(status);
                    var ok = StatusCode.IsGood(status);

                    result[slice[i].Name] = new SnetData.AddressValue(
                        ToSnetQuality(quality), slice[i].Raw, null,
                        ok ? null : OpcUaValues.DescribeStatus(status))
                    {
                        AddressName = slice[i].Name,
                    };
                }
            }
        }
        catch (OperationCanceledException) when (token.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception ex)
        {
            return SnetData.OperateResult.CreateFailureResult(Translate(ex, "write").Message);
        }

        return SnetData.OperateResult.CreateSuccessResult("ok", result);
    }

    // ── 订阅 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 建监控项。每个点位一条 <see cref="MonitoredItem"/>；推送到达时把样本经
    /// <c>OnDataEventAsync</c> 抛出（<c>ResultData</c> 是 <c>dict&lt;AddressName, AddressValue&gt;</c>）。
    ///
    /// 成功结果的 <c>ResultData</c> 是协商出的发布周期（<see cref="TimeSpan"/>），
    /// 适配器据此向引擎回报 <c>ISubscription.PublishingInterval</c>——Snet 的
    /// <c>OperateResult</c> 没有别的字段能承载它。
    /// </summary>
    public override async Task<SnetData.OperateResult> SubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
    {
        var points = CollectPoints(address);
        if (points.Count == 0)
            return SnetData.OperateResult.CreateFailureResult("no points to subscribe");

        try
        {
            var session = await EnsureSessionAsync(token).ConfigureAwait(false);

            if (_subscription is not null)
            {
                return SnetData.OperateResult.CreateFailureResult(
                    "this connection already has a subscription; unsubscribe it before creating another");
            }

            var interval = (int)Math.Max(100, _options.PublishingInterval.TotalMilliseconds);

            var subscription = new Subscription(session.DefaultSubscription)
            {
                DisplayName = $"uic-{_basics.DeviceId}",
                PublishingEnabled = true,
                PublishingInterval = interval,
                KeepAliveCount = 10,
                LifetimeCount = 100,
            };

            session.AddSubscription(subscription);

            try
            {
                await subscription.CreateAsync(token).ConfigureAwait(false);

                foreach (var point in points)
                {
                    var node = OpcUaAddress.Parse(point.Address);

                    var item = new MonitoredItem(subscription.DefaultItem)
                    {
                        DisplayName = point.Id,
                        StartNodeId = node,
                        AttributeId = Attributes.Value,
                        SamplingInterval = interval,
                        QueueSize = 1,
                        DiscardOldest = true,
                    };

                    // 通知回调在协议栈的发布线程上执行：这里只做翻译与投递，
                    // 任何阻塞都会卡住后续通知。投递失败只记日志，不能把异常抛回栈里。
                    var captured = point;
                    item.Notification += (_, e) =>
                    {
                        if (e.NotificationValue is not MonitoredItemNotification change) return;
                        Publish(OpcUaValues.ToSample(captured.Id, change.Value, captured));
                    };

                    subscription.AddItem(item);
                }

                await subscription.ApplyChangesAsync(token).ConfigureAwait(false);
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                await TryDeleteAsync(subscription).ConfigureAwait(false);
                throw;
            }
            catch (Exception ex)
            {
                await TryDeleteAsync(subscription).ConfigureAwait(false);
                throw Translate(ex, "subscribe");
            }

            _subscription = subscription;

            // 服务端可以改写发布周期：报告协商值，而不是一厢情愿地回报配置值。
            var negotiated = subscription.CurrentPublishingInterval > 0
                ? subscription.CurrentPublishingInterval
                : interval;

            Log.LogDebug("opcua subscription to {Endpoint} created: {Count} item(s), publishing {Interval}ms",
                _options.EndpointUrl, points.Count, (int)negotiated);

            return SnetData.OperateResult.CreateSuccessResult(
                "subscribed", TimeSpan.FromMilliseconds(negotiated));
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

    public override async Task<SnetData.OperateResult> UnSubscribeAsync(
        SnetData.Address address, CancellationToken token = default)
    {
        var subscription = Interlocked.Exchange(ref _subscription, null);
        if (subscription is null) return SnetData.OperateResult.CreateSuccessResult("unsubscribed");

        // 先删监控项/订阅，再从会话上摘掉：顺序反过来会让栈在后台发布线程上
        // 继续回调一个已经无人消费的订阅。
        await TryDeleteAsync(subscription).ConfigureAwait(false);

        var session = _session;
        if (session is not null)
        {
            try { await session.RemoveSubscriptionAsync(subscription).ConfigureAwait(false); }
            catch { /* 会话可能已经断开，摘不掉也不影响关闭 */ }
        }

        return SnetData.OperateResult.CreateSuccessResult("unsubscribed");
    }

    /// <summary>
    /// 把一条推送投递给 <c>OnDataEventAsync</c> 订阅者。协议栈的回调是同步的，
    /// 异步事件只能 fire-and-forget；异常一律吞掉，绝不回到发布线程。
    /// </summary>
    private void Publish(RawSample sample)
    {
        var data = new ConcurrentDictionary<string, SnetData.AddressValue>(StringComparer.Ordinal)
        {
            [sample.PointId] = ToAddressValue(sample),
        };

        _ = PublishAsync(data);
    }

    private async Task PublishAsync(ConcurrentDictionary<string, SnetData.AddressValue> data)
    {
        try
        {
            await RaiseDataAsync(SnetData.EventDataResult.CreateSuccessResult("data", data))
                .ConfigureAwait(false);
        }
        catch
        {
            // 消费方（适配器/引擎）的异常不得回到协议栈的发布线程。
        }
    }

    private async Task TryDeleteAsync(Subscription subscription)
    {
        try { await subscription.DeleteAsync(false).ConfigureAwait(false); }
        catch { /* 删除失败不能掩盖真正的原因 */ }
    }

    public override Task<SnetData.OperateResult> GetBaseObjectAsync(CancellationToken token = default)
        => Task.FromResult(SnetData.OperateResult.CreateSuccessResult("opcua 无底层对象", null));

    // ── 会话 ────────────────────────────────────────────────────────────

    private async Task<ISession> EnsureSessionAsync(CancellationToken ct)
    {
        await _sessionLock.WaitAsync(ct).ConfigureAwait(false);
        try
        {
            if (_session is not null) return _session;

            var session = await CreateSessionAsync(ct).ConfigureAwait(false);
            _session = session;
            return session;
        }
        finally
        {
            _sessionLock.Release();
        }
    }

    private async Task<ISession> CreateSessionAsync(CancellationToken ct)
    {
        var config = await ApplicationConfigAsync(ct).ConfigureAwait(false);

        // 先拿服务端公布的端点，再按配置挑：只依赖"最安全的那个端点"会让
        // 配置里的策略形同虚设。
        EndpointDescriptionCollection endpoints;
        try
        {
            using var discovery = await DiscoveryClient
                .CreateAsync(config, new Uri(_options.EndpointUrl), DiagnosticsMasks.None, ct)
                .ConfigureAwait(false);

            endpoints = await discovery.GetEndpointsAsync(null, ct).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception ex)
        {
            throw Translate(ex, "discover");
        }

        var (_, policyUri) = OpcUaClientOptions.NormalizePolicy(_options.SecurityPolicy);
        var description = OpcUaClientOptions.SelectEndpoint(endpoints, policyUri, _options.SecurityMode);
        var endpoint = new ConfiguredEndpoint(null, description, EndpointConfiguration.Create(config));

        ISession session;
        try
        {
            // 用工厂的异步重载而不是静态 Session.Create：后者已过时，而且同步
            // 建链会把调度器线程按在网络上。updateBeforeConnect 保持 false——
            // 端点已经在上一步按配置挑好了，再发现一次可能挑到别的策略档位。
            var sessionFactory = new DefaultSessionFactory(
                new DriverTelemetryContext(new SingleLoggerFactory(Log)));

            session = await sessionFactory.CreateAsync(
                config,
                endpoint,
                updateBeforeConnect: false,
                sessionName: $"uic-{_basics.DeviceId}",
                sessionTimeout: (uint)Math.Max(10_000, _options.SessionTimeout.TotalMilliseconds),
                identity: new UserIdentity(),
                preferredLocales: null,
                ct: ct).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (ct.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception ex)
        {
            throw Translate(ex, "connect");
        }

        Log.LogInformation(
            "opcua session to {Endpoint} established ({Policy}/{Mode}, session {Session})",
            _options.EndpointUrl, _options.SecurityPolicy, _options.SecurityMode, session.SessionName);

        return session;
    }

    private async Task<ApplicationConfiguration> ApplicationConfigAsync(CancellationToken ct)
    {
        if (_appConfig is not null) return _appConfig;

        await CertGate.WaitAsync(ct).ConfigureAwait(false);
        try
        {
            if (_appConfig is not null) return _appConfig;

            var pki = _options.PkiDir;
            Directory.CreateDirectory(pki);
            Directory.CreateDirectory(Path.Combine(pki, "trusted"));
            Directory.CreateDirectory(Path.Combine(pki, "issuer"));
            Directory.CreateDirectory(Path.Combine(pki, "rejected"));

            var config = new ApplicationConfiguration
            {
                ApplicationName = _options.ApplicationName,
                ApplicationUri = _options.ApplicationUri,
                ApplicationType = ApplicationType.Client,
                ProductUri = "urn:uic:gateway",
                ClientConfiguration = new ClientConfiguration
                {
                    DefaultSessionTimeout = (int)Math.Max(10_000, _options.SessionTimeout.TotalMilliseconds),
                    MinSubscriptionLifetime = 10_000,
                },
                TransportQuotas = new TransportQuotas
                {
                    OperationTimeout = (int)Math.Max(100, _options.OperationTimeout.TotalMilliseconds),
                    MaxStringLength = 65_535,
                    MaxArrayLength = 65_535,
                    MaxByteStringLength = 1_048_576,
                    MaxMessageSize = 4_194_304,
                    MaxBufferSize = 65_535,
                    ChannelLifetime = 300_000,
                    SecurityTokenLifetime = 3_600_000,
                },
                SecurityConfiguration = new SecurityConfiguration
                {
                    ApplicationCertificate = new CertificateIdentifier
                    {
                        StoreType = "Directory",
                        StorePath = pki,
                        SubjectName = "CN=uic-gateway-client",
                    },
                    TrustedPeerCertificates = new CertificateTrustList
                    {
                        StoreType = "Directory",
                        StorePath = Path.Combine(pki, "trusted"),
                    },
                    TrustedIssuerCertificates = new CertificateTrustList
                    {
                        StoreType = "Directory",
                        StorePath = Path.Combine(pki, "issuer"),
                    },
                    RejectedCertificateStore = new CertificateTrustList
                    {
                        StoreType = "Directory",
                        StorePath = Path.Combine(pki, "rejected"),
                    },
                    AutoAcceptUntrustedCertificates = _options.AcceptUntrustedCertificates,
                    AddAppCertToTrustedStore = true,
                    RejectSHA1SignedCertificates = false,
                    MinimumCertificateKeySize = 2048,
                },

                // 协议栈在多处直接读取 TraceConfiguration，留空会在建链时抛空引用。
#pragma warning disable CS0618
                TraceConfiguration = new TraceConfiguration(),
#pragma warning restore CS0618
            };

            try
            {
                await config.ValidateAsync(ApplicationType.Client).ConfigureAwait(false);
            }
            catch (Exception ex) when (ex is not OperationCanceledException)
            {
                throw DriverException.Unsupported(Protocol, "open",
                    $"OPC UA client configuration is invalid: {ex.Message}");
            }

            var app = new ApplicationInstance(
                new DriverTelemetryContext(new SingleLoggerFactory(Log)))
            {
                ApplicationName = _options.ApplicationName,
                ApplicationType = ApplicationType.Client,
                ApplicationConfiguration = config,
            };

            try
            {
                // 证书是"这台网关"的身份：None 策略下它只用于会话身份标识，
                // Basic256Sha256 下它参与签名与加密。首次运行自动生成自签证书。
                await app.CheckApplicationInstanceCertificatesAsync(
                    silent: false, lifeTimeInMonths: null, ct).ConfigureAwait(false);
            }
            catch (OperationCanceledException) when (ct.IsCancellationRequested)
            {
                throw;
            }
            catch (Exception ex)
            {
                throw DriverException.Unsupported(Protocol, "open",
                    $"OPC UA client certificate is unavailable under '{pki}': {ex.Message}");
            }

            _appConfig = config;
            return config;
        }
        finally
        {
            CertGate.Release();
        }
    }

    private async Task CloseSessionAsync()
    {
        var session = Interlocked.Exchange(ref _session, null);
        if (session is null) return;

        try
        {
            using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(5));
            await session.CloseAsync(timeout.Token).ConfigureAwait(false);
        }
        catch { /* 关闭期异常忽略：连接已经拆掉，报错也没有可恢复的动作 */ }

        session.Dispose();
    }

    // ── 点位 ────────────────────────────────────────────────────────────

    /// <summary>
    /// 从 <c>AddressExtendParam</c> 取回完整点位。取不到的点（例如调用方只用
    /// <c>AddressName</c> 构造了 Address）不猜、也不发请求，由上层看到「无数据」。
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

    private static bool TryResolve(PointRef point, out NodeId? node, out string? error)
    {
        try
        {
            node = OpcUaAddress.Parse(point.Address);
            error = null;
            return true;
        }
        catch (DriverException ex)
        {
            node = null;
            error = ex.Message;
            return false;
        }
    }

    // ── 映射 ────────────────────────────────────────────────────────────

    private static SnetData.AddressValue ToAddressValue(RawSample sample)
        => new(ToSnetQuality(sample.Quality), sample.Value, null, sample.Error,
                sample.DeviceTime?.UtcDateTime ?? DateTime.Now)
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

    private static SnetData.AddressValue Bad(
        string name, SnetEnum.QualityType quality, string? message)
        => new(quality, null, null, message) { AddressName = name };

    private DriverException Translate(Exception ex, string op)
    {
        if (ex is DriverException driver) return driver;

        if (ex is ServiceResultException sre)
        {
            var quality = OpcUaValues.FromStatus(sre.StatusCode);
            var kind = OpcUaValues.KindFromStatus(sre.StatusCode);
            var temporary = quality is QualityType.Exception or QualityType.Exception;

            return new DriverException(kind, Protocol, op,
                $"{OpcUaValues.DescribeStatus(sre.StatusCode)}: {sre.Message}", temporary, sre);
        }

        if (ex is TimeoutException)
            return DriverException.Timeout(Protocol, op, ex.Message, ex);

        if (ex is System.Net.Sockets.SocketException socket)
            return DriverException.Connection(Protocol, op, socket.Message, socket);

        return new DriverException(ErrorKind.Internal, Protocol, op, ex.Message, temporary: false, ex);
    }
}