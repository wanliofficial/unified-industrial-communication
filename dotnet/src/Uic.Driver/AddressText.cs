using System.Globalization;

namespace Uic.Driver;

/// <summary>
/// 配置里 <c>addressName</c> 文本与驱动层 <see cref="PointAddress"/> 之间的双向转换。
///
/// 文本是**协议私有、不透明**的：引擎/配置只保证它非空，具体含义由拥有该协议的驱动解释。
/// 这里给出四种寻址形态的统一字面量，供迁移、CSV 导入与各驱动复用：
/// <list type="bullet">
/// <item>寄存器：<c>holding:10</c>、<c>db1:0</c>、<c>m:0.3</c>（<c>.位号</c>）、Modbus 参考号 <c>40001</c></item>
/// <item>文件记录：<c>file:1:0</c>（文件号:记录号[:记录内偏移]，偏移按校验恒为 0）</item>
/// <item>对象：<c>object:0:1:85</c>（对象类型:实例:属性[:数组索引[:写优先级]]）</item>
/// <item>符号：<c>symbol:ns=2;s=Demo.Temp</c>；MQTT 用 <c>topic#字段路径</c> 表达载荷字段</item>
/// </list>
///
/// 为什么不把这些字段留在配置模型里：area/offset/bit/fileId 是各协议私有的，
/// 把它们摊成公共字段等于「所有协议共用一套寻址」，加一个协议就要改上层、
/// 而且布尔位号在 Modbus（0..15）与 S7（0..7）的合法范围都不一样。
/// </summary>
public static class AddressText
{
    public const string RegisterSeparatorHint = "area:offset (e.g. holding:10, db1:0.3)";

    /// <summary>解析失败时抛驱动层的 address 类错误，调用方（驱动）直接按坏点位处理。</summary>
    public static PointAddress Parse(string? addressName, string protocol = "config")
    {
        if (!TryParse(addressName, out var address, out var error))
            throw DriverException.Address(protocol, "encode", error!);

        return address!;
    }

    public static bool TryParse(string? addressName, out PointAddress? address, out string? error)
    {
        address = null;
        error = null;

        var text = addressName?.Trim();
        if (string.IsNullOrEmpty(text))
        {
            error = "addressName is required";
            return false;
        }

        if (StartsWith(text, "file:"))
            return TryParseFile(text["file:".Length..], out address, out error);

        if (StartsWith(text, "object:"))
            return TryParseObject(text["object:".Length..], out address, out error);

        if (StartsWith(text, "symbol:"))
            return TryParseSymbol(text["symbol:".Length..], out address, out error);

        // MQTT 的 <topic>#<field>：没有 scheme 前缀时，出现 '#' 就按符号寻址的「主题#字段」拆。
        if (text.Contains('#') && TryParseSymbol(text, out address, out error))
            return true;

        return TryParseRegister(text, out address, out error);
    }

    /// <summary>把驱动层地址还原成配置文本。迁移旧结构化地址、CSV 导出都用它。</summary>
    public static string Format(PointAddress address) => address.Kind switch
    {
        PointAddressKind.Register =>
            $"{address.Area}:{address.Offset.ToString(CultureInfo.InvariantCulture)}" +
            (address.Bit >= 0 ? $".{address.Bit.ToString(CultureInfo.InvariantCulture)}" : ""),

        PointAddressKind.File =>
            $"file:{address.FileId.ToString(CultureInfo.InvariantCulture)}:" +
            $"{address.RecordId.ToString(CultureInfo.InvariantCulture)}" +
            (address.Offset != 0 ? $":{address.Offset.ToString(CultureInfo.InvariantCulture)}" : ""),

        PointAddressKind.Object =>
            $"object:{address.ObjectType}:{address.Instance.ToString(CultureInfo.InvariantCulture)}:" +
            $"{address.Property}" +
            (address.PropIndex >= 0
                ? $":{address.PropIndex.ToString(CultureInfo.InvariantCulture)}"
                : address.WritePriority > 0 ? ":" : "") +
            (address.WritePriority > 0
                ? $":{address.WritePriority.ToString(CultureInfo.InvariantCulture)}"
                : ""),

        PointAddressKind.Symbol => FormatSymbol(address),

        _ => throw new ArgumentOutOfRangeException(nameof(address), address.Kind, "unknown address kind"),
    };

    private static string FormatSymbol(PointAddress address)
    {
        var path = address.Path ?? string.Empty;

        // 旧配置把命名空间号单独放在 index 字段；收口到文本后折进 NodeId 文本，
        // 否则迁移会丢掉「默认 ns」这一位（i=85 在 ns=2 与 ns=0 下是不同节点）。
        if (address.Index > 0 &&
            !StartsWith(path, "ns=") && !StartsWith(path, "nsu=") && !StartsWith(path, "svr="))
        {
            path = $"ns={address.Index.ToString(CultureInfo.InvariantCulture)};{path}";
        }

        var text = $"symbol:{path}";
        if (!string.IsNullOrEmpty(address.Property)) text += $"#{address.Property}";
        return text;
    }

    private static bool TryParseRegister(string text, out PointAddress? address, out string? error)
    {
        address = null;
        error = null;

        var colon = text.IndexOf(':');
        if (colon < 0)
        {
            error = $"cannot parse '{text}'; expected {RegisterSeparatorHint} or a Modbus reference like 40001";
            return false;
        }

        var area = text[..colon].Trim();
        if (area.Length == 0)
        {
            error = $"missing area in '{text}'";
            return false;
        }

        var offsetText = text[(colon + 1)..].Trim();
        var bit = -1;

        var dot = offsetText.IndexOf('.');
        if (dot >= 0)
        {
            var bitText = offsetText[(dot + 1)..];
            offsetText = offsetText[..dot];

            // 位号与偏移同样只认显式十六进制：松下的现场写法是 R10.A，落到文本里是
            // R:10.0xA（或 Ah 后缀）；裸写 A 不猜，理由与偏移完全一致。
            if (!TryParseInteger(bitText, out bit) || bit > 15)
            {
                error = $"bit '{bitText}' in '{text}' must be 0..15 " +
                        "(decimal, 0x-hex, or h-suffixed hex)";
                return false;
            }
        }

        if (!TryParseInteger(offsetText, out var offset))
        {
            // 十六进制是三菱等协议的现场习惯（X1F、B0A），但「裸写 X1F」与十进制无法区分，
            // 所以只接受显式前缀/后缀；裸写会被这条消息点名该怎么写。
            error = $"offset '{offsetText}' in '{text}' must be a non-negative decimal integer, " +
                    $"0x-hex (0x1F), or h-suffixed hex (1Fh)";
            return false;
        }

        address = PointAddress.Register(area, offset, bit);
        return true;
    }

    /// <summary>
    /// 偏移与位号共用的三种写法：十进制、<c>0x</c> 前缀十六进制、<c>h</c>/<c>H</c> 后缀十六进制。
    ///
    /// 只认显式标记而不是「含 A-F 就当十六进制」：<c>X100</c> 在三菱工具里是十六进制
    /// 0x100（=256），但同一个字符串在通用寄存器模型里是十进制 100。靠字符猜进制会把
    /// 「换个协议就换个数值」变成静默行为，所以宁可拒绝裸写、要求 <c>X0x100</c>。
    /// </summary>
    private static bool TryParseInteger(string text, out int offset)
    {
        offset = 0;

        ReadOnlySpan<char> hex = default;
        if (text.StartsWith("0x", StringComparison.OrdinalIgnoreCase))
            hex = text.AsSpan(2);
        else if (text.Length > 1 && text[^1] is 'h' or 'H')
            hex = text.AsSpan(0, text.Length - 1);

        if (!hex.IsEmpty)
        {
            // 用 uint 接再挡一次：AllowHexSpecifier 对 32 位会按补码折成负数，
            // FFFFFFFF 必须被拒，而不是变成 -1 的「合法」偏移。
            if (!uint.TryParse(hex, NumberStyles.AllowHexSpecifier, CultureInfo.InvariantCulture, out var value) ||
                value > int.MaxValue)
                return false;

            offset = (int)value;
            return true;
        }

        return int.TryParse(text, NumberStyles.Integer, CultureInfo.InvariantCulture, out offset) && offset >= 0;
    }

    private static bool TryParseFile(string rest, out PointAddress? address, out string? error)
    {
        address = null;
        error = null;
        var parts = rest.Split(':');

        if (parts.Length is < 2 or > 3)
        {
            error = $"file address '{rest}' must be file:<fileId>:<recordId>[:<offset>]";
            return false;
        }

        if (!int.TryParse(parts[0], NumberStyles.Integer, CultureInfo.InvariantCulture, out var fileId) || fileId < 0 ||
            !int.TryParse(parts[1], NumberStyles.Integer, CultureInfo.InvariantCulture, out var recordId) || recordId < 0)
        {
            error = $"file address '{rest}' needs non-negative integer fileId and recordId";
            return false;
        }

        var offset = 0;
        if (parts.Length == 3 &&
            (!int.TryParse(parts[2], NumberStyles.Integer, CultureInfo.InvariantCulture, out offset) || offset < 0))
        {
            error = $"file address '{rest}' has an invalid record offset '{parts[2]}'";
            return false;
        }

        address = PointAddress.File(fileId, recordId, offset);
        return true;
    }

    private static bool TryParseObject(string rest, out PointAddress? address, out string? error)
    {
        address = null;
        error = null;
        var parts = rest.Split(':');

        if (parts.Length is < 3 or > 5)
        {
            error = $"object address '{rest}' must be " +
                    "object:<type>:<instance>:<property>[:<arrayIndex>[:<writePriority>]]";
            return false;
        }

        var objectType = parts[0].Trim();
        if (objectType.Length == 0)
        {
            error = $"object address '{rest}' has an empty object type";
            return false;
        }

        if (!int.TryParse(parts[1], NumberStyles.Integer, CultureInfo.InvariantCulture, out var instance) || instance < 0)
        {
            error = $"object address '{rest}' has an invalid instance '{parts[1]}'";
            return false;
        }

        var property = parts[2].Trim();
        if (property.Length == 0)
        {
            error = $"object address '{rest}' has an empty property";
            return false;
        }

        var propIndex = -1;
        if (parts.Length >= 4)
        {
            var indexText = parts[3].Trim();
            if (indexText.Length == 0)
            {
                // 索引留空只允许在「后面还有写优先级」时出现（object:0:1:85::8）。
                if (parts.Length < 5)
                {
                    error = $"object address '{rest}' has an empty array index; " +
                            "leave the segment out for the whole value, or write :<index>[:<priority>]";
                    return false;
                }
            }
            else if (!int.TryParse(indexText, NumberStyles.Integer, CultureInfo.InvariantCulture, out propIndex) ||
                     propIndex < 0)
            {
                error = $"object address '{rest}' has an invalid array index '{parts[3]}'";
                return false;
            }
        }

        var writePriority = 0;
        if (parts.Length == 5)
        {
            if (!int.TryParse(parts[4], NumberStyles.Integer, CultureInfo.InvariantCulture, out writePriority) ||
                writePriority is < 1 or > 16)
            {
                error = $"object address '{rest}' has an invalid write priority '{parts[4]}' (must be 1..16)";
                return false;
            }
        }

        address = PointAddress.Object(objectType, instance, property, propIndex, writePriority);
        return true;
    }

    private static bool TryParseSymbol(string rest, out PointAddress? address, out string? error)
    {
        address = null;
        error = null;

        // '#' 只在后面还有内容时才当「主题#字段」的分隔：MQTT 的 '#' 本身也是
        // 合法的多级通配符（plant/#），结尾的 '#' 必须原样留在主题里。
        var path = rest;
        string? property = null;
        var hash = rest.IndexOf('#');
        if (hash >= 0 && hash < rest.Length - 1)
        {
            path = rest[..hash];
            property = rest[(hash + 1)..];
        }

        path = path.Trim();
        if (path.Length == 0)
        {
            error = "symbol address has an empty path";
            return false;
        }

        address = PointAddress.Symbol(path, index: 0, property);
        return true;
    }

    private static bool StartsWith(string text, string prefix) =>
        text.StartsWith(prefix, StringComparison.OrdinalIgnoreCase);
}
