# 功能缺口清单（TODO）

> **来源**：`02-synthesis/03-gap-analysis.md`（竞品缺口分析）、`03-product/07-roadmap.md`（路线图实现状态）
> **生成日期**：2026-11-24
> **说明**：本文记录两类功能缺口——设计阶段识别的 12 个共性缺口在当前项目中的落地情况，以及相对路线图尚未实现的功能。状态基于文档标记与代码库目录核对；其中可机读的项（看门狗、健康、构建/SBOM）已用代码复核确认。

---

## 一、设计文档识别的 12 个缺口

来自 `docs/02-synthesis/03-gap-analysis.md`，是 38 个方案整体都没解决、目标产品需要回答的事。

| 编号 | 缺口 | 优先级 | 本项目中状态 |
|---|---|---|---|
| G1 | 可运维性（指标/健康/诊断） | P0 | 已落地（`internal/obs`；健康在 `internal/runtime` 的 `Runtime.Health()` + `internal/northbound/httpapi` 的 `healthz`/`readyz`） |
| G2 | 边缘自治三件套（Outbox/配置回滚/远程命令/看门狗） | P0 | Outbox、配置回滚、看门狗（数据 stale 降级，`runtime.watchdog`/`markStale`；进程级采集中枢卡死检测，`internal/watchdog` + `/api/v1/health` 的 `scheduler` 块 + `internal/heartbeat` 心跳文件）已落地；远程命令未落地 |
| G3 | 无真机测试能力 | P0 | 已落地（`internal/sim`、各协议 `*read` 自检） |
| G4 | 四类寻址统一模型 | P0 | 已落地（`internal/model`、`pointtable`） |
| G5 | 配置生命周期（版本/回滚/diff/灰度） | P0 | 已落地：版本/回滚（`config.Manager`）、diff（`Manager.Diff` + `GET /api/v1/config/diff`）、灰度发布（`config.StagePlan`/`MergeForBatch` + runtime 编排 + `POST /api/v1/config/staged` 分批下发/`advance`/`abort`，含观察窗口与失败率超阈值自动回滚） |
| G6 | 默认安全基线 | P0 | RBAC/审计/Token 已落地（`auth`/`rbac`/`audit`） |
| G7 | 扩展契约（语义化版本 + 能力声明） | P2 | 静态注册为主，**进程外 gRPC 驱动未落地**；**能力声明的「文档↔代码」一致性已落地**——`internal/driver/spec52_test.go` 把 SDK spec §5.2「Wave 1 驱动能力黄金参考表」（17 驱动 × 7 能力维度）逐行翻译成机读事实源，对每个驱动的真实 `New().Meta().Capabilities` 逐维度断言（含 `Meta().ID` 与表行一致）。新驱动（sl651/mtconnect/coap 等，不在 §5.2 表内）不受此表约束、由 conformance 套件自洽性守护。落地时该表精准暴露两处文档漂移并判定代码为准：opcua `Discovery` 早先误标 `experimental`、virtual `Subscribe`/`Browse` 早先误标 `supported`——驱动无对应实现代码路径，虚标会让配置界面出现死按钮，故代码改回 `unsupported` 并补 §5.2 脚注¹¹/¹² 记录修正。3 个变异体（opcua Discovery 回退 experimental、virtual 订阅/浏览虚标 supported、enip BitAccess 翻转）全部先编译通过再变红 |
| G8 | 跨平台交付（单二进制/交叉编译） | P1 | 已落地（`Makefile`：`make build/vet/fmt/test/race/check/release/sbom`；交叉编译 linux/amd64·linux/arm64·windows/amd64，单二进制 ≤15MB） |
| G9 | 数据契约版本化 | P1 | 已落地：`schemaVersion`/`contractVersion` 双版本；`contractVersion=2` 时同一份采集数据经两条独立 Outbox lane（`<transport>` + `<transport>#v2`）同时发 v1 与 v2，覆盖 MQTT/Webhook/Journal；运行期原子热切，不重启采集（`internal/northbound/contract` + `runtime.contractVersion`）。Sparkplug B 自带契约、不参与 JSON v2 双发 |
| G10 | 时钟与时间语义 | P2 | **系统级落地**：`internal/clockmon` 纯包监测墙钟相对单调钟的跳变（`Offset`/`Detect`/`Monitor`/`Snapshot`，阈值 1s，四态 `unknown/ok/drifted/jumped`）；runtime 挂在 watchdog 1s tick 上采样（不另起协程，`Start` 先播种），跳变写 `clock` 健康块（`verdict/offsetSeconds/jumps/lastJump/ageMs/stepThresholdMs`）与指标 `uic_clock_jumps_total{dir}`/`uic_clock_offset_seconds`/`uic_clock_last_jump_seconds` + `clock_jump` 日志；不参与 status/problems（事实非故障）。协议层时区处理沿用既有 |
| G11 | 模板化与批量实例化 | P1 | 已落地（`template`/`instantiate`/`import`） |
| G12 | 许可与供应链（SBOM） | P1 | SBOM 已落地（`make sbom` 从产物内嵌 buildinfo 生成 CycloneDX，零第三方工具、依赖面如实为零）；CI 扫描待平台接入（`make check` 为入口） |

---

## 二、相对路线图尚未实现的功能

Wave 0–2 的协议与核心治理域基本标记为"已落地"。未落地功能集中在 Wave 2 尾部与 Wave 3（行号对应 `docs/03-product/07-roadmap.md`）。

- **前端/组态**：Web 控制台 6 页（代码库无 `web`/`frontend`/`ui` 目录）
- **协议**：OPC DA 桥接（独立 Windows 桥接进程，`:152`）
- **架构**：进程外 gRPC 驱动、驱动市场（签名/版本/兼容性）、多实例协调（`:183`）。多实例协调中的**实例标识消歧**已落地（`internal/instanceid` 持久化稳定 `instanceId` 到 `<dataDir>/instance.id`；MQTT `clientId` / Sparkplug `nodeId` 默认值派生为 `uic-<site>-<短码>`，消除同站点多实例互相顶掉 Broker 会话的静默失效；暴露到 `GET /api/v1/version` 与诊断包 `manifest.json`）；跨实例 leader 选举/集中协调仍未落地
- **集中管理**：中心聚合器——只读镜像、配置下发、批量升级、站点分组（`:184`）
- **灰度发布**：分批下发、观察窗口、失败率超阈值自动回滚已落地（`POST /api/v1/config/staged` + `/advance` + `/abort`，看门狗兜底自动回滚）；「暂停但不回滚」的形态刻意不做（坏配置继续跑不如直接回滚）（`:185`）
- **数据契约**：v2 双发过渡已落地（`contractVersion=2` 双 lane 热切，见上表 G9）；Sparkplug B 的 DataSet/模板未做（`:186`，README 也声明 DataSet/模板不做）
；**远程配置下发的站点侧前置已落地**——中心管理平面所需的站点侧只读镜像端点 `GET /api/v1/config/describe`（`config.DescribeInfo` + httpapi 合并进程契约版本）：返回当前配置版本哈希（`VersionOf(Canonical())`，排除 cluster 块，中心据此与本地目标哈希比对决定是否下发、相同则零流量跳过）、站点标识、实例身份、契约版本（apiVersion/schema）与影响面计数（设备/点位/通道数，供中心预估批量下发规模与分组）。这是「中心聚合器：配置下发」的站点侧前置；中心-站点两进程的管理平面仍属跨仓范围（`:184`）")
- **国际化**：北向 API 错误消息中/英双语已落地（`internal/i18n`：`?lang=` >
  `Accept-Language` > 默认 `en`；`error.code` 稳定不变、`error.message` 按语言
  渲染；`Content-Language` + `Vary: Accept-Language`；翻译以源模板为 key，
  `go/ast` 扫描全仓 `Errf` 模板保证「不漏翻、占位符同序」。见
   `05-northbound-api-spec.md` §2.3.1）；时区与单位制已落地——时区是契约不变式（所有对外
   时间戳统一 UTC，audit 链 + `/healthz` 各有 `TestRecordTimesAreUTC`/
   `TestHealthzTimestampIsUTC` 钉死，注入非 UTC 时区仍输出 `Z`）；单位制以「量纲模型 +
   受控词表」落地（`internal/model`：`Dimension` 七基本量纲指数向量 + `unitTable` 受控词表
   + `DimensionOf` 查询，`Point.Validate` 对数值点位校验单位必须在表内、未知单位 fail-closed
   拒绝，非数值点位带单位报错；只登记单位不做任何换算，数值 scale/bias 仍在采集管线处理，
   单位字符串原样进 `Sample.Unit` → 北向契约）。`TestUnitTableCoversExampleUnits` 守护词表
   与 examples 的契约（examples 新增单位忘登记即变红）；3 个变异体（`DimensionOf` 恒真 / 类型
   闸失效 / 整段删除）全部先编译通过再变红（`:188`）
- **合规交付**：SBOM 已落地（`make sbom`，CycloneDX，零依赖如实表达）、`make release` 三平台交叉编译验收已可执行（`Makefile`）；ed25519 签名能力已落地并用于离线升级包（`internal/upgrade` 的 `manifest.sig`，标准库 `crypto/ed25519`，密钥经 `-privkey` 传入不落盘）；**等保 2.0 对照表已落地**——`docs/03-product/08-dengbao-mapping.md` 把已实现的安全能力逐条映射到 GB/T 22239-2019 第三级「安全计算环境」控制点（身份鉴别/访问控制/安全审计/数据完整性/数据保密性/数据备份恢复/入侵防范），每条标 ✓/◐/✗ 状态并附代码出处（哈希链审计 `audit.chainHash`/`Verify`、Token sha256+常量时间比较 `auth.Authenticate`、三角色 RBAC+未知角色拒绝 `rbac`、ed25519 验签+逐文件 SHA-256 `upgrade`、TLS `main.go`、脱敏 `backends.redactedValue` 等，均经代码复核逐条核实），缺口如实登记（R-5 工具链 advisory 不可达条件已由 AST 测试硬化）不虚标；**R-1（TLS 缺证书静默回退明文）已修复**——`internal/tlscert` 实现 `server.tls.auto` 自签证书生成（纯标准库 x509/ecdsa），`config.validateServerTLS` 把 TLS 配置改 fail-closed（enabled 无证书文件且无 auto 时配置期直接拒绝，不再静默降级明文），`main.go` 装配 auto 分支；tlscert + config 测试守护，3 个变异体验证；**R-2（配置链路凭据明文存储）已修复**——`internal/config/envelope` 实现 AES-256-GCM 信封加密（KEK 来自环境变量 `UIC_CONFIG_KEK` 或派生自 `server.token`），`config.encryptChannelSecrets`/`decryptChannelSecrets` 写盘加密、读盘解密，`SetKEK` 注入后立即解密 current 给驱动用明文；未注入 KEK 时明文落盘（向后兼容），KEK 不匹配/篡改时 fail-closed；纯标准库符合 ADR-0001 零依赖；envelope 7 测试 + config 端到端 1 测试守护，3 个变异体验证；**R-3（无登录失败锁定/会话超时）已修复**——`internal/auth/policy.go` 落地认证安全策略：per-IP 失败锁定（`RecordFailure` 累计失败达 `maxAuthFailures` 默认 5 即锁 `lockoutDuration` 默认 15 分钟，`Allow` 锁定期间返回 429）+ 全局熔断防分布式绕过（`globalMaxFailures` 默认 20/`globalFailureWindow` 默认 5 分钟）+ 会话闲置超时（`SessionAlive` 按 Token sha256 记最后成功时间，闲置超 `idleTimeout` 默认 30 分钟即拒绝并要求轮换）+ 可信代理白名单（`trustedProxies` 控制 XFF 提取真实 IP，防反代部署按反代 IP 误锁）；全部阈值/时长经 `server.auth` 配置、零值回退等保基线；同时修复 `ServeHTTP.authorized` 单凭据前置认证与 `guard` 双重认证割裂的设计缺陷（旧实现错 token 在入口 `ConstantTimeCompare` 即被拦、policy 永远收不到失败事件，改为 authorized 与 authenticate 同源、guard 为唯一认证点）；config `AuthPolicy` 字符串时长 ↔ `auth.AuthPolicy` 时长转换；auth 14 单测 + httpapi 4 集成测试守护，3 个变异体验证（RecordFailure 不计数、SessionAlive 超时放行、Allow 锁定失效，均先编译通过再变红）；**R-4（无口令到期强制更换）已修复**——`config.User.tokenIssuedAt`（RFC3339 创建时间）+ `server.auth.tokenMaxAge`（如 "720h"），`auth.User.TokenIssuedAt` → `auth.entry.issuedAt` → `Store.TokenIssuedAt`（只读查询），`Policy.TokenFresh` 在 `httpapi.authenticate` 检查 `now - issuedAt < maxAge`，超期拒绝（401，与错误 Token 同响应不泄露过期线索）；未配 tokenIssuedAt（存量/legacy Token）或 maxAge 为零时**不强制过期**（向后兼容）；配置层校验 tokenIssuedAt 必须是 RFC3339；auth 8 过期单测 + httpapi 4 集成测试守护，3 个变异体验证（TokenFresh 恒真、toConfig 不传 maxAge、TokenIssuedAt 恒 false，均先编译通过再变红、还原复绿）；**R-5（工具链 advisory 不可达条件）已硬化**——ADR-0004 记录的 GO-2026-6859（HTTP/1 server MaxBytesReader 头写竞态 panic）在本仓不可达，但 ADR §5.2 承认「不可达性依赖口头约定、靠 code review 维持、无编译期强制」；新增 `internal/northbound/httpapi/toolchain_guard_test.go` 用 `go/ast` 解析本包非测试源码，断言「包内零 goroutine（`TestNoGoroutinesInHTTPAPI`）+ `http.MaxBytesReader` 使用点锁定 3 处（`TestMaxBytesReaderSites`）」，一旦引入 `go func` 并发读 body 或新增/移动 MaxBytesReader 使用点即变红，强制合入前重评工具链升级；同时修正 ADR-0004 §2.2/§6 的行号漂移（2 处 → 3 处，补灰度策略处理一处）；2 个变异体验证（加 goroutine、加第 4 处 MaxBytesReader，均先编译通过再变红、还原复绿）；但发布通道签名/验签、CI 流水线待落地
- **测试**：1000 设备负载测试已落地（`make load` / `cmd/loadgen`，真实 runtime 端到端，ADR C4/C5 NFR 断言见 `internal/loadtest`）；驱动一致性扩展已落地（`internal/driver/conformance` 共享套件 `Check`/`CheckRegistry`，`internal/runtime/conformance_test.go` 遍历注册表全量驱动）；凭据声明收敛到单一事实源（`driver.ConfigField.Secret` + `driver.LooksSecret` 名字兜底，脱敏与一致性套件同源；顺带修掉 SNMP 团体名明文回显）；实例标识消歧测试已落地（`internal/instanceid` 首次生成/重启复用/空文件重生/不同目录不同身份；`internal/runtime` 验证 `/version` 暴露、诊断包含 `instanceId`、MQTT clientID 与 Sparkplug nodeID 默认带实例短码且不覆盖用户显式配置，8 个变异体全部变红）；网络探测测试已落地（`internal/probe` 可达/不可达/超时/缺端口/UDP unverified/unsupported/保序/ctx 取消/并发有界；`internal/runtime` 设备→通道解析、全文/子集/未知 id 400、RBAC、真实回环 ok 与未监听 fail；9 个变异体全部变红，覆盖 UDP 假可达、状态翻转、summary 计数、未知 id 静默、超时夹取、参数乱序、设备解析、设备未知静默、DTO 映射）；进程级看门狗测试已落地（`internal/watchdog` healthy/stalled/边界严格大于/unknown/时钟回拨/默认阈值；`internal/scheduler` LastTick 启动前 unknown、Start 同步种子、tick 持续推进、空设备仍推进；`internal/heartbeat` 原子写/无残留 tmp/覆盖写/亚秒 TSMs；`internal/runtime` 正常 healthy、注入未来时刻判 stalled 且 `status=stalled` 压过设备态、阈值真的生效、心跳文件生成/ts 前进/启动即写/禁用不生成、一次卡死只记一次并写 tick 年龄 gauge、`/healthz` 契约不变；18 个变异体全部先编译通过再变红，覆盖边界 `>` 改 `>=`、stalled↔healthy 翻转、unknown 判 stalled、负 age 不夹零、health 不置 stalled/不追加 problem、阈值忽略注入、每周期重复计数、恢复不清零、心跳禁用失效/周期被硬编码/TSMs 恒 0/不 rename/启动不写、scheduler 不存或恒报 false、Start 不种子）；**离线升级包测试已落地**（`internal/upgrade` 签名 round-trip、未签名默认拒 `ErrUnsigned`、签名需正确公钥、`ErrPubkeyRequired` 哨兵、篡改 sha256 报完整性、缺文件报错、os/arch 不匹配拒绝、schema 不符拒绝、Apply 替换+备份/首次安装无备份/备份路径、`Build` 重算哈希/缺二进制报错、`Open` 拒垃圾；`cmd/uic/pkg_test.go` 真实二进制 exec 端到端 8 例：签名替换、错误公钥拒、签名缺公钥拒、未签名策略、需 `-yes`、dry-run（含 `-yes` 仍不替换）、arch 不匹配、篡改包拒；17 个变异体全部先编译通过再变红，覆盖验签恒真/验签失败返回 nil、签名包缺公钥放过、给了公钥但包未签名放过、未签名默认放行、schema 不校验、sha256 比对跳过、缺文件不报错、os/arch 不匹配放过、Build 不按实际内容重算哈希、Apply 不备份/首次安装伪装有备份/备份路径算错、CLI 校验失败仍继续安装/无 `-yes` 也替换/dry-run 仍替换）；错误消息 i18n 测试已落地（`internal/i18n` 语言协商表 23 例：查询参数优先/地区与下划线归一/q 值排序与并列/q=0 丢弃/未知语言与 `*` 落到下一候选/默认英语；翻译保序与转义；catalog 覆盖率用 `go/ast` 扫全仓 `Errf` 模板，要求「每条模板要么有译文、要么显式声明透传」，并反向校验无死条目、无失效 key、占位符同序同型、渲染不出 `%!`；`internal/northbound/httpapi` 端到端：`?lang=zh`/`Accept-Language`/优先级/401 认证失败/上下文取消与超时/透传底层 JSON 错误文本/`Content-Language`/`Vary`/成功响应不发语言头/`Errf` 参数切片拷贝；18 个变异体全部先编译通过再变红，覆盖忽略 `?lang=`、默认语言改中文、不剥地区后缀、不归一下划线、q 排序反向、q=0 不丢弃、不解析 q、翻表失效、译文倒置参数顺序、`%q` 写成 `%s`、catalog key 拼错、信封恒用 en、`Content-Language` 恒 en、丢 `Vary`、头盖过查询参数、`Errf` 丢 args、`Errf` 丢模板、；**时钟跳变检测测试已落地**（`internal/clockmon` 单元：`Offset` 平稳/向前/向后/墙钟冻结/双速与跨时区、`Detect` 阈值闭区间 8 例、`Direction`/`Seconds`、首采样不判跳、按方向计数与 `lastJump`、正向与负向 drift 不误判跳变、jumped 粘滞压过 drifted、累计偏移锚定首采样、快照值拷贝、锁外回调、并发采样与快照、`SystemSource` 不剥单调与真实偏移有界；`internal/runtime` 端到端：注入 `ClockSource`（真实源 + 原子偏移）复现向前 1.5s→`verdict=jumped`/`jumps.forward>=1`/`lastJump.direction=forward`/`offset≈1.5`、回拨→`direction=backward` 且 `ageMs` 不为负、`clock_jump` 日志带 direction、`/metrics` 含`uic_clock_jumps_total{dir="forward"} 1` 与 `uic_clock_offset_seconds`/`uic_clock_last_jump_seconds` 非零值及 HELP/TYPE 声明；`healthAt` 用注入 now 算 `ageMs` 并夹负到 0；**38 个变异体全部先编译通过再变红**，覆盖偏移符号反转、SystemSource 不剥单调、偏移丢单调/丢墙钟分量、阈值 `>=` 改 `>`、向后不判、阈值方向写反、阈值不回退默认、Direction 恒 forward、Seconds 丢符号、首采样判跳、累计基准用 last、向后计数写反、lastJump 不更新、回调在锁内、样本计数不自增、jumped 优先级错误、drifted 丢负向、unknown 恒不返回、Verdict 恒 ok、sampleClock 不采样、不记方向标签、不告警、日志不带方向、health 不填 clock/不填 jumps/不填 lastJump、ageMs 不夹负/用真实时钟、declareMetrics 漏声明、Metrics 不刷 gauge、gauge 不写值、DTO 字段改键/不输出）
