using System.Net;
using System.Net.Sockets;
using Uic.Codec.EipCip;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.EipCip;
using Uic.Sim.EipCip;

namespace Uic.Tests;

/// <summary>
/// EtherNet/IP CIP 主站 ↔ 内置从站回环。
///
/// 走真 TCP/UDP 与真驱动（<c>EipCipFactory → EipCipDaq → DaqSession</c>），而不是假的字节流：
/// 这样 RegisterSession 的句柄生命周期、SendRRData 封装、CIP 路径与类型码、逐点失败粒度、
/// 断线重连都走生产路径。CIP 最典型的坏法不是编解码错，而是「类型码对上了却按别的类型硬解」
/// 「对象属性与标签共用一条读路径」这类语义问题，只有真回环钉得住。
/// </summary>
internal static class EipCipLoopbackTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("eip/probe_establishes_full_session", ProbeEstablishesSession));
        tests.Add(new TestCase("eip/read_scalar_tag", ReadScalarTag));
        tests.Add(new TestCase("eip/read_real_tag", ReadRealTag));
        tests.Add(new TestCase("eip/read_array_tag", ReadArrayTag));
        tests.Add(new TestCase("eip/read_object_identity", ReadObjectIdentity));
        tests.Add(new TestCase("eip/object_attribute_width_must_match", ObjectAttributeWidthMustMatch));
        tests.Add(new TestCase("eip/read_mixed_dialects", ReadMixedDialects));
        tests.Add(new TestCase("eip/write_then_read_back", WriteThenReadBack));
        tests.Add(new TestCase("eip/write_bit_tag", WriteBitTag));
        tests.Add(new TestCase("eip/unknown_tag_is_address_error", UnknownTagIsAddressError));
        tests.Add(new TestCase("eip/bad_targets_never_reach_the_wire", BadTargetsNeverReachTheWire));
        tests.Add(new TestCase("eip/ucmm_read_path", UcmmReadPath));
        tests.Add(new TestCase("eip/silent_slave_times_out", SilentSlaveTimesOut));
        tests.Add(new TestCase("eip/reconnect_after_peer_closes", ReconnectAfterPeerCloses));
        tests.Add(new TestCase("eip/devices_do_not_share_a_session", DevicesDoNotShareASession));
    }

    // ── 配置与点位 ──────────────────────────────────────────────────────

    private static (Channel Channel, Device Device) Setup(
        int tcpPort, string id = "plc-1", string dialect = "symbolic",
        int udpPort = 0, int connectTimeoutMs = 2000)
    {
        var labels = new Dictionary<string, string>(StringComparer.Ordinal) { ["dialect"] = dialect };
        if (udpPort > 0) labels["udpPort"] = udpPort.ToString();

        return (
            new Channel
            {
                Id = "eip-ch",
                Protocol = "ethernet-ip-cip",
                Transport = "tcp",
                Host = "127.0.0.1",
                Port = tcpPort,
                Timeout = TimeSpan.FromMilliseconds(900),
                ConnectTimeout = TimeSpan.FromMilliseconds(connectTimeoutMs),
                MaxConcurrency = 1,
            },
            new Device
            {
                Id = id,
                ChannelId = "eip-ch",
                Interval = TimeSpan.FromMilliseconds(200),
                Timeout = TimeSpan.FromMilliseconds(600),
                Labels = labels,
                Points = new List<Point>(),
            });
    }

    private static DaqSession Open(Channel channel, Device device)
        => new(new EipCipFactory().Create(device, channel), channel.Protocol);

    private static async Task<EipTcpSlaveServer> StartTcpAsync(EipSlaveModel model)
    {
        var server = new EipTcpSlaveServer(IPAddress.Loopback, 0, model);
        server.Start();
        await Task.Yield();
        return server;
    }

    /// <summary>标签点：<paramref name="count"/> 是数组元素数（0 表示标量）。</summary>
    private static PointRef Tag(string id, string address, DataType type, int count = 0)
        => new(id, address, type, DataFormat.ABCD, 1, count);

    private static Task RunAsync(Func<Task> body) => body();

    // ── 用例 ────────────────────────────────────────────────────────────

    private static Task ProbeEstablishesSession(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);
            await using var conn = Open(channel, device);

            // 探活必须打通整条读路径（RegisterSession + SendRRData + CIP 路由 + Identity 拆解），
            // 而不只是建个 TCP。
            await conn.ProbeAsync(t.Ct);

            t.Equal(1, model.RequestCount, "the probe read Identity through the whole CIP path");
            t.Equal(1, server.Registrations, "the probe registered exactly one session");
        });
    }

    private static Task ReadScalarTag(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("Motor1.Run", DataType.Int, 1);
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);

            // 故意声明 Int32 而不是 Int：两者是同一个 CIP 类型（DINT）的别名，
            // 驱动按类型码比对才不会把这类合法点位判成类型不符。
            var point = Tag("run", "Motor1.Run", DataType.Int32);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(1, samples.Count, "one sample");
            t.Equal(QualityType.Normal, samples[0].Quality, $"quality ({samples[0].Error})");
            t.Equal(1d, samples[0].Value!.AsNumber(), "Motor1.Run = 1");
            t.Equal(1, model.RequestCount, "one ReadTag frame");
        });
    }

    private static Task ReadRealTag(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("Speed", DataType.Float, 55.5);
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);
            var point = Tag("speed", "Speed", DataType.Float);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(QualityType.Normal, samples[0].Quality, $"quality ({samples[0].Error})");
            t.Close(55.5, samples[0].Value!.AsNumber(), 1e-6, "Speed = 55.5 as a REAL, not a DINT reinterpretation");
        });
    }

    private static Task ReadArrayTag(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("Values", DataType.Int, 10, 11, 12);
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);

            // 地址里的 [3] 与点位的 count=3 是同一个意思（从元素 0 起 3 个）。
            var point = Tag("values", "Values[3]", DataType.Int32, count: 3);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            var value = samples[0].Value!;
            t.Equal(QualityType.Normal, samples[0].Quality, $"quality ({samples[0].Error})");
            t.Ok(value.Array is not null, "the value is an array");
            t.Equal(3, value.Array!.Count, "three elements");
            t.Equal(10d, value.Array![0], "element 0");
            t.Equal(11d, value.Array![1], "element 1");
            t.Equal(12d, value.Array![2], "element 2");
        });
    }

    private static Task ReadObjectIdentity(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);

            // Identity 实例属性：3 = product code（UINT）、5 = status（WORD）。
            // 对象属性读走 GetAttributesSingle，回包不带类型码，类型由点位声明决定。
            var productCode = Tag("code", "object:1:1:3", DataType.UInt16);
            var status = Tag("status", "object:1:1:5", DataType.UInt16);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { productCode, status }, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(QualityType.Normal, byId["code"].Quality, $"product code ({byId["code"].Error})");
            t.Equal((double)EipSlaveModel.ProductCode, byId["code"].Value!.AsNumber(), "product code from Identity");

            t.Equal(QualityType.Normal, byId["status"].Quality, $"status ({byId["status"].Error})");
            t.Equal((double)EipSlaveModel.IdentityStatus, byId["status"].Value!.AsNumber(), "status from Identity");

            t.Equal(2, model.RequestCount, "each attribute is its own GetAttributesSingle frame");
        });
    }

    private static Task ObjectAttributeWidthMustMatch(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);

            // 属性回包不带类型码，宽度是唯一的交叉校验：serial_number 是 UDINT（4 字节），
            // 点表写 UInt16 必须当场判错，而不是截前 2 字节拼出一个「看起来正常」的序号。
            var serial = Tag("serial", "object:1:1:6", DataType.UInt16);
            // 反过来读 product_name（32 字节定长字符串域）同样要被宽度挡住。
            var name = Tag("name", "object:1:1:7", DataType.UInt16);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { serial, name }, t.Ct);

            foreach (var sample in samples)
            {
                t.Equal(QualityType.Exception, sample.Quality,
                    $"{sample.PointId}: a width mismatch is a protocol error, not a silently truncated value");
                t.Ok(sample.Value is null, $"{sample.PointId} carries no value");
                t.Contains(sample.Error ?? string.Empty, "expected", "the error names the expected byte count");
            }
        });
    }

    private static Task ReadMixedDialects(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("Motor1.Run", DataType.Int, 1);
            model.Seed("N7:0", DataType.Int, 7);
            await using var server = await StartTcpAsync(model);

            // dialect=auto：符号标签没有冒号、文件地址有冒号，靠形态各自选方言。
            var (channel, device) = Setup(server.Port, dialect: "auto");
            var symbolic = Tag("run", "Motor1.Run", DataType.Int32);
            var file = Tag("n7", "N7:0", DataType.Int32);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { symbolic, file }, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(QualityType.Normal, byId["run"].Quality, $"symbolic tag ({byId["run"].Error})");
            t.Equal(1d, byId["run"].Value!.AsNumber(), "Motor1.Run = 1");
            t.Equal(QualityType.Normal, byId["n7"].Quality, $"file address ({byId["n7"].Error})");
            t.Equal(7d, byId["n7"].Value!.AsNumber(), "N7:0 = 7");

            // 不同标签不能合成一帧（CIP 的 ReadTag 一次只认一条路径）。
            t.Equal(2, model.RequestCount, "two tags take two frames");
        });
    }

    private static Task WriteThenReadBack(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("Setpoint", DataType.Float, 0);
            model.Seed("Count", DataType.Int, 0);
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);
            var setpoint = Tag("setpoint", "Setpoint", DataType.Float);
            var count = Tag("count", "Count", DataType.Int32);

            await using var conn = Open(channel, device);
            var writes = await conn.WriteAsync(new[]
            {
                new WriteCommand(setpoint, DataValue.Number(DataType.Float, 12.5)),
                new WriteCommand(count, DataValue.Number(DataType.Int, 0x1234)),
            }, t.Ct);

            t.Equal(2, writes.Count, "one result per write");
            t.Ok(writes[0].Ok, $"REAL write accepted ({writes[0].Error})");
            t.Ok(writes[1].Ok, $"DINT write accepted ({writes[1].Error})");
            t.Close(12.5, model.ValueAt("Setpoint")!.AsNumber(), 1e-6, "the REAL write landed little-endian");
            t.Equal((double)0x1234, model.ValueAt("Count")!.AsNumber(), "the DINT write landed");

            var samples = await conn.ReadAsync(new[] { setpoint, count }, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            t.Close(12.5, byId["setpoint"].Value!.AsNumber(), 1e-6, "REAL read back");
            t.Equal((double)0x1234, byId["count"].Value!.AsNumber(), "DINT read back");
        });
    }

    private static Task WriteBitTag(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.SeedBool("Motor1.Flag", false);
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);
            var flag = Tag("flag", "Motor1.Flag", DataType.Bool);

            await using var conn = Open(channel, device);
            var writes = await conn.WriteAsync(
                new[] { new WriteCommand(flag, DataValue.Boolean(true)) }, t.Ct);

            t.Ok(writes[0].Ok, $"BOOL write accepted ({writes[0].Error})");
            t.Equal(true, model.ValueAt("Motor1.Flag")!.Bool, "the slave holds CIP BOOL 1 (one byte, not a register)");

            var samples = await conn.ReadAsync(new[] { flag }, t.Ct);
            t.Equal(QualityType.Normal, samples[0].Quality, $"quality ({samples[0].Error})");
            t.Equal(true, samples[0].Value!.Bool, "the BOOL reads back");
        });
    }

    private static Task UnknownTagIsAddressError(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);
            var point = Tag("missing", "Missing.Tag", DataType.Int32);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(1, samples.Count, "the failing point still yields a sample");
            t.Equal(QualityType.DataTypeError, samples[0].Quality,
                "CIP 0x05 (path destination unknown) is a configuration problem, not a link failure");
            t.Ok(samples[0].Value is null, "a bad sample carries no value");
            t.Contains(samples[0].Error ?? string.Empty, "0x05", "the raw CIP status is preserved");
        });
    }

    private static Task BadTargetsNeverReachTheWire(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);

            var noAttribute = Tag("obj", "object:1:1", DataType.UInt16);
            // 地址说 3 个元素、点位说 2 个：自相矛盾，必须拒绝而不是读一个谁也不想要的长度。
            var mismatched = Tag("arr", "Values[3]", DataType.Int32, count: 2);
            // DateTime 没有 CIP 基础类型码（不是「发帧后回 0x09」，而是组帧前就拒绝）。
            var unmappable = Tag("dt", "SomeTime", DataType.DateTime);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { noAttribute, mismatched, unmappable }, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            foreach (var id in new[] { "obj", "arr", "dt" })
            {
                t.Equal(QualityType.DataTypeError, byId[id].Quality, $"{id} is a configuration error");
                t.Ok(byId[id].Value is null, $"{id} carries no value");
            }

            t.Contains(byId["obj"].Error ?? string.Empty, "attribute", "the object error asks for an attribute");
            t.Contains(byId["arr"].Error ?? string.Empty, "count", "the array error points at the point count");

            // 三个都是配置错：除建会话的 RegisterSession 外，不应有任何 CIP 读帧。
            t.Equal(0, model.RequestCount, "a configuration error never reaches the CIP layer");
        });
    }

    private static Task UcmmReadPath(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("Speed", DataType.Int, 7);

            await using var tcp = await StartTcpAsync(model);
            await using var udp = new EipUdpSlaveServer(IPAddress.Loopback, 0, model);
            udp.Start();
            await Task.Yield();

            // UCMM 的目标端口来自设备标签 udpPort（缺省 2222），这里指向随机端口的从站。
            var (channel, device) = Setup(tcp.Port, udpPort: udp.Port);

            var daq = (EipCipDaq)new EipCipFactory().Create(device, channel);
            try
            {
                // 不建会话、不发 24B 头，直接发裸 CIP —— 「无会话也能读一点」这条路径。
                var target = Target("Speed");
                var reply = await daq.SendUcmmAsync(CipMessage.BuildReadTag(target, 1), t.Ct);

                t.Ok(reply.IsOk, $"the UCMM read is a success (status 0x{reply.Status:X2})");
                var (typeCode, valueBytes) = CipMessage.SplitReadData(reply.Data);
                t.Equal(CipTypes.DInt, typeCode, "the UCMM reply carries the DINT type code");
                t.Equal("07000000", Convert.ToHexString(valueBytes.Span), "7 is echoed little-endian");

                t.Equal(0, tcp.Registrations, "the UCMM path never opened a TCP session");
            }
            finally
            {
                await daq.DisposeAsync();
            }
        });
    }

    private static Task SilentSlaveTimesOut(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 只 accept 不回应：模拟「端口开着但 PLC 不理你」这种最常见也最误导人的故障。
            var listener = new TcpListener(IPAddress.Loopback, 0);
            listener.Start();

            using var cts = CancellationTokenSource.CreateLinkedTokenSource(t.Ct);
            var accept = Task.Run(async () =>
            {
                try
                {
                    using var client = await listener.AcceptTcpClientAsync(cts.Token);
                    await Task.Delay(Timeout.Infinite, cts.Token);
                }
                catch
                {
                    // 测试结束时会打断。
                }
            });

            try
            {
                var (channel, device) = Setup(((IPEndPoint)listener.LocalEndpoint).Port, connectTimeoutMs: 700);
                var point = Tag("p", "Speed", DataType.Int32);

                await using var conn = Open(channel, device);
                var clock = System.Diagnostics.Stopwatch.StartNew();
                var samples = await conn.ReadAsync(new[] { point }, t.Ct);
                clock.Stop();

                t.Equal(1, samples.Count, "one sample");
                t.Equal(QualityType.Exception, samples[0].Quality, "a silent PLC yields no value");
                t.Ok(clock.Elapsed < TimeSpan.FromSeconds(6),
                    $"the read returned in {clock.ElapsedMilliseconds}ms instead of hanging");
            }
            finally
            {
                await cts.CancelAsync();
                listener.Stop();
                try { await accept; } catch { /* 同上 */ }
            }
        });
    }

    private static Task ReconnectAfterPeerCloses(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("Speed", DataType.Int, 42);

            var first = await StartTcpAsync(model);
            var port = first.Port;

            var (channel, device) = Setup(port);
            var point = Tag("p", "Speed", DataType.Int32);

            await using var conn = Open(channel, device);
            var before = await conn.ReadAsync(new[] { point }, t.Ct);
            t.Equal(42d, before[0].Value!.AsNumber(), "the first session reads 42");
            t.Equal(1, first.Registrations, "one session so far");

            // 从站整个消失：会话失效后下一次读必须自己重建（重新 RegisterSession）。
            await first.DisposeAsync();

            var second = new EipTcpSlaveServer(IPAddress.Loopback, port, model);
            second.Start();
            await using (second)
            {
                var clock = System.Diagnostics.Stopwatch.StartNew();
                IReadOnlyList<RawSample> after = Array.Empty<RawSample>();

                // 端口刚放出来时可能被占用一小会儿，重试几次属于正常现象。
                for (var attempt = 0; attempt < 20; attempt++)
                {
                    after = await conn.ReadAsync(new[] { point }, t.Ct);
                    if (after[0].Quality == QualityType.Normal) break;
                    await Task.Delay(50, t.Ct);
                }

                clock.Stop();

                t.Equal(QualityType.Normal, after[0].Quality,
                    $"the driver rebuilt the session ({clock.ElapsedMilliseconds}ms, last error: {after[0].Error})");
                t.Equal(42d, after[0].Value!.AsNumber(), "same value over the new session");
                t.Ok(second.Registrations >= 1, "the reconnected driver registered a new session");
            }
        });
    }

    private static Task DevicesDoNotShareASession(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("Speed", DataType.Int, 5);
            await using var server = await StartTcpAsync(model);

            var channel = Setup(server.Port).Channel;
            var deviceA = Setup(server.Port, id: "plc-a").Device;
            var deviceB = Setup(server.Port, id: "plc-b").Device;
            var deviceA2 = Setup(server.Port, id: "plc-a").Device;

            var daqA = new EipCipFactory().Create(deviceA, channel);
            var daqB = new EipCipFactory().Create(deviceB, channel);
            var daqA2 = new EipCipFactory().Create(deviceA2, channel);

            try
            {
                // 两台设备同地址不同 DeviceId：必须各持一条会话，否则「每设备串行采集」
                // 被破坏成抢同一条连接、互相踩会话句柄。
                t.Ok(!ReferenceEquals(daqA, daqB), "distinct devices never share an IDaq instance");
                // 同一份配置值：必须复用，否则每轮采集都重连一次。
                t.Ok(ReferenceEquals(daqA, daqA2), "the same device config reuses its IDaq instance");

                var point = Tag("p", "Speed", DataType.Int32);
                await using (var connA = new DaqSession(daqA, channel.Protocol))
                {
                    var samples = await connA.ReadAsync(new[] { point }, t.Ct);
                    t.Equal(QualityType.Normal, samples[0].Quality, "device A reads over its own session");
                }
                await using (var connB = new DaqSession(daqB, channel.Protocol))
                {
                    var samples = await connB.ReadAsync(new[] { point }, t.Ct);
                    t.Equal(QualityType.Normal, samples[0].Quality, "device B reads over its own session");
                }

                t.Equal(2, server.Registrations, "each device registered its own session");
            }
            finally
            {
                await daqB.DisposeAsync();
                await daqA2.DisposeAsync();
            }
        });
    }

    private static EipTarget Target(string address)
    {
        if (!EipAddress.TryParse(null, address, out var target, out var error))
            throw new InvalidOperationException(error);
        return target;
    }
}