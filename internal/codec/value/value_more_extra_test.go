package value

import (
	"testing"

	"uic/internal/model"
)

// 本文件给 value 补两条可达但没被走到的分支：
//   - Decode 的「不支持的 dataType」守卫（零宽类型 TypeBool 能走到，不会先被长度检查拦下）；
//   - decodeBCD 的非法半字节校验——注意既有 TestInvalidBCDIsRejected 用单字节 0x1A
//     其实先在长度检查（BCD16 需 2 字节）就失败了，根本没进到 decodeBCD，
//     这里用 2 字节把非法半字节真正送到校验处。

// TestDecodeUnsupportedType 覆盖 Decode 末尾的 unsupported dataType 守卫。
// TypeBool 的宽度是 0，能通过长度检查落到 switch，而 Decode 不处理 bool，应报错。
func TestDecodeUnsupportedType(t *testing.T) {
	if _, err := Decode([]byte{}, model.TypeBool, ""); err == nil {
		t.Fatal("Decode 不支持的 dataType（bool）应报错，而不是返回空值")
	}
}

// TestDecodeInvalidBCDDigit 覆盖 decodeBCD 的非法半字节：高/低半字节大于 9。
// 用 2 字节满足 BCD16 的宽度，让 0x1A 真正进到逐位校验。
func TestDecodeInvalidBCDDigit(t *testing.T) {
	if _, err := Decode([]byte{0x1A, 0x00}, model.TypeBCD16, ""); err == nil {
		t.Fatal("非法 BCD 半字节应被拒绝")
	}
	// 低半字节非法同样要拒绝（0xA1 的高位合法、低位非法）。
	if _, err := Decode([]byte{0xA1, 0x00}, model.TypeBCD16, ""); err == nil {
		t.Fatal("非法 BCD 半字节应被拒绝")
	}
}
