// Package config 负责配置的加载、校验、规范化、版本化与回滚。
//
// 核心约定（与 docs/03-product/03-domain-model.md §10 一致）：
//
//	配置即制品：每次应用都产生一个内容哈希版本与一份快照；
//	写入原子：临时文件 + fsync + rename，掉电不产生半个文件；
//	失败可退：应用前备份当前版本，失败自动恢复；回滚本身也产生新版本；
//	校验前置：非法配置在加载/应用时被拒绝，绝不进入运行时。
package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"uic/internal/alarm"
	"uic/internal/audit"
	"uic/internal/auth"
	"uic/internal/calc"
	"uic/internal/config/envelope"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/mqtt"
	"uic/internal/rbac"
	isecret "uic/internal/secret"
	"uic/internal/tlscert"
)

// SchemaVersion 是当前支持的配置格式版本。
const SchemaVersion = 1

// ErrVersionNotFound 表示请求的版本号在快照目录中不存在。
// 上层据此返回 404 而不是 422：这是「调用方给错了版本号」，不是配置本身有问题。
var ErrVersionNotFound = errors.New("config: version not found")

// Server 是进程级配置。
type Server struct {
	Listen   string `json:"listen,omitempty"`
	Token    string `json:"token,omitempty"`
	BasePath string `json:"basePath,omitempty"`
	TLS      TLS    `json:"tls,omitempty"`
	// Users 是多身份凭据表。存在时 server.token 仍被接受（映射为名为
	// "api" 的 admin 凭据），这样老配置升级后不会突然变成「无凭据」。
	Users []User `json:"users,omitempty"`
	// Auth 是北向认证策略（R-3：登录失败锁定 + 会话闲置超时）。未配置时
	// 使用等保基线默认值（5 次失败锁定 15 分钟 / 全局熔断 20 次/5 分钟 /
	// 闲置超时 30 分钟）并启用策略。
	Auth *AuthPolicy `json:"auth,omitempty"`
	// MaxConnections 是并发连接的硬上限。== 0 用默认 1024；取值 1..16384。
	//
	// 为什么要有上限：net/http 每接受一条连接就在一个 goroutine 上跑，没有上限
	// 时任何人都能开成千上万条 TCP 连接，把 goroutine/内存吃光——对能连上
	// 管理端口的人就是远程 DoS。ReadHeaderTimeout/IdleTimeout 挡的是「慢」和
	// 「挂死」，挡不住「数量」。超限的新连接在 StateNew 即被关闭（不影响已建
	// 连、也不影响正常突发）。
	MaxConnections int `json:"maxConnections,omitempty"`
}

// EffectiveMaxConnections 返回生效的并发连接上限（默认 1024，范围 1..16384）。
func (s Server) EffectiveMaxConnections() int {
	if s.MaxConnections <= 0 {
		return 1024
	}
	if s.MaxConnections > 16384 {
		return 16384
	}
	return s.MaxConnections
}

// User 是一条北向凭据。
//
// Token 与 TokenSha256 二选一：
//   - Token 是明文，便于联调时「从配置里读回自己的口令」；
//   - TokenSha256 是它的 SHA-256 十六进制，生产环境应该用这个——配置文件
//     会被备份、贴进工单、进 git，明文 Token 一旦这样流转就等于泄露。
//
// 两者都支持而不是只留哈希，是因为现场最常见的事故是「Token 只在部署时
// 出现过一次，然后丢了」。`uic token` 一次生成两者，写哪份由部署方决定。
type User struct {
	Name          string `json:"name"`
	Role          string `json:"role"`
	Token         string `json:"token,omitempty"`
	TokenSha256   string `json:"tokenSha256,omitempty"`
	TokenIssuedAt string `json:"tokenIssuedAt,omitempty"`
}

// AuthPolicy 是北向认证策略的配置（R-3 等保身份鉴别 b：登录失败限制、
// 会话超时自动退出）。零值字段使用等保基线默认值，见 auth.NewPolicy。
//
// 字段与 internal/auth.AuthPolicy 一一对应（这里是 JSON 形态，auth 包里是
// time.Duration 形态——序列化需要字符串/整数形式，运行时需要时长）。
type AuthPolicy struct {
	// TrustedProxies 是可信代理 IP/CIDR 列表（如 ["10.0.0.0/8"]）。仅当请求
	// 直接来自这些地址时，才信任 X-Forwarded-For 里的真实客户端 IP；其余请求
	// 一律用 RemoteAddr。反代部署时必须配置，否则锁定按反代 IP 计数（一次
	// 失败全体用户被锁）。
	TrustedProxies []string `json:"trustedProxies,omitempty"`
	// MaxAuthFailures 是单个 IP 连续认证失败多少次后锁定。默认 5。
	MaxAuthFailures int `json:"maxAuthFailures,omitempty"`
	// LockoutDuration 是单 IP 锁定时长，如 "15m"。默认 15 分钟。
	LockoutDuration string `json:"lockoutDuration,omitempty"`
	// GlobalMaxFailures 是全局窗口内失败多少次触发全局熔断（防分布式绕过
	// 单 IP 限制）。默认 20。
	GlobalMaxFailures int `json:"globalMaxFailures,omitempty"`
	// GlobalFailureWindow 是全局熔断的计数窗口，如 "5m"。默认 5 分钟。
	GlobalFailureWindow string `json:"globalFailureWindow,omitempty"`
	// GlobalLockoutDuration 是全局熔断持续时长，如 "15m"。默认 15 分钟。
	GlobalLockoutDuration string `json:"globalLockoutDuration,omitempty"`
	// IdleTimeout 是会话闲置超时，如 "30m"。默认 30 分钟。
	IdleTimeout string `json:"idleTimeout,omitempty"`
	TokenMaxAge string `json:"tokenMaxAge,omitempty"`
}

// TLS 是 API 的 TLS 配置。默认关闭；生产要求开启。
type TLS struct {
	Enabled  bool   `json:"enabled"`
	CertFile string `json:"certFile,omitempty"`
	KeyFile  string `json:"keyFile,omitempty"`
	Auto     bool   `json:"auto,omitempty"` // 自动生成自签证书
}

// Northbound 是北向通道配置。
type Northbound struct {
	MQTT    MQTT    `json:"mqtt,omitempty"`
	OPCUA   OPCUA   `json:"opcua,omitempty"`
	Webhook Webhook `json:"webhook,omitempty"`

	// ContractVersion 选择北向数据契约：0（未配置，按 1）/ 1 为现状（只发 v1），
	// 2 为双发过渡（同一份采集数据同时以 v1 与新契约 v2 输出）。它是运行期
	// 可热切的——改这个值不需要重启采集。契约的字节形态与 v2 lane 命名规则
	// 集中在 internal/northbound/contract。
	ContractVersion int `json:"contractVersion,omitempty"`
}

// EffectiveContractVersion 返回生效的契约版本（缺省视为 1）。
//
// 刻意不复用 Normalize 去把字段写成 1：ContractVersion 是 omitempty 的，
// 若 Normalize 无条件把 0 写成 1，会让所有存量配置的规范化内容哈希凭空
// 漂移（Canonical 是整个 File 进哈希）。这里只在读取时把「未配置（<=0）」
// 解释为 1，字段本身保持 0，存量配置的哈希不受影响。
func (n Northbound) EffectiveContractVersion() int {
	if n.ContractVersion < 1 {
		return 1
	}
	return n.ContractVersion
}

// MQTT 北向的载荷格式。
const (
	// MQTTFormatJSON 是平台自有契约：一条消息一个采样，主题由模板渲染。
	// 默认值，也是与 REST/SSE 同构的那一种。
	MQTTFormatJSON = "json"
	// MQTTFormatSparkplugB 走 Sparkplug B 的生命周期与 Protobuf 载荷。
	// 主题由组/节点/设备名拼出来，不再使用 topic 模板。
	MQTTFormatSparkplugB = "sparkplug-b"
)

// MQTT 是北向上报的 MQTT 参数。
type MQTT struct {
	Enabled  bool   `json:"enabled"`
	Broker   string `json:"broker,omitempty"`
	ClientID string `json:"clientId,omitempty"`
	Topic    string `json:"topic,omitempty"`

	// TopicV2 是双发过渡期（northbound.contractVersion=2）v2 lane 使用的主题
	// 模板，仅 json 格式生效。缺省（空）在 Normalize 里派生为 Topic + "/v2"，
	// 让两条 lane 天然落到不同主题；显式配置则必须自带 {device}/{point}。
	// 用 omitempty 且只在 cv==2 时填充，避免 cv==1 的存量配置哈希漂移。
	TopicV2 string `json:"topicV2,omitempty"`

	// Format 决定载荷与主题的生成方式：json（默认）或 sparkplug-b。
	// 两者共用 Broker 连接、凭据与 Outbox，但生命周期完全不同——所以
	// 它是显式的二选一，而不是「自动识别」。
	Format string `json:"format,omitempty"`
	// GroupID / NodeID 只在 sparkplug-b 下生效。Group 是现场的命名空间
	// （通常就是站点），Node 是这台网关。缺省分别为 site 与 uic-<site>。
	GroupID string `json:"groupId,omitempty"`
	NodeID  string `json:"nodeId,omitempty"`

	// QoS 用指针表达三态：缺省（nil）取默认 1，显式 0 表示 QoS0。
	// 用 int 无法区分「没写」和「写了 0」，而两者的投递语义差别很大：
	// QoS0 是 at-most-once，QoS1 是 at-least-once。
	QoS *int `json:"qos,omitempty"`

	Retain   bool   `json:"retain,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`

	// TLS 在 tcp 连接上启用 TLS（与南向 channel 的 transport.tls 同一语义）。
	// 默认 false 保持与存量配置兼容；显式 true 时证书校验 fail-closed，
	// 绝不回退明文。
	TLS bool `json:"tls,omitempty"`
	// TLSCA 是追加信任的 PEM 文件路径（自签/私有 CA 用）；空表示系统根。
	TLSCA string `json:"tlsCA,omitempty"`
	// TLSCert/TLSKey 是双向 TLS 的客户端证书与私钥，必须成对配置。
	TLSCert string `json:"tlsCert,omitempty"`
	TLSKey  string `json:"tlsKey,omitempty"`
	// TLSServerName 覆盖证书校验使用的主机名；Broker 地址是 IP 而证书只签
	// 了 DNS 名时必填，空表示按地址里的主机名校验。
	TLSServerName string `json:"tlsServerName,omitempty"`
}

// EffectiveQoS 返回生效的 QoS（默认 1）。
func (m MQTT) EffectiveQoS() int {
	if m.QoS == nil {
		return 1
	}
	return *m.QoS
}

// OPCUA 是 OPC UA 服务端参数。
type OPCUA struct {
	Enabled   bool   `json:"enabled"`
	Listen    string `json:"listen,omitempty"`
	Policy    string `json:"policy,omitempty"`
	AllowAnon bool   `json:"allowAnonymous,omitempty"`
	// MaxClients 是同时保持的客户端连接上限。== 0 用默认 128；取值 1..1024。
	//
	// 为什么要有上限：acceptLoop 每条连接起一个协程解析不可信字节，没有上限时
	// 任何人都能开成千上万条 TCP 连接，把 goroutine/内存吃光——对能连上 4840
	// 端口的人来说就是远程 DoS。超限的连接**立刻关闭**而不是排队（SCADA 客户端
	// 会重连；排队只会把「过载」伪装成「网络慢」）。
	MaxClients int `json:"maxClients,omitempty"`
}

// EffectiveMaxClients 返回生效的并发连接上限（默认 128，范围 1..1024）。
func (o OPCUA) EffectiveMaxClients() int {
	if o.MaxClients <= 0 {
		return 128
	}
	if o.MaxClients > 1024 {
		return 1024
	}
	return o.MaxClients
}

// Webhook 是一个最小的 HTTP 上报通道，用于演示与轻量集成。
type Webhook struct {
	Enabled bool              `json:"enabled"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Timeout model.Duration    `json:"timeout,omitempty"`
	Batch   int               `json:"batch,omitempty"`
}

// Storage 是数据目录与队列上限。
type Storage struct {
	Dir              string         `json:"dir,omitempty"`
	OutboxMaxBytes   int64          `json:"outboxMaxBytes,omitempty"`
	OutboxMaxRecords int64          `json:"outboxMaxRecords,omitempty"`
	OutboxTTL        model.Duration `json:"outboxTtl,omitempty"`
	// Journal 开启本地 NDJSON 归档 sink：每条变化事件追加到
	// <dir>/journal.ndjson。它既是断网期间的兜底留痕，也让 Outbox 在
	// 没有 MQTT/Webhook 的开发环境里可被观察与验证。
	Journal bool `json:"journal,omitempty"`
	// History 是本地历史采样日志（有界、按段淘汰）。它独立于 Journal：
	// Journal 记的是「每一次变化事件」，用于排障；History 记的是「按采样
	// 策略抽取的时间序列」，用于查历史曲线。两者写同一个目录会让保留
	// 策略互相干扰，所以 History 有自己的一套字节上限与保留期。
	History History `json:"history,omitempty"`
	// Audit 是审计日志（有界、按段淘汰、哈希链）。默认开启：一个「审计
	// 可以关掉」的部署，在出事那天一定会发现它一直是关的。
	Audit Audit `json:"audit,omitempty"`
}

// Audit 是审计日志的保留策略。
type Audit struct {
	// Enabled 用指针以区分「没配」与「显式关闭」。没配 = 开启。
	Enabled      *bool          `json:"enabled,omitempty"`
	Dir          string         `json:"dir,omitempty"`
	MaxBytes     int64          `json:"maxBytes,omitempty"`
	MaxAge       model.Duration `json:"maxAge,omitempty"`
	SegmentBytes int64          `json:"segmentBytes,omitempty"`
	// Required 让「审计写不进去」变成 fail-closed：为 true 时，北向 API 在
	// 审计已知不可用期间拒绝一切变更类请求（503 audit.unavailable），而不是
	// 继续执行「不会留痕」的写操作。
	//
	// 默认 false（可用性优先）：审计是业务发生之后的证据，默认不因证据链
	// 断裂而停采集/停写点位。是否「无痕就不写」是部署方的合规取舍，必须由
	// 配置显式声明，不能替用户默认选。Required 要求审计本身开启——拒绝写入
	// 却不写审计，只会把服务变成一台什么都不做的机器。
	Required bool `json:"required,omitempty"`
	// Forward 是集中审计外发（推到站外 HTTPS 收集端）。
	Forward AuditForward `json:"forward,omitempty"`
}

// AuditForward 把本地审计记录按 Seq 游标推到 HTTPS 收集端（SIEM/日志平台）。
//
// 这是「集中审计」的软件侧通道：本地哈希链证明「没被改」，外发解决「机器
// 没了审计还在」。语义是 at-least-once（POST 成功后才推进游标），收集端应
// 按记录里的 seq 去重。HMAC 密钥不经配置下发：由环境变量
// UIC_AUDIT_FORWARD_SECRET 注入，避免密钥随配置快照/备份扩散。
type AuditForward struct {
	Enabled bool `json:"enabled,omitempty"`
	// URL 必须是 https；http 在配置期就被拒绝。
	URL string `json:"url,omitempty"`
	// Interval 是补发周期（默认 15s）。
	Interval model.Duration `json:"interval,omitempty"`
	// Batch 是单次 POST 的最大记录条数（默认 200，上限 1000）。
	Batch int `json:"batch,omitempty"`
	// Timeout 是单次 POST 的上限（默认 10s）。
	Timeout model.Duration `json:"timeout,omitempty"`
}

// History 是历史采样日志的策略。
//
// 采样是「事件驱动 + 心跳补点」：值变了（超过死区）就记一条，没变也至少
// 每 heartbeat 记一条。只靠事件会让一条稳定运行的产线在图上变成一条稀疏的
// 虚线；只靠定时轮询又会把「值没变」写成海量重复点。
type History struct {
	Enabled bool `json:"enabled,omitempty"`
	// Dir 默认 <storage.dir>/history。
	Dir string `json:"dir,omitempty"`
	// MaxBytes 是整个历史目录的字节上限（默认 256MB）。超过后按段淘汰
	// 最旧的数据：历史是有界缓存，不是无限账本。
	MaxBytes int64 `json:"maxBytes,omitempty"`
	// MaxAge 是保留期（默认 7 天）。
	MaxAge model.Duration `json:"maxAge,omitempty"`
	// SegmentBytes 是单段大小（默认 16MB）。查询按段并行/顺序扫描，
	// 段太大则淘汰粒度粗，段太小则查询要打开很多文件。
	SegmentBytes int64 `json:"segmentBytes,omitempty"`
	// MinInterval 是同一测点两次落盘的最小间隔（默认 1s）。它是对
	// 「高频抖动」的最后一道闸门：即使设备每 50ms 采一次，也不会写爆磁盘。
	MinInterval model.Duration `json:"minInterval,omitempty"`
	// Heartbeat 是「值没变也补一个点」的周期。未设置时默认 5m；显式写
	// "0s" 表示不补点（趋势图只显示真实变化，长时间稳定时是一段空白）。
	// 用指针是为了把「没配」与「配成 0」区分开——两者语义相反。
	Heartbeat *model.Duration `json:"heartbeat,omitempty"`
	// Deadband 是数值死区（默认 0）：变化小于它不落盘。0 表示任何变化
	// 都记录（因为缓存事件本身就只在变化时触发，重复值不会到这里）。
	Deadband float64 `json:"deadband,omitempty"`
}

// Logging 是日志配置。
type Logging struct {
	Level  string `json:"level,omitempty"`
	Format string `json:"format,omitempty"`
	File   string `json:"file,omitempty"`
}

// Cluster 是跨实例协调（raft）配置。
//
// 默认关闭：单实例部署行为与引入 raft 之前完全一致（无 raft、无额外监听、
// 无额外磁盘）。开启后本进程以 raft 集群成员身份运行：唯一 leader 采集与
// 接受写，其余副本复制控制面状态机（配置/写记录/命令记录/报警确认）。
//
// Peers 描述的是**期望的集群成员表**（含本节点），供两件事使用：
//   - 单节点/多节点判定（空或只含自身 = 单节点，Bootstrap 由 runtime 置 true）；
//   - leader 对账：leader 启动后把表里尚未加入的节点经 raft 原生 AddServer
//     加入。Bootstrap 只写「自身」一条初始配置，绝不在引导时把未启动的节点
//     写进投票集——否则种子节点会因凑不齐多数派而永远选不出 leader。
type Cluster struct {
	Enabled bool `json:"enabled"`
	// NodeID 是本节点在集群里的身份。空时复用 instanceid 的持久值；多节点
	// 部署必须显式填写，否则各节点无法从 Peers 里认出「自己」。
	NodeID string `json:"nodeId,omitempty"`
	// DataDir 是 raft 日志/稳定存储/快照目录。相对路径基于 storage.dir 解析。
	DataDir string `json:"dataDir,omitempty"`
	// Listen 是 raft transport 的监听地址（host:port）。多节点必须可被对端
	// 路由；单节点可用环回地址。
	Listen string `json:"listen,omitempty"`
	// Bootstrap 表示本节点是集群种子（唯一一台写入初始配置的节点）。
	// 单节点部署由 runtime 自动置 true，无需配置；多节点必须恰好一台为 true。
	Bootstrap bool   `json:"bootstrap,omitempty"`
	Peers     []Peer `json:"peers,omitempty"`
	// TLS 非 nil 且 enabled=true 时，raft 节点间传输走 mTLS（传输加密 + 双向证书
	// 认证）。nil/false 时为明文 TCP（默认，向后兼容存量集群配置）。见
	// internal/consensus/tls.go。
	TLS *ClusterTLS `json:"tls,omitempty"`
}

// ClusterTLS 描述 raft 节点间传输的 TLS（mTLS）参数。
//
// 为什么是 opt-in 而不是默认开启：存量集群配置的规范化输出不应凭空多出字段，
// 且 TLS 需要证书分发与运维流程，默认开启会让「没准备好证书的部署」直接启动失败。
// 与 server.tls / northbound.mqtt.tls 一致采用显式 enabled 开关；启用后证书配置
// 不全在配置期 fail-fast（不会静默退回明文）。
type ClusterTLS struct {
	Enabled bool `json:"enabled"`
	// CertFile 是本节点证书（含私钥对应的公钥）的 PEM 路径。与 KeyFile 必须成对。
	CertFile string `json:"certFile,omitempty"`
	// KeyFile 是本节点私钥的 PEM 路径。与 CertFile 必须成对。
	KeyFile string `json:"keyFile,omitempty"`
	// CAFile 是签发/信任对端证书的 PEM 路径（自签场景把各节点证书都放进来）。
	// 同时用作客户端的 RootCAs 与服务端的 ClientCAs，实现双向认证。
	CAFile string `json:"caFile,omitempty"`
}

// Peer 是一个集群成员：身份 + raft transport 地址。
type Peer struct {
	ID   string `json:"id"`
	Addr string `json:"addr"`
}

// ClusterEnabled 报告集群协调是否启用。
func (f *File) ClusterEnabled() bool { return f.Cluster != nil && f.Cluster.Enabled }

// File 是一份完整配置。
type File struct {
	SchemaVersion int    `json:"schemaVersion"`
	Site          string `json:"site"`
	Server        Server `json:"server"`
	// Cluster 用指针 + omitempty：使「未启用」的存量配置规范化输出逐字节不变，
	// 版本哈希不因升级而漂移（struct 的 omitempty 不会省略零值，会让所有存量
	// 配置凭空多出一个 "cluster":{}）。
	Cluster  *Cluster        `json:"cluster,omitempty"`
	Channels []model.Channel `json:"channels"`
	Devices  []model.Device  `json:"devices"`
	// Slaves 把采集到的点位以 Modbus 从站形式暴露给外部主站。它不参与
	// 采集调度，因此与 channels/devices 并列而不是挂在设备下。
	Slaves []model.Slave `json:"slaves,omitempty"`
	// Alarms 是报警规则。与设备并列：一条规则可以跨设备引用点位，
	// 挂在某台设备下会暗示「它只属于那台设备」。
	Alarms     []alarm.Rule `json:"alarms,omitempty"`
	Northbound Northbound   `json:"northbound,omitempty"`
	Storage    Storage      `json:"storage,omitempty"`
	Logging    Logging      `json:"logging,omitempty"`
}

var siteRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

// Normalize 填充默认值。它必须幂等：多次调用结果一致，否则版本哈希会漂移。
func (f *File) Normalize() {
	if f.SchemaVersion == 0 {
		f.SchemaVersion = SchemaVersion
	}
	if f.Server.Listen == "" {
		f.Server.Listen = ":8080"
	}
	if f.Storage.Dir == "" {
		f.Storage.Dir = "./data"
	}
	if f.Storage.OutboxMaxBytes <= 0 {
		f.Storage.OutboxMaxBytes = 64 << 20
	}
	if f.Storage.OutboxMaxRecords <= 0 {
		f.Storage.OutboxMaxRecords = 200_000
	}
	if f.Storage.OutboxTTL <= 0 {
		f.Storage.OutboxTTL = model.Duration(24 * time.Hour)
	}
	if f.Storage.History.Enabled {
		h := &f.Storage.History
		if h.Dir == "" {
			h.Dir = filepath.Join(f.Storage.Dir, "history")
		}
		if h.MaxBytes <= 0 {
			h.MaxBytes = 256 << 20
		}
		if h.MaxAge <= 0 {
			h.MaxAge = model.Duration(7 * 24 * time.Hour)
		}
		if h.SegmentBytes <= 0 {
			h.SegmentBytes = 16 << 20
		}
		if h.MinInterval <= 0 {
			h.MinInterval = model.Duration(time.Second)
		}
		if h.Heartbeat == nil {
			d := model.Duration(5 * time.Minute)
			h.Heartbeat = &d
		}
		// 段不能大于总上限：否则第一条记录就触发「淘汰又立刻超限」，
		// 表现为历史目录里永远只有一个段。夹住而不是报错，是因为
		// 「只调小了 maxBytes」是完全合理的配置动作。
		if h.SegmentBytes > h.MaxBytes {
			h.SegmentBytes = h.MaxBytes
		}
		if h.Deadband < 0 {
			h.Deadband = 0
		}
	}
	// 审计默认开启：nil 表示「没配」，不是「关掉」。
	if f.Storage.Audit.Enabled == nil {
		on := true
		f.Storage.Audit.Enabled = &on
	}
	if f.Storage.Audit.Enabled != nil && *f.Storage.Audit.Enabled {
		a := &f.Storage.Audit
		if a.Dir == "" {
			a.Dir = filepath.Join(f.Storage.Dir, "audit")
		}
		if a.MaxBytes <= 0 {
			a.MaxBytes = 64 << 20
		}
		if a.MaxAge <= 0 {
			a.MaxAge = model.Duration(90 * 24 * time.Hour)
		}
		if a.SegmentBytes <= 0 {
			a.SegmentBytes = 8 << 20
		}
		if a.SegmentBytes > a.MaxBytes {
			a.SegmentBytes = a.MaxBytes
		}
	}
	if f.Logging.Level == "" {
		f.Logging.Level = "info"
	}
	if f.Logging.Format == "" {
		f.Logging.Format = "json"
	}
	for i := range f.Alarms {
		f.Alarms[i].Normalize()
	}
	mq := &f.Northbound.MQTT
	if mq.Format == "" {
		mq.Format = MQTTFormatJSON
	}
	mq.Format = strings.ToLower(strings.TrimSpace(mq.Format))
	if mq.Format == MQTTFormatSparkplugB {
		// Sparkplug 的主题由组/节点/设备名拼成，没有模板可填；默认值
		// 只在不覆盖用户显式配置的前提下补齐。
		if mq.GroupID == "" {
			mq.GroupID = f.Site
		}
		if mq.NodeID == "" {
			mq.NodeID = "uic-" + f.Site
		}
	} else if mq.Topic == "" {
		mq.Topic = "uic/{site}/{device}/{point}/value"
	}
	// 双发过渡期：cv==2 且 json 格式时，给 v2 lane 一个默认主题模板（在 v1 的
	// Topic 后追加 /v2），让两条 lane 落到不同主题、消费方能各取所需。只在
	// cv==2 且用户没填时补——cv 为 0/1 时不碰这个字段，存量配置的内容哈希保持
	// 不变；cv==2 时这是有意的规范化（该配置本就打算双发，主题默认值稳定）。
	if f.Northbound.EffectiveContractVersion() == 2 && mq.Format != MQTTFormatSparkplugB && mq.TopicV2 == "" {
		mq.TopicV2 = mq.Topic + "/v2"
	}
	if f.Northbound.Webhook.Timeout <= 0 {
		f.Northbound.Webhook.Timeout = model.Duration(5 * time.Second)
	}
	if f.Northbound.Webhook.Batch <= 0 {
		f.Northbound.Webhook.Batch = 100
	}
	if f.Northbound.OPCUA.Listen == "" {
		f.Northbound.OPCUA.Listen = ":4840"
	}
	if f.Northbound.OPCUA.Policy == "" {
		// 默认必须是本实现真正支持的那一个：拿 Basic256Sha256 当默认值，
		// 等于给每个启用者埋一条「启动就报错」或「配了加密其实没加密」。
		f.Northbound.OPCUA.Policy = "None"
	}
	for i := range f.Channels {
		if f.Channels[i].Concurrency == 0 {
			f.Channels[i].Concurrency = 4
		}
		if f.Channels[i].Timeout == 0 {
			f.Channels[i].Timeout = model.Duration(3 * time.Second)
		}
	}
	// 设备没配 timeout 时继承「它自己所属 channel」的超时——不是 Channels[0]。
	// 多通道、各通道超时不同的配置里，挂在慢通道上的设备若被第一个（可能
	// 很快）通道的超时提前掐断，会表现为「明明配了 30s 却 3s 就超时」，且
	// 没有任何报错。channel 超时已在上面的循环里默认过，这里直接按 id 建表。
	channelTimeout := make(map[string]model.Duration, len(f.Channels))
	for _, ch := range f.Channels {
		channelTimeout[ch.ID] = ch.Timeout
	}
	for i := range f.Devices {
		if f.Devices[i].Interval == 0 {
			f.Devices[i].Interval = model.Duration(1 * time.Second)
		}
		if f.Devices[i].Timeout == 0 {
			f.Devices[i].Timeout = channelTimeout[f.Devices[i].ChannelID]
		}
	}
}

// Validate 校验全部不变量。它会先 Normalize，因此对同一份配置多次校验是稳定的。
func (f *File) Validate() error {
	f.Normalize()
	if f.SchemaVersion != SchemaVersion {
		return fmt.Errorf("schemaVersion: want %d, got %d", SchemaVersion, f.SchemaVersion)
	}
	if !siteRe.MatchString(f.Site) {
		return fmt.Errorf("site %q: must match %s", f.Site, siteRe.String())
	}
	if err := f.validateServer(); err != nil {
		return err
	}
	if err := f.validateCluster(); err != nil {
		return err
	}
	if len(f.Channels) == 0 {
		return errors.New("channels: at least one channel required")
	}

	channels := make(map[string]model.Channel, len(f.Channels))
	serial := map[string]model.Transport{}
	for _, ch := range f.Channels {
		if err := ch.Validate(); err != nil {
			return err
		}
		if _, dup := channels[ch.ID]; dup {
			return fmt.Errorf("channel %q: duplicate id", ch.ID)
		}
		drv, ok := driver.Get(ch.Protocol)
		if ch.Ext != nil {
			// 进程外驱动：协议由子进程实现，注册表里查不到是正常的。能力（TLS/
			// 传输/地址类型）需要拉起子进程才知道，而默认的配置校验（`uic -check`）
			// 不启动子进程——留到运行时的 resolveDriver 取回真实 Meta 后再校验。
			// 若需在部署前覆盖 ext 能力，用 `uic -check -check-ext`（显式开启才
			// 拉起子进程，见 runtime.CheckExtDriverBindings）。
		} else {
			if !ok {
				return fmt.Errorf("channel %q: protocol %q not registered", ch.ID, ch.Protocol)
			}
			// TLS 是能力问题不是转发表问题：驱动没声明 TLSTransports 就配
			// transport.tls=true，说明这份配置「以为加密了」，必须在装配期
			// 拒绝，而不是让它在运行期静默走明文。
			if ch.Transport.TLS {
				meta := drv.Meta()
				if !hasString(meta.TLSTransports, ch.Transport.Kind) {
					return fmt.Errorf("channel %q: protocol %q does not support TLS over %q (declared TLS transports: %v)",
						ch.ID, ch.Protocol, ch.Transport.Kind, meta.TLSTransports)
				}
				// 证书材料在这里就加载一次：路径写错/证书与私钥不配对在
				// `uic -check` 与启动时即可暴露，而不是等第一次重连握手失败。
				if _, err := tlscert.ClientConfig(tlscert.ClientOptions{
					CAFile:     ch.Transport.TLSCA,
					CertFile:   ch.Transport.TLSCert,
					KeyFile:    ch.Transport.TLSKey,
					ServerName: ch.Transport.TLSServerName,
				}); err != nil {
					return fmt.Errorf("channel %q: transport.tls: %w", ch.ID, err)
				}
			}
		}
		if ch.Transport.Kind == "serial" {
			if prev, ok := serial[ch.Transport.Port]; ok {
				if prev != ch.Transport {
					return fmt.Errorf("channel %q: serial port %q conflicts with another channel (parameters differ)",
						ch.ID, ch.Transport.Port)
				}
			}
			serial[ch.Transport.Port] = ch.Transport
		}
		channels[ch.ID] = ch
	}

	devices := make(map[string]bool, len(f.Devices))
	for _, d := range f.Devices {
		if err := d.Validate(); err != nil {
			return err
		}
		if devices[d.ID] {
			return fmt.Errorf("device %q: duplicate id", d.ID)
		}
		devices[d.ID] = true
		ch, ok := channels[d.ChannelID]
		if !ok {
			return fmt.Errorf("device %q: channel %q not found", d.ID, d.ChannelID)
		}
		// 进程外驱动的地址类型由子进程的 Meta 决定，配置期不拉起子进程，故跳过；
		// 运行时 checkTransportSupport 之外，驱动自身会在 Open/Read 时拒绝不支持的地址。
		if ch.Ext == nil {
			if drv, ok := driver.Get(ch.Protocol); ok {
				meta := drv.Meta()
				for _, p := range d.Points {
					if !meta.Accepts(p.Address.Kind) {
						return fmt.Errorf("device %q point %q: protocol %q does not accept %q addressing",
							d.ID, p.ID, ch.Protocol, p.Address.Kind)
					}
				}
			}
		}
	}
	if err := f.validateComputed(); err != nil {
		return err
	}
	if err := f.validateAlarms(); err != nil {
		return err
	}
	if err := f.validateSlaves(); err != nil {
		return err
	}
	if err := f.validateHistory(); err != nil {
		return err
	}
	if err := f.validateAudit(); err != nil {
		return err
	}
	return f.validateNorthbound()
}

// validateServer 校验凭据表。
//
// 凭据校验放在配置期而不是启动期：一份「用户表写错了」的配置如果能通过
// Apply，运行中的进程就会带着半套身份继续服务，而被删掉的那个用户直到
// 下次重启才发现自己的 Token 还能用。宁可在写入时就拒绝。
func (f *File) validateServer() error {
	if err := f.validateServerTLS(); err != nil {
		return err
	}
	if f.Server.MaxConnections != 0 && (f.Server.MaxConnections < 1 || f.Server.MaxConnections > 16384) {
		return fmt.Errorf("server.maxConnections %d out of range 1..16384", f.Server.MaxConnections)
	}
	seenUser := map[string]bool{}
	seenToken := map[string]bool{}
	// seenHash 按 Token 哈希去重，覆盖「明文 token」与「tokenSha256」两种写法混用
	// 时漏掉的重复：只看明文字符串抓不到「A 写 token:X、B 写 tokenSha256:sha256(X)」，
	// 也抓不到两个用户配同一个 tokenSha256。重复哈希会让两个不同角色的用户共用
	// 一个凭据，Authenticate 只命中排序后靠后那个身份——角色随数组顺序漂移。
	seenHash := map[[32]byte]bool{}
	// legacyHash 是 server.token 的哈希：legacy token 与某用户凭据同哈希时保持兼容
	// （跳过该用户、不报错），与 NewStore 的 legacyToken 去重语义一致。
	var legacyHash [32]byte
	hasLegacy := false
	if t := strings.TrimSpace(f.Server.Token); t != "" {
		if err := auth.ValidateToken(t); err != nil {
			return fmt.Errorf("server.token: %w", err)
		}
		seenToken[t] = true
		legacyHash = sha256.Sum256([]byte(t))
		seenHash[legacyHash] = true
		hasLegacy = true
	}
	for i, u := range f.Server.Users {
		name := strings.TrimSpace(u.Name)
		if name == "" {
			return fmt.Errorf("server.users[%d]: name is required", i)
		}
		if seenUser[name] {
			return fmt.Errorf("server.users[%d]: duplicate name %q", i, name)
		}
		seenUser[name] = true
		// 角色必须显式声明。rbac.Parse("") 为兼容「只有 server.token 一个凭据」
		// 的老部署返回 admin，但 server.users[] 是引入 RBAC 时才一起出现的多身份
		// 产物、从来没有「省略 role 也合法」的历史；两者是不同的入口。若让 users[]
		// 继承 Parse 的空串默认，一个「忘了写 role」的配置会静默拿到 admin——
		// 把「少写一个字段」变成提权，且只在线上权限失控时才被发现。这里在配置期
		// 直接拒绝，逼部署方显式选择最小权限角色。
		if strings.TrimSpace(u.Role) == "" {
			return fmt.Errorf("server.users[%d] (%s): role is required (viewer/operator/admin)", i, name)
		}
		if _, err := rbac.Parse(u.Role); err != nil {
			return fmt.Errorf("server.users[%d] (%s): %w", i, name, err)
		}
		if u.Token != "" && u.TokenSha256 != "" {
			return fmt.Errorf("server.users[%d] (%s): token and tokenSha256 are mutually exclusive", i, name)
		}
		switch {
		case u.Token != "":
			if err := auth.ValidateToken(u.Token); err != nil {
				return fmt.Errorf("server.users[%d] (%s): %w", i, name, err)
			}
			// 该用户凭据与历史 server.token 同哈希：保持兼容、跳过此用户（legacy token
			// 已作为 admin 建表，NewStore 同样跳过），不报错。
			if hasLegacy && sha256.Sum256([]byte(u.Token)) == legacyHash {
				continue
			}
			if seenToken[u.Token] {
				return fmt.Errorf("server.users[%d] (%s): duplicate token", i, name)
			}
			seenToken[u.Token] = true
			if h := sha256.Sum256([]byte(u.Token)); seenHash[h] {
				return fmt.Errorf("server.users[%d] (%s): duplicate credential (same token as another user or server.token)", i, name)
			} else {
				seenHash[h] = true
			}
		case u.TokenSha256 != "":
			if len(u.TokenSha256) != 64 {
				return fmt.Errorf("server.users[%d] (%s): tokenSha256 must be 64 hex characters", i, name)
			}
			raw, err := hex.DecodeString(u.TokenSha256)
			if err != nil {
				return fmt.Errorf("server.users[%d] (%s): tokenSha256 is not valid hex: %v", i, name, err)
			}
			var h [32]byte
			copy(h[:], raw)
			if hasLegacy && h == legacyHash {
				continue
			}
			if seenHash[h] {
				return fmt.Errorf("server.users[%d] (%s): duplicate credential (same token as another user or server.token)", i, name)
			}
			seenHash[h] = true
		default:
			return fmt.Errorf("server.users[%d] (%s): one of token or tokenSha256 is required", i, name)
		}
	}
	return nil
}

// validateServerTLS 在配置期校验 TLS 配置，fail-closed。
//
// 这是等保 2.0 安全通信「传输保密性」与本项目 NFR §8「不支持的组合应在配置期
// 失败、而非运行期静默降级」两条要求的收口：历史上 server.tls.enabled=true 却
// 没配证书时，进程会打一条 WARN 然后**回退明文 HTTP 继续服务**——运维以为开了
// 加密，实际鉴权 Token 等敏感数据可被同网窃听，这是最危险的一种「兼容」。现在
// 配置期直接拒绝这种状态，让它在 `uic -check` 或启动加载配置时就暴露。
//
// 三种合法形态：
//   - enabled=false：明文（明确的、允许的选择，例如纯内网联调）。
//   - enabled=true + certFile/keyFile：用 CA 签发证书（来源可信，生产推荐）。
//   - enabled=true + auto：启动时生成自签证书（传输加密、免证书分发，联调/边缘
//     开箱即用；不提供来源可信，详见 internal/tlscert 包注释）。
//
// 非法形态（配置期拒绝）：
//   - enabled=true 但既无 certFile/keyFile 也无 auto（旧的静默降级，现 fail-closed）。
//   - certFile/keyFile 只给其一（半配证书必然加载失败，提前拦下给出清晰报错）。
func (f *File) validateServerTLS() error {
	t := f.Server.TLS
	if !t.Enabled {
		return nil
	}
	hasCert := t.CertFile != ""
	hasKey := t.KeyFile != ""
	if hasCert != hasKey {
		// 半配：只给证书没给私钥，或反之。tls.LoadX509KeyPair 必然失败，
		// 提前在配置期指出，比运行期 ListenAndServeTLS 报错更可操作。
		return errors.New("server.tls: certFile and keyFile must be configured together")
	}
	if hasCert {
		return nil // 证书文件形态，校验通过。
	}
	if t.Auto {
		return nil // 自签形态，校验通过。
	}
	// enabled 但既无证书文件也无 auto：过去会静默降级明文，现在配置期拒绝。
	return errors.New("server.tls: enabled but no certFile/keyFile and auto=false; " +
		"refusing to fall back to plaintext HTTP (configure certFile/keyFile or set auto=true)")
}

// validateCluster 校验跨实例协调配置。
//
// 全部在配置期 fail-fast：一次集群配置错误（缺地址、两节点、端口冲突）如果
// 拖到启动期才发现，表现会是一场「选不出 leader」的静默故障——所有写都 409/504，
// 而日志里只有 raft 的连接失败，运维很难联想到是配置少写了一个字段。
func (f *File) validateCluster() error {
	if f.Cluster == nil || !f.Cluster.Enabled {
		return nil
	}
	c := f.Cluster
	if c.Listen == "" {
		return errors.New("cluster.listen: required when cluster.enabled")
	}
	if _, port, err := net.SplitHostPort(c.Listen); err != nil {
		return fmt.Errorf("cluster.listen %q: must be host:port: %v", c.Listen, err)
	} else if port == "" || port == "0" {
		// 端口 0 是随机分配：对端无法据此连进来，多节点必然失败。
		return fmt.Errorf("cluster.listen %q: port must be a fixed non-zero port", c.Listen)
	}
	if strings.TrimSpace(c.DataDir) == "" {
		c.DataDir = "raft"
	}
	// 先校验 TLS（单节点/多节点都要）：TLS 是节点间传输的安全属性，与是否多节点无关。
	if err := f.validateClusterTLS(c); err != nil {
		return err
	}
	if len(c.Peers) == 0 {
		// 单节点集群：Bootstrap 由 runtime 置 true，本节点恒为 leader。
		return nil
	}
	if len(f.Slaves) > 0 {
		return errors.New("cluster: slaves are not supported with multi-node clusters (replicated config causes all instances to bind the same TCP listen / open the same serial port, so the second instance aborts at startup; use single-node mode or remove slaves)")
	}
	ids := make(map[string]bool, len(c.Peers))
	addrs := make(map[string]bool, len(c.Peers))
	self := false
	for i, p := range c.Peers {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			return fmt.Errorf("cluster.peers[%d]: id is required", i)
		}
		if ids[id] {
			return fmt.Errorf("cluster.peers[%d]: duplicate id %q", i, id)
		}
		ids[id] = true
		addr := strings.TrimSpace(p.Addr)
		if addr == "" {
			return fmt.Errorf("cluster.peers[%d] (%s): addr is required", i, id)
		}
		if _, port, err := net.SplitHostPort(addr); err != nil || port == "" {
			return fmt.Errorf("cluster.peers[%d] (%s): addr %q must be host:port", i, id, addr)
		}
		if addrs[addr] {
			return fmt.Errorf("cluster.peers[%d] (%s): duplicate addr %q", i, id, addr)
		}
		addrs[addr] = true
		if id == c.NodeID {
			self = true
			if addr != c.Listen {
				return fmt.Errorf("cluster.peers[%d] (%s): addr %q must equal cluster.listen %q", i, id, addr, c.Listen)
			}
		}
	}
	if len(c.Peers) == 2 {
		// 2 节点集群没有容错价值：任一节点故障就凑不齐多数派，反而比单节点
		// 更不可用。要么单节点，要么 >=3。
		return errors.New("cluster.peers: exactly 2 nodes has no fault tolerance; use 1 (single node) or >=3")
	}
	if c.NodeID == "" {
		return errors.New("cluster.nodeId: required when cluster.peers is set (it must match this node's peers[].id)")
	}
	if !self {
		return fmt.Errorf("cluster.peers: nodeId %q must appear in peers (include this node)", c.NodeID)
	}
	return nil
}

// validateClusterTLS 校验 raft 传输层 TLS（mTLS）配置。
//
// 启用后证书必须配齐且成对：certFile/keyFile 是本文件，caFile 是对端信任根。
// 缺一项就 fail-fast——绝不在「以为开了 TLS」的情况下静默退回明文 transport，
// 那等于把控制面流量（可能含配置凭据）暴露在链路上。未启用时若残留证书字段，
// 也提示用户（多半是忘了把 enabled 打开）。
func (f *File) validateClusterTLS(c *Cluster) error {
	t := c.TLS
	if t == nil || !t.Enabled {
		if t != nil && (t.CertFile != "" || t.KeyFile != "" || t.CAFile != "") {
			return errors.New("cluster.tls: certFile/keyFile/caFile require cluster.tls.enabled=true (these do nothing while TLS is disabled)")
		}
		return nil
	}
	hasCert := t.CertFile != ""
	hasKey := t.KeyFile != ""
	if hasCert != hasKey {
		return errors.New("cluster.tls: certFile and keyFile must be configured together")
	}
	if !hasCert {
		return errors.New("cluster.tls: enabled but no certFile/keyFile (refusing to fall back to plaintext raft transport)")
	}
	if strings.TrimSpace(t.CAFile) == "" {
		return errors.New("cluster.tls: caFile is required (peers' certificates must be verifiable for mutual TLS)")
	}
	return nil
}

// validateAudit 校验审计保留策略。
func (f *File) validateAudit() error {
	a := f.Storage.Audit
	if a.Required && (a.Enabled == nil || !*a.Enabled) {
		return errors.New("storage.audit.required requires storage.audit.enabled: fail-closed against a log that is turned off would reject every write without keeping evidence of it")
	}
	if a.Forward.Enabled && (a.Enabled == nil || !*a.Enabled) {
		return errors.New("storage.audit.forward.enabled requires storage.audit (forwarding a log that is not being written is a silent blind spot)")
	}
	if a.Enabled == nil || !*a.Enabled {
		return nil
	}
	if strings.TrimSpace(a.Dir) == "" {
		return errors.New("storage.audit.dir: must not be empty")
	}
	if a.MaxBytes < 1024 {
		return fmt.Errorf("storage.audit.maxBytes: %d is too small (min 1024)", a.MaxBytes)
	}
	if a.SegmentBytes < 1024 {
		return fmt.Errorf("storage.audit.segmentBytes: %d is too small (min 1024)", a.SegmentBytes)
	}
	if a.SegmentBytes > a.MaxBytes {
		return fmt.Errorf("storage.audit.segmentBytes: %d exceeds maxBytes %d", a.SegmentBytes, a.MaxBytes)
	}
	if a.MaxAge.Duration() <= 0 {
		return fmt.Errorf("storage.audit.maxAge: must be > 0, got %s", a.MaxAge)
	}
	if a.MaxAge.Duration() > 5*365*24*time.Hour {
		return fmt.Errorf("storage.audit.maxAge: %s exceeds the 5-year limit", a.MaxAge)
	}
	if a.Forward.Enabled {
		if err := audit.ValidateForwardURL(a.Forward.URL); err != nil {
			return fmt.Errorf("storage.audit.forward: %w", err)
		}
		if a.Forward.Batch < 0 || a.Forward.Batch > audit.MaxForwardBatch {
			return fmt.Errorf("storage.audit.forward.batch: %d out of range 0..%d", a.Forward.Batch, audit.MaxForwardBatch)
		}
		if d := a.Forward.Interval.Duration(); d > 0 && d < time.Second {
			return fmt.Errorf("storage.audit.forward.interval: %s is too short (min 1s)", d)
		}
		if d := a.Forward.Timeout.Duration(); d > 0 && d < time.Second {
			return fmt.Errorf("storage.audit.forward.timeout: %s is too short (min 1s)", d)
		}
	}
	return nil
}

// validateHistory 校验历史库策略。
//
// 这里只拦「逻辑上不可能成立」的组合：段比总量还大、心跳比最小间隔还短。
// 绝对大小（比如最少 1MB）不拦——测试和边缘小盒子需要小段，而真正的保护
// 是「段 ≤ 总量」这条不变量。
func (f *File) validateHistory() error {
	h := f.Storage.History
	if !h.Enabled {
		return nil
	}
	if strings.TrimSpace(h.Dir) == "" {
		return errors.New("storage.history.dir: must not be empty")
	}
	if h.MaxBytes < 1024 {
		return fmt.Errorf("storage.history.maxBytes: %d is too small (min 1024)", h.MaxBytes)
	}
	if h.SegmentBytes < 1024 {
		return fmt.Errorf("storage.history.segmentBytes: %d is too small (min 1024)", h.SegmentBytes)
	}
	if h.SegmentBytes > h.MaxBytes {
		return fmt.Errorf("storage.history.segmentBytes: %d exceeds maxBytes %d", h.SegmentBytes, h.MaxBytes)
	}
	if h.MaxAge.Duration() <= 0 {
		return fmt.Errorf("storage.history.maxAge: must be > 0, got %s", h.MaxAge)
	}
	if h.MaxAge.Duration() > 365*24*time.Hour {
		return fmt.Errorf("storage.history.maxAge: %s exceeds the 365-day limit", h.MaxAge)
	}
	if h.MinInterval.Duration() < 0 {
		return errors.New("storage.history.minInterval: must be >= 0")
	}
	if h.MinInterval.Duration() > time.Hour {
		return fmt.Errorf("storage.history.minInterval: %s exceeds 1h", h.MinInterval)
	}
	if h.Heartbeat != nil {
		if h.Heartbeat.Duration() < 0 {
			return errors.New("storage.history.heartbeat: must be >= 0 (use \"0s\" to disable)")
		}
		if h.Heartbeat.Duration() > 24*time.Hour {
			return fmt.Errorf("storage.history.heartbeat: %s exceeds 24h", h.Heartbeat)
		}
	}
	if math.IsNaN(h.Deadband) || math.IsInf(h.Deadband, 0) {
		return errors.New("storage.history.deadband: must be a finite number")
	}
	return nil
}

// validateAlarms 校验报警规则：规则自身自洽、ID 唯一、引用的点位存在且可比较。
//
// 引用不存在的点位和「引用了一个文本点位」都属于静态错误：前者运行期表现
// 为一条永远 unknown 的报警（没人会去看），后者表现相同但更难猜。
func (f *File) validateAlarms() error {
	if len(f.Alarms) == 0 {
		return nil
	}
	index := make(map[pointKey]model.Point)
	for _, d := range f.Devices {
		for _, p := range d.Points {
			index[pointKey{d.ID, p.ID}] = p
		}
	}
	seen := make(map[string]bool, len(f.Alarms))
	for _, r := range f.Alarms {
		if err := r.Validate(); err != nil {
			return fmt.Errorf("alarm %q: %w", r.ID, err)
		}
		if seen[r.ID] {
			return fmt.Errorf("alarm %q: duplicate id", r.ID)
		}
		seen[r.ID] = true
		refs, err := r.References()
		if err != nil {
			return fmt.Errorf("alarm %q: %w", r.ID, err)
		}
		for _, ref := range refs {
			dev, pt, ok := splitRef(ref)
			if !ok {
				return fmt.Errorf("alarm %q: malformed reference %q", r.ID, ref)
			}
			p, exists := index[pointKey{dev, pt}]
			if !exists {
				return fmt.Errorf("alarm %q: reference %q does not exist", r.ID, ref)
			}
			if !p.DataType.IsNumeric() {
				return fmt.Errorf("alarm %q: reference %q is %s, which cannot be compared with a threshold",
					r.ID, ref, p.DataType)
			}
		}
		if r.Expr != "" {
			prog, err := calc.Compile(r.Expr)
			if err != nil {
				return fmt.Errorf("alarm %q: %w", r.ID, err)
			}
			if err := f.validateWindows("alarm \""+r.ID+"\"", prog, index); err != nil {
				return err
			}
		}
	}
	return nil
}

// validateWindows 校验表达式里的历史窗口聚合。
//
// 三条检查全部是静态的，也都对应一种「不报错但永远算不出值」的现场：
//   - 历史没开启 → 窗口求值必然失败，报警永远 unknown；
//   - 引用的点位不存在 / 是文本点 → 历史里根本没有可聚合的数值；
//   - 窗口比保留期长 → 老样本已经被淘汰，聚合悄悄只覆盖了最近一段，
//     结果「看起来正常」但含义与配置写的不一致。
func (f *File) validateWindows(where string, prog *calc.Program, index map[pointKey]model.Point) error {
	if !prog.UsesWindow() {
		return nil
	}
	if !f.Storage.History.Enabled {
		return fmt.Errorf("%s: expression %q uses a history window, but storage.history.enabled is false",
			where, prog.String())
	}
	maxAge := f.Storage.History.MaxAge.Duration()
	for _, w := range prog.Windows() {
		dev, pt, ok := splitRef(w.Ref)
		if !ok {
			return fmt.Errorf("%s: malformed window reference %q", where, w.Ref)
		}
		p, exists := index[pointKey{dev, pt}]
		if !exists {
			return fmt.Errorf("%s: window reference %q does not exist", where, w.Ref)
		}
		if !p.DataType.IsNumeric() {
			return fmt.Errorf("%s: window reference %q is %s, which has no numeric history",
				where, w.Ref, p.DataType)
		}
		if maxAge > 0 && w.Window > maxAge {
			return fmt.Errorf("%s: window %s for %q exceeds storage.history.maxAge %s; "+
				"older samples are evicted, so the aggregate would silently cover less than configured",
				where, w.Window, w.Ref, maxAge)
		}
	}
	return nil
}

// validateComputed 校验计算点：表达式能编译、引用存在、类型自洽、没有环。
//
// 这四项全部放在配置期，理由是同一条：**它们都是静态错误**。等到运行时
// 才暴露，代价是一次设备启动失败 + 一条「expression ...: division by zero」
// 的日志，而真正的原因（写错了一个点位名）已经很难回溯。
func (f *File) validateComputed() error {
	index := make(map[pointKey]model.Point)
	for _, d := range f.Devices {
		for _, p := range d.Points {
			index[pointKey{d.ID, p.ID}] = p
		}
	}
	// programs 缓存编译结果，避免同一表达式被编译两次（校验 + 依赖分析）。
	programs := make(map[pointKey]*calc.Program)
	for _, d := range f.Devices {
		for _, p := range d.Points {
			if p.Address.Kind != model.AddressComputed {
				continue
			}
			prog, err := calc.Compile(p.Address.Expr)
			if err != nil {
				return fmt.Errorf("device %q point %q: %w", d.ID, p.ID, err)
			}
			programs[pointKey{d.ID, p.ID}] = prog
			// 顶层类型必须与点位声明一致。布尔点只能接布尔表达式：
			// 允许数值隐式转布尔，就等于允许 `alarm = temperature`，
			// 而它永远为真（非零即真）——一个不会报错也不会工作的报警。
			wantBool := p.DataType == model.TypeBool
			switch {
			case wantBool && prog.Kind() != calc.KindBool:
				return fmt.Errorf("device %q point %q: dataType is bool but the expression is %s "+
					"(compare explicitly, e.g. `x > 0`)", d.ID, p.ID, prog.Kind())
			case !wantBool && prog.Kind() != calc.KindNumber:
				return fmt.Errorf("device %q point %q: dataType is %s but the expression is %s",
					d.ID, p.ID, p.DataType, prog.Kind())
			}
			for _, ref := range prog.Refs() {
				dev, pt, ok := splitRef(ref)
				if !ok {
					return fmt.Errorf("device %q point %q: malformed reference %q", d.ID, p.ID, ref)
				}
				if _, exists := index[pointKey{dev, pt}]; !exists {
					return fmt.Errorf("device %q point %q: reference %q does not exist", d.ID, p.ID, ref)
				}
			}
			if err := f.validateWindows(
				fmt.Sprintf("device %q point %q", d.ID, p.ID), prog, index); err != nil {
				return err
			}
		}
	}
	return detectComputedCycles(programs)
}

// detectComputedCycles 在计算点之间找环。跨设备也要查：A 依赖 B、B 依赖 A
// 时两边都只能拿到对方上一轮的值，表现为「值永远慢一拍」，而每台设备看起来
// 都完全正常。这种问题在生产现场极难定位，必须在配置期拦掉。
func detectComputedCycles(programs map[pointKey]*calc.Program) error {
	const (
		white = 0
		grey  = 1
		black = 2
	)
	color := make(map[pointKey]int, len(programs))
	ids := make([]pointKey, 0, len(programs))
	for k := range programs {
		ids = append(ids, k)
	}
	sort.Slice(ids, func(i, j int) bool {
		if ids[i].device != ids[j].device {
			return ids[i].device < ids[j].device
		}
		return ids[i].point < ids[j].point
	})
	var stack []pointKey
	var visit func(k pointKey) error
	visit = func(k pointKey) error {
		switch color[k] {
		case black:
			return nil
		case grey:
			path := make([]string, 0, len(stack)+1)
			for _, s := range append(stack, k) {
				path = append(path, s.device+":"+s.point)
			}
			return fmt.Errorf("computed points form a dependency cycle: %s", strings.Join(path, " -> "))
		}
		color[k] = grey
		stack = append(stack, k)
		prog := programs[k]
		// 依赖边来自两处：普通引用（Refs）与历史窗口聚合引用（Windows）。
		// 窗口引用不进 Refs（窗口聚合的是历史序列，不参与本周期求值），
		// 但它在计算点之间仍是真实的数据依赖——`avg(d2:p, 5m)` 意味着本点
		// 依赖 d2:p 的采集，二者成环时同样会「永远慢一拍」。只走 Refs 会漏掉
		// 完全由窗口引用构成的环（平滑/均值互相引用是最常见的形态）。
		edges := append([]string(nil), prog.Refs()...)
		for _, w := range prog.Windows() {
			edges = append(edges, w.Ref)
		}
		// 排序 + 去重，保证报错路径稳定（每次启动都指向同一条环）。
		edges = dedupSorted(edges)
		for _, ref := range edges {
			dev, pt, ok := splitRef(ref)
			if !ok {
				continue
			}
			dep := pointKey{dev, pt}
			if _, isComputed := programs[dep]; !isComputed {
				continue
			}
			if err := visit(dep); err != nil {
				return err
			}
		}
		stack = stack[:len(stack)-1]
		color[k] = black
		return nil
	}
	for _, k := range ids {
		if err := visit(k); err != nil {
			return err
		}
	}
	return nil
}

// pointKey 是「设备/点位」的复合键。
type pointKey struct{ device, point string }

// splitRef 拆分 `device:point`。与 calc 的引用语法保持一致。
func splitRef(ref string) (string, string, bool) {
	i := strings.IndexByte(ref, ':')
	if i <= 0 || i == len(ref)-1 {
		return "", "", false
	}
	return ref[:i], ref[i+1:], true
}

// dedupSorted 排序并去重。detectComputedCycles 用它把普通引用与窗口引用合并
// 成稳定的依赖边列表：既要在多个引用指向同一计算点时只走一次，又要让报错
// 路径在每次启动时完全一致。
func dedupSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := append([]string(nil), in...)
	sort.Strings(out)
	return slices.Compact(out)
}

// validateSlaves 校验从站映射。
//
// 需要先有 devices 的索引：映射宽度的唯一来源是点位类型，可写性也来自
// 点位本身。把这两件事分开定义，迟早会出现「从站说可写、点位说只读」
// 的矛盾配置。
func (f *File) validateSlaves() error {
	if len(f.Slaves) == 0 {
		return nil
	}
	points := make(map[string]model.Point)
	for _, d := range f.Devices {
		for _, p := range d.Points {
			points[d.ID+"/"+p.ID] = p
		}
	}
	// 串口是独占资源：同一个物理端口不能既做主机又做从站，也不能被两个
	// 从站同时打开。半双工总线上两个角色会互相抢答，症状是「偶发 CRC 错」
	// 或「读到的值来自另一台设备」——必须在配置期拦住。
	//
	// 比较的是**字面路径**：`/dev/ttyUSB0` 与 `/dev/serial/by-id/...` 指
	// 向同一台设备时这里看不出来。符号链接的风险写在驱动规范里，不假装
	// 能自动识别。
	serialOwner := make(map[string]string, len(f.Channels)+len(f.Slaves))
	for _, ch := range f.Channels {
		if ch.Transport.Kind == "serial" && ch.Transport.Port != "" {
			serialOwner[ch.Transport.Port] = "channel " + ch.ID
		}
	}
	seen := make(map[string]bool, len(f.Slaves))
	type listenEntry struct{ id, addr string }
	listens := make([]listenEntry, 0, len(f.Slaves))
	for _, s := range f.Slaves {
		if err := s.Validate(points); err != nil {
			return err
		}
		if seen[s.ID] {
			return fmt.Errorf("slave %q: duplicate id", s.ID)
		}
		seen[s.ID] = true
		if s.Serial != nil {
			port := s.Serial.Normalized().Port
			if owner, ok := serialOwner[port]; ok {
				return fmt.Errorf("slave %q: serial port %q already used by %s; one port can be either a master or a slave, not both", s.ID, port, owner)
			}
			serialOwner[port] = "slave " + s.ID
			continue
		}
		// 与北向 HTTP 监听撞端口是最常见的配置错误，值得单独拦一次。
		if listenConflicts(s.Listen, f.Server.Listen) {
			return fmt.Errorf("slave %q: listen %q conflicts with server.listen", s.ID, s.Listen)
		}
		// 两个从站监听同一地址同样要拦：真正的失败会推迟到第二个 bind，
		// 那时第一个从站已经起来了，启动失败的日志会更难读。
		for _, e := range listens {
			if listenConflicts(s.Listen, e.addr) {
				return fmt.Errorf("slave %q: listen %q conflicts with slave %q", s.ID, s.Listen, e.id)
			}
		}
		listens = append(listens, listenEntry{s.ID, s.Listen})
	}
	return nil
}

// validateNorthbound 校验北向通道参数。
//
// 这些是静态错误：配了 mqtt.enabled 却没有 broker，永远不可能投递成功。
// 让它在启动前失败，比让设备采集正常、数据默默发不出去要好得多。
func (f *File) validateNorthbound() error {
	// 契约版本：0（未配置，按 1）、1、2 合法；其余显式拒绝。0 必须放行——
	// 它是 omitempty 的「未配置」态，不能因为规范化不写字段就把它当非法值。
	cv := f.Northbound.ContractVersion
	if cv != 0 && cv != 1 && cv != 2 {
		return fmt.Errorf("northbound.contractVersion %d: only 0 (default), 1 and 2 are supported", cv)
	}
	m := f.Northbound.MQTT
	if m.Enabled {
		if m.Broker == "" {
			return errors.New("northbound.mqtt.broker required when mqtt.enabled")
		}
		// 只支持 0/1：客户端不实现 QoS2 的两段握手。静默降级会让运维
		// 以为买到了「恰好一次」，因此显式报错。
		if q := m.EffectiveQoS(); q < 0 || q > 1 {
			return fmt.Errorf("northbound.mqtt.qos %d: only 0 and 1 are supported by the publisher", q)
		}
		switch m.Format {
		case MQTTFormatJSON, "":
			if !strings.Contains(m.Topic, "{device}") || !strings.Contains(m.Topic, "{point}") {
				return fmt.Errorf("northbound.mqtt.topic %q must contain {device} and {point}", m.Topic)
			}
			// TopicV2 只有在双发（cv==2）时才有意义；但只要用户填了就必须是
			// 合法模板，否则双发时 v2 lane 会发到错误主题。空串由 Normalize
			// 在 cv==2 时派生，cv==1 时保持空（不参与投递）。
			if strings.TrimSpace(m.TopicV2) != "" &&
				(!strings.Contains(m.TopicV2, "{device}") || !strings.Contains(m.TopicV2, "{point}")) {
				return fmt.Errorf("northbound.mqtt.topicV2 %q must contain {device} and {point}", m.TopicV2)
			}
		case MQTTFormatSparkplugB:
			// 主题是协议契约的一部分，不能让模板覆盖：一个「自定义了
			// topic」的 Sparkplug 配置在本地看着配好了，对端却永远收不到。
			if strings.TrimSpace(m.Topic) != "" {
				return errors.New("northbound.mqtt.topic must be empty when format is sparkplug-b: Sparkplug derives topics from groupId/nodeId/device")
			}
			// Sparkplug 有自己的契约与主题生成，不参与 json v2 双发。cv==2
			// 与 sparkplug-b 同时出现是一种自相矛盾的配置，必须显式拒绝。
			if cv == 2 {
				return errors.New("northbound.contractVersion 2 (dual-send) is not supported with format sparkplug-b: Sparkplug B carries its own contract")
			}
			// TopicV2 在 sparkplug 下没有任何消费方，留着是「配了但静默忽略」
			// 的隐患，与 topic 同样直接拒绝。
			if strings.TrimSpace(m.TopicV2) != "" {
				return errors.New("northbound.mqtt.topicV2 must be empty when format is sparkplug-b: Sparkplug derives topics from groupId/nodeId/device")
			}
			if m.Retain {
				return errors.New("northbound.mqtt.retain must be false when format is sparkplug-b: every edge-node message is non-retained (only a Host Application's STATE topic is retained)")
			}
			// QoS 在 Sparkplug 里由消息类型定死（数据/出生 0、NDEATH 遗嘱 1、
			// 命令订阅 1）。允许配置等于允许用户配出一个「本地看起来正常、
			// 严格 Host 直接丢弃」的部署，所以显式拒绝而不是静默忽略。
			if m.QoS != nil {
				return errors.New("northbound.mqtt.qos must be omitted when format is sparkplug-b: QoS is fixed per message type by the specification")
			}
			if err := validateSparkplugLevel("groupId", m.GroupID); err != nil {
				return err
			}
			if err := validateSparkplugLevel("nodeId", m.NodeID); err != nil {
				return err
			}
		default:
			return fmt.Errorf("northbound.mqtt.format %q: only %q and %q are supported", m.Format, MQTTFormatJSON, MQTTFormatSparkplugB)
		}
		// 与运行时共用同一份地址规则：ssl:// 之类的 scheme 必须在这里就失败。
		if _, err := mqtt.NormalizeAddr(m.Broker); err != nil {
			return fmt.Errorf("northbound.mqtt.broker: %w", err)
		}
		// TLS 开关与证书字段必须一致：配了证书却没开 tls，运行期会静默
		// 忽略这些字段，用户以为已加密。开了 tls 则构造期加载证书，
		// 路径/配对错误立即暴露。
		if !m.TLS && (m.TLSCA != "" || m.TLSCert != "" || m.TLSKey != "" || m.TLSServerName != "") {
			return errors.New("northbound.mqtt.tlsCA/tlsCert/tlsKey/tlsServerName require tls=true")
		}
		if m.TLS {
			if _, err := tlscert.ClientConfig(tlscert.ClientOptions{
				CAFile:     m.TLSCA,
				CertFile:   m.TLSCert,
				KeyFile:    m.TLSKey,
				ServerName: m.TLSServerName,
			}); err != nil {
				return fmt.Errorf("northbound.mqtt.tls: %w", err)
			}
		}
	}

	o := f.Northbound.OPCUA
	if o.Enabled {
		if o.Listen == "" {
			return errors.New("northbound.opcua.listen required when opcua.enabled")
		}
		// 端口冲突在这里拦一次：等到 Listen 失败只会得到一句
		// "address already in use"，运维还得自己去猜是谁占了。
		if listenConflicts(o.Listen, f.Server.Listen) {
			return fmt.Errorf("northbound.opcua.listen %q conflicts with server.listen", o.Listen)
		}
		for _, s := range f.Slaves {
			if listenConflicts(o.Listen, s.Listen) {
				return fmt.Errorf("northbound.opcua.listen %q conflicts with slave %q", o.Listen, s.ID)
			}
		}
		// 只做 None/None + 匿名。配置里写 true 之外的组合必须显式失败：
		// 悄悄降级成「无加密」是最危险的一种「兼容」。
		if !o.AllowAnon {
			return errors.New("northbound.opcua.allowAnonymous must be true: only anonymous access is supported")
		}
		if !strings.EqualFold(o.Policy, "None") {
			return fmt.Errorf("northbound.opcua.policy %q: only \"None\" is supported", o.Policy)
		}
		if o.MaxClients < 0 || o.MaxClients > 1024 {
			return fmt.Errorf("northbound.opcua.maxClients %d out of range 0..1024", o.MaxClients)
		}
	}
	return nil
}

// validateSparkplugLevel 校验 Sparkplug 主题里的一个命名层级。
//
// 这一层是 MQTT 主题的一部分，`/`、`+`、`#` 会改变主题结构；空串会让
// 主题少一段。三者都不会在本机报错，只会在对端「安静地收不到」。
func validateSparkplugLevel(field, v string) error {
	if v == "" {
		return fmt.Errorf("northbound.mqtt.%s required when format is sparkplug-b", field)
	}
	if strings.ContainsAny(v, "/+#") {
		return fmt.Errorf("northbound.mqtt.%s %q must not contain / + #", field, v)
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7F {
			return fmt.Errorf("northbound.mqtt.%s %q contains control characters", field, v)
		}
	}
	return nil
}

// listenConflicts 判断两个监听地址是否必然冲突。
//
// 只做保守判断：端口为 0（随机分配）永远不算冲突；端口相同且主机相同
// 或任一是通配地址时才算。宁可漏报也不要误报——把合法配置拦下来，
// 运维只能去改端口，问题反而被掩盖。
func listenConflicts(a, b string) bool {
	ha, pa, errA := net.SplitHostPort(a)
	hb, pb, errB := net.SplitHostPort(b)
	if errA != nil || errB != nil {
		return a == b
	}
	if pa != pb || pa == "0" || pa == "" {
		return false
	}
	wild := func(h string) bool { return h == "" || h == "0.0.0.0" || h == "::" || h == "[::]" }
	return ha == hb || wild(ha) || wild(hb)
}

// Canonical 输出确定性 JSON，作为版本哈希的输入。
//
// cluster 块被**排除**在版本之外：它是节点本地启动参数（nodeId/listen/
// dataDir/bootstrap），不属于集群共享配置。若纳入哈希：
//   - 同一份逻辑配置在各节点会算出不同版本（nodeId 必然不同），
//     「全集群同一个配置版本」这个可核对的契约就没了；
//   - 节点身份会被写进版本号、快照文件名与 /api/v1/config 的对外响应。
//
// 排除它不会让存量配置哈希漂移：未启用集群时该字段本来就是 nil（omitempty）。
func (f *File) Canonical() ([]byte, error) {
	cp := *f
	cp.Cluster = nil
	b, err := json.MarshalIndent(&cp, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// MarshalFull 输出包含节点本地块的完整 JSON，用于落盘与版本快照。
//
// 与 Canonical 的分工：Canonical 是「全集群共享内容」的哈希输入；MarshalFull
// 是「本节点完整配置」的持久化形式。写盘用后者，否则每次配置应用都会把本地
// cluster 块从配置文件里抹掉（重启后集群身份丢失）。
func (f *File) MarshalFull() ([]byte, error) {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// VersionOf 计算配置版本（sha256 前缀形式）。
func VersionOf(canonical []byte) string {
	sum := sha256.Sum256(canonical)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ---------------------------------------------------------------------------
// 版本与状态
// ---------------------------------------------------------------------------

// State 是版本状态文件的内容（对应 docs/03-product/02-architecture.md §7）。
type State struct {
	CurrentVersion string    `json:"currentVersion"`
	DesiredVersion string    `json:"desiredVersion"`
	Source         string    `json:"source"`
	Action         string    `json:"action"`
	Status         string    `json:"status"`
	BackupFile     string    `json:"backupFile,omitempty"`
	RollbackCount  int       `json:"rollbackCount"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// VersionInfo 是版本列表中的一项。
type VersionInfo struct {
	Version string    `json:"version"`
	Time    time.Time `json:"time"`
	Size    int64     `json:"size"`
	Current bool      `json:"current"`
	Source  string    `json:"source,omitempty"`
	Action  string    `json:"action,omitempty"`
}

// ChangeSummary 是应用配置时的影响面统计。
type ChangeSummary struct {
	ChannelsAdded   int `json:"channelsAdded"`
	ChannelsRemoved int `json:"channelsRemoved"`
	DevicesAdded    int `json:"devicesAdded"`
	DevicesModified int `json:"devicesModified"`
	DevicesRemoved  int `json:"devicesRemoved"`
	PointsAdded     int `json:"pointsAdded"`
	PointsModified  int `json:"pointsModified"`
	PointsRemoved   int `json:"pointsRemoved"`
}

// ApplyResult 是应用/回滚的结果。
type ApplyResult struct {
	Version    string        `json:"version"`
	Previous   string        `json:"previous,omitempty"`
	Applied    bool          `json:"applied"`
	Changed    ChangeSummary `json:"changed"`
	Restarted  []string      `json:"restartedDevices"`
	DurationMs int64         `json:"durationMs"`
}

// Diff 是两个版本之间的差异。
type Diff struct {
	From            string   `json:"from"`
	To              string   `json:"to"`
	ChannelsAdded   []string `json:"channelsAdded,omitempty"`
	ChannelsRemoved []string `json:"channelsRemoved,omitempty"`
	DevicesAdded    []string `json:"devicesAdded,omitempty"`
	DevicesRemoved  []string `json:"devicesRemoved,omitempty"`
	DevicesModified []string `json:"devicesModified,omitempty"`
	PointsAdded     int      `json:"pointsAdded"`
	PointsRemoved   int      `json:"pointsRemoved"`
	PointsModified  int      `json:"pointsModified"`
}

// ---------------------------------------------------------------------------
// Manager
// ---------------------------------------------------------------------------

// Manager 管理一份「当前生效」配置及其历史快照。
type Manager struct {
	path      string
	statePath string
	snapDir   string

	mu      sync.Mutex
	current *File
	// raw 是落盘原文（含节点本地 cluster 块）。回滚/失败恢复用的就是它，
	// 不能用 Canonical()——后者刻意排除了 cluster 块。
	raw     []byte
	version string
	state   State
	// kek 是配置信封加密的密钥（AES-256）。nil 表示未启用加密（敏感字段
	// 明文落盘，向后兼容存量配置）。由 SetKEK 注入，来源见 cmd/uic/main.go
	// （环境变量 UIC_CONFIG_KEK 或派生自 server.token）。
	kek []byte
}

// SetKEK 注入信封加密密钥。传入 nil 或长度非 32 字节的密钥会禁用加密（敏感
// 字段回退明文，向后兼容）。调用后下一次 Apply/loadVersion 即生效。
//
// 副作用：注入 KEK 后，若 current 配置里的通道凭据是密文（enc:v1: 前缀），
// 立即解密还原成明文——因为 Open 在 KEK 注入前完成，启动时 current 里的密文
// 还没解开。这样驱动从 Current() 拿到的密码是明文，能直接用于 CONNECT。
func (m *Manager) SetKEK(kek []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(kek) == envelope.KEKSize {
		m.kek = make([]byte, envelope.KEKSize)
		copy(m.kek, kek)
		// 注入后立即解密 current（Open 时 KEK 未注入，密文还没解开）。
		if m.current != nil {
			_ = m.decryptChannelSecretsLocked(m.current)
		}
	} else {
		m.kek = nil
	}
}

// controlPayloadTag 是控制面载荷加密的域分离标签。
//
// 为什么需要：同一条 KEK 既加密配置字段（enc:v1:），又加密 raft 日志/快照。
// 加一个固定标签，避免「把某个字段密文当载荷塞进来」时被当作合法明文继续解。
// 解密后标签必须原样存在，否则按解密失败处理（fail-closed）。
const controlPayloadTag = "uic:control:v1\n"

// SealControlPayload 用配置 KEK 加密一份控制面载荷（raft 日志条目、状态机
// 快照）。
//
// 存在的理由：集群模式下 ApplyConfig 会把 canonical 配置（含链路口令明文）
// 作为 raft 命令提交，而 raft 日志与快照会落在每个节点的磁盘上、并经明文
// TCP 在节点间复制。不加密等于把配置文件里的凭据绕过信封加密，又写进了
// 另一份（bbolt 日志 / raft 快照）明文文件。
//
// 未注入 KEK 时返回 (plain, false, nil)——与配置文件「无 KEK 即明文落盘」
// 保持同一姿势，不假装加密。调用方必须把 sealed 一并传给接收端。
func (m *Manager) SealControlPayload(plain []byte) (out []byte, sealed bool, err error) {
	m.mu.Lock()
	kek := m.kek
	m.mu.Unlock()
	if kek == nil {
		return plain, false, nil
	}
	s, err := envelope.Encrypt(kek, controlPayloadTag+string(plain))
	if err != nil {
		return nil, false, fmt.Errorf("config: seal control payload: %w", err)
	}
	return []byte(s), true, nil
}

// OpenControlPayload 解密 SealControlPayload 的输出。
//
// sealed=false 表示发送方没有配置 KEK（载荷本就是明文），原样返回；sealed=true
// 但本机没有 KEK 或 KEK 不匹配时返回错误——绝不能把解不开的载荷当明文用。
func (m *Manager) OpenControlPayload(payload []byte, sealed bool) ([]byte, error) {
	if !sealed {
		return payload, nil
	}
	m.mu.Lock()
	kek := m.kek
	m.mu.Unlock()
	if kek == nil {
		return nil, fmt.Errorf("%w: control payload is sealed but no KEK is configured on this node", envelope.ErrDecrypt)
	}
	s, err := envelope.Decrypt(kek, string(payload))
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(s, controlPayloadTag) {
		return nil, fmt.Errorf("%w: control payload domain tag mismatch", envelope.ErrDecrypt)
	}
	return []byte(strings.TrimPrefix(s, controlPayloadTag)), nil
}

// encryptChannelSecrets 在 Apply 写盘前调用：遍历配置里的通道凭据（MQTT/
// OPC UA 的 Password），用 KEK 加密成 enc:v1: 前缀的密文。未注入 KEK 时
// 跳过（明文落盘，向后兼容）。空串与非密文都加密（非密文包括明文存量配置，
// 首次 Apply 时自动加密迁移）。
func (m *Manager) encryptChannelSecrets(f *File) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.encryptChannelSecretsLocked(f)
}

// encryptChannelSecretsLocked 是 encryptChannelSecrets 的内部版本，假设调用方
// 已持有 m.mu（Apply 在持锁状态下调用它）。
func (m *Manager) encryptChannelSecretsLocked(f *File) error {
	kek := m.kek
	if kek == nil {
		return nil // 未启用加密，明文落盘
	}
	for i := range f.Channels {
		pw := f.Channels[i].Password
		if pw == "" {
			continue
		}
		encrypted, err := envelope.Encrypt(kek, pw)
		if err != nil {
			return fmt.Errorf("config: encrypt channel %q password: %w", f.Channels[i].ID, err)
		}
		f.Channels[i].Password = encrypted
	}
	return nil
}

// decryptChannelSecrets 在 loadVersion/Current 读盘后调用：遍历配置里的通道
// 凭据，解密 enc:v1: 前缀的密文还原成明文。未注入 KEK 时跳过（原样返回，
// 向后兼容）。解密失败（篡改/KEK 不匹配）返回 error，调用方 fail-closed，
// 绝不放行「当作空密码继续用」。
func (m *Manager) decryptChannelSecrets(f *File) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.decryptChannelSecretsLocked(f)
}

// decryptChannelSecretsLocked 是 decryptChannelSecrets 的内部版本，假设调用方
// 已持有 m.mu（避免 SetKEK 持锁时重入死锁）。
func (m *Manager) decryptChannelSecretsLocked(f *File) error {
	kek := m.kek
	if kek == nil {
		return nil // 未注入 KEK，原样返回（明文配置）
	}
	for i := range f.Channels {
		pw := f.Channels[i].Password
		if pw == "" {
			continue
		}
		decrypted, err := envelope.Decrypt(kek, pw)
		if err != nil {
			return fmt.Errorf("config: decrypt channel %q password: %w", f.Channels[i].ID, err)
		}
		f.Channels[i].Password = decrypted
	}
	return nil
}

// Open 加载配置并初始化版本目录。dataDir 为空时使用配置文件所在目录。
func Open(path, dataDir string) (*Manager, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	// 配置正文用后清零：未注入 KEK 时配置文件里的通道凭据是明文（向后兼容），
	// 注入 KEK 后是密文——两种都不该在解析完成后继续以整份字节驻留在堆上
	// （等保剩余信息保护：敏感信息用后清除）。后续逻辑只用解析出来的 f 与
	// 重新封装的 full，不再读 raw。
	defer wipe(raw)
	var f File
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}
	if err := f.Validate(); err != nil {
		return nil, fmt.Errorf("config: invalid: %w", err)
	}
	canonical, err := f.Canonical()
	if err != nil {
		return nil, err
	}
	full, err := f.MarshalFull()
	if err != nil {
		return nil, err
	}
	if dataDir == "" {
		dataDir = filepath.Dir(path)
	}
	m := &Manager{
		path:      path,
		statePath: filepath.Join(dataDir, "config.state.json"),
		snapDir:   filepath.Join(dataDir, "snapshots"),
		current:   &f,
		raw:       full,
		version:   VersionOf(canonical),
	}
	if err := os.MkdirAll(m.snapDir, 0o755); err != nil {
		return nil, fmt.Errorf("config: mkdir snapshots: %w", err)
	}
	if err := m.loadState(); err != nil {
		return nil, err
	}
	// 当前配置也必须有一份快照，否则回滚列表里看不到它。
	if err := m.writeSnapshot(m.version, full); err != nil {
		return nil, err
	}
	m.state.CurrentVersion = m.version
	m.state.DesiredVersion = m.version
	if m.state.Status == "" {
		m.state.Status = "applied"
	}
	if m.state.Source == "" {
		m.state.Source = "local"
	}
	m.state.UpdatedAt = time.Now().UTC()
	if err := m.saveState(); err != nil {
		return nil, err
	}
	return m, nil
}

// wipe 是包内清零的接缝。真实实现是 secret.Wipe；测试里替换为 spyWipe，
// 用来断言「配置文件正文在解析完成后确实被清零」。清零本身不可观察，只能
// 通过它留下的痕迹（被清空的缓冲内容）证明它发生过。
var wipe = isecret.Wipe

// Path 返回配置文件路径。
func (m *Manager) Path() string { return m.path }

// Current 返回当前生效配置。调用方不得修改返回值。
func (m *Manager) Current() *File {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current
}

// Version 返回当前版本。
func (m *Manager) Version() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.version
}

// State 返回版本状态快照。
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// Validate 校验一份候选配置（不应用）。
func (m *Manager) Validate(f *File) error {
	return f.Validate()
}

// Apply 校验并应用一份配置。相同内容不重复应用（幂等）。
//
// cluster 块是节点本地启动参数，**不从入参继承**：无论配置来自 API、回滚快照
// 还是共识日志（可能带着另一个节点的 nodeId/listen），落盘与生效的都是本机
// 原来的 cluster 块。集群拓扑只能改本地配置文件并重启，运行期 Apply 改不动它。
func (m *Manager) Apply(f *File, source string) (ApplyResult, error) {
	start := time.Now()
	if source == "" {
		source = "api"
	}
	m.mu.Lock()
	localCluster := m.current.Cluster
	m.mu.Unlock()
	if localCluster != nil {
		f = DeepCopy(f)
		cp := *localCluster
		f.Cluster = &cp
	}
	if err := f.Validate(); err != nil {
		return ApplyResult{}, err
	}
	// 提前算好「变更前」的版本号：Apply 内部会更新 m.current，等返回后再
	// 取就拿到新值了。
	beforeVersion, _ := m.currentVersion()
	canonical, err := f.Canonical()
	if err != nil {
		return ApplyResult{}, err
	}
	full, err := f.MarshalFull()
	if err != nil {
		return ApplyResult{}, err
	}
	// 信封加密：写盘前把通道凭据（MQTT/OPC UA 密码）加密成 enc:v1: 密文。
	// canonical 已在上面用明文算好，version 哈希不受加密影响；落盘与快照用
	// 加密后的 full，运行时从快照解密还原明文给驱动使用。未注入 KEK 时
	// 跳过（明文落盘，向后兼容）。
	encryptFull := full
	if m.kek != nil {
		encF := DeepCopy(f)
		if err := m.encryptChannelSecrets(encF); err != nil {
			return ApplyResult{}, err
		}
		encryptFull, err = encF.MarshalFull()
		if err != nil {
			return ApplyResult{}, err
		}
	}
	version := VersionOf(canonical)

	m.mu.Lock()
	defer m.mu.Unlock()

	if version == m.version {
		return ApplyResult{
			Version: version, Previous: beforeVersion, Applied: false,
			DurationMs: time.Since(start).Milliseconds(),
		}, nil
	}

	prevVersion := m.version
	prevRaw := m.raw
	summary := summarize(m.current, f)

	// 1. 备份当前版本（快照本身即备份）。
	if err := m.writeSnapshot(prevVersion, prevRaw); err != nil {
		return ApplyResult{}, fmt.Errorf("config: backup: %w", err)
	}
	// 2. 原子写入新配置（完整内容，含本地 cluster 块，通道凭据已加密）。
	if err := atomicWrite(m.path, encryptFull); err != nil {
		return ApplyResult{}, fmt.Errorf("config: write: %w", err)
	}
	// 3. 写新版本快照（也用加密后的内容，与落盘一致；回滚读快照后解密）。
	if err := m.writeSnapshot(version, encryptFull); err != nil {
		_ = atomicWrite(m.path, prevRaw)
		return ApplyResult{}, fmt.Errorf("config: snapshot: %w", err)
	}
	// 4. 更新状态；失败则恢复原配置。
	next := State{
		CurrentVersion: version,
		DesiredVersion: version,
		Source:         source,
		Action:         "apply",
		Status:         "applied",
		BackupFile:     m.snapshotPath(prevVersion),
		RollbackCount:  m.state.RollbackCount,
		UpdatedAt:      time.Now().UTC(),
	}
	prevState := m.state
	m.state = next
	if err := m.saveState(); err != nil {
		m.state = prevState
		_ = atomicWrite(m.path, prevRaw)
		return ApplyResult{}, fmt.Errorf("config: state: %w", err)
	}

	m.current = f
	m.raw = encryptFull // 内存 raw 与落盘一致（加密后），供下次 Apply 备份与回滚恢复
	m.version = version
	_ = m.prune(50)

	return ApplyResult{
		Version: version, Previous: prevVersion, Applied: true,
		Changed: summary, DurationMs: time.Since(start).Milliseconds(),
	}, nil
}

// currentVersion 返回当前生效配置的内容哈希版本。
// Apply 用它判断「这次提交是否真的改了东西」。配置管理器不导出 m.mu，
// 所以在这里包一层。
func (m *Manager) currentVersion() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.version, nil
}

// Rollback 回滚到指定版本。回滚本身产生一个新版本（内容等于目标版本）。
func (m *Manager) Rollback(version string) (ApplyResult, error) {
	f, err := m.loadVersion(version)
	if err != nil {
		return ApplyResult{}, err
	}
	res, err := m.Apply(f, "rollback")
	if err != nil {
		return res, err
	}
	m.mu.Lock()
	m.state.Action = "rollback"
	m.state.RollbackCount++
	m.state.Status = "rolled_back"
	m.state.UpdatedAt = time.Now().UTC()
	if err := m.saveState(); err != nil {
		m.mu.Unlock()
		return res, err
	}
	m.mu.Unlock()
	return res, nil
}

// Versions 返回历史版本（时间倒序，当前版本标记 Current）。
func (m *Manager) Versions() []VersionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	ents, err := os.ReadDir(m.snapDir)
	if err != nil {
		return nil
	}
	out := make([]VersionInfo, 0, len(ents))
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "v-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		ver := "sha256:" + strings.TrimSuffix(strings.TrimPrefix(e.Name(), "v-"), ".json")
		vi := VersionInfo{
			Version: ver, Time: info.ModTime().UTC(), Size: info.Size(),
			Current: ver == m.version,
		}
		if ver == m.version {
			vi.Source = m.state.Source
			vi.Action = m.state.Action
		}
		out = append(out, vi)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out
}

// VersionConfig 读取指定版本的内容。
func (m *Manager) VersionConfig(version string) (*File, error) {
	f, err := m.loadVersion(version)
	return f, err
}

// DescribeInfo 是站点侧配置的只读描述，供中心管理平面做「配置下发」决策。
//
// 它刻意不含配置正文——正文走 GET /config（脱敏后的完整 canonical JSON）。
// 这里只给中心「比对与预览」所需的最小集合：当前配置哈希（中心与目标哈希
// 比对，相同则跳过下发）、站点与实例身份、契约版本、以及本次下发的影响面
// 统计（设备/点位/通道数，中心据此预估 500 台设备批量下发的规模与分组）。
type DescribeInfo struct {
	// ConfigVersion 是当前生效配置的版本哈希（sha256 前缀形式）。它是
	// VersionOf(Canonical()) 的结果，排除 cluster 块：中心下发的配置面向全
	// 集群共享内容，与节点的本地集群身份无关，比对哈希时也必须排除它。
	ConfigVersion string `json:"configVersion"`
	// Site 是站点标识。
	Site string `json:"site"`
	// Devices/Points/Channels 是配置影响面计数（下发会重建的设备规模）。
	Devices  int `json:"devices"`
	Points   int `json:"points"`
	Channels int `json:"channels"`
}

// Describe 返回当前生效配置的只读描述。
func (m *Manager) Describe() DescribeInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	f := m.current
	points := 0
	for i := range f.Devices {
		points += len(f.Devices[i].Points)
	}
	return DescribeInfo{
		ConfigVersion: m.version,
		Site:          f.Site,
		Devices:       len(f.Devices),
		Points:        points,
		Channels:      len(f.Channels),
	}
}

// Diff 计算两个版本的差异；from/to 为空时表示当前版本。
func (m *Manager) Diff(from, to string) (Diff, error) {
	m.mu.Lock()
	cur := m.current
	curVer := m.version
	m.mu.Unlock()

	var a, b *File
	var err error
	if from == "" || from == curVer {
		a = cur
		from = curVer
	} else if a, err = m.VersionConfig(from); err != nil {
		return Diff{}, err
	}
	if to == "" || to == curVer {
		b = cur
		to = curVer
	} else if b, err = m.VersionConfig(to); err != nil {
		return Diff{}, err
	}
	return computeDiff(a, b, from, to), nil
}

// loadVersion 读取并校验指定版本的内容。
//
// 刻意不返回原始字节：快照正文里带通道凭据（未注入 KEK 时是明文），把它交给
// 调用方只会多一份不易追踪的副本——两个调用方（Rollback / VersionConfig）都
// 不需要它。版本哈希校验在本函数内完成后，正文缓冲立即清零（等保剩余信息
// 保护：敏感信息用后清除）。
func (m *Manager) loadVersion(version string) (*File, error) {
	if version == "" {
		return nil, ErrVersionNotFound
	}
	// 版本号是外部输入（HTTP 路径 /api/v1/config/versions/{id}、配置下发 body），
	// 且最终拼进快照文件路径（snapshotPath 的 "v-"+id+".json"）。`filepath.Join`
	// 会 Clean 掉 `v-` 段与随后的 `..`，故 `../../../x` 一类可逃出 snapDir 去读
	// 任意 `*.json`。虽然随后的 `VersionOf(raw) != version` 哈希绑定能挡住内容
	// 泄漏（内容哈希不可能等于一个路径串），但那是"读完之后"的防线——这里先按
	// 严格格式拒绝（sha256: + 64 位小写十六进制），连文件都不碰。
	if !validVersionID(version) {
		return nil, fmt.Errorf("%w: %s", ErrVersionNotFound, version)
	}
	p := m.snapshotPath(version)
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// 「版本不存在」是客户端错误（404），不是应用失败（422）：
			// 上层据此区分「你给错了版本号」与「配置本身有问题」。
			return nil, fmt.Errorf("%w: %s", ErrVersionNotFound, version)
		}
		return nil, fmt.Errorf("config: version %s: %w", version, err)
	}
	defer wipe(raw)
	var f File
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("config: version %s: %w", version, err)
	}
	// 信封解密：快照里的通道凭据是加密的（enc:v1: 前缀），读盘后解密还原成
	// 明文给调用方（Rollback 用）。未注入 KEK 时跳过（原样返回，明文配置）。
	if err := m.decryptChannelSecrets(&f); err != nil {
		return nil, fmt.Errorf("config: version %s: %w", version, err)
	}
	if VersionOf(raw) != version {
		return nil, fmt.Errorf("config: version %s: snapshot content hash mismatch", version)
	}
	if err := f.Validate(); err != nil {
		return nil, fmt.Errorf("config: version %s invalid: %w", version, err)
	}
	return &f, nil
}

func (m *Manager) snapshotPath(version string) string {
	return filepath.Join(m.snapDir, "v-"+strings.TrimPrefix(version, "sha256:")+".json")
}

// validVersionID 要求版本号严格形如 "sha256:" + 64 位小写十六进制，
// 与 VersionOf 的输出格式一致。它是 loadVersion 处理外部输入的第一道闸：
// 含 `/`、`\`、`..` 或任意非十六进制的版本号一律拒绝，杜绝路径穿越。
func validVersionID(v string) bool {
	const prefix = "sha256:"
	if !strings.HasPrefix(v, prefix) || len(v) != len(prefix)+64 {
		return false
	}
	for i := len(prefix); i < len(v); i++ {
		c := v[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (m *Manager) writeSnapshot(version string, raw []byte) error {
	p := m.snapshotPath(version)
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	return atomicWrite(p, raw)
}

func (m *Manager) prune(keep int) error {
	if keep <= 0 {
		keep = 50
	}
	ents, err := os.ReadDir(m.snapDir)
	if err != nil {
		return err
	}
	type item struct {
		name string
		mod  time.Time
	}
	items := make([]item, 0, len(ents))
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "v-") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		items = append(items, item{e.Name(), info.ModTime()})
	}
	if len(items) <= keep {
		return nil
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mod.After(items[j].mod) })
	for _, it := range items[keep:] {
		if it.name == "v-"+strings.TrimPrefix(m.version, "sha256:")+".json" {
			continue
		}
		_ = os.Remove(filepath.Join(m.snapDir, it.name))
	}
	return nil
}

func (m *Manager) loadState() error {
	b, err := os.ReadFile(m.statePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("config: read state: %w", err)
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		// 状态文件损坏不是致命错误：重建即可，配置本身仍然可信。
		return nil
	}
	m.state = st
	return nil
}

func (m *Manager) saveState() error {
	b, err := json.MarshalIndent(m.state, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(m.statePath, append(b, '\n'))
}

// ---------------------------------------------------------------------------
// 差异计算
// ---------------------------------------------------------------------------

func summarize(a, b *File) ChangeSummary {
	d := computeDiff(a, b, "", "")
	return ChangeSummary{
		ChannelsAdded: len(d.ChannelsAdded), ChannelsRemoved: len(d.ChannelsRemoved),
		DevicesAdded: len(d.DevicesAdded), DevicesModified: len(d.DevicesModified),
		DevicesRemoved: len(d.DevicesRemoved),
		PointsAdded:    d.PointsAdded, PointsModified: d.PointsModified, PointsRemoved: d.PointsRemoved,
	}
}

func computeDiff(a, b *File, from, to string) Diff {
	d := Diff{From: from, To: to}
	if a == nil || b == nil {
		return d
	}
	ac := map[string]model.Channel{}
	for _, c := range a.Channels {
		ac[c.ID] = c
	}
	bc := map[string]model.Channel{}
	for _, c := range b.Channels {
		bc[c.ID] = c
	}
	for id := range bc {
		if _, ok := ac[id]; !ok {
			d.ChannelsAdded = append(d.ChannelsAdded, id)
		}
	}
	for id := range ac {
		if _, ok := bc[id]; !ok {
			d.ChannelsRemoved = append(d.ChannelsRemoved, id)
		}
	}

	ad := map[string]model.Device{}
	for _, x := range a.Devices {
		ad[x.ID] = x
	}
	bd := map[string]model.Device{}
	for _, x := range b.Devices {
		bd[x.ID] = x
	}
	for id, nb := range bd {
		oa, ok := ad[id]
		if !ok {
			d.DevicesAdded = append(d.DevicesAdded, id)
			d.PointsAdded += len(nb.Points)
			continue
		}
		ja, _ := json.Marshal(oa)
		jb, _ := json.Marshal(nb)
		if string(ja) != string(jb) {
			d.DevicesModified = append(d.DevicesModified, id)
			pa, pb := pointMap(oa), pointMap(nb)
			for pid := range pb {
				if old, ok := pa[pid]; !ok {
					d.PointsAdded++
				} else if old != pb[pid] {
					d.PointsModified++
				}
			}
			for pid := range pa {
				if _, ok := pb[pid]; !ok {
					d.PointsRemoved++
				}
			}
		}
	}
	for id := range ad {
		if _, ok := bd[id]; !ok {
			d.DevicesRemoved = append(d.DevicesRemoved, id)
			d.PointsRemoved += len(ad[id].Points)
		}
	}
	sort.Strings(d.ChannelsAdded)
	sort.Strings(d.ChannelsRemoved)
	sort.Strings(d.DevicesAdded)
	sort.Strings(d.DevicesRemoved)
	sort.Strings(d.DevicesModified)
	return d
}

func pointMap(d model.Device) map[string]string {
	out := make(map[string]string, len(d.Points))
	for _, p := range d.Points {
		b, _ := json.Marshal(p)
		out[p.ID] = string(b)
	}
	return out
}

// ---------------------------------------------------------------------------
// 原子写
// ---------------------------------------------------------------------------

func atomicWrite(path string, data []byte) error {
	return WriteFile(path, data, 0o600)
}

// WriteFile 原子地写入文件：先写同目录临时文件、fsync，再 rename。
//
// 配置文件与点表都是「写坏就等于没配」的东西，不能出现半截文件。权限
// 默认由调用方给定（配置文件习惯用 0600，因为里面可能有凭据明文）。
func WriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".uic-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// hasString 判断切片是否包含目标值。用于「驱动声明的能力集合」这类小集合
// 的成员判断；不引 slices 是为了让调用点读起来就是「声明里有没有」。
func hasString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
