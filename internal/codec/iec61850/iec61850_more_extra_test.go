package iec61850

import (
	"math"
	"testing"
)

// 本文件继续给 IEC 61850 的 MMS / 数据结构两层补「畸形输入」路径。
//
// 既有测试已经覆盖了正常的组帧↔解帧往返与大部分应答；这里针对的是包里大量
// 「解析到一半发现帧坏了」的防御分支：BER 截断、长度越界、整数过宽、类型不符、
// 结构体里塞了非预期标签。这些分支平时走不到，但一旦装置发来一个写错的报文，
// 它们决定了我们是就地报错、把问题停在产生它的那一帧，还是解出一个荒谬的值。
//
// 每条用例都构造一个明确畸形的帧，断言对应解析函数返回非 nil 错误——不校验具体
// 文案（文案会随措辞调整），只要求「这条坏帧被拒绝」。构造全部手工拼字节，不复用
// 被测代码，避免「用一个 bug 去证另一个 bug」。

// rawConfirmed 把一段原始服务体包进 confirmed-request/response 外层。
//
// 手写而不走 ConfirmedRequest/ConfirmedResponse：那些 builder 只会产出合法帧，
// 没法把 0xFF 这种坏字节塞到指定解析层去触发防御分支。invokeID 用合法 INTEGER，
// 坏的部分全部落在服务体里。
func rawConfirmed(tag byte, invokeID uint32, service []byte) []byte {
	inner := appendTLV(nil, tagInt, encodeUnsigned(uint64(invokeID)))
	inner = append(inner, service...)
	return appendTLV(nil, tag, inner)
}

// ctx 造一个上下文标签 TLV（dst 恒为 nil）。
func ctx(num byte, constructed bool, content []byte) []byte {
	return appendTLV(nil, contextTag(num, constructed), content)
}

// ---------------------------------------------------------------------------
// data.go：Data / TypeSpec / Value 的畸形输入
// ---------------------------------------------------------------------------

func TestDecodeDataBerTruncated(t *testing.T) {
	// 0xFF 不是合法 TLV（长度字节缺失），parseElement 在第一步就报错。
	if _, _, err := DecodeData([]byte{0xFF}); err == nil {
		t.Fatal("DecodeData(0xFF) 应因 BER 截断报错")
	}
}

func TestDecodeDataUnsupportedTag(t *testing.T) {
	// 0x97 是上下文标签但不属于任何已知 Data 类型，落到 default 分支。
	if _, _, err := DecodeData([]byte{0x97, 0x00}); err == nil {
		t.Fatal("DecodeData(未知标签) 应报 unsupported mms data tag")
	}
}

func TestDecodeDataArrayChildError(t *testing.T) {
	// [0] ARRAY，内容是一个坏字节：子元素 DecodeData 失败应上抛，而不是被吞掉。
	if _, _, err := DecodeData([]byte{0xA1, 0x01, 0xFF}); err == nil {
		t.Fatal("DecodeData(数组内容畸形) 应报错")
	}
}

func TestToValueUnsignedOverflow(t *testing.T) {
	// Unsigned 超过 int64 上限时拒绝：平台侧用 float64 承载会丢精度，报错比悄悄截断安全。
	d := Data{Tag: tagDataUnsigned, Uint: math.MaxUint64}
	if _, err := d.ToValue(); err == nil {
		t.Fatal("ToValue(uint64 溢出) 应报错")
	}
}

func TestToValueStructure(t *testing.T) {
	// 结构体没有标量值，ToValue 拒绝并提示去寻址某个叶子。
	d := Data{Tag: tagDataStructure}
	if _, err := d.ToValue(); err == nil {
		t.Fatal("ToValue(结构体) 应报错")
	}
}

func TestToValueUnsupportedTag(t *testing.T) {
	// BCD 不在 ToValue 的 switch 里（它是有序字节，没有通用标量含义），落到 default。
	d := Data{Tag: tagDataBCD}
	if _, err := d.ToValue(); err == nil {
		t.Fatal("ToValue(BCD) 应报 unsupported mms data type")
	}
}

func TestValueFromDataPropagatesError(t *testing.T) {
	// ValueFromData 先调 ToValue；结构体的错误必须原样传上去，不能被 coerceValue 掩盖。
	if _, err := ValueFromData(Data{Tag: tagDataArray}, "int"); err == nil {
		t.Fatal("ValueFromData(数组) 应透传 ToValue 的错误")
	}
}

// typeSpecTooLong 造一个「INTEGER 内容恰好 9 字节」的类型参数：超过 BER 允许的 8 字节，
// typeSpecInt→decodeInt 应报错。tag 决定是 bit-string / integer / unsigned / 字符串族里的哪一个。
func typeSpecTooLong(tag byte) []byte {
	return appendTLV(nil, tag, []byte{1, 2, 3, 4, 5, 6, 7, 8, 9})
}

func TestDecodeTypeSpecIntegerTooWide(t *testing.T) {
	// integer / unsigned / bit-string / octet / visible / mms-string 六族的宽度参数都走
	// typeSpecInt→decodeInt，9 字节内容一律拒绝。
	for _, tag := range []byte{
		tagDataBitString, tagDataInteger, tagDataUnsigned,
		tagDataOctetString, tagDataVisibleString, tagDataMMSString,
	} {
		if _, _, err := DecodeTypeSpec(typeSpecTooLong(tag)); err == nil {
			t.Fatalf("DecodeTypeSpec(标签 0x%02X 宽度 9 字节) 应报错", tag)
		}
	}
}

func TestDecodeTypeSpecFloatParseError(t *testing.T) {
	// floatingpoint 的类型规约标签是 0xA7（构造），内容要再解析成「格式位宽
	// INTEGER + 指数位宽 INTEGER」。塞一个坏字节失败。
	if _, _, err := DecodeTypeSpec([]byte{0xA7, 0x01, 0xFF}); err == nil {
		t.Fatal("DecodeTypeSpec(float 内容畸形) 应报错")
	}
}

func TestDecodeTypeSpecFloatSkipsNonInt(t *testing.T) {
	// float 内容里混入非 INTEGER 标签：应被跳过（continue），不报错也不收录宽度。
	ts, _, err := DecodeTypeSpec([]byte{0xA7, 0x03, 0x1a, 0x01, 0x01})
	if err != nil {
		t.Fatalf("DecodeTypeSpec(float 含非 INTEGER) 不应报错: %v", err)
	}
	if ts.Kind != "float" || ts.FloatWidth != 0 || ts.ExponentWidth != 0 {
		t.Fatalf("非 INTEGER 宽度应被跳过, 得到 %+v", ts)
	}
}

func TestDecodeTypeSpecArrayInnerError(t *testing.T) {
	// [0] ARRAY 的内容要顺序解析元素，第一个就是坏字节。
	if _, _, err := DecodeTypeSpec([]byte{0xA1, 0x01, 0xFF}); err == nil {
		t.Fatal("DecodeTypeSpec(数组内容畸形) 应报错")
	}
}

func TestDecodeTypeSpecArrayElemTypeError(t *testing.T) {
	// elementType [2] 里塞一个解不开的类型规约，DecodeTypeSpec 递归失败应上抛。
	b := []byte{
		0xA1, 0x06, // [0] ARRAY
		0x81, 0x01, 0x01, // numberOfElements = 1
		0xA2, 0x01, 0xFF, // elementType，内容是坏字节
	}
	if _, _, err := DecodeTypeSpec(b); err == nil {
		t.Fatal("DecodeTypeSpec(elementType 畸形) 应报错")
	}
}

func TestDecodeTypeSpecStructureInnerError(t *testing.T) {
	// structure 的第一个组件就是坏字节。
	if _, _, err := DecodeTypeSpec([]byte{0xA2, 0x01, 0xFF}); err == nil {
		t.Fatal("DecodeTypeSpec(结构内容畸形) 应报错")
	}
}

func TestDecodeTypeSpecStructureSkipsNonComponent(t *testing.T) {
	// structure 里塞一个非 [1] 组件标签：应被跳过（continue），不报错也不收录。
	ts, _, err := DecodeTypeSpec([]byte{0xA2, 0x03, 0x83, 0x01, 0x01})
	if err != nil {
		t.Fatalf("DecodeTypeSpec(含非组件标签) 不应报错: %v", err)
	}
	if ts.Kind != "structure" || len(ts.Components) != 0 {
		t.Fatalf("非组件标签应被跳过, 得到 %+v", ts)
	}
}

func TestDecodeTypeSpecStructureComponentError(t *testing.T) {
	// components [1] 里的项解不开（坏字节），应上抛而不是当成「没有组件」。
	b := []byte{0xA2, 0x03, 0xA1, 0x01, 0xFF}
	if _, _, err := DecodeTypeSpec(b); err == nil {
		t.Fatal("DecodeTypeSpec(组件列表畸形) 应报错")
	}
}

func TestDecodeTypeSpecUnsupportedTag(t *testing.T) {
	// 0x97 上下文标签但不在任何 case 里，落到最后的 default。
	if _, _, err := DecodeTypeSpec([]byte{0x97, 0x00}); err == nil {
		t.Fatal("DecodeTypeSpec(未知类型标签) 应报错")
	}
}

// ---------------------------------------------------------------------------
// mms.go：ObjectName 与 Initiate 的畸形输入
// ---------------------------------------------------------------------------

func TestDecodeObjectNameTruncated(t *testing.T) {
	if _, err := DecodeObjectName([]byte{0xFF}); err == nil {
		t.Fatal("DecodeObjectName(截断) 应报错")
	}
}

func TestDecodeObjectNameUnsupported(t *testing.T) {
	// [3] 既不是 vmd(0)/domain(1)/aa(2)，落到最后的 default。
	if _, err := DecodeObjectName([]byte{0x83, 0x01, 0x01}); err == nil {
		t.Fatal("DecodeObjectName(未知标签) 应报错")
	}
}

func TestDecodeObjectNameDomainSkipsNonVisible(t *testing.T) {
	// domain-specific 名里混入非可见字符串标签：应被跳过，最终因缺 part 报错。
	if _, err := DecodeObjectName([]byte{0xA1, 0x03, 0x83, 0x01, 0x01}); err == nil {
		t.Fatal("DecodeObjectName(域内缺 part) 应报错")
	}
}

// initiateBody 拼一段 Initiate-ResponsePDU 的内容（不含服务标签外层）。
func initiateBody(fields ...[]byte) []byte {
	var inner []byte
	for _, f := range fields {
		inner = append(inner, f...)
	}
	return appendTLV(nil, ServiceTagInitiateResponse, inner)
}

func TestParseInitiateResponseTruncated(t *testing.T) {
	if _, err := ParseInitiateResponse([]byte{0xFF}); err == nil {
		t.Fatal("ParseInitiateResponse(截断) 应报错")
	}
}

func TestParseInitiateResponseCallingRangeError(t *testing.T) {
	// MaxPDUSize 合法、MaxOutstandingCalling 为空：decodeUnsigned 报错。
	body := initiateBody(
		ctx(0, false, encodeUnsigned(65000)),
		ctx(1, false, nil),
	)
	if _, err := ParseInitiateResponse(body); err == nil {
		t.Fatal("ParseInitiateResponse(calling 为空) 应报错")
	}
}

func TestParseInitiateResponseCalledRangeError(t *testing.T) {
	// 前两项合法、MaxOutstandingCalled 为空：第三项 decodeUnsigned 报错。
	body := initiateBody(
		ctx(0, false, encodeUnsigned(65000)),
		ctx(1, false, encodeUnsigned(5)),
		ctx(2, false, nil),
	)
	if _, err := ParseInitiateResponse(body); err == nil {
		t.Fatal("ParseInitiateResponse(called 为空) 应报错")
	}
}

func TestParseInitResponseDetailParseError(t *testing.T) {
	// [4] InitResponseDetail 里塞坏字节：parseInitResponseDetail 的解析循环报错，
	// 但该错误按约定被静默忽略（detail 失败不影响主参数）。
	body := initiateBody(
		ctx(0, false, encodeUnsigned(65000)),
		ctx(4, true, []byte{0xFF}),
	)
	if _, err := ParseInitiateResponse(body); err != nil {
		t.Fatalf("detail 解析失败应被静默忽略而非让整条响应失败: %v", err)
	}
}

// ---------------------------------------------------------------------------
// mms.go：Read / Write / GetNameList / VarAccessAttrs 的畸形输入
// ---------------------------------------------------------------------------

func TestBuildReadRequestEmpty(t *testing.T) {
	if _, err := BuildReadRequest(1, ReadRequest{}); err == nil {
		t.Fatal("BuildReadRequest(无变量) 应报错")
	}
}

func TestParseReadRequestServiceBodyTruncated(t *testing.T) {
	// read 服务体第一层就是坏字节。
	b := rawConfirmed(tagConfirmedRequest, 1, appendTLV(nil, ServiceTagRead, []byte{0xFF}))
	if _, _, err := ParseReadRequest(b); err == nil {
		t.Fatal("ParseReadRequest(服务体截断) 应报错")
	}
}

func TestParseReadRequestListSeqError(t *testing.T) {
	// listOfVariable 的内容是坏字节（本应是 SEQUENCE OF）。
	body := appendTLV(nil, ServiceTagRead, ctx(0, true, []byte{0xFF}))
	if _, _, err := ParseReadRequest(rawConfirmed(tagConfirmedRequest, 1, body)); err == nil {
		t.Fatal("ParseReadRequest(listOfVariable 截断) 应报错")
	}
}

func TestParseReadRequestListInnerError(t *testing.T) {
	// listOfVariable 的 SEQUENCE 项内部塞坏字节。
	seq := appendTLV(nil, tagSequence, []byte{0xFF})
	body := appendTLV(nil, ServiceTagRead, ctx(0, true, seq))
	if _, _, err := ParseReadRequest(rawConfirmed(tagConfirmedRequest, 1, body)); err == nil {
		t.Fatal("ParseReadRequest(变量项内部截断) 应报错")
	}
}

func TestParseReadRequestObjectNameError(t *testing.T) {
	// 变量项里的 ObjectName 畸形：DecodeObjectName 应上抛。
	badName := ctx(0, false, []byte{0xFF})
	seq := appendTLV(nil, tagSequence, badName)
	body := appendTLV(nil, ServiceTagRead, ctx(0, true, seq))
	if _, _, err := ParseReadRequest(rawConfirmed(tagConfirmedRequest, 1, body)); err == nil {
		t.Fatal("ParseReadRequest(ObjectName 畸形) 应报错")
	}
}

func TestParseReadRequestListNameError(t *testing.T) {
	// variableListName [1] 里的 ObjectName 畸形。
	body := appendTLV(nil, ServiceTagRead, ctx(1, true, []byte{0xFF}))
	if _, _, err := ParseReadRequest(rawConfirmed(tagConfirmedRequest, 1, body)); err == nil {
		t.Fatal("ParseReadRequest(variableListName 畸形) 应报错")
	}
}

func TestParseReadResponseServiceBodyTruncated(t *testing.T) {
	b := rawConfirmed(tagConfirmedResponse, 1, appendTLV(nil, ServiceTagRead, []byte{0xFF}))
	if _, err := ParseReadResponse(b); err == nil {
		t.Fatal("ParseReadResponse(服务体截断) 应报错")
	}
}

func TestParseReadResponseSkipsNonList(t *testing.T) {
	// read 体里只有非 [1] 的项：被跳过，最终因没有任何 access result 报错。
	body := appendTLV(nil, ServiceTagRead, ctx(0, false, []byte{0x01}))
	if _, err := ParseReadResponse(rawConfirmed(tagConfirmedResponse, 1, body)); err == nil {
		t.Fatal("ParseReadResponse(无 access result) 应报错")
	}
}

func TestParseReadResponseListInnerError(t *testing.T) {
	// listOfAccessResult 的内容是坏字节。
	body := appendTLV(nil, ServiceTagRead, ctx(1, true, []byte{0xFF}))
	if _, err := ParseReadResponse(rawConfirmed(tagConfirmedResponse, 1, body)); err == nil {
		t.Fatal("ParseReadResponse(access result 截断) 应报错")
	}
}

func TestParseReadResponseDataAccessErrorNoCode(t *testing.T) {
	// 失败项 [0] 存在但没有错误码：parseAccessResult 报错。
	fail := ctx(0, false, nil) // 80 00：空的 dataAccessError
	body := appendTLV(nil, ServiceTagRead, ctx(1, true, fail))
	if _, err := ParseReadResponse(rawConfirmed(tagConfirmedResponse, 1, body)); err == nil {
		t.Fatal("ParseReadResponse(失败项缺错误码) 应报错")
	}
}

func TestParseWriteRequestServiceBodyTruncated(t *testing.T) {
	b := rawConfirmed(tagConfirmedRequest, 1, appendTLV(nil, ServiceTagWrite, []byte{0xFF}))
	if _, _, err := ParseWriteRequest(b); err == nil {
		t.Fatal("ParseWriteRequest(服务体截断) 应报错")
	}
}

func TestParseWriteRequestSkipsNonSpec(t *testing.T) {
	// 第一个 [0] 之后出现非 [0] 的构造项：被跳过。
	body := appendTLV(nil, ServiceTagWrite, ctx(1, true, nil))
	if _, _, err := ParseWriteRequest(rawConfirmed(tagConfirmedRequest, 1, body)); err != nil {
		t.Fatalf("ParseWriteRequest(跳过非规格项) 不应报错: %v", err)
	}
}

func TestParseWriteRequestListSeqError(t *testing.T) {
	// listOfVariable 的内容是坏字节。
	body := appendTLV(nil, ServiceTagWrite, ctx(0, true, []byte{0xFF}))
	if _, _, err := ParseWriteRequest(rawConfirmed(tagConfirmedRequest, 1, body)); err == nil {
		t.Fatal("ParseWriteRequest(listOfVariable 截断) 应报错")
	}
}

func TestParseWriteRequestListInnerError(t *testing.T) {
	seq := appendTLV(nil, tagSequence, []byte{0xFF})
	body := appendTLV(nil, ServiceTagWrite, ctx(0, true, seq))
	if _, _, err := ParseWriteRequest(rawConfirmed(tagConfirmedRequest, 1, body)); err == nil {
		t.Fatal("ParseWriteRequest(变量项内部截断) 应报错")
	}
}

func TestParseWriteRequestObjectNameError(t *testing.T) {
	badName := ctx(0, false, []byte{0xFF})
	seq := appendTLV(nil, tagSequence, badName)
	body := appendTLV(nil, ServiceTagWrite, ctx(0, true, seq))
	if _, _, err := ParseWriteRequest(rawConfirmed(tagConfirmedRequest, 1, body)); err == nil {
		t.Fatal("ParseWriteRequest(ObjectName 畸形) 应报错")
	}
}

func TestParseWriteRequestDataDecodeError(t *testing.T) {
	// 第二个 [0]（listOfData）里是无法解码的 Data。
	emptySpec := ctx(0, true, nil)
	badData := ctx(0, true, []byte{0xFF})
	body := appendTLV(nil, ServiceTagWrite, append(emptySpec, badData...))
	if _, _, err := ParseWriteRequest(rawConfirmed(tagConfirmedRequest, 1, body)); err == nil {
		t.Fatal("ParseWriteRequest(listOfData 畸形) 应报错")
	}
}

func TestParseWriteResponseTruncated(t *testing.T) {
	// 外层 confirmed-response 截断。
	if _, err := ParseWriteResponse([]byte{0xFF}); err == nil {
		t.Fatal("ParseWriteResponse(外层截断) 应报错")
	}
}

func TestParseWriteResponseServiceBodyTruncated(t *testing.T) {
	b := rawConfirmed(tagConfirmedResponse, 1, appendTLV(nil, ServiceTagWrite, []byte{0xFF}))
	if _, err := ParseWriteResponse(b); err == nil {
		t.Fatal("ParseWriteResponse(服务体截断) 应报错")
	}
}

func TestParseGetNameListRequestServiceBodyTruncated(t *testing.T) {
	b := rawConfirmed(tagConfirmedRequest, 1, appendTLV(nil, ServiceTagGetNameList, []byte{0xFF}))
	if _, _, err := ParseGetNameListRequest(b); err == nil {
		t.Fatal("ParseGetNameListRequest(服务体截断) 应报错")
	}
}

func TestParseGetNameListRequestSkipsNonContext(t *testing.T) {
	// objectClass/objectScope 之外的通用标签：被跳过。
	body := appendTLV(nil, ServiceTagGetNameList, appendTLV(nil, tagInt, []byte{0x01}))
	if _, _, err := ParseGetNameListRequest(rawConfirmed(tagConfirmedRequest, 1, body)); err != nil {
		t.Fatalf("ParseGetNameListRequest(跳过通用标签) 不应报错: %v", err)
	}
}

func TestParseGetNameListRequestClassParseError(t *testing.T) {
	// objectClass [0] 的内容是坏字节。
	body := appendTLV(nil, ServiceTagGetNameList, ctx(0, true, []byte{0xFF}))
	if _, _, err := ParseGetNameListRequest(rawConfirmed(tagConfirmedRequest, 1, body)); err == nil {
		t.Fatal("ParseGetNameListRequest(objectClass 截断) 应报错")
	}
}

func TestParseGetNameListRequestScopeParseError(t *testing.T) {
	// objectScope [1] 的内容是坏字节。
	body := appendTLV(nil, ServiceTagGetNameList, ctx(1, true, []byte{0xFF}))
	if _, _, err := ParseGetNameListRequest(rawConfirmed(tagConfirmedRequest, 1, body)); err == nil {
		t.Fatal("ParseGetNameListRequest(objectScope 截断) 应报错")
	}
}

func TestParseGetNameListResponseServiceBodyTruncated(t *testing.T) {
	b := rawConfirmed(tagConfirmedResponse, 1, appendTLV(nil, ServiceTagGetNameList, []byte{0xFF}))
	if _, err := ParseGetNameListResponse(b); err == nil {
		t.Fatal("ParseGetNameListResponse(服务体截断) 应报错")
	}
}

func TestParseGetNameListResponseSkipsNonContext(t *testing.T) {
	body := appendTLV(nil, ServiceTagGetNameList, appendTLV(nil, tagInt, []byte{0x01}))
	if _, err := ParseGetNameListResponse(rawConfirmed(tagConfirmedResponse, 1, body)); err != nil {
		t.Fatalf("ParseGetNameListResponse(跳过通用标签) 不应报错: %v", err)
	}
}

func TestParseGetNameListResponseListParseError(t *testing.T) {
	// listOfIdentifier [0] 的内容是坏字节。
	body := appendTLV(nil, ServiceTagGetNameList, ctx(0, true, []byte{0xFF}))
	if _, err := ParseGetNameListResponse(rawConfirmed(tagConfirmedResponse, 1, body)); err == nil {
		t.Fatal("ParseGetNameListResponse(名字列表截断) 应报错")
	}
}

func TestParseVarAccessAttrsResponseServiceBodyTruncated(t *testing.T) {
	b := rawConfirmed(tagConfirmedResponse, 1, appendTLV(nil, ServiceTagVarAccessAttrs, []byte{0xFF}))
	if _, err := ParseVarAccessAttrsResponse(b); err == nil {
		t.Fatal("ParseVarAccessAttrsResponse(服务体截断) 应报错")
	}
}

func TestParseVarAccessAttrsResponseSkipsNonContext(t *testing.T) {
	body := appendTLV(nil, ServiceTagVarAccessAttrs, appendTLV(nil, tagInt, []byte{0x01}))
	if _, err := ParseVarAccessAttrsResponse(rawConfirmed(tagConfirmedResponse, 1, body)); err != nil {
		t.Fatalf("ParseVarAccessAttrsResponse(跳过通用标签) 不应报错: %v", err)
	}
}

func TestParseVarAccessAttrsResponseTypeError(t *testing.T) {
	// type [2] 里的 TypeSpec 解不开。
	body := appendTLV(nil, ServiceTagVarAccessAttrs, ctx(2, true, []byte{0xFF}))
	if _, err := ParseVarAccessAttrsResponse(rawConfirmed(tagConfirmedResponse, 1, body)); err == nil {
		t.Fatal("ParseVarAccessAttrsResponse(TypeSpec 畸形) 应报错")
	}
}

// ---------------------------------------------------------------------------
// mms.go：ConfirmedError / Reject / 外层拆解
// ---------------------------------------------------------------------------

func TestParseConfirmedErrorTruncated(t *testing.T) {
	if _, err := ParseConfirmedError([]byte{0xFF}); err == nil {
		t.Fatal("ParseConfirmedError(外层截断) 应报错")
	}
}

func TestParseConfirmedErrorInvokeIDRangeError(t *testing.T) {
	// invokeID 的 INTEGER 内容带前导 0xFF（负数字编码）：decodeUnsigned 应报错。
	body := appendTLV(nil, ServiceTagConfirmedError, appendTLV(nil, tagInt, []byte{0xFF}))
	if _, err := ParseConfirmedError(body); err == nil {
		t.Fatal("ParseConfirmedError(invokeID 前导 0xFF) 应报错")
	}
}

func TestParseRejectTruncated(t *testing.T) {
	if _, err := ParseReject([]byte{0xFF}); err == nil {
		t.Fatal("ParseReject(外层截断) 应报错")
	}
}

func TestParseRejectSkipsNonContext(t *testing.T) {
	// rejectReason/rejectedPDU 之外的通用标签：被跳过。
	body := appendTLV(nil, ServiceTagReject, appendTLV(nil, tagInt, []byte{0x01}))
	if _, err := ParseReject(body); err != nil {
		t.Fatalf("ParseReject(跳过通用标签) 不应报错: %v", err)
	}
}

func TestMMSServiceTagTruncated(t *testing.T) {
	if _, err := MMSServiceTag([]byte{0xFF}); err == nil {
		t.Fatal("MMSServiceTag(截断) 应报错")
	}
}

func TestMMSServiceTagNoService(t *testing.T) {
	// confirmed-request 里只有 invokeID、没有服务体：取服务标签时 parseElement 报错。
	inner := appendTLV(nil, tagInt, encodeUnsigned(1))
	if _, err := MMSServiceTag(appendTLV(nil, tagConfirmedRequest, inner)); err == nil {
		t.Fatal("MMSServiceTag(缺服务体) 应报错")
	}
}

func TestConfirmedInvokeIDTruncated(t *testing.T) {
	// confirmed-request 的内容以坏字节开头：取 invokeID 时 parseElement 报错。
	outer := appendTLV(nil, tagConfirmedRequest, []byte{0xFF})
	if _, _, err := ConfirmedInvokeID(outer); err == nil {
		t.Fatal("ConfirmedInvokeID(内容截断) 应报错")
	}
}

func TestConfirmedInvokeIDOuterTruncated(t *testing.T) {
	// 整个 PDU 外层就不是合法 TLV：ConfirmedInvokeID 第一步解析就失败。
	if _, _, err := ConfirmedInvokeID([]byte{0xFF}); err == nil {
		t.Fatal("ConfirmedInvokeID(外层截断) 应报错")
	}
}
