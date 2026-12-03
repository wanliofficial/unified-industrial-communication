package s7

import (
	"context"
	"io"
	"strings"
	"testing"

	s7codec "uic/internal/codec/s7"
	"uic/internal/driver"
)

// tpktFakeStream 是一条脚本化内存流：data 是喂给驱动的字节，maxRequested 记录
// 驱动索要过的最大字节数。ReadFull 数据不够就返回 io.ErrUnexpectedEOF——绝不按
// n 真的分配——从而把「驱动是否在读正文前就拒绝」变成可观测的断言。
type tpktFakeStream struct {
	data         []byte
	pos          int
	maxRequested int
}

func (f *tpktFakeStream) Write([]byte) error { return nil }
func (f *tpktFakeStream) Close() error       { return nil }

func (f *tpktFakeStream) ReadFull(n int) ([]byte, error) {
	if n > f.maxRequested {
		f.maxRequested = n
	}
	if n < 0 || f.pos+n > len(f.data) {
		return nil, io.ErrUnexpectedEOF
	}
	b := append([]byte(nil), f.data[f.pos:f.pos+n]...)
	f.pos += n
	return b, nil
}

// TPKT 长度字段由对端给出；readFrame 必须把它收紧到 [4, 8192]，否则一条声称
// 65535 字节的坏帧会让驱动按声称长度分配并等到超时。这里注入只有 4 字节头、
// 长度字段畸形的帧，断言驱动在读正文前就判协议错。
func TestReadFrameRejectsOversizeTPKTLength(t *testing.T) {
	for _, tc := range []struct {
		name string
		n    int
	}{
		{"below min (0)", 0},
		{"below min (3)", 3},
		{"above max (8193)", 8193},
		{"max uint16", 65535},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hdr := []byte{s7codec.TPKTVersion, 0, byte(tc.n >> 8), byte(tc.n)}
			f := &tpktFakeStream{data: hdr}
			c := &conn{stream: f, deviceID: "dev"}

			_, err := c.readFrame(context.Background())
			if err == nil {
				t.Fatal("expected rejection")
			}
			if driver.KindOf(err) != driver.ErrProtocol {
				t.Fatalf("kind = %s, want protocol", driver.KindOf(err))
			}
			if !strings.Contains(err.Error(), "tpkt length") {
				t.Fatalf("unexpected error %q", err)
			}
			// 修复必须在读正文之前生效：除 4 字节头外不应再向流索要任何字节。
			if f.maxRequested > 4 {
				t.Fatalf("driver asked the stream for %d bytes — body read must not happen", f.maxRequested)
			}
		})
	}
}

// 边界：长度恰为 4（空帧）与 8192（上限）时必须放行，钉住判定是
// `n < 4 || n > 8192` 而不是任一侧写成 <=/>=。
func TestReadFrameAcceptsBoundaryTPKTLength(t *testing.T) {
	t.Run("n=4 empty frame", func(t *testing.T) {
		hdr := []byte{s7codec.TPKTVersion, 0, 0, 4}
		f := &tpktFakeStream{data: hdr}
		c := &conn{stream: f, deviceID: "dev"}
		got, err := c.readFrame(context.Background())
		if err != nil {
			t.Fatalf("n=4 must pass: %v", err)
		}
		if len(got) != 4 {
			t.Fatalf("frame = %d bytes, want 4", len(got))
		}
	})
	t.Run("n=8192 upper bound", func(t *testing.T) {
		frame := make([]byte, 8192)
		frame[0] = s7codec.TPKTVersion
		frame[2] = byte(8192 >> 8)
		frame[3] = byte(8192 & 0xff)
		f := &tpktFakeStream{data: frame}
		c := &conn{stream: f, deviceID: "dev"}
		got, err := c.readFrame(context.Background())
		if err != nil {
			t.Fatalf("n=8192 must pass: %v", err)
		}
		if len(got) != 8192 {
			t.Fatalf("frame = %d bytes, want 8192", len(got))
		}
	})
}
