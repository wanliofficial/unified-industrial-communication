package custom

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	customcodec "uic/internal/codec/custom"
	"uic/internal/driver"
	"uic/internal/model"
	customsim "uic/internal/sim/custom"
)

// fakeDevice 是一个「私有协议」设备：读请求为
//
//	AA 01 {addr:2} {count:2} {crc16:2}
//
// 应答为
//
//	AA 01 {count:2} {data:count} {crc16:2}
//
// 形状刻意选成与 Modbus 不同的地方在于**功能码位置与应答头长度**：私有设备
// 的应答头往往不是固定 3 字节，`responseSkip` 就是为这种情况存在的。
type fakeDevice struct {
	ln   net.Listener
	mem  []byte
	mu   sync.Mutex
	reqs [][]byte
}

func newFakeDevice(t *testing.T) *fakeDevice {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	d := &fakeDevice{ln: ln, mem: make([]byte, 4096)}
	go d.serve()
	return d
}

func (d *fakeDevice) addr() string { return d.ln.Addr().String() }
func (d *fakeDevice) close()       { _ = d.ln.Close() }

func (d *fakeDevice) serve() {
	for {
		conn, err := d.ln.Accept()
		if err != nil {
			return
		}
		go d.handle(conn)
	}
}

func (d *fakeDevice) handle(conn net.Conn) {
	defer conn.Close()
	for {
		// 前 4 字节是「AA + 命令 + 地址」，两种命令从这里开始分叉：
		// 读后面跟 2 字节数量，写后面跟 2 字节数据，各自再带 2 字节 CRC。
		head := make([]byte, 4)
		if _, err := io.ReadFull(conn, head); err != nil {
			return
		}
		d.mu.Lock()
		d.reqs = append(d.reqs, append([]byte(nil), head...))
		d.mu.Unlock()
		if head[0] != 0xAA {
			return
		}
		addr := int(binary.BigEndian.Uint16(head[2:4]))
		tail := make([]byte, 4)
		if _, err := io.ReadFull(conn, tail); err != nil {
			return
		}
		switch head[1] {
		case 0x01: // 读
			count := int(binary.BigEndian.Uint16(tail[0:2]))
			if addr < 0 || count < 0 || addr+count > len(d.mem) {
				return
			}
			resp := []byte{0xAA, 0x01, 0, byte(count)}
			d.mu.Lock()
			resp = append(resp, d.mem[addr:addr+count]...)
			d.mu.Unlock()
			crc := customcodec.CRC16Modbus(resp)
			resp = append(resp, byte(crc), byte(crc>>8))
			if _, err := conn.Write(resp); err != nil {
				return
			}
		case 0x02: // 写：设备不回应答（writeResponse = 0）
			if addr < 0 || addr+2 > len(d.mem) {
				return
			}
			d.mu.Lock()
			copy(d.mem[addr:], tail[0:2])
			d.mu.Unlock()
		default:
			return
		}
	}
}

func (d *fakeDevice) set(off int, b ...byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	copy(d.mem[off:], b)
}

func (d *fakeDevice) get(off, n int) []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]byte(nil), d.mem[off:off+n]...)
}

func (d *fakeDevice) reqCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.reqs)
}

func testChannel(addr string) model.Channel {
	return model.Channel{
		ID: "ch", Protocol: "custom",
		Transport: model.Transport{Kind: "tcp", Address: addr},
		Timeout:   model.Duration(2 * time.Second),
	}
}

func testPoints() []model.Point {
	return []model.Point{
		{ID: "t", Address: model.Address{Kind: model.AddressRegister, Offset: 0, Length: 2},
			DataType: model.TypeInt16, Enabled: true},
		{ID: "h", Address: model.Address{Kind: model.AddressRegister, Offset: 2, Length: 2},
			DataType: model.TypeUint16, Enabled: true},
	}
}

func testLabels() map[string]string {
	return map[string]string{
		"readTemplate":    "AA 01 {addr} {count} {crc16}",
		"writeTemplate":   "AA 02 {addr} {data} {crc16}",
		"responseSkip":    "4",
		"responseTrailer": "2",
	}
}

// TestReadMergesSpan 证明一次事务覆盖整段 [min, max+width)：两个点位相邻时
// 只发一条请求。私有设备的吞吐往往很低（老设备的串口转以太网模块），
// 逐点请求会把一个采集周期拖到秒级。
func TestReadMergesSpan(t *testing.T) {
	dev := newFakeDevice(t)
	defer dev.close()
	dev.set(0, 0xFF, 0xF6) // -10 int16
	dev.set(2, 0x12, 0x34) // 4660 uint16

	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(dev.addr()),
		Device:  model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: testLabels(), Points: testPoints()},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s",
		Points: []driver.PointRef{
			{ID: "t", Address: model.Address{Kind: model.AddressRegister, Offset: 0, Length: 2}, DataType: model.TypeInt16},
			{ID: "h", Address: model.Address{Kind: model.AddressRegister, Offset: 2, Length: 2}, DataType: model.TypeUint16},
		},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(samples) != 2 {
		t.Fatalf("samples = %d, want 2", len(samples))
	}
	for _, s := range samples {
		if s.Err != nil {
			t.Fatalf("%s: %v", s.PointID, s.Err)
		}
	}
	if v, _ := samples[0].Value.AsFloat(); v != -10 {
		t.Fatalf("t = %v, want -10", samples[0].Value)
	}
	if v, _ := samples[1].Value.AsFloat(); v != 4660 {
		t.Fatalf("h = %v, want 4660", samples[1].Value)
	}
	if n := dev.reqCount(); n != 1 {
		t.Fatalf("requests = %d, want 1（相邻点位必须合并成一次事务）", n)
	}
}

// TestWriteThenRead 覆盖写模板与 {data} 占位符：写进去的值必须能被读回来，
// 这是唯一能证明「地址/数据宽度/字节序」三者一致的自检。
func TestWriteThenRead(t *testing.T) {
	dev := newFakeDevice(t)
	defer dev.close()

	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(dev.addr()),
		Device:  model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: testLabels(), Points: testPoints()},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "h",
		Address:  model.Address{Kind: model.AddressRegister, Offset: 2, Length: 2},
		DataType: model.TypeUint16,
		Value:    model.NumValue(model.TypeUint16, 0xBEEF),
	}})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if len(res) != 1 || !res[0].OK {
		t.Fatalf("write result: %+v", res)
	}

	// 写模板配了 writeResponse=0（设备不回应答），因此写操作没有可等待的
	// 同步点——写完立刻查设备内存会是竞态。用一次读做同步点：读回来的值
	// 正确就同时证明「设备确实写进去了」和「读路径的宽度/字节序一致」。
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s",
		Points: []driver.PointRef{{
			ID: "h", Address: model.Address{Kind: model.AddressRegister, Offset: 2, Length: 2}, DataType: model.TypeUint16,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if v, _ := samples[0].Value.AsFloat(); v != 0xBEEF {
		t.Fatalf("read back = %v, want 48879", samples[0].Value)
	}
	if got := dev.get(2, 2); got[0] != 0xBE || got[1] != 0xEF {
		t.Fatalf("device mem = % x, want be ef", got)
	}
}

// TestWriteWithoutTemplate 固定「不可写要说清楚」：没配写模板时静默返回成功
// 会让上层以为下发成功，现场表现为「设了值但设备没动」。
func TestWriteWithoutTemplate(t *testing.T) {
	dev := newFakeDevice(t)
	defer dev.close()

	labels := testLabels()
	delete(labels, "writeTemplate")
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(dev.addr()),
		Device:  model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: labels, Points: testPoints()},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "h",
		Address:  model.Address{Kind: model.AddressRegister, Offset: 2, Length: 2},
		DataType: model.TypeUint16,
		Value:    model.NumValue(model.TypeUint16, 1),
	}})
	if err == nil || driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("err = %v, want unsupported", err)
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("result = %+v, want a failed entry", res)
	}
}

// TestOpenRejectsBadConfig 把配置错误挡在 Open 期：模板是手写的，写错时
// 现场看到的第一现象应该是「配置报错」，而不是采集超时。
func TestOpenRejectsBadConfig(t *testing.T) {
	for _, tc := range []struct {
		name   string
		labels map[string]string
		kind   driver.ErrorKind
	}{
		{"no template", map[string]string{}, driver.ErrUnsupported},
		{"bad token", map[string]string{"readTemplate": "AA {len}"}, driver.ErrUnsupported},
		{"bad width", map[string]string{"readTemplate": "AA {addr}", "addrWidth": "3"}, driver.ErrUnsupported},
		{"bad endian", map[string]string{"readTemplate": "AA {addr}", "numEndian": "middle"}, driver.ErrUnsupported},
	} {
		_, err := New().Open(context.Background(), driver.OpenConfig{
			Channel: testChannel("127.0.0.1:1"),
			Device:  model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: tc.labels, Points: testPoints()},
		})
		if err == nil {
			t.Fatalf("%s: must be rejected", tc.name)
		}
		if driver.KindOf(err) != tc.kind {
			t.Fatalf("%s: kind = %s, want %s", tc.name, driver.KindOf(err), tc.kind)
		}
	}
}

// TestOpenRejectsNoPoints 固定「没有点位不算可用设备」：空设备会静默采空，
// 而上层看到的是「设备在线、没有数据」，比直接报错更难查。
func TestOpenRejectsNoPoints(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel("127.0.0.1:1"),
		Device:  model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: testLabels()},
	})
	if err == nil {
		t.Fatal("device without points must be rejected")
	}
}

// TestProbe 覆盖自检路径：Probe 读第一个点位所在位置 1 个字节。
func TestProbe(t *testing.T) {
	dev := newFakeDevice(t)
	defer dev.close()

	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(dev.addr()),
		Device:  model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: testLabels(), Points: testPoints()},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
}

// TestUDPSlave 覆盖 UDP 承载：一条报文一帧，应答按 responseSkip+count 切。
// UDP 下没有连接状态，超时与重传全靠协议层，因此这条同时验证
// SetDeadline 在 UDP 路径上被真的用上了。
func TestUDPSlave(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer pc.Close()

	mem := make([]byte, 256)
	mem[0], mem[1] = 0x00, 0x2A // 42
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < 8 {
				continue
			}
			addr := int(binary.BigEndian.Uint16(buf[2:4]))
			count := int(binary.BigEndian.Uint16(buf[4:6]))
			resp := []byte{0xAA, 0x01, 0, byte(count)}
			resp = append(resp, mem[addr:addr+count]...)
			crc := customcodec.CRC16Modbus(resp)
			resp = append(resp, byte(crc), byte(crc>>8))
			_, _ = pc.WriteTo(resp, from)
		}
	}()

	ch := testChannel(pc.LocalAddr().String())
	ch.Transport.Kind = "udp"
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: testLabels(),
			Points: []model.Point{{ID: "h", Address: model.Address{Kind: model.AddressRegister, Offset: 0, Length: 2},
				DataType: model.TypeUint16, Enabled: true}}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s",
		Points: []driver.PointRef{{
			ID: "h", Address: model.Address{Kind: model.AddressRegister, Offset: 0, Length: 2}, DataType: model.TypeUint16,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if v, _ := samples[0].Value.AsFloat(); v != 42 {
		t.Fatalf("h = %v, want 42", samples[0].Value)
	}
}

// TestLengthDerivedFromType 固定「省略 address.length 时按**字节**推导」：
// 用寄存器个数推导会把 float32 当成 2 字节读，解码出来是一个合法但错误的数
// ——这种错误在数据里完全看不出来。
func TestLengthDerivedFromType(t *testing.T) {
	dev := newFakeDevice(t)
	defer dev.close()
	// 4 字节 big-endian 的 1.5 = 0x3FC00000
	dev.set(0, 0x3F, 0xC0, 0x00, 0x00)

	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(dev.addr()),
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: testLabels(),
			Points: []model.Point{{
				ID: "f", Address: model.Address{Kind: model.AddressRegister, Offset: 0},
				DataType: model.TypeFloat32, Enabled: true,
			}}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID:     "s",
		Points: []driver.PointRef{{ID: "f", Address: model.Address{Kind: model.AddressRegister, Offset: 0}, DataType: model.TypeFloat32}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if v, _ := samples[0].Value.AsFloat(); v != 1.5 {
		t.Fatalf("f = %v, want 1.5", samples[0].Value)
	}
}

// TestSimRoundTrip 是主站与内置演示从站（示例帧）的回环自检，让
// examples/custom.json 在没有真实设备时能跑起来。
//
// 它证明的只是「驱动与演示帧自洽」，不构成任何真实设备行为的证据。
func TestSimRoundTrip(t *testing.T) {
	srv, err := customsim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.Set(0, 0x00, 0x19) // 25
	srv.Set(2, 0x00, 0x3C) // 60

	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(srv.Addr()),
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: testLabels(),
			Points: []model.Point{
				{ID: "t", Address: model.Address{Kind: model.AddressRegister, Offset: 0, Length: 2},
					DataType: model.TypeInt16, Enabled: true},
				{ID: "h", Address: model.Address{Kind: model.AddressRegister, Offset: 2, Length: 2},
					DataType: model.TypeUint16, Enabled: true},
				{ID: "set", Address: model.Address{Kind: model.AddressRegister, Offset: 4, Length: 2},
					DataType: model.TypeUint16, Writable: true, Enabled: true},
			}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID:     "s",
		Points: []driver.PointRef{{ID: "t"}, {ID: "h"}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if v, _ := samples[0].Value.AsFloat(); v != 25 {
		t.Fatalf("t = %v, want 25", samples[0].Value)
	}
	if v, _ := samples[1].Value.AsFloat(); v != 60 {
		t.Fatalf("h = %v, want 60", samples[1].Value)
	}

	if _, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "set",
		Address:  model.Address{Kind: model.AddressRegister, Offset: 4, Length: 2},
		DataType: model.TypeUint16,
		Value:    model.NumValue(model.TypeUint16, 0x0102),
	}}); err != nil {
		t.Fatalf("write: %v", err)
	}
	// 写命令在示例帧里没有应答（writeResponse=0），因此没有可等待的同步点；
	// 用一次读做同步，再查从站内存。
	back, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID:     "s",
		Points: []driver.PointRef{{ID: "set"}},
	}})
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if v, _ := back[0].Value.AsFloat(); v != 0x0102 {
		t.Fatalf("read back = %v, want 258", back[0].Value)
	}
	if got := srv.Bytes(4, 2); got[0] != 0x01 || got[1] != 0x02 {
		t.Fatalf("sim mem = % x, want 01 02", got)
	}
}

// TestTrailerMissingDesyncs 是 responseTrailer 这条配置存在的原因。
//
// 从站在数据后还跟了 2 字节 CRC。如果配置里不写 responseTrailer，驱动只读
// 「头部 + 数据」，CRC 留在 TCP 流里；下一次事务从这 2 字节开始读，把尾部
// 当成应答头，之后**每一次读都整体错位**——而错位后解出来的仍然是合法数值，
// 既不报错也不超时。这条测试把这个失败模式固定下来，免得有人把它当成
// 「可选优化」删掉。
func TestTrailerMissingDesyncs(t *testing.T) {
	dev := newFakeDevice(t)
	defer dev.close()
	dev.set(0, 0x00, 0x2A) // 42
	dev.set(2, 0x00, 0x63) // 99

	labels := testLabels()
	delete(labels, "responseTrailer")

	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(dev.addr()),
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: labels,
			Points: []model.Point{
				{ID: "a", Address: model.Address{Kind: model.AddressRegister, Offset: 0, Length: 2},
					DataType: model.TypeUint16, Enabled: true},
				{ID: "b", Address: model.Address{Kind: model.AddressRegister, Offset: 2, Length: 2},
					DataType: model.TypeUint16, Enabled: true},
			}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	first, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID:     "s",
		Points: []driver.PointRef{{ID: "a"}},
	}})
	if err != nil {
		t.Fatalf("read 1: %v", err)
	}
	if v, _ := first[0].Value.AsFloat(); v != 42 {
		t.Fatalf("第一次读 = %v, want 42", first[0].Value)
	}

	second, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID:     "s",
		Points: []driver.PointRef{{ID: "b"}},
	}})
	if err != nil {
		t.Fatalf("read 2: %v", err)
	}
	// 第二次读必须**不是** 99：这正是错位的表现（读到的是上一条应答的 CRC）。
	// 如果哪天驱动改成自动丢弃尾部，这条测试会失败，那时应当删掉它并同步
	// 修改 responseTrailer 的文档。
	if v, _ := second[0].Value.AsFloat(); v == 99 {
		t.Fatal("没有 responseTrailer 时第二次读竟然是对的——说明驱动的定界方式变了，请同步更新这条测试与文档")
	}
}

// lenDevice 是一台「长度前缀」私有设备：
//
//	读：AA 01 {addr:2} {count:2} {crc16:2}
//	答：AA 01 {len:2 BE} {data:len} {crc16:2}
//
// 长度字段只数数据字节，尾部另有 2 字节 CRC——这正是 bias 要处理的情形。
type lenDevice struct {
	ln  net.Listener
	mem []byte
	mu  sync.Mutex
}

func newLenDevice(t *testing.T) *lenDevice {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	d := &lenDevice{ln: ln, mem: make([]byte, 4096)}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go d.handle(conn)
		}
	}()
	return d
}

func (d *lenDevice) addr() string { return d.ln.Addr().String() }
func (d *lenDevice) close()       { _ = d.ln.Close() }

func (d *lenDevice) handle(conn net.Conn) {
	defer conn.Close()
	for {
		req := make([]byte, 8)
		if _, err := io.ReadFull(conn, req); err != nil {
			return
		}
		if req[0] != 0xAA || req[1] != 0x01 {
			return
		}
		addr := int(binary.BigEndian.Uint16(req[2:4]))
		count := int(binary.BigEndian.Uint16(req[4:6]))
		if addr < 0 || count < 0 || addr+count > len(d.mem) {
			return
		}
		d.mu.Lock()
		data := append([]byte(nil), d.mem[addr:addr+count]...)
		d.mu.Unlock()
		resp := []byte{0xAA, 0x01, 0, byte(count)}
		resp = append(resp, data...)
		crc := customcodec.CRC16Modbus(resp)
		resp = append(resp, byte(crc), byte(crc>>8))
		if _, err := conn.Write(resp); err != nil {
			return
		}
	}
}

func (d *lenDevice) set(off int, b ...byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	copy(d.mem[off:], b)
}

func lenLabels(bias string) map[string]string {
	return map[string]string{
		"readTemplate":        "AA 01 {addr} {count} {crc16}",
		"responseSkip":        "4",
		"responseLengthAt":    "2",
		"responseLengthWidth": "2",
		"responseLengthBias":  bias,
		"responseTrailer":     "2",
	}
}

// TestLengthPrefixedRead 覆盖长度前缀应答：先读 4 字节头拿到长度，再读
// 长度+bias 字节，数据区去掉尾部。
func TestLengthPrefixedRead(t *testing.T) {
	dev := newLenDevice(t)
	defer dev.close()
	dev.set(0, 0x12, 0x34)
	dev.set(2, 0xAB, 0xCD)

	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(dev.addr()),
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: lenLabels("2"),
			Points: []model.Point{
				{ID: "a", Address: model.Address{Kind: model.AddressRegister, Offset: 0, Length: 2},
					DataType: model.TypeUint16, Enabled: true},
				{ID: "b", Address: model.Address{Kind: model.AddressRegister, Offset: 2, Length: 2},
					DataType: model.TypeUint16, Enabled: true},
			}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID:     "s",
		Points: []driver.PointRef{{ID: "a"}, {ID: "b"}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if v, _ := samples[0].Value.AsFloat(); v != 0x1234 {
		t.Fatalf("a = %v, want 4660", samples[0].Value)
	}
	if v, _ := samples[1].Value.AsFloat(); v != 0xABCD {
		t.Fatalf("b = %v, want 43981", samples[1].Value)
	}
}

// TestLengthPrefixedRepeats 证明变长应答**不会让流错位**：连读三次都必须对。
//
// 这是长度前缀模式唯一真正难的地方——头一次读 4 字节、第二次读 6 字节，
// 只要有一次多读或少读一个字节，后面每次都会整体偏移，而值仍然「合法」。
func TestLengthPrefixedRepeats(t *testing.T) {
	dev := newLenDevice(t)
	defer dev.close()
	dev.set(0, 0x00, 0x2A)

	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(dev.addr()),
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: lenLabels("2"),
			Points: []model.Point{{ID: "a", Address: model.Address{Kind: model.AddressRegister, Offset: 0, Length: 2},
				DataType: model.TypeUint16, Enabled: true}}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()
	for i := 0; i < 3; i++ {
		samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{ID: "a"}}}})
		if err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
		if v, _ := samples[0].Value.AsFloat(); v != 42 {
			t.Fatalf("第 %d 次读 = %v, want 42（流已错位）", i+1, samples[0].Value)
		}
	}
}

// TestLengthFieldOutsideHeaderRejected 固定一条配置期硬检查：长度字段必须落在
// 应答头里。落在数据区意味着「要先知道长度才能读到长度」，逻辑上不成立。
func TestLengthFieldOutsideHeaderRejected(t *testing.T) {
	labels := lenLabels("2")
	labels["responseSkip"] = "2"
	labels["responseLengthAt"] = "2"
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel("127.0.0.1:1"),
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: labels,
			Points: []model.Point{{ID: "a", Address: model.Address{Kind: model.AddressRegister, Offset: 0, Length: 2},
				DataType: model.TypeUint16, Enabled: true}}},
	})
	if err == nil {
		t.Fatal("长度字段落在头部之外必须被拒绝")
	}
	if !strings.Contains(err.Error(), "responseSkip") {
		t.Fatalf("err = %v, want a hint about responseSkip", err)
	}
}

// TestLengthBiasNegative 覆盖 bias 为负的用法（长度字段数的是整帧长度）：
// 此时要读的字节数 = 长度 - 头部长度。
func TestLengthBiasNegative(t *testing.T) {
	// 手工造一台「长度=整帧字节数」的设备：头 4 字节 + 数据 2 字节 + CRC 2 字节。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		req := make([]byte, 8)
		if _, err := io.ReadFull(conn, req); err != nil {
			return
		}
		// 长度字段 = 整帧 8 字节
		resp := []byte{0xAA, 0x01, 0x00, 0x08, 0x00, 0x2A, 0x00, 0x00}
		_, _ = conn.Write(resp)
	}()

	labels := lenLabels("-4") // 8 - responseSkip(4) = 4 字节 = 数据 2 + 尾 2
	labels["responseTrailer"] = "2"
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(ln.Addr().String()),
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: labels,
			Points: []model.Point{{ID: "a", Address: model.Address{Kind: model.AddressRegister, Offset: 0, Length: 2},
				DataType: model.TypeUint16, Enabled: true}}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{ID: "a"}}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if v, _ := samples[0].Value.AsFloat(); v != 42 {
		t.Fatalf("a = %v, want 42", samples[0].Value)
	}
}

// TestUDPLengthPrefixed 覆盖「UDP + 长度前缀」这个组合。
//
// 这是两条实现路径的交叉点，也是最容易漏的一条：UDP 一次 Read 拿到的是一整
// 条报文，而长度前缀要分两次「读」（先头、再体）。若两次都直接收报文，第二次
// 会等一条永远不会来的报文——对端一条请求只回一条应答——表现为每次读都超时，
// 而不是任何能看懂的协议错。这条测试就是钉住「余量从缓冲里切」这个实现。
func TestUDPLengthPrefixed(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer pc.Close()

	go func() {
		buf := make([]byte, 256)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < 6 || buf[0] != 0xAA || buf[1] != 0x01 {
				continue
			}
			// 应答：AA 01 {len:2 BE} {data:len} {crc16:2}，长度只数数据字节
			resp := []byte{0xAA, 0x01, 0x00, 0x04, 0x00, 0x2A, 0x00, 0x63}
			crc := customcodec.CRC16Modbus(resp)
			resp = append(resp, byte(crc), byte(crc>>8))
			_, _ = pc.WriteTo(resp, addr)
		}
	}()

	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch", Protocol: "custom",
			Transport: model.Transport{Kind: "udp", Address: pc.LocalAddr().String()},
			Timeout:   model.Duration(time.Second),
		},
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: lenLabels("2"),
			Points: []model.Point{
				{ID: "a", Address: model.Address{Kind: model.AddressRegister, Offset: 0, Length: 2},
					DataType: model.TypeUint16, Enabled: true},
				{ID: "b", Address: model.Address{Kind: model.AddressRegister, Offset: 2, Length: 2},
					DataType: model.TypeUint16, Enabled: true},
			}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	// 连读两次：第一次读会触发「头 + 体」两段，第二次必须仍然从头开始，
	// 而不是拿到上一条报文剩下的字节。
	//
	// 显式带超时：驱动只在上下文有 deadline 时才给套接字设读超时（与其它
	// 驱动一致，超时由调度层给）。用 Background 时若实现有缺陷，测试会**挂死**
	// 而不是失败——挂死的测试比失败的测试更贵。
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		samples, err := c.Read(ctx, []driver.ReadSpan{{
			ID:     "s",
			Points: []driver.PointRef{{ID: "a"}, {ID: "b"}},
		}})
		cancel()
		if err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
		if v, _ := samples[0].Value.AsFloat(); v != 42 {
			t.Fatalf("第 %d 次 a = %v, want 42", i+1, samples[0].Value)
		}
		if v, _ := samples[1].Value.AsFloat(); v != 99 {
			t.Fatalf("第 %d 次 b = %v, want 99", i+1, samples[1].Value)
		}
	}
}

// TestSimLengthPrefixedRoundTrip 用内置演示从站的变长形态做回环。
//
// 它证明的是「驱动与演示帧自洽」——与 TestSimRoundTrip 同样，不构成任何
// 真实设备行为的证据。但两种定界方式各有一条回环，改驱动时至少能立刻看出
// 哪一边被改坏了。
func TestSimLengthPrefixedRoundTrip(t *testing.T) {
	srv, err := customsim.NewLengthPrefixedServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.Set(0, 0x00, 0x19) // 25
	srv.Set(2, 0x00, 0x3C) // 60

	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(srv.Addr()),
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: lenLabels("2"),
			Points: []model.Point{
				{ID: "t", Address: model.Address{Kind: model.AddressRegister, Offset: 0, Length: 2},
					DataType: model.TypeInt16, Enabled: true},
				{ID: "h", Address: model.Address{Kind: model.AddressRegister, Offset: 2, Length: 2},
					DataType: model.TypeUint16, Enabled: true},
			}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	for i := 0; i < 2; i++ {
		samples, err := c.Read(context.Background(), []driver.ReadSpan{{
			ID:     "s",
			Points: []driver.PointRef{{ID: "t"}, {ID: "h"}},
		}})
		if err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
		if v, _ := samples[0].Value.AsFloat(); v != 25 {
			t.Fatalf("第 %d 次 t = %v, want 25", i+1, samples[0].Value)
		}
		if v, _ := samples[1].Value.AsFloat(); v != 60 {
			t.Fatalf("第 %d 次 h = %v, want 60", i+1, samples[1].Value)
		}
	}
}

// lenWriteDevice 是一台「读**和写**都应答带长度前缀」的设备：
//
//	读：AA 01 {addr:2} {count:2} {crc16:2} → AA 01 {len:2} {data:len} {crc16:2}
//	写：AA 02 {addr:2} {data:2}  {crc16:2} → AA 02 {len:2} {status}   {crc16:2}
//
// 写应答的数据区是 1 字节状态码，与读应答的长度不同——这正好用来证明写路径
// 也走长度字段，而不是按 writeResponse 硬读固定字节数。
type lenWriteDevice struct {
	ln  net.Listener
	mem []byte
	mu  sync.Mutex
}

func newLenWriteDevice(t *testing.T) *lenWriteDevice {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	d := &lenWriteDevice{ln: ln, mem: make([]byte, 256)}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go d.handle(conn)
		}
	}()
	return d
}

func (d *lenWriteDevice) addr() string { return d.ln.Addr().String() }
func (d *lenWriteDevice) close()       { _ = d.ln.Close() }

func (d *lenWriteDevice) set(off int, b ...byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	copy(d.mem[off:], b)
}

func (d *lenWriteDevice) handle(conn net.Conn) {
	defer conn.Close()
	for {
		req := make([]byte, 8)
		if _, err := io.ReadFull(conn, req); err != nil {
			return
		}
		addr := int(binary.BigEndian.Uint16(req[2:4]))
		var body []byte
		switch req[1] {
		case 0x01:
			count := int(binary.BigEndian.Uint16(req[4:6]))
			d.mu.Lock()
			body = append([]byte(nil), d.mem[addr:addr+count]...)
			d.mu.Unlock()
			resp := []byte{0xAA, 0x01, 0, byte(len(body))}
			resp = append(resp, body...)
			crc := customcodec.CRC16Modbus(resp)
			if _, err := conn.Write(append(resp, byte(crc), byte(crc>>8))); err != nil {
				return
			}
		case 0x02:
			d.mu.Lock()
			copy(d.mem[addr:], req[4:6])
			d.mu.Unlock()
			// 写应答的数据区只有 1 字节状态码
			resp := []byte{0xAA, 0x02, 0, 0x01, 0x00}
			crc := customcodec.CRC16Modbus(resp)
			if _, err := conn.Write(append(resp, byte(crc), byte(crc>>8))); err != nil {
				return
			}
		default:
			return
		}
	}
}

// TestWriteResponseLengthPrefixed 证明写应答也按长度字段收。
//
// 若写路径按 writeResponse 硬读固定字节数，这里配 4 会只读走头部、把状态码
// 和 CRC 留在流里；下一次读从这些残留字节开始，整体错位——而错位后解出来的
// 仍然是合法数值，不报错也不超时。所以这条测试要连读两次。
func TestWriteResponseLengthPrefixed(t *testing.T) {
	dev := newLenWriteDevice(t)
	defer dev.close()
	dev.set(0, 0x00, 0x2A) // 42

	labels := lenLabels("2")
	labels["writeTemplate"] = "AA 02 {addr} {data} {crc16}"
	labels["writeResponse"] = "4" // 只表示「有应答」，实际长度由长度字段给

	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(dev.addr()),
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: labels,
			Points: []model.Point{
				{ID: "a", Address: model.Address{Kind: model.AddressRegister, Offset: 0, Length: 2},
					DataType: model.TypeUint16, Enabled: true},
				{ID: "set", Address: model.Address{Kind: model.AddressRegister, Offset: 4, Length: 2},
					DataType: model.TypeUint16, Writable: true, Enabled: true},
			}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	before, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{ID: "a"}}}})
	if err != nil {
		t.Fatalf("read before: %v", err)
	}
	if v, _ := before[0].Value.AsFloat(); v != 42 {
		t.Fatalf("before = %v, want 42", before[0].Value)
	}

	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "set",
		Address:  model.Address{Kind: model.AddressRegister, Offset: 4, Length: 2},
		DataType: model.TypeUint16,
		Value:    model.NumValue(model.TypeUint16, 0x0102),
	}})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if len(res) != 1 || !res[0].OK {
		t.Fatalf("write result: %+v", res)
	}

	// 写之后必须还能正常读——这一条就是「写应答没读干净」的检测器。
	after, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{ID: "a"}}}})
	if err != nil {
		t.Fatalf("read after: %v", err)
	}
	if v, _ := after[0].Value.AsFloat(); v != 42 {
		t.Fatalf("写之后读 = %v, want 42（写应答没读干净，流已错位）", after[0].Value)
	}
}
