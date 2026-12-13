package mc

import (
	"context"
	"testing"
	"time"

	mccodec "uic/internal/codec/mc"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/sim/mc"
	"uic/internal/transport"
)

// 这三条是「换帧不换行为」的回环自检：同一份点位配置分别用 3E / 4E / ASCII
// 跑一遍，读写结果必须完全一致。
//
// 它们的价值在于覆盖**从站与主站两侧的帧实现**：主站按帧类型编解码，从站按
// 首字节自动识别并回同帧。任何一侧的字段宽度写错，这里都会读出错值或超时，
// 而不是等现场联调。
func TestFrameLoopback(t *testing.T) {
	for _, frame := range []string{"3e", "4e", "ascii", "1e", "1e-ascii"} {
		frame := frame
		t.Run(frame, func(t *testing.T) {
			srv, err := mc.NewServer("127.0.0.1:0")
			if err != nil {
				t.Fatalf("sim: %v", err)
			}
			defer srv.Close()
			srv.SetWord("d", 100, 0x1234)
			srv.SetWord("d", 101, 0xBEEF)
			srv.SetBit("m", 10, true)

			ch := model.Channel{
				ID: "ch", Protocol: "mc",
				Transport: model.Transport{Kind: "tcp", Address: srv.Addr()},
				Timeout:   model.Duration(2 * time.Second),
			}
			dev := model.Device{
				ID: "dev", ChannelID: "ch",
				Interval: model.Duration(time.Second), Enabled: true,
				Labels: map[string]string{"frame": frame},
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
				ID: "words",
				Points: []driver.PointRef{
					{ID: "d100", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 100, Length: 1, Bit: -1}, DataType: model.TypeUint16},
					{ID: "d101", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 101, Length: 1, Bit: -1}, DataType: model.TypeUint16},
				},
			}})
			if err != nil {
				t.Fatalf("read words: %v", err)
			}
			want := map[string]float64{"d100": 0x1234, "d101": 0xBEEF}
			for _, s := range samples {
				if s.Err != nil {
					t.Fatalf("%s: %v", s.PointID, s.Err)
				}
				v, ok := s.Value.AsFloat()
				if !ok || v != want[s.PointID] {
					t.Fatalf("%s = %v, want %v", s.PointID, s.Value, want[s.PointID])
				}
			}

			bits, err := c.Read(context.Background(), []driver.ReadSpan{{
				ID: "bits",
				Points: []driver.PointRef{
					{ID: "m10", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 10, Length: 1, Bit: -1}, DataType: model.TypeBool},
					{ID: "m11", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 11, Length: 1, Bit: -1}, DataType: model.TypeBool},
				},
			}})
			if err != nil {
				t.Fatalf("read bits: %v", err)
			}
			if !bits[0].Value.Bool || bits[1].Value.Bool {
				t.Fatalf("m10/m11 = %v/%v, want true/false", bits[0].Value, bits[1].Value)
			}

			// 位写：1E 走读改写（读整字 → 改位 → 写整字），3E 走位写命令；
			// 同一段测试把两种实现都跑一遍，并回读确认邻位没被覆盖。
			if _, err := c.Write(context.Background(), []driver.WriteRequest{{
				PointID:  "m11",
				Address:  model.Address{Kind: model.AddressRegister, Area: "m", Offset: 11, Bit: -1},
				DataType: model.TypeBool,
				Value:    model.BoolValue(true),
			}}); err != nil {
				t.Fatalf("write bit: %v", err)
			}
			back, err := c.Read(context.Background(), []driver.ReadSpan{{
				ID: "bits-back",
				Points: []driver.PointRef{
					{ID: "m10", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 10, Bit: -1}, DataType: model.TypeBool},
					{ID: "m11", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 11, Bit: -1}, DataType: model.TypeBool},
				},
			}})
			if err != nil {
				t.Fatalf("read bits back: %v", err)
			}
			if !back[0].Value.Bool || !back[1].Value.Bool {
				t.Fatalf("m10/m11 after write = %v/%v, want true/true", back[0].Value, back[1].Value)
			}

			res, err := c.Write(context.Background(), []driver.WriteRequest{{
				PointID:  "d102",
				Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 102, Length: 1, Bit: -1},
				DataType: model.TypeUint16,
				Value:    model.NumValue(model.TypeUint16, 0x0F0F),
			}})
			if err != nil {
				t.Fatalf("write: %v", err)
			}
			if len(res) != 1 || !res[0].OK {
				t.Fatalf("write result: %+v", res)
			}
			if got := srvWord(srv, "d", 102); got != 0x0F0F {
				t.Fatalf("sim d102 = %#x, want 0x0f0f", got)
			}
		})
	}
}

// TestFrame4ESerialMismatch 证明 4E 的串行号校验真的生效：从站回了一个
// 别的串行号时，驱动必须判协议错而不是把数据当成自己的。
//
// 这条用内存流直接构造「请求 4E、应答串行号 +1」的场景——用真实从站
// 造不出来，因为从站总是原样回显。
func TestFrame4ESerialMismatch(t *testing.T) {
	sent, err := mccodec.BuildReadFrame(mccodec.Frame4E, 7, 0xA8, 100, 1, false)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	resp := mccodec.BuildResponseFrame(mccodec.Frame4E, 8, false, 0x0000, []byte{0x34, 0x12})
	stream := &memStream{
		frames: [][]byte{resp},
		pos:    []int{0},
	}
	c := openMemFrame(t, stream, "4e")

	_, err = c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s",
		Points: []driver.PointRef{{
			ID: "d100", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 100, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
		}},
	}})
	if err == nil {
		t.Fatal("serial mismatch accepted")
	}
	if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %s, want protocol", driver.KindOf(err))
	}
	if !containsStr(err.Error(), "serial mismatch") {
		t.Fatalf("err = %v, want serial mismatch", err)
	}
	_ = sent
}

// TestFrameUnknownRejected 固定「帧名写错在 Open 期就报错」。
func TestFrameUnknownRejected(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "mc", Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"}},
		Device:  model.Device{ID: "dev", ChannelID: "ch", Labels: map[string]string{"frame": "5e"}},
	})
	if err == nil {
		t.Fatal("unknown frame must be rejected")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %s, want unsupported", driver.KindOf(err))
	}
}

func srvWord(s *mc.Server, area string, idx int) uint16 {
	// 从站没有公开 GetWord，用一次读请求取回同样能证明写入生效；
	// 这里直接用内置从站的读路径，避免为测试新增导出方法。
	return s.Word(area, idx)
}

func openMemFrame(t *testing.T, stream *memStream, frame string) driver.Conn {
	t.Helper()
	d := NewWithDialer(func(ctx context.Context, addr string, timeout time.Duration) (transport.Stream, error) {
		return stream, nil
	})
	c, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(),
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true,
			Labels: map[string]string{"frame": frame}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return c
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
