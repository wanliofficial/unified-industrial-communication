package sparkplug

// 本文件补齐 sparkplug.go 的边角分支：DataType.String 的附加类型名（UInt64/Text/
// UUID/DataSet/File/Template）、writer.str 对空串的省略、Metric.validate 的
// UInt 非 uint64 / Float 非 float32 拒绝与 default 分支放行、metric 编码的时间戳
// 字段、parseFields 的 fixed64/长度 varint 截断、decodeMetric 的解析错误/别名与
// 时间戳字段/PropertySet 解码错误/boolean 类型不符、decodeProperties 的解析错误/
// 键多于值/内层值与类型不符、valueForInt/valueForLong 的直调分支。
//
// 复用 sparkplug_test.go 里手拼 protobuf 的辅助（pbMetric/pbVarint/pbBytes/…）。

import (
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// DataType.String 全表
// ---------------------------------------------------------------------------

func TestDataTypeStringAll(t *testing.T) {
	want := map[DataType]string{
		TypeUnknown:  "Unknown",
		TypeInt8:     "Int8",
		TypeInt16:    "Int16",
		TypeInt32:    "Int32",
		TypeInt64:    "Int64",
		TypeUInt8:    "UInt8",
		TypeUInt16:   "UInt16",
		TypeUInt32:   "UInt32",
		TypeUInt64:   "UInt64",
		TypeFloat:    "Float",
		TypeDouble:   "Double",
		TypeBoolean:  "Boolean",
		TypeString:   "String",
		TypeDateTime: "DateTime",
		TypeText:     "Text",
		TypeUUID:     "UUID",
		TypeDataSet:  "DataSet",
		TypeBytes:    "Bytes",
		TypeFile:     "File",
		TypeTemplate: "Template",
	}
	for dt, w := range want {
		if got := dt.String(); got != w {
			t.Fatalf("DataType(%d).String() = %q, want %q", uint32(dt), got, w)
		}
	}
}

// ---------------------------------------------------------------------------
// writer.str 空串省略
// ---------------------------------------------------------------------------

func TestWriterStrOmitsEmpty(t *testing.T) {
	var w writer
	w.str(1, "")
	if len(w.b) != 0 {
		t.Fatalf("empty string wrote bytes: % X", w.b)
	}
	// 同一 writer 写非空串必须落字节（对照组，确保不是「什么都没写」）。
	w.str(1, "v")
	if len(w.b) == 0 {
		t.Fatal("non-empty string wrote nothing")
	}
}

// ---------------------------------------------------------------------------
// Metric.validate 补充分支
// ---------------------------------------------------------------------------

func TestValidateMoreEdges(t *testing.T) {
	// UInt8 但值不是 uint64：类型不符必须拒绝。
	if err := (Metric{Name: "x", DataType: TypeUInt8, Value: int64(1)}).validate(); err == nil {
		t.Fatal("UInt8 with int64 must be rejected")
	}
	// Float 但值不是 float32。
	if err := (Metric{Name: "x", DataType: TypeFloat, Value: int64(1)}).validate(); err == nil {
		t.Fatal("Float with int64 must be rejected")
	}
	// default 分支：DataType 不在显式清单（UUID）但值是合法标量，应放行。
	if err := (Metric{Name: "x", DataType: TypeUUID, Value: int64(1)}).validate(); err != nil {
		t.Fatalf("UUID with int64 should pass default branch: %v", err)
	}
}

// ---------------------------------------------------------------------------
// metric 编码的时间戳字段（字段 3）
// ---------------------------------------------------------------------------

func TestEncodeMetricTimestamp(t *testing.T) {
	ts := time.UnixMilli(1234567890).UTC()
	raw, err := Payload{Metrics: []Metric{{
		Name: "x", DataType: TypeInt16, Value: int64(1), Timestamp: ts,
	}}}.Encode()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	got, err := Decode(raw)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got.Metrics) != 1 || !got.Metrics[0].Timestamp.Equal(ts) {
		t.Fatalf("timestamp = %v, want %v", got.Metrics[0].Timestamp, ts)
	}
}

// ---------------------------------------------------------------------------
// parseFields 的截断
// ---------------------------------------------------------------------------

func TestParseFieldsTruncations(t *testing.T) {
	// fixed64 线类型但负载不足 8 字节。
	f64 := append(pbTag(1, wireFixed64), 0x00, 0x00, 0x00)
	if _, err := parseFields(f64); err == nil {
		t.Fatal("truncated fixed64 must error")
	}
	// bytes 线类型但长度 varint 截断（0x80 表示还有后续）。
	// 断言具体文案：去掉该守卫后，残留的 0x80 会被下一轮的「truncated field key」
	// 兜住，光判 err!=nil 测不出区别。
	b := append(pbTag(1, wireBytes), 0x80)
	if _, err := parseFields(b); err == nil || !strings.Contains(err.Error(), "truncated length in field") {
		t.Fatalf("truncated length varint err = %v", err)
	}
}

// ---------------------------------------------------------------------------
// decodeMetric 补充分支
// ---------------------------------------------------------------------------

func TestDecodeMetricParseError(t *testing.T) {
	if _, err := decodeMetric([]byte{0x80}); err == nil {
		t.Fatal("truncated metric key must error")
	}
}

func TestDecodeMetricAliasAndTimestamp(t *testing.T) {
	raw := pbMetric(
		pbVarint(2, 42),   // alias
		pbVarint(3, 1000), // timestamp
		pbType(TypeUnknown),
	)
	m, err := decodeMetric(raw)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if m.Alias != 42 {
		t.Fatalf("alias = %d, want 42", m.Alias)
	}
	if m.Timestamp.UnixMilli() != 1000 {
		t.Fatalf("timestamp = %d, want 1000", m.Timestamp.UnixMilli())
	}
}

func TestDecodeMetricPropertyDecodeError(t *testing.T) {
	raw := pbMetric(
		pbName("x"),
		pbType(TypeInt16),
		pbBytes(9, []byte{0x80}), // 畸形 PropertySet
		pbVarint(10, 1),
	)
	if _, err := decodeMetric(raw); err == nil {
		t.Fatal("malformed property set must error")
	}
}

func TestDecodeMetricBooleanTypeMismatch(t *testing.T) {
	raw := pbMetric(
		pbName("x"),
		pbType(TypeString), // 声明 String 却带 boolean_value
		pbVarint(14, 1),
	)
	if _, err := decodeMetric(raw); err == nil {
		t.Fatal("String datatype with boolean_value must error")
	}
}

// ---------------------------------------------------------------------------
// decodeProperties 补充分支
// ---------------------------------------------------------------------------

func TestDecodePropertiesParseError(t *testing.T) {
	if _, err := decodeProperties([]byte{0x80}); err == nil {
		t.Fatal("truncated property set key must error")
	}
}

func TestDecodePropertiesMoreKeysThanValues(t *testing.T) {
	// 两个键、一个值：多出来的键必须被忽略（break），不能越界。
	// 值是一个带 string_value（字段 8）的 PropertyValue。
	ps := append(pbBytes(1, []byte("a")), pbBytes(1, []byte("b"))...)
	ps = append(ps, pbBytes(2, pbBytes(8, []byte("v1")))...)
	props, err := decodeProperties(ps)
	if err != nil {
		t.Fatalf("decode properties: %v", err)
	}
	if len(props) != 1 {
		t.Fatalf("props = %d, want 1 (second key has no value)", len(props))
	}
}

func TestDecodePropertiesInnerParseError(t *testing.T) {
	// 一个键 + 一个内容畸形的 PropertyValue。
	ps := append(pbBytes(1, []byte("a")), pbBytes(2, []byte{0x80})...)
	if _, err := decodeProperties(ps); err == nil {
		t.Fatal("malformed property value must error")
	}
}

// ---------------------------------------------------------------------------
// valueForInt / valueForLong 直调分支（解码路径拒收的组合也要专门测）
// ---------------------------------------------------------------------------

func TestValueForIntEdges(t *testing.T) {
	if v := valueForInt(TypeInt64, 5); v != int64(5) {
		t.Fatalf("Int64 = %v", v)
	}
	if v := valueForInt(TypeUInt64, 5); v != uint64(5) {
		t.Fatalf("UInt64 = %v", v)
	}
	// default 兜底：非整数声明（Float）也回 int64。
	if v := valueForInt(TypeFloat, 5); v != int64(5) {
		t.Fatalf("default = %v", v)
	}
}

func TestValueForLongEdges(t *testing.T) {
	// Int8/16/32 走 long_value：按 int64 返回（解码侧会先拒绝，这里直调覆盖）。
	if v := valueForLong(TypeInt8, 5); v != int64(5) {
		t.Fatalf("Int8 = %v", v)
	}
	// default 兜底：非整数声明回 uint64。
	if v := valueForLong(TypeFloat, 5); v != uint64(5) {
		t.Fatalf("default = %v", v)
	}
}
