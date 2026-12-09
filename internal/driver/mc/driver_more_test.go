package mc

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"testing"
	"time"

	mccodec "uic/internal/codec/mc"
	"uic/internal/driver"
	"uic/internal/model"
	mcsim "uic/internal/sim/mc"
	"uic/internal/transport"
)

// 本文件补 driver_test.go / regress_test.go / framing_bound_test.go 未覆盖的
// 建链路径、位与字位读写、解码边界、写校验与分帧兜底。
//
// 真 I/O 一律走「真 TCP + 内置 sim/mc」回环；只有内置从站不会产生的异常
// 应答（短数据、坏副头部、写失败、超时）才用内存流注入。

// ---------------------------------------------------------------------------
// 内置从站回环
// ---------------------------------------------------------------------------

func newMCSim(t *testing.T) *mcsim.Server {
	t.Helper()
	srv, err := mcsim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("mc sim: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func openMCSim(t *testing.T, srv *mcsim.Server) driver.Conn {
	t.Helper()
	ch := model.Channel{ID: "ch-mc", Protocol: "mc",
		Transport: model.Transport{Kind: "tcp", Address: srv.Addr()},
		Timeout:   model.Duration(2 * time.Second)}
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device:  model.Device{ID: "plc", ChannelID: ch.ID, Enabled: true},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func boolPt(id, area string, off, bit int, dt model.DataType) driver.PointRef {
	return driver.PointRef{
		ID:       id,
		Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: off, Length: 1, Bit: bit},
		DataType: dt,
	}
}

func wordPt(id, area string, off, length int, dt model.DataType) driver.PointRef {
	return driver.PointRef{
		ID:       id,
		Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: off, Length: length, Bit: -1},
		DataType: dt,
		// spanRange 用的是 PointRef.Length（点位定义），不是 Address.Length
		// （写入宽度）；两者必须一起设，否则读窗口按类型宽度回退。
		Length: length,
	}
}

func boolWrite(id, area string, off, bit int, v bool) driver.WriteRequest {
	return driver.WriteRequest{
		PointID:  id,
		Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: off, Length: 1, Bit: bit},
		DataType: model.TypeBool,
		Value:    model.BoolValue(v),
	}
}

// TestProbeAgainstSim 真实 3E 从站必须能被 Probe 探活（读 D0）。
func TestProbeAgainstSim(t *testing.T) {
	srv := newMCSim(t)
	srv.SetWord("d", 0, 0x1234)
	if err := openMCSim(t, srv).Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
}

// TestProbeSurfacesLinkFailure 没有应答时 Probe 必须回传链路错误，而不是 nil。
func TestProbeSurfacesLinkFailure(t *testing.T) {
	c := openMem(t, &memStream{})
	err := c.Probe(context.Background())
	if err == nil {
		t.Fatal("probe without response must fail")
	}
	if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v, want disconnected (%v)", driver.KindOf(err), err)
	}
}

// TestBitReadWriteAgainstSim 位软元件的读-写-读回。
func TestBitReadWriteAgainstSim(t *testing.T) {
	srv := newMCSim(t)
	c := openMCSim(t, srv)

	// 位区 M 写 true。
	res, err := c.Write(context.Background(), []driver.WriteRequest{boolWrite("m0", "m", 0, -1, true)})
	if err != nil || !res[0].OK {
		t.Fatalf("write bit: %+v %v", res, err)
	}
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "sm", Points: []driver.PointRef{
		boolPt("m0", "m", 0, -1, model.TypeBool),
	}}})
	if err != nil || len(samples) != 1 {
		t.Fatalf("read bit: %+v %v", samples, err)
	}
	if !samples[0].Value.Bool {
		t.Fatalf("M0 = false after writing true: %+v", samples[0])
	}

	// 再写 false，确认不是「只置位不清零」。
	if _, err := c.Write(context.Background(), []driver.WriteRequest{boolWrite("m0", "m", 0, -1, false)}); err != nil {
		t.Fatalf("clear bit: %v", err)
	}
	samples, err = c.Read(context.Background(), []driver.ReadSpan{{ID: "sm", Points: []driver.PointRef{
		boolPt("m0", "m", 0, -1, model.TypeBool),
	}}})
	if err != nil || samples[0].Value.Bool {
		t.Fatalf("M0 still true after clearing: %+v %v", samples, err)
	}
}

// TestWordBitReadModifyWritePreservesNeighbours 字软元件上的 bool 点位必须
// 「读整字 → 改目标位 → 写整字」，邻位不能被清零。
func TestWordBitReadModifyWritePreservesNeighbours(t *testing.T) {
	srv := newMCSim(t)
	srv.SetWord("d", 5, 0x0004) // bit2 置位，作为邻位
	c := openMCSim(t, srv)

	if _, err := c.Write(context.Background(), []driver.WriteRequest{boolWrite("d5.3", "d", 5, 3, true)}); err != nil {
		t.Fatalf("set bit3: %v", err)
	}
	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		wordPt("d5", "d", 5, 1, model.TypeUint16),
	}}})
	if err != nil || len(got) != 1 {
		t.Fatalf("read back: %+v %v", got, err)
	}
	if v, _ := got[0].Value.AsFloat(); v != 0x000C {
		t.Fatalf("D5 = %#x, want 0x000C (bit2 preserved, bit3 set)", uint16(v))
	}

	// 清 bit3 后必须回到 0x0004。
	if _, err := c.Write(context.Background(), []driver.WriteRequest{boolWrite("d5.3", "d", 5, 3, false)}); err != nil {
		t.Fatalf("clear bit3: %v", err)
	}
	got, err = c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		wordPt("d5", "d", 5, 1, model.TypeUint16),
	}}})
	if err != nil || uint16(got[0].Value.Num) != 0x0004 {
		t.Fatalf("D5 = %#x, want 0x0004: %+v %v", uint16(got[0].Value.Num), got, err)
	}
}

// TestWordBitReadAgainstSim 字软元件上的 bool 点位读取（不只写）。
func TestWordBitReadAgainstSim(t *testing.T) {
	srv := newMCSim(t)
	srv.SetWord("d", 7, 1<<5)
	c := openMCSim(t, srv)

	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		boolPt("d7.5", "d", 7, 5, model.TypeBool),
	}}})
	if err != nil || len(got) != 1 || !got[0].Value.Bool {
		t.Fatalf("read D7.5 = %+v %v", got, err)
	}
}

// TestStringWriteAgainstSim 字符串按声明字宽补零、按字内小端上线。
func TestStringWriteAgainstSim(t *testing.T) {
	srv := newMCSim(t)
	c := openMCSim(t, srv)

	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "s100",
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 100, Length: 2, Bit: -1},
		DataType: model.TypeString,
		Value:    model.TextValue(model.TypeString, "ABCD"),
	}})
	if err != nil || !res[0].OK {
		t.Fatalf("write string: %+v %v", res, err)
	}
	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		wordPt("d100", "d", 100, 1, model.TypeUint16),
		wordPt("d101", "d", 101, 1, model.TypeUint16),
	}}})
	if err != nil || len(got) != 2 {
		t.Fatalf("read back: %+v %v", got, err)
	}
	if uint16(got[0].Value.Num) != 0x4142 || uint16(got[1].Value.Num) != 0x4344 {
		t.Fatalf("D100/D101 = %#x/%#x, want 0x4142/0x4344",
			uint16(got[0].Value.Num), uint16(got[1].Value.Num))
	}
}

// ---------------------------------------------------------------------------
// Open / New
// ---------------------------------------------------------------------------

// TestNewDialClosureNew 的 dial 闭包必须真的拨号：拨到已关闭的监听地址
// 必须拿到错误，而不是一个永远成功的空实现。
func TestNewDialClosure(t *testing.T) {
	d := New()
	if d == nil || d.dial == nil {
		t.Fatal("New 必须带 dial")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // 端口随即不可连
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := d.dial(ctx, addr, 300*time.Millisecond); err == nil {
		t.Fatalf("dial %s 应失败", addr)
	}
}

func TestOpenRejectsEmptyAddress(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "mc", Transport: model.Transport{Kind: "tcp"}},
		Device:  model.Device{ID: "plc", ChannelID: "ch"},
	})
	if err == nil || driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("空地址应报不支持的配置: %v", err)
	}
	if !strings.Contains(err.Error(), "transport.address") {
		t.Fatalf("错误应点名 transport.address: %v", err)
	}
}

func TestOpenDialFailureIsRetryable(t *testing.T) {
	sentinel := errors.New("dial sentinel")
	d := NewWithDialer(func(context.Context, string, time.Duration) (transport.Stream, error) {
		return nil, sentinel
	})
	_, err := d.Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "mc",
			Transport: model.Transport{Kind: "tcp", Address: "192.0.2.1:5000"}},
		Device: model.Device{ID: "plc", ChannelID: "ch"},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("应回传 dial 的哨兵错误: %v", err)
	}
	if driver.KindOf(err) != driver.ErrDisconnected || !driver.IsRetryable(err) {
		t.Fatalf("拨号失败应是可重试的断链: kind=%v retry=%v", driver.KindOf(err), driver.IsRetryable(err))
	}
	if !strings.Contains(err.Error(), "connect 192.0.2.1:5000 failed") {
		t.Fatalf("错误应含目标地址: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Read 骨架：空、取消、零点位、区校验、范围溢出
// ---------------------------------------------------------------------------

func TestReadEmptySpans(t *testing.T) {
	c := openMem(t, &memStream{})
	got, err := c.Read(context.Background(), nil)
	if err != nil || got != nil {
		t.Fatalf("空 spans 应返回 (nil,nil): %+v %v", got, err)
	}
}

func TestReadCanceledMarksRemainingSpans(t *testing.T) {
	stream := &memStream{}
	c := openMem(t, stream)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	got, err := c.Read(ctx, []driver.ReadSpan{
		{ID: "a", Points: []driver.PointRef{u16Pt("a", "d", 0)}},
		{ID: "b", Points: []driver.PointRef{u16Pt("b", "d", 1)}},
	})
	if err == nil || driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("取消应报超时: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("两个 span 的点位都必须出现，got %d", len(got))
	}
	for _, s := range got {
		if s.Err == nil || s.Quality != model.QualityTimeout {
			t.Fatalf("点位 %q 未标超时: %+v", s.PointID, s)
		}
	}
	if len(stream.requests) != 0 {
		t.Fatalf("取消后不应发帧，got %d", len(stream.requests))
	}
}

func TestReadSpanWithoutPointsIsBenign(t *testing.T) {
	stream := &memStream{}
	c := openMem(t, stream)
	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "empty"}})
	if err != nil || len(got) != 0 {
		t.Fatalf("零点位 span 应是空结果: %+v %v", got, err)
	}
	if len(stream.requests) != 0 {
		t.Fatalf("零点位 span 不应发帧: %d", len(stream.requests))
	}
}

func TestReadUnknownArea(t *testing.T) {
	c := openMem(t, &memStream{})
	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		u16Pt("z", "zzz", 0),
	}}})
	if err == nil || driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("未知区应报地址错: %v", err)
	}
	if len(got) != 1 || got[0].Quality != model.QualityAddressError || got[0].Err == nil {
		t.Fatalf("未知区点位必须显式标坏: %+v", got)
	}
}

func TestReadMixedAreasIsInternalError(t *testing.T) {
	c := openMem(t, &memStream{})
	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		u16Pt("d0", "d", 0),
		u16Pt("m0", "m", 0),
	}}})
	if err == nil || driver.KindOf(err) != driver.ErrInternal {
		t.Fatalf("混区 span 应报内部错: %v", err)
	}
	if !strings.Contains(err.Error(), "mixes MC device areas") {
		t.Fatalf("错误应说明混区: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("两个点位都必须显式标坏，got %d", len(got))
	}
}

// TestReadSpanRangeShrinksToLaterPoint 首个点位不是最小偏移时，读窗口必须
// 从真正的最小偏移开始（而不是只看 span.Points[0]）。
func TestReadSpanRangeShrinksToLaterPoint(t *testing.T) {
	stream := &memStream{}
	stream.frames = append(stream.frames, mccodec.BuildResponse(0, make([]byte, 11*2)))
	stream.pos = append(stream.pos, 0)
	c := openMem(t, stream)

	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		u16Pt("d10", "d", 10),
		u16Pt("d0", "d", 0),
	}}})
	if err != nil || len(got) != 2 {
		t.Fatalf("read: %+v %v", got, err)
	}
	// 请求的点数应是 11（0..10），而不是从 10 开始只读 1 个。
	req := stream.requests[0]
	if points := int(req[19]) | int(req[20])<<8; points != 11 {
		t.Fatalf("points = %d, want 11", points)
	}
}

// TestReadOverflowingRangeIsNoOp 病态的大偏移让 offset+width 溢出时，范围
// 退化（max-min<=0）必须当作「没有要读的点」，而不是发出一个负长度请求。
func TestReadOverflowingRangeIsNoOp(t *testing.T) {
	stream := &memStream{}
	c := openMem(t, stream)
	maxInt := int(^uint(0) >> 1)
	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		wordPt("huge", "d", maxInt, 1, model.TypeUint16),
	}}})
	if err != nil || len(got) != 0 {
		t.Fatalf("溢出范围应静默为空: %+v %v", got, err)
	}
	if len(stream.requests) != 0 {
		t.Fatalf("不应发帧, got %d", len(stream.requests))
	}
}

// TestReadChunkedSuccess 超过单帧上限的 span 必须分块读并合并结果。
func TestReadChunkedSuccess(t *testing.T) {
	stream := &memStream{}
	stream.frames = append(stream.frames,
		mccodec.BuildResponse(0, make([]byte, 960*2)), // 第一块 0..959
		mccodec.BuildResponse(0, make([]byte, 41*2)),  // 第二块 960..1000
	)
	stream.pos = append(stream.pos, 0, 0)
	c := openMem(t, stream)

	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		u16Pt("d0", "d", 0),
		u16Pt("d1000", "d", 1000),
	}}})
	if err != nil || len(got) != 2 {
		t.Fatalf("chunked read: %+v %v", got, err)
	}
	if len(stream.requests) != 2 {
		t.Fatalf("分块请求数 = %d, want 2", len(stream.requests))
	}
	for _, s := range got {
		if s.Err != nil || s.Quality != model.QualityGood {
			t.Fatalf("分块读样本 %q 不健康: %+v", s.PointID, s)
		}
	}
}

// ---------------------------------------------------------------------------
// decodeSpan 的边界
// ---------------------------------------------------------------------------

// TestReadBitShortResponse 位区应答短于请求位数时必须逐点报协议错。
func TestReadBitShortResponse(t *testing.T) {
	stream := &memStream{}
	stream.frames = append(stream.frames, mccodec.BuildResponse(0, nil))
	stream.pos = append(stream.pos, 0)
	c := openMem(t, stream)

	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		boolPt("m0", "m", 0, -1, model.TypeBool),
	}}})
	if err == nil {
		t.Fatal("短位应答必须报错")
	}
	if len(got) != 1 || got[0].Err == nil || !strings.Contains(got[0].Err.Error(), "shorter than requested bits") {
		t.Fatalf("应为「位应答过短」的坏样本: %+v", got)
	}
}

// TestReadBitResponseOk 位区正常应答按 bit0 起算解包。
func TestReadBitResponseOk(t *testing.T) {
	stream := &memStream{}
	// M8 响应只有 1 字节；相对 min=8，idx=0 → bit0。
	stream.frames = append(stream.frames, mccodec.BuildResponse(0, mccodec.PackBits([]bool{true, false})))
	stream.pos = append(stream.pos, 0)
	c := openMem(t, stream)

	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		boolPt("m8", "m", 8, -1, model.TypeBool),
		boolPt("m9", "m", 9, -1, model.TypeBool),
	}}})
	if err != nil || len(got) != 2 {
		t.Fatalf("read: %+v %v", got, err)
	}
	if !got[0].Value.Bool || got[1].Value.Bool {
		t.Fatalf("位解包错误: %+v %+v", got[0], got[1])
	}
}

// TestReadWordShortResponse 字区应答短于请求字数时逐点报协议错。
func TestReadWordShortResponse(t *testing.T) {
	stream := &memStream{}
	stream.frames = append(stream.frames, mccodec.BuildResponse(0, []byte{0x34, 0x12}))
	stream.pos = append(stream.pos, 0)
	c := openMem(t, stream)

	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		wordPt("d0", "d", 0, 2, model.TypeUint16), // 需要 2 字，只给 1 字
	}}})
	if err == nil {
		t.Fatal("短字应答必须报错")
	}
	if len(got) != 1 || got[0].Err == nil || !strings.Contains(got[0].Err.Error(), "shorter than requested words") {
		t.Fatalf("应为「字应答过短」的坏样本: %+v", got)
	}
}

// TestReadWordBoolNeedsBit 字软元件上的 bool 点位没有位号时必须判地址错，
// 而不是猜一个位。
func TestReadWordBoolNeedsBit(t *testing.T) {
	stream := &memStream{}
	stream.frames = append(stream.frames, mccodec.BuildResponse(0, []byte{0x01, 0x00}))
	stream.pos = append(stream.pos, 0)
	c := openMem(t, stream)

	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		boolPt("d0", "d", 0, -1, model.TypeBool),
	}}})
	if err == nil {
		t.Fatal("字区 bool 缺 bit 必须报错")
	}
	if got[0].Quality != model.QualityAddressError || !strings.Contains(got[0].Err.Error(), "needs address.bit 0..15") {
		t.Fatalf("须为地址错: %+v", got)
	}
}

// TestReadWordBoolBitRead 字软元件上的 bool 点位按位提取。
func TestReadWordBoolBitRead(t *testing.T) {
	stream := &memStream{}
	stream.frames = append(stream.frames, mccodec.BuildResponse(0, []byte{0x08, 0x00}))
	stream.pos = append(stream.pos, 0)
	c := openMem(t, stream)

	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		boolPt("d0.3", "d", 0, 3, model.TypeBool),
	}}})
	if err != nil || len(got) != 1 || !got[0].Value.Bool {
		t.Fatalf("D0.3 应为 true: %+v %v", got, err)
	}
}

// TestReadValueDecodeError 应答字节数够地址宽度、但不够数据类型宽度时，
// value.Decode 必须失败并逐点标坏（不能静默给出半截值）。
func TestReadValueDecodeError(t *testing.T) {
	stream := &memStream{}
	stream.frames = append(stream.frames, mccodec.BuildResponse(0, []byte{0x00, 0x00}))
	stream.pos = append(stream.pos, 0)
	c := openMem(t, stream)

	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		wordPt("f0", "d", 0, 1, model.TypeFloat32), // 地址只说 1 字，float32 要 4 字节
	}}})
	if err == nil {
		t.Fatal("宽度不足的解码必须报错")
	}
	if len(got) != 1 || got[0].Err == nil || got[0].Quality != model.QualityBad {
		t.Fatalf("应为解码坏样本: %+v", got)
	}
}

// TestReadUnknownDeviceInRead 直测 read() 自己的区名校验（span 之外的防线）。
func TestReadUnknownDeviceInRead(t *testing.T) {
	c := &conn{cfg: driver.OpenConfig{Device: model.Device{ID: "plc"}},
		tr: &framing{stream: &memStream{}}}
	_, err := c.read(context.Background(), "nope", 0, 1, false)
	if err == nil || driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("read 未知区应报地址错: %v", err)
	}
}

// TestReadBuildReadError head 越界时 BuildRead 失败并归地址错。
func TestReadBuildReadError(t *testing.T) {
	c := &conn{cfg: driver.OpenConfig{Device: model.Device{ID: "plc"}},
		tr: &framing{stream: &memStream{}}}
	_, err := c.read(context.Background(), "d", -1, 1, false)
	if err == nil || driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("负 head 应报地址错: %v", err)
	}
	if !strings.Contains(err.Error(), "head device") {
		t.Fatalf("错误应来自 BuildRead 的范围校验: %v", err)
	}
}

// TestSpanRangeAndWidth 直接钉住范围计算与类型宽度回退。
func TestSpanRangeAndWidth(t *testing.T) {
	min, max := spanRange(driver.ReadSpan{Points: []driver.PointRef{
		wordPt("a", "d", 5, 0, model.TypeUint32), // length 0 → 类型宽度 2
		wordPt("b", "d", 2, 0, model.TypeUint16),
	}}, false)
	if min != 2 || max != 7 {
		t.Fatalf("spanRange = (%d,%d), want (2,7)", min, max)
	}
	min, max = spanRange(driver.ReadSpan{Points: []driver.PointRef{
		boolPt("m3", "m", 3, -1, model.TypeBool),
	}}, true)
	if min != 3 || max != 4 {
		t.Fatalf("位 spanRange = (%d,%d), want (3,4)", min, max)
	}
	if got := registerWidth(model.TypeUint32); got != 2 {
		t.Fatalf("registerWidth(uint32) = %d, want 2", got)
	}
	// 宽度未知的类型必须回退到 1 字，而不是回到 0（0 会让 spanRange 空转）。
	if got := registerWidth(model.TypeString); got != 1 {
		t.Fatalf("registerWidth(string) = %d, want 1", got)
	}
	if got := reqWords(driver.WriteRequest{DataType: model.TypeUint32}); got != 2 {
		t.Fatalf("reqWords(uint32) = %d, want 2", got)
	}
	if got := reqWords(driver.WriteRequest{DataType: model.TypeUint16, Address: model.Address{Length: 3}}); got != 3 {
		t.Fatalf("reqWords(显式 length) = %d, want 3", got)
	}
}

// TestMCOrderDefault 未配置字序时默认 CDAB，显式配置必须原样尊重。
func TestMCOrderDefault(t *testing.T) {
	if got := mcOrder(""); got != model.OrderCDAB {
		t.Fatalf("默认字序 = %q, want CDAB", got)
	}
	if got := mcOrder(model.OrderABCD); got != model.OrderABCD {
		t.Fatalf("显式字序被改写为 %q", got)
	}
}

// ---------------------------------------------------------------------------
// Write 骨架与各写路径
// ---------------------------------------------------------------------------

func TestWriteCanceledMarksRemaining(t *testing.T) {
	stream := &memStream{}
	c := openMem(t, stream)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	res, err := c.Write(ctx, []driver.WriteRequest{
		writeU16("a", "d", 0), writeU16("b", "d", 1),
	})
	if err == nil || driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("取消应报超时: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("两条都必须出现在结果里，got %d", len(res))
	}
	for _, r := range res {
		if r.OK || r.Err == nil || r.Quality != model.QualityTimeout {
			t.Fatalf("未标超时: %+v", r)
		}
	}
	if len(stream.requests) != 0 {
		t.Fatalf("取消后不应发帧: %d", len(stream.requests))
	}
}

// TestWriteBitDeviceRejectsNonBool 位软元件只能写 bool。
func TestWriteBitDeviceRejectsNonBool(t *testing.T) {
	stream := &memStream{}
	c := openMem(t, stream)
	res, err := c.Write(context.Background(), []driver.WriteRequest{singleU16("m0", "m", 0)})
	if err == nil || driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("位区写数值应报地址错: %v", err)
	}
	if len(res) != 1 || res[0].OK || !strings.Contains(res[0].Err.Error(), "requires bool") {
		t.Fatalf("结果应标坏并点明 requires bool: %+v", res)
	}
	if len(stream.requests) != 0 {
		t.Fatalf("应在发帧前失败: %d", len(stream.requests))
	}
}

// TestWriteWordBitReadError 读整字失败时不得继续写（否则会拿 0 覆盖邻位）。
func TestWriteWordBitReadError(t *testing.T) {
	stream := &memStream{} // 无应答 → 链路失败
	c := openMem(t, stream)
	res, err := c.Write(context.Background(), []driver.WriteRequest{boolWrite("d0.1", "d", 0, 1, true)})
	if err == nil || driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("读整字失败必须上抛断链错误: %v", err)
	}
	if len(res) != 1 || res[0].OK || res[0].Err == nil || res[0].Quality != model.QualityCommError {
		t.Fatalf("写结果应标坏为通信错误: %+v", res)
	}
	if len(stream.requests) != 1 {
		t.Fatalf("只应发出那次失败的读，got %d", len(stream.requests))
	}
}

// TestWriteWordBitShortRead 读回不足 1 字时必须报协议错，不能读越界。
func TestWriteWordBitShortRead(t *testing.T) {
	stream := &memStream{}
	stream.frames = append(stream.frames, mccodec.BuildResponse(0, nil))
	stream.pos = append(stream.pos, 0)
	c := openMem(t, stream)

	res, err := c.Write(context.Background(), []driver.WriteRequest{boolWrite("d0.1", "d", 0, 1, true)})
	if err == nil || driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("短读应报协议错: %v", err)
	}
	if len(res) != 1 || res[0].OK || !strings.Contains(res[0].Err.Error(), "short word read") {
		t.Fatalf("结果应标坏并点明 short word read: %+v", res)
	}
	if len(stream.requests) != 1 {
		t.Fatalf("短读后不应继续写，got %d 帧", len(stream.requests))
	}
}

// TestWriteWordBitPayload 读-改-写的位运算：置位与清位都必须只动目标位。
func TestWriteWordBitPayload(t *testing.T) {
	cases := []struct {
		name string
		v    bool
		init []byte
		want []byte
	}{
		{"set", true, []byte{0x04, 0x00}, []byte{0x0C, 0x00}},    // 0x0004 → 0x000C
		{"clear", false, []byte{0x0C, 0x00}, []byte{0x04, 0x00}}, // 0x000C → 0x0004
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stream := &memStream{}
			stream.frames = append(stream.frames,
				mccodec.BuildResponse(0, tc.init), // 读整字
				mccodec.BuildResponse(0, nil),     // 写整字
			)
			stream.pos = append(stream.pos, 0, 0)
			c := openMem(t, stream)

			res, err := c.Write(context.Background(), []driver.WriteRequest{boolWrite("d5.3", "d", 5, 3, tc.v)})
			if err != nil || !res[0].OK {
				t.Fatalf("write: %+v %v", res, err)
			}
			if len(stream.requests) != 2 {
				t.Fatalf("应读一次写一次，got %d", len(stream.requests))
			}
			writeFrame := stream.requests[1]
			got := writeFrame[len(writeFrame)-2:]
			if got[0] != tc.want[0] || got[1] != tc.want[1] {
				t.Fatalf("写数据 = % x, want % x", got, tc.want)
			}
		})
	}
}

// TestWriteUnsupportedDataTypeRejected 未知数据类型必须拒绝，而不是按
// 强制转换写一个被截断的值。
func TestWriteUnsupportedDataTypeRejected(t *testing.T) {
	stream := &memStream{}
	c := openMem(t, stream)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "x",
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 1, Bit: -1},
		DataType: model.DataType("bogus"),
		Value:    model.NumValue(model.DataType("bogus"), 1),
	}})
	if err == nil || driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("未知类型应报协议错: %v", err)
	}
	if len(res) != 1 || res[0].OK || !strings.Contains(res[0].Err.Error(), "unsupported write type") {
		t.Fatalf("应为不支持类型: %+v", res)
	}
	if len(stream.requests) != 0 {
		t.Fatalf("未知类型不应发帧: %d", len(stream.requests))
	}
}

// TestWriteNumericWiderThanAddressRejected 类型宽度超过地址声明字数时必须拒绝：
// 否则会把 4 字节硬塞进 2 字节。
func TestWriteNumericWiderThanAddressRejected(t *testing.T) {
	stream := &memStream{}
	c := openMem(t, stream)
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "u32",
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeUint32,
		Value:    model.NumValue(model.TypeUint32, 1),
	}})
	if err == nil || driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("宽度不匹配应报地址错: %v", err)
	}
	if len(res) != 1 || res[0].OK || !strings.Contains(res[0].Err.Error(), "needs 4 bytes") {
		t.Fatalf("应点明所需字节数: %+v", res)
	}
	if len(stream.requests) != 0 {
		t.Fatalf("宽度不匹配不应发帧: %d", len(stream.requests))
	}
}

// TestWriteBuildWriteError 直测 write() 的组帧失败分支。
func TestWriteBuildWriteError(t *testing.T) {
	c := &conn{cfg: driver.OpenConfig{Device: model.Device{ID: "plc"}},
		tr: &framing{stream: &memStream{}}}
	dev, ok := mccodec.Lookup("d")
	if !ok {
		t.Fatal("d 区应存在")
	}
	res, err := c.write(context.Background(), dev, 0, 0, false, nil, writeU16("d0", "d", 0))
	if err == nil || driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("points=0 应报地址错: %v", err)
	}
	if res.OK || !strings.Contains(err.Error(), "points 0 out of range") {
		t.Fatalf("错误应来自 BuildWrite: %+v %v", res, err)
	}
}

// TestWriteEndCodeFailsResult 写应答带非零结束码时，结果必须失败（§3.4）。
func TestWriteEndCodeFailsResult(t *testing.T) {
	stream := &memStream{}
	stream.frames = append(stream.frames, mccodec.BuildResponse(0xC052, nil))
	stream.pos = append(stream.pos, 0)
	c := openMem(t, stream)

	res, err := c.Write(context.Background(), []driver.WriteRequest{writeU16("d0", "d", 0)})
	if err == nil || driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("结束码应上抛: %v", err)
	}
	if len(res) != 1 || res[0].OK || res[0].Quality != model.QualityAddressError {
		t.Fatalf("写结果应标地址错: %+v", res)
	}
}

func singleU16(id, area string, off int) driver.WriteRequest {
	r := writeU16(id, area, off)
	return r
}

// ---------------------------------------------------------------------------
// checkRange 覆盖所有数值类型
// ---------------------------------------------------------------------------

func TestCheckRangeAllTypes(t *testing.T) {
	accept := []struct {
		name string
		dt   model.DataType
		v    float64
	}{
		{"int16 min", model.TypeInt16, math.MinInt16},
		{"int16 max", model.TypeInt16, math.MaxInt16},
		{"uint16 max", model.TypeUint16, math.MaxUint16},
		{"int32 min", model.TypeInt32, math.MinInt32},
		{"int32 max", model.TypeInt32, math.MaxInt32},
		{"uint32 max", model.TypeUint32, math.MaxUint32},
		{"int64 min", model.TypeInt64, math.MinInt64},
		{"int64 1e18", model.TypeInt64, 1e18},
		{"uint64 1e19", model.TypeUint64, 1e19},
		{"float32 zero", model.TypeFloat32, 0},
		{"float32 1.5", model.TypeFloat32, 1.5},
		{"float64 1e300", model.TypeFloat64, 1e300},
		{"other", model.TypeString, 1},
	}
	for _, tc := range accept {
		if err := checkRange(tc.dt, tc.v); err != nil {
			t.Errorf("%s: checkRange(%v) = %v, want nil", tc.name, tc.v, err)
		}
	}

	reject := []struct {
		name string
		dt   model.DataType
		v    float64
	}{
		{"int16 -32769", model.TypeInt16, -32769},
		{"int16 32768", model.TypeInt16, 32768},
		{"int16 1.5", model.TypeInt16, 1.5},
		{"uint16 -1", model.TypeUint16, -1},
		{"uint16 65536", model.TypeUint16, 65536},
		{"uint16 1.5", model.TypeUint16, 1.5},
		{"int32 -2147483649", model.TypeInt32, -2147483649},
		{"int32 2147483648", model.TypeInt32, 2147483648},
		{"int32 1.5", model.TypeInt32, 1.5},
		{"uint32 -1", model.TypeUint32, -1},
		{"uint32 4294967296", model.TypeUint32, 4294967296},
		{"uint32 1.5", model.TypeUint32, 1.5},
		{"int64 -9.3e18", model.TypeInt64, -9.3e18},
		{"int64 9.3e18", model.TypeInt64, 9.3e18},
		{"int64 1.5", model.TypeInt64, 1.5},
		{"uint64 -1", model.TypeUint64, -1},
		{"uint64 1.9e19", model.TypeUint64, 1.9e19},
		{"uint64 1.5", model.TypeUint64, 1.5},
		{"float32 NaN", model.TypeFloat32, math.NaN()},
		{"float32 +Inf", model.TypeFloat32, math.Inf(1)},
		{"float32 -Inf", model.TypeFloat32, math.Inf(-1)},
		{"float32 overflow", model.TypeFloat32, 1e300},
		{"float32 underflow", model.TypeFloat32, 1e-50},
		{"float64 NaN", model.TypeFloat64, math.NaN()},
		{"float64 +Inf", model.TypeFloat64, math.Inf(1)},
		{"float64 -Inf", model.TypeFloat64, math.Inf(-1)},
	}
	for _, tc := range reject {
		if err := checkRange(tc.dt, tc.v); err == nil {
			t.Errorf("%s: checkRange(%v) = nil, want error", tc.name, tc.v)
		}
	}
}

// ---------------------------------------------------------------------------
// 错误 → 质量码
// ---------------------------------------------------------------------------

// timeoutTestErr 实现 Timeout() 但不属于 context 包。
type timeoutTestErr struct{}

func (timeoutTestErr) Error() string { return "i/o timeout" }
func (timeoutTestErr) Timeout() bool { return true }

type notTimeoutTestErr struct{}

func (notTimeoutTestErr) Error() string { return "not a timeout" }
func (notTimeoutTestErr) Timeout() bool { return false }

func TestQualityOf(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want model.Quality
	}{
		{"timeout", driver.E(driver.ErrTimeout, "read", "dev", "x", true, nil), model.QualityTimeout},
		{"address", driver.E(driver.ErrAddress, "read", "dev", "x", false, nil), model.QualityAddressError},
		{"unsupported", driver.E(driver.ErrUnsupported, "read", "dev", "x", false, nil), model.QualityAddressError},
		{"disconnected", driver.E(driver.ErrDisconnected, "read", "dev", "x", true, nil), model.QualityCommError},
		{"end code C052", &mccodec.EndCodeError{Code: 0xC052}, model.QualityAddressError},
		{"end code C060", &mccodec.EndCodeError{Code: 0xC060}, model.QualityBad},
		{"generic", errors.New("boom"), model.QualityBad},
	}
	for _, tc := range cases {
		if got := qualityOf(tc.err); got != tc.want {
			t.Errorf("%s: qualityOf = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestQualityOfWrappedEndCode 结束码被不透明包装（KindOf 只看外层）时，
// qualityOf 仍要能沿 Unwrap 链认出地址类结束码。
func TestQualityOfWrappedEndCode(t *testing.T) {
	wrapped := driver.E(driver.ErrProtocol, "read", "plc", "wrapped", false,
		&mccodec.EndCodeError{Code: 0xC052})
	if driver.KindOf(wrapped) != driver.ErrProtocol {
		t.Fatalf("外层 kind = %v, want protocol（构造前提）", driver.KindOf(wrapped))
	}
	if got := qualityOf(wrapped); got != model.QualityAddressError {
		t.Fatalf("qualityOf = %q, want address_error（应沿 Unwrap 找到 C052）", got)
	}
}

func TestAsEndCodeWalksUnwrap(t *testing.T) {
	var ec *mccodec.EndCodeError
	wrapped := fmt.Errorf("outer: %w", &mccodec.EndCodeError{Code: 0xC053})
	if !asEndCode(wrapped, &ec) || ec == nil || ec.Code != 0xC053 {
		t.Fatalf("asEndCode 未穿过包装: %v", ec)
	}
	if asEndCode(errors.New("plain"), &ec) {
		t.Fatal("普通错误不应判为结束码")
	}
	if asEndCode(nil, &ec) {
		t.Fatal("nil 不应判为结束码")
	}
}

// ---------------------------------------------------------------------------
// 分帧：截止时间、写失败、读体失败、排空守卫
// ---------------------------------------------------------------------------

// deadlineStream 在 memStream 之上记录 SetDeadline 调用。
type deadlineStream struct {
	*memStream
	deadline time.Time
	set      bool
}

func (d *deadlineStream) SetDeadline(t time.Time) error {
	d.deadline = t
	d.set = true
	return nil
}

func TestRoundTripSetsDeadline(t *testing.T) {
	ds := &deadlineStream{memStream: &memStream{}}
	ds.frames = append(ds.frames, mccodec.BuildResponse(0, nil))
	ds.pos = append(ds.pos, 0)
	f := &framing{stream: ds}

	want := time.Now().Add(3 * time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), want)
	defer cancel()
	if _, err := f.RoundTrip(ctx, []byte{0x50, 0x00}); err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if !ds.set {
		t.Fatal("ctx 有截止时间且流实现了 DeadlineSetter 时必须设置截止时间")
	}
	if ds.deadline.Sub(want) > time.Millisecond || want.Sub(ds.deadline) > time.Millisecond {
		t.Fatalf("deadline = %v, want %v", ds.deadline, want)
	}
}

// plainStream 不实现 DeadlineSetter：有截止时间也不能报错。
func TestRoundTripWithoutDeadlineSetter(t *testing.T) {
	m := &memStream{}
	m.frames = append(m.frames, mccodec.BuildResponse(0, nil))
	m.pos = append(m.pos, 0)
	f := &framing{stream: m}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := f.RoundTrip(ctx, []byte{0x50, 0x00}); err != nil {
		t.Fatalf("流不支持 SetDeadline 时不应报错: %v", err)
	}
}

// writeFailStream 让 Write 必然失败。
type writeFailStream struct{ err error }

func (w *writeFailStream) Write([]byte) error           { return w.err }
func (w *writeFailStream) ReadFull(int) ([]byte, error) { return nil, errors.New("unexpected read") }
func (w *writeFailStream) Close() error                 { return nil }

func TestRoundTripWriteFailure(t *testing.T) {
	sentinel := errors.New("broken pipe")
	f := &framing{stream: &writeFailStream{err: sentinel}}
	_, err := f.RoundTrip(context.Background(), []byte{0x50, 0x00})
	if !errors.Is(err, sentinel) {
		t.Fatalf("应回传写错误: %v", err)
	}
	if driver.KindOf(err) != driver.ErrDisconnected || !driver.IsRetryable(err) {
		t.Fatalf("写失败应是可重试断链: %v", err)
	}
}

// TestRoundTripReadBodyFailure 头合法但体没读满必须报读体失败（而不是把
// 半截体当成完整应答）。
func TestRoundTripReadBodyFailure(t *testing.T) {
	hdr := make([]byte, 9)
	binary.LittleEndian.PutUint16(hdr[0:], mccodec.SubheaderResponse)
	binary.LittleEndian.PutUint16(hdr[7:], 4)
	m := &memStream{frames: [][]byte{hdr}, pos: []int{0}}
	f := &framing{stream: m}

	_, err := f.RoundTrip(context.Background(), []byte{0x50, 0x00})
	if err == nil {
		t.Fatal("体读不满必须报错")
	}
	if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v, want disconnected (%v)", driver.KindOf(err), err)
	}
}

// recStream 记录每次 ReadFull 的长度，用来断言「越界长度不尝试读」。
type recStream struct {
	*memStream
	reads []int
}

func (r *recStream) ReadFull(n int) ([]byte, error) {
	r.reads = append(r.reads, n)
	return r.memStream.ReadFull(n)
}

// TestDrainBodyGuards 坏副头部的体长度 <=0 或 >4096 时不得尝试读；4096 是
// 合法上限，仍应尽力排空。无论是否读到，协议错都要返回让上层重连。
func TestDrainBodyGuards(t *testing.T) {
	cases := []struct {
		dataLen uint16
		reads   []int
	}{
		{0, []int{9}},
		{5000, []int{9}},
		{4096, []int{9, 4096}},
	}
	for _, tc := range cases {
		hdr := make([]byte, 9)
		binary.LittleEndian.PutUint16(hdr[0:], 0x1234) // 坏副头部
		binary.LittleEndian.PutUint16(hdr[7:], tc.dataLen)
		m := &recStream{memStream: &memStream{frames: [][]byte{hdr}, pos: []int{0}}}
		f := &framing{stream: m}

		_, err := f.RoundTrip(context.Background(), []byte{0x50, 0x00})
		if err == nil || driver.KindOf(err) != driver.ErrProtocol {
			t.Fatalf("dataLen=%d: 应报协议错: %v", tc.dataLen, err)
		}
		if !strings.Contains(err.Error(), "bad MC subheader") {
			t.Fatalf("dataLen=%d: 错误应点明副头部: %v", tc.dataLen, err)
		}
		if len(m.reads) != len(tc.reads) {
			t.Fatalf("dataLen=%d: body 读 %v, want %v", tc.dataLen, m.reads, tc.reads)
		}
		for i := range tc.reads {
			if m.reads[i] != tc.reads[i] {
				t.Fatalf("dataLen=%d: body 读 %v, want %v", tc.dataLen, m.reads, tc.reads)
			}
		}
	}
}

func TestClassifyNetErrAndIsTimeout(t *testing.T) {
	if err := classifyNetErr("op", nil); err != nil {
		t.Fatalf("nil 应回 nil: %v", err)
	}
	if err := classifyNetErr("read", timeoutTestErr{}); driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("Timeouter 应归超时: %v", err)
	}
	if !isTimeout(timeoutTestErr{}) {
		t.Fatal("Timeout()==true 应判超时")
	}
	if isTimeout(notTimeoutTestErr{}) {
		t.Fatal("Timeout()==false 不应判超时")
	}
	if isTimeout(errors.New("bad checksum")) {
		t.Fatal("普通错误不应判超时")
	}
}

// TestCloseDelegates Close 必须关底层流。
func TestCloseDelegates(t *testing.T) {
	m := &memStream{}
	c := &conn{cfg: driver.OpenConfig{Device: model.Device{ID: "plc"}},
		tr: &framing{stream: m}}
	if err := c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if !m.closed {
		t.Fatal("Close 必须关闭底层流")
	}
}

// TestOpenRejectsNonTCPKind 非 tcp 传输必须在拨号前判「不支持」，而不是
// 带着串口地址去拨 TCP 再报一个误导性的断链。
func TestOpenRejectsNonTCPKind(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "mc",
			Transport: model.Transport{Kind: "rtu", Address: "/dev/ttyUSB0"}},
		Device: model.Device{ID: "plc", ChannelID: "ch"},
	})
	if err == nil || driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("rtu 传输应报不支持: %v", err)
	}
	if !strings.Contains(err.Error(), "requires tcp transport") {
		t.Fatalf("错误应点明需要 tcp: %v", err)
	}
}

// TestReadUint32WordOrder 多字数值的「线内小端 + 低字在前」归一化：一个
// 32 位值跨两个寄存器时，字内字节与字序都必须正确还原。
func TestReadUint32WordOrder(t *testing.T) {
	stream := &memStream{}
	// 0x11223344 在 MC 线上是「低字 0x3344 → 44 33，高字 0x1122 → 22 11」。
	stream.frames = append(stream.frames, mccodec.BuildResponse(0, []byte{0x44, 0x33, 0x22, 0x11}))
	stream.pos = append(stream.pos, 0)
	c := openMem(t, stream)

	got, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		wordPt("u32", "d", 0, 2, model.TypeUint32),
	}}})
	if err != nil || len(got) != 1 {
		t.Fatalf("read: %+v %v", got, err)
	}
	if v := uint32(got[0].Value.Num); v != 0x11223344 {
		t.Fatalf("uint32 = %#x, want 0x11223344", v)
	}
}
