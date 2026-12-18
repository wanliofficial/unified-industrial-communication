using System.Globalization;

namespace Uic.Codec.EipCip;

/// <summary>
/// 欧姆龙 NJ/NX Sysmac 变量标签解析器（设备标签 <c>dialect: omron</c>）。
///
/// 欧姆龙与 ControlLogix 同走 CIP 符号标签（Tag Server 的 <c>0x91</c> 段），语法几乎一致：
/// 点号分隔的标识符段（<c>GVL.Velocity</c>、<c>Program.Main.Motor1.Run</c>）、单段全局变量
/// （<c>Velocity</c>）、单维数组（<c>Arr[3]</c>）、位段（<c>Flag.0</c>）。产出与
/// <see cref="EipSymbolicParser"/> 相同的 <see cref="EipTarget"/>，故帧层零差异——这正是
/// 「同帧换标签模式」的 A 档缺口该有的成本。
///
/// 唯一扩展：拒绝多维数组 <c>Arr[0,1]</c>——v1 不支持，明确报错而不是静默按单维解析
/// （按单维解析会读错元素数，比拒绝更危险）。
/// </summary>
public sealed class OmronCipAddress : IEipAddressParser
{
    public EipDialect Dialect => EipDialect.Symbolic;

    public bool TryParse(string? addressName, out EipTarget target, out string error)
    {
        target = null!;
        error = string.Empty;

        var text = addressName?.Trim() ?? string.Empty;
        if (text.Length == 0)
        {
            error = "omron tag is empty";
            return false;
        }

        var elements = 1;
        var bracket = text.IndexOf('[');
        if (bracket >= 0)
        {
            if (text[^1] != ']')
            {
                error = $"omron tag '{addressName}': array index must be closed with ']'";
                return false;
            }

            var inner = text[(bracket + 1)..^1].Trim();
            // 欧姆龙多维数组（如 Arr[0,1]）v1 不支持：明确拒绝，不静默按单维解析。
            if (inner.Contains(','))
            {
                error = $"omron tag '{addressName}': multi-dimensional arrays are not supported in v1";
                return false;
            }
            if (!int.TryParse(inner, NumberStyles.None, CultureInfo.InvariantCulture, out var index) || index < 1)
            {
                error = $"omron tag '{addressName}': array index must be a positive integer";
                return false;
            }

            elements = index;
            text = text[..bracket];
        }

        if (!IsValidTagPath(text, out var reason))
        {
            error = $"omron tag '{addressName}': {reason}";
            return false;
        }

        target = new EipTarget
        {
            Dialect = EipDialect.Symbolic,
            Kind = EipKind.Tag,
            TagPath = text,
            Elements = elements,
        };
        return true;
    }

    /// <summary>点号分隔的段：标识符（字母/下划线开头）或纯数字位段，至少一段。</summary>
    private static bool IsValidTagPath(string text, out string reason)
    {
        reason = string.Empty;
        if (text.Length == 0)
        {
            reason = "tag path is empty";
            return false;
        }

        var segments = text.Split('.');
        if (segments.Any(string.IsNullOrEmpty))
        {
            reason = "tag path has an empty segment (stray or trailing '.')";
            return false;
        }

        foreach (var segment in segments)
        {
            if (!IsIdentifier(segment) && !segment.All(char.IsDigit))
            {
                reason = $"segment '{segment}' is not a valid identifier or bit index";
                return false;
            }
        }

        return true;
    }

    private static bool IsIdentifier(string segment)
    {
        if (segment.Length == 0) return false;
        var first = segment[0];
        if (!(char.IsLetter(first) || first == '_')) return false;
        foreach (var c in segment)
            if (!(char.IsLetterOrDigit(c) || c == '_')) return false;
        return true;
    }
}
