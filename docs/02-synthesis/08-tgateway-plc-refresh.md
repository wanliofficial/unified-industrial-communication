# TGateway 商业版「PLC 与控制器」章节 × 本项目覆盖刷新（2026-12-13）

> **文档性质**：针对 [TGateway 技术文档](https://runtime.thingsgateway.cn/docs/)「03 数据采集 → 协议插件配置 → PLC 与控制器」的刷新核查，替代 `06-thingsgateway-plc-coverage.md` 的旧口径。
> **对象**：该章节 **20 个厂商 / 51 个协议插件**（不含机器人、仪表、通用协议）。
> **口径**：以本项目 `internal/runtime/runtime.go` 实际注册驱动、以及驱动的 `labels`/变体能力为准；CIP 通用实现可覆盖的条目单独标 ⚠️。
> **核查日期**：2026-12-13。

---

## 1. 总览

| 统计 | 数量 |
|---|---|
| TGateway PLC 插件 | 51 |
| 本项目完整/基本覆盖 | **28** |
| 部分覆盖（变体或能力不足） | **8** |
| 完全缺失 | **15** |
| 厂商级完整覆盖 | 12 |
| 厂商级部分覆盖 | 4（基恩士、三菱、松下、西门子） |
| 厂商级完全缺失 | 4：富士、国能智深、横河、CIMON |

> 本轮新增 `toyopuc` 与 `ppi` 后：厂商级完全缺失为 **4 个**（富士、国能智深、横河、CIMON）；Siemens 只剩 Fetch/Write。

## 2. 已覆盖

| 厂商 | TGateway 插件 | 本项目 |
|---|---|---|
| 倍福 | ADS | `ads` |
| 丰炜 | PLC | `vigor` |
| 汇川 | Computer Link / Modbus | `inovancelink` / `modbus-*` |
| 罗克韦尔 | ControlLogix CIP / Logix CIP / DF1 / PCCC / SLC Ethernet | `enip` / `pcccserial` / `pccctcp` |
| 麦格米特 | MegMeet | `megmeet` |
| 欧姆龙 | FINS / Host Link / Host Link C Mode | `fins` / `hostlink` / `hostlink-cmode` |
| 三菱 | MC 3E Binary / MC 3E ASCII / MC 1E ASCII / MC 1E Binary | `mc`（`frame=3e/ascii/1e/1e-ascii`） |
| 松下 | Mewtocol | `mewtocol` |
| 台达 | Modbus | `delta` |
| 西门子 | S7 / PPI | `s7` / `ppi` |
| 信捷 | Internal / Modbus | `xininternalnet` / `xinje` |
| 永宏 | Program | `facon` |
| GE | SRTP | `ge-srtp` |
| LS Electric | XGT | `lsis-xgt` |
| 基恩士 | Nano（Upper Link） | `keyence` |
| **TOYOPUC** | **TOYOPUC** | **`toyopuc`** |

## 3. 部分覆盖

| 厂商 | 插件 | 现状 | 缺口 |
|---|---|---|---|
| 基恩士 | KV 旧协议 | `keyence` 用 `RDS/WRS` | 旧协议是 `RD/WR/WS` 单值命令 |
| 罗克韦尔 | Micro CIP | `enip` 通用 CIP | 无 Micro800 专用对象 |
| 欧姆龙 | CIP / Connected CIP | `enip` 通用 CIP | 无 Omron 专用 CIP 对象 |
| 汇川 | EasyNet / Connected CIP | `ineasy`（逆向）/ `enip` | EasyNet 无一手来源 |
| 三菱 | FX Serial | `fxserial` | 只读 D 寄存器 |
| 三菱 | Mitsubishi CIP | `enip` 通用 CIP | 无三菱专用 CIP 语义 |

## 4. 完全缺失

| 厂商 | 缺失插件 |
|---|---|
| 富士电机 | Command、SPB、SPH（3） |
| 国能智深 | EDPF-NT（1） |
| 横河 | Link（1） |
| CIMON | CIMON HMI（1） |
| 基恩士 | DL-EN1、MC ASCII、MC Binary、SR-2000（4） |
| 三菱 | A3C、FX Links、MC R Binary（3） |
| 松下 | Panasonic MC（1） |
| 西门子 | Fetch/Write（1） |

## 5. 本轮新增：TOYOPUC

| 项 | 内容 |
|---|---|
| 驱动 ID | `toyopuc` |
| 编解码 | `internal/codec/toyopuc`：FT/RC/Length/CMD；0x1C/0x1D 字读写、0x20/0x21 位读写 |
| 主站 | `internal/driver/toyopuc`：TCP；字区 D/R/S/N，位区 M/X/Y/L/K/V/P/T/C |
| 内置从站 | `internal/sim/toyopuc` |
| 自检 | `uic toyopucread` |
| 示例 | `examples/toyopuc.json` |
| 证据 | `fa-yoshinobu/plc-comm-computerlink-dotnet`（C#，地址表/帧）与 `Hanker-13/toyopuc`（Go）两份独立实现交叉一致 |

边界：扩展区（EP/EK/EV/…、EB/FR）、多点读写、中继命令未做；字区上的 bool 位写需读改写，明确拒绝。

## 5.1 本轮新增：三菱 MC 1E（A 兼容 1E）

| 项 | 内容 |
|---|---|
| 驱动 ID | `mc`（设备级 `labels.frame=1e` / `1e-ascii`） |
| 编解码 | `internal/codec/mc/frame1e.go`：1 字节副头部（01/03）、PC 号 FF、2 字节定时器、4 字节起始号、2 字节 ASCII 软元件码、1 字节点数；无长度字段 |
| 主站 | `internal/driver/mc/driver1e.go`：位区折算成「字起点 + 位偏移」按字读写，位写走读改写 |
| 内置从站 | `internal/sim/mc` 自动识别 1E 二进制/ASCII 请求 |
| 自检 | `uic mcread -frame 1e` / `1e-ascii` |
| 证据 | `mcprotocol`（npm，README 明示实测 FX3U-ENET / FX3U-ENET-ADP 的 A 兼容 1E 帧）+ 帧测试金字节 |

边界：单条 64 字；只支持 D/R/TN/CN/X/Y/M/S；1E 的位读命令（0x00）与位写命令（0x02）不做；UDP、串口 1E 不做。

## 6. 补齐优先级（刷新）

| 优先级 | 缺口 | 说明 |
|---|---|---|
| P1 | 富士 SPB/SPH、横河 Link | 公开手册可得性较高，寄存器型 TCP/串口 |
| P2 | 三菱 FX Links、A3C、MC R | 与现有 `mc`/`fxserial` 同族；1E 已落地（二进制/ASCII） |
| P3 | 基恩士 MC Binary/ASCII、DL-EN1、松下 MC、西门子 Fetch/Write | 需厂商手册的软元件码表/帧头 |
| P4 | CIMON HMI、EDPF-NT、SR-2000 | 行业较窄或属 HMI/传感器 |
| 不建议 | ConnectedCIP/Micro CIP 专用变体 | 通用 `enip` 已覆盖多数显式标签读写 |
