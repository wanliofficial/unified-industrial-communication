package bacnetmstp

import (
	"io"
	"testing"

	bacnetcodec "uic/internal/codec/bacnet"
)

// countingStream 记录单次 ReadFull 索要的最大字节数，用来证明分帧器在读到
// 「声称很长」的长度字段时没有按声称长度预取。
type countingStream struct {
	buf []byte
	max int
}

func (c *countingStream) Write([]byte) error { return nil }
func (c *countingStream) Close() error       { return nil }
func (c *countingStream) ReadFull(n int) ([]byte, error) {
	if n > c.max {
		c.max = n
	}
	if len(c.buf) < n {
		return nil, io.EOF
	}
	out := append([]byte(nil), c.buf[:n]...)
	c.buf = c.buf[n:]
	return out, nil
}

// mstpHeaderWithLen 造一个头部 CRC 合法、但长度字段可任填的 8 字节帧头。
func mstpHeaderWithLen(typ, dest, src byte, length int) []byte {
	fields := []byte{typ, dest, src, byte(length >> 8), byte(length)}
	return append(append([]byte{bacnetcodec.MSTPPreamble1, bacnetcodec.MSTPPreamble2}, fields...),
		bacnetcodec.CRCHeader(fields))
}

// TestFrameScannerRejectsOversizeLengthBeforeReading 钉住分帧器在按长度字段
// 预取之前就检查 MSTPMaxData：长度字段是 2 字节，对端可声称 502/65535；若先
// `more(need-len)` 再校验，单条畸形头就会让每条连接按声称长度多读至多 64 KiB
// （RS-485 上还会一直等到超时）。
func TestFrameScannerRejectsOversizeLengthBeforeReading(t *testing.T) {
	for _, length := range []int{bacnetcodec.MSTPMaxData + 1, 0xFFFF} {
		st := &countingStream{buf: mstpHeaderWithLen(
			bacnetcodec.FrameDataNotExpectingReply, 0, 128, length)}
		sc := newFrameScanner(st)
		if _, err := sc.next(); err == nil {
			t.Fatalf("length %d: oversize frame accepted", length)
		}
		if st.max > bacnetcodec.MSTPHeaderLen {
			t.Fatalf("length %d: scanner pre-read %d bytes (header is %d); it must reject before reading the body",
				length, st.max, bacnetcodec.MSTPHeaderLen)
		}
	}
}

// TestFrameScannerAcceptsMaxDataLength 钉住上界是「≤ 501」而不是「< 501」：
// 恰好 MSTPMaxData 的合法帧必须能完整读出来。
func TestFrameScannerAcceptsMaxDataLength(t *testing.T) {
	data := make([]byte, bacnetcodec.MSTPMaxData)
	data[0], data[1] = 1, 0 // 至少给 NPDU 的 version+control 两个字节
	frame, err := bacnetcodec.BuildMSTPFrame(bacnetcodec.MSTPFrame{
		Type: bacnetcodec.FrameDataNotExpectingReply, Dest: 0, Src: 128, Data: data,
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	st := &countingStream{buf: frame}
	sc := newFrameScanner(st)
	got, err := sc.next()
	if err != nil {
		t.Fatalf("next: %v", err)
	}
	if len(got.Data) != bacnetcodec.MSTPMaxData {
		t.Fatalf("data len = %d, want %d", len(got.Data), bacnetcodec.MSTPMaxData)
	}
	wantMax := bacnetcodec.MSTPHeaderLen + bacnetcodec.MSTPMaxData + 2
	if st.max > wantMax {
		t.Fatalf("scanner requested %d bytes, want <= %d", st.max, wantMax)
	}
}
