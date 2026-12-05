package ineasy

import (
	"bytes"
	"strings"
	"testing"
)

// hexb 把十六进制字符串（可含空格）解成字节切片。
func hexb(t *testing.T, s string) []byte {
	t.Helper()
	s = strings.ReplaceAll(s, " ", "")
	out := make([]byte, 0, len(s)/2)
	for i := 0; i+1 < len(s); i += 2 {
		hi, lok1 := hexVal(s[i])
		lo, lok2 := hexVal(s[i+1])
		if !lok1 || !lok2 {
			t.Fatalf("bad hex at %d: %q", i, s[i:i+2])
		}
		out = append(out, hi<<4|lo)
	}
	return out
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	}
	return 0, false
}

// show 把字节渲染成 "AA BB …"。
func show(b []byte) string {
	var sb bytes.Buffer
	for i, c := range b {
		if i > 0 {
			sb.WriteByte(' ')
		}
		const hex = "0123456789ABCDEF"
		sb.WriteByte(hex[c>>4])
		sb.WriteByte(hex[c&0xf])
	}
	return sb.String()
}

// TestBuildReadGolden 逐字节对照本 codec 自洽构造的读请求金帧（逆向、未经真机验证）。
//
//	读 addr=0x0A00, count=1 → PDU = 01 00 0A 00 01 00
//	len = 6（含功能码）；CRC16-Modbus(PDU) = 0x8203 → 低字节在前 03 82
//	整帧 = AA BB 06 00 01 00 0A 00 01 00 03 82
//
// 注意：ADR §3.4 博客示例 `AA BB 06 00 01 00 00 0A 00 XX XX` 的地址字节序与本 codec
// 假设不同（博客示例地址 `00 00 0A` vs 本 codec 小端 `00 0A 00`）。这正是 B 档未经
// 真机验证的体现——字节序是假设，需真机核对。
func TestBuildReadGolden(t *testing.T) {
	got, err := BuildRead(0x0A00, 1)
	if err != nil {
		t.Fatalf("BuildRead: %v", err)
	}
	want := hexb(t, "AA BB 06 00 01 00 0A 00 01 00 03 82")
	if !bytes.Equal(got, want) {
		t.Fatalf("frame mismatch:\n got %s\nwant %s", show(got), show(want))
	}
}

// TestReadRoundTrip Build→Parse 互逆（读应答）。
func TestReadRoundTrip(t *testing.T) {
	req, err := BuildRead(0x1234, 3)
	if err != nil {
		t.Fatalf("BuildRead: %v", err)
	}
	// 应答：fc=01 + 3 字（小端）。
	payload := []byte{0x34, 0x12, 0x78, 0x56, 0xBC, 0x9A}
	resp, err := BuildResponse(FcRead, payload)
	if err != nil {
		t.Fatalf("BuildResponse: %v", err)
	}
	pr, err := ParseResponse(resp)
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}
	if pr.FC != FcRead {
		t.Fatalf("FC = %02X, want 01", pr.FC)
	}
	words := pr.Words()
	want := []uint16{0x1234, 0x5678, 0x9ABC}
	if len(words) != len(want) {
		t.Fatalf("Words = %v, want %v", words, want)
	}
	for i := range want {
		if words[i] != want[i] {
			t.Fatalf("Word[%d] = %04X, want %04X", i, words[i], want[i])
		}
	}
	_ = req
}

// TestWriteSingleRoundTrip 写单请求 Build→Parse 互逆。
func TestWriteSingleRoundTrip(t *testing.T) {
	got, err := BuildWriteSingle(0x100, 0xBEEF)
	if err != nil {
		t.Fatalf("BuildWriteSingle: %v", err)
	}
	req, err := ParseRequest(got)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.FC != FcWriteSingle || req.Addr != 0x100 || req.Value != 0xBEEF {
		t.Fatalf("req = {fc:%02X addr:%X val:%04X}, want {02 100 BEEF}", req.FC, req.Addr, req.Value)
	}
}

// TestWriteMultiRoundTrip 批写请求 Build→Parse 互逆。
func TestWriteMultiRoundTrip(t *testing.T) {
	words := []byte{0xEF, 0xBE, 0xAD, 0xDE} // 2 字小端：0xBEEF, 0xDEAD
	got, err := BuildWriteMulti(0, words)
	if err != nil {
		t.Fatalf("BuildWriteMulti: %v", err)
	}
	req, err := ParseRequest(got)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.FC != FcWriteMulti || req.Addr != 0 || req.Count != 2 {
		t.Fatalf("req = {fc:%02X addr:%X count:%d}, want {03 0 2}", req.FC, req.Addr, req.Count)
	}
	if !bytes.Equal(req.Data, words) {
		t.Fatalf("Data = % X, want % X", req.Data, words)
	}
}

// TestParseBadCRC CRC 改一位必须报 ErrChecksum（不是静默接受）。
func TestParseBadCRC(t *testing.T) {
	raw := hexb(t, "AA BB 06 00 01 00 0A 00 01 00 03 82")
	raw[len(raw)-1] ^= 0xFF
	_, err := ParseResponse(raw)
	if _, ok := err.(*ErrChecksum); !ok {
		t.Fatalf("err = %v, want *ErrChecksum", err)
	}
}

// TestFrameLen 定界：len 域 + CRC。
func TestFrameLen(t *testing.T) {
	full := hexb(t, "AA BB 06 00 01 00 0A 00 01 00 03 82")
	n, ok := FrameLen(full)
	if !ok || n != len(full) {
		t.Fatalf("FrameLen = (%d,%v), want (%d,true)", n, ok, len(full))
	}
	if _, ok := FrameLen(full[:len(full)-1]); ok {
		t.Fatal("truncated frame reported complete")
	}
	if _, ok := FrameLen([]byte{0x12, 0x34}); ok {
		t.Fatal("non-header reported complete")
	}
}

// TestParseBadHeader 帧头错误必须报 ErrHeader。
func TestParseBadHeader(t *testing.T) {
	raw := hexb(t, "00 BB 06 00 01 00 0A 00 01 00 03 82")
	if _, err := ParseResponse(raw); err == nil {
		t.Fatal("bad header accepted")
	}
}

// TestParseErrLength len 不足必须报 ErrLength。
func TestParseErrLength(t *testing.T) {
	raw := hexb(t, "AA BB 06 00 01 00 0A 00 01 00") // 缺 CRC
	if _, err := ParseResponse(raw); err == nil {
		t.Fatal("short frame accepted")
	}
}
