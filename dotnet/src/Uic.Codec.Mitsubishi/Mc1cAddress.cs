using System.Globalization;
using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// 1C 的 <c>addressName</c> 解析：<c>&lt;软元件&gt;:&lt;编号&gt;[.&lt;位号&gt;]</c>。
///
/// 为什么不复用 <see cref="AddressText"/>：1C 的编号基数**按软元件区分**——三菱的
/// 十六进制软元件（<c>X/Y/B/W</c>）、汇川的八进制软元件（<c>X/Y</c>），其余是十进制。
/// <see cref="AddressText"/> 的裸写一律十进制（它区分不出 <c>X:10</c> 与 <c>D:10</c>
/// 的基数差异），照它解析会让现场「照着编程软件写 <c>X10</c>、读到的却是 X16」。
///
/// 返回值里的 <c>Offset</c> 是**十进制绝对编号**：之后的窗口切分、组帧、逐点解码
/// 只面对数字，基数差异到此为止；组帧时再按同一口径写回文本（八进制原样回写）。
/// </summary>
public static class Mc1cAddress
{
    public static PointAddress Parse(string? addressName, string? protocol = null)
        => Parse(addressName, Mc1cProfiles.Melsec, protocol);

    public static PointAddress Parse(string? addressName, Mc1cDeviceTable table, string? protocol = null)
    {
        protocol ??= table.Protocol;

        var text = addressName?.Trim();
        if (string.IsNullOrEmpty(text))
            throw DriverException.Address(protocol, "encode", "addressName is required");

        var colon = text.IndexOf(':');
        if (colon < 0)
            throw DriverException.Address(protocol, "encode",
                $"cannot parse '{text}'; expected <device>:<number>[.bit] " +
                $"(e.g. D:100, X:10, M:9000, D:100.3); devices: " +
                string.Join(", ", table.SupportedDeviceNames));

        var area = text[..colon].Trim();
        var rest = text[(colon + 1)..].Trim();

        if (!table.TryGetNumber(area, out var number))
            throw DriverException.Address(protocol, "encode",
                $"unknown device '{area}' in '{text}'; devices: " +
                string.Join(", ", table.SupportedDeviceNames));

        var bit = -1;
        var dot = rest.IndexOf('.');
        if (dot >= 0)
        {
            var bitText = rest[(dot + 1)..].Trim();
            rest = rest[..dot].Trim();

            // 位号只允许 0..15，恒为十进制：`D:100.10` 是第 100 字第 10 位。
            if (!int.TryParse(bitText, NumberStyles.None, CultureInfo.InvariantCulture, out bit) ||
                bit > 15)
                throw DriverException.Address(protocol, "encode",
                    $"bit '{bitText}' in '{text}' must be 0..15 " +
                    "(decimal; 1C writes the bit number as a plain decimal digit)");
        }

        var offset = ParseNumber(area, rest, number, text, protocol);

        if (!number.Contains(offset))
            throw DriverException.Address(protocol, "encode",
                $"{area}:{rest} in '{text}' is outside {number.Describe()} " +
                $"({number.BaseName}, {number.Digits}-digit)");

        return PointAddress.Register(area, offset, bit);
    }

    /// <summary>
    /// 编号文本 → 十进制编号：按该软元件的基数读（十六进制裸写即十六进制、八进制裸写即
    /// 八进制、其余十进制）。十六进制额外接受 <c>0x</c> 前缀与 <c>h</c> 后缀；八进制
    /// **不接受**它们——<c>X:0x10</c> 会被读成「十六点」，而现场想写的是 X10（八点）。
    /// </summary>
    private static int ParseNumber(
        string area, string text, Mc1cNumber number, string addressName, string protocol)
    {
        if (number.Base == McNumberBase.Hexadecimal)
        {
            if (text.StartsWith("0x", StringComparison.OrdinalIgnoreCase))
                text = text[2..];
            else if (text.Length > 1 && text[^1] is 'h' or 'H')
                text = text[..^1];
        }
        else if (number.Base == McNumberBase.Octal &&
                 (text.StartsWith("0x", StringComparison.OrdinalIgnoreCase) ||
                  (text.Length > 1 && text[^1] is 'h' or 'H')))
            throw DriverException.Address(protocol, "encode",
                $"{area} number '{text}' in '{addressName}' must be plain octal digits: " +
                $"this device is numbered in octal ({number.Describe()}), " +
                "so 0x/h spellings would mean a different point");

        if (!number.TryParse(text, out var value))
            throw DriverException.Address(protocol, "encode",
                $"{area} number '{text}' in '{addressName}' is not {number.BaseName}; " +
                $"legal range {number.Describe()}" +
                (number.Base == McNumberBase.Octal ? " (octal digits are 0..7)" : ""));

        return value;
    }
}
