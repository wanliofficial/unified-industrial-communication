package delta

import (
	"context"
	"testing"

	"uic/internal/driver"
	mbdrv "uic/internal/driver/modbus"
	"uic/internal/model"
)

// TestMeta 声明 Delta 是 Modbus 主站，支持读写/批读/位访问，不支持订阅/浏览/发现。
func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "delta" {
		t.Fatalf("Meta.ID = %q, want delta", m.ID)
	}
	if m.SDKVersion != driver.SDKVersion {
		t.Fatalf("SDKVersion = %q, want %q", m.SDKVersion, driver.SDKVersion)
	}
	if len(m.Roles) != 1 || m.Roles[0] != driver.RoleMaster {
		t.Fatalf("Roles = %v, want [master]", m.Roles)
	}
	wantTr := map[string]bool{"tcp": false, "serial": false}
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
	if !m.Accepts(model.AddressRegister) {
		t.Fatal("AddressKinds 必须含 register")
	}
	c := m.Capabilities
	if c.Read != driver.CapSupported || c.Write != driver.CapSupported ||
		c.MultiRead != driver.CapSupported || c.BitAccess != driver.CapSupported {
		t.Fatalf("Capabilities = %+v, want Read/Write/MultiRead/BitAccess supported", c)
	}
	if c.Subscribe != driver.CapUnsupported || c.Browse != driver.CapUnsupported ||
		c.Discovery != driver.CapUnsupported || c.StructTypes != driver.CapUnsupported {
		t.Fatalf("Capabilities = %+v, want Subscribe/Browse/Discovery/StructTypes unsupported", c)
	}
}

// TestOpenInnerSelectsDriver 按传输与串口编码挑内层驱动。
func TestOpenInnerSelectsDriver(t *testing.T) {
	d := New()
	cases := []struct {
		name string
		cfg  driver.OpenConfig
		want string
	}{
		{"tcp", driver.OpenConfig{Channel: model.Channel{Transport: model.Transport{Kind: "tcp", Address: "x:502"}}}, "modbus-tcp"},
		{"serial-default-ascii", driver.OpenConfig{Channel: model.Channel{Transport: model.Transport{Kind: "serial"}}}, "modbus-ascii"},
		{"serial-ascii", driver.OpenConfig{Channel: model.Channel{Transport: model.Transport{Kind: "serial"}}, Device: model.Device{Labels: map[string]string{"encoding": "ascii"}}}, "modbus-ascii"},
		{"serial-rtu", driver.OpenConfig{Channel: model.Channel{Transport: model.Transport{Kind: "serial"}}, Device: model.Device{Labels: map[string]string{"encoding": "rtu"}}}, "modbus-rtu"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inner, err := d.openInner(tc.cfg)
			if err != nil {
				t.Fatalf("openInner: %v", err)
			}
			if got := inner.Meta().ID; got != tc.want {
				t.Fatalf("inner = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestOpenInnerRejects 未知编码与未知传输必须报错。
func TestOpenInnerRejects(t *testing.T) {
	d := New()
	if _, err := d.openInner(driver.OpenConfig{Channel: model.Channel{Transport: model.Transport{Kind: "serial"}}, Device: model.Device{Labels: map[string]string{"encoding": "utf8"}}}); err == nil {
		t.Fatal("未知 encoding 应报错")
	}
	if _, err := d.openInner(driver.OpenConfig{Channel: model.Channel{Transport: model.Transport{Kind: "udp"}}}); err == nil {
		t.Fatal("未知 transport 应报错")
	}
}

// TestSpanTranslate 把 Delta 区名换成 Modbus 区名，offset 原样透传。
func TestSpanTranslate(t *testing.T) {
	in := []driver.ReadSpan{{ID: "s1", Points: []driver.PointRef{
		{ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 1, Bit: -1}, DataType: model.TypeUint16},
		{ID: "m3", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 3, Length: 1, Bit: -1}, DataType: model.TypeBool},
		{ID: "x8", Address: model.Address{Kind: model.AddressRegister, Area: "x", Offset: 8, Length: 1, Bit: -1}, DataType: model.TypeBool},
	}}}
	out, err := spanTranslate(in)
	if err != nil {
		t.Fatalf("spanTranslate: %v", err)
	}
	areas := []string{"holding", "coil", "discrete"}
	offs := []int{0, 3, 8}
	for i, p := range out[0].Points {
		if p.Address.Area != areas[i] {
			t.Fatalf("point %d area = %q, want %q", i, p.Address.Area, areas[i])
		}
		if p.Address.Offset != offs[i] {
			t.Fatalf("point %d offset = %d, want %d", i, p.Address.Offset, offs[i])
		}
	}
}

// TestSpanTranslateRejectsUnknown 未知区名必须在翻译期报错。
func TestSpanTranslateRejectsUnknown(t *testing.T) {
	in := []driver.ReadSpan{{ID: "s1", Points: []driver.PointRef{
		{ID: "z0", Address: model.Address{Kind: model.AddressRegister, Area: "zzz"}},
	}}}
	if _, err := spanTranslate(in); err == nil {
		t.Fatal("未知区名应报错")
	}
}

// TestReqTranslate 写入请求的区名同样翻译，未知区报错。
func TestReqTranslate(t *testing.T) {
	out, err := reqTranslate([]driver.WriteRequest{{PointID: "w", Address: model.Address{Kind: model.AddressRegister, Area: "s", Offset: 5}, Value: model.BoolValue(true)}})
	if err != nil {
		t.Fatalf("reqTranslate: %v", err)
	}
	if out[0].Address.Area != "coil" {
		t.Fatalf("area = %q, want coil", out[0].Address.Area)
	}
	if _, err := reqTranslate([]driver.WriteRequest{{PointID: "w", Address: model.Address{Kind: model.AddressRegister, Area: "zzz"}}}); err == nil {
		t.Fatal("未知区名应报错")
	}
}

var _ = mbdrv.New
var _ = context.Background
