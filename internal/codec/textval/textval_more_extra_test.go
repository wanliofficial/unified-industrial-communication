package textval

import (
	"strings"
	"testing"

	"uic/internal/model"
)

// 本文件给 textval 补两条可达但没被走到的分支：
//   - Select 把下标 `[i]` 作用在「不是数组」的值上（`a[0]` 而 a 是数字）；
//   - Decode 用一个拼错的、能解析成数值却不在已知类型表里的 dataType。
//
// 后者是纪律性守卫：拼错类型时宁可报「unknown data type」，也不能悄悄按 float 存下去，
// 否则所有比较/缩放都按错的类型走，比直接失败难排查。

// TestSelectIndexOnNonArray 覆盖 Select 里 `cur.([]any)` 失败的分支：
// 对 `{"a":1}` 取 `a[0]`，a 是数字不是数组，应报「not an array」而不是把它当数组
// 下标、再落到后面的「越界」错误（那样错误来源就被掩盖了）。
func TestSelectIndexOnNonArray(t *testing.T) {
	_, err := Select([]byte(`{"a":1}`), "a[0]")
	if err == nil {
		t.Fatal("对非数组取下标应报错")
	}
	if !strings.Contains(err.Error(), "not an array") {
		t.Fatalf("错误应指明「不是数组」而非其它, 得到 %v", err)
	}
}

// TestDecodeUnknownType 覆盖 Decode 的未知类型守卫：`nope` 能解析成数值，但不在已知
// 类型表里，应报「unknown data type」而不是按 float64 存下去。
func TestDecodeUnknownType(t *testing.T) {
	_, err := Decode([]byte("42"), model.DataType("nope"))
	if err == nil {
		t.Fatal("未知 dataType 应报错")
	}
	if !strings.Contains(err.Error(), "unknown data type") {
		t.Fatalf("错误应指明未知类型, 得到 %v", err)
	}
}
