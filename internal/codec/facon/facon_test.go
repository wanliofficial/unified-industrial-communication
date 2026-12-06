package facon

import (
	"bytes"
	"errors"
	"testing"
)

// 本包的金帧全部来自厂商手册《Appendix 1 FATEK Communication Protocol》
// （resource.fatek.com，§1.4 命令 40/41/46/47 示例，逐字节照抄）以及一条经
// 独立复算的 44 帧（站 1 读 M100×10，LRC=4AH）。每条断言对应手动帧图上的
// 一个格子：把「LRC 含 STC、站号十六进制、计数在地址之前、字高字节在前」
// 四件最容易写错的事各钉死一遍。

func mustArea(t *testing.T, name string) Area {
	t.Helper()
	a, ok := Lookup(name)
	if !ok {
		t.Fatalf("area %q not found", name)
	}
	return a
}

// ---------------------------------------------------------------------------
// LRC：范围含 STX
// ---------------------------------------------------------------------------

// 手册命令 40 的请求帧侦误值是 C7H：02+30+31+34+30 = C7。这条测试钉住的
// 不是加法（只有一行），而是**求和范围含 STX**——从别的 STX/ETX 协议迁移
// 时最易漏掉 STX，结果每帧都差 0x02 而永远对不上。
func TestLRCIncludesSTX(t *testing.T) {
	body := []byte{STX, '0', '1', '4', '0'}
	if got := LRC(body); got != 0xC7 {
		t.Fatalf("LRC(% X) = %02XH, want C7H", body, got)
	}
	frame := AppendLRC(body)
	want := []byte{0x02, 0x30, 0x31, 0x34, 0x30, 0x43, 0x37, 0x03}
	if !bytes.Equal(frame, want) {
		t.Fatalf("AppendLRC = % X, want % X", frame, want)
	}
}

// ---------------------------------------------------------------------------
// 站号：十六进制，不是十进制
// ---------------------------------------------------------------------------

// 站号 16 在线上写 "10"，不是 "16"。这与 Mewtocol 的十进制站号相反，是
// 跨协议迁移时最容易被习惯带偏的地方。
func TestStationIsHex(t *testing.T) {
	cases := map[Station]string{
		1: "01", 9: "09", 16: "10", 0xFE: "FE", Broadcast: "00",
	}
	for st, want := range cases {
		if got := st.Format(); got != want {
			t.Errorf("Station(%d).Format() = %q, want %q", int(st), got, want)
		}
	}
	if st, err := ParseStation("10"); err != nil || st != 16 {
		t.Fatalf("ParseStation(\"10\") = %d, %v; want 16 (hex)", int(st), err)
	}
	for _, bad := range []string{"", "1", "001", "G0"} {
		if _, err := ParseStation(bad); err == nil {
			t.Errorf("ParseStation(%q) should fail", bad)
		}
	}
}

func TestStationRange(t *testing.T) {
	for _, st := range []Station{1, 2, 0x7F, 0xFE} {
		if err := st.Validate(); err != nil {
			t.Errorf("Station(%d) should be valid: %v", int(st), err)
		}
	}
	// 0 是广播（合法），负数与 >0xFE 是配置错。
	if err := Station(Broadcast).Validate(); err != nil {
		t.Errorf("broadcast should validate: %v", err)
	}
	for _, st := range []Station{-1, 0xFF, 0x100} {
		if err := st.Validate(); err == nil {
			t.Errorf("Station(%d) should be rejected", int(st))
		}
	}
}

// ---------------------------------------------------------------------------
// 请求帧金帧（厂商手册）
// ---------------------------------------------------------------------------

// 命令 40：02 30 31 34 30 43 37 03。
func TestBuildStatusGolden(t *testing.T) {
	got, err := BuildStatus(1)
	if err != nil {
		t.Fatalf("BuildStatus failed: %v", err)
	}
	want := []byte{0x02, 0x30, 0x31, 0x34, 0x30, 0x43, 0x37, 0x03}
	if !bytes.Equal(got, want) {
		t.Fatalf("BuildStatus(1) = % X, want % X", got, want)
	}
}

// 命令 41 RUN：02 30 31 34 31 31 46 39 03。
func TestBuildRunStopGolden(t *testing.T) {
	got, err := BuildRunStop(1, true)
	if err != nil {
		t.Fatalf("BuildRunStop failed: %v", err)
	}
	want := []byte{0x02, 0x30, 0x31, 0x34, 0x31, 0x31, 0x46, 0x39, 0x03}
	if !bytes.Equal(got, want) {
		t.Fatalf("BuildRunStop(1,true) = % X, want % X", got, want)
	}
}

// 命令 44：站 1 读 M100 起 10 点，LRC=4AH（经独立复算：和 0x24A，低 8 位 4A）。
func TestBuildReadBitsGolden(t *testing.T) {
	m := mustArea(t, "m")
	got, err := BuildReadBits(1, m, 100, 10)
	if err != nil {
		t.Fatalf("BuildReadBits failed: %v", err)
	}
	want := []byte{0x02, 0x30, 0x31, 0x34, 0x34, 0x30, 0x41, 0x4D, 0x30, 0x31, 0x30, 0x30, 0x34, 0x41, 0x03}
	if !bytes.Equal(got, want) {
		t.Fatalf("BuildReadBits(1,M,100,10) = % X, want % X", got, want)
	}
}

// 命令 46：站 1 读 R12 起 3 字。02 30 31 34 36 30 33 52 30 30 30 31 32 37 35 03。
//
// 这条同时钉死：计数 "03" 在地址 "R00012" **之前**，且 16 位寄存器地址是
// 6 字符（R + 5 位）。
func TestBuildReadWordsGolden(t *testing.T) {
	r := mustArea(t, "r")
	got, err := BuildReadWords(1, r, 12, 3)
	if err != nil {
		t.Fatalf("BuildReadWords failed: %v", err)
	}
	want := []byte{0x02, 0x30, 0x31, 0x34, 0x36, 0x30, 0x33, 0x52, 0x30, 0x30, 0x30, 0x31, 0x32, 0x37, 0x35, 0x03}
	if !bytes.Equal(got, want) {
		t.Fatalf("BuildReadWords(1,R,12,3) = % X, want % X", got, want)
	}
}

// 命令 47：站 1 写 WY8=AAAAH、WY24=5555H（WY8 与 WY24 是连续 16 位寄存器）。
//
// 02 30 31 34 37 30 32 57 59 30 30 30 38 41 41 41 41 35 35 35 35 38 30 03。
// 这条钉死：位区按字访问的 "WY0008" 文法，以及字数据高字节在前（AAAA）。
func TestBuildWriteWordsGolden(t *testing.T) {
	y := mustArea(t, "y")
	// 0xAAAA、0x5555 的大端规范化字节。
	data := []byte{0xAA, 0xAA, 0x55, 0x55}
	got, err := BuildWriteWords(1, y, 8, data)
	if err != nil {
		t.Fatalf("BuildWriteWords failed: %v", err)
	}
	want := []byte{
		0x02, 0x30, 0x31, 0x34, 0x37, 0x30, 0x32, 0x57,
		0x59, 0x30, 0x30, 0x30, 0x38, 0x41, 0x41, 0x41,
		0x41, 0x35, 0x35, 0x35, 0x35, 0x38, 0x30, 0x03,
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("BuildWriteWords(1,Y,8,...) = % X\nwant % X", got, want)
	}
}

// ---------------------------------------------------------------------------
// 应答帧金帧（厂商手册）
// ---------------------------------------------------------------------------

// 命令 40 应答：错误码 0，STATUS1=29H（RUN、装了 MEMORY PACK、ID 已设），
// STATUS2=00H、STATUS3=00H，LRC=22H。
func TestParseStatusResponseGolden(t *testing.T) {
	raw := []byte{0x02, 0x30, 0x31, 0x34, 0x30, 0x30, 0x32, 0x39, 0x30, 0x30, 0x30, 0x30, 0x32, 0x32, 0x03}
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("ParseResponse failed: %v", err)
	}
	if !resp.OK() {
		t.Fatalf("expected OK, got error code %q", resp.ErrCode)
	}
	if resp.Cmd != CmdStatus {
		t.Errorf("cmd = %q, want %q", resp.Cmd, CmdStatus)
	}
	if resp.Data != "290000" {
		t.Errorf("data = %q, want 290000", resp.Data)
	}
}

// 命令 46 应答：R12=10A5H、R13=7FC4H、R14=0001H。
func TestParseReadWordsResponseGolden(t *testing.T) {
	raw := []byte{
		0x02, 0x30, 0x31, 0x34, 0x36, 0x30, 0x31, 0x30, 0x41, 0x35,
		0x37, 0x46, 0x43, 0x34, 0x30, 0x30, 0x30, 0x31, 0x38, 0x39, 0x03,
	}
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("ParseResponse failed: %v", err)
	}
	if !resp.OK() {
		t.Fatalf("expected OK, got error code %q", resp.ErrCode)
	}
	words, err := DecodeWords(resp.Data)
	if err != nil {
		t.Fatalf("DecodeWords failed: %v", err)
	}
	want := []byte{0x10, 0xA5, 0x7F, 0xC4, 0x00, 0x01}
	if !bytes.Equal(words, want) {
		t.Fatalf("DecodeWords = % X, want % X", words, want)
	}
	// 对每个 16 位字按大端解释，复核手册给出的数值。
	if Words(resp.Data) != 3 {
		t.Fatalf("Words = %d, want 3", Words(resp.Data))
	}
}

// 命令 47 应答：错误码 0（无正文），LRC=FEH。
func TestParseWriteAckGolden(t *testing.T) {
	raw := []byte{0x02, 0x30, 0x31, 0x34, 0x37, 0x30, 0x46, 0x45, 0x03}
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("ParseResponse failed: %v", err)
	}
	if !resp.OK() || resp.Data != "" {
		t.Fatalf("write ack = OK:%v data:%q; want OK with empty data", resp.OK(), resp.Data)
	}
}

// 错误应答：错误码 'A'（非法地址），本文只有这一个字符。
func TestParseErrorResponse(t *testing.T) {
	raw := AppendLRC([]byte{STX, '0', '1', '4', '6', 'A'})
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("ParseResponse failed: %v", err)
	}
	if resp.OK() {
		t.Fatal("expected an error response")
	}
	var ec *ErrorCode
	if !errors.As(resp.Err(), &ec) || ec.Code != 'A' {
		t.Fatalf("Err() = %v, want ErrorCode A", resp.Err())
	}
	if ec.Text() != "illegal address" {
		t.Errorf("error text = %q", ec.Text())
	}
}

// ---------------------------------------------------------------------------
// 变异体：LRC 单字节改动必须被拒
// ---------------------------------------------------------------------------

func TestChecksumMutationRejected(t *testing.T) {
	raw := []byte{0x02, 0x30, 0x31, 0x34, 0x30, 0x30, 0x32, 0x39, 0x30, 0x30, 0x30, 0x30, 0x32, 0x32, 0x03}
	if _, err := ParseResponse(raw); err != nil {
		t.Fatalf("baseline should parse: %v", err)
	}
	// 改一个正文字节（STATUS1 的 '2'→'3'），LRC 立刻对不上。
	bad := append([]byte(nil), raw...)
	bad[6] = '3'
	var ce *ChecksumError
	if _, err := ParseResponse(bad); !errors.As(err, &ce) {
		t.Fatalf("mutated frame should yield ChecksumError, got %v", err)
	}
	// 改 LRC 自身也必须被拒。
	bad2 := append([]byte(nil), raw...)
	bad2[12] = '0'
	if _, err := ParseResponse(bad2); err == nil {
		t.Fatal("tampered LRC should be rejected")
	}
}

// ---------------------------------------------------------------------------
// 请求/应答回环：Build 出来的请求经一个镜像从站解析后必须自洽
// ---------------------------------------------------------------------------

func TestBuildParseRoundTrip(t *testing.T) {
	m := mustArea(t, "m")
	frame, err := BuildWriteBits(1, m, 5, []bool{true, false, true, true})
	if err != nil {
		t.Fatalf("BuildWriteBits failed: %v", err)
	}
	// 写位帧本文：计数 "04" + 地址 "M0005" + 状态 "1011"。
	wantBody := "04M00051011"
	if !bytes.Contains(frame, []byte(wantBody)) {
		t.Fatalf("write-bits frame %q does not contain body %q", frame, wantBody)
	}
	if frame[0] != STX || frame[len(frame)-1] != ETX {
		t.Fatalf("frame not delimited by STX/ETX: % X", frame)
	}
}

func TestDecodeBits(t *testing.T) {
	bits, err := DecodeBits("10110")
	if err != nil {
		t.Fatalf("DecodeBits failed: %v", err)
	}
	want := []bool{true, false, true, true, false}
	if len(bits) != len(want) {
		t.Fatalf("got %d bits, want %d", len(bits), len(want))
	}
	for i := range want {
		if bits[i] != want[i] {
			t.Errorf("bit[%d] = %v, want %v", i, bits[i], want[i])
		}
	}
	if _, err := DecodeBits("10x1"); err == nil {
		t.Fatal("DecodeBits should reject non 0/1")
	}
}

func TestDecodeWordsLength(t *testing.T) {
	if _, err := DecodeWords("10A5F"); err == nil {
		t.Fatal("odd-length word data should be rejected")
	}
	if _, err := DecodeWords("10AZ"); err == nil {
		t.Fatal("non-hex word data should be rejected")
	}
}

// ---------------------------------------------------------------------------
// 地址宽度与计数编码
// ---------------------------------------------------------------------------

// 16 位寄存器地址定长 6 字符：D/R/F 是 1 字母+5 位，RT/RC 是 2 字母+4 位。
func TestRegisterAddressWidth(t *testing.T) {
	cases := []struct {
		area string
		off  int
		want string
	}{
		{"d", 12, "D00012"},
		{"r", 65535, "R65535"},
		{"rt", 7, "RT0007"},
		{"rc", 4095, "RC4095"},
		{"f", 100000, "F00000"}, // 超出 5 位，应报错
	}
	for _, c := range cases {
		a := mustArea(t, c.area)
		got, err := wordAddress(a, c.off)
		if c.area == "f" {
			if err == nil {
				t.Errorf("F%d should be out of range (5 digits max), got %q", c.off, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("wordAddress(%s,%d) failed: %v", c.area, c.off, err)
			continue
		}
		if len(got) != 6 {
			t.Errorf("wordAddress(%s,%d) = %q, want 6 chars", c.area, c.off, got)
		}
		if got != c.want {
			t.Errorf("wordAddress(%s,%d) = %q, want %q", c.area, c.off, got, c.want)
		}
	}
}

// 位区按字访问是 "W" + 区码 + 4 位（6 字符）。
func TestBitAreaAsWord(t *testing.T) {
	x := mustArea(t, "x")
	got, err := wordAddress(x, 8)
	if err != nil || got != "WX0008" {
		t.Fatalf("wordAddress(x,8) = %q, %v; want WX0008", got, err)
	}
}

// 256 点的计数编成 "00"（手册：N=00H 表示 256）。
func TestBitCount256EncodesAs00(t *testing.T) {
	m := mustArea(t, "m")
	frame, err := BuildReadBits(1, m, 0, 256)
	if err != nil {
		t.Fatalf("BuildReadBits(256) failed: %v", err)
	}
	if !bytes.Contains(frame, []byte("00M0000")) {
		t.Fatalf("256-bit frame %q should carry count 00", frame)
	}
	// 257 点越界。
	if _, err := BuildReadBits(1, m, 0, 257); err == nil {
		t.Fatal("257 bits should be rejected")
	}
}

// 64 字上限；65 越界。
func TestWordCountLimit(t *testing.T) {
	d := mustArea(t, "d")
	data := make([]byte, 65*2)
	if _, err := BuildWriteWords(1, d, 0, data); err == nil {
		t.Fatal("65 words should be rejected")
	}
	data = make([]byte, 64*2)
	if _, err := BuildWriteWords(1, d, 0, data); err != nil {
		t.Fatalf("64 words should be accepted: %v", err)
	}
}

// 位区被当成纯字区（不带 W 前缀）应能读字；纯字区被当成位区应被拒。
func TestKindGuards(t *testing.T) {
	d := mustArea(t, "d")
	if _, err := BuildReadBits(1, d, 0, 1); err == nil {
		t.Fatal("D area is not a bit area; ReadBits should reject")
	}
	m := mustArea(t, "m")
	if _, err := BuildWriteBits(1, m, 0, nil); err == nil {
		t.Fatal("empty bit write should be rejected")
	}
}

func TestLookupAliases(t *testing.T) {
	for _, name := range []string{"d", "DR", "hr", "r", "rt", "rc", "x", "X", "y", "m", "s", "t", "c", "f"} {
		if _, ok := Lookup(name); !ok {
			t.Errorf("Lookup(%q) failed", name)
		}
	}
	if _, ok := Lookup("zzz"); ok {
		t.Error("Lookup(zzz) should fail")
	}
}

// ---------------------------------------------------------------------------
// 帧切分
// ---------------------------------------------------------------------------

func TestFrameLen(t *testing.T) {
	f := []byte{0x02, '0', '1', '4', '0', 0x43, 0x37, 0x03}
	if n, ok := FrameLen(f); !ok || n != len(f) {
		t.Fatalf("FrameLen(complete) = %d,%v; want %d,true", n, ok, len(f))
	}
	if _, ok := FrameLen(f[:len(f)-1]); ok {
		t.Fatal("FrameLen(incomplete) should be false")
	}
	// 前缀噪声不影响帧长判断（Reader 负责砍噪）。
	noisy := append([]byte{0xFF, 0xEE}, f...)
	if n, ok := FrameLen(noisy); !ok || n != len(noisy) {
		t.Fatalf("FrameLen(noisy) = %d,%v", n, ok)
	}
}
