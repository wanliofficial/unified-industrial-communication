package facon

import (
	"fmt"

	"uic/internal/transport"
)

// 本文件是「收帧」这一层，放在 codec 包里而不是驱动里：主站与内置从站
// 需要用**同一份**扫描逻辑。FACON 是全 ASCII 帧、没有长度字段，帧边界
// 只有 STX(02H) 与 ETX(03H)。这让「怎么从一段字节流里认出一帧」成为必须
// 写对、否则症状极罕见的事。

// Reader 从字节流中按 FACON 分帧取出完整帧。
//
// 一个 Reader 只能被一个 goroutine 使用（它持有未消费的残余字节）。
type Reader struct {
	st  transport.Stream
	buf []byte
	// dropped 累计丢弃的噪声字节数，供诊断输出。
	dropped int
}

// NewReader 返回从 st 收帧的 Reader。
func NewReader(st transport.Stream) *Reader {
	return &Reader{st: st}
}

// Buffered 返回尚未被消费的字节数。
func (r *Reader) Buffered() int { return len(r.buf) }

// Dropped 返回被当作噪声丢弃的字节数。
//
// 这个数字值得上报：一条 485 总线上它持续增长，说明有别的设备在串话或
// 波特率对不上；它一直是 0 也不代表链路正常，只是说明没收到过东西。
func (r *Reader) Dropped() int { return r.dropped }

// Next 读取下一帧。只在「拿到一整帧」或「出错」时返回：
//
//   - STX 之前的字节当作噪声丢弃，直到出现一个头；
//   - 调用了 SetDeadline 的流在超时后返回底层错误，本函数不吞它。
func (r *Reader) Next() ([]byte, error) {
	for {
		// 先丢掉头部之前的一切。这一步不能省：它同时也是「上一轮残留」
		// 的唯一屏障——迟到的旧应答若被当成新应答，值会永远滞后一轮。
		start := -1
		for i, c := range r.buf {
			if c == STX {
				start = i
				break
			}
		}
		if start < 0 {
			r.dropped += len(r.buf)
			r.buf = r.buf[:0]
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
		if len(r.buf) >= MaxFrame {
			// 一段一直没有 ETX 的数据：清掉，别让它把后续好帧一起拖死。
			r.dropped += len(r.buf)
			r.buf = r.buf[:0]
			return nil, fmt.Errorf("facon: no frame terminator within %d bytes", MaxFrame)
		}
		chunk, err := r.st.ReadFull(1)
		if err != nil {
			return nil, err
		}
		r.buf = append(r.buf, chunk...)
	}
}
