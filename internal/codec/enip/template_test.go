package enip

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// 本文件金报文为 C 档「codec 自洽」：模板属性/成员布局依据文章描述与 ODVA
// 通用约定，未经本环境真机核实；不冒充厂商金帧、不标 ✅。

func TestParseTemplateAttributesSelfConsistent(t *testing.T) {
	want := []byte{
		0x3B, 0x31, // structure handle 0x313B (CRC)
		0x04, 0x00, // member count = 4
		0x10, 0x00, // structure size = 16 (含对齐填充)
		0x0A, 0x00, // template data size = 10 words
	}
	info, err := ParseTemplateAttributes(want)
	if err != nil {
		t.Fatal(err)
	}
	if info.StructureHandle != 0x313B || info.MemberCount != 4 ||
		info.StructureSize != 16 || info.TemplateDataLen != 10 {
		t.Fatalf("info = %+v", info)
	}
}

func TestParseTemplateAttributesShortRejected(t *testing.T) {
	if _, err := ParseTemplateAttributes(make([]byte, 7)); err == nil {
		t.Fatal("expected error on short template attributes")
	}
}

func TestParseTemplateDataSelfConsistent(t *testing.T) {
	// 4 个成员，每个 8 字节头 + 名字（NUL 结尾）。
	var data []byte
	member := func(info, rawType uint16, off uint32, name string) {
		b := make([]byte, 8)
		binary.LittleEndian.PutUint16(b[0:2], info)
		binary.LittleEndian.PutUint16(b[2:4], rawType)
		binary.LittleEndian.PutUint32(b[4:8], off)
		data = append(data, b...)
		data = append(data, name...)
		data = append(data, 0)
	}
	member(0, 0x00C4, 0, "userint1")  // DINT
	member(0, 0x00C1, 2, "userbool1") // BOOL（宿主位）
	member(0, 0x00CA, 4, "userreal1") // REAL
	member(3, 0x00C4, 8, "intArray")  // DINT[3]，info=元素个数

	members, err := ParseTemplateData(data, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 4 {
		t.Fatalf("members = %d", len(members))
	}
	if members[0].Name != "userint1" || members[0].RawType != 0x00C4 || members[0].Offset != 0 {
		t.Fatalf("member 0 = %+v", members[0])
	}
	if members[3].Info != 3 || members[3].Name != "intArray" {
		t.Fatalf("member 3 = %+v", members[3])
	}
}

func TestTemplateRawTypeBits(t *testing.T) {
	if !IsStructMember(0x8000) || IsStructMember(0x00C4) {
		t.Fatal("IsStructMember bit15 wrong")
	}
	if got := MemberArrayDims(0x6000); got != 3 {
		t.Fatalf("MemberArrayDims = %d", got)
	}
	if got := MemberBaseType(0x800C); got != 0x000C {
		t.Fatalf("MemberBaseType = 0x%03X", got)
	}
}

func TestBuildTemplateRequest(t *testing.T) {
	// instance 用 0x20（≤0xFF）保证 LogicalPath 产出偶数长度；大于 255 的
	// 实例号需 16 位 class 段，属 ADR-0016 后续增强。
	req, err := BuildTemplateRequest(0x20)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ParseRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if r.Service != ServiceGetAttrAll {
		t.Fatalf("service = 0x%02X", r.Service)
	}
	wantPath, _ := LogicalPath(TemplateObjectClass, 0x20)
	if !bytes.Equal(r.Path, wantPath) {
		t.Fatalf("path = % x, want % x", r.Path, wantPath)
	}
}
