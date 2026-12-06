package keyence

import (
	"strings"
	"testing"
)

// 变异体：每一条都是「看起来像合法帧、其实该被拒绝」的输入。编解码层必须
// 在组帧前/解析时拦下它们，而不是让坏帧发上线、或把坏应答解出个看似合理
// 的值。

func TestMutationReadCount(t *testing.T) {
	// 个数为 0、负数、非数字都要拒绝。
	for _, frame := range []string{
		"RDS DM200.S 0\r",
		"RDS DM200.S -1\r",
		"RDS DM200.S abc\r",
		"RD DM200.S 3\r", // RD 不接受个数
	} {
		if _, err := ParseRequest([]byte(frame)); err == nil {
			t.Errorf("ParseRequest(%q) should fail", frame)
		}
	}
	// 超格式上限：.S 16 位最多 256 点，257 拒。
	if _, err := ParseRequest([]byte("RDS DM200.S 257\r")); err == nil {
		t.Error("RDS with 257 points (.S) should fail")
	}
	// 32 位格式最多 128 点。
	if _, err := ParseRequest([]byte("RDS DM200.L 129\r")); err == nil {
		t.Error("RDS with 129 points (.L) should fail")
	}
}

func TestMutationReadOutOfRange(t *testing.T) {
	// DM 上界 32767，32768 越界。
	if _, err := ParseRequest([]byte("RDS DM32768 1\r")); err == nil {
		t.Error("DM32768 should be out of range")
	}
	// 继电器位号 16 不存在（00..15）。
	if _, err := ParseRequest([]byte("RDS R1016 1\r")); err == nil {
		t.Error("relay bit 16 should be rejected")
	}
}

func TestMutationUnknownDeviceAndFormat(t *testing.T) {
	for _, frame := range []string{
		"RDS XX200 1\r",   // 未知区码
		"RDS DM200.X 1\r", // 未知格式
		"RDS DM 1\r",      // 无编号
	} {
		if _, err := ParseRequest([]byte(frame)); err == nil {
			t.Errorf("ParseRequest(%q) should fail", frame)
		}
	}
}

func TestMutationWriteCountMismatch(t *testing.T) {
	// 声明 3 个值却只给了 2 个。
	if _, err := ParseRequest([]byte("WRS DM200.S 3 +1 +2\r")); err == nil {
		t.Error("WRS count/value mismatch should fail")
	}
	// 声明 2 个却给了 3 个。
	if _, err := ParseRequest([]byte("WRS DM200.S 2 +1 +2 +3\r")); err == nil {
		t.Error("WRS extra values should fail")
	}
	// 值越界：.U 只到 65535。
	if _, err := ParseRequest([]byte("WR DM200.U 70000\r")); err == nil {
		t.Error("WR .U 70000 should fail")
	}
	// 位值非法。
	if _, err := ParseRequest([]byte("WR R100 2\r")); err == nil {
		t.Error("bit write with 2 should fail")
	}
}

func TestMutationForceOnWordDevice(t *testing.T) {
	// ST/RS 只对继电器有效，对字元件应拒绝。
	if _, err := ParseRequest([]byte("ST DM200\r")); err == nil {
		t.Error("ST on a word device should fail")
	}
	if _, err := ParseRequest([]byte("RS DM200\r")); err == nil {
		t.Error("RS on a word device should fail")
	}
}

func TestMutationUnknownCommand(t *testing.T) {
	if _, err := ParseRequest([]byte("ZZ DM200\r")); err == nil {
		t.Error("unknown command should fail")
	}
}

func TestMutationEmptyResponse(t *testing.T) {
	if _, err := ParseResponse([]byte("\r\n")); err == nil {
		t.Error("empty response should fail")
	}
}

// 异常应答只认两位 E0..E6；像 .H 值 "E0E1" 这种 4 字符不应被当成错误码。
func TestResponseErrorVsData(t *testing.T) {
	// 4 位十六进制值 "E0E1" 是正常数据，不是错误。
	resp, err := ParseResponse([]byte("E0E1\r\n"))
	if err != nil {
		t.Fatalf("ParseResponse(E0E1): %v", err)
	}
	if !resp.OK {
		t.Errorf("E0E1 should be data, not error; got Err=%s", resp.Err)
	}
	// 两位 "E0" 才是错误。
	resp, _ = ParseResponse([]byte("E0\r\n"))
	if resp.OK || resp.Err != ErrDeviceRange {
		t.Errorf("E0 should be error, got OK=%v Err=%s", resp.OK, resp.Err)
	}
	// E3 未定义但仍按错误码解析（Defined()=false）。
	resp, _ = ParseResponse([]byte("E3\r\n"))
	if resp.OK {
		t.Error("E3 should be parsed as an (undefined) error, not data")
	}
	if resp.Err.Defined() {
		t.Error("E3 should be undefined")
	}
}

// 读数据个数与请求不符时由驱动层校验（编解码层只保证按格式拆干净）。
func TestDecodeValuesWidths(t *testing.T) {
	vals, err := DecodeValues(FormatH, "00FF ABC0")
	if err != nil {
		t.Fatalf("DecodeValues(.H): %v", err)
	}
	if len(vals) != 2 || vals[0] != 0x00FF || vals[1] != 0xABC0 {
		t.Fatalf("got %v, want [255 43968]", vals)
	}
}

// FormatValue 的边界：越界要报错而不是静默截断。
func TestFormatValueRange(t *testing.T) {
	for _, c := range []struct {
		f Format
		v int64
	}{
		{FormatU, 65536},
		{FormatU, -1},
		{FormatS, 32768},
		{FormatS, -32769},
		{FormatH, 0x10000},
		{FormatNone, 2},
	} {
		if _, err := FormatValue(c.f, c.v); err == nil {
			t.Errorf("FormatValue(%q,%d) should fail", string(c.f), c.v)
		}
	}
}

// 错误信息里应带「哪个设备串/格式」这类可定位信息，而不是一句 strconv 失败。
func TestParseDeviceErrorContext(t *testing.T) {
	_, _, _, _, err := parseDevice("DM200.Q")
	if err == nil || !strings.Contains(err.Error(), "format") {
		t.Errorf("error should mention format, got %v", err)
	}
}
