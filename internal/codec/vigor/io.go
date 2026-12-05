package vigor

import (
	"fmt"

	"uic/internal/transport"
)

// Reader 从字节流中按 Vigor 协议分帧取出完整帧（请求或应答）。
//
// 帧边界是 DLE ACK/STX … DLE ETX + 2 字节 BCC，没有长度字段（与 Mewtocol 靠 CR
// 定界同理，但这里的定界符是 DLE ETX 两字节序列，且命令区里的 DLE 以 10 10 出现）。
// 收帧必须只认以 DLE 开头的那一段，其余字节当噪声丢掉，避免半双工总线上迟到的
// 应答被当成本轮结果。
//
// 一个 Reader 只能被一个 goroutine 使用（它持有未消费的残余字节）。
type Reader struct {
	st  transport.Stream
	buf []byte
	// maxFrame 是单帧上限，防止对端一直不回 DLE ETX 时无限吞字节。
	maxFrame int
	dropped  int
}

// NewReader 返回从 st 收帧的 Reader。
func NewReader(st transport.Stream) *Reader {
	return &Reader{st: st, maxFrame: 512}
}

// Buffered 返回尚未被消费的字节数。
func (r *Reader) Buffered() int { return len(r.buf) }

// Dropped 返回被当作噪声丢弃的字节数。
func (r *Reader) Dropped() int { return r.dropped }

// Next 读取下一帧应答/请求。只在「拿到一整帧」或「出错」时返回：
//   - DLE 之前的字节当噪声丢弃；
//   - 拿到 DLE 后，若第二字节是 ACK/STX 则按 FrameLen 定界；否则丢弃该 DLE 继续扫。
func (r *Reader) Next() ([]byte, error) {
	for {
		start := -1
		for i := 0; i+1 < len(r.buf); i++ {
			if r.buf[i] == DLE && (r.buf[i+1] == ACK || r.buf[i+1] == STX) {
				start = i
				break
			}
		}
		if start < 0 {
			// 保留最后一个字节（可能是被拆开的 DLE），其余丢弃。
			if len(r.buf) > 1 {
				r.dropped += len(r.buf) - 1
				r.buf = r.buf[len(r.buf)-1:]
			}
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
		var n int
		var ok bool
		if r.buf[1] == ACK {
			n, ok = FrameLen(r.buf)
		} else {
			n, ok = RequestLen(r.buf)
		}
		if ok {
			frame := append([]byte(nil), r.buf[:n]...)
			r.buf = r.buf[n:]
			return frame, nil
		}
		if len(r.buf) >= r.maxFrame {
			r.dropped += len(r.buf)
			r.buf = nil
			return nil, fmt.Errorf("vigor: no DLE ETX within %d bytes", r.maxFrame)
		}
		chunk, err := r.st.ReadFull(1)
		if err != nil {
			return nil, err
		}
		r.buf = append(r.buf, chunk...)
	}
}
