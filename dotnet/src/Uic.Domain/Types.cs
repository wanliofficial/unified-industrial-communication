namespace Uic.Domain;

/// <summary>地址的寻址范式。四类寻址统一到一个结构里，避免每加一个协议就改上层。</summary>
public enum AddressKind
{
    Register,
    Symbol,
    Object,
    File,
}

/// <summary>32/64 位值在 16 位寄存器之间的排列。四态是现场最常见的差异来源。</summary>
public enum ByteOrder
{
    ABCD,
    CDAB,
    BADC,
    DCBA,
}

/// <summary>设备的配置态。与运行态分离，是「配置了但没采」能被看见的前提。</summary>
public enum ConfiguredState
{
    Enabled,
    Disabled,
}

/// <summary>设备的运行态。</summary>
public enum RuntimeState
{
    Configured,
    Connecting,
    Collecting,
    Degraded,
    Faulted,
    Disabled,
}

public static class DataTypeExtensions
{
    // 标量字节宽度。别名（Float/Single、Int16/Short…）宽度相同但仍是不同枚举值；
    // 数组按元素宽度计，数组的元素个数由点位 Count 决定。
    private static readonly Dictionary<DataType, int> Widths = new()
    {
        [DataType.Byte] = 1,
        [DataType.Bool] = 2,
        [DataType.Double] = 8,
        [DataType.Float] = 4,
        [DataType.Single] = 4,
        [DataType.Short] = 2,
        [DataType.Int16] = 2,
        [DataType.Ushort] = 2,
        [DataType.UInt16] = 2,
        [DataType.Int] = 4,
        [DataType.Int32] = 4,
        [DataType.Uint] = 4,
        [DataType.UInt32] = 4,
        [DataType.Long] = 8,
        [DataType.Int64] = 8,
        [DataType.Ulong] = 8,
        [DataType.UInt64] = 8,
        [DataType.DateTime] = 8,
        [DataType.Date] = 8,
        [DataType.Time] = 8,
        [DataType.Char] = 2,
    };

    /// <summary>数组类型 → 元素标量类型；非数组原样返回。</summary>
    public static DataType ElementType(this DataType t) => t switch
    {
        DataType.BoolArray => DataType.Bool,
        DataType.DoubleArray => DataType.Double,
        DataType.FloatArray => DataType.Float,
        DataType.SingleArray => DataType.Single,
        DataType.ShortArray => DataType.Short,
        DataType.Int16Array => DataType.Int16,
        DataType.UshortArray => DataType.Ushort,
        DataType.UInt16Array => DataType.UInt16,
        DataType.IntArray => DataType.Int,
        DataType.Int32Array => DataType.Int32,
        DataType.UintArray => DataType.Uint,
        DataType.UInt32Array => DataType.UInt32,
        DataType.LongArray => DataType.Long,
        DataType.Int64Array => DataType.Int64,
        DataType.UlongArray => DataType.Ulong,
        DataType.UInt64Array => DataType.UInt64,
        _ => t,
    };

    /// <summary>字节宽度；bool 为 0（按位寻址），string/bytes 为 -1（需显式长度）。</summary>
    public static int ByteWidth(this DataType t)
        => Widths.TryGetValue(t.ElementType(), out var n) ? n : -1;

    /// <summary>占用的 16 位寄存器个数。</summary>
    public static int Registers(this DataType t)
    {
        var n = t.ByteWidth();
        return n <= 0 ? 1 : (n + 1) / 2;
    }

    public static bool IsNumeric(this DataType t) => t.ElementType() is
        DataType.Byte or DataType.Int16 or DataType.UInt16 or DataType.Int32 or DataType.UInt32 or
        DataType.Int64 or DataType.UInt64 or DataType.Float or DataType.Double or
        DataType.Single or DataType.Short or DataType.Ushort or DataType.Int or DataType.Uint or
        DataType.Long or DataType.Ulong or DataType.Char;

    /// <summary>
    /// 能否组成数组。只放行定宽数值类型：它们每个元素占同样的寄存器数，
    /// 解码时按固定步长切分即可。string/bytes 的长度靠点位字段自行声明，
    /// datetime 的线上值不是 double，硬塞进 <c>array</c> 会丢语义。
    /// </summary>
    public static bool SupportsArray(this DataType t) => t.IsNumeric();
}
