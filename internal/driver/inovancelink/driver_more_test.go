package inovancelink

import (
	"context"
	"errors"
	"testing"
	"time"

	ilcodec "uic/internal/codec/inovancelink"
	"uic/internal/driver"
	"uic/internal/model"
)

// 本文件补 driver_test.go 未覆盖的错误/边界分支：用可编程链路注入内置从站
// 不会产生、但现场会出现的异常应答（坏 SUM、短应答、字数不符、错站号、中途
// 断线、写失败），直测 readWords/readSpan/readWordSpan/writeOne/exchange/
// classify 各路径，并直测纯函数。

// timeoutErr 模拟网络超时错误（Timeout() == true）。
type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// inocBuildResponse 用 codec 组一条读字应答（每字 4 hex、高位在前）。
func inocBuildResponse(station int, words []uint16) []byte {
	data := make([]byte, 0, len(words)*2)
	for _, w := range words {
		data = append(data, byte(w>>8), byte(w))
	}
	out, _ := ilcodec.BuildResponse(station, data)
	return out
}

// inocBuildEmptyResponse 用 codec 组一条空数据应答（模拟内置从站的失败短应答，
// 主站按「字数不符」判错）。
func inocBuildEmptyResponse(station int) []byte {
	out, _ := ilcodec.BuildErrorResponse(station)
	return out
}

// ---------------------------------------------------------------------------
// readWords：构建错误 / 应答字数不符 / 链路断
// ---------------------------------------------------------------------------

func TestReadWordsBuildError(t *testing.T) {
	// count=0：BuildReadWords 本地拒绝，归为地址错。
	c := scriptConn(nil)
	if _, err := c.readWords(context.Background(), 'D', 0, 0, "read"); err == nil {
		t.Fatal("count=0 应报错")
	} else if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	// 未知区名：BuildReadWords 拒绝，归为地址错。
	if _, err := c.readWords(context.Background(), 'Z', 0, 1, "read"); err == nil {
		t.Fatal("未知区应报错")
	} else if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadWordsCountMismatch(t *testing.T) {
	// 请求 2 字，只回 1 字 → 字数不符，协议错（可重试）。
	c := scriptConn(inocBuildResponse(0, []uint16{0x1234}))
	_, err := c.readWords(context.Background(), 'D', 0, 2, "read")
	if err == nil {
		t.Fatal("字数不符应报错")
	}
	if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	// 文案应带设备与请求区间，便于现场定位（区别于笼统的「不符」）。
	if !contains(err.Error(), "D 0..1") {
		t.Fatalf("字数不符文案应含设备与区间: %v", err)
	}
}

func TestReadWordsEmptyResponseCountMismatch(t *testing.T) {
	// 内置从站失败时发空数据应答（0 字）→ 请求 1 字数不符，协议错。
	c := scriptConn(inocBuildEmptyResponse(0))
	if _, err := c.readWords(context.Background(), 'D', 0, 1, "read"); err == nil {
		t.Fatal("空应答字数不符应报错")
	} else if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadWordsLinkDrop(t *testing.T) {
	c := scriptConn(nil)
	if _, err := c.readWords(context.Background(), 'D', 0, 1, "read"); err == nil {
		t.Fatal("无应答应报错")
	} else if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadWordsOK(t *testing.T) {
	c := scriptConn(inocBuildResponse(0, []uint16{0x1234, 0x5678}))
	data, err := c.readWords(context.Background(), 'D', 0, 2, "read")
	if err != nil {
		t.Fatalf("readWords: %v", err)
	}
	want := []byte{0x12, 0x34, 0x56, 0x78}
	if string(data) != string(want) {
		t.Fatalf("data = % x, want % x", data, want)
	}
}

// ---------------------------------------------------------------------------
// readSpan：空 span / 未知区 / 混区 / 位设备拒绝 / 负地址
// ---------------------------------------------------------------------------

func TestReadSpanEmptyPoints(t *testing.T) {
	c := scriptConn(nil)
	got, err := c.readSpan(context.Background(), driver.ReadSpan{ID: "empty"})
	if err != nil || got != nil {
		t.Fatalf("空点位 span 应返回 nil,nil，got %v,%v", got, err)
	}
}

func TestReadSpanUnknownArea(t *testing.T) {
	c := scriptConn(nil)
	_, err := c.readSpan(context.Background(), driver.ReadSpan{
		ID:     "s1",
		Points: []driver.PointRef{wordRef("x", "zzz", 0, 1, model.TypeUint16)},
	})
	if err == nil {
		t.Fatal("未知区应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadSpanMixedArea(t *testing.T) {
	c := scriptConn(nil)
	_, err := c.readSpan(context.Background(), driver.ReadSpan{
		ID: "s1",
		Points: []driver.PointRef{
			wordRef("a", "d", 0, 1, model.TypeUint16),
			wordRef("b", "r", 0, 1, model.TypeUint16),
		},
	})
	if err == nil {
		t.Fatal("混区 span 应报错")
	}
	if driver.KindOf(err) != driver.ErrInternal {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadSpanBitDeviceRefused(t *testing.T) {
	// 位设备需要 BR 帧，本轮未提供 → 明确拒绝 ErrUnsupported（不猜打包格式）。
	c := scriptConn(nil)
	_, err := c.readSpan(context.Background(), driver.ReadSpan{
		ID:     "s1",
		Points: []driver.PointRef{bitRef("x0", "x", 0)},
	})
	if err == nil {
		t.Fatal("位设备读应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadSpanNegative(t *testing.T) {
	c := scriptConn(nil)
	_, err := c.readSpan(context.Background(), driver.ReadSpan{
		ID:     "s1",
		Points: []driver.PointRef{wordRef("neg", "d", -1, 1, model.TypeUint16)},
	})
	if err == nil {
		t.Fatal("负字地址应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

// ---------------------------------------------------------------------------
// readWordSpan：分帧错误继续 / 未尝试 / 断链即停
// ---------------------------------------------------------------------------

func TestReadWordSpanChunkErrorContinues(t *testing.T) {
	// 跨 2 帧的字 span：第一帧回字数不符（协议错、可重试）→ 继续读第二帧，
	// 第一帧的点位标错、第二帧的点位成功。
	l := &progLink{respond: func(call int, _ []byte) []byte {
		if call == 1 {
			return inocBuildResponse(0, []uint16{0x1111}) // 请求 64 字只回 1 字
		}
		return inocBuildResponse(0, []uint16{0x2222}) // 第二帧请求 1 字
	}}
	c := &conn{link: l, station: 0, devID: "plc1", timeout: time.Second}
	got, _ := c.Read(ctx(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{wordRef("d0", "d", 0, 1, model.TypeUint16), wordRef("d64", "d", 64, 1, model.TypeUint16)},
	}})
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if byID["d0"].Err == nil || driver.KindOf(byID["d0"].Err) != driver.ErrProtocol {
		t.Fatalf("第一帧的点应标协议错: %+v", byID["d0"])
	}
	if byID["d64"].Err != nil {
		t.Fatalf("第二帧的点应成功: %+v", byID["d64"])
	}
	if uint16(byID["d64"].Value.Num) != 0x2222 {
		t.Fatalf("d64 = %#x, want 0x2222", uint16(byID["d64"].Value.Num))
	}
}

func TestReadWordSpanUnattemptedFrame(t *testing.T) {
	// 第一帧断链 → break，第二帧未尝试：第二帧的点直接标首个错误。
	l := &progLink{respond: func(int, []byte) []byte { return nil }}
	c := &conn{link: l, station: 0, devID: "plc1", timeout: time.Second}
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{wordRef("d0", "d", 0, 1, model.TypeUint16), wordRef("d64", "d", 64, 1, model.TypeUint16)},
	}})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("首帧断链应上抛链路错: %v", err)
	}
	for _, s := range got {
		if s.Err == nil {
			t.Fatalf("%s 应失败（含未尝试帧）: %+v", s.PointID, s)
		}
	}
}

func TestReadWordSpanLinkBreakStopsChunks(t *testing.T) {
	// 跨 2 帧的字 span：第一帧断链 → 必须 break，不再发第二帧。用「第一帧失败、
	// 第二帧可成功」的链路验证：若 break 失效会去读第二帧（Write 次数变 2）。
	l := &progLink{respond: func(call int, _ []byte) []byte {
		if call == 1 {
			return nil
		}
		return inocBuildResponse(0, []uint16{0x2222})
	}}
	c := &conn{link: l, station: 0, devID: "plc1", timeout: time.Second}
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{wordRef("d0", "d", 0, 1, model.TypeUint16), wordRef("d64", "d", 64, 1, model.TypeUint16)},
	}})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("首帧断链应上抛链路错: %v", err)
	}
	for _, s := range got {
		if s.Err == nil {
			t.Fatalf("%s 应失败: %+v", s.PointID, s)
		}
	}
	l.mu.Lock()
	calls := l.calls
	l.mu.Unlock()
	if calls != 1 {
		t.Fatalf("断链后不应再发第二帧：Write 次数 = %d, want 1", calls)
	}
}

// ---------------------------------------------------------------------------
// 单点字设备布尔：位号越界回填错误样本，Read 靠 firstSampleErr 兜底上抛
// ---------------------------------------------------------------------------

func TestReadWordBoolBitErrorPropagates(t *testing.T) {
	srv := newSim(t)
	srv.srv.SetWord('D', 0, 0xFFFF)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{boolWordRef("d0.20", "d", 0, 20)},
	}})
	if err == nil {
		t.Fatal("唯一点解码失败应上抛错误")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填错误样本: %+v", got)
	}
}

// ---------------------------------------------------------------------------
// writeOne：未知区 / 位设备非 bool / 字数超限 / 范围错 / 类型错 / 交换断链
// ---------------------------------------------------------------------------

func TestWriteUnknownArea(t *testing.T) {
	c := scriptConn(nil)
	res, err := c.writeOne(context.Background(), driver.WriteRequest{
		PointID: "z", Address: model.Address{Kind: model.AddressRegister, Area: "zzz", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1),
	})
	if err == nil {
		t.Fatal("未知区应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if res.OK {
		t.Fatalf("应回填失败: %+v", res)
	}
}

func TestWriteBitDeviceNonBool(t *testing.T) {
	// 位设备即使给非 bool 值也应被拒（BW 帧未提供）。
	c := scriptConn(nil)
	res, err := c.writeOne(context.Background(), driver.WriteRequest{
		PointID: "x0", Address: model.Address{Kind: model.AddressRegister, Area: "x", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1),
	})
	if err == nil {
		t.Fatal("位设备写应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if res.OK {
		t.Fatalf("应回填失败: %+v", res)
	}
}

func TestWriteTooManyWords(t *testing.T) {
	c := scriptConn(nil)
	res, err := c.writeOne(context.Background(), driver.WriteRequest{
		PointID: "big", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 65, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1),
	})
	if err == nil {
		t.Fatal("65 字应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	// 断言走的是驱动层「一帧最多」守卫，而非 codec BuildWriteWords 的同名上限
	// （文案不同，便于区分纵深防御）。
	if !contains(err.Error(), "一帧最多") {
		t.Fatalf("应命中驱动层字数上限守卫: %v", err)
	}
	if res.OK {
		t.Fatalf("应回填失败: %+v", res)
	}
}

func TestWriteRangeError(t *testing.T) {
	c := scriptConn(nil)
	res, err := c.writeOne(context.Background(), driver.WriteRequest{
		PointID: "neg", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, -1),
	})
	if err == nil {
		t.Fatal("越界值应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if res.OK {
		t.Fatalf("应回填失败: %+v", res)
	}
}

func TestWriteUnsupportedType(t *testing.T) {
	// TypeString 无可写字节宽度 → value.Encode 报 unsupported（非 ErrRange）。
	c := scriptConn(nil)
	res, err := c.writeOne(context.Background(), driver.WriteRequest{
		PointID: "s", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		DataType: model.TypeString, Value: model.TextValue(model.TypeString, "x"),
	})
	if err == nil {
		t.Fatal("非数值类型应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if res.OK {
		t.Fatalf("应回填失败: %+v", res)
	}
}

func TestWriteExchangeError(t *testing.T) {
	c := scriptConn(nil)
	res, err := c.writeOne(context.Background(), driver.WriteRequest{
		PointID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1),
	})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("写断链应上抛链路错: %v", err)
	}
	if res.OK {
		t.Fatalf("应回填失败: %+v", res)
	}
}

func TestWriteBatchFirstErr(t *testing.T) {
	// 第一条成功、第二条未知区：Write 累积结果，首个错误上抛，成功项仍标 OK。
	srv := newSim(t)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{
		{PointID: "ok", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
			DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1)},
		{PointID: "bad", Address: model.Address{Kind: model.AddressRegister, Area: "zzz", Offset: 0, Bit: -1},
			DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1)},
	})
	if err == nil {
		t.Fatal("含错误项的批量写应上抛错误")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 2 || !res[0].OK || res[1].OK {
		t.Fatalf("结果不符: %+v", res)
	}
}

// ---------------------------------------------------------------------------
// exchange：截止时间 / 写失败 / 读超时/断线 / 坏帧 / 错站号 / ctx 取消 / SUM 坏
// ---------------------------------------------------------------------------

func TestExchangeUsesContextDeadline(t *testing.T) {
	l := &progLink{respond: func(int, []byte) []byte { return inocBuildResponse(0, []uint16{0x1234}) }}
	c := &conn{link: l, station: 0, devID: "plc1", timeout: time.Second}
	want := time.Now().Add(5 * time.Second).Truncate(time.Millisecond)
	cc, cancel := context.WithDeadline(context.Background(), want)
	defer cancel()
	if _, err := c.exchange(cc, []byte{0x02}, "read"); err != nil {
		t.Fatalf("exchange: %v", err)
	}
	l.mu.Lock()
	got, set := l.dl, l.dlSet
	l.mu.Unlock()
	if !set || !got.Equal(want) {
		t.Fatalf("SetDeadline = %v (set=%v), want ctx deadline %v", got, set, want)
	}
}

func TestExchangeDeadlineFallback(t *testing.T) {
	// 无 ctx deadline：回落到 now+timeout。
	l := &progLink{respond: func(int, []byte) []byte { return inocBuildResponse(0, []uint16{0x1234}) }}
	c := &conn{link: l, station: 0, devID: "plc1", timeout: 2 * time.Second}
	start := time.Now()
	if _, err := c.exchange(context.Background(), []byte{0x02}, "read"); err != nil {
		t.Fatalf("exchange: %v", err)
	}
	l.mu.Lock()
	got, set := l.dl, l.dlSet
	l.mu.Unlock()
	if !set {
		t.Fatal("SetDeadline 未调用")
	}
	if got.Before(start.Add(time.Second)) || got.After(start.Add(5*time.Second)) {
		t.Fatalf("回退 deadline = %v 不在合理区间", got)
	}
}

func TestExchangeContextCanceledBeforeGap(t *testing.T) {
	c := &conn{link: scriptConn(nil).link, station: 0, devID: "plc1", timeout: time.Second}
	cc, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.exchange(cc, []byte{0x02}, "read"); err == nil {
		t.Fatal("已取消 ctx 应报错")
	} else if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeWriteFailure(t *testing.T) {
	c := &conn{link: &scriptedLink{writeErr: errors.New("wire down")}, station: 0, devID: "plc1", timeout: time.Second}
	if _, err := c.exchange(context.Background(), []byte{0x02}, "write"); err == nil {
		t.Fatal("写失败应报错")
	} else if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeReadTimeout(t *testing.T) {
	c := &conn{link: &scriptedLink{readErr: timeoutErr{}}, station: 0, devID: "plc1", timeout: time.Second}
	if _, err := c.exchange(context.Background(), []byte{0x02}, "read"); err == nil {
		t.Fatal("读超时应报错")
	} else if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeReadDisconnected(t *testing.T) {
	c := &conn{link: &scriptedLink{readErr: errors.New("eof")}, station: 0, devID: "plc1", timeout: time.Second}
	if _, err := c.exchange(context.Background(), []byte{0x02}, "read"); err == nil {
		t.Fatal("读失败应报错")
	} else if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeReadErrorWhileCanceled(t *testing.T) {
	// 写帧后取消 ctx，再让读报错：走 ctx.Err()!=nil 分支 → 超时。
	cc, cancel := context.WithCancel(context.Background())
	defer cancel()
	l := &scriptedLink{respond: func([]byte) []byte { cancel(); return nil }}
	c := &conn{link: l, station: 0, devID: "plc1", timeout: time.Second}
	if _, err := c.exchange(cc, []byte{0x02}, "read"); err == nil {
		t.Fatal("应报错")
	} else if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeBadChecksum(t *testing.T) {
	// 结构完整但 SUM 错：ParseResponse 报校验错 → classify 归协议错。
	frame := inocBuildResponse(0, []uint16{0x1234})
	frame[len(frame)-1] ^= 0xFF
	c := scriptConn(frame)
	if _, err := c.exchange(context.Background(), []byte{0x02}, "read"); err == nil {
		t.Fatal("坏 SUM 应报错")
	} else if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeStationMismatch(t *testing.T) {
	frame := inocBuildResponse(9, []uint16{0x1234})
	c := scriptConn(frame)
	if _, err := c.exchange(context.Background(), []byte{0x02}, "read"); err == nil {
		t.Fatal("错站号应报错")
	} else if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

// ---------------------------------------------------------------------------
// deadline / classify / deviceOf / deviceOfName / kindLabel
// ---------------------------------------------------------------------------

func TestDeadline(t *testing.T) {
	c := &conn{devID: "plc1"}
	if got := c.deadline(); got != 3*time.Second {
		t.Fatalf("deadline() = %v, want 3s", got)
	}
	c.timeout = 500 * time.Millisecond
	if got := c.deadline(); got != 500*time.Millisecond {
		t.Fatalf("deadline() = %v, want 500ms", got)
	}
}

func TestClassify(t *testing.T) {
	c := &conn{devID: "plc1"}
	// 通用编解码错误归协议错、可重试。
	err := c.classify("read", errors.New("boom"))
	if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if driver.IsLinkFailure(err) {
		t.Fatal("协议错不应被当作链路失败")
	}
	// SUM 错同样归协议错、可重试（与 fallback 等价——两者都产出可重试的
	// ErrProtocol，测试无法区分，如实记为等价分支）。
	ck := &ilcodec.ChecksumError{Got: 1, Want: 2}
	err = c.classify("read", ck)
	if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("SUM 错 kind = %v, want protocol", driver.KindOf(err))
	}
	// 断言：SUM 错与普通错误的分类完全等价（kind 一致、都不是链路失败）。
	boom := c.classify("read", errors.New("boom"))
	if driver.KindOf(err) != driver.KindOf(boom) ||
		driver.IsLinkFailure(err) != driver.IsLinkFailure(boom) {
		t.Fatalf("SUM 错与普通错误分类应等价: %v vs %v", err, boom)
	}
}

func TestDeviceOf(t *testing.T) {
	c := &conn{devID: "plc1"}
	if d, err := c.deviceOf(wordRef("d0", "d", 0, 1, model.TypeUint16), "read"); err != nil || string(d.Letter) != "D" {
		t.Fatalf("deviceOf(d) = %+v,%v", d, err)
	}
	// 未知区：点位 ID 出现在文案里。
	_, err := c.deviceOf(wordRef("pt1", "zzz", 0, 1, model.TypeUint16), "read")
	if err == nil || driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("deviceOf(zzz) = %v", err)
	}
	if !contains(err.Error(), "pt1") {
		t.Fatalf("错误文案应含点位 ID: %v", err)
	}
	// 无点位 ID 时不拼点位前缀。
	if _, err := c.deviceOfName("read", "zzz", ""); err == nil {
		t.Fatal("未知区应报错")
	}
}

func TestKindLabel(t *testing.T) {
	if kindLabel(ilcodec.KindBit) != "位" {
		t.Fatalf("kindLabel(bit) = %q, want 位", kindLabel(ilcodec.KindBit))
	}
	if kindLabel(ilcodec.KindWord) != "字" {
		t.Fatalf("kindLabel(word) = %q, want 字", kindLabel(ilcodec.KindWord))
	}
}

// ---------------------------------------------------------------------------
// spanWordRange
// ---------------------------------------------------------------------------

func TestSpanWordRange(t *testing.T) {
	min, max, err := spanWordRange(driver.ReadSpan{Points: []driver.PointRef{
		wordRef("a", "d", 10, 1, model.TypeUint16),
		wordRef("b", "d", 5, 2, model.TypeUint32),
	}}, "plc1")
	if err != nil || min != 5 || max != 10 {
		t.Fatalf("spanWordRange = %d,%d,%v, want 5,10,nil", min, max, err)
	}
	// 空 span → (0,-1,nil)。
	if mn, mx, err := spanWordRange(driver.ReadSpan{}, "plc1"); err != nil || mn != 0 || mx != -1 {
		t.Fatalf("空 span = %d,%d,%v, want 0,-1,nil", mn, mx, err)
	}
	// 负地址 → 地址错。
	if _, _, err := spanWordRange(driver.ReadSpan{Points: []driver.PointRef{wordRef("n", "d", -1, 1, model.TypeUint16)}}, "plc1"); err == nil {
		t.Fatal("负地址应报错")
	} else if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

// ---------------------------------------------------------------------------
// decodePoint
// ---------------------------------------------------------------------------

func TestDecodePointValue(t *testing.T) {
	data := []byte{0x12, 0x34}
	s, err := decodePoint(wordRef("d0", "d", 0, 1, model.TypeUint16), 0, data, "plc1")
	if err != nil || uint16(s.Value.Num) != 0x1234 {
		t.Fatalf("decodePoint = %+v,%v", s, err)
	}
}

func TestDecodePointBool(t *testing.T) {
	data := []byte{0x00, 0b1000}
	s, err := decodePoint(boolWordRef("d0.3", "d", 0, 3), 0, data, "plc1")
	if err != nil || !s.Value.Bool {
		t.Fatalf("decodePoint bool = %+v,%v", s, err)
	}
}

func TestDecodePointBoolBitOutOfRange(t *testing.T) {
	data := []byte{0x00, 0xFF}
	_, err := decodePoint(boolWordRef("d0.20", "d", 0, 20), 0, data, "plc1")
	if err == nil || driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("decodePoint(bit20) = %v", err)
	}
}

func TestDecodePointWindowOverflow(t *testing.T) {
	// 窗口越界守卫：byteOff 超出 data 长度直接报内部错（纵深防御）。
	_, err := decodePoint(wordRef("far", "d", 100, 1, model.TypeUint16), 100, []byte{0x00, 0x00}, "plc1")
	if err == nil || driver.KindOf(err) != driver.ErrInternal {
		t.Fatalf("窗口越界应报内部错: %v", err)
	}
}

func TestDecodePointDecodeError(t *testing.T) {
	data := []byte{0x12, 0x34}
	_, err := decodePoint(wordRef("sh", "d", 0, 1, model.TypeUint32), 0, data, "plc1")
	if err == nil || driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("decodePoint(u32 short) = %v", err)
	}
}

// ---------------------------------------------------------------------------
// 纯函数：orderFor / pointWords / reqWords
// ---------------------------------------------------------------------------

func TestOrderFor(t *testing.T) {
	if got := orderFor(2, model.OrderBADC); got != model.OrderBADC {
		t.Fatalf("显式字节序应被尊重: %v", got)
	}
	if got := orderFor(2, ""); got != model.OrderCDAB {
		t.Fatalf("n<8 默认 CDAB: %v", got)
	}
	if got := orderFor(8, ""); got != model.OrderDCBA {
		t.Fatalf("n>=8 默认 DCBA: %v", got)
	}
}

func TestPointWords(t *testing.T) {
	cases := []struct {
		p    driver.PointRef
		want int
	}{
		{driver.PointRef{DataType: model.TypeBool}, 1},              // bool 恒 1 字
		{driver.PointRef{Length: 3, DataType: model.TypeUint16}, 3}, // Length 优先
		{driver.PointRef{DataType: model.TypeUint32}, 2},            // 类型派生
		{driver.PointRef{DataType: model.TypeUint16}, 1},
	}
	for _, tc := range cases {
		if got := pointWords(tc.p); got != tc.want {
			t.Errorf("pointWords = %d, want %d", got, tc.want)
		}
	}
}

func TestReqWords(t *testing.T) {
	cases := []struct {
		req  driver.WriteRequest
		want int
	}{
		{driver.WriteRequest{Address: model.Address{Length: 4}, DataType: model.TypeUint16}, 4},
		{driver.WriteRequest{DataType: model.TypeUint32}, 2},
		{driver.WriteRequest{DataType: model.TypeUint16}, 1},
	}
	for _, tc := range cases {
		if got := reqWords(tc.req); got != tc.want {
			t.Errorf("reqWords = %d, want %d", got, tc.want)
		}
	}
}

func TestQualityOf(t *testing.T) {
	cases := []struct {
		err  error
		want model.Quality
	}{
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
	if !isTimeout(errors.New("read TIMEOUT now")) {
		t.Fatal("含 timeout 文案（大小写不敏感）应判为超时")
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

// contains 是字符串包含的小工具（避免额外 import）。
func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// bitRef 构造一个位设备点位（用于验证位设备读/写被明确拒绝）。
func bitRef(id, area string, offset int) driver.PointRef {
	return driver.PointRef{
		ID:       id,
		Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: offset, Bit: -1},
		DataType: model.TypeBool,
		Length:   1,
	}
}

// ---------------------------------------------------------------------------
// Meta / 站号（原文件用例，改写时保留）
// ---------------------------------------------------------------------------

func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "inovancelink" {
		t.Fatalf("Meta.ID = %q, want inovancelink", m.ID)
	}
	if m.SDKVersion != driver.SDKVersion {
		t.Fatalf("SDKVersion = %q, want %q", m.SDKVersion, driver.SDKVersion)
	}
	if len(m.Roles) != 1 || m.Roles[0] != driver.RoleMaster {
		t.Fatalf("Roles = %v, want [master]", m.Roles)
	}
	wantTr := map[string]bool{"serial": false, "tcp": false}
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
		c.MultiRead != driver.CapSupported {
		t.Fatalf("Capabilities = %+v, want Read/Write/MultiRead supported", c)
	}
}

func TestStationOf(t *testing.T) {
	if st, err := stationOf(model.Device{ID: "d"}); err != nil || st != 0 {
		t.Fatalf("stationOf(default) = (%d,%v), want (0,nil)", st, err)
	}
	if _, err := stationOf(model.Device{ID: "d", UnitID: 16}); err == nil {
		t.Fatal("station 16 accepted, want error")
	}
}

// ---------------------------------------------------------------------------
// 补充可达分支：readSpan 第二点未知区
// ---------------------------------------------------------------------------

func TestReadSpanSecondPointUnknownArea(t *testing.T) {
	// 第一点合法、第二点未知区：走 readSpan 内循环的 deviceOf 错误分支。
	c := scriptConn(nil)
	_, err := c.readSpan(context.Background(), driver.ReadSpan{
		ID: "s1",
		Points: []driver.PointRef{
			wordRef("d0", "d", 0, 1, model.TypeUint16),
			wordRef("zz", "zzz", 0, 1, model.TypeUint16),
		},
	})
	if err == nil || driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("第二点未知区应报地址错: %v", err)
	}
}

func TestReadPartialSuccessNoError(t *testing.T) {
	// 一个 span 成功、另一个 span 整段地址错（非链路失败）：good>0 时 Read 应返回
	// nil 错误（部分成功），成功点位的样本仍为 good。用于钉住 good 计数语义。
	srv := newSim(t)
	srv.srv.SetWord('D', 0, 0x2222)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{
		{ID: "ok", Points: []driver.PointRef{wordRef("d0", "d", 0, 1, model.TypeUint16)}},
		{ID: "bad", Points: []driver.PointRef{wordRef("zz", "zzz", 0, 1, model.TypeUint16)}},
	})
	if err != nil {
		t.Fatalf("部分成功不应上抛错误: %v", err)
	}
	if len(got) != 1 || got[0].Err != nil || uint16(got[0].Value.Num) != 0x2222 {
		t.Fatalf("成功点样本不符: %+v", got)
	}
}
