package iec101

// 本文件补齐 frame.go / io.go 的边角分支：FuncName 两侧全部命名功能码与未知兜底、
// Frame.String 的单字节 ack/nack、parseLinkAddr 的各宽度与错误、BuildSingle、
// parseVariable 的坏结束符/坏校验和、以及收帧层 Reader 的 Reset/缓冲溢出/读错误/
// WriteFrame。既有测试钉了黄金字节与往返，但这些防御与方法分支此前没有逐一覆盖。

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"uic/internal/transport"
)

// ---------------------------------------------------------------------------
// FuncName：主站与从站两侧的全部命名功能码 + 未知兜底
// ---------------------------------------------------------------------------

func TestFuncNamePrimaryAll(t *testing.T) {
	cases := []struct {
		fc   byte
		want string
	}{
		{FCResetLink, "reset-link"},
		{FCResetProcess, "reset-process"},
		{FCSendConfirm, "send-confirm"},
		{FCSendNoReply, "send"},
		{FCRequestAccess, "request-access"},
		{FCRequestLinkStatus, "link-status"},
		{FCRequestClass1, "req-class1"},
		{FCRequestClass2, "req-class2"},
		{99, "primary-99"}, // 未收录码走兜底
	}
	for _, c := range cases {
		if got := FuncName(true, c.fc); got != c.want {
			t.Fatalf("FuncName(primary, %d) = %q, want %q", c.fc, got, c.want)
		}
	}
}

func TestFuncNameSecondaryAll(t *testing.T) {
	cases := []struct {
		fc   byte
		want string
	}{
		{FCAck, "ack"},
		{FCNack, "nack"},
		{FCUserData, "user-data"},
		{FCNoData, "no-data"},
		{FCLinkStatus, "link-status"},
		{99, "secondary-99"}, // 未收录码走兜底
	}
	for _, c := range cases {
		if got := FuncName(false, c.fc); got != c.want {
			t.Fatalf("FuncName(secondary, %d) = %q, want %q", c.fc, got, c.want)
		}
	}
}

// ---------------------------------------------------------------------------
// Frame.String：单字节帧的 ack/nack/其它
// ---------------------------------------------------------------------------

func TestFrameStringSingle(t *testing.T) {
	if s := (Frame{Kind: KindSingle, Byte: AckByte}).String(); s != "single ack" {
		t.Fatalf("ack String = %q", s)
	}
	if s := (Frame{Kind: KindSingle, Byte: NackByte}).String(); s != "single nack" {
		t.Fatalf("nack String = %q", s)
	}
	if s := (Frame{Kind: KindSingle, Byte: 0x00}).String(); s != "single" {
		t.Fatalf("other single String = %q", s)
	}
}

// ---------------------------------------------------------------------------
// parseLinkAddr：各宽度的正路与错误分支（直喂）
// ---------------------------------------------------------------------------

func TestParseLinkAddrWidths(t *testing.T) {
	// 0 字节：恒为 0，无论传入什么。
	if a, err := parseLinkAddr(nil, 0); a != 0 || err != nil {
		t.Fatalf("size 0 = %d, %v", a, err)
	}
	// 1 字节：正路。
	if a, err := parseLinkAddr([]byte{0x2A}, 1); a != 0x2A || err != nil {
		t.Fatalf("size 1 = %d, %v", a, err)
	}
	// 1 字节：内容不足。
	if _, err := parseLinkAddr(nil, 1); err == nil {
		t.Fatal("size 1 truncated must error")
	}
	// 2 字节：小端正路。
	if a, err := parseLinkAddr([]byte{0x34, 0x12}, 2); a != 0x1234 || err != nil {
		t.Fatalf("size 2 = 0x%04X, %v", a, err)
	}
	// 2 字节：内容不足。
	if _, err := parseLinkAddr([]byte{0x34}, 2); err == nil {
		t.Fatal("size 2 truncated must error")
	}
	// 非法宽度。
	if _, err := parseLinkAddr(nil, 3); err == nil {
		t.Fatal("size 3 must error")
	}
}

// ---------------------------------------------------------------------------
// BuildSingle：肯定/否定确认
// ---------------------------------------------------------------------------

func TestBuildSingle(t *testing.T) {
	if got := BuildSingle(true); len(got) != 1 || got[0] != AckByte {
		t.Fatalf("BuildSingle(true) = % X, want E5", got)
	}
	if got := BuildSingle(false); len(got) != 1 || got[0] != NackByte {
		t.Fatalf("BuildSingle(false) = % X, want A2", got)
	}
}

// ---------------------------------------------------------------------------
// parseVariable：坏结束符、坏校验和（结构其余字段合法）
// ---------------------------------------------------------------------------

func TestParseVariableBadEndAndChecksum(t *testing.T) {
	base := []byte{
		0x68, 0x0B, 0x0B, 0x68, 0x08, 0x0C, 0x00,
		0x65, 0x01, 0x0A, 0x0C, 0x00, 0x00, 0x00, 0x05,
		0x95, 0x16,
	}
	// 坏结束符：最后一字节不是 0x16。
	badEnd := append([]byte(nil), base...)
	badEnd[len(badEnd)-1] = 0x17
	if _, err := ParseAt(badEnd, 2); err == nil {
		t.Fatal("bad end byte must error")
	}
	// 坏校验和：倒数第二字节改掉，其余结构合法。
	badCS := append([]byte(nil), base...)
	badCS[len(badCS)-2] ^= 0xFF
	if _, err := ParseAt(badCS, 2); err == nil {
		t.Fatal("bad checksum must error")
	}
}

// ---------------------------------------------------------------------------
// Reader：Reset、缓冲溢出保护、读错误传播、WriteFrame
// ---------------------------------------------------------------------------

func TestReaderReset(t *testing.T) {
	r := NewReader(&sliceStream{}, 1)
	r.buf = []byte{0x01, 0x02, 0x03}
	if r.Buffered() != 3 {
		t.Fatalf("Buffered = %d, want 3", r.Buffered())
	}
	r.Reset()
	if r.Buffered() != 0 {
		t.Fatalf("after Reset Buffered = %d, want 0", r.Buffered())
	}
}

// TestReaderBufferOverflowGuard：缓冲超过 maxFrame 仍凑不出一帧时，Next 必须
// 报错并清空缓冲，而不是无限读下去。用非默认的小 maxFrame 触发这条保护——
// 默认 MaxLen(261) 恰等于单帧上限，正常路径到不了这里，因此这是一个「防御
// 上限」而非「常态路径」的分支。
func TestReaderBufferOverflowGuard(t *testing.T) {
	// L=255 的可变帧需 261 字节，这里只给 5 字节 → 永远 ErrIncomplete。
	short := []byte{0x68, 0xFF, 0xFF, 0x68, 0x08}
	r := &Reader{st: &sliceStream{}, addrSize: 0, maxFrame: 4, buf: append([]byte(nil), short...)}
	fr, err := r.Next()
	if err == nil {
		t.Fatal("buffer overflow must error")
	}
	if fr.Kind != KindFixed || fr.Ctrl.Func != FCResetLink {
		t.Fatalf("frame = %+v", fr)
	}
	if r.Buffered() != 0 {
		t.Fatalf("overflow must clear buffer, Buffered = %d", r.Buffered())
	}
}

// TestReaderNextReadError：缓冲里是一帧的开头（ErrIncomplete），底层流在要
// 补齐字节时返回超时——Next 必须把底层错误原样返回，不吞掉。
func TestReaderNextReadError(t *testing.T) {
	r := &Reader{st: &sliceStream{}, addrSize: 0, maxFrame: MaxLen, buf: []byte{0x68}}
	_, err := r.Next()
	if err == nil {
		t.Fatal("expected read error from empty stream")
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
}

// TestWriteFrame：空帧必须被拒（不能下发空字节），正常帧必须原样写进底层流。
func TestWriteFrame(t *testing.T) {
	// 空帧：直接报「空帧」错误。用 Write 恒成功的流——若去掉这道校验，
	// WriteFrame 会转而调用 st.Write(nil) 并返回 nil（成功），本断言随即失败。
	if err := WriteFrame(&sliceStream{}, nil); err == nil {
		t.Fatal("empty frame must error")
	}
	// 正常帧：把字节写进底层流并校验内容一致。
	frame, err := BuildFixed(Control{Func: FCResetLink}, 0, 0)
	if err != nil {
		t.Fatalf("BuildFixed: %v", err)
	}
	ws := &recordStream{}
	if err := WriteFrame(ws, frame); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	if !bytes.Equal(ws.written, frame) {
		t.Fatalf("written = % X, want % X", ws.written, frame)
	}
}

// recordStream 记录 Write 下发的字节。
type recordStream struct{ written []byte }

func (s *recordStream) Write(p []byte) error {
	s.written = append([]byte(nil), p...)
	return nil
}
func (s *recordStream) ReadFull(int) ([]byte, error) { return nil, os.ErrDeadlineExceeded }
func (s *recordStream) Close() error                 { return nil }

var _ transport.Stream = (*recordStream)(nil)
