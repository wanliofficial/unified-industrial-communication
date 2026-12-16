# A 档 · 三菱 MC R Binary（`mitsubishi-mc-4e`，iQ-R 4E 帧）设计

> 状态：设计稿 → 待转实现计划。
> 上位依据：`dotnet/docs/plc-vendor-gap-assessment.md` §2.2「MC R Binary」行与 §3.1 差异表；
> `docs/superpowers/specs/2026-12-13-protocol-variants-p0-design.md`（A 档「同帧换表」）。
> **一手事实来源**：三菱电机《MELSEC Communication Protocol Reference Manual》SH-080008-AB
> （2022-05），第 5 章 §5.1–5.3（4E/3E 报文格式，p.39–44）、第 8 章 §8.1–8.2
> （软元件指定与批量读写，p.65–96）。手册文件 `/tmp/opencode/sh080008ab.pdf`，
> 文本 `/tmp/opencode/sh080008ab.txt`。冲突时一律以手册为准。

## 0. 背景与目标

`mitsubishi-mc-3e`（Q/L 3E 二进制）、`mitsubishi-a1e`（A 兼容 1E 二进制/ASCII）与
`mitsubishi-1c`（计算机链接 1C）已闭环。三菱页剩下的最大一块是 **iQ-R 的 R Binary**：
iQ-R 的原生以太网帧是 **4E**，软元件指定是 **4 字节设备号 + 2 字节设备码**，
子命令是 **`0002H`/`0003H`**（Q/L 是 `0000H`/`0001H`）。把 3E 帧原样打到 iQ-R 上，
现象是「连上了但端码报软元件代码错误」或「读到一串错位的值」——与 1E/3E 错配同一类故障。

目标：新增协议 `mitsubishi-mc-4e`（iQ-R 4E 二进制，TCP），**复用**既有
`MitsubishiDaq` 的窗口切分、逐点解码、`.bit` 读-改-写、会话重连，以及
`McWords` 的位/字打包与 `McEndCode` 的端码分类。只新增一个 4E codec + 一条方言 +
从站 4E 分支 + 契约计数。

**协议数 24 → 25。**

> 命名口径：仓库的协议名是**帧代际**命名（`mitsubishi-mc-3e` / `mitsubishi-a1e` /
> `mitsubishi-1c`），所以 iQ-R 的 4E 帧叫 `mitsubishi-mc-4e`。本实现是 **iQ-R 方言**
> （子命令 `0002`/`0003`、2 字节设备码、4 字节设备号）；Q/L 的 4E（子命令 `0000`/`0001`、
> 3 字节设备号 + 1 字节码）**不支持**，会在端码上表现为「命令/子命令不支持」。
> 手册 p.40 明写「4E frame: A message format that a "Serial No." is added to 3E frame」，
> 所以 4E 与 3E 的差别只有「副头多 4 字节序号」+「软元件区 6 → 8 字节」+「子命令值」。

## 1. 范围

### 1.1 包含

- `Uic.Codec.Mitsubishi`：
  - 新增 `Mc4eConstants`（副头、序号、命令、子命令、头长、点数上限）。
  - 新增 `Mc4eCodec`（`IMcCodec`，`McEncoding.Binary` + `McFrameKind.R4E` 专用）。
  - `McFrameKind` 加 `R4E = 3`。
  - `McProtocols` 加一项 `mitsubishi-mc-4e`，方言 `(McProfiles.Melsec, Binary, R4E)`。
  - `McGuards.GuardRange` 加可选 `maxOffset`（4E 的设备号是 4 字节）；
    新增 `WriteDevice4`（4 字节小端）。
- `Uic.Driver.Mitsubishi`：`MitsubishiBasics.Codec()` 的 `R4E` 分支走 `Mc4eCodec.Instance`；
  串口/`frameFormat` 的拒绝消息把「3E/1E」补成「3E/1E/4E」。
- `Uic.Sim.Mitsubishi`：`McSlaveHandler.Handle4e` + 从站 `R4E` 模式的收帧与分派。
- `Uic.Host/Program.cs`：注册 `new MitsubishiFactory(McProfiles.Melsec, McEncoding.Binary, McFrameKind.R4E)`。
- 测试：`Mc4eCodecTests.cs`（黄金帧）、`Mc4eLoopbackTests.cs`（内置从站回环）、
  `McSlaveTests` 补 4E handler、`McProfileTests` 协议数 8 → 9、
  `ContractTests` 协议数 24 → 25。

### 1.2 不包含（明确拒绝，不猜）

- **Q/L 的 4E**（子命令 `0000`/`0001`、3 字节设备号 + 1 字节码）：本实现只做 iQ-R 方言。
- **4E 的其它命令**：随机读 `0403`、随机写 `1402`、多块批量读 `0406`、标签访问 `041A`、
  远程控制 `1001` 等。与 3E 一致，只做批量读 `0401` 与批量写 `1401`。
- **长定时器/长计数器/长变址**（`LTS`/`LTC`/`LTN`/`LSTS`/`LSTC`/`LSTN`/`LCS`/`LCC`/`LCN`/`LZ`）：
  当前值每点 **4 WORD**，本版驱动按 2 字节/点建模，硬接会读错；表外拒绝。
- **模块访问设备**（`G`/`HG`）：需要 `U\nG` 寻址语法，本版地址解析不支持；表外拒绝。
- **刷新数据寄存器 `RD`**：本版表与 3E 表同源，不含 `RD`；表外拒绝。
- **UDP**：本版只走 TCP。
- **软元件容量上限**：不按型号做区间校验（型号差异交给端码回答）。

## 2. 帧口径（逐字节，出自手册第 5/8 章）

### 2.1 请求（4E 二进制）

| 字段 | 长度（字节） | 值 / 表示 | 手册出处 |
|---|---|---|---|
| 副头部 Subheader | 6 | `54 00` + 序号（2 字节小端）+ `00 00` | p.42 |
| 访问路径 Access route | 5 | 网络号 1 + PC 号 1 + 请求目标模块 I/O 号 2（小端）+ 站号 1 | p.45 |
| 请求数据长度 | 2 | 从**监视定时器**到请求数据末尾（小端） | p.43 |
| 监视定时器 | 2 | `0000` 无限等待；`0001`–`FFFF` × 250 ms（小端） | p.43 |
| 命令 Command | 2 | `0401` 批量读 / `1401` 批量写（小端） | p.86/92 |
| 子命令 Subcommand | 2 | `0002` 字单位 / `0003` 位单位（小端） | p.86/90 |
| **设备号 Device number** | **4** | 起始软元件号，不是字节偏移（小端） | p.66 |
| **设备码 Device code** | **2** | 见 §2.3（小端） | p.68 |
| 点数 Number of points | 2 | 1–960（字）/ 1–7168（位）（小端） | p.87/91 |
| 写数据 Write data | 位 `⌈n/2⌉` / 字 `2n` | 字每字 2 字节小端；位 2 点/字节、首点高 4 位 | p.72 |

请求头（到监视定时器为止）恒为 **15 字节**：`6 + 5 + 2 + 2`。
请求数据（命令起）读命令 12 字节、写命令 12 + 写数据。

> **4E 与 3E 的差别只有三处**：副头多 4 字节（序号 2 + 保留 2）、软元件区 6 → 8 字节
> （设备号 3 → 4、设备码 1 → 2）、子命令 `0000/0001` → `0002/0003`。
> 访问路径、长度字段口径、监视定时器、端码、数据表示**完全一致**。

### 2.2 响应（4E 二进制）

| 情形 | 布局 |
|---|---|
| 正常（有数据） | 副头 6 + 访问路径 5 + 响应数据长度 2 + 端码 2 + 读数据 |
| 正常（无数据，写命令） | 副头 6 + 访问路径 5 + 响应数据长度 2 + 端码 2 |
| 异常 | 同上，端码非零，后面跟错误信息（本版不解析） |

- 响应副头 = `D4 00` + **回显请求序号**（2 字节小端）+ `00 00`。
- 响应数据长度 = 从**端码**到响应数据末尾（含端码 2 字节）。
- 响应头（到长度字段为止）恒为 **13 字节**：`6 + 5 + 2`；端码在偏移 13，数据在偏移 15。

收帧方式与 3E 同构：先读 13 字节头 → 取偏移 11 的 2 字节长度 → 再读该长度字节。

### 2.3 软元件码（iQ-R，2 字节小端）

手册 p.68 的 iQ-R 列。**iQ-R 的码是 3E 码的 2 字节零扩展**（`00XXH`），
所以表可以**原样复用** `McProfiles.Melsec`（25 项），只是线上从 1 字节变成 2 字节小端：

| 软元件 | 3E 码 | iQ-R 码 | 线上（小端） | 类型 |
|---|---|---|---|---|
| `D` 数据寄存器 | `A8H` | `00A8H` | `A8 00` | 字 |
| `W` 链接寄存器 | `B4H` | `00B4H` | `B4 00` | 字 |
| `R` 文件寄存器 | `AFH` | `00AFH` | `AF 00` | 字 |
| `ZR` 文件寄存器（扩展） | `B0H` | `00B0H` | `B0 00` | 字 |
| `Z` 变址寄存器 | `CCH` | `00CCH` | `CC 00` | 字 |
| `TN` 定时器当前值 | `C2H` | `00C2H` | `C2 00` | 字 |
| `CN` 计数器当前值 | `C5H` | `00C5H` | `C5 00` | 字 |
| `SD` 特殊寄存器 | `A9H` | `00A9H` | `A9 00` | 字 |
| `SW` 特殊链接寄存器 | `B5H` | `00B5H` | `B5 00` | 字 |
| `M` 内部继电器 | `90H` | `0090H` | `90 00` | 位 |
| `X` 输入继电器 | `9CH` | `009CH` | `9C 00` | 位 |
| `Y` 输出继电器 | `9DH` | `009DH` | `9D 00` | 位 |
| `L` 锁存继电器 | `92H` | `0092H` | `92 00` | 位 |
| `B` 链接继电器 | `A0H` | `00A0H` | `A0 00` | 位 |
| `F` 报警器 | `93H` | `0093H` | `93 00` | 位 |
| `V` 边缘继电器 | `94H` | `0094H` | `94 00` | 位 |
| `S` 步进继电器 | `98H` | `0098H` | `98 00` | 位 |
| `SM` 特殊继电器 | `91H` | `0091H` | `91 00` | 位 |
| `SB` 特殊链接继电器 | `A1H` | `00A1H` | `A1 00` | 位 |
| `DX` 直接输入 | `A2H` | `00A2H` | `A2 00` | 位 |
| `DY` 直接输出 | `A3H` | `00A3H` | `A3 00` | 位 |
| `TS` 定时器触点 | `C1H` | `00C1H` | `C1 00` | 位 |
| `TC` 定时器线圈 | `C0H` | `00C0H` | `C0 00` | 位 |
| `CS` 计数器触点 | `C4H` | `00C4H` | `C4 00` | 位 |
| `CC` 计数器线圈 | `C3H` | `00C3H` | `C3 00` | 位 |

**为什么复用 `McProfiles.Melsec` 而不是新建一张表**：上表 25 项逐项核对过，
iQ-R 码 = 3E 码零扩展，没有一项例外；新建一张同值表只会多一份会漂移的副本。
表外名字（`RD`/`G`/`HG`/长定时器族）一律拒绝——不猜、不降级成某个字区。

### 2.4 数据表示（与 3E 完全一致）

| 数据 | 线上表示 |
|---|---|
| 字 | 每字 2 字节**小端**（`1234H` → `34 12`） |
| 位 | 2 点/字节，首点高 4 位（`M100=1, M101=0` → `10`） |

因此直接复用 `McWords.DataBytes`/`SwapInPlace`/`UnpackBit`：codec 输出**二进制规范字节**
（字小端、位 2 点/字节），下游 `ValueCodec`/窗口切分/逐点解码**一行不改**。

### 2.5 每帧点数上限（手册 p.87/91/93/96，iQ-R + E71 二进制列）

| 命令 | 上限 |
|---|---|
| `0401` 字批量读（字软元件） | 960 点 |
| `0401` 位批量读（位软元件） | 7168 点 |
| `1401` 字批量写（字软元件） | 960 点 |
| `1401` 位批量写（位软元件） | 7168 点 |

> 3E 的常量取的是 Q/L 的保守子集（480/3584）；iQ-R 的 E71 二进制上限是 960/7168，
> 这里按 iQ-R 的真实上限取，不沿用 Q/L 的数字。

## 3. 设计

### 3.1 帧代际进方言

```csharp
public enum McFrameKind
{
    Qna3E = 0,
    A1E = 1,
    Mc1C = 2,
    R4E = 3,   // 新增：iQ-R 的 4E 帧
}

public const string MitsubishiMc4e = "mitsubishi-mc-4e";

Table 加一行：
(MitsubishiMc4e, new McDialect(McProfiles.Melsec, McEncoding.Binary, McFrameKind.R4E)),
```

4E 的编码也是二进制，只按「表 + 编码」反查会撞成 `mitsubishi-mc-3e`；
帧代际是唯一能区分它的维度（与 1E/1C 同理）。

### 3.2 codec 选择

```csharp
// MitsubishiBasics.Codec()
McFrameKind.Mc1C => Mc1cCodec.For(FrameFormat),
McFrameKind.A1E  => Mc1eCodecs.For(Encoding),
McFrameKind.R4E  => Mc4eCodec.Instance,
_                => McCodecs.For(Encoding),
```

**不能**让 `R4E` 落到 `McCodecs.For(Encoding)`：那会把 4E 错选成 3E 二进制
（9 字节头、3 字节设备号、子命令 `0000/0001`），收帧与软元件编码全错。

### 3.3 `Mc4eCodec`（新 codec，不复用 `McFrame`）

```csharp
public sealed class Mc4eCodec : IMcCodec
{
    public static Mc4eCodec Instance { get; } = new();
    public McEncoding Encoding => McEncoding.Binary;
    public string Protocol => McProtocols.MitsubishiMc4e;
    public int HeaderLength => Mc4eConstants.HeaderLength;   // 13
    public int MaxReadWords => 960;  public int MaxReadBits => 7168;
    public int MaxWriteWords => 960; public int MaxWriteBits => 7168;
    ...
}
```

- `WireDataLength(count, bits) = McWords.DataBytes(count, bits)`（字节数，只用于长度校验）。
- `BuildRead/BuildWrite`：
  - 复用 `McGuards.GuardRange`（范围 / 位字错配 / 点数上限），`maxOffset = int.MaxValue`；
  - 组 12 字节请求数据：`命令(2) + 子命令(2) + 设备号(4 小端) + 设备码(2 小端) + 点数(2)`；
  - 再套 15 字节头：`副头(6) + 路径(5) + 长度(2) + 定时器(2)`。
- `ResponseBodyLength(header, expectedDataBytes)`：
  - 校验副头 `D4 00`（否则说明端口说的是另一代帧）；
  - 取偏移 11 的 2 字节长度，`2..0x4000` 之外拒绝；原样返回（含端码 2 字节）。
- `ParseRead(frame, count, bits)`：
  - 校验整帧长度 = `13 + 长度`、端码（`McEndCode.ThrowIfFailed`）、
    数据字节数 = `McWords.DataBytes(count, bits)`。
- `ParseWrite(frame)`：
  - 校验整帧长度、端码、**不接受任何数据**；`McEndCode.Classify`。

**为什么不复用 `McFrame`**：3E 的 `BuildRequest`/`ResponseDataLength` 把 9 字节头、
偏移 7 的长度字段、3 字节设备号写死在函数里。4E 的头是 13 字节、长度在偏移 11、
设备号 4 字节、子命令值不同。把两代塞进同一个封拆器，最后一定会在某条错误路径上
把 3E 的偏移用到 4E 上。4E 的封拆只有 ~40 行，独立写更安全，也让 3E 路径逐字节不变。

### 3.4 驱动

`MitsubishiDaq` **零改动**：它只面对 `IMcCodec`，收帧走 `HeaderLength` +
`ResponseBodyLength` + `expectedDataBytes`。4E 的 `HeaderLength=13`、
`ResponseBodyLength` 走头里的长度字段，与 3E 同构。

`MitsubishiBasics.From` 对 `R4E` 走与 3E 相同的站参数解析（`networkNo`/`pcNo`/`ioNo`/
`stationNo`/`monitorTimer` 全部有效）；串口与 `frameFormat` 的拒绝消息补上「4E」。

### 3.5 内置从站

`McTcpSlaveServer` 的 `R4E` 模式：

- `_headerLength = Mc4eConstants.HeaderLength`（13）。
- `ReadFrameAsync`：`R4E` 时从偏移 11 取 2 字节长度（与 3E 同构，只是偏移不同）。
- `McSlaveHandler.Handle4e`：解析 13 字节头 → 命令/子命令/设备号/设备码/点数 →
  子命令 `0002/0003` 归一化成 `0000/0001` 后复用同一个 `Execute` →
  组 13 字节响应头（回显序号与路径）+ 端码 + 数据。

## 4. 测试

| 层 | 用例 | 断言要点 |
|---|---|---|
| 黄金帧 | `4e/read_word_request_frame` | `5400 0100 0000 00 FF FF03 00 0E00 1000` + `0104 0200 64000000 A800 0300` |
| 黄金帧 | `4e/read_bit_request_frame` | 子命令 `0300`、M 码 `9000`、点数 `0C00` |
| 黄金帧 | `4e/write_word_request_frame` | 命令 `0114`、长度 `1400`、写数据 `341276980901` |
| 黄金帧 | `4e/write_bit_request_frame` | 命令 `0114`、子命令 `0300`、位数据 `011101000001` |
| 黄金帧 | `4e/read_word_response_decodes` | `D400 0100 0000 00 FF FF03 00 0800 0000` + 三字小端 |
| 黄金帧 | `4e/read_bit_response_packs` | 12 点 → 6 字节 `101010101010` |
| 黄金帧 | `4e/write_response_carries_no_data` | 长度 `0200`、端码 `0000`、无数据 |
| 黄金帧 | `4e/response_length_field_is_from_end_code` | `ResponseBodyLength` 返回长度字段原值 |
| 黄金帧 | `4e/subheader_must_be_d400` | 3E 的 `D000` 不能答 4E |
| 黄金帧 | `4e/end_code_error_is_classified` | `C05C` → `Address`，保留原始端码 |
| 黄金帧 | `4e/over_960_words_is_rejected` | 961 字 → `Address`，消息点名 960 |
| 黄金帧 | `4e/over_7168_bits_is_rejected` | 7169 位 → `Address`，消息点名 7168 |
| 黄金帧 | `4e/device_table_matches_3e_zero_extended` | 25 项码 = 3E 码零扩展 |
| 黄金帧 | `4e/word_unit_bit_device_is_rejected` | 位区走字子命令 → `Address` |
| 黄金帧 | `4e/serial_number_is_fixed` | 请求序号恒 `0100`（一问一答，不并发） |
| 从站 | `4e/slave_handler_round_trip` | handler 直接对字节：请求 → 响应逐字节 |
| 回环 | `4e/probe_establishes_full_session` | 探活读 D:0 |
| 回环 | `4e/read_word_registers` | D100/D101 经真 TCP 回环 |
| 回环 | `4e/read_bit_devices` | M100..M111 十二点 |
| 回环 | `4e/read_word_bit` | `D:20.3` 读-改-写路径 |
| 回环 | `4e/write_word_then_read_back` | 写后读回 |
| 回环 | `4e/write_bit_toggles_only_that_bit` | 只改目标位 |
| 回环 | `4e/window_splits_at_960` | 1000 字切两窗 |
| 回环 | `4e/over_limit_point_names_960` | 单点 961 字 → `DataTypeError` |
| 回环 | `4e/frame_generation_separates_sessions` | 3E 与 4E 两条会话 |
| 契约 | `contract/drivers_expose_registered_protocols` | 25 个协议，含 `mitsubishi-mc-4e` |

## 5. 交付顺序

1. spec（本文）→ 2. plan → 3. codec + 常量 + 方言表 → 4. 驱动分派 + 工厂注册 →
5. 内置从站 4E → 6. 黄金帧/回环/契约用例 → 7. 文档统计同步。
每个 Task 独立扰动（改坏 → 只跑相关用例确认 FAIL → 还原，sha256 校验逐字节回到原样），
build 退出码必须为 0，一任务一中文提交，不 push。
