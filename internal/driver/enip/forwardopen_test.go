package enip

import (
	"context"
	"testing"
	"time"

	"uic/internal/codec/enip"
	"uic/internal/driver"
	"uic/internal/model"
	enipsim "uic/internal/sim/enip"
)

// openSimLabels 用给定的设备 labels 打开一条到 sim 的连接。
func openSimLabels(t *testing.T, srv *enipsim.Server, labels map[string]string) driver.Conn {
	t.Helper()
	d := New()
	c, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(srv.Addr()),
		Device:  model.Device{ID: "plc", ChannelID: "ch", Labels: labels},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// resetLargeRejected 清理跨连接的大包降级记忆，保证测试间隔离（sim 端口可能被复用）。
func resetLargeRejected(t *testing.T) {
	t.Helper()
	largeRejectedTargets.Range(func(k, _ any) bool {
		largeRejectedTargets.Delete(k)
		return true
	})
}

// TestForwardOpenLargeFallbackToStandard 锁定 A1 契约：
// labels.forwardOpen=large 时先试 0x5B；设备以 0x08 拒绝后自动降级 0x54，
// 数据仍能读到；且大包拒绝是 sticky 的——后续重开连接不再尝试 0x5B。
// 用 bytes 点位读 STRING_TAG 原始字节 + 小 fragSize 逼出分片，触发 Class 3 连接。
func TestForwardOpenLargeFallbackToStandard(t *testing.T) {
	resetLargeRejected(t)
	srv := newSim(t)
	srv.SetRejectLargeForwardOpen(true)
	srv.SetFragmentSize(8) // STRING 原始数据 > 8 字节，必走分片 → 需要连接

	c := openSimLabels(t, srv, map[string]string{"forwardOpen": "large"})

	// 读 bytes 触发分片路径的 Forward Open。
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s",
		Points: []driver.PointRef{{
			ID: "raw", DataType: model.TypeBytes,
			Address: model.Address{Kind: model.AddressRegister, Area: "DINT_ARRAY", Bit: -1, Length: 16},
		}},
	}})
	if err != nil {
		t.Fatalf("read with large fallback: %v", err)
	}
	if len(samples) != 1 || samples[0].Quality != model.QualityGood {
		t.Fatalf("expected 1 good sample, got %+v", samples)
	}

	seq := srv.ForwardOpenServices()
	if len(seq) != 2 {
		t.Fatalf("expected 2 Forward Open attempts (large then standard), got %v", seq)
	}
	if seq[0] != enip.ServiceLargeForwardOpen {
		t.Fatalf("first Forward Open service = 0x%02X, want 0x5B (large)", seq[0])
	}
	if seq[1] != enip.ServiceForwardOpen {
		t.Fatalf("second Forward Open service = 0x%02X, want 0x54 (standard fallback)", seq[1])
	}

	// sticky：关闭当前连接后重新读，应直接发 0x54，不再尝试 0x5B。
	// 通过再次打开新连接并读来模拟重开（连接 ID 由 serial 区分）。
	c2 := openSimLabels(t, srv, map[string]string{"forwardOpen": "large"})
	_, err = c2.Read(context.Background(), []driver.ReadSpan{{
		ID: "s2",
		Points: []driver.PointRef{{
			ID: "raw2", DataType: model.TypeBytes,
			Address: model.Address{Kind: model.AddressRegister, Area: "DINT_ARRAY", Bit: -1, Length: 16},
		}},
	}})
	if err != nil {
		t.Fatalf("second connection read: %v", err)
	}
	seq2 := srv.ForwardOpenServices()
	// 追加的这一条应该是 0x54（sticky），且总长度 +1。
	if len(seq2) != 3 || seq2[2] != enip.ServiceForwardOpen {
		t.Fatalf("sticky fallback broken: services = %v", seq2)
	}
}

// TestForwardOpenStandardByDefault 锁定默认行为零变化：未配置 labels 时
// 只发标准 0x54，即便从站能处理 0x5B 也不尝试大包。
func TestForwardOpenStandardByDefault(t *testing.T) {
	resetLargeRejected(t)
	srv := newSim(t)
	srv.SetFragmentSize(8)
	c := openSim(t, srv)
	_, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s",
		Points: []driver.PointRef{{
			ID: "raw", DataType: model.TypeBytes,
			Address: model.Address{Kind: model.AddressRegister, Area: "DINT_ARRAY", Bit: -1, Length: 16},
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	seq := srv.ForwardOpenServices()
	for i, svc := range seq {
		if svc != enip.ServiceForwardOpen {
			t.Fatalf("default mode used non-standard Forward Open at %d: 0x%02X", i, svc)
		}
	}
}

// TestForwardOpenInvalidLabelRejected 锁定未知 labels.forwardOpen 值在 Open 期拒绝。
func TestForwardOpenInvalidLabelRejected(t *testing.T) {
	srv := newSim(t)
	d := New()
	_, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(srv.Addr()),
		Device:  model.Device{ID: "plc", ChannelID: "ch", Labels: map[string]string{"forwardOpen": "bogus"}},
	})
	if err == nil {
		t.Fatal("expected Open to reject unknown forwardOpen label")
	}
}

// 保证 time 被使用（下面若有基于超时的辅助可复用；此处仅占位避免误删导入）。
var _ = time.Second
