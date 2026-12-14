namespace Uic.Codec.Mitsubishi;

/// <summary>
/// A 兼容 1E 的软元件表。**码是 2 字节 ASCII**（手册 p.398）：<c>D</c> = <c>4420H</c>
/// 在线上是 <c>20 44</c>，也就是字符 <c>' '</c> 后跟 <c>'D'</c>——这就是为什么它不能
/// 塞进 3E 的 1 字节码字段。
///
/// 表只收 1E 真有的区：1E 是 A 系列世代，没有 <c>ZR</c>/<c>SD</c>/<c>SM</c>/<c>SW</c>/
/// <c>Z</c>/<c>V</c>/<c>DX</c>/<c>DY</c>/<c>SB</c>。手册对特殊继电器/寄存器的说法是
/// 「按 M9000–M9255 / D9000–D9255 访问」，所以也不额外造 <c>SM</c>/<c>SD</c> 名字——
/// 写 <c>M:9000</c> / <c>D:9000</c> 就是手册的说法。
///
/// <c>L</c>/<c>S</c> 直接指向 <c>M</c> 的码：手册明确「L100 请按 M100 指定」（p.399）。
/// 它们留在表里是因为现场点表会写 <c>L100</c>；驱动不替现场改名，也不发明第三个码。
/// </summary>
public static class Mc1eProfiles
{
    /// <summary>三菱 A 兼容 1E。位区按绝对位号（M10 就是第 10 个继电器）。</summary>
    public static McProfile Melsec { get; } = new(
        "mitsubishi-1e", McBitAddressing.Absolute, "D",
        new[]
        {
            // 字软元件：一次读/写 1..N 个 16 位字。
            new McDeviceInfo("D", 0x4420, false),   // 数据寄存器
            new McDeviceInfo("W", 0x5720, false),   // 链接寄存器
            new McDeviceInfo("R", 0x5220, false),   // 文件寄存器
            new McDeviceInfo("TN", 0x544E, false),  // 定时器当前值
            new McDeviceInfo("CN", 0x434E, false),  // 计数器当前值
            // 位软元件：一次读/写 1..N 个 bit。
            new McDeviceInfo("X", 0x5820, true),    // 输入继电器
            new McDeviceInfo("Y", 0x5920, true),    // 输出继电器
            new McDeviceInfo("M", 0x4D20, true),    // 内部继电器
            new McDeviceInfo("L", 0x4D20, true),    // 锁存继电器（手册：按 M 指定）
            new McDeviceInfo("S", 0x4D20, true),    // 步进继电器（手册：按 M 指定）
            new McDeviceInfo("F", 0x4620, true),    // 报警器
            new McDeviceInfo("B", 0x4220, true),    // 链接继电器
            new McDeviceInfo("TS", 0x5453, true),   // 定时器触点
            new McDeviceInfo("TC", 0x5443, true),   // 定时器线圈
            new McDeviceInfo("CS", 0x4353, true),   // 计数器触点
            new McDeviceInfo("CC", 0x4343, true),   // 计数器线圈
        });
}
