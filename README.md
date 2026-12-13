# 统一工业通信网关（UIC）

## 项目作用

跨平台工业数据采集中间件：南向接协议，中间做建模与调度，北向出标准接口（REST / SSE / MQTT / OPC UA）。设计重心在**可治理**：断网不丢数据、配置改坏能退回、设备坏了能看出为什么坏、一个二进制能拷到 ARM 盒子上跑。

## 功能模块

| 模块 | 说明 |
|---|---|
| 南向采集 | Modbus TCP/RTU/ASCII（TCP/UDP 承载，RTU/ASCII over UDP 为非标准现场形态）、S7、S7-200 PPI、MC、FX 编程口（只读 D）、TOYOPUC Computer Link、FINS/Host Link（含 C-mode）、EtherNet/IP(CIP)、BACnet/IP·MS/TP、OPC UA、ADS、Mewtocol、FATEK FACON（永宏）、KEYENCE KV 上位链路（基恩士）、Megmeet（麦格米特，配置式 Modbus profile）、Delta（台达）、WeCon（维控）、Xinje（信捷）、IEC 101/104、IEC 61850、DNP3、CoAP、KNX、DL/T 645、DL/T 698（只读 GET）、CJ/T 188、RKC / 宇电 / DTSU6606 / DAM3601（Modbus 配置式 profile）、M-Bus、DLMS/COSEM、SL 651、SECS/GEM、MTConnect、SNMP v1/v2c/v3、MQTT 订阅、计算点、虚拟设备 |
| 从站与仿真 | 上述协议大多内置仿真从站/服务端，配套自检 CLI，可脱离硬件验证链路 |
| 北向出口 | REST + SSE、MQTT（Sparkplug B）、OPC UA Server；统一写穿透与质量码 |
| 治理能力 | 断网续传（Outbox/WAL）、配置版本与回滚、审计哈希链、RBAC/Token 鉴权、报警引擎、历史采样、看门狗与熔断、集群 leader 角色闸 |

## 安装启动

```bash
go build -o uic ./cmd/uic
./uic -check -config examples/demo.json     # 只校验配置
./uic -config examples/demo.json            # 虚拟设备演示，无需硬件
curl -s localhost:8080/api/v1/health
```

## 本地调试

主站 + 内置从站在同一进程树内回环，无需真实硬件：

```bash
./uic sim -listen 127.0.0.1:15020 &
./uic -config examples/modbus-loopback.json
curl -s localhost:8081/api/v1/points
```

每个南向协议都带自检 CLI（`mbread` / `mcread` / `finsread` / `enipread` / `bacread` /
`iec104read` / `dnp3read` / `coapread` / `knxread` / `adsread` / `uaread` 等）。详细
命令、地址参数与协议边界见 [docs/00-README.md](docs/00-README.md)。

## 协议支持清单（按协议族 → 子系列）

下表从**协议角度**逐行列出当前项目支持的南向协议，**精确到子系列 / 变体**（同一协议的不同帧型、传输、版本各占一行）。状态：`✅` 完整实现（编解码 + 主站/客户端 + 内置仿真 + 自检 CLI，金帧经厂商手册/一手规范核实）；`⚠️` 部分实现 / 逆向 / 文档核实但未经真机（回环仅证 codec 自洽）；`❌` 明确不做 / 仅骨架。详细帧结构、地址参数与边界见 [docs/00-README.md](docs/00-README.md) 与 [协议目录](docs/02-synthesis/04-protocol-catalog.md) §4。

| 协议族 | 子系列 / 变体 | 角色 | 传输 | 状态 | 实现与边界 |
|---|---|---|---|---|---|
| Modbus | TCP | 主/从 | TCP | ✅ | MBAP，FC1/2/3/4/5/6/15/16，批量 125 寄存器 / 2000 线圈，位写优先 FC22 |
| Modbus | RTU | 主/从 | 串口 | ✅ | RTU 帧 + CRC，3.5 字符帧间隔，从站地址 0 广播 |
| Modbus | ASCII | 主/从 | 串口 | ✅ | LRC，冒号/CRLF 边界，7 位字符 |
| Modbus（配置式 profile） | 台达 / 信捷 / 维控 / 麦格米特 / 安川 | 主 | TCP/串口 | ⚠️ | 复用 Modbus 栈，厂商软元件区 → 四区 + base 翻译；麦格米特/安川需 `labels.areas` 现场地址表、未经真机，不标 ✅ |
| S7comm | S7-200/300/400/1200/1500 | 主 | TCP 102 | ✅ | TPKT/COTP，DB/I/Q/M/C/T 读写 + 位访问，DB STRING 长度头；S7-1200/1500 需 PUT/GET |
| S7Plus | S7-1500 专有 | 主 | TCP | ❌ | 加密与证书、规范未公开 |
| MC | 3E / 4E（二进制）/ 3E ASCII | 主 | TCP 5000 | ✅ | D/W/R/ZR/M/X/Y/B 等软元件，字/位读写与字软元件 bool 的 RMW；4E 带串行号 |
| MC | 1E / 1E-ASCII（A 兼容 1E，FX 以太网） | 主 | TCP | ✅ | `frame=1e`/`1e-ascii`：D/R/TN/CN/X/Y/M/S，单条 64 字，位区按字读写、位写读改写 |
| FINS | FINS/TCP | 主/从 | TCP 9600 | ✅ | 节点号协商，CIO/WR/HR/AR/DM/EM 字/位读写，SID 校验 |
| FINS | FINS/UDP | 主 | UDP | ❌ | 仅实现 TCP 承载 |
| Host Link | C 模式（`RR`/`WR`/`RD`/`WD`，BCD 寻址） | 主/从 | 串口 | ✅ | 欧姆龙 CS/CJ/CP，出厂 9600-7-E-2，FCS 从 `@` 起算 |
| Host Link | FINS 帧（`FA` 信封） | 主 | 串口/TCP | ✅ | 复用 FINS 内存区语义，与 FINS/TCP 共享会话与从站内存表 |
| EtherNet/IP + CIP | 显式报文（TCP 44818） | 主/从 | TCP | ✅ | RegisterSession、符号标签读/写、STRING、位 RMW、多服务合包、LargeForwardOpen 失败降级、结构标签整块读；实验性 `-info`/`-browse`/`.acd`（未经真机，见 §二） |
| EtherNet/IP + CIP | 隐式 I/O（Class 1）/ UDP 广播发现 | 主 | UDP 2222 | ❌ | 另一套实时模型，明确不做 |
| BACnet | BACnet/IP | 主/从 | UDP | ✅ | BVLC/NPDU/APDU，ReadProperty/WriteProperty，对象/属性/实例寻址 |
| BACnet | BACnet MS/TP | 主/从 | 串口/透传 | ✅ | 单主站轮询从站（MAC 128..254）+ 内置从站；多主站令牌环维护不做 |
| BACnet | BACnet/SC | 主/从 | TLS WebSocket | ❌ | 需证书、Hub 角色、节点切换 |
| KNX | KNXnet/IP TUNNELING | 主 | UDP 3671 | ✅ | 组地址读写 + DPT 显式声明；routing / 设备管理 / 安全不做 |
| IEC 60870-5 | 104（平衡式 TCP） | 主/从 | TCP | ✅ | APCI 三帧、STARTDT/TESTFR、总召唤/电能量召唤、五种命令、突发上送、k/w 流控 |
| IEC 60870-5 | 101（FT1.2 非平衡轮询） | 主/从 | 串口/TCP | ✅ | 三种帧型、FCB 去重、ACD、总召唤 + 事件轮询 |
| IEC 61850 | MMS（over TCP 102） | 客户端 | TCP | ✅ | ACSE + MMS 初始化、读/写变量、`getNameList` 浏览；GOOSE/SV/报告/文件/定值组不做 |
| DNP3 | TCP（链路/应用分片） | 主/从 | TCP | ✅ | 总召唤 + 事件轮询 + 非请求响应（Class 1/2/3）、CROB/模拟量直控、IIN 重启/溢出重召 |
| DLMS/COSEM | LN 引用 + HDLC（IEC 62056-46/-53/-62） | 客户端 | 串口/TCP | ✅ | A-XDR 全标签、AARQ/AARE、Get-Request-Normal 逐点读、OBIS+类号+属性号、scaler；SN 引用 / HLS 加密 / Set/Action 不做 |
| M-Bus | EN 13757-2/3（主地址 0..250） | 主 | 串口 | ✅ | 四种帧、REQ_UD2 整表上送、可变/固定数据结构、`q:`/`r:` 寻址；次级地址 / SND_UD 写入不做 |
| DL/T | 645-2007 | 主 | 串口/TCP | ✅ | 数据标识（DI 4 字节）读电量/瞬时量/参变量 + 写参数；FEBF 前导、0x33 偏移 |
| DL/T | 698.45-2017 | 主 | TCP | ✅ | 链路帧 68…16 + HCS/FCS（CRC-16/X-25）、登录 + CONNECT + GET-Request-Normal；A-XDR 表 24 标签解码；只读、NullSecurity、数组需 `[n]` 选元素 |
| CJ/T | 188-2004 / 188-2018 | 主 | 串口/TCP | ✅ | 表号 + 数据标识，水/气/热表；两版本帧结构不同 |
| SL 651 | 37H/38H/3AH 查询-应答 | 主/从 | 串口/TCP | ✅ | 水文测站，131 项引导符全表 + 批量要素段 + 自报帧；ASCII 帧 / M3 多包不做 |
| SECS/GEM | HSMS（over TCP） | 双 | TCP | ✅ | Select 握手、S1F3/S1F11/S2F13~15、Linktest；上层设备模型仅最薄一层 |
| MTConnect | Agent（HTTP/XML） | 客户端 | TCP | ✅ | probe/current/sample 轮询取数 |
| SNMP | v1 / v2c | 主 | UDP | ✅ | OID 批量 GET + 单点 SET；v1 无 per-varbind 异常需逐点重发 |
| SNMP | v3（USM 认证/加密） | 主 | UDP | ✅ | 固定 engineID 跳过发现会卡 `notInTimeWindow`，驱动已处理 |
| MQTT | 3.1.1 订阅（QoS0/1） | 客户端 | TCP/TLS | ✅ | 值取最近一条消息，质量码反映新鲜度；TLS 仅 tcp |
| MQTT | 5.0 | 客户端 | TCP/TLS | ❌ | 仅实现 3.1.1，5.0 属性未做 |
| Sparkplug B | over MQTT | 客户端 | MQTT | ✅ | NBIRTH/NDEATH/DBIRTH/DDATA 生命周期、序列号与重生（北向出口） |
| CoAP | 明文 UDP（GET/PUT/POST） | 客户端/服务端 | UDP | ✅ | Block2 接收、资源发现、Observe 订阅（RFC 7641）；DTLS / Block1 发送不做 |
| OPC UA | Binary（Client + Server） | 客户端/服务端 | TCP | ✅ | SecurityPolicy None / 匿名，批量读、写、订阅推送；证书信任链不做 |
| OPC DA | COM/DCOM | 客户端 | COM/DCOM | ❌ | 仅 Windows、DCOM 运维复杂，需独立桥接进程 |
| ADS / AMS | TwinCAT（端口 851/801） | 客户端 | TCP | ✅ | AMS NetId、符号名变量、Notification 订阅 |
| Mewtocol | 松下（DT/内部继电器） | 主 | 串口/TCP | ✅ | `%` 地址语法、两级响应码 |
| FATEK FACON | FBs 系列 | 主 | 串口/透传 | ✅ | 位区 X/Y/M/S/T/C、字区 D/R/RT/RC 按点/按字，连取 44~47、LRC 含 STX |
| KEYENCE KV | 上位链路（Host Link，ASCII） | 主 | 串口/TCP 8501 | ✅ | 握手 `CR`→`CC`、`RDS`/`WRS`、`ST`/`RS`、错误码 `E0`~`E6`；核心命令手册金帧，扩展命令 codec 自洽 |
| 汇川 | Computer Link（= 三菱 FX-Links） | 主 | 串口 | ✅ | 字设备 WR/WW 读写；位设备 BR/BW 未实现 |
| 汇川 | EasyNet（私有以太网） | 主 | TCP | ⚠️ | 逆向、未经真机，回环仅证 codec 自洽 |
| 信捷 | InternalNet（私有 Modbus 扩展） | 主 | TCP | ⚠️ | 逆向、未经真机；DataCode 27 项表未公开须 `labels.dataCodes` 显式给出 |
| 维控 | WECON 私有（D8126=01h） | 主 | 串口/TCP | ❌ | 仅骨架、缺一手来源，未实现编解码 |
| Toledo | 称重连续输出（ASCII 逗号三段式） | 客户端 | 串口/TCP | ✅ | 只读客户端 + 后台收帧；状态→质量码映射；二进制 TOLEDO 格式给切换指引、SICS 写不做 |
| ABB | RWS（HTTP Digest + HAL JSON） | 客户端 | TCP | ⚠️ | 只读状态四资源，依据官方文档、未经真机、暂不支持写 |
| FOCAS / Euromap 63 | 进程外驱动 SDK（`ext`） | 客户端 | TCP/文件 | ⚠️ | 接入面就绪，vendor codec 由持授权 SDK 合作方在 guest 进程实现；本仓库不内置、不标 ✅ |
| Euromap 77 | OPC UA 伴生规范 | 客户端 | TCP | ✅ | 直接用既有 `opcua` 驱动，无需另写 codec |
| HTTP/REST | REST + SSE（北向出口） | 服务端 | TCP/TLS | ✅ | 统一写穿透与质量码；幂等/分页/限流/鉴权 |
| 计算点 / 虚拟设备 | computed / virtual | 内存 | memory | ✅ | 零依赖表达式引擎与虚拟设备，无外部 I/O |

> **明确不做（非采集语义 / 需专用硬件或授权）**：PROFINET IO、PROFIBUS DP、CC-Link/CC-Link IE、CANopen、HART、LonWorks、DALI、GB/T 28181、OCPP、Matter、LoRaWAN、DDS、Redfish、OPC DA 桥接（见上表）、S7Plus（见上表）、KUKA 专有协议（仅骨架，改用 OPC UA 路径）。详见 [协议目录](docs/02-synthesis/04-protocol-catalog.md) §643。

## 设备品牌与协议支持现状

本仓库**已实现**的南向驱动覆盖下列品牌的**主流协议**（各含编解码 + 主站/客户端 + 内置仿真从站/服务端 + 自检 CLI）；未列出的品牌**暂无专用驱动**，需借通用协议（如 Modbus/TCP 适配）间接接入。

### PLC / 控制器品牌

| Logo | 品牌 | 支持 | 对应驱动 / 协议 |
|---|---|---|---|
| <img src="docs/assets/logos/siemens.svg" alt="西门子" width="64"> | 西门子 Siemens | ✅ | S7comm（S7-300/400/1200/1500）+ S7-200 PPI（串口/串口服务器；I/Q/M/V/SM/S/AI/AQ 读写） |
| <img src="docs/assets/logos/mitsubishi.svg" alt="三菱" width="64"> | 三菱 Mitsubishi | ✅ | MC 协议（3E/4E/ASCII/1E 帧）+ FX 编程口串行（⚠️ 只读 D 寄存器；X/Y/M/S/T/C 位映射与写命令未做） |
| <img src="docs/assets/logos/omron.svg" alt="欧姆龙" width="64"> | 欧姆龙 Omron | ✅ | FINS（TCP/UDP）+ Host Link（串口 FINS 帧）+ Host Link C-mode（RR/RL/RH/RD/RJ/RC/RG 读、WR/WL/WH/WD/WJ/WC 写） |
| <img src="docs/assets/logos/rockwell-automation.svg" alt="罗克韦尔" width="64"> | 罗克韦尔 / Allen-Bradley | ✅ | EtherNet/IP + CIP（符号标签读写、多服务合包、LargeForwardOpen 失败降级、结构标签整块读；⚠️ 设备信息 `-info` / 在线符号树 `-browse` / `.acd` 离线解析 `enip-acd` 为实验性、未经真机，见 `docs/todo.md` §2.4） |
| <img src="docs/assets/logos/beckhoff-logo.svg" alt="倍福" width="64"> | 倍福 Beckhoff | ✅ | ADS / AMS |
| <img src="docs/assets/logos/panasonic.svg" alt="松下" width="64"> | 松下 Panasonic | ✅ | Mewtocol |
| <img src="docs/assets/logos/keyence.png" alt="基恩士" width="64"> | 基恩士 Keyence | ✅ | KV 系列上位链路（Host Link，ASCII，串口 / TCP 8501 透传；握手 `CR`→`CC`、`RDS`/`WRS` 批量、`ST`/`RS` 强制置位复位、错误码 `E0`~`E6`；核心命令经厂商手册逐字节金帧核实，扩展命令 codec 自洽） |
| <img src="docs/assets/logos/delta.svg" alt="台达" width="64"> | 台达 Delta | ✅ | Modbus（DVP/AS/AH，RTU/ASCII/TCP；专用驱动 profile：软元件区映射 + X/Y 八进制） |
| <img src="docs/assets/logos/inovance.svg" alt="汇川" width="64"> | 汇川 Inovance | ✅ | 私有协议：Computer Link（= 三菱 FX-Links，串口；字设备 WR/WW 读写字，帧与金帧算术复算；位设备 BR/BW 未实现）+ EasyNet（私有以太网，⚠️ **逆向、未经真机验证**，回环仅证 codec 自洽） |
| <img src="docs/assets/logos/invt.png" alt="英威腾" width="64"> | 英威腾 INVT | ⚠️ | Modbus（配置式 profile：IVC 系列经 `labels.areas` 把 M/S/X/Y/D 等软元件区映射到 Modbus 四区；无一手地址表，故不内置默认 base） |
| <img src="docs/assets/logos/fuji.svg" alt="富士" width="64"> | 富士 Fuji | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/fatek.svg" alt="永宏" width="64"> | 永宏 FATEK | ✅ | FACON 私有协议（FBs 系列，串口/串口服务器；位区 X/Y/M/S/T/C 按点、字区 D/R/RT/RC/F 按字；连取 44/45/46/47，LRC 含 STX，帧与金帧经厂商手册逐字节核实） |
| <img src="docs/assets/logos/schneider.svg" alt="施耐德" width="64"> | 施耐德 Schneider | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/ge.svg" alt="通用电气" width="64"> | 通用电气 GE | ✅ | SRTP（Series 90 / PACSystems，TCP 18245；%R/%AI/%AQ 字区 + %I/%Q/%M/%T/%S/%G 位/字节区，单次最多 3 个 16 位字）。一手规范为 GE NDA 手册，帧结构依据 CISA ICSNPP-GE-SRTP 解析器与公开论文还原 |
| — | LS 产电 LSis | ✅ | XGT dedicated protocol（XGK/XGI/XGR/XGB，TCP 2004；%P/%M/%L/%K/%F/%T/%C/%D/%N/%R，单块单元素读写） |
| <img src="docs/assets/logos/yokogawa.svg" alt="横河" width="64"> | 横河 Yokogawa | ❌ | 无专用驱动（FA-M3 PC Link 待补一手命令手册后实现） |
| <img src="docs/assets/logos/azbil.svg" alt="山武" width="64"> | 山武 / Azbil | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/rika.svg" alt="理化" width="64"> | 理化 Rika | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/vigor.jpg" alt="丰炜" width="64"> | 丰炜 Facon | ✅ | 私有协议（Vigor VS 系列，串口；codec 字读写 + 位读写 + D.b/R.b 原子位写，帧与金帧经厂商手册逐字节核实） |
| <img src="docs/assets/logos/xinje.png" alt="信捷" width="64"> | 信捷 Xinje | ✅ | Modbus（XC/XD/XL，RTU/ASCII/TCP；专用驱动 profile：系列相关区映射 + X/Y 八进制）+ InternalNet（私有 Modbus 扩展，⚠️ **逆向、未经真机验证**，DataCode 表未公开须显式配置） |
| <img src="docs/assets/logos/wecon.svg" alt="维控" width="64"> | 维控 | ✅ | Modbus（LX 系列，RTU/ASCII/TCP；专用驱动 profile：软元件区基准偏移 + X/Y 八进制）+ 私有 WECON（D8126=01h）⚠️ **仅骨架、缺一手来源，未实现编解码** |
| <img src="docs/assets/logos/megmeet.png" alt="麦格米特" width="64"> | 麦格米特 | ⚠️ | Modbus（配置式 profile，需现场地址表：区名 → Modbus 四区 + base 由 `labels.areas` 显式给出；缺省仅标准四区恒等映射，未标 ✅）。提供 `examples/megmeet-loopback.json` 回环示例（配 `uic sim -protocol modbus`），可无真机演示厂商区翻译 |
| <img src="docs/assets/logos/toyota.svg" alt="丰田" width="64"> | 丰田 Toyota | ❌ | 无专用驱动 |
| — | 捷太格特 / 丰田工机 TOYOPUC | ✅ | Computer Link（TCP；字区 D/R/S/N，位区 M/X/Y/L/K/V/P/T/C；扩展区/多点/中继未做） |
| — | 和利时 HollySys | ❌ | 无专用驱动；LK/LE/LX 全系可经 Modbus TCP 接入，LK500/LX 另可走现有 EtherNet/IP / OPC UA（HolliNet/Hlink 私有未做） |
| — | 中控技术 SUPCON | ❌ | 无专用驱动；GCS 平台可经 Modbus TCP/RTU 或 VxSCADA 的 OPC UA 接入，DNP3 走现有 `dnp3`（UCP 私有未做） |
| — | 南大傲拓 / 傲拓科技 Atekon | ❌ | 无专用驱动；NA400/NA2000 可经 Modbus TCP/RTU 接入，NA2000 的 MQTT 走现有 `mqtt` |
| — | 禾川科技 HCFA | ❌ | 无专用驱动；A/R/M/HCQ 系列可经 Modbus TCP / OPC UA / EtherNet/IP 接入（EtherCAT 运动总线未做） |
| — | 亿维自动化 UniMAT | ❌ | 无专用驱动；UN200 SMART / UN1200 兼容西门子 S7，可经现有 `s7` 驱动直连，亦支持 Modbus TCP/RTU |
| — | 海为 Haiwell | ❌ | 无专用驱动；H/N 系列可经 Modbus TCP/RTU/ASCII 接入（Haiwellbus 私有未做） |
| — | EMERSON 艾默生 | ❌ | 无专用驱动；DeltaV 走 Modbus TCP / EtherNet/IP / OPC UA，EC10/20 走 Modbus RTU 串口，GE 线走 EtherNet/IP（三条技术线不通用） |
| — | 德维森 TECHWAYSON | ❌ | 无专用驱动；V80 原生即 Modbus RTU 从站，可经 `modbus` RTU 接入（无以太网口） |
| — | Koyo 光洋 | ❌ | 无专用驱动；DirectLOGIC DL 系列经 ECOM100 模块走 Modbus TCP/RTU，注意八进制编址（K-Sequence/DirectNET 私有未做） |
| — | Hitachi 日立 | ❌ | 无专用驱动；EHV 具 Modbus 网关，可经 Modbus TCP/RTU 接入（上位链路协议需真机帧） |
| — | IDEC 和泉 | ❌ | 无专用驱动；FC6A Plus 的 EtherNet/IP / Modbus / BACnet / MQTT 均可由现成 `enip`/`modbus`/`bacnet`/`mqtt` 驱动接入 |

> 说明：`✅` 表示本仓库有该品牌的**专用协议驱动**（非仅 Modbus 兜底）。`❌` 表示暂无专用驱动；标注「可经 Modbus 通用接入」的品牌，其设备通常暴露 Modbus 寄存器映射，可由现有 Modbus 主站读取，但无品牌私有协议语义。
>
> 台达走其原生 Modbus，但仍由专用驱动 profile 接入（软元件区映射、X/Y 八进制、出厂 7E1 默认），并非仅靠通用 Modbus 兜底。
>
> 维控走其原生 Modbus（软元件散布到高位段，驱动按基准偏移翻译）；信捷 Modbus 映射路径按系列（XC / XD-XL）选表。
>
> 麦格米特走其原生 Modbus，但本仓库没有经确认的软元件地址表，因此只提供**配置式 profile**：厂商区名 → Modbus 四区 + base 由设备 `labels.areas` 显式给出，缺省仅保留四个标准 Modbus 区（holding/input/coil/discrete）的恒等映射。未配置的厂商区名会在 `Open` 期明确报错，不猜测、不标 ✅。
>
> **⚠️ 逆向档（不可当「已验证」）**：汇川 EasyNet 与信捷 InternalNet 的帧格式缺一手手册逐字节核实，是按二手来源逆向实现；二者**未经真机验证**，回环仅证 codec 契约自洽。信捷 InternalNet 的 DataCode 27 项表未公开，驱动要求经 `labels.dataCodes` 或十六进制 area 显式给出，绝不猜测。维控私有 WECON 协议（D8126=01h）缺一手来源，仅出骨架、待厂商文档。
>
> **上表末 11 个品牌（和利时 / 中控 / 傲拓 / 禾川 / 亿维 / 海为 / EMERSON / 德维森 / Koyo / Hitachi / IDEC）为 2026-12-11 协议调研结论**：本仓库均无专用驱动，但设备普遍暴露标准协议，可由现有通用驱动（`modbus` / `enip` / `opcua` / `s7` / `bacnet` / `mqtt`）读取；无品牌私有语义、未经真机验证，故统一标 ❌。各品牌协议族、易混淆点与接入优先级见 [`docs/todo.md` §3](docs/todo.md)。
>
> Logo 来自各品牌公开资料，仅用于标识品牌，权利归各自所有者。

### 机器人 / 机床 / 运动控制品牌

| Logo | 品牌 / 设备 | 支持 | 说明 |
|---|---|---|---|
| <img src="docs/assets/logos/abb.svg" alt="ABB" width="64"> | ABB | ⚠️ | RWS 只读状态核心（`abb-rws`：控制器状态/速度倍率/操作模式/RAPID 执行状态）；依据官方文档，HTTP 回环自洽，**未经真机验证**，暂不支持写。提供**虚拟控制器** `uic sim -protocol abb-rws` + `examples/abb-rws-loopback.json` + 自检 `uic abbread`，可无真机回环自检 |
| <img src="docs/assets/logos/kuka.svg" alt="KUKA" width="64"> | 库卡 KUKA | ⚠️ | **仅骨架、缺一手帧规范、未实现编解码**；缺一手来源，请改用 KUKA 的 OPC UA 路径或提供所选变体规范 |
| <img src="docs/assets/logos/fanuc.svg" alt="FANUC" width="64"> | 发那科 FANUC | ⚠️ | **FOCAS 经进程外驱动 SDK 接入**（`ext` 通道，ADR-0014）：vendor codec（`Fwlib32.dll` 封装）由持授权 SDK 的合作方在 guest 进程实现，本仓库不内置 FOCAS codec（Windows DLL / 需授权 / 零 CGO）；接入面已就绪、**未经真机、不标 ✅** |
| <img src="docs/assets/logos/yaskawa.svg" alt="安川" width="64"> | 安川 Yaskawa | ⚠️ | MEMOBUS **配置式 profile**（承载为标准 Modbus，RTU/ASCII/TCP；厂商寄存器 → Modbus 四区 + base 由设备 `labels.areas` 现场给出）；⚠️ 无经确认的地址表、**未经真机验证、不标 ✅**；未配置厂商区名时可用标准 Modbus 区直连。提供 `examples/yaskawa-loopback.json` 回环示例（配 `uic sim -protocol modbus`），可无真机演示厂商区翻译 |
| <img src="docs/assets/logos/ur.svg" alt="Universal Robots" width="64"> | 优傲 Universal Robots | ❌ | 无驱动（原为竞品工具项，本仓库未做） |
| <img src="docs/assets/logos/hyundai.svg" alt="现代" width="64"> | 现代 Hyundai | ❌ | 无驱动 |
| — | 海德汉 Heidenhain | ❌ | 无 LSV2 驱动（**暂缓**：非范围问题，但仓库唯一参考 PA-19 中 LSV2 即桩实现，无一手规范/样本可逐字节核对） |
| — | 注塑机 Euromap | ⚠️ | **Euromap 63 经进程外驱动 SDK 接入**（文件处理器由合作方在 guest 进程实现，ADR-0014）；**Euromap 77 = OPC UA 伴生规范**，直接用既有 `opcua` 驱动、无需另写 codec；本仓库不内置 63 codec、不标 ✅ |

> 机器人四大家族（ABB/KUKA/FANUC/安川）与机床、注塑机专用协议本仓库**尚未完整实现**；ABB RWS 已接入只读状态核心（未经真机验证、暂不支持写），安川 MEMOBUS 走配置式 Modbus profile（承载为标准 Modbus，寄存器映射由 `labels.areas` 现场给出、未经真机验证、不标 ✅），KUKA 仅骨架；其余可走通用协议（Modbus/TCP）或后续按驱动 SDK 扩展。
>
> **范围边界**：PROFINET IO、PROFIBUS、CANopen、CC-Link、DALI、LonWorks、DDS、EtherCAT、HART、GB/T 28181、Matter、LoRaWAN、OCPP、Redfish 属**「明确不做」**——它们需专用硬件 / 厂商授权 / 非工业场景，不在本仓库南向表内直接实现。详见 `docs/02-synthesis/04-protocol-catalog.md` §643。
>
> **FOCAS / Euromap（2026-12-08 范围修订，ADR-0014）**：由「明确不做」改为**「经进程外驱动 SDK 接入」**——`protocol=focas|euromap` 走 `ext` 通道，**vendor codec 由持授权 SDK 的合作方在 guest 进程实现**（FOCAS 的 Windows DLL 封装、Euromap 63 的文件处理器），本仓库只提供接入面。写法见 `docs/03-product/09-vendor-driver-guest.md`。

## 文档

- **[docs/00-README.md](docs/00-README.md)** — 总索引：阅读路径、38 个参考方案总览、结论速查、代码地图、接口速查、实现边界
- `docs/01-project-analysis/` — 38 份逐方案六章分析（PA-01 … PA-38）
- `docs/02-synthesis/` — 能力矩阵 / 架构原型 / 缺口分析 / 协议目录
- `docs/03-product/` — PRD / 架构 / 领域模型 / 驱动 SDK / 北向 API / NFR / 路线图
- `docs/04-decisions/` — ADR（语言选型、历史库选型）

## 开发

```bash
go build ./... && go vet ./... && gofmt -l internal cmd
go test -race -count=1 ./...
```

零第三方依赖、零 CGO，仅标准库。构建 / 发布 / 供应链验收已固化进 `Makefile`（平台无关，CI 入口是 `make check`）：

```bash
make check    # build + vet + gofmt + go test -race
make cover    # 驱动/编解码交叉包覆盖率（-coverpkg 把 sim 回环测试计入，避免逐包 -cover 把驱动低估到个位数）
make load     # 负载测试：1000 点 / 50 设备，报告吞吐/常驻内存/协程（ADR C4/C5）
make release  # 交叉编译 linux/amd64·arm64·windows/amd64 单二进制到 dist/
make sbom     # 从产物内嵌 buildinfo 生成 CycloneDX SBOM（零第三方工具）
make release-sign    # 为 dist/ 产物生成 release-manifest.json 并 ed25519 签名（需 UIC_RELEASE_KEY_HEX）
make release-verify  # 验签 + 逐产物 sha256/大小校验（需 UIC_RELEASE_PUBKEY_HEX）
```

发布签名私钥只经环境变量注入，绝不落盘/入仓：`UIC_RELEASE_KEY_HEX`（签名侧）、`UIC_RELEASE_PUBKEY_HEX`（校验侧）。等价 CLI：

```bash
uic release sign   -dir dist -version 1.5.0 -commit <sha> -privkey <hex>
uic release verify -dir dist -pubkey <hex> [-allow-unsigned] [-strict]
```

## 许可

待定（`docs/04-decisions/` 补充）。
