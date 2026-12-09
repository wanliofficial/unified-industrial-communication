package vigor

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	vigsim "uic/internal/sim/vigor"
	"uic/internal/transport"
)

// 丰炜 Vigor 走 DLE ACK/STX … DLE ETX + BCC 定界，没有长度字段，命令区里的 DLE
// 以 10 10 转义出现；字设备整字读写、位设备整点读写、字设备布尔点位走 D.b/R.b
// 原子位写。这些语义在内存流上测不出一帧分多次到达、DLE 拆包、转义折叠这类真实
// 故障。因此正常读写走「真 TCP + 内置 sim/vigor 从站」回环，要模拟建链后断线则
// 用可拔线代理（killProxy），要注入内置从站不会产生的异常应答（字数不符、错站号、
// 坏 BCC、错误码）则用可编程链路（scriptedLink / progLink）。
//
// happy path 的跨包回归由 internal/sim/vigor 的站内测试经 -coverpkg 覆盖；本文件
// 与 driver_more_test.go 聚焦驱动自身的边界与错误分支：建链/关闭/探活、空 span/
// 混区/未知区、多段多帧拆分、字/位读写、字设备布尔点位、可取消上下文、写闸门与
// 类型/范围错误、exchange 的 deadline/静默期/断线/坏帧/错站号，以及纯函数
// spanWordRange/spanBitRange/decodeWordPoint/orderFor/pointWords/reqWords/
// qualityOf/isTimeout/classify。

// ---------------------------------------------------------------------------
// 测试替身：可编程链路
// ---------------------------------------------------------------------------

type scriptedLink struct {
	mu       sync.Mutex
	buf      []byte
	respond  func(req []byte) []byte
	writeErr error
	readErr  error
}

func (l *scriptedLink) Write(p []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.writeErr != nil {
		return l.writeErr
	}
	if l.respond != nil {
		l.buf = append(l.buf, l.respond(append([]byte(nil), p...))...)
	}
	return nil
}

func (l *scriptedLink) ReadFull(n int) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buf) < n {
		if l.readErr != nil {
			return nil, l.readErr
		}
		return nil, io.EOF
	}
	out := append([]byte(nil), l.buf[:n]...)
	l.buf = l.buf[n:]
	return out, nil
}

func (l *scriptedLink) SetDeadline(time.Time) error { return nil }
func (l *scriptedLink) Drain() error                { return nil }
func (l *scriptedLink) Lock()                       {}
func (l *scriptedLink) Unlock()                     {}
func (l *scriptedLink) Close() error                { return nil }

// progLink 按调用次数返回应答，并记录最近一次设的截止时间（验证 exchange 用了
// ctx 的 deadline 而非内建兜底）。
type progLink struct {
	mu       sync.Mutex
	buf      []byte
	calls    int
	respond  func(call int, req []byte) []byte
	writeErr error
	dl       time.Time
	dlSet    bool
}

func (l *progLink) Write(p []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	if l.writeErr != nil {
		return l.writeErr
	}
	if l.respond != nil {
		l.buf = append(l.buf, l.respond(l.calls, append([]byte(nil), p...))...)
	}
	return nil
}

func (l *progLink) ReadFull(n int) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buf) < n {
		return nil, io.EOF
	}
	out := append([]byte(nil), l.buf[:n]...)
	l.buf = l.buf[n:]
	return out, nil
}

func (l *progLink) SetDeadline(t time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dl = t
	l.dlSet = true
	return nil
}
func (l *progLink) Drain() error { return nil }
func (l *progLink) Lock()        {}
func (l *progLink) Unlock()      {}
func (l *progLink) Close() error { return nil }

func scriptConn(resp []byte) *conn {
	return &conn{
		link:    &scriptedLink{respond: func([]byte) []byte { return resp }},
		station: 0,
		devID:   "plc1",
		timeout: time.Second,
	}
}

// ---------------------------------------------------------------------------
// 测试替身：可拔线 TCP 代理
// ---------------------------------------------------------------------------

type killProxy struct {
	ln    net.Listener
	up    string
	mu    sync.Mutex
	conns []net.Conn
	done  bool
}

func newKillProxy(t *testing.T, up string) *killProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("proxy listen: %v", err)
	}
	p := &killProxy{ln: ln, up: up}
	go p.serve()
	t.Cleanup(p.kill)
	return p
}

func (p *killProxy) addr() string { return p.ln.Addr().String() }

func (p *killProxy) serve() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		go p.handle(c)
	}
}

func (p *killProxy) handle(c net.Conn) {
	u, err := net.Dial("tcp", p.up)
	if err != nil {
		_ = c.Close()
		return
	}
	p.track(c)
	p.track(u)
	go func() {
		_, _ = io.Copy(u, c)
		_ = u.Close()
	}()
	_, _ = io.Copy(c, u)
	_ = c.Close()
}

func (p *killProxy) track(c net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		_ = c.Close()
		return
	}
	p.conns = append(p.conns, c)
}

func (p *killProxy) kill() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		return
	}
	p.done = true
	_ = p.ln.Close()
	for _, c := range p.conns {
		_ = c.Close()
	}
}

// ---------------------------------------------------------------------------
// 建链：内置从站 + 连接
// ---------------------------------------------------------------------------

type simServer struct {
	srv *vigsim.Server
}

func newSim(t *testing.T) *simServer {
	t.Helper()
	srv, err := vigsim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start sim: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return &simServer{srv: srv}
}

func (s *simServer) Addr() string { return s.srv.Addr() }

func open(t *testing.T, srv *simServer) driver.Conn {
	t.Helper()
	ch := model.Channel{
		ID:        "ch-vigor",
		Protocol:  "vigor",
		Transport: model.Transport{Kind: "tcp", Address: srv.Addr()},
		Timeout:   model.Duration(2 * time.Second),
	}
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device:  model.Device{ID: "plc1", ChannelID: ch.ID, Enabled: true},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func ctx() context.Context { return context.Background() }

func wordRef(id, area string, offset, length int, dt model.DataType) driver.PointRef {
	return driver.PointRef{
		ID:       id,
		Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: offset, Bit: -1, Length: length},
		DataType: dt,
		Length:   length,
	}
}

func bitRef(id, area string, offset int) driver.PointRef {
	return driver.PointRef{
		ID:       id,
		Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: offset, Bit: -1},
		DataType: model.TypeBool,
		Length:   1,
	}
}

func boolWordRef(id, area string, offset, bit int) driver.PointRef {
	return driver.PointRef{
		ID:       id,
		Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: offset, Bit: bit, Length: 1},
		DataType: model.TypeBool,
		Length:   1,
	}
}

// ---------------------------------------------------------------------------
// 元数据 / 构造
// ---------------------------------------------------------------------------

func TestNewWithSerial(t *testing.T) {
	op := func(transport.SerialConfig) (transport.Stream, error) { return nil, nil }
	d := NewWithSerial(op)
	if d == nil || d.serial == nil {
		t.Fatal("NewWithSerial 应保留注入的串口打开器")
	}
}

// ---------------------------------------------------------------------------
// 建链 / 关闭 / 探活
// ---------------------------------------------------------------------------

func TestOpenTCPMissingAddress(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "vigor",
			Transport: model.Transport{Kind: "tcp", Address: "  "}},
		Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true},
	})
	if err == nil {
		t.Fatal("缺地址的 tcp 应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestOpenTCPUnreachable(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "vigor",
			Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"}},
		Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true},
	})
	if err == nil {
		t.Fatal("不可达地址应报错")
	}
	if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestOpenBadTransportKind(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "vigor",
			Transport: model.Transport{Kind: "udp", Address: "127.0.0.1:1"}},
		Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true},
	})
	if err == nil {
		t.Fatal("未知承载应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestOpenBadStation(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "vigor",
			Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"}},
		Device: model.Device{ID: "plc1", ChannelID: "ch", UnitID: 255, Enabled: true},
	})
	if err == nil {
		t.Fatal("站号 255 应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestOpenSuccess(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	if c == nil {
		t.Fatal("合法建链应返回连接")
	}
}

func TestCloseIdempotent(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	if err := c.Close(); err != nil {
		t.Fatalf("首次 Close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("重复 Close 应无错: %v", err)
	}
}

func TestProbeOK(t *testing.T) {
	srv := newSim(t)
	srv.srv.SetWord("d", 0, 0x1234)
	c := open(t, srv)
	if err := c.Probe(ctx()); err != nil {
		t.Fatalf("probe: %v", err)
	}
}

func TestProbeClosedConn(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	_ = c.Close()
	if err := c.Probe(ctx()); err == nil {
		t.Fatal("已关闭连接的 probe 应报错")
	} else if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestProbeNoResponse(t *testing.T) {
	c := scriptConn(nil)
	if err := c.Probe(ctx()); err == nil {
		t.Fatal("无应答的 probe 应报错")
	} else if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

// ---------------------------------------------------------------------------
// Read：正常字/位/多字/多段/多帧
// ---------------------------------------------------------------------------

func TestReadEmptySpans(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	got, err := c.Read(ctx(), nil)
	if err != nil {
		t.Fatalf("空 span 不应报错: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("空 span 不应产生样本: %+v", got)
	}
}

func TestReadClosedConn(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	_ = c.Close()
	got, err := c.Read(ctx(), []driver.ReadSpan{{ID: "s1", Points: []driver.PointRef{wordRef("d0", "d", 0, 1, model.TypeUint16)}}})
	if err == nil {
		t.Fatal("已关闭连接的 Read 应报错")
	}
	if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 0 {
		t.Fatalf("关闭连接不应产生样本: %+v", got)
	}
}

func TestReadWordRoundTrip(t *testing.T) {
	srv := newSim(t)
	srv.srv.SetWord("d", 0, 0x1234)
	srv.srv.SetWord("d", 1, 0xBEEF)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1",
		Points: []driver.PointRef{
			wordRef("d0", "d", 0, 1, model.TypeUint16),
			wordRef("d1", "d", 1, 1, model.TypeUint16),
		},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if uint16(byID["d0"].Value.Num) != 0x1234 || uint16(byID["d1"].Value.Num) != 0xBEEF {
		t.Fatalf("字值错误: %+v", byID)
	}
}

func TestReadMultiWord32(t *testing.T) {
	// uint32 占 2 字；字设备按 CDAB（低字在前）解释。d0=低字 0x5678、d1=高字 0x1234
	// → 0x12345678。
	srv := newSim(t)
	srv.srv.SetWord("d", 0, 0x5678)
	srv.srv.SetWord("d", 1, 0x1234)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{wordRef("d0", "d", 0, 2, model.TypeUint32)},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if uint32(got[0].Value.Num) != 0x12345678 {
		t.Fatalf("d0 = %#x, want 0x12345678", uint32(got[0].Value.Num))
	}
}

func TestReadMultiSpan(t *testing.T) {
	srv := newSim(t)
	srv.srv.SetWord("d", 0, 0x00AA)
	srv.srv.SetWord("d", 16, 0x00BB)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{
		{ID: "s1", Points: []driver.PointRef{wordRef("d0", "d", 0, 1, model.TypeUint16)}},
		{ID: "s2", Points: []driver.PointRef{wordRef("d16", "d", 16, 1, model.TypeUint16)}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := map[string]float64{}
	for _, s := range got {
		byID[s.PointID] = s.Value.Num
	}
	if uint16(byID["d0"]) != 0x00AA || uint16(byID["d16"]) != 0x00BB {
		t.Fatalf("多 span 值错误: %+v", byID)
	}
}

func TestReadBitRoundTrip(t *testing.T) {
	srv := newSim(t)
	srv.srv.SetBit("x", 0, true)
	srv.srv.SetBit("x", 1, false)
	srv.srv.SetBit("x", 2, true)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1",
		Points: []driver.PointRef{
			bitRef("x0", "x", 0),
			bitRef("x1", "x", 1),
			bitRef("x2", "x", 2),
		},
	}})
	if err != nil {
		t.Fatalf("read bit: %v", err)
	}
	byID := map[string]bool{}
	for _, s := range got {
		byID[s.PointID] = s.Value.Bool
	}
	if !byID["x0"] || byID["x1"] || !byID["x2"] {
		t.Fatalf("位值错误: %+v", byID)
	}
}

func TestReadWordBool(t *testing.T) {
	// 字设备上的布尔点位：读整字取位。D0 = 0b101（bit0=1,bit1=0,bit2=1）。
	srv := newSim(t)
	srv.srv.SetWord("d", 0, 0b101)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{boolWordRef("d0.0", "d", 0, 0), boolWordRef("d0.2", "d", 0, 2)},
	}})
	if err != nil {
		t.Fatalf("read bool word: %v", err)
	}
	byID := map[string]bool{}
	for _, s := range got {
		byID[s.PointID] = s.Value.Bool
	}
	if !byID["d0.0"] || !byID["d0.2"] {
		t.Fatalf("字设备取位错误: %+v", byID)
	}
}

func TestReadWordMultiChunk(t *testing.T) {
	// 一个 span 跨 130 字 → 至少 3 帧（每帧 ≤64 字），验证多帧拼接。
	srv := newSim(t)
	for i := 0; i < 130; i += 2 {
		srv.srv.SetWord("d", i, uint16(i))
	}
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{wordRef("big", "d", 0, 130, model.TypeBytes)},
	}})
	if err != nil {
		t.Fatalf("read multi-chunk: %v", err)
	}
	if len(got) != 1 || got[0].Err != nil {
		t.Fatalf("got %+v", got)
	}
}

func TestReadBitMultiChunk(t *testing.T) {
	// 一个 span 跨 1100 位 → 至少 2 帧（每帧 ≤1024 位）。
	srv := newSim(t)
	for i := 0; i < 1100; i += 100 {
		srv.srv.SetBit("m", i, true)
	}
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{bitRef("m0", "m", 0), bitRef("m1099", "m", 1099)},
	}})
	if err != nil {
		t.Fatalf("read bit multi-chunk: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d samples, want 2", len(got))
	}
}

func TestReadCanceledContextMarksRemaining(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	cc, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := c.Read(cc, []driver.ReadSpan{
		{ID: "s1", Points: []driver.PointRef{wordRef("d0", "d", 0, 1, model.TypeUint16)}},
		{ID: "s2", Points: []driver.PointRef{wordRef("d1", "d", 1, 1, model.TypeUint16)}},
	})
	if err == nil {
		t.Fatal("已取消 ctx 的读应报错")
	}
	if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 2 {
		t.Fatalf("got %d samples, want 2", len(got))
	}
	for _, s := range got {
		if s.Err == nil {
			t.Fatalf("%s 应失败: %+v", s.PointID, s)
		}
	}
}

func TestReadLinkFailureSkipsUnattemptedSpans(t *testing.T) {
	// 第一 span 读失败（断链）后，后续 span 必须直接标失败而不再发读：用一个第一帧
	// 失败、后续帧可成功的链路验证——若真去读第二 span 会「成功」，正是要禁止的。
	okFrame := buildWordResponse(0, []uint16{0x1234})
	l := &progLink{respond: func(call int, _ []byte) []byte {
		if call == 1 {
			return nil // 第一 span：断链
		}
		return okFrame
	}}
	c := &conn{link: l, station: 0, devID: "plc1", timeout: time.Second}
	got, err := c.Read(ctx(), []driver.ReadSpan{
		{ID: "s1", Points: []driver.PointRef{wordRef("d0", "d", 0, 1, model.TypeUint16)}},
		{ID: "s2", Points: []driver.PointRef{wordRef("d1", "d", 1, 1, model.TypeUint16)}},
	})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("断链应上抛链路错: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if byID["d1"].Err == nil {
		t.Fatalf("断链后第二 span 不应被读（应直接标失败）: %+v", got)
	}
	l.mu.Lock()
	calls := l.calls
	l.mu.Unlock()
	if calls != 1 {
		t.Fatalf("断链后不应再发读：Write 次数 = %d, want 1", calls)
	}
}

// ---------------------------------------------------------------------------
// Write：正常字/位/字设备布尔原子写
// ---------------------------------------------------------------------------

func TestWriteClosedConn(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	_ = c.Close()
	res, err := c.Write(ctx(), []driver.WriteRequest{{PointID: "d0",
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1)}})
	if err == nil {
		t.Fatal("已关闭连接的写应报错")
	}
	if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 0 {
		t.Fatalf("关闭连接不应有结果: %+v", res)
	}
}

func TestWriteWord16(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{{PointID: "d0",
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 0x0063)}})
	if err != nil || !res[0].OK {
		t.Fatalf("写 16 位失败: %v %v", err, res[0].Err)
	}
	if srv.srv.Word("d", 0) != 0x0063 {
		t.Fatalf("sim D0 = %04X, want 0063", srv.srv.Word("d", 0))
	}
}

func TestWriteWord32(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{{PointID: "d0",
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 2, Bit: -1},
		DataType: model.TypeUint32, Value: model.NumValue(model.TypeUint32, 0x12345678)}})
	if err != nil || !res[0].OK {
		t.Fatalf("写 32 位失败: %v %v", err, res[0].Err)
	}
	// CDAB（低字在前）：D0=低字 0x5678、D1=高字 0x1234。
	if srv.srv.Word("d", 0) != 0x5678 || srv.srv.Word("d", 1) != 0x1234 {
		t.Fatalf("sim D0..1 = %04X %04X, want 5678 1234", srv.srv.Word("d", 0), srv.srv.Word("d", 1))
	}
}

func TestWriteBitDevice(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{{PointID: "x0",
		Address:  model.Address{Kind: model.AddressRegister, Area: "x", Offset: 0, Bit: -1},
		DataType: model.TypeBool, Value: model.BoolValue(true)}})
	if err != nil || !res[0].OK {
		t.Fatalf("写位设备失败: %v %v", err, res[0].Err)
	}
	if !srv.srv.Bit("x", 0) {
		t.Fatal("sim X0 应为 true")
	}
}

func TestWriteBitOnReg(t *testing.T) {
	// 字设备布尔点位走 D.b/R.b 原子位写：置 D0.3 后读字应为 0b1000。
	srv := newSim(t)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{{PointID: "d0.3",
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: 3},
		DataType: model.TypeBool, Value: model.BoolValue(true)}})
	if err != nil || !res[0].OK {
		t.Fatalf("原子位写失败: %v %v", err, res[0].Err)
	}
	if srv.srv.Word("d", 0) != 0b1000 {
		t.Fatalf("sim D0 = %04X, want 0008", srv.srv.Word("d", 0))
	}
	// 复位该位。
	res, err = c.Write(ctx(), []driver.WriteRequest{{PointID: "d0.3",
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: 3},
		DataType: model.TypeBool, Value: model.BoolValue(false)}})
	if err != nil || !res[0].OK {
		t.Fatalf("原子位复位失败: %v %v", err, res[0].Err)
	}
	if srv.srv.Word("d", 0) != 0 {
		t.Fatalf("sim D0 = %04X, want 0000", srv.srv.Word("d", 0))
	}
}

func TestWriteCanceledContext(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	cc, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := c.Write(cc, []driver.WriteRequest{
		{PointID: "a", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
			DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1)},
		{PointID: "b", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 1, Bit: -1},
			DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 2)},
	})
	if err == nil {
		t.Fatal("已取消 ctx 的写应报错")
	}
	if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 2 {
		t.Fatalf("got %d results, want 2", len(res))
	}
	for _, r := range res {
		if r.OK {
			t.Fatalf("取消后不应有成功项: %+v", res)
		}
	}
}

// ---------------------------------------------------------------------------
// 可拔线代理：建链后断线，下一次读立即看到 EOF
// ---------------------------------------------------------------------------

func TestReadAfterLinkDrop(t *testing.T) {
	srv := newSim(t)
	p := newKillProxy(t, srv.Addr())
	ch := model.Channel{ID: "ch", Protocol: "vigor",
		Transport: model.Transport{Kind: "tcp", Address: p.addr()}}
	cc, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device:  model.Device{ID: "plc1", ChannelID: "ch", Enabled: true},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer cc.Close()
	p.kill()
	got, err := cc.Read(context.Background(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{wordRef("d0", "d", 0, 1, model.TypeUint16)},
	}})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("拔线后读应断链: %v", err)
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填错误样本: %+v", got)
	}
}
