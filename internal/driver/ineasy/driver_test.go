package ineasy

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	inecodec "uic/internal/codec/ineasy"
	"uic/internal/driver"
	"uic/internal/model"
	simineasy "uic/internal/sim/ineasy"
)

// 汇川 EasyNet 是以太网私有协议（B 档逆向、未经真机验证）。主站链路的故障几乎
// 都来自「帧头 0xAA 0xBB + len 定界 + CRC16-Modbus + 扁平地址小端字」，内存流测不
// 出一帧分多次到达、缓冲区跨帧残留这类真实故障。因此正常读写走「真 TCP + 内置
// sim/ineasy 从站」回环，要模拟建链后断线则用可拔线代理（killProxy），要注入内置
// 从站不会产生、但现场会出现的异常应答（坏 CRC、短帧、字数不符）则用可编程链路
// （scriptedLink / progLink）。
//
// happy path 的跨包回归由 internal/sim/ineasy 的站内测试经 -coverpkg 覆盖；本文件
// 与 driver_more_test.go 聚焦驱动自身的边界与错误分支：建链/关闭/探活、空 span/
// 关闭连接、各类错误码分类、可取消上下文、写闸门与类型/范围错误、exchange 的
// deadline/断线，以及纯函数 orderFor/easyOrder/le16/pointWords/reqWords/qualityOf/
// isTimeout。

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
	srv *simineasy.Server
}

func newSim(t *testing.T) *simServer {
	t.Helper()
	srv, err := simineasy.NewServer("127.0.0.1:0")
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
		ID:        "ch-ineasy",
		Protocol:  "ineasy",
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

func wordRef(id string, addr int, length int) driver.PointRef {
	dt := model.TypeUint16
	switch length {
	case 2:
		dt = model.TypeUint32
	case 4:
		dt = model.TypeUint64
	}
	return driver.PointRef{
		ID: id, Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: addr, Bit: -1, Length: length},
		DataType: dt,
	}
}

// ---------------------------------------------------------------------------
// 建链 / 选项
// ---------------------------------------------------------------------------

func TestOpenTCPMissingAddress(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "ineasy",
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
	// 指向必然拒绝连接的端口：拨号失败表现为断链（可重试）。
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "ineasy",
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

func TestOpenSuccess(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	if c == nil {
		t.Fatal("合法建链应返回连接")
	}
}

func TestOpenHandshakeFree(t *testing.T) {
	// EasyNet 建链不发握手：直接返回即可用。
	srv := newSim(t)
	c := open(t, srv)
	if err := c.Probe(ctx()); err != nil {
		t.Fatalf("probe: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 关闭 / 探活
// ---------------------------------------------------------------------------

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
	srv.srv.SetWord(0, 0x1234)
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
	// 脚本链路对应答沉默：probe 读地址 0 时收不到帧，表现为断链。
	c := scriptConn(nil)
	if err := c.Probe(ctx()); err == nil {
		t.Fatal("无应答的 probe 应报错")
	} else if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

// ---------------------------------------------------------------------------
// Read：空 span / 关闭 / 多字 / 多 span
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
	got, err := c.Read(ctx(), []driver.ReadSpan{{ID: "s1", Points: []driver.PointRef{wordRef("d0", 0, 1)}}})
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

func TestReadMultiWord(t *testing.T) {
	// 32 位（2 字）读：sim 按小端存 lo/hi，主站应还原出 0x12345678。
	srv := newSim(t)
	srv.srv.SetWord(0x100, 0x5678)
	srv.srv.SetWord(0x101, 0x1234)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{wordRef("d100", 0x100, 2)},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 1 || got[0].Err != nil {
		t.Fatalf("got %+v", got)
	}
	if uint32(got[0].Value.Num) != 0x12345678 {
		t.Fatalf("d100 = %#x, want 0x12345678", uint32(got[0].Value.Num))
	}
}

func TestReadMultiSpan(t *testing.T) {
	// 两个 span：第二个 span 的起点独立计算，各自一段连续读。
	srv := newSim(t)
	srv.srv.SetWord(0, 0x00AA)
	srv.srv.SetWord(0x10, 0x00BB)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{
		{ID: "s1", Points: []driver.PointRef{wordRef("d0", 0, 1)}},
		{ID: "s2", Points: []driver.PointRef{wordRef("d16", 0x10, 1)}},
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

func TestReadLinkFailureStopsRemainingSpans(t *testing.T) {
	// 第一 span 读时链路断（脚本链路无应答）→ 后续 span 全部标失败。
	c := scriptConn(nil)
	got, err := c.Read(ctx(), []driver.ReadSpan{
		{ID: "s1", Points: []driver.PointRef{wordRef("d0", 0, 1)}},
		{ID: "s2", Points: []driver.PointRef{wordRef("d1", 1, 1)}},
	})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("断链应上抛链路错: %v", err)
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
	// 链路失败是「断链」策略，不是「重试」：第一 span 读失败（断链）后，后续 span
	// 必须直接标失败而**不再发起读**。用一个第一帧失败、后续帧可成功的链路验证：
	// 若驱动失败后仍去读第二 span，第二 span 会成功——这正是要禁止的。
	okFrame, _ := inecodec.BuildResponse(inecodec.FcRead, []byte{0x34, 0x12})
	l := &progLink{respond: func(call int, _ []byte) []byte {
		if call == 1 {
			return nil // 第一 span：断链
		}
		return okFrame // 若真去读第二 span，会“成功”
	}}
	c := &conn{link: l, devID: "plc1", timeout: time.Second}
	got, err := c.Read(ctx(), []driver.ReadSpan{
		{ID: "s1", Points: []driver.PointRef{wordRef("d0", 0, 1)}},
		{ID: "s2", Points: []driver.PointRef{wordRef("d1", 1, 1)}},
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

func TestReadCanceledContextMarksRemaining(t *testing.T) {
	// ctx 在读循环前已取消：剩余 span 的点位都要标失败，整轮报超时。
	srv := newSim(t)
	c := open(t, srv)
	cc, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := c.Read(cc, []driver.ReadSpan{
		{ID: "s1", Points: []driver.PointRef{wordRef("d0", 0, 1)}},
		{ID: "s2", Points: []driver.PointRef{wordRef("d1", 1, 1)}},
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

// ---------------------------------------------------------------------------
// Write：单字 / 多字 / 关闭 / 取消
// ---------------------------------------------------------------------------

func TestWriteClosedConn(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	_ = c.Close()
	res, err := c.Write(ctx(), []driver.WriteRequest{{
		PointID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1),
	}})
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
	// 16 位（1 字）写：走 BuildWriteSingle，写 0x0063 应真的落盘。
	srv := newSim(t)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{{
		PointID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 0x0063),
	}})
	if err != nil || !res[0].OK {
		t.Fatalf("写 16 位失败: %v %v", err, res[0].Err)
	}
	if srv.srv.Word(0) != 0x0063 {
		t.Fatalf("sim d0 = %04X, want 0063", srv.srv.Word(0))
	}
}

func TestWriteWord32(t *testing.T) {
	// 32 位（2 字）写：走 BuildWriteMulti，低字在前落盘。
	srv := newSim(t)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{{
		PointID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 2, Bit: -1},
		DataType: model.TypeUint32, Value: model.NumValue(model.TypeUint32, 0x12345678),
	}})
	if err != nil || !res[0].OK {
		t.Fatalf("写 32 位失败: %v %v", err, res[0].Err)
	}
	if srv.srv.Word(0) != 0x5678 || srv.srv.Word(1) != 0x1234 {
		t.Fatalf("sim d0..1 = %04X %04X, want 5678 1234", srv.srv.Word(0), srv.srv.Word(1))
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
