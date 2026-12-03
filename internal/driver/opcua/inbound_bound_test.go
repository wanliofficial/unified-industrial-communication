package opcua

import (
	"context"
	"io"
	"strings"
	"testing"

	ua "uic/internal/codec/opcua"
	"uic/internal/driver"
)

// fakeStream 是一条脚本化的内存流：data 里是要喂给驱动的字节，pos 是已读位置，
// maxRequested 记录驱动向它索要过的最大字节数。ReadFull 绝不按 n 真的分配——
// 数据不够就返回 io.ErrUnexpectedEOF，从而让「驱动是否在分配前就拒绝」变成可
// 观测的断言，而不是靠进程真的吃掉 64 MiB。
type fakeStream struct {
	data         []byte
	pos          int
	maxRequested int
}

func (f *fakeStream) Write([]byte) error { return nil }
func (f *fakeStream) Close() error       { return nil }

func (f *fakeStream) ReadFull(n int) ([]byte, error) {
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

// 服务端发来的 MessageSize 由对端决定，而 transport.Stream.ReadFull 会按它立刻
// make 一段等长缓冲。codec 的 DecodeConnHeader 只拦 >64 MiB；若不在按协商值
// （bufferSize）再收紧，一个失配/恶意的服务端即可让每次读分配至多 64 MiB
// ——「每条连接每轮采集都来一次」就是可观的资源滥用。这里断言：超协商缓冲的
// 报文在 **读正文之前** 就被判为协议错，而不是先分配再解析。
func TestReadSecureMessageRejectsOversizeInbound(t *testing.T) {
	for _, size := range []uint32{bufferSize + 1, 8 << 20, 64 << 20} {
		hdr := ua.ConnHeader{Type: ua.MsgMessage, Chunk: 'F', Size: size}.Encode()
		f := &fakeStream{data: hdr}
		c := &conn{stream: f, deviceID: "dev"}

		_, err := c.readSecureMessage(context.Background())
		if err == nil {
			t.Fatalf("size %d: expected rejection", size)
		}
		if driver.KindOf(err) != driver.ErrProtocol {
			t.Fatalf("size %d: kind = %s, want protocol", size, driver.KindOf(err))
		}
		if !strings.Contains(err.Error(), "exceeds negotiated receive buffer") {
			t.Fatalf("size %d: unexpected error %q", size, err)
		}
		// 修复必须在读正文之前生效：除 8 字节头外不应再向流索要任何字节。
		if f.maxRequested > 8 {
			t.Fatalf("size %d: driver asked the stream for %d bytes — body read must not happen", size, f.maxRequested)
		}
	}
}

// readConnMessage 走的是 HEL/ACK/ERR 这条连接层读路径，是同一个分配点，必须同样
// 收紧（否则攻击者用连接层的超大 ERR/ACK 一样能触发分配）。
func TestReadConnMessageRejectsOversizeInbound(t *testing.T) {
	for _, size := range []uint32{bufferSize + 1, 64 << 20} {
		hdr := ua.ConnHeader{Type: "ACK", Chunk: 'F', Size: size}.Encode()
		f := &fakeStream{data: hdr}
		c := &conn{stream: f, deviceID: "dev"}

		_, _, err := c.readConnMessage(context.Background())
		if err == nil {
			t.Fatalf("size %d: expected rejection", size)
		}
		if driver.KindOf(err) != driver.ErrProtocol {
			t.Fatalf("size %d: kind = %s, want protocol", size, driver.KindOf(err))
		}
		if !strings.Contains(err.Error(), "exceeds negotiated receive buffer") {
			t.Fatalf("size %d: unexpected error %q", size, err)
		}
		if f.maxRequested > 8 {
			t.Fatalf("size %d: driver asked the stream for %d bytes — body read must not happen", size, f.maxRequested)
		}
	}
}

// 边界：恰好等于协商缓冲的报文必须放行大小判定（失败应发生在「读正文」，
// 而非「大小判定」）。这把上界钉在 `size > bufferSize` 而不是 `>=`。
func TestReadSecureMessageAtBufferSizePassesGate(t *testing.T) {
	hdr := ua.ConnHeader{Type: ua.MsgMessage, Chunk: 'F', Size: bufferSize}.Encode()
	f := &fakeStream{data: hdr}
	c := &conn{stream: f, deviceID: "dev"}

	_, err := c.readSecureMessage(context.Background())
	if err == nil {
		t.Fatal("expected a read-body error, got nil")
	}
	if strings.Contains(err.Error(), "exceeds negotiated receive buffer") {
		t.Fatalf("message exactly at bufferSize must pass the size gate, got %q", err)
	}
	// 既然通过了大小判定，就一定尝试过读正文（索要字节数远超 8 字节头）。
	if f.maxRequested <= 8 {
		t.Fatalf("driver should have attempted to read the body at exactly bufferSize, maxRequested=%d", f.maxRequested)
	}
}
