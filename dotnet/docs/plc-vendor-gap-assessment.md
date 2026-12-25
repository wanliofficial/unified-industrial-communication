# PLC 厂商协议缺口评估（对照 ThingsGateway 文档）

> 评估对象：[`runtime.thingsgateway.cn/docs/collection/plugins/plc/`](https://runtime.thingsgateway.cn/docs/collection/plugins/plc/)
> 的「03 数据采集 → 协议插件配置 → PLC 与控制器」章节，**20 个厂商组 / 51 个协议页**（2026-12 快照）。
> 对照基线：本仓库 `net10-beta`，驱动清单以 `src/Uic.Host/Program.cs` 的 `CreateDaqs` 为准（29 个协议）。
>
> 结论先行：**51 页里真正落地的有 26 页（26 个协议/映射各 1 页），2 页是「协议族已在、变体没做」，
> 剩下 23 页没实现——其中 9 个厂商（11 页）一个字节都没落地。**
> 其中「同一帧换编码」的变体（汇川 CIP）成本最低，应该在写新厂商
> 之前先吃掉；「同一帧换软元件表」的变体（基恩士 MC ×2、松下 MC）已随 MC profile 化一次吃完；
> 「同一份 Modbus 报文换地址表」的四页（台达 / 汇川 / 信捷 / 麦格米特）已按设备标签 `profile` 落地（§3.5）。
> EDPF-NT 与 DL-EN1/SR-2000 不是「缺驱动」，是**采集模型对不上**（见 §4 的 D 档）。

与 [snet-integration-assessment.md](snet-integration-assessment.md) §3.4 的分工：那份按 Snet 的
NuGet 包目录对齐（含仪表规约、中间件、数据库），这份按 ThingsGateway 的 PLC 厂商页对齐，
只回答「PLC 与控制器」这一章。**两份文档冲突时以代码为准**，改动任一份都要同步另一份的统计口径。

## 1. 口径

状态三档，与 [protocol-status.md](protocol-status.md) 的「已实现 / 部分实现 / 未实现」对齐：

| 状态 | 含义 |
|---|---|
| ✅ | 该页描述的帧格式与地址形态已落地，有黄金帧 + 主站↔内置从站回环 |
| ◐ | 协议族已在，但该页的帧编码 / 承载 / 软元件表没做 |
| ❌ | 该厂商一个字节都没实现 |

**「一页」不等于「一个协议」**，这是本文最重要的一条口径：

- 三菱 9 页里，`MC 3E Binary / MC 3E ASCII / MC 1E Binary / MC 1E ASCII / MC R Binary` 是同一批
  `0x0401`/`0x1401` 批量读写命令的**五种帧编码**，软元件表还有重叠；`FX Links / FX Serial / A3C`
  才是三套独立的串行报文；`三菱 CIP` 又是另一族（4CH/4DH 符号标签）。
- 基恩士 6 页里，`MC Binary / MC ASCII` 复用三菱 3E 的帧层，只换软元件表（已落地）；`DL-EN1`
  （传感器命令）与 `SR-2000`（读码器触发）根本不是 PLC 轮询。
- 台达 / 汇川 / 信捷 / 麦格米特 的「Modbus」页**不是新协议**，是同一份 Modbus 报文上的
  **厂商逻辑地址映射**（`D100` → 保持寄存器偏移）；已按设备标签 `profile`（8 档）落地（§3.5）。

所以工作量按「帧格式」估，不按「页」估。

## 2. 全量矩阵

### 2.1 按厂商汇总

| 厂商 | 页数 | 状态 | 本项目对应 | 尚缺 |
|---|---|---|---|---|
| 倍福 Beckhoff | 1 | ✅ | `ads` | 仅差 UDP 承载、订阅、符号浏览、AMS 路由表 |
| 丰炜 Vigor | 1 | ❌ | — | VS Computer Link（串口 + 透明 TCP） |
| 富士电机 Fuji | 3 | ❌ | — | Command Setting（二进制 TCP）、SPB（ASCII 串口）、SPH（Ethernet Loader） |
| 国能智深 EDPF-NT | 1 | ❌ | — | UDP 单向接收（**采集模型对不上**，见 §5） |
| 横河 Yokogawa | 1 | ❌ | — | FA-M3 二进制上位链接（TCP 12291） |
| 汇川 Inovance | 4 | ◐ | `ethernet-ip-cip`（connected）+ `modbus-*`（profile）+ `inovance-computer-link` | EasyNet |
| 基恩士 Keyence | 6 | ◐ | `keyence-mc-3e` / `keyence-mc-3e-ascii` | 旧 KV、Nano Upper Link、DL-EN1、SR-2000（MC 名之外的工程名别名不做） |
| 捷太格特 TOYOPUC | 1 | ❌ | — | 计算机链接（TCP，字/位按十六进制） |
| 罗克韦尔 AB | 6 | ◐ | `ethernet-ip-cip` / `ab-df1` | CSP Ethernet（TCP 2222）、CIP `Execute PCCC`（0x1F） |
| 麦格米特 Megmeet | 1 | ✅ | `modbus-*`（profile: megmeet-mc） | 其余软元件区基址未公布（明确拒绝） |
| 欧姆龙 Omron | 5 | ✅ | `fins` / `omron-cip` / `omron-hostlink` | — |
| 三菱 Mitsubishi | 9 | ◐ | `mitsubishi-mc-3e` / `mitsubishi-mc-3e-ascii` / `mitsubishi-mc-4e` / `mitsubishi-a1e` / `mitsubishi-a1e-ascii` / `mitsubishi-1c` | A3C、FX Serial 编程口、三菱 CIP |
| 松下 Panasonic | 2 | ◐ | `panasonic-mc-3e` | MEWTOCOL-COM/DAT（另属 ASCII 族）、FP0R 串口；MC 仅二进制 |
| 台达 Delta | 1 | ✅ | `modbus-*`（profile: delta-dvp / delta-as300） | — |
| 西门子 Siemens | 3 | ✅ | `s7` / `siemens-fetch-write` / `siemens-ppi` | — |
| 信捷 Xinje | 2 | ◐ | `modbus-*`（profile） | 内部 TCP 24 位地址 |
| 永宏 Fatek | 1 | ❌ | — | 标准 ASCII 协议（Port0/2） |
| CIMON | 1 | ❌ | — | 专用以太网协议（TCP/UDP，WORD 区） |
| GE | 1 | ❌ | — | SRTP（TCP 18245） |
| LS Electric | 1 | ❌ | — | Cnet / Fast Ethernet XGT（TCP 2004 / UDP 2005） |
| **合计** | **51** | **5 ✅ / 6 ◐ / 9 ❌ 厂商** | | **22 页全缺** |

> 统计口径：**按页**算 ✅ 27 页（ADS、FINS、MC 3E Binary、MC 3E ASCII、MC 1E Binary、MC 1E ASCII、MC R Binary、FX Links、
> 汇川 Computer Link、
> Keyence MC Binary、Keyence MC ASCII、松下 MC、S7、Siemens Fetch/Write、Siemens PPI、Logix CIP、ControlLogix CIP、
> Micro CIP、AB DF1、欧姆龙 CIP、欧姆龙 Connected CIP、欧姆龙 Host Link、欧姆龙 Host Link C-Mode、台达 Modbus、
> 汇川 Modbus、信捷 Modbus、麦格米特 Modbus），
> ◐ 2 页（汇川 Connected CIP + AB PCCC），❌ 22 页。**按厂商**算倍福 / 台达 / 麦格米特 / 欧姆龙 / 西门子 5 家是 ✅；
> 汇川 / 基恩士 / AB / 三菱 / 松下 / 信捷 6 家是 ◐；丰炜 / 富士 / 智深 / 横河 /
> TOYOPUC / 永宏 / CIMON / GE / LS 9 家一页都没有。厂商列的 ❌ 指「该厂商一页都没落地」。

### 2.2 页级明细

| 厂商 | 协议页（TG 插件名） | 帧 / 承载 | 状态 | 本项目对应 |
|---|---|---|---|---|
| 倍福 | Beckhoff ADS | AMS/TCP 48898 | ✅ | `ads`（AMS/TCP + 符号句柄 + ReadWrite） |
| 丰炜 | 丰炜 VS | VS Computer Link，串口/TCP | ❌ | — |
| 富士 | Fuji Command | Command Setting Type，二进制 TCP | ❌ | — |
| 富士 | Fuji SPB | SPB ASCII，串口/透明 TCP | ❌ | — |
| 富士 | Fuji SPH | SPH Ethernet 二进制 Loader | ❌ | — |
| 智深 | EDPF-NT | UDP 单向推送 | ❌ | —（需被动接收，见 §4 D 档） |
| 横河 | Yokogawa Link | FA-M3 二进制上位链接，TCP 12291 | ❌ | — |
| 汇川 | 汇川 Modbus | Modbus + AM/H3U/H5U 映射 | ✅ | `modbus-*` + 设备标签 `profile`（8 档，见 §3.5） |
| 汇川 | 汇川 Computer Link | ASCII Computer Link 格式 4，串口 | ✅ | `inovance-computer-link`（同一套 1C 帧换表：`X/Y` 八进制、位 `T`/`C` 裸字母、站号 `00`–`0F`、`pcNo` 固定 `FF`、缺省格式 4） |
| 汇川 | 汇川 EasyNet | 专用二进制，TCP 客户端 | ❌ | — |
| 汇川 | 汇川 Connected CIP | EtherNet/IP 连接式显式报文 + 符号标签 | ◐ | `ethernet-ip-cip` `transport=connected`（连接式链路已通；汇川自己的标签前缀/类型表未验证，`omron-cip` 是可对照的画像实现） |
| 基恩士 | Keyence MC Binary | QnA 兼容 3E 二进制 | ✅ | `keyence-mc-3e`（Keyence profile，17 项） |
| 基恩士 | Keyence MC ASCII | QnA 兼容 3E ASCII | ✅ | `keyence-mc-3e-ascii`（同表 + ASCII 编码） |
| 基恩士 | Keyence KV Old | 旧 KV 单值 RD/WR/WS/ST/RS，TCP 8501 | ❌ | — |
| 基恩士 | Keyence Nano | KV Upper Link ASCII（CR/CQ 会话） | ❌ | — |
| 基恩士 | Keyence DL-EN1 | TCP 命令字段（传感器），端口 64000 | ❌ | —（非 PLC 点位模型） |
| 基恩士 | Keyence SR-2000 | ASCII 命令 + CR，端口 9004 | ❌ | —（读码器触发，非轮询） |
| 丰田工机 | TOYOPUC | 计算机链接，TCP 1025，字/位十六进制 | ❌ | — |
| AB | ControlLogix CIP | EtherNet/IP 标签路径 | ✅ | `ethernet-ip-cip`（unconnected） |
| AB | Logix CIP | 非连接式 CIP 标签 | ✅ | 同上 |
| AB | Micro CIP | Micro800 标签 | ✅ | 同上（符号标签 + `[n]` 数组） |
| AB | PCCC | EtherNet/IP 封装 PCCC 文件表 | ◐ | 文件表地址（`N7:0`）走标签路径；`Execute PCCC`(0x1F) 未实现 |
| AB | DF1 串行 | DF1 全双工（DLE STX…DLE ETX + BCC/CRC），0F/A2 读、0F/AA 写 | ✅ | `ab-df1`（SLC 5/03/5/04、MicroLogix；串口或串口服务器转 TCP；半双工轮询 PLC-5/5/01/5/02 明确不做） |
| AB | SLC Ethernet | 旧式 CSP 文件表会话，TCP 2222 | ❌ | — |
| 麦格米特 | 麦格米特 | Modbus + D/M/X/Y 映射 | ✅ | `modbus-*` + `profile: megmeet-mc`（D/R/M，其余区明确拒绝） |
| 欧姆龙 | 欧姆龙 FINS | FINS/TCP + FINS/UDP | ✅ | `fins` |
| 欧姆龙 | 欧姆龙 Host Link | 串行 Host Link FA/FINS | ✅ | `omron-hostlink` `mode=fins`（FA 帧、直连四字节 FINS 头；串口或 TCP） |
| 欧姆龙 | 欧姆龙 Host Link C-Mode | ASCII RD/RR/RC/RG | ✅ | `omron-hostlink` `mode=cmode`（RR/RD/WR/WD，CIO/DM；RC/RG 时钟命令明确拒绝） |
| 欧姆龙 | 欧姆龙 CIP | 非连接式 CIP 标签（NJ/NX） | ✅ | `omron-cip`（`ethernet-ip-cip` 的方言+画像：GVL/POU/裸标签、1000B 读上限、UDT 拒绝） |
| 欧姆龙 | 欧姆龙 Connected CIP | Class 3 + Large Forward Open(5B) | ✅ | `omron-cip` `transport=connected`（Large Forward Open 5B + SendUnitData） |
| 三菱 | MC 3E Binary | 3E 二进制，副头 `50 00`/`D0 00` | ✅ | `mitsubishi-mc-3e`（仅 TCP） |
| 三菱 | MC 3E ASCII | 3E ASCII | ✅ | `mitsubishi-mc-3e-ascii`（同一驱动的 ASCII 编码，窗口/解码零改动） |
| 三菱 | MC 1E Binary | A 兼容 1E，副头 `01`/`81` | ✅ | `mitsubishi-a1e`（无长度字段、2 字节软元件码、每帧 256 点；位/字打包复用 3E） |
| 三菱 | MC 1E ASCII | A 兼容 1E ASCII | ✅ | `mitsubishi-a1e-ascii`（24 字符头、无长度字段、码在号之前；数据表示复用 3E ASCII） |
| 三菱 | MC R Binary | iQ-R 4E：副头 `54 00`/`D4 00` + 序号、4B 起点 + 2B 设备码 + 子命令 `0002`/`0003` | ✅ | `mitsubishi-mc-4e`（iQ-R 方言，字 ≤960 / 位 ≤7168） |
| 三菱 | 三菱 A3C | 3C 帧，格式 1–4，串行 | ❌ | — |
| 三菱 | FX Links | Computer Link 专用协议，格式 1/4 | ✅ | `mitsubishi-1c`（格式 1/4 均已做，设备标签 `frameFormat`；串行 ASCII + 和校验，格式 4 = 格式 1 + 尾部 `CR LF`） |
| 三菱 | FX Serial | 编程口报文（`0x02`…`0x03` + 校验和） | ❌ | P0 Part B 的 FX 编程口改用 1C 帧实现（见上一行），编程口私有地址换算（`编号×2+1000H`）仍不做 |
| 三菱 | 三菱 CIP | 4CH/4DH 符号标签，TCP 44818 | ❌ | CIP 层可复用 `ethernet-ip-cip` |
| 松下 | 松下 MC | QnA 兼容 3E 二进制（FP7 内置 LAN） | ✅ | `panasonic-mc-3e`（DT/LD 表 + `字号.位号` 位寻址） |
| 松下 | 松下 MEWTOCOL | MEWTOCOL-COM ASCII | ❌ | — |
| 台达 | 台达 Modbus | Modbus + DVP/AS300 映射 | ✅ | `modbus-*` + `profile: delta-dvp` / `delta-as300`（含分段区） |
| 西门子 | Siemens S7 | ISO-on-TCP 102 | ✅ | `s7`（rack/slot/pduSize） |
| 西门子 | Siemens Fetch/Write | 普通 TCP，CP 被动连接 | ✅ | `siemens-fetch-write`（16 字节定长头、无握手；ORG 01–04，DB 长度按字、M/I/Q 按字节；T/C 明确拒绝） |
| 西门子 | Siemens PPI | PPI RS-485（S7-200） | ✅ | `siemens-ppi`（RS-485 / 串口服务器；复用 `Uic.Codec.S7` 应用层，V = area `0x84` + DB1，AI/AQ 只字；多主令牌环、STOP/RUN、密码读取、`SM`/`S`/`T`/`C`/`HC` 不做） |
| 信捷 | 信捷 Modbus | Modbus + XC/XD/XL 映射 | ✅ | `modbus-*` + `profile: xinje-xc` / `xinje-xd`（含分段区） |
| 信捷 | 信捷内部 | 24 位逻辑地址，TCP 502 | ❌ | — |
| 永宏 | 永宏 Program | 标准 ASCII 协议 | ❌ | — |
| CIMON | CIMON HMI | 专用以太网协议（TCP/UDP） | ❌ | — |
| GE | GE SRTP | SRTP，TCP 18245 | ❌ | — |
| LS | LS Electric | Cnet / Fast Ethernet XGT，TCP 2004 | ❌ | — |

## 3. 已实现协议的特性缺口

这一节比矩阵更要紧：**接了但接不全**比没接更容易在投运现场翻车（质量码是 good、值却是错的）。

### 3.1 MC 3E 族（`mitsubishi-*` / `keyence-*` / `panasonic-*`）

MC 已按「编码 × 软元件表 × 帧代际」拆开：`IMcCodec` 收二进制/ASCII 的表示差异，`McProfile` 收
厂商的「名字 → 设备码 + 位寻址口径」，帧代际（3E / 1E / 1C / 4E）进单例键。1C 另有第四维：
**编号基数**（十进制 / 十六进制 / 八进制）、站号上限与缺省消息封装，收在 `Mc1cDeviceTable` 里
（三菱 `X/Y` 十六进制、汇川 `X/Y` 八进制）。10 个协议名共用同一份驱动
骨架、窗口与会话逻辑（见 `protocol-status.md` §2.5）：三菱 3E 二进制/ASCII、基恩士二进制/ASCII、
松下二进制、三菱 A 兼容 1E 二进制/ASCII、三菱计算机链接 1C（串行）、汇川计算机链接
（`inovance-computer-link`，同一套 1C 帧换表）、三菱 iQ-R 4E（`mitsubishi-mc-4e`，
即 MC R Binary 页）。下表只剩三菱其余变体：

| TG 页 | 差异点 | 影响 |
|---|---|---|
| A3C | 3C 帧（`ENQ`/`STX`/`ETX`/`CR`/`LF` 四种格式）+ 和校验；单帧 950 WORD / 4096 字节 | 独立串行报文，不能靠 3E 加个 framing 得到 |
| FX Serial | 编程口报文，单帧 127 WORD / 254 字节，新旧命令前缀会改变**逻辑地址到内部地址的映射** | 内部地址映射错会让 `D100` 读到别的寄存器，且「看着有量」 |
| 三菱 CIP | 4CH/4DH 符号标签 + slot/backplane 路由 | 与 MC 软元件寻址是两套模型 |
| 传输 | TG 支持 UDP / TCP 服务端；本项目仅 TCP 客户端 | 见 §3.7 |

**已明确的边界**（不改）：Q/L 的 4E（本版只做 iQ-R 方言）、远程控制命令（`0x1001` 等）、软元件型号/回路名其它子命令、
`.bit` 写非原子（读-改-写）。

### 3.2 西门子（`s7` / `siemens-fetch-write`）

- **Fetch/Write（已落地，`siemens-fetch-write`）**：16 字节定长头直接落在普通 TCP 上，
  **没有 TPKT/COTP、没有握手、没有帧序号**，严格一问一答。ORG 01–04（DB/M/I/Q），
  长度字段随区而变（DB 按字、M/I/Q 按字节）。老 S7-300/400 配 CP343-1/CP443-1 时 CP 上的
  S7comm 是被动连接，`s7` 连不上，这条是现场唯一接法。**T/C 的 ORG ID 未在官方 16 字节头
  文档中定义，明确拒绝**（不猜编码）；M/I/Q 的 WRITE 越界时 PLC 不回错误码而是直接断链
  （官方明示例外），驱动在客户端侧先做范围校验。证据 `fetchwrite/*` 50 条。
- **PPI（已落地，`siemens-ppi`）**：S7-200 的 RS-485 PPI 编程口，与 S7comm 完全不同的链路层
  （`68 LE LER 68 DA SA FC … FCS 16`，累加和 FCS、两段式事务 `E5` → 确认 → 数据帧），应用层
  复用 `Uic.Codec.S7` 的 S7 作业，V 内存 = area `0x84` + DB1、I/Q/M = `0x81/0x82/0x83`、AI/AQ =
  `0x06/0x07`（只字）。多主令牌环、STOP/RUN、密码读取、`SM`/`S`/`T`/`C`/`HC` 明确不做。
  ROI 仅限存量 S7-200 现场。证据 `ppi/*` 33 条（codec 21 + pty/TCP 回环 12）。
- 已明确不做：S7Plus（1200/1500 优化块）、符号寻址 `0xB2`、TPDU 分片、多连接并发。

### 3.3 罗克韦尔 / AB（`ethernet-ip-cip` / `ab-df1`）

- **DF1 全双工**（`ab-df1`，✅ 已落地）：`DLE STX … DLE ETX` + BCC/CRC，应用层 `0F/A2` 保护
  类型化读 / `0F/AA` 写，文件表地址（`N7:0`/`F8:1`）落在 `file` 方言里；数据区 `DCBA` 整段反转。
  半双工轮询形态（`DLE SOH`，PLC-5 / SLC 5/01 / 5/02）明确不做。
- **CSP Ethernet**（SLC 5/05，TCP 2222）：旧式文件表会话，**不是** EtherNet/IP 44818。
- **`Execute PCCC`（0x1F）**：本项目把 `N7:0` 当符号标签走 `ReadTag`，只在「控制器把文件表
  暴露为符号」时成立；真正的 PCCC 服务需要新增 CIP 服务码。要么补服务码，要么在文档里写清
  「只支持符号化访问」，二选一，不能含糊。

### 3.4 欧姆龙（`fins`）

- **Host Link / Host Link C-Mode（✅ 已落地，协议 `omron-hostlink`）**：同一套 ASCII 外壳
  （`@` + 单元号 + 头代码 + 正文 + FCS + `*CR`）下装两种负载，设备标签 `mode` 选择：`fins`（缺省）
  走 `FA` 帧，正文是 ASCII hex 化的 FINS 帧，FINS 头是**直连四字节**（ICF=`00`/DA2/SA2/SID），
  支持全部内存区与位访问；`cmode` 走 `RR/RD/WR/WD`，地址与字数都是 4 位十进制，只有 CIO（0..6143）
  与 DM（0..9999）的字访问，**没有位命令**（位点在组帧前报 `address_error` 并点名 `mode=fins`）。
  串口（现场 7 位 + 偶校验 + 9600）或串口服务器转 TCP。证据 `hostlink/*` 27 条。
- **Omron CIP / Connected CIP（✅ 已落地，协议 `omron-cip`）**：CIP 层与 `ethernet-ip-cip` 高度重叠
  （`Large Forward Open 5B` 已实现），欧姆龙差异只在**地址方言**（`GVL.Var` / 无前缀 / `Program.POU.Var` /
  `Var[n]` / `Var.Member` / `Var.0` 位段）与**单标签字节上限**（读 1000B / 写 1444B），外加 UDT（`DataType.None`）
  与 STRING 明确拒绝、`transport=connected` 走 LargeForwardOpen+SendUnitData。按 dialect+profile 复用整套
   CIP 栈，帧层零改动、驱动/从站直接复用。证据 `omron/*` 21 条。
- 已明确不做：跨网络层路由（FINS 的 `DNA/DA1/DA2` 多跳；Host Link 直连 `ICF=00`）、
  Host Link C-mode 的位命令与 RC/RG 时钟命令、多帧响应拼接。

### 3.5 Modbus 厂商地址映射（台达 / 汇川 / 信捷 / 麦格米特）—— 已落地

四个厂商页是**同一份 Modbus 报文 + 四张逻辑地址表**（`D`/`M`/`X`/`Y` → 保持/线圈/离散偏移）。
本项目 `addressName` 原本只有 `holding:100` / `coil:0` 四种区域写法，没有「软元件名 → 区域+偏移」
这一层。**已按设备标签 `profile` + 驱动内偏移表补齐**（不是四个新驱动，帧层零改动）：

- **8 个 profile 标签**：`delta-dvp`、`delta-as300`、`xinje-xc`、`xinje-xd`（XD/XL 共用）、
  `inovance-h3u`、`inovance-h5u`、`inovance-am`、`megmeet-mc`。`profile` 缺省（`None`）时既有
  `area:offset` 文法行为逐字节不变；未知值在设备创建时抛错并列出合法集合。
- **位/字按 `DataType` 分叉**：同名 `T0` 的 `bool` 走触点（FC1/FC2），数值走当前值（FC3/FC4）。
- **分段区按厂商公式实现**：台达 DVP `M≥1536`/`D≥4096`、信捷 XC `M≥8000`/`D≥8000`；
  麦格米特 `M≥2048` 未公布第二段基址 → 拒绝。
- **未确认区一律拒绝**：麦格米特 `X/Y/SM/S/T/C/Z/SD`、信捷 XD `TD/CD/HD/SD/ID/QD/FD`、
  汇川 H5U `M/SM/TB/TW/CB/CW`、汇川 AM `SM/SD`、信捷 XC `F/E`——拒绝消息列出该 profile 支持集合。
- **字内位（`D100.3`）只读**：Modbus 无「位写保持寄存器」功能码，写被拒绝（不实现读改写）。
- **逐点站号覆盖（`s=2;D100`）与 `data=`/`len=`/`bcd=` 不支持**：出现即报错。

证据：`modbus-profile/*` 23 条（8 张表 + 文法/拒绝/标签 + 回环），设计与换算表见
`specs/2026-12-14-modbus-vendor-profiles-design.md` §3.3。

### 3.6 三菱 3E 帧的复用面（已落地：一次解锁 3 页）

`Uic.Codec.Mitsubishi` 原本把「3E 帧」与「三菱软元件表」编在一起。本次拆成两层：
编码（`IMcCodec`）+ 表（`McProfile`）。已解锁的页与剩余页：

| 页 | 复用 | 新增 | 状态 |
|---|---|---|---|
| Keyence MC Binary | 3E 帧（`50 00`/`D0 00`、`0401`/`1401`） | KEYENCE 软元件表（17 项，绝对位） | ✅ |
| Keyence MC ASCII | 3E 帧 + ASCII 编码 | 同一张 KEYENCE 表 | ✅ |
| 松下 MC（FP7） | 3E 帧 | DT/LD 表 + `字号.位号` → 绝对位（`10*16+A=170`） | ✅ |
| 三菱 MC R Binary | 表 / 窗口 / 回环复用，帧层**新写** | `Mc4eCodec`：副头序号 + 路径 + 4B 起点 / 2B 设备码 / `0002`/`0003` 子命令 | ✅（帧头变，另起 codec，已落地 `mitsubishi-mc-4e`） |

这正是「深模块」该有的切法：**帧编解码只认命令与字节，软元件表与位寻址是策略**。反过来先写
三份驱动，就是三份重复的批量窗口、字节序、`.bit` 读改写逻辑。三菱 MC R Binary（iQ-R 4E）进一步
印证了这一点：帧头变了（副头带序号、设备号 4 字节、子命令 `0002/0003`），但**只新增一个
`Mc4eCodec`**，驱动、窗口、字节序、`.bit` 读改写与回环全部复用，没有第二份驱动。

### 3.7 传输层缺口（跨协议，不是某一家）

| 缺口 | 影响 | 备注 |
|---|---|---|
| **TCP 服务端（被动 accept）** | TG 文档反复出现的「TCP 服务端用于对端主动连接网关」在 `Channel.Transport` 里不存在（只有 `tcp`/`serial`/`udp` 三个客户端形态） | 一次性改 `Uic.Transport` + 配置校验，所有驱动同时受益；不改引擎 |
| **UDP 单向接收** | EDPF-NT 是「接口站主动推、网关只收不应答」，与「请求/响应轮询」模型冲突 | 与 BACnet COV 同一条路（`ISubscriptionSession`），但**调度器不接订阅**，需要独立接收泵；不建议本版做 |
| 多单元 / 多站路由 | Modbus 已有 `UnitId`；三菱 3E 已有 `networkNo/pcNo/ioNo/stationNo`；CIP 只有 slot/backplane | 各协议各自实现，不统一抽象 |

## 4. 缺口分档

按「一份帧格式的独立工作量」排序，不按页数：

| 档 | 内容 | 页数 | 判断依据 |
|---|---|---|---|
| **A. 同帧换编码/换表** | 汇川 Connected CIP | 1 | 只动 codec 的策略层与编码层；驱动、窗口、回环可复用（MC 3E ASCII、MC 1E ASCII、Keyence ×2、松下 MC 已按此路径落地；欧姆龙 CIP 的方言+画像复用正是此路径——协议数 25 → 26，帧层零改动） |
| **B. 简单 ASCII 串行 / 一问一答** | A3C、FX Serial 编程口、Fatek、Vigor、MEWTOCOL、Yokogawa Link、TOYOPUC、Keyence Nano/旧 KV、LS Electric、CIMON、GE SRTP、信捷内部、富士 SPB | 14 | 一帧一问一答、字段少、无会话；`SerialByteStream`/`TcpByteStream` 已就绪（Siemens Fetch/Write 与 Host Link 已按此路径落地；AB DF1 全双工 28 → 29；**西门子 PPI 已按此路径落地，协议数 29 → 30**） |
| **C. 全新以太网二进制协议** | 富士 Command、富士 SPH、EasyNet、三菱 CIP、SLC CSP（2222）、CIP `Execute PCCC` | 6 | 需要新帧 + 新地址 + 新错误码，但仍是轮询 |
| **D. 模型对不上** | EDPF-NT（UDP 单推）、DL-EN1（传感器命令）、SR-2000（读码器触发） | 3 | 不是「写个驱动」，是「采集模型要多一种形态」；本版建议不做 |
| **E. 厂商 Modbus 地址映射** | 台达、汇川、信捷、麦格米特 | ✅ 4 已落地 | 便利性缺口，不影响能否接入；按设备标签 `profile` + 一张偏移表实现，未新增驱动 |
| **小计** | | **24** = 51 − 27 ✅ | |

> A 档 1 页的合计工作量，大致等于 B 档里 1 个协议——先做 A 档仍是明显的性价比。

## 5. 建议的落地顺序

与 [P0 设计](../../docs/superpowers/specs/2026-12-13-protocol-variants-p0-design.md) 的 Part B/C 对齐，
不另起炉灶：

1. **P0 Part B**：`mitsubishi-a1e`（1E Binary，✅ 已落地，A 档该页已消）+ `mitsubishi-a1e-ascii`
   （1E ASCII，✅ 已落地，A 档该页已消）；原定的 `mitsubishi-fx-serial` **已由计算机链接 1C 替代**
   （FX 编程口的地址换算是厂商私有、没有手册章节，1C 有完整规格，见 §2.2 的 FX Serial 行）。
2. **P0 Part C（已完成）**：`siemens-ppi`。ROI 取决于存量 S7-200 现场数量；AB DF1 串行（全双工）
   已落地（`ab-df1`，协议数 28 → 29），PPI 也已落地（`siemens-ppi`，协议数 29 → 30，见第 11 条），
   这一档全部消项。
3. **P1（已完成）：MC 3E ASCII + 软元件表 profile 化**。3E ASCII（`mitsubishi-mc-3e-ascii`）
   与三个新协议（`keyence-mc-3e`、`keyence-mc-3e-ascii`、`panasonic-mc-3e`）已落地，
   协议数 17 → 20；它同时是三菱 R Binary 的前置。
4. **已完成 P2：Siemens Fetch/Write**（`siemens-fetch-write`，协议数 22 → 23）。16 字节头的极简帧，
   是「老 S7-300/400 + CP 模块」现场唯一的接法；S7comm 接不上这类 CP 的被动连接。
   证据 `fetchwrite/*` 50 条，§2.2 的该页已由 ❌ 转 ✅。
5. **已完成 P1 后续（本版）**：Modbus 厂商地址映射（§3.5）按设备标签 `profile` + 偏移表落地，
   覆盖台达 / 汇川 / 信捷 / 麦格米特 4 页（8 档），协议数仍 20；随后 A 兼容 1E 落地，
   协议数 20 → 21（1E 是新协议名，不是换表）；再把 P0 Part B 的 FX 编程口换成**计算机链接 1C**
   （`mitsubishi-1c`，串行、格式 1），协议数 21 → 22，吃掉 FX Links 页的格式 1；随后补 1C 的
   格式 4（尾部 `CR LF`，设备标签 `frameFormat`，协议数仍 22），FX Links 页的格式 1/4 全部落地；
   再补西门子 Fetch/Write（`siemens-fetch-write`），协议数 22 → 23，西门子页的 Fetch/Write 已消。
6. **已完成 A 档：三菱 1E ASCII**（`mitsubishi-a1e-ascii`，协议数 23 → 24）。同一代 1E 帧的
   文本形态：24 字符头、无长度字段、软元件码在号之前，数据表示复用 3E ASCII；A 档该页已消。
7. **不建议现在做**：EDPF-NT / DL-EN1 / SR-2000（§4 D 档）、TCP 服务端（除非有明确的
   「设备主动连网关」现场）。
8. **已完成 A 档：欧姆龙 CIP（`omron-cip`）**（协议数 25 → 26）。欧姆龙 NJ/NX 用 `ethernet-ip-cip` 的
   dialect + profile 复用整套 CIP 栈：新增 `OmronCipAddress` 标签解析（`GVL.Var`/`Program.POU.Var`/无前缀/
   `Var[n]`/`Var.Member`/`Var.0` 位段，多维数组与非法文法明确拒绝）、`OmronCipConstants` 画像
   （读 1000B / 写 1444B 单标签上限，UDT 与 STRING 拒绝）、`OmronCipFactory`；帧层、驱动主体、内置从站
   零改动。`omron-cip` 与 `ethernet-ip-cip` 单例键隔离（`ProtocolName` 不同，绝不共用会话）。§3.4 的
   欧姆龙 CIP / Connected CIP 两页由 ❌ 转 ✅。证据 `omron/*` 21 条（地址 6 + 黄金帧 4 + 主站↔从站回环 11）。
9. **已完成 A 档：汇川 Computer Link（`inovance-computer-link`）**（协议数 27 → 28）。汇川 H1U/H2U/H3U
   的计算机链接与三菱 ACPU 通用命令是**同一套帧体**（控制码、和校验范围、每帧上限 256/160/64/64
   逐项相同），差异只有软元件表与站参数，因此按「同帧换表」落地：新增 `McNumberBase.Octal`、
   `Mc1cNumber`（基数 + 位数 + 区间）与 `Mc1cDeviceTable`（软元件码 + 编号口径 + 站号上限 +
   缺省消息封装 + 协议名），帧层、驱动主体、窗口、内置从站零改动。`X/Y` 八进制、位 `T`/`C`
   裸字母、站号 `00`–`0F`、`pcNo` 固定 `FF`、缺省格式 4 全部由表驱动，三菱行为逐条不变。
   §2.2 的汇川 Computer Link 页由 ❌ 转 ✅；证据 `inovance-cl/*` 17 条（报文级 13 + pty 回环 4）。
10. **已完成 B 档：AB DF1 全双工（`ab-df1`）**（协议数 28 → 29）。SLC 5/03/5/04、MicroLogix 的 DF1
    全双工通道：`DLE STX … DLE ETX` + BCC/CRC 组帧（数据区 `0x10` 线上加倍、BCC 只算一个），
    应用层 `0F/A2` 保护类型化读、`0F/AA` 写，文件表寻址 `N/B/F/T/C`（含 `/bit` 与 `.PRE/.ACC`），
    数据区按 `DCBA` 整段反转（SLC 只有一种线上口径，忽略点位 `byteOrder`）。半双工轮询
    （PLC-5、SLC 5/01/5/02）与 CSP Ethernet、CIP `Execute PCCC` 明确不做。证据 `df1/*` 21 条
    （codec 15 + pty/TCP 回环 6）。§2.2 的 AB DF1 页由 ❌ 转 ✅。
11. **已完成 B 档：西门子 PPI（`siemens-ppi`）**（协议数 29 → 30）。S7-200 的 PPI 编程口（RS-485 /
    串口服务器）：链路层 `68 LE LER 68 DA SA FC [S7 作业] FCS 16`，`LE = LER = 整帧 − 6`，`FCS` 是
    `DA…末数据字节` 的**累加和 mod 256**（不是异或）；两段式事务（作业 → `E5` → 确认 `10 DA SA 5C FCS 16`
    → 数据帧，也兼容直接回数据帧的一阶段从站）；应用层复用 `Uic.Codec.S7` 的 `S7Read`/`S7Write`，
    V = area `0x84` + DB1、I/Q/M = `0x81/0x82/0x83`、AI/AQ = `0x06/0x07`（只字）。多主令牌环、
    STOP/RUN、密码读取、`SM`/`S`/`T`/`C`/`HC`、AI/AQ 位访问明确不做。证据 `ppi/*` 33 条
    （codec 21 + pty/TCP 回环 12）。§2.2 的 Siemens PPI 页由 ❌ 转 ✅，西门子 3 页全绿（厂商 ◐ → ✅）。

## 6. 与 Snet 文档的差异

| 维度 | Snet 文档（§3.4） | 本文（ThingsGateway PLC 章） |
|---|---|---|
| 目录 | NuGet 包 | 厂商协议页 |
| 范围 | 含仪表规约、中间件、数据库 | 只含 PLC 与控制器 |
| 新增项 | — | 三菱 A3C/FX 系列、基恩士 6 变体、富士 3 变体、EDPF-NT、CIMON、TOYOPUC、LS Electric |
| 未出现项 | 安川 Memobus、发那科 FOCAS2、DLT645/CJT188 等 | —（TG 的 PLC 章没有这些） |

两份文档都指向同一个结论：**已覆盖的 6 个协议族（Modbus / S7 / MC（3E/1E/1C）/ EtherNet-IP CIP / FINS /
ADS）里，缺口主要在「同一帧的其它编码/其它软元件表」，而不是「再引入一个框架」**。
所以 `snet-integration-assessment.md` §6 的「方案 C：不引入」在本章同样成立。

## 7. 怎么核对这份文档

- 驱动清单：`src/Uic.Host/Program.cs` 的 `CreateDaqs`（29 个协议，唯一事实来源）。
- 页级事实：`/tmp/opencode/tg-plc/*.txt`（51 页正文，`fetch.py` 可重跑；正文抽取只取 `<main>`，
  站点 HTML 约 577 KB，直接看原文会撑爆上下文）。
- 统计口径：本文的「✅/◐/❌」按页算，厂商汇总表按「该厂商是否有一页落地」算；
  改任一页状态都要同时改 §2.1 的合计与 §4 的分档页数。
