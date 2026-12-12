package enipacd

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"
)

// 本测试用自造的最小 .acd 夹具，明确标注：合成样本，非厂商真实工程文件。
// 目的是验证解析流程自洽，不代表真实 .acd 的任何行为（C/D 档）。

func utf16LE(s string) []byte {
	units := utf16.Encode([]rune(s))
	b := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(b[i*2:i*2+2], u)
	}
	return b
}

// makeEntry 生成一个 528 字节文件表项：520 字节 UTF-16 名 + 长度 + 偏移。
func makeEntry(name string, pos, length uint32) []byte {
	e := make([]byte, entrySize)
	nameRaw := utf16LE(name)
	if len(nameRaw) > nameBytes {
		nameRaw = nameRaw[:nameBytes]
	}
	copy(e[:nameBytes], nameRaw)
	binary.LittleEndian.PutUint32(e[nameBytes:nameBytes+4], length)
	binary.LittleEndian.PutUint32(e[nameBytes+4:nameBytes+8], pos)
	return e
}

// makeSyntheticACD 造一份最小归档：文本头 + gzip 压缩的 TagInfo.XML + 文件表。
func makeSyntheticACD(t *testing.T, xmlUTF16 []byte, gzipIt bool) []byte {
	t.Helper()
	var data []byte
	data = append(data, []byte("RSLogix 5000 archive (synthetic test fixture)\x00")...) // 文本头
	pos := uint32(len(data))
	payload := xmlUTF16
	if gzipIt {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write(xmlUTF16); err != nil {
			t.Fatal(err)
		}
		_ = zw.Close()
		payload = buf.Bytes()
	}
	data = append(data, payload...) // 文件数据区
	data = append(data, makeEntry("TagInfo.XML", pos, uint32(len(payload)))...)
	return data
}

const sampleTagInfo = `<?xml version="1.0" encoding="utf-16"?>
<TagInfo>
  <Tag Name="DINT_TAG" Type="DINT" ExternalAccess="ReadWrite" />
  <Tag Name="Program:Main.local1" Type="BOOL" ExternalAccess="ReadOnly" />
  <Tag Name="Program:Main.secret" Type="REAL" ExternalAccess="None" />
</TagInfo>`

func TestParseArchiveAndSymbols(t *testing.T) {
	data := makeSyntheticACD(t, utf16LE(sampleTagInfo), true)
	arc, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(arc.Files) != 1 || arc.Files[0].Name != "TagInfo.XML" {
		t.Fatalf("files = %+v", arc.Files)
	}
	syms, err := arc.Symbols()
	if err != nil {
		t.Fatalf("Symbols: %v", err)
	}
	if len(syms) != 3 {
		t.Fatalf("expected 3 symbols, got %d: %+v", len(syms), syms)
	}
	if syms[0].Name != "DINT_TAG" || syms[0].Type != "DINT" {
		t.Fatalf("symbol 0 = %+v", syms[0])
	}
	if syms[2].ExternalAccess != "None" {
		t.Fatalf("symbol 2 external access = %q, want None", syms[2].ExternalAccess)
	}
}

func TestParseUncompressedAndUTF8(t *testing.T) {
	// 未压缩 + UTF-8 编码的 TagInfo 也应解析（宽容性）。
	data := makeSyntheticACD(t, []byte(sampleTagInfo), false)
	arc, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	syms, err := arc.Symbols()
	if err != nil || len(syms) != 3 {
		t.Fatalf("symbols: err=%v syms=%+v", err, syms)
	}
}

func TestParseGarbageRejected(t *testing.T) {
	if _, err := Parse([]byte("not an acd at all")); err == nil {
		t.Fatal("expected error for garbage input")
	}
}

func TestFileNotFound(t *testing.T) {
	data := makeSyntheticACD(t, utf16LE(sampleTagInfo), true)
	arc, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := arc.File("Missing.XML"); err == nil {
		t.Fatal("expected ErrFileNotFound")
	}
}

func TestUtf16ToUTF8(t *testing.T) {
	b := append([]byte{0xFF, 0xFE}, utf16LE("hello")...) // BOM LE
	if got := string(utf16ToUTF8(b)); !strings.Contains(got, "hello") {
		t.Fatalf("utf16ToUTF8 = %q", got)
	}
}
