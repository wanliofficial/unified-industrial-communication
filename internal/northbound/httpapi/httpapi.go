// Package httpapi 实现北向 REST + SSE 接口（docs/03-product/05-northbound-api-spec.md）。
//
// 该包只做「协议适配」：认证、路由、JSON 编解码、错误封套、SSE 分帧。
// 业务语义全部通过 Backend 接口下沉到 runtime，因此可以用 httptest 直接
// 测接口契约，不需要启动真实采集。
package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"uic/internal/alarm"
	"uic/internal/audit"
	"uic/internal/auth"
	"uic/internal/cache"
	"uic/internal/config"
	"uic/internal/history"
	"uic/internal/i18n"
	"uic/internal/model"
	"uic/internal/obs"
	"uic/internal/rbac"
)

// Options 是 HTTP 层参数。
type Options struct {
	Token         string // Bearer Token；为空表示关闭认证（仅限开发）
	BasePath      string // 反向代理前缀，例如 /uic
	MetricsPublic bool   // /api/v1/metrics 是否免认证
	AllowedOrigin string // 单值 CORS 白名单；为空表示不发送 CORS 头
	// HSTS 表示本进程自己以 TLS 提供服务（server.tls.enabled）。为 true 时
	// 所有响应带 Strict-Transport-Security，让浏览器后续访问强制走 HTTPS，
	// 防「首次被降级到明文后一直明文」。明文部署（enabled=false 或反代终止
	// TLS）不应发送——只有真正的 HTTPS 端点才配得上这条头。
	HSTS         bool
	MaxBodyBytes int64         // 默认 4MB
	Heartbeat    time.Duration // SSE 默认心跳
	Now          func() time.Time
	// Auth 是多身份凭据表。为 nil 时退化为「Token 为空即开放、非空即全权」的
	// 单凭据模式（供既有测试与最小部署使用）。
	//
	// 类型是接口而不是 *auth.Store：runtime 需要在配置热更新后整体替换凭据表，
	// 而 HTTP 层在启动时就拿到了它。见 auth.Reloadable 的注释。
	Auth Credentials
	// Policy 是认证安全策略（R-3：登录失败锁定 + 全局熔断 + 会话闲置超时）。
	// 为 nil 时不启用（旧部署或最小部署）。
	Policy *auth.Policy
	// Audit 接收认证/授权/写入记录。为 nil 时不记录（测试环境）。
	Audit Auditor
}

// Credentials 是 HTTP 层需要的凭据能力。runtime 传 auth.Reloadable。
type Credentials interface {
	Authenticate(token string) (auth.Principal, bool)
	Open() bool
	Users() []auth.Principal
	// Store 返回底层凭据表，R-4 用它查 Token 创建时间。Reloadable 已有此方法。
	Store() *auth.Store
	// Revoked 报告 Token 哈希是否已被主动吊销（POST /auth/revoke 写入）。
	Revoked(sum [32]byte) bool
	// RevokeUser 吊销指定用户的全部会话，返回吊销条数。
	RevokeUser(user string) int
	// RevokeAll 吊销全部会话（except 可多个：调用方 + 请求额外豁免），返回吊销条数。
	RevokeAll(except ...[32]byte) int
}

// Auditor 是 HTTP 层的审计出口。runtime 实现它；测试可以用假实现。
//
// 接口只有一个方法，参数是「已发生的事实」而不是业务对象：HTTP 层不该
// 知道审计日志怎么存、存在哪、怎么分片。
type Auditor interface {
	// ctx 是本次请求的 context：runtime 用它给「审计写失败」打请求内标记，
	// 让 required 模式能把一个「其实没留痕的成功」改写成 503（见 MarkAuditFailure）。
	AuditHTTP(ctx context.Context, ev AuditEvent)
}

// AuditEvent 是一条 HTTP 侧审计事实。
type AuditEvent struct {
	User      string
	Role      string
	Action    string
	Target    string
	Result    string
	Code      string
	Message   string
	Remote    string
	RequestID string
	Detail    map[string]string
}

// AuditState 是审计可用性对北向 API 的投影（Backend.AuditState 的返回值）。
//
// 它把「要不要因为审计而拒绝写」这个决策留在 runtime：HTTP 层不该知道审计
// 存储为什么写不进去，只需要知道「现在还能不能保证留痕」。
type AuditState struct {
	// Required 表示 storage.audit.required=true：审计不可用时拒绝变更类请求。
	Required bool `json:"required"`
	// Blocked 表示审计当前已知不可用（存储未打开，或连续写失败达到阈值）。
	Blocked bool `json:"blocked"`
}

// AuditMark 是「本次请求的审计写失败了吗」的请求内标记。
//
// 存在的理由：required 模式下，一个请求可能在审计已经写不进去时仍然完成了
// 业务动作（失败是在这个请求的审计写入时才暴露的）。此时若照原样返回 2xx，
// 响应就在撒谎——「操作已生效且已留痕」不成立。HTTP 层用缓冲响应把这种 2xx
// 改写成 503，并如实说明「操作可能已执行但未留痕」。
type AuditMark struct {
	failed atomic.Bool
}

// Failed 报告本次请求期间是否发生过审计写失败。
func (m *AuditMark) Failed() bool { return m.failed.Load() }

type auditMarkKey struct{}

// WithAuditMark 在 ctx 上挂一个审计标记，返回新 ctx 与查询句柄。
func WithAuditMark(ctx context.Context) (context.Context, *AuditMark) {
	m := &AuditMark{}
	return context.WithValue(ctx, auditMarkKey{}, m), m
}

// MarkAuditFailure 由后端在「这条请求的审计写失败」时调用。ctx 上没有标记
// （非 required 模式、内部调用、或 auth 拒绝发生在门控之前）时是空操作。
func MarkAuditFailure(ctx context.Context) {
	if m, ok := ctx.Value(auditMarkKey{}).(*AuditMark); ok {
		m.failed.Store(true)
	}
}

func (o Options) withDefaults() Options {
	if o.MaxBodyBytes <= 0 {
		o.MaxBodyBytes = 4 << 20
	}
	if o.Heartbeat <= 0 {
		o.Heartbeat = 15 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	o.BasePath = strings.TrimSuffix(o.BasePath, "/")
	return o
}

// ---------------------------------------------------------------------------
// 对外视图
// ---------------------------------------------------------------------------

// DeviceStats 是设备运行统计（字段与调度器一致）。
type DeviceStats struct {
	ReadsTotal          uint64  `json:"readsTotal"`
	ReadsFailed         uint64  `json:"readsFailed"`
	Skipped             uint64  `json:"skipped"`
	Probes              uint64  `json:"probes"`
	SuccessRate         float64 `json:"successRate"`
	AvgDurationMs       float64 `json:"avgDurationMs"`
	ConsecutiveFailures int     `json:"consecutiveFailures"`
	LastError           string  `json:"lastError,omitempty"`
	LastErrorKind       string  `json:"lastErrorKind,omitempty"`
	LastSuccess         string  `json:"lastSuccess,omitempty"`
}

// PointCounts 是点位质量分布。
type PointCounts struct {
	Total     int `json:"total"`
	Good      int `json:"good"`
	Uncertain int `json:"uncertain"`
	Stale     int `json:"stale"`
	Bad       int `json:"bad"`
	Disabled  int `json:"disabled"`
}

// DeviceView 是设备详情：配置态与运行态必须同时返回。
type DeviceView struct {
	ID              string      `json:"id"`
	Name            string      `json:"name,omitempty"`
	Channel         string      `json:"channel"`
	Protocol        string      `json:"protocol"`
	ConfiguredState string      `json:"configuredState"`
	RuntimeState    string      `json:"runtimeState"`
	Since           time.Time   `json:"since"`
	Generation      uint64      `json:"generation"`
	Interval        string      `json:"interval"`
	NextDue         string      `json:"nextDue,omitempty"`
	Stats           DeviceStats `json:"stats"`
	Points          PointCounts `json:"points"`
}

// Problem 是健康聚合中的一条异常。
type Problem struct {
	Device string `json:"device"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	Since  string `json:"since,omitempty"`
}

// DeviceCounts 是设备状态汇总。
type DeviceCounts struct {
	Total      int `json:"total"`
	Collecting int `json:"collecting"`
	Degraded   int `json:"degraded"`
	Faulted    int `json:"faulted"`
	Disabled   int `json:"disabled"`
}

// OutboxHealth 是队列水位。
type OutboxHealth struct {
	Pending   int64            `json:"pending"`
	Bytes     int64            `json:"pendingBytes"`
	Dropped   map[string]int64 `json:"dropped,omitempty"`
	Delivered uint64           `json:"delivered"`
}

// HistoryHealth 是历史库水位。历史不可用时 enabled=false，其余字段留空。
type HistoryHealth struct {
	Enabled  bool   `json:"enabled"`
	Records  uint64 `json:"records,omitempty"`
	Bytes    int64  `json:"bytes,omitempty"`
	MaxBytes int64  `json:"maxBytes,omitempty"`
	Segments int    `json:"segments,omitempty"`
	// 指针 + omitempty：time.Time 是结构体，零值不会被 omitempty 省掉，
	// 结果就是每个响应里都挂着一个 "0001-01-01T00:00:00Z"。
	Oldest  *time.Time `json:"oldest,omitempty"`
	Newest  *time.Time `json:"newest,omitempty"`
	Evicted uint64     `json:"evicted,omitempty"`
	Errors  uint64     `json:"writeErrors,omitempty"`
}

// LeaderInfo 是跨实例协调的角色视图（GET /api/v1/leader 与 /health 的 leader 块）。
//
// 它回答「本副本在集群里是谁、当前 leader 是谁、复制到哪了」。Enabled=false
// 表示 cluster 未启用（单实例部署）：此时本进程按 always-leader 运行，行为与
// 引入 raft 之前一致。Role 取值 leader|follower|candidate|unknown，始终可判定；
// 集群正在选主时是 candidate/unknown，这是正常角色，不是故障——因此它不参与
// /health 的 status 判定。
type LeaderInfo struct {
	Enabled     bool       `json:"enabled"`
	Role        string     `json:"role"`
	InstanceID  string     `json:"instanceId,omitempty"`
	Term        uint64     `json:"term"`
	LeaderID    string     `json:"leaderId,omitempty"`
	LeaderAddr  string     `json:"leaderAddr,omitempty"`
	Peers       []PeerInfo `json:"peers,omitempty"`
	CommitIndex uint64     `json:"commitIndex"`
	Healthy     bool       `json:"healthy"`
	// Healthy 表示本副本的状态机与日志一致。false 时本副本拒绝写（fail-closed）。
	// Since 是本副本进入当前角色（或进程启动）的时间，便于判断「刚切主」。
	Since time.Time `json:"since,omitempty"`
}

// PeerInfo 是一个集群成员。
type PeerInfo struct {
	ID    string `json:"id"`
	Addr  string `json:"addr"`
	Voter bool   `json:"voter"`
}

// Health 是业务健康聚合。
type Health struct {
	Status        string       `json:"status"`
	UptimeSeconds int64        `json:"uptimeSeconds"`
	Devices       DeviceCounts `json:"devices"`
	Points        PointCounts  `json:"points"`
	Outbox        OutboxHealth `json:"outbox"`
	// Alarms 是报警状态汇总。放在 health 里而不是要求调用方额外拉一次
	// /alarms：看板判断「这台网关是否健康」时，未确认报警必须算进去。
	Alarms        alarm.Counts  `json:"alarms"`
	History       HistoryHealth `json:"history"`
	Problems      []Problem     `json:"problems,omitempty"`
	Version       string        `json:"version,omitempty"`
	ConfigVersion string        `json:"configVersion,omitempty"`
	// Scheduler 是采集中枢的活性。它回答一个 /healthz 无法回答的问题：
	// 进程活着、HTTP 在响应，但调度器是否还在转？卡死时这里为 stalled，
	// 并会在 Problems 里出现一条 state=stalled 的条目。
	Scheduler SchedulerHealth `json:"scheduler"`
	// Clock 是系统时钟相对单调钟的监测。它不参与 status 判定（见 ClockHealth），
	// 但让「数据时间戳是否可信」成为一个可被监控抓取、可被告警判定的状态，而不
	// 是只能事后翻日志的猜测。
	Clock ClockHealth `json:"clock"`
	// Leader 是跨实例协调的角色与复制水位。同样不参与 status 判定：
	// follower/candidate 是合法角色，把「我不是 leader」判成故障会让每个
	// 副本的 health 都变成噪声，告警系统很快学会忽略它。
	Leader LeaderInfo `json:"leader"`
}

// SchedulerHealth 是采集调度中枢的活性快照。
type SchedulerHealth struct {
	// Verdict 取值 healthy | stalled | unknown。
	Verdict string `json:"verdict"`
	// AgeMs 是最近一次 tick 距今的毫秒数（unknown 时为 0）。
	AgeMs int64 `json:"ageMs"`
	// StallAfterMs 是判定卡死的阈值（毫秒），便于调用方理解 verdict。
	StallAfterMs int64 `json:"stallAfterMs,omitempty"`
}

// ClockHealth 是系统时钟相对单调钟的监测快照。
//
// 它回答的不是「现在几点」——那只能跟外部时间源比——而是「这个进程的墙钟是否还
// 是当初那个墙钟」。样本采集时刻、Outbox 的 TTL、历史保留窗口都取自 time.Now()，
// 而 time.Now() 会被 NTP 步进、容器迁移、人工改时、虚拟机快照恢复改变。墙钟一旦
// 分叉，这些逻辑不会报错，只会安静地算错：向前跳变让 TTL 提前到期、把一批还没送
// 出去的数据丢掉；向后跳变让样本时间戳倒流，按时间去重的消费方漏数。因此「时钟
// 是不是可信」必须是一个可判定的健康状态，而不是只能事后翻日志的猜测。
//
// 它不参与 Health.Status：时钟被拨过是事实，不是故障。一台网关完全可以在时钟
// 跳变 8 小时后照常采集、照常投递——数据里带着跳变事实，而不是网关本身坏了。判它
// 坏的是接在下游的告警，不是 /health 的 status。这也是把跳变从 Problems 里排除的
// 原因：把事实写进故障列表，运维迟早学会忽略那一行。
type ClockHealth struct {
	// Verdict 取值 unknown | ok | drifted | jumped。
	//
	//   - unknown：还没采到样，无从判断。
	//   - ok：没见过跳变，累计偏移也在阈值以内。
	//   - drifted：没见过跳变，但墙钟已相对单调钟累计偏移超过阈值——长时间不对时
	//     或 NTP 缓慢调谐的累积。
	//   - jumped：至少发生过一次跳变。累计事实，不会自行恢复：曾经被拨过就是发生
	//     过，把它忘掉才是隐瞒。
	Verdict string `json:"verdict"`
	// OffsetSeconds 是累计偏移（墙钟相对单调钟），正数表示墙钟跑得快、回拨为负。
	OffsetSeconds float64 `json:"offsetSeconds"`
	// Jumps 是按方向拆分的跳变次数。
	Jumps ClockJumpCounts `json:"jumps"`
	// LastJump 是最近一次跳变；nil 表示从未发生。
	LastJump *ClockJump `json:"lastJump,omitempty"`
	// AgeMs 是最近一次采样距今的毫秒数（unknown 时为 0）。它不是「时间准不准」，
	// 而是「采样协程是不是还活着」——采样挂在 runtime 已有的 1s watchdog tick 上，
	// 进程还在但那条 tick 停摆时，这个值会一直涨，verdict 却冻在最后一次采样上。
	// 夹到非负：health 可能在采样之后、下一次 tick 之前被调用，用 now 减一个
	// 未来时刻的采样会得到负数，那没有意义。
	AgeMs int64 `json:"ageMs"`
	// StepThresholdMs 是判定跳变所用的阈值（毫秒），便于调用方理解 verdict。
	StepThresholdMs int64 `json:"stepThresholdMs"`
}

// ClockJumpCounts 是跳变次数的按方向拆分。
type ClockJumpCounts struct {
	// Forward 是墙钟向前跳（time.Date 往后拨）的次数。
	Forward uint64 `json:"forward"`
	// Backward 是墙钟回拨（time.Date 往前拨）的次数。
	Backward uint64 `json:"backward"`
}

// ClockJump 是一次被判定为跳变的记录。
type ClockJump struct {
	// At 是检测到跳变时读到的墙钟时刻，也就是跳变**之后**的值。向后跳变时它会早
	// 于真正的检测时刻——这不是笔误，而是「此刻墙上钟显示几点」的忠实记录。
	At string `json:"at"`
	// Seconds 是有符号幅度（秒）：正数=墙钟向前跳，负数=回拨。
	Seconds float64 `json:"seconds"`
	// Direction 取值 forward | backward。
	Direction string `json:"direction"`
}

// Check 是就绪检查的一项。
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// Ready 是依赖就绪状态。
type Ready struct {
	Ready  bool    `json:"ready"`
	Checks []Check `json:"checks"`
}

// VersionInfo 是构建信息。
type VersionInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit,omitempty"`
	BuildTime string `json:"buildTime,omitempty"`
	GoVersion string `json:"goVersion,omitempty"`
	Schema    int    `json:"schemaVersion"`
	APIVer    int    `json:"apiVersion"`
	// InstanceID 是本实例的稳定身份（持久化在 dataDir）。同站点多实例部署时
	// 用它区分「这是哪台」，并与 MQTT clientID/Sparkplug nodeId 的默认值共享
	// 同一来源，使默认不冲突。空表示加载失败（见 runtime 启动日志）。
	InstanceID string `json:"instanceId,omitempty"`
}

// ProbeQuery 是网络探测的查询条件。
type ProbeQuery struct {
	// Channels 是显式指定的通道 ID 列表；为空表示「全部通道」。
	Channels []string
	// Devices 是要解析到通道的设备 ID 列表。网络可达性是**通道**属性：一台
	// 设备连不上，先看它所在通道通不通。指定 Devices 时，把它们映射到各自的
	// 通道并去重后探测（同一条线上的多台设备只探一次）。
	Devices []string
	// Timeout 是单端点探测超时；<=0 用默认 3s。
	Timeout time.Duration
}

// ProbeReport 是网络探测端点的聚合响应。语义与 internal/probe 一致，但在此
// 重声明以避免 httpapi 反向依赖内部探测包（北向 API 是稳定的对外契约）。
type ProbeReport struct {
	GeneratedAt time.Time     `json:"generatedAt"`
	Total       int           `json:"total"`
	Results     []ProbeResult `json:"results"`
	Summary     ProbeSummary  `json:"summary"`
}

// ProbeResult 是单个网络端点的探测结果。
type ProbeResult struct {
	Channel   string `json:"channel"`
	Protocol  string `json:"protocol,omitempty"`
	Transport string `json:"transport,omitempty"`
	Address   string `json:"address,omitempty"`
	// Status 取值：ok | fail | unverified | unsupported。unverified 表示探测
	// 手段无法判定可达性（UDP 无连接），此时 reachable 必为 false。
	Status    string `json:"status"`
	Reachable bool   `json:"reachable"`
	RTTMs     int64  `json:"rttMs,omitempty"`
	Error     string `json:"error,omitempty"`
}

// ProbeSummary 是各状态计数，让概览告警不必遍历 Results。
type ProbeSummary struct {
	OK          int `json:"ok"`
	Fail        int `json:"fail"`
	Unverified  int `json:"unverified"`
	Unsupported int `json:"unsupported"`
}

// PointFilter 是点位查询条件。
type PointFilter struct {
	Device  string
	Q       string
	Quality []string
	Limit   int
}

// WriteItem 是一次写入请求。
type WriteItem struct {
	Point   string      `json:"point"`
	Value   model.Value `json:"value"`
	Confirm bool        `json:"confirm,omitempty"`
}

// WriteResult 是单点写入结果。
type WriteResult struct {
	Point     string        `json:"point"`
	OK        bool          `json:"ok"`
	Quality   model.Quality `json:"quality,omitempty"`
	AppliedAt *time.Time    `json:"appliedAt,omitempty"`
	Code      string        `json:"code,omitempty"`
	Message   string        `json:"message,omitempty"`
}

// APIError 是带 HTTP 状态与错误码的领域错误。Backend 用它表达可预期的失败。
//
// Code 是对外契约（稳定、机器可读、不随语言变化）；Message 是源语言（英语）
// 渲染结果，供审计日志与进程内调用方使用。给人看的响应正文由 Localized 按
// 请求语言重新渲染。
type APIError struct {
	Status  int            `json:"-"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`

	// format/args 是构造时的源语言模板与参数。保留它们（而不是保留已渲染的
	// 字符串）是 i18n 的前提：从成品句子里反推模板是不可靠的。
	format string
	args   []any
}

func (e *APIError) Error() string { return e.Code + ": " + e.Message }

// Localized 返回该错误在 l 语言下的消息文本。
//
// 没有对应翻译——或者这个错误不是经由 Errf 构造（没有模板）——时回退 Message，
// 也就是源语言渲染结果。因此最坏情况与未引入 i18n 之前逐字节相同：i18n 只会
// 让消息更贴近调用方语言，不会让任何一条消息变得更糟。
func (e *APIError) Localized(l i18n.Locale) string {
	if e == nil {
		return ""
	}
	if e.format == "" {
		return e.Message
	}
	return i18n.Translate(l, e.format, e.args...)
}

// Errf 构造一个 APIError。
func Errf(status int, code, format string, args ...any) *APIError {
	return &APIError{
		Status:  status,
		Code:    code,
		Message: fmt.Sprintf(format, args...),
		format:  format,
		args:    append([]any(nil), args...),
	}
}

// StagedPolicy 是灰度发布的推进策略。
type StagedPolicy struct {
	// BatchSize 是每批设备数；<=0 归一为 1。
	BatchSize int `json:"batchSize,omitempty"`
	// Observe 是每批下发后的观察窗口：窗口内拒绝推进下一批。
	Observe model.Duration `json:"observe,omitempty"`
	// MaxFailureRate 是观察窗口结束时「已下发设备」的采集失败率上限（0~1）。
	// 失败率按窗口内的增量计算（以每批下发时刻的累计读统计为基线，只统计
	// 基线之后的新样本），而非设备全生命周期的累计值。超过则以 baseVersion
	// 自动回滚并终止灰度；0 表示不做健康检查。
	MaxFailureRate float64 `json:"maxFailureRate,omitempty"`
}

// StagedStatus 是灰度发布（staged rollout）的对外视图。
//
// 灰度把一次全量配置变更切成若干批设备逐批下发：每批只改动该批设备，其余
// 设备保持当前生效配置。Active=false 且 Completed=true 表示已全部下发；
// Aborted=true 表示自动或人工回滚过（PausedReason 说明原因）。
type StagedStatus struct {
	Active        bool   `json:"active"`
	TargetVersion string `json:"targetVersion"`
	BaseVersion   string `json:"baseVersion"`
	TotalBatches  int    `json:"totalBatches"`
	// NextBatch 是下一批的序号；等于 TotalBatches 表示已下发完。
	NextBatch int  `json:"nextBatch"`
	Completed bool `json:"completed"`
	Aborted   bool `json:"aborted"`
	// Batches 是每批的设备 ID。Devices 是它的拍平结果（便于看整体影响面）。
	Batches [][]string `json:"batches"`
	Devices []string   `json:"devices"`
	// Observing/ObserveUntil/FailureRate/MaxFailureRate 构成观察窗口与健康判定。
	Observing      bool           `json:"observing"`
	Observe        model.Duration `json:"observe,omitempty"`
	ObserveUntil   time.Time      `json:"observeUntil,omitempty"`
	FailureRate    float64        `json:"failureRate"`
	MaxFailureRate float64        `json:"maxFailureRate,omitempty"`
	// PausedReason 是自动回滚的原因（人工 abort 为空）。
	PausedReason string    `json:"pausedReason,omitempty"`
	StartedAt    time.Time `json:"startedAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// Backend 是 runtime 需要实现的全部业务能力。
type Backend interface {
	Health() Health
	Ready() Ready
	Version() VersionInfo
	// Leader 返回本副本的集群角色视图（cluster 未启用时 enabled=false）。
	Leader() LeaderInfo
	Metrics() string
	Logs(device, level string, limit int) []obs.Entry

	Probe(ctx context.Context, q ProbeQuery) (ProbeReport, error)

	Devices(q string) []DeviceView
	Device(id string) (DeviceView, bool)
	Points(f PointFilter) []model.Sample
	Point(device, point string) (model.Sample, bool)
	Write(ctx context.Context, device string, items []WriteItem) ([]WriteResult, error)

	Config() (json.RawMessage, error)
	// Describe 返回站点侧配置的只读描述（配置哈希/站点/影响面计数），供中心
	// 管理平面做配置下发的比对与预览决策。不含配置正文。
	Describe() config.DescribeInfo
	ValidateConfig(raw json.RawMessage) error
	ApplyConfig(ctx context.Context, raw json.RawMessage, source string) (config.ApplyResult, error)
	ConfigVersions() []config.VersionInfo
	ConfigVersion(id string) (json.RawMessage, error)
	ConfigDiff(from, to string) (config.Diff, error)
	Rollback(ctx context.Context, version string) (config.ApplyResult, error)
	BeginStaged(ctx context.Context, raw json.RawMessage, source string, policy StagedPolicy) (StagedStatus, error)
	AdvanceStaged(ctx context.Context, source string) (StagedStatus, error)
	AbortStaged(ctx context.Context, source string) (config.ApplyResult, error)
	StagedStatusOf() StagedStatus

	Command(ctx context.Context, action string, params map[string]any) (any, error)

	Stream(filter func(model.Sample) bool, buffer int) (<-chan cache.Event, func())

	Alarms(f alarm.Filter) []alarm.Status
	Alarm(id string) (alarm.Status, bool)
	AlarmCounts() alarm.Counts
	AckAlarms(ctx context.Context, ids []string, all bool, by string) ([]alarm.Status, error)
	AlarmStream(buffer int) (<-chan alarm.Event, func())

	History(q history.Query) (history.Result, error)
	HistoryStats() (history.Stats, bool)

	DiagnosticsBundle(ctx context.Context) ([]byte, error)
	DiagnosticsArtifact(ctx context.Context, name string) ([]byte, error)

	AuditQuery(f audit.Filter) (audit.Result, error)
	AuditVerify() (audit.VerifyResult, error)
	AuditStats() (audit.Stats, bool)
	// AuditState 报告「审计是否必需、当前是否可用」，HTTP 层据此对变更类
	// 请求做 fail-closed 门控（storage.audit.required）。
	AuditState() AuditState
	// AuditProbe 在门控关闭时探测审计是否恢复（成功即清掉连续失败计数，
	// 门控重新打开）；未启用 required 或门控未关闭时返回 false。
	AuditProbe() bool

	RecordHTTP(path string, code int, d time.Duration)
}

// ---------------------------------------------------------------------------
// Server
// ---------------------------------------------------------------------------

// Server 是 HTTP handler。
type Server struct {
	opt Options
	be  Backend
	log *slog.Logger

	mux     *http.ServeMux
	reqSeq  atomic.Uint64
	sseLive atomic.Int64

	// staticPaths 是注册在 mux 上的**固定**路由集合（不含 {参数} 段）。用它把
	// 指标标签限制在有限集合内：未命中的任意路径（404、扫描器、垃圾 URL）统一
	// 折叠成一个哨兵标签，避免 Prometheus 式注册表被「每条随机路径一个新标签」
	// 撑爆内存。routes() 注册时自动填充，新增静态路由无需再手改这里。
	staticPaths map[string]bool

	// denied 给「拒绝类审计」限速（见 denialAuditLimiter）：401/403/429 都是
	// 无需凭据即可无限重复的路径，逐条落盘会把一次 HTTP 请求放大成多次磁盘
	// 写入，并在审计目录的字节上限内把真正的操作记录整段淘汰掉。
	denied denialAuditLimiter
}

// ---------------------------------------------------------------------------
// 身份与授权
// ---------------------------------------------------------------------------

type actorCtxKey struct{}

// Actor 是已通过认证的调用方。HTTP 层只用它做两件事：判定权限，以及写进
// 审计记录。角色解析到具体权限判定发生在 rbac 包。
type Actor struct {
	User      string
	Role      rbac.Role
	Remote    string
	RequestID string
	// TokenHash 是当前会话 Token 的 sha256（不落明文）。用于「吊销全部会话时
	// 自动豁免调用方自己」——否则一次忘传 except 的 revoke-all 就会把执行它的
	// 管理员也一起踢下线，多副本部署里等于把所有 admin 锁死。
	TokenHash [32]byte
}

// ActorFrom 从 context 取出调用方身份。ok=false 表示请求未经过认证流程
// （例如内部调用方），此时上游应当记 system。
func ActorFrom(ctx context.Context) (Actor, bool) {
	a, ok := ctx.Value(actorCtxKey{}).(Actor)
	return a, ok
}

// guard 认证 + 授权。它是所有业务路由的唯一入口：权限写在路由注册处，
// 漏写即编译期不可表达。
//
// 两种失败分开记：未认证（401 auth.unauthorized）是有意为之的探测或凭据
// 问题；越权（403 auth.forbidden）是「有身份但不够」——后者才需要进审计，
// 因为前者会被扫描器无限产生。
func (s *Server) guard(perm rbac.Permission, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// R-3：认证策略前置检查（per-IP 锁定 / 全局熔断）。锁定拒绝进审计，
		// 因为扫描器会无限触发；开放模式（无凭据）不接 policy。
		if s.opt.Policy != nil && !s.opt.Auth.Open() {
			ip := s.clientIP(r)
			if ok, _ := s.opt.Policy.Allow(ip); !ok {
				s.auditDenied(r, Actor{}, "auth.locked", http.StatusTooManyRequests,
					"authentication attempts exhausted", perm)
				s.fail(w, r, Errf(http.StatusTooManyRequests, "auth.locked",
					"authentication attempts exhausted; retry later"))
				return
			}
		}
		actor, ok := s.authenticate(r)
		if !ok {
			// 认证失败后记录（触发 per-IP 计数与全局熔断）。whoami 绕过 guard，
			// 因此不进入这里——whoami 的认证失败不计入锁定（诊断端点需要可读）。
			if s.opt.Policy != nil && !s.opt.Auth.Open() {
				s.opt.Policy.RecordFailure(s.clientIP(r))
			}
			s.auditDenied(r, actor, "auth.unauthorized", http.StatusUnauthorized,
				"missing or invalid bearer token", perm)
			w.Header().Set("WWW-Authenticate", `Bearer realm="uic"`)
			s.fail(w, r, Errf(http.StatusUnauthorized, "auth.unauthorized",
				"missing or invalid bearer token"))
			return
		}
		if !rbac.Can(actor.Role, perm) {
			s.auditDenied(r, actor, "auth.forbidden", http.StatusForbidden,
				"role "+string(actor.Role)+" lacks "+string(perm), perm)
			s.fail(w, r, Errf(http.StatusForbidden, "auth.forbidden",
				"role %q lacks permission %q", actor.Role, perm))
			return
		}
		actor.Remote = r.RemoteAddr
		actor.RequestID = requestID(r)
		next(w, r.WithContext(context.WithValue(r.Context(), actorCtxKey{}, actor)))
	}
}

// guardReadPublic 保留旧语义：MetricsPublic 为 true 时 metrics 免认证。
func (s *Server) guardReadPublic(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.opt.MetricsPublic && r.URL.Path == "/api/v1/metrics" {
			next(w, r)
			return
		}
		s.guard(rbac.PermRead, next)(w, r)
	}
}

// authenticate 解析凭据。opt.Auth 为 nil 时退化为「Token 非空即全权」，这是
// 兼容旧部署的单凭据路径。
//
// 关键细节：opt.Auth 为 nil 只发生在调用方没接多身份凭据表时（例如旧测试
// 直接构造 Server）。此时如果 opt.Token 也是空，历史上是**完全开放**而不是
// 拒绝，runtime 依赖这个语义启动无认证的最小部署，因此这里保持放行。
//
// R-3 会话闲置超时：Token 有效且 policy 已配置时，检查该 Token 的会话是否
// 因长期闲置被服务端关闭——超时则拒绝（提示需轮换 Token）。认证成功后立即
// 刷新 lastSeen 并重置该 IP 的失败计数（这是「成功认证重置锁定」的唯一入口）。
func (s *Server) authenticate(r *http.Request) (Actor, bool) {
	if s.opt.Auth == nil {
		if s.opt.Token == "" {
			return Actor{User: "anonymous", Role: rbac.RoleAdmin}, true
		}
		got := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if got == "" {
			return Actor{}, false
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.opt.Token)) != 1 {
			return Actor{}, false
		}
		return Actor{User: "api", Role: rbac.RoleAdmin}, true
	}
	raw := strings.TrimSpace(r.Header.Get("Authorization"))
	// 开放模式（未配置任何凭据）下认证被显式关闭：不带 Token 也应通过。
	// 这正是 opt.Auth 为 nil 时「Token 为空即开放」的等价语义，只是搬到了
	// 凭据表内部，以便热更新时能在「多身份」与「开放」之间切换。
	if s.opt.Auth.Open() {
		return Actor{User: "anonymous", Role: rbac.RoleAdmin}, true
	}
	if !strings.HasPrefix(raw, "Bearer ") {
		return Actor{}, false
	}
	token := strings.TrimSpace(raw[len("Bearer "):])
	p, ok := s.opt.Auth.Authenticate(token)
	if !ok {
		return Actor{}, false
	}
	// R-2.4 b) 主动吊销会话：Token 哈希已在吊销表里时直接拒绝，且必须在任何
	// 「认证成功」的副作用之前判定。否则一个被吊销的 Token 仍会走到下面的
	// SessionAlive（登记/刷新会话）与 RecordSuccess（delete 掉该 IP 的失败
	// 计数）——等于给持有旧 Token 的攻击者一个「清空锁定计数」的后门：每次
	// 用它触发一次，per-IP 失败计数就被清零一次，brute-force 锁定永远攒不起。
	// 哈希不落明文，与凭据表存储方式一致。sum 在下面 Policy 判定里复用。
	sum := sha256.Sum256([]byte(token))
	if s.opt.Auth.Revoked(sum) {
		return Actor{}, false
	}
	// R-3：会话闲置超时检查与保活；R-4：口令到期检查。均只读或副作用有界，
	// 放在吊销判定之后，确保被吊销的 Token 不刷新会话、不重置失败计数。
	if s.opt.Policy != nil {
		if !s.opt.Policy.TokenFresh(s.opt.Auth.Store(), sum) {
			return Actor{}, false
		}
		if !s.opt.Policy.SessionAlive(sum) {
			return Actor{}, false
		}
		s.opt.Policy.RecordSuccess(s.clientIP(r), sum)
	}
	return Actor{User: p.User, Role: p.Role, TokenHash: sum}, true
}

// clientIP 提取真实客户端 IP。policy 已配置时用它（支持可信代理 XFF）；
// 否则直接用 RemoteAddr 去端口。
func (s *Server) clientIP(r *http.Request) string {
	if s.opt.Policy != nil {
		return s.opt.Policy.SourceIP(r)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) auditDenied(r *http.Request, a Actor, code string, status int, msg string, perm rbac.Permission) {
	if s.opt.Audit == nil {
		return
	}
	// 限速：把所有拒绝类记录收敛到「每个错误码每个窗口最多一条 + 抑制计数」。
	// 详见 denialAuditLimiter 的说明。
	emit, suppressed := s.denied.note(code, s.opt.Now())
	if !emit {
		return
	}
	var detail map[string]string
	if suppressed > 0 {
		detail = map[string]string{"suppressed": strconv.Itoa(suppressed)}
	}
	// Action 记「发生了哪类拒绝」，Target 记「当时要的权限」：
	// 事后最常问的两个问题是「有没有人一直在试」与「他缺的是哪个权限」。
	s.opt.Audit.AuditHTTP(r.Context(), AuditEvent{
		User:      actorName(a),
		Role:      string(a.Role),
		Action:    code,
		Target:    string(perm),
		Result:    auditDeniedResult(status),
		Code:      code,
		Message:   msg,
		Remote:    r.RemoteAddr,
		RequestID: requestID(r),
		Detail:    detail,
	})
}

// deniedAuditWindow 是同一错误码两次拒绝审计落盘之间的最小间隔。
const deniedAuditWindow = time.Second

// denialAuditLimiter 给「拒绝类审计」做限速与计数聚合。
//
// 为什么需要：guard 的三条拒绝路径（per-IP 锁定 429、未认证 401、越权 403）
// 都经由 auditDenied 写审计，其中 401/429 完全不需要凭据——换源地址就能无限
// 重复。每条都落盘意味着一次低成本 HTTP 请求被放大成多次磁盘写入（Append 还会
// 写锚点文件并逐条 Flush），既能打满磁盘 I/O，又会在审计目录的字节上限内把
// 真正的操作记录整段淘汰掉（保留策略按字节淘汰最旧的段）。这正违反等保
// 「审计记录应受到保护，避免被未预期的删除、修改或覆盖」。
//
// 策略：按**错误码**分别限速（码是有限的几个常量，状态 O(1)），每个窗口最多
// 落一条，其余只累加计数；下一条落盘时把「上窗口抑制了多少条」写进 Detail，
// 既保住「有人在爆破」这个信号，也不让审计被噪声淹没。按码分桶而非全局限速，
// 是为了避免「用 401 洪水把并发的 403 越权记录冲掉」——后者才真正需要人看。
type denialAuditLimiter struct {
	mu    sync.Mutex
	marks map[string]denialMark
}

type denialMark struct {
	at         time.Time
	suppressed int
}

// note 记录一次拒绝事件。emit 为 true 时调用方应真正写审计；suppressed 是
// 上一窗口内被抑制、需要在本次记录里补报的条数。
func (l *denialAuditLimiter) note(code string, now time.Time) (emit bool, suppressed int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.marks == nil {
		l.marks = map[string]denialMark{}
	}
	m, ok := l.marks[code]
	if ok && now.Sub(m.at) < deniedAuditWindow {
		m.suppressed++
		l.marks[code] = m
		return false, 0
	}
	l.marks[code] = denialMark{at: now}
	return true, m.suppressed
}

func actorName(a Actor) string {
	if a.User == "" {
		return "anonymous"
	}
	return a.User
}

func auditDeniedResult(status int) string {
	if status == http.StatusForbidden {
		return "denied"
	}
	return "error"
}

// whoami 回答「我在这台网关上是谁」。公开端点：客户端要先知道「这里到底
// 要不要凭据」才能决定弹不弹登录框。
//
// 它**不列举用户**。之前那版把整张凭据表的用户名与角色返回给任何匿名
// 请求，等于把账号清单（以及谁有 admin）免费送给扫描器；枚举是
// /auth/users 的事，需要 audit.read。
func (s *Server) whoami(w http.ResponseWriter, r *http.Request) error {
	body := map[string]any{
		"user": "", "role": "", "open": false, "authenticated": false,
		"permissions": []string{},
	}
	actor, ok := s.authenticate(r)
	if !ok {
		// 认证开着但这次没带（或带错）凭据。200 而不是 401：调用方问的
		// 是「认证模式」，不是「我能进吗」——后者由真正的业务端点回答。
		writeOK(w, body)
		return nil
	}
	perms := rbac.Grants(actor.Role)
	names := make([]string, len(perms))
	for i, p := range perms {
		names[i] = string(p)
	}
	body["user"] = actor.User
	body["role"] = string(actor.Role)
	body["open"] = s.openMode()
	body["authenticated"] = !body["open"].(bool)
	body["permissions"] = names
	writeOK(w, body)
	return nil
}

// openMode 报告认证是否处于「无凭据」的开放状态。
func (s *Server) openMode() bool {
	if s.opt.Auth == nil {
		return s.opt.Token == ""
	}
	return s.opt.Auth.Open()
}

// authUsers 列出全部账号，需要 audit.read。
//
// 只返回用户名与角色：Token 与哈希一旦出现在响应里，它就同时进了浏览器
// 历史、代理日志和截图。凭据的轮换不走这个接口。
func (s *Server) authUsers(w http.ResponseWriter, _ *http.Request) error {
	items := []map[string]any{}
	if s.opt.Auth == nil {
		if s.opt.Token != "" {
			items = append(items, map[string]any{"user": "api", "role": string(rbac.RoleAdmin)})
		}
	} else {
		for _, p := range s.opt.Auth.Users() {
			items = append(items, map[string]any{"user": p.User, "role": string(p.Role)})
		}
	}
	writeOK(w, map[string]any{"items": items, "open": s.openMode(), "count": len(items)})
	return nil
}

// authRevoke 吊销指定用户的全部会话（POST body: {"user":"..."}）。
//
// 需要 PermConfigWrite：吊销会话是改变系统认证状态的动作，与「应用配置」
// 同级权限。审计留痕（含操作者与被吊销用户）。
//
// Open 模式下直接返回 409 拒绝：认证被关闭时不存在「会话」可吊销。
func (s *Server) authRevoke(w http.ResponseWriter, r *http.Request) error {
	if s.opt.Auth == nil || s.opt.Auth.Open() {
		return Errf(http.StatusConflict, "auth.open_mode", "authentication is open; no sessions to revoke")
	}
	var req struct {
		User string `json:"user"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.opt.MaxBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return Errf(http.StatusBadRequest, "auth.bad_request", "invalid JSON body: %v", err)
	}
	if req.User == "" {
		return Errf(http.StatusBadRequest, "auth.bad_request", "user is required")
	}
	actor, _ := ActorFrom(r.Context())
	n := s.opt.Auth.RevokeUser(req.User)
	if s.opt.Audit != nil {
		s.opt.Audit.AuditHTTP(r.Context(), AuditEvent{
			User:      actorName(actor),
			Role:      string(actor.Role),
			Action:    "auth.revoke",
			Target:    string(rbac.PermConfigWrite),
			Result:    "ok",
			Code:      "auth.revoke",
			Message:   fmt.Sprintf("revoked %d sessions for user %q", n, req.User),
			Remote:    r.RemoteAddr,
			RequestID: requestID(r),
		})
	}
	writeOK(w, map[string]any{"revoked": n, "user": req.User})
	return nil
}

// authRevokeAll 吊销全部会话，except 字段除外（防止管理员把自己踢下线）。
//
// 需要 PermConfigWrite。审计留痕。
func (s *Server) authRevokeAll(w http.ResponseWriter, r *http.Request) error {
	if s.opt.Auth == nil || s.opt.Auth.Open() {
		return Errf(http.StatusConflict, "auth.open_mode", "authentication is open; no sessions to revoke")
	}
	actor, _ := ActorFrom(r.Context())
	var req struct {
		Except string `json:"except"` // 额外豁免的 Token 原文（明文），留空=仅豁免调用方自己
	}
	// 空 body 合法（等价于 except 为空）；但畸形/超大 body 必须拒绝——旧实现
	// 用 `_ = Decode` 吞掉错误，一个截断的 `{"except":` 会被当成「无豁免」，
	// 把调用方自己也吊销下线。把「读不懂」当「没写」是危险的默认。
	r.Body = http.MaxBytesReader(w, r.Body, s.opt.MaxBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		return Errf(http.StatusBadRequest, "auth.bad_request", "invalid JSON body: %v", err)
	}
	// 调用方自己始终豁免：except 只用于「额外豁免他人」，绝不用于「把自己踢掉」。
	// 忘传 except 时若只按请求里的 except 吊销，会把执行吊销的管理员一并下线——
	// revoke-all 的语义本就是「保住处置者、清掉其它会话」，把调用方一起吊销是一个
	// 把全部 admin 锁死的脚枪。请求里显式给了 except 时以它为准，并叠加调用方底线。
	except := [][32]byte{actor.TokenHash}
	if req.Except != "" {
		except = append(except, sha256.Sum256([]byte(req.Except)))
	}
	n := s.opt.Auth.RevokeAll(except...)
	if s.opt.Audit != nil {
		s.opt.Audit.AuditHTTP(r.Context(), AuditEvent{
			User:      actorName(actor),
			Role:      string(actor.Role),
			Action:    "auth.revoke_all",
			Target:    string(rbac.PermConfigWrite),
			Result:    "ok",
			Code:      "auth.revoke_all",
			Message:   fmt.Sprintf("revoked %d sessions (except one)", n),
			Remote:    r.RemoteAddr,
			RequestID: requestID(r),
		})
	}
	writeOK(w, map[string]any{"revoked": n})
	return nil
}

// New 构造 HTTP 层并注册全部路由。
func New(opt Options, be Backend, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{opt: opt.withDefaults(), be: be, log: log, mux: http.NewServeMux(), staticPaths: map[string]bool{}}
	s.routes()
	return s
}

// SSEClients 返回当前 SSE 连接数（用于健康与测试）。
func (s *Server) SSEClients() int64 { return s.sseLive.Load() }

func (s *Server) routes() {
	h := s.handle
	// register 统一登记路由：固定路径（不含 {参数}）记进 staticPaths，供
	// metricPath 把指标标签收敛到有限集合。所有路由都必须走这里，漏记只会
	// 让该路由的指标退化成哨兵标签（仍然有界），不会重新打开基数爆炸的口子。
	register := func(pattern string, handler http.HandlerFunc) {
		p := pattern
		if i := strings.IndexByte(p, ' '); i >= 0 {
			p = strings.TrimSpace(p[i+1:])
		}
		if p != "" && !strings.ContainsAny(p, "{}") {
			s.staticPaths[p] = true
		}
		s.mux.HandleFunc(pattern, handler)
	}
	// route 把「路径模式 + 所需权限」绑在一起。权限写在路由旁边而不是
	// 集中在一张表里，是因为新增路由时最容易被忘掉的就是权限——写在这里，
	// 漏掉就是编译期可见的（route 的第二个参数不能省）。
	route := func(pattern string, perm rbac.Permission, fn func(http.ResponseWriter, *http.Request) error) {
		register(pattern, s.guard(perm, h(fn)))
	}
	// public 是无需任何权限的端点：健康探针与版本号必须能被负载均衡与
	// 监控系统直接访问，否则「服务是否活着」本身也要凭据才能回答。
	public := func(pattern string, fn func(http.ResponseWriter, *http.Request) error) {
		register(pattern, h(fn))
	}
	// guardRead 是需要读权限、但登录态可匿名探测的端点（健康/选主/指标）。
	guardRead := func(pattern string, fn func(http.ResponseWriter, *http.Request) error) {
		register(pattern, s.guardReadPublic(h(fn)))
	}

	public("GET /healthz", s.healthz)
	public("GET /readyz", s.readyz)
	public("GET /api/v1/version", s.version)
	guardRead("GET /api/v1/health", s.health)
	guardRead("GET /api/v1/leader", s.leader)
	guardRead("GET /api/v1/metrics", s.metrics)
	public("GET /api/v1/auth/me", s.whoami)

	route("GET /api/v1/devices", rbac.PermRead, s.devices)
	route("GET /api/v1/devices/{device}", rbac.PermRead, s.device)
	route("GET /api/v1/devices/{device}/points", rbac.PermRead, s.devicePoints)

	route("GET /api/v1/points", rbac.PermRead, s.points)
	route("GET /api/v1/points/{device}/{point}", rbac.PermRead, s.point)
	route("POST /api/v1/points/{device}/{point}/write", rbac.PermWrite, s.writeOne)
	route("POST /api/v1/points/{device}/write", rbac.PermWrite, s.writeBatch)

	route("GET /api/v1/config", rbac.PermConfigRead, s.configGet)
	// describe 是站点侧只读镜像：中心管理平面拉取它以做配置下发的比对
	// （configVersion 哈希比对决定是否下发）与影响面预览。与 GET /config
	// 的分工：/config 给正文（脱敏），/config/describe 给决策所需的最小描述。
	route("GET /api/v1/config/describe", rbac.PermConfigRead, s.configDescribe)
	route("POST /api/v1/config/validate", rbac.PermConfigWrite, s.configValidate)
	route("POST /api/v1/config/apply", rbac.PermConfigWrite, s.configApply)
	route("GET /api/v1/config/versions", rbac.PermConfigRead, s.configVersions)
	route("GET /api/v1/config/versions/{id}", rbac.PermConfigRead, s.configVersion)
	route("GET /api/v1/config/diff", rbac.PermConfigRead, s.configDiff)
	route("POST /api/v1/config/rollback", rbac.PermConfigWrite, s.configRollback)
	route("GET /api/v1/config/staged", rbac.PermConfigRead, s.configStagedStatus)
	route("POST /api/v1/config/staged", rbac.PermConfigWrite, s.configStagedBegin)
	route("POST /api/v1/config/staged/advance", rbac.PermConfigWrite, s.configStagedAdvance)
	route("POST /api/v1/config/staged/abort", rbac.PermConfigWrite, s.configStagedAbort)

	// 命令的路由级权限只到 PermCommand；具体动作是高危还是普通，要解析
	// 请求体才知道，因此在 handler 里再判一次（见 command）。
	route("POST /api/v1/commands", rbac.PermCommand, s.command)
	route("GET /api/v1/logs", rbac.PermDiagnostics, s.logs)
	route("GET /api/v1/stream", rbac.PermRead, s.stream)

	route("GET /api/v1/alarms", rbac.PermRead, s.alarmsList)
	route("POST /api/v1/alarms/ack", rbac.PermAlarmAck, s.alarmsAck)
	route("GET /api/v1/alarms/stream", rbac.PermRead, s.alarmsStream)
	route("GET /api/v1/alarms/{id}", rbac.PermRead, s.alarmGet)
	route("POST /api/v1/alarms/{id}/ack", rbac.PermAlarmAck, s.alarmAck)
	route("GET /api/v1/history", rbac.PermRead, s.history)
	route("GET /api/v1/diagnostics/bundle", rbac.PermDiagnostics, s.bundle)
	route("GET /api/v1/diagnostics/{artifact}", rbac.PermDiagnostics, s.diagnosticsArtifact)
	route("GET /api/v1/diagnostics/probe", rbac.PermDiagnostics, s.probe)

	route("GET /api/v1/audit", rbac.PermAuditRead, s.auditList)
	route("GET /api/v1/audit/verify", rbac.PermAuditRead, s.auditVerify)
	route("GET /api/v1/audit/stats", rbac.PermAuditRead, s.auditStats)
	route("GET /api/v1/auth/users", rbac.PermAuditRead, s.authUsers)
	route("POST /api/v1/auth/revoke", rbac.PermConfigWrite, s.authRevoke)
	route("POST /api/v1/auth/revoke-all", rbac.PermConfigWrite, s.authRevokeAll)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := s.opt.Now()
	code := 0
	ww := &statusWriter{ResponseWriter: w, code: &code}
	reqID := r.Header.Get("X-Request-Id")
	if !safeRequestID(reqID) {
		reqID = fmt.Sprintf("req-%d-%d", start.UnixNano(), s.reqSeq.Add(1))
	}
	ww.Header().Set("X-Request-Id", reqID)
	// 安全响应头（所有响应，含 401/404/预检）：
	//   - nosniff：禁止浏览器把 JSON 当别的类型解释（防内容嗅探型 XSS）；
	//   - DENY：API 不该被任何页面嵌入；
	//   - no-referrer：不在外跳时泄露管理端 URL；
	//   - no-store：配置/审计/凭据相关响应不允许中间代理缓存；
	//   - HSTS：仅当本进程自己提供 TLS 时发送，把后续访问钉死在 HTTPS。
	// SSE 端点随后会把自己改成 no-cache, no-transform（流式响应需要）。
	ww.Header().Set("X-Content-Type-Options", "nosniff")
	ww.Header().Set("X-Frame-Options", "DENY")
	ww.Header().Set("Referrer-Policy", "no-referrer")
	ww.Header().Set("Cache-Control", "no-store")
	if s.opt.HSTS {
		// 一年、不含 includeSubDomains：API 可能与其它服务共享父域，把 HSTS
		// 扩散到整个父域不是本服务的权限。
		ww.Header().Set("Strict-Transport-Security", "max-age=31536000")
	}
	r = r.WithContext(context.WithValue(r.Context(), ctxKeyRequestID{}, reqID))

	// 反向代理前缀归一。前缀不匹配的请求是「打错门」的 404，也必须经由 ww
	// 与 s.record：否则它会绕过本函数统一设置的安全响应头（nosniff/DENY/
	// no-referrer/no-store/X-Request-Id）与指标统计，成为「404 路径不带安全头」
	// 的缺口——此前这条分支直接写 w 并 return，正是这样的绕过面。
	path := r.URL.Path
	if s.opt.BasePath != "" {
		switch {
		case path == s.opt.BasePath:
			path = "/"
		case strings.HasPrefix(path, s.opt.BasePath+"/"):
			path = strings.TrimPrefix(path, s.opt.BasePath)
		default:
			http.NotFound(ww, r)
			s.record(r, ww.status(), start)
			return
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = path
		r = r2
	}

	if s.opt.AllowedOrigin != "" {
		ww.Header().Set("Access-Control-Allow-Origin", s.opt.AllowedOrigin)
		ww.Header().Set("Vary", "Origin")
		ww.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Request-Id, X-Idempotency-Key")
		ww.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		if r.Method == http.MethodOptions {
			ww.WriteHeader(http.StatusNoContent)
			return
		}
	}

	if !s.authorized(r) {
		ww.Header().Set("WWW-Authenticate", `Bearer realm="uic"`)
		s.fail(ww, r, Errf(http.StatusUnauthorized, "auth.unauthorized", "missing or invalid bearer token"))
		s.record(r, ww.status(), start)
		return
	}

	defer func() {
		if rec := recover(); rec != nil {
			s.log.Error("http_panic", "path", r.URL.Path, "panic", rec)
			if code == 0 {
				s.fail(ww, r, Errf(http.StatusInternalServerError, "internal.panic", "internal error"))
			}
		}
		s.record(r, ww.status(), start)
	}()

	// 审计 fail-closed 门控（storage.audit.required）。只对变更类请求生效：
	// 读请求不产生需要留痕的事实，审计故障时把它们也拒掉，只会让运维连
	// 「现在什么状态」都看不到。
	if s.isMutating(r, path) && !s.auditGate(ww, r) {
		return
	}

	s.mux.ServeHTTP(ww, r)
}

// readOnlyPOST 是「用 POST 但语义只读」的路径白名单。门控关的是「不会留痕
// 的写」；校验一份配置不改变任何状态，审计故障时反而更需要它可用——否则连
// 「这份配置改完合不合法」都问不了。
var readOnlyPOST = map[string]bool{
	"/api/v1/config/validate": true,
}

// isMutating 报告请求是否可能改变服务端状态。未知方法按变更处理（宁可多拦）：
// 漏拦一个写方法等于在 required 模式下放行一条无痕写入，误拦一个只读方法
// 只是多一次 503。
func (s *Server) isMutating(r *http.Request, path string) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	case http.MethodPost:
		return !readOnlyPOST[path]
	}
	return true
}

// auditGate 在 required 模式下对变更类请求做门控，返回 false 表示请求已经被
// 处理完（拒绝，或已按四缓冲后的结果写过响应），调用方不应再进 mux。
func (s *Server) auditGate(ww *statusWriter, r *http.Request) bool {
	if s.be == nil {
		return true
	}
	st := s.be.AuditState()
	if !st.Required {
		return true
	}
	if st.Blocked {
		// 熔断器的 half-open：先探测一次审计是否恢复。探测是一次真实写入，
		// 成功会清掉连续失败计数、门控随之打开；失败则本次请求明确拒绝。
		if !s.be.AuditProbe() {
			s.auditBlocked(ww, r, "audit storage is unavailable and storage.audit.required=true: mutating requests are rejected until audit writes recover")
			return false
		}
		if s.be.AuditState().Blocked {
			s.auditBlocked(ww, r, "audit storage is still unavailable: mutating requests are rejected")
			return false
		}
	}
	// required 且当前可用：给请求挂审计标记并缓冲响应。若这个请求自己的审计
	// 写失败了，原样返回 2xx 就是一句谎话（「已生效且已留痕」不成立），改为
	// 如实说「操作可能已执行但未留痕」。
	ctx, mark := WithAuditMark(r.Context())
	buf := &responseBuffer{header: make(http.Header)}
	s.mux.ServeHTTP(buf, r.WithContext(ctx))
	if mark.Failed() && buf.status() >= 200 && buf.status() < 300 {
		s.auditBlocked(ww, r, "audit write failed while handling this request: the operation may have been applied but was not recorded — verify the resulting state before retrying")
		return false
	}
	buf.flush(ww)
	return false
}

// auditBlocked 写出「审计不可用，写操作被拒」的 503。带上 Retry-After 让
// 客户端/网关知道这是可恢复的暂时性失败，而不是重试也没用的 4xx。
func (s *Server) auditBlocked(ww *statusWriter, r *http.Request, msg string) {
	ww.Header().Set("Retry-After", "5")
	s.fail(ww, r, Errf(http.StatusServiceUnavailable, "audit.unavailable", "%s", msg))
}

// responseBuffer 是 required 模式下的响应缓冲：先接住 handler 的输出，等
// 审计结果确定后再决定「照发」还是改写为 503。只用于变更类请求（JSON、小
// 响应），不涉及 SSE 流。
type responseBuffer struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (b *responseBuffer) Header() http.Header { return b.header }

func (b *responseBuffer) WriteHeader(code int) {
	if b.code == 0 {
		b.code = code
	}
}

func (b *responseBuffer) Write(p []byte) (int, error) {
	if b.code == 0 {
		b.code = http.StatusOK
	}
	return b.body.Write(p)
}

func (b *responseBuffer) status() int {
	if b.code == 0 {
		return http.StatusOK
	}
	return b.code
}

// flush 把缓冲的响应原样写给真实 writer（会经过 statusWriter，指标照常记录）。
func (b *responseBuffer) flush(dst http.ResponseWriter) {
	for k, vs := range b.header {
		dst.Header()[k] = append([]string(nil), vs...)
	}
	dst.WriteHeader(b.status())
	_, _ = dst.Write(b.body.Bytes())
}

func (s *Server) record(r *http.Request, code int, start time.Time) {
	if s.be != nil {
		s.be.RecordHTTP(s.metricPath(r.URL.Path), code, s.opt.Now().Sub(start))
	}
}

// metricPathOther 是所有「未命中任何已知路由」的路径统一折叠成的哨兵标签。
const metricPathOther = "/:other"

// metricPath 把请求路径归一化成有限的指标标签集合。
// 这是指标标签的第一条纪律：标签值必须来自有限集合。Prometheus 风格的注册表
// 从不回收标签集合，每出现一个新的标签组合就多占一份内存且永不释放——一个
// 客户端（或误配置的探针）只要反复请求带不同路径参数的 URL，就能把 /metrics
// 撑爆。因此：
//   - 固定路由（staticPaths，由 routes() 自动登记）原样返回；
//   - 带 {参数} 的动态路由按前缀归一化成 :device/:point/:id/:artifact 占位符；
//   - **其余一切**（404、扫描器、任意垃圾路径）折叠成 metricPathOther。
//
// 之前的实现对这些其它路径直接 `return p`，于是 /random-1、/random-2 …… 每条
// 都能成为新标签，把「归一化」这道防线从 404 缺口绕了过去。
func (s *Server) metricPath(p string) string {
	if s.staticPaths[p] {
		return p
	}
	const dev = "/api/v1/devices/"
	const pts = "/api/v1/points/"
	const ver = "/api/v1/config/versions/"
	const alm = "/api/v1/alarms/"
	const diag = "/api/v1/diagnostics/"
	switch {
	case strings.HasPrefix(p, dev):
		// seg[0] 是设备号，一律归一化为占位符；其后只保留固定的 "points"
		// 段，其余（如 /{device}/xyz、/{device}/points/{x} 这类并不存在的
		// 子路径）全部折叠，避免任意路径进入标签。
		seg := strings.Split(strings.TrimPrefix(p, dev), "/")
		out := dev + ":device"
		if len(seg) >= 2 && seg[1] == "points" {
			out += "/points"
		}
		return out
	case strings.HasPrefix(p, pts):
		seg := strings.Split(strings.TrimPrefix(p, pts), "/")
		if len(seg) >= 2 {
			switch {
			case seg[1] == "write":
				return pts + ":device/write"
			case len(seg) >= 3 && seg[2] == "write":
				return pts + ":device/:point/write"
			default:
				return pts + ":device/:point"
			}
		}
	case strings.HasPrefix(p, ver):
		return ver + ":id"
	case strings.HasPrefix(p, alm):
		// /alarms/{id}（查单条）与 /alarms/{id}/ack（确认）带动态 id，
		// 且查不到会 404——若不归一化，任意 id 都会成为新标签。/alarms
		// 列表本身是固定路径，走不到这个前缀。
		seg := strings.Split(strings.TrimPrefix(p, alm), "/")
		if len(seg) >= 2 && seg[1] == "ack" {
			return alm + ":id/ack"
		}
		return alm + ":id"
	case strings.HasPrefix(p, diag):
		// /diagnostics/{artifact} 是动态路由（/bundle、/probe 已在 staticPaths
		// 命中、走不到这里）。任意 artifact 名归一化为占位符。
		return diag + ":artifact"
	}
	return metricPathOther
}

// authorized 是 ServeHTTP 入口的轻量放行判定：它回答「这个请求是否可能
// 携带有效凭据、值得进 mux 交给 guard 做真正的认证与授权」。
//
// 历史实现只认单凭据 legacy token（ConstantTimeCompare(opt.Token)），这与
// 后来的多身份凭据表（opt.Auth）和认证安全策略（opt.Policy）分裂成两处认证：
// 错 token 在 ServeHTTP 这一层就被 401 拦掉，根本到不了 guard，于是 per-IP
// 失败计数与全局熔断永远收不到事件（等保 R-3 失效）。
//
// 这里改为与 guard 的 authenticate 同源：
//   - 开放模式（无 token 且无多身份凭据表，或凭据表为空）：一律放行，让
//     guard/authenticate 决定语义；
//   - 探针端点（/healthz、/readyz、/version）与 whoami（/api/v1/auth/me，
//     诊断「认证模式」的端点，必须匿名可读）放行；
//   - 其余必须有 Bearer 凭据，但有效性校验留给 guard——此处只做「像不像认证
//     请求」的粗判，避免双重认证再次割裂 policy 的失败计数。
func (s *Server) authorized(r *http.Request) bool {
	// 开放模式：无凭据部署，任何请求都放行（guard 内 authenticate 同样放行）。
	if s.openMode() {
		return true
	}
	switch r.URL.Path {
	case "/healthz", "/readyz", "/api/v1/version", "/api/v1/auth/me":
		return true
	case "/api/v1/metrics":
		if s.opt.MetricsPublic {
			return true
		}
	}
	// 非开放模式：请求必须带 Bearer 前缀才往下走。具体 token 是否有效不在这里
	// 判定——交给 guard 的 authenticate，确保每一次认证失败都流经 policy 计数。
	auth := r.Header.Get("Authorization")
	const prefix = "Bearer "
	return len(auth) > len(prefix) && strings.EqualFold(auth[:len(prefix)], prefix)
}

type ctxKeyRequestID struct{}

// maxRequestIDLen 是接受客户端 X-Request-Id 的最大长度。请求 ID 只是关联与
// 审计用的短标识；把它留给客户端意味着对方可以塞到 MaxHeaderBytes（默认 1MiB）
// 那么长——原样回写响应头、写进每条审计记录的 RequestID 字段、写进日志，一个
// 字段就被放大成每请求近 1MiB。配合审计保留策略，攻击者用少量超大 ID 请求就能
// 把真实审计记录挤出保留窗口（等保「审计记录保护」的可用性面），也顺带把响应
// 头撑大。超长或含非安全字符一律丢弃，改用服务端生成的 ID。
const maxRequestIDLen = 128

// safeRequestID 报告客户端提供的请求 ID 是否可直接采用。只放行常见关联 ID
// 用到的可见字符（字母/数字与 - _ . : / = + @）：既挡住换行/控制字符（响应头
// 注入与日志伪造），又把长度钉死在一个短标识的量级。不合法时不报错——请求 ID
// 是便利功能，不值得让整个请求失败，退回服务端生成即可。
func safeRequestID(s string) bool {
	return isSafeHeaderToken(s, maxRequestIDLen)
}

// maxIdempotencyKeyLen 是接受客户端 X-Idempotency-Key 的最大长度。幂等键是写入
// 去重的短标识（通常就是 UUID）：它会进入 runtime 的幂等表（512 条上限）作为
// map key，集群模式下还会随写请求进 raft 日志与快照复制到各副本。把它留给客户端
// 意味着对方可塞到 MaxHeaderBytes（默认 1MiB）那么长——几百条这样的请求即可撑出
// 数百 MiB 内存，集群里还会把超大键复制进日志/快照。与 X-Request-Id 同量级定长。
const maxIdempotencyKeyLen = 128

// isSafeHeaderToken 报告 s 是否是可安全采用的短标识（长度有界、仅可见安全字符）。
// 同时挡住换行/控制字符（响应头注入与日志伪造）与超长放大。空串返回 false。
func isSafeHeaderToken(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-', c == '_', c == '.', c == ':', c == '/', c == '=', c == '+', c == '@':
		default:
			return false
		}
	}
	return true
}

func requestID(r *http.Request) string {
	if v, ok := r.Context().Value(ctxKeyRequestID{}).(string); ok {
		return v
	}
	// 直接调用 guard（测试或未来的非 ServeHTTP 入口）时 ctx 里没有注入的 ID，
	// 退回客户端提供的那个；都没有就留空，不编一个假的。
	return r.Header.Get("X-Request-Id")
}

type statusWriter struct {
	http.ResponseWriter
	code *int
}

func (w *statusWriter) WriteHeader(code int) {
	if *w.code == 0 {
		*w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if *w.code == 0 {
		*w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap 暴露底层 ResponseWriter，供 http.ResponseController 找到真正的连接以
// 下发读/写截止时间（SSE 的写超时依赖它）。没有这个方法，ResponseController
// 会在 statusWriter 这层返回 ErrNotSupported。
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) status() int {
	if *w.code == 0 {
		return http.StatusOK
	}
	return *w.code
}

// handle 把 handler 适配为 http.HandlerFunc 并统一处理错误。
func (s *Server) handle(fn func(w http.ResponseWriter, r *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := fn(w, r); err != nil {
			s.fail(w, r, err)
		}
	}
}

type errorEnvelope struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	RequestID string         `json:"requestId,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

var (
	// 信封层的兜底错误。做成 Errf 的结果而不是 fail 里的字面量，是为了让它们
	// 与所有领域错误走同一条「模板 → 渲染」路径；否则这三条消息会成为 i18n
	// 覆盖率检查的盲区。
	errCanceled = Errf(499, "request.canceled", "request canceled")
	errTimeout  = Errf(http.StatusGatewayTimeout, "request.timeout", "request timed out")
	errInternal = Errf(http.StatusInternalServerError, "internal.error", "internal error")
)

// ErrArtifactUnavailable 标记「请求的诊断工件对应的子系统未启用」（如未配北向
// sink 时 outbox 工件、未配历史库时 history 工件）。运行时用 fmt.Errorf("%w", ...)
// 包裹它返回，端点据此回 404 而非把它当 500 内部错误——「子系统不存在」是调用方
// 可预期的状态，不是服务端故障。
//
// 导出它是因为 internal/runtime（Backend 实现方）需要引用它来标记这一类可预期
// 的缺失，而 httpapi 负责把它映射成 HTTP 语义。
var ErrArtifactUnavailable = Errf(http.StatusNotFound, "diagnostics.artifact_unavailable",
	"artifact unavailable: subsystem not enabled")

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var ae *APIError
	switch {
	case errors.As(err, &ae):
	case errors.Is(err, context.Canceled):
		ae = errCanceled
	case errors.Is(err, context.DeadlineExceeded):
		ae = errTimeout
	default:
		s.log.Error("http_error", "path", r.URL.Path, "error", err)
		ae = errInternal
	}
	format, args := ae.format, ae.args
	if format == "" {
		// 手工构造的 APIError（不经 Errf）没有模板：原文即消息。
		format = ae.Message
	}
	loc := negotiateLocale(r)
	// 告诉调用方这段文案是什么语言，也让中间缓存知道：同一个 URL 的响应会
	// 随 Accept-Language 变化，不能把中文错误缓存下来回给英文客户端。
	w.Header().Set("Content-Language", loc.Tag())
	w.Header().Add("Vary", "Accept-Language")
	writeJSON(w, ae.Status, errorEnvelope{Error: errorDetail{
		Code: ae.Code, Message: i18n.Translate(loc, format, args...), RequestID: requestID(r), Details: ae.Details,
	}})
}

// localeParam 是显式指定响应语言的查询参数名。
const localeParam = "lang"

// negotiateLocale 解析本次请求希望使用的错误消息语言。
//
// 顺序是「显式查询参数 > Accept-Language > 默认英语」，理由见 internal/i18n
// 的包注释：中文是「声明了才给」，默认保持英语以免升级改变既有客户端的字节。
func negotiateLocale(r *http.Request) i18n.Locale {
	if r == nil || r.URL == nil {
		return i18n.Default
	}
	return i18n.Negotiate(r.URL.Query().Get(localeParam), r.Header.Get("Accept-Language"))
}

// responseWriteTimeout 是非 SSE 响应单次写回的上限。管理 HTTP 刻意不设全局
// WriteTimeout（SSE 要能写数小时），普通请求/响应因此缺一道「整体写时限」：
// 客户端打开响应后停止读取、又不主动断开时，写会随内核发送缓冲区填满而阻塞，
// 处理协程与连接槽被无限期占住——慢速耗尽。给这次写设一个保守的截止时间，把
// 占用时长从「无限」压到「有界」。取值偏大，是给慢链路上合法的大响应下载
// （如 diagnostics bundle）留足时间，只有真正「卡住不动」的读者才会被切断。
// 做成变量便于测试注入更短的值。
var responseWriteTimeout = 60 * time.Second

// writeWithDeadline 在写回前设一个写截止时间，写不动的客户端会被断开而不是
// 无限占住连接槽；写完（无论成败）立即把截止清成零值，避免误伤同一条 keep-alive
// 连接上的后续请求（残留的过期截止会让下一次读/写立刻打回）。若底层不支持写
// 截止（如测试里的 ResponseRecorder）则忽略错误、退化为普通写，不影响正常功能。
func writeWithDeadline(w http.ResponseWriter, write func() error) error {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(responseWriteTimeout))
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	return write()
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = writeWithDeadline(w, func() error { return enc.Encode(v) })
}

func writeOK(w http.ResponseWriter, v any) { writeJSON(w, http.StatusOK, v) }

func (s *Server) body(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, s.opt.MaxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return Errf(http.StatusBadRequest, "request.bad_json", "invalid JSON body: %v", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// 系统端点
// ---------------------------------------------------------------------------

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) error {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "ts": s.opt.Now().UTC()})
	return nil
}

func (s *Server) readyz(w http.ResponseWriter, _ *http.Request) error {
	rd := s.be.Ready()
	code := http.StatusOK
	if !rd.Ready {
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, rd)
	return nil
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) error {
	writeOK(w, s.be.Health())
	return nil
}

// leader 返回本副本的集群角色视图。非 leader 的写请求会拿到 409 + leader
// 地址，客户端可据此重定向；这个端点让客户端在发起写之前就能先问路。
func (s *Server) leader(w http.ResponseWriter, _ *http.Request) error {
	writeOK(w, s.be.Leader())
	return nil
}

func (s *Server) version(w http.ResponseWriter, _ *http.Request) error {
	writeOK(w, s.be.Version())
	return nil
}

func (s *Server) metrics(w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = io.WriteString(w, s.be.Metrics())
	_, _ = fmt.Fprintf(w, "# HELP uic_sse_clients 当前 SSE 连接数\n# TYPE uic_sse_clients gauge\nuic_sse_clients %d\n", s.sseLive.Load())
	return nil
}

// ---------------------------------------------------------------------------
// 设备与点位
// ---------------------------------------------------------------------------

func (s *Server) devices(w http.ResponseWriter, r *http.Request) error {
	items := s.be.Devices(strings.TrimSpace(r.URL.Query().Get("q")))
	if items == nil {
		items = []DeviceView{}
	}
	writeOK(w, map[string]any{"items": items, "total": len(items)})
	return nil
}

func (s *Server) device(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("device")
	d, ok := s.be.Device(id)
	if !ok {
		return Errf(http.StatusNotFound, "device.not_found", "device %q not found", id)
	}
	writeOK(w, d)
	return nil
}

func (s *Server) devicePoints(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("device")
	if _, ok := s.be.Device(id); !ok {
		return Errf(http.StatusNotFound, "device.not_found", "device %q not found", id)
	}
	limit := intQuery(r, "limit", 1000)
	items := s.be.Points(PointFilter{Device: id, Q: r.URL.Query().Get("q"), Limit: limit})
	if items == nil {
		items = []model.Sample{}
	}
	writeOK(w, map[string]any{"items": items, "total": len(items)})
	return nil
}

func (s *Server) points(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	var quality []string
	for _, v := range q["quality"] {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				quality = append(quality, p)
			}
		}
	}
	limit := intQuery(r, "limit", 100)
	if limit > 1000 {
		limit = 1000
	}
	items := s.be.Points(PointFilter{
		Device: q.Get("device"), Q: q.Get("q"), Quality: quality, Limit: limit,
	})
	if items == nil {
		items = []model.Sample{}
	}
	writeOK(w, map[string]any{"items": items, "total": len(items)})
	return nil
}

func (s *Server) point(w http.ResponseWriter, r *http.Request) error {
	device, point := r.PathValue("device"), r.PathValue("point")
	smp, ok := s.be.Point(device, point)
	if !ok {
		return Errf(http.StatusNotFound, "point.not_found", "point %q not found on device %q", point, device)
	}
	writeOK(w, smp)
	return nil
}

type writeBody struct {
	Writes []WriteItem `json:"writes"`
}

func (s *Server) writeOne(w http.ResponseWriter, r *http.Request) error {
	device, point := r.PathValue("device"), r.PathValue("point")
	var item WriteItem
	if err := s.body(w, r, &item); err != nil {
		return err
	}
	if item.Point == "" {
		item.Point = point
	}
	if item.Point != point {
		return Errf(http.StatusBadRequest, "request.invalid", "body point %q does not match path %q", item.Point, point)
	}
	return s.doWrite(w, r, device, []WriteItem{item})
}

func (s *Server) writeBatch(w http.ResponseWriter, r *http.Request) error {
	device := r.PathValue("device")
	var body writeBody
	if err := s.body(w, r, &body); err != nil {
		return err
	}
	if len(body.Writes) == 0 {
		return Errf(http.StatusBadRequest, "request.invalid", "writes must not be empty")
	}
	if len(body.Writes) > 100 {
		return Errf(http.StatusBadRequest, "request.invalid", "at most 100 writes per request")
	}
	return s.doWrite(w, r, device, body.Writes)
}

func (s *Server) doWrite(w http.ResponseWriter, r *http.Request, device string, items []WriteItem) error {
	ctx := r.Context()
	if idem := r.Header.Get("X-Idempotency-Key"); idem != "" {
		// 幂等键会被当作 runtime 幂等表的 map key、并在集群模式下随写请求进
		// raft 日志/快照。与 X-Request-Id 不同，这里不静默丢弃：静默忽略会让客户端
		// 以为「已去重」而实际没有，重试语义被破坏。长度/字符不合规一律 400。
		if !isSafeHeaderToken(idem, maxIdempotencyKeyLen) {
			return Errf(http.StatusBadRequest, "request.invalid",
				"X-Idempotency-Key must be 1..%d characters of [A-Za-z0-9-_.:/=+@]", maxIdempotencyKeyLen)
		}
		ctx = context.WithValue(ctx, idemKey{}, idem)
	}
	results, err := s.be.Write(ctx, device, items)
	if err != nil {
		return err
	}
	writeOK(w, map[string]any{"results": results})
	return nil
}

type idemKey struct{}

// IdempotencyKey 从 context 中取幂等键（runtime 用于 5 分钟去重）。
func IdempotencyKey(ctx context.Context) string {
	if v, ok := ctx.Value(idemKey{}).(string); ok {
		return v
	}
	return ""
}

func intQuery(r *http.Request, key string, def int) int {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

// ---------------------------------------------------------------------------
// 报警
// ---------------------------------------------------------------------------

// alarmStates / alarmSeverities 是查询过滤的合法取值。
func parseAlarmFilter(r *http.Request) (alarm.Filter, error) {
	q := r.URL.Query()
	f := alarm.Filter{Q: strings.TrimSpace(q.Get("q")), Limit: intQuery(r, "limit", 0)}

	collect := func(key string) []string {
		var out []string
		for _, v := range q[key] {
			for _, part := range strings.Split(v, ",") {
				if part = strings.TrimSpace(part); part != "" {
					out = append(out, part)
				}
			}
		}
		return out
	}
	for _, v := range collect("state") {
		st := alarm.State(v)
		if !st.Valid() {
			return f, Errf(http.StatusBadRequest, "request.invalid",
				"unknown state %q (want normal|pending|active|acked|cleared)", v)
		}
		f.States = append(f.States, st)
	}
	for _, v := range collect("severity") {
		sv := alarm.Severity(v)
		if !sv.Valid() {
			return f, Errf(http.StatusBadRequest, "request.invalid",
				"unknown severity %q (want info|warning|critical)", v)
		}
		f.Severities = append(f.Severities, sv)
	}
	return f, nil
}

func (s *Server) alarmsList(w http.ResponseWriter, r *http.Request) error {
	f, err := parseAlarmFilter(r)
	if err != nil {
		return err
	}
	items := s.be.Alarms(f)
	if items == nil {
		items = []alarm.Status{}
	}
	writeOK(w, map[string]any{
		"items":  items,
		"total":  len(items),
		"counts": s.be.AlarmCounts(),
	})
	return nil
}

func (s *Server) alarmGet(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	st, ok := s.be.Alarm(id)
	if !ok {
		return Errf(http.StatusNotFound, "alarm.not_found", "alarm %q not found", id)
	}
	writeOK(w, st)
	return nil
}

type alarmAckBody struct {
	IDs []string `json:"ids"`
	All bool     `json:"all"`
	// By 是操作人标识。由调用方提供而不是从 Token 推导：Token 是共享的
	// 接入凭据，不等同于「谁按下了确认」。
	By string `json:"by,omitempty"`
}

func (s *Server) alarmsAck(w http.ResponseWriter, r *http.Request) error {
	var body alarmAckBody
	if err := s.body(w, r, &body); err != nil {
		return err
	}
	if body.All && len(body.IDs) > 0 {
		return Errf(http.StatusBadRequest, "request.invalid", "all and ids are mutually exclusive")
	}
	if !body.All && len(body.IDs) == 0 {
		return Errf(http.StatusBadRequest, "request.invalid", "ids must not be empty unless all is true")
	}
	// 单次确认的 ID 数上限：ids 里每个元素都会进 AckMany 的逐项校验，并最终被
	// strings.Join 成审计记录的 Target 字段。没有上限时，一个 4MB body（默认
	// MaxBodyBytes）就能塞进数万个 ID，既让单条请求做无界工作，又写出一条近 4MB
	// 的审计记录——配合保留策略可把真实记录挤出保留窗口（与 X-Request-Id 放大同类）。
	// 需要「全部确认」用 all=true，不必列举每个 ID。
	if len(body.IDs) > maxAckIDs {
		return Errf(http.StatusBadRequest, "request.invalid", "at most %d ids per request (use all=true to acknowledge everything)", maxAckIDs)
	}
	return s.doAck(w, r, body.IDs, body.All, body.By)
}

// maxAckIDs 是单次确认请求里 ids 数组的上限。取 1000：即便一次确认上千条报警
// 也已远超人工操作规模，既够批量处置、又把单请求工作量与审计记录大小钉住。
const maxAckIDs = 1000

func (s *Server) alarmAck(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	var body alarmAckBody
	// 单条确认允许空 body，但配了 body 时仍要严格解析。
	if r.ContentLength != 0 {
		if err := s.body(w, r, &body); err != nil {
			return err
		}
	}
	if body.All || len(body.IDs) > 0 {
		return Errf(http.StatusBadRequest, "request.invalid", "body ids/all are not allowed on a single-alarm ack")
	}
	return s.doAck(w, r, []string{id}, false, body.By)
}

func (s *Server) doAck(w http.ResponseWriter, r *http.Request, ids []string, all bool, by string) error {
	by = strings.TrimSpace(by)
	if len(by) > 64 {
		return Errf(http.StatusBadRequest, "request.invalid", "by must be <= 64 bytes")
	}
	out, err := s.be.AckAlarms(r.Context(), ids, all, by)
	if err != nil {
		return err
	}
	if out == nil {
		out = []alarm.Status{}
	}
	writeOK(w, map[string]any{"acknowledged": out, "total": len(out)})
	return nil
}

// alarmsStream 把报警状态迁移推给浏览器。
//
// 与 /api/v1/stream（点位的值）分开：消费方完全不同——点位流是趋势图和
// 实时值，报警流是弹窗与声音。合成一路会让前端在一堆采样里筛选报警。
func (s *Server) alarmsStream(w http.ResponseWriter, r *http.Request) error {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return Errf(http.StatusInternalServerError, "internal.sse_unsupported", "streaming not supported")
	}
	hb := s.heartbeat(r)
	ch, cancel := s.be.AlarmStream(256)
	defer cancel()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	s.sseLive.Add(1)
	defer s.sseLive.Add(-1)

	hello := map[string]any{
		"server": "uic", "apiVersion": 1,
		"heartbeatSeconds": int(hb / time.Second),
		"counts":           s.be.AlarmCounts(),
	}
	if err := sseFlushWrite(w, flusher, func() error { return writeSSE(w, "hello", "", hello) }); err != nil {
		return nil
	}

	tick := time.NewTicker(hb)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil
		case <-tick.C:
			if err := sseFlushWrite(w, flusher, func() error {
				return writeSSE(w, "heartbeat", "", map[string]any{"ts": s.opt.Now().UTC()})
			}); err != nil {
				return nil
			}
		case ev, ok := <-ch:
			if !ok {
				return nil
			}
			if err := sseFlushWrite(w, flusher, func() error {
				return writeSSE(w, string(ev.Type), ev.Status.ID, ev)
			}); err != nil {
				return nil
			}
		}
	}
}

// heartbeat 从查询串解析 SSE 心跳周期（1s ~ 5min，非法值回落默认）。
func (s *Server) heartbeat(r *http.Request) time.Duration {
	hb := s.opt.Heartbeat
	if v := r.URL.Query().Get("heartbeat"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= time.Second && d <= 5*time.Minute {
			hb = d
		}
	}
	return hb
}

// ---------------------------------------------------------------------------
// 配置
// ---------------------------------------------------------------------------

func (s *Server) configGet(w http.ResponseWriter, _ *http.Request) error {
	raw, err := s.be.Config()
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = writeWithDeadline(w, func() error { _, err := w.Write(raw); return err })
	return nil
}

// configDescribe 返回站点侧配置的只读描述：进程契约版本（apiVersion/schema/
// instanceId）+ 配置版本哈希 + 站点 + 影响面计数。
//
// 这是中心管理平面「配置下发」的站点侧前置：中心拉 describe 后，用
// configVersion 与本地目标配置哈希比对——相同则跳过该站点（零流量下发），
// 不同才拉取 /config 正文并走灰度。它只读、不触发任何重建，operator 即可查。
func (s *Server) configDescribe(w http.ResponseWriter, _ *http.Request) error {
	d := s.be.Describe()
	v := s.be.Version()
	writeOK(w, map[string]any{
		"configVersion": d.ConfigVersion,
		"site":          d.Site,
		"devices":       d.Devices,
		"points":        d.Points,
		"channels":      d.Channels,
		"apiVersion":    v.APIVer,
		"schemaVersion": v.Schema,
		"instanceId":    v.InstanceID,
	})
	return nil
}

func (s *Server) configValidate(w http.ResponseWriter, r *http.Request) error {
	raw, err := s.readConfig(w, r)
	if err != nil {
		return err
	}
	if err := s.be.ValidateConfig(raw); err != nil {
		return err
	}
	writeOK(w, map[string]any{"valid": true})
	return nil
}

func (s *Server) configApply(w http.ResponseWriter, r *http.Request) error {
	raw, err := s.readConfig(w, r)
	if err != nil {
		return err
	}
	res, err := s.be.ApplyConfig(r.Context(), raw, "api")
	if err != nil {
		return err
	}
	if len(res.Restarted) == 0 {
		res.Restarted = []string{}
	}
	writeOK(w, res)
	return nil
}

func (s *Server) readConfig(w http.ResponseWriter, r *http.Request) (json.RawMessage, error) {
	r.Body = http.MaxBytesReader(w, r.Body, s.opt.MaxBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, Errf(http.StatusBadRequest, "request.bad_json", "read body: %v", err)
	}
	if len(raw) == 0 {
		return nil, Errf(http.StatusBadRequest, "request.bad_json", "empty body")
	}
	return json.RawMessage(raw), nil
}

func (s *Server) configVersions(w http.ResponseWriter, _ *http.Request) error {
	items := s.be.ConfigVersions()
	if items == nil {
		items = []config.VersionInfo{}
	}
	writeOK(w, map[string]any{"items": items, "total": len(items)})
	return nil
}

func (s *Server) configVersion(w http.ResponseWriter, r *http.Request) error {
	raw, err := s.be.ConfigVersion(r.PathValue("id"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = writeWithDeadline(w, func() error { _, err := w.Write(raw); return err })
	return nil
}

func (s *Server) configDiff(w http.ResponseWriter, r *http.Request) error {
	d, err := s.be.ConfigDiff(r.URL.Query().Get("from"), r.URL.Query().Get("to"))
	if err != nil {
		return err
	}
	writeOK(w, d)
	return nil
}

func (s *Server) configRollback(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Version string `json:"version"`
	}
	if err := s.body(w, r, &body); err != nil {
		return err
	}
	if body.Version == "" {
		return Errf(http.StatusBadRequest, "request.invalid", "version is required")
	}
	res, err := s.be.Rollback(r.Context(), body.Version)
	if err != nil {
		return err
	}
	writeOK(w, res)
	return nil
}

// ---------------------------------------------------------------------------
// 灰度发布（staged rollout）
// ---------------------------------------------------------------------------

// configStagedStatus 返回当前灰度进度。无灰度时返回 active=false。
func (s *Server) configStagedStatus(w http.ResponseWriter, _ *http.Request) error {
	writeOK(w, s.be.StagedStatusOf())
	return nil
}

// configStagedBegin 开始一次灰度发布：请求体是完整的目标配置与推进策略。
//
// 目标配置放在 `config` 字段下，避免与 batchSize 等控制字段混在同一层导致
// 「配置里恰好有叫 batchSize 的键」时歧义。
//
//	{"batchSize": 10, "observe": "30s", "maxFailureRate": 0.2, "config": { ... }}
func (s *Server) configStagedBegin(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		BatchSize      int             `json:"batchSize"`
		Observe        model.Duration  `json:"observe"`
		MaxFailureRate float64         `json:"maxFailureRate"`
		Config         json.RawMessage `json:"config"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.opt.MaxBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&body); err != nil {
		return Errf(http.StatusBadRequest, "request.bad_json", "decode body: %v", err)
	}
	if len(body.Config) == 0 {
		return Errf(http.StatusBadRequest, "request.invalid", "config is required")
	}
	policy := StagedPolicy{
		BatchSize:      body.BatchSize,
		Observe:        body.Observe,
		MaxFailureRate: body.MaxFailureRate,
	}
	st, err := s.be.BeginStaged(r.Context(), body.Config, "api", policy)
	if err != nil {
		return err
	}
	writeOK(w, st)
	return nil
}

func (s *Server) configStagedAdvance(w http.ResponseWriter, r *http.Request) error {
	st, err := s.be.AdvanceStaged(r.Context(), "api")
	if err != nil {
		return err
	}
	writeOK(w, st)
	return nil
}

func (s *Server) configStagedAbort(w http.ResponseWriter, r *http.Request) error {
	res, err := s.be.AbortStaged(r.Context(), "api")
	if err != nil {
		return err
	}
	writeOK(w, res)
	return nil
}

// ---------------------------------------------------------------------------
// 命令与诊断
// ---------------------------------------------------------------------------

func (s *Server) command(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Action  string         `json:"action"`
		Params  map[string]any `json:"params"`
		Confirm bool           `json:"confirm"`
	}
	if err := s.body(w, r, &body); err != nil {
		return err
	}
	if body.Action == "" {
		return Errf(http.StatusBadRequest, "request.invalid", "action is required")
	}
	if body.Params == nil {
		body.Params = map[string]any{}
	}
	// 路由级权限只到 PermCommand；高危动作要在这里再判一次。判定表在
	// rbac.CommandPermission，与命令白名单放在同一个仓库里评审。
	if need := rbac.CommandPermission(body.Action); need != rbac.PermCommand {
		actor, _ := ActorFrom(r.Context())
		if !rbac.Can(actor.Role, need) {
			s.auditDenied(r, actor, "auth.forbidden", http.StatusForbidden,
				"action "+body.Action+" requires "+string(need), need)
			return Errf(http.StatusForbidden, "auth.forbidden",
				"role %q cannot run %q (requires %q)", actor.Role, body.Action, need)
		}
	}
	if body.Confirm {
		body.Params["_confirm"] = true
	}
	res, err := s.be.Command(r.Context(), body.Action, body.Params)
	if err != nil {
		return err
	}
	writeOK(w, map[string]any{"action": body.Action, "ok": true, "result": res})
	return nil
}

func (s *Server) logs(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	limit := intQuery(r, "limit", 200)
	if limit > 2000 {
		limit = 2000
	}
	items := s.be.Logs(q.Get("device"), q.Get("level"), limit)
	if items == nil {
		items = []obs.Entry{}
	}
	writeOK(w, map[string]any{"items": items, "total": len(items)})
	return nil
}

// ---------------------------------------------------------------------------
// 历史查询
// ---------------------------------------------------------------------------

// history 查询一段时间内的采样。
//
// 参数全部走 query string（幂等、可缓存、可直接贴进浏览器），因此这里对
// 每个参数的解析都必须严格：静默忽略一个拼错的 `stpe=1m` 会让调用方拿到
// 一堆原始点，然后以为是聚合坏了。
func (s *Server) history(w http.ResponseWriter, r *http.Request) error {
	q, err := parseHistoryQuery(r, s.opt.Now())
	if err != nil {
		return err
	}
	res, err := s.be.History(q)
	if err != nil {
		return err
	}
	writeOK(w, res)
	return nil
}

func parseHistoryQuery(r *http.Request, now time.Time) (history.Query, error) {
	v := r.URL.Query()
	var q history.Query
	q.Device = strings.TrimSpace(v.Get("device"))
	q.Point = strings.TrimSpace(v.Get("point"))
	if q.Device == "" || q.Point == "" {
		return q, Errf(http.StatusBadRequest, "request.invalid",
			"device and point are required (e.g. ?device=press-01&point=power)")
	}

	from, err := parseTimeParam(v.Get("from"), now)
	if err != nil {
		return q, Errf(http.StatusBadRequest, "history.invalid_range", "from: %v", err)
	}
	to, err := parseTimeParam(v.Get("to"), now)
	if err != nil {
		return q, Errf(http.StatusBadRequest, "history.invalid_range", "to: %v", err)
	}
	q.From, q.To = from, to

	if raw := strings.TrimSpace(v.Get("step")); raw != "" {
		d, derr := time.ParseDuration(raw)
		if derr != nil {
			return q, Errf(http.StatusBadRequest, "history.invalid_query",
				"step: %q is not a duration (try 10s, 1m, 1h)", raw)
		}
		if d <= 0 {
			return q, Errf(http.StatusBadRequest, "history.invalid_query", "step must be > 0")
		}
		q.Step = d
	}
	if raw := strings.TrimSpace(v.Get("agg")); raw != "" {
		q.Agg = history.Aggregation(raw)
		if !q.Agg.Valid() {
			return q, Errf(http.StatusBadRequest, "history.invalid_query",
				"agg: %q is not one of last|first|avg|min|max|count", raw)
		}
	}
	if raw := strings.TrimSpace(v.Get("limit")); raw != "" {
		n, cerr := strconv.Atoi(raw)
		if cerr != nil || n <= 0 {
			return q, Errf(http.StatusBadRequest, "request.invalid", "limit must be a positive integer")
		}
		q.Limit = n
	}
	return q, nil
}

// parseTimeParam 接受三种写法：
//
//	""             → 交给 store 用默认窗口
//	"now"          → 服务器当前时间
//	"-1h" / "+30m" → 相对服务器当前时间（运维最常用的写法）
//	RFC3339        → 绝对时刻
func parseTimeParam(raw string, now time.Time) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	switch raw {
	case "":
		return time.Time{}, nil
	case "now":
		return now, nil
	}
	if d, err := time.ParseDuration(raw); err == nil {
		return now.Add(d), nil
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("%q is not a duration (-1h) or an RFC3339 timestamp", raw)
}

func (s *Server) bundle(w http.ResponseWriter, r *http.Request) error {
	data, err := s.be.DiagnosticsBundle(r.Context())
	if err != nil {
		return err
	}
	name := "uic-diag-" + s.opt.Now().UTC().Format("20060102T150405Z") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_ = writeWithDeadline(w, func() error { _, err := w.Write(data); return err })
	return nil
}

// diagnosticsArtifactMime 是 per-artifact 端点的合法名称与 Content-Type 映射。
// 名称与 DiagnosticsBundle 内的 zip 条目（去掉路径前缀）一一对应。
var diagnosticsArtifactMime = map[string]string{
	"manifest":        "application/json",
	"config.redacted": "application/json",
	"metrics":         "text/plain; charset=utf-8",
	"logs":            "application/json",
	"health":          "application/json",
	"devices":         "application/json",
	"outbox":          "application/json",
	"history":         "application/json",
	"alarms":          "application/json",
}

// diagnosticsArtifact 返回单个诊断工件。与 bundle 同级权限（PermDiagnostics），
// 但粒度到单文件——调用方可按需拉取，不必下载整包。
func (s *Server) diagnosticsArtifact(w http.ResponseWriter, r *http.Request) error {
	artifact := r.PathValue("artifact")
	mime, ok := diagnosticsArtifactMime[artifact]
	if !ok {
		s.fail(w, r, Errf(http.StatusNotFound, "diagnostics.unknown_artifact",
			"unknown artifact %q; valid: %v", artifact, sortedArtifactNames()))
		return nil
	}
	data, err := s.be.DiagnosticsArtifact(r.Context(), artifact)
	if err != nil {
		return err
	}
	filename := "uic-diag-" + artifact
	if artifact == "config.redacted" {
		filename += ".json"
	} else if artifact == "metrics" {
		filename += ".txt"
	} else {
		filename += ".json"
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Disposition", `attachment; filename="uic-diag-`+artifact+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_ = writeWithDeadline(w, func() error { _, err := w.Write(data); return err })
	return nil
}

func sortedArtifactNames() []string {
	names := make([]string, 0, len(diagnosticsArtifactMime))
	for n := range diagnosticsArtifactMime {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// probe 对配置内网络端点做连通性探测，回答「为什么连不上」的第一个分叉：
// TCP 连不上 → 路由/端口/防火墙；TCP 连得上但驱动读不到 → 协议参数或设备应用层。
//
// 参数：
//   - channel：可选，可重复（?channel=a&channel=b）或逗号分隔（?channel=a,b）。
//     指定时只探测它们，任一 id 不存在返回 400 probe.unknown_channel。
//   - device：可选，同 channel 的多值/逗号写法。把设备映射到其所在通道后探测
//     （同一条线上的多台设备只探一次）。这是运维的直觉入口：「这台设备为什么
//     连不上」——网络可达性属于通道，不属于单个设备。
//   - channel 与 device 都省略时探测配置里全部通道。
//   - timeout：可选，单端点超时，默认 3s，限定 [100ms,10s]；越界夹取而非报错，
//     因为探测是诊断动作，夹取比让调用方反复试错更友好。
//
// 安全：只探测配置里已声明的通道，不接受任意主机 → 无 SSRF 面。RBAC 与诊断
// 包同级（PermDiagnostics）。探测会短暂地多开 TCP 连接（连上立即关闭），等价
// 于运维手动 telnet，风险有界且由人主动触发。
func (s *Server) probe(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	report, err := s.be.Probe(r.Context(), ProbeQuery{
		Channels: parseProbeIDs(q["channel"]),
		Devices:  parseProbeIDs(q["device"]),
		Timeout:  parseProbeTimeout(q.Get("timeout")),
	})
	if err != nil {
		return err
	}
	writeOK(w, report)
	return nil
}

// parseProbeIDs 把重复参数与逗号分隔值合并、去空、去重、保持出现顺序。
// 返回空切片表示「未指定」——由调用方解释成「探测全部」。
func parseProbeIDs(raw []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, v := range raw {
		for _, id := range strings.Split(v, ",") {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// parseProbeTimeout 解析单端点超时。默认 3s，夹取到 [100ms,10s]：探测是诊断动
// 作，越界夹取比报错更友好，也让「写一个超大值想一次等到底」不会拖垮请求处理。
func parseProbeTimeout(raw string) time.Duration {
	if raw == "" {
		return 3 * time.Second
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 3 * time.Second
	}
	switch {
	case d < 100*time.Millisecond:
		return 100 * time.Millisecond
	case d > 10*time.Second:
		return 10 * time.Second
	}
	return d
}

// ---------------------------------------------------------------------------
// SSE
// ---------------------------------------------------------------------------

func (s *Server) stream(w http.ResponseWriter, r *http.Request) error {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return Errf(http.StatusInternalServerError, "internal.sse_unsupported", "streaming not supported")
	}
	q := r.URL.Query()
	pat, err := parsePatterns(q.Get("points"))
	if err != nil {
		return err
	}
	quality := parseSet(q.Get("quality"))
	hb := s.opt.Heartbeat
	if v := q.Get("heartbeat"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= time.Second && d <= 5*time.Minute {
			hb = d
		}
	}

	filter := func(sm model.Sample) bool {
		if !pat.match(sm.DeviceID, sm.PointID) {
			return false
		}
		if len(quality) > 0 && !quality[string(sm.Quality)] {
			return false
		}
		return true
	}
	ch, cancel := s.be.Stream(filter, 512)
	defer cancel()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	s.sseLive.Add(1)
	defer s.sseLive.Add(-1)

	hello := map[string]any{
		"server": "uic", "apiVersion": 1,
		"heartbeatSeconds": int(hb / time.Second),
		"points":           pat.String(),
	}
	if err := sseFlushWrite(w, flusher, func() error { return writeSSE(w, "hello", "", hello) }); err != nil {
		return nil
	}

	tick := time.NewTicker(hb)
	defer tick.Stop()

	for {
		select {
		case <-r.Context().Done():
			return nil
		case <-tick.C:
			if err := sseFlushWrite(w, flusher, func() error {
				return writeSSE(w, "heartbeat", "", map[string]any{"ts": s.opt.Now().UTC()})
			}); err != nil {
				return nil
			}
		case ev, ok := <-ch:
			if !ok {
				return nil
			}
			if err := sseFlushWrite(w, flusher, func() error { return writeEvent(w, ev) }); err != nil {
				return nil
			}
		}
	}
}

func writeEvent(w io.Writer, ev cache.Event) error {
	sm := ev.Sample
	id := fmt.Sprintf("%s:%s:%d", sm.DeviceID, sm.PointID, sm.Seq)
	switch ev.Type {
	case cache.EventQuality:
		return writeSSE(w, "quality", id, map[string]any{
			"device": sm.DeviceID, "point": sm.PointID,
			"from": ev.From, "to": ev.To, "at": sm.CollectedAt,
		})
	default:
		return writeSSE(w, "sample", id, sm)
	}
}

func writeSSE(w io.Writer, event, id string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var b strings.Builder
	if event != "" {
		b.WriteString("event: ")
		b.WriteString(event)
		b.WriteByte('\n')
	}
	if id != "" {
		b.WriteString("id: ")
		b.WriteString(id)
		b.WriteByte('\n')
	}
	b.WriteString("data: ")
	b.Write(data)
	b.WriteString("\n\n")
	_, err = io.WriteString(w, b.String())
	return err
}

// sseWriteTimeout 是单次 SSE 写入（含 flush）的上限。客户端打开 SSE 后停止
// 读取、又不主动断开时，服务端写会随内核发送缓冲区填满而阻塞；因为管理 HTTP
// 刻意不设全局 WriteTimeout（SSE 要能写数小时），没有这个每写截止时间，这条
// 连接的处理协程就会被一个「不读的客户端」永久占住（MaxClients 条即可慢速
// 耗尽）。设成可变变量便于测试注入更短的值。
var sseWriteTimeout = 10 * time.Second

// sseFlushWrite 用带写截止时间的方式执行一次 SSE 写入并 flush。写错误（含写
// 超时）原样返回，调用方据此结束该连接。SetWriteDeadline 经 ResponseController
// 下发到底层连接；若这一层不支持（返回错误）则忽略，退回到「无写截止」的旧
// 行为——不会因为拿不到截止时间而使正常 SSE 失败。
func sseFlushWrite(w http.ResponseWriter, flusher http.Flusher, write func() error) error {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	if err := write(); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

type patterns struct {
	list [][2]string // [device, point]
	all  bool
}

// maxStreamPatterns 是单条 SSE 订阅允许的最大 points 模式数。
//
// p.list 的每个元素都会在 filter 里被 pat.match 逐条匹配，而 filter 对 cache.Set
// 发布的每个采样都会调用一次——cache.Set 在采集主链路上。一个带超大 points 列表的
// SSE 连接（PermRead 即可）会让每条样本都做 O(N) 匹配，拖慢写入路径。实时订阅点位数
// 实际很小（或用通配符一条覆盖），256 已远超实际需要——把单连接最坏匹配量钉住。
const maxStreamPatterns = 256

func parsePatterns(s string) (patterns, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return patterns{all: true}, nil
	}
	var p patterns
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		// 模式数量封顶：p.list 每个元素都会在 filter 里被 pat.match 逐条匹配，
		// 而 filter 对 cache.Set 发布的每个采样都会调用一次（采集热路径）。一个带
		// 超大 points 列表的 SSE 连接（PermRead 即可）会让每条样本都做 O(N) 匹配，
		// 拖慢采集主链路。实时订阅点位数实际很小（或用通配符一条覆盖），256 已远超
		// 实际需要——把单连接最坏匹配量钉住（资源滥用面）。
		if len(p.list) >= maxStreamPatterns {
			return p, Errf(http.StatusBadRequest, "request.invalid",
				"too many points patterns (at most %d)", maxStreamPatterns)
		}
		i := strings.Index(part, "/")
		if i <= 0 || i == len(part)-1 {
			return p, Errf(http.StatusBadRequest, "request.invalid", "invalid points pattern %q (want device/point)", part)
		}
		dev, pt := part[:i], part[i+1:]
		if strings.Contains(dev, "*") && dev != "*" {
			return p, Errf(http.StatusBadRequest, "request.invalid", "invalid device wildcard %q", dev)
		}
		if strings.Contains(pt, "*") && pt != "*" {
			return p, Errf(http.StatusBadRequest, "request.invalid", "invalid point wildcard %q", pt)
		}
		p.list = append(p.list, [2]string{dev, pt})
	}
	if len(p.list) == 0 {
		p.all = true
	}
	return p, nil
}

// String 返回可读的通配列表，用于 hello 事件回显。
func (p patterns) String() []string {
	out := make([]string, 0, len(p.list))
	for _, x := range p.list {
		out = append(out, x[0]+"/"+x[1])
	}
	return out
}

func (p patterns) match(device, point string) bool {
	if p.all {
		return true
	}
	for _, x := range p.list {
		if (x[0] == "*" || x[0] == device) && (x[1] == "*" || x[1] == point) {
			return true
		}
	}
	return false
}

func parseSet(s string) map[string]bool {
	if s == "" {
		return nil
	}
	out := map[string]bool{}
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out[v] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ---------------------------------------------------------------------------
// 审计查询
// ---------------------------------------------------------------------------

func (s *Server) auditList(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	f := audit.Filter{
		User:   q.Get("user"),
		Role:   q.Get("role"),
		Action: q.Get("action"),
		Result: q.Get("result"),
		Q:      q.Get("q"),
	}
	if v := q.Get("from"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return Errf(http.StatusBadRequest, "request.invalid", "from must be RFC3339: %v", err)
		}
		f.From = t
	}
	if v := q.Get("to"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return Errf(http.StatusBadRequest, "request.invalid", "to must be RFC3339: %v", err)
		}
		f.To = t
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return Errf(http.StatusBadRequest, "request.invalid", "limit must be a non-negative integer")
		}
		f.Limit = n
	}
	f.Cursor = q.Get("cursor")
	res, err := s.be.AuditQuery(f)
	var ae *APIError
	if errors.As(err, &ae) {
		return err
	}
	if err != nil {
		return Errf(http.StatusInternalServerError, "audit.query_failed", "%v", err)
	}
	// 时间统一 UTC 输出（docs/03-product/05-northbound-api-spec.md §2.1）。
	items := make([]map[string]any, 0, len(res.Items))
	for _, rec := range res.Items {
		items = append(items, auditView(rec))
	}
	next := res.NextCursor
	if next == "" {
		next = ""
	}
	writeOK(w, map[string]any{
		"items": items, "nextCursor": next,
		"total": res.Total, "scanned": res.Scanned,
	})
	return nil
}

func auditView(rec audit.Record) map[string]any {
	v := map[string]any{
		"seq":    rec.Seq,
		"time":   rec.Time.UTC().Format(time.RFC3339Nano),
		"user":   rec.User,
		"role":   rec.Role,
		"action": rec.Action,
		"result": rec.Result,
	}
	if rec.Target != "" {
		v["target"] = rec.Target
	}
	if rec.Code != "" {
		v["code"] = rec.Code
	}
	if rec.Message != "" {
		v["message"] = rec.Message
	}
	if rec.Remote != "" {
		v["remote"] = rec.Remote
	}
	if rec.RequestID != "" {
		v["requestId"] = rec.RequestID
	}
	if len(rec.Detail) > 0 {
		keys := make([]string, 0, len(rec.Detail))
		for k := range rec.Detail {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		detail := make(map[string]string, len(keys))
		for _, k := range keys {
			detail[k] = rec.Detail[k]
		}
		v["detail"] = detail
	}
	return v
}

func (s *Server) auditVerify(w http.ResponseWriter, _ *http.Request) error {
	res, err := s.be.AuditVerify()
	var ae *APIError
	if errors.As(err, &ae) {
		return err
	}
	if err != nil {
		return Errf(http.StatusInternalServerError, "audit.verify_failed", "%v", err)
	}
	status := "ok"
	if !res.OK {
		status = "broken"
	}
	writeOK(w, map[string]any{
		"status": status, "checked": res.Checked,
		"keyed": res.Keyed, "unkeyed": res.Unkeyed,
		"brokenAt": res.BrokenAt, "reason": res.Reason,
	})
	return nil
}

func (s *Server) auditStats(w http.ResponseWriter, _ *http.Request) error {
	st, enabled := s.be.AuditStats()
	if !enabled {
		writeOK(w, map[string]any{"enabled": false})
		return nil
	}
	state := s.be.AuditState()
	writeOK(w, map[string]any{
		"enabled":     true,
		"required":    state.Required,
		"blocked":     state.Blocked,
		"records":     st.Records,
		"bytes":       st.Bytes,
		"maxBytes":    st.MaxBytes,
		"segments":    st.Segments,
		"oldest":      st.Oldest.UTC().Format(time.RFC3339),
		"newest":      st.Newest.UTC().Format(time.RFC3339),
		"appended":    st.Appended,
		"evicted":     st.Evicted,
		"writeErrors": st.WriteErrors,
		"lastSeq":     st.LastSeq,
	})
	return nil
}
