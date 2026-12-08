package snmp

// 本文件补齐 value.go 里 type-name/String 表、encodeValue/parseValue 的各类型分支
// 与错误路径，以及 ErrorStatus 映射的边界。既有测试钉了金帧与往返，但类型枚举
// 的每一种取值、越界与非法组合没有逐一走一遍——而这些正是「一个 varbind 解成
// 什么类型」的唯一裁决点。

import (
	"strings"
	"testing"

	"uic/internal/driver"
)

func TestTypeNameAll(t *testing.T) {
	cases := []struct {
		typ  Type
		want string
	}{
		{TypeInteger, "INTEGER"},
		{TypeOctetString, "OCTET STRING"},
		{TypeNull, "NULL"},
		{TypeOID, "OID"},
		{TypeIPAddress, "IpAddress"},
		{TypeCounter32, "Counter32"},
		{TypeGauge32, "Gauge32"},
		{TypeTimeTicks, "TimeTicks"},
		{TypeOpaque, "Opaque"},
		{TypeCounter64, "Counter64"},
		{TypeNoSuchObject, "noSuchObject"},
		{TypeNoSuchInstance, "noSuchInstance"},
		{TypeEndOfMibView, "endOfMibView"},
	}
	for _, c := range cases {
		if got := c.typ.String(); got != c.want {
			t.Fatalf("Type(0x%02X).String() = %q, want %q", byte(c.typ), got, c.want)
		}
	}
	// 未知标签回落到十六进制形式。
	if got := Type(0x77).String(); got != "type(0x77)" {
		t.Fatalf("unknown type name = %q", got)
	}
}

func TestTypeIsException(t *testing.T) {
	for _, e := range []Type{TypeNoSuchObject, TypeNoSuchInstance, TypeEndOfMibView} {
		if !e.IsException() {
			t.Fatalf("%s must be an exception", e)
		}
	}
	for _, v := range []Type{TypeInteger, TypeNull, TypeCounter32} {
		if v.IsException() {
			t.Fatalf("%s must not be an exception", v)
		}
	}
}

func TestValueStringAllTypes(t *testing.T) {
	cases := []struct {
		v    Value
		want string
	}{
		{Integer(-42), "-42"},
		{Unsigned(TypeCounter32, 7), "7"},
		{Unsigned(TypeTimeTicks, 0), "0"},
		{String("rt-01"), "rt-01"},
		{Octets([]byte{0x00, 0xFF}), "0x00ff"},
		{OIDValue(MustParseOID("1.3.6.1")), "1.3.6.1"},
		{IP([]byte{10, 0, 0, 1}), "10.0.0.1"},
		{Null(), ""},
		{Exception(TypeEndOfMibView), "endOfMibView"},
	}
	for _, c := range cases {
		if got := c.v.String(); got != c.want {
			t.Fatalf("%s.String() = %q, want %q", c.v.Type, got, c.want)
		}
	}
	// Opaque 走 OCTET STRING 分支：可打印则原文，否则十六进制。
	if got := (Value{Type: TypeOpaque, Bytes: []byte("hi")}).String(); got != "hi" {
		t.Fatalf("printable opaque = %q", got)
	}
	if got := (Value{Type: TypeOpaque, Bytes: []byte{0x01, 0x02}}).String(); got != "0x0102" {
		t.Fatalf("binary opaque = %q", got)
	}
	// 未分配类型（带字节）走最后的十六进制兜底。
	if got := (Value{Type: Type(0x77), Bytes: []byte{0xAB, 0xCD}}).String(); got != "0xabcd" {
		t.Fatalf("fallback string = %q", got)
	}
	// 未分配类型（无字节）走兜底但为空。
	if got := (Value{Type: Type(0x77)}).String(); got != "0x" {
		t.Fatalf("fallback empty string = %q", got)
	}
}

// TestEncodeValueRoundTrip 对每一种可编码的值类型做 encode→parse 往返。
func TestEncodeValueRoundTrip(t *testing.T) {
	oid := MustParseOID("1.3.6.1.2.1.1.1.0")
	cases := []Value{
		Integer(-123456),
		String("hello"),
		Null(),
		OIDValue(oid),
		IP([]byte{192, 168, 1, 1}),
		Unsigned(TypeCounter32, 0x80000000),
		Unsigned(TypeGauge32, 42),
		Unsigned(TypeTimeTicks, 999),
		Unsigned(TypeCounter64, 1234567890123),
		Exception(TypeNoSuchObject),
		Exception(TypeNoSuchInstance),
		Exception(TypeEndOfMibView),
	}
	for _, v := range cases {
		raw, err := encodeValue(v)
		if err != nil {
			t.Fatalf("encode %s: %v", v.Type, err)
		}
		// 编码出的首字节必须等于类型标签（TLV 的 tag）。
		if raw[0] != byte(v.Type) {
			t.Fatalf("encode %s: tag = 0x%02X, want 0x%02X", v.Type, raw[0], byte(v.Type))
		}
		back, err := parseValue(raw[0], raw[2:])
		if err != nil {
			t.Fatalf("parse %s: %v", v.Type, err)
		}
		if back.Type != v.Type {
			t.Fatalf("round trip type = %s, want %s", back.Type, v.Type)
		}
		switch v.Type {
		case TypeInteger:
			if back.Int != v.Int {
				t.Fatalf("int round trip = %d, want %d", back.Int, v.Int)
			}
		case TypeCounter32, TypeGauge32, TypeTimeTicks, TypeCounter64:
			if back.Uint != v.Uint {
				t.Fatalf("uint round trip = %d, want %d", back.Uint, v.Uint)
			}
		case TypeOctetString, TypeOpaque:
			if string(back.Bytes) != string(v.Bytes) {
				t.Fatalf("bytes round trip = % x, want % x", back.Bytes, v.Bytes)
			}
		case TypeOID:
			if back.OID.Compare(v.OID) != 0 {
				t.Fatalf("oid round trip = %s, want %s", back.OID, v.OID)
			}
		case TypeIPAddress:
			if string(back.Bytes) != string(v.Bytes) {
				t.Fatalf("ip round trip = % x, want % x", back.Bytes, v.Bytes)
			}
		}
	}
}

func TestEncodeValueErrors(t *testing.T) {
	// IpAddress 必须 4 字节。
	if _, err := encodeValue(IP([]byte{1, 2, 3})); err == nil {
		t.Fatal("3-byte IpAddress must fail")
	}
	// 32 位无符号越界。
	if _, err := encodeValue(Unsigned(TypeCounter32, 0x100000000)); err == nil ||
		!strings.Contains(err.Error(), "overflows 32 bits") {
		t.Fatalf("Counter32 overflow err = %v", err)
	}
	// Gauge32 / TimeTicks 同样卡 32 位。
	if _, err := encodeValue(Unsigned(TypeGauge32, 0x100000000)); err == nil {
		t.Fatal("Gauge32 overflow must fail")
	}
	if _, err := encodeValue(Unsigned(TypeTimeTicks, 0x100000000)); err == nil {
		t.Fatal("TimeTicks overflow must fail")
	}
	// Counter64 允许 64 位，不卡 32 位。
	if _, err := encodeValue(Unsigned(TypeCounter64, 0xFFFFFFFFFFFFFFFF)); err != nil {
		t.Fatalf("Counter64 max must encode: %v", err)
	}
	// 未分配的应用标签（0x47）不能编码。
	if _, err := encodeValue(Value{Type: Type(0x47)}); err == nil {
		t.Fatal("unknown value type must fail")
	}
	// OID 值必须校验通过：一个非法 OID（单弧）编码时被拒。
	if _, err := encodeValue(OIDValue(OID{1})); err == nil {
		t.Fatal("invalid OID value must fail to encode")
	}
}

func TestParseValueErrors(t *testing.T) {
	// NULL 必须无内容。
	if _, err := parseValue(byte(TypeNull), []byte{0x00}); err == nil {
		t.Fatal("NULL with content must fail")
	}
	// IpAddress 必须 4 字节。
	if _, err := parseValue(byte(TypeIPAddress), []byte{1, 2, 3}); err == nil {
		t.Fatal("3-byte IpAddress must fail")
	}
	// 32 位无符号越界（>0xFFFFFFFF）。
	if _, err := parseValue(byte(TypeCounter32), []byte{0x01, 0x00, 0x00, 0x00, 0x00}); err == nil {
		t.Fatal("Counter32 >32 bits must fail")
	}
	if _, err := parseValue(byte(TypeTimeTicks), []byte{0x01, 0x00, 0x00, 0x00, 0x00}); err == nil {
		t.Fatal("TimeTicks >32 bits must fail")
	}
	// Gauge32 越界同样拒绝。
	if _, err := parseValue(byte(TypeGauge32), []byte{0x01, 0x00, 0x00, 0x00, 0x00}); err == nil {
		t.Fatal("Gauge32 >32 bits must fail")
	}
	// Counter64 接受全 64 位。
	if v, err := parseValue(byte(TypeCounter64), []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}); err != nil ||
		v.Uint != 0xFFFFFFFFFFFFFFFF {
		t.Fatalf("Counter64 max = %+v %v", v, err)
	}
	// 异常标记必须无内容。
	for _, e := range []Type{TypeNoSuchObject, TypeNoSuchInstance, TypeEndOfMibView} {
		if _, err := parseValue(byte(e), []byte{0x00}); err == nil {
			t.Fatalf("%s with content must fail", e)
		}
	}
	// 未分配标签。
	if _, err := parseValue(0x47, []byte{0x2a}); err == nil {
		t.Fatal("tag 0x47 must be rejected")
	}
}

func TestParseValueIntegerDecode(t *testing.T) {
	// 负整数：补码还原。
	v, err := parseValue(byte(TypeInteger), []byte{0xFF})
	if err != nil || v.Int != -1 {
		t.Fatalf("INTEGER ff = %d %v", v.Int, err)
	}
	// 空整数拒绝（既有 decodeInt 已卡）。
	if _, err := parseValue(byte(TypeInteger), nil); err == nil {
		t.Fatal("empty INTEGER must fail")
	}
	// 过长整数拒绝。
	if _, err := parseValue(byte(TypeInteger), make([]byte, 9)); err == nil {
		t.Fatal("9-byte INTEGER must fail")
	}
}

func TestParseValueDecodeErrors(t *testing.T) {
	// OID 值解码失败：内容为空。
	if _, err := parseValue(byte(TypeOID), nil); err == nil {
		t.Fatal("empty OID content must fail")
	}
	// 32 位无符号解码失败：空内容。
	if _, err := parseValue(byte(TypeCounter32), nil); err == nil {
		t.Fatal("empty Counter32 must fail")
	}
	// 32 位无符号解码失败：过长（>9 字节）。
	if _, err := parseValue(byte(TypeGauge32), make([]byte, 10)); err == nil {
		t.Fatal("10-byte Gauge32 must fail")
	}
	// Counter64 解码失败：过长。
	if _, err := parseValue(byte(TypeCounter64), make([]byte, 10)); err == nil {
		t.Fatal("10-byte Counter64 must fail")
	}
	// NULL 带内容。
	if _, err := parseValue(byte(TypeNull), []byte{0x00}); err == nil {
		t.Fatal("NULL with content must fail")
	}
	// IpAddress 长度不符。
	if _, err := parseValue(byte(TypeIPAddress), []byte{1, 2, 3}); err == nil {
		t.Fatal("3-byte IpAddress must fail")
	}
	// 异常标记带内容。
	for _, e := range []Type{TypeNoSuchObject, TypeNoSuchInstance, TypeEndOfMibView} {
		if _, err := parseValue(byte(e), []byte{0x00}); err == nil {
			t.Fatalf("%s with content must fail", e)
		}
	}
}

func TestParseErrorStatusAndZeroOID(t *testing.T) {
	// ParseErrorStatus 是恒等映射（便于日志）。
	if ParseErrorStatus(7) != ErrWrongType {
		t.Fatal("ParseErrorStatus must map the number to the enum")
	}
	// IsZeroOID：只有恰好 0.0 是 GetBulk 占位。
	if !MustParseOID("0.0").IsZero() {
		t.Fatal("0.0 must be the zero OID")
	}
	for _, s := range []string{"0.0.0", "1.3", "0.1"} {
		if MustParseOID(s).IsZero() {
			t.Fatalf("%s must not be the zero OID", s)
		}
	}
}

// TestErrorStatusStringFull 逐条钉住 v2c 追加的错误码文案。
func TestErrorStatusStringFull(t *testing.T) {
	cases := map[ErrorStatus]string{
		ErrNoError:             "noError",
		ErrTooBig:              "tooBig",
		ErrNoSuchName:          "noSuchName",
		ErrBadValue:            "badValue",
		ErrReadOnly:            "readOnly",
		ErrGenErr:              "genErr",
		ErrNoAccess:            "noAccess",
		ErrWrongType:           "wrongType",
		ErrWrongLength:         "wrongLength",
		ErrWrongEncoding:       "wrongEncoding",
		ErrWrongValue:          "wrongValue",
		ErrNoCreation:          "noCreation",
		ErrInconsistentValue:   "inconsistentValue",
		ErrResourceUnavailable: "resourceUnavailable",
		ErrCommitFailed:        "commitFailed",
		ErrUndoFailed:          "undoFailed",
		ErrAuthorizationError:  "authorizationError",
		ErrNotWritable:         "notWritable",
		ErrInconsistentName:    "inconsistentName",
	}
	for st, want := range cases {
		if got := st.String(); got != want {
			t.Fatalf("%d.String() = %q, want %q", int(st), got, want)
		}
	}
	// 未知状态码回落到 status(N)。
	if got := (ErrorStatus(200)).String(); got != "status(200)" {
		t.Fatalf("unknown status string = %q", got)
	}
}

func TestErrorStatusStringAndKindEdges(t *testing.T) {
	// ErrNoError → "" 分类（没有错误）。ErrorKind 是字符串类型，直接比较。
	if ErrNoError.Kind() != "" {
		t.Fatalf("ErrNoError kind = %q", ErrNoError.Kind())
	}
	// ErrResourceUnavailable 单独映射到权限类（与 CommitFailed 不同）。
	if ErrResourceUnavailable.Kind() != driver.ErrPermission {
		t.Fatalf("ErrResourceUnavailable kind = %q", ErrResourceUnavailable.Kind())
	}
	// 未知状态码回落到 protocol（可重试）。
	if (ErrorStatus(99)).Kind() != driver.ErrProtocol {
		t.Fatalf("unknown status kind = %q", (ErrorStatus(99)).Kind())
	}
	// Unknown 状态码既不是 temporary。
	if (ErrorStatus(99)).Temporary() {
		t.Fatal("unknown status must not be temporary")
	}
	// ParseErrorStatus 越界不 panic（恒等）。
	_ = ParseErrorStatus(200)
}

func TestExceptionKind(t *testing.T) {
	for _, e := range []Type{TypeNoSuchObject, TypeNoSuchInstance, TypeEndOfMibView} {
		if e.ExceptionKind() != driver.ErrAddress {
			t.Fatalf("%s ExceptionKind = %q, want address", e, e.ExceptionKind())
		}
	}
}
