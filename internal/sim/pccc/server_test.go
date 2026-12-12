package pcccsim

import (
	"encoding/binary"
	"net"
	"testing"

	enipcodec "uic/internal/codec/enip"
)

func TestHandleTCPReadN7(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	store := map[uint32]int32{7<<16 | 0: 4242}
	go ServeTCP(ln, store)

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// 构造一条读 N7:0 的 SendRRData 请求。
	pdu := []byte{0x0F, 0xA2, 0x05, 7, 0x89, 0x00, 0x00, 1}
	payload, err := enipcodec.BuildSendRRData(pdu)
	if err != nil {
		t.Fatalf("build cpf: %v", err)
	}
	wire, err := enipcodec.BuildPacket(enipcodec.CmdSendRRData, 0, 0, [8]byte{}, payload)
	if err != nil {
		t.Fatalf("build packet: %v", err)
	}
	if _, err := conn.Write(wire); err != nil {
		t.Fatalf("write: %v", err)
	}

	hdr := make([]byte, 24)
	if _, err := readFull(conn, hdr); err != nil {
		t.Fatalf("read hdr: %v", err)
	}
	length := int(binary.LittleEndian.Uint16(hdr[2:4]))
	body := make([]byte, length)
	if _, err := readFull(conn, body); err != nil {
		t.Fatalf("read body: %v", err)
	}
	replyPDU, err := enipcodec.ParseSendRRData(body)
	if err != nil {
		t.Fatalf("parse reply: %v", err)
	}
	// 应答 = 状态字 0x0000 + 小端值 4242=0x1092。
	if replyPDU[0] != 0x00 || replyPDU[1] != 0x00 {
		t.Fatalf("status = %02x %02x", replyPDU[0], replyPDU[1])
	}
	got := int16(uint16(replyPDU[2]) | uint16(replyPDU[3])<<8)
	if got != 4242 {
		t.Fatalf("value = %d, want 4242", got)
	}
}

func TestHandlePCCCWriteUpdatesStore(t *testing.T) {
	store := map[uint32]int32{}
	req := []byte{0x0F, 0xAA, 0x05, 7, 0x89, 1, 0x00, 1, 0xD2, 0x04} // 1234 = 0x04D2
	reply := handlePCCC(req, store)
	if reply[0] != 0x00 {
		t.Fatalf("write status = %02x", reply[0])
	}
	if got := store[7<<16|1]; got != 1234 {
		t.Fatalf("store = %d, want 1234", got)
	}
}

func TestHandlePCPCBadRequest(t *testing.T) {
	reply := handlePCCC([]byte{0x00, 0x00}, map[uint32]int32{})
	if reply[0] != 0xF0 {
		t.Fatalf("bad request status = %02x, want F0", reply[0])
	}
}
