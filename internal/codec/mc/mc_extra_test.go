package mc

// 本文件补齐 mc.go 的辅助方法与结束码分类分支：AreaKey 的两条来源与未知兜底、
// ByCode 的正反查、BuildWrite 的位单位长度校验、EndCodeError.Kind 的四类映射 +
// 未知兜底、CodeText 的已知/未知文案、PutWord。既有测试钉了金帧与往返，但这些
// 纯方法分支此前没有逐一覆盖。

import (
	"strings"
	"testing"
)

func TestAreaKey(t *testing.T) {
	// 经 Lookup 得到的设备：areaKey 已被回填，直接返回。
	if d, ok := Lookup("d"); !ok || d.AreaKey() != "d" {
		t.Fatalf("Lookup(d).AreaKey() = %q ok=%v, want \"d\"", d.AreaKey(), ok)
	}
	// 手工构造、未经 Lookup 的设备：走按码反查那条分支。
	dev := Device{Code: 0xA8, Name: "数据寄存器 D"}
	if got := dev.AreaKey(); got != "d" {
		t.Fatalf("AreaKey() = %q, want \"d\"", got)
	}
	// 未知码：既无 areaKey 也反查不到，返回空串。
	unknown := Device{Code: 0xEE}
	if got := unknown.AreaKey(); got != "" {
		t.Fatalf("unknown AreaKey() = %q, want empty", got)
	}
}

func TestByCode(t *testing.T) {
	// 已知码反查到区名。
	d, ok := ByCode(0x9C)
	if !ok || d.Code != 0x9C {
		t.Fatalf("ByCode(0x9C) = %+v ok=%v", d, ok)
	}
	// 未知码返回 (零值, false)。
	if d, ok := ByCode(0xEE); ok {
		t.Fatalf("ByCode(0xEE) must fail, got %+v", d)
	}
}

func TestBuildWriteBitLengthCheck(t *testing.T) {
	// 位写：3 点需 (3+7)/8 = 1 字节。
	if _, err := BuildWrite(0x90, 0, 3, true, []byte{0x01, 0x02}); err == nil ||
		!strings.Contains(err.Error(), "bit write needs") {
		t.Fatalf("bit write length err = %v", err)
	}
	// 字写：2 点需 4 字节。
	if _, err := BuildWrite(0xA8, 0, 2, false, []byte{1, 2}); err == nil ||
		!strings.Contains(err.Error(), "word write needs") {
		t.Fatalf("word write length err = %v", err)
	}
	// 正确长度应通过。
	if _, err := BuildWrite(0x90, 0, 3, true, []byte{0x05}); err != nil {
		t.Fatalf("valid bit write: %v", err)
	}
	// 点数恰好等于上限必须接受（钉住「> limit」而非「>= limit」的边界）。
	if _, err := BuildRead(0xA8, 0, maxWordPoints, false); err != nil {
		t.Fatalf("maxWordPoints must be accepted: %v", err)
	}
	if _, err := BuildRead(0x90, 0, maxBitPoints, true); err != nil {
		t.Fatalf("maxBitPoints must be accepted: %v", err)
	}
}

func TestEndCodeKind(t *testing.T) {
	cases := []struct {
		code uint16
		want string // driver.ErrorKind 的字符串值
	}{
		// 地址类。
		{0xC052, "address"},
		{0xC053, "address"},
		{0xC054, "address"},
		{0xC056, "address"},
		{0xC058, "address"},
		{0xC05B, "address"},
		// 命令/子命令不支持。
		{0xC050, "unsupported"},
		{0xC051, "unsupported"},
		// 写保护。
		{0xC06F, "permission"},
		// 其余（网络/PC/站号/定时器错、请求无法处理）→ protocol。
		{0xC05F, "protocol"},
		{0xC060, "protocol"},
		{0xC061, "protocol"},
		{0xC062, "protocol"},
		{0xC063, "protocol"},
		{0xC064, "protocol"},
		// 未收录码 → protocol。
		{0xEE, "protocol"},
	}
	for _, c := range cases {
		e := &EndCodeError{Code: c.code}
		if got := string(e.Kind()); got != c.want {
			t.Fatalf("Kind(%#04x) = %q, want %q", c.code, got, c.want)
		}
	}
}

func TestEndCodeTextAndError(t *testing.T) {
	// 已知码给出人话。
	if e := (&EndCodeError{Code: 0xC050}); !strings.Contains(e.CodeText(), "command not supported") {
		t.Fatalf("CodeText(0xC050) = %q", e.CodeText())
	}
	// 未知码保留编号、返回兜底文案。
	if e := (&EndCodeError{Code: 0xEEEE}); e.CodeText() != "unknown end code" {
		t.Fatalf("CodeText(unknown) = %q", e.CodeText())
	}
	// Error() 同时带编号与文案。
	msg := (&EndCodeError{Code: 0xC059}).Error()
	if !strings.Contains(msg, "0xc059") || !strings.Contains(msg, "command format error") {
		t.Fatalf("Error() = %q", msg)
	}
}

func TestPutWord(t *testing.T) {
	b := make([]byte, 2)
	PutWord(b, 0x1234)
	if b[0] != 0x34 || b[1] != 0x12 {
		t.Fatalf("PutWord = % x, want 34 12", b)
	}
}

// TestPackBitsMultiByte 覆盖跨字节边界的位打包/解包（>8 点），
// 钉住「i%8」的字节内位序——单字节用例看不出 %8 与 %7 的差异。
func TestPackBitsMultiByte(t *testing.T) {
	// 10 点：bit0=1, bit3=1, bit8=1, bit9=1 → 第一字节 0x09（bit0+bit3），
	// 第二字节 0x03（bit8→byte1.bit0, bit9→byte1.bit1）。
	bits := make([]bool, 10)
	for _, i := range []int{0, 3, 8, 9} {
		bits[i] = true
	}
	packed := PackBits(bits)
	if len(packed) != 2 || packed[0] != 0x09 || packed[1] != 0x03 {
		t.Fatalf("packed = % x, want 09 03", packed)
	}
	back := UnpackBits(packed, 10)
	for i := range bits {
		if back[i] != bits[i] {
			t.Fatalf("bit %d = %v, want %v", i, back[i], bits[i])
		}
	}
	// UnpackBits 超出数据长度时补 false（不 panic）。
	short := UnpackBits([]byte{0xFF}, 12)
	if len(short) != 12 || short[8] || short[9] || !short[0] {
		t.Fatalf("unpack beyond data = %v", short[:12])
	}
}

// TestBuildResponseGolden 钉住响应帧副头部 D0 00 与数据长度字段。
func TestBuildResponseGolden(t *testing.T) {
	frame := BuildResponse(0x0000, []byte{0x34, 0x12})
	want := "D00000FFFF0300040000003412"
	if got := hex(frame); got != want {
		t.Fatalf("response = %s, want %s", got, want)
	}
	// BuildResponse → ParseResponse 往返。
	got, err := ParseResponse(frame)
	if err != nil || len(got) != 2 || got[0] != 0x34 || got[1] != 0x12 {
		t.Fatalf("round trip = % x, %v", got, err)
	}
}

// TestParseResponseEndCodeData 带数据区的结束码响应也应把数据一并返回前的
// 结束码判定为错误。
func TestParseResponseEndCodeData(t *testing.T) {
	frame := BuildResponse(0xC05C, []byte{0xDE, 0xAD})
	_, err := ParseResponse(frame)
	ec, ok := err.(*EndCodeError)
	if !ok || ec.Code != 0xC05C {
		t.Fatalf("err = %v (%T)", err, err)
	}
}

func TestUint24RoundTripWithPutUint24(t *testing.T) {
	// putUint24 与 Uint24 是互逆：覆盖高字节非零的 24 位值。
	for _, v := range []int{0, 1, 255, 256, 65535, 0x7FFFFF, 0xFFFFFF} {
		b := make([]byte, 3)
		putUint24(b, v)
		if got := Uint24(b); got != v {
			t.Fatalf("Uint24(putUint24(%d)) = %d", v, got)
		}
	}
}
