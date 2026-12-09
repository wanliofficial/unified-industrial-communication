package toledo

import (
	"strings"
	"testing"
)

// 本文件给 toledo 包补「数值段」的边角路径与收帧诊断方法。
//
// 既有测试钉住了三段式正常帧、掩码、双单位与连续帧，但数值段还有三类少见的
// 输入没有走到：其一，数值大到超出 float64 范围（仪表错位/噪声拼出的超长数字）；
// 其二，数值前不带 +/- 符号（部分装置省略正号）；其三，掩码占位里没有符号字符。
// 另外收帧层的 Buffered 诊断方法没有调用点。这里逐条补齐。
//
// 全部通过公开的 Parse / Reader 接口触发，不直接改内部状态。

// TestParseFloatRangeError 覆盖「数值段超出 float64 范围」：
// parseValue 里 strconv.ParseFloat 返回 ErrRange，Parse 应把这一帧判为错误，
// 而不是把 +Inf 悄悄当成有效重量交给上层。
func TestParseFloatRangeError(t *testing.T) {
	huge := "ST,GS,+" + strings.Repeat("9", 400) + "kg\r\n"
	if _, err := Parse([]byte(huge)); err == nil {
		t.Fatal("超范围数值应报错，而不是当成 +Inf 重量")
	}
}

// TestParseUnsignedValueSignsPositive 覆盖「数值前不带显式符号」：
// signOf 扫到第一个数字就返回 +1（line 277-279）。
func TestParseUnsignedValueSignsPositive(t *testing.T) {
	r, err := Parse([]byte("ST,GS,149.0kg\r\n"))
	if err != nil {
		t.Fatalf("无符号正数帧不应报错: %v", err)
	}
	if r.Sign != 1 {
		t.Fatalf("无显式符号应按正处理, Sign=%d", r.Sign)
	}
	if r.Weight != 149.0 {
		t.Fatalf("Weight=%v, 应为 149.0", r.Weight)
	}
}

// TestParseMaskedNoSignToken 覆盖「掩码占位里没有任何符号/数字/小数点」：
// signOf 扫完全部字节都没命中，走到末尾的默认 +1（line 281）。
func TestParseMaskedNoSignToken(t *testing.T) {
	r, err := Parse([]byte("ST,GS,MASK\r\n"))
	if err != nil {
		t.Fatalf("无符号掩码帧不应报错: %v", err)
	}
	if !r.Masked {
		t.Fatal("无数字的数值段应判为掩码")
	}
	if r.Sign != 1 {
		t.Fatalf("无符号字符时默认应为 +1, Sign=%d", r.Sign)
	}
}

// TestReaderBufferedReportsLeftover 覆盖 Reader.Buffered：
// 新建的 Reader 没有未消费字节，Buffered 应为 0；取走一帧后也不应残留。
func TestReaderBufferedReportsLeftover(t *testing.T) {
	r := NewReader(&fakeStream{buf: []byte("ST,GS,+00149.0kg\r\n")})
	if got := r.Buffered(); got != 0 {
		t.Fatalf("新建 Reader 的 Buffered() = %d, 应为 0", got)
	}
	if _, err := r.Next(); err != nil {
		t.Fatalf("Next: %v", err)
	}
	if got := r.Buffered(); got != 0 {
		t.Fatalf("取走一帧后 Buffered() = %d, 应为 0", got)
	}
}
