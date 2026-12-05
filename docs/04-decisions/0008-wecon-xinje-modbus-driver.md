# ADR-0008｜R2 驱动：维控 WeCon + 信捷 Xinje（复用 Modbus 主站栈，区映射带基准偏移）

- **状态**：已决定（Accepted）——R2 维控 WeCon + 信捷 Xinje Modbus 驱动已落地并验证
- **决策日期**：2026-12-05
- **决策者**：架构组
- **影响范围**：`internal/driver/wecon/`（新包）、`internal/driver/xinje/`（新包）、`internal/sim/wecon/`（新包）、`internal/sim/xinje/`（新包）、`cmd/uic/weconread.go` + `xinjeread.go`（新自检 CLI）、`internal/runtime/runtime.go`（`RegisterBuiltins` 注册）、`README.md`（品牌支持表 `❌→✅`）、`CHANGELOG.md`
- **相关文档**：ADR-0007（R1 Delta，复用 modbus 的模板与本 ADR 的排期来源）、`docs/03-product/04-driver-sdk-spec.md`（驱动契约）、`docs/01-project-analysis/PA-analysis-competitor-gateways.md`（南向缺口盘点）

---

## 1. 决策摘要

R2 落地**两个**品牌驱动：**维控 WeCon** 与 **信捷 Xinje**。两者的串口（Modbus RTU/ASCII）与网口（Modbus TCP，端口 502）都是**标准 Modbus**，因此都**复用 `internal/driver/modbus`**、**不新写任何帧编解码**。与 R1 台达不同，两者的「软元件区 → Modbus 四区」**不是恒等映射**：

- **维控**：每个软元件区有一个**基准偏移**（base offset），`Modbus 地址 = base + 十进制点序`。例：`M100`→线圈 4196（base 4096）、`D100`→保持寄存器 4196、`X10`（八进制）→57352（base 57344 + 8）、`Y0`→61440。
- **信捷**：`M/D` 恒等，但 `X/Y/S` 有基准偏移，且 **X/Y/S 的 base 随系列不同**（XC 一套、XD/XL 另一套），需一个**系列选择器**。

> 本 ADR 只锁定 R2 两个品牌的核心 Modbus 映射路径。维控的私有「WECON PLC Protocol」与信捷的私有「InternalNet」**不在 R2**——它们的原生私有协议留待 R3+（新写 codec）。信捷的 XD/XL 扩展模块地址（`X10000…`）与维控网关的 WTGNet 重定基路径同理不在 R2。

---

## 2. 背景：为什么 R2 是「带基准偏移的 Modbus profile」，而非 R1 的翻版

### 2.1 R1 与 R2 的结构差异

R1 台达的 `Delta` 区映射是**恒等**的：D0→holding 0、M0→coil 0、X0→discrete 0，`offset` 数值不改，只换 `Area` 名。R2 的两个品牌**不是恒等**——厂商把软元件散布到 Modbus 地址空间的高段（为私有协议与系统区留位），主站必须**加基准偏移**才能命中正确寄存器。这直接推翻了「直接照抄 delta 的 area.go」的做法，是 R2 必须先写 ADR 的原因。

### 2.2 查证到的协议事实（本次已核对一手来源）

来源：维控官方 WIKI（`docs.we-con.com.cn` Modbus 分区表）、Snet 协议仓 `Snet.WeCon`、信捷官方《以太网通讯用户手册》XD3E/XD/XL/XG Modbus 对照表、EMQX Neuron XINJE 驱动、采集框架逆向文档（`aiot.do`）。多方交叉一致。

**维控 WeCon（Snet 原生驱动约定，`WeCon_Lx5v` 映射）**

| 区 | 含义 | Modbus 区 | base 偏移 | 说明 |
|---|---|---|---|---|
| M | 内部线圈 | coil | +4096 | 字/位双同号：M→coil、D→holding 同 base |
| D | 数据寄存器 | holding | +4096 | |
| S | 状态线圈 | coil | +49152 | |
| T（触点） | 定时器线圈 | coil | +0 | 与当前值不同 base |
| T（当前值） | 定时器寄存器 | holding | +61440 | |
| C（触点） | 计数器线圈 | coil | +1536 | |
| C（当前值） | 计数器寄存器 | holding | +62464 | |
| X | 输入 | discrete | +57344 | **八进制点序**（X10→+8） |
| Y | 输出 | coil | +61440 | **八进制点序** |
| R | 文件寄存器 | holding | +32768 | 字区 |

- 承载：标准 Modbus FC1/2/3/4/5/6/15/16；TCP 端口 502、站号 1；RTU 默认 9600-8-N-1、站号 1。
- T/C 是「同号双区」：触点读走 coil（FC1）、当前值读走 holding（FC3），由数据类型（Bool vs 字）区分，与台达一致。

**信捷 Xinje（系列相关，R2 锁 XC + XD/XL 两套）**

| 区 | 含义 | Modbus 区 | base（XC） | base（XD/XL） |
|---|---|---|---|---|
| M | 内部线圈 | coil | 0（恒等） | 0（恒等） |
| D | 数据寄存器 | holding | 0（恒等） | 0（恒等） |
| S | 状态线圈 | coil | 20480 | 28672 |
| X | 输入 | discrete | 16384 | 20480 |
| Y | 输出 | coil | 18432 | 24576 |

- 承载：标准 Modbus RTU/ASCII（串口）；以太网机型作 Modbus TCP Server，端口 502。
- X/Y **八进制点序**（Y10→+8）；S 十进制。
- 系列选择器默认 `XD`；XC 机型必须显式选 `XC`，否则读错段（不报错）——与维控「系列不匹配读错点不报错」同类坑。

### 2.3 被触碰的硬约束

| 约束 | 来源 | 本决策如何处置 |
|---|---|---|
| 零 CGO、单二进制、三平台交叉编译 | ADR-0001 | 复用纯 Go `modbus` codec，不引入依赖；`go.mod` 不变 |
| 依赖有限且可枚举 | ADR-0004/0005 | **不新增依赖**（纯标准库） |
| 驱动契约稳定 | driver-sdk-spec | 新驱动实现既有 `driver.Driver`，不改 SDK 契约；**扩展 `model.Address` 的 offset 语义为「厂商点序」**，见 §4.3 |
| 测试纪律（金帧 + 变异体 + 回环） | 仓库惯例 | 复用 modbus 金帧 + 新增 base 偏移/系列映射测试 |

---

## 3. 方案形态

### 3.1 分层（复用现有栈，与 R1 同构）

```
cmd/uic/weconread.go / xinjeread.go ──► 自检 CLI（连各自从站读点）
         │
internal/driver/wecon/  xinje/ ──────► 品牌 profile：默认参数 + 区→{Modbus区, base, 八进制}，委托 modbus master
         │                                 （不实现新 codec）
internal/sim/wecon/  xinje/ ──────────► 品牌从站：modbus slave + 预置高位段软元件
         │
internal/codec/modbus/ ───────────────► 既有编解码（复用，不改）
```

### 3.2 driver 职责边界

| 做 | 不做 |
|---|---|
| 品牌出厂串口默认参数（维控 8N1/9600；信捷 8N1/9600【推断】） | 新写任何帧编解码 |
| 点表「区名+偏移」→ Modbus 区名 + 基准偏移翻译 | 维控私有「WECON PLC Protocol」 |
| X/Y 八进制点序解析 | 信捷私有「InternalNet」 |
| 信捷系列选择（XC / XD-XL） | 扩展模块地址（X10000…）/ 维控 WTGNet 网关重定基 |
| 能力声明（Read/Write/MultiRead/BitAccess） | 订阅 / 浏览（诚实 unsupported） |
| 自检 CLI + 回环 sim | |

### 3.3 关键抽象：区描述子（区别于 R1 的纯 Area 映射）

R1 的 `areaTable` 值是 `model.MappingArea`（纯区名）。R2 改为**区描述子**：

```
type areaSpec struct {
    area   model.MappingArea // 目标 Modbus 四区
    base   int              // 基准偏移：Modbus 索引 = base + 十进制点序
    octal  bool             // X/Y：点序按八进制解析
}
```

- **维控**：`Lookup(area)` 直接返回 `areaSpec`（单张表）。
- **信捷**：`Lookup(area, series)`——`series ∈ {xc, xd}`，M/D 恒等（base 0、octal false），X/Y/S 按系列取 base、X/Y octal true。
- 翻译：`Modbus 索引 = base + parseOffset(offset, octal)`；`Area = areaSpec.area`。`Bit`/`Length` 透传。

### 3.4 点序八进制解析（沿用 R1 决策）

沿用 ADR-0007 §3.3：**点表地址一律按十进制书写**，X/Y 的 `offset` 是十进制点序，`octal=true` 只影响 `OctalLabel` 显示对照（offset 8 → 线上 `X10`）与文档提示，**不改 offset 数值**。这与维控/信捷手册「X10 = 第 9 个点 = 十进制 8」一致，且跨平台偏移语义统一。

### 3.5 混合区与批读

维控 M 段止于 base 12096、S 段起于 base 49152，段间不连续；信捷同理（M 0–7999、S 2 万+）。**跨区批量读会被 modbus 拒绝（mixed areas in one span）**，由 `internal/planner` 按 `Address.Area` 拆 span 上游处理（planner.go:46-66），与 R1 同。自检 CLI 按区分 span。

---

## 4. model 影响

`model.Address` 已有 `Area/Offset/Bit/Length`，足以承载「厂商点序」语义（Offset = 品牌点序，翻译在驱动层完成）。**不扩展 model**。信捷系列通过 `Device.Labels["series"]` 传入（与维控/台达用 `Labels["encoding"]` 传串口编码同一机制），默认 `XD`。

---

## 5. 测试与验收

### 5.1 测试清单（遵循仓库纪律）

| 层 | 测试 | 覆盖的坑 |
|---|---|---|
| 区映射（维控） | 表驱动：每个区 → 正确 {Modbus区, base}；M100→4196、X10→57352、D100→4196 | base 偏移、X/Y 八进制 |
| 区映射（信捷） | XC 与 XD/XL 两套：M/D 恒等、X/Y/S 按系列取 base；Y10→base+8 | 系列差异、八进制 |
| 八进制 | `OctalLabel`：offset 8 → "X10"；越界八进制位拒绝 | 八进制错位 |
| 出厂参数 | 默认 8N1/9600；配置可覆盖 | 出厂坑 |
| 回环 | `wecon`/`xinje` master 读各自 sim 从站，高位段软元件读到预期值 | 端到端 |
| 自检 CLI | `uic weconread`/`xinjeread` 对内置从站输出 | 冒烟 |
| 变异体 | 改某区 base、改信捷系列默认、改八进制处理 → 对应测试变红 | 守护映射 |

### 5.2 收尾仪式

- `CGO_ENABLED=0 go build ./... && go vet ./...`；`gofmt -l internal cmd tools` 为空。
- 受影响包 `TMPDIR=/tmp/opencode CGO_ENABLED=1 go test -race -count=1`。
- `GOOS=windows/amd64`、`GOOS=linux/arm64` 交叉编译通过。
- `make check` 全绿。
- README 维控/信捷行 `❌→✅`；CHANGELOG 记录（引用本 ADR）。

### 5.3 验收标准（R2）

- 内置 WeCon/Xinje 从站 + 主站回环，高位段软元件读到预期值；`uic weconread`/`xinjeread` 读回各区预期值。
- 无新依赖、零 CGO、三平台交叉编译通过。
- README 与 CHANGELOG 同步更新。

---

## 6. 风险与缺口

| 风险 | 处置 |
|---|---|
| 维控 LX3V/LEO 与 LX5V 分区一致性未逐字核对（Snet 文档标注 LX5V 有源码证据、其余一致性【推断】） | R2 先锁 LX5V（维控）与 XC/XD-XL（信捷）核心映射；其它系列按手册差异后续参数化 |
| 信捷 XC vs XD/XL base 不同，选错系列读错点且不报错 | `series` 显式选择器 + Meta 声明 + README/CLI 警告；默认 XD，XC 必须显式 |
| 扩展模块/网关重定基路径未覆盖 | 明确不在 R2；需要时另立驱动 ADR |
| 与 modbus 主站共享实现的漂移 | 复用而非复制，帧编解码单一来源在 modbus |
| 维控出厂串口参数（8N1）为查证推断 | README/CHANGELOG 标注【推断】，配置可覆盖；实测以设备为准 |

---

## 7. 后续轮次（承接 ADR-0007 §7 排期）

| 轮次 | 内容 | 形态 |
|---|---|---|
| R1（已完成） | 台达 Delta Modbus 主站 | 复用 modbus，恒等区映射 |
| **R2（本 ADR）** | 维控 WeCon Modbus 原生 + 信捷 Modbus 映射路径 | 复用 modbus，**带基准偏移** |
| R3 | 私有协议①：汇川 EasyNet/ComputerLink、丰炜 Vigor、维控 WECON 私有协议、信捷 InternalNet | 新 codec |
| R4 | 私有协议②：永宏 FBs、基恩士 KV、麦格米特 | 新 codec |
| R5 | 机器人/机床：ABB RWS → KUKA → FANUC → 安川 → 海德汉 → Euromap | HTTP/Socket 私有 |
| R6 | 其余（横河/山武/理化/施耐德/通用电气/丰田/现代/UR）按资料可得性 | 文档逆向 |

> 每轮独立走「设计 → 计划 → 实现 → 验收 → 提交」闭环；本 ADR 只锁定 R2。

---

## 8. 落地说明（R2 实现完成后补记）

实现与验证见 `docs/superpowers/plans/2026-12-05-wecon-xinje-modbus-driver.md`。落地时核对一手来源（维控官方 WIKI + Snet `Snet.WeCon` 驱动、信捷官方《以太网通讯用户手册》XD3E/XD/XL/XG 对照表、EMQX Neuron XINJE 驱动）后确认 ADR-0008 §2.2 的区表与基准偏移：

- **区描述子取代 R1 的纯 Area 映射**：两品牌的软元件→Modbus 不是恒等，改为 `{Modbus 区, base, octal}`；`Modbus 索引 = base + 十进制点序`（维控 M/D base 4096、X 八进制 base 57344、Y base 61440；信捷 X/Y/S base 随系列 XC/XD-XL，M/D 恒等）。信捷系列经 `Device.Labels["series"]`（默认 XD）选表。
- **复用而非复制**：driver 仍委托 `internal/driver/modbus` 的 tcp/rtu/ascii 三驱动做帧编解码与事务；`areaSpec.IsBits()` 供 CLI 选数据类型。`areaSpec` 为包内私有，故暴露 `IsBits()` 而非直接读 `area` 字段（供 `package main` 的 CLI 使用）。
- **回环按区分 span**：维控/信捷各软元件区落不同 Modbus 区，`internal/planner` 按区拆 span 上游处理；自检 CLI 用内置从站（`internal/sim/{wecon,xinje}`，复用 `internal/sim/modbus`，size 65536 覆盖高位 base）+ 真实 TCP 端到端回环，信捷含 XD/XC 两系列用例。
- **收尾验证**：`CGO_ENABLED=0 go build ./... && go vet ./...` 通过；`gofmt -l internal cmd tools` 干净；受影响包 `-race` 通过；`windows/amd64`、`linux/arm64` 交叉编译通过；`make check`（build+vet+fmt+race）全绿，全量 `go test ./...` 136 包全 `ok`（`opcuaserver` 的 `TestConnLimitRejectsBeyondMax` 为既有 flaky 日志捕获用例，与 R2 无关，单独重跑 8/8 通过）。
- README 维控/信捷行 `❌→✅`；CHANGELOG 记录（引用本 ADR）。私有 WECON 协议 / InternalNet 不在 R2，留待 R3+。
