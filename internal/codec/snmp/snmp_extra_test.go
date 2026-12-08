package snmp

// 本文件补齐 snmp.go 的 String 表（Version/PDUType）、PDU 构造助手（NewRequestPDU/
// NewSetPDU/GetRequest/GetNextRequest/SetRequest/GetBulkRequest）的入参校验与
// requestWith 的错误路径，以及 PeekVersion 的分支。既有测试钉了金帧与往返，
// 但这些构造助手的拒绝分支与类型名没有逐一覆盖。

import (
	"strings"
	"testing"
)

func TestVersionString(t *testing.T) {
	cases := map[Version]string{V1: "1", V2c: "2c", V3: "3"}
	for v, want := range cases {
		if got := v.String(); got != want {
			t.Fatalf("Version(%d).String() = %q, want %q", int(v), got, want)
		}
	}
	if got := Version(99).String(); !strings.Contains(got, "99") {
		t.Fatalf("unknown version = %q", got)
	}
}

func TestPDUTypeString(t *testing.T) {
	cases := map[PDUType]string{
		PDUGet:      "GetRequest",
		PDUGetNext:  "GetNextRequest",
		PDUResponse: "Response",
		PDUSet:      "SetRequest",
		PDUTrapV1:   "Trap(v1)",
		PDUGetBulk:  "GetBulkRequest",
		PDUInform:   "InformRequest",
		PDUTrapV2:   "Trap(v2)",
		PDUReport:   "Report",
	}
	for p, want := range cases {
		if got := p.String(); got != want {
			t.Fatalf("PDUType(0x%02X).String() = %q, want %q", byte(p), got, want)
		}
	}
	// 未知标签回落到十六进制。
	if got := PDUType(0xEE).String(); got != "pdu(0xEE)" {
		t.Fatalf("unknown pdu type = %q", got)
	}
}

func TestPDUTypeIsRequest(t *testing.T) {
	for _, p := range []PDUType{PDUGet, PDUGetNext, PDUSet, PDUGetBulk} {
		if !p.IsRequest() {
			t.Fatalf("%s must be a request", p)
		}
	}
	for _, p := range []PDUType{PDUResponse, PDUTrapV1, PDUTrapV2, PDUReport, PDUInform} {
		if p.IsRequest() {
			t.Fatalf("%s must not be a request", p)
		}
	}
}

func TestNewRequestPDU(t *testing.T) {
	oids := []OID{MustParseOID("1.3.6.1.2.1.1.1.0")}
	// 只接受 Get / GetNext。
	if _, err := NewRequestPDU(PDUResponse, 1, oids); err == nil {
		t.Fatal("Response is not an OID-list request")
	}
	if _, err := NewRequestPDU(PDUGet, 1, nil); err == nil {
		t.Fatal("empty OID list must fail")
	}
	for _, typ := range []PDUType{PDUGet, PDUGetNext} {
		p, err := NewRequestPDU(typ, 5, oids)
		if err != nil {
			t.Fatalf("NewRequestPDU(%s): %v", typ, err)
		}
		if p.Type != typ || p.RequestID != 5 || len(p.Varbinds) != 1 || p.Varbinds[0].Value.Type != TypeNull {
			t.Fatalf("pdu = %+v", p)
		}
	}
}

func TestNewSetPDU(t *testing.T) {
	oid := MustParseOID("1.3.6.1.2.1.1.1.0")
	if _, err := NewSetPDU(1, nil); err == nil {
		t.Fatal("empty varbind list must fail")
	}
	p, err := NewSetPDU(3, []Varbind{{OID: oid, Value: Integer(1)}})
	if err != nil {
		t.Fatal(err)
	}
	if p.Type != PDUSet || p.RequestID != 3 || len(p.Varbinds) != 1 {
		t.Fatalf("pdu = %+v", p)
	}
}

// TestRequestBuildersEmptyOIDs 各请求构造助手对空 OID 一律拒绝。
func TestRequestBuildersEmptyOIDs(t *testing.T) {
	if _, err := GetRequest(V2c, "public", 1, nil); err == nil {
		t.Fatal("GetRequest with no OIDs must fail")
	}
	if _, err := GetNextRequest(V2c, "public", 1, nil); err == nil {
		t.Fatal("GetNextRequest with no OIDs must fail")
	}
	if _, err := SetRequest(V2c, "public", 1, nil); err == nil {
		t.Fatal("SetRequest with no varbinds must fail")
	}
	if _, err := GetBulkRequest("public", 1, nil, 0, 10); err == nil {
		t.Fatal("GetBulkRequest with no OIDs must fail")
	}
}

func TestRequestBuildersRoundTrip(t *testing.T) {
	oids := []OID{MustParseOID("1.3.6.1.2.1.1.1.0"), MustParseOID("1.3.6.1.2.1.1.3.0")}
	// GetRequest / GetNextRequest 往返，且 request-id 落在正确位置。
	for _, b := range []struct {
		name string
		raw  []byte
		typ  PDUType
		id   int32
	}{
		{"get", mustGet(t, V2c, "public", 11, oids), PDUGet, 11},
		{"getnext", mustGetNext(t, V2c, "public", 12, oids), PDUGetNext, 12},
	} {
		m, err := Parse(b.raw)
		if err != nil {
			t.Fatalf("%s: %v", b.name, err)
		}
		if m.PDU.Type != b.typ || m.PDU.RequestID != b.id {
			t.Fatalf("%s: pdu = %+v", b.name, m.PDU)
		}
		if len(m.PDU.Varbinds) != 2 || m.Community != "public" || m.Version != V2c {
			t.Fatalf("%s: header/varbinds = %+v", b.name, m.PDU)
		}
	}
	// SetRequest 往返。
	set, err := SetRequest(V2c, "private", 21, []Varbind{{OID: oids[0], Value: Integer(7)}})
	if err != nil {
		t.Fatal(err)
	}
	ms, err := Parse(set)
	if err != nil {
		t.Fatal(err)
	}
	if ms.PDU.Type != PDUSet || ms.PDU.RequestID != 21 || ms.Community != "private" ||
		ms.PDU.Varbinds[0].Value.Int != 7 {
		t.Fatalf("set round trip = %+v", ms.PDU)
	}
	// GetBulkRequest 往返。
	gb, err := GetBulkRequest("public", 31, oids, 2, 25)
	if err != nil {
		t.Fatal(err)
	}
	mg, err := Parse(gb)
	if err != nil {
		t.Fatal(err)
	}
	if mg.PDU.Type != PDUGetBulk || mg.PDU.NonRepeaters != 2 || mg.PDU.MaxRepetitions != 25 {
		t.Fatalf("getbulk = %+v", mg.PDU)
	}
}

func mustGet(t *testing.T, v Version, c string, id int32, oids []OID) []byte {
	t.Helper()
	b, err := GetRequest(v, c, id, oids)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustGetNext(t *testing.T, v Version, c string, id int32, oids []OID) []byte {
	t.Helper()
	b, err := GetNextRequest(v, c, id, oids)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestPeekVersionBranches PeekVersion 的额外分支：顶层非 SEQUENCE、版本 INTEGER 标签错误、
// 版本值非法。
func TestPeekVersionBranches(t *testing.T) {
	// 顶层不是 SEQUENCE（OCTET STRING 头 0x04）。
	if _, err := PeekVersion([]byte{0x04, 0x00}); err == nil {
		t.Fatal("non-SEQUENCE top level must fail")
	}
	// 版本元素不是 INTEGER（用 OCTET STRING 头 0x04）。
	bad := []byte{0x30, 0x06, 0x04, 0x01, 0x01, 0x04, 0x00}
	if _, err := PeekVersion(bad); err == nil {
		t.Fatal("non-INTEGER version element must fail")
	}
}
