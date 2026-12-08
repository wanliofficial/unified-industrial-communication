package keyence

// keyence_io_device_test.go 补齐 device.go（区表/格式表查询与文本合成）、
// frame.go（类型谓词 IsSeries / ErrCode.Defined）、io.go 的 Reader.Dropped
// 与 Next 的丢帧首噪声分支。这些决定「诊断输出把区/编号写错」「Reader 漏计
// 丢弃字节」等静默故障。纯函数/字节流、零外部输入。

import (
	"io"
	"testing"
)

// --- device.go --------------------------------------------------------------

func TestFormatWidthAndWords(t *testing.T) {
	widths := map[Format]int{
		FormatNone: 1, FormatU: 5, FormatS: 6, FormatH: 4, FormatD: 10, FormatL: 11,
	}
	for f, w := range widths {
		if got := f.width(); got != w {
			t.Fatalf("%s.width = %d, want %d", f, got, w)
		}
	}
	// 32 位格式占 2 字，其余占 1 字；位占 1 字。
	if FormatD.words() != 2 || FormatL.words() != 2 || FormatU.words() != 1 || FormatNone.words() != 1 {
		t.Fatal("words() misclassified for 32-bit vs 16-bit")
	}
	for _, f := range []Format{FormatNone, FormatU, FormatS, FormatH, FormatD, FormatL} {
		if !f.valid() {
			t.Fatalf("%s should be valid", f)
		}
	}
	if (Format(".Z")).valid() {
		t.Fatal(".Z should be invalid")
	}
}

func TestLookupKeysAndFormatKeys(t *testing.T) {
	if a, ok := Lookup("dm"); !ok || a.Code != "DM" {
		t.Fatalf("Lookup(dm) = %+v,%v", a, ok)
	}
	if a, ok := Lookup("cth"); !ok || a.Code != "CTH" {
		t.Fatalf("Lookup(cth) = %+v,%v", a, ok)
	}
	if _, ok := Lookup("nope"); ok {
		t.Fatal("unknown area should be rejected")
	}
	keys := Keys()
	if len(keys) != len(areas) {
		t.Fatalf("Keys len = %d, want %d", len(keys), len(areas))
	}
	want := []string{"", ".U", ".S", ".H", ".D", ".L"}
	if got := FormatKeys(); !equalStrs(got, want) {
		t.Fatalf("FormatKeys = %v, want %v", got, want)
	}
}

func equalStrs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestDeviceTextAllAreas(t *testing.T) {
	dm, _ := Lookup("dm")
	if got := DeviceText(dm, 200, -1, FormatS); got != "DM200.S" {
		t.Fatalf("DM200.S = %q", got)
	}
	// 继电器 R：通道×100+位号。
	r, _ := Lookup("r")
	if got := DeviceText(r, 1, 5, FormatNone); got != "R105" {
		t.Fatalf("R relay = %q, want R105", got)
	}
	// 十六进制区 B：大写十六进制编号。
	b, _ := Lookup("b")
	if got := DeviceText(b, 0x1FF, -1, FormatNone); got != "B1FF" {
		t.Fatalf("B hex = %q, want B1FF", got)
	}
}

func TestRelayNumber(t *testing.T) {
	if relayNumber(1, 5) != 105 || relayNumber(0, 0) != 0 || relayNumber(599, 15) != 59915 {
		t.Fatalf("relayNumber miscomputed")
	}
}

// --- frame.go: Request.IsSeries / ErrCode.Defined ---------------------------

func TestRequestIsSeries(t *testing.T) {
	series := []string{CmdReadSeries, CmdWriteSeries, CmdForceSetS, CmdForceResetS}
	for _, c := range series {
		if !(Request{Cmd: c}).IsSeries() {
			t.Fatalf("%s should be series", c)
		}
	}
	single := []string{CmdRead, CmdWrite, CmdForceSet, CmdForceReset, CmdConnect}
	for _, c := range single {
		if (Request{Cmd: c}).IsSeries() {
			t.Fatalf("%s should not be series", c)
		}
	}
}

// --- io.go: Reader.Dropped + 丢帧首噪声分支 ---------------------------------

// TestReaderNoiseCountedAsBodyNotDropped keyence 分帧**没有帧头**：任意非 CR/LF
// 字节都是帧体，只有帧首的 CR/LF 算噪声并计入 Dropped。因此 "OK\r\nOK\r" 里
// 两个 OK 之间那个 LF 被丢弃计 1，而 "XXOK\r" 的 XX 属于帧体、不计 Dropped。
func TestReaderNoiseCountedAsBodyNotDropped(t *testing.T) {
	// 帧首 LF 噪声被丢弃并计数；随后 OK 帧体原样取出（含内部 XX）。
	r := NewReader(&fakeStream{buf: []byte("\nXXOK\r")})
	got, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if string(got) != "XXOK\r" {
		t.Fatalf("frame = %q, want %q", string(got), "XXOK\r")
	}
	if r.Dropped() != 1 {
		t.Fatalf("Dropped = %d, want 1 (only leading LF is noise)", r.Dropped())
	}
}

// TestReaderDropsLeadingBufNoise 缓冲区里预存的帧首 CR/LF 噪声（白盒预置 r.buf）
// 被丢弃并计数，其余帧体原样取出。
func TestReaderDropsLeadingBufNoise(t *testing.T) {
	r := NewReader(&fakeStream{})
	r.buf = append([]byte{'\n', '\n'}, []byte("OK\r")...)
	got, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if string(got) != "OK\r" {
		t.Fatalf("frame = %q, want %q", string(got), "OK\r")
	}
	if r.Dropped() != 2 {
		t.Fatalf("Dropped = %d, want 2", r.Dropped())
	}
}

// TestReaderNoiseOnlyEOF 只有噪声、始终没有 CR，流读尽即返回 io.EOF。
func TestReaderNoiseOnlyEOF(t *testing.T) {
	r := NewReader(&fakeStream{buf: []byte("XXXX")})
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("noise-only should end with io.EOF, got %v", err)
	}
}
