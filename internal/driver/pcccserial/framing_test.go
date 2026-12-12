package pcccserial

import (
	"context"
	"sync"
	"testing"
	"time"

	pccccodec "uic/internal/codec/pccc"
)

// timeoutErr 模拟串口读超时（实现 Timeout() bool，让 isTimeout 能识别）。
type timeoutErr struct{}

func (timeoutErr) Error() string { return "scripted: timeout" }
func (timeoutErr) Timeout() bool { return true }

// scriptLink 是 byteLink 的脚本化替身：Write 时按 writeIndex 调 handler 决定
// 往「线路」上塞什么字节；ReadFull 从入站缓冲按需取字节，取空则返回超时。
//
// 这样无需真实串口/对端即可驱动 framing 状态机（ACK/NAK/ENQ/轮询）。
type scriptLink struct {
	mu     sync.Mutex
	in     []byte
	writes [][]byte
	// handler(writeIndex, p) 返回本次 Write 后应「从从站回到主站」的字节。
	handler func(writeIndex int, p []byte) []byte
	closed  bool
}

func (l *scriptLink) Write(p []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	cp := append([]byte(nil), p...)
	l.writes = append(l.writes, cp)
	idx := len(l.writes) - 1
	if l.handler != nil {
		l.in = append(l.in, l.handler(idx, p)...)
	}
	return nil
}

func (l *scriptLink) ReadFull(n int) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.in) < n {
		return nil, timeoutErr{}
	}
	b := make([]byte, n)
	copy(b, l.in)
	l.in = l.in[n:]
	return b, nil
}

func (l *scriptLink) Drain() error                  { return nil }
func (l *scriptLink) SetDeadline(t time.Time) error { return nil }
func (l *scriptLink) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	return nil
}

func (l *scriptLink) writeCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.writes)
}

// df1Control 返回线上控制符号（DLE 前缀）。
func df1Control(code byte) []byte { return []byte{df1DLE, code} }

// buildReply 构造一条应答帧（数据区 = status(2) + value(2)）。
func buildReply(t *testing.T, dst, src, cmd byte, tns uint16, data []byte, full bool) []byte {
	t.Helper()
	f, err := pccccodec.BuildFrame(dst, src, cmd, tns, data, pccccodec.ChecksumBCC, full)
	if err != nil {
		t.Fatalf("build reply frame: %v", err)
	}
	return f
}

// TestFramerFullDuplexACKReply 覆盖全双工：发请求 → DLE ACK → 应答帧 → 回 DLE ACK。
func TestFramerFullDuplexACKReply(t *testing.T) {
	replyData := []byte{0x00, 0x00, 0x34, 0x12}
	var reply []byte
	link := &scriptLink{}
	link.handler = func(idx int, p []byte) []byte {
		if idx == 0 {
			// 命令帧后：ACK + 应答帧（同一个入站缓冲）。
			reply = buildReply(t, 0x01, 0x10, cmdProtectedTypedLogicalRW, 1, replyData, true)
			return append(df1Control(df1ACK), reply...)
		}
		return nil // 主站回的最后 ACK，无需响应
	}
	f := newFramer(link, 0x01, 0x10, pccccodec.ChecksumBCC, true)
	got, err := f.RoundTrip(context.Background(), []byte{0xA2, 0x05, 0x07, 0x89, 0x00, 0x00, 0x01})
	if err != nil {
		t.Fatalf("roundtrip: %v", err)
	}
	if len(got) != len(replyData) {
		t.Fatalf("data = % x, want % x", got, replyData)
	}
	for i := range replyData {
		if got[i] != replyData[i] {
			t.Fatalf("data[%d] = %02x, want %02x", i, got[i], replyData[i])
		}
	}
	// 至少两次写：命令 + 结尾 ACK。
	if link.writeCount() < 2 {
		t.Fatalf("writes = %d, want >= 2", link.writeCount())
	}
}

// TestFramerNAKThenRetry 覆盖收到 NAK 后重发并成功。
func TestFramerNAKThenRetry(t *testing.T) {
	replyData := []byte{0x00, 0x00, 0x78, 0x56}
	link := &scriptLink{}
	link.handler = func(idx int, p []byte) []byte {
		switch idx {
		case 0:
			return df1Control(df1NAK) // 第一次 NAK，要求重发
		case 1:
			reply := buildReply(t, 0x01, 0x10, cmdProtectedTypedLogicalRW, 1, replyData, true)
			return append(df1Control(df1ACK), reply...)
		default:
			return nil
		}
	}
	f := newFramer(link, 0x01, 0x10, pccccodec.ChecksumBCC, true)
	got, err := f.RoundTrip(context.Background(), []byte{0xA2, 0x05, 0x07, 0x89, 0x00, 0x00, 0x01})
	if err != nil {
		t.Fatalf("roundtrip: %v", err)
	}
	if len(got) != len(replyData) || got[0] != replyData[0] || got[1] != replyData[1] {
		t.Fatalf("data = % x, want % x", got, replyData)
	}
	if link.writeCount() < 3 {
		t.Fatalf("writes = %d, want >= 3 (NAK + 重发 + ACK)", link.writeCount())
	}
}

// TestFramerRetryExhausted 覆盖持续 NAK 时重试耗尽显式报错。
func TestFramerRetryExhausted(t *testing.T) {
	link := &scriptLink{}
	link.handler = func(idx int, p []byte) []byte { return df1Control(df1NAK) }
	f := newFramer(link, 0x01, 0x10, pccccodec.ChecksumBCC, true)
	_, err := f.RoundTrip(context.Background(), []byte{0xA2, 0x05, 0x07, 0x89, 0x00, 0x00, 0x01})
	if err == nil {
		t.Fatal("持续 NAK 必须报错，不能返回 nil")
	}
	// maxRetry=3 → 4 次尝试（0..3）。
	if got := link.writeCount(); got != 4 {
		t.Fatalf("writes = %d, want 4 attempts", got)
	}
}

// TestFramerHalfDuplexPoll 覆盖半双工：ACK → 轮询 EOT（暂无）→ 再轮询得 SOH+应答。
func TestFramerHalfDuplexPoll(t *testing.T) {
	replyData := []byte{0x00, 0x00, 0x9A, 0xBC}
	pollCount := 0
	link := &scriptLink{}
	link.handler = func(idx int, p []byte) []byte {
		// 区分命令帧（DLE SOH ...）与轮询帧（DLE ENQ ...）。
		if len(p) >= 2 && p[0] == df1DLE && p[1] == df1SOH {
			return df1Control(df1ACK) // 命令帧被 ACK
		}
		if len(p) >= 2 && p[0] == df1DLE && p[1] == df1ENQ {
			pollCount++
			if pollCount == 1 {
				return df1Control(df1EOT) // 尚无消息
			}
			// 有消息：整条半双工应答帧（以 DLE SOH 开头）。
			return buildReply(t, 0x20, 0x00, cmdProtectedTypedLogicalRW, 1, replyData, false)
		}
		return nil
	}
	f := newFramer(link, 0x20, 0x00, pccccodec.ChecksumBCC, false)
	got, err := f.RoundTrip(context.Background(), []byte{0xA2, 0x05, 0x07, 0x89, 0x00, 0x00, 0x01})
	if err != nil {
		t.Fatalf("roundtrip: %v", err)
	}
	if len(got) != len(replyData) {
		t.Fatalf("data = % x, want % x", got, replyData)
	}
	for i := range replyData {
		if got[i] != replyData[i] {
			t.Fatalf("data[%d] = %02x, want %02x", i, got[i], replyData[i])
		}
	}
	if pollCount < 2 {
		t.Fatalf("polls = %d, want >= 2", pollCount)
	}
}

// TestBuildPollFrame 锁定半双工轮询帧 DLE ENQ STN BCC（BCC 覆盖 STN）。
func TestBuildPollFrame(t *testing.T) {
	frame, err := buildPoll(0x20)
	if err != nil {
		t.Fatalf("buildPoll: %v", err)
	}
	want := []byte{df1DLE, df1ENQ, 0x20, 0xE0} // BCC = -0x20 = 0xE0
	if len(frame) != len(want) {
		t.Fatalf("poll = % x, want % x", frame, want)
	}
	for i := range want {
		if frame[i] != want[i] {
			t.Fatalf("poll[%d] = %02x, want %02x", i, frame[i], want[i])
		}
	}
}

// TestBuildPollStuffsDLE 校验 STN=0x10 时轮询帧对 STN 做 DLE 填充且 BCC 只计一次。
func TestBuildPollStuffsDLE(t *testing.T) {
	frame, err := buildPoll(0x10)
	if err != nil {
		t.Fatalf("buildPoll: %v", err)
	}
	// DLE ENQ DLE DLE BCC，BCC = -0x10 = 0xF0。
	want := []byte{df1DLE, df1ENQ, df1DLE, df1DLE, 0xF0}
	if len(frame) != len(want) {
		t.Fatalf("poll = % x, want % x", frame, want)
	}
	for i := range want {
		if frame[i] != want[i] {
			t.Fatalf("poll[%d] = %02x, want %02x", i, frame[i], want[i])
		}
	}
}
