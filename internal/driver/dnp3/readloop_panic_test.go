package dnp3

// readloop_panic_test.go 守护「从站发来的畸形帧触发的 panic 不得崩掉整个网关」。
//
// readLoop 跑在后台协程里，解码从站（不可信）发来的字节并 handleFrame。任何未预见的
// panic 若冒到进程顶层，会带走整个网关——对任何能连上从站端口的人就是远程 DoS。
// 这里用一个 Read 即 panic 的 net.Conn 精确触发该路径：断言不冒到调用方，并被收敛成
// 一次链路错误（linkErr 记录，与正常读错误同路径，由上层重连）。

import (
	"net"
	"testing"
	"time"
)

// panicConn 的任何读取都 panic，模拟解码/handleFrame 里的越界。
type panicConn struct{}

func (panicConn) Read([]byte) (int, error)         { panic("boom: dnp3 decode overflow") }
func (panicConn) Write(p []byte) (int, error)      { return len(p), nil }
func (panicConn) Close() error                     { return nil }
func (panicConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (panicConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (panicConn) SetDeadline(time.Time) error      { return nil }
func (panicConn) SetReadDeadline(time.Time) error  { return nil }
func (panicConn) SetWriteDeadline(time.Time) error { return nil }

func TestReadLoopContainsPanic(t *testing.T) {
	nc := panicConn{}
	c := &conn{link: nc, devID: "rtu1"}

	// 不得 panic 到测试框架。
	c.readLoop(nc)

	c.mu.Lock()
	err := c.linkErr
	c.mu.Unlock()
	if err == nil {
		t.Fatal("panic was not recorded as a link error")
	}
}
