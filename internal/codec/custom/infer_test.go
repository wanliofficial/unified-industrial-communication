package custom

import (
	"strings"
	"testing"
)

func TestParseHexFormats(t *testing.T) {
	want := []byte{0xAA, 0x01, 0x00, 0x02}
	cases := []string{
		"aa 01 00 02",
		"AA010002",
		"0xAA, 0x01, 0x00, 0x02",
		"AA-01-00-02",
		"aa:01:00:02",
		"AA_01_00_02",
		"  aa\t01\n00  02  ",
		"0xaa 0x01 0x00 0x02",
		"AA|01|00|02",
	}
	for _, in := range cases {
		got, err := ParseHex(in)
		if err != nil {
			t.Fatalf("ParseHex(%q): %v", in, err)
		}
		if len(got) != len(want) {
			t.Fatalf("ParseHex(%q) = % x, want % x", in, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("ParseHex(%q) = % x, want % x", in, got, want)
			}
		}
	}
}

func TestParseHexRejects(t *testing.T) {
	cases := []string{
		"",
		"   ",
		"aa 0",
		"aa 0g",
		"zz",
	}
	for _, in := range cases {
		if _, err := ParseHex(in); err == nil {
			t.Fatalf("ParseHex(%q) 应当失败", in)
		}
	}
}

// TestInferLengthField 用「长度只数数据字节」的一组应答验证长度推断。
func TestInferLengthField(t *testing.T) {
	frames := []Frame{
		{Name: "读 2 字", Raw: mustHex(t, "AA 01 00 02 12 34 45 DB")},
		{Name: "读 4 字", Raw: mustHex(t, "AA 01 00 04 12 34 56 78 9A BC")},
		{Name: "读 1 字", Raw: mustHex(t, "AA 01 00 01 42 33 55")},
	}
	findings := Infer(frames)

	var got *Finding
	for i := range findings {
		if findings[i].Kind == "length" && findings[i].Labels["responseLengthAt"] == "2" {
			got = &findings[i]
			break
		}
	}
	if got == nil {
		t.Fatalf("没有找到偏移 2 的长度字段，findings=%v", findings)
	}
	if got.Labels["responseLengthWidth"] != "2" {
		t.Fatalf("width = %q, want 2", got.Labels["responseLengthWidth"])
	}
	if got.Labels["responseLengthEndian"] != "be" {
		t.Fatalf("endian = %q, want be", got.Labels["responseLengthEndian"])
	}
	// 长度值只数数据字节，而帧里还有 4 字节头 + 2 字节 CRC，所以「帧长 - 长度值」= 6。
	if !strings.Contains(got.Summary, "帧长 - 6") {
		t.Fatalf("summary 里应当写明「帧长 - 6」：%s", got.Summary)
	}
	// 刻意不给 responseLengthBias：推断解的是「长度值 + N == 帧长」，
	// 配置要的是「头部之后读多少」，两者差一个 responseSkip，而 responseSkip
	// 无法从样本推断。给一个语义不同的数字比不给更贵——现场会照着粘。
	if _, ok := got.Labels["responseLengthBias"]; ok {
		t.Fatalf("不该输出 responseLengthBias（语义与配置不同）：%v", got.Labels)
	}
}

// TestInferLengthRequiresDifferentLengths 固定「所有帧等长时必须拒绝推断」。
//
// 等长时任何常量字段都能配上某个 bias 满足等式——那是重言式，报出来只会
// 误导人往一个错误的偏移上配。
func TestInferLengthRequiresDifferentLengths(t *testing.T) {
	frames := []Frame{
		{Raw: mustHex(t, "AA 01 00 02 12 34 45 DB")},
		{Raw: mustHex(t, "AA 01 00 02 56 78 11 22")},
	}
	for _, f := range Infer(frames) {
		if f.Kind == "length" && len(f.Labels) > 0 {
			t.Fatalf("等长帧不该给出长度字段配置：%v", f)
		}
	}
}

// TestInferChecksum 验证 CRC-16/MODBUS（小端摆放）能被认出来。
func TestInferChecksum(t *testing.T) {
	// 用真实 CRC 造两帧，长度不同，避免与长度推断互相干扰。
	f1 := append([]byte{0xAA, 0x01, 0x00, 0x02, 0x12, 0x34}, 0, 0)
	c1 := CRC16Modbus(f1[:len(f1)-2])
	f1[len(f1)-2] = byte(c1)
	f1[len(f1)-1] = byte(c1 >> 8)

	f2 := append([]byte{0xAA, 0x01, 0x00, 0x04, 0x12, 0x34, 0x56, 0x78}, 0, 0)
	c2 := CRC16Modbus(f2[:len(f2)-2])
	f2[len(f2)-2] = byte(c2)
	f2[len(f2)-1] = byte(c2 >> 8)

	findings := Infer([]Frame{{Raw: f1}, {Raw: f2}})
	found := false
	for _, f := range findings {
		if f.Kind == "checksum" && f.Labels["responseTrailer"] == "2" &&
			strings.Contains(f.Summary, "MODBUS") {
			found = true
		}
	}
	if !found {
		t.Fatalf("没有认出 MODBUS CRC，findings=%v", findings)
	}
}

// TestInferX25 验证 CRC-16/X-25 也能被认出来（电力规约常用）。
func TestInferX25(t *testing.T) {
	mk := func(body []byte) []byte {
		c := crc16X25(body)
		return append(append([]byte(nil), body...), byte(c), byte(c>>8))
	}
	frames := []Frame{
		{Raw: mk([]byte{0x68, 0x01, 0x02, 0x03, 0x04})},
		{Raw: mk([]byte{0x68, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06})},
	}
	found := false
	for _, f := range Infer(frames) {
		if f.Kind == "checksum" && strings.Contains(f.Summary, "X-25") {
			found = true
		}
	}
	if !found {
		t.Fatalf("没有认出 X-25 CRC")
	}
}

// TestInferPrefix 验证公共前缀，并确认它**不**冒充 responseSkip。
func TestInferPrefix(t *testing.T) {
	frames := []Frame{
		{Raw: mustHex(t, "AA 01 00 02 12 34 45 DB")},
		{Raw: mustHex(t, "AA 01 00 04 12 34 56 78 9A BC")},
	}
	findings := Infer(frames)
	var prefix *Finding
	for i := range findings {
		if findings[i].Kind == "prefix" {
			prefix = &findings[i]
			break
		}
	}
	if prefix == nil {
		t.Fatal("没有公共前缀结论")
	}
	if !strings.Contains(prefix.Summary, "3 字节") {
		t.Fatalf("前缀长度不对：%s", prefix.Summary)
	}
	if len(prefix.Labels) != 0 {
		t.Fatalf("公共前缀不该给出可直接粘贴的配置（它不等于 responseSkip）：%v", prefix.Labels)
	}
}

// TestInferEmpty 固定「没有样本时说明缺什么」，而不是给一个空结果了事。
func TestInferEmpty(t *testing.T) {
	findings := Infer(nil)
	if len(findings) != 1 || findings[0].Kind != "prefix" {
		t.Fatalf("findings = %v", findings)
	}
	if !strings.Contains(findings[0].Note, "至少") {
		t.Fatalf("note 应当说明缺什么：%s", findings[0].Note)
	}
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := ParseHex(s)
	if err != nil {
		t.Fatalf("ParseHex(%q): %v", s, err)
	}
	return b
}

// TestInferRejectsAbsurdBias 固定「bias 必须是小数」这条过滤。
//
// 4 字节字段跨越同步字时，等式仍然成立，但解出来的 bias 是 -16777209——
// 它描述的「长度」在物理上不存在。这类解在样本少时特别多，不滤掉会把真正
// 的候选淹掉，而现场没有能力分辨哪个才是对的。
func TestInferRejectsAbsurdBias(t *testing.T) {
	frames := []Frame{
		{Raw: mustHex(t, "AA 01 00 00 02 00 19 70 D1")},
		{Raw: mustHex(t, "AA 01 00 00 04 00 19 00 3C 6D 8D")},
		{Raw: mustHex(t, "AA 01 00 00 08 00 19 00 3C 00 00 00 00 D9 87")},
	}
	for _, f := range Infer(frames) {
		if f.Kind != "length" {
			continue
		}
		at := f.Labels["responseLengthAt"]
		width := f.Labels["responseLengthWidth"]
		if at == "1" && width == "4" {
			t.Fatalf("跨同步字的 4 字节候选不该出现：%v", f)
		}
	}
}

// TestInferEmitsPasteableLabels 固定「长度候选给出的三个 label 一定能直接粘」。
func TestInferEmitsPasteableLabels(t *testing.T) {
	frames := []Frame{
		{Raw: mustHex(t, "AA 01 00 02 12 34 45 DB")},
		{Raw: mustHex(t, "AA 01 00 04 12 34 56 78 9A BC")},
	}
	found := false
	for _, f := range Infer(frames) {
		if f.Kind != "length" || f.Labels["responseLengthAt"] != "2" {
			continue
		}
		found = true
		for _, k := range []string{"responseLengthAt", "responseLengthWidth", "responseLengthEndian"} {
			if f.Labels[k] == "" {
				t.Fatalf("缺 %s：%v", k, f.Labels)
			}
		}
	}
	if !found {
		t.Fatal("没有找到偏移 2 的候选")
	}
}
