# ADR-0012｜R5 后续对象的证据盘点与策略：KUKA 骨架（无一手帧源）

- **状态**：已接受（Accepted，2026-12-06）——子轮 5c（库卡 KUKA）以**驱动骨架**落地；FANUC/安川/海德汉/Euromap 待各自证据到手再逐项立项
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
| FANUC | FOCAS（Windows DLL）/ 部分 Ethernet | FOCAS 是 Windows-only DLL，与「Go/零 CGO」冲突；无公开帧规范 | 待选可行子集（避开 DLL） |
| 安川 Yaskawa | MEMOBUS / HSES | MEMOBUS 可经既有 Modbus 接入，但缺确认寄存器表 | 候选「配置式 profile」（复用 modbus，用户给地址表） |
| 海德汉 Heidenhain | LSV2 | PA-19 提及 pyLSV2 开源实现，但本环境无外网无法核对 | 待拿到规范/样本 |
| Euromap 63/77 | 文件接口 / OPC UA | 规范公开但实现差异大，无样本 | 待样本 |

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

## 4. 后续子轮（待证据到手再立项）

| 轮次 | 内容 | 触发条件 |
|---|---|---|
| R5-5d | FANUC 可行子集 | 找到避开 Windows-only DLL 的公开/半公开子集 |
| R5-5e | 安川 MEMOBUS 配置式 profile | 拿到（或用户现场提供）确认的寄存器表 | **已完成（配置式 profile，见 ADR-0013）**：承载为标准 Modbus，映射由 `labels.areas` 现场给出，标 ⚠️、不标 ✅ |
| R5-5f | 海德汉 LSV2 | 拿到规范/样本（可参照 pyLSV2 但需字节级核对） |
| R5-5g | Euromap 63 / 77 | 拿到实现差异样本 |

> 每轮独立走「设计 → 计划 → 实现 → 验收 → 提交」闭环；证据档沿用 ADR-0009 §3.5 的 A/B/C 分档。
