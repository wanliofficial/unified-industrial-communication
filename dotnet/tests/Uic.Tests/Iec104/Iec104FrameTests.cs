using Uic.Codec.Iec104;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// IEC 60870-5-104 分帧层（APDU 直接承载 TCP + APCI 控制域）的字节口径。
///
/// 每条断言都对着标准字段手算：APDU 是「0x68 | 单字节长度 | APCI(4) | [ASDU]」，
/// 长度字段只计 APCI + ASDU（4..253），没有 TPKT、没有 COTP。APCI 的 I/S/U 由 CF1
/// 最低两位判定，N(S)/N(R) 是 15 位左移一位。不做「编码再解码相等」的自洽断言——
/// 那只证明实现前后一致，证明不了它和子站说同一种语言。
/// </summary>
internal static class Iec104FrameTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("iec104/apdu_wraps_control_and_asdu", ApduWrap));
        tests.Add(new TestCase("iec104/apdu_parse_length_round_trips", ApduLength));
        tests.Add(new TestCase("iec104/apdu_rejects_bad_start_and_length", ApduReject));
        tests.Add(new TestCase("iec104/apdu_max_253_is_255_bytes", ApduMax));
        tests.Add(new TestCase("iec104/apci_i_frame_carries_ns_nr", IFrame));
        tests.Add(new TestCase("iec104/apci_i_frame_odd_sequence_is_not_a_u_frame", OddSequenceIFrame));
        tests.Add(new TestCase("iec104/apci_s_frame_acknowledges", SFrame));
        tests.Add(new TestCase("iec104/apci_u_frames_use_function_bytes", UFrames));
        tests.Add(new TestCase("iec104/apci_parse_round_trips_and_rejects_bad", ParseAndReject));
    }

    private static Task ApduWrap(TestContext t)
    {
        // STARTDT act 无 ASDU：68 04 07 00 00 00（长度 4 = 只有 APCI）。
        t.Equal(
            "680407000000",
            Convert.ToHexString(Iec104Apdu.Build(Iec104Apci.UFrame(Iec104Constants.StartDtAct))),
            "U-frame APDU carries no ASDU");

        // I 帧 N(S)=N(R)=0 + 总召唤 ASDU（10 字节）：长度 4 + 10 = 14 = 0x0E。
        var interrogation = new byte[]
        {
            0x64, 0x01, 0x06, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x14,
        };
        var frame = Iec104Apdu.Build(Iec104Apci.IFrame(0, 0), interrogation);
        t.Equal(
            "680E0000000064010600010000000014",
            Convert.ToHexString(frame),
            "I-frame APDU = 68 len control asdu");

        var (control, asdu) = Iec104Apdu.Split(frame);
        t.Equal("00000000", Convert.ToHexString(control.Span), "split returns the 4-byte control field");
        t.Equal("64010600010000000014", Convert.ToHexString(asdu.Span), "split returns the ASDU verbatim");
        return Task.CompletedTask;
    }

    private static Task ApduLength(TestContext t)
    {
        var frame = Iec104Apdu.Build(Iec104Apci.UFrame(Iec104Constants.TestFrAct));
        // 长度字段 4 → 整包 2 + 4 = 6。
        t.Equal(6, Iec104Apdu.ParseLength(frame), "length field counts APCI+ASDU; total is 2+length");
        return Task.CompletedTask;
    }

    private static Task ApduReject(TestContext t)
    {
        // 起始字节不是 0x68。
        t.Throws<DriverException>(
            () => Iec104Apdu.ParseLength(new byte[] { 0x69, 0x04, 0x07, 0x00, 0x00, 0x00 }),
            "non-0x68 start byte is rejected");

        // 长度小于 4（放不下 APCI）。
        t.Throws<DriverException>(
            () => Iec104Apdu.ParseLength(new byte[] { 0x68, 0x03, 0x00, 0x00, 0x00 }),
            "length below 4 is rejected");

        // 长度大于 253。
        t.Throws<DriverException>(
            () => Iec104Apdu.ParseLength(new byte[] { 0x68, 0xFE, 0x00, 0x00, 0x00, 0x00 }),
            "length above 253 is rejected");

        // 声明长度大于缓冲（半包）。
        t.Throws<DriverException>(
            () => Iec104Apdu.ParseLength(new byte[] { 0x68, 0x0E, 0x00, 0x00 }),
            "declared length beyond buffer is rejected");

        // 控制域不是 4 字节。
        t.Throws<ArgumentException>(
            () => Iec104Apdu.Build(new byte[] { 0x07, 0x00, 0x00 }),
            "control field must be exactly 4 bytes");
        return Task.CompletedTask;
    }

    private static Task ApduMax(TestContext t)
    {
        // ASDU 上限 249 → 长度 253 → 整包 255。
        var asdu = new byte[Iec104Constants.MaxAsduLength];
        var frame = Iec104Apdu.Build(Iec104Apci.IFrame(0, 0), asdu);
        t.Equal(255, frame.Length, "max APDU is 255 bytes on the wire");
        t.Equal(253, frame[1], "length field is 253");
        t.Equal(255, Iec104Apdu.ParseLength(frame), "parser agrees on the max frame length");

        // 超出一字节必须拒绝。
        t.Throws<ArgumentException>(
            () => Iec104Apdu.Build(Iec104Apci.IFrame(0, 0), new byte[Iec104Constants.MaxAsduLength + 1]),
            "ASDU one byte over the limit is rejected");
        return Task.CompletedTask;
    }

    private static Task IFrame(TestContext t)
    {
        // N(S)=0x1234(4660)、N(R)=0x0ABC(2748)：左移一位后按低/高字节。
        // 4660 = 0x1234 → <<1 = 0x2468 → 68 24；2748 = 0x0ABC → <<1 = 0x1578 → 78 15
        var control = Iec104Apci.IFrame(0x1234, 0x0ABC);
        t.Equal("68247815", Convert.ToHexString(control), "I-frame control field encodes N(S)/N(R) left-shifted");

        // 位 0 判决：I 帧 CF1 bit0 必须为 0。
        t.Equal(0, control[0] & 0x01, "I-frame CF1 bit0 is zero");

        var parsed = Iec104Apci.Parse(control);
        t.Equal(Iec104Apci.Format.I, parsed.Format, "I-frame round-trips as I");
        t.Equal(0x1234, parsed.SendSequence, "N(S) round-trips");
        t.Equal(0x0ABC, parsed.ReceiveSequence, "N(R) round-trips");
        return Task.CompletedTask;
    }

    private static Task OddSequenceIFrame(TestContext t)
    {
        // N(S)=1（奇序号）：1<<1=0x02，CF1 低两位是 0b10，但 bit0=0 仍是 I 帧。
        // 若按「低两位==00」判 I 帧，这里会被误判成 U 帧并抛出「功能码 0x02 未知」。
        var control = Iec104Apci.IFrame(1, 0);
        t.Equal("02000000", Convert.ToHexString(control), "odd N(S) shifts into CF1 bit1");

        var parsed = Iec104Apci.Parse(control);
        t.Equal(Iec104Apci.Format.I, parsed.Format, "an odd N(S) is still an I-frame (bit0=0)");
        t.Equal(1, parsed.SendSequence, "odd N(S) round-trips");
        return Task.CompletedTask;
    }

    private static Task SFrame(TestContext t)
    {
        // S 帧 N(R)=5：5<<1=10=0x0A → 01 00 0A 00
        var control = Iec104Apci.SFrame(5);
        t.Equal("01000A00", Convert.ToHexString(control), "S-frame control field");

        var parsed = Iec104Apci.Parse(control);
        t.Equal(Iec104Apci.Format.S, parsed.Format, "S-frame round-trips as S");
        t.Equal(5, parsed.ReceiveSequence, "S-frame N(R)");
        t.Equal(0, parsed.SendSequence, "S-frame has no N(S)");
        return Task.CompletedTask;
    }

    private static Task UFrames(TestContext t)
    {
        t.Equal("07000000", Convert.ToHexString(Iec104Apci.UFrame(Iec104Constants.StartDtAct)), "STARTDT act");
        t.Equal("0B000000", Convert.ToHexString(Iec104Apci.UFrame(Iec104Constants.StartDtCon)), "STARTDT con");
        t.Equal("13000000", Convert.ToHexString(Iec104Apci.UFrame(Iec104Constants.StopDtAct)), "STOPDT act");
        t.Equal("23000000", Convert.ToHexString(Iec104Apci.UFrame(Iec104Constants.StopDtCon)), "STOPDT con");
        t.Equal("43000000", Convert.ToHexString(Iec104Apci.UFrame(Iec104Constants.TestFrAct)), "TESTFR act");
        t.Equal("83000000", Convert.ToHexString(Iec104Apci.UFrame(Iec104Constants.TestFrCon)), "TESTFR con");

        // 非 U 功能码不得当 U 帧编出去。
        t.Throws<ArgumentException>(() => Iec104Apci.UFrame(0x02), "arbitrary byte is rejected as a U function");
        return Task.CompletedTask;
    }

    private static Task ParseAndReject(TestContext t)
    {
        // U 帧解析：CF1=0x43 → TESTFR act。
        var u = Iec104Apci.Parse(new byte[] { 0x43, 0x00, 0x00, 0x00 });
        t.Equal(Iec104Apci.Format.U, u.Format, "U-format recognised");
        t.Equal(Iec104Constants.TestFrAct, u.UFunction, "TESTFR act function byte");

        // 序号回绕：32767 → 0（模 32768），不越界。
        t.Equal(0, Iec104Apci.NormalizeSequence(32768), "sequence wraps at the 15-bit modulus");
        t.Equal(32767, Iec104Apci.NormalizeSequence(-1), "negative normalises into 0..32767");

        // I 帧最大 N(S)=32767：32767<<1=65534=0xFFFE → FE FF。
        var iframe = Iec104Apci.IFrame(32767, 0);
        t.Equal("FEFF0000", Convert.ToHexString(iframe), "max 15-bit sequence encodes to FE FF");

        // 短控制域拒绝。
        t.Throws<FormatException>(() => Iec104Apci.Parse(new byte[] { 0x00, 0x00 }), "short control field rejected");
        // 非法 U 功能码拒绝。
        t.Throws<FormatException>(() => Iec104Apci.Parse(new byte[] { 0x03, 0x00, 0x00, 0x00 }), "unknown U function rejected");
        return Task.CompletedTask;
    }
}
