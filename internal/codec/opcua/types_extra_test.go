package opcua

import (
	"testing"
	"time"
)

// 本文件补 types.go 的分支：StatusCode 文本、LocalizedText 语言、ExtensionObject
// 的 XML/无体/超大正文、diagnosticInfo 掩码与嵌套深度、encodeBare/decodeBare
// 的各内置类型与默认分支、Variant 数组维度和空掩码、DataValue 全掩码与皮秒。

func TestStatusCodeTextAndError(t *testing.T) {
	// Error() 就是 Text()。
	if got := StatusBadTimeout.Error(); got != "BadTimeout" {
		t.Fatalf("Error() = %q", got)
	}
	cases := []struct {
		s    StatusCode
		want string
	}{
		{StatusGood, "Good"},
		{StatusGoodClamped, "GoodClamped"},
		{StatusUncertain, "Uncertain"},
		{StatusBadUnexpectedError, "BadUnexpectedError"},
		{StatusBadInternalError, "BadInternalError"},
		{StatusBadSecurityChecks, "BadSecurityChecksFailed"},
		{StatusBadSecureChannelID, "BadSecureChannelIdInvalid"},
		{StatusBadSessionIDInvalid, "BadSessionIdInvalid"},
		{StatusBadAttributeInvalid, "BadAttributeIdInvalid"},
		{StatusBadTooManySubscriptions, "BadTooManySubscriptions"},
		{StatusBadTooManyMonitoredItems, "BadTooManyMonitoredItems"},
		// 未登记的状态码走十六进制兜底。
		{StatusCode(0x12345678), "StatusCode(0x12345678)"},
	}
	for _, c := range cases {
		if got := c.s.Text(); got != c.want {
			t.Fatalf("%#x: Text() = %q, want %q", uint32(c.s), got, c.want)
		}
	}
}

func TestStatusCodeClassification(t *testing.T) {
	// 三个分类方法覆盖 Good/Uncertain/Bad 各自的边界位。
	if !StatusGood.IsGood() || StatusUncertain.IsGood() || StatusBadTimeout.IsGood() {
		t.Fatal("IsGood classification wrong")
	}
	if StatusGood.IsUncertain() || !StatusUncertain.IsUncertain() || StatusBadTimeout.IsUncertain() {
		t.Fatal("IsUncertain classification wrong")
	}
	if StatusGood.IsBad() || StatusUncertain.IsBad() || !StatusBadTimeout.IsBad() {
		t.Fatal("IsBad classification wrong")
	}
}

func TestLocalizedTextLocaleRoundTrip(t *testing.T) {
	cases := []LocalizedText{
		{Locale: "zh", Text: "温度"},
		{Locale: "en", Text: ""},   // 只有语言
		{Locale: "", Text: "only"}, // 只有文本
		{Locale: "", Text: ""},     // 全空：掩码 0x00
	}
	for _, in := range cases {
		e := &encoder{}
		in.Encode(e)
		d := newDecoder(e.Bytes())
		got := d.LocalizedText()
		if got != in {
			t.Fatalf("round trip = %+v want %+v", got, in)
		}
		if d.Err() != nil {
			t.Fatalf("decode err: %v", d.Err())
		}
	}
}

func TestExtensionObjectEncodings(t *testing.T) {
	// 0x01 二进制体（既有测试已覆盖，这里再确认一次往返）。
	bin := NewExtensionObject(811, []byte{1, 2, 3})
	if bin.Encoding != 0x01 {
		t.Fatalf("encoding = %#x", bin.Encoding)
	}

	// 0x02 XML 体：写成一个 String。
	xml := ExtensionObject{TypeID: Numeric(0, 999), Encoding: 0x02, Body: []byte("<x/>")}
	e := &encoder{}
	xml.Encode(e)
	d := newDecoder(e.Bytes())
	if got := d.ExtensionObject(); string(got.Body) != "<x/>" || d.Err() != nil {
		t.Fatalf("xml ext = %+v err=%v", got, d.Err())
	}

	// 0x00 无体：类型 + 编码字节，没有正文长度。
	none := ExtensionObject{TypeID: Numeric(0, 999), Encoding: 0x00}
	e2 := &encoder{}
	none.Encode(e2)
	d2 := newDecoder(e2.Bytes())
	if got := d2.ExtensionObject(); got.Encoding != 0x00 || d2.Err() != nil {
		t.Fatalf("none ext = %+v err=%v", got, d2.Err())
	}
}

func TestExtensionObjectBodyTooLarge(t *testing.T) {
	// 二进制体声明 17MB（> 上界 16MB）：必须拒绝而不是尝试巨量分配。
	e := &encoder{}
	Numeric(0, 999).Encode(e)
	e.Byte(0x01)
	e.I32(17 << 20)
	d := newDecoder(e.Bytes())
	_ = d.ExtensionObject()
	if d.Err() == nil {
		t.Fatal("oversized extension body must error")
	}
}

func TestExtensionObjectNegativeBodyLen(t *testing.T) {
	// 0x01 正文长度为负：直接返回空 Body，不越界。
	e := &encoder{}
	Numeric(0, 999).Encode(e)
	e.Byte(0x01)
	e.I32(-5)
	d := newDecoder(e.Bytes())
	got := d.ExtensionObject()
	if got.Body != nil || d.Err() != nil {
		t.Fatalf("negative body = %+v err=%v", got, d.Err())
	}
}

func TestDiagnosticInfoMasks(t *testing.T) {
	// 掩码 0x3F：四个可选 int32 + 一个 string + 一个 uint32，全部字段。
	body := []byte{0x3F}
	body = append(body, 1, 0, 0, 0)
	body = append(body, 2, 0, 0, 0)
	body = append(body, 3, 0, 0, 0)
	body = append(body, 4, 0, 0, 0)
	body = append(body, 2, 0, 0, 0, 'a', 'b') // string len=2 "ab"
	body = append(body, 5, 0, 0, 0)           // uint32
	d := newDecoder(body)
	d.diagnosticInfo(0)
	if d.Err() != nil {
		t.Fatalf("diagnostic masks err: %v", d.Err())
	}
}

func TestDiagnosticInfoNestedTooDeep(t *testing.T) {
	// 9 层以上 0x40 递归：超过深度上限必须报错。
	body := make([]byte, 12)
	for i := range body {
		body[i] = 0x40
	}
	d := newDecoder(body)
	d.diagnosticInfo(0)
	if d.Err() == nil {
		t.Fatal("over-deep diagnostic info must error")
	}
}

func TestBareScalarRoundTrips(t *testing.T) {
	// encodeBare/decodeBare 对称的内置类型：Variant 编一次再解回来，逐一核对载荷。
	cases := []Variant{
		{Type: TypeStatusCode, Uint: uint64(uint32(StatusBadTimeout))},
		{Type: TypeQualified, Uint: uint64(3) << 16, Str: "Temp"},
		{Type: TypeLocalized, Str: "温度"},
		{Type: TypeExtension}, // 无体扩展对象
	}
	for _, in := range cases {
		e := &encoder{}
		encodeBare(e, in)
		d := newDecoder(e.Bytes())
		got := decodeBare(d, in.Type)
		if d.Err() != nil {
			t.Fatalf("type %d: err %v", in.Type, d.Err())
		}
		if !sameBarePayload(got, in) {
			t.Fatalf("type %d: got %+v want %+v", in.Type, got, in)
		}
	}
}

// sameBarePayload 比较两个 Variant 在 encodeBare/decodeBare 对称前提下
// 应保持不变的载荷字段：类型、Str、以及数值（Uint）。
func sameBarePayload(got, want Variant) bool {
	return got.Type == want.Type && got.Str == want.Str &&
		got.Int == want.Int && got.Uint == want.Uint &&
		got.Float == want.Float && got.Bool == want.Bool &&
		got.NodeID == want.NodeID && equalBytes(got.Bytes, want.Bytes)
}

func TestEncodeBareUnknownType(t *testing.T) {
	// 未知内置类型：编码写空串（不 panic），解码报错。
	e := &encoder{}
	encodeBare(e, Variant{Type: 99})
	d := newDecoder(e.Bytes())
	_ = decodeBare(d, 99)
	if d.Err() == nil {
		t.Fatal("unknown bare type must error on decode")
	}
}

func TestDecodeBareSpecialTypes(t *testing.T) {
	// decodeBare 独有分支：GUID（跳 16 字节）、ExpandedNodeID、DiagnosticInfo。
	t.Run("GUID", func(t *testing.T) {
		// decodeBare 只吃正文（类型字节由 Variant 读走）：GUID 正文 = 16 字节。
		d := newDecoder(make([]byte, 16))
		v := decodeBare(d, TypeGUID)
		if d.Err() != nil || v.Type != TypeGUID {
			t.Fatalf("guid bare = %+v err=%v", v, d.Err())
		}
	})
	t.Run("ExpandedNodeID", func(t *testing.T) {
		e := &encoder{}
		Numeric(0, 2268).Encode(e)
		d := newDecoder(e.Bytes())
		v := decodeBare(d, TypeExpandedNode)
		// decodeBare 对 ExpandedNodeID 只跳过、不保留值。
		if d.Err() != nil || v.Type != TypeExpandedNode {
			t.Fatalf("expanded bare = %+v err=%v", v, d.Err())
		}
	})
	t.Run("DiagnosticInfo", func(t *testing.T) {
		// diagnosticInfo 正文 = 一个空掩码字节 0x00。
		d := newDecoder([]byte{0x00})
		v := decodeBare(d, TypeDiagnostic)
		if d.Err() != nil || v.Type != TypeDiagnostic {
			t.Fatalf("diagnostic bare = %+v err=%v", v, d.Err())
		}
	})
}

func TestVariantEmptyAndArrayWithDims(t *testing.T) {
	// 空掩码（Type 0）：直接返回空 Variant。
	d0 := newDecoder([]byte{0x00})
	if v := d0.Variant(); v.Type != 0 || d0.Err() != nil {
		t.Fatalf("empty variant = %+v err=%v", v, d0.Err())
	}

	// 数组 + 维度数组（掩码 0x40）。
	e := &encoder{}
	e.Byte(TypeInt32 | 0x80 | 0x40)
	e.I32(2) // 两个元素
	e.I32(10)
	e.I32(20) // 裸编码的两个 int32
	e.I32(1)  // 一个维度
	e.I32(3)  // 维度值
	d := newDecoder(e.Bytes())
	v := d.Variant()
	if d.Err() != nil {
		t.Fatalf("array dims err: %v", d.Err())
	}
	if !v.Array || len(v.Values) != 2 || v.Values[0].Int != 10 || v.Values[1].Int != 20 {
		t.Fatalf("array dims = %+v", v)
	}
}

func TestDataValueFullMasksRoundTrip(t *testing.T) {
	// 值 + 状态码 + 源时间 + 服务器时间，四个掩码一次全开。
	in := DataValue{
		Value:           &Variant{Type: TypeInt32, Int: 42},
		Status:          StatusGood,
		SourceTimestamp: time.Unix(1000, 0).UTC(),
		ServerTimestamp: time.Unix(2000, 0).UTC(),
	}
	e := &encoder{}
	in.Encode(e)
	d := newDecoder(e.Bytes())
	got := d.DataValue()
	if d.Err() != nil {
		t.Fatalf("err: %v", d.Err())
	}
	if got.Value == nil || got.Value.Int != 42 || got.Status != StatusGood ||
		!got.SourceTimestamp.Equal(in.SourceTimestamp) || !got.ServerTimestamp.Equal(in.ServerTimestamp) {
		t.Fatalf("full datavalue = %+v", got)
	}
}

func TestDataValueDecodePicoSeconds(t *testing.T) {
	// 皮秒字段（0x10 源 / 0x20 服务器）在编码侧不写，只能在解码侧构造：
	// 掩码 + 一个 U16。确认解码跳过它们而不错位。
	t.Run("source pico", func(t *testing.T) {
		d := newDecoder([]byte{0x10, 0x34, 0x12})
		v := d.DataValue()
		if d.Err() != nil {
			t.Fatalf("err: %v", d.Err())
		}
		if v.Value != nil || v.Status != 0 {
			t.Fatalf("pico-only datavalue = %+v", v)
		}
	})
	t.Run("server pico", func(t *testing.T) {
		d := newDecoder([]byte{0x20, 0x34, 0x12})
		_ = d.DataValue()
		if d.Err() != nil {
			t.Fatalf("err: %v", d.Err())
		}
	})
}
