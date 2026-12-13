package fxserial

import (
	"bytes"
	"testing"
)

func TestBuildReadGolden(t *testing.T) {
	raw, err := BuildRead(0, 2)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("0100002")
	_ = payload
	// STX + '0' + "1000" + "02" + ETX + sum
	if raw[0] != STX || raw[1] != '0' || string(raw[2:6]) != "1000" || string(raw[6:8]) != "02" || raw[8] != ETX {
		t.Fatalf("frame = % X", raw)
	}
	if got := Checksum(raw[1:9]); raw[9] != "0123456789ABCDEF"[got>>4] || raw[10] != "0123456789ABCDEF"[got&0x0F] {
		t.Fatalf("checksum text %q want %02X", raw[9:11], got)
	}
}

func TestRequestRoundTrip(t *testing.T) {
	raw, _ := BuildRead(100, 4)
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if req.Address != DBase+200 || req.Bytes != 4 {
		t.Fatalf("req %+v", req)
	}
}

func TestResponseRoundTrip(t *testing.T) {
	raw := BuildResponse([]byte{0xD2, 0x04, 0x2A, 0x00})
	data, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, []byte{0xD2, 0x04, 0x2A, 0x00}) {
		t.Fatalf("data % X", data)
	}
}

func TestBadChecksum(t *testing.T) {
	raw := BuildResponse([]byte{1, 2})
	raw[len(raw)-1] ^= 0x01
	if _, err := Parse(raw); err == nil {
		t.Fatal("bad checksum must fail")
	}
}

func TestLimits(t *testing.T) {
	if _, err := BuildRead(0, MaxBytes+1); err == nil {
		t.Fatal("over max bytes must fail")
	}
	if _, err := BuildRead(-1, 2); err == nil {
		t.Fatal("negative register must fail")
	}
}
