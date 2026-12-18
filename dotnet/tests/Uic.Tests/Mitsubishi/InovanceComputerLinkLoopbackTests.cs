using Uic.Codec.Mitsubishi;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Mitsubishi;
using Uic.Sim.Mitsubishi;

namespace Uic.Tests;

/// <summary>
/// 汇川 Computer Link 主站 ↔ 内置 1C 从站回环，跑在真实伪终端上。
///
/// 与三菱格式 4 的回环只差两处：设备标签走 <c>inovance-computer-link</c>（缺省格式 4，
/// 不用写 <c>frameFormat</c>），以及软元件表换成汇川那张。所以这里专门钉住
/// **只有换表才会错**的东西：
/// <list type="bullet">
/// <item>从站按八进制解析 <c>X0010</c>——若它按十进制读，<c>X:10</c> 会落到第 10 位而不是第 8 位，
/// 主站读到的就是隔壁点；</item>
/// <item>两台设备的站号（<c>05</c>）与 PC 号（<c>FF</c>）在长会话里保持回显一致；</item>
/// <item>格式 4 的三种回包各多 2 字节 <c>CR LF</c>，写后读两帧不能错位。</item>
/// </list>
/// </summary>
internal static class InovanceComputerLinkLoopbackTests
{
    private const string Protocol = "inovance-computer-link";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("inovance-cl/pty_read_words", ReadWords));
        tests.Add(new TestCase("inovance-cl/pty_write_read_back", WriteReadBack));
        tests.Add(new TestCase("inovance-cl/pty_read_octal_bits", ReadOctalBits));
        tests.Add(new TestCase("inovance-cl/pty_read_timer_value", ReadTimerValue));
    }

    // ── 装配 ────────────────────────────────────────────────────────────

    private static Channel SerialChannel(PtyPair pty, int readTimeoutMs = 300) => new()
    {
        Id = "inovance-ch",
        Protocol = Protocol,
        Transport = "serial",
        MaxConcurrency = 1,
        Timeout = TimeSpan.FromMilliseconds(readTimeoutMs + 500),
        ConnectTimeout = TimeSpan.FromSeconds(2),
        Serial = new SerialOptions
        {
            Port = pty.SlavePath,
            // 现场 D8120 的常见设置：9600 / 7 位 / 偶校验 / 2 停止位。帧体全是 ASCII，
            // 7 位链路必须能原样搬运 ENQ/STX/ETX 与十六进制文本。
            Baud = 9600,
            DataBits = 7,
            Parity = "even",
            StopBits = "two",
            ReadTimeoutMs = readTimeoutMs,
        },
    };

    /// <summary>站号 05（与手册示例一致），格式走汇川缺省（4）。</summary>
    private static Device Plc(string id = "plc-1") => new()
    {
        Id = id,
        ChannelId = "inovance-ch",
        Interval = TimeSpan.FromMilliseconds(200),
        Timeout = TimeSpan.FromMilliseconds(600),
        Labels = new Dictionary<string, string>(StringComparer.Ordinal) { ["stationNo"] = "5" },
        Points = new List<Point>(),
    };

    private static DaqSession Open(Channel channel, Device device)
    {
        var dialect = McProtocols.Resolve(channel.Protocol);
        var factory = new MitsubishiFactory(dialect.Profile, dialect.Encoding, dialect.Frame);
        return new(factory.Create(device, channel), channel.Protocol);
    }

    /// <summary>起一个跑在 pty 主端的汇川 1C 从站（格式 4 + 汇川表）。</summary>
    private static Mc1cStreamSlave StartSlave(PtyPair pty, McSlaveModel model)
    {
        var slave = new Mc1cStreamSlave(
            new PtyMasterStream(pty), model, Mc1cFormat.Format4, Mc1cProfiles.Inovance);
        slave.Start();
        return slave;
    }

    private static PointRef Word(string id, string area, int offset) =>
        new(id, $"{area}:{offset}", DataType.UInt16, DataFormat.ABCD, 1);

    private static PointRef Bit(string id, string address) =>
        new(id, address, DataType.Bool, DataFormat.ABCD, 1);

    private static ushort Code(string name) =>
        Mc1cProfiles.Inovance.TryResolve(name, out var device)
            ? device.Code
            : throw new InvalidOperationException($"no Inovance 1C device {name}");

    // ── 用例 ────────────────────────────────────────────────────────────

    private static Task ReadWords(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new McSlaveModel();
            var d = Code("D");
            model.SeedWord(d, 100, 0x1234);
            model.SeedWord(d, 101, 0x5678);
            await using var slave = StartSlave(pty, model);

            var points = new[] { Word("a", "D", 100), Word("b", "D", 101) };

            await using var conn = Open(SerialChannel(pty), Plc());
            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(2, samples.Count, "one sample per point");
            t.Equal(4660d, byId["a"].Value!.AsNumber(), "D100 = 0x1234 through the Inovance word code");
            t.Equal(22136d, byId["b"].Value!.AsNumber(), "D101 = 0x5678");
            foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality: {s.Error}");

            t.Equal(1, model.RequestCount, "contiguous words share one frame");
        });
    }

    private static Task WriteReadBack(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new McSlaveModel();
            var d = Code("D");
            await using var slave = StartSlave(pty, model);

            var point = Word("a", "D", 100);

            await using var conn = Open(SerialChannel(pty), Plc());
            var written = await conn.WriteAsync(
                new[] { new WriteCommand(point, DataValue.Number(DataType.UInt16, 0x1234)) }, t.Ct);
            t.Equal(1, written.Count, "one write result");
            t.Ok(written[0].Ok, $"write accepted ({written[0].Error})");

            var read = await conn.ReadAsync(new[] { point }, t.Ct);
            t.Equal(4660d, read[0].Value!.AsNumber(), "the written word reads back");
            t.Equal((ushort)0x1234, model.WordAt(d, 100), "the slave stored the word");

            // 写响应是 ACK + 站号 + PC 号 + CR LF = 7 字节；多读一个字节下一帧就错位。
            t.Equal(2, model.RequestCount, "the write and the read are two separate format 4 frames");
        });
    }

    private static Task ReadOctalBits(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new McSlaveModel();
            var x = Code("X");
            model.SeedBit(x, 8, true);   // X10（八进制）= 第 8 个输入点
            model.SeedBit(x, 10, false); // 十进制 10 的那一位不能亮
            await using var slave = StartSlave(pty, model);

            await using var conn = Open(SerialChannel(pty), Plc());
            var samples = await conn.ReadAsync(new[] { Bit("x10", "X:10") }, t.Ct);

            t.Equal(1, samples.Count, "one bit sample");
            t.Equal(true, samples[0].Value!.AsBool(), "X:10 is the point at octal 10 (offset 8)");
            t.Equal(QualityType.Normal, samples[0].Quality, $"quality: {samples[0].Error}");
            t.Equal(true, model.BitAt(x, 8), "the slave served the octal point");
        });
    }

    private static Task ReadTimerValue(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new McSlaveModel();
            var tn = Code("TN");
            model.SeedWord(tn, 100, 4321);
            await using var slave = StartSlave(pty, model);

            // TN 是两字符码 + 3 位编号；主站若按 4 位发（TN0100）从站会切错帧长。
            await using var conn = Open(SerialChannel(pty), Plc());
            var samples = await conn.ReadAsync(new[] { Word("t", "TN", 100) }, t.Ct);

            t.Equal(4321d, samples[0].Value!.AsNumber(), "TN100 reads the timer value");
            t.Equal(QualityType.Normal, samples[0].Quality, $"quality: {samples[0].Error}");
            t.Equal(1, model.RequestCount, "one frame carries the timer value");
        });
    }

    private static Task RunAsync(Func<Task> body) => body();
}
