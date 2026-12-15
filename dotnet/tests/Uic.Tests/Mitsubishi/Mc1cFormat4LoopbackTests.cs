using Uic.Codec.Mitsubishi;
using Uic.Domain;
using Uic.Driver;
using Uic.Driver.Mitsubishi;
using Uic.Sim.Mitsubishi;

namespace Uic.Tests;

/// <summary>
/// 三菱 1C 帧**格式 4**（尾部 <c>CR LF</c>）主站 ↔ 内置 1C 从站回环，跑在真实伪终端上。
///
/// 格式 4 的收帧长度比格式 1 各多 2 字节（<c>ACK</c> 7、<c>NAK</c> 9、<c>STX</c> 按点数 +2），
/// 主站与从站两边必须对「尾部 CR LF」达成一致：多读或少读一个字节，下一帧就整体错位。
/// 这是驱动与从站两边的字节流契约，只有真 tty 层能钉住（内存流没有 termios、没有 poller）。
///
/// 设备标签 <c>frameFormat: 4</c> 走的是生产同一条路径：<see cref="MitsubishiBasics.From"/>
/// 读标签 → <c>Mc1cCodec.For(Format4)</c>；从站侧显式传 <see cref="Mc1cFormat.Format4"/>。
/// </summary>
internal static class Mc1cFormat4LoopbackTests
{
    private const string Protocol = "mitsubishi-1c";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("1c-f4/pty_read_words", ReadWords));
        tests.Add(new TestCase("1c-f4/pty_write_read_back", WriteReadBack));
        tests.Add(new TestCase("1c-f4/pty_write_word_bit_is_read_modify_write", WriteWordBitReadModifyWrite));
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

    /// <summary>格式 4 的设备：<c>frameFormat: 4</c> 是唯一与格式 1 回环不同的配置。</summary>
    private static Device Plc(string id = "plc-1") => new()
    {
        Id = id,
        ChannelId = "1c-ch",
        Interval = TimeSpan.FromMilliseconds(200),
        Timeout = TimeSpan.FromMilliseconds(600),
        Labels = new Dictionary<string, string>(StringComparer.Ordinal) { ["frameFormat"] = "4" },
        Points = new List<Point>(),
    };

    private static DaqSession Open(Channel channel, Device device)
    {
        var dialect = McProtocols.Resolve(channel.Protocol);
        var factory = new MitsubishiFactory(dialect.Profile, dialect.Encoding, dialect.Frame);
        return new(factory.Create(device, channel), channel.Protocol);
    }

    /// <summary>起一个跑在 pty 主端的**格式 4** 1C 从站。</summary>
    private static Mc1cStreamSlave StartSlave(PtyPair pty, McSlaveModel model)
    {
        var slave = new Mc1cStreamSlave(new PtyStream(pty), model, Mc1cFormat.Format4);
        slave.Start();
        return slave;
    }

    private static PointRef Word(string id, string area, int offset) =>
        new(id, $"{area}:{offset}", DataType.UInt16, DataFormat.ABCD, 1);

    private static PointRef WordBit(string id, string area, int offset, int bit) =>
        new(id, $"{area}:{offset}.{bit}", DataType.Bool, DataFormat.ABCD, 1);

    private static ushort Code(string name) =>
        Mc1cProfiles.Melsec.TryResolve(name, out var device)
            ? device.Code
            : throw new InvalidOperationException($"no 1C device {name}");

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
            t.Equal(4660d, byId["a"].Value!.AsNumber(), "D100 = 0x1234 through the format 4 word code");
            t.Equal(22136d, byId["b"].Value!.AsNumber(), "D101 = 0x5678");
            foreach (var s in samples) t.Equal(QualityType.Normal, s.Quality, $"{s.PointId} quality: {s.Error}");

            t.Equal(1, model.RequestCount, "contiguous words share one format 4 frame");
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
            t.Equal(4660d, read[0].Value!.AsNumber(), "the written word reads back through the format 4 word code");
            t.Equal((ushort)0x1234, model.WordAt(d, 100), "the slave stored the word");

            // 一写一读两帧：格式 4 的写响应是 7 字节 ACK（含 CR LF），多读一字节下一帧就错位。
            t.Equal(2, model.RequestCount, "the write and the read are two separate format 4 frames");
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
