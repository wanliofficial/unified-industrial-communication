# ADR-0006｜进程外驱动：用标准库 net/rpc over UDS 承载，而非真正的 gRPC

- **状态**：已决定（Accepted）
- **决策日期**：G7 扩展契约收尾阶段
- **决策者**：架构组
- **影响范围**：`internal/driverproc`（新包：RPC 契约 / 宿主 / 客户端 / 适配器 / 管理器）、`cmd/uic`（新增 `-driverproc` 子进程入口）、`internal/model`（`Channel.Ext`）、`internal/config`（ext 通道校验）、`internal/runtime`（装配期解析进程外驱动、停止时回收子进程）、`go.mod`（**不新增任何依赖**）
- **相关文档**：ADR-0001（语言选型：单二进制、可交叉编译、零 CGO）、ADR-0004（工具链与依赖安全：零第三方依赖，已被 ADR-0005 部分修订为「有限可枚举依赖」）、`docs/02-synthesis/03-gap-analysis.md` G7、`docs/03-product/04-driver-sdk-spec.md`

---

## 1. 决策摘要

五句话：

1. **进程外驱动的传输用 Go 标准库 `net/rpc`（gob 编码）跑在 Unix 域套接字上**，不引入 `google.golang.org/grpc` + protobuf。语义目标是 G7 的四件事——**契约可版本化、能力可声明、进程隔离、异构语言可实现**——net/rpc 全部满足，只是传输编码与 gRPC 不同。
2. **主进程托管子进程**：配置里某通道声明 `ext`（启动命令），主进程按需拉起子进程、握手、监督退出、按指数退避重启；驱动崩溃只影响走该子进程的设备，主采集循环其余设备照常（G7 验收标准「进程外驱动故障不影响主进程」）。
3. **进程边界藏在 `driver.Driver` / `driver.Conn` 抽象后面**：`driverproc.Adapter` 实现标准驱动契约，采集层（`internal/runtime/collector.go`）零改动——它只认 `driver.Get` 或适配器，不关心背后是同进程还是子进程。
4. **契约双向版本闸**：握手交换 `ProtocolVersion` + 驱动 ID，任一侧不匹配即 fail-closed（拒绝连接），而不是「静默半通」。`ProtocolVersion` 与 `driver.SDKVersion` 是两个独立维度。
5. **错误分类完整穿越进程边界**：`driver.OpError` 的 `{Kind, Temporary}` 投影成可 gob 编码的 `WireError`，逐点位错误也投影；传输层失败统一归类 `ErrDisconnected + Temporary`，保证采集层走「断链重连」而不是「内部错误熔断」。

一句话理由：

> 真正的 gRPC 会同时破坏 ADR-0001 的三条硬约束（零 CGO、单二进制可交叉编译、按构造无依赖），而它带来的价值——强类型 IDL、多语言代码生成、流式——在「驱动由我们与少量合作方提供、契约本身很小」的当前阶段并非瓶颈。net/rpc 用标准库达到了 G7 的实质目标，且不新增任何依赖、不需要 protobuf 工具链。

---

## 2. 背景与约束

### 2.1 G7 要解决什么

`docs/02-synthesis/03-gap-analysis.md` G7 指出：插件/驱动注册表在 20 个参考方案中被提及，但具备「契约版本 + 能力声明 + 隔离 + 签名」完整链条的极少。目标产品的回答是「第一版静态注册（编译进主程序），第二版进程外驱动（隔离 + 异构）」。本 ADR 落地第二版的**隔离与异构**部分。

### 2.2 被触碰的硬约束

| 约束 | 来源 | 本决策如何处置 |
|---|---|---|
| 零 CGO | ADR-0001 C7 | `net/rpc` 纯 Go，`CGO_ENABLED=0` 可构建 |
| 单二进制 ≤ 40 MB、三平台交叉编译 | ADR-0001 C1/C2 | 不引入新依赖，产物体积不变；`net/rpc` 跨平台（Windows 上 UDS 不可用，见 §5 缺口） |
| 依赖有限且可审计 | ADR-0004 / ADR-0005 | **本决策不新增依赖**（`go.mod` 不变） |
| 驱动契约稳定 | `docs/03-product/04-driver-sdk-spec.md` | 适配器复用既有 `driver.Driver/Conn`，不改变 SDK 契约 |

### 2.3 为什么不 `plugin`

Go 的 `plugin` 包要求宿主与插件用**完全相同的 Go 版本与依赖**编译，且仅支持 Linux/macOS（ADR-0001 §5.2）。它既不能异构语言，也不能容忍版本漂移——与 G7 的目标相反。进程外 RPC 是唯一同时满足「隔离」与「异构」的路线。

---

## 3. 候选方案

### 3.1 真·gRPC（`google.golang.org/grpc` + protobuf，**否决**）

- 优点：强类型 IDL、成熟的多语言代码生成、流式与拦截器生态。
- 否决理由：引入重量级依赖树与 protobuf 代码生成工具链；破坏「按构造零依赖」「单二进制可交叉编译」；为一个契约很小的驱动接口付出整个 gRPC 运行时的维护与体积成本。ADR-0001 §5.2 字面写的「进程外 gRPC」是**传输意图**，本 ADR 保留其实质目标、替换其实现手段。

### 3.2 标准库 `net/rpc` over UDS（**采纳**）

- 优点：零依赖、纯 Go、gob 自带结构体编解码、`net/rpc` 的 `client.Go` 可接 `context` 超时。
- 代价：gob 不是跨语言标准（异构语言需自行实现 gob 或另加桥接）；无流式；无内置鉴权。
- 结论：当前阶段驱动契约是「少量方法 + 结构体参数」，完全够用；跨语言桥接是可选的后续工作（见 §5）。

---

## 4. 落地设计（代码复核）

### 4.1 RPC 契约（`internal/driverproc/wire.go`）

- `ProtocolVersion = "1"`；`Hello{ProtocolVersion, SDKVersion, DriverID}` 双向校验。
- 方法：`Service.Handshake` / `Service.Meta` / `Service.Open` / `Service.Read` / `Service.Write` / `Service.Probe` / `Service.Close`。
- 错误投影：`WireError{Kind, Msg, Temporary}`；`driver.OpError` ↔ `WireError` 双向转换；`RawSample.Err` / `WriteResult.Err` 逐点位投影，分类语义不丢。
- 元数据经 **JSON** 传输（`MetaResult.JSON`），而非 gob：`driver.Meta` 的 `ConfigField.Default` 是 `any`，gob 编码接口值要求两侧逐类型 `Register`，任何一个驱动用了未注册类型都会在运行期才炸；JSON 对 `any` 天然宽容。

### 4.2 宿主侧（`internal/driverproc/host.go` / `adapter.go` / `manager.go`）

- `Host`：一个子进程。`spawn()` 先 `verifyBinary` 对将运行的可执行文件做摘要/验签核验（见 §4.4），通过后继承父进程环境（避免丢 `PATH`）、按传输注入端点（Unix：`UIC_DRIVERPROC_SOCK` UDS 路径；TCP 回退：`UIC_DRIVERPROC_ADDR_FILE` 会合文件 + `UIC_DRIVERPROC_TOKEN` 令牌）、带超时重试连接、握手校验版本与驱动 ID。
- 子进程 stdout/stderr 经互斥 writer 转发到父进程 stderr。
- 退出监督：`cmd.Wait` 的 goroutine 调用 `handleExit(cmd, err)`，按 `cmd` 身份比对清理（避免误杀新子进程），记崩溃计数并计算指数退避（基数 500ms，上限 2⁵ 倍）。
- `ensureUp()` 在退避未到期时**不持锁睡眠**，避免挡住其它设备采集。
- `call(ctx, …)` 用 `client.Go` 接 `context`，子进程卡死时不会永久阻塞采集 goroutine；shutdown 类错误触发重启标记。
- `Adapter` 实现 `driver.Driver`，`conn` 实现 `driver.Conn`；传输层失败统一映射为 `ErrDisconnected + Temporary`（`linkError`），让采集层重连并触发 `ensureUp` 重拉子进程。
- `Manager`：按「协议 + 完整启动参数」哈希复用宿主；同协议同命令的多条通道共享一个子进程，同协议不同命令（灰度新旧版）不混用。

### 4.3 子进程侧（`internal/driverproc/guest.go` + `cmd/uic/driverproc.go`）

- `uic -driverproc -protocol <id>`：读 `UIC_DRIVERPROC_SOCK`、注册内置驱动、把 `driver.Get(id).Open` 注入 `Service`、在 UDS 上 `rpc.NewServer().RegisterName("Service", svc)` 后服务。
- guest 侧同样校验 host 的版本与驱动 ID（双向版本闸）。
- 子进程退出时 `CloseAll` 关闭残留连接。

### 4.4 执行前二进制校验（`internal/driverproc/signature.go`）

- **信任根落在 fork/exec 之前**：`verifyBinary` 在 `cmd.Start()` 前对 `exec.Command` 解析出的绝对路径（即真正被运行的文件）核验，校验失败直接返回、不进入监督状态。
- **两种互斥方式**（配置期 `Channel.Validate` 保证互斥与成对）：
  - `SHA256`：重算可执行文件摘要，与期望 hex 用 `subtle.ConstantTimeCompare` 比对——只锁定版本，防传输/落盘被篡改或替换。
  - `PubKey` + `SigFile`：`ed25519.Verify` 验 detached 签名——同时证明来源与完整性，适用第三方驱动。
- **未配置即放行并告警**：校验是可选加固而非强制门槛，未配置时记 `driverproc_binary_unverified` 告警，把「没校验」显式化，不静默当作通过。
- **与 `internal/upgrade` 的关系**：复用同样的标准库密码学原语，但独立实现——upgrade 面向「安装前校验 `.pkg` 整包」，此处面向「运行前校验单个可执行文件」，共享原理、不共享包路径。

### 4.5 传输选择与本地鉴权（`internal/driverproc/transport.go`）

- **为什么需要**：UDS 在 Unix 上靠文件系统权限提供访问控制，但 Windows 没有 UDS，进程外驱动在 Windows 上起不来，与 G8 三平台交付冲突。
- **TCP 回退**：`Options.Network` 为空时按平台自动（Windows→tcp，其余→unix）；也可显式指定（测试用）。tcp 模式下子进程只监听 `127.0.0.1:0`（绝不 0.0.0.0），把实际地址原子写入会合文件，host 读文件后 dial。
- **连接级令牌**：回环 TCP 无 UDS 的访问控制，同机任意进程都能连。因此 host 每次拉起生成 32 字节随机令牌经环境注入；每条连接开头客户端先发令牌原始字节，服务端 `authConn` 常量时间比对，不符即断开——**未鉴权连接不进入 RPC**（否则可绕过 Handshake 直接调 `Service.Open`）。令牌不落盘、不进配置。
- **UDS 零改动**：unix 路径不引入令牌前置帧，保持既有行为与零迁移风险。
- 测试：`TestEndToEndTCPTransport`（真实子进程走 TCP 全链路）、`TestServeTCPAuthGate`（错令牌进不了 RPC）、`TestAuthConnReject`/`TestAuthConnAccept`（令牌比对正负）、`TestResolveNetwork`（平台默认）、`TestWriteEndpointFile`（会合文件原子写）。

### 4.6 配置与装配（`internal/model` / `internal/config` / `internal/runtime`）

- `model.Channel` 新增 `ext` 块（`command` / `env` / `dir` / `sha256` / `pubkey` / `sigfile`）；`Channel.Validate` 要求 `ext.command` 非空，并校验 `sha256`/`pubkey` 互斥、`pubkey`/`sigfile` 成对、二者 hex 合法。
- `resolveDriver`（`collector.go`）：`ext` 非空 → `Manager.Driver` 拉起/复用子进程并取回真实 `Meta`；否则 → 进程内注册表。**`ext` 优先于同 ID 的内置驱动**，避免「配了隔离却悄悄退回进程内」。
- `runtime.Stop` 在采集协程全部退出后关闭管理器，回收全部子进程。

---

## 5. 已知缺口（如实登记，不虚标）

| 缺口 | 影响 | 后续 |
|---|---|---|
| `uic -check` 默认不拉起子进程，故默认不校验 ext 驱动的传输/TLS/地址类型能力 | 默认 `-check` 通过但运行时可能因能力不匹配失败 | **已提供显式开关**：`uic -check -check-ext` 拉起 ext 子进程取回真实 Meta，由 `runtime.CheckExtDriverBindings`/`checkExtMeta` 校验传输+TLS 能力，失败即拒绝、check 结束回收子进程。默认仍不拉起（CI 不应因一次 check 启动第三方二进制） |
| 无子进程签名/哈希校验 | 被篡改的驱动二进制会被执行 | **已落地**：`ExtDriver.SHA256`（版本哈希）或 `PubKey`+`SigFile`（ed25519 detached 验签）二选一；`verifyBinary` 在 `cmd.Start()`（fork/exec）**之前**对将运行的可执行文件做核验，校验失败拒绝拉起，不产生半开监督状态。配置期 `Channel.Validate` 已拦「互斥/成对/hex 非法」。未配校验时放行并 `driverproc_binary_unverified` 告警（校验是可选加固，非强制）。复用 `internal/upgrade` 的标准库密码学原语但独立实现 |
| 无资源限制（cgroup/内存/CPU）与沙箱；**重启退避上限已落地** | 恶意/失控子进程仍可耗尽主机内存/CPU（软件侧无 cgroup），但崩溃循环不再以固定短间隔无限重拉 | **已收口「崩溃循环资源上界」**：`Host` 重启退避从基数逐次翻倍、到 `MaxRestartBackoff`（默认 5 分钟）封顶，崩溃循环最多约 12 次/小时（`backoffFor` + `TestBackoffForGrowsAndCaps`/`Monotonic`，2 变异体）。真正的内存/CPU 配额与沙箱仍依赖外部 systemd/cgroup（Go 子进程 RLIMIT_AS 不可靠、Pdeathsig 在常驻 Go 服务有跨线程误杀风险，均不内置），属部署域 |
| ~~Windows 无 UDS~~ | 进程外驱动当前仅 Unix 可用 | **已落地**：TCP 回退——`Options.Network=tcp`（Windows 自动选择）时子进程监听 `127.0.0.1:0`、把实际地址写入会合文件、host 读文件后回环 dial；回环 TCP 无 UDS 的文件系统访问控制，故每条连接先验 32 字节随机共享令牌（`authConn` 常量时间比对，不符即断开，未鉴权不进入 RPC）。令牌经环境变量注入、不落盘不进配置。UDS 路径保持零改动（`TestEndToEndTCPTransport`/`TestServeTCPAuthGate`/`TestAuthConnReject` 守护，3 变异体） |
| 热更新移除 ext 通道/设备时回收其子进程 | **已落地**：`Manager.KeepOnly` + `Runtime.reconcileExtDrivers` 按「最终配置仍需哪些宿主」对账回收，与旧 collector 异步 `Close` 的时序解耦（避免「改点位→驱动进程误重启」） | 完成 |
| ~~`Log/Metrics` 不跨进程~~ | 子进程内驱动的日志与埋点曾无处落地（`Log` 为 nil 时内置驱动直接 `cfg.Log.Warn` 会 panic） | **已落地**：guest 侧给驱动**非 nil** 的 `cfg.Log`（`slog.Handler` → 有界缓冲）与 `cfg.Metrics`（counter 在 guest 侧聚合、observe 逐条），随每次 RPC 应答搭车回传（`Telemetry`），宿主重放进自己的日志流与 `driver.Metrics`。三条纪律：原始时刻保真（不按收到时刻改写）、尊重宿主的日志级别过滤、丢弃必须告警（`driverproc_telemetry_dropped`）。日志/埋点各 256 条有界，溢出丢新并计数，绝不无限增长或撑爆应答。搭车的一个固有边界：子进程崩溃时最后一批未 drain 的记录会丢（如实登记，排障日志不是审计）。`driver.OpenConfig.Lookup` 仍不跨进程（计算点驱动属同进程特例） |
| gob 非跨语言标准 | 异构语言需自行实现 gob 或另加桥接 | 若异构成为硬需求，可在不破坏契约的前提下加 JSON/自定义编解码 |

---

## 6. 验证

- `internal/driverproc/driverproc_e2e_test.go`：真实编译并拉起 `uic -driverproc -protocol virtual` 子进程，覆盖 Open/Probe/Read/Write/Close 全链路、双向握手版本/身份拒绝、缺环境变量/缺协议拒绝、管理器元数据与复用、**崩溃隔离与自愈**（杀子进程后旧连接以 `disconnected` 失败、宿主重拉后恢复）。
- `internal/driverproc/telemetry_e2e_test.go`：真实编译并拉起 `testdata/logguest`（一个直接使用 `cfg.Log`/`cfg.Metrics`、不判空的最小驱动），断言子进程日志（含 `device`/`channel`/`origin` 属性与 `With` 派生属性）与埋点（counter 在 guest 侧聚合、observe 逐条）经 UDS+gob 回到主进程；`telemetry_test.go` 另覆盖有界丢弃计数、group 扁平化、重放保留原始时刻、尊重宿主级别过滤、无埋点落地时日志仍落地。
- `internal/config`：ext 通道合法/缺命令拒绝。
- `internal/runtime`：`CheckDriverBindings` 对 ext 通道的结构性校验。

---

## 7. 结论

进程外驱动的价值在于**隔离与异构**，而不在于「用 gRPC」。本决策以标准库 `net/rpc over UDS` 达成 G7 的实质目标，同时守住 ADR-0001 的单二进制、可交叉编译、零 CGO，以及 ADR-0004/0005 的依赖纪律。gRPC 的强类型 IDL 与流式能力在当前契约规模下不是瓶颈；若未来异构语言成为硬需求，可在**不改变驱动契约**的前提下替换传输实现。
