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
| <img src="docs/assets/logos/siemens.svg" alt="西门子" width="64"> | 西门子 Siemens | ✅ | S7comm（S7-200/300/400/1200/1500） |
| <img src="docs/assets/logos/mitsubishi.svg" alt="三菱" width="64"> | 三菱 Mitsubishi | ✅ | MC 协议（1E/3E/4E 帧，含 FX 系列） |
| <img src="docs/assets/logos/omron.svg" alt="欧姆龙" width="64"> | 欧姆龙 Omron | ✅ | FINS（TCP/UDP）+ Host Link（串口 FINS 帧） |
| <img src="docs/assets/logos/rockwell-automation.svg" alt="罗克韦尔" width="64"> | 罗克韦尔 / Allen-Bradley | ✅ | EtherNet/IP + CIP（符号标签读写、多服务合包、LargeForwardOpen 失败降级、结构标签整块读；⚠️ 设备信息 `-info` / 在线符号树 `-browse` / `.acd` 离线解析 `enip-acd` 为实验性、未经真机，见 `docs/todo.md` §2.4） |
| <img src="docs/assets/logos/beckhoff-logo.svg" alt="倍福" width="64"> | 倍福 Beckhoff | ✅ | ADS / AMS |
| <img src="docs/assets/logos/panasonic.svg" alt="松下" width="64"> | 松下 Panasonic | ✅ | Mewtocol |
| <img src="docs/assets/logos/keyence.png" alt="基恩士" width="64"> | 基恩士 Keyence | ✅ | KV 系列上位链路（Host Link，ASCII，串口 / TCP 8501 透传；握手 `CR`→`CC`、`RDS`/`WRS` 批量、`ST`/`RS` 强制置位复位、错误码 `E0`~`E6`；核心命令经厂商手册逐字节金帧核实，扩展命令 codec 自洽） |
| <img src="docs/assets/logos/delta.svg" alt="台达" width="64"> | 台达 Delta | ✅ | Modbus（DVP/AS/AH，RTU/ASCII/TCP；专用驱动 profile：软元件区映射 + X/Y 八进制） |
| <img src="docs/assets/logos/inovance.svg" alt="汇川" width="64"> | 汇川 Inovance | ✅ | 私有协议：Computer Link（= 三菱 FX-Links，串口；字设备 WR/WW 读写字，帧与金帧算术复算；位设备 BR/BW 未实现）+ EasyNet（私有以太网，⚠️ **逆向、未经真机验证**，回环仅证 codec 自洽） |
| <img src="docs/assets/logos/invt.png" alt="英威腾" width="64"> | 英威腾 INVT | ❌ | 无专用驱动（可经 Modbus 通用接入） |
| <img src="docs/assets/logos/fuji.svg" alt="富士" width="64"> | 富士 Fuji | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/fatek.svg" alt="永宏" width="64"> | 永宏 FATEK | ✅ | FACON 私有协议（FBs 系列，串口/串口服务器；位区 X/Y/M/S/T/C 按点、字区 D/R/RT/RC/F 按字；连取 44/45/46/47，LRC 含 STX，帧与金帧经厂商手册逐字节核实） |
| <img src="docs/assets/logos/schneider.svg" alt="施耐德" width="64"> | 施耐德 Schneider | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/ge.svg" alt="通用电气" width="64"> | 通用电气 GE | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/yokogawa.svg" alt="横河" width="64"> | 横河 Yokogawa | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/azbil.svg" alt="山武" width="64"> | 山武 / Azbil | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/rika.svg" alt="理化" width="64"> | 理化 Rika | ❌ | 无专用驱动 |
| <img src="docs/assets/logos/vigor.jpg" alt="丰炜" width="64"> | 丰炜 Facon | ✅ | 私有协议（Vigor VS 系列，串口；codec 字读写 + 位读写 + D.b/R.b 原子位写，帧与金帧经厂商手册逐字节核实） |
| <img src="docs/assets/logos/xinje.png" alt="信捷" width="64"> | 信捷 Xinje | ✅ | Modbus（XC/XD/XL，RTU/ASCII/TCP；专用驱动 profile：系列相关区映射 + X/Y 八进制）+ InternalNet（私有 Modbus 扩展，⚠️ **逆向、未经真机验证**，DataCode 表未公开须显式配置） |
| <img src="docs/assets/logos/wecon.svg" alt="维控" width="64"> | 维控 | ✅ | Modbus（LX 系列，RTU/ASCII/TCP；专用驱动 profile：软元件区基准偏移 + X/Y 八进制）+ 私有 WECON（D8126=01h）⚠️ **仅骨架、缺一手来源，未实现编解码** |
| <img src="docs/assets/logos/megmeet.png" alt="麦格米特" width="64"> | 麦格米特 | ⚠️ | Modbus（配置式 profile，需现场地址表：区名 → Modbus 四区 + base 由 `labels.areas` 显式给出；缺省仅标准四区恒等映射，未标 ✅）。提供 `examples/megmeet-loopback.json` 回环示例（配 `uic sim -protocol modbus`），可无真机演示厂商区翻译 |
| <img src="docs/assets/logos/toyota.svg" alt="丰田" width="64"> | 丰田 Toyota | ❌ | 无专用驱动 |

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
