package toyopuc

import (
	"bytes"
	"testing"
)

func TestBuildWordReadGolden(t *testing.T) {
	raw, err := BuildReadWord(0x1000, 2)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x00, 0x00, 0x05, 0x00, 0x1C, 0x00, 0x10, 0x02, 0x00}
	if !bytes.Equal(raw, want) {
		t.Fatalf("frame % X want % X", raw, want)
	}
}

func TestWordWriteAndResponse(t *testing.T) {
	raw, err := BuildWriteWord(0x1002, []byte{0x09, 0x03})
	if err != nil {
		t.Fatal(err)
	}
	if raw[0] != FTRequest || raw[4] != CmdWordWrite || !bytes.Equal(raw[5:], []byte{0x02, 0x10, 0x09, 0x03}) {
		t.Fatalf("frame % X", raw)
	}
	rep := BuildResponse(0, CmdWordWrite, nil)
	got, err := Parse(rep)
	if err != nil || got.RC != 0 || got.Cmd != CmdWordWrite {
		t.Fatalf("resp %+v %v", got, err)
	}
}

func TestParseErrorResponse(t *testing.T) {
	got, err := Parse(BuildResponse(0x40, CmdWordRead, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.RC != 0x40 {
		t.Fatalf("RC %02X", got.RC)
	}
	raw := BuildResponse(0, CmdWordRead, []byte{1, 2})
	raw[0] = 0x01
	if _, err := Parse(raw); err == nil {
		t.Fatal("bad FT must fail")
	}
}

func TestBitBuilders(t *testing.T) {
	raw, err := BuildBitRead(0x1800)
	if err != nil || raw[4] != CmdBitRead || !bytes.Equal(raw[5:7], []byte{0x00, 0x18}) {
		t.Fatalf("bit read % X %v", raw, err)
	}
	raw, err = BuildBitWrite(0x1801, true)
	if err != nil || raw[4] != CmdBitWrite || raw[7] != 1 {
		t.Fatalf("bit write % X %v", raw, err)
	}
}
