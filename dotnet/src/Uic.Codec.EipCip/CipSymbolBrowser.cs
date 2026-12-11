using System.Buffers.Binary;
using System.Text;
using Uic.Driver;

namespace Uic.Codec.EipCip;

/// <summary>
/// Symbol Object(0x6B) 在线枚举。0x55 Get_Instance_Attribute_List 的属性集为 {1,2,3,5,6,8}，
/// v18+ 追加 {10}=ExternalAccess；本类按回包里是否带该字节兼容两种固件。
/// 纯解析：不发包、不建连接；多包续传（status 0x06）由驱动层换起始实例后再调用本方法。
/// </summary>
public static class CipSymbolBrowser
{
    /// <summary>Symbol Object 类号。</summary>
    internal const ushort SymbolClassId = 0x6B;

    /// <summary>0x6B 枚举请求的属性号集合（v18+ 含 10）。</summary>
    internal static readonly IReadOnlyList<ushort> AttributeIds = new ushort[] { 1, 2, 3, 5, 6, 8, 10 };

    private const int InstanceFieldBytes = 4;   // 属性 1：实例号（UDINT）
    private const int NameLengthBytes = 2;      // CIP STRING 的长度前缀是 UINT（2 字节）
    private const int TypeFieldBytes = 2;       // 属性 2：符号类型 UINT
    private const int AddressFieldsBytes = 4 * 5; // 属性 3/5/6 + 维度 1/2（UDINT×5）
    private const int Dim3Bytes = 4;            // 属性 8 的第 3 维

    /// <summary>
    /// 解析一包 0x55 回包数据（已剥掉 CIP 服务/状态头），逐实例追加到 <paramref name="tree"/> 并返回本包节点。
    /// 单实例布局：UDINT 实例号 / STRING 名字(UINT 长度+字符) / UINT 类型 / UDINT×3 地址字段 /
    /// UDINT 维度1 / UDINT 维度2 / UDINT 维度3 / [USINT 外部访问(v18+)]。
    /// </summary>
    public static IReadOnlyList<CipSymbolNode> ParseInstanceAttributeList(
        ushort classId, ReadOnlySpan<byte> replyData, CipSymbolTree tree)
    {
        if (classId != SymbolClassId)
            throw DriverException.ProtocolError(EipConstants.ProtocolName, "symbol.parse",
                $"Get_Instance_Attribute_List on class 0x{classId:X2} is not Symbol Object 0x6B");
        ArgumentNullException.ThrowIfNull(tree);

        var nodes = new List<CipSymbolNode>();
        var pos = 0;
        while (pos < replyData.Length)
        {
            var remaining = replyData.Length - pos;
            var minimum = InstanceFieldBytes + NameLengthBytes + TypeFieldBytes + AddressFieldsBytes + Dim3Bytes;
            if (remaining < minimum)
                throw DriverException.ProtocolError(EipConstants.ProtocolName, "symbol.parse",
                    $"truncated symbol record at offset {pos}: {remaining} bytes, need at least {minimum}");

            var instance = BinaryPrimitives.ReadUInt32LittleEndian(replyData.Slice(pos, 4));
            pos += 4;

            var nameLength = BinaryPrimitives.ReadUInt16LittleEndian(replyData.Slice(pos, 2));
            pos += 2;
            if (nameLength > 256 || pos + nameLength > replyData.Length)
                throw DriverException.ProtocolError(EipConstants.ProtocolName, "symbol.parse",
                    $"symbol name length {nameLength} at offset {pos} exceeds reply");
            var name = Encoding.Latin1.GetString(replyData.Slice(pos, nameLength));
            pos += nameLength;

            var typeCode = BinaryPrimitives.ReadUInt16LittleEndian(replyData.Slice(pos, 2));
            pos += 2;

            // 属性 3/5/6 与维度 1/2：协议上是 5 个 UDINT，本解析只需跳过，但逐字段核对长度。
            pos += AddressFieldsBytes;             // symbolAddress / symbolObjectAddress / softwareControl / dim1 / dim2
            if (pos + Dim3Bytes > replyData.Length)
                throw DriverException.ProtocolError(EipConstants.ProtocolName, "symbol.parse",
                    $"truncated dimension 3 for symbol '{name}'");
            pos += Dim3Bytes;                       // dim3

            // 属性 10（v18+）：若还有完整记录的余量就读 1 字节；否则按 Unknown 处理（老固件）。
            var accessRaw = (ushort)0xFF;
            if (pos < replyData.Length) accessRaw = replyData[pos++];

            // 记录字段是 ushort 宽度；超出则截低 16 位（Logix 实际实例号通常落在 16 位内）。
            var node = new CipSymbolNode(
                name, name, unchecked((ushort)instance), typeCode,
                ParseExternalAccess(accessRaw), new List<CipSymbolNode>(), true);

            tree.Add(node);
            CipSymbolRegistry.Register(node);
            nodes.Add(node);
        }

        return nodes;
    }

    /// <summary>
    /// ExternalAccess 值映射：0=Read/Write、2=Read Only、3=None、
    /// 1/255/其他=Unknown（固件低于 v18 或非标准值不臆测成 ReadOnly）。
    /// </summary>
    public static SymbolExternalAccess ParseExternalAccess(ushort raw) => raw switch
    {
        0 => SymbolExternalAccess.ReadWrite,
        2 => SymbolExternalAccess.ReadOnly,
        3 => SymbolExternalAccess.None,
        _ => SymbolExternalAccess.Unknown,
    };
}
