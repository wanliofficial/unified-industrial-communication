using System.Globalization;
using Uic.Driver;

namespace Uic.Codec.HostLink;

/// <summary>
/// FA 帧：把一条 FINS 帧按「每个字节两位十六进制」ASCII 化，套进 Host Link 外壳
/// （W342-E1-14 §3-5-3 / §3-5-5）。
///
/// 帧体本身由 <see cref="Uic.Codec.Fins.FinsMessage"/> 负责——Host Link 只是传输方式，
/// FINS 命令体（MRC/SRC + 6 字节寻址参数 + 数据）与 FINS/TCP 完全一致。
/// 唯一的差别是头：直连时 FINS 头只有 ICF/DA2/SA2/SID 四字节（§3-5-3）。
/// </summary>
public static class HostLinkFins
{
    private const string Protocol = HostLinkConstants.ProtocolName;

    /// <summary>
    /// 构造一条 FA 命令帧（含 FCS 与 <c>*CR</c>）。
    ///
    /// <paramref name="wait"/> 是响应等待时间，0..15，单位 10 ms，只占**一位**十六进制
    /// （§3-5-3 图：<c>@</c> + 单元号(2) + <c>FA</c> + 等待(1) + FINS 头）。写成两位
    /// 会让 PLC 把第二个字符当成 ICF 的高位，整帧错位。
    /// </summary>
    public static string BuildRequest(int unit, int wait, ReadOnlySpan<byte> finsFrame)
    {
        if (wait is < 0 or > HostLinkConstants.MaxWait)
            throw DriverException.Address(Protocol, "encode",
                $"response wait {wait} is outside 0..{HostLinkConstants.MaxWait} (hex digit, 10 ms units)");

        if (finsFrame.IsEmpty)
            throw DriverException.ProtocolError(Protocol, "encode", "FA frame carries no FINS body");

        var body = string.Concat(
            HostLinkConstants.StartCode.ToString(),
            Bcd(unit, 2),
            HostLinkConstants.HeaderCodeFins,
            wait.ToString("X1", CultureInfo.InvariantCulture),
            Convert.ToHexString(finsFrame));

        return HostLinkFrame.Build(body);
    }

    /// <summary>
    /// 从 FA 响应的正文里取出裸 FINS 帧。
    ///
    /// 响应正文比命令多一段「响应等待时间回显」（§3-5-5 的响应格式图：<c>@</c> + 单元号
    /// + <c>FA</c> + <c>00</c> + ICF…）。图上是两位，但同一手册的命令格式是一位；
    /// 现场两种固件都见过。这里用**奇偶性**判定，而不是猜：FINS 帧的十六进制串
    /// 长度必为偶数，所以「去掉 2 位后仍为偶数」就是两位回显，否则是一位。
    /// 这个判定是自校验的——猜错时长度必为奇数，解析会直接失败。
    /// </summary>
    public static byte[] ParseResponseText(string text)
    {
        if (text.Length < 4)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FA response body is '{text}'; too short to carry a wait echo and a FINS frame");

        var echo = (text.Length - 2) % 2 == 0 ? 2 : 1;
        var finsHex = text[echo..];

        if (finsHex.Length == 0 || finsHex.Length % 2 != 0)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FA response carries an odd number of hexadecimal characters ({finsHex.Length})");

        try
        {
            return Convert.FromHexString(finsHex);
        }
        catch (FormatException ex)
        {
            throw DriverException.ProtocolError(Protocol, "decode",
                $"FA response body is not hexadecimal: {ex.Message}");
        }
    }

    private static string Bcd(int value, int digits)
    {
        var max = 1;
        for (var i = 0; i < digits; i++) max *= 10;

        if (value < 0 || value >= max)
            throw DriverException.Address(Protocol, "encode",
                $"Host Link unit {value} does not fit in {digits} BCD digits (max {max - 1})");

        return value.ToString("D" + digits.ToString(CultureInfo.InvariantCulture), CultureInfo.InvariantCulture);
    }
}
