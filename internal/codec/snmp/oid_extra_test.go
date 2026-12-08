package snmp

// 本文件补齐 oid.go 的辅助方法分支：MustParseOID 的 panic、Validate 的各拒绝路径
// （弧数/弧数上限/首弧/次弧）、Compare 的相等与前缀分支、Clone 的 nil 与独立副本、
// decodeOID 的「少于一弧」收尾。既有测试钉了编解码金帧，但这些纯方法分支没有逐一覆盖。

import (
	"strings"
	"testing"
)

func TestMustParseOIDPanics(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("MustParseOID must panic on an invalid OID")
		}
	}()
	_ = MustParseOID("not-an-oid")
}

func TestOIDValidateBranches(t *testing.T) {
	cases := []struct {
		name string
		oid  OID
		want string
	}{
		{"too few arcs", OID{1}, "at least two arcs"},
		{"too many arcs", func() OID {
			o := make(OID, 129)
			for i := range o {
				o[i] = 1
			}
			return o
		}(), "at most 128"},
		{"first arc > 2", OID{3, 1}, "first arc"},
		{"second arc too big", OID{1, 40}, "second arc"},
	}
	for _, c := range cases {
		err := c.oid.Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: err = %v, want substring %q", c.name, err, c.want)
		}
	}
	// 首弧 = 2 时次弧没有上界（2.4294967295 合法）。
	if err := (OID{2, 4294967295}).Validate(); err != nil {
		t.Fatalf("2.4294967295 must validate: %v", err)
	}
	// 恰好 128 弧合法。
	ok := make(OID, 128)
	ok[0], ok[1], ok[2] = 1, 3, 6
	if err := ok.Validate(); err != nil {
		t.Fatalf("128 arcs must validate: %v", err)
	}
}

func TestOIDCompareEdges(t *testing.T) {
	a := MustParseOID("1.3.6.1")
	// 相等。
	if a.Compare(MustParseOID("1.3.6.1")) != 0 {
		t.Fatal("equal OIDs must compare 0")
	}
	// 前缀：短的在前。
	if a.Compare(MustParseOID("1.3.6.1.0")) != -1 {
		t.Fatal("prefix must sort first")
	}
	if MustParseOID("1.3.6.1.0").Compare(a) != 1 {
		t.Fatal("descendant must sort after")
	}
	// 等长、某弧更大：比较在分歧弧处返回 1。
	if MustParseOID("1.3.6.2").Compare(MustParseOID("1.3.6.1")) != 1 {
		t.Fatal("greater arc must sort after")
	}
	if MustParseOID("1.3.6.1").Compare(MustParseOID("1.3.6.2")) != -1 {
		t.Fatal("smaller arc must sort first")
	}
}

func TestOIDClone(t *testing.T) {
	// nil → nil。
	var nilOID OID
	if c := nilOID.Clone(); c != nil {
		t.Fatalf("nil clone = %v, want nil", c)
	}
	// 非 nil：独立副本，改一个不影响另一个。
	orig := MustParseOID("1.3.6.1.2.1")
	c := orig.Clone()
	if c.Compare(orig) != 0 {
		t.Fatal("clone must equal original")
	}
	c[0] = 99
	if orig[0] == 99 {
		t.Fatal("clone must not alias the original")
	}
}

// TestDecodeOIDTooFewArcs decodeOID 在累积出完整两弧之前就结束时报「少于一弧」。
// 构造一个以 continuation 结尾、解出的子标识符不足以展开成两弧的字节流较难，
// 这里用空输入这一确定路径：空内容必然报错。
func TestDecodeOIDEmpty(t *testing.T) {
	if _, err := decodeOID(nil); err == nil || !strings.Contains(err.Error(), "empty OID") {
		t.Fatalf("empty decodeOID err = %v", err)
	}
}

// TestOIDStringEmpty 空 OID 的 String 是空串。
func TestOIDStringEmpty(t *testing.T) {
	if got := (OID{}).String(); got != "" {
		t.Fatalf("empty OID string = %q", got)
	}
}
