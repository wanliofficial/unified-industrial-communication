package mqtt

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"testing"
	"time"

	mqttc "uic/internal/mqtt"
	"uic/internal/tlscert"
)

// 本文件补齐 broker_test.go 没覆盖到的路径：运行期开关、retained 增改删与补发、
// 遗嘱（正常/异常断开）、raw 报文的解析错误、TLS、坏 CONNECT 计数以及各 getter。
//
// 主路径尽量走真实客户端（mqttc）：Broker 的价值在于与真实客户端配合。但错误
// 分支（坏 SUBSCRIBE/PUBLISH、QoS2 保留消息、坏 CONNECT）真实客户端根本发不出来，
// 只能用 raw TCP 直接组帧。组帧/解析仍复用 mqttc 的编解码器，避免「编码错被解码
// 错抵消」——只有故意构造畸形报文时才手写字节。

func newTestBroker(t *testing.T, opt Options) *Broker {
	t.Helper()
	b, err := New("127.0.0.1:0", opt)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// frame 组一条 MQTT 报文：固定头 + 变长剩余长度 + 报文体的原始拼接。
func frame(first byte, body []byte) []byte {
	out := []byte{first}
	out = append(out, encodeRemainingLen(len(body))...)
	return append(out, body...)
}

// rawConn 直接说 MQTT，用来构造真实客户端发不出的畸形报文。
type rawConn struct {
	t    *testing.T
	conn net.Conn
}

func dialRaw(t *testing.T, addr string) *rawConn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return &rawConn{t: t, conn: c}
}

func (r *rawConn) write(b []byte) {
	r.t.Helper()
	_ = r.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if _, err := r.conn.Write(b); err != nil {
		r.t.Fatalf("raw write: %v", err)
	}
}

func (r *rawConn) read(timeout time.Duration) (mqttc.Packet, error) {
	_ = r.conn.SetReadDeadline(time.Now().Add(timeout))
	return mqttc.ReadPacket(r.conn, 1<<20)
}

func (r *rawConn) readOK(timeout time.Duration) mqttc.Packet {
	r.t.Helper()
	p, err := r.read(timeout)
	if err != nil {
		r.t.Fatalf("raw read: %v", err)
	}
	return p
}

// connectRaw 发 CONNECT 并读回报文（通常是 CONNACK）。
func (r *rawConn) connectRaw(o mqttc.ConnectOptions) mqttc.Packet {
	r.t.Helper()
	if o.ClientID == "" {
		o.ClientID = "raw"
	}
	b, err := mqttc.ConnectPacket(o)
	if err != nil {
		r.t.Fatalf("build connect: %v", err)
	}
	r.write(b)
	return r.readOK(2 * time.Second)
}

// connectAccepted 连接并断言 CONNACK 接受。
func (r *rawConn) connectAccepted() {
	r.t.Helper()
	p := r.connectRaw(mqttc.ConnectOptions{ClientID: "raw", CleanSession: true})
	if p.Type != mqttc.TypeConnack {
		r.t.Fatalf("expected CONNACK, got type %d", p.Type)
	}
	_, code, err := mqttc.ParseConnack(p.Body)
	if err != nil || code != mqttc.ConnAccepted {
		r.t.Fatalf("connack code = %d err = %v", code, err)
	}
}

func (r *rawConn) expectClosed() {
	r.t.Helper()
	_, err := r.read(2 * time.Second)
	if err == nil {
		r.t.Fatal("expected the broker to close the connection, got a packet")
	}
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		r.t.Fatal("connection stayed open (read timed out instead of closing)")
	}
}

func (r *rawConn) subscribeRaw(filters []mqttc.TopicFilter, pid uint16) mqttc.Packet {
	r.t.Helper()
	b, err := mqttc.SubscribePacket(filters, pid)
	if err != nil {
		r.t.Fatalf("build subscribe: %v", err)
	}
	r.write(b)
	return r.readOK(2 * time.Second)
}

// -------------------------------------------------------------------------
// New / 运行期开关
// -------------------------------------------------------------------------

func TestNewListenErrorAndAddr(t *testing.T) {
	// 端口已被占用：监听错误必须在构造期暴露，而不是在后台协程里静默退出。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	if _, err := New(ln.Addr().String(), Options{}); err == nil {
		t.Fatal("New accepted an already-bound address")
	}

	b := newTestBroker(t, Options{})
	if b.Addr() == "" {
		t.Fatal("Addr is empty")
	}
	if b.URL() != "tcp://"+b.Addr() {
		t.Fatalf("URL = %q, Addr = %q", b.URL(), b.Addr())
	}
}

func TestSetConnackCodeAndDropOnConnect(t *testing.T) {
	b := newTestBroker(t, Options{})

	// 运行期把 CONNECT 返回码改成拒绝：新连接收 CONNACK 拒绝码，随后被关闭。
	b.SetConnackCode(mqttc.ConnRefusedUnavailable)
	r := dialRaw(t, b.Addr())
	p := r.connectRaw(mqttc.ConnectOptions{ClientID: "refuse", CleanSession: true})
	if p.Type != mqttc.TypeConnack {
		t.Fatalf("expected CONNACK, got type %d", p.Type)
	}
	_, code, err := mqttc.ParseConnack(p.Body)
	if err != nil || code != mqttc.ConnRefusedUnavailable {
		t.Fatalf("connack code = %d err = %v", code, err)
	}
	r.expectClosed()
	if b.Connects() != 1 {
		t.Fatalf("connects = %d, want 1", b.Connects())
	}

	// 恢复接受后能正常登录。
	b.SetConnackCode(mqttc.ConnAccepted)
	r2 := dialRaw(t, b.Addr())
	r2.connectAccepted()

	// DropOnConnect：接受连接后立刻关闭，连 CONNACK 都不发。
	b.SetDropOnConnect(true)
	r3 := dialRaw(t, b.Addr())
	r3.connectRawExpectDrop()
	b.SetDropOnConnect(false)
}

// connectRawExpectDrop 发 CONNECT 后不发 CONNACK、直接断开。
func (r *rawConn) connectRawExpectDrop() {
	r.t.Helper()
	b, err := mqttc.ConnectPacket(mqttc.ConnectOptions{ClientID: "drop", CleanSession: true})
	if err != nil {
		r.t.Fatalf("build connect: %v", err)
	}
	r.write(b)
	r.expectClosed()
}

func TestSetAckPublishToggle(t *testing.T) {
	b := newTestBroker(t, Options{})
	r := dialRaw(t, b.Addr())
	r.connectAccepted()

	// 关掉 PUBACK：QoS1 发布不会有任何回应，只能读到超时。
	b.SetAckPublish(false)
	msg := mqttc.Message{Topic: "set", Payload: []byte("1"), QoS: 1}
	pub, err := mqttc.PublishPacket(msg, 5)
	if err != nil {
		t.Fatalf("build publish: %v", err)
	}
	r.write(pub)
	if _, err := r.read(300 * time.Millisecond); err == nil {
		t.Fatal("broker sent a PUBACK while ACKs were disabled")
	}

	// 打开后必须立刻回 PUBACK，且 packet id 要对上。
	b.SetAckPublish(true)
	pub, err = mqttc.PublishPacket(msg, 6)
	if err != nil {
		t.Fatalf("build publish: %v", err)
	}
	r.write(pub)
	ack := r.readOK(2 * time.Second)
	if ack.Type != mqttc.TypePuback {
		t.Fatalf("expected PUBACK, got type %d", ack.Type)
	}
	if pid, err := mqttc.ParsePuback(ack.Body); err != nil || pid != 6 {
		t.Fatalf("puback pid = %d err = %v", pid, err)
	}
}

func TestSetRejectSubscribeToggle(t *testing.T) {
	b := newTestBroker(t, Options{})
	r := dialRaw(t, b.Addr())
	r.connectAccepted()

	b.SetRejectSubscribe(true)
	sub := r.subscribeRaw([]mqttc.TopicFilter{{Filter: "a/#", QoS: 1}}, 1)
	if sub.Type != mqttc.TypeSuback {
		t.Fatalf("expected SUBACK, got type %d", sub.Type)
	}
	if _, granted, err := mqttc.ParseSuback(sub.Body); err != nil || len(granted) != 1 || granted[0] != mqttc.SubackFailure {
		t.Fatalf("granted = % x err = %v", granted, err)
	}

	b.SetRejectSubscribe(false)
	sub = r.subscribeRaw([]mqttc.TopicFilter{{Filter: "b/#", QoS: 1}}, 2)
	if _, granted, err := mqttc.ParseSuback(sub.Body); err != nil || len(granted) != 1 || granted[0] != 1 {
		t.Fatalf("granted = % x err = %v", granted, err)
	}
}

// -------------------------------------------------------------------------
// retained：直接经 Broker.Publish 增改删
// -------------------------------------------------------------------------

func TestRetainedViaPublish(t *testing.T) {
	b := newTestBroker(t, Options{})

	// 无订阅者时投递数 0，但保留消息要落账。
	if n := b.Publish("dev/1", []byte("on"), 1, true); n != 0 {
		t.Fatalf("delivered = %d, want 0", n)
	}
	got := b.Retained()
	if len(got) != 1 || got[0].Topic != "dev/1" || string(got[0].Payload) != "on" || !got[0].Retain {
		t.Fatalf("retained = %+v", got)
	}
	if topics := b.RetainedTopics(); len(topics) != 1 || topics[0] != "dev/1" {
		t.Fatalf("retained topics = %v", topics)
	}

	// 同主题覆盖：一个主题只保留一条，值换成新的。
	b.Publish("dev/1", []byte("off"), 1, true)
	got = b.Retained()
	if len(got) != 1 || string(got[0].Payload) != "off" {
		t.Fatalf("after overwrite retained = %+v", got)
	}

	// 第二个主题，主题列表按字典序排序。
	b.Publish("dev/0", []byte("x"), 0, true)
	if topics := b.RetainedTopics(); len(topics) != 2 || topics[0] != "dev/0" || topics[1] != "dev/1" {
		t.Fatalf("retained topics = %v", topics)
	}

	// 空载荷 + retain = 删除。
	b.Publish("dev/1", nil, 1, true)
	got = b.Retained()
	if len(got) != 1 || got[0].Topic != "dev/0" {
		t.Fatalf("after delete retained = %+v", got)
	}
	// 删一个不存在的主题是 no-op，不能误删别的。
	b.Publish("ghost", nil, 1, true)
	if topics := b.RetainedTopics(); len(topics) != 1 || topics[0] != "dev/0" {
		t.Fatalf("retained topics after ghost drop = %v", topics)
	}

	// 再删掉最后一个，清空。
	b.Publish("dev/0", nil, 0, true)
	if got := b.Retained(); len(got) != 0 {
		t.Fatalf("retained not empty: %+v", got)
	}
	if topics := b.RetainedTopics(); len(topics) != 0 {
		t.Fatalf("retained topics not empty: %v", topics)
	}
}

// 客户端 retain=true 发布后，新订阅方要在 SUBACK 之后收到补发，且带 retain 位。
func TestRetainedReplayToNewSubscriber(t *testing.T) {
	b := newTestBroker(t, Options{})

	c := dialClient(t, b, mqttc.Options{ClientID: "pub"})
	if err := c.Publish(context.Background(), mqttc.Message{
		Topic: "plant/line1/state", Payload: []byte("RUN"), QoS: 1, Retain: true,
	}); err != nil {
		t.Fatalf("publish retained: %v", err)
	}
	if got := b.Retained(); len(got) != 1 || string(got[0].Payload) != "RUN" {
		t.Fatalf("retained after client publish = %+v", got)
	}

	got := make(chan mqttc.Publish, 4)
	dialClient(t, b, mqttc.Options{
		ClientID:      "sub",
		Subscriptions: []mqttc.TopicFilter{{Filter: "plant/#", QoS: 1}},
		OnMessage:     func(p mqttc.Publish) { got <- p },
	})
	select {
	case p := <-got:
		if p.Topic != "plant/line1/state" || string(p.Payload) != "RUN" || !p.Retain || p.QoS != 1 {
			t.Fatalf("replayed = %+v", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("retained message was not replayed to the new subscriber")
	}

	// 客户端发空载荷保留消息 = 删除；Broker 的 retained 表必须真的清空。
	if err := c.Publish(context.Background(), mqttc.Message{
		Topic: "plant/line1/state", Payload: nil, QoS: 1, Retain: true,
	}); err != nil {
		t.Fatalf("publish delete: %v", err)
	}
	if got := b.Retained(); len(got) != 0 {
		t.Fatalf("retained after client delete = %+v", got)
	}
}

// QoS2 的保留消息补发时构造不出 PUBLISH（本 Broker 不支持 QoS2）：要跳过它，
// 继续补发后面的保留消息，而不是让整个订阅失败或拖垮连接。
func TestRetainedQoS2ReplaySkipped(t *testing.T) {
	b := newTestBroker(t, Options{})

	// 用 raw 发一条 QoS2 retained（真实客户端拒绝构造 QoS2）。
	pub := dialRaw(t, b.Addr())
	pub.connectAccepted()
	badTopic := "a/bad"
	body := []byte{byte(len(badTopic) >> 8), byte(len(badTopic))}
	body = append(body, badTopic...)
	body = append(body, 0, 9) // packet id
	body = append(body, []byte("bad")...)
	pub.write(frame(mqttc.TypePublish<<4|(2<<1)|0x01, body))
	if ack := pub.readOK(2 * time.Second); ack.Type != mqttc.TypePuback {
		t.Fatalf("expected PUBACK for QoS2 publish, got type %d", ack.Type)
	}

	// 再发一条正常的 QoS0 retained。
	goodTopic := "a/good"
	body = []byte{byte(len(goodTopic) >> 8), byte(len(goodTopic))}
	body = append(body, goodTopic...)
	body = append(body, []byte("ok")...)
	pub.write(frame(mqttc.TypePublish<<4|0x01, body))

	sub := dialRaw(t, b.Addr())
	sub.connectAccepted()
	sack := sub.subscribeRaw([]mqttc.TopicFilter{{Filter: "a/#", QoS: 1}}, 3)
	if _, granted, err := mqttc.ParseSuback(sack.Body); err != nil || len(granted) != 1 || granted[0] != 1 {
		t.Fatalf("suback granted = % x err = %v", granted, err)
	}
	// SUBACK 之后应只补发 QoS0 的那条；QoS2 的被跳过。
	p := sub.readOK(2 * time.Second)
	got, err := mqttc.ParsePublish(p)
	if err != nil {
		t.Fatalf("parse replay: %v", err)
	}
	if got.Topic != goodTopic || string(got.Payload) != "ok" {
		t.Fatalf("replay = %+v, want only %q", got, goodTopic)
	}
	if _, err := sub.read(200 * time.Millisecond); err == nil {
		t.Fatal("QoS2 retained message must be skipped, not replayed")
	}
}

// -------------------------------------------------------------------------
// 遗嘱
// -------------------------------------------------------------------------

func TestWillPublishedOnAbnormalDisconnect(t *testing.T) {
	b := newTestBroker(t, Options{})

	// 先让一个订阅者盯住遗嘱主题，验证 Broker 不只记账，还真的投递。
	got := make(chan mqttc.Publish, 2)
	dialClient(t, b, mqttc.Options{
		ClientID:      "watcher",
		Subscriptions: []mqttc.TopicFilter{{Filter: "dev/status", QoS: 1}},
		OnMessage:     func(p mqttc.Publish) { got <- p },
	})

	w := &mqttc.Will{Topic: "dev/status", Payload: []byte("offline"), QoS: 1, Retain: false}
	r := dialRaw(t, b.Addr())
	r.connectRaw(mqttc.ConnectOptions{ClientID: "dying", CleanSession: true, Will: w})

	// 异常断开：直接关 socket，不发 DISCONNECT。
	_ = r.conn.Close()

	waitFor(t, "will recorded", 2*time.Second, func() bool { return len(b.Wills()) == 1 })
	wills := b.Wills()
	if wills[0].Topic != "dev/status" || string(wills[0].Payload) != "offline" || wills[0].QoS != 1 {
		t.Fatalf("will = %+v", wills[0])
	}
	// 遗嘱也要进 Messages/LastMessage（与普通消息同一份流水）。
	if last, ok := b.LastMessage("dev/status"); !ok || string(last.Payload) != "offline" {
		t.Fatalf("last = %+v ok = %v", last, ok)
	}
	found := false
	for _, m := range b.Messages() {
		if m.Topic == "dev/status" && string(m.Payload) == "offline" {
			found = true
		}
	}
	if !found {
		t.Fatalf("will missing from Messages: %+v", b.Messages())
	}
	select {
	case p := <-got:
		if string(p.Payload) != "offline" {
			t.Fatalf("watcher got %+v", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("will was not delivered to the subscriber")
	}

	// retain 遗嘱要留在 Broker 上，供之后的订阅方取到。
	bw := newTestBroker(t, Options{})
	rw := dialRaw(t, bw.Addr())
	rw.connectRaw(mqttc.ConnectOptions{
		ClientID: "retaining",
		Will:     &mqttc.Will{Topic: "dev/retained", Payload: []byte("gone"), QoS: 0, Retain: true},
	})
	_ = rw.conn.Close()
	waitFor(t, "retained will", 2*time.Second, func() bool { return len(bw.Retained()) == 1 })
	if got := bw.Retained(); got[0].Topic != "dev/retained" || string(got[0].Payload) != "gone" {
		t.Fatalf("retained will = %+v", got[0])
	}
}

func TestWillNotPublishedOnGracefulDisconnect(t *testing.T) {
	b := newTestBroker(t, Options{})
	r := dialRaw(t, b.Addr())
	r.connectRaw(mqttc.ConnectOptions{
		ClientID: "polite",
		Will:     &mqttc.Will{Topic: "dev/status", Payload: []byte("offline"), QoS: 1},
	})

	// 正常断开：先发 DISCONNECT。
	r.write(mqttc.DisconnectPacket())
	r.expectClosed()
	waitFor(t, "disconnect counted", 2*time.Second, func() bool { return b.Disconnects() == 1 })

	// 给 serve 的 defer 一点时间跑完，再确认没有代发遗嘱。
	time.Sleep(100 * time.Millisecond)
	if got := b.Wills(); len(got) != 0 {
		t.Fatalf("graceful disconnect published a will: %+v", got)
	}
}

// -------------------------------------------------------------------------
// CONNECT 解析 / 坏 CONNECT
// -------------------------------------------------------------------------

func TestConnectInfoAndBadConnect(t *testing.T) {
	b := newTestBroker(t, Options{})

	c := dialClient(t, b, mqttc.Options{
		ClientID:  "info",
		Username:  "alice",
		Password:  "s3cret",
		KeepAlive: 30 * time.Second,
		Will: func() *mqttc.Will {
			return &mqttc.Will{Topic: "dev/will", Payload: []byte("x"), QoS: 1}
		},
	})
	_ = c

	infos := b.ConnectInfos()
	if len(infos) != 1 {
		t.Fatalf("connect infos = %d, want 1", len(infos))
	}
	info := infos[0]
	if info.ClientID != "info" || !info.CleanSession || info.KeepAlive != 30 {
		t.Fatalf("info = %+v", info)
	}
	if info.Username != "alice" || !info.HasPassword {
		t.Fatalf("auth info = %+v", info)
	}
	if !info.HasWill || info.Will.Topic != "dev/will" || info.Will.QoS != 1 {
		t.Fatalf("will info = %+v", info)
	}

	// 坏 CONNECT：协议名不是 MQTT。必须计入 badConnects，且不写进 infos。
	body := []byte{0, 4, 'M', 'Q', 'T', 'X', 4, 2, 0, 0}
	r := dialRaw(t, b.Addr())
	r.write(frame(mqttc.TypeConnect<<4, body))
	r.expectClosed()
	waitFor(t, "bad connect counted", 2*time.Second, func() bool { return b.BadConnects() == 1 })
	if len(b.ConnectInfos()) != 1 {
		t.Fatalf("bad connect leaked into infos: %d", len(b.ConnectInfos()))
	}
	if b.Connects() != 2 {
		t.Fatalf("connects = %d, want 2 (good + bad)", b.Connects())
	}
}

// -------------------------------------------------------------------------
// SUBSCRIBE / PUBLISH 报文的错误分支（raw）
// -------------------------------------------------------------------------

func TestMalformedSubscribeClosesConnection(t *testing.T) {
	b := newTestBroker(t, Options{})
	cases := []struct {
		name string
		body []byte
	}{
		{"short", []byte{0}},                          // 体不足 2 字节（无 packet id）
		{"short filter length", []byte{0, 1, 0}},      // filter 长度前缀不全
		{"short filter", []byte{0, 1, 0, 5, 'a'}},     // 声称 5 字节，只给 1 字节
		{"missing qos", []byte{0, 1, 0, 2, 'a', 'b'}}, // 过滤器体齐但缺 QoS 字节
		{"empty", []byte{0, 1}},                       // 只有 packet id，没有过滤器
	}
	for _, tc := range cases {
		r := dialRaw(t, b.Addr())
		r.connectAccepted()
		r.write(frame(mqttc.TypeSubscribe<<4|0x02, tc.body))
		r.expectClosed()
	}
}

func TestMalformedPublishClosesConnection(t *testing.T) {
	b := newTestBroker(t, Options{})
	cases := []struct {
		name  string
		first byte
		body  []byte
	}{
		{"empty topic", mqttc.TypePublish << 4, []byte{0, 0}},
		{"wildcard topic", mqttc.TypePublish << 4, append([]byte{0, 3}, []byte("a/+")...)},
		{"short packet id", mqttc.TypePublish<<4 | (1 << 1), []byte{0, 1, 'a'}}, // QoS1 但没有 packet id
	}
	for _, tc := range cases {
		r := dialRaw(t, b.Addr())
		r.connectAccepted()
		r.write(frame(tc.first, tc.body))
		r.expectClosed()
	}
}

// 首包不是 CONNECT（例如直接 PINGREQ）：serve 必须直接退出，不能当成已登录。
func TestFirstPacketNotConnect(t *testing.T) {
	b := newTestBroker(t, Options{})
	r := dialRaw(t, b.Addr())
	r.write(mqttc.PingreqPacket())
	r.expectClosed()
	if b.Connects() != 0 {
		t.Fatalf("connects = %d, want 0", b.Connects())
	}
}

// 多过滤器订阅、QoS2 降级为 1，逐条授予。
func TestSubscribeFiltersAndQoS2Downgrade(t *testing.T) {
	b := newTestBroker(t, Options{})
	r := dialRaw(t, b.Addr())
	r.connectAccepted()

	sub := r.subscribeRaw([]mqttc.TopicFilter{
		{Filter: "a/#", QoS: 2},
		{Filter: "b/+", QoS: 0},
	}, 11)
	pid, granted, err := mqttc.ParseSuback(sub.Body)
	if err != nil {
		t.Fatalf("parse suback: %v", err)
	}
	if pid != 11 {
		t.Fatalf("suback pid = %d, want 11", pid)
	}
	if len(granted) != 2 || granted[0] != 1 || granted[1] != 0 {
		t.Fatalf("granted = % x, want [01 00]", granted)
	}

	// 订阅表要按到达顺序去重排序。
	if subs := b.Subscriptions(); len(subs) != 2 || subs[0] != "a/#" || subs[1] != "b/+" {
		t.Fatalf("subscriptions = %v", subs)
	}
}

// Subscription 去重：两个客户端订阅重叠过滤器，列表只出现一次且有序。
func TestSubscriptionsDedupSorted(t *testing.T) {
	b := newTestBroker(t, Options{})
	dialClient(t, b, mqttc.Options{
		ClientID:      "s1",
		Subscriptions: []mqttc.TopicFilter{{Filter: "b", QoS: 0}, {Filter: "a", QoS: 1}},
	})
	dialClient(t, b, mqttc.Options{
		ClientID:      "s2",
		Subscriptions: []mqttc.TopicFilter{{Filter: "b", QoS: 1}, {Filter: "c", QoS: 0}},
	})
	subs := b.Subscriptions()
	if len(subs) != 3 || subs[0] != "a" || subs[1] != "b" || subs[2] != "c" {
		t.Fatalf("subscriptions = %v", subs)
	}
}

// TopicMatches 的边界：短过滤器不能匹配更长的主题、+ 只能吃一层、# 匹配剩余。
// 既有 broker_test.go 已覆盖一批，这里补上「fp 比 tp 短」等遗漏的组合。
func TestTopicMatchesExtra(t *testing.T) {
	cases := []struct {
		filter, topic string
		want          bool
	}{
		{"a", "a/b", false},     // 过滤器层级少于主题
		{"a/b/c", "a/b", false}, // 过滤器层级多于主题
		{"+", "a/b", false},     // + 只匹配一层
		{"+/+", "a/b", true},    // 两个 + 各匹配一层
		{"a/#", "a/", true},     // # 匹配剩余（含末尾空层）
		{"#", "", true},         // 根级 # 匹配空主题
		{"a/+", "a/", true},     // + 匹配空层
	}
	for _, c := range cases {
		if got := TopicMatches(c.filter, c.topic); got != c.want {
			t.Errorf("TopicMatches(%q, %q) = %v, want %v", c.filter, c.topic, got, c.want)
		}
	}
}

// -------------------------------------------------------------------------
// 投递：QoS 钳制、连接计数
// -------------------------------------------------------------------------

func TestPublishClampsQoSAndCounts(t *testing.T) {
	b := newTestBroker(t, Options{})

	got0 := make(chan mqttc.Publish, 1)
	got1 := make(chan mqttc.Publish, 1)
	dialClient(t, b, mqttc.Options{
		ClientID:      "q0",
		Subscriptions: []mqttc.TopicFilter{{Filter: "p/#", QoS: 0}},
		OnMessage:     func(p mqttc.Publish) { got0 <- p },
	})
	dialClient(t, b, mqttc.Options{
		ClientID:      "q1",
		Subscriptions: []mqttc.TopicFilter{{Filter: "p/+", QoS: 1}},
		OnMessage:     func(p mqttc.Publish) { got1 <- p },
	})
	// 一个什么都没订阅的旁观者：它不该被计入投递数（grantedQoS == 255）。
	dialClient(t, b, mqttc.Options{ClientID: "bystander"})

	if n := b.Publish("p/x", []byte("v"), 1, false); n != 2 {
		t.Fatalf("delivered = %d, want 2", n)
	}
	select {
	case p := <-got0:
		if p.QoS != 0 {
			t.Fatalf("qos0 subscriber got qos %d, want 0 (clamped)", p.QoS)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("qos0 subscriber did not receive")
	}
	select {
	case p := <-got1:
		if p.QoS != 1 {
			t.Fatalf("qos1 subscriber got qos %d, want 1", p.QoS)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("qos1 subscriber did not receive")
	}
}

// 空主题的发布在 deliverCount 里构造不出 PUBLISH：跳过该订阅者而不是崩溃。
// 真实客户端发不出空主题；这里用一个空过滤器订阅把这条防御分支走到。
func TestDeliverSkipsUnbuildablePacket(t *testing.T) {
	b := newTestBroker(t, Options{})
	r := dialRaw(t, b.Addr())
	r.connectAccepted()
	// 空过滤器（n=0）：parseSubscribe 接受，TopicMatches("","") 为真。
	body := []byte{0, 1, 0, 0, 0} // pid=1, filter 长度 0, qos 0
	r.write(frame(mqttc.TypeSubscribe<<4|0x02, body))
	if sub := r.readOK(2 * time.Second); sub.Type != mqttc.TypeSuback {
		t.Fatalf("expected SUBACK, got type %d", sub.Type)
	}

	if n := b.Publish("", []byte("x"), 0, false); n != 0 {
		t.Fatalf("delivered = %d, want 0 (empty topic is not publishable)", n)
	}
	// 连接不能因为这条坏消息被关掉。
	if _, err := r.read(150 * time.Millisecond); err == nil {
		t.Fatal("unexpected packet after an unbuildable publish")
	}
}

// -------------------------------------------------------------------------
// Broker 侧 OnMessage 回调
// -------------------------------------------------------------------------

// Options.OnMessage 在 Broker 收下客户端 PUBLISH 之后调用：演示用它把设定值
// 回显成设备响应。回调必须拿到与记录一致的消息。
func TestOnMessageCallback(t *testing.T) {
	got := make(chan Message, 1)
	b := newTestBroker(t, Options{OnMessage: func(m Message) { got <- m }})
	c := dialClient(t, b, mqttc.Options{ClientID: "pub"})
	if err := c.Publish(context.Background(), mqttc.Message{
		Topic: "plant/setpoint", Payload: []byte("42"), QoS: 1,
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	select {
	case m := <-got:
		if m.Topic != "plant/setpoint" || string(m.Payload) != "42" || m.QoS != 1 {
			t.Fatalf("onMessage = %+v", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnMessage callback was not called")
	}
}

// -------------------------------------------------------------------------
// TLS
// -------------------------------------------------------------------------

// Broker 记录客户端发布的消息，但只有 Broker.Publish/遗嘱会真正向订阅者分发
// （这是一个仿真从站，不是完整的转发型 Broker）。所以这里用 Broker.Publish 验证
// TLS 链路上的出站投递。
func TestBrokerOverTLS(t *testing.T) {
	cert, err := tlscert.Generate("127.0.0.1", 0)
	if err != nil {
		t.Fatalf("generate cert: %v", err)
	}
	b := newTestBroker(t, Options{TLSConfig: tlscert.ServerConfig(cert)})

	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	clientTLS := func() *tls.Config {
		return &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}
	}

	got := make(chan mqttc.Publish, 1)
	dialClient(t, b, mqttc.Options{
		ClientID:      "tls-sub",
		TLS:           clientTLS(),
		Subscriptions: []mqttc.TopicFilter{{Filter: "secure/#", QoS: 1}},
		OnMessage:     func(p mqttc.Publish) { got <- p },
	})
	// 客户端经 TLS 发布：Broker 能收下并记录。
	pub := dialClient(t, b, mqttc.Options{ClientID: "tls-pub", TLS: clientTLS()})
	if err := pub.Publish(context.Background(), mqttc.Message{
		Topic: "secure/up", Payload: []byte("hi"), QoS: 1,
	}); err != nil {
		t.Fatalf("publish over TLS: %v", err)
	}
	if last, ok := b.LastMessage("secure/up"); !ok || string(last.Payload) != "hi" {
		t.Fatalf("TLS publish not recorded: %+v ok=%v", last, ok)
	}

	// Broker 经 TLS 向订阅者推送。
	if n := b.Publish("secure/data", []byte("v"), 1, false); n != 1 {
		t.Fatalf("delivered over TLS = %d, want 1", n)
	}
	select {
	case p := <-got:
		if p.Topic != "secure/data" || string(p.Payload) != "v" {
			t.Fatalf("received over TLS = %+v", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("message not delivered over TLS")
	}
}
