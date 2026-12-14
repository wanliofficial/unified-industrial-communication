# P0 后续：Modbus 厂商地址映射（台达 / 汇川 / 信捷 / 麦格米特）设计

> 状态：设计稿，待复核 → 转实现计划。
> 上位依据：[plc-vendor-gap-assessment.md](../../../dotnet/docs/plc-vendor-gap-assessment.md) §3.5（便利性缺口）、
> §4 E 档 4 页、§5 落地顺序。
> 事实来源：ThingsGateway「PLC 与控制器」章节
> `delta-modbus` / `inovance-modbus` / `xinje-modbus` / `megmeet-modbus` 四页正文
> （2026-12 快照，本地 `/tmp/opencode/tg-plc/`），以及各页引用的厂商手册**片段**。
> 置信度分级见 §2：**一手手册片段** > **二手页正文** > **未确认（拒绝）**。

## 0. 背景与目标

`addressName` 现在只有 Modbus 的四种区域写法（`coil:0` / `discrete:0` / `holding:100` / `input:100`）。
四家 PLC 的现场点表写的是 `D100`、`M100`、`X10`、`T0`、`MW100`——同一份 Modbus 报文，
只是「软元件名 → 区域 + 偏移」的换算表不同。

目标：把这张换算表做成**设备标签 `profile`** + 驱动内一张偏移表，
让 `addressName: D100` 在 `profile: delta-dvp` 的设备上直接可用；
**帧层、功能码、窗口合并、异常码分类一行不改**。

**不新增协议 id**（20 个协议数不变）。理由见 §7。

## 1. 范围

### 1.1 包含

- `Uic.Driver.Modbus`：
  - 新增 `ModbusProfile`（`None` + 8 个厂商档位）与 `ModbusProfiles`（名字解析、合法名字集合）。
  - 新增 `ModbusAddress`（厂商地址文法 → `PointAddress`；按 profile + `DataType` 分叉）。
  - `ModbusBasics` 增 `Profile`；`From` 读 `device.Label("profile")`；参与单例键。
  - `ModbusDaq` 在「收集点位」与「写点位」两处做归一化：厂商文本 → 标准 `area:offset[.bit]`，
    其余路径（`BuildWindows` / codec / 分帧）零改动。
- 测试：`tests/Uic.Tests/Modbus/ModbusProfileTests.cs`（表级 + 文法 + 拒绝 + 标签）与
  `tests/Uic.Tests/Modbus/ModbusProfileLoopbackTests.cs`（内置 Modbus 从站回环），共 23 条。
- 文档：`protocol-status.md`、`configuration.md`、`plc-vendor-gap-assessment.md`、
  `snet-integration-assessment.md`、`requirements-traceability.md`、`testing.md`、
  `implementation-notes.md`。

### 1.2 不包含（明确拒绝，不猜）

- **未公布零基地址的区域**：麦格米特的 `X`/`Y`/`SM`/`S`/`T`/`C`/`Z`/`SD`；
  信捷 XD/XL 的 `TD`/`CD`/`HD`/`SD`/`ID`/`QD`/`FD` 等扩展区；
  汇川 H5U 的 `M`/`SM`/`TB`/`TW`/`CB`/`CW`；汇川 AM 的 `SM`/`SD`（扩展 FC0x31/0x33）。
- **分段区**（物理地址跳变）：台达 DVP `M≥1536` / `D≥4096`、信捷 XC `M≥8000` / `D≥8000`
  的**第二段基址是厂商页明确给出的**（`0xB000+(n−1536)`、`0x9000+(n−4096)`、
  `0x6000+(n−8000)`、`0x4000+(n−8000)`），本版按公式实现；
  麦格米特 `M≥2048` 只说了「有分段」、没给第二段基址 → **拒绝**。
- **逐点站号覆盖** `s=2;D100`、`data=`/`len=`/`bcd=` 等地址段：本驱动不支持
  （站号是设备级 `unitId`），出现即**明确报错**，不静默忽略。
- **16 位物理地址以外的扩展命令**（信捷 `D≥20480` 走内部命令、汇川 `SD` 扩展 FC0x33）。
- **位区的「字读」**（把 16 个 `X` 当一个字批量读）——与 MC 的取舍一致。
- **字内位（`D100.3`）的写入**：Modbus 没有「位写保持寄存器」的功能码，写位必须
  「读整字 → 改位 → 写回」。本版**只做读**（读字取位），写会在编码阶段被拒绝并点名
  「只支持线圈写」；读改写要引入新的驱动级事务，等有现场需求再做。
- 台达 AS 系列 `E`/`HC` 的**位**访问以外的对象宽度校验（型号相关，交给端码）。

## 2. 厂商事实与置信度

四个 profile 的基址来源分级：

| 厂商 | 一手手册片段 | 二手页正文（TG） | 未确认 → 拒绝 |
|---|---|---|---|
| 台达 DVP | 无（页内以示例给出） | D/M/S/X/Y/T/C 基址与分段 | `SM`/`HC`/`E`（DVP 页未列） |
| 台达 AS300 | 无 | D/M/SM/S/X/Y/T/C/SR/HC/E 基址 | — |
| 信捷 XC | 无 | D/M/X/Y/S/T/C 基址与 D8000 分段 | `F`/`E`/`ID` 等扩展区 |
| 信捷 XD/XL | 软元件点数表（`M0~M69999`、`SM0~SM4999` 等） | D/M/X/Y/S/SM/T/C 基址 | `TD`/`CD`/`HD`/`ID`/`QD`/`SD`/`FD` |
| 汇川 H3U | 无 | D/R/M/SM/S/X/Y/TB/TW/CB/CW 基址 | `SD`/`SDW`（扩展 FC0x33）、C200+ 32 位编址 |
| 汇川 H5U | 无 | D/R/B/S/X/Y 基址 | `M`/`SM`/`TB`/`TW`/`CB`/`CW` |
| 汇川 AM | 无 | QX/IX/MW/MD/MB/MX 换算 | `SM`/`SD`（扩展功能码） |
| 麦格米特 MC | 无 | D/R/M 基址与 M 分段边界 | `X`/`Y`/`SM`/`S`/`T`/`C`/`Z`/`SD` |

**「未确认」一律拒绝，不用「大概的基址」凑**：错一个 0x0800 就是「值看着对、读的是别的软元件」，
比明确报错贵得多。拒绝消息里列出该 profile **支持的名字集合**，让现场 5 分钟内能改对。

**点数上限规则**（不发明型号点数）：同一 Modbus 空间里，某区的上界 = **下一个已公布基址**；
没有下一个基址时用一个显式写进代码的段长，并在文档里注明「实现上限，越界拒绝」。
这样最坏结果是「某型号的合法高地址被拒」，而不是「静默落进隔壁区」。

## 3. 设计

### 3.1 数据模型

```csharp
public enum ModbusProfile
{
    None = 0,          // 不启用厂商映射：addressName 走既有 area:offset 文法
    DeltaDvp,          // delta-dvp
    DeltaAs300,        // delta-as300
    XinjeXc,           // xinje-xc
    XinjeXd,           // xinje-xd（XD/XL 共用）
    InovanceH3u,       // inovance-h3u
    InovanceH5u,       // inovance-h5u
    InovanceAm,        // inovance-am
    MegmeetMc,         // megmeet-mc
}

public static class ModbusProfiles
{
    /// <summary>设备标签 profile 的合法值（小写、连字符）。</summary>
    public static IReadOnlyList<string> Names { get; }

    /// <summary>空/缺省 → None；未知 → 抛 Unsupported（点名合法集合），不静默退回标准语法。</summary>
    public static ModbusProfile Parse(string? label);
}
```

每档 profile 是一张 `IReadOnlyDictionary<string, ModbusArea>`（键 = 大写软元件名）：

```csharp
public sealed record ModbusArea(
    string Name,                    // D / M / X / SM / TB ...
    ModbusRadix Radix,              // Decimal | Octal（X/Y 八进制）
    ModbusSpace? Bits,              // bool 访问落到的空间
    ModbusSpace? Words,             // 数值访问落到的空间（null = 该区只做位）
    ModbusBitAddressing BitAddressing); // Absolute | WordBit（AS300 的 X/Y、AM 的 QX/IX/MX）

public sealed record ModbusSpace(
    ModbusSpaceKind Kind,           // Coil | Discrete | Holding | Input
    int Base,                       // 第一段的 Modbus 起点
    int Count,                      // 总点数（跨段）
    IReadOnlyList<ModbusSegment>? Segments); // 分段区：[(Start, Base, Count), ...]

public readonly record struct ModbusSegment(int Start, int Base, int Count);
```

**为什么 `Bits`/`Words` 分开**：同一个名字在 `DataType.Bool` 与数值类型下走不同功能码——
台达 `T0` 的布尔是触点（FC1，`0x0600+0`），数值是当前值（FC3，`0x0600+0`）；
AS300 的 `X1` 是输入字（FC4，`0x8000+1`），`X1.3` 是离散位（FC2，`0x6000+1*16+3`）。
`DataType` 是既有字段，不需要新增配置。

### 3.2 地址文法

厂商 profile 只认一种文法，且**与标准文法互斥**：

```
<软元件名><编号>[.<位号>]        // D100、M1536、X10、T0、D100.3、MW100、MD100、MB100、MX101.3
```

- 软元件名大小写不敏感（`d100` = `D100`），输出统一大写。
- 编号：十进制；`X`/`Y`（以及 AM 的 `QX`/`IX`）按**八进制**，出现 `8`/`9` 直接报错
  （`X8` 不是合法八进制地址——这与「裸 `A` 不当十六进制」的既有决定一致）。
- 位号：十进制 `0..15`（AM 的 `QX`/`IX` 是 `0..7`，`MX` 是 `0..7` 且按字节内位）。
- **含 `:` 的地址不进入厂商表**，原样交给 `AddressText.Parse`：`holding:100`、`file:1:0`、
  `symbol:...` 在 profile 设备上照常可用。这是迁移期的逃生口，也是探活点 `holding:0` 不动的原因。
- 出现 `;`（`s=2;D100`）、`=`（`data=ABCD;D100`）→ 报错「本驱动不支持逐点地址段」，
  不静默丢掉前缀（丢站号会让点表指向别的从站）。

**归一化算法**（`ModbusAddress.TryResolve`）：

1. 文本 trim；空 → address 错。
2. 含 `:` → `AddressText.Parse` 原样返回（`Kind=Register/File/...` 都可能）。
3. 拆 `软元件名 / 编号 / 位号`；名字不在表里 → 错，消息带该 profile 的支持集合。
4. 编号按 `Radix` 解码（八进制校验数字）；查 `Segments` 定位物理偏移；越界 → 错，消息带区间。
5. 分叉：
   - 位号存在 + `DataType.Bool` → `PointAddress.Register(Bits.Kind, offset, bit)`；
   - 位号存在 + 非 Bool → 错（`D100.3` 必须是 Boolean）；
   - 无位号 + `DataType.Bool` → `Bits` 必须有值；`BitAddressing=Absolute` → 位号 -1；
     `WordBit` → 错（`X1` 没有位号，语义是「整个输入字」，必须显式写数值类型）；
   - 无位号 + 非 Bool → `Words` 必须有值 → `PointAddress.Register(Words.Kind, offset)`；
     某区只做位（`Words=null`，如麦格米特 `M`、台达 DVP `X`/`Y`）→ 错。
6. 物理偏移 > `0xFFFF` → 错（Modbus 16 位地址空间；信捷 `D≥20480` 的内部命令不在此列）。

**边界**：位号对「位区」无意义（`M10.3` 错，`M10` 本身就是一位）；
`WordBit` 区的位号是**字内位**（`X1.3` = 第 1 个字第 3 位 = 绝对位 19）。

### 3.3 八张表

> 列含义：「bool →」是 `DataType.Bool` 落到的空间与基址；「数值 →」是非 Bool 落到的空间与基址；
> 「点数」是该区总点数（跨段）；「段」是物理地址跳变。

#### 3.3.1 `delta-dvp`（台达 DVP：ES/EX/EC/SS/SA/SC/SX/EH）

| 软元件 | 进制 | bool → | 数值 → | 基址 / 段 | 点数 |
|---|---|---|---|---|---|
| D | 十进制 | holding + 位号 | holding | `0x1000+n`；`n≥4096` → `0x9000+(n−4096)` | 8192 |
| M | 十进制 | coil | — | `0x0800+n`；`n≥1536` → `0xB000+(n−1536)` | 5632 |
| S | 十进制 | coil | — | `0x0000+n` | 1536 |
| X | **八进制** | discrete（只读） | —（拒绝） | `0x0400+dec(n)` | 256 |
| Y | **八进制** | coil | —（拒绝） | `0x0500+dec(n)` | 256 |
| T | 十进制 | coil（触点） | holding（当前值） | `0x0600+n` | 512 |
| C | 十进制 | coil（触点） | holding（当前值） | `0x0E00+n` | 512 |

`C200+` 的**存储宽度**（32 位）由点位 `DataType` 决定，驱动不猜；文档写明「C199/C200 分别设宽度」。

#### 3.3.2 `delta-as300`（台达 AS300）

| 软元件 | 进制 | bool → | 数值 → | 基址 | 点数 |
|---|---|---|---|---|---|
| D | 十进制 | holding + 位号 | holding | `0x0000+n` | 40960 |
| M | 十进制 | coil | — | `0x0000+n` | 16384 |
| SM | 十进制 | coil | — | `0x4000+n` | 4096 |
| S | 十进制 | coil | — | `0x5000+n` | 4096 |
| X | 十进制（**字号**） | discrete，`0x6000+word*16+bit` | input，`0x8000+word` | 见左 | 512 字 |
| Y | 十进制（**字号**） | coil，`0xA000+word*16+bit` | holding，`0xA000+word` | 见左 | 512 字 |
| SR | 十进制 | — | holding | `0xC000+n` | 8192 |
| T | 十进制 | coil | holding | `0xE000+n` | 4096 |
| C | 十进制 | coil | holding | `0xF000+n` | 3072 |
| HC | 十进制 | coil | holding | `64512+n`（`0xFC00`） | 512 |
| E | 十进制 | — | holding | `65024+n`（`0xFE00`） | 512 |

`X`/`Y` 的**字**编号十进制、位号 `0..15`；`X1`（无位号）是输入字，`X1.3` 是位——
两者不是同一个对象，驱动按 `DataType` 分叉，不做隐式转换。

#### 3.3.3 `xinje-xc`（信捷 XC1/XC2/XC3/XC5/XCM/XCC）

| 软元件 | 进制 | bool → | 数值 → | 基址 / 段 | 点数 |
|---|---|---|---|---|---|
| D | 十进制 | holding + 位号 | holding | `0x0000+n`；`n≥8000` → `0x4000+(n−8000)` | 8000 + 9216 |
| M | 十进制 | coil | — | `0x0000+n`；`n≥8000` → `0x6000+(n−8000)` | 8000 + 1024 |
| X | **八进制** | discrete（只读） | — | `0x4000+dec(n)` | 2048 |
| Y | **八进制** | coil | — | `0x4800+dec(n)` | 2048 |
| S | 十进制 | coil | — | `0x5000+n` | 5120 |
| T | 十进制 | coil（触点） | holding（当前值） | `0x6400+n` | 2048 |
| C | 十进制 | coil（触点） | holding（当前值） | `0x6C00+n` | 1024 |

#### 3.3.4 `xinje-xd`（信捷 XD/XL 系列）

| 软元件 | 进制 | bool → | 数值 → | 基址 | 点数 |
|---|---|---|---|---|---|
| D | 十进制 | holding + 位号 | holding | `0x0000+n` | 20480 |
| M | 十进制 | coil | — | `0x0000+n` | 24576 |
| X | **八进制** | discrete（只读） | — | `0x5000+dec(n)` | 4096 |
| Y | **八进制** | coil | — | `0x6000+dec(n)` | 4096 |
| S | 十进制 | coil | — | `0x7000+n` | 8192 |
| SM | 十进制 | coil | — | `0x9000+n` | 4096 |
| T | 十进制 | coil（触点） | — | `0xA000+n` | 4096 |
| C | 十进制 | coil（触点） | — | `0xB000+n` | 4096 |

`T`/`C` 的**当前值**在 XD/XL 是独立区（`TD0`/`CD0`），基址未确认 → 本版拒绝；
`T0`/`C0` 只做触点。`D≥20480` 走信捷内部命令 → 拒绝并写进消息。

#### 3.3.5 `inovance-h3u`

| 软元件 | 进制 | bool → | 数值 → | 基址 | 点数 |
|---|---|---|---|---|---|
| D | 十进制 | holding + 位号 | holding | `0x0000+n` | 12288 |
| R | 十进制 | holding + 位号 | holding | `0x3000+n` | 4096 |
| M | 十进制 | coil | — | `0x0000+n` | 9216 |
| SM | 十进制 | coil | — | `0x2400+n` | 1024 |
| S | 十进制 | coil | — | `0xE000+n` | 4096 |
| TB | 十进制 | coil（触点） | — | `0xF000+n` | 1024 |
| TW | 十进制 | — | holding（当前值） | `0xF000+n` | 1024 |
| CB | 十进制 | coil（触点） | — | `0xF400+n` | 1024 |
| CW | 十进制 | — | holding（当前值） | `0xF400+n` | 1024 |
| X | **八进制** | coil（输入，按只读配置） | — | `0xF800+dec(n)` | 1024 |
| Y | **八进制** | coil | — | `0xFC00+dec(n)` | 1024 |

H3U 的 `X` 在厂商页里就是 FC1（不是 FC2），因此归 `coil`；「只读」由点位权限控制，
驱动不越权改功能码。`SD`/`SDW`（扩展 FC0x33）与 `C200+` 32 位编址拒绝。

#### 3.3.6 `inovance-h5u`

| 软元件 | 进制 | bool → | 数值 → | 基址 | 点数 |
|---|---|---|---|---|---|
| D | 十进制 | holding + 位号 | holding | `0x0000+n` | 12288 |
| R | 十进制 | holding + 位号 | holding | `0x3000+n` | 4096 |
| B | 十进制 | coil | — | `0x3000+n` | 4096 |
| S | 十进制 | coil | — | `0xE000+n` | 4096 |
| X | **八进制** | coil（输入） | — | `0xF800+dec(n)` | 1024 |
| Y | **八进制** | coil | — | `0xFC00+dec(n)` | 1024 |

`M`/`SM`/`TB`/`TW`/`CB`/`CW` 未公布 → 拒绝（H5U 不能沿用 H3U 的偏移）。

#### 3.3.7 `inovance-am`

| 软元件 | 进制 | bool → | 数值 → | 基址 | 点数 |
|---|---|---|---|---|---|
| QX | 十进制（**字节.位**） | coil，`byte*8+bit` | — | `0x0000` | 512 字节 |
| IX | 十进制（**字节.位**） | discrete（只读），`byte*8+bit` | — | `0x0000` | 512 字节 |
| MW | 十进制 | — | holding，`n` | `0x0000` | 32768 |
| MD | 十进制 | — | holding，`2n` | `0x0000` | 16384 |
| MB | 十进制（**偶数**） | — | holding，`n/2` | `0x0000` | 65534 |
| MX | 十进制（**字节.位**） | — | holding，`n/2` 的位 `(n%2)*8+bit` | `0x0000` | 16384 字节 |

`MB` 只接受偶数起点（奇数地址明确拒绝）；`MX` 的位号是**字节内位 0..7**，
`MX101.3` = 寄存器 50 的 bit 11。

#### 3.3.8 `megmeet-mc`（麦格米特 MC80/100/200/280）

| 软元件 | 进制 | bool → | 数值 → | 基址 | 点数 |
|---|---|---|---|---|---|
| D | 十进制 | holding + 位号 | holding | `0x0000+n` | 13000 |
| R | 十进制 | holding + 位号 | holding | `13000+n` | 4096 |
| M | 十进制 | coil | — | `2000+n` | 2048 |

`X`/`Y`/`SM`/`S`/`T`/`C`/`Z`/`SD` 基址未确认 → 拒绝；`M≥2048` 是分段边界 → 拒绝。
本 profile 只覆盖「数据寄存器 + 内部继电器」，其余等手册补齐——**这仍然比让人手算
`40001` 偏移有用**，因为 `D0`/`R0`/`M0` 是最常被点的三块。

### 3.4 归一化落点

只改两处，都在 `ModbusDaq`：

| 位置 | 改动 |
|---|---|
| `CollectPoints` | 逐点 `ModbusAddress.TryResolve`；成功 → `point with { AddressName = 标准文本 }`；失败 → 记进 `failed` 列表，**不抛整轮** |
| `ReadAsync` | 先把 `failed` 逐点写 `Bad(DataTypeError)`，剩余点照常建窗口；`points.Count == 0` 时直接返回成功 + 坏点 |
| `WriteAsync` | 写前归一化；失败 → `result[name] = Bad(..., DataTypeError)`，继续下一点 |

不做「在 `PointRef` 上加字段」：`PointRef` 是 record，加字段会进合成相等性、
影响所有驱动；`AddressName` 的语义本来就是「驱动私有的地址文本」，归一化后回填是它该有的样子。
`Id` 与回显的 `AddressName` 都不变，上层看到的仍是配置里那一行。

### 3.5 与既有标准语法的关系

| 配置 | 结果 |
|---|---|
| `profile` 未设 + `holding:100` | 现状，逐字节不变（回归闸门） |
| `profile: delta-dvp` + `holding:100` | 标准文法，原样（**不**做 D 区换算） |
| `profile: delta-dvp` + `D100` | `holding:4196` |
| `profile: delta-dvp` + `D100.3` + `Bool` | 读 `holding:4196.3`（读字取位）；**写被拒绝**（不实现字内位读改写） |
| `profile: delta-dvp` + `D100.3` + `Int16` | 拒绝：`.位号` 只对 Boolean 有意义 |
| 未知 profile 值（`delta-dvp ` 拼错） | 设备创建失败，消息列出 8 个合法值 |

### 3.6 单例键

`ModbusBasics.Profile` 参与 `CoreUnify` 的结构比较：同一条通道上两台设备
（一台 DVP、一台 AS300）不会复用同一个 `ModbusDaq`。`DeviceId` 本来就不同，
但 profile 也必须进键——否则将来按「同配置复用」优化时会踩到。

### 3.7 注册与协议数

**不变**：`Program.CreateDaqs` 的 20 个协议、`ContractTests` 的 20 条全部不动。
profile 是设备标签，不是协议名。

### 3.8 仿真

`uic sim` 的 Modbus 从站不需要改：它按「区域 + 偏移」存内存，profile 只在主站侧解释名字。
回环测试直接用 `ModbusSlaveModel.SeedHolding(4196, 1234)` 这种**物理偏移**播种，
断言 `D100` 读回 1234——正好钉住「换算对不对」。

## 4. 兼容性、风险与取舍

- **默认零行为变化**：`profile` 缺省 = `None`，既有 `modbus-*` / `loopback/*` / `serial/*`
  用例是回归闸门。
- **错误信息是接口**：拒绝消息必须包含「profile 名 + 支持集合 + 该区区间」。
  现场排错靠这三样，不靠读源码。
- **点数上限是保守实现值**：上界取「下一个已公布基址」，型号点数更多的地址会被拒。
  这是有意的：拒绝可修，读错区不可察觉。
- **分段区只实现厂商页给出公式的两家**（DVP、XC）；麦格米特 `M≥2048` 拒绝。
- **不猜 `T0`/`C0` 的宽度**：`DataType` 说了算；`C200+` 的 32 位编址写进文档。
- **逐点站号不支持**：`s=2;D100` 报错。站号是设备级参数，逐点覆盖会破坏
  「一设备一会话」的模型；要换站就建设备。
- **AM 的 `MB` 偶数限制**：奇数起点明确拒绝（不是静默取整），因为取整会读到相邻字节。

## 5. 测试计划（+23 条）

| 组 | 用例 | 钉住什么 |
|---|---|---|
| profile | `modbus-profile/profile_names` | 8 个标签 ↔ 枚举；空 → None；拼错 → Unsupported 且列出合法值 |
| 表 | `modbus-profile/delta_dvp_table` | `D100→holding:4196`、`D4096→holding:0x9000`、`M1536→coil:0xB000`、`S0→coil:0`、`X10→discrete:1032`、`Y10→coil:1288`、`T0` bool/数值分叉、`C0→holding:3584` |
| 表 | `modbus-profile/delta_dvp_word_bit` | `D100.3` + Bool → `holding:4196.3`；同地址 Int16 → 拒绝 |
| 表 | `modbus-profile/delta_as300_table` | `D100→holding:100`、`X1→input:0x8001`、`X1.3→discrete:24595`、`Y1.3→coil:40979`、`SM0→coil:0x4000`、`SR0→holding:0xC000`、`E0→holding:0xFE00` |
| 表 | `modbus-profile/xinje_xc_table` | `D8000→holding:0x4000`、`M8000→coil:0x6000`、`X10→discrete:0x4008`、`Y10→coil:0x4808`、`T0` 数值 `0x6400` |
| 表 | `modbus-profile/xinje_xd_table` | `D0→holding:0`、`X10→discrete:0x5008`、`SM0→coil:0x9000`、`T0` 触点 `0xA000`、`T0` 数值拒绝、`D20480` 拒绝 |
| 表 | `modbus-profile/inovance_h3u_table` | `R100→holding:12388`、`M100→coil:100`、`SM0→coil:0x2400`、`X10→coil:63496`、`TW0→holding:0xF000`、`CW0→holding:0xF400` |
| 表 | `modbus-profile/inovance_h5u_table` | `B0→coil:0x3000`、`S0→coil:0xE000`；`M0` 拒绝 |
| 表 | `modbus-profile/inovance_am_table` | `QX0.3→coil:3`、`IX0.3→discrete:3`、`MW100→holding:100`、`MD100→holding:200`、`MB100→holding:50`、`MX101.3→holding:50.11` |
| 表 | `modbus-profile/inovance_am_rejects` | `MB101` 奇数拒绝、`SDL0`/`SMD0` 扩展区拒绝、`QX0.8` 越界拒绝 |
| 表 | `modbus-profile/megmeet_table` | `D0→holding:0`、`R0→holding:13000`、`M0→coil:2000`、`M2048` 拒绝、`X10`/`SM0` 拒绝 |
| 文法 | `modbus-profile/octal_rules` | `X8`/`Y9` 拒绝；`X10` = 8；`M010` 仍是十进制 10 |
| 文法 | `modbus-profile/unknown_area_lists_supported` | 未知区消息包含 profile 名与支持集合 |
| 文法 | `modbus-profile/word_bit_requires_type` | AS300 `X1` + Bool 拒绝（必须写数值类型）；`X1.3` + Int16 拒绝 |
| 兼容 | `modbus-profile/standard_syntax_passthrough` | profile 设备上 `holding:100` / `file:1:0` 解析结果与无 profile 完全相同 |
| 回环 | `modbus-profile/delta_dvp_round_trip` | 从站播种 4196/1032/1288 → `D100`/`X10`/`Y10` 值正确 |
| 回环 | `modbus-profile/delta_dvp_bit_read` | 预置 `0x0008` → `D100.3` 读 true、`D100.2` 读 false |
| 回环 | `modbus-profile/delta_dvp_bit_write_rejected` | 写 `D100.3` 被拒绝（只支持线圈写），从站寄存器不变 |
| 回环 | `modbus-profile/as300_x_y_words` | `X1`（输入字）与 `X1.3`（离散位）同时读；`Y1` 写保持寄存器 |
| 回环 | `modbus-profile/bad_address_is_point_quality` | 同轮「1 好 + 1 坏」：好点 Normal、坏点 DataTypeError，整轮不失败 |
| 回环 | `modbus-profile/am_md_mx_read` | `MD100` 读 32 位（200–201）、`MX101.3` 读保持寄存器 50 的 bit 11 |

**独立扰动**（每条改坏一次 → 只跑相关用例确认 FAIL → 还原）：

1. DVP `M` 基址 `0x0800` 改成 `0x0000` → `delta_dvp_table` 失败；
2. 去掉 DVP 的 `D≥4096` 分段 → `delta_dvp_table` 的 `D4096` 断言失败；
3. 八进制改成十进制（`X10` 当 10）→ `octal_rules` + `delta_dvp_table` 失败；
4. `T0` 不按 `DataType` 分叉（数值也走 coil）→ `delta_dvp_table` 失败；
5. AS300 `WordBit` 去掉 `*16` → `delta_as300_table` 的 `X1.3` 断言失败；
6. AM `MD` 去掉 `*2` → `inovance_am_table` 失败；
7. 麦格米特 `M` 去掉 `+2000` → `megmeet_table` 失败；
8. 未知区改成「静默按 holding:0」→ `unknown_area_lists_supported` 失败；
9. `CollectPoints` 的坏点改成抛异常 → `bad_address_is_point_quality` 失败。

## 6. 文档同步

- `protocol-status.md`：Modbus 小节加「厂商地址映射（profile）」子节；能力表补 8 个 profile；
  明确「不新增协议 id」与「未确认区拒绝」。
- `configuration.md`：Modbus 段加 `labels.profile` 说明 + §3.3 八张表（可精简为每厂商一张）。
- `plc-vendor-gap-assessment.md`：§3.5 改写为「已落地：profile + 偏移表」；
  §4 E 档 4 页标 ✅；§2 页级统计与 §5 落地顺序同步。
- `snet-integration-assessment.md`：Modbus 行补 profile 证据（协议数仍 20）。
- `requirements-traceability.md`：FR-COL-01/02 补 profile 用例。
- `testing.md`：新基线 + 本组用例与扰动。
- `implementation-notes.md`：Modbus 一条补「地址归一化在驱动收集点位处，帧层零改动」。

## 7. 为什么不做成「四个新驱动」

四个厂商页是**同一份 Modbus 报文**：功能码、MBAP/RTU 头、异常码、窗口上限全部相同，
差异只有「名字 → 区域+偏移」一张表。做成四个 `protocol` 会：

- 让同一台 PLC 的「TCP / RTU / ASCII」三种链路 × 四个厂商变成 12 个 id；
- 把「改一张表」升级成「改注册表 + 工厂 + 契约计数」；
- 让 `ModbusBasics` 之外再复制四份分帧与重连逻辑。

反过来，设备标签是现成机制（S7 的 `rack/slot`、FINS 的 `da1/sa1` 都这么放），
一台设备一个 profile，点表就是唯一真相。**帧层不动，才是这块缺口该有的最小切法。**
