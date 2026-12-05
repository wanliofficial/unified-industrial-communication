using System.Diagnostics;
using Microsoft.Extensions.Logging;
using Opc.Ua;
using Opc.Ua.Client;
using Opc.Ua.Configuration;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Modbus;
using Uic.Driver.Virtual;
using Uic.Obs;
using Uic.Runtime;

namespace Uic.Tests;

/// <summary>
/// 北向 OPC UA 的端到端验收：匿名会话连上来之后，浏览、读、写、订阅都必须真的可用。
///
/// 用标准客户端而不是自己拼二进制：OPC UA 的握手（Hello/Ack、OpenSecureChannel、
/// CreateSession、CreateSubscription）一步都不能省，只有第三方栈能证明我们没有
/// 「看起来像 OPC UA」而是真的兼容。
///
/// 默认跳过（--opcua 开启）：它要生成证书、绑端口，启动开销明显高于纯函数用例。
/// </summary>
internal static class OpcUaTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("opcua/anonymous_session_read_write_subscribe", RunAsync, Flag: "opcua"));
    }

    /// <summary>自定义设备对象类型名，须与 UicNodeManager 的 DeviceTypeName 常量一致。</summary>
    private const string DeviceTypeName = "DeviceType";

    private static async Task RunAsync(TestContext t)
    {
        const string site = "opcua-site";

        var port = Ip.FreePort();
        var endpoint = $"opc.tcp://127.0.0.1:{port}";

        var ring = new RingBufferLogProvider(128);
        using var logs = LoggerFactory.Create(builder =>
        {
            builder.ClearProviders();
            builder.AddProvider(ring);
            builder.SetMinimumLevel(LogLevel.Warning);
        });

        var runtime = await GatewayRuntime.CreateAsync(
            new RuntimeOptions
            {
                DataDir = t.TempDir,
                GatewayVersion = "0.0.0-test",
                Fallback = () => BuildConfig(endpoint, site),
            },
            Drivers(),
            logs,
            ring,
            t.Ct);

        try
        {
            using var session = await ConnectAsync(t, endpoint);

            t.Ok(session.Connected, "the session is connected");

            // ---- 浏览：Objects/UIC/{site}/{device} ----
            var uic = Browse(session, ObjectIds.ObjectsFolder, ReferenceTypeIds.Organizes)
                .FirstOrDefault(r => r.DisplayName.Text == "UIC");
            t.Ok(uic is not null, "Objects/UIC exists");
            if (uic is null) return;

            var uicNode = ExpandedNodeId.ToNodeId(uic.NodeId, session.NamespaceUris);
            t.Equal(2, uicNode.NamespaceIndex, "the UIC namespace is index 2");

            var siteNode = Browse(session, uicNode, ReferenceTypeIds.Organizes)
                .FirstOrDefault(r => r.DisplayName.Text == site);
            t.Ok(siteNode is not null, $"UIC/{site} exists");
            if (siteNode is null) return;

            var devices = Browse(session, ExpandedNodeId.ToNodeId(siteNode.NodeId, session.NamespaceUris),
                ReferenceTypeIds.Organizes);

            t.Equal(1, devices.Count, "one device under the site");
            t.Equal("虚拟设备", devices[0].DisplayName.Text, "device display name comes from the config");
            t.Equal($"{site}.v1", devices[0].NodeId.Identifier?.ToString(), "device node id is site-scoped");

            // 设备节点必须带「自定义类型定义」：TypeDefinition 是网关自定义的 DeviceType
            //（FolderType 的子类型），不是裸 FolderType。§3.3「设备节点带类型定义」此前零断言：
            // 把 device 的 TypeDefinitionId 改回 FolderType，OPC UA 客户端按类型筛选就找不到设备，
            // 而 browse 只看 DisplayName/node id 的用例照常全绿。
            var deviceType = ExpandedNodeId.ToNodeId(devices[0].TypeDefinition, session.NamespaceUris);
            t.Equal(new NodeId(DeviceTypeName, uicNode.NamespaceIndex), deviceType,
                "the device node carries the custom DeviceType, not a bare FolderType");
            // 自定义类型本身也要真的存在并能被浏览到（否则客户端按类型反查会扑空）。
            var typeFolder = Browse(session, ObjectIds.ObjectTypesFolder, ReferenceTypeIds.HasSubtype);
            t.Ok(typeFolder.Any(r => r.DisplayName.Text == DeviceTypeName),
                "the custom DeviceType is registered under ObjectTypes");

            var points = Browse(session,
                ExpandedNodeId.ToNodeId(devices[0].NodeId, session.NamespaceUris),
                ReferenceTypeIds.HasComponent);

            var pointIds = points.Select(p => p.NodeId.Identifier?.ToString()).ToArray();
            t.Ok(pointIds.Contains($"{site}.v1.temp"), $"the device exposes temp (got {string.Join(", ", pointIds)})");
            t.Ok(pointIds.Contains($"{site}.v1.flag"), "the device exposes flag");

            // 点位必须是 BaseDataVariableState（BaseDataVariableType），§3.3「点位是 BaseDataVariableState」
            // 此前零断言：把 point 的 TypeDefinitionId 换成 FolderType，客户端按变量类型筛选就取不到点位，
            // browse 照常列出它们。逐点核对类型定义，证明它们确实是变量节点而非被摆错的文件夹节点。
            foreach (var point in points)
            {
                var type = ExpandedNodeId.ToNodeId(point.TypeDefinition, session.NamespaceUris);
                t.Equal(VariableTypeIds.BaseDataVariableType, type,
                    $"point {point.NodeId.Identifier} is a BaseDataVariableState");
            }

            // ---- 读 ----
            var temperatureId = new NodeId($"{site}.v1.temp", uicNode.NamespaceIndex);
            var value = ReadEventually(session, temperatureId, t);

            t.Ok(StatusCode.IsGood(value.StatusCode), $"read {temperatureId} ({value.StatusCode})");
            t.Close(55, Convert.ToDouble(value.Value, System.Globalization.CultureInfo.InvariantCulture),
                1e-6, "value comes from the const waveform");

            // ---- 可写性只在点位可写时才开放 CurrentWrite ----
            // 这是 OPC UA 写路径的闸门：node manager 的 Write 只有在 UserAccessLevel 含
            // CurrentWrite 时才放行，否则回 BadNotWritable。而 UserAccessLevel 又由
            // point.Writable && AllowAnonymousWrite 决定——「可写点报 CurrentWrite、只读点不报」
            // 是这条闸门的正反面，此前零断言：把三元表达式写死成恒「读写」，写只读点会真的被写进去。
            var roId = new NodeId($"{site}.v1.ro", uicNode.NamespaceIndex);

            var tempAccess = ReadUserAccessLevel(session, temperatureId);
            t.Ok((tempAccess & AccessLevels.CurrentWrite) != 0,
                $"a writable point advertises CurrentWrite (got 0x{tempAccess:x2})");

            var roAccess = ReadUserAccessLevel(session, roId);
            t.Ok((roAccess & AccessLevels.CurrentWrite) == 0,
                $"a read-only point must NOT advertise CurrentWrite, else the UA write path could write it (got 0x{roAccess:x2})");

            // ---- 写 ----
            var write = new WriteValue
            {
                NodeId = temperatureId,
                AttributeId = Attributes.Value,
                Value = new Opc.Ua.DataValue(new Variant(77.5)) { StatusCode = StatusCodes.Good },
            };

            session.Write(null, new WriteValueCollection { write }, out var statuses, out _);
            t.Ok(StatusCode.IsGood(statuses[0]), $"write {temperatureId} = 77.5 ({statuses[0]})");

            var after = ReadEventually(session, temperatureId, t, expected: 77.5);
            t.Close(77.5, Convert.ToDouble(after.Value, System.Globalization.CultureInfo.InvariantCulture),
                1e-6, "the written value is read back");

            // ---- datetime：必须映射成 OPC UA DateTime，而不是数字或字符串 ----
            var stampId = new NodeId($"{site}.v1.stamp", uicNode.NamespaceIndex);
            var stamp = ReadEventually(session, stampId, t);

            t.Ok(StatusCode.IsGood(stamp.StatusCode), $"read {stampId} ({stamp.StatusCode})");
            t.Ok(stamp.Value is DateTime, $"datetime points surface as DateTime (got {stamp.Value?.GetType().Name})");

            var readAt = ((DateTime)stamp.Value!).ToUniversalTime();
            t.Ok(Math.Abs((DateTime.UtcNow - readAt).TotalMinutes) < 5,
                $"the virtual device reports a current timestamp (got {readAt:O})");

            // 写回一个固定时刻：FromClr 必须按 UTC 解释，写后回读要得到同一毫秒。
            var fixedAt = new DateTime(2026, 11, 5, 12, 47, 46, 123, DateTimeKind.Utc);
            var stampWrite = new WriteValue
            {
                NodeId = stampId,
                AttributeId = Attributes.Value,
                Value = new Opc.Ua.DataValue(new Variant(fixedAt)) { StatusCode = StatusCodes.Good },
            };

            session.Write(null, new WriteValueCollection { stampWrite }, out var stampStatuses, out _);
            t.Ok(StatusCode.IsGood(stampStatuses[0]), $"write {stampId} ({stampStatuses[0]})");

            var stampBack = ReadEventually(session, stampId, t,
                accept: v => v is DateTime dt && dt.ToUniversalTime() == fixedAt);
            t.Ok(stampBack.Value is DateTime back && back.ToUniversalTime() == fixedAt,
                $"the written datetime is read back (got {stampBack.Value})");

            // 服务端自己数的「接到的写请求」与「失败的写请求」：这两条是
            // uic_opcua_writes_total / uic_opcua_write_failures_total 的唯一数据源。
            // 只断言值被写进去还不够——计数器不涨的话，看板上「有人在写」永远是 0。
            var nodeManager = runtime.OpcUaServer!.NodeManager;
            t.Equal(2L, nodeManager.Writes,
                $"both writes reached the server (got {nodeManager.Writes})");
            t.Equal(0L, nodeManager.WriteFailures,
                $"no write failed (got {nodeManager.WriteFailures})");

            // 这两条 gauge 是 uic_opcua_writes_total / uic_opcua_write_failures_total
            // 的**唯一**数据源：看板「有人在写」靠的是 /api/v1/metrics 的导出值，不是
            // node manager 内部的计数器。上面钉住的是内部计数——把 RegisterGauges 里
            // 那两行 `() => _opcUa?.NodeManager.Writes ?? 0` 的接线写错（绑到别的字段、
            // 硬编码成常量、或整个 gauge 没注册），抓取端照样拿得到旧名、用例全绿。
            // FR-OPS-05 明列「OPC UA...有序列」，这里把「内部计数 → Prometheus 导出」这条链
            // 钉死：渲染真实注册表，两条 gauge 都必须以各自计数器的真值出现在文本里。
            // 两条断言各绑一条独立的 gauge 注册（Writes / WriteFailures），分别扰动。
            var metrics = runtime.Metrics.RenderPrometheus();
            t.Equal(2d, ContractTests.MetricValue(metrics, "uic_opcua_writes_total"),
                "the accepted-writes gauge mirrors the server's write counter");
            t.Equal(0d, ContractTests.MetricValue(metrics, "uic_opcua_write_failures_total"),
                "the failed-writes gauge mirrors the server's write-failure counter");

            // ---- 订阅 ----
            var subscription = new Subscription(session.DefaultSubscription)
            {
                PublishingInterval = 200,
                PublishingEnabled = true,
                KeepAliveCount = 10,
                LifetimeCount = 100,
            };

            session.AddSubscription(subscription);
            await subscription.CreateAsync().ConfigureAwait(false);

            try
            {
                var tcs = new TaskCompletionSource<object?>(TaskCreationOptions.RunContinuationsAsynchronously);

                var item = new MonitoredItem(subscription.DefaultItem)
                {
                    DisplayName = "temp",
                    StartNodeId = temperatureId,
                    AttributeId = Attributes.Value,
                    SamplingInterval = 100,
                    QueueSize = 10,
                };

                item.Notification += (_, e) =>
                {
                    if (e.NotificationValue is MonitoredItemNotification change)
                    {
                        tcs.TrySetResult(change.Value.Value);
                    }
                };

                subscription.AddItem(item);
                await subscription.ApplyChangesAsync().ConfigureAwait(false);

                var notified = await Task.WhenAny(tcs.Task, Task.Delay(TimeSpan.FromSeconds(10), t.Ct))
                    .ConfigureAwait(false);

                t.Ok(notified == tcs.Task, "a data change notification arrives");
            }
            finally
            {
                await subscription.DeleteAsync(false).ConfigureAwait(false);
            }
        }
        finally
        {
            await runtime.DisposeAsync();
        }
    }

    /// <summary>读某个节点的 <c>UserAccessLevel</c> 属性（OPC UA 写路径据此判断可否写）。</summary>
    private static byte ReadUserAccessLevel(Session session, NodeId id)
    {
        var readIds = new ReadValueIdCollection
        {
            new ReadValueId { NodeId = id, AttributeId = Attributes.UserAccessLevel },
        };

        var results = new DataValueCollection();
        session.Read(null, 0, TimestampsToReturn.Neither, readIds, out results, out _);
        return Convert.ToByte(results[0].Value, System.Globalization.CultureInfo.InvariantCulture);
    }

    private static Opc.Ua.DataValue ReadEventually(
        Session session, NodeId id, TestContext t, double? expected = null, Func<object?, bool>? accept = null)
    {
        var value = session.ReadValue(id);
        var deadline = Stopwatch.StartNew();

        while (deadline.Elapsed < TimeSpan.FromSeconds(10))
        {
            if (StatusCode.IsGood(value.StatusCode) && value.Value is not null)
            {
                if (expected is null && accept is null) return value;
                if (accept is not null && accept(value.Value)) return value;

                if (expected is not null)
                {
                    var actual = Convert.ToDouble(value.Value, System.Globalization.CultureInfo.InvariantCulture);
                    if (Math.Abs(actual - expected.Value) <= 1e-6 * Math.Max(1, Math.Abs(expected.Value)))
                        return value;
                }
            }

            Thread.Sleep(50);
            value = session.ReadValue(id);
        }

        return value;
    }

    private static async Task<Session> ConnectAsync(TestContext t, string endpointUrl)
    {
        var pki = Path.Combine(t.TempDir, "client-pki");

        var config = new ApplicationConfiguration
        {
            ApplicationName = "uic-tests-client",
            ApplicationUri = "urn:uic:tests:client",
            ApplicationType = ApplicationType.Client,
            SecurityConfiguration = new SecurityConfiguration
            {
                ApplicationCertificate = new CertificateIdentifier
                {
                    StoreType = "Directory",
                    StorePath = pki,
                    SubjectName = "CN=uic-tests-client",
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
                AutoAcceptUntrustedCertificates = true,
            },
            ClientConfiguration = new ClientConfiguration
            {
                DefaultSessionTimeout = 60_000,
                MinSubscriptionLifetime = 10_000,
            },
        };

        await config.ValidateAsync(ApplicationType.Client).ConfigureAwait(false);

        var app = new ApplicationInstance
        {
            ApplicationName = "uic-tests-client",
            ApplicationType = ApplicationType.Client,
            ApplicationConfiguration = config,
        };

        await app.CheckApplicationInstanceCertificatesAsync(false, 0, t.Ct).ConfigureAwait(false);

        var description = CoreClientUtils.SelectEndpoint(config, endpointUrl, useSecurity: false);
        var endpoint = new ConfiguredEndpoint(null, description, EndpointConfiguration.Create(config));

        return await Session.Create(config, endpoint, updateBeforeConnect: false, sessionName: "uic-tests",
            sessionTimeout: 60_000, identity: new UserIdentity(), preferredLocales: null, ct: t.Ct)
            .ConfigureAwait(false);
    }

    private static List<ReferenceDescription> Browse(Session session, NodeId parent, NodeId referenceType)
    {
        var description = new BrowseDescription
        {
            NodeId = parent,
            BrowseDirection = BrowseDirection.Forward,
            ReferenceTypeId = referenceType,
            IncludeSubtypes = true,
            NodeClassMask = 0,
            ResultMask = (uint)BrowseResultMask.All,
        };

        session.Browse(null, null, 0u, new BrowseDescriptionCollection { description },
            out var results, out _);

        var all = new List<ReferenceDescription>();
        var result = results[0];
        if (result.References is not null) all.AddRange(result.References);

        while (result.ContinuationPoint is { Length: > 0 })
        {
            session.BrowseNext(null, false, new ByteStringCollection { result.ContinuationPoint },
                out var next, out _);

            result = next[0];
            if (result.References is not null) all.AddRange(result.References);
        }

        return all;
    }

    private static DriverRegistry Drivers()
    {
        var registry = new DriverRegistry();
        registry.Register(ModbusMasterDriver.Tcp(), ModbusMasterDriver.Rtu(), ModbusMasterDriver.Ascii());
        registry.Register(new VirtualDriver());
        return registry;
    }

    private static ConfigDocument BuildConfig(string endpoint, string site) => new()
    {
        SchemaVersion = 1,
        Site = site,
        Description = "opc ua contract test",
        Channels = new List<Channel>
        {
            new() { Id = "virtual-bus", Protocol = "virtual", Transport = "none" },
        },
        Devices = new List<Device>
        {
            new()
            {
                Id = "v1",
                Name = "虚拟设备",
                ChannelId = "virtual-bus",
                Interval = TimeSpan.FromMilliseconds(200),
                Labels = new Dictionary<string, string>(StringComparer.Ordinal)
                {
                    ["mode"] = "const",
                    ["baseline"] = "55",
                    ["amplitude"] = "1",
                },
                Points = new List<Point>
                {
                    new()
                    {
                        Id = "temp",
                        Name = "温度",
                        Address = Address.Register("holding", 0),
                        DataType = DataType.Float64,
                        Unit = "°C",
                    },
                    new()
                    {
                        Id = "flag",
                        Name = "标志位",
                        Address = Address.Register("coil", 0),
                        DataType = DataType.Bool,
                    },
                    new()
                    {
                        Id = "stamp",
                        Name = "采集时间戳",
                        Address = Address.Register("holding", 10),
                        DataType = DataType.DateTime,
                    },
                    new()
                    {
                        Id = "ro",
                        Name = "只读测点",
                        Address = Address.Register("holding", 20),
                        DataType = DataType.UInt16,
                        // 显式只读：验收「可写性只在点位可写时才开放 CurrentWrite」这条闸门。
                        Writable = false,
                    },
                },
            },
        },
        Northbound = new NorthboundOptions
        {
            OpcUa = new OpcUaOptions
            {
                Enabled = true,
                Endpoint = endpoint,
                AllowAnonymousRead = true,

                // 验收要覆盖写路径；生产配置默认关闭匿名写（只读更安全）。
                AllowAnonymousWrite = true,
                SecurityPolicy = "None",
            },
        },
    };

    /// <summary>端口分配：绑一次 0 号端口取到系统给的值，再让给服务端。</summary>
    private static class Ip
    {
        public static int FreePort()
        {
            var listener = new System.Net.Sockets.TcpListener(System.Net.IPAddress.Loopback, 0);
            listener.Start();
            var port = ((System.Net.IPEndPoint)listener.LocalEndpoint).Port;
            listener.Stop();
            return port;
        }
    }
}
