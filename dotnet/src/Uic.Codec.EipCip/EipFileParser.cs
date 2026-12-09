namespace Uic.Codec.EipCip;

/// <summary>
/// PLC-5 / SLC 500 文件地址解析器。
///
/// 语法：
/// <list type="bullet">
///   <item><description><c>N7:0</c> / <c>F8:1</c> —— 文件区 + 文件号 + 冒号 + 元素号；</description></item>
///   <item><description><c>T4:2.ACC</c> —— 再点一个段成员（定时/计数器的 ACC/DN/PRE 等）；</description></item>
///   <item><description><c>N7[3]</c> —— 文件本身的数组（从元素 0 起的 3 个连续元素）。</description></item>
/// </list>
///
/// 文件区是可选的单个字母（N=INT、F=REAL、T=Timer、C=Counter、B=Bit、O=Output、I=Input…），
/// 文件号与元素号是十进制。
///
/// 说明：文件方言的数组形态（<c>file[elem]</c>）以真机/参考实现校正为准，本版只支持
/// 「从元素 0 起的连续 n 个元素」这一最常见读法，并在文档写明；遇到更复杂的分段数组在组帧前报 address 错。
/// </summary>
public sealed class EipFileParser : IEipAddressParser
{
    public EipDialect Dialect => EipDialect.File;

    public bool TryParse(string? addressName, out EipTarget target, out string error)
    {
        target = null!;
        error = string.Empty;

        var text = addressName?.Trim() ?? string.Empty;
        if (text.Length == 0)
        {
            error = "file address is empty";
            return false;
        }

        var elements = 1;
        var hadArray = false;
        var bracket = text.IndexOf('[');
        if (bracket >= 0)
        {
            if (text[^1] != ']')
            {
                error = $"file address '{addressName}': array index must be closed with ']'";
                return false;
            }

            var indexText = text[(bracket + 1)..^1].Trim();
            if (!int.TryParse(indexText, out var index) || index < 1)
            {
                error = $"file address '{addressName}': array index must be a positive integer";
                return false;
            }

            elements = index;
            text = text[..bracket];
            hadArray = true;
        }

        // 文件地址带冒号（文件:元素）。文件数组（N7[3]）剥掉下标后只剩文件号，这类只在
        // 显式 dialect=file 时到达——自动形态猜测下「无冒号」会判给符号方言（符号标签也常用
        // 数组下标 MyArr[3]，两者形态无法可靠区分），所以文件数组要求 dialect 明确。
        string refReason = string.Empty;
        var valid = hadArray
            ? IsValidFileNumber(text, out refReason) || IsValidFileRef(text, out refReason)
            : IsValidFileRef(text, out refReason);
        if (!valid)
        {
            error = $"file address '{addressName}': {refReason}";
            return false;
        }

        target = new EipTarget
        {
            Dialect = EipDialect.File,
            Kind = EipKind.Tag,
            TagPath = text,
            Elements = elements,
        };
        return true;
    }

    /// <summary><c>[letter]number[:element[.member]]</c> —— 冒号段（文件:元素）必须有。</summary>
    private static bool IsValidFileRef(string text, out string reason)
    {
        reason = string.Empty;

        var colon = text.IndexOf(':');
        if (colon <= 0)
        {
            reason = "file address needs a ':' separating file and element (e.g. N7:0)";
            return false;
        }

        var head = text[..colon];          // [letter]number
        var tail = text[(colon + 1)..];    // element[.member]

        if (!IsValidFileNumber(head, out reason)) return false;
        if (tail.Length == 0)
        {
            reason = "file address needs an element number after ':'";
            return false;
        }

        var memberDot = tail.IndexOf('.');
        var elementText = memberDot >= 0 ? tail[..memberDot] : tail;
        var member = memberDot >= 0 ? tail[(memberDot + 1)..] : string.Empty;

        if (!int.TryParse(elementText, out var element) || element < 0)
        {
            reason = $"element number '{elementText}' is not a valid non-negative integer";
            return false;
        }

        if (memberDot >= 0 && member.Length == 0)
        {
            reason = "trailing '.' with no member name";
            return false;
        }

        return true;
    }

    /// <summary>文件号：可选的单字母前缀 + 至少一个数字，且整体不是纯数字缺失字母时的合法形态。</summary>
    private static bool IsValidFileNumber(string head, out string reason)
    {
        reason = string.Empty;
        if (head.Length == 0)
        {
            reason = "file number is empty";
            return false;
        }

        var start = 0;
        if (char.IsLetter(head[0]))
        {
            if (head.Length == 1)
            {
                reason = "file number has a letter but no digits (e.g. N7)";
                return false;
            }
            start = 1;
        }

        for (var i = start; i < head.Length; i++)
            if (!char.IsDigit(head[i]))
            {
                reason = $"file number '{head}' has a non-digit character";
                return false;
            }

        return true;
    }
}
