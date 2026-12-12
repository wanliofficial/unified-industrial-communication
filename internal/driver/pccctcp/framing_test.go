package pccctcp

import (
	"testing"

	enipcodec "uic/internal/codec/enip"
	pccccodec "uic/internal/codec/pccc"
)

func TestWrapUnwrapPCCC(t *testing.T) {
	pdu := []byte{pcccCmd, fncRead, 0x05, 7, 0x89, 0, 0, 1}
	wire, err := wrapPDU(pdu)
	if err != nil {
		t.Fatalf("wrap: %v", err)
	}
	if len(wire) < 24 {
		t.Fatalf("wire too short: %d", len(wire))
	}
	got, err := unwrapPDU(wire)
	if err != nil {
		t.Fatalf("unwrap: %v", err)
	}
	if len(got) != len(pdu) {
		t.Fatalf("pdu len = %d, want %d", len(got), len(pdu))
	}
	for i := range pdu {
		if got[i] != pdu[i] {
			t.Fatalf("pdu[%d] = %02x, want %02x", i, got[i], pdu[i])
		}
	}
}

func TestWrapUsesSendRRData(t *testing.T) {
	pdu := []byte{pcccCmd, fncRead, 0x05, 7, 0x89, 0, 0, 1}
	wire, _ := wrapPDU(pdu)
	hdr, err := enipcodec.ParseHeader(wire[:enipcodec.HeaderLen])
	if err != nil {
		t.Fatalf("parse header: %v", err)
	}
	if hdr.Command != enipcodec.CmdSendRRData {
		t.Fatalf("cmd = %04x, want SendRRData", hdr.Command)
	}
}

func TestUnwrapRejectsWrongCommand(t *testing.T) {
	// 用 NOP 命令构造一个合法封装头 + 空负载，unwrap 必须拒绝。
	wire, err := enipcodec.BuildPacket(enipcodec.CmdNOP, 0, 0, [8]byte{}, nil)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if _, err := unwrapPDU(wire); err == nil {
		t.Fatal("wrong command must error")
	}
}

func TestUnwrapRejectsTruncated(t *testing.T) {
	if _, err := unwrapPDU([]byte{0x01, 0x02}); err == nil {
		t.Fatal("truncated frame must error")
	}
}

func TestEncodeReadPDU(t *testing.T) {
	la := pccccodec.LogicalAddr{File: 7, FileType: 0x89, Element: 0, Bit: -1}
	pdu, err := encodeReadPDU(la, 1)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if pdu[0] != pcccCmd || pdu[1] != fncRead {
		t.Fatalf("pdu prefix = %02x %02x, want %02x %02x", pdu[0], pdu[1], pcccCmd, fncRead)
	}
	if pdu[2] != 5 { // byteCount
		t.Fatalf("byteCount = %02x, want 05", pdu[2])
	}
}
