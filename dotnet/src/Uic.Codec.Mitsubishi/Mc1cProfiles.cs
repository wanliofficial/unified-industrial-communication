using System.Globalization;
using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>软元件编号的表示基数（p.352 的 Representation 列）。</summary>
public enum McNumberBase
{
    /// <summary>十进制：<c>M2047</c> 就是 2047。</summary>
    Decimal = 0,

    /// <summary>
    /// 十六进制：<c>X10</c> 就是 <c>X0010H</c> = 16，**不是**十进制 10。
    /// 现场按 GX Works 的写法填 <c>X10</c>，按十进制解析会读到 X16 去。
    /// </summary>
    Hexadecimal = 1,

    /// <summary>
    /// 八进制：<c>X10</c> 是第十个八进制数 = 8，**不是** 10。汇川的 <c>X/Y</c> 按此编号
    /// （19010209 C08 §3.10：「输入继电器、输出继电器的软元件编号以 8 进制数值进行分配」），
    /// 所以 <c>X8</c>/<c>X9</c> 不是合法地址——三菱的十六进制表里它们却是。
    /// </summary>
    Octal = 2,
}

/// <summary>
/// 一个 1C 软元件的编号口径：基数、编号位数、合法区间。
///
/// 为什么不做进 <see cref="McDeviceInfo"/>：3E/1E 的软元件号是**二进制字段**，没有
/// 「基数」这个概念；1C 的编号是 4 位（定时器/计数器 3 位）ASCII 文本，基数和范围
/// 都是 1C 独有的。混进共用结构会让 3E/1E 也背上一个恒为十进制、恒无上限的字段。
///
/// 特殊继电器/寄存器（三菱 <c>M9000–9255</c>、汇川 <c>M8000–8511</c>）用**第二段区间**
/// 表达：它们是同一个软元件名的另一段编号，不是新软元件名。
/// </summary>
public readonly record struct Mc1cNumber(
    McNumberBase Base,
    int Digits,
    int Min,
    int Max,
    int SpecialMin = -1,
    int SpecialMax = -1)
{
    public bool Contains(int number) =>
        (number >= Min && number <= Max) ||
        (SpecialMin >= 0 && number >= SpecialMin && number <= SpecialMax);

    /// <summary>错误消息里的合法区间（非十进制软元件按本基数给出，与手册一致）。</summary>
    public string Describe()
    {
        var main = $"{(Min == 0 ? "0" : Format(Min))}..{Format(Max)}";
        return SpecialMin < 0 ? main : $"{main} or {Format(SpecialMin)}..{Format(SpecialMax)}";
    }

    /// <summary>手写区间用的基数名（错误消息用）。</summary>
    public string BaseName => Base switch
    {
        McNumberBase.Hexadecimal => "hexadecimal",
        McNumberBase.Octal => "octal",
        _ => "decimal",
    };

    /// <summary>
    /// 编号 → 线上文本：按基数写、补零到 <see cref="Digits"/> 位。
    /// 八进制是**原样回写**——<c>X:10</c> 解析成 8、组帧再写回 <c>0010</c>，用户看到的
    /// 就是发出去的，不会出现「填 X10、发的却是 X0008」。
    /// </summary>
    public string Format(int number) => Base switch
    {
        McNumberBase.Hexadecimal => number.ToString("X" + Digits, CultureInfo.InvariantCulture),
        McNumberBase.Octal => Convert.ToString(number, 8).PadLeft(Digits, '0'),
        _ => number.ToString("D" + Digits, CultureInfo.InvariantCulture),
    };

    /// <summary>线上文本 → 编号（不校验区间，区间由 <see cref="Contains"/> 判）。</summary>
    public bool TryParse(ReadOnlySpan<char> text, out int value)
    {
        value = 0;
        if (text.IsEmpty) return false;

        if (Base == McNumberBase.Octal)
        {
            foreach (var c in text)
            {
                // 8/9 不是八进制数字：汇川手册原话「在 8 进制数中，不存在［8，9］」。
                if (c is < '0' or > '7') return false;
                value = value * 8 + (c - '0');
                if (value > 0xFFFF) return false;
            }

            return true;
        }

        var style = Base == McNumberBase.Hexadecimal
            ? NumberStyles.AllowHexSpecifier
            : NumberStyles.None;

        return int.TryParse(text, style, CultureInfo.InvariantCulture, out value);
    }
}

/// <summary>
/// 一家厂商的 1C 软元件表：共用 <see cref="McProfile"/>（软元件名与线上码）+ 本表的编号口径
/// + 协议名 + 站号上限 + 缺省消息封装格式。
///
/// 为什么要单独一层而不是把编号塞进 <see cref="McProfile"/>：同一个名字在不同厂商下基数
/// 不同（三菱 <c>X</c> 是十六进制、汇川 <c>X</c> 是八进制），一张全局「名字 → 编号」的
/// 字典装不下两家。表对象把「哪家」「编号怎么算」「站号能到几」绑在一起，codec 与地址
/// 解析只面对它。
/// </summary>
public sealed class Mc1cDeviceTable
{
    private readonly Dictionary<string, Mc1cNumber> _numbers;

    public Mc1cDeviceTable(
        McProfile profile,
        string protocol,
        int maxStation,
        Mc1cFormat defaultFormat,
        IEnumerable<KeyValuePair<string, Mc1cNumber>> numbers)
    {
        Profile = profile;
        Protocol = protocol;
        MaxStation = maxStation;
        DefaultFormat = defaultFormat;

        _numbers = new Dictionary<string, Mc1cNumber>(StringComparer.Ordinal);
        foreach (var (name, number) in numbers)
            _numbers[name.ToUpperInvariant()] = number;

        // 表必须与软元件表一一对应：少一项会在组帧时抛 Internal（现场表现为「某区读不了」），
        // 多一项则是抄错了码。这里在静态构造期就把两边的键对齐。
        foreach (var name in _numbers.Keys)
            if (!profile.TryResolve(name, out _))
                throw new InvalidOperationException(
                    $"{profile.Name}: 1C number format for '{name}' has no device code");

        foreach (var name in profile.SupportedDeviceNames)
            if (!_numbers.ContainsKey(name))
                throw new InvalidOperationException(
                    $"{profile.Name}: device '{name}' has no 1C number format");

        SupportedDeviceNames = _numbers.Keys.OrderBy(n => n, StringComparer.Ordinal).ToArray();
    }

    /// <summary>软元件名与线上码（与 3E/1E 共用同一份表类型）。</summary>
    public McProfile Profile { get; }

    /// <summary>本表的协议名（错误消息与分帧层用）。</summary>
    public string Protocol { get; }

    /// <summary>站号上限：三菱 1C 是 <c>1F</c>（p.352），汇川是 <c>0F</c>（§5.6 b）。</summary>
    public int MaxStation { get; }

    /// <summary>缺省消息封装格式：三菱缺省格式 1，汇川缺省格式 4（现场 HMI 常用）。</summary>
    public Mc1cFormat DefaultFormat { get; }

    /// <summary>
    /// `pcNo` 是固定的字面量而不是「目标站」时的取值：汇川/FX 系固定 <c>FF</c>
    /// （§5.6 c：「A 系列用，FX 系列固定为 FF」）；为 <c>null</c> 时按三菱 1C 的
    /// 站选择规则（<c>FF</c> 本站、<c>01</c>–<c>78</c> 其它站、<c>7D</c>/<c>7E</c> 控制站）。
    /// </summary>
    public int? FixedPc { get; init; }

    /// <summary>支持的软元件名（错误消息用），按序数排序。</summary>
    public IReadOnlyList<string> SupportedDeviceNames { get; }

    public bool TryResolve(string? name, out McDeviceInfo device) => Profile.TryResolve(name, out device);

    /// <summary>软元件名 → 编号口径。未知名返回 false（调用方据此报 address 错）。</summary>
    public bool TryGetNumber(string? area, out Mc1cNumber number)
    {
        number = default;
        if (string.IsNullOrWhiteSpace(area)) return false;
        return _numbers.TryGetValue(area.Trim().ToUpperInvariant(), out number);
    }
}

/// <summary>
/// 1C（计算机链接）的软元件表。软元件码是 **ASCII 字符值**：
/// 单字符码（<c>D</c> = <c>44H</c>）占 1 字符，定时器/计数器（<c>TN</c> = <c>54 4E</c>）
/// 占 2 字符、编号位数也短一位。
///
/// 两家共用同一套帧：三菱 ACPU 通用命令（SH-080008-AB p.351–352），
/// 汇川 H1U/H2U/H3U 计算机链接（19010209 C08 §5.6 / §3.10）。
/// </summary>
public static class Mc1cProfiles
{
    /// <summary>
    /// 三菱 ACPU 通用命令的软元件表。编号区间逐条对照 SH-080008-AB p.352
    /// 「Accessible device range」的 ACPU 通用命令列；表里没有的区域一律拒绝。
    /// </summary>
    public static Mc1cDeviceTable Melsec { get; } = new(
        new McProfile("mitsubishi", McBitAddressing.Absolute, "D", new[]
        {
            // 字软元件。
            new McDeviceInfo("TN", 0x544E, false), // 定时器当前值
            new McDeviceInfo("CN", 0x434E, false), // 计数器当前值
            new McDeviceInfo("D", 0x44, false),    // 数据寄存器
            new McDeviceInfo("W", 0x57, false),    // 链接寄存器
            new McDeviceInfo("R", 0x52, false),    // 文件寄存器
            // 位软元件。
            new McDeviceInfo("X", 0x58, true),     // 输入继电器
            new McDeviceInfo("Y", 0x59, true),     // 输出继电器
            new McDeviceInfo("M", 0x4D, true),     // 内部继电器
            new McDeviceInfo("L", 0x4C, true),     // 锁存继电器
            new McDeviceInfo("S", 0x53, true),     // 步进继电器
            new McDeviceInfo("F", 0x46, true),     // 报警器
            new McDeviceInfo("B", 0x42, true),     // 链接继电器
            new McDeviceInfo("TS", 0x5453, true),  // 定时器触点
            new McDeviceInfo("TC", 0x5443, true),  // 定时器线圈
            new McDeviceInfo("CS", 0x4353, true),  // 计数器触点
            new McDeviceInfo("CC", 0x4343, true),  // 计数器线圈
        }),
        McProtocols.Mitsubishi1c,
        maxStation: 0x1F,
        Mc1cFormat.Format1,
        Numbers(
            // 十六进制编号：X/Y/B/W（p.352 Representation = Hexadecimal）。
            ("X", new(McNumberBase.Hexadecimal, 4, 0, 0x7FF)),
            ("Y", new(McNumberBase.Hexadecimal, 4, 0, 0x7FF)),
            ("B", new(McNumberBase.Hexadecimal, 4, 0, 0x3FF)),
            ("W", new(McNumberBase.Hexadecimal, 4, 0, 0x3FF)),
            // 十进制编号。
            ("M", new(McNumberBase.Decimal, 4, 0, 2047, SpecialMin: 9000, SpecialMax: 9255)),
            ("L", new(McNumberBase.Decimal, 4, 0, 2047)),
            ("S", new(McNumberBase.Decimal, 4, 0, 2047)),
            ("F", new(McNumberBase.Decimal, 4, 0, 255)),
            ("D", new(McNumberBase.Decimal, 4, 0, 1023, SpecialMin: 9000, SpecialMax: 9255)),
            ("R", new(McNumberBase.Decimal, 4, 0, 8191)),
            // 定时器/计数器：编号 3 位（p.351）。
            ("TS", new(McNumberBase.Decimal, 3, 0, 255)),
            ("TC", new(McNumberBase.Decimal, 3, 0, 255)),
            ("TN", new(McNumberBase.Decimal, 3, 0, 255)),
            ("CS", new(McNumberBase.Decimal, 3, 0, 255)),
            ("CC", new(McNumberBase.Decimal, 3, 0, 255)),
            ("CN", new(McNumberBase.Decimal, 3, 0, 255))));

    /// <summary>
    /// 汇川小型 PLC（H1U / H2U / H3U）的计算机链接表。依据 19010209 C08：
    /// <list type="bullet">
    /// <item>位区 <c>X,Y,M,S,T,C</c>、字区 <c>D,TN,CN</c>（§5.6 d 的命令表）；</item>
    /// <item><c>X/Y</c> 八进制、<c>X0</c>–<c>X377</c> 共 256 点（§3.10）；</item>
    /// <item>定时器/计数器的**位**用裸字母 <c>T</c>/<c>C</c>（4 位编号），**字**用
    /// <c>TN</c>/<c>CN</c>（3 位编号）——WT 例子直接写 <c>CN100</c>；</item>
    /// <item>区间取 H3U（各档最大）：H1U/H2U 更小，比 H3U 还大的点由 PLC 侧 NAK 兜底。</item>
    /// </list>
    /// <c>SM/SD/R/V/Z</c> 不在 §5.6 的软元件清单里，明确不做。
    /// </summary>
    public static Mc1cDeviceTable Inovance { get; } = new(
        new McProfile("inovance", McBitAddressing.Absolute, "D", new[]
        {
            // 字软元件。
            new McDeviceInfo("D", 0x44, false),    // 数据寄存器
            new McDeviceInfo("TN", 0x544E, false), // 定时器当前值
            new McDeviceInfo("CN", 0x434E, false), // 计数器当前值
            // 位软元件。
            new McDeviceInfo("X", 0x58, true),     // 输入继电器（八进制）
            new McDeviceInfo("Y", 0x59, true),     // 输出继电器（八进制）
            new McDeviceInfo("M", 0x4D, true),     // 辅助继电器
            new McDeviceInfo("S", 0x53, true),     // 状态继电器
            new McDeviceInfo("T", 0x54, true),     // 定时器触点
            new McDeviceInfo("C", 0x43, true),     // 计数器触点
        }),
        McProtocols.InovanceComputerLink,
        maxStation: 0x0F,
        Mc1cFormat.Format4,
        Numbers(
            // 八进制编号：X0..X377（= 255）。
            ("X", new(McNumberBase.Octal, 4, 0, 0xFF)),
            ("Y", new(McNumberBase.Octal, 4, 0, 0xFF)),
            // 十进制编号。
            ("M", new(McNumberBase.Decimal, 4, 0, 7679, SpecialMin: 8000, SpecialMax: 8511)),
            ("S", new(McNumberBase.Decimal, 4, 0, 4095)),
            ("T", new(McNumberBase.Decimal, 4, 0, 511)),
            ("C", new(McNumberBase.Decimal, 4, 0, 255)),
            ("D", new(McNumberBase.Decimal, 4, 0, 8511)),
            // 定时器/计数器当前值：2 字符码 + 3 位编号。
            ("TN", new(McNumberBase.Decimal, 3, 0, 511)),
            ("CN", new(McNumberBase.Decimal, 3, 0, 255))))
    {
        // FX 系（汇川同源）的 PC 号是固定字面量，不是目标站地址。
        FixedPc = 0xFF,
    };

    /// <summary>软元件表 → 1C 表。不是 1C 表（3E/1E/4E 的表）时拒绝，不猜。</summary>
    public static Mc1cDeviceTable For(McProfile? profile)
    {
        if (profile is null) return Melsec;
        if (ReferenceEquals(profile, Melsec.Profile)) return Melsec;
        if (ReferenceEquals(profile, Inovance.Profile)) return Inovance;

        throw new DriverException(ErrorKind.Unsupported, profile.Name, "open",
            $"{profile.Name} has no computer link 1C device table; " +
            $"supported: {Melsec.Profile.Name}, {Inovance.Profile.Name}");
    }

    private static KeyValuePair<string, Mc1cNumber>[] Numbers(
        params (string Name, Mc1cNumber Number)[] entries)
        => entries.Select(e => new KeyValuePair<string, Mc1cNumber>(e.Name, e.Number)).ToArray();
}
