package dnp3

// driver_more_test.go 补齐 DNP3 驱动的错误分支与协议边界。
//
// 既有 driver_test.go 用内置从站（internal/sim/dnp3）跑正常链路：那条路径
// 覆盖「设备是对的」的世界。这里补三类东西：
//
//  1. 纯函数矩阵（值转换、质量位、命令回显、线格式范围）。这些分支靠真实
//     从站很难触发，但每一个都是「设备说了少见的话」时才会走到的地方。
//  2. 一个按脚本回帧的从站（scriptConn + station）：所有帧都用真实 codec
//     组出来，可注入静默、NACK、错序号、坏应用头、只回链路确认等故障。
//     与真实设备的区别只在「谁决定回什么」。
//  3. 直接把从站源字节喂进 readLoop，覆盖坏帧、分片乱序、不发确认等接收
//     侧防御——这些路径的输入来自不可信网络，必须能被构造出来。

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dnp3codec "uic/internal/codec/dnp3"
	"uic/internal/driver"
	"uic/internal/model"
	sim "uic/internal/sim/dnp3"
)

// ---------------------------------------------------------------------------
// 脚本链路
// ---------------------------------------------------------------------------

// scriptConn 是 net.Conn 的脚本实现：读字节由测试/脚本从站推进来，写字节
// 落到 out 供脚本从站解析。读错误与写错误都可注入。
type scriptConn struct {
	mu       sync.Mutex
	in       chan []byte
	out      chan []byte
	rest     []byte
	readErr  error
	writeErr error
	deadline time.Time
	closes   int
	closed   bool
}

func newScriptConn() *scriptConn {
	return &scriptConn{in: make(chan []byte, 32), out: make(chan []byte, 128)}
}

func (s *scriptConn) Read(p []byte) (int, error) {
	for {
		s.mu.Lock()
		if len(s.rest) > 0 {
			n := copy(p, s.rest)
			s.rest = s.rest[n:]
			s.mu.Unlock()
			return n, nil
		}
		if s.readErr != nil {
			err := s.readErr
			s.mu.Unlock()
			return 0, err
		}
		in := s.in
		s.mu.Unlock()
		chunk, ok := <-in
		if !ok {
			return 0, io.EOF
		}
		s.mu.Lock()
		s.rest = append(s.rest[:0], chunk...)
		s.mu.Unlock()
	}
}

func (s *scriptConn) Write(p []byte) (int, error) {
	// closed 判定与向 out 发送必须在同一把锁内完成：否则 Close 可能在
	// 「读到 closed=false」与「真正发送」之间关掉 out，导致 send on closed
	// channel  panic。
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writeErr != nil {
		return 0, s.writeErr
	}
	if s.closed {
		return 0, net.ErrClosed
	}
	cp := append([]byte(nil), p...)
	select {
	case s.out <- cp:
	default:
	}
	return len(p), nil
}

func (s *scriptConn) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closes++
	if !s.closed {
		s.closed = true
		close(s.in)
		close(s.out)
	}
	return nil
}

func (s *scriptConn) LocalAddr() net.Addr                { return &net.TCPAddr{} }
func (s *scriptConn) RemoteAddr() net.Addr               { return &net.TCPAddr{} }
func (s *scriptConn) SetDeadline(t time.Time) error      { s.deadline = t; return nil }
func (s *scriptConn) SetReadDeadline(time.Time) error    { return nil }
func (s *scriptConn) SetWriteDeadline(t time.Time) error { s.deadline = t; return nil }

func (s *scriptConn) push(raw ...[]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	for _, b := range raw {
		select {
		case s.in <- append([]byte(nil), b...):
		default:
		}
	}
}

// ---------------------------------------------------------------------------
// 脚本从站
// ---------------------------------------------------------------------------

// station 是 net.Pipe 另一端那个「会按脚本做错」的 DNP3 从站。
type station struct {
	t  *testing.T
	sc *scriptConn

	mu           sync.Mutex
	ackFn        byte // 链路层请求的应答功能码（默认 ACK）
	silent       bool // 任何帧都不回答
	ignoreApp    bool // 用户数据只回链路 ACK，不回应用响应
	noAckUser    bool // 收到用户数据帧不回链路 ACK
	dropStatus   bool // 链路状态请求不回答
	iin          uint16
	enableIIN    uint16
	enableSilent bool
	objects      []byte
	echo         []byte // DirectOperate 的回显对象（nil 表示复用 objects）
	respFn       byte
	seqShift     uint8
	tseq         uint8

	frames           int
	class0           int
	operates         int
	enables          int
	resets           int
	linkTests        int
	acks             int
	confirms         int
	linkStatus       int
	linkStatusOutput int
	resetDelay       time.Duration // 复位 ACK 的延迟，用于握手预算用例

	// 「主站到底发了什么」的探针：错误分类再对、报文结构不对也白搭。
	appFns   []byte // 用户数据帧的链路功能码
	tseqs    []byte // 每条完整应用报文的 transport 序号（首片）
	appSeqs  []byte // 每条应用报文的序号（请求与确认）
	confSeqs []byte // AppConfirm 的序号
	lastOp   []byte // 最近一次 DirectOperate 的对象区

	lastApp     dnp3codec.AppMessage
	lastAppSeen bool
}

func newStation(t *testing.T) *station {
	t.Helper()
	st := &station{t: t, sc: newScriptConn(), ackFn: dnp3codec.FuncAck, respFn: dnp3codec.AppResponse}
	go st.serve()
	t.Cleanup(st.stop)
	return st
}

func (st *station) stop() { _ = st.sc.Close() }

func (st *station) dial(context.Context, string, time.Duration) (net.Conn, error) {
	return st.sc, nil
}

func (st *station) set(fn func(*station)) {
	st.mu.Lock()
	fn(st)
	st.mu.Unlock()
}

func (st *station) serve() {
	var re dnp3codec.Reassembler
	for raw := range st.sc.out {
		var dec dnp3codec.Decoder
		dec.Feed(raw)
		for {
			f, ok, err := dec.Next()
			if err != nil || !ok {
				break
			}
			st.handle(f, &re)
		}
	}
}

// sendSecondary 发一条二级帧（ACK/NACK/链路状态）：DIR=0、PRM=0。
func (st *station) sendSecondary(fn byte) {
	raw, err := dnp3codec.EncodeFrame(fn, defaultMasterAddr, 1, nil)
	if err != nil {
		return
	}
	st.sc.push(raw)
}

// sendPrimary 发一条主动帧（从站 → 主站）：PRM=1、DIR=0。
func (st *station) sendPrimary(fn byte, data []byte) {
	raw, err := dnp3codec.EncodeFrame(dnp3codec.ControlPrm|fn, defaultMasterAddr, 1, data)
	if err != nil {
		return
	}
	st.sc.push(raw)
}

func (st *station) handle(f dnp3codec.Frame, re *dnp3codec.Reassembler) {
	st.mu.Lock()
	st.frames++
	silent, ackFn, noAck := st.silent, st.ackFn, st.noAckUser
	st.mu.Unlock()
	if silent {
		return
	}
	if !f.Primary() {
		// 主站发来的二级帧：对用户数据的 ACK、对应用确认的 ACK。功能码
		// 与主功能码重叠（0 既是 Reset Link 又是 ACK），所以必须先按
		// PRM 分流，否则一条 ACK 会被当成第二次复位请求。
		st.mu.Lock()
		switch f.Function() {
		case dnp3codec.FuncAck:
			st.acks++
		case dnp3codec.FuncLinkStatus:
			st.linkStatusOutput++
		}
		st.mu.Unlock()
		return
	}
	switch f.Function() {
	case dnp3codec.FuncResetLink:
		st.mu.Lock()
		st.resets++
		delay := st.resetDelay
		st.mu.Unlock()
		if delay > 0 {
			time.Sleep(delay)
		}
		st.sendSecondary(ackFn)
	case dnp3codec.FuncTestLink:
		st.mu.Lock()
		st.linkTests++
		st.mu.Unlock()
		st.sendSecondary(ackFn)
	case dnp3codec.FuncRequestLinkStatus:
		st.mu.Lock()
		drop := st.dropStatus
		st.mu.Unlock()
		if !drop {
			st.mu.Lock()
			st.linkStatus++
			st.mu.Unlock()
			st.sendSecondary(dnp3codec.FuncLinkStatus)
		}
	case dnp3codec.FuncConfirmedUserData:
		st.mu.Lock()
		st.appFns = append(st.appFns, f.Function())
		st.mu.Unlock()
		if !noAck {
			st.sendSecondary(dnp3codec.FuncAck)
		}
		st.app(f.Data, re)
	case dnp3codec.FuncUnconfirmedData:
		st.mu.Lock()
		st.appFns = append(st.appFns, f.Function())
		st.mu.Unlock()
		st.app(f.Data, re)
	case dnp3codec.FuncLinkStatus:
		// 主站对我们链路状态请求的应答（正常应是二级帧，走到这里说明
		// 主站把 PRM 置位了——按主帧计一次，便于用例断言缺陷）。
		st.mu.Lock()
		st.linkStatusOutput++
		st.mu.Unlock()
	}
}

func (st *station) app(data []byte, re *dnp3codec.Reassembler) {
	if len(data) < 1 {
		return
	}
	h := data[0]
	app, done, err := re.Push(h&dnp3codec.TransportFIR != 0, h&dnp3codec.TransportFIN != 0,
		h&dnp3codec.TransportSeq, data[1:])
	if err != nil || !done {
		return
	}
	m, err := dnp3codec.DecodeApp(app)
	if err != nil {
		return
	}
	st.mu.Lock()
	st.tseqs = append(st.tseqs, h&dnp3codec.TransportSeq)
	st.appSeqs = append(st.appSeqs, m.Control.Seq)
	if m.Function == dnp3codec.AppConfirm {
		st.confSeqs = append(st.confSeqs, m.Control.Seq)
	}
	st.mu.Unlock()
	switch m.Function {
	case dnp3codec.AppRead:
		st.mu.Lock()
		st.class0++
		objects := append([]byte(nil), st.objects...)
		st.mu.Unlock()
		st.respond(m, objects)
	case dnp3codec.AppEnableUnsolicited:
		st.mu.Lock()
		st.enables++
		iin, silent := st.enableIIN, st.enableSilent
		st.mu.Unlock()
		if !silent {
			st.respondIIN(m, iin, nil)
		}
	case dnp3codec.AppDirectOperate:
		st.mu.Lock()
		st.operates++
		st.lastOp = append([]byte(nil), m.Objects...)
		objects := append([]byte(nil), st.objects...)
		if st.echo != nil {
			objects = append([]byte(nil), st.echo...)
		}
		st.mu.Unlock()
		st.respond(m, objects)
	case dnp3codec.AppConfirm:
		st.mu.Lock()
		st.confirms++
		st.mu.Unlock()
	default:
		st.mu.Lock()
		st.lastApp, st.lastAppSeen = m, true
		st.mu.Unlock()
	}
}

func (st *station) respond(m dnp3codec.AppMessage, objects []byte) {
	st.mu.Lock()
	iin := st.iin
	st.mu.Unlock()
	st.respondIIN(m, iin, objects)
}

func (st *station) respondIIN(m dnp3codec.AppMessage, iin uint16, objects []byte) {
	st.mu.Lock()
	ignore, fn, shift := st.ignoreApp, st.respFn, st.seqShift
	tseq := st.tseq
	st.mu.Unlock()
	if ignore {
		return
	}
	payload := dnp3codec.EncodeResponse(dnp3codec.AppControl{FIR: true, FIN: true,
		Seq: (m.Control.Seq + shift) & 0x0F}, fn, iin, objects)
	chunks := dnp3codec.EncodeTransport(payload, tseq)
	st.mu.Lock()
	st.tseq = (st.tseq + uint8(len(chunks))) & 0x3F
	st.mu.Unlock()
	for _, ch := range chunks {
		st.sendPrimary(dnp3codec.FuncConfirmedUserData, ch)
	}
}

// pushUnsolicited 主动上送一条非请求响应。con 置位表示要求应用层确认。
func (st *station) pushUnsolicited(iin uint16, objects []byte, con bool) {
	st.pushUnsolicitedSeq(0, iin, objects, con)
}

// pushUnsolicitedSeq 指定应用序号，用于验证「确认必须回同一个序号」。
func (st *station) pushUnsolicitedSeq(seq uint8, iin uint16, objects []byte, con bool) {
	payload := dnp3codec.EncodeResponse(dnp3codec.AppControl{FIR: true, FIN: true, Seq: seq, CON: con, UNS: true},
		dnp3codec.AppUnsolicited, iin, objects)
	st.mu.Lock()
	tseq := st.tseq
	chunks := dnp3codec.EncodeTransport(payload, tseq)
	st.tseq = (st.tseq + uint8(len(chunks))) & 0x3F
	st.mu.Unlock()
	for _, ch := range chunks {
		st.sendPrimary(dnp3codec.FuncUnconfirmedData, ch)
	}
}

// pushRaw 把任意字节塞给驱动：用于构造坏帧、空传输帧、乱序分片等。
func (st *station) pushRaw(raw ...[]byte) { st.sc.push(raw...) }

// ---------------------------------------------------------------------------
// 连接脚手架
// ---------------------------------------------------------------------------

func testPoint(id, area string, offset int, dt model.DataType) model.Point {
	return model.Point{
		ID: id, Enabled: true, DataType: dt,
		Address: model.Address{Kind: model.AddressRegister, Area: area, Offset: offset, Bit: -1},
	}
}

func testDevice() model.Device {
	return model.Device{
		ID: "rtu-more", ChannelID: "ch", UnitID: 1, Enabled: true,
		Interval: model.Duration(time.Second),
		Timeout:  model.Duration(120 * time.Millisecond),
		Labels:   map[string]string{"masterAddress": "1024"},
		Points: []model.Point{
			testPoint("bi0", AreaBinaryInput, 0, model.TypeBool),
			testPoint("ai0", AreaAnalogInput, 0, model.TypeFloat64),
			testPoint("bo0", AreaBinaryOutput, 0, model.TypeBool),
			testPoint("ao0", AreaAnalogOutput, 0, model.TypeFloat64),
		},
	}
}

func openTestConn(t *testing.T, st *station, dev model.Device) *conn {
	t.Helper()
	if dev.Labels == nil {
		dev.Labels = map[string]string{}
	}
	if _, ok := dev.Labels["masterAddress"]; !ok {
		dev.Labels["masterAddress"] = "1024"
	}
	if _, ok := dev.Labels["eventPoll"]; !ok {
		dev.Labels["eventPoll"] = "1h"
	}
	if _, ok := dev.Labels["integrityPoll"]; !ok {
		dev.Labels["integrityPoll"] = "1h"
	}
	d := NewWithDialer(st.dial)
	c, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "dnp3",
			Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:20000"},
			Timeout:   model.Duration(120 * time.Millisecond)},
		Device: dev,
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c.(*conn)
}

// bareConn 直接装配一个 conn（跳过建链），供 readLoop/handleFrame 层面的
// 用例使用。readLoop 仍从脚本链路上读，帧由 station 推进来。
func newConn(t *testing.T, st *station) *conn {
	t.Helper()
	plans, byKey, err := buildPlans(testDevice())
	if err != nil {
		t.Fatalf("buildPlans: %v", err)
	}
	return &conn{
		devID: "rtu-bare", dest: 1, src: defaultMasterAddr,
		timeout: 80 * time.Millisecond, eventPoll: time.Hour, integrityPoll: time.Hour,
		points: plans, byKey: byKey, dial: st.dial,
		values: map[string]cachedValue{}, observed: map[pointKey]Observed{},
		done: make(chan struct{}), linkAck: make(chan secondaryFrame, 1),
		link: st.sc,
	}
}

// bareConn 直接装配一个已挂上脚本链路的 conn，并从链路读。
func bareConn(t *testing.T, st *station) *conn {
	t.Helper()
	c := newConn(t, st)
	t.Cleanup(func() { _ = c.Close() })
	go c.readLoop(st.sc)
	return c
}

// syncBuf 是并发安全的日志缓冲：recover 在后台协程里写，测试主协程读。
type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func waitDropped(t *testing.T, c *conn, want uint64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if c.Dropped() >= want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("dropped = %d, want >= %d", c.Dropped(), want)
}

// staticObjects 组一段类 0 静态对象：组 1 变体 2（状态+品质）与组 30 变体 5。
func staticObjects() []byte {
	out := []byte{
		dnp3codec.GroupBinaryInput, 2, dnp3codec.QualStartStop8, 0, 0,
		dnp3codec.FlagOnline | dnp3codec.FlagState, // index 0，ONLINE，状态=ON
		dnp3codec.GroupAnalogInput, 1, dnp3codec.QualStartStop8, 0, 0,
		dnp3codec.FlagOnline, 0x01, 0, 0, 0, // index 0，int32 1
	}
	return out
}

// ---------------------------------------------------------------------------
// 元数据与配置
// ---------------------------------------------------------------------------

func TestMetaComplete(t *testing.T) {
	m := New().Meta()
	if m.ID != "dnp3" || m.Name != "DNP3 (IEEE 1815) master" ||
		m.Version != "0.1.0" || m.SDKVersion != driver.SDKVersion {
		t.Fatalf("meta = %+v", m)
	}
	if len(m.Roles) != 1 || m.Roles[0] != driver.RoleMaster {
		t.Fatalf("roles = %v", m.Roles)
	}
	if strings.Join(m.Transports, ",") != "tcp" {
		t.Fatalf("transports = %v", m.Transports)
	}
	if len(m.AddressKinds) != 1 || m.AddressKinds[0] != model.AddressRegister {
		t.Fatalf("addressKinds = %v", m.AddressKinds)
	}
	want := driver.Capabilities{
		Read: driver.CapSupported, Write: driver.CapSupported,
		Subscribe: driver.CapSupported, Browse: driver.CapUnsupported,
		Discovery: driver.CapUnsupported, MultiRead: driver.CapSupported,
		BitAccess: driver.CapUnsupported, StructTypes: driver.CapUnsupported,
	}
	if m.Capabilities != want {
		t.Fatalf("capabilities = %+v", m.Capabilities)
	}

	cfg := make(map[string]driver.ConfigField, len(m.ConfigFields))
	for _, f := range m.ConfigFields {
		cfg[f.Name] = f
	}
	addr := cfg["transport.address"]
	if !addr.Required || addr.Scope != "channel" || !strings.Contains(addr.Placeholder, ":20000") {
		t.Fatalf("transport.address = %+v", addr)
	}
	if got := cfg["device.unitId"]; got.Default != 1 || got.Type != "int" {
		t.Fatalf("device.unitId = %+v", got)
	}
	if got := cfg["labels.masterAddress"]; got.Default != defaultMasterAddr || got.Type != "int" {
		t.Fatalf("labels.masterAddress = %+v", got)
	}
	if got := cfg["labels.eventPoll"]; got.Default != "1s" || got.Type != "duration" {
		t.Fatalf("labels.eventPoll = %+v", got)
	}
	if got := cfg["labels.integrityPoll"]; got.Default != "5m" || got.Type != "duration" {
		t.Fatalf("labels.integrityPoll = %+v", got)
	}

	pt := make(map[string]driver.ConfigField, len(m.PointFields))
	for _, f := range m.PointFields {
		pt[f.Name] = f
	}
	if k := pt["address.kind"]; !k.Required || len(k.Enum) != 1 || k.Enum[0] != "register" {
		t.Fatalf("address.kind = %+v", k)
	}
	if a := pt["address.area"]; !a.Required || strings.Join(a.Enum, ",") != strings.Join(AreaNames(), ",") {
		t.Fatalf("address.area = %+v", a)
	}
	if o := pt["address.offset"]; !o.Required || o.Type != "int" {
		t.Fatalf("address.offset = %+v", o)
	}
	if dt := pt["dataType"]; !dt.Required || len(dt.Enum) != 9 {
		t.Fatalf("dataType = %+v", dt)
	}
	for _, want := range []string{"总召唤", "事件轮询", "非请求响应", "CROB", "IIN"} {
		if !strings.Contains(m.Description, want) {
			t.Fatalf("description %q lacks %q", m.Description, want)
		}
	}
}

func TestAreaNamesAndNormalize(t *testing.T) {
	names := AreaNames()
	if len(names) != 7 || names[0] != AreaBinaryInput || names[6] != AreaAnalogOutput {
		t.Fatalf("AreaNames = %v", names)
	}
	cases := map[string]string{
		"bi": "binary-input", "binaryinput": AreaBinaryInput, "dbi": AreaDoubleBitInput,
		"doublebitinput": AreaDoubleBitInput, "bo": AreaBinaryOutput, "binaryoutput": AreaBinaryOutput,
		"ctr": AreaCounter, "counters": AreaCounter, "fctr": AreaFrozenCounter,
		"frozen-counters": AreaFrozenCounter, "frozencounter": AreaFrozenCounter,
		"ai": AreaAnalogInput, "analoginput": AreaAnalogInput, "ao": AreaAnalogOutput,
		"analogoutput": AreaAnalogOutput, " BI ": AreaBinaryInput,
	}
	for in, want := range cases {
		got, ok := normalizeArea(in)
		if !ok || got != want {
			t.Fatalf("normalizeArea(%q) = %q, %v", in, got, ok)
		}
	}
	if _, ok := normalizeArea("coil"); ok {
		t.Fatal("unknown area accepted")
	}
}

func TestAreaOfGroup(t *testing.T) {
	cases := []struct {
		g    byte
		area string
	}{
		{dnp3codec.GroupBinaryInput, AreaBinaryInput},
		{dnp3codec.GroupBinaryEvent, AreaBinaryInput},
		{dnp3codec.GroupDoubleBitInput, AreaDoubleBitInput},
		{dnp3codec.GroupDoubleBitEvent, AreaDoubleBitInput},
		{dnp3codec.GroupBinaryOutput, AreaBinaryOutput},
		{dnp3codec.GroupBinaryOutputEvent, AreaBinaryOutput},
		{dnp3codec.GroupCounter, AreaCounter},
		{dnp3codec.GroupCounterEvent, AreaCounter},
		{dnp3codec.GroupFrozenCounter, AreaFrozenCounter},
		{dnp3codec.GroupFrozenCounterEvent, AreaFrozenCounter},
		{dnp3codec.GroupAnalogInput, AreaAnalogInput},
		{dnp3codec.GroupAnalogEvent, AreaAnalogInput},
		{dnp3codec.GroupAnalogOutput, AreaAnalogOutput},
	}
	for _, tc := range cases {
		if got, ok := areaOfGroup(tc.g); !ok || got != tc.area {
			t.Fatalf("areaOfGroup(%d) = %q, %v", tc.g, got, ok)
		}
	}
	if _, ok := areaOfGroup(dnp3codec.GroupTime); ok {
		t.Fatal("time group mapped to an area")
	}
}

func TestCheckDataType(t *testing.T) {
	for _, area := range []string{AreaBinaryInput, AreaDoubleBitInput, AreaBinaryOutput} {
		if err := checkDataType(area, model.TypeBool); err != nil {
			t.Fatalf("%s bool: %v", area, err)
		}
		if err := checkDataType(area, model.TypeUint16); err != nil {
			t.Fatalf("%s numeric: %v", area, err)
		}
		if err := checkDataType(area, model.TypeString); err == nil {
			t.Fatalf("%s accepted a string type", area)
		}
	}
	for _, area := range []string{AreaCounter, AreaFrozenCounter, AreaAnalogInput, AreaAnalogOutput} {
		if err := checkDataType(area, model.TypeFloat64); err != nil {
			t.Fatalf("%s numeric: %v", area, err)
		}
		if err := checkDataType(area, model.TypeBool); err == nil {
			t.Fatalf("%s accepted bool", area)
		}
	}
}

func TestCheckLinkAddrAndDurationLabel(t *testing.T) {
	for _, v := range []int{0, 65520, -1} {
		if err := checkLinkAddr("unitId", v); err == nil {
			t.Fatalf("%d accepted", v)
		}
	}
	for _, v := range []int{1, 65519} {
		if err := checkLinkAddr("unitId", v); err != nil {
			t.Fatalf("%d rejected: %v", v, err)
		}
	}
	if d, err := durationLabel(nil, "x", time.Second); err != nil || d != time.Second {
		t.Fatalf("default = %v, %v", d, err)
	}
	if _, err := durationLabel(map[string]string{"x": "soon"}, "x", time.Second); err == nil ||
		!strings.Contains(err.Error(), "labels.x") || !strings.Contains(err.Error(), "\"soon\"") ||
		strings.Contains(err.Error(), "must be positive") {
		// 解析不出来就是解析失败；报成「必须为正」会把人引向错误的排查方向。
		t.Fatalf("an unparseable duration error = %v", err)
	}
	if _, err := durationLabel(map[string]string{"x": "-1s"}, "x", time.Second); err == nil ||
		!strings.Contains(err.Error(), "must be positive") {
		t.Fatalf("negative duration error = %v", err)
	}
	// 0 也是非法周期：0 会让 time.NewTicker 直接 panic。
	if _, err := durationLabel(map[string]string{"x": "0s"}, "x", time.Second); err == nil ||
		!strings.Contains(err.Error(), "must be positive") {
		t.Fatalf("zero duration error = %v", err)
	}
	if d, err := durationLabel(map[string]string{"x": "2s"}, "x", time.Second); err != nil || d != 2*time.Second {
		t.Fatalf("parsed = %v, %v", d, err)
	}
	if d, err := durationLabel(map[string]string{"x": " 2s "}, "x", time.Second); err != nil || d != 2*time.Second {
		t.Fatalf("padded duration = %v, %v", d, err)
	}
}

func TestBuildPlansValidation(t *testing.T) {
	build := func(pts ...model.Point) (map[string]*pointPlan, map[pointKey][]*pointPlan, error) {
		return buildPlans(model.Device{ID: "d", Points: pts})
	}

	off := testPoint("off", AreaBinaryInput, 0, model.TypeBool)
	off.Enabled = false
	plans, _, err := build(off, testPoint("on", AreaAnalogInput, 0, model.TypeFloat64))
	if err != nil || len(plans) != 1 || plans["on"] == nil {
		t.Fatalf("disabled point plan = %+v, %v", plans, err)
	}

	bad := []struct {
		name string
		pt   model.Point
		want string
	}{
		{"non-register kind", func() model.Point {
			p := testPoint("x", AreaBinaryInput, 0, model.TypeBool)
			p.Address.Kind = model.AddressSymbol
			return p
		}(), "register addressing"},
		{"unknown area", testPoint("x", "coil", 0, model.TypeBool), "unknown area"},
		{"index overflow", testPoint("x", AreaBinaryInput, 0x1000000, model.TypeBool), "24-bit"},
		{"bool for counter", testPoint("x", AreaCounter, 0, model.TypeBool), "numeric type"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := build(tc.pt); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}

	// 文案要点名允许的取值；只报「unknown area」等于让现场去翻文档。
	if _, _, err := build(testPoint("x", "coil", 0, model.TypeBool)); err == nil ||
		!strings.Contains(err.Error(), "(want ") {
		t.Fatalf("unknown-area message = %v", err)
	}

	// 上限之内必须接受：16 位边界与 24 位边界都是合法索引。若把阈值收成
	// 0xFFFF，17 位索引会被误拒——现场点表直接少一半点。
	for _, off := range []int{0xFFFF, 0x10000, 0xFFFFFF} {
		plans, _, err := build(testPoint("big", AreaAnalogInput, off, model.TypeFloat64))
		if err != nil {
			t.Fatalf("offset %#x rejected: %v", off, err)
		}
		if got := plans["big"].key.index; got != uint32(off) {
			t.Fatalf("offset %#x: plan key index = %d", off, got)
		}
	}

	// 两个点共用同一个对象（例如同一路模拟量按 float32/float64 各取一份）
	// 必须都留在 byKey 里；否则只有最后一个点能收到值。
	a := testPoint("ai-a", AreaAnalogInput, 3, model.TypeFloat64)
	b := testPoint("ai-b", AreaAnalogInput, 3, model.TypeFloat32)
	plans, byKey, err := build(a, b)
	if err != nil || len(plans) != 2 {
		t.Fatalf("shared key plans = %+v, %v", plans, err)
	}
	if got := byKey[pointKey{area: AreaAnalogInput, index: 3}]; len(got) != 2 {
		t.Fatalf("shared key plans = %d, want 2", len(got))
	}
}

// ---------------------------------------------------------------------------
// 值转换与质量位
// ---------------------------------------------------------------------------

func TestConvertObjectMatrix(t *testing.T) {
	obj := func(group byte, v any) dnp3codec.Object {
		return dnp3codec.Object{Group: group, Variation: 2, Value: v, Flags: dnp3codec.FlagOnline, HasFlags: true}
	}
	cases := []struct {
		name string
		o    dnp3codec.Object
		dt   model.DataType
		ok   bool
		b    bool
		n    float64
	}{
		{"bool as bool", obj(dnp3codec.GroupBinaryInput, true), model.TypeBool, true, true, 0},
		{"bool false as numeric", obj(dnp3codec.GroupBinaryInput, false), model.TypeUint16, true, false, 0},
		{"bool true as numeric", obj(dnp3codec.GroupBinaryInput, true), model.TypeUint16, true, false, 1},
		{"bool as string", obj(dnp3codec.GroupBinaryInput, true), model.TypeString, false, false, 0},
		{"double bit off", obj(dnp3codec.GroupDoubleBitInput, uint64(1)), model.TypeBool, true, false, 0},
		{"double bit on", obj(dnp3codec.GroupDoubleBitInput, uint64(2)), model.TypeBool, true, true, 0},
		{"double bit intermediate", obj(dnp3codec.GroupDoubleBitInput, uint64(0)), model.TypeBool, true, false, 0},
		// 事件对象（组 4）与静态量（组 2）编码规则相同：漏掉事件组会让
		// 上送的「分」被当成「合」。
		{"double bit event off", obj(dnp3codec.GroupDoubleBitEvent, uint64(1)), model.TypeBool, true, false, 0},
		{"double bit event on", obj(dnp3codec.GroupDoubleBitEvent, uint64(2)), model.TypeBool, true, true, 0},
		{"uint64 as numeric", obj(dnp3codec.GroupCounter, uint64(7)), model.TypeUint32, true, false, 7},
		{"uint64 as bool", obj(dnp3codec.GroupCounter, uint64(2)), model.TypeBool, true, true, 0},
		{"uint64 as string", obj(dnp3codec.GroupCounter, uint64(2)), model.TypeString, false, false, 0},
		{"int64 as numeric", obj(dnp3codec.GroupAnalogInput, int64(-5)), model.TypeInt32, true, false, -5},
		{"int64 as string", obj(dnp3codec.GroupAnalogInput, int64(-5)), model.TypeString, false, false, 0},
		{"float64 as numeric", obj(dnp3codec.GroupAnalogInput, 1.5), model.TypeFloat32, true, false, 1.5},
		{"float64 as string", obj(dnp3codec.GroupAnalogInput, 1.5), model.TypeString, false, false, 0},
		{"crob as bool success", obj(dnp3codec.GroupCROB, dnp3codec.CROB{Status: 0}), model.TypeBool, true, true, 0},
		{"crob as bool failure", obj(dnp3codec.GroupCROB, dnp3codec.CROB{Status: 1}), model.TypeBool, true, false, 0},
		{"crob as numeric", obj(dnp3codec.GroupCROB, dnp3codec.CROB{Status: 4}), model.TypeUint16, true, false, 4},
		{"crob as string", obj(dnp3codec.GroupCROB, dnp3codec.CROB{Status: 0}), model.TypeString, false, false, 0},
		{"unknown value type", obj(dnp3codec.GroupAnalogInput, "x"), model.TypeFloat64, false, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, _, ok := convertObject(tc.o, tc.dt)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}
			if !ok {
				// 类型不兼容时返回的是「未转换」：值留空，质量位仍按对象
				// 自身的品质走，由调用方按 !ok 判坏——不要在这里覆盖成
				// bad，否则上游无法区分「设备说坏了」与「我们读不懂」。
				if v.Type != "" {
					t.Fatalf("unconverted value = %+v, want zero", v)
				}
				return
			}
			if tc.dt == model.TypeBool {
				if v.Bool != tc.b {
					t.Fatalf("bool = %v, want %v", v.Bool, tc.b)
				}
			} else if v.Num != tc.n {
				t.Fatalf("num = %v, want %v", v.Num, tc.n)
			}
		})
	}

	// parse 之后仍可能出现本函数不认识的 Value 类型（codec 增过组、旧
	// 驱动未跟上）。那时值不可用，质量必须是 bad，不能默认 good。
	if v, q, ok := convertObject(dnp3codec.Object{Group: dnp3codec.GroupAnalogInput, Value: "x"}, model.TypeFloat64); ok || q != model.QualityBad {
		t.Fatalf("unknown value type = %+v, %s, %v; want an unconverted bad value", v, q, ok)
	}
}

func TestQualityOf(t *testing.T) {
	cases := []struct {
		name string
		o    dnp3codec.Object
		want model.Quality
	}{
		{"without flags is good", dnp3codec.Object{Group: dnp3codec.GroupCounter}, model.QualityGood},
		{"online binary", dnp3codec.Object{Group: dnp3codec.GroupBinaryInput, Flags: dnp3codec.FlagOnline | dnp3codec.FlagState, HasFlags: true}, model.QualityGood},
		{"offline", dnp3codec.Object{Group: dnp3codec.GroupBinaryInput, Flags: dnp3codec.FlagState, HasFlags: true}, model.QualityBad},
		{"comm lost", dnp3codec.Object{Group: dnp3codec.GroupBinaryInput, Flags: dnp3codec.FlagOnline | dnp3codec.FlagCommLost, HasFlags: true}, model.QualityBad},
		{"restart", dnp3codec.Object{Group: dnp3codec.GroupAnalogInput, Flags: dnp3codec.FlagOnline | dnp3codec.FlagRestart, HasFlags: true}, model.QualityUncertain},
		{"remote forced", dnp3codec.Object{Group: dnp3codec.GroupAnalogInput, Flags: dnp3codec.FlagOnline | dnp3codec.FlagRemoteForced, HasFlags: true}, model.QualityUncertain},
		{"local forced", dnp3codec.Object{Group: dnp3codec.GroupAnalogInput, Flags: dnp3codec.FlagOnline | dnp3codec.FlagLocalForced, HasFlags: true}, model.QualityUncertain},
		{"chatter", dnp3codec.Object{Group: dnp3codec.GroupCounter, Flags: dnp3codec.FlagOnline | dnp3codec.FlagChatter, HasFlags: true}, model.QualityUncertain},
		{"ref error", dnp3codec.Object{Group: dnp3codec.GroupAnalogInput, Flags: dnp3codec.FlagOnline | dnp3codec.FlagRefErr, HasFlags: true}, model.QualityUncertain},
		// 双点量的 bit6/bit7 是状态，不是品质：ONLINE 之外的位必须被掩掉。
		{"double bit on is not ref error", dnp3codec.Object{Group: dnp3codec.GroupDoubleBitInput, Flags: dnp3codec.FlagOnline | 0xC0, HasFlags: true}, model.QualityGood},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := qualityOf(tc.o); got != tc.want {
				t.Fatalf("quality = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestWorseAndLookupHelpers(t *testing.T) {
	order := []model.Quality{model.QualityGood, model.QualityUncertain, model.QualityStale,
		model.QualityBad, model.QualityTimeout, model.QualityCommError}
	for i := 0; i < len(order); i++ {
		for j := 0; j < len(order); j++ {
			want := order[i]
			if j > i {
				want = order[j]
			}
			if got := worse(order[i], order[j]); got != want {
				t.Fatalf("worse(%s,%s) = %s, want %s", order[i], order[j], got, want)
			}
		}
	}
	if b, ok := boolOf(model.BoolValue(true)); !ok || !b {
		t.Fatalf("boolOf bool = %v, %v", b, ok)
	}
	if b, ok := boolOf(model.NumValue(model.TypeInt32, 2)); !ok || !b {
		t.Fatalf("boolOf numeric = %v, %v", b, ok)
	}
	if _, ok := boolOf(model.Value{Type: model.TypeString}); ok {
		t.Fatal("boolOf accepted a string")
	}
	if n, ok := numericOf(model.BoolValue(true)); !ok || n != 1 {
		t.Fatalf("numericOf bool = %v, %v", n, ok)
	}
	if n, ok := numericOf(model.NumValue(model.TypeFloat64, 2.5)); !ok || n != 2.5 {
		t.Fatalf("numericOf numeric = %v, %v", n, ok)
	}
	if _, ok := numericOf(model.Value{Type: model.TypeString}); ok {
		t.Fatal("numericOf accepted a string")
	}
}

func TestAnalogFitsWire(t *testing.T) {
	cases := []struct {
		variation byte
		n         float64
		want      bool
	}{
		{1, 0, true}, {1, 2147483647, true}, {1, -2147483648, true},
		{1, 2147483648, false}, {1, -2147483649, false}, {1, 1.5, false},
		{2, 32767, true}, {2, -32768, true}, {2, 32768, false}, {2, 1.5, false},
		{3, 1.5, true}, {3, math.MaxFloat32, true}, {3, math.Inf(1), false},
		{3, math.NaN(), false}, {3, float64(math.MaxFloat32) * 2, false},
		{4, math.MaxFloat64, true}, {4, math.Inf(-1), false}, {4, math.NaN(), false},
		{4, 1.5, true},
	}
	for _, tc := range cases {
		if got := analogFitsWire(tc.variation, tc.n); got != tc.want {
			t.Fatalf("analogFitsWire(%d, %v) = %v, want %v", tc.variation, tc.n, got, tc.want)
		}
	}
}

func TestIINError(t *testing.T) {
	if got := iinError(0); got != "" {
		t.Fatalf("empty IIN = %q", got)
	}
	cases := []struct {
		iin  uint16
		want string
	}{
		{dnp3codec.IINFuncNotSupport, "function not supported"},
		{dnp3codec.IINObjectUnknown, "object unknown"},
		{dnp3codec.IINParamError, "parameter error"},
		{dnp3codec.IINAlreadyExec, "already executing"},
	}
	for _, tc := range cases {
		if got := iinError(tc.iin); got != "outstation IIN: "+tc.want {
			t.Fatalf("iinError(%#x) = %q", tc.iin, got)
		}
	}
	all := dnp3codec.IINFuncNotSupport | dnp3codec.IINObjectUnknown |
		dnp3codec.IINParamError | dnp3codec.IINAlreadyExec
	if got := iinError(all); !strings.Contains(got, "function not supported, object unknown, parameter error, already executing") {
		t.Fatalf("combined IIN = %q", got)
	}
}

func TestCommandEchoError(t *testing.T) {
	// CROB 回显：组 12 变体 1，11 字节对象体（code/count/on/off/status），
	// 前面还有 1 字节索引前缀。用真实编码器组帧，只把末尾状态改掉。
	crob := func(status byte) []byte {
		raw, err := dnp3codec.CROBObjects(0, dnp3codec.CROBLatchOn, 1, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		raw[len(raw)-1] = status
		return raw
	}
	if got := commandEchoError("bo0", dnp3codec.GroupCROB, crob(0)); got != "" {
		t.Fatalf("successful CROB echo = %q", got)
	}
	if got := commandEchoError("bo0", dnp3codec.GroupCROB, crob(4)); !strings.Contains(got, "rejected CROB") {
		t.Fatalf("rejected CROB echo = %q", got)
	}
	// 组 41 变体 1：int32 值 + CommandStatus。
	analog := func(status byte, withStatus bool) []byte {
		raw, err := dnp3codec.AnalogOutputObjects(0, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if withStatus {
			raw[len(raw)-1] = status
		} else {
			raw = raw[:len(raw)-1]
		}
		return raw
	}
	if got := commandEchoError("ao0", dnp3codec.GroupAnalogOutputBlock, analog(0, true)); got != "" {
		t.Fatalf("successful analog echo = %q", got)
	}
	if got := commandEchoError("ao0", dnp3codec.GroupAnalogOutputBlock, analog(3, true)); !strings.Contains(got, "rejected analog output") {
		t.Fatalf("rejected analog echo = %q", got)
	}
	// 组 41 的四个变体都带 CommandStatus（codec 的 numericSpec 全部置
	// cmdStatus），所以「解析成功但没有状态字节」在字节层面构造不出来：
	// 少一个字节只会变成截断错误。这里钉住的是后者——把「布局不对」报成
	// 一次可读的畸形回显，而不是静默放过。
	if got := commandEchoError("ao0", dnp3codec.GroupAnalogOutputBlock, analog(0, false)); !strings.Contains(got, "malformed command echo") {
		t.Fatalf("analog echo without status = %q", got)
	}
	if got := commandEchoError("bo0", dnp3codec.GroupCROB, []byte{dnp3codec.GroupBinaryInput, 2, dnp3codec.QualStartStop8, 0, 0, 0x01}); !strings.Contains(got, "did not echo") {
		t.Fatalf("missing echo = %q", got)
	}
	if got := commandEchoError("bo0", dnp3codec.GroupCROB, []byte{1, 2, 3}); !strings.Contains(got, "malformed command echo") {
		t.Fatalf("malformed echo = %q", got)
	}
}

func TestDegradeSamples(t *testing.T) {
	in := []driver.RawSample{
		{PointID: "good", Value: model.BoolValue(true), Quality: model.QualityGood},
		{PointID: "already-bad", Quality: model.QualityBad,
			Err: driver.E(driver.ErrProtocol, "read", "d", "specific", true, nil)},
	}
	out := degradeSamples(in, "d", "link down", driver.ErrDisconnected)
	if len(out) != 2 || out[0].Quality != model.QualityStale || out[0].Err == nil {
		t.Fatalf("good sample not degraded: %+v", out[0])
	}
	if out[1].Quality != model.QualityBad || !strings.Contains(out[1].Err.Error(), "specific") {
		t.Fatalf("specific error was overwritten: %+v", out[1])
	}
	if driver.KindOf(out[0].Err) != driver.ErrDisconnected {
		t.Fatalf("degraded kind = %s", driver.KindOf(out[0].Err))
	}
}

// ---------------------------------------------------------------------------
// 建链矩阵
// ---------------------------------------------------------------------------

func openCfg(dev model.Device, addr string) driver.OpenConfig {
	return driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "dnp3",
			Transport: model.Transport{Kind: "tcp", Address: addr},
			Timeout:   model.Duration(120 * time.Millisecond)},
		Device: dev,
	}
}

func wantErrKind(t *testing.T, err error, kind driver.ErrorKind) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected a %s error, got nil", kind)
	}
	if got := driver.KindOf(err); got != kind {
		t.Fatalf("kind = %s, want %s (%v)", got, kind, err)
	}
}

func TestOpenDefaultsAndHandshake(t *testing.T) {
	st := newStation(t)
	st.set(func(s *station) { s.objects = staticObjects() })
	dev := testDevice()
	dev.UnitID = 0 // 缺省链路地址
	dev.Labels = map[string]string{}

	c0, err := NewWithDialer(st.dial).Open(context.Background(), openCfg(dev, "127.0.0.1:20000"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c0.Close() })
	c := c0.(*conn)
	if c.dest != 1 || c.src != defaultMasterAddr {
		t.Fatalf("link addresses = %d/%d, want 1/%d", c.dest, c.src, defaultMasterAddr)
	}
	if c.eventPoll != defaultEventPoll || c.integrityPoll != defaultIntegrityPol {
		t.Fatalf("polls = %v/%v", c.eventPoll, c.integrityPoll)
	}
	if want := dev.TimeoutOrDefault(); c.timeout != want {
		t.Fatalf("timeout = %v, want %v", c.timeout, want)
	}
	st.mu.Lock()
	resets, class0, enables := st.resets, st.class0, st.enables
	st.mu.Unlock()
	if resets != 1 || class0 != 1 || enables != 1 {
		t.Fatalf("reset/class0/enable = %d/%d/%d", resets, class0, enables)
	}
	// 类 0 快照必须已经落表：Open 同步做总召唤，不是「连上就算」。
	if got := c.values["bi0"]; !got.value.Bool || got.quality != model.QualityGood {
		t.Fatalf("bi0 after open = %+v", got)
	}
}

func TestOpenDefaultPort(t *testing.T) {
	var dialed string
	d := NewWithDialer(func(_ context.Context, addr string, _ time.Duration) (net.Conn, error) {
		dialed = addr
		return nil, errors.New("refused")
	})
	_, err := d.Open(context.Background(), openCfg(testDevice(), "10.0.0.7"))
	wantErrKind(t, err, driver.ErrDisconnected)
	if dialed != "10.0.0.7:20000" {
		t.Fatalf("dialed %q, want the default port appended", dialed)
	}
}

func TestOpenDialFailure(t *testing.T) {
	d := NewWithDialer(func(context.Context, string, time.Duration) (net.Conn, error) {
		return nil, errors.New("connection refused")
	})
	_, err := d.Open(context.Background(), openCfg(testDevice(), "127.0.0.1:20000"))
	wantErrKind(t, err, driver.ErrDisconnected)
	if !driver.IsRetryable(err) {
		t.Fatal("a refused dial must be retryable")
	}
	// 不能只靠底层 net 错误里的「dial tcp ...」凑出这个关键词：本层要
	// 明确写出目的地址，否则日志里只剩一行无上下文的消耗。
	var oe *driver.OpError
	if !errors.As(err, &oe) || oe.Msg != "dial 127.0.0.1:20000" {
		t.Fatalf("err message = %v (the address must be in this layer's message)", err)
	}
}

func TestOpenRejectsBadConfigMore(t *testing.T) {
	cases := []struct {
		name string
		dev  func(*model.Device)
		addr string
		want string
	}{
		{"missing address", func(*model.Device) {}, "  ", "required"},
		{"master address not an integer", func(d *model.Device) {
			d.Labels["masterAddress"] = "master"
		}, "127.0.0.1:20000", "not an integer"},
		{"negative event poll", func(d *model.Device) {
			d.Labels["eventPoll"] = "-1s"
		}, "127.0.0.1:20000", "must be positive"},
		{"zero event poll", func(d *model.Device) {
			d.Labels["eventPoll"] = "0s"
		}, "127.0.0.1:20000", "must be positive"},
		{"bad integrity poll", func(d *model.Device) {
			d.Labels["integrityPoll"] = "sometimes"
		}, "127.0.0.1:20000", "labels.integrityPoll"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dev := testDevice()
			dev.Labels = map[string]string{}
			tc.dev(&dev)
			_, err := NewWithDialer(func(context.Context, string, time.Duration) (net.Conn, error) {
				return nil, errors.New("should not dial")
			}).Open(context.Background(), openCfg(dev, tc.addr))
			wantErrKind(t, err, driver.ErrUnsupported)
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestOpenLinkResetAckVariants(t *testing.T) {
	cases := []struct {
		name  string
		ackFn byte
		kind  driver.ErrorKind
		want  string
	}{
		{"nack", dnp3codec.FuncNack, driver.ErrProtocol, "NACK"},
		{"not supported", dnp3codec.FuncNotSupported, driver.ErrUnsupported, "not-supported"},
		{"unexpected function", 7, driver.ErrProtocol, "unexpected secondary frame function"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := newStation(t)
			st.set(func(s *station) { s.ackFn = tc.ackFn })
			_, err := NewWithDialer(st.dial).Open(context.Background(), openCfg(testDevice(), "127.0.0.1:20000"))
			wantErrKind(t, err, tc.kind)
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			// 复位失败会关闭半成品链路（connect 关一次，Open 的失败路径
			// 再关一次）；关键是链路确实关了，且重复 Close 不报错。
			if got := st.sc.closes; got < 1 || !st.sc.closed {
				t.Fatalf("link closes = %d, closed = %v", got, st.sc.closed)
			}
		})
	}
}

func TestOpenResetWriteFailure(t *testing.T) {
	st := newStation(t)
	st.sc.writeErr = errors.New("broken pipe")
	_, err := NewWithDialer(st.dial).Open(context.Background(), openCfg(testDevice(), "127.0.0.1:20000"))
	wantErrKind(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "write frame") {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenClass0RequestTimeout(t *testing.T) {
	st := newStation(t)
	st.set(func(s *station) { s.ignoreApp = true })
	_, err := NewWithDialer(st.dial).Open(context.Background(), openCfg(testDevice(), "127.0.0.1:20000"))
	wantErrKind(t, err, driver.ErrTimeout)
}

// 激活非请求响应失败不该让连接失败：真正的订阅能力还有事件轮询兜底。
// 但必须留下一条 Warn，否则「声明支持订阅、实际只轮询」在日志里看不出来。
func TestOpenEnableUnsolicitedWarnings(t *testing.T) {
	cases := []struct {
		name  string
		set   func(*station)
		want  string
		class int
	}{
		{"request failed", func(s *station) { s.enableSilent = true }, "dnp3_enable_unsolicited_failed", 1},
		{"outstation rejected", func(s *station) { s.enableIIN = dnp3codec.IINFuncNotSupport },
			"dnp3_enable_unsolicited_rejected", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := newStation(t)
			st.set(tc.set)
			var buf strings.Builder
			log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			dev := testDevice()
			dev.Labels["eventPoll"] = "1h"
			dev.Labels["integrityPoll"] = "1h"
			c, err := NewWithDialer(st.dial).Open(context.Background(), driver.OpenConfig{
				Channel: model.Channel{ID: "ch", Protocol: "dnp3",
					Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:20000"},
					Timeout:   model.Duration(120 * time.Millisecond)},
				Device: dev, Log: log,
			})
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			defer c.Close()
			if !strings.Contains(buf.String(), tc.want) {
				t.Fatalf("log = %q, want %q", buf.String(), tc.want)
			}
			if got := c.(*conn); got.closed {
				t.Fatal("a failed Enable Unsolicited must not close the connection")
			}
		})
	}
}

func TestSetLinkClosesPrevious(t *testing.T) {
	st := newStation(t)
	c := bareConn(t, st)
	next := newScriptConn()
	c.setLink(next)
	if got := st.sc.closes; got != 1 {
		t.Fatalf("old link closes = %d, want 1", got)
	}
	if err := next.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 接收侧：handleFrame / handleApp
// ---------------------------------------------------------------------------

func TestReadLoopSecondaryFrames(t *testing.T) {
	st := newStation(t)
	c := bareConn(t, st)
	st.sendSecondary(dnp3codec.FuncNack)
	select {
	case ack := <-c.linkAck:
		if ack.fn != dnp3codec.FuncNack {
			t.Fatalf("ack fn = %d", ack.fn)
		}
	case <-time.After(time.Second):
		t.Fatal("secondary frame was not delivered to linkAck")
	}
}

func TestReadLoopAppliesAndAcksConfirmedData(t *testing.T) {
	st := newStation(t)
	c := bareConn(t, st)
	payload := dnp3codec.EncodeResponse(dnp3codec.AppControl{FIR: true, FIN: true},
		dnp3codec.AppResponse, 0, staticObjects())
	for _, ch := range dnp3codec.EncodeTransport(payload, 0) {
		st.sendPrimary(dnp3codec.FuncConfirmedUserData, ch)
	}
	deadline := time.Now().Add(time.Second)
	for {
		c.mu.Lock()
		v, ok := c.values["bi0"]
		c.mu.Unlock()
		if ok && v.value.Bool {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("confirmed user data was not applied")
		}
		time.Sleep(2 * time.Millisecond)
	}
	// 从站用确认方式上送时必须回链路 ACK，否则它会停在原地重发。
	deadline = time.Now().Add(time.Second)
	for {
		st.mu.Lock()
		n := st.acks
		st.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("driver did not ACK a confirmed user data frame")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestReadLoopLinkStatusReply(t *testing.T) {
	st := newStation(t)
	_ = bareConn(t, st)
	st.pushRaw(mustFrame(t, dnp3codec.ControlPrm|dnp3codec.FuncRequestLinkStatus, nil))
	deadline := time.Now().Add(time.Second)
	for {
		st.mu.Lock()
		n := st.linkStatusOutput
		st.mu.Unlock()
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("driver did not answer a link-status request")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func mustFrame(t *testing.T, ctrl byte, data []byte) []byte {
	t.Helper()
	raw, err := dnp3codec.EncodeFrame(ctrl, 1, defaultMasterAddr, data)
	if err != nil {
		t.Fatalf("encode frame: %v", err)
	}
	return raw
}

// 坏帧不致命：丢掉、计数，继续读。TCP 是字节流，一个错误之后下一帧
// 仍可能完整。
func TestReadLoopBadFramesAreCounted(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
	}{
		{"empty transport frame", mustFrame(t, dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData, nil)},
		{"truncated application header", mustFrame(t, dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData,
			[]byte{dnp3codec.TransportFIR | dnp3codec.TransportFIN})},
		{"transport sequence gap", func() []byte {
			first := mustFrame(t, dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData,
				[]byte{dnp3codec.TransportFIR | 5, 1, 2})
			second := mustFrame(t, dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData,
				[]byte{7, 3})
			return append(first, second...)
		}()},
		{"crc error", func() []byte {
			raw := mustFrame(t, dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData,
				[]byte{dnp3codec.TransportFIR | dnp3codec.TransportFIN, 0x01, 0x02})
			raw[len(raw)-1] ^= 0xFF
			return raw
		}()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := newStation(t)
			c := bareConn(t, st)
			st.pushRaw(tc.raw)
			waitDropped(t, c, 1)
		})
	}
}

// 未知的链路功能码不是错误：从站可能实现我们不关心的功能（如冷重启），
// 沉默即可，不能把整条链路判坏。
func TestReadLoopUnknownPrimaryFunctionIgnored(t *testing.T) {
	st := newStation(t)
	c := bareConn(t, st)
	st.pushRaw(mustFrame(t, dnp3codec.ControlPrm|dnp3codec.FuncResetUserProcess, nil))
	time.Sleep(30 * time.Millisecond)
	if got := c.Dropped(); got != 0 {
		t.Fatalf("dropped = %d, want 0", got)
	}
}

func TestReadLoopUnconfirmedAndUnsolicited(t *testing.T) {
	st := newStation(t)
	c := bareConn(t, st)
	// 非请求响应（UNS）：只落表，不回应用层确认（CON=0）。
	st.pushUnsolicited(0, staticObjects(), false)
	deadline := time.Now().Add(time.Second)
	for {
		c.mu.Lock()
		v, ok := c.values["bi0"]
		c.mu.Unlock()
		if ok && v.value.Bool {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("unsolicited objects were not applied")
		}
		time.Sleep(2 * time.Millisecond)
	}
	st.mu.Lock()
	confirms := st.confirms
	st.mu.Unlock()
	if confirms != 0 {
		t.Fatalf("confirms = %d, want 0 when CON is clear", confirms)
	}
}

// 主站发出的每条应用请求都必须是「确认用户数据」帧，并带单调递增的
// transport / 应用序号。
//
// 这三件事只在报文层面可见：从站对未确认帧也会应答，自环回照样绿；序号
// 重复则会让真实从站的重组器把第二条报文当成第一条的重发丢掉。
func TestAppSequencesAndConfirmedFrames(t *testing.T) {
	st := newStation(t)
	st.set(func(s *station) { s.objects = staticObjects() })
	c := openTestConn(t, st, testDevice())
	for i := 0; i < 10; i++ {
		if err := c.poll([]byte{1, 2, 3}); err != nil {
			t.Fatalf("poll %d: %v", i, err)
		}
	}
	st.mu.Lock()
	fns := append([]byte(nil), st.appFns...)
	seqs := append([]byte(nil), st.appSeqs...)
	tseqs := append([]byte(nil), st.tseqs...)
	st.mu.Unlock()
	for i, fn := range fns {
		if fn != dnp3codec.FuncConfirmedUserData {
			t.Fatalf("frame %d uses link function %#x, want ConfirmedUserData", i, fn)
		}
	}
	// Open 自己先发类 0 读与 Enable Unsolicited，随后是 10 条轮询。
	if len(seqs) != 12 {
		t.Fatalf("application messages = %d, want 12", len(seqs))
	}
	for i, seq := range seqs {
		if want := uint8(i + 1); seq != want {
			t.Fatalf("message %d seq = %d, want %d", i, seq, want)
		}
	}
	if len(tseqs) != len(seqs) {
		t.Fatalf("transport seqs = %d, application messages = %d", len(tseqs), len(seqs))
	}
	for i, seq := range tseqs {
		if want := uint8(i) & 0x3F; seq != want {
			t.Fatalf("message %d transport seq = %d, want %d", i, seq, want)
		}
	}
}

// 带 CON 的事件响应必须回应用层确认，否则从站会一直重发同一批事件。
func TestReadLoopConfirmsWhenConSet(t *testing.T) {
	st := newStation(t)
	_ = bareConn(t, st)
	// 用非零序号：回确认时若丢了 Seq，确认会被从站当成另一条报文。
	st.pushUnsolicitedSeq(3, 0, staticObjects(), true)
	deadline := time.Now().Add(time.Second)
	for {
		st.mu.Lock()
		seqs := append([]byte(nil), st.confSeqs...)
		st.mu.Unlock()
		if len(seqs) > 0 {
			if seqs[0] != 3 {
				t.Fatalf("confirm seq = %d, want the response seq 3", seqs[0])
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("driver did not confirm a CON-bearing response")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// 从站发来的应用请求（如写时间）本实现不支持：必须回「功能不支持」，
// 沉默会让对端重试到超时。
func TestReadLoopRejectsOutstationRequest(t *testing.T) {
	st := newStation(t)
	_ = bareConn(t, st)
	req := dnp3codec.EncodeRequest(dnp3codec.AppControl{FIR: true, FIN: true, Seq: 3},
		dnp3codec.AppWrite, []byte{1, 2, 3})
	for _, ch := range dnp3codec.EncodeTransport(req, 0) {
		st.sendPrimary(dnp3codec.FuncUnconfirmedData, ch)
	}
	deadline := time.Now().Add(time.Second)
	for {
		st.mu.Lock()
		m, seen := st.lastApp, st.lastAppSeen
		st.mu.Unlock()
		if seen {
			if m.Function != dnp3codec.AppResponse {
				t.Fatalf("reply function = %#x, want AppResponse", m.Function)
			}
			if m.IIN&dnp3codec.IINFuncNotSupport == 0 {
				t.Fatalf("reply IIN = %#x, want function-not-supported", m.IIN)
			}
			if m.Control.Seq != 3 {
				t.Fatalf("reply seq = %d, want 3", m.Control.Seq)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("driver did not answer an unsupported outstation request")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// 回「功能不支持」时写链路失败，错误必须冒出来并被计为坏帧。
func TestReadLoopReplyWriteFailure(t *testing.T) {
	st := newStation(t)
	c := bareConn(t, st)
	st.sc.writeErr = errors.New("send failed")
	req := dnp3codec.EncodeRequest(dnp3codec.AppControl{FIR: true, FIN: true},
		dnp3codec.AppWrite, nil)
	for _, ch := range dnp3codec.EncodeTransport(req, 0) {
		st.sendPrimary(dnp3codec.FuncUnconfirmedData, ch)
	}
	waitDropped(t, c, 1)
}

// 给从站上送的数据回链路 ACK 失败：handleFrame 的写失败不能吞掉。
func TestReadLoopAckWriteFailure(t *testing.T) {
	st := newStation(t)
	c := bareConn(t, st)
	st.sc.writeErr = errors.New("send failed")
	payload := dnp3codec.EncodeResponse(dnp3codec.AppControl{FIR: true, FIN: true},
		dnp3codec.AppResponse, 0, staticObjects())
	for _, ch := range dnp3codec.EncodeTransport(payload, 0) {
		st.sendPrimary(dnp3codec.FuncConfirmedUserData, ch)
	}
	waitDropped(t, c, 1)
}

// 主动上送带 CON、但应用层确认发不出去：错误同样要收敛成坏帧计数。
func TestReadLoopConfirmWriteFailure(t *testing.T) {
	st := newStation(t)
	c := bareConn(t, st)
	st.sc.writeErr = errors.New("send failed")
	st.pushUnsolicited(0, staticObjects(), true)
	waitDropped(t, c, 1)
}

func TestReadLoopAppResponseWithoutPending(t *testing.T) {
	st := newStation(t)
	c := bareConn(t, st)
	payload := dnp3codec.EncodeResponse(dnp3codec.AppControl{FIR: true, FIN: true, Seq: 2},
		dnp3codec.AppResponse, 0, nil)
	for _, ch := range dnp3codec.EncodeTransport(payload, 0) {
		st.sendPrimary(dnp3codec.FuncUnconfirmedData, ch)
	}
	// 没有等待方：值照落表（applyObjects 在 deliver 之前），但不能阻塞。
	time.Sleep(30 * time.Millisecond)
	if got := c.Dropped(); got != 0 {
		t.Fatalf("dropped = %d, want 0", got)
	}
}

// ---------------------------------------------------------------------------
// 应用事务
// ---------------------------------------------------------------------------

func TestRequestFailureBranches(t *testing.T) {
	objects, err := dnp3codec.ClassObjects(0)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("timeout", func(t *testing.T) {
		st := newStation(t)
		st.set(func(s *station) { s.ignoreApp = true })
		c := bareConn(t, st)
		c.timeout = 40 * time.Millisecond
		_, err := c.request(context.Background(), dnp3codec.AppRead, objects)
		wantErrKind(t, err, driver.ErrTimeout)
		if !strings.Contains(err.Error(), "no application response") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("context done", func(t *testing.T) {
		st := newStation(t)
		st.set(func(s *station) { s.ignoreApp = true })
		c := bareConn(t, st)
		c.timeout = 2 * time.Second
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()
		_, err := c.request(ctx, dnp3codec.AppRead, objects)
		wantErrKind(t, err, driver.ErrTimeout)
		if !strings.Contains(err.Error(), "context done") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("closed while waiting", func(t *testing.T) {
		st := newStation(t)
		st.set(func(s *station) { s.ignoreApp = true })
		c := bareConn(t, st)
		c.timeout = 2 * time.Second
		done := make(chan error, 1)
		go func() {
			_, err := c.request(context.Background(), dnp3codec.AppRead, objects)
			done <- err
		}()
		time.Sleep(20 * time.Millisecond)
		_ = c.Close()
		err := <-done
		wantErrKind(t, err, driver.ErrDisconnected)
		if !strings.Contains(err.Error(), "connection closed") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("context done", func(t *testing.T) {
		c := bareConn(t, newStation(t))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := c.request(ctx, dnp3codec.AppRead, objects)
		wantErrKind(t, err, driver.ErrTimeout)
		if !strings.Contains(err.Error(), "context done") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("link down", func(t *testing.T) {
		c := bareConn(t, newStation(t))
		c.mu.Lock()
		c.linkErr = errors.New("peer reset")
		c.mu.Unlock()
		_, err := c.request(context.Background(), dnp3codec.AppRead, objects)
		wantErrKind(t, err, driver.ErrDisconnected)
		if !strings.Contains(err.Error(), "link is down") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("wrong response sequence", func(t *testing.T) {
		st := newStation(t)
		st.set(func(s *station) { s.seqShift = 1 })
		c := bareConn(t, st)
		c.timeout = 40 * time.Millisecond
		_, err := c.request(context.Background(), dnp3codec.AppRead, objects)
		wantErrKind(t, err, driver.ErrTimeout)
	})

	t.Run("send failure", func(t *testing.T) {
		c := bareConn(t, newStation(t))
		c.link.(*scriptConn).writeErr = errors.New("broken pipe")
		_, err := c.request(context.Background(), dnp3codec.AppRead, objects)
		wantErrKind(t, err, driver.ErrDisconnected)
		if !strings.Contains(err.Error(), "write frame") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("no link", func(t *testing.T) {
		c := bareConn(t, newStation(t))
		c.link = nil
		_, err := c.request(context.Background(), dnp3codec.AppRead, objects)
		wantErrKind(t, err, driver.ErrDisconnected)
		if !strings.Contains(err.Error(), "link is closed") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestWaitAckMatrix(t *testing.T) {
	cases := []struct {
		name string
		fn   byte
		kind driver.ErrorKind
		want string
	}{
		{"ack", dnp3codec.FuncAck, "", ""},
		{"link status", dnp3codec.FuncLinkStatus, "", ""},
		{"nack", dnp3codec.FuncNack, driver.ErrProtocol, "NACK"},
		{"not supported", dnp3codec.FuncNotSupported, driver.ErrUnsupported, "not-supported"},
		{"unexpected", 7, driver.ErrProtocol, "unexpected secondary frame function"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := bareConn(t, newStation(t))
			c.linkAck <- secondaryFrame{fn: tc.fn}
			err := c.waitAck(context.Background(), "test-link")
			if tc.kind == "" {
				if err != nil {
					t.Fatalf("waitAck: %v", err)
				}
				return
			}
			wantErrKind(t, err, tc.kind)
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if tc.kind == driver.ErrUnsupported && driver.IsRetryable(err) {
				t.Fatal("not-supported must not be retryable")
			}
		})
	}

	t.Run("context done", func(t *testing.T) {
		c := bareConn(t, newStation(t))
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()
		err := c.waitAck(ctx, "reset-link")
		wantErrKind(t, err, driver.ErrTimeout)
		if !strings.Contains(err.Error(), "context done") {
			t.Fatalf("err = %v", err)
		}
	})

	// 复位/探活前必须把上一条请求留下的二级帧排空。否则一条早到的 ACK
	// 会被当成本次请求的应答，失败被推迟到应用层超时。
	t.Run("stale ack is drained", func(t *testing.T) {
		c := bareConn(t, newStation(t))
		c.linkAck <- secondaryFrame{fn: dnp3codec.FuncAck}
		st := newStation(t)
		c.setLink(st.sc)
		st.set(func(s *station) { s.silent = true })
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()
		err := c.linkReset(ctx)
		if err == nil {
			t.Fatal("a stale ACK was accepted as the answer to a new reset")
		}
		wantErrKind(t, err, driver.ErrTimeout)
	})

	t.Run("connection closed", func(t *testing.T) {
		c := bareConn(t, newStation(t))
		_ = c.Close()
		err := c.waitAck(context.Background(), "reset-link")
		wantErrKind(t, err, driver.ErrDisconnected)
	})

	t.Run("no ack within 3s", func(t *testing.T) {
		c := bareConn(t, newStation(t))
		start := time.Now()
		err := c.waitAck(context.Background(), "reset-link")
		wantErrKind(t, err, driver.ErrTimeout)
		if d := time.Since(start); d < 2*time.Second {
			t.Fatalf("returned after %s, want the 3s link budget", d)
		}
		if !strings.Contains(err.Error(), "within 3s") {
			t.Fatalf("err = %v", err)
		}
	})
}

// 链路原语的错误必须点名是哪一条操作失败：现场只看得到一条 NACK，
// 「复位被拒」与「探活被拒」的处理动作不同。
func TestLinkPrimitivesNameTheOperation(t *testing.T) {
	for _, name := range []string{"reset", "test"} {
		t.Run(name, func(t *testing.T) {
			st := newStation(t)
			st.set(func(s *station) { s.ackFn = dnp3codec.FuncNack })
			c := bareConn(t, st)
			var err error
			want := "reset-link"
			if name == "reset" {
				err = c.linkReset(context.Background())
			} else {
				want = "test-link"
				err = c.linkTest(context.Background())
			}
			wantErrKind(t, err, driver.ErrProtocol)
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want %q", err, want)
			}
			if !strings.Contains(err.Error(), "refused the link-layer request") {
				t.Fatalf("err = %v (a NACK must say it refused the request)", err)
			}
		})
	}
}

func TestLinkPrimitivesWriteFailure(t *testing.T) {
	for _, name := range []string{"reset", "test"} {
		t.Run(name, func(t *testing.T) {
			st := newStation(t)
			c := bareConn(t, st)
			st.sc.writeErr = errors.New("broken pipe")
			var err error
			if name == "reset" {
				err = c.linkReset(context.Background())
			} else {
				err = c.linkTest(context.Background())
			}
			wantErrKind(t, err, driver.ErrDisconnected)
		})
	}
}

func TestWriteLinkGuards(t *testing.T) {
	st := newStation(t)
	c := bareConn(t, st)
	c.link = nil
	wantErrKind(t, c.writeLink(dnp3codec.FuncAck, nil), driver.ErrDisconnected)

	c.link = st.sc
	big := make([]byte, dnp3codec.MaxUserData+1)
	err := c.writeLink(dnp3codec.FuncUnconfirmedData, big)
	wantErrKind(t, err, driver.ErrInternal)
	if !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("err = %v", err)
	}

	st.sc.writeErr = errors.New("broken pipe")
	wantErrKind(t, c.writeLink(dnp3codec.FuncAck, nil), driver.ErrDisconnected)

	st.sc.writeErr = nil
	if err := c.writeLink(dnp3codec.FuncAck, nil); err != nil {
		t.Fatalf("write: %v", err)
	}
	if st.sc.deadline.IsZero() {
		t.Fatal("writeLink must set a write deadline")
	}
}

func TestProbeBranches(t *testing.T) {
	st := newStation(t)
	c := openTestConn(t, st, testDevice())
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	st.mu.Lock()
	n := st.linkTests
	st.mu.Unlock()
	if n != 1 {
		t.Fatalf("link tests = %d, want 1", n)
	}
	_ = c.Close()
	wantErrKind(t, c.Probe(context.Background()), driver.ErrDisconnected)
	if driver.IsRetryable(c.Probe(context.Background())) {
		t.Fatal("probe on a closed connection must not be retryable")
	}
}

func TestPollAndIntegrityPollErrors(t *testing.T) {
	st := newStation(t)
	c := bareConn(t, st)
	// 未知类别不是合法请求：ClassObjects 必须先拒绝。
	if err := c.poll([]byte{9}); err == nil {
		t.Fatal("poll with an invalid class succeeded")
	}
	// 有效类别但从站不回：错误从 request 冒出来。
	st.set(func(s *station) { s.ignoreApp = true })
	c.timeout = 30 * time.Millisecond
	wantErrKind(t, c.poll([]byte{1}), driver.ErrTimeout)
	c.integrityPollNow() // 失败不重试、不 panic
}

// ---------------------------------------------------------------------------
// 写路径
// ---------------------------------------------------------------------------

func TestWriteValidationBranches(t *testing.T) {
	c := bareConn(t, newStation(t))
	base := driver.WriteRequest{PointID: "x", DataType: model.TypeBool,
		Address: model.Address{Kind: model.AddressRegister, Area: AreaBinaryOutput, Offset: 0, Bit: -1},
		Value:   model.BoolValue(true)}
	cases := []struct {
		name string
		req  driver.WriteRequest
		kind driver.ErrorKind
		want string
	}{
		{"non-register", func() driver.WriteRequest {
			r := base
			r.Address.Kind = model.AddressSymbol
			return r
		}(), driver.ErrAddress, "register addressing"},
		{"unknown area", func() driver.WriteRequest {
			r := base
			r.Address.Area = "coil"
			return r
		}(), driver.ErrAddress, "unknown area"},
		{"read-only area", func() driver.WriteRequest {
			r := base
			r.Address.Area = AreaCounter
			r.Value = model.NumValue(model.TypeUint32, 1)
			return r
		}(), driver.ErrUnsupported, "writable areas are"},
		{"binary with string", func() driver.WriteRequest {
			r := base
			r.Value = model.Value{Type: model.TypeString}
			return r
		}(), driver.ErrUnsupported, "binary output needs"},
		{"analog with string", func() driver.WriteRequest {
			r := base
			r.Address.Area = AreaAnalogOutput
			r.Value = model.Value{Type: model.TypeString}
			return r
		}(), driver.ErrUnsupported, "analog output needs"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := c.writeOne(context.Background(), tc.req)
			wantErrKind(t, err, tc.kind)
			if res.OK || res.Quality != model.QualityBad {
				t.Fatalf("result = %+v", res)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if driver.IsRetryable(err) {
				t.Fatal("a configuration error must not be retryable")
			}
		})
	}
}

func TestWriteCROBOutcomes(t *testing.T) {
	crobEcho := func(status byte) []byte {
		raw, err := dnp3codec.CROBObjects(0, dnp3codec.CROBLatchOn, 1, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		raw[len(raw)-1] = status
		return raw
	}
	req := func() driver.WriteRequest {
		return driver.WriteRequest{PointID: "bo0", DataType: model.TypeBool,
			Address: model.Address{Kind: model.AddressRegister, Area: AreaBinaryOutput, Offset: 0, Bit: -1},
			Value:   model.BoolValue(true)}
	}

	t.Run("success seeds cache", func(t *testing.T) {
		st := newStation(t)
		st.set(func(s *station) { s.objects = crobEcho(0) })
		c := openTestConn(t, st, testDevice())
		res, err := c.Write(context.Background(), []driver.WriteRequest{req()})
		if err != nil || !res[0].OK || res[0].Quality != model.QualityGood {
			t.Fatalf("write = %+v, %v", res, err)
		}
		c.mu.Lock()
		v, ok := c.values["bo0"]
		c.mu.Unlock()
		if !ok || !v.value.Bool || v.quality != model.QualityGood {
			t.Fatalf("cache = %+v", v)
		}
	})

	t.Run("iin error", func(t *testing.T) {
		st := newStation(t)
		st.set(func(s *station) { s.iin = dnp3codec.IINParamError; s.objects = crobEcho(0) })
		c := openTestConn(t, st, testDevice())
		res, err := c.Write(context.Background(), []driver.WriteRequest{req()})
		wantErrKind(t, err, driver.ErrProtocol)
		if !strings.Contains(err.Error(), "parameter error") || res[0].OK {
			t.Fatalf("write = %+v, %v", res, err)
		}
	})

	t.Run("rejected CROB", func(t *testing.T) {
		st := newStation(t)
		st.set(func(s *station) { s.objects = crobEcho(4) })
		c := openTestConn(t, st, testDevice())
		_, err := c.Write(context.Background(), []driver.WriteRequest{req()})
		wantErrKind(t, err, driver.ErrProtocol)
		if !strings.Contains(err.Error(), "rejected CROB at index 0") ||
			!strings.Contains(err.Error(), "0x04") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("echo missing", func(t *testing.T) {
		st := newStation(t)
		st.set(func(s *station) { s.objects = staticObjects() })
		c := openTestConn(t, st, testDevice())
		_, err := c.Write(context.Background(), []driver.WriteRequest{req()})
		wantErrKind(t, err, driver.ErrProtocol)
		if !strings.Contains(err.Error(), "did not echo") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestWriteAnalogOutcomes(t *testing.T) {
	req := func(dt model.DataType, v float64) driver.WriteRequest {
		return driver.WriteRequest{PointID: "ao0", DataType: dt,
			Address: model.Address{Kind: model.AddressRegister, Area: AreaAnalogOutput, Offset: 0, Bit: -1},
			Value:   model.NumValue(dt, v)}
	}
	echo := func(variation byte, value float64, status byte) []byte {
		raw, err := dnp3codec.AnalogOutputObjects(0, variation, value)
		if err != nil {
			t.Fatal(err)
		}
		raw[len(raw)-1] = status
		return raw
	}

	t.Run("variation by data type", func(t *testing.T) {
		cases := []struct {
			dt model.DataType
			v  float64
			vr byte
		}{
			{model.TypeInt16, 12, 2},
			{model.TypeInt32, 12, 1},
			{model.TypeUint16, 12, 1},
			{model.TypeUint32, 12, 1},
			{model.TypeInt64, 12, 1},
			{model.TypeUint64, 12, 1},
			{model.TypeFloat32, 1.5, 3},
			{model.TypeFloat64, 1.5, 4},
			{model.TypeBool, 1, 1},
		}
		for _, tc := range cases {
			st := newStation(t)
			st.set(func(s *station) { s.objects = echo(tc.vr, tc.v, 0) })
			c := openTestConn(t, st, testDevice())
			res, err := c.Write(context.Background(), []driver.WriteRequest{req(tc.dt, tc.v)})
			if err != nil || !res[0].OK || res[0].Quality != model.QualityGood {
				t.Fatalf("%s write = %+v, %v", tc.dt, res, err)
			}
			// 线格式必须与点位类型匹配：组 41 的变体决定从站怎么解释这
			// 4/8 个字节，发错一个变体等于把设定点写成另一个数。
			st.mu.Lock()
			sent := append([]byte(nil), st.lastOp...)
			st.mu.Unlock()
			objs, perr := dnp3codec.ParseObjects(sent)
			if perr != nil || len(objs) != 1 || objs[0].Variation != tc.vr {
				t.Fatalf("%s wire objects = %+v, %v (want variation %d)", tc.dt, objs, perr, tc.vr)
			}
			// 写成功必须落表：下一次 Read 不能还返回旧值。bool 点位的
			// 值语义由 model 层决定，这里只钉非 bool 的数值。
			c.mu.Lock()
			cv, ok := c.values["ao0"]
			c.mu.Unlock()
			if !ok || cv.quality != model.QualityGood {
				t.Fatalf("%s cache = %+v (ok=%v)", tc.dt, cv, ok)
			}
			if tc.dt != model.TypeBool && cv.value.Num != tc.v {
				t.Fatalf("%s cache value = %+v, want %v", tc.dt, cv.value, tc.v)
			}
		}
	})

	t.Run("rejected analog", func(t *testing.T) {
		st := newStation(t)
		st.set(func(s *station) { s.objects = echo(4, 1.5, 3) })
		c := openTestConn(t, st, testDevice())
		_, err := c.Write(context.Background(), []driver.WriteRequest{req(model.TypeFloat64, 1.5)})
		wantErrKind(t, err, driver.ErrProtocol)
		if !strings.Contains(err.Error(), "rejected analog output at index 0") ||
			!strings.Contains(err.Error(), "0x03") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("analog echo without status", func(t *testing.T) {
		raw, err := dnp3codec.AnalogOutputObjects(0, 4, 1.5)
		if err != nil {
			t.Fatal(err)
		}
		raw = raw[:len(raw)-1] // 去掉 CommandStatus：回显不完整
		st := newStation(t)
		st.set(func(s *station) { s.objects = raw })
		c := openTestConn(t, st, testDevice())
		_, err = c.Write(context.Background(), []driver.WriteRequest{req(model.TypeFloat64, 1.5)})
		if err == nil {
			t.Fatal("an echo without command status was accepted")
		}
	})
}

// 请求阶段失败必须保留真实错误类别：超时是可重试的「设备慢」，断连是
// 必须重建链路的另一类问题。两者洗成同一类会让调度器原地重试一条死链路。
func TestWriteRequestFailureKinds(t *testing.T) {
	req := driver.WriteRequest{PointID: "bo0", DataType: model.TypeBool,
		Address: model.Address{Kind: model.AddressRegister, Area: AreaBinaryOutput, Offset: 0, Bit: -1},
		Value:   model.BoolValue(true)}

	t.Run("timeout", func(t *testing.T) {
		st := newStation(t)
		c := openTestConn(t, st, testDevice())
		st.set(func(s *station) { s.ignoreApp = true })
		res, err := c.Write(context.Background(), []driver.WriteRequest{req})
		wantErrKind(t, err, driver.ErrTimeout)
		if res[0].Quality != model.QualityTimeout {
			t.Fatalf("quality = %s, want timeout", res[0].Quality)
		}
		if res[0].Err == nil {
			t.Fatal("the per-request result must carry the error")
		}
	})

	t.Run("disconnected", func(t *testing.T) {
		st := newStation(t)
		c := openTestConn(t, st, testDevice())
		_ = c.Close()
		res, err := c.Write(context.Background(), []driver.WriteRequest{req})
		wantErrKind(t, err, driver.ErrDisconnected)
		if res[0].Quality != model.QualityCommError {
			t.Fatalf("quality = %s, want comm error", res[0].Quality)
		}
		if res[0].Err == nil {
			t.Fatal("the per-request result must carry the error")
		}
	})
}

// 一批写请求里，第一个错误被记住，但每条结果独立保留——上层需要知道
// 哪些点写下去了、哪些没写。
func TestWriteKeepsPerRequestResults(t *testing.T) {
	st := newStation(t)
	st.set(func(s *station) {
		raw, err := dnp3codec.CROBObjects(0, dnp3codec.CROBLatchOn, 1, 0, 0)
		if err == nil {
			s.objects = raw
		}
	})
	c := openTestConn(t, st, testDevice())
	good := driver.WriteRequest{PointID: "bo0", DataType: model.TypeBool,
		Address: model.Address{Kind: model.AddressRegister, Area: AreaBinaryOutput, Offset: 0, Bit: -1},
		Value:   model.BoolValue(true)}
	bad := driver.WriteRequest{PointID: "ctr0", DataType: model.TypeUint32,
		Address: model.Address{Kind: model.AddressRegister, Area: AreaCounter, Offset: 0, Bit: -1},
		Value:   model.NumValue(model.TypeUint32, 1)}
	res, err := c.Write(context.Background(), []driver.WriteRequest{good, bad})
	if err == nil {
		t.Fatal("expected the read-only write to fail")
	}
	if len(res) != 2 || !res[0].OK || res[1].OK {
		t.Fatalf("results = %+v", res)
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("first error kind = %s", driver.KindOf(err))
	}
}

// ---------------------------------------------------------------------------
// 读与诊断
// ---------------------------------------------------------------------------

func TestReadContextAndLookup(t *testing.T) {
	c := bareConn(t, newStation(t))
	c.points["bi0"] = &pointPlan{id: "bi0", key: pointKey{area: AreaBinaryInput, index: 0}, dataType: model.TypeBool}
	c.points["bad"] = &pointPlan{id: "bad", key: pointKey{area: AreaAnalogInput, index: 5}, dataType: model.TypeFloat64}
	c.points["unseen"] = &pointPlan{id: "unseen", key: pointKey{area: AreaCounter, index: 7}, dataType: model.TypeUint32}
	c.mu.Lock()
	c.values["bi0"] = cachedValue{value: model.BoolValue(true), quality: model.QualityGood}
	c.values["bad"] = cachedValue{value: model.NumValue(model.TypeFloat64, 1), quality: model.QualityBad}
	c.mu.Unlock()
	span := []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "bi0"}, {ID: "missing"}, {ID: "unseen"}, {ID: "bad"},
	}}}
	out, err := c.Read(context.Background(), span)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range out {
		byID[s.PointID] = s
	}
	if byID["bi0"].Quality != model.QualityGood || byID["bi0"].Err != nil {
		t.Fatalf("bi0 = %+v", byID["bi0"])
	}
	if byID["missing"].Quality != model.QualityAddressError || driver.KindOf(byID["missing"].Err) != driver.ErrAddress ||
		!strings.Contains(byID["missing"].Err.Error(), "not configured") {
		t.Fatalf("missing = %+v", byID["missing"])
	}
	// 未收到过数据的点位必须点名到 area[index]，否则现场无法定位是哪一路。
	if byID["unseen"].Quality != model.QualityBad ||
		!strings.Contains(byID["unseen"].Err.Error(), "counter[7]") ||
		!strings.Contains(byID["unseen"].Err.Error(), "class 0 set") {
		t.Fatalf("unseen = %+v", byID["unseen"])
	}
	if byID["bad"].Quality != model.QualityBad ||
		!strings.Contains(byID["bad"].Err.Error(), "analog-input[5]") ||
		!strings.Contains(byID["bad"].Err.Error(), "invalid quality") {
		t.Fatalf("bad = %+v", byID["bad"])
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Read(ctx, span); err == nil || driver.KindOf(err) != driver.ErrTimeout ||
		!strings.Contains(err.Error(), "context done") {
		t.Fatalf("read with a canceled context = %v", err)
	}
}

func TestReadDegradesOnLinkError(t *testing.T) {
	c := bareConn(t, newStation(t))
	c.points["bi0"] = &pointPlan{id: "bi0", key: pointKey{area: AreaBinaryInput, index: 0}, dataType: model.TypeBool}
	c.mu.Lock()
	c.values["bi0"] = cachedValue{value: model.BoolValue(true), quality: model.QualityGood}
	c.linkErr = errors.New("peer reset")
	c.mu.Unlock()
	out, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{ID: "bi0"}}}})
	wantErrKind(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "link is down") {
		t.Fatalf("err = %v", err)
	}
	if len(out) != 1 || out[0].Quality != model.QualityStale || out[0].Err == nil {
		t.Fatalf("sample = %+v", out[0])
	}
	// 降级样本仍是「可重试的链路问题」，上层才会重建连接；同时必须说明
	// 原因与「值只是断线前快照」。
	if !driver.IsRetryable(out[0].Err) || !strings.Contains(out[0].Err.Error(), "link is down") {
		t.Fatalf("degraded err = %v", out[0].Err)
	}
}

func TestApplyObjectsBranches(t *testing.T) {
	t.Run("unsupported group is skipped without counting a bad frame", func(t *testing.T) {
		c := bareConn(t, newStation(t))
		raw := []byte{99, 1, dnp3codec.QualStartStop8, 0, 0}
		c.applyObjects(raw, 0)
		if got := c.Dropped(); got != 0 {
			t.Fatalf("dropped = %d", got)
		}
		if got := len(c.Observed()); got != 0 {
			t.Fatalf("observed = %d", got)
		}
	})

	t.Run("malformed objects count as a bad frame", func(t *testing.T) {
		c := bareConn(t, newStation(t))
		c.applyObjects([]byte{1, 2}, 0)
		if got := c.Dropped(); got != 1 {
			t.Fatalf("dropped = %d, want 1", got)
		}
	})

	t.Run("observed table cap", func(t *testing.T) {
		c := bareConn(t, newStation(t))
		c.mu.Lock()
		for i := 0; i < maxObserved; i++ {
			c.observed[pointKey{area: AreaBinaryInput, index: uint32(i)}] = Observed{}
		}
		c.mu.Unlock()
		// 新 key：丢弃并计数。用 32 位范围限定词把索引放到表外（5000）。
		idx := uint32(maxObserved + 1)
		raw := []byte{dnp3codec.GroupAnalogInput, 1, dnp3codec.QualStartStop32,
			byte(idx), byte(idx >> 8), byte(idx >> 16), byte(idx >> 24),
			byte(idx), byte(idx >> 8), byte(idx >> 16), byte(idx >> 24),
			dnp3codec.FlagOnline, 0x01, 0, 0, 0}
		c.applyObjects(raw, 0)
		if got := c.Dropped(); got != 1 {
			t.Fatalf("dropped = %d, want 1", got)
		}
		// 已存在的 key：照常刷新，不计数。
		c.applyObjects([]byte{dnp3codec.GroupBinaryInput, 2, dnp3codec.QualStartStop8, 0, 0, 0x81}, 0)
		if got := c.Dropped(); got != 1 {
			t.Fatalf("dropped after refreshing a known key = %d", got)
		}
	})

	t.Run("IIN restart triggers an immediate integrity poll once", func(t *testing.T) {
		st := newStation(t)
		st.set(func(s *station) { s.ignoreApp = true })
		c := bareConn(t, st)
		logBuf := &syncBuf{}
		c.log = slog.New(slog.NewTextHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		c.applyObjects(staticObjects(), dnp3codec.IINDeviceRestart)
		if got := c.IIN(); got != dnp3codec.IINDeviceRestart {
			t.Fatalf("IIN = %#x", got)
		}
		deadline := time.Now().Add(time.Second)
		for {
			st.mu.Lock()
			n := st.class0
			st.mu.Unlock()
			if n >= 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("restart bit did not trigger an integrity poll")
			}
			time.Sleep(2 * time.Millisecond)
		}
		if !strings.Contains(logBuf.String(), "dnp3_iin_integrity_poll") {
			t.Fatalf("log = %q", logBuf.String())
		}
		// 位保持期间不得连环重召。
		c.applyObjects(staticObjects(), dnp3codec.IINDeviceRestart)
		time.Sleep(50 * time.Millisecond)
		st.mu.Lock()
		n := st.class0
		st.mu.Unlock()
		if n != 1 {
			t.Fatalf("class-0 polls = %d, want 1 (guard failed)", n)
		}
	})
}

func TestObservedSortAndCounters(t *testing.T) {
	c := bareConn(t, newStation(t))
	c.mu.Lock()
	c.observed[pointKey{area: AreaAnalogInput, index: 2}] = Observed{Area: AreaAnalogInput, Index: 2}
	c.observed[pointKey{area: AreaAnalogInput, index: 1}] = Observed{Area: AreaAnalogInput, Index: 1}
	c.observed[pointKey{area: AreaBinaryInput, index: 9}] = Observed{Area: AreaBinaryInput, Index: 9}
	c.observed[pointKey{area: AreaBinaryInput, index: 3}] = Observed{Area: AreaBinaryInput, Index: 3}
	c.dropped = 5
	c.lastIIN = 0x1234
	c.mu.Unlock()
	got := c.Observed()
	if len(got) != 4 || got[0].Area != AreaAnalogInput || got[0].Index != 1 ||
		got[1].Index != 2 || got[2].Area != AreaBinaryInput || got[2].Index != 3 || got[3].Index != 9 {
		t.Fatalf("observed = %+v", got)
	}
	if c.Dropped() != 5 || c.IIN() != 0x1234 {
		t.Fatalf("counters = %d/%#x", c.Dropped(), c.IIN())
	}
}

func TestCheckLinkStates(t *testing.T) {
	st := newStation(t)
	c := bareConn(t, st)
	if err := c.checkLink(); err != nil {
		t.Fatalf("healthy link: %v", err)
	}
	c.mu.Lock()
	c.linkErr = errors.New("peer reset")
	c.mu.Unlock()
	err := c.checkLink()
	wantErrKind(t, err, driver.ErrDisconnected)
	if !driver.IsRetryable(err) {
		t.Fatal("a link error must be retryable")
	}
	c.mu.Lock()
	c.closed = true
	c.linkErr = nil
	c.mu.Unlock()
	err = c.checkLink()
	wantErrKind(t, err, driver.ErrDisconnected)
	if driver.IsRetryable(err) {
		t.Fatal("a closed connection must not be retryable")
	}
	_ = c.Close()
	st.mu.Lock()
	closed := st.sc.closed
	st.mu.Unlock()
	if !closed {
		t.Fatal("Close did not close the underlying link")
	}
}

// recover 在退避后重连；连上即返回，进程关闭则退出。用一个第一次失败、
// 第二次成功的脚本从站确认退避循环没有把第一次失败当终局。
func TestRecoverRetriesUntilSuccess(t *testing.T) {
	st := newStation(t)
	st2 := newStation(t) // 重连成功拿到的是**另一条**链路，与真实拨号一致
	var mu sync.Mutex
	attempts := 0
	d := NewWithDialer(func(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
		mu.Lock()
		attempts++
		n := attempts
		mu.Unlock()
		switch n {
		case 2:
			return nil, errors.New("refused")
		case 1:
			return st.dial(ctx, addr, timeout)
		}
		return st2.dial(ctx, addr, timeout)
	})
	dev := testDevice()
	dev.Labels["eventPoll"] = "1h"
	dev.Labels["integrityPoll"] = "1h"
	c0, err := d.Open(context.Background(), openCfg(dev, "127.0.0.1:20000"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c0.Close()
	c := c0.(*conn)
	c.recover()
	if err := c.checkLink(); err != nil {
		t.Fatalf("after recover: %v", err)
	}
	mu.Lock()
	n := attempts
	mu.Unlock()
	if n != 3 {
		t.Fatalf("dial attempts = %d, want 3 (Open + one failed reconnect + success)", n)
	}

	// 已关闭时 recover 直接退出，不再拨号。
	_ = c.Close()
	mu.Lock()
	before := attempts
	mu.Unlock()
	c.recover()
	mu.Lock()
	after := attempts
	mu.Unlock()
	if after != before {
		t.Fatalf("recover after close dialed %d times", after-before)
	}
}

// ---------------------------------------------------------------------------
// 补充：真实拨号、应用层确认、轮询失败重连
// ---------------------------------------------------------------------------

// New() 的真实 TCP 拨号路径（含 TCP_NODELAY）走一遍内置从站：注入式
// dialer 绕过了这一段，但现场用的就是它。
func TestRealDialerAgainstSim(t *testing.T) {
	srv, err := sim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	srv.SetAutoChange(false)
	t.Cleanup(func() { _ = srv.Close() })

	dev := testDevice()
	dev.Labels["eventPoll"] = "1h"
	dev.Labels["integrityPoll"] = "1h"
	ch := model.Channel{ID: "ch", Protocol: "dnp3",
		Transport: model.Transport{Kind: "tcp", Address: srv.Addr()},
		Timeout:   model.Duration(500 * time.Millisecond)}
	c, err := New().Open(context.Background(), driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		t.Fatalf("open over a real socket: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
}

// 默认拨号器的失败路径也要走一遍：连接被拒要归为可重试的断链，而不是
// 一个没有类别、只能靠字符串猜的错误。
func TestRealDialerRefused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // 端口随即不可连

	dev := testDevice()
	_, err = New().Open(context.Background(), openCfg(dev, addr))
	wantErrKind(t, err, driver.ErrDisconnected)
	if !driver.IsRetryable(err) {
		t.Fatal("a refused dial must be retryable")
	}
	if !strings.Contains(err.Error(), "dial "+addr) {
		t.Fatalf("err = %v", err)
	}
}

// 完整性周期（不只是事件周期）轮询失败同样要触发重连。
func TestPollLoopIntegrityFailureRecovers(t *testing.T) {
	st := newStation(t)
	c := bareConn(t, st)
	c.eventPoll = time.Hour
	c.integrityPoll = 5 * time.Millisecond
	c.timeout = 10 * time.Millisecond
	st.set(func(s *station) { s.ignoreApp = true })
	var dials atomic.Int32
	c.dial = func(context.Context, string, time.Duration) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("refused")
	}
	c.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	go c.pollLoop()
	deadline := time.Now().Add(3 * time.Second)
	for dials.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("integrity poll failure never started a reconnect")
		}
		time.Sleep(5 * time.Millisecond)
	}
	_ = c.Close()
}

// 从站发来的应用层确认（AppConfirm）不是请求：静默收下，不回任何报文，
// 也不计入坏帧。
func TestReadLoopIgnoresAppConfirm(t *testing.T) {
	st := newStation(t)
	_ = bareConn(t, st)
	confirm := dnp3codec.EncodeRequest(dnp3codec.AppControl{FIR: true, FIN: true, Seq: 5},
		dnp3codec.AppConfirm, nil)
	for _, ch := range dnp3codec.EncodeTransport(confirm, 0) {
		st.sendPrimary(dnp3codec.FuncUnconfirmedData, ch)
	}
	time.Sleep(60 * time.Millisecond)
	// 收到任何正式帧（而不是坏帧）：
	if got := st.sc.closes; got != 0 {
		t.Fatalf("link closed: %d", got)
	}
}

// deliver 在等待方队列满时丢弃新响应，而不是阻塞接收循环。堵塞读循环
// 会让一条响应把后面的所有事件都卡住。
func TestDeliverDropsWhenChannelFull(t *testing.T) {
	c := bareConn(t, newStation(t))
	full := make(chan dnp3codec.AppMessage, 1)
	full <- dnp3codec.AppMessage{}
	c.rmu.Lock()
	c.pending, c.pendingSeq = full, 7
	c.rmu.Unlock()
	c.deliver(dnp3codec.AppMessage{Control: dnp3codec.AppControl{Seq: 7}})
	if len(full) != 1 {
		t.Fatalf("queue length = %d, want the new response dropped", len(full))
	}
}

// 点位配置的类型与对象值不兼容时，该点位跳过，但诊断表仍记录对象。
func TestApplyObjectsSkipsUnconvertiblePoint(t *testing.T) {
	c := bareConn(t, newStation(t))
	key := pointKey{area: AreaCounter, index: 0}
	c.points["ctr0"] = &pointPlan{id: "ctr0", key: key, dataType: model.TypeString}
	c.byKey[key] = []*pointPlan{c.points["ctr0"]}
	raw := []byte{dnp3codec.GroupCounter, 1, dnp3codec.QualStartStop8, 0, 0,
		dnp3codec.FlagOnline, 0x07, 0, 0, 0}
	c.applyObjects(raw, 0)
	if _, ok := c.values["ctr0"]; ok {
		t.Fatal("an unconvertible object reached the point cache")
	}
	if got := c.Observed(); len(got) != 1 || got[0].Index != 0 {
		t.Fatalf("observed = %+v", got)
	}
}

// pollLoop 的轮询失败会触发 recover；恢复日志要能看出「这次失败、下次
// 成功」。不写日志的话，现场只能看到数据停更，看不出重连发生过。
func TestPollLoopRecoversAndLogs(t *testing.T) {
	st := newStation(t)
	st2 := newStation(t)
	c := bareConn(t, st)
	first := true // recover 是单协程，不需要锁
	c.dial = func(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
		if first {
			first = false
			return nil, errors.New("refused")
		}
		return st2.dial(ctx, addr, timeout)
	}
	c.eventPoll = 5 * time.Millisecond
	c.integrityPoll = time.Hour // 只让事件轮询触发恢复，完整性失败另有用例
	c.timeout = 10 * time.Millisecond
	st.set(func(s *station) { s.ignoreApp = true })
	buf := &syncBuf{}
	c.log = slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	go c.pollLoop()
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(buf.String(), "dnp3_reconnected") {
		if time.Now().After(deadline) {
			t.Fatalf("recover never succeeded: %q", buf.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	_ = c.Close()
	out := buf.String()
	if !strings.Contains(out, "dnp3_reconnect_failed") {
		t.Fatalf("missing failure log: %q", out)
	}
	if !strings.Contains(out, "dnp3_reconnected") {
		t.Fatalf("missing success log: %q", out)
	}
}

// 模拟量输出与 CROB 一样，请求阶段的失败必须保留真实类别。
func TestWriteAnalogRequestFailureKinds(t *testing.T) {
	req := driver.WriteRequest{PointID: "ao0", DataType: model.TypeFloat64,
		Address: model.Address{Kind: model.AddressRegister, Area: AreaAnalogOutput, Offset: 0, Bit: -1},
		Value:   model.NumValue(model.TypeFloat64, 1.5)}

	t.Run("timeout", func(t *testing.T) {
		st := newStation(t)
		c := openTestConn(t, st, testDevice())
		st.set(func(s *station) { s.ignoreApp = true })
		res, err := c.Write(context.Background(), []driver.WriteRequest{req})
		wantErrKind(t, err, driver.ErrTimeout)
		if res[0].Quality != model.QualityTimeout {
			t.Fatalf("quality = %s", res[0].Quality)
		}
	})

	t.Run("disconnected", func(t *testing.T) {
		st := newStation(t)
		c := openTestConn(t, st, testDevice())
		_ = c.Close()
		res, err := c.Write(context.Background(), []driver.WriteRequest{req})
		wantErrKind(t, err, driver.ErrDisconnected)
		if res[0].Quality != model.QualityCommError {
			t.Fatalf("quality = %s", res[0].Quality)
		}
	})

	t.Run("iin error", func(t *testing.T) {
		st := newStation(t)
		st.set(func(s *station) { s.iin = dnp3codec.IINObjectUnknown })
		c := openTestConn(t, st, testDevice())
		_, err := c.Write(context.Background(), []driver.WriteRequest{req})
		wantErrKind(t, err, driver.ErrProtocol)
		if !strings.Contains(err.Error(), "object unknown") {
			t.Fatalf("err = %v", err)
		}
	})
}

// 点表错误属于配置问题（不可重试），必须在拨号之前就失败：先连上再从站
// 收不到数据，排查会绕一大圈。
func TestOpenPlanErrorKind(t *testing.T) {
	dev := testDevice()
	p := dev.Points[0]
	p.Address.Kind = model.AddressSymbol
	dev.Points[0] = p
	dialed := false
	d := NewWithDialer(func(context.Context, string, time.Duration) (net.Conn, error) {
		dialed = true
		return nil, errors.New("should not dial")
	})
	_, err := d.Open(context.Background(), openCfg(dev, "127.0.0.1:20000"))
	wantErrKind(t, err, driver.ErrAddress)
	if driver.IsRetryable(err) {
		t.Fatal("a point-table error must not be retryable")
	}
	if !strings.Contains(err.Error(), "register addressing") || dialed {
		t.Fatalf("err = %v, dialed = %v", err, dialed)
	}
}

// masterAddress 允许前后空白（配置界面/环境变量里很常见）。
func TestOpenTrimsMasterAddress(t *testing.T) {
	dev := testDevice()
	dev.Labels["masterAddress"] = " 7 "
	st := newStation(t)
	c := openTestConn(t, st, dev)
	if c.src != 7 {
		t.Fatalf("master address = %d, want 7", c.src)
	}
}

// 重连成功必须清掉上一轮的 linkErr：否则新链路已经能收数据，Read 还把
// 每个点降级成 stale，恢复等于没恢复。
func TestSetLinkClearsLinkError(t *testing.T) {
	st := newStation(t)
	st2 := newStation(t)
	c := bareConn(t, st)
	c.mu.Lock()
	c.values["bi0"] = cachedValue{value: model.BoolValue(true), quality: model.QualityGood}
	c.linkErr = errors.New("peer reset")
	c.mu.Unlock()
	span := []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{ID: "bi0"}}}}
	if _, err := c.Read(context.Background(), span); err == nil {
		t.Fatal("a link error must be reported")
	}

	c.setLink(st2.sc)
	out, err := c.Read(context.Background(), span)
	if err != nil {
		t.Fatalf("after setLink: %v", err)
	}
	if len(out) != 1 || out[0].Quality != model.QualityGood {
		t.Fatalf("sample = %+v", out[0])
	}
}

// 断链重连的退避必须真的「起步 200ms、失败一次翻倍」：固定 20ms 会打
// 半开连接风暴，完全不翻倍则长时间断链时把从站压在重连里。
func TestRecoverBackoffGrows(t *testing.T) {
	c := bareConn(t, newStation(t))
	var mu sync.Mutex
	var times []time.Time
	c.dial = func(context.Context, string, time.Duration) (net.Conn, error) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		return nil, errors.New("refused")
	}
	go c.recover()
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(times)
		mu.Unlock()
		if n >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d reconnect attempts", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	_ = c.Close()
	mu.Lock()
	ts := append([]time.Time(nil), times...)
	mu.Unlock()
	first, second := ts[1].Sub(ts[0]), ts[2].Sub(ts[1])
	if first < 150*time.Millisecond {
		t.Fatalf("first backoff = %s, want ~200ms", first)
	}
	if second < 300*time.Millisecond {
		t.Fatalf("second backoff = %s, want ~400ms (backoff must grow)", second)
	}
}

// ---------------------------------------------------------------------------
// 建链与接收侧补充
// ---------------------------------------------------------------------------

// 建链失败必须关掉 connect 自己拨出来的那条连接。重连循环走的正是 connect，
// 漏关会在每次重连失败后留下一个 fd；Open 的外层 Close 掩盖不了这条路。
func TestConnectClosesSocketOnFailure(t *testing.T) {
	cases := []struct {
		name string
		set  func(*station)
	}{
		{"link reset rejected", func(s *station) { s.ackFn = dnp3codec.FuncNack }},
		{"class 0 unanswered", func(s *station) { s.ignoreApp = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := newStation(t)
			st.set(tc.set)
			c := newConn(t, st)
			t.Cleanup(func() { _ = c.Close() })
			c.mu.Lock()
			c.link = nil // 建链要自己拨号；预挂的链路会掩盖失败路径的 Close
			c.mu.Unlock()
			c.timeout = 60 * time.Millisecond
			if err := c.connect(context.Background()); err == nil {
				t.Fatal("connect succeeded against a failing outstation")
			}
			st.mu.Lock()
			closed := st.sc.closed
			st.mu.Unlock()
			if !closed {
				t.Fatal("the socket was left open after a failed connect")
			}
		})
	}
}

// 链路复位 ACK 慢到接近单个超时也不能让建链失败：现场的串口/电台往返
// 几百毫秒很常见，而握手一共三步，预算是单步超时的数倍。
func TestOpenToleratesSlowLinkReset(t *testing.T) {
	dev := testDevice()
	dev.Timeout = model.Duration(200 * time.Millisecond)
	st := newStation(t)
	st.set(func(s *station) { s.resetDelay = 300 * time.Millisecond })
	d := NewWithDialer(st.dial)
	c, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "dnp3",
			Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:20000"},
			Timeout:   dev.Timeout},
		Device: dev,
	})
	if err != nil {
		t.Fatalf("open with a 300ms link-reset ACK: %v", err)
	}
	_ = c.Close()
}

// 一段字节里先坏后好：坏帧被丢弃后必须继续消费后面的好帧，而不是停下等
// 下一条 TCP 分段——一次 CRC 错误会连带吞掉同段里所有后续帧。
func TestReadLoopContinuesAfterBadFrame(t *testing.T) {
	st := newStation(t)
	c := bareConn(t, st)
	payload := dnp3codec.EncodeResponse(dnp3codec.AppControl{FIR: true, FIN: true},
		dnp3codec.AppUnsolicited, 0, staticObjects())
	chunks := dnp3codec.EncodeTransport(payload, 0)
	good, err := dnp3codec.EncodeFrame(dnp3codec.ControlPrm|dnp3codec.FuncUnconfirmedData,
		defaultMasterAddr, 1, chunks[0])
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	bad := append([]byte(nil), good...)
	bad[len(bad)-1] ^= 0xFF // 破坏帧尾 CRC
	st.pushRaw(append(bad, good...))
	cv := waitCached(t, c, "bi0")
	if !cv.value.Bool {
		t.Fatalf("bi0 = %+v", cv.value)
	}
	if got := c.Dropped(); got != 1 {
		t.Fatalf("dropped = %d, want exactly the one bad frame", got)
	}
}

// 分片的正常响应不能在诊断里留下「坏帧」：拼接的中间片段没有完整应用报文，
// 那是预期状态，不是从站发了垃圾。
func TestFragmentedResponseKeepsDropCountClean(t *testing.T) {
	var objects []byte
	for i := 0; i < 40; i++ {
		objects = append(objects, dnp3codec.GroupAnalogInput, 1, dnp3codec.QualStartStop8,
			byte(i), byte(i), dnp3codec.FlagOnline, byte(i), 0, 0, 0)
	}
	if n := len(dnp3codec.EncodeTransport(make([]byte, 4+len(objects)), 0)); n < 2 {
		t.Fatalf("the fixture does not span transport fragments: %d", n)
	}
	st := newStation(t)
	c := bareConn(t, st)
	st.pushUnsolicited(0, objects, false)
	_ = waitCached(t, c, "ai0")
	if got := c.Dropped(); got != 0 {
		t.Fatalf("dropped = %d after a well-formed fragmented response", got)
	}
}

// 诊断表必须保留线上真实的组号与变体：运维靠它区分静态量/事件、以及从站
// 实际用了哪种编码；退化成 0 会让现场无法判断设备在说什么。
func TestObservedKeepsWireVariation(t *testing.T) {
	c := bareConn(t, newStation(t))
	c.applyObjects(staticObjects(), 0)
	obs := c.Observed()
	if len(obs) != 2 {
		t.Fatalf("observed = %d entries, want 2", len(obs))
	}
	// staticObjects()：组 1 变体 2（带品质的二进制输入）、组 30 变体 1。
	want := map[byte]byte{
		dnp3codec.GroupBinaryInput: 2,
		dnp3codec.GroupAnalogInput: 1,
	}
	for _, o := range obs {
		wv, ok := want[o.Group]
		if !ok {
			t.Fatalf("observed group = %d, want a real wire group", o.Group)
		}
		if o.Variation != wv {
			t.Fatalf("group %d variation = %d, want %d", o.Group, o.Variation, wv)
		}
	}
}

// waitCached 等到点位第一次落表。
func waitCached(t *testing.T, c *conn, id string) cachedValue {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		c.mu.Lock()
		cv, ok := c.values[id]
		c.mu.Unlock()
		if ok {
			return cv
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared in the cache", id)
		}
		time.Sleep(2 * time.Millisecond)
	}
}
