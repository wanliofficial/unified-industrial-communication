using Uic.Codec.Df1;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Df1;
using Uic.Sim.Df1;

namespace Uic.Tests;

/// <summary>
/// Allen-Bradley DF1 主站 ↔ 内置从站回环。
///
/// 与 FINS 回环同理：走真串口（pty）与真 TCP（串口服务器形态），真驱动（Df1Factory → Df1Daq →
/// DaqSession），只有真回环才能同时钉住全双工链路层的「发帧→等 ACK→回包→回 ACK」时序、DLE 转义
/// 在链路上的往返、以及数据区小端的整段反转。
///
/// 读路径断言的是**值**而不是字节：0x1234 在 DF1 上是 `34 12`，若驱动用错字节序会读成 0x3412。
/// </summary>
internal static class Df1LoopbackTests
{
    private const string Protocol = "ab-df1";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("df1/pty_read_words", ReadWords));
        tests.Add(new TestCase("df1/pty_write_read_back", WriteReadBack));
        tests.Add(new TestCase("df1/pty_read_float", ReadFloat));
        tests.Add(new TestCase("df1/pty_bit_read_modify_write", BitReadModifyWrite));
        tests.Add(new TestCase("df1/pty_read_timer_preset", ReadTimerPreset));
        tests.Add(new TestCase("df1/tcp_loopback", TcpLoopback));
    }

    // ── 装配 ────────────────────────────────────────────────────────────

    private static Channel SerialChannel(PtyPair pty, int readTimeoutMs = 300) => new()
    {
        Id = "df1-ch",
        Protocol = Protocol,
        Transport = "serial",
        MaxConcurrency = 1,
        Timeout = TimeSpan.FromMilliseconds(readTimeoutMs + 500),
        ConnectTimeout = TimeSpan.FromSeconds(2),
        Serial = new SerialOptions
        {
            Port = pty.SlavePath,
            // DF1 现场最常见：8 数据位 / 无校验 / 1 停止位（SLC channel 0 缺省）。
            Baud = 9600,
            DataBits = 8,
            Parity = "none",
            StopBits = "one",
            ReadTimeoutMs = readTimeoutMs,
        },
    };

    private static Channel TcpChannel(int port) => new()
    {
        Id = "df1-ch",
        Protocol = Protocol,
        Transport = "tcp",
        Host = "127.0.0.1",
        Port = port,
        MaxConcurrency = 1,
        Timeout = TimeSpan.FromSeconds(5),
        ConnectTimeout = TimeSpan.FromSeconds(2),
    };

    /// <summary>目标节点 1（SLC 通道 0 缺省）。</summary>
    private static Device Plc(string id = "plc-1") => new()
    {
        Id = id,
        ChannelId = "df1-ch",
        Interval = TimeSpan.FromMilliseconds(200),
        Timeout = TimeSpan.FromMilliseconds(800),
        Points = new List<Point>(),
    };

    private static DaqSession Open(Channel channel, Device device)
        => new(new Df1Factory().Create(device, channel), channel.Protocol);

    private static Df1StreamSlave StartSlave(Stream stream, Df1SlaveModel model)
    {
        var slave = new Df1StreamSlave(stream, model);
        slave.Start();
        return slave;
    }

    private static PointRef Word(string id, string address) =>
        new(id, address, DataType.UInt16, DataFormat.ABCD, 1);

    private static PointRef Float(string id, string address) =>
        new(id, address, DataType.Float, DataFormat.ABCD, 2);

    // ── 用例 ────────────────────────────────────────────────────────────

    private static Task ReadWords(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            var model = new Df1SlaveModel();
            model.SeedWord(Df1FileKind.Integer, 7, 0, 0x1234);
            model.SeedWord(Df1FileKind.Integer, 7, 1, 0x5678);
            await using var slave = StartSlave(new PtyMasterStream(pty), model);

            var points = new[] { Word("a", "N7:0"), Word("b", "N7:1") };
            await using var conn = Open(SerialChannel(pty), Plc());
            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(2, samples.Count, "one sample per point");
            t.Equal(4660d, byId["a"].Value!.AsNumber(), "N7:0 = 0x1234 through the DF1 word order");
            t.Equal(22136d, byId["b"].Value!.AsNumber(), "N7:1 = 0x5678");
            foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality: {s.Error}");

            t.Equal(1, model.RequestCount, "adjacent words share one frame");
        });
    }

    private static Task WriteReadBack(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            var model = new Df1SlaveModel();
            await using var slave = StartSlave(new PtyMasterStream(pty), model);

            var point = Word("a", "N7:0");
            await using var conn = Open(SerialChannel(pty), Plc());
            var written = await conn.WriteAsync(
                new[] { new WriteCommand(point, DataValue.Number(DataType.UInt16, 0x1234)) }, t.Ct);
            t.Equal(1, written.Count, "one write result");
            t.Ok(written[0].Ok, $"write accepted ({written[0].Error})");
            t.Equal((ushort)0x1234, model.WordAt(Df1FileKind.Integer, 7, 0), "the slave stored the word");

            var read = await conn.ReadAsync(new[] { point }, t.Ct);
            t.Equal(4660d, read[0].Value!.AsNumber(), "the written word reads back");
            t.Equal(2, model.RequestCount, "the write and the read are two separate frames");
        });
    }

    private static Task ReadFloat(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            var model = new Df1SlaveModel();
            // F8:0 = 1.0f：低字 0x0000、高字 0x3F80；线上 `00 00 80 3F`。
            model.SeedElement(Df1FileKind.Float, 8, 0, 0, 0x0000);
            model.SeedElement(Df1FileKind.Float, 8, 0, 1, 0x3F80);
            await using var slave = StartSlave(new PtyMasterStream(pty), model);

            await using var conn = Open(SerialChannel(pty), Plc());
            var samples = await conn.ReadAsync(new[] { Float("f", "F8:0") }, t.Ct);

            t.Equal(QualityType.Normal, samples[0].Quality, $"quality: {samples[0].Error}");
            t.Close(1.0d, samples[0].Value!.AsNumber(), 1e-6, "F8:0 = 1.0f through the whole-segment reversal");
            t.Equal(1, model.RequestCount, "one frame carries the float");
        });
    }

    private static Task BitReadModifyWrite(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            var model = new Df1SlaveModel();
            // B3:0 初值：bit0 与 bit5 亮；写 bit5=0 必须只清 bit5、保住 bit0。
            model.SeedWord(Df1FileKind.Bit, 3, 0, 0x0021);
            await using var slave = StartSlave(new PtyMasterStream(pty), model);

            var bit = PointRefOf("b5", "B3:0/5");
            await using var conn = Open(SerialChannel(pty), Plc());

            var before = await conn.ReadAsync(new[] { bit }, t.Ct);
            t.Equal(true, before[0].Value!.AsBool(), "B3:0/5 reads as set");

            var written = await conn.WriteAsync(
                new[] { new WriteCommand(bit, DataValue.Boolean(false)) }, t.Ct);
            t.Ok(written[0].Ok, $"write accepted ({written[0].Error})");
            t.Equal((ushort)0x0001, model.WordAt(Df1FileKind.Bit, 3, 0), "bit 5 cleared, bit 0 preserved");

            var after = await conn.ReadAsync(new[] { bit }, t.Ct);
            t.Equal(false, after[0].Value!.AsBool(), "B3:0/5 reads as clear after the write");
        });
    }

    private static Task ReadTimerPreset(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            var model = new Df1SlaveModel();
            // T4:0.PRE = sub-element 1 → 文件内第 1 字。
            model.SeedElement(Df1FileKind.Timer, 4, 0, 1, 4321);
            await using var slave = StartSlave(new PtyMasterStream(pty), model);

            await using var conn = Open(SerialChannel(pty), Plc());
            var samples = await conn.ReadAsync(new[] { Word("pre", "T4:0.PRE") }, t.Ct);

            t.Equal(QualityType.Normal, samples[0].Quality, $"quality: {samples[0].Error}");
            t.Equal(4321d, samples[0].Value!.AsNumber(), "T4:0.PRE reads the preset word");
        });
    }

    private static Task TcpLoopback(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var listener = new System.Net.Sockets.TcpListener(System.Net.IPAddress.Loopback, 0);
            listener.Start();
            var port = ((System.Net.IPEndPoint)listener.LocalEndpoint).Port;

            var model = new Df1SlaveModel();
            model.SeedWord(Df1FileKind.Integer, 7, 0, 0x1234);

            using var cts = CancellationTokenSource.CreateLinkedTokenSource(t.Ct);
            System.Net.Sockets.TcpClient? client = null;
            Df1StreamSlave? slave = null;
            var accept = Task.Run(async () =>
            {
                client = await listener.AcceptTcpClientAsync(cts.Token).ConfigureAwait(false);
                slave = new Df1StreamSlave(client.GetStream(), model);
                slave.Start();
            }, cts.Token);

            await using var conn = Open(TcpChannel(port), Plc());
            var samples = await conn.ReadAsync(new[] { Word("a", "N7:0") }, t.Ct);
            t.Equal(QualityType.Normal, samples[0].Quality, $"quality: {samples[0].Error}");
            t.Equal(4660d, samples[0].Value!.AsNumber(), "N7:0 reads back over TCP (serial-server form)");

            await accept.ConfigureAwait(false);
            client?.Dispose();
            if (slave is not null) await slave.DisposeAsync();
            listener.Stop();
        });
    }

    private static PointRef PointRefOf(string id, string address) =>
        new(id, address, DataType.Bool, DataFormat.ABCD, 1);

    private static Task RunAsync(Func<Task> body) => body();
}
