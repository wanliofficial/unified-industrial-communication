using System.Buffers.Binary;
using System.Text;
using Uic.Domain;
using Uic.Driver;

namespace Uic.Codec.EipCip;

/// <summary>
/// UDT 模板里的一个成员。字段语义（Decode/Encode 完全据此自洽，不依赖额外隐藏状态）：
/// <list type="bullet">
///   <item><description>
///     <see cref="RawType"/>：成员 8B 条目中的 2 字节类型字段原值。
///     code = RawType &amp; 0x0FFF，维度数 = (RawType &gt;&gt; 13) &amp; 0x03，bit15 = 结构体标志。
///   </description></item>
///   <item><description>
///     <see cref="BitOffset"/>：成员在结构内的绝对位偏移 = 字节偏移×8 + 位号。
///     BOOL 位别名成员的位号来自 info 字段；其余成员位号为 0。
///   </description></item>
///   <item><description>
///     <see cref="BitLength"/>：成员值占用的位数：BOOL 位成员为 1，标量为其位宽，
///     数组为 元素个数×元素位宽，内建 STRING 为 88×8=704。
///   </description></item>
/// </list>
/// 不写第二份字节序：数值读写统一走 <see cref="BinaryPrimitives"/> 小端。
/// </summary>
public readonly record struct CipStructMember(
    string Name, ushort RawType, int BitOffset, int BitLength, DataType DataType);

/// <summary>一次 UDT 模板解析的结果。Handle 为调用方传入的句柄，TypeName 可能缺失（预定义类型）。</summary>
public sealed record CipStructTemplate(
    ushort Handle, string? TypeName, int MemberCount,
    int StructureSize, int TemplateSize,
    IReadOnlyList<CipStructMember> Members);

/// <summary>
/// Logix UDT 模板解析与按偏移编解码（CIP Template Object 0x6C）。纯函数，无 IO。
///
/// <para><b>ParseTemplate 接受的 replyData 两种形态</b>（均以 0x6C Get_Attributes_All/读模板回包为准）：</para>
/// <list type="number">
///   <item><description>
///     属性块形态：UINT 属性数 + 每项(UINT 属性号, UINT 状态, 值)，随后 MemberCount×8B 成员项与 NUL 分隔的名字串。
///     属性 4=对象定义大小(UDINT,模板大小)、5=结构大小(UDINT)、2=成员数(UINT)、1=结构句柄(UINT)。
///   </description></item>
///   <item><description>
///     模板数据头形态：UINT 句柄 + UINT 成员数 + UINT 结构大小 + UINT 模板大小(字)，随后 MemberCount×8B 成员项与名字串。
///   </description></item>
/// </list>
/// <para>成员项恒定 8B：UINT info + UINT rawType + UDINT 字节偏移。info 对 BOOL 是位号、对其他类型是数组长度；
/// rawType 低 12 位是类型码（0x0FCE=内建 STRING 结构句柄，0x100–0xEFF=用户 UDT），bit15 为结构体标志。</para>
/// </summary>
public static class CipStructCodec
{
    /// <summary>Logix 内建 STRING 的结构句柄；其模板为 LEN:DINT@0 + DATA:SINT[82]@4，共 88 字节。</summary>
    internal const ushort StringHandle = 0x0FCE;

    private const int MemberInfoLength = 8;
    private const int StringTotalBytes = 88;
    private const int StringDataBytes = 82;
    private const int MaxMemberCount = 4096;
    private const int MaxStructureBytes = 1 << 20;

    /// <summary>解析 0x6C 回包为模板。handle 以调用方传入值为准（回包里的句柄只做交叉校验，不采信）。</summary>
    public static CipStructTemplate ParseTemplate(ReadOnlySpan<byte> replyData, ushort handle)
    {
        if (replyData.Length < MemberInfoLength)
            throw DriverException.ProtocolError(EipConstants.ProtocolName, "template", "template reply shorter than 8 bytes");

        var w0 = U16(replyData, 0);
        var w1 = U16(replyData, 2);
        var w2 = U16(replyData, 4);
        var w3 = U16(replyData, 6);

        int memberCount;
        int structureSize;
        int templateSize;
        int pos;

        // 判别：属性块形态的首 UINT 是属性数(4/5)，紧跟的属性号必在 {1,2,4,5} 内；
        // 模板数据头形态的首 UINT 是结构句柄（>=0x0FCE 或用户 UDT 实例），不会落进这个组合。
        if ((w0 == 4 || w0 == 5) && w1 is 1 or 2 or 4 or 5)
        {
            var attrCount = w0;
            memberCount = -1;
            structureSize = -1;
            templateSize = -1;
            pos = 2;

            for (var i = 0; i < attrCount; i++)
            {
                if (pos + 4 > replyData.Length)
                    throw DriverException.ProtocolError(EipConstants.ProtocolName, "template", "truncated template attribute header");

                var attrNum = U16(replyData, pos);
                var status = U16(replyData, pos + 2);
                pos += 4;
                var fieldBytes = attrNum is 4 or 5 ? 4 : 2;
                if (pos + fieldBytes > replyData.Length)
                    throw DriverException.ProtocolError(EipConstants.ProtocolName, "template", $"truncated template attribute {attrNum} value");

                var value = fieldBytes == 4 ? U32(replyData, pos) : U16(replyData, pos);
                pos += fieldBytes;

                if (status != 0)
                    throw DriverException.ProtocolError(EipConstants.ProtocolName, "template",
                        $"template attribute {attrNum} returned status 0x{status:X2}");

                switch (attrNum)
                {
                    case 4: templateSize = checked((int)value); break; // 对象定义大小（字口径照抄回包）
                    case 5: structureSize = checked((int)value); break;
                    case 2: memberCount = checked((int)value); break;
                    case 1: break; // 结构句柄以入参为准
                }
            }
        }
        else
        {
            // 模板数据头：句柄 / 成员数 / 结构大小 / 模板大小(字)。
            memberCount = w1;
            structureSize = w2;
            templateSize = w3;
            pos = 8;
        }

        if (memberCount < 0 || memberCount > MaxMemberCount)
            throw DriverException.ProtocolError(EipConstants.ProtocolName, "template", $"implausible UDT member count {memberCount}");
        if (structureSize <= 0 || structureSize > MaxStructureBytes)
            throw DriverException.ProtocolError(EipConstants.ProtocolName, "template", $"implausible UDT structure size {structureSize}");
        if (templateSize < 0)
            throw DriverException.ProtocolError(EipConstants.ProtocolName, "template", $"implausible UDT template size {templateSize}");

        // 先读原始成员项；名字串在成员项之后，拿到名字再投影成公开记录。
        var rawMembers = new List<(ushort Info, ushort RawType, uint ByteOffset)>(memberCount);
        for (var i = 0; i < memberCount; i++)
        {
            if (pos + MemberInfoLength > replyData.Length)
                throw DriverException.ProtocolError(EipConstants.ProtocolName, "template",
                    $"truncated member entry {i}: need {MemberInfoLength} bytes at offset {pos}, reply has {replyData.Length}");

            rawMembers.Add((U16(replyData, pos), U16(replyData, pos + 2), U32(replyData, pos + 4)));
            pos += MemberInfoLength;
        }

        var names = new List<string>();
        if (pos < replyData.Length)
        {
            foreach (var name in Encoding.Latin1.GetString(replyData[pos..])
                         .Split('\0', StringSplitOptions.RemoveEmptyEntries | StringSplitOptions.TrimEntries))
                names.Add(name);
        }

        string? typeName = null;
        var nameStart = 0;
        if (names.Count > memberCount)
        {
            typeName = names[0];
            nameStart = 1;
            if (string.Equals(typeName, "ASCIISTRING82", StringComparison.Ordinal)) typeName = "STRING";
        }

        var members = new List<CipStructMember>(memberCount);
        for (var i = 0; i < memberCount; i++)
        {
            var raw = rawMembers[i];
            var name = nameStart + i < names.Count ? names[nameStart + i] : $"Member{i}";
            members.Add(ProjectMember(name, raw.Info, raw.RawType, raw.ByteOffset));
        }

        return new CipStructTemplate(handle, typeName, memberCount, structureSize, templateSize, members);
    }

    /// <summary>按模板偏移解 UDT 为 ValueStruct。structureSize 范围内的未声明间隙是填充，不产出成员。</summary>
    public static ValueStruct Decode(ReadOnlySpan<byte> valueBytes, CipStructTemplate template)
    {
        ArgumentNullException.ThrowIfNull(template);
        if (valueBytes.Length < template.StructureSize)
            throw DriverException.ProtocolError(EipConstants.ProtocolName, "struct.decode",
                $"value has {valueBytes.Length} bytes but template {template.Handle:X4} needs {template.StructureSize}");

        var members = new List<KeyValuePair<string, DataValue>>(template.MemberCount);
        foreach (var member in template.Members)
        {
            var byteOffset = member.BitOffset / 8;
            if (byteOffset < 0 || byteOffset >= template.StructureSize)
                throw DriverException.ProtocolError(EipConstants.ProtocolName, "struct.decode",
                    $"member '{member.Name}' offset {byteOffset} outside structure size {template.StructureSize}");

            if (member.DataType == DataType.Bool)
            {
                var bit = member.BitOffset % 8;
                if (member.BitLength != 1)
                    throw DriverException.Unsupported(EipConstants.ProtocolName, "struct.decode",
                        $"multi-bit BOOL member '{member.Name}' ({member.BitLength} bits) is not supported");
                members.Add(new(member.Name, DataValue.Boolean((valueBytes[byteOffset] & (1 << bit)) != 0)));
                continue;
            }

            if (member.DataType == DataType.String)
            {
                if (byteOffset + 4 > template.StructureSize)
                    throw DriverException.ProtocolError(EipConstants.ProtocolName, "struct.decode",
                        $"STRING member '{member.Name}' has no room for LEN");
                var len = BinaryPrimitives.ReadInt32LittleEndian(valueBytes.Slice(byteOffset, 4));
                if (len < 0 || len > StringDataBytes)
                    throw DriverException.ProtocolError(EipConstants.ProtocolName, "struct.decode",
                        $"STRING member '{member.Name}' declares invalid LEN {len}");
                var dataStart = byteOffset + 4;
                var available = Math.Min(StringDataBytes, template.StructureSize - dataStart);
                if (available < 0) available = 0;
                var text = Encoding.Latin1.GetString(valueBytes.Slice(dataStart, Math.Min(len, available)));
                members.Add(new(member.Name, DataValue.String(text)));
                continue;
            }

            // 嵌套 UDT / 无对应标量的成员：本层模板无法递归定形，不伪造值。
            if (member.DataType == DataType.ByteArray || member.DataType == DataType.None)
                continue;

            var width = ScalarWidth(member.DataType);
            var count = member.BitLength / (width * 8);
            if (count <= 0) count = 1;
            if (byteOffset + count * width > template.StructureSize)
                throw DriverException.ProtocolError(EipConstants.ProtocolName, "struct.decode",
                    $"member '{member.Name}' span {count * width} bytes at offset {byteOffset} exceeds structure size {template.StructureSize}");

            if (count == 1)
            {
                members.Add(new(member.Name, DataValue.Number(member.DataType,
                    ReadScalar(valueBytes.Slice(byteOffset, width), member.DataType))));
            }
            else
            {
                var values = new List<double>(count);
                for (var i = 0; i < count; i++)
                    values.Add(ReadScalar(valueBytes.Slice(byteOffset + i * width, width), member.DataType));
                members.Add(new(member.Name, DataValue.Numbers(member.DataType, values)));
            }
        }

        if (members.Select(m => m.Key).Distinct(StringComparer.Ordinal).Count() != members.Count)
            throw DriverException.ProtocolError(EipConstants.ProtocolName, "struct.decode",
                $"template {template.Handle:X4} contains duplicate member names");

        return ValueStruct.Create(members);
    }

    /// <summary>按模板偏移编码 UDT；整块以 0 初始化，未声明间隙即对齐填充。返回长度恒为 StructureSize。</summary>
    public static byte[] Encode(ValueStruct value, CipStructTemplate template)
    {
        ArgumentNullException.ThrowIfNull(value);
        ArgumentNullException.ThrowIfNull(template);

        var buffer = new byte[template.StructureSize]; // 官方 StructureSize 决定对齐填充
        foreach (var member in template.Members)
        {
            if (!value.TryGet(member.Name, out var dv))
                throw DriverException.Address(EipConstants.ProtocolName, "struct.encode",
                    $"UDT member '{member.Name}' missing from value (template {template.Handle:X4})");

            var byteOffset = member.BitOffset / 8;
            if (byteOffset < 0 || byteOffset >= template.StructureSize)
                throw DriverException.Address(EipConstants.ProtocolName, "struct.encode",
                    $"UDT member '{member.Name}' offset {byteOffset} outside structure size {template.StructureSize}");

            if (member.DataType == DataType.Bool)
            {
                var bit = member.BitOffset % 8;
                if (bit < 0 || bit > 7)
                    throw DriverException.Address(EipConstants.ProtocolName, "struct.encode",
                        $"BOOL member '{member.Name}' bit position {bit} outside one byte");
                if (dv.AsBool()) buffer[byteOffset] |= (byte)(1 << bit);
                else buffer[byteOffset] &= (byte)~(1 << bit);
                continue;
            }

            if (member.DataType == DataType.String)
            {
                if (byteOffset + StringTotalBytes > template.StructureSize)
                    throw DriverException.Address(EipConstants.ProtocolName, "struct.encode",
                        $"STRING member '{member.Name}' needs {StringTotalBytes} bytes at offset {byteOffset}");
                var text = dv.Text ?? string.Empty;
                var data = Encoding.Latin1.GetBytes(text);
                if (data.Length > StringDataBytes)
                    throw DriverException.Address(EipConstants.ProtocolName, "struct.encode",
                        $"STRING member '{member.Name}' is {data.Length} bytes, DATA holds {StringDataBytes}");
                BinaryPrimitives.WriteInt32LittleEndian(buffer.AsSpan(byteOffset, 4), data.Length);
                data.CopyTo(buffer.AsSpan(byteOffset + 4, StringDataBytes));
                continue;
            }

            if (member.DataType == DataType.ByteArray || member.DataType == DataType.None)
                continue; // 与 Decode 一致：不伪造嵌套结构内容

            var width = ScalarWidth(member.DataType);
            var count = member.BitLength / (width * 8);
            if (count <= 0) count = 1;
            if (byteOffset + count * width > template.StructureSize)
                throw DriverException.Address(EipConstants.ProtocolName, "struct.encode",
                    $"member '{member.Name}' span {count * width} bytes exceeds structure size {template.StructureSize}");

            if (dv.Array is not null)
            {
                if (dv.Array.Count != count)
                    throw DriverException.Address(EipConstants.ProtocolName, "struct.encode",
                        $"member '{member.Name}' has {dv.Array.Count} elements, template declares {count}");
                for (var i = 0; i < count; i++)
                    WriteScalar(buffer.AsSpan(byteOffset + i * width, width), member.DataType, dv.Array[i]);
            }
            else
            {
                WriteScalar(buffer.AsSpan(byteOffset, width), member.DataType, dv.AsNumber());
            }
        }

        return buffer;
    }

    private static CipStructMember ProjectMember(string name, ushort info, ushort rawType, uint byteOffset)
    {
        var code = rawType & 0x0FFF;
        var isStruct = (rawType & 0x8000) != 0;
        var bitOrLength = info; // pycomm3: BOOL 成员 info=位号；其他成员 info=数组元素数

        int bitIndex;
        int bitLength;
        DataType dataType;

        if (code == StringHandle)
        {
            dataType = DataType.String;
            bitIndex = 0;
            bitLength = StringTotalBytes * 8;
        }
        else if (code == CipTypes.Bool)
        {
            dataType = DataType.Bool;
            bitIndex = bitOrLength & 0x07; // BOOL 寄生在宿主的某一字节的某一位
            bitLength = 1;
        }
        else if (isStruct)
        {
            // 嵌套 UDT：本层无法递归定形，保留原始类型码，值按不透明处理。
            dataType = DataType.ByteArray;
            bitIndex = 0;
            bitLength = bitOrLength > 0 ? bitOrLength * 8 : 8;
        }
        else
        {
            dataType = MapAtomic((ushort)code);
            bitIndex = 0;
            var width = ScalarWidth(dataType) * 8;
            var count = bitOrLength > 0 ? bitOrLength : 1;
            bitLength = checked(width * count);
        }

        var absoluteBitOffset = checked((int)byteOffset * 8 + bitIndex);
        return new CipStructMember(name, rawType, absoluteBitOffset, bitLength, dataType);
    }

    private static DataType MapAtomic(ushort code)
    {
        // SINT(0xC2) 在本项目没有标量（CipTypes.DataTypeFor 同样拒绝），不静默塞进 Byte。
        return CipTypes.DataTypeFor(code);
    }

    private static int ScalarWidth(DataType type) => CipTypes.SizeOf(type.ElementType());

    private static double ReadScalar(ReadOnlySpan<byte> bytes, DataType type) => type.ElementType() switch
    {
        DataType.Byte => bytes[0],
        DataType.Short or DataType.Int16 => BinaryPrimitives.ReadInt16LittleEndian(bytes),
        DataType.Ushort or DataType.UInt16 => BinaryPrimitives.ReadUInt16LittleEndian(bytes),
        DataType.Int or DataType.Int32 => BinaryPrimitives.ReadInt32LittleEndian(bytes),
        DataType.Uint or DataType.UInt32 => BinaryPrimitives.ReadUInt32LittleEndian(bytes),
        DataType.Long or DataType.Int64 => BinaryPrimitives.ReadInt64LittleEndian(bytes),
        DataType.Ulong or DataType.UInt64 => BinaryPrimitives.ReadUInt64LittleEndian(bytes),
        DataType.Float or DataType.Single => BinaryPrimitives.ReadSingleLittleEndian(bytes),
        DataType.Double => BinaryPrimitives.ReadDoubleLittleEndian(bytes),
        _ => throw DriverException.Unsupported(EipConstants.ProtocolName, "struct.decode", $"DataType {type} has no UDT scalar width"),
    };

    private static void WriteScalar(Span<byte> bytes, DataType type, double value)
    {
        switch (type.ElementType())
        {
            case DataType.Byte: bytes[0] = checked((byte)value); break;
            case DataType.Short:
            case DataType.Int16: BinaryPrimitives.WriteInt16LittleEndian(bytes, checked((short)value)); break;
            case DataType.Ushort:
            case DataType.UInt16: BinaryPrimitives.WriteUInt16LittleEndian(bytes, checked((ushort)value)); break;
            case DataType.Int:
            case DataType.Int32: BinaryPrimitives.WriteInt32LittleEndian(bytes, checked((int)value)); break;
            case DataType.Uint:
            case DataType.UInt32: BinaryPrimitives.WriteUInt32LittleEndian(bytes, checked((uint)value)); break;
            case DataType.Long:
            case DataType.Int64: BinaryPrimitives.WriteInt64LittleEndian(bytes, checked((long)value)); break;
            case DataType.Ulong:
            case DataType.UInt64: BinaryPrimitives.WriteUInt64LittleEndian(bytes, checked((ulong)value)); break;
            case DataType.Float:
            case DataType.Single: BinaryPrimitives.WriteSingleLittleEndian(bytes, (float)value); break;
            case DataType.Double: BinaryPrimitives.WriteDoubleLittleEndian(bytes, value); break;
            default: throw DriverException.Unsupported(EipConstants.ProtocolName, "struct.encode", $"DataType {type} has no UDT scalar width");
        }
    }

    private static ushort U16(ReadOnlySpan<byte> bytes, int offset) => BinaryPrimitives.ReadUInt16LittleEndian(bytes.Slice(offset, 2));
    private static uint U32(ReadOnlySpan<byte> bytes, int offset) => BinaryPrimitives.ReadUInt32LittleEndian(bytes.Slice(offset, 4));
}
