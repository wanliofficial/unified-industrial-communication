using System.Buffers.Binary;
using Uic.Codec.Fins;
using Uic.Codec.HostLink;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// Host Link 的字符口径：ASCII 外壳、FCS、FA（FINS over Host Link）与 C-mode 两种负载。
///
/// 每条黄金串都按 W342-E1-14 的字节布局手算，而不是「编码再解码相等」：
/// 自洽断言只证明实现前后一致，证明不了它和 PLC 说同一种语言。
/// </summary>
internal static class HostLinkCodecTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("hostlink/fcs_xors_ascii_and_pads_to_two_digits", FcsXorsAscii));
        tests.Add(new TestCase("hostlink/frame_wraps_body_with_fcs_and_cr", FrameWrapsBody));
        tests.Add(new TestCase("hostlink/fa_read_request_golden", FaReadRequestGolden));
        tests.Add(new TestCase("hostlink/fa_write_request_golden", FaWriteRequestGolden));
        tests.Add(new TestCase("hostlink/fa_response_text_strips_wait_echo", FaResponseText));
        tests.Add(new TestCase("hostlink/cmode_read_request_golden", CModeReadRequestGolden));
        tests.Add(new TestCase("hostlink/cmode_write_request_golden", CModeWriteRequestGolden));
        tests.Add(new TestCase("hostlink/cmode_parse_maps_end_codes", CModeParseEndCodes));
        tests.Add(new TestCase("hostlink/cmode_rejects_bits_and_out_of_range", CModeRejectsBitsAndRange));
        tests.Add(new TestCase("hostlink/frame_parse_rejects_bad_fcs_and_terminator", FrameParseRejects));
    }

    // ── 外壳 ────────────────────────────────────────────────────────────

    private static Task FcsXorsAscii(TestContext t)
    {
        // "40" 参与异或的是字符 '4'(0x34) 与 '0'(0x30)，不是字节 0x40。
        t.Equal((byte)0x7F, HostLinkFcs.Compute("@00FA0000000010101820064000001"), "ASCII XOR of an FA body");
        t.Equal("0A", HostLinkFcs.Format(0x0A), "single-digit FCS is padded to two characters");
        t.Equal((byte)0x42, HostLinkFcs.Parse("42".AsSpan()), "FCS parses back");

        var notAscii = t.Throws<DriverException>(
            () => HostLinkFcs.Compute("@00\u00FF*"), "non-ASCII body is rejected");
        t.Equal(ErrorKind.Protocol, notAscii.Kind, "non-ASCII is a protocol error");
        return Task.CompletedTask;
    }

    private static Task FrameWrapsBody(TestContext t)
    {
        var frame = HostLinkFrame.Build("@00RR00000002");
        t.Equal("@00RR0000000242*\r", frame, "body + FCS + '*' + CR");

        var envelope = HostLinkFrame.ParseResponse(frame.AsSpan(0, frame.Length - 1));
        t.Equal("00", envelope.Unit, "unit is kept as text");
        t.Equal("RR", envelope.HeaderCode, "header code");
        t.Equal("00000002", envelope.Text, "body after the header is startWord(4) + count(4)");
        return Task.CompletedTask;
    }

    // ── FA（FINS over Host Link）────────────────────────────────────────

    private static Task FaReadRequestGolden(TestContext t)
    {
        var address = FinsAddress.From(AddressText.Parse("DM:100"));
        var fins = FinsMessage.BuildDirectMemoryAreaRead(sid: 0x01, address, count: 1);
        t.Equal("000000010101820064000001", Convert.ToHexString(fins),
            "direct FINS header is ICF/DA2/SA2/SID, then the shared command body");

        var frame = HostLinkFins.BuildRequest(unit: 0, wait: 0, fins);
        t.Equal("@00FA00000000101018200640000017F*\r", frame, "FA read command");
        return Task.CompletedTask;
    }

    private static Task FaWriteRequestGolden(TestContext t)
    {
        var address = FinsAddress.From(AddressText.Parse("DM:100"));
        var fins = FinsMessage.BuildDirectMemoryAreaWrite(
            sid: 0x01, address, count: 1, data: new byte[] { 0x12, 0x34 });
        var frame = HostLinkFins.BuildRequest(unit: 0, wait: 0, fins);
        t.Equal("@00FA0000000010102820064000001123478*\r", frame, "FA write command");
        return Task.CompletedTask;
    }

    private static Task FaResponseText(TestContext t)
    {
        // 响应正文比命令多两位等待时间回显（W342 §3-5-5）。
        const string response = "@00FA004000000101010000123446*";
        var envelope = HostLinkFrame.ParseResponse(response);
        t.Equal("FA", envelope.HeaderCode, "FA header");

        var fins = HostLinkFins.ParseResponseText(envelope.Text);
        t.Equal("40000001010100001234", Convert.ToHexString(fins),
            "the two-character wait echo is stripped before the FINS frame");

        var parsed = FinsMessage.ParseDirectResponse(
            fins, expectedSid: 0x01, expectedMrc: 0x01, expectedSrc: 0x01, expectedDataLength: 2);
        t.Equal("1234", Convert.ToHexString(parsed.Data), "word data is kept in wire order");
        return Task.CompletedTask;
    }

    // ── C-mode ──────────────────────────────────────────────────────────

    private static Task CModeReadRequestGolden(TestContext t)
    {
        var cio = HostLinkCMode.ResolveArea("CIO");
        t.Equal("@00RR0000000242*\r", HostLinkCMode.BuildRead(0, cio, startWord: 0, count: 2),
            "RR CIO 0, 2 words");

        var dm = HostLinkCMode.ResolveArea("DM");
        t.Equal("@01RD0100000157*\r", HostLinkCMode.BuildRead(1, dm, startWord: 100, count: 1),
            "RD DM 100, 1 word");
        return Task.CompletedTask;
    }

    private static Task CModeWriteRequestGolden(TestContext t)
    {
        var dm = HostLinkCMode.ResolveArea("DM");
        var frame = HostLinkCMode.BuildWrite(0, dm, startWord: 100, new ushort[] { 0x1234, 0xABCD });
        t.Equal("@00WD01001234ABCD52*\r", frame, "WD DM 100, two words");
        return Task.CompletedTask;
    }

    private static Task CModeParseEndCodes(TestContext t)
    {
        var cio = HostLinkCMode.ResolveArea("CIO");

        var ok = HostLinkCMode.ParseResponse(
            HostLinkFrame.ParseResponse("@00RR001234567848*"),
            expectedUnit: 0, expectedHeaderCode: cio.ReadCode, expectedWords: 2);
        t.Equal((ushort)0, ok.EndCode, "normal end code");
        t.Equal(2, ok.Words.Length, "two words are decoded");
        t.Equal((ushort)0x1234, ok.Words[0], "high byte first, word 0");
        t.Equal((ushort)0x5678, ok.Words[1], "high byte first, word 1");

        var error = HostLinkCMode.ParseResponse(
            HostLinkFrame.ParseResponse("@00RR1342*"),
            expectedUnit: 0, expectedHeaderCode: cio.ReadCode, expectedWords: 0);
        t.Equal((ushort)0x13, error.EndCode, "0x13 (FCS error) is preserved");
        t.Equal(0, error.Words.Length, "an error response carries no data");
        t.Equal(ErrorKind.Protocol, HostLinkCMode.Classify(error.EndCode), "FCS error maps to protocol");

        var wrongUnit = t.Throws<DriverException>(
            () => HostLinkCMode.ParseResponse(
                HostLinkFrame.ParseResponse("@00RR001234567848*"),
                expectedUnit: 1, expectedHeaderCode: cio.ReadCode, expectedWords: 2),
            "a response from another unit is rejected");
        t.Equal(ErrorKind.Protocol, wrongUnit.Kind, "wrong unit is a protocol error");

        return Task.CompletedTask;
    }

    private static Task CModeRejectsBitsAndRange(TestContext t)
    {
        var cio = HostLinkCMode.ResolveArea("CIO");

        // 字面量 30 而不是 MaxCModeWords + 1：让「改小/改大上限」这类扰动真的能被抓到，
        // 否则常量与断言一起变，用例永远是绿的。30 来自 W342 的单帧正文上限。
        t.Equal(30, HostLinkConstants.MaxCModeWords, "C-mode single-frame window is 30 words");

        var tooMany = t.Throws<DriverException>(
            () => HostLinkCMode.BuildRead(0, cio, 0, 31),
            "a C-mode read may not exceed 30 words in one frame");
        t.Equal(ErrorKind.Address, tooMany.Kind, "over-limit count is an address error");

        var beyondCio = t.Throws<DriverException>(
            () => HostLinkCMode.BuildRead(0, cio, 6144, 1), "CIO stops at 6143 in C-mode");
        t.Equal(ErrorKind.Address, beyondCio.Kind, "out-of-range CIO word is an address error");

        var unknown = t.Throws<DriverException>(
            () => HostLinkCMode.ResolveArea("WR"), "WR is a FINS-only area");
        t.Equal(ErrorKind.Address, unknown.Kind, "unknown C-mode area is an address error");
        return Task.CompletedTask;
    }

    private static Task FrameParseRejects(TestContext t)
    {
        var badFcs = t.Throws<DriverException>(
            () => HostLinkFrame.ParseResponse("@00RR0000000243*"), "FCS mismatch is rejected");
        t.Equal(ErrorKind.Protocol, badFcs.Kind, "bad FCS is a protocol error");

        var noTerminator = t.Throws<DriverException>(
            () => HostLinkFrame.ParseResponse("@00RR0000000242"), "missing '*' is rejected");
        t.Equal(ErrorKind.Protocol, noTerminator.Kind, "missing terminator is a protocol error");

        var badStart = t.Throws<DriverException>(
            () => HostLinkFrame.ParseResponse("X00RR00000002XX*"), "wrong start code is rejected");
        t.Equal(ErrorKind.Protocol, badStart.Kind, "wrong start code is a protocol error");

        var tooShort = t.Throws<DriverException>(
            () => HostLinkFrame.ParseResponse("@00"), "a stub is not a frame");
        t.Equal(ErrorKind.Protocol, tooShort.Kind, "short frame is a protocol error");
        return Task.CompletedTask;
    }
}
