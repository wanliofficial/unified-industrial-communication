using System.Text.Json.Serialization;

namespace Snet.Model.@enum;

// Snet 的全部枚举。
//
// 设计要点：这些数值是「线与协议组包」的唯一共同语言，必须逐字照抄 Snet，
// 不能因为「看起来等价」就合并别名——别名在 Snet 里是不同的枚举值（见 DataType），
// 数值参与序列化与线格式；一旦合并，网关与驱动会各自「自测通过」却互相读不懂。
//
// 统一加 JsonStringEnumConverter：线上用名称字符串（"Float"/"Normal"），
// 而不是裸数字，便于人读与跨版本兼容。

/// <summary>
/// 数据类型规范：标量 0–22 + 数组 23–39，共 40 个。
///
/// 注意 6 组别名（Single/Float、Int16/Short、Int32/Int、UInt32/Uint、
/// Int64/Long、UInt64/Ulong）在 Snet 里是**不同枚举值**，读写行为相同但不相等。
/// </summary>
[JsonConverter(typeof(JsonStringEnumConverter))]
public enum DataType
{
    None = 0,
    Byte = 1,
    Bool = 2,
    Double = 3,
    Float = 4,
    Single = 5,
    Short = 6,
    Int16 = 7,
    Ushort = 8,
    UInt16 = 9,
    Int = 10,
    Int32 = 11,
    Uint = 12,
    UInt32 = 13,
    Long = 14,
    Int64 = 15,
    Ulong = 16,
    UInt64 = 17,
    DateTime = 18,
    Date = 19,
    Time = 20,
    String = 21,
    Char = 22,
    ByteArray = 23,
    BoolArray = 24,
    DoubleArray = 25,
    FloatArray = 26,
    SingleArray = 27,
    ShortArray = 28,
    Int16Array = 29,
    UshortArray = 30,
    UInt16Array = 31,
    IntArray = 32,
    Int32Array = 33,
    UintArray = 34,
    UInt32Array = 35,
    LongArray = 36,
    Int64Array = 37,
    UlongArray = 38,
    UInt64Array = 39,
}

/// <summary>
/// 质量状态：6 值。None=-1 表示「尚未处理」，与「采集失败」严格区分的
/// 关键就在这里——把 None 误当 Exception 会让「刚建连还没读」被算成坏点。
/// </summary>
[JsonConverter(typeof(JsonStringEnumConverter))]
public enum QualityType
{
    None = -1,
    Exception = 0,
    Normal = 1,
    DataTypeError = 2,
    ParseUnknown = 3,
    ParseError = 4,
}

/// <summary>
/// 地址类型：实际地址 0 + 5 种虚拟动态地址。虚拟后缀由格式字符串驱动。
/// </summary>
[JsonConverter(typeof(JsonStringEnumConverter))]
public enum AddressType
{
    Reality = 0,
    VirtualStatic = 1,
    VirtualDynamic_Random = 2,
    VirtualDynamic_RandomScope = 3,
    VirtualDynamic_Order = 4,
    VirtualDynamic_OrderScope = 5,
}

/// <summary>
/// 字符串编码：数值即 .NET 代码页，直接喂给 Encoding.GetEncoding。
/// </summary>
[JsonConverter(typeof(JsonStringEnumConverter))]
public enum EncodingType
{
    ANSI = 0,
    GB2312 = 936,
    Unicode = 1200,
    BigEndianUnicode = 1201,
    ASCII = 20127,
    UTF32 = 12000,
    BigEndianUTF32 = 12001,
    UTF8 = 65001,
}

/// <summary>
/// 字节序：多字节数值解析顺序。ABCD=顺序、BADC=单字反转、
/// CDAB=双字反转、DCBA=完全反转。
/// </summary>
[JsonConverter(typeof(JsonStringEnumConverter))]
public enum DataFormat
{
    ABCD = 0,
    BADC = 1,
    CDAB = 2,
    DCBA = 3,
}

/// <summary>多语言支持：0=中文，1=英文。</summary>
[JsonConverter(typeof(JsonStringEnumConverter))]
public enum LanguageType
{
    zh = 0,
    en = 1,
}

/// <summary>消息中间件响应格式。</summary>
[JsonConverter(typeof(JsonStringEnumConverter))]
public enum ResponseType
{
    Bytes = 0,
    Content = 1,
    ContentWithTopic = 2,
}

/// <summary>插件类别：Daq=数据采集，Mq=消息传输。</summary>
[JsonConverter(typeof(JsonStringEnumConverter))]
public enum PluginType
{
    Daq = 0,
    Mq = 1,
}