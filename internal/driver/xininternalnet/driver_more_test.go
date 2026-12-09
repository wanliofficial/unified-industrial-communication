package xininternalnet

import (
	"context"
	"errors"
	"testing"
	"time"

	xin "uic/internal/codec/xininternalnet"
	"uic/internal/driver"
	"uic/internal/model"
)

// 本文件补 driver_test.go 未覆盖的错误/边界分支：用可编程链路注入内置从站
// 不会产生、但现场会出现的异常应答（错功能码、字节数不符、错事务 id、中途断线、
// 写失败），直测 readWords/readBits/readGroup/readSpan/writeOne/exchange/classify
// 各路径，并直测纯函数。

// timeoutErr 模拟网络超时错误（Timeout() == true）。
type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func scriptConn(resp []byte) *conn {
	return &conn{
		link:    &scriptedLink{respond: func([]byte) []byte { return resp }},
		station: 1,
		devID:   "dev1",
		timeout: time.Second,
		codes:   map[string]byte{"d": 0x0A, "m": 0x0B},
	}
}

// respFrom 以请求里的事务 id 组一条应答（与 sim 一致的回显语义）。
func respFrom(req []byte, fc byte, data []byte) []byte {
	txid := uint16(0)
	if len(req) >= 2 {
		txid = uint16(req[0])<<8 | uint16(req[1])
	}
	return buildResp(txid, 1, fc, data)
}

// scriptConnEcho 返回回声事务 id、固定功能码/数据应答的连接。
func scriptConnEcho(fc byte, data []byte) *conn {
	return &conn{
		link:    &scriptedLink{respond: func(req []byte) []byte { return respFrom(req, fc, data) }},
		station: 1,
		devID:   "dev1",
		timeout: time.Second,
		codes:   map[string]byte{"d": 0x0A, "m": 0x0B},
	}
}

// ---------------------------------------------------------------------------
// readWords：错功能码 / 字节数不符 / 链路断
// ---------------------------------------------------------------------------

func TestReadWordsBadFC(t *testing.T) {
	c := scriptConnEcho(xin.FCBitRead, []byte{0x02, 0xFF})
	if _, err := c.readWords(ctx(), 0x0A, 0, 1); err == nil {
		t.Fatal("错功能码应报错")
	} else if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadWordsByteCountMismatch(t *testing.T) {
	// 请求 2 字（4 字节），只回 2 字节 → 字节数不符，协议错（可重试）。
	c := scriptConnEcho(xin.FCWordRead, []byte{0x02, 0x12, 0x34})
	if _, err := c.readWords(ctx(), 0x0A, 0, 2); err == nil {
		t.Fatal("字节数不符应报错")
	} else if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadWordsDataLenMismatch(t *testing.T) {
	// ByteCount 声明匹配但 Data 实际长度不足（防御分支）。
	c := scriptConnEcho(xin.FCWordRead, []byte{0x02, 0x12, 0x34})
	if _, err := c.readWords(ctx(), 0x0A, 0, 1); err == nil {
		t.Fatalf("Data 长度与请求不符应报错: %v", err)
	} else if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadWordsLinkDrop(t *testing.T) {
	c := scriptConn(nil)
	if _, err := c.readWords(ctx(), 0x0A, 0, 1); err == nil {
		t.Fatal("无应答应报错")
	} else if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadWordsOK(t *testing.T) {
	c := scriptConnEcho(xin.FCWordRead, []byte{0x12, 0x34, 0x56, 0x78}) // 2 字 = 4 字节
	data, err := c.readWords(ctx(), 0x0A, 0, 2)
	if err != nil {
		t.Fatalf("readWords: %v", err)
	}
	want := []byte{0x12, 0x34, 0x56, 0x78}
	if string(data) != string(want) {
		t.Fatalf("data = % x, want % x", data, want)
	}
}

// ---------------------------------------------------------------------------
// readBits：错功能码 / 字节数不足 / 正常
// ---------------------------------------------------------------------------

func TestReadBitsBadFC(t *testing.T) {
	c := scriptConnEcho(xin.FCWordRead, []byte{0x02, 0x12, 0x34})
	if _, err := c.readBits(ctx(), 0x0B, 0, 3); err == nil {
		t.Fatal("错功能码应报错")
	} else if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadBitsTooFewBytes(t *testing.T) {
	// 请求 3 位需 1 字节，应答 0 字节 → 字节数不足，协议错。
	c := scriptConnEcho(xin.FCBitRead, nil)
	if _, err := c.readBits(ctx(), 0x0B, 0, 3); err == nil {
		t.Fatal("字节数不足应报错")
	} else if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestReadBitsOK(t *testing.T) {
	// 应答多给 1 字节，readBits 应截到 ceil(count/8)=1 字节。
	c := scriptConnEcho(xin.FCBitRead, []byte{0b00000101, 0xFF})
	data, err := c.readBits(ctx(), 0x0B, 0, 3)
	if err != nil {
		t.Fatalf("readBits: %v", err)
	}
	if len(data) != 1 || data[0] != 0b00000101 {
		t.Fatalf("data = % x", data)
	}
}

// ---------------------------------------------------------------------------
// readGroup：位/字分派
// ---------------------------------------------------------------------------

func TestReadGroupWord(t *testing.T) {
	c := scriptConnEcho(xin.FCWordRead, []byte{0x12, 0x34}) // 1 字 = 2 字节
	data, err := c.readGroup(ctx(), false, 0x0A, 0, 1)
	if err != nil {
		t.Fatalf("readGroup word: %v", err)
	}
	if string(data) != string([]byte{0x12, 0x34}) {
		t.Fatalf("data = % x", data)
	}
}

func TestReadGroupBit(t *testing.T) {
	c := scriptConnEcho(xin.FCBitRead, []byte{0xFF})
	data, err := c.readGroup(ctx(), true, 0x0B, 0, 8)
	if err != nil {
		t.Fatalf("readGroup bit: %v", err)
	}
	if len(data) != 1 || data[0] != 0xFF {
		t.Fatalf("data = % x", data)
	}
}

func TestReadGroupBitMultiChunk(t *testing.T) {
	// 位组跨 2000 位 → 2 帧（每帧 ≤1920 位），验证分块拷贝。
	l := &progLink{respond: func(call int, req []byte) []byte {
		if call == 1 {
			return respFrom(req, xin.FCBitRead, bytesOf(240, 0xFF)) // 1920 位 = 240 字节
		}
		return respFrom(req, xin.FCBitRead, bytesOf(10, 0x00)) // 剩余 80 位 = 10 字节
	}}
	c := &conn{link: l, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"m": 0x0B}}
	data, err := c.readGroup(ctx(), true, 0x0B, 0, 2000)
	if err != nil {
		t.Fatalf("readGroup bit multi-chunk: %v", err)
	}
	if len(data) != 250 {
		t.Fatalf("len = %d, want 250", len(data))
	}
	// 分块必须拷到各自字节偏移：首块 0..239 为 0xFF，第二块 240..249 为 0x00。
	if data[0] != 0xFF || data[239] != 0xFF || data[240] != 0x00 || data[249] != 0x00 {
		t.Fatalf("分块拼接错误: head=%#x @239=%#x @240=%#x tail=%#x", data[0], data[239], data[240], data[249])
	}
}

func TestReadGroupWordMultiChunk(t *testing.T) {
	// 字组跨 130 字 → 2 帧（每帧 ≤120 字），验证按字偏移拼接。
	l := &progLink{respond: func(call int, req []byte) []byte {
		if call == 1 {
			return respFrom(req, xin.FCWordRead, bytesOf(240, 0xAA)) // 120 字 = 240 字节
		}
		return respFrom(req, xin.FCWordRead, bytesOf(20, 0xBB)) // 剩余 10 字 = 20 字节
	}}
	c := &conn{link: l, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"d": 0x0A}}
	data, err := c.readGroup(ctx(), false, 0x0A, 0, 130)
	if err != nil {
		t.Fatalf("readGroup word multi-chunk: %v", err)
	}
	if len(data) != 260 {
		t.Fatalf("len = %d, want 260", len(data))
	}
	if data[0] != 0xAA || data[239] != 0xAA || data[240] != 0xBB || data[259] != 0xBB {
		t.Fatalf("字组分块拼接错误: head=%#x @239=%#x @240=%#x tail=%#x", data[0], data[239], data[240], data[259])
	}
}

func bytesOf(n int, v byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = v
	}
	return b
}

// ---------------------------------------------------------------------------
// decodeElement：字/位/窗口越界/解码错
// ---------------------------------------------------------------------------

func TestDecodeElementWord(t *testing.T) {
	// 线上小端（低字节在前），wordOrder 默认 DCBA 会整体反序回大端 → 0x1234。
	data := []byte{0x34, 0x12}
	s := decodeElement(false, data, 0, wordRef("d0", "d", 0, 1, model.TypeUint16))
	if s.Err != nil || uint16(s.Value.Num) != 0x1234 {
		t.Fatalf("decodeElement word = %+v", s)
	}
}

func TestDecodeElementBit(t *testing.T) {
	data := []byte{0b00000100} // bit2 = 1
	s := decodeElement(true, data, 0, bitRef("m2", "m", 2))
	if s.Err != nil || !s.Value.Bool {
		t.Fatalf("decodeElement bit = %+v", s)
	}
}

func TestDecodeElementBitWindowOverflow(t *testing.T) {
	// 位窗口越界守卫：idx/8 超出 data 长度 → 内部错（纵深防御）。
	s := decodeElement(true, []byte{0x00}, 100, bitRef("m200", "m", 200))
	if s.Err == nil || driver.KindOf(s.Err) != driver.ErrInternal {
		t.Fatalf("位窗口越界应报内部错: %+v", s)
	}
}

func TestDecodeElementWordWindowOverflow(t *testing.T) {
	// 字窗口越界守卫：byteOff+width*2 超出 data 长度 → 内部错。
	s := decodeElement(false, []byte{0x00, 0x00}, 0, wordRef("far", "d", 100, 1, model.TypeUint16))
	if s.Err == nil || driver.KindOf(s.Err) != driver.ErrInternal {
		t.Fatalf("字窗口越界应报内部错: %+v", s)
	}
}

func TestDecodeElementWordDecodeError(t *testing.T) {
	// uint32 但只有 1 字数据 → value.Decode 报协议错。
	data := []byte{0x12, 0x34}
	s := decodeElement(false, data, 0, wordRef("sh", "d", 0, 1, model.TypeUint32))
	if s.Err == nil || driver.KindOf(s.Err) != driver.ErrProtocol {
		t.Fatalf("短宽度点应标解码错: %+v", s)
	}
}

// ---------------------------------------------------------------------------
// writeOne：字数超限 / 交换断链
// ---------------------------------------------------------------------------

func TestWriteTooManyWords(t *testing.T) {
	c := scriptConn(nil)
	res, err := c.writeOne(ctx(), driver.WriteRequest{PointID: "big",
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 200, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1)})
	if err == nil {
		t.Fatal("200 字应被拒绝")
	}
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
	// 断言走的是驱动层「一帧最多」守卫。
	if !contains(err.Error(), "一帧最多") {
		t.Fatalf("应命中驱动层字数上限守卫: %v", err)
	}
	if res.OK {
		t.Fatalf("应回填失败: %+v", res)
	}
}

func TestWriteWordExchangeError(t *testing.T) {
	c := scriptConn(nil)
	res, err := c.writeOne(ctx(), driver.WriteRequest{PointID: "d0",
		Address:  model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Bit: -1},
		DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 1)})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("写断链应上抛链路错: %v", err)
	}
	if res.OK {
		t.Fatalf("应回填失败: %+v", res)
	}
}

func TestWriteBitExchangeError(t *testing.T) {
	c := scriptConn(nil)
	res, err := c.writeOne(ctx(), driver.WriteRequest{PointID: "m0",
		Address:  model.Address{Kind: model.AddressRegister, Area: "m", Offset: 0, Bit: -1},
		DataType: model.TypeBool, Value: model.BoolValue(true)})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("位写断链应上抛链路错: %v", err)
	}
	if res.OK {
		t.Fatalf("应回填失败: %+v", res)
	}
}

// ---------------------------------------------------------------------------
// exchange：事务 id / 写失败 / 读超时/断线 / ctx 取消 / deadline / build 错
// ---------------------------------------------------------------------------

func TestExchangeTXIDMismatch(t *testing.T) {
	// 应答事务 id 与请求不一致 → 协议错（防串包）。
	c := scriptConn(buildResp(999, 1, xin.FCWordRead, []byte{0x02, 0x12, 0x34}))
	if _, err := c.exchange(ctx(), func(txid uint16) ([]byte, error) {
		return xin.BuildReadWords(txid, c.station, 0x0A, 0, 1)
	}, "read"); err == nil {
		t.Fatal("事务 id 不匹配应报错")
	} else if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeWriteFailure(t *testing.T) {
	c := &conn{link: &scriptedLink{writeErr: errors.New("wire down")}, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"d": 0x0A}}
	if _, err := c.exchange(ctx(), func(txid uint16) ([]byte, error) {
		return xin.BuildReadWords(txid, c.station, 0x0A, 0, 1)
	}, "write"); err == nil {
		t.Fatal("写失败应报错")
	} else if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	} else if !contains(err.Error(), "write failed") {
		t.Fatalf("应命中写失败分支: %v", err)
	}
}

func TestExchangeReadTimeout(t *testing.T) {
	c := &conn{link: &scriptedLink{readErr: timeoutErr{}}, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"d": 0x0A}}
	if _, err := c.exchange(ctx(), func(txid uint16) ([]byte, error) {
		return xin.BuildReadWords(txid, c.station, 0x0A, 0, 1)
	}, "read"); err == nil {
		t.Fatal("读超时应报错")
	} else if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeReadDisconnected(t *testing.T) {
	c := &conn{link: &scriptedLink{readErr: errors.New("eof")}, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"d": 0x0A}}
	if _, err := c.exchange(ctx(), func(txid uint16) ([]byte, error) {
		return xin.BuildReadWords(txid, c.station, 0x0A, 0, 1)
	}, "read"); err == nil {
		t.Fatal("读失败应报错")
	} else if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeReadErrorWhileCanceled(t *testing.T) {
	// 读帧期间取消 ctx → classify 归超时（读错误 + ctx 已取消）。
	cc, cancel := context.WithCancel(context.Background())
	defer cancel()
	l := &scriptedLink{readErr: errors.New("boom")}
	c := &conn{link: l, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"d": 0x0A}}
	// 应答不足 6 字节 → 第一次 ReadFull 失败，此时 ctx 已取消。
	go func() {
		time.Sleep(2 * time.Millisecond)
		cancel()
	}()
	if _, err := c.exchange(cc, func(txid uint16) ([]byte, error) {
		return xin.BuildReadWords(txid, c.station, 0x0A, 0, 1)
	}, "read"); err == nil {
		t.Fatal("应报错")
	} else if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("ctx 取消后读错应归超时: %v", driver.KindOf(err))
	}
}

func TestExchangeContextCanceledBeforeGap(t *testing.T) {
	c := &conn{link: scriptConn(nil).link, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"d": 0x0A}}
	cc, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.exchange(cc, func(txid uint16) ([]byte, error) {
		return xin.BuildReadWords(txid, c.station, 0x0A, 0, 1)
	}, "read"); err == nil {
		t.Fatal("已取消 ctx 应报错")
	} else if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeBadResponse(t *testing.T) {
	// 应答帧结构不完整（ParseResponse 报错）→ classify 归断链。
	c := scriptConn([]byte{0x00, 0x01, 0x00}) // 残缺 MBAP
	if _, err := c.exchange(ctx(), func(txid uint16) ([]byte, error) {
		return xin.BuildReadWords(txid, c.station, 0x0A, 0, 1)
	}, "read"); err == nil {
		t.Fatal("坏应答应报错")
	} else if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeBuildError(t *testing.T) {
	// build 返回错误 → 归地址错（不猜 DataCode）。
	c := &conn{link: scriptConn(nil).link, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"d": 0x0A}}
	if _, err := c.exchange(ctx(), func(uint16) ([]byte, error) {
		return nil, errors.New("cannot build")
	}, "read"); err == nil {
		t.Fatal("build 错应报错")
	} else if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeUsesContextDeadline(t *testing.T) {
	l := &progLink{respond: func(_ int, req []byte) []byte { return respFrom(req, xin.FCWordRead, []byte{0x02, 0x12, 0x34}) }}
	c := &conn{link: l, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"d": 0x0A}}
	want := time.Now().Add(5 * time.Second).Truncate(time.Millisecond)
	cc, cancel := context.WithDeadline(context.Background(), want)
	defer cancel()
	if _, err := c.exchange(cc, func(txid uint16) ([]byte, error) {
		return xin.BuildReadWords(txid, c.station, 0x0A, 0, 1)
	}, "read"); err != nil {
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
	l := &progLink{respond: func(_ int, req []byte) []byte { return respFrom(req, xin.FCWordRead, []byte{0x02, 0x12, 0x34}) }}
	c := &conn{link: l, station: 1, devID: "dev1", timeout: 2 * time.Second, codes: map[string]byte{"d": 0x0A}}
	start := time.Now()
	if _, err := c.exchange(context.Background(), func(txid uint16) ([]byte, error) {
		return xin.BuildReadWords(txid, c.station, 0x0A, 0, 1)
	}, "read"); err != nil {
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

func TestExchangeIncrementsTXID(t *testing.T) {
	// 连续两次 exchange：事务 id 应自增，sim 用回显事务 id 应答。
	l := &progLink{respond: func(call int, req []byte) []byte {
		txid := uint16(req[0])<<8 | uint16(req[1])
		return buildResp(txid, 1, xin.FCWordRead, []byte{0x02, 0x12, 0x34})
	}}
	c := &conn{link: l, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"d": 0x0A}, txid: 5}
	if _, err := c.exchange(ctx(), func(txid uint16) ([]byte, error) {
		return xin.BuildReadWords(txid, c.station, 0x0A, 0, 1)
	}, "read"); err != nil {
		t.Fatalf("exchange 1: %v", err)
	}
	if c.txid != 6 {
		t.Fatalf("txid = %d, want 6", c.txid)
	}
}

// ---------------------------------------------------------------------------
// classify / deadline
// ---------------------------------------------------------------------------

func TestClassify(t *testing.T) {
	if driver.KindOf(classify("read", "dev1", timeoutErr{})) != driver.ErrTimeout {
		t.Fatal("超时错误应归 ErrTimeout")
	}
	if driver.KindOf(classify("read", "dev1", errors.New("boom"))) != driver.ErrDisconnected {
		t.Fatal("普通读错误应归 ErrDisconnected")
	}
}

func TestDeadline(t *testing.T) {
	c := &conn{devID: "dev1"}
	if got := c.deadline(); got != 3*time.Second {
		t.Fatalf("deadline() = %v, want 3s", got)
	}
	c.timeout = 500 * time.Millisecond
	if got := c.deadline(); got != 500*time.Millisecond {
		t.Fatalf("deadline() = %v, want 500ms", got)
	}
}

// ---------------------------------------------------------------------------
// parseDataCodes / parseByte / firstCode / codeFor
// ---------------------------------------------------------------------------

func TestParseDataCodesMore(t *testing.T) {
	// 空串 → 空 map（无错）。
	m, err := parseDataCodes("")
	if err != nil || len(m) != 0 {
		t.Fatalf("空串应得空 map: %v, %v", m, err)
	}
	// 缺 = 形式。
	if _, err := parseDataCodes("d:0x00"); err == nil {
		t.Fatal("缺 = 应报错")
	}
	// 缺区名。
	if _, err := parseDataCodes("=0x00"); err == nil {
		t.Fatal("缺区名应报错")
	}
	// 非法字节。
	if _, err := parseDataCodes("d=0xZZ"); err == nil {
		t.Fatal("非法字节应报错")
	}
}

func TestParseByte(t *testing.T) {
	cases := []struct {
		in   string
		want byte
	}{
		{"0x0A", 0x0A}, {"10", 10}, {" 0xFF ", 0xFF}, {"255", 255},
	}
	for _, tc := range cases {
		got, err := parseByte(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("parseByte(%q) = %#x, %v; want %#x", tc.in, got, err, tc.want)
		}
	}
	if _, err := parseByte("256"); err == nil {
		t.Fatal("超范围字节应报错")
	}
	if _, err := parseByte("zzz"); err == nil {
		t.Fatal("非法数字应报错")
	}
}

func TestFirstCode(t *testing.T) {
	// 取映射里排序最小的区名对应的 DataCode。
	got := firstCode(map[string]byte{"m": 0x0B, "d": 0x0A, "x": 0x01})
	if got != 0x0A {
		t.Fatalf("firstCode = %#x, want 0x0A (区名 d 最小)", got)
	}
}

func TestCodeForEmptyArea(t *testing.T) {
	c := &conn{codes: map[string]byte{"d": 0x0A}}
	// 空区名 → 明确报「area 为空」。
	for _, area := range []string{"  ", ""} {
		_, err := c.codeFor(area)
		if err == nil || !contains(err.Error(), "area 为空") {
			t.Fatalf("空区名 %q 应报 area 为空: %v", area, err)
		}
	}
}

// ---------------------------------------------------------------------------
// 纯函数：wordOrder / pointWords / reqWords
// ---------------------------------------------------------------------------

func TestWordOrder(t *testing.T) {
	if got := wordOrder(""); got != model.OrderDCBA {
		t.Fatalf("空字节序默认 DCBA: %v", got)
	}
	if got := wordOrder(model.OrderBADC); got != model.OrderBADC {
		t.Fatalf("显式字节序应被尊重: %v", got)
	}
}

func TestPointWordsMore(t *testing.T) {
	cases := []struct {
		p    driver.PointRef
		want int
	}{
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

func TestReqWordsMore(t *testing.T) {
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

func TestQualityOfMore(t *testing.T) {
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

func TestIsTimeoutMore(t *testing.T) {
	if !isTimeout(context.DeadlineExceeded) {
		t.Fatal("DeadlineExceeded 应判为超时")
	}
	if !isTimeout(timeoutErr{}) {
		t.Fatal("Timeout()==true 应判为超时")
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

// ---------------------------------------------------------------------------
// 覆盖补强：Meta / Probe exchange 错误 / 分组乱序 / 链路断即停 / 非链路错继续读 /
// 解码错上抛 / 读组错误 / exchange 二段读错 / 应答解析错 / 数字区名回落
// ---------------------------------------------------------------------------

func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "xininternalnet" {
		t.Fatalf("Meta.ID = %q, want xininternalnet", m.ID)
	}
	c := m.Capabilities
	if c.Read != driver.CapSupported || c.Write != driver.CapSupported ||
		c.MultiRead != driver.CapSupported || c.BitAccess != driver.CapSupported {
		t.Fatalf("读写/多位/位能力声明错误: %+v", c)
	}
	if c.Subscribe != driver.CapUnsupported || c.Discovery != driver.CapUnsupported {
		t.Fatalf("订阅/发现应不支持: %+v", c)
	}
	if len(m.Roles) != 1 || m.Roles[0] != driver.RoleMaster {
		t.Fatalf("应声明主站角色: %+v", m.Roles)
	}
}

func TestProbeExchangeError(t *testing.T) {
	// exchange 阶段读失败（链路断）→ Probe 直接上抛该错误。
	c := &conn{link: &scriptedLink{readErr: errors.New("eof")}, station: 1, devID: "dev1",
		timeout: time.Second, codes: map[string]byte{"d": 0x0A}}
	if err := c.Probe(ctx()); err == nil {
		t.Fatal("exchange 失败的 probe 应报错")
	}
}

func TestReadSpanPointsOutOfOrder(t *testing.T) {
	// 点位乱序（高偏移在前、低偏移在后）→ 组窗口必须取最小偏移（off < lo 分支）。
	srv := newSim(t)
	srv.srv.SetWord(0x0A, 0, 0x1234)
	srv.srv.SetWord(0x0A, 5, 0x00AA)
	c := open(t, srv)
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1",
		Points: []driver.PointRef{
			wordRef("d5", "d", 5, 1, model.TypeUint16),
			wordRef("d0", "d", 0, 1, model.TypeUint16),
		},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if uint16(byID["d5"].Value.Num) != 0x00AA || uint16(byID["d0"].Value.Num) != 0x1234 {
		t.Fatalf("乱序点位值错误: %+v", byID)
	}
}

func TestReadSpanLinkFailureStopsRemainingGroups(t *testing.T) {
	// 同一 span 含字组与位组，字组先读且链路断 → 剩余位组直接标记失败，不再发帧。
	l := &progLink{readErr: errors.New("eof")}
	c := &conn{link: l, station: 1, devID: "dev1",
		timeout: time.Second, codes: map[string]byte{"d": 0x0A, "m": 0x0B}}
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1",
		Points: []driver.PointRef{
			wordRef("d0", "d", 0, 1, model.TypeUint16),
			bitRef("m0", "m", 0),
		},
	}})
	if err == nil || !driver.IsLinkFailure(err) {
		t.Fatalf("字组断链应上抛链路错: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("应有两样本: %+v", got)
	}
	for _, s := range got {
		if s.Err == nil {
			t.Fatalf("%s 应标记失败（链路断后剩余组不再读）: %+v", s.PointID, s)
		}
	}
	l.mu.Lock()
	calls := l.calls
	l.mu.Unlock()
	if calls != 1 {
		t.Fatalf("断链后剩余组不应再发帧：Write 次数 = %d, want 1", calls)
	}
}

func TestReadSpanNonLinkGroupErrorContinues(t *testing.T) {
	// 字组读回非链路错（协议错），位组应继续读（continue 分支），最终点位各有结果。
	l := &progLink{respond: func(call int, req []byte) []byte {
		if call == 1 {
			return respFrom(req, xin.FCBitRead, []byte{0x00, 0x00}) // 错功能码 → 字组协议错（非链路）
		}
		return respFrom(req, xin.FCBitRead, []byte{0x01}) // 位组正常，m0 = 1
	}}
	c := &conn{link: l, station: 1, devID: "dev1", timeout: time.Second, codes: map[string]byte{"d": 0x0A, "m": 0x0B}}
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID: "s1",
		Points: []driver.PointRef{
			wordRef("d0", "d", 0, 1, model.TypeUint16),
			bitRef("m0", "m", 0),
		},
	}})
	if err != nil {
		t.Fatalf("有成功点不应上抛错误: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if byID["d0"].Err == nil || driver.KindOf(byID["d0"].Err) != driver.ErrProtocol {
		t.Fatalf("d0 应标协议错: %+v", byID["d0"])
	}
	if byID["m0"].Err != nil || !byID["m0"].Value.Bool {
		t.Fatalf("m0 应继续读到 true: %+v", byID["m0"])
	}
}

func TestReadSpanDecodeErrorSetsFirstErr(t *testing.T) {
	// 组读成功但某点解码失败（Length=1 的 uint32 需 4 字节）→ 样本错并入 firstErr。
	c := scriptConnEcho(xin.FCWordRead, []byte{0x12, 0x34}) // 1 字 = 2 字节
	got, err := c.Read(ctx(), []driver.ReadSpan{{
		ID:     "s1",
		Points: []driver.PointRef{wordRef("sh", "d", 0, 1, model.TypeUint32)},
	}})
	if err == nil || driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("解码失败应上抛协议错: %v", err)
	}
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("应回填解码失败样本: %+v", got)
	}
}

func TestReadGroupBitReadError(t *testing.T) {
	// 位组读在 readBits→exchange 处断链，readGroup 直接返回该错误。
	c := scriptConn(nil)
	if _, err := c.readGroup(ctx(), true, 0x0B, 0, 8); err == nil {
		t.Fatal("位组断链应报错")
	} else if !driver.IsLinkFailure(err) {
		t.Fatalf("kind = %v", driver.KindOf(err))
	}
}

func TestExchangeRestReadError(t *testing.T) {
	// 先读到 6 字节头（长度域=2），再读帧体时断链 → 二段读错误分支。
	head := []byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x02}
	c := &conn{link: &scriptedLink{buf: head, readErr: errors.New("eof")}, station: 1,
		devID: "dev1", timeout: time.Second, codes: map[string]byte{"d": 0x0A}}
	if _, err := c.exchange(ctx(), func(txid uint16) ([]byte, error) {
		return xin.BuildReadWords(txid, c.station, 0x0A, 0, 1)
	}, "read"); err == nil {
		t.Fatal("二段读断链应报错")
	}
}

func TestExchangeParseResponseError(t *testing.T) {
	// 整帧读到但协议标识非法（非 0）→ ParseResponse 报错分支。
	raw := []byte{0x00, 0x00, 0x00, 0x01, 0x00, 0x02, 0x00, 0x00}
	c := &conn{link: &scriptedLink{buf: raw}, station: 1, devID: "dev1",
		timeout: time.Second, codes: map[string]byte{"d": 0x0A}}
	if _, err := c.exchange(ctx(), func(txid uint16) ([]byte, error) {
		return xin.BuildReadWords(txid, c.station, 0x0A, 0, 1)
	}, "read"); err == nil {
		t.Fatal("非法协议标识应报错")
	}
}

func TestCodeForNumericArea(t *testing.T) {
	c := &conn{codes: map[string]byte{"d": 0x0A}}
	if v, err := c.codeFor("0x0B"); err != nil || v != 0x0B {
		t.Fatalf("数字区名 hex 回落 = %#x, %v; want 0x0B", v, err)
	}
	if v, err := c.codeFor("10"); err != nil || v != 10 {
		t.Fatalf("数字区名十进制回落 = %#x, %v; want 10", v, err)
	}
	// 区名不区分大小写：大写 D 应命中映射 d。
	if v, err := c.codeFor("D"); err != nil || v != 0x0A {
		t.Fatalf("大写区名应小写归一 = %#x, %v; want 0x0A", v, err)
	}
}

func TestReadSpanReturnsDecodeErr(t *testing.T) {
	// readSpan 在组读成功但点位解码失败时，除样本标错外还应把该错误作为返回值上抛。
	c := scriptConnEcho(xin.FCWordRead, []byte{0x12, 0x34}) // 1 字 = 2 字节
	samples, err := c.readSpan(ctx(), driver.ReadSpan{
		ID:     "s1",
		Points: []driver.PointRef{wordRef("sh", "d", 0, 1, model.TypeUint32)},
	})
	if err == nil || driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("readSpan 应返回解码错误: %v", err)
	}
	if len(samples) != 1 || samples[0].Err == nil {
		t.Fatalf("样本应标解码失败: %+v", samples)
	}
}
