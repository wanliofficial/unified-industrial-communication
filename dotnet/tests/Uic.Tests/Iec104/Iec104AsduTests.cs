using Uic.Codec.Iec104;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// IEC 60870-5-104 ASDU（数据单元标识 + 信息体）的字节口径。
///
/// 每条断言都对着手算黄金帧：ASDU 头固定 6 字节（TypeID / VSQ / COT 2 字节 / CA 2 字节），
/// CA 与 IOA 都是小端，COT 低 6 位原因 + bit6 P/N + bit7 T。信息体按 TypeID 定长。
/// 不做纯自洽往返——先钉绝对帧，再验证 Parse 能把同一帧拆回字段。
/// </summary>
internal static class Iec104AsduTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("iec104/asdu_interrogation_golden", Interrogation));
        tests.Add(new TestCase("iec104/asdu_single_point_golden", SinglePoint));
        tests.Add(new TestCase("iec104/asdu_single_command_golden", SingleCommand));
        tests.Add(new TestCase("iec104/asdu_setpoint_float_golden", SetpointFloat));
        tests.Add(new TestCase("iec104/asdu_measured_values_little_endian", MeasuredValues));
        tests.Add(new TestCase("iec104/asdu_clock_sync_carries_cp56", ClockSync));
        tests.Add(new TestCase("iec104/asdu_parse_sq_count_and_pn", ParseSqAndPn));
        tests.Add(new TestCase("iec104/asdu_build_and_parse_reject_bad", RejectBad));
    }

    private static Task Interrogation(TestContext t)
    {
        // type 100, VSQ=01, COT=06 00, CA=01 00, IOA=00 00 00, QOI=14
        var asdu = Iec104Asdu.BuildInterrogation(1, 0, Iec104Constants.InterrogationStation);
        t.Equal("64010600010000000014", Convert.ToHexString(asdu), "station interrogation golden frame");

        var parsed = Iec104Asdu.Parse(asdu);
        t.Equal((byte)100, parsed.TypeId, "TypeID 100");
        t.Equal(1, parsed.Count, "one object");
        t.Equal((byte)6, parsed.Cause, "COT activation");
        t.Ok(!parsed.Negative, "P/N clear");
        t.Equal((ushort)1, parsed.CommonAddress, "CA little-endian");
        t.Equal(0, parsed.Objects[0].InformationObjectAddress, "IOA 0");
        t.Equal("14", Convert.ToHexString(parsed.Objects[0].InformationElements), "QOI 20");
        return Task.CompletedTask;
    }

    private static Task SinglePoint(TestContext t)
    {
        // type 1, COT=14(20 站召唤), CA=01 00, IOA=01 00 00, SIQ=01(SPI=ON)
        var asdu = Iec104Asdu.BuildSinglePoint(1, 1, Iec104Constants.SinglePointValue);
        t.Equal("01011400010001000001", Convert.ToHexString(asdu), "single point golden frame");

        var parsed = Iec104Asdu.Parse(asdu);
        t.Equal((byte)1, parsed.TypeId, "TypeID 1");
        t.Equal((byte)20, parsed.Cause, "COT interrogated-by-station");
        t.Equal(1, parsed.Objects[0].InformationObjectAddress, "IOA 1");
        t.Equal((byte)0x01, parsed.Objects[0].InformationElements[0], "SIQ SPI=ON");
        return Task.CompletedTask;
    }

    private static Task SingleCommand(TestContext t)
    {
        // type 45, COT=06, CA=01 00, IOA=0B 00 00(=11), SCO=01(合)
        var asdu = Iec104Asdu.BuildSingleCommand(1, 11, on: true);
        t.Equal("2D01060001000B000001", Convert.ToHexString(asdu), "single command golden frame");
        t.Equal((byte)45, Iec104Asdu.Parse(asdu).TypeId, "TypeID 45");
        return Task.CompletedTask;
    }

    private static Task SetpointFloat(TestContext t)
    {
        // type 50, COT=06, CA=01 00, IOA=0D 00 00(=13), value 2340.5, QOI=00
        var asdu = Iec104Asdu.BuildSetpointFloat(1, 13, 2340.5f);
        t.Equal("3201060001000D00000048124500", Convert.ToHexString(asdu), "setpoint float golden frame");

        var parsed = Iec104Asdu.Parse(asdu);
        t.Equal((byte)50, parsed.TypeId, "TypeID 50");
        t.Equal("00481245", Convert.ToHexString(parsed.Objects[0].InformationElements[..4]), "value little-endian");
        t.Equal((byte)0x00, parsed.Objects[0].InformationElements[4], "QOI 0");
        return Task.CompletedTask;
    }

    private static Task MeasuredValues(TestContext t)
    {
        // 短浮点 type 13, IOA=14(20), 2340.5 小端, QDS=0
        var flt = Iec104Asdu.BuildMeasuredFloat(1, 20, 2340.5f, 0x00);
        t.Equal("0D01140001001400000048124500", Convert.ToHexString(flt), "measured float golden frame");

        // 归一化 type 9, IOA=15(21), -1000 = 0xFC18 小端 → 18 FC, QDS=0
        var norm = Iec104Asdu.BuildMeasuredNormalized(1, 21, -1000, 0x00);
        t.Equal("09011400010015000018FC00", Convert.ToHexString(norm), "measured normalized golden frame");

        var parsed = Iec104Asdu.Parse(flt);
        t.Equal((byte)13, parsed.TypeId, "TypeID 13");
        t.Equal(20, parsed.Objects[0].InformationObjectAddress, "IOA 20 little-endian");
        return Task.CompletedTask;
    }

    private static Task ClockSync(TestContext t)
    {
        // type 103, COT=06, CA=01 00, IOA=0, CP56Time2a 7 字节
        var cp56 = new byte[] { 0x00, 0x00, 0x25, 0x0B, 0xF5, 0x09, 0x19 };
        var asdu = Iec104Asdu.BuildClockSync(1, 0, cp56);
        t.Equal("6701060001000000000000250BF50919", Convert.ToHexString(asdu), "clock sync golden frame");

        var parsed = Iec104Asdu.Parse(asdu);
        t.Equal((byte)103, parsed.TypeId, "TypeID 103");
        t.Equal("0000250BF50919", Convert.ToHexString(parsed.Objects[0].InformationElements), "CP56 verbatim");
        return Task.CompletedTask;
    }

    private static Task ParseSqAndPn(TestContext t)
    {
        // SQ=1 + count=3：一个 IOA 后跟 3 个连续单点元素；COT 带 P/N=1。
        var asdu = Iec104Asdu.Build(
            Iec104Constants.TypeSinglePoint,
            (byte)(Iec104Constants.CotInterrogatedByStation | Iec104Types.NegativeBit),
            1,
            sq: true,
            new[] { new Iec104Object(100, new byte[] { 0x01, 0x00, 0x01 }) });

        t.Equal((byte)0x83, asdu[1], "VSQ SQ=1 + count=3");

        var parsed = Iec104Asdu.Parse(asdu);
        t.Ok(parsed.Sq, "SQ flag parsed");
        t.Equal(3, parsed.Count, "count parsed from VSQ low 7 bits");
        t.Ok(parsed.Negative, "P/N bit parsed");
        t.Equal(1, parsed.Objects.Count, "SQ=1 keeps one IOA");
        t.Equal(100, parsed.Objects[0].InformationObjectAddress, "shared IOA");
        t.Equal(3, parsed.Objects[0].InformationElements.Length, "three consecutive elements");
        return Task.CompletedTask;
    }

    private static Task RejectBad(TestContext t)
    {
        // CA=0 非法。
        t.Throws<ArgumentException>(
            () => Iec104Asdu.BuildInterrogation(0, 0, 20), "CA 0 is rejected");

        // IOA 越界（> 0xFFFFFF）。
        t.Throws<ArgumentException>(
            () => Iec104Asdu.BuildSinglePoint(1, 0x1000000, 1), "IOA above 0xFFFFFF is rejected");

        // 信息体长度与 TypeID 不符。
        t.Throws<ArgumentException>(
            () => Iec104Asdu.Build(
                Iec104Constants.TypeSinglePoint, 20, 1, sq: false,
                new[] { new Iec104Object(1, new byte[] { 0x01, 0x00 }) }),
            "info element length must match the type");

        // Parse：未知 TypeID。
        t.Throws<DriverException>(
            () => Iec104Asdu.Parse(new byte[] { 0x7F, 0x01, 0x06, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x14 }),
            "unknown TypeID is rejected on parse");

        // Parse：尾部多余字节。
        var golden = Iec104Asdu.BuildInterrogation(1, 0, 20);
        var trailing = new byte[golden.Length + 1];
        golden.CopyTo(trailing, 0);
        t.Throws<DriverException>(() => Iec104Asdu.Parse(trailing), "trailing bytes are rejected");
        return Task.CompletedTask;
    }
}
