using Uic.Driver;

namespace Uic.Codec.Mitsubishi;

/// <summary>
/// 位软元件的地址口径。同为 MC 3E，各家的「位号」含义并不相同：
/// 三菱/基恩士的位区直接按**绝对位号**寻址（M10 就是第 10 个继电器），
/// 松下的位区按「**字号 . 位号**」书写（R10.A 是第 10 个字的第 A 位，
/// 线上是 10*16+10 = 170）。把这条差异放在 profile 上，驱动只折一次。
/// </summary>
public enum McBitAddressing
{
    /// <summary>位区按绝对位号：<c>addressName</c> 的数字就是线上起点。</summary>
    Absolute = 0,

    /// <summary>位区按「字号.位号」：线上起点 = 字号 × 16 + 位号。</summary>
    WordBit = 1,
}

/// <summary>
/// 一个厂商的 MC 软元件表 + 位寻址口径。
///
/// 为什么要有 profile：三菱、基恩士、松下的 3E 帧、命令、端码完全一致，
/// 只有「软元件叫什么、位号怎么算」不同。把表做成数据而不是在解析器里
/// 写 <c>if (vendor == ...)</c>，新增一家只加一张表；名字打错时也能按
/// **该厂商的**支持集合报错，而不是拿三菱的全集去误导现场。
///
/// 表里没有的区域一律拒绝：不猜、不降级成某个字区——那会把「名字写错」
/// 伪装成「读到一堆 0」，是最难查的一类现场故障。
/// </summary>
public sealed class McProfile
{
    private readonly Dictionary<string, McDeviceInfo> _devices;

    public McProfile(
        string name, McBitAddressing bitAddressing, string probeDevice, IEnumerable<McDeviceInfo> devices)
    {
        Name = name;
        BitAddressing = bitAddressing;

        _devices = new Dictionary<string, McDeviceInfo>(StringComparer.Ordinal);
        foreach (var device in devices)
        {
            var key = device.Name.ToUpperInvariant();
            if (!_devices.TryAdd(key, device with { Name = key }))
                throw new InvalidOperationException($"{name}: duplicate MC device '{key}'");
        }

        SupportedDeviceNames = _devices.Keys.OrderBy(n => n, StringComparer.Ordinal).ToArray();

        if (!TryResolve(probeDevice, out var probe) || probe.IsBit)
            throw new InvalidOperationException($"{name}: probe device '{probeDevice}' must be a word device");
        ProbeDevice = probe;
    }

    /// <summary>厂商名（<c>mitsubishi</c> / <c>keyence</c> / <c>panasonic</c>），只用于诊断与消息。</summary>
    public string Name { get; }

    public McBitAddressing BitAddressing { get; }

    /// <summary>探活用的字软元件：三菱/基恩士 <c>D</c>，松下 <c>DT</c>。</summary>
    public McDeviceInfo ProbeDevice { get; }

    /// <summary>支持的软元件名，按序数排序（错误消息用）。</summary>
    public IReadOnlyList<string> SupportedDeviceNames { get; }

    /// <summary>解析软元件名（大小写不敏感）。未知名返回 false，调用方据此报 address 错。</summary>
    public bool TryResolve(string? area, out McDeviceInfo device)
    {
        device = default;
        if (string.IsNullOrWhiteSpace(area)) return false;
        return _devices.TryGetValue(area.Trim().ToUpperInvariant(), out device);
    }

    /// <summary>
    /// 位软元件的线上起点。绝对位口径直接用位号；字号.位号口径折算成
    /// <c>字号×16 + 位号</c>。越界（3 字节线上字段）在这里就拒绝。
    /// </summary>
    public int BitIndex(int wordOffset, int bit)
    {
        if (wordOffset < 0)
            throw DriverException.Address(Name, "encode", $"bit region word number {wordOffset} is negative");

        if (BitAddressing == McBitAddressing.WordBit && bit < 0)
            throw DriverException.Address(Name, "encode",
                $"{Name} bit regions are addressed as <word>.<bit>; add a .bit suffix (e.g. R:10.0)");

        if (BitAddressing == McBitAddressing.WordBit && bit > 15)
            throw DriverException.Address(Name, "encode",
                $"bit {bit} is outside 0..15 for {Name} bit regions");

        var index = BitAddressing == McBitAddressing.WordBit ? wordOffset * 16L + bit : wordOffset;
        if (index > 0xFFFFFF)
            throw DriverException.Address(Name, "encode",
                $"bit index {index} is outside 0..0xFFFFFF (word {wordOffset}, bit {bit})");

        return (int)index;
    }
}

/// <summary>
/// 三张表。数值来自各家 MC 3E 手册的软元件代码；不在这里的代码不写，
/// 「手册没承诺的区域」交给端码回答（<c>C05C</c> 设备代码错误）。
/// </summary>
public static class McProfiles
{
    /// <summary>三菱 Q/L（以及把 3E 当 QnA 兼容用的设备）。</summary>
    public static McProfile Melsec { get; } = new(
        "mitsubishi", McBitAddressing.Absolute, "D",
        new[]
        {
            // 字软元件：一次读/写 1..N 个 16 位字。
            new McDeviceInfo("D", 0xA8, false),   // 数据寄存器
            new McDeviceInfo("W", 0xB4, false),   // 链接寄存器
            new McDeviceInfo("R", 0xAF, false),   // 文件寄存器
            new McDeviceInfo("ZR", 0xB0, false),  // 文件寄存器（扩展）
            new McDeviceInfo("Z", 0xCC, false),   // 变址寄存器
            new McDeviceInfo("TN", 0xC2, false),  // 定时器当前值
            new McDeviceInfo("CN", 0xC5, false),  // 计数器当前值
            new McDeviceInfo("SD", 0xA9, false),  // 特殊寄存器
            new McDeviceInfo("SW", 0xB5, false),  // 特殊链接寄存器
            // 位软元件：一次读/写 1..N 个 bit。
            new McDeviceInfo("M", 0x90, true),    // 内部继电器
            new McDeviceInfo("X", 0x9C, true),    // 输入继电器
            new McDeviceInfo("Y", 0x9D, true),    // 输出继电器
            new McDeviceInfo("L", 0x92, true),    // 锁存继电器
            new McDeviceInfo("B", 0xA0, true),    // 链接继电器
            new McDeviceInfo("F", 0x93, true),    // 报警器
            new McDeviceInfo("V", 0x94, true),    // 边缘继电器
            new McDeviceInfo("S", 0x98, true),    // 步进继电器
            new McDeviceInfo("SM", 0x91, true),   // 特殊继电器
            new McDeviceInfo("SB", 0xA1, true),   // 特殊链接继电器
            new McDeviceInfo("DX", 0xA2, true),   // 直接输入
            new McDeviceInfo("DY", 0xA3, true),   // 直接输出
            new McDeviceInfo("TS", 0xC1, true),   // 定时器触点
            new McDeviceInfo("TC", 0xC0, true),   // 定时器线圈
            new McDeviceInfo("CS", 0xC4, true),   // 计数器触点
            new McDeviceInfo("CC", 0xC3, true),   // 计数器线圈
        });

    /// <summary>
    /// 基恩士 KV（MC 3E 服务）。表是 KV 手册「设备区域」一行行给出来的子集：
    /// <c>Z</c>/<c>F</c>/<c>V</c>/<c>S</c>/<c>SB</c>/<c>DX</c>/<c>DY</c> 不在其中，
    /// 明确拒绝；现场某型号确认支持后加一行即可。
    /// 工程名不是 MC 名：<c>EM100</c> 写 <c>D:100100</c>、<c>FM100</c> 写 <c>R:100</c>。
    /// </summary>
    public static McProfile Keyence { get; } = new(
        "keyence", McBitAddressing.Absolute, "D",
        new[]
        {
            new McDeviceInfo("D", 0xA8, false),   // 数据存储器（KV 的 DM 在 MC 里的名字）
            new McDeviceInfo("SD", 0xA9, false),
            new McDeviceInfo("R", 0xAF, false),   // 文件寄存器（KV 的 FM 在 MC 里的名字）
            new McDeviceInfo("TN", 0xC2, false),
            new McDeviceInfo("CN", 0xC5, false),
            new McDeviceInfo("ZR", 0xB0, false),
            new McDeviceInfo("W", 0xB4, false),
            new McDeviceInfo("X", 0x9C, true),
            new McDeviceInfo("Y", 0x9D, true),
            new McDeviceInfo("B", 0xA0, true),
            new McDeviceInfo("M", 0x90, true),
            new McDeviceInfo("L", 0x92, true),
            new McDeviceInfo("SM", 0x91, true),
            new McDeviceInfo("TS", 0xC1, true),
            new McDeviceInfo("TC", 0xC0, true),
            new McDeviceInfo("CS", 0xC4, true),
            new McDeviceInfo("CC", 0xC3, true),
        });

    /// <summary>
    /// 松下 FP7（QnA 兼容 3E，仅二进制）。位区按「字号.十六进制位号」书写：
    /// <c>R:10.0xA</c> 的线上起点是 170。注意 <c>R</c> 在这里是**内部继电器**
    /// （码 <c>0x90</c>），不是三菱的文件寄存器（<c>0xAF</c>）。
    /// </summary>
    public static McProfile Panasonic { get; } = new(
        "panasonic", McBitAddressing.WordBit, "DT",
        new[]
        {
            new McDeviceInfo("DT", 0xA8, false),  // 数据寄存器
            new McDeviceInfo("LD", 0xB4, false),  // 链接寄存器
            new McDeviceInfo("TN", 0xC2, false),
            new McDeviceInfo("CN", 0xC5, false),
            new McDeviceInfo("SD", 0xA9, false),
            new McDeviceInfo("X", 0x9C, true),
            new McDeviceInfo("Y", 0x9D, true),
            new McDeviceInfo("L", 0x92, true),
            new McDeviceInfo("R", 0x90, true),    // 内部继电器
            new McDeviceInfo("TS", 0xC1, true),
            new McDeviceInfo("CS", 0xC4, true),
            new McDeviceInfo("SM", 0x91, true),
        });
}
