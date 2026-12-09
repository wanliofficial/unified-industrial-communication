package finsmem_test

import (
	"bytes"
	"encoding/binary"
	"testing"

	finscodec "uic/internal/codec/fins"
	"uic/internal/sim/finsmem"
)

// 本文件把内置 FINS 从站（finsmem）的内存表与「请求→应答」处理逐条钉住。
//
// 内存模型刻意简单：每区一张字表，位读写落在对应字上。这里既验证表本身的
// 读写/越界/别名，也验证 Respond 的错误码与真 PLC 一致——主站的错误分类正是
// 按 0x0401/0x1002/0x1101/0x1102/0x1103 这几个码做的，模拟器若总是静默成功，
// 那些分类就永远没被测过。
//
// 全部走公开 API（New/SetWord/GetWord/SetBit/GetBit/Respond），并用
// finscodec.Parse 解析应答，不碰内部状态。

// dmWord 是 DM 区的字访问码；cioBit 是 CIO 区的位访问码。用 Lookup 取，
// 避免把魔法数字写死在测试里。
func dmWord(t *testing.T) byte {
	t.Helper()
	a, ok := finscodec.Lookup("dm")
	if !ok {
		t.Fatal("dm 区未定义")
	}
	return a.Word
}

func cioBit(t *testing.T) byte {
	t.Helper()
	a, ok := finscodec.Lookup("cio")
	if !ok || a.Bit == 0 {
		t.Fatal("cio 区未定义位访问码")
	}
	return a.Bit
}

// req 构造一帧 FINS 请求（合法头 + 指定 MRC/SRC/数据）。
func req(mrc, src byte, data []byte) finscodec.Frame {
	return finscodec.Frame{
		Header: finscodec.CommandHeader(1, 2, 3),
		MRC:    mrc,
		SRC:    src,
		Data:   data,
	}
}

// memReq 构造内存区读写的公共 6 字节参数头。
func memReq(code byte, word uint16, bit byte, count uint16) []byte {
	b := make([]byte, 6)
	b[0] = code
	binary.BigEndian.PutUint16(b[1:], word)
	b[3] = bit
	binary.BigEndian.PutUint16(b[4:], count)
	return b
}

// respond 发一帧并解析应答。
func respond(t *testing.T, m *finsmem.Mem, r finscodec.Frame) finscodec.Frame {
	t.Helper()
	f, err := finscodec.Parse(m.Respond(r))
	if err != nil {
		t.Fatalf("应答无法解析: %v", err)
	}
	return f
}

// ---------------------------------------------------------------------------
// 字表读写
// ---------------------------------------------------------------------------

func TestSetGetWord(t *testing.T) {
	m := finsmem.New()
	if got := m.GetWord("dm", 100); got != 0 {
		t.Fatalf("未配置地址应读 0, 得到 %04X", got)
	}
	m.SetWord("dm", 100, 0x1234)
	if got := m.GetWord("dm", 100); got != 0x1234 {
		t.Fatalf("GetWord = %04X, 想要 1234", got)
	}
	// 别名 d 与大小写都应命中同一块表。
	if got := m.GetWord("D", 100); got != 0x1234 {
		t.Fatalf("别名 D 应命中同一地址, 得到 %04X", got)
	}
}

func TestSetGetWordRejectsInvalid(t *testing.T) {
	m := finsmem.New()
	// 未知区、负地址、超过 0xFFFF 的地址都是空操作。
	m.SetWord("nope", 0, 0xFFFF)
	m.SetWord("dm", -1, 0xFFFF)
	m.SetWord("dm", 0x10000, 0xFFFF)
	if got := m.GetWord("dm", 0); got != 0 {
		t.Fatalf("越界写不应落表, 得到 %04X", got)
	}
	if got := m.GetWord("nope", 0); got != 0 {
		t.Fatalf("未知区读应得 0, 得到 %04X", got)
	}
	if got := m.GetWord("dm", -1); got != 0 {
		t.Fatalf("负地址读应得 0, 得到 %04X", got)
	}
	if got := m.GetWord("dm", 0x10000); got != 0 {
		t.Fatalf("超界地址读应得 0, 得到 %04X", got)
	}
}

// ---------------------------------------------------------------------------
// 位表读写
// ---------------------------------------------------------------------------

func TestSetGetBit(t *testing.T) {
	m := finsmem.New()
	m.SetBit("cio", 0, 0, true)
	if !m.GetBit("cio", 0, 0) {
		t.Fatal("置位后应为 true")
	}
	// 位落在对应字上：写 CIO0.0 后读 CIO0 字的最低位应变化。
	if got := m.GetWord("cio", 0); got&1 == 0 {
		t.Fatalf("置位应反映到字的最低位, 字 = %04X", got)
	}
	m.SetBit("cio", 0, 0, false)
	if m.GetBit("cio", 0, 0) {
		t.Fatal("清位后应为 false")
	}
	if got := m.GetWord("cio", 0); got&1 != 0 {
		t.Fatalf("清位应清除字的最低位, 字 = %04X", got)
	}
}

func TestSetGetBitRejectsInvalid(t *testing.T) {
	m := finsmem.New()
	// 未知区 / 负地址 / 超界地址 / 越界位都是空操作、读得 false。
	m.SetBit("nope", 0, 0, true)
	m.SetBit("cio", -1, 0, true)
	m.SetBit("cio", 0x10000, 0, true)
	m.SetBit("cio", 0, -1, true)
	m.SetBit("cio", 0, 16, true)
	if m.GetBit("nope", 0, 0) || m.GetBit("cio", -1, 0) ||
		m.GetBit("cio", 0x10000, 0) || m.GetBit("cio", 0, -1) || m.GetBit("cio", 0, 16) {
		t.Fatal("非法参数应一律读得 false")
	}
}

// ---------------------------------------------------------------------------
// Respond：命令/长度/区码/计数校验
// ---------------------------------------------------------------------------

func TestRespondUndefinedCommand(t *testing.T) {
	m := finsmem.New()
	// MRC 不是读/写、或 SRC 不是读/写，都应回 0x0401。
	for _, r := range []finscodec.Frame{
		req(0x02, finscodec.SRCRead, memReq(dmWord(t), 0, 0, 1)),
		req(finscodec.MRCRead, 0x03, memReq(dmWord(t), 0, 0, 1)),
	} {
		if got := respond(t, m, r).EndCode; got != 0x0401 {
			t.Fatalf("未定义命令应回 0401, 得到 %04X", got)
		}
	}
}

func TestRespondShortData(t *testing.T) {
	m := finsmem.New()
	// 参数不足 6 字节：命令太短 0x1002。
	if got := respond(t, m, req(finscodec.MRCRead, finscodec.SRCRead, []byte{0x82, 0x00})); got.EndCode != 0x1002 {
		t.Fatalf("短数据应回 1002, 得到 %04X", got.EndCode)
	}
}

func TestRespondUnknownArea(t *testing.T) {
	m := finsmem.New()
	// 既不是字码也不是位码：区类型不匹配 0x1101。
	if got := respond(t, m, req(finscodec.MRCRead, finscodec.SRCRead, memReq(0xEE, 0, 0, 1))).EndCode; got != 0x1101 {
		t.Fatalf("未知区码应回 1101, 得到 %04X", got)
	}
}

func TestRespondZeroCount(t *testing.T) {
	m := finsmem.New()
	// count==0：地址范围错 0x1102。
	if got := respond(t, m, req(finscodec.MRCRead, finscodec.SRCRead, memReq(dmWord(t), 0, 0, 0))).EndCode; got != 0x1102 {
		t.Fatalf("零计数应回 1102, 得到 %04X", got)
	}
}

func TestRespondBitOver15(t *testing.T) {
	m := finsmem.New()
	// 位访问 bit>15：地址越界 0x1103。
	if got := respond(t, m, req(finscodec.MRCRead, finscodec.SRCRead, memReq(cioBit(t), 0, 16, 1))).EndCode; got != 0x1103 {
		t.Fatalf("bit>15 应回 1103, 得到 %04X", got)
	}
}

// ---------------------------------------------------------------------------
// Respond：读
// ---------------------------------------------------------------------------

func TestRespondReadWord(t *testing.T) {
	m := finsmem.New()
	m.SetWord("dm", 10, 0xAAAA)
	m.SetWord("dm", 11, 0xBBBB)
	f := respond(t, m, req(finscodec.MRCRead, finscodec.SRCRead, memReq(dmWord(t), 10, 0, 2)))
	if f.EndCode != 0 {
		t.Fatalf("字读应成功, 得到 %04X", f.EndCode)
	}
	want := []byte{0xAA, 0xAA, 0xBB, 0xBB}
	if !bytes.Equal(f.Data, want) {
		t.Fatalf("字读数据 = % X, 想要 % X", f.Data, want)
	}
}

func TestRespondReadBit(t *testing.T) {
	m := finsmem.New()
	// handleRead 位读：从 bit14 起读 4 位（跨字边界），让 pos 达到 16/17，
	// 使 read.bit_mask 的 pos%16 与 pos 不同，真正区分掩码。
	m.SetBit("cio", 0, 14, true)
	m.SetBit("cio", 0, 15, true)
	m.SetBit("cio", 1, 0, true)
	m.SetBit("cio", 1, 1, true)
	f := respond(t, m, req(finscodec.MRCRead, finscodec.SRCRead, memReq(cioBit(t), 0, 14, 4)))
	if f.EndCode != 0 {
		t.Fatalf("位读应成功, 得到 %04X", f.EndCode)
	}
	want := []byte{1, 1, 1, 1}
	if !bytes.Equal(f.Data, want) {
		t.Fatalf("跨字位读数据 = %v, 想要 %v", f.Data, want)
	}
}

func TestRespondReadWordCountTooLarge(t *testing.T) {
	m := finsmem.New()
	// 字计数超过 MaxWords：0x1102。
	if got := respond(t, m, req(finscodec.MRCRead, finscodec.SRCRead,
		memReq(dmWord(t), 0, 0, finscodec.MaxWords+1))).EndCode; got != 0x1102 {
		t.Fatalf("字计数超限应回 1102, 得到 %04X", got)
	}
	// 位计数超过 MaxBits：0x1102。
	if got := respond(t, m, req(finscodec.MRCRead, finscodec.SRCRead,
		memReq(cioBit(t), 0, 0, finscodec.MaxBits+1))).EndCode; got != 0x1102 {
		t.Fatalf("位计数超限应回 1102, 得到 %04X", got)
	}
}

func TestRespondReadWordOutOfRange(t *testing.T) {
	m := finsmem.New()
	// 0xFFFF 起读 2 个字：越过地址空间，0x1103。
	if got := respond(t, m, req(finscodec.MRCRead, finscodec.SRCRead,
		memReq(dmWord(t), 0xFFFF, 0, 2))).EndCode; got != 0x1103 {
		t.Fatalf("字读越界应回 1103, 得到 %04X", got)
	}
}

func TestRespondReadBitOutOfRange(t *testing.T) {
	m := finsmem.New()
	// 0xFFFF 字、bit15 起读 2 位：越过地址空间，0x1103。
	if got := respond(t, m, req(finscodec.MRCRead, finscodec.SRCRead,
		memReq(cioBit(t), 0xFFFF, 15, 2))).EndCode; got != 0x1103 {
		t.Fatalf("位读越界应回 1103, 得到 %04X", got)
	}
}

// ---------------------------------------------------------------------------
// Respond：写
// ---------------------------------------------------------------------------

func TestRespondWriteWord(t *testing.T) {
	m := finsmem.New()
	data := append(memReq(dmWord(t), 20, 0, 2), 0x11, 0x11, 0x22, 0x22)
	f := respond(t, m, req(finscodec.MRCWrite, finscodec.SRCWrite, data))
	if f.EndCode != 0 {
		t.Fatalf("字写应成功, 得到 %04X", f.EndCode)
	}
	if got := m.GetWord("dm", 20); got != 0x1111 {
		t.Fatalf("字 20 = %04X, 想要 1111", got)
	}
	if got := m.GetWord("dm", 21); got != 0x2222 {
		t.Fatalf("字 21 = %04X, 想要 2222", got)
	}
}

func TestRespondWriteBit(t *testing.T) {
	m := finsmem.New()
	// 从 bit0 起写 4 位：1,0,0,1。
	data := append(memReq(cioBit(t), 0, 0, 4), 1, 0, 0, 1)
	if got := respond(t, m, req(finscodec.MRCWrite, finscodec.SRCWrite, data)).EndCode; got != 0 {
		t.Fatalf("位写应成功, 得到 %04X", got)
	}
	if !m.GetBit("cio", 0, 0) || !m.GetBit("cio", 0, 3) || m.GetBit("cio", 0, 1) || m.GetBit("cio", 0, 2) {
		t.Fatal("位写结果不符: 应为 1,0,0,1")
	}
	// 再写一次把 bit0 清掉，验证清位路径。
	data2 := append(memReq(cioBit(t), 0, 0, 1), 0)
	if got := respond(t, m, req(finscodec.MRCWrite, finscodec.SRCWrite, data2)).EndCode; got != 0 {
		t.Fatalf("清位应成功, 得到 %04X", got)
	}
	if m.GetBit("cio", 0, 0) {
		t.Fatal("清位后 bit0 应为 false")
	}
}

func TestRespondWriteBitLengthMismatch(t *testing.T) {
	m := finsmem.New()
	// 位写：count=2 但只给 1 字节数据，0x1002。
	data := append(memReq(cioBit(t), 0, 0, 2), 1)
	if got := respond(t, m, req(finscodec.MRCWrite, finscodec.SRCWrite, data)).EndCode; got != 0x1002 {
		t.Fatalf("位写长度不符应回 1002, 得到 %04X", got)
	}
}

func TestRespondWriteWordLengthMismatch(t *testing.T) {
	m := finsmem.New()
	// 字写：count=2 需 4 字节，只给 3 字节，0x1002。
	data := append(memReq(dmWord(t), 0, 0, 2), 1, 2, 3)
	if got := respond(t, m, req(finscodec.MRCWrite, finscodec.SRCWrite, data)).EndCode; got != 0x1002 {
		t.Fatalf("字写长度不符应回 1002, 得到 %04X", got)
	}
}

func TestRespondWriteWordCountTooLarge(t *testing.T) {
	m := finsmem.New()
	// 字计数超过 MaxWords：数据长度先对齐，再被计数检查拦下，0x1102。
	n := int(finscodec.MaxWords) + 1
	data := append(memReq(dmWord(t), 0, 0, uint16(n)), make([]byte, n*2)...)
	if got := respond(t, m, req(finscodec.MRCWrite, finscodec.SRCWrite, data)).EndCode; got != 0x1102 {
		t.Fatalf("字写计数超限应回 1102, 得到 %04X", got)
	}
}

func TestRespondWriteWordOutOfRange(t *testing.T) {
	m := finsmem.New()
	data := append(memReq(dmWord(t), 0xFFFF, 0, 2), 0, 1, 0, 2)
	if got := respond(t, m, req(finscodec.MRCWrite, finscodec.SRCWrite, data)).EndCode; got != 0x1103 {
		t.Fatalf("字写越界应回 1103, 得到 %04X", got)
	}
}

func TestRespondWriteBitOutOfRange(t *testing.T) {
	m := finsmem.New()
	// 0xFFFF 字、bit15 起写 2 位：越过地址空间，0x1103。
	data := append(memReq(cioBit(t), 0xFFFF, 15, 2), 1, 1)
	if got := respond(t, m, req(finscodec.MRCWrite, finscodec.SRCWrite, data)).EndCode; got != 0x1103 {
		t.Fatalf("位写越界应回 1103, 得到 %04X", got)
	}
}

// TestRespondWriteBitSpanningWords 覆盖「位写跨越字边界」：从 bit14 起写 4 位，
// 前 2 位落在 word0 的高位、后 2 位落在 word1 的低位。
func TestRespondWriteBitSpanningWords(t *testing.T) {
	m := finsmem.New()
	data := append(memReq(cioBit(t), 0, 14, 4), 1, 1, 1, 1)
	if got := respond(t, m, req(finscodec.MRCWrite, finscodec.SRCWrite, data)).EndCode; got != 0 {
		t.Fatalf("跨字位写应成功, 得到 %04X", got)
	}
	if w0 := m.GetWord("cio", 0); w0 != 0xC000 {
		t.Fatalf("word0 高两位应为 1, 得到 %04X", w0)
	}
	if w1 := m.GetWord("cio", 1); w1 != 0x0003 {
		t.Fatalf("word1 低两位应为 1, 得到 %04X", w1)
	}
}
