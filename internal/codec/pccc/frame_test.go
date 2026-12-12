package pccc

import "testing"

// TestBCCGolden 用手册 1770-6.5.16 §5-4 的两个金帧锁定 BCC 算法。
func TestBCCGolden(t *testing.T) {
	// 全双工示例：数据 08 09 06 00 02 04 03，和为 0x20，BCC = 0xE0。
	if got := bcc([]byte{0x08, 0x09, 0x06, 0x00, 0x02, 0x04, 0x03}); got != 0xE0 {
		t.Fatalf("bcc full-duplex = %02x, want E0", got)
	}
	// 含 0x10（线路写作 DLE DLE，只计一次）：sum=0x2E，BCC = 0xD2。
	if got := bcc([]byte{0x08, 0x09, 0x06, 0x00, 0x10, 0x04, 0x03}); got != 0xD2 {
		t.Fatalf("bcc with DLE = %02x, want D2", got)
	}
}

func TestStuffUnstuff(t *testing.T) {
	in := []byte{0x01, 0x10, 0x02, 0x10, 0x10, 0x03}
	stuffed := Stuff(in)
	want := []byte{0x01, 0x10, 0x10, 0x02, 0x10, 0x10, 0x10, 0x10, 0x03}
	if len(stuffed) != len(want) {
		t.Fatalf("stuffed len = %d, want %d (% x)", len(stuffed), len(want), stuffed)
	}
	for i := range want {
		if stuffed[i] != want[i] {
			t.Fatalf("stuffed[%d] = %02x, want %02x (full % x)", i, stuffed[i], want[i], stuffed)
		}
	}
	back, err := Unstuff(stuffed)
	if err != nil {
		t.Fatalf("unstuff: %v", err)
	}
	if len(back) != len(in) {
		t.Fatalf("unstuff len = %d, want %d", len(back), len(in))
	}
	for i := range in {
		if back[i] != in[i] {
			t.Fatalf("unstuff[%d] = %02x, want %02x", i, back[i], in[i])
		}
	}
}

func TestUnstuffRejectsLoneDLE(t *testing.T) {
	if _, err := Unstuff([]byte{0x01, 0x10}); err == nil {
		t.Fatal("lone trailing DLE must error")
	}
	if _, err := Unstuff([]byte{0x01, 0x10, 0x02}); err == nil {
		t.Fatal("DLE followed by non-DLE must error in body")
	}
}

func TestBuildParseFrameFullDuplex(t *testing.T) {
	data := []byte{0xA2, 0x05, 0x07, 0x89, 0x00, 0x00, 0x01}
	frame, err := BuildFrame(0x01, 0x10, 0x0F, 0x1234, data, ChecksumBCC, true)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	dst, src, cmd, tns, pccc, err := ParseFrame(frame, ChecksumBCC, true)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if dst != 0x01 || src != 0x10 || cmd != 0x0F || tns != 0x1234 {
		t.Fatalf("hdr: dst=%02x src=%02x cmd=%02x tns=%04x", dst, src, cmd, tns)
	}
	if len(pccc) != len(data) {
		t.Fatalf("pccc = % x, want % x", pccc, data)
	}
	for i := range data {
		if pccc[i] != data[i] {
			t.Fatalf("pccc[%d] = %02x, want %02x", i, pccc[i], data[i])
		}
	}
}

func TestBuildParseFrameHalfDuplex(t *testing.T) {
	// STN=0x20 与手册半双工示例一致。
	data := []byte{0xA2, 0x05, 0x07, 0x89, 0x00, 0x00, 0x01}
	frame, err := BuildFrame(0x20, 0x00, 0x0F, 0x0001, data, ChecksumBCC, false)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if frame[0] != dle || frame[1] != soh {
		t.Fatalf("half-duplex must start DLE SOH, got %02x %02x", frame[0], frame[1])
	}
	dst, src, cmd, tns, pccc, err := ParseFrame(frame, ChecksumBCC, false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if dst != 0x20 || src != 0x00 || cmd != 0x0F || tns != 0x0001 {
		t.Fatalf("hdr: dst=%02x src=%02x cmd=%02x tns=%04x", dst, src, cmd, tns)
	}
	if len(pccc) != len(data) {
		t.Fatalf("pccc = % x, want % x", pccc, data)
	}
}

// TestHalfDuplexBCCMatchesManual 复现手册半双工示例的 BCC：STN=0x20 加上数据
// 08 09 06 00 10 04 03 的和为 0x4E，BCC=0xB2。
func TestHalfDuplexBCCMatchesManual(t *testing.T) {
	// 直接构造 linkData = STN + SRC + CMD + STS + TNS + data，验证 BCC 覆盖 STN。
	linkData := []byte{0x20, 0x00, 0x00, 0x00, 0x00, 0x00, 0x08, 0x09, 0x06, 0x00, 0x10, 0x04, 0x03}
	// 去掉 SRC/CMD/STS/TNS 的 0 不影响和，核心是 STN(0x20)+数据(0x2E)=0x4E→0xB2。
	if got := bcc(linkData); got != 0xB2 {
		t.Fatalf("half-duplex bcc = %02x, want B2", got)
	}
}

func TestParseFrameRejectsBadBCC(t *testing.T) {
	frame, _ := BuildFrame(0x01, 0x10, 0x0F, 0, []byte{0x0F}, ChecksumBCC, true)
	frame[len(frame)-1] ^= 0xFF
	if _, _, _, _, _, err := ParseFrame(frame, ChecksumBCC, true); err == nil {
		t.Fatal("bad BCC must error")
	}
}

func TestParseFrameWithEmbeddedDLE(t *testing.T) {
	data := []byte{0x68, 0x00, 0x10, 0x00, 0x10, 0x10}
	frame, err := BuildFrame(0x05, 0x01, 0x0F, 0x1234, data, ChecksumBCC, true)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	_, _, _, _, pccc, err := ParseFrame(frame, ChecksumBCC, true)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(pccc) != len(data) {
		t.Fatalf("pccc len = %d, want %d", len(pccc), len(data))
	}
	for i := range data {
		if pccc[i] != data[i] {
			t.Fatalf("pccc[%d] = %02x, want %02x", i, pccc[i], data[i])
		}
	}
}

func TestParseFullRejectsHalfFrame(t *testing.T) {
	frame, _ := BuildFrame(0x20, 0x00, 0x0F, 0, []byte{0x0F}, ChecksumBCC, false)
	if _, _, _, _, _, err := ParseFrame(frame, ChecksumBCC, true); err == nil {
		t.Fatal("full-duplex parse must reject DLE SOH frame")
	}
}
