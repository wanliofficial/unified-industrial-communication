package pcccserial

import (
	"context"
	"sync"
	"testing"
	"time"

	pccccodec "uic/internal/codec/pccc"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

// fakeSlave 是 transport.Stream 的 DF1 从站替身：Write 解析主站帧并回
// 「DLE ACK + 应答帧」，ReadFull 从入站缓冲出队。
type fakeSlave struct {
	mu        sync.Mutex
	in        []byte
	store     map[uint32]int32 // key = file<<16 | element
	full      bool
	lastWrite []byte
	pending   []byte // 半双工：已 ACK、等待被轮询取走的应答帧
}

func (f *fakeSlave) Write(p []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// 半双工轮询 DLE ENQ STN BCC：有挂起应答则发出，否则回 EOT。
	if len(p) >= 2 && p[0] == df1DLE && p[1] == df1ENQ {
		if len(f.pending) > 0 {
			f.in = append(f.in, f.pending...)
			f.pending = nil
		} else {
			f.in = append(f.in, df1DLE, df1EOT)
		}
		return nil
	}
	// 主站的控制符号（ACK/NAK）无需回应。
	if len(p) == 2 && p[0] == df1DLE && (p[1] == df1ACK || p[1] == df1NAK) {
		return nil
	}
	cp := append([]byte(nil), p...)
	f.lastWrite = cp
	dst, src, cmd, tns, data, err := pccccodec.ParseFrame(cp, pccccodec.ChecksumBCC, f.full)
	if err != nil {
		return nil // 忽略坏帧
	}
	replyData := f.handle(data)
	reply, err := pccccodec.BuildFrame(src, dst, cmd, tns, replyData, pccccodec.ChecksumBCC, f.full)
	if err != nil {
		return nil
	}
	if f.full {
		f.in = append(f.in, df1DLE, df1ACK)
		f.in = append(f.in, reply...)
	} else {
		// 半双工：先 ACK，应答帧挂起等主站轮询取走。
		f.pending = reply
		f.in = append(f.in, df1DLE, df1ACK)
	}
	return nil
}

// handle 处理 PCCC 数据区 data = [FNC, byteCount, file, fileType, elem, sub, count, ...]。
func (f *fakeSlave) handle(data []byte) []byte {
	if len(data) >= 7 && data[0] == pccccodec.FncTypedRead {
		file := data[2]
		elem := data[4]
		v := f.store[uint32(file)<<16|uint32(elem)]
		return []byte{0x00, 0x00, byte(v), byte(v >> 8)}
	}
	if len(data) >= 7 && data[0] == pccccodec.FncTypedWrite {
		file := data[2]
		elem := data[4]
		// data = [FNC, byteCount, file, fileType, elem, sub, count, data...]，
		// 写值从小端字序列的 data[7:] 开始。
		if len(data) >= 9 {
			f.store[uint32(file)<<16|uint32(elem)] = int32(int16(uint16(data[7]) | uint16(data[8])<<8))
		}
		return []byte{0x00, 0x00}
	}
	return []byte{0xF0, 0x00} // 非法请求
}

func (f *fakeSlave) ReadFull(n int) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.in) < n {
		return nil, timeoutErr{}
	}
	b := append([]byte(nil), f.in[:n]...)
	f.in = f.in[n:]
	return b, nil
}

func (f *fakeSlave) Close() error                  { return nil }
func (f *fakeSlave) SetDeadline(t time.Time) error { return nil }
func (f *fakeSlave) Drain() error                  { return nil }

func openFake(t *testing.T, path string, slave *fakeSlave, options string) driver.Conn {
	t.Helper()
	d := newWithOpener(func(cfg transport.SerialConfig) (transport.Stream, error) { return slave, nil })
	conn, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Address: path, Baud: 19200}},
		Device:  model.Device{ID: "d1", UnitID: 1, Labels: map[string]string{"options": options}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return conn
}

func TestDriverReadsN7FullDuplex(t *testing.T) {
	slave := &fakeSlave{store: map[uint32]int32{7<<16 | 0: 4242}, full: true}
	conn := openFake(t, "/dev/fake-pccc-1", slave, "duplex=full,flowcontrol=adapter")
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := conn.Read(ctx, []driver.ReadSpan{{Points: []driver.PointRef{{
		ID:       "n7_0",
		Address:  model.Address{Kind: model.AddressRegister, Area: "N7", Offset: 0, Bit: -1},
		DataType: model.TypeInt16, Length: 1,
	}}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(samples) != 1 {
		t.Fatalf("samples = %d", len(samples))
	}
	if samples[0].Quality != model.QualityGood {
		t.Fatalf("quality = %s err=%v", samples[0].Quality, samples[0].Err)
	}
	if got := int16(samples[0].Value.Num); got != 4242 {
		t.Fatalf("N7:0 = %d, want 4242", got)
	}
}

func TestDriverReadsN7HalfDuplex(t *testing.T) {
	slave := &fakeSlave{store: map[uint32]int32{7<<16 | 0: 4242}, full: false}
	conn := openFake(t, "/dev/fake-pccc-5", slave, "duplex=half,flowcontrol=adapter")
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := conn.Read(ctx, []driver.ReadSpan{{Points: []driver.PointRef{{
		ID:       "n7_0",
		Address:  model.Address{Kind: model.AddressRegister, Area: "N7", Offset: 0, Bit: -1},
		DataType: model.TypeInt16, Length: 1,
	}}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := int16(samples[0].Value.Num); got != 4242 {
		t.Fatalf("N7:0 = %d, want 4242", got)
	}
}

func TestDriverReadsBit(t *testing.T) {
	slave := &fakeSlave{store: map[uint32]int32{3<<16 | 0: 0x0008}, full: true}
	conn := openFake(t, "/dev/fake-pccc-2", slave, "duplex=full,flowcontrol=adapter")
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := conn.Read(ctx, []driver.ReadSpan{{Points: []driver.PointRef{{
		ID:       "b3_0_3",
		Address:  model.Address{Kind: model.AddressRegister, Area: "B3", Offset: 0, Bit: 3},
		DataType: model.TypeBool, Length: 1,
	}}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !samples[0].Value.Bool {
		t.Fatalf("B3:0/3 = false, want true (value %v)", samples[0].Value)
	}
}

func TestDriverWritesN7(t *testing.T) {
	slave := &fakeSlave{store: map[uint32]int32{}, full: true}
	conn := openFake(t, "/dev/fake-pccc-3", slave, "duplex=full,flowcontrol=adapter")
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
	if got := slave.store[7<<16|1]; got != 1234 {
		t.Fatalf("slave N7:1 = %d, want 1234", got)
	}
}

func TestDriverWriteRejectsBit(t *testing.T) {
	slave := &fakeSlave{store: map[uint32]int32{}, full: true}
	conn := openFake(t, "/dev/fake-pccc-4", slave, "duplex=full,flowcontrol=adapter")
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := conn.Write(ctx, []driver.WriteRequest{{
		PointID:  "b3_0_3",
		Address:  model.Address{Kind: model.AddressRegister, Area: "B3", Offset: 0, Bit: 3},
		DataType: model.TypeBool,
		Value:    model.BoolValue(true),
	}})
	if err == nil {
		t.Fatal("bit write must be rejected explicitly")
	}
	if res[0].OK {
		t.Fatal("bit write result must be not-OK")
	}
}
