package mc

import (
	"bytes"
	"fmt"
	"testing"
)

// 1E 的金帧：二进制请求固定 12 字节、ASCII 是同一组字段的大端十六进制文本。
// 这些字节来自实机可用实现的抓包口径，任何字段宽度/字节序改动都会在这里
// 直接现形，而不是等回环测试双方一起错。
func TestBuildRead1EGolden(t *testing.T) {
	code, ok := Lookup1E("d")
	if !ok {
		t.Fatal("d must be a 1E area")
	}
	got, err := BuildRead1E(code, 100, 2)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	want := []byte{0x01, 0xFF, 0x10, 0x00, 0x64, 0x00, 0x00, 0x00, 0x20, 0x44, 0x02, 0x00}
	if !bytes.Equal(got, want) {
		t.Fatalf("read frame = % x, want % x", got, want)
	}

	ascii, err := BuildRead1EASCII(code, 100, 2)
	if err != nil {
		t.Fatalf("ascii build: %v", err)
	}
	const wantASCII = "01FF00100000006444200200"
	if string(ascii) != wantASCII {
		t.Fatalf("ascii frame = %q, want %q", ascii, wantASCII)
	}
}

func TestBuildWrite1EGolden(t *testing.T) {
	code, _ := Lookup1E("d")
	got, err := BuildWrite1E(code, 0, 1, []byte{0x34, 0x12})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	want := []byte{0x03, 0xFF, 0x10, 0x00, 0x00, 0x00, 0x00, 0x00, 0x20, 0x44, 0x01, 0x00, 0x34, 0x12}
	if !bytes.Equal(got, want) {
		t.Fatalf("write frame = % x, want % x", got, want)
	}

	ascii, err := BuildWrite1EASCII(code, 0, 1, []byte{0x34, 0x12})
	if err != nil {
		t.Fatalf("ascii build: %v", err)
	}
	const wantASCII = "03FF001000000000442001003412"
	if string(ascii) != wantASCII {
		t.Fatalf("ascii frame = %q, want %q", ascii, wantASCII)
	}
}

func TestParseResponse1E(t *testing.T) {
	data, err := ParseResponse1E([]byte{0x81, 0x00, 0x34, 0x12})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !bytes.Equal(data, []byte{0x34, 0x12}) {
		t.Fatalf("data = % x", data)
	}

	if _, err := ParseResponse1E([]byte{0x81, 0x50, 0x01}); err == nil {
		t.Fatal("want end code error")
	} else if _, ok := err.(*Frame1EError); !ok {
		t.Fatalf("err type = %T, want *Frame1EError", err)
	}

	if _, err := ParseResponse1E([]byte{0x50, 0x00}); err == nil {
		t.Fatal("bad subheader must be rejected")
	}
}

func TestBuildResponse1E(t *testing.T) {
	raw := BuildResponse1E(false, 0, 0, []byte{0x34, 0x12})
	if want := []byte{0x81, 0x00, 0x34, 0x12}; !bytes.Equal(raw, want) {
		t.Fatalf("binary response = % x, want % x", raw, want)
	}
	ascii := BuildResponse1E(true, 0, 0, []byte{0x34, 0x12})
	if string(ascii) != "81003412" {
		t.Fatalf("ascii response = %q", ascii)
	}
	errRaw := BuildResponse1E(false, 0x50, 0x01, nil)
	if want := []byte{0x81, 0x50, 0x01}; !bytes.Equal(errRaw, want) {
		t.Fatalf("error response = % x, want % x", errRaw, want)
	}
}

func TestLookup1E(t *testing.T) {
	for area, want := range map[string]string{
		"d": "4420", "r": "5220", "tn": "544E", "cn": "434E",
		"x": "5820", "y": "5920", "m": "4D20", "s": "5320",
	} {
		code, ok := Lookup1E(area)
		if !ok {
			t.Fatalf("%s not supported", area)
		}
		if got := fmt.Sprintf("%02X%02X", byte(code>>8), byte(code)); got != want {
			t.Fatalf("%s code = %s, want %s", area, got, want)
		}
	}
	if _, ok := Lookup1E("w"); ok {
		t.Fatal("w must not be a 1E area")
	}
}
