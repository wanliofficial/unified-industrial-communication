using System.Net;
using Uic.Codec.Mitsubishi;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Mitsubishi;
using Uic.Sim.Mitsubishi;

namespace Uic.Tests;

/// <summary>
/// 三菱 iQ-R 4E 主站 ↔ 内置 4E 从站回环。
///
/// 走真 TCP、真驱动（<c>MitsubishiFactory → MitsubishiDaq → DaqSession</c>）与真 4E 从站。
/// 只测编解码证明不了这条链路：4E 最容易坏的是「收帧长度字段的偏移」——请求在偏移 11、
/// 响应也在偏移 11，但请求从监视定时器算起、响应从端码算起。那是驱动与从站两边的
/// **字节流契约**，读多一个字节，下一帧就整体错位，只有真回环能钉住。
///
/// 同时也验证「帧代际进单例键」：4E 与 3E 的编码都是二进制、软元件表同源，
/// 只按「表 + 编码」分池会让两条通道共用一条会话（4E 请求被发给 3E 端口）。
/// </summary>
internal static class Mc4eLoopbackTests
{
    private const string Protocol = "mitsubishi-mc-4e";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("4e/probe_establishes_full_session", ProbeEstablishesSession));
        tests.Add(new TestCase("4e/read_word_registers", ReadWordRegisters));
        tests.Add(new TestCase("4e/read_bit_devices", ReadBitDevices));
        tests.Add(new TestCase("4e/read_word_bit", ReadWordBit));
        tests.Add(new TestCase("4e/write_word_then_read_back", WriteWordThenReadBack));
        tests.Add(new TestCase("4e/write_bit_toggles_only_that_bit", WriteBitTogglesOnlyThatBit));
        tests.Add(new TestCase("4e/window_splits_at_960", WindowSplitsAt960));
        tests.Add(new TestCase("4e/over_limit_point_names_960", OverLimitPointNames960));
        tests.Add(new TestCase("4e/frame_generation_separates_sessions", FrameGenerationSeparatesSessions));
    }

    // ── 装配 ────────────────────────────────────────────────────────────

    private static (Channel Channel, Device Device) Setup(
        int port, Dictionary<string, string>? labels = null, string id = "plc-1") => (
        new Channel
        {
            Id = "4e-ch",
            Protocol = Protocol,
            Transport = "tcp",
            Host = "127.0.0.1",
            Port = port,
            Timeout = TimeSpan.FromMilliseconds(900),
            ConnectTimeout = TimeSpan.FromMilliseconds(2000),
            MaxConcurrency = 1,
        },
        new Device
        {
            Id = id,
            ChannelId = "4e-ch",
            Interval = TimeSpan.FromMilliseconds(200),
            Timeout = TimeSpan.FromMilliseconds(600),
            Labels = labels ?? new Dictionary<string, string>(StringComparer.Ordinal),
            Points = new List<Point>(),
        });

    /// <summary>
    /// 与生产注册表同一条路径：协议名 → (表, 编码, 帧代际) → 工厂实例。
    /// 三个维度都必须传：只按「表 + 编码」造工厂会把 4E 造成 3E。
    /// </summary>
    private static DaqSession Open(Channel channel, Device device)
    {
        var dialect = McProtocols.Resolve(channel.Protocol);
        var factory = new MitsubishiFactory(dialect.Profile, dialect.Encoding, dialect.Frame);
        return new(factory.Create(device, channel), channel.Protocol);
    }

    private static async Task<McTcpSlaveServer> StartSlaveAsync(McSlaveModel model)
    {
        var server = new McTcpSlaveServer(
            IPAddress.Loopback, 0, model, McEncoding.Binary, McFrameKind.R4E);
        server.Start();
        await Task.Yield();
        return server;
    }

    // 点位构造与 3E 一致：字点 Length 是寄存器数，位点 Length 是 1。
    private static PointRef Word(string id, string area, int offset) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset)), DataType.UInt16, DataFormat.ABCD, 1);

    private static PointRef WordBit(string id, string area, int offset, int bit) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset, bit)), DataType.Bool, DataFormat.ABCD, 1);

    private static PointRef BitDevice(string id, string area, int offset) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset)), DataType.Bool, DataFormat.ABCD, 1);

    private static ushort Code(string name) =>
        McProfiles.Melsec.TryResolve(name, out var device)
            ? device.Code
            : throw new InvalidOperationException($"no Melsec device {name}");

    // ── 用例 ────────────────────────────────────────────────────────────

    private static Task ProbeEstablishesSession(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            model.SeedWord(Code("D"), 0, 7);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            await using var conn = Open(channel, device);

            // 探活读 D:0 一个字：27 字节请求 + 13 字节头 + 2 字节端码 + 2 字节数据，整条收帧路径都过。
            await conn.ProbeAsync(t.Ct);
            t.Equal(1, model.RequestCount, "the probe exchanged exactly one frame");
        });
    }

    private static Task ReadWordRegisters(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var d = Code("D");
            model.SeedWord(d, 100, 0x1234);
            model.SeedWord(d, 101, 0x5678);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[] { Word("a", "D", 100), Word("b", "D", 101) };

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(2, samples.Count, "one sample per point");
            t.Equal(4660d, byId["a"].Value!.AsNumber(), "D100 = 0x1234 through the 4E word code");
            t.Equal(22136d, byId["b"].Value!.AsNumber(), "D101 = 0x5678");
            foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality");

            t.Equal(1, model.RequestCount, "contiguous words share one 4E frame");
        });
    }

    private static Task ReadBitDevices(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var m = Code("M");
            for (var i = 0; i < 12; i++) model.SeedBit(m, 100 + i, i % 2 == 0);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = Enumerable.Range(0, 12).Select(i => BitDevice($"m{i}", "M", 100 + i)).ToArray();

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);

            t.Equal(12, samples.Count, "every bit yields a sample");
            for (var i = 0; i < 12; i++)
            {
                t.Equal(QualityType.Normal, samples[i].Quality, $"M{100 + i}: quality ({samples[i].Error})");
                t.Equal(i % 2 == 0, samples[i].Value!.Bool, $"M{100 + i}: the packed nibble order is preserved");
            }

            t.Equal(1, model.RequestCount, "twelve contiguous bits share one frame (6 data bytes)");
        });
    }

    private static Task ReadWordBit(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var d = Code("D");
            model.SeedWord(d, 20, 0b0000_1000); // bit 3 = 1
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var samples = await Open(channel, device).ReadAsync(new[] { WordBit("x", "D", 20, 3) }, t.Ct);

            t.Equal(QualityType.Normal, samples[0].Quality, "a .bit on a word device reads the whole word and picks the bit");
            t.Equal(true, samples[0].Value!.Bool, "D20.3 is ON");
        });
    }

    private static Task WriteWordThenReadBack(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var d = Code("D");
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var point = Word("a", "D", 100);

            await using var conn = Open(channel, device);
            var written = await conn.WriteAsync(
                new[] { new WriteCommand(point, DataValue.Number(DataType.UInt16, 0x1234)) }, t.Ct);
            t.Equal(1, written.Count, "one write result");
            t.Ok(written[0].Ok, $"write accepted ({written[0].Error})");

            var read = await conn.ReadAsync(new[] { point }, t.Ct);
            t.Equal(4660d, read[0].Value!.AsNumber(), "the written word reads back through the 4E word code");
            t.Equal((ushort)0x1234, model.WordAt(d, 100), "the slave stored the word");

            // 一写一读：写响应没有数据，收帧只能按「端码」停 —— 多读一字节下一帧就错位。
            t.Equal(2, model.RequestCount, "the write and the read are two separate frames");
        });
    }

    private static Task WriteBitTogglesOnlyThatBit(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var m = Code("M");
            model.SeedBit(m, 10, true);
            model.SeedBit(m, 11, true);
            model.SeedBit(m, 12, true);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var point = BitDevice("m11", "M", 11);

            await using var conn = Open(channel, device);
            var written = await conn.WriteAsync(
                new[] { new WriteCommand(point, DataValue.Boolean(false)) }, t.Ct);
            t.Ok(written[0].Ok, $"write accepted ({written[0].Error})");

            t.Equal(false, model.BitAt(m, 11), "M11 was cleared through the 4E bit-write command");
            t.Equal(true, model.BitAt(m, 10), "M10 is untouched");
            t.Equal(true, model.BitAt(m, 12), "M12 is untouched");
        });
    }

    private static Task WindowSplitsAt960(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var d = Code("D");
            const int count = 1000; // > 960 上限，必然切两窗
            for (var i = 0; i < count; i++) model.SeedWord(d, i, (ushort)i);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = Enumerable.Range(0, count).Select(i => Word($"p{i}", "D", i)).ToArray();

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);

            t.Equal(count, samples.Count, "every point yields a sample");
            foreach (var s in samples)
                t.Equal(QualityType.Normal, s.Quality, $"{s.PointId}: quality ({s.Error})");

            t.Equal(999d, samples[^1].Value!.AsNumber(), "the last point is D999");
            t.Equal(2, model.RequestCount, "1000 words are split at the 960-word iQ-R limit (960 + 40)");
        });
    }

    private static Task OverLimitPointNames960(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);

            // 单点 961 个字：点数字段只占 2 字节，切不动，只能点名失败。
            var point = new PointRef(
                "big", AddressText.Format(PointAddress.Register("D", 0)), DataType.UInt16, DataFormat.ABCD,
                961, 961);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(1, samples.Count, "one sample");
            t.Equal(QualityType.DataTypeError, samples[0].Quality, "an unsplittable point is a configuration error");
            t.Contains(samples[0].Error ?? string.Empty, "960", "the error names the 960-point iQ-R limit");
            t.Equal(0, model.RequestCount, "an oversized point never reaches the wire");
        });
    }

    private static Task FrameGenerationSeparatesSessions(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 4E 与 3E 的编码都是二进制、软元件表同源，只有帧代际不同：
            // 只按「表 + 编码」分池会让同一个 PLC 的两条通道共用一条会话。
            var (channel, device) = Setup(0);

            var r4e = MitsubishiBasics.From(device, channel);
            var qna3e = MitsubishiBasics.From(device, new Channel
            {
                Id = channel.Id,
                Protocol = "mitsubishi-mc-3e",
                Transport = channel.Transport,
                Host = channel.Host,
                Port = channel.Port,
                Timeout = channel.Timeout,
                ConnectTimeout = channel.ConnectTimeout,
                MaxConcurrency = channel.MaxConcurrency,
            });

            t.Equal(McFrameKind.R4E, r4e.Frame, "the 4E channel carries the iQ-R frame generation");
            t.Equal(McFrameKind.Qna3E, qna3e.Frame, "the 3E channel carries the QnA frame generation");
            t.Equal(13, r4e.Codec().HeaderLength, "the 4E codec reads a 13-byte response header");
            t.Equal(9, qna3e.Codec().HeaderLength, "the 3E codec reads a 9-byte response header");

            var r4eInstance = await MitsubishiDaq.InstanceAsync(r4e);
            var qna3eInstance = await MitsubishiDaq.InstanceAsync(qna3e);
            t.Ok(!ReferenceEquals(r4eInstance, qna3eInstance),
                "the frame generation is part of the singleton key");

            var again = await MitsubishiDaq.InstanceAsync(MitsubishiBasics.From(device, channel));
            t.Ok(ReferenceEquals(r4eInstance, again), "the same dialect reuses the instance");
        });
    }

    private static Task RunAsync(Func<Task> body) => body();
}
