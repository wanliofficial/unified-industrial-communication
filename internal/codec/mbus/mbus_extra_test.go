package mbus

// 本文件补齐 mbus 包（EN 13757-2 链路层 / EN 13757-3 应用层）的边角分支：
//
//   - encode.go：Raw/文本/整数/REAL 各宽度编码分支、VIFE 多扩展位、组数据域的
//     头部错误与记录错误上抛、数据域超长拒绝、BCDID 的补零与超 8 位拒绝、整数
//     宽度自动选择、非法整数宽度拒绝。
//   - mbus.go：短帧结束符/校验和错误、长帧头第 4 字节与长度下界错误、FrameLen
//     未知起始符。
//   - io.go：Reader 的缓冲上限与底层 ReadFull 错误上抛。
//   - record.go：头太短、厂商特定记录、DIFE 链到头/过多、VIF 前结束、自定义
//     VIF 缺长度/超长、VIFE 到头/过多、变长缺 LVAR、变长 C/D 段非法数字、E 段
//     宽度装不下、固定结构 BCD 解码失败、固定结构 J 族功率单位、FindRecord 的
//     `r:` 序号非法与缺少物理量名、parseNonNeg 过大。
//   - response.go：CheckResponse 失败、可变/固定结构解析错误、固定结构状态字
//     应用错误。
//   - values.go：decodeBCD/decodeBCDDigits 的长度守卫、ManufacturerCode 的
//     长度与字母表守卫。
//
// 注：**不覆盖**若干结构性死代码/等价分支，已在 CHANGELOG 记录：
//   - io.go `consumed<=0 || consumed>len(buf)`（Parse 的错误分支 consumed 恒 >=1）
//     与 ErrIncomplete 分支的 `consumed>0` 裁剪（Parse 的 ErrIncomplete 恒 consumed 0）；
//   - encode.go `Raw 长度 <1`（进入该分支时 Raw 必非空）与 neededDIFEs 的
//     `n>10`（storage/tariff/subunit 位宽使循环最迟在 n=8 返回）；
//   - record.go `difDataLen` 的错误返回及其上层传播（DataField 恒为 b[0]&0x0F，
//     函数对 0..0x0F 全部有定义）；
//   - response.go trimFloat 的 `s=="" || s=="-"`（整数部分至少有一位，去尾零后
//     最小为 "0"/"-0"，不会变成空串或单独一个负号）；
//   - vif.go LookupVIF 的 manufacturer/兜底返回与 primaryVIF 的 false 返回
//     （primaryVIF 对 base∈0..0x7F 全部命中）。

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// encode.go：RecordSpec / BuildVariableData / BCDID
// ---------------------------------------------------------------------------

func TestEncodeRecordWidthBranches(t *testing.T) {
	// Raw + 宽度留 0：自动选 0x0D，LVAR 与声明长度一致时原样上送。
	raw := append([]byte{0x03}, []byte("abc")...)
	enc, err := EncodeRecord(RecordSpec{VIF: 0x00, Width: 0, Raw: raw})
	if err != nil {
		t.Fatalf("Raw 变长记录: %v", err)
	}
	// 头 = DIF(0x0D) + VIF(0x00) + Raw。
	if enc[0] != 0x0D || enc[1] != 0x00 || !bytes.Equal(enc[2:], raw) {
		t.Fatalf("Raw 记录编码 = % X", enc)
	}

	// 整数自动选宽：12345 落在 int16 内，DIF 应为 0x02（2 字节整数）。
	enc, err = EncodeRecord(RecordSpec{VIF: 0x00, Value: 12345})
	if err != nil {
		t.Fatalf("整数自动选宽: %v", err)
	}
	if enc[0]&0x0F != 0x02 {
		t.Fatalf("整数 12345 的 DIF 长度 = %02X，应为 02", enc[0])
	}

	// 非法整数宽度：DIF=08（无数据）走默认分支，intWidth(0x08)=0 → 拒绝。
	if _, err := EncodeRecord(RecordSpec{VIF: 0x00, Width: 0x08}); err == nil {
		t.Fatal("DIF=08 不应作为整数宽度编码")
	}
	// LVAR 与数据长度不一致：Raw 首字节声明 5 字节但只跟了 2 字节，必须拒绝。
	// 这样只有 line 67-68 的不一致校验能拦住它（去掉校验就会把越界当合法上送）。
	if _, err := EncodeRecord(RecordSpec{VIF: 0x00, Width: 0x0D, Raw: []byte{0x05, 'a', 'b'}}); err == nil {
		t.Fatal("LVAR 与 Raw 长度不一致应报错")
	}

	// 多个 VIFE：除最后一个外都置扩展位 0x80。
	enc, err = EncodeRecord(RecordSpec{VIF: 0x00, VIFEs: []byte{0x01, 0x02}})
	if err != nil {
		t.Fatalf("多 VIFE 记录: %v", err)
	}
	// dif + vif 后应依次为 0x81、0x02。
	if enc[2] != 0x81 || enc[3] != 0x02 {
		t.Fatalf("多 VIFE 编码 = % X", enc)
	}
}

func TestBuildVariableDataErrors(t *testing.T) {
	// 表号非法：BCDID 超过 8 位。
	hdr := Header{IDText: "123456789"}
	if _, err := BuildVariableData(hdr, nil); err == nil {
		t.Fatal("超 8 位表号应报错")
	}
	// 记录编码失败：文本只允许 DIF=0Dh。
	if _, err := BuildVariableData(Header{}, []RecordSpec{{Text: "hi", Width: 0x02}}); err == nil {
		t.Fatal("文本配非 0x0D 宽度应报错")
	}
	// 数据域超过单帧上限 249。
	specs := make([]RecordSpec, 60)
	for i := range specs {
		specs[i] = RecordSpec{VIF: 0x00, Width: 0x04}
	}
	if _, err := BuildVariableData(Header{}, specs); err == nil {
		t.Fatal("数据域超 249 应报错")
	}
}

func TestBCDIDEdges(t *testing.T) {
	// 短表号补零到 8 位。
	id, err := BCDID("12345")
	if err != nil {
		t.Fatalf("BCDID: %v", err)
	}
	// "00000123" 的 BCD（低位在前）是 23 01 00 00。
	if got := BCDString(encodeU32LE(id)); got != "00012345" {
		t.Fatalf("BCDID 回读 = %q，应为 00012345", got)
	}
	if _, err := BCDID("123456789"); !errors.Is(err, ErrFrame) && err == nil {
		t.Fatal("超 8 位表号应报错")
	}
}

func encodeU32LE(v uint32) []byte {
	return []byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)}
}

// ---------------------------------------------------------------------------
// mbus.go：短帧/长帧结构错误、FrameLen 未知起始符
// ---------------------------------------------------------------------------

func TestParseShortFrameErrors(t *testing.T) {
	// 结束符错：断言具体文案，否则去掉检查后会落到校验和错误，同样「有错」。
	badStop := mustHex(t, "1040014100")
	if _, _, err := Parse(badStop); err == nil || !strings.Contains(err.Error(), "结束符") {
		t.Fatalf("短帧结束符错应报「结束符」，得到 %v", err)
	}
	// 校验和错：C+A != CS。
	badCS := mustHex(t, "1040014216")
	if _, _, err := Parse(badCS); err == nil || !strings.Contains(err.Error(), "校验和") {
		t.Fatalf("短帧校验和错应报「校验和」，得到 %v", err)
	}
}

func TestParseLongHeaderErrors(t *testing.T) {
	// 第 4 字节不是 0x68：68 05 05 00 ... 断言具体文案，否则去掉检查后会落到
	// 「长度不够」的 ErrIncomplete，同样「有错」。
	if _, _, err := Parse(mustHex(t, "6805050016")); err == nil || !strings.Contains(err.Error(), "第 4 字节") {
		t.Fatalf("长帧头第 4 字节错应报「第 4 字节」，得到 %v", err)
	}
	// 长度 < 3：68 02 02 68 ...
	if _, _, err := Parse(mustHex(t, "6802026816")); err == nil || !strings.Contains(err.Error(), "长度 2 小于 3") {
		t.Fatalf("长帧长度 <3 应报「长度 2 小于 3」，得到 %v", err)
	}
}

func TestFrameLenUnknownStart(t *testing.T) {
	if _, ok := FrameLen([]byte{0x55, 0x01}); ok {
		t.Fatal("未知起始符应返回 ok=false")
	}
}

// ---------------------------------------------------------------------------
// io.go：Reader 的缓冲上限与底层读错误
// ---------------------------------------------------------------------------

func TestReaderMaxFrameOverflow(t *testing.T) {
	// 一帧声称 255 字节长度但缓冲被人为压到 10：ErrIncomplete 分支里
	// len(buf) > maxFrame 触发缓冲上限错误。
	data := append([]byte{0x68, 0xFF, 0xFF, 0x68}, bytes.Repeat([]byte{0x00}, 96)...)
	r := NewReader(&fakeStream{data: data})
	r.maxFrame = 10
	if _, err := r.Next(); err == nil || !strings.Contains(err.Error(), "缓冲区超过") {
		t.Fatalf("缓冲超上限应报错，得到 %v", err)
	}
}

func TestReaderReadFullError(t *testing.T) {
	// 不完整长帧后底层流已到末尾：ReadFull 错误必须如实上抛。
	r := NewReader(&fakeStream{data: []byte{0x68, 0x05}})
	if _, err := r.Next(); err == nil {
		t.Fatal("底层流到末尾应返回错误")
	}
}

// ---------------------------------------------------------------------------
// record.go：解析错误路径与边角值
// ---------------------------------------------------------------------------

func TestParseHeaderTooShort(t *testing.T) {
	if _, err := ParseVariableData(bytes.Repeat([]byte{0x00}, 11)); !errors.Is(err, ErrFrame) {
		t.Fatalf("11 字节可变数据应报 ErrFrame，得到 %v", err)
	}
}

func TestParseRecordErrors(t *testing.T) {
	cases := []struct {
		name string
		b    []byte
		want string // 错误文案片段；空表示只查哨兵
	}{
		{"空输入", nil, ""},
		{"DIFE 声明有但到头", []byte{0x80}, "DIFE"},
		{"DIFE 超过 10 个", append([]byte{0x80}, bytes.Repeat([]byte{0x80}, 11)...), "DIFE 超过 10"},
		{"VIF 之前结束", []byte{0x05}, "VIF 之前结束"},
		{"自定义 VIF 缺长度", []byte{0x00, 0x7C}, "自定义 VIF 缺少长度"},
		{"自定义 VIF 超长", []byte{0x00, 0x7C, 0x05, 'a', 'b'}, "声明 5"},
		{"VIFE 声明有但到头", []byte{0x00, 0x80}, "VIFE"},
		{"VIFE 超过 10 个", append([]byte{0x00, 0x80}, bytes.Repeat([]byte{0x80}, 11)...), "VIFE 超过 10"},
		{"变长缺 LVAR", []byte{0x0D, 0x00}, "缺少 LVAR"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := parseRecord(c.b, 0)
			if err == nil {
				t.Fatalf("应报错：% x", c.b)
			}
			if c.want != "" && !strings.Contains(err.Error(), c.want) {
				t.Fatalf("错误文案应含 %q，得到 %v", c.want, err)
			}
		})
	}
}

func TestParseVariableDataVendorRecord(t *testing.T) {
	// 12 字节头 + DIF=0Fh 厂商记录：其后整段交出去，VendorData 非空。
	hdr := bytes.Repeat([]byte{0x00}, 12)
	data := append(hdr, 0x0F, 'v', 'e', 'n', 'd')
	vd, err := ParseVariableData(data)
	if err != nil {
		t.Fatalf("解析厂商记录: %v", err)
	}
	if string(vd.VendorData) != "vend" {
		t.Fatalf("VendorData = %q，应为 vend", vd.VendorData)
	}
}

func TestDecodeRecordValueDateTimeOK(t *testing.T) {
	// SpecialDateTime 解出有效时间 → KindText 且非空文本。
	raw := []byte{0x00, 0x00, 0x01, 0x01, 0x01, 0x00}
	kind, _, _, text := decodeRecordValue(Record{Special: SpecialDateTime, Raw: raw})
	if kind != KindText || text == "" {
		t.Fatalf("SpecialDateTime = %v/%q，应为 text 且非空", kind, text)
	}
}

func TestDecodeVariableValueBadBCDDigits(t *testing.T) {
	// C 段（正 BCD）但数据含非十进制半字节：必须退回原始字节，不能出鬼数。
	raw := []byte{0x0D, 0x00, 0xC2, 0xAB, 0x00}
	rec, _, err := parseRecord(raw, 0)
	if err != nil {
		t.Fatalf("parseRecord: %v", err)
	}
	if rec.Kind != KindBinary {
		t.Fatalf("非法 BCD 数字应退回 KindBinary，得到 %v", rec.Kind)
	}

	// E 段（二进制整数）宽度 5 字节：装不进 int64，退回原始字节。
	wide := []byte{0x0D, 0x00, 0xE5, 0x01, 0x02, 0x03, 0x04, 0x05}
	rec2, _, err := parseRecord(wide, 0)
	if err != nil {
		t.Fatalf("parseRecord(E5): %v", err)
	}
	if rec2.Kind != KindBinary {
		t.Fatalf("5 字节二进制应退回 KindBinary，得到 %v", rec2.Kind)
	}
}

func TestParseFixedDataBCDDecodeFails(t *testing.T) {
	// 固定结构但按 BCD（状态 bit7=0）而计数器含非数字半字节：解码失败。
	data := mustHex(t,
		"78563412"+"00"+"00"+"2B"+"2B"+ // 表号/访问号/状态(BCD)/两个 type
			"AB"+"00"+"00"+"00"+ // 计数器 1 含 0xAB
			"00"+"00"+"00"+"00")
	if len(data) != 16 {
		t.Fatalf("固定结构数据应为 16 字节，得到 %d", len(data))
	}
	fd, err := ParseFixedData(data)
	if err != nil {
		t.Fatalf("ParseFixedData: %v", err)
	}
	if fd.Counters[0].Kind != KindBinary {
		t.Fatalf("非法 BCD 计数器应为 KindBinary，得到 %v", fd.Counters[0].Kind)
	}
}

func TestFixedUnitPowerJ(t *testing.T) {
	// 0x1D..0x25 是 power J/h，指数 1e3..1e9 单调递增。
	q, unit, scale, special := fixedUnit(0x1D)
	if q != "power" || unit != "J/h" || special != SpecialNone {
		t.Fatalf("fixedUnit(1D) = %q/%q/%v", q, unit, special)
	}
	if scale != 1e3 {
		t.Fatalf("fixedUnit(1D) scale = %g，应为 1e3", scale)
	}
}

func TestFindRecordExprEdges(t *testing.T) {
	recs := []Record{{Quantity: "energy"}}
	// r: 序号不是非负整数。
	if _, _, err := FindRecord(recs, "r:x"); err == nil {
		t.Fatal("r:x 应报错")
	}
	// 只有 storage/nth 没有物理量名。
	if _, _, err := FindRecord(recs, "@3"); err == nil || !strings.Contains(err.Error(), "缺少物理量名") {
		t.Fatalf("@3 应报「缺少物理量名」，得到 %v", err)
	}
}

func TestParseNonNegTooLarge(t *testing.T) {
	if _, err := parseNonNeg("9999999999"); err == nil {
		t.Fatal("超过 1<<20 应报错")
	}
}

// ---------------------------------------------------------------------------
// response.go：应答分派的错误路径
// ---------------------------------------------------------------------------

func TestParseResponseErrors(t *testing.T) {
	// CheckResponse 失败：把主站长帧当应答。帧里放一份**合法**可变数据，
	// 这样只有 CheckResponse 的 PRM 检查能拒绝它；否则下游解析先报错，
	// 就测不出 CheckResponse 是否真的生效。
	//
	// 关键：控制域用 0x48（PRM=1、Function=RSP_UD=8）。若用真实的 REQ_UD2
	// 控制码（0x5B），它的 Function=0x0B 已不等于 RSPUD，CheckResponse 会被
	// 后面的功能码检查兜住，PRM 检查是否生效就无从观测。
	hdr := Header{IDText: "00000001", ManufacturerID: "XYZ"}
	data, err := BuildVariableData(hdr, []RecordSpec{{VIF: 0x00, Width: 0x01, Value: 1}})
	if err != nil {
		t.Fatalf("组帧: %v", err)
	}
	master := Frame{Type: FrameLong, C: 0x48, A: 1, CIField: CIVariableData, Data: data}
	if _, err := ParseResponse(master); err == nil || !strings.Contains(err.Error(), "PRM") {
		t.Fatalf("主站帧应被 PRM 检查拒绝，得到 %v", err)
	}
	// 可变结构头太短。
	if _, err := ParseResponse(frameLong(CtrlRSPUD, 1, CIVariableData, []byte{0x01, 0x02})); !errors.Is(err, ErrFrame) {
		t.Fatalf("可变结构头太短应报 ErrFrame，得到 %v", err)
	}
	// 固定结构长度不是 16：帧本身合法（校验对），只是数据域解不出。
	fifteen := BuildLong(CtrlRSPUD, 1, CIFixedData, bytes.Repeat([]byte{0x00}, 15))
	fr, _, err := Parse(fifteen)
	if err != nil {
		t.Fatalf("帧应可解析，得到 %v", err)
	}
	if _, err := ParseResponse(fr); !errors.Is(err, ErrFrame) {
		t.Fatalf("固定结构长度错应报 ErrFrame，得到 %v", err)
	}
}

func TestParseResponseFixedStatusError(t *testing.T) {
	// 固定结构且状态字报应用错误：ErrorText 必须带出来。
	hdr := Header{Status: 0x01}
	fixed, err := BuildFixedData(hdr, true, false, [2]byte{0x2B, 0x2B}, [2]int64{1, 2})
	if err != nil {
		t.Fatalf("BuildFixedData: %v", err)
	}
	resp, err := ParseResponse(frameLong(CtrlRSPUD, 1, CIFixedData, fixed))
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}
	if resp.ErrorText == "" {
		t.Error("固定结构状态字应用错误应体现在 ErrorText")
	}
}

// ---------------------------------------------------------------------------
// values.go：解码的长度与字母表守卫
// ---------------------------------------------------------------------------

func TestDecodeLengthGuards(t *testing.T) {
	if _, ok := decodeBCD(nil); ok {
		t.Error("decodeBCD(nil) 应 false")
	}
	if _, ok := decodeBCD(bytes.Repeat([]byte{0x12}, 9)); ok {
		t.Error("decodeBCD(9 字节) 应 false")
	}
	if _, ok := decodeBCDDigits(nil); ok {
		t.Error("decodeBCDDigits(nil) 应 false")
	}
	if _, ok := decodeBCDDigits(bytes.Repeat([]byte{0x12}, 10)); ok {
		t.Error("decodeBCDDigits(10 字节) 应 false")
	}
	// ManufacturerCode：长度不是 2 返回空串。
	if got := ManufacturerCode([]byte{0x01}); got != "" {
		t.Errorf("ManufacturerCode(1 字节) = %q，应为空", got)
	}
	// 解出的字母超出 A..Z（0xFF 高 5 位 = 31 → '_'）返回空串。
	if got := ManufacturerCode([]byte{0xFF, 0xFF}); got != "" {
		t.Errorf("ManufacturerCode(FFFF) = %q，应为空", got)
	}
}
