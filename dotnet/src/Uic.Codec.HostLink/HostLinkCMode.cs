using System.Globalization;
using Uic.Driver;

namespace Uic.Codec.HostLink;

/// <summary>
/// C-mode 的一个内存区：读/写头代码与可寻址范围（W342-E1-14 §4-3）。
///
/// 只收录有明确 BCD 范围的两页：CIO（RR/WR，0000..6143）与 DM（RD/WD，0000..9999）。
/// HR/AR/EM 的 C-mode 命令存在，但本驱动的地址表按 FINS 的区名统一表达，
/// 而这些区在 C-mode 下的范围与 FINS 不一致；宁可不做，也不猜一个范围。
/// </summary>
public readonly record struct CModeArea(string Name, string ReadCode, string WriteCode, int MaxWord);

/// <summary>一条 C-mode 响应：结束码 + 读回的字（写响应没有数据）。</summary>
public sealed record CModeResponse(ushort EndCode, ushort[] Words);

/// <summary>
/// C-mode（Host Link 经典命令）的组帧与解析。
///
/// 与 FA（FINS over Host Link）的关键差别：
/// 1. 地址与字数都是 **4 位 BCD**，所以 CIO 只能到 6143、DM 只能到 9999。
///    这也是 FA 存在的理由——新机型的大地址区只能用 FINS 命令访问。
/// 2. 数据是每个字 4 位十六进制，高字节在前。
/// 3. **没有位命令**：RR/WR、RD/WD 都是字单位。位点只能走 <c>mode=fins</c>。
/// </summary>
public static class HostLinkCMode
{
    private const string Protocol = HostLinkConstants.ProtocolName;

    private static readonly Dictionary<string, CModeArea> Areas =
        new(StringComparer.OrdinalIgnoreCase)
        {
            ["CIO"] = new("CIO", "RR", "WR", 6143),
            ["DM"] = new("DM", "RD", "WD", 9999),
        };

    /// <summary>把驱动层区名翻成 C-mode 区。未知区在组帧前拒绝。</summary>
    public static CModeArea ResolveArea(string? area)
    {
        var name = (area ?? string.Empty).Trim();
        if (name.Length == 0)
            throw DriverException.Address(Protocol, "encode", "C-mode address is missing an area");

        if (Areas.TryGetValue(name, out var resolved))
            return resolved;

        throw DriverException.Address(Protocol, "encode",
            $"C-mode supports only CIO (0..6143) and DM (0..9999), got '{name}'; " +
            "use mode=fins for WR, HR, AR and EM areas");
    }

    /// <summary>构造一条 C-mode 读命令（含 FCS 与 <c>*CR</c>）。</summary>
    public static string BuildRead(int unit, CModeArea area, int startWord, int count)
    {
        if (count is < 1 or > HostLinkConstants.MaxCModeWords)
            throw DriverException.Address(Protocol, "encode",
                $"C-mode read count {count} is outside 1..{HostLinkConstants.MaxCModeWords} " +
                "(a single response frame carries at most 30 words)");

        ValidateWord(area, startWord, count);

        var body = string.Concat(
            HostLinkConstants.StartCode.ToString(),
            Bcd(unit, 2, "unit"),
            area.ReadCode,
            Bcd(startWord, 4, "start word"),
            Bcd(count, 4, "word count"));

        return HostLinkFrame.Build(body);
    }

    /// <summary>构造一条 C-mode 写命令（含 FCS 与 <c>*CR</c>）。</summary>
    public static string BuildWrite(int unit, CModeArea area, int startWord, ReadOnlySpan<ushort> words)
    {
        if (words.Length is < 1 or > HostLinkConstants.MaxCModeWords)
            throw DriverException.Address(Protocol, "encode",
                $"C-mode write count {words.Length} is outside 1..{HostLinkConstants.MaxCModeWords}");

        ValidateWord(area, startWord, words.Length);

        var body = string.Concat(
            HostLinkConstants.StartCode.ToString(),
            Bcd(unit, 2, "unit"),
            area.WriteCode,
            Bcd(startWord, 4, "start word"));

        var builder = new System.Text.StringBuilder(body, body.Length + words.Length * 4 + 4);
        foreach (var word in words)
            builder.Append(word.ToString("X4", CultureInfo.InvariantCulture));

        return HostLinkFrame.Build(builder.ToString());
    }

    /// <summary>
    /// 解析一条 C-mode 响应。<paramref name="envelope"/> 已由 <see cref="HostLinkFrame.ParseResponse"/> 拆好。
    ///
    /// 单元号与头代码必须与请求一致：同一条串行总线上挂着多台 PLC 时，
    /// 别的单元的回帧长得和本机响应一模一样。
    /// </summary>
    public static CModeResponse ParseResponse(
        HostLinkEnvelope envelope, int expectedUnit, string expectedHeaderCode, int expectedWords)
    {
        if (!string.Equals(envelope.Unit, Bcd(expectedUnit, 2, "unit"), StringComparison.Ordinal))
            throw DriverException.ProtocolError(Protocol, "decode",
                $"C-mode response unit '{envelope.Unit}' does not match request " +
                $"'{Bcd(expectedUnit, 2, "unit")}'");

        if (!string.Equals(envelope.HeaderCode, expectedHeaderCode, StringComparison.Ordinal))
            throw DriverException.ProtocolError(Protocol, "decode",
                $"C-mode response header '{envelope.HeaderCode}' does not match request " +
                $"'{expectedHeaderCode}'");

        var text = envelope.Text;
        if (text.Length < 2)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"C-mode response carries no end code ('{text}')");

        var endCode = (ushort)ParseHex(text.AsSpan(0, 2), "end code");
        var data = text[2..];

        if (endCode != 0)
        {
            if (data.Length != 0)
                throw DriverException.ProtocolError(Protocol, "decode",
                    $"C-mode error response 0x{endCode:X2} must not carry data, got {data.Length} characters");

            return new CModeResponse(endCode, Array.Empty<ushort>());
        }

        if (data.Length != expectedWords * 4)
            throw DriverException.ProtocolError(Protocol, "decode",
                $"C-mode response carries {data.Length} data characters; " +
                $"{expectedWords} word(s) need {expectedWords * 4}");

        var words = new ushort[expectedWords];
        for (var i = 0; i < expectedWords; i++)
            words[i] = (ushort)ParseHex(data.AsSpan(i * 4, 4), "word data");

        return new CModeResponse(0, words);
    }

    /// <summary>结束码的类别判定，供驱动映射成点位质量。</summary>
    public static ErrorKind Classify(ushort endCode) => endCode switch
    {
        // 13 = FCS 错误；14/18 = 格式/帧长错误：都是链路或组帧问题。
        0x13 or 0x14 or 0x18 or 0xA3 or 0xA4 or 0xA8 => ErrorKind.Protocol,
        // 15 = 条目数据错误；A5 = 多帧写数据错误：地址/数据写错。
        0x15 or 0xA5 => ErrorKind.Address,
        // 01 = RUN 模式下不可执行。
        0x01 => ErrorKind.Address,
        _ => ErrorKind.Protocol,
    };

    public static string Describe(ushort endCode) => endCode switch
    {
        0x00 => "normal completion",
        0x01 => "not executable in RUN mode",
        0x13 => "FCS error",
        0x14 => "format error",
        0x15 => "entry number data error",
        0x18 => "frame length error",
        0x21 => "not executable due to CPU Unit CPU error",
        0xA3 => "aborted due to FCS error in transmit data",
        0xA4 => "aborted due to format error in transmit data",
        0xA5 => "aborted due to entry number data error in transmit data",
        0xA8 => "aborted due to frame length error in transmit data",
        _ => $"unknown C-mode end code 0x{endCode:X2}",
    };

    private static void ValidateWord(CModeArea area, int startWord, int count)
    {
        if (startWord < 0 || startWord > area.MaxWord)
            throw DriverException.Address(Protocol, "encode",
                $"C-mode {area.Name} start word {startWord} is outside 0..{area.MaxWord}");

        var last = (long)startWord + count - 1;
        if (last > area.MaxWord)
            throw DriverException.Address(Protocol, "encode",
                $"C-mode {area.Name} range {startWord}..{last} exceeds 0..{area.MaxWord}");
    }

    /// <summary>
    /// 十进制补零。BCD 对十进制数就是它的十进制数字本身——真正要守的是**范围**：
    /// 超过位数就报错，绝不截断（截断会把 D20000 静默变成 D0000）。
    /// </summary>
    private static string Bcd(int value, int digits, string what)
    {
        if (value < 0)
            throw DriverException.Address(Protocol, "encode", $"C-mode {what} {value} is negative");

        var max = 1;
        for (var i = 0; i < digits; i++) max *= 10;

        if (value >= max)
            throw DriverException.Address(Protocol, "encode",
                $"C-mode {what} {value} does not fit in {digits} BCD digits (max {max - 1})");

        return value.ToString("D" + digits.ToString(CultureInfo.InvariantCulture), CultureInfo.InvariantCulture);
    }

    private static int ParseHex(ReadOnlySpan<char> text, string what)
    {
        if (!int.TryParse(text, NumberStyles.HexNumber, CultureInfo.InvariantCulture, out var value))
            throw DriverException.ProtocolError(Protocol, "decode",
                $"C-mode {what} '{text.ToString()}' is not hexadecimal");

        return value;
    }
}
