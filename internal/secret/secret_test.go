package secret

import (
	"bytes"
	"testing"
)

// TestWipeZeroes 守护：Wipe 后每个字节都是 0。这是「敏感信息用后清零」的
// 核心断言——若 Wipe 被优化成空操作或漏清，本测试立即变红。
func TestWipeZeroes(t *testing.T) {
	cases := [][]byte{
		{0x01, 0x02, 0x03, 0xff, 0xaa},
		make([]byte, 1),
		bytes.Repeat([]byte{0x77}, 256),
	}
	for _, b := range cases {
		want := make([]byte, len(b))
		Wipe(b)
		if !bytes.Equal(b, want) {
			t.Fatalf("Wipe did not zero slice: got % x", b)
		}
	}
}

// TestWipeNilAndEmpty 守护：nil / 空切片不 panic、不越界。
func TestWipeNilAndEmpty(t *testing.T) {
	Wipe(nil)
	Wipe([]byte{})
}

// TestWipeNonEmptyAfter 守护：清零是「原地」修改同一底层数组——调用方持有的
// 切片头指向的就是被清零的那块内存。用一个共享底层数组验证：Wipe 一个切片
// 视图，原数组对应位置也变 0。
func TestWipeNonEmptyAfter(t *testing.T) {
	backing := []byte{0xde, 0xad, 0xbe, 0xef}
	view := backing[1:3]
	Wipe(view)
	if backing[1] != 0 || backing[2] != 0 {
		t.Fatalf("Wipe did not zero in place: backing = % x", backing)
	}
	if backing[0] != 0xde || backing[3] != 0xef {
		t.Fatalf("Wipe zeroed beyond the slice: backing = % x", backing)
	}
}
