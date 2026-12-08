package iec61850

// 本文件（第五批）只补几个「构造帧就能走到」的分支：DecodeData 的未知标签
// 默认分支、structure 里嵌一个编不出的子 Data、TypeSpec structure 解出畸形
// 分量。到这一批为止，所有公开入口的「正路 + 主要断路 + 临界点」都已钉过；
// 剩下的未覆盖块是「公开 API 传入非法参数、内部子构造器又恰好失败」才会触发的
// 防御性错误传播，属诚实残留，不硬凑。

import (
	"testing"
)

func TestExtraDecodeDataUnknownTagDefault(t *testing.T) {
	// 0xEE 不是任何已知 Data 标签：decodeDataElement 落 default 分支报错。
	if _, _, err := DecodeData(appendTLV(nil, 0xEE, []byte{1})); err == nil {
		t.Error("unknown data tag should fail in decodeDataElement default")
	}
}

func TestExtraDataEncodeStructureChildError(t *testing.T) {
	// structure 里嵌一个坏浮点（16 位）子元素：子 Encode 失败，父也跟着失败。
	bad := Data{Tag: tagDataStructure, Elements: []Data{
		{Tag: tagDataFloat, FloatWidth: 16, Float: 1},
	}}
	if _, err := bad.Encode(); err == nil {
		t.Error("structure with an unencodable child should fail")
	}
	// array 同理。
	badArr := Data{Tag: tagDataArray, Elements: []Data{
		{Tag: tagDataFloat, FloatWidth: 16, Float: 1},
	}}
	if _, err := badArr.Encode(); err == nil {
		t.Error("array with an unencodable child should fail")
	}
}

func TestExtraDecodeTypeSpecStructureMalformed(t *testing.T) {
	// components [1] 里嵌一个非 SEQUENCE 分量：被安全跳过（c.tag != tagSequence）。
	comp := appendTLV(nil, contextTag(1, true),
		appendTLV(nil, tagInt, []byte{1}), // 分量不是 SEQUENCE
	)
	frame := appendTLV(nil, tagDataStructure, comp)
	got, _, err := DecodeTypeSpec(frame)
	if err != nil {
		t.Fatalf("DecodeTypeSpec: %v", err)
	}
	if got.Kind != "structure" {
		t.Errorf("Kind = %q, want structure", got.Kind)
	}

	// SEQUENCE 分量里嵌一个非 0xA1 的 part：被跳过（part.tag != 0xA1）。
	comp2 := appendTLV(nil, contextTag(1, true),
		appendTLV(nil, tagSequence, appendTLV(nil, tagInt, []byte{1})),
	)
	frame2 := appendTLV(nil, tagDataStructure, comp2)
	if got2, _, err := DecodeTypeSpec(frame2); err != nil || len(got2.Components) != 0 {
		t.Errorf("non-type parts should be skipped: comps=%d err=%v", len(got2.Components), err)
	}

	// component SEQUENCE 里的 type [1] EXPLICIT 解不出类型：报错。
	badPart := appendTLV(nil, contextTag(1, true), []byte{0x85, 0x05}) // integer 声明长、内容空
	comp3 := appendTLV(nil, contextTag(1, true), appendTLV(nil, tagSequence, badPart))
	frame3 := appendTLV(nil, tagDataStructure, comp3)
	if _, _, err := DecodeTypeSpec(frame3); err == nil {
		t.Error("component with an un-decodable type should fail")
	}
}

func TestExtraSequencePartsStopsOnError(t *testing.T) {
	// sequenceParts 遇到截断元素就停下、返回已读部分。
	parts := sequenceParts([]byte{0x02, 0x01, 0x07, 0x04, 0x05})
	if len(parts) != 1 {
		t.Errorf("sequenceParts should stop after the first full element, got %d", len(parts))
	}
}

func TestExtraParsePresentationAbortNonUserData(t *testing.T) {
	// parsePresentationAbort：内容不是 0x61 user-data（比如一个无关上下文标签）。
	ab := appendTLV(nil, contextTag(0, true), appendTLV(nil, contextTag(5, true), nil))
	d, err := ParsePresentation(ab)
	if err != nil {
		t.Fatalf("ParsePresentation AB: %v", err)
	}
	if d.Kind != "ab" {
		t.Errorf("Kind = %q, want ab", d.Kind)
	}
}
