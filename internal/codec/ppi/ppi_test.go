package ppi

import (
	"bytes"
	"testing"
)

func TestBuildReadGolden(t *testing.T) {
	pdu, err := BuildRead(AreaV, 0, 2, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{
		0x32, 0x01, 0x00, 0x00, 0x00, 0x01, 0x00, 0x0E, 0x00, 0x00,
		0x04, 0x01, 0x12, 0x0A, 0x10, 0x02, 0x00, 0x02, 0x01, 0x00,
		0x84, 0x00, 0x00, 0x00,
	}
	if !bytes.Equal(pdu, want) {
		t.Fatalf("pdu % X\nwant % X", pdu, want)
	}
}

func TestSD2RoundTrip(t *testing.T) {
	pdu := []byte{0x32, 0x01, 0x02, 0x03}
	raw, err := BuildSD2(2, 0, FCJob, pdu)
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := FrameLen(raw); !ok || n != len(raw) {
		t.Fatalf("FrameLen %d %v", n, ok)
	}
	f, err := ParseSD2(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.DA != 2 || f.SA != 0 || f.FC != FCJob || !bytes.Equal(f.PDU, pdu) {
		t.Fatalf("frame %+v", f)
	}
	raw[len(raw)-2] ^= 1
	if _, err := ParseSD2(raw); err == nil {
		t.Fatal("bad FCS must fail")
	}
}

func TestSD1Probe(t *testing.T) {
	raw := BuildSD1(2, 0, FCProbe)
	if len(raw) != 6 || raw[0] != SD1 || raw[5] != ED || raw[4] != FCS(raw[1:4]) {
		t.Fatalf("frame % X", raw)
	}
}

func TestParseReadData(t *testing.T) {
	item := []byte{0xFF, 0x04, 0x00, 0x20, 0xD2, 0x04, 0x2A, 0x00}
	pdu := []byte{0x32, 0x01, 0x00, 0x00, 0x00, 0x01, 0x00, 0x02, 0x00, byte(len(item)), 0x04, 0x01}
	pdu = append(pdu, item...)
	data, err := ParseReadData(pdu)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, []byte{0xD2, 0x04, 0x2A, 0x00}) {
		t.Fatalf("data % X", data)
	}
}

func TestParseWriteResult(t *testing.T) {
	pdu := []byte{0x32, 0x01, 0x00, 0x00, 0x00, 0x01, 0x00, 0x02, 0x00, 0x01, 0x05, 0x01, 0xFF}
	if err := ParseWriteResult(pdu); err != nil {
		t.Fatal(err)
	}
	pdu[len(pdu)-1] = 0x0A
	if err := ParseWriteResult(pdu); err == nil {
		t.Fatal("non-FF return code must fail")
	}
}
