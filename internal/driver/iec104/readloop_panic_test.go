package iec104

// readloop_panic_test.go 守护「从站发来的畸形帧触发的 panic 不得崩掉整个网关」。
//
// readLoop 跑在后台协程里，解析的是从站（不可信）发来的字节并 dispatch 成样本。
// 任何未预见的 panic 若冒到进程顶层，会带走整个网关（南向、北向、所有连接一起
// 退出）——对任何能连上从站端口的人就是远程 DoS。这里用一个 Read 即 panic 的
// link 精确触发该路径：断言不冒到调用方，并被收敛成一次普通链路故障（linkErr
// 记录、dead 关闭、链路被关）。

import (
	"sync"
	"testing"
	"time"
)

// panicLink 的任何读取都 panic，模拟 handleFrame/dispatch 里的越界。
type panicLink struct {
	mu     sync.Mutex
	closed bool
}

func (l *panicLink) Read(p []byte) (int, error)       { panic("boom: iec104 decode overflow") }
func (l *panicLink) Write(p []byte) (int, error)      { return len(p), nil }
func (l *panicLink) Close() error                     { l.mu.Lock(); l.closed = true; l.mu.Unlock(); return nil }
func (l *panicLink) SetReadDeadline(time.Time) error  { return nil }
func (l *panicLink) SetWriteDeadline(time.Time) error { return nil }

func (l *panicLink) wasClosed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closed
}

func TestReadLoopContainsPanic(t *testing.T) {
	l := &panicLink{}
	c := &conn{
		link:     l,
		deviceID: "rtu1",
		dead:     make(chan struct{}),
	}
	c.mu.Lock()
	c.closed = false
	c.mu.Unlock()

	// 不得 panic 到测试框架。
	c.readLoop()

	c.mu.Lock()
	err := c.linkErr
	c.mu.Unlock()
	if err == nil {
		t.Fatal("panic was not recorded as a link error")
	}
	select {
	case <-c.dead:
	default:
		t.Fatal("dead channel was not closed after read-loop panic")
	}
	if !l.wasClosed() {
		t.Fatal("link was not closed after read-loop panic")
	}
}
