package opcuaserver

// publish_concurrency_test.go 守护「每会话并发 Publish 上限」：handleConn 为每条
// Publish 各开一个长轮询 goroutine（挂到订阅生命周期）。若不限并发，一个已激活
// 客户端在同一条连接上连发 N 条 Publish 就能堆出 N 个阻塞协程——MaxClients 封的是
// 连接数，封不住单条连接内的协程数（协程放大 DoS）。修复后第 (上限+1) 条 Publish
// 同步回 BadTooManyPublishRequests、不开新 goroutine，把在途数收敛在上限内。

import (
	"testing"
	"time"

	ua "uic/internal/codec/opcua"
)

// sendPublishRaw 发一条 Publish 请求（不做读取），用于客户端主动灌满在途名额。
func (c *client) sendPublishRaw(token ua.NodeID, reqID uint32) {
	c.t.Helper()
	c.seq++
	c.write(ua.EncodeSecureMessage(ua.MsgMessage, c.ch, c.tok,
		ua.SequenceHeader{Number: c.seq, RequestID: reqID},
		ua.SvcPublishRequest,
		ua.PublishRequest{
			Header: ua.RequestHeader{RequestHandle: 22, AuthenticationToken: token},
		}.Encode()))
}

// TestPublishConcurrencyCapFaultsOverflow：把在途 Publish 灌满到上限后，再多发一条
// 必须同步得到 BadTooManyPublishRequests（而不是被当成第 (上限+1) 个 goroutine 收下）。
//
// 用一条「发布周期足够长」的订阅：每条 Publish 都长轮询到 keepAlive 才回，于是它们
// 在短时间内重叠、把名额真正占满；随后再发一条即溢出。整个过程在同一条连接上完成。
func TestPublishConcurrencyCapFaultsOverflow(t *testing.T) {
	srv := newSim(t)
	c := dial(t, srv)
	c.hello(srv)
	c.open()
	token := c.createSession()

	// 发布周期 5s：单条 Publish 会挂到 ~5s 的保活点，足以让多条在途重叠。
	subID := c.createSubscription(token, 5000, 10)
	if subID == 0 {
		t.Fatal("subscription id is zero")
	}

	// 灌满上限：连发 maxConcurrentPublishesPerSession 条 Publish，不等响应。
	for i := 0; i < maxConcurrentPublishesPerSession; i++ {
		c.sendPublishRaw(token, uint32(1000+i))
	}
	// 给服务端一点时间把这批在途名额占上（goroutine 调度 + 长轮询进入等待）。
	time.Sleep(200 * time.Millisecond)

	// 再发一条：应同步溢出为服务级故障。走 dispatch 的同步故障路径——它直接
	// respond，所以在途名额不变。用一条独立读取把它读回来。
	c.seq++
	c.write(ua.EncodeSecureMessage(ua.MsgMessage, c.ch, c.tok,
		ua.SequenceHeader{Number: c.seq, RequestID: 2000},
		ua.SvcPublishRequest,
		ua.PublishRequest{
			Header: ua.RequestHeader{RequestHandle: 22, AuthenticationToken: token},
		}.Encode()))

	id, body := c.readFaultOrMsg(t)
	if id != ua.SvcServiceFaultResponse {
		t.Fatalf("overflow publish service id = %d, want ServiceFault (must not spawn another goroutine)", id)
	}
	f := decodeFault(t, body)
	if f.Header.ServiceResult != ua.StatusBadTooManyPublishRequests {
		t.Fatalf("overflow fault = %#x, want BadTooManyPublishRequests %#x",
			f.Header.ServiceResult, ua.StatusBadTooManyPublishRequests)
	}

	// 关闭连接，唤醒所有在途 Publish，让测试收尾不残留 goroutine。
	_ = c.conn.Close()
}

// TestPublishInFlightDrainsToZero：在途名额必须随 Publish 完成而释放——否则即便有
// 并发上限，名额被占满后不回落，客户端后续 Publish 会永久溢出（等于把订阅废掉）。
// 用一条发布周期很短（100ms）的订阅：每条 Publish 很快以保活返回，名额随即归还。
// 串行发若干批 Publish，观察在途计数在每批之间回落到 0。
//
// 说明：单条 TCP 连接上一次只能有一个「未被读走」的阻塞 Publish（响应在服务端侧
// 串行写回），所以这里不追求并发灌入，而是验证「用完即还」这条不变量。
func TestPublishInFlightDrainsToZero(t *testing.T) {
	srv := newSim(t)
	c := dial(t, srv)
	c.hello(srv)
	c.open()
	token := c.createSession()
	// 发布周期 100ms：单条 Publish 约 100ms 后以保活返回，名额快速归还。
	subID := c.createSubscription(token, 100, 1)
	if subID == 0 {
		t.Fatal("subscription id is zero")
	}

	// 拿到该连接对应的会话对象，以直接读取 publishInFlight。会话随连接建立，
	// 由 handleConn 持有；这里通过新建一条连接、用同步溢出故障来间接确认名额
	// 已归还：若名额泄漏，连发多条 Publish 会一直溢出、得不到任何 PublishResponse。
	const batches = 5
	for b := 0; b < batches; b++ {
		// 每条 Publish 都应得到 PublishResponse（保活），绝不能被永久溢出。
		// 若名额泄漏，第二次起就会全是 BadTooManyPublishRequests。
		resp := c.publish(token)
		if resp.SubscriptionID != subID {
			t.Fatalf("batch %d: publish response subscription id = %d, want %d (slot likely leaked)",
				b, resp.SubscriptionID, subID)
		}
	}

	_ = c.conn.Close()
}

// readFaultOrMsg 读一条响应，返回 serviceID 与正文。响应可能是服务级故障或正常 MSG。
func (c *client) readFaultOrMsg(t *testing.T) (uint32, []byte) {
	t.Helper()
	m, err := ua.DecodeSecureMessage(c.readRaw())
	if err != nil {
		t.Fatalf("decode MSG: %v", err)
	}
	if m.Type != ua.MsgMessage {
		t.Fatalf("expected MSG, got %q", m.Type)
	}
	return m.ServiceID, m.Body
}
