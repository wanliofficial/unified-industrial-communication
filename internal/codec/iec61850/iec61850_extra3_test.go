package iec61850

// 本文件（第三批）聚焦客户端侧的「请求/响应」编解码对称与 TypeSpec 内部
// 结构——前两批钉的是层与错误分支，这一批钉的是「一个读循环、一次写、一次
// 模型浏览」的完整往返，以及 TypeSpec 递归解出来的 structure/array/float 的
// 每个分支。这些都是驱动真正要用的路径。

import (
	"bytes"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// Read：请求/响应往返 + 逐项成功/失败 + 错误分支
// ---------------------------------------------------------------------------

func TestExtraReadRoundTrip(t *testing.T) {
	req := ReadRequest{Names: []ObjectName{DomainObject("LD", "LLN0$ST$Ind1")}}
	pdu, err := BuildReadRequest(7, req)
	if err != nil {
		t.Fatalf("BuildReadRequest: %v", err)
	}
	gotInvoke, gotReq, err := ParseReadRequest(pdu)
	if err != nil {
		t.Fatalf("ParseReadRequest: %v", err)
	}
	if gotInvoke != 7 || len(gotReq.Names) != 1 {
		t.Errorf("parsed read request = invoke %d, %d names", gotInvoke, len(gotReq.Names))
	}
	if gotReq.Names[0].MMSName() != "LD$LLN0$ST$Ind1" {
		t.Errorf("name = %q", gotReq.Names[0].MMSName())
	}
}

func TestExtraReadResponseMixedResults(t *testing.T) {
	// 一个成功项（整数 42）与一个失败项（access-denied）混在一起。
	results := []AccessResult{
		{OK: true, Data: Data{Tag: tagDataInteger, Int: 42}},
		{OK: false, Error: DataErrAccessDenied, Item: "LD/LLN0.ST.Ind1"},
	}
	pdu := BuildReadResponse(3, results)
	resp, err := ParseReadResponse(pdu)
	if err != nil {
		t.Fatalf("ParseReadResponse: %v", err)
	}
	if len(resp.Results) != 2 {
		t.Fatalf("results = %d, want 2", len(resp.Results))
	}
	if !resp.Results[0].OK || resp.Results[0].Data.Int != 42 {
		t.Errorf("result 0 = %+v", resp.Results[0])
	}
	if resp.Results[1].OK || resp.Results[1].Error != DataErrAccessDenied {
		t.Errorf("result 1 = %+v", resp.Results[1])
	}
	// AccessResult.Err：成功为 nil，失败带 DataError。
	if err := resp.Results[0].Err(); err != nil {
		t.Errorf("OK result Err() = %v", err)
	}
	if err := resp.Results[1].Err(); err == nil {
		t.Error("failed result Err() should be non-nil")
	}
}

func TestExtraReadResponseErrors(t *testing.T) {
	// 错误服务标签：错误信息要点名期望的是 read。
	if _, err := ParseReadResponse(ConfirmedResponse(1, appendTLV(nil, ServiceTagWrite, nil))); err == nil || !strings.Contains(err.Error(), "read") {
		t.Errorf("wrong service tag: %v", err)
	}
	// [1] 里一个项解码失败：坏 Data（空 boolean）。
	badData := appendTLV(nil, tagDataBoolean, nil)
	list := appendTLV(nil, contextTag(1, true), badData)
	if _, err := ParseReadResponse(ConfirmedResponse(1, appendTLV(nil, ServiceTagRead, list))); err == nil {
		t.Error("bad access result data should fail")
	}
	// 没有任何 access result。
	emptyList := appendTLV(nil, contextTag(1, true), nil)
	if _, err := ParseReadResponse(ConfirmedResponse(1, appendTLV(nil, ServiceTagRead, emptyList))); err == nil {
		t.Error("empty access result list should fail")
	}
	// parseElement 截断。
	if _, err := ParseReadResponse(ConfirmedResponse(1, appendTLV(nil, ServiceTagRead, []byte{0xA1, 0x05, 0x02}))); err == nil {
		t.Error("truncated listOfAccessResult should fail")
	}
}

// ---------------------------------------------------------------------------
// Write：请求/响应往返 + 成功/失败项 + 错误分支
// ---------------------------------------------------------------------------

func TestExtraWriteRoundTrip(t *testing.T) {
	req := WriteRequest{
		Names:  []ObjectName{DomainObject("LD", "LLN0$ST$Ind1")},
		Values: []Data{{Tag: tagDataBoolean, Bool: true}},
	}
	pdu, err := BuildWriteRequest(5, req)
	if err != nil {
		t.Fatalf("BuildWriteRequest: %v", err)
	}
	invoke, got, err := ParseWriteRequest(pdu)
	if err != nil {
		t.Fatalf("ParseWriteRequest: %v", err)
	}
	if invoke != 5 || len(got.Names) != 1 || !got.Values[0].Bool {
		t.Errorf("parsed write = invoke %d, %+v", invoke, got)
	}
}

func TestExtraWriteRequestErrors(t *testing.T) {
	if _, err := BuildWriteRequest(1, WriteRequest{}); err == nil {
		t.Error("no variable should fail")
	}
	if _, err := BuildWriteRequest(1, WriteRequest{Names: []ObjectName{DomainObject("LD", "L")}}); err == nil {
		t.Error("names/values mismatch should fail")
	}
	// 值编不出来（坏浮点位宽）。
	if _, err := BuildWriteRequest(1, WriteRequest{
		Names:  []ObjectName{DomainObject("LD", "L")},
		Values: []Data{{Tag: tagDataFloat, FloatWidth: 16, Float: 1}},
	}); err == nil {
		t.Error("unencodable value should fail")
	}
}

func TestExtraWriteResponse(t *testing.T) {
	results := []WriteResult{{OK: true}, {OK: false, Error: DataErrAccessDenied, Item: "LD/LLN0.ST.Ind1"}}
	pdu := BuildWriteResponse(2, results)
	resp, err := ParseWriteResponse(pdu)
	if err != nil {
		t.Fatalf("ParseWriteResponse: %v", err)
	}
	if len(resp.Results) != 2 || !resp.Results[0].OK || resp.Results[1].Error != DataErrAccessDenied {
		t.Errorf("write response = %+v", resp.Results)
	}
	// Err 双向。
	if err := resp.Results[0].Err(); err != nil {
		t.Errorf("OK Err() = %v", err)
	}
	if err := resp.Results[1].Err(); err == nil {
		t.Error("failed Err() should be non-nil")
	}
	// 错误服务标签。
	if _, err := ParseWriteResponse(ConfirmedResponse(1, appendTLV(nil, ServiceTagRead, nil))); err == nil {
		t.Error("wrong service tag should fail")
	}
}

// ---------------------------------------------------------------------------
// GetNameList：请求/响应往返 + 错误分支
// ---------------------------------------------------------------------------

func TestExtraGetNameListRoundTrip(t *testing.T) {
	req := GetNameListRequest{Class: 0, Domain: "LD", ContinueAfter: "GGIO1"}
	pdu := BuildGetNameListRequest(9, req)
	invoke, got, err := ParseGetNameListRequest(pdu)
	if err != nil {
		t.Fatalf("ParseGetNameListRequest: %v", err)
	}
	if invoke != 9 || got.Class != 0 || got.Domain != "LD" || got.ContinueAfter != "GGIO1" {
		t.Errorf("parsed = invoke %d, %+v", invoke, got)
	}
}

func TestExtraGetNameListRequestErrors(t *testing.T) {
	// 错误服务标签。
	if _, _, err := ParseGetNameListRequest(ConfirmedRequest(1, appendTLV(nil, ServiceTagRead, nil))); err == nil {
		t.Error("wrong service tag should fail")
	}
	// objectClass 里截断的元素。
	bad := appendTLV(nil, contextTag(0, true), []byte{0x80, 0x05})
	if _, _, err := ParseGetNameListRequest(ConfirmedRequest(1, appendTLV(nil, ServiceTagGetNameList, bad))); err == nil {
		t.Error("truncated objectClass should fail")
	}
}

func TestExtraGetNameListResponse(t *testing.T) {
	pdu := BuildGetNameListResponse([]string{"LLN0", "MMXU1"}, false)
	resp, err := ParseGetNameListResponse(ConfirmedResponse(1, pdu))
	if err != nil {
		t.Fatalf("ParseGetNameListResponse: %v", err)
	}
	if len(resp.Identifiers) != 2 || resp.Identifiers[0] != "LLN0" || resp.Identifiers[1] != "MMXU1" {
		t.Errorf("identifiers = %+v", resp.Identifiers)
	}
	if resp.MoreFollows {
		t.Error("moreFollows=false should parse as false")
	}
	// 省略 moreFollows → 默认 true。
	ids := appendTLV(nil, contextTag(0, true), appendTLV(nil, tagVisibleChars, []byte("LLN0")))
	if r, err := ParseGetNameListResponse(ConfirmedResponse(1, appendTLV(nil, ServiceTagGetNameList, ids))); err != nil || !r.MoreFollows || len(r.Identifiers) != 1 {
		t.Errorf("default moreFollows = %+v, %v", r, err)
	}
	// 错误服务标签。
	if _, err := ParseGetNameListResponse(ConfirmedResponse(1, appendTLV(nil, ServiceTagRead, nil))); err == nil {
		t.Error("wrong service tag should fail")
	}
}

// ---------------------------------------------------------------------------
// GetVariableAccessAttributes：响应往返 + 错误分支
// ---------------------------------------------------------------------------

func TestExtraVarAccessResponseFull(t *testing.T) {
	ts := TypeSpec{Kind: "structure", Components: []TypeSpec{
		{Kind: "integer", Bits: 16},
		{Kind: "visible-string", Bits: 20},
	}}
	enc, err := BuildVarAccessAttrsResponse(true, ts)
	if err != nil {
		t.Fatalf("BuildVarAccessAttrsResponse: %v", err)
	}
	out, err := ParseVarAccessAttrsResponse(ConfirmedResponse(3, enc))
	if err != nil {
		t.Fatalf("ParseVarAccessAttrsResponse: %v", err)
	}
	if !out.Deletable || out.Type.Kind != "structure" || len(out.Type.Components) != 2 {
		t.Errorf("var access = %+v", out)
	}
	// deletable=false。
	enc2, _ := BuildVarAccessAttrsResponse(false, ts)
	out2, err := ParseVarAccessAttrsResponse(ConfirmedResponse(4, enc2))
	if err != nil {
		t.Fatal(err)
	}
	if out2.Deletable {
		t.Error("Deletable should be false")
	}
}

func TestExtraVarAccessResponseErrors(t *testing.T) {
	// 错误服务标签。
	if _, err := ParseVarAccessAttrsResponse(ConfirmedResponse(1, appendTLV(nil, ServiceTagRead, nil))); err == nil {
		t.Error("wrong service tag should fail")
	}
	// 类型 [2] 里截断的类型规格（integer 声明 5 字节、内容为空）。
	badType := appendTLV(nil, 0xA2, []byte{0x85, 0x05})
	if _, err := ParseVarAccessAttrsResponse(ConfirmedResponse(1, appendTLV(nil, ServiceTagVarAccessAttrs, badType))); err == nil {
		t.Error("truncated type spec should fail")
	}
}

// ---------------------------------------------------------------------------
// ParseReject：错误路径
// ---------------------------------------------------------------------------

func TestExtraParseRejectErrors(t *testing.T) {
	if _, err := ParseReject([]byte{0x04, 0x05}); err == nil {
		t.Error("truncated reject should fail")
	}
	if _, err := ParseReject(ConfirmedRequest(1, nil)); err == nil {
		t.Error("wrong tag should fail")
	}
	// rejectReason 解不开（前导 0xFF）→ 保持 0，不报错。
	r, err := ParseReject(appendTLV(nil, ServiceTagReject,
		appendTLV(nil, contextTag(0, false), []byte{0xFF})))
	if err != nil || r.Reason != 0 {
		t.Errorf("bad rejectReason = %+v, %v", r, err)
	}
}

// ---------------------------------------------------------------------------
// TypeSpec：Encode float 默认位宽 / String 的 octet/mms-string
// ---------------------------------------------------------------------------

func TestExtraTypeSpecStringOctetAndMMS(t *testing.T) {
	if got := (TypeSpec{Kind: "octet-string", Bits: 16}).String(); got != "octet-string[16]" {
		t.Errorf("octet-string String = %q", got)
	}
	if got := (TypeSpec{Kind: "mms-string", Bits: 24}).String(); got != "mms-string[24]" {
		t.Errorf("mms-string String = %q", got)
	}
}

// ---------------------------------------------------------------------------
// TypeSpec 递归解码：structure 带分量、array 带元素、float 0xA7 分支
// ---------------------------------------------------------------------------

func TestExtraDecodeTypeSpecStructure(t *testing.T) {
	// structure { components [1] { SEQUENCE { type [1] EXPLICIT <int> } } }
	comp := func(inner TypeSpec) []byte {
		part, _ := EncodeTypeSpec(inner)
		return appendTLV(nil, tagSequence, appendTLV(nil, contextTag(1, true), part))
	}
	ts := TypeSpec{Kind: "structure", Components: []TypeSpec{
		{Kind: "integer", Bits: 16},
		{Kind: "boolean"},
	}}
	var components []byte
	for _, c := range ts.Components {
		components = append(components, comp(c)...)
	}
	frame := appendTLV(nil, tagDataStructure, appendTLV(nil, contextTag(1, true), components))
	got, _, err := DecodeTypeSpec(frame)
	if err != nil {
		t.Fatalf("DecodeTypeSpec: %v", err)
	}
	if got.Kind != "structure" || len(got.Components) != 2 {
		t.Fatalf("decoded structure = %+v", got)
	}
	if got.Components[0].Kind != "integer" || got.Components[0].Bits != 16 {
		t.Errorf("component 0 = %+v", got.Components[0])
	}
	if got.Components[1].Kind != "boolean" {
		t.Errorf("component 1 = %+v", got.Components[1])
	}
}

func TestExtraDecodeTypeSpecArrayWithElement(t *testing.T) {
	// array { numberOfElements [1] 3, elementType [2] EXPLICIT <boolean> }。
	var content []byte
	content = appendTLV(content, contextTag(1, false), encodeInt(3))
	content = append(content, appendTLV(nil, contextTag(2, true), []byte{tagDataBoolean, 0x00})...)
	frame := appendTLV(nil, tagDataArray, content)
	got, _, err := DecodeTypeSpec(frame)
	if err != nil {
		t.Fatalf("DecodeTypeSpec array: %v", err)
	}
	if got.Kind != "array" || got.Count != 3 || got.Elem == nil || got.Elem.Kind != "boolean" {
		t.Errorf("decoded array = %+v", got)
	}
}

func TestExtraDecodeTypeSpecFloatAndErrors(t *testing.T) {
	// float [7] { INTEGER 32, INTEGER 8 }（内层是裸 INTEGER，不是上下文标签）。
	body := appendTLV(nil, tagInt, encodeInt(32))
	body = append(body, appendTLV(nil, tagInt, encodeInt(8))...)
	frame := appendTLV(nil, 0xA7, body)
	got, _, err := DecodeTypeSpec(frame)
	if err != nil {
		t.Fatalf("DecodeTypeSpec float: %v", err)
	}
	if got.Kind != "float" || got.FloatWidth != 32 || got.ExponentWidth != 8 {
		t.Errorf("decoded float = %+v", got)
	}
	// float 里 [0] 的整数解不开（9 字节）。
	badFloat := appendTLV(nil, 0xA7, appendTLV(nil, tagInt, make([]byte, 9)))
	if _, _, err := DecodeTypeSpec(badFloat); err == nil {
		t.Error("bad float width integer should fail")
	}
	// array 的 numberOfElements 解不开。
	badCount := appendTLV(nil, tagDataArray, appendTLV(nil, contextTag(1, false), make([]byte, 9)))
	if _, _, err := DecodeTypeSpec(badCount); err == nil {
		t.Error("bad array count integer should fail")
	}
	// structure 的 component type [1] EXPLICIT 里解不开。
	part := appendTLV(nil, contextTag(1, true), appendTLV(nil, tagInt, make([]byte, 9)))
	badComp := appendTLV(nil, tagDataStructure, appendTLV(nil, contextTag(1, true), appendTLV(nil, tagSequence, part)))
	if _, _, err := DecodeTypeSpec(badComp); err == nil {
		t.Error("bad component type spec should fail")
	}
}

// ---------------------------------------------------------------------------
// Data.Encode：浮点默认位宽
// ---------------------------------------------------------------------------

func TestExtraDataEncodeFloatDefaultWidth(t *testing.T) {
	// FloatWidth 为 0 时按 32 位编码，再解回来仍是 float32。
	d := Data{Tag: tagDataFloat, Float: 1.5}
	enc, err := d.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	got, _, err := DecodeData(enc)
	if err != nil {
		t.Fatalf("DecodeData: %v", err)
	}
	if got.FloatWidth != 32 || got.Float != 1.5 {
		t.Errorf("round-trip float = %+v", got)
	}
}

// ---------------------------------------------------------------------------
// ObjectName：Encode 未知形态不崩；ParseObjectRef 空引用
// ---------------------------------------------------------------------------

func TestExtraParseObjectRefEmpty(t *testing.T) {
	if _, err := ParseObjectRef("   ", ""); err == nil || !strings.Contains(err.Error(), "empty object reference") {
		t.Errorf("empty ref: %v", err)
	}
	if _, err := ParseObjectRef("noSlashHere", ""); err == nil {
		t.Errorf("ref without a slash: %v", err)
	}
	if _, err := ParseObjectRef("LD/", ""); err == nil {
		t.Errorf("ref with empty tail: %v", err)
	}
}

// bytes 占位避免 gofmt 抱怨未使用的 import（strings 已在上面用到）。
var _ = bytes.Equal
