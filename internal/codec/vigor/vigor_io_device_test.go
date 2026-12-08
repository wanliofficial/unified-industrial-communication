package vigor

// vigor_io_device_test.go 补齐 vigor.go 的元件码/校验辅助、device.go 的区表查询、
// io.go 的流分帧 Reader。它们都是纯函数/字节流解析：元件码算错就是读到别的寄存器，
// Reader 分帧错就会把迟到应答当本轮结果或无限吞字节——都是「静默错点位/挂死」根源。

import (
	"bytes"
	"io"
	"testing"
)

// --- device.go -------------------------------------------------------------

func TestKindString(t *testing.T) {
	if got := KindWord.String(); got != "word" {
		t.Fatalf("KindWord.String = %q", got)
	}
	if got := KindBit.String(); got != "bit" {
		t.Fatalf("KindBit.String = %q", got)
	}
}

func TestDeviceLookupAndKeys(t *testing.T) {
	// 大小写不敏感 + 去空白。
	if d, ok := Lookup(" D "); !ok || d.Area != "d" || d.Kind != KindWord {
		t.Fatalf("Lookup(\" D \") = %+v, %v", d, ok)
	}
	if d, ok := Lookup("SM"); !ok || d.Kind != KindBit {
		t.Fatalf("Lookup(SM) = %+v, %v", d, ok)
	}
	if _, ok := Lookup("nope"); ok {
		t.Fatal("unknown area should be rejected")
	}
	keys := Keys()
	if len(keys) != len(deviceTable) {
		t.Fatalf("Keys len = %d, want %d", len(keys), len(deviceTable))
	}
	seen := map[string]bool{}
	for i, k := range keys {
		seen[k] = true
		if i > 0 && keys[i-1] > k {
			t.Fatalf("Keys not sorted at %d: %q > %q", i, keys[i-1], k)
		}
	}
	for _, want := range []string{"d", "sd", "r", "t", "c", "x", "y", "m", "s", "sm"} {
		if !seen[want] {
			t.Fatalf("Keys missing %q: %v", want, keys)
		}
	}
}

// --- vigor.go: 元件码 -------------------------------------------------------

func TestWordDeviceCodes(t *testing.T) {
	cases := []struct {
		name     string
		addr     int
		wantOK   bool
		wantName string
		wantType byte
	}{
		{"d", 100, true, "d", 0xA0},
		{"d", 9500, true, "sd", 0xA1}, // D>=9000 归 SD
		{"sd", 100, true, "sd", 0xA1},
		{"r", 100, true, "r", 0xA2},
		{"t", 100, true, "t", 0xA8},
		{"c", 100, true, "c", 0xAC}, // C<200
		{"c", 250, true, "c", 0xAD}, // C>=200 32 位
		{"zzz", 0, false, "", 0},
	}
	for _, c := range cases {
		got, ok := wordDevice(c.name, c.addr)
		if ok != c.wantOK {
			t.Fatalf("wordDevice(%q,%d) ok=%v, want %v", c.name, c.addr, ok, c.wantOK)
		}
		if !ok {
			continue
		}
		if got.name != c.wantName || got.code[0] != c.wantType || !got.isWord {
			t.Fatalf("wordDevice(%q,%d) = %+v, want name %q type %02X",
				c.name, c.addr, got, c.wantName, c.wantType)
		}
	}
	// D100 的 4 字节元件码 A0 00 01 00（"000100" 倒序 BCD）。
	if got, _ := wordDevice("d", 100); got.code != [4]byte{0xA0, 0x00, 0x01, 0x00} {
		t.Fatalf("D100 code = % X", got.code)
	}
}

func TestBitDeviceCodes(t *testing.T) {
	cases := []struct {
		name     string
		addr     int
		wantName string
		wantType byte
	}{
		{"x", 15, "x", 0x90},
		{"y", 1, "y", 0x91},
		{"m", 100, "m", 0x92},
		{"m", 9500, "sm", 0x94}, // M>=9000 归 SM（地址归 0）
		{"s", 1, "s", 0x93},
		{"sm", 1, "sm", 0x94},
	}
	for _, c := range cases {
		got, ok := bitDevice(c.name, c.addr, 0)
		if !ok {
			t.Fatalf("bitDevice(%q,%d) should be ok", c.name, c.addr)
		}
		if got.name != c.wantName || got.code[0] != c.wantType || got.isWord {
			t.Fatalf("bitDevice(%q,%d) = %+v, want name %q type %02X", c.name, c.addr, got, c.wantName, c.wantType)
		}
	}
	if _, ok := bitDevice("d", 0, 0); ok {
		t.Fatal("word area should not be a bit device")
	}
	if got, _ := bitDevice("x", 15, 0); got.code != [4]byte{0x90, 0x15, 0x00, 0x00} {
		t.Fatalf("X15 code = % X", got.code)
	}
}

func TestBCDAndHexHelpers(t *testing.T) {
	// 越界地址兜底全 0，不 panic。
	if got := bcd0(-1); got != [3]byte{} {
		t.Fatalf("bcd0(-1) = % X", got)
	}
	if got := bcd0(1000000); got != [3]byte{} {
		t.Fatalf("bcd0(1000000) = % X", got)
	}
	if got := bcd0(1234); got != [3]byte{0x34, 0x12, 0x00} {
		t.Fatalf("bcd0(1234) = % X, want 34 12 00", got)
	}
	// hexNibble 只认数字，其它回落 0。
	if hexNibble('7') != 7 || hexNibble('a') != 0 || hexNibble(0x00) != 0 {
		t.Fatal("hexNibble misbehaves")
	}
	// hexVal 认大小写与数字，非法字符 false。
	if v, ok := hexVal('A'); !ok || v != 10 {
		t.Fatalf("hexVal(A) = %d,%v", v, ok)
	}
	if v, ok := hexVal('a'); !ok || v != 10 {
		t.Fatalf("hexVal(a) = %d,%v", v, ok)
	}
	if v, ok := hexVal('9'); !ok || v != 9 {
		t.Fatalf("hexVal(9) = %d,%v", v, ok)
	}
	if _, ok := hexVal('G'); ok {
		t.Fatal("hexVal(G) should be invalid")
	}
	// parseBCC 过短 / 非法字符。
	if _, err := parseBCC([]byte{'0'}); err == nil {
		t.Fatal("1-byte BCC should be rejected")
	}
	if _, err := parseBCC([]byte{'G', 'G'}); err == nil {
		t.Fatal("non-hex BCC should be rejected")
	}
}

func TestBuildReadWordsErrorPaths(t *testing.T) {
	if _, err := BuildReadWords(0, "d", 0, 0); err == nil {
		t.Fatal("count 0 should be rejected")
	}
	if _, err := BuildReadWords(0, "d", 0, MaxWords+1); err == nil {
		t.Fatal("count > MaxWords should be rejected")
	}
	if _, err := BuildReadWords(0, "x", 0, 1); err == nil {
		t.Fatal("bit area for word read should be rejected")
	}
}

// --- io.go: 流分帧 ---------------------------------------------------------

// sliceStream 是 transport.Stream 的内存实现，供 Reader 分帧测试。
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

// TestReaderDropsNoiseAndFrames 领先噪声被丢弃，随后取出一整帧应答。
func TestReaderDropsNoiseAndFrames(t *testing.T) {
	frame, _ := BuildResponse(1, []byte{0x12, 0x34})
	data := append([]byte{0xAA, 0xBB}, frame...)
	r := NewReader(&sliceStream{data: data})
	if r.Buffered() != 0 || r.Dropped() != 0 {
		t.Fatalf("fresh reader should be empty: buf=%d dropped=%d", r.Buffered(), r.Dropped())
	}
	got, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if !bytes.Equal(got, frame) {
		t.Fatalf("frame mismatch:\n got %s\nwant %s", show(got), show(frame))
	}
	if r.Dropped() != 2 {
		t.Fatalf("Dropped = %d, want 2", r.Dropped())
	}
	if r.Buffered() != 0 {
		t.Fatalf("Buffered = %d, want 0", r.Buffered())
	}
}

// TestReaderFramesRequest 请求帧（DLE STX）也经 RequestLen 分支取出。
func TestReaderFramesRequest(t *testing.T) {
	frame, _ := BuildReadWords(0, "d", 1234, 5)
	r := NewReader(&sliceStream{data: frame})
	got, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if !bytes.Equal(got, frame) {
		t.Fatalf("request frame mismatch:\n got %s\nwant %s", show(got), show(frame))
	}
}

// TestReaderTruncatedThenEOF 帧不完整且流已尽 → 返回 io.EOF。
func TestReaderTruncatedThenEOF(t *testing.T) {
	frame, _ := BuildResponse(0, nil)
	r := NewReader(&sliceStream{data: frame[:len(frame)-3]}) // 缺尾部
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("truncated frame should yield io.EOF, got %v", err)
	}
}

// TestReaderMaxFrameGuard 迟迟没有 DLE ETX 时按 maxFrame 上限拒绝，避免无限吞字节。
func TestReaderMaxFrameGuard(t *testing.T) {
	r := NewReader(&sliceStream{data: append([]byte{DLE, ACK}, make([]byte, 32)...)})
	r.maxFrame = 8
	_, err := r.Next()
	if err == nil || !bytes.Contains([]byte(err.Error()), []byte("no DLE ETX")) {
		t.Fatalf("over maxFrame should error, got %v", err)
	}
}

// --- FrameLen / RequestLen 边界 --------------------------------------------

func TestFrameLenAndRequestLenEdges(t *testing.T) {
	if _, ok := FrameLen(nil); ok {
		t.Fatal("FrameLen(nil) should be false")
	}
	if _, ok := FrameLen([]byte{DLE}); ok {
		t.Fatal("FrameLen(single byte) should be false")
	}
	// 命令区含转义 DLE（10 10）：分帧必须跳过，不能把 10 10 的第二个 10 当帧尾。
	esc, err := BuildResponse(0, []byte{0x10, 0x20}) // 数据里有 0x10，线上转义成 10 10
	if err != nil {
		t.Fatalf("BuildResponse: %v", err)
	}
	if n, ok := FrameLen(esc); !ok || n != len(esc) {
		t.Fatalf("FrameLen(escaped) = %d,%v, want %d,true", n, ok, len(esc))
	}
	// DLE ETX 之后只剩 1 字节 BCC → 不完整。
	if n, ok := FrameLen(esc[:len(esc)-1]); ok || n != 0 {
		t.Fatalf("FrameLen(short BCC) = %d,%v, want 0,false", n, ok)
	}
	// 只有 DLE 没有 ETX → 一直不完整。
	if _, ok := FrameLen([]byte{DLE, ACK, 0x00, 0x01}); ok {
		t.Fatal("FrameLen without DLE ETX should be false")
	}

	if _, ok := RequestLen(nil); ok {
		t.Fatal("RequestLen(nil) should be false")
	}
	if _, ok := RequestLen([]byte{DLE}); ok {
		t.Fatal("RequestLen(single byte) should be false")
	}
	reqEsc, _ := BuildWriteWords(0, "d", 0, []byte{0x00, 0x10}) // 数据含 0x10 → 转义
	if n, ok := RequestLen(reqEsc); !ok || n != len(reqEsc) {
		t.Fatalf("RequestLen(escaped) = %d,%v, want %d,true", n, ok, len(reqEsc))
	}
	if _, ok := RequestLen([]byte{DLE, STX, 0x00, 0x01}); ok {
		t.Fatal("RequestLen without DLE ETX should be false")
	}
}

// TestReaderEOFWhileScanning 只有噪声、始终没有 DLE 帧头时，流读尽即返回 io.EOF
// （覆盖「扫帧头阶段的 ReadFull 失败」分支）。
func TestReaderEOFWhileScanning(t *testing.T) {
	r := NewReader(&sliceStream{data: []byte{0xAA, 0xBB}})
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("noise-only stream should end with io.EOF, got %v", err)
	}
}

// TestNonHexBCCAndDanglingDLE 覆盖解帧里 parseBCC 与 unescape 的错误返回（非 hex
// 校验码、命令区悬空 DLE），两条都发生在做任何字段解释之前、必须 fail-closed。
func TestNonHexBCCAndDanglingDLE(t *testing.T) {
	// 请求：合法帧但把末两字节 BCC 改成非 hex。
	req, _ := BuildReadWords(0, "d", 1234, 5)
	bad := append([]byte(nil), req...)
	bad[len(bad)-2], bad[len(bad)-1] = 'G', 'G'
	if _, err := ParseRequest(bad); err == nil || !bytes.Contains([]byte(err.Error()), []byte("bad BCC")) {
		t.Fatalf("non-hex request BCC should fail: %v", err)
	}
	// 应答：命令区悬空 DLE（10 后不是 10）。
	dangling := []byte{DLE, ACK, 0x10, 0x00, DLE, ETX, '0', '0'}
	if _, err := ParseResponse(dangling); err == nil || !bytes.Contains([]byte(err.Error()), []byte("dangling DLE")) {
		t.Fatalf("dangling DLE response should fail: %v", err)
	}
	// 应答：合法帧但末两字节 BCC 非 hex。
	resp, _ := BuildResponse(0, nil)
	badResp := append([]byte(nil), resp...)
	badResp[len(badResp)-2], badResp[len(badResp)-1] = 'G', 'G'
	if _, err := ParseResponse(badResp); err == nil || !bytes.Contains([]byte(err.Error()), []byte("bad BCC")) {
		t.Fatalf("non-hex response BCC should fail: %v", err)
	}
}

// TestReaderSkipsLeadingBufNoise 若缓冲区里帧头前已残留噪声（例如上一轮拼接留下），
// Next 应先丢弃这段前导字节再取帧，而不是把整段当一帧。直接预置 r.buf 模拟该状态。
func TestReaderSkipsLeadingBufNoise(t *testing.T) {
	frame, _ := BuildResponse(0, nil)
	r := NewReader(&sliceStream{}) // 不再从流里读：帧已在 buf
	r.buf = append([]byte{0x00, 0xFF}, frame...)
	got, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if !bytes.Equal(got, frame) {
		t.Fatalf("frame mismatch:\n got %s\nwant %s", show(got), show(frame))
	}
	if r.Dropped() != 2 {
		t.Fatalf("Dropped = %d, want 2", r.Dropped())
	}
	if r.Buffered() != 0 {
		t.Fatalf("Buffered = %d, want 0", r.Buffered())
	}
}
