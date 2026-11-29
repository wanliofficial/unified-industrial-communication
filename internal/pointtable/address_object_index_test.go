package pointtable

import (
	"testing"

	"uic/internal/model"
)

// BACnet 对象属性数组下标 0 与「无下标」的坍缩回归。
//
// propertyArrayIndex 在 BACnet 里是 1-based（priority-array 合法下标 1..16），
// 0 在本仓表示「不携带下标」。历史实现把显式 [0] 也收下，于是
// `analog-value:1.priority-array` 与 `analog-value:1.priority-array[0]` 都解析成
// PropIndex=0 并渲染成同一规范串——既破坏 Canonical↔parse 往返不变式，又让点表
// 去重把两个语义不同的地址当成同一个。修复后 [0] 在导入期被拒。
func TestObjectArrayIndexZeroRejected(t *testing.T) {
	for _, proto := range []string{"bacnet", "bacnet-mstp"} {
		// 显式 [0] 必须被拒。
		if _, err := ParseAddress("analog-value:1.priority-array[0]", model.TypeFloat32, proto); err == nil {
			t.Fatalf("%s: accepted array index [0] (should be rejected: 1-based)", proto)
		}
		// 无下标与合法下标 [1] 仍可解析，且规范串互不相同。
		whole, err := ParseAddress("analog-value:1.priority-array", model.TypeFloat32, proto)
		if err != nil {
			t.Fatalf("%s: parse whole: %v", proto, err)
		}
		elem, err := ParseAddress("analog-value:1.priority-array[1]", model.TypeFloat32, proto)
		if err != nil {
			t.Fatalf("%s: parse [1]: %v", proto, err)
		}
		if whole.Canonical() == elem.Canonical() {
			t.Fatalf("%s: whole and [1] collapse to same canonical %q", proto, whole.Canonical())
		}
		// 往返不变式：Canonical 文本必须能重新解析成同一地址。
		reparsed, err := ParseAddress(elem.Canonical(), model.TypeFloat32, proto)
		if err != nil {
			t.Fatalf("%s: reparse %q: %v", proto, elem.Canonical(), err)
		}
		if reparsed.PropIndex != elem.PropIndex {
			t.Fatalf("%s: round-trip lost PropIndex: got %d want %d", proto, reparsed.PropIndex, elem.PropIndex)
		}
	}
}
