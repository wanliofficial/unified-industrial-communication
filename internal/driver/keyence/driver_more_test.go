package keyence

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"uic/internal/codec/keyence"
	"uic/internal/driver"
	"uic/internal/model"
)

// 本文件补 driver_test.go 未覆盖的错误/边界分支：用可编程链路注入内置从站
// 不会产生、但现场会出现的异常应答（错误码、坏帧、字数不符），模拟链路
// 写失败/读超时/中途断线，并直测纯函数。

// ---------------------------------------------------------------------------
// 更强的脚本链路：按调用次数返回应答，可注入写/读错误、记录截止时间。
// ---------------------------------------------------------------------------

type progLink struct {
	mu       sync.Mutex
	buf      []byte
	calls    int
	respond  func(call int, req []byte) []byte
	writeErr error
	readErr  error
	dl       time.Time
	dlSet    bool
}

func (l *progLink) Write(p []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	if l.writeErr != nil {
		return l.writeErr
	}
	if l.respond != nil {
		l.buf = append(l.buf, l.respond(l.calls, append([]byte(nil), p...))...)
	}
	return nil
}

func (l *progLink) ReadFull(n int) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buf) < n {
		if l.readErr != nil {
			return nil, l.readErr
		}
		return nil, net.ErrClosed
	}
	out := append([]byte(nil), l.buf[:n]...)
	l.buf = l.buf[n:]
	return out, nil
}

func (l *progLink) SetDeadline(t time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dl = t
	l.dlSet = true
	return nil
}
func (l *progLink) Drain() error { return nil }
func (l *progLink) Lock()        {}
func (l *progLink) Unlock()      {}
func (l *progLink) Close() error { return nil }

func progConn(l *progLink) *conn {
	return &conn{link: l, opt: Options{Gap: 0, Handshake: true}, devID: "plc1", timeout: time.Second}
}

func reply(frame []byte) *progLink {
	return &progLink{respond: func(int, []byte) []byte { return frame }}
}

// ---------------------------------------------------------------------------
// Read：取消、链路失败中途、首点未知区
// ---------------------------------------------------------------------------

func TestReadCanceledContextMarksRemaining(t *testing.T) {
	// ctx 在读循环前已取消：剩余 span 的点位都要标失败，整轮报超时。
	srv := newSim(t)
	c := open(t, srv)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "s1", Points: []driver.PointRef{wordRef("dm0", "dm", 0, 1)}},
		{ID: "s2", Points: []driver.PointRef{wordRef("dm1", "dm", 1, 1)}},
	})
	if err == nil {
		t.Fatal("已取消 ctx 的读应报错")
	}
	if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 2 {
		t.Fatalf("got %d samples, want 2", len(got))
	}
	for _, s := range got {
		if s.Err == nil {
			t.Fatalf("%s 应失败: %+v", s.PointID, s)
		}
	}
}

func TestReadLinkFailureStopsRemainingSpans(t *testing.T) {
	// 第一 span 读时链路断（脚本链路无应答）→ 后续 span 全部标失败。
	c := progConn(&progLink{respond: func(int, []byte) []byte { return nil }})
	got, err := c.Read(context.Background(), []driver.ReadSpan{
		{ID: "s1", Points: []driver.PointRef{wordRef("dm0", "dm", 0, 1)}},
		{ID: "s2", Points: []driver.PointRef{wordRef("dm1", "dm", 1, 1)}},
	})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("断链应上抛链路错: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d samples, want 2", len(got))
	}
	for _, s := range got {
		if s.Err == nil {
			t.Fatalf("%s 应失败", s.PointID)
		}
	}
}

func TestReadSpanFirstPointUnknownArea(t *testing.T) {
	// 首点区名未知：readSpan 第一处 areaOf 就报地址错。
	c := progConn(reply(nil))
	got, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{{
			ID: "bad", Address: model.Address{Kind: model.AddressRegister, Area: "zzz", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
		}},
	}})
	if err == nil {
		t.Fatal("未知区应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填一个错误样本: %+v", got)
	}
}

// ---------------------------------------------------------------------------
// 继电器：排序、多段、链路失败
// ---------------------------------------------------------------------------

func TestReadRelayMultiRun(t *testing.T) {
	// R0/R1（连续一段）与 R200（另一段）：触发排序比较与多段切分。
	srv := newSim(t)
	srv.SetBit("r", 0, true)
	srv.SetBit("r", 1, false)
	srv.SetBit("r", 200, true)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{
			relayRef("r200", "r", 2, 0),
			relayRef("r0", "r", 0, 0),
			relayRef("r1", "r", 0, 1),
		},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	goodSamples(t, got)
	byID := map[string]bool{}
	for _, s := range got {
		byID[s.PointID] = s.Value.Bool
	}
	if !byID["r0"] || byID["r1"] || !byID["r200"] {
		t.Fatalf("继电器值错误: %+v", byID)
	}
}

func TestReadRelayLinkFailure(t *testing.T) {
	// 读继电器段时链路断：该段点位标失败并立即返回。
	c := progConn(&progLink{respond: func(int, []byte) []byte { return nil }})
	got, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{relayRef("r0", "r", 0, 0)},
	}})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("断链应上抛链路错: %v", err)
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填错误样本: %+v", got)
	}
}

func TestReadRelayErrorCodeContinues(t *testing.T) {
	// 读继电器段收到错误码（地址错）：标失败但继续（不是链路错）。
	c := progConn(reply(keyence.BuildError(keyence.ErrDeviceRange)))
	got, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{relayRef("r0", "r", 0, 0)},
	}})
	if err == nil {
		t.Fatal("错误码应答应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填错误样本: %+v", got)
	}
}

// ---------------------------------------------------------------------------
// 字区布尔：连续字、错误码
// ---------------------------------------------------------------------------

func TestReadBoolWordsConsecutive(t *testing.T) {
	// dm0.bit0 与 dm1.bit0 连续：按字去重后 [0,1] 一段读。
	srv := newSim(t)
	srv.SetWord("dm", 0, 0x0001)
	srv.SetWord("dm", 1, 0x0000)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{
			{ID: "b0", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 1, Bit: 0}, DataType: model.TypeBool},
			{ID: "b1", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 1, Length: 1, Bit: 0}, DataType: model.TypeBool},
		},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	goodSamples(t, got)
	byID := map[string]bool{}
	for _, s := range got {
		byID[s.PointID] = s.Value.Bool
	}
	if !byID["b0"] || byID["b1"] {
		t.Fatalf("bool words 值错误: %+v", byID)
	}
}

func TestReadBoolWordsErrorCode(t *testing.T) {
	c := progConn(reply(keyence.BuildError(keyence.ErrDeviceRange)))
	got, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{
			{ID: "b0", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 1, Bit: 0}, DataType: model.TypeBool},
		},
	}})
	if err == nil {
		t.Fatal("错误码应答应报错")
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填错误样本: %+v", got)
	}
}

func TestReadBoolWordsLinkFailure(t *testing.T) {
	c := progConn(&progLink{respond: func(int, []byte) []byte { return nil }})
	got, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{
			{ID: "b0", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 1, Bit: 0}, DataType: model.TypeBool},
		},
	}})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("断链应上抛链路错: %v", err)
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填错误样本: %+v", got)
	}
}

// ---------------------------------------------------------------------------
// 数值：32/64 位宽、错误码、链路失败、解码错
// ---------------------------------------------------------------------------

func TestReadNumeric32And64(t *testing.T) {
	// uint32/float32（class1）与 uint64/float64（class2）走 .D / 2×.D。
	srv := newSim(t)
	c := open(t, srv)
	if res, err := c.Write(ctx(), []driver.WriteRequest{
		{PointID: "u32", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 2, Bit: -1},
			DataType: model.TypeUint32, Value: model.NumValue(model.TypeUint32, 0x12345678)},
		{PointID: "f32", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 2, Length: 2, Bit: -1},
			DataType: model.TypeFloat32, Value: model.NumValue(model.TypeFloat32, 3.5)},
		{PointID: "u64", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 4, Length: 4, Bit: -1},
			DataType: model.TypeUint64, Value: model.NumValue(model.TypeUint64, 0x1122334455667788)},
	}); err != nil {
		t.Fatalf("write: %v", err)
	} else {
		for _, r := range res {
			if !r.OK {
				t.Fatalf("write %s: %v", r.PointID, r.Err)
			}
		}
	}
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{
			{ID: "u32", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 2, Bit: -1}, DataType: model.TypeUint32},
			{ID: "f32", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 2, Length: 2, Bit: -1}, DataType: model.TypeFloat32},
			{ID: "u64", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 4, Length: 4, Bit: -1}, DataType: model.TypeUint64},
		},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	goodSamples(t, got)
	byID := map[string]float64{}
	for _, s := range got {
		byID[s.PointID] = s.Value.Num
	}
	if byID["u32"] != 0x12345678 {
		t.Fatalf("u32 = %v", byID["u32"])
	}
	if byID["f32"] != 3.5 {
		t.Fatalf("f32 = %v", byID["f32"])
	}
	if byID["u64"] != 0x1122334455667788 {
		t.Fatalf("u64 = %v", byID["u64"])
	}
}

func TestReadNumericErrorCode(t *testing.T) {
	c := progConn(reply(keyence.BuildError(keyence.ErrDeviceRange)))
	got, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{wordRef("dm0", "dm", 0, 1)},
	}})
	if err == nil {
		t.Fatal("错误码应答应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填错误样本: %+v", got)
	}
}

func TestReadNumericLinkFailure(t *testing.T) {
	c := progConn(&progLink{respond: func(int, []byte) []byte { return nil }})
	got, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{wordRef("dm0", "dm", 0, 1)},
	}})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("断链应上抛链路错: %v", err)
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填错误样本: %+v", got)
	}
}

func TestReadMultiErrorKeepsFirstSampleError(t *testing.T) {
	// 两个点同一帧读失败：countGood 只记住第一个样本错误，后续错误不覆盖它。
	c := progConn(reply(keyence.BuildError(keyence.ErrDeviceRange)))
	got, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{
			wordRef("dm0", "dm", 0, 1),
			wordRef("dm1", "dm", 1, 1),
		},
	}})
	if err == nil {
		t.Fatal("整轮失败必须报错")
	}
	if len(got) != 2 {
		t.Fatalf("got %d samples, want 2: %+v", len(got), got)
	}
	for _, s := range got {
		if s.Err == nil {
			t.Fatalf("%s 应失败: %+v", s.PointID, s)
		}
	}
}

func TestWriteWord16(t *testing.T) {
	// 16 位（class0）写走 .U：写 0x0063 应真的落盘到 DM0。
	srv := newSim(t)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{{
		PointID: "dm0", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 0x0063),
	}})
	if err != nil || !res[0].OK {
		t.Fatalf("写 16 位失败: %v %v", err, res[0].Err)
	}
	if got := srv.Word("dm", 0); got != 0x0063 {
		t.Fatalf("sim dm0 = %04X, want 0063", got)
	}
}

func TestWriteBitResetRealSim(t *testing.T) {
	// 写 false 走 RS（强制复位）：真的把继电器清掉。
	srv := newSim(t)
	srv.SetBit("r", 0, true)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{{
		PointID: "r0", Address: model.Address{Kind: model.AddressRegister, Area: "r", Offset: 0, Length: 1, Bit: 0},
		DataType: model.TypeBool, Value: model.BoolValue(false),
	}})
	if err != nil || !res[0].OK {
		t.Fatalf("位复位失败: %v %v", err, res[0].Err)
	}
	if srv.Bit("r", 0) {
		t.Fatal("RS 应把 r0 清为 false")
	}
}

func TestDeadlineDefault(t *testing.T) {
	// timeout 为 0 时回落到 3s 兜底，而不是 0（0 会被 SetDeadline 当成「立即超时」）。
	c := &conn{devID: "plc1"}
	if got := c.deadline(); got != 3*time.Second {
		t.Fatalf("deadline() = %v, want 3s", got)
	}
	c.timeout = 750 * time.Millisecond
	if got := c.deadline(); got != 750*time.Millisecond {
		t.Fatalf("deadline() = %v, want 750ms", got)
	}
}

func TestReadWord16Value(t *testing.T) {
	// 16 位数值读（class0）：dm0=0x1234 必须原样解出，验证 .H 原始位模式不被
	// 字节序翻转（0 值读不出这个错误）。
	srv := newSim(t)
	srv.SetWord("dm", 0, 0x1234)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{wordRef("dm0", "dm", 0, 1)},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	goodSamples(t, got)
	if len(got) != 1 || got[0].Value.Num != 0x1234 {
		t.Fatalf("dm0 = %v, want 0x1234", got[0].Value.Num)
	}
}

func TestReadWordErrorLeaksNoPhantomSample(t *testing.T) {
	// 回归：读字区出错时，驱动曾额外塞一个空 RawSample{}（Err=nil、Quality=""），
	// 既会被 countGood 误判为「好点」而把整轮失败伪装成成功，又会让调用方收到
	// 一个 PointID 为空的假样本。现在只能有真实点位的错误样本。
	c := progConn(reply(keyence.BuildError(keyence.ErrDeviceRange)))
	got, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{wordRef("dm0", "dm", 0, 1)},
	}})
	if err == nil {
		t.Fatal("整轮失败必须报错，不能被空样本伪装成成功")
	}
	if len(got) != 1 {
		t.Fatalf("got %d samples, want 1（不应有空样本）: %+v", len(got), got)
	}
	for _, s := range got {
		if s.PointID == "" {
			t.Fatalf("不应出现 PointID 为空的假样本: %+v", got)
		}
		if s.Err == nil {
			t.Fatalf("真实点位应带错误: %+v", s)
		}
	}
}

// ---------------------------------------------------------------------------
// readValues：构建错误 / 解码错误 / 字数不符
// ---------------------------------------------------------------------------

func TestReadValuesBuildError(t *testing.T) {
	// 越界起始地址：BuildReadSeries 本地拒绝，归为地址错。
	area, _ := keyence.Lookup("dm")
	c := progConn(reply(nil))
	if _, err := c.readValues(context.Background(), area, -1, -1, keyence.FormatH, 1, "read"); err == nil {
		t.Fatal("负起始地址应报错")
	} else if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadValuesDecodeError(t *testing.T) {
	// .H 期待 4 位十六进制；回一个非十六进制串 → 解码错，可重试。
	area, _ := keyence.Lookup("dm")
	c := progConn(reply(keyence.BuildData("ZZZZ")))
	if _, err := c.readValues(context.Background(), area, 0, -1, keyence.FormatH, 1, "read"); err == nil {
		t.Fatal("坏数据应报解码错")
	} else if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadValuesCountMismatch(t *testing.T) {
	// 请求 2 个值，只回 1 个 → 字数不符，可重试。
	area, _ := keyence.Lookup("dm")
	c := progConn(reply(keyence.BuildData("0001")))
	if _, err := c.readValues(context.Background(), area, 0, -1, keyence.FormatH, 2, "read"); err == nil {
		t.Fatal("值个数不符应报错")
	} else if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

// ---------------------------------------------------------------------------
// Write：关闭/取消/点表错误/类型/链路
// ---------------------------------------------------------------------------

func TestWriteClosedConn(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	_ = c.Close()
	res, err := c.Write(ctx(), []driver.WriteRequest{{
		PointID: "dm0", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1),
	}})
	if err == nil {
		t.Fatal("已关闭连接的写应报错")
	}
	if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 0 {
		t.Fatalf("关闭连接不应有结果: %+v", res)
	}
}

func TestWriteCanceledContext(t *testing.T) {
	srv := newSim(t)
	c := open(t, srv)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := c.Write(ctx, []driver.WriteRequest{
		{PointID: "a", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1)},
		{PointID: "b", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 1, Length: 1, Bit: -1},
			DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 2)},
	})
	if err == nil {
		t.Fatal("已取消 ctx 的写应报错")
	}
	if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 2 {
		t.Fatalf("got %d results, want 2", len(res))
	}
	for _, r := range res {
		if r.OK {
			t.Fatalf("取消后不应有成功项: %+v", res)
		}
	}
}

func TestWriteUnknownArea(t *testing.T) {
	c := progConn(reply(nil))
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "w", Address: model.Address{Kind: model.AddressRegister, Area: "zzz", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1),
	}})
	if err == nil {
		t.Fatal("未知区写应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("应回填一个失败结果: %+v", res)
	}
}

func TestWriteNumericToRelayRejected(t *testing.T) {
	// 继电器区上的数值写：明确拒绝（位区只做布尔）。
	c := progConn(reply(nil))
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "r", Address: model.Address{Kind: model.AddressRegister, Area: "r", Offset: 0, Length: 1, Bit: 0},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1),
	}})
	if err == nil {
		t.Fatal("位区数值写应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("应回填失败结果: %+v", res)
	}
}

func TestWriteBitWordAreaRejected(t *testing.T) {
	// 字区上的布尔写：无原子位写，拒绝。
	c := progConn(reply(keyence.BuildOK()))
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "b", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 1, Bit: 0},
		DataType: model.TypeBool, Value: model.BoolValue(true),
	}})
	if err == nil {
		t.Fatal("字区布尔写应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("应回填失败结果: %+v", res)
	}
}

func TestWriteBitOutOfRange(t *testing.T) {
	c := progConn(reply(keyence.BuildOK()))
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "r", Address: model.Address{Kind: model.AddressRegister, Area: "r", Offset: 0, Length: 1, Bit: 16},
		DataType: model.TypeBool, Value: model.BoolValue(true),
	}})
	if err == nil {
		t.Fatal("越界 relay bit 写应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("应回填失败结果: %+v", res)
	}
}

func TestWriteBitReset(t *testing.T) {
	// 写 false 走 BuildForceReset：脚本回 OK，应成功。
	c := progConn(reply(keyence.BuildOK()))
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "r", Address: model.Address{Kind: model.AddressRegister, Area: "r", Offset: 0, Length: 1, Bit: 0},
		DataType: model.TypeBool, Value: model.BoolValue(false),
	}})
	if err != nil || !res[0].OK {
		t.Fatalf("位复位写失败: %v %v", err, res[0].Err)
	}
}

func TestWriteBitBuildError(t *testing.T) {
	// 起始通道越界：BuildForceSet 本地拒绝，归为地址错。
	c := progConn(reply(keyence.BuildOK()))
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "r", Address: model.Address{Kind: model.AddressRegister, Area: "r", Offset: -1, Length: 1, Bit: 0},
		DataType: model.TypeBool, Value: model.BoolValue(true),
	}})
	if err == nil {
		t.Fatal("负通道位写应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("应回填失败结果: %+v", res)
	}
}

func TestWriteBitExchangeError(t *testing.T) {
	c := progConn(&progLink{writeErr: errors.New("wire down")})
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "r", Address: model.Address{Kind: model.AddressRegister, Area: "r", Offset: 0, Length: 1, Bit: 0},
		DataType: model.TypeBool, Value: model.BoolValue(true),
	}})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("位写断链应上抛链路错: %v", err)
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("应回填失败结果: %+v", res)
	}
}

func TestWriteWordsUnknownType(t *testing.T) {
	c := progConn(reply(keyence.BuildOK()))
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "s", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeString, Value: model.TextValue(model.TypeString, "abc"),
	}})
	if err == nil {
		t.Fatal("无映射类型写应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	// 必须由「无上位链路映射」守卫拦下，而不是靠 value.Encode 兜底——前者给出
	// 准确诊断，后者只是碰巧也失败。
	if !contains(err.Error(), "host-link mapping") {
		t.Fatalf("错误应点明无映射: %v", err)
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("应回填失败结果: %+v", res)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestWriteWordsRangeError(t *testing.T) {
	// uint16 写 -1：超出无符号范围 → 地址错。
	c := progConn(reply(keyence.BuildOK()))
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "dm0", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, -1),
	}})
	if err == nil {
		t.Fatal("越界值写应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("应回填失败结果: %+v", res)
	}
}

func TestWriteWordsBuildError(t *testing.T) {
	// dm 起始地址远超区上限：BuildWrite 本地拒绝，归为地址错。
	c := progConn(reply(keyence.BuildOK()))
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "dm", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 999999, Length: 1, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1),
	}})
	if err == nil {
		t.Fatal("越界地址写应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("应回填失败结果: %+v", res)
	}
}

func TestWriteWordsExchangeError(t *testing.T) {
	c := progConn(&progLink{writeErr: errors.New("wire down")})
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "dm0", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1),
	}})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("字写断链应上抛链路错: %v", err)
	}
	if len(res) != 1 || res[0].OK {
		t.Fatalf("应回填失败结果: %+v", res)
	}
}

func TestWriteWords64(t *testing.T) {
	// 64 位写：BuildWriteSeries .D [lo,hi]，脚本回 OK。
	c := progConn(reply(keyence.BuildOK()))
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "dm0", Address: model.Address{Kind: model.AddressRegister, Area: "dm", Offset: 0, Length: 4, Bit: -1},
		DataType: model.TypeUint64, Value: model.NumValue(model.TypeUint64, 0x1122334455667788),
	}})
	if err != nil || !res[0].OK {
		t.Fatalf("64 位写失败: %v %v", err, res[0].Err)
	}
}

// ---------------------------------------------------------------------------
// exchange：静默期取消、截止时间、写失败、坏帧、错误码、读超时
// ---------------------------------------------------------------------------

func TestExchangeGapCanceled(t *testing.T) {
	c := &conn{link: reply(nil), opt: Options{Gap: time.Second}, devID: "plc1", timeout: time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.exchange(ctx, []byte("RD\r"), "read"); err == nil {
		t.Fatal("静默期取消应报错")
	} else if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeUsesContextDeadline(t *testing.T) {
	l := reply(keyence.BuildOK())
	c := progConn(l)
	want := time.Now().Add(5 * time.Second).Truncate(time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), want)
	defer cancel()
	if _, err := c.exchange(ctx, []byte("ST R0\r"), "write"); err != nil {
		t.Fatalf("exchange: %v", err)
	}
	l.mu.Lock()
	got := l.dl
	set := l.dlSet
	l.mu.Unlock()
	if !set || !got.Equal(want) {
		t.Fatalf("SetDeadline = %v (set=%v), want ctx deadline %v", got, set, want)
	}
}

func TestExchangeWriteError(t *testing.T) {
	c := progConn(&progLink{writeErr: errors.New("wire down")})
	if _, err := c.exchange(context.Background(), []byte("RD\r"), "read"); err == nil {
		t.Fatal("写失败应报错")
	} else if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeErrorResponse(t *testing.T) {
	// 从站回错误码 E4（写保护）→ 权限错。
	c := progConn(reply(keyence.BuildError(keyence.ErrWriteProt)))
	if _, err := c.exchange(context.Background(), []byte("WR\r"), "write"); err == nil {
		t.Fatal("错误码应答应报错")
	} else if driver.KindOf(err) != driver.ErrPermission {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeReadTimeout(t *testing.T) {
	// 读失败且错误实现 Timeout() == true → 超时错。
	c := progConn(&progLink{readErr: timeoutErr{}})
	if _, err := c.exchange(context.Background(), []byte("RD\r"), "read"); err == nil {
		t.Fatal("读超时应报错")
	} else if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeReadContextDone(t *testing.T) {
	// ctx 在读到数据前取消：readError 应识别 ctx.Err() 报超时。
	c := progConn(&progLink{readErr: errors.New("eof")})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.exchange(ctx, []byte("RD\r"), "read"); err == nil {
		t.Fatal("ctx 取消应报错")
	} else if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeReadDisconnected(t *testing.T) {
	// 读失败且非超时/非取消 → 断链错。
	c := progConn(&progLink{readErr: errors.New("eof")})
	if _, err := c.exchange(context.Background(), []byte("RD\r"), "read"); err == nil {
		t.Fatal("读失败应报错")
	} else if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeWrongLengthFails(t *testing.T) {
	// 应答比请求期望的短：DecodeValues 报错或值数不符。
	c := progConn(reply(keyence.BuildData("ZZ")))
	area, _ := keyence.Lookup("dm")
	if _, err := c.readValues(context.Background(), area, 0, -1, keyence.FormatH, 1, "read"); err == nil {
		t.Fatal("坏应答应报错")
	}
}

// timeoutErr 模拟网络超时错误（Timeout() == true）。
type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// ---------------------------------------------------------------------------
// classify 各分支
// ---------------------------------------------------------------------------

func TestClassifyBranches(t *testing.T) {
	c := &conn{devID: "plc1"}
	cases := []struct {
		in   error
		kind driver.ErrorKind
		ret  bool
	}{
		{keyence.ErrDeviceRange, driver.ErrAddress, false},
		{keyence.ErrCommand, driver.ErrAddress, false},
		{keyence.ErrWriteProt, driver.ErrPermission, false},
		{keyence.ErrNoProgram, driver.ErrPermission, false},
		{keyence.ErrBody, driver.ErrPermission, false},
		{keyence.ErrNoComment, driver.ErrUnsupported, false},
		{keyence.ErrCode("E3"), driver.ErrProtocol, false}, // 未单列的码归协议错
		{errors.New("boom"), driver.ErrProtocol, true},
	}
	for _, tc := range cases {
		err := c.classify("read", tc.in)
		if driver.KindOf(err) != tc.kind {
			t.Errorf("classify(%v) kind = %v, want %v", tc.in, driver.KindOf(err), tc.kind)
		}
		if driver.IsRetryable(err) != tc.ret {
			t.Errorf("classify(%v) retryable = %v, want %v", tc.in, driver.IsRetryable(err), tc.ret)
		}
	}
}

// ---------------------------------------------------------------------------
// 纯函数：widthClass / relayFlat / qualityOf / isTimeout / errSample
// ---------------------------------------------------------------------------

func TestWidthClass(t *testing.T) {
	cases := []struct {
		dt    model.DataType
		class int
		ok    bool
	}{
		{model.TypeInt16, 0, true},
		{model.TypeUint16, 0, true},
		{model.TypeBCD16, 0, true},
		{model.TypeInt32, 1, true},
		{model.TypeUint32, 1, true},
		{model.TypeFloat32, 1, true},
		{model.TypeBCD32, 1, true},
		{model.TypeInt64, 2, true},
		{model.TypeUint64, 2, true},
		{model.TypeFloat64, 2, true},
		{model.TypeString, 0, false},
		{model.TypeBool, 0, false},
	}
	for _, tc := range cases {
		class, ok := widthClass(tc.dt)
		if class != tc.class || ok != tc.ok {
			t.Errorf("widthClass(%s) = (%d,%v), want (%d,%v)", tc.dt, class, ok, tc.class, tc.ok)
		}
	}
}

func TestRelayFlat(t *testing.T) {
	p := driver.PointRef{Address: model.Address{Offset: 10, Bit: 15}}
	if got := relayFlat(p); got != 1015 {
		t.Fatalf("relayFlat = %d, want 1015", got)
	}
}

func TestQualityOf(t *testing.T) {
	cases := []struct {
		err  error
		want model.Quality
	}{
		{keyence.ErrDeviceRange, model.QualityAddressError},
		{keyence.ErrCommand, model.QualityAddressError},
		{keyence.ErrWriteProt, model.QualityBad},
		{driver.E(driver.ErrTimeout, "read", "x", "t", true, nil), model.QualityTimeout},
		{driver.E(driver.ErrAddress, "read", "x", "a", false, nil), model.QualityAddressError},
		{driver.E(driver.ErrUnsupported, "read", "x", "u", false, nil), model.QualityAddressError},
		{driver.E(driver.ErrDisconnected, "read", "x", "d", true, nil), model.QualityCommError},
		{driver.E(driver.ErrPermission, "read", "x", "p", false, nil), model.QualityBad},
		{errors.New("other"), model.QualityBad},
	}
	for _, tc := range cases {
		if got := qualityOf(tc.err); got != tc.want {
			t.Errorf("qualityOf(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestIsTimeout(t *testing.T) {
	if !isTimeout(context.DeadlineExceeded) {
		t.Fatal("DeadlineExceeded 应判为超时")
	}
	if !isTimeout(timeoutErr{}) {
		t.Fatal("Timeout()==true 应判为超时")
	}
	if !isTimeout(errors.New("read timeout")) {
		t.Fatal("含 timeout 文案应判为超时")
	}
	if isTimeout(errors.New("boom")) {
		t.Fatal("普通错误不应判为超时")
	}
}

func TestErrSampleAndWriteFail(t *testing.T) {
	err := driver.E(driver.ErrAddress, "read", "x", "a", false, nil)
	s := errSample("p", err)
	if s.PointID != "p" || s.Err == nil || s.Quality != model.QualityAddressError {
		t.Fatalf("errSample = %+v", s)
	}
	req := driver.WriteRequest{PointID: "w"}
	r := writeFail(req, err)
	if r.PointID != "w" || r.OK || r.Err == nil || r.Quality != model.QualityAddressError {
		t.Fatalf("writeFail = %+v", r)
	}
}
