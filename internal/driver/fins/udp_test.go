package fins

import (
	"context"
	"errors"
	"testing"
	"time"

	finscodec "uic/internal/codec/fins"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/sim/fins"
)

// TestUDPReadWriteAgainstSim 是 FINS/UDP 的回环自检：真实 UDP 套接字 +
// 内置从站，读写各一遍。这条测试的价值在于证明「没有 TCP 封套也能工作」——
// 如果 udpFraming 误把 FINS/TCP 的 16 字节头带上，从站会解析失败而不是
// 返回错误码，表现正是这里会挂。
func TestUDPReadWriteAgainstSim(t *testing.T) {
	srv, err := fins.NewUDPServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start udp sim: %v", err)
	}
	defer srv.Close()
	srv.SetWord("dm", 100, 0x1234)

	ch := model.Channel{
		ID: "ch", Protocol: "fins",
		Transport: model.Transport{Kind: "udp", Address: srv.Addr()},
		Timeout:   model.Duration(2 * time.Second),
	}
	dev := model.Device{
		ID: "dev", ChannelID: "ch", UnitID: 1,
		Interval: model.Duration(time.Second), Enabled: true,
	}
	c, err := New().Open(context.Background(), driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s1",
		Points: []driver.PointRef{{
			ID:       "dm100",
			Address:  model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 100, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(samples) != 1 || samples[0].Err != nil {
		t.Fatalf("read samples: %+v", samples)
	}
	if got, ok := samples[0].Value.AsFloat(); !ok || got != 0x1234 {
		t.Fatalf("dm100 = %v, want 0x1234", samples[0].Value)
	}

	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "dm101",
		Address:  model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 101, Length: 1, Bit: -1},
		DataType: model.TypeUint16,
		Value:    model.NumValue(model.TypeUint16, 0xBEEF),
	}})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if len(res) != 1 || !res[0].OK {
		t.Fatalf("write result: %+v", res)
	}
	if got := srv.GetWord("dm", 101); got != 0xBEEF {
		t.Fatalf("sim dm101 = %#x, want 0xbeef", got)
	}
}

// TestUDPMetaDeclaresUDP 固定住「UDP 是声明过的传输」这条元数据契约：
// 少写一种，配置校验会在装配期把 udp 通道拒掉，而现场只会看到「连不上」。
func TestUDPMetaDeclaresUDP(t *testing.T) {
	m := New().Meta()
	var tcp, udp bool
	for _, tr := range m.Transports {
		switch tr {
		case "tcp":
			tcp = true
		case "udp":
			udp = true
		}
	}
	if !tcp || !udp {
		t.Fatalf("transports = %v, want both tcp and udp", m.Transports)
	}
}

// TestUDPTargetNodeOutOfRange 证明越界的节点号在 Open 期就被拒，而不是发出去
// 等 PLC 回 0x0301——后者的现象是「偶发读不到」，很难指向配置。
func TestUDPTargetNodeOutOfRange(t *testing.T) {
	ch := model.Channel{
		ID: "ch", Protocol: "fins",
		Transport: model.Transport{Kind: "udp", Address: "127.0.0.1:9600"},
		Timeout:   model.Duration(time.Second),
	}
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device:  model.Device{ID: "dev", ChannelID: "ch", UnitID: 300, Enabled: true},
	})
	if err == nil {
		t.Fatal("want error for unitId 300")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %s, want unsupported", driver.KindOf(err))
	}
}

// fakeDgram 是一个按脚本回包的报文通道。
type fakeDgram struct {
	replies [][]byte
	sent    [][]byte
	read    int
	closed  bool
}

func (f *fakeDgram) Write(p []byte) error {
	f.sent = append(f.sent, append([]byte(nil), p...))
	return nil
}

func (f *fakeDgram) Read() ([]byte, error) {
	if f.read >= len(f.replies) {
		return nil, errTimeout{}
	}
	b := f.replies[f.read]
	f.read++
	return b, nil
}

func (f *fakeDgram) SetDeadline(time.Time) error { return nil }
func (f *fakeDgram) Close() error                { f.closed = true; return nil }

type errTimeout struct{}

func (errTimeout) Error() string { return "i/o timeout" }
func (errTimeout) Timeout() bool { return true }

// TestUDPDropsStaleSID 固定住「迟到应答要丢掉继续等」这条行为。
//
// UDP 上一条上一轮的应答可能压在下一次请求之后才到。若把 SID 不匹配的
// 报文当应答返回，调用方会拿到**上一个点位**的数据——比超时危险得多：
// 数值看起来完全正常，只是错位了。
func TestUDPDropsStaleSID(t *testing.T) {
	req := finscodec.CommandHeader(1, 0, 0).Build([]byte{0x01, 0x01, 0xB0, 0x00, 0x64, 0x00, 0x00, 0x01})
	parsed, err := finscodec.Parse(req)
	if err != nil {
		t.Fatalf("parse req: %v", err)
	}

	stale := finscodec.BuildResponse(parsed, 0, []byte{0xAA, 0xBB})
	stale[9] = 99 // 不属于任何一轮的 SID
	good := finscodec.BuildResponse(parsed, 0, []byte{0x12, 0x34})
	good[9] = 1 // 第一轮事务的 SID

	f := &udpFraming{dgram: &fakeDgram{replies: [][]byte{stale, good}}, da1: 1}
	got, err := f.RoundTrip(context.Background(), req)
	if err != nil {
		t.Fatalf("roundtrip: %v", err)
	}
	if len(got.Data) != 2 || got.Data[0] != 0x12 || got.Data[1] != 0x34 {
		t.Fatalf("data = % x, want 12 34 (stale frame must be dropped)", got.Data)
	}
}

// TestUDPTimeoutMentionsStale 证明「只收到噪声」与「什么都没收到」在错误里
// 可区分：前者说明应答串了台/端口被别的服务占用，后者说明链路不通。
func TestUDPTimeoutMentionsStale(t *testing.T) {
	req := finscodec.CommandHeader(1, 0, 0).Build([]byte{0x01, 0x01, 0xB0, 0x00, 0x64, 0x00, 0x00, 0x01})
	parsed, _ := finscodec.Parse(req)
	stale := finscodec.BuildResponse(parsed, 0, nil)
	stale[9] = 77

	f := &udpFraming{dgram: &fakeDgram{replies: [][]byte{stale, stale}}, da1: 1}
	_, err := f.RoundTrip(context.Background(), req)
	if err == nil {
		t.Fatal("want timeout")
	}
	if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %s, want timeout", driver.KindOf(err))
	}
	var oe *driver.OpError
	if !errors.As(err, &oe) {
		t.Fatalf("err = %v, want OpError", err)
	}
	if want := "stale datagrams"; !contains(oe.Msg, want) {
		t.Fatalf("msg = %q, want mention of %q", oe.Msg, want)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
