# ADR-0014｜R5 扩范围：FOCAS / Euromap 经**进程外驱动 SDK** 接入（合作方实现 vendor codec）

- **状态**：已接受（Accepted，2026-12-08）——修订范围文档 `04-protocol-catalog.md` §643：FOCAS、Euromap 由「明确不做」改为「经进程外驱动 SDK 接入」
- **决策日期**：2026-12-08
- **决策者**：架构组（经项目方明确选择「扩范围实现 FOCAS/Euromap」并接受厂商授权/法律风险后）
- **影响范围**：`docs/02-synthesis/04-protocol-catalog.md`（§643 范围修订、FOCAS/Euromap 行、合计与图例）、`internal/pointtable/address.go`（`focas`/`euromap` 地址策略）、`docs/03-product/05-vendor-driver-guest.md`（新：合作方 guest 撰写指南）、README / docs/00 / 能力矩阵 / CHANGELOG
- **相关文档**：ADR-0006（进程外驱动 RPC，本 ADR 直接复用其 `ext` 机制）、ADR-0011/0012（R5 收尾；本 ADR 推翻其中「FOCAS/Euromap 明确不做」的结论）、ADR-0001（零 CGO/单二进制/可交叉编译）、`docs/03-product/04-driver-sdk-spec.md`

---

## 1. 决策摘要

1. **范围修订**：FOCAS 与 Euromap 从 `04-protocol-catalog.md` §643 的「**明确不做**」清单移出，改为「**经进程外驱动 SDK（ADR-0006 的 `ext` 通道）由合作方实现 vendor codec**」。其余（PROFINET/ PROFIBUS/ EtherCAT/ DDS/ GB-T 28181/ …）仍明确不做。
2. **本仓库不内置 FOCAS / Euromap 的 codec**。原因不是懒，是硬约束：
   - **FOCAS** 是 FANUC 的 **Windows-only DLL（`Fwlib32.dll`）**，调用它必须 CGO + Windows + 厂商授权。这与 ADR-0001 的「零 CGO / 单二进制 / 三平台交叉编译」正面冲突。
   - **Euromap 63** 是文件交换接口，但仓库/本环境**没有官方 63.1 DTD 或真实样本**（PA-19 里的 63 实现是「空/无效、落到初值 0」的桩）。凭记忆拼一个 XML schema 就是伪造规范。
3. **本仓库交付的是「接入面」**：`ext` 配置块（已有）承载 `protocol=focas|euromap`；点表策略（本 ADR 新增）；合作方 guest 撰写指南；一个可运行的**参考 guest**（后续子轮）。**vendor codec 本体（FOCAS DLL 封装、Euromap 63 文件处理器）由持授权 SDK 的合作方在他们那一侧的 guest 进程里实现**，经 net/rpc over UDS/TCP 与本进程通信。
4. **Euromap 77 无需新 codec**：它是 OPC UA 伴生规范，直接用既有 `internal/driver/opcua` 驱动（`protocol=opcua`，按 OPC UA 节点寻址）。
5. **诚实边界**：本仓库内**没有任何一处**声称「已实现 FOCAS/Euromap 采集」。进程外回环只证明「`ext` 接入面 + 参考 guest + RPC 契约」自洽，**不证明**任一真实 FOCAS/Euromap 设备可采——那必须由合作方在其持有厂商 SDK 的侧验证。因此 R5-5d/5g 在本仓库的标记是 **⚠️ ext 接入面（vendor codec 合作方侧、未验证）**，**不标 ✅**。

一句话理由：

> 用户明确要求扩范围做 FOCAS/Euromap，并接受了厂商授权/法律风险。但「零 CGO + 无厂商 DLL + 无 Euromap DTD」是物理事实，仓库内写不出真实的 vendor codec——硬写就是伪造。ADR-0006 的进程外驱动正是为这种「厂商 SDK 闭源」场景准备的：本仓库把**接入面做扎实**（配置、策略、文档、参考 guest、端到端测试），合作方在他们持有授权的进程里填 codec。于是「支持 FOCAS/Euromap」的真实含义是「**支持经合作方 SDK 接入**」，而不是「内置了 FOCAS/Euromap 编解码」。

---

## 2. 背景与约束

| 约束 | 来源 | 对本决策的约束 |
|---|---|---|
| 零 CGO / 单二进制 / 三平台交叉编译 | ADR-0001 | FOCAS DLL 无法进程内调用；只能用进程外 guest |
| 零第三方依赖 | ADR-0005 | 不引入 gRPC/protobuf；沿用 ADR-0006 的 net/rpc+gob |
| FOCAS 需 FANUC 授权 + Windows | 厂商 SDK | vendor 侧实现，本仓库不随包分发 DLL |
| Euromap 63 无官方 DTD/样本 | 本环境无外网 + PA-19 为桩 | 不在本仓库内硬编码 XML schema |
| 进程边界已存在 | ADR-0006 `internal/driverproc` + `Channel.Ext` | 直接复用，不新造传输 |

---

## 3. 设计（复用 ADR-0006，不新造机制）

### 3.1 接入形态

- 一条 `protocol: "focas"`（或 `"euromap"`）的通道，携带 `ext` 块：

  ```json
  {
    "id": "ch-focas",
    "protocol": "focas",
    "transport": { "kind": "tcp", "address": "192.168.0.10:8193" },
    "ext": { "command": ["C:/vendor/focas-guest.exe", "-driverproc"], "sha256": "<hex>" },
    "timeout": "3s"
  }
  ```

- `ext.command` 指向**合作方提供的、实现本 RPC 契约的任意可执行文件**（ADR-0006 明确支持「非 `uic` 的进程」）。主进程按需拉起、握手校验版本/驱动 ID、监督重启；驱动崩溃只影响该通道。
- 地址以**符号/不透明串**表达（`kind=symbol` 或 `object`/`file`/`register` 任一种），由合作方 guest 自行解释；点表层不推导宽度。

### 3.2 本 ADR 新增的代码/配置面

1. **`pointtable.PolicyFor("focas")` / `("euromap")`**：`WidthNone` + 允许 `register/symbol/object/file`。
   - 为什么 `WidthNone`：vendor guest 自定寻址，本端无从推断宽度，也不应强迫写 `length`（未知协议默认的 `WidthExplicit` 会强迫，容易误伤合法的符号点）。宽度校验交给 guest 在 `Open` 里做。
2. **点表策略测试**：钉住 `focas`/`euromap` 的 `d:...` 类型地址可通过导入（不再落到「未知协议」的 `WidthExplicit` 兜底而误报 `length is required`）。
3. **合作方 guest 撰写指南** `docs/03-product/05-vendor-driver-guest.md`：把 ADR-0006 的 wire 契约（`Handshake/Meta/Open/Read/Write/Probe/Close`、`WireError`、`Telemetry`、`ext` 配置、签名校验、UDS/TCP 令牌）与「怎么在合作方进程里包一个 FOCAS DLL / Euromap 文件处理器」写成可操作步骤。
4. **参考 guest（后续子轮 5d-ref）**：`testdata/vendorguest` 风格的最小 guest（模拟寄存器/文件交换），端到端证明 `ext` 路径对 `focas`/`euromap` 形态成立；作为合作方的克隆模板。**它是参考/仿真，不冒充真实 vendor codec。**

### 3.3 明确**不在**本仓库内

- FOCAS 的 `Fwlib32.dll` 封装（Windows/CGO/授权）。
- Euromap 63 的 XML DTD 解析器与 `.req/.res` 语义（需官方 63.1 规范或真实样本）。
- 任何「开箱即采某台 FANUC/注塑机」的承诺。

---

## 4. 子轮拆分

| 子轮 | 内容 | 形态 | 诚实标记 |
|---|---|---|---|
| R5-5d | FOCAS 接入面（本 ADR） | `ext` 配置 + `pointtable` 策略 + guest 指南 | ⚠️ ext 接入面；vendor codec 合作方侧、未验证 |
| R5-5d-ref（2026-12-08 完成） | 参考 vendor guest + 端到端测试 | `testdata/vendorguest`（仿真寄存器/符号内存）+ `vendorguest_e2e_test.go` | ⚠️ 参考/仿真，非真实 FOCAS |
| R5-5g | Euromap 63 接入面 | 同 5d（`ext`）；77 用 `opcua` 驱动 | ⚠️ ext 接入面；63 codec 合作方侧、未验证 |
| ~~旧结论~~ | ~~5d/5g 明确不做~~ | — | 本 ADR 推翻；改走 ext |

---

## 5. 验证（本 ADR 落地的子轮）

| 项 | 结果 |
|---|---|
| `pointtable.PolicyFor("focas")`/`("euromap")` 接受符号/对象/文件/寄存器地址，且不强迫 `length` | 单测钉住（`TestPolicyForFocasEuromap`） |
| 含 `protocol=focas`/`euromap`+`ext` 的示例配置通过 `config.Validate()` | `examples/focas-ext.json`、`examples/euromap-ext.json`，`TestExamplesAreValid` 通过 |
| 示例**实跑**（拉起 ext 子进程 + 采集） | `uic -check -check-ext` 握手退出 0；`uic -config` 实跑日志见 `vendorguest_open` → `device_state: collecting`（2026-12-08 验证） |
| `ext` 通道 + 非注册 protocol 通过校验 | 既有 `TestValidateExtChannel` 已覆盖 |
| 参考 guest 以 `protocol=focas` / `euromap` 拉起、握手、Open/Probe/Read/Write/Close 全链路 | `TestVendorGuestExtFocas` / `TestVendorGuestExtEuromap`（真实子进程 + net/rpc + gob） |
| `gofmt` / `go build ./...` / `go vet ./...` | 通过 |
| `make check` | 退出 0 |

> **进程外回环只证接入面自洽**：拉起合作方/参考 guest、走 RPC、读写、监督重启——证明的是**接入面**，不是真实 FOCAS/Euromap 协议行为。

---

## 6. 后果与风险

| 风险 | 处置 |
|---|---|
| gob 非跨语言：合作方若用 C++/C# 写 guest，需自行实现 gob 或加桥接 | 在 guest 指南里写明；若异构成硬需求，按 ADR-0006 §5 在不破坏契约前提加 JSON/自定义编解码 |
| FOCAS 需 Windows | `ext` 的 TCP 回退 + 令牌鉴权（ADR-0006 §4.5）已支持 Windows；FOCAS guest 在 Windows 上跑 |
| 厂商授权/再分发 | 本仓库不随包分发任何厂商 DLL；DLL 由合作方在授权下自行放置 |
| 「扩范围」被误读为「内置 codec」 | 文档全程用「经进程外驱动 SDK 接入 / vendor codec 合作方侧」，README 品牌行标 ⚠️ 并说明 |
| 推翻既有 ADR 结论 | 在 ADR-0011 §7 / ADR-0012 §4-§5 加「经 ADR-0014 修订」注记，避免读者被旧结论误导 |

---

## 7. 结论

FOCAS/Euromap 的「支持」在本项目里被精确定义为：**经 ADR-0006 的进程外驱动 SDK 接入，vendor codec 由持授权的合作方实现**。本仓库负责接入面做扎实、边界说清楚、参考 guest 可克隆——**不**、也**不能**在零 CGO/无授权的仓库内伪造 FOCAS 或 Euromap 的编解码。这是范围与诚实两条底线的交点。