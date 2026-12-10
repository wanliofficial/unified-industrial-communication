package dnp3

// server_more_test.go 补齐 DNP3 内存从站的状态机、编码与线上协议边界。
//
// server_test.go 只做「静态量编码 → 主站解析」的自洽往返；本文件补三类：
//
//  1. 纯内存 API 矩阵（SetValue/SetFlags/Value/Points/事件队列/数值转换）。
//  2. 编码器边界（空区、16 位限定词、空洞、事件排序与截断、未知区）。
//  3. 真实 TCP 回环：发送端用真实 codec 组帧，覆盖 serve/handleFrame/
//     handleApp/handleRead/handleDirectOperate/respond 这些纯函数测不到的
//     分支，并断言从站真的回了 ACK、CON、CommandStatus 与 IIN。
//
// 与「真实设备」的区别只在谁产生字节：这里的主站字节同样经过 codec 的
// 链路/传输/应用三层编码，失败时能指出是从站编码错还是主站解析错。

import (
	"encoding/binary"
	"fmt"
	"net"
	"sort"
	"strings"
	"testing"
	"time"

	dnp3codec "uic/internal/codec/dnp3"
)

const testMasterAddr uint16 = 100

// newTestServer 起一个监听 127.0.0.1:0 的从站，并关掉自动变化，避免测试
// 期间点值被后台 tick 改掉。
func newTestServer(t *testing.T) *Server {
	t.Helper()
	s, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	s.SetAutoChange(false)
	return s
}

// ---------------------------------------------------------------------------
// 线上主站（真实 TCP）
// ---------------------------------------------------------------------------

type wireClient struct {
	t      *testing.T
	nc     net.Conn
	dec    dnp3codec.Decoder
	re     dnp3codec.Reassembler
	appSeq uint8
}

func dialSim(t *testing.T, s *Server) *wireClient {
	t.Helper()
	nc, err := net.Dial("tcp", s.Addr())
	if err != nil {
		t.Fatalf("dial %s: %v", s.Addr(), err)
	}
	t.Cleanup(func() { _ = nc.Close() })
	_ = nc.SetDeadline(time.Now().Add(10 * time.Second))
	return &wireClient{t: t, nc: nc}
}

// nextFrame 读一条链路帧；超时或连接关闭时返回 ok=false。
func (c *wireClient) nextFrame(d time.Duration) (dnp3codec.Frame, bool) {
	c.t.Helper()
	_ = c.nc.SetReadDeadline(time.Now().Add(d))
	buf := make([]byte, 2048)
	for {
		f, ok, err := c.dec.Next()
		if err != nil {
			c.t.Fatalf("decode link frame: %v", err)
		}
		if ok {
			return f, true
		}
		n, err := c.nc.Read(buf)
		if n > 0 {
			c.dec.Feed(buf[:n])
		}
		if err != nil {
			return dnp3codec.Frame{}, false
		}
	}
}

func (c *wireClient) writeFrame(control byte, data []byte) {
	c.t.Helper()
	raw, err := dnp3codec.EncodeFrame(control, DefaultLinkAddr, testMasterAddr, data)
	if err != nil {
		c.t.Fatalf("encode link frame: %v", err)
	}
	if _, err := c.nc.Write(raw); err != nil {
		c.t.Fatalf("write link frame: %v", err)
	}
}

func (c *wireClient) writeApp(fn byte, objects []byte) {
	c.t.Helper()
	c.appSeq = (c.appSeq + 1) & 0x0F
	payload := dnp3codec.EncodeRequest(
		dnp3codec.AppControl{FIR: true, FIN: true, Seq: c.appSeq}, fn, objects)
	for _, ch := range dnp3codec.EncodeTransport(payload, 0) {
		c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncConfirmedUserData, ch)
	}
}

// readApp 跳过链路二级帧，重组并返回下一条应用响应。
func (c *wireClient) readApp(d time.Duration) (dnp3codec.AppMessage, bool) {
	c.t.Helper()
	deadline := time.Now().Add(d)
	for {
		remain := time.Until(deadline)
		if remain <= 0 {
			return dnp3codec.AppMessage{}, false
		}
		f, ok := c.nextFrame(remain)
		if !ok {
			return dnp3codec.AppMessage{}, false
		}
		if !f.Primary() || len(f.Data) == 0 {
			continue
		}
		if f.Function() != dnp3codec.FuncConfirmedUserData &&
			f.Function() != dnp3codec.FuncUnconfirmedData {
			continue
		}
		h := f.Data[0]
		app, done, err := c.re.Push(h&dnp3codec.TransportFIR != 0, h&dnp3codec.TransportFIN != 0,
			h&dnp3codec.TransportSeq, f.Data[1:])
		if err != nil {
			c.t.Fatalf("reassemble app: %v", err)
		}
		if !done {
			continue
		}
		m, err := dnp3codec.DecodeApp(app)
		if err != nil {
			c.t.Fatalf("decode app: %v", err)
		}
		if f.Function() == dnp3codec.FuncConfirmedUserData {
			c.writeFrame(dnp3codec.ControlDir|dnp3codec.FuncAck, nil)
		}
		return m, true
	}
}

// mustObjects 解析对象区，任何错误都直接失败。
func mustObjects(t *testing.T, raw []byte) []dnp3codec.Object {
	t.Helper()
	objs, err := dnp3codec.ParseObjects(raw)
	if err != nil {
		t.Fatalf("parse objects: %v\nraw = % X", err, raw)
	}
	return objs
}

// mustClass 生成类读请求对象区。
func mustClass(t *testing.T, classes ...byte) []byte {
	t.Helper()
	raw, err := dnp3codec.ClassObjects(classes...)
	if err != nil {
		t.Fatalf("ClassObjects(%v): %v", classes, err)
	}
	return raw
}

// waitUntil 轮询等待条件成立。
func waitUntil(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// ---------------------------------------------------------------------------
// 生命周期与访问器
// ---------------------------------------------------------------------------

func TestNewServerListenErrorAndAccessors(t *testing.T) {
	s := newTestServer(t)

	if s.Addr() == "" {
		t.Fatal("Addr is empty")
	}
	if _, err := NewServer(s.Addr()); err == nil || !strings.Contains(err.Error(), "dnp3 sim: listen") {
		t.Fatalf("NewServer on an occupied address = %v", err)
	}

	if s.BadFrames() != 0 {
		t.Fatalf("BadFrames = %d, want 0", s.BadFrames())
	}
	if st := s.Stats(); st != (Stats{}) {
		t.Fatalf("initial Stats = %+v, want all zero", st)
	}
	if s.Inflight() != 0 || s.Pending() != 0 {
		t.Fatalf("Inflight/Pending = %d/%d, want 0/0", s.Inflight(), s.Pending())
	}

	p, ok := s.Value(BinaryInput, 0)
	if !ok || p.Area != BinaryInput || !p.Bool || p.Flags != dnp3codec.FlagOnline {
		t.Fatalf("Value(BinaryInput,0) = %+v, %v", p, ok)
	}
	if _, ok := s.Value(BinaryInput, 99); ok {
		t.Fatal("Value returned a point that does not exist")
	}

	// 返回的是副本：改它不能影响从站。
	p.Bool = false
	if now, _ := s.Value(BinaryInput, 0); !now.Bool {
		t.Fatal("Value returned the live point instead of a copy")
	}

	pts := s.Points()
	// 默认点表 16 个点，按 areaOrder + index 升序。
	if len(pts) != 16 {
		t.Fatalf("Points = %d, want the 16 default points", len(pts))
	}
	order := map[Area]int{}
	for i, a := range areaOrder {
		order[a] = i
	}
	sorted := sort.SliceIsSorted(pts, func(i, j int) bool {
		if pts[i].Area != pts[j].Area {
			return order[pts[i].Area] < order[pts[j].Area]
		}
		return pts[i].Index < pts[j].Index
	})
	if !sorted {
		t.Fatalf("Points not sorted by area/index: %+v", pts)
	}
	// 改返回值同样不影响从站。
	pts[0].Bool = !pts[0].Bool
	if now, _ := s.Value(pts[0].Area, pts[0].Index); now.Bool != !pts[0].Bool {
		t.Fatal("Points returned live points instead of copies")
	}
}

func TestNewServerDefaultAddr(t *testing.T) {
	s, err := NewServer("")
	if err != nil {
		t.Fatalf("NewServer(\"\"): %v", err)
	}
	defer s.Close()
	if s.Addr() == "" {
		t.Fatal("default listener has no address")
	}
	if _, err := net.Dial("tcp", s.Addr()); err != nil {
		t.Fatalf("dial default listener: %v", err)
	}
}

// 超长用户数据在链路层就该被拒绝：EncodeFrame 有 MaxUserData 上限，写失败
// 只能丢弃，不能把半个帧推上线。
func TestWriteLinkRejectsOversizedPayload(t *testing.T) {
	s := newTestServer(t)
	c := dialSim(t, s)
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncResetLink, nil)
	if f, ok := c.nextFrame(time.Second); !ok || f.Function() != dnp3codec.FuncAck {
		t.Fatalf("reset ack = %+v, %v", f, ok)
	}

	s.mu.Lock()
	var st *station
	for k := range s.conns {
		st = k
	}
	s.mu.Unlock()
	if st == nil {
		t.Fatal("no station registered")
	}
	st.writeLink(dnp3codec.ControlPrm|dnp3codec.FuncConfirmedUserData, make([]byte, dnp3codec.MaxUserData+1))
	if f, ok := c.nextFrame(150 * time.Millisecond); ok {
		t.Fatalf("oversized frame was written: control 0x%02X", f.Control)
	}
}

func TestCloseIsIdempotentAndDropsConnections(t *testing.T) {
	s := newTestServer(t)
	c := dialSim(t, s)
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncResetLink, nil)
	if f, ok := c.nextFrame(time.Second); !ok || f.Function() != dnp3codec.FuncAck {
		t.Fatalf("reset ack = %+v, %v", f, ok)
	}
	waitUntil(t, "station registration", time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.conns) == 1
	})

	if err := s.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	// 监听已关：新连接必须失败。
	if nc, err := net.Dial("tcp", s.Addr()); err == nil {
		_ = nc.Close()
		t.Fatal("the listener still accepts connections after Close")
	}
	// 已有连接被断开，station 从 conns 里移除。
	waitUntil(t, "station cleanup", 2*time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.conns) == 0
	})
	if _, ok := c.nextFrame(200 * time.Millisecond); ok {
		t.Fatal("read a frame after the server closed the connection")
	}
}

// ---------------------------------------------------------------------------
// SetValue / SetFlags / 事件
// ---------------------------------------------------------------------------

func TestSetValueMatrix(t *testing.T) {
	s := newTestServer(t)

	if err := s.SetValue(BinaryInput, 99, true); err == nil ||
		!strings.Contains(err.Error(), "not configured") {
		t.Fatalf("SetValue on a missing point = %v", err)
	}
	if err := s.SetValue(BinaryInput, 0, "x"); err == nil ||
		!strings.Contains(err.Error(), "needs bool") {
		t.Fatalf("SetValue(BinaryInput) with a string = %v", err)
	}
	if err := s.SetValue(DoubleBitInput, 0, "x"); err == nil ||
		!strings.Contains(err.Error(), "needs uint8/int") {
		t.Fatalf("SetValue(DoubleBitInput) with a string = %v", err)
	}
	if err := s.SetValue(Counter, 0, "x"); err == nil ||
		!strings.Contains(err.Error(), "needs an integer") {
		t.Fatalf("SetValue(Counter) with a string = %v", err)
	}
	if err := s.SetValue(AnalogInput, 0, "x"); err == nil ||
		!strings.Contains(err.Error(), "needs a number") {
		t.Fatalf("SetValue(AnalogInput) with a string = %v", err)
	}
	// 未配置的区域先报「not configured」；SetPoint 可以人为造出一个未知
	// 区域，那时才会走到 SetValue 的 default 分支（unknown area）。
	if err := s.SetValue(Area("mystery"), 0, 1); err == nil ||
		!strings.Contains(err.Error(), "not configured") {
		t.Fatalf("SetValue on an unconfigured area = %v", err)
	}
	s.SetPoint(Point{Area: Area("mystery"), Index: 0})
	if err := s.SetValue(Area("mystery"), 0, 1); err == nil ||
		!strings.Contains(err.Error(), "unknown area") || !strings.Contains(err.Error(), "mystery") {
		t.Fatalf("SetValue on an area outside the switch = %v (must name the area)", err)
	}

	// 布尔量：值变化入事件，同值不重复入队。
	before := s.Pending()
	if err := s.SetValue(BinaryInput, 0, false); err != nil {
		t.Fatal(err)
	}
	if s.Pending() != before+1 {
		t.Fatalf("Pending = %d after a real change, want %d", s.Pending(), before+1)
	}
	before = s.Pending()
	if err := s.SetValue(BinaryInput, 0, false); err != nil {
		t.Fatal(err)
	}
	if s.Pending() != before {
		t.Fatal("writing the same value queued an event")
	}

	// Class 0 点不产生事件。
	before = s.Pending()
	if err := s.SetValue(BinaryInput, 2, false); err != nil {
		t.Fatal(err)
	}
	if s.Pending() != before {
		t.Fatal("a Class 0 point produced an event")
	}

	// 双点量：uint8 / int，且按 0x03 掩码。
	if err := s.SetValue(DoubleBitInput, 0, uint8(0xFE)); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Value(DoubleBitInput, 0); p.Double != 2 {
		t.Fatalf("double = %d after uint8(0xFE), want 2 (masked)", p.Double)
	}
	if err := s.SetValue(DoubleBitInput, 0, 3); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Value(DoubleBitInput, 0); p.Double != 3 {
		t.Fatalf("double = %d after int(3)", p.Double)
	}

	// 计数器接受所有无损整型（含正浮点）。
	for _, v := range []any{uint32(7), uint16(8), int(9), int64(10), float64(11.9)} {
		if err := s.SetValue(Counter, 0, v); err != nil {
			t.Fatalf("SetValue(Counter, %T) = %v", v, err)
		}
	}
	if p, _ := s.Value(Counter, 0); p.Counter != 11 {
		t.Fatalf("counter = %d after float64(11.9), want 11", p.Counter)
	}
	for _, v := range []any{int(-1), int64(-2), float64(-0.5)} {
		if err := s.SetValue(Counter, 0, v); err == nil ||
			!strings.Contains(err.Error(), "needs an integer") {
			t.Fatalf("SetValue(Counter, %T(%v)) = %v, want a negative rejection", v, v, err)
		}
	}
	if err := s.SetValue(FrozenCounter, 0, uint16(321)); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Value(FrozenCounter, 0); p.Counter != 321 {
		t.Fatalf("frozen counter = %d", p.Counter)
	}

	// 模拟量接受全部整数/浮点表示。
	for _, v := range []any{float64(1.5), float32(2.5), int(-3), int64(-4), uint32(5), uint16(6)} {
		if err := s.SetValue(AnalogInput, 1, v); err != nil {
			t.Fatalf("SetValue(AnalogInput, %T) = %v", v, err)
		}
	}
	if p, _ := s.Value(AnalogInput, 1); p.Num != 6 {
		t.Fatalf("analog = %v", p.Num)
	}
	if err := s.SetValue(AnalogOutput, 0, float32(3.25)); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Value(AnalogOutput, 0); p.Num != 3.25 {
		t.Fatalf("analog output = %v", p.Num)
	}
}

func TestSetFlagsAndEventStateBits(t *testing.T) {
	s := newTestServer(t)

	if err := s.SetFlags(BinaryInput, 99, 0); err == nil ||
		!strings.Contains(err.Error(), "not configured") {
		t.Fatalf("SetFlags on a missing point = %v", err)
	}

	// 品质与原来相同：不算变化，不入事件。
	before := s.Pending()
	if err := s.SetFlags(BinaryInput, 0, dnp3codec.FlagOnline); err != nil {
		t.Fatal(err)
	}
	if s.Pending() != before {
		t.Fatal("SetFlags with the same flags queued an event")
	}

	// 品质变化入事件，且事件里的状态位跟随当前值。
	if err := s.SetFlags(BinaryInput, 0, dnp3codec.FlagOnline|dnp3codec.FlagCommLost); err != nil {
		t.Fatal(err)
	}
	if s.Pending() != before+1 {
		t.Fatalf("Pending = %d after a flag change, want %d", s.Pending(), before+1)
	}
	if p, _ := s.Value(BinaryInput, 0); p.Flags&dnp3codec.FlagCommLost == 0 {
		t.Fatalf("stored flags = 0x%02X", p.Flags)
	}
	evs := s.takeEvents(1)
	if len(evs) != 1 {
		t.Fatalf("events = %d", len(evs))
	}
	if evs[0].Flags&dnp3codec.FlagCommLost == 0 || evs[0].Flags&dnp3codec.FlagState == 0 {
		t.Fatalf("event flags = 0x%02X, want COMM_LOST + state (value is true)", evs[0].Flags)
	}

	// 双点量的状态在 bit6-7，事件里必须带当前双点值。前面 BinaryInput 的
	// 品质事件也落在类 1，先确认一次消费掉，避免混淆。
	if err := s.SetValue(DoubleBitInput, 0, 2); err != nil {
		t.Fatal(err)
	}
	if got := s.takeEvents(1); len(got) != 1 || got[0].Area != BinaryInput {
		t.Fatalf("stale class 1 event = %+v, want the BinaryInput one", got)
	}
	s.mu.Lock()
	s.inflight = map[byte][]Event{}
	s.mu.Unlock()
	evs = s.takeEvents(1)
	var dbl *Event
	for i := range evs {
		if evs[i].Area == DoubleBitInput {
			dbl = &evs[i]
		}
	}
	if dbl == nil || dbl.Flags>>6 != 2 {
		t.Fatalf("double-bit event = %+v", dbl)
	}

	// 存储的 flags 里若残留状态位（SetFlags 可以写任意字节），事件必须
	// 按当前值重算，而不是把旧状态照搬到事件里。
	s.mu.Lock()
	s.inflight = map[byte][]Event{}
	s.mu.Unlock()
	s.SetPoint(Point{Area: BinaryInput, Index: 1, Bool: true,
		Flags: dnp3codec.FlagOnline | dnp3codec.FlagState, Class: 1})
	if err := s.SetValue(BinaryInput, 1, false); err != nil {
		t.Fatal(err)
	}
	evs = s.takeEvents(1)
	var bin *Event
	for i := range evs {
		if evs[i].Area == BinaryInput {
			bin = &evs[i]
		}
	}
	if bin == nil || bin.Flags&dnp3codec.FlagState != 0 {
		t.Fatalf("stale binary state bit survived into the event: %+v", bin)
	}

	s.mu.Lock()
	s.inflight = map[byte][]Event{}
	s.mu.Unlock()
	s.SetPoint(Point{Area: DoubleBitInput, Index: 3, Double: 2,
		Flags: dnp3codec.FlagOnline | 3<<6, Class: 1})
	if err := s.SetValue(DoubleBitInput, 3, 1); err != nil {
		t.Fatal(err)
	}
	evs = s.takeEvents(1)
	var dbl3 *Event
	for i := range evs {
		if evs[i].Area == DoubleBitInput && evs[i].Index == 3 {
			dbl3 = &evs[i]
		}
	}
	if dbl3 == nil || dbl3.Flags != dnp3codec.FlagOnline|1<<6 {
		t.Fatalf("stale double-bit state survived into the event: %+v", dbl3)
	}

	// Class 0 / Class 4+ 的压制在 pushEventLocked 内部，两条都必须直接验证。
	s.SetPoint(Point{Area: Counter, Index: 9, Counter: 1, Flags: dnp3codec.FlagOnline})
	s.SetPoint(Point{Area: Counter, Index: 10, Counter: 1, Flags: dnp3codec.FlagOnline, Class: 4})
	before = s.Pending()
	if err := s.SetValue(Counter, 9, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.SetValue(Counter, 10, 2); err != nil {
		t.Fatal(err)
	}
	if s.Pending() != before {
		t.Fatalf("Class 0/4 points produced %d events", s.Pending()-before)
	}
}

func TestSetPointDoesNotQueueEvent(t *testing.T) {
	s := newTestServer(t)
	before := s.Pending()
	s.SetPoint(Point{Area: BinaryInput, Index: 0, Bool: true, Flags: dnp3codec.FlagOnline, Class: 1})
	if s.Pending() != before {
		t.Fatal("SetPoint queued an event; only value/flag changes should")
	}
	// 新区域第一次出现时必须建表，而不是静默丢掉这个点。
	s.SetPoint(Point{Area: Area("vendor"), Index: 0, Flags: dnp3codec.FlagOnline})
	if _, ok := s.Value(Area("vendor"), 0); !ok {
		t.Fatal("SetPoint on a new area was not stored")
	}
}

func TestEventQueueCap(t *testing.T) {
	s := newTestServer(t)
	// 超过 8192 条后只保留最近的 8192 条，防止不轮询的主站把内存吃光。
	for i := 0; i < 8200; i++ {
		if err := s.SetValue(BinaryInput, 0, i%2 == 0); err != nil {
			t.Fatal(err)
		}
	}
	if s.Pending() != 8192 {
		t.Fatalf("Pending = %d, want the 8192 cap", s.Pending())
	}
}

func TestNumericConverters(t *testing.T) {
	u32 := []struct {
		in   any
		want uint32
		ok   bool
	}{
		{uint32(1), 1, true},
		{uint16(2), 2, true},
		{int(3), 3, true},
		{int64(4), 4, true},
		{float64(5.9), 5, true},
		{int(-1), 0, false},
		{int64(-1), 0, false},
		{float64(-1), 0, false},
		{"1", 0, false},
		{uint8(1), 0, false},
	}
	for _, tc := range u32 {
		got, ok := numericToUint32(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("numericToUint32(%T %v) = %d, %v; want %d, %v", tc.in, tc.in, got, ok, tc.want, tc.ok)
		}
	}
	f64 := []struct {
		in   any
		want float64
		ok   bool
	}{
		{float64(1.5), 1.5, true},
		{float32(2.5), 2.5, true},
		{int(-3), -3, true},
		{int64(-4), -4, true},
		{uint32(5), 5, true},
		{uint16(6), 6, true},
		{"1", 0, false},
		{uint8(1), 0, false},
	}
	for _, tc := range f64 {
		got, ok := numericToFloat(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("numericToFloat(%T %v) = %v, %v; want %v, %v", tc.in, tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// ---------------------------------------------------------------------------
// 事件队列与静态编码
// ---------------------------------------------------------------------------

func TestTakeEventsClassesAndInflight(t *testing.T) {
	s := newTestServer(t)

	if evs := s.takeEvents(1); len(evs) != 0 {
		t.Fatalf("empty queue returned %d events", len(evs))
	}

	if err := s.SetValue(BinaryInput, 0, false); err != nil { // Class 1
		t.Fatal(err)
	}
	if err := s.SetValue(AnalogInput, 0, 9.5); err != nil { // Class 2
		t.Fatal(err)
	}
	if s.Pending() != 2 {
		t.Fatalf("Pending = %d, want 2", s.Pending())
	}

	first := s.takeEvents(1)
	if len(first) != 1 || first[0].Area != BinaryInput {
		t.Fatalf("class 1 events = %+v", first)
	}
	// 别的类必须留在队列里，不能跟着 class 1 一起被拿走。
	if s.Pending() != 1 || s.Inflight() != 1 {
		t.Fatalf("after class 1: Pending = %d, Inflight = %d; want 1/1", s.Pending(), s.Inflight())
	}
	// 未确认时重发同一批，而不是取新事件。
	again := s.takeEvents(1)
	if len(again) != 1 || again[0].Index != first[0].Index || !again[0].At.Equal(first[0].At) {
		t.Fatalf("inflight resend = %+v, want the original event", again)
	}

	second := s.takeEvents(2)
	if len(second) != 1 || second[0].Area != AnalogInput {
		t.Fatalf("class 2 events = %+v", second)
	}
	if s.Inflight() != 2 {
		t.Fatalf("Inflight = %d, want 1 per class", s.Inflight())
	}

	// 模拟主站确认：清空 inflight 后队列里确实没有剩余事件。
	s.mu.Lock()
	s.inflight = map[byte][]Event{}
	s.mu.Unlock()
	if evs := s.takeEvents(1); len(evs) != 0 {
		t.Fatalf("confirmed events came back: %+v", evs)
	}
	if s.Inflight() != 0 {
		t.Fatalf("Inflight = %d after clearing", s.Inflight())
	}
}

func TestEncodeStaticGroupAndAreaEdges(t *testing.T) {
	s := newTestServer(t)

	for _, g := range []byte{
		dnp3codec.GroupBinaryInput, dnp3codec.GroupDoubleBitInput, dnp3codec.GroupBinaryOutput,
		dnp3codec.GroupCounter, dnp3codec.GroupFrozenCounter,
		dnp3codec.GroupAnalogInput, dnp3codec.GroupAnalogOutput,
	} {
		raw := s.encodeStaticGroup(g)
		if len(raw) == 0 {
			t.Fatalf("encodeStaticGroup(%d) is empty", g)
		}
		if _, err := dnp3codec.ParseObjects(raw); err != nil {
			t.Fatalf("encodeStaticGroup(%d) does not parse: %v", g, err)
		}
	}
	if raw := s.encodeStaticGroup(255); raw != nil {
		t.Fatalf("encodeStaticGroup(255) = % X, want nil", raw)
	}
	if raw := s.encodeArea(Area("vendor")); raw != nil {
		t.Fatalf("encodeArea(unknown) = % X, want nil", raw)
	}

	// 每个区必须用与主站解析约定一致的组/变体编码：错一个变体，字节宽度
	// 就变了，后面的对象全部读歪。
	for _, tc := range []struct {
		area Area
		g, v byte
	}{
		{BinaryInput, dnp3codec.GroupBinaryInput, 2},
		{DoubleBitInput, dnp3codec.GroupDoubleBitInput, 2},
		{BinaryOutput, dnp3codec.GroupBinaryOutput, 2},
		{Counter, dnp3codec.GroupCounter, 1},
		{FrozenCounter, dnp3codec.GroupFrozenCounter, 1},
		{AnalogInput, dnp3codec.GroupAnalogInput, 5},
		{AnalogOutput, dnp3codec.GroupAnalogOutput, 3},
	} {
		raw := s.encodeArea(tc.area)
		if len(raw) < 3 || raw[0] != tc.g || raw[1] != tc.v {
			t.Fatalf("%s header = % X, want group %d variant %d", tc.area, raw[:min(len(raw), 3)], tc.g, tc.v)
		}
	}

	// 存储的 flags 里残留状态位时，静态编码必须按当前值重算，否则从站会
	// 把「离线/旧状态」当成真实值送回主站。
	s.SetPoint(Point{Area: BinaryInput, Index: 5, Bool: false,
		Flags: dnp3codec.FlagOnline | dnp3codec.FlagState})
	s.SetPoint(Point{Area: DoubleBitInput, Index: 4, Double: 1,
		Flags: dnp3codec.FlagOnline | 3<<6})
	for _, tc := range []struct {
		area  Area
		index uint32
		value any
	}{
		{BinaryInput, 5, false},
		{DoubleBitInput, 4, uint64(1)},
	} {
		objs := mustObjects(t, s.encodeArea(tc.area))
		var got any
		for _, o := range objs {
			if o.Index == tc.index {
				got = o.Value
			}
		}
		if got != tc.value {
			t.Fatalf("%s[%d] = %v, want %v (stale state bits must be recomputed)", tc.area, tc.index, got, tc.value)
		}
	}
	// 一个带点、但不在 switch 里的区域：走 default 返回 nil，不猜编码。
	s.SetPoint(Point{Area: Area("vendor"), Index: 0, Flags: dnp3codec.FlagOnline})
	if raw := s.encodeArea(Area("vendor")); raw != nil {
		t.Fatalf("encodeArea(unknown with points) = % X, want nil", raw)
	}
	// 索引超出 16 位限定词范围时 EncodeHeader 报错，编码整段丢弃。
	s.SetPoint(Point{Area: FrozenCounter, Index: 0x10000, Counter: 1, Flags: dnp3codec.FlagOnline})
	if raw := s.encodeArea(FrozenCounter); raw != nil {
		t.Fatalf("encodeArea(24-bit index) = % X, want nil", raw)
	}

	// 空洞点按 0 编码，且不能把后面的值往前挤——错位后读出来的数字
	// 依然「像」合法值，这是最难靠肉眼发现的一类错误。
	s.mu.Lock()
	delete(s.points[Counter], 0)
	s.mu.Unlock()
	objs := mustObjects(t, s.encodeArea(Counter))
	if len(objs) != 2 {
		t.Fatalf("counter objects = %d, want the two indexes 0..1", len(objs))
	}
	if objs[0].Index != 0 || objs[0].Value != uint64(0) || objs[0].Flags != 0 {
		t.Fatalf("hole object = %+v, want index 0 / flags 0 / value 0", objs[0])
	}
	if objs[1].Index != 1 || objs[1].Value != uint64(42) {
		t.Fatalf("object after the hole = %+v", objs[1])
	}

	// 索引超过 0xFF 必须换 16 位限定词，否则会截断成错误的点。
	s.SetPoint(Point{Area: BinaryInput, Index: 300, Bool: true, Flags: dnp3codec.FlagOnline})
	raw := s.encodeArea(BinaryInput)
	if len(raw) < 3 {
		t.Fatalf("short binary encoding: % X", raw)
	}
	if raw[0] != dnp3codec.GroupBinaryInput || raw[1] != 2 || raw[2] != dnp3codec.QualStartStop16 {
		t.Fatalf("16-bit header = % X, want group 1 var 2 qualifier 0x01", raw[:3])
	}
	if got := binary.LittleEndian.Uint16(raw[5:7]); got != 300 {
		t.Fatalf("stop = %d, want 300", got)
	}
	objs = mustObjects(t, raw)
	if len(objs) != 301 {
		t.Fatalf("objects = %d, want 0..300", len(objs))
	}
	last := objs[len(objs)-1]
	if last.Index != 300 || last.Value != true {
		t.Fatalf("last object = %+v", last)
	}

	// 空区不产生任何字节。
	s.mu.Lock()
	s.points[AnalogOutput] = map[uint32]*Point{}
	s.mu.Unlock()
	if raw := s.encodeArea(AnalogOutput); raw != nil {
		t.Fatalf("empty area = % X, want nil", raw)
	}
}

func TestEncodeEventsAllAreasSortingAndTruncation(t *testing.T) {
	s := newTestServer(t)
	at := time.Unix(1700000000, 123000000).UTC()
	evs := []Event{
		// 模拟量输出没有事件组，必须被跳过（走静态刷新）。
		{Area: AnalogOutput, Index: 0, Class: 1, Num: 1, At: at},
		// 二进制事件的当前值在 FlagState 位里：Event.Bool 只在内部排队用，
		// 编码写的是 flags，所以这里必须把状态位带上，否则主站读到离线。
		{Area: BinaryInput, Index: 2, Class: 1, Bool: true, Flags: dnp3codec.FlagOnline | dnp3codec.FlagState, At: at},
		{Area: BinaryInput, Index: 0, Class: 1, Bool: false, Flags: dnp3codec.FlagOnline, At: at},
		{Area: DoubleBitInput, Index: 0, Class: 1, Double: 2,
			Flags: dnp3codec.FlagOnline | 2<<6, At: at},
		{Area: BinaryOutput, Index: 1, Class: 1, Bool: true, Flags: dnp3codec.FlagOnline | dnp3codec.FlagState, At: at},
		{Area: Counter, Index: 0, Class: 3, Counter: 77, Flags: dnp3codec.FlagOnline, At: at},
		{Area: FrozenCounter, Index: 0, Class: 3, Counter: 88, Flags: dnp3codec.FlagOnline, At: at},
		{Area: AnalogInput, Index: 4, Class: 2, Num: -2.25, Flags: dnp3codec.FlagOnline, At: at},
	}
	objs := mustObjects(t, s.encodeEvents(evs))

	byKey := map[string]dnp3codec.Object{}
	for _, o := range objs {
		byKey[fmt.Sprintf("%d/%d", o.Group, o.Index)] = o
	}
	want := map[string]any{
		"2/0":  false,
		"2/2":  true,
		"4/0":  uint64(2),
		"11/1": true,
		"22/0": uint64(77),
		"23/0": uint64(88),
		"32/4": -2.25,
	}
	for k, v := range want {
		o, ok := byKey[k]
		if !ok {
			t.Fatalf("missing event object %s; got %v", k, byKey)
		}
		if o.Value != v {
			t.Fatalf("event %s = %v, want %v", k, o.Value, v)
		}
		// 只有带时标的变体（组 2/4/11 用变体 2）才有 When；组 22/23/32 的
		// 事件是无时标的紧凑布局，编码时不带 When。
		switch o.Group {
		case dnp3codec.GroupBinaryEvent, dnp3codec.GroupDoubleBitEvent,
			dnp3codec.GroupBinaryOutputEvent:
			if !o.HasTime || !o.When.Equal(at) {
				t.Fatalf("event %s time = %v (has=%v), want %v", k, o.When, o.HasTime, at)
			}
		default:
			if o.HasTime {
				t.Fatalf("event %s unexpectedly carried a timestamp", k)
			}
		}
	}
	// 同一区域必须按 index 升序。
	var binaryIdx []uint32
	for _, o := range objs {
		if o.Group == dnp3codec.GroupBinaryEvent {
			binaryIdx = append(binaryIdx, o.Index)
		}
	}
	if len(binaryIdx) != 2 || binaryIdx[0] != 0 || binaryIdx[1] != 2 {
		t.Fatalf("binary event order = %v, want [0 2]", binaryIdx)
	}
	// 输出事件（组 42）不得出现。
	for _, o := range objs {
		if o.Group == 42 {
			t.Fatalf("analog output event was encoded: %+v", o)
		}
	}

	// 单个区域超过 255 条时截断到 255：8 位索引前缀装不下更多。
	many := make([]Event, 0, 300)
	for i := 0; i < 300; i++ {
		many = append(many, Event{Area: AnalogInput, Index: uint32(i), Class: 2, Num: float64(i), At: at})
	}
	objs = mustObjects(t, s.encodeEvents(many))
	if len(objs) != 255 {
		t.Fatalf("truncated events = %d, want 255", len(objs))
	}
	if objs[0].Index != 0 || objs[254].Index != 254 {
		t.Fatalf("truncation kept the wrong range: first %d last %d", objs[0].Index, objs[254].Index)
	}
}

func TestBuildReadClassesAndGroups(t *testing.T) {
	s := newTestServer(t)

	raw, hasEvents := s.buildRead([]dnp3codec.Header{
		{Group: dnp3codec.GroupClass, Variation: 1, Qualifier: dnp3codec.QualAllObjects, All: true},
	})
	if hasEvents || len(raw) == 0 {
		t.Fatalf("class 0 read: hasEvents=%v len=%d", hasEvents, len(raw))
	}
	if s.Stats().Class0Reads != 1 {
		t.Fatalf("Class0Reads = %d, want 1", s.Stats().Class0Reads)
	}

	// 非法的类变体（0 和 5）忽略，不产生字节也不报错。
	for _, v := range []byte{0, 5} {
		raw, has := s.buildRead([]dnp3codec.Header{
			{Group: dnp3codec.GroupClass, Variation: v, Qualifier: dnp3codec.QualAllObjects, All: true},
		})
		if len(raw) != 0 || has {
			t.Fatalf("class variation %d produced % X, %v", v, raw, has)
		}
	}

	// 没有事件时类 1..3 返回空。
	raw, has := s.buildRead([]dnp3codec.Header{
		{Group: dnp3codec.GroupClass, Variation: 2, Qualifier: dnp3codec.QualAllObjects, All: true},
	})
	if len(raw) != 0 || has {
		t.Fatalf("empty class 1 read = % X, %v", raw, has)
	}

	// 三类事件各自编码：类号 n 对应变体 n+1，也对应事件 Class n。
	if err := s.SetValue(BinaryInput, 1, true); err != nil { // Class 1
		t.Fatal(err)
	}
	if err := s.SetValue(AnalogInput, 0, 9.5); err != nil { // Class 2
		t.Fatal(err)
	}
	if err := s.SetValue(Counter, 0, 1001); err != nil { // Class 3
		t.Fatal(err)
	}
	for _, tc := range []struct {
		variation byte
		group     byte
	}{
		{2, dnp3codec.GroupBinaryEvent},
		{3, dnp3codec.GroupAnalogEvent},
		{4, dnp3codec.GroupCounterEvent},
	} {
		raw, has := s.buildRead([]dnp3codec.Header{
			{Group: dnp3codec.GroupClass, Variation: tc.variation, Qualifier: dnp3codec.QualAllObjects, All: true},
		})
		if !has || len(raw) == 0 {
			t.Fatalf("class variation %d: hasEvents=%v len=%d", tc.variation, has, len(raw))
		}
		objs := mustObjects(t, raw)
		if len(objs) != 1 || objs[0].Group != tc.group {
			t.Fatalf("class variation %d objects = %+v", tc.variation, objs)
		}
	}

	// 直接按组读静态值，和不认识的组静默忽略。
	for _, tc := range []struct {
		group byte
		want  byte
	}{
		{dnp3codec.GroupBinaryInput, dnp3codec.GroupBinaryInput},
		{dnp3codec.GroupDoubleBitInput, dnp3codec.GroupDoubleBitInput},
		{dnp3codec.GroupBinaryOutput, dnp3codec.GroupBinaryOutput},
		{dnp3codec.GroupCounter, dnp3codec.GroupCounter},
		{dnp3codec.GroupFrozenCounter, dnp3codec.GroupFrozenCounter},
		{dnp3codec.GroupAnalogInput, dnp3codec.GroupAnalogInput},
		{dnp3codec.GroupAnalogOutput, dnp3codec.GroupAnalogOutput},
	} {
		raw, _ := s.buildRead([]dnp3codec.Header{
			{Group: tc.group, Variation: 1, Qualifier: dnp3codec.QualAllObjects, All: true},
		})
		objs := mustObjects(t, raw)
		if len(objs) == 0 || objs[0].Group != tc.want {
			t.Fatalf("direct group %d = %+v", tc.group, objs)
		}
	}
	if raw, has := s.buildRead([]dnp3codec.Header{
		{Group: 99, Variation: 1, Qualifier: dnp3codec.QualAllObjects, All: true},
	}); len(raw) != 0 || has {
		t.Fatalf("unknown group = % X, %v", raw, has)
	}
}

// ---------------------------------------------------------------------------
// 线上回环：链路层
// ---------------------------------------------------------------------------

func TestLinkLayerHandshakeAndAddressEcho(t *testing.T) {
	s := newTestServer(t)
	c := dialSim(t, s)

	// 复位 / 探活回二级 ACK（PRM=0），地址反过来。
	for _, fn := range []byte{dnp3codec.FuncResetLink, dnp3codec.FuncTestLink} {
		c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|fn, nil)
		f, ok := c.nextFrame(time.Second)
		if !ok {
			t.Fatalf("function %d: no reply", fn)
		}
		if f.Primary() || f.Function() != dnp3codec.FuncAck {
			t.Fatalf("function %d reply = control 0x%02X fn %d, want a secondary ACK", fn, f.Control, f.Function())
		}
		if f.Dest != testMasterAddr || f.Source != DefaultLinkAddr {
			t.Fatalf("reply addresses = %d->%d, want master/outstation swapped", f.Source, f.Dest)
		}
		if len(f.Data) != 0 {
			t.Fatalf("ACK carries %d bytes of user data", len(f.Data))
		}
	}

	// 链路状态请求回二级 LINK_STATUS。
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncRequestLinkStatus, nil)
	f, ok := c.nextFrame(time.Second)
	if !ok || f.Primary() || f.Function() != dnp3codec.FuncLinkStatus {
		t.Fatalf("link status = %+v, %v", f, ok)
	}

	// 主站发来的二级帧（对用户数据的 ACK）与未知主功能码都不该有回包。
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.FuncAck, nil)
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncResetUserProcess, nil)
	if f, ok := c.nextFrame(150 * time.Millisecond); ok {
		t.Fatalf("unexpected reply: control 0x%02X fn %d", f.Control, f.Function())
	}

	// 确认用户数据必须先回链路 ACK（不是 NACK、也不带用户数据），再把
	// 应用响应发出来。
	seq := uint8(1)
	payload := dnp3codec.EncodeRequest(dnp3codec.AppControl{FIR: true, FIN: true, Seq: seq},
		dnp3codec.AppRead, mustClass(t, 0))
	chunks := dnp3codec.EncodeTransport(payload, 0)
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncConfirmedUserData, chunks[0])
	f, ok = c.nextFrame(time.Second)
	if !ok || f.Primary() || f.Function() != dnp3codec.FuncAck || len(f.Data) != 0 {
		t.Fatalf("confirmed user data first reply = %+v (control 0x%02X), want a bare ACK", f, f.Control)
	}
	if m, ok := c.readApp(time.Second); !ok || m.Function != dnp3codec.AppResponse {
		t.Fatalf("response after the ACK = %+v, %v", m, ok)
	}

	// 无确认用户数据不回链路 ACK，但同样要处理应用报文。
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData, chunks[0])
	if m, ok := c.readApp(time.Second); !ok || m.Function != dnp3codec.AppResponse {
		t.Fatalf("unconfirmed-data response = %+v, %v", m, ok)
	}

	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData, nil)
	if _, ok := c.nextFrame(150 * time.Millisecond); ok {
		t.Fatal("an empty link payload produced a response")
	}
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData,
		[]byte{dnp3codec.TransportFIR | dnp3codec.TransportFIN})
	if _, ok := c.nextFrame(150 * time.Millisecond); ok {
		t.Fatal("an empty application payload produced a response")
	}
}

// 链路复位必须把传输层重组状态一起清掉：否则复位前收到半条多帧报文，
// 复位后接着来的下一帧会被当成同一条消息的后半段，拼出一条错位的应用报文。
func TestResetClearsReassembler(t *testing.T) {
	s := newTestServer(t)
	c := dialSim(t, s)

	payload := dnp3codec.EncodeRequest(dnp3codec.AppControl{FIR: true, FIN: true, Seq: 3},
		dnp3codec.AppWrite, make([]byte, 300))
	chunks := dnp3codec.EncodeTransport(payload, 0)
	if len(chunks) < 2 {
		t.Fatalf("fixture does not span transport fragments: %d", len(chunks))
	}

	// 先发前半段（FIR，无 FIN）。
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData, chunks[0])
	// 复位链路，从站必须丢弃半条消息。
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncResetLink, nil)
	if f, ok := c.nextFrame(time.Second); !ok || f.Function() != dnp3codec.FuncAck {
		t.Fatalf("reset ack = %+v, %v", f, ok)
	}
	// 复位后到来的后半段（无 FIR）不得补完复位前那条消息。
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData, chunks[1])
	if m, ok := c.readApp(200 * time.Millisecond); ok {
		t.Fatalf("the reset did not clear the reassembler; got %+v", m)
	}
	// 重组器仍然可用：一条全新的完整报文照常得到响应。
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData, chunks[0])
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData, chunks[1])
	if m, ok := c.readApp(time.Second); !ok {
		t.Fatal("the reassembler is unusable after a reset")
	} else if m.IIN&dnp3codec.IINFuncNotSupport == 0 {
		t.Fatalf("AppWrite should be rejected with FuncNotSupport, got IIN 0x%04X", m.IIN)
	}
}

func TestBadFramesAreCountedAndSkipped(t *testing.T) {
	s := newTestServer(t)
	c := dialSim(t, s)

	// 非法长度：LEN=2 < 5。解码器跳过两个起始字节继续找下一帧。
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncResetLink, nil)
	// 先发一帧正常的复位，确认链路可用；随后发坏帧 + 好帧，验证坏帧不会
	// 让连接停止工作。
	if f, ok := c.nextFrame(time.Second); !ok || f.Function() != dnp3codec.FuncAck {
		t.Fatalf("initial reset ack = %+v, %v", f, ok)
	}

	bad := []byte{dnp3codec.Start1, dnp3codec.Start2, 2, 0, 1, 0, 100, 0, 0, 0}
	if _, err := c.nc.Write(bad); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "bad frame count", 2*time.Second, func() bool { return s.BadFrames() == 1 })

	// 头 CRC 损坏同样计入坏帧，且后续好帧仍被处理。
	good, err := dnp3codec.EncodeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncTestLink,
		DefaultLinkAddr, testMasterAddr, nil)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := append([]byte(nil), good...)
	corrupt[8] ^= 0xFF
	// 坏帧与紧跟的好帧必须在同一次写入里到达，解码器才会在同一次 Next()
	// 循环里先吐出坏帧错误、再看到后面的好帧。否则两次 Read 之间可能被
	// 拆开，测不出「坏帧后仍继续消费同段好帧」。
	merged := append(append([]byte(nil), corrupt...), good...)
	if _, err := c.nc.Write(merged); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "second bad frame", 2*time.Second, func() bool { return s.BadFrames() == 2 })
	if f, ok := c.nextFrame(time.Second); !ok || f.Function() != dnp3codec.FuncAck {
		t.Fatalf("link test after a corrupt frame = %+v, %v", f, ok)
	}
}

// ---------------------------------------------------------------------------
// 线上回环：应用层
// ---------------------------------------------------------------------------

func TestOnlineReadEventsConfirmAndIIN(t *testing.T) {
	s := newTestServer(t)
	c := dialSim(t, s)

	// 类 0：静态全量，无 CON，统计到 Class0Reads。
	c.writeApp(dnp3codec.AppRead, mustClass(t, 0))
	m, ok := c.readApp(time.Second)
	if !ok || m.Function != dnp3codec.AppResponse {
		t.Fatalf("class 0 response = %+v, %v", m, ok)
	}
	if m.Control.CON || m.IIN != 0 || len(m.Objects) == 0 {
		t.Fatalf("class 0: CON=%v IIN=0x%04X objects=%d", m.Control.CON, m.IIN, len(m.Objects))
	}
	// 响应必须回带请求的应用序号，主站才能把这条响应配到这次请求上。
	if m.Control.Seq != c.appSeq {
		t.Fatalf("response seq = %d, want %d", m.Control.Seq, c.appSeq)
	}
	st := s.Stats()
	if st.Reads != 1 || st.Class0Reads != 1 {
		t.Fatalf("Stats = %+v, want 1 read / 1 class-0", st)
	}

	// 注入 IIN：每条响应都要带上。
	s.SetIIN(dnp3codec.IINDeviceRestart)
	c.writeApp(dnp3codec.AppRead, mustClass(t, 0))
	m, ok = c.readApp(time.Second)
	if !ok || m.IIN&dnp3codec.IINDeviceRestart == 0 {
		t.Fatalf("injected IIN not present: %+v, %v", m, ok)
	}
	s.SetIIN(0)
	c.writeApp(dnp3codec.AppRead, mustClass(t, 0))
	m, ok = c.readApp(time.Second)
	if !ok || m.IIN != 0 {
		t.Fatalf("IIN after SetIIN(0) = 0x%04X (%v), want 0", m.IIN, ok)
	}

	// 事件必须置 CON；未确认前重发同一批；确认后不再出现。
	if err := s.SetValue(BinaryInput, 1, true); err != nil {
		t.Fatal(err)
	}
	c.writeApp(dnp3codec.AppRead, mustClass(t, 1))
	m, ok = c.readApp(time.Second)
	if !ok || !m.Control.CON {
		t.Fatalf("event response CON = %v (response %+v)", m.Control.CON, m)
	}
	objs := mustObjects(t, m.Objects)
	if len(objs) != 1 || objs[0].Group != dnp3codec.GroupBinaryEvent || objs[0].Index != 1 {
		t.Fatalf("event objects = %+v", objs)
	}
	if s.Inflight() != 1 {
		t.Fatalf("Inflight = %d after an unacknowledged event", s.Inflight())
	}

	c.writeApp(dnp3codec.AppRead, mustClass(t, 1))
	m, ok = c.readApp(time.Second)
	if !ok || !m.Control.CON {
		t.Fatalf("resent event: %+v, %v", m, ok)
	}
	if again := mustObjects(t, m.Objects); len(again) != 1 {
		t.Fatalf("resent events = %+v", again)
	}

	c.writeApp(dnp3codec.AppConfirm, nil)
	waitUntil(t, "confirm counter", time.Second, func() bool { return s.Stats().Confirms == 1 })
	if s.Inflight() != 0 {
		t.Fatalf("Inflight = %d after the application confirm", s.Inflight())
	}
	c.writeApp(dnp3codec.AppRead, mustClass(t, 1))
	m, ok = c.readApp(time.Second)
	if !ok || m.Control.CON || len(m.Objects) != 0 {
		t.Fatalf("read after confirm = %+v, %v", m, ok)
	}

	// 类 2 / 类 3 各自独立。
	if err := s.SetValue(AnalogInput, 0, 1.25); err != nil {
		t.Fatal(err)
	}
	if err := s.SetValue(Counter, 0, 1001); err != nil {
		t.Fatal(err)
	}
	c.writeApp(dnp3codec.AppRead, mustClass(t, 2, 3))
	m, ok = c.readApp(time.Second)
	if !ok || !m.Control.CON {
		t.Fatalf("class 2+3 response: %+v, %v", m, ok)
	}
	objs = mustObjects(t, m.Objects)
	groups := map[byte]bool{}
	for _, o := range objs {
		groups[o.Group] = true
	}
	if !groups[dnp3codec.GroupAnalogEvent] || !groups[dnp3codec.GroupCounterEvent] {
		t.Fatalf("class 2+3 groups = %v", groups)
	}
	// 事件轮询不得被算成类 0 完整性轮询：两条统计必须分开。
	if st := s.Stats(); st.Class0Reads != 3 {
		t.Fatalf("Class0Reads = %d after event polls, want the 3 explicit class-0 reads", st.Class0Reads)
	}
}

func TestOnlineEnableDisableAndUnsupportedFunctions(t *testing.T) {
	s := newTestServer(t)
	c := dialSim(t, s)

	for _, fn := range []byte{dnp3codec.AppEnableUnsolicited, dnp3codec.AppDisableUnsolicited} {
		c.writeApp(fn, mustClass(t, 1, 2, 3))
		m, ok := c.readApp(time.Second)
		if !ok || m.Function != dnp3codec.AppResponse || m.IIN != 0 || len(m.Objects) != 0 {
			t.Fatalf("function 0x%02X response = %+v, %v", fn, m, ok)
		}
		if m.Control.CON {
			t.Fatalf("function 0x%02X response set CON without events", fn)
		}
	}
	if got := s.Stats().Enables; got != 2 {
		t.Fatalf("Enables = %d, want 2", got)
	}

	// 选择-执行（SBO）明确不支持，未知功能码同样回 IINFuncNotSupport。
	for _, fn := range []byte{dnp3codec.AppSelect, dnp3codec.AppOperate, 0x0A} {
		c.writeApp(fn, nil)
		m, ok := c.readApp(time.Second)
		if !ok || m.IIN&dnp3codec.IINFuncNotSupport == 0 {
			t.Fatalf("function 0x%02X IIN = 0x%04X (%v), want FuncNotSupport", fn, m.IIN, ok)
		}
	}
}

func TestOnlineBadApplicationInputs(t *testing.T) {
	s := newTestServer(t)
	c := dialSim(t, s)

	// 截断的 READ 请求头。
	c.writeApp(dnp3codec.AppRead, []byte{dnp3codec.GroupClass, 1})
	if m, ok := c.readApp(time.Second); !ok || m.IIN&dnp3codec.IINParamError == 0 {
		t.Fatalf("truncated request header = %+v, %v", m, ok)
	}
	// 不认识的限定词。
	c.writeApp(dnp3codec.AppRead, []byte{dnp3codec.GroupClass, 1, 0xF7})
	if m, ok := c.readApp(time.Second); !ok || m.IIN&dnp3codec.IINParamError == 0 {
		t.Fatalf("bad qualifier = %+v, %v", m, ok)
	}
	// 截断的应用头（只有控制字节）。
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData,
		[]byte{dnp3codec.TransportFIR | dnp3codec.TransportFIN | 0x80})
	if m, ok := c.readApp(150 * time.Millisecond); ok {
		t.Fatalf("truncated application header produced %+v", m)
	}

	// 传输序号断裂：Reassembler 丢弃本轮，不产生响应。
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData,
		[]byte{dnp3codec.TransportFIR | 5, 0x80, dnp3codec.AppRead})
	c.writeFrame(dnp3codec.ControlDir|dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData,
		[]byte{dnp3codec.TransportSeq & 9, 0x80, dnp3codec.AppRead})
	if m, ok := c.readApp(150 * time.Millisecond); ok {
		t.Fatalf("out-of-sequence transport produced %+v", m)
	}
}

func TestOnlineDirectOperateBinary(t *testing.T) {
	s := newTestServer(t)
	c := dialSim(t, s)

	operate := func(index uint32, code byte) dnp3codec.CROB {
		t.Helper()
		raw, err := dnp3codec.CROBObjects(index, code, 1, 0, 0)
		if err != nil {
			t.Fatalf("CROBObjects: %v", err)
		}
		c.writeApp(dnp3codec.AppDirectOperate, raw)
		m, ok := c.readApp(time.Second)
		if !ok || m.Function != dnp3codec.AppResponse || m.IIN != 0 {
			t.Fatalf("operate %d/%d response = %+v, %v", index, code, m, ok)
		}
		objs := mustObjects(t, m.Objects)
		if len(objs) != 1 {
			t.Fatalf("echo = %+v, want one object", objs)
		}
		cb, ok := objs[0].Value.(dnp3codec.CROB)
		if !ok {
			t.Fatalf("echo value = %T", objs[0].Value)
		}
		return cb
	}

	// Latch On / Off / Pulse On / Off 都改输出并回成功。
	for _, tc := range []struct {
		code byte
		want bool
	}{
		{dnp3codec.CROBLatchOn, true},
		{dnp3codec.CROBLatchOff, false},
		{dnp3codec.CROBPulseOn, true},
		{dnp3codec.CROBPulseOff, false},
	} {
		before := s.Pending()
		cb := operate(0, tc.code)
		if !cb.Success() {
			t.Fatalf("code 0x%02X status = %d", tc.code, cb.Status)
		}
		if p, _ := s.Value(BinaryOutput, 0); p.Bool != tc.want {
			t.Fatalf("code 0x%02X left output %v", tc.code, p.Bool)
		}
		if s.Pending() != before+1 {
			t.Fatalf("code 0x%02X queued %d events", tc.code, s.Pending()-before)
		}
	}

	// NUL 只回状态、不改输出、不产生事件。
	before := s.Pending()
	cb := operate(0, 0x00)
	if !cb.Success() {
		t.Fatalf("NUL status = %d", cb.Status)
	}
	if p, _ := s.Value(BinaryOutput, 0); p.Bool {
		t.Fatal("NUL changed the output")
	}
	if s.Pending() != before {
		t.Fatal("NUL queued an event")
	}

	// 未知索引：回 unsupported，主站必须能从 status 看到拒绝。
	cb = operate(9, dnp3codec.CROBLatchOn)
	if cb.Status != CROBNotSupported {
		t.Fatalf("missing index status = %d, want %d", cb.Status, CROBNotSupported)
	}

	// 非法控制码：格式错误，输出不变。
	p0, _ := s.Value(BinaryOutput, 0)
	cb = operate(0, 0x7F)
	if cb.Status != CROBFormatError {
		t.Fatalf("bad code status = %d, want %d", cb.Status, CROBFormatError)
	}
	if p, _ := s.Value(BinaryOutput, 0); p.Bool != p0.Bool {
		t.Fatal("a rejected control changed the output")
	}

	if got := s.Stats().Controls; got != 7 {
		t.Fatalf("Controls = %d, want 7", got)
	}
}

func TestOnlineDirectOperateAnalog(t *testing.T) {
	s := newTestServer(t)
	c := dialSim(t, s)

	operate := func(index uint32, variation byte, v float64) dnp3codec.Object {
		t.Helper()
		raw, err := dnp3codec.AnalogOutputObjects(index, variation, v)
		if err != nil {
			t.Fatalf("AnalogOutputObjects: %v", err)
		}
		c.writeApp(dnp3codec.AppDirectOperate, raw)
		m, ok := c.readApp(time.Second)
		if !ok || m.Function != dnp3codec.AppResponse || m.IIN != 0 {
			t.Fatalf("analog operate response = %+v, %v", m, ok)
		}
		objs := mustObjects(t, m.Objects)
		if len(objs) != 1 {
			t.Fatalf("echo = %+v", objs)
		}
		return objs[0]
	}

	// 四个变体各自回显同样的 variation，且 CommandStatus = 0。
	for _, tc := range []struct {
		variation byte
		value     float64
	}{
		{1, 12},    // int32
		{2, -7},    // int16
		{3, 3.5},   // float32
		{4, -2.25}, // float64
	} {
		o := operate(0, tc.variation, tc.value)
		if o.Group != dnp3codec.GroupAnalogOutputBlock || o.Variation != tc.variation {
			t.Fatalf("variation %d echo = group %d var %d", tc.variation, o.Group, o.Variation)
		}
		if !o.HasCmdStatus || o.CmdStatus != CROBSuccess {
			t.Fatalf("variation %d CommandStatus = %d (has=%v)", tc.variation, o.CmdStatus, o.HasCmdStatus)
		}
		if p, _ := s.Value(AnalogOutput, 0); p.Num != tc.value {
			t.Fatalf("variation %d stored %v, want %v", tc.variation, p.Num, tc.value)
		}
	}

	// 未知索引回 not-supported。
	if o := operate(9, 1, 1); o.CmdStatus != CROBNotSupported {
		t.Fatalf("missing analog index status = %d", o.CmdStatus)
	}

	// 畸形对象区（头截断）→ IINParamError。
	c.writeApp(dnp3codec.AppDirectOperate, []byte{dnp3codec.GroupCROB, 1, dnp3codec.QualIndex8})
	if m, ok := c.readApp(time.Second); !ok || m.IIN&dnp3codec.IINParamError == 0 {
		t.Fatalf("malformed DirectOperate = %+v, %v", m, ok)
	}

	// 非命令组被忽略，但仍回一条空响应。
	hdr, err := dnp3codec.EncodeHeader(dnp3codec.GroupBinaryInput, 1, dnp3codec.QualAllObjects, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	c.writeApp(dnp3codec.AppDirectOperate, hdr)
	if m, ok := c.readApp(time.Second); !ok || m.Function != dnp3codec.AppResponse || len(m.Objects) != 0 {
		t.Fatalf("non-command group = %+v, %v", m, ok)
	}
}

func TestOnlineMultiFrameResponse(t *testing.T) {
	s := newTestServer(t)
	// 扩大类 0 响应，强制跨多个传输片段：从站的传输序号必须逐片递增，
	// 主站侧的 Reassembler 才能拼回一条完整报文。
	for i := uint32(0); i < 200; i++ {
		s.SetPoint(Point{Area: AnalogInput, Index: i, Num: float64(i), Flags: dnp3codec.FlagOnline})
	}
	c := dialSim(t, s)
	c.writeApp(dnp3codec.AppRead, mustClass(t, 0))
	m, ok := c.readApp(2 * time.Second)
	if !ok {
		t.Fatal("no response to a multi-fragment read")
	}
	objs := mustObjects(t, m.Objects)
	// 7 个区域 + 追加的 200 个模拟量输入（默认 4 个里 index 重的会被覆盖）。
	if len(objs) < 200 {
		t.Fatalf("multi-fragment objects = %d", len(objs))
	}
	found := false
	for _, o := range objs {
		if o.Group == dnp3codec.GroupAnalogInput && o.Index == 199 && o.Value == float64(199) {
			found = true
		}
	}
	if !found {
		t.Fatal("the tail of a multi-fragment response was lost")
	}
}

// ---------------------------------------------------------------------------
// 后台 tick
// ---------------------------------------------------------------------------

// 裸 NewServer（未调 SetAutoChange）必须默认开着自动变化：这是从站开箱即
// 用的行为，测试辅助函数里关掉它只是为了避免干扰，不能反推成默认关闭。
func TestAutoChangeEnabledByDefault(t *testing.T) {
	s, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer func() { _ = s.Close() }()

	bi0, _ := s.Value(BinaryInput, 0)
	waitUntil(t, "the default auto-change tick", 4*time.Second, func() bool {
		bi, _ := s.Value(BinaryInput, 0)
		return bi.Bool != bi0.Bool
	})
}

func TestAutoChangeTick(t *testing.T) {
	s := newTestServer(t)

	bi0, _ := s.Value(BinaryInput, 0)
	ctr0, _ := s.Value(Counter, 0)
	pending := s.Pending()

	s.SetAutoChange(true)
	waitUntil(t, "the first automatic tick", 4*time.Second, func() bool {
		bi, _ := s.Value(BinaryInput, 0)
		ctr, _ := s.Value(Counter, 0)
		return bi.Bool != bi0.Bool && ctr.Counter == ctr0.Counter+1
	})
	if s.Pending() < pending+2 {
		t.Fatalf("tick queued %d events, want at least 2", s.Pending()-pending)
	}

	// 关掉自动变化后必须真的停下来。
	s.SetAutoChange(false)
	stable, _ := s.Value(BinaryInput, 0)
	stableCtr, _ := s.Value(Counter, 0)
	time.Sleep(1200 * time.Millisecond)
	if now, _ := s.Value(BinaryInput, 0); now.Bool != stable.Bool {
		t.Fatal("a binary point changed after SetAutoChange(false)")
	}
	if now, _ := s.Value(Counter, 0); now.Counter != stableCtr.Counter {
		t.Fatal("a counter changed after SetAutoChange(false)")
	}

	// 默认点被删掉时 tick 不能空指针。重新打开自动变化并等一个周期。
	s.mu.Lock()
	delete(s.points[BinaryInput], 0)
	delete(s.points[Counter], 0)
	s.mu.Unlock()
	s.SetAutoChange(true)
	time.Sleep(1200 * time.Millisecond)
	if _, ok := s.Value(BinaryInput, 0); ok {
		t.Fatal("deleted point came back")
	}
}
