namespace Uic.Codec.Mitsubishi;

/// <summary>
/// 一个软元件的寻址属性：名字、字节代码、是位设备还是字设备。
///
/// 位/字的区别决定走位子命令还是字子命令：位设备（M/X/Y/B…）一次一个 bit，
/// 回包按 2 bit/字节打包；字设备（D/W/ZR…）一次一个或多个 16 位字。
/// 把这张表集中在这里，是为了「未知软元件名」能给出确定的拒绝点，
/// 而不是让驱动拿一个错代码发到线上、等 PLC 回一个看不懂的端码。
/// </summary>
public readonly record struct McDeviceInfo(string Name, byte Code, bool IsBit)
{
    public override string ToString() => $"{Name}=0x{Code:02X}";
}

/// <summary>
/// 软元件名 ↔ 代码 + 位/字。覆盖三菱 Q/L 系列最常见的集合；未列出的名字在组帧前
/// 被拒，不静默降级成某个字区（那会把「设备名打错」伪装成「读到一堆 0」）。
/// </summary>
public static class McAddress
{
    // 字软元件：一次读/写 1..N 个 16 位字。
    private static readonly McDeviceInfo[] WordDevices =
    {
        new("D", 0xA8, false),   // 数据寄存器
        new("W", 0xB4, false),   // 链接寄存器
        new("R", 0xAF, false),   // 文件寄存器
        new("ZR", 0xB0, false),  // 文件寄存器（扩展）
        new("Z", 0xCC, false),   // 变址寄存器
        new("TN", 0xC2, false),  // 定时器当前值
        new("CN", 0xC5, false),  // 计数器当前值
        new("SD", 0xA9, false),  // 特殊寄存器
        new("SW", 0xB5, false),  // 特殊链接寄存器
    };

    // 位软元件：一次读/写 1..N 个 bit。
    private static readonly McDeviceInfo[] BitDevices =
    {
        new("M", 0x90, true),    // 内部继电器
        new("X", 0x9C, true),    // 输入继电器
        new("Y", 0x9D, true),    // 输出继电器
        new("L", 0x92, true),    // 锁存继电器
        new("B", 0xA0, true),    // 链接继电器
        new("F", 0x93, true),    // 报警器
        new("V", 0x94, true),    // 边缘继电器
        new("S", 0x98, true),    // 步进继电器
        new("SM", 0x91, true),   // 特殊继电器
        new("SB", 0xA1, true),   // 特殊链接继电器
        new("DX", 0xA2, true),   // 直接输入
        new("DY", 0xA3, true),   // 直接输出
        new("TS", 0xC1, true),   // 定时器触点
        new("CS", 0xC4, true),   // 计数器触点
    };

    /// <summary>支持的软元件名（诊断与错误信息用），按名字排序。</summary>
    public static IReadOnlyList<string> SupportedDeviceNames =>
        WordDevices.Concat(BitDevices).Select(d => d.Name).OrderBy(n => n, StringComparer.Ordinal).ToArray();

    /// <summary>
    /// 解析软元件名（大小写不敏感）。未知名返回 false，调用方据此报 address 错并
    /// 列出支持集合。
    /// </summary>
    public static bool TryResolve(string? area, out McDeviceInfo device)
    {
        device = default;
        if (string.IsNullOrWhiteSpace(area)) return false;

        var name = area.Trim().ToUpperInvariant();
        foreach (var candidate in WordDevices)
            if (candidate.Name == name) { device = candidate; return true; }
        foreach (var candidate in BitDevices)
            if (candidate.Name == name) { device = candidate; return true; }

        return false;
    }
}
