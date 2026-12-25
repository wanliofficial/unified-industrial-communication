using Uic.Codec.Df1;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// DF1 全双工的字节口径。所有帧都对着 Publication 1770-6.5.16 手抄：
/// BCC 两例来自 p.5-5、CRC 一帧来自 p.5-7 的「Use this frame to validate the CRC」。
///
/// 不做「编码再解码相等」的自洽断言——那只证明实现前后一致；这里钉的是**手册原文**，
/// 包括 <c>DLE</c> 双写、BCC 恰为 <c>10</c> 不双写、响应无 <c>FNC</c>、<c>FF</c> 地址展开。
/// </summary>
internal static class Df1CodecTests
{
    private const string FrameBcc1 = "1002080906000204031003E0";
    private const string FrameBcc2 = "100208090600101004031003D2";

    // p.5-7 的校验帧：DLE STX + 18 字节报文 + DLE ETX + CRC（低字节先）。
    private const string FrameCrcPayload = "0711410053B9" + "000000000000000000000000";
    private const string FrameCrc = "1002" + FrameCrcPayload + "1003" + "6B4C";

    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("df1/bcc_golden_frames", BccGoldenFrames));
        tests.Add(new TestCase("df1/crc_golden_frame", CrcGoldenFrame));
        tests.Add(new TestCase("df1/dle_escape_roundtrip", DleEscapeRoundtrip));
        tests.Add(new TestCase("df1/bcc_10_is_not_escaped", BccTenIsNotEscaped));
        tests.Add(new TestCase("df1/parser_control_symbols_and_noise", ParserControlSymbolsAndNoise));
        tests.Add(new TestCase("df1/parser_rejects_illegal_escape", ParserRejectsIllegalEscape));
        tests.Add(new TestCase("df1/read_request_frame", ReadRequestFrame));
        tests.Add(new TestCase("df1/write_request_frame", WriteRequestFrame));
        tests.Add(new TestCase("df1/read_reply_echoes_tns_and_has_no_fnc", ReadReplyEchoesTnsAndHasNoFnc));
        tests.Add(new TestCase("df1/reply_extended_status", ReplyExtendedStatus));
        tests.Add(new TestCase("df1/address_parse", AddressParse));
        tests.Add(new TestCase("df1/address_rejects_unlisted_types_and_suffixes", AddressRejectsUnlistedTypesAndSuffixes));
        tests.Add(new TestCase("df1/address_field_expands_at_255", AddressFieldExpandsAt255));
        tests.Add(new TestCase("df1/status_maps_to_error_kinds", StatusMapsToErrorKinds));
        tests.Add(new TestCase("df1/constants_match_the_manual", ConstantsMatchTheManual));
    }

    private static Task BccGoldenFrames(TestContext t)
    {
        var first = Bytes("08 09 06 00 02 04 03");
        var second = Bytes("08 09 06 00 10 04 03");

        t.Equal(FrameBcc1, Hex(Df1Frame.Encode(first, Df1ChecksumKind.Bcc)), "p.5-5 BCC frame");
        t.Equal(FrameBcc2, Hex(Df1Frame.Encode(second, Df1ChecksumKind.Bcc)), "p.5-5 BCC frame with escaped 10");

        var parser = new Df1LinkParser(Df1ChecksumKind.Bcc);
        var frames = parser.Feed(Bytes(FrameBcc1 + " " + FrameBcc2))
            .Where(e => e.Kind == Df1LinkEventKind.Frame)
            .ToArray();

        t.Equal(2, frames.Length, "two frames parsed");
        t.Equal(Hex(first), Hex(frames[0].Payload!), "first payload unescaped");
        t.Equal(Hex(second), Hex(frames[1].Payload!), "second payload unescaped (10 10 -> 10)");
        return Task.CompletedTask;
    }

    private static Task CrcGoldenFrame(TestContext t)
    {
        var frame = Bytes(FrameCrc);
        var payload = frame[2..^4];

        t.Equal(Hex(Bytes(FrameCrcPayload)), Hex(frame[2..^4]), "18-byte payload");
        t.Equal("1002" + FrameCrcPayload + "1003", Hex(frame[..^2]), "frame through DLE ETX");
        t.Equal((ushort)0x4C6B, Df1Checksum.FrameCrc(payload), "p.5-7 CRC over payload + ETX");
        t.Equal(Hex(frame), Hex(Df1Frame.Encode(payload, Df1ChecksumKind.Crc)), "CRC bytes low first");
        t.Equal("6B4C", Hex(frame[^2..]), "CRC on the wire is 6B 4C (low byte first)");
        return Task.CompletedTask;
    }

    private static Task DleEscapeRoundtrip(TestContext t)
    {
        // 报文里连出现 10 02（会被误当成 DLE STX）：编码后必须是 10 10 02，解码还原。
        var payload = Bytes("10 10 02 10 03 55");
        var frame = Df1Frame.Encode(payload, Df1ChecksumKind.Bcc);

        t.Contains(Hex(frame), "101002", "a data byte 10 before 02 is doubled");
        t.Equal(Hex(payload), Hex(new Df1LinkParser(Df1ChecksumKind.Bcc).Feed(frame)
            .Single(e => e.Kind == Df1LinkEventKind.Frame).Payload!), "the frame decodes back");
        return Task.CompletedTask;
    }

    private static Task BccTenIsNotEscaped(TestContext t)
    {
        // 0xF0 的模 256 补码和正好是 0x10：校验字节必须只发一个 10（p.5-4）。
        var frame = Df1Frame.Encode(new byte[] { 0xF0 }, Df1ChecksumKind.Bcc);

        t.Equal("1002F0100310", Hex(frame), "BCC = 10 is sent once, not 10 10");
        return Task.CompletedTask;
    }

    private static Task ParserControlSymbolsAndNoise(TestContext t)
    {
        // 帧外噪声必须忽略；控制码要逐个还原成事件（p.4-7）。
        var events = new Df1LinkParser(Df1ChecksumKind.Bcc)
            .Feed(Bytes("AA 55 10 06 10 0F 10 05 10 04"));

        t.Equal(4, events.Count, "four control events");
        t.Equal(Df1LinkEventKind.Ack, events[0].Kind, "10 06 -> ACK");
        t.Equal(Df1LinkEventKind.Nak, events[1].Kind, "10 0F -> NAK");
        t.Equal(Df1LinkEventKind.Enq, events[2].Kind, "10 05 -> ENQ");
        t.Equal(Df1LinkEventKind.Eot, events[3].Kind, "10 04 -> EOT");
        return Task.CompletedTask;
    }

    private static Task ParserRejectsIllegalEscape(TestContext t)
    {
        // 帧内 DLE 后只能跟 DLE 或 ETX；跟别的说明帧已错位，整帧丢弃。
        var events = new Df1LinkParser(Df1ChecksumKind.Bcc).Feed(Bytes("10 02 41 10 41"));

        t.Equal(1, events.Count, "one error event");
        t.Equal(Df1LinkEventKind.Error, events[0].Kind, "illegal escape is an error");
        return Task.CompletedTask;
    }

    private static Task ReadRequestFrame(TestContext t)
    {
        var address = Df1Address.Parse("N7:0", Df1Constants.ProtocolName);
        var payload = Df1Commands.BuildRead(0x01, 0x00, 0x0102, address, 2, Df1Constants.ProtocolName);

        t.Equal("01000F000201A20207890000", Hex(payload), "0F/A2 read N7:0 payload");
        t.Equal("100201000F000201A202078900001003B9",
            Hex(Df1Frame.Encode(payload, Df1ChecksumKind.Bcc)), "BCC B9");
        return Task.CompletedTask;
    }

    private static Task WriteRequestFrame(TestContext t)
    {
        var address = Df1Address.Parse("N7:0", Df1Constants.ProtocolName);
        var payload = Df1Commands.BuildWrite(
            0x01, 0x00, 0x0103, address, Bytes("34 12"), Df1Constants.ProtocolName);

        t.Equal("01000F000301AA02078900003412", Hex(payload), "0F/AA write N7:0=0x1234 payload");
        t.Equal("100201000F000301AA0207890000341210036A",
            Hex(Df1Frame.Encode(payload, Df1ChecksumKind.Bcc)), "BCC 6A");
        return Task.CompletedTask;
    }

    private static Task ReadReplyEchoesTnsAndHasNoFnc(TestContext t)
    {
        // 响应布局 SRC DST CMD|40 STS TNS [EXT STS] DATA——没有 FNC（p.7-17）。
        // 线上一律「DST 在前、SRC 在后」：主站 SRC=0，所以回包第 0 字节是 0（DST=主站）、第 1 字节是 1（SRC=从站）。
        var reply = Bytes("00 01 4F 00 02 01 34 12");
        var packet = Df1Packet.Decode(reply, Df1Constants.ProtocolName, "read");

        t.Ok(packet.IsReply, "CMD 4F is a reply");
        t.Equal((byte)0x0F, packet.Group, "the group strips the 0x40 bit");
        t.Equal((byte)0x00, packet.Destination, "byte0 is our station");
        t.Equal((byte)0x01, packet.Source, "byte1 is the PLC station");
        t.Equal((ushort)0x0102, packet.Transaction, "TNS echoed");
        t.Equal(null, packet.Function, "a reply carries no FNC");
        t.Equal(0, packet.Status, "STS ok");
        t.Equal("3412", Hex(packet.Data), "data is low byte first");

        t.Equal("3412", Hex(Df1Commands.ParseRead(reply, 0x0102, 2, Df1Constants.ProtocolName)),
            "ParseRead returns the window bytes");
        return Task.CompletedTask;
    }

    private static Task ReplyExtendedStatus(TestContext t)
    {
        var reply = Bytes("00 01 4F F0 02 01 23");
        var packet = Df1Packet.Decode(reply, Df1Constants.ProtocolName, "read");

        t.Equal((byte?)0xF0, packet.Status, "STS F0");
        t.Equal((byte?)0x23, packet.ExtendedStatus, "EXT STS follows STS");

        var error = t.Throws<DriverException>(
            () => Df1Commands.ParseRead(reply, 0x0102, 2, Df1Constants.ProtocolName),
            "a non-zero STS throws");
        t.Equal(ErrorKind.Timeout, error.Kind, "EXT STS 23 maps to a timeout");
        t.Contains(error.Message, "EXT STS 0x23", "the raw code is in the message");
        return Task.CompletedTask;
    }

    private static Task AddressParse(TestContext t)
    {
        var n = Df1Address.Parse("N7:0", Df1Constants.ProtocolName);
        t.Equal(Df1FileKind.Integer, n.Kind, "N is the integer file");
        t.Equal(7, n.FileNumber, "file 7");
        t.Equal((byte)0x89, n.FileTypeCode, "integer file type 0x89");
        t.Equal(0, n.WordOffset, "element 0 word 0");

        var bit = Df1Address.Parse("b3:5/12", Df1Constants.ProtocolName);
        t.Equal(Df1FileKind.Bit, bit.Kind, "lowercase b is accepted");
        t.Equal((byte)0x85, bit.FileTypeCode, "bit file type 0x85");
        t.Equal(12, bit.Bit, "bit 12");
        t.Equal("B3:5/12", bit.Text, "canonical text");

        var f = Df1Address.Parse("F8:3", Df1Constants.ProtocolName);
        t.Equal(Df1FileKind.Float, f.Kind, "F is float");
        t.Equal((byte)0x8A, f.FileTypeCode, "float file type 0x8A");
        t.Equal(6, f.WordOffset, "element 3 × 2 words");

        var pre = Df1Address.Parse("T4:0.PRE", Df1Constants.ProtocolName);
        t.Equal(Df1FileKind.Timer, pre.Kind, "T is timer");
        t.Equal(1, pre.SubElement, ".PRE is sub-element 1");
        t.Equal(1, pre.WordOffset, "timer element 0 word 1");

        var acc = Df1Address.Parse("C2:9.ACC", Df1Constants.ProtocolName);
        t.Equal(2, acc.SubElement, ".ACC is sub-element 2");
        t.Equal(9 * 3 + 2, acc.WordOffset, "counter element 9 word 2");
        t.Equal("C2:9.ACC", acc.Text, "canonical counter text");
        return Task.CompletedTask;
    }

    private static Task AddressRejectsUnlistedTypesAndSuffixes(TestContext t)
    {
        // 手册同页还列了 S/R/ST/A/BCD 与 I:O: 槽位，但元素布局各不相同——本版明确拒绝。
        foreach (var text in new[] { "S2:0", "R6:0", "ST9:0", "A1:0", "BCD3:0", "I:1.0", "O:0" })
        {
            var error = t.Throws<DriverException>(
                () => Df1Address.Parse(text, Df1Constants.ProtocolName), $"{text} is rejected");
            t.Equal(ErrorKind.Address, error.Kind, $"{text} is an address error");
        }

        t.Throws<DriverException>(
            () => Df1Address.Parse("F8:0/3", Df1Constants.ProtocolName), "float files have no /bit");
        t.Throws<DriverException>(
            () => Df1Address.Parse("N7:0.PRE", Df1Constants.ProtocolName), "N files have no sub-element");
        t.Throws<DriverException>(
            () => Df1Address.Parse("N7:0/16", Df1Constants.ProtocolName), "bit must be 0..15");
        return Task.CompletedTask;
    }

    private static Task AddressFieldExpandsAt255(TestContext t)
    {
        var field = new List<byte>();
        Df1Commands.AppendAddressField(field, 254, Df1Constants.ProtocolName, "encode");
        t.Equal("FE", Hex(field.ToArray()), "254 is one byte");

        field.Clear();
        Df1Commands.AppendAddressField(field, 255, Df1Constants.ProtocolName, "encode");
        t.Equal("FFFF00", Hex(field.ToArray()), "255 -> FF + low + high");

        field.Clear();
        Df1Commands.AppendAddressField(field, 300, Df1Constants.ProtocolName, "encode");
        t.Equal("FF2C01", Hex(field.ToArray()), "300 -> FF 2C 01");
        return Task.CompletedTask;
    }

    private static Task StatusMapsToErrorKinds(TestContext t)
    {
        t.Equal(ErrorKind.Address, Df1Status.Classify(0x50, null).Kind, "STS 50 is an addressing problem");
        t.Equal(ErrorKind.Permission, Df1Status.Classify(0x60, null).Kind, "STS 60 is command protection");
        t.Equal(ErrorKind.Connection, Df1Status.Classify(0x30, null).Kind, "STS 30 is a missing node");
        t.Equal(ErrorKind.Timeout, Df1Status.Classify(0x05, null).Kind, "local 05 is an application timeout");
        t.Equal(ErrorKind.Address, Df1Status.Classify(0xF0, 0x06).Kind, "EXT STS 06 is a bad file size");
        t.Equal(ErrorKind.Permission, Df1Status.Classify(0xF0, 0x0B).Kind, "EXT STS 0B is no privilege");
        t.Equal(ErrorKind.Timeout, Df1Status.Classify(0xF0, 0x23).Kind, "EXT STS 23 is a timeout");
        return Task.CompletedTask;
    }

    private static Task ConstantsMatchTheManual(TestContext t)
    {
        t.Equal("ab-df1", Df1Constants.ProtocolName, "protocol name");
        t.Equal(236, Df1Constants.DefaultReadBytes, "SLC 5/03 read limit p.7-17");
        t.Equal(234, Df1Constants.DefaultWriteBytes, "SLC 5/03 write limit p.7-18");
        t.Equal(254, Df1Constants.MaxStation, "0..376 octal nodes p.6-4");
        t.Equal((byte)0x10, Df1Constants.Dle, "DLE is 10h");
        return Task.CompletedTask;
    }

    // ── 辅助 ────────────────────────────────────────────────────────────

    private static byte[] Bytes(string hex) => Convert.FromHexString(hex.Replace(" ", ""));

    private static string Hex(ReadOnlySpan<byte> bytes) => Convert.ToHexString(bytes);
}
