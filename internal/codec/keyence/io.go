// 本文件是「收帧」这一层。上位链路没有长度字段、没有二进制同步字，唯一的
// 边界就是 CR（命令结束）与 CR LF（应答结束）——这让「怎么从一段字节流
// 里认出一帧」必须写对，否则症状是「值看起来合理但整体滞后一轮」。
//
// 与 Mewtocol 的 Reader 有一个关键差别：Mewtocol 有帧头 `%`，可以在字节
// 流里定位帧首；上位链路**没有任何帧头**，命令和应答都是「一段文本 + CR」。
// 因此这里按「读到 CR 即一帧结束，随后若有 LF 一并消费」分帧，靠驱动侧
// 的 Drain（每轮先排空残留）保证不会对到上一轮的迟到应答。
package keyence

import (
	"fmt"

	"uic/internal/transport"
)

// Reader 从字节流中按 CR / CR LF 分帧取出完整帧。
//
// 一个 Reader 只能被一个 goroutine 使用（它持有未消费的残余字节）。
type Reader struct {
	st  transport.Stream
	buf []byte
	// maxFrame 是单帧上限，防止对端（或噪声）一直不回 CR 时无限吞字节。
	maxFrame int
	// dropped 累计被丢弃的噪声字节数，供诊断输出。
	dropped int
}

// NewReader 返回从 st 收帧的 Reader。
func NewReader(st transport.Stream) *Reader {
	return &Reader{st: st, maxFrame: MaxFrame}
}

// Buffered 返回尚未被消费的字节数。
func (r *Reader) Dropped() int { return r.dropped }

// Next 读取下一帧：读到 CR(0x0D) 为止（含 CR）。
//
// 应答的 CR 之后会紧跟一个 LF(0x0A)。本实现**不把 LF 纳入当帧**，而是在
// 下一次取帧时把开头的任何 CR/LF 当噪声丢掉——因为命令帧只有 CR、应答帧
// 有 CR LF，两者必须用同一套分帧规则；若这里贪吃 LF，遇到只有 CR 的命令
// 帧就会阻塞在「等一个永不会来的 LF」上。丢 LF 的代价为零（Parse* 两侧
// 本就 Trim 掉 CR/LF）。
func (r *Reader) Next() ([]byte, error) {
	for {
		// 丢掉帧首的 CR/LF 噪声（上一帧应答残留的 LF）。
		for len(r.buf) > 0 && (r.buf[0] == CmdEnd || r.buf[0] == '\n') {
			r.dropped++
			r.buf = r.buf[1:]
		}
		if i := indexByte(r.buf, CmdEnd); i >= 0 {
			frame := append([]byte(nil), r.buf[:i+1]...)
			r.buf = r.buf[i+1:]
			return frame, nil
		}
		if len(r.buf) >= r.maxFrame {
			// 一段一直没有 CR 的数据：清掉，别让它把后续好帧一起拖死。
			r.dropped += len(r.buf)
			r.buf = nil
			return nil, fmt.Errorf("keyence: no CR within %d bytes", r.maxFrame)
		}
		chunk, err := r.st.ReadFull(1)
		if err != nil {
			return nil, err
		}
		r.buf = append(r.buf, chunk...)
	}
}

// indexByte 返回 b 中第一个 c 的下标，未找到返回 -1。
//
// 不直接用 bytes.IndexByte 是为了让本包零依赖（bytes 其实也是标准库，
// 但保持「只有 transport 一个外部引用」的形态，与 mewtocol 的 io.go 对齐）。
func indexByte(b []byte, c byte) int {
	for i := range b {
		if b[i] == c {
			return i
		}
	}
	return -1
}
