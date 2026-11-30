package consensus

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/hashicorp/raft"
)

// tlsStreamLayer 用 TLS 承载 raft 的节点间传输，实现 raft.StreamLayer（net.Listener
// + Dial）。
//
// 存在的理由：等保 2.0 控制点 1.5 a)「重要业务数据传输的保密性」。raft 默认的
// NewTCPTransport 是明文 TCP——日志条目（含 ApplyConfig 的配置载荷，可能带链路口令
// 明文）、状态机快照、成员表与心跳都在节点间裸奔，可被链路上的任意一方窃听。本流层
// 把监听端包成 tls.Listener、把拨号端包成 tls.Client，让**同一个端口**既做服务端
// 握手又做客户端握手，把协议下限钉到 TLS 1.2，且不做明文回退（fail-closed）。
//
// mTLS：服务端用 ClientAuth=RequireAndVerifyClientCert + ClientCAs 要求并验证对端
// 证书；客户端用 RootCAs 验证服务端证书。两者都由调用方在 config 里一次性构造好
// （见 runtime.openConsensus），本类型只做「包 TLS」这一件事，不碰证书加载。
type tlsStreamLayer struct {
	listener net.Listener // 已是 tls.Listener（内层是 TCP listener）
	config   *tls.Config  // 拨号复用；ServerName 为空时按目标地址补齐
}

// newTLSStreamLayer 在 bindAddr 上建一个 TLS listener 并包装成 raft.StreamLayer。
//
// bindAddr 必须是可被对端路由的固定 host:port（不能是未指定地址）——raft 要据此
// 把本节点介绍给集群其余成员，未指定地址等于让对端无从连入。advertise 地址由调用方
// 通过 Options.Addr 传给 raft 对账，本类型不重复推断。
func newTLSStreamLayer(bindAddr string, config *tls.Config) (*tlsStreamLayer, error) {
	if config == nil {
		return nil, errors.New("consensus: tls stream requires a non-nil tls.Config")
	}
	inner, err := net.Listen("tcp", bindAddr)
	if err != nil {
		return nil, fmt.Errorf("consensus: tls listen %q: %w", bindAddr, err)
	}
	// 未指定地址（如 0.0.0.0:port）无法作为 raft advertise 地址，提前拒绝而不是
	// 让集群「选得出 leader 却连不进来」地静默故障——与明文 NewTCPTransport 的
	// errNotAdvertisable 同姿势。
	if addr, ok := inner.Addr().(*net.TCPAddr); ok && (addr.IP == nil || addr.IP.IsUnspecified()) {
		_ = inner.Close()
		return nil, fmt.Errorf("consensus: tls bind addr %q is unspecified; use a fixed host:port so peers can dial in", bindAddr)
	}
	return &tlsStreamLayer{
		listener: tls.NewListener(inner, config),
		config:   config,
	}, nil
}

// Accept 接受一个已完成服务端 TLS 握手的连接。tls.Listener 在 Accept 内部完成
// 握手，失败（如对端无客户端证书、证书不受 ClientCAs 信任）会以 error 返回。
func (s *tlsStreamLayer) Accept() (net.Conn, error) { return s.listener.Accept() }

// Close 关闭底层 listener（并随之拒绝后续连接）。
func (s *tlsStreamLayer) Close() error { return s.listener.Close() }

// Addr 返回实际监听地址（内核分配的端口已填入）。
func (s *tlsStreamLayer) Addr() net.Addr { return s.listener.Addr() }

// Dial 建立到 address 的出站连接并完成客户端 TLS 握手。
//
// ServerName 为空时按目标地址的主机名补齐，让对端证书的主机名校验生效（自签证书
// 场景由调用方把该主机名写进 SAN）。握手受与建连同一个 timeout 约束：raft 靠
// Dial 的 timeout 界定「建连应在多久内完成」，TLS 握手也必须受同一约束，否则
// 对端「TCP 连上却不完成握手」会让建连无限期挂起。
func (s *tlsStreamLayer) Dial(address raft.ServerAddress, timeout time.Duration) (net.Conn, error) {
	host, _, err := net.SplitHostPort(string(address))
	if err != nil {
		// address 不是 host:port（理论上 raft 不会这么给，但兜底成整串当主机名）。
		host = string(address)
	}
	d := &net.Dialer{Timeout: timeout}
	raw, err := d.Dial("tcp", string(address))
	if err != nil {
		return nil, err
	}

	cfg := s.config
	if cfg.ServerName == "" {
		cfg = cfg.Clone()
		cfg.ServerName = host
	}
	tlsConn := tls.Client(raw, cfg)
	if timeout > 0 {
		_ = tlsConn.SetDeadline(time.Now().Add(timeout))
	}
	if err := tlsConn.Handshake(); err != nil {
		_ = raw.Close()
		return nil, err
	}
	// 清掉建连 deadline，交给 raft 后续的读写超时（transport timeout）管理。
	_ = tlsConn.SetDeadline(time.Time{})
	return tlsConn, nil
}
