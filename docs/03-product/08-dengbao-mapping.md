# 08 · 网络安全等级保护 2.0 对照表

> 本文件把本仓已实现的安全能力逐条映射到**GB/T 22239-2019《网络安全等级保护
> 基本要求》**（等保 2.0）第三级的安全通用要求**安全计算环境**控制点，作为政企、
> 关基、水务、楼宇等采购场景的合规证据。
>
> **诚实声明**：本表只登记**代码里真实存在、可复核**的能力。每一条「已落地」都
> 标注了实现出处（包 / 文件 / 关键函数或测试）；每一条「部分落地 / 未落地」都如实
> 写出缺口，绝不虚标。等保 2.0 是**测评结论**，本文件是**能力对照证据**——最终等级
> 由具备资质的测评机构结合物理环境、管理制度、运维流程综合判定，本表不替代测评。
>
> 适用边界：本仓是**边缘侧协议网关软件**，不含物理安全、区域边界设备、安全管理中心
> 平台。因此本表只覆盖「安全计算环境」（主机/应用层可落地的技术控制点），物理安全、
> 安全通信网络（网络层）、安全区域边界（边界设备）、安全管理中心（SOC）、以及管理
> 类要求（制度/机构/人员/建设/运维）需由部署方在其整体架构内另行满足，本表在末尾
> 「不在软件范围内的控制点」一节列出，避免采购方误以为软件已覆盖。

---

## 1. 对照表

状态图例：**✓ 已落地**（代码可复核）、**◐ 部分落地**（核心有、缺子项）、**✗ 未落地**。

### 1.1 身份鉴别（控制点 8.1.4）

| 等保要求（第三级） | 状态 | 实现与出处 | 说明 |
|---|---|---|---|
| a) 对登录用户进行身份标识和鉴别，标识唯一，鉴别有难度 | ✓ | `internal/auth/auth.go` `Store.Authenticate`；`internal/auth/token.go` | Token 明文不落盘：配置可只存 `tokenSha256`（不可逆），比对时先对入参做 SHA-256 再比（`auth.go:225`）。多用户各自唯一标识（用户名进 `Principal`，用于审计）。「有难度」靠 Token 自身熵（≥16 字符、禁弱口令表，见下）。 |
| b) 登录失败处理：失败次数限制、结束会话、超时自动退出 | ✓ | `internal/auth/policy.go` `Policy`；`internal/northbound/httpapi/httpapi.go` `guard`/`authenticate`/`authorized`；`internal/config` `AuthPolicy` | 三条等保子项全部落地（已修复 R-3）：**失败次数限制 + 锁定**——`Policy.RecordFailure` 维护 per-IP 失败计数，达 `maxAuthFailures`（默认 5）即锁定 `lockoutDuration`（默认 15 分钟），锁定期间 `Policy.Allow` 返回 429；**防分布式绕过**——另有全局熔断 `globalMaxFailures`（默认 20）/`globalFailureWindow`（默认 5 分钟），窗口内累计失败触发全站拒绝 `globalLockoutDuration`；**超时自动退出**——`Policy.SessionAlive` 按 Token 的 sha256 记录最后成功时间，闲置超 `idleTimeout`（默认 30 分钟）即拒绝并要求轮换。**可信代理白名单**：`trustedProxies` 控制 XFF 提取真实 IP（反代部署必配，否则按反代 IP 计数致全体被锁）。全部阈值/时长经 `server.auth` 配置，零值回退等保基线默认。 |
| c) 远程管理防鉴别信息被窃听 | ✓ | `cmd/uic/main.go:463` `ListenAndServeTLS`；`internal/model` `Server.TLS`；`internal/tlscert` | 配齐 `server.tls`（enabled + certFile + keyFile）即强制 TLS，传输加密防窃听；或 `auto:true` 启动时生成自签证书（免证书分发、开箱即用，不提供来源可信）。**fail-closed**（已修复 R-1）：`enabled` 却既无证书文件也无 `auto` 时，配置期（`config.validateServerTLS`）直接拒绝，**不再静默回退明文 HTTP**。 **协议下限显式钉死**：`internal/tlscert/tlscert.go` `ServerConfig` 返回 `MinVersion: tls.VersionTLS12`，两条 TLS 分支（证书文件 / auto 自签）共用（`cmd/uic/main.go` `srv.TLSConfig`）。Go 的默认下限虽是 1.2，但可被环境变量 `GODEBUG=tls10server=1` 改回 TLS 1.0；显式字段优先级更高，部署期误配置不再能悄悄降级协议。不选 1.3-only 是为兼容现场仅支持 1.2 的客户端/中间设备。 |
| d) 口令复杂度与定期更换 | ✓ | `internal/auth/auth.go` `ValidateToken`；`internal/auth/policy.go` `TokenFresh`；`config.AuthPolicy.TokenMaxAge` | 已有：≥16 字符、≤512、禁空白、禁已知弱口令占位符（`weakTokens`）。**定期更换已落地（修复 R-4）**：配 `server.users[].tokenIssuedAt`（RFC3339 创建时间）+ `server.auth.tokenMaxAge`（如 "720h"）后，`Policy.TokenFresh` 在 `authenticate` 里检查 `now - issuedAt < tokenMaxAge`，超期 Token 拒绝（401，与错误 Token 同响应不泄露「过期」线索）。未配 `tokenIssuedAt`（存量/legacy Token）或 `tokenMaxAge` 为零时**不强制过期**（向后兼容）。配置层校验 `tokenIssuedAt` 必须是 RFC3339，否则配置期拒绝。 |

### 1.2 访问控制（控制点 8.1.4）

| 等保要求（第三级） | 状态 | 实现与出处 | 说明 |
|---|---|---|---|
| a) 对主体、客体分配标识，设置访问对象粒度 | ✓ | `internal/rbac/rbac.go` `Role`/`Permission`；`internal/model` 设备/点位 | 主体=已认证 `Principal`（用户 + 角色）；客体=设备/点位/配置/审计/命令。访问对象粒度到「设备 + 点位」级（`point.write` 单点与批量）。 |
| b) 按主体角色授予最小权限，权限分离 | ✓ | `internal/rbac/rbac.go` `Grants`/`CommandPermission`；`05-northbound-api-spec.md` §2.2 RBAC 矩阵 | 三角色 viewer/operator/admin，权限按角色最小集合授予（`rbac.go:permissions`）。「权限分离」体现在：配置与审计属 admin 独占，operator 可写点位/确认报警/导诊断但不可改结构。 |
| c) 权限变更及时生效 | ✓ | `internal/auth/auth.go` `Reloadable.Set`（原子替换凭据表） | `server.users` 变更 apply 后下一条请求即按新表判定，删除的用户立刻 401（`auth.go:78` 注释；NFR §4 凭据热更新）。 |
| d) 访问控制粒度：主体到用户级、客体到报表/文档级 | ✓ | `internal/rbac/rbac.go`；`internal/audit`；`internal/runtime/backends.go:DiagnosticsArtifact`；`internal/northbound/httpapi/httpapi.go:diagnosticsArtifact` | 主体已到用户级。客体粒度到 API 资源（点位/配置/审计/命令/诊断）；「报表/文档级」对应诊断导出——除整包 zip（`GET /api/v1/diagnostics/bundle`）外，新增 per-artifact 端点 `GET /api/v1/diagnostics/{artifact}`（manifest/config.redacted/metrics/logs/health/devices/outbox/history/alarms 九类），RBAC 客体粒度严格到单文档，未启用子系统的工件返回 `diagnostics.artifact_unavailable`（404）而非空文件。 |
| — 最小权限原则 / 未知角色拒绝 | ✓ | `internal/rbac/rbac.go`（未知角色默认拒绝） | 未知角色一律拒绝而非默认放行；`role` 缺省按 admin 仅为兼容历史配置，新配置必须显式写角色（见 API spec §2.2）。 |
| — 高危命令越权防护 | ✓ | `internal/rbac/rbac.go` `CommandPermission` | `outbox.drop`/`config.rollback`/`log.level` 归 `command.danger`（仅 admin）；命令白名单的「需何权」单点定义在权限包，越权评审只看一处（`rbac.go:130` 注释）。 |

### 1.3 安全审计（控制点 8.1.4）

| 等保要求（第三级） | 状态 | 实现与出处 | 说明 |
|---|---|---|---|
| a) 启用安全审计，覆盖到每个用户，记录重要用户行为 | ✓ | `internal/audit/audit.go` `Store.Record`；httpapi 各写端点 | 审计覆盖每个用户（`Principal` 进记录），记录认证/授权失败/配置变更/点位写入/命令/确认等关键行为。 |
| b) 审计记录保护：保护未受未授权删除/修改/覆盖 | ◐ | `internal/audit/audit.go` 哈希链（`Record.Prev`/`Record.Hash`/`Record.Alg`、`chainDigest`、`Verify`）+ **双端锚点**（`audit.anchor.json`、`anchor`/`anchorMAC`/`writeAnchorStateLocked`/`readAnchor`、`Store.initHead`/`dropLocked`）；段文件 0o600、目录 0o700、锚点 0o600 | **分档说明，不虚标**：**未配密钥**时是 SHA-256 链——能发现记录之间的篡改与中间删除（`TestVerifyDetectsTampering`/`TestVerifyDetectsDeletedRecord`），但掌握审计目录写权限者可整条重算。**配了链密钥**（`UIC_AUDIT_CHAIN_KEY`，hex ≥16 字节，经环境注入不进配置）后：新记录改 HMAC-SHA256（`alg=hmac-sha256:v1`），**改内容后按无密钥算法重算整条链会被抓**（`TestKeyedChainRejectsRecomputedForgery`）；带 MAC 记录在无密钥环境**不予校验并直接判失败**，不把「验不了」当「没问题」（`TestKeyedChainRequiresKeyToVerify`）。**删除/覆盖**：锚点（v2）同时锚定两端并整体纳入 MAC——尾部记录最新 `seq+hash`，头部记录本存储合法保留的第一条 `seq+hash`。删尾、整份删除、剥掉锚点 MAC、伪造锚点 MAC 均被抓（`TestAnchorDetectsTailDeletionAndForgery`）；**删头本次收口**：删掉最旧记录或最旧整段后，现存首条 seq 大于锚点 `headSeq`（或被改写导致 hash 不符）即报 `head anchor mismatch`（`TestHeadAnchorDetectsHeadDeletion`/`TestHeadAnchorDetectsWholeSegmentDeletion`），合法保留淘汰会自行推进头部并重写锚点、重启仍通过（`TestHeadAnchorAdvancesOnRetentionEviction`），发现删头后继续写入不会「自愈」抹掉证据（`TestHeadAnchorNotHealedByNewWrites`），头部字段确由 MAC 覆盖且 hash 参与比对（`TestHeadAnchorMAC`）。`TestVerifyLocalBoundary` 钉住删尾/整份删除在无密钥链上已由 OK 变红。**仍 ◐ 的诚实边界**：①**无密钥配置**下锚点文件可被改写，删头仍不可检测（头部锚定只在 MAC 可验证时才是事实，`TestHeadAnchorUnkeyedStillBoundary` 如实钉住）；②「记录 + 锚点一起回滚到某个**历史真实状态**」的截断/回滚攻击（`TestAnchorTruncationBoundary` 如实钉住本地不可检测）；③能重写**全部**段与锚点者可整体降级成无密钥链——这三层只能靠站外集中审计的 Seq 游标与收集端 append-only/只读存储兜底（见下 e)，以及锚点放到本机之外）。**存量兼容**：老记录（`alg` 空/`sha256`）继续按 SHA-256 校验，「先无密钥、后配密钥」的存量审计逐条可验（`TestKeyedChainUpgradesLegacyChain`）；旧版 v1 锚点（只有尾部）继续被接受，下一次写入升级为 v2（`TestAnchorDetectsTailDeletionAndForgery` 覆盖 v1 布局的 MAC 校验路径）。 |
| c) 审计中断，确保日志记录受到保护 | ◐ | `internal/config` `Audit.Required` + `validateAudit`；`internal/runtime/audit.go` `auditWrite`/`AuditState`/`AuditProbe`/`auditDegraded`/`auditFailThresholdFor`；`internal/runtime/runtime.go` `healthAt`、`Write`（点位写入门控）；`internal/northbound/httpapi/httpapi.go` `auditGate`/`isMutating`/`responseBuffer`/`AuditMark`；`internal/audit/forward.go` `Forwarder` | **分两档，默认不改变可用性**。①**默认档（`storage.audit.required=false`，向后兼容）**：审计写失败不回滚业务（审计是事件发生之后的证据，不能因丢证据停采集），但**连续** 3 次失败会让 `/healthz` 从 `ok` 掉到 `degraded` 并挂上 `problems[state=audit-write-failing]`（写明「这段时间的动作没有留痕」），可接进告警；写恢复后 streak 与指标自动清零、问题消除。单次瞬时失败（如短暂争锁）不打红。②**fail-closed 档（`storage.audit.required=true`，本次新增）**：**第一次**写失败即关门（阈值由 3 降为 1——「一条都不能丢」没有理由先放行两条无痕写入）；此后**变更类请求**返回 `503 audit.unavailable` + `Retry-After: 5`，业务处理器根本不执行。读请求与只读语义的 POST（`/api/v1/config/validate`）不受影响：审计故障时运维更需要看清状态、校验配置。门控不止在 HTTP 层——`Runtime.Write` 同样挡一次，因为从站主站（Modbus/OPC UA server）的写不经过北向 API，却同样是会被审计的事实（`TestWriteRejectedWhenAuditGateClosed`）。**单请求的诚实性**：required 模式下 HTTP 层会缓冲变更类响应，并给请求挂一个审计标记；若**这个请求自己的**审计写失败，原本的 2xx 会被改写成 503，消息明确写「操作可能已执行但未留痕，重试前请先核对现场状态」——不把「已生效且已留痕」的谎话说出口。已经返回 4xx 的请求保持原错误（用 503 盖掉 400 会让调用方误以为服务端故障而重试）。**门控是熔断器而不是永久开关**：关门状态下每个变更类请求会尝试一次限流（5s）的探测写——探测成功即清掉失败计数、门重新打开。没有它就会死锁：门关后没有业务写入，磁盘修好了也永远证明不了它好了。**配置期约束**：`storage.audit.required=true` 必须同时开启审计（`enabled=false` 直接拒绝——「拒绝所有写却又不记审计」是把服务变成什么都不做的机器）；审计打开失败本来就让启动/应用失败，所以不存在「required 但存储从未打开」的正常状态。**测试**：`internal/config/audit_required_test.go`（required/enabled 交叉校验、默认值不变）、`internal/runtime/audit_gate_test.go`（首次失败即关门、健康降级文案写明「变更类请求被拒」、探测恢复开门、探测限流、`required=false` 永不 Blocked、`Runtime.Write` 拒绝无痕写并在探测恢复后放行）、`internal/northbound/httpapi/audit_gate_test.go`（变更类 503 且处理器未执行、只读请求/只读 POST 不受影响、未知写方法也拦、探测成功放行、审计失败把 2xx 改写为 503 且说明「可能已执行」、4xx 不被掩盖、缓冲响应与直连逐字节一致、`required=false` 完全向后兼容、`/audit/stats` 暴露 required/blocked）。18 个变异体（阈值不降、永不 Blocked、失败不计数、健康不降级、文案丢失后果、探测永远失败/不限流、白名单失效、门控恒放行、不探测、不改写 2xx、连 4xx 也改写、缓冲丢响应头、标记不生效、`Runtime.Write` 不挡）均先编译通过再变红、还原复绿。**仍 ◐ 的原因**：①审计是进程内库而非独立受保护进程——`healthz` 与 503 只能让运维面看见并止住**后续**写，无法阻止有 OS 权限者 `kill -9`、改目录权限或直接写段文件（进程级保护依赖 OS/部署：systemd 保护、只读挂载、独立低权限账户）；②失败那一条审计记录本身仍会丢（无痕的那次写无法撤销），只能在响应里如实说明；想做到「先审计、后写设备」需要两阶段提交，会引入设备侧双写不一致，取舍是**报告不可信**而不是假装原子；③门控覆盖北向 HTTP、Modbus/OPC UA 从站写与点位写入，但**不覆盖**内部定时任务（如报警状态机、`outbox` 重投）——它们不改变现场设备状态，重投还会被收集端按 `seq` 去重。 |
| d) 保证日志记录时间准确性 | ✓ | `internal/clockmon`；`/api/v1/health` `clock` 块 | 系统时钟跳变检测（向前/向后）落在 health，并有 3 个指标；审计时间戳用 UTC（`time.Now().UTC()`）。 |
| e) 对审计进程保护，防止未授权中断；集中审计 | ◐ | `internal/audit/audit.go` 有界保留 + `/api/v1/audit/verify`；`internal/audit/forward.go` `Forwarder`；`internal/runtime/audit.go` `startForwarder`/`auditForwardLoop` | 已落地审计记录保护与防篡改。**集中审计已提供软件侧通道**（本次新增）：`storage.audit.forward` 把本地审计记录按 Seq 游标以 at-least-once 语义 POST 到站外 HTTPS 收集端（SIEM/日志平台），NDJSON 批 + 可选 HMAC-SHA256 签名（`X-UIC-Signature`），密钥经环境变量 `UIC_AUDIT_FORWARD_SECRET` 注入、不随配置下发；URL 强制 https（配置期拒绝 http 与内嵌凭据），POST 成功才推进游标，失败/空洞/链重置均如实记指标与日志。本地哈希链解决「单机被改能发现」，外发解决「机器没了审计还在」。**外发客户端拒绝跟随重定向（本次新增）**：`ValidateForwardURL` 只约束了配置的初始 URL 必须是 https，而 `http.Client` 默认跟随最多 10 次重定向——一个 `302 Location: http://…` 就能把整批审计记录明文外泄或改投，`NewForwarder` 因此为外发客户端钉死 `CheckRedirect`，任何重定向一律显式失败（不推进游标、按既有路径记指标），注入的 `*http.Client` 只在副本上改策略（`TestForwardRefusesRedirect`/`TestForwardDefaultClientRefusesRedirect`/`TestForwardDoesNotMutateInjectedClient`，3 变异体）。**仍 ◐ 的原因**：收集端是部署方资产（本软件只做可被任意接收方解析的 NDJSON，不内置收集端）；保留期短于收集端停机时间会有一段 Seq 空洞（不假装完整，记 `uic_audit_forward_gap`）；审计进程级保护仍依赖 OS/部署。 |
| 审计记录查阅与保护 | ✓ | `internal/rbac` `PermAuditRead`；`GET /api/v1/audit`/`verify`；`internal/audit` 导出 | 审计查询/校验/统计属 `audit.read`（admin 独占）；导出脱敏。 |

### 1.4 数据完整性（控制点 8.1.4）

| 等保要求（第三级） | 状态 | 实现与出处 | 说明 |
|---|---|---|---|
| a) 重要业务数据完整性鉴别（传输/存储） | ✓ | `internal/audit/audit.go` `chainDigest`（未配密钥 SHA-256 / 配 `UIC_AUDIT_CHAIN_KEY` 时 HMAC-SHA256）；`internal/northbound` 各写端点参数校验 | 审计记录用哈希链做完整性保护：配链密钥后是**带密钥**的 HMAC-SHA256，本地无密钥者无法伪造（防伪造/删尾的边界见 1.3 b）。配置/指令等写入在配置期与写前做结构化校验与边界检查（如点位越界/溢出在写报文前拒绝）。 |
| b) 重要数据存储完整性 | ✓ | `internal/config/config.go` `VersionOf`（SHA-256）；`internal/upgrade/upgrade.go` 逐文件 SHA-256 | 配置落盘前算 `VersionOf`（canonical SHA-256，排除 cluster），版本快照带内容哈希（`config.go` 快照 hash 比对）；离线升级包逐文件 SHA-256 重算比对（`upgrade.go:317`，`cmd/uic/pkg_test.go` `TestUpgradeTamperedRejected`）。 |
| c) 发布产物来源真实性与完整性（供应链加固） | ✓ | `internal/release`（清单 + ed25519 签名）；`cmd/uic/release.go` `release sign`/`verify`；`Makefile` `release-sign`/`release-verify` | **已修复 R-6**：发布目录内散装产物（三平台二进制 + SBOM）生成 `release-manifest.json`（version/commit/createdAt + 逐产物 sha256/大小），用 ed25519 对清单原文签名（`release-manifest.sig`）。验签覆盖「清单原文」、完整性覆盖「每个产物的 sha256 + 大小」；默认拒绝未签名清单（`ErrUnsigned`），`-allow-unsigned` 才放行并告警；公/私钥长度严格区分、清单路径只允许 base name 防目录遍历；未声明文件默认告警、`-strict` 判失败。私钥/公钥经环境变量注入不落盘。属供应链加固（超出等保最低要求），但直接支撑 §1.7「安装必要运行补丁」与 §2 R-6 的处置证据。 |

### 1.5 数据保密性（控制点 8.1.4）

| 等保要求（第三级） | 状态 | 实现与出处 | 说明 |
|---|---|---|---|
| a) 重要业务数据传输保密性 | ◐ | `cmd/uic/main.go:463` TLS；`internal/tlscert` `ClientConfig`；`internal/mqtt` `Options.TLS`；`internal/model` `Transport.TLS*`；`internal/config` `MQTT.TLS*` | 北向 API 支持 TLS（见 1.1 c）。**MQTT 链路已支持 TLS**（本次加固，此前 `transport.tls` 字段被静默忽略、等保表误标为已支持）：南向 `transport.tls`、北向 `northbound.mqtt.tls` 显式开启，信任来源为系统根或 `tlsCA` PEM，双向 TLS 用 `tlsCert`/`tlsKey`（必须成对），主机名校验始终开启且协议下限钉 TLS 1.2；TLS 未开启时出现证书字段、或驱动未声明 `Meta.TLSTransports` 却配 `tls=true`，**配置期直接拒绝**（`config.Validate`），握手失败也不回退明文。**其余南向协议**（OPC UA 仍 None/None、Modbus/S7 等无传输层加密）的保密性依赖现场 VPN/隔离，属部署域。**北向 webhook 上报拒绝跟随重定向（本次新增）**：webhook 载荷是设备遥测、请求头还可能有运维配置的鉴权自定义头（如 `X-Api-Key`），而 Go 的 `http.Client` 只在**跨域**重定向时剥离 `Authorization`，其它自定义头会原样转发——一个 `302` 就能把遥测与凭据投递到非配置目标。`newWebhookClient` 钉死 `CheckRedirect` 一律显式失败，outbox 保留记录（at-least-once）并告警而非静默改投（`TestWebhookSinkRefusesRedirect` + 正对照 `TestWebhookClientDeliversWithoutRedirect`，2 变异体）。配置文件凭据已加密存储（见 1.5 b）。**集群控制面载荷已加密（本次新增）**：集群模式下配置经 raft 复制，`runtime.ApplyConfig` 在有 KEK 时先用 `config.Manager.SealControlPayload` 把 canonical 配置（含链路口令）封装成 `sealedConfig` 再提交，状态机快照整份封装；接收端 `OpenControlPayload` 用同一 KEK 解开，无 KEK/KEK 不匹配即 fail-closed（绝不把密文当明文 apply）。这堵住「凭据绕过配置文件信封加密、又明文进入 raft 日志/快照与节点间网络」的旁路。**raft 节点间传输已支持 mTLS（本次新增）**：`cluster.tls`（`enabled`/`certFile`/`keyFile`/`caFile`）开启后，`internal/consensus/tls.go` 的 `tlsStreamLayer` 用 `tls.NewListener`/`tls.Client` 承载 raft transport，协议下限钉 TLS 1.2；服务端 `ClientAuth=RequireAndVerifyClientCert` + `ClientCAs` 要求并验证对端证书，客户端 `RootCAs` 验证服务端，构成双向认证（mTLS）。`config.validateClusterTLS` 在配置期 fail-fast：启用却缺 cert/key/ca、或半配证书一律拒绝，**绝不静默退回明文 transport**；证书加载失败在启动期（`runtime.buildClusterTLS`）即拒绝。`raft.NewTCPTransport` 仅在未启用 `cluster.tls` 时使用（opt-in，向后兼容存量集群）。**仍 ◐ 的诚实边界**：`cluster.tls` 默认不开启，未启用时节点间仍是明文 TCP，需现场网络隔离；**其余南向协议**（OPC UA 仍 None/None、Modbus/S7 等无传输层加密）的保密性依赖现场 VPN/隔离。 |
| b) 重要数据存储保密性 | ✓ | `internal/config/envelope`（AES-256-GCM 信封加密）；`internal/config` `encryptChannelSecrets`/`decryptChannelSecrets` | **已修复 R-2**：配置内链路凭据（MQTT/OPC UA 用户名口令）写盘前用信封加密（`enc:v1:` 前缀密文），读盘后解密还原明文给驱动。KEK 来源：环境变量 `UIC_CONFIG_KEK`（推荐，专用密钥）或派生自 `server.token`（回退）。未注入 KEK 时明文落盘（向后兼容存量配置）；KEK 不匹配/密文被篡改时 fail-closed（解密失败拒绝加载）。存储格式 `enc:v1:base64(nonce‖ciphertext+tag)`，纯标准库 `crypto/aes`+`crypto/cipher`，符合 ADR-0001 零第三方依赖。**集群 raft 存储已纳入同一 KEK（本次新增）**：raft 日志条目中的配置载荷与状态机快照文件（raft FileSnapshotStore）此前会以明文落盘，绕过了配置文件的信封加密；现在有 KEK 时两者都用 `SealControlPayload` 封装（带 `uic:control:v1` 域标签），bbolt 日志与快照文件里不再出现链路口令明文。未注入 KEK 时仍是明文（与配置文件同姿势）。 |

### 1.6 数据备份恢复（控制点 8.1.4）

| 等保要求（第三级） | 状态 | 实现与出处 | 说明 |
|---|---|---|---|
| a) 提供本地数据备份与恢复 | ✓ | `internal/config` 版本快照（`VersionConfig`/`Rollback`）；`internal/history` NDJSON 分段 | 配置有版本快照 + 一键回滚（`Rollback`，每次回滚产生新版本）；采集历史以 NDJSON 分段落盘 + 保留策略。 |
| b) 提供异地实时备份（关键数据） | ◐ | `internal/outbox`；`internal/northbound` MQTT/Sparkplug | 关键数据经 MQTT（QoS1，retained 状态）/ Sparkplug B 实时外发到 Broker，可异地消费——「异地」由 Broker 部署位置决定，软件提供实时外发通道。**但**这是「实时外发」而非「定时备份到异地容灾系统」，后者属运维域。 |
| c) 剩余信息保护：释放前清除敏感信息 | ◐ | `internal/secret` `Wipe`；`cmd/uic/main.go` `injectConfigKEK`（`isecret.Wipe(kek)`）；`cmd/uic/release.go` `releaseSignCmd`（`isecret.Wipe(privBytes)`）；`internal/runtime/backends.go` `redactedValue`；`internal/config/envelope` 凭据加密；`internal/history` 段文件 0o600、目录 0o700；`internal/outbox` WAL 段 0o600、目录 0o700；应用日志文件 0o600（`internal/runtime` `New`） | `GET /config` 与诊断包返回脱敏（凭据替换为 `***`，`backends.go:redactValue`）；**内嵌凭据串已收口（本次新增）**：字段名不像凭据、但字符串值里内嵌 `password=`/`token=` 等 `key=value` 的形态（真实存在：SL 651 与 DLT645 驱动把通信密码编进 `labels.options`，如 `retries=2,password=1234`），此前会整串明文回显——`hasInlineSecret` 按逗号/分号/空白切分，任一 `k=v` 的 `k` 命中 `driver.LooksSecret` 时把**整串**替换为 `***`（不内嵌 `***`，使 `resolvePlaceholders` 走「同路径整体 == ***」的既有回填路径，避免把设备口令写坏）；无凭据的 options 原样保留，不过度脱敏。枚举用户绝不回显 Token/哈希（`TestUsersNeverExposeTokens`）；升级私钥经 `-privkey` 传入不落盘；配置文件里的链路凭据已加密存储（见 1.5 b）。**落盘数据文件权限已收紧（本次新增）**：历史采样段从 0o644 收紧到 0o600、目录从 0o755 收紧到 0o700（`internal/history`）——段里是带设备/点位标签的时序数据，目录 0o755 会让同机其它用户列出全部段文件名与边车元数据（哪些设备/点位在何时有多少采样），对「剩余信息保护」是不必要的暴露；与 `internal/audit` 同姿势，`TestDirAndSegmentMode` 钉住（FS 不保留权限位时 skip），变异（目录 0o700→0o755）先编译通过再变红、还原复绿。outbox WAL 段从 0o644 收紧到 0o600、目录从 0o755 收紧到 0o700（`internal/outbox`）——WAL 里是断网时尚未投递的北向载荷（MQTT/Sparkplug 设备读数），同姿势，`TestDirAndFileMode` 钉住。应用日志文件从 0o644 收紧到 0o600（`internal/runtime` `New` 的 `OpenFile`）——日志带设备 ID/错误文本、极端情况夹带上报载荷片段，路径由运维任意配置，不该默认对同机其它用户可读，`TestLogFileMode` 钉住。**journal.ndjson 同样从 0o644 收紧到 0o600（本次新增）**——它和 history 段、outbox WAL 同源（设备遥测的变化留痕），此前漏在 0o644，同机其它用户能读到「哪些设备/点位在何时变化」；`TestJournalFileMode` 钉住（FS 不保留权限位时 skip），变异（0o600→0o644）先编译通过再变红、还原复绿。**敏感信息用后清零已落地（本次扩展）**：`internal/secret.Wipe` 提供尽力清零原语（写零并汇进逃逸到全局的 blackhole，抵抗死存储消除），已接进 7 条真实材料路径——① `injectConfigKEK` 在 `SetKEK` 拷出 KEK 副本后清零环境变量解出的 base64 字节 / token 派生结果；② `release sign` 命令行自身那份 hex 解码私钥；③ 新增 `release.Sign` 内部由 `decodePrivateKey` 解出、真正用于 `ed25519.Sign` 的那份副本（此前只清了②，签名用的副本随作用域交给 GC）；④ `envelope.Encrypt` 的明文 `[]byte` 副本、`envelope.Decrypt` 的 GCM 明文与 base64 解码缓冲（**失败分支用 `defer` 一并清零**——有人在喂篡改密文时，raw 反而更需要清）；⑤ `tlscert.Generate` 的自签私钥 PEM 与 DER；⑥ `tlscert.ClientConfig` 的出站 mTLS 客户端私钥 PEM——**把 `tls.LoadX509KeyPair` 换成显式读取**，因为库内读盘的缓冲调用方拿不到句柄、根本无从清零，这是本控制点最典型的漏点；以及 CA PEM；⑦ `config.Open`/`loadVersion` 的配置文件与版本快照正文（未注入 KEK 时正文里是明文凭据；`loadVersion` 因此**不再把原始字节返回给调用方**，两个调用方都不需要它）；⑧ `mqtt.ConnectPacket` 的报文正文与 `Client.Connect` 写出的 CONNECT 报文——MQTT 3.1.1 的 Password 是明文字段，连接可能持续数小时，不清零等于让口令在整个连接生命周期驻留。每处都配了白盒测试（`internal/secret`、`config/config_wipe_test.go`、`config/envelope/envelope_wipe_test.go`、`tlscert/tlscert_wipe_test.go`、`release/release_wipe_test.go`、`mqtt/mqtt_wipe_test.go`）：用包级 `var wipe = secret.Wipe` 接缝替换成 spy，断言「清之前的快照确实含那段明文/私钥」（证明清的是真材料而不是等长无关缓冲）、「清之后同一块内存全零」，并同时断言返回值/握手/验签仍然正常——其中 `tlscert` 的两条用例真跑一次 TLS 与双向 TLS 握手，`mqtt` 的用例真跑一次到 fake broker 的 CONNECT。14 个变异体（各清零点逐个移除、失败分支不清、私钥 PEM 只清一半、先清零后复制明文）均先编译通过再变红、还原复绿。**仍 ◐ 的诚实边界**：Go 的 string 不可变，命令行传入的 hex 私钥、`os.Getenv` 的原始字符串、配置里解析出的 `Password` 字段（`model.Channel.Password`）、`tls.Certificate` 内部已解析的私钥结构都无法原地清零（语言层固有限制，已在 `secret` 包注释如实声明，不假装做到）；清零是「纵深防御的尽力而为」而非密码学保证——不排除 GC 拷贝、寄存器残留、core dump 仍可能带出密钥；`string([]byte)` 是否零拷贝由编译器决定，本实现在需要「先清零、后使用」的地方（如 `envelope.Decrypt`）显式复制再清，避免清零把返回值抹成 NUL（这个陷阱在开发期真实触发过）。彻底消除需依赖进程内存锁定 / 安全交换分区 / 禁用 core 等 OS/部署手段。
|

### 1.7 入侵防范（控制点 8.1.4）

| 等保要求（第三级） | 状态 | 实现与出处 | 说明 |
|---|---|---|---|
| a) 遵循最小安装，仅开放必要服务/端口 | ✓ | `cmd/uic/main.go` listener；`internal/northbound/httpapi` 路由 | 单一 HTTP 端口，仅注册北向 API 路由（`route(...)`）；采集/北向外向按需启用，无多余守护端口。 |
| b) 最小授权，及时关闭不需要的会话 | ✓ | `internal/rbac/rbac.go`；`internal/auth` `Reloadable.Revoked`/`RevokeUser`/`RevokeAll`；`internal/northbound/httpapi/httpapi.go:authenticate` + `authRevoke`/`authRevokeAll` | 最小授权已落地（1.2）。**「关闭不需要的会话」**：HTTP 服务设 `ReadHeaderTimeout`/`IdleTimeout`/`MaxHeaderBytes`（`main.go:441`），**会话闲置超时已落地（已修复 R-3）**——`Policy.SessionAlive` 对每个 Token 记录最后成功时间，闲置超 `idleTimeout`（默认 30 分钟）即拒绝并要求轮换。**主动吊销已落地**：`POST /api/v1/auth/revoke`（body: `{"user":"..."}`）立即吊销指定用户全部 Token 哈希，不等超时；`POST /api/v1/auth/revoke-all`（body: `{"except":"<token>"}`）吊销全部 except 豁免调用方；吊销按 Token 哈希记、不随 `Set` 热更新丢失，Open 模式拒绝。`authenticate` 在 TokenFresh/SessionAlive 后新增 `Revoked` 检查，吊销立即生效。 |
| c) 限制远程管理端口、防暴力破解 | ✓ | `internal/auth/policy.go` `Policy.Allow`/`RecordFailure`；`internal/northbound/httpapi/httpapi.go` `guard` | 已修复 R-3。**登录失败锁定**：`Policy.RecordFailure` 累计 per-IP 失败，达 `maxAuthFailures`（默认 5）锁定 `lockoutDuration`（默认 15 分钟），锁定期间 `guard` 前置 `Policy.Allow` 直接 429（不进认证、不污染审计）；**全局熔断**防分布式绕过（窗口内累计 `globalMaxFailures` 触发全站拒绝）；**可信代理白名单**防反代部署下按反代 IP 误锁。全部可经 `server.auth` 配置。 |
| d) 安装必要运行补丁/安全加固 | ✗ | — | 缺口：补丁/加固属运维域，软件不内置。 |
| e) 主机入侵防范（防恶意代码） | ✗ | — | 不在本软件范围（依赖部署主机）。 |
| — 浏览器侧安全加固（安全响应头） | ✓ | `internal/northbound/httpapi/httpapi.go` `ServeHTTP` | 所有响应（含 401/404、CORS 预检）统一设置：`X-Content-Type-Options: nosniff`（禁止内容嗅探把 JSON 当 HTML/脚本解释）、`X-Frame-Options: DENY`（禁止被页面嵌入，防点击劫持）、`Referrer-Policy: no-referrer`（外跳不泄露管理端 URL）、`Cache-Control: no-store`（配置/审计/凭据响应不允许中间代理缓存）；**本进程自己以 TLS 提供服务时**（`server.tls.enabled` 经 runtime 传到 `httpapi.Options.HSTS`）额外设置 `Strict-Transport-Security: max-age=31536000`，把后续访问钉死在 HTTPS（防「首次被降级到明文后一直明文」）。HSTS 刻意不加 `includeSubDomains`——API 可能与其它服务共享父域，把 HSTS 扩散到整个父域不是本服务的权限；明文部署（`enabled=false` 或反代终止 TLS）不发送，避免把没有 TLS 的域钉死（`TestHSTSHeaderOnlyWhenTLS` + `internal/runtime/hsts_test.go` 钉住接线，5 变异体：无条件发/从不发/条件取反/接线恒 false/接线取反）。SSE 端点随后覆盖为 `no-cache, no-transform`，保留流式语义。属纵深防御：API 本身不渲染 HTML，但这些头消除了浏览器端把 API 响应误用的可能。 |

### 1.8 恶意代码防范 / 资源管理（控制点 8.1.4）

| 等保要求（第三级） | 状态 | 实现与出处 | 说明 |
|---|---|---|---|
| 内存/协程等资源滥用防护 | ✓ | `internal/outbox` 有界；`internal/audit` 有界；`internal/history` 保留策略 | Outbox/审计/历史均**有界**（防写满磁盘拖垮采集，见 `audit.go:11` 注释）；watchdog 防采集中枢卡死。**驱动 panic 已收敛在设备内（本次新增）**：采集跑在每设备一个的独立协程里，驱动解析的是来自网络的不可信字节，一个畸形帧（越界切片/空指针）完全可能 panic；此前 panic 会从采集协程冒到进程顶层，**一台坏设备让整个网关（含所有其它设备与北向 API）停摆**。`internal/scheduler` 的 `safeCycleCall`/`safeClose`/`safeWrite` 把 `Collect`/`Probe`/`Close` 以及**写路径**（`SubmitWrite` 的 `fn`）的 panic 收敛成 `ErrInternal`（计入熔断、走退避，反复 panic 后进入慢速探活）——写路径的调用方不止 HTTP（从站主站 Modbus slave writer、OPC UA server 经 `Runtime.Write → SubmitWrite` 触发下游写，跑在各自 server 协程里、无 HTTP recover），故 recover 落在调度器层统一生效，并记 `uic_driver_panics_total` 与完整栈日志（不吞证据）；`TestCollectPanicIsContained`/`TestSafeCycleCallRecoversPanic`/`TestSafeCloseRecoversPanic`/`TestRemoveClosePanicIsContained`/`TestSchedulerClosePanicIsContained`/`TestSubmitWritePanicIsContained`，7 变异体。**网络服务端连接级 panic 同样收敛（本次新增）**：Modbus TCP 从站与北向 OPC UA 服务端在每条连接一个的协程里解析外部客户端发来的不可信字节，此前无 `recover`，一个畸形 PDU/OPC UA 消息触发越界 panic 就会崩掉整个网关（远程 DoS）；现在 TCP 连接、串口循环（转 error 走重开退避避免热转）与 OPC UA `serveConn` 各自 recover（记日志、断连、计 `Stats.BadFrames`），`TestConnPanicDoesNotKillServer`/`TestSerialLoopPanicIsContained`/`TestConnPanicIsContained`，4 变异体。属「资源管理/可用性」可落地的软件侧证据。 |
| 输入校验（防注入/畸形） | ✓ | `internal/config` `Validate`（`DisallowUnknownFields`）；各驱动写路径边界校验 | 配置解码 `DisallowUnknownFields`（`backends.go:44`）；协议驱动写路径在发报文前拒绝越界/带小数/溢出/超长（见驱动 SDK spec，如 ENIP/S7 写路径）。**北向认证管理端点的请求体已加边界与错误处理（本次新增）**：`POST /api/v1/auth/revoke` 与 `/auth/revoke-all` 此前直接 `json.Decode(r.Body)` 而不加 `MaxBytesReader`，超大 body 会无界读取；`revoke-all` 还用 `_ = Decode` 吞掉错误，一个截断的 `{"except":` 会被当成「无豁免」而吊销全部会话（含调用方自己）——现在畸形/超大 body 回 400、空 body 仍合法，测试 `TestAuthRevokeAllRejectsMalformedBody`/`TestAuthRevokeRejectsOversizedBody`，3 变异体。 |

---

## 2. 已知缺口与风险登记

等保三级测评若以本软件为被测对象，以下项是**必须正视的缺口**，按风险等级排列：

| 编号 | 缺口 | 对应控制点 | 风险 | 处置建议 |
|---|---|---|---|---|
| **R-1** ✅已修复 | ~~TLS 开启但缺证书时静默回退明文 HTTP~~：已改为 fail-closed——`enabled` 无证书文件且无 `auto` 时配置期（`config.validateServerTLS`）直接拒绝，不再静默降级；同时实现 `server.tls.auto` 自动生成自签证书（`internal/tlscert`，纯标准库），免证书分发即可拿到传输加密 | 安全通信 / 数据保密性 (传输) | ~~高~~ 已消除 | 已落地并测试守护（`tlscert.TestGenerateProducesUsableCert` 证书可用、config `TestValidateServerTLS` 三合法两非法形态）。自签不提供来源可信，生产仍建议 CA 证书。 |
| **R-2** ✅已修复 | ~~配置内链路凭据明文存储~~：已改为信封加密——`internal/config/envelope`（AES-256-GCM）+ `config.encryptChannelSecrets`/`decryptChannelSecrets`，写盘加密、读盘解密，KEK 来自 `UIC_CONFIG_KEK` 环境变量或派生自 `server.token`；未注入 KEK 时明文落盘（向后兼容），KEK 不匹配/篡改时 fail-closed | 数据保密性 (存储) / 剩余信息保护 | ~~中~~ 已消除 | 已落地并测试守护（`envelope.TestRoundTrip`/`TestTamperDetection`/`TestWrongKEK`、`config.TestConfigEnvelopeEncryption` 端到端）。3 个变异体验证。自签证书不提供来源可信，生产仍建议专用 KEK（环境变量）+ 定期轮换。 |
| **R-3** ✅已修复 | ~~无登录失败锁定 / 无会话超时退出~~：已落地 `internal/auth/policy.go`——per-IP 失败锁定（`maxAuthFailures` 默认 5 次/`lockoutDuration` 默认 15 分钟）+ 全局熔断防分布式绕过（`globalMaxFailures` 默认 20/`globalFailureWindow` 默认 5 分钟）+ 会话闲置超时（`idleTimeout` 默认 30 分钟，`SessionAlive` 按 Token sha256 记最后成功时间）+ 可信代理白名单（XFF 防误锁）。全部经 `server.auth` 配置，零值回退等保基线。同时修复 `ServeHTTP.authorized` 单凭据前置认证与 `guard` 双重认证割裂（错 token 在入口即被拦、policy 收不到失败事件）的设计缺陷 | 身份鉴别 b) / 入侵防范 c) | ~~中~~ 已消除 | 已落地并测试守护（`auth` 14 单测 + `httpapi` 4 集成测试：IP 锁定、全局熔断、会话超时、可信代理 XFF）。3 个变异体验证（RecordFailure 不计数、SessionAlive 超时放行、Allow 锁定失效，均先编译通过再变红）。 |
| **R-4** ✅已修复 | ~~无口令到期强制更换~~：已落地 `server.users[].tokenIssuedAt` + `server.auth.tokenMaxAge`——`Policy.TokenFresh` 在 `authenticate` 检查 `now - issuedAt < maxAge`，超期拒绝（401）；未配 `tokenIssuedAt`（存量/legacy）或 `maxAge` 为零时**不强制过期**（向后兼容）；配置层校验 RFC3339 | 身份鉴别 d) | ~~中~~ 已消除 | 已落地并测试守护（`auth` 8 过期单测 + `httpapi` 4 集成测试：超期拒绝、有效期内通过、legacy 永不过期、maxAge=0 不检查）。3 个变异体验证（TokenFresh 恒真、toConfig 不传 maxAge、TokenIssuedAt 恒 false，均先编译通过再变红、还原复绿）。 |
| **R-5** ◐已收口（不可达条件硬化） | **依赖与工具链漏洞面按构造为零，但工具链自身仅 1 条已知 advisory**（ADR-0004：GO-2026-6859，1.26.11 修复）：该 advisory 在本仓代码级核实为**不可达**（body 读与响应头写不并发、httpapi 零 goroutine），bump 1.26.11 在 GOSUMDB=off 环境会破坏默认构建，故维持固定 1.26.10。**不可达前提已由 AST 测试硬化**——`internal/northbound/httpapi/toolchain_guard_test.go` 断言「包内零 goroutine + `MaxBytesReader` 锁定 5 处（含认证管理端点两处，均同步读完再写响应）」，一旦引入并发读 body 立即变红强制重评 | 安全审计 / 入侵防范 | 低：advisory 不可达且现由测试强制维持；bump 仍受 GOSUMDB=off 阻断 | 维持 ADR-0004 决策；升 1.26.11 需同时启用 sumdb 或 vendor 工具链（ADR §5.3 触发器 #2）。ADR §5.2「靠 code review 维持」的缺口已由 AST 测试收口。 |
| **R-6** ✅已修复 | ~~发布通道产物无签名/验签~~：已落地 `internal/release`——`release-manifest.json` 绑定版本/提交/生成时间与逐产物 sha256/大小，`release-manifest.sig` 为清单原文的 ed25519 签名；`uic release sign|verify` + `make release-sign/release-verify`；默认拒绝未签名清单，公/私钥严格区分，路径只允许 base name，产物 sha256+大小双重校验 | 数据完整性 (供应链) / 入侵防范 d) | ~~中~~ 已消除 | 已落地并测试守护（`internal/release` 25 单测 + `cmd/uic/release_test.go` 8 端到端测试）。3 个变异体验证（验签结果被忽略、跳过 sha256 比对、未签名默认放行，均先编译通过再变红、还原复绿）。私钥只经环境变量注入，不落盘、不入仓；生产建议专用密钥 + 定期轮换。 |

> **为什么不在本表把这些标成 ✓**：本仓的安全设计有一条自我纪律（见 `06-nfr.md` §8 安全红线与驱动能力「能力位=实际行为」原则）——**不确定时不虚标**。等保对照表的每一条都是采购/测评要采信的证据，虚标一条就会让整张表的合规性崩塌。因此缺口一律如实登记在 §2，并给出可执行的处置建议。

---

## 3. 不在软件范围内的控制点

以下等保 2.0 控制点**不是本仓软件能覆盖的**，需由部署方的整体架构与运维体系满足。列出以免采购方误读为「软件已含」：

- **安全物理环境**（8.1.1）：机房、设备、介质物理防护——纯设施侧。
- **安全通信网络**（8.1.2）网络层：网络架构划分、传输保密性（网络层）、网络整体可证——依赖部署网络拓扑；本软件仅提供传输加密能力（API TLS、协议 TLS），不提供网络层隔离。
- **安全区域边界**（8.1.3）：边界防火墙、入侵检测/防御、边界完整性——安全设备侧。
- **安全管理中心**（8.1.5）：系统管理/审计管理/安全管理三员分立、集中管控、日志集中分析——需 SOC 平台；本软件提供审计导出与三角色分离的**雏形**，但集中化属平台侧。
- **安全管理制度 / 机构 / 人员 / 建设 /运维**（8.1.6–8.1.10）：管理类要求——组织侧。

---

## 4. 验证与复核

本表的每一条「✓ / ◐」都对应**可运行、可复核**的代码与测试：

- 身份鉴别：`internal/auth` `auth_test.go`（Open 模式、sha256-only 凭据不接受明文、用户枚举不泄露 Token、弱口令拒绝）+ `policy_test.go`（per-IP 锁定与解锁、全局熔断与窗口重置、会话闲置超时、可信代理 XFF 提取、默认阈值）+ `internal/northbound/httpapi/httpapi_test.go` 集成测试（IP 锁定、全局熔断、会话超时、可信代理 XFF 端到端）。
- 认证策略配置：`internal/config`（`AuthPolicy` 字符串时长 ↔ `auth.AuthPolicy` 时长转换、`User.TokenIssuedAt` RFC3339 解析，见 `runtime.go` `buildAuth`）。
- 访问控制：`internal/rbac/rbac_test.go`（未知角色拒绝、危险命令归 `command.danger`）。
- 诊断导出文档级粒度：`internal/runtime/diagnostics_artifact_test.go`（9 类工件名分发、未知名报错、可选子系统 outbox/history 未启用时报错而非空文件、启用后返回内容、bundle 重构后仍含全部基础条目）+ `internal/northbound/httpapi/httpapi_test.go`（`TestDiagnosticsArtifact` 逐工件 Content-Type/文件名/内容、`TestDiagnosticsArtifactBackendError`、`TestDiagnosticsArtifactUnavailable` 哨兵映射 404）+ `rbac_test.go` `TestRBACEndpoints`（viewer 不能拉单工件、未知名 404）。变异验证：switch 漏分支 / 未知名放行 / outbox 缺失守卫移除 / MIME 表删条目 / 未知 artifact 返回 200 均先编译通过再变红、还原复绿。
- 主动吊销会话：`internal/auth/auth_test.go`（`TestHashesOf` 单/多 Token 查找 + 同名多 Token 直接构造 Store、`TestRevokeUser` 吊销/重复幂等/其他用户不受影响、`TestRevokeAll` except 豁免 + Open 模式 no-op + `TestRevokePersistsAcrossHotSwap` 热更新持久）+ `internal/northbound/httpapi/httpapi_test.go`（`TestAuthRevoke` 端到端：吊销后 401、except 豁免、Open 模式 409）+ `rbac_test.go` `TestRBACRevokeEndpoints`（viewer/operator 403、admin 200）。变异验证：authenticate Revoked 检查移除 / RevokeUser 不写入 / RevokeAll except 移除——三处均先编译通过再变红、还原复绿。
- 安全审计：`internal/audit/audit_test.go`（哈希链成立、篡改被抓、**中间**删除被抓、重启续链、段文件 0o600、目录 0o700、淘汰后可校验、`Since` 游标读取跨段；**能力边界** `TestVerifyLocalBoundary` 现已把删尾/整份删除判为红、无密钥链上的删头与「记录+锚点一起回滚」仍不可检测，若将来引入外部单调锚点该测试会变红并须同步升格对照表）、`internal/audit/audit_keyed_test.go`（**带密钥链与锚点**：HMAC 链校验与 Keyed/Unkeyed 计数、修改内容后按无密钥算法重算整条链仍被抓、无密钥读带 MAC 链必须失败、删尾/删锚点/无 MAC 锚点/错误 MAC 锚点均为红、老链升级为带密钥链逐条可验、锚点 0o600 且无残留临时文件、`TestAnchorTruncationBoundary` 如实钉住「整体回滚本地不可检测」）、`internal/audit/audit_head_test.go`（**头部锚定**：删头/删整段被判 `head anchor mismatch`、还原后复绿、发现后继续写入不「自愈」、合法保留淘汰推进头部且重启仍通过、头部字段纳入 MAC 且 hash 参与比对、掉电尾段与合法淘汰同时发生时只推进头部保留原尾部（不洗白尾部截断、不误报删头）、无密钥配置下删头仍不可检测的诚实边界）、`internal/runtime/audit_chain_test.go`（`UIC_AUDIT_CHAIN_KEY` 接线：未设/非法/过短/合法、非法密钥让启动失败、配密钥后新记录走 HMAC 且 Verify 报 Keyed>0）、`internal/runtime/audit_health_test.go`（`TestAuditWriteFailureEscalatesToHealth`：连续 3 次审计写失败 → `/healthz` `status=degraded` + `problems[state=audit-write-failing]` + `uic_audit_write_failing=1`，换新存储写成功 → streak/指标/问题清零）、`internal/audit/forward_test.go`（NDJSON+HMAC 端到端投递、无密钥仅依赖 TLS、失败不推进游标、重启按游标续发、空洞告警、链重置归零、http/内嵌凭据/损坏游标拒绝）、`internal/runtime/audit_forward_test.go`（外发接进 runtime、失败不影响审计与业务）、`internal/config/config_test.go` `TestValidateAuditForward`（外发需开启审计、https 强制、batch/interval/timeout 边界）。
- 数据完整性：配置 `VersionOf` 快照哈希、升级包逐文件 SHA-256（`upgrade_test.go`、`cmd/uic/pkg_test.go` `TestUpgradeTamperedRejected`）。
- 发布通道：`internal/release/release_test.go`（签名 round-trip、未签名默认拒绝、篡改清单/产物、错误公钥、大小不符、路径遍历、重复文件名、密钥长度严格校验）+ `cmd/uic/release_test.go`（sign→verify 端到端、错误公钥/篡改产物/未签名/-strict 的退出码）。
- 剩余信息保护（用后清零）：`internal/secret/secret_test.go`（`TestWipeZeroes` 全零、`TestWipeNilAndEmpty` 空输入不 panic、`TestWipeNonEmptyAfter` 原地清零不影响底层数组其他位置）+ `cmd/uic/release_test.go` `TestReleaseSignVerifyEndToEnd`，以及本次新增的六组白盒用例（统一用包级 `var wipe = secret.Wipe` 接缝做 spy，断言「清之前含真材料、清之后全零、返回值不受影响」）：`config/envelope/envelope_wipe_test.go`（Encrypt 明文副本、Decrypt 明文+raw、**失败分支也清 raw**、返回的明文不被清零误伤、调用方 string 不被改动）、`config/config_wipe_test.go`（Open 正文含明文口令、loadVersion 快照正文、读失败时无缓冲可清）、`tlscert/tlscert_wipe_test.go`（自签私钥 PEM+DER、出站 mTLS 私钥 PEM、CA PEM、失败路径仍清，并真跑一次 TLS 与双向 TLS 握手证明私钥仍可用）、`release/release_wipe_test.go`（`Sign` 内部私钥副本、失败路径不返回签名）、`mqtt/mqtt_wipe_test.go`（ConnectPacket 报文正文、`Client.Connect` 写出的 CONNECT 报文，用 fake broker 真收一次带口令的 CONNECT）。变异验证：`Wipe` 不清零 / 只清一半、各清零点逐个移除（14 个变异体，含「失败分支不清 raw」「先清零后复制明文」）均先编译通过再变红、还原复绿。
- 剩余信息保护（内嵌凭据遮蔽）：`internal/runtime/redact_test.go` `TestRedactJSONMasksInlineCredentials`（`labels.options` 内嵌 `password=1234` → 整串 `***`，同结构非凭据字段保留）、`TestRedactJSONKeepsPlainOptions`（无凭据 options 不被误遮）、`TestResolvePlaceholdersRestoresInlineSecret`（整串 `***` 能原样回填且不覆盖同结构其他改动）。变异验证：移除内嵌遮蔽 / 忽略 key 是否像凭据（有 `=` 就遮） / 只遮 value 不遮整串——三处均先编译通过再变红、还原复绿。
- 集群控制面凭据保密性：`internal/config/config_test.go` `TestSealControlPayload`（无 KEK 明文 + sealed=false、有 KEK 密文不含明文且可回解、无 KEK/错误 KEK/篡改/域标签不符均 fail-closed）+ `internal/runtime/cluster_test.go` `TestClusterApplyConfigSealsSecrets`（KEK 下提交给共识的 `apply_config` 用 `sealedConfig` 密文、raft 快照不含口令明文且 Restore 成功；无 KEK 时如实明文 + 空 `sealedConfig`）。变异验证：不封装配置载荷 / 接收端不解封装 / 快照返回明文 /跳过域标签校验 / 无 KEK 时放行密文——五处均先编译通过再变红、还原复绿。
- raft 节点间传输 TLS（mTLS）：`internal/consensus/raft_tls_test.go` `TestTLSStreamLayerMutualAuth`（合法 mTLS 握手成功、客户端不信任服务端 CA 失败、服务端不信任客户端 CA 失败）、`TestClusterTransportTLS`（真实 TCP + mTLS 三节点集群完成选主与日志复制到全部副本）、`TestConsensusNewProductionBackendWithTLS`（生产 bbolt+FileSnapshotStore 路径下监听端口确实说 TLS，退明文即失败）；`internal/config/config_test.go` `TestValidateClusterTLS`（启用缺 caFile/半配证书/disabled 却残留证书字段均配置期拒绝）；`internal/runtime/cluster_test.go` `TestBuildClusterTLS`（装载 cert/key/ca、MinVersion 钉 TLS1.2、RequireAndVerifyClientCert、根/客户端 CA 池齐全；缺证书/坏 CA fail-fast）。变异验证：去掉 ClientAuth / 去掉 RootCAs / MinVersion 降到 TLS1.0 / resolveBackend 忽略 opts.TLS 退明文 / Dial 不补 ServerName / 校验漏 caFile——六处均先编译通过再变红、还原复绿。
- 传输加密：`cmd/uic/main.go` TLS 分支；`internal/tlscert/tlscert_test.go` `TestServerConfigPinsMinVersion`（协议下限钉死 TLS 1.2、空参不带证书）、`TestServerConfigCarriesCerts`（auto 自签证书原样带入）；`internal/northbound/httpapi/httpapi_test.go` `TestSecurityHeaders`（200/401/404 三路径均校验四个安全头）。
- 出站 TLS（MQTT）：`internal/tlscert/client_test.go`（CA 装载、坏 CA/缺失/证书私钥不成对拒绝、MinVersion 钉死、无 `InsecureSkipVerify`）；`internal/mqtt/tls_test.go`（TLS 端到端发布、缺 ServerName 触发主机名校验失败、错误 CA 拒绝、明文客户端对 TLS Broker 必须失败）；`internal/runtime/mqtt_sink_test.go` `TestMQTTSinkTLS`（北向 TLS 字段真实接线）；`internal/driver/mqtt/driver_test.go` `TestOpenTLS`/`TestOpenTLSBadCA`（南向 TLS 订阅与 fail-closed）；`internal/config` `TestValidateChannelTLS`/`TestValidateMQTTNorthbound`（未声明 TLS 的驱动、孤儿证书字段、坏路径均在配置期拒绝）。

> 本表本身是**文档**，不含可执行断言，故无变异测试。但它映射的每一条能力都有对应的回归测试在 `make check` 中守护——任一能力被破坏，相关测试即变红，本表也就随之失效。这是本表「只登记真实能力」的执行机制。

---

## 5. 关联

- `06-nfr.md` §4 安全、§10 测试策略、§11 需求追踪矩阵
- `05-northbound-api-spec.md` §2.2 RBAC 权限矩阵
- `docs/04-decisions/0004-toolchain-dependency-security.md`（工具链与依赖安全，对应 §2 R-5）
- `docs/todo.md` G12 许可与供应链（SBOM 已落地、发布通道签名待落地）
