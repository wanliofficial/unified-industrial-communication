package opcua

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

// 这一组针对解码器/编码器的边界：提前结束、非法长度、上界拒绝。
// 解码器是「带错误状态」的——任一步失败后后续读取返回零值，只在末尾查
// Err()；所以这里逐条把畸形输入喂进去，确认错误被记录而不是 panic 或越界。

func TestBufferTruncatedReaders(t *testing.T) {
	// 空输入：Byte/U16/U32/U64/String/ByteString/Time 全部走 take 越界分支，
	// Err() 记录 ErrShort，读取返回零值。
	cases := []struct {
		name string
		fn   func(d *decoder)
	}{
		{"Byte", func(d *decoder) { _ = d.Byte() }},
		{"Bool", func(d *decoder) { _ = d.Bool() }},
		{"U16", func(d *decoder) { _ = d.U16() }},
		{"U32", func(d *decoder) { _ = d.U32() }},
		{"U64", func(d *decoder) { _ = d.U64() }},
		{"I16", func(d *decoder) { _ = d.I16() }},
		{"String", func(d *decoder) { _ = d.String() }},
		{"ByteString", func(d *decoder) { _ = d.ByteString() }},
		{"Time", func(d *decoder) { _ = d.Time() }},
		{"Skip", func(d *decoder) { d.Skip(4) }},
	}
	for _, c := range cases {
		d := newDecoder(nil)
		c.fn(d)
		if !errors.Is(d.Err(), ErrShort) {
			t.Fatalf("%s on empty: got err %v, want ErrShort", c.name, d.Err())
		}
	}
}

func TestBufferStringInvalidLength(t *testing.T) {
	// int32 长度 -2：比 null（-1）还小，是明确非法，必须报错而不是当空串。
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, 0xFFFFFFFE) // -2
	d := newDecoder(b)
	if got := d.String(); got != "" {
		t.Fatalf("got %q want empty", got)
	}
	if d.Err() == nil {
		t.Fatal("string length -2 must error")
	}
}

func TestBufferByteStringInvalidLengthAndTruncation(t *testing.T) {
	// 非法长度 -2。
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, 0xFFFFFFFE)
	d := newDecoder(b)
	if d.ByteString() != nil || d.Err() == nil {
		t.Fatalf("bytes length -2: got %v %v", d.ByteString(), d.Err())
	}

	// 合法长度但正文不足：take 越界，返回 nil 并记录 ErrShort。
	d2 := newDecoder([]byte{10, 0, 0, 0, 1, 2, 3})
	if got := d2.ByteString(); got != nil {
		t.Fatalf("truncated bytes: got %v want nil", got)
	}
	if !errors.Is(d2.Err(), ErrShort) {
		t.Fatalf("truncated bytes err = %v, want ErrShort", d2.Err())
	}
}

func TestEncoderSkipWritesZeroBytes(t *testing.T) {
	e := &encoder{}
	e.U32(1)
	e.Skip(4)
	e.U32(2)
	want := []byte{1, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0}
	if got := e.Bytes(); !bytes.Equal(got, want) {
		t.Fatalf("skip = % x, want % x", got, want)
	}
}

func TestDecodeArrayLenRejectsOverLimit(t *testing.T) {
	// 声明 1000 个元素但上界只有 10：必须拒绝，防止坏报文触发巨量分配。
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, 1000)
	d := newDecoder(b)
	if n := d.decodeArrayLen(10); n != 0 {
		t.Fatalf("over-limit len = %d, want 0", n)
	}
	if d.Err() == nil {
		t.Fatal("over-limit array length must error")
	}

	// 上界内（含 == max）都接受，避免把合法数组误杀。
	ok := make([]byte, 4)
	binary.LittleEndian.PutUint32(ok, 10)
	dok := newDecoder(ok)
	if n := dok.decodeArrayLen(10); n != 10 || dok.Err() != nil {
		t.Fatalf("boundary len = %d err=%v", n, dok.Err())
	}

	// 上界内的负数/零长度都归一到 0（null 数组），且不报错。
	for _, raw := range []uint32{0, 0xFFFFFFFF} { // 0 和 -1
		dd := newDecoder([]byte{byte(raw), byte(raw >> 8), byte(raw >> 16), byte(raw >> 24)})
		if n := dd.decodeArrayLen(10); n != 0 {
			t.Fatalf("len %d: got %d want 0", int32(raw), n)
		}
		if dd.Err() != nil {
			t.Fatalf("len %d: unexpected err %v", int32(raw), dd.Err())
		}
	}
}
