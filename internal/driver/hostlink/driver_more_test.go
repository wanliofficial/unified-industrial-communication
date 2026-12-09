package hostlink

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	finscodec "uic/internal/codec/fins"
	hlcodec "uic/internal/codec/hostlink"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
	"uic/internal/transport/serialport"

	hostlinksim "uic/internal/sim/hostlink"
)

// 本文件补 driver_test.go 未覆盖的 Driver 入口（New/NewWithSerial/Meta/Open）
// 与 transactor 的边缘分支：gap 静默期间的取消/等待、写失败、收帧错误的各类
// 分类、截止时间兜底。真 I/O 走「真 TCP + 内置 sim/hostlink」回环。

// ---------------------------------------------------------------------------
// Driver 入口
// ---------------------------------------------------------------------------

func TestNewAndMeta(t *testing.T) {
	if d := New(); d == nil || d.serial != nil {
		t.Fatalf("New 应返回使用真实串口的驱动: %+v", d)
	}
	op := func(transport.SerialConfig) (transport.Stream, error) { return nil, nil }
	if d := NewWithSerial(op); d == nil || d.serial == nil {
		t.Fatal("NewWithSerial 应保留注入的串口打开器")
	}

	m := New().Meta()
	if m.ID != "hostlink" || m.SDKVersion != driver.SDKVersion {
		t.Fatalf("Meta = %q/%q", m.ID, m.SDKVersion)
	}
	if len(m.Roles) != 1 || m.Roles[0] != driver.RoleMaster {
		t.Fatalf("Roles = %v", m.Roles)
	}
	wantTr := map[string]bool{"serial": false, "tcp": false}
	for _, tr := range m.Transports {
		if _, ok := wantTr[tr]; ok {
			wantTr[tr] = true
		}
	}
	for tr, seen := range wantTr {
		if !seen {
			t.Fatalf("Transports 缺 %q: %v", tr, m.Transports)
		}
	}
	if m.Capabilities.Read != driver.CapSupported || m.Capabilities.Write != driver.CapSupported {
		t.Fatalf("Capabilities = %+v", m.Capabilities)
	}
	if m.Accepts(model.AddressRegister) == false {
		t.Fatal("AddressKinds 必须含 register")
	}
	// 串口出厂参数必须写在 Meta 里（9600-7-E-2），否则每个点表都要抄一遍。
	var baud, dataBits, stopBits int
	var parity string
	for _, f := range m.ConfigFields {
		switch f.Name {
		case "transport.baud":
			baud = f.Default.(int)
		case "transport.dataBits":
			dataBits = f.Default.(int)
		case "transport.parity":
			parity = f.Default.(string)
		case "transport.stopBits":
			stopBits = f.Default.(int)
		}
	}
	if baud != 9600 || dataBits != 7 || parity != "even" || stopBits != 2 {
		t.Fatalf("串口出厂缺省 = %d-%d-%s-%d, want 9600-7-even-2", baud, dataBits, parity, stopBits)
	}
}

// TestOpenWithSimTCP 走完整 Open 建链，并用 finscore 连接读写回环。
func TestOpenWithSimTCP(t *testing.T) {
	srv, err := hostlinksim.NewServer("127.0.0.1:0", 1)
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.SetWord("dm", 0, 0x1234)

	ch := model.Channel{ID: "ch", Protocol: "hostlink",
		Transport: model.Transport{Kind: "tcp", Address: srv.Addr()},
		Timeout:   model.Duration(2 * time.Second)}
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device: model.Device{ID: "plc", ChannelID: ch.ID, UnitID: 1, Enabled: true,
			Labels: map[string]string{"options": "gap=1ms,wait=1"}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID:       "dm0",
		Address:  model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeUint16, Length: 1}}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 1 || uint32(got[0].Value.Num) != 0x1234 {
		t.Fatalf("读回 = %+v", got)
	}
}

func TestOpenRejectsBadUnitAndOptions(t *testing.T) {
	// 单元号越界：在拨号前就报错。
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"}},
		Device:  model.Device{ID: "plc", UnitID: 99}})
	if err == nil || driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("单元号越界: %v", err)
	}
	// options 非法：同样在拨号前报错。
	_, err = New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"}},
		Device:  model.Device{ID: "plc", Labels: map[string]string{"options": "junk=1"}}})
	if err == nil || driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("options 非法: %v", err)
	}
	// 不支持的传输。
	_, err = New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Kind: "udp"}},
		Device:  model.Device{ID: "plc"}})
	if err == nil || driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("不支持传输: %v", err)
	}
}

// TestOpenUsesInjectedSerial 注入串口打开器必须真正用于建链。
func TestOpenUsesInjectedSerial(t *testing.T) {
	sentinel := errors.New("serial sentinel")
	op := func(transport.SerialConfig) (transport.Stream, error) { return nil, sentinel }
	_, err := NewWithSerial(op).Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "hostlink",
			Transport: model.Transport{Kind: "serial", Port: "/dev/uic-nonexistent"}},
		Device: model.Device{ID: "plc", ChannelID: "ch", Enabled: true}})
	if err == nil || !stringsContains(err.Error(), "serial sentinel") {
		t.Fatalf("应使用注入串口并回传其错误: %v", err)
	}
	if driver.KindOf(err) != driver.ErrDisconnected || !driver.IsRetryable(err) {
		t.Fatalf("打开串口失败应为可重试的断链: %v", err)
	}
}

// ---------------------------------------------------------------------------
// transactor：编码错误、gap 分支、写失败
// ---------------------------------------------------------------------------

// TestRoundTripRejectsShortFINSFrame 请求短于最小 FINS 帧时，组信封必须报错。
func TestRoundTripRejectsShortFINSFrame(t *testing.T) {
	tr := newTransactor(&memLink{})
	_, err := tr.RoundTrip(context.Background(), make([]byte, 10))
	if err == nil || driver.KindOf(err) != driver.ErrInternal {
		t.Fatalf("短帧应报 ErrInternal: %v", err)
	}
}

// TestRoundTripRejectsOversizeText 正文超上限时，组帧必须报错而不是发出去。
func TestRoundTripRejectsOversizeText(t *testing.T) {
	tr := newTransactor(&memLink{})
	frame := make([]byte, 12+600) // 600 字节正文 = 1200 字符 > MaxTextChars(1080)
	_, err := tr.RoundTrip(context.Background(), frame)
	if err == nil || driver.KindOf(err) != driver.ErrInternal {
		t.Fatalf("超长正文应报 ErrInternal: %v", err)
	}
	if !stringsContains(err.Error(), "exceeds") {
		t.Fatalf("错误应来自组帧校验: %v", err)
	}
}

// TestRoundTripGapRespectsCancel gap>0 时，静默期间取消必须立刻返回超时。
func TestRoundTripGapRespectsCancel(t *testing.T) {
	l := &memLink{}
	l.addFrame(goodReply(1, 1))
	tr := newTransactor(l)
	tr.gap = time.Hour // 保证取消发生在静默期间

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h := tr.Header()
	frame, _ := finscodec.BuildMemoryRead(h, finscodec.WordAccess(finscodec.Area{Key: "dm", Word: 0x82}), 0, 0, 1)
	_, err := tr.RoundTrip(ctx, frame)
	if err == nil || driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("gap 期间取消应为超时: %v", err)
	}
	if !stringsContains(err.Error(), "context done") {
		t.Fatalf("错误应说明 context done: %v", err)
	}
	if len(l.wrote) != 0 {
		t.Fatalf("取消后不应发出任何帧: %d", len(l.wrote))
	}
}

// TestRoundTripGapWaitsThenSends gap>0 且未取消时，静默结束再发。
func TestRoundTripGapWaitsThenSends(t *testing.T) {
	l := &memLink{}
	l.addFrame(goodReply(1, 0x0102))
	tr := newTransactor(l)
	tr.gap = time.Millisecond

	resp, err := readFrame(t, tr)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if len(resp.Data) != 2 || resp.Data[1] != 0x02 {
		t.Fatalf("data = % x", resp.Data)
	}
	if len(l.wrote) != 1 {
		t.Fatalf("wrote %d frames", len(l.wrote))
	}
}

// failWriteLink 让写入失败，用于覆盖写路径的断链分类。
type failWriteLink struct {
	sentinel error
}

func (f *failWriteLink) Write([]byte) error           { return f.sentinel }
func (f *failWriteLink) ReadFull(int) ([]byte, error) { return nil, errors.New("unexpected read") }
func (f *failWriteLink) Close() error                 { return nil }
func (f *failWriteLink) SetDeadline(time.Time) error  { return nil }
func (f *failWriteLink) Drain() error                 { return nil }
func (f *failWriteLink) Lock()                        {}
func (f *failWriteLink) Unlock()                      {}

func TestRoundTripWriteFailureIsRetryable(t *testing.T) {
	sentinel := errors.New("broken pipe")
	tr := newTransactor(nil)
	tr.link = &failWriteLink{sentinel: sentinel}
	_, err := readFrame(t, tr)
	if err == nil || !errors.Is(err, sentinel) {
		t.Fatalf("写失败应回传内层错误: %v", err)
	}
	if driver.KindOf(err) != driver.ErrDisconnected || !driver.IsRetryable(err) {
		t.Fatalf("写失败应为可重试的断链: %v", err)
	}
	if !stringsContains(err.Error(), "write failed") {
		t.Fatalf("错误应标注 write failed: %v", err)
	}
}

// ---------------------------------------------------------------------------
// setDeadline 兜底
// ---------------------------------------------------------------------------

func TestSetDeadlineFallsBackToDefault(t *testing.T) {
	// timeout 正常且 ctx 无截止时间：用 now+timeout。
	l := &recLink{}
	tr := &transactor{link: l, timeout: 10 * time.Second}
	tr.setDeadline(context.Background())
	if d := time.Until(l.deadline); d < 9*time.Second || d > 11*time.Second {
		t.Fatalf("deadline 应约为 now+10s，got 剩余 %v", d)
	}

	// timeout<=0 且 ctx 无截止时间：用 finscore 默认超时，而不是零值/过去时刻。
	l2 := &recLink{}
	tr2 := &transactor{link: l2, timeout: 0}
	tr2.setDeadline(context.Background())
	if l2.deadline.IsZero() || !l2.deadline.After(time.Now()) {
		t.Fatalf("缺省超时应落到未来时刻，got %v", l2.deadline)
	}
}

// TestSetDeadlineKeepsContextWhenNoTimeout timeout 为 0 但 ctx 有截止时间时，
// 必须保留 ctx 的截止时间（不能被「默认超时」覆盖成更晚的时刻）。
func TestSetDeadlineKeepsContextWhenNoTimeout(t *testing.T) {
	l := &recLink{}
	tr := &transactor{link: l, timeout: 0}
	want := time.Now().Add(2 * time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), want)
	defer cancel()
	tr.setDeadline(ctx)
	if l.deadline.Sub(want) > time.Millisecond || want.Sub(l.deadline) > time.Millisecond {
		t.Fatalf("deadline = %v, want ctx deadline %v", l.deadline, want)
	}
}

func TestSetDeadlineUsesContextDeadline(t *testing.T) {
	tr := newTransactor(&memLink{})
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(time.Minute))
	defer cancel()
	tr.setDeadline(ctx)
}

// ---------------------------------------------------------------------------
// classifyRead 的各分类兜底
// ---------------------------------------------------------------------------

func TestClassifyReadFallbacks(t *testing.T) {
	tr := newTransactor(&memLink{})
	bg := context.Background()

	cases := []struct {
		name     string
		err      error
		kind     driver.ErrorKind
		retry    bool
		wantText string
	}{
		{"无帧", errNoFrame, driver.ErrProtocol, true, "no frame"},
		{"断链哨兵", net.ErrClosed, driver.ErrDisconnected, true, "connection lost"},
		{"断链措辞", errors.New("serial port closed"), driver.ErrDisconnected, true, "connection lost"},
		{"超时哨兵", context.DeadlineExceeded, driver.ErrTimeout, true, "no response"},
		{"超时措辞", errors.New("read timeout"), driver.ErrTimeout, true, "no response"},
		{"其它", errors.New("weird"), driver.ErrProtocol, true, "weird"},
	}
	for _, tc := range cases {
		err := tr.classifyRead(tc.err, bg)
		if got := driver.KindOf(err); got != tc.kind {
			t.Errorf("%s: kind = %q, want %q (%v)", tc.name, got, tc.kind, err)
		}
		if got := driver.IsRetryable(err); got != tc.retry {
			t.Errorf("%s: retryable = %v, want %v", tc.name, got, tc.retry)
		}
		if !stringsContains(err.Error(), tc.wantText) {
			t.Errorf("%s: err = %v，应含 %q", tc.name, err, tc.wantText)
		}
	}
}

// TestClassifyReadCommError FINS 通信错误归协议错且可重试。
func TestClassifyReadCommError(t *testing.T) {
	tr := newTransactor(&memLink{})
	err := tr.classifyRead(finscoreCommError(), context.Background())
	if driver.KindOf(err) != driver.ErrProtocol || !driver.IsRetryable(err) {
		t.Fatalf("CommError 应归协议错且可重试: %v", err)
	}
}

// TestClassifyReadContextDone ctx 已取消优先于其它错误。
func TestClassifyReadContextDone(t *testing.T) {
	tr := newTransactor(&memLink{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := tr.classifyRead(errors.New("whatever"), ctx)
	if driver.KindOf(err) != driver.ErrTimeout || !stringsContains(err.Error(), "context done") {
		t.Fatalf("ctx 取消应优先归类超时: %v", err)
	}
}

// TestIsTimeoutAndConnErr 直测措辞兜底。
func TestIsTimeoutAndConnErr(t *testing.T) {
	if !isTimeout(context.DeadlineExceeded) {
		t.Fatal("DeadlineExceeded 应判超时")
	}
	if !isTimeout(timeoutErr{}) {
		t.Fatal("实现 Timeout() 的错误应判超时")
	}
	if !isTimeout(errors.New("Read TIMEOUT")) {
		t.Fatal("措辞兜底应大小写无关")
	}
	if isTimeout(errors.New("bad checksum")) {
		t.Fatal("非超时错误不应判超时")
	}
	if !isConnErr(net.ErrClosed) {
		t.Fatal("net.ErrClosed 应判断链")
	}
	if !isConnErr(errors.New("port Closed")) {
		t.Fatal("措辞兜底应大小写无关")
	}
	if isConnErr(errors.New("bad checksum")) {
		t.Fatal("非断链错误不应判断链")
	}
}

// finscoreCommError 构造一个 FINS 通信错误（不经网络），供分类测试。
func finscoreCommError() error {
	return &hlcodec.SIDMismatch{Got: 7, Want: 1}
}

// stringsContains 是小字符串包含工具，避免在测试里引入 strings。
func stringsContains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

var _ = serialport.Opener(nil)

// TestParseOptionsWaitMissingValue "wait" 不带 =N 必须报错，不能静默回默认。
func TestParseOptionsWaitMissingValue(t *testing.T) {
	_, err := parseOptions(model.Device{ID: "d", Labels: map[string]string{"options": "wait"}})
	if err == nil || driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("wait 缺值应报 ErrUnsupported: %v", err)
	}
	if !stringsContains(err.Error(), "options.wait") {
		t.Fatalf("错误应点名 options.wait: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 事务前的清空缓冲与截止时间（顺序与是否发生都要可观测）
// ---------------------------------------------------------------------------

// recLink 在 memLink 基础上记录 Drain 与 SetDeadline，验证事务顺序。
type recLink struct {
	memLink
	drains     int
	closeCount int
	deadline   time.Time
}

func (r *recLink) Drain() error                  { r.drains++; return nil }
func (r *recLink) SetDeadline(t time.Time) error { r.deadline = t; return nil }
func (r *recLink) Close() error                  { r.closeCount++; return nil }
func (r *recLink) Lock()                         {}
func (r *recLink) Unlock()                       {}

func TestRoundTripDrainsAndSetsDeadline(t *testing.T) {
	l := &recLink{}
	l.addFrame(goodReply(1, 0x0001))
	tr := &transactor{link: l, unit: 0, gap: 0, devID: "plc", timeout: time.Second}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	h := tr.Header()
	frame, _ := finscodec.BuildMemoryRead(h, finscodec.WordAccess(finscodec.Area{Key: "dm", Word: 0x82}), 0, 0, 1)
	if _, err := tr.RoundTrip(ctx, frame); err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if l.drains != 1 {
		t.Fatalf("Drain 调用 %d 次，want 1（发帧前必须清掉残留字节）", l.drains)
	}
	if l.deadline.IsZero() || !l.deadline.After(time.Now()) {
		t.Fatalf("SetDeadline 必须是未来时刻，got %v", l.deadline)
	}
	// 截止时间应取 ctx 的截止时间（不是 now+timeout）。
	want, _ := ctx.Deadline()
	if l.deadline.Sub(want) > time.Millisecond || want.Sub(l.deadline) > time.Millisecond {
		t.Fatalf("deadline = %v, want ctx deadline %v", l.deadline, want)
	}
}

// ---------------------------------------------------------------------------
// 其余边界
// ---------------------------------------------------------------------------

// TestParseOptionsTolerantSeparators 空项/空白项应被跳过，而不是当成未知项报错。
func TestParseOptionsTolerantSeparators(t *testing.T) {
	opt, err := parseOptions(model.Device{Labels: map[string]string{"options": " gap = 20ms , ,wait = 3 ,"}})
	if err != nil {
		t.Fatalf("含空项/空白应能解析: %v", err)
	}
	if opt.Gap != 20*time.Millisecond || opt.Wait != 3 {
		t.Fatalf("opt = %+v", opt)
	}
}

// TestHostLinkLimitsBits 位读写上限也必须来自帧字符预算，不能沿用 FINS/TCP 的 999。
func TestHostLinkLimitsBits(t *testing.T) {
	l := hostLinkLimits()
	if l.BitsPerRead != hlcodec.MaxReadBits || l.BitsPerWrite != hlcodec.MaxWriteBits {
		t.Fatalf("limits = %+v", l)
	}
	if l.BitsPerWrite >= l.BitsPerRead {
		t.Fatalf("写位上限 %d 应小于读位上限 %d", l.BitsPerWrite, l.BitsPerRead)
	}
}

// TestEndCode0x23IsPermission 0x23（写保护同类）也必须归权限错。
func TestEndCode0x23IsPermission(t *testing.T) {
	// 这里测的是 Host Link 信封层的结束码（Response.EndCode），不是 FINS 结束码。
	resp := hlcodec.Response{Unit: 0, EndCode: 0x23, ICF: 0x40, MRC: 1, SRC: 1}
	resp.SID = 1
	b, err := hlcodec.BuildResponse(resp)
	if err != nil {
		t.Fatalf("build response: %v", err)
	}
	l := &memLink{}
	l.addFrame(b)
	tr := newTransactor(l)
	_, rerr := readFrame(t, tr)
	if driver.KindOf(rerr) != driver.ErrPermission {
		t.Fatalf("end code 0x23: kind = %q (%v)", driver.KindOf(rerr), rerr)
	}
}

// notTimeoutErr 实现 Timeout() 但返回 false：不得被当成超时。
type notTimeoutErr struct{}

func (notTimeoutErr) Error() string { return "not a delay" }
func (notTimeoutErr) Timeout() bool { return false }

func TestIsTimeoutIgnoresFalseTimeout(t *testing.T) {
	if isTimeout(notTimeoutErr{}) {
		t.Fatal("Timeout()==false 的错误不应判超时")
	}
}

// TestCloseIsIdempotent Close 只能真正关闭链路一次；重复调用不应再次关。
func TestCloseIsIdempotent(t *testing.T) {
	l := &recLink{}
	tr := newTransactor(nil)
	tr.link = l
	if err := tr.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := tr.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if l.closeCount != 1 {
		t.Fatalf("link.Close 调用 %d 次，want 1", l.closeCount)
	}
}

// TestParseOptionsMissingValueMessages 缺值错误必须点名具体选项，
// 而不是让下游的 ParseDuration/Atoi 报一个含糊的格式错。
func TestParseOptionsMissingValueMessages(t *testing.T) {
	cases := []struct{ options, want string }{
		{"gap", "需要 =时长"},
		{"wait", "需要 =N"},
	}
	for _, tc := range cases {
		_, err := parseOptions(model.Device{ID: "d", Labels: map[string]string{"options": tc.options}})
		if err == nil {
			t.Fatalf("%s: 应报错", tc.options)
		}
		if !stringsContains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v，应含 %q", tc.options, err, tc.want)
		}
	}
}
