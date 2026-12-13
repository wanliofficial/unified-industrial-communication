# P1 第二步：MC 软元件表 profile 化（基恩士 / 松下 MC）设计

> 状态：设计稿，待复核 → 转实现计划。
> 上位依据：[plc-vendor-gap-assessment.md](../../../dotnet/docs/plc-vendor-gap-assessment.md) §3.1/§4 A 档、
> [protocol-status.md](../../../dotnet/docs/protocol-status.md) §2.5、P1 第一步（`mitsubishi-mc-3e-ascii`，commit `91367b0`）。
> 事实来源：ThingsGateway「PLC 与控制器」章节
> `keyence-mc-binary` / `keyence-mc-ascii` / `panasonic-mc` 三页正文（2026-12 快照，本地 `/tmp/opencode/tg-plc/`）。

## 0. 背景与目标

P1 第一步已经把 3E 的**编码**从驱动里拆出来（`IMcCodec`：二进制 / ASCII 两种表示），
但软元件表还是写死在 `McAddress` 里的一张「三菱 Q/L 全集」。缺口矩阵 A 档剩下的
「同帧换表」三页——基恩士 MC Binary / MC ASCII、松下 MC——正是这张表挡住的：

- **基恩士**：两页都是 QnA 兼容 3E（二进制 / ASCII），帧层与三菱完全一致，地址按
  KEYENCE 的 MC 软元件映射（`D`/`SD`/`R`/`TN`/`CN`/`ZR`/`W` 字区，`X`/`Y`/`B`/`M`/`L`/
  `SM`/`TS`/`TC`/`CS`/`CC` 位区）。少的是 `TC`/`CC` 两个表项，多的是 KV 上不存在、
  但三菱表里有的 `Z`/`F`/`V`/`S`/`SB`/`DX`/`DY` 等（发上去只会换回 `C05C`）。
- **松下**：FP7 的 MC 3E **二进制**（仅 TCP），地址名是松下的 `DT`/`LD`/`R` 等，
  设备码映射到 MC 的同一批代码；真正的结构差异是位区用「**字号 . 十六进制位号**」
  表示（`R10.A`、`X0.0`），线上地址是 **字号×16 + 位号** 的绝对位号。

目标：把软元件表从「一张全局表」变成**按协议选择的 profile**（表 + 位寻址形态），
新增三个协议名 `keyence-mc-3e` / `keyence-mc-3e-ascii` / `panasonic-mc-3e`；
三菱既有行为（含刚落的 ASCII）一字不变。

## 1. 范围

### 1.1 包含

- `Uic.Codec.Mitsubishi`：
  - 新增 `McProfile`（软元件表 + 位寻址形态 + 协议名）与 `McProfiles`（`Melsec` /
    `Keyence` / `Panasonic` 三个静态实例）。
  - `McAddress.TryResolve` 改为按 profile 查表；`SupportedDeviceNames` 变成实例属性。
  - 新增 `McProtocols.Resolve(protocol) → (McProfile, McEncoding)`；`McCodecs` 保留
    （编码 ⇄ protocol 名），协议名解析改为「先认厂商前缀，再认编码后缀」。
- `Uic.Driver.Mitsubishi`：
  - `MitsubishiBasics` 增 `Profile`；`From` 用 `McProtocols.Resolve`；`Protocol` 属性
    由 profile+encoding 得到（三菱两个 id 不变）。
  - `MitsubishiFactory` 构造改为 `(McProfile profile, McEncoding encoding)`。
  - `MitsubishiDaq` 用 profile 解析软元件；`WordBit` 形态下把 `(offset, bit)` 折成
    绝对位号，窗口/写路径按绝对位号走；位区非 bool 请求明确报错。
- `Uic.Host/Program.cs`：注册 5 个 MC 协议 id（17 → 20）。
- `src/Uic.Driver/AddressText.cs`：位号也接受 `0x`/`h`（否则松下的 `R:10.0xA`
  无法表达），文法与偏移的十六进制写法一致。
- 测试：`McProfileTests.cs`（表 + 协议解析 + 位寻址换算）、`McLoopbackTests` 增基恩士/
  松下回环、`ContractTests` 协议数 20。
- 文档：`protocol-status.md` §2.5 改为「MC 3E 族（三菱/基恩士/松下）」、
  `configuration.md`（协议清单 + 三张地址表）、`plc-vendor-gap-assessment.md`
  （统计 8✅/10◐ → 11✅/7◐、A 档 9→6）、`snet-integration-assessment.md`（17→20）、
  `requirements-traceability.md` FR-COL-13、`testing.md`、`implementation-notes.md`。

### 1.2 不包含（明确推迟）

- **位区的字读**（把 `X`/`R` 当 16 点/字的字区批量读）。MC 3E 支持它，但驱动当前的
  位区只有 bool 单点语义；本版对位区的非 bool 请求明确报错，不悄悄按字发。
- 基恩士 `EM`/`FM` 等 KV STUDIO 工程名（网关只认 MC 名：`EM100` → `D:100100`、
  `FM100` → `R:100`，写进文档，不做别名层）。
- 松下 MEWTOCOL-COM/DAT、FP0R 串口；基恩士 Upper Link / Nano / 旧 KV / DL-EN1 / SR-2000。
- MC 1E / R Binary / 4E / UDP / FX 串行；这些是另一批帧，不属于「换表」。
- 按 CPU 型号变化的软元件**范围**校验（KV Nano 没有 EM 之类）：范围由端码回答，
  驱动只保证「名字 → 代码」不错。

## 2. 厂商事实（来自三页正文）

### 2.1 基恩士 MC Binary / ASCII

- 帧：`QnA 兼容 3E`，二进制与 ASCII 两种通信代码；两页「访问相同的 MC 软元件映射，
  报文编码不同」。
- 站参数固定组：网络 `00`、模块站号 `00`、模块 I/O `0x03FF`、PLC 号 `0xFF`。
- 地址必须用 **MC 名**，不能填 Upper Link 的 `DM100`；编辑器里的「设备区域」枚举是
  `D/SD/R/TN/CN`（十进制字区）、`ZR/W`（十六进制字区）、`X/Y/B`（十六进制位区）、
  `M/L/SM/TS/TC/CS/CC`（十进制位区）。
- `DM100`（KV 原生数据存储器）→ MC `D100`；`EM100` → `D100100`；`FM100` → `R100`；
  `T10/C10` 触点 → `TS10/CS10`，当前值 → `TN10/CN10`（只保证 16 位）。

### 2.2 松下 MC（FP7）

- 帧：QnA 兼容 3E **二进制**，仅 TCP 客户端；ASCII 属 MEWTOCOL，不走本驱动。
- 字区：`DT`（数据寄存器，码 `0xA8`）、`LD`（链接寄存器）、`TN`/`CN`（定时器/计数器
  当前值）、`SD`（特殊寄存器）。
- 位区：`X`/`Y`/`L`/`R`（内部继电器；`R` **不是**三菱的文件寄存器）、`TS`/`CS`、
  `SM`。位区地址写作 `<字区名><字号>.<十六进制位号>`，绝对位号 = 字号×16 + 位号
  （`R10.A` = 10×16+10 = 170）。
- 字区编号十进制；位号 `0..F`。

## 3. 设计

### 3.1 数据模型

```csharp
public enum McBitAddressing
{
    /// <summary>位区按绝对位号寻址：M10 是第 10 个继电器。<c>addressName</c> 与线上同值。</summary>
    Absolute = 0,

    /// <summary>位区按「字号.位号」寻址：R10.A → 绝对位 10*16+0xA。仅松下用。</summary>
    WordBit = 1,
}

public sealed class McProfile
{
    public required string Name { get; init; }              // mitsubishi / keyence / panasonic
    public required McBitAddressing BitAddressing { get; init; }
    public required IReadOnlyDictionary<string, McDeviceInfo> Devices { get; init; }  // 大写名 → 设备
    public bool TryResolve(string? area, out McDeviceInfo device);
    public IReadOnlyList<string> SupportedDeviceNames { get; }  // 排序后，错误消息用
}
```

`McDeviceInfo`（`Name/Code/IsBit`）是既有类型，继续作为 codec 的输入；
`IMcCodec` 不变——codec 只看到「代码 + 位/字 + 点数 + 数据」，不认识厂商表。

### 3.2 协议名解析

现有 `McCodecs.FromProtocol/ToProtocol` 只认两个三菱 id；扩展为：

| protocol id | profile | encoding |
|---|---|---|
| `mitsubishi-mc-3e` | `Melsec` | Binary |
| `mitsubishi-mc-3e-ascii` | `Melsec` | Ascii |
| `keyence-mc-3e` | `Keyence` | Binary |
| `keyence-mc-3e-ascii` | `Keyence` | Ascii |
| `panasonic-mc-3e` | `Panasonic` | Binary |

```csharp
public readonly record struct McDialect(McProfile Profile, McEncoding Encoding)
{
    public string Protocol { get; }        // 上表左列
}

public static class McProtocols
{
    public static McDialect Resolve(string? protocol);   // 空 → 三菱二进制；未知 → throw Unsupported
    public static IEnumerable<string> Names { get; }     // 注册表用
}
```

命名约定：`<厂商>-mc-3e[-ascii]`。**不**复用三菱 id 加标签——注册表按协议名分发，
一条通道一个协议名，厂商不同就是不同驱动（软元件表不同，同 id 会让点表跨厂商漂移）。

### 3.3 三张表

**Melsec**（现状 + `TC`/`CC`，25 项）：

| 字 | 码 | | 位 | 码 |
|---|---|---|---|---|
| D | `A8` | | M | `90` |
| W | `B4` | | X | `9C` |
| R | `AF` | | Y | `9D` |
| ZR | `B0` | | L | `92` |
| Z | `CC` | | B | `A0` |
| TN | `C2` | | F | `93` |
| CN | `C5` | | V | `94` |
| SD | `A9` | | S | `98` |
| SW | `B5` | | SM | `91` |
| | | | SB / DX / DY | `A1` / `A2` / `A3` |
| | | | TS / TC | `C1` / `C0` |
| | | | CS / CC | `C4` / `C3` |

**Keyence**（KV 手册给出的 17 项，`Absolute`，其余名字**明确拒绝**）：

- 字：D `A8`、SD `A9`、R `AF`、TN `C2`、CN `C5`、ZR `B0`、W `B4`
- 位：X `9C`、Y `9D`、B `A0`、M `90`、L `92`、SM `91`、TS `C1`、TC `C0`、CS `C4`、CC `C3`

（`Z`/`F`/`V`/`S`/`SB`/`DX`/`DY` 是 KV 页没承诺的区域；拒绝比「发上去等端码」更早、
更可读。将来现场确认某个 KV 型号支持，再加一行即可。）

**Panasonic**（12 项，`WordBit`）：

- 字：DT `A8`、LD `B4`、TN `C2`、CN `C5`、SD `A9`
- 位：X `9C`、Y `9D`、L `92`、R `90`、TS `C1`、CS `C4`、SM `91`

三张表里 `DT` 与 `D` 都是 `A8`、`LD` 与 `W` 都是 `B4`——**线上完全相同，只是名字不同**。
这正是「同帧换表」的实质：驱动侧一张字典 + 一个位寻址形态。

### 3.4 地址文法

```
<device>:<number>[.bit]
```

- `number`：十进制 / `0x` 前缀 / `h` 后缀（现状不变）。
- `bit`：现状只收十进制 0..15；**新增** `0x`/`h` 写法（`D:100.0x3`），与偏移的规则
  一致——裸写 `A` 仍被拒（它也可能是「第 A 个」这种不存在的十进制写法）。
- `Absolute` profile：`M:10` + bool → 绝对位 10；位区带 `.bit` 报错（现状）。
- `WordBit` profile：
  - `R:10.10` / `R:10.0xA` + bool → 绝对位 `10*16+10 = 170`；
  - 不带 `.bit` 的 bool（`R:10`）→ address 错，消息示范 `R:10.0`；
  - 位区的非 bool 请求 → address 错，说明本版位区只做 bool（不含位区字读）；
  - 绝对位号超过 `0xFFFFFF`（3 字节线上字段）→ address 错，点名上限。

### 3.5 驱动改动点

| 位置 | 改动 |
|---|---|
| `MitsubishiBasics` | `Profile`、`Protocol`（由 dialect 得到）；`ResolveEncoding` 换成 `McProtocols.Resolve`（空协议名仍按三菱二进制） |
| `MitsubishiFactory` | `(McProfile, McEncoding)` → `Protocol`；默认 ctor 仍是三菱二进制（既有调用点不破） |
| `MitsubishiDaq.ResolveDevice` | 走 `_profile.TryResolve`；错误消息带 profile 名与**该表**的名字集合 |
| `Classify` | `WordBit` + 位区：bool 必须有 `.bit`（折绝对位）；非 bool 直接 `DataTypeError` |
| `BuildWindows` / `AppendWindows` | 折成绝对位号后按「连续绝对位」合并；同一 `字号` 内的点天然连续 |
| 写路径（位写 / 字 `.bit` 读改写） | 绝对位号参与组帧；字区 `.bit` 读改写逻辑不变 |
| `ProbeAsync` | 仍读 `D:0`（三菱）——基恩士/松下的探活点改为**各自表的第一项**（Keyence `D`、Panasonic `DT`），随 profile 走 |

`IMcCodec` / `McSlave` 零改动：从站内存按**软元件代码**存（`0xA8` 就是 `D`/`DT`），
厂商表只在主站侧解释名字。

### 3.6 注册与协议数

`Program.CreateDaqs`：

```csharp
daqs.Register(
    new MitsubishiFactory(McProfiles.Melsec, McEncoding.Binary),
    new MitsubishiFactory(McProfiles.Melsec, McEncoding.Ascii),
    new MitsubishiFactory(McProfiles.Keyence, McEncoding.Binary),
    new MitsubishiFactory(McProfiles.Keyence, McEncoding.Ascii),
    new MitsubishiFactory(McProfiles.Panasonic, McEncoding.Binary));
```

协议数 17 → 20；`ContractTests.DriversExposeRegisteredProtocols` 同步。

### 3.7 仿真

`uic sim` 的 MC 从站不动：它按设备码存内存，基恩士/松下通道直接接同一个口即可
（帧相同、代码相同、只有名字不同）。文档写明「sim 只有一个 MC 口，不代表只支持一家」。

## 4. 兼容性、风险与取舍

- **三菱行为不变**：默认 profile = `Melsec`，表只增 `TC`/`CC` 两行（此前是「不支持」，
  新增不会让既有地址改变含义）。既有 `mc/*` 用例是回归闸门。
- **位号进制**：裸 `A` 不解释成十六进制——与偏移的既有决定一致（`X1F` 裸写被拒）。
  文档给出「`R10.A` ↔ `R:10.0xA` ↔ `R:10.10`」的对照。
- **基恩士表是「手册承诺的子集」**：拒绝 `Z`/`F`/`V`/`S` 等并不表示 KV 一定不支持，
  而是表示「没有现场依据时不猜」。端码 `C05C`（设备码错误）仍是兜底。
- **松下位区不做字读**：布尔点足够覆盖继电器采集；把 16 点继电器当字读需要位区字
  子命令与新的数据类型映射，等有现场需求再做。
- **松下只二进制**：ASCII 形态在松下走 MEWTOCOL，不在本驱动；配 `panasonic-mc-3e-ascii`
  会在注册表层面就找不到协议（配置整份被拒）。
- **KV 型号门槛**（V2 固件、KV-EP21V/KV-NC1EP 单元）属现场接线事实，驱动不校验；
  文档点名。

## 5. 测试计划（+14 条：13 新 + 契约计数）

| 组 | 用例 | 钉住什么 |
|---|---|---|
| profile | `mc/profile_resolves_five_protocols` | 5 个 id → (profile, encoding)；未知 id 报 Unsupported；空名按三菱二进制 |
| profile | `mc/keyence_device_table` | 16 项代码逐项；`Z`/`F`/`V`/`S` 被拒且消息列出支持集合 |
| profile | `mc/panasonic_device_table` | 12 项代码逐项；`D`/`M` 被拒（不是三菱表） |
| profile | `mc/panasonic_word_bit_maps_to_absolute` | `R:10.10` → 绝对 170；`R:10.0xA` 同值；`R:10.16` 被拒 |
| codec | `mc/panasonic_bit_request_frame` | 黄金帧：`R:10.13`（绝对 173）单点读 → 起点 `0000AD`、码 `90`、点数 `0001` |
| codec | `mc/keyence_frames_are_identical_to_mitsubishi` | 同一地址（`D:100`）两种 profile 组出的帧逐字节相同（帧层同源） |
| codec | `mc/panasonic_rejects_word_read_of_bit_region` | `R:100` + UInt16 → address 错，不按字发 |
| address | `mc/address_bit_accepts_hex` | `.0x3`/`.3h` 解析为 3；`.A` 被拒并给出写法提示 |
| 回环 | `mc/keyence_binary_read_write` | 真 TCP：`D:100` 读 + `M:10` 写，设备码正确 |
| 回环 | `mc/keyence_ascii_read_write` | 同上走 ASCII 口（编码 × 表两维独立） |
| 回环 | `mc/panasonic_reads_dt_and_r_bits` | `DT:100` 字 + `R:10.10` 位同时读；位值来自绝对 170 |
| 回环 | `mc/panasonic_writes_relay_bit` | 写 `R:10.10` 只翻绝对位 170，不影响相邻位 |
| 回环 | `mc/panasonic_bit_region_word_rejected` | 回环里也是 `DataTypeError`（不是链路失败） |
| 契约 | `contract/drivers_expose_registered_protocols` | 20 个 id |

**独立扰动**（每条断言改坏一次，只跑相关用例确认 FAIL，再还原）：

1. `WordBit` 换算去掉 `*16` → `mc/panasonic_word_bit_maps_to_absolute` 失败；
2. Panasonic 表里 `R` 改回 `0xAF`（三菱文件寄存器）→ `mc/panasonic_device_table` 失败；
3. Keyence 表补上 `Z`（超集）→ `mc/keyence_device_table` 的拒绝断言失败；
4. `McProtocols.Resolve` 把 `keyence-mc-3e` 映射成 Melsec → `mc/keyence_device_table` 失败；
5. 位区非 bool 请求放行（按字发）→ `mc/panasonic_rejects_word_read_of_bit_region` 失败；
6. `AddressText` 位号不接受 `h` → `mc/address_bit_accepts_hex` / `mc/panasonic_word_bit_maps_to_absolute` 失败。

## 6. 文档同步

- `protocol-status.md`：§2.5 标题改「MC 3E 族（三菱 / 基恩士 / 松下）」，能力表按 profile
  分列，证据补 profile/回环用例，明确不支持项按厂商重写。
- `configuration.md`：`protocol` 清单加 3 个 id；新增「基恩士 MC」「松下 MC」两小节
  （地址表 + `R10.A` 对照 + 只二进制）。
- `plc-vendor-gap-assessment.md`：页级 8✅/10◐ → 11✅/7◐（Keyence 2 + Panasonic 1），
  A 档 9 → 6，小计 43 → 40，§3.1 / §4 / §5 / §7 同步。
- `snet-integration-assessment.md`：17 → 20 个协议；§3.4 日系行改写。
- `requirements-traceability.md`：FR-COL-13 扩为「MC 3E 族」，补新协议名与用例。
- `testing.md`：新基线块 + 本组用例与扰动说明。
- `implementation-notes.md`：MC 一条补「表是 profile，位寻址有两种形态」。

## 7. 为什么不做成「一个 MC 驱动 + 地址前缀」

有人会主张 `keyence:D100` / `panasonic:R10.A` 这种前缀把厂商塞进地址文本。不做：
`addressName` 是协议私有文本，但「一条通道属于哪个驱动」必须由 `protocol` 决定——
否则同一通道上混入两台不同厂商的 PLC 时，点表才是唯一真相，配置校验、驱动单例键、
错误消息里的协议名都会失去依据。协议名分厂商、驱动内共享帧层，是这两层各自正确的切法。