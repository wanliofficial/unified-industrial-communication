package driverproc

// host.go 是主进程侧：把「一个协议 = 一个独立子进程」的模型包装成标准库的
// driver.Driver / driver.Conn，让 runtime 采集层零改动（它只认 driver.Get 返回的
// Driver，不关心这个 Driver 背后是同进程实现还是子进程）。
//
// 生命周期（对应「主进程托管子进程 + 监督重启」的决策）：
//   1. 配置给某通道配了 ext 块（`Channel.Ext`），协议即子进程实现的驱动 ID → host 拉起子进程。
//   2. 握手：host 发 Hello，guest 回 Hello；ProtocolVersion 不等即拒绝（fail-closed）。
//   3. 子进程崩溃/退出：host 探测到进程结束 → 标记该子进程所有 Conn 失效 → 下一次
//      Open/Read 走「重启」路径重新拉起。崩溃只影响走这个子进程的设备，主采集循环
//      其余设备照常（验收标准「进程外驱动故障不影响主进程」）。
//   4. 重启退避：连续崩溃用指数退避，避免「拉起→秒崩→再拉起」的崩溃循环烧 CPU。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/rpc"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"uic/internal/driver"
)

// Options 配置一个进程外驱动宿主。
type Options struct {
	// Command 是拉起子进程的可执行命令（argv[0] + args）。通常由配置里的
	// exec 块给出：binary 路径 + 参数（如 "-driverproc"）。
	Command []string
	// ProtocolID 是子进程实现的驱动 ID（握手时校验）。
	ProtocolID string
	// Env 是额外传给子进程的环境变量（可空）。
	Env []string
	// Dir 是子进程工作目录（可空=继承）。
	Dir string
	// SHA256 是子进程可执行文件的期望 sha256 十六进制摘要。非空则执行前逐字节
	// 核验（常量时间比对），不符拒绝拉起。与 PubKey 互斥。
	SHA256 string
	// PubKey 是 ed25519 公钥十六进制；非空则要求 detached 签名验签（见 SigFile）。
	PubKey string
	// SigFile 是 detached 签名文件路径（相对 Dir 或绝对）。与 PubKey 成对。
	SigFile string
	// Manifest 是驱动包清单路径（相对 Dir 或绝对）。非空时改用「清单验签 +
	// 清单声明的摘要」校验：ManifestSig 给出清单的 detached 签名（空则用
	// <Manifest>.sig），PubKey 是信任根；此时 SHA256/SigFile 必须为空（配置期
	// 已保证互斥）。清单还声明 driverId/协议契约版本/平台/主机版本区间，
	// 在 fork/exec 前一次性核验。见 internal/driverpkg。
	Manifest string
	// ManifestSig 是驱动包清单的 detached 签名路径（相对 Dir 或绝对）。空表示
	// 用 <Manifest>.sig。仅当 Manifest 非空时有意义。
	ManifestSig string
	// HostVersion 是主进程版本，用于清单的 minHost/maxHost 兼容性判断。
	// 空或非语义版本（如 dev 构建）时跳过区间检查，其余校验不受影响。
	HostVersion string
	// Network 是 host↔guest 的传输网络："unix"（UDS）| "tcp"（仅回环）| ""（按平台
	// 自动：Windows→tcp、其余→unix）。主要供测试在非 Windows 上强制走 TCP 回退路径。
	Network string
	// Log 是子进程日志（stdout/stderr 转发到此）。可空。
	Log *slog.Logger
	// RestartBackoff 是重启退避基数；0 用默认。
	RestartBackoff time.Duration
	// MaxRestartBackoff 是重启退避的上限；0 用默认（5 分钟）。崩到上限后，崩溃循环
	// 的子进程最多约每 5 分钟被尝试重拉一次，而不是以固定的短间隔无限重拉，避免
	// 「拉起→秒崩→再拉起」持续烧 CPU/刷日志（资源滥用防护）。
	MaxRestartBackoff time.Duration
	// HandshakeTimeout 是握手超时；0 用默认。
	HandshakeTimeout time.Duration
}

// DefaultRestartBackoff 是重启退避基数。
const DefaultRestartBackoff = 500 * time.Millisecond

// DefaultMaxRestartBackoff 是重启退避上限：崩溃循环最多约 12 次/小时。
const DefaultMaxRestartBackoff = 5 * time.Minute

// DefaultHandshakeTimeout 是握手超时。
const DefaultHandshakeTimeout = 5 * time.Second

// Host 是一个进程外驱动的宿主：管理子进程生命周期 + 提供 net/rpc 客户端。
//
// 一个 Host 对应一个子进程，可托管多条 host 侧连接（一个子进程服务同协议的多个
// 设备是合理的：子进程内部按设备复用协议栈）。Host 本身并发安全。
type Host struct {
	opt     Options
	protoID string
	log     *slog.Logger
	// id 是本进程内 Host 的唯一序号。socket 路径必须带上它：否则「同协议不同
	// 命令」的两个 Host（例如灰度期间新旧两版驱动）会争用同一个 UDS 文件。
	id uint64
	// network 是解析后的实际传输网络；token 是 TCP 回退路径的连接级共享令牌（hex）。
	network string
	token   string
	// metrics 是子进程埋点的落地目标（由 Adapter.Open 注入的 driver.Metrics）。
	// 为零时埋点丢弃、日志仍落地。
	metrics driver.Metrics

	mu       sync.Mutex
	cmd      *exec.Cmd
	conn     *rpc.Client
	sockPath string
	started  bool
	// 重启退避状态
	crashes   int
	lastCrash time.Time
	backoff   time.Duration
	// 子进程退出时关闭所有 host 侧连接（它们的 ConnID 已随子进程消失）
	onCrash func()
}

// NewHost 构造一个进程外驱动宿主。
func NewHost(opt Options, protocolID string) *Host {
	// Options.ProtocolID 必须与握手用的 protocolID 一致：清单模式的 driverId
	// 绑定（verifyByManifest → driverpkg.Load 的 ExpectedDriverID）用它，握手
	// 的 DriverID 校验用 protoID。两者描述的是同一个东西——通道声明的协议。
	//
	// 生产路径 internal/runtime.extDriverOptions 从不填 Options.ProtocolID，
	// 若不在宿主构造时推导，verifyByManifest 拿到的 ExpectedDriverID 就是空串，
	// driverpkg.Load 会静默跳过 driverId 绑定（`if opt.ExpectedDriverID != ""`）：
	// 一份为某协议签名的清单会被配到别的协议通道上运行，清单模式「签名文件配错
	// 通道即拒绝」的核心防护形同虚设。这里以权威的 protocolID 参数为准。
	opt.ProtocolID = protocolID
	log := opt.Log
	if log == nil {
		log = slog.Default()
	}
	if opt.RestartBackoff <= 0 {
		opt.RestartBackoff = DefaultRestartBackoff
	}
	if opt.MaxRestartBackoff <= 0 {
		opt.MaxRestartBackoff = DefaultMaxRestartBackoff
	}
	// 上限不得低于基数，否则退避会立刻被压到上限（也防运维把两者配反）。
	if opt.MaxRestartBackoff < opt.RestartBackoff {
		opt.MaxRestartBackoff = opt.RestartBackoff
	}
	if opt.HandshakeTimeout <= 0 {
		opt.HandshakeTimeout = DefaultHandshakeTimeout
	}
	return &Host{opt: opt, protoID: protocolID, log: log, id: hostSeq.Add(1),
		network: resolveNetwork(opt.Network)}
}

// hostSeq 给同一进程内的 Host 分配唯一序号（socket 名用）。
var hostSeq atomic.Uint64

// ensureUp 确保子进程在跑且 RPC 就绪；不在则拉起 + 握手。
//
// 并发安全：多个采集器可能在同一时刻首次 Open（各自一条设备 goroutine），用 mu
// 串行化「判断 + 拉起」。连续崩溃按指数退避延迟重拉，避免「拉起→秒崩→再拉起」
// 把 CPU 烧光；退避期间不持锁睡眠，避免挡住别的设备的正常采集。
func (h *Host) ensureUp() error {
	for {
		h.mu.Lock()
		if h.started && h.cmd != nil && h.cmd.Process != nil {
			h.mu.Unlock()
			return nil
		}
		wait := time.Duration(0)
		if !h.lastCrash.IsZero() {
			wait = time.Until(h.lastCrash.Add(h.backoff))
		}
		if wait <= 0 {
			err := h.spawn()
			if err != nil {
				// 拉起失败同样计入退避：二进制路径写错时不要让采集器以全速重试。
				h.crashes++
				h.backoff = backoffFor(h.crashes, h.opt.RestartBackoff, h.opt.MaxRestartBackoff)
				h.lastCrash = time.Now()
			}
			h.mu.Unlock()
			return err
		}
		h.mu.Unlock()
		time.Sleep(wait)
	}
}

// spawn 拉起子进程并完成握手。调用方须持锁。
func (h *Host) spawn() error {
	if len(h.opt.Command) == 0 {
		return errors.New("driverproc: empty command")
	}
	sockPath, err := h.socketPath()
	if err != nil {
		return err
	}
	// 清理上一次可能残留的 socket 文件（子进程崩溃未清理）。
	_ = os.Remove(sockPath)

	cmd := exec.Command(h.opt.Command[0], h.opt.Command[1:]...)
	cmd.Dir = h.opt.Dir
	// 执行前二进制校验：在 fork/exec 之前对将要运行的可执行文件做验签/摘要核验。
	// 这是「信任根落在执行前」的落点——即便 PATH 被污染、或二进制被替换，也要在
	// 真正运行它之前拦下，而不是等子进程跑起来再发现版本不对。校验失败直接返回，
	// 不产生半开的监督状态（cmd 尚未 Start）。
	if err := verifyBinary(cmd.Path, h.opt); err != nil {
		return err
	}
	// 子进程环境：必须从 os.Environ() 起手。cmd.Env 一旦非 nil，Go 就不再继承
	// 父进程环境——只写 UIC_DRIVERPROC_SOCK 会让子进程丢掉 PATH/HOME 等，连
	// 动态库解析都可能失败。
	env := append(os.Environ(), h.opt.Env...)
	env = append(env, EnvNet+"="+h.network)
	if h.network == NetworkTCP {
		// TCP 回退：经会合文件把「实际监听地址」告知 child，令牌做连接级鉴权。
		token, terr := newToken()
		if terr != nil {
			return terr
		}
		h.token = token
		env = append(env, EnvAddrFile+"="+sockPath, EnvToken+"="+token)
	} else {
		env = append(env, EnvSock+"="+sockPath)
	}
	cmd.Env = env
	// stdout/stderr 合流转发到父进程 stderr：子进程日志与主进程日志在同一处，
	// 排障不用翻两份文件。用互斥写避免两路并发写交错成花屏。
	lw := &lockedWriter{w: os.Stderr}
	cmd.Stdout = lw
	cmd.Stderr = lw

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("driverproc: start subprocess: %w", err)
	}
	h.log.Info("driverproc_spawned", "proto", h.protoID, "pid", cmd.Process.Pid, "sock", sockPath)

	// 后台回收子进程，退出即触发崩溃处理（标记失效 + 退避）。
	go func() {
		err := cmd.Wait()
		h.handleExit(cmd, err)
	}()

	// 子进程创建 UDS 需要一点时间，立刻 Dial 常见 "no such file"。带超时重试：
	// 既覆盖慢启动，也保证子进程根本没起来时不会永久阻塞。
	client, err := h.dialRetry(sockPath)
	if err != nil {
		_ = cmd.Process.Kill()
		return fmt.Errorf("driverproc: dial subprocess rpc: %w", err)
	}
	// 握手：版本 + 驱动身份双向校验，不匹配即 fail-closed。
	if err := h.handshake(client); err != nil {
		_ = client.Close()
		_ = cmd.Process.Kill()
		return fmt.Errorf("driverproc: handshake: %w", err)
	}
	h.cmd = cmd
	h.conn = client
	h.sockPath = sockPath
	h.started = true
	h.crashes = 0
	h.backoff = 0
	return nil
}

// dialRetry 在 HandshakeTimeout 内反复尝试连接，覆盖子进程的启动延迟。
//
// unix：直接 rpc.Dial 到 UDS 路径。
// tcp：子进程监听 127.0.0.1:0 后把实际地址写入会合文件；这里反复读该文件、dial 到
//
//	读到的地址，并在每条连接开头写共享令牌（服务端会先验令牌再进入 RPC）。
func (h *Host) dialRetry(endpoint string) (*rpc.Client, error) {
	deadline := time.Now().Add(h.opt.HandshakeTimeout)
	var lastErr error
	for {
		client, err := h.dialOnce(endpoint)
		if err == nil {
			return client, nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return nil, lastErr
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// dialOnce 做一次连接尝试（unix 或 tcp 回退）。
func (h *Host) dialOnce(endpoint string) (*rpc.Client, error) {
	if h.network == NetworkTCP {
		raw, err := os.ReadFile(endpoint)
		if err != nil {
			return nil, err // 子进程尚未写出会合地址
		}
		addr := strings.TrimSpace(string(raw))
		if addr == "" {
			return nil, errors.New("driverproc: empty tcp endpoint file")
		}
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			return nil, err
		}
		if err := writeToken(conn, h.token); err != nil {
			_ = conn.Close()
			return nil, err
		}
		return rpc.NewClient(conn), nil
	}
	return rpc.Dial(NetworkUnix, endpoint)
}

// handshake 校验版本与驱动 ID。
func (h *Host) handshake(client *rpc.Client) error {
	var hello Hello
	hello.ProtocolVersion = ProtocolVersion
	hello.DriverID = h.protoID
	var reply Hello
	// 用带超时的 Call，避免子进程起不来时 host 永久阻塞。
	done := make(chan error, 1)
	go func() { done <- client.Call("Service.Handshake", hello, &reply) }()
	select {
	case err := <-done:
		if err != nil {
			return err
		}
	case <-time.After(h.opt.HandshakeTimeout):
		return errors.New("handshake timeout")
	}
	if reply.ProtocolVersion != ProtocolVersion {
		return fmt.Errorf("protocol version mismatch: host %q, guest %q",
			ProtocolVersion, reply.ProtocolVersion)
	}
	// 驱动身份也必须一致：否则「配了 ext:a、子进程跑的是 b」会静默采集错协议，
	// 表现成「地址全错但链路正常」，是最难查的一类事故。
	if reply.DriverID != h.protoID {
		return fmt.Errorf("driver id mismatch: host expects %q, guest reports %q",
			h.protoID, reply.DriverID)
	}
	return nil
}

// handleExit 处理子进程退出：清状态 + 记录崩溃退避 + 关闭 RPC。
//
// 传入 cmd 而不是读 h.cmd：若该进程退出时宿主已经拉起了一个新子进程，用旧指针
// 去清 h.cmd 会把新进程「误杀」在状态里。按 cmd 身份比对，只清理自己那一个。
func (h *Host) handleExit(cmd *exec.Cmd, waitErr error) {
	h.mu.Lock()
	if !h.started || h.cmd != cmd {
		h.mu.Unlock()
		return
	}
	h.started = false
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	if h.conn != nil {
		_ = h.conn.Close()
		h.conn = nil
	}
	h.cmd = nil
	sock := h.sockPath
	h.sockPath = ""
	// 崩溃计数 + 指数退避（逐次翻倍，直到 MaxRestartBackoff 上限）。
	h.crashes++
	h.backoff = backoffFor(h.crashes, h.opt.RestartBackoff, h.opt.MaxRestartBackoff)
	h.lastCrash = time.Now()
	onCrash := h.onCrash
	h.mu.Unlock()

	if sock != "" {
		_ = os.Remove(sock)
	}
	h.log.Warn("driverproc_subprocess_exited", "proto", h.protoID, "pid", pid,
		"crashes", h.crashes, "err", errText(waitErr))
	if onCrash != nil {
		onCrash()
	}
}

// call 在子进程在跑的前提下发起一次 RPC，ctx 取消/超时即返回，shutdown 错误触发
// 重启标记。
//
// 为什么自己用 client.Go 而不是 client.Call：net/rpc 的 Call 不接 context，子进程
// 卡死时一次调用会永久阻塞采集 goroutine。这里把 ctx 的取消/超时接进来——采集层
// 给每次读写的 deadline 因此能穿透进程边界。取消后遗留的应答由 net/rpc 按 seq 丢弃，
// 不会污染下一次调用。
func (h *Host) call(ctx context.Context, method string, args any, reply any) error {
	h.mu.Lock()
	if !h.started || h.conn == nil {
		h.mu.Unlock()
		return errNotUp
	}
	client := h.conn
	h.mu.Unlock()

	call := client.Go(method, args, reply, make(chan *rpc.Call, 1))
	select {
	case <-call.Done:
		if call.Error != nil {
			if isShutdownErr(call.Error) {
				h.requestRestart()
			}
			return call.Error
		}
		// 一次调用成功，说明应答已完整解码：重放随应答搭车的日志与埋点。
		// 收敛在这里而不是各 Adapter 方法里，是为了让「新增一个 RPC 方法」不必
		// 记得再调一次——漏一处就是一批日志静默消失。
		if c, ok := reply.(telemetryCarrier); ok {
			h.replayTelemetry(*c.telemetry())
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// requestRestart 标记子进程需重启（异步，避免持锁时阻塞在 spawn）。
func (h *Host) requestRestart() {
	h.mu.Lock()
	h.started = false
	if h.conn != nil {
		_ = h.conn.Close()
		h.conn = nil
	}
	h.mu.Unlock()
}

// socketPath 返回该 host 专属的传输端点路径：UDS 用 .sock（就是 socket 文件），
// TCP 回退用 .addr（子进程把实际监听地址写进这个会合文件，host 读它来 dial）。
func (h *Host) socketPath() (string, error) {
	dir := os.TempDir()
	ext := ".sock"
	if h.network == NetworkTCP {
		ext = ".addr"
	}
	name := fmt.Sprintf("uic-driver-%s-%d-%d%s", sanitize(h.protoID), os.Getpid(), h.id, ext)
	return filepath.Join(dir, name), nil
}

// Meta 从子进程取回驱动的元数据（能力声明、传输、地址类型等）。
//
// 走 JSON 而不是 gob：driver.Meta 的 ConfigField.Default 是 any，gob 编码接口值
// 要求双方预先 Register 每一个具体类型，任何一个驱动用了未注册的类型都会在运行期
// 才炸。JSON 对 any 天然宽容，且 Meta 是低频只读数据，多一次序列化无感。
//
// 语义上这是「以子进程为准」：进程外驱动的能力由它自己声明，主进程据此做传输/
// 地址类型校验，而不是让运维在配置里手抄一份可能与实现漂移的能力表。
func (h *Host) Meta() (driver.Meta, error) {
	if err := h.ensureUp(); err != nil {
		return driver.Meta{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), h.opt.HandshakeTimeout)
	defer cancel()
	var res MetaResult
	if err := h.call(ctx, "Service.Meta", MetaArgs{}, &res); err != nil {
		return driver.Meta{}, linkError(err)
	}
	var m driver.Meta
	if err := json.Unmarshal([]byte(res.JSON), &m); err != nil {
		return driver.Meta{}, fmt.Errorf("driverproc: decode meta from %q: %w", h.protoID, err)
	}
	return m, nil
}

// errNotUp 表示子进程当前不在跑。
var errNotUp = errors.New("driverproc: subprocess not running")

// isShutdownErr 判断 RPC 错误是否意味着子进程已消失（连接关闭/EOF）。
func isShutdownErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
		return true
	}
	s := err.Error()
	return contains(s, "connection is shut down") ||
		contains(s, "EOF") ||
		contains(s, "broken pipe")
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func sanitize(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			out = append(out, c)
		} else {
			out = append(out, '_')
		}
	}
	return string(out)
}

// backoffFor 计算第 crashes 次连续崩溃后的重启退避：从 base 起逐次翻倍，直到 max
// 上限。用循环乘法而不是位移，避免大 crashes 时位移溢出成负数；一旦到达上限立即
// 返回，崩溃次数再多也只按 max 的间隔重试（崩溃循环的资源上界）。
func backoffFor(crashes int, base, max time.Duration) time.Duration {
	if base <= 0 {
		base = DefaultRestartBackoff
	}
	if max <= 0 {
		max = DefaultMaxRestartBackoff
	}
	if max < base {
		max = base
	}
	if crashes <= 0 {
		return base
	}
	d := base
	for i := 0; i < crashes; i++ {
		if d >= max {
			return max
		}
		if d > max/2 {
			return max
		}
		d *= 2
	}
	if d > max {
		return max
	}
	return d
}

// Stop 停止宿主：关闭 RPC 连接、杀掉子进程、清理 socket。幂等。
//
// 先把 started 置 false 再杀进程：handleExit 的 goroutine 仍会回收 cmd.Wait，但看到
// started==false 就只回收、不再记一次「崩溃」——主动停止不该被算进退避计数。
func (h *Host) Stop() error {
	h.mu.Lock()
	h.started = false
	conn := h.conn
	cmd := h.cmd
	sock := h.sockPath
	h.conn, h.cmd, h.sockPath = nil, nil, ""
	h.mu.Unlock()

	if conn != nil {
		_ = conn.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if sock != "" {
		_ = os.Remove(sock)
	}
	return nil
}

// EnsureUpForTest 暴露 ensureUp 给同包测试之外的端到端用例（driverproc_test）。
func (h *Host) EnsureUpForTest() error { return h.ensureUp() }

// StopForTest 暴露 Stop，供端到端用例在 Cleanup 里确保子进程被回收。
func (h *Host) StopForTest() error { return h.Stop() }

// KillForTest 直接杀掉子进程，模拟「驱动进程崩溃」。仅供测试使用——生产路径的
// 崩溃来自子进程自身退出，由 cmd.Wait 的 goroutine 自愈。
func (h *Host) KillForTest() {
	h.mu.Lock()
	cmd := h.cmd
	h.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// lockedWriter 把并发写串行化（子进程 stdout/stderr 各由一条 goroutine 拷贝）。
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
