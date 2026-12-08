# ADR-0012｜R5 后续对象的证据盘点与策略：KUKA 骨架（无一手帧源）

- **状态**：已接受（Accepted，2026-12-06）——子轮 5c（库卡 KUKA）以**驱动骨架**落地；R5 曾于 2026-12-08 按范围文档收尾（5a ✅ / 5c ⚠️ / 5e ⚠️），但同日**经 ADR-0014 扩范围**：5d FOCAS、5g Euromap 由「明确不做」改为「**经进程外驱动 SDK 接入**」（ext，codec 合作方侧）；5f LSV2 仍暂缓。见 §4/§5
- **决策日期**：2026-12-06
- **决策者**：架构组
- **影响范围**：`internal/driver/kuka/`（新骨架包）、`internal/pointtable/address.go`（`kuka` 策略）、`internal/runtime/runtime.go`（`RegisterBuiltins` 注册）、`README.md`、`docs/00-README.md`、`CHANGELOG.md`
- **相关文档**：ADR-0011（R5/ABB RWS，5a 已落地）、ADR-0009 §3.5（维控 WECON 私有骨架先例，C 档）、`docs/01-project-analysis/PA-analysis-competitor-gateways.md`（机器人/机床协议盘点）

---

## 1. 决策摘要

1. **5a（ABB RWS）完成后进入 5c**。按 ADR-0011 §7 的既定顺序，下一个对象是**库卡 KUKA**。但在动手前先做 ADR-0011 定的纪律：核实「一手资料可得性」。
2. **本轮的关键事实：环境无外网**，仓库内也没有 KUKA（及其余对象）的一手帧规范。PA 分析只到「KUKA = VarProxy / EKRL，私有 socket」这一层，不含帧细节；没有厂商公开帧规范，也没有可逐字节核对的参考实现描述。
3. **因此不写 KUKA codec、不编造金帧**——写了就是伪造。本轮交付一个可被注册、可被配置、但 `Open` 明确返回 `ErrUnsupported`「缺一手来源、未实现编解码」的**驱动骨架**，并在文档标「⚠️ 骨架（缺一手来源）」，**不标 ✅**。这与 ADR-0009 §3.5 的维控 WECON 私有骨架（子轮 3c）同一先例、同一纪律。
4. **顺带把「证据盘点 + 无外网」这一约束写进 ADR**，作为 R5 后续（FANUC/安川/海德汉/Euromap）立项时的统一判断依据：有金帧/回环的才做 codec；有一手规范但没真机的做「文档核实、HTTP 回环自洽」；零一手来源的只出骨架，不假装。

一句话理由：

> 机器人/机床专用协议是整张南向表里**最硬也最贵**的一块：ABB RWS 之所以能在 5a 落地，是因为它有公开、可逐条核对的官方文档。KUKA 一档没有这种文档——在没有真机也没有规范的情况下硬写 codec，只会得到「编过、看起来能跑、实则对不上现场」的半成品，这比不做更难排查。所以本轮诚实地停在骨架。

---

## 2. 证据盘点（R5 剩余对象）

| 对象 | 承载 | 一手资料可得性 | 本轮判断 |
|---|---|---|---|
| **库卡 KUKA** | VarProxy(TCP) / EKRL 私有 socket / KRL-over-Ethernet | **无**（PA 只到协议名，无帧细节） | **骨架**（本 ADR 5c） |
| FANUC | FOCAS（Windows DLL）/ 部分 Ethernet | FOCAS 是 Windows-only DLL，与「Go/零 CGO」冲突；无公开帧规范 | 原「明确不做」→ **ADR-0014 修订：经进程外驱动 SDK 接入（ext，codec 合作方侧）** |
| 安川 Yaskawa | MEMOBUS / HSES | MEMOBUS 可经既有 Modbus 接入，但缺确认寄存器表 | 候选「配置式 profile」（复用 modbus，用户给地址表） |
| 海德汉 Heidenhain | LSV2 | PA-19 提及 pyLSV2 开源实现，但本环境无外网无法核对；且 PA-19 里 LSV2 即「空/无效实现、落到初值 0」的桩 | **暂缓（非范围问题，缺一手规范/样本）** |
| Euromap 63/77 | 文件接口 / OPC UA | 规范公开但实现差异大，无样本 | 原「明确不做」→ **ADR-0014 修订：经进程外驱动 SDK 接入（63 ext / 77 opcua）** |

> 盘点结论：**当前环境下 R5 里唯一能诚实推进的，是「占位骨架」而不是「codec」**。骨架的价值是显式占位 + 明确失败信息，不是采集能力。

---

## 3. 子轮 5c：KUKA 骨架

### 3.1 交付

- `internal/driver/kuka`：`Meta` 声明主站、`tcp` 承载、`symbol` 寻址、读能力 supported（过一致性套件）、写/订阅/浏览等 unsupported；`Open` 一律返回 `ErrUnsupported` 并说明「缺一手来源、请改用 KUKA 的 OPC UA 路径或提供所选变体的一手规范与样本」。**无 codec、无 sim、无 CLI、无 example**——刻意不伪造金帧。
- `pointtable.PolicyFor("kuka")` = `WidthNone + AllowSymbol`：最保守的纯符号占位，让配置校验不误伤；具体寻址语义待规范确认。
- `runtime.RegisterBuiltins` 注册 `kukadrv.New()`（注册冒烟 `TestRegisterBuiltinsKuka`）；`TestDriversConform` 覆盖 `kuka` 子用例。
- 测试：`TestMeta`（骨架能力声明）+ `TestOpenUnimplemented`（Open 必须明确失败）。

### 3.2 诚实边界

- README / docs/00 / CHANGELOG 对应项标「⚠️ 骨架（缺一手来源）」，**不标 ✅**。
- `Read=supported` 只是过一致性套件的最小声明，**不代表已实现编解码**；真正的采集能力为零，直到某条 KUKA 协议变体的一手规范或样本到手。

---

## 4. 后续子轮（按范围文档 + 证据分档收口）

> **范围底线（2026-12-07 核实）**：项目权威范围文档 `docs/02-synthesis/04-protocol-catalog.md` §643
> 有一份**「明确不做」**清单——PROFINET IO、PROFIBUS、CANopen、CC-Link、**FOCAS**、DALI、LonWorks、
> **DDS**、**EtherCAT**、HART、GB/T 28181、**Euromap**、Matter、LoRaWAN、OCPP、Redfish。理由是它们需
> 专用硬件 / 厂商授权 / 非工业场景，需要时走「进程外驱动 SDK」由合作方实现（ADR-0006）。
> **本 ADR 早先把 5d(FANUC/FOCAS)、5g(Euromap) 列为「待做子轮」，与该范围文档矛盾**——按范围诚实
> 收口，把它们从 R5 排期里移出（不是「暂缓待证据」，而是「范围明确不做」）。下表据实更新。
>
> **⚠️ 2026-12-08 更新（ADR-0014）**：用户随后**明确选择扩范围**并接受厂商授权/法律风险，FOCAS、
> Euromap 已从「明确不做」改为**「经进程外驱动 SDK 接入」**（`ext`，vendor codec 由合作方实现）。
> 下表 5d/5g 的「明确不做」结论**以此为准被 ADR-0014 修订**——保留原文以存决策轨迹，但以 ADR-0014 为现行结论。

| 轮次 | 内容 | 状态 | 依据 |
|---|---|---|---|
| ~~R5-5d~~ | ~~FANUC 可行子集（FOCAS）~~ | **明确不做（超范围）** | FOCAS 在 §643「明确不做」清单：厂商闭源 Windows DLL、需签 NDA，与「Go/零 CGO/零依赖」直接冲突；如需走合作方进程外驱动 SDK |
| ~~R5-5g~~ | ~~Euromap 63 / 77~~ | **明确不做（超范围）** | Euromap 在 §643「明确不做」清单：规范实现差异大、需专用场景；如需走进程外驱动 SDK |
| R5-5f | 海德汉 LSV2 | **暂缓（非范围问题，是证据问题）** | 不在「明确不做」清单，但 PA-19 中 LSV2 在参考对象里即「空/无效实现、落到初值 0、不报错」，仓库唯一参考本身是桩；无一手规范/样本可逐字节核对，故不写 codec、不伪造 |
| R5-5e | 安川 MEMOBUS 配置式 profile | **✅ 已完成（配置式 profile，见 ADR-0013）** | 承载为标准 Modbus，映射由 `labels.areas` 现场给出，标 ⚠️、非真机验证、不标 ✅ |

> 每轮独立走「设计 → 计划 → 实现 → 验收 → 提交」闭环；证据档沿用 ADR-0009 §3.5 的 A/B/C 分档。
> 收口后 **R5 在项目范围内已收尾**：5a ✅(ABB RWS，文档核实)、5c ⚠️(KUKA 骨架)、5e ⚠️(安川 profile)
> 三项；5d/5g 明确不做、5f 暂缓。三者若要推进，需先修订范围文档并经合作方授权（见 ADR-0006）。

---

## 5. R5 收尾结论（2026-12-08）

R5（机器人 / 机床南向协议）在本轮按项目范围与证据分档**诚实收尾**，最终账：

| 子轮 | 对象 | 结论 | 标记 |
|---|---|---|---|
| R5-5a | ABB RWS 只读状态核心 | 依据官方文档落地；HTTP 回环自洽，**未经真机**、暂不支持写 | ⚠️（文档核实，不标 ✅） |
| R5-5c | KUKA 骨架 | 无一手帧规范，只出明确失败的骨架（`Open`→`ErrUnsupported`），不伪造 codec | ⚠️（骨架，不标 ✅） |
| R5-5e | 安川 MEMOBUS 配置式 profile | 承载为标准 Modbus，映射由 `labels.areas` 现场给出；TCP 回环自洽，**未经真机** | ⚠️（不标 ✅，见 ADR-0013） |
| ~~R5-5d~~ | ~~FANUC/FOCAS~~ | 原判「范围明确不做」（Windows DLL / 厂商授权，§643）→ **ADR-0014 已修订为：经进程外驱动 SDK 接入** | ⚠️（ext 接入面，codec 合作方侧、未验证） |
| R5-5f | 海德汉 LSV2 | **暂缓**：仓库唯一参考（PA-19）即桩，无一手规范/样本可核对 | ⏸️（证据问题，非范围问题） |
| ~~R5-5g~~ | ~~Euromap~~ | 原判「范围明确不做」（§643）→ **ADR-0014 已修订为：经进程外驱动 SDK 接入（77 用 opcua）** | ⚠️（ext 接入面，codec 合作方侧、未验证） |

**诚实底线**：以上没有任何一项标 ✅——唯一在真机上验证过的是通用 Modbus 栈，而 ABB/安川/KUKA 的
厂商侧映射都没经真机确认。**FOCAS/Euromap 的「明确不做」结论已由 ADR-0014 修订为「经进程外驱动
SDK 接入」**（用户明确扩范围并接受授权风险）；但即便改走 ext，vendor codec 仍需由持授权 SDK 的
合作方在其 guest 进程实现、对真机验证，本仓库不内置、不标 ✅。
