package facon

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	facondrv "uic/internal/driver/facon"
	"uic/internal/model"
)

// 内置从站与主站的回环测试跑在真实 TCP 上：FACON 的失败模式几乎都来自
// 「LRC 含 STX + 站号十六进制 + 计数在地址前 + 字高字节在前 + 位/字两套
// 地址空间」，内存流测不出一帧分多次到达或缓冲区残留这类真实故障。

func newSim(t *testing.T) *Server {
	t.Helper()
	srv, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start sim: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func open(t *testing.T, srv *Server, unitID int) driver.Conn {
	t.Helper()
	ch := model.Channel{
		ID:        "ch-facon",
		Protocol:  "facon",
		Transport: model.Transport{Kind: "tcp", Address: srv.Addr()},
		Timeout:   model.Duration(2 * time.Second),
	}
	c, err := facondrv.New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device: model.Device{
			ID: "plc1", ChannelID: ch.ID, UnitID: unitID,
			Interval: model.Duration(time.Second), Enabled: true,
		},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func ctx() context.Context { return context.Background() }

func wordRef(id, area string, off, length int) driver.PointRef {
	return driver.PointRef{
		ID: id, Address: model.Address{Kind: model.AddressRegister, Area: area, Offset: off, Length: length, Bit: -1},
		DataType: model.TypeUint16,
	}
}

func boolRef(id, area string, point int) driver.PointRef {
	return driver.PointRef{
		ID: id, Address: model.Address{Kind: model.AddressRegister, Area: area, Offset: point, Length: 1, Bit: -1},
		DataType: model.TypeBool,
	}
}

func goodSamples(t *testing.T, samples []driver.RawSample) {
	t.Helper()
	if len(samples) == 0 {
		t.Fatal("no samples")
	}
	for _, s := range samples {
		if s.Err != nil {
			t.Errorf("sample %s error: %v", s.PointID, s.Err)
		}
		if s.Quality != model.QualityGood && s.Quality != "" {
			t.Errorf("sample %s quality = %q", s.PointID, s.Quality)
		}
	}
}

// 字区往返：写 D0..2 再读回，验证编解码与从站内存在字内字节序上一致。
func TestWordRoundTrip(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv, 1)

	res, err := c.Write(ctx(), []driver.WriteRequest{
		{PointID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 1, Bit: -1}, DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 0x0063)},
		{PointID: "d1", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 1, Length: 1, Bit: -1}, DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 0x3344)},
		{PointID: "d2", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 2, Length: 1, Bit: -1}, DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 0x000A)},
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	for _, r := range res {
		if !r.OK {
			t.Fatalf("write %s not ok: %v", r.PointID, r.Err)
		}
	}
	if got := srv.Word("d", 0); got != 0x0063 {
		t.Fatalf("sim d0 = %04X, want 0063", got)
	}

	samples, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1",
		Points: []driver.PointRef{
			wordRef("d0", "d", 0, 1), wordRef("d1", "d", 1, 1), wordRef("d2", "d", 2, 1),
		},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	goodSamples(t, samples)
	want := map[string]uint16{"d0": 0x0063, "d1": 0x3344, "d2": 0x000A}
	for _, s := range samples {
		if s.Value.Num != float64(want[s.PointID]) {
			t.Errorf("%s = %04X, want %04X", s.PointID, s.Value.Num, want[s.PointID])
		}
	}
}

// uint32 跨两字：验证多字值按大端（高字在前）解释。
func TestWord32RoundTrip(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv, 1)

	wr, err := c.Write(ctx(), []driver.WriteRequest{{
		PointID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 2, Bit: -1},
		DataType: model.TypeUint32, Value: model.NumValue(model.TypeUint32, 0x12345678),
	}})
	if err != nil || !wr[0].OK {
		t.Fatalf("write u32: %v %v", err, wr[0].Err)
	}
	if got := srv.Word("d", 0); got != 0x1234 {
		t.Errorf("high word = %04X, want 1234", got)
	}
	if got := srv.Word("d", 1); got != 0x5678 {
		t.Errorf("low word = %04X, want 5678", got)
	}

	samples, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{{
			ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 2, Bit: -1},
			DataType: model.TypeUint32,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	goodSamples(t, samples)
	if samples[0].Value.Num != float64(0x12345678) {
		t.Errorf("u32 = %08X, want 12345678", samples[0].Value.Num)
	}
}

// 位区往返：写 M100..103 再读回。四个点位连续，驱动应把它们合并成一帧 44。
func TestBitRoundTrip(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv, 1)

	vals := []bool{true, false, true, true}
	var writes []driver.WriteRequest
	for i, v := range vals {
		writes = append(writes, driver.WriteRequest{
			PointID:  []string{"m100", "m101", "m102", "m103"}[i],
			Address:  model.Address{Kind: model.AddressRegister, Area: "m", Offset: 100 + i, Length: 1, Bit: -1},
			DataType: model.TypeBool, Value: model.BoolValue(v),
		})
	}
	res, err := c.Write(ctx(), writes)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	for _, r := range res {
		if !r.OK {
			t.Fatalf("write %s not ok: %v", r.PointID, r.Err)
		}
	}
	for i, v := range vals {
		if got := srv.Bit("m", 100+i); got != v {
			t.Fatalf("sim M%d = %v, want %v", 100+i, got, v)
		}
	}

	samples, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1",
		Points: []driver.PointRef{
			boolRef("m100", "m", 100), boolRef("m101", "m", 101),
			boolRef("m102", "m", 102), boolRef("m103", "m", 103),
		},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	goodSamples(t, samples)
	got := map[string]bool{}
	for _, s := range samples {
		got[s.PointID] = s.Value.Bool
	}
	for i, v := range vals {
		id := []string{"m100", "m101", "m102", "m103"}[i]
		if got[id] != v {
			t.Errorf("%s = %v, want %v", id, got[id], v)
		}
	}
}

// 位区按字：写 Y 区字号 0 的 uint16，再按点读回 16 个接点。
func TestBitAreaAsWord(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv, 1)

	wr, err := c.Write(ctx(), []driver.WriteRequest{{
		PointID: "y0", Address: model.Address{Kind: model.AddressRegister, Area: "y", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 0xAAAA),
	}})
	if err != nil || !wr[0].OK {
		t.Fatalf("write: %v %v", err, wr[0].Err)
	}
	// 0xAAAA 的位图：偶数位 0、奇数位 1。
	for i := 0; i < 16; i++ {
		want := i%2 == 1
		if got := srv.Bit("y", i); got != want {
			t.Errorf("sim Y%d = %v, want %v", i, got, want)
		}
	}

	samples, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{
			wordRef("y0", "y", 0, 1),
		},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	goodSamples(t, samples)
	if samples[0].Value.Num != float64(0xAAAA) {
		t.Errorf("Y word = %04X, want AAAA", samples[0].Value.Num)
	}
}

// 字区上的布尔量：读整字取位；写被明确拒绝（协议没有原子位写）。
func TestBoolOnWordArea(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv, 1)
	srv.SetWord("d", 10, 0x0008) // 第 3 位为 1

	samples, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{{
			ID: "d10.3", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 10, Length: 1, Bit: 3},
			DataType: model.TypeBool,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	goodSamples(t, samples)
	if !samples[0].Value.Bool {
		t.Error("D10.3 should be true")
	}

	res, err := c.Write(ctx(), []driver.WriteRequest{{
		PointID: "d10.3", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 10, Length: 1, Bit: 3},
		DataType: model.TypeBool, Value: model.BoolValue(false),
	}})
	if err == nil {
		t.Fatal("bool write on a word area should be rejected")
	}
	if res[0].OK {
		t.Fatal("bool write on a word area should not report OK")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Errorf("error kind = %v, want unsupported", driver.KindOf(err))
	}
}

// Probe 读 D0，验证链路。
func TestProbe(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv, 1)
	srv.SetWord("d", 0, 0x1234)
	if err := c.Probe(ctx()); err != nil {
		t.Fatalf("probe: %v", err)
	}
}

// 站号不匹配：从站只应答自己的号，驱动应以超时/协议错误收场。
func TestWrongStationNoResponse(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv, 2) // sim 站号是 1
	_, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{wordRef("d0", "d", 0, 1)},
	}})
	if err == nil {
		t.Fatal("read from wrong station should fail")
	}
}
