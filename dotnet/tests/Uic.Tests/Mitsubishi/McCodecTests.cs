using Uic.Codec.Mitsubishi;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// MC 3E 报文级验收：帧字节按协议格式手算，解析再按同一份字节验证。
///
/// 不用「编码一次、解码一次、两边相等」的自洽断言：那只证明实现前后一致，
/// 证明不了它和三菱 PLC 说同一种语言。这里每一串 hex 都对着协议字段写出来
/// （副头、请求数据长度从监视定时器起算、软元件号 3 字节小端、点数、位打包
/// 高 4 位在先、端码小端），任何一处写错都会立刻失配。
/// </summary>
internal static class McCodecTests
{
    private const string ReadD100x2 =
        "500000FFFF03000C00100001040000640000A80200";

    private const string WriteD100 =
        "500000FFFF03000E00100001140000640000A801003412";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("mc/read_word_request_frame", ReadWordRequestFrame));
        tests.Add(new TestCase("mc/read_word_response_decodes", ReadWordResponseDecodes));
        tests.Add(new TestCase("mc/read_bit_request_frame", ReadBitRequestFrame));
        tests.Add(new TestCase("mc/read_bit_response_packs_nibbles", ReadBitResponsePacksNibbles));
        tests.Add(new TestCase("mc/write_word_request_frame", WriteWordRequestFrame));
        tests.Add(new TestCase("mc/write_ok_response", WriteOkResponse));
        tests.Add(new TestCase("mc/write_bit_request_frame", WriteBitRequestFrame));
        tests.Add(new TestCase("mc/error_end_code_frame", ErrorEndCodeFrame));
        tests.Add(new TestCase("mc/request_data_length_counts_from_timer", RequestLengthCountsFromTimer));
        tests.Add(new TestCase("mc/address_resolves_devices", AddressResolvesDevices));
        tests.Add(new TestCase("mc/address_rejects_unknown_device", AddressRejectsUnknownDevice));
        tests.Add(new TestCase("mc/words_swap_and_float32", WordsSwapAndFloat32));
        tests.Add(new TestCase("mc/end_code_table", EndCodeTable));
        tests.Add(new TestCase("mc/write_rejects_wrong_payload_length", WriteRejectsWrongPayload));
        tests.Add(new TestCase("mc/read_rejects_length_mismatch", ReadRejectsLengthMismatch));
        tests.Add(new TestCase("mc/read_rejects_point_count_over_limit", ReadRejectsOverLimit));
    }

    private static Task ReadWordRequestFrame(TestContext t)
    {
        var frame = McRead.BuildRequest(McStation.Default, Device("D"), 100, 2, bits: false);
        t.Equal(ReadD100x2, Hex(frame), "batch-read D100 x2 exactly matches the wire format");

        // 9 字节头 + 12 字节请求数据（定时器 2 + 命令区 10）。
        t.Equal(21, frame.Length, "frame length");
        t.Equal(0x0C, frame[7], "request data length low byte counts from the timer");
        t.Equal(0x00, frame[8], "request data length high byte");

        return Task.CompletedTask;
    }

    private static Task ReadWordResponseDecodes(TestContext t)
    {
        // D100=0x1234、D101=0x5678，线上每个字低字节在前。
        var frame = Convert.FromHexString("D00000FFFF03000600000034127856");
        var data = McRead.ParseResponse(frame, McRead.DataBytes(2, bits: false));

        t.Equal("34127856", Hex(data), "raw word data is little-endian per register");

        // 字对调后交给 ValueCodec，得到大端寄存器序列。
        var words = data.ToArray();
        McWords.SwapInPlace(words);
        t.Equal("12345678", Hex(words), "each register is byte-swapped to big-endian order");
        t.Equal((ushort)0x1234, McWords.ReadWord(words.AsSpan(0, 2)), "first word");
        t.Equal((ushort)0x5678, McWords.ReadWord(words.AsSpan(2, 2)), "second word");

        return Task.CompletedTask;
    }

    private static Task ReadBitRequestFrame(TestContext t)
    {
        var frame = McRead.BuildRequest(McStation.Default, Device("M"), 10, 3, bits: true);
        t.Equal("500000FFFF03000C001000010401000A0000900300", Hex(frame),
            "batch-read M10..M12 uses the bit subcommand");
        t.Equal(0x0001, (ushort)(frame[13] | (frame[14] << 8)), "subcommand 0x0001");
        return Task.CompletedTask;
    }

    private static Task ReadBitResponsePacksNibbles(TestContext t)
    {
        // M10=1, M11=0, M12=1：两字节，先出现的点在高 4 位。
        var frame = Convert.FromHexString("D00000FFFF0300040000001010");
        var data = McRead.ParseResponse(frame, McRead.DataBytes(3, bits: true));

        t.Equal("1010", Hex(data), "bits are packed two per byte");
        t.Ok(McWords.UnpackBit(data[0], 0), "M10 is the high nibble");
        t.Ok(!McWords.UnpackBit(data[0], 1), "M11 is the low nibble");
        t.Ok(McWords.UnpackBit(data[1], 0), "M12 is the high nibble of the next byte");

        // 写方向的高 4 位（bit4），不是 bit0。
        t.Equal((byte)0x10, McWords.PackSingleBit(true), "ON is 0x10, not 0x01");
        t.Equal((byte)0x00, McWords.PackSingleBit(false), "OFF is 0x00");
        t.Equal((byte)0x11, McWords.PackPair(true, true), "a pair packs both nibbles");

        return Task.CompletedTask;
    }

    private static Task WriteWordRequestFrame(TestContext t)
    {
        // D100 = 0x1234：1 点，数据按线上小端写 34 12。
        var frame = McWrite.BuildRequest(
            McStation.Default, Device("D"), 100, 1, bits: false, Convert.FromHexString("3412"));

        t.Equal(WriteD100, Hex(frame), "batch-write D100 uses command 0x1401");
        t.Equal(0x0E, frame[7], "request data length 12 + 2 data bytes");

        return Task.CompletedTask;
    }

    private static Task WriteOkResponse(TestContext t)
    {
        var frame = Convert.FromHexString("D00000FFFF030002000000");
        var result = McWrite.ParseResponse(frame);

        t.Ok(result.Ok, "end code 0x0000 is success");
        t.Contains(result.Description, "0x0000", "the code is kept in the description");

        return Task.CompletedTask;
    }

    private static Task WriteBitRequestFrame(TestContext t)
    {
        var frame = McWrite.BuildRequest(
            McStation.Default, Device("M"), 10, 1, bits: true, new[] { McWords.PackSingleBit(true) });

        t.Equal("500000FFFF03000D001000011401000A000090010010", Hex(frame),
            "writing one bit sends one packed byte");
        t.Equal(0x0D, frame[7], "12 + 1 data byte");

        return Task.CompletedTask;
    }

    private static Task ErrorEndCodeFrame(TestContext t)
    {
        var frame = Convert.FromHexString("D00000FFFF0300020056C0");
        var parsed = McFrame.ParseResponse(frame, out var endCode);

        t.Equal((ushort)0xC056, endCode, "end code is little-endian");
        t.Equal(0, parsed.Length, "an error response carries no data");

        var ex = t.Throws<DriverException>(
            () => McRead.ParseResponse(frame, 2), "a non-zero end code is not a read success");
        t.Equal(ErrorKind.Address, ex.Kind, "0xC056 is a device/address problem");
        t.Contains(ex.Message, "0xC056", "the raw code is preserved for the field engineer");

        return Task.CompletedTask;
    }

    private static Task RequestLengthCountsFromTimer(TestContext t)
    {
        // 不同命令区的长度必须跟着变：12（读 2 字）/ 13（写 1 位）/ 14（写 1 字）。
        var read = McRead.BuildRequest(McStation.Default, Device("D"), 0, 2, bits: false);
        var writeBit = McWrite.BuildRequest(McStation.Default, Device("M"), 0, 1, bits: true, new byte[] { 0 });
        var writeWord = McWrite.BuildRequest(McStation.Default, Device("D"), 0, 1, bits: false, new byte[] { 0, 0 });

        t.Equal(0x0C, read[7], "read request data length");
        t.Equal(0x0D, writeBit[7], "bit write request data length");
        t.Equal(0x0E, writeWord[7], "word write request data length");
        t.Equal(read.Length, 9 + 0x0C, "frame length = header + data length");
        t.Equal(writeBit.Length, 9 + 0x0D, "bit write frame length");
        t.Equal(writeWord.Length, 9 + 0x0E, "word write frame length");

        return Task.CompletedTask;
    }

    private static Task AddressResolvesDevices(TestContext t)
    {
        foreach (var (name, code, isBit) in new[]
                 {
                     ("D", (byte)0xA8, false), ("W", (byte)0xB4, false), ("ZR", (byte)0xB0, false),
                     ("M", (byte)0x90, true), ("X", (byte)0x9C, true), ("Y", (byte)0x9D, true),
                     ("B", (byte)0xA0, true), ("SM", (byte)0x91, true),
                 })
        {
            t.Ok(McAddress.TryResolve(name, out var device), $"{name} is supported");
            t.Equal(code, device.Code, $"{name} device code");
            t.Equal(isBit, device.IsBit, $"{name} bit/word kind");
        }

        // 大小写不敏感：配置里写小写不该变成「未知软元件」。
        t.Ok(McAddress.TryResolve("d", out var lower), "lower-case device name");
        t.Equal("D", lower.Name, "the canonical name is upper-case");

        return Task.CompletedTask;
    }

    private static Task AddressRejectsUnknownDevice(TestContext t)
    {
        t.Ok(!McAddress.TryResolve("Q", out _), "Q is not a supported device");
        t.Ok(!McAddress.TryResolve("", out _), "empty device name");
        t.Ok(!McAddress.TryResolve("D100", out _), "the device name is not the whole address");

        var supported = string.Join(",", McAddress.SupportedDeviceNames);
        t.Contains(supported, "D", "the diagnostic list names D");
        t.Contains(supported, "ZR", "the diagnostic list names ZR");

        return Task.CompletedTask;
    }

    private static Task WordsSwapAndFloat32(TestContext t)
    {
        var one = Convert.FromHexString("3412").ToArray();
        McWords.SwapInPlace(one);
        t.Equal("1234", Hex(one), "0x1234 on the wire is 34 12");

        // float32 1.0 = 0x3F800000。三菱按低字在前 + 字内小端：D100=0x0000,D101=0x3F80 → 00 00 80 3F。
        var f = Convert.FromHexString("0000803F").ToArray();
        McWords.SwapInPlace(f);
        t.Equal("00003F80", Hex(f), "after the word swap the registers read D100=0000, D101=3F80");

        // 再套 CDAB（字对调）才是 1.0 的大端字节序；这里只钉住「字对调」这一步的职责边界。
        var cdab = f.ToArray();
        ValueCodec.Normalize(cdab, DataFormat.CDAB);
        t.Equal("3F800000", Hex(cdab), "CDAB then yields the canonical float32 bytes");
        t.Equal(1f, BitConverter.Int32BitsToSingle(
            (cdab[0] << 24) | (cdab[1] << 16) | (cdab[2] << 8) | cdab[3]), "the value is 1.0");

        // 位取用字值，不是字节。
        t.Ok(McWords.Bit(0x0008, 3), "bit 3 of 0x0008");
        t.Ok(!McWords.Bit(0x0008, 2), "bit 2 of 0x0008");

        return Task.CompletedTask;
    }

    private static Task EndCodeTable(TestContext t)
    {
        var ok = McEndCode.Classify(0x0000);
        t.Ok(ok.Ok, "0x0000 succeeds");

        var address = McEndCode.Classify(0xC056);
        t.Ok(!address.Ok, "0xC056 fails");
        t.Equal(ErrorKind.Address, address.Kind, "starting device out of range is an address problem");

        var count = McEndCode.Classify(0xC052);
        t.Equal(ErrorKind.Address, count.Kind, "point count out of range");

        var unsupported = McEndCode.Classify(0xC059);
        t.Equal(ErrorKind.Unsupported, unsupported.Kind, "unknown command is unsupported");

        var payload = McEndCode.Classify(0xC060);
        t.Equal(ErrorKind.Protocol, payload.Kind, "bad request data is a protocol problem");
        t.Contains(payload.Description, "0xC060", "the raw code is kept");

        var unknown = McEndCode.Classify(0x1234);
        t.Equal(ErrorKind.Protocol, unknown.Kind, "unrecognized codes stay protocol, never address");
        t.Contains(unknown.Description, "0x1234", "the raw code is kept");

        return Task.CompletedTask;
    }

    private static Task WriteRejectsWrongPayload(TestContext t)
    {
        // 1 个字需要 2 字节；给 1 字节说明驱动编码错了，必须当场拒绝而不是发出去。
        var ex = t.Throws<DriverException>(
            () => McWrite.BuildRequest(McStation.Default, Device("D"), 0, 1, false, new byte[] { 0x00 }),
            "a short payload is rejected");
        t.Equal(ErrorKind.Internal, ex.Kind, "a malformed payload is our bug, not the device's");
        t.Contains(ex.Message, "2", "the message names the expected byte count");

        return Task.CompletedTask;
    }

    private static Task ReadRejectsLengthMismatch(TestContext t)
    {
        // 头声称 6 字节（端码 2 + 数据 4），但只给 1 字（2 字节）就会被点数断言拦住。
        var frame = Convert.FromHexString("D00000FFFF03000600000034127856");
        var ex = t.Throws<DriverException>(
            () => McRead.ParseResponse(frame, 6), "a short response cannot satisfy a 3-word read");
        t.Equal(ErrorKind.Protocol, ex.Kind, "a length mismatch is a protocol error");
        t.Contains(ex.Message, "4", "the message names the actual byte count");

        // 副头不是 D0：协议错，不能当数据解析。
        var bad = Convert.FromHexString("500000FFFF030002000000");
        t.Throws<DriverException>(() => McFrame.ParseResponse(bad, out _), "a wrong subheader is rejected");

        return Task.CompletedTask;
    }

    private static Task ReadRejectsOverLimit(TestContext t)
    {
        var ex = t.Throws<DriverException>(
            () => McRead.BuildRequest(McStation.Default, Device("D"), 0, McConstants.MaxReadWords + 1, false),
            "a single request over the word limit is rejected up front");
        t.Equal(ErrorKind.Address, ex.Kind, "over-limit is an address/config error");
        t.Contains(ex.Message, McConstants.MaxReadWords.ToString(), "the message names the limit");

        return Task.CompletedTask;
    }

    private static McDeviceInfo Device(string name)
        => McAddress.TryResolve(name, out var device) ? device : throw new InvalidOperationException(name);

    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);
}