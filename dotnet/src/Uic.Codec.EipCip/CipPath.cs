using System.Text;
using Uic.Driver;

namespace Uic.Codec.EipCip;

/// <summary>
/// CIP 路径段编码（§2.3）。
///
/// 逻辑段（Class/Instance/Attribute）走 <c>0x20/0x24/0x30</c>，值以 8/16/32 位小端；
/// 符号/文件标签走 Data Segment <c>0x91</c> + 长度 + ASCII（奇数长补 0 对齐到字）。
/// 路径长度在调用方以「16 位字数」前缀给出（CIP 的 Path Size 单位是字，不是字节）。
///
/// 编码规则照 pycomm3 的 <c>LogicalSegment</c>/<c>DataSegment</c>/<c>PADDED_EPATH</c> 钉死，
/// 而不是凭记忆——路径少补一个 0x00 对齐字节，整条报文在真机上就会被判路径段错误。
/// </summary>
public static class CipPath
{
    private const byte TypeClass = 0x20;      // LogicalSegment: class_id, 8-bit format
    private const byte TypeInstance = 0x24;   // LogicalSegment: instance_id
    private const byte TypeAttribute = 0x30;  // LogicalSegment: attribute_id
    private const byte TypeDataSymbol = 0x91; // DataSegment: ANSI extended symbol (0x80 | 0x11)
    private const byte TypeBitSegment = 0x00; // BitSegment: 后接 1B 位号（Tag.0 的末尾数字段）

    /// <summary>逻辑段：Class + Instance [+ Attribute]。不含 Attribute 时 Attribute 传 0 或省略。</summary>
    public static byte[] Logical(int classId, int instanceId, int attributeId = 0)
    {
        var seg = new List<byte>(12);
        AppendLogical(seg, TypeClass, classId);
        AppendLogical(seg, TypeInstance, instanceId);
        if (attributeId > 0) AppendLogical(seg, TypeAttribute, attributeId);
        return seg.ToArray();
    }

    /// <summary>
    /// 符号/文件标签 → 路径段。点号分隔的每一段各自成一个段（<c>Motor1.Run</c> → 两个 Data Segment），
    /// 与 pycomm3 的 tag_request_path 一致。末尾纯数字段按位段编码（<c>Tag.0</c> → 0x00 0x00），
    /// <c>Tag.DN</c> 这类助记符仍走普通符号段。
    /// </summary>
    public static byte[] Symbolic(string tagPath)
    {
        if (string.IsNullOrEmpty(tagPath))
            throw DriverException.Address(EipConstants.ProtocolName, "path", "symbolic tag path is empty");

        var parts = tagPath.Split('.');
        var seg = new List<byte>(tagPath.Length + parts.Length * 2);
        foreach (var part in parts)
        {
            if (part.Length == 0)
                throw DriverException.Address(EipConstants.ProtocolName, "path", $"tag path '{tagPath}' has an empty segment");
            if (part.All(char.IsDigit)) AppendBitSegment(seg, part, tagPath);
            else AppendDataSymbol(seg, part);
        }
        return seg.ToArray();
    }

    /// <summary>
    /// Port Segment（§2.3 / 冻结契约 §3）。头字节高 4 位是 port、低 4 位是 linkAddress 字节数；
    /// port&gt;0xF 时 port 位固定 0xF 并追加 1 字节扩展 port。段（含 tail）按字对齐，奇数补 0x00。
    /// </summary>
    public static byte[] PortSegment(int port, ReadOnlySpan<byte> linkAddress, ReadOnlySpan<byte> tail = default)
    {
        if (port < 0)
            throw DriverException.Address(EipConstants.ProtocolName, "path", $"port segment port {port} is negative");
        if (linkAddress.Length > 0x0F)
            throw DriverException.Address(
                EipConstants.ProtocolName, "path",
                $"link address is {linkAddress.Length} bytes, exceeds the 4-bit size nibble (max 15)");

        var seg = new List<byte>(2 + linkAddress.Length + tail.Length + 1);
        if (port <= 0x0F)
        {
            seg.Add((byte)((port << 4) | linkAddress.Length));
        }
        else
        {
            if (port > byte.MaxValue)
                throw DriverException.Address(
                    EipConstants.ProtocolName, "path",
                    $"port {port} exceeds the 1-byte extended port field");
            seg.Add((byte)(0xF0 | linkAddress.Length)); // 0xF 标记后随扩展端口字节
            seg.Add((byte)port);
        }
        foreach (var b in linkAddress) seg.Add(b);
        foreach (var b in tail) seg.Add(b);
        if (seg.Count % 2 != 0) seg.Add(0x00);
        return seg.ToArray();
    }

    /// <summary>槽号路由便捷重载：背板 port=1，linkAddress 为 slot 单字节，后接逻辑/符号段 tail。</summary>
    public static byte[] SlotPortSegment(int slot, ReadOnlySpan<byte> tail = default)
    {
        if (slot < 0 || slot > byte.MaxValue)
            throw DriverException.Address(
                EipConstants.ProtocolName, "path", $"slot {slot} must fit in one byte");
        return PortSegment(1, new[] { (byte)slot }, tail);
    }

    /// <summary>把路径字节数换算成 CIP Path Size（16 位字数）。奇数长度说明有段没对齐，当场拒绝。</summary>
    public static byte WordSize(ReadOnlySpan<byte> path)
    {
        if (path.Length % 2 != 0)
            throw DriverException.ProtocolError(EipConstants.ProtocolName, "path", $"CIP path is {path.Length} bytes (odd); segments must be word-aligned");
        return (byte)(path.Length / 2);
    }

    private static void AppendLogical(List<byte> seg, byte type, int value)
    {
        if (value < 0)
            throw DriverException.Address(EipConstants.ProtocolName, "path", $"logical segment value {value} is negative");

        if (value <= 0xFF)
        {
            seg.Add(type);              // format bits 00 = 8-bit
            seg.Add((byte)value);
        }
        else if (value <= 0xFFFF)
        {
            seg.Add((byte)(type | 0x01)); // format bits 01 = 16-bit
            seg.Add((byte)(value & 0xFF));
            seg.Add((byte)((value >> 8) & 0xFF));
        }
        else
        {
            seg.Add((byte)(type | 0x03)); // format bits 11 = 32-bit
            seg.Add((byte)(value & 0xFF));
            seg.Add((byte)((value >> 8) & 0xFF));
            seg.Add((byte)((value >> 16) & 0xFF));
            seg.Add((byte)((value >> 24) & 0xFF));
        }
    }

    private static void AppendDataSymbol(List<byte> seg, string name)
    {
        var ascii = Encoding.ASCII.GetBytes(name);
        if (ascii.Length > 0xFF)
            throw DriverException.Address(EipConstants.ProtocolName, "path", $"tag segment '{name}' exceeds the 255-byte ANSI symbol limit");

        seg.Add(TypeDataSymbol);
        seg.Add((byte)ascii.Length);
        seg.AddRange(ascii);
        if (ascii.Length % 2 != 0) seg.Add(0x00); // 奇数长补 0 对齐到字
    }

    /// <summary>
    /// 位段：段类型 0x00 + 1B 位号。<c>Tag.0</c> → 00 00；<c>Tag.15</c> → 00 0F。
    /// 位号按 1 字节约束（0..255），超范围报 Address 而不是静默截断成低位。
    /// </summary>
    private static void AppendBitSegment(List<byte> seg, string name, string tagPath)
    {
        if (!int.TryParse(name, out var bit) || bit < 0 || bit > byte.MaxValue)
            throw DriverException.Address(
                EipConstants.ProtocolName, "path",
                $"tag path '{tagPath}': bit segment '{name}' must be a byte-sized bit index (0..255)");
        seg.Add(TypeBitSegment);
        seg.Add((byte)bit);
    }
}