package iec60870

// 本文件补齐 names.go 的覆盖：CauseName 全表（含各召唤组的组偏移与未知兜底），
// 以及 TypeFromName 的十进制编号分支（越界/未知编号）。

import "testing"

// TestCauseNameFullTable 逐条钉死传送原因的中文名，包括组召唤的偏移换算。
func TestCauseNameFullTable(t *testing.T) {
	cases := map[byte]string{
		CausePeriodic:          "周期",
		CauseBackground:        "背景扫描",
		CauseSpontaneous:       "突发",
		CauseInitialized:       "初始化",
		CauseRequest:           "请求",
		CauseActivation:        "激活",
		CauseActivationCon:     "激活确认",
		CauseDeactivation:      "停止激活",
		CauseDeactivationCon:   "停止激活确认",
		CauseActivationTerm:    "激活终止",
		CauseInterrogated:      "响应站召唤",
		CauseUnknownType:       "未知类型标识",
		CauseUnknownCause:      "未知传送原因",
		CauseUnknownCommonAddr: "未知公共地址",
		CauseUnknownIOA:        "未知信息对象地址",
		// 组召唤：CauseGroup1=21 对应第 1 组，绝对上限 36 对应第 16 组（召唤组共 16 组）。
		CauseGroup1:      "响应第 1 组召唤",
		CauseGroup1 + 1:  "响应第 2 组召唤",
		CauseGroup1 + 15: "响应第 16 组召唤",
	}
	for c, want := range cases {
		if got := CauseName(c); got != want {
			t.Fatalf("CauseName(%d) = %q, want %q", c, got, want)
		}
	}
	// 组召唤之外的未知原因走「原因(%d)」兜底，不返回空串。
	if got := CauseName(60); got != "原因(60)" {
		t.Fatalf("CauseName(60) = %q, want 原因(60)", got)
	}
	if got := CauseName(0); got != "原因(0)" {
		t.Fatalf("CauseName(0) = %q, want 原因(0)", got)
	}
}

// TestTypeFromNameDecimal TypeFromName 的十进制分支：0..255 内已知编号命中，
// 未知编号、负数、越界编号一律拒绝。
func TestTypeFromNameDecimal(t *testing.T) {
	// 已知十进制编号。
	if id, ok := TypeFromName("1"); !ok || id != TypeSinglePoint {
		t.Fatalf("TypeFromName(\"1\") = %d/%v", id, ok)
	}
	if id, ok := TypeFromName("50"); !ok || id != TypeSetpointFloat {
		t.Fatalf("TypeFromName(\"50\") = %d/%v", id, ok)
	}
	// 前后空白被 trim 后按十进制解析。
	if id, ok := TypeFromName("  13 "); !ok || id != TypeMeasuredFloat {
		t.Fatalf("TypeFromName(\"  13 \") = %d/%v", id, ok)
	}
	// 0..255 内但类型未实现的编号。
	if _, ok := TypeFromName("2"); ok {
		t.Fatal("Type 2 is not implemented, must fail")
	}
	// 负数与越界。
	for _, bad := range []string{"-1", "256", "300"} {
		if _, ok := TypeFromName(bad); ok {
			t.Fatalf("TypeFromName(%q) must fail", bad)
		}
	}
}
