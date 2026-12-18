using System.Collections.Concurrent;
using System.Net;
using Uic.Codec.EipCip;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.EipCip;
using Uic.Sim.EipCip;
using SnetData = Snet.Model.data;
using SnetEnum = Snet.Model.@enum;

namespace Uic.Tests;

/// <summary>
/// 欧姆龙 CIP（NJ/NX）主站 ↔ 内置从站回环。
///
/// 走真 TCP 与真驱动（<c>OmronCipFactory → EipCipDaq → DaqSession</c>），复用
/// <c>ethernet-ip-cip</c> 的整套 CIP 栈。这里要钉住的不是「帧长对了」（黄金帧已覆盖），而是
/// 欧姆龙画像的**运行时行为**：GVL/POU 标签命中、位段读写、单标签字节上限（读拒/写分片）、
/// UDT 拒绝、Connected 传输，以及「omron 与 ethernet-ip-cip 不共用会话」这个单例键契约。
/// </summary>
internal static class OmronCipLoopbackTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("omron/probe_establishes_session", ProbeEstablishesSession));
        tests.Add(new TestCase("omron/read_gvl_and_pou_tags", ReadGvlAndPouTags));
        tests.Add(new TestCase("omron/read_array_and_bit", ReadArrayAndBit));
        tests.Add(new TestCase("omron/write_tag_round_trips", WriteTagRoundTrips));
        tests.Add(new TestCase("omron/write_bit_uses_masked_write", WriteBitUsesMaskedWrite));
        tests.Add(new TestCase("omron/read_over_limit_rejected", ReadOverLimitRejected));
        tests.Add(new TestCase("omron/write_over_limit_fragments", WriteOverLimitFragments));
        tests.Add(new TestCase("omron/udt_read_rejected", UdtReadRejected));
        tests.Add(new TestCase("omron/udt_write_rejected", UdtWriteRejected));
        tests.Add(new TestCase("omron/connected_transport_round_trips", ConnectedTransportRoundTrips));
        tests.Add(new TestCase("omron/sessions_are_not_shared_with_ethernet_ip_cip", SessionsAreNotShared));
    }

    // ── 配置与点位 ──────────────────────────────────────────────────────

    private static (Channel Channel, Device Device) Setup(
        int tcpPort, string id = "omron-1", int connectTimeoutMs = 2000,
        IReadOnlyDictionary<string, string>? extraLabels = null)
    {
        var labels = new Dictionary<string, string>(StringComparer.Ordinal);
        if (extraLabels is not null)
            foreach (var kv in extraLabels) labels[kv.Key] = kv.Value;

        return (
            new Channel
            {
                Id = "omron-ch",
                Protocol = OmronCipConstants.ProtocolName,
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
                ChannelId = "omron-ch",
                Interval = TimeSpan.FromMilliseconds(200),
                Timeout = TimeSpan.FromMilliseconds(600),
                Labels = labels,
                Points = new List<Point>(),
            });
    }

    private static DaqSession Open(Channel channel, Device device)
        => new(new OmronCipFactory().Create(device, channel), channel.Protocol);

    private static async Task<EipTcpSlaveServer> StartTcpAsync(EipSlaveModel model)
    {
        var server = new EipTcpSlaveServer(IPAddress.Loopback, 0, model);
        server.Start();
        await Task.Yield();
        return server;
    }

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

            await conn.ProbeAsync(t.Ct);

            t.Equal(1, model.RequestCount, "the probe read Identity through the whole CIP path");
            t.Equal(1, server.Registrations, "the probe registered exactly one session");
        });
    }

    private static Task ReadGvlAndPouTags(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("GVL.Velocity", DataType.Float, 12.5);
            model.Seed("Program.Main.Count", DataType.Int, 7);
            model.Seed("BareGlobal", DataType.Int, 99);
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);

            var velocity = Tag("v", "GVL.Velocity", DataType.Float);
            var count = Tag("c", "Program.Main.Count", DataType.Int32);
            var bare = Tag("b", "BareGlobal", DataType.Int32);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { velocity, count, bare }, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(QualityType.Normal, byId["v"].Quality, $"GVL tag ({byId["v"].Error})");
            t.Close(12.5, byId["v"].Value!.AsNumber(), 1e-6, "GVL.Velocity = 12.5 as a REAL");

            t.Equal(QualityType.Normal, byId["c"].Quality, $"POU tag ({byId["c"].Error})");
            t.Equal(7d, byId["c"].Value!.AsNumber(), "Program.Main.Count = 7");

            t.Equal(QualityType.Normal, byId["b"].Quality, $"bare global ({byId["b"].Error})");
            t.Equal(99d, byId["b"].Value!.AsNumber(), "a bare global variable resolves as one symbol segment");
        });
    }

    private static Task ReadArrayAndBit(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("GVL.Values", DataType.Int, 10, 11, 12);
            model.Seed("GVL.Word", DataType.Int, 0b1010); // bit1 与 bit3 置位
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);

            var values = Tag("values", "GVL.Values[3]", DataType.Int32, count: 3);
            var bit1 = Tag("bit1", "GVL.Word.1", DataType.Bool);
            var bit0 = Tag("bit0", "GVL.Word.0", DataType.Bool);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { values, bit1, bit0 }, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            var array = byId["values"].Value!;
            t.Equal(QualityType.Normal, byId["values"].Quality, $"array ({byId["values"].Error})");
            t.Equal(3, array.Array!.Count, "three elements");
            t.Equal(10d, array.Array![0], "element 0");
            t.Equal(12d, array.Array![2], "element 2");

            t.Equal(QualityType.Normal, byId["bit1"].Quality, $"bit1 ({byId["bit1"].Error})");
            t.Ok(byId["bit1"].Value!.Bool == true, "GVL.Word.1 is set");
            t.Equal(QualityType.Normal, byId["bit0"].Quality, $"bit0 ({byId["bit0"].Error})");
            t.Ok(byId["bit0"].Value!.Bool != true, "GVL.Word.0 is clear");
        });
    }

    private static Task WriteTagRoundTrips(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("GVL.Setpoint", DataType.Float, 0);
            model.Seed("Program.Main.Count", DataType.Int, 0);
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);
            var setpoint = Tag("sp", "GVL.Setpoint", DataType.Float);
            var count = Tag("c", "Program.Main.Count", DataType.Int32);

            await using var conn = Open(channel, device);
            var writes = await conn.WriteAsync(new[]
            {
                new WriteCommand(setpoint, DataValue.Number(DataType.Float, 12.5)),
                new WriteCommand(count, DataValue.Number(DataType.Int, 0x1234)),
            }, t.Ct);

            t.Ok(writes[0].Ok, $"REAL write accepted ({writes[0].Error})");
            t.Ok(writes[1].Ok, $"DINT write accepted ({writes[1].Error})");
            t.Close(12.5, model.ValueAt("GVL.Setpoint")!.AsNumber(), 1e-6, "the REAL write landed");
            t.Equal((double)0x1234, model.ValueAt("Program.Main.Count")!.AsNumber(), "the DINT write landed");

            var samples = await conn.ReadAsync(new[] { setpoint, count }, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            t.Close(12.5, byId["sp"].Value!.AsNumber(), 1e-6, "REAL reads back");
            t.Equal((double)0x1234, byId["c"].Value!.AsNumber(), "DINT reads back");
        });
    }

    private static Task WriteBitUsesMaskedWrite(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("GVL.Word", DataType.Int, 0b1010);
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);
            var bit0 = Tag("bit0", "GVL.Word.0", DataType.Bool);

            await using var conn = Open(channel, device);
            var writes = await conn.WriteAsync(
                new[] { new WriteCommand(bit0, DataValue.Boolean(true)) }, t.Ct);
            t.Ok(writes[0].Ok, $"bit write accepted ({writes[0].Error})");

            // 整字覆盖成 1 会清掉 bit1/bit3；0x4E 读-改-写只置 bit0。
            t.Equal(11d, model.ValueAt("GVL.Word")!.AsNumber(),
                "masked write sets bit0 while preserving bits 1 and 3");

            var samples = await conn.ReadAsync(new[] { bit0 }, t.Ct);
            t.Equal(QualityType.Normal, samples[0].Quality, $"bit read back ({samples[0].Error})");
            t.Ok(samples[0].Value!.Bool == true, "the bit reads back as true");
        });
    }

    private static Task ReadOverLimitRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 300 个 DINT = 1200B，超出欧姆龙单标签读上限 1000B。从站在此之前不应收到读帧。
            var model = new EipSlaveModel();
            model.Seed("GVL.Big", DataType.Int, Enumerable.Range(0, 300).Select(i => (double)i).ToArray());
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);
            var point = Tag("big", "GVL.Big[300]", DataType.Int32, count: 300);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(1, samples.Count, "the oversized point still yields a sample");
            t.Equal(QualityType.DataTypeError, samples[0].Quality,
                "an oversized read is a configuration error, not a link failure");
            t.Ok(samples[0].Value is null, "the bad sample carries no value");
            t.Contains(samples[0].Error ?? string.Empty, "read limit", "the error names the read limit");
            t.Equal(0, model.RequestCount, "an oversized read never reaches the CIP layer");
        });
    }

    private static Task WriteOverLimitFragments(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 400 个 DINT = 1600B，超出欧姆龙单标签写上限 1444B。
            // largePacket 让协商包放大到 4000B，从而真正由「写上限」而非「包预算」触发分片：
            // 每片 1444B/4 = 361 个元素，切成 361 + 39。
            const int count = 400;
            var seed = Enumerable.Range(0, count).Select(i => (double)i).ToArray();
            var model = new EipSlaveModel();
            model.Seed("GVL.Big", DataType.Int, seed);
            await using var server = await StartTcpAsync(model);

            var labels = new Dictionary<string, string>(StringComparer.Ordinal) { ["largePacket"] = "true" };
            var (channel, device) = Setup(server.Port, extraLabels: labels);
            var point = Tag("big", "GVL.Big[400]", DataType.Int32, count: count);

            await using var conn = Open(channel, device);
            var values = Enumerable.Range(0, count).Select(i => 1000d + i).ToArray();
            var writes = await conn.WriteAsync(
                new[] { new WriteCommand(point, DataValue.Numbers(DataType.Int, values)) }, t.Ct);

            t.Ok(writes[0].Ok, $"fragmented write accepted ({writes[0].Error})");

            // 400 个 DINT = 1600B > 1444B，必须切成两片（361 + 39）经 0x53 发出。
            // 若退回「一条 1600B 的 WriteTag」，这里会只有 1 条 CIP 请求（从站不校验字节上限，
            // 只看值落没落地分辨不出来）。
            t.Equal(2, model.RequestCount, "the oversized write split into two fragmented requests");

            var landed = model.ValueAt("GVL.Big")!;
            t.Equal((double)count, (double)landed.Array!.Count, "all 400 elements survived fragmentation");
            t.Equal(1000d, landed.Array![0], "the first element landed");
            t.Equal(1360d, landed.Array![360], "the element at the 361-element fragment boundary landed");
            t.Equal(1399d, landed.Array![399], "the last element landed");
        });
    }

    private static Task UdtReadRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            var members = new[]
            {
                new EipStructMemberDef("Count", DataType.Int, 0),
                new EipStructMemberDef("Speed", DataType.Float, 4),
            };
            model.SeedStruct("GVL.MotorUdt", 0x2A10, members, 8);
            model.SeedTemplate(0x2A10, members, 8);
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);
            var point = Tag("udt", "GVL.MotorUdt", DataType.None);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(QualityType.DataTypeError, samples[0].Quality,
                "an Omron UDT read is refused, not silently decoded");
            t.Ok(samples[0].Value is null, "the refused sample carries no value");
            t.Contains(samples[0].Error ?? string.Empty, "Omron UDT",
                "the error names the Omron UDT limitation");
        });
    }

    private static Task UdtWriteRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            var members = new[]
            {
                new EipStructMemberDef("Count", DataType.Int, 0),
                new EipStructMemberDef("Speed", DataType.Float, 4),
            };
            model.SeedStruct("GVL.MotorUdt", 0x2A10, members, 8);
            model.SeedTemplate(0x2A10, members, 8);
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);
            var point = Tag("udt", "GVL.MotorUdt", DataType.None);
            var daq = (EipCipDaq)new OmronCipFactory().Create(device, channel);

            try
            {
                var value = ValueStruct.Create(new[]
                {
                    new KeyValuePair<string, DataValue>("Count", DataValue.Number(DataType.Int, 7)),
                    new KeyValuePair<string, DataValue>("Speed", DataValue.Number(DataType.Float, 1.5)),
                });
                var payload = new ConcurrentDictionary<string, (object value, SnetEnum.EncodingType? encodingType)>(StringComparer.Ordinal)
                {
                    ["udt"] = (new PointWrite(point, value), null),
                };

                var write = await daq.WriteAsync(payload, t.Ct);
                t.Ok(write.Status, "the write envelope still reports per-point results");

                var byName = ByName(write);
                t.Ok(byName["udt"].Quality != SnetEnum.QualityType.Normal, "the UDT write is refused per point");
                t.Contains(byName["udt"].Message ?? string.Empty, "Omron UDT",
                    "the error names the Omron UDT limitation");
            }
            finally
            {
                await daq.DisposeAsync();
            }
        });
    }

    private static Task ConnectedTransportRoundTrips(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("GVL.Velocity", DataType.Int, 42);
            await using var server = await StartTcpAsync(model);

            var labels = new Dictionary<string, string>(StringComparer.Ordinal) { ["transport"] = "connected" };
            var (channel, device) = Setup(server.Port, extraLabels: labels);
            var point = Tag("v", "GVL.Velocity", DataType.Int32);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(QualityType.Normal, samples[0].Quality, $"connected read ({samples[0].Error})");
            t.Equal(42d, samples[0].Value!.AsNumber(), "the value survives SendUnitData framing");
            t.Ok(server.Connection.ConnectionId != 0, "ForwardOpen negotiated a connection id");
            t.Equal((ushort)1, server.LastUnitDataSequence, "the first unit-data frame carries the negotiated start sequence");
            t.Equal(1, server.Registrations, "connected transport still registers exactly one session");
        });
    }

    private static Task SessionsAreNotShared(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new EipSlaveModel();
            model.Seed("GVL.Velocity", DataType.Int, 5);
            await using var server = await StartTcpAsync(model);

            var (channel, device) = Setup(server.Port);

            // 同样的「设备 + 通道」，一个走 omron 工厂、一个走 ethernet-ip-cip 工厂：
            // 单例键里的 ProtocolName 不同，必须各持一个实例，绝不共用会话（两套设备画像不同）。
            var omron = new OmronCipFactory().Create(device, channel);
            var eip = new EipCipFactory().Create(device, channel);
            // 同一份 omron 配置值：必须复用，否则每轮采集都重连一次。
            var omronAgain = new OmronCipFactory().Create(device, channel);

            try
            {
                t.Ok(!ReferenceEquals(omron, eip),
                    "omron-cip and ethernet-ip-cip never share an IDaq instance");
                t.Ok(ReferenceEquals(omron, omronAgain),
                    "the same omron config reuses its IDaq instance");
            }
            finally
            {
                await ((IAsyncDisposable)omron).DisposeAsync();
                await ((IAsyncDisposable)eip).DisposeAsync();
            }
        });
    }

    private static Dictionary<string, SnetData.AddressValue> ByName(SnetData.OperateResult result)
    {
        var map = new Dictionary<string, SnetData.AddressValue>(StringComparer.Ordinal);
        if (result.ResultData is IDictionary<string, SnetData.AddressValue> d)
            foreach (var kv in d) map[kv.Key] = kv.Value;
        return map;
    }
}
