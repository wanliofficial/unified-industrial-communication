package modbus

// server_panic_test.go 守护「一条畸形客户端请求不得崩掉整个网关」。
//
// 从站服务解析的是外部主站发来的不可信 PDU。即便今天的解析都做了边界检查，
// 一个未预见的形状（或未来某次改动）也可能越界 panic。panic 若从每条连接的
// serve 协程冒到进程顶层，会让整个网关（所有从站、所有北向/南向）一起退出——
// 对任何能连上从站端口的人来说就是一个远程 DoS。这里用一个会在 Sample 阶段
// panic 的 Source 精确触发该路径，断言：出事的连接被关闭、但服务器继续服务。

import (
	"strings"
	"testing"
	"time"

	mb "uic/internal/codec/modbus"
	"uic/internal/model"
)

// panicSource 对 point=="bad" 直接 panic，模拟畸形输入在采样阶段越界。
type panicSource struct {
	good map[string]model.Sample
}

func (p *panicSource) Sample(device, point string) (model.Sample, bool) {
	if point == "bad" {
		panic("boom: malformed mapping index in Sample")
	}
	s, ok := p.good[device+"/"+point]
	return s, ok
}

func TestConnPanicDoesNotKillServer(t *testing.T) {
	points := map[string]model.Point{
		"plc/bad":  pt(model.TypeUint16, 1, false),
		"plc/good": pt(model.TypeUint16, 1, false),
	}
	src := &panicSource{good: map[string]model.Sample{
		"plc/good": goodSample("plc", "good", model.NumValue(model.TypeUint16, 42)),
	}}
	s := newServer(t, model.Slave{ID: "s", Units: []model.SlaveUnit{{
		UnitID: 1,
		Mappings: []model.SlaveMapping{
			{Point: "plc/bad", Area: model.MappingHolding, Offset: 0},
			{Point: "plc/good", Area: model.MappingHolding, Offset: 1},
		},
	}}}, points, src, &fakeWriter{})

	// 第一条连接读 offset 0（bad）→ Sample panic → 该连接应被关闭。
	c1 := dial(t, s, 1)
	frame := mb.BuildTCP(mb.Frame{Transaction: 1, Unit: 1, PDU: readHolding(0, 1)})
	if _, err := c1.conn.Write(frame); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = c1.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c1.conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("expected the panicking connection to be closed, but it stayed open")
	}

	// 关键断言：服务器仍存活，新连接仍能正常读取。
	c2 := dial(t, s, 1)
	resp := c2.roundTrip(t, 1, readHolding(1, 1))
	expectRegs(t, resp, mb.FCReadHoldingRegs, 42)

	if s.Stats().BadFrames < 1 {
		t.Fatal("panic not counted in Stats.BadFrames")
	}
}

// panicPort 在串口读上直接 panic，模拟串口循环里任何未预见的解析越界。
type panicPort struct{}

func (panicPort) Write([]byte) error           { return nil }
func (panicPort) ReadFull(int) ([]byte, error) { panic("boom: serial read corruption") }
func (panicPort) Close() error                 { return nil }
func (panicPort) SetDeadline(time.Time) error  { return nil }
func (panicPort) Drain() error                 { return nil }

// TestSerialLoopPanicIsContained 钉住串口循环的 panic 收敛：serveSerialOnce
// 必须把 panic 转成 error 交回 serveSerial（走重开+退避），而不是让它冒到
// 顶层崩进程。
func TestSerialLoopPanicIsContained(t *testing.T) {
	s := &Server{id: "s", st: panicPort{}}
	err := s.serveSerialOnce()
	if err == nil {
		t.Fatal("serial loop panic must surface as an error, not nil")
	}
	if !strings.Contains(err.Error(), "panic") {
		t.Fatalf("error should name the panic: %v", err)
	}
	if s.Stats().BadFrames < 1 {
		t.Fatal("serial panic not counted in Stats.BadFrames")
	}
}
