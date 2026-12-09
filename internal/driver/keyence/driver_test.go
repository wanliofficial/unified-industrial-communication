package keyence

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"uic/internal/codec/keyence"
	"uic/internal/driver"
	"uic/internal/model"
	simkey "uic/internal/sim/keyence"
	"uic/internal/transport"
)

// 内置从站与主站的回环测试跑在真实 TCP 上：上位链路的故障几乎都来自
// 「继电器通道×100+位号 + .D 低字在前 + 命令尾 CR、应答尾 CR LF」，内存流测不
// 出一帧分多次到达或缓冲区残留这类真实故障。要模拟建链后断线，在中间放一个可
// 拔线的 TCP 代理（killProxy）。
//
// happy path（正常读写往返）由 internal/sim/keyence 的站内测试经 -coverpkg 覆盖；
// 本文件与 driver_more_test.go 聚焦驱动自身的边界与错误分支：建链/选项/握手、
// 空 span/混区/未知区、各类错误码分类、可取消上下文、写闸门与类型错误、
// exchange 的 deadline/断线、以及纯函数 widthClass/relayFlat/qualityOf/isTimeout。

// ---------------------------------------------------------------------------
// 测试替身：脚本化链路
// ---------------------------------------------------------------------------

type scriptedLink struct {
	mu      sync.Mutex
	buf     []byte
	respond func(req []byte) []byte
}

func (l *scriptedLink) Write(p []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, l.respond(append([]byte(nil), p...))...)
	return nil
}

func (l *scriptedLink) ReadFull(n int) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buf) < n {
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

func scriptConn(resp []byte) *conn {
	return &conn{
		link:    &scriptedLink{respond: func([]byte) []byte { return resp }},
		opt:     Options{Gap: defaultGap, Handshake: true},
		devID:   "plc1",
		timeout: time.Second,
	}
}

// ---------------------------------------------------------------------------
// 测试替身：内置从站 + 连接（与 sim/keyence 站内测试同构，但建在驱动包内）
// ---------------------------------------------------------------------------

type simServer struct {
	srv *simkey.Server
}

func newSim(t *testing.T) *simServer {
	t.Helper()
	srv, err := simkey.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start sim: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return &simServer{srv: srv}
}

func (s *simServer) Addr() string                      { return s.srv.Addr() }
func (s *simServer) Close() error                      { return s.srv.Close() }
func (s *simServer) SetWord(a string, i int, v uint16) { s.srv.SetWord(a, i, v) }
func (s *simServer) Word(a string, i int) uint16       { return s.srv.Word(a, i) }
func (s *simServer) SetBit(a string, flat int, v bool) { s.srv.SetBit(a, flat, v) }
func (s *simServer) Bit(a string, flat int) bool       { return s.srv.Bit(a, flat) }

func open(t *testing.T, srv *simServer) driver.Conn {
	t.Helper()
	ch := model.Channel{
		ID:        "ch-keyence",
		Protocol:  "keyence",
		Transport: model.Transport{Kind: "tcp", Address: srv.Addr()},
		Timeout:   model.Duration(2 * time.Second),
	}
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device: model.Device{
			ID: "plc1", ChannelID: ch.ID, UnitID: 1,
			Interval: model.Duration(time.Second), Enabled: true,
		},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func ctx() context.Context { return context.Background() }

func wordRef(id, area string, off, length int) driver.PointRef {
	return driver.PointRef{
		ID: id, Address: model.Address{Kind: model.AddressRegister, Area: area, Offset: off, Length: length, Bit: -1},
		DataType: model.TypeUint16,
	}
}

func relayRef(id, area string, channel, bit int) driver.PointRef {
	return driver.PointRef{
		ID: id, Address: model.Address{Kind: model.AddressRegister, Area: area, Offset: channel, Length: 1, Bit: bit},
		DataType: model.TypeBool,
	}
}

func goodSamples(t *testing.T, samples []driver.RawSample) {
	t.Helper()
	if len(samples) == 0 {
		t.Fatal("no samples")
	}
	for _, s := range samples {
		if s.Err != nil {
			t.Errorf("sample %s error: %v", s.PointID, s.Err)
		}
		if s.Quality != model.QualityGood && s.Quality != "" {
			t.Errorf("sample %s quality = %q", s.PointID, s.Quality)
		}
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
// 建链：选项解析
// ---------------------------------------------------------------------------

func TestOpenRejectsUnknownOption(t *testing.T) {
	srv := newSim(t)
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "keyence",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true,
			Interval: model.Duration(time.Second),
			Labels:   map[string]string{"options": "bogus=1"}},
	})
	if err == nil {
		t.Fatal("未知 options 项应在 Open 被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestOpenGapMissingValue(t *testing.T) {
	srv := newSim(t)
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "keyence",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true,
			Interval: model.Duration(time.Second),
			Labels:   map[string]string{"options": "gap"}},
	})
	if err == nil {
		t.Fatal("缺值的 gap 选项应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	// 必须是「缺 =」专用诊断，而不是碰巧被后续的时长解析拒绝。
	if !contains(err.Error(), "需要 =时长") {
		t.Fatalf("错误应点明缺值: %v", err)
	}
}

func TestOpenGapOutOfRange(t *testing.T) {
	// gap 必须是 0..1s 的时长：2s 越界、负数越界、不可解析都拒绝。
	for _, bad := range []string{"2s", "-1ms", "abc"} {
		srv := newSim(t)
		_, err := New().Open(context.Background(), driver.OpenConfig{
			Channel: model.Channel{ID: "ch", Protocol: "keyence",
				Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
			Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true,
				Interval: model.Duration(time.Second),
				Labels:   map[string]string{"options": "gap=" + bad}},
		})
		if err == nil {
			t.Fatalf("gap=%q 应被拒绝", bad)
		}
		if driver.KindOf(err) != driver.ErrUnsupported {
			t.Fatalf("gap=%q kind = %v", bad, driver.KindOf(err))
		}
	}
}

func TestOpenHandshakeMissingValue(t *testing.T) {
	srv := newSim(t)
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "keyence",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true,
			Interval: model.Duration(time.Second),
			Labels:   map[string]string{"options": "handshake"}},
	})
	if err == nil {
		t.Fatal("缺值的 handshake 选项应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestOpenBadTransport(t *testing.T) {
	// 既不是 tcp 也不是 serial：Open 必须报「不支持」而不是尝试拨号。
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "keyence",
			Transport: model.Transport{Kind: "carrier-pigeon", Address: "x"}},
		Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true,
			Interval: model.Duration(time.Second)},
	})
	if err == nil {
		t.Fatal("未知传输类型应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestOpenTCPMissingAddress(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "keyence",
			Transport: model.Transport{Kind: "tcp", Address: "  "}},
		Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true,
			Interval: model.Duration(time.Second)},
	})
	if err == nil {
		t.Fatal("缺地址的 tcp 应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestOpenTCPUnreachable(t *testing.T) {
	// 指向一个必然拒绝连接的端口：拨号失败表现为断链（可重试）。
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "keyence",
			Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"}},
		Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true,
			Interval: model.Duration(time.Second)},
	})
	if err == nil {
		t.Fatal("不可达地址应报错")
	}
	if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestOpenGapOptionAccepted(t *testing.T) {
	// 合法的 gap + handshake=false：建链不应发握手，能成功返回。
	srv := newSim(t)
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "keyence",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true,
			Interval: model.Duration(time.Second),
			Labels:   map[string]string{"options": "gap=50ms,handshake=false"}},
	})
	if err != nil {
		t.Fatalf("合法选项应能建链: %v", err)
	}
	_ = c.Close()
}

func TestNewWithSerial(t *testing.T) {
	op := func(transport.SerialConfig) (transport.Stream, error) { return nil, nil }
	d := NewWithSerial(op)
	if d == nil || d.Meta().ID != "keyence" {
		t.Fatalf("NewWithSerial 返回无效驱动")
	}
	if d.serial == nil {
		t.Fatal("NewWithSerial 应保留注入的串口打开器")
	}
}

func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "keyence" {
		t.Fatalf("Meta.ID = %q", m.ID)
	}
	// 位访问与多点读都应声明支持。
	if m.Capabilities.MultiRead != driver.CapSupported {
		t.Fatalf("MultiRead = %v", m.Capabilities.MultiRead)
	}
	if m.Capabilities.BitAccess != driver.CapSupported {
		t.Fatalf("BitAccess = %v", m.Capabilities.BitAccess)
	}
}

// ---------------------------------------------------------------------------
// 握手
// ---------------------------------------------------------------------------

func TestHandshakeBadReply(t *testing.T) {
	// 握手应答不是 CC：建链必须以协议错失败。
	c := scriptConn(keyence.BuildData("XX"))
	if err := c.handshake(context.Background()); err == nil {
		t.Fatal("错误握手应答应报错")
	} else if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestHandshakeLinkFailure(t *testing.T) {
	// 握手时链路断掉（无应答）：表现为断链。
	c := scriptConn(nil)
	if err := c.handshake(context.Background()); err == nil {
		t.Fatal("握手链路失败应报错")
	} else if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestOpenHandshakeFailureClosesLink(t *testing.T) {
	// 用只回「XX」的小服务器：建链成功但握手校验失败，Open 必须失败并关闭链路。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 64)
				_, _ = c.Read(buf) // 读掉 CR
				_, _ = c.Write([]byte("XX\r\n"))
			}(c)
		}
	}()
	_, err = New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "keyence",
			Transport: model.Transport{Kind: "tcp", Address: ln.Addr().String()}},
		Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true,
			Interval: model.Duration(time.Second)},
	})
	if err == nil {
		t.Fatal("握手应答错误应让 Open 失败")
	}
	if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

// ---------------------------------------------------------------------------
// 探活 / 关闭
// ---------------------------------------------------------------------------

func TestProbeOK(t *testing.T) {
	srv := newSim(t)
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
	// 脚本化链路对应答沉默：probe 读 DM0 时收不到帧，表现为超时/断链。
	c := scriptConn(nil)
	if err := c.Probe(ctx()); err == nil {
		t.Fatal("无应答的 probe 应报错")
	} else if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v", driver.KindOf(err))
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

// ---------------------------------------------------------------------------
// Read：空 span / 混区 / 未知区 / 位区约束 / 多帧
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

func TestReadEmptyPointSpan(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{ID: "empty"}})
	if err != nil {
		t.Fatalf("空点位 span 不应报错: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("空点位 span 不应产生样本: %+v", got)
	}
}

func TestReadClosedConn(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	_ = c.Close()
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{wordRef("dm0", "dm", 0, 1)},
	}})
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

func TestReadSecondPointUnknownArea(t *testing.T) {
	// 首点合法、第二点区名未知：areaOf 在遍历点表时就要报地址错。
	srv := newSim(t)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1",
		Points: []driver.PointRef{
			wordRef("dm0", "dm", 0, 1),
			{ID: "bad", Address: model.Address{Kind: model.AddressRegister, Area: "zzz", Offset: 0, Length: 1, Bit: -1},
				DataType: model.TypeUint16},
		},
	}})
	if err == nil {
		t.Fatal("未知区应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	for _, s := range got {
		if s.Err == nil {
			t.Fatalf("未知区应回填错误样本: %+v", s)
		}
	}
}

func TestReadMixedAreas(t *testing.T) {
	// 同 span 混了 dm 与 em：span 校验必须报内部错。
	srv := newSim(t)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1",
		Points: []driver.PointRef{
			wordRef("dm0", "dm", 0, 1),
			wordRef("em0", "em", 0, 1),
		},
	}})
	if err == nil {
		t.Fatal("混区应报错")
	}
	if driver.KindOf(err) != driver.ErrInternal {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 2 {
		t.Fatalf("混区应回填两个错误样本: %+v", got)
	}
}

func TestReadWordNegativeOffset(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{{
			ID: "dm0", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: -1, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
		}},
	}})
	if err == nil {
		t.Fatal("负字地址应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填一个错误样本: %+v", got)
	}
}

func TestReadWordUnknownType(t *testing.T) {
	// string 没有上位链路映射：readWordSpan 逐点标不支持。
	srv := newSim(t)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{{
			ID: "s", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeString,
		}},
	}})
	if err == nil {
		t.Fatal("无映射类型应报错")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填一个错误样本: %+v", got)
	}
}

func TestReadBoolPointBitOutOfRange(t *testing.T) {
	// 字区布尔点位的 bit 必须 0..15：越界在 readWordSpan 逐点拒绝。
	srv := newSim(t)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{{
			ID: "b", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 1, Bit: 16},
			DataType: model.TypeBool,
		}},
	}})
	if err == nil {
		t.Fatal("越界 bit 应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填一个错误样本: %+v", got)
	}
}

func TestReadWordBoolTakesBit(t *testing.T) {
	// 字区布尔读：读 .H 后取位。dm0 低字节 = 0b0000_0010 → bit1 为真。
	srv := newSim(t)
	srv.SetWord("dm", 0, 0x0002)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{{
			ID: "b", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 1, Bit: 1},
			DataType: model.TypeBool,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	goodSamples(t, got)
	if len(got) != 1 || !got[0].Value.Bool {
		t.Fatalf("dm0 bit1 应为 true: %+v", got)
	}
}

func TestReadRelayNumericRejected(t *testing.T) {
	// 继电器区上的数值点位：位区只支持布尔量，逐点标不支持。
	srv := newSim(t)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{{
			ID: "r", Address: model.Address{Kind: model.AddressRegister, Area: "r", Offset: 1, Length: 1, Bit: 0},
			DataType: model.TypeUint16,
		}},
	}})
	if err == nil {
		t.Fatal("位区数值点应报错")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填一个错误样本: %+v", got)
	}
}

func TestReadRelayBitOutOfRange(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{{
			ID: "r", Address: model.Address{Kind: model.AddressRegister, Area: "r", Offset: 1, Length: 1, Bit: 16},
			DataType: model.TypeBool,
		}},
	}})
	if err == nil {
		t.Fatal("越界 relay bit 应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填一个错误样本: %+v", got)
	}
}

func TestReadRelayRoundTrip(t *testing.T) {
	// 继电器平面编号 R1015 = 通道 10 位 15；写 true 再读回应为真。
	srv := newSim(t)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{{
		PointID: "r1015", Address: model.Address{Kind: model.AddressRegister, Area: "r", Offset: 10, Length: 1, Bit: 15},
		DataType: model.TypeBool, Value: model.BoolValue(true),
	}})
	if err != nil || !res[0].OK {
		t.Fatalf("write relay: %v %v", err, res[0].Err)
	}
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{relayRef("r1015", "r", 10, 15)},
	}})
	if err != nil {
		t.Fatalf("read relay: %v", err)
	}
	goodSamples(t, got)
	if len(got) != 1 || !got[0].Value.Bool {
		t.Fatalf("r1015 应为 true: %+v", got)
	}
}

func TestReadMultiFrame(t *testing.T) {
	// 跨 300 个 16 位点 → 一次 RDS 最多 128 值，拆成多帧。整轮应全部读到。
	srv := newSim(t)
	c := open(t, srv)
	points := make([]driver.PointRef, 0, 300)
	for i := 0; i < 300; i++ {
		points = append(points, wordRef(fmt.Sprintf("dm%d", i), "dm", i, 1))
	}
	got, err := c.Read(ctx(), []driver.ReadSpan{{ID: "s1", Points: points}})
	if err != nil {
		t.Fatalf("multi-frame read: %v", err)
	}
	if len(got) != 300 {
		t.Fatalf("got %d samples, want 300", len(got))
	}
	for _, s := range got {
		if s.Err != nil {
			t.Fatalf("%s 应成功: %v", s.PointID, s.Err)
		}
		if s.Quality != model.QualityGood {
			t.Fatalf("%s quality = %q", s.PointID, s.Quality)
		}
	}
}
