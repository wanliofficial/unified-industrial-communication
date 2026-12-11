package sl651

// 本文件补齐 server.go 的覆盖率缺口。既有 server_test.go 覆盖了 37H/3AH 查询、
// 站号/密码/上行过滤、坏 CRC/坏功能码/截断/延迟/静默、SetValue/SetRaw、Trigger
// 链路维持报、queryGuides 边界与驱动联调；缺的是另一半：
//
//  1. 0% 的 Option 与访问器：WithStation/WithCenter/WithClass/WithFields/WithClock、
//     SetMultiPacket/SetDropOnQuery、Clock/Now、isClosed、toMultiPacket；
//  2. 建站失败、无监听 Addr、SetValue 非法/追加分支、Value 未命中；
//  3. ServeStream 的关闭/写失败/读错误/EOF、retruncate 坏帧、Trigger 小时报/定时报、
//     3AH 坏正文静默。
//
// 能走真实 TCP 的走真实 TCP（复用既有 startSim/dial/sendRecv/queryFrame）；
// ServeStream 失败分支用 stub transport.Stream 注入；isClosed/retruncate 直接单测。

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"

	sl651codec "uic/internal/codec/sl651"
	"uic/internal/transport"
)

// -------------------------------------------------------------------------
// Option 与访问器
// -------------------------------------------------------------------------

func TestWithStationCenterClass(t *testing.T) {
	station := [5]byte{0x00, 0x11, 0x22, 0x33, 0x44}
	srv := startSim(t, WithStation(station), WithCenter(5), WithClass(sl651codec.ClassRain))
	if srv.Station() != station {
		t.Fatalf("Station = % x", srv.Station())
	}
	c := dial(t, srv)
	f, err := sendRecv(t, c, queryFrame(t, srv, sl651codec.FuncQueryAll))
	if err != nil {
		t.Fatalf("recv: %v", err)
	}
	if f.Center != 5 || f.Station != station {
		t.Fatalf("center/station = %d/% x", f.Center, f.Station)
	}
	rep, err := sl651codec.ParseReport(f)
	if err != nil {
		t.Fatalf("ParseReport: %v", err)
	}
	if rep.ClassCode != sl651codec.ClassRain {
		t.Fatalf("ClassCode = %02X, want 50", rep.ClassCode)
	}
}

func TestWithFieldsAndClock(t *testing.T) {
	fixed := time.Date(2024, 3, 15, 10, 30, 0, 0, time.UTC)
	z, _ := sl651codec.NewField(sl651codec.GZ, 200)
	srv := startSim(t, WithFields(z), WithClock(func() time.Time { return fixed }))
	if got := srv.Clock(); !got.Equal(fixed) {
		t.Fatalf("Clock = %v, want %v", got, fixed)
	}
	if got := srv.Now(); !got.Equal(fixed) {
		t.Fatalf("Now = %v, want %v", got, fixed)
	}
	if len(srv.Fields()) != 1 {
		t.Fatalf("Fields = %d, want 1", len(srv.Fields()))
	}
	c := dial(t, srv)
	f, err := sendRecv(t, c, queryFrame(t, srv, sl651codec.FuncQueryAll))
	if err != nil {
		t.Fatalf("recv: %v", err)
	}
	rep, err := sl651codec.ParseReport(f)
	if err != nil {
		t.Fatalf("ParseReport: %v", err)
	}
	if len(rep.Fields) != 1 || rep.Fields[0].Guide != sl651codec.GZ {
		t.Fatalf("fields = %+v", rep.Fields)
	}
}

func TestNewServerErrorAndAddr(t *testing.T) {
	if s, err := NewServer("127.0.0.1:-1"); err == nil {
		_ = s.Close()
		t.Fatal("invalid listen address must fail")
	}
	if got := newServer().Addr(); got != "" {
		t.Fatalf("no-listener Addr = %q, want empty", got)
	}
}

func TestSetValueErrorAppendValueNotFound(t *testing.T) {
	srv := startSim(t)
	// HEX 类不能用 SetValue。
	if err := srv.SetValue(sl651codec.GDRP, 5); err == nil {
		t.Fatal("HEX guide SetValue must fail")
	}
	// 未知引导符。
	if err := srv.SetValue(0x00, 5); err == nil {
		t.Fatal("unknown guide SetValue must fail")
	}
	// 默认表没有 GP2：走追加分支。
	before := len(srv.Fields())
	if err := srv.SetValue(sl651codec.GP2, 50); err != nil {
		t.Fatalf("SetValue append: %v", err)
	}
	if len(srv.Fields()) != before+1 {
		t.Fatalf("Fields = %d, want %d", len(srv.Fields()), before+1)
	}
	if _, ok := srv.Value(sl651codec.GP2); !ok {
		t.Fatal("appended GP2 must read back")
	}
	// 未命中。
	if v, ok := srv.Value(0x00); ok || v != 0 {
		t.Fatalf("Value(unknown) = %v,%v", v, ok)
	}
	// SetRaw 追加一个默认表没有的引导符。
	nf, _ := sl651codec.NewField(sl651codec.GZ, 1)
	srv.SetRaw(sl651codec.Field{Guide: sl651codec.GP1, DataDef: nf.DataDef, Values: nf.Values})
	// GP1 已存在 → 替换不增条数；换一个不存在的引导符才追加。
	cnt := len(srv.Fields())
	srv.SetRaw(sl651codec.Field{Guide: 0x20, DataDef: nf.DataDef, Values: nf.Values})
	if len(srv.Fields()) != cnt+1 {
		t.Fatalf("SetRaw append: Fields = %d, want %d", len(srv.Fields()), cnt+1)
	}
}

// handle 的静默分支（直接构造帧，绕过收帧层）：未知功能码、3AH 坏正文。
func TestHandleDirectBranches(t *testing.T) {
	srv := startSim(t)
	f, err := sl651codec.Parse(queryFrame(t, srv, sl651codec.FuncQueryAll))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// 未知功能码（下行、本站）→ 不应答。
	f.Func = 0x99
	if _, send, _ := srv.handle(f); send {
		t.Fatal("unsupported func must not answer")
	}
	// 3AH 正文只剩 8 字节头（无要素组）→ queryGuides 拒绝。
	f.Func = sl651codec.FuncQueryElem
	f.Body = f.Body[:8]
	if _, send, _ := srv.handle(f); send {
		t.Fatal("3AH with empty guide list must not answer")
	}
}

// -------------------------------------------------------------------------
// M3 多包 / 掉线
// -------------------------------------------------------------------------

func TestMultiPacket(t *testing.T) {
	srv := startSim(t)
	srv.SetMultiPacket(true)
	c := dial(t, srv)
	f, err := sendRecv(t, c, queryFrame(t, srv, sl651codec.FuncQueryAll))
	if err != nil {
		t.Fatalf("recv: %v", err)
	}
	if f.End != sl651codec.ETB {
		t.Fatalf("End = %02X, want ETB (M3)", f.End)
	}
	// 直接验证 M3 结构：报文起始符位置是 SYN、正文前 3 字节是包信息。
	srv2 := startSim(t)
	f2, _ := sl651codec.Parse(queryFrame(t, srv2, sl651codec.FuncQueryAll))
	resp, _, _ := srv2.handle(f2)
	mp, err := toMultiPacket(resp)
	if err != nil {
		t.Fatalf("toMultiPacket: %v", err)
	}
	if mp[13] != sl651codec.Syn {
		t.Fatalf("M3 body-start = %02X, want SYN", mp[13])
	}
	if mp[14] != 0x00 || mp[15] != 0x20 || mp[16] != 0x01 {
		t.Fatalf("M3 packet info = % x", mp[14:17])
	}
	// toMultiPacket 对坏帧报错。
	if _, err := toMultiPacket([]byte{0x00}); err == nil {
		t.Fatal("toMultiPacket on bad frame must fail")
	}
}

func TestDropOnQuery(t *testing.T) {
	srv := startSim(t)
	srv.SetDropOnQuery(true)
	c := dial(t, srv)
	if _, err := c.Write(queryFrame(t, srv, sl651codec.FuncQueryAll)); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("drop-on-query must close the connection")
	}
}

// 3AH 正文去掉要素组（只剩 8 字节头）：queryGuides 拒绝，从站静默。
func TestQueryElemBadBody(t *testing.T) {
	srv := startSim(t)
	c := dial(t, srv)
	b := sl651codec.Builder{Center: 1, Station: srv.Station(), Password: [2]byte{0x12, 0x34}}
	req, err := b.BuildQueryElem(1, time.Now(), []byte{sl651codec.GZ})
	if err != nil {
		t.Fatalf("BuildQueryElem: %v", err)
	}
	f, err := sl651codec.Parse(req)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	f.Body = f.Body[:8] // 去掉要素组
	out := []byte{sl651codec.Start, sl651codec.Start, byte(f.Center)}
	out = append(out, f.Station[:]...)
	out = append(out, f.Password[:]...)
	out = append(out, f.Func)
	rawLen := sl651codec.DirDown | (len(f.Body) & sl651codec.MaxLen)
	out = append(out, byte(rawLen>>8), byte(rawLen&0xFF), sl651codec.STX)
	out = append(out, f.Body...)
	out = append(out, sl651codec.ENQ)
	out = sl651codec.AppendCRC(out)
	if _, err := c.Write(out); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	rd := sl651codec.NewReader(tcpReader{c})
	if resp, err := rd.Next(); err == nil {
		t.Fatalf("bad 3AH body must be silent, got %+v", resp)
	}
}

// -------------------------------------------------------------------------
// ServeStream：关闭 / 写失败 / 读错误 / EOF
// -------------------------------------------------------------------------

type stubStream struct {
	rd       []byte
	readErr  error
	writeErr error
	wrote    []byte
}

func (s *stubStream) Write(p []byte) error {
	if s.writeErr != nil {
		return s.writeErr
	}
	s.wrote = append(s.wrote, p...)
	return nil
}
func (s *stubStream) ReadFull(n int) ([]byte, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	if len(s.rd) == 0 {
		return nil, io.EOF
	}
	if len(s.rd) < n {
		b := s.rd
		s.rd = nil
		return b, io.ErrUnexpectedEOF
	}
	b := s.rd[:n]
	s.rd = s.rd[n:]
	return b, nil
}
func (s *stubStream) Close() error { return nil }

var _ transport.Stream = (*stubStream)(nil)

func TestServeStreamClosed(t *testing.T) {
	s := newServer()
	_ = s.Close()
	st := &stubStream{rd: queryFrame(t, s, sl651codec.FuncQueryAll)}
	if err := s.ServeStream(st); err != nil {
		t.Fatalf("closed ServeStream = %v, want nil", err)
	}
	if len(st.wrote) != 0 {
		t.Fatal("closed server must not answer")
	}
}

func TestServeStreamEOF(t *testing.T) {
	s := newServer()
	st := &stubStream{rd: queryFrame(t, s, sl651codec.FuncQueryAll)}
	if err := s.ServeStream(st); err != nil {
		t.Fatalf("EOF ServeStream = %v, want nil", err)
	}
	if len(st.wrote) == 0 {
		t.Fatal("should have answered the query")
	}
}

func TestServeStreamWriteError(t *testing.T) {
	s := newServer()
	boom := errors.New("broken pipe")
	st := &stubStream{rd: queryFrame(t, s, sl651codec.FuncQueryAll), writeErr: boom}
	if err := s.ServeStream(st); !errors.Is(err, boom) {
		t.Fatalf("write error = %v, want %v", err, boom)
	}
}

func TestServeStreamReadError(t *testing.T) {
	s := newServer()
	boom := errors.New("link dropped")
	st := &stubStream{readErr: boom}
	if err := s.ServeStream(st); !errors.Is(err, boom) {
		t.Fatalf("read error = %v, want %v", err, boom)
	}
}

// -------------------------------------------------------------------------
// retruncate / Trigger / isClosed
// -------------------------------------------------------------------------

func TestRetruncateParseError(t *testing.T) {
	if _, err := retruncate([]byte{0x00}, 5); err == nil {
		t.Fatal("retruncate on bad frame must fail")
	}
}

func triggerOnce(t *testing.T, srv *Server, kind byte) *sl651codec.Frame {
	t.Helper()
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	defer func() { _ = server.Close() }()
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Trigger(kind, pipeStream{client}) }()
	_ = server.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	rd := sl651codec.NewReader(tcpReader{server})
	f, err := rd.Next()
	if err != nil {
		t.Fatalf("recv: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	return f
}

func TestTriggerHourlyAndTimed(t *testing.T) {
	srv := startSim(t)
	f := triggerOnce(t, srv, sl651codec.FuncHourly)
	if f.Func != sl651codec.FuncHourly {
		t.Fatalf("Func = %02X, want 34", f.Func)
	}
	if rep, err := sl651codec.ParseReport(f); err != nil || len(rep.Fields) == 0 {
		t.Fatalf("hourly report = %+v err=%v", rep, err)
	}
	// 未知 kind 走 default → 定时报。
	f = triggerOnce(t, srv, 0x99)
	if f.Func != sl651codec.FuncTimed {
		t.Fatalf("default Func = %02X, want 32", f.Func)
	}
}

func TestIsClosed(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{net.ErrClosed, true},
		{io.ErrClosedPipe, true},
		{errors.New("x"), false},
	}
	for _, tc := range cases {
		if got := isClosed(tc.err); got != tc.want {
			t.Errorf("isClosed(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

// 要素宽度与数据不符时，reply / Trigger 的组帧必须报错而不是回坏帧。
func TestReplyAndTriggerBuildError(t *testing.T) {
	srv := startSim(t)
	z, _ := sl651codec.NewField(sl651codec.GZ, 127)
	bad := sl651codec.Field{Guide: z.Guide, DataDef: z.DataDef, Values: [][]byte{make([]byte, z.Width()+1)}}
	srv.SetRaw(bad)

	f, err := sl651codec.Parse(queryFrame(t, srv, sl651codec.FuncQueryAll))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if _, send, herr := srv.handle(f); herr == nil || send {
		t.Fatalf("bad field must fail reply: send=%v err=%v", send, herr)
	}
	if terr := srv.Trigger(sl651codec.FuncTimed, &stubStream{}); terr == nil {
		t.Fatal("bad field must fail Trigger")
	}
}

// tcpStream 适配器：写错误透传、Close 透传。
type stubNetConn struct {
	writeErr error
	closes   int
}

func (c *stubNetConn) Read(p []byte) (int, error) { return 0, io.EOF }
func (c *stubNetConn) Write(p []byte) (int, error) {
	if c.writeErr != nil {
		return 0, c.writeErr
	}
	return len(p), nil
}
func (c *stubNetConn) Close() error                     { c.closes++; return nil }
func (c *stubNetConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *stubNetConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c *stubNetConn) SetDeadline(time.Time) error      { return nil }
func (c *stubNetConn) SetReadDeadline(time.Time) error  { return nil }
func (c *stubNetConn) SetWriteDeadline(time.Time) error { return nil }

func TestTCPStreamAdapter(t *testing.T) {
	boom := errors.New("broken pipe")
	if err := (&tcpStream{conn: &stubNetConn{writeErr: boom}}).Write([]byte("x")); !errors.Is(err, boom) {
		t.Fatalf("Write = %v, want %v", err, boom)
	}
	c := &stubNetConn{}
	if err := (&tcpStream{conn: c}).Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	if c.closes != 1 {
		t.Fatalf("closes = %d, want 1", c.closes)
	}
}
