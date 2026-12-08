package modbus

// 本文件补齐 modbus.go / ascii.go 的边角分支：spanWindow 的非寄存器寻址、默认长度与
// 窗口最小起点、位区上限；DecodeRead 的位路径（有效位与越界位）与寄存器内整字布尔；
// kindOfQuality 全表；EncodeWrite 的线圈布尔写/只读区/非数值拒绝；EncodeReadRegisters、
// EncodeWriteRegister、EncodeMaskWriteRegister、EncodeWriteMultipleCoils 的越界拒绝；
// DecodeRegisters 缺字节数；DecodeMaskWriteRegister 的空/错功能码/过短/OR 掩码不符；
// DecodeWriteMultipleCoils 的空/异常/错功能码/过短；ParseRequestPDU 的短写请求；
// PDUError.Error；exceptionError 的 05 可重试；RTUExpectedResponseLen 的位读短 PDU 与
// 数量越界；以及 ASCII 的超长负载与响应长度错误传播。既有测试钉了金帧、往返与主路，
// 这些防御分支此前没有逐一覆盖。

import (
	"bytes"
	"strings"
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

// coilRef 造一个位区（线圈）点位。
func coilRef(id string, off int) driver.PointRef {
	return driver.PointRef{
		ID: id, DataType: model.TypeBool, Length: 1,
		Address: model.Address{Kind: model.AddressRegister, Area: "coil", Offset: off, Length: 1, Bit: -1},
	}
}

// wantErr 断言 err 非空且 kind 正确。显式判 nil：KindOf(nil) 会回落到
// ErrInternal，光比 kind 会把「本该报错却放行」误判成通过。
func wantErr(t *testing.T, err error, want driver.ErrorKind) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %v error, got nil", want)
	}
	if k := driver.KindOf(err); k != want {
		t.Fatalf("kind = %v, want %v (err=%v)", k, want, err)
	}
}

// ---------------------------------------------------------------------------
// spanWindow 的边角
// ---------------------------------------------------------------------------

func TestSpanWindowEdges(t *testing.T) {
	// 非寄存器寻址必须拒绝。
	badKind := driver.PointRef{
		ID: "x", DataType: model.TypeUint16, Length: 1,
		Address: model.Address{Kind: model.AddressSymbol, Area: "holding", Offset: 0, Length: 1, Bit: -1},
	}
	if _, _, _, _, err := spanWindow(driver.ReadSpan{Points: []driver.PointRef{badKind}}); err == nil {
		t.Fatal("non-register kind must error")
	}
	// Length<=0 按 1 计入窗口。
	_, start, qty, _, err := spanWindow(driver.ReadSpan{Points: []driver.PointRef{ref("a", 0, 0, model.TypeUint16)}})
	if err != nil || start != 0 || qty != 1 {
		t.Fatalf("len0 span: start=%d qty=%d err=%v, want 0/1/nil", start, qty, err)
	}
	// 后一个点 offset 更小：窗口起点取最小。
	_, start, qty, _, err = spanWindow(driver.ReadSpan{Points: []driver.PointRef{
		ref("a", 5, 1, model.TypeUint16),
		ref("b", 2, 1, model.TypeUint16),
	}})
	if err != nil || start != 2 || qty != 4 {
		t.Fatalf("min-start span: start=%d qty=%d err=%v, want 2/4/nil", start, qty, err)
	}
	// 位区窗口超过 MaxReadBits。
	if _, _, _, _, err := spanWindow(driver.ReadSpan{Points: []driver.PointRef{
		coilRef("a", 0), coilRef("b", MaxReadBits),
	}}); err == nil {
		t.Fatal("bit window over MaxReadBits must error")
	}
}

// ---------------------------------------------------------------------------
// DecodeRead 的位路径与寄存器内整字布尔
// ---------------------------------------------------------------------------

func TestDecodeReadBitPath(t *testing.T) {
	c := NewCodec("d")
	span := driver.ReadSpan{Points: []driver.PointRef{coilRef("b0", 0), coilRef("b8", 8)}}
	// 只有 1 个数据字节 0x01：位 0 为真；位 8 越界。
	samples, err := c.DecodeRead(span, []byte{FCReadCoils, 1, 0x01})
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(samples) != 2 {
		t.Fatalf("samples = %d", len(samples))
	}
	if samples[0].Quality != model.QualityGood || !samples[0].Value.Bool {
		t.Fatalf("b0 = %+v, want good true", samples[0])
	}
	if samples[1].Quality != model.QualityAddressError || samples[1].Err == nil {
		t.Fatalf("b8 = %+v, want address error", samples[1])
	}
}

func TestDecodeReadBoolRegisterWholeWord(t *testing.T) {
	c := NewCodec("d")
	p := driver.PointRef{
		ID: "w", DataType: model.TypeBool, Length: 1,
		Address: model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 1, Bit: -1},
	}
	span := driver.ReadSpan{Points: []driver.PointRef{p}}
	// bit==-1：整字非零即真。
	s, err := c.DecodeRead(span, []byte{FCReadHoldingRegs, 2, 0x00, 0x01})
	if err != nil || !s[0].Value.Bool {
		t.Fatalf("nonzero word = %+v, %v, want true", s[0], err)
	}
	// 整字为零即假。
	s, err = c.DecodeRead(span, []byte{FCReadHoldingRegs, 2, 0x00, 0x00})
	if err != nil || s[0].Value.Bool {
		t.Fatalf("zero word = %+v, %v, want false", s[0], err)
	}
}

// DecodeRead 的 spanWindow 失败路径：空表达式直接退回内部错误。
func TestDecodeReadSpanError(t *testing.T) {
	if _, err := NewCodec("d").DecodeRead(driver.ReadSpan{}, []byte{0x03, 0x02, 0, 0}); err == nil {
		t.Fatal("empty span must error")
	}
}

// ---------------------------------------------------------------------------
// kindOfQuality 全表
// ---------------------------------------------------------------------------

func TestKindOfQuality(t *testing.T) {
	cases := []struct {
		q model.Quality
		k driver.ErrorKind
	}{
		{model.QualityTimeout, driver.ErrTimeout},
		{model.QualityCommError, driver.ErrDisconnected},
		{model.QualityNotConnected, driver.ErrDisconnected},
		{model.QualityAddressError, driver.ErrAddress},
		{model.QualityDisabled, driver.ErrUnsupported},
		{model.QualityBad, driver.ErrProtocol},
		{model.QualityGood, driver.ErrProtocol},
	}
	for _, c := range cases {
		if got := kindOfQuality(c.q); got != c.k {
			t.Fatalf("%s kind = %v, want %v", c.q, got, c.k)
		}
	}
}

// ---------------------------------------------------------------------------
// EncodeWrite 的布尔/只读/非数值分支
// ---------------------------------------------------------------------------

func TestEncodeWriteBoolCoil(t *testing.T) {
	c := NewCodec("d")
	mk := func(v bool) driver.WriteRequest {
		return driver.WriteRequest{
			PointID:  "c",
			Address:  model.Address{Kind: model.AddressRegister, Area: "coil", Offset: 3, Length: 1, Bit: -1},
			DataType: model.TypeBool,
			Value:    model.BoolValue(v),
		}
	}
	pdu, err := c.EncodeWrite(mk(true))
	if err != nil {
		t.Fatalf("true: %v", err)
	}
	if want := []byte{FCWriteSingleCoil, 0x00, 0x03, 0xFF, 0x00}; !bytes.Equal(pdu, want) {
		t.Fatalf("true pdu = % x, want % x", pdu, want)
	}
	pdu, err = c.EncodeWrite(mk(false))
	if err != nil {
		t.Fatalf("false: %v", err)
	}
	if want := []byte{FCWriteSingleCoil, 0x00, 0x03, 0x00, 0x00}; !bytes.Equal(pdu, want) {
		t.Fatalf("false pdu = % x, want % x", pdu, want)
	}
}

func TestEncodeWriteBoolReadOnlyArea(t *testing.T) {
	// 布尔写落到既非线圈也非保持寄存器的区（如 input/discrete）：权限错误。
	_, err := NewCodec("d").EncodeWrite(driver.WriteRequest{
		PointID:  "b",
		Address:  model.Address{Kind: model.AddressRegister, Area: "input", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeBool,
		Value:    model.BoolValue(true),
	})
	if driver.KindOf(err) != driver.ErrPermission {
		t.Fatalf("bool write to input kind = %v (%v), want permission", driver.KindOf(err), err)
	}
}

func TestEncodeWriteNonNumeric(t *testing.T) {
	_, err := NewCodec("d").EncodeWrite(driver.WriteRequest{
		PointID:  "s",
		Address:  model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeString,
		Value:    model.TextValue(model.TypeString, "x"),
	})
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("non-numeric write kind = %v (%v), want unsupported", driver.KindOf(err), err)
	}
}

// ---------------------------------------------------------------------------
// 寄存器读写与掩码写的越界/过短拒绝
// ---------------------------------------------------------------------------

func TestEncodeReadRegistersRange(t *testing.T) {
	c := NewCodec("d")
	// 显式判 nil：KindOf(nil) 会回落到 ErrInternal，光比 kind 会把「本该报错却
	// 放行」误判成通过。
	for _, off := range []int{-1, 0x10000} {
		if _, err := c.EncodeReadRegisters(off, 1); err == nil || driver.KindOf(err) != driver.ErrAddress {
			t.Fatalf("offset %d err = %v, want address", off, err)
		}
	}
	// qty 越界：错误来自数量校验（ErrInternal），用 offset=0 使去掉校验后会
	// 直接放行——否则会被「offset 越界」兜住，测不出差别。
	for _, q := range []int{0, MaxReadRegisters + 1} {
		if _, err := c.EncodeReadRegisters(0, q); err == nil || driver.KindOf(err) != driver.ErrInternal {
			t.Fatalf("qty %d err = %v, want internal", q, err)
		}
	}
}

func TestDecodeRegistersMissingByteCount(t *testing.T) {
	if _, err := NewCodec("d").DecodeRegisters([]byte{FCReadHoldingRegs}, 1); err == nil {
		t.Fatal("missing byte count must error")
	}
}

func TestDecodeRegistersByteCountMismatch(t *testing.T) {
	// qty=1 需要 2 字节数据；应答声明 byte count=4 并真的给了 4 字节：长度够、
	// 但声明的 byte count 与请求数量不符，必须走「byte count 不符」分支而不是被
	// 「截断」兜住——所以这里数据是完整的，专门观测这条校验。
	resp := []byte{FCReadHoldingRegs, 0x04, 0x12, 0x34, 0x56, 0x78}
	_, err := NewCodec("d").DecodeRegisters(resp, 1)
	if err == nil || !strings.Contains(err.Error(), "byte count") {
		t.Fatalf("byte count mismatch err = %v, want byte count", err)
	}
}

func TestEncodeWriteRegisterRange(t *testing.T) {
	for _, off := range []int{-1, 0x10000} {
		if _, err := NewCodec("d").EncodeWriteRegister(off, 0); err == nil || driver.KindOf(err) != driver.ErrAddress {
			t.Fatalf("offset %d err = %v, want address", off, err)
		}
	}
}

func TestEncodeMaskWriteRegisterRange(t *testing.T) {
	for _, off := range []int{-1, 0x10000} {
		if _, err := NewCodec("d").EncodeMaskWriteRegister(off, 0, 0); err == nil || driver.KindOf(err) != driver.ErrAddress {
			t.Fatalf("offset %d err = %v, want address", off, err)
		}
	}
}

func TestDecodeMaskWriteRegisterErrors(t *testing.T) {
	c := NewCodec("d")
	if err := c.DecodeMaskWriteRegister(0, 0, 0, nil); err == nil {
		t.Fatal("empty response must error")
	}
	if err := c.DecodeMaskWriteRegister(0, 0, 0, []byte{0x06, 0, 0, 0, 0, 0, 0}); err == nil {
		t.Fatal("wrong function echo must error")
	}
	if err := c.DecodeMaskWriteRegister(0, 0, 0, []byte{0x16, 0x00, 0x00, 0x00, 0x00}); err == nil {
		t.Fatal("short mask write response must error")
	}
	// OR 掩码不符：地址与 AND 掩码都对，只有 OR 掩码写反。
	resp := []byte{0x16, 0x12, 0x34, 0xFF, 0xFE, 0x00, 0x02}
	if err := c.DecodeMaskWriteRegister(0x1234, 0xFFFE, 0x0001, resp); err == nil {
		t.Fatal("OR mask mismatch must error")
	}
}

func TestAreaPredicates(t *testing.T) {
	for _, a := range []string{"holding", "Holding", "holding_register", "HR"} {
		if !IsHoldingArea(a) {
			t.Fatalf("IsHoldingArea(%q) = false", a)
		}
	}
	if IsHoldingArea("coil") {
		t.Fatal("IsHoldingArea(coil) = true")
	}
	for _, a := range []string{"coil", "Coils"} {
		if !IsCoilArea(a) {
			t.Fatalf("IsCoilArea(%q) = false", a)
		}
	}
	if IsCoilArea("holding") {
		t.Fatal("IsCoilArea(holding) = true")
	}
}

// ---------------------------------------------------------------------------
// FC15 写多线圈的越界与回显错误
// ---------------------------------------------------------------------------

func TestEncodeWriteMultipleCoilsRange(t *testing.T) {
	for _, off := range []int{-1, 0x10000} {
		if _, err := NewCodec("d").EncodeWriteMultipleCoils(off, []bool{true}); driver.KindOf(err) != driver.ErrAddress {
			t.Fatalf("offset %d kind = %v, want address", off, driver.KindOf(err))
		}
	}
}

func TestDecodeWriteMultipleCoilsErrors(t *testing.T) {
	c := NewCodec("d")
	if err := c.DecodeWriteMultipleCoils(0, 1, nil); err == nil {
		t.Fatal("empty response must error")
	}
	if err := c.DecodeWriteMultipleCoils(0, 1, []byte{0x8F, 0x02}); err == nil {
		t.Fatal("exception response must error")
	}
	if err := c.DecodeWriteMultipleCoils(0, 1, []byte{0x06, 0, 0, 0, 0}); err == nil {
		t.Fatal("wrong function echo must error")
	}
	if err := c.DecodeWriteMultipleCoils(0, 1, []byte{0x0F, 0, 0, 0}); err == nil {
		t.Fatal("short write response must error")
	}
}

// ---------------------------------------------------------------------------
// ParseRequestPDU 的短写请求、PDUError 文案、异常码 05 可重试
// ---------------------------------------------------------------------------

func TestParseRequestPDUShortWrites(t *testing.T) {
	for _, fc := range []byte{FCWriteSingleCoil, FCWriteSingleRegister} {
		if _, _, _, _, err := ParseRequestPDU([]byte{fc, 0, 0, 0}); err == nil {
			t.Fatalf("short single-write fc %#x must error", fc)
		}
	}
	for _, fc := range []byte{FCWriteMultipleCoils, FCWriteMultipleRegs} {
		if _, _, _, _, err := ParseRequestPDU([]byte{fc, 0, 0, 0, 0}); err == nil {
			t.Fatalf("short multi-write fc %#x must error", fc)
		}
	}
}

func TestPDUErrorText(t *testing.T) {
	e := &PDUError{FC: 0x16, Code: 3, Msg: "boom"}
	if got, want := e.Error(), "modbus: fc 0x16 exception 0x3: boom"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestExceptionAcknowledgeIsRetryable(t *testing.T) {
	// 05 Acknowledge：从站已接受、需稍后轮询，必须可重试（否则慢操作点位被永久钉坏）。
	err := exceptionError("d", []byte{0x83, 0x05})
	if driver.KindOf(err) != driver.ErrProtocol || !driver.IsRetryable(err) {
		t.Fatalf("ack exception kind=%v retryable=%v, want protocol/true",
			driver.KindOf(err), driver.IsRetryable(err))
	}
}

// ---------------------------------------------------------------------------
// RTU 位读响应的长度推导错误
// ---------------------------------------------------------------------------

func TestRTUExpectedResponseLenReadBitsErrors(t *testing.T) {
	for _, fc := range []byte{FCReadCoils, FCReadDiscreteInputs} {
		// 短 PDU（不足 5 字节）。
		if _, err := RTUExpectedResponseLen([]byte{fc, 0, 0}); err == nil {
			t.Fatalf("short fc %#x must error", fc)
		}
		// 数量为 0 越界。
		if _, err := RTUExpectedResponseLen([]byte{fc, 0, 0, 0, 0}); err == nil {
			t.Fatalf("qty 0 fc %#x must error", fc)
		}
		// 数量超过 MaxReadBits（0x0800 = 2048 > 2000）。
		if _, err := RTUExpectedResponseLen([]byte{fc, 0, 0, 0x08, 0x00}); err == nil {
			t.Fatalf("qty 2048 fc %#x must error", fc)
		}
	}
}

// ---------------------------------------------------------------------------
// ASCII 的超长负载与响应长度错误传播
// ---------------------------------------------------------------------------

func TestParseASCIIPayloadTooLong(t *testing.T) {
	// body 512 个字符（偶数、合法十六进制）超过 asciiMaxHex(510)，必须在解码前拒绝。
	long := ":" + strings.Repeat("0", 512) + "\r\n"
	if _, _, err := ParseASCII([]byte(long)); err == nil {
		t.Fatal("payload above asciiMaxHex must be rejected")
	}
}

func TestASCIIExpectedResponseLenError(t *testing.T) {
	if _, err := ASCIIExpectedResponseLen(nil); err == nil {
		t.Fatal("empty request must propagate error")
	}
}
