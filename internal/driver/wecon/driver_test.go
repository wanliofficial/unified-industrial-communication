package wecon

import (
	"testing"

	"uic/internal/driver"
	mbdrv "uic/internal/driver/modbus"
	"uic/internal/model"
)

// TestMeta 声明 WeCon 是 Modbus 主站，支持读写/批读/位访问，不支持订阅/浏览/发现。
func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "wecon" {
		t.Fatalf("Meta.ID = %q, want wecon", m.ID)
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

// TestMetaPointFieldsAreaEnum PointFields 的区枚举必须覆盖全部维控区名。
func TestMetaPointFieldsAreaEnum(t *testing.T) {
	m := New().Meta()
	want := map[string]bool{}
	for _, k := range Keys() {
		want[k] = false
	}
	var found bool
	for _, f := range m.PointFields {
		if f.Name != "address.area" {
			continue
		}
		found = true
		for _, e := range f.Enum {
			if _, ok := want[e]; !ok {
				t.Errorf("address.area 枚举含未知区 %q", e)
				continue
			}
			want[e] = true
		}
	}
	if !found {
		t.Fatal("PointFields 缺 address.area")
	}
	for k, seen := range want {
		if !seen {
			t.Errorf("address.area 枚举缺 %q", k)
		}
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

// TestSpanTranslate 把维控区名换成 Modbus 区名并叠加基准偏移；未知区报错。
func TestSpanTranslate(t *testing.T) {
	in := []driver.ReadSpan{{ID: "s1", Points: []driver.PointRef{
		{ID: "d100", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 100, Length: 1, Bit: -1}, DataType: model.TypeUint16},
		{ID: "m100", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 100, Length: 1, Bit: -1}, DataType: model.TypeBool},
		{ID: "x8", Address: model.Address{Kind: model.AddressRegister, Area: "x", Offset: 8, Length: 1, Bit: -1}, DataType: model.TypeBool},
	}}}
	out, err := spanTranslate(in)
	if err != nil {
		t.Fatalf("spanTranslate: %v", err)
	}
	areas := []string{"holding", "coil", "discrete"}
	offs := []int{4196, 4196, 57352}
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

// TestReqTranslate 写入请求的区名同样翻译并叠加 base，未知区报错。
func TestReqTranslate(t *testing.T) {
	out, err := reqTranslate([]driver.WriteRequest{{PointID: "w", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 100}, Value: model.BoolValue(true)}})
	if err != nil {
		t.Fatalf("reqTranslate: %v", err)
	}
	if out[0].Address.Area != "coil" {
		t.Fatalf("area = %q, want coil", out[0].Address.Area)
	}
	if out[0].Address.Offset != 4196 {
		t.Fatalf("offset = %d, want 4196", out[0].Address.Offset)
	}
	if _, err := reqTranslate([]driver.WriteRequest{{PointID: "w", Address: model.Address{Kind: model.AddressRegister, Area: "zzz"}}}); err == nil {
		t.Fatal("未知区名应报错")
	}
}

var _ = mbdrv.New
