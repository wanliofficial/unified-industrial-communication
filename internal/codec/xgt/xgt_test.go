package xgt

import (
	"bytes"
	"testing"
)

func TestBuildReadGolden(t *testing.T) {
	frame, err := BuildRead(1, TypeWord, "%DW100", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(frame) != 36 {
		t.Fatalf("len=%d want 36", len(frame))
	}
	if !bytes.HasPrefix(frame, []byte("LSIS-XGT\x00\x00")) {
		t.Fatalf("company id %q", frame[:10])
	}
	if frame[12] != CPUXGK || frame[13] != DirRequest {
		t.Fatalf("cpu/dir = %02X/%02X", frame[12], frame[13])
	}
	if got := bytes.Equal(frame[14:16], []byte{0x01, 0x00}); !got {
		t.Fatalf("invoke = % X", frame[14:16])
	}
	if got := bytes.Equal(frame[16:18], []byte{16, 0}); !got {
		t.Fatalf("length = % X", frame[16:18])
	}
	if !bytes.Equal(frame[20:], []byte{0x54, 0x00, 0x02, 0x00, 0x00, 0x00, 0x01, 0x00, 0x06, 0x00, '%', 'D', 'W', '1', '0', '0'}) {
		t.Fatalf("body = % X", frame[20:])
	}
}

func TestBuildWriteAndParseRequest(t *testing.T) {
	frame, err := BuildWrite(7, TypeWord, "%DW100", []byte{0x34, 0x12})
	if err != nil {
		t.Fatal(err)
	}
	req, err := ParseRequest(frame)
	if err != nil {
		t.Fatal(err)
	}
	if req.Invoke != 7 || req.Command != CmdWrite || req.DataType != TypeWord || req.Address != "%DW100" {
		t.Fatalf("req %+v", req)
	}
	if !bytes.Equal(req.Data, []byte{0x34, 0x12}) {
		t.Fatalf("data % X", req.Data)
	}
}

func TestReplyRoundTrip(t *testing.T) {
	reply, err := BuildReply(3, CmdReadReply, TypeWord, 0, []byte{0xD2, 0x04})
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	if got.Invoke != 3 || got.Command != CmdReadReply || got.Error != 0 || got.Count != 2 {
		t.Fatalf("reply %+v", got)
	}
	if !bytes.Equal(got.Data, []byte{0xD2, 0x04}) {
		t.Fatalf("data % X", got.Data)
	}

	wreply, err := BuildReply(4, CmdWriteReply, TypeWord, 0x0002, nil)
	if err != nil {
		t.Fatal(err)
	}
	wgot, err := ParseReply(wreply)
	if err != nil {
		t.Fatal(err)
	}
	if wgot.Error != 0x0002 {
		t.Fatalf("write reply %+v", wgot)
	}
}

func TestAddressHelpers(t *testing.T) {
	if a, err := NormalizeAddress("dw100"); err != nil || a != "%DW100" {
		t.Fatalf("normalize %q %v", a, err)
	}
	if _, err := NormalizeAddress("%ZD1"); err == nil {
		t.Fatal("bad memory must fail")
	}
	if _, err := NormalizeAddress("%DW"); err == nil {
		t.Fatal("missing address must fail")
	}
	a, err := BitAddress('M', 172, 12)
	if err != nil || a != "%MX2764" {
		t.Fatalf("bit address %q %v", a, err)
	}
	if _, err := BitAddress('M', 1, 16); err == nil {
		t.Fatal("bit 16 must fail")
	}
}
