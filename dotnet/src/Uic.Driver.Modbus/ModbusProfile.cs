namespace Uic.Driver.Modbus;

/// <summary>
/// Modbus 厂商地址档位：把「软元件名 → 区域 + 偏移」做成设备标签 <c>profile</c>，
/// 而不是四份独立驱动。
///
/// 为什么不是新协议：四家 PLC 的报文（功能码 / MBAP / RTU 头 / 异常码 / 窗口上限）
/// 完全一致，差异只有一张换算表。做成协议 id 会把「1 份帧 × 3 种链路 × 4 家」
/// 变成 12 个注册项，且每份都要复制分帧与重连。
///
/// <see cref="None"/> 是默认值：不启用厂商映射，<c>addressName</c> 走既有
/// <c>area:offset</c> 文法，既有配置行为逐字节不变。
/// </summary>
public enum ModbusProfile
{
    None = 0,
    DeltaDvp,
    DeltaAs300,
    XinjeXc,
    XinjeXd,
    InovanceH3u,
    InovanceH5u,
    InovanceAm,
    MegmeetMc,
}

/// <summary>Modbus 的四个数据区。厂商表只决定「落到哪个区 + 什么偏移」。</summary>
public enum ModbusSpaceKind
{
    Coil,
    Discrete,
    Holding,
    Input,
}

/// <summary>编号进制。<c>X</c>/<c>Y</c> 在四家 PLC 上都是八进制。</summary>
public enum ModbusRadix
{
    Decimal,
    Octal,
}

/// <summary>
/// 一个软元件区的**位**访问形态（<c>DataType.Bool</c> 时走哪条换算）。
/// </summary>
public enum ModbusBitMode
{
    /// <summary>该区没有位访问（如 AS300 的 <c>SR</c>）。</summary>
    None = 0,

    /// <summary>编号就是位号：<c>M100</c> = 第 100 位（<c>X10</c> 先按八进制解码）。</summary>
    Index,

    /// <summary>编号是字号，位号必填：<c>X1.3</c> = 第 1 字第 3 位 = 绝对位 19。</summary>
    WordBit,

    /// <summary>编号是字节号，位号必填 0..7：AM <c>QX0.3</c> = 线圈 3。</summary>
    ByteBit,

    /// <summary>编号是寄存器号，位号可选 0..15：<c>D100.3</c> = 寄存器 4196 的 bit3。</summary>
    RegisterBit,

    /// <summary>AM <c>MX</c>：编号是字节号，位号 0..7，落到 <c>n/2</c> 号寄存器的字内位。</summary>
    RegisterByteBit,
}

/// <summary>一个软元件区的**数值**访问形态（非 <c>Bool</c> 时走哪条换算）。</summary>
public enum ModbusWordMode
{
    /// <summary>该区没有数值访问（如台达 DVP 的 <c>X</c>/<c>Y</c>、麦格米特 <c>M</c>）。</summary>
    None = 0,

    /// <summary>编号就是偏移：<c>D100</c> → 偏移 100。</summary>
    Index,

    /// <summary>编号是双字号，偏移 = 2×编号：AM <c>MD100</c> → 200。</summary>
    DoubleWord,

    /// <summary>编号是字节号且必须为偶数，偏移 = 编号/2：AM <c>MB100</c> → 50。</summary>
    HalfWord,
}

/// <summary>
/// 分段区的一段：编号 <c>Start..Start+Count-1</c> 映射到线上偏移
/// <c>Base..Base+Count-1</c>。台达 DVP 的 <c>D≥4096</c>、信捷 XC 的 <c>M≥8000</c>
/// 都是这种「物理地址跳变」。
/// </summary>
public readonly record struct ModbusSegment(int Start, int Base, int Count);

/// <summary>
/// 一个区在某个 Modbus 空间里的落点。<see cref="Count"/> 的单位是**该空间自己的单位**
/// （位空间是位、寄存器空间是寄存器）——厂商点数是「M 有 5632 点」，正好就是这个单位。
/// </summary>
public sealed record ModbusSpace(
    ModbusSpaceKind Kind,
    int Base,
    int Count,
    IReadOnlyList<ModbusSegment>? Segments = null)
{
    /// <summary>把区内的连续序号映射成线上偏移；越界返回 false（不截断、不取模）。</summary>
    public bool TryMap(int index, out int offset)
    {
        offset = 0;

        if (index < 0) return false;

        if (Segments is null)
        {
            if (index >= Count) return false;
            offset = Base + index;
            return true;
        }

        foreach (var segment in Segments)
        {
            if (index >= segment.Start && index < segment.Start + segment.Count)
            {
                offset = segment.Base + (index - segment.Start);
                return true;
            }
        }

        return false;
    }
}

/// <summary>一张表里的一项：软元件名 + 进制 + 位/数值两条换算。</summary>
public sealed record ModbusArea(
    string Name,
    ModbusRadix Radix,
    ModbusBitMode BitMode,
    ModbusSpace? Bits,
    ModbusWordMode WordMode,
    ModbusSpace? Words);

/// <summary>某一档 profile 的全部软元件项。键大小写不敏感，值里的名字统一大写。</summary>
public sealed class ModbusProfileTable
{
    public required string Name { get; init; }
    public required IReadOnlyDictionary<string, ModbusArea> Areas { get; init; }

    public bool TryGet(string area, out ModbusArea spec)
        => Areas.TryGetValue(area, out spec!);

    /// <summary>排序后的支持集合，错误消息里用它告诉现场「这里能写什么」。</summary>
    public IReadOnlyList<string> SupportedNames
        => Areas.Keys.OrderBy(k => k, StringComparer.Ordinal).ToArray();
}

/// <summary>
/// 八档厂商地址表与标签解析。
///
/// 表里的每个基址都能在 <c>docs/superpowers/specs/2026-12-14-modbus-vendor-profiles-design.md</c>
/// §3.3 找到出处；**没有出处的区一律不建项**（未知区会在解析时报错），
/// 而不是给一个「大概的基址」——错一个 0x0800 就是「值看着对、读的是别的软元件」。
/// </summary>
public static class ModbusProfiles
{
    public static IReadOnlyList<string> Names { get; } =
    [
        "delta-as300",
        "delta-dvp",
        "inovance-am",
        "inovance-h3u",
        "inovance-h5u",
        "megmeet-mc",
        "xinje-xc",
        "xinje-xd",
    ];

    /// <summary>
    /// 设备标签 → 档位。空/缺省 → <see cref="ModbusProfile.None"/>。
    /// 未知值抛 <c>Unsupported</c>（点名合法集合）：拼错一个字母若静默退回标准语法，
    /// 点表会「能跑但读错区」，比创建失败贵得多。
    /// </summary>
    public static ModbusProfile Parse(string? label)
    {
        var text = label?.Trim().ToLowerInvariant();
        if (string.IsNullOrEmpty(text)) return ModbusProfile.None;

        return text switch
        {
            "delta-dvp" => ModbusProfile.DeltaDvp,
            "delta-as300" => ModbusProfile.DeltaAs300,
            "xinje-xc" => ModbusProfile.XinjeXc,
            "xinje-xd" => ModbusProfile.XinjeXd,
            "inovance-h3u" => ModbusProfile.InovanceH3u,
            "inovance-h5u" => ModbusProfile.InovanceH5u,
            "inovance-am" => ModbusProfile.InovanceAm,
            "megmeet-mc" => ModbusProfile.MegmeetMc,
            _ => throw DriverException.Unsupported("modbus", "config",
                $"unknown device label profile '{label}'; supported: {string.Join(", ", Names)}"),
        };
    }

    public static ModbusProfileTable Of(ModbusProfile profile) => profile switch
    {
        ModbusProfile.None => throw DriverException.Unsupported("modbus", "config",
            "no vendor address profile is selected"),
        ModbusProfile.DeltaDvp => DeltaDvp,
        ModbusProfile.DeltaAs300 => DeltaAs300,
        ModbusProfile.XinjeXc => XinjeXc,
        ModbusProfile.XinjeXd => XinjeXd,
        ModbusProfile.InovanceH3u => InovanceH3u,
        ModbusProfile.InovanceH5u => InovanceH5u,
        ModbusProfile.InovanceAm => InovanceAm,
        ModbusProfile.MegmeetMc => MegmeetMc,
        _ => throw DriverException.Unsupported("modbus", "config", $"unknown profile {profile}"),
    };

    private static ModbusProfileTable Table(string name, params ModbusArea[] areas) => new()
    {
        Name = name,
        Areas = areas.ToDictionary(a => a.Name, a => a, StringComparer.OrdinalIgnoreCase),
    };

    // ── 台达 DVP：D/M/S/X/Y/T/C（D≥4096、M≥1536 分段） ─────────────────────

    private static readonly ModbusProfileTable DeltaDvp = Table("delta-dvp",
        new ModbusArea("D", ModbusRadix.Decimal,
            ModbusBitMode.RegisterBit, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 0x1000, 8192,
            [
                new ModbusSegment(0, 0x1000, 4096),
                new ModbusSegment(4096, 0x9000, 4096),
            ])),
        new ModbusArea("M", ModbusRadix.Decimal,
            ModbusBitMode.Index,
            new ModbusSpace(ModbusSpaceKind.Coil, 0x0800, 5632,
            [
                new ModbusSegment(0, 0x0800, 1536),
                new ModbusSegment(1536, 0xB000, 4096),
            ]),
            ModbusWordMode.None, null),
        new ModbusArea("S", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x0000, 1536),
            ModbusWordMode.None, null),
        new ModbusArea("X", ModbusRadix.Octal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Discrete, 0x0400, 256),
            ModbusWordMode.None, null),
        new ModbusArea("Y", ModbusRadix.Octal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x0500, 256),
            ModbusWordMode.None, null),
        new ModbusArea("T", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x0600, 512),
            ModbusWordMode.Index, new ModbusSpace(ModbusSpaceKind.Holding, 0x0600, 512)),
        new ModbusArea("C", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x0E00, 512),
            ModbusWordMode.Index, new ModbusSpace(ModbusSpaceKind.Holding, 0x0E00, 512)));

    // ── 台达 AS300：D/M/SM/S/X/Y/T/C/SR/HC/E（X/Y 按「字号.位号」） ──────────

    private static readonly ModbusProfileTable DeltaAs300 = Table("delta-as300",
        new ModbusArea("D", ModbusRadix.Decimal,
            ModbusBitMode.RegisterBit, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 0x0000, 40960)),
        new ModbusArea("M", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x0000, 16384),
            ModbusWordMode.None, null),
        new ModbusArea("SM", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x4000, 4096),
            ModbusWordMode.None, null),
        new ModbusArea("S", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x5000, 4096),
            ModbusWordMode.None, null),
        new ModbusArea("X", ModbusRadix.Decimal,
            ModbusBitMode.WordBit, new ModbusSpace(ModbusSpaceKind.Discrete, 0x6000, 512 * 16),
            ModbusWordMode.Index, new ModbusSpace(ModbusSpaceKind.Input, 0x8000, 512)),
        new ModbusArea("Y", ModbusRadix.Decimal,
            ModbusBitMode.WordBit, new ModbusSpace(ModbusSpaceKind.Coil, 0xA000, 512 * 16),
            ModbusWordMode.Index, new ModbusSpace(ModbusSpaceKind.Holding, 0xA000, 512)),
        new ModbusArea("SR", ModbusRadix.Decimal,
            ModbusBitMode.None, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 0xC000, 8192)),
        new ModbusArea("T", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0xE000, 4096),
            ModbusWordMode.Index, new ModbusSpace(ModbusSpaceKind.Holding, 0xE000, 4096)),
        new ModbusArea("C", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0xF000, 3072),
            ModbusWordMode.Index, new ModbusSpace(ModbusSpaceKind.Holding, 0xF000, 3072)),
        new ModbusArea("HC", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 64512, 512),
            ModbusWordMode.Index, new ModbusSpace(ModbusSpaceKind.Holding, 64512, 512)),
        new ModbusArea("E", ModbusRadix.Decimal,
            ModbusBitMode.None, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 65024, 512)));

    // ── 信捷 XC：D/M/X/Y/S/T/C（D≥8000、M≥8000 分段） ─────────────────────

    private static readonly ModbusProfileTable XinjeXc = Table("xinje-xc",
        new ModbusArea("D", ModbusRadix.Decimal,
            ModbusBitMode.RegisterBit, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 0x0000, 8000 + 9216,
            [
                new ModbusSegment(0, 0x0000, 8000),
                new ModbusSegment(8000, 0x4000, 9216),
            ])),
        new ModbusArea("M", ModbusRadix.Decimal,
            ModbusBitMode.Index,
            new ModbusSpace(ModbusSpaceKind.Coil, 0x0000, 8000 + 1024,
            [
                new ModbusSegment(0, 0x0000, 8000),
                new ModbusSegment(8000, 0x6000, 1024),
            ]),
            ModbusWordMode.None, null),
        new ModbusArea("X", ModbusRadix.Octal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Discrete, 0x4000, 2048),
            ModbusWordMode.None, null),
        new ModbusArea("Y", ModbusRadix.Octal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x4800, 2048),
            ModbusWordMode.None, null),
        new ModbusArea("S", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x5000, 5120),
            ModbusWordMode.None, null),
        new ModbusArea("T", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x6400, 2048),
            ModbusWordMode.Index, new ModbusSpace(ModbusSpaceKind.Holding, 0x6400, 2048)),
        new ModbusArea("C", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x6C00, 1024),
            ModbusWordMode.Index, new ModbusSpace(ModbusSpaceKind.Holding, 0x6C00, 1024)));

    // ── 信捷 XD/XL：D/M/X/Y/S/SM/T/C（T/C 只做触点） ───────────────────────

    private static readonly ModbusProfileTable XinjeXd = Table("xinje-xd",
        new ModbusArea("D", ModbusRadix.Decimal,
            ModbusBitMode.RegisterBit, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 0x0000, 20480)),
        new ModbusArea("M", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x0000, 24576),
            ModbusWordMode.None, null),
        new ModbusArea("X", ModbusRadix.Octal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Discrete, 0x5000, 4096),
            ModbusWordMode.None, null),
        new ModbusArea("Y", ModbusRadix.Octal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x6000, 4096),
            ModbusWordMode.None, null),
        new ModbusArea("S", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x7000, 8192),
            ModbusWordMode.None, null),
        new ModbusArea("SM", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x9000, 4096),
            ModbusWordMode.None, null),
        new ModbusArea("T", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0xA000, 4096),
            ModbusWordMode.None, null),
        new ModbusArea("C", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0xB000, 4096),
            ModbusWordMode.None, null));

    // ── 汇川 H3U ───────────────────────────────────────────────────────────

    private static readonly ModbusProfileTable InovanceH3u = Table("inovance-h3u",
        new ModbusArea("D", ModbusRadix.Decimal,
            ModbusBitMode.RegisterBit, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 0x0000, 12288)),
        new ModbusArea("R", ModbusRadix.Decimal,
            ModbusBitMode.RegisterBit, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 0x3000, 4096)),
        new ModbusArea("M", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x0000, 9216),
            ModbusWordMode.None, null),
        new ModbusArea("SM", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x2400, 1024),
            ModbusWordMode.None, null),
        new ModbusArea("S", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0xE000, 4096),
            ModbusWordMode.None, null),
        new ModbusArea("TB", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0xF000, 1024),
            ModbusWordMode.None, null),
        new ModbusArea("TW", ModbusRadix.Decimal,
            ModbusBitMode.None, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 0xF000, 1024)),
        new ModbusArea("CB", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0xF400, 1024),
            ModbusWordMode.None, null),
        new ModbusArea("CW", ModbusRadix.Decimal,
            ModbusBitMode.None, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 0xF400, 1024)),
        new ModbusArea("X", ModbusRadix.Octal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0xF800, 1024),
            ModbusWordMode.None, null),
        new ModbusArea("Y", ModbusRadix.Octal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0xFC00, 1024),
            ModbusWordMode.None, null));

    // ── 汇川 H5U：D/R/B/S/X/Y（M/SM/T/C 未公布 → 不建项） ─────────────────

    private static readonly ModbusProfileTable InovanceH5u = Table("inovance-h5u",
        new ModbusArea("D", ModbusRadix.Decimal,
            ModbusBitMode.RegisterBit, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 0x0000, 12288)),
        new ModbusArea("R", ModbusRadix.Decimal,
            ModbusBitMode.RegisterBit, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 0x3000, 4096)),
        new ModbusArea("B", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0x3000, 4096),
            ModbusWordMode.None, null),
        new ModbusArea("S", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0xE000, 4096),
            ModbusWordMode.None, null),
        new ModbusArea("X", ModbusRadix.Octal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0xF800, 1024),
            ModbusWordMode.None, null),
        new ModbusArea("Y", ModbusRadix.Octal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 0xFC00, 1024),
            ModbusWordMode.None, null));

    // ── 汇川 AM：QX/IX/MW/MD/MB/MX ────────────────────────────────────────

    private static readonly ModbusProfileTable InovanceAm = Table("inovance-am",
        new ModbusArea("QX", ModbusRadix.Decimal,
            ModbusBitMode.ByteBit, new ModbusSpace(ModbusSpaceKind.Coil, 0x0000, 512 * 8),
            ModbusWordMode.None, null),
        new ModbusArea("IX", ModbusRadix.Decimal,
            ModbusBitMode.ByteBit, new ModbusSpace(ModbusSpaceKind.Discrete, 0x0000, 512 * 8),
            ModbusWordMode.None, null),
        new ModbusArea("MW", ModbusRadix.Decimal,
            ModbusBitMode.None, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 0x0000, 32768)),
        new ModbusArea("MD", ModbusRadix.Decimal,
            ModbusBitMode.None, null, ModbusWordMode.DoubleWord,
            new ModbusSpace(ModbusSpaceKind.Holding, 0x0000, 16384)),
        new ModbusArea("MB", ModbusRadix.Decimal,
            ModbusBitMode.None, null, ModbusWordMode.HalfWord,
            new ModbusSpace(ModbusSpaceKind.Holding, 0x0000, 65534)),
        new ModbusArea("MX", ModbusRadix.Decimal,
            ModbusBitMode.RegisterByteBit, null, ModbusWordMode.None,
            new ModbusSpace(ModbusSpaceKind.Holding, 0x0000, 8192)));

    // ── 麦格米特 MC：只有 D/R/M 的基址被公布 ──────────────────────────────

    private static readonly ModbusProfileTable MegmeetMc = Table("megmeet-mc",
        new ModbusArea("D", ModbusRadix.Decimal,
            ModbusBitMode.RegisterBit, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 0x0000, 13000)),
        new ModbusArea("R", ModbusRadix.Decimal,
            ModbusBitMode.RegisterBit, null, ModbusWordMode.Index,
            new ModbusSpace(ModbusSpaceKind.Holding, 13000, 4096)),
        new ModbusArea("M", ModbusRadix.Decimal,
            ModbusBitMode.Index, new ModbusSpace(ModbusSpaceKind.Coil, 2000, 2048),
            ModbusWordMode.None, null));
}