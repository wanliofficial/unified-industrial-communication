package coap

// 本文件补齐 server.go 的覆盖率缺口。既有 server_test.go 覆盖了 GET/PUT/POST、
// CON/NON、去重、Block2、发现、分离响应、RST 这些「请求—响应」主路径；缺的是
// 另一半职责：
//
//  1. **Observe（RFC 7641）**：注册/重注册/注销观察者，SetValue 主动推送递增序号
//     的通知（NON 与 CON 两种），CON 通知的 ACK 计数——这一整块此前是 0%；
//  2. 建站期 resolve/listen 失败、`Value` 的 onGet 分支、noBlock2 降级、坏 Block2、
//     块大小钳制、MID 回绕、去重缓存逐出这些驱动永远不会主动触发的边界。
//
// 测试纪律：能走真实 UDP 的走真实 UDP（复用既有 startServer/dial/send/readMsg）；
// 纯内存的缓存/计数器边界直接白盒构造。服务端 serve 循环是单线程顺序处理，
// 「先读掉上一条响应、再触发下一步」即可保证时序，不需要 sleep 赌时序。

import (
	"bytes"
	"strings"
	"testing"
	"time"

	coapcodec "uic/internal/codec/coap"
)

// observeGet 构造一个带 Observe 选项的 CON GET。
func observeGet(mid uint16, path string, token []byte, observe uint32) coapcodec.Message {
	m := getRequest(mid, path)
	m.Token = append([]byte(nil), token...)
	m.SetUintOption(coapcodec.OptObserve, observe)
	return m
}

// -------------------------------------------------------------------------
// 建站期错误
// -------------------------------------------------------------------------

func TestNewServerWithOptionsErrors(t *testing.T) {
	// resolve 失败：端口不是数字。
	if s, err := NewServerWithOptions("127.0.0.1:notaport", Options{}); err == nil {
		_ = s.Close()
		t.Fatal("non-numeric port must fail resolve")
	}
	// listen 失败：同一地址已被占用。
	s1 := startServer(t)
	if s2, err := NewServerWithOptions(s1.Addr(), Options{}); err == nil {
		_ = s2.Close()
		t.Fatal("occupied address must fail listen")
	}
}

// -------------------------------------------------------------------------
// Value 的 onGet 分支
// -------------------------------------------------------------------------

func TestValueOnGet(t *testing.T) {
	s := startServer(t)
	got, ok := s.Value("/.well-known/core")
	if !ok {
		t.Fatal("Value(/.well-known/core) returned false")
	}
	if !strings.Contains(got, "/sensors/temp") {
		t.Fatalf("onGet link-format missing /sensors/temp: %q", got)
	}
	if strings.Contains(got, "/.well-known/core") {
		t.Fatal("link-format must exclude the discovery entry itself")
	}
}

// -------------------------------------------------------------------------
// Observe：注册 + NON 通知
// -------------------------------------------------------------------------

func TestObserveRegisterNotify(t *testing.T) {
	s := startServer(t)
	c := dial(t, s)
	token := []byte{0x10, 0x20}

	send(t, c, observeGet(0x1001, "/sensors/temp", token, coapcodec.ObserveRegister))
	resp := readMsg(t, c)
	if resp.Code != coapcodec.CodeContent || string(resp.Payload) != "21.5" {
		t.Fatalf("register response = %v/%q", resp.Code, resp.Payload)
	}
	seq0, ok := resp.Observe()
	if !ok {
		t.Fatal("register response must carry an Observe sequence")
	}
	if seq0 == 0 {
		t.Fatal("first register sequence must be positive")
	}
	if s.Observers("/sensors/temp") != 1 {
		t.Fatalf("observers = %d, want 1", s.Observers("/sensors/temp"))
	}

	// SetValue 推送一条 NON 通知。
	if !s.SetValue("/sensors/temp", "22.0") {
		t.Fatal("SetValue returned false")
	}
	n := readMsg(t, c)
	if n.Type != coapcodec.TypeNonConfirmable {
		t.Fatalf("notify type = %v, want NON", n.Type)
	}
	if n.Code != coapcodec.CodeContent || string(n.Payload) != "22.0" {
		t.Fatalf("notify = %v/%q", n.Code, n.Payload)
	}
	if !bytes.Equal(n.Token, token) {
		t.Fatalf("notify token = %x, want %x", n.Token, token)
	}
	seq1, ok := n.Observe()
	if !ok || seq1 <= seq0 {
		t.Fatalf("notify seq = %d (ok=%v), must exceed register seq %d", seq1, ok, seq0)
	}
	if v, ok := n.UintOption(coapcodec.OptContentFormat); !ok || uint16(v) != coapcodec.FormatTextPlain {
		t.Fatalf("notify content-format = %d ok=%v", v, ok)
	}
	if _, ok := n.UintOption(coapcodec.OptMaxAge); !ok {
		t.Fatal("notify must carry Max-Age")
	}
	if s.Notifications() != 1 {
		t.Fatalf("notifications = %d, want 1", s.Notifications())
	}

	// 再改一次，序号继续递增。
	s.SetValue("/sensors/temp", "23.0")
	n2 := readMsg(t, c)
	seq2, _ := n2.Observe()
	if seq2 <= seq1 {
		t.Fatalf("second notify seq = %d, must exceed %d", seq2, seq1)
	}
	if s.Notifications() != 2 {
		t.Fatalf("notifications = %d, want 2", s.Notifications())
	}
}

// 同 peer+token 重复注册不新增观察者，只刷新既有序号。
func TestObserveReRegisterSameToken(t *testing.T) {
	s := startServer(t)
	c := dial(t, s)
	token := []byte{0x30}
	for i := 0; i < 2; i++ {
		send(t, c, observeGet(uint16(0x1101+i), "/sensors/temp", token, coapcodec.ObserveRegister))
		resp := readMsg(t, c)
		if _, ok := resp.Observe(); !ok {
			t.Fatal("re-register response must carry Observe")
		}
	}
	if got := s.Observers("/sensors/temp"); got != 1 {
		t.Fatalf("re-register same token added observers: %d, want 1", got)
	}
}

// 注销后不再收到通知。
func TestObserveCancel(t *testing.T) {
	s := startServer(t)
	c := dial(t, s)
	token := []byte{0x40}

	send(t, c, observeGet(0x1201, "/sensors/temp", token, coapcodec.ObserveRegister))
	readMsg(t, c)
	if s.Observers("/sensors/temp") != 1 {
		t.Fatal("observer not registered")
	}

	send(t, c, observeGet(0x1202, "/sensors/temp", token, coapcodec.ObserveCancel))
	readMsg(t, c)
	if got := s.Observers("/sensors/temp"); got != 0 {
		t.Fatalf("observers after cancel = %d, want 0", got)
	}

	before := s.Notifications()
	s.SetValue("/sensors/temp", "30.0")
	if s.Notifications() != before {
		t.Fatal("cancelled observer must not be notified")
	}
}

// 两个不同 token 的观察者：注销其一保留另一个（out 非空分支），再注销清空。
// 两个 token 长度不同，顺带覆盖 bytesEqual 的长度不等分支。
func TestObserveTwoObserversPartialCancel(t *testing.T) {
	s := startServer(t)
	c := dial(t, s)
	tokA, tokB := []byte{0x51}, []byte{0x52, 0x53}

	send(t, c, observeGet(0x1301, "/sensors/temp", tokA, coapcodec.ObserveRegister))
	readMsg(t, c)
	send(t, c, observeGet(0x1302, "/sensors/temp", tokB, coapcodec.ObserveRegister))
	readMsg(t, c)
	if got := s.Observers("/sensors/temp"); got != 2 {
		t.Fatalf("observers = %d, want 2", got)
	}

	// 注销 A，只剩 B。
	send(t, c, observeGet(0x1303, "/sensors/temp", tokA, coapcodec.ObserveCancel))
	readMsg(t, c)
	if got := s.Observers("/sensors/temp"); got != 1 {
		t.Fatalf("observers after partial cancel = %d, want 1", got)
	}

	// SetValue 只推给 B。
	s.SetValue("/sensors/temp", "31.0")
	n := readMsg(t, c)
	if !bytes.Equal(n.Token, tokB) {
		t.Fatalf("notify went to token %x, want %x", n.Token, tokB)
	}
	if s.Notifications() != 1 {
		t.Fatalf("notifications = %d, want 1", s.Notifications())
	}

	// 注销 B，清空（delete 分支）。
	send(t, c, observeGet(0x1304, "/sensors/temp", tokB, coapcodec.ObserveCancel))
	readMsg(t, c)
	if got := s.Observers("/sensors/temp"); got != 0 {
		t.Fatalf("observers after full cancel = %d, want 0", got)
	}
}

// 错误响应（非 2.05）不得注册观察者。
func TestObserveRegisterSkippedOnError(t *testing.T) {
	s := startServer(t)
	c := dial(t, s)
	req := observeGet(0x1401, "/large", []byte{0x55}, coapcodec.ObserveRegister)
	enc, _ := coapcodec.EncodeBlock(coapcodec.Block{Num: 100000, Size: 128})
	req.SetOption(coapcodec.OptBlock2, enc)
	send(t, c, req)
	if r := readMsg(t, c); r.Code != coapcodec.CodeBadOption {
		t.Fatalf("out-of-range block code = %v, want 4.02", r.Code)
	}
	if got := s.Observers("/large"); got != 0 {
		t.Fatalf("observer registered on error response: %d", got)
	}
}

// 两个等长但不同字节的 token：registerObserver 逐个比较时走 bytesEqual 的
// 「逐字节不等」分支（而不是长度不等分支），两者必须被当成不同观察者。
func TestObserveDistinctSameLengthTokens(t *testing.T) {
	s := startServer(t)
	c := dial(t, s)
	send(t, c, observeGet(0x1C01, "/sensors/temp", []byte{0x51}, coapcodec.ObserveRegister))
	readMsg(t, c)
	send(t, c, observeGet(0x1C02, "/sensors/temp", []byte{0x52}, coapcodec.ObserveRegister))
	readMsg(t, c)
	if got := s.Observers("/sensors/temp"); got != 2 {
		t.Fatalf("observers = %d, want 2 (same-length distinct tokens)", got)
	}
}

// -------------------------------------------------------------------------
// Observe：CON 通知 + ACK 计数
// -------------------------------------------------------------------------

func TestNotifyConfirmableAck(t *testing.T) {
	s := startServer(t)
	c := dial(t, s)
	s.SetNotifyConfirmable(true)
	token := []byte{0x60}

	send(t, c, observeGet(0x1501, "/sensors/temp", token, coapcodec.ObserveRegister))
	readMsg(t, c)

	s.SetValue("/sensors/temp", "40.0")
	n := readMsg(t, c)
	if n.Type != coapcodec.TypeConfirmable {
		t.Fatalf("notify type = %v, want CON", n.Type)
	}

	// 客户端回空 ACK，服务端据此累加 NotifyAcks。
	send(t, c, coapcodec.Message{Type: coapcodec.TypeAck, Code: coapcodec.CodeEmpty, MID: n.MID})
	deadline := time.Now().Add(2 * time.Second)
	for s.NotifyAcks() != 1 {
		if time.Now().After(deadline) {
			t.Fatal("CON notification was never counted as acked")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// pushNotify 的 MID 回绕：0xFFFF 之后回到 1。
func TestPushNotifyMIDWrap(t *testing.T) {
	s := startServer(t)
	c := dial(t, s)
	send(t, c, observeGet(0x1601, "/sensors/temp", []byte{0x70}, coapcodec.ObserveRegister))
	readMsg(t, c)

	s.mu.Lock()
	s.nextMID = 0xFFFF
	s.mu.Unlock()
	s.SetValue("/sensors/temp", "50.0")
	n := readMsg(t, c)
	if n.MID != 0xFFFF {
		t.Fatalf("notify MID = %#x, want FFFF", n.MID)
	}
	s.mu.Lock()
	next := s.nextMID
	s.mu.Unlock()
	if next != 1 {
		t.Fatalf("nextMID after wrap = %#x, want 1", next)
	}
}

// takeMID 的回绕分支。
func TestTakeMIDWrap(t *testing.T) {
	s := startServer(t)
	s.mu.Lock()
	s.nextMID = 0xFFFF
	s.mu.Unlock()
	if got := s.takeMID(); got != 1 {
		t.Fatalf("takeMID wrap = %#x, want 1", got)
	}
}

// -------------------------------------------------------------------------
// handle：非请求报文、分离响应去重重发
// -------------------------------------------------------------------------

// 一条响应码报文（非请求、非空 ACK）必须被忽略，不计入 requests。
func TestHandleNonRequestIgnored(t *testing.T) {
	s := startServer(t)
	c := dial(t, s)
	stray := coapcodec.Message{Type: coapcodec.TypeNonConfirmable, Code: coapcodec.CodeContent,
		MID: 0x1701, Payload: []byte("x")}
	send(t, c, stray)
	send(t, c, getRequest(0x1702, "/sensors/temp"))
	r := readMsg(t, c)
	if r.Code != coapcodec.CodeContent || string(r.Payload) != "21.5" {
		t.Fatalf("valid request after stray = %v/%q", r.Code, r.Payload)
	}
	if s.Requests() != 1 {
		t.Fatalf("requests = %d, want 1 (stray response must not count)", s.Requests())
	}
}

// 分离响应的去重：重发同一 MID 必须把空 ACK 与 CON 响应两条都重发。
func TestSeparateDedupResendsBoth(t *testing.T) {
	s := startServer(t)
	c := dial(t, s)
	req := getRequest(0x1801, "/separate")
	send(t, c, req)
	ack := readMsg(t, c)
	resp := readMsg(t, c)
	if ack.Code != coapcodec.CodeEmpty || resp.Type != coapcodec.TypeConfirmable {
		t.Fatalf("first round = %v / %v", ack.Code, resp.Type)
	}

	send(t, c, req) // 逐字节重发
	ack2 := readMsg(t, c)
	resp2 := readMsg(t, c)
	if ack2.Type != coapcodec.TypeAck || ack2.Code != coapcodec.CodeEmpty || ack2.MID != req.MID {
		t.Fatalf("resent empty ack = %v/%v mid %#x", ack2.Type, ack2.Code, ack2.MID)
	}
	if resp2.MID != resp.MID || string(resp2.Payload) != "7.5" {
		t.Fatalf("resent separate response mid %#x payload %q", resp2.MID, resp2.Payload)
	}
}

// -------------------------------------------------------------------------
// buildContent：noBlock2 降级、坏 Block2、块大小钳制
// -------------------------------------------------------------------------

func TestBuildContentNoBlock2(t *testing.T) {
	s, err := NewServerWithOptions("127.0.0.1:0", Options{DisableBlock2: true})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	c := dial(t, s)

	// 带 Block2 → 4.02。
	req := getRequest(0x1901, "/large")
	enc, _ := coapcodec.EncodeBlock(coapcodec.Block{Num: 0, Size: 128})
	req.SetOption(coapcodec.OptBlock2, enc)
	send(t, c, req)
	if r := readMsg(t, c); r.Code != coapcodec.CodeBadOption {
		t.Fatalf("noBlock2 with Block2 = %v, want 4.02", r.Code)
	}

	// 不带 Block2 → 整包返回，且不带 Block2 选项。
	send(t, c, getRequest(0x1902, "/large"))
	r := readMsg(t, c)
	if r.Code != coapcodec.CodeContent || len(r.Payload) != 3000 {
		t.Fatalf("noBlock2 full = %v len %d", r.Code, len(r.Payload))
	}
	if _, ok := r.Get(coapcodec.OptBlock2); ok {
		t.Fatal("noBlock2 server must not emit a Block2 option")
	}
}

func TestBuildContentBadBlock2(t *testing.T) {
	s := startServer(t)
	c := dial(t, s)

	// SZX=7 超出 6。
	req := getRequest(0x1A01, "/large")
	req.SetOption(coapcodec.OptBlock2, coapcodec.EncodeUint(7))
	send(t, c, req)
	if r := readMsg(t, c); r.Code != coapcodec.CodeBadOption {
		t.Fatalf("bad SZX = %v, want 4.02", r.Code)
	}

	// 选项长度超过 3 字节。
	req2 := getRequest(0x1A02, "/large")
	req2.SetOption(coapcodec.OptBlock2, []byte{1, 2, 3, 4})
	send(t, c, req2)
	if r := readMsg(t, c); r.Code != coapcodec.CodeBadOption {
		t.Fatalf("overlong Block2 = %v, want 4.02", r.Code)
	}
}

func TestBuildContentSizeClamp(t *testing.T) {
	s := startServer(t) // 默认块 128
	c := dial(t, s)
	req := getRequest(0x1B01, "/large")
	enc, _ := coapcodec.EncodeBlock(coapcodec.Block{Num: 0, Size: 16})
	req.SetOption(coapcodec.OptBlock2, enc)
	send(t, c, req)
	r := readMsg(t, c)
	bv, ok := r.Get(coapcodec.OptBlock2)
	if !ok {
		t.Fatal("clamped block response missing Block2")
	}
	blk, err := coapcodec.DecodeBlock(bv)
	if err != nil {
		t.Fatalf("decode block: %v", err)
	}
	if blk.Size != 16 || len(r.Payload) != 16 || !blk.More {
		t.Fatalf("clamped block = %+v payload %d, want size 16 more", blk, len(r.Payload))
	}
}

// 越界块号必须回 4.02。用一个「刚好越过末尾」的偏移（而不是远超末尾），
// 才能盯住越界判断本身：/large 3000 字节、块 128，num=24 → offset 3072 已越界。
func TestBlock2NearOutOfRange(t *testing.T) {
	s := startServer(t)
	c := dial(t, s)
	req := getRequest(0x1F01, "/large")
	enc, _ := coapcodec.EncodeBlock(coapcodec.Block{Num: 24, Size: 128})
	req.SetOption(coapcodec.OptBlock2, enc)
	send(t, c, req)
	if r := readMsg(t, c); r.Code != coapcodec.CodeBadOption {
		t.Fatalf("near out-of-range block = %v, want 4.02", r.Code)
	}
}

// -------------------------------------------------------------------------
// 去重缓存逐出
// -------------------------------------------------------------------------

func TestCacheResponseEviction(t *testing.T) {
	s := startServer(t)
	for i := 0; i < 1025; i++ {
		s.cacheResponse(dedupKey{peer: "p", mid: uint16(i)}, cachedResponse{response: []byte("x")})
	}
	s.mu.Lock()
	n := len(s.dedup)
	_, oldest := s.dedup[dedupKey{peer: "p", mid: 0}]
	s.mu.Unlock()
	if n > 1024 {
		t.Fatalf("dedup cache = %d, want <= 1024", n)
	}
	if oldest {
		t.Fatal("oldest dedup entry must be evicted")
	}
}

// -------------------------------------------------------------------------
// 其余边界：Close 真的关闭、小载荷不带 Block2、PUT 更新 Content-Format
// -------------------------------------------------------------------------

// Close 必须真的关掉底层 socket：第二次 Close 应报「已关闭」。
func TestCloseActuallyCloses(t *testing.T) {
	s, err := NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := s.Close(); err == nil {
		t.Fatal("second Close must report the socket is already closed")
	}
}

// 小载荷且客户端未点名分块时，响应不得携带 Block2 选项。
func TestSmallGetHasNoBlock2(t *testing.T) {
	s := startServer(t)
	c := dial(t, s)
	send(t, c, getRequest(0x1D01, "/sensors/temp"))
	r := readMsg(t, c)
	if r.Code != coapcodec.CodeContent {
		t.Fatalf("code = %v", r.Code)
	}
	if _, ok := r.Get(coapcodec.OptBlock2); ok {
		t.Fatal("small unrequested GET must not carry a Block2 option")
	}
}

// PUT 携带 Content-Format 时必须更新资源的格式，并反映到后续 GET。
func TestPutUpdatesFormat(t *testing.T) {
	s := startServer(t)
	c := dial(t, s)
	put := coapcodec.Message{Type: coapcodec.TypeConfirmable, Code: coapcodec.CodePUT,
		MID: 0x1E01, Token: []byte{1}}
	put.SetPath("/actuator/setpoint")
	put.SetUintOption(coapcodec.OptContentFormat, uint32(coapcodec.FormatJSON))
	put.Payload = []byte(`{"v":1}`)
	send(t, c, put)
	if r := readMsg(t, c); r.Code != coapcodec.CodeChanged {
		t.Fatalf("put code = %v", r.Code)
	}
	send(t, c, getRequest(0x1E02, "/actuator/setpoint"))
	r := readMsg(t, c)
	if v, ok := r.UintOption(coapcodec.OptContentFormat); !ok || uint16(v) != coapcodec.FormatJSON {
		t.Fatalf("content-format after PUT = %d ok=%v, want 50", v, ok)
	}
}
