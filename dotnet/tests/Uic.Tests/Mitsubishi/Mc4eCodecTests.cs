using Uic.Codec.Mitsubishi;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// iQ-R 4E 报文级验收：每一串 hex 都能对到《MELSEC Communication Protocol Reference
/// Manual》SH-080008-AB 第 5 章（报文格式，p.39–44）与第 8 章（批量读写，p.65–96）的字段定义。
///
/// 4E 与 3E 的差别只有三处，用例就钉这三处：
/// <list type="bullet">
/// <item>副头多 4 字节：<c>54 00</c> + 序号 2 + 保留 2（响应 <c>D4 00</c> + 回显序号）；</item>
/// <item>软元件区 6 → 8 字节：设备号 **4 字节** + 设备码 **2 字节**；</item>
/// <item>子命令 <c>0002/0003</c>（Q/L 是 <c>0000/0001</c>）。</item>
/// </list>
/// 长度字段的口径与 3E 一致：请求从**监视定时器**算起、响应从**端码**算起。
/// 所以断言都钉「整帧逐字节」与「收帧长度」，不是「编码一次、解码一次、两边相等」。
/// </summary>
internal static class Mc4eCodecTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("4e/read_word_request_frame", ReadWordRequestFrame));
        tests.Add(new TestCase("4e/read_bit_request_frame", ReadBitRequestFrame));
        tests.Add(new TestCase("4e/write_word_request_frame", WriteWordRequestFrame));
        tests.Add(new TestCase("4e/write_bit_request_frame", WriteBitRequestFrame));
        tests.Add(new TestCase("4e/read_word_response_decodes", ReadWordResponseDecodes));
        tests.Add(new TestCase("4e/read_bit_response_packs", ReadBitResponsePacks));
        tests.Add(new TestCase("4e/write_response_carries_no_data", WriteResponseCarriesNoData));
        tests.Add(new TestCase("4e/response_length_field_is_from_end_code", ResponseLengthFieldIsFromEndCode));
        tests.Add(new TestCase("4e/subheader_must_be_d400", SubheaderMustBeD400));
        tests.Add(new TestCase("4e/end_code_error_is_classified", EndCodeErrorIsClassified));
        tests.Add(new TestCase("4e/over_960_words_is_rejected", Over960WordsIsRejected));
        tests.Add(new TestCase("4e/over_7168_bits_is_rejected", Over7168BitsIsRejected));
        tests.Add(new TestCase("4e/device_table_matches_3e_zero_extended", DeviceTableMatches3eZeroExtended));
        tests.Add(new TestCase("4e/word_unit_bit_device_is_rejected", WordUnitBitDeviceIsRejected));
        tests.Add(new TestCase("4e/serial_number_is_fixed", SerialNumberIsFixed));
        tests.Add(new TestCase("4e/device_number_is_four_bytes", DeviceNumberIsFourBytes));
        tests.Add(new TestCase("4e/protocol_round_trips", ProtocolRoundTrips));
    }

    // ── 组帧 ────────────────────────────────────────────────────────────

    private static Task ReadWordRequestFrame(TestContext t)
    {
        // 站头：副头 5400 + 序号 0100 + 保留 0000 + 网络 00 + PC FF + I/O FF03 + 站 00。
        // 长度 0E00 = 监视定时器 2 + 请求数据 12；命令 0104、子命令 0200、号 64000000、码 A800、点数 0300。
        var frame = Mc4eCodec.Instance.BuildRead(Station(), Device("D"), 100, 3, bits: false);

        t.Equal("54000100000000FFFF03000E0010000104020064000000A8000300", Hex(frame),
            "4E word read: serial + 4-byte device number + 2-byte device code");
        t.Equal(27, frame.Length, "the request is a 15-byte header plus 12 bytes of request data");

        return Task.CompletedTask;
    }

    private static Task ReadBitRequestFrame(TestContext t)
    {
        var frame = Mc4eCodec.Instance.BuildRead(Station(), Device("M"), 100, 12, bits: true);

        t.Equal("54000100000000FFFF03000E001000010403006400000090000C00", Hex(frame),
            "4E bit read uses subcommand 0003 and the M device code 0090");
        return Task.CompletedTask;
    }

    private static Task WriteWordRequestFrame(TestContext t)
    {
        // D100 = 1234H、D101 = 9876H、D102 = 0109H，线上每字小端。
        var data = Convert.FromHexString("341276980901");
        var frame = Mc4eCodec.Instance.BuildWrite(Station(), Device("D"), 100, 3, bits: false, data);

        t.Equal("54000100000000FFFF0300140010000114020064000000A8000300341276980901", Hex(frame),
            "4E word write is the read request plus two bytes per word");
        return Task.CompletedTask;
    }

    private static Task WriteBitRequestFrame(TestContext t)
    {
        // M50..M61 共 12 点，二进制 01 11 01 00 00 01 展开成 011101000001。
        var data = Convert.FromHexString("011101000001");
        var frame = Mc4eCodec.Instance.BuildWrite(Station(), Device("M"), 50, 12, bits: true, data);

        t.Equal("54000100000000FFFF030014001000011403003200000090000C00011101000001", Hex(frame),
            "4E bit write stores two points per byte, first point in the high nibble");
        return Task.CompletedTask;
    }

    private static Task SerialNumberIsFixed(TestContext t)
    {
        // 序号是「外部设备侧为识别报文而加的任意值」（p.42），响应原样回显。
        // 本驱动一问一答、不并发，所以固定 0x0001；这里钉住它不会悄悄变成自增。
        var frame = Mc4eCodec.Instance.BuildRead(Station(), Device("D"), 0, 1, bits: false);
        t.Equal("0100", Hex(frame.AsSpan(2, 2)), "the serial number is the fixed 0x0001");
        t.Equal("0000", Hex(frame.AsSpan(4, 2)), "the two reserved bytes stay zero");

        return Task.CompletedTask;
    }

    private static Task DeviceNumberIsFourBytes(TestContext t)
    {
        // 设备号是 4 字节小端（p.66），不是 3E 的 3 字节。
        var frame = Mc4eCodec.Instance.BuildRead(Station(), Device("D"), 0x12345678, 1, bits: false);
        t.Equal("78563412", Hex(frame.AsSpan(19, 4)), "the device number is four bytes little-endian");

        return Task.CompletedTask;
    }

    // ── 收帧 ────────────────────────────────────────────────────────────

    private static Task ReadWordResponseDecodes(TestContext t)
    {
        // 响应 = D400 + 回显序号 0100 + 保留 0000 + 路径 + 长度 0800 + 端码 0000 + 三字小端。
        var frame = Convert.FromHexString("D4000100000000FFFF030008000000341276980901");
        var data = Mc4eCodec.Instance.ParseRead(frame, 3, bits: false);

        t.Equal("341276980901", Hex(data), "three words are decoded little-endian on the wire");
        McWords.SwapInPlace(data);
        t.Equal((ushort)0x1234, McWords.ReadWord(data.AsSpan(0, 2)), "D100 = 1234H");
        t.Equal((ushort)0x9876, McWords.ReadWord(data.AsSpan(2, 2)), "D101 = 9876H");
        t.Equal((ushort)0x0109, McWords.ReadWord(data.AsSpan(4, 2)), "D102 = 0109H");

        return Task.CompletedTask;
    }

    private static Task ReadBitResponsePacks(TestContext t)
    {
        // M100..M111 交替 ON/OFF → 响应 0000 + 101010101010。
        var frame = Convert.FromHexString("D4000100000000FFFF030008000000101010101010");
        var data = Mc4eCodec.Instance.ParseRead(frame, 12, bits: true);

        t.Equal("101010101010", Hex(data), "twelve points are packed into six bytes");
        t.Ok(McWords.UnpackBit(data[0], 0), "M100 is ON (first point = high nibble)");
        t.Ok(!McWords.UnpackBit(data[0], 1), "M101 is OFF");
        t.Ok(McWords.UnpackBit(data[5], 0), "M110 is ON");
        t.Ok(!McWords.UnpackBit(data[5], 1), "M111 is OFF");

        return Task.CompletedTask;
    }

    private static Task WriteResponseCarriesNoData(TestContext t)
    {
        // 写命令的响应只有头 + 端码：长度 0200、端码 0000。
        var result = Mc4eCodec.Instance.ParseWrite(
            Convert.FromHexString("D4000100000000FFFF030002000000"));
        t.Ok(result.Ok, "a write answered 0000 is a success");

        // 写响应带了数据：说明对端把读响应错配过来了，不能猜着当成功。
        var withData = t.Throws<DriverException>(
            () => Mc4eCodec.Instance.ParseWrite(
                Convert.FromHexString("D4000100000000FFFF030008000000341276980901")),
            "a write response with data is refused");
        t.Equal(ErrorKind.Protocol, withData.Kind, "that is a protocol-level mismatch");

        return Task.CompletedTask;
    }

    private static Task ResponseLengthFieldIsFromEndCode(TestContext t)
    {
        // 4E 的收帧计划直接取头里的长度字段（偏移 11），它从端码算起。
        var header = Convert.FromHexString("D4000100000000FFFF03000800");
        t.Equal(8, Mc4eCodec.Instance.ResponseBodyLength(header, 6),
            "the length field is returned verbatim (end code + data)");

        // 长度字段小于端码 2 字节：坏帧，不能拿去分配缓冲。
        var bad = Convert.FromHexString("D4000100000000FFFF03000100");
        var ex = t.Throws<DriverException>(
            () => Mc4eCodec.Instance.ResponseBodyLength(bad, 0),
            "an implausible length field is refused");
        t.Equal(ErrorKind.Protocol, ex.Kind, "a bad length is a protocol error");

        return Task.CompletedTask;
    }

    private static Task SubheaderMustBeD400(TestContext t)
    {
        // 3E 的 D000 走到 4E 收帧说明端口说的是另一代帧：继续读数据只会读进下一次响应。
        var ex = t.Throws<DriverException>(
            () => Mc4eCodec.Instance.ResponseBodyLength(
                Convert.FromHexString("D0000100000000FFFF03000800"), 6),
            "a 3E subheader is not an answer to a 4E request");
        t.Contains(ex.Message, "0xD400", "the message names the expected 4E subheader");

        return Task.CompletedTask;
    }

    private static Task EndCodeErrorIsClassified(TestContext t)
    {
        // 端码 C05C = 软元件代码错误：归 address，原始端码保留在消息里。
        var ex = t.Throws<DriverException>(
            () => Mc4eCodec.Instance.ParseRead(
                Convert.FromHexString("D4000100000000FFFF030002005CC0"), 1, bits: false),
            "an abnormal 4E response is not silently accepted");
        t.Equal(ErrorKind.Address, ex.Kind, "a device code error sends the operator to the point table");
        t.Contains(ex.Message, "0xC05C", "the raw end code is kept in the message");

        return Task.CompletedTask;
    }

    private static Task Over960WordsIsRejected(TestContext t)
    {
        var ex = t.Throws<DriverException>(
            () => Mc4eCodec.Instance.BuildRead(Station(), Device("D"), 0, 961, bits: false),
            "961 words exceed the iQ-R 960-word batch limit");
        t.Equal(ErrorKind.Address, ex.Kind, "an over-long request is an address (point table) error");
        t.Contains(ex.Message, "960", "the message names the iQ-R limit");

        return Task.CompletedTask;
    }

    private static Task Over7168BitsIsRejected(TestContext t)
    {
        var ex = t.Throws<DriverException>(
            () => Mc4eCodec.Instance.BuildRead(Station(), Device("M"), 0, 7169, bits: true),
            "7169 bits exceed the iQ-R 7168-bit batch limit");
        t.Equal(ErrorKind.Address, ex.Kind, "an over-long request is an address (point table) error");
        t.Contains(ex.Message, "7168", "the message names the iQ-R limit");

        return Task.CompletedTask;
    }

    private static Task WordUnitBitDeviceIsRejected(TestContext t)
    {
        var ex = t.Throws<DriverException>(
            () => Mc4eCodec.Instance.BuildRead(Station(), Device("M"), 0, 1, bits: false),
            "a word-unit read of a bit device is refused");
        t.Equal(ErrorKind.Address, ex.Kind, "mis-matched unit is a point table problem");

        return Task.CompletedTask;
    }

    // ── 软元件表 ────────────────────────────────────────────────────────

    private static Task DeviceTableMatches3eZeroExtended(TestContext t)
    {
        // iQ-R 的码是 3E 码的 2 字节零扩展（手册 p.68），所以表原样复用 McProfiles.Melsec。
        // 逐项断言：码 <= 0xFF，且线上是「低字节在前」的 2 字节。
        foreach (var name in McProfiles.Melsec.SupportedDeviceNames)
        {
            var device = Device(name);
            t.Ok(device.Code <= 0xFF, $"{name}: the iQ-R code is a zero-extended 3E code");

            var frame = Mc4eCodec.Instance.BuildRead(Station(), device, 0, 1, bits: device.IsBit);
            t.Equal($"{device.Code & 0xFF:X2}{device.Code >> 8:X2}", Hex(frame.AsSpan(23, 2)),
                $"{name}: the device code is written as two bytes little-endian");
        }

        return Task.CompletedTask;
    }

    private static Task ProtocolRoundTrips(TestContext t)
    {
        var dialect = McProtocols.Resolve("mitsubishi-mc-4e");
        t.Ok(ReferenceEquals(McProfiles.Melsec, dialect.Profile), "4E reuses the Melsec device table");
        t.Equal(McEncoding.Binary, dialect.Encoding, "the encoding is binary");
        t.Equal(McFrameKind.R4E, dialect.Frame, "the frame generation is iQ-R 4E");
        t.Equal("mitsubishi-mc-4e", McProtocols.ToProtocol(dialect), "the dialect round-trips to its name");

        t.Ok(ReferenceEquals(Mc4eCodec.Instance, Mc4eCodec.Instance), "the codec is a stateless singleton");
        t.Equal(McEncoding.Binary, Mc4eCodec.Instance.Encoding, "the codec declares binary");
        t.Equal("mitsubishi-mc-4e", Mc4eCodec.Instance.Protocol, "the codec declares its protocol name");
        t.Equal(13, Mc4eCodec.Instance.HeaderLength, "the codec reads a 13-byte response header");
        t.Equal(960, Mc4eCodec.Instance.MaxReadWords, "the word read limit is 960");
        t.Equal(7168, Mc4eCodec.Instance.MaxReadBits, "the bit read limit is 7168");

        return Task.CompletedTask;
    }

    // ── 辅助 ────────────────────────────────────────────────────────────

    private static McStation Station() => McStation.Default;

    private static McDeviceInfo Device(string name) =>
        McProfiles.Melsec.TryResolve(name, out var device)
            ? device
            : throw new InvalidOperationException($"no Melsec device {name}");

    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);
}
