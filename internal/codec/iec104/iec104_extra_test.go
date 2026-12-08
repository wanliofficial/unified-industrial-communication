package iec104

// 本文件补齐 UName 的名称查询全表与未知兜底。既有测试用 UName 拼错误信息，
// 但没有正向钉住每个功能码的可读名，也没有覆盖未知功能码的兜底格式。

import "testing"

func TestUNameAll(t *testing.T) {
	cases := []struct {
		fn   byte
		want string
	}{
		{UStartAct, "STARTDT act"},
		{UStartCon, "STARTDT con"},
		{UStopAct, "STOPDT act"},
		{UStopCon, "STOPDT con"},
		{UTestAct, "TESTFR act"},
		{UTestCon, "TESTFR con"},
	}
	for _, c := range cases {
		if got := UName(c.fn); got != c.want {
			t.Fatalf("UName(%#02x) = %q, want %q", c.fn, got, c.want)
		}
	}
	// 未知功能码：十六进制兜底（日志里要能看出具体值）。
	if got := UName(0x03); got != "U(0x03)" {
		t.Fatalf("UName(0x03) = %q, want %q", got, "U(0x03)")
	}
	if got := UName(0xFF); got != "U(0xFF)" {
		t.Fatalf("UName(0xFF) = %q, want %q", got, "U(0xFF)")
	}
}
