package pcccserial

import (
	"testing"

	pccccodec "uic/internal/codec/pccc"
	"uic/internal/driver"
	"uic/internal/model"
)

func TestMetaDeclaresSerialPCCC(t *testing.T) {
	m := New().Meta()
	if m.ID != "pccc-serial" {
		t.Fatalf("id = %q", m.ID)
	}
	if len(m.Transports) != 1 || m.Transports[0] != "serial" {
		t.Fatalf("transports = %v", m.Transports)
	}
	if m.SDKVersion != driver.SDKVersion {
		t.Fatalf("sdkVersion = %q", m.SDKVersion)
	}
	if !m.Accepts(model.AddressRegister) {
		t.Fatal("pccc-serial must accept register addresses")
	}
}

func TestParseOptionsDefaults(t *testing.T) {
	opt, err := parseOptions(model.Device{ID: "d1", UnitID: 4})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if opt.cs != pccccodec.ChecksumBCC {
		t.Fatalf("checksum = %v, want BCC", opt.cs)
	}
	if opt.flowControl != "rtscts" {
		t.Fatalf("flowControl = %q, want rtscts", opt.flowControl)
	}
	if opt.fullDuplex {
		t.Fatal("default duplex must be half")
	}
	if opt.dst != 4 {
		t.Fatalf("dst = %d, want UnitID 4", opt.dst)
	}
}

func TestParseOptionsExplicit(t *testing.T) {
	dev := model.Device{ID: "d1", UnitID: 9, Labels: map[string]string{
		"options": "checksum=crc16,flowcontrol=adapter,duplex=full,dst=2,src=7",
	}}
	opt, err := parseOptions(dev)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if opt.cs != pccccodec.ChecksumCRC16 || opt.flowControl != "adapter" || !opt.fullDuplex || opt.dst != 2 || opt.src != 7 {
		t.Fatalf("opt = %+v", opt)
	}
}

func TestParseOptionsRejectsUnknown(t *testing.T) {
	for _, opts := range []string{"bogus=1", "checksum=xor", "flowcontrol=xonxoff", "duplex=quad", "dst=999"} {
		dev := model.Device{ID: "d1", Labels: map[string]string{"options": opts}}
		if _, err := parseOptions(dev); err == nil {
			t.Fatalf("options %q must error", opts)
		}
	}
}

func TestLogicalAddrMapping(t *testing.T) {
	cases := []struct {
		addr model.Address
		want pccccodec.LogicalAddr
	}{
		{model.Address{Kind: model.AddressRegister, Area: "N7", Offset: 0, Bit: -1},
			pccccodec.LogicalAddr{File: 7, FileType: 0x89, Element: 0, Bit: -1}},
		{model.Address{Kind: model.AddressRegister, Area: "B3", Offset: 100, Bit: 7},
			pccccodec.LogicalAddr{File: 3, FileType: 0x85, Element: 100, Bit: 7}},
		{model.Address{Kind: model.AddressRegister, Area: "T4.ACC", Offset: 0, Bit: -1},
			pccccodec.LogicalAddr{File: 4, FileType: 0x86, Element: 0, SubElement: 2, Bit: -1}},
	}
	for i, c := range cases {
		got, err := pccccodec.LogicalAddrFromModel(c.addr)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if got != c.want {
			t.Fatalf("case %d: got %+v, want %+v", i, got, c.want)
		}
	}
}

func TestLogicalAddrRejectsNonRegister(t *testing.T) {
	_, err := pccccodec.LogicalAddrFromModel(model.Address{Kind: model.AddressSymbol, Path: "A"})
	if err == nil {
		t.Fatal("non-register address must error")
	}
}
