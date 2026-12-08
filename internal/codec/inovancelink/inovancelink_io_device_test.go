package inovancelink

// inovancelink_io_device_test.go 补齐十六进制/站号辅助、软元件表、应答分帧 Reader、
// 帧长推导与数据编解码。这些都决定「站号算错 → 打到别的站」「Reader 分帧错 → 迟到
// 应答当本轮结果」「字数推导错 → 读回长度对不齐」等静默故障。纯函数/字节流、零外部输入。

import (
	"bytes"
	"io"
	"testing"
)

// sliceStream 是 transport.Stream 的内存实现。
type sliceStream struct {
	data []byte
	pos  int
}

func (s *sliceStream) Write(_ []byte) error { return nil }

func (s *sliceStream) ReadFull(n int) ([]byte, error) {
	if s.pos >= len(s.data) {
		return nil, io.EOF
	}
	end := s.pos + n
	if end > len(s.data) {
		end = len(s.data)
	}
	b := s.data[s.pos:end]
	s.pos = end
	return b, nil
}

func (s *sliceStream) Close() error { return nil }

// --- device.go -------------------------------------------------------------

func TestKindAndDeviceTable(t *testing.T) {
	if KindWord.String() != "word" || KindBit.String() != "bit" {
		t.Fatalf("Kind.String: %q %q", KindWord.String(), KindBit.String())
	}
	if d, ok := Lookup(" D "); !ok || d.Letter != 'D' || d.Kind != KindWord {
		t.Fatalf("Lookup(\" D \") = %+v, %v", d, ok)
	}
	if d, ok := Lookup("m"); !ok || d.Kind != KindBit {
		t.Fatalf("Lookup(m) = %+v, %v", d, ok)
	}
	if _, ok := Lookup("z"); ok {
		t.Fatal("unknown area should be rejected")
	}
	keys := Keys()
	if len(keys) != len(deviceTable) {
		t.Fatalf("Keys len = %d, want %d", len(keys), len(deviceTable))
	}
	for i := 1; i < len(keys); i++ {
		if keys[i-1] > keys[i] {
			t.Fatalf("Keys not sorted: %v", keys)
		}
	}
}

// --- 站号 / 十六进制辅助 ---------------------------------------------------

func TestParseStation(t *testing.T) {
	if v, err := ParseStation("0A"); err != nil || v != 0x0A {
		t.Fatalf("ParseStation(0A) = %d,%v", v, err)
	}
	if v, err := ParseStation("0f"); err != nil || v != 0x0F { // 小写也认
		t.Fatalf("ParseStation(0f) = %d,%v", v, err)
	}
	if _, err := ParseStation("A"); err == nil { // 长度不足
		t.Fatal("short station should fail")
	}
	if _, err := ParseStation("0Z"); err == nil { // 非 hex
		t.Fatal("non-hex station should fail")
	}
	if _, err := ParseStation("FF"); err == nil { // 超出 0F
		t.Fatal("station > 0F should fail")
	}
}

func TestHexHelpers(t *testing.T) {
	if v, err := parseHexByte("AF"); err != nil || v != 0xAF {
		t.Fatalf("parseHexByte(AF) = %#x,%v", v, err)
	}
	if _, err := parseHexByte("A"); err == nil {
		t.Fatal("1-char hex byte should fail")
	}
	if v, err := parseHex2("aF"); err != nil || v != 0xAF {
		t.Fatalf("parseHex2(aF) = %#x,%v", v, err)
	}
	if _, err := parseHex2("Z1"); err == nil {
		t.Fatal("non-hex digit should fail")
	}
	if toUpper('a') != 'A' || toUpper('D') != 'D' || toUpper('0') != '0' {
		t.Fatal("toUpper misbehaves")
	}
	if !isDeviceLetter('d') || !isDeviceLetter('X') || isDeviceLetter('Z') {
		t.Fatal("isDeviceLetter misbehaves")
	}
}

// --- 帧长推导 --------------------------------------------------------------

func TestFrameLenEdges(t *testing.T) {
	if _, ok := FrameLen([]byte{STX, '0', '0'}); ok {
		t.Fatal("no ETX should be false")
	}
	if _, ok := FrameLen([]byte{STX, ETX}); ok {
		t.Fatal("ETX without 2 SUM bytes should be false")
	}
	if n, ok := FrameLen([]byte{STX, ETX, 'A', 'B'}); !ok || n != 4 {
		t.Fatalf("FrameLen full = %d,%v, want 4,true", n, ok)
	}
	// 超 maxFrame 仍无 ETX：必须放弃，不能无限等。
	big := append([]byte{STX}, bytes.Repeat([]byte{'0'}, maxFrame+10)...)
	if _, ok := FrameLen(big); ok {
		t.Fatal("over maxFrame without ETX should be false")
	}
}

func TestRequestLenEdges(t *testing.T) {
	if _, ok := RequestLen(make([]byte, 10)); ok {
		t.Fatal("too short should be false")
	}
	wr, _ := BuildReadWords(0, 'D', 106, 1)
	if n, ok := RequestLen(wr); !ok || n != len(wr) {
		t.Fatalf("RequestLen(WR) = %d,%v, want %d,true", n, ok, len(wr))
	}
	ww, _ := BuildWriteWords(0, 'D', 100, []byte{0x12, 0x34, 0x56, 0x78})
	if n, ok := RequestLen(ww); !ok || n != len(ww) {
		t.Fatalf("RequestLen(WW) = %d,%v, want %d,true", n, ok, len(ww))
	}
	// 头部字节不对：非 ENQ。
	bad := append([]byte(nil), wr...)
	bad[0] = 0x00
	if _, ok := RequestLen(bad); ok {
		t.Fatal("non-ENQ should be false")
	}
	// 数量字段非 hex。
	badCnt := append([]byte(nil), wr...)
	badCnt[13], badCnt[14] = 'Z', '0'
	if _, ok := RequestLen(badCnt); ok {
		t.Fatal("non-hex count should be false")
	}
	// 未实现的命令（BR）：长度无法推导。
	br := append([]byte(nil), wr...)
	br[5], br[6] = 'B', 'R'
	if _, ok := RequestLen(br); ok {
		t.Fatal("BR command should be false")
	}
	// 声明了数据但缓冲区不够（截断）。
	if _, ok := RequestLen(ww[:len(ww)-2]); ok {
		t.Fatal("truncated WW should be false")
	}
}

// --- 数据编解码 ------------------------------------------------------------

func TestDecodeEncodeWords(t *testing.T) {
	got, err := DecodeWords("D4310012")
	if err != nil {
		t.Fatalf("DecodeWords: %v", err)
	}
	if !bytes.Equal(got, []byte{0xD4, 0x31, 0x00, 0x12}) {
		t.Fatalf("DecodeWords = % X", got)
	}
	if enc, err := EncodeWords(got); err != nil || enc != "D4310012" {
		t.Fatalf("EncodeWords = %q,%v", enc, err)
	}
	if _, err := DecodeWords("D43"); err == nil { // 非 4 的倍数
		t.Fatal("odd word data should fail")
	}
	if _, err := DecodeWords("G431"); err == nil { // 高字节非 hex
		t.Fatal("non-hex high byte should fail")
	}
	if _, err := DecodeWords("D4G1"); err == nil { // 低字节非 hex
		t.Fatal("non-hex low byte should fail")
	}
	if _, err := EncodeWords([]byte{0x01}); err == nil { // 奇数字节
		t.Fatal("odd byte encode should fail")
	}
}

// --- Reader ----------------------------------------------------------------

func TestReaderDropsNoiseAndFrames(t *testing.T) {
	frame, _ := BuildResponse(0, []byte{0xD4, 0x31})
	r := NewReader(&sliceStream{data: append([]byte{0xAA, 0xBB}, frame...)})
	got, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if !bytes.Equal(got, frame) {
		t.Fatalf("frame mismatch: got %X", got)
	}
	if r.Dropped() != 2 || r.Buffered() != 0 {
		t.Fatalf("Dropped=%d Buffered=%d, want 2/0", r.Dropped(), r.Buffered())
	}
}

func TestReaderSkipsLeadingBufNoise(t *testing.T) {
	frame, _ := BuildResponse(0, []byte{0xD4, 0x31})
	r := NewReader(&sliceStream{})
	r.buf = append([]byte{0x00, 0x11}, frame...)
	got, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if !bytes.Equal(got, frame) {
		t.Fatalf("frame mismatch: got %X", got)
	}
	if r.Dropped() != 2 {
		t.Fatalf("Dropped = %d, want 2", r.Dropped())
	}
}

func TestReaderTruncatedThenEOF(t *testing.T) {
	frame, _ := BuildResponse(0, []byte{0xD4, 0x31})
	r := NewReader(&sliceStream{data: frame[:len(frame)-3]})
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("truncated should yield io.EOF, got %v", err)
	}
}

func TestReaderMaxFrameGuard(t *testing.T) {
	// STX 之后全是 '0'，永不出现 ETX：达到上限即报错，不无限吞字节。
	r := NewReader(&sliceStream{data: append([]byte{STX}, bytes.Repeat([]byte{'0'}, maxFrame+10)...)})
	_, err := r.Next()
	if err == nil || !bytes.Contains([]byte(err.Error()), []byte("no ETX+SUM")) {
		t.Fatalf("over maxFrame should error, got %v", err)
	}
}

// TestReaderNoiseOnlyEOF 只有噪声、始终没有 STX 时，流读尽即返回 io.EOF
// （覆盖「扫帧头阶段的 ReadFull 失败」分支）。
func TestReaderNoiseOnlyEOF(t *testing.T) {
	r := NewReader(&sliceStream{data: []byte{0xAA, 0xBB}})
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("noise-only stream should end with io.EOF, got %v", err)
	}
}
