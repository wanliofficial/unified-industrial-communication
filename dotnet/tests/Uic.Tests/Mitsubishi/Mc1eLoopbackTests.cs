using System.Net;
using Uic.Codec.Mitsubishi;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Mitsubishi;
using Uic.Sim.Mitsubishi;

namespace Uic.Tests;

/// <summary>
/// 三菱 A 兼容 1E 主站 ↔ 内置 1E 从站回环。
///
/// 走真 TCP、真驱动（<c>MitsubishiFactory → MitsubishiDaq → DaqSession</c>）与真 1E 从站。
/// 只测编解码证明不了这条链路：1E 最容易坏的恰恰是「收帧不知道读多少字节」，
/// 那是驱动与从站两边的**字节流契约**，只有真回环能钉住（读多一个字节，下一帧就整体错位）。
///
/// 同时也验证「帧代际进单例键」：1E 与 3E 的编码都是二进制，只按编码分池会让两条
/// 通道共用一条会话。
/// </summary>
internal static class Mc1eLoopbackTests
{
    private const string Protocol = "mitsubishi-a1e";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("a1e/probe_establishes_full_session", ProbeEstablishesSession));
        tests.Add(new TestCase("a1e/read_word_registers", ReadWordRegisters));
        tests.Add(new TestCase("a1e/read_bit_devices", ReadBitDevices));
        tests.Add(new TestCase("a1e/read_word_bit", ReadWordBit));
        tests.Add(new TestCase("a1e/write_word_then_read_back", WriteWordThenReadBack));
        tests.Add(new TestCase("a1e/write_bit_toggles_only_that_bit", WriteBitTogglesOnlyThatBit));
        tests.Add(new TestCase("a1e/read_exactly_256_points_fits_one_frame", ReadExactly256Points));
        tests.Add(new TestCase("a1e/window_splits_at_256", WindowSplitsAt256));
        tests.Add(new TestCase("a1e/over_limit_point_names_256", OverLimitPointNames256));
        tests.Add(new TestCase("a1e/label_network_no_is_rejected", LabelNetworkNoIsRejected));
        tests.Add(new TestCase("a1e/pc_number_error_is_address_error", PcNumberErrorIsAddressError));
        tests.Add(new TestCase("a1e/frame_generation_separates_sessions", FrameGenerationSeparatesSessions));
    }

    // ── 装配 ────────────────────────────────────────────────────────────

    private static (Channel Channel, Device Device) Setup(
        int port, Dictionary<string, string>? labels = null, string id = "plc-1") => (
        new Channel
        {
            Id = "a1e-ch",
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
            ChannelId = "a1e-ch",
            Interval = TimeSpan.FromMilliseconds(200),
            Timeout = TimeSpan.FromMilliseconds(600),
            Labels = labels ?? new Dictionary<string, string>(StringComparer.Ordinal),
            Points = new List<Point>(),
        });

    /// <summary>
    /// 与生产注册表同一条路径：协议名 → (表, 编码, 帧代际) → 工厂实例。
    /// 注意这里必须传 <c>dialect.Frame</c>：只按「表 + 编码」造工厂会把 1E 造成 3E。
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
            IPAddress.Loopback, 0, model, McEncoding.Binary, McFrameKind.A1E);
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
        Mc1eProfiles.Melsec.TryResolve(name, out var device)
            ? device.Code
            : throw new InvalidOperationException($"no 1E device {name}");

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

            // 探活读 D:0 一个字：走 12 字节请求 + 2 字节头 + 2 字节数据，整条收帧路径都过。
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
            t.Equal(4660d, byId["a"].Value!.AsNumber(), "D100 = 0x1234 through the 1E word code");
            t.Equal(22136d, byId["b"].Value!.AsNumber(), "D101 = 0x5678");
            foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality");

            t.Equal(1, model.RequestCount, "contiguous words share one 1E frame");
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
            t.Equal(4660d, read[0].Value!.AsNumber(), "the written word reads back through the 1E word code");
            t.Equal((ushort)0x1234, model.WordAt(d, 100), "the slave stored the word");

            // 一写一读：写响应没有数据，收帧只能按「结束码」停 —— 多读一字节下一帧就错位。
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

            t.Equal(false, model.BitAt(m, 11), "M11 was cleared through the 1E bit-write command");
            t.Equal(true, model.BitAt(m, 10), "M10 is untouched");
            t.Equal(true, model.BitAt(m, 12), "M12 is untouched");
        });
    }

    private static Task ReadExactly256Points(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var d = Code("D");
            const int count = 256; // 正好上限：点数字段写 00H，两侧必须都解读成 256
            for (var i = 0; i < count; i++) model.SeedWord(d, i, (ushort)(1000 + i));
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = Enumerable.Range(0, count).Select(i => Word($"p{i}", "D", i)).ToArray();

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);

            t.Equal(count, samples.Count, "every point yields a sample");
            foreach (var s in samples)
                t.Equal(QualityType.Normal, s.Quality, $"{s.PointId}: quality ({s.Error})");

            t.Equal(1000d, samples[0].Value!.AsNumber(), "the first point is D0");
            t.Equal(1255d, samples[^1].Value!.AsNumber(), "the last point is D255");
            t.Equal(1, model.RequestCount, "256 points still fit a single frame (the slave read 00H as 256)");
        });
    }

    private static Task WindowSplitsAt256(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var d = Code("D");
            const int count = 300; // > 256 上限，必然切两窗
            for (var i = 0; i < count; i++) model.SeedWord(d, i, (ushort)i);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = Enumerable.Range(0, count).Select(i => Word($"p{i}", "D", i)).ToArray();

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);

            t.Equal(count, samples.Count, "every point yields a sample");
            foreach (var s in samples)
                t.Equal(QualityType.Normal, s.Quality, $"{s.PointId}: quality ({s.Error})");

            t.Equal(299d, samples[^1].Value!.AsNumber(), "the last point is D299");
            t.Equal(2, model.RequestCount, "300 words are split at the 256-word 1E limit (256 + 44)");
        });
    }

    private static Task OverLimitPointNames256(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);

            // 单点 257 个字：点数字段只有 1 字节，切不动，只能点名失败。
            var point = new PointRef(
                "big", AddressText.Format(PointAddress.Register("D", 0)), DataType.UInt16, DataFormat.ABCD,
                257, 257);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(1, samples.Count, "one sample");
            t.Equal(QualityType.DataTypeError, samples[0].Quality, "an unsplittable point is a configuration error");
            t.Contains(samples[0].Error ?? string.Empty, "256", "the error names the 256-point 1E limit");
            t.Equal(0, model.RequestCount, "an oversized point never reaches the wire");
        });
    }

    private static Task LabelNetworkNoIsRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            await using var server = await StartSlaveAsync(model);

            // 1E 帧里没有网络号：从 3E 配置抄过来的 networkNo 必须当场拒绝，
            // 否则现场会以为跨网访问生效了，实际一直打的是本站。
            var (channel, device) = Setup(server.Port, new Dictionary<string, string>(StringComparer.Ordinal)
            {
                ["networkNo"] = "1",
            });

            var ex = t.Throws<DriverException>(() => Open(channel, device),
                "a 3E-only label is refused on a 1E channel");
            t.Equal(ErrorKind.Unsupported, ex.Kind, "that is a configuration error, not a link error");
            t.Contains(ex.Message, "networkNo", "the message names the offending label");
            t.Contains(ex.Message, "pcNo", "the message says which labels 1E does accept");

            foreach (var key in new[] { "ioNo", "stationNo" })
            {
                var labels = new Dictionary<string, string>(StringComparer.Ordinal) { [key] = "1" };
                var (c2, d2) = Setup(server.Port, labels, id: $"dev-{key}");
                var ex2 = t.Throws<DriverException>(() => Open(c2, d2), $"{key} is refused too");
                t.Contains(ex2.Message, key, $"the message names {key}");
            }

            // 合法标签仍然可用：pcNo 与 monitorTimer 是 1E 真正有的两个。
            var (okChannel, okDevice) = Setup(server.Port, new Dictionary<string, string>(StringComparer.Ordinal)
            {
                ["pcNo"] = "0xFF",
                ["monitorTimer"] = "0x10",
            });
            await using var conn = Open(okChannel, okDevice);
            await conn.ProbeAsync(t.Ct);
            t.Equal(1, model.RequestCount, "pcNo/monitorTimer are accepted and the probe still works");
        });
    }

    private static Task PcNumberErrorIsAddressError(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            await using var server = await StartSlaveAsync(model);

            // pcNo 0 不在手册的「本机 FFH / 其它站 01H–40H」范围内：从站回 5BH + 10H。
            var (channel, device) = Setup(server.Port, new Dictionary<string, string>(StringComparer.Ordinal)
            {
                ["pcNo"] = "0",
            });

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { Word("p", "D", 0) }, t.Ct);

            t.Equal(1, samples.Count, "the point still yields a sample");
            t.Equal(QualityType.DataTypeError, samples[0].Quality,
                "a PC number error sends the operator to the device labels");
            t.Contains(samples[0].Error ?? string.Empty, "0x5B", "the raw end code is preserved");
            t.Contains(samples[0].Error ?? string.Empty, "PC number", "the abnormal code is spelled out");
        });
    }

    private static Task FrameGenerationSeparatesSessions(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 3E 与 1E 的编码都是二进制：只按「厂商表 + 编码」分池会让同一个 PLC 的
            // 两条通道共用一条会话，1E 请求被发给 3E 端口（或反之）——现象是「连上了但永远无响应」。
            var (channel, device) = Setup(0);

            var a1e = MitsubishiBasics.From(device, channel);
            var threeE = MitsubishiBasics.From(device, new Channel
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

            t.Equal(McFrameKind.A1E, a1e.Frame, "the 1E channel carries the 1E frame generation");
            t.Equal(McFrameKind.Qna3E, threeE.Frame, "the 3E channel carries the 3E frame generation");
            t.Equal(2, a1e.Codec().HeaderLength, "the 1E codec reads a 2-byte response header");
            t.Equal(9, threeE.Codec().HeaderLength, "the 3E codec reads a 9-byte response header");

            var a1eInstance = await MitsubishiDaq.InstanceAsync(a1e);
            var threeEInstance = await MitsubishiDaq.InstanceAsync(threeE);
            t.Ok(!ReferenceEquals(a1eInstance, threeEInstance),
                "the frame generation is part of the singleton key");

            var again = await MitsubishiDaq.InstanceAsync(MitsubishiBasics.From(device, channel));
            t.Ok(ReferenceEquals(a1eInstance, again), "the same dialect reuses the instance");
        });
    }

    private static Task RunAsync(Func<Task> body) => body();
}
