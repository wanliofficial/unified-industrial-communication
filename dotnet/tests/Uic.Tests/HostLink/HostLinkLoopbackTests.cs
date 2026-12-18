using Uic.Codec.HostLink;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.HostLink;
using Uic.Sim.HostLink;

namespace Uic.Tests;

/// <summary>
/// Host Link 主站 ↔ 内置从站回环：走真套接字、真驱动（工厂 → <see cref="HostLinkDaq"/> → DaqSession）。
///
/// 只有真回环才能同时钉住「ASCII 外壳分帧」「FCS 覆盖范围」「FA 与 C-mode 两种负载
/// 映射到同一片内存」以及「位点只能走 FA」这几件事。假字节流会把 CR 分帧、超时与
/// 串行链路的重建都抹掉，测试再绿也证明不了现场能通。
/// </summary>
internal static class HostLinkLoopbackTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("hostlink/factory_is_registered_in_host", FactoryIsRegisteredInHost));
        tests.Add(new TestCase("hostlink/driver_probe_reads_cio_zero", ProbeReadsCioZero));
        tests.Add(new TestCase("hostlink/driver_fa_reads_and_writes_words", FaReadsAndWritesWords));
        tests.Add(new TestCase("hostlink/driver_fa_reads_and_writes_bits", FaReadsAndWritesBits));
        tests.Add(new TestCase("hostlink/driver_fa_merges_adjacent_words", FaMergesAdjacentWords));
        tests.Add(new TestCase("hostlink/driver_fa_does_not_merge_across_gap_or_area", FaDoesNotMergeAcrossGapOrArea));
        tests.Add(new TestCase("hostlink/driver_cmode_reads_and_writes", CModeReadsAndWrites));
        tests.Add(new TestCase("hostlink/driver_cmode_rejects_bit_points", CModeRejectsBitPoints));
    }

    private static (Channel Channel, Device Device) Setup(int port, string mode = "fins", byte unit = 0) => (
        new Channel
        {
            Id = "hl-ch",
            Protocol = HostLinkConstants.ProtocolName,
            Transport = "tcp",
            Host = "127.0.0.1",
            Port = port,
            Timeout = TimeSpan.FromMilliseconds(700),
            ConnectTimeout = TimeSpan.FromSeconds(2),
            MaxConcurrency = 1,
        },
        new Device
        {
            Id = "hl-device",
            ChannelId = "hl-ch",
            Interval = TimeSpan.FromMilliseconds(200),
            Timeout = TimeSpan.FromMilliseconds(600),
            Labels = new Dictionary<string, string>(StringComparer.Ordinal)
            {
                ["unit"] = unit.ToString(),
                ["mode"] = mode,
            },
            Points = new List<Point>(),
        });

    private static DaqSession Open(Channel channel, Device device)
        => new(new HostLinkFactory().Create(device, channel), channel.Protocol);

    private static PointRef Word(string id, string area, int offset) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset)), DataType.UInt16, DataFormat.ABCD, 1);

    private static PointRef Bit(string id, string area, int offset, int bit) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset, bit)), DataType.Bool, DataFormat.ABCD, 1);

    private static Task FactoryIsRegisteredInHost(TestContext t)
    {
        // 走真实 CreateDaqs()：只在测试里 new 工厂，生产 registry 漏注册，
        // 会变成「测试全绿、启动后找不到协议」。
        var daqs = Uic.Host.Program.CreateDaqs();
        t.Ok(daqs.TryGet(HostLinkConstants.ProtocolName, out var factory),
            "the host registers the omron-hostlink protocol");
        t.Equal(HostLinkConstants.ProtocolName, factory.Protocol, "factory protocol name");
        return Task.CompletedTask;
    }

    private static Task ProbeReadsCioZero(TestContext t) => RunAsync(async () =>
    {
        var model = new HostLinkSlaveModel { Unit = 0 };
        model.Seed("CIO", 0, 0x0102);
        await using var server = Start(model);

        var (channel, device) = Setup(server.Port);
        await using var session = Open(channel, device);

        await session.ProbeAsync(t.Ct);
        t.Equal(1, model.RequestCount, "the probe exchanged exactly one Host Link frame");
    });

    private static Task FaReadsAndWritesWords(TestContext t) => RunAsync(async () =>
    {
        var model = new HostLinkSlaveModel { Unit = 0 };
        model.Seed("DM", 100, 0x1234);
        await using var server = Start(model);

        var (channel, device) = Setup(server.Port);
        await using var session = Open(channel, device);

        var point = Word("dm100", "DM", 100);
        var samples = await session.ReadAsync(new[] { point }, t.Ct);
        t.Equal(1, samples.Count, "one sample");
        t.Equal(QualityType.Normal, samples[0].Quality, $"read quality ({samples[0].Error})");
        t.Equal(4660d, samples[0].Value!.AsNumber(), "DM:100 value");

        var written = await session.WriteAsync(
            new[] { new WriteCommand(point, DataValue.Number(DataType.UInt16, 0xABCD)) }, t.Ct);
        t.Ok(written[0].Ok, $"write accepted ({written[0].Error})");
        t.Equal((ushort)0xABCD, model.WordAt("DM", 100), "the slave stored the word");

        var again = await session.ReadAsync(new[] { point }, t.Ct);
        t.Equal(43981d, again[0].Value!.AsNumber(), "the write reads back");
    });

    private static Task FaReadsAndWritesBits(TestContext t) => RunAsync(async () =>
    {
        var model = new HostLinkSlaveModel { Unit = 0 };
        model.SeedBit("CIO", 10, 3, value: true);
        await using var server = Start(model);

        var (channel, device) = Setup(server.Port);
        await using var session = Open(channel, device);

        var point = Bit("cio10.3", "CIO", 10, 3);
        var read = await session.ReadAsync(new[] { point }, t.Ct);
        t.Equal(QualityType.Normal, read[0].Quality, $"bit read quality ({read[0].Error})");
        t.Ok(read[0].Value!.AsBool(), "bit 3 is ON");

        var written = await session.WriteAsync(
            new[] { new WriteCommand(point, DataValue.Boolean(false)) }, t.Ct);
        t.Ok(written[0].Ok, $"bit write accepted ({written[0].Error})");
        t.Ok(!model.BitAt("CIO", 10, 3), "bit 3 is now OFF on the slave");
    });

    private static Task FaMergesAdjacentWords(TestContext t) => RunAsync(async () =>
    {
        var model = new HostLinkSlaveModel { Unit = 0 };
        model.Seed("DM", 100, 0x1111);
        model.Seed("DM", 101, 0x2222);
        await using var server = Start(model);

        var (channel, device) = Setup(server.Port);
        await using var session = Open(channel, device);

        var points = new[] { Word("a", "DM", 100), Word("b", "DM", 101) };
        var samples = await session.ReadAsync(points, t.Ct);
        var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

        t.Equal(4369d, byId["a"].Value!.AsNumber(), "first word");
        t.Equal(8738d, byId["b"].Value!.AsNumber(), "second word");
        t.Equal(1, model.RequestCount, "adjacent words share one request");
    });

    private static Task FaDoesNotMergeAcrossGapOrArea(TestContext t) => RunAsync(async () =>
    {
        var model = new HostLinkSlaveModel { Unit = 0 };
        model.Seed("DM", 100, 0x1111);
        model.Seed("DM", 105, 0x2222);
        model.Seed("DM", 106, 0x3333);
        model.Seed("WR", 0, 0x4444);
        await using var server = Start(model);

        var (channel, device) = Setup(server.Port);
        await using var session = Open(channel, device);

        // DM:100 与 DM:105 之间有 4 字空洞；WR 是另一个区。三组必须各发一帧：
        // 把空洞也读回来会把 DM:101..104 的值当成 DM:105 的点位（质量仍是 good）；
        // 跨区合并则会把两个不同内存区当成同一片连续地址，读到的值整体错位。
        var points = new[]
        {
            Word("a", "DM", 100),
            Word("b", "DM", 105),
            Word("c", "DM", 106),
            Word("d", "WR", 0),
        };
        var samples = await session.ReadAsync(points, t.Ct);
        var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

        t.Equal(4369d, byId["a"].Value!.AsNumber(), "DM:100");
        t.Equal(8738d, byId["b"].Value!.AsNumber(), "DM:105");
        t.Equal(13107d, byId["c"].Value!.AsNumber(), "DM:106");
        t.Equal(17476d, byId["d"].Value!.AsNumber(), "WR:0");
        t.Equal(3, model.RequestCount, "a gap and an area change each start a new request");
    });

    private static Task CModeReadsAndWrites(TestContext t) => RunAsync(async () =>
    {
        var model = new HostLinkSlaveModel { Unit = 0 };
        model.Seed("CIO", 0, 0x0BAD);
        model.Seed("DM", 50, 0x1234);
        await using var server = Start(model);

        var (channel, device) = Setup(server.Port, mode: "cmode");
        await using var session = Open(channel, device);

        var point = Word("dm50", "DM", 50);
        var read = await session.ReadAsync(new[] { point }, t.Ct);
        t.Equal(QualityType.Normal, read[0].Quality, $"C-mode read quality ({read[0].Error})");
        t.Equal(4660d, read[0].Value!.AsNumber(), "C-mode RD reads DM:50");

        var written = await session.WriteAsync(
            new[] { new WriteCommand(point, DataValue.Number(DataType.UInt16, 0x5678)) }, t.Ct);
        t.Ok(written[0].Ok, $"C-mode write accepted ({written[0].Error})");
        t.Equal((ushort)0x5678, model.WordAt("DM", 50), "C-mode WD stored the word");
    });

    private static Task CModeRejectsBitPoints(TestContext t) => RunAsync(async () =>
    {
        var model = new HostLinkSlaveModel { Unit = 0 };
        await using var server = Start(model);

        var (channel, device) = Setup(server.Port, mode: "cmode");
        await using var session = Open(channel, device);

        // 先探活，确保会话已建立；随后位点必须在组帧前被拒绝，而不是退化成「读整字再取位」。
        await session.ProbeAsync(t.Ct);

        var bit = Bit("cio0.0", "CIO", 0, 0);
        var samples = await session.ReadAsync(new[] { bit }, t.Ct);
        t.Equal(QualityType.DataTypeError, samples[0].Quality,
            "a bit point in C-mode is an address error");
        t.Contains(samples[0].Error ?? string.Empty, "mode=fins",
            "the message points at the FA mode");

        // 同一条拒绝也要挡住「带 .bit 却声明成 uint16」的点：放开它会退化成整字读，
        // 把 CIO:0.0 的 16 位当成一个 uint16 上报——看着成功，语义却错了一个量级。
        var wordTypedBit = new PointRef(
            "cio0.1", AddressText.Format(PointAddress.Register("CIO", 0, 1)),
            DataType.UInt16, DataFormat.ABCD, 1);
        var second = await session.ReadAsync(new[] { wordTypedBit }, t.Ct);
        t.Equal(QualityType.DataTypeError, second[0].Quality,
            "a .bit address is rejected even when declared as uint16");
        t.Contains(second[0].Error ?? string.Empty, "mode=fins",
            "word-typed bit point also points at mode=fins");
    });

    private static HostLinkTcpSlaveServer Start(HostLinkSlaveModel model)
    {
        var server = new HostLinkTcpSlaveServer(
            System.Net.IPAddress.Loopback, port: 0, model);
        server.Start();
        return server;
    }

    private static Task RunAsync(Func<Task> body) => body();
}
