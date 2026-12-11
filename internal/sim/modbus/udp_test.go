package modbus

import (
	"net"
	"testing"
	"time"

	mbcodec "uic/internal/codec/modbus"
)

func udpRoundTrip(t *testing.T, addr string, req []byte) []byte {
	t.Helper()
	raddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write(req); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 65535)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return append([]byte(nil), buf[:n]...)
}

func TestUDPServerMBAPRead(t *testing.T) {
	srv, err := NewUDPServer("127.0.0.1:0", 64, "mbap")
	if err != nil {
		t.Fatalf("NewUDPServer: %v", err)
	}
	defer srv.Close()
	srv.SetHolding(0, 1234, 5678)

	req := mbcodec.BuildTCP(mbcodec.Frame{
		Transaction: 7, Unit: 1,
		PDU: []byte{mbcodec.FCReadHoldingRegs, 0, 0, 0, 2},
	})
	resp := udpRoundTrip(t, srv.Addr(), req)

	f, err := mbcodec.ParseTCP(resp)
	if err != nil {
		t.Fatalf("parse response: %v", err)
	}
	if f.Transaction != 7 || f.Unit != 1 {
		t.Fatalf("tx/unit = %d/%d, want 7/1", f.Transaction, f.Unit)
	}
	if len(f.PDU) != 6 || f.PDU[0] != mbcodec.FCReadHoldingRegs {
		t.Fatalf("pdu = % x", f.PDU)
	}
}

func TestUDPServerRTURead(t *testing.T) {
	srv, err := NewUDPServer("127.0.0.1:0", 64, "rtu")
	if err != nil {
		t.Fatalf("NewUDPServer: %v", err)
	}
	defer srv.Close()
	srv.SetHolding(1, 42)

	req := mbcodec.BuildRTU(1, []byte{mbcodec.FCReadHoldingRegs, 0, 1, 0, 1})
	resp := udpRoundTrip(t, srv.Addr(), req)
	unit, pdu, err := mbcodec.ParseRTU(resp)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if unit != 1 || pdu[0] != mbcodec.FCReadHoldingRegs {
		t.Fatalf("unit/pdu = %d/% x", unit, pdu)
	}
	if len(pdu) != 4 || pdu[2] != 0 || pdu[3] != 42 {
		t.Fatalf("value bytes = % x", pdu)
	}
}

func TestUDPServerASCIIRead(t *testing.T) {
	srv, err := NewUDPServer("127.0.0.1:0", 64, "ascii")
	if err != nil {
		t.Fatalf("NewUDPServer: %v", err)
	}
	defer srv.Close()
	srv.SetHolding(0, 7)

	req := mbcodec.BuildASCII(1, []byte{mbcodec.FCReadHoldingRegs, 0, 0, 0, 1})
	resp := udpRoundTrip(t, srv.Addr(), req)
	unit, pdu, err := mbcodec.ParseASCII(resp)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if unit != 1 || pdu[0] != mbcodec.FCReadHoldingRegs {
		t.Fatalf("unit/pdu = %d/% x", unit, pdu)
	}
}

func TestUDPServerRejectsUnknownFraming(t *testing.T) {
	if _, err := NewUDPServer("127.0.0.1:0", 64, "bogus"); err == nil {
		t.Fatal("expected error for unknown framing")
	}
}
