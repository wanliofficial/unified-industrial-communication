using System.Net;
using System.Net.Sockets;
using Uic.Codec.Mitsubishi;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Mitsubishi;
using Uic.Sim.Mitsubishi;

namespace Uic.Tests;

/// <summary>
/// 三菱 MC 3E 主站 ↔ 内置从站回环。
///
/// 走真 TCP 与真驱动（<c>MitsubishiFactory → MitsubishiDaq → DaqSession</c>），而不是
/// 假的字节流：这样「无握手、每帧自含站参数」「窗口合并/切分」「逐点失败粒度」
/// 「断线重连」都走生产路径。MC 最典型的坏法不是编解码错，而是「窗口把不该合并的
/// 点合成一帧」「一个越界点拖垮整窗」这类分帧问题，只有真回环能钉住。
/// </summary>
internal static class McLoopbackTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("mc/probe_establishes_full_session", ProbeEstablishesSession));
        tests.Add(new TestCase("mc/read_word_registers", ReadWordRegisters));
        tests.Add(new TestCase("mc/read_mixed_word_and_bit_devices", ReadMixedWordAndBit));
        tests.Add(new TestCase("mc/read_word_bit", ReadWordBit));
        tests.Add(new TestCase("mc/write_then_read_back", WriteThenReadBack));
        tests.Add(new TestCase("mc/write_bit_toggles_only_that_bit", WriteBitTogglesOnlyThatBit));
        tests.Add(new TestCase("mc/write_word_bit_preserves_neighbours", WriteWordBitPreservesNeighbours));
        tests.Add(new TestCase("mc/bool_without_bit_is_rejected", BoolWithoutBitIsRejected));
        tests.Add(new TestCase("mc/wrong_type_for_device_is_rejected", WrongTypeForDeviceIsRejected));
        tests.Add(new TestCase("mc/out_of_range_is_address_error", OutOfRangeIsAddressError));
        tests.Add(new TestCase("mc/array_point_reads_all_elements", ArrayPointReadsAllElements));
        tests.Add(new TestCase("mc/many_words_split_into_windows", ManyWordsSplitIntoWindows));
        tests.Add(new TestCase("mc/oversized_single_point_names_limit", OversizedSinglePointNamesLimit));
        tests.Add(new TestCase("mc/silent_slave_times_out", SilentSlaveTimesOut));
        tests.Add(new TestCase("mc/reconnect_after_peer_closes", ReconnectAfterPeerCloses));
        tests.Add(new TestCase("mc/label_out_of_range_is_rejected", LabelOutOfRangeIsRejected));
        tests.Add(new TestCase("mc/devices_do_not_share_a_session", DevicesDoNotShareASession));
        tests.Add(new TestCase("mc/ascii_read_word_and_bit", AsciiReadWordAndBit));
        tests.Add(new TestCase("mc/ascii_write_then_read_back", AsciiWriteThenReadBack));
        tests.Add(new TestCase("mc/ascii_out_of_range_is_address_error", AsciiOutOfRangeIsAddressError));
        tests.Add(new TestCase("mc/ascii_driver_rejects_binary_port", AsciiDriverRejectsBinaryPort));
        tests.Add(new TestCase("mc/keyence_binary_read_write", KeyenceBinaryReadWrite));
        tests.Add(new TestCase("mc/keyence_ascii_read_write", KeyenceAsciiReadWrite));
        tests.Add(new TestCase("mc/panasonic_reads_dt_and_r_bits", PanasonicReadsDtAndRelayBits));
        tests.Add(new TestCase("mc/panasonic_writes_relay_bit", PanasonicWritesRelayBit));
        tests.Add(new TestCase("mc/panasonic_bit_region_word_rejected", PanasonicBitRegionWordRejected));
    }

    private static (Channel Channel, Device Device) Setup(
        int port, string id = "plc-1", Dictionary<string, string>? labels = null, int connectTimeoutMs = 2000,
        string protocol = "mitsubishi-mc-3e") => (
        new Channel
        {
            Id = "mc-ch",
            Protocol = protocol,
            Transport = "tcp",
            Host = "127.0.0.1",
            Port = port,
            Timeout = TimeSpan.FromMilliseconds(900),
            ConnectTimeout = TimeSpan.FromMilliseconds(connectTimeoutMs),
            MaxConcurrency = 1,
        },
        new Device
        {
            Id = id,
            ChannelId = "mc-ch",
            Interval = TimeSpan.FromMilliseconds(200),
            Timeout = TimeSpan.FromMilliseconds(600),
            Labels = labels ?? new Dictionary<string, string>(StringComparer.Ordinal),
            Points = new List<Point>(),
        });

    private static DaqSession Open(Channel channel, Device device)
    {
        // 与生产注册表同一条路径：协议名 → (厂商表, 编码) → 对应的工厂实例。
        var dialect = McProtocols.Resolve(channel.Protocol);
        return new(new MitsubishiFactory(dialect.Profile, dialect.Encoding).Create(device, channel), channel.Protocol);
    }

    private static async Task<McTcpSlaveServer> StartSlaveAsync(
        McSlaveModel model, McEncoding encoding = McEncoding.Binary)
    {
        var server = new McTcpSlaveServer(IPAddress.Loopback, 0, model, encoding);
        server.Start();
        await Task.Yield();
        return server;
    }

    private const string AsciiProtocol = "mitsubishi-mc-3e-ascii";

    // 点位构造：字点 Length 是寄存器数（UInt16=1、Int32=2），Count 是元素数。
    private static PointRef Word(string id, string area, int offset) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset)), DataType.UInt16, DataFormat.ABCD, 1);

    private static PointRef DWord(string id, string area, int offset) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset)), DataType.Int32, DataFormat.CDAB, 2);

    private static PointRef WordArray(string id, string area, int offset, int count) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset)), DataType.UInt16, DataFormat.ABCD, count, count);

    private static PointRef WordBit(string id, string area, int offset, int bit) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset, bit)), DataType.Bool, DataFormat.ABCD, 1);

    private static PointRef BitDevice(string id, string area, int offset) =>
        new(id, AddressText.Format(PointAddress.Register(area, offset)), DataType.Bool, DataFormat.ABCD, 1);

    // 软元件码是 ushort：3E 的码 1 字节，1E 的码 2 字节 ASCII。
    private static ushort Code(string name) =>
        McAddress.TryResolve(name, out var device) ? device.Code : throw new InvalidOperationException(name);

    private static ushort Code(McProfile profile, string name) =>
        profile.TryResolve(name, out var device) ? device.Code : throw new InvalidOperationException(name);

    private static Task ProbeEstablishesSession(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            await using var conn = Open(channel, device);

            // 探活必须打通整条读路径（分帧 + 端码 + 值解码），而不只是建个 TCP。
            await conn.ProbeAsync(t.Ct);
            t.Ok(model.RequestCount >= 1, $"the probe exchanged at least one frame (requests: {model.RequestCount})");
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
            t.Equal(4660d, byId["a"].Value!.AsNumber(), "D100 = 0x1234");
            t.Equal(22136d, byId["b"].Value!.AsNumber(), "D101 = 0x5678");
            foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality");

            // 两个首尾相接的字点合成一帧，不该各发一次。
            t.Equal(1, model.RequestCount, "contiguous words share one request");
        });
    }

    private static Task ReadMixedWordAndBit(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var d = Code("D");
            var m = Code("M");
            model.SeedWord(d, 10, 42);
            model.SeedBit(m, 0, true);
            model.SeedBit(m, 1, false);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = new[]
            {
                Word("d", "D", 10),
                BitDevice("m0", "M", 0),
                BitDevice("m1", "M", 1),
            };

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(42d, byId["d"].Value!.AsNumber(), "D10 as a word");
            t.Equal(true, byId["m0"].Value!.Bool, "M0 on");
            t.Equal(false, byId["m1"].Value!.Bool, "M1 off");

            // 字设备与位设备必须分成两帧（不同子命令），不能混为一窗。
            t.Equal(2, model.RequestCount, "word and bit devices use separate frames");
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
            var points = new[] { WordBit("b3", "D", 20, 3), WordBit("b2", "D", 20, 2) };

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(true, byId["b3"].Value!.Bool, "D20.3 is set");
            t.Equal(false, byId["b2"].Value!.Bool, "D20.2 is clear");
        });
    }

    private static Task WriteThenReadBack(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var d = Code("D");
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var point = DWord("setpoint", "D", 50);

            await using var conn = Open(channel, device);
            var writes = await conn.WriteAsync(
                new[] { new WriteCommand(point, DataValue.Number(DataType.Int32, 0x12345678)) }, t.Ct);

            t.Equal(1, writes.Count, "one result");
            t.Ok(writes[0].Ok, $"write accepted ({writes[0].Error})");
            t.Equal(QualityType.Normal, writes[0].Quality, "write quality");

            // 从站内存必须真的改了，且是三菱的「低字在前」布局：
            // 0x12345678 → D50 = 0x5678（低字）、D51 = 0x1234（高字）。
            t.Equal((ushort)0x5678, model.WordAt(d, 50), "D50 holds the low word");
            t.Equal((ushort)0x1234, model.WordAt(d, 51), "D51 holds the high word");

            var samples = await conn.ReadAsync(new[] { point }, t.Ct);
            t.Equal(305419896d, samples[0].Value!.AsNumber(), "read back the written 32-bit value");
        });
    }

    private static Task WriteBitTogglesOnlyThatBit(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var m = Code("M");
            model.SeedBit(m, 0, true);
            model.SeedBit(m, 1, true);
            model.SeedBit(m, 2, true);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var point = BitDevice("flag", "M", 1);

            await using var conn = Open(channel, device);
            var writes = await conn.WriteAsync(
                new[] { new WriteCommand(point, DataValue.Boolean(false)) }, t.Ct);

            t.Ok(writes[0].Ok, $"write accepted ({writes[0].Error})");
            t.Equal(false, model.BitAt(m, 1), "M1 was cleared");
            t.Equal(true, model.BitAt(m, 0), "M0 is untouched");
            t.Equal(true, model.BitAt(m, 2), "M2 is untouched");
        });
    }

    private static Task WriteWordBitPreservesNeighbours(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var d = Code("D");
            model.SeedWord(d, 30, 0b1111_1111);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var point = WordBit("bit2", "D", 30, 2);

            await using var conn = Open(channel, device);
            var writes = await conn.WriteAsync(
                new[] { new WriteCommand(point, DataValue.Boolean(false)) }, t.Ct);

            t.Ok(writes[0].Ok, $"write accepted ({writes[0].Error})");

            // 写 .bit 是读-改-写：只清 bit2，其余七位原样写回。
            t.Equal((ushort)0b1111_1011, model.WordAt(d, 30), "only bit 2 was cleared");
        });
    }

    private static Task BoolWithoutBitIsRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);

            // 字设备上的 bool 不带 .bit：读回来只能是「整字是否为 0」，那种猜测必须拒绝。
            var point = new PointRef(
                "bad", AddressText.Format(PointAddress.Register("D", 0)), DataType.Bool, DataFormat.ABCD, 1);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(1, samples.Count, "one sample");
            t.Equal(QualityType.DataTypeError, samples[0].Quality, "a bool on a word device needs a .bit");
            t.Contains(samples[0].Error ?? string.Empty, ".bit", "the message says what is missing");
            t.Equal(0, model.RequestCount, "a configuration error never reaches the wire");
        });
    }

    private static Task WrongTypeForDeviceIsRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);

            // 位设备必须按 bool 读。
            var nonBool = new PointRef(
                "bad", AddressText.Format(PointAddress.Register("M", 10)), DataType.UInt16, DataFormat.ABCD, 1);
            // 位设备不接受 .bit 后缀（它本身就是一位）。
            var withBit = new PointRef(
                "bad2", AddressText.Format(PointAddress.Register("M", 10, 2)), DataType.Bool, DataFormat.ABCD, 1);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { nonBool, withBit }, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(QualityType.DataTypeError, byId["bad"].Quality, "a bit device must be bool");
            t.Contains(byId["bad"].Error ?? string.Empty, "must be bool", "the message names the type rule");
            t.Equal(QualityType.DataTypeError, byId["bad2"].Quality, "a bit device takes no .bit suffix");
            t.Contains(byId["bad2"].Error ?? string.Empty, ".bit", "the message explains the .bit rejection");
            t.Equal(0, model.RequestCount, "both are configuration errors, no frame sent");
        });
    }

    private static Task OutOfRangeIsAddressError(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);

            // 越过从站区大小（8192）：从站回 0xC056（起始软元件越界），必须落成
            // DataTypeError 而不是 Exception——「点表写错」与「链路故障」的分野。
            var point = Word("missing", "D", 9000);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(1, samples.Count, "the failing point still yields a sample");
            t.Equal(QualityType.DataTypeError, samples[0].Quality,
                "an out-of-range address is a configuration problem");
            t.Ok(samples[0].Value is null, "a bad sample carries no value");
            t.Contains(samples[0].Error ?? string.Empty, "C056", "the raw end code is preserved");
        });
    }

    private static Task ArrayPointReadsAllElements(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var d = Code("D");
            model.SeedWord(d, 200, 10);
            model.SeedWord(d, 201, 11);
            model.SeedWord(d, 202, 12);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);

            // 3 个 uint16 的定长数组：占 3 个寄存器，读回 3 个元素。
            var point = WordArray("arr", "D", 200, 3);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            var value = samples[0].Value!;
            t.Ok(value.Array is not null, "the value is an array");
            t.Equal(3, value.Array!.Count, "three elements");
            t.Equal(10d, value.Array![0], "element 0");
            t.Equal(11d, value.Array![1], "element 1");
            t.Equal(12d, value.Array![2], "element 2");
        });
    }

    private static Task ManyWordsSplitIntoWindows(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var d = Code("D");
            const int count = 500; // > 480 上限，必然切两窗
            for (var i = 0; i < count; i++) model.SeedWord(d, i, (ushort)i);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);
            var points = Enumerable.Range(0, count).Select(i => Word($"p{i}", "D", i)).ToArray();

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(points, t.Ct);

            t.Equal(count, samples.Count, "every point yields a sample");
            foreach (var s in samples)
                t.Equal(QualityType.Normal, s.Quality, $"{s.PointId}: quality ({s.Error})");

            t.Equal(count - 1d, samples[^1].Value!.AsNumber(), "the last point is D499");

            // 500 字 → 480 + 20 两帧；超过一帧上限必须切窗，不能整窗失败。
            t.Equal(2, model.RequestCount, "the driver split the window at the 480-word limit");
        });
    }

    private static Task OversizedSinglePointNamesLimit(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port);

            // 单点就要 481 个字：切不动（窗口无法覆盖一个超过上限的点），只能点名失败。
            var point = new PointRef(
                "big", AddressText.Format(PointAddress.Register("D", 0)), DataType.UInt16, DataFormat.ABCD,
                McConstants.MaxReadWords + 1, McConstants.MaxReadWords + 1);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(1, samples.Count, "one sample");
            t.Equal(QualityType.DataTypeError, samples[0].Quality, "an unsplittable point is a configuration error");
            t.Contains(samples[0].Error ?? string.Empty, "480", "the error names the 480-word read limit");
            t.Equal(0, model.RequestCount, "an oversized point never reaches the wire");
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
                // 读超时取 ConnectTimeout；调小它，让「建会话 + 重试一次」在几秒内返回。
                var (channel, device) = Setup(((IPEndPoint)listener.LocalEndpoint).Port, connectTimeoutMs: 700);
                var point = Word("p", "D", 0);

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
            var model = new McSlaveModel();
            model.SeedWord(Code("D"), 0, 42);

            var first = await StartSlaveAsync(model);
            var port = first.Port;

            var (channel, device) = Setup(port);
            var point = Word("p", "D", 0);

            await using var conn = Open(channel, device);
            var before = await conn.ReadAsync(new[] { point }, t.Ct);
            t.Equal(42d, before[0].Value!.AsNumber(), "first session reads 42");

            // 从站整个消失：会话失效后下一次读必须自己重建（MC 无握手，靠重连兜底）。
            await first.DisposeAsync();

            var second = new McTcpSlaveServer(IPAddress.Loopback, port, model);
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
                    $"the driver rebuilt the MC session ({clock.ElapsedMilliseconds}ms, last error: {after[0].Error})");
                t.Equal(42d, after[0].Value!.AsNumber(), "same value over the new session");
            }
        });
    }

    private static Task LabelOutOfRangeIsRejected(TestContext t)
    {
        // 每条越界标签都点名是哪个、错在哪；消息带范围，运维一眼能定位。
        foreach (var (key, value, range) in new[]
                 {
                     ("networkNo", "256", "0..255"),
                     ("pcNo", "300", "0..255"),
                     ("ioNo", "70000", "0..65535"),
                     ("stationNo", "-1", "0..255"),
                     ("monitorTimer", "70000", "0..65535"),
                 })
        {
            var ex = t.Throws<DriverException>(
                () => Open(Setup(0, labels: new() { [key] = value }).Channel,
                           Setup(0, labels: new() { [key] = value }).Device),
                $"labels.{key}={value} 越界被拒");
            t.Equal(ErrorKind.Unsupported, ex.Kind, $"labels.{key} 越界报 Unsupported，不当成通讯故障");
            t.Contains(ex.Message, $"labels.{key}", "消息点名是哪个标签");
            t.Contains(ex.Message, range, "消息给出合法范围");
        }

        // 边界值本身合法：构造不应抛（Open 是懒连接，构造成功不等于已连上 PLC）。
        foreach (var (network, pc, io) in new[] { (0, 0, 0), (255, 255, 65535), (1, 255, 1023) })
        {
            var labels = new Dictionary<string, string>
            {
                ["networkNo"] = network.ToString(),
                ["pcNo"] = pc.ToString(),
                ["ioNo"] = io.ToString(),
            };
            var (ch, dev) = Setup(0, labels: labels);
            t.Ok(Open(ch, dev) is not null, $"network={network} pc={pc} io={io} 边界值应被接受");
        }

        return Task.CompletedTask;
    }

    private static Task DevicesDoNotShareASession(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            await using var server = await StartSlaveAsync(model);

            var channel = Setup(server.Port).Channel;
            var deviceA = Setup(server.Port, id: "plc-a").Device;
            var deviceB = Setup(server.Port, id: "plc-b").Device;
            var deviceA2 = Setup(server.Port, id: "plc-a").Device;

            var daqA = new MitsubishiFactory().Create(deviceA, channel);
            var daqB = new MitsubishiFactory().Create(deviceB, channel);
            var daqA2 = new MitsubishiFactory().Create(deviceA2, channel);

            try
            {
                // 两台设备同地址不同 DeviceId：必须各持一条会话，否则「每设备串行采集」被破坏成抢连接。
                t.Ok(!ReferenceEquals(daqA, daqB), "distinct devices never share an IDaq instance");
                // 同一份配置值：必须复用，否则每轮采集都重连一次。
                t.Ok(ReferenceEquals(daqA, daqA2), "the same device config reuses its IDaq instance");

                // 两条会话都要能各自读通。
                await using var connA = new DaqSession(daqA, channel.Protocol);
                var samples = await connA.ReadAsync(new[] { Word("p", "D", 0) }, t.Ct);
                t.Equal(QualityType.Normal, samples[0].Quality, "device A reads over its own session");
            }
            finally
            {
                await daqB.DisposeAsync();
                await daqA2.DisposeAsync();
            }
        });
    }

    // ── ASCII 3E ────────────────────────────────────────────────────────
    //
    // ASCII 与二进制共用同一份驱动/窗口/解码，差异只在 codec。这里走真 TCP，
    // 钉住「ASCII 主站 ↔ ASCII 从站」确实能跑通同一套点位语义；单测已经证明
    // 两侧的字符格式对得上，回环证明的是装配与分发没错（协议名 → 编码 → 端口）。

    private static Task AsciiReadWordAndBit(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var d = Code("D");
            var m = Code("M");
            model.SeedWord(d, 100, 0x1234);
            model.SeedWord(d, 101, 0x5678);
            model.SeedBit(m, 0, true);
            model.SeedBit(m, 1, false);
            await using var server = await StartSlaveAsync(model, McEncoding.Ascii);

            var (channel, device) = Setup(server.Port, protocol: AsciiProtocol);
            var points = new[]
            {
                Word("a", "D", 100),
                Word("b", "D", 101),
                BitDevice("m0", "M", 0),
                BitDevice("m1", "M", 1),
            };

            await using var conn = Open(channel, device);
            await conn.ProbeAsync(t.Ct);

            var samples = await conn.ReadAsync(points, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(4, samples.Count, "one sample per point over ASCII");
            t.Equal(4660d, byId["a"].Value!.AsNumber(), "D100 = 0x1234");
            t.Equal(22136d, byId["b"].Value!.AsNumber(), "D101 = 0x5678");
            t.Equal(true, byId["m0"].Value!.Bool, "M0 on");
            t.Equal(false, byId["m1"].Value!.Bool, "M1 off");
            foreach (var s in samples)
                t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality ({s.Error})");

            // 探活读 1 字 + 字窗 1 帧 + 位窗 1 帧 = 3 帧，说明窗口语义没被编码改变。
            t.Equal(3, model.RequestCount, "probe plus one word window plus one bit window");
        });
    }

    private static Task AsciiWriteThenReadBack(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var d = Code("D");
            var m = Code("M");
            await using var server = await StartSlaveAsync(model, McEncoding.Ascii);

            var (channel, device) = Setup(server.Port, protocol: AsciiProtocol);
            var point = DWord("setpoint", "D", 50);
            var flag = BitDevice("flag", "M", 3);

            await using var conn = Open(channel, device);
            var writes = await conn.WriteAsync(new[]
            {
                new WriteCommand(point, DataValue.Number(DataType.Int32, 0x12345678)),
                new WriteCommand(flag, DataValue.Boolean(true)),
            }, t.Ct);

            t.Equal(2, writes.Count, "one result per write");
            foreach (var w in writes) t.Ok(w.Ok, $"write accepted ({w.Error})");

            // ASCII 的「每字 4 字符高位在前」必须还原成三菱低字在前的内存布局。
            t.Equal((ushort)0x5678, model.WordAt(d, 50), "D50 holds the low word");
            t.Equal((ushort)0x1234, model.WordAt(d, 51), "D51 holds the high word");
            t.Equal(true, model.BitAt(m, 3), "M3 was set");

            var samples = await conn.ReadAsync(new[] { point, flag }, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            t.Equal(305419896d, byId["setpoint"].Value!.AsNumber(), "read back the 32-bit value");
            t.Equal(true, byId["flag"].Value!.Bool, "read back the written bit");
        });
    }

    private static Task AsciiOutOfRangeIsAddressError(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            await using var server = await StartSlaveAsync(model, McEncoding.Ascii);

            var (channel, device) = Setup(server.Port, protocol: AsciiProtocol);
            var point = Word("missing", "D", 9000);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            // 端码在 ASCII 里是 4 个字符，但分类必须与二进制完全一致：点表问题 ≠ 链路问题。
            t.Equal(QualityType.DataTypeError, samples[0].Quality,
                "an out-of-range address is a configuration problem over ASCII too");
            t.Contains(samples[0].Error ?? string.Empty, "C056", "the raw end code is preserved");
            t.Contains(samples[0].Error ?? string.Empty, "mc-3e-ascii",
                "the error names the ASCII encoding, not the binary one");
        });
    }

    private static Task AsciiDriverRejectsBinaryPort(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 二进制从站口收到 ASCII 文本：分帧长度按二进制读出来是天文数字，只能断开。
            // 驱动必须报链路失败，而不是把「D000…」当成数据静默解出 0。
            // 这一条同时钉住「不做首字节自动识别」：配置错要暴露成故障。
            var model = new McSlaveModel();
            model.SeedWord(Code("D"), 0, 42);
            await using var binaryServer = await StartSlaveAsync(model, McEncoding.Binary);

            var (channel, device) = Setup(binaryServer.Port, protocol: AsciiProtocol);
            var point = Word("p", "D", 0);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { point }, t.Ct);

            t.Equal(1, samples.Count, "one sample");
            t.Equal(QualityType.Exception, samples[0].Quality, "a mis-wired encoding is a link failure");
            t.Ok(samples[0].Value is null, "no value is fabricated from a foreign frame");
            t.Equal(0, model.RequestCount, "the binary slave never accepted the ASCII frame");
        });
    }

    // ── 基恩士 / 松下（同一帧层，不同软元件表）───────────────────────────
    //
    // 帧层与三菱完全同源（McProfileTests 已逐字节证明），回环要证明的是另一半：
    // 「协议名 → 表 → 设备码」在真 TCP 上确实落到从站的同一个内存里，且松下的
    // 「字号.位号」真的折成了绝对位。点表跨厂商抄错必须当场被拒，不发帧。

    private static Task KeyenceBinaryReadWrite(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var d = Code(McProfiles.Keyence, "D");
            var m = Code(McProfiles.Keyence, "M");
            model.SeedWord(d, 100, 0x1234);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port, protocol: "keyence-mc-3e");
            var word = Word("w", "D", 100);
            var flag = BitDevice("flag", "M", 10);
            // S 是三菱表里有、KV 手册没有的区域：发上去只会换回 C05C，提前拒绝更可读。
            var foreign = Word("s", "S", 10);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { word, flag, foreign }, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(4660d, byId["w"].Value!.AsNumber(), "Keyence D100 = 0x1234");
            t.Equal(QualityType.Normal, byId["w"].Quality, "the word read is normal");
            t.Equal(false, byId["flag"].Value!.Bool, "M10 starts clear");
            t.Equal(QualityType.DataTypeError, byId["s"].Quality, "S is not a Keyence device");
            t.Contains(byId["s"].Error ?? string.Empty, "keyence", "the message names the vendor table");
            t.Equal(2, model.RequestCount,
                "one word window + one bit window; the bad name never reaches the wire");

            var writes = await conn.WriteAsync(new[] { new WriteCommand(flag, DataValue.Boolean(true)) }, t.Ct);
            t.Ok(writes[0].Ok, $"bit write accepted ({writes[0].Error})");
            t.Equal(true, model.BitAt(m, 10), "M10 was set through the Keyence table");

            var back = await conn.ReadAsync(new[] { word, flag }, t.Ct);
            var backById = back.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            t.Equal(4660d, backById["w"].Value!.AsNumber(), "word survives the round trip");
            t.Equal(true, backById["flag"].Value!.Bool, "the written bit reads back");
        });
    }

    private static Task KeyenceAsciiReadWrite(TestContext t)
    {
        return RunAsync(async () =>
        {
            // 「表 × 编码」是两维：基恩士的 ASCII 口用的是同一张 KV 表，只是写成十六进制文本。
            var model = new McSlaveModel();
            var d = Code(McProfiles.Keyence, "D");
            var m = Code(McProfiles.Keyence, "M");
            model.SeedWord(d, 100, 0x5678);
            await using var server = await StartSlaveAsync(model, McEncoding.Ascii);

            var (channel, device) = Setup(server.Port, protocol: "keyence-mc-3e-ascii");
            var word = Word("w", "D", 100);
            var flag = BitDevice("flag", "M", 7);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { word, flag }, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(22136d, byId["w"].Value!.AsNumber(), "Keyence ASCII D100 = 0x5678");
            t.Equal(false, byId["flag"].Value!.Bool, "M7 starts clear");

            var writes = await conn.WriteAsync(new[] { new WriteCommand(flag, DataValue.Boolean(true)) }, t.Ct);
            t.Ok(writes[0].Ok, $"bit write accepted over ASCII ({writes[0].Error})");
            t.Equal(true, model.BitAt(m, 7), "M7 was set through the ASCII frame");

            var back = await conn.ReadAsync(new[] { word, flag }, t.Ct);
            var backById = back.ToDictionary(s => s.PointId, StringComparer.Ordinal);
            t.Equal(22136d, backById["w"].Value!.AsNumber(), "word survives the ASCII round trip");
            t.Equal(true, backById["flag"].Value!.Bool, "the written bit reads back over ASCII");
        });
    }

    private static Task PanasonicReadsDtAndRelayBits(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var dt = Code(McProfiles.Panasonic, "DT");
            var r = Code(McProfiles.Panasonic, "R");
            model.SeedWord(dt, 100, 0x1234);

            // 位区是「字号.位号」，线上是绝对位：R0.10 → 10，R10.10 → 170。
            // 把三处种成不同的值：把 170 错算成 10（忘了 ×16）或 20（字号+位号）都会立刻露馅。
            model.SeedBit(r, 10, true);
            model.SeedBit(r, 20, true);
            model.SeedBit(r, 170, false);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port, protocol: "panasonic-mc-3e");
            var word = Word("dt", "DT", 100);
            var low = WordBit("low", "R", 0, 10);    // 绝对位 10
            var high = WordBit("high", "R", 10, 10); // 绝对位 170

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { word, low, high }, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            foreach (var s in samples)
                t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality ({s.Error})");

            t.Equal(4660d, byId["dt"].Value!.AsNumber(), "DT100 = 0x1234 (code 0xA8)");
            t.Equal(true, byId["low"].Value!.Bool, "R0.10 reads absolute bit 10");
            t.Equal(false, byId["high"].Value!.Bool, "R10.10 reads absolute bit 170, not bit 10");

            // 字窗 1 帧 + 两个不相邻的位窗各 1 帧（字号 0 与 10 折成绝对位后不连续）。
            t.Equal(3, model.RequestCount, "one word window and two bit windows");
        });
    }

    private static Task PanasonicWritesRelayBit(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            var r = Code(McProfiles.Panasonic, "R");
            model.SeedBit(r, 169, true);
            model.SeedBit(r, 170, false);
            model.SeedBit(r, 171, true);
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port, protocol: "panasonic-mc-3e");
            var relay = WordBit("relay", "R", 10, 10); // 绝对位 170

            await using var conn = Open(channel, device);
            var on = await conn.WriteAsync(new[] { new WriteCommand(relay, DataValue.Boolean(true)) }, t.Ct);
            t.Ok(on[0].Ok, $"write accepted ({on[0].Error})");
            t.Equal(true, model.BitAt(r, 170), "absolute bit 170 was set");

            // 相邻位是「字内其它位」，写一个位不能顺手翻动它们。
            t.Equal(true, model.BitAt(r, 169), "bit 169 is untouched");
            t.Equal(true, model.BitAt(r, 171), "bit 171 is untouched");

            var off = await conn.WriteAsync(new[] { new WriteCommand(relay, DataValue.Boolean(false)) }, t.Ct);
            t.Ok(off[0].Ok, $"second write accepted ({off[0].Error})");
            t.Equal(false, model.BitAt(r, 170), "absolute bit 170 was cleared");
            t.Equal(true, model.BitAt(r, 169), "neighbours survive the second write");
            t.Equal(true, model.BitAt(r, 171), "neighbours survive the second write");

            var samples = await conn.ReadAsync(new[] { relay }, t.Ct);
            t.Equal(false, samples[0].Value!.Bool, "read back the cleared relay");
        });
    }

    private static Task PanasonicBitRegionWordRejected(TestContext t)
    {
        return RunAsync(async () =>
        {
            var model = new McSlaveModel();
            await using var server = await StartSlaveAsync(model);

            var (channel, device) = Setup(server.Port, protocol: "panasonic-mc-3e");

            // 位区在本版只有 bool 单点语义：不做「16 点当 1 字」的批量读。
            var noBit = Word("nobit", "R", 100);
            var nonBool = new PointRef(
                "nonbool", AddressText.Format(PointAddress.Register("R", 100, 3)),
                DataType.UInt16, DataFormat.ABCD, 1);

            await using var conn = Open(channel, device);
            var samples = await conn.ReadAsync(new[] { noBit, nonBool }, t.Ct);
            var byId = samples.ToDictionary(s => s.PointId, StringComparer.Ordinal);

            t.Equal(QualityType.DataTypeError, byId["nobit"].Quality, "R:100 without .bit is a configuration error");
            t.Contains(byId["nobit"].Error ?? string.Empty, "<word>.<bit>", "the message shows the word.bit form");
            t.Equal(QualityType.DataTypeError, byId["nonbool"].Quality, "a bit region takes no word read");
            t.Contains(byId["nonbool"].Error ?? string.Empty, "only supports bool",
                "the message says bit regions are bool-only in this version");
            t.Equal(0, model.RequestCount, "both are configuration errors, no frame sent");
        });
    }

    private static Task RunAsync(Func<Task> body) => body();
}
