package mbus

// 本文件补齐 server.go 的覆盖率缺口。既有 server_test.go 用真实 TCP 回环覆盖了
// SND_NKE / REQ_UD2 / FCB 回放 / 访问号 / 坏校验和 / 坏 CI / 静默 / 状态错误 /
// 更多记录这些主路径；缺的是另一半：
//
//  1. 一批 0% 的 Option 与访问器：WithHeader / WithRecords / WithMoreRecordsThenAck /
//     WithAckOnly / AccessNo / Records / SetErrorResponse / Clock；
//  2. 驱动不会主动触发的边界：建站失败、无监听时 Addr、Value 未命中、长帧/从站帧
//     静默、REQ_UD1、记录表配置错误时的沉默、ServeStream 的关闭/写失败/读错误分支、
//     isClosed 的各分支。
//
// 能走真实 TCP 的走真实 TCP（复用既有 dialSim/roundTrip/readFrame）；ServeStream
// 的失败分支用 stub transport.Stream 注入；isClosed 是纯函数直接单测。

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	mb "uic/internal/codec/mbus"
	"uic/internal/transport"
)

func startSim(t *testing.T, opts ...Option) *Server {
	t.Helper()
	srv, err := NewServer("127.0.0.1:0", opts...)
	if err != nil {
		t.Fatalf("server: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

// readResp 发 REQ_UD2 并解析成数据应答。
func readResp(t *testing.T, srv *Server, c net.Conn, fcb bool) mb.Response {
	t.Helper()
	fr, ok := roundTrip(t, c, mb.BuildShort(mb.ReqUD2Control(fcb), srv.Address()), 500*time.Millisecond)
	if !ok {
		t.Fatal("REQ_UD2 没有应答")
	}
	resp, err := mb.ParseResponse(fr)
	if err != nil {
		t.Fatalf("解析应答: %v", err)
	}
	return resp
}

// -------------------------------------------------------------------------
// Option 与访问器
// -------------------------------------------------------------------------

func TestWithHeaderOption(t *testing.T) {
	srv := startSim(t, WithHeader(mb.Header{
		ID: 0x11223344, Manufacturer: 0x0AAA, Version: 7,
		Medium: mb.MediumHeat, Signature: 0x1234,
	}))
	c := dialSim(t, srv)
	resp := readResp(t, srv, c, true)
	if resp.Header.Version != 7 || resp.Header.Medium != mb.MediumHeat || resp.Header.Signature != 0x1234 {
		t.Fatalf("固定头 = %+v，应反映 WithHeader", resp.Header)
	}
	if resp.Header.ID != 0x11223344 {
		t.Fatalf("ID = %08X，want 11223344", resp.Header.ID)
	}
	if resp.Header.Manufacturer != 0x0AAA {
		t.Fatalf("Manufacturer = %04X，want 0AAA", resp.Header.Manufacturer)
	}
}

// 只给 Version/Medium/Signature、不给 ID/厂商：身份信息应保持默认（条件分支）。
func TestWithHeaderOptionKeepsIdentity(t *testing.T) {
	srv := startSim(t, WithHeader(mb.Header{Version: 9, Medium: mb.MediumHeat}))
	c := dialSim(t, srv)
	resp := readResp(t, srv, c, true)
	if resp.Header.Version != 9 {
		t.Fatalf("Version = %d，want 9", resp.Header.Version)
	}
	if resp.Header.IDText != "12345678" || resp.Header.ManufacturerID != "XYZ" {
		t.Fatalf("身份信息应保持默认，得到 %+v", resp.Header)
	}
}

func TestWithHeaderOptionText(t *testing.T) {
	srv := startSim(t, WithHeader(mb.Header{IDText: "87654321", ManufacturerID: "XYZ"}))
	c := dialSim(t, srv)
	resp := readResp(t, srv, c, true)
	if resp.Header.IDText != "87654321" || resp.Header.ManufacturerID != "XYZ" {
		t.Fatalf("文本身份 = %+v", resp.Header)
	}
}

func TestWithRecordsOption(t *testing.T) {
	specs := []mb.RecordSpec{{VIF: 0x03, Width: 0x04, Value: 42}}
	srv := startSim(t, WithRecords(specs...))
	if got := srv.Records(); len(got) != 1 || got[0].Value != 42 {
		t.Fatalf("Records = %+v", got)
	}
	c := dialSim(t, srv)
	resp := readResp(t, srv, c, true)
	if len(resp.Records) != 1 {
		t.Fatalf("应答记录数 = %d，want 1", len(resp.Records))
	}
	if rec, ok, _ := mb.FindRecord(resp.Records, "energy"); !ok || rec.Num != 42 {
		t.Fatalf("energy = %+v", rec)
	}
}

// Records 返回副本：改它不影响从站。
func TestRecordsCopy(t *testing.T) {
	srv := startSim(t)
	cp := srv.Records()
	if len(cp) != len(defaultRecords()) {
		t.Fatalf("Records 数 = %d", len(cp))
	}
	cp[0].Value = -999
	if v, _ := srv.Value("energy"); v == -999 {
		t.Fatal("Records 返回的应是副本，改动不应影响从站")
	}
}

func TestWithMoreRecordsThenAck(t *testing.T) {
	srv := startSim(t, WithMoreRecordsThenAck())
	c := dialSim(t, srv)
	// 第一段：数据 + 更多记录标志。
	resp := readResp(t, srv, c, true)
	if !resp.MoreRecordsFollow {
		t.Fatal("第一段应声明还有后续")
	}
	// 第二段（翻转 FCB = 新请求）：只回 E5。
	fr, ok := roundTrip(t, c, mb.BuildShort(mb.ReqUD2Control(false), srv.Address()), 500*time.Millisecond)
	if !ok {
		t.Fatal("第二段没有应答")
	}
	if fr.Type != mb.FrameAck {
		t.Fatalf("第二段 = %v，应为单字符 E5", fr.Type)
	}
}

func TestWithAckOnly(t *testing.T) {
	srv := startSim(t, WithAckOnly())
	c := dialSim(t, srv)
	req := mb.BuildShort(mb.ReqUD2Control(true), srv.Address())
	fr, ok := roundTrip(t, c, req, 500*time.Millisecond)
	if !ok || fr.Type != mb.FrameAck {
		t.Fatalf("ackOnly 应回 E5，得到 ok=%v type=%v", ok, fr.Type)
	}
	// 同 FCB 重传：回放的仍是这条 E5，Reads 不增。
	fr2, ok := roundTrip(t, c, req, 500*time.Millisecond)
	if !ok || fr2.Type != mb.FrameAck {
		t.Fatal("ackOnly 的 FCB 回放应仍是 E5")
	}
	if srv.Reads() != 0 {
		t.Fatalf("ackOnly 不应计为成功读取，Reads = %d", srv.Reads())
	}
}

func TestAccessNoAccessor(t *testing.T) {
	srv := startSim(t)
	srv.SetAccessNo(100)
	if got := srv.AccessNo(); got != 100 {
		t.Fatalf("AccessNo = %d，want 100", got)
	}
	c := dialSim(t, srv)
	readResp(t, srv, c, true)
	if got := srv.AccessNo(); got != 101 {
		t.Fatalf("读取后 AccessNo = %d，want 101", got)
	}
}

func TestSetErrorResponse(t *testing.T) {
	srv := startSim(t)
	srv.SetErrorResponse(0x03)
	c := dialSim(t, srv)
	fr, ok := roundTrip(t, c, mb.BuildShort(mb.ReqUD2Control(true), srv.Address()), 500*time.Millisecond)
	if !ok {
		t.Fatal("错误应答注入后没有应答")
	}
	if fr.CIField != mb.CIGeneralError {
		t.Fatalf("CI = %02X，want 70（通用错误）", fr.CIField)
	}
	if len(fr.Data) < 1 || fr.Data[0] != 0x03 {
		t.Fatalf("错误码数据 = %x，want 03", fr.Data)
	}
	// 同 FCB 重传回放同一错误应答；翻转 FCB 后恢复正常。
	srv.SetErrorResponse(0)
	resp := readResp(t, srv, c, false)
	if resp.Kind != mb.DataVariable {
		t.Fatalf("恢复后 = %v，应为数据应答", resp.Kind)
	}
}

func TestClock(t *testing.T) {
	srv := startSim(t)
	before := time.Now().UTC()
	got := srv.Clock()
	if got.IsZero() || got.Before(before.Add(-time.Minute)) {
		t.Fatalf("Clock = %v，应为当前时间", got)
	}
}

// -------------------------------------------------------------------------
// 建站 / 访问器边界
// -------------------------------------------------------------------------

func TestNewServerError(t *testing.T) {
	if srv, err := NewServer("127.0.0.1:-1"); err == nil {
		_ = srv.Close()
		t.Fatal("非法监听地址应报错")
	}
}

func TestAddrNoListener(t *testing.T) {
	s := newServer()
	if got := s.Addr(); got != "" {
		t.Fatalf("无监听时 Addr = %q，want 空", got)
	}
}

func TestValueNotFound(t *testing.T) {
	srv := startSim(t)
	if v, ok := srv.Value("no-such-quantity"); ok || v != 0 {
		t.Fatalf("未命中 Value = %d,%v，want 0,false", v, ok)
	}
}

// -------------------------------------------------------------------------
// handle：长帧 / 从站帧 / REQ_UD1 / 记录表错误
// -------------------------------------------------------------------------

// 长帧请求（SND_UD 一类）本从站不实现写，必须静默。
func TestLongFrameSilent(t *testing.T) {
	srv := startSim(t)
	c := dialSim(t, srv)
	req := mb.BuildLong(0x53, srv.Address(), 0x51, []byte{0x01, 0x02})
	if _, ok := roundTrip(t, c, req, 300*time.Millisecond); ok {
		t.Fatal("长帧写请求不该应答")
	}
}

// 从站报文（PRM=0，别人发的应答）不该由我回应。
func TestSlaveFrameSilent(t *testing.T) {
	srv := startSim(t)
	c := dialSim(t, srv)
	req := mb.BuildShort(mb.CtrlRSPUD, srv.Address()) // PRM=0
	if _, ok := roundTrip(t, c, req, 300*time.Millisecond); ok {
		t.Fatal("从站报文不该应答")
	}
}

// 单字符 E5（ACK）发到从站：地址/主从过滤都放行，但 switch 无对应分支，
// 落到兜底静默。从站不该对一条确认帧再回什么。
func TestAckFrameSilent(t *testing.T) {
	srv := startSim(t)
	c := dialSim(t, srv)
	if _, ok := roundTrip(t, c, mb.BuildAck(), 300*time.Millisecond); ok {
		t.Fatal("ACK 帧不该应答")
	}
}

// REQ_UD1 与 REQ_UD2 一样走 handleREQ。
func TestREQUD1(t *testing.T) {
	srv := startSim(t)
	c := dialSim(t, srv)
	// PRM=1、FCV=1、FCB=0、功能码 0x0A → 0x5A。
	fr, ok := roundTrip(t, c, mb.BuildShort(0x5A, srv.Address()), 500*time.Millisecond)
	if !ok {
		t.Fatal("REQ_UD1 没有应答")
	}
	if _, err := mb.ParseResponse(fr); err != nil {
		t.Fatalf("REQ_UD1 应答解析: %v", err)
	}
}

// 记录表配置错误（组帧失败）时沉默，而不是回一个坏帧。
func TestBuildDataErrorSilent(t *testing.T) {
	// 文本记录只支持 DIF=0Dh；给 Width=04h 会让 EncodeRecord 报错。
	srv := startSim(t, WithRecords(mb.RecordSpec{Text: "hello", Width: 0x04}))
	c := dialSim(t, srv)
	if _, ok := roundTrip(t, c, mb.BuildShort(mb.ReqUD2Control(true), srv.Address()), 300*time.Millisecond); ok {
		t.Fatal("组帧失败时应沉默")
	}
}

// -------------------------------------------------------------------------
// ServeStream：关闭 / 写失败 / 读错误 / EOF
// -------------------------------------------------------------------------

type stubStream struct {
	rd       []byte
	readErr  error
	writeErr error
	wrote    bytes.Buffer
}

func (s *stubStream) Write(p []byte) error {
	if s.writeErr != nil {
		return s.writeErr
	}
	_, _ = s.wrote.Write(p)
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
	// 已关闭的从站即便喂进一帧合法请求也不得应答。
	st := &stubStream{rd: mb.BuildShort(mb.ReqUD2Control(true), s.Address())}
	if err := s.ServeStream(st); err != nil {
		t.Fatalf("已关闭的从站 ServeStream = %v，want nil", err)
	}
	if st.wrote.Len() != 0 {
		t.Fatal("已关闭的从站不应写出应答")
	}
}

func TestServeStreamEOF(t *testing.T) {
	s := newServer()
	st := &stubStream{rd: mb.BuildShort(mb.ReqUD2Control(true), s.Address())}
	if err := s.ServeStream(st); err != nil {
		t.Fatalf("EOF 收尾 = %v，want nil", err)
	}
	if st.wrote.Len() == 0 {
		t.Fatal("应写出过应答")
	}
}

func TestServeStreamWriteError(t *testing.T) {
	s := newServer()
	boom := errors.New("broken pipe")
	st := &stubStream{rd: mb.BuildShort(mb.ReqUD2Control(true), s.Address()), writeErr: boom}
	if err := s.ServeStream(st); !errors.Is(err, boom) {
		t.Fatalf("写失败 = %v，want %v", err, boom)
	}
}

func TestServeStreamReadError(t *testing.T) {
	s := newServer()
	boom := errors.New("link dropped")
	st := &stubStream{readErr: boom}
	if err := s.ServeStream(st); !errors.Is(err, boom) {
		t.Fatalf("读错误 = %v，want %v", err, boom)
	}
}

// -------------------------------------------------------------------------
// tcpStream 适配器：写失败 / 短读 / Close 透传
// -------------------------------------------------------------------------

type stubNetConn struct {
	rd       []byte
	writeErr error
	closes   int
}

func (c *stubNetConn) Read(p []byte) (int, error) {
	if len(c.rd) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.rd)
	c.rd = c.rd[n:]
	return n, nil
}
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
	// Write 必须透传底层错误。
	boom := errors.New("broken pipe")
	if err := (&tcpStream{conn: &stubNetConn{writeErr: boom}}).Write([]byte("x")); !errors.Is(err, boom) {
		t.Fatalf("Write = %v，want %v", err, boom)
	}
	// ReadFull 短读必须报错。
	if _, err := (&tcpStream{conn: &stubNetConn{rd: []byte{0x10}}}).ReadFull(4); err == nil {
		t.Fatal("ReadFull 短读应报错")
	}
	// Close 必须真的关底层。
	c := &stubNetConn{}
	if err := (&tcpStream{conn: c}).Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	if c.closes != 1 {
		t.Fatalf("closes = %d，want 1", c.closes)
	}
}

// -------------------------------------------------------------------------
// isClosed
// -------------------------------------------------------------------------

type fakeTimeout struct{}

func (fakeTimeout) Error() string   { return "i/o timeout" }
func (fakeTimeout) Timeout() bool   { return true }
func (fakeTimeout) Temporary() bool { return true }

func TestIsClosed(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"net.ErrClosed", net.ErrClosed, true},
		{"io.ErrClosedPipe", io.ErrClosedPipe, true},
		{"wrapped closed", fmt.Errorf("wrap: %w", net.ErrClosed), true},
		{"timeout", fakeTimeout{}, false},
		{"other", errors.New("x"), false},
	}
	for _, tc := range cases {
		if got := isClosed(tc.err); got != tc.want {
			t.Errorf("%s: isClosed = %v，want %v", tc.name, got, tc.want)
		}
	}
}
