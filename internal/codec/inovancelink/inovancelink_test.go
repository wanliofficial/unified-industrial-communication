package inovancelink

import (
	"bytes"
	"testing"
)

// hexFrame 把十六进制字符串（可含空格）解成字节切片，便于逐字节对照。
func hexFrame(t *testing.T, s string) []byte {
	t.Helper()
	s = stripSpaces(s)
	if len(s)%2 != 0 {
		t.Fatalf("odd hex length %d", len(s))
	}
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		v, err := parseHexByte(s[i*2 : i*2+2])
		if err != nil {
			t.Fatalf("bad hex at %d: %v", i, err)
		}
		out[i] = v
	}
	return out
}

func stripSpaces(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != ' ' {
			out = append(out, s[i])
		}
	}
	return string(out)
}

// TestBuildReadWordsGolden 逐字节对照公开的 FX-Links 读字请求帧：
// 站号 0、WR、读 D106 一个字。
// 05 30 30 46 46 57 52 30 44 30 31 30 36 30 31 33 31
// 末尾 SUM=0x31 由「站号..数量」累加 0x331 取低字节得到（已复算）。
func TestBuildReadWordsGolden(t *testing.T) {
	got, err := BuildReadWords(0, 'D', 106, 1)
	if err != nil {
		t.Fatalf("BuildReadWords: %v", err)
	}
	want := hexFrame(t, "05 30 30 46 46 57 52 30 44 30 31 30 36 30 31 33 31")
	if !bytes.Equal(got, want) {
		t.Fatalf("frame mismatch:\n got %X\nwant %X", got, want)
	}
}

// TestParseResponseGolden 解析并逐字段校验公开的 FX-Links 应答帧：
// 站号 0、数据 "D431"（=54321）、SUM=0xCB（「站号..ETX」累加 0x1CB 取低字节）。
func TestParseResponseGolden(t *testing.T) {
	raw := hexFrame(t, "02 30 30 46 46 44 34 33 31 03 43 42")
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}
	if resp.Station != 0 {
		t.Fatalf("Station = %d, want 0", resp.Station)
	}
	if resp.Data != "D431" {
		t.Fatalf("Data = %q, want D431", resp.Data)
	}
	if resp.Words() != 1 {
		t.Fatalf("Words = %d, want 1", resp.Words())
	}
	words, err := DecodeWords(resp.Data)
	if err != nil {
		t.Fatalf("DecodeWords: %v", err)
	}
	if !bytes.Equal(words, []byte{0xD4, 0x31}) {
		t.Fatalf("DecodeWords = %X, want D431 high-first -> D4 31", words)
	}
}

// TestParseResponseBadSum SUM 改一位必须报 ChecksumError（不是静默接受）。
func TestParseResponseBadSum(t *testing.T) {
	raw := hexFrame(t, "02 30 30 46 46 44 34 33 31 03 43 42")
	raw[len(raw)-1] = '0' // 把 "CB" 的 B 改成 '0' → 和值变了
	_, err := ParseResponse(raw)
	if _, ok := err.(*ChecksumError); !ok {
		t.Fatalf("err = %v, want *ChecksumError", err)
	}
}

// TestParseResponseBadHeader 头不是 STX / 无 ETX 都必须报错。
func TestParseResponseBadHeader(t *testing.T) {
	raw := hexFrame(t, "02 30 30 46 46 44 34 33 31 03 43 42")
	bad := append([]byte(nil), raw...)
	bad[0] = 0x99
	if _, err := ParseResponse(bad); err == nil {
		t.Fatal("bad header accepted")
	}
	noETX := append([]byte(nil), raw...)
	noETX[len(noETX)-3] = '0'
	if _, err := ParseResponse(noETX); err == nil {
		t.Fatal("frame without ETX accepted")
	}
}

// TestFrameLen 应答帧定界：完整 12 字节；截断返回 false。
func TestFrameLen(t *testing.T) {
	full := hexFrame(t, "02 30 30 46 46 44 34 33 31 03 43 42")
	n, ok := FrameLen(full)
	if !ok || n != len(full) {
		t.Fatalf("FrameLen(full) = (%d,%v), want (%d,true)", n, ok, len(full))
	}
	if _, ok := FrameLen(full[:len(full)-1]); ok {
		t.Fatal("truncated frame reported complete")
	}
	if _, ok := FrameLen([]byte{0x02, 0x30, 0x30}); ok {
		t.Fatal("header-only reported complete")
	}
}

// TestRequestLen 请求帧定界：WR 请求 17 字节；WW 请求 = 17 + 4×字数。
func TestRequestLen(t *testing.T) {
	wr := hexFrame(t, "05 30 30 46 46 57 52 30 44 30 31 30 36 30 31 33 31")
	n, ok := RequestLen(wr)
	if !ok || n != len(wr) {
		t.Fatalf("RequestLen(WR) = (%d,%v), want (%d,true)", n, ok, len(wr))
	}

	ww, err := BuildWriteWords(0, 'D', 0, []byte{0xD4, 0x31})
	if err != nil {
		t.Fatalf("BuildWriteWords: %v", err)
	}
	n, ok = RequestLen(ww)
	if !ok || n != len(ww) {
		t.Fatalf("RequestLen(WW) = (%d,%v), want (%d,true)", n, ok, len(ww))
	}
	// WW 帧 = 15 头 + 4 数据 + 2 SUM = 21。
	if len(ww) != 21 {
		t.Fatalf("WW frame len = %d, want 21", len(ww))
	}
}

// TestBuildWriteWordsSum 写帧自带 SUM 必须等于「ENQ 之后..SUM 之前」的累加和。
func TestBuildWriteWordsSum(t *testing.T) {
	frame, err := BuildWriteWords(0, 'D', 0, []byte{0xD4, 0x31})
	if err != nil {
		t.Fatalf("BuildWriteWords: %v", err)
	}
	want := Sum(frame[1 : len(frame)-2])
	got, err := parseHexByte(string(frame[len(frame)-2:]))
	if err != nil {
		t.Fatalf("bad SUM field: %v", err)
	}
	if got != want {
		t.Fatalf("SUM = %02X, want %02X", got, want)
	}
	// 数据区 "D431" 出现在线上。
	if !bytes.Contains(frame, []byte("D431")) {
		t.Fatalf("frame lacks D431 data: %q", frame)
	}
}

// TestEncodeDecodeWordsRoundTrip 编码再解码回到原字节。
func TestEncodeDecodeWordsRoundTrip(t *testing.T) {
	src := []byte{0x12, 0x34, 0xAB, 0xCD}
	enc, err := EncodeWords(src)
	if err != nil {
		t.Fatalf("EncodeWords: %v", err)
	}
	if enc != "1234ABCD" {
		t.Fatalf("EncodeWords = %q, want 1234ABCD", enc)
	}
	dec, err := DecodeWords(enc)
	if err != nil {
		t.Fatalf("DecodeWords: %v", err)
	}
	if !bytes.Equal(dec, src) {
		t.Fatalf("roundtrip = %X, want %X", dec, src)
	}
}

// TestStationHex 站号是十六进制：10 写成 "0A"，不是 "10"。
func TestStationHex(t *testing.T) {
	s, err := formatStation(10)
	if err != nil {
		t.Fatalf("formatStation(10): %v", err)
	}
	if s != "0A" {
		t.Fatalf("formatStation(10) = %q, want 0A", s)
	}
	got, err := ParseStation("0A")
	if err != nil || got != 10 {
		t.Fatalf("ParseStation(0A) = (%d,%v), want (10,nil)", got, err)
	}
	if _, err := formatStation(16); err == nil {
		t.Fatal("station 16 accepted, want range error")
	}
}

// TestBuildReadWordsRejects 越界/未知设备必须报错，不静默。
func TestBuildReadWordsRejects(t *testing.T) {
	if _, err := BuildReadWords(0, 'D', 0, 0); err == nil {
		t.Fatal("count 0 accepted")
	}
	if _, err := BuildReadWords(0, 'D', 0, MaxWords+1); err == nil {
		t.Fatal("count > MaxWords accepted")
	}
	if _, err := BuildReadWords(0, 'D', 10000, 1); err == nil {
		t.Fatal("addr 10000 accepted")
	}
	if _, err := BuildReadWords(0, '#', 0, 1); err == nil {
		t.Fatal("bad device letter accepted")
	}
	if _, err := BuildReadWords(16, 'D', 0, 1); err == nil {
		t.Fatal("station 16 accepted")
	}
}

// TestBuildWriteWordsRejects 奇数/空字节必须报错。
func TestBuildWriteWordsRejects(t *testing.T) {
	if _, err := BuildWriteWords(0, 'D', 0, nil); err == nil {
		t.Fatal("empty data accepted")
	}
	if _, err := BuildWriteWords(0, 'D', 0, []byte{0x01}); err == nil {
		t.Fatal("odd data accepted")
	}
}
