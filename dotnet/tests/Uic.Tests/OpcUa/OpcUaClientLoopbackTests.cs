using System.Net;
using System.Net.Sockets;
using Microsoft.Extensions.Logging.Abstractions;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.OpcUa;
using Uic.Engine;
using Uic.OpcUa;

namespace Uic.Tests;

/// <summary>
/// OPC UA 客户端驱动的回环验收：驱动连本仓自带的 UA 服务端，走真实的会话与网络。
///
/// 纯函数用例（<see cref="OpcUaClientTests"/>）证明翻译规则对，这里证明「真的能连上、
/// 能批量读、能写、推送能到」。两端都是本仓代码，所以这不能替代与第三方 PLC/SCADA 的
/// 兼容性验证；Basic256Sha256 也一样——本仓服务端只提供 None，攻击面更大的那条路径
/// 只能靠端点选择用例守住「不静默降级」。这两条缺口写进 protocol-status.md。
/// </summary>
internal static class OpcUaClientLoopbackTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("opcua/client_read_write_subscribe", ReadWriteSubscribe, Flag: "opcua"));
        tests.Add(new TestCase("opcua/client_secure_policy_fails_without_match",
            SecurePolicyFailsWithoutMatch, Flag: "opcua"));
        tests.Add(new TestCase("opcua/client_splits_reads_by_server_operation_limit",
            SplitsReadsByServerOperationLimit, Flag: "opcua"));
        tests.Add(new TestCase("opcua/client_ignores_configured_credentials_and_stays_anonymous",
            IgnoresConfiguredCredentialsAndStaysAnonymous, Flag: "opcua"));
    }

    private static async Task ReadWriteSubscribe(TestContext t)
    {
        await using var server = await OpcUaServerFixture.StartAsync(t).ConfigureAwait(false);

        await using var conn = Connect(t, server.Port, "None");

        // 探活必须真的读一次服务端状态：只握手不读，会把「能连不能读」判成健康。
        await conn.ProbeAsync(t.Ct).ConfigureAwait(false);
        t.Ok(true, "probe reads ServerStatus.CurrentTime");

        var temp = Point("temp", server.NodeIdText("v1", "temp"), DataType.Float64);
        var flag = Point("flag", server.NodeIdText("v1", "flag"), DataType.Bool);
        var count = Point("count", server.NodeIdText("v1", "count"), DataType.UInt16);

        // 一个不存在的节点：地址错误必须只影响它自己，不能拖垮同一轮里正确的点位。
        var missing = Point("missing", "ns=2;s=does.not.exist", DataType.Float64);

        var spans = new[]
        {
            new ReadSpan("span-0", new[] { temp }),
            new ReadSpan("span-1", new[] { flag }),
            new ReadSpan("span-2", new[] { count }),
            new ReadSpan("span-3", new[] { missing }),
        };

        var samples = await conn.ReadAsync(spans, t.Ct).ConfigureAwait(false);
        var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

        t.Equal(4, samples.Count, "every point is reported back");
        t.Equal(QualityType.Normal, byId["temp"].Quality, "temp reads good");
        t.Close(55, byId["temp"].Value!.AsNumber(), 1e-6, "temp comes from the const waveform");
        t.Equal(QualityType.Normal, byId["flag"].Quality, "flag reads good");
        t.Equal(QualityType.Normal, byId["count"].Quality, "count reads good");
        t.Ok(byId["temp"].DeviceTime is not null, "the server timestamp is carried into the sample");

        t.Equal(QualityType.DataTypeError, byId["missing"].Quality,
            "an unknown node is an address error, not a link failure");
        t.Ok(byId["missing"].Value is null, "an unknown node has no value");
        t.Contains(byId["missing"].Error ?? string.Empty, "BadNodeIdUnknown",
            "the sample names the server status");

        // ---- 写 ----
        var write = new WriteCommand(temp, DataValue.Number(DataType.Float64, 77.5));
        var written = await conn.WriteAsync(new[] { write }, t.Ct).ConfigureAwait(false);

        t.Ok(written[0].Ok, $"write temp = 77.5 ({written[0].Error})");
        t.Equal(QualityType.Normal, written[0].Quality, "a successful write reports good quality");

        // 服务端的点位缓存按设备周期刷新，写完立刻读到的可能还是上一轮的值；
        // 给一两轮采集的时间，而不是把「缓存还没刷新」当成写失败。
        var afterWrite = await ReadEventuallyAsync(conn, temp, 77.5, t).ConfigureAwait(false);

        t.Close(77.5, afterWrite.Value!.AsNumber(), 1e-6, "the written value is read back");

        // 越界值在本地就被拒绝：让它上网只会得到一句 BadOutOfRange，还得回查是哪一段。
        var overflow = await conn.WriteAsync(
            new[] { new WriteCommand(count, DataValue.Number(DataType.UInt16, 70_000)) },
            t.Ct).ConfigureAwait(false);

        t.Ok(!overflow[0].Ok, "an out-of-range write is refused");
        t.Equal(QualityType.DataTypeError, overflow[0].Quality, "an out-of-range write is a point-table problem");

        // 写一个不存在的节点：失败要落在那个点位上，其余点位不受影响。
        var results = await conn.WriteAsync(new[]
        {
            new WriteCommand(missing, DataValue.Number(DataType.Float64, 1)),
            new WriteCommand(temp, DataValue.Number(DataType.Float64, 66)),
        }, t.Ct).ConfigureAwait(false);

        t.Ok(!results[0].Ok, "writing an unknown node fails");
        t.Ok(results[1].Ok, "the other write in the same batch still succeeds");

        // ---- 订阅 ----
        var wave = Point("wave", server.NodeIdText("v2", "wave"), DataType.Float64);

        var received = new TaskCompletionSource<RawSample>(TaskCreationOptions.RunContinuationsAsynchronously);

        await using var subscription = await ((ISubscriptionSession)conn).SubscribeAsync(
            new[] { wave },
            sample =>
            {
                // 回调在协议栈的发布线程上：这里只投递，不做任何阻塞。
                if (sample.Quality == QualityType.Normal) received.TrySetResult(sample);
                return ValueTask.CompletedTask;
            },
            t.Ct).ConfigureAwait(false);

        t.Ok(subscription.PublishingInterval > TimeSpan.Zero, "the negotiated publishing interval is reported");

        var notified = await Task.WhenAny(received.Task, Task.Delay(TimeSpan.FromSeconds(15), t.Ct))
            .ConfigureAwait(false);

        t.Ok(notified == received.Task, "a subscription notification arrives");
        t.Equal(QualityType.Normal, received.Task.Result.Quality, "the pushed sample is good");
        t.Ok(received.Task.Result.Value is not null, "the pushed sample carries a value");
    }

    /// <summary>
    /// 配置要求 Basic256Sha256，对端只提供 None：必须在选端点这一层失败并说清原因。
    /// 这是整个「不静默降级」承诺的端到端证据——纯函数用例证明选择逻辑，这里证明
    /// 它真的接在连接路径上。
    /// </summary>
    private static async Task SecurePolicyFailsWithoutMatch(TestContext t)
    {
        await using var server = await OpcUaServerFixture.StartAsync(t).ConfigureAwait(false);

        var labels = new Dictionary<string, string>(StringComparer.Ordinal)
        {
            ["securityPolicy"] = "Basic256Sha256",
        };

        await using var conn = Connect(t, server.Port, "None", labels);

        var failure = await t.ThrowsAsync<DriverException>(
            () => conn.ProbeAsync(t.Ct), "a missing security endpoint fails the connection").ConfigureAwait(false);

        // 1a 起适配器只按 OperateResult.Status 判成败，驱动侧的错误分类不再透传；
        // 选端点失败落到 Connection，原因仍由消息完整带出（下面三条钉住「不静默降级」）。
        t.Equal(ErrorKind.Connection, failure.Kind, "the mismatch is not retried blindly");
        t.Contains(failure.Message, "does not offer", "the error says the endpoint is missing");
        t.Contains(failure.Message, "Basic256Sha256/SignAndEncrypt",
            "the error names what was asked for");
        t.Contains(failure.Message, "None/None", "the error lists what the server actually offers");
    }

    /// <summary>
    /// 服务端声明 <c>MaxNodesPerRead=2</c>，一轮读 5 个点位必须真的拆成 2/2/1 三次 Read。
    ///
    /// 为什么必须数调用：FR-COL-05 承诺「按 MaxNodesPerRead 分片」，而这套协议栈的服务端
    /// 只**公布**这个上限、并不拒绝超限请求（实测把客户端批量强制成 500，5 个点位一次打包
    /// 仍然读成功）。所以「读到值」根本不能证明分片——只有直接记账每次 Read 携带的节点数
    /// 才能区分「拆了」与「打包」。纯函数用例 <c>batch_size_never_zero_and_follows_operation_limit</c>
    /// 只证明「批量算得对」，证明不了 <c>ReadAsync</c> 真的按它循环。生产服务端不声明上限
    /// （见 <c>BuildServerConfiguration</c>），这里用测试专用注入点把上限设小，让真实客户端
    /// 走到分片路径。服务端**不强制**上限这一点正是风险所在：真遇到严格的第三方服务端，
    /// 一次超限请求会被整批拒绝，现场表现为「所有点位一起读失败」。
    /// </summary>
    private static async Task SplitsReadsByServerOperationLimit(TestContext t)
    {
        const string site = "opcua-batch-site";
        var port = FreePort();

        var config = new ConfigDocument
        {
            SchemaVersion = 1,
            Site = site,
            Channels = new List<Channel>
            {
                new() { Id = "virtual-bus", Protocol = "virtual", Transport = "none" },
            },
            Devices = new List<Device>
            {
                new()
                {
                    Id = "d1",
                    Name = "批量读设备",
                    ChannelId = "virtual-bus",
                    Interval = TimeSpan.FromMilliseconds(200),
                    Points = Enumerable.Range(0, 5).Select(i => new Point
                    {
                        Id = $"p{i}",
                        Address = Address.Register("holding", i),
                        DataType = DataType.UInt16,
                    }).ToList(),
                },
            },
            Northbound = new NorthboundOptions
            {
                OpcUa = new OpcUaOptions
                {
                    Enabled = true,
                    Endpoint = $"opc.tcp://127.0.0.1:{port}",
                    AllowAnonymousRead = true,
                    AllowAnonymousWrite = true,
                    SecurityPolicy = "None",
                },
            },
        };

        // 地址空间启动时从缓存取初值；先放好值，读回来才有 Good 质量。
        var cache = new PointCache();
        for (var i = 0; i < 5; i++)
        {
            cache.Set(new Sample("d1", $"p{i}", DataValue.Number(DataType.UInt16, i + 10),
                QualityType.Normal, null, null, DateTimeOffset.UtcNow, (ulong)(i + 1)));
        }

        var options = OpcUaServerOptions.FromConfig(config.Northbound.OpcUa, t.TempDir, site);
        // 一次最多 2 个节点；5 个点位 → 2/2/1。
        options.MaxNodesPerReadForTests = 2;

        var scheduler = new Scheduler(new DaqRegistry(), cache, NullLoggerFactory.Instance);
        await using var server = await UicOpcUaServer.StartAsync(
            options, cache, scheduler, config, NullLoggerFactory.Instance, t.Ct).ConfigureAwait(false);

        var channel = ChannelFor(port);
        var device = DeviceFor(port, "None");
        var daq = (OpcUaDaq)new OpcUaFactory(t.TempDir).Create(device, channel);
        await using var conn = new DaqSession(daq, channel.Protocol);

        var points = Enumerable.Range(0, 5)
            .Select(i => Point($"p{i}", $"ns=2;s={site}.d1.p{i}", DataType.UInt16))
            .ToArray();

        var samples = await conn.ReadAsync(new[] { new ReadSpan("all", points) }, t.Ct)
            .ConfigureAwait(false);

        t.Equal(5, samples.Count, "every point comes back across the split calls");
        t.Equal("p0,p1,p2,p3,p4", string.Join(",", samples.Select(s => s.PointId)),
            "results keep the requested order across slices");
        t.Equal("10,11,12,13,14",
            string.Join(",", samples.Select(s => s.Value!.AsNumber().ToString("0"))),
            "each slice reads the node it was asked for");
        for (var i = 0; i < samples.Count; i++)
            t.Equal(QualityType.Normal, samples[i].Quality, $"point p{i} keeps its quality across slices");

        var batches = daq.ReadBatchSizes;
        t.Equal("2,2,1", string.Join(",", batches),
            "5 points with a declared MaxNodesPerRead of 2 become three Read calls, not one oversized call");
    }

    /// <summary>
    /// protocol-status.md §3.4 :251 明确写「身份：匿名（<c>UserIdentity</c> 空实例）。用户名/口令链路
    /// 没有接进驱动，配置了也不会试图登录」。这条声明此前零断言：回环用例都以匿名身份连，但没人
    /// 证明「即使配了用户名/口令，仍然走匿名」。
    ///
    /// 内置服务端只公布 <c>Anonymous</c> 用户令牌（<c>UicOpcUaServer</c> 的 <c>UserTokenPolicies</c>
    /// 只有 anonymous）。一旦客户端真的带用户名/口令去登录，客户端栈找不到 UserName 令牌档位、
    /// 会话直接失败。所以「配了一个故意写错的口令仍能读到 Good 值」正好证明它没有试图登录。
    /// 若把 <c>new UserIdentity()</c> 改成 <c>new UserIdentity(user, pass)</c>，这条会立刻失败。
    /// </summary>
    private static async Task IgnoresConfiguredCredentialsAndStaysAnonymous(TestContext t)
    {
        await using var server = await OpcUaServerFixture.StartAsync(t).ConfigureAwait(false);

        // 故意配置一组用户名/口令：驱动不读它们，连接仍应走匿名。
        var labels = new Dictionary<string, string>(StringComparer.Ordinal)
        {
            ["username"] = "operator",
            ["password"] = "deliberately-wrong-password",
        };

        await using var conn = Connect(t, server.Port, "None", labels);

        // 探活会真的建会话：若带着用户名/口令去登录，服务端只有匿名档位，这里就会抛。
        await conn.ProbeAsync(t.Ct).ConfigureAwait(false);

        var temp = Point("temp", server.NodeIdText("v1", "temp"), DataType.Float64);
        var samples = await conn.ReadAsync(
            new[] { new ReadSpan("auth", new[] { temp }) }, t.Ct).ConfigureAwait(false);

        t.Equal(QualityType.Normal, samples[0].Quality,
            "configured credentials did not trigger a login attempt; the session stayed anonymous");
    }

    /// <summary>绑一次 0 号端口取系统分配值，随即将端口让给服务端。</summary>
    private static int FreePort()
    {
        var listener = new TcpListener(IPAddress.Loopback, 0);
        listener.Start();
        var port = ((IPEndPoint)listener.LocalEndpoint).Port;
        listener.Stop();
        return port;
    }

    /// <summary>轮询读到期望值；超时后返回最后一次结果，让断言报出真实的偏差。</summary>
    private static async Task<RawSample> ReadEventuallyAsync(
        IDeviceSession conn, PointRef point, double expected, TestContext t)
    {
        var span = new[] { new ReadSpan("poll", new[] { point }) };
        var deadline = DateTimeOffset.UtcNow.AddSeconds(10);

        RawSample sample;
        do
        {
            var samples = await conn.ReadAsync(span, t.Ct).ConfigureAwait(false);
            sample = samples[0];

            if (sample.Value is not null && Math.Abs(sample.Value.AsNumber() - expected) < 1e-6)
                return sample;

            await Task.Delay(100, t.Ct).ConfigureAwait(false);
        }
        while (DateTimeOffset.UtcNow < deadline);

        return sample;
    }

    /// <summary>
    /// 建一条到回环服务端的会话。走的是与生产同一条链路：<c>OpcUaFactory</c> → 单例池里的
    /// <see cref="OpcUaDaq"/> → <see cref="DaqSession"/> 适配器；不再是旧 <c>IConn</c>。
    /// </summary>
    private static DaqSession Connect(
        TestContext t,
        int port,
        string policy,
        Dictionary<string, string>? labels = null)
    {
        var channel = ChannelFor(port);
        var device = DeviceFor(port, policy, labels);
        return new DaqSession(new OpcUaFactory(t.TempDir).Create(device, channel), channel.Protocol);
    }

    private static Channel ChannelFor(int port) => new()
    {
        Id = "ua-server",
        Protocol = OpcUaValues.Protocol,
        Transport = "tcp",
        Host = "127.0.0.1",
        Port = port,
    };

    private static Device DeviceFor(
        int port, string policy, Dictionary<string, string>? labels = null)
    {
        var dictionary = new Dictionary<string, string>(StringComparer.Ordinal)
        {
            ["securityPolicy"] = policy,

            // 回环要和 --opcua 的既有用例共享证书目录：一台网关一份客户端证书，
            // 每个用例各放一份只会让 PKI 目录在临时目录里散成几摊。
            ["pkiDir"] = "client-pki",
        };

        if (labels is not null)
        {
            foreach (var (key, value) in labels) dictionary[key] = value;
        }

        return new Device
        {
            Id = "plc",
            Name = "回环 UA 服务端",
            ChannelId = "ua-server",
            Labels = dictionary,
        };
    }

    private static PointRef Point(string id, string nodeIdText, DataType type) => new(
        id,
        Address.Symbol(nodeIdText),
        type,
        ByteOrder.ABCD,
        type == DataType.Float64 ? 4 : 2);
}
