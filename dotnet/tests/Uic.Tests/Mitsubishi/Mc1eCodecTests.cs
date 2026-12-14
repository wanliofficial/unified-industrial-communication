using Uic.Codec.Mitsubishi;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// A 兼容 1E 报文级验收：每一串 hex 都能对到《MELSEC Communication Protocol Reference
/// Manual》SH-080008-AB 第 18 章的例子，不是「编码一次、解码一次、两边相等」的自洽断言。
///
/// 1E 与 3E 最容易被写错的地方全都不是「副头对不对」，而是这些：
/// <list type="bullet">
/// <item>请求里**没有数据长度字段**（3E 有），整帧长度只能由字段数算；</item>
/// <item>响应里**也没有长度字段**，收帧只能按「结束码 + 请求点数」推；</item>
/// <item>软元件码是 **2 字节 ASCII**（<c>D</c> = <c>4420H</c> → 线上 <c>20 44</c>）；</item>
/// <item>点数字段 1 字节，<c>00H</c> 表示 **256**。</item>
/// </list>
/// 所以用例的重点是「整帧逐字节」与「收帧长度」，而不是某一个字段单独成立。
/// </summary>
internal static class Mc1eCodecTests
{
    // ── 手册例子（二进制）：请求数据部分逐字节照抄 ────────────────────────
    // 完整帧 = 副头(1) + PC 号(1) + 监视定时器(2) + 请求数据（第 18.4 节各命令的图）。

    /// <summary>p.409「字写 D100 三点」的请求数据：8 字节软元件区 + 6 字节写数据。</summary>
    private const string WriteD100x3Data = "6400000020440300341276980901";

    /// <summary>p.408「位写 M50 十二点」的请求数据：8 字节软元件区 + 6 字节位数据。</summary>
    private const string WriteM50x12Data = "32000000204D0C00011101000001";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("a1e/read_word_request_frame", ReadWordRequestFrame));
        tests.Add(new TestCase("a1e/read_word_response_decodes", ReadWordResponseDecodes));
        tests.Add(new TestCase("a1e/read_bit_request_frame", ReadBitRequestFrame));
        tests.Add(new TestCase("a1e/read_bit_response_packs", ReadBitResponsePacks));
        tests.Add(new TestCase("a1e/write_word_request_frame", WriteWordRequestFrame));
        tests.Add(new TestCase("a1e/write_bit_request_frame", WriteBitRequestFrame));
        tests.Add(new TestCase("a1e/write_response_carries_no_data", WriteResponseCarriesNoData));
        tests.Add(new TestCase("a1e/points_256_encodes_zero", Points256EncodesZero));
        tests.Add(new TestCase("a1e/over_256_points_is_rejected", Over256PointsIsRejected));
        tests.Add(new TestCase("a1e/response_length_has_no_length_field", ResponseLengthHasNoLengthField));
        tests.Add(new TestCase("a1e/abnormal_end_code_5bh", AbnormalEndCode5b));
        tests.Add(new TestCase("a1e/unknown_end_code_keeps_raw_byte", UnknownEndCodeKeepsRawByte));
        tests.Add(new TestCase("a1e/read_subheader_must_match_the_command", ReadSubheaderMustMatchTheCommand));
        tests.Add(new TestCase("a1e/device_table", DeviceTable));
        tests.Add(new TestCase("a1e/word_unit_bit_device_is_rejected", WordUnitBitDeviceIsRejected));
        tests.Add(new TestCase("a1e/wrong_bit_unit_for_word_device_is_rejected", WrongBitUnitForWordDeviceIsRejected));
    }

    // ── 组帧 ────────────────────────────────────────────────────────────

    private static Task ReadWordRequestFrame(TestContext t)
    {
        // 副头 01H（字批量读）+ FFH（本站）+ 1000H（监视定时器 4 s，手册 p.394 例子）
        // + D100（64 00 00 00）+ 软元件代码 4420H（20 44）+ 3 点 + 固定值 00H。
        var frame = Mc1eCodec.Instance.BuildRead(
            Station(), Device("D"), 100, 3, bits: false);

        t.Equal("01FF10006400000020440300", Hex(frame), "1E word read is header + device area, no length field");
        t.Equal(12, frame.Length, "the request is exactly 12 bytes for a read");

        return Task.CompletedTask;
    }

    private static Task ReadBitRequestFrame(TestContext t)
    {
        // p.404 的例子：M100 起 12 点 —— 软元件代码 4D20H（20 4D）、点数 0CH。
        var frame = Mc1eCodec.Instance.BuildRead(
            Station(), Device("M"), 100, 12, bits: true);

        t.Equal("00FF100064000000204D0C00", Hex(frame), "1E bit read uses subheader 00H and the M device code");
        return Task.CompletedTask;
    }

    private static Task WriteWordRequestFrame(TestContext t)
    {
        // p.409：D100 = 1234H、D101 = 9876H、D102 = 0109H，每字线上小端。
        var data = Convert.FromHexString("341276980901");
        var frame = Mc1eCodec.Instance.BuildWrite(
            Station(), Device("D"), 100, 3, bits: false, data);

        t.Equal("03FF1000" + WriteD100x3Data, Hex(frame),
            "1E word write is the read request plus the write data");
        return Task.CompletedTask;
    }

    private static Task WriteBitRequestFrame(TestContext t)
    {
        // p.408：M50..M61 共 12 点，位对高 4 位在先 → 01 11 01 00 00 01。
        var data = Convert.FromHexString("011101000001");
        var frame = Mc1eCodec.Instance.BuildWrite(
            Station(), Device("M"), 50, 12, bits: true, data);

        t.Equal("02FF1000" + WriteM50x12Data, Hex(frame),
            "1E bit write packs two points per byte with the first point in the high nibble");
        return Task.CompletedTask;
    }

    private static Task Points256EncodesZero(TestContext t)
    {
        // 点数字段只占 1 字节，256 必须写成 00H（手册 p.402）——1E 里唯一「0 不是 0」的字段。
        var words = Mc1eCodec.Instance.BuildRead(Station(), Device("D"), 0, 256, bits: false);
        t.Equal((byte)0x00, words[10], "256 word points are encoded as 00H");
        t.Equal(12, words.Length, "a read frame does not grow with the point count");

        var bits = Mc1eCodec.Instance.BuildWrite(
            Station(), Device("M"), 0, 256, bits: true, new byte[128]);
        t.Equal((byte)0x00, bits[10], "256 bit points are also encoded as 00H");
        t.Equal(12 + 128, bits.Length, "256 bit points need 128 bytes of write data");
        t.Equal((byte)0x00, bits[12], "the packed payload starts right after the fixed value");

        return Task.CompletedTask;
    }

    private static Task Over256PointsIsRejected(TestContext t)
    {
        var ex = t.Throws<DriverException>(
            () => Mc1eCodec.Instance.BuildRead(Station(), Device("D"), 0, 257, bits: false),
            "257 words do not fit in the one-byte point field");
        t.Equal(ErrorKind.Address, ex.Kind, "an over-long request is an address (point table) error");
        t.Contains(ex.Message, "256", "the message names the 1E limit");

        return Task.CompletedTask;
    }

    private static Task WordUnitBitDeviceIsRejected(TestContext t)
    {
        // 1E 手册的「字单位」批量读写也能访问位软元件（p.406 的 Y40 × 32 点 = 2 字），
        // 但本版驱动只走位命令：位区一律 1 点 = 1 bit，不做 16 点/字的旁路。
        var ex = t.Throws<DriverException>(
            () => Mc1eCodec.Instance.BuildRead(Station(), Device("Y"), 40, 2, bits: false),
            "a word-unit read of a bit device is refused instead of being silently reinterpreted");
        t.Equal(ErrorKind.Address, ex.Kind, "that is a point table problem, not a link problem");

        return Task.CompletedTask;
    }

    private static Task WrongBitUnitForWordDeviceIsRejected(TestContext t)
    {
        var ex = t.Throws<DriverException>(
            () => Mc1eCodec.Instance.BuildRead(Station(), Device("D"), 0, 1, bits: true),
            "a bit-unit read of a word device is refused");
        t.Equal(ErrorKind.Address, ex.Kind, "mis-matched unit is a point table problem");

        return Task.CompletedTask;
    }

    // ── 收帧 ────────────────────────────────────────────────────────────

    private static Task ReadWordResponseDecodes(TestContext t)
    {
        // 正常响应 = 副头 81H（01H + 80H）+ 结束码 00H + 数据；数据顺序与请求同一套（每字小端）。
        var frame = Convert.FromHexString("8100341276980901");
        var data = Mc1eCodec.Instance.ParseRead(frame, 3, bits: false);

        t.Equal("341276980901", Hex(data), "three words are decoded little-endian on the wire");
        McWords.SwapInPlace(data);
        t.Equal((ushort)0x1234, McWords.ReadWord(data.AsSpan(0, 2)), "D100 = 1234H (manual p.409)");
        t.Equal((ushort)0x9876, McWords.ReadWord(data.AsSpan(2, 2)), "D101 = 9876H");
        t.Equal((ushort)0x0109, McWords.ReadWord(data.AsSpan(4, 2)), "D102 = 0109H");

        return Task.CompletedTask;
    }

    private static Task ReadBitResponsePacks(TestContext t)
    {
        // p.404：M100..M111 交替 ON/OFF → 10 10 10 10 10 10。
        var frame = Convert.FromHexString("8000101010101010");
        var data = Mc1eCodec.Instance.ParseRead(frame, 12, bits: true);

        t.Equal("101010101010", Hex(data), "twelve points are packed into six bytes");
        t.Ok(McWords.UnpackBit(data[0], 0), "M100 is ON (high nibble of the first byte)");
        t.Ok(!McWords.UnpackBit(data[0], 1), "M101 is OFF (low nibble of the first byte)");
        t.Ok(McWords.UnpackBit(data[5], 0), "M110 is ON");
        t.Ok(!McWords.UnpackBit(data[5], 1), "M111 is OFF");

        return Task.CompletedTask;
    }

    private static Task WriteResponseCarriesNoData(TestContext t)
    {
        // 写命令的响应只有副头 + 结束码：82H 位写、83H 字写。
        var bit = Mc1eCodec.Instance.ParseWrite(Convert.FromHexString("8200"));
        t.Ok(bit.Ok, "a bit write answered 82H 00H is a success");

        var word = Mc1eCodec.Instance.ParseWrite(Convert.FromHexString("8300"));
        t.Ok(word.Ok, "a word write answered 83H 00H is a success");

        // 把读响应当写响应用：副头对不上，必须当场失败而不是当成功。
        var ex = t.Throws<DriverException>(
            () => Mc1eCodec.Instance.ParseWrite(Convert.FromHexString("81003412")),
            "a read response is not a write response");
        t.Contains(ex.Message, "0x81", "the message carries the offending subheader");

        return Task.CompletedTask;
    }

    private static Task ResponseLengthHasNoLengthField(TestContext t)
    {
        // 1E 的收帧计划只有两个输入：结束码与「这一请求本来该有多少数据」。
        t.Equal(6, Mc1eCodec.Instance.ResponseBodyLength(Convert.FromHexString("8100"), 6),
            "a normal end code means the promised data follows");
        t.Equal(0, Mc1eCodec.Instance.ResponseBodyLength(Convert.FromHexString("8100"), 0),
            "a write response promises nothing, so nothing follows");
        t.Equal(1, Mc1eCodec.Instance.ResponseBodyLength(Convert.FromHexString("815B"), 6),
            "end code 5BH is followed by exactly one abnormal code");
        t.Equal(0, Mc1eCodec.Instance.ResponseBodyLength(Convert.FromHexString("8151"), 6),
            "any other end code terminates the response: no data at all");

        var ex = t.Throws<DriverException>(
            () => Mc1eCodec.Instance.ResponseBodyLength(Convert.FromHexString("D000"), 6),
            "a 3E subheader is not an answer to a 1E request");
        t.Contains(ex.Message, "A-compatible 1E", "the message names the frame generation");

        return Task.CompletedTask;
    }

    private static Task AbnormalEndCode5b(TestContext t)
    {
        // p.395：结束码 5BH + 异常码 10H = PC 号错误 —— 这是手册写明的唯一一种异常码语义。
        var ex = t.Throws<DriverException>(
            () => Mc1eCodec.Instance.ParseRead(Convert.FromHexString("815B10"), 3, bits: false),
            "an abnormal 1E response is not silently accepted");
        t.Equal(ErrorKind.Address, ex.Kind, "a PC number error sends the operator to the device labels");
        t.Contains(ex.Message, "0x5B", "the raw end code is kept in the message");
        t.Contains(ex.Message, "PC number", "the abnormal code is spelled out");

        return Task.CompletedTask;
    }

    private static Task UnknownEndCodeKeepsRawByte(TestContext t)
    {
        // 1E 章不列结束码表（p.395：参考所用模块的手册），所以未知码必须原样报出，
        // 不能悄悄塞进 3E 的 0xC0xx 表、也不能当成功。
        var ex = t.Throws<DriverException>(
            () => Mc1eCodec.Instance.ParseRead(Convert.FromHexString("8151"), 1, bits: false),
            "an unknown end code fails the window");
        t.Equal(ErrorKind.Protocol, ex.Kind, "an unknown device code is a protocol-level answer");
        t.Contains(ex.Message, "0x51", "the raw one-byte end code is preserved");

        // 结束码非零时设备不发数据：多出来的字节不能被当成读数。
        var withData = t.Throws<DriverException>(
            () => Mc1eCodec.Instance.ParseRead(Convert.FromHexString("81513412"), 1, bits: false),
            "a failed response cannot smuggle data in");
        t.Contains(withData.Message, "0x51", "still the same end code");

        return Task.CompletedTask;
    }

    private static Task ReadSubheaderMustMatchTheCommand(TestContext t)
    {
        // 位读只可能收到 80H；收到 81H 说明对端把「字读」的答案发过来了（或帧代际错配）。
        // 不挡这一道，12 点位的读数会按字解码成 6 个寄存器，现场看到的是一串离谱的值。
        var ex = t.Throws<DriverException>(
            () => Mc1eCodec.Instance.ParseRead(Convert.FromHexString("81003412"), 12, bits: true),
            "a word-read subheader cannot answer a bit read");
        t.Contains(ex.Message, "0x81", "the message names the wrong subheader");
        t.Contains(ex.Message, "0x80", "the message names the expected subheader");

        return Task.CompletedTask;
    }

    // ── 软元件表 ────────────────────────────────────────────────────────

    private static Task DeviceTable(TestContext t)
    {
        // 手册 p.398 的原值。码是 2 字节 ASCII：低字节是字符本身，高字节是 20H（空格）
        // 或 N/S/C（定时器/计数器的第二字符）。
        var table = new (string Name, ushort Code, bool Bit)[]
        {
            ("X", 0x5820, true), ("Y", 0x5920, true), ("M", 0x4D20, true), ("F", 0x4620, true),
            ("B", 0x4220, true), ("L", 0x4D20, true), ("S", 0x4D20, true),
            ("TS", 0x5453, true), ("TC", 0x5443, true), ("CS", 0x4353, true), ("CC", 0x4343, true),
            ("D", 0x4420, false), ("W", 0x5720, false), ("R", 0x5220, false),
            ("TN", 0x544E, false), ("CN", 0x434E, false),
        };

        foreach (var (name, code, bit) in table)
        {
            t.Ok(Mc1eProfiles.Melsec.TryResolve(name, out var device), $"{name} is in the 1E table");
            t.Equal(code, device.Code, $"{name}: 1E device code (manual p.398)");
            t.Equal(bit, device.IsBit, $"{name}: bit/word kind");
        }

        // 1E 是 A 系列世代：这些区不存在，必须拒绝而不是悄悄映射到别的字区。
        foreach (var absent in new[] { "ZR", "SD", "SM", "SW", "Z", "V", "DX", "DY", "SB" })
            t.Ok(!Mc1eProfiles.Melsec.TryResolve(absent, out _), $"{absent} does not exist in a 1E frame");

        // L / S 与 M 同码（手册：按 M 指定）——它们留在表里只是为了让现场点表照原样写。
        t.Ok(Mc1eProfiles.Melsec.TryResolve("L", out var l), "L resolves");
        t.Ok(Mc1eProfiles.Melsec.TryResolve("M", out var m), "M resolves");
        t.Equal(m.Code, l.Code, "L shares the M device code");

        return Task.CompletedTask;
    }

    // ── 辅助 ────────────────────────────────────────────────────────────

    /// <summary>本站站头：PC 号 FFH、监视定时器 0010H（手册 p.394 的 10H 例子）。</summary>
    private static McStation Station() => McStation.Default;

    private static McDeviceInfo Device(string name) =>
        Mc1eProfiles.Melsec.TryResolve(name, out var device)
            ? device
            : throw new InvalidOperationException($"no 1E device {name}");

    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);
}
