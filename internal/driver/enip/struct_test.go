package enip

import (
	"context"
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

// TestReadStructAsRawBytes 锁定 B3 整块读取：sim 结构体标签（0x02A0）被
// bytes 点位按原始字节读出（不展开成员）。⚠️ C 档、未经真机（ADR-0016）。
func TestReadStructAsRawBytes(t *testing.T) {
	srv := newSim(t)
	// 结构数据：INT(2)=5678 + REAL(4)=48.0（小端）
	raw := []byte{0x2E, 0x16, 0x00, 0x00, 0x00, 0x00, 0x40, 0x42}
	if err := srv.SetStructTag("UDT_TAG", 0x313B, raw); err != nil {
		t.Fatal(err)
	}
	c := openSim(t, srv)
	p := driver.PointRef{
		ID: "udt", DataType: model.TypeBytes,
		Address: model.Address{Kind: model.AddressRegister, Area: "UDT_TAG", Length: 8, Bit: -1},
	}
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{p}}})
	if err != nil || len(samples) != 1 || samples[0].Quality != model.QualityGood {
		t.Fatalf("samples = %+v err = %v", samples, err)
	}
	got := []byte(samples[0].Value.Text)
	if len(got) != 8 {
		t.Fatalf("got %d bytes, want 8: % x", len(got), got)
	}
	for i := range raw {
		if got[i] != raw[i] {
			t.Fatalf("byte %d = 0x%02X, want 0x%02X (full: % x)", i, got[i], raw[i], got)
		}
	}
}
