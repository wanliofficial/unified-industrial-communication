using Uic.Driver;

namespace Uic.Codec.EipCip;

/// <summary>
/// CIP elementary 数据类型码 ↔ 本项目 <see cref="DataType"/>（§2.4）。
///
/// 码值以 CIP Vol1 的 elementary type code 为准（pycomm3 的 data_types 同表）：
/// BOOL 0xC1 / SINT 0xC2 / INT 0xC3 / DINT 0xC4 / LINT 0xC5 / USINT 0xC6 /
/// UINT 0xC7 / UDINT 0xC8 / ULINT 0xC9 / REAL 0xCA / LREAL 0xCB / STRING 0xD0。
/// 线上这些码以 2 字节 UINT 小端出现（如 DINT = C4 00）。
///
/// 不写第二份字节序：本类只做「类型码 ↔ 枚举」和「标量宽度」，值的四态/字节序仍在
/// <c>ValueCodec</c>。SINT 在本项目没有对应标量（无 Sbyte），按 spec §8.1 拒绝而不是
/// 静默塞进 Short——塞错类型会让现场看到的量级全错却仍是 Normal 质量。
/// </summary>
public static class CipTypes
{
    public const ushort Bool = 0xC1;
    public const ushort SInt = 0xC2;
    public const ushort Int = 0xC3;
    public const ushort DInt = 0xC4;
    public const ushort LInt = 0xC5;
    public const ushort USInt = 0xC6;
    public const ushort UInt = 0xC7;
    public const ushort UDInt = 0xC8;
    public const ushort ULInt = 0xC9;
    public const ushort Real = 0xCA;
    public const ushort LReal = 0xCB;
    public const ushort String = 0xD0;

    /// <summary>DataType → CIP 类型码。数组枚举取其元素码。不支持的标量抛 Address 并点名。</summary>
    public static ushort CodeFor(DataType type) => type switch
    {
        DataType.Bool => Bool,
        DataType.Byte => USInt,
        DataType.Short or DataType.Int16 => Int,
        DataType.Ushort or DataType.UInt16 => UInt,
        DataType.Int or DataType.Int32 => DInt,
        DataType.Uint or DataType.UInt32 => UDInt,
        DataType.Long or DataType.Int64 => LInt,
        DataType.Ulong or DataType.UInt64 => ULInt,
        DataType.Float or DataType.Single => Real,
        DataType.Double => LReal,
        DataType.String => String,

        DataType.BoolArray => Bool,
        DataType.ByteArray => USInt,
        DataType.ShortArray or DataType.Int16Array => Int,
        DataType.UshortArray or DataType.UInt16Array => UInt,
        DataType.IntArray or DataType.Int32Array => DInt,
        DataType.UintArray or DataType.UInt32Array => UDInt,
        DataType.LongArray or DataType.Int64Array => LInt,
        DataType.UlongArray or DataType.UInt64Array => ULInt,
        DataType.FloatArray or DataType.SingleArray => Real,
        DataType.DoubleArray => LReal,

        _ => throw DriverException.Address(
            EipConstants.ProtocolName, "type",
            $"DataType {type} has no CIP elementary type code"),
    };

    /// <summary>CIP 类型码 → DataType。SINT 无对应标量，按 spec 拒绝并点名。</summary>
    public static DataType DataTypeFor(ushort code) => code switch
    {
        Bool => DataType.Bool,
        USInt => DataType.Byte,
        Int => DataType.Short,
        UInt => DataType.Ushort,
        DInt => DataType.Int,
        UDInt => DataType.Uint,
        LInt => DataType.Long,
        ULInt => DataType.Ulong,
        Real => DataType.Float,
        LReal => DataType.Double,
        String => DataType.String,
        SInt => throw DriverException.Address(
            EipConstants.ProtocolName, "type",
            "CIP SINT (0xC2) has no matching scalar in this project; no Sbyte DataType"),
        _ => throw DriverException.ProtocolError(
            EipConstants.ProtocolName, "type", $"unknown CIP elementary type code 0x{code:X2}"),
    };

    /// <summary>标量字节宽度（用于把回包切成 N 个元素）。STRING 是结构体，v1 不支持定长。</summary>
    public static int SizeOf(DataType type) => type switch
    {
        DataType.Bool or DataType.Byte => 1,
        DataType.Short or DataType.Int16 or DataType.Ushort or DataType.UInt16 => 2,
        DataType.Int or DataType.Int32 or DataType.Uint or DataType.UInt32 or DataType.Float or DataType.Single => 4,
        DataType.Long or DataType.Int64 or DataType.Ulong or DataType.UInt64 or DataType.Double => 8,
        _ => throw DriverException.Unsupported(
            EipConstants.ProtocolName, "type", $"DataType {type} has no fixed scalar width for CIP v1"),
    };
}