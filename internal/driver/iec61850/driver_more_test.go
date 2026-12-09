package iec61850

// 本文件补的是 driver_test.go 只走「内置 IED 正常应答」时到不了的分支：
//
//   - 配置拒绝（defaultFC/超时标签/点表）；
//   - 四段握手每一段的异常出口（噪声帧、COTP DR、写失败、deadline 失败、取消）；
//   - roundTrip 的配对与丢弃规则（迟到响应、release、坏封套、无 invokeID）；
//   - 读/写的逐项失败语义（部分成功、链路级短路、可重试短路）；
//   - dataError 的错误码映射、辅助函数的边界。
//
// 手法是一条同步的脚本链路：Write 收到完整 TPKT 帧后由 fakeIED 直接给出
// 应答字节（可拼接多帧注入异常），ReadFull 顺序取用。与真实 TCP 的区别只在
// 「谁产生字节」，帧格式、invokeID 配对、封套层级都走真实 codec。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	ieccodec "uic/internal/codec/iec61850"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

// ---------------------------------------------------------------------------
// 脚本链路
// ---------------------------------------------------------------------------

// scriptTimeout 让「没有更多字节」表现为读超时而不是 EOF：驱动把两者分成
// 可重试的超时与需要重建链路的断链，语义不能混。
type scriptTimeout struct{}

func (scriptTimeout) Error() string { return "script: no data within timeout" }
func (scriptTimeout) Timeout() bool { return true }

type iedLink struct {
	mu       sync.Mutex
	reply    []byte
	pos      int
	writes   [][]byte
	writeErr error
	readErr  error
	// readFailAt > 0 时，第 N 次 ReadFull 起才返回 readErr；0 表示立即失败。
	readFailAt int
	readCalls  int
	// writeFailAt > 0 时，第 N 次写返回 writeErr。
	writeFailAt int
	// deadlineFailAt > 0 时，第 N 次 SetDeadline 返回 deadlineErr。
	deadlineFailAt int
	deadlineErr    error
	deadlines      []time.Time
	closes         int
	respond        func(frame []byte) []byte
	onWrite        func(n int)
	// onDrained 在应答缓冲刚好被读完时调用（用于制造「上一事务完成后取消」）。
	onDrained func()
}

func (l *iedLink) Write(p []byte) error {
	l.mu.Lock()
	l.writes = append(l.writes, append([]byte(nil), p...))
	n := len(l.writes)
	writeErr := l.writeErr
	fail := writeErr != nil && l.writeFailAt > 0 && n >= l.writeFailAt
	l.mu.Unlock()

	hook := l.onWrite
	if hook != nil {
		hook(n)
	}
	if fail {
		return writeErr
	}
	if l.respond != nil {
		rep := l.respond(p)
		l.mu.Lock()
		l.reply, l.pos = rep, 0
		l.mu.Unlock()
	}
	return nil
}

func (l *iedLink) ReadFull(n int) ([]byte, error) {
	l.mu.Lock()
	l.readCalls++
	if l.readErr != nil && (l.readFailAt == 0 || l.readCalls >= l.readFailAt) {
		err := l.readErr
		l.mu.Unlock()
		return nil, err
	}
	if l.pos+n > len(l.reply) {
		l.mu.Unlock()
		return nil, scriptTimeout{}
	}
	out := l.reply[l.pos : l.pos+n]
	l.pos += n
	drained := l.pos == len(l.reply)
	hook := l.onDrained
	l.mu.Unlock()
	if drained && hook != nil {
		hook()
	}
	return out, nil
}

func (l *iedLink) Close() error {
	l.mu.Lock()
	l.closes++
	l.mu.Unlock()
	return nil
}

func (l *iedLink) SetDeadline(t time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.deadlines = append(l.deadlines, t)
	if l.deadlineErr != nil && l.deadlineFailAt > 0 && len(l.deadlines) >= l.deadlineFailAt {
		return l.deadlineErr
	}
	return nil
}

func (l *iedLink) frameCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.writes)
}

// noDeadlineLink 刻意不实现 transport.DeadlineSetter：驱动遇到这类链路应当
// 静默跳过设截止时间，而不是报错。
type noDeadlineLink struct{ inner *iedLink }

func (l noDeadlineLink) Write(p []byte) error           { return l.inner.Write(p) }
func (l noDeadlineLink) ReadFull(n int) ([]byte, error) { return l.inner.ReadFull(n) }
func (l noDeadlineLink) Close() error                   { return l.inner.Close() }

// ---------------------------------------------------------------------------
// 假 IED
// ---------------------------------------------------------------------------

// fakeIED 是脚本从站：按真实的会话/表示/ACSE/MMS 分层组装应答。
type fakeIED struct {
	// 关联握手期注入的整帧噪声（按字节串拼在真实应答之前）。
	preAssoc []byte
	preAC    []byte
	// 非零表示回该 result 的 AARE（拒绝关联）。
	rejectResult int
	rejectDiag   int

	vars        map[string]ieccodec.Data
	readResults []ieccodec.AccessResult
	// readReply 返回**会话层**载荷（不含 COTP/TPKT）；nil 表示不回包。
	readReply func(invoke uint32) []byte
	// readNoise 在真实应答前先发整帧（模拟 DR、非 DT 帧、迟到响应）。
	readNoise    func(invoke uint32) []byte
	dropReads    bool
	writeResults []ieccodec.WriteResult
	writeReply   func(invoke uint32) []byte
	dropWrites   bool
	browseMMS    func(invoke uint32, cursor string) []byte

	// browseReqs 记录每个 getNameList 请求（objectClass/domain/游标都是线级
	// 事实，sim 对它们宽容，真实 IED 不是）。
	browseReqs []ieccodec.GetNameListRequest

	reads   int
	writes  int
	browses int
}

func wrapCOTP(session []byte) []byte { return ieccodec.BuildCOTPData(session) }

func mmsPayload(mms []byte) []byte {
	dt, err := ieccodec.WrapData(mms)
	if err != nil {
		panic(err)
	}
	return dt
}

// mmsFrame 把一个 MMS PDU 变成完整 TPKT 帧（测试里拼噪声时用）。
func mmsFrame(mms []byte) []byte { return wrapCOTP(mmsPayload(mms)) }

func (f *fakeIED) handle(frame []byte) []byte {
	payload, err := ieccodec.ParseTPKT(frame)
	if err != nil || len(payload) < 2 {
		return nil
	}
	switch payload[1] {
	case ieccodec.COTPCR:
		out := append([]byte(nil), f.preAssoc...)
		return append(out, ieccodec.BuildCOTPConfirm(ieccodec.DefaultCOTPOptions(), 1, 1)...)
	case ieccodec.COTPDR:
		return nil
	case ieccodec.COTPDT:
		if len(payload) < 3 {
			return nil
		}
		session := payload[3:]
		spdu, err := ieccodec.ParseSPDU(session)
		if err != nil {
			return nil
		}
		switch spdu.ID {
		case ieccodec.SPDUConnect:
			out := append([]byte(nil), f.preAC...)
			return append(out, wrapCOTP(f.assocReply())...)
		case ieccodec.SPDUDataTransfer:
			return f.request(session)
		case ieccodec.SPDUFinish, ieccodec.SPDUDisconnect:
			rel, err := ieccodec.BuildReleaseResponse()
			if err != nil {
				return nil
			}
			return wrapCOTP(rel)
		}
	}
	return nil
}

func (f *fakeIED) assocReply() []byte {
	if f.rejectResult != 0 {
		aare := ieccodec.BuildAARE(f.rejectResult, f.rejectDiag, nil)
		pres, err := ieccodec.BuildPresentationAccept(aare)
		if err != nil {
			return nil
		}
		sess, err := ieccodec.BuildSessionAccept(ieccodec.DefaultSessionParams(), pres)
		if err != nil {
			return nil
		}
		return sess
	}
	initResp := ieccodec.BuildInitiateResponse(ieccodec.DefaultInitiateRequest())
	aare := ieccodec.BuildAARE(ieccodec.ACSEResultAccepted, 0, initResp)
	pres, err := ieccodec.BuildPresentationAccept(aare)
	if err != nil {
		return nil
	}
	sess, err := ieccodec.BuildSessionAccept(ieccodec.DefaultSessionParams(), pres)
	if err != nil {
		return nil
	}
	return sess
}

func itemKey(n ieccodec.ObjectName) string {
	if n.Kind == "domain" {
		return n.Domain + "$" + n.Item
	}
	return n.Name
}

func (f *fakeIED) request(session []byte) []byte {
	mms, err := ieccodec.UnwrapData(session)
	if err != nil {
		return nil
	}
	tag, err := ieccodec.MMSServiceTag(mms)
	if err != nil {
		return nil
	}
	switch tag {
	case ieccodec.ServiceTagRead:
		invoke, req, err := ieccodec.ParseReadRequest(mms)
		if err != nil {
			return nil
		}
		f.reads++
		if f.dropReads {
			return nil
		}
		var payload []byte
		if f.readReply != nil {
			payload = f.readReply(invoke)
		} else {
			results := f.readResults
			if results == nil {
				results = make([]ieccodec.AccessResult, 0, len(req.Names))
				for _, n := range req.Names {
					if d, ok := f.vars[itemKey(n)]; ok {
						results = append(results, ieccodec.AccessResult{OK: true, Data: d})
					} else {
						results = append(results, ieccodec.AccessResult{Error: ieccodec.DataErrObjectNonExistent})
					}
				}
			}
			payload = mmsPayload(ieccodec.BuildReadResponse(invoke, results))
		}
		var out []byte
		if f.readNoise != nil {
			out = append(out, f.readNoise(invoke)...)
		}
		if payload != nil {
			out = append(out, wrapCOTP(payload)...)
		}
		return out

	case ieccodec.ServiceTagWrite:
		invoke, req, err := ieccodec.ParseWriteRequest(mms)
		if err != nil {
			return nil
		}
		f.writes++
		if f.dropWrites {
			return nil
		}
		var payload []byte
		if f.writeReply != nil {
			payload = f.writeReply(invoke)
		} else {
			results := f.writeResults
			if results == nil {
				results = make([]ieccodec.WriteResult, 0, len(req.Names))
				for i, n := range req.Names {
					if f.vars != nil && i < len(req.Values) {
						f.vars[itemKey(n)] = req.Values[i]
					}
					results = append(results, ieccodec.WriteResult{OK: true})
				}
			}
			payload = mmsPayload(ieccodec.BuildWriteResponse(invoke, results))
		}
		if payload == nil {
			return nil
		}
		return wrapCOTP(payload)

	case ieccodec.ServiceTagGetNameList:
		invoke, req, err := ieccodec.ParseGetNameListRequest(mms)
		if err != nil {
			return nil
		}
		f.browses++
		f.browseReqs = append(f.browseReqs, req)
		var mmsResp []byte
		if f.browseMMS != nil {
			mmsResp = f.browseMMS(invoke, req.ContinueAfter)
		} else {
			mmsResp = ieccodec.ConfirmedResponse(invoke, ieccodec.BuildGetNameListResponse(nil, false))
		}
		return wrapCOTP(mmsPayload(mmsResp))
	}
	return nil
}

// ---------------------------------------------------------------------------
// 夹具
// ---------------------------------------------------------------------------

// openIED 用脚本链路打开连接；dev 可带点位/标签。
func openIED(t *testing.T, f *fakeIED, dev model.Device) (*conn, *iedLink) {
	t.Helper()
	return openIEDLogged(t, f, dev, nil)
}

func openIEDLogged(t *testing.T, f *fakeIED, dev model.Device, log *slog.Logger) (*conn, *iedLink) {
	t.Helper()
	l := &iedLink{respond: f.handle}
	c, err := openWithDialer(t, func(ctx context.Context, addr string, timeout time.Duration) (transport.Stream, error) {
		return l, nil
	}, dev, log)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return c, l
}

func openWithDialer(t *testing.T, dial Dialer, dev model.Device, log *slog.Logger) (*conn, error) {
	t.Helper()
	if dev.ID == "" {
		dev.ID = "ied1"
	}
	if dev.ChannelID == "" {
		dev.ChannelID = "ch"
	}
	c, err := NewWithDialer(dial).Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "iec61850",
			Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:102"},
			Timeout:   model.Duration(2 * time.Second)},
		Device: dev,
		Log:    log,
	})
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { _ = c.Close() })
	cn, ok := c.(*conn)
	if !ok {
		t.Fatalf("conn type = %T", c)
	}
	return cn, nil
}

// scriptConn 直接构造一个「已建链」的连接，跳过 Open 的点表解析；用于单测
// roundTrip/readObject 这些不依赖设备配置的路径。
func scriptConn(f *fakeIED) (*conn, *iedLink) {
	l := &iedLink{respond: f.handle}
	return &conn{
		devID:      "ied1",
		addr:       "127.0.0.1:102",
		timeout:    time.Second,
		link:       l,
		st:         settings{timeout: time.Second},
		byID:       map[string]pointPlan{},
		associated: true,
	}, l
}

func pointRef(id, path string, dt model.DataType) driver.PointRef {
	return driver.PointRef{
		ID:       id,
		Address:  model.Address{Kind: model.AddressSymbol, Path: path},
		DataType: dt,
	}
}

func readSpans(refs ...driver.PointRef) []driver.ReadSpan {
	return []driver.ReadSpan{{ID: "s", Points: refs}}
}

func wantKindT(t *testing.T, err error, want driver.ErrorKind) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error kind %v, got nil", want)
	}
	if got := driver.KindOf(err); got != want {
		t.Fatalf("kind = %v, want %v (err: %v)", got, want, err)
	}
}

// wantOp 钉住错误里的操作名。断链类守卫在各入口各有一份：去掉 Probe/Browse
// 的守卫后 ensure 会以 op="open" 报同一种断链，只有 Op 能把两者分开。
func wantOp(t *testing.T, err error, want string) {
	t.Helper()
	var oe *driver.OpError
	if !errors.As(err, &oe) {
		t.Fatalf("err %v (%T) is not an OpError", err, err)
	}
	if oe.Op != want {
		t.Fatalf("op = %q, want %q (err: %v)", oe.Op, want, err)
	}
}

// ---------------------------------------------------------------------------
// Meta 契约
// ---------------------------------------------------------------------------

// 能力位、寻址集合与表单字段是与平台的接口约定。逐项钉住的意义在于：任何
// 一处被「顺手打开」都会立刻显形——例如把 Browse 声明成 supported，采集侧
// 就会以为可以按需枚举整棵 IED 模型；把 StructTypes 打开会让点表校验放行
// structure/array，而驱动只接受标量叶子。
func TestMetaContract(t *testing.T) {
	m := New().Meta()
	if m.ID != "iec61850" {
		t.Fatalf("id = %q", m.ID)
	}
	if m.Version != "0.1.0" || m.SDKVersion != driver.SDKVersion {
		t.Fatalf("versions = %q/%q", m.Version, m.SDKVersion)
	}
	if m.Name != "IEC 61850 (MMS)" {
		t.Fatalf("name = %q", m.Name)
	}
	if !strings.Contains(m.Description, "MMS") {
		t.Fatalf("description = %q", m.Description)
	}
	if !reflect.DeepEqual(m.Roles, []driver.Role{driver.RoleMaster}) {
		t.Fatalf("roles = %v", m.Roles)
	}
	if !reflect.DeepEqual(m.Transports, []string{"tcp"}) || len(m.TLSTransports) != 0 {
		t.Fatalf("transports = %v tls = %v", m.Transports, m.TLSTransports)
	}
	if !reflect.DeepEqual(m.AddressKinds, []model.AddressKind{model.AddressSymbol}) {
		t.Fatalf("address kinds = %v", m.AddressKinds)
	}
	want := driver.Capabilities{
		Read:        driver.CapSupported,
		Write:       driver.CapSupported,
		Subscribe:   driver.CapUnsupported,
		Browse:      driver.CapUnsupported,
		Discovery:   driver.CapUnsupported,
		MultiRead:   driver.CapSupported,
		BitAccess:   driver.CapUnsupported,
		StructTypes: driver.CapUnsupported,
	}
	if m.Capabilities != want {
		t.Fatalf("capabilities = %+v, want %+v", m.Capabilities, want)
	}

	digest := func(fs []driver.ConfigField) []string {
		out := make([]string, 0, len(fs))
		for _, f := range fs {
			out = append(out, fmt.Sprintf("%s|%s|%t|%s", f.Name, f.Type, f.Required, f.Scope))
		}
		return out
	}
	if got, want := digest(m.ConfigFields), []string{
		"transport.address|string|true|channel",
		"labels.defaultFC|string|false|device",
		"labels.probeObject|string|false|device",
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("config fields = %v, want %v", got, want)
	}
	if got, want := digest(m.PointFields), []string{
		"address.kind|enum|true|point",
		"address.path|string|true|point",
		"dataType|enum|true|point",
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("point fields = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(m.PointFields[0].Enum, []string{"symbol"}) {
		t.Fatalf("address.kind enum = %v", m.PointFields[0].Enum)
	}
	// dataType 只声明平台侧怎么存：线宽由数据对象的 MMS 类型决定，因此
	// uint/int/float 的每一种宽度都在列，唯独没有结构类型。
	wantTypes := []string{"bool", "int8", "int16", "int32", "int64",
		"uint8", "uint16", "uint32", "uint64", "float32", "float64", "string", "bytes"}
	if !reflect.DeepEqual(m.PointFields[2].Enum, wantTypes) {
		t.Fatalf("dataType enum = %v", m.PointFields[2].Enum)
	}
}

// ---------------------------------------------------------------------------
// 配置
// ---------------------------------------------------------------------------

func TestParseSettings(t *testing.T) {
	cases := []struct {
		name    string
		labels  map[string]string
		devTO   time.Duration
		wantTO  time.Duration
		wantFC  string
		wantSub string
	}{
		{name: "defaults", wantTO: 3 * time.Second},
		{name: "device timeout wins", devTO: 2 * time.Second, wantTO: 2 * time.Second},
		{name: "explicit timeout", labels: map[string]string{"timeout": "500ms"}, devTO: 2 * time.Second,
			wantTO: 500 * time.Millisecond},
		{name: "fc upper", labels: map[string]string{"defaultFC": "st"}, wantTO: 3 * time.Second, wantFC: "ST"},
		{name: "bad fc", labels: map[string]string{"defaultFC": "XX"}, wantSub: "not a functional constraint"},
		{name: "bad duration", labels: map[string]string{"timeout": "soon"}, wantSub: "time: invalid duration"},
		{name: "too small", labels: map[string]string{"timeout": "10ms"}, wantSub: "must be within"},
		{name: "too large", labels: map[string]string{"timeout": "31s"}, wantSub: "must be within"},
		{name: "exceeds device", labels: map[string]string{"timeout": "5s"}, devTO: 2 * time.Second,
			wantSub: "exceeds device.timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dev := model.Device{ID: "d", Labels: tc.labels, Timeout: model.Duration(tc.devTO)}
			st, err := parseSettings(driver.OpenConfig{Device: dev})
			if tc.wantSub != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
					t.Fatalf("err = %v, want message %q", err, tc.wantSub)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseSettings: %v", err)
			}
			if st.timeout != tc.wantTO {
				t.Fatalf("timeout = %v, want %v", st.timeout, tc.wantTO)
			}
			if tc.wantFC != "" && st.defaultFC != tc.wantFC {
				t.Fatalf("defaultFC = %q, want %q", st.defaultFC, tc.wantFC)
			}
		})
	}
}

func TestOpenRejectsEmptyAddress(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "iec61850",
			Transport: model.Transport{Kind: "tcp", Address: "  "}},
		Device: model.Device{ID: "ied1", ChannelID: "ch"},
	})
	wantKindT(t, err, driver.ErrUnsupported)
	if !strings.Contains(err.Error(), "invalid transport address") {
		t.Fatalf("err = %v", err)
	}
}

// 设备级参数错误必须在 Open 阶段挡下，而不是等到第一次读写。
func TestOpenRejectsInvalidSettings(t *testing.T) {
	_, err := openWithDialer(t, func(ctx context.Context, addr string, timeout time.Duration) (transport.Stream, error) {
		return &iedLink{}, nil
	}, model.Device{ID: "ied1", ChannelID: "ch",
		Labels: map[string]string{"defaultFC": "BAD"}}, nil)
	wantKindT(t, err, driver.ErrUnsupported)
	if !strings.Contains(err.Error(), "invalid device settings") {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenDialFailure(t *testing.T) {
	sentinel := errors.New("no route")
	_, err := openWithDialer(t, func(ctx context.Context, addr string, timeout time.Duration) (transport.Stream, error) {
		return nil, sentinel
	}, model.Device{ID: "ied1"}, nil)
	wantKindT(t, err, driver.ErrDisconnected)
	if !errors.Is(err, sentinel) {
		t.Fatalf("cause lost: %v", err)
	}
}

func TestOpenPointTableErrors(t *testing.T) {
	symbol := "simpleIO/GGIO1.ST.Ind1.stVal"
	cases := []struct {
		name   string
		points []model.Point
	}{
		{
			name: "non symbol",
			points: []model.Point{{ID: "p", Enabled: true, DataType: model.TypeBool,
				Address: model.Address{Kind: model.AddressRegister, Area: "dt", Offset: 1}}},
		},
		{
			name: "duplicate id",
			points: []model.Point{
				{ID: "dup", Enabled: true, DataType: model.TypeBool,
					Address: model.Address{Kind: model.AddressSymbol, Path: symbol}},
				{ID: "dup", Enabled: true, DataType: model.TypeBool,
					Address: model.Address{Kind: model.AddressSymbol, Path: "simpleIO/GGIO1.ST.Ind2.stVal"}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := openWithDialer(t, func(ctx context.Context, addr string, timeout time.Duration) (transport.Stream, error) {
				return &iedLink{}, nil
			}, model.Device{ID: "ied1", ChannelID: "ch", Points: tc.points}, nil)
			wantKindT(t, err, driver.ErrAddress)
		})
	}
}

// disabled 点位必须在 Open 阶段就消失：它不是「读失败」，而是一张没启用的
// 点表项，采集层不该为它反复重试。
func TestOpenSkipsDisabledPoints(t *testing.T) {
	symbol := func(s string) model.Address {
		return model.Address{Kind: model.AddressSymbol, Path: s}
	}
	dev := model.Device{ID: "ied1", ChannelID: "ch", Points: []model.Point{
		{ID: "a", Enabled: true, DataType: model.TypeBool, Address: symbol("simpleIO/GGIO1.ST.Ind1.stVal")},
		{ID: "b", Enabled: false, DataType: model.TypeBool, Address: symbol("simpleIO/GGIO1.ST.Ind2.stVal")},
		{ID: "c", Enabled: true, DataType: model.TypeBool, Address: symbol("simpleIO/GGIO1.ST.Ind3.stVal")},
	}}
	c, _ := openIED(t, &fakeIED{}, dev)
	if len(c.points) != 2 {
		t.Fatalf("plans = %d, want 2（禁用点位不该进计划）", len(c.points))
	}
	if _, ok := c.byID["b"]; ok {
		t.Fatal("disabled point leaked into byID")
	}
	if _, ok := c.byID["c"]; !ok {
		t.Fatal("enabled point missing from byID")
	}
}

func TestPlanPointRejections(t *testing.T) {
	good := "simpleIO/GGIO1.ST.Ind1.stVal"
	cases := []struct {
		name string
		ref  driver.PointRef
		want string
	}{
		{"non symbol", driver.PointRef{ID: "p", DataType: model.TypeBool,
			Address: model.Address{Kind: model.AddressRegister, Path: good}}, "requires symbol addressing"},
		{"selector", driver.PointRef{ID: "p", DataType: model.TypeBool,
			Address: model.Address{Kind: model.AddressSymbol, Path: good, Selector: "field"}}, "address.selector"},
		{"index", driver.PointRef{ID: "p", DataType: model.TypeBool,
			Address: model.Address{Kind: model.AddressSymbol, Path: good, Index: 1}}, "address.index"},
		{"length", driver.PointRef{ID: "p", DataType: model.TypeBool,
			Address: model.Address{Kind: model.AddressSymbol, Path: good, Length: 4}}, "address.length"},
		{"bogus type", driver.PointRef{ID: "p", DataType: model.DataType("nope"),
			Address: model.Address{Kind: model.AddressSymbol, Path: good}}, "invalid dataType"},
		{"empty type", driver.PointRef{ID: "p", DataType: "",
			Address: model.Address{Kind: model.AddressSymbol, Path: good}}, "invalid dataType"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := planPoint(tc.ref, "")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}

	// 省略 FC 时由 defaultFC 补齐；显式写了 FC 则忽略默认值。
	plan, err := planPoint(pointRef("p", "simpleIO/GGIO1.Ind1.stVal", model.TypeBool), "st")
	if err != nil {
		t.Fatalf("defaultFC fill: %v", err)
	}
	if plan.oref.FC != "ST" {
		t.Fatalf("FC = %q, want ST", plan.oref.FC)
	}
	plan, err = planPoint(pointRef("p", "simpleIO/GGIO1.MX.PhV.mag.f", model.TypeFloat32), "ST")
	if err != nil {
		t.Fatalf("explicit FC: %v", err)
	}
	if plan.oref.FC != "MX" {
		t.Fatalf("FC = %q, want MX（引用里显式的 FC 优先）", plan.oref.FC)
	}
}

// ---------------------------------------------------------------------------
// 关闭 / 关闭后调用
// ---------------------------------------------------------------------------

func TestCloseIsIdempotentAndReleases(t *testing.T) {
	f := &fakeIED{}
	c, l := openIED(t, f, model.Device{ID: "ied1"})
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if !c.associated {
		t.Fatal("probe should associate")
	}
	if err := c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if c.associated {
		t.Fatal("close must clear the association state")
	}
	if l.closes != 1 {
		t.Fatalf("link.Close calls = %d, want 1", l.closes)
	}
	// 第二次关闭必须是 no-op（defer 与显式关闭同时存在是常态）。
	if err := c.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if l.closes != 1 {
		t.Fatalf("link.Close calls after second close = %d, want 1", l.closes)
	}
}

func TestCloseWithoutLink(t *testing.T) {
	c := &conn{devID: "ied1"}
	if err := c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if !c.closed {
		t.Fatal("closed flag not set")
	}
}

func TestClosedConnOperations(t *testing.T) {
	c := &conn{devID: "ied1", closed: true}
	ctx := context.Background()

	if _, err := c.Read(ctx, readSpans(pointRef("p", "simpleIO/GGIO1.ST.Ind1.stVal", model.TypeBool))); err == nil {
		t.Fatal("Read on a closed conn must fail")
	} else {
		wantKindT(t, err, driver.ErrDisconnected)
		wantOp(t, err, "read")
	}
	if _, err := c.Write(ctx, []driver.WriteRequest{{PointID: "p"}}); err == nil {
		t.Fatal("Write on a closed conn must fail")
	} else {
		wantKindT(t, err, driver.ErrDisconnected)
		wantOp(t, err, "write")
	}
	if err := c.Probe(ctx); err == nil {
		t.Fatal("Probe on a closed conn must fail")
	} else {
		wantKindT(t, err, driver.ErrDisconnected)
		wantOp(t, err, "probe")
	}
	if _, err := c.Browse(ctx, "simpleIO"); err == nil {
		t.Fatal("Browse on a closed conn must fail")
	} else {
		wantKindT(t, err, driver.ErrDisconnected)
		wantOp(t, err, "browse")
	}
}

// ---------------------------------------------------------------------------
// Probe
// ---------------------------------------------------------------------------

func TestProbeAssociatesOnly(t *testing.T) {
	f := &fakeIED{}
	c, _ := openIED(t, f, model.Device{ID: "ied1"})
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if f.reads != 0 {
		t.Fatalf("probe reads = %d, want 0（没配探针对象就只建关联）", f.reads)
	}
	if !c.associated {
		t.Fatal("association not established")
	}
}

func TestProbeInvalidObjectIsAssociationOnly(t *testing.T) {
	f := &fakeIED{}
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c, _ := openIEDLogged(t, f, model.Device{ID: "ied1",
		Labels: map[string]string{"probeObject": "not-a-reference"}}, log)
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if f.reads != 0 {
		t.Fatalf("probe reads = %d, want 0（引用非法时不该触网）", f.reads)
	}
	if !strings.Contains(buf.String(), "not a valid reference") {
		t.Fatalf("probe object problem must be logged, got %q", buf.String())
	}
}

func TestProbeReadFailureDegrades(t *testing.T) {
	f := &fakeIED{readResults: []ieccodec.AccessResult{{Error: ieccodec.DataErrAccessDenied}}}
	c, _ := openIED(t, f, model.Device{ID: "ied1",
		Labels: map[string]string{"probeObject": "simpleIO/GGIO1.ST.Ind1.stVal"}})
	// 探针读失败可能是对象名配错，不该把整台 IED 判成离线。
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe must degrade to association-only, got %v", err)
	}
	if f.reads != 1 {
		t.Fatalf("probe reads = %d, want 1", f.reads)
	}
}

func TestProbeRedialsAfterLinkDrop(t *testing.T) {
	f := &fakeIED{}
	var bufs strings.Builder
	l := &iedLink{respond: f.handle}
	calls := 0
	c, err := openWithDialer(t, func(ctx context.Context, addr string, timeout time.Duration) (transport.Stream, error) {
		calls++
		return l, nil
	}, model.Device{ID: "ied1"}, slog.New(slog.NewTextHandler(&bufs, nil)))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if calls != 1 {
		t.Fatalf("dial calls = %d, want 1", calls)
	}
	// 模拟一次非超时读错误后的断链：link 被清空、关联失效。
	c.dropLink()
	if c.link != nil || c.associated {
		t.Fatalf("dropLink left state: link=%v associated=%v", c.link != nil, c.associated)
	}
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe after drop: %v", err)
	}
	if calls != 2 {
		t.Fatalf("dial calls = %d, want 2（必须重新拨号）", calls)
	}
}

func TestBrowseRedialFailure(t *testing.T) {
	f := &fakeIED{}
	l := &iedLink{respond: f.handle}
	calls := 0
	sentinel := errors.New("no route")
	c, err := openWithDialer(t, func(ctx context.Context, addr string, timeout time.Duration) (transport.Stream, error) {
		calls++
		if calls == 1 {
			return l, nil
		}
		return nil, sentinel
	}, model.Device{ID: "ied1"}, nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	c.dropLink()
	_, err = c.Browse(context.Background(), "simpleIO")
	wantKindT(t, err, driver.ErrDisconnected)
	if !errors.Is(err, sentinel) {
		t.Fatalf("cause lost: %v", err)
	}
}

func TestProbeRedialFailure(t *testing.T) {
	f := &fakeIED{}
	l := &iedLink{respond: f.handle}
	calls := 0
	sentinel := errors.New("no route")
	c, err := openWithDialer(t, func(ctx context.Context, addr string, timeout time.Duration) (transport.Stream, error) {
		calls++
		if calls == 1 {
			return l, nil
		}
		return nil, sentinel
	}, model.Device{ID: "ied1"}, nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	c.dropLink()
	err = c.Probe(context.Background())
	wantKindT(t, err, driver.ErrDisconnected)
	if !errors.Is(err, sentinel) {
		t.Fatalf("cause lost: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 关联握手注入
// ---------------------------------------------------------------------------

// TestAssociateHandshakeNoise 噪声不是故障：握手期收到非 CC/非 DT 的帧应当
// 计数后继续等真正的应答，而不是把整次关联判失败。
func TestAssociateHandshakeNoise(t *testing.T) {
	cases := []struct {
		name      string
		f         *fakeIED
		wantKinds []driver.ErrorKind
	}{
		{
			name: "non-CC frame before CC",
			f:    &fakeIED{preAssoc: wrapCOTP([]byte{0x01, 0x02})},
		},
		{
			name: "CC frame during association wait",
			f:    &fakeIED{preAC: ieccodec.BuildCOTPConfirm(ieccodec.DefaultCOTPOptions(), 1, 1)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := openIED(t, tc.f, model.Device{ID: "ied1"})
			if err := c.Probe(context.Background()); err != nil {
				t.Fatalf("probe: %v", err)
			}
			if !c.associated {
				t.Fatal("noise must not abort association")
			}
			if c.badFrames != 1 {
				t.Fatalf("badFrames = %d, want 1", c.badFrames)
			}
		})
	}
}

func TestAssociateDisconnectFrames(t *testing.T) {
	cases := []struct {
		name string
		f    *fakeIED
	}{
		{"during COTP", &fakeIED{preAssoc: ieccodec.BuildCOTPDisconnect(1, 1)}},
		{"during session AC", &fakeIED{preAC: ieccodec.BuildCOTPDisconnect(1, 1)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := openIED(t, tc.f, model.Device{ID: "ied1"})
			err := c.Probe(context.Background())
			wantKindT(t, err, driver.ErrDisconnected)
			if !strings.Contains(err.Error(), "COTP disconnect") {
				t.Fatalf("err = %v", err)
			}
			if c.associated {
				t.Fatal("must not mark associated")
			}
		})
	}
}

func TestAssociateWriteFailure(t *testing.T) {
	cases := []struct {
		name   string
		failAt int
	}{
		{"COTP CR", 1},
		{"session CN", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeIED{}
			c, l := openIED(t, f, model.Device{ID: "ied1"})
			l.writeErr = errors.New("wire write failed")
			l.writeFailAt = tc.failAt
			err := c.Probe(context.Background())
			wantKindT(t, err, driver.ErrDisconnected)
			if !strings.Contains(err.Error(), "tcp write failed") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestAssociateDeadlineFailure(t *testing.T) {
	cases := []struct {
		name   string
		failAt int
	}{
		{"await COTP", 1},
		{"await session", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, l := openIED(t, &fakeIED{}, model.Device{ID: "ied1"})
			l.deadlineErr = errors.New("deadline unsupported")
			l.deadlineFailAt = tc.failAt
			err := c.Probe(context.Background())
			wantKindT(t, err, driver.ErrDisconnected)
			if !strings.Contains(err.Error(), "set deadline") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestAssociateContextCanceled(t *testing.T) {
	t.Run("before COTP confirm", func(t *testing.T) {
		c, _ := openIED(t, &fakeIED{}, model.Device{ID: "ied1"})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := c.Probe(ctx)
		wantKindT(t, err, driver.ErrTimeout)
		if !strings.Contains(err.Error(), "context done") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("before session AC", func(t *testing.T) {
		c, l := openIED(t, &fakeIED{}, model.Device{ID: "ied1"})
		ctx, cancel := context.WithCancel(context.Background())
		l.onWrite = func(n int) {
			if n == 2 { // 第 2 次写是会话 CN
				cancel()
			}
		}
		err := c.Probe(ctx)
		wantKindT(t, err, driver.ErrTimeout)
		if !strings.Contains(err.Error(), "context done") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestAssociateReadFailure(t *testing.T) {
	c, l := openIED(t, &fakeIED{}, model.Device{ID: "ied1"})
	l.readErr = errors.New("wire broke")
	err := c.Probe(context.Background())
	wantKindT(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "tcp read failed") {
		t.Fatalf("err = %v", err)
	}
	if c.link != nil {
		t.Fatal("non-timeout read error must drop the link")
	}
}

// 坏的 TPKT 头（长度字段非法）只丢这一读，不能当成链路故障。
func TestAssociateBadTPKTHeaderIsSkipped(t *testing.T) {
	cc := ieccodec.BuildCOTPConfirm(ieccodec.DefaultCOTPOptions(), 1, 1)
	f := &fakeIED{preAssoc: append([]byte{ieccodec.TPKTVersion, 0, 0, 0}, cc...)}
	c, _ := openIED(t, f, model.Device{ID: "ied1"})
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if c.badFrames != 1 {
		t.Fatalf("badFrames = %d, want 1", c.badFrames)
	}
}

// 关联被临时拒绝：错误分类仍是协议错误（重试无用），但消息必须保留原因。
func TestAssociateTransientRejection(t *testing.T) {
	f := &fakeIED{rejectResult: ieccodec.ACSEResultRejectedTransient, rejectDiag: 2}
	c, _ := openIED(t, f, model.Device{ID: "ied1"})
	samples, err := c.Read(context.Background(), readSpans(pointRef("p", "simpleIO/GGIO1.ST.Ind1.stVal", model.TypeBool)))
	wantKindT(t, err, driver.ErrProtocol)
	if !strings.Contains(err.Error(), "association response:") ||
		!strings.Contains(err.Error(), "transient rejection") ||
		!strings.Contains(err.Error(), "application context not supported") {
		t.Fatalf("err = %v", err)
	}
	if len(samples) != 1 || samples[0].Err == nil {
		t.Fatalf("samples = %+v", samples)
	}
}

// Open 里 conn.timeout 必须来自 parseSettings。少了这一步，协议超时永远
// 停在常量上，设备标签里的 timeout 就只影响标签校验、不影响任何一次等待。
func TestOpenKeepsSettingsTimeout(t *testing.T) {
	c, _ := openIED(t, &fakeIED{}, model.Device{ID: "ied1",
		Labels: map[string]string{"timeout": "500ms"}})
	if c.timeout != 500*time.Millisecond {
		t.Fatalf("conn.timeout = %v, want 500ms", c.timeout)
	}
}

// 点表里配置过 ID 的点位必须直接用 Open 期解析好的计划：byID 命中时不再
// 重新解析地址。把 byID 里的计划换成零值会让对象引用变成 "$"——对端只会
// 回 object-non-existent，读值全部失败。
func TestReadUsesConfiguredPlans(t *testing.T) {
	srv := newSim(t)
	c := openSim(t, srv, func(d *model.Device) {
		d.Points = []model.Point{{
			ID: "health", Enabled: true, DataType: model.TypeInt32,
			Address: model.Address{Kind: model.AddressSymbol, Path: "simpleIO/LLN0.ST.Health"},
		}}
	})
	s := readOne(t, c, ref("health", "simpleIO/LLN0.ST.Health", model.TypeInt32))
	if s.Err != nil {
		t.Fatalf("read configured point: %v", s.Err)
	}
	if n, ok := s.Value.AsFloat(); !ok || n != 1 {
		t.Fatalf("value = %+v, want 1", s.Value)
	}
}

// getNameList 的 objectClass 与 domain 是线级事实。sim 按 domain 直接查表、
// 对 class 宽容；真实 IED 收到 Domain 类会返回整棵 VMD 的域列表。这里在链路
// 层同时钉住「class 必须是被命名变量」与「游标用上一页最后一项推进」。
func TestBrowseRequestShape(t *testing.T) {
	f := &fakeIED{browseMMS: func(invoke uint32, cursor string) []byte {
		if cursor == "" {
			return ieccodec.ConfirmedResponse(invoke,
				ieccodec.BuildGetNameListResponse([]string{"A", "B"}, true))
		}
		return ieccodec.ConfirmedResponse(invoke,
			ieccodec.BuildGetNameListResponse([]string{"C"}, false))
	}}
	c, _ := scriptConn(f)
	got, err := c.Browse(context.Background(), "simpleIO")
	if err != nil {
		t.Fatalf("browse: %v", err)
	}
	if !reflect.DeepEqual(got, []string{"A", "B", "C"}) {
		t.Fatalf("names = %v", got)
	}
	if len(f.browseReqs) != 2 {
		t.Fatalf("getNameList requests = %d, want 2", len(f.browseReqs))
	}
	for i, req := range f.browseReqs {
		if req.Class != ieccodec.ObjectClassNamedVariable {
			t.Fatalf("request %d class = %d, want named-variable (%d)",
				i, req.Class, ieccodec.ObjectClassNamedVariable)
		}
		if req.Domain != "simpleIO" {
			t.Fatalf("request %d domain = %q", i, req.Domain)
		}
	}
	if f.browseReqs[0].ContinueAfter != "" {
		t.Fatalf("first cursor = %q, want empty", f.browseReqs[0].ContinueAfter)
	}
	if f.browseReqs[1].ContinueAfter != "B" {
		t.Fatalf("second cursor = %q, want the last name of page 1 (B)",
			f.browseReqs[1].ContinueAfter)
	}
}

// 数值写必须把平台值折进 codec 的 Value（Num 字段），否则线上写的是 0：
// 请求成功、回执 OK，值却悄悄变成零。
func TestWriteNumericValue(t *testing.T) {
	f := &fakeIED{vars: map[string]ieccodec.Data{}}
	c, _ := scriptConn(f)
	res, err := c.Write(context.Background(), []driver.WriteRequest{
		writeReq("pos", "simpleIO/GGIO1.ST.Str.Pos.stVal", model.TypeInt32,
			model.NumValue(model.TypeInt32, 42)),
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if len(res) != 1 || !res[0].OK {
		t.Fatalf("result = %+v", res)
	}
	got, ok := f.vars["simpleIO$GGIO1$ST$Str$Pos$stVal"]
	if !ok {
		t.Fatalf("IED did not store the variable; vars = %v", f.vars)
	}
	if got.Int != 42 {
		t.Fatalf("wire value = %+v, want integer 42", got)
	}
}

// ---------------------------------------------------------------------------
// roundTrip
// ---------------------------------------------------------------------------

func validReadReq(t *testing.T, id uint32) []byte {
	req, err := ieccodec.BuildReadRequest(id, ieccodec.ReadRequest{
		Names: []ieccodec.ObjectName{ieccodec.DomainObject("simpleIO", "GGIO1$ST$Ind1$stVal")},
	})
	if err != nil {
		t.Fatalf("build read: %v", err)
	}
	return req
}

func TestRoundTripRequestWithoutInvokeID(t *testing.T) {
	c, _ := scriptConn(&fakeIED{})
	_, err := c.roundTrip(context.Background(), "read", []byte{0xDE, 0xAD})
	wantKindT(t, err, driver.ErrProtocol)
	if !strings.Contains(err.Error(), "no invokeID") {
		t.Fatalf("err = %v", err)
	}
}

func TestRoundTripSendFailure(t *testing.T) {
	c, l := scriptConn(&fakeIED{})
	l.writeErr = errors.New("write failed")
	l.writeFailAt = 1
	_, err := c.roundTrip(context.Background(), "read", validReadReq(t, 1))
	wantKindT(t, err, driver.ErrDisconnected)
	if c.link != nil {
		t.Fatal("write failure must drop the link")
	}
}

func TestRoundTripDeadlineFailure(t *testing.T) {
	c, l := scriptConn(&fakeIED{})
	l.deadlineErr = errors.New("no deadlines")
	l.deadlineFailAt = 1
	_, err := c.roundTrip(context.Background(), "read", validReadReq(t, 1))
	wantKindT(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "set deadline") {
		t.Fatalf("err = %v", err)
	}
}

func TestRoundTripContextCanceled(t *testing.T) {
	f := &fakeIED{}
	c, _ := scriptConn(f)
	ctx, cancel := context.WithCancel(context.Background())
	f.readReply = func(uint32) []byte {
		cancel()
		return nil
	}
	_, err := c.roundTrip(ctx, "read", validReadReq(t, 1))
	wantKindT(t, err, driver.ErrTimeout)
	if !strings.Contains(err.Error(), "context done") {
		t.Fatalf("err = %v", err)
	}
}

func TestRoundTripDisconnectFrame(t *testing.T) {
	f := &fakeIED{readNoise: func(uint32) []byte {
		return ieccodec.BuildCOTPDisconnect(1, 1)
	}}
	c, _ := scriptConn(f)
	_, err := c.roundTrip(context.Background(), "read", validReadReq(t, 1))
	wantKindT(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "COTP disconnect") {
		t.Fatalf("err = %v", err)
	}
}

// 迟到响应必须按 invokeID 丢弃：把上一次请求的应答当成本次结果，会把 A 点
// 的值记到 B 点上，且完全看不出异常。
func TestRoundTripDropsLateResponse(t *testing.T) {
	var want []byte
	f := &fakeIED{}
	f.readNoise = func(invoke uint32) []byte {
		// 先回一个 id+1 的同形状应答。
		return mmsFrame(ieccodec.BuildReadResponse(invoke+1, []ieccodec.AccessResult{
			{OK: true, Data: ieccodec.Data{Tag: 0x83, Bool: true}},
		}))
	}
	c, _ := scriptConn(f)
	got, err := c.roundTrip(context.Background(), "read", validReadReq(t, 1))
	if err != nil {
		t.Fatalf("roundTrip: %v", err)
	}
	id, _, err := ieccodec.ConfirmedInvokeID(got)
	if err != nil || id != 1 {
		t.Fatalf("returned response id = %d, err = %v; want 1", id, err)
	}
	_ = want
}

// 坏封套（非 DT 帧、无法解成表示层、没有 invokeID）逐条丢弃后继续等。
func TestRoundTripSkipsBadFrames(t *testing.T) {
	cases := []struct {
		name  string
		noise func(invoke uint32) []byte
	}{
		{"non-DT COTP frame", func(uint32) []byte {
			return ieccodec.BuildCOTPConfirm(ieccodec.DefaultCOTPOptions(), 1, 1)
		}},
		{"unparseable presentation", func(uint32) []byte {
			return wrapCOTP(ieccodec.BuildSessionData([]byte{0x01, 0x02, 0x03}))
		}},
		{"confirmed PDU without invokeID", func(uint32) []byte {
			// 0xA1 是 confirmed-response，但第一个元素不是 INTEGER 的
			// invokeID：ConfirmedInvokeID 必须报错，而不是当成 id=0。
			return mmsFrame([]byte{0xA1, 0x02, 0x05, 0x00})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeIED{readNoise: tc.noise}
			c, _ := scriptConn(f)
			got, err := c.roundTrip(context.Background(), "read", validReadReq(t, 1))
			if err != nil {
				t.Fatalf("roundTrip: %v", err)
			}
			if id, _, err := ieccodec.ConfirmedInvokeID(got); err != nil || id != 1 {
				t.Fatalf("id = %d err = %v", id, err)
			}
			if c.badFrames == 0 {
				t.Fatal("bad frame must be counted")
			}
		})
	}
}

// 对端在事务中释放关联：必须单独分类成断链并清掉 associated，而不是当作
// 一个普通的协议错误继续用这条已失效的关联。
func TestRoundTripRelease(t *testing.T) {
	rel, err := ieccodec.BuildReleaseResponse()
	if err != nil {
		t.Fatalf("build release response: %v", err)
	}
	f := &fakeIED{readReply: func(uint32) []byte { return rel }}
	c, _ := scriptConn(f)
	_, err = c.roundTrip(context.Background(), "read", validReadReq(t, 1))
	wantKindT(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "released the association") {
		t.Fatalf("err = %v", err)
	}
	if c.associated {
		t.Fatal("association must be marked down")
	}
}

func TestRoundTripReadError(t *testing.T) {
	c, l := scriptConn(&fakeIED{})
	l.readErr = errors.New("wire broke")
	_, err := c.roundTrip(context.Background(), "read", validReadReq(t, 1))
	wantKindT(t, err, driver.ErrDisconnected)
	if c.link != nil {
		t.Fatal("read error must drop the link")
	}
}

// ---------------------------------------------------------------------------
// Read 逐项语义
// ---------------------------------------------------------------------------

func TestReadUnknownPointKeepsOthers(t *testing.T) {
	f := &fakeIED{readResults: []ieccodec.AccessResult{
		{OK: true, Data: ieccodec.Data{Tag: 0x83, Bool: true}},
	}}
	c, _ := scriptConn(f)
	// 第一个点是非法引用（不是 symbol），第二个合法。
	bad := driver.PointRef{ID: "bad", Address: model.Address{Kind: model.AddressRegister, Path: "dt:1"},
		DataType: model.TypeUint16}
	good := pointRef("good", "simpleIO/GGIO1.ST.Ind1.stVal", model.TypeBool)
	samples, err := c.Read(context.Background(), readSpans(bad, good))
	if err != nil {
		t.Fatalf("有一点成功就不该向上报错: %v", err)
	}
	if len(samples) != 2 {
		t.Fatalf("samples = %d, want 2", len(samples))
	}
	if samples[0].Err == nil || driver.KindOf(samples[0].Err) != driver.ErrAddress {
		t.Fatalf("bad point = %+v", samples[0])
	}
	if samples[1].Err != nil || !samples[1].Value.Bool {
		t.Fatalf("good point = %+v", samples[1])
	}
	if f.reads != 1 {
		t.Fatalf("reads = %d, want 1（非法引用不该触网）", f.reads)
	}
}

func TestReadAllPointsUnknown(t *testing.T) {
	c, _ := scriptConn(&fakeIED{})
	bad1 := driver.PointRef{ID: "b1", Address: model.Address{Kind: model.AddressRegister, Path: "dt:1"},
		DataType: model.TypeUint16}
	bad2 := driver.PointRef{ID: "b2", Address: model.Address{Kind: model.AddressRegister, Path: "dt:2"},
		DataType: model.TypeUint16}
	_, err := c.Read(context.Background(), readSpans(bad1, bad2))
	wantKindT(t, err, driver.ErrAddress)
}

// ctx 在上一事务完成后被取消：后续点位必须显式标坏（不能从结果里消失），
// 且不再触网。
func TestReadContextCanceledBetweenPoints(t *testing.T) {
	f := &fakeIED{readResults: []ieccodec.AccessResult{
		{OK: true, Data: ieccodec.Data{Tag: 0x83, Bool: true}},
	}}
	c, l := scriptConn(f)
	ctx, cancel := context.WithCancel(context.Background())
	var once sync.Once
	l.onDrained = func() { once.Do(cancel) }
	refs := []driver.PointRef{
		pointRef("a", "simpleIO/GGIO1.ST.Ind1.stVal", model.TypeBool),
		pointRef("b", "simpleIO/GGIO1.ST.Ind2.stVal", model.TypeBool),
	}
	samples, err := c.Read(ctx, readSpans(refs...))
	wantKindT(t, err, driver.ErrTimeout)
	if len(samples) != 2 {
		t.Fatalf("samples = %d, want 2", len(samples))
	}
	if samples[0].Err != nil {
		t.Fatalf("first sample = %+v", samples[0])
	}
	if samples[1].Err == nil || samples[1].Quality != model.QualityTimeout {
		t.Fatalf("later sample must be marked timeout: %+v", samples[1])
	}
	if f.reads != 1 {
		t.Fatalf("reads = %d, want 1（取消后不该再发请求）", f.reads)
	}
}

// 链路级失败短路剩余点位：一轮采集不能被拖成 N 倍超时。
func TestReadLinkFailureShortCircuits(t *testing.T) {
	f := &fakeIED{dropReads: true}
	c, _ := scriptConn(f)
	refs := []driver.PointRef{
		pointRef("a", "simpleIO/GGIO1.ST.Ind1.stVal", model.TypeBool),
		pointRef("b", "simpleIO/GGIO1.ST.Ind2.stVal", model.TypeBool),
		pointRef("c", "simpleIO/GGIO1.ST.Ind3.stVal", model.TypeBool),
	}
	samples, err := c.Read(context.Background(), readSpans(refs...))
	wantKindT(t, err, driver.ErrTimeout)
	if f.reads != 1 {
		t.Fatalf("reads = %d, want 1", f.reads)
	}
	if len(samples) != 3 {
		t.Fatalf("samples = %d, want 3（剩余点位也必须标坏）", len(samples))
	}
	for _, s := range samples {
		if s.Err == nil || s.Quality != model.QualityTimeout {
			t.Fatalf("%s: %+v", s.PointID, s)
		}
	}
}

// 空结果列表在 codec 层就不算一个合法读响应（ParseReadResponse 直接报错），
// 因此驱动里「响应不含结果」那条兜底语句是死代码；这里钉住的是它实际走到的
// classifyMMS 路径。
func TestReadEmptyResults(t *testing.T) {
	f := &fakeIED{readResults: []ieccodec.AccessResult{}}
	c, _ := scriptConn(f)
	samples, err := c.Read(context.Background(), readSpans(
		pointRef("p", "simpleIO/GGIO1.ST.Ind1.stVal", model.TypeBool)))
	wantKindT(t, err, driver.ErrProtocol)
	if !strings.Contains(err.Error(), "unexpected MMS payload") {
		t.Fatalf("err = %v", err)
	}
	if len(samples) != 1 || samples[0].Err == nil {
		t.Fatalf("samples = %+v", samples)
	}
}

// 结构体整体读回来不是标量：必须提示取叶子，而不是判成协议错。
func TestReadNonScalarValue(t *testing.T) {
	f := &fakeIED{readResults: []ieccodec.AccessResult{{
		OK: true,
		Data: ieccodec.Data{Tag: 0xA2, Elements: []ieccodec.Data{
			{Tag: 0x87, Float: 230.5, FloatWidth: 32},
		}},
	}}}
	c, _ := scriptConn(f)
	samples, err := c.Read(context.Background(), readSpans(
		pointRef("totw", "simpleIO/MMXU1.MX.TotW", model.TypeFloat32)))
	wantKindT(t, err, driver.ErrAddress)
	if !strings.Contains(err.Error(), "not a scalar value") {
		t.Fatalf("err = %v", err)
	}
	if samples[0].Quality != model.QualityAddressError {
		t.Fatalf("quality = %v", samples[0].Quality)
	}
}

func TestReadDataErrorClassification(t *testing.T) {
	cases := []struct {
		name      string
		code      uint8
		wantKind  driver.ErrorKind
		retryable bool
	}{
		{"object invalidated", ieccodec.DataErrObjectInvalidated, driver.ErrProtocol, false},
		{"hardware fault", ieccodec.DataErrHardwareFault, driver.ErrProtocol, true},
		{"temporarily unavailable", ieccodec.DataErrTemporarilyUnavail, driver.ErrProtocol, true},
		{"access denied", ieccodec.DataErrAccessDenied, driver.ErrPermission, false},
		{"object undefined", ieccodec.DataErrObjectUndefined, driver.ErrAddress, false},
		{"invalid address", ieccodec.DataErrInvalidAddress, driver.ErrAddress, false},
		{"type unsupported", ieccodec.DataErrTypeUnsupported, driver.ErrAddress, false},
		{"object non-existent", ieccodec.DataErrObjectNonExistent, driver.ErrAddress, false},
		{"object value invalid", ieccodec.DataErrObjectValueInvalid, driver.ErrProtocol, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeIED{readResults: []ieccodec.AccessResult{{Error: tc.code}}}
			c, _ := scriptConn(f)
			_, err := c.Read(context.Background(), readSpans(
				pointRef("p", "simpleIO/GGIO1.ST.Ind1.stVal", model.TypeBool)))
			wantKindT(t, err, tc.wantKind)
			if got := driver.IsRetryable(err); got != tc.retryable {
				t.Fatalf("retryable = %v, want %v (err: %v)", got, tc.retryable, err)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Write 逐项语义
// ---------------------------------------------------------------------------

func writeReq(id, path string, dt model.DataType, v model.Value) driver.WriteRequest {
	return driver.WriteRequest{
		PointID:  id,
		Address:  model.Address{Kind: model.AddressSymbol, Path: path},
		DataType: dt,
		Value:    v,
	}
}

func TestWriteInvalidPoint(t *testing.T) {
	c, _ := scriptConn(&fakeIED{})
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "p",
		Address:  model.Address{Kind: model.AddressRegister, Area: "dt", Offset: 1},
		DataType: model.TypeUint16,
	}})
	wantKindT(t, err, driver.ErrAddress)
	if len(res) != 1 || res[0].OK || res[0].Err == nil {
		t.Fatalf("results = %+v", res)
	}
	if res[0].Quality != model.QualityAddressError {
		t.Fatalf("quality = %v", res[0].Quality)
	}
}

func TestWriteAssociationFailure(t *testing.T) {
	f := &fakeIED{rejectResult: ieccodec.ACSEResultRejectedPermanent, rejectDiag: 1}
	c, _ := openIED(t, f, model.Device{ID: "ied1"})
	_, err := c.Write(context.Background(), []driver.WriteRequest{
		writeReq("p", "simpleIO/GGIO1.CO.SPCs.stVal", model.TypeBool, model.BoolValue(true)),
	})
	wantKindT(t, err, driver.ErrProtocol)
}

func TestWriteUnencodableValue(t *testing.T) {
	c, _ := scriptConn(&fakeIED{})
	_, err := c.Write(context.Background(), []driver.WriteRequest{
		writeReq("p", "simpleIO/GGIO1.CO.SPCs.stVal", model.TypeBool,
			model.Value{Type: model.DataType("bogus")}),
	})
	wantKindT(t, err, driver.ErrAddress)
	if !strings.Contains(err.Error(), "cannot be encoded for this object") {
		t.Fatalf("err = %v", err)
	}
}

func TestWriteTimeoutMentionsCommit(t *testing.T) {
	f := &fakeIED{dropWrites: true}
	c, _ := scriptConn(f)
	_, err := c.Write(context.Background(), []driver.WriteRequest{
		writeReq("p", "simpleIO/GGIO1.CO.SPCs.stVal", model.TypeBool, model.BoolValue(true)),
	})
	wantKindT(t, err, driver.ErrTimeout)
	if !strings.Contains(err.Error(), "may not have committed") {
		t.Fatalf("写超时必须提示「可能未落盘」: %v", err)
	}
}

func TestWriteLinkFailure(t *testing.T) {
	c, l := scriptConn(&fakeIED{})
	l.readErr = errors.New("wire broke")
	_, err := c.Write(context.Background(), []driver.WriteRequest{
		writeReq("p", "simpleIO/GGIO1.CO.SPCs.stVal", model.TypeBool, model.BoolValue(true)),
	})
	wantKindT(t, err, driver.ErrDisconnected)
	if c.link != nil {
		t.Fatal("link must be dropped")
	}
}

func TestWriteResponseParseError(t *testing.T) {
	f := &fakeIED{writeReply: func(invoke uint32) []byte {
		return mmsPayload(ieccodec.BuildReadResponse(invoke, nil))
	}}
	c, _ := scriptConn(f)
	_, err := c.Write(context.Background(), []driver.WriteRequest{
		writeReq("p", "simpleIO/GGIO1.CO.SPCs.stVal", model.TypeBool, model.BoolValue(true)),
	})
	if err == nil {
		t.Fatal("expected an error for a non-write response")
	}
	if len(err.Error()) == 0 {
		t.Fatal("error must carry a message")
	}
}

func TestWriteEmptyResults(t *testing.T) {
	f := &fakeIED{writeResults: []ieccodec.WriteResult{}}
	c, _ := scriptConn(f)
	_, err := c.Write(context.Background(), []driver.WriteRequest{
		writeReq("p", "simpleIO/GGIO1.CO.SPCs.stVal", model.TypeBool, model.BoolValue(true)),
	})
	wantKindT(t, err, driver.ErrProtocol)
	if !strings.Contains(err.Error(), "no result") {
		t.Fatalf("err = %v", err)
	}
}

// 可重试错误短路剩余请求：后面的写根本不会发出去，必须逐项标记同一个错误，
// 而不是从结果里消失（否则采集层会以为它们成功了）。
func TestWriteRetryableShortCircuits(t *testing.T) {
	f := &fakeIED{dropWrites: true}
	c, _ := scriptConn(f)
	reqs := []driver.WriteRequest{
		writeReq("a", "simpleIO/GGIO1.CO.SPCs.stVal", model.TypeBool, model.BoolValue(true)),
		writeReq("b", "simpleIO/GGIO1.CO.SPCs.stVal", model.TypeBool, model.BoolValue(false)),
	}
	res, err := c.Write(context.Background(), reqs)
	wantKindT(t, err, driver.ErrTimeout)
	if f.writes != 1 {
		t.Fatalf("wire writes = %d, want 1", f.writes)
	}
	if len(res) != 2 {
		t.Fatalf("results = %d, want 2", len(res))
	}
	if res[1].PointID != "b" || res[1].Err == nil || res[1].Quality != model.QualityTimeout {
		t.Fatalf("short-circuited result = %+v", res[1])
	}
}

func TestWriteDataErrorClassification(t *testing.T) {
	f := &fakeIED{writeResults: []ieccodec.WriteResult{{Error: ieccodec.DataErrAccessDenied}}}
	c, _ := scriptConn(f)
	res, err := c.Write(context.Background(), []driver.WriteRequest{
		writeReq("p", "simpleIO/GGIO1.CO.SPCs.stVal", model.TypeBool, model.BoolValue(true)),
	})
	wantKindT(t, err, driver.ErrPermission)
	if res[0].Quality != model.QualityBad {
		t.Fatalf("quality = %v", res[0].Quality)
	}
}

// ---------------------------------------------------------------------------
// 模型浏览
// ---------------------------------------------------------------------------

func TestListNamesRoundTripFailure(t *testing.T) {
	c, l := scriptConn(&fakeIED{})
	l.readErr = errors.New("wire broke")
	_, err := c.Browse(context.Background(), "simpleIO")
	wantKindT(t, err, driver.ErrDisconnected)
}

func TestListNamesParseFailure(t *testing.T) {
	f := &fakeIED{browseMMS: func(invoke uint32, cursor string) []byte {
		// 回一个读响应：服务标签不对，必须归为协议错误。
		return ieccodec.BuildReadResponse(invoke, nil)
	}}
	c, _ := scriptConn(f)
	_, err := c.Browse(context.Background(), "simpleIO")
	wantKindT(t, err, driver.ErrProtocol)
	if !strings.Contains(err.Error(), "unexpected MMS payload") {
		t.Fatalf("err = %v", err)
	}
}

// 对端说「还有」却回空页：游标无从推进，必须就地收尾而不是空转。
func TestListNamesEmptyPageWithMore(t *testing.T) {
	f := &fakeIED{browseMMS: func(invoke uint32, cursor string) []byte {
		return ieccodec.ConfirmedResponse(invoke, ieccodec.BuildGetNameListResponse(nil, true))
	}}
	c, _ := scriptConn(f)
	got, err := c.Browse(context.Background(), "simpleIO")
	if err != nil {
		t.Fatalf("browse: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("names = %v, want empty", got)
	}
	if f.browses != 1 {
		t.Fatalf("pages = %d, want 1", f.browses)
	}
}

// 永远说「还有」且游标不前进的畸形对端：必须有页数上限，否则自检命令死循环。
func TestListNamesPageLimit(t *testing.T) {
	f := &fakeIED{browseMMS: func(invoke uint32, cursor string) []byte {
		return ieccodec.ConfirmedResponse(invoke, ieccodec.BuildGetNameListResponse([]string{"A"}, true))
	}}
	c, _ := scriptConn(f)
	_, err := c.Browse(context.Background(), "simpleIO")
	wantKindT(t, err, driver.ErrProtocol)
	if !strings.Contains(err.Error(), "did not terminate") {
		t.Fatalf("err = %v", err)
	}
	if f.browses != maxBrowsePages {
		t.Fatalf("pages = %d, want %d", f.browses, maxBrowsePages)
	}
}

// 包级 Browse 是自检入口：独立建链、用完即关，与采集路径无关。
func TestPackageBrowse(t *testing.T) {
	srv := newSim(t)
	cfg := driver.OpenConfig{
		Channel: testChannel(srv.Addr()),
		Device:  model.Device{ID: "ied1", ChannelID: "ch"},
	}
	got, err := Browse(context.Background(), cfg, "simpleIO")
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	want := itemNames(srv.Names(), "simpleIO")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("names = %v, want %v", got, want)
	}
	if srv.ReadCount() != 0 {
		t.Fatalf("read count = %d, want 0（浏览不该走读）", srv.ReadCount())
	}
	if srv.AssocCount() < 1 {
		t.Fatalf("assoc count = %d, want >= 1", srv.AssocCount())
	}
}

func TestPackageBrowseOpenError(t *testing.T) {
	_, err := Browse(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "iec61850",
			Transport: model.Transport{Kind: "rtu", Address: "/dev/ttyS0"}},
		Device: model.Device{ID: "ied1", ChannelID: "ch"},
	}, "simpleIO")
	wantKindT(t, err, driver.ErrUnsupported)
}

// ---------------------------------------------------------------------------
// 辅助函数
// ---------------------------------------------------------------------------

func TestDeadlinePrefersEarlierContext(t *testing.T) {
	c := &conn{timeout: 10 * time.Second}
	dl := time.Now().Add(time.Millisecond)
	ctx, cancel := context.WithDeadline(context.Background(), dl)
	defer cancel()
	if got := c.deadline(ctx); !got.Equal(dl) {
		t.Fatalf("deadline = %v, want the earlier ctx deadline %v", got, dl)
	}
	if got := c.deadline(context.Background()); got.Sub(time.Now()) > 11*time.Second {
		t.Fatalf("deadline without ctx = %v, want now+10s", got)
	}
}

func TestSetDeadlineSkipsNonSetter(t *testing.T) {
	c := &conn{link: noDeadlineLink{inner: &iedLink{}}}
	if err := c.setDeadline(time.Now()); err != nil {
		t.Fatalf("setDeadline on a non-setter = %v, want nil", err)
	}
}

func TestDropLinkIsIdempotent(t *testing.T) {
	c := &conn{}
	c.dropLink() // 没有链路时不能 panic
	if c.link != nil {
		t.Fatal("link should stay nil")
	}
	l := &iedLink{}
	c.link = l
	c.associated = true
	c.dropLink()
	if c.link != nil || c.associated {
		t.Fatalf("dropLink left link=%v associated=%v", c.link != nil, c.associated)
	}
	if l.closes != 1 {
		t.Fatalf("closes = %d, want 1", l.closes)
	}
}

func TestEnsureClosed(t *testing.T) {
	c := &conn{devID: "ied1", closed: true}
	err := c.ensure(context.Background())
	wantKindT(t, err, driver.ErrDisconnected)
}

func TestSendRawWithoutLink(t *testing.T) {
	c := &conn{devID: "ied1"}
	err := c.sendRaw(ieccodec.COTPConnect(), "associate")
	wantKindT(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "link is down") {
		t.Fatalf("err = %v", err)
	}
}

// 会话 AC 的读失败：CC 已经读到，错误必须落在第二个等待循环里。
func TestAssociateSessionReadFailure(t *testing.T) {
	c, l := openIED(t, &fakeIED{}, model.Device{ID: "ied1"})
	l.onWrite = func(n int) {
		if n == 2 {
			l.readErr = errors.New("wire broke")
			l.readFailAt = 3 // CC 已经用掉两次 ReadFull
		}
	}
	err := c.Probe(context.Background())
	wantKindT(t, err, driver.ErrDisconnected)
	if !strings.Contains(err.Error(), "tcp read failed") {
		t.Fatalf("err = %v", err)
	}
}

func TestReadFrameWithoutLink(t *testing.T) {
	c := &conn{devID: "ied1"}
	_, err := c.readFrame(context.Background(), "read")
	wantKindT(t, err, driver.ErrDisconnected)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = c.readFrame(ctx, "read")
	wantKindT(t, err, driver.ErrTimeout)
}

func TestReadFrameBodyFailures(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		l := &iedLink{reply: []byte{ieccodec.TPKTVersion, 0, 0, 16, 1, 2, 3, 4}}
		c := &conn{devID: "ied1", link: l}
		_, err := c.readFrame(context.Background(), "read")
		wantKindT(t, err, driver.ErrTimeout)
		if c.link == nil {
			t.Fatal("a timeout must keep the link")
		}
	})
	t.Run("read error", func(t *testing.T) {
		l := &iedLink{
			reply:      ieccodec.BuildCOTPConfirm(ieccodec.DefaultCOTPOptions(), 1, 1),
			readErr:    errors.New("wire broke"),
			readFailAt: 2, // 头读成功、体读失败
		}
		c := &conn{devID: "ied1", link: l}
		_, err := c.readFrame(context.Background(), "read")
		wantKindT(t, err, driver.ErrDisconnected)
		if c.link != nil {
			t.Fatal("non-timeout read error must drop the link")
		}
	})
}

func TestIsCOTPDisconnectFrame(t *testing.T) {
	if !isCOTPDisconnectFrame(ieccodec.BuildCOTPDisconnect(1, 1)) {
		t.Fatal("a DR frame must be recognized")
	}
	if isCOTPDisconnectFrame(ieccodec.BuildCOTPConfirm(ieccodec.DefaultCOTPOptions(), 1, 1)) {
		t.Fatal("a CC frame is not a DR")
	}
	if isCOTPDisconnectFrame([]byte{0x03, 0x00, 0x00}) {
		t.Fatal("a malformed frame is not a DR")
	}
}

func TestIsTimeoutHelper(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"script timeout", scriptTimeout{}, true},
		{"deadline exceeded", context.DeadlineExceeded, true},
		{"canceled", context.Canceled, true},
		{"wrapped", &wrappedTimeout{scriptTimeout{}}, true},
		{"plain", errors.New("boom"), false},
	}
	for _, tc := range cases {
		if got := isTimeout(tc.err); got != tc.want {
			t.Errorf("%s: isTimeout = %v, want %v", tc.name, got, tc.want)
		}
	}
}

type wrappedTimeout struct{ inner error }

func (w *wrappedTimeout) Error() string { return "wrapped: " + w.inner.Error() }
func (w *wrappedTimeout) Unwrap() error { return w.inner }
func (w *wrappedTimeout) Timeout() bool { return true }

func TestQualityForKind(t *testing.T) {
	cases := []struct {
		kind driver.ErrorKind
		want model.Quality
	}{
		{driver.ErrTimeout, model.QualityTimeout},
		{driver.ErrDisconnected, model.QualityCommError},
		{driver.ErrAddress, model.QualityAddressError},
		{driver.ErrProtocol, model.QualityBad},
		{driver.ErrPermission, model.QualityBad},
	}
	for _, tc := range cases {
		if got := qualityFor(tc.kind); got != tc.want {
			t.Errorf("qualityFor(%v) = %v, want %v", tc.kind, got, tc.want)
		}
	}
}

func TestToModelValue(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want model.Value
	}{
		{"bool", true, model.BoolValue(true)},
		{"string", "hello", model.TextValue(model.TypeString, "hello")},
		{"bytes", []byte{1, 2}, model.BytesValue([]byte{1, 2})},
		{"int", int64(42), model.NumValue(model.TypeInt64, 42)},
		{"float", float64(1.5), model.NumValue(model.TypeFloat64, 1.5)},
		{"default", int32(7), model.TextValue(model.TypeString, "7")},
	}
	for _, tc := range cases {
		if got := toModelValue(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: toModelValue = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestHostPort(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"", "", true},
		{"   ", "", true},
		{"192.168.1.10", "192.168.1.10:102", false},
		{"192.168.1.10:102", "192.168.1.10:102", false},
		{"ied.local", "ied.local:102", false},
		{"::1", "[::1]:102", false},
		{"[::1]:102", "[::1]:102", false},
	}
	for _, tc := range cases {
		got, err := hostPort(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%q: expected an error", tc.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%q: hostPort = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestErrSampleAndWriteFail(t *testing.T) {
	e := driver.E(driver.ErrTimeout, "read", "d", "timed out", true, nil)
	s := errSample("p", e)
	if s.PointID != "p" || s.Quality != model.QualityTimeout || !errors.Is(s.Err, e) {
		t.Fatalf("errSample = %+v", s)
	}
	w := writeFail(driver.WriteRequest{PointID: "p"}, driver.E(driver.ErrAddress, "write", "d", "bad", false, nil))
	if w.PointID != "p" || w.Quality != model.QualityAddressError || w.Err == nil {
		t.Fatalf("writeFail = %+v", w)
	}
}
