package facon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	faconcodec "uic/internal/codec/facon"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

// 本文件补充两类覆盖面：
//
//  1. 真从站上的「多帧/多段」路径：一次读超过 64 字（命令 46 拆成两帧）、
//     一次读超过 256 个连续位（命令 44 拆成两段），以及帧间静默（gap）；
//  2. 用脚本化链路注入「内置从站不会产生、但现场会出现」的异常应答：字数
//     不符、位串不符、解码失败、错误码、LRC 错、站号错位、命令回显不符。
//     外加直接对纯函数（pointWords/reqWords/decodePoint/classify/qualityOf/
//     checkStation/checkEcho/readError/isTimeout）做单元级断言。
//
// 脚本化链路不碰真实网络，用 faconcodec 构造合法帧，因此仍是「同一份编解码」
// 在跑，不是伪造字节。

// ---------------------------------------------------------------------------
// 真从站：多帧 / 多段 / gap
// ---------------------------------------------------------------------------

func TestReadMultiFrameWords(t *testing.T) {
	// d0 与 d99 两点 → 窗口 100 字，超过单帧 64 字，readWordSpan 必须拆成两帧
	// （0..63 与 64..99）再拼回。
	srv := startSim(t, 1)
	srv.SetWord("d", 0, 0x1111)
	srv.SetWord("d", 99, 0x9999)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", 0, model.TypeUint16),
		wordPoint("b", "d", 99, model.TypeUint16),
	))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d samples", len(got))
	}
	if got[0].Err != nil || got[0].Value.Num != 0x1111 {
		t.Fatalf("d0 = %+v", got[0])
	}
	if got[1].Err != nil || got[1].Value.Num != 0x9999 {
		t.Fatalf("d99 = %+v", got[1])
	}
}

func TestReadBitChunkOver256(t *testing.T) {
	// 300 个连续位点 → 命令 44 单帧上限 256，readBitSpan 切成 256 + 44 两段。
	srv := startSim(t, 1)
	srv.SetBit("m", 0, true)
	srv.SetBit("m", 299, true)
	c := openConn(t, srv.Addr(), 1)
	refs := make([]driver.PointRef, 0, 300)
	for i := 0; i < 300; i++ {
		refs = append(refs, bitPoint(fmt.Sprintf("b%d", i), "m", i))
	}
	got, err := c.Read(context.Background(), readSpan(refs...))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 300 {
		t.Fatalf("got %d samples, want 300", len(got))
	}
	if !got[0].Value.Bool {
		t.Fatalf("m0 应为 true")
	}
	if !got[299].Value.Bool {
		t.Fatalf("m299 应为 true")
	}
	if got[150].Value.Bool {
		t.Fatalf("m150 应为 false")
	}
	for _, s := range got {
		if s.Err != nil {
			t.Fatalf("%s: %v", s.PointID, s.Err)
		}
	}
}

func TestReadWithGapOption(t *testing.T) {
	// options.gap 是帧间静默：非 0 时 exchange 会先等一段再发帧。
	srv := startSim(t, 1)
	srv.SetWord("d", 0, 0x0042)
	dev := model.Device{
		ID: "plc", ChannelID: "ch", Enabled: true,
		Interval: model.Duration(time.Second),
		Timeout:  model.Duration(2 * time.Second),
		UnitID:   1,
		Labels:   map[string]string{"options": "gap=1ms"},
	}
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "facon",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()},
			Timeout:   model.Duration(2 * time.Second)},
		Device: dev,
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = c.Close() }()
	got, err := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", 0, model.TypeUint16)))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got[0].Err != nil || got[0].Value.Num != 0x0042 {
		t.Fatalf("d0 = %+v", got[0])
	}
}

// ---------------------------------------------------------------------------
// 脚本化链路：注入异常应答
// ---------------------------------------------------------------------------

type scriptedLink struct {
	mu      sync.Mutex
	buf     []byte
	respond func(req []byte) []byte
}

func (l *scriptedLink) Write(p []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = l.respond(append([]byte(nil), p...))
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

func scriptedConn(sl *scriptedLink) *conn {
	return &conn{link: sl, station: 1, devID: "plc", timeout: time.Second}
}

// scriptConn 用固定应答构造一条连接。
func scriptConn(resp []byte) *conn {
	return scriptedConn(&scriptedLink{respond: func([]byte) []byte { return resp }})
}

func TestReadWordCountMismatch(t *testing.T) {
	// 请求 1 字，应答却给了 2 字（1234 5678）：必须报协议错，而不是把多余的字当成值。
	frame, err := faconcodec.BuildResponse(1, faconcodec.CmdReadWords, "12345678")
	if err != nil {
		t.Fatal(err)
	}
	c := scriptConn(frame)
	got, rerr := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", 0, model.TypeUint16)))
	if rerr == nil {
		t.Fatal("字数不符应报错")
	}
	if driver.KindOf(rerr) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(rerr))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填错误样本: %+v", got)
	}
}

func TestReadWordDecodeError(t *testing.T) {
	// 字数对上（1 字 = 4 字符）但含非十六进制：DecodeWords 失败 → 协议错。
	frame, err := faconcodec.BuildResponse(1, faconcodec.CmdReadWords, "ZZZZ")
	if err != nil {
		t.Fatal(err)
	}
	c := scriptConn(frame)
	got, rerr := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", 0, model.TypeUint16)))
	if rerr == nil {
		t.Fatal("非十六进制应答应报错")
	}
	if driver.KindOf(rerr) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(rerr))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填错误样本: %+v", got)
	}
}

func TestReadErrorCodeMapsToAddress(t *testing.T) {
	// 应答错误码 'A'（非法地址）→ 地址类，质量码 address_error。
	frame, err := faconcodec.BuildErrorResponse(1, faconcodec.CmdReadWords, 'A')
	if err != nil {
		t.Fatal(err)
	}
	c := scriptConn(frame)
	got, rerr := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", 0, model.TypeUint16)))
	if rerr == nil {
		t.Fatal("错误码应答应报错")
	}
	if driver.KindOf(rerr) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(rerr))
	}
	if len(got) != 1 {
		t.Fatalf("got %d samples", len(got))
	}
	if got[0].Quality != model.QualityAddressError {
		t.Fatalf("quality = %v, want address_error", got[0].Quality)
	}
}

func TestReadChecksumErrorRetryable(t *testing.T) {
	frame, err := faconcodec.BuildResponse(1, faconcodec.CmdReadWords, "1234")
	if err != nil {
		t.Fatal(err)
	}
	// 破坏 LRC（倒数第二个字节，最后一个字节是 ETX）。
	frame[len(frame)-2] ^= 0x01
	c := scriptConn(frame)
	_, rerr := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", 0, model.TypeUint16)))
	if rerr == nil {
		t.Fatal("坏 LRC 应报错")
	}
	if driver.KindOf(rerr) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(rerr))
	}
	if !driver.IsRetryable(rerr) {
		t.Fatal("LRC 错应可重试")
	}
}

func TestReadStationMismatch(t *testing.T) {
	// 应答站号 2，连接站号 1：必须报协议错（总线上有两台同站号 PLC）。
	frame, err := faconcodec.BuildResponse(2, faconcodec.CmdReadWords, "1234")
	if err != nil {
		t.Fatal(err)
	}
	c := scriptConn(frame)
	_, rerr := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", 0, model.TypeUint16)))
	if rerr == nil {
		t.Fatal("站号不符应报错")
	}
	if driver.KindOf(rerr) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(rerr))
	}
}

func TestReadEchoMismatch(t *testing.T) {
	// 请求命令 46，应答回显 44：命令码对不上，必须报协议错。
	frame, err := faconcodec.BuildResponse(1, faconcodec.CmdReadBits, "1")
	if err != nil {
		t.Fatal(err)
	}
	c := scriptConn(frame)
	_, rerr := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", 0, model.TypeUint16)))
	if rerr == nil {
		t.Fatal("命令回显不符应报错")
	}
	if driver.KindOf(rerr) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(rerr))
	}
}

func TestReadBitResponseShort(t *testing.T) {
	// 位读请求 4 点，应答只回 2 位：len(bits) < count，必须报协议错。
	frame, err := faconcodec.BuildResponse(1, faconcodec.CmdReadBits, "10")
	if err != nil {
		t.Fatal(err)
	}
	c := scriptConn(frame)
	got, rerr := c.Read(context.Background(), readSpan(
		bitPoint("a", "m", 0),
		bitPoint("b", "m", 1),
		bitPoint("c", "m", 2),
		bitPoint("d", "m", 3),
	))
	if rerr == nil {
		t.Fatal("位串不足应报错")
	}
	if driver.KindOf(rerr) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(rerr))
	}
	if len(got) != 4 {
		t.Fatalf("got %d samples, want 4", len(got))
	}
	for _, s := range got {
		if s.Err == nil {
			t.Fatalf("%s 应失败", s.PointID)
		}
	}
}

func TestReadBitDecodeError(t *testing.T) {
	// 位读应答含非 0/1 字符 → DecodeBits 失败 → 协议错。
	frame, err := faconcodec.BuildResponse(1, faconcodec.CmdReadBits, "1X10")
	if err != nil {
		t.Fatal(err)
	}
	c := scriptConn(frame)
	_, rerr := c.Read(context.Background(), readSpan(
		bitPoint("a", "m", 0),
		bitPoint("b", "m", 1),
		bitPoint("c", "m", 2),
		bitPoint("d", "m", 3),
	))
	if rerr == nil {
		t.Fatal("非法位字符应报错")
	}
	if driver.KindOf(rerr) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(rerr))
	}
}

// ---------------------------------------------------------------------------
// 写：本地闸门与被拒绝的种类
// ---------------------------------------------------------------------------

func TestWriteTooManyWords(t *testing.T) {
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "w",
		DataType: model.TypeUint16,
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 65, Bit: -1},
		Value:    model.NumValue(model.TypeUint16, 1),
	}})
	if err == nil {
		t.Fatal("单帧超过 64 字应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if res[0].OK {
		t.Fatalf("不应成功: %+v", res[0])
	}
}

func TestWriteNegativeWordOffset(t *testing.T) {
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "w",
		DataType: model.TypeUint16,
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: -1, Bit: -1},
		Value:    model.NumValue(model.TypeUint16, 1),
	}})
	if err == nil {
		t.Fatal("负字地址写应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if res[0].OK {
		t.Fatalf("不应成功: %+v", res[0])
	}
}

// ---------------------------------------------------------------------------
// 纯函数单元断言
// ---------------------------------------------------------------------------

func TestPointWords(t *testing.T) {
	cases := []struct {
		p    driver.PointRef
		want int
	}{
		{driver.PointRef{DataType: model.TypeBool}, 1},
		{driver.PointRef{DataType: model.TypeUint16, Length: 3}, 3},
		{driver.PointRef{DataType: model.TypeFloat32}, 2}, // Registers()=2
		{driver.PointRef{DataType: model.TypeUint16}, 1},
	}
	for _, tc := range cases {
		if got := pointWords(tc.p); got != tc.want {
			t.Fatalf("pointWords(%+v) = %d, want %d", tc.p, got, tc.want)
		}
	}
}

func TestReqWords(t *testing.T) {
	cases := []struct {
		r    driver.WriteRequest
		want int
	}{
		{driver.WriteRequest{Address: model.Address{Length: 4}, DataType: model.TypeUint16}, 4},
		{driver.WriteRequest{DataType: model.TypeFloat64}, 4}, // Registers()=4
		{driver.WriteRequest{DataType: model.TypeUint16}, 1},
	}
	for _, tc := range cases {
		if got := reqWords(tc.r); got != tc.want {
			t.Fatalf("reqWords(%+v) = %d, want %d", tc.r, got, tc.want)
		}
	}
}

func TestDecodePointWindowOutOfRange(t *testing.T) {
	area, _ := faconcodec.Lookup("d")
	p := wordPoint("a", "d", 0, model.TypeUint16)
	// byteOff 越过数据窗口 → 内部错，不 panic。
	if _, err := decodePoint(area, p, 10, []byte{0, 1}); err == nil {
		t.Fatal("窗口越界应报错")
	} else if driver.KindOf(err) != driver.ErrInternal {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestDecodePointBoolBitInvalid(t *testing.T) {
	area, _ := faconcodec.Lookup("d")
	p := driver.PointRef{ID: "b", DataType: model.TypeBool,
		Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: 99}}
	if _, err := decodePoint(area, p, 0, []byte{0, 1}); err == nil {
		t.Fatal("bit>15 应报错")
	} else if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestAreaOfNameUnknown(t *testing.T) {
	c := &conn{devID: "plc"}
	// 无点位 ID。
	if _, err := c.areaOfName("read", "zzz", ""); err == nil {
		t.Fatal("未知区应报错")
	} else if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	// 有点位 ID：错误信息应点名该点位。
	_, err := c.areaOfName("read", "zzz", "p1")
	if err == nil || !contains(err.Error(), "p1") {
		t.Fatalf("错误应点名点位: %v", err)
	}
}

func TestCheckStationBroadcast(t *testing.T) {
	c := &conn{devID: "plc", station: faconcodec.Broadcast}
	resp := faconcodec.Response{Station: 1}
	err := c.checkStation(resp, "read")
	if err == nil {
		t.Fatal("广播请求收到应答应报错")
	}
	if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	// 必须明确点出「广播不应收到应答」，而不是笼统的站号不符。
	if !contains(err.Error(), "broadcast") {
		t.Fatalf("错误应点明广播: %v", err)
	}
}

func TestCheckStationMatchAndMismatch(t *testing.T) {
	c := &conn{devID: "plc", station: 1}
	if err := c.checkStation(faconcodec.Response{Station: 1}, "read"); err != nil {
		t.Fatalf("站号匹配不应报错: %v", err)
	}
	if err := c.checkStation(faconcodec.Response{Station: 2}, "read"); err == nil {
		t.Fatal("站号不符应报错")
	}
}

func TestCheckEcho(t *testing.T) {
	c := &conn{devID: "plc"}
	// 帧不足 5 字节：无从比对，放行。
	if err := c.checkEcho([]byte{0x02}, faconcodec.Response{Cmd: "46"}, "read"); err != nil {
		t.Fatalf("短帧应放行: %v", err)
	}
	// 命令码相符。
	frame := []byte{0x02, '0', '1', '4', '6'}
	if err := c.checkEcho(frame, faconcodec.Response{Cmd: "46"}, "read"); err != nil {
		t.Fatalf("命令相符应放行: %v", err)
	}
	// 命令码不符。
	if err := c.checkEcho(frame, faconcodec.Response{Cmd: "44"}, "read"); err == nil {
		t.Fatal("命令不符应报错")
	}
}

func TestReadErrorClassification(t *testing.T) {
	c := &conn{devID: "plc"}
	// ctx 已取消 → timeout。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.readError("read", io.EOF, ctx); driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("ctx 取消 kind = %v", driver.KindOf(err))
	}
	// 超时错误 → timeout。
	if err := c.readError("read", fakeTimeout{}, context.Background()); driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("超时 kind = %v", driver.KindOf(err))
	}
	// 其它错误 → disconnected。
	if err := c.readError("read", io.EOF, context.Background()); driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("EOF kind = %v", driver.KindOf(err))
	}
}

type fakeTimeout struct{}

func (fakeTimeout) Error() string { return "i/o timeout" }
func (fakeTimeout) Timeout() bool { return true }

func TestIsTimeout(t *testing.T) {
	if !isTimeout(context.DeadlineExceeded) {
		t.Fatal("DeadlineExceeded 应判超时")
	}
	if !isTimeout(fakeTimeout{}) {
		t.Fatal("Timeout() 错误应判超时")
	}
	if !isTimeout(errors.New("dial timeout")) {
		t.Fatal("含 timeout 文案应判超时")
	}
	if isTimeout(errors.New("connection refused")) {
		t.Fatal("非超时错误不应判超时")
	}
}

func TestQualityOf(t *testing.T) {
	cases := []struct {
		err  error
		want model.Quality
	}{
		{&faconcodec.ErrorCode{Code: 'A'}, model.QualityAddressError},
		{&faconcodec.ErrorCode{Code: '2'}, model.QualityAddressError},
		{&faconcodec.ErrorCode{Code: '4'}, model.QualityAddressError},
		{&faconcodec.ErrorCode{Code: '9'}, model.QualityBad},
		{driver.E(driver.ErrTimeout, "read", "plc", "x", true, nil), model.QualityTimeout},
		{driver.E(driver.ErrAddress, "read", "plc", "x", false, nil), model.QualityAddressError},
		{driver.E(driver.ErrDisconnected, "read", "plc", "x", true, nil), model.QualityCommError},
		{driver.E(driver.ErrPermission, "read", "plc", "x", false, nil), model.QualityBad},
		{errors.New("plain"), model.QualityBad},
	}
	for _, tc := range cases {
		if got := qualityOf(tc.err); got != tc.want {
			t.Fatalf("qualityOf(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestDeadlineDefault(t *testing.T) {
	c := &conn{timeout: 0}
	if got := c.deadline(); got != 3*time.Second {
		t.Fatalf("缺省截止 = %v, want 3s", got)
	}
	c.timeout = 500 * time.Millisecond
	if got := c.deadline(); got != 500*time.Millisecond {
		t.Fatalf("显式截止 = %v", got)
	}
}

// contains 是 strings.Contains 的短封装（避免为本文件单引入 strings 造成歧义）。
func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// 建链/探活的剩余分支
// ---------------------------------------------------------------------------

func TestNewWithSerial(t *testing.T) {
	// 注入式构造函数：必须真的把传入的串口打开器存进驱动，否则「测试注入」会
	// 静默退化成用真实串口。
	op := func(transport.SerialConfig) (transport.Stream, error) { return nil, nil }
	d := NewWithSerial(op)
	if d == nil || d.Meta().ID != "facon" {
		t.Fatalf("NewWithSerial 返回无效驱动")
	}
	if d.serial == nil {
		t.Fatal("NewWithSerial 应保留注入的串口打开器")
	}
}

func TestOpenRejectsInvalidStation(t *testing.T) {
	// 站号 0xFF 超出 FACON 的 01..FE：Open 必须在建链前拒绝。用真实可连的从站，
	// 这样「跳过站号校验」就会真的建链成功，测试才能区分。
	srv := startSim(t, 1)
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "facon",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "plc", ChannelID: "ch", Enabled: true,
			Interval: model.Duration(time.Second), UnitID: 0xFF},
	})
	if err == nil {
		t.Fatal("越界站号应在 Open 被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestOpenRejectsBadOptions(t *testing.T) {
	srv := startSim(t, 1)
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "facon",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "plc", ChannelID: "ch", Enabled: true,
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

func TestProbeClosedConn(t *testing.T) {
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	_ = c.Close()
	if err := c.Probe(context.Background()); err == nil {
		t.Fatal("已关闭连接的 probe 应报错")
	} else if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

// ---------------------------------------------------------------------------
// Read：可取消上下文、空 span、点表局部错误
// ---------------------------------------------------------------------------

func TestReadCanceledContextMarksRemaining(t *testing.T) {
	// ctx 在进入读循环前已取消：所有 span 的点位都应被标失败，且整轮报超时，
	// 绝不能干脆返回空结果——那会让调用方以为「本轮没点位」而不是「被取消」。
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "s1", Points: []driver.PointRef{wordPoint("a", "d", 0, model.TypeUint16)}},
		{ID: "s2", Points: []driver.PointRef{wordPoint("b", "d", 1, model.TypeUint16)}},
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
			t.Fatalf("%s 应失败", s.PointID)
		}
	}
}

func TestReadEmptyPointSpan(t *testing.T) {
	// 空点位的 span：既不报错也不产生样本；Read 不应把它当成「全员失败」。
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "empty"}})
	if err != nil {
		t.Fatalf("空点位 span 不应报错: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("空点位 span 不应产生样本: %+v", got)
	}
}

func TestReadSecondPointUnknownArea(t *testing.T) {
	// 首点合法、第二点区名未知：areaOf 在遍历点表时就要报地址错，
	// 不能带着未知区去发帧。
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", 0, model.TypeUint16),
		wordPoint("bad", "zzz", 0, model.TypeUint16),
	))
	if err == nil {
		t.Fatal("未知区应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 2 {
		t.Fatalf("应回填两个错误样本: %+v", got)
	}
	for _, s := range got {
		if s.Err == nil {
			t.Fatalf("%s 应失败", s.PointID)
		}
	}
}

func TestReadBitNegativeOffsetBuildError(t *testing.T) {
	// 位区点号不能为负：BuildReadBits 在本地拒绝，且该 chunk 的每个点都回填错误。
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), readSpan(driver.PointRef{
		ID: "b", DataType: model.TypeBool,
		Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: -1, Bit: -1},
	}))
	if err == nil {
		t.Fatal("负点号位读应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填一个错误样本: %+v", got)
	}
}

func TestReadBitExchangeError(t *testing.T) {
	// 链路在读位时断掉：readBitSpan 必须把该 chunk 的点位标失败并立即返回链路错。
	c := scriptedConn(&scriptedLink{respond: func([]byte) []byte { return nil }})
	got, err := c.Read(context.Background(), readSpan(
		bitPoint("a", "m", 0),
	))
	if err == nil {
		t.Fatal("位读链路失败应报错")
	}
	if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填一个错误样本: %+v", got)
	}
}

func TestReadBitPartialLinkFailureKeepsEarlierPoints(t *testing.T) {
	// 两个不连续的位点各自成段：第一段读成功、第二段断链。第一段已经读到的
	// 好点必须保留为 good，不能因为后面断线就把整轮所有点一起标坏。
	good, err := faconcodec.BuildResponse(1, faconcodec.CmdReadBits, "1")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	sl := &scriptedLink{respond: func([]byte) []byte {
		calls++
		if calls == 1 {
			return good
		}
		return nil // 第二次写后无应答 → EOF
	}}
	c := scriptedConn(sl)
	got, rerr := c.Read(context.Background(), readSpan(
		bitPoint("a", "m", 0),
		bitPoint("b", "m", 100),
	))
	if rerr != nil {
		t.Fatalf("部分成功不应上抛整轮错误: %v", rerr)
	}
	if len(got) != 2 {
		t.Fatalf("got %d samples, want 2", len(got))
	}
	if got[0].PointID != "a" || got[0].Err != nil || got[0].Quality != model.QualityGood {
		t.Fatalf("第一段好点被连坐: %+v", got[0])
	}
	if !got[0].Value.Bool {
		t.Fatalf("m0 应为 true")
	}
	if got[1].PointID != "b" || got[1].Err == nil || !driver.IsLinkFailure(got[1].Err) {
		t.Fatalf("第二段点应带链路错: %+v", got[1])
	}
}

func TestReadBitErrorCodeContinues(t *testing.T) {
	// 位读收到错误码应答（地址错），不是链路错：该 chunk 标失败后应继续，
	// 而不是像链路断线那样整轮中止。
	frame, err := faconcodec.BuildErrorResponse(1, faconcodec.CmdReadBits, 'A')
	if err != nil {
		t.Fatal(err)
	}
	c := scriptConn(frame)
	got, rerr := c.Read(context.Background(), readSpan(
		bitPoint("a", "m", 0),
	))
	if rerr == nil {
		t.Fatal("错误码应答应报错")
	}
	if driver.KindOf(rerr) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(rerr))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填一个错误样本: %+v", got)
	}
}

func TestReadWordsBuildError(t *testing.T) {
	// readWords 是内部函数，负数起始地址必须被 BuildReadWords 拦下并归为地址错。
	area, _ := faconcodec.Lookup("d")
	c := scriptedConn(&scriptedLink{respond: func([]byte) []byte { return nil }})
	if _, err := c.readWords(context.Background(), area, -1, 1, "read"); err == nil {
		t.Fatal("负字地址应报错")
	} else if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadDecodeTypeTooWide(t *testing.T) {
	// 点位声明为 int64 却只占 1 字（Length=1）：解码窗口 2 字节 < 8，value.Decode
	// 会报「need 8 bytes」，驱动必须把它变成该点位的协议错，而不是 panic。
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), readSpan(driver.PointRef{
		ID: "x", DataType: model.TypeInt64, Length: 1,
		Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
	}))
	if err == nil {
		t.Fatal("字节数不足的解码应报错")
	}
	if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填一个错误样本: %+v", got)
	}
}

func TestReadMultiFrameLinkFailureLeavesLaterFrameUnattempted(t *testing.T) {
	// d0 与 d99 → 两个 64 字帧。链路在第一帧就断掉，第二帧根本没发。
	// 位于第二帧的 d99 必须被标失败（不能因为「没人读它」就当它好）。
	srv := startSim(t, 1)
	p := newKillProxy(t, srv.Addr())
	c := openConn(t, p.addr(), 1)
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	p.kill()
	got, err := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", 0, model.TypeUint16),
		wordPoint("b", "d", 99, model.TypeUint16),
	))
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("多帧链路失败应上抛: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d samples, want 2", len(got))
	}
	for _, s := range got {
		if s.Err == nil {
			t.Fatalf("%s 应失败", s.PointID)
		}
	}
}

// ---------------------------------------------------------------------------
// Write：可取消上下文、点表/类型错误、链路错误
// ---------------------------------------------------------------------------

func TestWriteCanceledContext(t *testing.T) {
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := c.Write(ctx, []driver.WriteRequest{
		{PointID: "a", DataType: model.TypeUint16,
			Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
			Value:   model.NumValue(model.TypeUint16, 1)},
		{PointID: "b", DataType: model.TypeUint16,
			Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 1, Bit: -1},
			Value:   model.NumValue(model.TypeUint16, 2)},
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

func TestWriteUnknownArea(t *testing.T) {
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "w",
		DataType: model.TypeUint16,
		Address:  model.Address{Kind: model.AddressRegister, Area: "zzz", Offset: 0, Bit: -1},
		Value:    model.NumValue(model.TypeUint16, 1),
	}})
	if err == nil {
		t.Fatal("未知区写应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("应回填一个失败结果: %+v", res)
	}
}

func TestWriteBitNegativeOffsetBuildError(t *testing.T) {
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "b",
		DataType: model.TypeBool,
		Address:  model.Address{Kind: model.AddressRegister, Area: "m", Offset: -1, Bit: -1},
		Value:    model.BoolValue(true),
	}})
	if err == nil {
		t.Fatal("负点号位写应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("应回填一个失败结果: %+v", res)
	}
}

func TestWriteBitExchangeError(t *testing.T) {
	c := scriptedConn(&scriptedLink{respond: func([]byte) []byte { return nil }})
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "b",
		DataType: model.TypeBool,
		Address:  model.Address{Kind: model.AddressRegister, Area: "m", Offset: 3, Bit: -1},
		Value:    model.BoolValue(true),
	}})
	if err == nil {
		t.Fatal("位写链路失败应报错")
	}
	if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("应回填一个失败结果: %+v", res)
	}
}

func TestWriteUnsupportedEncodeType(t *testing.T) {
	// string 没有定长写编码：必须归为「不支持」，且不能误判成越界。
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "s",
		DataType: model.TypeString,
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		Value:    model.TextValue(model.TypeString, "abc"),
	}})
	if err == nil {
		t.Fatal("字符串写应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("应回填一个失败结果: %+v", res)
	}
}

func TestReqWordsFallback(t *testing.T) {
	// 无 Length、Registers()==0 的类型按 1 字处理。
	if got := reqWords(driver.WriteRequest{DataType: model.TypeString}); got != 1 {
		t.Fatalf("reqWords = %d, want 1", got)
	}
	if got := reqWords(driver.WriteRequest{DataType: model.TypeBool}); got != 1 {
		t.Fatalf("reqWords(bool) = %d, want 1", got)
	}
}

func TestPointWordsFallback(t *testing.T) {
	if got := pointWords(driver.PointRef{DataType: model.TypeString}); got != 1 {
		t.Fatalf("pointWords = %d, want 1", got)
	}
	if got := pointWords(driver.PointRef{DataType: model.TypeBool}); got != 1 {
		t.Fatalf("pointWords(bool) = %d, want 1", got)
	}
}

// ---------------------------------------------------------------------------
// exchange / classify 剩余分支
// ---------------------------------------------------------------------------

func TestExchangeGapContextCanceled(t *testing.T) {
	// 配了帧间静默、ctx 在静默期内取消：exchange 必须立刻返回超时，不能等满 gap。
	c := &conn{
		link:    &scriptedLink{respond: func([]byte) []byte { return nil }},
		station: 1, devID: "plc", opt: Options{Gap: time.Second},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.exchange(ctx, []byte{0x02}, "read"); err == nil {
		t.Fatal("静默期取消应报错")
	} else if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

// deadlineLink 记录 exchange 设到链路上的截止时间。
type deadlineLink struct {
	scriptedLink
	dlmu sync.Mutex
	dl   time.Time
}

func (l *deadlineLink) SetDeadline(t time.Time) error {
	l.dlmu.Lock()
	l.dl = t
	l.dlmu.Unlock()
	return nil
}

func TestExchangeUsesContextDeadline(t *testing.T) {
	// ctx 带截止时间：exchange 必须把「这个」截止时间设到链路上，而不是自己另算
	// 一个默认值——否则上层为整轮设的预算会被单帧悄悄覆盖。
	area, _ := faconcodec.Lookup("d")
	req, err := faconcodec.BuildReadWords(1, area, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := faconcodec.BuildResponse(1, faconcodec.CmdReadWords, "0007")
	if err != nil {
		t.Fatal(err)
	}
	l := &deadlineLink{scriptedLink: scriptedLink{respond: func([]byte) []byte { return resp }}}
	c := &conn{link: l, station: 1, devID: "plc"}
	want := time.Now().Add(5 * time.Second).Truncate(time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), want)
	defer cancel()
	if _, err := c.exchange(ctx, req, "read"); err != nil {
		t.Fatalf("exchange: %v", err)
	}
	l.dlmu.Lock()
	got := l.dl
	l.dlmu.Unlock()
	if !got.Equal(want) {
		t.Fatalf("SetDeadline = %v, want ctx deadline %v", got, want)
	}
}

func TestReadWithDeadlineContext(t *testing.T) {
	// ctx 带截止时间时，exchange 应把该截止时间设到链路上（而不是用驱动默认）。
	srv := startSim(t, 1)
	srv.SetWord("d", 0, 0x0007)
	c := openConn(t, srv.Addr(), 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := c.Read(ctx, readSpan(wordPoint("a", "d", 0, model.TypeUint16)))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got[0].Err != nil || got[0].Value.Num != 0x0007 {
		t.Fatalf("d0 = %+v", got[0])
	}
}

func TestClassifyCode4Unsupported(t *testing.T) {
	c := &conn{devID: "plc"}
	err := c.classify("read", &faconcodec.ErrorCode{Code: '4'})
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if driver.IsRetryable(err) {
		t.Fatal("命令不能执行不应可重试")
	}
}

func TestClassifyUnknownErrorCode(t *testing.T) {
	c := &conn{devID: "plc"}
	err := c.classify("read", &faconcodec.ErrorCode{Code: 'Z'})
	if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestClassifyPlainError(t *testing.T) {
	c := &conn{devID: "plc"}
	err := c.classify("read", errors.New("boom"))
	if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if !driver.IsRetryable(err) {
		t.Fatal("普通协议错默认可重试")
	}
}
