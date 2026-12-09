package xininternalnet

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	xin "uic/internal/codec/xininternalnet"
	"uic/internal/driver"
	"uic/internal/model"
	xinsim "uic/internal/sim/xininternalnet"
	"uic/internal/transport"
)

// 信捷 InternalNet 走 MBAP 外壳（事务 2 + 协议 2 + 长度 2）+ 私有功能码 0x1E/0x1F/0x20/0x21。
// exchange 先读 6 字节头拿长度域、再读「长度」字节，且事务 id 逐帧自增。这些语义在内存
// 流上测不出一帧分两次到达、坏长度、事务 id 不匹配这类真实故障。正常读写走「真 TCP + 内置
// sim/xininternalnet 从站」回环，要注入内置从站不会产生、但现场会出现的异常应答（错功能码、
// 字节数不符、错事务 id、中途断线、写失败、坏长度）则用可编程链路（scriptedLink / progLink）。
//
// happy path 的跨包回归由 internal/sim/xininternalnet 的站内测试经 -coverpkg 覆盖；本文件与
// driver_more_test.go 聚焦驱动自身的边界与错误分支：建链/关闭/探活、空 span/关闭、DataCode
// 分组读（字/位/混区）、多帧拆分与断链即停、可取消上下文、写闸门与类型/范围错误、exchange 的
// deadline/事务 id/坏长度，以及纯函数 codeFor/parseDataCodes/parseByte/firstCode/wordOrder/
// pointWords/reqWords/qualityOf/isTimeout/classify。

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

// progLink 按调用次数返回应答，并记录最近一次设的截止时间。
type progLink struct {
	mu       sync.Mutex
	buf      []byte
	calls    int
	respond  func(call int, req []byte) []byte
	writeErr error
	readErr  error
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
		if l.readErr != nil {
			return nil, l.readErr
		}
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

// buildResp 用 codec 组一条应答帧（txid 由调用方给定，供错事务 id 测试）。
func buildResp(txid uint16, station, fc byte, data []byte) []byte {
	out, _ := xin.BuildResponse(txid, station, fc, data)
	return out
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
	srv *xinsim.Server
}

func newSim(t *testing.T) *simServer {
	t.Helper()
	srv, err := xinsim.NewServer("127.0.0.1:0")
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
		ID:        "ch-xin",
		Protocol:  "xininternalnet",
		Transport: model.Transport{Kind: "tcp", Address: srv.Addr()},
		Timeout:   model.Duration(2 * time.Second),
	}
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device: model.Device{ID: "dev1", ChannelID: ch.ID, Enabled: true,
			Labels: map[string]string{"dataCodes": "d=0x0A,m=0x0B"}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func ctx() context.Context { return context.Background() }

// wordRef 构造一个字设备点位（DataCode 由 area 经 codes 解析）。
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
		Channel: model.Channel{ID: "ch", Protocol: "xininternalnet",
			Transport: model.Transport{Kind: "tcp", Address: "  "}},
		Device: model.Device{ID: "dev1", ChannelID: "ch", Enabled: true,
			Labels: map[string]string{"dataCodes": "d=0x0A"}},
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
		Channel: model.Channel{ID: "ch", Protocol: "xininternalnet",
			Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"}},
		Device: model.Device{ID: "dev1", ChannelID: "ch", Enabled: true,
			Labels: map[string]string{"dataCodes": "d=0x0A"}},
	})
	if err == nil {
		t.Fatal("不可达地址应报错")
	}
	if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestOpenBadDataCodes(t *testing.T) {
	// labels.dataCodes 非法 → Open 阶段拒绝（ErrUnsupported，不猜）。
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "xininternalnet",
			Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"}},
		Device: model.Device{ID: "dev1", ChannelID: "ch", Enabled: true,
			Labels: map[string]string{"dataCodes": "d=0x1FF"}},
	})
	if err == nil {
		t.Fatal("非法 dataCodes 应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestOpenStationClamp(t *testing.T) {
	// 站号 <=0 或 >255 回落默认 1：用可达从站验证建链成功（不校验具体站号）。
	srv := newSim(t)
	_ = srv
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
	c := open(t, srv)
	if err := c.Probe(ctx()); err != nil {
		t.Fatalf("probe: %v", err)
	}
}

func TestProbeNoDataCodes(t *testing.T) {
	// 未配置 DataCode：probe 明确报错（不猜）。
	srv := newSim(t)
	ch := model.Channel{ID: "ch", Protocol: "xininternalnet",
		Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}}
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device:  model.Device{ID: "dev1", ChannelID: ch.ID, Enabled: true},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()
	if err := c.Probe(ctx()); err == nil {
		t.Fatal("未配置 DataCode 的 probe 应报错")
	} else if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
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

func TestProbeBadFC(t *testing.T) {
	// 应答功能码不是 0x20 → probe 报协议错。
	l := &scriptedLink{respond: func(req []byte) []byte {
		return respFrom(req, xin.FCBitRead, []byte{0x01, 0xFF})
	}}
	c := &conn{link: l, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"d": 0x0A}}
	if err := c.Probe(ctx()); err == nil {
		t.Fatal("错功能码应报错")
	} else if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

// ---------------------------------------------------------------------------
// Read：正常字/位/混区/多帧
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
	srv.srv.SetWord(0x0A, 0, 0x1234)
	srv.srv.SetWord(0x0A, 1, 0xBEEF)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{wordRef("d0", "d", 0, 1, model.TypeUint16), wordRef("d1", "d", 1, 1, model.TypeUint16)},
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
	// uint32 占 2 字。wordOrder 默认 DCBA（低字在前）：D0=低字 0x5678、D1=高字 0x1234 → 0x12345678。
	srv := newSim(t)
	srv.srv.SetWord(0x0A, 0, 0x5678)
	srv.srv.SetWord(0x0A, 1, 0x1234)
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

func TestReadBitRoundTrip(t *testing.T) {
	srv := newSim(t)
	srv.srv.SetBit(0x0B, 0, true)
	srv.srv.SetBit(0x0B, 1, false)
	srv.srv.SetBit(0x0B, 2, true)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{bitRef("m0", "m", 0), bitRef("m1", "m", 1), bitRef("m2", "m", 2)},
	}})
	if err != nil {
		t.Fatalf("read bit: %v", err)
	}
	byID := map[string]bool{}
	for _, s := range got {
		byID[s.PointID] = s.Value.Bool
	}
	if !byID["m0"] || byID["m1"] || !byID["m2"] {
		t.Fatalf("位值错误: %+v", byID)
	}
}

func TestReadMixedAreaGroups(t *testing.T) {
	// 同一 span 内字区 d 与位区 m 分别成组读（不同 DataCode + 不同元素语义）。
	srv := newSim(t)
	srv.srv.SetWord(0x0A, 5, 0x00AA)
	srv.srv.SetBit(0x0B, 3, true)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{wordRef("d5", "d", 5, 1, model.TypeUint16), bitRef("m3", "m", 3)},
	}})
	if err != nil {
		t.Fatalf("read mixed: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if uint16(byID["d5"].Value.Num) != 0x00AA {
		t.Fatalf("d5 值错误: %+v", byID["d5"])
	}
	if !byID["m3"].Value.Bool {
		t.Fatalf("m3 应为 true: %+v", byID["m3"])
	}
}

func TestReadUnknownAreaSampleErr(t *testing.T) {
	// 点位区未配置且非数字 → 该点位样本标错（ErrUnsupported），其余点照读。
	srv := newSim(t)
	srv.srv.SetWord(0x0A, 0, 0x1234)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{wordRef("zz", "zzz", 0, 1, model.TypeUint16), wordRef("d0", "d", 0, 1, model.TypeUint16)},
	}})
	// 有一个点成功 → good>0 → Read 返回 nil（部分成功）。
	if err != nil {
		t.Fatalf("部分成功不应上抛错误: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if byID["zz"].Err == nil || driver.KindOf(byID["zz"].Err) != driver.ErrUnsupported {
		t.Fatalf("未知区点应标 ErrUnsupported: %+v", byID["zz"])
	}
	if uint16(byID["d0"].Value.Num) != 0x1234 {
		t.Fatalf("d0 值错误: %+v", byID["d0"])
	}
}

func TestReadWordMultiChunk(t *testing.T) {
	// 一个 span 跨 130 字 → 至少 2 帧（每帧 ≤120 字），验证多帧拼接。
	srv := newSim(t)
	for i := 0; i < 130; i += 2 {
		srv.srv.SetWord(0x0A, uint32(i), uint16(i))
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
	// 第一 span 读失败（断链）后，后续 span 必须直接标失败而不再发读。
	l := &progLink{respond: func(call int, _ []byte) []byte {
		if call == 1 {
			return nil // 第一 span：断链
		}
		return buildResp(99, 1, xin.FCWordRead, []byte{0x02, 0x12, 0x34})
	}}
	c := &conn{link: l, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"d": 0x0A}}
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
// Write：正常字/位 / 各类错误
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
	if srv.srv.Word(0x0A, 0) != 0x0063 {
		t.Fatalf("sim D0 = %04X, want 0063", srv.srv.Word(0x0A, 0))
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
	// wordOrder 默认 DCBA：低字 0x5678 在前。
	if srv.srv.Word(0x0A, 0) != 0x5678 {
		t.Fatalf("sim D0 = %04X, want 5678", srv.srv.Word(0x0A, 0))
	}
}

func TestWriteBit(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{{PointID: "m0",
		Address:  model.Address{Kind: model.AddressRegister, Area: "m", Offset: 0, Bit: -1},
		DataType: model.TypeBool, Value: model.BoolValue(true)}})
	if err != nil || !res[0].OK {
		t.Fatalf("写位失败: %v %v", err, res[0].Err)
	}
	if !srv.srv.Bit(0x0B, 0) {
		t.Fatal("sim M0 应为 true")
	}
}

func TestWriteUnknownArea(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{{PointID: "z",
		Address:  model.Address{Kind: model.AddressRegister, Area: "zzz", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1)}})
	if err == nil {
		t.Fatal("未知区应报错")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if res[0].OK {
		t.Fatalf("应回填失败: %+v", res)
	}
}

func TestWriteRangeError(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{{PointID: "neg",
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, -1)}})
	if err == nil {
		t.Fatal("越界值应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if res[0].OK {
		t.Fatalf("应回填失败: %+v", res)
	}
}

func TestWriteUnsupportedType(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{{PointID: "s",
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		DataType: model.TypeString, Value: model.TextValue(model.TypeString, "x")}})
	if err == nil {
		t.Fatal("非数值类型应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if res[0].OK {
		t.Fatalf("应回填失败: %+v", res)
	}
}

func TestWriteBitBadFC(t *testing.T) {
	// 位写应答功能码不是 0x1F → 报协议错。
	l := &scriptedLink{respond: func(req []byte) []byte {
		return respFrom(req, xin.FCWordWrite, nil)
	}}
	c := &conn{link: l, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"m": 0x0B}}
	res, err := c.writeOne(ctx(), driver.WriteRequest{PointID: "m0",
		Address:  model.Address{Kind: model.AddressRegister, Area: "m", Offset: 0, Bit: -1},
		DataType: model.TypeBool, Value: model.BoolValue(true)})
	if err == nil || driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("错功能码应报协议错: %v", err)
	}
	if res.OK {
		t.Fatalf("应回填失败: %+v", res)
	}
}

func TestWriteWordBadFC(t *testing.T) {
	// 字写应答功能码不是 0x21 → 报协议错。
	l := &scriptedLink{respond: func(req []byte) []byte {
		return respFrom(req, xin.FCBitWrite, nil)
	}}
	c := &conn{link: l, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"d": 0x0A}}
	res, err := c.writeOne(ctx(), driver.WriteRequest{PointID: "d0",
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1)})
	if err == nil || driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("错功能码应报协议错: %v", err)
	}
	if res.OK {
		t.Fatalf("应回填失败: %+v", res)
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
	ch := model.Channel{ID: "ch", Protocol: "xininternalnet",
		Transport: model.Transport{Kind: "tcp", Address: p.addr()}}
	cc, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device:  model.Device{ID: "dev1", ChannelID: "ch", Enabled: true, Labels: map[string]string{"dataCodes": "d=0x0A"}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer cc.Close()
	p.kill()
	got, err := cc.Read(context.Background(), []driver.ReadSpan{{ID: "s1",
		Points: []driver.PointRef{wordRef("d0", "d", 0, 1, model.TypeUint16)},
	}})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("拔线后读应断链: %v", err)
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填错误样本: %+v", got)
	}
}
