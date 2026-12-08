# ADR-0011｜R5 机器人/机床：ABB RWS → KUKA → FANUC → 安川 → 海德汉 → Euromap

- **状态**：已接受（Accepted，2026-12-06）——子轮 5a（ABB RWS）在本文档定稿；R5 已于 2026-12-08 按范围文档 `04-protocol-catalog.md` §643 收尾（5a ✅ / 5c ⚠️ 骨架 / 5e ⚠️ 配置式 profile；FOCAS、Euromap **明确不做**，LSV2 **暂缓**——见 §7 与 ADR-0012 §5）
- **决策日期**：2026-12-06
- **决策者**：架构组
- **影响范围**：`internal/driver/abb/`（新驱动）、`internal/pointtable/address.go`（`abb-rws` 地址策略）、`internal/runtime/runtime.go`（`RegisterBuiltins` 注册）、`examples/abb-rws.json`、`README.md`、`docs/00-README.md`、`CHANGELOG.md`
- **相关文档**：ADR-0010（R4，R5 排期来源）、`docs/03-product/04-driver-sdk-spec.md`（驱动契约）、`docs/01-project-analysis/PA-analysis-competitor-gateways.md`（南向缺口盘点）

---

## 1. 决策摘要

1. **R5 承接 ADR-0010 §7 的排期**，顺序固定为 **ABB RWS → KUKA → FANUC → 安川 → 海德汉 → Euromap**（ADR-0007/0008/0009/0010 一致）。本轮只锁定 **5a：ABB RWS**；其余对象各自子轮立项。
2. **5a 只做「机器人状态只读核心」，不新写二进制 codec**。ABB RWS 是 **HTTP REST + Digest 认证 + JSON/XML**，与仓库已有的 `internal/driver/mtconnect`（HTTP + 符号寻址 + 单文档查值）同构，复用其成熟形态，不引入任何新依赖。
3. **证据分档，诚实标注**：5a 的接口事实全部来自 ABB 官方一手文档（`developercenter.robotstudio.com` 的 *Robot Web Services 3HAC050973-001*），但**没有真机**可验证。因此 5a 标 **「文档核实、HTTP 回环自洽、未经真机验证」**，**不标 `✅`**。回环只证明「驱动 codec/契约与内置假控制器自洽」，不冒充真机。
4. **5a 的写能力诚实标 `unsupported`**。RWS 能写（`POST ...?action=set`、RAPID 变量写），但写语义（权限、互锁、`action=set` 的 form 细节、写后状态机）在无真机时无法确证；先只读，把 IO 写与 RAPID 符号写留到 5b，避免「半成品比不做更难排查」。
5. **零 CGO、零第三方依赖、三平台交叉编译**（ADR-0001/0004）；Digest 认证用标准库 `crypto/md5`、`crypto/subtle`、`net/http/cookiejar` 自实现，`go.mod` 不变。

一句话理由：

> R5 的风险不在「协议难」，而在「一手证据薄」。第一个子轮选 ABB，是因为它是整张表里**唯一有公开、可逐条核对的接口文档**的对象；把它做成「只读核心 + 诚实分档」的样板，后面的闭源/逆向对象才有可对标的边界与验收纪律。

---

## 2. 背景：R5 六个对象的证据强度差得很大

| 对象 | 承载 | 一手资料 | 5a 判断 |
|---|---|---|---|
| **ABB RWS** | HTTP(S) REST，Digest | 官方 RWS 应用手册（公开、逐资源、带 curl 示例） | **先做**（本 ADR） |
| KUKA | 多为 EKRL / 私有 socket | EKRL 闭源，公开帧细节少 | 后续，逆向/半文档 |
| FANUC | FOCAS（Windows DLL）/ 部分 Ethernet | FOCAS 是 Windows DLL，与「Go/零 CGO」直接冲突 | 后续，需另选可行子集 |
| 安川 | MEMOBUS / 私有 | MEMOBUS 可经既有 Modbus 接入，但缺确认寄存器表 | 后续，profile 化 |
| 海德汉 | LSV2 / 私有 | 资料少 | 后续，证据最弱 |
| Euromap 63/77 | 文件接口（Euromap 63）/ OPC UA（77） | 规范本身公开，但实现差异大 | 后续 |

结论：**先做资料最硬、最像既有 HTTP 驱动的 ABB**，把「文档核实、无真机」的证据档写进 ADR，作为后续子轮的模板。

---

## 3. 子轮 5a：ABB RWS 只读核心

### 3.1 协议事实（来自一手文档，逐条核对）

- **传输**：HTTP（默认 80）/ HTTPS（默认 443），资源路径均以 `/rw/...` 开头。
- **认证**：HTTP **Digest**（`curl --digest -u "Default User":robotics http://localhost/rw/...`）。控制器示例用户为 `Default User` / `robotics`；真实口令由现场改。Digest 成功后会下发 `ABBCX` cookie。
- **JSON**：任意资源加 `?json=1` 返回 JSON（默认 XML）；HAL 结构下状态在 `_embedded._state[0]`（数组，取第一个）。
- **核心状态资源**（本子轮只读覆盖）：

| 资源路径 | JSON 字段 | 取值 | 平台类型 |
|---|---|---|---|
| `/rw/panel/ctrlstate` | `ctrlstate` | `init`/`motoron`/`motoroff`/`guardstop`/`emergencystop`/`emergencystopreset`/`sysfail` | string（枚举） |
| `/rw/panel/speedratio` | `speedratio` | 0..100 | 数值 |
| `/rw/panel/opmode` | `opmode` | 如 `MANR`/`AUTO`… | string（枚举） |
| `/rw/rapid/execution` | `ctrlexecstate` | `running`/`stopped` | string（枚举） |

- **写（本轮不做）**：`POST /rw/iosystem/signals/{network}/{device}/{signal}?action=set`，`application/x-www-form-urlencoded`，体如 `lvalue=1`；成功 `204`。RAPID 变量另有一套 `?action=set` 语义。

### 3.2 寻址：符号地址 = RWS 资源路径

- 地址种类只用 **`symbol`**：`Address.Path` 就是资源路径（如 `rw/panel/ctrlstate`）。
- `pointtable.PolicyFor("abb-rws")` 返回 `WidthNone + AllowSymbol`：宽度由资源/数据类型决定，点表里写 `length` 无意义。
- 驱动内维护一张**封闭的资源表**（`resources.go`）：路径 → 字段名 + 值类别（文本/数值）。**不认任何表外路径**，Open 期即报 `ErrAddress` 并列出已知资源。理由与 Modbus「区名白名单」一致：宁可导入期说「这个资源不在这里支持」，也不要运行期每周期返回 `address_error`。
- 资源表是**可扩展的**：5b 加 IO 信号与 jointtarget 时扩表即可，不改寻址范式。

### 3.3 读循环

- 每个点位 → 一次 `GET <base>/<resource>?json=1`（附 `Accept: application/hal+json;v=2.0`）。
- **同一次 Read 内按资源路径去重**：同一路径的多个点位只发一次请求，各自按 `dataType` 解释同一份字段值。
- **单点问题不升级为链路错误**（与 mtconnect 同纪律）：文档拿不到→链路错误（整轮失败）；某资源 404/字段缺失/类型不符→该点 `Err` + 质量位，其余照常。全部失败才由 `PartialReadError` 上抛。
- **时间戳**不使用控制器时钟：RWS 的 `_links`/状态不带可信采集时刻，平台用本地采集时刻，避免「机床时钟不准导致采样倒退」。

### 3.4 Digest 认证（stdlib 自实现）

- `digest.go`：解析 `WWW-Authenticate: Digest`（`realm`/`nonce`/`qop`/`algorithm`/`opaque`/`stale`）。
- 支持 `algorithm=MD5`（RWS 默认，缺省按 MD5）与 `qop=auth`；`nc` 每次递增，`cnonce` 随机。
- 首次无 `nonce` → 直接请求；`401` → 解析质询 → 带 `Authorization` 重试一次。之后复用 `nonce` 做预认证；`stale=true` 时更新 `nonce` 再试。
- 只用标准库；`net/http/cookiejar` 自动保存/回放 `ABBCX` cookie。
- 其它算法（如 SHA-256、`qop=auth-int`）显式 `ErrUnsupported` 并说明「本驱动只实现了 RWS 默认的 MD5/auth」，不静默降级。

### 3.5 错误映射

| 情形 | 分类 | 质量位 |
|---|---|---|
| 连接拒绝/DNS/读体失败 | `ErrDisconnected` | `comm_error` |
| 超时/context 取消 | `ErrTimeout` | `timeout` |
| 401/403（重试后仍失败） | `ErrPermission` | `bad` |
| 404 / 未知资源 / 字段缺失 / 类型不符 | `ErrAddress` | `address_error` |
| 非 JSON / 畸形 HAL / 5xx / 429 | `ErrProtocol` | `bad`（5xx/429 可重试） |
| `Write` | `ErrUnsupported` | `bad` |

### 3.6 明确不做的（本轮）

- IO 信号读写、RAPID 变量/符号、jointtarget 六轴、subscription、事件日志、file service、`/rw/system/options` 等配置族。
- 这些都需要真机核对写语义或更细的路径参数；放到 5b+ 逐项立项。

---

## 4. 备选方案与否决理由

| 方案 | 否决理由 |
|---|---|
| 复用 XML 而非 `?json=1` | XML 是 XHTML 风格（`<span class="ctrlstate">`），解析要处理命名空间与 class 选择，比 HAL JSON 更脆；JSON 有官方示例。 |
| 用第三方 Digest 库 | 违反「零第三方依赖」；stdlib 足够，且 Digest 逻辑可被金向量测试钉死。 |
| 一次读全部资源做批量 | RWS 没有「一条请求返回全设备状态」的资源（不像 MTConnect `/current`）；伪装成 `MultiRead=supported` 会误导上层。 |
| 直接上写 | 无真机无法确证 `action=set` 的互锁/权限/回读语义；先只读。 |
| 允许任意 `rw/...` 路径透传 | 无字段映射就无法从 HAL 里取值；开放任意路径只会得到「解析失败」而非「不支持」。封闭资源表更诚实。 |

---

## 5. 验收标准（5a）

1. `gofmt -l` 无输出；`go build ./...`、`go vet ./...` 通过。
2. `-race` 单测通过（`CGO_ENABLED=1`）；`make check` 全绿。
3. 交叉编译 `GOOS=windows GOARCH=amd64` / `GOOS=linux GOARCH=arm64`（`CGO_ENABLED=0`）通过。
4. `httptest` 假控制器覆盖：Digest 质询→应答、`?_state[0]` 解析、4 个核心资源读值、401/404/字段缺失/类型不符/非 JSON/超时/连接拒绝/空 span/`Write` unsupported。
5. `digest_test.go` 用 RFC 2617 示例向量钉死 response 计算。
6. `pointtable.PolicyFor("abb-rws")` + `TestPolicyForAbbRWS`：`rw/panel/ctrlstate` 通过、寄存器地址被拒。
7. `runtime.RegisterBuiltins` 注册 + `TestRegisterBuiltinsAbbRWS`；`examples/abb-rws.json` 过 `TestExamplesAreValid`。
8. 文档与 CHANGELOG 明确写「文档核实、HTTP 回环自洽、未经真机验证」，**不标 `✅`**。

---

## 6. 风险与缺口

| 风险 | 处置 |
|---|---|
| 无真机，HAL 包装/字段名与真机有出入 | 解析层对 `_embedded._state` 做「数组/对象/单键」容错并对缺字段报出「现有键」；文档写清未验证 |
| 控制器固件版本差异（RW6/RW7/RW8） | 只覆盖文档列出的 RW7/8 字段；不认的字段按 address_error 报，不猜 |
| Digest 变体（SHA-256/auth-int） | 显式 `ErrUnsupported`，不静默降级；文档记录 |
| 凭据泄漏 | `labels.password` 标 `Secret:true`；URL 中不允许内嵌凭据；错误文案不回显口令 |
| RWS 响应体过大 | 读取上限（与 mtconnect 一致的量级），超限归 `ErrProtocol` 并提示地址可能指错资源 |

---

## 7. 后续子轮（承接 ADR-0010 §7）

> **范围修订（2026-12-07/08 核实）**：原表把 5d(FANUC/FOCAS)、5g(Euromap) 列为 R5 待做子轮，与
> 项目权威范围文档 `docs/02-synthesis/04-protocol-catalog.md` §643 的**「明确不做」**清单矛盾——
> FOCAS、Euromap 均在清单内（厂商授权 Windows DLL / 专用场景，需走 ADR-0006 进程外驱动 SDK 由合作方实现）。
> 故 5d/5g 从排期移出为「明确不做」；5f(LSV2) 非范围问题而是**证据问题**（仓库唯一参考 PA-19 即桩、
> 无一手规范/样本）暂缓。下表据实标注，详见 ADR-0012 §4/§5 的 R5 收尾结论。
>
> **⚠️ 2026-12-08 再修订（ADR-0014）**：用户**明确选择扩范围**并接受授权风险，FOCAS/Euromap 已从
> 「明确不做」改为**「经进程外驱动 SDK 接入」**（`ext`，vendor codec 由合作方实现）。下表 5d/5g 的
> 「明确不做」以 ADR-0014 为现行结论，本表保留原文以存轨迹。

| 轮次 | 内容 | 形态 |
|---|---|---|
| **R5-5a（本 ADR）** | ABB RWS 只读状态核心 | HTTP + Digest + 符号地址 |
| R5-5b | ABB RWS IO 信号读写 / jointtarget / RAPID 符号 | 扩资源表 + 写语义（待真机/更多文档） |
| R5-5c | KUKA（EKRL/私有 socket） | 已落地为**骨架**（缺一手来源，见 ADR-0012） |
| ~~R5-5d~~ | ~~FANUC（FOCAS 可行子集）~~ | 原「明确不做」→ **ADR-0014 修订为经进程外驱动 SDK 接入（`ext`）** |
| R5-5e | 安川（MEMOBUS profile） | 复用 Modbus；**已完成（配置式 profile，见 ADR-0013）** |
| R5-5f | 海德汉 LSV2 | **暂缓**（非范围问题；仓库参考即桩，无一手规范/样本可核对） |
| ~~R5-5g~~ | ~~Euromap 63 / 77~~ | 原「明确不做」→ **ADR-0014 修订为经进程外驱动 SDK 接入（77 用 opcua）** |

> 每轮独立走「设计 → 计划 → 实现 → 验收 → 提交」闭环；本 ADR 锁定 5a。R5 已在 ADR-0012 §5 收尾。

---

## 8. 落地说明（子轮实现完成后补记）

### 8.1 子轮 5a：ABB RWS（2026-12-06）

- **driver** `internal/driver/abb`：`driver.go`（Meta/Open/Probe/Read/Write/Close、`ParseBaseURL`、资源表规划、HAL JSON 提取、类型解释、错误映射）、`digest.go`（MD5/`qop=auth` Digest 状态机 + 质询解析）、`resources.go`（4 个只读状态资源封闭表）。
- **认证**：标准库 Digest；`net/http/cookiejar` 回放 `ABBCX`；`stale` 重试一次；非 MD5 算法显式 unsupported。
- **寻址/策略**：`pointtable.PolicyFor("abb-rws")` = `WidthNone + AllowSymbol`；`TestPolicyForAbbRWS` 钉死资源路径通过、寄存器被拒。
- **读**：按资源路径去重、单点问题不升级链路错误、`PartialReadError` 收尾；四资源覆盖 string 枚举 + 数值两类。
- **写**：显式 `ErrUnsupported`，理由写入驱动注释。
- **注册与文档**：`runtime.RegisterBuiltins` 注册 `abbdrv.New()`（`TestRegisterBuiltinsAbbRWS`）；`examples/abb-rws.json`；README / docs/00 / CHANGELOG。
- **诚实边界**：接口事实来自 ABB 官方 RWS 文档；无真机，回环用 `httptest` 假控制器自证；**不标 `✅`**。

### 8.2 子轮 5a 补强：虚拟控制器 + 回环自检（2026-12-08）

- 新增 `internal/sim/abb`：复刻 RWS **HTTP Digest（MD5,qop=auth）+ HAL JSON** 的虚拟控制器，只模拟 4 个只读资源；字段名取自 `abb.LookupResource`（与驱动口径同步）。
- 接入 `uic sim -protocol abb-rws`；新增 `examples/abb-rws-loopback.json`（指向 `127.0.0.1:15023`）。
- 回环测试用**真实驱动**连 sim 读全部 4 资源（`TestSimLoopbackReadsAllResources`）+ `Set` 改读数反映到下次读 + 未知资源被拒；并实跑 `uic -config` 到 `device_state: collecting`。
- 价值：给 ABB 补齐本项目「无真机验收驱动」（G3）能力——此前它是唯一「有驱动无 sim」的非骨架驱动。
- **自检 CLI `abbread`（`cmd/uic/abbread.go`）**：与其它协议对等的 `uic <proto>read` 一行自检。`-probe` 用真实 Digest GET 校验链路；默认读全部 4 资源，`-points` 读子集。资源路径/解释类型取自驱动 `abb.LookupResource`/`ResourcePaths`（文本→string、数值→uint16），口径与驱动同步。实测 `-probe` 成功、全资源读到 `motoron/AUTO/100/stopped`、错误口令回 401（rc=1）、未知资源被拒（rc=2）。
- **诚实边界不变**：sim 与 `abbread` 只证「命令↔驱动↔sim 自洽」，不代表真实控制器；ABB 仍标 ⚠️、**不标 ✅**。