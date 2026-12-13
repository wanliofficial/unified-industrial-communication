using Uic.Codec.Mitsubishi;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// MC 3E ASCII 报文级验收：帧字符按协议格式手算，解析再按同一份字符验证。
///
/// 与二进制用例同一条纪律：不用「编码一次、解码一次、两边相等」的自洽断言。
/// ASCII 特有的易错点有三处，这里逐条钉死：
/// <list type="number">
/// <item>请求数据长度从**监视定时器**起算、以**字符**计（读 42 字符帧 = <c>24</c>）；</item>
/// <item>响应数据长度从**端码**起算、以**字符**计（读 2 字 = <c>4 + 8 = 12</c>）；</item>
/// <item>字数据是「每字 4 字符、高位在前」，与二进制线上小端字节是同一语义的两种表示。</item>
/// </list>
/// 最后一条用「同一台 PLC、同一份数据」的双编码对照断言：两种编码解析出的
/// 规范字节必须逐字节相同——这是下游解码零改动的前提。
/// </summary>
internal static class McAsciiCodecTests
{
    private const string ReadD100x2 =
        "500000FF03FF000018001004010000000064A80002";

    private const string ReadM10x3 =
        "500000FF03FF00001800100401000100000A900003";

    private const string WriteD100 =
        "500000FF03FF00001C001014010000000064A800011234";

    private const string WriteM10 =
        "500000FF03FF00001900101401000100000A9000011";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("mc/ascii_read_word_request_frame", ReadWordRequestFrame));
        tests.Add(new TestCase("mc/ascii_read_bit_request_frame", ReadBitRequestFrame));
        tests.Add(new TestCase("mc/ascii_write_request_frames", WriteRequestFrames));
        tests.Add(new TestCase("mc/ascii_read_word_response_decodes", ReadWordResponseDecodes));
        tests.Add(new TestCase("mc/ascii_read_bit_response_packs_nibbles", ReadBitResponsePacksNibbles));
        tests.Add(new TestCase("mc/ascii_write_ok_response", WriteOkResponse));
        tests.Add(new TestCase("mc/ascii_matches_binary_canonical_bytes", MatchesBinaryCanonicalBytes));
        tests.Add(new TestCase("mc/ascii_rejects_malformed_response", RejectsMalformedResponse));
        tests.Add(new TestCase("mc/ascii_codec_registry", CodecRegistry));
    }

    private static Task ReadWordRequestFrame(TestContext t)
    {
        var frame = McAsciiCodec.Instance.BuildRead(McStation.Default, Device("D"), 100, 2, bits: false);

        t.Equal(ReadD100x2, Text(frame), "batch-read D100 x2 exactly matches the ASCII wire format");
        t.Equal(42, frame.Length, "the fixed request is 42 characters (18 header + 24 data)");

        // 数据长度从监视定时器起算：定时器 4 + 命令区 20 = 24 = 0x0018。
        t.Equal("0018", Text(frame.AsSpan(14, 4)), "request data length counts characters from the timer");
        t.Equal("0010", Text(frame.AsSpan(18, 4)), "watchdog timer");
        t.Equal("0401", Text(frame.AsSpan(22, 4)), "batch read command");
        t.Equal("0000", Text(frame.AsSpan(26, 4)), "word subcommand");
        t.Equal("000064", Text(frame.AsSpan(30, 6)), "device offset is 6 hex digits, high byte first");
        t.Equal("A8", Text(frame.AsSpan(36, 2)), "D device code");
        t.Equal("0002", Text(frame.AsSpan(38, 4)), "point count");

        return Task.CompletedTask;
    }

    private static Task ReadBitRequestFrame(TestContext t)
    {
        var frame = McAsciiCodec.Instance.BuildRead(McStation.Default, Device("M"), 10, 3, bits: true);

        t.Equal(ReadM10x3, Text(frame), "batch-read M10..M12 uses the bit subcommand");
        t.Equal("0001", Text(frame.AsSpan(26, 4)), "bit subcommand");
        t.Equal("00000A", Text(frame.AsSpan(30, 6)), "M10 offset");
        t.Equal("90", Text(frame.AsSpan(36, 2)), "M device code");

        return Task.CompletedTask;
    }

    private static Task WriteRequestFrames(TestContext t)
    {
        // D100 = 0x1234：数据字符是 4 位十六进制，高位在前。
        var word = McAsciiCodec.Instance.BuildWrite(
            McStation.Default, Device("D"), 100, 1, bits: false, Convert.FromHexString("3412"));

        t.Equal(WriteD100, Text(word), "batch-write D100 uses command 0x1401 and 4 data characters");
        t.Equal("001C", Text(word.AsSpan(14, 4)), "request data length 24 + 4 data characters");
        t.Equal("1401", Text(word.AsSpan(22, 4)), "write command");

        // M10 = ON：位数据每点 1 个字符。
        var bit = McAsciiCodec.Instance.BuildWrite(
            McStation.Default, Device("M"), 10, 1, bits: true, new[] { McWords.PackSingleBit(true) });

        t.Equal(WriteM10, Text(bit), "writing one bit sends one character");
        t.Equal("0019", Text(bit.AsSpan(14, 4)), "request data length 24 + 1 data character");

        return Task.CompletedTask;
    }

    private static Task ReadWordResponseDecodes(TestContext t)
    {
        // D100=0x1234、D101=0x5678：ASCII 数据每字 4 字符，高位在前。
        var frame = Ascii("D00000FF03FF00000C000012345678");
        var data = McAsciiCodec.Instance.ParseRead(frame, 2, bits: false);

        t.Equal("34127856", Convert.ToHexString(data), "ASCII words convert to the same little-endian bytes");

        var words = data.ToArray();
        McWords.SwapInPlace(words);
        t.Equal("12345678", Convert.ToHexString(words), "each register is byte-swapped to big-endian order");
        t.Equal((ushort)0x1234, McWords.ReadWord(words.AsSpan(0, 2)), "first word");
        t.Equal((ushort)0x5678, McWords.ReadWord(words.AsSpan(2, 2)), "second word");

        return Task.CompletedTask;
    }

    private static Task ReadBitResponsePacksNibbles(TestContext t)
    {
        // M10=1, M11=0, M12=1：3 个数据字符，重新按 2 点/字节打包成 0x10/0x10。
        var frame = Ascii("D00000FF03FF0000070000101");
        var data = McAsciiCodec.Instance.ParseRead(frame, 3, bits: true);

        t.Equal("1010", Convert.ToHexString(data), "bits are re-packed two per byte");
        t.Ok(McWords.UnpackBit(data[0], 0), "M10 is the high nibble");
        t.Ok(!McWords.UnpackBit(data[0], 1), "M11 is the low nibble");
        t.Ok(McWords.UnpackBit(data[1], 0), "M12 is the high nibble of the next byte");

        return Task.CompletedTask;
    }

    private static Task WriteOkResponse(TestContext t)
    {
        var result = McAsciiCodec.Instance.ParseWrite(Ascii("D00000FF03FF0000040000"));

        t.Ok(result.Ok, "end code 0000 is success");
        t.Contains(result.Description, "0x0000", "the code is kept in the description");

        return Task.CompletedTask;
    }

    private static Task MatchesBinaryCanonicalBytes(TestContext t)
    {
        // 同一台 PLC、同一份读结果，分别走二进制与 ASCII 解析：规范字节必须完全一致，
        // 否则「下游解码零改动」就是假的。
        var binary = McBinaryCodec.Instance.ParseRead(
            Convert.FromHexString("D00000FFFF03000600000034127856"), 2, bits: false);
        var ascii = McAsciiCodec.Instance.ParseRead(Ascii("D00000FF03FF00000C000012345678"), 2, bits: false);

        t.Equal(Convert.ToHexString(binary), Convert.ToHexString(ascii),
            "both encodings produce the same canonical word bytes");

        var binaryBits = McBinaryCodec.Instance.ParseRead(
            Convert.FromHexString("D00000FFFF0300040000001010"), 3, bits: true);
        var asciiBits = McAsciiCodec.Instance.ParseRead(Ascii("D00000FF03FF0000070000101"), 3, bits: true);

        t.Equal(Convert.ToHexString(binaryBits), Convert.ToHexString(asciiBits),
            "both encodings produce the same canonical bit bytes");

        return Task.CompletedTask;
    }

    private static Task RejectsMalformedResponse(TestContext t)
    {
        // 副头不是 D000。
        var badSubheader = Ascii("500000FF03FF0000040000");
        var ex = t.Throws<DriverException>(
            () => McAsciiCodec.Instance.ParseRead(badSubheader, 1, bits: false),
            "a wrong subheader is rejected");
        t.Equal(ErrorKind.Protocol, ex.Kind, "a framing problem is a protocol error");

        // 长度字段不是十六进制。
        var badLength = Ascii("D00000FF03FF000Z040000");
        t.Throws<DriverException>(
            () => McAsciiCodec.Instance.ParseRead(badLength, 1, bits: false),
            "a non-hex length field is rejected");

        // 头声称实际长度更长：帧被截断。
        t.Throws<DriverException>(
            () => McAsciiCodec.Instance.ParseRead(Ascii("D00000FF03FF00000C00001234"), 2, bits: false),
            "a truncated frame is rejected");

        // 数据字符数够、但不是十六进制。
        t.Throws<DriverException>(
            () => McAsciiCodec.Instance.ParseRead(Ascii("D00000FF03FF00000C00001Z345678"), 2, bits: false),
            "a non-hex word is rejected");

        // 位数据只接受 0/1。
        t.Throws<DriverException>(
            () => McAsciiCodec.Instance.ParseRead(Ascii("D00000FF03FF0000070000121"), 3, bits: true),
            "a non-boolean bit character is rejected");

        // 端码非零：按分类抛异常，原始端码保留。
        var err = t.Throws<DriverException>(
            () => McAsciiCodec.Instance.ParseRead(Ascii("D00000FF03FF000004C056"), 1, bits: false),
            "a non-zero end code is not a read success");
        t.Equal(ErrorKind.Address, err.Kind, "0xC056 is a device/address problem");
        t.Contains(err.Message, "0xC056", "the raw code is preserved");

        // 写响应带数据：说明对端错配了读响应。
        t.Throws<DriverException>(
            () => McAsciiCodec.Instance.ParseWrite(Ascii("D00000FF03FF00000800001234")),
            "a write response must carry no data");

        return Task.CompletedTask;
    }

    private static Task CodecRegistry(TestContext t)
    {
        t.Equal(McEncoding.Binary, McBinaryCodec.Instance.Encoding, "binary codec encoding");
        t.Equal(9, McBinaryCodec.Instance.HeaderLength, "binary header is 9 bytes");
        t.Equal(McEncoding.Ascii, McAsciiCodec.Instance.Encoding, "ascii codec encoding");
        t.Equal(18, McAsciiCodec.Instance.HeaderLength, "ascii header is 18 characters");

        t.Equal(McEncoding.Ascii, McCodecs.For(McEncoding.Ascii).Encoding, "For maps ASCII");
        t.Equal(McEncoding.Binary, McCodecs.For(McEncoding.Binary).Encoding, "For maps binary");

        t.Equal(McEncoding.Ascii, McCodecs.FromProtocol("mitsubishi-mc-3e-ascii"), "protocol name maps to ASCII");
        t.Equal(McEncoding.Binary, McCodecs.FromProtocol("mitsubishi-mc-3e"), "protocol name maps to binary");
        t.Ok(McCodecs.FromProtocol("modbus-tcp") is null, "an unrelated protocol is not an MC encoding");
        t.Equal("mitsubishi-mc-3e-ascii", McCodecs.ToProtocol(McEncoding.Ascii), "encoding maps back to its name");

        return Task.CompletedTask;
    }

    private static byte[] Ascii(string text) => System.Text.Encoding.ASCII.GetBytes(text);

    private static string Text(ReadOnlySpan<byte> bytes) => System.Text.Encoding.ASCII.GetString(bytes);

    private static McDeviceInfo Device(string name)
        => McAddress.TryResolve(name, out var device) ? device : throw new InvalidOperationException(name);
}
