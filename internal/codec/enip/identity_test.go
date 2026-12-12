package enip

import (
	"bytes"
	"strings"
	"testing"
)

// 本文件的金报文为 C 档「codec 自洽」：属性顺序依据 ODVA Identity Object
// 通用约定与文章描述，未经本环境真机逐字节核实；现场以厂商手册为准。
// 不冒充「厂商金帧」，不标 ✅。

// TestIdentityReplySelfConsistent 用逐字节注释的 want 数组锁定属性布局。
func TestIdentityReplySelfConsistent(t *testing.T) {
	// VendorID=1 (Rockwell), ProductType=12 (PLC), ProductCode=0x1234,
	// Rev=12.01, Status=0, Serial=0x01020304, ProductName="PLC"。
	want := []byte{
		0x01, 0x00, // attr1 VendorID = 1
		0x0C, 0x00, // attr2 ProductType = 12
		0x34, 0x12, // attr3 ProductCode = 0x1234
		0x0C, 0x01, // attr4 Revision major=12 minor=1
		0x00, 0x00, // attr5 Status = 0
		0x04, 0x03, 0x02, 0x01, // attr6 SerialNumber = 0x01020304
		0x03, 'P', 'L', 'C', // attr7 ProductName = "PLC"
	}
	info := IdentityInfo{
		VendorID: 1, ProductType: 12, ProductCode: 0x1234,
		MajorRev: 12, MinorRev: 1, Status: 0, SerialNumber: 0x01020304,
		ProductName: "PLC",
	}
	got := BuildIdentityReplyData(info)
	if !bytes.Equal(got, want) {
		t.Fatalf("BuildIdentityReplyData =\n% x\nwant\n% x", got, want)
	}
	parsed, err := ParseIdentityReply(want)
	if err != nil {
		t.Fatalf("ParseIdentityReply: %v", err)
	}
	if parsed != info {
		t.Fatalf("round trip: got %+v, want %+v", parsed, info)
	}
}

// TestIdentityReplyShortRejected 锁定属性不足必须显式报错（V4 变异体）。
func TestIdentityReplyShortRejected(t *testing.T) {
	if _, err := ParseIdentityReply(make([]byte, identityBaseLen-1)); err == nil {
		t.Fatal("expected error for short identity reply")
	}
}

// TestIdentityReplyNameOverrunRejected 锁定产品名长度越界必须报错，不静默截断。
func TestIdentityReplyNameOverrunRejected(t *testing.T) {
	data := BuildIdentityReplyData(IdentityInfo{VendorID: 1})
	data = append(data, 0xFF, 'A') // 声称 255 字节，实际只有 1
	if _, err := ParseIdentityReply(data); err == nil {
		t.Fatal("expected error for overlong product name")
	}
}

// TestIdentityNoProductName 锁定属性 7 缺失时解析成功且产品名为空。
func TestIdentityNoProductName(t *testing.T) {
	data := BuildIdentityReplyData(IdentityInfo{VendorID: 1, ProductType: 12})
	got, err := ParseIdentityReply(data)
	if err != nil {
		t.Fatalf("parse without name: %v", err)
	}
	if got.ProductName != "" {
		t.Fatalf("expected empty product name, got %q", got.ProductName)
	}
}

// TestShortDescriptionCodes 锁定 code 表的 hex 回退与 RSLinx 风格（V5 变异体）。
func TestShortDescriptionCodes(t *testing.T) {
	known := ShortDescription(IdentityInfo{VendorID: 1, ProductType: 12, MajorRev: 12, MinorRev: 1})
	if !strings.Contains(known, "Rockwell") || !strings.Contains(known, "Rev 12.01") {
		t.Fatalf("known codes description = %q", known)
	}
	// 直接断言 vendorName 的未知分支 hex 回退（V5 变异体针对此处）。
	if got := vendorName(0xFFFF); got != "vendor 0xFFFF" {
		t.Fatalf("vendorName(unknown) = %q", got)
	}
	unknown := ShortDescription(IdentityInfo{VendorID: 0xFFFF, ProductType: 0xFFFF})
	if strings.TrimSpace(unknown) == "" || !strings.Contains(unknown, "0xFFFF") {
		t.Fatalf("unknown codes must hex-fallback, got %q", unknown)
	}
}
