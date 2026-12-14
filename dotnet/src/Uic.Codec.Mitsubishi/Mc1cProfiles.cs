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
}

/// <summary>
/// 一个 1C 软元件的编号口径：基数、编号位数、合法区间。
///
/// 为什么不做进 <see cref="McDeviceInfo"/>：3E/1E 的软元件号是**二进制字段**，没有
/// 「基数」这个概念；1C 的编号是 4 位（定时器/计数器 3 位）ASCII 文本，基数和范围
/// 都是 1C 独有的。混进共用结构会让 3E/1E 也背上一个恒为十进制、恒无上限的字段。
///
/// 特殊继电器/寄存器（<c>M9000–9255</c>、<c>D9000–9255</c>，p.350）用**第二段区间**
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

    /// <summary>错误消息里的合法区间（十六进制软元件按十六进制给出，与手册一致）。</summary>
    public string Describe()
    {
        var main = $"{(Min == 0 ? "0" : Format(Min))}..{Format(Max)}";
        return SpecialMin < 0 ? main : $"{main} or {Format(SpecialMin)}..{Format(SpecialMax)}";
    }

    private string Format(int number) =>
        Base == McNumberBase.Hexadecimal
            ? $"0x{number:X4}"
            : number.ToString(System.Globalization.CultureInfo.InvariantCulture);
}

/// <summary>
/// 三菱 1C（ACPU 通用命令）的软元件表。软元件码是 **ASCII 字符值**：
/// 单字符码（<c>D</c> = <c>44H</c>）占 1 字符，定时器/计数器（<c>TN</c> = <c>54 4E</c>）
/// 占 2 字符、编号位数也短一位（p.351）。
///
/// 编号区间逐条对照 p.352「Accessible device range」的 ACPU 通用命令列；
/// 表里没有的区域一律拒绝，不猜、不降级。
/// </summary>
public static class Mc1cProfiles
{
    private static readonly Dictionary<string, Mc1cNumber> Numbers = new(StringComparer.Ordinal)
    {
        // 十六进制编号：X/Y/B/W（p.352 Representation = Hexadecimal）。
        ["X"] = new(McNumberBase.Hexadecimal, 4, 0, 0x7FF),
        ["Y"] = new(McNumberBase.Hexadecimal, 4, 0, 0x7FF),
        ["B"] = new(McNumberBase.Hexadecimal, 4, 0, 0x3FF),
        ["W"] = new(McNumberBase.Hexadecimal, 4, 0, 0x3FF),

        // 十进制编号。
        ["M"] = new(McNumberBase.Decimal, 4, 0, 2047, SpecialMin: 9000, SpecialMax: 9255),
        ["L"] = new(McNumberBase.Decimal, 4, 0, 2047),
        ["S"] = new(McNumberBase.Decimal, 4, 0, 2047),
        ["F"] = new(McNumberBase.Decimal, 4, 0, 255),
        ["D"] = new(McNumberBase.Decimal, 4, 0, 1023, SpecialMin: 9000, SpecialMax: 9255),
        ["R"] = new(McNumberBase.Decimal, 4, 0, 8191),

        // 定时器/计数器：编号 3 位（p.351）。
        ["TS"] = new(McNumberBase.Decimal, 3, 0, 255),
        ["TC"] = new(McNumberBase.Decimal, 3, 0, 255),
        ["TN"] = new(McNumberBase.Decimal, 3, 0, 255),
        ["CS"] = new(McNumberBase.Decimal, 3, 0, 255),
        ["CC"] = new(McNumberBase.Decimal, 3, 0, 255),
        ["CN"] = new(McNumberBase.Decimal, 3, 0, 255),
    };

    /// <summary>
    /// ACPU 通用命令的软元件表。码是 ASCII：<c>X</c>=<c>0x58</c>、<c>TN</c>=<c>0x544E</c>。
    /// 探活设备是 <c>D</c>（字设备，读 1 个字即确认整条路径）。
    /// </summary>
    public static McProfile Melsec { get; } = new(
        "mitsubishi", McBitAddressing.Absolute, "D",
        new[]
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
        });

    /// <summary>软元件名 → 编号口径。未知名返回 false（调用方据此报 address 错）。</summary>
    public static bool TryGetNumber(string? area, out Mc1cNumber number)
    {
        number = default;
        if (string.IsNullOrWhiteSpace(area)) return false;
        return Numbers.TryGetValue(area.Trim().ToUpperInvariant(), out number);
    }

    /// <summary>支持的软元件名，按序数排序（错误消息用）。</summary>
    public static IReadOnlyList<string> SupportedDeviceNames { get; } =
        Numbers.Keys.OrderBy(n => n, StringComparer.Ordinal).ToArray();
}
