namespace Uic.Codec.Iec104;

/// <summary>
/// ASDU 结构位布局（VSQ/COT）与各 TypeID 的信息体长度。
///
/// TypeID/COT/质量位等码值在 <see cref="Iec104Constants"/>；这里只放「如何拼头/如何数字段」
/// 的结构性规则，避免两处重复定义同一个常量。
/// </summary>
public static class Iec104Types
{
    /// <summary>COT 低 6 位的原因码掩码。</summary>
    public const byte CauseMask = 0x3F;

    /// <summary>COT 的 P/N 位（bit6，1=否定确认）。</summary>
    public const byte NegativeBit = 0x40;

    /// <summary>COT 的 T 位（bit7，1=测试）。</summary>
    public const byte TestBit = 0x80;

    /// <summary>VSQ 的 SQ 位（bit7，1=单对象连续元素）。</summary>
    public const byte SqBit = 0x80;

    /// <summary>VSQ 的对象/元素数掩码（bit0..6）。</summary>
    public const byte CountMask = 0x7F;

    /// <summary>SVQ 字节：SQ 位 + 数量（1..127）。</summary>
    public static byte Vsq(bool sq, int count)
    {
        if (count < 1 || count > CountMask)
            throw new ArgumentOutOfRangeException(nameof(count), count, "ASDU object/element count must be 1..127");
        return (byte)((sq ? SqBit : 0) | (count & CountMask));
    }

    /// <summary>该 TypeID 是否在本期覆盖范围内。</summary>
    public static bool IsKnown(byte typeId) => InfoElementSize(typeId) > 0;

    /// <summary>一个信息体的固定字节数；未知类型返回 -1。</summary>
    public static int InfoElementSize(byte typeId) => typeId switch
    {
        Iec104Constants.TypeSinglePoint => 1,        // SIQ
        Iec104Constants.TypeMeasuredNormalized => 3, // int16 + QDS
        Iec104Constants.TypeMeasuredFloat => 5,      // float32 + QDS
        Iec104Constants.TypeSingleCommand => 1,      // SCO
        Iec104Constants.TypeSetpointFloat => 5,      // float32 + QOI
        Iec104Constants.TypeInterrogation => 1,      // QOI
        Iec104Constants.TypeClockSync => 7,          // CP56Time2a
        _ => -1,
    };
}
