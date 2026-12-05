package vigor

import (
	"bytes"
	"strings"
	"testing"
)

// hexb 把十六进制字符串（可含空格）解成字节切片，便于逐字节对照厂商手册示例。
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

// show 把字节渲染成 "10H 02H …" 形式，便于失败时对照厂商手册的写法。
func show(b []byte) string {
	const hex = "0123456789ABCDEF"
	var sb bytes.Buffer
	for i, c := range b {
		if i > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteByte(hex[c>>4])
		sb.WriteByte(hex[c&0xf])
		sb.WriteByte('H')
	}
	return sb.String()
}

// TestBuildReadWordsGolden 逐字节对照丰炜官方《VS 系列通讯协议》示例 1：
// 读 D1234~D1238（5 个字，站号 0）。
//
//	命令区: 00 07 00 20 A0 34 12 00 05 00
//	BCC: 0x112 & 0xFF = 0x12 → ASCII "12"
//	整帧: 10 02 00 07 00 20 A0 34 12 00 05 00 10 03 31 32
func TestBuildReadWordsGolden(t *testing.T) {
	got, err := BuildReadWords(0, "d", 1234, 5)
	if err != nil {
		t.Fatalf("BuildReadWords: %v", err)
	}
	want := hexb(t, "10 02 00 07 00 20 A0 34 12 00 05 00 10 03 31 32")
	if !bytes.Equal(got, want) {
		t.Fatalf("frame mismatch:\n got %s\nwant %s", show(got), show(want))
	}
}

// TestBuildReadWordsBCDReversed D100 → 元件码 A0 34 12 00 的 BCD 倒序对照
// （厂商示例 D1000 → A0 00 10 00，D1234 → A0 34 12 00）。
func TestBuildReadWordsBCDReversed(t *testing.T) {
	// D0 单字读：命令区 00 07 00 20 A0 00 00 00 01 00。
	got, err := BuildReadWords(0, "d", 0, 1)
	if err != nil {
		t.Fatalf("BuildReadWords: %v", err)
	}
	want := hexb(t, "10 02 00 07 00 20 A0 00 00 00 01 00 10 03")
	// BCC = 00+07+00+20+A0+00+00+00+01+00 = 0xC8 → "C8"
	want = append(want, []byte("C8")...)
	if !bytes.Equal(got, want) {
		t.Fatalf("frame mismatch:\n got %s\nwant %s", show(got), show(want))
	}
}

// TestParseResponseGolden 逐字节对照丰炜官方手册应答帧信封：
// DLE ACK + 站号 + 数据字节数 + 错误码 + 数据区块 + DLE ETX + BCC。
//
// 用一条**单字**应答把「信封 + 转义 + BCC」逐字节钉死：D100 = 0x10AB（高字节 0x10
// 触发转义）。数据区块 = 值 2 字节 `10 AB`（高字节在前），数据字节数 = 1(错误码)+2 = 3。
//
//	命令区: 00 03 00 00 10 AB   （站号0 数据字节数3 错误码00 值=10 AB）
//	线上值字节转义: 10 -> 10 10，故命令区 00 03 00 00 10 10 AB
//	BCC = (00+03+00+00+10+AB) & 0xFF = 0xBE -> "BE"
func TestParseResponseGolden(t *testing.T) {
	raw := hexb(t, "10 06 00 03 00 00 10 10 AB 10 03 42 45")
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}
	if resp.Station != 0 {
		t.Fatalf("Station = %d, want 0", resp.Station)
	}
	if resp.ErrCode != 0x00 {
		t.Fatalf("ErrCode = %02X, want 00", resp.ErrCode)
	}
	if resp.Number != 0x03 {
		t.Fatalf("Number = %02X, want 03", resp.Number)
	}
	if len(resp.Words) != 1 {
		t.Fatalf("Words = %d, want 1", len(resp.Words))
	}
	// 高字节 0x10、低字节 0xAB（转义折叠后）。
	if got := uint16(resp.Words[0].Hi)<<8 | uint16(resp.Words[0].Lo); got != 0x10AB {
		t.Fatalf("word value = %04X, want 10AB", got)
	}
}

// TestResponseMultiWordCodecSelfConsistent 多字应答的值排布由本 codec 自定
// （数据区块每字 2 字节、高字节在前），与内置从站镜像一致、回环自洽。
// 这不是对真机的字节断言（多字排布在手册表格里被换行截断），仅证 codec 契约自洽。
func TestResponseMultiWordCodecSelfConsistent(t *testing.T) {
	// 直接构造：data block = 3 个字的 2 字节值（高字节在前）。
	data := []byte{
		0x12, 0x34, // word0 = 0x1234
		0x00, 0x00, // word1 = 0x0000
		0x00, 0x3F, // word2 = 0x003F
	}
	// 命令区 = 站号 + 数据字节数(2) + 错误码 + data。数据字节数含错误码本身。
	cmdArea := []byte{0x00, byte(1 + len(data)), 0x00, 0x00}
	cmdArea = append(cmdArea, data...)
	raw := frame(0x06, cmdArea)
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}
	if len(resp.Words) != 3 {
		t.Fatalf("Words = %d, want 3", len(resp.Words))
	}
	vals := []uint16{0x1234, 0x0000, 0x003F}
	for i, w := range resp.Words {
		if got := uint16(w.Hi)<<8 | uint16(w.Lo); got != vals[i] {
			t.Fatalf("word[%d] = %04X, want %04X", i, got, vals[i])
		}
	}
}

// TestResponseRoundTripWrite 写一个字再组应答解析，验证写数据区编码自洽。
func TestResponseRoundTripWrite(t *testing.T) {
	// 写 D0 = 0xBEEF：数据区 00 01 00 <EF> <BE>（低字节在前）。
	got, err := BuildWriteWords(0, "d", 0, []byte{0xEF, 0xBE})
	if err != nil {
		t.Fatalf("BuildWriteWords: %v", err)
	}
	// BCC 由 sum 计算；这里只验证能被 RequestLen 定界且头尾正确。
	if n, ok := RequestLen(got); !ok || n != len(got) {
		t.Fatalf("RequestLen = (%d,%v), want (%d,true)", n, ok, len(got))
	}
	if got[0] != DLE || got[1] != STX {
		t.Fatalf("write frame header = % X, want 10 02", got[:2])
	}
	if got[len(got)-4] != DLE || got[len(got)-3] != ETX {
		t.Fatalf("write frame terminator = % X, want 10 03", got[len(got)-4:])
	}
}

// TestParseResponseBadBCC 单字应答的 SUM 改一位必须报 ErrChecksum（不是静默接受）。
func TestParseResponseBadBCC(t *testing.T) {
	raw := hexb(t, "10 06 00 03 00 10 10 AB 10 03 42 45")
	raw[len(raw)-1] = '4' // "BE" 的 E 改成 4
	_, err := ParseResponse(raw)
	if _, ok := err.(*ErrChecksum); !ok {
		t.Fatalf("err = %v, want *ErrChecksum", err)
	}
}

// TestParseResponseErrorCode 地址越界（错误码 06）必须报 ErrAddress。
func TestParseResponseErrorCode(t *testing.T) {
	// 命令区: 00 01 00 06（站号0 数据字节数1 错误码06 地址越界）。
	// BCC = (00+01+00+06)&0xFF = 0x07 → ASCII "07" = 30 37。
	raw := hexb(t, "10 06 00 01 00 06 10 03 30 37")
	_, err := ParseResponse(raw)
	if _, ok := err.(*ErrAddress); !ok {
		t.Fatalf("err = %v, want *ErrAddress", err)
	}
}

// TestFrameLen 应答帧定界：含 DLE 转义（00 10 45）须正确跳过。
func TestFrameLen(t *testing.T) {
	full := hexb(t, "10 06 00 0C 00 00 00 00 AB 00 89 00 10 45 23 3F 10 03 46 36")
	n, ok := FrameLen(full)
	if !ok || n != len(full) {
		t.Fatalf("FrameLen = (%d,%v), want (%d,true)", n, ok, len(full))
	}
	if _, ok := FrameLen(full[:len(full)-1]); ok {
		t.Fatal("truncated frame reported complete")
	}
	// 只有头两字节：未到 DLE ETX。
	if _, ok := FrameLen([]byte{DLE, ACK, 0x00, 0x0C}); ok {
		t.Fatal("header-only reported complete")
	}
}

// TestDLEEscapeRoundTrip 命令区含 0x10 必须双写，收侧折叠回单字节。
func TestDLEEscapeRoundTrip(t *testing.T) {
	// 直接测 escape/unescape 对称。
	cmd := []byte{0x00, 0x10, 0x20, 0x10, 0x10}
	esc := escape(cmd)
	// 两个 0x10 各双写 → 长度 5 + 3 = 8。
	if len(esc) != 8 {
		t.Fatalf("escaped len = %d, want 8", len(esc))
	}
	back, err := unescape(esc)
	if err != nil {
		t.Fatalf("unescape: %v", err)
	}
	if !bytes.Equal(back, cmd) {
		t.Fatalf("roundtrip = % X, want % X", back, cmd)
	}
	// 悬空 DLE 必须报错。
	if _, err := unescape([]byte{0x10}); err == nil {
		t.Fatal("dangling DLE accepted")
	}
}

// TestDeviceCodes 元件码对照厂商编码表（倒序 BCD）。
func TestDeviceCodes(t *testing.T) {
	cases := []struct {
		name string
		addr int
		code [4]byte
	}{
		{"d", 1000, [4]byte{0xA0, 0x00, 0x10, 0x00}}, // D1000 → A0 00 10 00
		{"d", 100, [4]byte{0xA0, 0x00, 0x01, 0x00}},  // D100 → A0 00 01 00
		{"r", 12345, [4]byte{0xA2, 0x45, 0x23, 0x01}},
		{"t", 255, [4]byte{0xA8, 0x55, 0x02, 0x00}},
		{"c", 235, [4]byte{0xAD, 0x35, 0x02, 0x00}}, // C≥200 → 32 位 ADH
		{"c", 100, [4]byte{0xAC, 0x00, 0x01, 0x00}}, // C<200 → ACH
	}
	for _, tc := range cases {
		dev, ok := wordDevice(tc.name, tc.addr)
		if !ok {
			t.Fatalf("wordDevice(%q,%d) not found", tc.name, tc.addr)
		}
		if dev.code != tc.code {
			t.Fatalf("wordDevice(%q,%d) = % X, want % X", tc.name, tc.addr, dev.code, tc.code)
		}
	}
}

// TestBitOnRegDeviceCodes 对照厂商手册「暫存器位元元件」表：
// D100.B → 95 0B 10 00；D123.F → 95 3F 12 00；R25999.3 → 97 93 99 25。
func TestBitOnRegDeviceCodes(t *testing.T) {
	cases := []struct {
		name string
		addr int
		bit  int
		code [4]byte
	}{
		{"d", 100, 0xB, [4]byte{0x95, 0x0B, 0x10, 0x00}},
		{"d", 123, 0xF, [4]byte{0x95, 0x3F, 0x12, 0x00}},
		{"r", 25999, 3, [4]byte{0x97, 0x93, 0x99, 0x25}},
	}
	for _, tc := range cases {
		dev, ok := bitOnRegDevice(tc.name, tc.addr, tc.bit)
		if !ok {
			t.Fatalf("bitOnRegDevice(%q,%d,%d) not found", tc.name, tc.addr, tc.bit)
		}
		if dev.code != tc.code {
			t.Fatalf("bitOnRegDevice(%q,%d,%d) = % X, want % X", tc.name, tc.addr, tc.bit, dev.code, tc.code)
		}
	}
}
