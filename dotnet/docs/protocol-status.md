# 协议实现现状

这份文档回答一个问题：**列出来的协议，这个版本到底做到哪一步了。**
「做到了」按代码与测试说话，不按文档承诺说话；没做的部分写清楚是「产品明确不做」
还是「本版本没做完」，两者的补法完全不同。

状态口径：

| 状态 | 含义 |
|---|---|
| **已实现** | 代码 + 黄金帧/端到端用例都在，能按文档配置直接跑 |
| **部分实现** | 主路径可用，但有明确的缺口（下面逐条列） |
| **仅服务端** | 只实现服务端角色，客户端（取数）没有 |
| **未实现** | 没有代码；给出扩展点与工作量级 |
| **不适合本架构** | 不是「没排期」，而是与「请求/响应 + 点位轮询」的模型冲突，需要独立进程或专用硬件 |

## 1. 总览

| 协议 | 角色 | 状态 | 代码位置 | 对应需求 |
|---|---|---|---|---|
| Modbus TCP | 主站 | 已实现（含厂商地址映射 profile，8 档） | `Uic.Driver.Modbus` | FR-COL-01 |
| Modbus UDP | 主站 | 已实现（MBAP over 数据报） | `Uic.Driver.Modbus` + `Uic.Transport` | FR-COL-01 |
| Modbus RTU | 主站 | 已实现 | `Uic.Driver.Modbus` + `Uic.Transport` | FR-COL-02 |
| Modbus ASCII | 主站 | 已实现 | `Uic.Driver.Modbus` + `Uic.Transport` | FR-COL-02 |
| Modbus RTU over TCP | 主站 | 已实现 | `Uic.Driver.Modbus` + `Uic.Transport` | FR-COL-02 |
| Modbus ASCII over TCP | 主站 | 已实现 | `Uic.Driver.Modbus` + `Uic.Transport` | FR-COL-02 |
| Modbus TCP | 从站 | 已实现（仅仿真） | `Uic.Sim.Modbus` | FR-COL-03 |
| Modbus RTU/ASCII | 从站 | 未实现 | — | FR-COL-03 的延伸 |
| 虚拟设备 | 主站侧 | 已实现 | `Uic.Driver.Virtual` | FR-COL-07 |
| OPC UA | 服务端 | 已实现（匿名 + None） | `Uic.OpcUa` | 北向 FR-NOR（姿态由 `opcua/server_options_are_anonymous_and_none_only`、`opcua/server_endpoint_advertises_only_none_and_anonymous` 钉住） |
| OPC UA | 客户端 | 已实现（None / Basic256Sha256） | `Uic.Driver.OpcUa` | FR-COL-05 |
| MQTT | 北向发布 | 已实现（3.1.1） | `Uic.Northbound` | FR-NOR-04 |
| MQTT | 北向下行命令 | 已实现（白名单） | `Uic.Northbound/MqttCommandSink.cs` | FR-OPS 远程命令 |
| MQTT | 南向订阅取数 | 已实现（只读） | `Uic.Codec.Mqtt` + `Uic.Driver.Mqtt` | FR-COL-06 |
| REST + SSE | 北向 | 已实现 | `Uic.Northbound/RestApi*.cs` | FR-NOR-01..03 |
| S7comm（西门子） | 主站 | 已实现 | `Uic.Codec.S7` + `Uic.Driver.S7` | FR-COL-04 |
| S7comm | 从站 | 已实现（仅仿真） | `Uic.Sim.S7` | FR-COL-04 的自测 |
| Fetch/Write（西门子，S5 协议族） | 主站 | 已实现（16 字节定长头、普通 TCP、无握手） | `Uic.Codec.S7` + `Uic.Driver.S7` | FR-COL-04 的同厂商老帧（老 S7-300/400 + CP343-1/CP443-1 上的 S7comm 是被动连接，`s7` 连不上，只能走这条） |
| Fetch/Write | 从站 | 已实现（仅仿真；只在测试回环上用，不接 `uic sim`） | `Uic.Sim.S7` | Fetch/Write 的自测 |
| BACnet/IP | 主站 | 已实现（对象读写、RPM、响应分段、COV） | `Uic.Codec.Bacnet` + `Uic.Driver.Bacnet` | FR-CFG-01 的 object 寻址 |
| BACnet/IP | 从站 | 已实现（仅仿真） | `Uic.Sim.Bacnet` | FR-CFG-01 的自测 |
| MC 3E 族（三菱 / 基恩士 / 松下；二进制 / ASCII） | 主站 | 已实现 | `Uic.Codec.Mitsubishi` + `Uic.Driver.Mitsubishi` | FR-COL-13（PRD 之外，Wave 2 首个补齐；同帧换表解锁基恩士 2 页、松下 1 页） |
| MC A 兼容 1E（三菱；二进制） | 主站 | 已实现 | `Uic.Codec.Mitsubishi` + `Uic.Driver.Mitsubishi` | FR-COL-13 的同族老帧（Wave 2 内补；软元件码 2 字节、请求/响应都没有长度字段） |
| MC 计算机链接 1C（三菱；ASCII、串口） | 主站 | 已实现 | `Uic.Codec.Mitsubishi` + `Uic.Driver.Mitsubishi` | FR-COL-13 的同族串行帧（控制码划界、ASCII + 和校验、无长度字段；FX3U-232/485、QJ71C24 的格式 1 / 格式 4，`frameFormat` 标签选择） |
| 计算机链接 1C（汇川 H1U/H2U/H3U；同一套 1C 帧换表） | 主站 | 已实现 | `Uic.Codec.Mitsubishi` + `Uic.Driver.Mitsubishi` | 协议数 27 → 28（PRD 之外；同一套帧体换表：`X/Y` 八进制、位 `T/C` 裸字母、站号 `00`–`0F`、PC 号固定 `FF`、缺省格式 4） |
| MC 3E / 1E / 1C 族 | 从站 | 已实现（仅仿真；1C 走 pty 回环，不接 `uic sim`；1C 从站可指定三菱/汇川两张表） | `Uic.Sim.Mitsubishi` | MC 的自测（一个监听口只说一代帧） |
| EtherNet/IP + CIP（罗克韦尔/AB） | 主站 | 已实现 | `Uic.Codec.EipCip` + `Uic.Driver.EipCip` | FR-COL-14（PRD 之外，Wave 2 第二个补齐） |
| DF1 全双工串行（AB；SLC 5/03/5/04、MicroLogix） | 主站 | 已实现 | `Uic.Codec.Df1` + `Uic.Driver.Df1`（`Df1Factory`） | 协议数 28 → 29（PRD 之外；`DLE STX…DLE ETX` + BCC/CRC、`0F/A2` 读 / `0F/AA` 写、`N/B/F/T/C` 文件表寻址；半双工轮询与 CSP、`Execute PCCC` 明确不做） |
| PPI（西门子 S7-200；RS-485 / 串口服务器） | 主站 | 已实现 | `Uic.Codec.Ppi` + `Uic.Driver.Ppi`（`PpiFactory`） | 协议数 29 → 30（PRD 之外；`68 LE LER 68 DA SA FC … FCS 16` + 累加和 FCS、两段式事务（`E5` → 确认 → 数据帧）、V = area `0x84` + DB1；多主令牌环、STOP/RUN、密码读取、`SM`/`S`/`T`/`C`/`HC` 明确不做） |
| PPI | 从站 | 已实现（仅仿真；pty + TCP 回环） | `Uic.Sim.Ppi` | PPI 的自测 |
| EtherNet/IP + CIP | 从站 | 已实现（仅仿真） | `Uic.Sim.EipCip` | CIP 的自测 |
| 欧姆龙 CIP（NJ/NX） | 主站 | 已实现（`ethernet-ip-cip` 的方言+画像：GVL/POU 标签、1000/1444B 上限、Connected） | `Uic.Codec.EipCip` + `Uic.Driver.EipCip`（`OmronCipFactory`） | 协议数 25 → 26（PRD 之外，复用 CIP 栈的 dialect 补齐） |
| FINS（欧姆龙） | 主站 | 已实现（TCP + UDP、字/位读写） | `Uic.Codec.Fins` + `Uic.Driver.Fins` | FR-COL-15（PRD 之外，Wave 2 第三个补齐） |
| FINS（欧姆龙） | 从站 | 已实现（仅仿真） | `Uic.Sim.Fins` | FINS 的自测 |
| Host Link（欧姆龙；FA / C-Mode） | 主站 | 已实现（ASCII 外壳 + FCS；`mode=fins` 走 FA 直连四字节头，`mode=cmode` 走 RR/RD/WR/WD；串口或 TCP） | `Uic.Codec.HostLink` + `Uic.Driver.HostLink`（`HostLinkFactory`） | 协议数 26 → 27（PRD 之外，补齐欧姆龙 Host Link 两页） |
| Host Link（欧姆龙） | 从站 | 已实现（仅仿真；TCP + pty 回环） | `Uic.Sim.HostLink` | Host Link 的自测 |
| ADS/AMS（Beckhoff TwinCAT） | 主站 | 已实现（AMS/TCP、符号读写、ReadWrite） | `Uic.Codec.Ads` + `Uic.Driver.Ads` | FR-COL-16（PRD 之外，Wave 2 第四个补齐） |
| ADS/AMS | 从站 | 已实现（仅仿真） | `Uic.Sim.Ads` | ADS 的自测 |
| Host Link（欧姆龙） | 从站 | 已实现（仅仿真；TCP + pty 回环） | `Uic.Sim.HostLink` | Host Link 的自测 |
| IEC 60870-5-104 | 主站 | 已实现（APDU 直载 TCP、总召唤读、单点/设定写、时钟同步） | `Uic.Codec.Iec104` + `Uic.Driver.Iec104` | FR-COL（Wave 2 第五个补齐） |
| IEC 60870-5-104 | 从站 | 已实现（仅仿真） | `Uic.Sim.Iec104` | IEC 104 的自测 |
| IEC 61850 | 客户端 | 未实现 | — | Wave 3 |
| PROFINET IO | 主站/从站 | 不适合本架构 | — | 全局明确不做 |
| EtherCAT | 主站 | 不适合本架构 | — | 全局明确不做 |
| GB/T 28181 | 客户端 | 不适合本架构 | — | 全局明确不做 |

先给结论：

- **能用的是 Modbus 六个变体（主站）+ Modbus TCP 从站 + S7 主站 + Fetch/Write 主站 + BACnet/IP 主站 +
  三菱 MC 3E / A 兼容 1E / 计算机链接 1C 主站 + EtherNet/IP CIP 主站 + AB DF1 全双工主站 +
  西门子 PPI 主站（S7-200） + 欧姆龙 CIP 主站（NJ/NX） +
  FINS 主站 + Host Link 主站（欧姆龙 FA/C-Mode） + ADS/AMS 主站 + OPC UA 客户端 + MQTT 订阅方 + 虚拟设备**，北向是
  REST/SSE/MQTT/OPC UA 服务端。这条链路是完整的，带黄金帧和端到端用例。
- **MQTT 南向（FR-COL-06）已实现**：主题过滤器寻址、JSON 字段取值、QoS0/1、TLS、
  断线重订阅。采集主路径仍是调度器轮询，`ReadAsync` 读的是驱动内缓存（见 §3.5）。
- OPC UA 客户端有两处**已验证边界**，不要当成「全都能接」：订阅没有接入采集主路径
  （仍是轮询），Basic256Sha256 没有仓内端到端（见 §3.4）。
- **BACnet/IP 已实现**：对象读写、ReadPropertyMultiple、响应分段重组、COV 订阅、
  数组元素索引与写优先级；COV 通过可选订阅会话提供，采集主路径仍轮询（见 §2.4）。
- **MC 已落一族主站**（10 个协议名）：三菱 Q/L 的二进制/ASCII（`mitsubishi-mc-3e` /
  `mitsubishi-mc-3e-ascii`）、基恩士 KV 的二进制/ASCII（`keyence-mc-3e` / `keyence-mc-3e-ascii`）、
  松下 FP7 的二进制（`panasonic-mc-3e`），A 兼容 1E 二进制/ASCII（`mitsubishi-a1e` /
  `mitsubishi-a1e-ascii`）、计算机链接 1C（`mitsubishi-1c`，**ASCII、串口**）与汇川的计算机链接
  （`inovance-computer-link`，**同一套 1C 帧换表**：`X/Y` 八进制、位 `T/C` 用裸字母、站号 `00`–`0F`、
  缺省格式 4），以及 iQ-R 的 4E
  二进制（`mitsubishi-mc-4e`，副头带序号、设备号 4 字节、设备码 2 字节、子命令 `0002/0003`）。
  字/位软元件批量读写、`D:n.bit` 位寻址，黄金帧与主站↔内置从站回环验证；3E 内差异只是
  **软元件表**与**位寻址口径**，1E 换了一代帧（无长度字段、2 字节软元件码、每帧 256 点，
  二进制与 ASCII 两种编码），1C 则是串行模块的 ASCII 帧（`ENQ/ACK/NAK/STX/ETX` 划界、
  两位和校验、十六进制软元件编号；汇川用同一套帧体换表——`X/Y` 八进制、位 `T/C` 裸字母、
  站号 `00`–`0F`），消息封装分格式 1/4（格式 4 = 格式 1 + 尾部 `CR LF`，
  设备标签 `frameFormat`）；4E 是 iQ-R 方言（副头多 4 字节序号、软元件区 6→8 字节、
  子命令 `0002/0003`、每帧字 960 / 位 7168 点）。
  TCP 上无 UDP，也不做 Q/L 的 4E（本版只做 iQ-R 方言：`0002/0003` + 4 字节设备号 + 2 字节码），
  也无 A1E/A3C/A4C；1C 只做格式 1/4、只走串口；`.bit` 写是读-改-写非原子；
  松下位区只做 bool（不含位区字读）（见 §2.5）。
- **EtherNet/IP + CIP 已落主站**（罗克韦尔/AB，Class 3 unconnected/connected + UCMM），符号
  标签与 PLC-5/SLC 500 文件地址两方言、标量与数组读写、对象属性读、批量/分片、位读写、
  UDT 结构体与在线变量树、`.acd` 离线解析；不做 Class 1 I/O 与 CIP Security（见 §2.6）。
- **AB DF1 全双工已落主站**（SLC 5/03/5/04、MicroLogix；`ab-df1`）：`DLE STX … DLE ETX` + BCC/CRC
  组帧（数据区 `0x10` 线上加倍、BCC 只算一个），应用层 `0F/A2` 保护类型化读 / `0F/AA` 写，
  文件表寻址 `N/B/F/T/C`（含 `/bit` 与 `.PRE/.ACC` 子元素），数据区 `DCBA` 整段反转
  （SLC 只有一种线上口径，忽略点位 `byteOrder`）；串口或串口服务器转 TCP。半双工轮询
  （PLC-5 / SLC 5/01 / 5/02）与 CSP、`Execute PCCC` 不做（见 §2.12）。
- **西门子 PPI 已落主站**（S7-200 的 RS-485 编程口 / PPI 电缆；`siemens-ppi`）：
  `68 LE LER 68 DA SA FC … FCS 16` 变长帧 + 累加和 FCS（覆盖 DA…末数据字节），两段式事务
  （作业 → `E5` → 确认 `10 DA SA 5C FCS 16` → 数据帧；也兼容直接回数据帧的一阶段从站）；
  应用层复用 `Uic.Codec.S7` 的 S7 作业，V 内存 = area `0x84` + DB1、I/Q/M = `0x81/0x82/0x83`、
  AI/AQ = `0x06/0x07`（只字）。串口或串口服务器转 TCP；多主令牌环、STOP/RUN、密码读取与
  `SM`/`S`/`T`/`C`/`HC` 不做（见 §2.13）。
- **欧姆龙 CIP 已落主站**（NJ/NX，`omron-cip`）：同一套 CIP 栈换「方言 + 画像」——GVL/POU/裸标签、
  位段、单标签读 1000B / 写 1444B（超限读拒绝、超限写分片）、UDT 与 STRING 明确拒绝、
  `transport=connected` 走 LargeForwardOpen + SendUnitData（见 §2.7）。
- **FINS 已落主站**（欧姆龙 CS/CJ/CP 系列，本地网络 + 内存区读写）：同一份 `fins` 协议
  按 `transport` 走 FINS/TCP 或 FINS/UDP，0101/0102 字/位读写、连续地址合并成窗；
  不做跨网络层路由与 CMND 等其它命令族（见 §2.8）。
- **Host Link 已落主站**（欧姆龙 CP/CJ 系列的 RS-232C 口，也可经串口服务器转 TCP）：
  按 `mode` 选负载——`fins`（缺省）走 `FA` 帧（ASCII 外壳 + 直连四字节 FINS 头，全部内存区与位访问），
  `cmode` 走 `RR/RD/WR/WD`（只有 CIO/DM 字访问，无位命令）；FCS 逐字符异或、响应带等待时间回显、
  读窗口分别卡在 250 字 / 30 字；不做跨网络路由、C-mode 位与时钟命令、多帧拼接（见 §2.8.1）。
- **ADS/AMS 已落主站**（Beckhoff TwinCAT，AMS over TCP）：符号名 → 句柄 → 值的标准路径、
  标量/数组读写、ReadWrite 与 ReadState/ReadDeviceInfo 探活、0x711 在线变更自愈；
  不做订阅（AddNotification）、UDP 承载、AMS 路由与符号浏览（见 §2.9）。
- **IEC 60870-5-104 已落主站**（电力 RTU/站内远动）：APDU 直接承载于 TCP 字节流
  （`0x68`+长度自定界，**没有 TPKT/COTP**）、STARTDT/STOPDT/TESTFR、总召唤快照逐点位取值、
  单点（C_SC_NA_1）与短浮点设定（C_SE_NC_1）命令 + 激活确认、时钟同步（C_CS）确认；
  值字节序为 Mode 1（小端在前）→ `DataFormat.DCBA`，复用 `ValueCodec`；不做
   TCP 连接外的 TPKT/COTP、文件传输（FT1.2）与带时标类型（见 §2.10）。
- **Fetch/Write 已落主站**（西门子 S5 协议族，`siemens-fetch-write`）：16 字节定长头直接落在
  普通 TCP 上，**没有 TPKT/COTP、没有握手、没有帧序号**，严格一问一答；ORG 01–04
  （DB/M/I/Q），长度字段随区而变（DB 按字、M/I/Q 按字节）；老 S7-300/400 配 CP343-1/CP443-1
  时 S7comm 是被动连接，`s7` 主站连不上，这条是现场唯一接法。不做 T/C（ORG ID 未在官方
  16 字节头文档中定义）、不做 ISO 承载（见 §2.11）。
- **PROFINET、EtherCAT、GB/T 28181 不在协议路线图内**，原因是它们与轮询式采集模型
  冲突或需要专用硬件，不是「以后补个驱动」的事（见 §4）。

## 2. Modbus：唯一做透的协议族

### 2.1 主站（TCP / UDP / RTU / ASCII / RTU-over-TCP / ASCII-over-TCP）

六个变体共用同一份 PDU 编解码（`Uic.Codec.Modbus`），差异只在分帧与传输：

| 能力 | 实现情况 |
|---|---|
| 功能码 | FC 1/2/3/4/5/6/15/16/20/21（读线圈、读离散输入、读保持/输入寄存器、写单线圈/单寄存器、写多线圈/多寄存器、读/写文件记录） |
| 区域 | 保持寄存器、输入寄存器、线圈、离散输入 |
| 地址写法 | `area:offset[.bit]`、Modbus 参考号（仅 CSV 导入）、`file:1:0` 文件记录；配了设备标签 `profile` 时可直接写厂商软元件名（`D100`/`X10`/`MW100`，见下文） |
| 位访问 | 支持位/字混读，按区域自动拆窗 |
| 批量窗口 | 读寄存器 ≤125、写寄存器 ≤123、读位 ≤2000、写位 ≤1968（协议上限），相邻地址自动合并，跨空洞不合并；文件记录单次数据 ≤244 字节（122 个寄存器），按「一点一帧」请求 |
| 异常码 | 01 非法功能 / 02 非法地址 / 03 非法值 / 04 从站故障 / 05 确认 / 06 从站忙 / 08 存储校验错 / 0A 网关路径不可用 / 0B 网关目标无响应，九码全部映射到质量码与错误文本、不把异常响应当成功；其中 04/05/06/08/0B 归为临时性失败（`ErrorKind.Temporary`），01/02/03/0A 归为永久性失败。**1c 起引擎的重试/熔断只看「本轮是否全坏 + 剩余次数」，不再按这个分类分叉**，分类只用于质量码与错误文本（每码的 `ErrorKind` 由 `codec/exception_codes_map_to_kinds` 逐码钉住） |
| 写回显 | FC05/06/16 的响应必须与请求逐字节一致（地址、值或数量）；不一致按协议错处理，不报「写入成功」 |
| 字节序 | ABCD / CDAB / BADC / DCBA，点位级可覆盖设备级；只影响 32/64 位数值，`string`/`bytes` 按原样字节流读写 |
| 数据类型 | Snet 40 值（标量 23 + 数组 17）：bool/byte、有/无符号 16/32/64（含 `short`/`uint` 等别名）、float32/float64（`Float`/`Double`）、string、bytes（`ByteArray`）、datetime/date/time（8 字节 int64 Unix 毫秒 UTC）；BCD 已退出 |
| 数组 | 定宽数值类型可配 `count`（元素个数）成定长数组；逐元素套字节序与缩放，单点位上限 125 寄存器 |
| TCP | MBAP + 事务号校验；事务号不匹配直接丢弃（防止把上一次超时的迟到响应当成新结果） |
| UDP | MBAP over 数据报：一条数据报即一整帧，不能按长度二次读；事务号/单元号校验与 TCP 同，丢包即失败、不重传 |
| RTU | CRC16；帧边界按功能码/字节数推导；发送前清空输入缓冲；3.5 字符帧间静默；同一串口半双工串行 |
| ASCII | `:` 起始、LRC 校验、CRLF 结束 |
| RTU over TCP | 同一份 RTU 帧（CRC16、无 MBAP）走 TCP 流；TCP 有序可靠，不做 3.5 字符静默 |
| ASCII over TCP | 同一份 ASCII 帧（`:`/LRC/CRLF）走 TCP 流；同样不做帧间静默 |
| 串口参数 | 端口、300–921600 波特率、数据位、`none/odd/even/mark/space` 校验、`one/onePointFive/two` 停止位、读超时 |
| 超时与重试 | 设备级 `timeout` + `retries`（只重试临时性失败）；重试前断开重连 |
| 探活 | 连接建立时读一个保持寄存器，确认链路与会话都可用 |

帧间静默由 `ModbusSerialTiming` 计算：3.5 个字符时间（每字符 11 位），
9600 bps 约 4 ms；>19200 bps 按规范固定 1.75 ms。计时挂在物理串口上，
同一根 RS-485 上多台从站交替发请求时也共享这段静默；超时后同样重新计时，
避免迟到响应撞进下一次事务。帧边界仍由长度字段/功能码与 CRC 判定。

分帧与链路的解耦点是 `IFramingChannel`（`Uic.Driver.Modbus` 内部）：`SerialFramingChannel` 包一条
物理串口（总线互斥 + 3.5 字符静默），`StreamFramingChannel` 包一条 TCP 字节流（无互斥、无静默），
`RtuFraming`/`AsciiFraming` 只依赖这个接口。所以 RTU/ASCII over TCP 不是复制了一份帧逻辑，而是
同一份帧逻辑换了一条字节来源；UDP 另起 `UdpFraming`，因为「一条数据报即一整帧」是读语义上的差异。

测试证据：`golden/*`（24 份 Modbus 黄金帧，含 4 份数组帧与 4 份文件记录帧）、`codec/*`、
`serial/rtu_golden_frame_over_pty`、`serial/ascii_golden_frame_over_pty`、
`serial/half_duplex_does_not_cross_responses`、`serial/rtu_waits_between_frames`、`loopback/*`、
`modbus-profile/*`（厂商地址映射，见下文）；
文件记录的帧形状与解码拒绝坏帧见 `codec/file_record_read_frame_shape`、
`codec/file_record_write_frame_shape`、`codec/file_record_decode_rejects_bad_frames`，
主从回环与 RTU 链路见 `loopback/file_record_read_and_write_round_trip`、
`loopback/file_record_write_past_length_is_rejected`（FC21 超出定型长度回 02、记录不被撑长或改值）、
`loopback/missing_file_record_maps_to_address_error`、`serial/rtu_file_record_round_trip`；
三个新增变体各由一组用例钉住：`modbus-rtu-over-tcp/*`（RTU 帧过流、无 MBAP 头）、
`modbus-ascii-over-tcp/*`（`:`/CRLF 过流）、`modbus-udp/*`（一条数据报装整帧、进程内 UDP 从站回环）。

#### 厂商地址映射（profile）

`addressName` 除 `area:offset` 外，还可直接写**厂商软元件名**（`D100`、`M1536`、`X10`、
`T0`、`MW100`）——由设备标签 `profile` 选一张换算表把名字归一化成 `area:offset[.bit]`：

```json
"labels": { "profile": "delta-dvp" }
```

八个档位：

| profile | 覆盖 | 说明 |
|---|---|---|
| `delta-dvp` | 台达 DVP：D/M/S/X/Y/T/C | D≥4096、M≥1536 分段区按厂商公式实现 |
| `delta-as300` | 台达 AS300：D/M/SM/S/X/Y/T/C/SR/HC/E | `X`/`Y` 按「字号.位号」访问（`X1` 输入字、`X1.3` 离散位） |
| `xinje-xc` | 信捷 XC：D/M/X/Y/S/T/C | D≥8000、M≥8000 分段区按厂商公式实现 |
| `xinje-xd` | 信捷 XD/XL：D/M/X/Y/S/SM/T/C | T/C 只做触点（当前值基址未确认 → 拒绝） |
| `inovance-h3u` | 汇川 H3U：D/R/M/SM/S/TB/TW/CB/CW/X/Y | 定时器/计数器触点与当前值分写 |
| `inovance-h5u` | 汇川 H5U：D/R/B/S/X/Y | 未公布区（M/SM/TB/TW/CB/CW）明确拒绝 |
| `inovance-am` | 汇川 AM：QX/IX/MW/MD/MB/MX | 字节.位寻址（QX0.3）、双字 MD、偶数字节 MB |
| `megmeet-mc` | 麦格米特 MC：D/R/M | 只覆盖数据寄存器 + 内部继电器，其余区拒绝 |

- 位/字按 `DataType` 分叉：同名 `T0` 的 Bool 走触点（FC1/FC2）、数值走当前值（FC3/FC4）。
- 未知软元件 / 越界编号 / 位号语义不对 → 逐点 `DataTypeError`（消息列出 profile 名 + 支持集合），不拖垮整轮。
- **字内位（`D100.3`）只读**：Modbus 没有「位写保持寄存器」功能码，写会在编码阶段被拒绝。
- 逐点站号覆盖（`s=2;D100`）与 `data=`/`len=`/`bcd=` 等地址段**明确不支持**，出现即报错。
- 帧层、功能码、窗口合并、异常码分类一行不改；`profile` 缺省（`None`）时既有配置行为逐字节不变；
  证据 `modbus-profile/*` 23 条（表 + 文法/拒绝 + 标签 + 回环）。

### 2.2 从站（仿真）

`Uic.Sim.Modbus` 是一个**只用于自测与替代设备**的 TCP 从站，`uic sim` 启动：

| 能力 | 实现情况 |
|---|---|
| 传输 | 仅 TCP（MBAP） |
| 功能码 | 1/2/3/4/5/6/15/16/20/21，其余返回异常码 01 |
| 文件记录 | 文件号 → 记录号 → 寄存器数组（稀疏字典）；不存在的记录回异常码 02 而不是全 0；FC21 首次写入定型记录长度，之后只允许写前一段，超出长度回 02 |
| 地址空间 | 保持/输入寄存器各 65536 字；线圈/离散输入初始 8192 点，按需扩容 |
| 并发 | 单锁串行处理 PDU，避免半更新 |
| 单元号 | 按请求回显，不做多单元路由 |

从站的 PDU 处理器（`ModbusSlaveHandler`）与分帧无关，所以补 RTU/ASCII 从站
只需要加一层 framing，不需要重写语义。

## 2.3 S7comm 主站

`Uic.Codec.S7` 只做纯编解码（TPKT / COTP / S7 PDU），`Uic.Driver.S7` 管会话；
分层与 Modbus 一致，所以抓包排查的路径认得出来。

| 能力 | 实现情况 |
|---|---|
| 传输 | ISO-on-TCP（TPKT 4 字节头 + COTP DT），仅 TCP；端口默认 102 |
| 会话 | COTP 连接请求/确认 → Setup Communication 协商 PDU；两者都在连接建立时完成，之后每个 Job 带 PDU 引用号 |
| PDU 协商 | 请求 480，以 PLC 回应为准（240/480/960）。协商值决定**读请求自动切片**：请求项 12 字节 + 响应项 `4+data+偶对齐` 都计入预算。参数头里的项数字段只有**一字节**，因此编解码层另有一条硬上限 255 项（超过当场报 `protocol`，不截断） |
| 区域 | `db<N>` / `i`(`e`) / `q`(`a`) / `m`(`merker`) / `l` / `p`(`pe`) / `c` / `t`；DB 号嵌在区名里 |
| 寻址 | `addressName` 是 `area:字节偏移[.位号]`，`area` 取区名（`db<N>` / `i` / `q` / `m` 等）；字节偏移上限 2 097 151（3 字节位偏移字段）；`.bit` 位号限 0..7；bool 点位必须带位号 |
| 读写 | Read Var / Write Var，位访问用 BIT 传输尺寸；响应里的长度字段按传输尺寸解释（0x03–0x07 是**位**，0x09 是字节）；写输入区由 PLC 拒绝 |
| 返回码 | `0x05` 越界 / `0x0A` 对象不存在 → `address_error`（点表配错）；`0x03` → `disabled`；其余 `bad` |
| 数据类型 | 与 Modbus 共用 `Uic.Driver/ValueCodec.cs`：字节序四位、Snet 40 值（含别名与定长数组）、bool/string/bytes/datetime；BCD 已退出 |
| 探活 | 建会话 + 读 `MB0` 一个字节；只判「TCP 通」会把握手失败当成可用 |
| 明确不支持 | 符号寻址（0xB2）、S7Plus、TPDU 分片重组、一条链路上的多连接并发；都明确报错，不静默降级 |

**为什么 offset 是字节而不是寄存器**：S7 的地址本来就是 `DB1.DBW4` 这种字节+位，
`DBW3` 这种奇数字节偏移在现场很常见。按寄存器组织地址会在每个奇地址上做二次换算，
那正是把 Modbus 思维搬过来最容易错的地方。

从站 `Uic.Sim.S7` 与主站共用一个进程也能跑：`uic sim` 默认在 127.0.0.1:15102 起
S7 从站，示例配置里的 `s7-1` 设备直连它（DB1 放温度/压力/计数，M0.0 放运行状态）。

测试证据：`s7/*`（17 条黄金帧与地址解析 + 主站↔从站回环，含 PDU 切片、
位写只清一位、越界落 `address_error`、沉默 PLC 超时、断线重连），另有 `label_out_of_range_is_rejected`、
`return_code_maps_to_quality`（返回码→质量码四条映射逐码钉住）等纯函数用例。
自建 Snet 体系后驱动不再自述能力四态，故原 `metadata_declares_capabilities` 已删除。

## 2.4 BACnet/IP 主站

`Uic.Codec.Bacnet` 管 BVLC/NPDU/APDU、应用标签、RP/WP/RPM/COV 编解码与分段重组；
`Uic.Driver.Bacnet` 用常驻 UDP 接收泵按 invoke-id 配对响应并分发 COV；
`Uic.Sim.Bacnet` 提供可注入 RPM、数组、分段与 COV 的进程内从站。

| 能力 | 实现情况 |
|---|---|
| 传输 | UDP（Annex J），端口默认 47808（0xBAC0）。`Uic.Transport` 新增 `UdpByteStream`：一次读 = 一条完整数据报，不做字节流拼接 |
| 寻址 | `object:<类型>:<实例>:<属性>[:<数组索引>[:<写优先级>]]`；类型 0..1023、实例 0..4194303，数组索引 0 合法；优先级只用于写，取 1..16 |
| 读 | ReadProperty；同对象多个属性默认由 ReadPropertyMultiple 合并，可用 `labels.rpm=off|auto|require` 控制；逐属性错误独立映射 |
| 写 | WriteProperty；支持数组元素索引与 1..16 写优先级；整数组写（无索引）明确拒绝 |
| 发现 | Who-Is（广播）→ I-Am；`labels.deviceInstance` 配了就核对实例号，避免同网段回错设备 |
| 响应配对 | **按 invoke-id 配对**。UDP 上「上一条请求超时、它的响应晚到」是常态；不配对就会把别的点位的值当成这个点位的值，而质量仍是 `good` |
| 分段 | 主站重组响应侧 segmented ComplexAck、校验 sequence 并回 SegmentACK；请求侧不分段 |
| COV | SubscribeCOV/UnsubscribeCOV 与 UnconfirmedCOVNotification；通过 `ISubscriptionSession` 回调投递，按订阅者、对象、属性与索引过滤 |
| 应用标签 | null / boolean / unsigned / signed / real / double / enumerated / character-string；长度 ≥5 字节走扩展长度（LVT=5） |
| 错误映射 | object/unknown-object、property/unknown-property、resources → `address_error`；security/permission 与协议错误 → `bad` |
| 探活 | 发 Who-Is 等 I-Am；超时明确报「检查 47808/UDP 与网段」 |
| 明确不支持 | WritePropertyMultiple、RPM 数组范围读、SubscribeCOVProperty、ConfirmedCOVNotification、事件通知、请求分段、数组整体值编解码、跨 BACnet 路由器（NPDU 控制字节固定 0）；遇到明确报错或不投递，不静默降级 |

`labels.rpm` 默认 `auto`：同对象至少两个点时批量；设备 Reject 或 services 类错误后本实例记住不支持并逐点回退。`require` 不回退，`off` 始终逐点读。
COV 一台驱动实例只允许一个活动订阅；断线重建时尝试恢复订阅，失败清除状态。**COV 不接调度器**：当前仍由 `DeviceActor` 轮询采集，订阅仅通过 `ISubscriptionSession` 供显式订阅方使用。

**为什么应用标签必须真的按规范编**：BACnet 的值不是裸字节，是「标签 + 载荷」。
标签头低 3 位既是长度也是「这是个 boolean 值」的标志；长度 ≥5 时必须换成
「LVT=5 + 扩展长度字节」。这两处写错的后果不是编译失败，而是「发出去没人理」
或「读回一个看似合理的错值」——所以黄金帧是逐字节手算的，不是编码一次再解码一次。

**为什么不能逐字节扫描找关闭标签**：ComplexAck 里属性值被一对上下文标签包着
（打开 `?E` … 关闭 `?F`），看起来「往右找到第一个 `?F` 就是结尾」，但载荷是任意字节，
完全可能撞上一个合法的关闭标签——real 1.25 的编码是 `44 3F A0 00 00`，第二个字节
`0x3F` 本身就是「上下文标签 3 的关闭」。正确做法是先解出应用标签拿到确切长度，
再跳过恰好这么多字节；boolean 与 null 的值就在标签头里、没有载荷字节，按「1+长度」
算会把后面的关闭标签一起吞掉。`bacnet/ack_value_contains_closing_lookalike` 钉住这条。

**为什么从站必须统一封帧**：各 handler 只返回裸 APDU，由分发处统一加 BVLC/NPDU。
一旦成功路径封了、错误/拒绝路径漏了，主站看到的是「不是 BACnet 的流量」直接丢弃，
表现为超时而不是「对象不存在」——同一份点表配错会被误判成网络故障。
`bacnet/unknown_object_is_address_error`、`bacnet/unknown_property_is_address_error`
与 `bacnet/read_present_value_as_real` 一起钉住这条（还原成「各 handler 自己封」时三条全挂）。

**为什么读超时归驱动管、不归流层管**：`UdpByteStream` 若自挂 socket 超时，
它会先于驱动抛出泛化的超时，把「对象不存在」这类已诊断的错误盖成 `Timeout`。
所以每条请求由驱动按自己的时延预算挂 linked CTS，预算内没等到数据报就交给 deadline 循环收尾，
诊断消息由驱动按错误类决定。

测试证据：`bacnet/*` 共 70 条（38 条 codec/地址用例 + 31 条主站↔从站回环 + 1 条 `uic sim` 端到端），包含 RPM 回退、数组元素/优先级、响应分段重组与 COV 生命周期。
错误类 → ErrorKind 的四条分界（object/property/resources → `address_error`、security → `permission`、其余 → `protocol`）
由 `bacnet/error_class_maps_to_kind` 逐类钉住（`resources` 与兜底两条此前零断言，把 `resources` 误判成 bad 会让一次点表越界
触发整条链路熔断、把兜底误判成 address_error 则真正的链路故障永不熔断；两条各做过扰动验证）。
从站 `Uic.Sim.Bacnet` 与主站共用一个进程也能跑：`uic sim` 默认在 127.0.0.1:47810/UDP 起
BACnet/IP 从站（`--bacnet-port` 可改；不占标准的 47808，那一个常被现场设备或另一个
仿真实例占着），示例配置里的 `bacnet-1` 设备直连它（`analog-input:1/2/3` 放温度/压力/计数，
`binary-input:1` 放运行状态）。最后那条用例就是把这条链路串起来跑的——
编解码与驱动各自绿、`sim` 模式一读就红（端口传错、对象号种错、通道缺 `transport=udp`），
是这类改动最常见的坏法。
回环里有一条专测 invoke-id 配对（从站故意先回一条 invoke-id 不对的响应），
还原成「收到就用」会立刻失败。

## 2.5 MC 3E / A 兼容 1E / 计算机链接 1C / iQ-R 4E 族（三菱 / 基恩士 / 松下 / 汇川）主站

一家/一代一页、一个协议名（1C 是唯一例外：一套帧体两家厂商，两家各一个协议名）：

| `protocol` | 厂商 | 软元件表 | 编码 |
|---|---|---|---|
| `mitsubishi-mc-3e` | 三菱 Q/L | Melsec | 二进制 |
| `mitsubishi-mc-3e-ascii` | 三菱 Q/L | Melsec | ASCII |
| `keyence-mc-3e` | 基恩士 KV | Keyence | 二进制 |
| `keyence-mc-3e-ascii` | 基恩士 KV | Keyence | ASCII |
| `panasonic-mc-3e` | 松下 FP7 | Panasonic | 二进制 |
| `mitsubishi-a1e` | 三菱 A/Q（1E 端口） | Melsec1E | 二进制（A 兼容 1E 帧） |
| `mitsubishi-a1e-ascii` | 三菱 A/Q（1E 端口） | Melsec1E | ASCII（A 兼容 1E 帧） |
| `mitsubishi-1c` | 三菱 A/Q/FX（计算机链接端口） | Melsec1C | ASCII（串行，1C 格式 1 / 格式 4） |
| `inovance-computer-link` | 汇川 H1U/H2U/H3U（计算机链接） | Inovance1C | ASCII（串行，同一套 1C 帧，缺省格式 4） |
| `mitsubishi-mc-4e` | 三菱 iQ-R（4E 端口） | Melsec | 二进制（iQ-R 4E 帧） |

三家的 **3E 帧、命令、端码完全一致**，差异是两个正交维度，各收一层：

- **编码（`IMcCodec`）**：二进制头 9 字节、长度以字节计；ASCII 头 18 字符、长度以字符计，
  字数据每字 4 字符高位在前、位数据每点 1 字符。命令、软元件、窗口、端码都不变。
- **软元件表（`McProfile`）**：名字 → 设备码 + 位/字；表里没有的区域在组帧前被拒，不猜、
  不降级成某个字区。另带一个**位寻址口径**：三菱/基恩士是绝对位号（`M:10` 就是第 10 个
  继电器），松下是「字号.位号」（`R:10.0xA` → 线上 `10*16+10 = 170`）。

**帧代际是第三个维度**：`mitsubishi-mc-3e` 一族走 QnA 兼容 3E，`mitsubishi-a1e` /
`mitsubishi-a1e-ascii` 走 A 兼容 1E，`mitsubishi-1c` 走串行计算机链接 1C，
`mitsubishi-mc-4e` 走 iQ-R 的 4E（= 3E + 副头序号、软元件区 6→8 字节、子命令 `0002/0003`）。
**编码与帧代际正交**：1E 也有二进制/ASCII 两种（24 字符头、无长度字段），1C 虽是 ASCII 但用了
另一套控制码与地址基数，4E 的编码也是二进制、表与 3E 同源——所以「厂商表 + 编码」二元组反查不出
它们，帧代际必须一起进单例键，否则同一台 PLC 的两条不同代际通道会共用一条会话，现象是
「连上了但永远无响应」或「端码报软元件代码错误」。
3E/1E/4E 三代的位/字打包完全一致（位 2 点/字节、首点在高 4 位；字每点线上小端），1C 在线上是
ASCII 文本、但 codec 仍归一到同一份规范字节，所以窗口切分与逐点解码共用一份 `McWords`，
差异收在帧层（见下表与本节末 1C/4E 段）。

| 差异点 | 3E | A 兼容 1E（二进制 / ASCII） | iQ-R 4E |
|---|---|---|---|
| 请求头 | 副头 2 + 网络号/PC 号/I/O 号/站号/长度/定时器 = 9 字节，**有**请求数据长度字段 | 二进制 4 字节站头 + 8 字节软元件区 = 12 字节；ASCII 24 字符。**都没有**长度字段 | 副头 6（`54 00` + 序号 2 + 保留 2）+ 路径 5 + 长度 2 + 定时器 2 = **15 字节**，**有**长度字段 |
| 响应头 | 副头 2 + 长度 2 + 端码 2 = 9 字节 | 二进制副头 1 + 端码 1 = **2 字节**；ASCII 副头 2 + 端码 2 = **4 字符**。没有长度字段 | 副头 6（`D4 00` + 回显序号 + 保留）+ 路径 5 + 长度 2 = **13 字节**；端码在偏移 13、数据在 15 |
| 副头 | 请求 `50 00`、响应 `D0 00` | 请求 `00`/`01`/`02`/`03`（位读/字读/位写/字写），响应 = 请求 + `80H`（ASCII 写成 2 位 hex 文本） | 请求 `54 00`、响应 `D4 00`（序号原样回显） |
| 软元件码 | 1 字节（`D` = `0xA8`） | 2 字节 ASCII（`D` = `4420H`）：二进制线上 `20 44`，ASCII 写成 `4420`（**码在号之前**） | 2 字节小端（`D` = `00A8H` → 线上 `A8 00`），设备号 **4 字节**小端 |
| 子命令 | `0000` 字 / `0001` 位 | 无子命令（命令即字/位） | `0002` 字 / `0003` 位（iQ-R 方言） |
| 点数 | 2 字节 | 二进制 1 字节 / ASCII 2 字符，`00H`/`00` 表示 **256**；四项上限都是 256 | 2 字节；字 ≤960、位 ≤7168（iQ-R + E71 二进制上限） |
| 数据表示 | 二进制字节 | 二进制：字小端、位 2 点/字节；ASCII：字每字 4 位 hex 高位在前、位每点 1 字符（奇数点位读补 1 个 dummy `0`） | 字小端、位 2 点/字节（与 3E 相同） |
| 站参数 | `networkNo`/`pcNo`/`ioNo`/`stationNo`/`monitorTimer` | 只有 `pcNo`（`FF` 本站、`01–40` 其它站）与 `monitorTimer` | `networkNo`/`pcNo`/`ioNo`/`stationNo`/`monitorTimer`（与 3E 相同） |
| 端码 | `0xC0xx` 表 | 手册不列码表：`00` 正常、`5B` + 异常码（`10` = PC 号错误），其余原样报出 | 与 3E 同一张 `0xC0xx` 表（原始端码进消息） |

一个端口只说一种编码、属于一家厂商：驱动**不做首字节自动识别**，也不从地址猜厂商。
协议名是通道的声明，配错要表现为链路失败而不是「读到 0」。松下没有 ASCII 形态
（它的 ASCII 是 MEWTOCOL，不属于本驱动），`panasonic-mc-3e-ascii` 在注册表层面就不存在。

**承载按帧代际分开**：3E/4E 与 1E 只做 TCP（3E 二进制/ASCII、4E 二进制、1E 二进制/ASCII），1C
只做串口（格式 1 / 格式 4，`transport` 只收 `serial`）。不做 UDP，也不做 Q/L 的 4E（本版只做
iQ-R 方言：子命令 `0002/0003`、4 字节设备号 + 2 字节码），也不做 A1E/A3C/A4C、FX 编程口私有协议、
1C 的格式 2/3/5 等老变体——每一种都是另一套帧格式，混在一起
会让「看起来支持 MC」变成「支持了其中一小部分」。4E 的端码走与 3E 同一张 `0xC0xx` 表；
1E 只收手册写明语义的端码，未列出的码原样进错误消息，不套 3E 的 `0xC0xx` 表；
1C 的错误码同样原样保留（码表在模块手册里）。

| 能力 | 实现情况 |
|---|---|
| 帧 | 3E：请求副头 `50 00`、响应 `D0 00`；批量读 `0x0401`、批量写 `0x1401`；子命令 `0x0000` 字 / `0x0001` 位。4E（iQ-R）：请求副头 `54 00`、响应 `D4 00`（序号 `0x0001` 原样回显）；读 `0x0402`、写 `0x1402`；子命令 `0x0002` 字 / `0x0003` 位；设备号 4 字节、设备码 2 字节（细节见上方帧代际差异表） |
| 编码 | 每家两个 id（`<vendor>-mc-3e` / `<vendor>-mc-3e-ascii`），松下只有二进制；命令、软元件、窗口、端码一致，只有字节 ↔ 十六进制文本不同。**一个端口只认一种编码，不做自动识别**（配置错要表现为链路失败） |
| 站参数 | 设备标签 `networkNo`/`pcNo`/`ioNo`/`stationNo`/`monitorTimer`，默认 `00`/`FF`/`0x03FF`/`00`/`0x0010`；十进制、`0x`、`h` 都收，越界报 `Unsupported` |
| 软元件表 | **三菱**（25 项）字：D/W/R/ZR/Z/TN/CN/SD/SW；位：M/X/Y/L/B/F/V/S/SM/SB/DX/DY/TS/TC/CS/CC。**基恩士**（17 项，KV 手册承诺的子集）字：D/SD/R/TN/CN/ZR/W；位：X/Y/B/M/L/SM/TS/TC/CS/CC——三菱表里的 Z/F/V/S/SB/DX/DY 明确拒绝。**松下**（12 项）字：DT/LD/TN/CN/SD；位：X/Y/L/R/TS/CS/SM（`R` 是内部继电器 `0x90`，不是三菱的文件寄存器 `0xAF`） |
| 位寻址 | 三菱/基恩士：位区数字即绝对位号（`M:10`）；松下：`<字区>:<字号>.<位号>`（`R:10.0xA` → 绝对位 170），位区本版只做 bool |
| 地址 | `addressName` 形如 `<device>:<number>[.bit]`，如 `D:100`、`D:100.3`、`M:0`、`R:10.0xA`；数字与位号默认十进制，`0x` 前缀或 `h` 后缀为十六进制（裸写 `A` 被拒，与偏移规则一致） |
| 批量窗口 | 3E：读/写字 ≤480 字、位 ≤3584 位（协议上限）；4E：字 ≤960、位 ≤7168（iQ-R + E71 二进制上限）；1E：四项都是 256（二进制点数字段 1 字节 / ASCII 2 字符）。同软元件、同访问形态、首尾相接才合并，跨空洞另起一窗 |
| 字节序 | 线上每字小端，驱动先把每个 16 位寄存器字节对调再交给 `ValueCodec`；16 位默认 `abcd`，32 位三菱低字在前用 `cdab` |
| 端码 | 3E/4E：`0xC050..0xC052`/`0xC056`/`0xC05B`/`0xC05C` → `address_error`；`0xC059` → `unsupported`；其余非零 → `protocol`。1E：`00H` 正常，`5BH` + 异常码 `10H` → `address_error`，其余非零 → `protocol`。**原始端码始终进消息**，现场据此查手册补表 |

**为什么 `.bit` 必须显式写**：字软元件上配 `bool` 却不带 `.bit`，驱动只能猜「整字是否为 0」；
这条猜测一旦猜错，读回来的值看着有量、位置全错。因此字软元件的 bool 点位缺 `.bit` 直接报
`address_error`；反过来，位软元件本身就是一位，带 `.bit` 也要拒绝。

**松下的位区写法**：`R10.A` 落到配置里是 `R:10.0xA`（或 `R:10.Ah`、`R:10.10`），三种写法
同值；不带 `.bit` 的位区 bool（`R:10`）与位区的非 bool 请求都报 `address_error`——本版不做
「把 16 点继电器当 1 个字读」的位区字访问，需要时再按新子命令加。

**`.bit` 写是读-改-写、不是原子操作**：MC 的位写子命令只对位软元件有效；对字软元件的某一位
写入，驱动先读整字、改那一位、再整字写回。两次往返之间 PLC 侧若改了同字的其它位，会被这次
回写覆盖。需要严格原子性的场景请把该字当整体读写，或由 PLC 侧保证单写者。

**从站也接进了 `uic sim`**：`Uic.Sim.Mitsubishi` 是进程内 MC 3E 从站，
`uic sim` 默认在 `127.0.0.1:15000` 起二进制口（`--mc-port` 可改）、在
`127.0.0.1:15001` 起 ASCII 口（`--mc-ascii-port` 可改；不占被占的 5000，
理由同 S7 避开 102）。两个口共用同一份软元件内存——ASCII 与二进制看的是同一台
CPU 的同一个区，从一侧写、另一侧立刻能读到。示例配置里的 `mc-1` 设备直连二进制口
（D0/D1 温度、D2/D3 压力、D4/D5 计数、M0 运行状态，与 Modbus/S7/BACnet 同一份脉搏，
只是软元件内存与它们不同源）。这样「示例配置 → 真实从站 → 真实主站」对 MC 也通了，
与另外三协议对齐。

**三张表与位寻址的证据**（纯函数 / 驱动分类）：`mc/profile_resolves_registered_protocols`（9 个 id →
表 + 编码 + 帧代际、未知 id 报 `Unsupported`、松下无 ASCII 组合）、`mc/keyence_device_table`（17 项逐项代码
+ Z/F/V/S/SB/DX/DY/EM/FM/DM 全拒）、`mc/panasonic_device_table`（12 项逐项，`R=0x90`，D/M/W/ZR 拒）、
`mc/panasonic_word_bit_maps_to_absolute`（R10.A=170、越界位、超 3 字节字段）、
`mc/panasonic_bit_request_frame`（二进制/ASCII 黄金帧，起点 `0000AD`）、
`mc/keyence_frames_are_identical_to_mitsubishi`（同地址两表组帧逐字节相同）。

**回环证据**：`mc/keyence_binary_read_write`、`mc/keyence_ascii_read_write`（表 × 编码两维独立）、
`mc/panasonic_reads_dt_and_r_bits`（DT100 字 + R0.10 / R10.10 位，170 错算成 10/20 都会露馅）、
`mc/panasonic_writes_relay_bit`（只翻绝对位 170、相邻位不变）、
`mc/panasonic_bit_region_word_rejected`（位区非 bool 不发帧）。

三菱侧证据：`mc/read_word_request_frame`、`mc/read_bit_request_frame`、`mc/write_word_request_frame`、
`mc/write_bit_request_frame`、`mc/error_end_code_frame`、`mc/address_resolves_devices`、
`mc/words_swap_and_float32`、`mc/end_code_table`（纯函数黄金帧）；主站↔从站回环
`mc/probe_establishes_full_session`、`mc/read_word_registers`、`mc/read_mixed_word_and_bit_devices`、
`mc/read_word_bit`、`mc/write_then_read_back`、`mc/write_bit_toggles_only_that_bit`、
`mc/write_word_bit_preserves_neighbours`、`mc/bool_without_bit_is_rejected`、
`mc/wrong_type_for_device_is_rejected`、`mc/out_of_range_is_address_error`、
`mc/array_point_reads_all_elements`、`mc/many_words_split_into_windows`、
`mc/oversized_single_point_names_limit`、`mc/silent_slave_times_out`、
`mc/reconnect_after_peer_closes`、`mc/label_out_of_range_is_rejected`、
`mc/devices_do_not_share_a_session`；ASCII 侧黄金帧
`mc/ascii_read_word_request_frame`、`mc/ascii_read_bit_request_frame`、
`mc/ascii_write_request_frames`、`mc/ascii_read_word_response_decodes`、
`mc/ascii_read_bit_response_packs_nibbles`、`mc/ascii_write_ok_response`、
`mc/ascii_rejects_malformed_response`，以及「同一份数据两种编码解析出同一串规范字节」的
`mc/ascii_matches_binary_canonical_bytes`；ASCII 回环
`mc/ascii_read_word_and_bit`、`mc/ascii_write_then_read_back`、
`mc/ascii_out_of_range_is_address_error`、`mc/ascii_driver_rejects_binary_port`（编码配错
必须失败而不是静默读出 0）；`uic sim` 端到端
`mc/sim_mode_demo_config_reads_every_point`、`mc/sim_mode_ascii_port_shares_the_same_memory`
（sim 只有一个 MC 口、一份软元件内存：从站按**设备码**存，三菱/基恩士/松下看的是同一份，
「只有一个口」不代表只支持一家）。

**A 兼容 1E 的证据**（`a1e/*` 共 28 条，黄金帧全部对到 SH-080008-AB 第 18 章）：
报文级 `a1e/read_word_request_frame`（字读 D100×3 = `01 FF 1000 64000000 2044 03 00`）、
`a1e/read_bit_request_frame`（位读 M100×12）、`a1e/write_word_request_frame`（字写 D100×3）、
`a1e/write_bit_request_frame`（位写 M50×12 = `01 11 01 00 00 01`）、
`a1e/read_word_response_decodes`、`a1e/read_bit_response_packs`、
`a1e/points_256_encodes_zero`（`00H` = 256）、`a1e/over_256_points_is_rejected`、
`a1e/response_length_has_no_length_field`（结束码 + 期望字节数，没有长度字段）、
`a1e/abnormal_end_code_5bh`（5BH + 10H → `address_error`）、
`a1e/unknown_end_code_keeps_raw_byte`（未知码原样保留）、
`a1e/read_subheader_must_match_the_command`、`a1e/device_table`（16 项 2 字节码 + 老世代没有的区全拒）、
`a1e/word_unit_bit_device_is_rejected`、`a1e/wrong_bit_unit_for_word_device_is_rejected`；
回环 `a1e/probe_establishes_full_session`、`a1e/read_word_registers`、`a1e/read_bit_devices`、
`a1e/read_word_bit`、`a1e/write_word_then_read_back`、`a1e/write_bit_toggles_only_that_bit`、
`a1e/read_exactly_256_points_fits_one_frame`（256 点一帧，两侧都把 `00H` 读成 256）、
`a1e/window_splits_at_256`（300 点切 256 + 44 两窗）、`a1e/over_limit_point_names_256`、
`a1e/label_network_no_is_rejected`（`networkNo`/`ioNo`/`stationNo` 在 1E 通道上被拒）、
`a1e/pc_number_error_is_address_error`、`a1e/frame_generation_separates_sessions`
（帧代际进单例键）。

**A 兼容 1E ASCII 的证据**（`a1e-ascii/*` 共 28 条，黄金帧全部对到 SH-080008-AB 第 18 章，
与 1E 二进制同一套命令/软元件码/点数上限，只是字段写成 hex 文本）：
报文级 `a1e-ascii/read_bit_request_frame`（位读 M100×12 = `00FF0010` + `4D20` `00000064` `0C` `00`，
码在号之前）、`a1e-ascii/read_word_request_frame`（字读 D100×3）、
`a1e-ascii/write_word_request_frame`（字写 D100×3，写数据 `1234` `9876` `0109`）、
`a1e-ascii/write_bit_request_frame`（位写 M50×12，写数据 `011101000001`）、
`a1e-ascii/read_bit_response_packs`、`a1e-ascii/read_bit_odd_count_pads`（3 点读回 4 字符，丢 dummy）、
`a1e-ascii/read_word_response_decodes`、`a1e-ascii/points_256_encodes_zero`（`00` = 256）、
`a1e-ascii/over_256_points_is_rejected`、
`a1e-ascii/response_length_has_no_length_field`（4 字符响应头，无长度字段、无 STX/ETX）、
`a1e-ascii/abnormal_end_code_5b`（`5B` + `10` → `address_error`）、
`a1e-ascii/subheader_must_match_the_command`、`a1e-ascii/device_table_matches_binary`（码写成 4 位 hex、号 8 位）、
`a1e-ascii/protocol_round_trips`（方言三元组回环 + codec 选择）、
`a1e-ascii/wrong_bit_unit_for_word_device_is_rejected`；从站 `a1e-ascii/slave_handler_round_trip`
（handler 直接对字节）；回环 `a1e-ascii/probe_establishes_full_session`、
`a1e-ascii/read_word_registers`、`a1e-ascii/read_bit_devices`、`a1e-ascii/read_bit_odd_count`、
`a1e-ascii/write_word_then_read_back`、`a1e-ascii/write_bit_toggles_only_that_bit`、
`a1e-ascii/read_exactly_256_points_fits_one_frame`（256 点一帧，两侧都把 `00` 读成 256）、
`a1e-ascii/window_splits_at_256`（300 点切 256 + 44 两窗）、`a1e-ascii/over_limit_point_names_256`、
`a1e-ascii/pc_number_error_is_address_error`、`a1e-ascii/encoding_separates_sessions`
（编码进单例键：1E 二进制与 1E ASCII 不共用会话）。

**MC 4E（iQ-R）的证据**（`4e/*` 共 27 条，黄金帧全部对到 SH-080008-AB 第 20 章 iQ-R 4E 帧，
站默认 PC=`FF`、定时器=`0010`）：报文级 `4e/read_word_request_frame`（读 D100×3 =
`54000100000000FFFF03000E0010000104020064000000A8000300`）、`4e/read_bit_request_frame`、
`4e/write_word_request_frame`、`4e/write_bit_request_frame`、`4e/read_word_response_decodes`、
`4e/read_bit_response_packs`（M100..M111 数据 `101010101010`）、`4e/write_response_carries_no_data`、
`4e/response_length_field_is_from_end_code`（响应长度字段从端码算起、偏移 11）、
`4e/subheader_must_be_d400`、`4e/end_code_error_is_classified`、`4e/over_960_words_is_rejected`、
`4e/over_7168_bits_is_rejected`、`4e/device_table_matches_3e_zero_extended`（iQ-R 码 = 3E 码零扩展）、
`4e/word_unit_bit_device_is_rejected`、`4e/serial_number_is_fixed`（序号 `0x0001`）、
`4e/device_number_is_four_bytes`、`4e/protocol_round_trips`；从站 `4e/slave_handler_round_trip`
（handler 直接对字节）；回环 `4e/probe_establishes_full_session`、`4e/read_word_registers`、
`4e/read_bit_devices`、`4e/read_word_bit`、`4e/write_word_then_read_back`、
`4e/write_bit_toggles_only_that_bit`、`4e/window_splits_at_960`（1000 点切 960+40 两窗）、
`4e/over_limit_point_names_960`（961 字的单点切不动、报配置错）、
`4e/frame_generation_separates_sessions`（帧代际进单例键：4E 与 3E 不共用会话）。

**计算机链接 1C（`mitsubishi-1c`，ASCII、串口，格式 1 / 格式 4）**：FX3U-232-BD/485-BD/232ADP、
QJ71C24 这类串行模块的老通信帧，规格在 SH-080008-AB 第 17 章（p.344–369）与附录 5（p.469）。
一帧由控制码与和校验划界，**没有请求数据长度、没有帧 ID 号、没有网络号**。
格式 4 = 格式 1 的报文体 + 尾部 `CR LF`（`0DH 0AH`，p.32）：报文体、软元件表、编号基数、
位/字打包、和校验范围**全部不变**，和校验值也与格式 1 相同（`CR LF` 在和校验之后、不在范围内，
p.37）。格式是**模块侧设置**，由设备标签 `frameFormat`（`1` | `4`，默认 `1`）跟随；同一物理口上的
设备必须用同一个格式。

| 差异点 | 1C（格式 1 / 格式 4） |
|---|---|
| 请求 | `ENQ(05H)` + 站号 2 + PC 号 2 + 命令 2（`BR/WR/BW/WW`）+ 消息等待 1 + 软元件码 1–2 + 编号 3–4 + 点数 2 + [写数据] + 和校验 2（格式 4 再加 `CR LF`） |
| 响应三型 | `ACK(06H)` + 站号 + PC 号（定长 **5**，格式 4 为 **7**，写成功）；`NAK(15H)` + 站号 + PC 号 + 错误码 2（定长 **7**，格式 4 为 **9**）；`STX(02H)` + 站号 + PC 号 + 数据 + `ETX(03H)` + 和校验 2（读成功，格式 4 再加 `CR LF`） |
| 和校验 | 站号起至最后一个数据字符；**不含 `ENQ`/`STX`**、**含 `ETX`**、不含自身、**不含 `CR LF`**（两位十六进制 ASCII）；格式 1 与格式 4 值相同 |
| 点数 | 2 位十六进制，`00` 表示 **256** |
| 数据 | 位 1 字符/点（先出现的点在高位）；字 4 字符/字、高位在前 |
| 每帧上限 | `BR` 256 点、`BW` 160 点、`WR` 64 字、`WW` 64 字（与 3E 的 480/3584 不同） |
| 软元件 | 位 X/Y/M/L/S/F/B/TS/TC/CS/CC，字 TN/CN/D/W/R（M/D 另有 9000–9255 特殊区）。`X/Y/B/W` 的编号是**十六进制**，其余十进制；定时器/计数器编号 **3 位**，其余 4 位 |
| 站参数 | `stationNo` 0–31（`00H`–`1FH`）、`pcNo`（`FF` 本站 / `01`–`78` / `7D`/`7E`）、`messageWait` 0–15（10 ms 单位）、`frameFormat`（`1`/`4`，默认 `1`）；**没有**网络号/I/O 号/3E 监视定时器，出现即拒绝；`frameFormat` 出现在 3E/1E 设备上也被拒 |
| 地址 | `<device>:<number>[.bit]`；十六进制软元件裸写即十六进制（`X:10` = `X0010H` = 16），十进制软元件上写十六进制字符被拒 |

**收帧长度不靠扫 `ETX`**：`ACK` 定长 5（格式 4 为 7）、`NAK` 定长 7（格式 4 为 9；控制码 + 路由 +
错误码），`STX` 按**请求点数**算（位 `4 + 点数 + 3`、字 `4 + 点数×4 + 3`，格式 4 各再 `+2`），
所以回包多读或少读一个字节会让下一帧整体错位。`HeaderLength = 1`（控制码）+
`IMcCodec.WireDataLength(count, bits)` 已足够表达三型回包，没有拆 `IStreamMcCodec`。

**站号回显校验在驱动侧**：1C 没有事务号，多站总线上「回包是不是我的」只能靠站号/PC 号回显；
`MitsubishiDaq` 在 1C 下于 `ExchangeAsync` 调 `Mc1cCodec.GuardEcho`，其余代际零改动。

**串口总线各自独立**：`McSerialBusTable`（按 `serial.port` 引用计数 + 事务互斥 + 3.5 字符帧间隔）
与 Modbus 的 `SerialPortTable` 是两份实现，没有合并——不动 Modbus 已验证路径。代价是**同一物理口
不能混挂 Modbus RTU 与 1C**，按口独占。

**不做**：1C 格式 2（块号）/3/5、随机写（`BT/WT`）、监视（`BM/WM/MB/MN`）、扩展文件寄存器
（`ER/EW/NR/NW`）、特殊模块缓冲（`TR/TW`）、回环测试（`TT`）、远程控制命令、位软元件的字单位
访问（`WR/WW` 对 M 区按 16 点一字）、1C over TCP/UDP、站号 `FFH`（全局信号专用）、Frame ID No.
（`F8/F9/FB` 属 4C/3C/2C，1C 不需要）、和校验可关闭。**`uic sim`
不提供 1C 从站**（模拟器没有串口监听，Modbus RTU 也没有）；1C 的从站只跑在测试的 pty 回环里。

**汇川 Computer Link（`inovance-computer-link`，同一套 1C 帧换表）**：汇川 H1U/H2U/H3U 的
「计算机链接」口说的是同一套帧（`ENQ` + 站号 + PC 号 + 命令 + 消息等待 + 头元件 + 点数 +
[数据] + 和校验 + 可选 `CR LF`），规格在《H1U/H2U-XP 系列 可编程逻辑控制器 指令及编程手册》
资料编码 19010209 C08 §5.6（p.223–228）与 §3.10（p.35）。控制码、和校验范围、每帧上限
（位读 256 / 字读 64 / 位写 160 / 字写 64）与三菱 1C **逐项相同**，差异只有软元件表与站参数，
全部收在 `Mc1cDeviceTable` 这张表里：

| 差异点 | 三菱 ACPU 通用命令 | 汇川 Computer Link |
|---|---|---|
| 位软元件 | `X/Y/M/L/S/F/B/TS/TC/CS/CC` | `X/Y/M/S/T/C`（位 `T/C` 用**裸字母** + 4 位编号） |
| 字软元件 | `TN/CN/D/W/R` | `D/TN/CN`（两字符码 + 3 位编号，手册 WT 例子写 `CN100`） |
| 编号基数 | `X/Y/B/W` 十六进制 | `X/Y` **八进制**（`X8`/`X9` 不存在，`X:0x10` 被拒；`X:10` 线上仍是 `X0010`） |
| 区间 | 见上表 | `X/Y` 0–0377、`M` 0–7679 + 8000–8511、`S` 0–4095、`T` 0–511、`C` 0–255、`D` 0–8511、`TN` 0–511、`CN` 0–255（取 H3U 各档最大；更小的机型由 PLC 侧 NAK 兜底，错误码原样上报） |
| 站号 | `00`–`1F` | `00`–`0F`（D8121） |
| PC 号 | `FF` / `01`–`78` / `7D` / `7E` | 固定 `FF`（FX 系同源，字段是字面量而不是目标站） |
| 缺省消息封装 | 格式 1 | 格式 4（D8120 b15；现场 HMI 常用） |

和校验**必须开启**（D8120 b13=1）：手册的五条示例帧逐条复算吻合，范围与三菱 1C 相同
（请求「站号…最后一个内容字符」，响应含 `ETX`、不含 `STX`）。不做 `SM/SD/R/V/Z`（§5.6 的
软元件清单里没有）、`BT/WT/RR/RS/PC/GW/TT` 命令、位区「16 点为一单元」的字访问模式、
无校验和模式。顺序上先有码表后有一切：`McNumberBase.Octal` 与「表」这一层是为它加的，
三菱的行为（十六进制 `X/Y`、站号 31、缺省格式 1）逐条保持不变。

**1C 的证据**（`1c/*` 共 35 条 + `1c-f4/*` 共 18 条；黄金帧、软元件表、和校验范围全部对到 SH-080008-AB
第 17 章，每帧上限对到附录 5 p.469；格式 4 的黄金帧 = 格式 1 + `0D0A`，手册附录无格式 4 现成示例，
按 p.32 模板与 p.37 范围图推导）：报文级 `1c/golden_read_words_d100_x3`、`1c/golden_read_bits_m100_x12`、
`1c/golden_write_words_d100_x2`、`1c/golden_write_bits_m50_x12`（位写每点 1 字符、先出现的点在高位）、
`1c/golden_read_timer_tn10_x2`（`TN010` 三位编号）、`1c/read_words_response_decodes`、
`1c/read_bits_response_decodes`；和校验 `1c/sum_excludes_enq_and_includes_etx`（`ENQ` 不计、`ETX` 计入）、
`1c/sum_mismatch_is_protocol_error`、`1c/point_count_00_means_256`；软元件与编号
`1c/hex_device_numbers_are_hexadecimal`（`X:10` = 16）、`1c/decimal_device_numbers_are_decimal`、
`1c/timer_numbers_are_three_digits`、`1c/special_relay_areas_are_allowed`、
`1c/device_range_limits_are_enforced`、`1c/unknown_device_is_address_error`；回包
`1c/ack_is_write_success`（`ACK` 定长 5，不能当读回包）、`1c/nak_preserves_the_error_code`（原样 `02`）、
`1c/unexpected_control_code_is_protocol_error`、`1c/station_echo_must_match`、
`1c/stx_without_etx_is_protocol_error`；窗口 `1c/read_bit_window_is_256`、
`1c/write_bit_window_is_160`（读写上限不同）、`1c/read_word_window_is_64`、`1c/write_word_window_is_64`；
pty 回环 `1c/probe_establishes_full_session`、`1c/read_word_registers`、`1c/read_bit_devices`、
`1c/hex_input_address_reads_the_hex_point`（驱动侧地址分流，`X:10` 读第 16 点）、
`1c/write_word_then_read_back`、`1c/write_bit_toggles_only_that_bit`、
`1c/write_word_bit_is_read_modify_write`、`1c/window_splits_at_64_words`、
`1c/silent_slave_times_out_and_recovers`、`1c/mismatched_station_echo_is_rejected`
（驱动侧回显校验，不是靠和校验碰巧拦下）。

格式 4（`1c-f4/*`，18 条）：5 条黄金帧（`1c-f4/golden_*`，逐字节等于格式 1 黄金帧 + `0D0A`）、
回包三型 `1c-f4/ack_length_is_7` / `1c-f4/nak_length_is_9` / `1c-f4/stx_length_plus_two`、
边界 `1c-f4/missing_cr_lf_is_protocol_error` / `1c-f4/wrong_trailer_is_protocol_error` /
`1c-f4/sum_check_excludes_cr_lf`、配置 `1c-f4/default_format_is_one` /
`1c-f4/frame_format_four_in_3e_rejected` / `1c-f4/two_formats_distinct_sessions`
（格式进单例键），pty 回环 `1c-f4/pty_read_words` / `1c-f4/pty_write_read_back` /
`1c-f4/pty_write_word_bit_is_read_modify_write`。

汇川（`inovance-cl/*`，17 条）：报文级 `inovance-cl/protocol_dialect`（协议名反查、与三菱 1C 是两张表）、
`inovance-cl/device_table`（9 项逐项代码/位字/站号上限/缺省格式，并确认 `SM/SD/R/V/Z/TS…` 不在表里）、
`inovance-cl/table_must_cover_both_sides`（表与软元件码两侧键在构造期对齐）、
`inovance-cl/octal_addressing`（`X:10`=8、`Y:100`=64、`X8/X9`/`X:0x10` 被拒、组帧原样回写 `X0010`）、
`inovance-cl/device_ranges`（各档边界 + 同一个 `D:1024` 在三菱被拒、在汇川合法）、
黄金帧 `inovance-cl/golden_read_bits_from_manual`（`\ENQ05FFBRAX00400547`）、
`inovance-cl/golden_write_bits_from_manual`（`\ENQ05FFBW0M090305011012B`）、
`inovance-cl/golden_read_response_from_manual`（`\STX05FF01101\ETXE7`，另含站号回显不符与格式 1 回包被拒）、
`inovance-cl/golden_word_and_octal_frames`（WR/WW 与 `T0100`/`TN100`/`C0000`/`CN255`/`X0377`）、
`inovance-cl/station_ceiling`（16 在汇川越界、在三菱合法）、
`inovance-cl/basics_defaults_to_format_4`（缺省格式 4、`X:10` 在两家是不同点位）、
`inovance-cl/basics_label_guards`（`pcNo` 固定 FF、站号 15 边界、`frameFormat=2` 拒绝、`networkNo` 拒绝）、
`inovance-cl/mitsubishi_devices_are_not_inovance`；pty 回环（9600 / 7 位 / 偶校验 / 2 停止位）
`inovance-cl/pty_read_words`、`inovance-cl/pty_write_read_back`、
`inovance-cl/pty_read_octal_bits`（从站若按十进制解析就落到第 10 位）、
`inovance-cl/pty_read_timer_value`（`TN100` 三字编号）。

**明确不支持并报错**：UDP、Q/L 的 4E（本版只做 iQ-R 方言：`0002/0003` + 4 字节设备号 + 2 字节码）、
A1E/A3C/A4C、FX 编程口私有协议、1C 格式 2/3/5、远程控制命令（`0x1001` 等）、
读取软元件型号/回路名等其它子命令；订阅（MC 是纯轮询）。按厂商另有：松下的 MEWTOCOL-COM/DAT
与 FP0R 串口（另有插件）、松下 MC 的 ASCII 形态；基恩士的 Upper Link / Nano / 旧 KV / DL-EN1 /
SR-2000（各自是另一套帧），以及 KV 工程名 `EM`/`FM` 的别名（网关只认 MC 名：`EM100` 写
`D:100100`、`FM100` 写 `R:100`）。KV 的固件/单元门槛（V2 及以上、KV-EP21V / KV-NC1EP）与
软元件范围是现场事实，驱动只保证「名字 → 代码」不错，范围由端码回答。

## 2.6 EtherNet/IP + CIP（罗克韦尔/AB）主站

`protocol: "ethernet-ip-cip"` 表示网关作为主站，走 EtherNet/IP 封装 + CIP 显式报文。
默认 **Class 3 unconnected（SendRRData）**；设备标签 `transport: "connected"` 时改为
**connected（ForwardOpen/LargeForwardOpen + SendUnitData）**，但仍是按设备周期发起的显式
信息轮询，不做 Class 1 I/O 的订阅推送。UCMM 这一路是**本项目约定**的 UDP 裸 CIP（默认端口 2222，
无 24 字节封装头、无会话），只由驱动的 `SendUcmmAsync` 暴露，不参与周期采集。

| 能力 | 实现情况 |
|---|---|
| 封装 | 24 字节头（小端）；命令字 ListIdentity `0x0063` / RegisterSession `0x0065` / UnRegister `0x0066` / SendRRData `0x006F` / SendUnitData `0x0070`（`transport=connected` 时承载显式报文）；RegisterSession 回读 handle |
| 承载 | unconnected：SendRRData（Null 地址项 `0x0000` + Unconnected 数据项 `0x00B2`）；connected：ForwardOpen/LargeForwardOpen 协商 O→T 连接后走 SendUnitData；以及 UCMM（UDP 裸 CIP 报文，无 24B 头、无会话）。口径按 pycomm3 钉死，`0x00B1` 是错的 |
| 连接传输 | `transport=connected` 先 ForwardOpen `0x54`（标准 500B）、设备支持时 LargeForwardOpen `0x5B`（大包）；大包被拒（status `0x08`）自动回退标准 ForwardOpen。SendUnitData 序号按协商出的起始值自增，断线重连后回到新连接的起始序号（`eip/connected_sequence_resync_after_reconnect`） |
| 报文路由 | ReadTag `0x4C` / WriteTag `0x4D` / ReadTagFragmented `0x52` / WriteTagFragmented `0x53` / ReadModifyWrite `0x4E`；MultipleService `0x0A`；GetAttributesAll `0x01`（探活读 Identity）/ GetAttributesSingle `0x0E`（对象属性）/ GetInstanceAttributeList `0x55`（模板与变量枚举） |
| 批量与分片 | 多标签读打进 MultipleService，按协商包预算切批、同标签的重复点位合并；回包 `0x06` partial transfer 时降级单读，仍不足再分片。超过 500 元素走分片读写，不再按 `address_error` 拒绝 |
| 位寻址与位写 | 符号标签 `Tag.0` / `Tag.32`（末尾纯数字段为位号 0..255，`Tag.DN` 这类助记位名仍是普通符号段）；位读回 `typeCode BOOL + 1 字节`；位写走 ReadModifyWrite，andMask/orMask 只置目标位、保留其余位（`eip/bit_write_uses_masked_write`） |
| UDT 结构体 | 结构体点位用 `DataType.None` 声明；读回 `0x02A0 + u16 句柄` 后按句柄取模板 `0x6C`（`0x55` 属性列表）再按成员偏移解码成 `ValueStruct`，写回按 `typeCode + 元素数 + 句柄 + 成员字节` 组帧（`eip/struct_round_trips_over_tcp`） |
| 变量树与离线工程 | `EipCipBrowser` 在线枚举 Symbol Object `0x6B` 的 `0x55` 属性列表（含 ExternalAccess）并建父子树、给身份短名；离线解析 Studio 5000 `.acd`（zip 内 tag XML 树）（`eip/browse_online_tree_and_describe`、`acd/*`） |
| 类型标记 | `DataType` ↔ CIP 类型码（BOOL `C1` / SINT `C2` / INT `C3` / DINT `C4` / LINT `C5` / USINT `C6` / UINT `C7` / UDINT `C8` / ULINT `C9` / REAL `CA` / LREAL `CB` / STRING `D0`；STRING 只映射到类型码、不参与解码）；解码复用 `ValueCodec` 的四态与数组字节序（每元素小端 = `DCBA`），不写第二份 |
| 类型校验 | 按**回包里的 CIP 类型码**与 `CodeFor(DataType)` 比，不按 `DataType` 成员比：本项目的 40 值枚举里 `Int32`/`Int`、`UInt16`/`Ushort` 是同一 CIP 类型的别名，按成员比会把合法点位全判错。回包宽度还必须**恰好**等于 `元素数 × 宽度`——属性回包不带类型码，宽度是唯一的交叉校验 |
| 地址（两方言） | ControlLogix/CompactLogix 符号标签（`Motor1.Run`、`Speed[3]`）；PLC-5/SLC 500 文件地址（`N7:0`、`F8:1`、`T4:2.ACC`）。设备标签 `dialect` 指定 `symbolic`/`file`/`auto`；`auto` 下「有冒号」判文件方言，其余符号方言。对象属性用显式前缀 `object:<class>:<instance>:<attribute>`，与方言无关 |
| 数组 | 元素数有两个来源：地址里的 `[n]` 与点位 `count`；两者都给却不一致即 `address_error`，只有一个给时以它为准 |
| 端口 | TCP 用 `channel.port` 填 **44818**（EtherNet/IP 显式信息端口）；UDP 默认 `2222`，用设备标签 `udpPort` 改 |
| status | CIP general status → `(Ok, ErrorKind, Description)`：`0x03`/`0x04`/`0x05`/`0x09`/`0x0A` → `address`，`0x08`/`0x1F` → `unsupported`，其余（含未知码）→ `protocol`。**原始 status 始终进消息** |
| 会话 | `OnAsync` Register Session + GetAttributesAll(Identity) 探活；断线后下一次读自动重连并重 Register（handle 可能变）。**不依赖 `TcpClient.Connected`** |
| 对象属性 | 只读：`GetAttributesSingle` 回包不带类型码，类型由点位声明决定。写对象属性（SetAttributeSingle）不支持 |

**明确不支持**：Class 1 I/O 连接与 RPI 周期采样、CIP Security、多维数组、事件/报警订阅、
写对象属性，以及标量 CIP STRING 解码（`D0` 只映射类型码；结构体内的 STRING 成员由 UDT
模板按长度解码）。8 位有符号 `SINT`（`C2`）没有对应的标量类型（`byte` 走 USINT `C6`），
读到它按 `address_error` 拒绝并点名 SINT，不会硬塞进 16 位类型里。结构体点位必须以
`DataType.None` 声明，并直接走 `EipCipDaq` 的读写取 `ValueStruct`（`DaqSession` 不能承载结构值）。

证据：`eip/address_symbolic_parses`、`eip/address_file_parses`、`eip/address_detect_dialect`、
`eip/address_rejects_garbage`、`eip/encap_header_golden`、`eip/register_session_golden`、
`eip/register_session_parses_handle`、`eip/encap_rejects_length_mismatch`、
`eip/unregister_session_golden`、`eip/read_tag_golden`、`eip/write_tag_golden`、
`eip/get_attributes_golden`、`eip/ucmm_read_golden`、`eip/type_marker_maps`、
`eip/sint_is_rejected`、`eip/status_maps_to_quality`、`eip/read_response_parses_scalar_and_array`、
`eip/basics_defaults`、`eip/basics_dialect_label`（纯函数黄金帧）；从站
`eip/slave_round_trips_one_frame`、`eip/slave_write_and_unknown_tag`、`eip/slave_udp_round_trips`；
主站↔从站回环 `eip/probe_establishes_full_session`、`eip/read_scalar_tag`、`eip/read_real_tag`、
`eip/read_array_tag`、`eip/read_object_identity`、`eip/object_attribute_width_must_match`、
`eip/read_mixed_dialects`、`eip/write_then_read_back`、`eip/write_bit_tag`、
`eip/unknown_tag_is_address_error`、`eip/bad_targets_never_reach_the_wire`、`eip/ucmm_read_path`、
`eip/silent_slave_times_out`、`eip/reconnect_after_peer_closes`、
`eip/devices_do_not_share_a_session`；补齐轮（连接/批量/结构体/变量树/离线）
`eip/forward_open_golden`、`eip/forward_open_parses_response`、`eip/forward_open_rejects_oversized_size`、
`eip/large_forward_open_golden`、`eip/send_unit_data_golden`、`eip/unit_data_sequence_roundtrip`、
`eip/connected_transport_round_trips`、`eip/connected_large_packet_falls_back`、
`eip/connected_sequence_resync_after_reconnect`、`eip/multiple_service_golden`、
`eip/multiple_service_parses_each_status`、`eip/multiple_service_rejects_truncated`、
`eip/masked_write_golden`、`eip/port_segment_golden`、`eip/slot_port_segment_golden`、
`eip/symbolic_bit_segment`、`eip/symbolic_mnemonic_bit_stays_symbol`、
`eip/read_tag_fragmented_golden`、`eip/write_tag_fragmented_golden`、`eip/batch_read_splits_and_merges`、
`eip/struct_template_parses_members`、`eip/struct_decode_scalars_by_offset`、
`eip/struct_decode_bool_bit_and_array`、`eip/struct_encode_roundtrip_is_byte_exact`、
`eip/struct_encode_rejects_unknown_member`、`eip/struct_handle_resolve_three_levels`、
`eip/struct_handle_resolve_fails_loudly`、`eip/struct_round_trips_over_tcp`、
`eip/symbol_attribute_list_parses`、`eip/symbol_external_access_maps`、
`eip/symbol_tree_builds_parents`、`eip/symbol_tree_lazy_children`、`eip/symbol_crc_reverse_lookup`、
`eip/get_instance_attribute_list_golden`、`eip/identity_short_description_fallback`、
`eip/browse_online_tree_and_describe`、`eip/slave_*`（9 条）、`acd/*`（5 条）、`value_struct/*`（5 条）。

**从站只在进程内**：`Uic.Sim.EipCip` 是回环自测用的 TCP + UDP 从站（标准 47 字节 Identity、
ReadTag/WriteTag、MultipleService、分片读写、ReadModifyWrite、模板与符号列表、ForwardOpen/
LargeForwardOpen + SendUnitData、会话句柄校验），**没有接进 `uic sim`**——所以
`examples/eip-cip-loopback.json` 目前是「字段齐全、能过 check」的示例，直接跑需要自备一台
CIP 从站或按该示例起进程内从站。

## 2.7 欧姆龙 CIP（NJ/NX）主站

`protocol: "omron-cip"` 表示网关作为主站，走 EtherNet/IP 封装 + CIP 显式报文，面向欧姆龙
NJ/NX。它是 `ethernet-ip-cip` 的**方言 + 画像**：封装层、会话、RegisterSession、ReadTag/WriteTag、
MultipleService、分片读写、ForwardOpen/LargeForwardOpen + SendUnitData 全部复用同一套 CIP 栈，帧层零
改动；新增的只有地址文法与欧姆龙画像。

| 差异点 | omron-cip | 说明 |
|---|---|---|
| 标签模式 | `GVL.Var` / 无前缀 `Var` / `Program.POU.Var` / `Var[n]` / `Var.Member` / `Var.0` | 由 `OmronCipAddress` 产出 `Symbolic` 目标；多维数组 `Var[0,1]` 明确拒绝，不静默按单维解析 |
| 单标签字节上限 | 读 **1000B** / 写 **1444B** | 按 `CipTypes.SizeOf(ElementType)` 换算元素上限，可被设备标签 `maxReadBytes`/`maxWriteBytes` 覆盖；超限读逐点标坏（配置错，不连累同轮好点），超限写走 0x53 分片 |
| UDT | **拒绝** | `DataType.None` 的读与写在发帧前就报错并逐点标坏，不假装解码 |
| STRING | 拒绝 | 沿用 v1 口径 |
| Connected | `transport: "connected"` 走 LargeForwardOpen + SendUnitData | 覆盖「欧姆龙 Connected CIP」页；`omron-cip` 与 `ethernet-ip-cip` 单例键隔离（`ProtocolName` 不同），绝不共用会话 |

证据：`omron/*` 21 条（地址 6、黄金帧 4、主站↔内置从站回环 11）。回环走真 TCP 与真驱动，
覆盖探活、GVL/POU/裸标签读、数组与位段、字/位写、超读上限拒绝、超写上限分片（切成两片）、
UDT 读/写拒绝、Connected 传输，以及「omron 与 ethernet-ip-cip 不共用会话」。

## 2.8 FINS（欧姆龙）主站

`protocol: "fins"` 表示网关作为主站，走欧姆龙 FINS 命令（W342/W421）。**同一个协议名两种承载**：
`transport: "tcp"` 是 FINS/TCP，`"udp"` 是 FINS/UDP。两种传输在 FINS 里只差最外层封装，
命令体、内存区语义、结束码与值编解码完全共用，所以不做成两个协议名——否则同一台 PLC
改一下封装就要换一份点表。

| 能力 | 实现情况 |
|---|---|
| 承载 | FINS/TCP：16 字节外层头（`FINS` + length + command + error），建链后先做一次 W421 节点地址握手（command 0 → 1，取服务端分配的 client node 作为后续 SA1）；FINS/UDP：一条 datagram 一帧，无握手。端口默认 **9600** |
| 命令 | 0101 内存区读 / 0102 内存区写；其余命令族（CMND、文件、时钟、状态等）未实现并显式报错 |
| 内存区 | CIO / WR / HR / AR / DM + EM0..EM12；word 区代码与 bit 区代码是**两个不同的字节**（CIO `0xB0/0x30`、DM `0x82/0x02`、EM*`0xA0..AC`/`0x20..2C`） |
| 地址 | `addressName` 形如 `<area>:<word>[.<bit>]`，如 `DM:100`、`CIO:0.0`、`EM7:100`；数字默认十进制，`0x` 前缀与 `h` 后缀为十六进制 |
| 读窗口 | 同区、同 word/bit 模式、首尾**严格相接**才合并成一条 0101；word ≤ 499 字、bit ≤ 998 位（1016 字节报文上限折算）。跨空洞、跨区、超上限各自切窗 |
| 写 | 逐点发 0102，不做写合并：FINS 写没有幂等标记，把多点合成一帧后失败无法判断哪一点落地 |
| 值编码 | word 数据交给 `Uic.Driver.ValueCodec`（四态字节序、数组逐元素重排），不写第二份；bit 数据每点一字节 `00`/`01`，不是 0/1 之外的任何值都按协议错误拒绝 |
| 配对 | 每帧递增 SID，响应校验 SID + MRC/SRC + data 长度；**SID 不对一律当协议错误**，绝不把别的请求的回包当成这个点位的值（UDP 上迟到的响应长得完全像正常回包） |
| 结束码 | `0x1101..0x1104` → `address_error`；`0x2002` → `bad`（数据被保护）；其余（含 `0x0401` undefined command）→ `protocol`。原始码始终进消息 |
| 节点 | 设备标签 `targetNode` 必填 1..254（DA1）；UDP 必填 `sourceNode` 1..254（SA1），TCP `sourceNode=0` 表示请服务端自动分配 |
| 探活 | 读一个 `CIO:0` 字：只探读不探写（写探活会改产线状态），一次读即验证握手 + 分帧 + 结束码 + 解码 |
| 重连 | 读遇 `Connection` 重建链路并整窗重试一次（FINS 读幂等）；写不重试 |
| 明确不支持 | 跨网络层路由（DNA/DA2、SNA/SA2 固定 0，只做本地网络 CPU）、CMND 与其它主/副请求码、串行/ HostLink、订阅（纯轮询）、TCP 以外的节点握手 |

**为什么 bit 与 word 必须分窗、位地址只收 `Bool`**：FINS 的位访问是独立区代码，一条 0101
只能选一种模式；把 word 与 bit 混进一帧，从站只会按先出现的 area code 解释一整段数据。
同理，word 区上的 `bool` 点位必须写 `.bit`——否则驱动只能猜「整字是否为 0」，读回来恒为
「非 0 即真」，现场表现为「点位永远是 ON」，比直接报错难查得多。

**为什么写不合并**：0101 的窗口可以在失败后整窗重读，副作用为零；0102 没有幂等标记，
「ON 再 ON」这类重复写会变成两次真实动作。因此读合并、写逐点，是两条不同的取舍。

**从站也接进了 `uic sim`**：`Uic.Sim.Fins` 在同一个端口上同时起 TCP 与 UDP 从站
（`--fins-port` 可改，默认 9601，不占标准的 9600），共用一份内存模型。示例配置里有
`fins-tcp-1` 与 `fins-udp-1` 两条通道、两台设备，点位覆盖单字（`DM:100`）、位
（`CIO:0.0`）与 UInt16 数组（`DM:200` 两元素），与 Modbus/S7/BACnet/MC 同一条脉搏。

证据：`fins/address_resolves_word_bit_and_em_bank`、`fins/area_codes_match_w342`、
`fins/address_rejects_unknown_area_and_range`、`fins/read_word_request_frame_udp`、
`fins/read_bit_request_frame_udp`、`fins/write_word_request_frame_udp`、
`fins/response_checks_sid_command_and_length`、`fins/request_guards_reject_bad_count_and_data`、
`fins/end_codes_map_to_error_kinds`、`fins/tcp_node_address_send_frame`、
`fins/tcp_node_address_send_response_allocates_nodes`、`fins/tcp_frame_validates_length_and_command`、
`fins/basics_defaults_and_node_labels`、`fins/basics_rejects_invalid_transport_or_nodes`（纯函数）；
从站 `fins/slave_round_trips_word_read_write`、`fins/slave_round_trips_bit_read_write`、
`fins/slave_maps_end_codes`、`fins/slave_udp_serves_one_datagram`、
`fins/slave_tcp_allocates_node_and_serves_frames`、`fins/slave_tcp_handles_partial_reads`；
主站↔从站回环 `fins/factory_is_registered_in_host`、`fins/driver_probe_reads_cio_zero`、
`fins/driver_reads_words_over_udp`、`fins/driver_reads_words_over_tcp`、
`fins/driver_reads_tcp_partial_frames`、`fins/driver_writes_word_and_bit`、
`fins/driver_udp_timeout_is_scoped`、`fins/driver_reconnects_tcp_session`、
`fins/driver_rejects_wrong_sid`、`fins/driver_maps_remote_end_codes`、
`fins/read_adjacent_words_in_one_request`、`fins/read_does_not_merge_across_gap_or_area`、
`fins/read_splits_at_word_limit`、`fins/read_adjacent_bits_in_one_request`、
`fins/reads_numeric_array_with_value_codec`；`uic sim` 端到端
`fins/sim_mode_demo_config_reads_tcp_and_udp_points`。共 36 条。

### 2.8.1 Host Link（欧姆龙，`omron-hostlink`）主站

`omron-hostlink` 是欧姆龙的**串行 ASCII 链路**（也可经串口服务器转 TCP），与 `fins` 的二进制
FINS/TCP、FINS/UDP 是两条独立链路。一条会话按设备标签 `mode` 选负载：

| `mode` | 负载 | 能力 |
|---|---|---|
| `fins`（缺省） | `FA` 帧：ASCII 外壳里装一条 FINS 帧，FINS 头是**直连四字节**（ICF/DA2/SA2/SID） | 全部 FINS 内存区（CIO/WR/HR/AR/DM/EM）与位访问 |
| `cmode` | 经典 C-mode：`RR/RD/WR/WD`，地址与字数都是 4 位十进制 | 只有 CIO（0..6143）与 DM（0..9999）的字访问，**无位命令** |

两种负载共用同一套外壳：`@` + 单元号(2 BCD) + 头代码 + 正文 + FCS(2) + `*CR`。FCS 是从 `@`
到正文末尾逐 **ASCII 字符** 异或；响应比命令多两位等待时间回显。FA 的单帧读受响应 1115 字符
约束取 250 字，C-mode 卡在 30 字以避免多帧；读只合并同区、严格相邻的字，写逐点。
位点在 `cmode` 下明确报 `address_error` 并提示改用 `mode=fins`（C-mode 没有位命令，退化成
「读整字再取位」会让一次写覆盖同字其它 15 位）。

证据：FCS/外壳 `hostlink/fcs_xors_ascii_and_pads_to_two_digits`、`hostlink/frame_wraps_body_with_fcs_and_cr`；
FA 黄金帧与解析 `hostlink/fa_read_request_golden`、`hostlink/fa_write_request_golden`、
`hostlink/fa_response_text_strips_wait_echo`；C-mode `hostlink/cmode_read_request_golden`、
`hostlink/cmode_write_request_golden`、`hostlink/cmode_parse_maps_end_codes`、
`hostlink/cmode_rejects_bits_and_out_of_range`；配置 `hostlink/basics_defaults_and_labels`、
`hostlink/basics_rejects_invalid_transport_unit_and_mode`；从站 `hostlink/slave_*` 5 条；
真 TCP 回环 `hostlink/factory_is_registered_in_host`、`hostlink/driver_probe_reads_cio_zero`、
`hostlink/driver_fa_reads_and_writes_words`、`hostlink/driver_fa_reads_and_writes_bits`、
`hostlink/driver_fa_merges_adjacent_words`、`hostlink/driver_fa_does_not_merge_across_gap_or_area`、
`hostlink/driver_cmode_reads_and_writes`、`hostlink/driver_cmode_rejects_bit_points`；
伪终端（7 位 + 偶校验）`hostlink/pty_fa_reads_words`、`hostlink/pty_cmode_reads_words`。共 27 条。
明确不支持：跨网络路由（直连 ICF=00）、C-mode 的 RC/RG 时钟命令与位命令、多帧响应拼接、
订阅。边界见 [configuration.md](configuration.md) 的「Host Link 通道」。

## 2.9 ADS/AMS（Beckhoff TwinCAT）主站

`protocol: "ads"` 表示网关作为 ADS 主站，走 AMS over TCP（`transport: "tcp"`，默认端口
**48898**）。地址用 **PLC 符号名**（`MAIN.Temp`）而不是固定索引组 + 偏移：符号名是 TwinCAT
工程里唯一稳定的东西，索引组/偏移会随重新编译漂移。

| 能力 | 实现情况 |
|---|---|
| 承载 | AMS/TCP：6 字节外层头（2B reserved=0 + 4B length，length=32B AMS 头 + ADS 数据）+ 32B AMS 头 + ADS 数据；无握手，建好流即可发请求 |
| AMS 头 | TargetNetId(6)+TargetPort(2)+SourceNetId(6)+SourcePort(2)+CommandId(2)+StateFlags(2)+DataLength(4)+ErrorCode(4)+InvokeId(4)，多字节小端；请求 StateFlags=`0x0004`、响应 `0x0005` |
| 命令 | `0x0001` ReadDeviceInfo、`0x0002` Read、`0x0003` Write、`0x0004` ReadState、`0x0009` ReadWrite；其余命令字（含 AddNotification/DelNotification）未实现并显式报错 |
| 索引组 | `0xF003` GET_SYMHANDLE_BYNAME（**ReadWrite**：写符号名 + NUL、读 4B 句柄）、`0xF005` 按句柄读写、`0xF006` 释放句柄；其余索引组一律协议错误 |
| 地址 | `addressName` 就是符号名（如 `MAIN.Temp`）；不做索引组/偏移直读 |
| 值编码 | 线上是 PLC 原生小端，值点位声明 `byteOrder: DCBA`（整段反转）交给 `Uic.Driver.ValueCodec`；字符串/字节流不受影响，不写第二份数组字节序实现 |
| 句柄缓存 | 符号名 → 句柄按设备缓存，只有首次读/写才发 GET_SYMHANDLE；连接重建后继续复用（单例池按 Basics 分实例，句柄天然按设备隔离） |
| 0x711 自愈 | 读命中 `0x711`（符号版本失效，PLC 在线变更）时：释放旧句柄（best-effort）→ 从缓存移除 → 按名字重取 → 重读一次；只重试一次，再失败按原错误上抛，不把点静默记成坏值 |
| 配对 | 每请求递增 InvokeId，响应按 InvokeId 配对；**InvokeId 不符的帧一律丢弃继续读**，绝不把迟到/串包的回包当成这个点位的值 |
| 错误码 | AMS ErrorCode `0x6`/`0x7`/`0x712` → `Connection`（触发重建）；`0x711` → 自愈；其余 → `Protocol`。原始码始终进消息 |
| 探活 | `GetStatusAsync` 发 ReadState（`0x0004`），一次即验证分帧 + AMS 头 + 错误码；不写产线状态 |
| 串行 | 一条连接一把请求闸（`SemaphoreSlim`），一条连接上不允许两问交叉 |
| 明确不支持 | 订阅/通知（AddNotification）、UDP 承载、AMS 路由（跨路由器的 NetId 转发）、符号浏览（`0xF009` SYM_INFO 仅常量保留未接驱动）、事件/日志/文件等其它命令族 |

**为什么 GET_SYMHANDLE 用 ReadWrite 而不是 Write**：它既要写进符号名，又要把 4 字节句柄
读回来——Write 服务没有响应数据。早期实现按 Write 组帧时，从站只会回一条空成功，句柄永远
拿不到；这条事实由 `ads/symhandle_byname_request_golden` 与从站回环共同钉住。

**为什么值点位必须声明 `DCBA`**：ADS 线上是 PLC 原生小端，而 `ValueCodec` 的默认 `ABCD`
按大端连续字节解释。声明 `DCBA` 让驱动把整段反转回大端再交给 codec，数组逐元素反转由
codec 负责——驱动只做「整段翻转」这一件事，不重复实现数组重排。

**为什么 0x711 要自愈而不是报错**：TwinCAT 在线重编译后旧句柄全部失效，若驱动不释放
重取，采集会一直拿 `0x711`，而界面上只看到「点位坏」——真正的原因（句柄过期）看不到。
自愈一次就把连接拉回正常，且只重试一次，避免把「符号本就配错」变成无限重试。

**从站也接进了 `uic sim`**：`Uic.Sim.Ads` 在 `--ads-port`（默认 48898，AMS 标准端口）
上起 AMS/TCP 从站，与 Modbus/S7/BACnet/MC/FINS 共用一份脉搏。示例配置 `ads-1` 设备点位
覆盖 Float（`MAIN.Temp`/`MAIN.Pressure`）、UInt32（`MAIN.Counter`）与 Bool（`MAIN.Running`），
值点位 `DCBA`。

证据：`ads/netid_roundtrip`、`ads/netid_rejects_bad_octets`、`ads/ams_header_golden`、
`ads/ams_header_parse_sets_response_bit`、`ads/ams_header_parse_fields`、`ads/ams_header_rejects_short`、
`ads/read_request_golden`、`ads/write_request_golden`、`ads/readwrite_request_golden`、
`ads/read_response_parses_data`、`ads/read_response_error_throws`、`ads/read_state_response_golden`、
`ads/device_info_response_golden`、`ads/symhandle_byname_request_golden`、
`ads/symval_byhandle_request_golden`、`ads/release_handle_request_golden`、
`ads/symhandle_response_parses_handle`、`ads/error_code_maps_kind`、
`ads/symbol_version_invalid_is_rebuildable`、`ads/basics_parses_channel_labels`、
`ads/basics_defaults_source_port_and_netid`、`ads/basics_requires_target_netid`（纯函数）；
主站 `ads/factory_is_registered_in_host`、`ads/driver_reads_symbol_with_fake_stream`、
`ads/driver_writes_symbol_with_fake_stream`、`ads/driver_readwrite_command_with_fake_stream`、
`ads/driver_ignores_wrong_invoke_id`、`ads/driver_rebuilds_handle_on_711`、`ads/driver_probe_read_state`；
主站↔从站回环 `ads/loopback_reads_symbol_over_tcp`、`ads/loopback_writes_symbol_over_tcp`、
`ads/loopback_heals_after_symbol_version_invalid`、`ads/loopback_missing_symbol_is_bad_quality`、
`ads/loopback_times_out_when_server_drops`；`uic sim` 端到端
`ads/sim_mode_demo_config_reads_points`。共 35 条。

### 2.10 IEC 60870-5-104（电力 RTU/站内远动）主站

`protocol: "iec104"` 表示网关作为主站（控制站），走 IEC 60870-5-104 遥测/遥控
（W3/WA/WS 等命令族）。APDU **直接承载于 TCP 字节流**：起始字节 `0x68` + 1 字节长度自定界，
**没有 TPKT、没有 COTP、没有 CR/CC 握手**——那些是 S7comm 的 ISO-on-TCP 封装，不是 104。
端口默认 **2404**（IANA 注册）。值字节序为 Mode 1（小端在前），驱动侧映射到
`DataFormat.DCBA`，交 `Uic.Driver.ValueCodec` 解码，不写第二份字节序实现。

寻址复用 `PointAddress` 的 `area:offset` 结构：`addressName = "ca:ioa"`，Area 是十进制
公共地址 CA（1..65534），Offset 是信息对象地址 IOA（0..0xFFFFFF，3 字节小端）。IEC 104 没有
word.bit 寻址——一个 IOA 就是一个点。

| 能力 | 实现情况 |
|---|---|
| 分帧 / 序号 | `0x68`+长度自定界；APCI I/S/U 帧、15 位模 32768 N(S)/N(R) |
| 连接 | STARTDT act/con、STOPDT、TESTFR act/con；建链先发 STARTDT 等 con 才认为传输启动 |
| 读 | 每次按 CA 发一次总召唤（C_IC_NA_1）收整站快照，逐点位按 `DataType` 选 TypeID（Bool→1 / 16 位→9 / 32 位与浮点→13）解码；收 S 帧（结束标记）或读空闲超时收齐；缺失 IOA 记 `DataTypeError` |
| 写 | 单点命令 C_SC_NA_1(45)、短浮点设定 C_SE_NC_1(50)，等激活确认（COT=7 且 P/N=0）；否定确认或错误原因记失败；**命令不自动重发** |
| 时钟同步 | C_CS_NA_1(103) 本期只确认、不校正 |
| 不做 | TPKT/COTP 封装、FT1.2 文件传输、带时标类型（CP56Time2a 只解码、不发送）、累积量/步位置/双点等类型 |

从站 `Uic.Sim.Iec104` 也接进了 `uic sim`：`--iec104-port`（默认 2404）上起一个 104 从站，
与前面七条链路共用一份正弦脉搏。示例配置 `iec104-1` 设备点位覆盖 Bool（IOA 1 单点）、
Float（IOA 2/4 短浮点）、UInt32（IOA 3 短浮点承载原始计数），地址 `1:IOA`。

证据：`iec104/apdu_wraps_control_and_asdu`、`iec104/apdu_rejects_bad_start_and_length`、`iec104/apci_*`（I/S/U 帧与序号回绕）、
`iec104/asdu_*`（type 1/9/13/45/50/100/103 黄金帧与 VSQ/COT）、`iec104/cp56time2a_*`、
`iec104/quality_*`、`iec104/address_*`（纯函数）；从站纯函数 `iec104/slave_*`（总召唤快照 +
S 帧标记、单点/设定/时钟同步、COT=47）；主站连接/读/写 `iec104/driver_*`（STARTDT、断线重连、
逐点位类型映射、缺失 IOA、质量映射、命令与否定确认、命令不重发）；`uic sim` 端到端
`iec104/sim_mode_demo_config_reads_iec104_points`。共 45 条。

## 2.11 Fetch/Write（西门子，S5 协议族）主站

`protocol: "siemens-fetch-write"` 是西门子的**老**取数协议：16 字节定长头直接落在**普通
TCP** 上，**没有 TPKT、没有 COTP、没有 S7 头、没有握手、没有帧序号**。它和 `s7` 是两条
完全独立的链路，不能互相替代：

- 老 S7-300/400 配 CP343-1 / CP443-1 时，CP 上的 S7comm 是**被动连接**（只做 server、
  拒绝 COTP 连接请求），`s7` 主站连不上；
- Fetch/Write 是这类现场唯一的接法。反过来，S7-1200/1500 与多数 S7-300/400 的集成网口
  只认 S7comm，这时要用 `s7`。

口径出处（逐字节核对，不臆造）：SIMATIC NET NCM S7 for Industrial Ethernet
`C79000-G8976-C129-06` Appendix C p.211–214（帧结构表 + Parameter Values 表）、
Entry-ID 23592043 V2.2 §3.2.1–§3.2.5、TIA CP1543-1 的 Parameter values 表。

| 能力 | 实现情况 |
|---|---|
| 承载 | 普通 TCP，端口默认 **102**（可经通道 `port` 覆盖）；**无** TPKT/COTP/ISO-on-TCP |
| 会话 | 无握手、无连接建立、无 PDU 引用号（偏移 3 恒 `0x01`，请求与应答同值，**不能用来配对**）；一条连接上并发发帧必然错位，所以逐帧串行 |
| 分帧 | 16 字节定长头 + **从已发请求推导**的数据段长度：应答头里没有数据长度字段（偏移 12–13 在应答里是 free） |
| 区域 | ORG `01`=DB、`02`=M（位存储）、`03`=PII（输入）、`04`=PIQ（输出）；`area` 写 `db<N>` / `m` / `i` / `q`，大小写不敏感 |
| 寻址 | `addressName` 是 `area:字节偏移[.位号]`，位号 0..7；**DB 的偏移是字节偏移**（与 `s7` 一致），驱动内部再 `÷2` 成 DW 字号 |
| 长度单位 | **随区而变**：DB 是**字**（字节数 ÷ 2，须偶数）、M/I/Q 是**字节**。写错倍率的现象是「值像对的、位置全错」 |
| DB 约束 | 非 bool 点位的字节偏移与字节长度都必须是**偶数**（DB 按字寻址），**不自动对齐**：补 0 凑偶会让接收侧按「字段 × 2」多拿一个字节，是静默错值 |
| 位访问 | 线路层没有位寻址。读位 = 读所在字节（M/I/Q）或所在字（DB）再提位；写位 = 读-改-写，**非原子**（同一字节上并发的位写会互相覆盖） |
| 错误码 | 偏移 8：`0` 成功、`2` 块不存在、`3` 块太小/越界、`6` 无效 ORG ID，其余原样进消息（`unknown error 0xNN`）；非 0 时响应**没有数据段**，整帧仍是 16 字节 |
| 批量 | 协议**没有多子项能力**，一帧一个地址段。驱动把**列表相邻 + 同区 + 地址连续**的点并成一帧（合并后 ≤ 8192 字节），位点不参与合并 |
| 探活 | 「TCP 通了」不等于「CP 启用了 Fetch/Write」——首帧无响应正是这个配置项没开的典型现象。探活读 `M:0` 一个字节 |
| 明确不支持 | T/C（ORG ID 未在官方 16 字节头文档中定义，`T:`/`C:` 报地址错）、ISO/ISO-on-TCP 承载、位写原子化 |

**官方明示例外（必须知道，否则现场表现是「莫名断线」）**：M/I/Q 的 WRITE 越界时 PLC
**不回错误码，直接断掉 TCP 连接**。驱动在「连接级失败且上一帧是 M/I/Q 写」时把这句话写进
错误消息，并在客户端侧先做范围校验，把可预见的越界挡在发帧之前。

**为什么 DB 偏移暴露成字节而不是 DW 字号**：点表与 `s7` 驱动共用一套写法，
`DB20:100` 在两个西门子协议里都是「字节 100」。若把 DW 字号暴露出去，同一份点表迁移时
`DB20:100` 会变成字节 200——这是本协议最经典的错值坑。换算只发生在驱动组帧时。

从站 `Uic.Sim.S7/FetchWriteSlave.cs` 只在测试回环上用，不接 `uic sim`（与 1C 同策略）。
它把「M/I/Q 写越界」实现成「不回包、直接断链」，用例才能验到那条官方例外。

测试证据：`fetchwrite/*` 共 50 条（23 报文级 + 27 从站/回环/窗口），黄金帧对到
p.212–214（DB/M/I/Q 各一组读写、应答数据从偏移 16 起、11–15 的 free 字节不校验、
错误码 2/3/6 与未知码文案），单位语义（DB 起始地址按 DW、长度按字；M/I/Q 按字节），
地址拒绝（T/C、DB0、DB256、位号 8、未知区一律 Address 错；T/C 另在回环里验「探活之后一帧都不发」），
bool（DB 奇数字节偏移取 `offset%2`、M 区末字节只读 1 字节、位写只动那一位），
窗口合并（连续合一帧、间隔各自成帧、DB 合并按字、位点不合并、超 8192 切帧），
回环（探活、混合区读、写后读回、越界逐点坏值、断链提示、重连、沉默 PLC 超时）。

## 2.12 Allen-Bradley DF1 全双工（`ab-df1`）主站

SLC 5/03、5/04 与 MicroLogix 的 DF1 通道（串行，或串口服务器转 TCP）。这是 AB 在
`ethernet-ip-cip` 之外的第二条路：老的 SLC 只有串口 DF1，没有以太网 CIP。

**链路层（全双工，p.5-4/5-5）**：`DLE STX` + 应用层字节 + `DLE ETX` + 校验。校验支持
BCC（模 256 和取二进制补码，只算 STX 与 ETX 之间字节）与 CRC-16（`X^16+X^15+X^2+1`，右移，
初值 0，覆盖报文 + `ETX`，低字节先），设备标签 `checksum: bcc|crc`（缺省 bcc）。数据区 `10H`
在线上写成 `DLE DLE`，**BCC 只算一个 `10`**；`BCC` 自身恰为 `10` 时不再加倍。链路层应答
`DLE ACK`(10 06) / `DLE NAK`(10 0F) / `DLE ENQ`(10 05)：NAK 重发、ENQ 需重发，缺省上限 3 次
（`retries`），单步超时约 1 s（`timeoutMs`，缺省 1000）。

**应用层（PCCC，p.6-3）**：命令 `DST SRC CMD STS TNS(2) FNC ADDR SIZE DATA`；响应
`SRC DST CMD|0x40 STS TNS [EXT STS] DATA`——**响应没有 FNC**。`SRC=0` 时由接口模块回填本节点号；
重复检测靠 `SRC+CMD+TNS`。只做两条命令：`0F/A2`（protected typed logical read）与 `0F/AA`（write），
包体 `Size FileNo FileType EleNo SubEle`（`Size` 单位字节、不含地址字段；文件号/元素号/子元素号
0–254，≥255 写 `FF` + 2 字节低字节先；数据低字节先）。文件类型码：`84` status、`85` bit、`86` timer、
`87` counter、`88` control、`89` integer、`8A` float、`8B` output、`8C` input、`8D` string、`8E` ASCII、`8F` BCD。

**地址语法**：`N/B/F/T/C` 文件表——`<字母><文件号>:<元素号>[/<位>|.<PRE|.ACC|.EN|...>]`。
字母决定文件类型（`N`→integer、`B`→bit、`F`→float、`T`→timer、`C`→counter）；`/bit` 读整字后本地
取位、写走读-改-写（非原子）；`T`/`C` 每元素 3 字：`0` 控制、`1` `.PRE`、`2` `.ACC`。表外文件类型
（`S`/`R`/`ST`/`A`/`BCD`）、`I:`/`O:` 槽位、`.EN/.DN/.TT` 位号一律明确拒绝。

**数据区字节序**：全小端（p.7-39）——多字节值按元素**整段反转**，即 `DataFormat.DCBA`，
**不是**「字对调后 ABCD」。驱动固定用 `DCBA`，忽略点位/设备 `byteOrder`。

**上限**：SLC 5/03、5/04（无 IP）读 236 / 写 234 字节；SLC 500、5/01、5/02 均 82；带 IP 225/223。
驱动按连续字合并窗口，超上限切帧。

**状态码映射**：STS 高半字节是远端错（`10` 非法命令 → Protocol、`20` 主机问题、`30` 节点缺失 →
Timeout、`40` 硬件故障 → Device、`50` 地址/保护、`60` 命令保护、`70` Program 模式、`80` 兼容文件、
`90` 缓冲满 → Resource、`A0`/`C0` Wait ACK、`B0` 下载中、`F0` 见 EXT STS），低半字节是本地错
（`01` 缓冲满、`02` 不可保证送达、`03` 重复令牌、`04` 端口断开、`05` 应用层超时、`06` 重复节点、
`07` 离线、`08` 硬件故障）。EXT STS（CMD 0F）细分字段/层级/符号/地址/过大/权限/类型/…
一律归到最近的 `ErrorKind`，未知码给原文。

**明确不做**：半双工轮询/多站（PLC-5、SLC 5/01/5/02）、PLC-2 无保护读写、PLC-5 word range /
逻辑二进制与 ASCII 地址、PCCC CIF、符号寻址、`0F/A7`/`AF`、typed read/write、read-modify-write
命令、`06/*` 诊断、`S`/`R`/`ST`/`A`/`BCD` 文件与 `I:`/`O:` 槽位。

测试证据：`df1/*` 共 21 条（codec 15 + 回环 6）。codec：BCC/CRC 黄金帧（`10 02 08 09 06 00 02 04 03 10 03 E0`
等，含 DLE 转义与「`BCC` 为 `10` 不加倍」）、解析器对控制符/噪声/非法转义的处理、`0F/A2` 读与
`0F/AA` 写请求帧、回包 TNS 回显且无 FNC、EXT STS、`N/B/F/T/C` 地址与 `FF` 展开、表外类型/后缀拒绝、
STS/EXT STS 映射、常量与手册一致。回环：pty 读字、写后读回、`F8:0` float 整段反转、`B3:0/5`
读改写保留邻位、`T4:0.PRE`、TCP 串口服务器形态。扰动验证：把 `DCBA` 改 `ABCD` 使读/float/定时器
三条 FAIL；把位清掩码改坏使 RMW FAIL。

## 2.13 西门子 S7-200 PPI（`siemens-ppi`）主站

S7-200 的 PPI 编程口 / PPI 电缆（RS-485 半双工，或串口服务器转 TCP）。PPI 与 S7-300/400
的 S7comm 是两条链路：编程口上的 S7comm 主站连不上，只能走这条。

**链路层（spec §1.1）**：`68 LE LER 68 DA SA FC [S7 作业] FCS 16`。`LE = LER = DA…末数据字节数`
（= 整帧长 − 6）；`FCS = DA…末数据字节的累加和 mod 256`（**不是异或**）；`DA` 是从站（PLC）
PPI 地址、`SA` 是主站（PC / PPI 电缆）地址，均 0–126。外层 `FC`：读 `6C`、写 `7C`、从站数据
`08`、主站确认 `5C`。短帧 `10 DA SA 5C FCS 16` 只用于主站确认；从站另有单字节应答
`E5`（收到）/ `F9`（本版识别、主站不主动发）。帧间静默 35 bit 时间。

**事务（两段式，spec §1.2）**：主站发作业帧 → 从站回 `E5` → 主站发确认 `10…5C…16` → 从站
执行并回数据帧（读）/ 回 `E5`（写）。也兼容「一阶段」从站：直接回 `68` 数据帧，免确认。
驱动对两种都认，按第一个字节分流（`68` = 一阶段、`E5` = 两段式）。超时与协议错按
`retries`（缺省 3）重发，单次事务超时 `timeoutMs`（缺省 1000 ms）。

**应用层（复用 `Uic.Codec.S7`）**：内层就是标准 S7 作业——`S7Read.BuildRequest` /
`S7Write.BuildRequest` 组帧、`S7Read/S7Write.ParseResponse` 解析，PPI 只负责链路层与地址入口。
区码与 S7-300/400 一致，但 **V 内存 = area `0x84` + DB1**（libnodave 口径），`I/Q/M =
0x81/0x82/0x83`（DB0），`AI/AQ = 0x06/0x07`（S7-200 特有，**只字读写、位访问报错**）。
数据区大端，尊重点位 `byteOrder`（VD 里的 float 常配 `CDAB`）。

**地址语法**：`v:100`、`m:10.0`、`i:0.0`、`q:0.0`、`aiw:0`、`aqw:0`——`区名` + `:` + 字节偏移，
可选 `.bit`（0–7，AI/AQ 除外）。区名 `v`（也接受 `vb`/`vw`/`vd` 别名）、`m`、`i`、`q`、`aiw`、`aqw`；
读几字节由点位 `dataType` 决定，B/W/D 不在地址文本里写。表外区（`sm`/`s`/`t`/`c`/`hc`）与 bit 8–15
一律明确拒绝。

**上限**：单帧读写各 208 字节（按**数据字节**算，不含 12 字节请求项与 4 字节响应头）。
超限逐点标坏并点名上限，不发帧。

**明确不做**：多主令牌环、STOP/RUN、密码读取、固件下载、自由口模式、`SM`/`S`/`T`/`C`/`HC` 区、
AI/AQ 位访问、SD1 短帧寻呼、PPI Over Ethernet（走 `s7` 协议）。

测试证据：`ppi/*` 共 33 条（codec 21 + 回环 12）。codec：读 VB100 / VW100 / M10.0 黄金帧
（FCS `8B`/`8C`/`B5`）、读响应 Ack_Data（FCS `5D`）、写 VB100（FCS `BF`）、确认帧
`10 02 00 5C 5E 16`、FCS 是累加和而非异或、`LE = 整帧 − 6`、坏 FCS/ED/长度拒绝、`E5`/`F9`
单字节、地址映射（V→DB1、M/I/Q、AI/AQ 只字）、表外区与 bit 8–15 拒绝、与 `Uic.Codec.S7` 的
项编码逐字节一致、两段式步骤顺序。回环：pty 读 VW100、写 VB100 后读回、VD100 float、
M10.0 只清目标位、I0.0 读 / Q0.0 写（写输入被从站拒绝）、AIW0、208 字节边界（210 拒绝且不发帧）、
两段式与一阶段从站的首字节（`E5` vs `68`）、一阶段从站端到端读、TCP 串口服务器形态。
扰动验证：确认帧 DA/SA 写反 → 读 FAIL；读上限 `>` 改 `>=` → 边界 FAIL；从站强制两段式 →
一阶段首字节 FAIL；均 sha256 复原。

## 3. 北向：只做「网关 → 上位机」，其中只有 OPC UA 是双向的

### 3.1 REST + SSE

已实现且是控制台唯一依赖的通道：设备/点位查询、批量与单点写入、配置
validate/apply/versions/diff/rollback/export/import、模板 CRUD 与批量实例化、
点表 CSV 导入、命令执行、指标/健康/日志/诊断包、SSE 事件流。
契约见 [northbound-api.md](northbound-api.md)。

### 3.2 MQTT

只实现 **MQTT 3.1.1 客户端**，角色是发布者（北向）：

| 能力 | 实现情况 |
|---|---|
| 版本 | 3.1.1（CONNECT/PUBLISH/SUBSCRIBE/PINGREQ 等），不支持 MQTT 5 属性 |
| QoS | 0 / 1；未实现 QoS2 |
| 保留消息 | `$birth`、`$state` 用 retained；`$death` 由 broker 代发遗嘱 |
| 主题 | 前缀 + `{site}` + `{device}` + `{point}` 模板；`$birth`/`$state`/`$death` 固定后缀 |
| 重连 | 指数退避（起始 ≥500 ms，可配；逐次翻倍、上限 30 s，成功后重置回起始值）；重连后重发 `$birth` 与全部 `$state`，并重订阅 |
| 设备下线 | 清 `$state` 的 retained（空载荷 + retain），并从重连补发集合中移除 |
| 下行命令 | 请求/结果双主题，按 `id` 做 5 分钟进程内幂等（按单调时钟计时，校时跳变不影响窗口）；只放行 `driver.restart`、`device.selftest`、`outbox.flush`、`log.level`、`diag.bundle` |
| 传输 | 明文 TCP 或 TLS（`northbound.mqtt.tls`，校验服务端证书链**与主机名**，支持自定义 CA）；WebSocket 未内置。证书链半分由 `mqtt/tls_publishes_over_custom_ca` / `mqtt/tls_rejects_untrusted_broker` 钉住，主机名半分由 `mqtt/tls_rejects_hostname_mismatch` 钉住（链可信但 SAN 不含连接主机 → 仍拒绝，否则中间人可用任意同一 CA 签发的合法证书冒充） |

MQTT 3.1.1 的报文实现放在协议层 `Uic.Codec.Mqtt`：北向发布与南向订阅各持有一个
客户端实例，生命周期互不相干（北向 sink 随配置重载重建，南向连接跟着设备走）。
南向取数见 §3.5；两侧共用同一份 CONNECT/PUBLISH/SUBSCRIBE 编码，行为不会漂移。

### 3.3 OPC UA 服务端

| 能力 | 实现情况 |
|---|---|
| 角色 | 服务端（地址空间提供者） |
| 传输 | `opc.tcp://`，UA TCP |
| 安全 | 仅匿名 + `SecurityPolicy.None`；配置成其它策略、关闭匿名读、或端点不是 `opc.tcp://host:port` 都直接拒绝启动（`OpcUaServerOptions.FromConfig`）。端点集合也只声明一条 None + 一个匿名令牌——由 `opcua/server_options_are_anonymous_and_none_only` 与 `opcua/server_endpoint_advertises_only_none_and_anonymous` 断言，而不是靠「匿名客户端连得上」间接推断 |
| 地址空间 | `UIC/<site>/<device>/<point>`，设备节点带类型定义（自定义 `DeviceType`，`FolderType` 的子类型、注册在 `ObjectTypes` 下），点位是 `BaseDataVariableState`（`BaseDataVariableType`）；由 `opcua/anonymous_session_read_write_subscribe` 读设备/点位的 `TypeDefinition` 并反查 `DeviceType` 是否注册钉住 |
| 读 | 标准浏览 + 读；值来自 `PointCache` |
| 写 | 点位可写时开放 `CurrentWrite`（`point.Writable && AllowAnonymousWrite` 决定 `UserAccessLevel`，这也是 `Write` 的放行闸门——不含就回 `BadNotWritable`，由 `opcua/anonymous_session_read_write_subscribe` 读可写/只读两点的 `UserAccessLevel` 钉住）；写入走 `Scheduler.WriteAsync`，与 REST 写入同一条路径 |
| 订阅 | 由标准服务端栈提供 MonitoredItem/Subscription |
| 审计 | 写入次数/失败次数计入服务端指标 |

### 3.4 OPC UA 客户端

| 能力 | 实现情况 |
|---|---|
| 角色 | 客户端（网关去读 PLC/SCADA 的 UA 服务端） |
| 协议栈 | `OPCFoundation.NetStandard.Opc.Ua.Client`（官方栈），不手写二进制层 |
| 传输 | `opc.tcp://`，端点由通道 `host`/`port`（默认 4840）+ `labels.endpointPath` 拼出 |
| 寻址 | 符号寻址：`addressName` 写成 `symbol:` 前缀 + NodeId 文本（`symbol:ns=2;s=Demo.Temp` / `symbol:ns=2;i=85`）；省略 `ns=` 时命名空间取 0 |
| 安全 | `labels.securityPolicy` = `None` / `Basic256Sha256`，`labels.securityMode` = `None` / `Sign` / `SignAndEncrypt`；**端点按配置精确匹配，找不到就报错并列出服务端实际档位，绝不静默降级** |
| 身份 | 匿名（`UserIdentity` 空实例）。用户名/口令链路没有接进驱动，配置了也不会试图登录——由 `opcua/client_ignores_configured_credentials_and_stays_anonymous` 钉住：设备标签配上故意写错的 `username`/`password`，仍能连上只提供 Anonymous 令牌的内置服务端并读到 Good 值；若真去登录，客户端栈会因服务端没有 UserName 档位直接报 `BadIdentityTokenInvalid` |
| 读 | 一轮的点位合并成一次 Read 服务调用，按服务端 `MaxNodesPerRead` 分片；地址写错的点位单独落 `address_error`，不拖累同批其他点 |
| 写 | Write 服务，逐点裁决；越界/类型不符（如数组值写进标量点位、标量写进数组点位、元素个数不符）在**发到线上之前**就被拒绝（`OpcUaValues.Encode` 抛 `DriverException`，报 `address_error`；由 `opcua/encode_writes_values` 断言数组→标量点与标量→数组点两侧都抛，且越界/类型不符各归 `ErrorKind.Address`） |
| 订阅 | MonitoredItem + Subscription；`OpcUaDaq` 在通知回调里把样本经 `OnDataEventAsync` 抛出（`ResultData` 是 `dict<AddressName, AddressValue>`），`DaqSession`（可选接口 `ISubscriptionSession`）把载荷转成引擎样本并回调——由 `daq/session_subscription_pushes_samples`（假 `IDaq` 触发事件）与 `opcua/client_read_write_subscribe`（真实回环）两侧钉住 |
| 证书 | PKI 默认落在 `<dataDir>/opcua-client-pki`（`labels.pkiDir` 可覆盖，相对路径按数据目录解析）；首次连接自动生成客户端自签证书 |

**1b 迁移后的失败语义**：引擎经 `DaqSession` 只按 `OperateResult.Status` 判成败，驱动侧的
`ErrorKind` 不再透传。选端点失败、证书不可用这类「配置/环境不匹配」在上层表现为
`ErrorKind.Connection`，原因完整保留在消息里（`opcua/client_secure_policy_fails_without_match`
断言消息含 `does not offer` 与双方策略档位）。这是过渡期已知的语义损失，1c 收口时再评估。

**两处必须说清的边界**：

1. **订阅已经到适配器，但没有接入采集主路径。** `OpcUaDaq` + `DaqSession` 的推送链路
   已实现并通过回环与假驱动用例，但 `DeviceActor` 仍然按周期轮询——与 Modbus/S7 完全一致。
   把订阅接进采集要另做「推送驱动的重试/熔断/代次隔离」，以及没有周期可依据时的看门狗语义，
   属于独立的调度改造。所以现在的 `Capabilities.Subscribe = supported` 说的是
   「这个驱动能提供订阅」，不是「采集走订阅」。
2. **Basic256Sha256 没有仓内端到端。** 内置服务端（`Uic.OpcUa`）只提供
   `SecurityPolicy.None`（配置校验就拒绝其它策略），因此无法在仓库内跑通一条
   加密会话。已覆盖的部分：策略名/模式校验、`SelectEndpoint` 的精确匹配与
   失败信息（`opcua/endpoint_selection_never_downgrades`），以及真连一次
   「配置要 Basic256Sha256、服务端只有 None」必须显式失败
   （`opcua/client_secure_policy_fails_without_match`）。**首次上真机时必须单独验一次
   证书信任链与加密会话**，别拿这套用例当加密已验收。

**明确不支持并显式报错**：`nsu=` / `svr=`（服务端作用域命名空间）、
Basic128Rsa15/Aes 系列策略、结构体/ExtensionObject 类型的值、BCD 类型（网关侧已整体退出）。

### 3.5 MQTT 南向订阅（只读）

| 能力 | 实现情况 |
|---|---|
| 角色 | 订阅方（网关从 Broker 取现场数据） |
| 协议栈 | `Uic.Codec.Mqtt`（与北向发布共用一份 3.1.1 实现），驱动在 `Uic.Driver.Mqtt` |
| 传输 | 明文 TCP（默认 1883）或 TLS（`labels.tlsEnabled` / `tlsCaFile` / `tlsInsecureSkipVerify`） |
| 寻址 | 符号寻址：`addressName` 写成 `symbol:` 前缀 + 主题过滤器，字段路径接在 `#` 后（如 `symbol:plant/+/temp#data.temp`）；`#` 只在后接内容时当分隔，结尾 `#` 保留为多级通配 |
| 取值 | 字段路径（`data.temp` 或 JSON 指针 `/data/temp`）；设备标签 `payloadField` 提供默认值（默认 `value`）；`#` 后的字段逐点覆盖 |
| 载荷 | JSON 标量/对象/数组；北向 Sample JSON 的 `{"type","num"}` 值信封会先解包再按本地点表类型转换，网关可级联 |
| QoS | 0 / 1；QoS2 不支持 |
| 重连 | 协议层自动重连并重发 SUBSCRIBE（clean session）；起始间隔可配（≥500 ms），指数退避上限 30 s（`MqttClient.NextReconnectDelay` 纯函数，`mqtt/reconnect_backoff_doubles_then_caps` 钉住翻倍与 30 s 封顶） |
| 质量 | Snet 只有 6 态，按语义收敛：从未收到报文 / 超过 `labels.staleAfterSeconds` 未更新 / 非 JSON 载荷 → `Exception`（线上 `bad`，数据面问题）；字段缺失或类型不符 → `DataTypeError`（线上 `address_error`，点表与发布方契约的问题）。9 态旧模型已删除，引擎侧直接使用同一套 `QualityType`，不再有兼容映射 |
| 写入 | 不支持（`WriteAsync` 逐点回 `Exception`，消息说明「南向是只读，请发命令主题」）；南向命令通道不在本版范围 |

**边界必须说清**：

1. **采集路径是「订阅 + 缓存」，不是推送驱动。** 驱动在内部维持订阅，`ReadAsync`
   返回最近一条报文的解析结果；调度器仍按周期轮询。这样不需要改 `DeviceActor`，
   代价是缓存值会被反复采样（死区与 Outbox 的既有语义照常生效）。1b 迁移没有把入站
   报文转成 `OnDataEventAsync` 推送——订阅桥只接到了 OPC UA（`ISubscriptionSession`），
   轮询仍是采集主路径。
2. **首次读到值之前、以及过期之后，引擎侧都是 `Bad`（带原因文本）。** Snet 没有 `Stale`：
   「没收到报文」「超过 `staleAfterSeconds`」「载荷不是 JSON」都是 `Exception`，映回引擎
   侧的 `Bad`；只有「字段缺失/类型不符」保留 `address_error`。`ProbeAsync` 只验证
   「连上 Broker + 订阅未被 ACL 拒绝」，不等数据——发布方可能本来就没上线。过期值不会被
   抹掉：界面仍显示最后一次读数，质量带着「last message … older than Ns」说明。
3. **数据面的坏值不触发熔断。** 熔断只看整批 `OperateResult.Status`（`OnAsync` 失败才算
   链路故障）；`Exception`/`Bad` 是逐点质量，与 Modbus/S7/OPC UA 一致，一个配错的点位
   不会把整台设备拖进降级。
4. **不支持用户名/口令。** 本版本的凭据链路只覆盖北向，南向设备标签是明文落盘的；
   配了 `labels.username` / `labels.password` 会显式报 `unsupported`，而不是静默忽略。
   需要认证时用 TLS + Broker 侧网络 ACL（与 OPC UA 的匿名身份策略一致）。
5. **不支持 QoS2、持久会话、客户端证书、WebSocket。** 需要这些语义的部署应当把
   Broker 的能力边界写清楚，而不是期待驱动「顺手」兼容。
6. **单例池复用实例时订阅主题会重绑。** `CoreUnify` 按配置复用 `MqttDaq`，配置重载
   换掉点位表后工厂每次 `Create` 都重绑点位并重建订阅（旧客户端先关再建新主题），
   否则复用出来的实例会订阅上一台设备的主题（`mqtt/driver_rebinds_subscriptions_when_point_table_changes`
     钉住这条）。

## 4. 没实现的协议：分三类，不要混为一谈

### 4.1 M 级采集协议缺口已补齐

**PRD 中 M 级的采集协议缺口已全部补齐**：Modbus、S7、OPC UA 客户端、MQTT 南向订阅
与 BACnet/IP 剩余能力均已落地并有可自动跑的用例。当前没有待实现的 BACnet 核心采集延期项；
非 M 级范围边界见 §2.4 与 [requirements-traceability.md](requirements-traceability.md)。

**file 寻址已落地**：Modbus（TCP/RTU/ASCII）实现 FC20 读文件记录与 FC21 写文件记录，
`address.kind = "file"` 的 `fileId` / `recordId` 直接映射到帧里的「文件号 + 记录号」，
`length`（或按数据类型推出的寄存器数）映射到「记录长度」。内置从站同步实现这两个功能码，
主从共用同一份编解码。文件寻址没有「记录内偏移」——`Address.Offset` 必须为 0，
非 0 会在配置校验阶段被拒绝（跳过校验直接构造 `PointRef` 时在编码阶段也会拒），
否则读到的是「从记录头开始的一段」，值像对的、位置全错。
记录长度以**寄存器**计，而 FC20 响应里的数据长度以**字节**计：这对字段看混就是「读回一半」。
证据：`golden/file_record_read_2_regs`、`golden/file_record_write_2_regs`、
`golden/rtu_file_record_read_2_regs`、`golden/ascii_file_record_read_2_regs`、
`codec/file_record_read_frame_shape`、`codec/file_record_write_frame_shape`、
`codec/file_record_decode_rejects_bad_frames`、`loopback/file_record_read_and_write_round_trip`、
`loopback/missing_file_record_maps_to_address_error`、`loopback/file_offset_is_rejected`、
`serial/rtu_file_record_round_trip`、`config/four_address_kinds_validate`。

故障注入矩阵的 12 类已全部有可自动跑的用例（磁盘满、时钟跳变、进程假死用真实注入点
补齐，见 [requirements-traceability.md](requirements-traceability.md) §7），因此不再列在此表。

### 4.2 PRD §6.1 明确不做（产品范围决定）

| 协议 | 计划 | 依据 |
|---|---|---|
| BACnet/IP | Wave 2（实现已落地） | `docs/03-product/07-roadmap.md` |

**MC 3E / A 兼容 1E / 计算机链接 1C（三菱）、EtherNet/IP + CIP、欧姆龙 CIP（NJ/NX）、FINS、ADS/AMS 与 IEC 60870-5-104 已在本版落地**，
不再是路线图缺口，见 §2.5、§2.6、§2.7、§2.8、§2.9、§2.10。本表的计划标记记录原路线图，
不代表当前实现状态；BACnet/IP 与 IEC 104 均已补齐，见 §2.4、§2.10。
FINS、ADS 与 IEC 104 三行已从本表移出：它们原本标的是 Wave 2 的「计划」，现在已经实现，
留在「不做」的表里会与 §1、§2.8、§2.9、§2.10 自相矛盾。

这些协议的扩展点与 S7 相同：一个驱动包 + 黄金帧 + 一致性用例，不需要改调度、
北向或 UI。差别只在协议本身的复杂度（104 的遥测/遥信分类）。
CIP 已经按这条路落地，算是一次复杂度更高的验证：三套寻址形态
加一层会话句柄，仍然只落在 codec/driver/sim 三个程序集里。

### 4.3 不适合本架构（不是排期问题）

| 协议 | 为什么不适合 | 如果客户硬要 |
|---|---|---|
| **PROFINET IO** | 走以太网二层（EtherType 0x8892），需要原始套接字、实时优先级、GSDML 组态；IRT 还依赖专用网卡。本项目的模型是「IP 之上的请求/响应轮询」，套不进去 | 用支持 PROFINET 的网关/主站卡做协议转换，本产品只采转换后的 Modbus/OPC UA |
| **EtherCAT** | 主站需要实时网卡与分布时钟同步，周期是微秒级；它不是「读一个地址」的协议，而是过程数据镜像 | 同上：由专用主站把过程数据映射成 Modbus/OPC UA |
| **GB/T 28181** | 是视频监控的 SIP 信令 + RTP 媒体流，不是遥测轮询；要处理注册、心跳、目录查询、实时点播、录像回放，和「点位 + 质量码」的数据模型没有交集 | 单独的视频接入服务，本产品只做设备在线状态/告警的北向汇聚 |

把这三类硬塞进 Snet 的 `IDaq` 会逼着驱动接口长出「流」「订阅」「二层帧」等概念，
最后每个驱动都只能用其中一小部分——这正是本项目要避免的「宽接口」。

## 5. 加一个协议要做什么

以已落地的 S7 为参照，最小闭环是五步（细节见 [implementation-notes.md](implementation-notes.md)）：

1. **地址表达式**：`PointAddress`/`AddressText` 已支持 register/symbol/object/file 四类形态，
   先确认目标协议的寻址能落在模型里；落不进去就先在驱动层扩展文本解析，不要先写驱动。
   S7 复用了 register（`area` 写 `db1`），没有新增字段；Modbus 的 FC20/21 复用了 file
   （`file:文件号:记录号`），也没有新增字段。
2. **分帧层**：把「收一条完整报文」抽成独立类型（参考 `Uic.Codec.S7/S7Frames.cs`、`Uic.Codec.Modbus/Frames.cs`），
   驱动只面对完整 PDU。
3. **编解码 + 黄金帧**：每个功能码至少一份请求/响应黄金帧，异常码也要有；
   `testdata/golden/*.json` 是验收门槛，不是可选文档。S7 的黄金帧是手算十六进制写在
   `tests/Uic.Tests/S7/S7CodecTests.cs` 里的（它依赖运行时构造的字节，不适合静态 JSON）。
4. **`IDaq`**：实现 `Create(config)` 造出协议会话。`Probe` 负责探活，`Read`/`Write` 只做协议语义，
   不做调度；地址语法由驱动在解析 `addressName` 时解释。能力四态等自述元数据已删除，协议参数以文档为准。
5. **注册 + 用例**：在 `Program.cs` 注册驱动，补一致性用例（T1–T18 中适用的部分）
   与一条端到端回环（有仿真的协议优先用仿真）。S7 的四步是
   `Uic.Codec.S7` + `Uic.Driver.S7` + `Uic.Sim.S7` + `s7/*` 用例。MC 3E 走的是同一条路，
   而且证明「寄存器寻址」这一形态可以承载完全不同的协议语义：`D:100` 里的 `D` 是软元件名、
   偏移是软元件编号，配置层只看到 `area:offset` 文本。CIP 走的也是同一条路
   （`Uic.Codec.EipCip` + `Uic.Driver.EipCip` + `Uic.Sim.EipCip` + `eip/*` 用例），
   并且证明不透明的 `addressName` 不止承载一种寻址形态：符号标签 `Motor1.Run`、文件地址
   `N7:0`、对象属性 `object:1:1:3` 三种毫不相干的写法由 codec 里的方言解析器各自吸收，
   收敛成同一个 `EipTarget` 之后封装层与报文路由完全不感知方言差异。FINS 走的是同一条路
   （`Uic.Codec.Fins` + `Uic.Driver.Fins` + `Uic.Sim.Fins` + `fins/*` 用例），并证明同一个
   协议名可以覆盖两种承载（TCP/UDP 只差最外层封装）。ADS 也走同一条路
   （`Uic.Codec.Ads` + `Uic.Driver.Ads` + `Uic.Sim.Ads` + `ads/*` 用例），它把 TwinCAT
   原生的「符号名 → 句柄 → 值」路径收进同一套 `IDaq` 形态，并示范了「在线变更（0x711）
   时驱动侧自愈一次」这类会话级语义不需要动调度层。Fetch/Write 同样走这五步
   （`Uic.Codec.S7/FetchWriteFrames.cs` + `Uic.Driver.S7/FetchWrite*` + `Uic.Sim.S7/FetchWriteSlave.cs`
   + `fetchwrite/*` 用例），它证明两件事：**同一家厂商的两代帧可以并存为两个协议名**
   （`s7` 是 ISO-on-TCP 上的 S7comm，`siemens-fetch-write` 是普通 TCP 上的 16 字节头），
   以及「一帧一个地址」的协议把批量效率全部压在驱动侧的**窗口合并**上——协议本身没有
   多子项能力，合并规则（同区 + 连续 + 上限）写错只会表现为「多几个来回」，不会报错。

## 6. 怎么核对这份文档

- 代码层：`src/Uic.Driver.*`、`src/Uic.Sim.*`、`src/Uic.OpcUa`、`src/Uic.Northbound`；
  `Program.cs` 里 `drivers.Register(...)` 是驱动清单的唯一事实来源。
- 需求层：[requirements-traceability.md](requirements-traceability.md) 的 FR-COL 表逐条标注了
  「已实现 / 部分实现 / 刻意没做」及证据用例。
- 厂商层：[plc-vendor-gap-assessment.md](plc-vendor-gap-assessment.md) 按 ThingsGateway 的
  「PLC 与控制器」51 个协议页逐页标注 ✅/◐/❌，回答「还差哪些厂商、差的是帧还是变体」。
- 测试层：`dotnet run --project tests/Uic.Tests -- --list` 能看到全部用例名；
  `docs/testing.md` 有分组说明。
- 追溯矩阵的用例引用已对着 `--list` 全量核对过一遍，并**全部点名到具体用例**——不再用
  `loopback/*`、`auth/*`、`contract/*` 这类分组通配：分组名看着像证据，实际可能指向一个
  已经改名或删掉的用例，而读者无从发现。矩阵里每个 `分组/用例名` 都能在实跑列表里找到，
  没有悬空引用（少数长得像用例名的 `config/apply`、`auth/me`、`configured/collecting`
  其实是 API 路径与状态词）。新增/改名用例时顺手在 `--list` 上比对一次即可维持这条。
