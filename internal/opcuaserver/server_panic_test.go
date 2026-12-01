package opcuaserver

// server_panic_test.go 守护「一条畸形客户端连接不得崩掉整个网关」。
//
// OPC UA 服务端解析的是外部客户端发来的不可信字节。即便当前解码器都做了边界
// 检查、长度也钉了上界，一个未预见的形状仍可能 panic。panic 若从每条连接的
// serveConn 协程冒到顶层，会让所有连接与南向一起退出——对任何能连上端口的人
// 就是远程 DoS。这里用一个 Read 即 panic 的 net.Conn 精确触发该路径。

import (
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// panicConn 的任何读取都 panic，模拟 handleConn 里未预见的解析越界。
type panicConn struct {
	closed atomic.Bool
}

func (c *panicConn) Read([]byte) (int, error)    { panic("boom: opcua read decode overflow") }
func (c *panicConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *panicConn) Close() error                { c.closed.Store(true); return nil }
func (c *panicConn) LocalAddr() net.Addr         { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1} }
func (c *panicConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1234}
}
func (c *panicConn) SetDeadline(time.Time) error      { return nil }
func (c *panicConn) SetReadDeadline(time.Time) error  { return nil }
func (c *panicConn) SetWriteDeadline(time.Time) error { return nil }

func TestConnPanicIsContained(t *testing.T) {
	var logged atomic.Bool
	s := &Server{
		conns: map[net.Conn]struct{}{},
		log:   func(string, ...any) { logged.Store(true) },
	}
	c := &panicConn{}
	s.conns[c] = struct{}{}

	// 不得 panic 到测试框架。
	s.serveConn(c)

	if !c.closed.Load() {
		t.Fatal("panicking connection was not closed")
	}
	s.mu.Lock()
	_, still := s.conns[c]
	s.mu.Unlock()
	if still {
		t.Fatal("panicking connection was not removed from conns")
	}
	if !logged.Load() {
		t.Fatal("panic was not logged")
	}
}
