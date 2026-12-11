package enip

import (
	"bytes"
	"testing"
)

// 本文件金报文为 C 档「codec 自洽」：Symbol Object 属性与分页布局依据
// 文章描述与通用约定，未经本环境真机核实；不冒充厂商金帧、不标 ✅。

func TestSymbolListRoundTripSelfConsistent(t *testing.T) {
	entries := []BrowseEntry{
		{InstanceID: 1, Name: "DINT_TAG", TypeCode: 0x00C4, ExternalAccess: 0},
		{InstanceID: 2, Name: "Program:Main.secret", TypeCode: 0x00C2, ExternalAccess: 3},
	}
	want := []byte{
		0x02,                   // count=2
		0x01, 0x00, 0x00, 0x00, // instance 1
		0x08, 'D', 'I', 'N', 'T', '_', 'T', 'A', 'G', // name "DINT_TAG"
		0xC4, 0x00, // type
		0x00,                   // external access ReadWrite
		0x02, 0x00, 0x00, 0x00, // instance 2
		0x13, // name len 19
		'P', 'r', 'o', 'g', 'r', 'a', 'm', ':', 'M', 'a', 'i', 'n', '.', 's', 'e', 'c', 'r', 'e', 't',
		0xC2, 0x00, // type
		0x03,                   // external access None
		0x00, 0x00, 0x00, 0x00, // next=0
		0x02, 0x00, 0x00, 0x00, // total=2
	}
	got := BuildSymbolListReplyData(entries, 0, 2)
	if !bytes.Equal(got, want) {
		t.Fatalf("BuildSymbolListReplyData =\n% x\nwant\n% x", got, want)
	}
	parsed, next, total, err := ParseGetSymbolListReply(want)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if next != 0 || total != 2 || len(parsed) != 2 {
		t.Fatalf("parse got next=%d total=%d entries=%d", next, total, len(parsed))
	}
	if parsed[1].Name != "Program:Main.secret" || parsed[1].ExternalAccess != 3 {
		t.Fatalf("entry 1 wrong: %+v", parsed[1])
	}
}

func TestSymbolListRequestRoundTrip(t *testing.T) {
	wire, err := BuildGetSymbolList(8, 16, "Main")
	if err != nil {
		t.Fatal(err)
	}
	r, err := ParseRequest(wire)
	if err != nil {
		t.Fatal(err)
	}
	if r.Service != ServiceGetAttrList {
		t.Fatalf("service=0x%02X", r.Service)
	}
	start, max, prog, err := ParseGetSymbolListRequest(r.Data)
	if err != nil {
		t.Fatal(err)
	}
	if start != 8 || max != 16 || prog != "Main" {
		t.Fatalf("got start=%d max=%d prog=%q", start, max, prog)
	}
}

func TestSymbolListTruncatedRejected(t *testing.T) {
	if _, _, _, err := ParseGetSymbolListReply([]byte{0x01, 0x00}); err == nil {
		t.Fatal("expected error on truncated symbol list")
	}
}

func TestExternalAccessText(t *testing.T) {
	for code, want := range map[byte]string{
		0: "Read/Write", 2: "ReadOnly", 3: "None", 255: "Unknown", 9: "0x09",
	} {
		if got := ExternalAccessText(code); got != want {
			t.Fatalf("ExternalAccessText(%d) = %q, want %q", code, got, want)
		}
	}
}
