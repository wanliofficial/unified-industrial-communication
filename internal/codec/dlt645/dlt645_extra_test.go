package dlt645

import (
	"bytes"
	"errors"
	"io"
	"math"
	"strings"
	"testing"
	"time"
)

// 本文件补「错误类型 / 帧辅助 / 报文组装 / DI 表 / Decode-Format / 值编码 /
// 分帧 Reader / 应答解析」的边界与拒绝分支。
//
// 与既有 dlt645_test.go 的分工：那边钉金帧与已修复的真实缺陷（0x33 偏移、
// 小端 BCD、符号位、日期字段序、D7 方向位等）；这边只补「从未走到过的分支」
// 与「辅助函数」。金帧仍只来自标准/独立手算，不用被测代码自证。
//
// 复用既有测试里的 memStream（静态字节流）与 mustDI，不再重复声明。

// ---------------------------------------------------------------------------
// 传输流桩
// ---------------------------------------------------------------------------

// chunkStream 每次 ReadFull 至多回 chunk 字节，且从不返回 io.ErrUnexpectedEOF。
// 用于验证 Reader 的「逐段累积」路径——真实串口按字节到达，不会一次给满。
type chunkStream struct {
	data    []byte
	pos     int
	chunk   int
	written []byte
}

func (s *chunkStream) Write(p []byte) error {
	s.written = append(s.written, p...)
	return nil
}

func (s *chunkStream) ReadFull(n int) ([]byte, error) {
	if s.pos >= len(s.data) {
		return nil, io.EOF
	}
	want := n
	if s.chunk > 0 && want > s.chunk {
		want = s.chunk
	}
	end := s.pos + want
	if end > len(s.data) {
		end = len(s.data)
	}
	out := append([]byte(nil), s.data[s.pos:end]...)
	s.pos = end
	return out, nil
}

func (s *chunkStream) Close() error { return nil }

// ---------------------------------------------------------------------------
// 错误类型
// ---------------------------------------------------------------------------

func TestSyncErrorText(t *testing.T) {
	// 带 Why：错误文本必须包含偏移与原因，而不是「期望/实际」这对无解释字段。
	e := &SyncError{Offset: 7, Want: StartByte, Got: 0x00, Why: "地址域之后不是帧起始符"}
	msg := e.Error()
	if !strings.Contains(msg, "偏移 7") || !strings.Contains(msg, "地址域之后不是帧起始符") {
		t.Fatalf("SyncError.Error() = %q", msg)
	}
	// 不带 Why 的分支：Error() 走「期望/实际」格式。包内所有构造点都填了
	// Why，这条分支只能由外部构造触发，是对导出类型的兜底。
	e2 := &SyncError{Offset: 3, Want: 0x68, Got: 0x16}
	msg2 := e2.Error()
	if !strings.Contains(msg2, "0x68") || !strings.Contains(msg2, "0x16") {
		t.Fatalf("SyncError.Error() without Why = %q", msg2)
	}
}

func TestChecksumErrorText(t *testing.T) {
	addr, err := ParseAddr("000000000042")
	if err != nil {
		t.Fatal(err)
	}
	e := &ChecksumError{Addr: addr, Ctrl: CtrlRead, Got: 0x11, Want: 0x22}
	msg := e.Error()
	for _, want := range []string{"000000000042", "0x11", "0x11", "0x22"} {
		if !strings.Contains(msg, want) {
			t.Errorf("ChecksumError.Error() = %q, missing %q", msg, want)
		}
	}
}

func TestExceptionText(t *testing.T) {
	// 未置位任何原因（Code=0）：不能输出空串。
	if got := (&Exception{Code: 0}).Text(); got != "未说明原因" {
		t.Fatalf("Text(0) = %q", got)
	}
	// 多个位同时置位：按位拼接，顺序固定。
	all := byte(ErrOther | ErrNoData | ErrPassword | ErrBaud | ErrYearZone | ErrDayPeriod | ErrRateCount)
	got := (&Exception{Code: all}).Text()
	for _, want := range []string{"其它错误", "无请求数据", "密码错或未授权", "通信速率不能更改",
		"年时区数超", "日时段数超", "费率数超"} {
		if !strings.Contains(got, want) {
			t.Errorf("Text(%#x) = %q, missing %q", all, got, want)
		}
	}
	// 只置了未定义的位（0x80，标准保留）：不能返回空串，要指出未定义。
	if got := (&Exception{Code: 0x80}).Text(); got != "未定义原因（0x80）" {
		t.Fatalf("Text(0x80) = %q", got)
	}
	// Error() 必须把原因文本一起带上。
	if got := (&Exception{Code: ErrNoData}).Error(); !strings.Contains(got, "0x02") ||
		!strings.Contains(got, "无请求数据") {
		t.Fatalf("Exception.Error() = %q", got)
	}
	// Kind 的兜底分支：没有任何已知位（0 / 0x80）都归为协议类。
	for _, code := range []byte{0, 0x80} {
		if got := (&Exception{Code: code}).Kind(); got != ExceptionProtocol {
			t.Errorf("Kind(%#x) = %v, want ExceptionProtocol", code, got)
		}
	}
}

// ---------------------------------------------------------------------------
// 帧辅助方法
// ---------------------------------------------------------------------------

func TestFrameHelpers(t *testing.T) {
	fr := Frame{Ctrl: CtrlReadNext | BitReply | BitFollow, Data: []byte{0x05}}
	if got := fr.Func(); got != CtrlReadNext {
		t.Fatalf("Func = %#x", got)
	}
	if got := fr.AddrString(); got != "000000000000" {
		t.Fatalf("AddrString = %q", got)
	}
	// 正常帧没有异常信息字。
	if ex := fr.Exception(); ex != nil {
		t.Fatalf("non-error frame Exception() = %+v", ex)
	}
	// 异常帧：Data 首字节是错误信息字。
	errFr := Frame{Ctrl: CtrlRead | BitReply | BitError, Data: []byte{ErrPassword}}
	if ex := errFr.Exception(); ex == nil || ex.Code != ErrPassword {
		t.Fatalf("error frame Exception() = %+v", ex)
	}
	// 异常帧但没有数据域：Code 记 0，而不是凭空造一个原因。
	if ex := (Frame{Ctrl: CtrlRead | BitReply | BitError}).Exception(); ex == nil || ex.Code != 0 {
		t.Fatalf("empty error frame Exception() = %+v", ex)
	}
}

func TestAddrConstants(t *testing.T) {
	if got := WildcardAddr(); got != [AddrLen]byte{0xAA, 0xAA, 0xAA, 0xAA, 0xAA, 0xAA} {
		t.Fatalf("WildcardAddr = %X", got)
	}
	if got := Broadcast(); got != [AddrLen]byte{0x99, 0x99, 0x99, 0x99, 0x99, 0x99} {
		t.Fatalf("Broadcast = %X", got)
	}
	if BroadcastAddr != 0x999999999999 {
		t.Fatalf("BroadcastAddr = %#x", BroadcastAddr)
	}
}

// ---------------------------------------------------------------------------
// 报文组装
// ---------------------------------------------------------------------------

func TestReadAddrRequest(t *testing.T) {
	frame, err := ReadAddrRequest()
	if err != nil {
		t.Fatal(err)
	}
	fr, _, err := Parse(frame)
	if err != nil {
		t.Fatal(err)
	}
	if fr.Ctrl != CtrlReadAddr || len(fr.Data) != 0 {
		t.Fatalf("frame = ctrl %#x len %d", fr.Ctrl, len(fr.Data))
	}
	if fr.Addr != WildcardAddr() {
		t.Fatalf("addr = %X, want all AA", fr.Addr)
	}
}

func TestRelayRequest(t *testing.T) {
	addr, _ := ParseAddr("000000000042")
	deadline := time.Date(2026, 11, 7, 12, 34, 56, 0, time.Local)
	// 未知控制类型必须拒绝：把 0x00 当跳闸发出去会是一条含义不明的命令。
	if _, err := RelayRequest(addr, 0x02, [3]byte{}, [4]byte{}, 0x00, deadline); err == nil {
		t.Fatal("unknown relay action accepted")
	}
	for _, action := range []byte{RelayTrip, RelayAllow} {
		frame, err := RelayRequest(addr, 0x02, [3]byte{0x11, 0x22, 0x33}, [4]byte{1, 2, 3, 4}, action, deadline)
		if err != nil {
			t.Fatalf("action %#x: %v", action, err)
		}
		fr, _, err := Parse(frame)
		if err != nil {
			t.Fatal(err)
		}
		if fr.Ctrl != CtrlRelay {
			t.Fatalf("ctrl = %#x", fr.Ctrl)
		}
		// 数据域 = 权限/密码(4) + 操作者代码(4) + 控制类型(1) + 保留(1) + 截止时间(6)。
		want := []byte{0x02, 0x11, 0x22, 0x33, 1, 2, 3, 4, action, 0x00}
		tb := TimeBytes(deadline)
		want = append(want, tb[:]...)
		if !bytes.Equal(fr.Data, want) {
			t.Fatalf("action %#x data = % X\nwant = % X", action, fr.Data, want)
		}
	}
}

func TestFreezeRequest(t *testing.T) {
	addr, _ := ParseAddr("000000000042")
	kind := [4]byte{0x99, 0x99, 0x99, 0x99} // 瞬时冻结
	frame, err := FreezeRequest(addr, kind)
	if err != nil {
		t.Fatal(err)
	}
	fr, _, err := Parse(frame)
	if err != nil {
		t.Fatal(err)
	}
	if fr.Ctrl != CtrlFreeze || !bytes.Equal(fr.Data, kind[:]) {
		t.Fatalf("frame = ctrl %#x data % X", fr.Ctrl, fr.Data)
	}
}

func TestBroadcastTimeRequest(t *testing.T) {
	tm := time.Date(2026, 11, 7, 12, 34, 56, 0, time.Local)
	frame, err := BroadcastTimeRequest(tm)
	if err != nil {
		t.Fatal(err)
	}
	fr, _, err := Parse(frame)
	if err != nil {
		t.Fatal(err)
	}
	if fr.Ctrl != CtrlBroadcastTime {
		t.Fatalf("ctrl = %#x", fr.Ctrl)
	}
	if fr.Addr != Broadcast() {
		t.Fatalf("addr = %X, want all 99", fr.Addr)
	}
	tb := TimeBytes(tm)
	if !bytes.Equal(fr.Data, tb[:]) {
		t.Fatalf("data = % X, want % X", fr.Data, tb)
	}
}

func TestBuildRejectsOversize(t *testing.T) {
	if _, err := Build([AddrLen]byte{}, CtrlRead, make([]byte, MaxData+1)); err == nil {
		t.Fatal("data over MaxData accepted")
	}
	// 刚好 MaxData 必须成功。
	if _, err := Build([AddrLen]byte{}, CtrlRead, make([]byte, MaxData)); err != nil {
		t.Fatalf("MaxData rejected: %v", err)
	}
}

func TestWriteRequestRejectsOversize(t *testing.T) {
	addr, _ := ParseAddr("000000000042")
	// 数据域 = 12 + payload，上限 50；payload 39 即 51。
	if _, err := WriteRequest(addr, DI{}, 0, [3]byte{}, [4]byte{}, make([]byte, MaxWriteData-11)); err == nil {
		t.Fatal("write data over MaxWriteData accepted")
	}
	// 上限内必须成功。
	if _, err := WriteRequest(addr, DI{}, 0, [3]byte{}, [4]byte{}, make([]byte, MaxWriteData-12)); err != nil {
		t.Fatalf("MaxWriteData rejected: %v", err)
	}
}

func TestParseSyncRejects(t *testing.T) {
	// 地址域某字节既不是 BCD 也不是 AA：这帧不是发给我们的（或噪声）。
	badAddr := make([]byte, FixedLen+1)
	badAddr[0] = StartByte
	for i := 1; i <= AddrLen; i++ {
		badAddr[i] = 0x00
	}
	badAddr[1] = 0x0A // 高半字节 A 不是十进制
	badAddr[7] = StartByte
	badAddr[8] = CtrlRead
	if _, _, err := Parse(badAddr); err == nil {
		t.Fatal("invalid address byte accepted")
	} else {
		var se *SyncError
		if !errors.As(err, &se) || !strings.Contains(se.Why, "地址域") {
			t.Fatalf("err = %v, want address SyncError", err)
		}
	}
	// 长度字节声明超过 MaxData：跳过这个假的 0x68。
	oversize := make([]byte, FixedLen+1)
	oversize[0] = StartByte
	oversize[7] = StartByte
	oversize[8] = CtrlRead
	oversize[9] = MaxData + 1
	if _, consumed, err := Parse(oversize); err == nil || consumed != 1 {
		t.Fatalf("oversize length: consumed=%d err=%v", consumed, err)
	}
}

// ---------------------------------------------------------------------------
// DI 表
// ---------------------------------------------------------------------------

func TestDIHelpers(t *testing.T) {
	comm := mustDI(t, "04000102")
	if !comm.IsCommAddress() {
		t.Fatal("04000102 should be a communication address")
	}
	comm2 := mustDI(t, "04000401")
	if !comm2.IsCommAddress() {
		t.Fatal("04000401 should be a communication address")
	}
	if mustDI(t, "04000103").IsCommAddress() {
		t.Fatal("meter serial 04000103 must not be a communication address")
	}
}

func TestKnownWidth(t *testing.T) {
	if !Known(mustDI(t, "02010100")) {
		t.Fatal("voltage should be known")
	}
	// 能量家族（DI3=0x00）即使不在静态表里也可推导。
	family := mustDI(t, "00112233")
	if !Known(family) {
		t.Fatal("energy family should be known")
	}
	// 非块、非能量家族的未收录 DI 必须拒绝。
	if Known(mustDI(t, "03010000")) {
		t.Fatal("unknown non-block DI should not be known")
	}
	if w, err := Width(mustDI(t, "02010100")); err != nil || w != 2 {
		t.Fatalf("Width(voltage) = %d, %v", w, err)
	}
	// 数据块宽度由响应决定。
	if w, err := Width(mustDI(t, "0201FF00")); err != nil || w != 0 {
		t.Fatalf("Width(block) = %d, %v", w, err)
	}
	if _, err := Width(mustDI(t, "03010000")); err == nil {
		t.Fatal("Width(unknown) should fail")
	}
}

func TestLookupEnergyFamily(t *testing.T) {
	it, ok := Lookup(mustDI(t, "00010203"))
	if !ok || it.Width != 4 || it.Decimals != 2 || !it.Signed || it.Name != "电能数据项" {
		t.Fatalf("energy family item = %+v, ok=%v", it, ok)
	}
}

func TestParseDIRejects(t *testing.T) {
	// 非十六进制字符。
	if _, err := ParseDI("0201GH00"); err == nil {
		t.Fatal("non-hex DI accepted")
	}
	// 合法十六进制但位数不是 8。
	if _, err := ParseDI("0201"); err == nil {
		t.Fatal("short DI accepted")
	}
	if _, err := ParseDI("0201010000"); err == nil {
		t.Fatal("long DI accepted")
	}
	// 空白与大小写应被接受。
	if di := mustDI(t, " 0201010a "); di != (DI{DI3: 0x02, DI2: 0x01, DI1: 0x01, DI0: 0x0A}) {
		t.Fatalf("normalized DI = %s", di)
	}
}

func TestDIFromBytesTooShort(t *testing.T) {
	if _, err := DIFromBytes([]byte{0x00, 0x01, 0x02}); err == nil {
		t.Fatal("3-byte DI accepted")
	}
}

// ---------------------------------------------------------------------------
// Decode 的拒绝分支
// ---------------------------------------------------------------------------

func TestDecodeRejects(t *testing.T) {
	cases := []struct {
		name string
		it   Item
		raw  []byte
	}{
		{"空数据域", Item{Name: "空", Width: 0}, nil},
		{"时间坏 BCD", Item{Name: "时间", Width: 6, Kind: KindTime}, []byte{0xFF, 0, 0, 0, 0, 0}},
		{"日期过短", Item{Name: "日期", Width: 0, Kind: KindDate}, []byte{0x11, 0x07}},
		{"日期坏 BCD", Item{Name: "日期", Width: 0, Kind: KindDate}, []byte{0x1A, 0x07, 0x12, 0x00}},
		{"日期月份越界", Item{Name: "日期", Width: 0, Kind: KindDate}, []byte{0x13, 0x07, 0x12, 0x00}},
		{"地址过短", Item{Name: "地址", Width: 0, Kind: KindAddr}, []byte{0x42, 0x00, 0x00}},
		{"地址坏 BCD", Item{Name: "地址", Width: 0, Kind: KindAddr}, []byte{0xFF, 0, 0, 0, 0, 0}},
		{"需量过短", Item{Name: "需量", Width: 0, Kind: KindDemand}, []byte{0, 0, 0, 0}},
		{"需量发生时间坏 BCD", Item{Name: "需量", Width: 0, Kind: KindDemand, Decimals: 4},
			[]byte{0, 0, 0, 0, 0xFF, 1, 0, 0}},
		{"需量发生时间越界", Item{Name: "需量", Width: 0, Kind: KindDemand, Decimals: 4},
			[]byte{0, 0, 0, 0, 0x13, 1, 0, 0}},
	}
	for _, c := range cases {
		if _, err := Decode(c.it, c.raw); err == nil {
			t.Errorf("%s: Decode accepted % X", c.name, c.raw)
		}
	}
}

func TestDecodeKindBCD(t *testing.T) {
	// 显式 KindBCD 项（读路径的通用压缩 BCD）：不走小数位换算。
	it := Item{Name: "原始 BCD", Width: 2, Kind: KindBCD}
	v, err := Decode(it, []byte{0x34, 0x12}) // 低字节在前 → 0x1234
	if err != nil || v != 1234 {
		t.Fatalf("KindBCD decode = %v, %v", v, err)
	}
	if _, err := Decode(it, []byte{0x1A, 0x00}); err == nil {
		t.Fatal("KindBCD bad nibble accepted")
	}
}

func TestDecodeScaledNoDecimals(t *testing.T) {
	// Decimals<=0：直接返回 BCD 整数，不做缩放。
	it := Item{Name: "整数", Width: 2}
	v, err := Decode(it, []byte{0x34, 0x12})
	if err != nil || v != 1234 {
		t.Fatalf("decode = %v, %v", v, err)
	}
}

// ---------------------------------------------------------------------------
// Format 的全部分支
// ---------------------------------------------------------------------------

func TestFormatBranches(t *testing.T) {
	// KindTime：解析失败 → 十六进制（低字节在前的原始字节）；正常 → 人读时间。
	if got := Format(Item{Name: "时间", Width: 6, Kind: KindTime}, []byte{0xFF, 0, 0, 0, 0, 0}); got != "0000000000FF" {
		t.Fatalf("bad time format = %q", got)
	}
	tm := time.Date(2026, 11, 7, 12, 34, 56, 0, time.Local)
	if got := Format(Item{Name: "时间", Width: 6, Kind: KindTime}, EncodeTime(tm)); got != "2026-11-07 12:34:56" {
		t.Fatalf("time format = %q", got)
	}
	// KindDate：过短 / 坏 BCD / 字段越界 / 正常。
	if got := Format(Item{Name: "日期", Width: 0, Kind: KindDate}, []byte{0x11}); got != "11" {
		t.Fatalf("short date format = %q", got)
	}
	if got := Format(Item{Name: "日期", Width: 0, Kind: KindDate}, []byte{0x1A, 0x07, 0x12, 0x00}); got != "0012071A" {
		t.Fatalf("bad BCD date = %q", got)
	}
	if got := Format(Item{Name: "日期", Width: 0, Kind: KindDate}, []byte{0x13, 0x07, 0x12, 0x00}); got != "00120713" {
		t.Fatalf("out-of-range date = %q", got)
	}
	if got := Format(Item{Name: "日期", Width: 4, Kind: KindDate}, []byte{0x12, 0x31, 0x23, 0x59}); got != "12-31 23:59" {
		t.Fatalf("date format = %q", got)
	}
	// KindAddr：过短 / 正常（raw 是低字节在前，展示时翻转为手册顺序）。
	if got := Format(Item{Name: "地址", Width: 0, Kind: KindAddr}, []byte{0x42}); got != "42" {
		t.Fatalf("short addr format = %q", got)
	}
	if got := Format(Item{Name: "地址", Width: 6, Kind: KindAddr},
		[]byte{0x42, 0x00, 0x00, 0x00, 0x00, 0x12}); got != "120000000042" {
		t.Fatalf("addr format = %q", got)
	}
	// KindDemand：过短 / 发生时间越界（只回数值）/ 正常（附发生时间）。
	if got := Format(Item{Name: "需量", Width: 0, Kind: KindDemand}, []byte{0, 0, 0}); got != "000000" {
		t.Fatalf("short demand format = %q", got)
	}
	if got := Format(Item{Name: "需量", Width: 0, Kind: KindDemand, Decimals: 4},
		[]byte{0, 0, 0, 0, 0x13, 1, 0, 0}); got != "0" {
		t.Fatalf("bad demand date format = %q", got)
	}
	// 需量数值本身坏 BCD → 原始字节。
	if got := Format(Item{Name: "需量", Width: 0, Kind: KindDemand, Decimals: 4},
		[]byte{0x1A, 0, 0, 0, 0x01, 0x01, 0x12, 0x00}); got != "001201010000001A" {
		t.Fatalf("bad demand value format = %q", got)
	}
	if got := Format(Item{Name: "需量", Width: 0, Kind: KindDemand, Decimals: 4},
		[]byte{0, 0, 0, 0, 0x01, 0x01, 0x12, 0x00}); got != "0（发生于 01-01 12:00）" {
		t.Fatalf("demand format = %q", got)
	}
	// KindBits：正常 → 十六进制；宽度不符（Decode 报错）→ 原始字节。
	if got := Format(Item{Name: "位域", Width: 2, Kind: KindBits}, []byte{0x34, 0x12}); got != "0x1234" {
		t.Fatalf("bits format = %q", got)
	}
	if got := Format(Item{Name: "位域", Width: 2, Kind: KindBits}, []byte{0x12}); got != "12" {
		t.Fatalf("short bits format = %q", got)
	}
	// 默认（KindNumber）：正常 → trimFloat；坏 BCD → 原始字节。
	if got := Format(Item{Name: "数", Width: 2, Decimals: 1}, []byte{0x87, 0x22}); got != "228.7" {
		t.Fatalf("number format = %q", got)
	}
	if got := Format(Item{Name: "数", Width: 2}, []byte{0x87, 0xFF}); got != "FF87" {
		t.Fatalf("bad number format = %q", got)
	}
}

// ---------------------------------------------------------------------------
// 值编码
// ---------------------------------------------------------------------------

func TestEncodeValueTypeGuards(t *testing.T) {
	cases := []struct {
		name string
		it   Item
	}{
		{"宽度未定义", Item{Name: "块", Width: 0}},
		{"时间类型", Item{Name: "时间", Width: 6, Kind: KindTime}},
		{"日期类型", Item{Name: "日期", Width: 4, Kind: KindDate}},
		{"地址类型", Item{Name: "地址", Width: 6, Kind: KindAddr}},
	}
	for _, c := range cases {
		if _, err := EncodeValue(c.it, 1); err == nil {
			t.Errorf("%s: EncodeValue accepted", c.name)
		}
	}
	// 无符号项不接受负值。
	if _, err := EncodeValue(Item{Name: "无符号", Width: 2}, -1); err == nil {
		t.Fatal("negative value accepted for unsigned item")
	}
}

func TestEncodeScaledRejects(t *testing.T) {
	cases := []struct {
		name string
		v    float64
		arg  int
	}{
		{"宽度 0", 1, 0},
		{"宽度 9", 1, 9},
	}
	for _, c := range cases {
		if _, err := encodeScaled(c.v, c.arg, 0, false); err == nil {
			t.Errorf("%s: encodeScaled accepted", c.name)
		}
	}
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 1e19} {
		if _, err := encodeScaled(v, 4, 0, false); err == nil {
			t.Errorf("encodeScaled(%v) accepted", v)
		}
	}
	// 无符号项负值（绕过 EncodeValue 直接调用）。
	if _, err := encodeScaled(-1, 2, 0, false); err == nil {
		t.Fatal("negative unsigned accepted")
	}
}

func TestEncodeNegativeSigned(t *testing.T) {
	// 带符号项必须能写负数：符号位置于最高字节最高位。
	it := Item{Name: "温度", Width: 2, Decimals: 1, Signed: true}
	b, err := EncodeValue(it, -12.3)
	if err != nil {
		t.Fatal(err)
	}
	if b[1]&0x80 == 0 {
		t.Fatalf("sign bit not set: % X", b)
	}
	v, err := Decode(it, b)
	if err != nil || v != -12.3 {
		t.Fatalf("roundtrip = %v, %v", v, err)
	}
}

func TestEncodeTimeAndAddr(t *testing.T) {
	tm := time.Date(2026, 11, 7, 12, 34, 56, 0, time.Local)
	b := EncodeTime(tm)
	tb := TimeBytes(tm)
	if !bytes.Equal(b, tb[:]) {
		t.Fatalf("EncodeTime = % X, want % X", b, tb)
	}
	addr, err := EncodeAddr("000000000042")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(addr, []byte{0x42, 0, 0, 0, 0, 0}) {
		t.Fatalf("EncodeAddr = % X", addr)
	}
	// 含通配符 AA 的地址不能写入——写进去后从站地址就变成通配了。
	if _, err := EncodeAddr("0000000000AA"); err == nil {
		t.Fatal("wildcard address accepted")
	}
	if _, err := EncodeAddr("not-an-addr"); err == nil {
		t.Fatal("invalid address accepted")
	}
}

// ---------------------------------------------------------------------------
// BCD 辅助
// ---------------------------------------------------------------------------

func TestDecodeBCDBranches(t *testing.T) {
	if _, err := decodeBCD(nil, false); err == nil {
		t.Fatal("empty BCD accepted")
	}
	if _, err := decodeBCD(make([]byte, 9), false); err == nil {
		t.Fatal("9-byte BCD accepted")
	}
	// 无符号项的最高位是数值位，不是符号位。
	v, err := decodeBCD([]byte{0x87, 0x22}, false)
	if err != nil || v != 2287 {
		t.Fatalf("unsigned top bit = %v, %v", v, err)
	}
	if _, err := decodeBCD([]byte{0x1A}, false); err == nil {
		t.Fatal("bad nibble accepted")
	}
}

func TestValidBCDDate4RejectsBadNibble(t *testing.T) {
	if err := validBCDDate4([]byte{0x1A, 0, 0, 0}); err == nil {
		t.Fatal("bad nibble accepted")
	}
	if err := validBCDDate4([]byte{0x11, 0x07, 0x12, 0x00}); err != nil {
		t.Fatalf("valid date bytes rejected: %v", err)
	}
}

func TestEncodeBitsRejects(t *testing.T) {
	for _, width := range []int{0, 9} {
		if _, err := encodeBits(1, width); err == nil {
			t.Errorf("encodeBits width %d accepted", width)
		}
	}
	for _, v := range []float64{math.NaN(), math.Inf(1), -1, 1.5} {
		if _, err := encodeBits(v, 1); err == nil {
			t.Errorf("encodeBits(%v) accepted", v)
		}
	}
}

func TestEncodeBitsMultiByteLittleEndian(t *testing.T) {
	it := Item{Name: "状态字", Width: 2, Kind: KindBits}
	b, err := EncodeValue(it, 0x1234)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, []byte{0x34, 0x12}) {
		t.Fatalf("bits wire = % X, want 34 12 (低字节在前)", b)
	}
	v, err := Decode(it, b)
	if err != nil || v != 0x1234 {
		t.Fatalf("bits roundtrip = %v, %v", v, err)
	}
}

func TestParseScaled(t *testing.T) {
	cases := []struct {
		in   string
		want float64
	}{
		{" 12.5 kWh ", 12.5},
		{"3 kvarh", 3},
		{"+12", 12},
		{"  -7.25  ", -7.25},
	}
	for _, c := range cases {
		v, err := ParseScaled(Item{}, c.in)
		if err != nil || v != c.want {
			t.Errorf("ParseScaled(%q) = %v, %v; want %v", c.in, v, err, c.want)
		}
	}
	if _, err := ParseScaled(Item{}, "not-a-number"); err == nil {
		t.Fatal("non-number accepted")
	}
}

func TestHexBytes(t *testing.T) {
	if got := hexBytes([]byte{0x01, 0x02, 0x03}); got != "030201" {
		t.Fatalf("hexBytes = %q", got)
	}
	if got := hexBytes(nil); got != "" {
		t.Fatalf("hexBytes(nil) = %q", got)
	}
}

func TestTrimFloat(t *testing.T) {
	if got := trimFloat(3); got != "3" {
		t.Fatalf("trimFloat(3) = %q", got)
	}
	if got := trimFloat(1.5); got != "1.5" {
		t.Fatalf("trimFloat(1.5) = %q", got)
	}
	// 超出 int64 精度时回退到浮点格式，不能溢出。
	if got := trimFloat(1.5e15); got == "" {
		t.Fatal("large trimFloat empty")
	}
}

// ---------------------------------------------------------------------------
// 分帧 Reader
// ---------------------------------------------------------------------------

func TestReaderReassemblesFromChunks(t *testing.T) {
	addr, _ := ParseAddr("000000000042")
	frame, err := ReadRequest(addr, mustDI(t, "02010100"))
	if err != nil {
		t.Fatal(err)
	}
	st := &chunkStream{data: frame, chunk: 3}
	r := NewReader(st)
	if got := r.Buffered(); got != 0 {
		t.Fatalf("fresh Buffered = %d", got)
	}
	fr, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if fr.Ctrl != CtrlRead || fr.Addr != addr {
		t.Fatalf("frame = %+v", fr)
	}
	if got := r.Buffered(); got != 0 {
		t.Fatalf("Buffered after whole frame = %d", got)
	}
}

func TestReaderSkipsNoise(t *testing.T) {
	addr, _ := ParseAddr("000000000042")
	frame, _ := ReadRequest(addr, mustDI(t, "02010100"))
	noisy := append([]byte{0x00, 0x11, 0x22, 0x33}, frame...)
	r := NewReader(&chunkStream{data: noisy, chunk: 7})
	fr, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if fr.Addr != addr {
		t.Fatalf("addr = %X", fr.Addr)
	}
}

func TestReaderResyncsAfterBadChecksum(t *testing.T) {
	addr, _ := ParseAddr("000000000042")
	good, _ := ReadRequest(addr, mustDI(t, "02010100"))
	bad := append([]byte(nil), good...)
	bad[len(bad)-2] ^= 0xFF
	// 坏帧后紧跟好帧：Reader 应丢弃坏帧、继续扫描到好帧，而不是整段清空。
	r := NewReader(&chunkStream{data: append(append([]byte(nil), bad...), good...), chunk: 5})
	fr, err := r.Next()
	if err != nil {
		t.Fatalf("Next after bad frame: %v", err)
	}
	if fr.Ctrl != CtrlRead {
		t.Fatalf("ctrl = %#x", fr.Ctrl)
	}
}

func TestReaderOverMaxFrame(t *testing.T) {
	// 半个帧头、缓冲区已超上限：必须报错，不能无限吞字节。
	r := &Reader{st: &chunkStream{}, maxFrame: 4, buf: []byte{StartByte, 0x42, 0x00, 0x00, 0x00}}
	if _, err := r.Next(); err == nil {
		t.Fatal("over-maxFrame buffer accepted")
	}
}

func TestReaderEOF(t *testing.T) {
	r := NewReader(&chunkStream{})
	if _, err := r.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("Next on empty stream = %v, want io.EOF", err)
	}
}

func TestReaderBuffered(t *testing.T) {
	r := &Reader{buf: []byte{1, 2, 3}}
	if got := r.Buffered(); got != 3 {
		t.Fatalf("Buffered = %d", got)
	}
}

func TestFrameLenUnknown(t *testing.T) {
	// 头不足 FixedLen。
	if _, ok := FrameLen([]byte{StartByte, 0x42}); ok {
		t.Fatal("short header reported a length")
	}
	// 不以起始符开头。
	if _, ok := FrameLen([]byte{0x00}); ok {
		t.Fatal("non-0x68 reported a length")
	}
	addr, _ := ParseAddr("000000000042")
	frame, _ := ReadRequest(addr, DI{})
	if n, ok := FrameLen(frame[PreambleLen:]); !ok || n != len(frame)-PreambleLen {
		t.Fatalf("FrameLen = %d, %v; want %d", n, ok, len(frame)-PreambleLen)
	}
}

func TestWriteFrame(t *testing.T) {
	st := &chunkStream{}
	if err := WriteFrame(st, nil); err == nil {
		t.Fatal("empty frame accepted")
	}
	addr, _ := ParseAddr("000000000042")
	frame, _ := ReadRequest(addr, DI{})
	if err := WriteFrame(st, frame); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	if !bytes.Equal(st.written, frame) {
		t.Fatalf("written = % X, want % X", st.written, frame)
	}
}

// ---------------------------------------------------------------------------
// 应答解析
// ---------------------------------------------------------------------------

func TestParseReadReplyErrorAndShort(t *testing.T) {
	// 异常应答 → 返回 *Exception，而不是「数据域过短」。
	fr := Frame{Ctrl: CtrlRead | BitReply | BitError, Data: []byte{ErrPassword}}
	_, err := ParseReadReply(fr, mustDI(t, "02010100"))
	var ex *Exception
	if !errors.As(err, &ex) || ex.Code != ErrPassword {
		t.Fatalf("error reply = %v", err)
	}
	// 数据域不足以容纳 DI 回显。
	if _, err := ParseReadReply(Frame{Ctrl: CtrlRead | BitReply, Data: []byte{0x00}}, mustDI(t, "02010100")); err == nil {
		t.Fatal("short reply accepted")
	}
}

func TestParseReadNextReplyMissingSeq(t *testing.T) {
	di := mustDI(t, "02010100")
	db := di.Bytes()
	raw, _ := Build([AddrLen]byte{0x42}, CtrlReadNext|BitReply, db[:])
	fr, _, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseReadNextReply(fr, di, 1); err == nil {
		t.Fatal("reply without sequence accepted")
	}
}

func TestParseAddrReply(t *testing.T) {
	// 异常应答。
	fr := Frame{Ctrl: CtrlReadAddr | BitReply | BitError, Data: []byte{ErrNoData}}
	if _, err := ParseAddrReply(fr); err == nil {
		t.Fatal("error addr reply accepted")
	}
	var ex *Exception
	if _, err := ParseAddrReply(fr); !errors.As(err, &ex) {
		t.Fatalf("want *Exception, got %v", err)
	}
	// 数据域不足 6 字节。
	if _, err := ParseAddrReply(Frame{Ctrl: CtrlReadAddr | BitReply, Data: []byte{0x42}}); err == nil {
		t.Fatal("short addr reply accepted")
	}
	// 正常：数据域就是 6 字节地址。
	addr, err := ParseAddrReply(Frame{Ctrl: CtrlReadAddr | BitReply,
		Data: []byte{0x42, 0, 0, 0, 0, 0}})
	if err != nil {
		t.Fatal(err)
	}
	if addr[0] != 0x42 || addr[5] != 0 {
		t.Fatalf("addr = %X", addr)
	}
}

func TestWriteAckBranches(t *testing.T) {
	// 成功应答 0x94。
	if err := WriteAck(Frame{Ctrl: CtrlWrite | BitReply}); err != nil {
		t.Fatalf("successful ack rejected: %v", err)
	}
	// 功能码不是写数据。
	if err := WriteAck(Frame{Ctrl: CtrlRead | BitReply}); err == nil {
		t.Fatal("read reply accepted as write ack")
	}
	// 异常应答 → *Exception。
	err := WriteAck(Frame{Ctrl: CtrlWrite | BitReply | BitError, Data: []byte{ErrOther}})
	var ex *Exception
	if !errors.As(err, &ex) || ex.Code != ErrOther {
		t.Fatalf("error ack = %v", err)
	}
}

// ---------------------------------------------------------------------------
// ParseTime 下界
// ---------------------------------------------------------------------------

func TestParseTimeTooShort(t *testing.T) {
	if _, err := ParseTime(nil); err == nil {
		t.Fatal("empty time accepted")
	}
	if _, err := ParseTime([]byte{0x07, 0x30, 0x12, 0x11, 0x11}); err == nil {
		t.Fatal("5-byte time accepted")
	}
}
