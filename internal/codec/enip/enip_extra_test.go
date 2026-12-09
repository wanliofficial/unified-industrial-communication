package enip

import (
	"bytes"
	"strings"
	"testing"
)

// 本文件补 enip 包剩余的可达边角：封装/CPF/CIP 的各类截断与越界、
// 多服务报文的分片偏移与溢出、类型名/类型文本的全覆盖，以及 Class 3
// 显式连接（Forward Open/Close、SendUnitData、分片读写）的错误路径。
//
// 结构性死代码不在本文件强行覆盖（会在 CHANGELOG 中如实记录）：
//   - enip.go LogicalPath 的 32 位分支：入参已被 0..0xFFFF 的守卫限死；
//   - enip.go BuildMultiple 的 LogicalPath 错误转发、connected.go
//     BuildForwardOpen/BuildForwardClose 的 ConnectionManagerPath 错误转发：
//     LogicalPath 对固定常量永不返回错误。

// TestEncapsulationStatusUnknown 覆盖封装状态码的兜底文本：
// 未知状态码必须给出一句明确的 "unknown ..." 而不是空串。
func TestEncapsulationStatusUnknown(t *testing.T) {
	if got := EncapsulationStatusText(0x99); got != "unknown encapsulation status" {
		t.Fatalf("unknown encap status = %q", got)
	}
	// 已知码也要各归其位，避免兜底把所有码都吞成 unknown。
	for code, want := range map[uint32]string{
		0x00: "success", 0x01: "invalid command", 0x02: "insufficient memory",
		0x03: "incorrect data", 0x64: "invalid session handle", 0x65: "invalid length",
		0x69: "unsupported protocol revision",
	} {
		if got := EncapsulationStatusText(code); got != want {
			t.Fatalf("encap %02X = %q, want %q", code, got, want)
		}
	}
}

// TestParseSendRRDataPropagatesCPFError 覆盖 ParseSendRRData 在 CPF 本身
// 就坏掉时的错误转发：必须把 CPF 的解析错误原样上抛，而不是当成空数据。
func TestParseSendRRDataPropagatesCPFError(t *testing.T) {
	// 短于 8 字节的 CPF 头。
	if _, err := ParseSendRRData([]byte{0, 0, 0}); err == nil || !strings.Contains(err.Error(), "CPF needs at least 8 bytes") {
		t.Fatalf("bad CPF error = %v", err)
	}
	// 条目长度声称超出负载。
	raw := make([]byte, 8)
	raw[6], raw[7] = 0x01, 0x00 // 条目数 = 1
	raw = append(raw, 0xB2, 0x00, 0xFF, 0x00)
	if _, err := ParseSendRRData(raw); err == nil || !strings.Contains(err.Error(), "exceeds payload") {
		t.Fatalf("item overrun error = %v", err)
	}
}

// TestBuildReadTagPropagatesBadTag 覆盖 BuildReadTag 在标签名非法时
// 把 SymbolicPath 的错误上抛，而不是组出一个半成品请求。
func TestBuildReadTagPropagatesBadTag(t *testing.T) {
	if _, err := BuildReadTag("", 1); err == nil || !strings.Contains(err.Error(), "empty tag name") {
		t.Fatalf("empty tag error = %v", err)
	}
	if _, err := BuildReadTag("a\x01b", 1); err == nil || !strings.Contains(err.Error(), "control character") {
		t.Fatalf("control char error = %v", err)
	}
}

// TestParseReadTagReplyStructShort 覆盖 STRUCT（0x02A0）应答在结构句柄
// 缺失时的拒绝：类型字节是 0xA0、第二字节 0x02，但整体不足 4 字节。
func TestParseReadTagReplyStructShort(t *testing.T) {
	// 正例：4 字节类型头（A0 02 + 句柄）后跟数据。
	ok := Reply{Data: []byte{0xA0, 0x02, 0x0B, 0x00, 0xAA}}
	typ, data, err := ParseReadTagReply(ok)
	if err != nil || typ != TypeStruct || !bytes.Equal(data, []byte{0xAA}) {
		t.Fatalf("struct reply = %02X/% x err=%v", typ, data, err)
	}
	// 反例：A0 02 之后只有 2 字节，结构句柄装不下。
	bad := Reply{Data: []byte{0xA0, 0x02}}
	if _, _, err := ParseReadTagReply(bad); err == nil || !strings.Contains(err.Error(), "structure handle") {
		t.Fatalf("short struct error = %v", err)
	}
}

// TestParseWriteTagReplyFragService 覆盖写应答在「分片服务」下的错误分类：
// 服务是 0x53 且状态非 0 时，StatusError 的 Service 必须是 ServiceWriteFrag，
// 否则排障时看到的服务码会误导成一次性写。
func TestParseWriteTagReplyFragService(t *testing.T) {
	err := ParseWriteTagReply(Reply{
		Service: ServiceWriteFrag | ServiceReplyMask,
		Status:  0x05,
	})
	if err == nil {
		t.Fatal("frag write error accepted")
	}
	se, ok := err.(*StatusError)
	if !ok || se.Service != ServiceWriteFrag || se.Code != 0x05 {
		t.Fatalf("status error = %#v", err)
	}
}

// TestBuildMultipleOffsetOverflow 覆盖嵌入请求总长超过偏移字段（16 位）
// 能力时的拒绝：若静默截断，偏移表会指向错误位置，PLC 整批解析错乱。
func TestBuildMultipleOffsetOverflow(t *testing.T) {
	// 第一条嵌入请求 70000 字节，使第二条的起始偏移越过 0xFFFF。
	big := make([]byte, 70000)
	if _, err := BuildMultiple([][]byte{big, {0x4C}}); err == nil || !strings.Contains(err.Error(), "offset overflow") {
		t.Fatalf("offset overflow error = %v", err)
	}
}

// TestParseMultipleReplyNonMonotonicAfterTable 覆盖「起始偏移合法但后一条
// 向前倒退」的分支：start 已越过偏移表，next 却小于 start。
func TestParseMultipleReplyNonMonotonicAfterTable(t *testing.T) {
	// 条数 2、偏移表 [8, 6]：第一条 8 合法，第二条 6 < 8，必须报「非单调」。
	body := []byte{2, 0, 8, 0, 6, 0, 0, 0}
	if _, err := ParseMultipleReply(Reply{Data: body}); err == nil || !strings.Contains(err.Error(), "not monotonic") {
		t.Fatalf("non-monotonic error = %v", err)
	}
}

// TestTypeTextStructArray 覆盖复合类型的可读名：STRUCT/ARRAY 不能退化成 0xNN。
func TestTypeTextStructArray(t *testing.T) {
	if TypeText(TypeStruct) != "STRUCT" {
		t.Fatalf("STRUCT text = %q", TypeText(TypeStruct))
	}
	if TypeText(TypeArray) != "ARRAY" {
		t.Fatalf("ARRAY text = %q", TypeText(TypeArray))
	}
}

// TestParseTypeNameMoreAliases 覆盖无符号整型别名：uint/uint16 与 udint/uint32
// 必须各自映射到正确宽度，别把 uint 当 uint8（那会截断一半的值）。
func TestParseTypeNameMoreAliases(t *testing.T) {
	if typ, ok := ParseTypeName("uint"); !ok || typ != TypeUINT {
		t.Fatalf("uint = %02X/%v", typ, ok)
	}
	if typ, ok := ParseTypeName("uint16"); !ok || typ != TypeUINT {
		t.Fatalf("uint16 = %02X/%v", typ, ok)
	}
	if typ, ok := ParseTypeName("udint"); !ok || typ != TypeUDINT {
		t.Fatalf("udint = %02X/%v", typ, ok)
	}
	if typ, ok := ParseTypeName("uint32"); !ok || typ != TypeUDINT {
		t.Fatalf("uint32 = %02X/%v", typ, ok)
	}
}

// TestMessageRouterPath 覆盖 Message Router 逻辑路径（class 2 / instance 1）。
func TestMessageRouterPath(t *testing.T) {
	p, err := MessageRouterPath()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(p, []byte{0x20, 0x02, 0x24, 0x01}) {
		t.Fatalf("Message Router path = % x", p)
	}
}

// TestBuildForwardOpenRejectsMore 覆盖连接路径过长与连接尺寸为 0 的两道守卫。
func TestBuildForwardOpenRejectsMore(t *testing.T) {
	valid := []byte{0x20, 0x02, 0x24, 0x01}
	// 连接路径超过 255 字（512 字节 = 256 字）：路径字数只有 1 字节，装不下。
	if _, err := BuildForwardOpen(ForwardOpen{
		ConnectionSize: 100,
		ConnectionPath: make([]byte, 512),
	}); err == nil || !strings.Contains(err.Error(), "connection path too long") {
		t.Fatalf("oversized path error = %v", err)
	}
	// 连接尺寸为 0：没有任何可用带宽，必须拒绝。
	if _, err := BuildForwardOpen(ForwardOpen{
		ConnectionSize: 0,
		ConnectionPath: valid,
	}); err == nil || !strings.Contains(err.Error(), "connection size must be >= 1") {
		t.Fatalf("zero size error = %v", err)
	}
}

// TestParseForwardOpenReplyWrongService 覆盖应答服务码不符的拒绝：
// 只有 Forward Open / Large Forward Open 才是合法应答。
func TestParseForwardOpenReplyWrongService(t *testing.T) {
	data := make([]byte, 26)
	if _, err := ParseForwardOpenReply(Reply{
		Service: ServiceReadTag | ServiceReplyMask,
		Data:    data,
	}); err == nil || !strings.Contains(err.Error(), "Forward Open reply has service") {
		t.Fatalf("wrong service error = %v", err)
	}
	// Large Forward Open 应答也要被接受（服务码 0xDB）。
	if _, err := ParseForwardOpenReply(Reply{
		Service: ServiceLargeForwardOpen | ServiceReplyMask,
		Data:    data,
	}); err != nil {
		t.Fatalf("large Forward Open reply rejected: %v", err)
	}
}

// TestParseForwardCloseReply 覆盖 Forward Close 应答校验：状态 0 通过，
// 非 0 返回带服务码的 StatusError。
func TestParseForwardCloseReply(t *testing.T) {
	if err := ParseForwardCloseReply(Reply{}); err != nil {
		t.Fatalf("success close reply rejected: %v", err)
	}
	err := ParseForwardCloseReply(Reply{Status: 0x05})
	if err == nil {
		t.Fatal("error close reply accepted")
	}
	se, ok := err.(*StatusError)
	if !ok || se.Service != ServiceForwardClose || se.Code != 0x05 {
		t.Fatalf("close status error = %#v", err)
	}
}

// TestParseSendUnitDataPropagatesCPFError 覆盖 SendUnitData 在 CPF 损坏时
// 把错误上抛，而不是把后续字节当成 CIP。
func TestParseSendUnitDataPropagatesCPFError(t *testing.T) {
	if _, _, _, err := ParseSendUnitData([]byte{0, 0, 0}); err == nil || !strings.Contains(err.Error(), "CPF needs at least 8 bytes") {
		t.Fatalf("bad CPF error = %v", err)
	}
}

// TestParseSendUnitDataRejectsMore 覆盖连接地址的多余/长度错误与缺数据条目。
func TestParseSendUnitDataRejectsMore(t *testing.T) {
	// 两个连接地址条目：不知道哪个才是真正的连接。
	twoAddr, _ := BuildCPF([]Item{
		{Type: ItemConnectedAddress, Data: []byte{1, 2, 3, 4}},
		{Type: ItemConnectedAddress, Data: []byte{5, 6, 7, 8}},
		{Type: ItemConnectedData, Data: []byte{0, 0}},
	})
	if _, _, _, err := ParseSendUnitData(twoAddr); err == nil || !strings.Contains(err.Error(), "multiple connected address") {
		t.Fatalf("two addr error = %v", err)
	}
	// 地址条目长度不是 4。
	shortAddr, _ := BuildCPF([]Item{
		{Type: ItemConnectedAddress, Data: []byte{1, 2}},
		{Type: ItemConnectedData, Data: []byte{0, 0}},
	})
	if _, _, _, err := ParseSendUnitData(shortAddr); err == nil || !strings.Contains(err.Error(), "connected address item length") {
		t.Fatalf("short addr error = %v", err)
	}
	// 有地址、没有数据条目。
	noData, _ := BuildCPF([]Item{
		{Type: ItemConnectedAddress, Data: []byte{1, 2, 3, 4}},
	})
	if _, _, _, err := ParseSendUnitData(noData); err == nil || !strings.Contains(err.Error(), "no connected data item") {
		t.Fatalf("missing data error = %v", err)
	}
}

// TestBuildReadTagFragBadTag 覆盖分片读请求在标签非法时的错误转发。
func TestBuildReadTagFragBadTag(t *testing.T) {
	if _, err := BuildReadTagFrag("", 1, 0); err == nil || !strings.Contains(err.Error(), "empty tag name") {
		t.Fatalf("empty tag error = %v", err)
	}
}

// TestBuildWriteTagFragGuards 覆盖分片写请求的元素数为 0 与标签非法两道守卫。
func TestBuildWriteTagFragGuards(t *testing.T) {
	if _, err := BuildWriteTagFrag("A", TypeDINT, 0, 0, []byte{1}); err == nil || !strings.Contains(err.Error(), "element count must be >= 1") {
		t.Fatalf("zero count error = %v", err)
	}
	if _, err := BuildWriteTagFrag("", TypeDINT, 1, 0, []byte{1}); err == nil || !strings.Contains(err.Error(), "empty tag name") {
		t.Fatalf("empty tag error = %v", err)
	}
}
