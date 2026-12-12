// Package pccctcp 实现罗克韦尔 PCCC over SLC Ethernet 驱动。
//
// SLC 500/5 的以太网模块（1785-KE / ENBT）在 TCP 44818 上复用 EtherNet/IP 封装头：
// PCCC 数据区（CMD||FNC||操作数）作为 Unconnected Send 的 CIP 数据。本包只做
// 「PCCC PDU ⇄ ENIP 封装」的封解与 TCP 往返，复用 codec/enip 的封装原语，不依赖
// enip 驱动本体。
//
// 注意：以太网模块不做 DF1 链路层（无 DLE/STX/ETX/BCC），BCC/CRC 是串口 DF1 的
// 事，TCP 的完整性由封装层保证。因此 PCCC 的 FNC 0xA2/0xAA 直接作为 SendRRData 的
// CIP 负载。
package pccctcp

import (
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"time"

	enipcodec "uic/internal/codec/enip"
	pccccodec "uic/internal/codec/pccc"
	"uic/internal/driver"
	"uic/internal/transport"
)

// PCCC over ENIP 的 CIP 负载前缀。CMD=0x0F 是 PCCC「受保护逻辑读写」命令字节，
// FNC 在下一字节区分读（0xA2）/写（0xAA）。DF1 的 cmdProtectedTypedLogicalRW
// 复用同一个 0x0F。
const (
	pcccCmd  byte = 0x0F
	fncRead  byte = 0xA2
	fncWrite byte = 0xAA
)

// wrapPDU 把 PCCC 数据区（CMD||FNC||操作数）封成一条 SendRRData 封装帧。
func wrapPDU(pdu []byte) ([]byte, error) {
	payload, err := enipcodec.BuildSendRRData(pdu)
	if err != nil {
		return nil, err
	}
	return enipcodec.BuildPacket(enipcodec.CmdSendRRData, 0, 0, [8]byte{}, payload)
}

// unwrapPDU 从一条 SendRRData 封装帧里取出 PCCC 数据区。
func unwrapPDU(wire []byte) ([]byte, error) {
	if len(wire) < enipcodec.HeaderLen {
		return nil, errBadFrame
	}
	hdr, err := enipcodec.ParseHeader(wire[:enipcodec.HeaderLen])
	if err != nil {
		return nil, err
	}
	if hdr.Command != enipcodec.CmdSendRRData {
		return nil, errBadFrame
	}
	if int(hdr.Length) != len(wire)-enipcodec.HeaderLen {
		return nil, errBadFrame
	}
	return enipcodec.ParseSendRRData(wire[enipcodec.HeaderLen:])
}

var errBadFrame = errors.New("pccctcp: bad ENIP frame")

// deadlineSetter 是 transport.Stream 的可选超时设置能力。
type deadlineSetter interface {
	SetDeadline(t time.Time) error
}

// conn 是 PCCC over SLC Ethernet 的一次 TCP 会话。
type conn struct {
	cfg    driver.OpenConfig
	stream transport.Stream
	mu     sync.Mutex
	closed bool
}

// roundTrip 走一次完整请求-应答：wrap → TCP 写 → 读一整条 ENIP 帧 → unwrap。
func (c *conn) roundTrip(ctx context.Context, pdu []byte) ([]byte, error) {
	wire, err := wrapPDU(pdu)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "encode", "", err.Error(), false, err)
	}
	if ds, ok := c.stream.(deadlineSetter); ok {
		if dl, ok := ctx.Deadline(); ok {
			_ = ds.SetDeadline(dl)
		}
	}
	if err := c.stream.Write(wire); err != nil {
		return nil, classifyNetErr("write", err)
	}
	reply, err := c.readEnipFrame()
	if err != nil {
		return nil, classifyNetErr("read", err)
	}
	pdu2, err := unwrapPDU(reply)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "decode", "", err.Error(), false, err)
	}
	return pdu2, nil
}

// readEnipFrame 读一条完整 ENIP 封装帧：先读 24 字节头，按 length 再读 body。
func (c *conn) readEnipFrame() ([]byte, error) {
	hdr, err := c.stream.ReadFull(enipcodec.HeaderLen)
	if err != nil {
		return nil, err
	}
	length := binary.LittleEndian.Uint16(hdr[2:4])
	body, err := c.stream.ReadFull(int(length))
	if err != nil {
		return nil, err
	}
	return append(hdr, body...), nil
}

// encodeReadPDU 构造 PCCC over ENIP 的 CIP 负载：CMD||FNC||操作数。
func encodeReadPDU(la pccccodec.LogicalAddr, count byte) ([]byte, error) {
	operands, err := pccccodec.BuildTypedRead(la, count)
	if err != nil {
		return nil, err
	}
	pdu := []byte{pcccCmd, fncRead}
	return append(pdu, operands...), nil
}

// encodeWritePDU 构造 PCCC over ENIP 的写负载：CMD||FNC||操作数。
func encodeWritePDU(la pccccodec.LogicalAddr, count byte, data []byte) ([]byte, error) {
	operands, err := pccccodec.BuildTypedWrite(la, count, data)
	if err != nil {
		return nil, err
	}
	pdu := []byte{pcccCmd, fncWrite}
	return append(pdu, operands...), nil
}

func classifyNetErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, errClosedTCP) || errors.Is(err, context.DeadlineExceeded) {
		return driver.E(driver.ErrDisconnected, op, "", "connection closed", true, err)
	}
	var te interface{ Timeout() bool }
	if errors.As(err, &te) && te.Timeout() {
		return driver.E(driver.ErrTimeout, op, "", "network timeout", true, err)
	}
	return driver.E(driver.ErrDisconnected, op, "", "network error", true, err)
}

var errClosedTCP = errors.New("pccctcp: closed")
