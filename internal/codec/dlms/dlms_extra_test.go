package dlms

// 本文件补齐 dlms 包（IEC 62056 DLMS/COSEM）的边角分支：
//
//   - apdu.go：Initiate 的 conformance 标签错/响应缺 VAA、AARE 的短体/字段
//     越界/裸 ENUMERATED 诊断、Get-Response 的未知类型/with-datablock 空正文、
//     with-list 缺个数与内层坏标签、Get-Data-Result 的 Data 分支解码错误、
//     DataBlock 结果分支缺结果码。
//   - axdr.go：未知标签的 Kind、date 的长度/未指定/越界、非日期值 DateTime、
//     BCD 保留原始字节、I64/U64/Float32/Float64 解码、bit-string 截断/成功、
//     date_time 成功解码、compact-array 截断/成功、bit-string/compact-array
//     编码、序列子项编码失败。
//   - dlms.go：4 字节地址 Lower 越界、地址域 5 个继续字节、RR 的 P/F、未知控制
//     域兜底、Frame.Encode 的两处地址错误、FrameLen 长度越界、ParseRaw 结束
//     标志错位、Parse 的各结构错误、无信息域但长度非 7、缺 FCS、坏 FCS。
//   - io.go：Reader 的 indexFlag 丢噪声 / maxFrame 上限 / ReadFull 底层错误。
//   - objects.go：itoa 的 0 与负数、normalizeOBIS 的非法输入。
//
// 注：本文件**不覆盖**三处结构性死代码，已在 CHANGELOG 记录：
//   - axdr.go Value.String 的 default（Kind() 只会返回被 switch 全数覆盖的 0..10）。
//   - dlms.go DecodeAddress 的 `if len(b) < n`（循环出口必 n<=len(b)）。
//   - io.go Reader.Next default 里的 `consumed<=0 || consumed>len(buf)`（ParseRaw
//     的非 ErrIncomplete 错误 consumed 恒在 [1,len]）。

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// apdu.go：Initiate
// ---------------------------------------------------------------------------

func TestParseInitiateConformanceTagMismatch(t *testing.T) {
	bad := DefaultInitiateRequest().Encode()
	// 第 5 字节本应是 5F（conformance 标签），改成别的值。断言具体文案，否则
	// 跳过标签检查后会把 0x5E 当成 conformance 长度、在下一处再报错，同样
	// 是「有错」，光判 err!=nil 测不出该分支是否真的生效。
	bad[5] = 0x5E
	if _, _, err := parseInitiate(bad, true); err == nil || !strings.Contains(err.Error(), "conformance 标签") {
		t.Fatalf("conformance 标签不对应报「conformance 标签」，得到 %v", err)
	}
}

func TestParseInitiateResponseMissingVAA(t *testing.T) {
	// 响应布局：08 00 <ver> 5F 1F 04 00 <3 conf> <2 maxPDU>，末尾缺 2 字节 VAA。
	resp := []byte{
		TagInitResp, 0x00, 0x06,
		TagConformance, TagConformance2, 0x04, 0x00,
		0x01, 0x02, 0x03, // conformance
		0x00, 0x10, // max-receive-pdu
	}
	if _, _, err := parseInitiate(resp, false); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("缺 VAA 应报 ErrIncomplete，得到 %v", err)
	}
}

// ---------------------------------------------------------------------------
// apdu.go：AssociateResponse
// ---------------------------------------------------------------------------

func TestParseAssociateResponseEdges(t *testing.T) {
	// 连 AARE 标签都没收全。
	if _, err := ParseAssociateResponse([]byte{TagAARE}); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("单字节应报 ErrIncomplete，得到 %v", err)
	}
	// body 里只剩 1 字节：标签后没有长度字节。
	if _, err := ParseAssociateResponse([]byte{TagAARE, 0x01, 0x00}); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("字段只剩标签应报 ErrIncomplete，得到 %v", err)
	}
	// 字段长度声称越过 body 实际长度。
	if _, err := ParseAssociateResponse([]byte{TagAARE, 0x02, TagCtxName, 0x05}); err == nil {
		t.Fatal("字段长度越界应报错")
	}
	// result-source-diagnostic 是裸 ENUMERATED（A3 { 02 01 xx }）。
	raw := []byte{TagAARE, 0x05, TagResultDiag, 0x03, 0x02, 0x01, 0x0E}
	resp, err := ParseAssociateResponse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if resp.Diagnostic != 0x0E {
		t.Fatalf("裸 ENUMERATED diagnostic = %d，应为 14", resp.Diagnostic)
	}
}

// ---------------------------------------------------------------------------
// apdu.go：Get-Response / Get-Data-Result / DataBlock
// ---------------------------------------------------------------------------

func TestParseGetResponseTypeEdges(t *testing.T) {
	// 类型字节不在 normal/next/with-list 里。
	if _, err := ParseGetResponse([]byte{TagGetResponse, 0x05, InvokeID}); err == nil {
		t.Fatal("未知 Get-Response 类型应报错")
	}
	// with-datablock 但正文为空。
	if _, err := ParseGetResponse([]byte{TagGetResponse, GetKindNext, InvokeID}); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("with-datablock 空正文应报 ErrIncomplete，得到 %v", err)
	}
	// with-list 但缺元素个数。
	if _, err := ParseGetResponse([]byte{TagGetResponse, GetKindList, InvokeID}); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("with-list 缺个数应报 ErrIncomplete，得到 %v", err)
	}
	// with-list 内层 Get-Data-Result 标签未知。
	if _, err := ParseGetResponse([]byte{TagGetResponse, GetKindList, InvokeID, 0x01, 0x7F}); err == nil {
		t.Fatal("with-list 内层未知标签应报错")
	}
}

func TestParseGetDataResultDecodeError(t *testing.T) {
	// TagData 后跟一个空的 A-XDR 标签（0x07 未分配）。
	if _, _, err := parseGetDataResult([]byte{TagData, 0x07}); err == nil {
		t.Fatal("TagData 后非法 A-XDR 应报错")
	}
}

func TestEncodeGetResponseNormalError(t *testing.T) {
	// 传入无法编码的 A-XDR 值（未分配标签），编码错误必须上抛。
	if _, err := EncodeGetResponseNormal(InvokeID, Value{Tag: 0x30}); err == nil {
		t.Fatal("非法 A-XDR 值应让 EncodeGetResponseNormal 报错")
	}
}

func TestParseDataBlockResultMissing(t *testing.T) {
	// 长度恰好 6：data-access-result 分支后面还需 1 字节结果码。
	if _, _, err := parseDataBlock([]byte{0x00, 0, 0, 0, 1, 0x01}); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("data-access-result 缺结果码应报 ErrIncomplete，得到 %v", err)
	}
}

// ---------------------------------------------------------------------------
// axdr.go：Kind / DateTime
// ---------------------------------------------------------------------------

func TestValueKindUnknownTag(t *testing.T) {
	if got := (Value{Tag: 0x2A}).Kind(); got != KindNull {
		t.Fatalf("未知标签 Kind = %v，应为 KindNull", got)
	}
}

func TestValueDateTimeEdges(t *testing.T) {
	// 非日期类型：DateTime 走 switch 兜底返回 false。
	if _, ok := (Value{Tag: TagNull}).DateTime(); ok {
		t.Fatal("null 值不应解出时间")
	}
	// date 长度不是 5：用一段「前 4 字节本身能构成合法日期」的数据，这样只有
	// 长度守卫能拒绝它；否则全零样本会落到后面的年/月/日范围检查，同样返回
	// false，把长度守卫的缺失掩盖掉。
	if _, ok := (Value{Tag: TagDate, Raw: []byte{0x07, 0xEA, 0x0B, 0x0D}}).DateTime(); ok {
		t.Fatal("date 4 字节不应解出")
	}
	// date 年/月/日未指定（0xFFFF / 0xFF）。
	if _, ok := (Value{Tag: TagDate, Raw: []byte{0xFF, 0xFF, 0x01, 0x01, 0x00}}).DateTime(); ok {
		t.Fatal("date 年 0xFFFF 不应解出")
	}
	// date 月越界（13）。
	if _, ok := (Value{Tag: TagDate, Raw: []byte{0x07, 0xEA, 0x0D, 0x01, 0x00}}).DateTime(); ok {
		t.Fatal("date 月 13 不应解出")
	}
}

// ---------------------------------------------------------------------------
// axdr.go：Decode 的宽类型 / BCD / bit-string / date_time / compact-array
// ---------------------------------------------------------------------------

func TestDecodeBCDAndWideTypes(t *testing.T) {
	// BCD 的 Decode 走 Int 通道，但要保留原始字节供诊断。
	v, _, err := Decode([]byte{TagBCD, 0x12})
	if err != nil {
		t.Fatalf("Decode BCD: %v", err)
	}
	if v.Tag != TagBCD || !bytes.Equal(v.Raw, []byte{0x12}) {
		t.Fatalf("BCD = %+v", v)
	}
	// I64。
	enc, _ := I64(-5).Encode()
	v, _, err = Decode(enc)
	if err != nil || v.Int != -5 {
		t.Fatalf("I64 解码 = %+v err=%v", v, err)
	}
	// U64。
	enc, _ = U64(1 << 40).Encode()
	v, _, err = Decode(enc)
	if err != nil || v.Uint != 1<<40 {
		t.Fatalf("U64 解码 = %+v err=%v", v, err)
	}
	// Float32。
	enc, _ = Float32(1.5).Encode()
	v, _, err = Decode(enc)
	if err != nil || v.Float != 1.5 {
		t.Fatalf("Float32 解码 = %+v err=%v", v, err)
	}
	// Float64。
	enc, _ = Float64(-2.25).Encode()
	v, _, err = Decode(enc)
	if err != nil || v.Float != -2.25 {
		t.Fatalf("Float64 解码 = %+v err=%v", v, err)
	}
}

func TestDecodeBitStringAndCompact(t *testing.T) {
	// bit-string 截断：只有标签，缺位数字节。
	if _, _, err := Decode([]byte{TagBitString}); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("bit-string 缺长度应报 ErrIncomplete，得到 %v", err)
	}
	// bit-string 成功：4 位、字节 0xF0。
	v, used, err := Decode([]byte{TagBitString, 0x04, 0xF0})
	if err != nil {
		t.Fatalf("Decode bit-string: %v", err)
	}
	if used != 3 || v.Int != 4 || !bytes.Equal(v.Bytes, []byte{0xF0}) {
		t.Fatalf("bit-string = %+v used=%d", v, used)
	}
	// date_time 成功解码（12 字节原样保留）。
	raw := make([]byte, 12)
	raw[0], raw[1] = 0x07, 0xEA // 2026
	raw[2], raw[3] = 0x0B, 0x0D // 11 月 13 日
	v, used, err = Decode(append([]byte{TagDateTime}, raw...))
	if err != nil || used != 13 || !bytes.Equal(v.Raw, raw) {
		t.Fatalf("date_time 解码 = %+v used=%d err=%v", v, used, err)
	}
	// compact-array 截断：不够类型描述的最小长度。
	if _, _, err := Decode([]byte{TagCompactArray, 0x00}); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("compact-array 截断应报 ErrIncomplete，得到 %v", err)
	}
	// compact-array 成功：原样保留内容。
	v, used, err = Decode([]byte{TagCompactArray, 0x12, 0x34})
	if err != nil || used != 3 || !bytes.Equal(v.Raw, []byte{0x12, 0x34}) {
		t.Fatalf("compact-array = %+v used=%d err=%v", v, used, err)
	}
}

func TestEncodeBitStringAndCompact(t *testing.T) {
	// Int=0 时按字节数推位数。
	enc, err := (Value{Tag: TagBitString, Bytes: []byte{0xF0}}).Encode()
	if err != nil {
		t.Fatalf("Encode bit-string: %v", err)
	}
	if !bytes.Equal(enc, []byte{TagBitString, 0x08, 0xF0}) {
		t.Fatalf("bit-string 默认位数 = % X", enc)
	}
	// 显式位数。
	enc, err = (Value{Tag: TagBitString, Int: 4, Bytes: []byte{0xF0}}).Encode()
	if err != nil || !bytes.Equal(enc, []byte{TagBitString, 0x04, 0xF0}) {
		t.Fatalf("bit-string 显式位数 = % X err=%v", enc, err)
	}
	// 序列内子项编码失败要上抛，而不是静默吞掉。
	if _, err := Structure(Value{Tag: 0x30}).Encode(); err == nil {
		t.Fatal("序列子项未知标签应报错")
	}
	// compact-array 编码。
	enc, err = (Value{Tag: TagCompactArray, Raw: []byte{0x12, 0x34}}).Encode()
	if err != nil || !bytes.Equal(enc, []byte{TagCompactArray, 0x12, 0x34}) {
		t.Fatalf("compact-array 编码 = % X err=%v", enc, err)
	}
}

// ---------------------------------------------------------------------------
// dlms.go：地址 / 控制域
// ---------------------------------------------------------------------------

func TestAddressCheckLowerFourByte(t *testing.T) {
	if err := (Address{Upper: 1, Lower: 0x4000, Size: 4}).Check(); err == nil {
		t.Fatal("4 字节地址 Lower 越界应报错")
	}
}

func TestDecodeAddressFiveContinueBytes(t *testing.T) {
	// 5 个"继续"字节（bit0 全 0）：超过 4 字节上限。断言具体文案——否则去掉
	// 上限守卫后循环会在 n==len 处退出、落到「没有结束位」，同为 ErrFrame，
	// 光判哨兵测不出差别。
	if _, _, err := DecodeAddress([]byte{0x02, 0x02, 0x02, 0x02, 0x02}); !errors.Is(err, ErrFrame) || !strings.Contains(err.Error(), "超过 4 字节") {
		t.Fatalf("5 个继续字节应报「超过 4 字节」，得到 %v", err)
	}
}

func TestEncodeControlRRPFAndUnknown(t *testing.T) {
	// RR 带 P/F：0x01 | (5<<5) | 0x10 = 0xB1。
	if got := EncodeControl(Control{Kind: KindRR, NR: 5, PF: true}); got != 0xB1 {
		t.Fatalf("RR PF 编码 = %02X，应为 B1", got)
	}
	// 未知帧类型兜底为 DM（0x1F）。
	if got := EncodeControl(Control{Kind: KindUnknown}); got != CtrlDM {
		t.Fatalf("未知类型应编成 DM，得到 %02X", got)
	}
}

// ---------------------------------------------------------------------------
// dlms.go：Frame.Encode / FrameLen / ParseRaw / Parse
// ---------------------------------------------------------------------------

func TestFrameEncodeAddressErrors(t *testing.T) {
	// dest 越界。
	if _, err := (Frame{Dest: Address{Upper: 0x80, Size: 1}, Src: ClientAddress(16)}).Encode(); err == nil {
		t.Fatal("dest 越界应报错")
	}
	// src 越界。
	if _, err := (Frame{Dest: ClientAddress(1), Src: Address{Upper: 0x80, Size: 1}}).Encode(); err == nil {
		t.Fatal("src 越界应报错")
	}
}

func TestFrameLenOutOfRange(t *testing.T) {
	// 格式字节合法但长度子字段为 0（<7）。
	if _, ok := FrameLen([]byte{0xA0, 0x00}); ok {
		t.Fatal("长度 0 应判不可用")
	}
}

func TestParseRawDesyncBadEnd(t *testing.T) {
	// 长度字段声明 7，但第 8 个字节不是结束标志 0x7E。
	body := []byte{0xA0, 0x07, 0x03, 0x21, 0x93, 0x0F, 0x01}
	b := append([]byte{Flag}, body...)
	b = append(b, 0x00)
	_, consumed, err := ParseRaw(b)
	if err == nil {
		t.Fatal("结束标志位置不对应报错")
	}
	if consumed != 2 {
		t.Fatalf("失步应跳过「起始标志 + 1」共 2 字节，得到 %d", consumed)
	}
}

func TestParseStructuralErrors(t *testing.T) {
	// 长度字段还没收全。
	if _, _, err := Parse([]byte{0xA0}); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("单字节应报 ErrIncomplete，得到 %v", err)
	}
	// dest 地址域 5 个继续字节：解析地址时报错。断言文案，避免被后续 HCS 错误掩盖。
	if _, _, err := Parse([]byte{0xA0, 0x07, 0x02, 0x02, 0x02, 0x02, 0x02}); !errors.Is(err, ErrFrame) || !strings.Contains(err.Error(), "超过 4 字节") {
		t.Fatalf("dest 坏地址应报「超过 4 字节」，得到 %v", err)
	}
	// src 地址域无结束位。
	if _, _, err := Parse([]byte{0xA0, 0x07, 0x03, 0x02, 0x02, 0x02, 0x02}); !errors.Is(err, ErrFrame) || !strings.Contains(err.Error(), "没有结束位") {
		t.Fatalf("src 坏地址应报「没有结束位」，得到 %v", err)
	}
	// 地址耗尽整帧，缺控制域。
	if _, _, err := Parse([]byte{0xA0, 0x07, 0x03, 0x02, 0x02, 0x02, 0x03}); !errors.Is(err, ErrFrame) {
		t.Fatalf("缺控制域应报 ErrFrame，得到 %v", err)
	}
	// 控制域之后不足 2 字节 HCS。
	if _, _, err := Parse([]byte{0xA0, 0x07, 0x03, 0x02, 0x03, 0x93, 0x00}); !errors.Is(err, ErrFrame) {
		t.Fatalf("缺 HCS 应报 ErrFrame，得到 %v", err)
	}
}

func TestParseNoInfoWrongLength(t *testing.T) {
	// 无信息域但长度字段为 8（1 字节目标 + 2 字节源地址）。组帧能算出 8，
	// 但解析侧要求「无信息域长度恒为 7」。
	fr := Frame{
		Dest:    ClientAddress(1),
		Src:     ServerAddress(1, 0, 2),
		Control: Control{Kind: KindSNRM, PF: true},
	}
	body, err := fr.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if _, _, err := Parse(body); !errors.Is(err, ErrFrame) || !strings.Contains(err.Error(), "无信息域") {
		t.Fatalf("无信息域长度 8 应报 ErrFrame，得到 %v", err)
	}
}

func TestParseMissingFCSAndBadFCS(t *testing.T) {
	// 合法头 + HCS，info 只给 1 字节 → 缺 FCS。
	head := appendFCS([]byte{0xA0, 0x08, 0x03, 0x21, 0x93})
	body := append(head, 0x00)
	if _, _, err := Parse(body); !errors.Is(err, ErrFrame) || !strings.Contains(err.Error(), "缺少 FCS") {
		t.Fatalf("缺 FCS 应报 ErrFrame，得到 %v", err)
	}
	// 合法带 info 帧，把末字节 FCS 改坏 → HCS 仍对、FCS 校验失败。
	fr := Frame{
		Dest:    ClientAddress(1),
		Src:     ClientAddress(16),
		Control: Control{Kind: KindI, PF: true},
		Info:    []byte{0xC0, 0x01},
	}
	full, err := fr.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	bad := append([]byte(nil), full...)
	bad[len(bad)-1] ^= 0xFF
	if _, _, err := Parse(bad); !errors.Is(err, ErrChecksum) || !strings.Contains(err.Error(), "FCS") {
		t.Fatalf("坏 FCS 应报 ErrChecksum，得到 %v", err)
	}
}

// ---------------------------------------------------------------------------
// io.go：Reader 的丢噪声 / maxFrame / ReadFull 错误
// ---------------------------------------------------------------------------

func TestReaderMaxFrameOverflow(t *testing.T) {
	// 长度字段声明 7，但流只给到 5 字节；把 maxFrame 压到 4，触发缓冲上限。
	r := NewReader(&sliceStream{data: []byte{Flag, 0xA0, 0x07, 0x03, 0x21}})
	r.maxFrame = 4
	if _, err := r.Next(); err == nil || !strings.Contains(err.Error(), "缓冲超过") {
		t.Fatalf("缓冲超上限应报错，得到 %v", err)
	}
}

func TestReaderSkipNoiseThenEOF(t *testing.T) {
	// buf={A0,07,7E} 时 ErrIncomplete 分支会把 0x7E 之前的字节当噪声丢掉，
	// 随后缓冲区只剩一个标志，ReadFull 返回底层错误（EOF），必须如实上抛。
	r := NewReader(&sliceStream{data: []byte{0xA0, 0x07, Flag}})
	if _, err := r.Next(); err == nil {
		t.Fatal("读到流末尾应返回底层错误")
	}
	// 白盒校验「丢掉首个 7E 之前的噪声」：错误返回后残余缓冲应已裁到只剩标志。
	// 去掉该裁剪后缓冲会停在 {A0,07,7E}（3 字节），这条断言即变红。
	if len(r.buf) != 1 || r.buf[0] != Flag {
		t.Fatalf("噪声前缀应被裁掉，残余缓冲 = % X", r.buf)
	}
}

// ---------------------------------------------------------------------------
// objects.go：itoa / normalizeOBIS
// ---------------------------------------------------------------------------

func TestItoaEdges(t *testing.T) {
	if got := itoa(0); got != "0" {
		t.Fatalf("itoa(0) = %q，应为 0", got)
	}
	if got := itoa(-42); got != "-42" {
		t.Fatalf("itoa(-42) = %q，应为 -42", got)
	}
}

func TestNormalizeOBISError(t *testing.T) {
	// 非法输入：ParseOBIS 失败时原样（去空白）返回，不能瞎归一。
	if got := normalizeOBIS("bad"); got != "bad" {
		t.Fatalf("normalizeOBIS 非法输入 = %q，应原样返回", got)
	}
}
