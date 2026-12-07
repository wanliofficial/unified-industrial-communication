# ADR-0013｜抽取 `modbusprofile` 共享包并落地安川 MEMOBUS 配置式 profile

- **状态**：已接受（Accepted，2026-12-08）——子轮 5e（安川 Yaskawa MEMOBUS）以「配置式 profile」落地；机制抽进共享包 `internal/driver/modbusprofile`
- **决策日期**：2026-12-07 / 2026-12-08
- **决策者**：架构组
- **影响范围**：新增 `internal/driver/modbusprofile/`（共享包）、`internal/driver/yaskawa/`（新驱动）；重构 `internal/driver/megmeet/`（改为薄封装）；`internal/pointtable/address.go`（`megmeetAreas`/`megmeetBitless` → `modbusProfileAreas`/`modbusProfileBitless`，`PolicyFor` 加 `yaskawa`）；`internal/runtime/runtime.go`（注册）；README / docs/00 / CHANGELOG
- **相关文档**：ADR-0012（R5 KUKA 骨架 + 剩余对象证据盘点）、ADR-0010 §3.3（没有地址表就不猜）、ADR-0007/0008（台达/维控专用 profile）

---

## 1. 决策摘要

1. **安川 MEMOBUS 在协议层就是标准 Modbus**（RTU/ASCII/TCP）：与麦格米特是同一套「承载用 Modbus 栈、差异只在厂商寄存器映射」的机制。因此 5e **不新写 codec、不编造金帧**，而是复用 `internal/driver/modbus`（承载）。
2. **先抽共享包，再做安川**。麦格米特已实现的「厂商软元件区名 → Modbus 四区 + 地址基准 + 类型校验」约 200 行；直接复制给安川会让后续修 bug 改两遍、易漂移。故把机制抽进 `internal/driver/modbusprofile`，`megmeet` 与 `yaskawa` 各自只留「区名集合 + 展示用 Meta」做薄封装。
3. **仍然没有确认的地址表**：本仓库/本环境没有经确认的安川 MEMOBUS 寄存器映射表（区→区、base、是否八进制都缺一手依据）。按 ADR-0010 §3.3「没有地址表就不猜」，不内置任何默认 base，映射由设备 `labels.areas` 现场给出。故标 **⚠️（需现场地址表 / 非真机验证）**，**不标 ✅**。
4. `pointtable.PolicyFor` 的麦格米特白名单改为通用的 `modbusProfileAreas`/`modbusProfileBitless`，`case "megmeet", "yaskawa"` 共用。

一句话理由：

> 安川 MEMOBUS 与麦格米特是**同一个问题的两次出现**。第二次遇到时若不抽象，就是把已知的坑再踩一遍；抽成共享包后，两厂商只剩「区名集合 + 展示 Meta」两点真实差异，翻译/校验/翻译期错误文案只有一个事实源。诚实边界不变：承载是标准 Modbus（可靠），但厂商寄存器映射没一手表，标 ⚠️、不标 ✅。

---

## 2. 共享包 `internal/driver/modbusprofile` 的设计

### 2.1 职责边界

- **只翻译，不做 I/O**：真正的帧编解码、事务、批读、异常分类全部委托 `internal/driver/modbus` 的 tcp/rtu/ascii 三个驱动。
- **不内置任何厂商默认 base**：四个标准 Modbus 区（holding/input/coil/discrete）恒等映射（这是 Modbus 定义，非猜测）；厂商区名（d/r/m/s/x/y/t/c）必须由 `labels.areas` 声明，否则 `Open` 报错。

### 2.2 对外 API

| 符号 | 职责 |
|---|---|
| `AreaSpec{Area,Base,Octal}` | 一个软元件区落到 Modbus 的方式（目标四区 + 基准 + 八进制提示） |
| `ParseAreaTable(prefix, raw, aliases)` | 解析 `labels.areas`（`name=area:base[:octal]`，逗号/分号/换行分隔）；任何笔误报错不跳过 |
| `Lookup(table, area)` / `Keys(aliases)` / `OctalLabel(...)` | 查表 / 枚举区名 / 八进制显示标签 |
| `SpanTranslate(table, spans)` / `ReqTranslate(table, reqs)` | 批量读/写请求的区名 → Modbus 四区名 + base |
| `Driver`（`New(Options)`）/ `Conn` | 主站驱动 + 连接：`Open`（解析区表→校验点位→拨号内层→包翻译连接）、`Read`/`Write`/`Probe`/`Close` |
| `Options{Prefix,Aliases,Meta,Dial,Serial}` | 厂商只需给出：区名集合、展示 Meta、可注入的 TCP/串口点（测试用） |

### 2.3 关键行为（与原 megmeet 逐一对齐）

- **`Open` 在拨号前校验点位**（`checkPoints` + `checkType`）：把「配置错」与「链路不可达」分开——前者立刻报、后者才谈重试。仅校验启用点。
- **`checkType` 读/写共用**：位区（coil/discrete）只收 bool（位区的 bool 忽略 `address.bit`，按点寻址）；字区（holding/input）上的 bool 必须给位号（读整字取位）；数值量落位区直接拒。**先 `Lookup` 拿到目标区 spec 再判类型**——厂商区名能否落到字区/位区只有 `labels.areas` 知道，不能对原始区名做静态判断。
- **索引溢出**：`base+offset > 65535` 在翻译期报错，不静默回绕。
- **厂商专属只在两处**：`Aliases`（区名集合）与 `Meta`（能力声明 + 展示用配置项）。

---

## 3. 安川 Yaskawa（5e）落地

### 3.1 交付

- `internal/driver/modbusprofile/`：上述共享包 + 自身单元测试（区表解析、翻译、溢出、`openInner` 拒绝、真实 TCP 回环）。
- `internal/driver/yaskawa/`：`New()`/`NewWithDialer`/`NewWithSerial` 构造 `*modbusprofile.Driver`；`yaskawaAreas`（d/r/m/s/x/y/t/c）+ `yaskawaMeta()`（Meta 名称/描述标 ⚠️）；测试：`TestMeta`、`TestOpenRejects*`、`TestLoopbackRead/Write`。
- `internal/driver/megmeet/`：改为薄封装（`driver.go` 只留区名集合 + 三个 `New*`；`meta.go` 保留原厂商专属 Meta），删除原 `area.go`/`area_test.go`；翻译单元测试迁入 `modbusprofile`；`driver_test.go` 瘦身保留 Meta/Open 拒绝/回环。
- `pointtable`：`megmeetAreas`/`megmeetBitless` → `modbusProfileAreas`/`modbusProfileBitless`；`PolicyFor("yaskawa")` 与 `megmeet` 共用同一策略；补 `TestPolicyForYaskawa`。
- `runtime`：注册 `yaskawadrv.New()` + `TestRegisterBuiltinsYaskawa`；`TestDriversConform` 覆盖 `yaskawa` 子用例。

### 3.2 诚实边界

- README / docs/00 / CHANGELOG 对应项标 **⚠️（需现场地址表 / 非真机验证）**，**不标 ✅**。
- 真实 TCP 回环只证「profile 翻译 + 既有 modbus 栈」自洽，**不代表已在某台安川控制器上验证**。
- 承载是标准 Modbus（可靠），缺失的是「某型号控制器的确切寄存器映射」——这部分必须由现场工程给出，不做猜测。

---

## 4. 验证

| 项 | 结果 |
|---|---|
| `gofmt -l internal cmd tools` | 无输出 |
| `CGO_ENABLED=0 go build ./...` / `go vet ./...` | 通过 |
| 交叉编译 windows/amd64、linux/arm64 | 通过 |
| `go test -race ./internal/driver/modbusprofile/ ./internal/driver/megmeet/ ./internal/driver/yaskawa/ ./internal/pointtable/` | 通过 |
| `TestDriversConform`（含 `yaskawa`/`megmeet` 子用例） | 通过 |
| `CGO_ENABLED=1 TMPDIR=/tmp/opencode make check` | 退出 0（全绿） |

---

## 5. 后续

R5 已于 2026-12-08 按范围文档 `04-protocol-catalog.md` §643 **收尾**（完整账见 ADR-0012 §5）：`R5-5d`（FANUC/FOCAS）、`R5-5g`（Euromap 63/77）**属「明确不做」**（厂商授权 Windows DLL / 专用场景，需走 ADR-0006 进程外驱动 SDK 由合作方实现），**不再待证据、不在本仓库实现**；`R5-5f`（海德汉 LSV2）**暂缓**——非范围问题，而是仓库唯一参考（PA-19）即桩、无一手规范/样本可逐字节核对，待拿到规范/样本再立项。安川 MEMOBUS 的**真机验证**与**确认寄存器表**是 5e 从 ⚠️ 升到 ✅ 的唯一路径。