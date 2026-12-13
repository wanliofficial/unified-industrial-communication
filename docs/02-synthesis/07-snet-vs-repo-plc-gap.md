# SNET 协议目录 × 本项目 PLC 覆盖差距分析（2026-12）

> **文档性质**：针对 [Snet Docs「协议」章节](https://docs.snet.cn/protocols/overview#架构) 的厂商/变体对照，作为 `05-repo-southbound-coverage.md`（开源仓库核查）、`06-thingsgateway-plc-coverage.md`（商业网关核查）的第三个外部参照。
> **对象**：SNET 概览页「完整驱动目录」的 **39 个厂商/协议条目**（28 个 PLC 厂商 + Modbus/OPC/Freedom + 8 个仪表），含括号内协议变体。
> **本项目口径**：以 `internal/runtime/runtime.go` 的 `RegisterBuiltins()` 实际注册的 **49 个驱动 ID** 为准，不以文档中「已落地」描述为准。
> **口径边界**：只看南向（采集侧 master/client）；北向 OPC UA Server、MQTT Broker 仅作为 OPC 条目的一部分提及。
> **核查日期**：2026-12-13。

---

## 1. 结论

**SNET 是「PLC 厂商面广」，本项目是「协议面广 + 国产/日系齐」。**

| 维度 | SNET | 本项目 |
|---|---|---|
| 厂商/协议条目 | 39 | 49 个驱动 ID |
| 厂商级完整覆盖 | — | 7 个国产 + Modbus + Freedom + DL/T 645 / CJ/T 188 / IEC 104 |
| 厂商级部分覆盖 | — | 西门子、罗克韦尔、倍福、三菱、欧姆龙、基恩士、安川、松下、OPC |
| 厂商级完全缺失 | — | **13 个厂商 + 5 个仪表 + OPC DA** |

三种「没有实现」需要分开：

1. **厂商级完全缺失**：GE、横河、富士、丰田、东方马达、LS 产电、Kossi、Cimon、英威腾、山武/AZBIL、图尔克、发那科、PQDIF，以及 DL/T 698、DAM3601、DTSU6606、RKC、宇电。
2. **厂商已接入但变体缺失**：如西门子缺 S7Plus/FetchWrite，三菱缺 A1E/A3C/A4C/FX Links，欧姆龙缺 HostLink C-Mode（PPI、MC 1E 已补）。
3. **本项目反向领先**：DNP3、BACnet、KNX、IEC 61850 MMS、SECS/GEM、M-Bus、DLMS、SL 651 等 SNET 未列的协议。

---

## 2. 覆盖对照表

图例：✅ 完整；⚠️ 部分（有驱动但变体/角色不足）；❌ 缺失。

### 2.1 欧美 PLC

| SNET 厂商 | SNET 变体 | 本项目驱动 | 状态 | 缺口 |
|---|---|---|---|---|
| 西门子 Siemens | S7-200/200Smart/300/400/1200/1500、FetchWrite、PPI、PPIOverTcp、S7Plus | `s7` | ⚠️ | **S7Plus、PPI/PPIOverTcp、FetchWrite、S7-200 专用寻址** |
| 罗克韦尔 AllenBradley | CIP、ConnectedCIP、Micro800、PCCC、SLC、DF1 | `enip` + `pcccserial`/`pccctcp` | ⚠️ | **Micro800、ConnectedCIP 专用变体、SLC 显式变体**（PCCC 可覆盖 SLC/PLC-5 部分） |
| 倍福 Beckhoff | ADS、ADS（官方 ADS Router） | `ads` | ⚠️ | **ADS Router（官方 SDK 路由）** |
| 通用电气 GE | SRTP | — | ❌ | 全缺 |

### 2.2 日系 PLC

| SNET 厂商 | SNET 变体 | 本项目驱动 | 状态 | 缺口 |
|---|---|---|---|---|
| 三菱 Mitsubishi | MC Binary/ASCII TCP/UDP、MC R、A1E、A3C、A4C、FX Serial/Links、CIP | `mc`（3E/4E/ASCII/1E） | ⚠️ | **MC R、A1E/A3C/A4C、FX Serial/Links、CIP** |
| 欧姆龙 Omron | FINS TCP/UDP、CIP/ConnectedCIP、HostLink、HostLink C-Mode | `fins` + `enip` + `hostlink` | ⚠️ | **HostLink C-Mode（RR/WR/RD/WD，BCD 寻址）** |
| 基恩士 Keyence | MC Binary/ASCII、KV Nano Serial/TCP、KV Old | `keyence`（上位链路 ASCII，RDS/WRS） | ⚠️ | **MC Binary/ASCII、KV Old** |
| 安川 Yaskawa | Memobus TCP、Memobus UDP | `yaskawa`（MEMOBUS 经 Modbus RTU/ASCII/TCP profile） | ⚠️ | **独立 Memobus UDP 封装** |
| 横河 Yokogawa | Link | — | ❌ | 全缺（仅 `thingsgateway-plc-deepdive-lsge-yokogawa.md` 有调研） |
| 富士 Fuji | SPH、SPB Serial/TCP、CommandSetting | — | ❌ | 全缺 |
| 松下 Panasonic | MC、Mewtocol Serial/TCP | `mewtocol` | ⚠️ | **Panasonic MC** |
| 丰田 Toyota | Puc Serial | — | ❌ | 全缺 |
| 东方马达 OrientalMotor | EIP | 仅通用 `enip` | ❌ | 无专用语义 |

### 2.3 国产 PLC

| SNET 厂商 | SNET 变体 | 本项目驱动 | 状态 | 缺口 |
|---|---|---|---|---|
| 汇川 Inovance | TCP、Serial、SerialOverTcp、ComputerLink、ConnectedCIP、EasyNet | `ineasy` + `inovancelink` + `modbus-*` + `enip` | ✅ | EasyNet 为逆向，缺一手来源（见 `06` 文档） |
| 信捷 XinJE | TCP、Serial、SerialOverTcp、InternalNet | `xinje` + `xininternalnet` | ✅ | — |
| 台达 Delta | TCP、Serial、SerialOverTcp、ASCII Serial、ASCII SerialOverTcp | `delta` | ⚠️ | **RTU/ASCII-over-TCP 显式变体**（TCP 模式走 Modbus TCP） |
| 麦格米特 MegMeet | TCP、Serial、SerialOverTcp | `megmeet` + `modbusprofile` | ✅ | — |
| 丰炜 Vigor | Serial、SerialOverTcp | `vigor` | ✅ | — |
| 维控 WeCon | ModbusTCP、ModbusRTU | `wecon` + `weconprivate` | ✅ | — |
| 永宏 Fatek | Serial、SerialOverTcp | `facon` | ✅ | — |

### 2.4 其他厂商

| SNET 厂商 | 用途 | 本项目驱动 | 状态 |
|---|---|---|---|
| Kossi / 高誓 | 韩系 PLC | — | ❌ |
| Cimon / 西盟 | 韩系 PLC | — | ❌ |
| LS 产电 LSis | 韩系 PLC | — | ❌（仅调研文档） |
| 英威腾 Invt | 国产 PLC / 变频器 | — | ❌ |
| 山武 / Azbil Yamatake | 日系 PLC | — | ❌ |
| 图尔克 Turck | 工业 I/O | — | ❌（多为 Modbus/PROFINET IO 网关） |
| 发那科 Fanuc | 机器人（FOCAS） | — | ❌（ADR-0014 已定 `ext`） |
| PQDIF | 电力规约 | — | ❌ |

### 2.5 标准/通用协议

| SNET | SNET 变体 | 本项目驱动 | 状态 | 缺口 |
|---|---|---|---|---|
| Modbus | TCP、UDP、RTU、RTUOverTcp、ASCII、ASCIIOverTcp | `modbus-tcp`（TCP/UDP）、`modbus-rtu`、`modbus-ascii` | ⚠️ | **RTU-over-TCP、ASCII-over-TCP 显式变体** |
| OPC | UA Client、UA Server、DA COM Client、DA HTTP Forward | `opcua` + 北向 UA Server | ⚠️ | **OPC DA（ext/Win 桥接）、DA HTTP Forward** |
| Freedom | TCP、UDP、Serial | `custom`（配置式原始帧） | ✅ | 能力等价，非同名 |

### 2.6 仪表

| SNET | 本项目驱动 | 状态 |
|---|---|---|
| DL/T 645-2007 / 1997 | `dlt645`（仅 2007） | ⚠️ 缺 1997 |
| DL/T 698 | — | ❌（缺附录 A 标签表，见 `04` §4.7） |
| CJ/T 188 | `cjt188` | ✅ |
| IEC 60870-5-104 | `iec104`（另有 `iec101`） | ✅ |
| DAM3601 | — | ❌ |
| DTSU6606 | — | ❌ |
| RKC 温控器 | — | ❌ |
| 宇电 YuDian | — | ❌ |

---

## 3. 本项目相对 SNET 的额外覆盖

以下协议 SNET 概览目录未列，本项目已注册：

`dnp3`、`bacnet` / `bacnet-mstp`、`knx`、`iec61850`、`iec101`、`secs`、`mtconnect`、`mbus`、`dlms`、`sl651`、`toledo`、`snmp`、`coap`、`http`、`mqtt`、`pcccserial` / `pccctcp`、`kuka`、`abb`、`weconprivate`、`xinje`/`xininternalnet`、`computed` / `virtual`。

这说明两边的产品定位不同：SNET 覆盖更多小众 PLC 品牌，本项目覆盖更多楼宇/电力/半导体/IT 协议。

---

## 4. 补齐优先级

> 优先级只表示「现场存量 / 需求强度」，不改变核心边界：需要专用硬件、厂商 SDK 或 COM/DCOM 的协议仍走 ADR-0014 的 `ext` 通道。

| 优先级 | 缺口 | 理由与落地方式 |
|---|---|---|
| **P1** | GE SRTP、横河 Link、富士 SPB、LS 产电、英威腾 | 开放手册、TCP 寄存器类，可复用现有 transport + 地址模型；单协议约 3–5 人日 |
| **P2** | 西门子 PPI/FetchWrite、三菱 A1E/A3C/A4C + FX Serial、欧姆龙 HostLink C-Mode、基恩士 MC、松下 MC | 属「同厂商不同帧」，复用现有 codec 骨架，收益高于新协议 |
| **P2** | DL/T 698、RKC、宇电、DTSU6606、DAM3601 | 仪表类；698 需先补附录 A 标签表（`04` §4.7 既有结论） |
| **P3** | 丰田 Puc、东方马达、Kossi、Cimon、Yamatake、Turck、PQDIF | 低频或需一手手册；有项目时再开 |
| **不做 / 保持 ext** | 发那科 FOCAS、OPC DA、ADS Router | 闭源 SDK / COM / 官方 SDK，零 CGO 不可实现 |
| **不建议追** | 三菱 MC R、ConnectedCIP 专用变体、S7Plus | 存量低；通用 `enip` / `s7` 已可覆盖多数场景 |

### 4.1 三条判断纪律（与 `05`/`06` 一致）

1. **同名协议按方言分级**：S7comm ≠ S7Plus，MC 3E/4E ≠ 1E，CIP 显式 ≠ ConnectedCIP，MEMOBUS ≠ 通用 Modbus（安川的区映射不同）。
2. **「串口能透传」不等于「OverTcp 变体已实现」**：台达/信捷等驱动的 TCP 模式是 Modbus TCP/MBAP，不是串口帧透传；只有经串口服务器透传时才等价。
3. **逆向实现单独标注**：`ineasy`（汇川 EasyNet）无一手来源，已在 `06` 标 ⚠️；不因「能读到值」并入完整覆盖。

---

## 5. 复核方法

1. SNET 侧：抓取 `https://docs.snet.cn/protocols/overview` 的「完整驱动目录」六张表（欧美/日系/国产/标准/其他/仪表），逐条记录厂商 + 变体数 + 传输。
2. 本项目侧：读 `internal/runtime/runtime.go` 的 `RegisterBuiltins()` 列表，再对每个驱动核对 `Meta().ID/Name`、`Transports`、`ConfigFields`（尤其 `labels.frame`/`labels.encoding` 等变体开关）。
3. 变体判定证据：
   - 三菱帧：`internal/driver/mc/driver.go` 的 `labels.frame`（`3e`/`4e`/`ascii`/`1e`/`1e-ascii`；1E 的软元件白名单在 `codec/mc/frame1e.go`）。
   - 欧姆龙：`internal/driver/hostlink/driver.go` 仅 FINS 信封，无 C-Mode。
   - 基恩士：`internal/driver/keyence/driver.go` 为上位链路 ASCII（RDS/WRS/ST/RS）。
   - 安川：`internal/driver/yaskawa/meta.go` 为 MEMOBUS over Modbus profile。
   - 罗克韦尔：`internal/driver/enip/driver.go` 含 CIP 显式 + ForwardOpen；`pcccserial`/`pccctcp` 覆盖 PCCC/DF1。
4. 与既有核查的关系：`05` 是开源仓库视角，`06` 是 ThingsGateway 视角，本文是商业协议库（SNET）视角；三者结论一致处（如 DF1/PCCC 可做、S7Plus 不做）可直接复用。

---

## 6. 实现进度（2026-12-13）

本轮按 §4 的 P1 清单推进，已落地的部分：

| 缺口 | 驱动 ID | 交付物 | 状态 |
|---|---|---|---|
| GE SRTP | `ge-srtp` | `codec/srtp` + `driver/gesrtp` + `sim/gesrtp` + 单测/回环 + `uic srtpread` + `examples/ge-srtp.json` | ✅ 已实现（一手规范 NDA，帧结构依据 CISA 解析器与公开论文还原） |
| LS XGT | `lsis-xgt` | `codec/xgt` + `driver/lsisxgt` + `sim/lsisxgt` + 单测/回环 + `uic xgtread` + `examples/lsis-xgt.json` | ✅ 已实现（TCP 2004，单块单元素读写；UDP/ASCII/连续块未做） |
| 英威腾 INVT | `invt` | `driver/invt`（复用 `modbusprofile`）+ `examples/invt.json` | ⚠️ 配置式 profile（无一手软元件地址表，区映射由 `labels.areas` 给出） |
| 横河 Yokogawa | — | 仅有 `thingsgateway-plc-deepdive-lsge-yokogawa.md` 的可行性结论 | ⏸ 暂停：FA-M3 PC Link 的官方命令手册（IM 34M6P41）本轮无法取得可核对的副本，缺命令码/设备码表，按「不猜」纪律不实现 |
| 富士 Fuji | — | — | ⏸ 暂停：SPB/SPH 无公开一手帧格式（`04` §4.7 已列同类结论），需厂商手册或第二份独立实现后才能开工 |

### 6.1 本轮新增驱动的能力边界

- **GE SRTP**：只做短帧（56 字节、内联 6 字节）；%R/%AI/%AQ 字区、%I/%Q/%M/%T/%S/%G 位/字节区；扩展帧、多包应答、故障表/强制表不做。
- **LS XGT**：只做 TCP 2004 的 dedicated 二进制帧；单块单元素；UDP 2005、Cnet ASCII、XGB FEnet 旧协议、连续块批量读不做。
- **INVT**：不新写 codec，标准 Modbus 四区 + `labels.areas` 厂商区翻译；没有默认 base，Open 时按配置校验。

### 6.2 验证方式

```bash
go test ./internal/codec/srtp ./internal/codec/xgt \
        ./internal/driver/gesrtp ./internal/driver/lsisxgt \
        ./internal/sim/gesrtp ./internal/sim/lsisxgt \
        ./internal/pointtable ./internal/runtime ./cmd/uic
go build ./...
```

回环自检：

```bash
uic sim -protocol ge-srtp -listen 127.0.0.1:18245 &
uic srtpread -addr 127.0.0.1:18245 -area R -offset 1

uic sim -protocol lsis-xgt -listen 127.0.0.1:2004 &
uic xgtread -addr 127.0.0.1:2004 -area D -offset 0
```

### 6.3 P2 进度（2026-12-13 续）

| 缺口 | 驱动 ID | 交付物 | 状态 |
|---|---|---|---|
| 欧姆龙 HostLink C-Mode | `hostlink-cmode` | `codec/hostlink/cmode.go` + `driver/hostlinkc` + `sim/hostlinkc` + 单测/回环 + `uic hostlinkcread` + `examples/hostlink-cmode.json` | ✅ 已实现（RR/RL/RH/RD/RJ/RC/RG 读，WR/WL/WH/WD/WJ/WC 写；EM 区、位写、多帧命令未做） |
| DL/T 698.45 | `dlt698` | `codec/dl698` + `driver/dlt698` + `sim/dl698` + 单测/回环 + `uic dlt698read` + `examples/dlt698.json` | ✅ 已实现只读子集（TCP、NullSecurity、登录 + CONNECT + GET-Request-Normal、A-XDR 表 24；不做分帧/记录型/SET/ACTION/安全层） |
| 西门子 PPI | `ppi` | `codec/ppi` + `driver/ppi` + `sim/ppi` + 单测/回环 + `uic ppiread` + `examples/ppi.json` | ✅ 已实现（SD2 S7-Job → E5 → SD1 Poll → SD2 AckData；I/Q/M/V/SM/S/AI/AQ 读写） |
| 三菱 MC 1E | `mc`（`frame=1e` / `1e-ascii`） | `codec/mc/frame1e.go` + `driver/mc/driver1e.go` + 从站 1E + 金帧/回环 | ✅ 已实现二进制与 ASCII（D/R/TN/CN/X/Y/M/S；单条 64 字；位区按字读改写；16 位对齐/X 八进制换算仍按线上数值） |
| 西门子 FetchWrite | — | — | ⏸ 暂停：缺公开帧规范 |
| 三菱 FX Serial | `fxserial` | `codec/fxserial` + `driver/fxserial` + `sim/fxserial` + 单测/回环 + `uic fxread` + `examples/fxserial.json` | ⚠️ 只读 D 寄存器（帧/校验两份独立实现一致；X/Y/M/S/T/C 位映像地址互相矛盾，未做；写命令字数语义不一致，未做） |
| 三菱 A1E/A3C/A4C | — | — | ⏸ 暂停：A1E/A3C/A4C 是 A 系列串口/C 协议，与 1E（FX 以太网）不同帧族；仍缺可交叉印证的字节级依据 |
| 基恩士 MC / 松下 MC | — | — | ⏸ 暂停：软元件码表/帧头无公开一手来源；现有 `keyence` 是上位链路 ASCII，与 MC 不是同一帧族 |
| RKC / 宇电 / DTSU6606 / DAM3601 | `rkc` / `yudian` / `dtsu6606` / `dam3601` | 4 个 `modbusprofile` 驱动 + `examples/{rkc,yudian,dtsu6606,dam3601}.json` | ⚠️ 配置式 profile：Modbus RTU/ASCII/TCP，厂商区名经 `labels.areas` 显式映射；无一手寄存器表，不内置默认 base |

> 说明：DL/T 698 的“标签表缺失”结论已由仓库内标准原文（`protocol-standards/DLT698.45-2017…pdf` 表 24/25、附录 A/D）推翻；链路层、A-XDR 与 GET 金样本均已落地。
