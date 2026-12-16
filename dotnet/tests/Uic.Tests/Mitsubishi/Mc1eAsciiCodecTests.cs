using Uic.Codec.Mitsubishi;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// A 兼容 1E **ASCII** 报文级验收：每一串字符都能对到《MELSEC Communication Protocol
/// Reference Manual》SH-080008-AB 第 18 章的例子（p.404/406/408/410/411）。
///
/// 1E ASCII 最容易被写错的地方，没有一处是「副头对不对」，而是这些：
/// <list type="bullet">
/// <item>请求头 24 字符、响应头 4 字符，**一个长度字段都没有**（不像 3E ASCII 有）；</item>
/// <item>**没有 `STX`/`ETX`、没有校验和**——§18.1 的「Header」是 TCP/IP 头；</item>
/// <item>软元件**代码在号之前**（<c>4D20</c> <c>00000064</c>），与二进制「号4+码2」相反；</item>
/// <item>位读奇数点，响应会补 1 个 dummy <c>'0'</c>（p.403）；</item>
/// <item>点数字段 2 字符，<c>00</c> 表示 **256**。</item>
/// </list>
/// 所以断言都钉「整帧逐字符」与「收帧长度」，不是「编码一次、解码一次、两边相等」。
/// </summary>
internal static class Mc1eAsciiCodecTests
{
    // ── 手册例子（ASCII）：请求数据部分逐字符照抄 ────────────────────────
    // 完整请求 = 副头(2) + PC 号(2) + 监视定时器(4) + 软元件代码(4) + 软元件号(8) + 点数(2) + 固定值(2)。

    /// <summary>p.411「字写 D100 三点」的写数据字符：每字 4 位 hex、高字节在前。</summary>
    private const string WriteD100x3Data = "123498760109";

    /// <summary>p.410「位写 M50 十二点」的写数据字符：每点 1 字符，顺序与二进制展开相同。</summary>
    private const string WriteM50x12Data = "011101000001";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("a1e-ascii/read_bit_request_frame", ReadBitRequestFrame));
        tests.Add(new TestCase("a1e-ascii/read_bit_response_packs", ReadBitResponsePacks));
        tests.Add(new TestCase("a1e-ascii/read_bit_odd_count_pads", ReadBitOddCountPads));
        tests.Add(new TestCase("a1e-ascii/read_word_request_frame", ReadWordRequestFrame));
        tests.Add(new TestCase("a1e-ascii/read_word_response_decodes", ReadWordResponseDecodes));
        tests.Add(new TestCase("a1e-ascii/write_word_request_frame", WriteWordRequestFrame));
        tests.Add(new TestCase("a1e-ascii/write_bit_request_frame", WriteBitRequestFrame));
        tests.Add(new TestCase("a1e-ascii/write_response_carries_no_data", WriteResponseCarriesNoData));
        tests.Add(new TestCase("a1e-ascii/points_256_encodes_zero", Points256EncodesZero));
        tests.Add(new TestCase("a1e-ascii/over_256_points_is_rejected", Over256PointsIsRejected));
        tests.Add(new TestCase("a1e-ascii/response_length_has_no_length_field", ResponseLengthHasNoLengthField));
        tests.Add(new TestCase("a1e-ascii/abnormal_end_code_5b", AbnormalEndCode5b));
        tests.Add(new TestCase("a1e-ascii/subheader_must_match_the_command", SubheaderMustMatchTheCommand));
        tests.Add(new TestCase("a1e-ascii/device_table_matches_binary", DeviceTableMatchesBinary));
        tests.Add(new TestCase("a1e-ascii/protocol_round_trips", ProtocolRoundTrips));
        tests.Add(new TestCase("a1e-ascii/wrong_bit_unit_for_word_device_is_rejected", WrongBitUnitForWordDeviceIsRejected));
    }

    // ── 组帧 ────────────────────────────────────────────────────────────

    private static Task ReadBitRequestFrame(TestContext t)
    {
        // p.404：M100 起 12 点 —— 软元件代码 4D20（码在前）、号 00000064、点数 0C。
        // 站头：副头 00 + PC 号 FF + 监视定时器 0010（手册 p.394 的 10H 例子）。
        var frame = Mc1eAsciiCodec.Instance.BuildRead(
            Station(), Device("M"), 100, 12, bits: true);

        t.Equal("00FF00104D20000000640C00", Text(frame),
            "1E ASCII bit read is code-then-number, no length field");
        t.Equal(24, frame.Length, "the request header is exactly 24 characters");

        return Task.CompletedTask;
    }

    private static Task ReadWordRequestFrame(TestContext t)
    {
        var frame = Mc1eAsciiCodec.Instance.BuildRead(
            Station(), Device("D"), 100, 3, bits: false);

        t.Equal("01FF00104420000000640300", Text(frame),
            "1E ASCII word read uses subheader 01 and the D device code 4420");
        return Task.CompletedTask;
    }

    private static Task WriteWordRequestFrame(TestContext t)
    {
        // p.411：D100 = 1234H、D101 = 9876H、D102 = 0109H，每字 ASCII 高字节在前。
        var data = Convert.FromHexString("341276980901");
        var frame = Mc1eAsciiCodec.Instance.BuildWrite(
            Station(), Device("D"), 100, 3, bits: false, data);

        t.Equal("03FF00104420000000640300" + WriteD100x3Data, Text(frame),
            "1E ASCII word write is the read request plus four characters per word");
        return Task.CompletedTask;
    }

    private static Task WriteBitRequestFrame(TestContext t)
    {
        // p.410：M50..M61 共 12 点，二进制 01 11 01 00 00 01 展开成 011101000001。
        var data = Convert.FromHexString("011101000001");
        var frame = Mc1eAsciiCodec.Instance.BuildWrite(
            Station(), Device("M"), 50, 12, bits: true, data);

        t.Equal("02FF00104D20000000320C00" + WriteM50x12Data, Text(frame),
            "1E ASCII bit write stores one character per point in bit order");
        return Task.CompletedTask;
    }

    private static Task Points256EncodesZero(TestContext t)
    {
        // 点数字段只占 2 字符，256 必须写成 "00"（手册 p.402）——1E 里唯一「0 不是 0」的字段。
        var words = Text(Mc1eAsciiCodec.Instance.BuildRead(Station(), Device("D"), 0, 256, bits: false));
        t.Equal("00", words.Substring(20, 2), "256 word points are encoded as 00");

        var bits = Mc1eAsciiCodec.Instance.BuildWrite(
            Station(), Device("M"), 0, 256, bits: true, new byte[128]);
        var bitsText = Text(bits);
        t.Equal("00", bitsText.Substring(20, 2), "256 bit points are also encoded as 00");
        t.Equal(24 + 256, bits.Length, "256 bit points need 256 data characters");
        t.Equal('0', bitsText[24], "the data characters start right after the fixed value");

        return Task.CompletedTask;
    }

    private static Task Over256PointsIsRejected(TestContext t)
    {
        var ex = t.Throws<DriverException>(
            () => Mc1eAsciiCodec.Instance.BuildRead(Station(), Device("D"), 0, 257, bits: false),
            "257 words do not fit in the two-character point field");
        t.Equal(ErrorKind.Address, ex.Kind, "an over-long request is an address (point table) error");
        t.Contains(ex.Message, "256", "the message names the 1E limit");

        return Task.CompletedTask;
    }

    private static Task WrongBitUnitForWordDeviceIsRejected(TestContext t)
    {
        var ex = t.Throws<DriverException>(
            () => Mc1eAsciiCodec.Instance.BuildRead(Station(), Device("D"), 0, 1, bits: true),
            "a bit-unit read of a word device is refused");
        t.Equal(ErrorKind.Address, ex.Kind, "mis-matched unit is a point table problem");

        return Task.CompletedTask;
    }

    // ── 收帧 ────────────────────────────────────────────────────────────

    private static Task ReadBitResponsePacks(TestContext t)
    {
        // p.404：M100..M111 交替 ON/OFF → 响应 80 00 + 101010101010。
        var frame = Ascii("8000101010101010");
        var data = Mc1eAsciiCodec.Instance.ParseRead(frame, 12, bits: true);

        t.Equal("101010101010", Hex(data), "twelve points are packed into six bytes");
        t.Ok(McWords.UnpackBit(data[0], 0), "M100 is ON (first point = high nibble)");
        t.Ok(!McWords.UnpackBit(data[0], 1), "M101 is OFF");
        t.Ok(McWords.UnpackBit(data[5], 0), "M110 is ON");
        t.Ok(!McWords.UnpackBit(data[5], 1), "M111 is OFF");

        return Task.CompletedTask;
    }

    private static Task ReadBitOddCountPads(TestContext t)
    {
        // p.403：奇数点位（3 点）读回 4 个字符，最后一个字节是 dummy '0'。
        var frame = Ascii("80001010");
        var data = Mc1eAsciiCodec.Instance.ParseRead(frame, 3, bits: true);

        t.Equal("1010", Hex(data), "the dummy character is dropped, the first three points are kept");
        t.Ok(McWords.UnpackBit(data[0], 0), "M100 is ON");
        t.Ok(!McWords.UnpackBit(data[0], 1), "M101 is OFF");
        t.Ok(McWords.UnpackBit(data[1], 0), "M102 is ON");

        // 只给了 3 个字符、却没补齐：数据不足整字节，必须失败而不是补零。
        var ex = t.Throws<DriverException>(
            () => Mc1eAsciiCodec.Instance.ParseRead(Ascii("8000101"), 3, bits: true),
            "an un-padded odd bit response is not silently accepted");
        t.Equal(ErrorKind.Protocol, ex.Kind, "a short data field is a protocol-level answer");

        return Task.CompletedTask;
    }

    private static Task ReadWordResponseDecodes(TestContext t)
    {
        // 正常响应 = 副头 81（01 + 80）+ 结束码 00 + 数据；每字 4 位 hex、高字节在前。
        var frame = Ascii("8100123498760109");
        var data = Mc1eAsciiCodec.Instance.ParseRead(frame, 3, bits: false);

        t.Equal("341276980901", Hex(data), "three words are decoded little-endian on the wire");
        McWords.SwapInPlace(data);
        t.Equal((ushort)0x1234, McWords.ReadWord(data.AsSpan(0, 2)), "D100 = 1234H (manual p.411)");
        t.Equal((ushort)0x9876, McWords.ReadWord(data.AsSpan(2, 2)), "D101 = 9876H");
        t.Equal((ushort)0x0109, McWords.ReadWord(data.AsSpan(4, 2)), "D102 = 0109H");

        return Task.CompletedTask;
    }

    private static Task WriteResponseCarriesNoData(TestContext t)
    {
        // 写命令的响应只有副头 + 结束码：82 位写、83 字写。
        var bit = Mc1eAsciiCodec.Instance.ParseWrite(Ascii("8200"));
        t.Ok(bit.Ok, "a bit write answered 82 00 is a success");

        var word = Mc1eAsciiCodec.Instance.ParseWrite(Ascii("8300"));
        t.Ok(word.Ok, "a word write answered 83 00 is a success");

        // 把读响应当写响应用：副头对不上，必须当场失败而不是当成功。
        var ex = t.Throws<DriverException>(
            () => Mc1eAsciiCodec.Instance.ParseWrite(Ascii("81001234")),
            "a read response is not a write response");
        t.Contains(ex.Message, "0x81", "the message carries the offending subheader");

        // 写响应带了数据：说明对端把读响应错配过来了，不能猜着当成功。
        var withData = t.Throws<DriverException>(
            () => Mc1eAsciiCodec.Instance.ParseWrite(Ascii("82001234")),
            "a write response with data is refused");
        t.Equal(ErrorKind.Protocol, withData.Kind, "that is a protocol-level mismatch");

        return Task.CompletedTask;
    }

    private static Task ResponseLengthHasNoLengthField(TestContext t)
    {
        // 1E ASCII 的收帧计划只有两个输入：结束码与「这一请求本来该有多少字符」。
        t.Equal(12, Mc1eAsciiCodec.Instance.ResponseBodyLength(Ascii("8100"), 12),
            "a normal end code means the promised data follows");
        t.Equal(0, Mc1eAsciiCodec.Instance.ResponseBodyLength(Ascii("8300"), 0),
            "a write response promises nothing, so nothing follows");
        t.Equal(2, Mc1eAsciiCodec.Instance.ResponseBodyLength(Ascii("815B"), 12),
            "end code 5B is followed by exactly two abnormal-code characters");
        t.Equal(0, Mc1eAsciiCodec.Instance.ResponseBodyLength(Ascii("8151"), 12),
            "any other end code terminates the response: no data at all");

        var ex = t.Throws<DriverException>(
            () => Mc1eAsciiCodec.Instance.ResponseBodyLength(Ascii("D000"), 12),
            "a 3E subheader is not an answer to a 1E request");
        t.Contains(ex.Message, "A-compatible 1E", "the message names the frame generation");

        return Task.CompletedTask;
    }

    private static Task AbnormalEndCode5b(TestContext t)
    {
        // p.395：结束码 5B + 异常码 10 = PC 号错误 —— 手册写明的唯一一种异常码语义。
        var ex = t.Throws<DriverException>(
            () => Mc1eAsciiCodec.Instance.ParseRead(Ascii("815B10"), 3, bits: false),
            "an abnormal 1E response is not silently accepted");
        t.Equal(ErrorKind.Address, ex.Kind, "a PC number error sends the operator to the device labels");
        t.Contains(ex.Message, "0x5B", "the raw end code is kept in the message");
        t.Contains(ex.Message, "PC number", "the abnormal code is spelled out");

        return Task.CompletedTask;
    }

    private static Task SubheaderMustMatchTheCommand(TestContext t)
    {
        // 位读只可能收到 80；收到 81 说明对端把「字读」的答案发过来了（或帧代际错配）。
        var ex = t.Throws<DriverException>(
            () => Mc1eAsciiCodec.Instance.ParseRead(Ascii("81001234"), 12, bits: true),
            "a word-read subheader cannot answer a bit read");
        t.Contains(ex.Message, "0x81", "the message names the wrong subheader");
        t.Contains(ex.Message, "0x80", "the message names the expected subheader");

        return Task.CompletedTask;
    }

    // ── 软元件表 ────────────────────────────────────────────────────────

    private static Task DeviceTableMatchesBinary(TestContext t)
    {
        // 1E ASCII 原样复用 1E 二进制的表（手册 p.398），只是码从「2 字节小端」写成「4 位 hex」。
        t.Equal((ushort)0x5820, Code("X"), "X input");
        t.Equal((ushort)0x5920, Code("Y"), "Y output");
        t.Equal((ushort)0x4D20, Code("M"), "M internal relay");
        t.Equal((ushort)0x4420, Code("D"), "D data register");
        t.Equal((ushort)0x544E, Code("TN"), "TN timer current value");
        t.Equal((ushort)0x434E, Code("CN"), "CN counter current value");

        // 组帧时码域必须是这 4 位、且落在号之前（第 8..12 个字符）。
        var frame = Text(Mc1eAsciiCodec.Instance.BuildRead(Station(), Device("D"), 1234, 1, bits: false));
        t.Equal("4420", frame.Substring(8, 4), "the D code occupies characters 8..11 (before the number)");
        t.Equal("000004D2", frame.Substring(12, 8), "the device number is 8 hex digits: D1234 = 000004D2");

        return Task.CompletedTask;
    }

    private static Task ProtocolRoundTrips(TestContext t)
    {
        // 方言三元组必须唯一地解析回 mitsubishi-a1e-ascii，且不能与 1E 二进制 / 3E ASCII 撞车。
        var dialect = McProtocols.Resolve("mitsubishi-a1e-ascii");
        t.Ok(ReferenceEquals(Mc1eProfiles.Melsec, dialect.Profile), "1E ASCII uses the 1E device table");
        t.Equal(McEncoding.Ascii, dialect.Encoding, "the encoding is ASCII");
        t.Equal(McFrameKind.A1E, dialect.Frame, "the frame generation is A-compatible 1E");
        t.Equal("mitsubishi-a1e-ascii", McProtocols.ToProtocol(dialect), "the dialect round-trips to its name");

        t.Ok(ReferenceEquals(Mc1eAsciiCodec.Instance, Mc1eCodecs.For(McEncoding.Ascii)),
            "1E ASCII selects the 1E ASCII codec");
        t.Ok(ReferenceEquals(Mc1eCodec.Instance, Mc1eCodecs.For(McEncoding.Binary)),
            "1E binary selects the 1E binary codec");

        t.Equal(McEncoding.Ascii, Mc1eAsciiCodec.Instance.Encoding, "the codec declares ASCII");
        t.Equal("mitsubishi-a1e-ascii", Mc1eAsciiCodec.Instance.Protocol, "the codec declares its protocol name");
        t.Equal(4, Mc1eAsciiCodec.Instance.HeaderLength, "the codec reads a 4-character response header");

        return Task.CompletedTask;
    }

    // ── 辅助 ────────────────────────────────────────────────────────────

    /// <summary>本站站头：PC 号 FF、监视定时器 0010（手册 p.394 的 10H 例子）。</summary>
    private static McStation Station() => McStation.Default;

    private static McDeviceInfo Device(string name) =>
        Mc1eProfiles.Melsec.TryResolve(name, out var device)
            ? device
            : throw new InvalidOperationException($"no 1E device {name}");

    private static ushort Code(string name) => Device(name).Code;

    /// <summary>ASCII 文本 → 字节（帧内容就是纯文本，没有 STX/ETX）。</summary>
    private static byte[] Ascii(string text) => System.Text.Encoding.ASCII.GetBytes(text);

    private static string Text(ReadOnlySpan<byte> bytes) => System.Text.Encoding.ASCII.GetString(bytes);

    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);
}
