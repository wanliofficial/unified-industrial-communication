using System.Net;
using System.Net.Sockets;
using Uic.Codec.Ppi;
using Uic.Codec.S7;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Ppi;
using Uic.Sim.Ppi;
using Uic.Sim.S7;

namespace Uic.Tests;

/// <summary>
/// 西门子 S7-200 PPI 主站 ↔ 内置从站回环。
///
/// 走真串口（pty）与真 TCP（串口服务器形态），真驱动（PpiFactory → PpiDaq → DaqSession），
/// 真从站（PpiStreamSlave）。只有真回环才能同时钉住两段式事务的时序（作业 → E5 → 确认 →
/// 数据帧）、FCS/LE 在链路上的往返、以及「V = area 0x84 + DB1」这条地址映射。
///
/// 读路径断言的是**值**而不是字节：VW100 种子 0x1234 若被按小端解释会读成 0x3412。
/// 从站内存里 V 就是 DB1，M/I/Q 各自一块过程映像，AI/AQ 各一块字区。
/// </summary>
internal static class PpiLoopbackTests
{
    private const string Protocol = "siemens-ppi";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("ppi/probe_reads_vw0", ProbeReadsVw0));
        tests.Add(new TestCase("ppi/pty_read_vw", ReadWord));
        tests.Add(new TestCase("ppi/pty_write_read_back", WriteReadBack));
        tests.Add(new TestCase("ppi/pty_read_vd_float", ReadFloat));
        tests.Add(new TestCase("ppi/pty_bit_toggles_only_that_bit", BitTogglesOnlyThatBit));
        tests.Add(new TestCase("ppi/pty_input_and_output", InputAndOutput));
        tests.Add(new TestCase("ppi/pty_analog_word", AnalogWord));
        tests.Add(new TestCase("ppi/read_limit_boundary", ReadLimitBoundary));
        tests.Add(new TestCase("ppi/slave_two_phase_starts_with_e5", SlaveTwoPhaseStartsWithE5));
        tests.Add(new TestCase("ppi/slave_one_phase_starts_with_data", SlaveOnePhaseStartsWithData));
        tests.Add(new TestCase("ppi/one_phase_slave", OnePhaseSlave));
        tests.Add(new TestCase("ppi/tcp_loopback", TcpLoopback));
    }

    // ── 装配 ────────────────────────────────────────────────────────────

    private static Channel SerialChannel(PtyPair pty, int readTimeoutMs = 300) => new()
    {
        Id = "ppi-ch",
        Protocol = Protocol,
        Transport = "serial",
        MaxConcurrency = 1,
        Timeout = TimeSpan.FromMilliseconds(readTimeoutMs + 500),
        ConnectTimeout = TimeSpan.FromSeconds(2),
        Serial = new SerialOptions
        {
            Port = pty.SlavePath,
            // PPI 标准链路参数 8/E/1；波特率取 9.6k（187.5k 也是合法档位，pty 上无所谓）。
            Baud = 9600,
            DataBits = 8,
            Parity = "even",
            StopBits = "one",
            ReadTimeoutMs = readTimeoutMs,
        },
    };

    private static Channel TcpChannel(int port) => new()
    {
        Id = "ppi-ch",
        Protocol = Protocol,
        Transport = "tcp",
        Host = "127.0.0.1",
        Port = port,
        MaxConcurrency = 1,
        Timeout = TimeSpan.FromSeconds(5),
        ConnectTimeout = TimeSpan.FromSeconds(2),
    };

    /// <summary>从站号 2（S7-200 出厂缺省 PPI 地址），主站 0。</summary>
    private static Device Plc(string id = "plc-1", Dictionary<string, string>? labels = null) => new()
    {
        Id = id,
        ChannelId = "ppi-ch",
        Interval = TimeSpan.FromMilliseconds(200),
        Timeout = TimeSpan.FromMilliseconds(800),
        Labels = labels ?? new Dictionary<string, string>(StringComparer.Ordinal),
        Points = new List<Point>(),
    };

    private static DaqSession Open(Channel channel, Device device)
        => new(new PpiFactory().Create(device, channel), channel.Protocol);

    private static PpiStreamSlave StartSlave(Stream stream, S7SlaveModel model, bool twoPhase = true)
    {
        var slave = new PpiStreamSlave(stream, model, twoPhase: twoPhase);
        slave.Start();
        return slave;
    }

    /// <summary>V 内存 = area 0x84 + DB1，所以在从站模型里就是 DB1。</summary>
    private static byte[] V(S7SlaveModel model) => model.DataBlock(1);

    private static PointRef U16(string id, string address) =>
        new(id, address, DataType.UInt16, DataFormat.ABCD, 1);

    private static PointRef BytePoint(string id, string address) =>
        new(id, address, DataType.Byte, DataFormat.ABCD, 1);

    private static PointRef Float(string id, string address) =>
        new(id, address, DataType.Float, DataFormat.ABCD, 2);

    private static PointRef Bit(string id, string address) =>
        new(id, address, DataType.Bool, DataFormat.ABCD, 1);

    private static PointRef Bytes(string id, string address, int length) =>
        new(id, address, DataType.ByteArray, DataFormat.ABCD, length);

    // ── 用例 ────────────────────────────────────────────────────────────

    private static Task ProbeReadsVw0(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            var model = new S7SlaveModel();
            V(model)[0] = 0x12;
            V(model)[1] = 0x34;
            await using var slave = StartSlave(new PtyMasterStream(pty), model);

            var channel = SerialChannel(pty);
            var daq = (PpiDaq)new PpiFactory().Create(Plc(), channel);
            await using var conn = new DaqSession(daq, channel.Protocol);

            // 探活读 VW0：一次完整的两段式读（作业 → E5 → 确认 → 数据帧）跑通才算连上。
            await conn.ProbeAsync(t.Ct);
            t.Equal(1, model.RequestCount, "the probe is exactly one job");
            t.Equal(1L, daq.RoundTrips, "exactly one link round-trip for the probe");
        });
    }

    private static Task ReadWord(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            var model = new S7SlaveModel();
            V(model)[100] = 0x12;
            V(model)[101] = 0x34;
            await using var slave = StartSlave(new PtyMasterStream(pty), model);

            var points = new[] { U16("w", "v:100") };
            await using var conn = Open(SerialChannel(pty), Plc());
            var samples = await conn.ReadAsync(points, t.Ct);

            t.Equal(1, samples.Count, "one sample per point");
            t.Equal(QualityType.Normal, samples[0].Quality, $"quality: {samples[0].Error}");
            t.Equal(4660d, samples[0].Value!.AsNumber(), "VW100 = 0x1234 through the S7-200 big-endian layout");
            t.Equal(1, model.RequestCount, "one point is one job");
        });
    }

    private static Task WriteReadBack(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            var model = new S7SlaveModel();
            await using var slave = StartSlave(new PtyMasterStream(pty), model);

            var point = BytePoint("b", "v:100");
            await using var conn = Open(SerialChannel(pty), Plc());

            var written = await conn.WriteAsync(
                new[] { new WriteCommand(point, DataValue.Number(DataType.Byte, 0x12)) }, t.Ct);
            t.Equal(1, written.Count, "one write result");
            t.Ok(written[0].Ok, $"write accepted ({written[0].Error})");
            t.Equal((byte)0x12, V(model)[100], "the slave stored the byte in DB1 (V memory)");

            var read = await conn.ReadAsync(new[] { point }, t.Ct);
            t.Equal(18d, read[0].Value!.AsNumber(), "the written byte reads back");
            t.Equal(2, model.RequestCount, "the write and the read are two separate jobs");
        });
    }

    private static Task ReadFloat(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            var model = new S7SlaveModel();
            // VD100 = 1.0f：线上 `3F 80 00 00`。
            model.SeedDataBlock(1, 100, 0x3F, 0x80, 0x00, 0x00);
            await using var slave = StartSlave(new PtyMasterStream(pty), model);

            await using var conn = Open(SerialChannel(pty), Plc());
            var samples = await conn.ReadAsync(new[] { Float("f", "v:100") }, t.Ct);

            t.Equal(QualityType.Normal, samples[0].Quality, $"quality: {samples[0].Error}");
            t.Close(1.0d, samples[0].Value!.AsNumber(), 1e-6, "VD100 = 1.0f");
        });
    }

    private static Task BitTogglesOnlyThatBit(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            var model = new S7SlaveModel();
            // M10.0 与 M10.1 都亮；写 M10.0=0 必须只清 bit0。
            model.Flags[10] = 0x03;
            await using var slave = StartSlave(new PtyMasterStream(pty), model);

            var bit = Bit("m", "m:10.0");
            await using var conn = Open(SerialChannel(pty), Plc());

            var before = await conn.ReadAsync(new[] { bit }, t.Ct);
            t.Equal(true, before[0].Value!.AsBool(), "M10.0 reads as set");

            var written = await conn.WriteAsync(
                new[] { new WriteCommand(bit, DataValue.Boolean(false)) }, t.Ct);
            t.Ok(written[0].Ok, $"write accepted ({written[0].Error})");
            t.Equal((byte)0x02, model.Flags[10], "bit 0 cleared, bit 1 preserved");

            var after = await conn.ReadAsync(new[] { bit }, t.Ct);
            t.Equal(false, after[0].Value!.AsBool(), "M10.0 reads as clear after the write");
        });
    }

    private static Task InputAndOutput(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            var model = new S7SlaveModel();
            model.Inputs[0] = 0x01;
            await using var slave = StartSlave(new PtyMasterStream(pty), model);

            await using var conn = Open(SerialChannel(pty), Plc());

            var input = await conn.ReadAsync(new[] { Bit("i", "i:0.0") }, t.Ct);
            t.Equal(QualityType.Normal, input[0].Quality, $"input quality: {input[0].Error}");
            t.Equal(true, input[0].Value!.AsBool(), "I0.0 reads the process image");

            var output = Bit("q", "q:0.0");
            var written = await conn.WriteAsync(
                new[] { new WriteCommand(output, DataValue.Boolean(true)) }, t.Ct);
            t.Ok(written[0].Ok, $"output write accepted ({written[0].Error})");
            t.Equal((byte)0x01, model.Outputs[0], "Q0.0 wrote the process image");

            // 输入区由过程映像驱动，外部写一律拒绝（与真实 CPU 一致）。
            var rejected = await conn.WriteAsync(
                new[] { new WriteCommand(Bit("i", "i:0.0"), DataValue.Boolean(false)) }, t.Ct);
            t.Ok(!rejected[0].Ok, "writing an input bit is refused by the slave");
        });
    }

    private static Task AnalogWord(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            var model = new S7SlaveModel();
            model.AnalogInputs[0] = 0x00;
            model.AnalogInputs[1] = 0x64;
            await using var slave = StartSlave(new PtyMasterStream(pty), model);

            await using var conn = Open(SerialChannel(pty), Plc());
            var samples = await conn.ReadAsync(new[] { U16("ai", "aiw:0") }, t.Ct);

            t.Equal(QualityType.Normal, samples[0].Quality, $"quality: {samples[0].Error}");
            t.Equal(100d, samples[0].Value!.AsNumber(), "AIW0 = 100 through area 0x06");
        });
    }

    private static Task ReadLimitBoundary(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            var model = new S7SlaveModel();
            for (var i = 0; i < 208; i++) V(model)[i] = (byte)i;
            await using var slave = StartSlave(new PtyMasterStream(pty), model);

            await using var conn = Open(SerialChannel(pty), Plc());

            // 208 字节正好是 PPI 单帧读上限（ByteArray 的 Length 是「字」，104 字 = 208 字节）。
            var ok = await conn.ReadAsync(new[] { Bytes("big", "v:0", 104) }, t.Ct);
            t.Equal(QualityType.Normal, ok[0].Quality, $"208 bytes fit in one frame: {ok[0].Error}");
            var payload = Convert.FromBase64String(ok[0].Value!.Text!);
            t.Equal(208, payload.Length, "the whole 208-byte payload came back");
            t.Equal((byte)207, payload[207], "the last byte of the payload matches the seed");

            // 210 字节超上限：不发帧，逐点标坏并点名上限。
            var before = model.RequestCount;
            var tooBig = await conn.ReadAsync(new[] { Bytes("bigger", "v:0", 105) }, t.Ct);
            t.Equal(QualityType.DataTypeError, tooBig[0].Quality, "an over-limit point is a data-type error");
            t.Contains(tooBig[0].Error ?? "", "208", "the message names the limit");
            t.Equal(before, model.RequestCount, "the over-limit point is refused before sending");
        });
    }

    /// <summary>
    /// 从站两段式的第一步必须是 <c>E5</c>：先确认收到，再等主站确认，最后才给数据。
    /// 与下面的一阶段用例配对，钉住 <see cref="PpiStreamSlave.TwoPhase"/> 这个开关。
    /// </summary>
    private static Task SlaveTwoPhaseStartsWithE5(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new S7SlaveModel();
            V(model)[100] = 0x12;
            V(model)[101] = 0x34;

            var (client, slave) = await OpenPairAsync(t, model, twoPhase: true);
            await using (slave)
            {
                using (client)
                {
                    var stream = client.GetStream();
                    await stream.WriteAsync(JobReadVw100(), t.Ct);

                    var head = new byte[1];
                    await stream.ReadExactlyAsync(head, t.Ct);
                    t.Equal((byte)0xE5, head[0], "a two-phase slave acknowledges the job with E5");

                    // 主站确认后从站才执行并回数据帧。
                    await stream.WriteAsync(PpiFrame.EncodeConfirm(2, 0), t.Ct);
                    var dataHead = new byte[1];
                    await stream.ReadExactlyAsync(dataHead, t.Ct);
                    t.Equal((byte)0x68, dataHead[0], "after the confirm it sends the 0x68 data frame");
                }
            }
        });
    }

    /// <summary>一阶段从站：收到作业帧直接回数据帧，不发 <c>E5</c>、不等确认。</summary>
    private static Task SlaveOnePhaseStartsWithData(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new S7SlaveModel();
            V(model)[100] = 0x12;
            V(model)[101] = 0x34;

            var (client, slave) = await OpenPairAsync(t, model, twoPhase: false);
            await using (slave)
            {
                using (client)
                {
                    var stream = client.GetStream();
                    await stream.WriteAsync(JobReadVw100(), t.Ct);

                    var head = new byte[1];
                    await stream.ReadExactlyAsync(head, t.Ct);
                    t.Equal((byte)0x68, head[0], "a one-phase slave answers with the data frame directly");
                }
            }
        });
    }

    private static Task OnePhaseSlave(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();
            var model = new S7SlaveModel();
            V(model)[100] = 0x12;
            V(model)[101] = 0x34;
            // 一阶段从站：收到作业帧直接回数据帧，不发 E5、不等确认。
            await using var slave = StartSlave(new PtyMasterStream(pty), model, twoPhase: false);

            await using var conn = Open(SerialChannel(pty), Plc());
            var samples = await conn.ReadAsync(new[] { U16("w", "v:100") }, t.Ct);

            t.Equal(QualityType.Normal, samples[0].Quality, $"quality: {samples[0].Error}");
            t.Equal(4660d, samples[0].Value!.AsNumber(), "a one-phase slave is still read correctly");
        });
    }

    private static Task TcpLoopback(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var listener = new TcpListener(IPAddress.Loopback, 0);
            listener.Start();
            var port = ((IPEndPoint)listener.LocalEndpoint).Port;

            var model = new S7SlaveModel();
            V(model)[100] = 0x12;
            V(model)[101] = 0x34;

            using var cts = CancellationTokenSource.CreateLinkedTokenSource(t.Ct);
            TcpClient? client = null;
            PpiStreamSlave? slave = null;
            var accept = Task.Run(async () =>
            {
                client = await listener.AcceptTcpClientAsync(cts.Token).ConfigureAwait(false);
                slave = new PpiStreamSlave(client.GetStream(), model);
                slave.Start();
            }, cts.Token);

            await using var conn = Open(TcpChannel(port), Plc());
            var samples = await conn.ReadAsync(new[] { U16("w", "v:100") }, t.Ct);
            t.Equal(QualityType.Normal, samples[0].Quality, $"quality: {samples[0].Error}");
            t.Equal(4660d, samples[0].Value!.AsNumber(), "VW100 reads back over TCP (serial-server form)");

            await accept.ConfigureAwait(false);
            client?.Dispose();
            if (slave is not null) await slave.DisposeAsync();
            listener.Stop();
        });
    }

    /// <summary>读 VW100 的完整作业帧（站号 2、主站 0）。</summary>
    private static byte[] JobReadVw100()
        => PpiFrame.EncodeRead(
            S7Read.BuildRequest(0, new[] { new S7ReadItem(PpiAddress.Parse(PointAddress.Register("v", 100)), 2, false) }),
            2, 0);

    /// <summary>在环回 TCP 上开一对「测试端 ↔ 从站」，用来直接观察链路层第一个字节。</summary>
    private static async Task<(TcpClient Client, PpiStreamSlave Slave)> OpenPairAsync(
        TestContext t, S7SlaveModel model, bool twoPhase)
    {
        using var listener = new TcpListener(IPAddress.Loopback, 0);
        listener.Start();
        var port = ((IPEndPoint)listener.LocalEndpoint).Port;

        var client = new TcpClient();
        var connect = client.ConnectAsync(IPAddress.Loopback, port, t.Ct);
        var server = await listener.AcceptTcpClientAsync(t.Ct);
        await connect;

        var slave = new PpiStreamSlave(server.GetStream(), model, twoPhase: twoPhase);
        slave.Start();
        return (client, slave);
    }

    private static Task RunAsync(Func<Task> body) => body();
}
