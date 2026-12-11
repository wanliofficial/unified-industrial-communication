using System.Buffers.Binary;
using System.Collections.Concurrent;
using System.Text;
using Uic.Codec.EipCip;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Sim.EipCip;

/// <summary>
/// 从站上的一个 CIP 标签：类型 + 元素数 + 线上小端字节。
///
/// 为什么存字节而不是 <see cref="DataValue"/>：回包就是「类型码 + 若干元素的小端字节」，
/// 直接持有字节省掉每次读都重新编码；写入也只是整段替换，不会出现「字节与值不同步」。
/// 编码/解码仍走 <c>ValueCodec</c>，从站不另写一份字节序。
/// </summary>
public sealed record EipTagValue(DataType Type, int Elements, byte[] Bytes);

/// <summary>
/// UDT 结构体模板定义：成员名 + 类型 + 绝对字节偏移。与驱动侧 <c>CipStructTemplate</c> 同口径，
/// 但只承载编解码必需的最小信息——模板的线上字节由从站现场拼，不复用 0x6C 解析。
/// </summary>
public sealed record EipStructMemberDef(string Name, DataType Type, int Offset);

/// <summary>一个结构体标签：结构句柄 + 成员模板 + 当前字节（含对齐补零）。</summary>
public sealed record EipStructTagValue(ushort Handle, EipStructMemberDef[] Members, byte[] Bytes);

/// <summary>结构体模板定义（结构句柄 → 成员 + 结构大小）。</summary>
public sealed record EipStructTemplateDef(ushort Handle, EipStructMemberDef[] Members, int StructureSize);

/// <summary>符号表条目：实例号 + 类型码 + 外部访问。驱动按类型码低 12 位反查句柄。</summary>
public sealed record EipSymbolDef(string Name, int InstanceId, ushort TypeCode, SymbolExternalAccess Access);

/// <summary>
/// EtherNet/IP 从站的内存模型：一张「标签 → 值」字典 + 固定 Identity 对象。
///
/// 与 MC 从站的软元件数组不同，CIP 的标签是「名字 → 值」，没有地址空间；数组只是
/// 同一标签下的 N 个连续元素。所以这里按名字索引，元素数随标签自身。
///
/// Identity 用标准 47 字节实例布局（vendor/type/code/rev/status/serial/name/state），
/// 让 GetAttributesAll 回包与真机形态一致——回环读 Identity 时才做得了「按偏移取产品码」。
/// </summary>
public sealed class EipSlaveModel
{
    public const ushort VendorId = 0x0001;
    public const ushort DeviceType = 0x000E;   // programmable controller
    public const ushort ProductCode = 0x1B1E;
    public const byte RevisionMajor = 4;
    public const byte RevisionMinor = 2;
    public const ushort IdentityStatus = 0x0010; // minor recoverable fault，非 0 便于断言「读的是这一个字段」
    public const uint SerialNumber = 0x00C0FFEE;
    public const string ProductName = "Uic Sim CIP";
    public const byte State = 0x03;            // operational

    /// <summary>Identity 实例属性的总字节数（GetAttributesAll 回包长度）。</summary>
    public const int IdentitySize = 47;

    private const int NameFieldSize = 32;

    private readonly ConcurrentDictionary<string, EipTagValue> _tags = new(StringComparer.Ordinal);
    private readonly ConcurrentDictionary<string, EipStructTagValue> _structs = new(StringComparer.Ordinal);
    private readonly ConcurrentDictionary<ushort, EipStructTemplateDef> _templates = new();
    private readonly ConcurrentDictionary<string, EipSymbolDef> _symbols = new(StringComparer.Ordinal);

    /// <summary>已处理的 CIP 请求数。用例用它断言「确实发过帧」。</summary>
    public int RequestCount;

    /// <summary>
    /// 播种一个数值标签。<paramref name="type"/> 是**标量**类型（数组也传标量类型，
    /// 元素数由 <paramref name="values"/> 决定），与点位声明的类型口径一致。
    /// </summary>
    public void Seed(string tag, DataType type, params double[] values)
    {
        if (values.Length == 0)
            throw new ArgumentException("a tag needs at least one value", nameof(values));

        _tags[tag] = new EipTagValue(type, values.Length, Encode(type, values));
    }

    /// <summary>播种一个 BOOL 标签（CIP BOOL 是 1 字节/元素，不走 16 位寄存器口径）。</summary>
    public void SeedBool(string tag, params bool[] values)
    {
        if (values.Length == 0)
            throw new ArgumentException("a tag needs at least one value", nameof(values));

        var bytes = new byte[values.Length];
        for (var i = 0; i < values.Length; i++) bytes[i] = values[i] ? (byte)1 : (byte)0;
        _tags[tag] = new EipTagValue(DataType.Bool, values.Length, bytes);
    }

    public bool TryGet(string tag, out EipTagValue value) => _tags.TryGetValue(tag, out value!);

    public void Set(string tag, EipTagValue value) => _tags[tag] = value;

    /// <summary>把标签当前的字节解回 <see cref="DataValue"/>，供用例断言写入是否落地。</summary>
    public DataValue? ValueAt(string tag)
    {
        if (!_tags.TryGetValue(tag, out var tagValue)) return null;

        if (tagValue.Type == DataType.Bool)
        {
            if (tagValue.Elements == 1)
                return DataValue.Boolean(tagValue.Bytes[0] != 0);
            var bools = new double[tagValue.Elements];
            for (var i = 0; i < bools.Length; i++) bools[i] = tagValue.Bytes[i] != 0 ? 1d : 0d;
            return DataValue.Numbers(DataType.BoolArray, bools);
        }

        return ValueCodec.Decode(tagValue.Bytes, tagValue.Type, DataFormat.DCBA, tagValue.Elements);
    }

    /// <summary>GetAttributesAll(Identity) 回包：47 字节标准实例布局。</summary>
    public byte[] IdentityBytes()
    {
        var buf = new byte[IdentitySize];
        BinaryPrimitives.WriteUInt16LittleEndian(buf.AsSpan(0, 2), VendorId);
        BinaryPrimitives.WriteUInt16LittleEndian(buf.AsSpan(2, 2), DeviceType);
        BinaryPrimitives.WriteUInt16LittleEndian(buf.AsSpan(4, 2), ProductCode);
        buf[6] = RevisionMajor;
        buf[7] = RevisionMinor;
        BinaryPrimitives.WriteUInt16LittleEndian(buf.AsSpan(8, 2), IdentityStatus);
        BinaryPrimitives.WriteUInt32LittleEndian(buf.AsSpan(10, 4), SerialNumber);

        // product_name：1 字节长度 + ASCII，定长 32 字节字段（不足补 0）。
        var name = Encoding.ASCII.GetBytes(ProductName);
        var n = Math.Min(name.Length, NameFieldSize - 1);
        buf[14] = (byte)n;
        name.AsSpan(0, n).CopyTo(buf.AsSpan(15));

        buf[46] = State;
        return buf;
    }

    /// <summary>GetAttributesSingle(Identity, attribute) 回包：只取该属性的那一段字节。</summary>
    public bool TryIdentityAttribute(int attribute, out byte[] bytes)
    {
        var all = IdentityBytes();
        var (offset, length) = attribute switch
        {
            1 => (0, 2),    // vendor_id
            2 => (2, 2),    // device_type
            3 => (4, 2),    // product_code
            4 => (6, 2),    // revision
            5 => (8, 2),    // status
            6 => (10, 4),   // serial_number
            7 => (14, NameFieldSize), // product_name
            8 => (46, 1),   // state
            _ => (-1, 0),
        };

        if (offset < 0)
        {
            bytes = Array.Empty<byte>();
            return false;
        }

        bytes = all.AsSpan(offset, length).ToArray();
        return true;
    }

    // ── 结构体模板 / 符号表（Task 6 补齐）────────────────────────────────

    /// <summary>结构体标签表快照。</summary>
    public IReadOnlyDictionary<string, EipStructTagValue> Structs => _structs;

    /// <summary>结构体模板表（结构句柄 → 成员定义 + 结构大小）。</summary>
    public IReadOnlyDictionary<ushort, EipStructTemplateDef> Templates => _templates;

    /// <summary>符号表（名字 → 实例号/类型码/访问）。</summary>
    public IReadOnlyDictionary<string, EipSymbolDef> Symbols => _symbols;

    /// <summary>声明一个结构体标签（含句柄与对齐补零的初始字节）。</summary>
    public void SeedStruct(string tag, ushort handle, EipStructMemberDef[] members, int size)
        => _structs[tag] = new EipStructTagValue(handle, members, new byte[size]);

    /// <summary>登记一个结构体模板（按结构句柄索引）。结构大小与成员偏移独立，允许尾部填充。</summary>
    public void SeedTemplate(ushort handle, EipStructMemberDef[] members, int structureSize)
        => _templates[handle] = new EipStructTemplateDef(handle, members, structureSize);

    /// <summary>登记一个符号表条目。</summary>
    public void SeedSymbol(string tag, int instanceId, ushort typeCode, SymbolExternalAccess access)
        => _symbols[tag] = new EipSymbolDef(tag, instanceId, typeCode, access);

    public bool TryGetStruct(string tag, out EipStructTagValue value) => _structs.TryGetValue(tag, out value!);

    /// <summary>整体替换一个结构体标签的字节（驱动写入）。</summary>
    public bool TryUpdateStruct(string tag, byte[] bytes)
    {
        if (!_structs.TryGetValue(tag, out var current)) return false;
        if (bytes.Length != current.Bytes.Length) return false;
        _structs[tag] = current with { Bytes = bytes };
        return true;
    }

    public bool TryGetTemplate(ushort handle, out EipStructTemplateDef template)
        => _templates.TryGetValue(handle, out template!);

    /// <summary>按名字取符号实例号（0x55 属性列表用）。</summary>
    public bool TryGetSymbolInstance(string tag, out int instanceId)
    {
        if (_symbols.TryGetValue(tag, out var symbol))
        {
            instanceId = symbol.InstanceId;
            return true;
        }
        instanceId = 0;
        return false;
    }

    /// <summary>符号表名字序列（驱动按名字分页枚举）。</summary>
    public IReadOnlyList<string> SymbolsFrom(int start)
    {
        var names = _symbols.Keys.ToArray();
        var page = new List<string>();
        for (var i = start; i < names.Length; i++) page.Add(names[i]);
        return page;
    }

    /// <summary>标量/数组宽度（字节）。走 <c>CipTypes.SizeOf</c>，STRING 按 88B 内建结构算。</summary>
    public static int TypeWidth(DataType type)
        => type == DataType.String ? 88 : CipTypes.SizeOf(type);

    private static byte[] Encode(DataType type, double[] values)
    {
        var scalar = type.ElementType();
        if (scalar is DataType.Bool or DataType.Byte)
        {
            var bytes = new byte[values.Length];
            for (var i = 0; i < values.Length; i++)
                bytes[i] = scalar == DataType.Bool
                    ? (values[i] != 0 ? (byte)1 : (byte)0)
                    : (byte)values[i];
            return bytes;
        }

        var registers = values.Length * CipTypes.SizeOf(scalar) / 2;
        return ValueCodec.Encode(DataValue.Numbers(type, values), type, DataFormat.DCBA, registers);
    }
}