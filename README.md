# 统一工业通信网关（UIC）

## 项目作用

跨平台工业数据采集中间件：南向接协议，中间做建模与调度，北向出标准接口（REST / SSE / MQTT / OPC UA）。设计重心在**可治理**：断网不丢数据、配置改坏能退回、设备坏了能看出为什么坏、一个二进制能拷到 ARM 盒子上跑。

## 功能模块

| 模块 | 说明 |
|---|---|
| 南向采集 | Modbus TCP/RTU/ASCII、S7、MC、FINS/Host Link、EtherNet/IP(CIP)、BACnet/IP·MS/TP、OPC UA、ADS、Mewtocol、FATEK FACON（永宏）、KEYENCE KV 上位链路（基恩士）、Megmeet（麦格米特，配置式 Modbus profile）、Delta（台达）、WeCon（维控）、Xinje（信捷）、IEC 101/104、IEC 61850、DNP3、CoAP、KNX、DL/T 645、CJ/T 188、M-Bus、DLMS/COSEM、SL 651、SECS/GEM、MTConnect、SNMP v1/v2c/v3、MQTT 订阅、计算点、虚拟设备 |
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

## 设备品牌与协议支持现状

本仓库**已实现**的南向驱动覆盖下列品牌的**主流协议**（各含编解码 + 主站/客户端 + 内置仿真从站/服务端 + 自检 CLI）；未列出的品牌**暂无专用驱动**，需借通用协议（如 Modbus/TCP 适配）间接接入。

### PLC / 控制器品牌

| Logo | 品牌 | 支持 | 对应驱动 / 协议 |
|---|---|---|---|
| <img src="docs/assets/logos/siemens.svg" alt="西门子" width="32"> | 西门子 Siemens | ✅ | S7comm（S7-200/300/400/1200/1500） |
| <img src="docs/assets/logos/mitsubishi.svg" alt="三菱" width="32"> | 三菱 Mitsubishi | ✅ | MC 协议（1E/3E/4E 帧，含 FX 系列） |
| <img src="docs/assets/logos/omron.svg" alt="欧姆龙" width="32"> | 欧姆龙 Omron | ✅ | FINS（TCP/UDP）+ Host Link（串口 FINS 帧） |
| <img src="docs/assets/logos/rockwell-automation.svg" alt="罗克韦尔" width="32"> | 罗克韦尔 / Allen-Bradley | ✅ | EtherNet/IP + CIP |
| <img src="docs/assets/logos/beckhoff-logo.svg" alt="倍福" width="32"> | 倍福 Beckhoff | ✅ | ADS / AMS |
| <img src="docs/assets/logos/panasonic.svg" alt="松下" width="32"> | 松下 Panasonic | ✅ | Mewtocol |
| <img src="docs/assets/logos/keyence.png" alt="基恩士" width="32"> | 基恩士 Keyence | ✅ | KV 系列上位链路（Host Link，ASCII，串口 / TCP 8501 透传；握手 `CR`→`CC`、`RDS`/`WRS` 批量、`ST`/`RS` 强制置位复位、错误码 `E0`~`E6`；核心命令经厂商手册逐字节金帧核实，扩展命令 codec 自洽） |
| <img src="docs/assets/logos/delta.svg" alt="台达" width="32"> | 台达 Delta | ✅ | Modbus（DVP/AS/AH，RTU/ASCII/TCP；专用驱动 profile：软元件区映射 + X/Y 八进制） |
| <img src="docs/assets/logos/inovance.svg" alt="汇川" width="32"> | 汇川 Inovance | ✅ | 私有协议：Computer Link（= 三菱 FX-Links，串口；字设备 WR/WW 读写字，帧与金帧算术复算；位设备 BR/BW 未实现）+ EasyNet（私有以太网，⚠️ **逆向、未经真机验证**，回环仅证 codec 自洽） |
| <img src="docs/assets/logos/invt.png" alt="英威腾" width="32"> | 英威腾 INVT | ❌ | 无专用驱动（可经 Modbus 通用接入） |
| <img src="docs/assets/logos/fuji.svg" alt="富士" width="32"> | 富士 Fuji | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/fatek.svg" alt="永宏" width="32"> | 永宏 FATEK | ✅ | FACON 私有协议（FBs 系列，串口/串口服务器；位区 X/Y/M/S/T/C 按点、字区 D/R/RT/RC/F 按字；连取 44/45/46/47，LRC 含 STX，帧与金帧经厂商手册逐字节核实） |
| <img src="docs/assets/logos/schneider.svg" alt="施耐德" width="32"> | 施耐德 Schneider | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/ge.svg" alt="通用电气" width="32"> | 通用电气 GE | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/yokogawa.svg" alt="横河" width="32"> | 横河 Yokogawa | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/azbil.svg" alt="山武" width="32"> | 山武 / Azbil | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/rika.svg" alt="理化" width="32"> | 理化 Rika | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/vigor.jpg" alt="丰炜" width="32"> | 丰炜 Facon | ✅ | 私有协议（Vigor VS 系列，串口；codec 字读写 + 位读写 + D.b/R.b 原子位写，帧与金帧经厂商手册逐字节核实） |
| <img src="docs/assets/logos/xinje.png" alt="信捷" width="32"> | 信捷 Xinje | ✅ | Modbus（XC/XD/XL，RTU/ASCII/TCP；专用驱动 profile：系列相关区映射 + X/Y 八进制）+ InternalNet（私有 Modbus 扩展，⚠️ **逆向、未经真机验证**，DataCode 表未公开须显式配置） |
| <img src="docs/assets/logos/wecon.svg" alt="维控" width="32"> | 维控 | ✅ | Modbus（LX 系列，RTU/ASCII/TCP；专用驱动 profile：软元件区基准偏移 + X/Y 八进制）+ 私有 WECON（D8126=01h）⚠️ **仅骨架、缺一手来源，未实现编解码** |
| <img src="docs/assets/logos/megmeet.png" alt="麦格米特" width="32"> | 麦格米特 | ⚠️ | Modbus（配置式 profile，需现场地址表：区名 → Modbus 四区 + base 由 `labels.areas` 显式给出；缺省仅标准四区恒等映射，未标 ✅） |
| <img src="docs/assets/logos/toyota.svg" alt="丰田" width="32"> | 丰田 Toyota | ❌ | 无专用驱动 |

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
> Logo 来自各品牌公开资料，仅用于标识品牌，权利归各自所有者。

### 机器人 / 机床 / 运动控制品牌

| Logo | 品牌 / 设备 | 支持 | 说明 |
|---|---|---|---|
| <img src="docs/assets/logos/abb.svg" alt="ABB" width="32"> | ABB | ⚠️ | RWS 只读状态核心（`abb-rws`：控制器状态/速度倍率/操作模式/RAPID 执行状态）；依据官方文档，HTTP 回环自洽，**未经真机验证**，暂不支持写 |
| <img src="docs/assets/logos/kuka.svg" alt="KUKA" width="32"> | 库卡 KUKA | ⚠️ | **仅骨架、缺一手帧规范、未实现编解码**；缺一手来源，请改用 KUKA 的 OPC UA 路径或提供所选变体规范 |
| <img src="docs/assets/logos/fanuc.svg" alt="FANUC" width="32"> | 发那科 FANUC | ❌ | 无 FOCAS 驱动 |
| <img src="docs/assets/logos/yaskawa.svg" alt="安川" width="32"> | 安川 Yaskawa | ❌ | 无 MEMOBUS 驱动（可经 Modbus 通用接入） |
| <img src="docs/assets/logos/ur.svg" alt="Universal Robots" width="32"> | 优傲 Universal Robots | ❌ | 无驱动（原为竞品工具项，本仓库未做） |
| <img src="docs/assets/logos/hyundai.svg" alt="现代" width="32"> | 现代 Hyundai | ❌ | 无驱动 |
| — | 海德汉 Heidenhain | ❌ | 无 LSV2 驱动 |
| — | 注塑机 Euromap | ❌ | 无 Euromap 63 驱动 |

> 机器人四大家族（ABB/KUKA/FANUC/安川）与机床、注塑机专用协议本仓库**尚未完整实现**；ABB RWS 已接入只读状态核心（未经真机验证、暂不支持写），其余可走通用协议（Modbus/TCP）或后续按驱动 SDK 扩展。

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

## 目录

| 路径 | 内容 |
|---|---|
| `cmd/uic/` | 单入口：`run` / `sim`（Modbus / S7 / OPC UA / MQTT / MC / FINS / Host Link / KNX / IEC 61850 / EtherNet-IP / BACnet-IP / BACnet MS/TP / IEC 104 / IEC 101 / Mewtocol / FACON / KEYENCE KV / DNP3 / CoAP / 645 / 188 / M-Bus / SNMP / ADS / SECS / MTConnect / DLMS / SL 651 / Toledo）/ `mbread` / `mcread` / `finsread` / `hostlinkread` / `enipread` / `bacread` / `mstpread` / `iec104read` / `iec101read` / `mewtocolread` / `faconread` / `keyenceread` / `deltaread` / `inovancelinkread` / `vigorread` / `ineasyread` / `xininternalnetread` / `dnp3read` / `coapread` / `knxread` / `iec61850read` / `dlt645read` / `cjt188read` / `mbusread` / `snmpread` / `adsread` / `secsread` / `mtconnectread` / `dlmsread` / `sl651read` / `toledoread` / `uaread` / `s7blocks` / `s7upload` / `instantiate` / `import` / `token` / `makepkg` / `upgrade` / `release` / `-check` / `version` |
| `internal/model` | 通道 / 设备 / 点位 / 地址 / 采样 / 质量码 |
| `internal/driver` | 驱动契约（Codec / Transport / Driver）、错误分类、注册表、只读 `Lookup` 注入 |
| `internal/calc` | 零依赖表达式引擎（编译期类型检查、短路求值、引用 `device:point`） |
| `internal/codec/mc` | 三菱 MC 3E 纯函数编解码（帧头、设备码表、位打包、结束码、24 位设备号） |
| `internal/driver/mc` | MC 3E 主站驱动（字/位读写、字软元件 bool 的 RMW、字序归一化、结束码分类） |
| `internal/sim/mc` | MC 3E 内置从站（内存字/位表、按区读写、越界/未知设备结束码） |
| `internal/codec/fins` | 欧姆龙 FINS 纯函数编解码（FINS/TCP 封装、节点协商、内存区码表、字/位读写、结束码） |
| `internal/driver/fins` | FINS/TCP 主站驱动（节点号协商、字/位读写、RMW 位写、低字在前字序、结束码分类、SID 校验） |
| `internal/sim/fins` | FINS/TCP 内置从站（节点分配、字内存表同时承载字/位视图、结束码） |
| `internal/driver/finscore` | 与 FINS/TCP 共享的主站会话（区拆分、字/位读、按 `Limits` 切块、结束码分类；Host Link 通过它复用，不复制） |
| `internal/sim/finsmem` | 与 FINS/TCP 共享的从站内存表（字视图 + 位视图、EM bank、`Respond`） |
| `internal/codec/hostlink` | Host Link（上位链接 FINS）纯函数编解码（ASCII 信封 `FA` / FCS 异或含 `@` / 收发两条布局 / 单元号十进制 / 单次上限 269·267 / 结束码分层 / 流式收帧） |
| `internal/driver/hostlink` | Host Link 主站驱动（`FromFINS` 套信封、单元号·等待时间·ICF 收校验、结束码分层、串口 7-E-2 缺省、超时排查顺序、不自动重试） |
| `internal/sim/hostlink` | Host Link 内置从站（逐字节扫帧、`*`+CR 定界、单元号过滤沉默、FCS 错 0x13 / 格式错 0x14 / 头码错 0x16） |
| `internal/codec/enip` | EtherNet/IP 纯函数编解码（封装头 / CPF / SendRRData / CIP 请求应答 / 符号路径 / Read/Write Tag / Forward Open·Forward Close / SendUnitData / Read·Write Tag Fragmented / 多服务合包 / 类型表） |
| `internal/driver/enip` | CIP 显式报文主站（标签读写、数组 offset、STRING、bytes 两阶段读、位 RMW、多服务合包与自动退回） |
| `internal/sim/enip` | EtherNet/IP 内置从站（RegisterSession / Read/Write Tag / Forward Open·Close / SendUnitData / Read·Write Tag Fragmented / 多服务合包 / 默认标签表） |
| `internal/codec/bacnet` | BACnet/IP 与 MS/TP 共享纯函数编解码（BVLC / NPDU / APDU / 标签 / 对象属性名表 / Read-WriteProperty；MS/TP 分帧与双 CRC） |
| `internal/driver/bacnet` | BACnet/IP 主站（对象属性读写、UDP invoke ID 配对、按对象语义选写标签、错误类映射） |
| `internal/sim/bacnet` | BACnet/IP 内置从站（对象表 / 属性读写 / 数组下标 / 写权限 / 类型收敛） |
| `internal/driver/bacnetmstp` | BACnet MS/TP 主站（单主站轮询从站、滚动字节扫描切帧、被动配合令牌环与 PollForMaster 现场探测、`presilence` 静默、串口/串口服务器 TCP 双承载） |
| `internal/sim/bacnetmstp` | BACnet MS/TP 内置从站（MAC 128 / 镜像 sim/bacnet 对象表 / 属性读写与数组下标 / 写权限与类型收敛 / 每秒自增 / 垃圾帧重扫） |
| `internal/codec/iec60870` | IEC 60870-5 共享应用层（ASDU 头与元素 / 剖面 `Profile` / `HasIOA` / CP56Time2a / 品质位 / 请求构造 / 点位语义：对象类别、值转换、命令构造 / 类型与原因名表） |
| `internal/codec/iec104` | IEC 60870-5-104 纯函数编解码（APCI 三种帧型、序号与 k/w）+ 对共享应用层的别名转发 |
| `internal/driver/iec104` | IEC 104 主站（STARTDT 建链、站总召唤、电能量召唤、按点位 ID 的最新值表、五种命令、否定确认分类、旁路表） |
| `internal/sim/iec104` | IEC 104 内置从站（对象表 / STARTDT 门控 / 召唤快照 / 命令三段式 / 突发上送） |
| `internal/codec/iec101` | IEC 60870-5-101 纯函数帧层（FT1.2 固定帧 / 可变帧 / 单字节帧、控制域 FCB/FCV/ACD/DFC、校验和、流式收帧 `Reader`） |
| `internal/driver/iec101` | IEC 101 非平衡轮询主站（复位链路、第 1/2 级轮询、站总召唤 + 电能量召唤、FCB 原帧重传、命令两段确认、双承载、旁路表） |
| `internal/sim/iec101` | IEC 101 内置从站（FT1.2 over TCP 透传、FCB 去重、ACD、两级队列、召唤快照与终止、命令两段确认） |
| `internal/codec/dnp3` | DNP3 纯函数编解码（链路帧与 CRC / 流式收帧 / 传输分片重组 / 应用层请求响应 / 对象解析（含组 21/23 冻结计数器）/ 请求头 / CROB 与组 41 构造（组 41 对象 = 值 + 1 字节 CommandStatus，宽度 5/3/5/9）） |
| `internal/driver/dnp3` | DNP3 主站（复位链路 + TEST_LINK、类 0/1/2/3 轮询、未请求响应、应用层确认、CROB 与模拟量直接控制、回显状态校验、旁路表） |
| `internal/sim/dnp3` | DNP3 内置从站（链路 ACK / 类 0 静态快照 / 三类事件队列与 inflight / 冻结计数器组 21/23 / CROB 与组 41 直接控制回显（含 CommandStatus，未知索引回 not-supported）） |
| `internal/codec/coap` | CoAP 纯函数编解码（4 字节头 / 选项 delta-len 扩展 / uint 与 Block 编解码 / URI 拆分 / link-format 解析 / Observe 新鲜度判定） |
| `internal/codec/textval` | 文本/JSON 标量 → 平台值（MQTT 与 CoAP 共用的类型规则；selector 取字段） |
| `internal/driver/coap` | CoAP 主站（GET/PUT/POST、Block2 续读与降级、分离响应、指数重传、资源发现、坏包跳过、Observe 订阅与退回 GET） |
| `internal/sim/coap` | CoAP 内置服务端（CON/NON / MID 去重 / Block2 / 分离响应 / RST / link-format 发现 / Observe 推送） |
| `internal/codec/knx` | KNXnet/IP 纯函数编解码（组地址 4/4/8 与物理地址 4/4/8 / DPT 切片表与编解码 / cEMI `L_Data.req/ind/con` / 信封与全部服务报文 / HPAI） |
| `internal/driver/knx` | KNXnet/IP 隧道主站（建隧道/心跳/断链重建、8 位序号与重传、组地址读写、`L_Data.con` 短窗口确认、源地址三级优先） |
| `internal/sim/knx` | KNXnet/IP 内置网关（隧道分配与回收、序号严格校验与 8 位回绕、组地址对象表、`L_Data.con`、四种故障注入） |
| `internal/codec/iec61850` | IEC 61850 纯函数编解码（TPKT / COTP / 会话 LI 与 SPDU / 表示层 CP-CPA-CP-Type / ACSE AARQ-AARE / MMS Initiate 与 Read/Write/getNameList / 数据值与访问结果 / 对象引用与 FC） |
| `internal/driver/iec61850` | IEC 61850（MMS）主站（五段关联握手、invokeID 严格配对、读写变量、对象引用 FC 补全、单项数据访问错误分类、`Browse` 分页枚举） |
| `internal/sim/iec61850` | IEC 61850 内置 IED（变量树 / 关联可拒 / 读写 / getNameList 分页 / 有序释放 / 读超时注入） |
| `internal/codec/dlt645` | 645-2007 纯函数编解码（帧/校验和 / 数据标识 DI 表 / 压缩 BCD 与小数位 / 时间与地址 / 收帧扫描 / 后续帧序号） |
| `internal/driver/dlt645` | 645 主站（RS-485 与串口服务器双承载、总线锁、逐点读 + 后续帧、写权限四道闸门、错误分类） |
| `internal/sim/dlt645` | 645 内置从站（按标准宽度回数据 / 地址过滤 / 后续帧拆分 / 写权限与密码 / 广播校时静默生效 / 拉合闸） |
| `internal/codec/cjt188` | 188-2004 纯函数编解码（单 `68` / 7 字节 BCD 地址 / 无 `0x33` / 2 字节 DI / 按表类型分派的字段 schema / 单位代号 / 7 字节时间 / 收帧扫描） |
| `internal/driver/cjt188` | 188 主站（RS-485 与串口服务器双承载、总线锁、按 DI 缓存字段、阀门/写地址两道闸门、错误分类） |
| `internal/sim/cjt188` | 188 内置从站（水/热两套 901F / D120..D12B / 读地址 / 阀门写 / 写地址 / 地址过滤） |
| `internal/codec/mbus` | M-Bus 纯函数编解码（`E5` 单字符 / 短帧 / 长帧 / 控制帧四类分帧、`C+A+CI+DATA` 模 256 校验、双 `L` 一致性与整帧长 `L+6`、显式拒绝 `FDh` 次级地址；DIF/DIFE 与 VIF/VIFE 记录解析、整数/BCD/REAL/变长 LVAR、Type G/F/I 日期时间与无效位、固定数据结构、统一 VIF 表与幂次换算、`q:`/`r:` 反查与记录编码） |
| `internal/driver/mbus` | M-Bus 主站（SND_NKE 初始化、REQ_UD2 整表上送、FCB 跨轮翻转与同轮重放、失败后 NKE 复位再试、后续报文跟随上限、状态字降质量、`q:` 物理量寻址 + `r:` 逃生口、坏帧计数区分「无字节」与「有字节不成帧」；自检 `Table`） |
| `internal/sim/mbus` | M-Bus 内置表计（虚拟热表 8 条记录 / FCB 重放不改访问号 / 访问号自增 / 地址过滤静默 / 校时与坏校验注入 / 静默模式 / 状态位与后续报文标志 / 值可变） |
| `internal/codec/snmp` | SNMP v1/v2c/v3 纯函数编解码（BER TLV / 整数最短补码 / OID base-128 / 7 类 PDU / varbind / 异常标记 / error-status 分类；v3 另有 USM 安全参数、`BuildV3`/`ParseV3`、HMAC 摘要、DES/AES CBC-CFB 加解密、口令本地化、Report 分类、时间窗口判定） |
| `internal/driver/snmp` | SNMP 主站（v1/v2c 批量 GET / v1 `noSuchName` 退化 / 单 OID SET / 类型映射与回显校验 / request-id 配对；v3 引擎发现、时间同步、密钥派生与缓存、Report 驱动的自愈重试；自检 `GetRaw`、`Walk`） |
| `internal/sim/snmp` | SNMP 内置代理（system 组 + 两块网卡 / GET、GETNEXT、GETBULK、SET / community 静默丢弃 / v1 与 v2c 差异 / SET 原子性；v3 真做 HMAC 验签与解密、6 类 Report、引擎身份可切换、故障注入） |
| `internal/codec/ads` | ADS/AMS 纯函数编解码（6 字节 AMS/TCP 头 / 32 字节 AMS 头 / 7 类命令 / 两层长度一致性 / NetId 解析 / 错误码分类） |
| `internal/driver/ads` | ADS/AMS 主站（符号名→句柄→值 / 句柄缓存与失效重解析 / 逐点事务 / 类型范围检查 / AMS 与 ADS 错误分类 / 自检 `DeviceInfo`、`DeviceState`、`WriteControl`） |
| `internal/sim/ads` | ADS/AMS 内置服务端（默认变量表 / 按名分配句柄 / 只读标记 / 宽度校验 / 状态控制 / 句柄失效模拟） |
| `internal/codec/dlms` | DLMS/COSEM 纯函数编解码（HDLC 类型 3 帧按长度字段定界、HCS/FCS 两段 CRC-16/X-25、1/2/4 字节 7 位地址域、LLC 头请求/应答区分、I/RR/RNR/U 帧控制域；A-XDR 全标签编解码含 `date_time` 12 字节布局与时区偏差；AARQ/AARE 的 BER 逐段解析、xDLMS-Initiate 协商、`Get-Request-Normal`/`Get-Response`（normal/datablock/list 三分支）、`data-access-result` 2 字节形态；OBIS 六段解析与 `SplitRef` 地址切分、内置常见对象表、COSEM 类号/单位枚举、`ApplyScaler` 单次乘除） |
| `internal/driver/dlms` | DLMS/COSEM 主站（LN 引用 + 无安全 + HDLC；SNRM→AARQ→GET→DISC 四步建链与断链、I 帧序号维护、`<OBIS>[:class[:attr]]` 地址推导（查不到报 `ErrAddress` 不猜）、scaler 自动应用与进程内缓存、`data-access-result` 分类到 `ErrAddress`、坏帧归 `ErrProtocol` 并提示查波特率、链路错误缓存避免逐点等超时；自检 `Scan`、`Association`） |
| `internal/sim/dlms` | DLMS 内置电表（三相表 40+ 项：电能/费率/瞬时量/表号/固件/厂商/时钟，值带 scaler_unit；SNRM/DISC 应答、AARQ 接受或拒绝、Get-Request 分派、未建关联读回 `read-write-denied`、对象未定义与类号不一致两种结果码、静默/坏校验/拒绝关联三种故障注入） |
| `internal/codec/sl651` | SL 651 纯函数编解码（按长度字段分帧而非扫 `7E` / 长度字段语义与 `17+长度` / CRC-16/MODBUS 变体不取反且高位在前 / 上下行地址字段反序 / 附录 C 131 项引导符全表 / 引导符类固定宽度与固定定义字节 / 数据定义字节 `(字节数<<3)|小数位` / 批量要素 `Slot` 段宽与 `DRP[11]` 段寻址 / DRP·DRZ·ZT 按 HEX 解并填缺测而非 9999 / 均匀时段报 31H 与小时报 34H / 查询帧 37H·38H·3AH 构造 / ASCII 帧与 M3 多包显式拒绝） |
| `internal/driver/sl651` | SL 651 中心站驱动（一次 37H 取整帧全部要素、应答沿用查询功能码、`<要素>` 与 `<要素>[<段号>]` 地址、`VT` 走 `Report.Voltage` 兜底、缺测降 `quality=bad`、坏帧计数区分「无字节」与「有字节不成帧」、链路错误缓存；自检 `Report`） |
| `internal/sim/sl651` | SL 651 内置遥测站（7 要素覆盖 BCD/HEX/状态字/整组缺测四分支、37H·38H·3AH 分派、自报帧 2F·30·32·34、密码与站号过滤静默、坏校验注入、值可变） |
| `internal/codec/secs` | SECS 纯函数编解码（SEMI E37 HSMS 帧：4 字节长度前缀（含 10 字节头）+ SessionID/PType/SType / 控制消息 / SECS-II 项编解码 / `MaxPayload` 上限 / SxFy 消息体语义） |
| `internal/driver/secs` | HSMS 主站（Select 握手、SystemBytes 配对、按对象分组批量读、S2F15 写常数、Linktest 探活、自检 `Describe`/`RawRead`） |
| `internal/sim/secs` | HSMS 内置设备（SVID/ECID 双编号空间 / Select 门控 / 常数写拒绝未知编号 / 事件与报警推送） |
| `internal/codec/mtconnect` | MTConnect 纯函数编解码（按本地名匹配、忽略命名空间 / Header 序号与 nextSequence 补齐 / Samples、Events、Conditions 三类观测 / 两层与平铺条件写法与按严重度合并 / `/probe` 设备模型 / MTConnectError 文档 / ISO-8859-1、latin-1、windows-1252 与 UTF-8 BOM 字符集） |
| `internal/driver/mtconnect` | MTConnect 主站（一条 `/current` 覆盖全设备、单点问题只降该点质量、`/probe` 失败退回 `/current`、多设备按 uuid/name 选择、基址子路径与 gzip、只读边界；自检 `ProbeDevices`、`Current`、`Sample`） |
| `internal/sim/mtconnect` | MTConnect 内置 Agent（三轴加工中心 / `/probe`、`/current`、`/sample` 序号窗口 / 两层条件渲染 / `toolOffset` 初始 UNAVAILABLE / gzip 与子路径 / 七类故障注入） |
| `internal/driver/abb` | ABB RWS 只读状态驱动（⚠️ **依据官方文档、未经真机验证**：HTTP Digest（MD5/qop=auth，`ABBCX` cookie 回放）、`?json=1` 的 HAL JSON 取 `_embedded._state[0]`、封闭资源表仅覆盖 `rw/panel/ctrlstate`/`speedratio`/`opmode`/`rw/rapid/execution`、按资源去重、单点问题不升级链路错误、写显式 unsupported） |
| `internal/driver/kuka` | 库卡 KUKA 机器人控制器**骨架**（⚠️ 缺一手帧规范、未实现编解码：`Meta` 声明主站/tcp/symbol，`Open` 一律 `ErrUnsupported`，引导改用 KUKA 的 OPC UA 路径；不伪造金帧、不标 ✅；ADR-0012） |
| `internal/codec/mewtocol` | Mewtocol 纯函数编解码（ASCII 帧 / BCC 含 `%` / 站号十进制 / 接点编号「十进制字 + 十六进制位」/ RD/WD/RCC/WCC/RCS/RCP/WCS/WCP/RS/WS/RK/WK 组帧 / 字内低字节在前 / 错误码四类 / 流式收帧） |
| `internal/driver/mewtocol` | Mewtocol 主站（区拆分与 24 字切分、T/C 按点读 RCS/RCP、布尔量 WCS 单点写、字区布尔量拒绝、站号与回显校验、串口/TCP 双承载） |
| `internal/sim/mewtocol` | Mewtocol 内置从站（站位图 / 两套接点编号 / RCC 按字与 RCS/RCP 按点 / WCS/WCP / 错误码 / 站号过滤） |
| `internal/codec/facon` | 永宏 FATEK FACON 纯函数编解码（STX/ETX 定界 / LRC 从 STX 起逐字节累加 mod 256 / 站号两位十六进制 / 计数在地址之前 / 位区 5 字符点地址、字区 6 字符字地址 / 44·45 位读写、46·47 字读写、40 状态、41 RUN/STOP / 字高字节在前 / 错误码 / 流式收帧） |
| `internal/driver/facon` | FACON 主站（位区按点 44/45、字区按字 46/47、跨区拆分与 64 字切分、字区 bool 读整字取位并拒绝写、站号与命令回显校验、串口/TCP 双承载） |
| `internal/sim/facon` | FACON 内置从站（位区点表 + 字区字号表、W 前缀把 16 接点打包成字、44/45/46/47/40/41、站号过滤、LRC 校验） |
| `internal/codec/keyence` | 基恩士 KV 上位链路纯函数编解码（ASCII、`CR` 命令 / `CR LF` 应答定界、`CR`/`CQ` 握手、`RDS`/`WRS`/`ST`/`RS` 命令族、27 区软元件表、`.U/.S/.H/.D/.L/位` 定宽格式、`E0`~`E6` 错误码、流式收帧；核心命令手册金帧、扩展命令 codec 自洽） |
| `internal/driver/keyence` | KV 上位链路主站（16 位读 `.H`、32 位读 `.D`、64 位读 2×`.D`；继电器只做布尔 + ST/RS 原子位写，字区数值走 `.U`/`.D`，字区 bool 读取位、写拒绝；可选握手；serial/TCP 8501 双承载） |
| `internal/sim/keyence` | KV 上位链路内置从站（字区/继电器内存表、`.D` 低字在前、T/C 三值、TS/CS 写回 `E4`、复用 codec 收组帧） |
| `internal/codec/inovancelink` | 汇川 Computer Link（FX-Links）纯函数编解码（ASCII 帧 / SUM 不含帧头 / 站号十六进制 / 字设备 WR/WW / 金帧算术复算；位设备 BR/BW 未实现） |
| `internal/driver/inovancelink` | 汇川 Computer Link 主站（字设备 WR/WW、字设备布尔量读取位、位设备 BR/BW 明确拒绝、错误分类、串口/TCP 双承载） |
| `internal/sim/inovancelink` | 汇川 Computer Link 内置从站（字设备 D/R/T/C 读写内存、按 RequestLen 聚帧） |
| `internal/codec/vigor` | 丰炜 Vigor 纯函数编解码（DLE 命令区转义 / 倒序 BCD 地址 / 4 字节元件码 / 0x95-0x97 位在寄存器编码 / BCC；读字/写字/读位/写位，金帧经厂商手册逐字节核实） |
| `internal/driver/vigor` | 丰炜 Vigor 主站（字设备整字读写、位设备整点读写、D.b/R.b 原子位写、错误分类、串口/TCP 双承载） |
| `internal/sim/vigor` | 丰炜 Vigor 内置从站（字/位双内存、D.b 写落字位、按 RequestLen 聚帧） |
| `internal/codec/ineasy` | 汇川 EasyNet 纯函数编解码（⚠️ **逆向、未经真机验证**：`AA BB` 帧头 + len 小端 + fc/data + CRC16-Modbus；fc 0x01 读 / 0x02 写单 / 0x03 批写，3 字节小端地址；金帧为本 codec 自洽构造，非厂商手册复算） |
| `internal/driver/ineasy` | 汇川 EasyNet 主站（⚠️ 逆向：扁平地址空间、DCBA 字序假设、按 len 域读全帧、BitAccess 明确不支持；回环仅证 codec 自洽） |
| `internal/sim/ineasy` | 汇川 EasyNet 内置从站（镜像 codec、扁平字内存、按 FrameLen 聚帧） |
| `internal/codec/xininternalnet` | 信捷 InternalNet 纯函数编解码（⚠️ **逆向、未经真机验证**：MBAP 外壳 + 私有 FC 0x1E/0x1F 位读写、0x20/0x21 字读写；3 字节地址低字节在前假设；DataCode 一字节不透明，表未公开） |
| `internal/driver/xininternalnet` | 信捷 InternalNet 主站（⚠️ 逆向：按 MBAP 长度读全帧、事务 id 自增、按 (位/字, DataCode) 分组、DCBA 字序假设；DataCode 经 `labels.dataCodes` 或 hex area 显式给，未知区 ErrUnsupported 不猜） |
| `internal/sim/xininternalnet` | 信捷 InternalNet 内置从站（按 DataCode 分区的字/位内存、镜像 codec、按 MBAP 长度聚帧） |
| `internal/template` | 设备模板：参数校验 / 字符串字面量替换 / 实例化后完整校验 |
| `internal/pointtable` | 点表 CSV：列别名 / 地址表达式 / 按协议推导宽度 / 合并动作 |
| `internal/alarm` | 报警引擎：五态机 / 滞回 / 延时 / 表达式规则 / 确认 / 订阅 |
| `internal/history` | 有界采样日志：NDJSON 分段 / 整段淘汰 / 原始查询与定步长聚合 |
| `internal/codec/modbus` | Modbus 纯函数编解码（主站与从站共用） |
| `internal/codec/value` | 协议无关值编解码（重排 / 数值 / 字符串 / BCD） |
| `internal/codec/s7` | S7 纯函数编解码（TPKT / COTP / S7 PDU / 块目录与块上传） |
| `internal/codec/opcua` | OPC UA 纯函数编解码（UACP、安全报文、NodeId、Variant、九类服务） |
| `internal/driver/modbus` | Modbus TCP + RTU + ASCII 主站 |
| `internal/driver/megmeet` | 麦格米特 Modbus **配置式 profile**：⚠️ 无经确认的厂商地址表，区名 → Modbus 四区 + base 由设备 `labels.areas` 显式给出；缺省仅标准四区恒等，未配置的厂商区名在 `Open` 期报错，不猜测、不标 ✅ |
| `internal/driver/weconprivate` | 维控 WECON 私有协议（D8126=01h）**骨架**：⚠️ 缺一手帧格式来源，未实现编解码，`Open` 明确返回 `ErrUnsupported`；不伪造金帧、不标 ✅ |
| `internal/driver/s7` | S7（S7comm）主站；块服务走独立一次性 `Session`（目录 / 属性 / 上传） |
| `internal/driver/opcua` | OPC UA 主站（None/None + 匿名，三层状态机）；可选订阅推送（独立第二条连接，重连先关旧连接） |
| `internal/driver/mqtt` | MQTT 南向（订阅取数）：推送适配成拉取，三档新鲜度质量码 |
| `internal/driver/computed` | 计算点：表达式驱动，同设备依赖在一次 Read 内按拓扑序闭合 |
| `internal/driver/virtual` | 虚拟设备（波形 + 故障注入） |
| `internal/sim/modbus` | 内置 Modbus TCP 从站 |
| `internal/sim/s7` | 内置 S7 从站（内存 DB/M/I/Q 区；支持块目录 / 属性 / 上传） |
| `internal/opcuaserver` | 可复用 OPC UA 服务端内核（地址空间 + 订阅/发布 + 标准节点） |
| `internal/sim/mqtt` | 内置 MQTT 3.1.1 Broker（兼 `uic sim -protocol mqtt` 运行时） |
| `internal/slave/modbus` | Modbus TCP 从站（把点位映射给外部主站，写穿透到南向） |
| `internal/planner` | 点位 → 批量读请求 |
| `internal/scheduler` | tick / actor / 信号量 / 退避 / 熔断 / 代次隔离 |
| `internal/secret` | 敏感密钥 `[]byte` 用后清零原语（`Wipe`，接 KEK 与 release 私钥；best-effort，见 domain-model §11.4） |
| `internal/pipeline` | 缩放 / 质量 / 死区 |
| `internal/cache` | 当前值唯一事实源 + 变更订阅 |
| `internal/outbox` | 持久上报队列（分区 / WAL / 确认位点 / 三重上限） |
| `internal/config` | 配置校验 / 内容哈希版本 / 快照 / 回滚 / 原子写 |
| `internal/obs` | 指标 / 结构化日志 / 日志环形缓冲 |
| `internal/rbac` | 角色 / 权限矩阵（viewer / operator / admin，按动作授权） |
| `internal/auth` | 凭据表：Token → 身份；`Reloadable` 支持热替换；无凭据时 open 模式 |
| `internal/audit` | 审计存储：NDJSON 分段 + SHA-256 哈希链 + 查询 / 校验 |
| `internal/northbound/httpapi` | REST + SSE + 认证授权 + 错误码 |
| `internal/northbound/opcua` | OPC UA 北向：点位表 → 地址空间，质量码映射，写穿透到南向 |
| `internal/codec/sparkplug` | Sparkplug B 载荷的手写 Protobuf 编解码（Metric oneof / PropertySet / 未知字段跳过 / 确定性编码） |
| `internal/sparkplug` | Sparkplug B 生命周期状态机（主题 / BIRTH 与 DEATH / 节点级序号与回绕 / bdSeq / Rebirth 命令 / 指标映射） |
| `internal/mqtt` | 自写 MQTT 3.1.1 客户端（北向发布 + 南向订阅共用；QoS0/1、retained、LWT、PING 往返探测·单飞广播、连接代数 `Epoch`、每报文写超时、旧连接 `dropConn` 不误杀新连接、优雅 `Disconnect` 可重连且抑制遗嘱） |
| `internal/mqtt/mqtttest` | 测试封装：`internal/sim/mqtt` 的 `*testing.T` 生命周期 + 等待断言 |
| `internal/runtime` | 唯一编排层 + 看门狗 + 后端实现（含各 sink 装配）；集群角色闸：采集 / Outbox / 站点级 MQTT 控制面（`$birth`/`$state`/`$death`/`$alarm`）只由 leader 产生；多节点集群配置期拒绝内置南向从站（复制配置必然 bind 冲突，见 ADR-0005 §4.4） |

## 许可

待定（`docs/04-decisions/` 补充）。
