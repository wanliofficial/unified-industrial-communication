# Snet 框架集成可行性评估

> 评估对象：`docs.snet.cn`（Snet 工业通信框架，MIT，47+ NuGet 包 / 35+ 协议 / 目标 .NET 10）。
> 结论先行：**「直接集成」不可行，必须写适配器；只有在「需要 Snet 独有协议」时才划算。**
>
> **落地状态（1c）**：本评估促成的路线是「不复用 Snet NuGet，而是自建一套等价的 `IDaq` 体系」。
> 子项目 1c 已删除 `Uic.Driver` 的旧抽象（`IDriver`/`IConn`/`ISubscriptionConn`/`OpenContext`/
> `DriverRegistry`/`Capabilities`/`ConfigField` 等），引擎改为经 `IDaqFactory` 工厂表拿到 `IDaq`，
> 由 `DaqSession` 适配到调度器。下文第 1 节描述的是**迁移前**的两套模型差异，保留作决策依据；
> 当前形态见 `architecture.md` 与 `implementation-notes.md`。
>
> **Wave 2 收口（2026-12）**：EtherNet/IP + CIP、FINS、ADS/AMS、IEC 60870-5-104 四块已按同一套
> `IDaq` 自研落地，当时共 21 个协议（8 个 PLC 现场总线族）。第 2、3 节已据此刷新，缺口全量
> 矩阵见 §3.4（其后 1C、Fetch/Write、1E ASCII、iQ-R 4E、欧姆龙 CIP、Host Link、汇川 Computer Link
> 与 AB DF1 落地，现为 30 个，见下条）。
>
> **P0 Part B 收口（2026-12）**：三菱计算机链接 1C（`mitsubishi-1c`）落地，协议数 21 → 22。
> 它是 A/Q/FX 串行模块的 ASCII 帧（`ENQ/ACK/NAK/STX/ETX` 划界、两位和校验、无长度字段、
> `X/Y/B/W` 十六进制编号、读写上限 256/160/64/64），P0 Part B 原定的 FX 编程口由它替代
> （FX 编程口的私有地址换算厂商手册没有章节，1C 有完整规格）；只走串口，串口总线与 Modbus 各自
> 独立（同一物理口不能混挂）。内置从站只在 pty 回环里用，`uic sim` 无串口监听；证据 `1c/*` 35 条。
> 随后补 1C 的**格式 4**（尾部 `CR LF`，设备标签 `frameFormat`，默认格式 1；报文体/和校验范围不变，
> 协议数仍 22），证据 `1c-f4/*` 18 条，FX Links 页的格式 1/4 全部落地。
>
> **P1 第二步（2026-12）**：MC 3E 按「编码 × 软元件表」拆层，同一帧层再解锁基恩士 MC
> （二进制 / ASCII）与松下 MC，协议数 17 → 20；日系两家的状态由此从 ❌ 转 ◐。
>
> **P0 后续（2026-12）**：Modbus 厂商地址映射按设备标签 `profile`（8 档：台达 DVP/AS300、
> 汇川 H3U/H5U/AM、信捷 XC/XD、麦格米特 MC）落地，帧层零改动、**协议数仍 20**，
> 台达 / 麦格米特两个厂商的状态由此从 ◐ 转 ✅（证据 `modbus-profile/*` 23 条）。
>
> **P0 Part B（2026-12）**：三菱 A 兼容 1E（`mitsubishi-a1e`）落地，协议数 20 → 21；
> 它只换帧代际（无长度字段、2 字节软元件码、每帧 256 点），位/字打包与逐点解码复用 3E，
> 内置从站同步支持 1E（证据 `a1e/*` 28 条）。三菱的剩余老变体只剩 A1E/A3C/A4C/FX（1E ASCII 见下条）。
>
> **西门子第二代帧（2026-12）**：Fetch/Write（`siemens-fetch-write`）落地，协议数 22 → 23。
> 它是 S5 协议族的 16 字节定长头，直接落在普通 TCP 上（无 TPKT/COTP、无握手、无帧序号），
> 与 `s7` 的 ISO-on-TCP 是两条独立链路：老 S7-300/400 配 CP343-1/CP443-1 时 CP 上的 S7comm
> 是被动连接，`s7` 连不上，这条是现场唯一接法。ORG 01–04（DB/M/I/Q），长度字段随区而变
> （DB 按字、M/I/Q 按字节）；T/C 的 ORG ID 未在官方 16 字节头文档中定义，明确拒绝。
> 证据 `fetchwrite/*` 50 条。`Snet.Siemens` 的 FetchWrite 缺口由此补齐。
>
> **A 档（2026-12）**：三菱 A 兼容 1E ASCII（`mitsubishi-a1e-ascii`）落地，协议数 23 → 24。
> 同一代 1E 帧的文本形态：请求头 24 字符、响应头 4 字符、**没有长度字段、没有 STX/ETX**，
> 软元件码写成 4 位 hex 且**在号之前**（`D` = `4420` + 号 8 位），数据表示（字 4 hex 大端、
> 位 1 字符）复用 3E ASCII；内置从站同步支持 1E ASCII（证据 `a1e-ascii/*` 28 条）。
> 三菱的剩余老变体只剩 A1E/A3C/A4C/FX。
>
> **MC R Binary / iQ-R 4E（2026-12）**：三菱 iQ-R 的 4E 帧（`mitsubishi-mc-4e`）落地，协议数 24 → 25。
> 与 3E 同为帧代际命名，走 **iQ-R 方言**：请求头 15 字节（副头 6 `54 00` + 序号 2 + 保留 2、路径 5、
> 长度 2、定时器 2）、响应头 13 字节（副头 6 `D4 00` + 回显序号 + 保留、路径 5、长度 2），序号固定
> `0x0001`、设备号 4 字节、设备码 2 字节（3E 码零扩展）、子命令 `0002`/`0003`；每帧字 ≤960 / 位 ≤7168；
> 端码同 3E `0xC0xx` 表。软元件表、站参数、`addressName` 形状、`byteOrder`、`.bit` 语义全部复用 3E，
> 只新写 `Mc4eCodec`，驱动/窗口/回环零改动（证据 `4e/*` 27 条）。三菱的剩余老变体只剩 A1E/A3C/A4C/FX。

> **A 档（2026-12）**：欧姆龙 CIP（`omron-cip`，NJ/NX）落地，协议数 25 → 26。它是 `ethernet-ip-cip`
> 的**方言 + 画像**：封装、会话、ReadTag/WriteTag、分片、ForwardOpen/LargeForwardOpen + SendUnitData
> 全部复用，帧层零改动；新增的只有 `OmronCipAddress`（`GVL.Var`/`Program.POU.Var`/裸标签/`Var[n]`/
> `Var.Member`/`Var.0` 位段，多维数组与非法文法在解析期拒绝）、`OmronCipConstants`（单标签读 1000B /
> 写 1444B）与 `OmronCipFactory`；驱动侧按画像决定 UDT 策略（欧姆龙拒绝）与写分片粒度（证据 `omron/*` 21 条）。
> ThingsGateway 的「欧姆龙 CIP」与「欧姆龙 Connected CIP」两页由 ❌ 转 ✅。

> **B 档（2026-12）**：欧姆龙 Host Link（`omron-hostlink`）落地，协议数 26 → 27。一套 ASCII 外壳
> （`@` + 单元号(2 BCD) + 头代码 + 正文 + FCS(2) + `*CR`，FCS 逐 **ASCII 字符**异或）下装两种负载，
> 设备标签 `mode` 选：`fins`（缺省）走 `FA` 帧，正文是 ASCII hex 化的 FINS 帧、FINS 头是**直连四字节**
> （ICF=`00`/DA2/SA2/SID），支持全部内存区与位访问；`cmode` 走 `RR/RD/WR/WD`，地址与字数都是 4 位十进制，
> 只有 CIO（0..6143）与 DM（0..9999）的字访问，**没有位命令**（位点在组帧前报 `address_error` 并点名
> `mode=fins`）。串口（现场 7 位 + 偶校验 + 9600）或串口服务器转 TCP；FA 单帧 250 字、C-mode 单帧 30 字，
> 不做多帧拼接（证据 `hostlink/*` 27 条）。ThingsGateway 的「欧姆龙 Host Link」与「Host Link C-Mode」
> 两页由 ❌ 转 ✅，欧姆龙在厂商矩阵里随之从 ◐ 转 ✅。

> **A 档（2026-12）**：汇川计算机链接（`inovance-computer-link`）落地，协议数 27 → 28。它与三菱
> ACPU 通用命令（`mitsubishi-1c`）是**同一套帧体**（`ENQ/ACK/NAK/STX/ETX` 划界、两位和校验、
> 无长度字段、每帧上限 256/160/64/64 逐项相同），因此按「同帧换表」只加表这一层：
> `McNumberBase.Octal` + `Mc1cNumber`（基数/位数/区间）+ `Mc1cDeviceTable`（软元件码 + 编号口径 +
> 站号上限 + 缺省消息封装 + 协议名），帧层、驱动主体、窗口与内置从站零改动。汇川侧 `X/Y` 八进制、
> 位 `T`/`C` 用裸字母、字 `TN`/`CN` 3 位编号、站号 `00`–`0F`、`pcNo` 固定 `FF`、缺省格式 4；
> 三菱侧（十六进制 `X/Y`、站号 31、缺省格式 1）逐条不变。和校验必须开启（D8120 b13=1），
> 证据 `inovance-cl/*` 17 条（报文级 13 + pty 回环 4）。ThingsGateway 的「汇川 Computer Link」
> 页由 ❌ 转 ✅。
>
> **B 档（2026-12）**：AB DF1 全双工（`ab-df1`）落地，协议数 28 → 29。SLC 5/03/5/04、MicroLogix
> 的 DF1 全双工通道：`DLE STX … DLE ETX` + BCC/CRC 组帧（数据区 `0x10` 线上加倍、BCC 只算一个），
> 应用层 `0F/A2` 保护类型化读、`0F/AA` 写，文件表寻址 `N/B/F/T/C`（含 `/bit` 与 `.PRE/.ACC`），
> 数据区按 `DCBA` 整段反转（SLC 只有一种线上口径，忽略点位 `byteOrder`）；串口或串口服务器转 TCP。
> 半双工轮询（PLC-5、SLC 5/01/5/02）与 CSP、CIP `Execute PCCC` 明确不做。证据 `df1/*` 21 条
> （codec 15 + pty/TCP 回环 6）——「AB DF1 串行」页由 ❌ 转 ✅。
>
> **B 档（2026-12）**：西门子 PPI（`siemens-ppi`）落地，协议数 29 → 30。S7-200 的 PPI 编程口
> （RS-485 / 串口服务器）：链路层 `68 LE LER 68 DA SA FC [S7 作业] FCS 16`，`LE = LER = 整帧 − 6`，
> `FCS` 是 `DA…末数据字节` 的**累加和 mod 256**；两段式事务（作业 → `E5` → 确认 → 数据帧，也兼容
> 一阶段从站）；应用层复用 `Uic.Codec.S7`，V = area `0x84` + DB1、I/Q/M = `0x81/0x82/0x83`、
> AI/AQ = `0x06/0x07`（只字）。多主令牌环、STOP/RUN、密码读取、`SM`/`S`/`T`/`C`/`HC` 明确不做。
> 证据 `ppi/*` 33 条（codec 21 + pty/TCP 回环 12）——「西门子 PPI」页由 ❌ 转 ✅，西门子 3 页全绿。

## 1. 两套驱动模型对不上的地方

当前网关的驱动抽象（`Uic.Driver`）与 Snet 的 `DaqAbstract`/`IDaq` 是两套并行世界：

| 维度 | 当前 `Uic.Driver` | Snet |
|---|---|---|
| 接口 | `IDriver`/`IConn`：`Open→Probe/Read/Write`，另 `ISubscriptionConn` 推送 | `DaqAbstract<O,D>`/`IDaq`：`On/Off/Read/Write/Subscribe` + 8 个抽象方法 |
| 生命周期 | 每设备一个 actor，调度器保证串行调用 | 全局 `InstanceAsync(config)` 单例 + `AssemblyLoadContext` 热重载 |
| 地址模型 | `Address`（register/symbol/object/file 四类 + `ByteOrder`+`Length`+`Count`） | `Address(AddressDetails)`：addressName + `DataType` + length + `EncodingType` |
| 能力声明 | `Capabilities` 八项四态（前端渲染徽标 + 测试断言） | 无，扁平的 `OperateResult` |
| 数据形态 | `RawSample`（值+质量+设备时标）、`WriteCommand`（原始寄存器值，scale/offset 在调度器） | `OperateResult` + `(object, EncodingType?)` 字典 |
| 错误分类 | `ErrorKind` 八态 → `QualityMap` → 质量码 | Snet 自己的 `OperateResult` |

要接进来必须写**适配器**：把 `IDriver`/`IConn` 实现成壳，内部委托 Snet 的 `IDaq`，再翻译地址、能力、错误、数据形态。这不是「引入库」，是「为每个要用的协议写一个桥接驱动」。

## 2. 现有能力基线（30 个协议 / 8 个 PLC 现场总线族 + OPC UA + MQTT + 虚拟设备）

| 驱动 Id | 角色 | 传输 | `addressName` 形态 | 说明 |
|---|---|---|---|---|
| `modbus-tcp` | Master | tcp | register, file（+ 厂商软元件名） | 自研，黄金帧 + 内置从站回环验证；设备标签 `profile` 选 8 档厂商地址表 |
| `modbus-rtu` | Master | serial | register, file | 同上 |
| `modbus-ascii` | Master | serial | register, file | 同上 |
| `modbus-udp` | Master | udp | register, file | 自研，MBAP over 数据报（一条数据报即一整帧） |
| `modbus-rtu-over-tcp` | Master | tcp | register, file | 自研，RTU 帧（CRC16）走 TCP 流 |
| `modbus-ascii-over-tcp` | Master | tcp | register, file | 自研，ASCII 帧（`:`/LRC/CRLF）走 TCP 流 |
| `s7` | Master | tcp | register（symbol 部分） | 自研，符号寻址 0xB2 / S7Plus / TPDU 切片 |
| `siemens-fetch-write` | Master | tcp | register（`db<N>`/`m`/`i`/`q`） | 自研，S5 协议族的 16 字节定长头（普通 TCP，无 TPKT/COTP、无握手、无帧序号）；ORG 01–04，DB 长度按字、M/I/Q 按字节；老 S7-300/400 + CP343-1/CP443-1 的唯一接法 |
| `siemens-ppi` | Master | serial, tcp | register（`v`/`m`/`i`/`q`/`aiw`/`aqw`） | 自研，S7-200 的 PPI 链路层（`68 LE LER 68 DA SA FC … FCS 16`，累加和 FCS、两段式事务）复用 `Uic.Codec.S7` 应用层；V = area `0x84` + DB1、I/Q/M = `0x81/0x82/0x83`、AI/AQ = `0x06/0x07`（只字）；串口或串口服务器转 TCP |
| `mitsubishi-mc-3e` | Master | tcp | register（软元件名） | 自研，3E 二进制帧；字/位软元件批量读写 + `D:n.bit`，黄金帧 + 内置从站回环 |
| `mitsubishi-mc-3e-ascii` | Master | tcp | register（软元件名） | 自研，同一套 3E 命令的 ASCII 表示（`IMcCodec` 换编码，窗口/解码零改动）；两个 sim 端口共用一份内存 |
| `keyence-mc-3e` | Master | tcp | register（软元件名） | 自研，同帧层换 KEYENCE 表（17 项，KV 手册子集）；工程名 `EM`/`FM` 不做别名 |
| `keyence-mc-3e-ascii` | Master | tcp | register（软元件名） | 自研，KEYENCE 表 + ASCII 编码（表与编码两维正交） |
| `panasonic-mc-3e` | Master | tcp | register（软元件名） | 自研，FP7 表（DT/LD…，12 项）；位区写 `R:10.0xA` 折成绝对位 170，位区只做 bool |
| `mitsubishi-a1e` | Master | tcp | register（软元件名） | 自研，A 兼容 1E 二进制帧：请求/响应都没有长度字段、软元件码 2 字节 ASCII、每帧 256 点；位/字打包与逐点解码复用 3E |
| `mitsubishi-a1e-ascii` | Master | tcp | register（软元件名） | 自研，A 兼容 1E ASCII 帧：同一代 1E 的文本形态，请求头 24 字符、响应头 4 字符、**没有长度字段/STX/ETX/校验和**，软元件码 4 位 hex 且**在号之前**（`D` = `4420` + 号 8 位）；数据表示（字 4 hex 大端、位 1 字符）复用 3E ASCII；位/字打包复用 `McWords`，编码与帧代际正交 |
| `mitsubishi-1c` | Master | serial | register（软元件名） | 自研，计算机链接 1C 帧（格式 1/4，ASCII；格式 4 = 格式 1 + 尾部 `CR LF`，设备标签 `frameFormat`）：`ENQ/ACK/NAK/STX/ETX` 划界、两位和校验（不含 `ENQ`/`STX`、含 `ETX`、不含 `CR LF`）、无长度字段、`X/Y/B/W` 十六进制编号、读写上限 256/160/64/64；位/字打包与逐点解码复用 3E；站号回显校验在驱动侧 |
| `inovance-computer-link` | Master | serial | register（软元件名） | 自研，同一套 1C 帧换表（H1U/H2U/H3U 计算机链接，19010209 C08 §5.6）：`X/Y` 八进制、位 `X/Y/M/S/T/C`、字 `D/TN/CN`、站号 `00`–`0F`（D8121）、`pcNo` 固定 `FF`、缺省格式 4；和校验必须开启（D8120 b13=1）；单帧上限与和校验范围与三菱 1C 相同 |
| `mitsubishi-mc-4e` | Master | tcp | register（软元件名） | 自研，iQ-R 4E 帧（二进制）：请求头 15 字节（副头 `54 00` + 序号 + 保留、路径、长度、定时器）、响应头 13 字节（副头 `D4 00` + 回显序号），序号固定 `0x0001`、设备号 4 字节、设备码 2 字节（3E 码零扩展）、子命令 `0002`/`0003`；长度字段在偏移 11（请求从定时器、响应从端码）；每帧字 ≤960 / 位 ≤7168；端码同 3E `0xC0xx` 表；驱动/窗口/`.bit` 读改写/回环全部复用 3E，只新写 `Mc4eCodec` |
| `ethernet-ip-cip` | Master | tcp | symbol, file | 自研，Class 3 unconnected/connected + UCMM；符号标签与 PLC-5/SLC 文件两方言、批量/分片、UDT 与在线变量树、`.acd` 离线解析 |
| `omron-cip` | Master | tcp | symbol（GVL/POU 标签） | 自研，`ethernet-ip-cip` 的方言+画像（NJ/NX）：`GVL.Var`/`Program.POU.Var`/裸标签/`Var[n]`/`Var.Member`/`Var.0` 位段；单标签读 1000B / 写 1444B（超限读逐点标坏、超限写 0x53 分片）；UDT 与 STRING 拒绝；`transport=connected` 走 LargeForwardOpen + SendUnitData |
| `fins` | Master | tcp, udp | register | 自研，同一 `fins` 按 `transport` 走 FINS/TCP 或 FINS/UDP；0101/0102 字/位读写、连续地址合并成窗 |
| `ads` | Master | tcp | symbol | 自研，AMS/TCP 符号名 → 句柄 → 值；ReadWrite / ReadState / ReadDeviceInfo，`0x711` 自愈 |
| `iec104` | Master | tcp | register（`ca:ioa`） | 自研，APDU 直载 TCP（无 TPKT/COTP）、STARTDT/STOPDT/TESTFR、总召唤读、单点/设定写、时钟同步 |
| `bacnet` | Master | udp | object | 自研，16 黄金帧 + 主站↔内置从站回环 |
| `opcua` | Master + Server | tcp | symbol | 南向客户端用官方栈；北向服务端暴露为北向通道 |
| `mqtt` | Master（南向） | tcp | symbol | 主题过滤器 + JSON 字段提取 |
| `virtual` | Both | none | register, symbol | 波形模拟 |

> 内置从站（仅仿真，用于回环）：`modbus`(TCP)、`s7`（含 Fetch/Write）、`ppi`、`mitsubishi`(MC 3E；回环另含 1E/1C/4E)、`bacnet`、`fins`、`ads`、`iec104`。

**关键**：Modbus / S7 / Fetch/Write / PPI / MC 3E/4E / EtherNet-IP CIP / FINS / ADS / BACnet / IEC 104 都是自研、逐字节黄金帧 + 主站↔从站回环验证过的。这些块和 Snet **直接重叠**，没有理由换——Snet 不会比你的验证更可信。

## 3. Snet 全协议清单 vs 你的缺口

### 3.1 与现有实现重叠（不建议换）

| Snet 包 | 与你现有 | 结论 |
|---|---|---|
| `Snet.Modbus` | modbus-tcp/udp/rtu/ascii + over-tcp 变体 | 重叠，保留自研（传输×分帧两维已补齐） |
| `Snet.Siemens` | s7 | 重叠，保留自研（S7comm 走 ISO-on-TCP；Fetch/Write 与 PPI 已另行自研，见 §3.2） |
| `Snet.Opc` | opcua | 重叠，你南向已用官方栈 |

### 3.2 真正的增量（尚未实现的部分）

> Wave 2 已自研补齐 EtherNet/IP + CIP、FINS、ADS/AMS、IEC 60870-5-104 四块，下表把它们
> 从「增量」移出、只剩变体级补全。全新厂商与仪表规约仍是真缺口。

| Snet 包 | 协议 | 你当前 | 桥接难度 / 备注 |
|---|---|---|---|
| `Snet.Mitsubishi` | 三菱 MC/FX/A1E/A3C/A4C/CIP（16 变体） | 已自研 3E（二进制/ASCII）、A 兼容 1E 二进制/ASCII、计算机链接 1C 与 iQ-R 4E | 低-中：只剩 UDP 与 Q/L 的 4E、FX 串行、A1E/A3C/A4C 等变体 |
| `Snet.Siemens` | PPI/PPIOverTcp/FetchWrite/S7Plus | 已自研 S7 主站 + Fetch/Write 主站 + PPI 主站 | 中：FetchWrite / PPI 已补齐（`siemens-fetch-write` 证据 `fetchwrite/*` 50 条、`siemens-ppi` 证据 `ppi/*` 33 条）；缺 S7Plus（1200/1500 优化协议，明确不做） |
| `Snet.AllenBradley` | Micro800/DF1 | 已自研 EtherNet/IP + CIP（含 PLC-5/SLC 文件寻址）+ DF1 全双工（`ab-df1`） | 中：DF1 串行已补齐；CSP Ethernet、CIP `Execute PCCC` 仍需补 |
| `Snet.Omron` | HostLink/HostLink C-Mode/CIP | 已自研 FINS（TCP+UDP）、CIP（`omron-cip`，NJ/NX）与 Host Link（`omron-hostlink`，FA/C-Mode） | ✅ 已补齐（Host Link 两种负载、CIP、FINS） |
| `Snet.Modbus` | UDP/RTUOverTcp/ASCIIOverTcp 变体 | 已自研 TCP/UDP/RTU/ASCII/RTUOverTcp/ASCIIOverTcp 主站 | ✅ 已补齐（三变体均有用例） |
| `Snet.Keyence` | 基恩士 MC/KV Nano（5 变体） | 无 | 中 |
| `Snet.Delta` | 台达 DVP/AS（5 变体） | Modbus 地址映射（`profile: delta-dvp`/`delta-as300`） | 低：5 个变体里 Modbus 映射已落，其余为专有帧 |
| `Snet.Panasonic` | 松下 MEWTOCOL（3 变体） | 无 | 中 |
| `Snet.Fuji` | 富士 SPH/SPB（4 变体） | 无 | 中 |
| `Snet.Yaskawa` | 安川 Memobus TCP/UDP | 无 | 中 |
| `Snet.Yokogawa` | 横河 FA-M3 Link | 无 | 中 |
| `Snet.GE` | GE SRTP | 无 | 中 |
| 国产（Inovance/XinJE/MegMeet/Vigor/WeCon/Fatek/Kossi/Cimon/LSis/Invt/Yamatake/Turck） | 各异 | Modbus 地址映射（`profile`：汇川 H3U/H5U/AM、信捷 XC/XD、麦格米特 MC） | 中：Modbus 映射已落，缺各家专有帧 |
| `Snet.Fanuc` | 发那科 FOCAS2（机器人/CNC） | 无 | 中 |
| `Snet.PQDIF` / 仪器仪表 | DLT645-1997/2007、DLT698、CJT188、IEC101/103、RKC、宇电、DAM3601、DTSU6606、IEC61850 | 无（IEC61850 列 Wave 3） | 中-高（与 PLC 模型差异大） |

表中 `Snet.Mitsubishi` 一行已不再是「全新协议」：3E 变体已自研落地（见 §2），保留该行只为
说明它还剩哪些变体没做。

### 3.3 你已有、Snet 没有或弱的

- **BACnet/IP**：Snet 清单里没有 BACnet 驱动。你有，且黄金帧验证过。
- **三菱 MC 3E/4E / EtherNet-IP CIP / FINS / ADS / IEC 104**：Snet 各有对应包，但你的是自研、
  逐字节黄金帧 + 主站↔从站回环验证过的，且只有一条干净路径。要换等于把一个验证过的实现退回黑盒。
- **IEC 60870-5-104 从站纯函数 handler**：Snet 主要做 104 主站/被动监视，你有「model/handler/server」
  分层的从站，能逐帧断言（S 帧结束标记、COT=47 否定确认等）。
- **MQTT 南向**（主题过滤 + JSON 字段提取）：Snet 的 `Snet.Mqtt` 是完整 broker，模型完全不同。
- **内置从站 / 模拟器**：你有 `virtual` 驱动 + Modbus/S7/MC 3E/4E/BACnet/FINS/ADS/IEC104 内置从站用于回环测试（1C 从站只跑在测试的 pty 上，`uic sim` 没有串口监听）。Snet 有 `Sim` 虚拟地址，但形态不同。

### 3.4 当前缺口全量矩阵（2026-12 对齐 `docs.snet.cn/protocols`）

按 Snet 协议章节的厂商目录逐项对齐，**❌ = 完全没有，◐ = 有主变体但缺变体，✅ = 已覆盖**：

| 类别 | Snet 厂商/协议 | 状态 | 尚缺 |
|---|---|---|---|
| 欧美 PLC | 西门子 Siemens | ✅ | （S7 + Fetch/Write + PPI 全落；S7Plus 为明确的非目标，见 `protocol-status.md`） |
| 欧美 PLC | 罗克韦尔 AllenBradley | ◐ | DF1 全双工已补齐（`ab-df1`）；CSP Ethernet、CIP `Execute PCCC` 仍需补 |
| 欧美 PLC | 倍福 Beckhoff | ✅ | （ADS 已落，仅差官方路由器封装） |
| 欧美 PLC | 通用电气 GE | ❌ | SRTP |
| 日系 PLC | 三菱 Mitsubishi | ◐ | 3E 二进制 + ASCII、A 兼容 1E 二进制/ASCII、计算机链接 1C（格式 1/4）、iQ-R 4E 均已落地；缺 UDP 与 Q/L 的 4E、FX Serial 编程口、A1E、A3C、A4C |
| 日系 PLC | 欧姆龙 Omron | ✅ | （FINS + Host Link FA/C-Mode + CIP 非连接式/连接式全落） |
| 日系 PLC | 基恩士 Keyence | ◐ | MC 二进制 / ASCII 已落（`keyence-mc-3e` / `-ascii`）；缺旧 KV 单值（TCP 8501）、Nano Upper Link、DL-EN1、SR-2000 |
| 日系 PLC | 安川 Yaskawa | ❌ | Memobus TCP/UDP |
| 日系 PLC | 横河 Yokogawa | ❌ | FA-M3 Link |
| 日系 PLC | 富士 Fuji | ❌ | SPH/SPB |
| 日系 PLC | 松下 Panasonic | ◐ | FP7 MC 3E 已落（`panasonic-mc-3e`）；缺 MEWTOCOL-COM/DAT（另属 ASCII 族）与 FP0R 串口 |
| 日系 PLC | 丰田 Toyota / 东方马达 OrientalMotor | ❌ | Puc Serial / EIP |
| 国产 PLC | 汇川 Inovance | ◐ | Modbus 地址映射（H3U/H5U/AM，`profile`）与计算机链接（`inovance-computer-link`）已落；缺 EasyNet |
| 国产 PLC | 信捷 XinJE | ◐ | Modbus 地址映射（XC/XD，`profile`）已落；缺内部 TCP 24 位地址 |
| 国产 PLC | 台达 Delta | ✅ | DVP/AS300 走 Modbus `profile`（含分段区） |
| 国产 PLC | 麦格米特 Megmeet | ✅ | MC 系列走 Modbus `profile: megmeet-mc`（D/R/M） |
| 国产 PLC | 丰炜 / 维控 / 永宏 | ❌ | 各 2~3 变体 |
| 其他 | 科伺 / 西蒙 / LS 产电 / 英威腾 / 山武 / 图尔克 / 发那科 | ❌ | 各 1~2 变体（发那科为 FOCAS2 机器人/CNC） |
| 通用 | Modbus | ✅ | （TCP/UDP/RTU/ASCII/RTUOverTcp/ASCIIOverTcp 全矩阵） |
| 电力/仪表 | IEC 61850（MMS/SCL/GOOSE/SV/PTP/录波） | ❌ | 整块（列 Wave 3） |
| 电力/仪表 | IEC 60870-5-101 / 103、被动监视/取证/回放 | ❌ | 串口 101、保护 103、取证 |
| 电力/仪表 | PQDIF 电能质量 | ❌ | 整块 |
| 电力/仪表 | DLT645-1997/2007、DLT698、CJT188 | ❌ | 电表/水气热表 |
| 电力/仪表 | RKC、宇电 Yudian、DAM3601、DTSU6606 | ❌ | 温控/采集/三相表 |
| OPC | OPC UA 客户端 + 服务端 | ✅ | （None / Basic256Sha256 / 匿名） |
| OPC | OPC DA（COM）Client、OPC DA HTTP Forward | ❌ | 整块 |
| 通用 | Freedom（自定义 TCP/UDP/Serial 字节协议） | ❌ | 整块 |
| 通用 | 数据库采集 DB | ❌ | 整块 |
| 中间件 | MQTT | ✅ | （北向发布 + 南向订阅 + 下行命令） |
| 中间件 | Kafka / RabbitMQ / RocketMQ / NetMQ / Netty / TEP / Redis / RPC | ❌ | 整块 |

> **统计**：Snet 协议章节约 36 种驱动 / 40+ 厂商；当前覆盖 30 个协议（8 个 PLC 现场总线族）。
> 日系 8 家里 5 家已落一页以上，其中欧姆龙一页不少（FINS + Host Link FA/C-Mode + CIP 两种传输），
> 三菱/基恩士/松下/罗克韦尔仍缺变体，西门子 3 页全绿，其余厂商仍缺；
> 变体级缺口集中在已覆盖的 4 个厂商（三菱/罗克韦尔/基恩士/松下）——
> Modbus 的六个传输变体、MC 3E 的三个换表变体、MC A 兼容 1E（二进制 + ASCII）、计算机链接 1C（FX Links 格式 1/4）、
> 西门子 Fetch/Write 与 PPI、iQ-R 4E（MC R Binary）、欧姆龙 CIP（非连接式 + 连接式）、欧姆龙 Host Link（FA + C-Mode）、
> Modbus 的 8 档厂商地址映射已全部补齐，不再算缺口
> （其中的 1E/1C/4E/Fetch/Write/CIP 方言/Host Link/汇川 Computer Link/AB DF1/西门子 PPI 是新协议名，故协议数 30；`profile` 仍只是设备标签）。
>
> 同一批缺口的**另一份口径**（按 ThingsGateway 的 PLC 厂商页，20 组 / 51 页）见
> [plc-vendor-gap-assessment.md](plc-vendor-gap-assessment.md)。两份都按代码核对，结论一致：
> 已覆盖协议族的缺口在「同帧换编码/换软元件表」，不在缺框架。

## 4. 三条集成路径对比

| | 方案 A：适配器桥接 | 方案 B：进程/ALC 隔离 | 方案 C：不引入 |
|---|---|---|---|
| 做法 | 为需要的每个 Snet 协议写 `IDaqFactory` 壳，内部委托 Snet 的 `IDaq` | Snet 驱动跑独立进程，IPC 对接 | 维持现状 / 按需自研 |
| 改动面 | 引擎/北向/outbox/配置**全不动** | 加一层 IPC 服务，改动面最大 | 零 |
| 运行时污染 | ⚠️ 引入 `Snet.Core`（自带 WebAPI 宿主/Serilog/事件总线/缓存/插件系统），与现有 outbox/metrics/日志/调度器**重叠** | ✅ 隔离干净 | ✅ 无 |
| 丢失的验证 | 现有黄金帧验证保留（自研协议不动），但 Snet 侧只能靠它的 `Sim` 冒烟，拿不到逐字节黄金帧 | 同左 | ✅ 全保留 |
| 工作量/协议 | 中：`addressName` → Snet `Address` 翻译 + `OperateResult` → 质量码 + 生命周期适配（1c 已删能力四态，无需再映射） | 一次性 IPC 框架 + 每协议适配 | 每协议自研，高 |
| 热重载 | Snet 的 `AssemblyLoadContext` 热重载你用不上（你已有配置热更新 + actor 重启） | 同左 | — |

## 5. 关键判断点

1. **协议清单重叠度**：缺的仍主要是 Snet 独有的国产-日系 PLC（Delta/Inovance/XinJE 等全新厂商，以及 Keyence/Panasonic 的非 MC 变体）+ 仪表规约；MC 3E（含基恩士/松下换表）、EtherNet/IP、FINS、ADS、IEC104 已自研补齐，这些重叠协议再桥接就没意义了（见 §3.4）。
2. **`Snet.Core` 运行时成本**：它自带 WebAPI 宿主，而你自己就是 WebAPI，这是最刺眼的重叠点。方案 B 能规避但工作量翻倍。版本强约束（所有包同主版本，混用 `MissingMethodException`），升级节奏由它定。
3. **验证哲学倒退**：Snet 是黑盒第三方，只能靠它自己的 `Sim` 冒烟，拿不到你习惯的逐字节黄金帧。

## 6. 倾向（未动手，供决策）

- **缺几个特定 PLC 厂商协议** → 走**方案 A 适配器**，只桥接缺的那几个；`Snet.Core` 的 WebAPI 宿主副作用要先做 PoC 验证它会不会抢占端口/抢日志。
- **缺的是仪表规约（电表/水表/IEC104）** → 这些和现有 PLC 模型差异最大，更适合**独立微服务**对接，而不是塞进主网关驱动层。
- **缺 1–3 个协议** → 自研可能比引入 47 包框架 + 写适配器 + 收拾运行时冲突更省。MC 3E 就是
  现成证据：一个变体从编解码、驱动到内置从站与 65 条 mc/ + 27 条 4e/ 回环/表级用例，全程可逐字节验证，没有
  引入任何外部运行时；「同帧换表」的三个新协议只加了表与 5 条回环，没有复制窗口/字节序逻辑。
- **只是想要「统一驱动框架」理念** → 1c 之后你的 `IDaq`/`DaqSession`/`addressName` **已经是**一套统一抽象（而且就是 Snet 形状的），Snet 的 `DaqAbstract` 不会让你更统一，只会是第二套。

## 7. 建议的下一步（二选一，都还不动代码）

1. **PoC 骨架**：挑一个你确实缺的协议（如 `Snet.Omron` 的 FINS，或 `Snet.Driver` 里的电表规约 DLT645/CJT188），写一个适配器骨架，落实地址/能力/错误三处翻译点 + `Snet.Core` 副作用实测，直观看到工作量。**不要再用 `Snet.Mitsubishi` 当例子**——MC 3E / 1E / 1C / 4E 已自研落地并有用例覆盖，它恰好证明了「自研一个变体」比桥接一个 47 包框架更可控；剩余缺口是 Delta/Inovance/XinJE 等全新厂商、基恩士/松下的非 MC 变体、三菱的 FX/A3C/A4C 老变体、
以及仪表规约这些（清单见 §3.4）。
2. **先定清单**：先明确你到底缺哪几个协议，用第 3 节的增量表对齐，再决定 A/B/C。
