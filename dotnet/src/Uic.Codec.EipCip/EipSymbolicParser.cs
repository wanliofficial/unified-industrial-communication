namespace Uic.Codec.EipCip;

/// <summary>
/// ControlLogix / CompactLogix 符号标签解析器。
///
/// 语法：点号分隔的标识符段（<c>Motor1.Run</c>、<c>Speed</c>），末尾可带数组下标
/// <c>[n]</c>（<c>Speed[3]</c> → 从元素 0 起读 3 个元素）。标识符以字母或下划线开头，含字母数字与下划线；
/// 纯数字段（<c>Tag.0</c>）作为位段接受，由 <see cref="CipPath.Symbolic"/> 编码成 0x00+位号。
///
/// 为什么只认点号段：ControlLogix 的标签就是「结构名.成员名.子成员」，点号是它的原生分隔；
/// 冒号在符号标签里不出现，因此冒号出现即交给文件方言，两者不会互相误判。
/// </summary>
public sealed class EipSymbolicParser : IEipAddressParser
{
    public EipDialect Dialect => EipDialect.Symbolic;

    public bool TryParse(string? addressName, out EipTarget target, out string error)
    {
        target = null!;
        error = string.Empty;

        var text = addressName?.Trim() ?? string.Empty;
        if (text.Length == 0)
        {
            error = "symbolic tag is empty";
            return false;
        }

        var elements = 1;
        var bracket = text.IndexOf('[');
        if (bracket >= 0)
        {
            if (text[^1] != ']')
            {
                error = $"symbolic tag '{addressName}': array index must be closed with ']'";
                return false;
            }

            var indexText = text[(bracket + 1)..^1].Trim();
            if (!int.TryParse(indexText, out var index) || index < 1)
            {
                error = $"symbolic tag '{addressName}': array index must be a positive integer";
                return false;
            }

            elements = index;
            text = text[..bracket];
        }

        if (!IsValidTagPath(text, out var reason))
        {
            error = $"symbolic tag '{addressName}': {reason}";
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
                reason = $"segment '{segment}' is not a valid identifier or bit index (letters/digits/underscore, not starting with a digit)";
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
