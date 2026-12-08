package s7

// 本文件补齐 s7.go / block.go 的边角分支：TPKT 与 COTP 的各类错误、Parse 的
// 分层拒绝、协商长度钳制、读写入参校验、ItemError 的文案与分类全表、读应答的
// 截断项、ItemOf 的越界与非 bool 位拒绝、以及块服务（USER_DATA/上传）的各错误
// 与 Rosctr 校验。既有测试钉了黄金帧与核心往返，但这些防御分支此前没有逐一覆盖。

import (
	"bytes"
	"strings"
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

// ---------------------------------------------------------------------------
// ParseTPKT 的各类拒绝 + 成功剥离
// ---------------------------------------------------------------------------

func TestParseTPKTErrors(t *testing.T) {
	// 过短：不足 4 字节。
	if _, err := ParseTPKT([]byte{0x03, 0x00}); err == nil {
		t.Fatal("short tpkt must error")
	}
	// 版本错。
	if _, err := ParseTPKT([]byte{0x04, 0x00, 0x00, 0x04}); err == nil {
		t.Fatal("bad version must error")
	}
	// 长度下界 <4。
	if _, err := ParseTPKT([]byte{0x03, 0x00, 0x00, 0x03}); err == nil {
		t.Fatal("length 3 must error")
	}
	// 长度上界 >8192。
	if _, err := ParseTPKT([]byte{0x03, 0x00, 0x20, 0x01}); err == nil {
		t.Fatal("length 8193 must error")
	}
	// 声明长度大于实际。
	if _, err := ParseTPKT([]byte{0x03, 0x00, 0x00, 0x08, 0xAA}); err == nil {
		t.Fatal("truncated tpkt must error")
	}
	// 成功：剥离 4 字节头，返回 [4:n]。
	payload, err := ParseTPKT([]byte{0x03, 0x00, 0x00, 0x06, 0x11, 0x22})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !bytes.Equal(payload, []byte{0x11, 0x22}) {
		t.Fatalf("payload = % x", payload)
	}
}

// ---------------------------------------------------------------------------
// COTPConnectWith 的机架/槽钳制
// ---------------------------------------------------------------------------

func TestCOTPConnectWithClamp(t *testing.T) {
	// 合法 rack 0 slot 2 = 默认值。
	base := COTPConnect()
	// rack 越界（负数/超 7）钳到 0；slot 越界（负数/超 31）钳到 2。
	for _, tc := range []struct{ rack, slot int }{
		{-1, 2}, {8, 2}, {0, -1}, {0, 32},
	} {
		if got := COTPConnectWith(tc.rack, tc.slot); !bytes.Equal(got, base) {
			t.Fatalf("rack=%d slot=%d not clamped to default:\n% x", tc.rack, tc.slot, got)
		}
	}
	// 上界 rack 7 slot 31 合法：TSAP = 0x0100 + 7*32 + 31 = 0x01FF。
	edge := COTPConnectWith(7, 31)
	if tsap := edge[17:19]; !bytes.Equal(tsap, []byte{0x01, 0xFF}) {
		t.Fatalf("edge tsap = % x, want 01 ff", tsap)
	}
}

// ---------------------------------------------------------------------------
// ParseCOTPConnect 的错误分层
// ---------------------------------------------------------------------------

func TestParseCOTPConnectErrors(t *testing.T) {
	// TPKT 层错误直接透传。
	if err := ParseCOTPConnect([]byte{0x03, 0x00}); err == nil {
		t.Fatal("short tpkt must error")
	}
	// TPKT 后 COTP 载荷不足 2 字节。
	if err := ParseCOTPConnect(TPKT([]byte{0x11})); err == nil {
		t.Fatal("short cotp must error")
	}
}

// ---------------------------------------------------------------------------
// PDU.Error 与 Parse 的分层拒绝
// ---------------------------------------------------------------------------

func TestPDUErrorNilWhenClean(t *testing.T) {
	p := PDU{ROSCTR: ROSCTRAckData}
	if err := p.Error(); err != nil {
		t.Fatalf("clean pdu Error() = %v, want nil", err)
	}
}

func TestParseErrors(t *testing.T) {
	// TPKT 层错误透传。
	if _, err := Parse([]byte{0x03, 0x00}); err == nil {
		t.Fatal("short tpkt must error")
	}
	// COTP 载荷不足 2 字节。
	if _, err := Parse(TPKT([]byte{0x02})); err == nil {
		t.Fatal("short cotp payload must error")
	}
	// COTP CC / CR 出现在 DT 流里：必须是错误，不能当数据解析。断言具体文案，
	// 否则把这两类显式拒绝去掉后，后续的「协议 ID 错」也会报错，测不出差别。
	for _, pduType := range []byte{COTPCC, COTPCR} {
		_, err := Parse(TPKT([]byte{0x02, pduType}))
		if err == nil || !strings.Contains(err.Error(), "unexpected cotp pdu type") {
			t.Fatalf("cotp type %#02x err = %v, want unexpected cotp pdu type", pduType, err)
		}
	}
	// COTP DT 头不足 3 字节。
	if _, err := Parse(TPKT([]byte{0x02, COTPDT})); err == nil {
		t.Fatal("short cotp dt must error")
	}
	// DT 之后 S7 头不足 10 字节。
	if _, err := Parse(TPKT([]byte{0x02, COTPDT, 0x80, 0x32})); err == nil {
		t.Fatal("short s7 header must error")
	}
	// 协议 ID 错（10 字节头齐但首字节非 0x32）。
	badProto := []byte{0x02, COTPDT, 0x80}
	badProto = append(badProto, 0x33, 0x01, 0, 0, 0, 0, 0, 0, 0, 0)
	if _, err := Parse(TPKT(badProto)); err == nil {
		t.Fatal("bad protocol id must error")
	}
	// Rosctr 需要 12 字节头但载荷只有 10：header 太短。断言具体文案，
	// 该守卫虽被后续 truncation 检查覆盖，但语义上是「头本身不够」。
	shortHdr := []byte{0x02, COTPDT, 0x80}
	shortHdr = append(shortHdr, 0x32, ROSCTRAckData, 0, 0, 0, 0, 0, 0, 0, 0)
	if _, err := Parse(TPKT(shortHdr)); err == nil || !strings.Contains(err.Error(), "header too short for rosctr") {
		t.Fatalf("ackdata short header err = %v, want header too short for rosctr", err)
	}
	// 头声明的参数+数据长度超过实际：pdu truncated。
	trunc := []byte{0x02, COTPDT, 0x80}
	// 头 10：proto, rosctr=job, red, ref, paramLen=0xFF, dataLen=0x10
	trunc = append(trunc, 0x32, ROSCTRJob, 0, 0, 0, 1, 0x00, 0x08, 0x00, 0x10)
	if _, err := Parse(TPKT(trunc)); err == nil {
		t.Fatal("declared length beyond payload must error")
	}
}

// ---------------------------------------------------------------------------
// SetupParams 钳制 + ParseSetupAck 上界钳制与 Rosctr 校验
// ---------------------------------------------------------------------------

func TestSetupParamsClamp(t *testing.T) {
	// 默认 480。
	want := []byte{FuncSetup, 0x00, 0x00, 0x01, 0x00, 0x01, 0x01, 0xE0}
	for _, n := range []int{0, -1, 961, 10000} {
		if got := SetupParams(n); !bytes.Equal(got, want) {
			t.Fatalf("SetupParams(%d) = % x, want default 480", n, got)
		}
	}
	// 合法值原样编码（240 = 0x00F0）。
	if got := SetupParams(240); !bytes.Equal(got, []byte{FuncSetup, 0, 0, 1, 0, 1, 0x00, 0xF0}) {
		t.Fatalf("SetupParams(240) = % x", got)
	}
}

func TestParseSetupAckClampAndErrors(t *testing.T) {
	// 上界钳制：协商 1024（0x0400）应被压到 960（0x03C0）。
	pdu := PDU{ROSCTR: ROSCTRAckData, Param: mustHex(t, "f000000100010400")}
	if got, err := ParseSetupAck(pdu); err != nil || got != 960 {
		t.Fatalf("1024 -> %d, %v, want 960", got, err)
	}
	// Rosctr 非 ACK 类。
	if _, err := ParseSetupAck(PDU{ROSCTR: ROSCTRJob, Param: mustHex(t, "f0000001000100f0")}); err == nil {
		t.Fatal("job rosctr must error")
	}
	// 参数不足 8 字节。
	if _, err := ParseSetupAck(PDU{ROSCTR: ROSCTRAckData, Param: mustHex(t, "f00000010001")}); err == nil {
		t.Fatal("short param must error")
	}
	// 参数首字节非功能码。
	if _, err := ParseSetupAck(PDU{ROSCTR: ROSCTRAckData, Param: mustHex(t, "e0000001000100f0")}); err == nil {
		t.Fatal("wrong func must error")
	}
}

// ---------------------------------------------------------------------------
// BuildRead / BuildWrite 入参校验
// ---------------------------------------------------------------------------

func TestBuildReadLimits(t *testing.T) {
	if _, err := BuildRead(1, nil); err == nil {
		t.Fatal("zero items must error")
	}
	items := make([]Item, 21)
	for i := range items {
		items[i] = Item{Area: AreaDB, DB: 1, ByteAddr: i, Bit: -1, Bytes: 1}
	}
	if _, err := BuildRead(1, items); err == nil {
		t.Fatal("21 items must error")
	}
	// 20 项是上界，必须通过。
	if _, err := BuildRead(1, items[:20]); err != nil {
		t.Fatalf("20 items must succeed: %v", err)
	}
}

func TestValidateItemByteAddrRange(t *testing.T) {
	// ByteAddr 越界：<0 或 >0x7FFFF。
	bad := []Item{
		{Area: AreaMerker, ByteAddr: -1, Bit: -1, Bytes: 1},
		{Area: AreaMerker, ByteAddr: 0x80000, Bit: -1, Bytes: 1},
	}
	for i, it := range bad {
		if _, err := BuildRead(1, []Item{it}); err == nil {
			t.Fatalf("byte addr case %d must error", i)
		}
	}
}

func TestBuildWriteRejectsBadItem(t *testing.T) {
	// 无效区：validateItem 直接拒绝。
	items := []Item{{Area: 0x99, ByteAddr: 0, Bit: -1, Bytes: 1}}
	if _, err := BuildWrite(1, items, [][]byte{{0x00}}); err == nil {
		t.Fatal("invalid area must error")
	}
}

func TestBuildWriteBitAccess(t *testing.T) {
	// 位写：传输尺寸 RSBit、长度位=1、值 1 字节、长度奇数补 0x00 对齐。
	items := []Item{{Area: AreaMerker, ByteAddr: 1, Bit: 3, BitAccess: true}}
	pdu, err := BuildWrite(2, items, [][]byte{{0x01}})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	// 参数：05 01 + item，item 的 ts 应为请求侧位类型 TSBit(0x01)。
	if pdu[10+2+3] != TSBit {
		t.Fatalf("item ts = %#02x, want TSBit", pdu[10+2+3])
	}
	// 数据区：00 03 0001 + 01 + 00(对齐) = 6 字节。dataLen 在 pdu[8:10]。
	dataLen := int(pdu[8])<<8 | int(pdu[9])
	if dataLen != 6 {
		t.Fatalf("data len = %d, want 6", dataLen)
	}
	// 位写地址 = 字节 1×8 + 位 3 = 11 = 0x00000B。
	if got := pdu[len(pdu)-1]; got != 0x00 {
		t.Fatalf("last byte = %#x, want pad", got)
	}
	data := pdu[10+2+12:] // 头(10) + 参数(功能码+项数+item=14)
	if !bytes.Equal(data, []byte{0x00, RSBit, 0x00, 0x01, 0x01, 0x00}) {
		t.Fatalf("data = % x", data)
	}
}

// ---------------------------------------------------------------------------
// ItemError 文案与分类全表
// ---------------------------------------------------------------------------

func TestItemErrorTable(t *testing.T) {
	cases := []struct {
		code byte
		text string
		kind driver.ErrorKind
	}{
		{CodeOK, "ok", driver.ErrProtocol},
		{CodeHardware, "hardware fault", driver.ErrProtocol},
		{CodeAccessDenied, "access denied", driver.ErrPermission},
		{CodeInvalidAddr, "address out of range", driver.ErrAddress},
		{CodeTypeNotSupport, "data type not supported", driver.ErrUnsupported},
		{CodeTypeInconsistent, "data type inconsistent", driver.ErrUnsupported},
		{CodeObjectNotFound, "object does not exist", driver.ErrAddress},
		{0x99, "unknown", driver.ErrProtocol}, // 未知码兜底
	}
	for _, c := range cases {
		e := ItemError{Code: c.code}
		if got := e.CodeText(); got != c.text {
			t.Fatalf("code %#02x text = %q, want %q", c.code, got, c.text)
		}
		if got := e.Kind(); got != c.kind {
			t.Fatalf("code %#02x kind = %v, want %v", c.code, got, c.kind)
		}
	}
	// Error() 必须把码与文案都带上。
	e := ItemError{Code: CodeAccessDenied}
	if s := e.Error(); s != "s7: item error 0x03 (access denied)" {
		t.Fatalf("Error() = %q", s)
	}
}

// ---------------------------------------------------------------------------
// ParseReadAck 的 Rosctr/参数/截断项拒绝
// ---------------------------------------------------------------------------

func TestParseReadAckErrors(t *testing.T) {
	items := []Item{{Area: AreaDB, DB: 1, ByteAddr: 0, Bit: -1, Bytes: 1}}
	// Rosctr 非 ACK_DATA。给一份「去掉首项校验即能解析成功」的参数+数据。
	okAck := PDU{ROSCTR: ROSCTRAckData, Param: []byte{FuncRead, 1}, Data: []byte{CodeOK, RSByteWord, 0, 8, 0x7f}}
	if _, _, err := ParseReadAck(PDU{ROSCTR: ROSCTRJob, Param: okAck.Param, Data: okAck.Data}, items); err == nil {
		t.Fatal("job rosctr must error")
	}
	// 参数不足 2 字节。
	if _, _, err := ParseReadAck(PDU{ROSCTR: ROSCTRAckData, Param: []byte{FuncRead}}, items); err == nil {
		t.Fatal("short param must error")
	}
	// 参数首字节非读功能码。
	if _, _, err := ParseReadAck(PDU{ROSCTR: ROSCTRAckData, Param: []byte{FuncWrite, 1}}, items); err == nil {
		t.Fatal("wrong func must error")
	}
	// 数据区不足 4 字节（项头都不完整）。
	if _, _, err := ParseReadAck(PDU{ROSCTR: ROSCTRAckData, Param: []byte{FuncRead, 1}, Data: []byte{CodeOK, RSByteWord}}, items); err == nil {
		t.Fatal("truncated item header must error")
	}
}

// ---------------------------------------------------------------------------
// ItemOf 的越界/非法位/显式长度
// ---------------------------------------------------------------------------

func TestItemOfErrors(t *testing.T) {
	// 未知区。
	if _, err := ItemOf(driver.PointRef{ID: "x", DataType: model.TypeBool,
		Address: model.Address{Area: "nope"}}); err == nil {
		t.Fatal("unknown area must error")
	}
	// bool 但 bit 越界（>7）。
	if _, err := ItemOf(driver.PointRef{ID: "x", DataType: model.TypeBool,
		Address: model.Address{Area: "db", DB: 1, Bit: 8}}); err == nil {
		t.Fatal("bool bit 8 must error")
	}
	// bool 但 bit 为负。
	if _, err := ItemOf(driver.PointRef{ID: "x", DataType: model.TypeBool,
		Address: model.Address{Area: "db", DB: 1, Bit: -1}}); err == nil {
		t.Fatal("bool bit -1 must error")
	}
	// 非 bool 但显式设了 bit>0。
	if _, err := ItemOf(driver.PointRef{ID: "x", DataType: model.TypeFloat32,
		Address: model.Address{Area: "db", DB: 1, Bit: 3}}); err == nil {
		t.Fatal("non-bool with bit must error")
	}
}

func TestItemOfStringExplicitLength(t *testing.T) {
	it, err := ItemOf(driver.PointRef{
		ID: "s", DataType: model.TypeString, Length: 8,
		Address: model.Address{Area: "db", DB: 1, Offset: 4},
	})
	if err != nil {
		t.Fatalf("string with length: %v", err)
	}
	if it.Bytes != 8 {
		t.Fatalf("bytes = %d, want 8", it.Bytes)
	}
}

// ---------------------------------------------------------------------------
// block.go：USER_DATA 与块上传的错误分支
// ---------------------------------------------------------------------------

func TestParseUserDataErrors(t *testing.T) {
	// 构造一份合法参数，使「仅 Rosctr 错误」时去掉 Rosctr 校验会成功——这样
	// 移除该校验才能被观测到。
	param := make([]byte, 12)
	param[2], param[4], param[5], param[6] = 0x12, 0x12, 0x43, UserDataListAll
	// Rosctr 非 USER_DATA。
	if _, err := ParseUserData(PDU{ROSCTR: ROSCTRJob, Param: param}); err == nil {
		t.Fatal("wrong rosctr must error")
	}
	// 空的 data 区：合法，返回 nil 负载。
	ud, err := ParseUserData(PDU{ROSCTR: ROSCTRUserData, Param: param})
	if err != nil || ud.Payload != nil {
		t.Fatalf("empty data: %+v, %v", ud, err)
	}
	// 数据区不足 4 字节。
	if _, err := ParseUserData(PDU{ROSCTR: ROSCTRUserData, Param: param, Data: []byte{0xFF, 0x09}}); err == nil {
		t.Fatal("data <4 must error")
	}
	// 数据头声明长度超过实际。
	short := []byte{0xFF, 0x09, 0x00, 0x08, 0x01}
	if _, err := ParseUserData(PDU{ROSCTR: ROSCTRUserData, Param: param, Data: short}); err == nil {
		t.Fatal("payload length beyond data must error")
	}
}

func TestBuildStartUploadErrors(t *testing.T) {
	// 未知块类型。
	if _, err := BuildStartUpload(1, 0x99, 1); err == nil {
		t.Fatal("unknown block type must error")
	}
	// 块号越界。
	if _, err := BuildStartUpload(1, BlockDB, 100000); err == nil {
		t.Fatal("block number 100000 must error")
	}
	if _, err := BuildStartUpload(1, BlockDB, -1); err == nil {
		t.Fatal("block number -1 must error")
	}
}

func TestParseStartUploadWrongRosctr(t *testing.T) {
	param := mustHex(t, "1d000000000000070000003030313233")
	if _, err := ParseStartUpload(PDU{ROSCTR: ROSCTRJob, Param: param}); err == nil {
		t.Fatal("job rosctr must error")
	}
}

func TestParseUploadErrors(t *testing.T) {
	data := []byte{0x00, 0x03, 0x00, 0xFB, 0xAA, 0xBB, 0xCC}
	// Rosctr 非 ACK。
	if _, err := ParseUpload(PDU{ROSCTR: ROSCTRJob, Param: []byte{FuncUpload, 0}, Data: data}); err == nil {
		t.Fatal("job rosctr must error")
	}
	// 数据区不足 4 字节。
	if _, err := ParseUpload(PDU{ROSCTR: ROSCTRAckData, Param: []byte{FuncUpload, 0}, Data: []byte{0, 1}}); err == nil {
		t.Fatal("data <4 must error")
	}
}

func TestParseEndUploadWrongRosctr(t *testing.T) {
	if err := ParseEndUpload(PDU{ROSCTR: ROSCTRJob, Param: []byte{FuncEndUpload}}); err == nil {
		t.Fatal("job rosctr must error")
	}
}
