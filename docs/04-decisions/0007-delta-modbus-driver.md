# ADR-0007｜台达 Delta 驱动：Modbus 原生路径复用现有主站栈，不新写 codec

- **状态**：已决定（Accepted）——R1 台达 Delta Modbus 驱动已落地并验证
- **决策日期**：2026-12-05
- **决策者**：架构组
- **影响范围**：`internal/driver/delta/`（新包：驱动 profile）、`internal/sim/delta/`（新包：内置从站）、`cmd/uic/deltaread.go`（新自检 CLI）、`internal/runtime/runtime.go`（`RegisterBuiltins` 注册）、`README.md`（品牌支持表 `❌→✅`）、`CHANGELOG.md`
- **相关文档**：`docs/03-product/04-driver-sdk-spec.md`（驱动契约）、`docs/01-project-analysis/PA-analysis-competitor-gateways.md`（南向缺口盘点）、ADR-0001（零 CGO / 单二进制 / 三平台交叉编译）、ADR-0004/0005（依赖）

---

## 1. 决策摘要

五句话：

1. **R1 缺口实现选「台达 Delta」打样**：它是缺口清单里唯一**真·Modbus 原生**的品牌（DVP/AS/AH 全系串口 RTU/ASCII + 网口 TCP 均为标准 Modbus），能直接复用 `internal/codec/modbus`，**不新写任何编解码**。
2. **新驱动 = 带 Delta 默认参数的 Modbus 主站 profile**，不是新协议栈。`internal/driver/delta` 只承载三件 Delta 特有而 Modbus 通用栈不默认的事：**出厂串口参数（7 数据位 / even 校验 / ASCII 或 RTU）**、**寄存器区到 Modbus 四区的地址映射**、**X/Y 区八进制编号**。
3. **复用而非复制**：driver 内部委托既有 `modbus` master 完成帧编解码与事务，自身只做「点表地址 → Modbus 地址」的翻译与默认参数。这样 Delta 与 Modbus 主站共享全部金帧测试与边界纪律，避免两套 Modbus 实现漂移。
4. **sim 复用 modbus slave + Delta 映射**：`internal/sim/delta` 起一个标准 Modbus 从站，但把 Delta 软元件区（D/M/X/Y/S/T/C/R）映射回 Modbus 四区，使主站读 Delta 地址 == 读标准从站，端到端回环。
5. **刻意边界**：只做 **Modbus 主站（serial RTU/ASCII + TCP）**；不做 Delta 的 EtherNet/IP 适配器、CANopen、DeviceNet、PROFINET——那些是另一套技术栈，需要时另立驱动。

一句话理由：

> 缺口 15 个 PLC 品牌里，台达是唯一「套现有 Modbus 主站就能接入、且不需要任何新 codec」的。先做它，能以最小风险跑通「一个新品牌从 profile → sim → CLI → 测试 → README 更新」的完整交付闭环，为后续「需私有 codec 的国产 PLC」建立模板。

---

## 2. 背景：为什么先做台达，以及「先易后难」的真实难度分布

### 2.1 缺口的真实构成（调研参考实现后修正）

原始假设是「先做 Modbus 兼容类（如富士/信捷/丰炜）」。查证厂商手册与参考实现（HSL、Snet 协议族、EMQX Neuron、NeoIndustrial）后，修正为：

| 类别 | 品牌 | 实情 | 本轮是否做 |
|---|---|---|---|
| **真·Modbus 原生** | **台达 Delta** | 标准 Modbus RTU/ASCII/TCP，无私有帧 | ✅ R1 |
| 有私有协议，Modbus 仅兜底 | 信捷 Xinje（InternalNet）、汇川 Inovance（EasyNet/ComputerLink）、丰炜 Facon（Vigor/MC 1E）、永宏 Fatek（FBs）、基恩士 Keyence（KV）、麦格米特 | 需新写 codec | 后续轮次 |
| 机器人/机床 | ABB/KUKA/FANUC/安川/现代/UR/海德汉/Euromap | 多为 HTTP/Socket 私有，风险最高 | 后续轮次 |
| 真·Modbus 原生（次优先） | 维控 WeCon | Snet 标 ModbusTCP/RTU | R2 候选 |

结论：缺口里「易」只有一格——台达。其余国产 PLC 即便能走 Modbus 兜底，其**原生私有协议**仍需自研，不能算「易」。这决定了 R1 必须是台达，而不是笼统的「Modbus 兼容类」。

### 2.2 被触碰的硬约束

| 约束 | 来源 | 本决策如何处置 |
|---|---|---|
| 零 CGO、单二进制、三平台交叉编译 | ADR-0001 | 复用纯 Go `modbus` codec，不引入依赖；`go.mod` 不变 |
| 依赖有限且可枚举 | ADR-0004/0005 | **不新增依赖**（连第三方都用不上，纯标准库） |
| 驱动契约稳定 | driver-sdk-spec | 新驱动实现既有 `driver.Driver`，不改 SDK 契约 |
| 测试纪律（金帧 + 变异体 + 回环） | 仓库惯例 | 复用 modbus 金帧 + 新增 Delta 地址映射测试 |

---

## 3. 台达 Delta 的协议事实（来自官方手册，本次已查证）

### 3.1 承载与出厂参数（关键坑）

- **串口**：DVP 系列 COM 口出厂为 **Modbus ASCII，7 数据位，偶校验（even）**——与 Mewtocol（8 数据位 / 奇校验）**相反**。手册明确点名单写 8/N/1 会「能发不能收」且不报错。这是接入台达**最容易踩的坑**，driver 默认值必须按此。
- **网口**：DVP-SE / AS / AH 网口 CPU 作 Modbus TCP Server，端口 **502**，标准 MBAP 帧，无 CRC。
- **透传**：串口服务器把 RTU 帧透传 TCP 时**不是** Modbus TCP（RTU 带 CRC 走 TCP ≠ MBAP），混用即连接失败。driver 的 serial-tcp 透传路径必须走 RTU-over-TCP，与 modbus 的 TCP 路径分开。

### 3.2 功能码

标准 Modbus FC：01/02/03/04（读）、05/06/15/16（写）。与现有 `modbus` codec 已支持的功能码一致，**无需扩展**。

### 3.3 软元件区 ↔ Modbus 四区映射

| 台达区 | 含义 | Modbus 区 | 备注 |
|---|---|---|---|
| D | 数据寄存器 | holding（4X, FC3/6/16） | 字区，可读写 |
| R | 文件寄存器 | holding | 字区 |
| M | 内部线圈 | coil（0X, FC1/5/15） | 位区，可读写 |
| S | 辅助继电器 | coil | 位区 |
| T / C | 定时器/计数器 | coil（触点）+ holding（当前值） | 触点位读、当前值字读 |
| X | 输入 | discrete（1X, FC2） | 位区，**八进制编号** |
| Y | 输出 | coil（0X） | 位区，**八进制编号** |

**八进制坑**：X/Y 区按八进制编号（X10 = 十进制 8）。点表按十进制写、设备按八进制解释是台达/信捷系共有的经典错位源。**driver 的明确决策：点表地址一律按十进制书写，`delta` 地址解析层把「字地址」当作十进制处理，并在帮助文本里警告 X/Y 的八进制语义**——即用户写 `x:8` 表示第 9 个输入点（线上八进制 `X10`）。这样与平台其余驱动的十进制偏移语义一致，避免「点表也按八进制写」造成跨平台偏移语义分叉。越界八进制位（如 `x:8` 已含八进制语义则拒绝）在解析时校验。

### 3.4 字序

32/64 位点在字间的排列由点表 `ByteOrder` 决定（ABCD/CDAB/BADC/DCBA），与现有 model 一致，driver 不额外规定，避免与平台统一语义打架。

---

## 4. 方案形态

### 4.1 分层（复用现有栈）

```
cmd/uic/deltaread.go ─────► 自检 CLI（连 Delta 从站读点）
        │
internal/driver/delta/ ─────► Delta profile：默认参数 + 地址映射，委托 modbus master
        │                       （不实现新 codec）
internal/sim/delta/ ─────────► Delta 从站：modbus slave + Delta 区映射
        │
internal/codec/modbus/ ─────► 既有编解码（复用，不改）
```

### 4.2 driver 职责边界

| 做 | 不做 |
|---|---|
| Delta 出厂串口默认参数（7E1 / ASCII，可覆盖） | 新写任何帧编解码 |
| 点表「区名+地址」→ Modbus 功能码+地址翻译 | EtherNet/IP / CANopen / DeviceNet |
| X/Y 八进制编号处理 | Delta 私有「PLC Link」协议 |
| 能力声明（Read/Write/MultiRead/BitAccess） | 订阅 / 浏览（诚实 unsupported） |
| 自检 CLI + 回环 sim | |

### 4.3 关键抽象与接口

- `delta.Driver` 实现 `driver.Driver`，`Meta.ID = "delta"`，角色 master，传输 serial/tcp，寻址 `AddressRegister`。
- 内部持有一个 `modbus` master 连接（复用其 `Open/Read/Write/Close`），仅在地址构造阶段注入 Delta 映射。
- 地址解析走 `model.Address{Kind: AddressRegister, Area, Offset, Length, Bit}`——与现有 model 完全一致，无需扩展 model。

### 4.4 地址映射表（driver 内常量）

以 `area` 字符串为键（`d`/`r`/`m`/`s`/`t`/`c`/`x`/`y`），值为 `{modbusArea: holding|input|coil|discrete, octal: bool}`。解析函数把 `(area, offset, bit)` 翻成 `model.MappingArea + offset`（`internal/model` 已有 `MappingHolding/MappingCoil/...`）。X/Y 的八进制在解析时转十进制。

---

## 5. 测试与验收

### 5.1 测试清单（遵循仓库纪律）

| 层 | 测试 | 覆盖的坑 |
|---|---|---|
| 地址映射 | 表驱动：每个台达区 → 正确 Modbus 区/功能码 | T/C 触点 vs 当前值、X/Y 八进制 |
| 八进制 | `X10` → 线上地址 8；越界八进制位（如 `X18`）拒绝 | 八进制错位 |
| 出厂参数 | 默认 7E1/ASCII；配置可覆盖为 8N1/RTU | 7E1 坑 |
| 回环 | `delta` master 读 `sim/delta` 从站，各区读到预期值 | 端到端 |
| 自检 CLI | `uic deltaread` 对内置从站输出 | 冒烟 |
| 变异体 | 改地址映射表某区、改八进制处理 → 对应测试变红 | 守护映射 |

### 5.2 收尾仪式

- `CGO_ENABLED=0 go build ./... && go vet ./...`；`gofmt -l internal cmd tools` 为空。
- 受影响包 `TMPDIR=/tmp/opencode CGO_ENABLED=1 go test -race -count=1`。
- `GOOS=windows/amd64`、`GOOS=linux/arm64` 交叉编译通过。
- `make check` 全绿。
- README 台达行 `❌→✅`；CHANGELOG 记录。

### 5.3 验收标准（R1）

- 内置 Delta 从站 + 主站回环，`uic deltaread` 读回各软元件区预期值。
- 无新依赖、零 CGO、三平台交叉编译通过。
- README 与 CHANGELOG 同步更新。

---

## 6. 风险与缺口

| 风险 | 处置 |
|---|---|
| 手册未在本轮逐字核对全系列地址表（DVP vs AS vs AH 有差异） | R1 先锁 DVP 系列映射；AS/AH 差异在后续按系列参数化 |
| 透传 vs TCP 混淆 | 地址解析与连接类型分离；透传走 RTU-over-TCP 路径并测试 |
| 私有协议（EtherNet/IP 等）需求未覆盖 | 明确不在 R1；需要时另立驱动 ADR |
| 与 modbus 主站共享实现的漂移 | 复用而非复制，地址映射是 delta 独有、帧编解码单一来源在 modbus |

---

## 7. 后续轮次（排期，先易后难）

| 轮次 | 内容 | 形态 |
|---|---|---|
| **R1（本 ADR）** | 台达 Delta Modbus 主站 | 复用 modbus，新 profile |
| R2 | 维控 WeCon Modbus 原生；信捷 Modbus 映射路径 | 复用 modbus |
| R3 | 私有协议①：汇川 EasyNet/ComputerLink、丰炜 Vigor | 新 codec |
| R4 | 私有协议②：永宏 FBs、基恩士 KV、麦格米特 | 新 codec |
| R5 | 机器人/机床：ABB RWS → KUKA → FANUC → 安川 → 海德汉 → Euromap | HTTP/Socket 私有 |
| R6 | 其余（横河/山武/理化/施耐德/通用电气/丰田/现代/UR）按资料可得性 | 文档逆向 |

> 每轮独立走「设计 → 计划 → 实现 → 验收 → 提交」闭环；本 ADR 只锁定 R1，后续轮次各自立项。

---

## 8. 落地说明（R1 实现完成后补记）

实现与验证见 `docs/superpowers/plans/2026-12-05-delta-modbus-driver.md`。落地时核对源码后确认：本仓库 Modbus 主站按传输拆成 `modbus-tcp` / `modbus-rtu` / `modbus-ascii` 三个驱动，`modbus.Driver.Open` 拒绝 `serial`；故 `delta.Driver` 依 `Channel.Transport.Kind` 与 `Device.Labels["encoding"]`（`ascii` 默认 / `rtu` 可选）dispatch 到对应内层驱动，再委托其完成帧编解码与事务。

- **区名翻译**只改 `Address.Area`，`Offset`/`Bit`/`Length` 原样透传；X/Y 八进制仅作命名提示（`OctalLabel`），平台统一十进制点序。混合区读取由 `internal/planner` 按区拆 span，不会被塞进同一帧。
- **内置从站** `internal/sim/delta` 复用 `internal/sim/modbus`（本 ADR 落地时为其补了 `SetDiscrete`/`Discrete`），`uic deltaread` 提供现场自检（Modbus TCP）。
- **收尾验证**：`CGO_ENABLED=0 go build ./... && go vet ./...` 通过；`gofmt -l internal cmd tools` 干净；受影响包 `-race` 通过；`windows/amd64`、`linux/arm64` 交叉编译通过；`make check`（build+vet+fmt+race）全绿。
- README 品牌表台达行 `❌→✅`；CHANGELOG 记录（引用本 ADR）。
