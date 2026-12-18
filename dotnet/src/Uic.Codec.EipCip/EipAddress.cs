using System.Globalization;

namespace Uic.Codec.EipCip;

/// <summary>CIP 地址的两套方言。两者最终产出同一个 <see cref="EipTarget"/>，编码器只认它。</summary>
public enum EipDialect
{
    /// <summary>ControlLogix / CompactLogix：符号标签（<c>Motor1.Run</c>、<c>Speed</c>）。</summary>
    Symbolic,

    /// <summary>PLC-5 / SLC 500：文件地址（<c>N7:0</c>、<c>F8:1</c>、<c>T4:2.ACC</c>）。</summary>
    File,
}

/// <summary>
/// 目标种类：控制器标签（走 Tag Server 服务）或标准对象属性（走 GetAttributes）。
/// </summary>
public enum EipKind
{
    Tag,
    Object,
}

/// <summary>
/// 方言无关的 CIP 寻址目标。两方言的解析器都产出它，编码器从它组 CIP 路径与服务参数——
/// 这样「方言差异」被隔离在解析层，封装与报文路由只需面对一种模型。
/// </summary>
public sealed record EipTarget
{
    public required EipDialect Dialect { get; init; }
    public required EipKind Kind { get; init; }

    /// <summary>Tag 模式下的符号/文件标签名（<see cref="Kind"/> = <see cref="EipKind.Tag"/>）。</summary>
    public string? TagPath { get; init; }

    /// <summary>Object 模式下的逻辑段（Class/Instance/Attribute）。</summary>
    public int Class { get; init; }
    public int Instance { get; init; }
    public int Attribute { get; init; }

    /// <summary>元素数（数组）。1 表示标量。</summary>
    public int Elements { get; init; } = 1;
}

/// <summary>
/// 把 <c>addressName</c> 解析成 <see cref="EipTarget"/>。方言实现各自的语法，
/// 但都遵守同一个契约：成功填出目标，失败返回 false 并给出可定位的错误文本。
/// </summary>
public interface IEipAddressParser
{
    EipDialect Dialect { get; }

    bool TryParse(string? addressName, out EipTarget target, out string error);
}

/// <summary>
/// 方言识别与派发。
///
/// 识别顺序：设备标签 <c>dialect</c>（<c>symbolic</c>/<c>file</c>）优先；缺省时按
/// <c>addressName</c> 形态猜测——形如 <c>N7:0</c>（字母数字文件区 + 冒号 + 元素号）判为
/// File，否则判为 Symbolic。
///
/// 为什么把「识别」与「解析」分开：编码器和驱动只需要一个 <see cref="EipTarget"/>，
/// 不该关心这是符号标签还是文件地址；方言差异全部收敛到解析器内部。
/// </summary>
public static class EipAddress
{
    private static readonly IEipAddressParser[] Parsers =
    {
        new EipSymbolicParser(),
        new EipFileParser(),
        new OmronCipAddress(),
    };

    /// <summary>
    /// 解析 <paramref name="addressName"/>。<paramref name="labelDialect"/> 是设备标签
    /// <c>dialect</c> 的值（<c>symbolic</c>/<c>file</c>/<c>auto</c>/空）；为 null 或 <c>auto</c>
    /// 时按形态猜测。
    /// </summary>
    public static bool TryParse(
        string? labelDialect, string? addressName, out EipTarget target, out string error)
    {
        target = null!;
        error = string.Empty;
        if (string.IsNullOrWhiteSpace(addressName))
        {
            error = "addressName is empty; expected a tag (e.g. Motor1.Run), a file address (e.g. N7:0) " +
                    "or an object attribute (e.g. object:1:1:3)";
            return false;
        }

        var text = addressName.Trim();

        // 对象寻址是显式前缀，与方言无关：不先拦下的话，「object:1:1:3」里的冒号会
        // 被自动形态猜测判给文件方言，得到一个「文件号 object:1」的荒谬结果。
        if (text.StartsWith(ObjectPrefix, StringComparison.OrdinalIgnoreCase))
            return TryParseObject(text, out target, out error);

        var parser = SelectParser(labelDialect, addressName);
        return parser.TryParse(addressName, out target, out error);
    }

    private const string ObjectPrefix = "object:";

    /// <summary>
    /// 解析 <c>object:&lt;class&gt;:&lt;instance&gt;[:&lt;attribute&gt;]</c>。
    ///
    /// 三类 ID 都是十进制、必须为正：CIP 的逻辑段从 1 开始，0 在 <see cref="CipPath.Logical"/>
    /// 里表示「没有这一段」，写成 0 会静默丢掉一个段，报文就指到别的对象上去了。
    /// </summary>
    private static bool TryParseObject(string text, out EipTarget target, out string error)
    {
        target = null!;
        error = string.Empty;

        var body = text[ObjectPrefix.Length..];
        var parts = body.Split(':');
        if (parts.Length is not (2 or 3))
        {
            error = $"object address '{text}' must be object:<class>:<instance>[:<attribute>] (decimal ids)";
            return false;
        }

        var ids = new int[parts.Length];
        for (var i = 0; i < parts.Length; i++)
        {
            if (!int.TryParse(parts[i].Trim(), NumberStyles.None, CultureInfo.InvariantCulture, out var id) || id <= 0)
            {
                error = $"object address '{text}': '{parts[i]}' is not a positive decimal id";
                return false;
            }
            ids[i] = id;
        }

        target = new EipTarget
        {
            Dialect = EipDialect.Symbolic,
            Kind = EipKind.Object,
            Class = ids[0],
            Instance = ids[1],
            Attribute = parts.Length == 3 ? ids[2] : 0,
            Elements = 1,
        };
        return true;
    }

    private static IEipAddressParser SelectParser(string? labelDialect, string addressName)
    {
        var hint = labelDialect?.Trim().ToLowerInvariant();
        if (hint == "symbolic") return Parsers[0];
        if (hint == "file") return Parsers[1];
        if (hint == "omron") return Parsers[2];

        // auto / 未知 / 缺省：形态猜测。文件地址一定带冒号（N7:0 / T4:2.ACC），
        // 符号标签不含冒号（Motor1.Run 的点号不是冒号）。
        return addressName.Contains(':') ? Parsers[1] : Parsers[0];
    }
}
