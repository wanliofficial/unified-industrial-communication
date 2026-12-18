using System.Globalization;
using Uic.Driver;

namespace Uic.Codec.HostLink;

/// <summary>
/// Host Link 的 FCS：从起始符 <c>@</c> 到正文最后一个字符逐字符异或，
/// 结果写成两位大写十六进制（W342-E1-14 §2-2「FCS Calculations」）。
///
/// 两个容易写错的地方在这里被显式挡住：
/// 1. 异或的是 **ASCII 字符本身**，不是字符解码出来的十六进制字节。命令正文是
///    ASCII 化的十六进制串，<c>"40"</c> 参与异或的是 <c>'4'</c>(0x34) 与 <c>'0'</c>(0x30)，
///    而不是 <c>0x40</c>。按字节异或会得到一个「看起来也像校验和」的错值，
///    现象是每一帧都被 PLC 以 FCS 错误拒绝。
/// 2. 结果必须是 **两位**：小于 0x10 时补前导零。只写一位会让 FCS 后面的
///    <c>*</c> 被当成校验和的一部分，整帧错位。
/// </summary>
public static class HostLinkFcs
{
    private const string Protocol = HostLinkConstants.ProtocolName;

    /// <summary>计算 FCS。<paramref name="text"/> 必须从 <c>@</c> 开始，到正文最后一个字符结束。</summary>
    public static byte Compute(ReadOnlySpan<char> text)
    {
        if (text.Length == 0)
            throw DriverException.ProtocolError(Protocol, "encode", "Host Link frame is empty");

        if (text[0] != HostLinkConstants.StartCode)
            throw DriverException.ProtocolError(Protocol, "encode",
                $"Host Link frame must start with '{HostLinkConstants.StartCode}', got '{text[0]}'");

        byte fcs = 0;
        foreach (var c in text)
        {
            // Host Link 只走 7 位 ASCII。出现非 ASCII 字符说明调用方把二进制
            // 直接塞进了正文——先报错，不要算出一个「碰巧能过」的校验和。
            if (c > 0x7F)
                throw DriverException.ProtocolError(Protocol, "encode",
                    $"Host Link frame carries non-ASCII character U+{(int)c:X4}");

            fcs ^= (byte)c;
        }

        return fcs;
    }

    /// <summary>两位大写十六进制。补前导零是协议要求，不是格式偏好。</summary>
    public static string Format(byte value)
        => value.ToString("X2", CultureInfo.InvariantCulture);

    /// <summary>把两位十六进制文本解析回字节；非法文本按协议错误处理。</summary>
    public static byte Parse(ReadOnlySpan<char> text)
    {
        if (text.Length != 2 ||
            !byte.TryParse(text, NumberStyles.HexNumber, CultureInfo.InvariantCulture, out var value))
        {
            throw DriverException.ProtocolError(Protocol, "decode",
                $"Host Link FCS '{text.ToString()}' is not two hexadecimal digits");
        }

        return value;
    }
}
