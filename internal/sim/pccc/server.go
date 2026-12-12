// Package pcccsim 提供 PCCC 内置从站（测试/演示用回环）。
//
// TCP 从站监听 44818，按 SendRRData 封解包，回应 FNC 0xA2/0xAA 应答数据区；
// DF1 从站按半双工协议回应 ACK+应答帧。两者都是回环测试替身，编解码与
// codec/pccc、codec/enip 共用，避免「主站与从站各写一套」的语义漂移。
//
// 它只实现最小采集语义（整字/位读、整字写），目的是给 pccc-tcp/pccc-serial
// 驱动做端到端回环测试，不是完整 SLC 仿真。
package pcccsim

import (
	"encoding/binary"
	"net"

	enipcodec "uic/internal/codec/enip"
)

// ServeTCP 在 ln 上监听并处理 PCCC over Ethernet 请求。store 以「文件号<<16|元素号」
// 为键给出整数值；命中则回 FNC 0xA2 应答（状态字 0x0000 + 2 字节小端值）。
func ServeTCP(ln net.Listener, store map[uint32]int32) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go handleTCP(conn, store)
	}
}

// handleTCP 处理单连接：读 24 字节封装头，按 length 读 body，解 SendRRData 得
// PCCC 数据区，处理后封 SendRRData 回写。
func handleTCP(conn net.Conn, store map[uint32]int32) {
	defer conn.Close()
	for {
		var hdr [24]byte
		if _, err := readFull(conn, hdr[:]); err != nil {
			return
		}
		length := int(binary.LittleEndian.Uint16(hdr[2:4]))
		body := make([]byte, length)
		if _, err := readFull(conn, body); err != nil {
			return
		}
		// ParseSendRRData 取的是「封装头之后的 CPF 负载」，不是含头的整帧。
		pdu, err := enipcodec.ParseSendRRData(body)
		if err != nil {
			continue
		}
		reply := handlePCCC(pdu, store)
		out, err := enipcodec.BuildSendRRData(reply)
		if err != nil {
			continue
		}
		pkt, err := enipcodec.BuildPacket(enipcodec.CmdSendRRData, 0, 0, [8]byte{}, out)
		if err != nil {
			continue
		}
		if _, err := conn.Write(pkt); err != nil {
			return
		}
	}
}

// handlePCCC 处理 PCCC 数据区请求并回应答数据区。
//
// 请求布局：[0]=CMD(0x0F) [1]=FNC [2]=byteCount [3]=file [4]=fileType
//
//	[5]=element [6]=subElem [7]=count [8...]=写值
//
// 应答布局：[0..1]=状态字 [2...]=值（小端）。
func handlePCCC(pdu []byte, store map[uint32]int32) []byte {
	if len(pdu) < 8 || pdu[0] != 0x0F {
		return []byte{0xF0, 0x00} // 非法请求：状态字 0xF0
	}
	switch pdu[1] {
	case 0xA2: // 读
		file, elem, count := pdu[3], pdu[5], int(pdu[7])
		if count < 1 {
			count = 1
		}
		out := make([]byte, 2+count*2)
		for i := 0; i < count; i++ {
			v := store[uint32(file)<<16|uint32(elem)+uint32(i)]
			out[2+i*2] = byte(v)
			out[3+i*2] = byte(v >> 8)
		}
		return out
	case 0xAA: // 写
		file, elem, count := pdu[3], pdu[5], int(pdu[7])
		if count < 1 {
			count = 1
		}
		for i := 0; i < count && len(pdu) >= 8+count*2; i++ {
			val := int16(uint16(pdu[8+i*2]) | uint16(pdu[9+i*2])<<8)
			store[uint32(file)<<16|uint32(elem)+uint32(i)] = int32(val)
		}
		return []byte{0x00, 0x00}
	default:
		return []byte{0xF0, 0x00}
	}
}

func readFull(conn net.Conn, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := conn.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}
