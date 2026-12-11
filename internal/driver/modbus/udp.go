package modbus

import (
	"context"
	"encoding/binary"
	"fmt"
	"sync"
	"time"

	mbcodec "uic/internal/codec/modbus"
	"uic/internal/driver"
	"uic/internal/transport"
)

// udpFraming 决定 UDP 承载的是哪一种 Modbus 帧形态。
type udpFraming int

const (
	udpMBAP udpFraming = iota
	udpRTU
	udpASCII
)

// maxDatagramDiscard 是「不匹配就丢弃」的上限。
//
// 它防的是同网段另一台设备持续发垃圾报文把读循环永久卡住；正常现场偶尔
// 一两个迟到报文不会触发。超过上限说明链路上有稳定的错误来源，继续等不会
// 自愈，报协议错比超时更有诊断价值。
const maxDatagramDiscard = 64

// datagramFraming 是 UDP 下的一次 PDU 往返。
//
// 与 TCP/串口 framing 的根本差异：UDP 的报文边界就是帧边界，因此绝不
// 使用 ReadFull 跨报文拼接。一次 Write 发一条请求，一次 Read 收一条应答；
// 校验不通过的报文丢弃并继续等，直到成功或 ctx 到期。
type datagramFraming struct {
	conn    transport.Datagram
	unit    uint8
	mode    udpFraming
	timeout time.Duration // ctx 没有 deadline 时的兜底读超时
	mu      sync.Mutex    // 同一通道同时只允许一个在途事务
	closed  bool
}

func (t *datagramFraming) RoundTrip(ctx context.Context, pdu []byte) ([]byte, error) {
	if len(pdu) == 0 {
		return nil, driver.E(driver.ErrInternal, "encode", "", "empty pdu", false, nil)
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	if dl, ok := ctx.Deadline(); ok {
		_ = t.conn.SetDeadline(dl)
	}

	switch t.mode {
	case udpMBAP:
		tx := nextTx()
		req := mbcodec.BuildTCP(mbcodec.Frame{Transaction: tx, Unit: t.unit, PDU: pdu})
		if err := t.conn.Write(req); err != nil {
			return nil, classifyNetErr("write", err)
		}
		return t.readMatch(ctx, func(pkt []byte) ([]byte, error, bool) {
			return validateMBAPPacket(pkt, tx, t.unit)
		})

	case udpRTU:
		req := mbcodec.BuildRTU(t.unit, pdu)
		if err := t.conn.Write(req); err != nil {
			return nil, classifyNetErr("write", err)
		}
		return t.readMatch(ctx, func(pkt []byte) ([]byte, error, bool) {
			unit, respPDU, err := mbcodec.ParseRTU(pkt)
			if err != nil {
				// CRC 错误在当前报文上不致命：迟到/损坏的报文丢弃后，
				// 真正的应答可能紧随其后。
				return nil, err, false
			}
			if unit != t.unit {
				return nil, fmt.Errorf("rtu unit %d != %d", unit, t.unit), false
			}
			if err := matchResponsePDU(pdu, respPDU); err != nil {
				return nil, err, false
			}
			if respPDU[0]&0x80 == 0 {
				want, lerr := mbcodec.RTUExpectedResponseLen(pdu)
				if lerr != nil {
					return nil, lerr, true
				}
				if len(pkt) != want {
					return nil, fmt.Errorf("rtu response len %d != %d", len(pkt), want), false
				}
			}
			return respPDU, nil, false
		})

	case udpASCII:
		req := mbcodec.BuildASCII(t.unit, pdu)
		if err := t.conn.Write(req); err != nil {
			return nil, classifyNetErr("write", err)
		}
		return t.readMatch(ctx, func(pkt []byte) ([]byte, error, bool) {
			unit, respPDU, err := mbcodec.ParseASCII(pkt)
			if err != nil {
				return nil, err, false
			}
			if unit != t.unit {
				return nil, fmt.Errorf("ascii unit %d != %d", unit, t.unit), false
			}
			if err := matchResponsePDU(pdu, respPDU); err != nil {
				return nil, err, false
			}
			if respPDU[0]&0x80 == 0 {
				want, lerr := mbcodec.ASCIIExpectedResponseLen(pdu)
				if lerr != nil {
					return nil, lerr, true
				}
				if len(pkt) != want {
					return nil, fmt.Errorf("ascii response len %d != %d", len(pkt), want), false
				}
			}
			return respPDU, nil, false
		})
	}
	return nil, driver.E(driver.ErrInternal, "encode", "", "unknown udp framing", false, nil)
}

// readMatch 在 ctx 到期前持续读取，只返回通过 validate 的报文。
//
// validate 的第三个返回值表示「确定性协议错」：为 true 时立即失败，因为
// 再读也不会得到合法报文（例如 MBAP 长度字段非法）。
func (t *datagramFraming) readMatch(ctx context.Context,
	validate func([]byte) ([]byte, error, bool)) ([]byte, error) {
	discarded := 0
	for {
		// 每轮都按 ctx 的截止时间设一次：没有这一句，ctx 到期时阻塞中的
		// Read 不会被唤醒，下面的 ctx.Err() 永远轮不到执行——丢包场景下
		// 表现为「读超时配置没生效，卡到天荒地老」。
		dl := time.Now().Add(t.timeout)
		if t.timeout <= 0 {
			dl = time.Now().Add(3 * time.Second)
		}
		if ctxDL, ok := ctx.Deadline(); ok {
			dl = ctxDL
		}
		_ = t.conn.SetDeadline(dl)
		pkt, err := t.conn.Read()
		if err != nil {
			return nil, classifyNetErr("read", err)
		}
		pdu, verr, fatal := validate(pkt)
		if verr == nil {
			return pdu, nil
		}
		if fatal {
			return nil, driver.E(driver.ErrProtocol, "read", "", verr.Error(), false, verr)
		}
		discarded++
		if discarded > maxDatagramDiscard {
			return nil, driver.E(driver.ErrProtocol, "read", "",
				fmt.Sprintf("discarded %d non-matching datagrams: %v", discarded, verr), false, verr)
		}
		if err := ctx.Err(); err != nil {
			return nil, driver.E(driver.ErrTimeout, "read", "", "context done", true, err)
		}
	}
}

// validateMBAPPacket 在 ParseTCP 之上补两条 UDP 专属的严格性校验。
//
// ParseTCP 只要求 len(pkt) >= 6+length，会静默接受尾随垃圾：这在 TCP 流里
// 无所谓（分帧器先按 length 读满，多出的字节属于下一帧），但在 UDP 里一条
// datagram 就是一条报文，尾随字节意味着报文本身被拼错（两条应答粘在一起、
// DTU 追加了填充）。接受它等于把错位数据当成合法应答。spec §4.2 要求
// length == len(pkt)-6 精确相等，且 length 不超过 260。
//
// 第三个返回值表示确定性协议错（fatal）：长度类问题重读也变不好，立即失败；
// 事务号/unit 不匹配只可能是迟到或他人报文，丢弃后继续等。
func validateMBAPPacket(pkt []byte, wantTx uint16, wantUnit uint8) ([]byte, error, bool) {
	f, err := mbcodec.ParseTCP(pkt)
	if err != nil {
		// 协议号/最小长度非法：确定性协议错，继续等不会变好。
		return nil, err, true
	}
	length := int(binary.BigEndian.Uint16(pkt[4:6]))
	if length != len(pkt)-6 {
		// ParseTCP 已经保证了 len(pkt) >= 6+length，所以这里只会是尾随垃圾。
		return nil, fmt.Errorf("mbap length %d != datagram body %d (trailing garbage)", length, len(pkt)-6), true
	}
	if length > 260 {
		return nil, fmt.Errorf("mbap length %d exceeds 260", length), true
	}
	if f.Transaction != wantTx {
		return nil, fmt.Errorf("mbap transaction %d != %d", f.Transaction, wantTx), false
	}
	if f.Unit != wantUnit {
		return nil, fmt.Errorf("mbap unit %d != %d", f.Unit, wantUnit), false
	}
	return f.PDU, nil, false
}

// matchResponsePDU 校验应答功能码与请求匹配（原样回显或异常响应）。
//
// datagram 模式下无法先读头部再读满整帧（UDP 一次 Read 就是整包），
// 因此在这里做轻量回显校验：功能码必须等于请求，或等于请求 | 0x80（异常）。
func matchResponsePDU(req, resp []byte) error {
	if len(req) == 0 || len(resp) == 0 {
		return fmt.Errorf("empty pdu")
	}
	if resp[0] == req[0] || resp[0] == req[0]|0x80 {
		return nil
	}
	return fmt.Errorf("function 0x%02X does not match request 0x%02X", resp[0], req[0])
}

func (t *datagramFraming) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.closed = true
	return t.conn.Close()
}
