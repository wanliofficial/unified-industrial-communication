package knx

// 本文件补齐 cEMI 链路层此前没覆盖的分支：BuildLData 的消息码/长度拒绝、
// BuildLDataCon 的「确认有错」位、ParseLData 的过短与零对象、ConfirmationError
// 对非 con 帧返回 false、DecodeGroupValue 的 1 位成功路径与未知 APCI 拒绝。

import (
	"encoding/hex"
	"testing"
)

func TestBuildLDataRejects(t *testing.T) {
	src, _ := ParseIndividualAddress("1.1.1")
	g, _ := ParseGroupAddress("1/2/3")
	// 非法消息码。
	if _, err := BuildLData(0x99, uint16(src), uint16(g), true, APCIGroupValueWrite, nil, false); err == nil {
		t.Fatal("unsupported message code must be rejected")
	}
	// 数据域超过标准帧上限（maxAPDU-2 = 13 字节）。
	if _, err := BuildLData(MsgLDataReq, uint16(src), uint16(g), true, APCIGroupValueWrite, make([]byte, 14), false); err == nil {
		t.Fatal("oversized APDU must be rejected")
	}
	// 13 字节恰好落在上限，应当成功（边界）。
	if _, err := BuildLData(MsgLDataReq, uint16(src), uint16(g), true, APCIGroupValueWrite, make([]byte, 13), false); err != nil {
		t.Fatalf("13-byte APDU at the limit must build: %v", err)
	}
}

func TestBuildLDataConErrorBit(t *testing.T) {
	src, _ := ParseIndividualAddress("1.1.1")
	g, _ := ParseGroupAddress("1/2/3")
	// 确认有错：控制字段 1 的 bit0 置位，其余与正常 con 一致。
	raw, err := BuildLDataCon(uint16(src), uint16(g), true, APCIGroupValueWrite, nil, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if raw[0] != MsgLDataCon {
		t.Fatalf("msg code = %02X, want L_Data.con", raw[0])
	}
	if raw[2]&ctrl1Error == 0 {
		t.Fatalf("confirmation-error bit not set: ctrl1=%02X", raw[2])
	}
	// 正常确认：bit0 不置位。
	ok, err := BuildLDataCon(uint16(src), uint16(g), true, APCIGroupValueWrite, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if ok[2]&ctrl1Error != 0 {
		t.Fatalf("error bit must be clear on a normal confirmation: ctrl1=%02X", ok[2])
	}
	// ConfirmationError 只对 con 帧有意义。
	if !(LData{MsgCode: MsgLDataCon, Control1: ctrl1Error}.ConfirmationError()) {
		t.Fatal("con frame with error bit must report ConfirmationError")
	}
	if (LData{MsgCode: MsgLDataCon, Control1: 0}.ConfirmationError()) {
		t.Fatal("con frame without error bit must not report ConfirmationError")
	}
	if (LData{MsgCode: MsgLDataInd, Control1: ctrl1Error}.ConfirmationError()) {
		t.Fatal("ind frame must never report ConfirmationError")
	}
}

func TestParseLDataTooShort(t *testing.T) {
	if _, err := ParseLData([]byte{MsgLDataInd}); err == nil {
		t.Fatal("1-byte frame must be rejected as too short")
	}
	if _, err := ParseLData(nil); err == nil {
		t.Fatal("empty frame must be rejected as too short")
	}
}

func TestDecodeGroupValueOneBitAndUnknown(t *testing.T) {
	d1, _ := ParseDPT("1.001")
	// 1 位 DPT：值从 APCI 字节的 bit0 取，不读数据域。
	p, err := DecodeGroupValue(LData{APCI: APCIGroupValueWrite, Bit: true}, d1)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Bit || len(p.Data) != 0 {
		t.Fatalf("1-bit payload = %+v", p)
	}
	p, err = DecodeGroupValue(LData{APCI: APCIGroupValueResponse, Bit: false}, d1)
	if err != nil || p.Bit {
		t.Fatalf("1-bit false payload = %+v %v", p, err)
	}
	// 未知 APCI（非组值服务）必须拒绝，而不是猜一个值。
	if _, err := DecodeGroupValue(LData{APCI: 0x1234}, d1); err == nil {
		t.Fatal("unknown APCI must be rejected")
	}
}

// TestBuildLDataConRoundTrip 确认 con 帧能被 ParseLData 取回且确认位正确。
func TestBuildLDataConRoundTrip(t *testing.T) {
	src, _ := ParseIndividualAddress("1.0.250")
	g, _ := ParseGroupAddress("1/1/45")
	raw, err := BuildLDataCon(uint16(src), uint16(g), true, APCIGroupValueWrite, []byte{0x01}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseLData(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !m.ConfirmationError() {
		t.Fatal("parsed con frame must carry the confirmation-error bit")
	}
	if hex.EncodeToString(raw[:1]) != "2e" {
		t.Fatalf("con msg code = %X", raw[0])
	}
}

// TestBuildLDataConPropagatesBuildError BuildLDataCon 必须把底层 BuildLData 的
// 错误（如数据域超长）原样包装返回，而不是吞掉。
func TestBuildLDataConPropagatesBuildError(t *testing.T) {
	src, _ := ParseIndividualAddress("1.1.1")
	g, _ := ParseGroupAddress("1/2/3")
	if _, err := BuildLDataCon(uint16(src), uint16(g), true, APCIGroupValueWrite, make([]byte, 14), false, false); err == nil {
		t.Fatal("oversized data must make BuildLDataCon fail")
	}
}
