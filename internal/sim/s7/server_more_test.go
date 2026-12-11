package s7

// 本文件补齐 server.go 的覆盖率缺口。既有 server_test.go 覆盖了块目录、块上传
// 分片、协商、越界读、只读区写、位写保邻、未知 PDU 断链这些主路径；缺的是另一半：
//
//  1. 访问器与内存守卫：PDULen/RequestCount、SetBytes/Bytes/SetBit/Bit 的越界与
//     非法位号、Ensure 扩容保留内容、Close 幂等、建站失败与 pduLen 默认值；
//  2. 纯函数：parseItem/payloadBytes/userDataPayload/blockInfoPayload 的边界；
//  3. readItem/writeItem/handleRead/handleWrite/handlePDU/handleUserData 的错误分支
//     （直接构造入参，这些是驱动不会主动发的坏请求）；
//  4. serve/readTPKT 的坏帧断链（真实 TCP 注入坏 TPKT 版本/长度/未知 COTP 类型）。

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"uic/internal/codec/s7"
)

func startS7(t *testing.T, pduLen int) *Server {
	t.Helper()
	srv, err := NewServer("127.0.0.1:0", pduLen)
	if err != nil {
		t.Fatalf("server: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

// splitAck 把 ACK_DATA PDU 拆成参数区与数据区（12 字节头）。
func splitAck(t *testing.T, resp []byte) ([]byte, []byte) {
	t.Helper()
	if len(resp) < 12 {
		t.Fatalf("short ack % x", resp)
	}
	pl := int(binary.BigEndian.Uint16(resp[6:8]))
	dl := int(binary.BigEndian.Uint16(resp[8:10]))
	if len(resp) < 12+pl+dl {
		t.Fatalf("ack lengths overflow % x", resp)
	}
	return resp[12 : 12+pl], resp[12+pl : 12+pl+dl]
}

// item12 组一个 S7ANY 变量说明。addr 是位地址（字节*8+位）。
func item12(ts byte, length, db int, area byte, addr int) []byte {
	b := make([]byte, 12)
	b[0], b[1], b[2] = 0x12, 0x0A, 0x10
	b[3] = ts
	binary.BigEndian.PutUint16(b[4:6], uint16(length))
	binary.BigEndian.PutUint16(b[6:8], uint16(db))
	b[8] = area
	b[9], b[10], b[11] = byte(addr>>16), byte(addr>>8), byte(addr)
	return b
}

// -------------------------------------------------------------------------
// 访问器 / 内存守卫 / 建站
// -------------------------------------------------------------------------

func TestPDULenAndNewServerErrors(t *testing.T) {
	srv := startS7(t, 0) // <=0 回落 480
	if got := srv.PDULen(); got != 480 {
		t.Fatalf("PDULen default = %d, want 480", got)
	}
	srv2 := startS7(t, 240)
	if got := srv2.PDULen(); got != 240 {
		t.Fatalf("PDULen = %d, want 240", got)
	}
	if s, err := NewServer("127.0.0.1:-1", 480); err == nil {
		_ = s.Close()
		t.Fatal("invalid listen address must fail")
	}
}

func TestRequestCount(t *testing.T) {
	srv := startS7(t, 480)
	c := dialSim(t, srv)
	handshake(t, c, 480)
	if srv.RequestCount() != 0 {
		t.Fatalf("handshake must not count as request, got %d", srv.RequestCount())
	}
	items := []s7.Item{{Area: s7.AreaDB, DB: 1, ByteAddr: 0, Bit: -1, Bytes: 2}}
	pdu, _ := s7.BuildRead(2, items)
	roundTrip(t, c, pdu)
	roundTrip(t, c, pdu)
	if got := srv.RequestCount(); got != 2 {
		t.Fatalf("RequestCount = %d, want 2", got)
	}
}

func TestMemoryGuards(t *testing.T) {
	srv := startS7(t, 480)
	srv.SetBytes(s7.AreaDB, 1, 0, []byte{0xAA, 0xBB})

	// 负偏移写被丢弃。
	srv.SetBytes(s7.AreaDB, 1, -1, []byte{0xFF})
	if got := srv.Bytes(s7.AreaDB, 1, 0, 2); got[0] != 0xAA {
		t.Fatalf("negative-offset write leaked: % x", got)
	}
	// 越界 / 负偏移 / 不存在区读回 nil。
	if srv.Bytes(s7.AreaDB, 1, -1, 1) != nil {
		t.Fatal("negative-offset read must be nil")
	}
	if srv.Bytes(s7.AreaDB, 1, 0, 100000) != nil {
		t.Fatal("over-length read must be nil")
	}
	if srv.Bytes(s7.AreaDB, 99, 0, 1) != nil {
		t.Fatal("missing DB read must be nil")
	}
	// 非法位号写被丢弃、读回 false。
	srv.SetBit(s7.AreaDB, 1, 0, -1, true)
	srv.SetBit(s7.AreaDB, 1, 0, 8, true)
	if srv.Bit(s7.AreaDB, 1, 0, -1) || srv.Bit(s7.AreaDB, 1, 0, 8) {
		t.Fatal("invalid bit index must read false")
	}
	if srv.Bit(s7.AreaDB, 99, 0, 0) {
		t.Fatal("missing DB bit must read false")
	}
	// 合法位置位 / 清位。
	srv.SetBit(s7.AreaDB, 1, 2, 3, true)
	if !srv.Bit(s7.AreaDB, 1, 2, 3) {
		t.Fatal("SetBit set failed")
	}
	srv.SetBit(s7.AreaDB, 1, 2, 3, false)
	if srv.Bit(s7.AreaDB, 1, 2, 3) {
		t.Fatal("SetBit clear failed")
	}
	// Ensure 扩容保留既有内容；SetBytes 自动扩容。
	srv.Ensure(s7.AreaDB, 1, 4096)
	if got := srv.Bytes(s7.AreaDB, 1, 0, 2); got[0] != 0xAA || got[1] != 0xBB {
		t.Fatalf("Ensure lost content: % x", got)
	}
	srv.SetBytes(s7.AreaDB, 1, 5000, []byte{0x11})
	if got := srv.Bytes(s7.AreaDB, 1, 5000, 1); got == nil || got[0] != 0x11 {
		t.Fatalf("SetBytes auto-grow failed: % x", got)
	}
}

func TestCloseIdempotent(t *testing.T) {
	srv, err := NewServer("127.0.0.1:0", 480)
	if err != nil {
		t.Fatalf("server: %v", err)
	}
	addr := srv.Addr()
	if err := srv.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("second close must be idempotent: %v", err)
	}
	if c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
		_ = c.Close()
		t.Fatal("listener still accepts after Close")
	}
}

// -------------------------------------------------------------------------
// 纯函数
// -------------------------------------------------------------------------

func TestParseItem(t *testing.T) {
	// 字节访问。
	it, err := parseItem(item12(s7.TSByte, 4, 1, s7.AreaDB, 16)[:])
	if err != nil || it.Area != s7.AreaDB || it.DB != 1 || it.ByteAddr != 2 || it.Bytes != 4 || it.BitAccess {
		t.Fatalf("byte item = %+v err=%v", it, err)
	}
	// 位访问：addr=2*8+3=19。
	it, err = parseItem(item12(s7.TSBit, 1, 1, s7.AreaDB, 19)[:])
	if err != nil || !it.BitAccess || it.ByteAddr != 2 || it.Bit != 3 {
		t.Fatalf("bit item = %+v err=%v", it, err)
	}
	// 坏规格。
	if _, err := parseItem(make([]byte, 11)); err == nil {
		t.Fatal("short item must fail")
	}
	bad := item12(s7.TSByte, 1, 1, s7.AreaDB, 0)
	bad[0] = 0x13
	if _, err := parseItem(bad[:]); err == nil {
		t.Fatal("bad var-spec must fail")
	}
	bad2 := item12(s7.TSByte, 1, 1, s7.AreaDB, 0)
	bad2[2] = 0x11
	if _, err := parseItem(bad2[:]); err == nil {
		t.Fatal("bad transport-size must fail")
	}
}

func TestPayloadBytes(t *testing.T) {
	if got := payloadBytes(s7.RSBit, 9); got != 2 {
		t.Fatalf("RSBit 9 = %d, want 2", got)
	}
	if got := payloadBytes(s7.RSByteWord, 16); got != 2 {
		t.Fatalf("RSByteWord 16 = %d, want 2", got)
	}
	if got := payloadBytes(s7.TSByte, 4); got != 4 {
		t.Fatalf("TSByte 4 = %d, want 4 (按字节)", got)
	}
}

func TestUserDataPayload(t *testing.T) {
	if p, ok := userDataPayload([]byte{0xFF, 0x09, 0, 2, 0x30, 0x41}); !ok || len(p) != 2 || p[0] != 0x30 {
		t.Fatalf("valid payload = % x ok=%v", p, ok)
	}
	if _, ok := userDataPayload([]byte{0xFF, 0x09}); ok {
		t.Fatal("short header must fail")
	}
	if _, ok := userDataPayload([]byte{0x00, 0x09, 0, 0}); ok {
		t.Fatal("bad header must fail")
	}
	if _, ok := userDataPayload([]byte{0xFF, 0x09, 0, 5, 0x30}); ok {
		t.Fatal("length overflow must fail")
	}
}

func TestBlockInfoPayload(t *testing.T) {
	// DB 与非 DB 的 p[10] 不同；长度字段与 mc7 钳制。
	p := blockInfoPayload(s7.BlockDB, 2, make([]byte, 3))
	if p[10] != 0x05 || binary.BigEndian.Uint16(p[12:14]) != 2 || binary.BigEndian.Uint32(p[14:18]) != 3 {
		t.Fatalf("db info = % x", p)
	}
	p = blockInfoPayload(s7.BlockOB, 1, nil)
	if p[10] != 0x01 {
		t.Fatalf("ob info p[10] = %02X, want 01", p[10])
	}
	big := blockInfoPayload(s7.BlockDB, 1, make([]byte, 70000))
	if binary.BigEndian.Uint32(big[14:18]) != 70000 {
		t.Fatal("load size must be full length")
	}
	if binary.BigEndian.Uint16(big[40:42]) != 0xFFFF {
		t.Fatalf("mc7 must clamp to FFFF, got %04X", binary.BigEndian.Uint16(big[40:42]))
	}
}

// -------------------------------------------------------------------------
// readItem / writeItem
// -------------------------------------------------------------------------

func TestReadItemBranches(t *testing.T) {
	srv := startS7(t, 480)
	srv.SetBytes(s7.AreaDB, 1, 0, []byte{0b10100101, 0x00})

	cases := []struct {
		name string
		it   s7.Item
		code byte
	}{
		{"missing db", s7.Item{Area: s7.AreaDB, DB: 99, ByteAddr: 0, Bytes: 1}, s7.CodeObjectNotFound},
		{"negative addr", s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: -1, Bytes: 1}, s7.CodeInvalidAddr},
		{"addr past end", s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 1024, Bytes: 1}, s7.CodeInvalidAddr},
		{"bit low", s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 0, BitAccess: true, Bit: -1}, s7.CodeInvalidAddr},
		{"bit high", s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 0, BitAccess: true, Bit: 8}, s7.CodeInvalidAddr},
		{"zero bytes", s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 0, Bytes: 0}, s7.CodeInvalidAddr},
		{"overflow", s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 1023, Bytes: 2}, s7.CodeInvalidAddr},
	}
	for _, tc := range cases {
		if _, code := srv.readItem(tc.it); code != tc.code {
			t.Errorf("%s: code = %02X, want %02X", tc.name, code, tc.code)
		}
	}
	// 位读 OK。
	if buf, code := srv.readItem(s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 0, BitAccess: true, Bit: 2}); code != s7.CodeOK || buf[0] != 1 {
		t.Fatalf("bit read = % x code %02X", buf, code)
	}
	// 字节读 OK。
	if buf, code := srv.readItem(s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 0, Bytes: 1}); code != s7.CodeOK || buf[0] != 0xA5 {
		t.Fatalf("byte read = % x code %02X", buf, code)
	}
}

func TestWriteItemBranches(t *testing.T) {
	srv := startS7(t, 480)
	cases := []struct {
		name string
		it   s7.Item
		v    []byte
		code byte
	}{
		{"input denied", s7.Item{Area: s7.AreaInput, ByteAddr: 0, Bytes: 1}, []byte{1}, s7.CodeAccessDenied},
		{"missing db", s7.Item{Area: s7.AreaDB, DB: 99, ByteAddr: 0, Bytes: 1}, []byte{1}, s7.CodeObjectNotFound},
		{"negative addr", s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: -1, Bytes: 1}, []byte{1}, s7.CodeInvalidAddr},
		{"addr past end", s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 1024, Bytes: 1}, []byte{1}, s7.CodeInvalidAddr},
		{"bit low", s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 0, BitAccess: true, Bit: -1}, []byte{1}, s7.CodeInvalidAddr},
		{"bit len", s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 0, BitAccess: true, Bit: 0}, []byte{1, 2}, s7.CodeInvalidAddr},
		{"zero bytes", s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 0, Bytes: 0}, []byte{}, s7.CodeInvalidAddr},
		{"len mismatch", s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 0, Bytes: 2}, []byte{1}, s7.CodeInvalidAddr},
		{"overflow", s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 1023, Bytes: 2}, []byte{1, 2}, s7.CodeInvalidAddr},
	}
	for _, tc := range cases {
		if code := srv.writeItem(tc.it, tc.v); code != tc.code {
			t.Errorf("%s: code = %02X, want %02X", tc.name, code, tc.code)
		}
	}
	// 位置位 / 清位。
	if code := srv.writeItem(s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 0, BitAccess: true, Bit: 1}, []byte{1}); code != s7.CodeOK || !srv.Bit(s7.AreaDB, 1, 0, 1) {
		t.Fatal("bit set failed")
	}
	if code := srv.writeItem(s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 0, BitAccess: true, Bit: 1}, []byte{0}); code != s7.CodeOK || srv.Bit(s7.AreaDB, 1, 0, 1) {
		t.Fatal("bit clear failed")
	}
	// 字节写。
	if code := srv.writeItem(s7.Item{Area: s7.AreaDB, DB: 1, ByteAddr: 0, Bytes: 2}, []byte{0x12, 0x34}); code != s7.CodeOK {
		t.Fatal("byte write failed")
	}
	if got := srv.Bytes(s7.AreaDB, 1, 0, 2); got[0] != 0x12 || got[1] != 0x34 {
		t.Fatalf("byte write = % x", got)
	}
}

// -------------------------------------------------------------------------
// handlePDU / handleRead / handleWrite / handleUserData 错误分支
// -------------------------------------------------------------------------

func TestHandlePDURejects(t *testing.T) {
	srv := startS7(t, 480)
	st := &connState{uploads: map[byte]*uploadState{}}
	hdr := func(rosctr byte, pl, dl int) []byte {
		b := make([]byte, 10)
		b[0] = s7.S7ProtoID
		b[1] = rosctr
		binary.BigEndian.PutUint16(b[6:8], uint16(pl))
		binary.BigEndian.PutUint16(b[8:10], uint16(dl))
		return b
	}
	// 参数区声明 2 字节但实际只给 1 字节（功能码合法）：长度校验必须拒绝，
	// 否则会拿 cap 里的零字节当参数继续处理。留足 cap 以暴露「切片不 panic」。
	trunc := make([]byte, 11, 32)
	trunc[0], trunc[1] = s7.S7ProtoID, s7.ROSCTRJob
	binary.BigEndian.PutUint16(trunc[6:8], 2)
	trunc[10] = s7.FuncRead
	cases := [][]byte{
		make([]byte, 9),                                     // 头过短
		append([]byte{0x33}, make([]byte, 9)...),            // 协议号错
		append(hdr(s7.ROSCTRJob, 5, 0), make([]byte, 2)...), // 长度溢出
		hdr(s7.ROSCTRJob, 0, 0),                             // 参数区空
		append(hdr(s7.ROSCTRAckData, 1, 0), 0x04),           // 非 Job/UserData
		trunc, // 合法功能码但参数截断
	}
	for i, raw := range cases {
		if _, ok := srv.handlePDU(raw, st); ok {
			t.Errorf("case %d must be rejected", i)
		}
	}
}

func TestHandleReadBranches(t *testing.T) {
	srv := startS7(t, 480)
	srv.SetBytes(s7.AreaDB, 1, 0, []byte{0xA5})

	// 参数区过短。
	resp := srv.handleRead(1, []byte{s7.FuncRead})
	if p, _ := splitAck(t, resp); len(p) != 2 || p[1] != 0 {
		t.Fatalf("short param ack = % x", p)
	}
	// item 截断（count=1 但无 12 字节）。
	resp = srv.handleRead(1, []byte{s7.FuncRead, 1})
	if _, d := splitAck(t, resp); d[0] != 0x05 {
		t.Fatalf("truncated item code = %02X", d[0])
	}
	// 坏 item 规格。
	bad := item12(s7.TSByte, 1, 1, s7.AreaDB, 0)
	bad[0] = 0x13
	resp = srv.handleRead(1, append([]byte{s7.FuncRead, 1}, bad[:]...))
	if _, d := splitAck(t, resp); d[0] != 0x05 {
		t.Fatalf("bad item code = %02X", d[0])
	}
	// 位读：RSBit、长度 1。
	bit := item12(s7.TSBit, 1, 1, s7.AreaDB, 2)
	resp = srv.handleRead(1, append([]byte{s7.FuncRead, 1}, bit[:]...))
	if _, d := splitAck(t, resp); d[0] != s7.CodeOK || d[1] != s7.RSBit || d[4] != 1 {
		t.Fatalf("bit read data = % x", d)
	}
	// 奇数字节读：末尾补一个填充字节。
	one := item12(s7.TSByte, 1, 1, s7.AreaDB, 0)
	resp = srv.handleRead(1, append([]byte{s7.FuncRead, 1}, one[:]...))
	if _, d := splitAck(t, resp); len(d) != 6 || d[5] != 0x00 {
		t.Fatalf("odd read must pad, data = % x", d)
	}
}

func TestHandleWriteBranches(t *testing.T) {
	srv := startS7(t, 480)
	// 参数区过短。
	resp := srv.handleWrite(1, []byte{s7.FuncWrite}, nil)
	if p, _ := splitAck(t, resp); len(p) != 2 || p[1] != 0 {
		t.Fatalf("short param ack = % x", p)
	}
	// item 截断。
	resp = srv.handleWrite(1, []byte{s7.FuncWrite, 1}, nil)
	if _, d := splitAck(t, resp); d[0] != 0x05 {
		t.Fatalf("truncated item code = %02X", d[0])
	}
	// 数据头不足 4 字节。
	it := item12(s7.TSByte, 1, 1, s7.AreaDB, 0)
	resp = srv.handleWrite(1, append([]byte{s7.FuncWrite, 1}, it[:]...), []byte{0xFF})
	if _, d := splitAck(t, resp); d[0] != 0x05 {
		t.Fatalf("short data header code = %02X", d[0])
	}
	// 坏 item 规格。
	bad := item12(s7.TSByte, 1, 1, s7.AreaDB, 0)
	bad[0] = 0x13
	resp = srv.handleWrite(1, append([]byte{s7.FuncWrite, 1}, bad[:]...), []byte{s7.CodeOK, s7.RSByteWord, 0, 8, 0xAA})
	if _, d := splitAck(t, resp); d[0] != 0x05 {
		t.Fatalf("bad item code = %02X", d[0])
	}
	// 载荷越界（长度字段声明 8 位=1 字节，但数据只给头）。
	resp = srv.handleWrite(1, append([]byte{s7.FuncWrite, 1}, it[:]...), []byte{s7.CodeOK, s7.RSByteWord, 0, 8})
	if _, d := splitAck(t, resp); d[0] != 0x05 {
		t.Fatalf("payload overflow code = %02X", d[0])
	}
}

func TestHandleUserDataBranches(t *testing.T) {
	srv := startS7(t, 480)
	// 参数区非 8 字节。
	resp := srv.handleUserData(1, []byte{0, 0, 0, 0, 0}, nil)
	if resp == nil {
		t.Fatal("short userdata param must still answer")
	}
	// ListBlocksOfType 坏数据头。
	param := make([]byte, 8)
	param[5] = s7.UserDataGroupBlocks
	param[6] = s7.UserDataListBlocksOfType
	resp = srv.handleUserData(1, param, []byte{0x00})
	if resp == nil {
		t.Fatal("bad list payload must still answer")
	}
	// BlockInfo 坏数据头（短 / 非 0x30）。
	param[6] = s7.UserDataBlockInfo
	if resp = srv.handleUserData(1, param, []byte{0x00}); resp == nil {
		t.Fatal("bad blockinfo payload must still answer")
	}
	// BlockInfo 块号非数字（payload 需 ≥8 字节才能走到 Atoi）。
	badNum := []byte{0xFF, 0x09, 0, 8, 0x30, s7.BlockDB, 'X', 'X', 'X', 'X', 'X', 0x00}
	resp = srv.handleUserData(1, param, badNum)
	if resp == nil {
		t.Fatal("non-numeric block number must still answer")
	}
}

// -------------------------------------------------------------------------
// serve / readTPKT：坏帧断链（真实 TCP）
// -------------------------------------------------------------------------

func expectClose(t *testing.T, c net.Conn, frame []byte) {
	t.Helper()
	writeFrame(t, c, frame)
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := io.ReadFull(c, make([]byte, 1)); err == nil {
		t.Fatal("bad frame must close the connection")
	}
}

func TestServeBadFrames(t *testing.T) {
	srv := startS7(t, 480)
	tpkt := func(payload []byte) []byte {
		b := []byte{s7.TPKTVersion, 0, 0, byte(4 + len(payload))}
		return append(b, payload...)
	}
	cases := []struct {
		name  string
		frame []byte
	}{
		{"bad tpkt version", []byte{0x04, 0, 0, 8, 0, 0, 0, 0}},
		{"tpkt length too small", []byte{s7.TPKTVersion, 0, 0, 2}},
		{"tpkt length too big", []byte{s7.TPKTVersion, 0, 0x21, 0x00}},
		{"unknown cotp type", tpkt([]byte{0x02, 0xAA, 0x00})},
		{"short dt", tpkt([]byte{0x02, s7.COTPDT})},
		{"short cotp payload", tpkt([]byte{0x01})},
		{"bad s7 pdu", s7.WrapDT([]byte{0x32, 0x01})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := dialSim(t, srv)
			expectClose(t, c, tc.frame)
		})
	}
}

// Setup 协商取「对端请求」与「本机配置」的较小值。
func TestSetupNegotiatesDown(t *testing.T) {
	srv := startS7(t, 480)
	c := dialSim(t, srv)
	writeFrame(t, c, s7.COTPConnect())
	readFrame(t, c) // CC
	setup := s7.WrapDT(s7.BuildPDU(s7.ROSCTRJob, 1, s7.SetupParams(240), nil))
	writeFrame(t, c, setup)
	resp, err := s7.Parse(readFrame(t, c))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	n, err := s7.ParseSetupAck(resp)
	if err != nil {
		t.Fatalf("setup ack: %v", err)
	}
	if n != 240 {
		t.Fatalf("negotiated = %d, want 240 (min of 240/480)", n)
	}
}

// 极小 PDU 时上传分片被钳到 1 字节，仍要能完整传完（直接驱动 handler，
// 绕过 Setup 协商的最小 PDU 校验）。
func TestUploadTinyPDU(t *testing.T) {
	srv := startS7(t, 10)
	want := []byte{1, 2, 3}
	srv.SetBlock(s7.BlockDB, 5, want)
	st := &connState{uploads: map[byte]*uploadState{}}
	req, _ := s7.BuildStartUpload(2, s7.BlockDB, 5)
	pl := int(binary.BigEndian.Uint16(req[6:8]))
	if _, ok := srv.handleStartUpload(2, req[10:10+pl], st); !ok {
		t.Fatal("start upload rejected")
	}
	var got []byte
	for i := 0; i < 10; i++ {
		resp, ok := srv.handleUpload(3, []byte{s7.FuncUpload, 0, 0, 0, 0, 0, 0, 1}, st)
		if !ok {
			t.Fatalf("upload %d rejected", i)
		}
		p, d := splitAck(t, resp)
		n := int(binary.BigEndian.Uint16(d[0:2]))
		if n > 1 {
			t.Fatalf("tiny PDU must clamp chunk to 1, got %d", n)
		}
		got = append(got, d[4:4+n]...)
		if p[1] == 0 { // last
			break
		}
	}
	if string(got) != string(want) {
		t.Fatalf("uploaded % x, want % x", got, want)
	}
}

// 开始上传的块号非数字：协议错误断链。
func TestStartUploadBadNumber(t *testing.T) {
	srv := startS7(t, 480)
	c := dialSim(t, srv)
	handshake(t, c, 480)
	param := append([]byte{s7.FuncStartUpload, 0, 0, 0, 0, 0, 0, 0, 9},
		[]byte("_0AXXXXXA")...)
	expectClose(t, c, s7.WrapDT(s7.BuildPDU(s7.ROSCTRJob, 2, param, nil)))
}

// handleUpload / handleEndUpload 的参数与会话守卫（直接构造）。
func TestUploadEndGuards(t *testing.T) {
	srv := startS7(t, 480)
	st := &connState{uploads: map[byte]*uploadState{1: {data: []byte{1, 2}}}}
	badUpload := [][]byte{
		{s7.FuncUpload},                       // 长度非 8
		{0x99, 0, 0, 0, 0, 0, 0, 1},           // 功能码错
		{s7.FuncUpload, 0, 0, 0, 0, 0, 0, 99}, // 未知会话 id
	}
	for i, p := range badUpload {
		if _, ok := srv.handleUpload(1, p, st); ok {
			t.Errorf("upload case %d must be rejected", i)
		}
	}
	badEnd := [][]byte{
		{s7.FuncEndUpload},                       // 长度非 8
		{0x99, 0, 0, 0, 0, 0, 0, 1},              // 功能码错
		{s7.FuncEndUpload, 0, 0, 0, 0, 0, 0, 99}, // 未知会话 id
	}
	for i, p := range badEnd {
		if _, ok := srv.handleEndUpload(1, p, st); ok {
			t.Errorf("end case %d must be rejected", i)
		}
	}
}

// readTPKT 读完头后身体读失败（对端提前断开）。
type halfConn struct {
	rd []byte
}

func (c *halfConn) Read(p []byte) (int, error) {
	if len(c.rd) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.rd)
	c.rd = c.rd[n:]
	return n, nil
}
func (c *halfConn) Write(p []byte) (int, error)      { return len(p), nil }
func (c *halfConn) Close() error                     { return nil }
func (c *halfConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *halfConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c *halfConn) SetDeadline(time.Time) error      { return nil }
func (c *halfConn) SetReadDeadline(time.Time) error  { return nil }
func (c *halfConn) SetWriteDeadline(time.Time) error { return nil }

func TestReadTPKTBodyError(t *testing.T) {
	// 头声明 100 字节，但只给 4 字节头就 EOF。
	c := &halfConn{rd: []byte{s7.TPKTVersion, 0, 0, 100}}
	if _, err := readTPKT(c); err == nil {
		t.Fatal("body read failure must surface")
	}
}

// serve 的应答写失败分支（真实 socket 上不可确定性触发，用 stub 注入）。
type serveConn struct {
	rd       []byte
	writeErr error
	writes   int
}

func (c *serveConn) Read(p []byte) (int, error) {
	if len(c.rd) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.rd)
	c.rd = c.rd[n:]
	return n, nil
}
func (c *serveConn) Write(p []byte) (int, error) {
	c.writes++
	if c.writeErr != nil {
		return 0, c.writeErr
	}
	return len(p), nil
}
func (c *serveConn) Close() error                     { return nil }
func (c *serveConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *serveConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c *serveConn) SetDeadline(time.Time) error      { return nil }
func (c *serveConn) SetReadDeadline(time.Time) error  { return nil }
func (c *serveConn) SetWriteDeadline(time.Time) error { return nil }

func TestServeCRWriteError(t *testing.T) {
	srv := startS7(t, 480)
	c := &serveConn{rd: s7.COTPConnect(), writeErr: errors.New("broken pipe")}
	srv.serve(c)
	if c.writes != 1 {
		t.Fatalf("writes = %d, want 1 (CC write attempted then return)", c.writes)
	}
}

func TestServeDTWriteError(t *testing.T) {
	srv := startS7(t, 480)
	items := []s7.Item{{Area: s7.AreaDB, DB: 1, ByteAddr: 0, Bit: -1, Bytes: 2}}
	pdu, _ := s7.BuildRead(2, items)
	c := &serveConn{rd: s7.WrapDT(pdu), writeErr: errors.New("broken pipe")}
	srv.serve(c)
	if c.writes != 1 {
		t.Fatalf("writes = %d, want 1 (DT response write attempted then return)", c.writes)
	}
}
