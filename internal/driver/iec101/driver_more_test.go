package iec101

// 本文件补的是「内置从站不会故意制造的故障」：链路写失败、截止时间失败、
// 总线上出现别的从站的帧、从站回否定确认、退化的应答、上下文取消、旁路表
// 溢出，以及每个配置标签的拒绝出口。
//
// 手法是一条可编排的链路（scriptLink 实现 link.Link）加一个「只回协议要求
// 的字节」的脚本从站（fakeStation）。字节全部由真实 codec 生成——驱动看到的
// 帧格式、链路地址宽度、ASDU 头部宽度与真实装置没有差别，区别只在「谁决定
// 回什么」。内置从站覆盖协议状态机的正路，这里覆盖它故意不做的岔路。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	iec101codec "uic/internal/codec/iec101"
	"uic/internal/codec/iec60870"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

// ---------------------------------------------------------------------------
// 脚本链路
// ---------------------------------------------------------------------------

// scriptLink 是一条可编排的串行链路。
//
// 读方向按队列出字节；队列空时返回超时（os.ErrDeadlineExceeded，与真实串口
// 在截止时间到达时的返回值同类）。写方向记录每一帧，并同步交给 onWrite 生成
// 应答——同步是刻意的：测试里不存在「从站线程」，每一条应答都必须由本轮的
// 请求直接触发，否则断言「第 N 次请求之后才回」就无从谈起。
type scriptLink struct {
	// bus 是链路层总线锁。单独一把，避免与数据锁互斥。
	bus sync.Mutex

	mu        sync.Mutex
	buf       []byte
	writes    [][]byte
	deadlines []time.Time
	drains    int
	closes    int

	// failWrite / failRead / failDeadline 是固定故障：一旦设置，对应操作
	// 每次都返回该错误。
	writeErr    error
	readErr     error
	deadlineErr error

	onWrite func(*scriptLink, []byte)
}

func (l *scriptLink) Lock()   { l.bus.Lock() }
func (l *scriptLink) Unlock() { l.bus.Unlock() }

func (l *scriptLink) Write(p []byte) error {
	cp := append([]byte(nil), p...)
	l.mu.Lock()
	l.writes = append(l.writes, cp)
	err := l.writeErr
	l.mu.Unlock()
	if err != nil {
		return err
	}
	if l.onWrite != nil {
		l.onWrite(l, cp)
	}
	return nil
}

func (l *scriptLink) ReadFull(n int) ([]byte, error) {
	if n <= 0 {
		n = 1
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buf) == 0 {
		if l.readErr != nil {
			return nil, l.readErr
		}
		return nil, os.ErrDeadlineExceeded
	}
	k := n
	if k > len(l.buf) {
		k = len(l.buf)
	}
	out := append([]byte(nil), l.buf[:k]...)
	l.buf = l.buf[k:]
	return out, nil
}

func (l *scriptLink) Close() error {
	l.mu.Lock()
	l.closes++
	l.mu.Unlock()
	return nil
}

func (l *scriptLink) SetDeadline(t time.Time) error {
	l.mu.Lock()
	l.deadlines = append(l.deadlines, t)
	err := l.deadlineErr
	l.mu.Unlock()
	return err
}

// Drain 模拟串口的排空：丢掉队列里残留的字节。驱动的半双工纪律要求每次
// 事务之前排空，残留字节被当成这一轮应答是这类协议最典型的串台故障。
func (l *scriptLink) Drain() error {
	l.mu.Lock()
	l.drains++
	l.buf = nil
	l.mu.Unlock()
	return nil
}

func (l *scriptLink) push(raw ...[]byte) {
	l.mu.Lock()
	for _, b := range raw {
		l.buf = append(l.buf, b...)
	}
	l.mu.Unlock()
}

func (l *scriptLink) pushRaw(raw []byte) { l.push(raw) }

func (l *scriptLink) written() [][]byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([][]byte, len(l.writes))
	for i, w := range l.writes {
		out[i] = append([]byte(nil), w...)
	}
	return out
}

func (l *scriptLink) lastDeadline() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	var last time.Time
	for _, d := range l.deadlines {
		if !d.IsZero() {
			last = d
		}
	}
	return last
}

func (l *scriptLink) drainCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.drains
}

// sentFrames 解析所有写出的帧。解析失败说明驱动写出了一条坏帧——调用方
// 应当把这个失败当断言，而不是忽略。
func sentFrames(t *testing.T, l *scriptLink, addrSize int) []iec101codec.Frame {
	t.Helper()
	var out []iec101codec.Frame
	for i, raw := range l.written() {
		fr, err := iec101codec.ParseAt(raw, addrSize)
		if err != nil {
			t.Fatalf("written frame #%d does not parse: %v (% X)", i, err, raw)
		}
		out = append(out, fr.Frame)
	}
	return out
}

func countSent(t *testing.T, l *scriptLink, addrSize int, pred func(iec101codec.Frame) bool) int {
	t.Helper()
	n := 0
	for _, fr := range sentFrames(t, l, addrSize) {
		if pred(fr) {
			n++
		}
	}
	return n
}

// ---------------------------------------------------------------------------
// 脚本从站
// ---------------------------------------------------------------------------

// fakeStation 只回答协议要求的字节，并提供一组「让它故意做错」的开关。
type fakeStation struct {
	l        *scriptLink
	addr     uint16
	addrSize int
	ca       uint16
	profile  iec60870.Profile

	mu       sync.Mutex
	q1       []iec60870.ASDU
	q2       []iec60870.ASDU
	snapshot []iec60870.ASDU
	counters []iec60870.ASDU
	// commandReplySet 为 true 时，用 commandReply 原样作为命令回执，
	// 用来构造否定确认、只回第 2 级、只回终止等形态。
	commandReplySet bool
	commandReply    []iec60870.ASDU

	// 故障开关。
	noDataFixed bool  // 没数据时回固定帧 FC=9 而不是单字节 E5
	nackStatus  bool  // 链路状态请求回否定确认
	nackUser    bool  // 所有用户数据帧回否定确认
	noGITerm    bool  // 总召唤/电能量召唤只回链路确认，不补终止报文
	nackType    byte  // 只否定这个类型标识的用户数据帧
	silentFixed bool  // 固定帧一律不回答
	silentUser  bool  // 用户数据帧一律不回答（连链路确认也不给）
	dropClass1  bool  // 第 1 级请求不回答
	dropClass2  bool  // 第 2 级请求不回答
	dropUserAck int   // 前 N 个用户数据帧只执行、不确认（重传测试）
	class2ACD   *bool // 第 2 级应答的访问需求位（nil 表示按队列长度）
	alwaysData  bool  // 第 1 级永远有数据且 ACD=1（用来看上限）

	// 观测计数。
	resets     int
	statuses   int
	class1Reqs int
	class2Reqs int
	userFrames int
	userTypes  []byte
}

func (st *fakeStation) fixed(fc byte, acd bool) {
	raw, err := iec101codec.BuildFixed(iec101codec.Control{PRM: false, ACD: acd, Func: fc},
		st.addr, st.addrSize)
	if err != nil {
		return
	}
	st.l.pushRaw(raw)
}

func (st *fakeStation) pending() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.q1) > 0
}

func (st *fakeStation) enqueue1(a iec60870.ASDU) {
	st.mu.Lock()
	st.q1 = append(st.q1, a)
	st.mu.Unlock()
}

func (st *fakeStation) enqueue2(a iec60870.ASDU) {
	st.mu.Lock()
	st.q2 = append(st.q2, a)
	st.mu.Unlock()
}

func (st *fakeStation) handle(raw []byte) {
	pr, err := iec101codec.ParseAt(raw, st.addrSize)
	if err != nil {
		return
	}
	fr := pr.Frame
	switch fr.Kind {
	case iec101codec.KindFixed:
		if !fr.Ctrl.PRM {
			return
		}
		st.handleFixed(fr)
	case iec101codec.KindVariable:
		if !fr.Ctrl.PRM {
			return
		}
		st.handleUser(fr.Payload)
	}
}

func (st *fakeStation) handleFixed(fr iec101codec.Frame) {
	if st.silentFixed {
		return
	}
	switch fr.Ctrl.Func {
	case iec101codec.FCResetLink:
		st.mu.Lock()
		st.q1 = nil
		st.q2 = nil
		st.resets++
		st.mu.Unlock()
		st.fixed(iec101codec.FCAck, false)
	case iec101codec.FCResetProcess:
		st.fixed(iec101codec.FCAck, false)
	case iec101codec.FCRequestLinkStatus:
		st.mu.Lock()
		st.statuses++
		st.mu.Unlock()
		if st.nackStatus {
			st.fixed(iec101codec.FCNack, st.pending())
			return
		}
		st.fixed(iec101codec.FCLinkStatus, st.pending())
	case iec101codec.FCRequestClass1:
		st.mu.Lock()
		st.class1Reqs++
		st.mu.Unlock()
		if st.dropClass1 {
			return
		}
		st.pop(1)
	case iec101codec.FCRequestClass2:
		st.mu.Lock()
		st.class2Reqs++
		st.mu.Unlock()
		if st.dropClass2 {
			return
		}
		st.pop(2)
	default:
		st.fixed(iec101codec.FCNack, st.pending())
	}
}

func (st *fakeStation) pop(class int) {
	st.mu.Lock()
	var a iec60870.ASDU
	var ok bool
	if class == 1 && len(st.q1) > 0 {
		a, st.q1 = st.q1[0], st.q1[1:]
		ok = true
	} else if class == 2 && len(st.q2) > 0 {
		a, st.q2 = st.q2[0], st.q2[1:]
		ok = true
	}
	more := false
	if class == 1 {
		more = len(st.q1) > 0 || st.alwaysData
	} else if st.class2ACD != nil {
		more = *st.class2ACD
	} else {
		more = len(st.q2) > 0
	}
	st.mu.Unlock()

	if !ok && class == 1 && st.alwaysData {
		a = iec60870.ASDU{
			TypeID: iec60870.TypeMeasuredFloat, Cause: iec60870.CauseInterrogated,
			CommonAddr: st.ca, Objects: []iec60870.Object{{IOA: 1001, Num: 1.5}},
		}
		ok = true
	}
	if !ok {
		if st.noDataFixed {
			st.fixed(iec101codec.FCNoData, false)
			return
		}
		st.l.pushRaw(iec101codec.BuildSingle(true))
		return
	}
	raw, err := iec60870.BuildASDUProfile(a, st.profile)
	if err != nil {
		return
	}
	frame, err := iec101codec.BuildVariable(iec101codec.Control{
		PRM: false, ACD: more, Func: iec101codec.FCUserData,
	}, st.addr, st.addrSize, raw)
	if err != nil {
		return
	}
	st.l.pushRaw(frame)
}

func (st *fakeStation) handleUser(payload []byte) {
	st.mu.Lock()
	st.userFrames++
	st.mu.Unlock()

	a, err := iec60870.ParseASDUProfile(payload, st.profile)
	if err != nil {
		st.fixed(iec101codec.FCAck, st.pending())
		return
	}
	if st.silentUser {
		return
	}
	st.mu.Lock()
	st.userTypes = append(st.userTypes, a.TypeID)
	drop := st.dropUserAck > 0
	if drop {
		st.dropUserAck--
	}
	st.mu.Unlock()

	if st.nackUser || (st.nackType != 0 && a.TypeID == st.nackType) {
		st.fixed(iec101codec.FCNack, st.pending())
		return
	}

	switch a.TypeID {
	case iec60870.TypeInterrogation:
		st.mu.Lock()
		snapshot := append([]iec60870.ASDU(nil), st.snapshot...)
		noTerm := st.noGITerm
		st.mu.Unlock()
		for _, s := range snapshot {
			st.enqueue1(s)
		}
		if !noTerm {
			st.enqueue1(iec60870.ASDU{
				TypeID: iec60870.TypeInterrogation, Cause: iec60870.CauseActivationTerm,
				CommonAddr: st.ca, Objects: []iec60870.Object{{Qualifier: iec60870.QOIStation}},
			})
		}
	case iec60870.TypeCounterInterrogation:
		st.mu.Lock()
		counters := append([]iec60870.ASDU(nil), st.counters...)
		noTerm := st.noGITerm
		st.mu.Unlock()
		for _, s := range counters {
			st.enqueue1(s)
		}
		if !noTerm {
			st.enqueue1(iec60870.ASDU{
				TypeID: iec60870.TypeCounterInterrogation, Cause: iec60870.CauseActivationTerm,
				CommonAddr: st.ca, Objects: []iec60870.Object{{Qualifier: 5}},
			})
		}
	case iec60870.TypeSingleCommand, iec60870.TypeDoubleCommand, iec60870.TypeStepCommand,
		iec60870.TypeSetpointNormalized, iec60870.TypeSetpointScaled, iec60870.TypeSetpointFloat:
		st.mu.Lock()
		custom := st.commandReplySet
		reply := append([]iec60870.ASDU(nil), st.commandReply...)
		st.mu.Unlock()
		if custom {
			for _, r := range reply {
				st.enqueue1(r)
			}
			break
		}
		aci := a
		aci.Cause = iec60870.CauseActivationCon
		st.enqueue1(aci)
		term := a
		term.Cause = iec60870.CauseActivationTerm
		st.enqueue1(term)
	}
	if drop {
		return
	}
	st.fixed(iec101codec.FCAck, st.pending())
}

// ---------------------------------------------------------------------------
// 连接装配
// ---------------------------------------------------------------------------

const scriptTimeout = 120 * time.Millisecond

func scriptPoint(id string, area string, ioa int, dt model.DataType) model.Point {
	return ioaPoint(id, area, ioa, dt)
}

// newScriptConn 装配一个链路已复位好的连接。它不走 Open，是为了让每个
// 用例只测一条路径；Open 自己的分支在下面单独覆盖。
func newScriptConn(t *testing.T, dev model.Device) (*conn, *fakeStation, *scriptLink) {
	t.Helper()
	opt, err := parseOptions(dev)
	if err != nil {
		t.Fatalf("parseOptions: %v", err)
	}
	plans, byIOA, err := buildPlans(dev, maxIOAOf(opt.profile))
	if err != nil {
		t.Fatalf("buildPlans: %v", err)
	}
	l := &scriptLink{}
	st := &fakeStation{
		l: l, addr: opt.linkAddr, addrSize: opt.linkAddrSize,
		ca: opt.ca, profile: opt.profile,
	}
	l.onWrite = func(l *scriptLink, raw []byte) { st.handle(raw) }
	c := &conn{
		link:     l,
		rd:       iec101codec.NewReader(l, opt.linkAddrSize),
		deviceID: dev.ID,
		timeout:  scriptTimeout,
		opt:      opt,
		maxIOA:   maxIOAOf(opt.profile),
		profile:  opt.profile,
		points:   plans,
		byIOA:    byIOA,
		values:   make(map[string]cachedValue, len(plans)),
		observed: make(map[uint32]Observed, 8),
		linkOK:   true,
	}
	return c, st, l
}

// fixedConn 只装配链路与配置，不建点位表：用于「坏配置/坏地址」这类
// 在访问点表之前就该拒绝的路径。
func fixedConn(t *testing.T, labels map[string]string) (*conn, *scriptLink) {
	t.Helper()
	dev := devWithLabels(labels)
	opt, err := parseOptions(dev)
	if err != nil {
		t.Fatalf("parseOptions: %v", err)
	}
	l := &scriptLink{}
	return &conn{
		link:     l,
		rd:       iec101codec.NewReader(l, opt.linkAddrSize),
		deviceID: dev.ID,
		timeout:  scriptTimeout,
		opt:      opt,
		maxIOA:   maxIOAOf(opt.profile),
		profile:  opt.profile,
		points:   map[string]*pointPlan{},
		byIOA:    map[uint32][]*pointPlan{},
		values:   map[string]cachedValue{},
		observed: map[uint32]Observed{},
	}, l
}

func wantKind(t *testing.T, err error, want driver.ErrorKind) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error of kind %v, got nil", want)
	}
	if got := driver.KindOf(err); got != want {
		t.Fatalf("kind = %v, want %v (err = %v)", got, want, err)
	}
}

func wantContains(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want substring %q", err, want)
	}
}

// ---------------------------------------------------------------------------
// 元数据与配置
// ---------------------------------------------------------------------------

// 能力矩阵是控制台与调度器唯一的真相来源：写「支持订阅」会让调度器调用
// 一个不存在的接口；写错传输方式会让表单把串口参数发到 TCP 通道上。
func TestMetaComplete(t *testing.T) {
	m := New().Meta()
	if m.ID != "iec101" || m.Name != "IEC 60870-5-101 (serial master)" ||
		m.Version != "0.1.0" || m.SDKVersion != driver.SDKVersion {
		t.Fatalf("meta = %+v", m)
	}
	if len(m.Roles) != 1 || m.Roles[0] != driver.RoleMaster {
		t.Fatalf("roles = %v", m.Roles)
	}
	if strings.Join(m.Transports, ",") != "serial,tcp" {
		t.Fatalf("transports = %v", m.Transports)
	}
	if len(m.AddressKinds) != 1 || m.AddressKinds[0] != model.AddressRegister {
		t.Fatalf("addressKinds = %v", m.AddressKinds)
	}
	want := driver.Capabilities{
		Read: driver.CapSupported, Write: driver.CapSupported,
		Subscribe: driver.CapUnsupported, Browse: driver.CapUnsupported,
		Discovery: driver.CapUnsupported, MultiRead: driver.CapSupported,
		BitAccess: driver.CapUnsupported, StructTypes: driver.CapUnsupported,
	}
	if m.Capabilities != want {
		t.Fatalf("capabilities = %+v, want %+v", m.Capabilities, want)
	}

	cfg := make(map[string]driver.ConfigField, len(m.ConfigFields))
	for _, f := range m.ConfigFields {
		cfg[f.Name] = f
	}
	addr, ok := cfg["transport.address"]
	if !ok || !addr.Required || addr.Scope != "channel" ||
		!strings.Contains(addr.Placeholder, "/dev/ttyUSB0") ||
		!strings.Contains(addr.Placeholder, ":4001") {
		t.Fatalf("transport.address = %+v (found=%v)", addr, ok)
	}
	if got := cfg["labels.linkAddress"]; got.Default != 1 || got.Type != "int" || got.Scope != "device" {
		t.Fatalf("labels.linkAddress = %+v", got)
	}
	if got := cfg["labels.linkAddressSize"]; got.Default != 1 || strings.Join(got.Enum, ",") != "0,1,2" {
		t.Fatalf("labels.linkAddressSize = %+v", got)
	}
	if got := cfg["labels.commonAddress"]; got.Default != 1 || got.Type != "int" {
		t.Fatalf("labels.commonAddress = %+v", got)
	}
	if got := cfg["labels.commonAddressSize"]; got.Default != 1 || strings.Join(got.Enum, ",") != "1,2" {
		t.Fatalf("labels.commonAddressSize = %+v", got)
	}
	if got := cfg["labels.ioaSize"]; got.Default != 2 || strings.Join(got.Enum, ",") != "1,2,3" {
		t.Fatalf("labels.ioaSize = %+v", got)
	}
	if got := cfg["labels.orgSize"]; got.Default != 0 || strings.Join(got.Enum, ",") != "0,1" {
		t.Fatalf("labels.orgSize = %+v", got)
	}
	if got := cfg["labels.interrogate"]; got.Default != "5m" || got.Type != "duration" {
		t.Fatalf("labels.interrogate = %+v", got)
	}
	if got := cfg["labels.class2"]; got.Default != true || got.Type != "bool" {
		t.Fatalf("labels.class2 = %+v", got)
	}

	pt := make(map[string]driver.ConfigField, len(m.PointFields))
	for _, f := range m.PointFields {
		pt[f.Name] = f
	}
	// 枚举**只有** register 一项：多列一个驱动并不支持的寻址方式，前端
	// 就会让人选到一条走不通的路。
	if k := pt["address.kind"]; !k.Required || len(k.Enum) != 1 || k.Enum[0] != "register" {
		t.Fatalf("address.kind = %+v", k)
	}
	if a := pt["address.area"]; !a.Required || strings.Join(a.Enum, ",") != strings.Join(iec60870.Areas(), ",") {
		t.Fatalf("address.area = %+v", a)
	}
	if o := pt["address.offset"]; !o.Required || o.Type != "int" {
		t.Fatalf("address.offset = %+v", o)
	}
	if dt := pt["dataType"]; !dt.Required || len(dt.Enum) != 9 {
		t.Fatalf("dataType = %+v", dt)
	}
	if !strings.Contains(m.Description, "FT1.2") {
		t.Fatalf("description = %q", m.Description)
	}
}

// parseBool 自己负责去空白与大小写：它不假设调用方已经 trim 过。这样
// 将来新增的调用点不会因为「配置里多了一个空格」而解析失败。
func TestParseBoolOwnsItsNormalisation(t *testing.T) {
	for _, v := range []string{" On ", "\ttrue\n", " YES "} {
		if b, err := parseBool(v); err != nil || !b {
			t.Fatalf("parseBool(%q) = %v, %v", v, b, err)
		}
	}
	for _, v := range []string{" Off ", " no\t"} {
		if b, err := parseBool(v); err != nil || b {
			t.Fatalf("parseBool(%q) = %v, %v", v, b, err)
		}
	}
	if _, err := parseBool(" maybe "); err == nil {
		t.Fatal("an unknown value must be rejected")
	}
}

// 每个标签的「写错」出口都要点名到具体字段：现场把 linkAddress 写成
// 「RTU1」时，只有错误里带着 labels.linkAddress 才能一眼看出改哪里。
func TestParseOptionsErrorCauses(t *testing.T) {
	cases := []struct {
		name   string
		labels map[string]string
		want   string
	}{
		{"link address not an integer", map[string]string{"linkAddress": "RTU1"}, "labels.linkAddress"},
		{"common address not an integer", map[string]string{"commonAddress": "主站"}, "labels.commonAddress"},
		{"common address size out of range", map[string]string{"commonAddressSize": "0"}, "labels.commonAddressSize"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseOptions(devWithLabels(tc.labels))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
		})
	}

	// parseBool 的肯定形式不止 "true"：现场配置里 "on"/"yes"/"1" 都出现过。
	for _, v := range []string{"1", "true", "yes", "on", "TRUE", " On "} {
		opt, err := parseOptions(devWithLabels(map[string]string{"class2": v}))
		if err != nil {
			t.Fatalf("class2=%q: %v", v, err)
		}
		if !opt.class2 {
			t.Fatalf("class2=%q parsed as false", v)
		}
	}
	for _, v := range []string{"0", "false", "no", "off"} {
		opt, err := parseOptions(devWithLabels(map[string]string{"class2": v}))
		if err != nil {
			t.Fatalf("class2=%q: %v", v, err)
		}
		if opt.class2 {
			t.Fatalf("class2=%q parsed as true", v)
		}
	}
}

// 禁用点不能进入计划：它既不该被轮询，也不该出现在 Read 的样本里。
func TestBuildPlansSkipsDisabledPoints(t *testing.T) {
	off := scriptPoint("off", AreaIOA, 1001, model.TypeFloat32)
	off.Enabled = false
	dev := devWithLabels(nil, off, scriptPoint("on", AreaIOA, 1002, model.TypeFloat32))
	plans, byIOA, err := buildPlans(dev, 0xFFFF)
	if err != nil {
		t.Fatalf("buildPlans: %v", err)
	}
	if len(plans) != 1 || plans["on"] == nil {
		t.Fatalf("plans = %+v", plans)
	}
	if _, ok := byIOA[1001]; ok {
		t.Fatalf("disabled point leaked into byIOA: %+v", byIOA)
	}
}

// planPoint 是 Write 的入口校验：符号寻址、未知 area、越界 IOA 都必须在
// 发帧之前拒绝，否则写出来的是一条装置看不懂的帧。
func TestPlanPointRejectsBadRefs(t *testing.T) {
	cases := []struct {
		name string
		ref  driver.PointRef
	}{
		{"symbol addressing", driver.PointRef{ID: "p", DataType: model.TypeBool,
			Address: model.Address{Kind: model.AddressSymbol, Path: "x"}}},
		{"unknown area", driver.PointRef{ID: "p", DataType: model.TypeBool,
			Address: model.Address{Kind: model.AddressRegister, Area: "coil", Offset: 1}}},
		{"ioa zero", driver.PointRef{ID: "p", DataType: model.TypeBool,
			Address: model.Address{Kind: model.AddressRegister, Area: AreaIOA, Offset: 0}}},
		{"length used", driver.PointRef{ID: "p", DataType: model.TypeBool,
			Address: model.Address{Kind: model.AddressRegister, Area: AreaIOA, Offset: 1, Length: 2}}},
		{"unsupported type", driver.PointRef{ID: "p", DataType: model.TypeString,
			Address: model.Address{Kind: model.AddressRegister, Area: AreaIOA, Offset: 1}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := planPoint(tc.ref, 0xFFFF); err == nil {
				t.Fatal("bad point ref was accepted")
			} else {
				wantKind(t, err, driver.ErrAddress)
			}
		})
	}
}

// 配置错误必须在 Open 期归成「不支持」：归成地址错会让调度器按点位逐个
// 重试，永远好不了。
func TestOpenRejectsInvalidLabels(t *testing.T) {
	d := New()
	_, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: testChannel("127.0.0.1:1"),
		Device:  devWithLabels(map[string]string{"ioaSize": "4"}, scriptPoint("p", AreaIOA, 1, model.TypeBool)),
	})
	wantKind(t, err, driver.ErrUnsupported)
	wantContains(t, err, "labels.ioaSize")
}

// 没有任何启用点位的设备不该占用串口：连接成功了也只会每轮空转。
func TestOpenRejectsDeviceWithoutPoints(t *testing.T) {
	d := New()
	_, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: testChannel("127.0.0.1:1"),
		Device:  devWithLabels(nil),
	})
	wantKind(t, err, driver.ErrUnsupported)
	wantContains(t, err, "no enabled points")
}

// 传输方式只支持串口与 TCP 透传：别的 kind 必须显式拒绝，而不是退化成
// 「TCP 到空地址」这种看起来像网络故障的错误。
func TestOpenRejectsUnsupportedTransport(t *testing.T) {
	d := New()
	_, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "iec101",
			Transport: model.Transport{Kind: "udp", Address: "127.0.0.1:4001"}},
		Device: devWithLabels(nil, scriptPoint("p", AreaIOA, 1, model.TypeBool)),
	})
	wantKind(t, err, driver.ErrUnsupported)
	wantContains(t, err, "serial or tcp")
}

// 串口路径装配出来的连接必须把 Open 的两个动作都跑过：复位链路（必需）
// 与请求链路状态（诊断，失败不挡路）。
func TestOpenOverSerialTolerantOfStatusFailure(t *testing.T) {
	dev := devWithLabels(nil, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32))
	opt, err := parseOptions(dev)
	if err != nil {
		t.Fatalf("parseOptions: %v", err)
	}
	l := &scriptLink{}
	st := &fakeStation{l: l, addr: opt.linkAddr, addrSize: opt.linkAddrSize, ca: opt.ca, profile: opt.profile}
	st.nackStatus = true
	l.onWrite = func(l *scriptLink, raw []byte) { st.handle(raw) }

	path := "/dev/ttyUIC-" + strings.ReplaceAll(t.Name(), "/", "_")
	d := NewWithSerial(func(transport.SerialConfig) (transport.Stream, error) { return l, nil })
	c, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "iec101",
			Transport: model.Transport{Kind: "serial", Port: path},
			Timeout:   model.Duration(time.Second)},
		Device: dev,
		Log:    slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if st.resets != 1 {
		t.Fatalf("link resets = %d, want 1", st.resets)
	}
	if st.statuses != 1 {
		t.Fatalf("link status requests = %d, want 1", st.statuses)
	}
	if !c.(*conn).linkOK {
		t.Fatal("a failed link-status probe must not clear linkOK")
	}
}

// 链路状态请求失败虽然不挡采集，但必须在 Debug 日志里留痕：现场排查
// 「装置说不支持链路状态」时，这是唯一的证据。吞掉日志等于吞掉线索。
func TestOpenLogsFailedStatusProbe(t *testing.T) {
	dev := devWithLabels(nil, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32))
	opt, err := parseOptions(dev)
	if err != nil {
		t.Fatalf("parseOptions: %v", err)
	}
	l := &scriptLink{}
	st := &fakeStation{l: l, addr: opt.linkAddr, addrSize: opt.linkAddrSize, ca: opt.ca, profile: opt.profile}
	st.nackStatus = true
	l.onWrite = func(l *scriptLink, raw []byte) { st.handle(raw) }

	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	path := "/dev/ttyUIC-" + strings.ReplaceAll(t.Name(), "/", "_")
	d := NewWithSerial(func(transport.SerialConfig) (transport.Stream, error) { return l, nil })
	c, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "iec101",
			Transport: model.Transport{Kind: "serial", Port: path},
			Timeout:   model.Duration(time.Second)},
		Device: dev,
		Log:    log,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if got := buf.String(); !strings.Contains(got, "链路状态请求未获响应") ||
		!strings.Contains(got, "否定确认") {
		t.Fatalf("debug log = %q, want the status-probe failure recorded", got)
	}
}

// 串口设备参数错误是配置问题（不可重试），连接失败才是断链（可重试）。
func TestOpenSerialConfigError(t *testing.T) {
	d := NewWithSerial(func(transport.SerialConfig) (transport.Stream, error) {
		t.Fatal("opener must not be called for an invalid serial config")
		return nil, nil
	})
	_, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "iec101",
			Transport: model.Transport{Kind: "serial", Port: "/dev/ttyUSB0", Baud: 12345}},
		Device: devWithLabels(nil, scriptPoint("p", AreaIOA, 1, model.TypeBool)),
	})
	wantKind(t, err, driver.ErrUnsupported)
	wantContains(t, err, "baud")
}

// ---------------------------------------------------------------------------
// 本次交换的截止时间
// ---------------------------------------------------------------------------

// 截止时间取「设备预算」与「ctx」中更早的那个：上层取消必须能立刻生效，
// 否则一次写入要等满设备超时才返回。
func TestSetDeadlinePrefersContext(t *testing.T) {
	c, _, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	c.timeout = 5 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	before := time.Now()
	c.setDeadline(ctx)
	if got := l.lastDeadline().Sub(before); got > 100*time.Millisecond {
		t.Fatalf("deadline = %v from now, want the context's 40ms", got)
	}

	c.setDeadline(context.Background())
	if got := l.lastDeadline().Sub(before); got < 4*time.Second {
		t.Fatalf("deadline = %v, want the 5s device budget", got)
	}
}

// ---------------------------------------------------------------------------
// exchange 的失败面
// ---------------------------------------------------------------------------

func TestExchangeWriteFailure(t *testing.T) {
	c, _, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	l.writeErr = errors.New("uart gone")
	frame, _ := iec101codec.BuildFixed(iec101codec.Control{PRM: true, Func: iec101codec.FCResetLink}, 1, 1)
	_, err := c.exchange(context.Background(), "reset-link", frame, func(iec101codec.Frame) (bool, error) { return true, nil })
	wantKind(t, err, driver.ErrDisconnected)
	wantContains(t, err, "写链路失败")
	if c.linkOK {
		t.Fatal("a write failure must mark the link as not established")
	}
}

func TestExchangeAcceptErrorPropagates(t *testing.T) {
	c, _, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	l.pushRaw(iec101codec.BuildSingle(true))
	boom := driver.E(driver.ErrProtocol, "op", "d", "vendor rejection", false, nil)
	_, err := c.exchange(context.Background(), "op", []byte{0x10, 0x49, 0x01, 0x4A, 0x16},
		func(iec101codec.Frame) (bool, error) { return true, boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the accept error verbatim", err)
	}
}

// 一条总线上有别的从站时，它们的应答会一直被读到。跳过是正常的，但必须
// 有上限——否则一条坏总线能让一次事务永远读下去。
func TestExchangeForeignFramesExhaustLimit(t *testing.T) {
	c, _, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	// 上限是 32；这里压满它，断言也用字面量——用常量会随变异一起变，
	// 「把上限改小」就永远抓不住。
	for i := 0; i < 32; i++ {
		raw, err := iec101codec.BuildFixed(iec101codec.Control{PRM: false, Func: iec101codec.FCAck}, 9, 1)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		l.pushRaw(raw)
	}
	frame, _ := iec101codec.BuildFixed(iec101codec.Control{PRM: true, Func: iec101codec.FCResetLink}, 1, 1)
	_, err := c.exchange(context.Background(), "reset-link", frame, func(iec101codec.Frame) (bool, error) { return true, nil })
	wantKind(t, err, driver.ErrTimeout)
	wantContains(t, err, "不属于本机")
	if c.framesIn != 32 {
		t.Fatalf("framesIn = %d, want 32", c.framesIn)
	}
	// 收发计数不能对调：自检命令靠这两个数判断「链路是否还活着」，
	// 对调后写失败/读正常会显示成收 > 发，排障直接走错方向。
	if out, in := c.Frames(); out != 1 || in != 32 {
		t.Fatalf("Frames = %d/%d, want 1/32", out, in)
	}
}

// 读到一半 ctx 被取消：错误必须说「context done」，而不是把底层的
// i/o timeout 原样抛给上层——上层只关心「这次调用被取消了」。
func TestExchangeContextDoneOnReadError(t *testing.T) {
	c, st, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	st.silentFixed = true
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l.readErr = os.ErrDeadlineExceeded

	frame, _ := iec101codec.BuildFixed(iec101codec.Control{PRM: true, Func: iec101codec.FCResetLink}, 1, 1)
	_, err := c.exchange(ctx, "reset-link", frame, func(iec101codec.Frame) (bool, error) { return true, nil })
	wantKind(t, err, driver.ErrTimeout)
	wantContains(t, err, "context done")
}

// 非超时的读错误是链路故障，不能当成「再试一次」：文档里超时指向接线/
// 波特率，断链指向设备掉了，两者的处置完全不同。
func TestExchangeReadFailureIsDisconnected(t *testing.T) {
	c, st, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	st.silentFixed = true
	l.readErr = errors.New("tty hung up")
	frame, _ := iec101codec.BuildFixed(iec101codec.Control{PRM: true, Func: iec101codec.FCResetLink}, 1, 1)
	_, err := c.exchange(context.Background(), "reset-link", frame, func(iec101codec.Frame) (bool, error) { return true, nil })
	wantKind(t, err, driver.ErrDisconnected)
	wantContains(t, err, "读链路失败")
	if c.linkOK {
		t.Fatal("a read failure must mark the link as not established")
	}
}

// isTimeout 的两个兜底：nil 不是超时；只通过 Is 报告 deadline 的错误也算
// 超时（包装类型不一定实现 net.Error，但 errors.Is 的契约必须被尊重）。
type deadlineByIs struct{}

func (deadlineByIs) Error() string { return "deadline via Is only" }
func (deadlineByIs) Is(target error) bool {
	return target == context.DeadlineExceeded
}

type netTimeout struct{}

func (netTimeout) Error() string   { return "timeout via net.Error" }
func (netTimeout) Timeout() bool   { return true }
func (netTimeout) Temporary() bool { return true }

func TestIsTimeoutFallbacks(t *testing.T) {
	if isTimeout(nil) {
		t.Fatal("nil must not be a timeout")
	}
	if !isTimeout(netTimeout{}) {
		t.Fatal("an error implementing net.Error with Timeout()==true must be a timeout")
	}
	if !isTimeout(deadlineByIs{}) {
		t.Fatal("an error reporting context.DeadlineExceeded via Is must be a timeout")
	}
	if isTimeout(errors.New("plain")) {
		t.Fatal("a plain error must not be a timeout")
	}
}

// ---------------------------------------------------------------------------
// 链路复位与链路状态
// ---------------------------------------------------------------------------

func TestResetLinkNegativeConfirms(t *testing.T) {
	cases := []struct {
		name  string
		reply func(l *scriptLink)
		want  driver.ErrorKind
	}{
		{"single nack", func(l *scriptLink) { l.pushRaw(iec101codec.BuildSingle(false)) }, driver.ErrProtocol},
		{"fixed nack", func(l *scriptLink) {
			raw, _ := iec101codec.BuildFixed(iec101codec.Control{PRM: false, Func: iec101codec.FCNack}, 1, 1)
			l.pushRaw(raw)
		}, driver.ErrProtocol},
		{"single ack", func(l *scriptLink) { l.pushRaw(iec101codec.BuildSingle(true)) }, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
			l.onWrite = func(_ *scriptLink, _ []byte) { tc.reply(l) }
			err := c.resetLink(context.Background())
			if tc.want == "" {
				if err != nil {
					t.Fatalf("resetLink: %v", err)
				}
				if !c.linkOK {
					t.Fatal("a successful reset must set linkOK")
				}
				return
			}
			wantKind(t, err, tc.want)
			wantContains(t, err, "否定确认")
			if !driver.IsRetryable(err) {
				t.Fatalf("a busy station must be retryable: %v", err)
			}
		})
	}
}

// 从站的负面确认是「链路忙，可重试」，不是超时：前者说明话到了，后者
// 说明话没到。混淆会让运维照超时的思路去查接线。
func TestRequestLinkStatusNackIsBusy(t *testing.T) {
	c, _, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	l.onWrite = func(l *scriptLink, _ []byte) { l.pushRaw(iec101codec.BuildSingle(false)) }
	err := c.requestLinkStatus(context.Background())
	wantKind(t, err, driver.ErrProtocol)
	wantContains(t, err, "否定确认")
	if !driver.IsRetryable(err) {
		t.Fatalf("busy must be retryable: %v", err)
	}
}

// 否定确认不只有单字节 A2 一种承载：FT1.2 的固定帧 FC=1 同样是「忙」。
// 复位链路两种都认，链路状态请求必须一致——只认单字节会让一个说忙的
// 从站被当成「链路正常」，随后第一轮采集才失败，故障点被推迟到更难
// 定位的地方。
func TestRequestLinkStatusFixedNackIsBusy(t *testing.T) {
	c, _, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	l.onWrite = func(l *scriptLink, _ []byte) {
		raw, err := iec101codec.BuildFixed(iec101codec.Control{PRM: false, Func: iec101codec.FCNack}, 1, 1)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		l.pushRaw(raw)
	}
	err := c.requestLinkStatus(context.Background())
	wantKind(t, err, driver.ErrProtocol)
	wantContains(t, err, "否定确认")
	if !driver.IsRetryable(err) {
		t.Fatalf("busy must be retryable: %v", err)
	}
}

// 未复位的链路上，第一次采集前必须补一次复位；复位失败要把错误归到
// 当前操作（read/write），不能只说「复位失败」让上层猜是谁在采集。
func TestEnsureLinkResetsAndWraps(t *testing.T) {
	c, st, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	c.linkOK = false
	if err := c.ensureLink(context.Background(), "read"); err != nil {
		t.Fatalf("ensureLink: %v", err)
	}
	if st.resets != 1 || !c.linkOK {
		t.Fatalf("resets = %d linkOK = %v", st.resets, c.linkOK)
	}
	if c.fcb {
		t.Fatal("a link reset must leave FCB=0 so the next user frame starts with FCB=1")
	}

	c.linkOK = false
	st.silentFixed = true
	err := c.ensureLink(context.Background(), "read")
	wantKind(t, err, driver.ErrDisconnected)
	wantContains(t, err, "链路复位失败")
}

// 内部状态非法（链路地址宽于配置）时组帧必须报错，而不是把地址截断成
// 另一台从站的地址。配置层已经拦住了，这是最后一道防线。
func TestFixedFrameGuardsInvalidAddress(t *testing.T) {
	c, _ := fixedConn(t, map[string]string{"linkAddress": "1", "linkAddressSize": "1"})
	c.opt.linkAddr = 0x100
	if _, err := c.fixedFrame(iec101codec.FCResetLink); err == nil {
		t.Fatal("a 2-byte address in a 1-byte field must not be encoded")
	}
	wantKind(t, c.resetLink(context.Background()), driver.ErrInternal)
	wantKind(t, c.requestLinkStatus(context.Background()), driver.ErrInternal)
	_, err := c.classOnce(context.Background(), iec101codec.FCRequestClass1)
	wantKind(t, err, driver.ErrInternal)
}

// ---------------------------------------------------------------------------
// 带用户数据的帧：链路确认的每一种形态
// ---------------------------------------------------------------------------

func TestSendUserLinkAckVariants(t *testing.T) {
	dev := testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32))
	cases := []struct {
		name  string
		reply func(t *testing.T, st *fakeStation, l *scriptLink)
		want  bool
	}{
		{"single ack", func(t *testing.T, st *fakeStation, l *scriptLink) {
			l.pushRaw(iec101codec.BuildSingle(true))
		}, false},
		{"fixed ack with demand", func(t *testing.T, st *fakeStation, l *scriptLink) {
			raw, _ := iec101codec.BuildFixed(iec101codec.Control{PRM: false, ACD: true, Func: iec101codec.FCAck}, 1, 1)
			l.pushRaw(raw)
		}, true},
		{"variable data before ack", func(t *testing.T, st *fakeStation, l *scriptLink) {
			st.enqueue1(iec60870.ASDU{TypeID: iec60870.TypeMeasuredFloat, Cause: iec60870.CauseSpontaneous,
				CommonAddr: 1, Objects: []iec60870.Object{{IOA: 1001, Num: 42.5}}})
			// pop 会组出带 ACD 的数据帧并直接压进链路。
			st.class2ACD = new(bool)
			st.pop(1)
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, st, l := newScriptConn(t, dev)
			l.onWrite = func(_ *scriptLink, _ []byte) {
				tc.reply(t, st, l)
			}
			asdu, err := iec60870.BuildInterrogationProfile(1, iec60870.QOIStation, c.profile)
			if err != nil {
				t.Fatalf("build: %v", err)
			}
			acd, err := c.sendUser(context.Background(), asdu, "interrogate")
			if err != nil {
				t.Fatalf("sendUser: %v", err)
			}
			if acd != tc.want {
				t.Fatalf("acd = %v, want %v", acd, tc.want)
			}
			if tc.name == "variable data before ack" {
				if got := c.values["p"]; got.value.Num != 42.5 || got.q != model.QualityGood {
					t.Fatalf("the piggybacked ASDU was not consumed: %+v", got)
				}
			}
		})
	}
}

func TestSendUserNegativeConfirm(t *testing.T) {
	c, _, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	l.onWrite = func(l *scriptLink, _ []byte) { l.pushRaw(iec101codec.BuildSingle(false)) }
	asdu, _ := iec60870.BuildInterrogationProfile(1, iec60870.QOIStation, c.profile)
	_, err := c.sendUser(context.Background(), asdu, "interrogate")
	wantKind(t, err, driver.ErrProtocol)
	wantContains(t, err, "否定确认")
}

// 链路确认丢失时重发**同一份字节**（FCB 不变）：这正是 FT1.2 用帧计数位
// 而不是事务号的全部意义。重新组帧会翻转 FCB，从站会把它当成新命令。
func TestSendUserRetransmitsIdenticalFrame(t *testing.T) {
	c, st, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	st.dropUserAck = 1
	asdu, _ := iec60870.BuildInterrogationProfile(1, iec60870.QOIStation, c.profile)
	if _, err := c.sendUser(context.Background(), asdu, "interrogate"); err != nil {
		t.Fatalf("sendUser: %v", err)
	}
	writes := l.written()
	if len(writes) != 2 {
		t.Fatalf("writes = %d, want 2 (original + retransmission)", len(writes))
	}
	if string(writes[0]) != string(writes[1]) {
		t.Fatalf("retransmission differs:\n  % X\n  % X", writes[0], writes[1])
	}
	fr, err := iec101codec.ParseAt(writes[0], 1)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !fr.Frame.Ctrl.FCB {
		t.Fatal("the first user frame must carry FCB=1")
	}
	if st.userFrames != 2 {
		t.Fatalf("station saw %d user frames, want the original and the retransmission", st.userFrames)
	}
	st.mu.Lock()
	firstType, secondType := st.userTypes[0], st.userTypes[1]
	st.mu.Unlock()
	if firstType != secondType {
		t.Fatalf("retransmission carried type %d, want %d", secondType, firstType)
	}
}

func TestSendUserRetransmitFailure(t *testing.T) {
	c, st, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	c.timeout = 30 * time.Millisecond
	st.silentFixed = true
	st.silentUser = true
	asdu, _ := iec60870.BuildInterrogationProfile(1, iec60870.QOIStation, c.profile)
	_, err := c.sendUser(context.Background(), asdu, "interrogate")
	wantKind(t, err, driver.ErrTimeout)
}

func TestSendUserRejectsOversizedASDU(t *testing.T) {
	c, _, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	_, err := c.sendUser(context.Background(), make([]byte, 300), "interrogate")
	wantKind(t, err, driver.ErrInternal)
	wantContains(t, err, "255")
}

// ---------------------------------------------------------------------------
// 取数（第 1/2 级）
// ---------------------------------------------------------------------------

func TestClassOnceReplyVariants(t *testing.T) {
	dev := testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32))
	cases := []struct {
		name  string
		reply func(l *scriptLink)
		want  func(t *testing.T, res classResult, err error)
	}{
		{"single ack is empty", func(l *scriptLink) { l.pushRaw(iec101codec.BuildSingle(true)) },
			func(t *testing.T, res classResult, err error) {
				if err != nil || res.more || res.frames != 0 {
					t.Fatalf("res = %+v err = %v", res, err)
				}
			}},
		{"single nack is busy", func(l *scriptLink) { l.pushRaw(iec101codec.BuildSingle(false)) },
			func(t *testing.T, res classResult, err error) {
				wantKind(t, err, driver.ErrProtocol)
				wantContains(t, err, "否定确认")
			}},
		{"fixed ack carries demand", func(l *scriptLink) {
			raw, _ := iec101codec.BuildFixed(iec101codec.Control{PRM: false, ACD: true, Func: iec101codec.FCAck}, 1, 1)
			l.pushRaw(raw)
		}, func(t *testing.T, res classResult, err error) {
			if err != nil || !res.more {
				t.Fatalf("res = %+v err = %v", res, err)
			}
		}},
		{"fixed nack is busy", func(l *scriptLink) {
			raw, _ := iec101codec.BuildFixed(iec101codec.Control{PRM: false, Func: iec101codec.FCNack}, 1, 1)
			l.pushRaw(raw)
		}, func(t *testing.T, res classResult, err error) {
			wantKind(t, err, driver.ErrProtocol)
		}},
		{"no data fixed", func(l *scriptLink) {
			raw, _ := iec101codec.BuildFixed(iec101codec.Control{PRM: false, Func: iec101codec.FCNoData}, 1, 1)
			l.pushRaw(raw)
		}, func(t *testing.T, res classResult, err error) {
			if err != nil || res.more || res.frames != 0 {
				t.Fatalf("res = %+v err = %v", res, err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _, l := newScriptConn(t, dev)
			l.onWrite = func(_ *scriptLink, _ []byte) { tc.reply(l) }
			res, err := c.classOnce(context.Background(), iec101codec.FCRequestClass1)
			tc.want(t, res, err)
		})
	}

	t.Run("read failure", func(t *testing.T) {
		c, st, _ := newScriptConn(t, dev)
		c.timeout = 30 * time.Millisecond
		st.silentFixed = true
		_, err := c.classOnce(context.Background(), iec101codec.FCRequestClass1)
		wantKind(t, err, driver.ErrTimeout)
	})
}

// pollClass 取完一轮事件后要继续取：第 1 级优先级高于第 2 级，后续轮次
// 必须一律请求第 1 级。到达上限时留下的数据属于下一轮。
func TestPollClassContinuesAndCaps(t *testing.T) {
	dev := testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32))
	c, st, l := newScriptConn(t, dev)
	for i := 0; i < 5; i++ {
		st.enqueue1(iec60870.ASDU{TypeID: iec60870.TypeSinglePoint, Cause: iec60870.CauseInterrogated,
			CommonAddr: 1, Objects: []iec60870.Object{{IOA: 1001, Bool: true}}})
	}
	// 第 1 帧走第 2 级，并置 ACD；后续轮次按协议必须改请求第 1 级。
	st.enqueue2(iec60870.ASDU{TypeID: iec60870.TypeSinglePoint, Cause: iec60870.CauseInterrogated,
		CommonAddr: 1, Objects: []iec60870.Object{{IOA: 1001, Bool: true}}})
	st.class2ACD = new(bool)
	*st.class2ACD = true
	total, err := c.pollClass(context.Background(), iec101codec.FCRequestClass2, 2)
	if err != nil {
		t.Fatalf("pollClass: %v", err)
	}
	if total != 2 {
		t.Fatalf("total = %d, want the 2-frame cap", total)
	}
	if got := countSent(t, l, 1, func(f iec101codec.Frame) bool {
		return f.Kind == iec101codec.KindFixed && f.Ctrl.PRM && f.Ctrl.Func == iec101codec.FCRequestClass1
	}); got != 1 {
		t.Fatalf("class-1 requests = %d, want 1 (the second round switches to class 1)", got)
	}
	st.mu.Lock()
	left := len(st.q1)
	st.mu.Unlock()
	if left != 4 {
		t.Fatalf("queued = %d, want the 4 class-1 frames left for the next cycle", left)
	}
}

func TestPollClassStopsWhenEmpty(t *testing.T) {
	c, _, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	total, err := c.pollClass(context.Background(), iec101codec.FCRequestClass1, maxClassFrames)
	if err != nil || total != 0 {
		t.Fatalf("total = %d err = %v", total, err)
	}
	if n := countSent(t, l, 1, func(f iec101codec.Frame) bool {
		return f.Ctrl.Func == iec101codec.FCRequestClass1
	}); n != 1 {
		t.Fatalf("class-1 requests = %d, want exactly 1", n)
	}
}

func TestPollClassErrorStops(t *testing.T) {
	c, st, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	c.timeout = 30 * time.Millisecond
	st.silentFixed = true
	total, err := c.pollClass(context.Background(), iec101codec.FCRequestClass1, maxClassFrames)
	if total != 0 {
		t.Fatalf("total = %d, want 0 (nothing was received)", total)
	}
	wantKind(t, err, driver.ErrTimeout)
}

// ---------------------------------------------------------------------------
// consume：坏帧、公共地址、终止报文、类型不匹配
// ---------------------------------------------------------------------------

func TestConsumeRejectsUnparsableASDU(t *testing.T) {
	c, _, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	if a := c.consume([]byte{0xFF, 0xFF, 0xFF}); a != nil {
		t.Fatalf("consume returned %+v", a)
	}
	if got := c.BadFrames(); got != 1 {
		t.Fatalf("bad frames = %d, want 1", got)
	}
}

func TestConsumeRejectsForeignCommonAddress(t *testing.T) {
	c, _, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	raw, err := iec60870.BuildASDUProfile(iec60870.ASDU{
		TypeID: iec60870.TypeSinglePoint, Cause: iec60870.CauseSpontaneous,
		CommonAddr: 2, Objects: []iec60870.Object{{IOA: 1001, Bool: true}},
	}, c.profile)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if a := c.consume(raw); a != nil {
		t.Fatalf("consume returned %+v", a)
	}
	if got := c.BadFrames(); got != 1 {
		t.Fatalf("bad frames = %d, want 1", got)
	}
	if _, ok := c.values["p"]; ok {
		t.Fatal("a foreign common address must not populate the cache")
	}
}

func TestConsumeEndOfInitEndsInterrogation(t *testing.T) {
	c, _, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	c.giSeen = false
	raw, err := iec60870.BuildASDUProfile(iec60870.ASDU{
		TypeID: iec60870.TypeEndOfInit, Cause: iec60870.CauseInitialized,
		CommonAddr: 1, Objects: []iec60870.Object{{Qualifier: 0}},
	}, c.profile)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if a := c.consume(raw); a != nil {
		t.Fatalf("end-of-init is not command feedback: %+v", a)
	}
	if !c.giSeen {
		t.Fatal("type 70 must end the interrogation")
	}
}

func TestConsumeIgnoresUnrelatedASDU(t *testing.T) {
	c, _, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	raw, err := iec60870.BuildASDUProfile(iec60870.ASDU{
		TypeID: iec60870.TypeEndOfInit, Cause: iec60870.CauseInitialized,
		CommonAddr: 1, Objects: []iec60870.Object{{Qualifier: 0}},
	}, c.profile)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if a := c.consume(raw); a != nil {
		t.Fatalf("clock sync is neither data nor a command confirmation: %+v", a)
	}
	if got := c.BadFrames(); got != 0 {
		t.Fatalf("bad frames = %d, want 0 (the ASDU is valid)", got)
	}
}

// 类型对不上时保留旧值：把单点信息按 float32 解释出来的 0.0 看起来完全
// 正常，比「没有值」危险得多。
func TestConsumeKeepsOldValueOnTypeMismatch(t *testing.T) {
	dev := testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeBool))
	c, _, _ := newScriptConn(t, dev)
	c.values["p"] = cachedValue{value: model.BoolValue(true), q: model.QualityGood, at: time.Now()}
	raw, err := iec60870.BuildASDUProfile(iec60870.ASDU{
		TypeID: iec60870.TypeIntegratedTotals, Cause: iec60870.CauseInterrogated,
		CommonAddr: 1, Objects: []iec60870.Object{{IOA: 1001, Uint: 777}},
	}, c.profile)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	c.consume(raw)
	got, ok := c.values["p"]
	if !ok || !got.value.Bool {
		t.Fatalf("cache = %+v, want the old bool value preserved", got)
	}
}

// 旁路表只记录「设备实际送过什么」，上限 4096。溢出时只丢新 IOA，已记录
// 的 IOA 仍要能被更新——否则一台不断冒出新地址的装置会让旧地址永远停在
// 第一次见到的形态。
func TestObserveCapsBypassTable(t *testing.T) {
	dev := testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32))
	c, _, _ := newScriptConn(t, dev)
	// 上限是 4096；用字面量填满，避免「把上限调大」时循环跟着变大、
	// 溢出断言就失效了。
	for i := 0; i < 4096; i++ {
		c.observed[uint32(1000+i)] = Observed{IOA: uint32(1000 + i)}
	}
	if len(c.observed) != 4096 {
		t.Fatalf("observed table = %d entries, want 4096", len(c.observed))
	}
	newASDU, err := iec60870.BuildASDUProfile(iec60870.ASDU{
		TypeID: iec60870.TypeSinglePoint, Cause: iec60870.CauseSpontaneous,
		CommonAddr: 1, Objects: []iec60870.Object{{IOA: 6000, Bool: true}},
	}, c.profile)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	c.consume(newASDU)
	if _, ok := c.observed[6000]; ok {
		t.Fatal("a new IOA must be dropped once the bypass table is full")
	}
	if c.Dropped() != 1 {
		t.Fatalf("dropped = %d, want 1", c.Dropped())
	}

	// 已记录的 IOA 即使表满也要更新。
	knownASDU, err := iec60870.BuildASDUProfile(iec60870.ASDU{
		TypeID: iec60870.TypeDoublePoint, Cause: iec60870.CauseSpontaneous,
		CommonAddr: 1, Objects: []iec60870.Object{{IOA: 1000, Uint: 2}},
	}, c.profile)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	c.consume(knownASDU)
	if got := c.observed[1000]; got.TypeID != iec60870.TypeDoublePoint || got.Object.Uint != 2 {
		t.Fatalf("known IOA was not refreshed: %+v", got)
	}
	if c.Dropped() != 1 {
		t.Fatalf("dropped = %d, want 1 (known IOAs are not dropped)", c.Dropped())
	}
}

// ---------------------------------------------------------------------------
// 总召唤周期
// ---------------------------------------------------------------------------

func TestNeedInterrogation(t *testing.T) {
	c, _, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	now := time.Now()
	if !c.needInterrogation(now) {
		t.Fatal("a fresh connection must interrogate")
	}
	// interrogate=0 是「只召唤一次」，不是「一次都不召唤」：建链后第一次
	// 仍然必须取一份快照，否则一台静默装置的缓存永远是空的。
	c.opt.interrogate = 0
	if !c.needInterrogation(now) {
		t.Fatal("interrogate=0 must still interrogate once after connect")
	}
	c.lastGI = now.Add(-time.Minute)
	if c.needInterrogation(now) {
		t.Fatal("interrogate=0 means once per connection")
	}
	c.opt.interrogate = 5 * time.Minute
	if c.needInterrogation(now) {
		t.Fatal("5 minutes have not passed")
	}
	c.lastGI = now.Add(-5 * time.Minute)
	if !c.needInterrogation(now) {
		t.Fatal("exactly the configured interval must trigger")
	}
	c.lastGI = now.Add(-6 * time.Minute)
	if !c.needInterrogation(now) {
		t.Fatal("6 minutes have passed")
	}
}

// 装置不支持总召唤时，取数会以「没有更多数据、也没有终止报文」收尾。
// 这不算失败，但累计量召唤仍要单独发一次——只发站召唤的实现会让电度点位
// 永远没有值。
func TestInterrogateWithoutDataStillCounterInterrogates(t *testing.T) {
	c, st, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	st.noGITerm = true
	st.noDataFixed = true
	err := c.interrogate(context.Background())
	if err != nil {
		t.Fatalf("interrogate: %v", err)
	}
	var sawCounter bool
	for _, ty := range st.userTypes {
		if ty == iec60870.TypeCounterInterrogation {
			sawCounter = true
		}
	}
	if !sawCounter {
		t.Fatalf("user frames = %v, want a counter interrogation", st.userTypes)
	}
	if c.lastGI.IsZero() {
		t.Fatal("lastGI was not recorded")
	}
	if c.giSeen {
		t.Fatal("giSeen must be cleared by the counter interrogation")
	}
	st.mu.Lock()
	reqs := st.class1Reqs
	st.mu.Unlock()
	// 两次「没数据」各只请求一次第 1 级：空应答必须立刻收手，不能靠
	// 轮询上限兜底（那会在一条安静的总线上打满 maxInterrogationFrames 次）。
	if reqs != 2 {
		t.Fatalf("class-1 requests = %d, want 2", reqs)
	}
}

// 总召唤命令本身发不出去（从站给否定确认）时，interrogate 必须立刻失败，
// 不能把命令错误吞掉、接着空转取数：后面的电能量召唤可能正常，那个成功
// 会把总召唤的失败抹平，上层只看到「本轮没数据」。这里只让第一条用户帧
// （总召唤命令）被否定确认，后续帧一切正常，才能把这条路径单独钉住。
func TestInterrogateSendFailure(t *testing.T) {
	c, st, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	n := 0
	l.onWrite = func(l *scriptLink, raw []byte) {
		if n == 0 {
			n++
			l.pushRaw(iec101codec.BuildSingle(false))
			return
		}
		st.handle(raw)
	}
	err := c.interrogate(context.Background())
	wantKind(t, err, driver.ErrProtocol)
	wantContains(t, err, "否定确认")
	if !driver.IsRetryable(err) {
		t.Fatalf("busy must be retryable: %v", err)
	}
}

func TestInterrogateClassError(t *testing.T) {
	c, st, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	c.timeout = 30 * time.Millisecond
	// 用户帧的链路确认照常发出（handleUser 不看 silentFixed），但取数请求
	// 无人应答：错误必须从 classOnce 冒出来，而不是被当成「没数据」。
	st.silentFixed = true
	err := c.interrogate(context.Background())
	wantKind(t, err, driver.ErrTimeout)
}

func TestInterrogateBuildGuard(t *testing.T) {
	c, _, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	c.opt.ca = 0x1234 // 1 字节公共地址装不下
	err := c.interrogate(context.Background())
	wantKind(t, err, driver.ErrInternal)

	err = c.counterInterrogate(context.Background())
	wantKind(t, err, driver.ErrInternal)
}

func TestCounterInterrogateSendFailure(t *testing.T) {
	c, st, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	st.nackType = iec60870.TypeCounterInterrogation
	err := c.counterInterrogate(context.Background())
	wantKind(t, err, driver.ErrProtocol)
}

func TestCounterInterrogateClassError(t *testing.T) {
	c, st, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	c.timeout = 30 * time.Millisecond
	st.silentFixed = true // 用户帧的 ACK 由 handleUser 发出；取数请求无人应答
	err := c.counterInterrogate(context.Background())
	wantKind(t, err, driver.ErrTimeout)
}

// ---------------------------------------------------------------------------
// Read 的路径
// ---------------------------------------------------------------------------

func TestReadPollsAndAssembles(t *testing.T) {
	dev := testDevice(1,
		scriptPoint("temp", AreaIOA, 1001, model.TypeFloat32),
		scriptPoint("run", AreaIOA, 2001, model.TypeBool),
	)
	c, st, l := newScriptConn(t, dev)
	st.snapshot = []iec60870.ASDU{
		{TypeID: iec60870.TypeMeasuredFloat, Cause: iec60870.CauseInterrogated,
			CommonAddr: 1, Objects: []iec60870.Object{{IOA: 1001, Num: 42.5}}},
		{TypeID: iec60870.TypeSinglePoint, Cause: iec60870.CauseInterrogated,
			CommonAddr: 1, Objects: []iec60870.Object{{IOA: 2001, Bool: true}}},
	}
	out, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		driver.PointRefOf(dev, dev.Points[0]),
		driver.PointRefOf(dev, dev.Points[1]),
	}}})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("samples = %d", len(out))
	}
	if out[0].Quality != model.QualityGood || out[0].Value.Num != 42.5 {
		t.Fatalf("temp = %+v", out[0])
	}
	if out[1].Quality != model.QualityGood || out[1].Value.Bool != true {
		t.Fatalf("run = %+v", out[1])
	}
	if l.drainCount() == 0 {
		t.Fatal("Read must drain the link before a transaction")
	}
	if obs := c.Observed(); len(obs) != 2 {
		t.Fatalf("observed = %+v, want the two IOAs the station sent", obs)
	}
	if !c.linkOK {
		t.Fatal("linkOK was cleared by a successful poll")
	}
	st.mu.Lock()
	resets := st.resets
	class2 := st.class2Reqs
	st.mu.Unlock()
	if resets != 0 {
		t.Fatalf("resets = %d, want 0 (the link was already established)", resets)
	}
	if class2 != 1 {
		t.Fatalf("class-2 requests = %d, want 1", class2)
	}
}

// 关闭之后 Read 仍返回「每个点的样本」，但整体是一个断链错误：调用方
// 需要知道这些样本不可信，而不是把它们当成空数据的成功。
func TestReadClosedReturnsDisconnected(t *testing.T) {
	dev := testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32))
	c, st, _ := newScriptConn(t, dev)
	st.snapshot = []iec60870.ASDU{{TypeID: iec60870.TypeMeasuredFloat, Cause: iec60870.CauseInterrogated,
		CommonAddr: 1, Objects: []iec60870.Object{{IOA: 1001, Num: 1}}}}
	c.closed = true
	out, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		driver.PointRefOf(dev, dev.Points[0]),
	}}})
	wantKind(t, err, driver.ErrDisconnected)
	if len(out) != 1 || out[0].PointID != "p" {
		t.Fatalf("out = %+v", out)
	}
}

func TestReadPollErrorBranches(t *testing.T) {
	dev := testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32))
	span := []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{driver.PointRefOf(dev, dev.Points[0])}}}

	t.Run("ensure link fails", func(t *testing.T) {
		c, st, _ := newScriptConn(t, dev)
		c.linkOK = false
		c.timeout = 30 * time.Millisecond
		st.silentFixed = true
		_, err := c.Read(context.Background(), span)
		wantKind(t, err, driver.ErrDisconnected)
		wantContains(t, err, "链路复位失败")
	})

	t.Run("interrogation fails", func(t *testing.T) {
		c, st, _ := newScriptConn(t, dev)
		st.nackUser = true
		_, err := c.Read(context.Background(), span)
		wantKind(t, err, driver.ErrProtocol)
	})

	t.Run("class 1 fails", func(t *testing.T) {
		c, st, _ := newScriptConn(t, dev)
		c.lastGI = time.Now()
		c.opt.interrogate = time.Hour
		c.timeout = 30 * time.Millisecond
		st.silentFixed = true
		_, err := c.Read(context.Background(), span)
		wantKind(t, err, driver.ErrTimeout)
	})

	// 第 1 级超时、第 2 级正常：错误必须归到第 1 级。否则第 2 级的成功
	// 会把第 1 级的超时抹掉，事件型数据（第 1 级）丢了却报「采集正常」。
	t.Run("class 1 fails while class 2 is healthy", func(t *testing.T) {
		c, st, _ := newScriptConn(t, dev)
		c.lastGI = time.Now()
		c.opt.interrogate = time.Hour
		c.timeout = 30 * time.Millisecond
		st.dropClass1 = true
		_, err := c.Read(context.Background(), span)
		wantKind(t, err, driver.ErrTimeout)
	})

	t.Run("class 2 fails", func(t *testing.T) {
		c, st, _ := newScriptConn(t, dev)
		c.lastGI = time.Now()
		c.opt.interrogate = time.Hour
		c.timeout = 30 * time.Millisecond
		// 第 1 级正常回 E5；第 2 级不回答。
		st.dropClass2 = true
		_, err := c.Read(context.Background(), span)
		wantKind(t, err, driver.ErrTimeout)
	})

	t.Run("class 2 disabled", func(t *testing.T) {
		c, st, _ := newScriptConn(t, dev)
		c.lastGI = time.Now()
		c.opt.interrogate = time.Hour
		c.opt.class2 = false
		if _, err := c.Read(context.Background(), span); err != nil {
			t.Fatalf("Read: %v", err)
		}
		st.mu.Lock()
		n := st.class2Reqs
		st.mu.Unlock()
		if n != 0 {
			t.Fatalf("class-2 requests = %d, want 0", n)
		}
	})
}

// ---------------------------------------------------------------------------
// 缓存组装
// ---------------------------------------------------------------------------

func TestLookupUnknownPoint(t *testing.T) {
	c, _, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	got := c.lookupLocked("ghost")
	wantKind(t, got.Err, driver.ErrAddress)
	if got.Quality != model.QualityAddressError {
		t.Fatalf("quality = %s", got.Quality)
	}
	wantContains(t, got.Err, "not configured")
}

func TestLookupInvalidQuality(t *testing.T) {
	dev := testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32))
	c, _, _ := newScriptConn(t, dev)
	c.values["p"] = cachedValue{value: model.NumValue(model.TypeFloat32, 3), q: model.QualityBad, at: time.Now()}
	got := c.lookupLocked("p")
	wantKind(t, got.Err, driver.ErrProtocol)
	wantContains(t, got.Err, "invalid quality")
	if got.Quality != model.QualityBad {
		t.Fatalf("quality = %s", got.Quality)
	}
}

func TestLookupMonitoredPointWithoutValue(t *testing.T) {
	dev := testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32))
	c, _, _ := newScriptConn(t, dev)
	got := c.lookupLocked("p")
	wantKind(t, got.Err, driver.ErrProtocol)
	wantContains(t, got.Err, "no data received for IOA 1001")
	if !driver.IsRetryable(got.Err) {
		t.Fatalf("a not-yet-reported point is retryable: %v", got.Err)
	}
}

func TestObservedSortedAndCounters(t *testing.T) {
	dev := testDevice(1, scriptPoint("a", AreaIOA, 2001, model.TypeBool))
	c, _, _ := newScriptConn(t, dev)
	// 同一个 IOA 上挂了两个点位时，旁路表里的点位 ID 也要排序：它被
	// 自检命令直接打印，顺序随 map 遍历变化会让人以为点位集合变了。
	c.points["b"] = &pointPlan{ref: driver.PointRef{ID: "b"}, ioa: 2001}
	c.points["a"] = &pointPlan{ref: driver.PointRef{ID: "a"}, ioa: 2001}
	c.byIOA[2001] = []*pointPlan{c.points["b"], c.points["a"]}
	c.observed[300] = Observed{IOA: 300}
	c.observed[100] = Observed{IOA: 100}
	c.observed[200] = Observed{IOA: 200}
	got := c.Observed()
	if len(got) != 3 || got[0].IOA != 100 || got[1].IOA != 200 || got[2].IOA != 300 {
		t.Fatalf("observed = %+v", got)
	}
	c.mu.Lock()
	c.observeLocked(iec60870.ASDU{TypeID: iec60870.TypeMeasuredFloat, Cause: iec60870.CauseSpontaneous},
		iec60870.Object{IOA: 2001, Num: 1}, time.Now())
	c.mu.Unlock()
	if pts := c.observed[2001].Points; len(pts) != 2 || pts[0] != "a" || pts[1] != "b" {
		t.Fatalf("observed points = %v, want sorted [a b]", pts)
	}
	c.dropped = 7
	c.badFrame = 9
	if c.Dropped() != 7 || c.BadFrames() != 9 {
		t.Fatalf("dropped/bad = %d/%d", c.Dropped(), c.BadFrames())
	}
}

// 收发计数是自检命令唯一的「链路还活着」证据：只统计成功写到链路的帧，
// 读失败不计入。
func TestFrameCounters(t *testing.T) {
	c, _, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	l.pushRaw(iec101codec.BuildSingle(true))
	if err := c.resetLink(context.Background()); err != nil {
		t.Fatalf("resetLink: %v", err)
	}
	out, in := c.Frames()
	if out != 1 || in != 1 {
		t.Fatalf("frames = %d/%d, want 1/1", out, in)
	}
}

// ---------------------------------------------------------------------------
// 写命令
// ---------------------------------------------------------------------------

func TestWriteRejectsBadRequest(t *testing.T) {
	c, _, _ := newScriptConn(t, testDevice(1, scriptPoint("cmd", AreaSingleCommand, 4001, model.TypeBool)))
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "cmd", DataType: model.TypeBool,
		Address: model.Address{Kind: model.AddressSymbol, Path: "x"},
		Value:   model.BoolValue(true),
	}})
	wantKind(t, err, driver.ErrAddress)
	if len(res) != 1 || res[0].OK || res[0].Quality != model.QualityAddressError {
		t.Fatalf("result = %+v", res)
	}
}

// 命令的类型无法编码（例如给单点命令配 float 点位）属于点位配置错误，
// 必须在发帧之前失败，并给出 bad 质量码——不能当成一次通信失败。
func TestWriteBuildError(t *testing.T) {
	dev := testDevice(1, scriptPoint("bad", AreaSingleCommand, 4001, model.TypeFloat32))
	c, st, l := newScriptConn(t, dev)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "bad", DataType: model.TypeFloat32, Address: dev.Points[0].Address,
		Value: model.NumValue(model.TypeFloat32, 1),
	}})
	if err == nil {
		t.Fatal("a command that cannot be encoded was accepted")
	}
	if len(res) != 1 || res[0].OK || res[0].Quality != model.QualityBad {
		t.Fatalf("result = %+v, want OK=false quality=bad", res)
	}
	if st.userFrames != 0 {
		t.Fatalf("user frames = %d, want 0 (nothing may reach the bus)", st.userFrames)
	}
	if l.drainCount() != 0 {
		t.Fatal("the link must not be touched before the command is encodable")
	}
}

func TestWriteEnsureLinkFailure(t *testing.T) {
	dev := testDevice(1, scriptPoint("cmd", AreaSingleCommand, 4001, model.TypeBool))
	c, st, _ := newScriptConn(t, dev)
	c.linkOK = false
	c.timeout = 30 * time.Millisecond
	st.silentFixed = true
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "cmd", DataType: model.TypeBool, Address: dev.Points[0].Address,
		Value: model.BoolValue(true),
	}})
	wantKind(t, err, driver.ErrDisconnected)
	if len(res) != 1 || res[0].Quality != model.QualityCommError {
		t.Fatalf("result = %+v", res)
	}
	wantContains(t, err, "链路复位失败")
}

func TestWriteSendFailure(t *testing.T) {
	dev := testDevice(1, scriptPoint("cmd", AreaSingleCommand, 4001, model.TypeBool))
	c, st, _ := newScriptConn(t, dev)
	st.nackUser = true
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "cmd", DataType: model.TypeBool, Address: dev.Points[0].Address,
		Value: model.BoolValue(true),
	}})
	wantKind(t, err, driver.ErrProtocol)
	wantContains(t, err, "下发命令失败")
	if len(res) != 1 || res[0].Quality != model.QualityCommError {
		t.Fatalf("result = %+v", res)
	}
}

// 写命令的确认必须来自**应用层**：链路确认只说明报文到了。装置只回链路
// 确认、不回激活确认时，写必须报超时而不是成功。
func TestWriteWaitsForApplicationConfirm(t *testing.T) {
	dev := testDevice(1, scriptPoint("cmd", AreaSingleCommand, 4001, model.TypeBool))
	c, st, l := newScriptConn(t, dev)
	c.timeout = time.Second   // 让 ctx 先到期，覆盖 ctx.Done 分支
	st.commandReplySet = true // 只回链路确认，没有 ACI
	st.noDataFixed = true
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	res, err := c.Write(ctx, []driver.WriteRequest{{
		PointID: "cmd", DataType: model.TypeBool, Address: dev.Points[0].Address,
		Value: model.BoolValue(true),
	}})
	wantKind(t, err, driver.ErrTimeout)
	if len(res) != 1 || res[0].Quality != model.QualityTimeout {
		t.Fatalf("result = %+v", res)
	}
	// 第 1 级、第 2 级都要试过；空转之间还要有 emptyGap。
	if n := countSent(t, l, 1, func(f iec101codec.Frame) bool {
		return f.Ctrl.Func == iec101codec.FCRequestClass2
	}); n == 0 {
		t.Fatalf("class-2 was never polled (sent = %v)", st.userTypes)
	}
	c.mu.Lock()
	_, cached := c.values["cmd"]
	c.mu.Unlock()
	if cached {
		t.Fatal("a failed command must not seed the cache")
	}
}

// 没有 ctx 截止时间时，等待由设备预算兜底，错误里要写出 IOA 与预算。
func TestWriteTimeoutNamesIOA(t *testing.T) {
	dev := testDevice(1, scriptPoint("cmd", AreaSingleCommand, 4001, model.TypeBool))
	c, st, _ := newScriptConn(t, dev)
	c.timeout = 50 * time.Millisecond
	st.commandReplySet = true
	st.noDataFixed = true
	_, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "cmd", DataType: model.TypeBool, Address: dev.Points[0].Address,
		Value: model.BoolValue(true),
	}})
	wantKind(t, err, driver.ErrTimeout)
	wantContains(t, err, "no activation confirmation for IOA 4001")
}

// 确认可能在第 2 级里（有装置就是这么实现的）。第 1 级没数据时必须去
// 第 2 级找，而不是直接判超时。
func TestWriteFindsConfirmInClass2(t *testing.T) {
	dev := testDevice(1, scriptPoint("cmd", AreaSingleCommand, 4001, model.TypeBool))
	c, st, l := newScriptConn(t, dev)
	st.commandReplySet = true
	st.enqueue2(iec60870.ASDU{TypeID: iec60870.TypeSingleCommand, Cause: iec60870.CauseActivationCon,
		CommonAddr: 1, Objects: []iec60870.Object{{IOA: 4001, Bool: true}}})
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "cmd", DataType: model.TypeBool, Address: dev.Points[0].Address,
		Value: model.BoolValue(true),
	}})
	if err != nil || !res[0].OK {
		t.Fatalf("Write = %+v, %v", res, err)
	}
	if got := c.values["cmd"]; got.q != model.QualityUncertain || !got.value.Bool {
		t.Fatalf("cache after the write = %+v, want the requested value with uncertain quality", got)
	}
	if l.drainCount() == 0 {
		t.Fatal("Write must drain the link before a transaction")
	}
}

func TestWriteClass2LinkError(t *testing.T) {
	dev := testDevice(1, scriptPoint("cmd", AreaSingleCommand, 4001, model.TypeBool))
	c, st, _ := newScriptConn(t, dev)
	c.timeout = 40 * time.Millisecond
	st.commandReplySet = true
	st.dropClass2 = true // 第 1 级 E5，第 2 级无人应答
	_, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "cmd", DataType: model.TypeBool, Address: dev.Points[0].Address,
		Value: model.BoolValue(true),
	}})
	wantKind(t, err, driver.ErrTimeout)
	wantContains(t, err, "等待命令确认时链路出错")
}

// 等待命令确认时，第一级取数本身就是链路故障（不是「没有数据」）：错误
// 必须原样归到 write，并说清是「等待命令确认」阶段出的事——否则运维会去
// 查命令帧，而真正坏的是之后的取数请求。
func TestWriteWaitCommandClass1LinkError(t *testing.T) {
	dev := testDevice(1, scriptPoint("cmd", AreaSingleCommand, 4001, model.TypeBool))
	c, st, _ := newScriptConn(t, dev)
	c.timeout = 40 * time.Millisecond
	st.commandReplySet = true // 只回链路确认；命令回执不下发
	st.dropClass1 = true      // 第 1 级取数无人应答
	_, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "cmd", DataType: model.TypeBool, Address: dev.Points[0].Address,
		Value: model.BoolValue(true),
	}})
	wantKind(t, err, driver.ErrTimeout)
	wantContains(t, err, "等待命令确认时链路出错")
}

// 否定确认的传送原因决定错误种类：装不下的地址与「装置不支持这个类型」
// 是两种完全不同的处置。
func TestNegativeConfirmKinds(t *testing.T) {
	cases := []struct {
		name  string
		cause byte
		want  driver.ErrorKind
	}{
		{"unknown type", iec60870.CauseUnknownType, driver.ErrProtocol},
		{"unknown cause", iec60870.CauseUnknownCause, driver.ErrProtocol},
		{"unknown common address", iec60870.CauseUnknownCommonAddr, driver.ErrAddress},
		{"unknown ioa", iec60870.CauseUnknownIOA, driver.ErrAddress},
		{"other", iec60870.CauseActivationCon, driver.ErrPermission},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := negativeConfirm("rtu", 4001, iec60870.ASDU{Cause: tc.cause, Negative: true})
			wantKind(t, err, tc.want)
			wantContains(t, err, fmt.Sprintf("IOA 4001"))
			wantContains(t, err, iec60870.CauseName(tc.cause))
		})
	}
}

func TestMatchConfirm(t *testing.T) {
	if matchConfirm(nil, 1) != nil {
		t.Fatal("nil ASDU must not match")
	}
	if matchConfirm(&iec60870.ASDU{}, 1) != nil {
		t.Fatal("an ASDU without objects must not match")
	}
	other := &iec60870.ASDU{Objects: []iec60870.Object{{IOA: 2}}}
	if matchConfirm(other, 1) != nil {
		t.Fatal("a different IOA must not match")
	}
	hit := &iec60870.ASDU{Objects: []iec60870.Object{{IOA: 2}, {IOA: 1}}}
	if got := matchConfirm(hit, 1); got != hit {
		t.Fatalf("matchConfirm = %+v, want the same ASDU", got)
	}
}

// ---------------------------------------------------------------------------
// Probe
// ---------------------------------------------------------------------------

func TestProbeClosed(t *testing.T) {
	c, _, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	c.closed = true
	err := c.Probe(context.Background())
	wantKind(t, err, driver.ErrDisconnected)
	wantContains(t, err, "connection closed")
}

func TestProbeStatusFailure(t *testing.T) {
	c, _, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	c.linkOK = false
	l.onWrite = func(l *scriptLink, _ []byte) { l.pushRaw(iec101codec.BuildSingle(false)) }
	err := c.Probe(context.Background())
	wantKind(t, err, driver.ErrProtocol)
	if c.linkOK {
		t.Fatal("a failed probe must not claim the link is established")
	}
}

func TestProbeSuccessSetsLinkOK(t *testing.T) {
	c, _, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	c.linkOK = false
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if !c.linkOK {
		t.Fatal("a successful probe must set linkOK")
	}
}

// ---------------------------------------------------------------------------
// 终止报文、总召唤上限、关闭语义与命令回执
// ---------------------------------------------------------------------------

// 总召唤的「结束」有两种合法承载：类型 100/101 的激活终止，以及类型 70
// 的初始化结束。但**激活确认不是结束**——不少装置把确认放在数据之前，
// 认错了会在第一条数据到达时就收工。
func TestConsumeTermTypes(t *testing.T) {
	c, _, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))

	build := func(a iec60870.ASDU) []byte {
		t.Helper()
		raw, err := iec60870.BuildASDUProfile(a, c.profile)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		return raw
	}

	cases := []struct {
		name string
		a    iec60870.ASDU
		want bool
	}{
		{"station interrogation terminated",
			iec60870.ASDU{TypeID: iec60870.TypeInterrogation, Cause: iec60870.CauseActivationTerm,
				CommonAddr: 1, Objects: []iec60870.Object{{Qualifier: iec60870.QOIStation}}}, true},
		{"counter interrogation terminated",
			iec60870.ASDU{TypeID: iec60870.TypeCounterInterrogation, Cause: iec60870.CauseActivationTerm,
				CommonAddr: 1, Objects: []iec60870.Object{{Qualifier: 5}}}, true},
		{"interrogation confirmed is not the end",
			iec60870.ASDU{TypeID: iec60870.TypeInterrogation, Cause: iec60870.CauseActivationCon,
				CommonAddr: 1, Objects: []iec60870.Object{{Qualifier: iec60870.QOIStation}}}, false},
		{"end of initialization",
			iec60870.ASDU{TypeID: iec60870.TypeEndOfInit, Cause: iec60870.CauseInitialized,
				CommonAddr: 1, Objects: []iec60870.Object{{Qualifier: 0}}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c.giSeen = false
			// 总召唤/电能量召唤属于控制方向，consume 会把它作为回执返回；
			// 初始化结束不是命令，返回 nil。两类都要在这里钉住，终止判定
			// 才不会被「回执即结束」的误读带偏。
			switch tc.a.TypeID {
			case iec60870.TypeEndOfInit:
				if a := c.consume(build(tc.a)); a != nil {
					t.Fatalf("end-of-init is not command feedback: %+v", a)
				}
			default:
				if a := c.consume(build(tc.a)); a == nil {
					t.Fatal("expected the ASDU to be echoed as a command confirmation")
				}
			}
			if c.giSeen != tc.want {
				t.Fatalf("giSeen = %v, want %v", c.giSeen, tc.want)
			}
		})
	}
}

// 总召唤命令发出后必须立刻把数据取回来，而不是留给后面的第 1 级轮询：
// 否则「总召唤」在日志上只是一条命令，实际快照靠常规轮询碰运气。
func TestInterrogateCollectsBeforeReturning(t *testing.T) {
	c, st, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	st.snapshot = []iec60870.ASDU{{
		TypeID: iec60870.TypeMeasuredFloat, Cause: iec60870.CauseInterrogated,
		CommonAddr: 1, Objects: []iec60870.Object{{IOA: 1001, Num: 42.5}},
	}}
	if err := c.interrogate(context.Background()); err != nil {
		t.Fatalf("interrogate: %v", err)
	}
	if got, ok := c.values["p"]; !ok || got.value.Num != 42.5 {
		t.Fatalf("cache after interrogation = %+v, want 42.5", got)
	}
	// 数据帧、终止帧、累计量召唤的空应答各一次。
	st.mu.Lock()
	reqs := st.class1Reqs
	st.mu.Unlock()
	if reqs != 3 {
		t.Fatalf("class-1 requests = %d, want 3", reqs)
	}
}

// 收到终止报文必须立刻停止取数：后面还有数据也不能在同一轮里继续吞，
// 否则装置持续上送时总召唤会一直拖到上限才收手。
func TestInterrogationStopsAtTerm(t *testing.T) {
	c, st, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	st.snapshot = []iec60870.ASDU{{
		TypeID: iec60870.TypeMeasuredFloat, Cause: iec60870.CauseInterrogated,
		CommonAddr: 1, Objects: []iec60870.Object{{IOA: 1001, Num: 1}},
	}}
	if err := c.interrogate(context.Background()); err != nil {
		t.Fatalf("interrogate: %v", err)
	}
	st.mu.Lock()
	reqs := st.class1Reqs
	st.mu.Unlock()
	if reqs != 3 {
		t.Fatalf("class-1 requests = %d, want 3 (data, term, counter-empty)", reqs)
	}
}

// 电能量召唤的终止报文同样要能让循环收手。
func TestCounterInterrogationStopsAtTerm(t *testing.T) {
	c, st, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	st.noGITerm = true
	st.counters = []iec60870.ASDU{{
		TypeID: iec60870.TypeIntegratedTotals, Cause: iec60870.CauseInterrogated,
		CommonAddr: 1, Objects: []iec60870.Object{{IOA: 3001, Uint: 10}},
	}}
	if err := c.interrogate(context.Background()); err != nil {
		t.Fatalf("interrogate: %v", err)
	}
	st.mu.Lock()
	reqs := st.class1Reqs
	st.mu.Unlock()
	if reqs != 3 {
		t.Fatalf("class-1 requests = %d, want 3 (GI-empty, counter data, counter term)", reqs)
	}
}

// 装置一直置访问需求位时，两段召唤都必须停在上限，而不是无限取。
func TestInterrogationRequestCap(t *testing.T) {
	c, st, _ := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	st.alwaysData = true
	st.noGITerm = true // 不补终止报文，只能靠上限收手
	if err := c.interrogate(context.Background()); err != nil {
		t.Fatalf("interrogate: %v", err)
	}
	st.mu.Lock()
	reqs := st.class1Reqs
	st.mu.Unlock()
	// 上限是 512；两段（站召唤 + 电能量）各跑满一次。用字面量断言，
	// 避免「把上限改小」时断言跟着缩水。
	if reqs != 2*512 {
		t.Fatalf("class-1 requests = %d, want %d", reqs, 2*512)
	}
}

// 用户数据帧的链路确认也可能收到固定帧否定确认，判据与单字节一致。
func TestSendUserFixedNackIsBusy(t *testing.T) {
	c, _, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	l.onWrite = func(l *scriptLink, _ []byte) {
		raw, err := iec101codec.BuildFixed(iec101codec.Control{PRM: false, Func: iec101codec.FCNack}, 1, 1)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		l.pushRaw(raw)
	}
	asdu, _ := iec60870.BuildInterrogationProfile(1, iec60870.QOIStation, c.profile)
	_, err := c.sendUser(context.Background(), asdu, "interrogate")
	wantKind(t, err, driver.ErrProtocol)
	wantContains(t, err, "否定确认")
	if !driver.IsRetryable(err) {
		t.Fatalf("busy must be retryable: %v", err)
	}
}

// Reset 失败时 Open 必须把已经建好的链路关掉再返回：否则串口 fd 泄漏，
// 下一次重连会撞上「设备忙」。
func TestOpenResetFailureClosesLink(t *testing.T) {
	dev := devWithLabels(nil, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32))
	opt, err := parseOptions(dev)
	if err != nil {
		t.Fatalf("parseOptions: %v", err)
	}
	l := &scriptLink{}
	st := &fakeStation{l: l, addr: opt.linkAddr, addrSize: opt.linkAddrSize, ca: opt.ca, profile: opt.profile}
	st.silentFixed = true
	l.onWrite = func(l *scriptLink, raw []byte) { st.handle(raw) }

	path := "/dev/ttyUIC-" + strings.ReplaceAll(t.Name(), "/", "_")
	d := NewWithSerial(func(transport.SerialConfig) (transport.Stream, error) { return l, nil })
	_, err = d.Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "iec101",
			Transport: model.Transport{Kind: "serial", Port: path},
			Timeout:   model.Duration(30 * time.Millisecond)},
		Device: dev,
		Log:    slog.New(slog.DiscardHandler),
	})
	wantKind(t, err, driver.ErrTimeout)
	if l.closes != 1 {
		t.Fatalf("link closes = %d, want 1 (the half-built link must be released)", l.closes)
	}
}

// Close 必须把连接标记为关闭并释放链路；第二次 Close 仍然要关闭链路
// （底层 Close 是幂等的），但不能把 closed 再翻回去。
func TestCloseMarksClosedAndClosesLink(t *testing.T) {
	c, _, l := newScriptConn(t, testDevice(1, scriptPoint("p", AreaIOA, 1001, model.TypeFloat32)))
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !c.closed {
		t.Fatal("Close did not mark the connection closed")
	}
	if l.closes != 1 {
		t.Fatalf("link closes = %d, want 1", l.closes)
	}
	_ = c.Close()
	if l.closes != 2 || !c.closed {
		t.Fatalf("second Close: closes = %d, closed = %v", l.closes, c.closed)
	}
}

// 应用层否定确认必须让 Write 失败，质量码按传送原因区分：地址类错误与
// 「装置不支持」是两种不同的处置。
func TestWriteNegativeConfirm(t *testing.T) {
	cases := []struct {
		name  string
		cause byte
		kind  driver.ErrorKind
		q     model.Quality
	}{
		{"unknown ioa", iec60870.CauseUnknownIOA, driver.ErrAddress, model.QualityAddressError},
		{"unknown type", iec60870.CauseUnknownType, driver.ErrProtocol, model.QualityBad},
		{"not permitted", iec60870.CauseActivationCon, driver.ErrPermission, model.QualityBad},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dev := testDevice(1, scriptPoint("cmd", AreaSingleCommand, 4001, model.TypeBool))
			c, st, _ := newScriptConn(t, dev)
			st.commandReplySet = true
			st.commandReply = []iec60870.ASDU{{
				TypeID: iec60870.TypeSingleCommand, Cause: tc.cause, Negative: true,
				CommonAddr: 1, Objects: []iec60870.Object{{IOA: 4001, Bool: true}},
			}}
			res, err := c.Write(context.Background(), []driver.WriteRequest{{
				PointID: "cmd", DataType: model.TypeBool, Address: dev.Points[0].Address,
				Value: model.BoolValue(true),
			}})
			wantKind(t, err, tc.kind)
			if len(res) != 1 || res[0].OK || res[0].Quality != tc.q {
				t.Fatalf("result = %+v, want OK=false quality=%s", res, tc.q)
			}
			c.mu.Lock()
			_, cached := c.values["cmd"]
			c.mu.Unlock()
			if cached {
				t.Fatal("a rejected command must not seed the cache")
			}
		})
	}
}

// 写成功后补缓存只补「没有」或「比命令更旧」的条目：设备在命令发出后
// 立即上送的新值优先，不能被写请求的请求值盖掉。
func TestWriteKeepsNewerCache(t *testing.T) {
	dev := testDevice(1, scriptPoint("cmd", AreaSingleCommand, 4001, model.TypeBool))
	write := func(t *testing.T, c *conn) {
		t.Helper()
		if _, err := c.Write(context.Background(), []driver.WriteRequest{{
			PointID: "cmd", DataType: model.TypeBool, Address: dev.Points[0].Address,
			Value: model.BoolValue(true),
		}}); err != nil {
			t.Fatalf("Write: %v", err)
		}
	}

	t.Run("newer value survives", func(t *testing.T) {
		c, _, _ := newScriptConn(t, dev)
		c.values["cmd"] = cachedValue{value: model.BoolValue(false), q: model.QualityGood, at: time.Now().Add(time.Hour)}
		write(t, c)
		if got := c.values["cmd"]; got.value.Bool || got.q != model.QualityGood {
			t.Fatalf("cache = %+v, want the newer device value preserved", got)
		}
	})

	t.Run("older value is replaced", func(t *testing.T) {
		c, _, _ := newScriptConn(t, dev)
		c.values["cmd"] = cachedValue{value: model.BoolValue(false), q: model.QualityGood, at: time.Now().Add(-time.Hour)}
		write(t, c)
		if got := c.values["cmd"]; !got.value.Bool || got.q != model.QualityUncertain {
			t.Fatalf("cache = %+v, want the requested value with uncertain quality", got)
		}
	})
}
