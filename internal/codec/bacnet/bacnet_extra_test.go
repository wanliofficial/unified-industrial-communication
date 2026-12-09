package bacnet

// 本文件补齐 bacnet.go / mstp.go 的边角分支：ErrProtocol 文案；ParseNPDU 的网络层
// 报文（bit7）与目的/源路由跳过的成功路径与各截断拒绝；parseTagHeader 的 context
// 扩展长度截断；EncodeApplicationValue 的 BitString；DecodeApplicationValue 的
// REAL/DOUBLE 长度错、OctetString/BitString、Date/Time 拒绝与未知应用标签兜底；
// decodeInt 空输入；ReadPropertyRequest/WritePropertyRequest/BuildComplexACK 的对象
// ID 越界错误；APDUKind.String 全表；ParseACK 的分段 ComplexACK 与 SegmentACK 拒绝；
// ParseError 的两段标签解析错误；ReadPropertyACK 的项头截断与空构造值；collectConstructed
// 的解析错误与嵌套错误；ParseConfirmedRequest 的非确认请求拒绝；ReadProperty/WriteProperty
// 参数的 DecodeObjectID 错误；parseContextParams 的标签头错误与 opening 越界/重复；
// 以及 MS/TP IsData 判定。
//
// 注：ReadPropertyRequest/WritePropertyRequest/BuildComplexACK 里 contextTag 的
// error 返回分支不可达——对象 ID 恒 4 字节、encodeUint(int) 恒 ≤8 字节，均远小于
// 255 上限，contextTag 永不失败，故这些防御分支为死代码（见 CHANGELOG）。

import (
	"bytes"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// ErrProtocol 文案
// ---------------------------------------------------------------------------

func TestErrProtocolError(t *testing.T) {
	e := &ErrProtocol{Msg: "boom"}
	if got, want := e.Error(), "bacnet: boom"; got != want {
		t.Fatalf("ErrProtocol.Error() = %q, want %q", got, want)
	}
}

// ---------------------------------------------------------------------------
// ParseNPDU：网络层报文 + 目的/源路由
// ---------------------------------------------------------------------------

func TestParseNPDUNetworkLayer(t *testing.T) {
	// 网络层报文（bit7）：跳过 Message Type + Vendor ID 两字节。
	// 截断：声明了 bit7 但只有头两字节。断言具体文案——否则会被后续
	// 「consumed entire message, no APDU」兜住，测不出这条校验。
	if _, _, err := ParseNPDU([]byte{1, 0x80}); err == nil || !strings.Contains(err.Error(), "network layer message truncated") {
		t.Fatalf("network-layer truncated err = %v, want truncated", err)
	}
	// 成功：跳过 2 字节后剩 APDU 0xAA。
	apdu, ctrl, err := ParseNPDU([]byte{1, 0x80, 0x00, 0x01, 0xAA})
	if err != nil || ctrl != 0x80 || !bytes.Equal(apdu, []byte{0xAA}) {
		t.Fatalf("network-layer = % X ctrl=%#02x err=%v", apdu, ctrl, err)
	}
}

func TestParseNPDUDestinationRoute(t *testing.T) {
	// DNET(2) DLEN(1) DADR(DLEN) Hop(1) + APDU。
	// 成功：DNET=0001 DLEN=2 DADR=AA BB Hop=01 APDU=CC。
	apdu, _, err := ParseNPDU([]byte{1, 0x20, 0x00, 0x01, 0x02, 0xAA, 0xBB, 0x01, 0xCC})
	if err != nil || !bytes.Equal(apdu, []byte{0xCC}) {
		t.Fatalf("dest route = % X err=%v", apdu, err)
	}
	// DADR 截断：DLEN=4 但只给 0 字节 DADR。
	if _, _, err := ParseNPDU([]byte{1, 0x20, 0x00, 0x01, 0x04}); err == nil {
		t.Fatal("truncated DADR must error")
	}
	// Hop 截断：DLEN=0 但缺 Hop Count 字节。断言具体文案——否则会被后续
	// 「consumed entire message」兜住。
	if _, _, err := ParseNPDU([]byte{1, 0x20, 0x00, 0x01, 0x00}); err == nil || !strings.Contains(err.Error(), "hop count truncated") {
		t.Fatalf("truncated hop count err = %v, want hop count truncated", err)
	}
}

func TestParseNPDUSourceRoute(t *testing.T) {
	// SNET(2) SLEN(1) SADR(SLEN) + APDU。
	// 成功：SNET=0001 SLEN=2 SADR=AA BB APDU=CC。
	apdu, _, err := ParseNPDU([]byte{1, 0x08, 0x00, 0x01, 0x02, 0xAA, 0xBB, 0xCC})
	if err != nil || !bytes.Equal(apdu, []byte{0xCC}) {
		t.Fatalf("src route = % X err=%v", apdu, err)
	}
	// SLEN=0：跳过 3 字节后直接是 APDU。
	apdu, _, err = ParseNPDU([]byte{1, 0x08, 0x00, 0x01, 0x00, 0xAA})
	if err != nil || !bytes.Equal(apdu, []byte{0xAA}) {
		t.Fatalf("src route slen0 = % X err=%v", apdu, err)
	}
	// SADR 截断：SLEN=4 但只给 0 字节 SADR。
	if _, _, err := ParseNPDU([]byte{1, 0x08, 0x00, 0x01, 0x04}); err == nil {
		t.Fatal("truncated SADR must error")
	}
}

// ---------------------------------------------------------------------------
// parseTagHeader：context 扩展长度截断
// ---------------------------------------------------------------------------

func TestParseTagHeaderContextExtTruncated(t *testing.T) {
	// context 标签 tag0、lvt=5（单字节扩展长度），但缺长度字节。
	// first = 0x08 | (0<<4) | 5 = 0x0D。
	if _, _, err := parseTagHeader([]byte{0x0D}); err == nil {
		t.Fatal("context ext-length truncated must error")
	}
	// 补齐长度字节则成功。
	h, off, err := parseTagHeader([]byte{0x0D, 0x03, 0xAA, 0xBB, 0xCC})
	if err != nil || h.length != 3 || off != 2 {
		t.Fatalf("context ext = %+v off=%d err=%v", h, off, err)
	}
}

// ---------------------------------------------------------------------------
// EncodeApplicationValue：BitString
// ---------------------------------------------------------------------------

func TestEncodeApplicationValueBitString(t *testing.T) {
	// 位串：1 字节 unused 计数 + 位数据，原样成负载。
	raw, err := EncodeApplicationValue(AppBitString, 0, 0, []byte{0x00, 0xAA}, false)
	if err != nil {
		t.Fatalf("encode bitstring: %v", err)
	}
	tag, _, _, b, _, err := DecodeApplicationValue(raw)
	if err != nil || tag != AppBitString || !bytes.Equal(b, []byte{0x00, 0xAA}) {
		t.Fatalf("bitstring = tag %d % X err=%v", tag, b, err)
	}
}

// ---------------------------------------------------------------------------
// DecodeApplicationValue：REAL/DOUBLE 长度错、OctetString/BitString、Date/Time、未知标签
// ---------------------------------------------------------------------------

func TestDecodeApplicationValueEdges(t *testing.T) {
	// REAL 负载不是 4 字节：ErrTruncated。
	if _, _, _, _, _, err := DecodeApplicationValue([]byte{0x42, 0x00, 0x00}); err == nil {
		t.Fatal("REAL wrong length must error")
	}
	// DOUBLE 负载不是 8 字节。
	if _, _, _, _, _, err := DecodeApplicationValue([]byte{0x54, 0x00, 0x00, 0x00, 0x00}); err == nil {
		t.Fatal("DOUBLE wrong length must error")
	}
	// OctetString：原样返回负载。
	if tag, _, _, b, _, err := DecodeApplicationValue([]byte{0x62, 0xDE, 0xAD}); err != nil || tag != TagOctetString || !bytes.Equal(b, []byte{0xDE, 0xAD}) {
		t.Fatalf("octet string = tag %d % X err=%v", tag, b, err)
	}
	// BitString：原样返回。
	if tag, _, _, b, _, err := DecodeApplicationValue([]byte{0x82, 0x01, 0x80}); err != nil || tag != TagBitString || !bytes.Equal(b, []byte{0x01, 0x80}) {
		t.Fatalf("bit string = tag %d % X err=%v", tag, b, err)
	}
	// Date / Time：不支持用于点位值，必须报错。
	if _, _, _, _, _, err := DecodeApplicationValue([]byte{0xA2, 0x01, 0x02}); err == nil {
		t.Fatal("DATE must be rejected")
	}
	if _, _, _, _, _, err := DecodeApplicationValue([]byte{0xB2, 0x01, 0x02}); err == nil {
		t.Fatal("TIME must be rejected")
	}
	// 未知应用标签（tag 14）：兜底错误。
	if _, _, _, _, _, err := DecodeApplicationValue([]byte{0xE1, 0x00}); err == nil {
		t.Fatal("unsupported application tag must error")
	}
}

// ---------------------------------------------------------------------------
// decodeInt：空输入
// ---------------------------------------------------------------------------

func TestDecodeIntEmpty(t *testing.T) {
	// 空字节按 0 处理（Signed 标签可为 0 长度）。
	if got := decodeInt(nil); got != 0 {
		t.Fatalf("decodeInt(nil) = %d, want 0", got)
	}
	// 通过 DecodeApplicationValue 的 Signed 零长度路径确认。
	if tag, u, _, _, _, err := DecodeApplicationValue([]byte{0x30}); err != nil || tag != TagSigned || u != 0 {
		t.Fatalf("signed zero-length = tag %d %d err=%v", tag, u, err)
	}
}

// ---------------------------------------------------------------------------
// 对象 ID 越界错误
// ---------------------------------------------------------------------------

func TestObjectIDRangeErrors(t *testing.T) {
	// objType 超 1023。
	if _, err := ReadPropertyRequest(1, 2000, 0, 8, 0); err == nil {
		t.Fatal("read: object type 2000 must error")
	}
	val, _ := EncodeApplicationValue(AppUnsigned, 1, 0, nil, false)
	if _, err := WritePropertyRequest(1, 2000, 0, 8, 0, 0, val); err == nil {
		t.Fatal("write: object type 2000 must error")
	}
	if _, err := BuildComplexACK(ServiceReadProperty, 1, 2000, 0, 8, nil); err == nil {
		t.Fatal("complex ack: object type 2000 must error")
	}
}

// ---------------------------------------------------------------------------
// APDUKind.String 全表
// ---------------------------------------------------------------------------

func TestAPDUKindString(t *testing.T) {
	cases := []struct {
		k    APDUKind
		want string
	}{
		{APDUKindComplexACK, "complex-ack"},
		{APDUKindSimpleACK, "simple-ack"},
		{APDUKindSegmentACK, "segment-ack"},
		{APDUKindError, "error"},
		{APDUKindReject, "reject"},
		{APDUKindAbort, "abort"},
		{APDUKindUnconfirmed, "unconfirmed-request"},
		{APDUKindConfirmedRequest, "confirmed-request"},
		{APDUKind(99), "unknown"},
	}
	for _, c := range cases {
		if got := c.k.String(); got != c.want {
			t.Fatalf("APDUKind(%d).String() = %q, want %q", int(c.k), got, c.want)
		}
	}
}

// ---------------------------------------------------------------------------
// ParseACK：分段 ComplexACK / SegmentACK 拒绝
// ---------------------------------------------------------------------------

func TestParseACKSegmentedRejects(t *testing.T) {
	// 0x38 = ComplexACK(0x30) | 分段位(0x08)。
	if _, _, _, _, err := ParseACK([]byte{0x38, 1, ServiceReadProperty}); err == nil {
		t.Fatal("segmented ComplexACK must be rejected")
	}
	// 0x40 = SegmentACK 类型。
	if _, _, _, _, err := ParseACK([]byte{0x40, 1, ServiceReadProperty}); err == nil {
		t.Fatal("SegmentACK must be rejected")
	}
}

// ---------------------------------------------------------------------------
// ParseError：两段标签的解析错误
// ---------------------------------------------------------------------------

func TestParseErrorTagErrors(t *testing.T) {
	// 第一段标签头截断（0x95 = 应用枚举 tag9 lvt5，缺长度字节）。
	if _, _, _, err := ParseError([]byte{APDUError, 5, 0x95}); err == nil {
		t.Fatal("class tag header truncated must error")
	}
	// 第二段标签头截断：合法 class（91 02）后接截断的 code。
	if _, _, _, err := ParseError([]byte{APDUError, 5, 0x91, 0x02, 0x95}); err == nil {
		t.Fatal("code tag header truncated must error")
	}
	// 第二段是 context 标签：不是应用值。
	if _, _, _, err := ParseError([]byte{APDUError, 5, 0x91, 0x02, 0x1C, 0x01}); err == nil {
		t.Fatal("context code tag must error")
	}
	// 第二段负载截断：标签头声明 2 字节但无负载。
	if _, _, _, err := ParseError([]byte{APDUError, 5, 0x91, 0x02, 0x92}); err == nil {
		t.Fatal("code payload truncated must error")
	}
}

// ---------------------------------------------------------------------------
// ReadPropertyACK：项头截断 + 空构造值
// ---------------------------------------------------------------------------

func TestReadPropertyACKHeaderAndEmptyConstructed(t *testing.T) {
	// 项头本身截断（0x95 应用枚举 lvt5 缺长度字节）。
	if _, _, err := ReadPropertyACK([]byte{0x95}); err == nil {
		t.Fatal("truncated item header must error")
	}
	// 空构造值：[3] opening 紧跟 [3] closing，值为空但 hasValue=true。
	payload := append(contextOpening(3), contextClosing(3)...)
	appVal, has, err := ReadPropertyACK(payload)
	if err != nil || !has || appVal != nil {
		t.Fatalf("empty constructed = % X has=%v err=%v", appVal, has, err)
	}
}

// ---------------------------------------------------------------------------
// collectConstructed：解析错误与嵌套错误
// ---------------------------------------------------------------------------

func TestCollectConstructedErrors(t *testing.T) {
	// 标签头截断。
	if _, _, err := collectConstructed([]byte{0x95}, 3); err == nil {
		t.Fatal("truncated header must error")
	}
	// 嵌套 opening 里出现截断标签头：递归错误必须上抛。
	if _, _, err := collectConstructed([]byte{contextOpening(0)[0], 0x95}, 3); err == nil {
		t.Fatal("nested truncated must error")
	}
}

// ---------------------------------------------------------------------------
// ParseConfirmedRequest：非确认请求拒绝
// ---------------------------------------------------------------------------

func TestParseConfirmedRequestWrongType(t *testing.T) {
	// 4 字节但首字节是 ComplexACK(0x30)：类型不符。
	if _, err := ParseConfirmedRequest([]byte{APDUComplexACK, 0x05, 0x01, ServiceReadProperty}); err == nil {
		t.Fatal("complex-ack treated as confirmed request")
	}
}

// ---------------------------------------------------------------------------
// ReadProperty/WriteProperty 参数的 DecodeObjectID 错误
// ---------------------------------------------------------------------------

func TestReadPropertyRequestParamsBadObjectID(t *testing.T) {
	// tag0 只有 2 字节（不足对象 ID 的 4 字节），tag1 存在。
	// 0x0A = context tag0 len2；0x19 = context tag1 len1。
	if _, _, _, _, err := ReadPropertyRequestParams(mustHex(t, "0A 00 01 19 55")); err == nil {
		t.Fatal("short object id in read params must error")
	}
}

func TestWritePropertyRequestParamsErrors(t *testing.T) {
	// 缺属性值：只有 tag0/tag1。
	if _, _, _, _, _, err := WritePropertyRequestParams(mustHex(t, "0C 00 00 00 01 19 55")); err == nil {
		t.Fatal("missing value must error")
	}
	// 三段齐全但 tag0 对象 ID 只有 2 字节。
	// 0x0A tag0 len2；0x19 tag1 len1；0x3E [3] opening；0x21 app unsigned len1 =07；0x3F closing。
	if _, _, _, _, _, err := WritePropertyRequestParams(mustHex(t, "0A 00 01 19 55 3E 21 07 3F")); err == nil {
		t.Fatal("short object id in write params must error")
	}
}

// ---------------------------------------------------------------------------
// parseContextParams：标签头错误与 opening 越界/重复
// ---------------------------------------------------------------------------

func TestParseContextParamsOpeningErrors(t *testing.T) {
	// 标签头截断。
	if _, err := parseContextParams([]byte{0x95}, 3); err == nil {
		t.Fatal("truncated header must error")
	}
	// opening 内的构造值收集失败（body 里标签头截断）。
	if _, err := parseContextParams([]byte{0x3E, 0x95}, 5); err == nil {
		t.Fatal("opening collect error must propagate")
	}
	// opening 标签号超范围：n=3，运了一个 tag5 的 opening/closing。
	// contextOpening(5)=0x5E，contextClosing(5)=0x5F。
	if _, err := parseContextParams([]byte{0x5E, 0x5F}, 3); err == nil {
		t.Fatal("opening tag 5 out of range must error")
	}
	// opening 标签号重复：两个 tag3 的 opening 块。
	params := mustHex(t, "3E 21 07 3F 3E 21 08 3F")
	if _, err := parseContextParams(params, 5); err == nil {
		t.Fatal("duplicate opening tag must error")
	}
}

// ---------------------------------------------------------------------------
// MS/TP IsData
// ---------------------------------------------------------------------------

func TestMSTPFrameIsData(t *testing.T) {
	if !(MSTPFrame{Type: FrameDataExpectingReply}).IsData() {
		t.Fatal("FrameDataExpectingReply must be data")
	}
	if !(MSTPFrame{Type: FrameDataNotExpectingReply}).IsData() {
		t.Fatal("FrameDataNotExpectingReply must be data")
	}
	if (MSTPFrame{Type: FrameToken}).IsData() {
		t.Fatal("FrameToken must not be data")
	}
}
