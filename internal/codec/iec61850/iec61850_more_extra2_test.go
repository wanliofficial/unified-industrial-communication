package iec61850

import (
	"errors"
	"strings"
	"testing"
)

// 本文件续 iec61850_more_extra_test.go：把两层「拼/拆」里剩下还能走到的防御分支补齐。
//
// 重点是一类容易被忽略的分支：splitConfirmed 解 invokeID 时的各类失败（外层截断、
// invokeID 编码非法、缺服务体）、EncodeTypeSpec 遇到无法编码的子类型、以及会话/表示/
// 关联三层在「对端发了畸形载荷」时的就地报错。这些路径平时不触发，但一旦装置在握手或
// 读响应里塞了坏字节，决定了失败点是否落在真正的源头。
//
// 与上一个文件一样：全部手工拼畸形帧，断言「返回非 nil 错误」而非具体文案。

// ---------------------------------------------------------------------------
// mms.go：ObjectName / splitConfirmed / EncodeTypeSpec / Reject 的剩余分支
// ---------------------------------------------------------------------------

func TestDecodeObjectNameDomainInnerError(t *testing.T) {
	// domain-specific 名的可见字符串列表里有坏字节。
	if _, err := DecodeObjectName([]byte{0xA1, 0x01, 0xFF}); err == nil {
		t.Fatal("DecodeObjectName(域内列表截断) 应报错")
	}
}

func TestParseReadRequestSplitError(t *testing.T) {
	// 整个 confirmed-request 外层就解不开。
	if _, _, err := ParseReadRequest([]byte{0xFF}); err == nil {
		t.Fatal("ParseReadRequest(外层截断) 应报错")
	}
}

func TestParseReadRequestSkipsNonContext(t *testing.T) {
	// read 服务体里是通用标签（非上下文）：被跳过。
	body := appendTLV(nil, ServiceTagRead, appendTLV(nil, tagInt, []byte{0x01}))
	if _, req, err := ParseReadRequest(rawConfirmed(tagConfirmedRequest, 1, body)); err != nil {
		t.Fatalf("ParseReadRequest(跳过通用标签) 不应报错: %v", err)
	} else if len(req.Names) != 0 {
		t.Fatalf("通用标签不应被当成变量, 得到 %+v", req)
	}
}

func TestParseReadResponseSplitError(t *testing.T) {
	if _, err := ParseReadResponse([]byte{0xFF}); err == nil {
		t.Fatal("ParseReadResponse(外层截断) 应报错")
	}
}

func TestParseAccessResultLeadingByteNoLength(t *testing.T) {
	// 失败项以 0x80 开头但后面没有长度字节：parseAccessResult 解析失败项 TLV 时报错。
	body := appendTLV(nil, ServiceTagRead, ctx(1, true, []byte{0x80}))
	if _, err := ParseReadResponse(rawConfirmed(tagConfirmedResponse, 1, body)); err == nil {
		t.Fatal("ParseReadResponse(失败项 TLV 截断) 应报错")
	}
}

func TestParseWriteRequestSplitError(t *testing.T) {
	if _, _, err := ParseWriteRequest([]byte{0xFF}); err == nil {
		t.Fatal("ParseWriteRequest(外层截断) 应报错")
	}
}

func TestParseWriteResponseSkipsNonContext(t *testing.T) {
	// write 服务体里是通用标签：被跳过。
	body := appendTLV(nil, ServiceTagWrite, appendTLV(nil, tagInt, []byte{0x01}))
	if _, err := ParseWriteResponse(rawConfirmed(tagConfirmedResponse, 1, body)); err != nil {
		t.Fatalf("ParseWriteResponse(跳过通用标签) 不应报错: %v", err)
	}
}

func TestParseGetNameListRequestSplitError(t *testing.T) {
	if _, _, err := ParseGetNameListRequest([]byte{0xFF}); err == nil {
		t.Fatal("ParseGetNameListRequest(外层截断) 应报错")
	}
}

func TestParseGetNameListResponseSplitError(t *testing.T) {
	if _, err := ParseGetNameListResponse([]byte{0xFF}); err == nil {
		t.Fatal("ParseGetNameListResponse(外层截断) 应报错")
	}
}

func TestParseVarAccessAttrsResponseSplitError(t *testing.T) {
	if _, err := ParseVarAccessAttrsResponse([]byte{0xFF}); err == nil {
		t.Fatal("ParseVarAccessAttrsResponse(外层截断) 应报错")
	}
}

func TestBuildVarAccessAttrsUnsupportedType(t *testing.T) {
	// named 是抽象类型名，EncodeTypeSpec 拒绝：构建属性响应应原样返回错误。
	if _, err := BuildVarAccessAttrsResponse(true, TypeSpec{Kind: "named"}); err == nil {
		t.Fatal("BuildVarAccessAttrsResponse(named) 应报错")
	}
}

func TestEncodeTypeSpecArrayBadElem(t *testing.T) {
	// array 的元素类型无法编码（named）：递归 EncodeTypeSpec 应报错。
	ts := TypeSpec{Kind: "array", Elem: &TypeSpec{Kind: "named"}}
	if _, err := EncodeTypeSpec(ts); err == nil {
		t.Fatal("EncodeTypeSpec(array 元素为 named) 应报错")
	}
}

func TestEncodeTypeSpecStructureBadComponent(t *testing.T) {
	// structure 的组件无法编码（named）：应报错。
	ts := TypeSpec{Kind: "structure", Components: []TypeSpec{{Kind: "named"}}}
	if _, err := EncodeTypeSpec(ts); err == nil {
		t.Fatal("EncodeTypeSpec(structure 组件为 named) 应报错")
	}
}

func TestParseRejectLoopError(t *testing.T) {
	// reject 服务体第一层就是坏字节。
	if _, err := ParseReject(appendTLV(nil, ServiceTagReject, []byte{0xFF})); err == nil {
		t.Fatal("ParseReject(服务体截断) 应报错")
	}
}

func TestParseRejectRejectedPDUMalformed(t *testing.T) {
	// rejectedPDU [1] 的内容是坏字节：内层解析中止，回退取 f.data[0] 当类型。
	body := appendTLV(nil, ServiceTagReject, ctx(1, true, []byte{0xFF}))
	r, err := ParseReject(body)
	if err != nil {
		t.Fatalf("ParseReject(rejectedPDU 畸形) 不应报错: %v", err)
	}
	if r.Type != 0xFF {
		t.Fatalf("rejectedPDU 畸形时应回退取首字节, 得到 type=0x%02X", r.Type)
	}
}

func TestParseRejectRejectedPDUPeel(t *testing.T) {
	// rejectedPDU [1] 的内容是一个多字节 TLV：逐层剥离（inner = g.data），
	// 最终取不到单字节类型时回退到 f.data[0]。
	inner := appendTLV(nil, tagOctetString, []byte{0xAA, 0xBB})
	body := appendTLV(nil, ServiceTagReject, ctx(1, true, inner))
	r, err := ParseReject(body)
	if err != nil {
		t.Fatalf("ParseReject(rejectedPDU 剥离) 不应报错: %v", err)
	}
	if r.Type != tagOctetString {
		t.Fatalf("剥离多字节 TLV 后应回退取首字节, 得到 type=0x%02X", r.Type)
	}
}

func TestSplitConfirmedInvokeIDRangeError(t *testing.T) {
	// invokeID 的 INTEGER 带前导 0xFF（负数字编码）：decodeUnsigned 应报错。
	// 后面跟一个合法的 read 服务，确保「跳过 invokeID 校验」的变异体不会落到
	// 下游「缺服务体」守卫而仍然报错——这条用例只允许因 invokeID 非法而失败。
	inner := appendTLV(nil, tagInt, []byte{0xFF})
	inner = append(inner, appendTLV(nil, ServiceTagRead, nil)...)
	if _, _, err := ParseReadRequest(appendTLV(nil, tagConfirmedRequest, inner)); err == nil {
		t.Fatal("ParseReadRequest(invokeID 前导 0xFF) 应报错")
	}
}

func TestSplitConfirmedNoService(t *testing.T) {
	// confirmed-request 里只有 invokeID、没有服务体：parseElement 应报 ErrTruncated，
	// 而不是「服务标签不对」那类下游错误——用 errors.Is 锁死来源，避免被后面
	// 的服务类型校验掩盖。
	if _, _, err := ParseReadRequest(ConfirmedRequest(1, nil)); !errors.Is(err, ErrTruncated) {
		t.Fatalf("ParseReadRequest(缺服务体) 应报 ErrTruncated, 得到 %v", err)
	}
}

func TestConfirmedInvokeIDResponseParseError(t *testing.T) {
	// confirmed-response 的内容以坏字节开头：取 invokeID 时 parseElement 报错。
	// 用 errors.Is 锁死 ErrTruncated，区分别处「缺 invokeID」那类下游错误。
	outer := appendTLV(nil, tagConfirmedResponse, []byte{0xFF})
	if _, _, err := ConfirmedInvokeID(outer); !errors.Is(err, ErrTruncated) {
		t.Fatalf("ConfirmedInvokeID(response 内容截断) 应报 ErrTruncated, 得到 %v", err)
	}
}

func TestConfirmedInvokeIDResponseRangeError(t *testing.T) {
	// confirmed-response 的 invokeID 带前导 0xFF：decodeUnsigned 报错。
	inner := appendTLV(nil, tagInt, []byte{0xFF})
	if _, _, err := ConfirmedInvokeID(appendTLV(nil, tagConfirmedResponse, inner)); err == nil {
		t.Fatal("ConfirmedInvokeID(response invokeID 前导 0xFF) 应报错")
	}
}

func TestConfirmedInvokeIDErrorParseError(t *testing.T) {
	// confirmed-error 的内容以坏字节开头：取 invokeID 时 parseElement 报错。
	outer := appendTLV(nil, ServiceTagConfirmedError, []byte{0xFF})
	if _, _, err := ConfirmedInvokeID(outer); err == nil {
		t.Fatal("ConfirmedInvokeID(error 内容截断) 应报错")
	}
}

// ---------------------------------------------------------------------------
// presentation.go：CP/CPA/AB/FED 的畸形输入
// ---------------------------------------------------------------------------

func TestParsePresentationConnectParseError(t *testing.T) {
	// CP(0x31) 的内容是坏字节。
	if _, err := ParsePresentation(appendTLV(nil, tagSequence|0x01, []byte{0xFF})); err == nil {
		t.Fatal("ParsePresentation(CP 内容截断) 应报错")
	}
}

func TestParseNormalModeParamsParseError(t *testing.T) {
	// normal-mode-parameters(0xA2) 的内容是坏字节。
	b := appendTLV(nil, tagSequence|0x01, ctx(2, true, []byte{0xFF}))
	if _, err := ParsePresentation(b); err == nil {
		t.Fatal("ParsePresentation(normal-mode-params 截断) 应报错")
	}
}

func TestParseContextListParseError(t *testing.T) {
	// presentation-context-definition-list(0xA4) 的内容是坏字节。parseContextList
	// 对坏内容只中止自身（return），不把整条 CP 判失败——上下文列表坏了不代表
	// 用户数据坏，硬失败会掩盖更有用的下层错误。这里断言「不报错且没识别出上下文」。
	inner := ctx(2, true, appendTLV(nil, 0xA4, []byte{0xFF}))
	out, err := ParsePresentation(appendTLV(nil, tagSequence|0x01, inner))
	if err != nil {
		t.Fatalf("context-list 截断应被静默忽略: %v", err)
	}
	if out.HasACSE || out.HasMMS {
		t.Fatalf("坏上下文列表不应识别出任何上下文, 得到 %+v", out)
	}
}

func TestParseContextListInnerError(t *testing.T) {
	// 一个 SEQUENCE(0x30) 上下文项的内容是坏字节：同样只中止解析，不报错。
	badSeq := appendTLV(nil, tagSequence, []byte{0xFF})
	inner := ctx(2, true, appendTLV(nil, 0xA4, badSeq))
	if _, err := ParsePresentation(appendTLV(nil, tagSequence|0x01, inner)); err != nil {
		t.Fatalf("context 项内部截断应被静默忽略: %v", err)
	}
}

func TestParseFullyEncodedDataInnerError(t *testing.T) {
	// 0x61 用户数据的 SEQUENCE 内容里有坏字节。
	b := appendTLV(nil, 0x61, appendTLV(nil, tagSequence, []byte{0xFF}))
	if _, err := ParsePresentation(b); err == nil {
		t.Fatal("ParsePresentation(用户数据 list 截断) 应报错")
	}
}

func TestParsePresentationAbortParseError(t *testing.T) {
	// AB(0xA0) 里的 0x61 用户数据解不开。
	b := appendTLV(nil, contextTag(0, true), appendTLV(nil, 0x61, []byte{0xFF}))
	if _, err := ParsePresentation(b); err == nil {
		t.Fatal("ParsePresentation(AB 用户数据截断) 应报错")
	}
}

// ---------------------------------------------------------------------------
// session.go：长度上限与选择子缺省
// ---------------------------------------------------------------------------

func TestBuildSessionConnectBodyTooLong(t *testing.T) {
	// 用户数据超过 liLongMax：CN 应在算长度前就拒绝。
	if _, err := BuildSessionConnect(DefaultSessionParams(), make([]byte, 70000)); err == nil {
		t.Fatal("BuildSessionConnect(超长 body) 应报错")
	}
}

func TestBuildSessionAcceptCalledNil(t *testing.T) {
	// CalledSSSel 为 nil：应回退到默认选择子并正常产出 AC。
	if out, err := BuildSessionAccept(SessionParams{}, nil); err != nil || len(out) == 0 {
		t.Fatalf("BuildSessionAccept(缺省选择子) 应正常产出, err=%v len=%d", err, len(out))
	}
}

func TestBuildSessionAcceptBodyTooLong(t *testing.T) {
	if _, err := BuildSessionAccept(DefaultSessionParams(), make([]byte, 70000)); err == nil {
		t.Fatal("BuildSessionAccept(超长 body) 应报错")
	}
}

// ---------------------------------------------------------------------------
// association.go：整条封套链在畸形载荷下的就地报错
// ---------------------------------------------------------------------------

func TestUnwrapDataParseSPDUErr(t *testing.T) {
	if _, err := UnwrapData([]byte{0xFF}); err == nil {
		t.Fatal("UnwrapData(会话载荷截断) 应报错")
	}
}

func TestUnwrapDataPresentationErr(t *testing.T) {
	// DT 载荷的表示层部分解不开：应报 BER 截断，而不是落到「无用户数据」那类
	// 下游错误。UnwrapData 原样返回 ParsePresentation 的错误。
	if _, err := UnwrapData(BuildSessionData([]byte{0xFF})); !errors.Is(err, ErrTruncated) {
		t.Fatalf("UnwrapData(表示层截断) 应报 ErrTruncated, 得到 %v", err)
	}
}

func TestUnwrapDataAbort(t *testing.T) {
	// DT 载荷是一个表示层 AB：应被识别为「对端中止」而非用户数据。
	payload := appendTLV(nil, contextTag(0, true), []byte{0x05, 0x00})
	_, err := UnwrapData(BuildSessionData(payload))
	if err == nil || !strings.Contains(err.Error(), "aborted") {
		t.Fatalf("UnwrapData(表示层 AB) 应报对端中止, 得到 %v", err)
	}
}

func TestUnwrapDataNoUserData(t *testing.T) {
	// DT 载荷解析为表示层但没有用户数据（unknown 种类）。
	if _, err := UnwrapData(BuildSessionData([]byte{0x05, 0x00})); err == nil {
		t.Fatal("UnwrapData(无用户数据) 应报错")
	}
}

func TestParseReleaseParseSPDUErr(t *testing.T) {
	if ParseRelease([]byte{0xFF}) != "" {
		t.Fatal("ParseRelease(会话载荷截断) 应返回空串")
	}
}

func TestParseConnectResponsePresentationErr(t *testing.T) {
	// AC 的载荷是坏表示层报文：错误应来自表示层，带出 ErrTruncated。
	session, _ := BuildSessionAccept(DefaultSessionParams(), []byte{0xFF})
	if _, _, err := ParseConnectResponse(session); !errors.Is(err, ErrTruncated) {
		t.Fatalf("ParseConnectResponse(表示层截断) 应报 ErrTruncated, 得到 %v", err)
	}
}

func TestParseConnectResponseACSErr(t *testing.T) {
	// 表示层 CP 正常、但 ACSE 用户数据解不开：错误应来自 ACSE，带出 ErrTruncated。
	pres, _ := BuildPresentationConnect(DefaultPresentationParams(), []byte{0xFF})
	session, _ := BuildSessionAccept(DefaultSessionParams(), pres)
	if _, _, err := ParseConnectResponse(session); !errors.Is(err, ErrTruncated) {
		t.Fatalf("ParseConnectResponse(ACSE 截断) 应报 ErrTruncated, 得到 %v", err)
	}
}

func TestParseConnectResponseAAREjected(t *testing.T) {
	// 对端回了永久拒绝的 AARE：应把拒绝原因带出来（而不是笼统的「无用户信息」）。
	aare := BuildAARE(ACSEResultRejectedPermanent, 0, nil)
	pres, _ := BuildPresentationAccept(aare)
	session, _ := BuildSessionAccept(DefaultSessionParams(), pres)
	_, _, err := ParseConnectResponse(session)
	if err == nil {
		t.Fatal("ParseConnectResponse(AARE 被拒) 应报错")
	}
	if !strings.Contains(err.Error(), "rejection") {
		t.Fatalf("错误应说明是被拒而非其它原因, 得到 %v", err)
	}
}
