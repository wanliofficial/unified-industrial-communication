package custom

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// TestParseGoldenFrame 固定住模板语法的形状：空白/换行/逗号都被忽略，
// 相邻字面量合并，占位符按出现顺序参与渲染。
func TestParseGoldenFrame(t *testing.T) {
	tpl, err := Parse("01 03 {addr} {count} {crc16}")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	// 空白被忽略，`01 03` 因此合并成一段字面量：字面量 + addr + count + crc16。
	if len(tpl.Segments) != 4 {
		t.Fatalf("segments = %d, want 4", len(tpl.Segments))
	}
	if !bytes.Equal(tpl.Segments[0].Lit, []byte{0x01, 0x03}) {
		t.Fatalf("leading literal = % x, want 01 03", tpl.Segments[0].Lit)
	}
	for _, tok := range []Token{TokenAddr, TokenCount, TokenCRC16} {
		if !tpl.Uses(tok) {
			t.Fatalf("template should use %v", tok)
		}
	}
	if tpl.Uses(TokenData) || tpl.Uses(TokenSum8) {
		t.Fatal("template should not use data/sum8")
	}
}

// TestRenderModbusShapedFrame 用一条 Modbus 形状的请求做金样本：
// 私有设备里「功能码 + 地址 + 数量 + CRC16」是最常见的一种帧。
func TestRenderModbusShapedFrame(t *testing.T) {
	tpl, err := Parse("01 03 {addr} {count} {crc16}")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	got, err := tpl.Render(Params{Addr: 100, Count: 2, AddrWidth: 2, CountWidth: 2, Endian: binary.BigEndian})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	// 01 03 00 64 00 02 + CRC16/MODBUS（低字节在前）
	want := []byte{0x01, 0x03, 0x00, 0x64, 0x00, 0x02}
	crc := CRC16Modbus(want)
	want = append(want, byte(crc), byte(crc>>8))
	if !bytes.Equal(got, want) {
		t.Fatalf("frame = % x, want % x", got, want)
	}
}

// TestRenderLittleEndian 证明字节序真的作用于地址与数量字段。
func TestRenderLittleEndian(t *testing.T) {
	tpl, err := Parse("{addr} {count}")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	got, err := tpl.Render(Params{Addr: 0x1234, Count: 0x0102, AddrWidth: 2, CountWidth: 2, Endian: binary.LittleEndian})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	want := []byte{0x34, 0x12, 0x02, 0x01}
	if !bytes.Equal(got, want) {
		t.Fatalf("frame = % x, want % x", got, want)
	}
}

// TestRenderWidths 覆盖 1/2/4 三种宽度：私有协议的地址字段宽度并不统一，
// 配错宽度是最常见的一类「读到别人的量」。
func TestRenderWidths(t *testing.T) {
	tpl, err := Parse("{addr}")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for _, tc := range []struct {
		width int
		addr  int
		want  []byte
	}{
		{1, 0x7F, []byte{0x7F}},
		{2, 0x1234, []byte{0x12, 0x34}},
		{4, 0x12345678, []byte{0x12, 0x34, 0x56, 0x78}},
	} {
		got, err := tpl.Render(Params{Addr: tc.addr, AddrWidth: tc.width, CountWidth: 2, Endian: binary.BigEndian})
		if err != nil {
			t.Fatalf("width %d: %v", tc.width, err)
		}
		if !bytes.Equal(got, tc.want) {
			t.Fatalf("width %d: % x, want % x", tc.width, got, tc.want)
		}
	}
}

// TestRenderOverflowRejected 是这套模板最重要的一条边界：地址超出字段宽度时
// **报错而不是截断**。截断会把「点位配到 70000」变成一个指向 4464 的合法请求，
// 读到的是另一台设备的另一个量——这种错误在数据里完全看不出来。
func TestRenderOverflowRejected(t *testing.T) {
	tpl, err := Parse("{addr}")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, err := tpl.Render(Params{Addr: 70000, AddrWidth: 2, CountWidth: 2}); err == nil {
		t.Fatal("70000 in a 2-byte field must be rejected")
	}
	if _, err := tpl.Render(Params{Addr: -1, AddrWidth: 2, CountWidth: 2}); err == nil {
		t.Fatal("negative address must be rejected")
	}
}

// TestRenderSum8 覆盖 8 位累加和：另一族常见校验，覆盖它之前的全部字节。
func TestRenderSum8(t *testing.T) {
	tpl, err := Parse("AA 01 {data} {sum8}")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	got, err := tpl.Render(Params{Data: []byte{0x10, 0x20}, AddrWidth: 2, CountWidth: 2})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	want := []byte{0xAA, 0x01, 0x10, 0x20, byte(0xAA + 0x01 + 0x10 + 0x20)}
	if !bytes.Equal(got, want) {
		t.Fatalf("frame = % x, want % x", got, want)
	}
}

// TestParseRejects 固定住配置期的报错：模板是手写的，写错必须当场说清楚，
// 而不是等第一次采集时超时。
func TestParseRejects(t *testing.T) {
	for _, tc := range []struct{ name, in string }{
		{"empty", "   "},
		{"unclosed", "01 {addr"},
		{"unknown token", "01 {len}"},
		{"odd hex", "01 3"},
		{"non hex", "01 zz"},
	} {
		if _, err := Parse(tc.in); err == nil {
			t.Fatalf("%s: %q must be rejected", tc.name, tc.in)
		}
	}
}

// TestCRC16ModbusKnownVector 用 Modbus 规范里的标准向量固定住 CRC 实现：
// 01 03 00 00 00 0A → 0xCDC5。
func TestCRC16ModbusKnownVector(t *testing.T) {
	if got := CRC16Modbus([]byte{0x01, 0x03, 0x00, 0x00, 0x00, 0x0A}); got != 0xCDC5 {
		t.Fatalf("crc = %#04x, want 0xcdc5", got)
	}
}
