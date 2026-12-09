package knx

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	knxcodec "uic/internal/codec/knx"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

// ---------------------------------------------------------------------------
// 脚本链路
// ---------------------------------------------------------------------------

// scriptLink 是一条可编排的 UDP 数据报链路：读方向按队列出帧，写方向记录
// 每一帧并交给 onWrite 生成应答。
//
// 与内置从站的区别只在「谁决定回什么」：字节全部由真实 codec 生成，驱动收到
// 的帧格式、序号配对、封套层级与真实网关没有差别。内置从站覆盖的是协议
// 状态机，这里覆盖的是「网关发来一个不该出现的帧」「SetDeadline 失败」
// 这类从站不会故意制造的故障。
type scriptLink struct {
	mu        sync.Mutex
	queue     [][]byte
	writes    [][]byte
	deadlines []time.Time
	reads     int
	closed    bool

	// failReadAt / failWriteAt / failDeadlineAt 是 1 起的调用序号：到第 N 次
	// 调用时返回 readErr / 固定写错误 / 固定 deadline 错误。
	failReadAt     int
	failWriteAt    int
	failDeadlineAt int
	readErr        error

	// onRead 在下一次 Read 时一次性执行（用于「读到一半 ctx 被取消」）。
	onRead func()
	// onEmpty 在队列为空、即将返回超时错误时一次性执行。
	onEmpty func()
	// onWrite 在写完一帧后调用，用于同步生成应答。
	onWrite func(*scriptLink, []byte)

	local string
}

func newScriptLink() *scriptLink { return &scriptLink{} }

func (l *scriptLink) push(d []byte) {
	l.mu.Lock()
	l.queue = append(l.queue, append([]byte(nil), d...))
	l.mu.Unlock()
}

func (l *scriptLink) Write(p []byte) error {
	l.mu.Lock()
	next := len(l.writes) + 1
	if l.failWriteAt == next {
		l.mu.Unlock()
		return errors.New("udp: write: bad file descriptor")
	}
	l.writes = append(l.writes, append([]byte(nil), p...))
	h := l.onWrite
	l.mu.Unlock()
	if h != nil {
		h(l, p)
	}
	return nil
}

func (l *scriptLink) Read() ([]byte, error) {
	l.mu.Lock()
	l.reads++
	idx := l.reads
	onRead := l.onRead
	l.onRead = nil
	if l.failReadAt == idx {
		err := l.readErr
		if err == nil {
			err = errors.New("udp: read: connection refused")
		}
		l.mu.Unlock()
		if onRead != nil {
			onRead()
		}
		return nil, err
	}
	if len(l.queue) > 0 {
		d := l.queue[0]
		l.queue = l.queue[1:]
		l.mu.Unlock()
		if onRead != nil {
			onRead()
		}
		return d, nil
	}
	onEmpty := l.onEmpty
	l.onEmpty = nil
	l.mu.Unlock()
	if onRead != nil {
		onRead()
	}
	if onEmpty != nil {
		onEmpty()
	}
	return nil, os.ErrDeadlineExceeded
}

func (l *scriptLink) SetDeadline(t time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.deadlines = append(l.deadlines, t)
	if l.failDeadlineAt == len(l.deadlines) {
		return errors.New("udp: set deadline: bad file descriptor")
	}
	return nil
}

func (l *scriptLink) Close() error {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	return nil
}

// LocalAddr 让 localHPAI 走「用本端套接字地址」这一支。真实 UDP 链路实现了
// 它；测试里显式给一个地址，比依赖 0.0.0.0:0 更容易断言。
func (l *scriptLink) LocalAddr() string { return l.local }

// noLocalLink 刻意不实现 LocalAddr，用来覆盖「链路报不出本端地址」的退回分支。
type noLocalLink struct{ inner *scriptLink }

func (l noLocalLink) Write(p []byte) error          { return l.inner.Write(p) }
func (l noLocalLink) Read() ([]byte, error)         { return l.inner.Read() }
func (l noLocalLink) SetDeadline(t time.Time) error { return l.inner.SetDeadline(t) }
func (l noLocalLink) Close() error                  { return l.inner.Close() }

var _ transport.Datagram = (*scriptLink)(nil)
var _ transport.Datagram = noLocalLink{}

// ---------------------------------------------------------------------------
// 夹具与帧构造
// ---------------------------------------------------------------------------

func fr(svc uint16, payload []byte) []byte { return knxcodec.BuildFrame(svc, payload) }

func connectOK(ch uint8, data knxcodec.HPAI, assigned knxcodec.IndividualAddress, hasCRD bool) []byte {
	return fr(knxcodec.SvcConnectResponse, knxcodec.ConnectResponse{
		Channel: ch, Data: data, Assigned: assigned, HasCRD: hasCRD,
	}.Encode())
}

func ackFrame(ch, seq, status uint8) []byte {
	return fr(knxcodec.SvcTunnellingACK, knxcodec.TunnellingACK{Channel: ch, Seq: seq, Status: status}.Encode())
}

func stateRespFrame(ch, status uint8) []byte {
	return fr(knxcodec.SvcConnectionStateRes, knxcodec.ConnectionStateResponse{Channel: ch, Status: status}.Encode())
}

func tunnReqFrame(ch, seq uint8, cemi []byte) []byte {
	return fr(knxcodec.SvcTunnellingRequest, knxcodec.TunnellingRequest{Channel: ch, Seq: seq, CEMI: cemi}.Encode())
}

func ldataInd(t *testing.T, src, dest uint16, group bool, apci uint16, data []byte, bit bool) []byte {
	t.Helper()
	b, err := knxcodec.BuildLData(knxcodec.MsgLDataInd, src, dest, group, apci, data, bit)
	if err != nil {
		t.Fatalf("build L_Data.ind: %v", err)
	}
	return b
}

func parseLastFrame(t *testing.T, l *scriptLink) knxcodec.Frame {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.writes) == 0 {
		t.Fatal("no frame was written")
	}
	f, err := knxcodec.ParseFrame(l.writes[len(l.writes)-1])
	if err != nil {
		t.Fatalf("parse written frame: %v", err)
	}
	return f
}

func writeCount(l *scriptLink) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.writes)
}

// openScript 打开一个连到脚本链路的驱动连接。Open 只解析配置并「建链」，
// 真正的 CONNECT 由第一次 ensure 触发。
func openScript(t *testing.T, link transport.Datagram, dev model.Device) *conn {
	t.Helper()
	c, err := NewWithDialer(func(context.Context, string, time.Duration) (transport.Datagram, error) {
		return link, nil
	}).Open(context.Background(), driver.OpenConfig{
		Channel: testChannel("127.0.0.1:3671"),
		Device:  dev,
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return c.(*conn)
}

// prime 把连接直接置成「隧道已建立」：通道号、序号与源地址都按 CONNECT_RESPONSE
// 的结果填写，避免每个用例都重跑一次 CONNECT 握手。
func prime(c *conn, ch uint8) {
	c.establish(knxcodec.ConnectResponse{
		Channel: ch, Data: knxcodec.HPAI{}, Assigned: 0x11FA, HasCRD: true,
	})
}

func tunnelConn(l transport.Datagram, ch uint8) *conn {
	c := &conn{
		devID: "gw", addr: "127.0.0.1:3671", timeout: 2 * time.Second,
		st:   settings{heartbeat: time.Minute, ackTimeout: time.Second, maxRetries: 2},
		link: l, byID: map[string]pointPlan{},
	}
	prime(c, ch)
	return c
}

// simpleGateway 是一个最小的网关：回 CONNECT_RESPONSE、ACK 每个隧道请求、
// 对 GroupValueRead 回 GroupValueResponse（载荷由 val 决定）、应答
// CONNECTIONSTATE 与 DISCONNECT。
func simpleGateway(ch uint8, val func(dest uint16) (uint16, []byte, bool)) func(*scriptLink, []byte) {
	return func(l *scriptLink, raw []byte) {
		f, err := knxcodec.ParseFrame(raw)
		if err != nil {
			return
		}
		switch f.Service {
		case knxcodec.SvcConnectRequest:
			l.push(connectOK(ch, knxcodec.HPAI{}, 0x11FA, true))
		case knxcodec.SvcTunnellingRequest:
			req, err := knxcodec.ParseTunnellingRequest(f.Payload)
			if err != nil {
				return
			}
			l.push(ackFrame(ch, req.Seq, knxcodec.StatusNoError))
			m, err := knxcodec.ParseLData(req.CEMI)
			if err != nil || m.APCI != knxcodec.APCIGroupValueRead || val == nil {
				return
			}
			apci, data, bit := val(m.Dest)
			cemi, err := knxcodec.BuildLData(knxcodec.MsgLDataInd, 0x11FA, m.Dest, true, apci, data, bit)
			if err != nil {
				return
			}
			l.push(tunnReqFrame(ch, 0, cemi))
		case knxcodec.SvcConnectionStateReq:
			l.push(stateRespFrame(ch, knxcodec.StatusNoError))
		case knxcodec.SvcDisconnectRequest:
			l.push(fr(knxcodec.SvcDisconnectResponse,
				knxcodec.DisconnectResponse{Channel: ch}.Encode()))
		}
	}
}

// wantKindMore / wantOpMore 与既有测试的同名断言对应，但这里需要同时钉操作名：
// 断链类守卫在各入口各有一份，去掉入口守卫后 ensure 会以 op="open" 报同一种错。
func wantKindMore(t *testing.T, err error, want driver.ErrorKind) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error kind %v, got nil", want)
	}
	if got := driver.KindOf(err); got != want {
		t.Fatalf("kind = %v, want %v (err: %v)", got, want, err)
	}
}

func wantOpMore(t *testing.T, err error, want string) {
	t.Helper()
	var oe *driver.OpError
	if !errors.As(err, &oe) {
		t.Fatalf("err %v (%T) is not an OpError", err, err)
	}
	if oe.Op != want {
		t.Fatalf("op = %q, want %q (err: %v)", oe.Op, want, err)
	}
}

// ---------------------------------------------------------------------------
// 配置与点表
// ---------------------------------------------------------------------------

// 合法的标签必须真的落到 settings 上：只校验不生效会让「ackTimeout 1s」
// 这种配置看起来被接受、实际仍按默认值跑。
func TestParseSettingsStoresValidValues(t *testing.T) {
	st, err := parseSettings(driver.OpenConfig{Device: model.Device{
		Timeout: model.Duration(5 * time.Second),
		Labels: map[string]string{
			"heartbeat":     "2s",
			"ackTimeout":    "250ms",
			"maxRetries":    "3",
			"sourceAddress": "1.1.10",
		},
	}})
	if err != nil {
		t.Fatalf("parseSettings: %v", err)
	}
	if st.heartbeat != 2*time.Second {
		t.Fatalf("heartbeat = %v", st.heartbeat)
	}
	if st.ackTimeout != 250*time.Millisecond {
		t.Fatalf("ackTimeout = %v", st.ackTimeout)
	}
	if st.maxRetries != 3 {
		t.Fatalf("maxRetries = %d", st.maxRetries)
	}
	if !st.hasSource || st.source.String() != "1.1.10" {
		t.Fatalf("source = %v (has=%v)", st.source, st.hasSource)
	}

	if _, err := parseSettings(driver.OpenConfig{Device: model.Device{
		Labels: map[string]string{"ackTimeout": "soon"},
	}}); err == nil || !strings.Contains(err.Error(), "labels.ackTimeout") {
		t.Fatalf("bad ackTimeout err = %v", err)
	}
}

// 地址规范化失败必须在 Open 就报出来，不能留到 Dial 才以「连接失败」出现：
// 前者是配置错，后者会被重试逻辑反复排队。
func TestOpenRejectsBadAddress(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel("fe80::1"),
		Device:  model.Device{ID: "gw"},
	})
	wantKindMore(t, err, driver.ErrUnsupported)
	if !strings.Contains(err.Error(), "IPv6") {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenDialFailure(t *testing.T) {
	_, err := NewWithDialer(func(context.Context, string, time.Duration) (transport.Datagram, error) {
		return nil, errors.New("network unreachable")
	}).Open(context.Background(), driver.OpenConfig{
		Channel: testChannel("127.0.0.1:3671"),
		Device:  model.Device{ID: "gw"},
	})
	wantKindMore(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "network unreachable") ||
		!strings.Contains(err.Error(), "connect 127.0.0.1:3671 failed") {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildPlansSkipsDisabledAndRejectsDuplicates(t *testing.T) {
	dev := model.Device{ID: "gw", Points: []model.Point{
		// 禁用点的地址是垃圾：它根本不该被解析。
		{ID: "off", Enabled: false, Address: model.Address{Kind: model.AddressRegister, Path: "bad"}},
		{ID: "on", Enabled: true, DataType: model.TypeBool,
			Address: model.Address{Kind: model.AddressSymbol, Path: "1/1/1", DPT: "1.001"}},
		{ID: "on2", Enabled: true, DataType: model.TypeBool,
			Address: model.Address{Kind: model.AddressSymbol, Path: "1/1/2", DPT: "1.001"}},
	}}
	plans, byID, err := buildPlans(dev)
	if err != nil {
		t.Fatalf("buildPlans: %v", err)
	}
	if len(plans) != 2 || plans[0].ref.ID != "on" || plans[1].ref.ID != "on2" {
		t.Fatalf("plans = %+v", plans)
	}
	if _, ok := byID["on"]; !ok {
		t.Fatalf("byID = %v", byID)
	}
	if _, ok := byID["on2"]; !ok {
		t.Fatalf("byID = %v", byID)
	}

	dev.Points = append(dev.Points, model.Point{
		ID: "on", Enabled: true, DataType: model.TypeBool,
		Address: model.Address{Kind: model.AddressSymbol, Path: "1/1/2", DPT: "1.001"},
	})
	if _, _, err := buildPlans(dev); err == nil ||
		!strings.Contains(err.Error(), "duplicate id") ||
		!strings.Contains(err.Error(), "(also used by 1/1/1)") {
		t.Fatalf("duplicate err = %v, want it to name the earlier point", err)
	}
}

func TestPlanPointRejectsKindAndDataType(t *testing.T) {
	r := ref("p", "1/1/1", "1.001", model.TypeBool)
	r.Address.Kind = model.AddressRegister
	if _, err := planPoint(r); err == nil || !strings.Contains(err.Error(), "symbol addressing") {
		t.Fatalf("kind err = %v", err)
	}

	r = ref("p", "1/1/1", "1.001", model.DataType("weird"))
	if _, err := planPoint(r); err == nil || !strings.Contains(err.Error(), "invalid dataType") {
		t.Fatalf("dataType err = %v", err)
	}
}

// ---------------------------------------------------------------------------
// 生命周期
// ---------------------------------------------------------------------------

func TestProbeOnClosedConn(t *testing.T) {
	c := &conn{devID: "gw", closed: true}
	err := c.Probe(context.Background())
	wantKindMore(t, err, driver.ErrDisconnected)
	wantOpMore(t, err, "probe")
}

// 未建链且未连接的 Close 必须直接返回 nil，而不是去动一个不存在的套接字。
func TestCloseWithNilLink(t *testing.T) {
	c := &conn{devID: "gw"}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !c.closed {
		t.Fatal("conn should be marked closed")
	}
}

func TestEnsureClosedAndRedial(t *testing.T) {
	c := &conn{devID: "gw", closed: true}
	wantKindMore(t, c.ensure(context.Background()), driver.ErrDisconnected)

	// 链路已丢时 ensure 必须重建。redial 用的是真实 UDP 建链，因此这里给
	// 一个不可能解析的地址来覆盖失败分支；成功后立刻关闭套接字。
	c = &conn{devID: "gw", addr: "no such host:3671", timeout: 100 * time.Millisecond,
		st: settings{heartbeat: time.Minute, ackTimeout: 100 * time.Millisecond, maxRetries: 0}}
	err := c.ensure(context.Background())
	wantKindMore(t, err, driver.ErrDisconnected)

	c = &conn{devID: "gw", addr: "127.0.0.1:3671", timeout: 100 * time.Millisecond}
	if err := c.redial(context.Background()); err != nil {
		t.Fatalf("redial: %v", err)
	}
	if c.link == nil || c.connected {
		t.Fatalf("link = %v connected = %v", c.link, c.connected)
	}
	_ = c.link.Close()
}

func TestLocalHPAI(t *testing.T) {
	l := newScriptLink()
	l.local = "127.0.0.1:5000"
	c := &conn{link: l}
	if h := c.localHPAI(); h.Port != 5000 || h.IP.String() != "127.0.0.1" {
		t.Fatalf("hpai = %+v", h)
	}

	// 链路报出的地址不是 IP 字面量：退回 route-back（协议里合法的写法）。
	l.local = "not-an-address"
	if h := c.localHPAI(); !h.RouteBack() || h.Protocol != knxcodec.ProtoUDP4 {
		t.Fatalf("fallback hpai = %+v", h)
	}

	// 链路根本不实现 LocalAddr。
	c = &conn{link: noLocalLink{inner: newScriptLink()}}
	if h := c.localHPAI(); !h.RouteBack() || h.Protocol != knxcodec.ProtoUDP4 {
		t.Fatalf("no-local hpai = %+v", h)
	}
}

// ---------------------------------------------------------------------------
// CONNECT 握手
// ---------------------------------------------------------------------------

func TestConnectHandshakeFailures(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(t *testing.T, l *scriptLink) *conn
		wantSub string
	}{
		{
			name: "write fails",
			setup: func(t *testing.T, l *scriptLink) *conn {
				l.failWriteAt = 1
				return openScript(t, l, model.Device{ID: "gw"})
			},
			wantSub: "udp write failed",
		},
		{
			name: "set deadline fails",
			setup: func(t *testing.T, l *scriptLink) *conn {
				l.failDeadlineAt = 1
				return openScript(t, l, model.Device{ID: "gw"})
			},
			wantSub: "set udp deadline",
		},
		{
			name: "no response",
			setup: func(t *testing.T, l *scriptLink) *conn {
				return openScript(t, l, model.Device{ID: "gw"})
			},
			wantSub: "no datagram within timeout",
		},
		{
			name: "malformed response",
			setup: func(t *testing.T, l *scriptLink) *conn {
				l.onWrite = func(l *scriptLink, raw []byte) {
					if f, _ := knxcodec.ParseFrame(raw); f.Service == knxcodec.SvcConnectRequest {
						l.push(fr(knxcodec.SvcConnectResponse, []byte{0x01}))
					}
				}
				return openScript(t, l, model.Device{ID: "gw"})
			},
			wantSub: "malformed CONNECT_RESPONSE",
		},
		{
			name: "clear deadline fails",
			setup: func(t *testing.T, l *scriptLink) *conn {
				l.failDeadlineAt = 2
				l.onWrite = simpleGateway(7, nil)
				return openScript(t, l, model.Device{ID: "gw"})
			},
			wantSub: "clear udp deadline",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := newScriptLink()
			c := tc.setup(t, l)
			err := c.ensure(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantSub)
			}
		})
	}
}

// 建链之前收到隧道报文或别人的服务：不能 ACK（还没有通道号），只能丢弃并
// 继续等真正的 CONNECT_RESPONSE。
func TestConnectIgnoresForeignFrames(t *testing.T) {
	l := newScriptLink()
	l.onWrite = func(l *scriptLink, raw []byte) {
		f, err := knxcodec.ParseFrame(raw)
		if err != nil || f.Service != knxcodec.SvcConnectRequest {
			return
		}
		l.push(tunnReqFrame(9, 0, ldataInd(t, 0x11FA, 1, true, knxcodec.APCIGroupValueWrite, nil, true)))
		l.push(fr(knxcodec.SvcSearchRequest, nil))
		l.push(connectOK(7, knxcodec.HPAI{}, 0x11FA, true))
	}
	c := openScript(t, l, model.Device{ID: "gw"})
	if err := c.ensure(context.Background()); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if !c.connected || c.channel != 7 {
		t.Fatalf("connected = %v channel = %d", c.connected, c.channel)
	}
	if got := writeCount(l); got != 1 {
		t.Fatalf("writes = %d, want only the CONNECT_REQUEST (no ACK before a channel exists)", got)
	}
}

func TestConnectNonRetryableStatusReleasesChannel(t *testing.T) {
	l := newScriptLink()
	l.onWrite = func(l *scriptLink, raw []byte) {
		f, _ := knxcodec.ParseFrame(raw)
		switch f.Service {
		case knxcodec.SvcConnectRequest:
			// 状态是非重试类，但网关已经分配了通道号：按协议必须回 DISCONNECT。
			l.push(fr(knxcodec.SvcConnectResponse, knxcodec.ConnectResponse{
				Channel: 7, Status: knxcodec.StatusConnectionType,
			}.Encode()))
		case knxcodec.SvcDisconnectRequest:
			l.push(fr(knxcodec.SvcDisconnectResponse,
				knxcodec.DisconnectResponse{Channel: 7}.Encode()))
		}
	}
	c := openScript(t, l, model.Device{ID: "gw"})
	err := c.ensure(context.Background())
	wantKindMore(t, err, driver.ErrProtocol)
	if !strings.Contains(err.Error(), knxcodec.StatusName(knxcodec.StatusConnectionType)) {
		t.Fatalf("err = %v", err)
	}
	if driver.IsRetryable(err) {
		t.Fatalf("non-retryable status marked retryable: %v", err)
	}
	if c.connected {
		t.Fatal("tunnel should have been dropped after releasing the channel")
	}
	if c.channel != 0 {
		t.Fatalf("channel = %d, want the reserved channel released", c.channel)
	}
	if got := writeCount(l); got != 2 {
		t.Fatalf("writes = %d, want CONNECT + DISCONNECT", got)
	}
}

// route-back 与「数据端点与控制端点不同」都是真实网关会返回的形态：前者什么
// 都不用做，后者只记日志（已连接套接字发不到别处）。
func TestEstablishRouteBackAndSeparateEndpoint(t *testing.T) {
	l := newScriptLink()
	l.onWrite = func(l *scriptLink, raw []byte) {
		if f, _ := knxcodec.ParseFrame(raw); f.Service == knxcodec.SvcConnectRequest {
			l.push(connectOK(7, knxcodec.HPAI{}, 0x11FA, true))
		}
	}
	c := openScript(t, l, model.Device{ID: "gw"})
	if err := c.ensure(context.Background()); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if !c.connected || c.source != 0x11FA {
		t.Fatalf("connected = %v source = %v", c.connected, c.source)
	}
	var routeBuf bytes.Buffer
	c.log = slog.New(slog.NewTextHandler(&routeBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c.establish(knxcodec.ConnectResponse{Channel: 7, Assigned: 0x11FA, HasCRD: true})
	if strings.Contains(routeBuf.String(), "separate data endpoint") {
		t.Fatalf("route-back must not be reported as a separate endpoint: %q", routeBuf.String())
	}

	var buf bytes.Buffer
	c = openScript(t, l, model.Device{ID: "gw"})
	c.log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c.establish(knxcodec.ConnectResponse{
		Channel: 7, Data: knxcodec.HPAI{Protocol: knxcodec.ProtoUDP4,
			IP: []byte{10, 0, 0, 1}, Port: 3671},
	})
	if !c.connected {
		t.Fatal("separate data endpoint should not prevent the tunnel")
	}
	if !strings.Contains(buf.String(), "separate data endpoint") {
		t.Fatalf("debug log = %q", buf.String())
	}
}

// ---------------------------------------------------------------------------
// CONNECTIONSTATE
// ---------------------------------------------------------------------------

func TestCheckStateNotDue(t *testing.T) {
	l := newScriptLink()
	c := tunnelConn(l, 7)
	c.st.heartbeat = time.Minute
	c.lastActivity = time.Now()
	if err := c.checkState(context.Background(), "heartbeat", false); err != nil {
		t.Fatalf("checkState: %v", err)
	}
	if got := writeCount(l); got != 0 {
		t.Fatalf("writes = %d, want 0 (heartbeat not due)", got)
	}
}

func TestCheckStateFailures(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(l *scriptLink)
		wantSub string
	}{
		{
			name:    "write fails",
			setup:   func(l *scriptLink) { l.failWriteAt = 1 },
			wantSub: "udp write failed",
		},
		{
			name:    "set deadline fails",
			setup:   func(l *scriptLink) { l.failDeadlineAt = 1 },
			wantSub: "set udp deadline",
		},
		{
			name:    "no response",
			setup:   func(l *scriptLink) {},
			wantSub: "no datagram within timeout",
		},
		{
			name: "malformed response",
			setup: func(l *scriptLink) {
				l.onWrite = func(l *scriptLink, raw []byte) {
					if f, _ := knxcodec.ParseFrame(raw); f.Service == knxcodec.SvcConnectionStateReq {
						l.push(fr(knxcodec.SvcConnectionStateRes, []byte{0x01}))
					}
				}
			},
			wantSub: "malformed CONNECTIONSTATE_RESPONSE",
		},
		{
			name: "rejected status",
			setup: func(l *scriptLink) {
				l.onWrite = func(l *scriptLink, raw []byte) {
					if f, _ := knxcodec.ParseFrame(raw); f.Service == knxcodec.SvcConnectionStateReq {
						l.push(stateRespFrame(7, knxcodec.StatusTunnellingLayer))
					}
				}
			},
			wantSub: "gateway rejected CONNECTIONSTATE",
		},
		{
			name: "clear deadline fails",
			setup: func(l *scriptLink) {
				l.failDeadlineAt = 2
				l.onWrite = simpleGateway(7, nil)
			},
			wantSub: "clear udp deadline",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := newScriptLink()
			c := tunnelConn(l, 7)
			tc.setup(l)
			err := c.checkState(context.Background(), "heartbeat", true)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantSub)
			}
			if tc.name == "no response" || tc.name == "rejected status" {
				if c.connected {
					t.Fatal("a failed heartbeat must drop the tunnel")
				}
			}
		})
	}
}

// 心跳读循环里的三类「不是本次应答」的帧：隧道报文要 ACK 进 inbox，网关
// 发来的 DISCONNECT 要应答并判断链，网关反过来问我们状态要回响应，其余
// 服务直接跳过并继续等。
func TestCheckStateInboundTraffic(t *testing.T) {
	t.Run("tunnelling request", func(t *testing.T) {
		l := newScriptLink()
		l.onWrite = func(l *scriptLink, raw []byte) {
			f, _ := knxcodec.ParseFrame(raw)
			if f.Service != knxcodec.SvcConnectionStateReq {
				return
			}
			l.push(tunnReqFrame(7, 1, ldataInd(t, 0x11FA, 1, true, knxcodec.APCIGroupValueWrite, nil, true)))
			l.push(stateRespFrame(7, knxcodec.StatusNoError))
		}
		c := tunnelConn(l, 7)
		if err := c.checkState(context.Background(), "heartbeat", true); err != nil {
			t.Fatalf("checkState: %v", err)
		}
		if len(c.inbox) != 1 {
			t.Fatalf("inbox = %+v", c.inbox)
		}
		var acks int
		l.mu.Lock()
		for _, w := range l.writes {
			if f, _ := knxcodec.ParseFrame(w); f.Service == knxcodec.SvcTunnellingACK {
				acks++
			}
		}
		l.mu.Unlock()
		if acks != 1 {
			t.Fatalf("tunnelling ACKs = %d, want 1", acks)
		}
	})

	t.Run("server disconnect", func(t *testing.T) {
		l := newScriptLink()
		l.onWrite = func(l *scriptLink, raw []byte) {
			f, _ := knxcodec.ParseFrame(raw)
			if f.Service != knxcodec.SvcConnectionStateReq {
				return
			}
			l.push(fr(knxcodec.SvcDisconnectRequest,
				knxcodec.DisconnectRequest{Channel: 7}.Encode()))
		}
		c := tunnelConn(l, 7)
		err := c.checkState(context.Background(), "heartbeat", true)
		wantKindMore(t, err, driver.ErrDisconnected)
		if !strings.Contains(err.Error(), "gateway closed the tunnel") {
			t.Fatalf("err = %v", err)
		}
		if c.connected {
			t.Fatal("tunnel should be dropped")
		}
		if f := parseLastFrame(t, l); f.Service != knxcodec.SvcDisconnectResponse {
			t.Fatalf("last service = 0x%04X, want DISCONNECT_RESPONSE", f.Service)
		}
	})

	t.Run("state request from gateway", func(t *testing.T) {
		l := newScriptLink()
		l.onWrite = func(l *scriptLink, raw []byte) {
			f, _ := knxcodec.ParseFrame(raw)
			if f.Service != knxcodec.SvcConnectionStateReq {
				return
			}
			l.push(fr(knxcodec.SvcConnectionStateReq,
				knxcodec.ConnectionStateRequest{Channel: 7}.Encode()))
			l.push(stateRespFrame(7, knxcodec.StatusNoError))
		}
		c := tunnelConn(l, 7)
		if err := c.checkState(context.Background(), "heartbeat", true); err != nil {
			t.Fatalf("checkState: %v", err)
		}
		if f := parseLastFrame(t, l); f.Service != knxcodec.SvcConnectionStateRes {
			t.Fatalf("last service = 0x%04X, want CONNECTIONSTATE_RESPONSE", f.Service)
		}
	})

	t.Run("unknown service", func(t *testing.T) {
		l := newScriptLink()
		l.onWrite = func(l *scriptLink, raw []byte) {
			f, _ := knxcodec.ParseFrame(raw)
			if f.Service != knxcodec.SvcConnectionStateReq {
				return
			}
			l.push(fr(knxcodec.SvcSearchRequest, nil))
			l.push(stateRespFrame(7, knxcodec.StatusNoError))
		}
		c := tunnelConn(l, 7)
		if err := c.checkState(context.Background(), "heartbeat", true); err != nil {
			t.Fatalf("checkState: %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// DISCONNECT
// ---------------------------------------------------------------------------

func TestDisconnectBranches(t *testing.T) {
	t.Run("nil link", func(t *testing.T) {
		c := &conn{devID: "gw", connected: true, channel: 7}
		c.disconnect(time.Millisecond)
		if c.connected {
			t.Fatal("tunnel should be dropped")
		}
	})

	t.Run("write fails", func(t *testing.T) {
		l := newScriptLink()
		l.failWriteAt = 1
		c := tunnelConn(l, 7)
		c.disconnect(10 * time.Millisecond)
		if c.connected {
			t.Fatal("tunnel should be dropped")
		}
	})

	t.Run("set deadline fails", func(t *testing.T) {
		l := newScriptLink()
		l.failDeadlineAt = 1
		c := tunnelConn(l, 7)
		c.disconnect(10 * time.Millisecond)
		if c.connected {
			t.Fatal("tunnel should be dropped")
		}
	})

	t.Run("no response", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		c.disconnect(10 * time.Millisecond)
		if c.connected {
			t.Fatal("tunnel should be dropped")
		}
		if f := parseLastFrame(t, l); f.Service != knxcodec.SvcDisconnectRequest {
			t.Fatalf("last service = 0x%04X", f.Service)
		}
	})

	t.Run("inbound tunnelling while waiting", func(t *testing.T) {
		l := newScriptLink()
		l.onWrite = func(l *scriptLink, raw []byte) {
			f, _ := knxcodec.ParseFrame(raw)
			if f.Service != knxcodec.SvcDisconnectRequest {
				return
			}
			l.push(tunnReqFrame(7, 0, ldataInd(t, 0x11FA, 1, true, knxcodec.APCIGroupValueWrite, nil, true)))
			l.push(fr(knxcodec.SvcDisconnectResponse, knxcodec.DisconnectResponse{Channel: 7}.Encode()))
		}
		c := tunnelConn(l, 7)
		c.disconnect(50 * time.Millisecond)
		if c.connected {
			t.Fatal("tunnel should be dropped")
		}
		var acks int
		l.mu.Lock()
		for _, w := range l.writes {
			if f, _ := knxcodec.ParseFrame(w); f.Service == knxcodec.SvcTunnellingACK {
				acks++
			}
		}
		l.mu.Unlock()
		if acks != 1 {
			t.Fatalf("tunnelling ACKs = %d, want 1", acks)
		}
	})
}

// ---------------------------------------------------------------------------
// 收发原语
// ---------------------------------------------------------------------------

func TestWriteFrameBranches(t *testing.T) {
	c := &conn{devID: "gw"}
	err := c.writeFrame(knxcodec.SvcDisconnectRequest, nil, "close")
	wantKindMore(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "link is down") {
		t.Fatalf("err = %v", err)
	}

	l := newScriptLink()
	l.failWriteAt = 1
	c = tunnelConn(l, 7)
	err = c.writeFrame(knxcodec.SvcDisconnectRequest, nil, "close")
	wantKindMore(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "udp write failed") {
		t.Fatalf("err = %v", err)
	}
	if c.link != nil {
		t.Fatal("a failed write must drop the socket")
	}
}

func TestReadFrameBranches(t *testing.T) {
	t.Run("closed context", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := c.readFrame(ctx, "read")
		wantKindMore(t, err, driver.ErrTimeout)
		if !strings.Contains(err.Error(), "context done") {
			t.Fatalf("err = %v", err)
		}
		if l.reads != 0 {
			t.Fatalf("reads = %d, want 0", l.reads)
		}
	})

	t.Run("nil link", func(t *testing.T) {
		c := &conn{devID: "gw"}
		_, err := c.readFrame(context.Background(), "read")
		wantKindMore(t, err, driver.ErrDisconnected)
	})

	t.Run("read error", func(t *testing.T) {
		l := newScriptLink()
		l.failReadAt = 1
		c := tunnelConn(l, 7)
		_, err := c.readFrame(context.Background(), "read")
		wantKindMore(t, err, driver.ErrDisconnected)
		if !strings.Contains(err.Error(), "udp read failed") {
			t.Fatalf("err = %v", err)
		}
		if c.link != nil {
			t.Fatal("a read error must drop the socket")
		}
	})

	t.Run("context cancelled during read", func(t *testing.T) {
		l := newScriptLink()
		l.failReadAt = 1
		l.readErr = os.ErrDeadlineExceeded
		ctx, cancel := context.WithCancel(context.Background())
		l.onRead = cancel
		c := tunnelConn(l, 7)
		_, err := c.readFrame(ctx, "read")
		wantKindMore(t, err, driver.ErrTimeout)
		if !strings.Contains(err.Error(), "context done") {
			t.Fatalf("err = %v", err)
		}
		if c.link == nil {
			t.Fatal("a cancelled deadline is not a link failure")
		}
	})

	t.Run("malformed datagram is skipped", func(t *testing.T) {
		l := newScriptLink()
		l.push([]byte("not a KNXnet/IP frame"))
		l.push(stateRespFrame(7, knxcodec.StatusNoError))
		c := tunnelConn(l, 7)
		f, err := c.readFrame(context.Background(), "read")
		if err != nil {
			t.Fatalf("readFrame: %v", err)
		}
		if f.Service != knxcodec.SvcConnectionStateRes {
			t.Fatalf("service = 0x%04X", f.Service)
		}
		if c.badDatagrams != 1 {
			t.Fatalf("badDatagrams = %d, want 1", c.badDatagrams)
		}
	})
}

func TestAcceptInboundBranches(t *testing.T) {
	t.Run("malformed request", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		if err := c.acceptInbound("read", []byte{4}); err != nil {
			t.Fatalf("acceptInbound: %v", err)
		}
		if c.badDatagrams != 1 || writeCount(l) != 0 {
			t.Fatalf("bad = %d writes = %d", c.badDatagrams, writeCount(l))
		}
	})

	t.Run("wrong channel is nacked", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		cemi := ldataInd(t, 0x11FA, 1, true, knxcodec.APCIGroupValueWrite, nil, true)
		if err := c.acceptInbound("read", knxcodec.TunnellingRequest{Channel: 9, Seq: 3, CEMI: cemi}.Encode()); err != nil {
			t.Fatalf("acceptInbound: %v", err)
		}
		f := parseLastFrame(t, l)
		if f.Service != knxcodec.SvcTunnellingACK {
			t.Fatalf("service = 0x%04X", f.Service)
		}
		ack, err := knxcodec.ParseTunnellingACK(f.Payload)
		if err != nil {
			t.Fatalf("parse ack: %v", err)
		}
		if ack.Channel != 9 || ack.Seq != 3 || ack.Status != knxcodec.StatusConnectionID {
			t.Fatalf("ack = %+v", ack)
		}
		if len(c.inbox) != 0 {
			t.Fatalf("inbox = %+v", c.inbox)
		}
	})

	t.Run("ack write fails", func(t *testing.T) {
		l := newScriptLink()
		l.failWriteAt = 1
		c := tunnelConn(l, 7)
		cemi := ldataInd(t, 0x11FA, 1, true, knxcodec.APCIGroupValueWrite, nil, true)
		err := c.acceptInbound("read", knxcodec.TunnellingRequest{Channel: 7, Seq: 0, CEMI: cemi}.Encode())
		wantKindMore(t, err, driver.ErrDisconnected)
		if len(c.inbox) != 0 {
			t.Fatalf("inbox = %+v", c.inbox)
		}
	})

	t.Run("malformed cEMI", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		if err := c.acceptInbound("read", knxcodec.TunnellingRequest{Channel: 7, Seq: 2, CEMI: []byte{0x2E, 0x00}}.Encode()); err != nil {
			t.Fatalf("acceptInbound: %v", err)
		}
		if c.badDatagrams != 1 {
			t.Fatalf("badDatagrams = %d", c.badDatagrams)
		}
		if len(c.inbox) != 0 {
			t.Fatalf("inbox = %+v", c.inbox)
		}
	})
}

func TestAnswerStateRequestBranches(t *testing.T) {
	t.Run("malformed", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		c.answerStateRequest([]byte{0x07}, "read")
		if c.badDatagrams != 1 || writeCount(l) != 0 {
			t.Fatalf("bad = %d writes = %d", c.badDatagrams, writeCount(l))
		}
	})

	t.Run("wrong channel", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		c.answerStateRequest(knxcodec.ConnectionStateRequest{Channel: 9}.Encode(), "read")
		f := parseLastFrame(t, l)
		if f.Service != knxcodec.SvcConnectionStateRes {
			t.Fatalf("service = 0x%04X", f.Service)
		}
		resp, err := knxcodec.ParseConnectionStateResponse(f.Payload)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if resp.Channel != 9 || resp.Status != knxcodec.StatusConnectionID {
			t.Fatalf("resp = %+v", resp)
		}
	})

	t.Run("not connected", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		c.connected = false
		c.answerStateRequest(knxcodec.ConnectionStateRequest{Channel: 7}.Encode(), "read")
		f := parseLastFrame(t, l)
		resp, _ := knxcodec.ParseConnectionStateResponse(f.Payload)
		if resp.Status != knxcodec.StatusConnectionID {
			t.Fatalf("resp = %+v", resp)
		}
	})

	t.Run("connected", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		c.answerStateRequest(knxcodec.ConnectionStateRequest{Channel: 7}.Encode(), "read")
		f := parseLastFrame(t, l)
		resp, _ := knxcodec.ParseConnectionStateResponse(f.Payload)
		if resp.Channel != 7 || resp.Status != knxcodec.StatusNoError {
			t.Fatalf("resp = %+v", resp)
		}
	})
}

func TestAnswerServerDisconnectBranches(t *testing.T) {
	t.Run("malformed", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		c.answerServerDisconnect([]byte{0x07})
		if c.badDatagrams != 1 || writeCount(l) != 0 {
			t.Fatalf("bad = %d writes = %d", c.badDatagrams, writeCount(l))
		}
	})

	t.Run("wrong channel", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		c.answerServerDisconnect(knxcodec.DisconnectRequest{Channel: 9}.Encode())
		f := parseLastFrame(t, l)
		resp, err := knxcodec.ParseDisconnectResponse(f.Payload)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if resp.Channel != 9 || resp.Status != knxcodec.StatusConnectionID {
			t.Fatalf("resp = %+v", resp)
		}
	})

	t.Run("matching channel", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		c.answerServerDisconnect(knxcodec.DisconnectRequest{Channel: 7}.Encode())
		f := parseLastFrame(t, l)
		resp, _ := knxcodec.ParseDisconnectResponse(f.Payload)
		if resp.Channel != 7 || resp.Status != knxcodec.StatusNoError {
			t.Fatalf("resp = %+v", resp)
		}
	})
}

// ---------------------------------------------------------------------------
// exchange / sendLast
// ---------------------------------------------------------------------------

func TestExchangeLinkNil(t *testing.T) {
	c := &conn{devID: "gw"}
	err := c.exchange(context.Background(), "read", nil, nil)
	wantKindMore(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "link is down") {
		t.Fatalf("err = %v", err)
	}
}

func TestExchangeSendFailure(t *testing.T) {
	l := newScriptLink()
	l.failWriteAt = 1
	c := tunnelConn(l, 7)
	err := c.exchange(context.Background(), "read", nil, nil)
	wantKindMore(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "udp write failed") {
		t.Fatalf("err = %v", err)
	}
}

// 写操作最后等链路层确认的窗口不能超过 ackTimeout：设备总预算再大，也不该
// 在没有 con 的网关上多等。窗口取小者，deadline 也应如是。
func TestExchangeConfirmWindowClamped(t *testing.T) {
	l := newScriptLink()
	l.onWrite = func(l *scriptLink, raw []byte) {
		f, _ := knxcodec.ParseFrame(raw)
		if f.Service != knxcodec.SvcTunnellingRequest {
			return
		}
		req, _ := knxcodec.ParseTunnellingRequest(f.Payload)
		l.push(ackFrame(7, req.Seq, knxcodec.StatusNoError))
	}
	c := tunnelConn(l, 7)
	c.st.ackTimeout = 100 * time.Millisecond
	if err := c.exchange(context.Background(), "write",
		[]byte{0x2E, 0x00, 0xBC, 0xE0, 0x11, 0xFA, 0x08, 0x01, 0x01, 0x00, 0x81}, nil); err != nil {
		t.Fatalf("exchange: %v", err)
	}
	l.mu.Lock()
	var last time.Time
	for _, d := range l.deadlines {
		if !d.IsZero() {
			last = d
		}
	}
	l.mu.Unlock()
	if left := time.Until(last); left > 280*time.Millisecond {
		t.Fatalf("confirm wait = %v, want it clamped to ackTimeout (100ms) not confirmWindow (300ms)", left)
	}
}

// 写操作等 con 超时后，若 ctx 恰好在此时结束，必须返回 ctx 的超时原因，而不是
// 安静地按「网关不回 con」成功——调用方已经撤销了这次写。
func TestExchangeContextDoneAfterConfirmTimeout(t *testing.T) {
	l := newScriptLink()
	ctx, cancel := context.WithCancel(context.Background())
	l.onWrite = func(l *scriptLink, raw []byte) {
		f, _ := knxcodec.ParseFrame(raw)
		if f.Service != knxcodec.SvcTunnellingRequest {
			return
		}
		req, _ := knxcodec.ParseTunnellingRequest(f.Payload)
		l.push(ackFrame(7, req.Seq, knxcodec.StatusNoError))
		l.mu.Lock()
		l.onEmpty = cancel
		l.mu.Unlock()
	}
	c := tunnelConn(l, 7)
	err := c.exchange(ctx, "write",
		[]byte{0x2E, 0x00, 0xBC, 0xE0, 0x11, 0xFA, 0x08, 0x01, 0x01, 0x00, 0x81}, nil)
	wantKindMore(t, err, driver.ErrTimeout)
	if !strings.Contains(err.Error(), "context done") {
		t.Fatalf("err = %v", err)
	}
}

func TestSendLastBranches(t *testing.T) {
	c := &conn{devID: "gw"}
	wantKindMore(t, c.sendLast(context.Background(), time.Second), driver.ErrDisconnected)

	l := newScriptLink()
	l.failDeadlineAt = 1
	c = tunnelConn(l, 7)
	wantKindMore(t, c.sendLast(context.Background(), time.Second), driver.ErrDisconnected)

	l = newScriptLink()
	l.failWriteAt = 1
	c = tunnelConn(l, 7)
	c.lastFrame = []byte{1, 2, 3}
	err := c.sendLast(context.Background(), time.Second)
	wantKindMore(t, err, driver.ErrDisconnected)
	if c.link != nil {
		t.Fatal("a failed send must drop the socket")
	}
}

// ---------------------------------------------------------------------------
// awaitACK / ackError
// ---------------------------------------------------------------------------

func TestAwaitACKBranches(t *testing.T) {
	seq := func(c *conn) uint8 { return c.seq }

	t.Run("context already done", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := c.awaitACK(ctx, "read", 0)
		wantKindMore(t, err, driver.ErrTimeout)
		if l.reads != 0 {
			t.Fatalf("reads = %d, want 0", l.reads)
		}
	})

	t.Run("non-timeout read error is not retried", func(t *testing.T) {
		l := newScriptLink()
		l.failReadAt = 1
		c := tunnelConn(l, 7)
		err := c.awaitACK(context.Background(), "read", 0)
		wantKindMore(t, err, driver.ErrDisconnected)
		if got := writeCount(l); got != 0 {
			t.Fatalf("writes = %d, want no retransmission", got)
		}
	})

	t.Run("retries exhausted", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		c.st.maxRetries = 0
		err := c.awaitACK(context.Background(), "read", 0)
		wantKindMore(t, err, driver.ErrTimeout)
		if !strings.Contains(err.Error(), "after 1 attempt(s); tunnel reset") {
			t.Fatalf("err = %v", err)
		}
		if c.connected {
			t.Fatal("an out-of-sync tunnel must be reset")
		}
	})

	t.Run("retransmits same frame", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		c.st.maxRetries = 1
		c.lastFrame = []byte{9, 9, 9}
		err := c.awaitACK(context.Background(), "read", 0)
		wantKindMore(t, err, driver.ErrTimeout)
		// 直接调 awaitACK 没有「首发」，因此这里只应看到一次重传。
		if got := writeCount(l); got != 1 {
			t.Fatalf("writes = %d, want exactly one retransmission", got)
		}
		if !strings.Contains(err.Error(), "after 2 attempt(s)") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("retransmission write fails", func(t *testing.T) {
		l := newScriptLink()
		c := tunnelConn(l, 7)
		c.st.maxRetries = 1
		c.lastFrame = []byte{9, 9, 9}
		l.failWriteAt = 1
		err := c.awaitACK(context.Background(), "read", 0)
		wantKindMore(t, err, driver.ErrDisconnected)
		if !strings.Contains(err.Error(), "udp write failed") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("malformed ACK is skipped", func(t *testing.T) {
		l := newScriptLink()
		l.push(fr(knxcodec.SvcTunnellingACK, []byte{0x04}))
		l.push(ackFrame(7, 0, knxcodec.StatusNoError))
		c := tunnelConn(l, 7)
		if err := c.awaitACK(context.Background(), "read", 0); err != nil {
			t.Fatalf("awaitACK: %v", err)
		}
		if c.badDatagrams != 1 || seq(c) != 1 {
			t.Fatalf("bad = %d seq = %d", c.badDatagrams, seq(c))
		}
	})

	t.Run("stale ACKs are ignored", func(t *testing.T) {
		l := newScriptLink()
		l.push(ackFrame(9, 0, knxcodec.StatusNoError))
		l.push(ackFrame(7, 3, knxcodec.StatusNoError))
		l.push(ackFrame(7, 0, knxcodec.StatusNoError))
		c := tunnelConn(l, 7)
		if err := c.awaitACK(context.Background(), "read", 0); err != nil {
			t.Fatalf("awaitACK: %v", err)
		}
		if seq(c) != 1 {
			t.Fatalf("seq = %d, want 1", seq(c))
		}
	})

	t.Run("inbound tunnelling request", func(t *testing.T) {
		l := newScriptLink()
		l.push(tunnReqFrame(7, 5, ldataInd(t, 0x11FA, 1, true, knxcodec.APCIGroupValueWrite, nil, true)))
		l.push(ackFrame(7, 0, knxcodec.StatusNoError))
		c := tunnelConn(l, 7)
		if err := c.awaitACK(context.Background(), "read", 0); err != nil {
			t.Fatalf("awaitACK: %v", err)
		}
		if len(c.inbox) != 1 {
			t.Fatalf("inbox = %+v", c.inbox)
		}
		var acks int
		l.mu.Lock()
		for _, w := range l.writes {
			if f, _ := knxcodec.ParseFrame(w); f.Service == knxcodec.SvcTunnellingACK {
				acks++
			}
		}
		l.mu.Unlock()
		if acks != 1 {
			t.Fatalf("tunnelling ACKs = %d, want 1", acks)
		}
	})

	t.Run("server disconnect", func(t *testing.T) {
		l := newScriptLink()
		l.push(fr(knxcodec.SvcDisconnectRequest, knxcodec.DisconnectRequest{Channel: 7}.Encode()))
		c := tunnelConn(l, 7)
		err := c.awaitACK(context.Background(), "read", 0)
		wantKindMore(t, err, driver.ErrDisconnected)
		if c.connected {
			t.Fatal("tunnel should be dropped")
		}
		if f := parseLastFrame(t, l); f.Service != knxcodec.SvcDisconnectResponse {
			t.Fatalf("last service = 0x%04X", f.Service)
		}
	})

	t.Run("state request from gateway", func(t *testing.T) {
		l := newScriptLink()
		l.push(fr(knxcodec.SvcConnectionStateReq, knxcodec.ConnectionStateRequest{Channel: 7}.Encode()))
		l.push(ackFrame(7, 0, knxcodec.StatusNoError))
		c := tunnelConn(l, 7)
		if err := c.awaitACK(context.Background(), "read", 0); err != nil {
			t.Fatalf("awaitACK: %v", err)
		}
		if f := parseLastFrame(t, l); f.Service != knxcodec.SvcConnectionStateRes {
			t.Fatalf("last service = 0x%04X", f.Service)
		}
	})

	t.Run("unknown service", func(t *testing.T) {
		l := newScriptLink()
		l.push(fr(knxcodec.SvcSearchRequest, nil))
		l.push(ackFrame(7, 0, knxcodec.StatusNoError))
		c := tunnelConn(l, 7)
		if err := c.awaitACK(context.Background(), "read", 0); err != nil {
			t.Fatalf("awaitACK: %v", err)
		}
	})
}

func TestAckErrorBranches(t *testing.T) {
	l := newScriptLink()
	c := tunnelConn(l, 7)
	err := c.ackError("read", knxcodec.StatusConnectionID)
	wantKindMore(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "re-established") {
		t.Fatalf("err = %v", err)
	}
	if c.connected {
		t.Fatal("an unknown channel must reset the tunnel")
	}

	c = tunnelConn(l, 7)
	err = c.ackError("read", knxcodec.StatusTunnellingLayer)
	wantKindMore(t, err, driver.ErrProtocol)
	if driver.IsRetryable(err) {
		t.Fatalf("unexpected retryable: %v", err)
	}
	if !c.connected {
		t.Fatal("a plain protocol rejection must not drop the tunnel")
	}
}

// ---------------------------------------------------------------------------
// awaitValue
// ---------------------------------------------------------------------------

func TestAwaitValueBranches(t *testing.T) {
	acceptInd := func(m knxcodec.LData) (bool, error) {
		return m.MsgCode == knxcodec.MsgLDataInd, nil
	}

	t.Run("nil link", func(t *testing.T) {
		c := &conn{devID: "gw"}
		err := c.awaitValue(context.Background(), "read", time.Second, acceptInd)
		wantKindMore(t, err, driver.ErrDisconnected)
	})

	t.Run("set deadline fails", func(t *testing.T) {
		l := newScriptLink()
		l.failDeadlineAt = 1
		c := tunnelConn(l, 7)
		err := c.awaitValue(context.Background(), "read", time.Second, acceptInd)
		wantKindMore(t, err, driver.ErrDisconnected)
	})

	t.Run("inbound request lands in inbox", func(t *testing.T) {
		l := newScriptLink()
		l.push(tunnReqFrame(7, 0, ldataInd(t, 0x11FA, 1, true, knxcodec.APCIGroupValueResponse, nil, true)))
		c := tunnelConn(l, 7)
		if err := c.awaitValue(context.Background(), "read", time.Second, acceptInd); err != nil {
			t.Fatalf("awaitValue: %v", err)
		}
	})

	t.Run("server disconnect", func(t *testing.T) {
		l := newScriptLink()
		l.push(fr(knxcodec.SvcDisconnectRequest, knxcodec.DisconnectRequest{Channel: 7}.Encode()))
		c := tunnelConn(l, 7)
		err := c.awaitValue(context.Background(), "read", time.Second, acceptInd)
		wantKindMore(t, err, driver.ErrDisconnected)
		if c.connected {
			t.Fatal("tunnel should be dropped")
		}
		if f := parseLastFrame(t, l); f.Service != knxcodec.SvcDisconnectResponse {
			t.Fatalf("last service = 0x%04X", f.Service)
		}
	})

	t.Run("state request from gateway", func(t *testing.T) {
		l := newScriptLink()
		l.push(fr(knxcodec.SvcConnectionStateReq, knxcodec.ConnectionStateRequest{Channel: 7}.Encode()))
		l.push(tunnReqFrame(7, 0, ldataInd(t, 0x11FA, 1, true, knxcodec.APCIGroupValueResponse, nil, true)))
		c := tunnelConn(l, 7)
		if err := c.awaitValue(context.Background(), "read", time.Second, acceptInd); err != nil {
			t.Fatalf("awaitValue: %v", err)
		}
		var sawState bool
		l.mu.Lock()
		for _, w := range l.writes {
			if f, _ := knxcodec.ParseFrame(w); f.Service == knxcodec.SvcConnectionStateRes {
				sawState = true
			}
		}
		l.mu.Unlock()
		if !sawState {
			t.Fatal("gateway state request was not answered")
		}
	})

	t.Run("unknown service", func(t *testing.T) {
		l := newScriptLink()
		l.push(fr(knxcodec.SvcSearchRequest, nil))
		l.push(tunnReqFrame(7, 0, ldataInd(t, 0x11FA, 1, true, knxcodec.APCIGroupValueResponse, nil, true)))
		c := tunnelConn(l, 7)
		if err := c.awaitValue(context.Background(), "read", time.Second, acceptInd); err != nil {
			t.Fatalf("awaitValue: %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// Read
// ---------------------------------------------------------------------------

// countingCtx 的 Err 在第 after 次调用后返回取消：用于精确覆盖「上一轮事务
// 正常结束、下一轮开始前 ctx 已取消」这一时刻。用真实计时器会变成 flaky。
type countingCtx struct {
	context.Context
	calls int
	after int
}

func (c *countingCtx) Err() error {
	c.calls++
	if c.after > 0 && c.calls >= c.after {
		return context.Canceled
	}
	return nil
}

func TestReadClosedAndCancelBetweenPoints(t *testing.T) {
	c := &conn{devID: "gw", closed: true}
	_, err := c.Read(context.Background(), nil)
	wantKindMore(t, err, driver.ErrDisconnected)

	l := newScriptLink()
	l.onWrite = simpleGateway(7, func(uint16) (uint16, []byte, bool) {
		return knxcodec.APCIGroupValueResponse, nil, true
	})
	c = openScript(t, l, model.Device{ID: "gw"})
	prime(c, 7)

	// 第一轮读完成需要 3 次 Err（循环顶端、等 ACK、等值）；第 4 次（第二轮
	// 顶端）返回取消。
	ctx := &countingCtx{Context: context.Background(), after: 4}
	spans := []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		ref("a", "1/1/1", "1.001", model.TypeBool),
		ref("b", "1/1/2", "1.001", model.TypeBool),
	}}}
	out, err := c.Read(ctx, spans)
	wantKindMore(t, err, driver.ErrTimeout)
	if len(out) != 2 {
		t.Fatalf("samples = %d, want 2", len(out))
	}
	if out[0].Err != nil || !out[0].Value.Bool {
		t.Fatalf("first sample = %+v", out[0])
	}
	if out[1].Err == nil || out[1].Quality != model.QualityTimeout {
		t.Fatalf("second sample = %+v, want an explicit timeout without touching the wire", out[1])
	}
	var requests int
	l.mu.Lock()
	for _, w := range l.writes {
		if f, _ := knxcodec.ParseFrame(w); f.Service == knxcodec.SvcTunnellingRequest {
			requests++
		}
	}
	l.mu.Unlock()
	if requests != 1 {
		t.Fatalf("tunnelling requests = %d, want only the first point (the second must not be attempted)", requests)
	}
}

// ensure 失败（链路重建不了）必须把本轮剩下的点位全部显式标坏并立即返回：
// 继续逐个等超时只会把一轮采集拖成 N 倍。
func TestReadEnsureFailureMarksRest(t *testing.T) {
	c := &conn{
		devID: "gw", addr: "no such host:3671", timeout: 100 * time.Millisecond,
		st:   settings{heartbeat: time.Minute, ackTimeout: 100 * time.Millisecond, maxRetries: 0},
		byID: map[string]pointPlan{},
	}
	spans := []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		ref("a", "1/1/1", "1.001", model.TypeBool),
		ref("b", "1/1/2", "1.001", model.TypeBool),
	}}}
	out, err := c.Read(context.Background(), spans)
	wantKindMore(t, err, driver.ErrDisconnected)
	if len(out) != 2 {
		t.Fatalf("samples = %d", len(out))
	}
	for i, s := range out {
		if s.Err == nil || s.Quality != model.QualityCommError {
			t.Fatalf("sample %d = %+v", i, s)
		}
	}
}

// readOne 必须只接受「本组地址 + GroupValueResponse」：同一总线上别的组地址、
// 别的设备发的写/读、以及非组值服务都不是这次读的回答。
func TestReadOneFiltersForeignBusTraffic(t *testing.T) {
	l := newScriptLink()
	ga := uint16(knxcodec.NewGroupAddress(1, 1, 1))
	l.onWrite = func(l *scriptLink, raw []byte) {
		f, err := knxcodec.ParseFrame(raw)
		if err != nil || f.Service != knxcodec.SvcTunnellingRequest {
			return
		}
		req, err := knxcodec.ParseTunnellingRequest(f.Payload)
		if err != nil {
			return
		}
		l.push(ackFrame(7, req.Seq, knxcodec.StatusNoError))
		// 1) 别的组地址；2) 物理寻址（不是组播）；3) 非组值服务；
		// 4) 正确的 GroupValueResponse。
		l.push(tunnReqFrame(7, 1, ldataInd(t, 0x11FA, uint16(knxcodec.NewGroupAddress(2, 1, 1)), true, knxcodec.APCIGroupValueResponse, nil, false)))
		l.push(tunnReqFrame(7, 2, ldataInd(t, 0x11FA, ga, false, knxcodec.APCIGroupValueResponse, nil, false)))
		l.push(tunnReqFrame(7, 3, ldataInd(t, 0x11FA, ga, true, 0x0100, nil, false)))
		l.push(tunnReqFrame(7, 4, ldataInd(t, 0x11FA, ga, true, knxcodec.APCIGroupValueResponse, nil, true)))
	}
	c := tunnelConn(l, 7)
	plan, err := planPoint(ref("lamp", "1/1/1", "1.001", model.TypeBool))
	if err != nil {
		t.Fatalf("planPoint: %v", err)
	}
	v, err := c.readOne(context.Background(), plan)
	if err != nil {
		t.Fatalf("readOne: %v", err)
	}
	if !v.Bool {
		t.Fatalf("value = %+v", v)
	}
}

// 线格式宽度正确但数值是保留值（0x7FFF）时，DecodeGroupValue 放行、DPT.Decode
// 拒绝：这属于点表/设备类型对不上，必须报地址错而不是静默读出一个数。
func TestReadOneDecodeFailure(t *testing.T) {
	srv := newSim(t)
	if err := srv.SetPayload("2/1/1", knxcodec.Payload{Data: []byte{0x7F, 0xFF}}); err != nil {
		t.Fatalf("SetPayload: %v", err)
	}
	c := openSim(t, srv, nil)
	s := readOne(t, c, ref("temp", "2/1/1", "9.001", model.TypeFloat32))
	wantKindMore(t, s.Err, driver.ErrAddress)
	if !strings.Contains(s.Err.Error(), "reserved 0x7FFF") {
		t.Fatalf("err = %v", s.Err)
	}
}

// 线宽与点表不符时，错误必须指出「差几个字节」：这一点靠 DPT.Decode
// 兜不住（那时数据已经被当成另一种宽度解释过了）。
func TestReadOneRejectsWrongPayloadWidth(t *testing.T) {
	srv := newSim(t)
	if err := srv.SetPayload("2/1/1", knxcodec.Payload{Data: []byte{0x01}}); err != nil {
		t.Fatalf("SetPayload: %v", err)
	}
	c := openSim(t, srv, nil)
	s := readOne(t, c, ref("temp", "2/1/1", "9.001", model.TypeFloat32))
	wantKindMore(t, s.Err, driver.ErrAddress)
	if !strings.Contains(s.Err.Error(), "needs 2 data bytes") {
		t.Fatalf("err = %v", s.Err)
	}
}

// ---------------------------------------------------------------------------
// Write
// ---------------------------------------------------------------------------

func TestWriteClosed(t *testing.T) {
	c := &conn{devID: "gw", closed: true}
	_, err := c.Write(context.Background(), []driver.WriteRequest{{PointID: "p"}})
	wantKindMore(t, err, driver.ErrDisconnected)
}

func TestWritePlanError(t *testing.T) {
	l := newScriptLink()
	c := tunnelConn(l, 7)
	addr := model.Address{Kind: model.AddressRegister, Path: "1/1/1", DPT: "1.001"}
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "p", Address: addr, DataType: model.TypeBool, Value: model.BoolValue(true),
	}})
	wantKindMore(t, err, driver.ErrAddress)
	if len(res) != 1 || res[0].Err == nil || res[0].Quality != model.QualityAddressError {
		t.Fatalf("result = %+v", res)
	}
	if got := writeCount(l); got != 0 {
		t.Fatalf("writes = %d, want 0", got)
	}
}

func TestWriteEnsureFailure(t *testing.T) {
	c := &conn{
		devID: "gw", addr: "no such host:3671", timeout: 100 * time.Millisecond,
		st:   settings{heartbeat: time.Minute, ackTimeout: 100 * time.Millisecond, maxRetries: 0},
		byID: map[string]pointPlan{},
	}
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "p", Address: ref("p", "1/1/1", "1.001", model.TypeBool).Address,
		DataType: model.TypeBool, Value: model.BoolValue(true),
	}})
	wantKindMore(t, err, driver.ErrDisconnected)
	if len(res) != 1 || !strings.Contains(res[0].Err.Error(), "tunnel is not available") {
		t.Fatalf("result = %+v", res)
	}
	if res[0].Quality != model.QualityCommError {
		t.Fatalf("quality = %v", res[0].Quality)
	}
}

// 写超时后，同批剩下的点必须显式标坏并短路：继续发只会延长故障窗口，且可能
// 在隧道已错位时把后续写落到错误的状态上。
func TestWriteTimeoutSkipsRest(t *testing.T) {
	l := newScriptLink() // 不回任何帧：第一次等 ACK 就超时
	c := openScript(t, l, model.Device{ID: "gw", Labels: map[string]string{"maxRetries": "0"}})
	prime(c, 7)
	reqs := []driver.WriteRequest{
		{PointID: "a", Address: ref("a", "1/1/1", "1.001", model.TypeBool).Address,
			DataType: model.TypeBool, Value: model.BoolValue(true)},
		{PointID: "b", Address: ref("b", "1/1/2", "1.001", model.TypeBool).Address,
			DataType: model.TypeBool, Value: model.BoolValue(false)},
	}
	res, err := c.Write(context.Background(), reqs)
	wantKindMore(t, err, driver.ErrTimeout)
	if len(res) != 2 {
		t.Fatalf("results = %d", len(res))
	}
	if !strings.Contains(res[0].Err.Error(), "no TUNNELLING_ACK for the write to 1/1/1") {
		t.Fatalf("first err = %v", res[0].Err)
	}
	if res[1].Err == nil || res[1].Quality != model.QualityTimeout {
		t.Fatalf("second result = %+v", res[1])
	}
	if got := writeCount(l); got != 1 {
		t.Fatalf("writes = %d, want only the first request", got)
	}
	if c.connected {
		t.Fatal("a timed-out ACK must reset the tunnel")
	}
}

// 网关发来的隧道报文必须被 ACK；ACK 写不出去时，等待中的事务不能继续装作
// 没看见——链路已经坏了，继续等只会把一次写失败拖成一次超时。
func TestInboundACKWriteFailurePropagates(t *testing.T) {
	cemi := func(t *testing.T) []byte {
		return ldataInd(t, 0x11FA, 1, true, knxcodec.APCIGroupValueWrite, nil, true)
	}

	t.Run("checkState", func(t *testing.T) {
		l := newScriptLink()
		l.push(tunnReqFrame(7, 0, cemi(t)))
		l.failWriteAt = 2 // 1 = CONNECTIONSTATE_REQUEST, 2 = 对入站报文的 ACK
		c := tunnelConn(l, 7)
		err := c.checkState(context.Background(), "heartbeat", true)
		wantKindMore(t, err, driver.ErrDisconnected)
		if !strings.Contains(err.Error(), "udp write failed") {
			t.Fatalf("err = %v, want the ACK write failure as the cause", err)
		}
	})

	t.Run("disconnect", func(t *testing.T) {
		l := newScriptLink()
		l.push(tunnReqFrame(7, 0, cemi(t)))
		l.failWriteAt = 2 // 1 = DISCONNECT_REQUEST, 2 = 对入站报文的 ACK
		c := tunnelConn(l, 7)
		c.disconnect(50 * time.Millisecond)
		if c.connected {
			t.Fatal("tunnel should be dropped")
		}
	})

	t.Run("awaitACK", func(t *testing.T) {
		l := newScriptLink()
		l.push(tunnReqFrame(7, 0, cemi(t)))
		l.failWriteAt = 1
		c := tunnelConn(l, 7)
		err := c.awaitACK(context.Background(), "read", 0)
		wantKindMore(t, err, driver.ErrDisconnected)
		if !strings.Contains(err.Error(), "udp write failed") {
			t.Fatalf("err = %v, want the ACK write failure as the cause", err)
		}
	})

	t.Run("awaitValue", func(t *testing.T) {
		l := newScriptLink()
		l.push(tunnReqFrame(7, 0, cemi(t)))
		l.failWriteAt = 1
		c := tunnelConn(l, 7)
		err := c.awaitValue(context.Background(), "read", time.Second,
			func(knxcodec.LData) (bool, error) { return false, nil })
		wantKindMore(t, err, driver.ErrDisconnected)
		if !strings.Contains(err.Error(), "udp write failed") {
			t.Fatalf("err = %v, want the ACK write failure as the cause", err)
		}
	})
}

// ensure 只在链路确实丢了的时候才重建；隧道已建立且心跳未到期时也不能再
// CONNECT 一次——重连会把序号归零，而网关那边的通道号还开着。
func TestEnsureKeepsExistingLinkAndTunnel(t *testing.T) {
	l := newScriptLink()
	c := tunnelConn(l, 7)
	c.st.heartbeat = time.Minute
	c.lastActivity = time.Now()
	if err := c.ensure(context.Background()); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if c.link != l {
		t.Fatalf("ensure replaced a live link with %T", c.link)
	}
	if got := writeCount(l); got != 0 {
		t.Fatalf("writes = %d, want 0 (no redial, no reconnect, no heartbeat)", got)
	}
	if !c.connected {
		t.Fatal("an established tunnel was torn down")
	}
}

// ---------------------------------------------------------------------------
// 辅助
// ---------------------------------------------------------------------------

func TestDeadlinePrefersEarlierContextDeadline(t *testing.T) {
	c := &conn{devID: "gw", timeout: time.Hour}
	dl := time.Now().Add(100 * time.Millisecond)
	ctx, cancel := context.WithDeadline(context.Background(), dl)
	defer cancel()
	got := c.deadline(ctx)
	if !got.Equal(dl) && got.After(dl) {
		t.Fatalf("deadline = %v, want the earlier ctx deadline %v", got, dl)
	}

	got = c.deadline(context.Background())
	if left := time.Until(got); left < 50*time.Minute {
		t.Fatalf("without ctx deadline the device timeout must win: %v", left)
	}
}

func TestDebugWithLogger(t *testing.T) {
	var buf bytes.Buffer
	c := &conn{log: slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	c.debug("hello", "channel", 7)
	if !strings.Contains(buf.String(), "knx: hello") || !strings.Contains(buf.String(), "channel=7") {
		t.Fatalf("log = %q", buf.String())
	}
}

// ---------------------------------------------------------------------------
// 元数据与配置契约
// ---------------------------------------------------------------------------

// 元数据是控制台渲染表单与能力矩阵的唯一来源：少写一个 CapUnsupported，
// 调度器就会去调用一个不存在的订阅接口。
func TestMetaComplete(t *testing.T) {
	m := New().Meta()
	if m.Name != "KNXnet/IP" || m.Version != "0.1.0" || m.SDKVersion != driver.SDKVersion {
		t.Fatalf("name/version/sdk = %q/%q/%q", m.Name, m.Version, m.SDKVersion)
	}
	if len(m.Roles) != 1 || m.Roles[0] != driver.RoleMaster {
		t.Fatalf("roles = %v", m.Roles)
	}
	want := driver.Capabilities{
		Read: driver.CapSupported, Write: driver.CapSupported,
		Subscribe: driver.CapUnsupported, Browse: driver.CapUnsupported,
		Discovery: driver.CapUnsupported, MultiRead: driver.CapUnsupported,
		BitAccess: driver.CapUnsupported, StructTypes: driver.CapUnsupported,
	}
	if m.Capabilities != want {
		t.Fatalf("capabilities = %+v, want %+v", m.Capabilities, want)
	}

	cfg := make(map[string]driver.ConfigField, len(m.ConfigFields))
	for _, f := range m.ConfigFields {
		cfg[f.Name] = f
	}
	addr, ok := cfg["transport.address"]
	if !ok || !addr.Required || addr.Scope != "channel" || addr.Placeholder != "192.168.1.10:3671" {
		t.Fatalf("transport.address = %+v (found=%v)", addr, ok)
	}
	if hb := cfg["labels.heartbeat"]; hb.Default != "60s" || hb.Scope != "device" || hb.Type != "duration" {
		t.Fatalf("labels.heartbeat = %+v", hb)
	}
	if ack := cfg["labels.ackTimeout"]; ack.Default != "1s" || ack.Scope != "device" || ack.Type != "duration" {
		t.Fatalf("labels.ackTimeout = %+v", ack)
	}
	if r := cfg["labels.maxRetries"]; r.Default != 2 || r.Scope != "device" || r.Type != "int" {
		t.Fatalf("labels.maxRetries = %+v", r)
	}

	pt := make(map[string]driver.ConfigField, len(m.PointFields))
	for _, f := range m.PointFields {
		pt[f.Name] = f
	}
	kind, ok := pt["address.kind"]
	if !ok || !kind.Required || kind.Scope != "point" ||
		len(kind.Enum) != 1 || kind.Enum[0] != "symbol" {
		t.Fatalf("address.kind = %+v (found=%v)", kind, ok)
	}
	if dpt := pt["address.dpt"]; !dpt.Required || dpt.Scope != "point" || dpt.Placeholder != "9.001" {
		t.Fatalf("address.dpt = %+v", dpt)
	}
	dt := pt["dataType"]
	wantTypes := []string{"bool", "int8", "uint8", "int16", "uint16", "int32", "uint32", "float32", "float64"}
	if !dt.Required || dt.Scope != "point" || len(dt.Enum) != len(wantTypes) {
		t.Fatalf("dataType = %+v", dt)
	}
	for i, want := range wantTypes {
		if dt.Enum[i] != want {
			t.Fatalf("dataType enum = %v, want %v", dt.Enum, wantTypes)
		}
	}
	if !strings.Contains(m.Description, "TUNNELING over UDP 3671") {
		t.Fatalf("description = %q", m.Description)
	}
}

// 默认值必须真的落在 settings 上：把 defaultAckTimeout 改成 2s 而没人发现，
// 意味着每个「网关不回 ACK」的设备都多等一倍。
func TestParseSettingsDefaults(t *testing.T) {
	st, err := parseSettings(driver.OpenConfig{Device: model.Device{ID: "gw"}})
	if err != nil {
		t.Fatalf("parseSettings: %v", err)
	}
	if st.heartbeat != 60*time.Second {
		t.Fatalf("heartbeat = %v, want 60s", st.heartbeat)
	}
	if st.ackTimeout != time.Second {
		t.Fatalf("ackTimeout = %v, want 1s", st.ackTimeout)
	}
	if st.maxRetries != 2 {
		t.Fatalf("maxRetries = %d, want 2", st.maxRetries)
	}
	if st.hasSource || st.source != 0 {
		t.Fatalf("source = %v (has=%v), want none", st.source, st.hasSource)
	}
}

// 上下界必须按「包含端点」判定：1s 的心跳和 100ms 的 ACK 超时都是合法的
// 最紧配置，把端点判成越界会让现场没法把采集调到最灵敏。
func TestParseSettingsBounds(t *testing.T) {
	cases := []struct {
		name  string
		label map[string]string
		dev   model.Duration
		ok    bool
		want  string
	}{
		{"heartbeat lower bound", map[string]string{"heartbeat": "1s"}, 0, true, ""},
		{"heartbeat below lower", map[string]string{"heartbeat": "999ms"}, 0, false, "1s..1m0s"},
		{"heartbeat upper bound", map[string]string{"heartbeat": "60s"}, 0, true, ""},
		{"heartbeat above upper", map[string]string{"heartbeat": "61s"}, 0, false, "1s..1m0s"},
		{"ack lower bound", map[string]string{"ackTimeout": "100ms"}, model.Duration(30 * time.Second), true, ""},
		{"ack below lower", map[string]string{"ackTimeout": "99ms"}, model.Duration(30 * time.Second), false, "100ms..10s"},
		{"ack upper bound", map[string]string{"ackTimeout": "10s"}, model.Duration(30 * time.Second), true, ""},
		{"ack above upper", map[string]string{"ackTimeout": "10001ms"}, model.Duration(30 * time.Second), false, "100ms..10s"},
		{"retries zero", map[string]string{"maxRetries": "0"}, 0, true, ""},
		{"retries upper bound", map[string]string{"maxRetries": "5"}, 0, true, ""},
		{"retries above upper", map[string]string{"maxRetries": "6"}, 0, false, "0..5"},
		{"retries negative", map[string]string{"maxRetries": "-1"}, 0, false, "0..5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseSettings(driver.OpenConfig{Device: model.Device{ID: "gw", Timeout: tc.dev, Labels: tc.label}})
			if tc.ok {
				if err != nil {
					t.Fatalf("parseSettings: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
		})
	}
}

// 解析失败的原文必须保留：现场把「soon」敲成标签值时，只有
// `time: invalid duration` 能告诉他错的是格式而不是范围。
func TestParseSettingsKeepsParseCause(t *testing.T) {
	cases := []struct {
		name  string
		label map[string]string
		want  string
	}{
		{"heartbeat", map[string]string{"heartbeat": "soon"}, "invalid duration"},
		{"ackTimeout", map[string]string{"ackTimeout": "later"}, "invalid duration"},
		{"sourceAddress", map[string]string{"sourceAddress": "gateway"}, "individual address"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseSettings(driver.OpenConfig{Device: model.Device{Labels: tc.label}})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
		})
	}
}

// 配置错误在 Open 期就该是「不支持/配置错」，不能被归成地址错或协议错：
// 后者会让调度器按点位逐个重试，永远好不了。
func TestOpenSettingsErrorIsUnsupported(t *testing.T) {
	d := NewWithDialer(func(context.Context, string, time.Duration) (transport.Datagram, error) {
		return newScriptLink(), nil
	})
	_, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: testChannel("127.0.0.1:3671"),
		Device:  model.Device{ID: "gw", Labels: map[string]string{"heartbeat": "90s"}},
	})
	wantKindMore(t, err, driver.ErrUnsupported)
	wantOpMore(t, err, "open")
}

// Open 解析出的 timeout、点位计划与索引必须随连接一起保留：Read 依赖
// byID 才能把「只给了点位 ID」的引用落到配置里的组地址上。
func TestOpenRetainsParsedShape(t *testing.T) {
	var dialed string
	d := NewWithDialer(func(_ context.Context, addr string, _ time.Duration) (transport.Datagram, error) {
		dialed = addr
		return newScriptLink(), nil
	})
	ic, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: testChannel("127.0.0.1:3671"),
		Device: model.Device{ID: "gw", Timeout: model.Duration(5 * time.Second), Points: []model.Point{
			{ID: "a", Enabled: true, DataType: model.TypeBool,
				Address: model.Address{Kind: model.AddressSymbol, Path: "1/1/1", DPT: "1.001"}},
			{ID: "b", Enabled: true, DataType: model.TypeFloat32,
				Address: model.Address{Kind: model.AddressSymbol, Path: "2/1/1", DPT: "9.001"}},
		}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	c := ic.(*conn)
	if dialed != "127.0.0.1:3671" {
		t.Fatalf("dialed %q", dialed)
	}
	if c.timeout != 5*time.Second {
		t.Fatalf("timeout = %v, want the device timeout", c.timeout)
	}
	if len(c.points) != 2 {
		t.Fatalf("points = %d, want 2", len(c.points))
	}
	if len(c.byID) != 2 {
		t.Fatalf("byID = %v", c.byID)
	}
	if p, ok := c.byID["b"]; !ok || p.ga.String() != "2/1/1" || p.dpt.String() != "9.001" {
		t.Fatalf("byID[b] = %+v (found=%v)", p, ok)
	}
}

// ---------------------------------------------------------------------------
// 链路与事务的观测点
// ---------------------------------------------------------------------------

func countService(l *scriptLink, svc uint16) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, w := range l.writes {
		if f, err := knxcodec.ParseFrame(w); err == nil && f.Service == svc {
			n++
		}
	}
	return n
}

func lastDeadline(l *scriptLink) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	var last time.Time
	for _, d := range l.deadlines {
		if !d.IsZero() {
			last = d
		}
	}
	return last
}

// Probe 在建不出链路时必须报「拨号失败」，而不是把后面的 checkState
// 错误当成根因；两者都是断链，但只有前者能指向地址/网络配置。
func TestProbeReportsDialFailure(t *testing.T) {
	c := &conn{
		devID: "gw", addr: "no such host:3671", timeout: 100 * time.Millisecond,
		st:   settings{heartbeat: time.Minute, ackTimeout: 100 * time.Millisecond, maxRetries: 0},
		byID: map[string]pointPlan{},
	}
	err := c.Probe(context.Background())
	wantKindMore(t, err, driver.ErrDisconnected)
	wantOpMore(t, err, "dial")
}

// Probe 一律做一次 CONNECTIONSTATE：刚建好的隧道也可能已经被网关回收，
// 「心跳未到期」不是跳过建链后校验的理由。
func TestProbeAlwaysChecksState(t *testing.T) {
	l := newScriptLink()
	l.onWrite = simpleGateway(7, nil)
	c := tunnelConn(l, 7)
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if n := countService(l, knxcodec.SvcConnectionStateReq); n != 1 {
		t.Fatalf("CONNECTIONSTATE requests = %d, want 1", n)
	}
}

// Close 必须幂等：第二次调用不能再去碰已经关掉的套接字，也不能把
// c.link 之外的引用搞丢（调度器会在 defer 里重复 Close）。
func TestCloseIsIdempotentAndClosesLink(t *testing.T) {
	l := newScriptLink()
	c := tunnelConn(l, 7)
	c.closed = true
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if c.link != l {
		t.Fatalf("a closed conn lost its link: %T", c.link)
	}
	if l.closed {
		t.Fatal("a closed conn must not close the link twice")
	}

	c = tunnelConn(l, 7)
	c.connected = false
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !l.closed {
		t.Fatal("Close must close the socket")
	}
	if c.link != nil {
		t.Fatalf("link = %v, want nil", c.link)
	}
}

// 已连接的 Close 必须先把通道还给网关：否则网关的隧道槽位要等它自己
// 的超时才释放，频繁重启的采集机很快就把 4 个槽位耗光。
func TestCloseReleasesTunnel(t *testing.T) {
	l := newScriptLink()
	l.onWrite = func(l *scriptLink, raw []byte) {
		if f, _ := knxcodec.ParseFrame(raw); f.Service == knxcodec.SvcDisconnectRequest {
			l.push(fr(knxcodec.SvcDisconnectResponse,
				knxcodec.DisconnectResponse{Channel: 7}.Encode()))
		}
	}
	c := tunnelConn(l, 7)
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if n := countService(l, knxcodec.SvcDisconnectRequest); n != 1 {
		t.Fatalf("DISCONNECT requests = %d, want 1", n)
	}
}

// 建链之前丢弃隧道报文的那个 case 必须保持「只丢弃不 ACK」：两条分支的
// 行为都是 continue，但把 case 改错会让后续维护者以为这里会处理报文。
func TestConnectDiscardsBusTrafficWithoutACK(t *testing.T) {
	l := newScriptLink()
	l.onWrite = func(l *scriptLink, raw []byte) {
		if f, _ := knxcodec.ParseFrame(raw); f.Service != knxcodec.SvcConnectRequest {
			return
		}
		l.push(tunnReqFrame(9, 0, ldataInd(t, 0x11FA, 1, true, knxcodec.APCIGroupValueWrite, nil, true)))
		l.push(connectOK(7, knxcodec.HPAI{}, 0x11FA, true))
	}
	c := tunnelConn(l, 7)
	c.dropTunnel() // 未连接状态，ensure 会重新走 CONNECT
	if err := c.ensure(context.Background()); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if n := countService(l, knxcodec.SvcTunnellingACK); n != 0 {
		t.Fatalf("tunnelling ACKs = %d, want 0 (no channel yet)", n)
	}
}

// ---------------------------------------------------------------------------
// 心跳与断链
// ---------------------------------------------------------------------------

func TestCheckStateRejectedIsProtocolError(t *testing.T) {
	l := newScriptLink()
	l.onWrite = func(l *scriptLink, raw []byte) {
		if f, _ := knxcodec.ParseFrame(raw); f.Service == knxcodec.SvcConnectionStateReq {
			l.push(stateRespFrame(7, knxcodec.StatusTunnellingLayer))
		}
	}
	c := tunnelConn(l, 7)
	err := c.checkState(context.Background(), "heartbeat", true)
	wantKindMore(t, err, driver.ErrProtocol)
	if !strings.Contains(err.Error(), "gateway rejected CONNECTIONSTATE") {
		t.Fatalf("err = %v", err)
	}
}

// 心跳成功后必须把 lastActivity 推到当前：否则下一次 ensure 会以为
// 心跳到期，每个事务都要多发一轮 CONNECTIONSTATE。
func TestCheckStateUpdatesActivity(t *testing.T) {
	l := newScriptLink()
	l.onWrite = simpleGateway(7, nil)
	c := tunnelConn(l, 7)
	if err := c.checkState(context.Background(), "heartbeat", true); err != nil {
		t.Fatalf("checkState: %v", err)
	}
	if c.lastActivity.IsZero() {
		t.Fatal("lastActivity was not updated")
	}
	w := countService(l, knxcodec.SvcConnectionStateReq)
	if err := c.checkState(context.Background(), "heartbeat", false); err != nil {
		t.Fatalf("checkState: %v", err)
	}
	if n := countService(l, knxcodec.SvcConnectionStateReq); n != w {
		t.Fatalf("CONNECTIONSTATE requests = %d, want %d (heartbeat not due)", n, w)
	}
}

// 网关拒绝时不能记成「断链」：ErrDisconnected 会触发整台设备重连，
// 而这是一个明确的协议层拒绝，重连也不会改变结果。
func TestCheckStateConnectionIDIsDisconnected(t *testing.T) {
	l := newScriptLink()
	l.onWrite = func(l *scriptLink, raw []byte) {
		if f, _ := knxcodec.ParseFrame(raw); f.Service == knxcodec.SvcConnectionStateReq {
			l.push(stateRespFrame(7, knxcodec.StatusConnectionID))
		}
	}
	c := tunnelConn(l, 7)
	err := c.checkState(context.Background(), "heartbeat", true)
	wantKindMore(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "channel reclaimed") {
		t.Fatalf("err = %v", err)
	}
}

// ---------------------------------------------------------------------------
// DISCONNECT 的短路与收尾
// ---------------------------------------------------------------------------

func TestDisconnectWriteFailureSkipsWait(t *testing.T) {
	l := newScriptLink()
	l.failWriteAt = 1
	c := tunnelConn(l, 7)
	c.disconnect(10 * time.Millisecond)
	if l.reads != 0 || len(l.deadlines) != 0 {
		t.Fatalf("after a failed DISCONNECT: reads=%d deadlines=%d, want 0/0", l.reads, len(l.deadlines))
	}
	if c.connected {
		t.Fatal("tunnel should be dropped")
	}
}

func TestDisconnectDeadlineFailureSkipsWait(t *testing.T) {
	l := newScriptLink()
	l.failDeadlineAt = 1
	c := tunnelConn(l, 7)
	c.disconnect(10 * time.Millisecond)
	if l.reads != 0 {
		t.Fatalf("reads = %d, want 0", l.reads)
	}
	if n := countService(l, knxcodec.SvcDisconnectRequest); n != 1 {
		t.Fatalf("DISCONNECT requests = %d, want 1", n)
	}
}

// 收到 DISCONNECT_RESPONSE 就该收工，不能继续读到超时：一个已释放的
// 通道上再读只会读到别人的报文。
func TestDisconnectStopsAtResponse(t *testing.T) {
	l := newScriptLink()
	l.onWrite = func(l *scriptLink, raw []byte) {
		if f, _ := knxcodec.ParseFrame(raw); f.Service == knxcodec.SvcDisconnectRequest {
			l.push(fr(knxcodec.SvcDisconnectResponse,
				knxcodec.DisconnectResponse{Channel: 7}.Encode()))
		}
	}
	c := tunnelConn(l, 7)
	c.disconnect(50 * time.Millisecond)
	if l.reads != 1 {
		t.Fatalf("reads = %d, want 1", l.reads)
	}
	if c.connected {
		t.Fatal("tunnel should be dropped")
	}
}

func TestDropTunnelResetsState(t *testing.T) {
	l := newScriptLink()
	c := tunnelConn(l, 7)
	c.seq = 9
	c.inbox = []knxcodec.LData{{MsgCode: knxcodec.MsgLDataInd}}
	c.dropTunnel()
	if c.connected || c.channel != 0 || c.seq != 0 || len(c.inbox) != 0 {
		t.Fatalf("after dropTunnel: connected=%v channel=%d seq=%d inbox=%d",
			c.connected, c.channel, c.seq, len(c.inbox))
	}
}

// readFrame 是活动时间的唯一来源之一：收到任何报文都意味着网关还活着，
// 不更新会让心跳在「总线一直有流量」时仍然白发。
func TestReadFrameUpdatesActivity(t *testing.T) {
	l := newScriptLink()
	l.push(stateRespFrame(7, knxcodec.StatusNoError))
	c := tunnelConn(l, 7)
	c.lastActivity = time.Time{}
	if _, err := c.readFrame(context.Background(), "read"); err != nil {
		t.Fatalf("readFrame: %v", err)
	}
	if c.lastActivity.IsZero() {
		t.Fatal("lastActivity was not updated by readFrame")
	}
}

// inbox 上限 64：超过就不收，只计数。没有上限时，对面持续灌总线报文
// 会把内存吃光，而驱动的每一个事务只关心其中最多一条。
func TestAcceptInboundCapsInbox(t *testing.T) {
	l := newScriptLink()
	c := tunnelConn(l, 7)
	cemi := ldataInd(t, 0x11FA, 1, true, knxcodec.APCIGroupValueResponse, nil, true)
	for i := 0; i < 65; i++ {
		req := knxcodec.TunnellingRequest{Channel: 7, Seq: uint8(i), CEMI: cemi}.Encode()
		if err := c.acceptInbound("read", req); err != nil {
			t.Fatalf("acceptInbound #%d: %v", i, err)
		}
	}
	if len(c.inbox) != 64 {
		t.Fatalf("inbox = %d entries, want the 64 cap", len(c.inbox))
	}
}

// 每个事务开始时必须清空 inbox：上一轮残留的 GroupValueResponse 会让
// 这一轮的读直接「成功」，读出一个早就不成立的值。
func TestExchangeClearsStaleInbox(t *testing.T) {
	l := newScriptLink()
	l.onWrite = func(l *scriptLink, raw []byte) {
		f, _ := knxcodec.ParseFrame(raw)
		if f.Service != knxcodec.SvcTunnellingRequest {
			return
		}
		req, _ := knxcodec.ParseTunnellingRequest(f.Payload)
		l.push(ackFrame(7, req.Seq, knxcodec.StatusNoError))
		// 刻意不回总线报文：这一轮读应当超时。
	}
	c := tunnelConn(l, 7)
	ga := uint16(knxcodec.NewGroupAddress(1, 1, 1))
	c.inbox = []knxcodec.LData{{
		MsgCode: knxcodec.MsgLDataInd, IsGroup: true, Dest: ga,
		APCI: knxcodec.APCIGroupValueResponse, Bit: true,
	}}
	plan, err := planPoint(ref("lamp", "1/1/1", "1.001", model.TypeBool))
	if err != nil {
		t.Fatalf("planPoint: %v", err)
	}
	_, err = c.readOne(context.Background(), plan)
	wantKindMore(t, err, driver.ErrTimeout)
}

// 确认窗口取 confirmWindow 与 ackTimeout 的较小者。这里用「发送前一刻」
// 与记录的 deadline 做差，避免依赖调用后的剩余时间（那会随等待本身归零）。
func TestExchangeConfirmWindowDeadline(t *testing.T) {
	cases := []struct {
		name       string
		ackTimeout time.Duration
		want       time.Duration
	}{
		{"confirm window", 2 * time.Second, 300 * time.Millisecond},
		{"clamped to ack timeout", 100 * time.Millisecond, 100 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := newScriptLink()
			l.onWrite = func(l *scriptLink, raw []byte) {
				f, _ := knxcodec.ParseFrame(raw)
				if f.Service != knxcodec.SvcTunnellingRequest {
					return
				}
				req, _ := knxcodec.ParseTunnellingRequest(f.Payload)
				l.push(ackFrame(7, req.Seq, knxcodec.StatusNoError))
			}
			c := tunnelConn(l, 7)
			c.st.ackTimeout = tc.ackTimeout
			before := time.Now()
			if err := c.exchange(context.Background(), "write",
				[]byte{0x2E, 0x00, 0xBC, 0xE0, 0x11, 0xFA, 0x08, 0x01, 0x01, 0x00, 0x81}, nil); err != nil {
				t.Fatalf("exchange: %v", err)
			}
			got := lastDeadline(l).Sub(before)
			if got < tc.want-50*time.Millisecond || got > tc.want+50*time.Millisecond {
				t.Fatalf("confirm wait = %v, want %v", got, tc.want)
			}
		})
	}
}

// sendLast 的窗口不能被设备总预算吞掉：ACK 超时 100ms 时，重传的等待
// 也应该是 100ms，而不是 device.timeout 的几秒。
func TestSendLastUsesWindowDeadline(t *testing.T) {
	l := newScriptLink()
	c := tunnelConn(l, 7)
	c.timeout = 5 * time.Second
	c.lastFrame = []byte{1, 2, 3}
	before := time.Now()
	if err := c.sendLast(context.Background(), 100*time.Millisecond); err != nil {
		t.Fatalf("sendLast: %v", err)
	}
	if got := lastDeadline(l).Sub(before); got < 50*time.Millisecond || got > 150*time.Millisecond {
		t.Fatalf("deadline = %v from now, want the 100ms window", got)
	}
}

// Close 的通道释放等待是 disconnectWait（300ms）：网关不回 DISCONNECT_RESPONSE
// 时也必须在这个窗口内返回，不能让进程退出卡在网关的 120 秒回收上。
func TestCloseUsesDisconnectWait(t *testing.T) {
	l := newScriptLink()
	c := tunnelConn(l, 7)
	c.timeout = 5 * time.Second
	before := time.Now()
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := lastDeadline(l).Sub(before); got < 250*time.Millisecond || got > 350*time.Millisecond {
		t.Fatalf("disconnect wait = %v, want disconnectWait (300ms)", got)
	}
}

// 非超时的读错误必须原样返回：把它当成「再试一次」会丢掉真正的
// 链路故障（连接被拒/套接字已关）。
func TestAwaitACKNonTimeoutKeepsCause(t *testing.T) {
	l := newScriptLink()
	l.failReadAt = 1
	c := tunnelConn(l, 7)
	err := c.awaitACK(context.Background(), "read", 0)
	wantKindMore(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "udp read failed") {
		t.Fatalf("err = %v, want the read failure cause", err)
	}
}

// 通道号不对、序号恰好对上的 ACK 不是我们的 ACK：只比序号会让
// 「上一个通道的迟到 ACK」把当前事务提前判成功。
func TestAwaitACKIgnoresForeignChannel(t *testing.T) {
	l := newScriptLink()
	l.push(ackFrame(9, 0, knxcodec.StatusNoError))
	c := tunnelConn(l, 7)
	c.st.maxRetries = 0
	err := c.awaitACK(context.Background(), "read", 0)
	wantKindMore(t, err, driver.ErrTimeout)
	if n := countService(l, knxcodec.SvcTunnellingACK); n != 0 {
		t.Fatalf("the driver acted on a foreign-channel ACK: %d ACK frames", n)
	}
}

// 序号错乱必须可重试：重建隧道之后同一请求就能成功，判成不可重试会让
// 设备永久停在故障列表里。
func TestAckErrorSequenceIsRetryable(t *testing.T) {
	l := newScriptLink()
	c := tunnelConn(l, 7)
	err := c.ackError("write", knxcodec.StatusSequenceNumber)
	wantKindMore(t, err, driver.ErrProtocol)
	if !driver.IsRetryable(err) {
		t.Fatalf("sequence error marked non-retryable: %v", err)
	}
	if !strings.Contains(err.Error(), "resynchronise") {
		t.Fatalf("err = %v", err)
	}
	if c.connected {
		t.Fatal("sequence mismatch must reset the tunnel")
	}
}

// 写操作在断链后必须短路，而不是对剩下的点各等一次超时。
func TestWriteDisconnectedSkipsRest(t *testing.T) {
	l := newScriptLink()
	l.onWrite = func(l *scriptLink, raw []byte) {
		f, _ := knxcodec.ParseFrame(raw)
		switch f.Service {
		case knxcodec.SvcConnectRequest:
			l.push(connectOK(7, knxcodec.HPAI{}, 0x11FA, true))
		case knxcodec.SvcTunnellingRequest:
			req, _ := knxcodec.ParseTunnellingRequest(f.Payload)
			// 网关不认这个通道：驱动必须判断链并停止这一批。
			l.push(ackFrame(7, req.Seq, knxcodec.StatusConnectionID))
		}
	}
	c := openScript(t, l, model.Device{ID: "gw"})
	prime(c, 7)
	res, err := c.Write(context.Background(), []driver.WriteRequest{
		{PointID: "a", Address: ref("a", "1/1/1", "1.001", model.TypeBool).Address,
			DataType: model.TypeBool, Value: model.BoolValue(true)},
		{PointID: "b", Address: ref("b", "1/1/2", "1.001", model.TypeBool).Address,
			DataType: model.TypeBool, Value: model.BoolValue(false)},
	})
	wantKindMore(t, err, driver.ErrDisconnected)
	if len(res) != 2 {
		t.Fatalf("results = %d", len(res))
	}
	if res[1].Err == nil || res[1].Quality != model.QualityCommError {
		t.Fatalf("second result = %+v, want a comm error", res[1])
	}
	if n := countService(l, knxcodec.SvcTunnellingRequest); n != 1 {
		t.Fatalf("tunnelling requests = %d, want only the first point", n)
	}
}

// 读操作在断链后必须停止发请求：继续读只会在已经错位的隧道上叠更多超时。
func TestReadLinkFailureStopsRequests(t *testing.T) {
	l := newScriptLink()
	l.onWrite = func(l *scriptLink, raw []byte) {
		f, _ := knxcodec.ParseFrame(raw)
		switch f.Service {
		case knxcodec.SvcConnectRequest:
			l.push(connectOK(7, knxcodec.HPAI{}, 0x11FA, true))
		case knxcodec.SvcTunnellingRequest:
			req, _ := knxcodec.ParseTunnellingRequest(f.Payload)
			l.push(ackFrame(7, req.Seq, knxcodec.StatusConnectionID))
		}
	}
	c := openScript(t, l, model.Device{ID: "gw"})
	prime(c, 7)
	spans := []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		ref("a", "1/1/1", "1.001", model.TypeBool),
		ref("b", "1/1/2", "1.001", model.TypeBool),
	}}}
	out, err := c.Read(context.Background(), spans)
	wantKindMore(t, err, driver.ErrDisconnected)
	if len(out) != 2 {
		t.Fatalf("samples = %d", len(out))
	}
	if out[1].Err == nil || out[1].Quality != model.QualityCommError {
		t.Fatalf("second sample = %+v", out[1])
	}
	if n := countService(l, knxcodec.SvcTunnellingRequest); n != 1 {
		t.Fatalf("tunnelling requests = %d, want only the first point", n)
	}
}

// ensure 失败后的错误必须保持「拨号」这个操作名：Read 把它折叠成断链后，
// 上层只有靠 op 才能区分「网关不可达」和「隧道被拒」。
func TestReadEnsureFailureKeepsOp(t *testing.T) {
	c := &conn{
		devID: "gw", addr: "no such host:3671", timeout: 100 * time.Millisecond,
		st:   settings{heartbeat: time.Minute, ackTimeout: 100 * time.Millisecond, maxRetries: 0},
		byID: map[string]pointPlan{},
	}
	spans := []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		ref("a", "1/1/1", "1.001", model.TypeBool),
		ref("b", "1/1/2", "1.001", model.TypeBool),
	}}}
	out, err := c.Read(context.Background(), spans)
	wantKindMore(t, err, driver.ErrDisconnected)
	wantOpMore(t, err, "dial")
	if len(out) != 2 {
		t.Fatalf("samples = %d", len(out))
	}
}

// 读超时必须是「这个组地址没人应答」，而不是 TUNNELLING_ACK 超时：
// 现场看到后者会去查网关，看到前者才会去查设备与组地址。
func TestReadTimeoutNamesTheGroupAddress(t *testing.T) {
	srv := newSim(t)
	c := openSim(t, srv, nil)
	s := readOne(t, c, ref("p", "3/7/1", "1.001", model.TypeBool))
	wantKindMore(t, s.Err, driver.ErrTimeout)
	if !strings.Contains(s.Err.Error(), "no GroupValueResponse") {
		t.Fatalf("err = %v", s.Err)
	}
}

// 协议层拒绝的样本质量是 Bad（不是 Good，也不是工程单位的 timeout）：
// 质量码是给运维判断「这个值能不能用」的唯一信号。
func TestProtocolRejectionQualityIsBad(t *testing.T) {
	l := newScriptLink()
	l.onWrite = func(l *scriptLink, raw []byte) {
		f, _ := knxcodec.ParseFrame(raw)
		if f.Service != knxcodec.SvcTunnellingRequest {
			return
		}
		req, _ := knxcodec.ParseTunnellingRequest(f.Payload)
		l.push(ackFrame(7, req.Seq, knxcodec.StatusTunnellingLayer))
	}
	c := openScript(t, l, model.Device{ID: "gw"})
	prime(c, 7)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "a", Address: ref("a", "1/1/1", "1.001", model.TypeBool).Address,
		DataType: model.TypeBool, Value: model.BoolValue(true),
	}})
	wantKindMore(t, err, driver.ErrProtocol)
	if res[0].Quality != model.QualityBad {
		t.Fatalf("quality = %v, want bad", res[0].Quality)
	}
}

// 隧道报文之外的帧（别的服务、迟到 ACK）不能在 awaitValue 里被当成
// 「总线报文」消费掉；inbox 只收 tunnelling request。
func TestAwaitValueSkipsInboxGarbage(t *testing.T) {
	l := newScriptLink()
	c := tunnelConn(l, 7)
	c.inbox = []knxcodec.LData{{MsgCode: knxcodec.MsgLDataReq}}
	l.push(tunnReqFrame(7, 0, ldataInd(t, 0x11FA, 1, true, knxcodec.APCIGroupValueResponse, nil, true)))
	got := false
	err := c.awaitValue(context.Background(), "read", time.Second, func(m knxcodec.LData) (bool, error) {
		if m.MsgCode == knxcodec.MsgLDataInd {
			got = true
		}
		return got, nil
	})
	if err != nil {
		t.Fatalf("awaitValue: %v", err)
	}
	if !got {
		t.Fatal("the bus response was not consumed")
	}
	if len(c.inbox) == 0 || c.inbox[0].MsgCode != knxcodec.MsgLDataReq {
		t.Fatalf("inbox = %+v, want the non-matching frame kept ahead of the response", c.inbox)
	}
}

// inbox 里排在后面的帧在 wait 报错时不能被丢掉：它们属于总线上的其它
// 报文，丢掉会让「同一轮里先到的响应」被下一次读当成不存在。
func TestAwaitValueKeepsEarlierInboxOnWaitError(t *testing.T) {
	l := newScriptLink()
	c := tunnelConn(l, 7)
	c.inbox = []knxcodec.LData{{MsgCode: knxcodec.MsgLDataInd, Dest: 1}, {MsgCode: knxcodec.MsgLDataInd, Dest: 2}}
	bad := errors.New("decode failed")
	err := c.awaitValue(context.Background(), "read", time.Second, func(m knxcodec.LData) (bool, error) {
		if m.Dest == 2 {
			return true, bad
		}
		return false, nil
	})
	if !errors.Is(err, bad) {
		t.Fatalf("err = %v, want the wait error", err)
	}
	if len(c.inbox) != 1 || c.inbox[0].Dest != 1 {
		t.Fatalf("inbox = %+v, want the earlier frame preserved", c.inbox)
	}
}
