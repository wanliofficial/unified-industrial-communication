# A 档 · 三菱 A 兼容 1E ASCII（`mitsubishi-a1e-ascii`）设计

> 状态：设计稿 → 待转实现计划。
> 上位依据：`docs/superpowers/specs/2026-12-14-mitsubishi-a1e-design.md`（1E 二进制）与
> `docs/superpowers/plans/2026-12-14-mitsubishi-a1e.md`。
> **一手事实来源**：三菱电机《MELSEC Communication Protocol Reference Manual》
> SH-080008-AB（2022-05，500 页），**第 18 章「COMMUNICATING USING 1E FRAMES」**
> §18.1 Message Format（p.391）、§18.2 Details of Setting Data（p.392–395）、
> §18.4 Read and Write Device Memory（p.397–417）。手册文件在 `/tmp/opencode/sh080008.pdf`，
> 第 18 章文本已抽到 `/tmp/opencode/mc1e-ch18.txt`。
> 冲突时一律以手册为准。

## 0. 背景与目标

`mitsubishi-a1e`（A 兼容 1E **二进制**）已闭环。1E 在手册里同时定义了 **ASCII 形态**：
同一套命令、同一套软元件码、同一套点数上限，只是每个字段写成十六进制文本。
现场一部分 A 系列 / FX5 SLMP 1E 端口被工程工具配成 ASCII（通信设置里可选项），
二进制帧打过去是「连上了但永远无响应」——与 1E/3E 错配同一类故障。

目标：新增协议 `mitsubishi-a1e-ascii`（A 兼容 1E **ASCII**，TCP），
**复用**既有 `MitsubishiDaq` 的窗口切分、逐点解码、读改写、会话重连，
以及 3E ASCII 已经验证过的**数据表示转换**（字 4 hex 大端、位 1 字符）。
只新增一个 1E ASCII codec + 一条方言 + 从站 ASCII 分支 + 契约计数。

**协议数 23 → 24。**

> 纠正一条早期笔记：1E ASCII **没有** `STX`/`ETX`，也**没有**校验和、**没有**长度字段。
> 手册 §18.1 的「Header」指的是 **TCP/IP 头**（E71 模块自动加），不是 ASCII 控制码。
> 这一点与 1C（计算机链接，`ENQ`/`ACK`/`NAK`/`STX`/`ETX` + 和校验）完全不同：
> 1C 是串行、靠控制码划界；1E 是以太网、靠 TCP 流划界。两者不可互抄。

## 1. 范围

### 1.1 包含

- `Uic.Codec.Mitsubishi`：
  - 新增 `Mc1eAsciiCodec`（`IMcCodec`，`McEncoding.Ascii` + `McFrameKind.A1E` 专用）。
  - 新增 `Mc1eCodecs.For(McEncoding)`（1E 内部按编码选 codec，镜像 `McCodecs.For`）。
  - `McProtocols` 加一项 `mitsubishi-a1e-ascii`，方言 `(Mc1eProfiles.Melsec, Ascii, A1E)`。
  - 修正 `IMcCodec`/`Mc1eCodec` 里「1E 只有二进制」的注释：编码是独立维度，1E 两种都有。
- `Uic.Driver.Mitsubishi`：`MitsubishiBasics.Codec()` 的 `A1E` 分支改走 `Mc1eCodecs.For(Encoding)`。
- `Uic.Sim.Mitsubishi`：`McSlaveHandler.Handle1eAscii` + 从站 `A1E + Ascii` 模式的收帧。
- `Uic.Host/Program.cs`：注册 `new MitsubishiFactory(Mc1eProfiles.Melsec, McEncoding.Ascii, McFrameKind.A1E)`。
- 测试：`Mc1eAsciiCodecTests.cs`（黄金帧取自手册 p.397–409）、
  `Mc1eAsciiLoopbackTests.cs`（内置从站回环）、`McSlaveTests` 补 1E ASCII handler、
  `ContractTests` 协议数 23 → 24。

### 1.2 不包含（明确拒绝，不猜）

- **1E ASCII 的其它命令**：随机写 `04H`/`05H`、登录监视 `06H`–`09H`、
  扩展文件寄存器 `17H`–`1BH`/`3BH`/`3CH`、特殊功能模块缓冲 `0EH`/`0FH`。
  与 1E 二进制一致，只做批量读 `00H`/`01H` 与批量写 `02H`/`03H`。
- **位软元件的「字单位」读写**（1E 要求起始号 16 的倍数）：驱动的位区一律走位命令。
- **UDP**：本版只走 TCP。
- **软元件容量上限**：与 1E 二进制一致，不按型号做区间校验（型号差异交给结束码回答）。
- **远程密码 / 标签通信 / 4E 路由**：不属于 1E。

## 2. 帧口径（逐字节，出自手册第 18 章）

### 2.1 请求（ASCII）

| 字段 | 长度（字符） | 值 / 表示 | 手册出处 |
|---|---|---|---|
| 副头部 Subheader | 2 | `00` 位读 / `01` 字读 / `02` 位写 / `03` 字写（2 位大写 hex） | p.392 |
| PC 号 PC No. | 2 | 本站 `FF`；其它站 `01`–`40`（2 位大写 hex） | p.393 |
| ACPU 监视定时器 | 4 | `0000` 无限等待；`0001`–`FFFF` × 250 ms（4 位大写 hex） | p.394 |
| **软元件代码 Device code** | 4 | 见 §2.3（4 位大写 hex，**先发**） | p.397 |
| **起始软元件号 Device number** | 8 | 软元件号，不是字节偏移（8 位大写 hex，后发） | p.397 |
| 点数 Number of points | 2 | `01`–`FF`；`00` 表示 **256**（2 位大写 hex） | p.402 |
| 固定值 Fixed value | 2 | 恒 `00` | p.403/405 |
| 写数据 Write data | 位 `n` 字符 / 字 `4n` 字符 | 位每点 1 字符 `0`/`1`；字每字 4 位大写 hex（高字节在前） | p.402/407/409 |

请求头（到固定值为止）恒为 **24 字符**：`2 + 2 + 4 + 4 + 8 + 2 + 2`。
**没有长度字段、没有 `STX`、没有校验和**：整帧长度 = 24 + 写数据字符数。

> **ASCII 的字段顺序与二进制相反**：ASCII 是「软元件代码(4) → 软元件号(8)」，
> 二进制是「软元件号(4 小端) → 软元件代码(2 小端)」（p.397 明写「data order differs」）。
> 这是 1E ASCII 最容易被照抄二进制抄错的一处。

### 2.2 响应（ASCII）

| 情形 | 布局 |
|---|---|
| 正常（有数据） | 副头部（请求 + `80H`，2 字符）+ 结束码（2 字符）+ 读数据字符 |
| 正常（无数据，写命令） | 副头部 2 字符 + 结束码 2 字符 |
| 异常 | 副头部 2 字符 + 结束码 2 字符（结束码为 `5B` 时再跟 2 字符异常码） |

响应头（副头 + 结束码）恒为 **4 字符**。**没有长度字段、没有 `ETX`**，
所以驱动必须**按请求推算**要读多少字符：

```
endCode != 0        → body = (endCode == 0x5B ? 2 : 0)          # 异常码 2 字符
endCode == 0        → body = 读：位 ⌈n/2⌉×2、字 4n；写：0
```

先读 4 字符（副头 + 结束码）再按上式读剩余，是 1E ASCII 唯一安全的收帧方式。

> **奇数点位的位读会补 1 个 dummy `30H`（`'0'`）**（p.403 明写：3 点读回 4 个字符，
> 最后一个字节是 dummy）。所以位读的响应数据字符数 = `⌈n/2⌉×2`（偶数化）。
> 字读每字恒 4 字符，不存在这个补齐。

### 2.3 软元件码（1E ASCII，4 位大写 hex）

与 1E 二进制同一张表（`Mc1eProfiles.Melsec`，手册 p.398），只是码从「2 字节小端」变成
「4 位大写 hex 文本」。数值不变：

| 软元件 | 码 | ASCII 文本 | 类型 | 编号进制 |
|---|---|---|---|---|
| `X` 输入 | `5820H` | `5820` | 位 | 十六进制 |
| `Y` 输出 | `5920H` | `5920` | 位 | 十六进制 |
| `M` 内部继电器（含 L/S） | `4D20H` | `4D20` | 位 | 十进制 |
| `F` 报警器 | `4620H` | `4620` | 位 | 十进制 |
| `B` 链接继电器 | `4220H` | `4220` | 位 | 十六进制 |
| `TN` 定时器当前值 | `544EH` | `544E` | 字 | 十进制 |
| `TS` 定时器触点 | `5453H` | `5453` | 位 | 十进制 |
| `TC` 定时器线圈 | `5443H` | `5443` | 位 | 十进制 |
| `CN` 计数器当前值 | `434EH` | `434E` | 字 | 十进制 |
| `CS` 计数器触点 | `4353H` | `4353` | 位 | 十进制 |
| `CC` 计数器线圈 | `4343H` | `4343` | 位 | 十进制 |
| `D` 数据寄存器 | `4420H` | `4420` | 字 | 十进制 |
| `W` 链接寄存器 | `5720H` | `5720` | 字 | 十六进制 |
| `R` 文件寄存器 | `5220H` | `5220` | 字 | 十进制 |

表本身**原样复用** `Mc1eProfiles.Melsec`：ASCII 与二进制的差别只在「码怎么写」，
不在「有哪些区、是什么码」。没有 `ZR`/`SD`/`SM`/`SW`/`Z`/`V`/`DX`/`DY`/`SB`。

### 2.4 数据表示（ASCII vs 二进制，语义相同、线上不同）

| 数据 | 二进制（规范字节） | ASCII（文本） |
|---|---|---|
| 字 | 每字 2 字节**小端**（`1234H` → `34 12`） | 每字 4 字符**大端**（`1234H` → `"1234"`） |
| 位 | 2 点/字节，首点高 4 位 | 每点 1 字符，`'0'`=OFF / `'1'`=ON |

这与 3E ASCII **完全一致**，因此直接复用 `McAsciiCodec.DataToText`/`TextToData`：
codec 内部把 ASCII 文本转成**二进制规范字节**（字小端、位 2 点/字节）再交给驱动，
下游 `McWords`/`ValueCodec`/窗口切分/逐点解码**一行不改**。

### 2.5 每帧点数上限（与 1E 二进制一致，手册附录 5，p.470）

| 命令 | 上限 |
|---|---|
| `00` 位批量读 | 256 点 |
| `01` 字批量读（字软元件） | 256 点 |
| `02` 位批量写 | 256 点 |
| `03` 字批量写（字软元件） | 256 点 |

点数占 2 字符，`256` 必须编码成 `"00"`（与二进制 `00H` 同义）。

## 3. 设计

### 3.1 编码进入方言（不再把 1E 写死成二进制）

```csharp
public const string MitsubishiA1eAscii = "mitsubishi-a1e-ascii";

Table 加一行：
(MitsubishiA1eAscii, new McDialect(Mc1eProfiles.Melsec, McEncoding.Ascii, McFrameKind.A1E)),
```

`McEncoding` 的语义本来就该是「二进制 / ASCII 文本」这一维，与帧代际正交。
之前 1E 只有二进制，是因为只实现了二进制；现在补上 ASCII，**不新增枚举值**：
方言三元组 `(Mc1eProfiles.Melsec, McEncoding.Ascii, McFrameKind.A1E)` 唯一标识它，
`ToProtocol(McDialect)` 按三元组匹配，不会与 3E ASCII（`McProfiles.Melsec, Ascii, Qna3E`）撞车。

### 3.2 codec 选择

```csharp
// Mc1eCodecs：1E 内部按编码选 codec（镜像 McCodecs.For）
public static class Mc1eCodecs
{
    public static IMcCodec For(McEncoding encoding) =>
        encoding == McEncoding.Ascii ? Mc1eAsciiCodec.Instance : Mc1eCodec.Instance;
}

// MitsubishiBasics.Codec()
McFrameKind.A1E => Mc1eCodecs.For(Encoding),
```

**不能**让 `A1E` 落到 `McCodecs.For(Encoding)`：那会把 1E ASCII 错选成 3E ASCII
（`McAsciiCodec`，18 字符头、有长度字段），收帧方式完全不同。

### 3.3 `Mc1eAsciiCodec`（新 codec，不复用 `McAsciiCodec`）

```csharp
public sealed class Mc1eAsciiCodec : IMcCodec
{
    public static Mc1eAsciiCodec Instance { get; } = new();
    public McEncoding Encoding => McEncoding.Ascii;
    public string Protocol => McProtocols.MitsubishiA1eAscii;
    public int HeaderLength => ResponseHeaderLength;         // 4（副头 2 + 结束码 2）
    public int MaxReadWords/MaxReadBits/MaxWriteWords/MaxWriteBits => Mc1eConstants.MaxPoints; // 256
    ...
}
```

- `RequestHeaderLength = 24`、`ResponseHeaderLength = 4`。
- `WireDataLength(count, bits) = 2 * McWords.DataBytes(count, bits)`：
  位 = `⌈n/2⌉×2`（**含奇数点补齐**，正好等于读响应字符数），字 = `4n`。
- `BuildRead/BuildWrite`：
  - 复用 `McGuards.GuardRange`（范围 / 位字错配 / 256 上限）——与二进制同一套拒绝；
  - 组 24 字符头：`副头(2) + PC(2) + 定时器(4) + 码(4) + 号(8) + 点数(2) + 固定(2)`；
    点数字段用 `Mc1eConstants.EncodePoints(count)` → `WriteHex(2)`；
  - 写数据用 `McAsciiCodec.DataToText`（位 `n` 字符、字 `4n` 字符），再 `ASCII.GetBytes`。
- `ResponseBodyLength(header, expectedDataBytes)`：
  - `header` = 4 字符：副头 2 + 结束码 2；先校验副头落在 `80`–`83`（否则说明端口说的是另一代帧）；
  - 结束码 `00` → 返回 `expectedDataBytes`（= 字符数）；`5B` → 返回 `2`（异常码 2 字符）；
    其余 → 返回 `0`。
- `ParseRead(frame, count, bits)`：
  - 校验副头（位读 `80`、字读 `81`）、结束码（`Mc1eEndCode.ThrowIfFailed`）；
  - 数据字符数必须等于 `WireDataLength(count, bits)`（位读含补齐）；
  - 位读只取前 `count` 个字符（丢掉 dummy）→ `McAsciiCodec.TextToData`。
- `ParseWrite(frame)`：
  - 校验副头（`82`/`83`）、结束码、**不接受任何数据**；
  - `Mc1eEndCode.Classify`（与 1E 二进制同一张 1 字节结束码表）。

**为什么不复用 `McAsciiCodec`**：3E ASCII 有 18 字符头、头里有长度字段、副头是 `5000`/`D000`、
软元件码 1 字节、点数 4 字符；1E ASCII 是 24 字符头、无长度字段、副头是 `00`/`80`、
软元件码 4 字符、点数 2 字符。两者只有「数据表示转换」这一层相同，而那层是静态工具方法。

### 3.4 驱动

`MitsubishiDaq` **零改动**：它只面对 `IMcCodec`，收帧走 `HeaderLength` +
`ResponseBodyLength` + `expectedDataBytes`。1E ASCII 的 `HeaderLength=4`、
`ResponseBodyLength` 按结束码算，与 1E 二进制的结构同构（只是 1 字节 → 2 字符）。

### 3.5 内置从站

`McTcpSlaveServer` 的 `A1E` 模式按编码分派：

- `_headerLength`：`A1E + Ascii` → 24 字符；`A1E + Binary` → 12 字节。
- `ReadFrameAsync`：`A1E + Ascii` 时从 2 字符命令 + 2 字符点数算写数据长度
  （`02` → `n` 字符、`03` → `4n` 字符；读命令 0）。
- `McSlaveHandler.Handle1eAscii`：解析 24 字符头 → 语义判定复用同一个 `Execute` →
  组 4 字符响应头 + 数据（位读奇数点补 `'0'`）。端码非零 / 无法服务仍用断链表达
  （内置从站没有模块错误码表，与 `Handle1e` 一致）。

## 4. 测试

| 层 | 用例 | 断言要点 |
|---|---|---|
| 黄金帧 | `a1e-ascii/read_bit_request_frame` | 头 `00FF0010` + `4D20` `00000064` `0C` `00`（p.404 M100 十二点） |
| 黄金帧 | `a1e-ascii/read_bit_response_packs` | `80` `00` `101010101010` → M100=1、M101=0… |
| 黄金帧 | `a1e-ascii/read_bit_odd_count_pads` | 3 点读回 4 字符 `1010`，只取前 3 |
| 黄金帧 | `a1e-ascii/write_word_request_frame` | 头 `03FF0010` + `4420` `00000064` `03` `00` `1234` `9876` `0109`（p.409） |
| 黄金帧 | `a1e-ascii/write_bit_request_frame` | 头 `02FF0010` + `4D20` `00000032` `0C` `00` `011101000001`（p.408） |
| 黄金帧 | `a1e-ascii/read_word_response_decodes` | `81` `00` `123498760109` → 三字小端规范字节 |
| 黄金帧 | `a1e-ascii/points_256_encodes_zero` | 256 点 → 点数域 `"00"` |
| 黄金帧 | `a1e-ascii/over_256_points_is_rejected` | 257 点 → `Address`，消息点名 256 |
| 黄金帧 | `a1e-ascii/response_length_has_no_length_field` | `ResponseBodyLength` 只由结束码与请求点数决定 |
| 黄金帧 | `a1e-ascii/abnormal_end_code_5b` | `81` `5B` `10` → `Address`，保留 `0x5B` 与 `PC number` |
| 黄金帧 | `a1e-ascii/subheader_must_match_the_command` | 字读 `81` 不能答位读 |
| 表 | `a1e-ascii/device_table_matches_binary` | 同一 `Mc1eProfiles`，码文本 = 4 位 hex |
| 从站 | `a1e-ascii/slave_handler_round_trip` | handler 直接对字节：请求 → 响应逐字符 |
| 回环 | `a1e-ascii/read_word_registers` | D100/D101 经真 TCP 回环 |
| 回环 | `a1e-ascii/read_bit_devices` | M100..M111 十二点 |
| 回环 | `a1e-ascii/write_word_then_read_back` | 写后读回 |
| 回环 | `a1e-ascii/write_bit_toggles_only_that_bit` | 只改目标位 |
| 回环 | `a1e-ascii/read_exactly_256_points_fits_one_frame` | 256 点单帧 |
| 回环 | `a1e-ascii/window_splits_at_256` | 300 点切两窗 |
| 回环 | `a1e-ascii/encoding_separates_sessions` | 1E 二进制 vs 1E ASCII 两条会话 |
| 契约 | `contract/drivers_expose_registered_protocols` | 24 个协议，含 `mitsubishi-a1e-ascii` |

## 5. 交付顺序

1. spec（本文）→ 2. plan → 3. codec + 方言表 + 注释修正 → 4. 驱动分派 + 工厂注册 →
5. 内置从站 1E ASCII → 6. 黄金帧/回环/契约用例 → 7. 文档统计同步。
每个 Task 独立扰动（改坏 → 只跑相关用例确认 FAIL → 还原，sha256 校验逐字节回到原样），
build 退出码必须为 0，一任务一中文提交，不 push。
