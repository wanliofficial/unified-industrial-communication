package pccc

import "testing"

func TestParseFileAddrInteger(t *testing.T) {
	a, err := ParseFileAddr("N7:0")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if a.File != 7 || a.FileType != 0x89 || a.Element != 0 || a.SubElement != 0 || a.Bit != -1 {
		t.Fatalf("addr = %+v", a)
	}
}

func TestParseFileAddrBit(t *testing.T) {
	a, err := ParseFileAddr("B3:100/7")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if a.File != 3 || a.FileType != 0x85 || a.Element != 100 || a.SubElement != 0 || a.Bit != 7 {
		t.Fatalf("addr = %+v", a)
	}
}

func TestParseFileAddrTimerACC(t *testing.T) {
	a, err := ParseFileAddr("T4:0.ACC")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if a.File != 4 || a.FileType != 0x86 || a.Element != 0 || a.SubElement != 2 || a.Bit != -1 {
		t.Fatalf("addr = %+v", a)
	}
	if idx, ok := SubElementIndex("ACC"); !ok || idx != 2 {
		t.Fatalf("ACC index = %d ok=%v", idx, ok)
	}
}

func TestParseFileAddrTimerDNBit(t *testing.T) {
	a, err := ParseFileAddr("T4:0.DN")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if a.SubElement != 0 || a.Bit != 13 {
		t.Fatalf("T4:0.DN = %+v, want word0 bit13", a)
	}
}

func TestParseFileAddrBad(t *testing.T) {
	for _, s := range []string{"", "N7", "X7:0", "N7:0.XXX", "N7:-1", "N:0", "N7:0/16", "N7:256"} {
		if _, err := ParseFileAddr(s); err == nil {
			t.Fatalf("addr %q must error", s)
		}
	}
}

func TestBuildTypedReadCount(t *testing.T) {
	addr := LogicalAddr{File: 7, FileType: 0x89, Element: 0, SubElement: 0, Bit: -1}
	body, err := BuildTypedRead(addr, 3)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if body[0] != 5 {
		t.Fatalf("byte count = %02x, want 05", body[0])
	}
	if body[1] != 7 || body[2] != 0x89 || body[3] != 0 || body[4] != 0 || body[5] != 3 {
		t.Fatalf("body = % x", body)
	}
}

func TestBuildTypedReadRejectsLargeFile(t *testing.T) {
	if _, err := BuildTypedRead(LogicalAddr{File: 10}, 1); err == nil {
		t.Fatal("file >= 10 must error")
	}
}

func TestBuildTypedWriteByteCount(t *testing.T) {
	addr := LogicalAddr{File: 7, FileType: 0x89, Element: 0, SubElement: 0, Bit: -1}
	data := []byte{0x34, 0x12, 0x78, 0x56} // 两字小端
	body, err := BuildTypedWrite(addr, 2, data)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	// byteCount = 5 + 4 = 9。
	if body[0] != 9 {
		t.Fatalf("byteCount = %d, want 9", body[0])
	}
	if body[5] != 2 {
		t.Fatalf("count = %d, want 2", body[5])
	}
	if len(body) != 6+len(data) {
		t.Fatalf("len = %d, want %d", len(body), 6+len(data))
	}
}

func TestBuildTypedWriteRejectsBadLen(t *testing.T) {
	addr := LogicalAddr{File: 7, FileType: 0x89}
	if _, err := BuildTypedWrite(addr, 2, []byte{0x01}); err == nil {
		t.Fatal("data length mismatch must error")
	}
}

func TestParseTypedResponse(t *testing.T) {
	data, status, err := ParseTypedResponse([]byte{0x00, 0x00, 0x34, 0x12})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if status != 0 || len(data) != 2 || data[0] != 0x34 || data[1] != 0x12 {
		t.Fatalf("data=% x status=%04x", data, status)
	}
}

func TestParseTypedResponseError(t *testing.T) {
	_, status, err := ParseTypedResponse([]byte{0x00, 0xF0})
	if err == nil || status != 0xF0 {
		t.Fatalf("status 0xF0 must error, got status=%04x err=%v", status, err)
	}
	if _, _, err := ParseTypedResponse([]byte{0x00}); err == nil {
		t.Fatal("short reply must error")
	}
}
