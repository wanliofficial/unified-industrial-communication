package opcua

import (
	"errors"
	"testing"
	"time"

	"uic/internal/model"
)

// 第二批补测：把覆盖率推进到接近 100%。这里主要覆盖
//   - 解码器「错误发生后再读」的短路分支；
//   - DecodeSecureMessage 的报文头/尺寸/类型错误与 EncodedService；
//   - 各响应里「非空 diagnosticInfos 数组」的解码循环（服务端可主动返回诊断）；
//   - NodeID 的 ByteString 编解码与 ExpandedNodeID 的提前失败；
//   - StatusCode.Text 全表、encodeBare/decodeBare 的 DateTime/NodeID/ByteString/
//     DataValue/Variant 分支；
//   - value.go 的剩余类型转换分支。

// ---------------------------------------------------------------------------
// buffer
// ---------------------------------------------------------------------------

func TestBufferReadAfterErrorShortCircuits(t *testing.T) {
	// 第一次读失败后，后续 take 直接返回 nil（d.err != nil 短路）。
	d := newDecoder(nil)
	_ = d.Byte() // 失败，置 ErrShort
	_ = d.U32()  // take 进入 d.err != nil 分支
	if !errors.Is(d.Err(), ErrShort) {
		t.Fatalf("err = %v", d.Err())
	}
}

func TestEncoderBoolFalse(t *testing.T) {
	e := &encoder{}
	e.Bool(false)
	if got := e.Bytes(); len(got) != 1 || got[0] != 0 {
		t.Fatalf("bool(false) = % x", got)
	}
}

func TestDecodeArrayLenAfterError(t *testing.T) {
	// 空缓冲：I32 失败，decodeArrayLen 在 d.err != nil 分支返回 0。
	d := newDecoder(nil)
	if n := d.decodeArrayLen(10); n != 0 {
		t.Fatalf("len = %d", n)
	}
	if d.Err() == nil {
		t.Fatal("expected error")
	}
}

// ---------------------------------------------------------------------------
// nodeid
// ---------------------------------------------------------------------------

func TestParseNodeIDBadHead(t *testing.T) {
	// head 带 `;` 但不是 ns=/nsu=：明确报错。
	if _, err := ParseNodeID("foo;bar"); err == nil {
		t.Fatal("bad head must error")
	}
	// g= 里的 GUID 非法：错误向上传播。
	if _, err := ParseNodeID("ns=2;g=not-a-guid"); err == nil {
		t.Fatal("bad guid must error")
	}
}

func TestNodeIDByteStringEncodeDecode(t *testing.T) {
	// ByteString NodeId 的编码（0x05）与解码（0x05）往返，线序逐字节核对。
	n := NodeID{Kind: NodeIDByteString, Namespace: 2, Text: "AAEC"} // base64({0,1,2})
	e := &encoder{}
	n.Encode(e)
	want := []byte{0x05, 0x02, 0x00, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01, 0x02}
	if !equalBytes(e.Bytes(), want) {
		t.Fatalf("bytestring encode = % x, want % x", e.Bytes(), want)
	}
	d := newDecoder(e.Bytes())
	got := d.NodeID()
	if got.Kind != NodeIDByteString || got.Namespace != 2 || got.Text != "AAEC" || d.Err() != nil {
		t.Fatalf("bytestring decode = %+v err=%v", got, d.Err())
	}
}

func TestExpandedNodeIDEarlyFailures(t *testing.T) {
	// 已带错误：直接返回零值。
	d := newDecoder(nil)
	d.fail(ErrShort)
	if got := d.ExpandedNodeID(); got.NodeID.Kind != NodeIDNull {
		t.Fatalf("with prior err = %+v", got)
	}

	// 空缓冲：Remaining()<1，报 ErrShort。
	d2 := newDecoder(nil)
	if got := d2.ExpandedNodeID(); got.NodeID.Kind != NodeIDNull {
		t.Fatalf("empty = %+v", got)
	}
	if !errors.Is(d2.Err(), ErrShort) {
		t.Fatalf("empty err = %v", d2.Err())
	}
}

// ---------------------------------------------------------------------------
// messages：安全报文头/服务包装/会话响应/诊断循环
// ---------------------------------------------------------------------------

func TestDecodeSecureHeaderBadSize(t *testing.T) {
	// 12 字节头但 Size=5（<12）：报错。
	raw := []byte{'M', 'S', 'G', ChunkFinal}
	raw = append(raw, le32(5)...)
	raw = append(raw, le32(0)...)
	if _, err := DecodeSecureHeader(raw); err == nil {
		t.Fatal("undersized secure header must error")
	}
	// Size 超过 64MB。
	big := []byte{'M', 'S', 'G', ChunkFinal}
	big = append(big, le32(64<<20+1)...)
	big = append(big, le32(0)...)
	if _, err := DecodeSecureHeader(big); err == nil {
		t.Fatal("oversized secure header must error")
	}
}

func TestDecodeSecureMessageErrors(t *testing.T) {
	// 头解析失败。
	if _, err := DecodeSecureMessage([]byte{1, 2, 3}); err == nil {
		t.Fatal("short message must error")
	}

	// 头声明的 Size 大于实际长度。
	valid := EncodeSecureMessage(MsgMessage, 1, 1, SequenceHeader{Number: 1, RequestID: 1}, 451, []byte{1})
	if _, err := DecodeSecureMessage(valid[:len(valid)-1]); !errors.Is(err, ErrShort) {
		t.Fatalf("size mismatch err = %v, want ErrShort", err)
	}

	// 未知报文类型。
	unknown := []byte{'X', 'Y', 'Z', ChunkFinal}
	unknown = append(unknown, le32(12)...)
	unknown = append(unknown, le32(0)...)
	if _, err := DecodeSecureMessage(unknown); err == nil {
		t.Fatal("unknown message type must error")
	}

	// 正文截断：MSG 只给了 TokenID，没有 SequenceHeader/ExtensionObject。
	short := []byte{'M', 'S', 'G', ChunkFinal}
	short = append(short, le32(16)...) // 12 头 + 4 TokenID
	short = append(short, le32(0)...)
	short = append(short, le32(0)...) // TokenID
	if _, err := DecodeSecureMessage(short); err == nil {
		t.Fatal("truncated body must error")
	}
}

func TestEncodedServiceRoundTrip(t *testing.T) {
	// EncodedService 只产出服务体（ExtensionObject），不含报文头。
	b := EncodedService(451, []byte{1, 2, 3})
	d := newDecoder(b)
	x := d.ExtensionObject()
	if d.Err() != nil {
		t.Fatalf("err: %v", d.Err())
	}
	if x.TypeID.ID != 451 || x.Encoding != 0x01 || !equalBytes(x.Body, []byte{1, 2, 3}) {
		t.Fatalf("encoded service = %+v", x)
	}
}

func TestCreateSessionResponseWithCertsRoundTrip(t *testing.T) {
	// 带端点和软件证书，覆盖 Encode/Decode 的两个数组循环。
	in := CreateSessionResponse{
		Header:                testRespHeader(),
		SessionID:             Numeric(1, 100),
		AuthenticationToken:   Numeric(1, 200),
		RevisedSessionTimeout: 1200000,
		ServerNonce:           []byte{1, 2, 3},
		ServerCertificate:     []byte{4, 5},
		ServerEndpoints: []EndpointDescription{
			{EndpointURL: "opc.tcp://plc:4840", SecurityMode: SecurityModeNone, SecurityPolicyURI: PolicyNone, TransportProfileURI: TransportBinary},
		},
		ServerSoftwareCertificates: []SignedSoftwareCertificate{
			{CertificateData: []byte{0xAA}, Signature: []byte{0xBB}},
		},
		ServerSignature:       SignatureData{Algorithm: PolicyNone, Signature: []byte{0xCC}},
		MaxRequestMessageSize: 0x10000,
	}
	got, err := DecodeCreateSessionResponse(in.Encode())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.SessionID != in.SessionID || got.AuthenticationToken != in.AuthenticationToken ||
		got.RevisedSessionTimeout != 1200000 || got.MaxRequestMessageSize != 0x10000 {
		t.Fatalf("session response = %+v", got)
	}
	if len(got.ServerEndpoints) != 1 || len(got.ServerSoftwareCertificates) != 1 {
		t.Fatalf("endpoints=%d certs=%d", len(got.ServerEndpoints), len(got.ServerSoftwareCertificates))
	}
	if len(got.ServerSoftwareCertificates[0].CertificateData) != 1 ||
		len(got.ServerSignature.Signature) != 1 {
		t.Fatalf("certs/signature = %+v %+v", got.ServerSoftwareCertificates, got.ServerSignature)
	}
}

// injectEmptyDiagnostic 把响应尾部「诊断数组长度 = -1」改成 1，并追加一条空诊断。
// 本实现的编码器总是写 0 条诊断，但真实服务端可以主动返回；手工构造一条能
// 确认解码器正确跳过而不错位。
func injectEmptyDiagnostic(b []byte) []byte {
	out := append([]byte(nil), b...)
	off := len(out) - 4
	out[off], out[off+1], out[off+2], out[off+3] = 1, 0, 0, 0
	return append(out, 0x00)
}

func TestResponseDiagnosticLoops(t *testing.T) {
	t.Run("ActivateSessionResponse", func(t *testing.T) {
		in := ActivateSessionResponse{Header: testRespHeader(), Results: []StatusCode{StatusGood}}
		if _, err := DecodeActivateSessionResponse(injectEmptyDiagnostic(in.Encode())); err != nil {
			t.Fatalf("err: %v", err)
		}
	})
	t.Run("ReadResponse", func(t *testing.T) {
		in := ReadResponse{Header: testRespHeader(), Values: []DataValue{{Status: StatusGood}}}
		if _, err := DecodeReadResponse(injectEmptyDiagnostic(in.Encode())); err != nil {
			t.Fatalf("err: %v", err)
		}
	})
	t.Run("WriteResponse", func(t *testing.T) {
		in := WriteResponse{Header: testRespHeader(), Results: []StatusCode{StatusGood}}
		if _, err := DecodeWriteResponse(injectEmptyDiagnostic(in.Encode())); err != nil {
			t.Fatalf("err: %v", err)
		}
	})
	t.Run("BrowseResponse", func(t *testing.T) {
		in := BrowseResponse{Header: testRespHeader(), Results: []BrowseResult{{Status: StatusGood}}}
		if _, err := DecodeBrowseResponse(injectEmptyDiagnostic(in.Encode())); err != nil {
			t.Fatalf("err: %v", err)
		}
	})
}

// ---------------------------------------------------------------------------
// subscription：诊断循环与通知分派
// ---------------------------------------------------------------------------

func TestSubscriptionDiagnosticLoops(t *testing.T) {
	t.Run("CreateMonitoredItemsResponse", func(t *testing.T) {
		in := CreateMonitoredItemsResponse{Header: testRespHeader(), Results: []MonitoredItemCreateResult{{StatusCode: StatusGood}}}
		if _, err := DecodeCreateMonitoredItemsResponse(injectEmptyDiagnostic(in.Encode())); err != nil {
			t.Fatalf("err: %v", err)
		}
	})
	t.Run("DeleteMonitoredItemsResponse", func(t *testing.T) {
		in := DeleteMonitoredItemsResponse{Header: testRespHeader(), Results: []StatusCode{StatusGood}}
		if _, err := DecodeDeleteMonitoredItemsResponse(injectEmptyDiagnostic(in.Encode())); err != nil {
			t.Fatalf("err: %v", err)
		}
	})
	t.Run("SetPublishingModeResponse", func(t *testing.T) {
		in := SetPublishingModeResponse{Header: testRespHeader(), Results: []StatusCode{StatusGood}}
		if _, err := DecodeSetPublishingModeResponse(injectEmptyDiagnostic(in.Encode())); err != nil {
			t.Fatalf("err: %v", err)
		}
	})
	t.Run("DeleteSubscriptionsResponse", func(t *testing.T) {
		in := DeleteSubscriptionsResponse{Header: testRespHeader(), Results: []StatusCode{StatusGood}}
		if _, err := DecodeDeleteSubscriptionsResponse(injectEmptyDiagnostic(in.Encode())); err != nil {
			t.Fatalf("err: %v", err)
		}
	})
	t.Run("DataChangeNotification", func(t *testing.T) {
		in := DataChangeNotification{MonitoredItems: []MonitoredItemNotification{{ClientHandle: 1}}}
		if _, err := DecodeDataChangeNotification(injectEmptyDiagnostic(in.Encode())); err != nil {
			t.Fatalf("err: %v", err)
		}
	})
	t.Run("PublishResponse", func(t *testing.T) {
		in := PublishResponse{Header: testRespHeader(), SubscriptionID: 1, Results: []StatusCode{StatusGood}}
		if _, err := DecodePublishResponse(injectEmptyDiagnostic(in.Encode())); err != nil {
			t.Fatalf("err: %v", err)
		}
	})
}

func TestDecodeNotificationDataStatusChange(t *testing.T) {
	// 订阅状态变化通知：DecodeNotificationData 必须分派到 status change。
	x := NewExtensionObject(ExtStatusChangeNotification, StatusChangeNotification{Status: StatusBadTimeout}.Encode())
	dc, sc, err := DecodeNotificationData(x)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if dc != nil || sc == nil || sc.Status != StatusBadTimeout {
		t.Fatalf("got dc=%v sc=%+v", dc, sc)
	}
}

func TestDecodeNotificationDataDecodeErrors(t *testing.T) {
	// 数据变化体畸形：错误必须被包装并返回。
	if _, _, err := DecodeNotificationData(NewExtensionObject(ExtDataChangeNotification, []byte{0xFF, 0xFF, 0xFF, 0xFF})); err == nil {
		t.Fatal("malformed data change must error")
	}
	// 状态变化体畸形（不足 4 字节的状态码）。
	if _, _, err := DecodeNotificationData(NewExtensionObject(ExtStatusChangeNotification, []byte{1})); err == nil {
		t.Fatal("malformed status change must error")
	}
}

// ---------------------------------------------------------------------------
// types：Text 全表 / encodeBare / decodeBare
// ---------------------------------------------------------------------------

func TestStatusCodeTextFullTable(t *testing.T) {
	cases := map[StatusCode]string{
		StatusGood:                      "Good",
		StatusGoodClamped:               "GoodClamped",
		StatusUncertain:                 "Uncertain",
		StatusBadUnexpectedError:        "BadUnexpectedError",
		StatusBadInternalError:          "BadInternalError",
		StatusBadCommunicationError:     "BadCommunicationError",
		StatusBadTimeout:                "BadTimeout",
		StatusBadServiceUnsupported:     "BadServiceUnsupported",
		StatusBadSecurityChecks:         "BadSecurityChecksFailed",
		StatusBadUserAccessDenied:       "BadUserAccessDenied",
		StatusBadSecureChannelID:        "BadSecureChannelIdInvalid",
		StatusBadSessionIDInvalid:       "BadSessionIdInvalid",
		StatusBadSessionClosed:          "BadSessionClosed",
		StatusBadNothingToDo:            "BadNothingToDo",
		StatusBadTooManyOperations:      "BadTooManyOperations",
		StatusBadNoCommunication:        "BadNoCommunication",
		StatusBadWaitingForData:         "BadWaitingForInitialData",
		StatusBadNodeIDInvalid:          "BadNodeIdInvalid",
		StatusBadNodeIDUnknown:          "BadNodeIdUnknown",
		StatusBadAttributeInvalid:       "BadAttributeIdInvalid",
		StatusBadNotReadable:            "BadNotReadable",
		StatusBadNotWritable:            "BadNotWritable",
		StatusBadOutOfRange:             "BadOutOfRange",
		StatusBadTypeMismatch:           "BadTypeMismatch",
		StatusBadTooManySubscriptions:   "BadTooManySubscriptions",
		StatusBadTooManyMonitoredItems:  "BadTooManyMonitoredItems",
		StatusBadNotConnected:           "BadNotConnected",
		StatusBadNoData:                 "BadNoData",
		StatusBadNoSubscription:         "BadNoSubscription",
		StatusBadSequenceNumberUnknown:  "BadSequenceNumberUnknown",
		StatusBadSubscriptionIDInvalid:  "BadSubscriptionIdInvalid",
		StatusBadMonitoredItemIDInvalid: "BadMonitoredItemIdInvalid",
	}
	for s, want := range cases {
		if got := s.Text(); got != want {
			t.Fatalf("%#x: Text() = %q, want %q", uint32(s), got, want)
		}
	}
}

func TestEncodeBareDateTimeAndNodeID(t *testing.T) {
	// DateTime 与 NodeID 变体的编解码往返（encodeBare/decodeBare 对应分支）。
	tm := time.Unix(1700000000, 0).UTC()
	for _, in := range []Variant{
		{Type: TypeDateTime, Time: tm},
		{Type: TypeNodeID, NodeID: Numeric(2, 3001)},
		{Type: TypeByteString, Bytes: []byte{1, 2, 3}},
	} {
		e := &encoder{}
		encodeBare(e, in)
		d := newDecoder(e.Bytes())
		got := decodeBare(d, in.Type)
		if d.Err() != nil {
			t.Fatalf("type %d: err %v", in.Type, d.Err())
		}
		switch in.Type {
		case TypeDateTime:
			if !got.Time.Equal(tm) {
				t.Fatalf("datetime = %v want %v", got.Time, tm)
			}
		case TypeNodeID:
			if got.NodeID != Numeric(2, 3001) {
				t.Fatalf("nodeid = %+v", got.NodeID)
			}
		case TypeByteString:
			if !equalBytes(got.Bytes, in.Bytes) {
				t.Fatalf("bytestring = %v", got.Bytes)
			}
		}
	}
}

func TestDecodeBareNestedDataValueAndVariant(t *testing.T) {
	// decodeBare 的 DataValue / Variant 分支：通过外层 Variant() 分派。
	t.Run("DataValue", func(t *testing.T) {
		// 外层掩码 = TypeDataValue，内层 DataValue 掩码 0x00（空）。
		d := newDecoder([]byte{TypeDataValue, 0x00})
		v := d.Variant()
		if d.Err() != nil || v.Type != TypeDataValue {
			t.Fatalf("datavalue bare = %+v err=%v", v, d.Err())
		}
	})
	t.Run("Variant", func(t *testing.T) {
		// 外层掩码 = TypeVariant，内层 Variant 掩码 0x00（空）。
		d := newDecoder([]byte{TypeVariant, 0x00})
		v := d.Variant()
		if d.Err() != nil || v.Type != 0 {
			t.Fatalf("nested variant = %+v err=%v", v, d.Err())
		}
	})
}

// ---------------------------------------------------------------------------
// value.go 剩余分支
// ---------------------------------------------------------------------------

func TestDecodeValueUnsupportedVariantType(t *testing.T) {
	// PlatformType 不认的类型（GUID）：必须报错。
	if _, err := DecodeValue(Variant{Type: TypeGUID}, ""); err == nil {
		t.Fatal("GUID variant must be unsupported")
	}
}

func TestDecodeValueBoolFromNonNumeric(t *testing.T) {
	// 字符串想解成布尔：variantNumber 报错并向上传播。
	if _, err := DecodeValue(Variant{Type: TypeString, Str: "x"}, model.TypeBool); err == nil {
		t.Fatal("string -> bool must error")
	}
}

func TestDecodeValueDateTimeZeroAndFloatToString(t *testing.T) {
	// 零 DateTime 转字符串得到空串（109-110）。
	v, err := DecodeValue(Variant{Type: TypeDateTime}, model.TypeString)
	if err != nil || v.Text != "" {
		t.Fatalf("zero datetime -> string = %q err=%v", v.Text, err)
	}
	// 浮点转字符串走 FormatFloat 兜底（124）。
	vf, err := DecodeValue(Variant{Type: TypeFloat, Float: 1.5}, model.TypeString)
	if err != nil || vf.Text != "1.5" {
		t.Fatalf("float -> string = %q err=%v", vf.Text, err)
	}
}

func TestCheckRangeNonNumericTypeReturnsNil(t *testing.T) {
	// checkRange 对不在数值分支里的类型直接放行（防御性兜底）。
	if err := checkRange(model.TypeBool, 1); err != nil {
		t.Fatalf("bool -> %v", err)
	}
}

func TestEncodeValueBcdRejected(t *testing.T) {
	// BCD 没有对应 OPC UA 类型：VariantType 报错并向上传播。
	if _, err := EncodeValue(model.TypeBCD16, model.NumValue(model.TypeBCD16, 1)); err == nil {
		t.Fatal("BCD16 must be rejected")
	}
}

func TestQualityOfTypeMismatch(t *testing.T) {
	// 类型不匹配归 address_error（配置错），与驱动侧一致。
	if got := QualityOf(StatusBadTypeMismatch); got != model.QualityAddressError {
		t.Fatalf("type mismatch -> %s, want AddressError", got)
	}
}
