package iec61850

// 本文件（第四批）补最后一类：把帧拼到「某个分支恰好被走到」的临界点，
// 覆盖前三批没触及的可达分支——表示层的 CPA/结果拒绝、会话层的扩展用户
// 数据与长 LI、Initiate 响应的畸形字段、以及 ToValue 的剩余形态。
//
// 到这里每一层的「正路」和主要「断路」都已钉过，这一批是把覆盖率往 100%
// 推的最后一段；剩下的未覆盖块多为「公开 API 传入非法参数才会触发」的
// 错误传播，属可接受残留，如实记录、不强行构造。

import (
	"bytes"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// 表示层：CPA 的结果拒绝、上下文列表畸形、user-data 截断、firstTag 空
// ---------------------------------------------------------------------------

func TestExtraFirstTagEmpty(t *testing.T) {
	if got := firstTag(nil); got != 0 {
		t.Errorf("firstTag(nil) = 0x%02X, want 0", got)
	}
	if got := firstTag([]byte{0xA1, 0x00}); got != 0xA1 {
		t.Errorf("firstTag = 0x%02X", got)
	}
}

func TestExtraParseConnectPresentationNormalModeError(t *testing.T) {
	// normal-mode-parameters(0xA2) 里塞一个 0x61 user-data 但内容截断 → 报错。
	// 0x61 的内容必须能解析成 PDV 列表（SEQUENCE）。
	badUD := appendTLV(nil, 0x61, []byte{0x30, 0x05, 0x02}) // SEQUENCE 声明长、内容短
	normalMode := appendTLV(nil, 0xA2, badUD)
	cp := appendTLV(nil, tagSequence|0x01, normalMode)
	if _, err := ParsePresentation(cp); err == nil {
		t.Error("truncated user-data in normal-mode-parameters should fail")
	}
	// 非 0xA2 的元素被跳过：CP 里一个无关上下文标签。
	other := appendTLV(nil, tagSequence|0x01, appendTLV(nil, contextTag(5, true), nil))
	d, err := ParsePresentation(other)
	if err != nil || d.Kind != "cp" {
		t.Errorf("CP with an unrelated element: kind=%q err=%v", d.Kind, err)
	}
}

func TestExtraParseContextListShapes(t *testing.T) {
	// 上下文列表里混入非 SEQUENCE 元素与无内容的 INTEGER：都被安全跳过。
	nonSeq := appendTLV(nil, tagInt, []byte{1}) // 不是 SEQUENCE
	emptyInt := appendTLV(nil, tagInt, nil)     // INTEGER 无内容
	acseCtx := appendTLV(nil, tagSequence, appendTLV(nil, tagInt, []byte{ACSEContextID}))
	var listContent []byte
	listContent = append(listContent, nonSeq...)
	listContent = append(listContent, emptyInt...)
	listContent = append(listContent, acseCtx...)
	list := appendTLV(nil, 0xA4, listContent)
	nm := appendTLV(nil, 0xA2, list)
	cp := appendTLV(nil, tagSequence|0x01, nm)
	d, err := ParsePresentation(cp)
	if err != nil {
		t.Fatalf("ParsePresentation: %v", err)
	}
	if !d.HasACSE {
		t.Error("ACSE context should be recorded")
	}
}

func TestExtraFirstResultRejectedPaths(t *testing.T) {
	// 构造一个 CPA：结果列表第一项是拒绝（80 01 02）。
	rejectedInner := appendTLV(nil, 0x80, []byte{0x02})
	rejectedInner = append(rejectedInner, appendTLV(nil, 0x81, []byte{0x51, 0x01})...)
	rejected := appendTLV(nil, tagSequence, rejectedInner)
	resultList := appendTLV(nil, 0xA5, rejected)
	nm := appendTLV(nil, 0xA2, resultList)
	cpa := appendTLV(nil, tagSequence|0x01, nm)
	d, err := ParsePresentation(cpa)
	if err != nil {
		t.Fatalf("ParsePresentation CPA: %v", err)
	}
	if d.Kind != "cpa" || d.Reason != 1 {
		t.Errorf("rejected CPA: kind=%q reason=%d", d.Kind, d.Reason)
	}
	// 太短的结果列表：firstResultRejected 返回 false，Kind 仍是 cpa。
	short := appendTLV(nil, tagSequence, []byte{0x80})
	nmShort := appendTLV(nil, 0xA2, appendTLV(nil, 0xA5, short))
	cpaShort := appendTLV(nil, tagSequence|0x01, nmShort)
	d2, err := ParsePresentation(cpaShort)
	if err != nil || d2.Kind != "cpa" || d2.Reason != 0 {
		t.Errorf("short result list: kind=%q reason=%d err=%v", d2.Kind, d2.Reason, err)
	}
}

func TestExtraParsePresentationAbortErrors(t *testing.T) {
	// parsePresentationAbort：内容里一个截断的元素。
	bad := appendTLV(nil, contextTag(0, true), []byte{0x04, 0x05})
	if _, err := ParsePresentation(bad); err == nil {
		t.Error("truncated abort body should fail")
	}
	// 顶层不是 0x61 的 fully-encoded-data：在 user-data 分支里测。
	// 0x61 的内容不是 SEQUENCE。
	if _, err := ParsePresentation(appendTLV(nil, 0x61, []byte{0x02, 0x01, 0x01})); err == nil {
		t.Error("user-data with non-SEQUENCE PDV should fail")
	}
}

// ---------------------------------------------------------------------------
// 会话层：扩展用户数据（>254 字节）、长 LI、空输入
// ---------------------------------------------------------------------------

func TestExtraUserDataIDLenThreshold(t *testing.T) {
	// payload == liShortMax：短形式开销 1(标识)+1(LI)+payload。
	if got := userDataIDLen(liShortMax); got != 1+1+liShortMax {
		t.Errorf("userDataIDLen(%d) = %d", liShortMax, got)
	}
	// payload == liShortMax+1：扩展形式 1+liSize+payload。
	if got := userDataIDLen(liShortMax + 1); got != 1+liSize(liShortMax+1)+liShortMax+1 {
		t.Errorf("userDataIDLen(%d) = %d", liShortMax+1, got)
	}
}

func TestExtraEncodeUserDataExtended(t *testing.T) {
	// 恰好 liShortMax：0xC1；再多一字节：0xC2。
	if got := userDataID(make([]byte, liShortMax)); got != pgiUserData {
		t.Errorf("userDataID at threshold = 0x%02X", got)
	}
	if got := userDataID(make([]byte, liShortMax+1)); got != piExtendedUserData {
		t.Errorf("userDataID over threshold = 0x%02X", got)
	}
}

func TestExtraSessionExtendedUserDataRoundTrip(t *testing.T) {
	// CN 携带超过 254 字节的用户数据：解析回来仍完整。
	big := make([]byte, liShortMax+50)
	for i := range big {
		big[i] = byte(i)
	}
	cn, err := BuildSessionConnect(SessionParams{}, big)
	if err != nil {
		t.Fatalf("BuildSessionConnect: %v", err)
	}
	spdu, err := ParseSPDU(cn)
	if err != nil {
		t.Fatalf("ParseSPDU: %v", err)
	}
	if !equalBytes(spdu.Payload, big) {
		t.Errorf("extended user-data round-trip mismatch: got %d bytes", len(spdu.Payload))
	}
}

func TestExtraParseLIEdges(t *testing.T) {
	// parseLI：空输入。
	if _, _, err := parseLI(nil); err == nil {
		t.Error("empty LI should fail")
	}
	// parseLI：长形式但不足 3 字节。
	if _, _, err := parseLI([]byte{0xFF, 0x01}); err == nil {
		t.Error("truncated long-form LI should fail")
	}
	// parseLI：合法长形式（0xFF + 两字节）。
	n, hdr, err := parseLI([]byte{0xFF, 0x01, 0x00})
	if err != nil || n != 0x100 || hdr != 3 {
		t.Errorf("long-form LI = %d/%d/%v", n, hdr, err)
	}
}

func TestExtraSessionBuildBodyOverflow(t *testing.T) {
	// 选择子超过 16 字节：BuildSessionConnect 报 body 错误（Accept 不校验长度，
	// 只把 nil 回退默认，故这里只断言 Connect）。
	big := make([]byte, 17)
	if _, err := BuildSessionConnect(SessionParams{CalledSSSel: big}, nil); err == nil {
		t.Error("over-long selector in Connect should fail")
	}
	if _, err := BuildSessionDisconnect(make([]byte, liLongMax)); err == nil {
		t.Error("oversized disconnect payload should fail")
	}
	if _, err := BuildSessionAbort(make([]byte, liLongMax)); err == nil {
		t.Error("oversized abort payload should fail")
	}
}

func TestExtraBuildSessionFinishErrors(t *testing.T) {
	if _, err := BuildSessionFinish(make([]byte, liLongMax)); err == nil {
		t.Error("oversized finish payload should fail")
	}
	// 正常 finish：ParseRelease 认作 finish。
	fn, err := BuildSessionFinish([]byte{0x01})
	if err != nil {
		t.Fatal(err)
	}
	if got := ParseRelease(fn); got != "finish" {
		t.Errorf("ParseRelease(FN) = %q", got)
	}
}

// ---------------------------------------------------------------------------
// Initiate 响应：畸形/截断字段、非上下文元素、非法整数
// ---------------------------------------------------------------------------

func TestExtraInitiateResponseEdges(t *testing.T) {
	// 非上下文类元素被跳过。
	body := appendTLV(nil, tagInt, []byte{1})
	body = append(body, appendTLV(nil, contextTag(0, false), encodeUnsigned(65000))...)
	resp, err := ParseInitiateResponse(appendTLV(nil, ServiceTagInitiateResponse, body))
	if err != nil {
		t.Fatalf("ParseInitiateResponse: %v", err)
	}
	if resp.MaxPDUSize != 65000 {
		t.Errorf("MaxPDUSize = %d", resp.MaxPDUSize)
	}
	// MaxPDUSize 解码为 0（前导零）→ 回退默认。
	zero := appendTLV(nil, ServiceTagInitiateResponse, appendTLV(nil, contextTag(0, false), encodeUnsigned(0)))
	resp2, err := ParseInitiateResponse(zero)
	if err != nil {
		t.Fatal(err)
	}
	if resp2.MaxPDUSize != DefaultMaxPDUSize {
		t.Errorf("zero MaxPDUSize should fall back, got %d", resp2.MaxPDUSize)
	}
	// 字段整数解不开（前导 0xFF）。
	bad := appendTLV(nil, ServiceTagInitiateResponse, appendTLV(nil, contextTag(0, false), []byte{0xFF}))
	if _, err := ParseInitiateResponse(bad); err == nil {
		t.Error("bad unsigned in initiate should fail")
	}
	// 截断元素。
	trunc := appendTLV(nil, ServiceTagInitiateResponse, []byte{0x80, 0x05, 0x01})
	if _, err := ParseInitiateResponse(trunc); err == nil {
		t.Error("truncated initiate field should fail")
	}
	// 外层标签错误。
	if _, err := ParseInitiateResponse(ConfirmedRequest(1, nil)); err == nil {
		t.Error("wrong outer tag should fail")
	}
}

func TestExtraInitiateResponseDetailEdges(t *testing.T) {
	// detail[4] 里混入非上下文元素与一个畸形 version（前导 0xFF 被忽略）。
	detail := appendTLV(nil, tagInt, []byte{1}) // 非上下文，跳过
	detail = append(detail, appendTLV(nil, contextTag(0, false), []byte{0xFF})...)
	inner := appendTLV(nil, contextTag(4, true), detail)
	frame := appendTLV(nil, ServiceTagInitiateResponse, inner)
	resp, err := ParseInitiateResponse(frame)
	if err != nil {
		t.Fatalf("ParseInitiateResponse: %v", err)
	}
	// version 解不开时保持默认 MMSVersion。
	if resp.Version != MMSVersion {
		t.Errorf("version = %d, want default %d", resp.Version, MMSVersion)
	}
}

// ---------------------------------------------------------------------------
// ToValue / UTC：剩余形态
// ---------------------------------------------------------------------------

func TestExtraToValueShapes(t *testing.T) {
	// 标量形态用等值比较。
	scalar := []struct {
		d    Data
		want any
	}{
		{Data{Tag: tagDataBoolean, Bool: true}, true},
		{Data{Tag: tagDataInteger, Int: -7}, int64(-7)},
		{Data{Tag: tagDataFloat, FloatWidth: 32, Float: 3.5}, 3.5},
		{Data{Tag: tagDataVisibleString, Text: "hi"}, "hi"},
		{Data{Tag: tagDataBitString, Bytes: []byte{0x0F}, Padding: 4}, int64(0)},
	}
	for _, c := range scalar {
		got, err := c.d.ToValue()
		if err != nil {
			t.Errorf("ToValue(%s) err = %v", c.d.KindName(), err)
			continue
		}
		if got != c.want {
			t.Errorf("ToValue(%s) = %v, want %v", c.d.KindName(), got, c.want)
		}
	}
	// octet-string 返回 []byte，单独比较。
	if got, err := (Data{Tag: tagDataOctetString, Bytes: []byte{1, 2}}).ToValue(); err != nil || !bytes.Equal(got.([]byte), []byte{1, 2}) {
		t.Errorf("ToValue(octet-string) = %v, %v", got, err)
	}
	// 未知标签 → 报错。
	if _, err := (Data{Tag: 0xEE}).ToValue(); err == nil || !strings.Contains(err.Error(), "unsupported mms data type") {
		t.Errorf("unknown tag ToValue: %v", err)
	}
}

func TestExtraUTCTimeValueShort(t *testing.T) {
	if got := utcTimeValue([]byte{1, 2, 3}); got != 0 {
		t.Errorf("short utc time = %d, want 0", got)
	}
	// 完整 8 字节：4 秒 + 3 分数 + 1 品质。
	full := []byte{0x00, 0x00, 0x00, 0x0A, 0x00, 0x00, 0x00, 0x00}
	if got := utcTimeValue(full); got != 10*1000 {
		t.Errorf("utc time = %d, want %d", got, 10*1000)
	}
}

// ---------------------------------------------------------------------------
// ParseAccessResult：失败项无错误码
// ---------------------------------------------------------------------------

func TestExtraParseAccessResultNoCode(t *testing.T) {
	// 0x80 后没有内容（长度 0）：报「without a code」。
	empty := appendTLV(nil, 0x80, nil)
	if _, _, err := parseAccessResult(empty); err == nil || !strings.Contains(err.Error(), "without a code") {
		t.Errorf("empty failure code: %v", err)
	}
}

// ---------------------------------------------------------------------------
// DecodeObjectName：domain 形态缺 item
// ---------------------------------------------------------------------------

func TestExtraDecodeObjectNameDomainMissingItem(t *testing.T) {
	// domain 形态：可见串后没有第二个 item。
	inner := appendTLV(nil, tagVisibleChars, []byte("LD"))
	bad := appendTLV(nil, contextTag(1, true), inner)
	if _, err := DecodeObjectName(bad); err == nil {
		t.Error("domain name with a single component should fail")
	}
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
