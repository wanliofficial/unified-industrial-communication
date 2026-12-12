using QualityType = Snet.Model.@enum.QualityType;

namespace Uic.Codec.Iec104;

/// <summary>
/// SIQ（单点）/QDS（测量值）质量位 → Snet 6 态质量。
///
/// 位语义：IV(bit7) 无效 → Bad(Exception)；NT(bit6) 非当前、SB(bit5) 替代、BL(bit4) 阻塞
/// → Uncertain(None)；全 0 → Good(Normal)。SIQ 的 SPI(bit0) 与 QDS 的 OV(bit0) 是值/溢出位，
/// 不参与质量判定。IV 优先级最高（无效值即便标了替代也按坏点）。
/// </summary>
public static class Iec104Quality
{
    private const byte UncertainMask =
        Iec104Constants.QualityNotTopical | Iec104Constants.QualitySubstituted | Iec104Constants.QualityBlocked;

    /// <summary>单点信息质量：IV→Bad，NT/SB/BL→Uncertain，全 0→Good。</summary>
    public static QualityType FromSiq(byte siq) => Map(siq);

    /// <summary>测量值质量：位语义与 SIQ 相同，OV(bit0) 不参与质量判定。</summary>
    public static QualityType FromQds(byte qds) => Map(qds);

    /// <summary>SIQ 的 SPI 单点值位（bit0）。</summary>
    public static bool SinglePointOn(byte siq) => (siq & Iec104Constants.SinglePointValue) != 0;

    private static QualityType Map(byte value)
    {
        if ((value & Iec104Constants.QualityInvalid) != 0)
            return QualityType.Exception;
        if ((value & UncertainMask) != 0)
            return QualityType.None;
        return QualityType.Normal;
    }
}
