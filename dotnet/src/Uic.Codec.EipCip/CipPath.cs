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
    /// 符号/文件标签 → 路径段。点号分隔的每一段各自成一个 Data Segment
    /// （<c>Motor1.Run</c> → 两个段），与 pycomm3 的 tag_request_path 一致。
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
            AppendDataSymbol(seg, part);
        }
        return seg.ToArray();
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
}