using Uic.Codec.S7;
using Uic.Driver;

namespace Uic.Codec.Ppi;

/// <summary>
/// PPI（S7-200）地址入口：把配置文本翻成 <see cref="S7Address"/>，供驱动构造
/// <c>S7ReadItem</c> / <c>S7WriteItem">。
///
/// <para>与 S7-300/400 的 <see cref="S7Address.Parse"/> 的关键差异（spec §1.5）：</para>
/// <list type="bullet">
/// <item><c>V</c> 内存恒映射到 area 0x84 + <b>DB1</b>（libnodave <c>daveReadBytes(dc, daveDB, 1, …)</c> 口径）；
/// S7 驱动的 <c>db1</c> 也是 area 0x84 DB1，恰好一致。</item>
/// <item><c>I</c>=0x81、<c>Q</c>=0x82、<c>M</c>=0x83，DB=0。</item>
/// <item><c>AI</c>=0x06、<c>AQ</c>=0x07（S7-200 特有，S7 驱动没有）：<b>只字读写，位访问报错</b>。</item>
/// <item>S7-200 的 <c>SM</c>/<c>S</c>/<c>T</c>/<c>C</c>/<c>HC</c> 区<b>明确拒绝</b>：SM 语义特殊、
/// T/C 是「位 + 当前值」复合体、HC 只读且 DWord，都不在本版范围。</item>
/// </list>
///
/// 解析结果只保留数字（字节偏移 / bit）；字母的语义到此为止，窗口切分、组帧、切片解码
/// 都面对 <see cref="S7Address"/>。
/// </summary>
public static class PpiAddress
{
    /// <summary>
    /// 解析配置文本。接受的前缀（大小写不敏感）：
    /// <c>V/VB/VW/VD</c>、<c>M/MB/MW/MD</c>、<c>I/IB/IW</c>、<c>Q/QB/QW</c>、
    /// <c>AI/AIW</c>、<c>AQ/AQW</c>；可选 <c>.bit</c>（0..7，AI/AQ 除外）。
    /// 前缀的 B/W/D 不影响字节偏移，只与点位的 <c>dataType</c> 语义有关（驱动按类型决定读几字节）。
    /// </summary>
    public static S7Address Parse(PointAddress address, string protocol = PpiConstants.ProtocolName)
    {
        if (address.Kind != PointAddressKind.Register)
            throw DriverException.Unsupported(protocol, "encode",
                $"address kind '{address.Kind}' is not supported by PPI; use register addressing (V100, M10.3, IW0)");

        if (address.Offset < 0)
            throw DriverException.Address(protocol, "encode", $"negative byte offset {address.Offset}");

        var area = (address.Area ?? string.Empty).Trim().ToLowerInvariant();
        if (area.Length == 0)
            throw DriverException.Unsupported(protocol, "encode",
                "address.area is required (v, i, q, m, aiw, aqw)");

        // bit 0..7（与 S7 一致；平台层允许到 15 是 Modbus 口径，S7-200 字节只有 8 位）。
        if (address.Bit > 7)
            throw DriverException.Address(protocol, "encode",
                $"bit {address.Bit} is out of range for S7-200 (0..7); byte {address.Offset} only has 8 bits");

        var (areaCode, db) = MapArea(area, protocol, address.Offset);

        // AI/AQ 只支持字读写：带 bit 一律拒绝（模拟量没有位语义）。
        if ((areaCode == PpiConstants.AreaAnalogIn || areaCode == PpiConstants.AreaAnalogOut) && address.Bit >= 0)
            throw DriverException.Unsupported(protocol, "encode",
                $"analog area '{area}' has no bit access; drop the .{address.Bit} and read the whole word");

        return new S7Address(areaCode, db, address.Offset, address.Bit);
    }

    /// <summary>区文本 → (区码, DB号)。V→(0x84, DB1)；表外区抛 Unsupported。</summary>
    private static (byte Area, int Db) MapArea(string area, string protocol, int offset)
    {
        // v / vb / vw / vd：S7-200 的 V 内存 = area 0x84 + DB1。
        if (area is "v" or "vb" or "vw" or "vd")
            return (PpiConstants.AreaDataBlock, PpiConstants.VMemoryDb);

        if (area is "m" or "mb" or "mw" or "md")
            return (PpiConstants.AreaFlag, 0);

        if (area is "i" or "ib" or "iw")
            return (PpiConstants.AreaInput, 0);

        if (area is "q" or "qb" or "qw")
            return (PpiConstants.AreaOutput, 0);

        if (area is "ai" or "aiw")
            return (PpiConstants.AreaAnalogIn, 0);

        if (area is "aq" or "aqw")
            return (PpiConstants.AreaAnalogOut, 0);

        throw DriverException.Unsupported(protocol, "encode",
            $"unknown or unsupported area '{area}'; PPI supports v, m, i, q, aiw, aqw " +
            "(SM/S/T/C/HC are not supported in this build)");
    }

    /// <summary>诊断用：把 <see cref="S7Address"/> 翻回可读文本（V100 / M10.0 / AIW0 形态）。</summary>
    public static string Describe(S7Address address) => address.Area switch
    {
        PpiConstants.AreaDataBlock => address.IsBit ? $"V{address.ByteOffset}.{address.Bit}" : $"V{address.ByteOffset}",
        PpiConstants.AreaFlag => address.IsBit ? $"M{address.ByteOffset}.{address.Bit}" : $"M{address.ByteOffset}",
        PpiConstants.AreaInput => address.IsBit ? $"I{address.ByteOffset}.{address.Bit}" : $"I{address.ByteOffset}",
        PpiConstants.AreaOutput => address.IsBit ? $"Q{address.ByteOffset}.{address.Bit}" : $"Q{address.ByteOffset}",
        PpiConstants.AreaAnalogIn => $"AIW{address.ByteOffset}",
        PpiConstants.AreaAnalogOut => $"AQW{address.ByteOffset}",
        _ => $"?0x{address.Area:x2}:{address.ByteOffset}",
    };
}
