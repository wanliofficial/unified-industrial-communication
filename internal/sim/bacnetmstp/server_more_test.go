package bacnetmstp

// 本文件补齐 server.go 的覆盖率缺口。既有测试覆盖了对象表、MAC 校验、自增、
// 帧角色、分段拒绝、写路径主分支、读错误路径与驱动联调；缺的是另一半：
//
//  1. 纯函数 coerce（25%）/encode（43%）/clone（50%）的各类型分支——直接单测；
//  2. Value 的各存储类型分支、setProp(nil)、SetBinary(true)、建站监听失败；
//  3. handleFrame 的纯上送/测试应答/坏 NPDU 静默、数组下标有效读；
//  4. readFrame 的假 preamble 重同步（UnreadByte）。

import (
	"bufio"
	"bytes"
	"math"
	"net"
	"testing"
	"time"

	bacnetcodec "uic/internal/codec/bacnet"
)

func startMSTP(t *testing.T) *Server {
	t.Helper()
	srv, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.DisableAutoIncrement()
	return srv
}

// -------------------------------------------------------------------------
// clone / encode
// -------------------------------------------------------------------------

func TestPropClone(t *testing.T) {
	var nilP *prop
	if nilP.clone() != nil {
		t.Fatal("clone(nil) must be nil")
	}
	orig := &prop{tag: bacnetcodec.AppOctetString, bytes: []byte{1, 2},
		arr: []*prop{{tag: bacnetcodec.AppUnsigned, u: 7}}}
	c := orig.clone()
	c.bytes[0] = 9
	c.arr[0].u = 99
	if orig.bytes[0] != 1 || orig.arr[0].u != 7 {
		t.Fatal("clone must deep-copy bytes and arr")
	}
}

func TestPropEncode(t *testing.T) {
	cases := []struct {
		name string
		p    *prop
	}{
		{"null", &prop{tag: bacnetcodec.AppNull}},
		{"boolean", &prop{tag: bacnetcodec.AppBoolean, boolean: true}},
		{"string", &prop{tag: bacnetcodec.AppCharacterStr, text: "hi"}},
		{"octet", &prop{tag: bacnetcodec.AppOctetString, bytes: []byte{1}}},
		{"bit", &prop{tag: bacnetcodec.AppBitString, bytes: []byte{0x0F}}},
		{"real", &prop{tag: bacnetcodec.AppReal, f: 1.5}},
		{"double", &prop{tag: bacnetcodec.AppDouble, f: 2.5}},
		{"unsigned", &prop{tag: bacnetcodec.AppUnsigned, u: 42}},
	}
	for _, tc := range cases {
		b, err := tc.p.encode()
		if err != nil || len(b) == 0 {
			t.Errorf("%s encode = % x err=%v", tc.name, b, err)
		}
	}
	// NaN 实数编码必须报错。
	if _, err := (&prop{tag: bacnetcodec.AppReal, f: math.NaN()}).encode(); err == nil {
		t.Fatal("NaN real must fail to encode")
	}
}

// -------------------------------------------------------------------------
// coerce：目标类型 × 源类型
// -------------------------------------------------------------------------

func TestCoerce(t *testing.T) {
	real := &prop{tag: bacnetcodec.AppReal}
	uint := &prop{tag: bacnetcodec.AppUnsigned}
	boolP := &prop{tag: bacnetcodec.AppBoolean}
	str := &prop{tag: bacnetcodec.AppCharacterStr}
	oct := &prop{tag: bacnetcodec.AppOctetString}
	null := &prop{tag: bacnetcodec.AppNull}

	// 目标实数。
	if out, err := coerce(real, bacnetcodec.AppReal, 0, 3.5, nil, false); err != nil || out.f != 3.5 {
		t.Fatalf("real<-real: %v %v", out, err)
	}
	if out, err := coerce(real, bacnetcodec.AppUnsigned, 9, 0, nil, false); err != nil || out.f != 9 {
		t.Fatalf("real<-unsigned: %v %v", out, err)
	}
	negThree := int64(-3)
	if out, err := coerce(real, bacnetcodec.AppSigned, uint64(negThree), 0, nil, false); err != nil || out.f != -3 {
		t.Fatalf("real<-signed: %v %v", out, err)
	}
	if _, err := coerce(real, bacnetcodec.AppBoolean, 0, 0, nil, true); err == nil {
		t.Fatal("real<-boolean must fail")
	}
	// 目标整数。
	if out, err := coerce(uint, bacnetcodec.AppUnsigned, 5, 0, nil, false); err != nil || out.u != 5 {
		t.Fatalf("uint<-unsigned: %v %v", out, err)
	}
	if out, err := coerce(uint, bacnetcodec.AppBoolean, 0, 0, nil, true); err != nil || out.u != 1 {
		t.Fatalf("uint<-boolean true: %v %v", out, err)
	}
	if out, err := coerce(uint, bacnetcodec.AppBoolean, 0, 0, nil, false); err != nil || out.u != 0 {
		t.Fatalf("uint<-boolean false: %v %v", out, err)
	}
	if _, err := coerce(uint, bacnetcodec.AppReal, 0, 1.5, nil, false); err == nil {
		t.Fatal("uint<-real must fail")
	}
	negInt := int64(-7)
	if out, err := coerce(uint, bacnetcodec.AppSigned, uint64(negInt), 0, nil, false); err != nil || out.u != uint64(negInt) {
		t.Fatalf("uint<-signed: %v %v", out, err)
	}
	// 目标布尔。
	if out, err := coerce(boolP, bacnetcodec.AppBoolean, 0, 0, nil, true); err != nil || !out.boolean {
		t.Fatalf("bool<-bool: %v %v", out, err)
	}
	if out, err := coerce(boolP, bacnetcodec.AppUnsigned, 3, 0, nil, false); err != nil || !out.boolean {
		t.Fatalf("bool<-unsigned: %v %v", out, err)
	}
	if _, err := coerce(boolP, bacnetcodec.AppReal, 0, 1.5, nil, false); err == nil {
		t.Fatal("bool<-real must fail")
	}
	// 目标字符串。
	if out, err := coerce(str, bacnetcodec.AppCharacterStr, 0, 0, []byte("ok"), false); err != nil || out.text != "ok" {
		t.Fatalf("str<-str: %v %v", out, err)
	}
	if _, err := coerce(str, bacnetcodec.AppUnsigned, 1, 0, nil, false); err == nil {
		t.Fatal("str<-unsigned must fail")
	}
	// 目标 octet-string。
	if out, err := coerce(oct, bacnetcodec.AppOctetString, 0, 0, []byte{9}, false); err != nil || out.bytes[0] != 9 {
		t.Fatalf("oct<-oct: %v %v", out, err)
	}
	if _, err := coerce(oct, bacnetcodec.AppUnsigned, 1, 0, nil, false); err == nil {
		t.Fatal("oct<-unsigned must fail")
	}
	// 目标 null。
	if _, err := coerce(null, bacnetcodec.AppNull, 0, 0, nil, false); err != nil {
		t.Fatalf("null<-null: %v", err)
	}
	if _, err := coerce(null, bacnetcodec.AppUnsigned, 1, 0, nil, false); err == nil {
		t.Fatal("null<-unsigned must fail")
	}
	// 不支持的目标类型。
	if _, err := coerce(&prop{tag: 0xFF}, bacnetcodec.AppUnsigned, 1, 0, nil, false); err == nil {
		t.Fatal("unsupported target tag must fail")
	}
}

// -------------------------------------------------------------------------
// Value / setProp / SetBinary / 建站
// -------------------------------------------------------------------------

func TestValueBranches(t *testing.T) {
	srv := startMSTP(t)
	_ = srv.SetValue("analog-value", 9, "present-value", true)
	if v, ok := srv.Value("analog-value", 9, "present-value"); !ok || v != true {
		t.Fatalf("bool value = %v %v", v, ok)
	}
	_ = srv.SetValue("analog-value", 9, "present-value", []byte{7})
	if v, ok := srv.Value("analog-value", 9, "present-value"); !ok || !bytes.Equal(v.([]byte), []byte{7}) {
		t.Fatalf("bytes value = %v %v", v, ok)
	}
	_ = srv.SetValue("analog-value", 9, "present-value", 1.25)
	if v, ok := srv.Value("analog-value", 9, "present-value"); !ok || v != 1.25 {
		t.Fatalf("real value = %v %v", v, ok)
	}
	if _, ok := srv.Value("no-such", 1, "present-value"); ok {
		t.Fatal("unknown object type must return false")
	}
	if _, ok := srv.Value("analog-value", 1, "no-such"); ok {
		t.Fatal("unknown property must return false")
	}
	if _, ok := srv.Value("analog-value", 999, "present-value"); ok {
		t.Fatal("missing instance must return false")
	}
}

func TestSetPropNilAndBinaryTrue(t *testing.T) {
	srv := startMSTP(t)
	if err := srv.setProp(bacnetcodec.ObjectAnalogValue, 1, bacnetcodec.PropPresentValue, nil); err == nil {
		t.Fatal("setProp(nil) must fail")
	}
	if err := srv.SetBinary(1, true); err != nil {
		t.Fatalf("SetBinary: %v", err)
	}
	if v, _ := srv.Value("binary-input", 1, "present-value"); v != uint64(1) {
		t.Fatalf("BI-1 = %v, want 1", v)
	}
}

func TestNewServerListenError(t *testing.T) {
	if s, err := NewServerWithOptions(Options{Addr: "127.0.0.1:-1"}); err == nil {
		_ = s.Close()
		t.Fatal("invalid listen address must fail")
	}
}

// -------------------------------------------------------------------------
// handleFrame / readProperty / readFrame
// -------------------------------------------------------------------------

func TestHandleFrameSilentTypes(t *testing.T) {
	srv := startMSTP(t)
	// 纯上送 / 测试应答 / 未知类型都静默。
	for _, typ := range []byte{bacnetcodec.FrameDataNotExpectingReply, bacnetcodec.FrameTestResponse, 0x7F} {
		if got := srv.handleFrame(bacnetcodec.MSTPFrame{Type: typ, Dest: 128, Src: 0}); got != nil {
			t.Fatalf("type %d answered: %+v", typ, got)
		}
	}
	// 坏 NPDU 的 DataExpectingReply 静默。
	if got := srv.handleFrame(bacnetcodec.MSTPFrame{
		Type: bacnetcodec.FrameDataExpectingReply, Dest: 128, Src: 0, Data: []byte{0x00},
	}); got != nil {
		t.Fatalf("bad NPDU answered: %+v", got)
	}
}

func TestReadPropertyValidArrayIndex(t *testing.T) {
	srv := startMSTP(t)
	req, err := bacnetcodec.ReadPropertyRequest(1, bacnetcodec.ObjectAnalogValue, 2,
		bacnetcodec.PropPriorityArray, 1)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	resp := srv.handleAPDU(req)
	if len(resp) == 0 || resp[0]&0xF0 == 0x50 {
		t.Fatalf("valid array index read returned error: % X", resp)
	}
}

func TestReadFramePreambleResync(t *testing.T) {
	frame := bacnetcodec.MSTPFrame{Type: bacnetcodec.FrameDataExpectingReply, Dest: 128, Src: 0,
		Data: []byte{0x01, 0x04, 0x00, 0x0C}}
	wire, err := bacnetcodec.BuildMSTPFrame(frame)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	// 前置一个 0x55：读到 0x55 0x55 时第二字节不是 0xFF 但仍是 preamble1，
	// 必须 UnreadByte 重扫，随后才能认出真帧。
	stream := append([]byte{bacnetcodec.MSTPPreamble1}, wire...)
	br := bufio.NewReader(bytes.NewReader(stream))
	got, err := readFrame(br)
	if err != nil {
		t.Fatalf("readFrame: %v", err)
	}
	if got.Dest != 128 || got.Type != frame.Type {
		t.Fatalf("frame = %+v", got)
	}
}

func TestNewServerDefaultAddr(t *testing.T) {
	srv, err := NewServerWithOptions(Options{AutoIncrement: false})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer srv.Close()
	if srv.Addr() == "" {
		t.Fatal("empty Addr option must default to a real listener")
	}
}

// 从站收到不应答的帧（令牌）后继续处理下一帧（serveConn 的 nil-resp 分支）。
func TestServeConnNilResp(t *testing.T) {
	srv := startMSTP(t)
	conn, err := net.Dial("tcp", srv.Addr())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	tok, err := bacnetcodec.BuildMSTPFrame(bacnetcodec.MSTPFrame{Type: bacnetcodec.FrameToken, Dest: 128, Src: 0})
	if err != nil {
		t.Fatalf("build token: %v", err)
	}
	if _, err := conn.Write(tok); err != nil {
		t.Fatalf("write token: %v", err)
	}
	req, err := bacnetcodec.ReadPropertyRequest(1, bacnetcodec.ObjectAnalogInput, 1, bacnetcodec.PropPresentValue, 0)
	if err != nil {
		t.Fatalf("build read: %v", err)
	}
	npdu := bacnetcodec.BuildNPDU(1, bacnetcodec.NPDUControlExpectReply, req)
	rd, err := bacnetcodec.BuildMSTPFrame(bacnetcodec.MSTPFrame{
		Type: bacnetcodec.FrameDataExpectingReply, Dest: 128, Src: 0, Data: npdu})
	if err != nil {
		t.Fatalf("build read frame: %v", err)
	}
	if _, err := conn.Write(rd); err != nil {
		t.Fatalf("write read: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	got, err := readFrame(bufio.NewReader(conn))
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if got.Type != bacnetcodec.FrameDataNotExpectingReply {
		t.Fatalf("response type = %d", got.Type)
	}
}

// DataExpectingReply 携带 unconfirmed APDU：handleAPDU 返回 nil，从站静默。
func TestHandleFrameUnconfirmedAPDU(t *testing.T) {
	srv := startMSTP(t)
	npdu := bacnetcodec.BuildNPDU(1, bacnetcodec.NPDUControlExpectReply, []byte{0x10, 0x08})
	if got := srv.handleFrame(bacnetcodec.MSTPFrame{
		Type: bacnetcodec.FrameDataExpectingReply, Dest: 128, Src: 0, Data: npdu,
	}); got != nil {
		t.Fatalf("unconfirmed APDU answered: %+v", got)
	}
}

// 读一个编码失败的属性（NaN 实数）→ Error(invalid-data-type)。
func TestReadPropertyEncodeError(t *testing.T) {
	srv := startMSTP(t)
	_ = srv.setProp(bacnetcodec.ObjectAnalogInput, 5, bacnetcodec.PropPresentValue,
		&prop{tag: bacnetcodec.AppReal, f: math.NaN()})
	req, err := bacnetcodec.ReadPropertyRequest(1, bacnetcodec.ObjectAnalogInput, 5, bacnetcodec.PropPresentValue, 0)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	resp := srv.handleAPDU(req)
	if len(resp) == 0 || resp[0]&0xF0 != 0x50 {
		t.Fatalf("NaN read must return Error: % X", resp)
	}
}

// 写路径的错误分支与有效数组下标写。
func TestWritePropertyMorePaths(t *testing.T) {
	srv := startMSTP(t)
	isError := func(apdu []byte) bool { return len(apdu) > 0 && apdu[0]&0xF0 == 0x50 }

	// 截断的写参数 → Reject（非 Error，但必须有应答）。
	if got := srv.handleAPDU([]byte{0x00, 0x00, 0x01, bacnetcodec.ServiceWriteProperty, 0x00}); got == nil {
		t.Fatal("malformed write dropped silently")
	}
	// 非法应用值编码 → Error(invalid-data-type)。
	badVal, err := bacnetcodec.WritePropertyRequest(1, bacnetcodec.ObjectAnalogValue, 2,
		bacnetcodec.PropPresentValue, 0, 0, []byte{0xFF})
	if err != nil {
		t.Fatalf("build bad-val write: %v", err)
	}
	if !isError(srv.handleAPDU(badVal)) {
		t.Fatal("bad application value must return Error")
	}
	// 向实数属性写字符串 → coerce 失败 → Error。
	strVal, _ := bacnetcodec.EncodeApplicationValue(bacnetcodec.AppCharacterStr, 0, 0, []byte("x"), false)
	strWrite, err := bacnetcodec.WritePropertyRequest(1, bacnetcodec.ObjectAnalogValue, 2,
		bacnetcodec.PropPresentValue, 0, 0, strVal)
	if err != nil {
		t.Fatalf("build str write: %v", err)
	}
	if !isError(srv.handleAPDU(strWrite)) {
		t.Fatal("string->real coerce must return Error")
	}
	// 有效数组下标写：priority-array[1] 是可写 Null，写 Null 成功。
	nullVal, _ := bacnetcodec.EncodeApplicationValue(bacnetcodec.AppNull, 0, 0, nil, false)
	arrWrite, err := bacnetcodec.WritePropertyRequest(1, bacnetcodec.ObjectAnalogValue, 2,
		bacnetcodec.PropPriorityArray, 1, 1, nullVal)
	if err != nil {
		t.Fatalf("build array write: %v", err)
	}
	resp := srv.handleAPDU(arrWrite)
	if len(resp) == 0 || resp[0]&0xF0 == 0x50 {
		t.Fatalf("valid array write returned error: % X", resp)
	}
}

// Value 对标量 Null 返回 (nil, true)。
func TestValueNullScalar(t *testing.T) {
	srv := startMSTP(t)
	_ = srv.setProp(bacnetcodec.ObjectAnalogValue, 8, bacnetcodec.PropPresentValue, &prop{tag: bacnetcodec.AppNull})
	v, ok := srv.Value("analog-value", 8, "present-value")
	if !ok || v != nil {
		t.Fatalf("null scalar = %v %v, want nil,true", v, ok)
	}
}

// 数据 CRC 错的帧被丢弃重扫，而不是当成好帧。
func TestReadFrameDataCRCError(t *testing.T) {
	frame := bacnetcodec.MSTPFrame{Type: bacnetcodec.FrameDataExpectingReply, Dest: 128, Src: 0,
		Data: []byte{0x01, 0x04, 0x00, 0x0C}}
	wire, err := bacnetcodec.BuildMSTPFrame(frame)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	wire[len(wire)-3] ^= 0xFF // 破坏一个数据字节，数据 CRC 失效
	br := bufio.NewReader(bytes.NewReader(wire))
	if _, err := readFrame(br); err == nil {
		t.Fatal("bad data CRC parsed as a frame")
	}
}

// 帧在各阶段被截断：第二 preamble 字节 / 头 / 身体读到一半 EOF，都要报错。
func TestReadFramePartialReads(t *testing.T) {
	frame := bacnetcodec.MSTPFrame{Type: bacnetcodec.FrameDataExpectingReply, Dest: 128, Src: 0,
		Data: []byte{0x01, 0x04, 0x00, 0x0C}}
	wire, err := bacnetcodec.BuildMSTPFrame(frame)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	cases := [][]byte{
		{bacnetcodec.MSTPPreamble1}, // 只有第一个 preamble 字节
		wire[:3],                    // preamble + 不完整头
		wire[:10],                   // 完整头 + 不完整身体
	}
	for i, stream := range cases {
		br := bufio.NewReader(bytes.NewReader(stream))
		if _, err := readFrame(br); err == nil {
			t.Fatalf("case %d: partial frame parsed as complete", i)
		}
	}
}
