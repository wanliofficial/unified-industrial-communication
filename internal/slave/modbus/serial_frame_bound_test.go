package modbus

import (
	"os"
	"testing"
	"time"

	mb "uic/internal/codec/modbus"
)

// memSerial 是一个「字节都已在缓冲里」的假串口：ReadFull 从这里取，取完就
// 返回 os.ErrDeadlineExceeded（模拟「对端不再发字节」）。它记录被读走的字节数
// n，测试据此断言分帧器在读满上限后立刻停手，而不是把整条总线上的垃圾读完。
//
// 用内存缓冲而不是 net.Pipe：我们需要的是「有远超上限的字节可读」这个确定性
// 场景，net.Pipe 的同步阻塞只会把测试变脆。
type memSerial struct {
	buf []byte
	n   int
}

func (m *memSerial) Write([]byte) error          { return nil }
func (m *memSerial) Close() error                { return nil }
func (m *memSerial) SetDeadline(time.Time) error { return nil }
func (m *memSerial) Drain() error                { return nil }

func (m *memSerial) ReadFull(n int) ([]byte, error) {
	if m.n+n > len(m.buf) {
		// io.ReadFull 语义：不足 n 字节就是错误。分帧器只把
		// os.ErrDeadlineExceeded 当作「超时」而非链路故障。
		return nil, os.ErrDeadlineExceeded
	}
	out := make([]byte, n)
	copy(out, m.buf[m.n:m.n+n])
	m.n += n
	return out, nil
}

// 这几个测试钉住串口从站分帧器的**长度上界**：总线上不可信的字节（噪声、
// 故障设备的持续吐字节、或被写坏的长度字段）只允许被读到帧上限为止，绝不
// 能无界缓冲。
//
//   - RTU：未知功能码无法推导帧长，只能「读到静默 + 上限兜底」；已知功能码
//     （FC15/16）的字节数字段被写坏时会算出一个超过 RTUMaxFrame 的帧长，必须
//     直接丢弃而不是照着它去读一段不存在的长帧（否则会把后续请求一起吞掉）。
//   - ASCII：以 ':' 起始后一直读，直到 CRLF 或上限；没有 CRLF 的持续字节流
//     必须在 ASCIIMaxFrame 处截断。
//
// 此前这三条路径都没有测试，改动（放宽/删除上界）不会被发现。

// TestReadRTUFrameBoundsUnknownFuncCode：未知功能码 + 超过 RTUMaxFrame 的
// 持续字节流，分帧器必须在读到上限时返回 nil（丢弃该帧），且消费的字节数
// 不超过 RTUMaxFrame。
func TestReadRTUFrameBoundsUnknownFuncCode(t *testing.T) {
	// first 是已读到的单元地址；之后全是未知功能码 0x99。
	spew := make([]byte, mb.RTUMaxFrame+50)
	for i := range spew {
		spew[i] = 0x99
	}
	st := &memSerial{buf: spew}
	s := &Server{gap: 5 * time.Millisecond}

	frame, err := s.readRTUFrame(st, []byte{0x01})
	if err != nil {
		t.Fatalf("readRTUFrame: %v", err)
	}
	if frame != nil {
		t.Fatalf("overlong unknown-FC frame must be dropped, got %d-byte frame", len(frame))
	}
	if st.n > mb.RTUMaxFrame {
		t.Fatalf("consumed %d bytes, want <= RTUMaxFrame (%d): the frame cap is not bounding the read",
			st.n, mb.RTUMaxFrame)
	}
}

// TestReadRTUFrameRejectsCorruptByteCount：FC16 的字节数字段被写成 0xFF 时，
// 推导出的帧长（9+255=264）超过 RTUMaxFrame；分帧器必须立刻丢弃，绝不能
// 按这个长度去读 257 字节的「正文」（那会把下一帧一起吞掉）。
func TestReadRTUFrameRejectsCorruptByteCount(t *testing.T) {
	// 布局：unit=0x01（作为 first 传入），FC=0x10，起始 2 字节，数量 2 字节，
	// 字节数=0xFF（在偏移 6）。后面再塞足量字节，让「照着坏长度读」的变异体
	// 有东西可读、从而在消费字节数上暴露出来。
	body := []byte{
		0x10,       // FC = FCWriteMultipleRegs
		0x00, 0x00, // 起始地址
		0x00, 0x01, // 数量
		0xFF, // 字节数（坏值）
	}
	// 至少补足「按坏长度读满」所需的字节（want-7 = 9+255-7 = 257），多给一些：
	// 这样「照着坏长度读」的变异体会真的读出一帧并返回非 nil，被断言抓住；
	// 若缓冲不足，变异体会退化成「读超时→返回 nil」，测试就失去区分力。
	body = append(body, make([]byte, mb.RTUMaxFrame+16)...)
	st := &memSerial{buf: body}
	s := &Server{gap: 5 * time.Millisecond}

	frame, err := s.readRTUFrame(st, []byte{0x01})
	if err != nil {
		t.Fatalf("readRTUFrame: %v", err)
	}
	if frame != nil {
		t.Fatalf("corrupt byte count (want>RTUMaxFrame) must be dropped, got %d-byte frame", len(frame))
	}
	// 只读到能算出帧长的那 7 字节（first + 6）就该停手；不应继续读 257 字节。
	if st.n > 7 {
		t.Fatalf("consumed %d bytes for a bogus byte count, want <= 7 (must not read a non-existent long frame)", st.n)
	}
}

// TestReadASCIIFrameBoundsOverlongFrame：没有 CRLF 的持续字节流必须在
// ASCIIMaxFrame 处截断，返回 nil，且消费字节数不超过上限。
func TestReadASCIIFrameBoundsOverlongFrame(t *testing.T) {
	spew := make([]byte, mb.ASCIIMaxFrame+50)
	for i := range spew {
		spew[i] = 'A' // 不是 '\n'，所以只能靠长度上限收口
	}
	st := &memSerial{buf: spew}
	s := &Server{gap: 5 * time.Millisecond}

	frame, err := s.readASCIIFrame(st)
	if err != nil {
		t.Fatalf("readASCIIFrame: %v", err)
	}
	if frame != nil {
		t.Fatalf("overlong ASCII frame must be dropped, got %d-byte frame", len(frame))
	}
	if st.n > mb.ASCIIMaxFrame {
		t.Fatalf("consumed %d bytes, want <= ASCIIMaxFrame (%d): the frame cap is not bounding the read",
			st.n, mb.ASCIIMaxFrame)
	}
}
