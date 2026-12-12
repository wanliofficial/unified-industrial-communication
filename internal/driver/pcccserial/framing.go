package pcccserial

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	pccccodec "uic/internal/codec/pccc"
	"uic/internal/driver"
)

// DF1 控制字符（1770-6.5.16 Table 2.A/2.B）。响应符号在线上是 DLE 前缀的，
// 例如 ACK 发送为 10 06、NAK 为 10 0F、ENQ 为 10 05。NAK 是 0x0F 而不是 0x15。
const (
	df1DLE byte = 0x10
	df1STX byte = 0x02
	df1ETX byte = 0x03
	df1SOH byte = 0x01
	df1EOT byte = 0x04
	df1ENQ byte = 0x05
	df1ACK byte = 0x06
	df1NAK byte = 0x0F

	// PCCC 链路命令字节（DF1 命令字段）。
	cmdProtectedTypedLogicalRW byte = 0x0F
)

// byteLink 是 framing 层需要的串口能力集合。transport.Stream 满足它；
// 测试可注入脚本化替身。ReadFull 必须「读满 n 字节或超时」。
type byteLink interface {
	ReadFull(n int) ([]byte, error)
	Write(p []byte) error
	Drain() error
	SetDeadline(t time.Time) error
	Close() error
}

// framer 在共享串口上实现一次 DF1 请求-应答往返。它不持总线锁——总线锁由
// 上层 conn 通过 serialport.Ref 持有。
type framer struct {
	link       byteLink
	dst        byte // DST（全双工）或 STN（半双工）
	src        byte // SRC
	cs         pccccodec.Checksum
	fullDuplex bool
	maxRetry   int
	tns        uint16

	// setRTS 在 rtscts 模式翻转方向；nil 表示不碰 modem 线（adapter/none）。
	setRTS func(on bool) error

	// pending 是 read1 的回退缓冲。半双工 poll 用 readSymbol 读掉了从站
	// 消息帧起始的 DLE SOH，但随后的 readRawFrame 需要从帧头开始；把这两个
	// 字节塞回这里，readRawFrame 的第一次 read1 会先消费它。背压只发生在
	// 同一 goroutine 内（poll→collectReply），无并发访问。
	pending []byte
}

func newFramer(link byteLink, dst, src byte, cs pccccodec.Checksum, fullDuplex bool) *framer {
	return &framer{link: link, dst: dst, src: src, cs: cs, fullDuplex: fullDuplex, maxRetry: 3}
}

// RoundTrip 发送一条 PCCC 请求（pcccData = FNC + 操作数），返回应答数据区。
func (f *framer) RoundTrip(ctx context.Context, pcccData []byte) ([]byte, error) {
	if len(pcccData) == 0 {
		return nil, driver.E(driver.ErrInternal, "encode", "", "empty pdu", false, nil)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = f.link.SetDeadline(dl)
	}
	f.tns++
	frame, err := pccccodec.BuildFrame(f.dst, f.src, cmdProtectedTypedLogicalRW, f.tns, pcccData, f.cs, f.fullDuplex)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "encode", "", err.Error(), false, err)
	}

	for attempt := 0; attempt <= f.maxRetry; attempt++ {
		if err := f.transmit(frame); err != nil {
			return nil, classifyNetErr("write", err)
		}
		sym, isData, err := f.readSymbol()
		if err != nil {
			if isTimeout(err) {
				// 应答丢失：发 ENQ 请求重发上一响应，再读一次。
				_ = f.sendControl(df1ENQ)
				sym, isData, err = f.readSymbol()
			}
			if err != nil {
				continue
			}
		}
		if isData {
			// 数据符号出现在期望控制响应的位置，按协议错误处理并重试。
			continue
		}
		switch sym {
		case df1ACK:
			return f.collectReply()
		case df1NAK:
			continue // 重发请求
		case df1ENQ:
			// 从站要求重发上一响应（我们刚发的是请求，回 ACK 即可）。
			_ = f.sendControl(df1ACK)
			continue
		}
	}
	return nil, driver.E(driver.ErrProtocol, "read", "", "DF1 retries exhausted", false, nil)
}

// collectReply 在收到 ACK 后取回应答。半双工需先发轮询（DLE ENQ STN BCC）；
// 全双工由从站直接发应答帧。
func (f *framer) collectReply() ([]byte, error) {
	if !f.fullDuplex {
		if err := f.poll(); err != nil {
			return nil, err
		}
	}
	raw, err := f.readRawFrame()
	if err != nil {
		return nil, classifyNetErr("read-reply", err)
	}
	_, _, _, _, data, err := pccccodec.ParseFrame(raw, f.cs, f.fullDuplex)
	if err != nil {
		// 应答帧坏：回 NAK 让从站重发。
		_ = f.sendControl(df1NAK)
		return nil, driver.E(driver.ErrProtocol, "decode", "", err.Error(), false, err)
	}
	// 确认收到应答帧。
	_ = f.sendControl(df1ACK)
	return data, nil
}

// poll 发半双工轮询 DLE ENQ STN BCC，直到从站有消息（收到 SOH）或返回 EOT。
func (f *framer) poll() error {
	frame, err := buildPoll(f.dst)
	if err != nil {
		return err
	}
	for i := 0; i <= f.maxRetry; i++ {
		if err := f.transmit(frame); err != nil {
			return classifyNetErr("write-poll", err)
		}
		sym, isData, err := f.readSymbol()
		if err != nil {
			if isTimeout(err) {
				continue
			}
			return classifyNetErr("read-poll", err)
		}
		if isData {
			continue
		}
		if sym == df1EOT {
			continue // 从站暂无消息，再轮询
		}
		if sym == df1SOH {
			// 从站开始发消息帧；把帧起始 DLE SOH 还原给 readRawFrame。
			f.pushBackSymbol(df1SOH)
			return nil
		}
	}
	return driver.E(driver.ErrTimeout, "poll", "", "no message after polls", true, nil)
}

// buildPoll 构造半双工轮询帧 DLE ENQ STN BCC。BCC 覆盖 STN。
func buildPoll(stn byte) ([]byte, error) {
	body := pccccodec.Stuff([]byte{stn})
	bcc := pccccodec.BCCFor([]byte{stn})
	out := append([]byte{df1DLE, df1ENQ}, body...)
	return append(out, bcc), nil
}

// transmit 发一帧，rtscts 时翻转 RTS 做方向控制。
func (f *framer) transmit(frame []byte) error {
	_ = f.link.Drain()
	if f.setRTS != nil {
		if err := f.setRTS(true); err != nil {
			return err
		}
	}
	err := f.link.Write(frame)
	if f.setRTS != nil {
		_ = f.setRTS(false)
	}
	return err
}

// sendControl 发送一个 DLE 前缀的控制符号（ACK/NAK/ENQ）。
func (f *framer) sendControl(code byte) error {
	return f.link.Write([]byte{df1DLE, code})
}

// readSymbol 读一个控制/数据符号。返回 (值, 是否数据符号, err)。
// DLE DLE 表示数据 0x10；DLE 其它 = 控制符号。
func (f *framer) readSymbol() (byte, bool, error) {
	b, err := f.read1()
	if err != nil {
		return 0, false, err
	}
	if b != df1DLE {
		return b, true, nil
	}
	nb, err := f.read1()
	if err != nil {
		return 0, false, err
	}
	if nb == df1DLE {
		return df1DLE, true, nil
	}
	return nb, false, nil
}

func (f *framer) read1() (byte, error) {
	// 优先消费回退缓冲：半双工 poll 把已读出的 DLE SOH 还回来后，
	// readRawFrame 必须从这里拿到帧头，否则会丢起始符。
	if len(f.pending) > 0 {
		b := f.pending[0]
		f.pending = f.pending[1:]
		return b, nil
	}
	b, err := f.link.ReadFull(1)
	if err != nil {
		return 0, err
	}
	if len(b) != 1 {
		return 0, errors.New("pcccserial: short read")
	}
	return b[0], nil
}

// readRawFrame 读取一整条封帧（从 DLE STX/SOH 起，到 DLE ETX + 校验字节）。
func (f *framer) readRawFrame() ([]byte, error) {
	var raw []byte
	for {
		b, err := f.read1()
		if err != nil {
			return nil, err
		}
		raw = append(raw, b)
		if b != df1DLE {
			continue
		}
		nb, err := f.read1()
		if err != nil {
			return nil, err
		}
		raw = append(raw, nb)
		if nb != df1ETX {
			continue
		}
		n := 1
		if f.cs == pccccodec.ChecksumCRC16 {
			n = 2
		}
		ck, err := f.link.ReadFull(n)
		if err != nil {
			return nil, err
		}
		raw = append(raw, ck...)
		return raw, nil
	}
}

// pushBack 未使用的回退桩。半双工 poll 收到 SOH 后需要把该符号交给 readRawFrame；
// 由于 readSymbol 已消费掉 DLE SOH 两个字节，这里在 readRawFrame 前补回。
func (f *framer) pushBackSymbol(code byte) {
	f.pending = append(f.pending, df1DLE, code)
}

func isTimeout(err error) bool {
	var te interface{ Timeout() bool }
	return errors.As(err, &te) && te.Timeout()
}

// classifyNetErr 把底层串口/TCP 错误映射成驱动错误种类。
//
// 与 modbus/enip 同构：超时（含 ctx 截止）标 ErrTimeout 且 temporary，
// 关闭/断链标 ErrDisconnected。给 op 标出失败阶段，便于诊断包定位
// 是「写请求」「读应答」还是「轮询」卡住。
func classifyNetErr(op string, err error) error {
	if err == nil {
		return nil
	}
	var ne interface{ Timeout() bool }
	if errors.As(err, &ne) && ne.Timeout() {
		return driver.E(driver.ErrTimeout, op, "", "network timeout", true, err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return driver.E(driver.ErrTimeout, op, "", "deadline exceeded", true, err)
	}
	if errors.Is(err, os.ErrClosed) || errors.Is(err, io.ErrClosedPipe) {
		return driver.E(driver.ErrDisconnected, op, "", "connection closed", true, err)
	}
	return driver.E(driver.ErrDisconnected, op, "", "network error", true, err)
}

func (f *framer) Close() error { return f.link.Close() }
