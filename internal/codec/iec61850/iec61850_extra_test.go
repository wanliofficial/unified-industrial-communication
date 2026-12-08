package iec61850

// 本文件补齐既有测试没覆盖到的路径：各层的错误/拒绝分支、0% 的独立函数
// （IsValidFC / BuildAbortPDU / BuildSessionDisconnect / BuildConclude /
// ParseVarAccessAttrs / BuildVarAccessAttrs / BuildPresentationAbort 等）、
// BER 的长度形式与编解码边界、COTP 断开与确认、会话层参数解析、ACSE 各诊断
// 码、以及 coerceValue/checkRange 的完整数值范围表。
//
// 既有测试钉的是「正确帧长什么样」，这份钉的是「坏东西必须被挡在哪个门口、
// 这条错误信息必须说清是哪一层」。两者都不能少——只有正向用例时，把某个
// 校验删掉测试照样绿；只有拒绝用例时，又没人证明合法帧真的能过。

import (
	"bytes"
	"math"
	"strings"
	"testing"
)

// iecExtraAccept 把一段表示层载荷包成会话 AC（内置从站侧的接受帧）。
func iecExtraAccept(t *testing.T, presPayload []byte) []byte {
	t.Helper()
	ac, err := BuildSessionAccept(DefaultSessionParams(), presPayload)
	if err != nil {
		t.Fatalf("BuildSessionAccept: %v", err)
	}
	return ac
}

// ---------------------------------------------------------------------------
// 地址：IsValidFC / ParseObjectRef 的默认 FC 分支 / DataSetName / SplitMMSName
// ---------------------------------------------------------------------------

func TestExtraIsValidFC(t *testing.T) {
	for _, s := range []string{"ST", "MX", "CO", "SP", "SV", "CF", "DC", "SG", "SE"} {
		if !IsValidFC(s) {
			t.Errorf("IsValidFC(%q) = false, want true", s)
		}
	}
	// 小写与空白会被规整；未知两位串返回 false。
	if !IsValidFC("  st ") {
		t.Error("IsValidFC should trim+upper before checking")
	}
	if IsValidFC("XX") || IsValidFC("") || IsValidFC("QQ") {
		t.Errorf("IsValidFC(unknown/empty) = true, want false")
	}
}

func TestExtraParseObjectRefDefaultFCBranches(t *testing.T) {
	// 引用里省略 FC、但带默认 FC 时补齐；缺数据对象（只有 LN.DO）仍要拒绝。
	if _, err := ParseObjectRef("simpleIO/GGIO1.Ind1.stVal", "MX"); err != nil {
		t.Fatalf("default FC should fill in: %v", err)
	}
	// 只有 LD/LN.DO（两段）、给了默认 FC：走到「缺数据对象」拒绝。
	_, err := ParseObjectRef("simpleIO/GGIO1.Ind1", "ST")
	if err == nil || !strings.Contains(err.Error(), "no data object") {
		t.Fatalf("LD/LN.DO with default FC should demand FC.DO, got %v", err)
	}
	// 默认 FC 本身不是合法功能约束。
	_, err = ParseObjectRef("simpleIO/GGIO1.Ind1.stVal", "ZZ")
	if err == nil || !strings.Contains(err.Error(), "not a functional constraint") {
		t.Fatalf("bad defaultFC should be rejected, got %v", err)
	}
	// FC 之后的数据对象/属性里有非法标识符。
	_, err = ParseObjectRef("simpleIO/GGIO1.ST.In-1.stVal", "")
	if err == nil || !strings.Contains(err.Error(), "only letters") {
		t.Fatalf("hyphen in a data object should be rejected, got %v", err)
	}
}

func TestExtraDataSetNameErrors(t *testing.T) {
	for _, bad := range []struct{ ld, ln, ds string }{
		{"", "LLN0", "DS"},
		{"LD", "", "DS"},
		{"LD", "LLN0", ""},
		{"LD", "1LN", "DS"},
	} {
		if _, err := DataSetName(bad.ld, bad.ln, bad.ds); err == nil {
			t.Errorf("DataSetName(%q,%q,%q) should fail", bad.ld, bad.ln, bad.ds)
		}
	}
}

func TestExtraSplitMMSName(t *testing.T) {
	ln, fc, path := SplitMMSName("GGIO1$ST$Ind1$stVal")
	if ln != "GGIO1" || fc != "ST" || path != "Ind1.stVal" {
		t.Errorf("SplitMMSName = %q/%q/%q", ln, fc, path)
	}
	if ln, fc, _ := SplitMMSName("LLN0"); ln != "LLN0" || fc != "" {
		t.Errorf("SplitMMSName(LLN0) = %q/%q, want LLN0/empty", ln, fc)
	}
}

// ---------------------------------------------------------------------------
// BER：长度形式、整数/无符号/位串/浮点边界、contextTag/isContext/expectContext
// ---------------------------------------------------------------------------

func TestExtraLengthSize(t *testing.T) {
	cases := []struct {
		n, want int
	}{
		{0, 1}, {127, 1}, {128, 2}, {255, 2}, {256, 3}, {65535, 3}, {65536, 4},
	}
	for _, c := range cases {
		if got := lengthSize(c.n); got != c.want {
			t.Errorf("lengthSize(%d) = %d, want %d", c.n, got, c.want)
		}
	}
}

func TestExtraTlvSize(t *testing.T) {
	// 1 字节标签 + 长度开销 + 内容。
	if got := tlvSize(10); got != 1+lengthSize(10)+10 {
		t.Errorf("tlvSize(10) = %d", got)
	}
	if got := tlvSize(200); got != 1+lengthSize(200)+200 {
		t.Errorf("tlvSize(200) = %d", got)
	}
}

func TestExtraEncodeDecodeIntEdges(t *testing.T) {
	for _, v := range []int64{0, 1, -1, 127, -128, 128, math.MaxInt8, math.MinInt8, math.MaxInt32, math.MinInt32, math.MaxInt64, math.MinInt64} {
		enc := encodeInt(v)
		got, err := decodeInt(enc)
		if err != nil || got != v {
			t.Errorf("int round-trip %d: got %d, %v", v, got, err)
		}
	}
	if _, err := decodeInt(nil); err == nil {
		t.Error("empty integer should fail")
	}
	if _, err := decodeInt(make([]byte, 9)); err == nil {
		t.Error("9-octet integer should fail")
	}
	// 0x80 会被补成最短的 0x00 0x80，避免读成负数。
	if enc := encodeInt(128); !bytes.Equal(enc, []byte{0x00, 0x80}) {
		t.Errorf("encodeInt(128) = % x, want 00 80", enc)
	}
}

func TestExtraDecodeUnsignedLeadingFF(t *testing.T) {
	if _, err := decodeUnsigned([]byte{0xFF}); err == nil {
		t.Error("single 0xFF should be rejected as a negative encoding")
	}
	if _, err := decodeUnsigned([]byte{0xFF, 0x00}); err == nil {
		t.Error("leading 0xFF should be rejected")
	}
	// 前导 0x00（最高位为 1 的无符号数补零）应当接受。
	if v, err := decodeUnsigned([]byte{0x00, 0x80}); err != nil || v != 0x80 {
		t.Errorf("decodeUnsigned(00 80) = %d, %v", v, err)
	}
	if _, err := decodeUnsigned(nil); err == nil {
		t.Error("empty unsigned should fail")
	}
}

func TestExtraBitStringErrors(t *testing.T) {
	if _, _, err := decodeBitString(nil); err == nil {
		t.Error("empty bit string should fail")
	}
	if _, _, err := decodeBitString([]byte{0x08}); err == nil {
		t.Error("padding > 7 should fail")
	}
	if _, _, err := decodeBitString([]byte{0x03}); err == nil {
		t.Error("empty bit string declaring padding should fail")
	}
	pad, bits, err := decodeBitString([]byte{0x02, 0xAB, 0xCD})
	if err != nil || pad != 2 || !bytes.Equal(bits, []byte{0xAB, 0xCD}) {
		t.Errorf("decodeBitString = pad %d bits % x, %v", pad, bits, err)
	}
}

func TestExtraFloatErrorsAndWidths(t *testing.T) {
	if _, err := encodeFloat(1.5, 16); err == nil {
		t.Error("unsupported float width should fail")
	}
	if _, _, err := decodeFloat(nil); err == nil {
		t.Error("empty float should fail")
	}
	if _, _, err := decodeFloat([]byte{8, 0x3F, 0x80}); err == nil {
		t.Error("float with a 3-octet body should fail")
	}
	// 32 位与 64 位都能往返。
	for _, w := range []int{32, 64} {
		enc, err := encodeFloat(1.5, w)
		if err != nil {
			t.Fatalf("encodeFloat width %d: %v", w, err)
		}
		f, fw, err := decodeFloat(enc)
		if err != nil || fw != w || f != 1.5 {
			t.Errorf("float width %d round-trip: f=%v fw=%d err=%v", w, f, fw, err)
		}
	}
}

func TestExtraContextTagAndIsContext(t *testing.T) {
	for num := byte(0); num <= 0x1F; num++ {
		prim := contextTag(num, false)
		cons := contextTag(num, true)
		if prim&tagClassContext != tagClassContext || prim&tagConstructed != 0 {
			t.Errorf("contextTag(%d,false) = 0x%02X not primitive context", num, prim)
		}
		if cons&tagConstructed == 0 {
			t.Errorf("contextTag(%d,true) = 0x%02X not constructed", num, cons)
		}
		n, c, ok := isContext(cons)
		if !ok || n != num || !c {
			t.Errorf("isContext(0x%02X) = %d/%v/%v", cons, n, c, ok)
		}
	}
	if _, _, ok := isContext(0x05); ok { // universal tag
		t.Error("universal tag should not be a context tag")
	}
}

func TestExtraExpectContext(t *testing.T) {
	ok, err := expectContext(element{tag: contextTag(2, true)}, 2, true)
	if err != nil || len(ok) != 0 {
		t.Errorf("expectContext match: % x, %v", ok, err)
	}
	if _, err := expectContext(element{tag: contextTag(3, true)}, 2, true); err == nil {
		t.Error("wrong context number should fail")
	}
	if _, err := expectContext(element{tag: contextTag(2, false)}, 2, true); err == nil {
		t.Error("primitive vs constructed mismatch should fail")
	}
	if _, err := expectContext(element{tag: 0x05}, 0, false); err == nil {
		t.Error("non-context tag should fail")
	}
}

// ---------------------------------------------------------------------------
// COTP：TPKT 长度、CR/CC 往返、断开请求、各种短/错帧
// ---------------------------------------------------------------------------

func TestExtraTPKTLength(t *testing.T) {
	head := []byte{0x03, 0x00, 0x00, 0x07, 0xAA}
	n, err := TPKTLength(head)
	if err != nil || n != 7 {
		t.Errorf("TPKTLength = %d, %v", n, err)
	}
	if n, err := TPKTLength([]byte{0x03, 0x00, 0x00}); err != nil || n != 0 {
		t.Errorf("short header should return (0,nil), got (%d,%v)", n, err)
	}
	if _, err := TPKTLength([]byte{0x04, 0x00, 0x00, 0x07}); err == nil {
		t.Error("bad TPKT version should fail")
	}
	if _, err := TPKTLength([]byte{0x03, 0x00, 0x00, 0x02}); err == nil {
		t.Error("length < 4 should fail")
	}
}

func TestExtraCOTPConnectRoundTrip(t *testing.T) {
	pdu := BuildCOTPConnect(DefaultCOTPOptions(), 0x1234)
	conf, srcRef, err := ParseCOTPConnectRequest(pdu)
	if err != nil {
		t.Fatalf("ParseCOTPConnectRequest: %v", err)
	}
	if srcRef != 0x1234 {
		t.Errorf("srcRef = 0x%04X, want 0x1234", srcRef)
	}
	if conf.TPDUSize != 8192 {
		t.Errorf("TPDUSize = %d, want 8192", conf.TPDUSize)
	}
	if !bytes.Equal(conf.SrcTSAP, DefaultTSAP[:]) {
		t.Errorf("SrcTSAP = % x", conf.SrcTSAP)
	}
}

func TestExtraCOTPConnectErrors(t *testing.T) {
	bad := BuildTPKT([]byte{0x02, COTPCC, 0x00, 0x00, 0x00, 0x00, 0x00})
	if _, _, err := ParseCOTPConnectRequest(bad); err == nil {
		t.Error("wrong TPDU type should fail")
	}
	short := BuildTPKT([]byte{0x03, COTPCR})
	if _, _, err := ParseCOTPConnectRequest(short); err == nil {
		t.Error("short CR should fail")
	}
}

func TestExtraCOTPConfirmRoundTripAndErrors(t *testing.T) {
	opts := COTPOptions{TPDUSize: 1024}
	pdu := BuildCOTPConfirm(opts, 0x1234, 0x5678)
	conf, err := ParseCOTPConfirm(pdu)
	if err != nil {
		t.Fatalf("ParseCOTPConfirm: %v", err)
	}
	if conf.TPDUSize != 1024 {
		t.Errorf("TPDUSize = %d, want 1024", conf.TPDUSize)
	}
	bad := BuildTPKT([]byte{0x02, COTPCR, 0x00, 0x00, 0x00, 0x00, 0x00})
	if _, err := ParseCOTPConfirm(bad); err == nil {
		t.Error("wrong CC type should fail")
	}
}

func TestExtraDisconnectAndData(t *testing.T) {
	drPayload, _ := ParseTPKT(BuildCOTPDisconnect(0x1122, 0x3344))
	if !IsCOTPDisconnect(drPayload) {
		t.Error("DR should be recognized as disconnect")
	}
	dtPayload, _ := ParseTPKT(BuildCOTPData([]byte{1, 2, 3}))
	if IsCOTPDisconnect(dtPayload) {
		t.Error("DT should not be a disconnect")
	}
	// DR 的形状：06 80 dst(33 44) src(11 22) 00。
	if drPayload[1] != COTPDR || !bytes.Equal(drPayload[2:6], []byte{0x33, 0x44, 0x11, 0x22}) {
		t.Errorf("DR payload = % x", drPayload)
	}
}

func TestExtraParseCOTPDataErrors(t *testing.T) {
	if _, _, err := ParseCOTPData(BuildTPKT([]byte{0x02, COTPDT})); err == nil {
		t.Error("short DT should fail")
	}
	if _, _, err := ParseCOTPData(BuildTPKT([]byte{0x02, 0xF0})); err == nil {
		t.Error("wrong DT type should fail")
	}
}

// ---------------------------------------------------------------------------
// 会话层：SessionName、SPDU 解析、参数、断开/中止、用户数据 LI
// ---------------------------------------------------------------------------

func TestExtraSessionName(t *testing.T) {
	cases := map[byte]string{
		spduAccept:       "AC",
		spduDataTransfer: "DT",
		spduFinish:       "FN",
		spduDisconnect:   "DN",
		spduAbort:        "AB",
		spduRefuse:       "RF",
		spduNotFinished:  "NF",
	}
	for id, want := range cases {
		if got := SessionName(id); !strings.Contains(got, want) {
			t.Errorf("SessionName(0x%02X) = %q, want %q", id, got, want)
		}
	}
	if got := SessionName(0x77); !strings.Contains(got, "0x77") {
		t.Errorf("SessionName(unknown) = %q", got)
	}
}

func TestExtraEncodeUserDataShortVsExtended(t *testing.T) {
	short := encodeUserData([]byte("abc"))
	if short[0] != pgiUserData {
		t.Errorf("short user data id = 0x%02X", short[0])
	}
	// 超过 liShortMax 改用扩展参数 0xC2。
	big := make([]byte, liShortMax+1)
	ext := encodeUserData(big)
	if ext[0] != piExtendedUserData {
		t.Errorf("extended user data id = 0x%02X", ext[0])
	}
	if userDataID(big) != piExtendedUserData || userDataID(nil) != pgiUserData {
		t.Error("userDataID threshold wrong")
	}
}

func TestExtraParseSPDUErrorsAndData(t *testing.T) {
	if _, err := ParseSPDU(nil); err == nil {
		t.Error("empty session message should fail")
	}
	// 正常的 DT：固定四字节头 + 载荷。
	dt := BuildSessionData([]byte{0xAA, 0xBB})
	got, err := ParseSPDU(dt)
	if err != nil || got.ID != spduDataTransfer || !bytes.Equal(got.Payload, []byte{0xAA, 0xBB}) {
		t.Errorf("ParseSPDU(DT) = %+v, %v", got, err)
	}
	// 参数区声明的字节数超出报文：容忍并交给参数解析（会在这里因截断报错）。
	if _, err := ParseSPDU([]byte{spduAbort, 0x03, 0x05}); err == nil {
		t.Error("truncated parameter should fail")
	}
}

func TestExtraParseSessionParams(t *testing.T) {
	// 正常 CN：包含调用侧与被调侧 SS-SEL 与用户数据。
	cn, err := BuildSessionConnect(DefaultSessionParams(), BuildInitiate(DefaultInitiateRequest()))
	if err != nil {
		t.Fatal(err)
	}
	spdu, err := ParseSPDU(cn)
	if err != nil {
		t.Fatalf("ParseSPDU(CN): %v", err)
	}
	if !bytes.Equal(spdu.CallingSSSel, []byte{0x00, 0x01}) || !bytes.Equal(spdu.CalledSSSel, []byte{0x00, 0x01}) {
		t.Errorf("SS-SELs = % x / % x", spdu.CallingSSSel, spdu.CalledSSSel)
	}
	if len(spdu.Payload) == 0 {
		t.Error("CN payload should be present")
	}
	// 原因码参数（RF/AB 才有）。
	rf, err := BuildSessionAbort(nil)
	if err != nil {
		t.Fatal(err)
	}
	spdu, err = ParseSPDU(rf)
	if err != nil || spdu.ID != spduAbort {
		t.Fatalf("ParseSPDU(AB) = %+v, %v", spdu, err)
	}
}

func TestExtraSessionBuildErrors(t *testing.T) {
	if _, err := BuildSessionConnect(SessionParams{CallingSSSel: make([]byte, 17)}, nil); err == nil {
		t.Error("over-long calling selector should fail")
	}
	// nil 选择子回退到默认：零值参数仍能造出可解析的 CN。
	cn, err := BuildSessionConnect(SessionParams{}, BuildInitiate(DefaultInitiateRequest()))
	if err != nil {
		t.Fatalf("BuildSessionConnect with nil selectors: %v", err)
	}
	if spdu, err := ParseSPDU(cn); err != nil || spdu.ID != spduConnect {
		t.Errorf("default-selector CN: id=0x%02X err=%v", spdu.ID, err)
	}
}

func TestExtraSessionDisconnectAndAbort(t *testing.T) {
	dn, err := BuildSessionDisconnect([]byte{0x01})
	if err != nil {
		t.Fatal(err)
	}
	if got := ParseRelease(dn); got != "disconnect" {
		t.Errorf("ParseRelease(DN) = %q", got)
	}
	ab, err := BuildSessionAbort([]byte{0x01})
	if err != nil {
		t.Fatal(err)
	}
	if got := ParseRelease(ab); got != "abort" {
		t.Errorf("ParseRelease(AB) = %q", got)
	}
	// 既不是释放也不是中止的普通数据：ParseRelease 返回空。
	if got := ParseRelease(BuildSessionData([]byte{1})); got != "" {
		t.Errorf("ParseRelease(DT) = %q, want empty", got)
	}
}

// ---------------------------------------------------------------------------
// 表示层：Abort、连接/接受/用户数据的种类判定、各错误分支
// ---------------------------------------------------------------------------

func TestExtraPresentationAbort(t *testing.T) {
	ab, err := BuildPresentationAbort(BuildABRT(false))
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParsePresentation(ab)
	if err != nil {
		t.Fatal(err)
	}
	if d.Kind != "ab" {
		t.Errorf("Kind = %q, want ab", d.Kind)
	}
}

func TestExtraPresentationKinds(t *testing.T) {
	// CP：只含 mode-selector 的 0x31 帧，没有 normal-mode-parameters。
	cp := appendTLV(nil, tagSequence|0x01, modeSelectorNormal)
	if d, err := ParsePresentation(cp); err != nil || d.Kind != "cp" || d.UserData != nil {
		t.Errorf("CP: kind=%q ud=% x err=%v", d.Kind, d.UserData, err)
	}
	// ARP：0xA1，内容首字节是 [1] 上下文标签 → reason 取编号 1。
	arp := appendTLV(nil, contextTag(1, true), []byte{0x81, 0x01, 0x01})
	if d, err := ParsePresentation(arp); err != nil || d.Kind != "arp" || d.Reason != 1 {
		t.Errorf("ARP: kind=%q reason=%d err=%v", d.Kind, d.Reason, err)
	}
	// 顶层用户数据：0x61。
	ud, err := BuildPresentationUserData(BuildInitiate(DefaultInitiateRequest()))
	if err != nil {
		t.Fatal(err)
	}
	if d, err := ParsePresentation(ud); err != nil || d.Kind != "user-data" || len(d.UserData) == 0 {
		t.Errorf("user-data: kind=%q err=%v", d.Kind, err)
	}
	// 未知标签。
	if d, err := ParsePresentation([]byte{0x05, 0x00}); err != nil || d.Kind != "unknown" {
		t.Errorf("unknown tag: kind=%q err=%v", d.Kind, err)
	}
}

func TestExtraPresentationConnectErrors(t *testing.T) {
	if _, err := BuildPresentationConnect(PresentationParams{CallingPSel: make([]byte, 17)}, nil); err == nil {
		t.Error("over-long calling selector should fail")
	}
	if _, err := BuildPresentationConnect(PresentationParams{CalledPSel: make([]byte, 17)}, nil); err == nil {
		t.Error("over-long called selector should fail")
	}
	// nil 选择子回退到默认。
	cp, err := BuildPresentationConnect(PresentationParams{}, []byte{0x01})
	if err != nil {
		t.Fatal(err)
	}
	if d, err := ParsePresentation(cp); err != nil || d.Kind != "cp" {
		t.Errorf("default-selector CP: kind=%q err=%v", d.Kind, err)
	}
}

func TestExtraFirstResultRejected(t *testing.T) {
	accept := []byte{tagSequence, 0x07, 0x80, 0x01, 0x00, 0x81, 0x02, berID[0], berID[1]}
	if firstResultRejected(accept) {
		t.Error("accepted result should not be rejected")
	}
	reject := []byte{tagSequence, 0x07, 0x80, 0x01, 0x02, 0x81, 0x02, berID[0], berID[1]}
	if !firstResultRejected(reject) {
		t.Error("rejected result should be flagged")
	}
	if firstResultRejected([]byte{tagSequence, 0x01, 0x80}) {
		t.Error("too-short result list should not be flagged")
	}
}

func TestExtraParseFullyEncodedDataError(t *testing.T) {
	// 0x61 里不是 SEQUENCE。
	bad := appendTLV(nil, 0x61, appendTLV(nil, tagInt, []byte{1}))
	if _, err := ParsePresentation(bad); err == nil {
		t.Error("non-SEQUENCE PDV list should fail")
	}
}

// ---------------------------------------------------------------------------
// ACSE：各诊断码、ParseACSE 种类、AARE 解析、固定 PDU
// ---------------------------------------------------------------------------

func TestExtraParseACSEKinds(t *testing.T) {
	cases := []struct {
		b    []byte
		kind string
	}{
		{appendTLV(nil, 0x60, nil), "aarq"},
		{appendTLV(nil, 0x62, nil), "rlrq"},
		{appendTLV(nil, 0x63, nil), "rlre"},
		{appendTLV(nil, 0x64, nil), "abrt"},
	}
	for _, c := range cases {
		if kind, _, err := ParseACSE(c.b); err != nil || kind != c.kind {
			t.Errorf("ParseACSE(0x%02X) = %q, %v, want %q", c.b[0], kind, err, c.kind)
		}
	}
	if _, _, err := ParseACSE([]byte{0x05, 0x00}); err == nil {
		t.Error("unknown ACSE tag should fail")
	}
}

func TestExtraACSEReason(t *testing.T) {
	if got := ACSEReason(ACSEResultAccepted, 0); got != "" {
		t.Errorf("accepted reason = %q, want empty", got)
	}
	for diag, want := range map[int]string{
		1: "no reason given", 2: "application context", 13: "authentication failure",
		14: "authentication required",
	} {
		got := ACSEReason(ACSEResultRejectedPermanent, diag)
		if !strings.Contains(got, want) {
			t.Errorf("ACSEReason(%d) = %q, want it to contain %q", diag, got, want)
		}
	}
	if got := ACSEReason(ACSEResultRejectedTransient, 3); !strings.Contains(got, "transient") {
		t.Errorf("transient reason = %q", got)
	}
	if got := ACSEReason(99, 0); !strings.Contains(got, "unknown result") {
		t.Errorf("unknown result = %q", got)
	}
}

func TestExtraBuildAAREAndParse(t *testing.T) {
	payload := BuildInitiate(DefaultInitiateRequest())
	aare := BuildAARE(ACSEResultAccepted, 0, payload)
	kind, out, err := ParseACSE(aare)
	if err != nil || kind != "aare" {
		t.Fatalf("ParseACSE = %q, %v", kind, err)
	}
	if !out.HasContext || out.Result != ACSEResultAccepted {
		t.Errorf("AARE = %+v", out)
	}
	if !bytes.Equal(out.UserData, payload) {
		t.Error("AARE user data should round-trip")
	}
}

func TestExtraParseAAREFields(t *testing.T) {
	// 构造一个带 result + diagnostic + 应用上下文的 AARE 内容。
	var body []byte
	body = appendTLV(body, contextTag(acseTagApplicationContext, true), appendTLV(nil, tagOID, appContextMMS))
	body = appendTLV(body, contextTag(2, true), appendTLV(nil, tagInt, []byte{byte(ACSEResultRejectedPermanent)}))
	diag := appendTLV(nil, contextTag(1, true), appendTLV(nil, tagInt, []byte{2}))
	body = appendTLV(body, contextTag(3, true), appendTLV(nil, tagSequence, diag))
	aare := appendTLV(nil, 0x61, body)
	_, out, err := ParseACSE(aare)
	if err != nil {
		t.Fatal(err)
	}
	if out.Result != ACSEResultRejectedPermanent || out.Diagnostic != 2 || !out.HasContext {
		t.Errorf("AARE = %+v", out)
	}
}

func TestExtraIntFromExplicit(t *testing.T) {
	if v := intFromExplicit(appendTLV(nil, tagInt, []byte{7})); v != 7 {
		t.Errorf("intFromExplicit = %d, want 7", v)
	}
	if v := intFromExplicit(appendTLV(nil, tagVisibleChars, []byte{7})); v != -1 {
		t.Errorf("intFromExplicit(non-int) = %d, want -1", v)
	}
	if v := intFromExplicit(nil); v != -1 {
		t.Errorf("intFromExplicit(nil) = %d, want -1", v)
	}
}

func TestExtraParseDiagnostic(t *testing.T) {
	inner := appendTLV(nil, contextTag(1, true), appendTLV(nil, tagInt, []byte{9}))
	seq := appendTLV(nil, tagSequence, inner)
	if d := parseDiagnostic(seq); d != 9 {
		t.Errorf("parseDiagnostic = %d, want 9", d)
	}
	if d := parseDiagnostic(nil); d != 0 {
		t.Errorf("parseDiagnostic(nil) = %d, want 0", d)
	}
}

// ---------------------------------------------------------------------------
// MMS：ObjectName 各形态、ServiceName、invokeID、serviceError、Conclude、VarAccess
// ---------------------------------------------------------------------------

func TestExtraObjectNameVariants(t *testing.T) {
	dom := DomainObject("LD", "LLN0$ST$Ind1")
	if got := dom.String(); got != "LD/LLN0.ST.Ind1" {
		t.Errorf("domain String = %q", got)
	}
	if got := dom.MMSName(); got != "LD$LLN0$ST$Ind1" {
		t.Errorf("domain MMSName = %q", got)
	}
	vmd := ObjectName{Kind: "vmd", Name: "thevmd"}
	if got := vmd.String(); got != "thevmd" {
		t.Errorf("vmd String = %q", got)
	}
	if got := vmd.MMSName(); got != "thevmd" {
		t.Errorf("vmd MMSName = %q", got)
	}
	aa := ObjectName{Kind: "aa", Name: "theaa"}
	if aa.MMSName() != "theaa" || aa.String() != "theaa" {
		t.Errorf("aa = %q/%q", aa.String(), aa.MMSName())
	}
	empty := ObjectName{}
	if empty.String() != "" || empty.MMSName() != "" {
		t.Errorf("empty ObjectName should render empty")
	}
}

func TestExtraDecodeObjectNameErrors(t *testing.T) {
	if _, err := DecodeObjectName(appendTLV(nil, tagInt, []byte{1})); err == nil {
		t.Error("non-context object name should fail")
	}
	// domain 形态缺一段。
	inner := appendTLV(nil, tagVisibleChars, []byte("LD"))
	bad := appendTLV(nil, contextTag(1, true), inner)
	if _, err := DecodeObjectName(bad); err == nil {
		t.Error("domain name missing an item should fail")
	}
	if _, err := DecodeObjectName(appendTLV(nil, contextTag(5, false), []byte("x"))); err == nil {
		t.Error("unsupported object name tag should fail")
	}
}

func TestExtraMMSServiceTag(t *testing.T) {
	req := ConfirmedRequest(7, BuildInitiate(DefaultInitiateRequest()))
	if tag, err := MMSServiceTag(req); err != nil || tag != ServiceTagInitiate {
		t.Errorf("MMSServiceTag(req) = 0x%02X, %v", tag, err)
	}
	// 非 confirmed 外层。
	if _, err := MMSServiceTag(BuildInitiate(DefaultInitiateRequest())); err == nil {
		t.Error("non-confirmed PDU should fail")
	}
}

func TestExtraConfirmedInvokeID(t *testing.T) {
	if id, tag, err := ConfirmedInvokeID(ConfirmedRequest(42, nil)); err != nil || id != 42 || tag != tagConfirmedRequest {
		t.Errorf("ConfirmedInvokeID(req) = %d/0x%02X/%v", id, tag, err)
	}
	// confirmed-error：带 invokeID。
	ce := BuildConfirmedError(9, 7, 3)
	if id, tag, err := ConfirmedInvokeID(ce); err != nil || id != 9 || tag != ServiceTagConfirmedError {
		t.Errorf("ConfirmedInvokeID(err) = %d/0x%02X/%v", id, tag, err)
	}
	// 未知外层：返回标签、id 0。
	if id, _, err := ConfirmedInvokeID(BuildInitiate(DefaultInitiateRequest())); err != nil || id != 0 {
		t.Errorf("ConfirmedInvokeID(unknown) = %d, %v", id, err)
	}
}

func TestExtraServiceNameAndRejectReason(t *testing.T) {
	for tag, want := range map[byte]string{
		ServiceTagRead: "read", ServiceTagWrite: "write",
		ServiceTagGetNameList: "getNameList", ServiceTagVarAccessAttrs: "getVariableAccessAttributes",
		ServiceTagConclude: "conclude", ServiceTagConfirmedError: "confirmed-error",
	} {
		if got := ServiceName(tag); got != want {
			t.Errorf("ServiceName(0x%02X) = %q, want %q", tag, got, want)
		}
	}
	if got := ServiceName(0xEE); !strings.Contains(got, "0xEE") {
		t.Errorf("ServiceName(unknown) = %q", got)
	}
	if got := rejectReasonName(10); got != "other" {
		t.Errorf("rejectReasonName(10) = %q", got)
	}
	if got := rejectReasonName(99); !strings.Contains(got, "unknown") {
		t.Errorf("rejectReasonName(99) = %q", got)
	}
}

func TestExtraParseServiceError(t *testing.T) {
	// 直接构造 serviceError：类别 [7]（access）+ 码值。
	ce := BuildConfirmedError(1, 7, DataErrAccessDenied)
	parsed, err := ParseConfirmedError(ce)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Class != "access" || parsed.Code != DataErrAccessDenied {
		t.Errorf("service error = %q/%d", parsed.Class, parsed.Code)
	}
	if !strings.Contains(parsed.Error(), "access") {
		t.Errorf("Error() = %q", parsed.Error())
	}
	// ParseConfirmedError 拒绝非 confirmed-error 外层。
	if _, err := ParseConfirmedError(ConfirmedRequest(1, nil)); err == nil {
		t.Error("ParseConfirmedError on a request should fail")
	}
}

func TestExtraConclude(t *testing.T) {
	if !bytes.Equal(BuildConclude(), []byte{ServiceTagConclude, 0x00}) {
		t.Error("BuildConclude shape changed")
	}
	if !bytes.Equal(BuildConcludeResponse(), []byte{ServiceTagConcludeResponse, 0x00}) {
		t.Error("BuildConcludeResponse shape changed")
	}
}

func TestExtraBuildAbortPDU(t *testing.T) {
	pdu, err := BuildAbortPDU()
	if err != nil {
		t.Fatal(err)
	}
	if got := ParseRelease(pdu); got != "abort" {
		t.Errorf("ParseRelease(BuildAbortPDU) = %q", got)
	}
}

func TestExtraVarAccessAttrsRoundTrip(t *testing.T) {
	ts := TypeSpec{Kind: "integer", Bits: 16}
	enc, err := BuildVarAccessAttrsResponse(true, ts)
	if err != nil {
		t.Fatal(err)
	}
	resp := ConfirmedResponse(3, enc)
	out, err := ParseVarAccessAttrsResponse(resp)
	if err != nil {
		t.Fatalf("ParseVarAccessAttrsResponse: %v", err)
	}
	if !out.Deletable || out.Type.Kind != "integer" || out.Type.Bits != 16 {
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
	// 服务标签不对。
	if _, err := ParseVarAccessAttrsResponse(ConfirmedResponse(3, BuildInitiate(DefaultInitiateRequest()))); err == nil {
		t.Error("wrong service tag should fail")
	}
}

// ---------------------------------------------------------------------------
// Data/TypeSpec：类型映射、范围检查、值折叠、类型编解码
// ---------------------------------------------------------------------------

func TestExtraDataErrorNames(t *testing.T) {
	for code, want := range map[uint8]string{
		DataErrObjectInvalidated:  "object-invalidated",
		DataErrHardwareFault:      "hardware-fault",
		DataErrObjectNonExistent:  "object-non-existent",
		DataErrObjectValueInvalid: "object-value-invalid",
	} {
		if got := DataErrorName(code); got != want {
			t.Errorf("DataErrorName(%d) = %q", code, got)
		}
	}
	if got := DataErrorName(200); !strings.HasPrefix(got, "code-") {
		t.Errorf("unknown error name = %q", got)
	}
	if e := (&DataError{Code: DataErrAccessDenied, Item: "LD/LLN0.ST.Ind1"}).Error(); !strings.Contains(e, "LD/LLN0.ST.Ind1") {
		t.Errorf("DataError.Error with item = %q", e)
	}
	if e := (&DataError{Code: DataErrAccessDenied}).Error(); strings.Contains(e, "on") {
		t.Errorf("DataError.Error without item = %q", e)
	}
}

func TestExtraDataKindName(t *testing.T) {
	cases := map[byte]string{
		tagDataBoolean: "boolean", tagDataInteger: "integer", tagDataFloat: "float32",
		tagDataBitString: "bit-string", tagDataVisibleString: "visible-string",
		tagDataArray: "array", tagDataStructure: "structure",
	}
	for tag, want := range cases {
		d := Data{Tag: tag, FloatWidth: 32}
		if got := d.KindName(); got != want {
			t.Errorf("KindName(0x%02X) = %q, want %q", tag, got, want)
		}
	}
	if got := (Data{Tag: 0xEE}).KindName(); !strings.HasPrefix(got, "tag-0x") {
		t.Errorf("unknown KindName = %q", got)
	}
}

func TestExtraDataString(t *testing.T) {
	d := Data{
		Tag: tagDataStructure,
		Elements: []Data{
			{Tag: tagDataFloat, FloatWidth: 32, Float: 1.5},
			{Tag: tagDataStructure, Elements: []Data{
				{Tag: tagDataBoolean, Bool: true},
			}},
			{Tag: tagDataVisibleString, Text: "hi"},
		},
	}
	got := d.String()
	for _, want := range []string{"structure{", "float32=1.5", "boolean=true", "visible-string=\"hi\""} {
		if !strings.Contains(got, want) {
			t.Errorf("Data.String() = %q, missing %q", got, want)
		}
	}
}

func TestExtraDataEncodeErrors(t *testing.T) {
	if _, err := (Data{Tag: 0x01}).Encode(); err == nil {
		t.Error("unsupported tag should fail")
	}
	if _, err := (Data{Tag: tagDataFloat, FloatWidth: 16, Float: 1}).Encode(); err == nil {
		t.Error("bad float width should fail")
	}
}

func TestExtraDataDecodeErrors(t *testing.T) {
	// 空 boolean。
	if _, _, err := DecodeData(appendTLV(nil, tagDataBoolean, nil)); err == nil {
		t.Error("empty boolean should fail")
	}
	// 整数内容为空。
	if _, _, err := DecodeData(appendTLV(nil, tagDataInteger, nil)); err == nil {
		t.Error("empty integer should fail")
	}
	// 位串填充越界。
	if _, _, err := DecodeData(appendTLV(nil, tagDataBitString, []byte{0x09, 0x01})); err == nil {
		t.Error("padding>7 bit string should fail")
	}
	// 结构里嵌一个坏子元素。
	bad := appendTLV(nil, tagDataBoolean, nil)
	_, _, err := DecodeData(appendTLV(nil, tagDataStructure, bad))
	if err == nil {
		t.Error("structure with a bad child should fail")
	}
}

func TestExtraDataToValue(t *testing.T) {
	leaves := []Data{
		{Tag: tagDataBoolean, Bool: true},
		{Tag: tagDataInteger, Int: -5},
		{Tag: tagDataUnsigned, Uint: 7},
		{Tag: tagDataFloat, FloatWidth: 32, Float: 2.5},
		{Tag: tagDataVisibleString, Text: "x"},
		{Tag: tagDataBitString, Bytes: []byte{0x0F}, Padding: 4},
		{Tag: tagDataOctetString, Bytes: []byte{1, 2}},
	}
	for _, d := range leaves {
		if _, err := d.ToValue(); err != nil {
			t.Errorf("ToValue(%s) = %v", d.KindName(), err)
		}
	}
	// structure 不能折成单个值。
	if _, err := (Data{Tag: tagDataStructure}).ToValue(); err == nil {
		t.Error("structure ToValue should fail")
	}
	// 无符号超出 int64 范围。
	if _, err := (Data{Tag: tagDataUnsigned, Uint: math.MaxUint64}).ToValue(); err == nil {
		t.Error("oversized unsigned ToValue should fail")
	}
}

func TestExtraBitStringValue(t *testing.T) {
	if v := bitStringValue(Data{}); v != int64(0) {
		t.Errorf("empty bit string = %v", v)
	}
	if v := bitStringValue(Data{Bytes: []byte{0x0F}, Padding: 4}); v.(int64) != 0 {
		t.Errorf("0x0F padding 4 should clear low bits, got %v", v)
	}
	// 超过 8 字节退回字节串。
	got := bitStringValue(Data{Bytes: make([]byte, 9)})
	if _, ok := got.([]byte); !ok {
		t.Errorf("9-byte bit string should be []byte, got %T", got)
	}
}

func TestExtraBinaryTimeValue(t *testing.T) {
	if binaryTimeValue([]byte{0}) != 0 {
		t.Error("short binary time should be 0")
	}
	// 4 字节形式。
	b4 := []byte{0x00, 0x00, 0x03, 0xE8} // 1000 ms after 1984.
	if got := binaryTimeValue(b4); got != 441763200000+1000 {
		t.Errorf("4-byte binary time = %d", got)
	}
	// 6 字节形式带天数。
	b6 := []byte{0x00, 0x00, 0x03, 0xE8, 0x00, 0x01}
	if got := binaryTimeValue(b6); got != 441763200000+1000+86400000 {
		t.Errorf("6-byte binary time = %d", got)
	}
}

func TestExtraFormatUTCErrors(t *testing.T) {
	if FormatUTC([]byte{0, 0}) != "" {
		t.Error("short UTC should render empty")
	}
}

func TestExtraCoerceValue(t *testing.T) {
	// bool 从整数与布尔。
	if v, err := coerceValue(int64(1), "bool"); err != nil || !v.Bool {
		t.Errorf("coerce bool<-1 = %+v %v", v, err)
	}
	if v, err := coerceValue(false, "bool"); err != nil || v.Bool {
		t.Errorf("coerce bool<-false = %+v %v", v, err)
	}
	if _, err := coerceValue("x", "bool"); err == nil {
		t.Error("non-numeric string as bool should fail")
	}
	// string 从各种来源。
	for _, raw := range []any{string("s"), []byte("b"), int64(3), 2.5, true} {
		if v, err := coerceValue(raw, "string"); err != nil || v.Type != "string" {
			t.Errorf("coerce string<-%T = %+v %v", raw, v, err)
		}
	}
	if _, err := coerceValue(1.5, "bytes"); err == nil {
		t.Error("float as bytes should fail")
	}
	if v, err := coerceValue("s", "bytes"); err != nil || v.Text != "s" {
		t.Errorf("coerce bytes<-string = %+v %v", v, err)
	}
	// 数值：bool 与 string。
	if v, err := coerceValue(true, "int32"); err != nil || v.Num != 1 {
		t.Errorf("coerce int32<-true = %+v %v", v, err)
	}
	if v, err := coerceValue(" 42 ", "float64"); err != nil || v.Num != 42 {
		t.Errorf("coerce float64<-string = %+v %v", v, err)
	}
	if _, err := coerceValue("abc", "float64"); err == nil {
		t.Error("unparseable string as float should fail")
	}
	if _, err := coerceValue([]byte{1}, "int32"); err == nil {
		t.Error("bytes as numeric should fail")
	}
	if _, err := coerceValue(float32(1), "int32"); err == nil {
		t.Error("unsupported raw type should fail")
	}
}

func TestExtraCheckRange(t *testing.T) {
	in := []struct {
		f  float64
		dt string
		ok bool
	}{
		{100, "int16", true}, {40000, "int16", false},
		{-40000, "int16", false},
		{60000, "uint16", true}, {-1, "uint16", false},
		{70000, "uint16", false},
		{100000, "int32", true}, {3e9, "int32", false},
		{4e9, "uint32", true}, {-1, "uint32", false},
		{1e12, "int64", true}, {1e19, "int64", false},
		{1e19, "uint64", true}, {-1, "uint64", false},
		{5000, "bcd16", true}, {10000, "bcd16", false},
		{5e7, "bcd32", true}, {1e8, "bcd32", false},
	}
	for _, c := range in {
		err := checkRange(c.f, c.dt)
		if (err == nil) != c.ok {
			t.Errorf("checkRange(%v,%s) err=%v, want ok=%v", c.f, c.dt, err, c.ok)
		}
	}
}

func TestExtraDataFromValueErrors(t *testing.T) {
	if _, err := DataFromValue(Value{Type: "weird"}); err == nil {
		t.Error("unsupported platform type should fail")
	}
	d, err := DataFromValue(Value{Type: "bytes", Text: "hi"})
	if err != nil || d.Tag != tagDataOctetString || !bytes.Equal(d.Bytes, []byte("hi")) {
		t.Errorf("DataFromValue bytes = %+v %v", d, err)
	}
}

func TestExtraTypeSpecString(t *testing.T) {
	cases := []TypeSpec{
		{Kind: "integer", Bits: 16},
		{Kind: "bit-string", Bits: -1},
		{Kind: "float", FloatWidth: 32, ExponentWidth: 8},
		{Kind: "array", Count: 4, Elem: &TypeSpec{Kind: "boolean"}},
		{Kind: "structure", Components: []TypeSpec{{Kind: "integer", Bits: 8}}},
		{Kind: "named", Name: "MyType"},
	}
	for _, t2 := range cases {
		s := t2.String()
		if s == "" {
			t.Errorf("TypeSpec(%+v).String() empty", t2)
		}
	}
	if s := (TypeSpec{Kind: "bit-string", Bits: -1}).String(); !strings.Contains(s, "*") {
		t.Errorf("variable bit-string = %q", s)
	}
}

func TestExtraDecodeTypeSpecShapes(t *testing.T) {
	// structure → 编 → 解。
	st := TypeSpec{Kind: "structure", Components: []TypeSpec{
		{Kind: "integer", Bits: 16},
		{Kind: "visible-string", Bits: 20},
	}}
	enc, err := EncodeTypeSpec(st)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := DecodeTypeSpec(enc)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "structure" || len(got.Components) != 2 {
		t.Errorf("decoded type = %+v", got)
	}
	if got.Components[0].Kind != "integer" || got.Components[0].Bits != 16 {
		t.Errorf("component 0 = %+v", got.Components[0])
	}
	// array。
	at := TypeSpec{Kind: "array", Count: 3, Elem: &TypeSpec{Kind: "boolean"}}
	aenc, _ := EncodeTypeSpec(at)
	agot, _, err := DecodeTypeSpec(aenc)
	if err != nil {
		t.Fatal(err)
	}
	if agot.Kind != "array" || agot.Count != 3 || agot.Elem == nil || agot.Elem.Kind != "boolean" {
		t.Errorf("decoded array = %+v", agot)
	}
	// named：编码侧明确拒绝抽象类型名；解码侧可以读入。
	if _, err := EncodeTypeSpec(TypeSpec{Kind: "named", Name: "ProxyType"}); err == nil {
		t.Error("encoding a named abstract type should fail")
	}
	namedFrame := appendTLV(nil, contextTag(0, true), DomainObject("LD", "LLN0$ST$Ind1").Encode())
	ngot, _, err := DecodeTypeSpec(namedFrame)
	if err != nil || ngot.Kind != "named" || ngot.Name == "" {
		t.Errorf("decoded named = %+v %v", ngot, err)
	}
	// 不支持的标签。
	if _, _, err := DecodeTypeSpec(appendTLV(nil, tagInt, []byte{1})); err == nil {
		t.Error("INTEGER is not a TypeSpec and should fail")
	}
}

func TestExtraTypeSpecIntEmpty(t *testing.T) {
	if n, err := typeSpecInt(nil); err != nil || n != 0 {
		t.Errorf("typeSpecInt(nil) = %d, %v", n, err)
	}
	if n, err := typeSpecInt(encodeInt(24)); err != nil || n != 24 {
		t.Errorf("typeSpecInt(24) = %d, %v", n, err)
	}
}

// ---------------------------------------------------------------------------
// ParseConnectResponse 的各拒绝分支（会话/表示/ACSE/MMS 四层）
// ---------------------------------------------------------------------------

func TestExtraParseConnectResponseSessionRejections(t *testing.T) {
	// 会话中止。
	presAB, err := BuildPresentationAbort(BuildABRT(false))
	if err != nil {
		t.Fatal(err)
	}
	ab, err := BuildSessionAbort(presAB)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ParseConnectResponse(ab); err == nil || !strings.Contains(err.Error(), "aborted") {
		t.Errorf("session abort: %v", err)
	}
	// 会话拒绝（RF）。
	if _, _, err := ParseConnectResponse([]byte{spduRefuse, 0x00}); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("session refuse: %v", err)
	}
	// 会话不是 AC。
	if _, _, err := ParseConnectResponse([]byte{spduFinish, 0x00}); err == nil {
		t.Errorf("session non-AC: %v", err)
	}
	// 表示层中止（会话 AC 包着表示 AB）。
	if _, _, err := ParseConnectResponse(iecExtraAccept(t, presAB)); err == nil || !strings.Contains(err.Error(), "presentation") {
		t.Errorf("presentation abort: %v", err)
	}
	// 表示层 ARP。
	arp := appendTLV(nil, contextTag(1, true), []byte{0x80, 0x01, 0x01})
	if _, _, err := ParseConnectResponse(iecExtraAccept(t, arp)); err == nil || !strings.Contains(err.Error(), "presentation context") {
		t.Errorf("presentation arp: %v", err)
	}
	// 表示层无用户数据（只有 mode-selector）。
	cp := appendTLV(nil, tagSequence|0x01, modeSelectorNormal)
	if _, _, err := ParseConnectResponse(iecExtraAccept(t, cp)); err == nil || !strings.Contains(err.Error(), "no user data") {
		t.Errorf("presentation no user data: %v", err)
	}
}

func TestExtraParseConnectResponseACSEjections(t *testing.T) {
	// ACSE 中止（RLRQ/ABRT 形态）。
	presAB, err := BuildPresentationUserDataACSE(BuildABRT(false))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ParseConnectResponse(iecExtraAccept(t, presAB)); err == nil || !strings.Contains(err.Error(), "aborted") {
		t.Errorf("acse abort: %v", err)
	}
	// ACSE 不是 AARE（RLRQ）。
	presRlrq, err := BuildPresentationUserDataACSE(BuildRLRQ())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ParseConnectResponse(iecExtraAccept(t, presRlrq)); err == nil || !strings.Contains(err.Error(), "want AARE") {
		t.Errorf("acse non-aare: %v", err)
	}
	// AARE 被永久拒绝但诊断为空 → 错误里带永久拒绝的原因。
	rej, err := BuildPresentationAccept(BuildAARE(ACSEResultRejectedPermanent, 0, nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ParseConnectResponse(iecExtraAccept(t, rej)); err == nil || !strings.Contains(err.Error(), "permanent rejection") {
		t.Errorf("acse rejected no diag: %v", err)
	}
	// AARE 接受但无 MMS Initiate 响应。
	noMMS, err := BuildPresentationAccept(BuildAARE(ACSEResultAccepted, 0, nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ParseConnectResponse(iecExtraAccept(t, noMMS)); err == nil || !strings.Contains(err.Error(), "no user information") {
		t.Errorf("acse no mms: %v", err)
	}
	// AARE 接受但 MMS 载荷解不开。
	badMMS, err := BuildPresentationAccept(BuildAARE(ACSEResultAccepted, 0, []byte{0x05, 0x00}))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ParseConnectResponse(iecExtraAccept(t, badMMS)); err == nil || !strings.Contains(err.Error(), "mms initiate") {
		t.Errorf("acse bad mms: %v", err)
	}
}

func TestExtraParseConnectResponseBadSession(t *testing.T) {
	if _, _, err := ParseConnectResponse(nil); err == nil {
		t.Error("empty session payload should fail")
	}
}

// ---------------------------------------------------------------------------
// UnwrapData 的释放/中止分支
// ---------------------------------------------------------------------------

func TestExtraUnwrapDataRejections(t *testing.T) {
	ab, err := BuildSessionAbort(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := UnwrapData(ab); err == nil {
		t.Error("DT-wrapped AB should fail")
	}
	fn, err := BuildSessionFinish(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := UnwrapData(fn); err == nil {
		t.Error("DT-wrapped FN should fail")
	}
	if _, err := UnwrapData([]byte{spduRefuse, 0x00}); err == nil {
		t.Error("DT-wrapped RF should fail")
	}
}
