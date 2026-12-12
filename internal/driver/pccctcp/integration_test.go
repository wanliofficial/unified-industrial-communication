package pccctcp_test

import (
	"context"
	"testing"
	"time"

	"net"

	enipcodec "uic/internal/codec/enip"
	"uic/internal/driver"
	pccctcp "uic/internal/driver/pccctcp"
	"uic/internal/model"
	pcccsim "uic/internal/sim/pccc"
)

// TestPcccTCPReadsN7 经 sim 从站（真实 TCP 44818 + SendRRData 封解包）读 N7:0。
func TestPcccTCPReadsN7(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	store := map[uint32]int32{7<<16 | 0: 4242} // key = 文件号<<16 | 元素号
	go pcccsim.ServeTCP(ln, store)

	conn, err := pccctcp.New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Address: ln.Addr().String()}},
		Device:  model.Device{ID: "dev1"},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := conn.Read(ctx, []driver.ReadSpan{{
		Points: []driver.PointRef{{
			ID:       "n7_0",
			Address:  model.Address{Kind: model.AddressRegister, Area: "N7", Offset: 0, Bit: -1},
			DataType: model.TypeInt16, Length: 1,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(samples) != 1 {
		t.Fatalf("samples = %d", len(samples))
	}
	if got := int16(samples[0].Value.Num); got != 4242 {
		t.Fatalf("N7:0 = %d, want 4242", got)
	}
	if samples[0].Quality != model.QualityGood {
		t.Fatalf("quality = %s err=%v", samples[0].Quality, samples[0].Err)
	}
}

func TestPcccTCPReadsInt32(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	// 32 位值 0x12345678 在 SLC 中占两个字：低字在 N7:2，高字在 N7:3。
	store := map[uint32]int32{7<<16 | 2: 0x5678, 7<<16 | 3: 0x1234}
	go pcccsim.ServeTCP(ln, store)

	conn, err := pccctcp.New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Address: ln.Addr().String()}},
		Device:  model.Device{ID: "dev1"},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := conn.Read(ctx, []driver.ReadSpan{{
		Points: []driver.PointRef{{
			ID:       "n7_2",
			Address:  model.Address{Kind: model.AddressRegister, Area: "N7", Offset: 2, Bit: -1},
			DataType: model.TypeInt32, Length: 2,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := int32(samples[0].Value.Num); got != 0x12345678 {
		t.Fatalf("N7:2 = %d, want %d", got, 0x12345678)
	}
}

func TestPcccTCPReadsBit(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	store := map[uint32]int32{3<<16 | 0: 0x0008} // B3:0 bit3
	go pcccsim.ServeTCP(ln, store)

	conn, err := pccctcp.New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Address: ln.Addr().String()}},
		Device:  model.Device{ID: "dev1"},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := conn.Read(ctx, []driver.ReadSpan{{
		Points: []driver.PointRef{{
			ID:       "b3_0_3",
			Address:  model.Address{Kind: model.AddressRegister, Area: "B3", Offset: 0, Bit: 3},
			DataType: model.TypeBool, Length: 1,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !samples[0].Value.Bool {
		t.Fatalf("B3:0/3 = false, want true")
	}
}

func TestPcccTCPWriteN7(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	store := map[uint32]int32{}
	go pcccsim.ServeTCP(ln, store)

	conn, err := pccctcp.New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Address: ln.Addr().String()}},
		Device:  model.Device{ID: "dev1"},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := conn.Write(ctx, []driver.WriteRequest{{
		PointID:  "n7_1",
		Address:  model.Address{Kind: model.AddressRegister, Area: "N7", Offset: 1, Bit: -1, Length: 1},
		DataType: model.TypeInt16,
		Value:    model.NumValue(model.TypeInt16, 1234),
	}})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !res[0].OK {
		t.Fatalf("write failed: %v", res[0].Err)
	}
	time.Sleep(50 * time.Millisecond) // 从站异步写 store
	if got := store[7<<16|1]; got != 1234 {
		t.Fatalf("store N7:1 = %d, want 1234", got)
	}
}

// enipcodec 引用供后续扩展；集成测试主体走 sim 从站。
var _ = enipcodec.CmdSendRRData
