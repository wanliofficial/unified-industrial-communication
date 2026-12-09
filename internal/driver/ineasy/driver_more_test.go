package ineasy

import (
	"context"
	"errors"
	"testing"
	"time"

	inecodec "uic/internal/codec/ineasy"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

// 本文件补 driver_test.go 未覆盖的错误/边界分支：用可编程链路注入内置从站
// 不会产生、但现场会出现的异常应答（坏 CRC、短帧、字数不符、中途断线），
// 直测 readWords/readSpan/writeOne/exchange/classify 各路径，并直测纯函数。

// timeoutErr 模拟网络超时错误（Timeout() == true）。
type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// ---------------------------------------------------------------------------
// readWords：构建错误 / 应答字数不符 / 坏 CRC / 链路断
// ---------------------------------------------------------------------------

func TestReadWordsBuildError(t *testing.T) {
	// count=0：BuildRead 本地拒绝，归为地址错。
	c := scriptConn(nil)
	if _, err := c.readWords(context.Background(), 0, 0, "read"); err == nil {
		t.Fatal("count=0 应报错")
	} else if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadWordsCountMismatch(t *testing.T) {
	// 请求 2 字，只回 1 字 → 字数不符，协议错（可重试）。
	short, _ := inecodec.BuildResponse(inecodec.FcRead, []byte{0x01, 0x00})
	c := scriptConn(short)
	if _, err := c.readWords(context.Background(), 0, 2, "read"); err == nil {
		t.Fatal("字数不符应报错")
	} else if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadWordsBadCRC(t *testing.T) {
	// 坏 CRC：ParseResponse 报 ErrChecksum，归为断链（可重试）。
	frame, _ := inecodec.BuildResponse(inecodec.FcRead, []byte{0x01, 0x00, 0x02, 0x00})
	frame[len(frame)-1] ^= 0xFF // 翻掉 CRC 低字节
	c := scriptConn(frame)
	if _, err := c.readWords(context.Background(), 0, 2, "read"); err == nil {
		t.Fatal("坏 CRC 应报错")
	} else if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v, want link failure", driver.KindOf(err))
	}
}

func TestReadWordsLinkDrop(t *testing.T) {
	// 无应答：读头时 EOF → 断链。
	c := scriptConn(nil)
	if _, err := c.readWords(context.Background(), 0, 1, "read"); err == nil {
		t.Fatal("无应答应报错")
	} else if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadWordsOK(t *testing.T) {
	// 正常：回 2 字（payload 小端 34 12 78 56 = 字 0x1234、0x5678），readWords 把每个
	// 值再写回「低字节在前」的 data，即原样 34 12 78 56。
	frame, _ := inecodec.BuildResponse(inecodec.FcRead, []byte{0x34, 0x12, 0x78, 0x56})
	c := scriptConn(frame)
	data, err := c.readWords(context.Background(), 0, 2, "read")
	if err != nil {
		t.Fatalf("readWords: %v", err)
	}
	want := []byte{0x34, 0x12, 0x78, 0x56}
	if string(data) != string(want) {
		t.Fatalf("data = % x, want % x", data, want)
	}
}

// ---------------------------------------------------------------------------
// readSpan：窗口越界 / 解码错
// ---------------------------------------------------------------------------

func TestReadSpanWindowOverflow(t *testing.T) {
	// 近点偏移 0 + 远点偏移 200：base=0、count=201 被截到 120，返回的 240 字节
	// 覆盖不到偏移 200 的点（byteOff=400）→ 窗口越界内部错。
	srv := newSim(t)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1",
		Points: []driver.PointRef{
			wordRef("near", 0, 1),
			wordRef("far", 200, 1),
		},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if byID["near"].Err != nil {
		t.Fatalf("近点应成功: %+v", byID["near"])
	}
	if byID["far"].Err == nil || driver.KindOf(byID["far"].Err) != driver.ErrInternal {
		t.Fatalf("远点应标窗口越界内部错: %+v", byID["far"])
	}
}

func TestReadSpanDecodeError(t *testing.T) {
	// PointRef.Length=1（只占 1 字）但 DataType=uint32（需 4 字节）：width=2 < 4 →
	// value.Decode 报错，逐点标协议错。
	srv := newSim(t)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1",
		Points: []driver.PointRef{{
			ID:       "u32short",
			Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
			Length:   1,
			DataType: model.TypeUint32,
		}},
	}})
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("短宽度点应标解码错: %+v", got)
	}
	// 单点是唯一点位且解码失败 → good=0，Read 把该样本错误作为整轮错误上抛。
	if err == nil {
		t.Fatal("单点整轮失败应上抛错误")
	}
	if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if driver.KindOf(got[0].Err) != driver.ErrProtocol {
		t.Fatalf("sample kind = %v", driver.KindOf(got[0].Err))
	}
}

// ---------------------------------------------------------------------------
// writeOne：字数超限 / 范围错 / 交换断链
// ---------------------------------------------------------------------------

func TestWriteWordsTooMany(t *testing.T) {
	// Length=121：一帧最多 120 字，超限归地址错。
	c := scriptConn(nil)
	res, err := c.writeOne(context.Background(), driver.WriteRequest{
		PointID:  "big",
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1, Length: 121},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1),
	})
	if err == nil {
		t.Fatal("字数超限应报错")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if res.OK {
		t.Fatalf("应回填失败结果: %+v", res)
	}
}

func TestWriteRangeError(t *testing.T) {
	// uint16 写 -1：超出无符号范围 → 地址错。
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
		t.Fatalf("应回填失败结果: %+v", res)
	}
}

func TestWriteEncodeUnsupported(t *testing.T) {
	// 非数值类型（string）在 Encode 阶段报「unsupported write type」，且不是
	// ErrRange → 归为不支持（区分于越界值的地址错）。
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
		t.Fatalf("应回填失败结果: %+v", res)
	}
}

func TestWriteExchangeError(t *testing.T) {
	// 写时链路断：exchange 返回断链，逐点回填失败。
	c := scriptConn(nil)
	res, err := c.writeOne(context.Background(), driver.WriteRequest{
		PointID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1),
	})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("写断链应上抛链路错: %v", err)
	}
	if res.OK {
		t.Fatalf("应回填失败结果: %+v", res)
	}
}

// ---------------------------------------------------------------------------
// exchange：截止时间 / 写失败 / 读超时 / 读断链
// ---------------------------------------------------------------------------

func TestExchangeUsesContextDeadline(t *testing.T) {
	// 有 ctx deadline：exchange 应把它设到链路上，而非内建兜底。
	l := progLink{respond: func(int, []byte) []byte {
		frame, _ := inecodec.BuildResponse(inecodec.FcRead, nil)
		return frame
	}}
	c := &conn{link: &l, devID: "plc1", timeout: time.Second}
	want := time.Now().Add(5 * time.Second).Truncate(time.Millisecond)
	cc, cancel := context.WithDeadline(context.Background(), want)
	defer cancel()
	if _, err := c.exchange(cc, []byte{0xAA, 0xBB}, "read"); err != nil {
		t.Fatalf("exchange: %v", err)
	}
	l.mu.Lock()
	got, set := l.dl, l.dlSet
	l.mu.Unlock()
	if !set || !got.Equal(want) {
		t.Fatalf("SetDeadline = %v (set=%v), want ctx deadline %v", got, set, want)
	}
}

func TestExchangeWriteError(t *testing.T) {
	c := &conn{link: &scriptedLink{writeErr: errors.New("wire down")}, devID: "plc1", timeout: time.Second}
	if _, err := c.exchange(context.Background(), []byte{0xAA, 0xBB}, "write"); err == nil {
		t.Fatal("写失败应报错")
	} else if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeReadTimeout(t *testing.T) {
	// 读失败且错误 Timeout()==true → 超时错。
	c := &conn{link: &scriptedLink{readErr: timeoutErr{}}, devID: "plc1", timeout: time.Second}
	if _, err := c.exchange(context.Background(), []byte{0xAA, 0xBB}, "read"); err == nil {
		t.Fatal("读超时应报错")
	} else if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeReadDisconnected(t *testing.T) {
	// 读失败且非超时/非取消 → 断链错。
	c := &conn{link: &scriptedLink{readErr: errors.New("eof")}, devID: "plc1", timeout: time.Second}
	if _, err := c.exchange(context.Background(), []byte{0xAA, 0xBB}, "read"); err == nil {
		t.Fatal("读失败应报错")
	} else if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeBadHeader(t *testing.T) {
	// 坏帧头：ParseResponse 报 ErrHeader，归为断链。
	bad := append([]byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00}, 0x00, 0x00)
	c := scriptConn(bad)
	if _, err := c.exchange(context.Background(), []byte{0xAA, 0xBB}, "read"); err == nil {
		t.Fatal("坏帧头应报错")
	} else if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeGapWaitHonored(t *testing.T) {
	// exchange 在事务前等 defaultGap（5ms）静默期：验证它不早于该时间发帧。
	l := progLink{respond: func(int, []byte) []byte {
		frame, _ := inecodec.BuildResponse(inecodec.FcRead, nil)
		return frame
	}}
	c := &conn{link: &l, devID: "plc1", timeout: time.Second}
	start := time.Now()
	if _, err := c.exchange(context.Background(), []byte{0xAA, 0xBB}, "read"); err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if d := time.Since(start); d < defaultGap {
		t.Fatalf("exchange 未等静默期: %v < %v", d, defaultGap)
	}
}

// ---------------------------------------------------------------------------
// classify
// ---------------------------------------------------------------------------

func TestClassify(t *testing.T) {
	c := &conn{devID: "plc1"}
	_ = c
	cases := []struct {
		in   error
		kind driver.ErrorKind
	}{
		{timeoutErr{}, driver.ErrTimeout},
		{context.DeadlineExceeded, driver.ErrTimeout},
		{errors.New("boom"), driver.ErrDisconnected},
	}
	for _, tc := range cases {
		err := classify("read", "plc1", tc.in)
		if driver.KindOf(err) != tc.kind {
			t.Errorf("classify(%v) kind = %v, want %v", tc.in, driver.KindOf(err), tc.kind)
		}
	}
}

// ---------------------------------------------------------------------------
// 纯函数
// ---------------------------------------------------------------------------

func TestOrderFor(t *testing.T) {
	// 显式字节序优先；否则 n>=8 用 DCBA、n<8 用 CDAB。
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

func TestEasyOrder(t *testing.T) {
	// easyOrder 恒返回 DCBA（除非显式指定）；与 orderFor 的 n>=8 分支不同。
	if got := easyOrder(2, ""); got != model.OrderDCBA {
		t.Fatalf("easyOrder 默认 DCBA: %v", got)
	}
	if got := easyOrder(2, model.OrderBADC); got != model.OrderBADC {
		t.Fatalf("显式字节序应被尊重: %v", got)
	}
}

func TestLe16(t *testing.T) {
	// 线上小端字节还原为数值：低字节在前。
	if got := le16([]byte{0x34, 0x12}); got != 0x1234 {
		t.Fatalf("le16 = %#x, want 0x1234", got)
	}
}

func TestPointWords(t *testing.T) {
	cases := []struct {
		p    driver.PointRef
		want int
	}{
		{driver.PointRef{Length: 3, DataType: model.TypeUint16}, 3}, // Length 优先
		{driver.PointRef{DataType: model.TypeUint32}, 2},            // 类型派生的字数
		{driver.PointRef{DataType: model.TypeUint16}, 1},
		{driver.PointRef{DataType: model.TypeString}, 1}, // Registers=1 兜底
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
		{driver.WriteRequest{Address: model.Address{Length: 4}, DataType: model.TypeUint16}, 4}, // Length 优先
		{driver.WriteRequest{DataType: model.TypeFloat32}, 2},                                   // 类型派生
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
	// 只认 DeadlineExceeded 或 Timeout() 接口，不做文案匹配：一个只在消息里
	// 含 "timeout" 的普通错误不算超时（会走断链分类）。
	if isTimeout(errors.New("read timeout")) {
		t.Fatal("仅文案含 timeout 的普通错误不应判为超时")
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

// ---------------------------------------------------------------------------
// 可拔线代理：建链后断线，下一次读写立即看到 EOF
// ---------------------------------------------------------------------------

func TestReadAfterLinkDrop(t *testing.T) {
	// 建链成功后拔线：下一次读应表现为断链。
	srv := newSim(t)
	p := newKillProxy(t, srv.Addr())
	ch := model.Channel{ID: "ch", Protocol: "ineasy",
		Transport: model.Transport{Kind: "tcp", Address: p.addr()}}
	cc, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device:  model.Device{ID: "plc1", ChannelID: "ch", Enabled: true},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer cc.Close()
	p.kill()
	got, err := cc.Read(context.Background(), []driver.ReadSpan{{
		ID: "s1", Points: []driver.PointRef{wordRef("d0", 0, 1)},
	}})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("拔线后读应断链: %v", err)
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填错误样本: %+v", got)
	}
}

// ---------------------------------------------------------------------------
// 元数据 / 构造 / 空 span / Write 批量错误 / deadline 兜底
// ---------------------------------------------------------------------------

func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "ineasy" {
		t.Fatalf("Meta.ID = %q, want ineasy", m.ID)
	}
	if m.Capabilities.BitAccess != driver.CapUnsupported {
		t.Fatalf("BitAccess = %v, want unsupported（逆向无数值位语义）", m.Capabilities.BitAccess)
	}
	if m.Capabilities.Read != driver.CapSupported || m.Capabilities.Write != driver.CapSupported {
		t.Fatalf("Read/Write 应支持: %+v", m.Capabilities)
	}
	if len(m.ConfigFields) == 0 || len(m.PointFields) == 0 {
		t.Fatalf("应声明 transport/point 配置字段")
	}
}

func TestNewWithSerial(t *testing.T) {
	op := func(transport.SerialConfig) (transport.Stream, error) { return nil, nil }
	d := NewWithSerial(op)
	if d == nil || d.serial == nil {
		t.Fatal("NewWithSerial 应保留注入的串口打开器")
	}
}

func TestReadEmptyPointSpan(t *testing.T) {
	// 点位为空的 span：readSpan 直接返回 nil,nil，不产生样本、不报错。
	srv := newSim(t)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{ID: "empty"}})
	if err != nil {
		t.Fatalf("空点位 span 不应报错: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("空点位 span 不应产生样本: %+v", got)
	}
}

func TestWriteBatchRangeError(t *testing.T) {
	// 两个请求，第一个成功、第二个越界：Write 逐条累积，首个错误记入 firstErr
	// 上抛，但成功项仍标记 OK。
	srv := newSim(t)
	c := open(t, srv)
	res, err := c.Write(ctx(), []driver.WriteRequest{
		{PointID: "ok", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
			DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1)},
		{PointID: "bad", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 1, Bit: -1},
			DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, -1)},
	})
	if err == nil {
		t.Fatal("含越界项的批量写应上抛错误")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	if len(res) != 2 {
		t.Fatalf("got %d results, want 2", len(res))
	}
	if !res[0].OK {
		t.Fatalf("第一项应成功: %+v", res[0])
	}
	if res[1].OK {
		t.Fatalf("第二项应失败: %+v", res[1])
	}
}

func TestExchangeContextCanceled(t *testing.T) {
	// ctx 在静默期内取消：select 走 ctx.Done()，报超时。
	c := &conn{link: scriptConn(nil).link, devID: "plc1", timeout: time.Second}
	cc, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.exchange(cc, []byte{0xAA, 0xBB}, "read"); err == nil {
		t.Fatal("已取消 ctx 的 exchange 应报错")
	} else if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeMidFrameReadError(t *testing.T) {
	// 只回 4 字节帧头就断：读头成功、读帧体失败 → 断链。
	head := []byte{0xAA, 0xBB, 0x05, 0x00} // len=5，帧体 5+2 字节但不再到达
	c := &conn{link: &scriptedLink{respond: func([]byte) []byte { return head }}, devID: "plc1", timeout: time.Second}
	if _, err := c.exchange(context.Background(), []byte{0xAA, 0xBB}, "read"); err == nil {
		t.Fatal("帧体读取失败应报错")
	} else if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestDeadlineDefault(t *testing.T) {
	// timeout=0 时回落到 3s 兜底（0 会被当成「立即超时」）。
	c := &conn{devID: "plc1"}
	if got := c.deadline(); got != 3*time.Second {
		t.Fatalf("deadline() = %v, want 3s", got)
	}
	c.timeout = 500 * time.Millisecond
	if got := c.deadline(); got != 500*time.Millisecond {
		t.Fatalf("deadline() = %v, want 500ms", got)
	}
}
