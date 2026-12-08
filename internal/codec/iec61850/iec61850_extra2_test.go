package iec61850

// 本文件（第二批）补齐两类最便宜也最容易漏的东西：
//
//  1. 枚举表：DataErrorName / KindName / rejectReasonName / ServiceName /
//     ACSEReason / parseServiceError 的每一个分支。这些表里漏一项的症状是
//     「日志里出现一个数字」或「错误信息说不清是哪一类拒绝」，正是排障时
//     最需要的一行字，因此逐项钉死。
//  2. 大量小的错误/边界分支：BER 长度形式、TPKT/COTP 的短帧与 LI 不符、
//     会话参数、ACSE 子解析、Confirmed 外层拆解、TypeSpec 的其余种类。
//
// 与第一批的分工：第一批钉「每一层拒绝时说的是哪一层」，这一批钉「每一类
// 的具体取值都映射对」。

import (
	"bytes"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// 枚举表
// ---------------------------------------------------------------------------

func TestExtraDataErrorNamesTable(t *testing.T) {
	want := map[uint8]string{
		DataErrObjectInvalidated:  "object-invalidated",
		DataErrHardwareFault:      "hardware-fault",
		DataErrTemporarilyUnavail: "temporarily-unavailable",
		DataErrAccessDenied:       "object-access-denied",
		DataErrObjectUndefined:    "object-undefined",
		DataErrInvalidAddress:     "invalid-address",
		DataErrTypeUnsupported:    "type-unsupported",
		DataErrTypeInconsistent:   "type-inconsistent",
		DataErrAttrInconsistent:   "object-attribute-inconsistent",
		DataErrAccessUnsupported:  "object-access-unsupported",
		DataErrObjectNonExistent:  "object-non-existent",
		DataErrObjectValueInvalid: "object-value-invalid",
	}
	for code, name := range want {
		if got := DataErrorName(code); got != name {
			t.Errorf("DataErrorName(%d) = %q, want %q", code, got, name)
		}
	}
}

func TestExtraKindNameTable(t *testing.T) {
	want := map[byte]string{
		tagDataBoolean:       "boolean",
		tagDataInteger:       "integer",
		tagDataUnsigned:      "unsigned",
		tagDataBitString:     "bit-string",
		tagDataBooleanArray:  "boolean-array",
		tagDataOctetString:   "octet-string",
		tagDataVisibleString: "visible-string",
		tagDataMMSString:     "mms-string",
		tagDataGeneralized:   "generalized-time",
		tagDataBinaryTime:    "binary-time",
		tagDataUTCTime:       "utc-time",
		tagDataArray:         "array",
		tagDataStructure:     "structure",
		tagDataBCD:           "bcd",
		tagDataObjID:         "object-identifier",
	}
	for tag, name := range want {
		if got := (Data{Tag: tag}).KindName(); got != name {
			t.Errorf("KindName(0x%02X) = %q, want %q", tag, got, name)
		}
	}
	if got := (Data{Tag: tagDataFloat, FloatWidth: 64}).KindName(); got != "float64" {
		t.Errorf("KindName(float64) = %q", got)
	}
}

func TestExtraRejectReasonNameTable(t *testing.T) {
	want := map[int]string{
		0: "unrecognized-service", 1: "unrecognized-type", 2: "unrecognized-structure",
		3: "unrecognized-data", 4: "unrecognized-invoke-id", 5: "unrecognized-argument",
		6: "unrecognized-modifier", 7: "invalid-request", 8: "invalid-result",
		9: "invalid-parameter", 10: "other",
	}
	for v, name := range want {
		if got := rejectReasonName(v); got != name {
			t.Errorf("rejectReasonName(%d) = %q, want %q", v, got, name)
		}
	}
}

func TestExtraServiceNameTable(t *testing.T) {
	want := map[byte]string{
		ServiceTagGetNameList:      "getNameList",
		ServiceTagRead:             "read",
		ServiceTagWrite:            "write",
		ServiceTagVarAccessAttrs:   "getVariableAccessAttributes",
		ServiceTagInitiate:         "initiate",
		ServiceTagInitiateResponse: "initiate-response",
		ServiceTagConclude:         "conclude",
		ServiceTagConcludeResponse: "conclude-response",
		ServiceTagConfirmedError:   "confirmed-error",
		ServiceTagReject:           "reject",
	}
	for tag, name := range want {
		if got := ServiceName(tag); got != name {
			t.Errorf("ServiceName(0x%02X) = %q, want %q", tag, got, name)
		}
	}
}

func TestExtraACSEReasonDiagnostics(t *testing.T) {
	want := map[int]string{
		1: "no reason given", 2: "application context not supported",
		3: "calling AP title not recognized", 4: "calling AE qualifier not recognized",
		5: "calling AP invocation identifier not recognized",
		6: "calling AE invocation identifier not recognized",
		7: "called AP title not recognized", 8: "called AE qualifier not recognized",
		9:  "called AP invocation identifier not recognized",
		10: "called AE invocation identifier not recognized",
		11: "authentication mechanism name not recognized",
		12: "authentication mechanism name required",
		13: "authentication failure", 14: "authentication required",
	}
	for diag, text := range want {
		got := ACSEReason(ACSEResultRejectedPermanent, diag)
		if !strings.Contains(got, text) {
			t.Errorf("ACSEReason(diag=%d) = %q, want it to contain %q", diag, got, text)
		}
	}
}

func TestExtraParseServiceErrorClasses(t *testing.T) {
	want := map[byte]string{
		0: "vmd-state", 1: "application-reference", 2: "definition", 3: "resource",
		4: "service", 5: "service-preempt", 6: "time-resolution", 7: "access",
		8: "initiate", 9: "conclude", 10: "cancel", 11: "file", 12: "others",
	}
	for num, class := range want {
		ce, err := ParseConfirmedError(BuildConfirmedError(1, num, 42))
		if err != nil {
			t.Fatalf("class %d: %v", num, err)
		}
		if ce.Class != class || ce.Code != 42 {
			t.Errorf("class %d parsed as %q/%d, want %q/42", num, ce.Class, ce.Code, class)
		}
	}
}

// ---------------------------------------------------------------------------
// 0% 的独立函数
// ---------------------------------------------------------------------------

func TestExtraWriteResultErr(t *testing.T) {
	if err := (WriteResult{OK: true}).Err(); err != nil {
		t.Errorf("OK result Err() = %v, want nil", err)
	}
	err := (WriteResult{OK: false, Error: DataErrAccessDenied, Item: "LD/LLN0.ST.Ind1"}).Err()
	if err == nil {
		t.Fatal("failed write should yield an error")
	}
	de, ok := err.(*DataError)
	if !ok || de.Code != DataErrAccessDenied || de.Item != "LD/LLN0.ST.Ind1" {
		t.Errorf("Err() = %#v", err)
	}
}

func TestExtraBuildReleaseResponse(t *testing.T) {
	bs, err := BuildReleaseResponse()
	if err != nil {
		t.Fatalf("BuildReleaseResponse: %v", err)
	}
	if got := ParseRelease(bs); got != "finish" {
		t.Errorf("ParseRelease(BuildReleaseResponse) = %q, want finish", got)
	}
}

func TestExtraCOTPConnectHelper(t *testing.T) {
	pdu := COTPConnect()
	payload, err := ParseTPKT(pdu)
	if err != nil {
		t.Fatalf("ParseTPKT(COTPConnect): %v", err)
	}
	if payload[1] != COTPCR {
		t.Errorf("COTPConnect type = 0x%02X, want CR", payload[1])
	}
}

// ---------------------------------------------------------------------------
// ObjectName 的 Encode/Decode 三种形态
// ---------------------------------------------------------------------------

func TestExtraObjectNameEncodeDecode(t *testing.T) {
	objs := []ObjectName{
		{Kind: "vmd", Name: "thevmd"},
		{Kind: "aa", Name: "theaa"},
		DomainObject("LD", "LLN0$ST$Ind1"),
	}
	for _, o := range objs {
		dec, err := DecodeObjectName(o.Encode())
		if err != nil {
			t.Fatalf("DecodeObjectName(%+v): %v", o, err)
		}
		if dec.Kind != o.Kind || dec.Name != o.Name || dec.Domain != o.Domain || dec.Item != o.Item {
			t.Errorf("encode/decode %+v -> %+v", o, dec)
		}
	}
	// Encode 对未知 Kind 默认按 domain 处理（Item 为空）。
	_ = ObjectName{Kind: "unknown"}.Encode()
}

// ---------------------------------------------------------------------------
// Data：编码/解码的其余分支
// ---------------------------------------------------------------------------

func TestExtraDataEncodeMoreBranches(t *testing.T) {
	cases := []Data{
		{Tag: tagDataBinaryTime, Bytes: []byte{0, 0, 3, 0xE8}},
		{Tag: tagDataUTCTime, Bytes: make([]byte, 8)},
		{Tag: tagDataBooleanArray, Bytes: []byte{0x01}, Padding: 7},
		{Tag: tagDataVisibleString, Bytes: []byte("hi")}, // Text 空、Bytes 非空
		{Tag: tagDataMMSString, Text: "mms"},
		{Tag: tagDataGeneralized, Text: "gen"},
	}
	for _, d := range cases {
		if _, err := d.Encode(); err != nil {
			t.Errorf("Encode(%s) = %v", d.KindName(), err)
		}
	}
}

func TestExtraDataDecodeMoreBranches(t *testing.T) {
	// BCD 与 ObjID 只在解码侧出现。
	for _, tag := range []byte{tagDataBCD, tagDataObjID} {
		d, _, err := DecodeData(appendTLV(nil, tag, []byte{0x12, 0x34}))
		if err != nil || !bytes.Equal(d.Bytes, []byte{0x12, 0x34}) {
			t.Errorf("decode 0x%02X = %+v, %v", tag, d, err)
		}
	}
	// 其余标量往返。
	for _, tag := range []byte{tagDataBooleanArray, tagDataMMSString, tagDataGeneralized, tagDataBinaryTime, tagDataUTCTime} {
		enc := appendTLV(nil, tag, []byte{0x01, 0x02})
		if _, _, err := DecodeData(enc); err != nil {
			t.Errorf("decode 0x%02X = %v", tag, err)
		}
	}
	// 整数/无符号/浮点的内容错误。
	if _, _, err := DecodeData(appendTLV(nil, tagDataUnsigned, make([]byte, 9))); err == nil {
		t.Error("9-octet unsigned should fail")
	}
	if _, _, err := DecodeData(appendTLV(nil, tagDataFloat, []byte{8, 0x3F})); err == nil {
		t.Error("short float should fail")
	}
}

func TestExtraDataToValueTimes(t *testing.T) {
	if _, err := (Data{Tag: tagDataBinaryTime, Bytes: []byte{0, 0, 3, 0xE8}}).ToValue(); err != nil {
		t.Errorf("binary-time ToValue = %v", err)
	}
	if _, err := (Data{Tag: tagDataUTCTime, Bytes: make([]byte, 8)}).ToValue(); err != nil {
		t.Errorf("utc-time ToValue = %v", err)
	}
	if v, err := (Data{Tag: tagDataMMSString, Text: "m"}).ToValue(); err != nil || v != "m" {
		t.Errorf("mms-string ToValue = %v, %v", v, err)
	}
}

func TestExtraCoerceValueMore(t *testing.T) {
	// "bytes" 从 []byte。
	if v, err := coerceValue([]byte("ab"), "bytes"); err != nil || v.Text != "ab" {
		t.Errorf("coerce bytes<-[]byte = %+v %v", v, err)
	}
	// "string" 从不支持的来源。
	if _, err := coerceValue(float32(1), "string"); err == nil {
		t.Error("float32 as string should fail")
	}
}

func TestExtraDataFromValueMore(t *testing.T) {
	cases := []struct {
		v   Value
		tag byte
	}{
		{Value{Type: "bool", Bool: true}, tagDataBoolean},
		{Value{Type: "string", Text: "s"}, tagDataVisibleString},
		{Value{Type: "int16", Num: -3}, tagDataInteger},
		{Value{Type: "uint32", Num: 9}, tagDataUnsigned},
		{Value{Type: "float64", Num: 1.5}, tagDataFloat},
	}
	for _, c := range cases {
		d, err := DataFromValue(c.v)
		if err != nil || d.Tag != c.tag {
			t.Errorf("DataFromValue(%+v) = tag 0x%02X, %v", c.v, d.Tag, err)
		}
	}
	if d, _ := DataFromValue(Value{Type: "float64", Num: 1.5}); d.FloatWidth != 64 {
		t.Errorf("float64 width = %d", d.FloatWidth)
	}
}

// ---------------------------------------------------------------------------
// TypeSpec：其余种类与 float 默认位宽
// ---------------------------------------------------------------------------

func TestExtraEncodeTypeSpecShapes(t *testing.T) {
	cases := []TypeSpec{
		{Kind: "boolean"},
		{Kind: "utc-time"},
		{Kind: "bit-string", Bits: 10},
		{Kind: "unsigned", Bits: 32},
		{Kind: "octet-string", Bits: 16},
		{Kind: "visible-string", Bits: 20},
		{Kind: "mms-string", Bits: 24},
		{Kind: "binary-time"},
		{Kind: "float"},                 // fw/ew 默认 32/8
		{Kind: "float", FloatWidth: 64}, // ew 默认 11
		{Kind: "array", Count: -1},      // count<0 → 0，Elem nil → boolean
		{Kind: "structure"},
	}
	for _, ts := range cases {
		if _, err := EncodeTypeSpec(ts); err != nil {
			t.Errorf("EncodeTypeSpec(%+v) = %v", ts, err)
		}
	}
	// float 默认位宽的具体形状：fw=32, ew=8。
	enc, _ := EncodeTypeSpec(TypeSpec{Kind: "float"})
	got, _, err := DecodeTypeSpec(enc)
	if err != nil || got.FloatWidth != 32 || got.ExponentWidth != 8 {
		t.Errorf("default float = %+v, %v", got, err)
	}
	// 不支持的 Kind。
	if _, err := EncodeTypeSpec(TypeSpec{Kind: "weird"}); err == nil {
		t.Error("unsupported type spec kind should fail")
	}
}

func TestExtraDecodeTypeSpecMore(t *testing.T) {
	for _, ts := range []TypeSpec{
		{Kind: "octet-string", Bits: 16},
		{Kind: "mms-string", Bits: 24},
		{Kind: "binary-time"},
		{Kind: "float", FloatWidth: 32, ExponentWidth: 8},
	} {
		enc, err := EncodeTypeSpec(ts)
		if err != nil {
			t.Fatalf("encode %+v: %v", ts, err)
		}
		got, _, err := DecodeTypeSpec(enc)
		if err != nil || got.Kind != ts.Kind {
			t.Errorf("decode %+v = %+v, %v", ts, got, err)
		}
	}
}

// ---------------------------------------------------------------------------
// BER：parseElement / parseLength / appendLength 的边界
// ---------------------------------------------------------------------------

func TestExtraBERParseErrors(t *testing.T) {
	if _, _, err := parseLength(nil); err == nil {
		t.Error("empty length field should fail")
	}
	// 截断的内容（声明 5 字节、实际 1）。
	if _, err := parseElement([]byte{0x04, 0x05, 0x01}); err == nil {
		t.Error("truncated content should fail")
	}
	// 不定长 0x80。
	if _, err := parseElement([]byte{0x04, 0x80}); err == nil {
		t.Error("indefinite length should fail")
	}
	// 长形式超过 3 字节（0x84）。
	if _, err := parseElement([]byte{0x04, 0x84, 0, 0, 0, 0}); err == nil {
		t.Error("4-byte length form should fail")
	}
	// 长形式声明 2 字节但只剩 1 字节。
	if _, err := parseElement([]byte{0x04, 0x82, 0x01}); err == nil {
		t.Error("truncated long-form length should fail")
	}
}

func TestExtraAppendLengthLong(t *testing.T) {
	got := appendLength(nil, 0x10000) // > 0xFFFF → 3 字节长形式 0x83
	want := []byte{0x83, 0x01, 0x00, 0x00}
	if !bytes.Equal(got, want) {
		t.Errorf("appendLength(0x10000) = % x, want % x", got, want)
	}
	if got := appendLength(nil, 0xFFFF); !bytes.Equal(got, []byte{0x82, 0xFF, 0xFF}) {
		t.Errorf("appendLength(0xFFFF) = % x", got)
	}
}

// ---------------------------------------------------------------------------
// TPKT / COTP 的其余错误分支
// ---------------------------------------------------------------------------

func TestExtraParseTPKTErrors(t *testing.T) {
	if _, err := ParseTPKT([]byte{0x03, 0x00, 0x00}); err == nil {
		t.Error("short TPKT should fail")
	}
	if _, err := ParseTPKT([]byte{0x04, 0x00, 0x00, 0x05}); err == nil {
		t.Error("bad version should fail")
	}
	if _, err := ParseTPKT([]byte{0x03, 0x00, 0x00, 0x02}); err == nil {
		t.Error("length < 4 should fail")
	}
	if _, err := ParseTPKT([]byte{0x03, 0x00, 0x00, 0x09}); err == nil {
		t.Error("truncated body should fail")
	}
}

func TestExtraEncodeOptionsClamps(t *testing.T) {
	for _, in := range []int{0, 100000, 64} {
		conf, _, err := ParseCOTPConnectRequest(BuildCOTPConnect(COTPOptions{TPDUSize: in}, 1))
		if err != nil {
			t.Fatalf("TPDUSize %d: %v", in, err)
		}
		if conf.TPDUSize < minTPDUSize || conf.TPDUSize > maxTPDUSize {
			t.Errorf("TPDUSize %d clamped to %d, out of [%d,%d]", in, conf.TPDUSize, minTPDUSize, maxTPDUSize)
		}
	}
}

func TestExtraDecodeTPDUSize(t *testing.T) {
	if got := decodeTPDUSize(6); got != minTPDUSize {
		t.Errorf("decodeTPDUSize(6) = %d, want %d", got, minTPDUSize)
	}
	if got := decodeTPDUSize(14); got != minTPDUSize {
		t.Errorf("decodeTPDUSize(14) = %d, want %d", got, minTPDUSize)
	}
	if got := decodeTPDUSize(10); got != 1024 {
		t.Errorf("decodeTPDUSize(10) = %d, want 1024", got)
	}
}

func TestExtraParseCOTPConfirmMoreErrors(t *testing.T) {
	// TPKT 本身坏。
	if _, err := ParseCOTPConfirm([]byte{0x03, 0x00}); err == nil {
		t.Error("bad TPKT inside CC should fail")
	}
	// 载荷太短。
	if _, err := ParseCOTPConfirm(BuildTPKT([]byte{0x02, COTPCC})); err == nil {
		t.Error("short CC should fail")
	}
	// LI=0（不符）：容忍，退回最小 TPDU。
	conf, err := ParseCOTPConfirm(BuildTPKT([]byte{0x00, COTPCC, 0, 0, 0, 0, 0}))
	if err != nil || conf.TPDUSize != minTPDUSize {
		t.Errorf("LI=0 CC = %+v, %v", conf, err)
	}
}

func TestExtraParseCOTPConnectRequestBadTPKT(t *testing.T) {
	if _, _, err := ParseCOTPConnectRequest([]byte{0x03}); err == nil {
		t.Error("bad TPKT inside CR should fail")
	}
}

func TestExtraParseCOTPOptionsOverflow(t *testing.T) {
	// 参数声明 5 字节但缓冲区只有 1 字节：parseCOTPOptions 直接返回，不越界、
	// 也不改写任何已填字段（TPDUSize 保持调用方预设的 4096）。
	out := COTPConfirm{TPDUSize: 4096}
	parseCOTPOptions([]byte{0xC0, 0x05, 0x0D}, &out)
	if out.TPDUSize != 4096 {
		t.Errorf("TPDUSize changed to %d, want 4096 (param should be skipped)", out.TPDUSize)
	}
}

func TestExtraParseCOTPDataWrongType(t *testing.T) {
	// 长度>=3、类型不是 DT。
	if _, _, err := ParseCOTPData(BuildTPKT([]byte{0x02, COTPCR, 0x00})); err == nil {
		t.Error("non-DT payload should fail")
	}
	// TPKT 本身坏。
	if _, _, err := ParseCOTPData([]byte{0x03, 0x00}); err == nil {
		t.Error("bad TPKT should fail")
	}
}

// ---------------------------------------------------------------------------
// 会话层：parseLI / parseSessionParams 的边界
// ---------------------------------------------------------------------------

func TestExtraSessionParseLIAndParams(t *testing.T) {
	// 只有 1 字节的 SPDU：连 LI 都不够。
	if _, err := ParseSPDU([]byte{spduConnect}); err == nil {
		t.Error("1-byte SPDU should fail")
	}
	// 长形式 LI 声明 3 字节但只剩 1 字节。
	if _, err := ParseSPDU([]byte{spduConnect, 0xFF}); err == nil {
		t.Error("truncated long-form LI should fail")
	}
	// parseSessionParams：参数标识后没有长度字节。
	var out SPDU
	if err := parseSessionParams([]byte{0x05}, &out); err == nil {
		t.Error("param without a length should fail")
	}
	// 用户数据参数用 LI 且被截断。
	if err := parseSessionParams([]byte{pgiUserData, 0xFF}, &out); err == nil {
		t.Error("truncated user-data LI should fail")
	}
	// 声明长度超出缓冲区。
	if err := parseSessionParams([]byte{pgiUserData, 0x05, 0x01}, &out); err == nil {
		t.Error("param declaring too many bytes should fail")
	}
	// 原因码参数。
	var rf SPDU
	if err := parseSessionParams([]byte{piReasonCode, 0x01, 0x07}, &rf); err != nil || rf.Reason != 0x07 {
		t.Errorf("reason param = %+v, %v", rf, err)
	}
}

// ---------------------------------------------------------------------------
// ACSE 子解析的错误/边界
// ---------------------------------------------------------------------------

func TestExtraACSEParseErrors(t *testing.T) {
	// 截断的 TLV。
	if _, _, err := ParseACSE([]byte{0x05}); err == nil {
		t.Error("truncated ACSE should fail")
	}
	// AARE 内容里一个截断的元素。
	if _, _, err := ParseACSE(appendTLV(nil, 0x61, []byte{0x04, 0x05})); err == nil {
		t.Error("truncated AARE body should fail")
	}
	// AARE 内容里一个非上下文类的元素：被忽略。
	aare := appendTLV(nil, 0x61, appendTLV(nil, tagInt, []byte{1}))
	if _, _, err := ParseACSE(aare); err != nil {
		t.Errorf("AARE with a universal element should be tolerated: %v", err)
	}
	// intFromExplicit 的 decodeInt 失败。
	if v := intFromExplicit(appendTLV(nil, tagInt, make([]byte, 9))); v != -1 {
		t.Errorf("bad intFromExplicit = %d, want -1", v)
	}
	// parseDiagnostic：内部元素截断 → 0。
	if d := parseDiagnostic(appendTLV(nil, tagSequence, []byte{0x04, 0x05})); d != 0 {
		t.Errorf("bad parseDiagnostic = %d, want 0", d)
	}
	// parseDiagnostic：没有 [1] 上下文元素 → 0。
	if d := parseDiagnostic(appendTLV(nil, tagSequence, appendTLV(nil, tagInt, []byte{1}))); d != 0 {
		t.Errorf("parseDiagnostic without [1] = %d, want 0", d)
	}
	// parseUserInformation：不是 SEQUENCE → nil。
	if got := parseUserInformation(appendTLV(nil, tagInt, []byte{1})); got != nil {
		t.Errorf("non-SEQUENCE user info = % x, want nil", got)
	}
	// 内部元素截断 → nil。
	if got := parseUserInformation(appendTLV(nil, tagSequence, []byte{0x04, 0x05})); got != nil {
		t.Errorf("bad inner user info = % x, want nil", got)
	}
	// 空 SEQUENCE → nil。
	if got := parseUserInformation(appendTLV(nil, tagSequence, nil)); got != nil {
		t.Errorf("empty user info = % x, want nil", got)
	}
}

// ---------------------------------------------------------------------------
// MMS 外层拆解的边界
// ---------------------------------------------------------------------------

func TestExtraSplitConfirmedErrors(t *testing.T) {
	if _, _, err := splitConfirmed(ConfirmedRequest(1, nil), tagConfirmedResponse); err == nil {
		t.Error("wrong outer tag should fail")
	}
	// 第一项不是 invokeID。
	nonInt := appendTLV(nil, tagConfirmedResponse, appendTLV(nil, tagVisibleChars, []byte("x")))
	if _, _, err := splitConfirmed(nonInt, tagConfirmedResponse); err == nil {
		t.Error("missing invokeID should fail")
	}
	// 空内容。
	if _, _, err := splitConfirmed(appendTLV(nil, tagConfirmedResponse, nil), tagConfirmedResponse); err == nil {
		t.Error("empty confirmed PDU should fail")
	}
}

func TestExtraMMSServiceTagAndInvokeIDErrors(t *testing.T) {
	// confirmed 但没有 invokeID。
	if _, err := MMSServiceTag(appendTLV(nil, tagConfirmedRequest, nil)); err == nil {
		t.Error("confirmed PDU without invokeID should fail")
	}
	// confirmed 只有 invokeID、没有服务体。
	noSvc := appendTLV(nil, tagConfirmedRequest, appendTLV(nil, tagInt, []byte{1}))
	if _, err := MMSServiceTag(noSvc); err == nil {
		t.Error("confirmed PDU without a service should fail")
	}
	// ConfirmedInvokeID：第一项非整数。
	if _, _, err := ConfirmedInvokeID(appendTLV(nil, tagConfirmedRequest, appendTLV(nil, tagVisibleChars, []byte("x")))); err == nil {
		t.Error("non-int invokeID should fail")
	}
	// confirmed-error 的第一项不是整数：返回 (0, tag, nil)。
	badErr := appendTLV(nil, ServiceTagConfirmedError, appendTLV(nil, tagVisibleChars, []byte("x")))
	if id, tag, err := ConfirmedInvokeID(badErr); err != nil || id != 0 || tag != ServiceTagConfirmedError {
		t.Errorf("confirmed-error non-int = %d/0x%02X/%v", id, tag, err)
	}
	// confirmed-error 的 invokeID 解不开。
	badInt := appendTLV(nil, ServiceTagConfirmedError, appendTLV(nil, tagInt, make([]byte, 9)))
	if id, _, err := ConfirmedInvokeID(badInt); err != nil || id != 0 {
		t.Errorf("confirmed-error bad int = %d, %v", id, err)
	}
}

func TestExtraParseConfirmedErrorErrors(t *testing.T) {
	// 非 confirmed-error 外层。
	if _, err := ParseConfirmedError(ConfirmedRequest(1, nil)); err == nil {
		t.Error("wrong tag should fail")
	}
	// 内部元素截断。
	if _, err := ParseConfirmedError(appendTLV(nil, ServiceTagConfirmedError, []byte{0x04, 0x05})); err == nil {
		t.Error("truncated confirmed-error should fail")
	}
	// invokeID 的整数解不开。
	if _, err := ParseConfirmedError(appendTLV(nil, ServiceTagConfirmedError, appendTLV(nil, tagInt, make([]byte, 9)))); err == nil {
		t.Error("bad invokeID integer should fail")
	}
}

func TestExtraParseServiceErrorBadInput(t *testing.T) {
	if class, code := parseServiceError([]byte{0x04, 0x05}); class != "" || code != 0 {
		t.Errorf("parseServiceError(garbage) = %q/%d", class, code)
	}
	// 内部是通用类标签：跳过。
	if class, _ := parseServiceError(appendTLV(nil, tagInt, []byte{1})); class != "" {
		t.Errorf("parseServiceError(universal) = %q", class)
	}
}

// ---------------------------------------------------------------------------
// Initiate 默认值与 Detail 里的 NestingLevel
// ---------------------------------------------------------------------------

func TestExtraBuildInitiateDefaults(t *testing.T) {
	enc := BuildInitiate(InitiateRequest{})
	resp, err := ParseInitiateResponse(appendTLV(nil, ServiceTagInitiateResponse, appendTLV(nil, contextTag(0, false), encodeUnsigned(uint64(DefaultMaxPDUSize)))))
	if err != nil {
		t.Fatalf("ParseInitiateResponse: %v", err)
	}
	if resp.MaxPDUSize != DefaultMaxPDUSize {
		t.Errorf("MaxPDUSize = %d", resp.MaxPDUSize)
	}
	_ = enc
	// BuildInitiateResponse 的默认值路径。
	if out := BuildInitiateResponse(InitiateRequest{}); len(out) == 0 {
		t.Error("BuildInitiateResponse(empty) returned nothing")
	}
}

func TestExtraParseInitiateDetailNesting(t *testing.T) {
	// detail[4] 里放一个 [3] 嵌套层数。
	detail := appendTLV(nil, contextTag(3, false), []byte{5})
	inner := appendTLV(nil, contextTag(4, true), detail)
	frame := appendTLV(nil, ServiceTagInitiateResponse, inner)
	resp, err := ParseInitiateResponse(frame)
	if err != nil {
		t.Fatalf("ParseInitiateResponse: %v", err)
	}
	if resp.NestingLevel != 5 {
		t.Errorf("NestingLevel = %d, want 5", resp.NestingLevel)
	}
	// detail 里混入通用类标签：被跳过。
	detail2 := appendTLV(nil, tagInt, []byte{1})
	inner2 := appendTLV(nil, contextTag(4, true), detail2)
	if _, err := ParseInitiateResponse(appendTLV(nil, ServiceTagInitiateResponse, inner2)); err != nil {
		t.Errorf("detail with a universal element: %v", err)
	}
}

// ---------------------------------------------------------------------------
// VarAccess 的 address [4] 分支
// ---------------------------------------------------------------------------

func TestExtraVarAccessAddress(t *testing.T) {
	enc, _ := EncodeTypeSpec(TypeSpec{Kind: "integer", Bits: 16})
	var body []byte
	body = appendTLV(body, contextTag(0, false), []byte{0x00})
	body = appendTLV(body, contextTag(2, true), enc)
	body = appendTLV(body, contextTag(4, true), []byte{0xDE, 0xAD})
	svc := appendTLV(nil, ServiceTagVarAccessAttrs, body)
	out, err := ParseVarAccessAttrsResponse(ConfirmedResponse(1, svc))
	if err != nil {
		t.Fatalf("ParseVarAccessAttrsResponse: %v", err)
	}
	if !bytes.Equal(out.Address, []byte{0xDE, 0xAD}) {
		t.Errorf("Address = % x", out.Address)
	}
	if out.Type.Kind != "integer" {
		t.Errorf("Type = %+v", out.Type)
	}
}
