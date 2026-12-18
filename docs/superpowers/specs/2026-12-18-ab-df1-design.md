# 子项目 · Allen-Bradley DF1 全双工主站驱动设计

## 0. 背景与目标

`plc-vendor-gap-assessment.md` 把 ThingsGateway 的「AB DF1」一页列在 B 档（简单 ASCII 串行、
一问一答）。它是罗克韦尔 SLC 500 / SLC 5/03 / 5/04 / MicroLogix 的串口协议：串行链路上
`DLE STX … DLE ETX` 划界、和校验（或 CRC-16）、`DST/SRC` 站号、`TNS` 事务号，
应用层是 PCCC（命令 + 功能码 + 地址）。

本仓库已有 AB 的 `ethernet-ip-cip`（CIP 栈），但那是以太网；DF1 是**串行/串口服务器**
路径，两者没有可复用的帧层。落地后 AB 的剩余缺口只剩 PCCC 的其它命令族与 CSP。

**依据**：《DF1 Protocol and Command Set Reference Manual》，Publication 1770-6.5.16，
October 1996（Rockwell）。本文所有帧布局、字段取值、上限与示例都出自该手册，
页码为手册印刷页码。

**目标**：新增协议名 `ab-df1`（全双工、串口或串口服务器转 TCP），实现
**protected typed logical read/write with three address fields**（`0F/A2`、`0F/AA`）
这一对命令——SLC 家族读写的实际主力；地址按 SLC 的 `file:element[/bit]` 形态。

**非目标**（明确报错，不静默降级）：

- **半双工 / 多点轮询**（`DLE SOH` + `STN` 头、`DLE ENQ … BCC` 轮询、`DLE EOT` 应答，
  p.2-7、p.5-2）：本版只做点对点全双工。
- PLC-5 的 `word range read/write`（`0F/01`、`0F/00`）与 PLC-3 扩展地址
  （p.13-5..13-8）：那是另一套寻址编码。
- PLC-5 逻辑二进制 / 逻辑 ASCII 地址（p.13-11..13-15）：`0F/A2` 的三地址字段是
  SLC 口径，PLC-5 不吃。
- PLC-2 的 `unprotected read/write`（`01`/`08`，p.7-31/7-32）与 PCCC 兼容文件（CIF）。
- `0F/A7`/`0F/AF`（protected typed **file** read/write，按 Tag/Offset 的文件号形态）。
- `typed read/write`（`0F/68`/`0F/67`）、`read-modify-write`（`0F/26`/`0F/79`）、
  所有 `06/*` 诊断类命令。
- 位软元件的 `.EN`/`.DN`/`.TT` 后缀：手册只钉住定时器/计数器子元素
  `00 = control / 01 = preset / 02 = accumulated`（p.13-12），**没有**给出控制字里
  各状态位的位号；本版只把控制字当 `uint16` 读写，位号交给点表自己做。
- `S`（status，`0x84`）、`R`（control，`0x88`）、`ST`（string，`0x8D`）、
  `A`（ASCII，`0x8E`）、`BCD`（`0x8F`）文件类型；`I:`/`O:` 槽位地址。
- 「重复报文检测」的关闭开关（p.4-4）：从站侧行为，主站只需保证 `TNS` 递增。

## 1. 协议口径（依据 1770-6.5.16）

### 1.1 链路层（全双工，p.5-3）

```
DLE STX | 应用层报文 | DLE ETX | BCC(1) 或 CRC(2)
```

| 符号 | 值 | 说明 |
|---|---|---|
| `DLE` | `10` | 转义字节；数据里出现 `10` 必须发 `10 10`（p.5-4） |
| `STX` | `02` | 帧起 |
| `ETX` | `03` | 帧止 |
| `ACK` | `10 06` | 链路层确认（收到一帧） |
| `NAK` | `10 0F` | 链路层否认（校验错 / 收不下） |
| `ENQ` | `10 05` | 「请重发上一次响应」 |
| `EOT` | `10 04` | 半双工轮询应答，本版只识别不处理 |

**BCC**（p.5-4）：`DLE STX` 与 `DLE ETX` 之间全部应用层字节（含 `DST`/`SRC`）按
模 256 求和，取二进制补码（`0x100 - sum`）。`10` 数据只算**一个**字节。
BCC 本身等于 `10` 时**不做** `DLE` 转义（p.5-4「send it as 10 and not 10 10」）。

**CRC-16**（p.5-6）：多项式 `X^16 + X^15 + X^2 + X^0`（反向式 `0xA001`），初值 0，
覆盖「链路层数据字节 + `ETX`」（全双工不含 `DLE`/`STX`、不含校验位置），**低字节先发**。
手册在 p.5-7 给了专门用来验算法的帧：

```
10 02 07 11 41 00 53 B9 00 00 00 00 00 00 00 00 00 00 00 00 10 03 6B 4C
      └────────────── 覆盖范围（报文 + ETX）──────────────┘ CRC=0x4C6B → 发 6B 4C
```

p.14-2 行监视例子里主站帧与从站帧标了**同一个** `CF 40`，而两帧报文不同，用 p.5-6
的算法也复算不出 `0x40CF`——那一页的校验值不可信，本版不拿它当向量。

**收发时序**（p.4-5）：主站发帧 → 等 `DLE ACK`（或 `DLE NAK`）。收到 `NAK` 重发，
最多 3 次；超时则发 `DLE ENQ` 请对端重发上次响应，最多 3 次。从站回包同样是一帧
`DLE STX … DLE ETX 校验`，主站收到后必须回 `DLE ACK`。超时约 1 s（p.14-5）。

### 1.2 应用层报文（p.6-3）

```
请求  DST | SRC | CMD | STS | TNS(2) | FNC | 命令私有字段
响应  DST | SRC | CMD|0x40 | STS | TNS(2) | [EXT STS] | 数据
```

- `DST`/`SRC`：0–254（`0`–`376` 八进制，p.6-4）。`SRC = 0` 时由接口模块换成自己的
  节点号；响应的 `DST` 因此是**模块节点号**，不保证等于 0。
- `CMD`：`0x0F`（受保护命令组）；响应 `0x4F`。
- `STS`：命令里恒为 `0`；响应里 `0x00` 成功，高半字节是远端错、低半字节是本地错
  （p.8-2/8-3）。`STS = 0xF0` 时**紧跟一个 `EXT STS`** 字节（p.6-6）。
- `TNS`：2 字节，低字节先发；每条命令递增，响应必须原样回显（p.6-3）。

### 1.3 本版实现的两条命令

| 命令 | CMD | FNC | 请求字段 | 响应 |
|---|---|---|---|---|
| protected typed logical read（三地址） | `0F` | `A2` | `Size` + 文件号 + 文件类型 + 元素号 + 子元素号（p.7-17） | `4F` + `STS` + `TNS` + `[EXT STS]` + 数据 |
| protected typed logical write（三地址） | `0F` | `AA` | 同上 + 数据（p.7-18） | `4F` + `STS` + `TNS` + `[EXT STS]` |

地址字段编码（p.7-17）：

- `Size`：**字节数**（不含地址字段本身），单字节。
- 文件号 / 元素号 / 子元素号：0–254 直接 1 字节；**≥255 时该字段写 `FF`，再跟 2 字节
  低字节先**（同一页）。
- 文件类型码（p.7-17）：`84` status、`85` bit、`86` timer、`87` counter、`88` control、
  `89` integer、`8A` floating point、`8B` output、`8C` input、`8D` string、`8E` ASCII、
  `8F` BCD。
- 数据：**小端**——低字先、字内低字节先（p.13-17 的 PLC-5 类型读示例，SLC 的
  `0F/A2` 同构；p.7-31 同口径「data bytes are transferred low byte first」）。

### 1.4 每帧上限

`0F/A2` / `0F/AA` 的数据区上限按处理器（p.7-17/7-18）：

| 处理器 | 读 | 写 |
|---|---|---|
| SLC 5/03、5/04（DF1，无 IP） | 236 字节 | 234 字节 |
| SLC 500、5/01、5/02 | 82 字节 | 82 字节 |
| MicroLogix 1000 | 见 `0F/A7` 的 0–248 / 0–241（p.7-16），本版不单独建模 | 同左 |

本版缺省取 **236 / 234**（SLC 5/03+），并用设备标签 `maxReadBytes` / `maxWriteBytes`
允许下调（SLC 500/5/01/5/02 填 82）。`Size` 是单字节，所以上限还受 255 约束。

### 1.5 寻址

SLC 的 `file:element[/bit]`（p.13-12 的子元素表、p.7-17 的地址字段）：

| 地址 | 文件类型 | 元素宽度 | 说明 |
|---|---|---|---|
| `N7:0` | `0x89` integer | 2 字节 | 整数文件，`/bit` 取该字的位（读改写） |
| `F8:0` | `0x8A` float | 4 字节 | 浮点文件，低字先、字内低字节先 |
| `B3:0` | `0x85` bit | 2 字节 | 位文件的**整字**（16 位）；`B3:0/5` 取第 5 位 |
| `T4:0` / `.PRE` / `.ACC` | `0x86` timer | 6 字节（3 字） | 子元素 `0/1/2` = 控制字 / 预置值 / 当前值 |
| `C5:0` / `.PRE` / `.ACC` | `0x87` counter | 6 字节（3 字） | 同上 |

子元素号在 `0F/A2` 里是**字**序号：定时器的 `PRE` = 元素号 × 3 + 1，`ACC` = × 3 + 2。
位访问（`/bit`）不走上线的子元素字段——手册没有给「位文件 + 子元素 = 位号」的定义，
所以**读整个字、在驱动侧取位**，写走读-改-写（与 MC 的字软元件 `.bit` 同一策略）。

## 2. 实现落点

| 层 | 新文件 | 职责 |
|---|---|---|
| 帧 | `Uic.Codec.Df1/Df1Constants.cs` | 控制码、上限、协议名 `ab-df1` |
| 帧 | `Uic.Codec.Df1/Df1Frame.cs` | 组帧/拆帧：`DLE` 转义、BCC/CRC、`DLE ACK/NAK/ENQ` 识别（状态机 `Df1LinkParser`） |
| 报文 | `Uic.Codec.Df1/Df1Packet.cs` | `DST/SRC/CMD/STS/TNS/FNC/地址/数据` 编解码，`STS`/`EXT STS` 解析 |
| 地址 | `Uic.Codec.Df1/Df1Address.cs` | `file:element[/bit|.sub]` 解析 + 区间/类型校验 + 字节偏移 |
| 命令 | `Uic.Codec.Df1/Df1Commands.cs` | `0F/A2`、`0F/AA` 的请求/响应构造 |
| 错误 | `Uic.Codec.Df1/Df1Status.cs` | `STS`/`EXT STS` → `ErrorKind` + 可读消息 |
| 驱动 | `Uic.Driver.Df1/Df1Basics.cs` | 标签（`stationNo`/`srcNo`/`checksum`/`retries`/`timeoutMs`/`probeAddress`/上限）+ 串口/TCP 视图 |
| 驱动 | `Uic.Driver.Df1/Df1Daq.cs` | 会话、ACK/NAK/ENQ 时序、读窗口、逐点解码、写与读-改-写 |
| 驱动 | `Uic.Driver.Df1/Df1Factory.cs` | 注册 `ab-df1` |
| 从站 | `Uic.Sim.Df1/Df1Slave.cs` | 纯函数 `Df1SlaveHandler` + `Df1StreamSlave`（pty 回环用） |
| 装配 | `Uic.Host/Program.cs` | 注册 `Df1Factory`（协议数 28 → 29） |

帧层与驱动分开的理由与 1C 相同：`DLE` 转义 + 校验和是纯函数，可以逐字节比对；
时序（ACK/NAK/ENQ、超时、重发）留在驱动里，用 pty 回环覆盖。

## 3. 驱动行为

- **探活**：读 `probeAddress`（缺省 `N7:0`）2 字节。**收到校验正确的响应即算链路通**，
  即使 `STS` 非零（例如该 PLC 没有 N7 文件）——探活验的是链路，点级错误留给点表。
- **承载**：`transport: serial`（`channel.serial`）或 `transport: tcp`（串口服务器）。
  串口按路径复用（一条 RS-485 上多台 SLC），事务互斥与 3.5 字符帧间隔挂在总线上。
- **标签**：

  | 标签 | 缺省 | 范围 | 说明 |
  |---|---|---|---|
  | `stationNo` | `1` | 0–254 | `DST`，PLC 通道 0 的 DF1 节点号 |
  | `srcNo` | `0` | 0–254 | `SRC`，0 = 由接口模块填自己的节点号 |
  | `checksum` | `bcc` | `bcc`/`crc` | 模块侧设置（SLC 通道 0 的「校验」选项） |
  | `retries` | `3` | 1–10 | `NAK` 重发与 `ENQ` 次数上限（手册缺省 3） |
  | `timeoutMs` | `1000` | 50–60000 | 单步（等 ACK / 等回包）超时；手册写「约 1 s」 |
  | `maxReadBytes` | `236` | 2–250 | 单帧读上限 |
  | `maxWriteBytes` | `234` | 2–250 | 单帧写上限 |
  | `probeAddress` | `N7:0` | — | 探活地址 |

- **读窗口**：同一文件、同一文件类型、字节区间首尾相接的点合成一窗（空洞另起一窗），
  窗口字节数不超 `maxReadBytes`；逐点按「字节偏移 + 字节长度」切片，按元素**整段反转**
  后交给 `ValueCodec`。DF1 没有字节序选项（数据区固定小端），所以驱动固定传
  `DataFormat.DCBA` 并忽略点位/设备的 `byteOrder`——与 `ethernet-ip-cip` 的做法一致：
  留着缺省 `ABCD` 会把 `0x1234` 读成 `0x3412`，而数值仍然「看起来正常」。
- **写**：整窗写（`0F/AA`，`Size` = 字节数）；`/bit` 走读-改-写，非原子，
  与 MC 的 `.bit` 同一风险说明。
- **TNS**：每个请求递增（回绕到 1），响应必须回显，否则按 `Protocol` 错处理。

## 4. 黄金帧（手册原文 + 自算，逐字节钉住）

| 场景 | 帧 | 出处 |
|---|---|---|
| 链路层 BCC 示例 | `10 02 08 09 06 00 02 04 03 10 03 E0` | p.5-5，sum=`0x20` |
| `DLE` 转义 + BCC | `10 02 08 09 06 00 10 10 04 03 10 03 D2` | p.5-5，`10` 只算一次，sum=`0x2E` |
| 链路层 CRC-16 校验帧 | `10 02 07 11 41 00 53 B9 00 00 00 00 00 00 00 00 00 00 00 00 10 03 6B 4C` | p.5-7「validate your CRC routine」，CRC=`0x4C6B` 低字节先 |
| 全双工 unprotected read 请求（`CMD=01`，本版不实现） | `10 02 09 00 01 00 01 00 11 00 02 10 03 E2` | p.14-3 |
| 其响应（`DST=0A`，`SRC=09`，`CMD=41`） | `10 02 0A 09 41 00 01 00 FF FF 10 03 AD` | p.14-3 |

自算帧（字段布局按 §1.3，`DST=01`、`SRC=00`）：

| 场景 | 帧 |
|---|---|
| 读 `N7:0` 1 字，`TNS=0x0102` | `10 02 01 00 0F 00 02 01 A2 02 07 89 00 00 10 03 B9` |
| 其响应（数据 `34 12` = `0x1234`） | `10 02 01 00 4F 00 02 01 34 12 10 03 67` |
| 写 `N7:0` = `0x1234`，`TNS=0x0103` | `10 02 01 00 0F 00 03 01 AA 02 07 89 00 00 34 12 10 03 6A` |
| 写响应 | `10 02 01 00 4F 00 03 01 10 03 AC` |
| 读 `T4:0.PRE`（子元素 1） | `10 02 01 00 0F 00 05 01 A2 02 04 86 00 01 10 03 BB` |

## 5. 错误处理与边界

| 场景 | 处理 |
|---|---|
| `stationNo`/`srcNo` > 254、`checksum` 非 `bcc`/`crc`、上限越界 | Unsupported，构造期点名标签与范围 |
| 表外文件类型（`S`/`R`/`ST`/`A`/`BCD`/`I:`/`O:`） | Address，列出支持的类型 |
| 定时器/计数器缺子元素、或写了 `T4:0.EN` | Address，说明只有 `0`/`.PRE`/`.ACC` 与位号未定义 |
| `/bit` 位号 > 15 | Address |
| 元素号/文件号越界（> 65535） | Address |
| 坏 BCC/CRC、缺 `DLE ETX`、非法转义、`TNS` 不回显、`CMD` 不是 `4F` | Protocol |
| `STS != 0`（含 `EXT STS`） | Protocol（远端拒绝）/ Permission（`0x60` 保护、`0xB0` 特权）/ Address（`0x50` 寻址） |
| `NAK` 超过 `retries`、等 ACK 超时超过 `retries` | Timeout |
| 对端断链 / TCP 关闭 | Connection |

## 6. 测试纪律

- 每处新增断言做独立扰动验证（改坏 → 只跑相关用例确认 FAIL → 还原，sha256 校验）。
- build 退出码 0；用例只增不删；`ContractTests` 协议数 28 → 29。
- 帧布局对照 1770-6.5.16 逐字节确认；未确认区域明确拒绝（见 §0 非目标）。

## 7. 交付物清单

1. `Uic.Codec.Df1`：帧层（`DLE`/BCC/CRC/状态机）、报文、地址、命令、状态映射。
2. `Uic.Driver.Df1`：标签与校验、会话与 ACK/NAK/ENQ、读窗口、写与读-改-写。
3. `Uic.Sim.Df1`：纯函数从站 + 流式从站（pty 回环）。
4. 装配：`Program.cs` 注册 `ab-df1`。
5. 测试：报文级（黄金帧/转义/CRC/地址/状态/上限）+ pty 与 TCP 回环。
6. 文档：协议数 29、缺口评估页 ❌→✅、配置节、可追溯性、实现说明、测试基线。
