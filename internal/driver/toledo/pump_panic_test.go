package toledo

// pump_panic_test.go 守护「衡器发来的畸形字节触发的 panic 不得崩掉整个网关」。
//
// pump 跑在后台协程里，读的是衡器（不可信）发来的字节并解析成读数。任何未预见的
// panic 若冒到进程顶层，会带走整个网关。这里用一个 ReadFull 即 panic 的 link 精确
// 触发该路径：断言不冒到调用方，并被收敛成一次链路错误（linkErr 记录），与正常非
// 超时读错误同路径。

import (
	"testing"
	"time"
)

// panicLink 的读取 panic，其余方法空实现。
type panicLink struct{}

func (panicLink) Write([]byte) error           { return nil }
func (panicLink) ReadFull(int) ([]byte, error) { panic("boom: toledo read decode overflow") }
func (panicLink) Close() error                 { return nil }
func (panicLink) SetDeadline(time.Time) error  { return nil }
func (panicLink) Drain() error                 { return nil }
func (panicLink) Lock()                        {}
func (panicLink) Unlock()                      {}

func TestPumpContainsPanic(t *testing.T) {
	c := &conn{
		deviceID:    "scale1",
		link:        panicLink{},
		readTimeout: time.Second,
		points:      map[string]*pointState{},
	}

	// 不得 panic 到测试框架。
	c.pump()

	c.mu.Lock()
	err := c.linkErr
	c.mu.Unlock()
	if err == nil {
		t.Fatal("panic was not recorded as a link error")
	}
}
