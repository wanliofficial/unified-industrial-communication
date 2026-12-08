package knx

// 本文件补齐组地址/物理地址解析的拒绝分支：原始数值写法的解析失败与 0、
// 两级/三级形式的非数字部件、主组/中间组/子组越界、空部件、十六进制解析失败。
// 这些路径都是「地址写错时当场报错，而不是悄悄读到一个无关对象」的闸门。

import (
	"strings"
	"testing"
)

func TestParseGroupAddressRawBranches(t *testing.T) {
	// 原始数值写法里的非数字。
	if _, err := ParseGroupAddress("abc"); err == nil || !strings.Contains(err.Error(), "group address") {
		t.Fatalf("raw non-numeric: %v", err)
	}
	// 原始 0 不是合法组地址。
	if _, err := ParseGroupAddress("0"); err == nil || !strings.Contains(err.Error(), "not a valid") {
		t.Fatalf("raw zero: %v", err)
	}
	// 0x 前缀的原始十六进制可用。
	g, err := ParseGroupAddress("0x0A03")
	if err != nil || uint16(g) != 0x0A03 {
		t.Fatalf("raw hex: %+v %v", g, err)
	}
}

func TestParseGroupAddressTwoLevelBranches(t *testing.T) {
	// 主组非数字。
	if _, err := ParseGroupAddress("x/5"); err == nil {
		t.Fatal("two-level non-numeric main must fail")
	}
	// 子组非数字。
	if _, err := ParseGroupAddress("1/x"); err == nil {
		t.Fatal("two-level non-numeric sub must fail")
	}
	// 主组越界（两级形式主组仍限 0..31）。
	if _, err := ParseGroupAddress("32/5"); err == nil || !strings.Contains(err.Error(), "main group") {
		t.Fatalf("two-level main > 31: %v", err)
	}
	// 主组 0 且子组 0 不是合法地址。
	if _, err := ParseGroupAddress("0/0"); err == nil {
		t.Fatal("0/0 must fail")
	}
}

func TestParseGroupAddressThreeLevelBranches(t *testing.T) {
	// 中间组非数字。
	if _, err := ParseGroupAddress("1/x/5"); err == nil {
		t.Fatal("three-level non-numeric middle must fail")
	}
	// 子组非数字。
	if _, err := ParseGroupAddress("1/2/x"); err == nil {
		t.Fatal("three-level non-numeric sub must fail")
	}
}

func TestParseIndividualAddressRawBranches(t *testing.T) {
	// 原始写法里的非数字。
	if _, err := ParseIndividualAddress("abc"); err == nil {
		t.Fatal("raw non-numeric must fail")
	}
	// 原始值越界（> 16 位）。
	if _, err := ParseIndividualAddress("65536"); err == nil || !strings.Contains(err.Error(), "exceeds 16 bits") {
		t.Fatalf("raw overflow: %v", err)
	}
}

func TestParseIndividualAddressBranches(t *testing.T) {
	// 部件非数字。
	if _, err := ParseIndividualAddress("1.x.5"); err == nil {
		t.Fatal("non-numeric part must fail")
	}
	// 两级形式两个字段都必须 0..255。
	if _, err := ParseIndividualAddress("256.1"); err == nil || !strings.Contains(err.Error(), "both fields") {
		t.Fatalf("two-field overflow: %v", err)
	}
	// 空部件（连续分隔符）。
	if _, err := ParseIndividualAddress("1..5"); err == nil || !strings.Contains(err.Error(), "empty number") {
		t.Fatalf("empty part: %v", err)
	}
	// 四级形式不是合法物理地址。
	if _, err := ParseIndividualAddress("1.2.3.4"); err == nil {
		t.Fatal("four-part individual address must fail")
	}
}

// TestParseUintBranches parseUint 的各进制/错误分支（通过组地址原始写法间接触达）。
func TestParseUintBranches(t *testing.T) {
	// base=0 下既不是 0x 前缀、又解析失败的写法。
	if _, err := ParseGroupAddress("12ab"); err == nil || !strings.Contains(err.Error(), "use 0x for hex") {
		t.Fatalf("base-0 non-hex: %v", err)
	}
	// 0x 前缀但十六进制体非法。
	if _, err := ParseGroupAddress("0xZZ"); err == nil || !strings.Contains(err.Error(), "not a hex number") {
		t.Fatalf("bad hex body: %v", err)
	}
	// 空部件（三段里缺一段）。
	if _, err := ParseGroupAddress("1//2"); err == nil {
		t.Fatal("empty group part must fail")
	}
}
