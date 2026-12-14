using Uic.Codec.Mitsubishi;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Mitsubishi;
using Uic.Sim.Mitsubishi;

namespace Uic.Tests;

/// <summary>
/// 三菱 1C 帧（计算机链接）主站 ↔ 内置 1C 从站回环，跑在真实伪终端上。
///
/// 只测编解码证明不了这条链路：1C 最容易坏的恰恰是**收帧不知道读多少字节**——
/// <c>ACK</c> 5 字节、<c>NAK</c> 7 字节、<c>STX</c> 按请求点数算，多读或少读一个字节，
/// 下一帧就整体错位。那是驱动与从站两边的字节流契约，只有真 tty 层能钉住
/// （内存流没有 termios、没有 poller、关闭打断读的行为也不同）。
///
/// 顺带钉住驱动侧那条**只属于 1C** 的地址口径：<c>X/Y/B/W</c> 的编号是十六进制。
/// 这一段走的是 <c>MitsubishiBasics.ParseAddress</c>，共用 <c>AddressText</c> 会读错点。
/// </summary>
internal static class Mc1cLoopbackTests
{
    private const string Protocol = "mitsubishi-1c";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("1c/probe_establishes_full_session", ProbeEstablishesSession));
        tests.Add(new TestCase("1c/read_word_registers", ReadWordRegisters));
        tests.Add(new TestCase("1c/read_bit_devices", ReadBitDevices));
        tests.Add(new TestCase("1c/hex_input_address_reads_the_hex_point", HexInputAddress));
        tests.Add(new TestCase("1c/write_word_then_read_back", WriteWordThenReadBack));
        tests.Add(new TestCase("1c/write_bit_toggles_only_that_bit", WriteBitTogglesOnlyThatBit));
        tests.Add(new TestCase("1c/write_word_bit_is_read_modify_write", WriteWordBitReadModifyWrite));
        tests.Add(new TestCase("1c/window_splits_at_64_words", WindowSplitsAt64));
        tests.Add(new TestCase("1c/silent_slave_times_out_and_recovers", SilentSlaveTimesOut));
        tests.Add(new TestCase("1c/mismatched_station_echo_is_rejected", MismatchedStationEcho));
    }

    // ── 装配 ────────────────────────────────────────────────────────────

    private static Channel SerialChannel(PtyPair pty, int readTimeoutMs = 300) => new()
    {
        Id = "1c-ch",
        Protocol = Protocol,
        Transport = "serial",
        MaxConcurrency = 1,
        Timeout = TimeSpan.FromMilliseconds(readTimeoutMs + 500),
        ConnectTimeout = TimeSpan.FromSeconds(2),
        Serial = new SerialOptions
        {
            Port = pty.SlavePath,
            Baud = 9600,
            DataBits = 8,
            Parity = "none",
            StopBits = "one",
            ReadTimeoutMs = readTimeoutMs,
        },
    };

    private static Device Plc(string id = "plc-1", Dictionary<string, string>? labels = null) => new()
    {
        Id = id,
        ChannelId = "1c-ch",
        Interval = TimeSpan.FromMilliseconds(200),
        Timeout = TimeSpan.FromMilliseconds(600),
        Labels = labels ?? new Dictionary<string, string>(StringComparer.Ordinal),
        Points = new List<Point>(),
    };

    /// <summary>与生产注册表同一条路径：协议名 → (表, 编码, 帧代际) → 工厂实例。</summary>
    private static DaqSession Open(Channel channel, Device device)
    {
        var dialect = McProtocols.Resolve(channel.Protocol);
        var factory = new MitsubishiFactory(dialect.Profile, dialect.Encoding, dialect.Frame);
        return new(factory.Create(device, channel), channel.Protocol);
    }

    /// <summary>起一个跑在 pty 主端的 1C 从站。</summary>
    private static Mc1cStreamSlave StartSlave(PtyPair pty, McSlaveModel model)
    {
        var slave = new Mc1cStreamSlave(new PtyStream(pty), model);
        slave.Start();
        return slave;
    }

    // 点位构造的地址文本就是配置里写的那一串：1C 的编号基数由驱动按软元件分流。
    private static PointRef Word(string id, string area, int offset) =>
        new(id, $"{area}:{offset}", DataType.UInt16, DataFormat.ABCD, 1);

    private static PointRef WordBit(string id, string area, int offset, int bit) =>
        new(id, $"{area}:{offset}.{bit}", DataType.Bool, DataFormat.ABCD, 1);

    private static PointRef BitDevice(string id, string addressName) =>
        new(id, addressName, DataType.Bool, DataFormat.ABCD, 1);

    private static ushort Code(string name) =>
        Mc1cProfiles.Melsec.TryResolve(name, out var device)
            ? device.Code
            : throw new InvalidOperationException($"no 1C device {name}");

    // ── 用例 ────────────────────────────────────────────────────────────

    private static Task ProbeEstablishesSession(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new McSlaveModel();
            model.SeedWord(Code("D"), 0, 7);
            await using var slave = StartSlave(pty, model);

            await using var conn = Open(SerialChannel(pty), Plc());

            // 探活是「一帧 ENQ … → 一帧 STX …」：控制码、按请求算长度、和校验、站号回显全过。
            await conn.ProbeAsync(t.Ct);
            t.Equal(1, model.RequestCount, "the probe exchanged exactly one frame");
        });
    }

    private static Task ReadWordRegisters(TestContext t)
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
            t.Equal(4660d, byId["a"].Value!.AsNumber(), "D100 = 0x1234 through the 1C word code");
            t.Equal(22136d, byId["b"].Value!.AsNumber(), "D101 = 0x5678");
            foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality: {s.Error}");

            t.Equal(1, model.RequestCount, "contiguous words share one frame");
        });
    }

    private static Task ReadBitDevices(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new McSlaveModel();
            var m = Code("M");
            for (var i = 0; i < 12; i++) model.SeedBit(m, 100 + i, i % 2 == 0);
            await using var slave = StartSlave(pty, model);

            var points = Enumerable.Range(0, 12)
                .Select(i => BitDevice($"m{i}", $"M:{100 + i}"))
                .ToArray();

            await using var conn = Open(SerialChannel(pty), Plc());
            var samples = await conn.ReadAsync(points, t.Ct);

            t.Equal(12, samples.Count, "every bit yields a sample");
            for (var i = 0; i < 12; i++)
            {
                t.Equal(QualityType.Normal, samples[i].Quality, $"M{100 + i}: quality ({samples[i].Error})");
                t.Equal(i % 2 == 0, samples[i].Value!.Bool, $"M{100 + i}: the ASCII digit order is preserved");
            }

            t.Equal(1, model.RequestCount, "twelve contiguous bits share one frame (12 data characters)");
        });
    }

    private static Task HexInputAddress(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new McSlaveModel();
            var x = Code("X");
            model.SeedBit(x, 16, true); // X0010H
            model.SeedBit(x, 10, false); // X000AH —— 十进制读法会撞上这个点
            await using var slave = StartSlave(pty, model);

            // 配置里写 X:10（GX Works 的写法）就是 X0010H = 第 16 个输入点，不是第 10 个。
            await using var conn = Open(SerialChannel(pty), Plc());
            var samples = await conn.ReadAsync(new[] { BitDevice("x", "X:10") }, t.Ct);

            t.Equal(QualityType.Normal, samples[0].Quality, $"hex input reads ({samples[0].Error})");
            t.Equal(true, samples[0].Value!.Bool,
                "X:10 read the 16th input, not the 10th — the 1C numbering is hexadecimal");
        });
    }

    private static Task WriteWordThenReadBack(TestContext t)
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
            t.Equal(4660d, read[0].Value!.AsNumber(), "the written word reads back through the 1C word code");
            t.Equal((ushort)0x1234, model.WordAt(d, 100), "the slave stored the word");

            // 一写一读两帧：写响应只有 5 字节 ACK，多读一字节下一帧就错位。
            t.Equal(2, model.RequestCount, "the write and the read are two separate frames");
        });
    }

    private static Task WriteBitTogglesOnlyThatBit(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new McSlaveModel();
            var m = Code("M");
            model.SeedBit(m, 10, true);
            model.SeedBit(m, 11, true);
            model.SeedBit(m, 12, true);
            await using var slave = StartSlave(pty, model);

            var point = BitDevice("m11", "M:11");

            await using var conn = Open(SerialChannel(pty), Plc());
            var written = await conn.WriteAsync(
                new[] { new WriteCommand(point, DataValue.Boolean(false)) }, t.Ct);
            t.Ok(written[0].Ok, $"write accepted ({written[0].Error})");

            t.Equal(false, model.BitAt(m, 11), "M11 was cleared through the 1C bit-write command");
            t.Equal(true, model.BitAt(m, 10), "M10 is untouched");
            t.Equal(true, model.BitAt(m, 12), "M12 is untouched");
        });
    }

    private static Task WriteWordBitReadModifyWrite(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new McSlaveModel();
            var d = Code("D");
            model.SeedWord(d, 100, 0b0000_0000_0000_0100); // bit 2 已置位
            await using var slave = StartSlave(pty, model);

            var point = WordBit("b", "D", 100, 3);

            await using var conn = Open(SerialChannel(pty), Plc());
            var written = await conn.WriteAsync(
                new[] { new WriteCommand(point, DataValue.Boolean(true)) }, t.Ct);
            t.Ok(written[0].Ok, $"write accepted ({written[0].Error})");

            t.Equal((ushort)0b1100, model.WordAt(d, 100),
                "the .bit write set bit 3 and kept the neighbouring bit 2");
            t.Equal(2, model.RequestCount, "a .bit write on a word device is a read followed by a write");
        });
    }

    private static Task WindowSplitsAt64(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new McSlaveModel();
            var d = Code("D");
            const int count = 130; // > 64 上限，必然切三窗（64 + 64 + 2）
            for (var i = 0; i < count; i++) model.SeedWord(d, i, (ushort)i);
            await using var slave = StartSlave(pty, model);

            var points = Enumerable.Range(0, count).Select(i => Word($"p{i}", "D", i)).ToArray();

            await using var conn = Open(SerialChannel(pty), Plc());
            var samples = await conn.ReadAsync(points, t.Ct);

            t.Equal(count, samples.Count, "every point yields a sample");
            foreach (var s in samples)
                t.Equal(QualityType.Normal, s.Quality, $"{s.PointId}: quality ({s.Error})");

            t.Equal(0d, samples[0].Value!.AsNumber(), "the first point is D0");
            t.Equal(129d, samples[^1].Value!.AsNumber(), "the last point is D129");
            t.Equal(3, model.RequestCount, "130 words are split at the 64-word 1C limit (64 + 64 + 2)");
        });
    }

    private static Task SilentSlaveTimesOut(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            // 不开从站：请求发出去没人回，读超时必须把点标坏、把流拆掉，
            // 而不是挂到通道超时上让整轮采集停摆。
            await using var conn = Open(SerialChannel(pty, readTimeoutMs: 200), Plc());
            var samples = await conn.ReadAsync(new[] { Word("a", "D", 100) }, t.Ct);

            t.Equal(1, samples.Count, "the point still yields a sample");
            t.Ok(samples[0].Quality != QualityType.Normal, "a silent bus is never a good reading");
            t.Contains(samples[0].Error ?? string.Empty, "serial",
                "the error names the transport, so the operator knows to check the port");
        });
    }

    /// <summary>
    /// 从站把站号回显成 01（总线上另一台设备的回包）。1C 没有事务号，
    /// 驱动不比对回显就会把别人的读数当成自己的——这条用例钉住驱动侧那一行调用。
    /// </summary>
    private static Task MismatchedStationEcho(TestContext t)
    {
        return RunAsync(async () =>
        {
            using var pty = PtyPair.Open();

            var model = new McSlaveModel();
            model.SeedWord(Code("D"), 100, 0x1234);

            var slave = new Mc1cStreamSlave(new WrongStationStream(new PtyStream(pty)), model);
            slave.Start();
            await using var _ = slave;

            await using var conn = Open(SerialChannel(pty), Plc());
            var samples = await conn.ReadAsync(new[] { Word("a", "D", 100) }, t.Ct);

            t.Equal(1, samples.Count, "the point still yields a sample");
            t.Ok(samples[0].Quality != QualityType.Normal, "a foreign station's response is never a good reading");
            t.Contains(samples[0].Error ?? string.Empty, "echo",
                "the driver rejects it on the station/PC echo, not by accident on the sum check");
        });
    }

    /// <summary>把从站响应里的站号（<c>00</c>）改成 <c>01</c>，模拟「总线上另一台设备的回包」。</summary>
    private sealed class WrongStationStream : Stream
    {
        private readonly Stream _inner;

        public WrongStationStream(Stream inner) => _inner = inner;

        public override bool CanRead => true;
        public override bool CanSeek => false;
        public override bool CanWrite => true;
        public override long Length => throw new NotSupportedException();

        public override long Position
        {
            get => throw new NotSupportedException();
            set => throw new NotSupportedException();
        }

        public override void Flush() { }

        public override int Read(byte[] buffer, int offset, int count) => _inner.Read(buffer, offset, count);

        public override int Read(Span<byte> buffer) => _inner.Read(buffer);

        public override ValueTask<int> ReadAsync(Memory<byte> buffer, CancellationToken ct = default)
            => _inner.ReadAsync(buffer, ct);

        public override void Write(byte[] buffer, int offset, int count)
            => _inner.Write(buffer, offset, count);

        public override void Write(ReadOnlySpan<byte> buffer) => Write(buffer.ToArray(), 0, buffer.Length);

        public override ValueTask WriteAsync(ReadOnlyMemory<byte> buffer, CancellationToken ct = default)
        {
            var copy = buffer.ToArray();
            if (copy.Length > 2) copy[1] = (byte)'0'; // 站号十位
            if (copy.Length > 2) copy[2] = (byte)'1'; // 站号个位
            _inner.Write(copy, 0, copy.Length);
            return ValueTask.CompletedTask;
        }

        public override long Seek(long offset, SeekOrigin origin) => throw new NotSupportedException();

        public override void SetLength(long value) => throw new NotSupportedException();
    }

    // ── pty 主端的 Stream 适配 ──────────────────────────────────────────
    /// <summary>
    /// 把 <see cref="PtyPair"/> 的 master fd 包成 <see cref="Stream"/>，给
    /// <see cref="Mc1cStreamSlave"/> 用。读按 50 ms 切片轮询，好让关闭时能及时退出
    /// （pty 上的阻塞读只有内核关闭 fd 才会被打断）。
    /// </summary>
    private sealed class PtyStream : Stream
    {
        private readonly PtyPair _pty;

        public PtyStream(PtyPair pty) => _pty = pty;

        public override bool CanRead => true;
        public override bool CanSeek => false;
        public override bool CanWrite => true;
        public override long Length => throw new NotSupportedException();

        public override long Position
        {
            get => throw new NotSupportedException();
            set => throw new NotSupportedException();
        }

        public override void Flush() { }

        public override int Read(byte[] buffer, int offset, int count)
            => Read(buffer.AsSpan(offset, count));

        public override int Read(Span<byte> buffer)
        {
            while (true)
            {
                var n = _pty.Read(buffer, TimeSpan.FromMilliseconds(50));
                if (n > 0) return n;
                if (n < 0) return 0; // 对端关闭：当 EOF，让从站循环退出
            }
        }

        public override ValueTask<int> ReadAsync(Memory<byte> buffer, CancellationToken ct = default)
        {
            // 必须在这里看取消：pty 上的阻塞读只有内核关闭 fd 才会被打断，
            // 不看 token 的话从站 dispose 会永远等在这个读上。
            while (true)
            {
                ct.ThrowIfCancellationRequested();

                var n = _pty.Read(buffer.Span, TimeSpan.FromMilliseconds(50));
                if (n > 0) return new ValueTask<int>(n);
                if (n < 0) return new ValueTask<int>(0); // 对端关闭：当 EOF
            }
        }

        public override void Write(byte[] buffer, int offset, int count)
            => _pty.Write(buffer.AsSpan(offset, count));

        public override void Write(ReadOnlySpan<byte> buffer) => _pty.Write(buffer);

        public override ValueTask WriteAsync(ReadOnlyMemory<byte> buffer, CancellationToken ct = default)
        {
            _pty.Write(buffer.Span);
            return ValueTask.CompletedTask;
        }

        public override long Seek(long offset, SeekOrigin origin) => throw new NotSupportedException();

        public override void SetLength(long value) => throw new NotSupportedException();
    }

    private static Task RunAsync(Func<Task> body) => body();
}
