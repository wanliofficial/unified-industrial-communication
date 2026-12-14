using System.Text;
using Uic.Codec.Mitsubishi;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// 计算机链接 1C 帧（format 1）报文级验收。每一串 hex 都能对到三菱
/// 《MELSEC Communication Protocol Reference Manual》SH-080008-AB 第 17 章：
/// 帧布局 p.344、命令表 p.349、软元件码与编号 p.351–352、读写数据 p.353、
/// 每帧上限见附录 5（p.469）。
///
/// 1C 与 3E/1E 最容易写错的地方全都不是「某个字段对不对」，而是这些：
/// <list type="bullet">
/// <item>和校验**不含 <c>ENQ</c>**、**含 <c>ETX</c>**、不含自身（p.29 的例子算出 C0H）；</item>
/// <item>回包**没有长度字段**，<c>ACK</c> 定长 5、<c>NAK</c> 定长 7、<c>STX</c> 按请求点数算；</item>
/// <item><c>X/Y/B/W</c> 的编号是**十六进制**，其余是十进制（p.352 的 Representation 列）；</item>
/// <item>定时器/计数器的编号只有 **3 位**，其余 4 位（p.351）；</item>
/// <item>点数字段 <c>00</c> 表示 **256**。</item>
/// </list>
/// 所以用例的重点是「整帧逐字节」与「回包长度按控制码分流」，而不是单字段成立。
/// </summary>
internal static class Mc1cCodecTests
{
    private static readonly Mc1cCodec Codec = Mc1cCodec.Instance;

    /// <summary>读 D100 三字的完整响应：站号 00、PC 号 FF、数据 1234 5678 9ABC。</summary>
    private const string ReadD100x3Response = "0230304646313233343536373839414243033932";

    public static void Register(List<TestCase> tests)
    {
        // 黄金帧：请求逐字节照抄手册结构（站号 00、PC 号 FF、消息等待 0）。
        tests.Add(new TestCase("1c/golden_read_words_d100_x3", GoldenReadWords));
        tests.Add(new TestCase("1c/golden_read_bits_m100_x12", GoldenReadBits));
        tests.Add(new TestCase("1c/golden_write_words_d100_x2", GoldenWriteWords));
        tests.Add(new TestCase("1c/golden_write_bits_m50_x12", GoldenWriteBits));
        tests.Add(new TestCase("1c/golden_read_timer_tn10_x2", GoldenReadTimer));
        tests.Add(new TestCase("1c/read_words_response_decodes", ReadWordsResponse));
        tests.Add(new TestCase("1c/read_bits_response_decodes", ReadBitsResponse));

        // 和校验口径。
        tests.Add(new TestCase("1c/sum_excludes_enq_and_includes_etx", SumRange));
        tests.Add(new TestCase("1c/sum_mismatch_is_protocol_error", SumMismatch));
        tests.Add(new TestCase("1c/point_count_00_means_256", PointCount256));

        // 软元件表与编号基数。
        tests.Add(new TestCase("1c/hex_device_numbers_are_hexadecimal", HexNumbers));
        tests.Add(new TestCase("1c/decimal_device_numbers_are_decimal", DecimalNumbers));
        tests.Add(new TestCase("1c/timer_numbers_are_three_digits", TimerNumbers));
        tests.Add(new TestCase("1c/special_relay_areas_are_allowed", SpecialAreas));
        tests.Add(new TestCase("1c/device_range_limits_are_enforced", RangeLimits));
        tests.Add(new TestCase("1c/unknown_device_is_address_error", UnknownDevice));

        // 回包三型。
        tests.Add(new TestCase("1c/ack_is_write_success", AckWrite));
        tests.Add(new TestCase("1c/nak_preserves_the_error_code", NakKeepsCode));
        tests.Add(new TestCase("1c/unexpected_control_code_is_protocol_error", UnexpectedControl));
        tests.Add(new TestCase("1c/station_echo_must_match", StationEcho));
        tests.Add(new TestCase("1c/stx_without_etx_is_protocol_error", MissingEtx));

        // 每帧上限（附录 5）。
        tests.Add(new TestCase("1c/read_bit_window_is_256", ReadBitWindow));
        tests.Add(new TestCase("1c/write_bit_window_is_160", WriteBitWindow));
        tests.Add(new TestCase("1c/read_word_window_is_64", ReadWordWindow));
        tests.Add(new TestCase("1c/write_word_window_is_64", WriteWordWindow));
    }

    // ── 黄金帧 ──────────────────────────────────────────────────────────

    private static Task GoldenReadWords(TestContext t)
    {
        var frame = Codec.BuildRead(Station(), Device("D"), 100, 3, bits: false);

        t.Equal("0530304646575230443031303030333244", Hex(frame),
            "WR D100, 3 words: ENQ + 00 FF + WR + wait 0 + D0100 + 03 + sum 2D");
        return Task.CompletedTask;
    }

    private static Task GoldenReadBits(TestContext t)
    {
        var frame = Codec.BuildRead(Station(), Device("M"), 100, 12, bits: true);

        t.Equal("05303046464252304D3031303030433331", Hex(frame),
            "BR M100, 12 points: the count is 0C hex, the sum is 31");
        return Task.CompletedTask;
    }

    private static Task GoldenWriteWords(TestContext t)
    {
        // 规范字节是 MC 线上小端：0x1234 落成 34 12，而文本要的是「数值本身」→ 1234。
        var data = Convert.FromHexString("3412CDAB");
        var frame = Codec.BuildWrite(Station(), Device("D"), 100, 2, bits: false, data);

        t.Equal("05303046465757304430313030303231323334414243443035", Hex(frame),
            "WW D100, 2 words (1234 ABCD): each word becomes four uppercase hex characters");
        return Task.CompletedTask;
    }

    private static Task GoldenWriteBits(TestContext t)
    {
        // 手册 p.359 的位写例子：每点一个字符 '0'/'1'，先出现的点在**高**位。
        var data = Convert.FromHexString("011101000001");
        var frame = Codec.BuildWrite(Station(), Device("M"), 50, 12, bits: true, data);

        t.Equal("05303046464257304D3030353030433031313130313030303030313746", Hex(frame),
            "BW M50, 12 points: one ASCII digit per point, the first point in the high nibble");
        return Task.CompletedTask;
    }

    private static Task GoldenReadTimer(TestContext t)
    {
        // 定时器/计数器是 2 字符软元件码 + **3 位**编号（p.351）：TN10 → TN010。
        var frame = Codec.BuildRead(Station(), Device("TN"), 10, 2, bits: false);

        t.Equal("0530304646575230544E30313030323541", Hex(frame),
            "WR current timer value TN10, 2 words: the device number is three digits");
        return Task.CompletedTask;
    }

    private static Task ReadWordsResponse(TestContext t)
    {
        var data = Codec.ParseRead(Convert.FromHexString(ReadD100x3Response), 3, bits: false);

        t.Equal("34127856BC9A", Hex(data),
            "three ASCII words decode to three little-endian 16-bit registers");
        return Task.CompletedTask;
    }

    private static Task ReadBitsResponse(TestContext t)
    {
        // M100..M111 = 101010101010，和校验 35（含 ETX）。
        var frame = Convert.FromHexString("0230304646313031303130313031303130033335");
        var data = Codec.ParseRead(frame, 12, bits: true);

        t.Equal("101010101010", Hex(data),
            "twelve ASCII digits pack two points per byte, the first point in the high nibble");
        return Task.CompletedTask;
    }

    // ── 和校验 ──────────────────────────────────────────────────────────

    private static Task SumRange(TestContext t)
    {
        // p.29 的例子：和校验覆盖「站号起至最后一个请求数据字符」，ENQ 与自身都不计入。
        t.Equal("2D", Mc1cConstants.Sum(Encoding.ASCII.GetBytes("00FFWR0D010003")),
            "the sum starts at the station number");
        t.Equal("32", Mc1cConstants.Sum(Encoding.ASCII.GetBytes("\u0005" + "00FFWR0D010003")),
            "counting ENQ would change the sum — which is exactly the bug this pins down");

        // 响应侧：ETX 在范围内、STX 不在。
        t.Equal("92", Mc1cConstants.Sum(Encoding.ASCII.GetBytes("00FF123456789ABC\u0003")),
            "the response sum covers ETX");
        return Task.CompletedTask;
    }

    private static Task SumMismatch(TestContext t)
    {
        // 把数据区第一个字符 1 改成 2，和校验不再成立：必须拒绝，而不是把脏数据交给上层。
        var corrupted = Convert.FromHexString("0230304646323233343536373839414243033932");
        var ex = t.Throws<DriverException>(() => Codec.ParseRead(corrupted, 3, bits: false),
            "a corrupted data character breaks the sum check");
        t.Equal(ErrorKind.Protocol, ex.Kind, "a sum mismatch is a protocol error");
        t.Contains(ex.Message, "sum check", "the message names the failing check");

        // 反过来：把和校验改对之后同一条帧必须通过——否则上面的拒绝可能只是碰巧。
        var repaired = Convert.FromHexString("0230304646323233343536373839414243033933");
        var data = Codec.ParseRead(repaired, 3, bits: false);
        t.Equal("34227856BC9A", Hex(data), "only the sum field was wrong; the data itself is intact");
        return Task.CompletedTask;
    }

    private static Task PointCount256(TestContext t)
    {
        // 点数字段 2 字符，256 只能写 00（p.353：唯一的「0 不是 0」）。
        t.Equal("00", Mc1cConstants.EncodePointCount(256), "256 points encode as 00");
        t.Equal(256, Mc1cConstants.DecodePointCount("00".AsSpan()), "00 decodes back to 256");
        t.Equal("40", Mc1cConstants.EncodePointCount(64), "64 points encode as 40");
        t.Equal(64, Mc1cConstants.DecodePointCount("40".AsSpan()), "40 decodes to 64");

        // 整帧层面：256 点位读的字符区必须是 00，不能是溢出成三位的 100。
        var frame = Codec.BuildRead(Station(), Device("M"), 0, 256, bits: true);
        t.Equal("05303046464252304D3030303030303144", Hex(frame),
            "the count field stays two characters wide at 256 points");
        return Task.CompletedTask;
    }

    // ── 软元件表与编号基数 ───────────────────────────────────────────────

    private static Task HexNumbers(TestContext t)
    {
        // X/Y/B/W 的编号是十六进制（p.352）：X:10 是 X0010H = 16，不是十进制 10。
        t.Equal(16, Mc1cAddress.Parse("X:10").Offset, "X:10 is hex 0x10 = 16");
        t.Equal(0x7FF, Mc1cAddress.Parse("X:7FF").Offset, "X7FF is the last hex input point");
        t.Equal(0x3FF, Mc1cAddress.Parse("W:3FF").Offset, "W3FF is the last link register");
        t.Equal(16, Mc1cAddress.Parse("X:0x10").Offset, "an explicit 0x prefix is still hex");
        t.Equal(16, Mc1cAddress.Parse("X:10h").Offset, "an h suffix is still hex");

        // 组帧层面：十六进制编号必须照十六进制写，不能按十进制补零。
        var frame = Encoding.ASCII.GetString(Codec.BuildRead(
            Station(), Device("X"), Mc1cAddress.Parse("X:10").Offset, 1, bits: true));
        t.Contains(frame, "X0010", "X:10 goes on the wire as 0010, not 000A or 0016");
        return Task.CompletedTask;
    }

    private static Task DecimalNumbers(TestContext t)
    {
        t.Equal(100, Mc1cAddress.Parse("D:100").Offset, "D:100 is decimal");
        t.Equal(2047, Mc1cAddress.Parse("M:2047").Offset, "M2047 is the last internal relay");

        // 十进制软元件上写十六进制字符必须拒绝：静默当成别的数是最难查的一类现场故障。
        var ex = t.Throws<DriverException>(() => Mc1cAddress.Parse("M:1F"),
            "hex digits on a decimal device are refused");
        t.Equal(ErrorKind.Address, ex.Kind, "that is a point-table error");
        t.Contains(ex.Message, "decimal", "the message says which base the device uses");
        return Task.CompletedTask;
    }

    private static Task TimerNumbers(TestContext t)
    {
        // 定时器/计数器的编号是 3 位（p.351）：TN10 → TN010，TN255 是上限。
        t.Equal(255, Mc1cAddress.Parse("TN:255").Offset, "TN255 is the last timer");
        t.Equal(255, Mc1cAddress.Parse("CN:255").Offset, "CN255 is the last counter");
        t.Equal(10, Mc1cAddress.Parse("TS:10").Offset, "TS:10 is timer contact 10");

        var ex = t.Throws<DriverException>(() => Mc1cAddress.Parse("TN:256"),
            "a timer number above 255 is refused");
        t.Equal(ErrorKind.Address, ex.Kind, "that is a point-table error");
        t.Contains(ex.Message, "3-digit", "the message says the device number is three digits");
        return Task.CompletedTask;
    }

    private static Task SpecialAreas(TestContext t)
    {
        // 特殊继电器/寄存器是同一软元件的第二段编号（p.350），不是新软元件名。
        t.Equal(9000, Mc1cAddress.Parse("M:9000").Offset, "M9000 is the first special relay");
        t.Equal(9255, Mc1cAddress.Parse("M:9255").Offset, "M9255 is the last special relay");
        t.Equal(9255, Mc1cAddress.Parse("D:9255").Offset, "D9255 is reachable as a special register");

        var ex = t.Throws<DriverException>(() => Mc1cAddress.Parse("M:3000"),
            "the gap between the normal and the special area is not addressable");
        t.Contains(ex.Message, "9000", "the message shows the special range");
        return Task.CompletedTask;
    }

    private static Task RangeLimits(TestContext t)
    {
        t.Equal(1023, Mc1cAddress.Parse("D:1023").Offset, "D1023 is the last data register");
        t.Throws<DriverException>(() => Mc1cAddress.Parse("D:1024"), "D1024 is outside the 1C range");
        t.Throws<DriverException>(() => Mc1cAddress.Parse("W:400"), "W400 is outside the 0..3FF link registers");
        t.Throws<DriverException>(() => Mc1cAddress.Parse("X:800"), "X800 is outside the 0..7FF inputs");
        t.Equal(8191, Mc1cAddress.Parse("R:8191").Offset, "R8191 is the last file register");
        t.Throws<DriverException>(() => Mc1cAddress.Parse("R:8192"), "R8192 is outside the file registers");

        // 位号是十进制且只到 15：D:100.16 不是「第 100 字第 16 位」。
        t.Equal(3, Mc1cAddress.Parse("D:100.3").Bit, "a .bit suffix is a plain decimal digit");
        t.Throws<DriverException>(() => Mc1cAddress.Parse("D:100.16"), "a bit above 15 is refused");
        return Task.CompletedTask;
    }

    private static Task UnknownDevice(TestContext t)
    {
        var ex = t.Throws<DriverException>(() => Mc1cAddress.Parse("Z:0"),
            "the ACPU common command table has no Z device");
        t.Equal(ErrorKind.Address, ex.Kind, "an unknown device is a point-table error");
        t.Contains(ex.Message, "TN", "the two-character device names are listed too");

        t.Throws<DriverException>(() => Mc1cAddress.Parse("D100"),
            "1C addresses keep the colon, like every other MC generation");
        return Task.CompletedTask;
    }

    // ── 回包三型 ────────────────────────────────────────────────────────

    private static Task AckWrite(TestContext t)
    {
        var result = Codec.ParseWrite(Convert.FromHexString("0630304646"));
        t.Ok(result.Ok, "ACK means the write completed");

        t.Equal(4, Codec.ResponseBodyLength(new[] { Mc1cConstants.Ack }, expectedDataBytes: 0),
            "an ACK response is the control code plus the 4-character route, and nothing else");

        // 读请求收到 ACK：控制码对、语义反了，必须拒绝（否则写确认会被当成 0 点数据）。
        var ex = t.Throws<DriverException>(
            () => Codec.ParseRead(Convert.FromHexString("0630304646"), 1, bits: false),
            "a write acknowledgement cannot answer a read");
        t.Contains(ex.Message, "ACK", "the message names the control code it saw");
        return Task.CompletedTask;
    }

    private static Task NakKeepsCode(TestContext t)
    {
        // NAK 的错误码表在模块手册里（p.348 只说「参考所用模块的手册」）：
        // 这里只保证把两位十六进制原样交给现场，不做语义猜测。
        var ex = t.Throws<DriverException>(
            () => Codec.ParseWrite(Convert.FromHexString("15303046463032")), "NAK is a failure");

        t.Equal(ErrorKind.Protocol, ex.Kind, "an abnormal completion is a protocol error");
        t.Contains(ex.Message, "'02'", "the raw error code is preserved");
        t.Contains(ex.Message, "module", "the message points at the module manual");
        t.Equal(6, Codec.ResponseBodyLength(new[] { Mc1cConstants.Nak }, expectedDataBytes: 0),
            "a NAK response is the route plus a 2-character error code");
        return Task.CompletedTask;
    }

    private static Task UnexpectedControl(TestContext t)
    {
        // 0x50 是 3E 请求副头的第一个字节：说明端口上挂的不是 1C。
        var ex = t.Throws<DriverException>(
            () => Codec.ResponseBodyLength(new byte[] { 0x50 }, expectedDataBytes: 6),
            "a non-1C control code cannot be framed");
        t.Contains(ex.Message, "0x50", "the message names the byte it saw");
        t.Contains(ex.Message, "1C", "the message asks whether the port is really 1C");

        // STX 定长 = 站号 2 + PC 2 + 数据 + ETX 1 + 和校验 2，按请求点数算。
        t.Equal(19, Codec.ResponseBodyLength(new[] { Mc1cConstants.Stx }, expectedDataBytes: 12),
            "a data response adds the request's data characters, ETX, and the sum");
        return Task.CompletedTask;
    }

    private static Task StationEcho(TestContext t)
    {
        // 1C 没有事务号：多站总线上「回包是不是我的」只能靠站号/PC 号回显。
        var frame = Convert.FromHexString(ReadD100x3Response);
        Mc1cCodec.GuardEcho(frame, Station()); // 不抛即通过

        var other = new McStation(0, 0xFF, 0, 0x01, 0);
        var ex = t.Throws<DriverException>(() => Mc1cCodec.GuardEcho(frame, other),
            "a response addressed to station 01 is not ours");
        t.Contains(ex.Message, "'00FF'", "the message shows the echo it got");
        t.Contains(ex.Message, "'01FF'", "the message shows what was expected");
        return Task.CompletedTask;
    }

    private static Task MissingEtx(TestContext t)
    {
        // 把 ETX 换成 'X'：控制码对、长度对，只有终止符错位——必须拒绝。
        var ex = t.Throws<DriverException>(
            () => Codec.ParseRead(Convert.FromHexString("0230304646313233343536373839414243583932"), 3, bits: false),
            "a data response must end its data area with ETX");
        t.Contains(ex.Message, "ETX", "the message names the missing control code");

        // 点数对不上也是协议错：请求 3 字、回包只按 2 字的长度来。
        var shortEx = t.Throws<DriverException>(
            () => Codec.ParseRead(Convert.FromHexString("02303046463132333435363738033933"), 3, bits: false),
            "the data length must match the requested point count");
        t.Contains(shortEx.Message, "data byte", "the message says the payload length is wrong");
        return Task.CompletedTask;
    }

    // ── 每帧上限 ────────────────────────────────────────────────────────

    private static Task ReadBitWindow(TestContext t)
    {
        t.Equal(256, Codec.MaxReadBits, "BR reads at most 256 points per frame");
        Codec.BuildRead(Station(), Device("M"), 0, 256, bits: true); // 上限本身必须放行

        var ex = t.Throws<DriverException>(
            () => Codec.BuildRead(Station(), Device("M"), 0, 257, bits: true),
            "257 bit points do not fit a BR frame");
        t.Contains(ex.Message, "256", "the message names the 1C bit-read limit");
        return Task.CompletedTask;
    }

    private static Task WriteBitWindow(TestContext t)
    {
        t.Equal(160, Codec.MaxWriteBits, "BW writes at most 160 points per frame");
        Codec.BuildWrite(Station(), Device("M"), 0, 160, bits: true, new byte[80]);

        var ex = t.Throws<DriverException>(
            () => Codec.BuildWrite(Station(), Device("M"), 0, 161, bits: true, new byte[81]),
            "161 bit points do not fit a BW frame");
        t.Contains(ex.Message, "160", "the message names the 1C bit-write limit (not the read limit)");
        return Task.CompletedTask;
    }

    private static Task ReadWordWindow(TestContext t)
    {
        t.Equal(64, Codec.MaxReadWords, "WR reads at most 64 words per frame");
        Codec.BuildRead(Station(), Device("D"), 0, 64, bits: false);

        var ex = t.Throws<DriverException>(
            () => Codec.BuildRead(Station(), Device("D"), 0, 65, bits: false),
            "65 words do not fit a WR frame: the count field is two hex digits");
        t.Contains(ex.Message, "64", "the message names the 1C word-read limit");
        return Task.CompletedTask;
    }

    private static Task WriteWordWindow(TestContext t)
    {
        t.Equal(64, Codec.MaxWriteWords, "WW writes at most 64 words per frame");
        Codec.BuildWrite(Station(), Device("D"), 0, 64, bits: false, new byte[128]);

        var ex = t.Throws<DriverException>(
            () => Codec.BuildWrite(Station(), Device("D"), 0, 65, bits: false, new byte[130]),
            "65 words do not fit a WW frame");
        t.Contains(ex.Message, "64", "the message names the 1C word-write limit");
        return Task.CompletedTask;
    }

    // ── 辅助 ────────────────────────────────────────────────────────────

    /// <summary>站号 00、PC 号 FF（本站）、消息等待 0——黄金帧的固定站参数。</summary>
    private static McStation Station() => new(0, 0xFF, 0, 0x00, 0);

    private static McDeviceInfo Device(string name) =>
        Mc1cProfiles.Melsec.TryResolve(name, out var device)
            ? device
            : throw new InvalidOperationException($"no 1C device {name}");

    private static string Hex(byte[] bytes) => Convert.ToHexString(bytes);
}
