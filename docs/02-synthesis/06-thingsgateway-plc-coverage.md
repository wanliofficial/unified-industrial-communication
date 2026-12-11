# ThingsGateway「PLC 与控制器」章节 × 本项目南向覆盖查漏补缺（2026-12）

> **文档性质**：针对商业网关 [ThingsGateway](https://runtime.thingsgateway.cn/docs/)「03 数据采集 → 协议插件配置 → **PLC 与控制器**」章节的逐条对照，作为 `05-repo-southbound-coverage.md`（开源仓库核查）的补充视角。
> **对象**：ThingsGateway 该章节下 20 个厂商、约 50 个协议插件条目。
> **口径**：只看南向（采集侧 master/client）。以本项目 `internal/driver/*/driver.go` 的 `Meta().ID/Name` 与 `internal/codec/*` 为准判定「已覆盖」。
> **核查日期**：2026-12-12。
> **配套深研**：`thingsgateway-plc-deepdive-rockwell.md`（PCCC/SLC/DF1）、`thingsgateway-plc-deepdive-lsge-yokogawa.md`（LS XGT / GE SRTP / 横河 Link）。

---

## 1. 结论

ThingsGateway「PLC 与控制器」章节共 **20 个厂商**。本项目对其中 **约 10 个已完整覆盖、4 个部分覆盖（经 `enip` 或共享 MC 帧）、6 个明确缺口**。

关键判断：**CIP 家族不算缺口**——`enip`（EtherNet/IP CIP explicit）已吃掉罗克韦尔（ControlLogix/Logix/Micro CIP）、欧姆龙（CIP/Connected CIP）、汇川（Connected CIP）、三菱（Mitsubishi CIP）的 CIP 条目。真正的缺口集中在 **legacy 串口协议、串口转以太网协议、以及几个国产/小众 PLC**。

> **与 `05` 文档的一处重要对账**：`05` 把 **DF1/PCCC 标为「已明确不做」**（§3.2）。但 DF1/PCCC/SLC 均有 Rockwell 公开的一手规范（PCCC 在 DF1 之上、SLC Ethernet = PCCC over TCP），按本项目「有公开一手规范即可做」的纪律，它们其实是**可重开的候选**，详见 §4。

---

## 2. 覆盖对照表

| ThingsGateway 协议 | 项目驱动 | 状态 |
|---|---|---|
| 倍福 Beckhoff ADS | `ads` | ✅ 完整 |
| 丰炜 Vigor | `vigor` | ✅ 完整 |
| 汇川 Computer Link / FX-Links | `inovancelink` | ✅ 完整 |
| 汇川 EasyNet | `ineasy` | ⚠️ 逆向骨架（缺一手来源） |
| 汇川 Modbus | `modbus-tcp/rtu/ascii` | ✅ 完整 |
| 基恩士 KV 上位链路 | `keyence` | ✅ 完整 |
| 麦格米特 Megmeet | `megmeet`（Modbus profile） | ✅ 完整 |
| 欧姆龙 FINS | `fins` | ✅ 完整 |
| 欧姆龙 Host Link | `hostlink` | ✅ 完整 |
| 欧姆龙 CIP / Connected CIP | `enip` | ⚠️ 部分（CIP 通，专用对象未做） |
| 三菱 MC 3E Binary / 3E ASCII / 4E | `mc`（TCP，WIP 中） | ⚠️ TCP 已做，UDP 为计划第二批 |
| 松下 Mewtocol | `mewtocol` | ✅ 完整 |
| 台达 Modbus | `delta` | ✅ 完整 |
| 西门子 S7 | `s7` | ✅ 完整 |
| 信捷 Internal / Modbus | `xininternalnet` / `xinje` | ✅ 完整 |
| 永宏 Program | `facon`（FBs-FACON） | ✅ 完整 |
| 罗克韦尔 CIP 家族（ControlLogix/Logix/Micro） | `enip` | ✅ 完整 |
| **富士电机 Fuji Command/SPB/SPH** | — | ❌ 缺口 |
| **国能智深 EDPF-NT** | — | ❌ 缺口 |
| **横河 Yokogawa Link（FA-M3）** | —（`ineasy` 是汇川，非横河） | ❌ 缺口 |
| **基恩士 MC ASCII/Binary · Nano · SR-2000** | — | ❌ 缺口 |
| **捷太格特/丰田工机 TOYOPUC** | — | ❌ 缺口 |
| **罗克韦尔 DF1串行 · PCCC · SLC Ethernet** | — | ❌ 缺口（legacy，有公开规范） |
| **三菱 A3C · FX Links · FX Serial · MC R Binary** | — | ❌ 缺口/部分 |
| **西门子 Fetch/Write · PPI** | — | ❌ 缺口 |
| **松下 MC（MC 变体）** | — | ❌ 缺口 |
| **CIMON HMI** | — | ❌ 缺口 |
| **GE SRTP** | — | ❌ 缺口 |
| **LS Electric XGT** | — | ❌ 缺口 |

---

## 3. 缺口按「可实现性」分类

> 分类标准沿用本项目纪律：**有公开一手规范/官方手册 → 可做**；**缺一手来源 → 只给骨架**（参照 `ineasy`/`weconprivate` 先例）。帧级可行性详见两份深研报告。

### A. 有公开一手规范、可实现（高价值）

| 协议族 | 一手来源 | 深研结论 |
|---|---|---|
| **罗克韦尔 DF1 / PCCC / SLC Ethernet** | ✅ Rockwell 1770-RM516 / 1770-6.5.16 + ODVA EtherNet/IP | **整族可实现**。DF1 framing→PCCC codec→SLC Ethernet 分层；串口复用 `serialport.Ref` 总线锁、以太网复用 `enip` CIP 栈。唯一硬约束：PCCC 无部分成功语义（整帧 0xF0），需驱动层特殊翻译。详见 `thingsgateway-plc-deepdive-rockwell.md`。 |
| **LS Electric XGT** | ✅ LSIS 官方英文手册（TCP 2004 / UDP 2005）+ PMC 论文 + Wireshark 解析器 | **可实现**。20 字节 Company Header + 命令码 + 变量名寻址，双源印证金帧。**规范最全，建议优先。** 详见 `thingsgateway-plc-deepdive-lsge-yokogawa.md`。 |
| **横河 FA-M3 PC Link** | ✅ Yokogawa IM 34M6P41 命令手册 | **可实现**。串口 ASCII（STX/站号/CPU/命令/校验和/ETX），与 `hostlink` 串口范式同型，可复用 framing。 |
| **GE SRTP** | ⚠️ 一手规范 NDA-only；CISA ICSNPP 官方解析器 + 论文还原事实标准 | **可实现但须标注来源**。TCP 18245、56 字节头、全零握手、READ/WRITE_SMEM。驱动描述须显式写「规范为 GE NDA，帧结构依据 CISA 解析器」。 |
| **西门子 Fetch/Write / PPI** | 部分公开文档 | 待深研（本轮未抓一手帧）。 |

### B. 缺一手来源，只能逆向骨架

| 协议 | 说明 |
|---|---|
| 国能智深 EDPF-NT、捷太格特/丰田工机 TOYOPUC、基恩士 Nano/SR-2000、CIMON HMI | 无公开一手规范；按项目纪律只做「标注缺一手来源」的骨架，不静默实现帧格式。 |
| 富士 Command | 有公开文档的部分可归入 A 类；SPB/SPH 私有，归 B 类。 |

### C. 已在计划内 / 明确暂缓

| 协议 | 说明 |
|---|---|
| 三菱 **MC 1E over UDP** 等 MC UDP 形态 | 已在实施计划第二批；卡在「1E 缺一手手册」，当前被他人 WIP 阻塞。维持不做，直到拿到手册。 |

---

## 4. 与既有「不做」边界的对账

`05-repo-southbound-coverage.md` §3.2/§6 的既有边界：

- **DF1/PCCC →「已明确不做」**（证据 apache/plc4x）。
- **MC 1E/串口 →「不做（两份实现互相矛盾）」**。

本次 ThingsGateway 对照的修正意见：

1. **DF1/PCCC/SLC 建议重开评估**。它们有 Rockwell 公开一手规范，纯 Go、零 CGO、可交叉编译，完全符合核心硬边界（`05` §6.1「零 CGO 纯 Go」）。原「不做」更可能是工作量/优先级考量，而非硬边界冲突。ThingsGateway 将其列为活跃插件，说明现场需求真实。建议按 P2 优先级、以「先 DF1 半双工 framing → 再 PCCC 应用层 → 再 SLC Ethernet（PCCC over TCP）」的顺序落地。
2. **MC 1E/串口维持不做**。两份开源实现矛盾 + 缺一手手册，符合「缺一手来源不做猜测」的纪律；与 ThingsGateway 把它单列为 MC 1E ASCII/Binary 两个插件不矛盾——我们继续只做 3E/4E/3E-ASCII（TCP），UDP 形态待手册。

> 本节是**建议**，不是对已决策边界的推翻；是否重开 DF1/PCCC 由维护者拍板。

---

## 5. 建议下一步

1. **最高性价比：罗克韦尔 DF1/PCCC/SLC 家族**——一个驱动覆盖 ThingsGateway 罗克韦尔章节 6 条目中的 3 个，规范公开（1770-RM516/1770-6.5.16），可复用现有串口半双工与 `enip` 连接管理。原 `05` 的「不做」仅因 plc4x 无可连接实现，非规范缺失，可重开。
2. **其次 LS XGT / 横河 FA-M3 / GE SRTP**——见 `thingsgateway-plc-deepdive-lsge-yokogawa.md`。LS XGT 规范最全且双传输（TCP/UDP），建议三者中优先。
3. 国产私有协议（EDPF-NT/TOYOPUC/CIMON/Nano/SR-2000）按纪律只做骨架，确有项目需求再排期。

配套深研文档：
- `thingsgateway-plc-deepdive-rockwell.md` —— DF1/PCCC/SLC Ethernet 帧结构、复用点、可实现性、实现范围草案。
- `thingsgateway-plc-deepdive-lsge-yokogawa.md` —— LS XGT / GE SRTP / 横河 FA-M3 Link 一手来源可得性、可实现性、实现范围草案。
