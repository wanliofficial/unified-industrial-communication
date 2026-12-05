package xininternalnet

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
		hi, ok1 := hexVal(s[i])
		lo, ok2 := hexVal(s[i+1])
		if !ok1 || !ok2 {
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

func show(b []byte) string {
	var sb bytes.Buffer
	const hex = "0123456789ABCDEF"
	for i, c := range b {
		if i > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteByte(hex[c>>4])
		sb.WriteByte(hex[c&0xf])
	}
	return sb.String()
}

// TestBuildReadWordsGolden 逐字节对照本 codec 自洽构造的字读金帧（逆向、未经真机验证）。
//
//	txid=1 station=1 dataCode=0A addr=0x1234 count=2
//	MBAP = 00 01 | 00 00(协议id) | 00 08(长度=站号+PDU) | 01
//	PDU  = 20 | 0A | 34 12 00(地址低字节在前) | 00 02
//	整帧 = 00 01 00 00 00 08 01 20 0A 34 12 00 00 02
func TestBuildReadWordsGolden(t *testing.T) {
	got, err := BuildReadWords(1, 1, 0x0A, 0x1234, 2)
	if err != nil {
		t.Fatalf("BuildReadWords: %v", err)
	}
	want := hexb(t, "00 01 00 00 00 08 01 20 0A 34 12 00 00 02")
	if !bytes.Equal(got, want) {
		t.Fatalf("frame mismatch:\n got %s\nwant %s", show(got), show(want))
	}
}

// TestBuildWriteWordsGolden 字写金帧（逆向、未经真机验证）。
//
//	PDU = 21 | 0A | 34 12 00 | 00 02 | 34 12 56 78（大端规范化字）
//	长度 = 站号(1)+PDU(11) = 12 = 0x0C
func TestBuildWriteWordsGolden(t *testing.T) {
	got, err := BuildWriteWords(1, 1, 0x0A, 0x1234, []byte{0x34, 0x12, 0x56, 0x78})
	if err != nil {
		t.Fatalf("BuildWriteWords: %v", err)
	}
	want := hexb(t, "00 01 00 00 00 0C 01 21 0A 34 12 00 00 02 34 12 56 78")
	if !bytes.Equal(got, want) {
		t.Fatalf("frame mismatch:\n got %s\nwant %s", show(got), show(want))
	}
}

// TestBuildReadBitsGolden 位读金帧（逆向、未经真机验证）。
func TestBuildReadBitsGolden(t *testing.T) {
	got, err := BuildReadBits(2, 1, 0x55, 0x0001, 8)
	if err != nil {
		t.Fatalf("BuildReadBits: %v", err)
	}
	want := hexb(t, "00 02 00 00 00 08 01 1E 55 01 00 00 00 08")
	if !bytes.Equal(got, want) {
		t.Fatalf("frame mismatch:\n got %s\nwant %s", show(got), show(want))
	}
}

// TestBuildWriteBitsGolden 位写金帧，8 位打包 1 字节（逆向、未经真机验证）。
func TestBuildWriteBitsGolden(t *testing.T) {
	got, err := BuildWriteBits(3, 1, 0x55, 0x0001, 8, []byte{0xFF})
	if err != nil {
		t.Fatalf("BuildWriteBits: %v", err)
	}
	want := hexb(t, "00 03 00 00 00 09 01 1F 55 01 00 00 00 08 FF")
	if !bytes.Equal(got, want) {
		t.Fatalf("frame mismatch:\n got %s\nwant %s", show(got), show(want))
	}
}

// TestReadRequestRoundTrip Build→ParseRequest 互逆。
func TestReadRequestRoundTrip(t *testing.T) {
	raw, err := BuildReadWords(7, 9, 0x0B, 0x0A1B2C, 5)
	if err != nil {
		t.Fatalf("BuildReadWords: %v", err)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.TXID != 7 || req.Station != 9 || req.FC != FCWordRead ||
		req.DataCode != 0x0B || req.Addr != 0x0A1B2C || req.Count != 5 {
		t.Fatalf("req = %+v", req)
	}
}

// TestWriteRequestRoundTrip Build→ParseRequest 互逆（字写）。
func TestWriteRequestRoundTrip(t *testing.T) {
	data := []byte{0x00, 0x01, 0x00, 0x02, 0x00, 0x03}
	raw, err := BuildWriteWords(3, 1, 0x0A, 0x100, data)
	if err != nil {
		t.Fatalf("BuildWriteWords: %v", err)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.FC != FCWordWrite || req.Addr != 0x100 || req.Count != 3 || !bytes.Equal(req.Data, data) {
		t.Fatalf("req = %+v", req)
	}
}

// TestBitRequestRoundTrip 位读/位写 Build→ParseRequest 互逆。
func TestBitRequestRoundTrip(t *testing.T) {
	raw, err := BuildWriteBits(4, 1, 0x55, 0x20, 10, []byte{0xAA, 0x03})
	if err != nil {
		t.Fatalf("BuildWriteBits: %v", err)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.FC != FCBitWrite || req.Addr != 0x20 || req.Count != 10 || !bytes.Equal(req.Data, []byte{0xAA, 0x03}) {
		t.Fatalf("req = %+v", req)
	}
}

// TestResponseRoundTrip BuildResponse→ParseResponse 互逆。
func TestResponseRoundTrip(t *testing.T) {
	data := []byte{0x34, 0x12, 0x56, 0x78}
	raw, err := BuildResponse(1, 1, FCWordRead, data)
	if err != nil {
		t.Fatalf("BuildResponse: %v", err)
	}
	want := hexb(t, "00 01 00 00 00 07 01 20 04 34 12 56 78")
	if !bytes.Equal(raw, want) {
		t.Fatalf("response frame mismatch:\n got %s\nwant %s", show(raw), show(want))
	}
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}
	if resp.TXID != 1 || resp.Station != 1 || resp.FC != FCWordRead ||
		resp.ByteCount != 4 || !bytes.Equal(resp.Data, data) {
		t.Fatalf("resp = %+v", resp)
	}
}

// TestParseBadProtocolID 协议 id 非 0 必须报 ErrHeader（不是静默接受）。
func TestParseBadProtocolID(t *testing.T) {
	raw := hexb(t, "00 01 00 01 00 08 01 20 0A 34 12 00 00 02")
	if _, err := ParseRequest(raw); err == nil {
		t.Fatal("bad protocol id accepted")
	}
}

// TestParseErrLength MBAP 长度域大于实际长度必须报 ErrLength。
func TestParseErrLength(t *testing.T) {
	raw := hexb(t, "00 01 00 00 00 08 01 20 0A 34 12 00 00")
	if _, err := ParseResponse(raw); err == nil {
		t.Fatal("short frame accepted")
	}
}

// TestParseUnsupportedFC 未知功能码必须报错（不猜）。
func TestParseUnsupportedFC(t *testing.T) {
	raw := hexb(t, "00 01 00 00 00 08 01 03 0A 34 12 00 00 02")
	if _, err := ParseRequest(raw); err == nil {
		t.Fatal("unsupported fc accepted")
	}
}

// TestFrameLen 定界：长度域 = 站号 + PDU。
func TestFrameLen(t *testing.T) {
	full := hexb(t, "00 01 00 00 00 08 01 20 0A 34 12 00 00 02")
	n, ok := FrameLen(full)
	if !ok || n != len(full) {
		t.Fatalf("FrameLen = (%d,%v), want (%d,true)", n, ok, len(full))
	}
	if _, ok := FrameLen(full[:len(full)-1]); ok {
		t.Fatal("truncated frame reported complete")
	}
	if _, ok := FrameLen([]byte{0x00, 0x01}); ok {
		t.Fatal("short buffer reported complete")
	}
}

// TestBuildRejectsZeroCount 数量为 0 必须拒绝。
func TestBuildRejectsZeroCount(t *testing.T) {
	if _, err := BuildReadWords(1, 1, 0x0A, 0, 0); err == nil {
		t.Fatal("zero count accepted")
	}
	if _, err := BuildWriteWords(1, 1, 0x0A, 0, nil); err == nil {
		t.Fatal("empty write accepted")
	}
}
