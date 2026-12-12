package modbus

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"strings"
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

func TestModbusUDPRTUReadWrite(t *testing.T) {
	srv, err := mbsim.NewUDPServer("127.0.0.1:0", 64, "rtu")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.SetHolding(2, 77)

	conn := openUDPConn(t, "modbus-rtu", srv.Addr(), 1)
	defer conn.Close()

	samples, err := conn.Read(context.Background(), []driver.ReadSpan{{
		ID: "r2",
		Points: []driver.PointRef{{
			ID:       "v",
			Address:  model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 2, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
			Length:   1,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if samples[0].Value.Num != 77 {
		t.Fatalf("value = %v", samples[0].Value.Num)
	}
}

func TestModbusUDPASCIIReadWrite(t *testing.T) {
	srv, err := mbsim.NewUDPServer("127.0.0.1:0", 64, "ascii")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.SetHolding(0, 9)

	conn := openUDPConn(t, "modbus-ascii", srv.Addr(), 1)
	defer conn.Close()

	samples, err := conn.Read(context.Background(), []driver.ReadSpan{{
		ID: "r0",
		Points: []driver.PointRef{{
			ID:       "v",
			Address:  model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
			Length:   1,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if samples[0].Value.Num != 9 {
		t.Fatalf("value = %v", samples[0].Value.Num)
	}
}

// scriptedDatagram 是 datagramFraming 的测试替身：Write 收到请求后按脚本
// 排好随后的报文，Read 依次吐出。用替身而不是再起一个真实 UDP 端点，是为了
// 精确控制「第 N 条报文是什么」——真实套接字的到达顺序在并行测试里不可控，
// 丢包/乱序测试会变成偶发失败。
type scriptedDatagram struct {
	// onWrite 在每条请求写入时返回随后应到达的报文序列。
	onWrite  func(req []byte) [][]byte
	pending  [][]byte
	writes   [][]byte
	reads    int
	deadline time.Time
	closed   bool
}

func (d *scriptedDatagram) Write(p []byte) error {
	d.writes = append(d.writes, append([]byte(nil), p...))
	if d.onWrite != nil {
		d.pending = append(d.pending, d.onWrite(p)...)
	}
	return nil
}

func (d *scriptedDatagram) Read() ([]byte, error) {
	if len(d.pending) == 0 {
		return nil, scriptedTimeout{}
	}
	d.reads++
	pkt := d.pending[0]
	d.pending = d.pending[1:]
	return pkt, nil
}

func (d *scriptedDatagram) SetDeadline(t time.Time) error {
	d.deadline = t
	return nil
}

func (d *scriptedDatagram) Close() error {
	d.closed = true
	return nil
}

// scriptedTimeout 模仿 net.Error 的超时语义，让 classifyNetErr 走超时分支。
type scriptedTimeout struct{}

func (scriptedTimeout) Error() string { return "scripted datagram: read timeout" }
func (scriptedTimeout) Timeout() bool { return true }

// 事务号错误的应答必须被丢弃，随后到达的正确应答必须被接受。
func TestModbusUDPDiscardsMismatchedThenAccepts(t *testing.T) {
	wantPDU := []byte{mbcodec.FCReadHoldingRegs, 0x02, 0x02, 0x2B} // 555
	dg := &scriptedDatagram{}
	dg.onWrite = func(req []byte) [][]byte {
		f, err := mbcodec.ParseTCP(req)
		if err != nil {
			t.Fatalf("request is not valid MBAP: %v", err)
		}
		return [][]byte{
			mbcodec.BuildTCP(mbcodec.Frame{Transaction: f.Transaction ^ 0xFFFF, Unit: f.Unit, PDU: wantPDU}),
			mbcodec.BuildTCP(mbcodec.Frame{Transaction: f.Transaction, Unit: f.Unit, PDU: wantPDU}),
		}
	}
	fr := &datagramFraming{conn: dg, unit: 1, mode: udpMBAP, timeout: time.Second}

	got, err := fr.RoundTrip(context.Background(), []byte{mbcodec.FCReadHoldingRegs, 0, 0, 0, 1})
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if !bytes.Equal(got, wantPDU) {
		t.Fatalf("pdu = % x, want % x", got, wantPDU)
	}
	if dg.reads != 2 {
		t.Fatalf("reads = %d, want 2 (mismatched datagram must be discarded)", dg.reads)
	}
}

// 持续收到不匹配报文时不能无限等：超过上限报 ErrProtocol，并在错误文本里
// 带上丢弃数，现场才能区分「链路噪音」与「从站根本不回」。
func TestModbusUDPDiscardLimitIsProtocolError(t *testing.T) {
	dg := &scriptedDatagram{}
	dg.onWrite = func(req []byte) [][]byte {
		f, err := mbcodec.ParseTCP(req)
		if err != nil {
			t.Fatalf("request is not valid MBAP: %v", err)
		}
		out := make([][]byte, 0, maxDatagramDiscard+1)
		for i := 0; i <= maxDatagramDiscard; i++ {
			out = append(out, mbcodec.BuildTCP(mbcodec.Frame{
				Transaction: f.Transaction ^ uint16(i+1),
				Unit:        f.Unit,
				PDU:         []byte{mbcodec.FCReadHoldingRegs, 0x02, 0, 0},
			}))
		}
		return out
	}
	fr := &datagramFraming{conn: dg, unit: 1, mode: udpMBAP, timeout: time.Second}

	_, err := fr.RoundTrip(context.Background(), []byte{mbcodec.FCReadHoldingRegs, 0, 0, 0, 1})
	if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %q (%v), want protocol", driver.KindOf(err), err)
	}
	if !strings.Contains(err.Error(), "discarded 65") {
		t.Fatalf("error must report the discard count: %v", err)
	}
}

// Close 之后继续读必须是 ErrDisconnected：上层重连逻辑靠这个分类决定是否
// 重新 Open，panic 或 nil 返回都会让调用方线程直接倒下。
func TestModbusUDPReadAfterClose(t *testing.T) {
	srv, err := mbsim.NewUDPServer("127.0.0.1:0", 64, "mbap")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()

	conn := openUDPConn(t, "modbus-tcp", srv.Addr(), 1)
	if err := conn.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	_, err = conn.Read(context.Background(), []driver.ReadSpan{{
		ID: "r0",
		Points: []driver.PointRef{{
			ID:       "v",
			Length:   1,
			Address:  model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
		}},
	}})
	if k := driver.KindOf(err); k != driver.ErrDisconnected {
		t.Fatalf("kind = %q (%v), want disconnected", k, err)
	}
}

// 三套 Modbus 驱动都要在 Meta 里声明 udp，否则装配期 checkTransportSupport
// 会把合法的 UDP 配置当成静态错误拒掉（运行期 openTransport 其实已支持 udp）。
func TestModbusMetaDeclaresUDP(t *testing.T) {
	for _, m := range []driver.Meta{New().Meta(), NewRTU().Meta(), NewASCII().Meta()} {
		found := false
		for _, tr := range m.Transports {
			if tr == "udp" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s Transports = %v, want udp", m.ID, m.Transports)
		}
	}
}

// RTU 校验和错的报文必须被丢弃、随后到达的正确报文必须被接受：与 MBAP 的
// 丢弃语义一致，证明 readMatch 的 fatal=false 路径对 RTU 同样生效。
func TestModbusUDPRTUCorruptDatagramDiscarded(t *testing.T) {
	wantPDU := []byte{mbcodec.FCReadHoldingRegs, 0x02, 0x02, 0x2B} // 555
	dg := &scriptedDatagram{}
	dg.onWrite = func(_ []byte) [][]byte {
		good := mbcodec.BuildRTU(1, wantPDU)
		corrupt := append([]byte(nil), good...)
		corrupt[len(corrupt)-1] ^= 0xFF // 破坏 CRC
		return [][]byte{corrupt, good}
	}
	fr := &datagramFraming{conn: dg, unit: 1, mode: udpRTU, timeout: time.Second}

	got, err := fr.RoundTrip(context.Background(), []byte{mbcodec.FCReadHoldingRegs, 0, 0, 0, 1})
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if !bytes.Equal(got, wantPDU) {
		t.Fatalf("pdu = % x, want % x", got, wantPDU)
	}
	if dg.reads != 2 {
		t.Fatalf("reads = %d, want 2 (corrupt datagram must be discarded)", dg.reads)
	}
}

// 非超时的网络错误（如 UDP 端口无监听时内核回的 connection refused）必须
// 归为 ErrDisconnected，让上层重连逻辑生效；只有超时才归 ErrTimeout。
func TestClassifyNetErrNonTimeoutIsDisconnected(t *testing.T) {
	err := classifyNetErr("read", errors.New("read udp: connection refused"))
	if k := driver.KindOf(err); k != driver.ErrDisconnected {
		t.Fatalf("kind = %q (%v), want disconnected", k, err)
	}
}
