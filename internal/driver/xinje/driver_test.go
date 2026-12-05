package xinje

import (
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

// TestMeta 声明信捷是 Modbus 主站，支持读写/批读/位访问，不支持订阅/浏览/发现。
func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "xinje" {
		t.Fatalf("Meta.ID = %q, want xinje", m.ID)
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

// TestPointFieldsAreaEnum PointFields 的区枚举必须覆盖 Keys()。
func TestPointFieldsAreaEnum(t *testing.T) {
	pf := New().Meta().PointFields
	var enum []string
	for _, f := range pf {
		if f.Name == "address.area" {
			enum = f.Enum
		}
	}
	want := Keys()
	if len(enum) != len(want) {
		t.Fatalf("area enum = %v, want %v", enum, want)
	}
	for i := range want {
		if enum[i] != want[i] {
			t.Fatalf("area enum = %v, want %v", enum, want)
		}
	}
}

// TestTranslateRefSeries 按系列翻译：X/Y/S 的 base 随 XC/XD 不同，D/M 恒等。
func TestTranslateRefSeries(t *testing.T) {
	cases := []struct {
		series     string
		area       string
		offset     int
		wantArea   string
		wantOffset int
	}{
		{"xc", "x", 0, "discrete", 16384},
		{"xd", "x", 0, "discrete", 20480},
		{"xc", "y", 0, "coil", 18432},
		{"xd", "y", 0, "coil", 24576},
		{"xc", "d", 0, "holding", 0},
		{"xd", "d", 0, "holding", 0},
		{"xc", "m", 0, "coil", 0},
		{"xd", "m", 0, "coil", 0},
		{"xc", "s", 5, "coil", 20485},
		{"xd", "s", 5, "coil", 28677},
	}
	for _, c := range cases {
		p := driver.PointRef{ID: "p", Address: model.Address{Kind: model.AddressRegister, Area: c.area, Offset: c.offset}}
		got, err := translateRef(c.series, p)
		if err != nil {
			t.Fatalf("translateRef(%s,%s): %v", c.series, c.area, err)
		}
		if got.Address.Area != c.wantArea || got.Address.Offset != c.wantOffset {
			t.Errorf("translateRef(%s,%s,%d) = {%s,%d}, want {%s,%d}",
				c.series, c.area, c.offset, got.Address.Area, got.Address.Offset, c.wantArea, c.wantOffset)
		}
	}
}

// TestTranslateRefRejectsUnknown 未知区名必须报错。
func TestTranslateRefRejectsUnknown(t *testing.T) {
	p := driver.PointRef{ID: "p", Address: model.Address{Kind: model.AddressRegister, Area: "zzz"}}
	if _, err := translateRef("xd", p); err == nil {
		t.Fatal("未知区名应报错")
	}
}

// TestReqTranslateSeries 写入翻译同样按系列取 base，未知区报错。
func TestReqTranslateSeries(t *testing.T) {
	cases := []struct {
		series     string
		area       string
		offset     int
		wantArea   string
		wantOffset int
	}{
		{"xc", "y", 3, "coil", 18435},
		{"xd", "y", 3, "coil", 24579},
		{"xd", "x", 1, "discrete", 20481},
	}
	for _, c := range cases {
		r := driver.WriteRequest{PointID: "w", Address: model.Address{Kind: model.AddressRegister, Area: c.area, Offset: c.offset}, Value: model.BoolValue(true)}
		out, err := reqTranslate(c.series, []driver.WriteRequest{r})
		if err != nil {
			t.Fatalf("reqTranslate(%s,%s): %v", c.series, c.area, err)
		}
		if out[0].Address.Area != c.wantArea || out[0].Address.Offset != c.wantOffset {
			t.Errorf("reqTranslate(%s,%s,%d) = {%s,%d}, want {%s,%d}",
				c.series, c.area, c.offset, out[0].Address.Area, out[0].Address.Offset, c.wantArea, c.wantOffset)
		}
	}
	if _, err := reqTranslate("xd", []driver.WriteRequest{{PointID: "w", Address: model.Address{Kind: model.AddressRegister, Area: "zzz"}}}); err == nil {
		t.Fatal("未知区名应报错")
	}
}
