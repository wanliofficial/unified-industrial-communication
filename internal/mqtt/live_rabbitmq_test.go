// MQTT 客户端对真 broker 的现场集成验证（opt-in，CI 默认跳过）。
//
// 用真 internal/mqtt 客户端连真 MQTT broker（如 RabbitMQ 的 MQTT 适配器），
// 跑 CONNECT→SUBSCRIBE→PUBLISH(QoS1)→PUBACK→入站投递→retained 全链路，验证
// 北向 mqtt_sink 依赖的服务端语义在真 broker 上成立。凭据全部从环境变量读，
// 文件内不含任何真实 host / 账号 / 密码。
//
// 运行（broker 地址/账号经环境变量注入）：
//
//	UIC_LIVE_MQTT=1 \
//	UIC_LIVE_MQTT_ADDR=tcp://<broker-host>:1883 \
//	UIC_LIVE_MQTT_USER=<user> UIC_LIVE_MQTT_PASS=<pass> \
//	go test -run TestLiveRabbitMQ -v ./internal/mqtt/
package mqtt

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"
)

var liveMu sync.Mutex
var liveCounter uint64

// randSuffix 给每个 client/topic 一个进程内唯一后缀，避免多轮验证间 broker 会话/
// retained 互相干扰。仅测试用，无需密码学随机。
func randSuffix() string {
	liveMu.Lock()
	liveCounter++
	n := liveCounter
	liveMu.Unlock()
	return time.Now().Format("150405.000") + "-" + itoa(n)
}

func itoa(n uint64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func liveEnv(t *testing.T) (addr, user, pass string) {
	t.Helper()
	if os.Getenv("UIC_LIVE_MQTT") != "1" {
		t.Skip("UIC_LIVE_MQTT!=1：跳过现场 broker 验证（CI 无 broker）")
	}
	addr = os.Getenv("UIC_LIVE_MQTT_ADDR")
	if addr == "" {
		t.Fatal("UIC_LIVE_MQTT_ADDR 未设置")
	}
	user = os.Getenv("UIC_LIVE_MQTT_USER")
	pass = os.Getenv("UIC_LIVE_MQTT_PASS")
	return addr, user, pass
}

// TestLiveRabbitMQConnect 验证 CONNECT/CONNACK + 认证握手对真 broker 成立。
func TestLiveRabbitMQConnect(t *testing.T) {
	addr, user, pass := liveEnv(t)
	c := New(Options{
		Addr:      addr,
		ClientID:  "uic-live-connect-" + randSuffix(),
		Username:  user,
		Password:  pass,
		KeepAlive: 30,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := c.Connect(ctx); err != nil {
		t.Fatalf("CONNECT 失败: %v", err)
	}
	defer c.Close()
	t.Logf("CONNECT/CONNACK 成功 addr=%s", addr)
}

// TestLiveRabbitMQRoundTrip 验证 SUBSCRIBE + 入站 PUBLISH 投递 + QoS1 PUBACK。
// 用两个独立 client：A 订阅，B 发布，A 应在 OnMessage 收到 B 发的消息。
func TestLiveRabbitMQRoundTrip(t *testing.T) {
	addr, user, pass := liveEnv(t)
	topic := "uic/live/roundtrip/" + randSuffix()

	got := make(chan string, 1)
	sub := New(Options{
		Addr:          addr,
		ClientID:      "uic-live-sub-" + randSuffix(),
		Username:      user,
		Password:      pass,
		KeepAlive:     30,
		Subscriptions: []TopicFilter{{Filter: topic, QoS: 1}},
		OnMessage: func(p Publish) {
			select {
			case got <- string(p.Payload):
			default:
			}
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := sub.Connect(ctx); err != nil {
		t.Fatalf("订阅方 CONNECT 失败: %v", err)
	}
	defer sub.Close()

	// 订阅窗口打开后再发，避免错过 retained/在途消息。
	time.Sleep(500 * time.Millisecond)

	pub := New(Options{
		Addr:      addr,
		ClientID:  "uic-live-pub-" + randSuffix(),
		Username:  user,
		Password:  pass,
		KeepAlive: 30,
	})
	if err := pub.Connect(ctx); err != nil {
		t.Fatalf("发布方 CONNECT 失败: %v", err)
	}
	defer pub.Close()

	payload := "hello-" + randSuffix()
	if err := pub.Publish(ctx, Message{Topic: topic, Payload: []byte(payload), QoS: 1}); err != nil {
		t.Fatalf("PUBLISH(QoS1) 失败（等 PUBACK 超时即在此返回）: %v", err)
	}
	t.Logf("PUBLISH(QoS1) 已发 topic=%s payload=%s，等待订阅方收到 PUBACK+投递", topic, payload)

	select {
	case gotPayload := <-got:
		if gotPayload != payload {
			t.Fatalf("入站载荷不一致: got=%q want=%q", gotPayload, payload)
		}
		t.Logf("入站投递成功：订阅方 OnMessage 收到 %q", gotPayload)
	case <-time.After(8 * time.Second):
		t.Fatal("超时未收到订阅方投递（PUBACK 成功但入站分发或 SUBSCRIBE 未生效）")
	}
}

// TestLiveRabbitMQRetained 验证 retained 语义：发布一条 retained，新订阅者
// 连接即收到（Broker 在 SUBACK 后补发 retained），证明 birth/state 补发链路
// 依赖的 retained 行为对真 broker 成立。
func TestLiveRabbitMQRetained(t *testing.T) {
	addr, user, pass := liveEnv(t)
	topic := "uic/live/retained/" + randSuffix()
	retained := "state-" + randSuffix()

	pub := New(Options{
		Addr:      addr,
		ClientID:  "uic-live-ret-pub-" + randSuffix(),
		Username:  user,
		Password:  pass,
		KeepAlive: 30,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := pub.Connect(ctx); err != nil {
		t.Fatalf("retained 发布方 CONNECT 失败: %v", err)
	}
	defer pub.Close()
	if err := pub.Publish(ctx, Message{Topic: topic, Payload: []byte(retained), QoS: 1, Retain: true}); err != nil {
		t.Fatalf("retained PUBLISH 失败: %v", err)
	}
	t.Logf("retained 已发布 topic=%s payload=%s", topic, retained)

	got := make(chan string, 1)
	sub := New(Options{
		Addr:          addr,
		ClientID:      "uic-live-ret-sub-" + randSuffix(),
		Username:      user,
		Password:      pass,
		KeepAlive:     30,
		Subscriptions: []TopicFilter{{Filter: topic, QoS: 1}},
		OnMessage: func(p Publish) {
			select {
			case got <- string(p.Payload):
			default:
			}
		},
	})
	if err := sub.Connect(ctx); err != nil {
		t.Fatalf("retained 订阅方 CONNECT 失败: %v", err)
	}
	defer sub.Close()

	select {
	case gotPayload := <-got:
		if gotPayload != retained {
			t.Fatalf("retained 载荷不一致: got=%q want=%q", gotPayload, retained)
		}
		t.Logf("retained 补发成功：新订阅者连接即收到 %q", gotPayload)
	case <-time.After(8 * time.Second):
		t.Fatal("超时未收到 retained 补发")
	}
}
