package facon

import (
	"bytes"
	"io"
	"testing"
)

// fakeStream 是最小的 transport.Stream 实现：按字节从一段固定缓冲区里
// 交货，交货完返回 io.EOF。它能精确控制「一次读到多少」，从而复现现场
// 最常见的两种故障：噪声前缀、一帧分多次到达。
type fakeStream struct {
	buf []byte
	pos int
	// chunk 表示每次 ReadFull(n) 最多返回多少字节（0 表示不限）。
	chunk int
}

func (f *fakeStream) Write(p []byte) error { return nil }

func (f *fakeStream) ReadFull(n int) ([]byte, error) {
	if f.pos >= len(f.buf) {
		return nil, io.EOF
	}
	want := n
	if f.chunk > 0 && want > f.chunk {
		want = f.chunk
	}
	end := f.pos + want
	if end > len(f.buf) {
		end = len(f.buf)
	}
	out := append([]byte(nil), f.buf[f.pos:end]...)
	f.pos = end
	return out, nil
}

func (f *fakeStream) Close() error { return nil }

// 一帧完整到达。
func TestReaderReadsOneFrame(t *testing.T) {
	want := AppendLRC([]byte{STX, '0', '1', '4', '0'})
	r := NewReader(&fakeStream{buf: want})
	got, err := r.Next()
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("frame = % X, want % X", got, want)
	}
}

// 帧分多次到达（每次 1 字节）也必须拼回一整帧。
func TestReaderHandlesSplitDelivery(t *testing.T) {
	want := []byte{0x02, 0x30, 0x31, 0x34, 0x36, 0x30, 0x31, 0x30, 0x41, 0x35,
		0x37, 0x46, 0x43, 0x34, 0x30, 0x30, 0x30, 0x31, 0x38, 0x39, 0x03}
	r := NewReader(&fakeStream{buf: want, chunk: 1})
	got, err := r.Next()
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("frame = % X, want % X", got, want)
	}
}

// STX 之前的噪声（上一轮残留、总线串话）必须被丢弃。
func TestReaderDropsNoisePrefix(t *testing.T) {
	want := AppendLRC([]byte{STX, '0', '1', '3', '0'})
	noisy := append([]byte{0x55, 0xAA, 0x7F}, want...)
	r := NewReader(&fakeStream{buf: noisy})
	got, err := r.Next()
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("frame = % X, want % X", got, want)
	}
	if r.Dropped() != 3 {
		t.Errorf("Dropped = %d, want 3", r.Dropped())
	}
}

// 两帧连续到达：两次 Next 各取一帧，不粘连。
func TestReaderTwoFrames(t *testing.T) {
	f1 := AppendLRC([]byte{STX, '0', '1', '4', '0'})
	f2 := AppendLRC([]byte{STX, '0', '1', '4', '1', '1'})
	r := NewReader(&fakeStream{buf: append(append([]byte(nil), f1...), f2...)})
	got1, err := r.Next()
	if err != nil {
		t.Fatalf("Next#1 failed: %v", err)
	}
	got2, err := r.Next()
	if err != nil {
		t.Fatalf("Next#2 failed: %v", err)
	}
	if !bytes.Equal(got1, f1) || !bytes.Equal(got2, f2) {
		t.Fatalf("frames = % X / % X, want % X / % X", got1, got2, f1, f2)
	}
}

// 迟迟没有 ETX 的超长数据必须被清掉并报错，而不是无限吞字节。
func TestReaderOverlongFrame(t *testing.T) {
	big := make([]byte, MaxFrame+16)
	big[0] = STX
	for i := 1; i < len(big); i++ {
		big[i] = 'A'
	}
	r := NewReader(&fakeStream{buf: big, chunk: 1})
	if _, err := r.Next(); err == nil {
		t.Fatalf("overlong frame should error, got nil")
	}
}

// 流一开始就 EOF。
func TestReaderEOF(t *testing.T) {
	r := NewReader(&fakeStream{})
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("Next on empty stream = %v, want io.EOF", err)
	}
}

// Buffered 暴露尚未消费的残余字节数。Next 每次只按 1 字节从流里取，取到一整帧
// 即停，因此返回一帧后残余恒为 0；未取过也是 0。
func TestReaderBuffered(t *testing.T) {
	want := AppendLRC([]byte{STX, '0', '1', '4', '0'})
	r := NewReader(&fakeStream{buf: want})
	if got := r.Buffered(); got != 0 {
		t.Fatalf("Buffered() on fresh reader = %d, want 0", got)
	}
	got, err := r.Next()
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("frame = % X, want % X", got, want)
	}
	if got := r.Buffered(); got != 0 {
		t.Fatalf("Buffered() after one frame = %d, want 0", got)
	}
}

// 只收到半个帧（有 STX、无 ETX）时流就 EOF：必须把底层错误原样抛出，
// 而不是无限等或当成一帧返回。
func TestReaderPartialFrameEOF(t *testing.T) {
	r := NewReader(&fakeStream{buf: []byte{STX, '0', '1'}})
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("Next on partial frame = %v, want io.EOF", err)
	}
}
