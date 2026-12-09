package facon

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	faconcodec "uic/internal/codec/facon"
	"uic/internal/driver"
	"uic/internal/model"
	faconsim "uic/internal/sim/facon"
)

// killProxy 是一个可在测试中途「拔线」的 TCP 透传代理。
//
// 内置从站只在收到请求时应答、不会主动断链，监听器 Close 也只关监听、不影响
// 已建立的连接。要模拟「建链成功后线路中断」，只能在中间放一个可由测试关闭
// 的代理：kill() 关掉两端连接后，驱动下一次读/写立即看到 EOF。
type killProxy struct {
	ln    net.Listener
	up    string
	mu    sync.Mutex
	conns []net.Conn
	done  bool
}

func newKillProxy(t *testing.T, up string) *killProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("proxy listen: %v", err)
	}
	p := &killProxy{ln: ln, up: up}
	go p.serve()
	t.Cleanup(p.kill)
	return p
}

func (p *killProxy) addr() string { return p.ln.Addr().String() }

func (p *killProxy) serve() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		go p.handle(c)
	}
}

func (p *killProxy) handle(c net.Conn) {
	u, err := net.Dial("tcp", p.up)
	if err != nil {
		_ = c.Close()
		return
	}
	p.track(c)
	p.track(u)
	go func() {
		_, _ = io.Copy(u, c)
		_ = u.Close()
	}()
	_, _ = io.Copy(c, u)
	_ = c.Close()
}

func (p *killProxy) track(c net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		_ = c.Close()
		return
	}
	p.conns = append(p.conns, c)
}

func (p *killProxy) kill() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		return
	}
	p.done = true
	_ = p.ln.Close()
	for _, c := range p.conns {
		_ = c.Close()
	}
}

// 这一组用例跑在「真 TCP + 内置从站」上，覆盖 FACON 主站驱动与协议栈的整体
// 行为：建链、探活、位区/字区读、位/字写、错误分类与质量码。分帧与编解码的
// 细节由 codec 的单测钉住，这里只关心它们连起来是否自洽。
//
// 用 TCP 而不是 pty：串口服务器透传与这里完全同构（同一段字节流、同一套分帧），
// 而 pty 在 CI 上需要 /dev/ptmx 与 termios，脆弱得多。串口路径本身由
// serialport 的单测覆盖。

func startSim(t *testing.T, station int) *faconsim.Server {
	t.Helper()
	srv, err := faconsim.NewServerStation("127.0.0.1:0", station)
	if err != nil {
		t.Fatalf("start sim: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

// openConn 打开一条指向从站的 FACON 连接。unitID 决定站号（0→驱动默认 1，
// 与从站默认站号一致）。
func openConn(t *testing.T, addr string, unitID int) driver.Conn {
	t.Helper()
	dev := model.Device{
		ID: "plc", ChannelID: "ch", Enabled: true,
		Interval: model.Duration(time.Second),
		Timeout:  model.Duration(2 * time.Second),
		UnitID:   unitID,
	}
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "facon",
			Transport: model.Transport{Kind: "tcp", Address: addr},
			Timeout:   model.Duration(2 * time.Second)},
		Device: dev,
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func readSpan(points ...driver.PointRef) []driver.ReadSpan {
	return []driver.ReadSpan{{ID: "s", Points: points}}
}

func wordPoint(id, area string, offset int, dt model.DataType) driver.PointRef {
	return driver.PointRef{ID: id, DataType: dt,
		Address: model.Address{Kind: model.AddressRegister, Area: area, Offset: offset, Bit: -1}}
}

func bitPoint(id, area string, point int) driver.PointRef {
	return driver.PointRef{ID: id, DataType: model.TypeBool,
		Address: model.Address{Kind: model.AddressRegister, Area: area, Offset: point, Bit: -1}}
}

// ---------------------------------------------------------------------------
// Meta / 配置校验
// ---------------------------------------------------------------------------

func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "facon" {
		t.Fatalf("Meta.ID = %q", m.ID)
	}
	for _, want := range []string{"serial", "tcp"} {
		found := false
		for _, tr := range m.Transports {
			if tr == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("Meta.Transports 缺 %q: %v", want, m.Transports)
		}
	}
	if m.Capabilities.MultiRead != driver.CapSupported || m.Capabilities.BitAccess != driver.CapSupported {
		t.Fatalf("FACON 应支持多读与位访问: %+v", m.Capabilities)
	}
	if m.Capabilities.Subscribe != driver.CapUnsupported {
		t.Fatal("FACON 不应声明订阅能力")
	}
}

func TestStationOfDefaultsToOne(t *testing.T) {
	st, err := stationOf(model.Device{})
	if err != nil {
		t.Fatalf("缺省站号应合法: %v", err)
	}
	if st != 1 {
		t.Fatalf("缺省站号 = %d, want 1", st)
	}
}

func TestStationOfRejectsInvalid(t *testing.T) {
	// 站号 0xFF 超出 FACON 的 01..FE 范围。
	if _, err := stationOf(model.Device{UnitID: 0xFF}); err == nil {
		t.Fatal("越界站号应被拒绝")
	}
}

func TestParseOptionsGap(t *testing.T) {
	// 合法 gap 被接受；未知项与非法时长被拒绝。
	if _, err := parseOptions(model.Device{Labels: map[string]string{"options": "gap=5ms"}}); err != nil {
		t.Fatalf("合法 gap 应被接受: %v", err)
	}
	for _, bad := range []string{"gap", "gap=abc", "gap=2s", "bogus=1"} {
		if _, err := parseOptions(model.Device{Labels: map[string]string{"options": bad}}); err == nil {
			t.Fatalf("非法 options %q 应被拒绝", bad)
		}
	}
}

func TestOpenTCPRequiresAddress(t *testing.T) {
	srv := startSim(t, 1)
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "facon",
			Transport: model.Transport{Kind: "tcp"}},
		Device: model.Device{ID: "plc", ChannelID: "ch", Enabled: true,
			Interval: model.Duration(time.Second)},
	})
	if err == nil {
		t.Fatal("TCP 缺地址应报错")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	_ = srv
}

func TestOpenUnsupportedTransport(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "facon",
			Transport: model.Transport{Kind: "udp", Address: "x"}},
		Device: model.Device{ID: "plc", ChannelID: "ch", Enabled: true,
			Interval: model.Duration(time.Second)},
	})
	if err == nil {
		t.Fatal("udp 传输应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

// ---------------------------------------------------------------------------
// Probe
// ---------------------------------------------------------------------------

func TestProbeReadsDataRegister(t *testing.T) {
	srv := startSim(t, 1)
	srv.SetWord("d", 0, 0x1234)
	c := openConn(t, srv.Addr(), 1)
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
}

func TestProbeRejectsWrongStation(t *testing.T) {
	// 从站站号 2，配置站号 1：从站对不匹配的站号静默丢弃，探活只能等到超时。
	// 这正是「同总线两台 PLC 同站号」之外的另一类现场问题——站号配错。
	srv := startSim(t, 2)
	c := openConn(t, srv.Addr(), 1)
	err := c.Probe(context.Background())
	if err == nil {
		t.Fatal("站号不符的 probe 应报错")
	}
	if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v (want link failure/timeout)", driver.KindOf(err))
	}
}

// ---------------------------------------------------------------------------
// Read：字区
// ---------------------------------------------------------------------------

func TestReadWords(t *testing.T) {
	srv := startSim(t, 1)
	srv.SetWord("d", 10, 0x1234)
	srv.SetWord("d", 11, 0x5678)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", 10, model.TypeUint16),
		wordPoint("b", "d", 11, model.TypeUint16),
	))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d samples", len(got))
	}
	for i, want := range []uint16{0x1234, 0x5678} {
		if got[i].Err != nil {
			t.Fatalf("%s: %v", got[i].PointID, got[i].Err)
		}
		if got[i].Value.Num != float64(want) {
			t.Fatalf("%s = %v, want %04X", got[i].PointID, got[i].Value.Num, want)
		}
		if got[i].Quality != model.QualityGood {
			t.Fatalf("%s quality = %v", got[i].PointID, got[i].Quality)
		}
	}
}

func TestReadWordsFloat32(t *testing.T) {
	srv := startSim(t, 1)
	// 高字节在前（ABCD）：220.0 的 float32 = 0x435C0000，线上 "435C0000"。
	srv.SetWord("d", 0, 0x435C)
	srv.SetWord("d", 1, 0x0000)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), readSpan(
		wordPoint("f", "d", 0, model.TypeFloat32)))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got[0].Err != nil {
		t.Fatalf("read point: %v", got[0].Err)
	}
	if v, _ := got[0].Value.AsFloat(); v != 220.0 {
		t.Fatalf("float32 = %v, want 220.0", v)
	}
}

func TestReadBitAreaAsWord(t *testing.T) {
	// 位区上的数值点位：offset 视为字号（W 前缀），一个字号 = 16 接点打包。
	srv := startSim(t, 1)
	srv.SetBit("m", 0, true)
	srv.SetBit("m", 2, true)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), readSpan(
		wordPoint("w", "m", 0, model.TypeUint16)))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got[0].Err != nil {
		t.Fatalf("read point: %v", got[0].Err)
	}
	// 点 0 与点 2 为 1：位图 0b0101 = 0x0005。
	if got[0].Value.Num != 0x0005 {
		t.Fatalf("位图 = %04X, want 0005", int(got[0].Value.Num))
	}
}

func TestReadWordAreaBoolTakesBit(t *testing.T) {
	// 字区上的布尔点位：读整字后取 bit（地址 0..15）。
	srv := startSim(t, 1)
	srv.SetWord("d", 5, 0x0002) // bit1 = 1
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), readSpan(driver.PointRef{
		ID: "b", DataType: model.TypeBool,
		Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 5, Bit: 1},
	}))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got[0].Err != nil {
		t.Fatalf("read point: %v", got[0].Err)
	}
	if !got[0].Value.Bool {
		t.Fatalf("d5.1 应为 true, 值 = %v", got[0].Value)
	}
}

func TestReadMixedAreasRejected(t *testing.T) {
	// 一个 span 混两个区：驱动必须在本地报内部错，而不是发一个跨界请求。
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", 0, model.TypeUint16),
		wordPoint("b", "r", 0, model.TypeUint16),
	))
	if err == nil {
		t.Fatal("混区 span 应报错")
	}
	if driver.KindOf(err) != driver.ErrInternal {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 2 {
		t.Fatalf("got %d samples", len(got))
	}
	for _, s := range got {
		if s.Err == nil {
			t.Fatalf("%s 应带错误", s.PointID)
		}
	}
}

func TestReadBitAreaPointAddressedBitSuffixRejected(t *testing.T) {
	// 位区布尔点位用「点号」寻址，不能带 bit 后缀。
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), readSpan(driver.PointRef{
		ID: "b", DataType: model.TypeBool,
		Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 5, Bit: 3},
	}))
	if err == nil {
		t.Fatal("位区点位带 bit 后缀应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填一个错误样本: %+v", got)
	}
}

func TestReadNegativeWordOffsetRejected(t *testing.T) {
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", -1, model.TypeUint16)))
	if err == nil {
		t.Fatal("负字地址应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填一个错误样本: %+v", got)
	}
}

func TestReadUnknownAreaRejected(t *testing.T) {
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), readSpan(
		wordPoint("a", "zzz", 0, model.TypeUint16)))
	if err == nil {
		t.Fatal("未知区应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填一个错误样本: %+v", got)
	}
}

func TestReadBitPoints(t *testing.T) {
	srv := startSim(t, 1)
	srv.SetBit("m", 10, true)
	srv.SetBit("m", 12, true)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), readSpan(
		bitPoint("a", "m", 10),
		bitPoint("b", "m", 12),
	))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d samples", len(got))
	}
	if !got[0].Value.Bool {
		t.Fatalf("m10 应为 true")
	}
	if !got[1].Value.Bool {
		t.Fatalf("m12 应为 true")
	}
}

// TestReadPartialFailureDoesNotBreakRound 一个点位的解码错误只让那一点变坏，
// 同轮同区的其它点位照常读、不熔断。用「字区上的布尔点位 bit=99」触发逐点
// 解码失败（bit 必须 0..15），而不是混区——混区在驱动本地就整轮拒绝了。
func TestReadPartialFailureDoesNotBreakRound(t *testing.T) {
	srv := startSim(t, 1)
	srv.SetWord("d", 0, 0x00FF)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), readSpan(
		wordPoint("good", "d", 0, model.TypeUint16),
		driver.PointRef{ID: "bad", DataType: model.TypeBool,
			Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: 99}},
	))
	if err != nil {
		t.Fatalf("部分失败不应上抛整轮错误: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d samples", len(got))
	}
	if got[0].Quality != model.QualityGood || got[0].Err != nil {
		t.Fatalf("好点被连坐: %+v", got[0])
	}
	if got[1].Err == nil || got[1].Quality == model.QualityGood {
		t.Fatalf("坏点未标坏: %+v", got[1])
	}
	if driver.KindOf(got[1].Err) != driver.ErrAddress {
		t.Fatalf("坏点类别 = %v", driver.KindOf(got[1].Err))
	}
}

func TestReadLinkFailureStopsRound(t *testing.T) {
	srv := startSim(t, 1)
	p := newKillProxy(t, srv.Addr())
	c := openConn(t, p.addr(), 1)
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	p.kill()
	got, err := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", 0, model.TypeUint16),
		wordPoint("b", "d", 1, model.TypeUint16),
	))
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("链路失败应上抛: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d samples", len(got))
	}
	for _, s := range got {
		if s.Err == nil {
			t.Fatalf("%s 应失败", s.PointID)
		}
	}
}

func TestReadEmptySpans(t *testing.T) {
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	got, err := c.Read(context.Background(), nil)
	if err != nil {
		t.Fatalf("空 span 不应报错: %v", err)
	}
	if got != nil {
		t.Fatalf("空 span 应返回 nil, got %v", got)
	}
}

// ---------------------------------------------------------------------------
// Write
// ---------------------------------------------------------------------------

func TestWriteWords(t *testing.T) {
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "w",
		DataType: model.TypeUint16,
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 20, Bit: -1},
		Value:    model.NumValue(model.TypeUint16, 0x1234),
	}})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !res[0].OK {
		t.Fatalf("write failed: %v", res[0].Err)
	}
	if srv.Word("d", 20) != 0x1234 {
		t.Fatalf("从站 d20 = %04X, want 1234", srv.Word("d", 20))
	}
}

func TestWriteWordsFloat32(t *testing.T) {
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "f",
		DataType: model.TypeFloat32,
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		Value:    model.NumValue(model.TypeFloat32, 1.5),
	}})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !res[0].OK {
		t.Fatalf("write failed: %v", res[0].Err)
	}
	// 高字节在前：1.5 的 float32 = 0x3FC00000。
	if srv.Word("d", 0) != 0x3FC0 || srv.Word("d", 1) != 0x0000 {
		t.Fatalf("从站 d0..d1 = %04X %04X, want 3FC0 0000",
			srv.Word("d", 0), srv.Word("d", 1))
	}
}

func TestWriteBit(t *testing.T) {
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "b",
		DataType: model.TypeBool,
		Address:  model.Address{Kind: model.AddressRegister, Area: "m", Offset: 7, Bit: -1},
		Value:    model.BoolValue(true),
	}})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !res[0].OK {
		t.Fatalf("write failed: %v", res[0].Err)
	}
	if !srv.Bit("m", 7) {
		t.Fatal("从站 m7 应为 true")
	}
}

func TestWriteWordAreaBoolRejected(t *testing.T) {
	// 字区上的布尔点位没有原子写命令，必须显式拒绝。
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "b",
		DataType: model.TypeBool,
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: 3},
		Value:    model.BoolValue(true),
	}})
	if err == nil {
		t.Fatal("字区布尔写应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if res[0].OK || res[0].Quality == model.QualityGood {
		t.Fatalf("失败写不应标 good: %+v", res[0])
	}
}

func TestWriteBitAreaPointAddressedRejected(t *testing.T) {
	// 位区布尔点位用点号寻址，带 bit 后缀应被拒绝。
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "b",
		DataType: model.TypeBool,
		Address:  model.Address{Kind: model.AddressRegister, Area: "m", Offset: 7, Bit: 3},
		Value:    model.BoolValue(true),
	}})
	if err == nil {
		t.Fatal("位区点位带 bit 后缀写应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if res[0].OK {
		t.Fatalf("不应成功: %+v", res[0])
	}
}

func TestWriteOutOfRangeRejected(t *testing.T) {
	// uint16 装不下 70000：范围校验在本地拦截，不到设备。
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "w",
		DataType: model.TypeUint16,
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		Value:    model.NumValue(model.TypeUint16, 70000),
	}})
	if err == nil {
		t.Fatal("越界值应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if res[0].OK {
		t.Fatalf("不应成功: %+v", res[0])
	}
}

func TestWriteLinkFailureStopsBatch(t *testing.T) {
	srv := startSim(t, 1)
	p := newKillProxy(t, srv.Addr())
	c := openConn(t, p.addr(), 1)
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	p.kill()
	res, err := c.Write(context.Background(), []driver.WriteRequest{
		{PointID: "a", DataType: model.TypeUint16,
			Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
			Value:   model.NumValue(model.TypeUint16, 1)},
		{PointID: "b", DataType: model.TypeUint16,
			Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 1, Bit: -1},
			Value:   model.NumValue(model.TypeUint16, 2)},
	})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("写链路失败应上抛: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("got %d results", len(res))
	}
	for _, r := range res {
		if r.OK {
			t.Fatalf("链路失败后不应有成功项: %+v", res)
		}
	}
}

func TestWriteClosedConn(t *testing.T) {
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	if err := c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	// 已关闭的连接重复 Close 应幂等。
	if err := c.Close(); err != nil {
		t.Fatalf("重复 close 应幂等: %v", err)
	}
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "w",
		DataType: model.TypeUint16,
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		Value:    model.NumValue(model.TypeUint16, 1),
	}})
	if err == nil {
		t.Fatal("已关闭连接的写应报错")
	}
	if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	// 连接已关闭时 Write 在读循环之前就返回，未尝试任何一项，结果为空。
	if len(res) != 0 {
		t.Fatalf("关闭连接的写不应回填结果: %+v", res)
	}
}

func TestReadClosedConn(t *testing.T) {
	srv := startSim(t, 1)
	c := openConn(t, srv.Addr(), 1)
	_ = c.Close()
	got, err := c.Read(context.Background(), readSpan(
		wordPoint("a", "d", 0, model.TypeUint16)))
	if err == nil {
		t.Fatal("已关闭连接的读应报错")
	}
	if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	// 连接已关闭时 Read 在读循环之前就返回，结果为空。
	if len(got) != 0 {
		t.Fatalf("关闭连接的读不应回填样本: %+v", got)
	}
}

// ---------------------------------------------------------------------------
// classify / qualityOf（用带错误码的应答直接驱动 classify 路径）
// ---------------------------------------------------------------------------

func TestClassifyErrorCodeMapsToAddress(t *testing.T) {
	c := &conn{devID: "plc"}
	// 错误码 'A'（非法地址）应归为地址类，不可重试。
	err := c.classify("read", &faconcodec.ErrorCode{Code: 'A'})
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if driver.IsRetryable(err) {
		t.Fatal("地址错不应可重试")
	}
}

func TestClassifyErrorCodeMapsToPermission(t *testing.T) {
	c := &conn{devID: "plc"}
	// 错误码 '5'（梯形图校验）应归为权限类。
	err := c.classify("read", &faconcodec.ErrorCode{Code: '5'})
	if driver.KindOf(err) != driver.ErrPermission {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestClassifyChecksumRetryable(t *testing.T) {
	c := &conn{devID: "plc"}
	err := c.classify("read", &faconcodec.ChecksumError{})
	if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if !driver.IsRetryable(err) {
		t.Fatal("LRC 错应可重试")
	}
}
