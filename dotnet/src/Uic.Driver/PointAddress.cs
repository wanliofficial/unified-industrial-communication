namespace Uic.Driver;

/// <summary>
/// 点位地址的寻址范式。1c 之前配置里存的是结构化 <c>Uic.Domain.Address</c>（带
/// <c>AddressKind</c>）；1c 起配置只存不透明的 <c>addressName</c> 字符串，只有驱动把它
/// 解析成这个结构后才知道 area/offset/bit。
/// </summary>
public enum PointAddressKind
{
    Register,
    Symbol,
    Object,
    File,
}

/// <summary>
/// 驱动层的结构化地址。由 <see cref="AddressText.Parse"/> 从配置的
/// <c>addressName</c> 文本解析得到，生命周期只在驱动内部（组帧/解码）。
///
/// 与旧 <c>Uic.Domain.Address</c> 字段一致，但归属驱动层：配置模型不再暴露
/// area/offset/bit——那是协议私有的，写进配置就成了「所有协议共用一套寻址字段」，
/// 加一个协议就得改上层。
/// </summary>
public sealed record PointAddress
{
    public PointAddressKind Kind { get; init; }

    // register
    public string? Area { get; init; }
    public int Offset { get; init; }
    public int Bit { get; init; } = -1;

    // symbol（OPC UA 的 NodeId 文本、MQTT 的主题）
    public string? Path { get; init; }

    /// <summary>OPC UA 的默认命名空间号（仅在路径里没写 <c>ns=</c> 时使用）。</summary>
    public int Index { get; init; }

    // object（BACnet）
    public string? ObjectType { get; init; }
    public int Instance { get; init; }
    public string? Property { get; init; }

    /// <summary>
    /// 数组元素索引；<c>-1</c> 表示「整段、不带索引」。0 是合法索引（数组长度元素），
    /// 所以不能用 0 当「没有索引」的哨兵。
    /// </summary>
    public int PropIndex { get; init; } = -1;

    /// <summary>写优先级（BACnet priority 1..16）；<c>0</c> 表示不指定。只对写有意义。</summary>
    public int WritePriority { get; init; }

    // file（Modbus 文件记录）
    public int FileId { get; init; }
    public int RecordId { get; init; }

    public static PointAddress Register(string area, int offset, int bit = -1) => new()
    {
        Kind = PointAddressKind.Register,
        Area = area,
        Offset = offset,
        Bit = bit,
    };

    public static PointAddress Symbol(string path, int index = 0, string? property = null) => new()
    {
        Kind = PointAddressKind.Symbol,
        Path = path,
        Index = index,
        Property = property,
    };

    public static PointAddress Object(
        string objectType, int instance, string property, int propIndex = -1, int writePriority = 0) => new()
    {
        Kind = PointAddressKind.Object,
        ObjectType = objectType,
        Instance = instance,
        Property = property,
        PropIndex = propIndex,
        WritePriority = writePriority,
    };

    public static PointAddress File(int fileId, int recordId, int offset = 0) => new()
    {
        Kind = PointAddressKind.File,
        FileId = fileId,
        RecordId = recordId,
        Offset = offset,
    };
}
