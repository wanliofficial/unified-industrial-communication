package fins

import (
	"bytes"
	"testing"
)

// 本文件给 fins 包补「请求帧数据段」与「结束码/封装层错误文案」的边角路径。
//
// 既有测试钉住了节点号握手金帧、内存读写边界、响应帧与结束码分类表，但还有几处
// 少见的输入没走到：
//   - Parse 的请求帧分支（ICF 无应答位）：Data 应原样保留第 12 字节起的全部负载；
//   - EndCodeText 里几个只在响应结束码里出现的文案（normal completion 等）；
//   - TCPError.Comm()（封装层错误一律源于链路）；
//   - ParseTCPHeader 对错误 magic 的拒绝。
//
// 全部走公开的 Parse/EndCodeText/TCPError/ParseTCPHeader 接口，不直接改内部状态。

// TestParseRequestKeepsData 覆盖 Parse 的请求帧分支：ICF 不带应答位时，Data 应是
// 第 12 字节起的全部负载（请求帧没有 2 字节结束码），EndCode 保持 0。
func TestParseRequestKeepsData(t *testing.T) {
	h := CommandHeader(1, 2, 3) // ICF 低 6 位为 0，IsResponse()==false
	frame := BuildCommand(h, 0x01, 0x02, []byte{0xAA, 0xBB, 0xCC})
	if (Frame{Header: h}).IsResponse() {
		t.Fatal("CommandHeader 不应带应答位")
	}
	f, err := Parse(frame)
	if err != nil {
		t.Fatal(err)
	}
	if f.IsResponse() {
		t.Fatal("解析后被判成响应帧")
	}
	if f.EndCode != 0 {
		t.Fatalf("请求帧 EndCode 应为 0, 得到 %04X", f.EndCode)
	}
	if !bytes.Equal(f.Data, []byte{0xAA, 0xBB, 0xCC}) {
		t.Fatalf("请求帧 Data = %s, 应原样保留负载", hex(f.Data))
	}
}

// TestEndCodeTextRemainingCodes 覆盖 EndCodeText 里几个仅出现在结束码文案表中的
// 分支：normal completion（0x0000）、command too long/short（0x1001/0x1002）。
func TestEndCodeTextRemainingCodes(t *testing.T) {
	cases := map[uint16]string{
		0x0000: "normal completion",
		0x1001: "command too long",
		0x1002: "command too short",
		0x0301: "destination node not in network",
	}
	for code, want := range cases {
		if got := EndCodeText(code); got != want {
			t.Fatalf("EndCodeText(%04X) = %q, 想要 %q", code, got, want)
		}
	}
}

// TestTCPErrorCommAlwaysTrue 覆盖 TCPError.Comm：封装层错误（节点号占用、连接数满、
// 长度过长、不支持的命令……）全部源于链路，质量码必须是 comm_error 而非 bad。
func TestTCPErrorCommAlwaysTrue(t *testing.T) {
	for _, code := range []uint32{0x00000000, 0x00000001, 0x00000020, 0x00000024, 0x77777777} {
		if !(&TCPError{Code: code}).Comm() {
			t.Fatalf("TCPError(0x%08X).Comm() 应为 true", code)
		}
	}
}

// TestParseTCPHeaderBadMagic 覆盖 ParseTCPHeader 对错误 magic 的拒绝：前 4 字节不是
// "FINS" 时立即报错（即便长度字段合法）。
func TestParseTCPHeaderBadMagic(t *testing.T) {
	b := make([]byte, 16)
	copy(b, TCPMagic)
	// 先把长度写成合法值，确保报错来自 magic 而非长度。
	b[4], b[5], b[6], b[7] = 0, 0, 0, 16
	b[0] = 'X'
	b[1] = 'Y'
	b[2] = 'Z'
	b[3] = 'W'
	if _, err := ParseTCPHeader(b); err == nil {
		t.Fatal("错误 magic 应被拒绝")
	}
}
