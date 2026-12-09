package mewtocol

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	mew "uic/internal/codec/mewtocol"
	"uic/internal/driver"
	"uic/internal/model"
	sim "uic/internal/sim/mewtocol"
	"uic/internal/transport"
)

// 本文件补 driver_test.go 没有覆盖到的部分：Meta/Open/Close、真 TCP 与串口
// 回环下的全部命令、T/C 按点读、索引区宽度、写路径全分支，以及 exchange
// 的每一个异常出口。所有断言都落在「线上到底发了什么」这一层：假链路会
// 记录每一帧，避免「发出去再读失败」也得到同样的错误码而让断言假通过。

func mustArea(t *testing.T, name string) mew.Area {
	t.Helper()
	a, ok := mew.Lookup(name)
	if !ok {
		t.Fatalf("区名 %q 未收录", name)
	}
	return a
}

// mewLink 是一条可编程的假链路：记录写出的帧，并按 resp 现场生成应答。
//
// resp 为 nil 表示「不发应答」（读会等到 timeoutErr），用于验证超时归因，
// 而不是验证解析。writeErr/readErr 用来单独注入链路级失败。
type mewLink struct {
	mu       sync.Mutex
	writes   [][]byte
	reply    []byte
	pos      int
	resp     func(req []byte) ([]byte, error)
	writeErr error
	readErr  error
	deadline time.Time
	closes   int
	closeErr error
}

func (l *mewLink) Write(p []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.writes = append(l.writes, append([]byte(nil), p...))
	if l.writeErr != nil {
		return l.writeErr
	}
	if l.resp == nil {
		return nil
	}
	out, err := l.resp(append([]byte(nil), p...))
	if err != nil {
		return err
	}
	l.reply, l.pos = out, 0
	return nil
}

func (l *mewLink) ReadFull(n int) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.readErr != nil {
		return nil, l.readErr
	}
	if l.reply == nil {
		return nil, timeoutErr{}
	}
	if l.pos+n > len(l.reply) {
		return nil, io.ErrUnexpectedEOF
	}
	out := l.reply[l.pos : l.pos+n]
	l.pos += n
	return out, nil
}

func (l *mewLink) SetDeadline(t time.Time) error {
	l.mu.Lock()
	l.deadline = t
	l.mu.Unlock()
	return nil
}
func (l *mewLink) Drain() error { return nil }
func (l *mewLink) Lock()        {}
func (l *mewLink) Unlock()      {}

func (l *mewLink) Close() error {
	l.mu.Lock()
	l.closes++
	err := l.closeErr
	l.mu.Unlock()
	return err
}

func (l *mewLink) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.writes)
}

func (l *mewLink) deadlineSet() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.deadline
}

func testConn(l *mewLink) *conn {
	return &conn{link: l, station: mew.Station(1), devID: "plc1", timeout: time.Second}
}

// echoReply 只回显命令码前两位，正文为空：适合写命令（WCS/WD/WCC/WS/WK）。
func echoReply(req []byte) ([]byte, error) {
	return mew.AppendBCC([]byte("%01$" + mew.EchoCode(string(req[4:6])))), nil
}

// dataReply 回显命令并带一段正文。
func dataReply(cmd, data string) func([]byte) ([]byte, error) {
	return func([]byte) ([]byte, error) {
		return mew.BuildResponse(mew.Station(1), cmd, data)
	}
}

func startSim(t *testing.T) *sim.Server {
	t.Helper()
	srv, err := sim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func openTCP(t *testing.T, srv *sim.Server, labels map[string]string, unitID int) driver.Conn {
	t.Helper()
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "mewtocol",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()},
			Timeout:   model.Duration(2 * time.Second)},
		Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true, UnitID: unitID, Labels: labels},
	})
	if err != nil {
		t.Fatalf("open tcp: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func wantKind(t *testing.T, err error, kind driver.ErrorKind) {
	t.Helper()
	if err == nil {
		t.Fatalf("want %v, got nil", kind)
	}
	if got := driver.KindOf(err); got != kind {
		t.Fatalf("kind = %v, want %v (err=%v)", got, kind, err)
	}
}

// ---------------------------------------------------------------------------
// Meta / 构造 / Open
// ---------------------------------------------------------------------------

func TestMetaMewtocol(t *testing.T) {
	m := New().Meta()
	if m.ID != "mewtocol" || m.Version != "0.1.0" || m.SDKVersion != driver.SDKVersion {
		t.Fatalf("meta identity = %+v", m)
	}
	if len(m.Roles) != 1 || m.Roles[0] != driver.RoleMaster {
		t.Fatalf("roles = %v, want master only", m.Roles)
	}
	if strings.Join(m.Transports, ",") != "serial,tcp" {
		t.Fatalf("transports = %v", m.Transports)
	}
	if len(m.AddressKinds) != 1 || m.AddressKinds[0] != model.AddressRegister {
		t.Fatalf("address kinds = %v", m.AddressKinds)
	}
	caps := m.Capabilities
	if caps.Read != driver.CapSupported || caps.Write != driver.CapSupported ||
		caps.MultiRead != driver.CapSupported || caps.BitAccess != driver.CapSupported {
		t.Fatalf("read/write/multiread/bit must be supported: %+v", caps)
	}
	if caps.Subscribe != driver.CapUnsupported || caps.Browse != driver.CapUnsupported ||
		caps.Discovery != driver.CapUnsupported || caps.StructTypes != driver.CapUnsupported {
		t.Fatalf("subscribe/browse/discovery/struct must be unsupported: %+v", caps)
	}

	// 出厂串口参数写错会「能发不能收」，且从日志完全看不出：必须能在 Meta
	// 里看到 9600-8-O-1（与 HostLink 的 9600-7-E-2 相反）。
	byName := map[string]driver.ConfigField{}
	for _, f := range m.ConfigFields {
		byName[f.Name] = f
	}
	for name, want := range map[string]any{
		"transport.baud":     9600,
		"transport.parity":   "odd",
		"transport.dataBits": 8,
		"transport.stopBits": 1,
		"unitId":             1,
	} {
		f, ok := byName[name]
		if !ok {
			t.Fatalf("config field %q missing", name)
		}
		if f.Default != want {
			t.Fatalf("%s default = %v, want %v", name, f.Default, want)
		}
	}
}

func TestConstructors(t *testing.T) {
	if New() == nil {
		t.Fatal("New returned nil")
	}
	op := func(transport.SerialConfig) (transport.Stream, error) { return nil, nil }
	d := NewWithSerial(op)
	if d == nil || d.serial == nil {
		t.Fatal("NewWithSerial did not keep the injected opener")
	}
}

func TestStationOf(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   int
		want mew.Station
	}{
		{"default 0 -> 1", 0, mew.Station(1)},
		{"explicit 1", 1, mew.Station(1)},
		{"max 99", 99, mew.Station(99)},
		{"broadcast", 255, mew.Broadcast},
	} {
		st, err := stationOf(model.Device{UnitID: tc.id})
		if err != nil || st != tc.want {
			t.Fatalf("%s: station = %v, err = %v, want %v", tc.name, st, err, tc.want)
		}
	}
	_, err := stationOf(model.Device{ID: "d", UnitID: 100})
	wantKind(t, err, driver.ErrUnsupported)
	if !strings.Contains(err.Error(), "1..99") {
		t.Fatalf("错误应点明合法范围: %v", err)
	}
}

func TestParseOptionsEdges(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want time.Duration
	}{
		{"zero gap", "gap=0", 0},
		{"upper bound", "gap=1s", time.Second},
		{"case and spaces", "  GAP = 20ms , ,", 20 * time.Millisecond},
		{"empty raw", "", defaultGap},
	} {
		opt, err := parseOptions(model.Device{Labels: map[string]string{"options": tc.raw}})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if opt.Gap != tc.want {
			t.Fatalf("%s: gap = %v, want %v", tc.name, opt.Gap, tc.want)
		}
	}
	for _, tc := range []struct{ name, raw string }{
		{"no equals sign", "gap"},
		{"empty value", "gap="},
		{"negative", "gap=-1ms"},
		{"over one second", "gap=1500ms"},
		{"not a duration", "gap=fast"},
	} {
		_, err := parseOptions(model.Device{ID: "d", Labels: map[string]string{"options": tc.raw}})
		wantKind(t, err, driver.ErrUnsupported)
		if tc.name == "no equals sign" && !strings.Contains(err.Error(), "需要 =时长") {
			t.Fatalf("缺值必须报「需要 =时长」而不是当成解析失败: %v", err)
		}
	}
}

func TestOpenTCPReadWrite(t *testing.T) {
	srv := startSim(t)
	srv.SetWord("dt", 0, 0x1234)
	srv.SetWord("dt", 1, 0x5678)
	srv.SetWord("ix", 0, 7)
	c := openTCP(t, srv, nil, 1)

	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	samples, err := c.Read(context.Background(), []driver.ReadSpan{
		{ID: "dt", Points: []driver.PointRef{
			{ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "dt", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
			{ID: "d1", Address: model.Address{Kind: model.AddressRegister, Area: "dt", Offset: 1, Bit: -1}, DataType: model.TypeUint16},
		}},
		{ID: "ix", Points: []driver.PointRef{
			{ID: "ix", Address: model.Address{Kind: model.AddressRegister, Area: "ix", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
		}},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(samples) != 3 {
		t.Fatalf("samples = %d, want 3", len(samples))
	}
	for i, want := range []float64{0x1234, 0x5678, 7} {
		if samples[i].Err != nil || samples[i].Value.Num != want {
			t.Fatalf("sample %d = %+v, want %v", i, samples[i], want)
		}
	}

	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "d5",
		Address:  model.Address{Kind: model.AddressRegister, Area: "dt", Offset: 5, Bit: -1},
		DataType: model.TypeUint16,
		Value:    model.NumValue(model.TypeUint16, 0xABCD),
	}})
	if err != nil || len(res) != 1 || !res[0].OK {
		t.Fatalf("write = %+v / %v", res, err)
	}
	if got := srv.Word("dt", 5); got != 0xABCD {
		t.Fatalf("dt5 = %04X, want ABCD", got)
	}
}

func TestOpenSerialLoopback(t *testing.T) {
	up, down := net.Pipe()
	t.Cleanup(func() { _ = up.Close(); _ = down.Close() })

	words := map[int]uint16{0: 0x4321, 1: 0x8765}
	go servePipe(pipeStream{c: up}, words)

	opens := 0
	d := NewWithSerial(func(transport.SerialConfig) (transport.Stream, error) {
		opens++
		return pipeStream{c: down}, nil
	})
	port := "/dev/fake-mewtocol-" + strings.ReplaceAll(t.Name(), "/", "-")
	c, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "mewtocol",
			Transport: model.Transport{Kind: "serial", Port: port, Baud: 9600,
				DataBits: 8, Parity: "odd", StopBits: 1},
			Timeout: model.Duration(2 * time.Second)},
		Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true, UnitID: 1},
	})
	if err != nil {
		t.Fatalf("open serial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if opens != 1 {
		t.Fatalf("opener 调用 %d 次，want 1", opens)
	}
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe over serial: %v", err)
	}
	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "dt", Offset: 0, Bit: -1},
		DataType: model.TypeUint16,
	}}}})
	if err != nil || len(got) != 1 || got[0].Err != nil || got[0].Value.Num != 0x4321 {
		t.Fatalf("serial read = %+v %v", got, err)
	}
}

func TestOpenRejectsBadConfig(t *testing.T) {
	base := driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "mewtocol",
			Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"},
			Timeout:   model.Duration(200 * time.Millisecond)},
		Device: model.Device{ID: "plc1", ChannelID: "ch", UnitID: 1},
	}
	cases := []struct {
		name string
		mut  func(*driver.OpenConfig)
		want driver.ErrorKind
	}{
		{"unit out of range", func(c *driver.OpenConfig) { c.Device.UnitID = 100 }, driver.ErrUnsupported},
		{"bad options", func(c *driver.OpenConfig) {
			c.Device.Labels = map[string]string{"options": "junk=1"}
		}, driver.ErrUnsupported},
		{"udp transport", func(c *driver.OpenConfig) {
			c.Channel.Transport = model.Transport{Kind: "udp", Address: "127.0.0.1:9"}
		}, driver.ErrUnsupported},
		{"empty tcp address", func(c *driver.OpenConfig) {
			c.Channel.Transport = model.Transport{Kind: "tcp"}
		}, driver.ErrUnsupported},
		{"invalid serial params", func(c *driver.OpenConfig) {
			c.Channel.Transport = model.Transport{Kind: "serial", Port: "", Baud: 9600}
		}, driver.ErrUnsupported},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mut(&cfg)
			_, err := New().Open(context.Background(), cfg)
			wantKind(t, err, tc.want)
			if driver.CountsTowardBreaker(err) {
				t.Fatalf("配置问题不应计入熔断: %v", err)
			}
		})
	}
}

func TestOpenSerialOpenerFailure(t *testing.T) {
	sentinel := errors.New("serial sentinel")
	d := NewWithSerial(func(transport.SerialConfig) (transport.Stream, error) {
		return nil, sentinel
	})
	port := "/dev/fake-mewtocol-" + strings.ReplaceAll(t.Name(), "/", "-")
	_, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "mewtocol",
			Transport: model.Transport{Kind: "serial", Port: port, Baud: 9600,
				DataBits: 8, Parity: "odd", StopBits: 1}},
		Device: model.Device{ID: "plc1", ChannelID: "ch"},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("应回传 opener 的错误: %v", err)
	}
	wantKind(t, err, driver.ErrDisconnected)
	if !driver.IsRetryable(err) {
		t.Fatalf("串口打开失败应可重试: %v", err)
	}
}

// TestOpenPropagatesDeviceTimeout 设备超时必须成为连接的事务超时。丢了它
// 会让每一帧都退化成 3s 兜底——多设备轮询时表现为「一轮采集慢十倍」，
// 而日志里看不到任何配置错误的痕迹。
func TestOpenPropagatesDeviceTimeout(t *testing.T) {
	srv := startSim(t)
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "mewtocol",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()},
			Timeout:   model.Duration(time.Second)},
		Device: model.Device{ID: "plc1", ChannelID: "ch", Enabled: true, UnitID: 1,
			Timeout: model.Duration(4 * time.Second)},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	cn, ok := c.(*conn)
	if !ok {
		t.Fatalf("conn type = %T", c)
	}
	if cn.timeout != 4*time.Second {
		t.Fatalf("conn.timeout = %v, want 4s（来自 device.timeout，不是 channel.timeout）", cn.timeout)
	}
	if cn.deadline() != 4*time.Second {
		t.Fatalf("deadline() = %v, want 4s", cn.deadline())
	}
}

func TestOpenDialFailure(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "mewtocol",
			Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"},
			Timeout:   model.Duration(300 * time.Millisecond)},
		Device: model.Device{ID: "plc1", ChannelID: "ch"},
	})
	wantKind(t, err, driver.ErrDisconnected)
	if !driver.IsRetryable(err) {
		t.Fatalf("拨号失败应可重试: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 串口回环用的最小从站（sim 没有 ServeStream，这里只用 codec 组帧）
// ---------------------------------------------------------------------------

type pipeStream struct{ c net.Conn }

func (p pipeStream) Write(b []byte) error { _, err := p.c.Write(b); return err }
func (p pipeStream) ReadFull(n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := io.ReadFull(p.c, b)
	return b, err
}
func (p pipeStream) Close() error                  { return p.c.Close() }
func (p pipeStream) SetDeadline(t time.Time) error { return p.c.SetDeadline(t) }

// servePipe 是回环测试里的极简从站：只实现 RD（读字区），其余命令回空成功。
// 它不复制 sim 的行为，只复现「分帧 + 请求解析 + 应答组帧」这一段。
func servePipe(st transport.Stream, words map[int]uint16) {
	rd := mew.NewReader(st)
	for {
		raw, err := rd.Next()
		if err != nil {
			return
		}
		req, err := mew.ParseRequest(raw)
		if err != nil {
			continue
		}
		var (
			out []byte
			e   error
		)
		if req.Cmd == mew.CmdReadData {
			var sb strings.Builder
			for a := req.Start; a <= req.End; a++ {
				v := words[a]
				sb.WriteString(fmt.Sprintf("%02X%02X", byte(v), byte(v>>8)))
			}
			out, e = mew.BuildResponse(req.Station, req.Cmd, sb.String())
		} else {
			out, e = mew.BuildResponse(req.Station, req.Cmd, "")
		}
		if e != nil || st.Write(out) != nil {
			return
		}
	}
}

// ---------------------------------------------------------------------------
// Probe
// ---------------------------------------------------------------------------

func TestProbeOnClosedConn(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	c.closed = true
	err := c.Probe(context.Background())
	wantKind(t, err, driver.ErrDisconnected)
	if l.count() != 0 {
		t.Fatalf("关闭后 Probe 仍发了 %d 帧", l.count())
	}
}

func TestProbeExchangeFailure(t *testing.T) {
	l := &mewLink{} // 不发应答
	c := testConn(l)
	err := c.Probe(context.Background())
	wantKind(t, err, driver.ErrTimeout)
	if l.count() != 1 {
		t.Fatalf("探测应只发一帧，got %d", l.count())
	}
}

// ---------------------------------------------------------------------------
// Read 骨架
// ---------------------------------------------------------------------------

func TestReadEmptySpansReturnsNil(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	samples, err := c.Read(context.Background(), nil)
	if err != nil || len(samples) != 0 {
		t.Fatalf("empty spans = %+v / %v", samples, err)
	}
	if l.count() != 0 {
		t.Fatalf("空 spans 不应触网，发了 %d 帧", l.count())
	}
}

func TestReadOnClosedConn(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	c.closed = true
	_, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "d0", Address: model.Address{Area: "dt", Offset: 0, Bit: -1}, DataType: model.TypeUint16,
	}}}})
	wantKind(t, err, driver.ErrDisconnected)
	if l.count() != 0 {
		t.Fatalf("关闭后 Read 仍发了 %d 帧", l.count())
	}
}

func TestReadCanceledContextMarksRemaining(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	spans := []driver.ReadSpan{
		{ID: "a", Points: []driver.PointRef{{ID: "a1", Address: model.Address{Area: "dt", Offset: 0, Bit: -1}, DataType: model.TypeUint16}}},
		{ID: "b", Points: []driver.PointRef{{ID: "b1", Address: model.Address{Area: "dt", Offset: 1, Bit: -1}, DataType: model.TypeUint16}}},
	}
	samples, err := c.Read(ctx, spans)
	wantKind(t, err, driver.ErrTimeout)
	if len(samples) != 2 {
		t.Fatalf("samples = %d, want 2（取消后剩余点位必须显式标坏）", len(samples))
	}
	for _, s := range samples {
		if s.Err == nil || s.Quality != model.QualityTimeout {
			t.Fatalf("%s: %+v", s.PointID, s)
		}
	}
	if l.count() != 0 {
		t.Fatalf("取消后不应触网，发了 %d 帧", l.count())
	}
}

// TestReadLinkFailureSkipsRemainingSpans 链路级失败必须短路**后续 span**：
// 一条线上一直没应答时，把剩下的 span 逐个等完只会把一轮采集拖成 N 倍
// 超时，结果必然还是全坏。这里用「永不应答」的链路，断言总线上只出现
// 一次请求（第一个 span 的第一帧），而三个 span 的点位全部显式标坏。
func TestReadLinkFailureSkipsRemainingSpans(t *testing.T) {
	l := &mewLink{} // 不发应答：每次读都是链路级超时
	c := testConn(l)
	spans := make([]driver.ReadSpan, 0, 3)
	for i := 0; i < 3; i++ {
		spans = append(spans, driver.ReadSpan{ID: fmt.Sprintf("s%d", i), Points: []driver.PointRef{{
			ID:       fmt.Sprintf("p%d", i),
			Address:  model.Address{Area: "dt", Offset: i, Bit: -1},
			DataType: model.TypeUint16,
		}}})
	}
	samples, err := c.Read(context.Background(), spans)
	wantKind(t, err, driver.ErrTimeout)
	if l.count() != 1 {
		t.Fatalf("frames = %d, want 1（链路级失败后不应再为后续 span 发帧）", l.count())
	}
	if len(samples) != 3 {
		t.Fatalf("samples = %d, want 3（未发送的点位也必须显式标坏）", len(samples))
	}
	for _, s := range samples {
		if s.Err == nil || s.Quality != model.QualityTimeout {
			t.Fatalf("%s: %+v", s.PointID, s)
		}
	}
}

func TestReadSpanEmpty(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "empty"}})
	if err != nil || len(samples) != 0 {
		t.Fatalf("空 span = %+v / %v", samples, err)
	}
	if l.count() != 0 {
		t.Fatalf("空 span 不应触网，发了 %d 帧", l.count())
	}
}

func TestReadBadAreaAndMixedSpan(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	cases := []struct {
		name string
		span driver.ReadSpan
		want driver.ErrorKind
		bad  string
	}{
		{
			name: "first point unknown area",
			span: driver.ReadSpan{Points: []driver.PointRef{
				{ID: "bad", Address: model.Address{Area: "nope", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
			}},
			want: driver.ErrAddress,
			bad:  "bad",
		},
		{
			name: "later point unknown area",
			span: driver.ReadSpan{Points: []driver.PointRef{
				{ID: "ok", Address: model.Address{Area: "dt", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
				{ID: "bad", Address: model.Address{Area: "nope", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
			}},
			want: driver.ErrAddress,
			bad:  "bad",
		},
		{
			name: "mixed areas",
			span: driver.ReadSpan{Points: []driver.PointRef{
				{ID: "a", Address: model.Address{Area: "dt", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
				{ID: "b", Address: model.Address{Area: "ld", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
			}},
			want: driver.ErrInternal,
			bad:  "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			samples, err := c.Read(context.Background(), []driver.ReadSpan{tc.span})
			wantKind(t, err, tc.want)
			if len(samples) != len(tc.span.Points) {
				t.Fatalf("samples = %d, want %d（失败点位不能从结果里消失）", len(samples), len(tc.span.Points))
			}
			for _, s := range samples {
				if s.Err == nil {
					t.Fatalf("%s 缺错误", s.PointID)
				}
			}
		})
	}
	if l.count() != 0 {
		t.Fatalf("区名错误必须在发帧前拦下，发了 %d 帧", l.count())
	}
}

func TestReadNegativeWordAddress(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	_, err := c.Read(context.Background(), []driver.ReadSpan{{Points: []driver.PointRef{{
		ID: "neg", Address: model.Address{Area: "dt", Offset: -1, Bit: -1}, DataType: model.TypeUint16,
	}}}})
	wantKind(t, err, driver.ErrAddress)
	if !strings.Contains(err.Error(), "negative") {
		t.Fatalf("错误应点明负地址（不能落到组帧阶段）：%v", err)
	}
	if l.count() != 0 {
		t.Fatalf("负地址不应触网，发了 %d 帧", l.count())
	}
}

// ---------------------------------------------------------------------------
// readWords / decodePoint
// ---------------------------------------------------------------------------

func TestReadWordsBuildErrors(t *testing.T) {
	c := testConn(&mewLink{resp: echoReply})
	cases := []struct {
		name       string
		area       mew.Area
		start, end int
	}{
		{"word address negative", mustArea(t, "dt"), -1, 0},
		{"contact address negative", mustArea(t, "y"), -1, 0},
		{"timer address negative", mustArea(t, "sv"), -1, 0},
	}
	for _, tc := range cases {
		_, err := c.readWords(context.Background(), tc.area, tc.start, tc.end, "read")
		wantKind(t, err, driver.ErrAddress)
	}
}

func TestReadWordsUnsupportedArea(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	_, err := c.readWords(context.Background(), mew.Area{Kind: mew.Kind(99), Key: "zz"}, 0, 1, "read")
	wantKind(t, err, driver.ErrUnsupported)
	if l.count() != 0 {
		t.Fatalf("不可读区不应触网，发了 %d 帧", l.count())
	}
}

func TestReadWordsWordCountMismatch(t *testing.T) {
	l := &mewLink{resp: dataReply("RD", "6300")} // 只回 1 字
	c := testConn(l)
	_, err := c.readWords(context.Background(), mustArea(t, "dt"), 0, 1, "read")
	wantKind(t, err, driver.ErrProtocol)
	if !driver.IsRetryable(err) {
		t.Fatalf("字数不符可能只是线路噪声，应可重试: %v", err)
	}
	if !strings.Contains(err.Error(), "1") || !strings.Contains(err.Error(), "2") {
		t.Fatalf("错误应点明收到/请求的字数: %v", err)
	}
}

func TestReadWordsDecodeError(t *testing.T) {
	l := &mewLink{resp: dataReply("RD", "ZZZZ")} // 字数对，十六进制非法
	c := testConn(l)
	_, err := c.readWords(context.Background(), mustArea(t, "dt"), 0, 0, "read")
	wantKind(t, err, driver.ErrProtocol)
	if !driver.IsRetryable(err) {
		t.Fatalf("坏数据应可重试: %v", err)
	}
}

func TestReadPartialFrameFailureContinues(t *testing.T) {
	words := map[int]uint16{}
	points := make([]driver.PointRef, 0, 30)
	for i := 0; i < 30; i++ {
		words[i] = uint16(0x100 + i)
		points = append(points, driver.PointRef{
			ID:       fmt.Sprintf("d%d", i),
			Address:  model.Address{Kind: model.AddressRegister, Area: "dt", Offset: i, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
		})
	}
	frames := 0
	l := &mewLink{resp: func(req []byte) ([]byte, error) {
		frames++
		r, err := mew.ParseRequest(req)
		if err != nil {
			return nil, err
		}
		if r.Start == 0 {
			// 第一帧只回 1 字：协议错（可重试）但不是链路级失败，
			// 因此后面那帧必须继续发。
			return mew.BuildResponse(r.Station, r.Cmd, "6300")
		}
		var sb strings.Builder
		for a := r.Start; a <= r.End; a++ {
			v := words[a]
			sb.WriteString(fmt.Sprintf("%02X%02X", byte(v), byte(v>>8)))
		}
		return mew.BuildResponse(r.Station, r.Cmd, sb.String())
	}}
	c := testConn(l)

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: points}})
	if err != nil {
		t.Fatalf("有成功点时 Read 不该返回错误: %v", err)
	}
	if l.count() != 2 {
		t.Fatalf("frames = %d, want 2（协议错不能短路后续帧）", l.count())
	}
	if len(samples) != 30 {
		t.Fatalf("samples = %d, want 30", len(samples))
	}
	for i, s := range samples {
		if i < 24 {
			if s.Err == nil || s.Quality != model.QualityBad {
				t.Fatalf("d%d 应带协议错（plain ErrProtocol → bad）: %+v", i, s)
			}
			continue
		}
		if s.Err != nil || s.Value.Num != float64(0x100+i) {
			t.Fatalf("d%d = %+v, want %v", i, s, 0x100+i)
		}
	}
}

// TestReadBadPointDoesNotHideOthers 一个点位解码失败只标坏它自己：同 span
// 里其它点位仍要上报好值，Read 也不能因此返回错误（goodSamples>0）。
func TestReadBadPointDoesNotHideOthers(t *testing.T) {
	l := &mewLink{resp: dataReply("RD", "0800")} // 0x0008：第 3 位为 1
	c := testConn(l)
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "good", Address: model.Address{Area: "dt", Offset: 0, Bit: 3}, DataType: model.TypeBool},
		{ID: "bad", Address: model.Address{Area: "dt", Offset: 0, Bit: -1}, DataType: model.TypeBool},
	}}})
	if err != nil {
		t.Fatalf("有成功点时 Read 不该返回错误: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range samples {
		byID[s.PointID] = s
	}
	if s := byID["good"]; s.Err != nil || !s.Value.Bool {
		t.Fatalf("good = %+v", s)
	}
	if s := byID["bad"]; s.Err == nil || driver.KindOf(s.Err) != driver.ErrAddress {
		t.Fatalf("bad = %+v", s)
	}
	if l.count() != 1 {
		t.Fatalf("frames = %d, want 1", l.count())
	}
}

// TestReadKeepsFirstPointError 全员失败时要返回**第一个**点位的错误：把
// 最后一个错误返上去会让排障从「点位配错了」变成「协议坏帧」，两者处置
// 完全不同（改点表 vs 查线路）。
func TestReadKeepsFirstPointError(t *testing.T) {
	l := &mewLink{resp: dataReply("RD", "FFFFFFFF")} // 2 字：第二个是非法 BCD
	c := testConn(l)
	_, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "first", Address: model.Address{Area: "dt", Offset: 0, Bit: -1}, DataType: model.TypeBool},
		{ID: "second", Address: model.Address{Area: "dt", Offset: 1, Bit: -1}, DataType: model.TypeBCD16},
	}}})
	wantKind(t, err, driver.ErrAddress)
}

func TestDecodePoint(t *testing.T) {
	area := mustArea(t, "dt")
	word := func(id string, bit int, t model.DataType) driver.PointRef {
		return driver.PointRef{ID: id, Address: model.Address{Area: "dt", Offset: 0, Bit: bit}, DataType: t}
	}

	// 窗口越界：spanWordRange 与读取范围不一致，属内部错误，不能静默返回 0。
	_, err := decodePoint(area, word("w", -1, model.TypeUint16), -2, make([]byte, 4))
	wantKind(t, err, driver.ErrInternal)
	_, err = decodePoint(area, word("w", -1, model.TypeUint16), 3, make([]byte, 4))
	wantKind(t, err, driver.ErrInternal)

	// bool 必须有 0..15 的位号。
	_, err = decodePoint(area, word("b", -1, model.TypeBool), 0, []byte{0x00, 0x01})
	wantKind(t, err, driver.ErrAddress)
	_, err = decodePoint(area, word("b", 16, model.TypeBool), 0, []byte{0x00, 0x01})
	wantKind(t, err, driver.ErrAddress)

	// 位提取：0x0008 的第 3 位为 1，第 2 位为 0。
	if s, err := decodePoint(area, word("b3", 3, model.TypeBool), 0, []byte{0x00, 0x08}); err != nil || !s.Value.Bool {
		t.Fatalf("bit3 = %+v / %v, want true", s, err)
	}
	if s, err := decodePoint(area, word("b2", 2, model.TypeBool), 0, []byte{0x00, 0x08}); err != nil || s.Value.Bool {
		t.Fatalf("bit2 = %+v / %v, want false", s, err)
	}

	// BCD 非法数字：value.Decode 报错 → 协议错（逐点坏，不拖垮整轮）。
	_, err = decodePoint(area, word("bcd", -1, model.TypeBCD16), 0, []byte{0xFF, 0xFF})
	wantKind(t, err, driver.ErrProtocol)
}

// ---------------------------------------------------------------------------
// T/C 按点读
// ---------------------------------------------------------------------------

func TestReadTimerContactsLoopback(t *testing.T) {
	srv := startSim(t)
	values := map[int]bool{0: true, 1: false, 2: true, 3: false, 5: true, 9: true}
	for n, v := range values {
		srv.SetBit("t", n, v)
	}
	c := openTCP(t, srv, nil, 1)

	// 单点：走 RCS。
	one, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "one", Points: []driver.PointRef{{
		ID: "t0", Address: model.Address{Area: "t", Offset: 0, Bit: 0}, DataType: model.TypeBool,
	}}}})
	if err != nil || len(one) != 1 || one[0].Err != nil || !one[0].Value.Bool {
		t.Fatalf("t0 = %+v / %v", one, err)
	}

	// 多点：走 RCP；中间夹一个带位号的坏点，不能让它把邻点的值挤位。
	multi, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "multi", Points: []driver.PointRef{
		{ID: "t0", Address: model.Address{Area: "t", Offset: 0, Bit: 0}, DataType: model.TypeBool},
		{ID: "bad", Address: model.Address{Area: "t", Offset: 1, Bit: 3}, DataType: model.TypeBool},
		{ID: "t2", Address: model.Address{Area: "t", Offset: 2, Bit: 0}, DataType: model.TypeBool},
	}}})
	if err != nil {
		t.Fatalf("multi read: %v", err)
	}
	if len(multi) != 3 {
		t.Fatalf("samples = %d, want 3", len(multi))
	}
	byID := map[string]driver.RawSample{}
	for _, s := range multi {
		byID[s.PointID] = s
	}
	if s := byID["t0"]; s.Err != nil || !s.Value.Bool {
		t.Fatalf("t0 = %+v", s)
	}
	if s := byID["bad"]; s.Err == nil || driver.KindOf(s.Err) != driver.ErrAddress {
		t.Fatalf("带位号的 T 点应报地址错: %+v", s)
	}
	// t2 必须拿到自己的值：坏点被跳过却仍在结果里，不能让它把邻点的值挤位。
	if s := byID["t2"]; s.Err != nil || !s.Value.Bool {
		t.Fatalf("t2 = %+v", s)
	}
}

func TestReadTimerContactsSplitsAtEight(t *testing.T) {
	srv := startSim(t)
	points := make([]driver.PointRef, 0, 10)
	for i := 0; i < 10; i++ {
		srv.SetBit("c", i, i%2 == 0)
		points = append(points, driver.PointRef{
			ID: fmt.Sprintf("c%d", i), Address: model.Address{Area: "c", Offset: i, Bit: 0}, DataType: model.TypeBool,
		})
	}
	c := openTCP(t, srv, nil, 1)
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: points}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(samples) != 10 {
		t.Fatalf("samples = %d, want 10", len(samples))
	}
	for i, s := range samples {
		if s.Err != nil || s.Value.Bool != (i%2 == 0) {
			t.Fatalf("%s = %+v, want %v", s.PointID, s, i%2 == 0)
		}
	}
}

func TestReadTimerContactsErrors(t *testing.T) {
	point := func(id string, off, bit int) driver.PointRef {
		return driver.PointRef{ID: id, Address: model.Address{Area: "t", Offset: off, Bit: bit}, DataType: model.TypeBool}
	}
	cases := []struct {
		name   string
		link   *mewLink
		points []driver.PointRef
		want   driver.ErrorKind
		msg    string
	}{
		{
			name:   "negative contact address",
			link:   &mewLink{resp: echoReply},
			points: []driver.PointRef{point("neg", -1, 0)},
			want:   driver.ErrAddress,
		},
		{
			name:   "exchange failure",
			link:   &mewLink{},
			points: []driver.PointRef{point("t0", 0, 0)},
			want:   driver.ErrTimeout,
		},
		{
			name:   "bad contact data",
			link:   &mewLink{resp: dataReply("RC", "2")},
			points: []driver.PointRef{point("t0", 0, 0), point("t1", 1, 0)},
			want:   driver.ErrProtocol,
			msg:    "contact data",
		},
		{
			name:   "too few contact values",
			link:   &mewLink{resp: dataReply("RC", "1")},
			points: []driver.PointRef{point("t0", 0, 0), point("t1", 1, 0)},
			want:   driver.ErrProtocol,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := testConn(tc.link)
			samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: tc.points}})
			wantKind(t, err, tc.want)
			if tc.msg != "" && !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("错误应来自应答解码（%q），而不是后续长度检查：%v", tc.msg, err)
			}
			if len(samples) != len(tc.points) {
				t.Fatalf("samples = %d, want %d", len(samples), len(tc.points))
			}
			for _, s := range samples {
				if s.Err == nil {
					t.Fatalf("%s 缺错误", s.PointID)
				}
			}
		})
	}

	// 整组都是坏点（全部带位号）时，不应为「空 contacts」发一帧。
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		point("b1", 0, 1), point("b2", 1, 2),
	}}})
	// 全员失败时 Read 必须把第一个点位错误上抛（goodSamples==0），
	// 否则采集层会把「点表全错」当成设备安静。
	wantKind(t, err, driver.ErrAddress)
	if !strings.Contains(err.Error(), "not bit-addressed") {
		t.Fatalf("错误应来自点位校验，而不是空 contacts 的组帧失败: %v", err)
	}
	if len(samples) != 2 || samples[0].Err == nil || samples[1].Err == nil {
		t.Fatalf("samples = %+v", samples)
	}
	if l.count() != 0 {
		t.Fatalf("没有合法接点时不应发帧，发了 %d", l.count())
	}
}

// TestReadIndexConfigMessages 索引寄存器的两类配置错误必须由**主站侧**点名
// （「没有编号」「只有 1 个字」），而不是交给 codec 报一句笼统的范围错。
// 后者能把现场引到「地址写错了」，实际是点表把 IX 声明成了 uint32。
func TestReadIndexConfigMessages(t *testing.T) {
	cases := []struct {
		name string
		ref  driver.PointRef
		msg  string
	}{
		{
			name: "offset must be zero",
			ref: driver.PointRef{
				ID: "idx", Address: model.Address{Area: "ix", Offset: 3, Bit: -1},
				DataType: model.TypeUint16,
			},
			msg: "address.offset must be 0",
		},
		{
			name: "width exceeds register",
			ref: driver.PointRef{
				ID: "idx32", Address: model.Address{Area: "ix", Offset: 0, Bit: -1},
				DataType: model.TypeUint32,
			},
			msg: "holds 1 word(s)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := &mewLink{resp: echoReply}
			c := testConn(l)
			samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{tc.ref}}})
			wantKind(t, err, driver.ErrAddress)
			if !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("错误应包含 %q（主站侧点名配置错误）: %v", tc.msg, err)
			}
			// 失败点位仍留在结果里（否则采集层会当成「设备安静」），
			// 但必须带错误、不能有可用的值。
			if len(samples) != 1 || samples[0].Err == nil || samples[0].Quality != model.QualityAddressError {
				t.Fatalf("失败点位必须带地址质量码而不是一个看起来正常的值: %+v", samples)
			}
			if l.count() != 0 {
				t.Fatalf("配置错误不应触网，发了 %d 帧", l.count())
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Write
// ---------------------------------------------------------------------------

func TestWriteOnClosedConn(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	c.closed = true
	_, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "d0",
		Address:  model.Address{Area: "dt", Offset: 0, Bit: -1},
		DataType: model.TypeUint16,
		Value:    model.NumValue(model.TypeUint16, 1),
	}})
	wantKind(t, err, driver.ErrDisconnected)
	if l.count() != 0 {
		t.Fatalf("关闭后 Write 仍发了 %d 帧", l.count())
	}
}

func TestWriteCanceledContextMarksAll(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := driver.WriteRequest{
		PointID:  "d0",
		Address:  model.Address{Area: "dt", Offset: 0, Bit: -1},
		DataType: model.TypeUint16,
		Value:    model.NumValue(model.TypeUint16, 1),
	}
	res, err := c.Write(ctx, []driver.WriteRequest{req, req})
	wantKind(t, err, driver.ErrTimeout)
	if len(res) != 2 {
		t.Fatalf("results = %d, want 2", len(res))
	}
	for _, r := range res {
		if r.OK || r.Err == nil || r.Quality != model.QualityTimeout {
			t.Fatalf("取消后的条目必须显式失败: %+v", r)
		}
	}
	if l.count() != 0 {
		t.Fatalf("取消后不应触网，发了 %d 帧", l.count())
	}
}

func TestWriteBitRejectsWordArea(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "bool-on-dt",
		Address:  model.Address{Area: "dt", Offset: 0, Bit: 3},
		DataType: model.TypeBool,
		Value:    model.BoolValue(true),
	}})
	wantKind(t, err, driver.ErrUnsupported)
	if len(res) != 1 || res[0].Err == nil || res[0].Quality != model.QualityAddressError {
		t.Fatalf("result = %+v", res)
	}
	if l.count() != 0 {
		t.Fatalf("字区上的 bool 写必须在主站侧拒绝，发了 %d 帧", l.count())
	}
}

func TestWriteBitTimerContactBit(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	_, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "t-bit",
		Address:  model.Address{Area: "t", Offset: 3, Bit: 2},
		DataType: model.TypeBool,
		Value:    model.BoolValue(true),
	}})
	wantKind(t, err, driver.ErrAddress)
	if l.count() != 0 {
		t.Fatalf("T/C 带位号不应触网，发了 %d 帧", l.count())
	}
}

func TestWriteBitBuildError(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	_, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "y-neg",
		Address:  model.Address{Area: "y", Offset: -1, Bit: 3},
		DataType: model.TypeBool,
		Value:    model.BoolValue(true),
	}})
	wantKind(t, err, driver.ErrAddress)
	if l.count() != 0 {
		t.Fatalf("组帧失败不应触网，发了 %d 帧", l.count())
	}
}

func TestWriteBitExchangeFailure(t *testing.T) {
	l := &mewLink{}
	c := testConn(l)
	_, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "y1",
		Address:  model.Address{Area: "y", Offset: 1, Bit: 3},
		DataType: model.TypeBool,
		Value:    model.BoolValue(true),
	}})
	wantKind(t, err, driver.ErrTimeout)
}

func TestWriteBitLoopback(t *testing.T) {
	srv := startSim(t)
	c := openTCP(t, srv, nil, 1)
	for _, tc := range []struct {
		name string
		area string
		off  int
		bit  int
		want bool
	}{
		{"y on", "y", 1, 3, true},
		{"y off after on", "y", 1, 3, false},
		{"t numbered contact", "t", 7, 0, true},
	} {
		res, err := c.Write(context.Background(), []driver.WriteRequest{{
			PointID:  tc.name,
			Address:  model.Address{Area: tc.area, Offset: tc.off, Bit: tc.bit},
			DataType: model.TypeBool,
			Value:    model.BoolValue(tc.want),
		}})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(res) != 1 || !res[0].OK || res[0].Quality != model.QualityGood {
			t.Fatalf("%s: result = %+v", tc.name, res)
		}
		contact := tc.off*16 + tc.bit
		if tc.area == "t" || tc.area == "c" {
			contact = tc.off
		}
		if got := srv.Bit(tc.area, contact); got != tc.want {
			t.Fatalf("%s: sim bit = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestWriteWordGuards(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	cases := []struct {
		name string
		req  driver.WriteRequest
		want driver.ErrorKind
		msg  string
	}{
		{
			name: "too many words",
			req: driver.WriteRequest{
				PointID:  "wide",
				Address:  model.Address{Area: "dt", Offset: 0, Length: mew.MaxWords + 1, Bit: -1},
				DataType: model.TypeUint16,
				Value:    model.NumValue(model.TypeUint16, 1),
			},
			want: driver.ErrAddress,
		},
		{
			name: "string is not encodable here",
			req: driver.WriteRequest{
				PointID:  "text",
				Address:  model.Address{Area: "dt", Offset: 0, Length: 4, Bit: -1},
				DataType: model.TypeString,
			},
			want: driver.ErrUnsupported,
		},
		{
			name: "negative word address",
			req: driver.WriteRequest{
				PointID:  "neg",
				Address:  model.Address{Area: "dt", Offset: -1, Bit: -1},
				DataType: model.TypeUint16,
				Value:    model.NumValue(model.TypeUint16, 1),
			},
			want: driver.ErrAddress,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := c.Write(context.Background(), []driver.WriteRequest{tc.req})
			wantKind(t, err, tc.want)
			if tc.msg != "" && !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("错误应点明帧长上限（%q），而不是落到组帧阶段: %v", tc.msg, err)
			}
			if len(res) != 1 || res[0].Err == nil || res[0].Quality == "" {
				t.Fatalf("失败条目必须带质量码: %+v", res)
			}
			if driver.CountsTowardBreaker(err) {
				t.Fatalf("配置错误不应计入熔断: %v", err)
			}
		})
	}
	if l.count() != 0 {
		t.Fatalf("主站侧已拒绝的写不应触网，发了 %d 帧", l.count())
	}
}

func TestWriteWordsUnsupportedArea(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	res, err := c.writeWords(context.Background(), driver.WriteRequest{
		PointID:  "zz",
		Address:  model.Address{Area: "zz", Offset: 0, Bit: -1},
		DataType: model.TypeUint16,
		Value:    model.NumValue(model.TypeUint16, 1),
	}, mew.Area{Kind: mew.Kind(99), Key: "zz"})
	wantKind(t, err, driver.ErrUnsupported)
	if res.Err == nil || res.Quality != model.QualityAddressError {
		t.Fatalf("result = %+v", res)
	}
	if l.count() != 0 {
		t.Fatalf("不可写区不应触网，发了 %d 帧", l.count())
	}
}

func TestWriteWordsExchangeFailure(t *testing.T) {
	l := &mewLink{} // 不发应答
	c := testConn(l)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "d0",
		Address:  model.Address{Area: "dt", Offset: 0, Bit: -1},
		DataType: model.TypeUint16,
		Value:    model.NumValue(model.TypeUint16, 1),
	}})
	wantKind(t, err, driver.ErrTimeout)
	if len(res) != 1 || res[0].OK || res[0].Quality != model.QualityTimeout {
		t.Fatalf("result = %+v", res)
	}
	if l.count() != 1 {
		t.Fatalf("frames = %d, want 1", l.count())
	}
}

func TestWriteContactWordsLoopback(t *testing.T) {
	srv := startSim(t)
	c := openTCP(t, srv, nil, 1)
	if _, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "x-word",
		Address:  model.Address{Area: "x", Offset: 2, Bit: -1},
		DataType: model.TypeUint16,
		Value:    model.NumValue(model.TypeUint16, 0x0003),
	}}); err != nil {
		t.Fatalf("write contact word: %v", err)
	}
	for bit, want := range map[int]bool{0: true, 1: true, 2: false, 3: false} {
		if got := srv.Bit("x", 2*16+bit); got != want {
			t.Fatalf("x2.%d = %v, want %v", bit, got, want)
		}
	}
}

func TestWriteTimerValuesLoopback(t *testing.T) {
	srv := startSim(t)
	c := openTCP(t, srv, nil, 1)
	for _, tc := range []struct {
		area string
		addr int
	}{
		{"sv", 5},
		{"ev", 6},
	} {
		if _, err := c.Write(context.Background(), []driver.WriteRequest{{
			PointID:  tc.area,
			Address:  model.Address{Area: tc.area, Offset: tc.addr, Bit: -1},
			DataType: model.TypeUint16,
			Value:    model.NumValue(model.TypeUint16, float64(1000+tc.addr)),
		}}); err != nil {
			t.Fatalf("write %s: %v", tc.area, err)
		}
		if got := srv.Word(tc.area, tc.addr); got != uint16(1000+tc.addr) {
			t.Fatalf("%s%d = %d", tc.area, tc.addr, got)
		}
	}
	samples, err := c.Read(context.Background(), []driver.ReadSpan{
		{ID: "sv", Points: []driver.PointRef{
			{ID: "sv", Address: model.Address{Area: "sv", Offset: 5, Bit: -1}, DataType: model.TypeUint16},
		}},
		{ID: "ev", Points: []driver.PointRef{
			{ID: "ev", Address: model.Address{Area: "ev", Offset: 6, Bit: -1}, DataType: model.TypeUint16},
		}},
	})
	if err != nil || len(samples) != 2 {
		t.Fatalf("read back = %+v / %v", samples, err)
	}
	if samples[0].Value.Num != 1005 || samples[1].Value.Num != 1006 {
		t.Fatalf("read back values = %+v", samples)
	}
}

func TestWriteIndexWordsRoundTrip(t *testing.T) {
	srv := startSim(t)
	srv.SetWord("ix", 0, 3)
	c := openTCP(t, srv, nil, 1)

	// 读索引区：IX 1 字、ID 2 字（spanWordRange 的索引分支）。
	samples, err := c.Read(context.Background(), []driver.ReadSpan{
		{ID: "ix", Points: []driver.PointRef{
			{ID: "ix", Address: model.Address{Area: "ix", Offset: 0, Bit: -1}, DataType: model.TypeUint16},
		}},
		{ID: "id", Points: []driver.PointRef{
			{ID: "id", Address: model.Address{Area: "id", Offset: 0, Bit: -1}, DataType: model.TypeUint32},
		}},
	})
	if err != nil || len(samples) != 2 {
		t.Fatalf("index read = %+v / %v", samples, err)
	}
	if samples[0].Value.Num != 3 {
		t.Fatalf("ix = %v, want 3", samples[0].Value.Num)
	}

	for _, tc := range []struct {
		name string
		area string
		t    model.DataType
		v    float64
	}{
		{"ix", "ix", model.TypeUint16, 9},
		{"id", "id", model.TypeUint32, 0x00010002},
	} {
		if _, err := c.Write(context.Background(), []driver.WriteRequest{{
			PointID:  tc.name,
			Address:  model.Address{Area: tc.area, Offset: 0, Bit: -1},
			DataType: tc.t,
			Value:    model.NumValue(tc.t, tc.v),
		}}); err != nil {
			t.Fatalf("write %s: %v", tc.name, err)
		}
		got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
			ID: tc.name, Address: model.Address{Area: tc.area, Offset: 0, Bit: -1}, DataType: tc.t,
		}}}})
		if err != nil || len(got) != 1 || got[0].Err != nil || got[0].Value.Num != tc.v {
			t.Fatalf("%s round trip = %+v / %v", tc.name, got, err)
		}
	}
}

// ---------------------------------------------------------------------------
// exchange
// ---------------------------------------------------------------------------

func probeFrame(t *testing.T) []byte {
	t.Helper()
	f, err := mew.BuildReadWords(mew.Station(1), mustArea(t, "dt"), 0, 0)
	if err != nil {
		t.Fatalf("build probe frame: %v", err)
	}
	return f
}

func TestExchangeDeadlineFromContext(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := c.exchange(ctx, probeFrame(t), "read"); err != nil {
		t.Fatalf("exchange: %v", err)
	}
	dl := l.deadlineSet()
	if dl.IsZero() {
		t.Fatal("exchange 未设置截止时间")
	}
	if until := time.Until(dl); until < 1500*time.Millisecond || until > 2*time.Second {
		t.Fatalf("截止时间 = %v（距现在 %v），应来自 ctx 而不是兜底 3s/设备超时 1s", dl, until)
	}
	// 设备超时非零时必须原样采用。
	if c.deadline() != time.Second {
		t.Fatalf("deadline() = %v, want 1s", c.deadline())
	}
}

func TestExchangeFallbackDeadline(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	c.timeout = 0
	if _, err := c.exchange(context.Background(), probeFrame(t), "read"); err != nil {
		t.Fatalf("exchange: %v", err)
	}
	until := time.Until(l.deadlineSet())
	if until <= 2*time.Second || until > 3*time.Second {
		t.Fatalf("兜底截止时间应在 3s 内，got %v", until)
	}
	if c.deadline() != 3*time.Second {
		t.Fatalf("deadline() = %v, want 3s", c.deadline())
	}
}

func TestExchangeGapHonoursCancel(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	c.opt.Gap = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.exchange(ctx, probeFrame(t), "read")
	wantKind(t, err, driver.ErrTimeout)
	if l.count() != 0 {
		t.Fatalf("gap 取消后不应写帧，got %d", l.count())
	}
}

func TestExchangeWriteFailure(t *testing.T) {
	sentinel := errors.New("link down")
	l := &mewLink{writeErr: sentinel, resp: echoReply}
	c := testConn(l)
	_, err := c.exchange(context.Background(), probeFrame(t), "write")
	wantKind(t, err, driver.ErrDisconnected)
	if !driver.IsRetryable(err) || !errors.Is(err, sentinel) {
		t.Fatalf("写失败应可重试并保留原因: %v", err)
	}
}

func TestExchangeReadErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		readErr error
		want    driver.ErrorKind
	}{
		{"timeout", timeoutErr{}, driver.ErrTimeout},
		{"disconnected", io.ErrUnexpectedEOF, driver.ErrDisconnected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := &mewLink{resp: echoReply, readErr: tc.readErr}
			c := testConn(l)
			_, err := c.exchange(context.Background(), probeFrame(t), "read")
			wantKind(t, err, tc.want)
		})
	}
}

func TestExchangeContextCanceledDuringRead(t *testing.T) {
	l := &mewLink{resp: echoReply, readErr: timeoutErr{}}
	c := testConn(l)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.exchange(ctx, probeFrame(t), "read")
	wantKind(t, err, driver.ErrTimeout)
	if !strings.Contains(err.Error(), "context done") {
		t.Fatalf("ctx 取消应优先归因为 context done: %v", err)
	}
}

func TestExchangeParseAndChecksumErrors(t *testing.T) {
	t.Run("unexpected symbol", func(t *testing.T) {
		l := &mewLink{resp: func([]byte) ([]byte, error) {
			return mew.AppendBCC([]byte("%01?RD00")), nil
		}}
		c := testConn(l)
		_, err := c.exchange(context.Background(), probeFrame(t), "read")
		wantKind(t, err, driver.ErrProtocol)
		if !driver.IsRetryable(err) {
			t.Fatalf("协议层坏帧应可重试: %v", err)
		}
		// 必须保留解析错误原文，不能被后续的站号校验覆盖成「站号不符」。
		if !strings.Contains(err.Error(), "unexpected response symbol") {
			t.Fatalf("错误应来自 ParseResponse: %v", err)
		}
	})
	t.Run("checksum", func(t *testing.T) {
		l := &mewLink{resp: func([]byte) ([]byte, error) {
			raw := mew.AppendBCC([]byte("%01$RD6300"))
			// 翻转 BCC 的第一位十六进制，保证与计算值不同。
			i := len(raw) - 3
			if raw[i] == '0' {
				raw[i] = '1'
			} else {
				raw[i] = '0'
			}
			return raw, nil
		}}
		c := testConn(l)
		_, err := c.exchange(context.Background(), probeFrame(t), "read")
		wantKind(t, err, driver.ErrProtocol)
		if !driver.IsRetryable(err) {
			t.Fatalf("BCC 错说明有噪声，应可重试: %v", err)
		}
		var ck *mew.ChecksumError
		if !errors.As(err, &ck) {
			t.Fatalf("错误链里应保留 ChecksumError: %v", err)
		}
	})
}

func TestExchangeStationAndEchoChecks(t *testing.T) {
	frame := probeFrame(t)

	t.Run("station mismatch", func(t *testing.T) {
		l := &mewLink{resp: func([]byte) ([]byte, error) {
			return mew.BuildResponse(mew.Station(2), "RD", "6300")
		}}
		c := testConn(l)
		_, err := c.exchange(context.Background(), frame, "read")
		wantKind(t, err, driver.ErrProtocol)
		if !strings.Contains(err.Error(), "another PLC") {
			t.Fatalf("错误应点明站号冲突: %v", err)
		}
	})
	t.Run("broadcast got an answer", func(t *testing.T) {
		l := &mewLink{resp: func([]byte) ([]byte, error) {
			return mew.BuildResponse(mew.Station(1), "RD", "6300")
		}}
		c := testConn(l)
		c.station = mew.Broadcast
		b, err := mew.BuildReadWords(mew.Broadcast, mustArea(t, "dt"), 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.exchange(context.Background(), b, "read")
		wantKind(t, err, driver.ErrProtocol)
		if !strings.Contains(err.Error(), "broadcast") {
			t.Fatalf("错误应点明广播不应有应答: %v", err)
		}
	})
	t.Run("echo mismatch", func(t *testing.T) {
		l := &mewLink{resp: func([]byte) ([]byte, error) {
			return mew.BuildResponse(mew.Station(1), "WD", "")
		}}
		c := testConn(l)
		_, err := c.exchange(context.Background(), frame, "read")
		wantKind(t, err, driver.ErrProtocol)
		if !strings.Contains(err.Error(), "echoes") {
			t.Fatalf("错误应点明回显不符: %v", err)
		}
	})
	t.Run("exception reply", func(t *testing.T) {
		l := &mewLink{resp: func([]byte) ([]byte, error) {
			return mew.BuildErrorResponse(mew.Station(1), 0x66)
		}}
		c := testConn(l)
		_, err := c.exchange(context.Background(), frame, "read")
		wantKind(t, err, driver.ErrAddress)
	})
}

func TestCheckEchoGuards(t *testing.T) {
	c := &conn{devID: "plc1"}
	// 帧短于 6 字节：没有命令码可比，只能放行（否则会对所有短帧误报）。
	if err := c.checkEcho([]byte("%01#R"), mew.Response{Code: "RD"}, "read"); err != nil {
		t.Fatalf("短帧应放行: %v", err)
	}
	// 异常应答不回显命令码：无从比较，放行。
	if err := c.checkEcho([]byte("%01#RD"), mew.Response{}, "read"); err != nil {
		t.Fatalf("无回显码应放行: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 分类 / 质量 / 其它
// ---------------------------------------------------------------------------

func TestClassifyMore(t *testing.T) {
	c := &conn{devID: "plc1"}
	// 运行模式不允许（63H）：权限类；是否可重试由错误码自身的 Retryable()
	// 决定（63H 属应用类，不在可重试白名单里）。
	err := c.classify("write", &mew.ErrorCode{Code: 0x63})
	wantKind(t, err, driver.ErrPermission)
	if driver.IsRetryable(err) {
		t.Fatalf("63H 不应可重试: %v", err)
	}
	// 未归类的应用错：协议错、不可重试。
	err = c.classify("write", &mew.ErrorCode{Code: 0x62})
	wantKind(t, err, driver.ErrProtocol)
	if driver.IsRetryable(err) {
		t.Fatalf("62H 不应可重试: %v", err)
	}
	// 非 ErrorCode 的普通错误：协议错、可重试。
	err = c.classify("read", errors.New("boom"))
	wantKind(t, err, driver.ErrProtocol)
	if !driver.IsRetryable(err) {
		t.Fatalf("普通协议错应可重试: %v", err)
	}
}

func TestQualityOfKinds(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want model.Quality
	}{
		{"disconnected", driver.E(driver.ErrDisconnected, "read", "d", "", true, nil), model.QualityCommError},
		{"permission", driver.E(driver.ErrPermission, "write", "d", "", false, nil), model.QualityBad},
		{"unsupported", driver.E(driver.ErrUnsupported, "write", "d", "", false, nil), model.QualityAddressError},
		{"internal", driver.E(driver.ErrInternal, "read", "d", "", false, nil), model.QualityBad},
	} {
		if got := qualityOf(tc.err); got != tc.want {
			t.Fatalf("%s: quality = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// quietTimeout 自称超时但错误文案里没有 "timeout"，用来区分
// Timeout() 接口与措辞兜底两条路径。
type quietTimeout struct{}

func (quietTimeout) Error() string { return "boom" }
func (quietTimeout) Timeout() bool { return true }

func TestIsTimeout(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"deadline exceeded", context.DeadlineExceeded, true},
		{"Timeout() true", timeoutErr{}, true},
		{"Timeout() true without wording", quietTimeout{}, true},
		{"message fallback", errors.New("read Timeout"), true},
		{"ordinary", errors.New("boom"), false},
	} {
		if got := isTimeout(tc.err); got != tc.want {
			t.Fatalf("%s: isTimeout = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestWordCountFallbacks(t *testing.T) {
	// 写请求没有点位定义：未知类型时 Registers() 已归一为 1 字。函数末尾的
	// `return 1` 只是防御 Registers 语义将来变化，当前不可达。
	if got := reqWords(driver.WriteRequest{DataType: model.DataType("weird")}); got != 1 {
		t.Fatalf("reqWords = %d, want 1", got)
	}
	// 读点位同理。
	if got := pointWords(driver.PointRef{DataType: model.DataType("weird")}); got != 1 {
		t.Fatalf("pointWords = %d, want 1", got)
	}
}

// TestCloseIsIdempotent Close 必须幂等，且二次 Close 不碰链路（串口引用计数
// 只能减一次，二次关闭会把别的设备正在用的 fd 关掉）。
func TestCloseIsIdempotent(t *testing.T) {
	l := &mewLink{resp: echoReply}
	c := testConn(l)
	if err := c.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if !c.closed {
		t.Fatal("Close 未置 closed")
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if l.closes != 1 {
		t.Fatalf("link.Close 被调用 %d 次，want 1（引用计数只能减一次）", l.closes)
	}
}

// TestClosePropagatesLinkError 链路关闭失败必须上抛：串口引用计数没减成功
// 意味着这个 fd 还挂着，下一次 Open 会复用一条已经不可用的线。
func TestClosePropagatesLinkError(t *testing.T) {
	sentinel := errors.New("close sentinel")
	l := &mewLink{resp: echoReply, closeErr: sentinel}
	c := testConn(l)
	err := c.Close()
	if !errors.Is(err, sentinel) {
		t.Fatalf("Close = %v, want the link error", err)
	}
}
