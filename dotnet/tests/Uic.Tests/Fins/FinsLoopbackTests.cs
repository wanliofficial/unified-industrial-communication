using Uic.Codec.Fins;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Fins;
using Uic.Sim.Fins;

namespace Uic.Tests;

/// <summary>
/// FINS 主站 ↔ 内置从站回环。
///
/// 走真套接字、真驱动（<c>FinsFactory → FinsDaq → DaqSession</c>），而不是假字节流：
/// 只有真回环才能同时钉住 FINS/TCP 的 16 字节外层长度、节点握手分配值、
/// UDP 的数据报边界，以及「谁来配对响应」这件事。
///
/// 响应配对是本协议最容易被忽略的正确性保证：UDP 上迟到的回包、TCP 上错误通知后的
/// 残留都长得像一条正常响应；只靠结束码判断会把别的请求的数据写进当前点位，
/// 点位质量仍然是 good。因此 SID 校验单独点名一条用例。
/// </summary>
internal static class FinsLoopbackTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("fins/factory_is_registered_in_host", FactoryIsRegisteredInHost));
        tests.Add(new TestCase("fins/driver_probe_reads_cio_zero", ProbeReadsCioZero));
        tests.Add(new TestCase("fins/driver_reads_words_over_udp", ReadsWordsOverUdp));
        tests.Add(new TestCase("fins/driver_reads_words_over_tcp", ReadsWordsOverTcp));
        tests.Add(new TestCase("fins/driver_reads_tcp_partial_frames", ReadsTcpPartialFrames));
        tests.Add(new TestCase("fins/driver_writes_word_and_bit", WritesWordAndBit));
        tests.Add(new TestCase("fins/driver_udp_timeout_is_scoped", UdpTimeoutIsScoped));
        tests.Add(new TestCase("fins/driver_reconnects_tcp_session", ReconnectsTcpSession));
        tests.Add(new TestCase("fins/driver_rejects_wrong_sid", RejectsWrongSid));
        tests.Add(new TestCase("fins/driver_maps_remote_end_codes", MapsRemoteEndCodes));
        tests.Add(new TestCase("fins/read_adjacent_words_in_one_request", ReadsAdjacentWordsInOneRequest));
        tests.Add(new TestCase("fins/read_does_not_merge_across_gap_or_area", DoesNotMergeAcrossGapOrArea));
        tests.Add(new TestCase("fins/read_splits_at_word_limit", SplitsAtWordLimit));
        tests.Add(new TestCase("fins/read_adjacent_bits_in_one_request", ReadsAdjacentBitsInOneRequest));
        tests.Add(new TestCase("fins/reads_numeric_array_with_value_codec", ReadsNumericArrayWithValueCodec));
    }

    private static (Channel Channel, Device Device) Setup(
        string transport, int port, int sourceNode, int targetNode) => (
        new Channel
        {
            Id = "fins-ch",
            Protocol = "fins",
            Transport = transport,
            Host = "127.0.0.1",
            Port = port,
            Timeout = TimeSpan.FromMilliseconds(700),
            ConnectTimeout = TimeSpan.FromSeconds(2),
            MaxConcurrency = 1,
        },
        new Device
        {
            Id = "fins-device",
            ChannelId = "fins-ch",
            Interval = TimeSpan.FromMilliseconds(200),
            Timeout = TimeSpan.FromMilliseconds(600),
            Labels = new Dictionary<string, string>(StringComparer.Ordinal)
            {
                ["sourceNode"] = sourceNode.ToString(),
                ["targetNode"] = targetNode.ToString(),
            },
            Points = new List<Point>(),
        });

    private static DaqSession Open(Channel channel, Device device)
        => new(new FinsFactory().Create(device, channel), channel.Protocol);

    private static PointRef Word(string id, string area, int offset) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset)), DataType.UInt16, DataFormat.ABCD, 1);

    private static PointRef Bit(string id, string area, int offset, int bit) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset, bit)), DataType.Bool, DataFormat.ABCD, 1);

    private static FinsAddress At(string area, int offset) =>
        FinsAddress.From(PointAddress.Register(area, offset));

    private static Task FactoryIsRegisteredInHost(TestContext t)
    {
        // 走真实 Program.CreateDaqs()：只在测试里 new FinsFactory，生产 registry 漏注册
        // 会让「测试全绿、启动后找不到协议」变成一条永远查不出的沟。
        var daqs = Uic.Host.Program.CreateDaqs();
        t.Ok(daqs.TryGet("fins", out var factory), "the host registers the fins protocol");
        t.Equal("fins", factory.Protocol, "factory protocol name");
        return Task.CompletedTask;
    }

    private static Task ProbeReadsCioZero(TestContext t) => RunAsync(async () =>
    {
        var model = new FinsSlaveModel();
        model.SeedWord(At("CIO", 0), 0x0102);
        await using var server = FinsSlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup("udp", server.Port, sourceNode: 2, targetNode: model.NodeAddress);
        await using var session = Open(channel, device);

        // 探活必须打通整条读路径（组帧 + 结束码 + 值解码），而不只是建个 UDP 套接字。
        await session.ProbeAsync(t.Ct);
        t.Equal(1, model.RequestCount, "the probe exchanged exactly one FINS request");
    });

    private static Task ReadsWordsOverUdp(TestContext t) => RunAsync(async () =>
    {
        var model = new FinsSlaveModel();
        model.SeedWord(At("DM", 100), 0x1234);
        await using var server = FinsSlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup("udp", server.Port, sourceNode: 2, targetNode: model.NodeAddress);
        await using var session = Open(channel, device);

        var samples = await session.ReadAsync(new[] { Word("dm100", "DM", 100) }, t.Ct);

        t.Equal(1, samples.Count, "one sample per point");
        t.Equal(QualityType.Normal, samples[0].Quality, $"FINS/UDP word read ({samples[0].Error})");
        t.Equal(4660d, samples[0].Value!.AsNumber(), "DM word value");
    });

    private static Task ReadsWordsOverTcp(TestContext t) => RunAsync(async () =>
    {
        var model = new FinsSlaveModel();
        model.SeedWord(At("DM", 100), 0x5678);
        await using var server = FinsSlaveServer.Start(port: 0, model: model);

        // TCP 的 sourceNode=0：驱动必须把握手分配到的 client node 用作 SA1，
        // 否则从站按 header 回包时会把 DA1 写成一个不存在的节点。
        var (channel, device) = Setup("tcp", server.Port, sourceNode: 0, targetNode: model.NodeAddress);
        await using var session = Open(channel, device);

        var samples = await session.ReadAsync(new[] { Word("dm100", "DM", 100) }, t.Ct);

        t.Equal(QualityType.Normal, samples[0].Quality, $"FINS/TCP word read ({samples[0].Error})");
        t.Equal(22136d, samples[0].Value!.AsNumber(), "DM word value");
        t.Equal(1, model.RequestCount, "the read used one FINS request after the handshake");
    });

    private static Task ReadsTcpPartialFrames(TestContext t) => RunAsync(async () =>
    {
        // 每次只写 3 字节：client 的 16 字节外层头与 payload 都必须跨多次读拼回。
        // 若把「一次 read 等于一帧」写进代码，这里会直接错位。
        var model = new FinsSlaveModel { TcpResponseChunkBytes = 3 };
        model.SeedWord(At("DM", 100), 0x9ABC);
        await using var server = FinsSlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup("tcp", server.Port, sourceNode: 0, targetNode: model.NodeAddress);
        await using var session = Open(channel, device);

        var samples = await session.ReadAsync(new[] { Word("dm100", "DM", 100) }, t.Ct);

        t.Equal(QualityType.Normal, samples[0].Quality, $"chunked TCP response ({samples[0].Error})");
        t.Equal(39612d, samples[0].Value!.AsNumber(), "DM word value behind 3-byte chunks");
    });

    private static Task WritesWordAndBit(TestContext t) => RunAsync(async () =>
    {
        var model = new FinsSlaveModel();
        model.SeedWord(At("CIO", 100), 0b0101);
        await using var server = FinsSlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup("udp", server.Port, sourceNode: 2, targetNode: model.NodeAddress);
        await using var session = Open(channel, device);

        var dm100 = Word("dm100", "DM", 100);
        var cio100Bit3 = Bit("cio100.3", "CIO", 100, 3);

        var writes = await session.WriteAsync(
            new[]
            {
                new WriteCommand(dm100, DataValue.Number(DataType.UInt16, 0xBEEF)),
                new WriteCommand(cio100Bit3, DataValue.Boolean(true)),
            },
            t.Ct);

        t.Equal(2, writes.Count, "one result per write");
        foreach (var w in writes) t.Ok(w.Ok, $"write {w.PointId}: {w.Error}");
        t.Equal((ushort)0xBEEF, model.WordAt(At("DM", 100)), "the DM word reached the slave");
        t.Ok(model.BitAt(FinsAddress.From(PointAddress.Register("CIO", 100, bit: 3))),
            "bit 3 is ON");
        t.Equal((ushort)0b1101, model.WordAt(At("CIO", 100)), "only bit 3 changed");

        var samples = await session.ReadAsync(new[] { dm100, cio100Bit3 }, t.Ct);
        t.Equal(QualityType.Normal, samples[0].Quality, "word write reads back");
        t.Equal(48879d, samples[0].Value!.AsNumber(), "0xBEEF read back");
        t.Equal(QualityType.Normal, samples[1].Quality, "bit write reads back");
        t.Ok(samples[1].Value!.AsBool(), "bit 3 reads back ON");
    });

    private static Task UdpTimeoutIsScoped(TestContext t) => RunAsync(async () =>
    {
        var model = new FinsSlaveModel { DropNextResponses = 1 };
        model.SeedWord(At("DM", 100), 0x1234);
        await using var server = FinsSlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup("udp", server.Port, sourceNode: 2, targetNode: model.NodeAddress);
        await using var session = Open(channel, device);

        var point = Word("dm100", "DM", 100);

        var dropped = await session.ReadAsync(new[] { point }, t.Ct);
        t.Equal(QualityType.Exception, dropped[0].Quality,
            "a dropped datagram turns into an exception quality, not a stale value");
        t.Ok(dropped[0].Value is null, "a failed read carries no value");

        // 超时只影响那一次请求：链路重开后下一次读必须正常。
        var recovered = await session.ReadAsync(new[] { point }, t.Ct);
        t.Equal(QualityType.Normal, recovered[0].Quality, $"the next read recovers ({recovered[0].Error})");
        t.Equal(4660d, recovered[0].Value!.AsNumber(), "DM word after recovery");
    });

    private static Task ReconnectsTcpSession(TestContext t) => RunAsync(async () =>
    {
        // 从站回完一帧就断开：对端关闭后第一次写通常仍成功（进了内核缓冲），
        // 真正失败在读。驱动必须在读到断开时重建链路并重做节点握手。
        var model = new FinsSlaveModel { CloseTcpAfterNextResponse = true };
        model.SeedWord(At("DM", 100), 0x1234);
        await using var server = FinsSlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup("tcp", server.Port, sourceNode: 0, targetNode: model.NodeAddress);
        await using var session = Open(channel, device);

        var point = Word("dm100", "DM", 100);

        var first = await session.ReadAsync(new[] { point }, t.Ct);
        t.Equal(QualityType.Normal, first[0].Quality, "the first read succeeds before the peer closes");

        var second = await session.ReadAsync(new[] { point }, t.Ct);
        t.Equal(QualityType.Normal, second[0].Quality,
            $"the read after a peer close re-handshakes and succeeds ({second[0].Error})");
        t.Equal(4660d, second[0].Value!.AsNumber(), "DM word after reconnect");
        t.Ok(model.RequestCount >= 2, $"the reconnected session served both frames ({model.RequestCount})");
        t.Equal(2, server.TcpHandshakeCount, "the reconnected session ran a fresh node handshake");
    });

    private static Task RejectsWrongSid(TestContext t) => RunAsync(async () =>
    {
        var model = new FinsSlaveModel { ReplySidOverride = 0xFE };
        model.SeedWord(At("DM", 100), 0x1234);
        await using var server = FinsSlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup("udp", server.Port, sourceNode: 2, targetNode: model.NodeAddress);
        await using var session = Open(channel, device);

        var samples = await session.ReadAsync(new[] { Word("dm100", "DM", 100) }, t.Ct);

        // 回包内容本身完全合法，只有 SID 不对：绝不能把它当成这个点的值。
        t.Equal(QualityType.Exception, samples[0].Quality, "a mismatched SID is a protocol exception");
        t.Ok(samples[0].Value is null, "the stray response never becomes a value");
        t.Contains(samples[0].Error ?? string.Empty, "SID", "the error names the SID check");
    });

    private static Task MapsRemoteEndCodes(TestContext t) => RunAsync(async () =>
    {
        var model = new FinsSlaveModel { ForcedEndCode = 0x1101 };
        await using var server = FinsSlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup("udp", server.Port, sourceNode: 2, targetNode: model.NodeAddress);
        await using var session = Open(channel, device);
        var point = Word("dm100", "DM", 100);

        var addressError = await session.ReadAsync(new[] { point }, t.Ct);
        t.Equal(QualityType.DataTypeError, addressError[0].Quality,
            "0x1101 (invalid area) is a point configuration problem");
        t.Contains(addressError[0].Error ?? string.Empty, "0x1101", "the raw end code is reported");

        model.ForcedEndCode = 0x2002;
        var protectedError = await session.ReadAsync(new[] { point }, t.Ct);
        t.Equal(QualityType.Exception, protectedError[0].Quality, "0x2002 (protected) is a device exception");
        t.Contains(protectedError[0].Error ?? string.Empty, "0x2002", "the raw end code is reported");

        model.ForcedEndCode = 0x0401;
        var undefined = await session.ReadAsync(new[] { point }, t.Ct);
        t.Equal(QualityType.Exception, undefined[0].Quality, "0x0401 (undefined command) is a protocol exception");
        t.Contains(undefined[0].Error ?? string.Empty, "0x0401", "the raw end code is reported");
    });

    private static Task ReadsAdjacentWordsInOneRequest(TestContext t) => RunAsync(async () =>
    {
        var model = new FinsSlaveModel();
        model.SeedWord(At("DM", 100), 0x1234);
        model.SeedWord(At("DM", 101), 0x5678);
        await using var server = FinsSlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup("udp", server.Port, sourceNode: 2, targetNode: model.NodeAddress);
        await using var session = Open(channel, device);

        var points = new[] { Word("a", "DM", 100), Word("b", "DM", 101) };
        var samples = await session.ReadAsync(points, t.Ct);
        var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

        t.Equal(2, samples.Count, "both points are returned");
        t.Equal(4660d, byId["a"].Value!.AsNumber(), "DM:100 value");
        t.Equal(22136d, byId["b"].Value!.AsNumber(), "DM:101 value");
        foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality");
        t.Equal(1, model.RequestCount, "adjacent words share one 0101 request");
    });

    private static Task DoesNotMergeAcrossGapOrArea(TestContext t) => RunAsync(async () =>
    {
        var model = new FinsSlaveModel();
        model.SeedWord(At("DM", 100), 0x1111);
        model.SeedWord(At("DM", 105), 0x2222);
        model.SeedWord(At("DM", 106), 0x3333);
        model.SeedWord(At("WR", 0), 0x4444);
        await using var server = FinsSlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup("udp", server.Port, sourceNode: 2, targetNode: model.NodeAddress);
        await using var session = Open(channel, device);

        // DM:100 与 DM:105 之间有 4 字空洞；WR 是另一个 area code。
        // 三组必须各发一帧：把空洞也读回来会把 DM:101..104 的值当成 DM:105 的点位
        // （质量仍然是 good），把跨区合成一帧会读错地址。
        // WR 选 0 而不是 100：排序只看起始地址，WR:100 会插在 DM:100 与 DM:105
        // 之间，换区的中断恰好替空洞「挡刀」，就测不出空洞合并了。
        var points = new[]
        {
            Word("a", "DM", 100),
            Word("b", "DM", 105),
            Word("c", "DM", 106),
            Word("d", "WR", 0),
        };
        var samples = await session.ReadAsync(points, t.Ct);
        var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

        t.Equal(4, samples.Count, "every point is returned");
        t.Equal(4369d, byId["a"].Value!.AsNumber(), "DM:100");
        t.Equal(8738d, byId["b"].Value!.AsNumber(), "DM:105");
        t.Equal(13107d, byId["c"].Value!.AsNumber(), "DM:106");
        t.Equal(17476d, byId["d"].Value!.AsNumber(), "WR:0");
        foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality");
        t.Equal(3, model.RequestCount, "a gap and an area change each start a new request");
    });

    private static Task SplitsAtWordLimit(TestContext t) => RunAsync(async () =>
    {
        const int count = FinsConstants.MaxReadWords + 1; // 500 words → 499 + 1
        var model = new FinsSlaveModel();
        for (var i = 0; i < count; i++) model.SeedWord(At("DM", i), (ushort)i);
        await using var server = FinsSlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup("udp", server.Port, sourceNode: 2, targetNode: model.NodeAddress);
        await using var session = Open(channel, device);

        var points = Enumerable.Range(0, count).Select(i => Word($"p{i}", "DM", i)).ToArray();
        var samples = await session.ReadAsync(points, t.Ct);

        t.Equal(count, samples.Count, "every point yields a sample");
        foreach (var s in samples)
            t.Equal(QualityType.Normal, s.Quality, $"{s.PointId}: quality ({s.Error})");
        t.Equal(count - 1d, samples[^1].Value!.AsNumber(), "the last point is DM:499");
        t.Equal(2, model.RequestCount, "500 adjacent words split at the 499-word limit");
    });

    private static Task ReadsAdjacentBitsInOneRequest(TestContext t) => RunAsync(async () =>
    {
        var model = new FinsSlaveModel();
        var bits = new[] { (100, 14, true), (100, 15, false), (101, 0, true), (101, 1, false) };
        foreach (var (word, bit, on) in bits)
            model.SeedBit(FinsAddress.From(PointAddress.Register("CIO", word, bit)), on);
        await using var server = FinsSlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup("udp", server.Port, sourceNode: 2, targetNode: model.NodeAddress);
        await using var session = Open(channel, device);

        // 四个绝对位地址首尾相接（含跨字），应合成一条 0101 位读。
        var points = new[]
        {
            Bit("b0", "CIO", 100, 14),
            Bit("b1", "CIO", 100, 15),
            Bit("b2", "CIO", 101, 0),
            Bit("b3", "CIO", 101, 1),
        };
        var samples = await session.ReadAsync(points, t.Ct);
        var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

        t.Equal(4, samples.Count, "every bit is returned");
        t.Ok(byId["b0"].Value!.AsBool(), "CIO:100.14");
        t.Ok(!byId["b1"].Value!.AsBool(), "CIO:100.15");
        t.Ok(byId["b2"].Value!.AsBool(), "CIO:101.0 crosses the word boundary in the same window");
        t.Ok(!byId["b3"].Value!.AsBool(), "CIO:101.1");
        t.Equal(1, model.RequestCount, "adjacent bits share one 0101 request");
    });

    private static Task ReadsNumericArrayWithValueCodec(TestContext t) => RunAsync(async () =>
    {
        // 一个 2 元素的 UInt32 数组占 4 个寄存器；后面紧跟 DM:204。
        // span 必须按 ValueCodec 的 word 宽度算（4），按「元素个数」算（2）会把
        // DM:202/203 当成下一个点的起点，窗口就会切错、值也会错位。
        var model = new FinsSlaveModel();
        model.SeedWord(At("DM", 200), 0x0000);
        model.SeedWord(At("DM", 201), 0x0001);
        model.SeedWord(At("DM", 202), 0x0000);
        model.SeedWord(At("DM", 203), 0x0002);
        model.SeedWord(At("DM", 204), 0x00FF);
        await using var server = FinsSlaveServer.Start(port: 0, model: model);

        var (channel, device) = Setup("udp", server.Port, sourceNode: 2, targetNode: model.NodeAddress);
        await using var session = Open(channel, device);

        var points = new[]
        {
            new PointRef("arr", "DM:200", DataType.UInt32, DataFormat.ABCD, 4, 2),
            Word("next", "DM", 204),
        };
        var samples = await session.ReadAsync(points, t.Ct);
        var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

        t.Equal(2, samples.Count, "array and scalar are both returned");
        foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality ({s.Error})");
        t.Equal(2, byId["arr"].Value!.Array!.Count, "the array has two elements");
        t.Equal(1d, byId["arr"].Value!.Array![0], "element 0");
        t.Equal(2d, byId["arr"].Value!.Array![1], "element 1");
        t.Equal(255d, byId["next"].Value!.AsNumber(), "the scalar right after the array");
        t.Equal(1, model.RequestCount, "an array window covers all of its registers (DM:200..DM:204)");
    });

    private static Task RunAsync(Func<Task> body) => body();
}
