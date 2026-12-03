package runtime

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"uic/internal/alarm"
	"uic/internal/audit"
	"uic/internal/auth"
	"uic/internal/config"
	"uic/internal/consensus"
	"uic/internal/northbound/httpapi"
	"uic/internal/rbac"
)

// openAudit 打开审计日志。若已打开，按指纹判断是否需要重开（热更新路径）。
//
// 与历史不同，审计打开失败默认**让启动失败**：一份「审计没开起来但服务
// 在跑」的部署，在事故复盘时会发现最关键的那段时间是空白。部署方想接受
// 这个风险，必须显式写 storage.audit.enabled=false。
func (r *Runtime) openAudit(f *config.File) error {
	a := f.Storage.Audit
	if a.Enabled == nil || !*a.Enabled {
		if r.audit != nil {
			// 从「开」改成「关」是显式动作，必须留下痕迹。
			r.log.Warn("audit_disabled",
				"detail", "storage.audit.enabled=false：写入、配置变更与认证失败都不会留痕")
			r.closeForwarder()
			_ = r.audit.Close()
			r.audit = nil
		}
		r.auditReady.Store(false)
		return nil
	}
	// 审计目录换了就重开存储并重建外发器（游标按新目录重新起步，绝不拿旧站点游标
	// 推进新站点记录）。目录不变时只按需启停外发器，热更新其 URL/周期。
	sameDir := r.audit != nil && auditDir(r.audit) == a.Dir
	if !sameDir {
		r.closeForwarder()
		chainKey, err := auditChainKeyFromEnv()
		if err != nil {
			return httpapi.Errf(http.StatusUnprocessableEntity, "config.invalid_audit_chain_key", "%v", err)
		}
		store, err := audit.Open(audit.Options{
			Dir:          a.Dir,
			MaxBytes:     a.MaxBytes,
			MaxAge:       a.MaxAge.Duration(),
			SegmentBytes: a.SegmentBytes,
			ChainKey:     chainKey,
			Log:          r.log,
		})
		if err != nil {
			return httpapi.Errf(http.StatusUnprocessableEntity, "config.invalid_audit", "%v", err)
		}
		if r.audit != nil {
			_ = r.audit.Close()
		}
		r.audit = store
		r.auditReady.Store(true)
	}
	if a.Forward.Enabled {
		if err := r.startForwarder(a.Forward); err != nil {
			return err
		}
	} else if r.forwarder != nil {
		r.closeForwarder()
	}
	return nil
}

// auditDir 返回当前审计存储目录（用于判断配置是否指向别处）。
func auditDir(s *audit.Store) string { return s.Dir() }

// auditForwardSecretEnv 是外发 HMAC 密钥的环境变量名。密钥刻意不进配置：避免
// 随配置快照/备份/版本库扩散，也让「拿到配置」不等于「能伪造外发流量」。
const auditForwardSecretEnv = "UIC_AUDIT_FORWARD_SECRET"

// auditChainKeyEnv 是审计链 MAC 密钥的环境变量名（hex，≥16 字节，建议 32）。
//
// 与配置分离的理由同外发密钥：链密钥一旦随配置快照/备份扩散，「有写权限但拿不到
// 密钥」的攻击者假设就不成立了。未设置时保持历史的无密钥链并告警（见 audit.Open）。
const auditChainKeyEnv = "UIC_AUDIT_CHAIN_KEY"

// auditChainKeyMinBytes 是链密钥的最小长度：128 位对称强度下限。
const auditChainKeyMinBytes = 16

// auditChainKeyFromEnv 读取并校验链密钥。**显式配置了却非法**必须让配置失败：
// 静默退回无密钥链，会让「配了密钥」的部署以为审计已防伪造，实际没有。
func auditChainKeyFromEnv() ([]byte, error) {
	raw := strings.TrimSpace(os.Getenv(auditChainKeyEnv))
	if raw == "" {
		return nil, nil
	}
	b, err := hex.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("audit: %s is not valid hex: %w", auditChainKeyEnv, err)
	}
	if len(b) < auditChainKeyMinBytes {
		return nil, fmt.Errorf("audit: %s must be at least %d bytes, got %d",
			auditChainKeyEnv, auditChainKeyMinBytes, len(b))
	}
	return b, nil
}

// startForwarder 从配置构造外发器。密钥来自环境变量；缺失时仅依赖 TLS（仍安全，
// 但收集端无法验签）。任何构造失败都让配置失败：宁可拒绝启用，不要静默退化成
// 「配了外发其实没签名」。每次都重建——即便目录不变也重建，这样热更新改 URL/
// 周期能立即生效；游标从磁盘重新加载，不会重发已确认的记录。
func (r *Runtime) startForwarder(a config.AuditForward) error {
	secret := os.Getenv(auditForwardSecretEnv)
	fwd, err := audit.NewForwarder(r.audit, audit.ForwardOptions{
		URL:        a.URL,
		Secret:     secret,
		CursorPath: filepath.Join(auditDir(r.audit), "forward.cursor"),
		Batch:      a.Batch,
		Interval:   a.Interval.Duration(),
		Timeout:    a.Timeout.Duration(),
		Observe: func(st audit.ForwardState) {
			r.metrics.Set("uic_audit_forward_last_seq", float64(st.LastSeq), nil)
			if st.Gap {
				r.metrics.Set("uic_audit_forward_gap", 1, nil)
			}
		},
	})
	if err != nil {
		return httpapi.Errf(http.StatusUnprocessableEntity, "config.invalid_audit_forward", "%v", err)
	}
	r.setForwarder(fwd)
	r.log.Info("audit_forward_started", "url", a.URL, "signed", secret != "")
	return nil
}

// setForwarder/getForwarder 在 fwdMu 下读写 r.forwarder：后台循环与热更新并发，
// 裸读写会有数据竞争。循环每轮通过 getForwarder 取当前实例，因此热重建后下一次
// tick 自然切到新实例，无需重启循环。
func (r *Runtime) setForwarder(f *audit.Forwarder) {
	r.fwdMu.Lock()
	r.forwarder = f
	r.fwdMu.Unlock()
}

func (r *Runtime) getForwarder() *audit.Forwarder {
	r.fwdMu.Lock()
	defer r.fwdMu.Unlock()
	return r.forwarder
}

// closeForwarder 停止外发循环。停掉前做一次带超时的尽力补发，把停机瞬间还没
// 投递的记录尽量推出去——外发是 at-least-once，少发一段会一直留到下次启动。
func (r *Runtime) closeForwarder() {
	f := r.getForwarder()
	if f == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := f.Flush(ctx); err != nil && r.ctx != nil {
		r.log.Warn("audit_forward_final_flush_failed", "error", errText(err))
	}
	r.setForwarder(nil)
}

// auditForwardLoop 是外发器的后台驱动。每轮通过 getForwarder 取当前实例并 Flush，
// 因此热重建（改 URL/周期）与运行时启停都能被这个常驻循环接住，无需重启。外发器
// 为 nil（未启用/被关闭）时本轮空转，循环本身随 r.ctx 退出。
//
// 循环本身是裸协程：flushForward -> Forwarder.Flush 会做 HMAC 签名、HTTP 外发，
// 并通过 Observe 回调写指标。任何一处未预见的 panic 都会从这个裸协程冒到进程顶层、
// 带走整个网关——审计外发恰恰是「best-effort」，绝不该让它的异常拖垮采集、北向 API
// 或所有其它连接。这里把 panic 关在**整个循环**内：它一旦触发就退出本轮（不会继续
// 空转，那样会静默停更），记日志（含完整栈，不吞证据）与计数，留给运维看到并重启。
func (r *Runtime) auditForwardLoop(ctx context.Context) {
	defer r.wg.Done()
	defer func() {
		if rec := recover(); rec != nil {
			if r.metrics != nil {
				r.metrics.Inc("uic_audit_forward_panics_total", nil)
			}
			r.log.Error("audit_forward_loop_panic",
				"panic", fmt.Sprint(rec), "stack", string(debug.Stack()))
		}
	}()
	r.flushForward(ctx)
	for {
		f := r.getForwarder()
		if f == nil {
			return
		}
		interval := f.Interval()
		t := time.NewTicker(interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
			r.flushForward(ctx)
		}
		t.Stop()
	}
}

// flushForward 补发一轮并刷新指标。失败只记日志（外发故障绝不能影响审计写入或
// 业务），游标与累计状态在 Forwarder 内部维护。
func (r *Runtime) flushForward(ctx context.Context) {
	f := r.getForwarder()
	if f == nil {
		return
	}
	_, err := f.Flush(ctx)
	r.metrics.Set("uic_audit_forward_failed_total", float64(f.State().Failed), nil)
	if err != nil && ctx.Err() == nil {
		r.log.Warn("audit_forward_failed", "error", errText(err), "cursor", f.Cursor())
	}
	r.refreshForwardMetrics()
}

// refreshForwardMetrics 把外发器累计状态写进指标。每次配置生效与启动各调一次，
// 让「外发到底发了多少」在重启后也能从持久化的游标恢复显示。
func (r *Runtime) refreshForwardMetrics() {
	st := r.forwarderState()
	r.metrics.Set("uic_audit_forward_last_seq", float64(st.LastSeq), nil)
	r.metrics.Set("uic_audit_forward_gap", boolToFloat(st.Gap), nil)
}

// forwarderState 在锁内取一份状态快照，供指标读取，避免与热重建竞争。
func (r *Runtime) forwarderState() audit.ForwardState {
	r.fwdMu.Lock()
	defer r.fwdMu.Unlock()
	if r.forwarder == nil {
		return audit.ForwardState{}
	}
	return r.forwarder.State()
}

func boolToFloat(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func (r *Runtime) closeAudit() error {
	if r.audit == nil {
		r.auditReady.Store(false)
		return nil
	}
	err := r.audit.Close()
	r.audit = nil
	r.auditReady.Store(false)
	return err
}

// buildAuth 用当前配置构造凭据表。
//
// 每次配置变更都重建：删掉一个用户必须立刻生效，而不是等重启——「已经
// 删掉的人还能继续写点位」是审计里最没法解释的一种记录。
func (r *Runtime) buildAuth(f *config.File) error {
	users := make([]auth.User, 0, len(f.Server.Users))
	for _, u := range f.Server.Users {
		role, err := rbac.Parse(u.Role)
		if err != nil {
			// 配置层已校验；走到这里说明有校验没覆盖到的路径。
			return httpapi.Errf(http.StatusUnprocessableEntity, "config.invalid_user", "%v", err)
		}
		issuedAt := time.Time{}
		if u.TokenIssuedAt != "" {
			t, err := time.Parse(time.RFC3339, u.TokenIssuedAt)
			if err != nil {
				return httpapi.Errf(http.StatusUnprocessableEntity, "config.invalid_user",
					"user %q: tokenIssuedAt must be RFC3339: %v", u.Name, err)
			}
			issuedAt = t
		}
		users = append(users, auth.User{
			Name: u.Name, Role: role, Token: u.Token, Sha256: u.TokenSha256, TokenIssuedAt: issuedAt,
		})
	}
	store, err := auth.NewStore(users, firstNonEmpty(r.opt.Token, f.Server.Token))
	if err != nil {
		return httpapi.Errf(http.StatusUnprocessableEntity, "config.invalid_user", "%v", err)
	}
	// 第一次构建时创建可替换容器；之后只换内容，HTTP 层手里的引用始终有效。
	if r.auth == nil {
		r.auth = auth.NewReloadable(store)
	} else {
		r.auth.Set(store)
	}
	if store.Open() {
		// 不生成默认口令、也不偷偷放宽：把事实大声说出来。
		r.log.Warn("auth_open_mode",
			"detail", "未配置任何凭据：所有接口（含写入与配置变更）对任何人开放。生产部署必须配置 server.users")
	}
	return nil
}

// AuthStore 返回当前凭据表（供诊断与测试使用）。
func (r *Runtime) AuthStore() *auth.Store {
	if r.auth == nil {
		return nil
	}
	return r.auth.Store()
}

// ---------------------------------------------------------------------------
// 审计写入
// ---------------------------------------------------------------------------

// Audit 是审计写入的唯一入口（fire-and-forget）。
//
// 它刻意**不返回错误**：审计失败不能让业务动作失败，否则一次磁盘满会让整条
// 产线停摆。但失败必须计数并打日志——「静默失败」才是审计系统真正不可接受
// 的状态。
func (r *Runtime) Audit(rec audit.Record) { r.auditWrite(rec) }

// auditWrite 写入一条审计记录并报告是否落盘。Audit 的失败语义与它一致，只把
// 「成功/失败」留给需要它的调用方（例如 storage.audit.required 下要据此改写
// 本次请求的响应）。
func (r *Runtime) auditWrite(rec audit.Record) bool {
	if r.audit == nil {
		return false
	}
	out, err := r.audit.Append(rec)
	if err != nil {
		r.auditErrors.Add(1)
		n := r.auditFailStreak.Add(1)
		r.log.Error("audit_append_failed", "action", rec.Action, "error", errText(err),
			"consecutive", n)
		r.metrics.Inc("uic_audit_write_errors_total", nil)
		if n == auditFailThresholdFor(r.auditRequired()) {
			// 只在「刚跨过阈值」时打一条醒目日志（避免每条失败刷屏）。
			r.log.Error("audit_write_failing",
				"detail", "审计连续写失败：这段时间的动作没有留痕，健康检查已置 degraded；请立即检查磁盘/权限/挂载",
				"consecutive", n)
			r.metrics.Set("uic_audit_write_failing", 1, nil)
		}
		return false
	}
	if prev := r.auditFailStreak.Swap(0); prev >= auditFailThresholdFor(r.auditRequired()) {
		r.log.Info("audit_write_recovered", "previousConsecutiveFailures", prev)
		r.metrics.Set("uic_audit_write_failing", 0, nil)
	}
	r.metrics.Inc("uic_audit_records_total", nil)
	r.metrics.Set("uic_audit_last_seq", float64(out.Seq), nil)
	return true
}

// auditFailThreshold 是「连续写失败」升级为健康问题的阈值。取 3 与设备故障
// 防抖同口径：一次瞬时失败（例如与另一个进程争抢短暂锁）不该让整站 health
// 闪红，但连续 3 次失败已经足以说明「审计确实写不进去了」。
const auditFailThreshold = 3

// maxAckIDs 是单次报警确认请求里 ids 数组的上限。取值与 httpapi 层的
// maxAckIDs 一致（1000）：既够批量处置，又把单请求工作量与审计 Target 大小
// 钉住。这里再挡一次，是因为 /command alarm.ack 入口不经过 httpapi 的
// /alarms/ack 处理器，必须让所有入口共用同一上限。
const maxAckIDs = 1000

// maxAckByLen 是确认人（by）的最大字节数，与 httpapi 层 doAck 的限制一致。
//
// 为什么必须在运行期再挡一次：httpapi 只在 /alarms/ack 与 /alarms/{id}/ack 两个
// 处理器里校验 by，而 /command 的 alarm.ack 动作走的是 Command → command() →
// AckAlarms，绕过了那两个处理器。by 会被逐条写进报警状态（st.ackBy），并在
// all=true 时**复制到每一条被确认的报警**上，还会进审计 detail、报警列表/SSE
// 事件与共识复制载荷。一个 4MB 的 by（仅受请求体上限约束）乘以报警条数就是成
// 倍的常驻内存，并长期污染后续每一次报警查询与快照。把上限收敛到 AckAlarms 这个
// 所有入口的公共汇合点，比在每个入口各补一次更难漏。
const maxAckByLen = 64

// auditFailThresholdFor 返回升级阈值。默认仍是 auditFailThreshold；显式要求
// 审计必需（storage.audit.required）时是 1——「一条都不能丢」的语义下没有
// 理由先放行两条无痕写入再关闸。
func auditFailThresholdFor(required bool) int64 {
	if required {
		return 1
	}
	return auditFailThreshold
}

// auditRequired 报告当前配置是否要求「审计不可用即拒绝变更类写操作」。
func (r *Runtime) auditRequired() bool {
	return r.cfg.Current().Storage.Audit.Required
}

// AuditState 报告审计可用性对北向 API 的投影（httpapi.Backend 的实现）。
func (r *Runtime) AuditState() httpapi.AuditState {
	if !r.auditRequired() {
		return httpapi.AuditState{}
	}
	return httpapi.AuditState{
		Required: true,
		// 存储没打开（正常配置下不会发生：required 要求 enabled，打开失败会
		// 让启动/应用失败）也算不可用——门控宁可误关，不可漏放。
		Blocked: !r.auditReady.Load() || r.auditFails() >= auditFailThresholdFor(true),
	}
}

// auditProbeInterval 是门控关闭后两次恢复探测之间的最小间隔。探测是一次真实
// 审计写入，失败会打 ERROR；没有限流会在磁盘满时被每个被拒请求刷成日志风暴。
const auditProbeInterval = 5 * time.Second

// AuditProbe 在写入门控关闭时探测审计是否恢复：写一条 system 记录，成功则
// 正常路径会把连续失败计数清零（门控随之重新打开）并返回 true。
//
// 为什么需要它：门控关闭后所有变更类请求都被拒，而审计写入只由业务动作产生
// ——没有探测就形成死锁：磁盘修好了，但没有任何写入来证明它好了，服务会一直
// 拒绝到重启。这也是熔断器的 half-open 语义。
func (r *Runtime) AuditProbe() bool {
	if !r.auditRequired() || !r.AuditState().Blocked {
		return false
	}
	now := time.Now().UnixNano()
	last := r.auditLastProbe.Load()
	if now-last < int64(auditProbeInterval) {
		return false // 限流：刚探测过，不重复写
	}
	if !r.auditLastProbe.CompareAndSwap(last, now) {
		return false // 另一个请求正在探测
	}
	return r.auditWrite(audit.Record{
		User: "system", Role: string(rbac.RoleAdmin),
		Action: "audit.probe", Target: "storage.audit", Result: "ok",
		Code:    "audit.probe",
		Message: "audit write gate probe: storage accepted a write, reopening the gate for mutating requests",
		Detail:  map[string]string{"via": "gate-probe"},
	})
}

// auditDegraded 报告审计是否已到「必须让运维看见」的程度：默认是连续 3 次
// 写失败；required 模式下门控一关就算（阈值 1）。
func (r *Runtime) auditDegraded() bool {
	if r.auditRequired() {
		return r.AuditState().Blocked
	}
	return r.auditFails() >= auditFailThreshold
}

// sourceCtxKey 标记写入来源。审计要能回答「这条写是谁发起的」——同一条
// setpoint 写入可能来自 REST、从站主站或 OPC UA 客户端，事后追责时这个
// 区别比用户名字段更关键（内部写入的 User 都是 system）。
type sourceCtxKey struct{}

// withSource 给 ctx 打上来源标记。
func withSource(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, sourceCtxKey{}, source)
}

// sourceOf 返回来源标记；未标记时视为 REST。
func sourceOf(ctx context.Context) string {
	if s, ok := ctx.Value(sourceCtxKey{}).(string); ok && s != "" {
		return s
	}
	return "api"
}

// auditFrom 写入一条带调用方身份的记录。ctx 里没有身份（内部调用）时记为 system。
func (r *Runtime) auditFrom(ctx context.Context, action, target, result, code, msg string, detail map[string]string) {
	rec := audit.Record{
		Action: action, Target: target, Result: result,
		Code: code, Message: msg, Detail: detail,
		User: "system", Role: string(rbac.RoleAdmin),
	}
	if a, ok := httpapi.ActorFrom(ctx); ok {
		rec.User, rec.Role = a.User, string(a.Role)
		rec.Remote, rec.RequestID = a.Remote, a.RequestID
	}
	if detail != nil {
		if _, ok := detail["via"]; !ok {
			detail["via"] = sourceOf(ctx)
		}
	}
	if !r.auditWrite(rec) {
		// 只在 required 模式下 ctx 上有标记（httpapi 为变更类请求挂的），
		// 其余情况是空操作：这条写失败已经由日志与指标记录。
		httpapi.MarkAuditFailure(ctx)
	}
}

// AuditHTTP 是 httpapi.Auditor 的实现：HTTP 层把「已发生的事实」传进来，
// 这里负责落到审计存储。它同样不返回错误——认证失败不能让请求处理链崩溃。
func (r *Runtime) AuditHTTP(ctx context.Context, ev httpapi.AuditEvent) {
	rec := audit.Record{
		Action: ev.Action, Target: ev.Target, Result: ev.Result,
		Code: ev.Code, Message: ev.Message, Detail: ev.Detail,
		User: ev.User, Role: ev.Role, Remote: ev.Remote, RequestID: ev.RequestID,
	}
	if rec.User == "" {
		rec.User = "anonymous"
	}
	if !r.auditWrite(rec) {
		httpapi.MarkAuditFailure(ctx)
	}
}

// auditSystem 是给调度器、从站、OPC UA 这类没有 HTTP 身份的内部写入用的。
func (r *Runtime) auditSystem(action, target, result, code, msg string) {
	r.Audit(audit.Record{
		User: "system", Role: string(rbac.RoleAdmin),
		Action: action, Target: target, Result: result, Code: code, Message: msg,
	})
}

// ---------------------------------------------------------------------------
// Backend: 审计查询
// ---------------------------------------------------------------------------

// AuditQuery 执行一次审计查询。它是北向 Backend 的实现。
func (r *Runtime) AuditQuery(f audit.Filter) (audit.Result, error) {
	if r.audit == nil {
		return audit.Result{}, httpapi.Errf(http.StatusConflict, "audit.disabled",
			"audit storage is not enabled in this configuration")
	}
	res, err := r.audit.Query(f)
	switch {
	case err == nil:
		r.metrics.Inc("uic_audit_query_total", nil)
		return res, nil
	case errors.Is(err, audit.ErrInvalidQuery):
		return res, httpapi.Errf(http.StatusBadRequest, "audit.invalid_query", "%v", err)
	case errors.Is(err, audit.ErrClosed):
		return res, httpapi.Errf(http.StatusServiceUnavailable, "audit.unavailable",
			"audit storage is closed")
	default:
		return res, httpapi.Errf(http.StatusInternalServerError, "audit.query_failed", "%v", err)
	}
}

// AuditVerify 校验哈希链。
func (r *Runtime) AuditVerify() (audit.VerifyResult, error) {
	if r.audit == nil {
		return audit.VerifyResult{}, httpapi.Errf(http.StatusConflict, "audit.disabled",
			"audit storage is not enabled in this configuration")
	}
	return r.audit.Verify()
}

// AuditStats 返回水位。第二个返回值表示是否启用。
func (r *Runtime) AuditStats() (audit.Stats, bool) {
	if r.audit == nil {
		return audit.Stats{}, false
	}
	return r.audit.Stats(), true
}

// ---------------------------------------------------------------------------
// 埋点：命令、报警确认、配置
// ---------------------------------------------------------------------------

// localOnlyCommand 列出「只影响本副本、与集群状态无关」的命令。
//
// 默认（未列出的）一律 leader-only：新加一条命令若忘了分类，结果是「只想在
// leader 上执行」而不是「在 follower 上也悄悄执行」——这是 fail-closed 的方向。
// log.level 是唯一的本地命令：运维要调高某个 follower 的日志级别来排查它为
// 什么没跟上，这时把他 409 掉毫无道理。
func localOnlyCommand(action string) bool {
	return action == "log.level"
}

// commandReplicatedByInner 报告该命令的业务动作本身已经提交过共识（由
// Rollback / AckAlarms 内部完成），外层不再重复提交一条决策记录。
func commandReplicatedByInner(action string) bool {
	return action == "config.rollback" || action == "alarm.ack"
}

// Command 执行白名单命令并审计。
//
// 审计包在**外面**而不是每个 case 里：命令白名单会继续增加，逐个 case 写
// 审计必然漏掉一两个，而漏掉的往往就是最危险的那个。
//
// 复制的是「决策记录」而不是命令本身：设备 I/O 副作用只在 leader 执行一次，
// 其余副本 apply 到的只是一条可复盘的控制记录。否则一次重启会被执行 N 次。
func (r *Runtime) Command(ctx context.Context, action string, params map[string]any) (any, error) {
	detail := map[string]string{}
	// 只记录标量参数，并截断长度：params 里可能有表达式或大量点位 ID，
	// 原样写进审计会让单条记录失控。截断必须按 rune 边界（truncateForAudit）：
	// 裸 s[:max] 会把多字节字符劈开、留下非法 UTF-8——审计链的 Hash 用原文计算，
	// 而 json.Marshal 会把非法 UTF-8 替换成 U+FFFD，存盘内容与哈希原文不一致，
	// Verify 会误报「record hash mismatch」（假断链）。参数值来自客户端 body，
	// 任何人都能构造出劈开的位置，故不能依赖「输入总是 ASCII」。
	for k, v := range params {
		if s, ok := v.(string); ok {
			detail["param."+k] = truncateForAudit(s, maxCommandParamLen)
		}
	}

	leaderOnly := !localOnlyCommand(action)
	if leaderOnly && r.consensus != nil {
		if err := r.requireLeader(); err != nil {
			r.auditFrom(ctx, "command."+action, action, "error", errorCode(err), errorMessage(err), detail)
			return nil, err
		}
	}

	out, err := r.command(ctx, action, params)
	if err != nil {
		r.auditFrom(ctx, "command."+action, action, "error", errorCode(err), errorMessage(err), detail)
		return out, err
	}
	r.auditFrom(ctx, "command."+action, action, "ok", "", "", detail)

	// 复制决策记录：成功执行的命令才进日志。失败的命令已经由请求方看到
	// 错误，把它写进共识只会让各副本多一份「这里失败过」的噪声。
	if leaderOnly && r.consensus != nil && !commandReplicatedByInner(action) {
		res, _ := json.Marshal(out)
		payload := commandPayload{
			Action: action, Params: params, Result: res,
			At: time.Now().UTC(),
		}
		if _, perr := r.propose(ctx, consensus.KindCommand, payload); perr != nil {
			return out, r.clusterWriteError(perr)
		}
	}
	return out, nil
}

// AckAlarms 确认报警并审计。
//
// 确认本身不改设备，但它是「谁按下了确认」的唯一证据——事故复盘时这条记录
// 比报警文本更重要。它同时是必须复制的状态：新 leader 若不知道「这个发生
// 实例已被确认」，会把整个故障重新播报一遍，运维会以为故障又来了。
func (r *Runtime) AckAlarms(ctx context.Context, ids []string, all bool, by string) ([]alarm.Status, error) {
	// 确认人长度上限：by 会被写进每条被确认报警的状态、审计 detail 与共识载荷。
	// 任何入口（HTTP /alarms/ack 与 /command alarm.ack）都必须受同一上限约束——
	// 否则一条 4MB body 就能把近 4MB 的 by 复制到每一条报警上（all=true 时是
	// 倍数放大），并长期污染后续查询与快照。
	if len(by) > maxAckByLen {
		return nil, httpapi.Errf(http.StatusBadRequest, "request.invalid",
			"by must be <= %d bytes", maxAckByLen)
	}
	// 单次确认的 ID 数上限：ids 会逐项校验、并 join 成审计记录的 Target。任何
	// 入口（HTTP /alarms/ack 与 /command alarm.ack）都必须受同一上限约束——否则
	// 一条 4MB body 就能塞数万个 ID，既做无界工作又写出一条近 4MB 的审计记录。
	if !all && len(ids) > maxAckIDs {
		return nil, httpapi.Errf(http.StatusBadRequest, "request.invalid",
			"at most %d ids per acknowledgement (use all=true to acknowledge everything)", maxAckIDs)
	}
	target := strings.Join(ids, ",")
	if all {
		target = "*"
	}
	if r.consensus != nil {
		if err := r.requireLeader(); err != nil {
			r.auditFrom(ctx, "alarm.ack", target, "error", errorCode(err), errorMessage(err), map[string]string{"by": by})
			return nil, err
		}
	}
	out, err := r.ackAlarms(ctx, ids, all, by)
	if err != nil {
		r.auditFrom(ctx, "alarm.ack", target, "error", errorCode(err), errorMessage(err), map[string]string{"by": by})
		return out, err
	}
	r.auditFrom(ctx, "alarm.ack", target, "ok", "", "", map[string]string{
		"by": by, "count": strconv.Itoa(len(out)),
	})

	// 记录实际被确认的 ID，而不是请求里的原始参数：all=true 时原始参数
	// 没有具体 ID，账本里也就无从重放。
	if r.consensus != nil && len(out) > 0 {
		ackedIDs := make([]string, 0, len(out))
		for _, st := range out {
			ackedIDs = append(ackedIDs, st.ID)
		}
		payload := commandPayload{
			IDs: ackedIDs, All: all, By: by, At: time.Now().UTC(),
		}
		if _, perr := r.propose(ctx, consensus.KindAckAlarms, payload); perr != nil {
			return out, r.clusterWriteError(perr)
		}
	}
	return out, nil
}

// AuditConfigChange 记录一次配置变更。source 说明变更从哪来（api/rollback）。
func (r *Runtime) auditConfigChange(ctx context.Context, action, version, source, result, code, msg string) {
	r.auditFrom(ctx, action, version, result, code, msg, map[string]string{"source": source})
}
