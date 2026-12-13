package hostlink

import (
	"strings"
	"testing"
)

func TestCReadGolden(t *testing.T) {
	raw, err := BuildCRead(0, "RD", 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	body := "@00RD00100002"
	want := body + strings.ToUpper(hex2(FCS([]byte(body)))) + "*\r"
	if string(raw) != want {
		t.Fatalf("frame = %q want %q", raw, want)
	}
	req, err := ParseCRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if req.Unit != 0 || req.Code != "RD" || req.Begin != 10 || req.Count != 2 {
		t.Fatalf("req %+v", req)
	}
}

func hex2(v byte) string {
	const digits = "0123456789ABCDEF"
	return string([]byte{digits[v>>4], digits[v&0x0F]})
}

func TestCWriteAndResponseRoundTrip(t *testing.T) {
	raw, err := BuildCWrite(3, "WD", 2, []byte{0x09, 0x03})
	if err != nil {
		t.Fatal(err)
	}
	req, err := ParseCRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if req.Unit != 3 || req.Code != "WD" || req.Begin != 2 || len(req.Data) != 2 || req.Data[0] != 0x09 || req.Data[1] != 0x03 {
		t.Fatalf("req %+v", req)
	}

	resp, err := BuildCResponse(3, "RD", 0, []byte{0xD2, 0x04})
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseCResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	if got.Unit != 3 || got.Code != "RD" || got.End != 0 || len(got.Data) != 2 || got.Data[0] != 0xD2 {
		t.Fatalf("resp %+v", got)
	}
}

func TestCFrameErrors(t *testing.T) {
	raw, _ := BuildCRead(0, "RD", 0, 1)
	raw[8] ^= 0x01 // 破坏正文 → FCS 不符
	if _, err := ParseCRequest(raw); err == nil {
		t.Fatal("corrupted FCS must fail")
	}
	if _, err := BuildCRead(0, "RD", 0, CMaxWords+1); err == nil {
		t.Fatal("count over 30 must fail")
	}
	if _, err := BuildCWrite(0, "WD", 0, []byte{1}); err == nil {
		t.Fatal("odd write data must fail")
	}
}
