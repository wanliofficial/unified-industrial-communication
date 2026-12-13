package dl698

import (
	"bytes"
	"testing"
)

func TestCRCKnownVector(t *testing.T) {
	// 附录 A 的算法在 "123456789" 上的标准 CRC-16/X-25 结果。
	if got := CRC([]byte("123456789")); got != 0x906E {
		t.Fatalf("CRC = %04X want 906E", got)
	}
}

func TestFrameRoundTrip(t *testing.T) {
	sa, err := EncodeSA("201605190907")
	if err != nil {
		t.Fatal(err)
	}
	apdu := BuildGETNormal(1, OAD{OI: 0x4001, Attr: 2, Index: 0})
	raw, err := BuildFrame(Frame{Control: ControlData, SA: sa, CA: 0, APDU: apdu})
	if err != nil {
		t.Fatal(err)
	}
	f, err := ParseFrame(raw)
	if err != nil {
		t.Fatalf("ParseFrame: %v\n% X", err, raw)
	}
	if FunctionCode(f.Control) != 3 {
		t.Fatalf("control %02X", f.Control)
	}
	if !bytes.Equal(f.APDU, apdu) {
		t.Fatalf("apdu % X", f.APDU)
	}
	if FormatSA(f.SA) != "201605190907" {
		t.Fatalf("SA = %q", FormatSA(f.SA))
	}
}

func TestFrameCorruptsDetected(t *testing.T) {
	sa, _ := EncodeSA("1")
	raw, _ := BuildFrame(Frame{Control: 0x81, SA: sa, APDU: []byte{1, 2, 3}})
	raw[6] ^= 0xFF
	if _, err := ParseFrame(raw); err == nil {
		t.Fatal("corrupted frame must fail")
	}
}

func TestParseDataArrayFromSpec(t *testing.T) {
	// 附录 D.3.2 的电压应答 Data：array(3) of long-unsigned。
	b := []byte{0x01, 0x03, 0x12, 0x09, 0x6D, 0x12, 0x09, 0x6D, 0x12, 0x09, 0x6D}
	d, n, err := ParseData(b, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(b) {
		t.Fatalf("consumed %d want %d", n, len(b))
	}
	if d.Tag != TagArray || len(d.Elems) != 3 {
		t.Fatalf("data %+v", d)
	}
	if d.Elems[0].Num != 2413 {
		t.Fatalf("elem0 = %v want 2413 (241.3V ×10)", d.Elems[0].Num)
	}
}

func TestParseDataScalars(t *testing.T) {
	cases := []struct {
		in  []byte
		tag byte
		num float64
	}{
		{[]byte{0x05, 0x00, 0x00, 0x03, 0xE8}, TagDoubleLong, 1000},
		{[]byte{0x06, 0x00, 0x00, 0x03, 0xE8}, TagDoubleLongU, 1000},
		{[]byte{0x10, 0xFF, 0xFE}, TagLong, -2},
		{[]byte{0x12, 0x01, 0x68}, TagLongUnsigned, 360},
		{[]byte{0x11, 0xFF}, TagUnsigned, 255},
		{[]byte{0x0F, 0x80}, TagInteger, -128},
	}
	for _, c := range cases {
		d, n, err := ParseData(c.in, 0)
		if err != nil {
			t.Fatalf("% X: %v", c.in, err)
		}
		if n != len(c.in) || d.Tag != c.tag || d.Num != c.num {
			t.Fatalf("% X -> %+v n=%d", c.in, d, n)
		}
	}
}

func TestParseDataStringAndTime(t *testing.T) {
	d, n, err := ParseData([]byte{0x09, 0x06, '1', '2', '3', '4', '5', '6'}, 0)
	if err != nil || n != 8 || string(d.Bytes) != "123456" {
		t.Fatalf("octet: %+v n=%d err=%v", d, n, err)
	}
	d, n, err = ParseData([]byte{0x1C, 0x07, 0xE0, 0x01, 0x14, 0x10, 0x1B, 0x0B}, 0)
	if err != nil || n != 8 || len(d.Bytes) != 7 {
		t.Fatalf("date_time_s: %+v n=%d err=%v", d, n, err)
	}
}

func TestSelect(t *testing.T) {
	d := Data{Tag: TagArray, Elems: []Data{{Num: 1}, {Num: 2}}}
	if v, err := d.Select(1); err != nil || v.Num != 2 {
		t.Fatalf("select %+v %v", v, err)
	}
	if _, err := d.Select(2); err == nil {
		t.Fatal("out of range must fail")
	}
}

func TestOADForms(t *testing.T) {
	for _, s := range []string{"40010200", "4001:02:00", "4001-2-0"} {
		o, err := ParseOAD(s)
		if err != nil || o.String() != "40010200" {
			t.Fatalf("%q -> %+v %v", s, o, err)
		}
	}
	if _, err := ParseOAD("zz"); err == nil {
		t.Fatal("bad OAD must fail")
	}
}

func TestBuildConnectGolden(t *testing.T) {
	a := BuildConnect(0)
	want := []byte{0x02, 0x00, 0x00, 0x10}
	want = append(want, bytes.Repeat([]byte{0xFF}, 8)...)
	want = append(want, bytes.Repeat([]byte{0xFF}, 16)...)
	want = append(want, 0x04, 0x00, 0x04, 0x00, 0x01, 0x04, 0x00, 0x00, 0x00, 0x00, 0x64, 0x00, 0x00)
	if !bytes.Equal(a, want) {
		t.Fatalf("connect = % X", a)
	}
}
