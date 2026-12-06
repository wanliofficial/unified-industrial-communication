package keyence

import (
	"bytes"
	"io"
	"testing"
)

// fakeStream 是最小的 transport.Stream 实现：按字节从一段固定缓冲区里交货，
// 交货完返回 io.EOF。chunk 控制每次 ReadFull(n) 最多返回多少字节，用于
// 复现「一帧分多次到达」。
type fakeStream struct {
	buf   []byte
	pos   int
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

// 应答帧以 CR LF 结束：Reader 按 CR 切帧，下一帧开头把残留 LF 当噪声丢掉。
func TestReaderResponseCRLF(t *testing.T) {
	raw := []byte("+15025 -25400 +00000\r\n")
	r := NewReader(&fakeStream{buf: raw})
	got, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	if want := "+15025 -25400 +00000\r"; string(got) != want {
		t.Fatalf("frame = %q, want %q", string(got), want)
	}
	// 解析后 Data 不含 CRLF。
	resp, err := ParseResponse(got)
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}
	if resp.Data != "+15025 -25400 +00000" {
		t.Fatalf("Data = %q", resp.Data)
	}
}

// 连续的应答（各带 CR LF）之间，残留的 LF 不应污染下一帧。
func TestReaderSkipsDanglingLF(t *testing.T) {
	raw := []byte("OK\r\nCC\r\n")
	r := NewReader(&fakeStream{buf: raw})
	f1, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	if string(f1) != "OK\r" {
		t.Fatalf("frame1 = %q, want \"OK\\r\"", string(f1))
	}
	f2, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	if string(f2) != "CC\r" {
		t.Fatalf("frame2 = %q, want \"CC\\r\"", string(f2))
	}
}

// 命令帧只有 CR：Reader 不应把后面的下一帧吞进来。
func TestReaderCommandCR(t *testing.T) {
	raw := []byte("RDS DM200.S 3\rCQ\r")
	r := NewReader(&fakeStream{buf: raw})
	f1, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	if want := "RDS DM200.S 3\r"; string(f1) != want {
		t.Fatalf("frame1 = %q, want %q", string(f1), want)
	}
	f2, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	if want := "CQ\r"; string(f2) != want {
		t.Fatalf("frame2 = %q, want %q", string(f2), want)
	}
}

// 一帧分多次（每次 1 字节）到达时仍能拼出完整帧。
func TestReaderSplitDelivery(t *testing.T) {
	raw := []byte("OK\r\n")
	r := NewReader(&fakeStream{buf: raw, chunk: 1})
	got, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "OK\r" {
		t.Fatalf("frame = %q, want \"OK\\r\"", string(got))
	}
}

// CR 之后紧跟的不是 LF（下一条命令）时，不贪吃下一帧。
func TestReaderNoLFAfterCR(t *testing.T) {
	raw := []byte("OK\rCC\r")
	r := NewReader(&fakeStream{buf: raw})
	f1, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	if string(f1) != "OK\r" {
		t.Fatalf("frame1 = %q, want \"OK\\r\"", string(f1))
	}
	f2, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	if string(f2) != "CC\r" {
		t.Fatalf("frame2 = %q, want \"CC\\r\"", string(f2))
	}
}

// 一直不回 CR 时不会无限吞字节，按上限清空并报错。
func TestReaderOverflow(t *testing.T) {
	raw := bytes.Repeat([]byte("A"), MaxFrame+10)
	r := NewReader(&fakeStream{buf: raw})
	if _, err := r.Next(); err == nil {
		t.Fatal("expected overflow error, got nil")
	}
}
