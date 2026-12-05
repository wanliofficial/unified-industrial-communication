package inovancelink

import (
	"fmt"

	"uic/internal/transport"
)

// 本文件是「收帧」这一层，放在 codec 包里而不是驱动里：内置从站与主站
// 需要用同一份帧边界逻辑。FX-Links 应答是全 ASCII、以 STX 起、以 ETX 后
// 跟 2 字节 SUM 止；收帧必须只认以 STX 开头的那一段，其余字节当噪声丢掉，
// 否则半双工总线上一次迟到的应答会被当成本轮结果（值看起来合理但滞后）。

// Reader 从字节流中按 FX-Links 应答分帧取出完整帧。
// 一个 Reader 只能被一个 goroutine 使用（它持有未消费的残余字节）。
type Reader struct {
	st  transport.Stream
	buf []byte
	// dropped 累计丢弃的噪声字节数，供诊断输出。
	dropped int
}

// NewReader 返回从 st 收应答帧的 Reader。
func NewReader(st transport.Stream) *Reader { return &Reader{st: st} }

// Buffered 返回尚未被消费的字节数。
func (r *Reader) Buffered() int { return len(r.buf) }

// Dropped 返回被当作噪声丢弃的字节数。
func (r *Reader) Dropped() int { return r.dropped }

// Next 读取下一帧应答。只在「拿到一整帧」或「出错」时返回：
//   - STX 之前的字节当噪声丢弃，直到出现 STX；
//   - 拿到 STX 后，按 FrameLen（扫到 ETX + 2 字节 SUM）定界；
//   - 超 maxFrame 仍未定界则清缓冲报错（不静默吞字节）。
func (r *Reader) Next() ([]byte, error) {
	for {
		start := -1
		for i, c := range r.buf {
			if c == STX {
				start = i
				break
			}
		}
		if start < 0 {
			r.dropped += len(r.buf)
			r.buf = nil
			chunk, err := r.st.ReadFull(1)
			if err != nil {
				return nil, err
			}
			r.buf = append(r.buf, chunk...)
			continue
		}
		if start > 0 {
			r.dropped += start
			r.buf = r.buf[start:]
		}
		if n, ok := FrameLen(r.buf); ok {
			frame := append([]byte(nil), r.buf[:n]...)
			r.buf = r.buf[n:]
			return frame, nil
		}
		if len(r.buf) >= maxFrame {
			r.dropped += len(r.buf)
			r.buf = nil
			return nil, fmt.Errorf("inovancelink: no ETX+SUM within %d bytes", maxFrame)
		}
		chunk, err := r.st.ReadFull(1)
		if err != nil {
			return nil, err
		}
		r.buf = append(r.buf, chunk...)
	}
}
