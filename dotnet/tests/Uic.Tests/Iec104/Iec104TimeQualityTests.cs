using Uic.Codec.Iec104;
using Uic.Driver;

namespace Uic.Tests;

/// <summary>
/// CP56Time2a（7 字节时标）与 SIQ/QDS 质量位映射的字节口径。
///
/// 时标字段：毫秒(2,小端)、分+IV、时+SU、日+星期、月、年（2000 起）。这里钉一条
/// 手算绝对帧 `00 00 25 0B F5 09 19`（2025-09-21 11:37:00，周日=7），再验证 IV/SU
/// 位与字段解码。质量位映射到 Snet 的 6 态：IV→Bad(Exception)，NT/SB/BL→Uncertain(None)，
/// 全 0→Good(Normal)；单点值位 SPI 不参与质量判定。
/// </summary>
internal static class Iec104TimeQualityTests
{
    public static void Register(List<TestCase> tests)
    {
        tests.Add(new TestCase("iec104/cp56time2a_encodes_golden", EncodeGolden));
        tests.Add(new TestCase("iec104/cp56time2a_decodes_fields", DecodeFields));
        tests.Add(new TestCase("iec104/cp56time2a_invalid_and_summer_bits", InvalidSummerBits));
        tests.Add(new TestCase("iec104/cp56time2a_rejects_out_of_range", RejectRange));
        tests.Add(new TestCase("iec104/quality_siq_qds_maps_bits", QualityBits));
    }

    private static Task EncodeGolden(TestContext t)
    {
        // 2025-09-21（周日）11:37:00.000
        var frame = Iec104Cp56Time2a.Encode(new DateTime(2025, 9, 21, 11, 37, 0));
        t.Equal("0000250BF50919", Convert.ToHexString(frame), "golden CP56Time2a frame");
        t.Equal(7, frame.Length, "CP56Time2a is 7 bytes");
        return Task.CompletedTask;
    }

    private static Task DecodeFields(TestContext t)
    {
        var stamp = Iec104Cp56Time2a.Decode(new byte[] { 0x00, 0x00, 0x25, 0x0B, 0xF5, 0x09, 0x19 });
        t.Equal(0, stamp.Milliseconds, "milliseconds");
        t.Equal(37, stamp.Minute, "minute");
        t.Equal(11, stamp.Hour, "hour");
        t.Equal(21, stamp.Day, "day");
        t.Equal(7, stamp.DayOfWeek, "day of week (Sunday=7)");
        t.Equal(9, stamp.Month, "month");
        t.Equal(25, stamp.Year, "year offset (2025)");
        t.Ok(!stamp.Invalid, "IV clear");
        t.Ok(!stamp.SummerTime, "SU clear");

        var dt = stamp.ToDateTime();
        t.Equal(new DateTime(2025, 9, 21, 11, 37, 0), dt, "fields reassemble to a DateTime");

        // 毫秒 = 秒*1000 + 毫秒：11:37:42.123 → 42123 = 0xA48B。
        var withMs = Iec104Cp56Time2a.Encode(new DateTime(2025, 9, 21, 11, 37, 42, 123));
        t.Equal("8BA4250BF50919", Convert.ToHexString(withMs), "second+millisecond fit the 16-bit millisecond field");
        return Task.CompletedTask;
    }

    private static Task InvalidSummerBits(TestContext t)
    {
        var invalid = Iec104Cp56Time2a.Encode(new DateTime(2025, 9, 21, 11, 37, 0), invalid: true);
        t.Equal("0000A50BF50919", Convert.ToHexString(invalid), "IV sets minute byte bit7");
        t.Ok(Iec104Cp56Time2a.Decode(invalid).Invalid, "IV round-trips");

        var summer = Iec104Cp56Time2a.Encode(new DateTime(2025, 9, 21, 11, 37, 0), summerTime: true);
        t.Equal("0000258BF50919", Convert.ToHexString(summer), "SU sets hour byte bit7");
        t.Ok(Iec104Cp56Time2a.Decode(summer).SummerTime, "SU round-trips");
        return Task.CompletedTask;
    }

    private static Task RejectRange(TestContext t)
    {
        t.Throws<ArgumentException>(
            () => Iec104Cp56Time2a.Encode(new DateTime(1999, 12, 31, 23, 59, 0)),
            "year before 2000 is rejected");
        t.Throws<ArgumentException>(
            () => Iec104Cp56Time2a.Encode(new DateTime(2100, 1, 1, 0, 0, 0)),
            "year 2100 is rejected");

        // 短缓冲/越界毫秒在 Decode 直接拒绝。
        t.Throws<DriverException>(
            () => Iec104Cp56Time2a.Decode(new byte[] { 0x00, 0x00, 0x25, 0x0B, 0xF5, 0x09 }),
            "short CP56Time2a is rejected");

        // 毫秒字段超过 59999。
        t.Throws<DriverException>(
            () => Iec104Cp56Time2a.Decode(new byte[] { 0x60, 0xEA, 0x25, 0x0B, 0xF5, 0x09, 0x19 }),
            "millisecond field above 59999 is rejected");
        return Task.CompletedTask;
    }

    private static Task QualityBits(TestContext t)
    {
        t.Equal(QualityType.Normal, Iec104Quality.FromQds(0x00), "all clear → good");
        t.Equal(QualityType.Exception, Iec104Quality.FromQds(Iec104Constants.QualityInvalid), "IV → bad");
        t.Equal(QualityType.None, Iec104Quality.FromQds(Iec104Constants.QualityNotTopical), "NT → uncertain");
        t.Equal(QualityType.None, Iec104Quality.FromQds(Iec104Constants.QualitySubstituted), "SB → uncertain");
        t.Equal(QualityType.None, Iec104Quality.FromQds(Iec104Constants.QualityBlocked), "BL → uncertain");

        t.Equal(QualityType.Normal, Iec104Quality.FromSiq(Iec104Constants.SinglePointValue), "SPI alone does not degrade quality");
        t.Equal(QualityType.Exception, Iec104Quality.FromSiq((byte)(Iec104Constants.SinglePointValue | Iec104Constants.QualityInvalid)), "IV wins over SPI");
        t.Ok(Iec104Quality.SinglePointOn(Iec104Constants.SinglePointValue), "SPI=1 → on");
        t.Ok(!Iec104Quality.SinglePointOn(0x00), "SPI=0 → off");
        return Task.CompletedTask;
    }
}
