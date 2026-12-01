package driverproc

// guest.go 是子进程侧的 net/rpc 服务：它持有一个真正的 driver.Conn（由第三方驱动
// 进程内的 OpenConfig 创建），把 host 经 UDS 发来的 Read/Write/Probe/Close 调用
// 转发给这个 Conn，再把结果编码回传。子进程崩溃 = host 侧连接断开，主采集循环其余
// 设备不受影响（隔离边界）。

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/rpc"
	"os"
	"sync"
	"time"

	"uic/internal/driver"
)

// Service 是 net/rpc 暴露的服务对象。方法签名必须是 func(args) (result, error)。
type Service struct {
	mu    sync.Mutex
	conns map[string]driver.Conn
	// factory 在 Open 时被调用，产出真正的连接。由 guest main 注入（它知道该用
	// 哪个 driver.Driver）。为 nil 时 Open 返回 internal 错误。
	factory func(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error)
	// driverID / sdkVersion / metaJSON 用于握手与元数据回报，由 guest main 通过
	// SetMeta 设置（它知道子进程实现哪个驱动）。
	driverID   string
	sdkVersion string
	metaJSON   string
	// logLevel 控制 guest 日志详细度。
	log *slog.Logger
	// tel 是驱动日志与埋点的有界缓冲：驱动拿到的 Log/Metrics 写入这里，随每次
	// RPC 应答搭车回传宿主（见 telemetry.go）。
	tel *logBuf
}

// NewService 构造子进程侧服务。factory 通常来自 driver.Get(protocolID).Open。
func NewService(factory func(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error), log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{conns: map[string]driver.Conn{}, factory: factory, log: log, tel: newLogBuf()}
}

// SetMeta 记录握手身份与可回传的驱动元数据（JSON）。元数据用于主进程做传输/
// 地址类型校验，因此必须来自真正的 driver.Meta()，而不是运维手抄。
func (s *Service) SetMeta(meta driver.Meta) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("driverproc: marshal driver meta: %w", err)
	}
	s.mu.Lock()
	s.driverID = meta.ID
	s.sdkVersion = meta.SDKVersion
	s.metaJSON = string(raw)
	s.mu.Unlock()
	return nil
}

// Meta 回传驱动元数据。
func (s *Service) Meta(_ MetaArgs, res *MetaResult) error {
	s.mu.Lock()
	res.JSON = s.metaJSON
	s.mu.Unlock()
	return nil
}

// Open 在子进程内创建一条到设备的连接。
//
// host 每次 Open 都会新建（或复用）一个 ConnID；这里不复用——每条 host 连接对应
// 一个独立的设备会话，复用会让「两个 host 连接共享一个设备会话」的并发语义出 bug。
func (s *Service) Open(args OpenArgs, res *OpenResult) error {
	s.mu.Lock()
	factory := s.factory
	s.mu.Unlock()
	if factory == nil {
		*res = OpenResult{Err: &WireError{Kind: driver.ErrInternal, Msg: "no driver factory"}}
		return nil
	}
	cfg := driver.OpenConfig{
		Channel: args.Channel,
		Device:  args.Device,
		// 第三方驱动不许拿到 nil：内置驱动有多处直接 cfg.Log.Warn / cfg.Metrics.Observe
		// 而不判空，nil 会在子进程里变成 panic。两者都指向有界缓冲，随应答回传宿主。
		Log:     s.driverLogger(args),
		Metrics: bufMetrics{buf: s.tel},
	}
	conn, err := factory(context.Background(), cfg)
	if err != nil {
		*res = OpenResult{Err: wireErrorFromErr(err), Telemetry: s.tel.drain()}
		return nil
	}
	connID := newConnID()
	s.mu.Lock()
	s.conns[connID] = conn
	s.mu.Unlock()
	*res = OpenResult{ConnID: connID, Telemetry: s.tel.drain()}
	return nil
}

// Read 转发一次批量读。
func (s *Service) Read(args ReadArgs, res *ReadResult) error {
	conn, ok := s.lookup(args.ConnID)
	if !ok {
		*res = ReadResult{Err: wireErrorFromErr(errConnGone), Telemetry: s.tel.drain()}
		return nil
	}
	samples, err := conn.Read(context.Background(), fromWireSpans(args.Spans))
	if err != nil {
		*res = ReadResult{Samples: samplesToWire(samples), Err: wireErrorFromErr(err), Telemetry: s.tel.drain()}
		return nil
	}
	*res = ReadResult{Samples: samplesToWire(samples), Telemetry: s.tel.drain()}
	return nil
}

// Write 转发一次批量写。
func (s *Service) Write(args WriteArgs, res *WriteResult) error {
	conn, ok := s.lookup(args.ConnID)
	if !ok {
		*res = WriteResult{Err: wireErrorFromErr(errConnGone), Telemetry: s.tel.drain()}
		return nil
	}
	results, err := conn.Write(context.Background(), fromWireWriteReqs(args.Reqs))
	if err != nil {
		*res = WriteResult{Results: resultsToWire(results), Err: wireErrorFromErr(err), Telemetry: s.tel.drain()}
		return nil
	}
	*res = WriteResult{Results: resultsToWire(results), Telemetry: s.tel.drain()}
	return nil
}

// Probe 转发连接探活。
func (s *Service) Probe(args ProbeArgs, res *ProbeResult) error {
	conn, ok := s.lookup(args.ConnID)
	if !ok {
		*res = ProbeResult{Err: wireErrorFromErr(errConnGone), Telemetry: s.tel.drain()}
		return nil
	}
	err := conn.Probe(context.Background())
	*res = ProbeResult{Err: wireErrorFromErr(err), Telemetry: s.tel.drain()}
	return nil
}

// Close 关闭并丢弃一条连接。
func (s *Service) Close(args CloseArgs, res *CloseResult) error {
	s.mu.Lock()
	conn := s.conns[args.ConnID]
	delete(s.conns, args.ConnID)
	s.mu.Unlock()
	if conn == nil {
		*res = CloseResult{Telemetry: s.tel.drain()}
		return nil
	}
	*res = CloseResult{Err: wireErrorFromErr(conn.Close()), Telemetry: s.tel.drain()}
	return nil
}

// Handshake 是 host 建连时调用的版本/身份校验。guest 回自己的协议版本与驱动 ID，
// 同时校验 host 声明——版本闸是双向的：任何一侧的契约漂移都应立刻被拒，而不是让
// 双方按各自的假设继续跑。
func (s *Service) Handshake(args Hello, res *Hello) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if args.ProtocolVersion != ProtocolVersion {
		return fmt.Errorf("protocol version mismatch: guest %q, host %q", ProtocolVersion, args.ProtocolVersion)
	}
	if s.driverID != "" && args.DriverID != s.driverID {
		return fmt.Errorf("driver id mismatch: guest %q, host expects %q", s.driverID, args.DriverID)
	}
	*res = Hello{
		ProtocolVersion: ProtocolVersion,
		SDKVersion:      s.sdkVersion,
		DriverID:        s.driverID,
	}
	return nil
}

// CloseAll 关闭全部连接（子进程退出时优雅收尾）。
func (s *Service) CloseAll() {
	s.mu.Lock()
	conns := s.conns
	s.conns = map[string]driver.Conn{}
	s.mu.Unlock()
	for id, c := range conns {
		_ = c.Close()
		s.log.Debug("driverproc_guest_conn_closed", "conn", id)
	}
}

func (s *Service) lookup(connID string) (driver.Conn, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.conns[connID]
	return c, ok
}

func samplesToWire(samples []driver.RawSample) []WireRawSample {
	out := make([]WireRawSample, len(samples))
	for i, s := range samples {
		out[i] = WireRawSample{PointID: s.PointID, Value: s.Value, Quality: s.Quality, Err: wireErrorFromErr(s.Err)}
	}
	return out
}

func resultsToWire(results []driver.WriteResult) []WireWriteResult {
	out := make([]WireWriteResult, len(results))
	for i, r := range results {
		out[i] = WireWriteResult{PointID: r.PointID, OK: r.OK, Quality: r.Quality, Err: wireErrorFromErr(r.Err)}
	}
	return out
}

// 子进程侧的内部错误：连接不存在（host 用了过期 ConnID，或连接已被 Close/子进程
// 重启清空）。归类 disconnected 让 host 走重连而不是熔断。
var errConnGone = &driver.OpError{
	Kind: driver.ErrDisconnected, Op: "lookup", Msg: "driver process connection gone", Temporary: true,
}

// newConnID 生成一个进程内唯一的连接标识。
//
// 用进程启动时间 + 自增计数，避免引入 crypto/rand（子进程侧不需要不可预测性，
// 唯一性足够）。计数在锁外自增——同一进程内 Open 串行（net/rpc 单连接顺序处理），
// 不会竞争出重复 ID。
var (
	connSeq   uint64
	connEpoch = uint64(time.Now().UnixNano())
)

func newConnID() string {
	connSeq++
	return "c" + itoa(connEpoch) + "-" + itoa(connSeq)
}

// itoa 是 strconv.Itoa 的本地薄封装（uint64 版）。
func itoa(u uint64) string {
	if u == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for u > 0 {
		i--
		buf[i] = byte('0' + u%10)
		u /= 10
	}
	return string(buf[i:])
}

// ServeUDS 在给定的 Unix 域套接字路径上监听并服务 RPC（Serve 的 unix 便捷封装，
// 保留给既有调用与测试）。
func (s *Service) ServeUDS(ctx context.Context, sockPath string) error {
	return s.Serve(ctx, NetworkUnix, sockPath, "")
}

// Serve 在指定传输上监听并服务 RPC，直到 ctx 取消或监听失败。
//
// network == NetworkUnix：endpoint 是 UDS 路径。
// network == NetworkTCP：仅监听 127.0.0.1:0，把实际地址原子写入 endpoint（会合文件），
// 每条连接先验 tokenHex 共享令牌再进入 RPC（回环 TCP 无 UDS 的文件系统访问控制，
// 令牌是防本地冒充/劫持的唯一屏障）。
//
// 这是子进程侧的主循环（由 cmd/uic 的 -driverproc 模式调用）。accept 后为每个连接
// 起一个 goroutine 跑 server.ServeConn。ctx 取消时关闭 listener 并贴心地清理端点。
func (s *Service) Serve(ctx context.Context, network, endpoint, tokenHex string) error {
	var (
		ln  net.Listener
		err error
	)
	switch network {
	case NetworkTCP:
		// 只绑回环，绝不 0.0.0.0：避免把驱动 RPC 暴露到局域网。
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return fmt.Errorf("driverproc: listen tcp loopback: %w", err)
		}
		// 把实际监听地址原子写入会合文件，host 读它来 dial。
		if err := writeEndpointFile(endpoint, ln.Addr().String()); err != nil {
			_ = ln.Close()
			return err
		}
	default:
		ln, err = net.Listen("unix", endpoint)
		if err != nil {
			return fmt.Errorf("driverproc: listen %s: %w", endpoint, err)
		}
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(endpoint)
		s.CloseAll()
	}()

	// 用独立的 rpc.Server 而不是包级 Register/ServeConn：后者是全局单例，
	// 「忘记注册」或「重复注册」都只在第一次调用时才暴露。独立 server + 显式
	// RegisterName 让「服务名 Service 与契约里的 Service.Xxx 方法前缀」在同一处
	// 定义，漏注册在这里就返回错误，而不是等到 host 握手时收到
	// "rpc: can't find service Service.Handshake"。
	srv := rpc.NewServer()
	if err := srv.RegisterName("Service", s); err != nil {
		return fmt.Errorf("driverproc: register rpc service: %w", err)
	}

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("driverproc: accept: %w", err)
		}
		go func(c net.Conn) {
			defer c.Close()
			// TCP 回退路径：先验令牌，不符直接断开（不进入 RPC，避免未鉴权连接
			// 借 Service.Open 等任意方法绕过握手）。
			if network == NetworkTCP {
				if err := authConn(c, tokenHex, DefaultHandshakeTimeout); err != nil {
					s.log.Warn("driverproc_guest_auth_rejected", "error", err.Error(),
						"remote", c.RemoteAddr().String())
					return
				}
			}
			srv.ServeConn(c)
		}(conn)
	}
}

// writeEndpointFile 把监听地址原子写入会合文件（先写临时文件再 rename，避免 host
// 读到半截地址）。
func writeEndpointFile(path, addr string) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(addr), 0o600); err != nil {
		return fmt.Errorf("driverproc: write endpoint file: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("driverproc: publish endpoint file: %w", err)
	}
	return nil
}

// 保留 fmt 引用（ServeUDS 的错误构造）。
var _ = fmt.Sprintf
