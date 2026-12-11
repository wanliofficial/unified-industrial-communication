package modbus

import (
	"context"
	"encoding/binary"
	"testing"
	"time"

	mbcodec "uic/internal/codec/modbus"
	"uic/internal/driver"
	"uic/internal/model"
	mbsim "uic/internal/sim/modbus"
)

func openUDPConn(t *testing.T, protocol, addr string, unitID int) driver.Conn {
	t.Helper()
	ch := model.Channel{
		ID: "ch-udp", Protocol: protocol,
		Transport: model.Transport{Kind: "udp", Address: addr},
		Timeout:   model.Duration(2 * time.Second),
	}
	dev := model.Device{ID: "dev-udp", ChannelID: ch.ID, UnitID: unitID, Interval: model.Duration(time.Second)}
	var conn driver.Conn
	var err error
	switch protocol {
	case "modbus-tcp":
		conn, err = New().Open(context.Background(), driver.OpenConfig{Channel: ch, Device: dev})
	case "modbus-rtu":
		conn, err = NewRTU().Open(context.Background(), driver.OpenConfig{Channel: ch, Device: dev})
	case "modbus-ascii":
		conn, err = NewASCII().Open(context.Background(), driver.OpenConfig{Channel: ch, Device: dev})
	}
	if err != nil {
		t.Fatalf("open %s over udp: %v", protocol, err)
	}
	return conn
}

func TestModbusUDPMBAPReadWrite(t *testing.T) {
	srv, err := mbsim.NewUDPServer("127.0.0.1:0", 64, "mbap")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.SetHolding(0, 1234)

	conn := openUDPConn(t, "modbus-tcp", srv.Addr(), 1)
	defer conn.Close()

	if err := conn.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	samples, err := conn.Read(context.Background(), []driver.ReadSpan{{
		ID: "r0",
		Points: []driver.PointRef{{
			ID:       "temp",
			Address:  model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
			Length:   1,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(samples) != 1 || samples[0].Value.Num != 1234 {
		t.Fatalf("samples = %+v", samples)
	}

	res, err := conn.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "temp",
		Address:  model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeUint16,
		Value:    model.NumValue(model.TypeUint16, 4321),
	}})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !res[0].OK {
		t.Fatalf("write not ok: %+v", res[0])
	}
	if got := srv.Holding(0); got != 4321 {
		t.Fatalf("sim holding[0] = %d, want 4321", got)
	}
}

// mbapReadResponse 构造一条读保持寄存器的正常 MBAP 应答。
func mbapReadResponse(tx uint16, unit uint8, value uint16) []byte {
	pdu := []byte{mbcodec.FCReadHoldingRegs, 0x02, 0, 0}
	binary.BigEndian.PutUint16(pdu[2:4], value)
	return mbcodec.BuildTCP(mbcodec.Frame{Transaction: tx, Unit: unit, PDU: pdu})
}

func TestValidateMBAPPacketAcceptsValid(t *testing.T) {
	tx, unit := uint16(7), uint8(1)
	pkt := mbapReadResponse(tx, unit, 1234)
	pdu, _, fatal := validateMBAPPacket(pkt, tx, unit)
	if fatal {
		t.Fatal("valid packet must not be fatal")
	}
	if len(pdu) == 0 || pdu[0] != mbcodec.FCReadHoldingRegs {
		t.Fatalf("pdu = %x", pdu)
	}
}

// spec §4.2：length 必须精确等于 len(pkt)-6，尾随垃圾不能静默接受。
func TestValidateMBAPPacketTrailingGarbageIsFatal(t *testing.T) {
	tx, unit := uint16(7), uint8(1)
	pkt := append(mbapReadResponse(tx, unit, 1234), 0xDE, 0xAD)
	_, err, fatal := validateMBAPPacket(pkt, tx, unit)
	if err == nil || !fatal {
		t.Fatalf("trailing garbage: err=%v fatal=%v, want fatal", err, fatal)
	}
}

// spec §4.2：length > 260 必须 ErrProtocol。
func TestValidateMBAPPacketLengthOver260IsFatal(t *testing.T) {
	tx, unit := uint16(7), uint8(1)
	// length 覆盖 unit + PDU，取 261 表示 PDU 260 字节，超过上限。
	pkt := make([]byte, 7+260)
	binary.BigEndian.PutUint16(pkt[0:2], tx)
	binary.BigEndian.PutUint16(pkt[2:4], 0)
	binary.BigEndian.PutUint16(pkt[4:6], 261)
	pkt[6] = unit
	_, err, fatal := validateMBAPPacket(pkt, tx, unit)
	if err == nil || !fatal {
		t.Fatalf("length>260: err=%v fatal=%v, want fatal", err, fatal)
	}
}

func TestValidateMBAPPacketWrongTxIsDiscardable(t *testing.T) {
	pkt := mbapReadResponse(99, 1, 1234)
	_, err, fatal := validateMBAPPacket(pkt, 7, 1)
	if err == nil {
		t.Fatal("wrong tx must error")
	}
	if fatal {
		t.Fatal("wrong tx must be discardable, not fatal")
	}
}

func TestValidateMBAPPacketWrongUnitIsDiscardable(t *testing.T) {
	pkt := mbapReadResponse(7, 9, 1234)
	_, err, fatal := validateMBAPPacket(pkt, 7, 1)
	if err == nil {
		t.Fatal("wrong unit must error")
	}
	if fatal {
		t.Fatal("wrong unit must be discardable, not fatal")
	}
}
