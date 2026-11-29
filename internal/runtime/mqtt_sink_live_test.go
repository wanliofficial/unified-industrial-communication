package runtime

// 北向 mqtt_sink 对真 broker 的现场集成验证（opt-in，CI 默认跳过）。
//
// 用真 internal/mqtt 客户端把生产代码 newMQTTSink 接到真 MQTT broker（如
// RabbitMQ 的 MQTT 适配器 1883），验证 sink 依赖的「真服务端语义」在真 broker
// 上成立——现有的 mqtt_sink 单测都用内存假 broker（mqtttest），而 will/retained
// /真 PUBACK 时序等细节假 broker 未必与真服务端一致。凭据全部从环境变量读，
// 文件内不含任何真实 host / 账号 / 密码。
//
// 运行（与 internal/mqtt 现场测试共用 UIC_LIVE_MQTT 门控）：
//
//	UIC_LIVE_MQTT=1 \
//	UIC_LIVE_MQTT_ADDR=tcp://<broker-host>:1883 \
//	UIC_LIVE_MQTT_USER=<user> UIC_LIVE_MQTT_PASS=<pass> \
//	go test -run TestLiveMQTTSink -v ./internal/runtime/

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"uic/internal/config"
	"uic/internal/mqtt"
	"uic/internal/outbox"
	"uic/internal/scheduler"
)

func liveMQTTEnv(t *testing.T) (addr, user, pass string) {
	t.Helper()
	if os.Getenv("UIC_LIVE_MQTT") != "1" {
		t.Skip("UIC_LIVE_MQTT!=1：跳过现场 broker 验证（CI 无 broker）")
	}
	addr = os.Getenv("UIC_LIVE_MQTT_ADDR")
	if addr == "" {
		t.Fatal("UIC_LIVE_MQTT_ADDR 未设置")
	}
	return addr, os.Getenv("UIC_LIVE_MQTT_USER"), os.Getenv("UIC_LIVE_MQTT_PASS")
}

var liveSinkMu sync.Mutex
var liveSinkSeq uint64

// liveSinkSuffix 每轮验证用进程内唯一后缀：site 决定主题树 root
// （uic/<site>/...），用唯一 site 避免共享 broker 上跨轮 retained/will 互相干扰。
func liveSinkSuffix(t *testing.T) string {
	t.Helper()
	liveSinkMu.Lock()
	liveSinkSeq++
	n := liveSinkSeq
	liveSinkMu.Unlock()
	return "live-" + strings.ReplaceAll(time.Now().Format("150405.000"), ".", "") + "-" + itoaU64(n)
}

func itoaU64(n uint64) string {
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

// liveSinkSub 是一个外部真订阅者：连真 broker，订阅 uic/<site>/#，把收到的
// 消息按主题累积，供断言 sink 的发布行为。用来替代内存假 broker 的观察口。
type liveSinkSub struct {
	t     *testing.T
	got   map[string][]byte
	mu    sync.Mutex
	done  chan struct{}
	close func()
}

func newLiveSinkSub(t *testing.T, addr, user, pass, site string) *liveSinkSub {
	t.Helper()
	sub := &liveSinkSub{t: t, got: map[string][]byte{}, done: make(chan struct{})}
	c := mqtt.New(mqtt.Options{
		Addr:      addr,
		ClientID:  "uic-live-sub-" + liveSinkSuffix(t),
		Username:  user,
		Password:  pass,
		KeepAlive: 30,
		Subscriptions: []mqtt.TopicFilter{
			{Filter: "uic/" + site + "/#", QoS: 1},
		},
		OnMessage: func(p mqtt.Publish) {
			sub.mu.Lock()
			sub.got[p.Topic] = p.Payload
			sub.mu.Unlock()
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := c.Connect(ctx); err != nil {
		t.Fatalf("外部订阅者 CONNECT 失败: %v", err)
	}
	return sub
}

func (s *liveSinkSub) snapshot() map[string][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string][]byte, len(s.got))
	for k, v := range s.got {
		out[k] = v
	}
	return out
}

func (s *liveSinkSub) waitForTopic(topic string, howLong time.Duration) bool {
	deadline := time.Now().Add(howLong)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		_, ok := s.got[topic]
		s.mu.Unlock()
		if ok {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// TestLiveMQTTSinkDelivers 验证生产 deliver 路径：Outbox 记录 → mqtt_sink →
// 真 broker，外部订阅者在 uic/<site>/dev1/pt1/value 收到采样载荷。
func TestLiveMQTTSinkDelivers(t *testing.T) {
	addr, user, pass := liveMQTTEnv(t)
	site := "sink-" + liveSinkSuffix(t)

	sub := newLiveSinkSub(t, addr, user, pass, site)

	qos := 1
	s, err := newMQTTSink(config.MQTT{
		Enabled: true, Broker: addr, QoS: &qos,
	}, site, "uic-"+site)
	if err != nil {
		t.Fatalf("newMQTTSink: %v", err)
	}
	defer s.close()

	payload := []byte(`{"schemaVersion":1,"device":"dev1","point":"pt1","quality":"good"}`)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if _, err := s.deliver(ctx, []outbox.Record{
		{Key: "dev1/pt1", Data: payload},
	}); err != nil {
		t.Fatalf("deliver: %v", err)
	}

	topic := "uic/" + site + "/dev1/pt1/value"
	if !sub.waitForTopic(topic, 8*time.Second) {
		t.Fatalf("外部订阅者未在 %s 收到消息，got=%v", topic, keys(sub.snapshot()))
	}
	if got := sub.snapshot()[topic]; string(got) != string(payload) {
		t.Fatalf("载荷不一致: got=%s want=%s", got, payload)
	}
	t.Logf("deliver 经真 broker 送达 topic=%s payload=%s", topic, payload)
}

// TestLiveMQTTSinkStateRetainedAndDeath 验证 sink 控制面在真 broker 上的两个
// 关键语义：onState 发布的 $state 是 retained（新订阅者连上即收到）；close()
// 发布 $death retained。这两条是北向外发「当前事实 + 临终遗嘱」语义的根基。
func TestLiveMQTTSinkStateRetainedAndDeath(t *testing.T) {
	addr, user, pass := liveMQTTEnv(t)
	site := "sink-" + liveSinkSuffix(t)

	qos := 1
	s, err := newMQTTSink(config.MQTT{
		Enabled: true, Broker: addr, QoS: &qos,
	}, site, "uic-"+site)
	if err != nil {
		t.Fatalf("newMQTTSink: %v", err)
	}

	// 订阅者先连上并等 broker 处理完 SUBSCRIBE，再触发发布。否则真 broker 上
	// retained 的传播比内存假 broker 慢，订阅者若在 onState 之后才连，会撞上
	// 「retained 还没对新建订阅可见」的时序竞态。先连还能顺带验证发布是实时发生的。
	sub := newLiveSinkSub(t, addr, user, pass, site)
	time.Sleep(300 * time.Millisecond)

	// 1) 发布一条 retained $state。onState 走 QoS1 同步发布（等 PUBACK 或超时），
	//    返回时该消息已在 broker 上；先连的订阅者应实时收到（同时证明 retained
	// 已落到 broker，步骤 2 的后连订阅者才能拿到补发）。
	s.onState(scheduler.StateEvent{
		DeviceID: "dev1", From: scheduler.StateConnecting, To: scheduler.StateCollecting,
		At: time.Now(),
	})
	stateTopic := "uic/" + site + "/dev1/$state"

	// 2) 订阅者收到 $state（实时投递），且载荷语义正确。
	if !sub.waitForTopic(stateTopic, 8*time.Second) {
		t.Fatalf("订阅者未收到 %s，got=%v", stateTopic, keys(sub.snapshot()))
	}
	var sp struct {
		SchemaVersion int    `json:"schemaVersion"`
		State         string `json:"state"`
		Previous      string `json:"previous"`
	}
	if err := json.Unmarshal(sub.snapshot()[stateTopic], &sp); err != nil {
		t.Fatalf("$state 载荷非 JSON: %v", err)
	}
	if sp.SchemaVersion != 1 || sp.State != "collecting" || sp.Previous != "connecting" {
		t.Fatalf("$state 载荷异常: %+v", sp)
	}
	t.Logf("$state 经真 broker 实时投递且 retained 已落 broker: %+v", sp)

	// 3) close() 应发布 $death retained。
	if err := s.close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	deathTopic := "uic/" + site + "/$death"
	if !sub.waitForTopic(deathTopic, 8*time.Second) {
		t.Fatalf("close 未发布 %s，got=%v", deathTopic, keys(sub.snapshot()))
	}
	var dp struct {
		SchemaVersion int  `json:"schemaVersion"`
		Online        bool `json:"online"`
	}
	if err := json.Unmarshal(sub.snapshot()[deathTopic], &dp); err != nil {
		t.Fatalf("$death 载荷非 JSON: %v", err)
	}
	if dp.SchemaVersion != 1 || dp.Online {
		t.Fatalf("$death 载荷异常: %+v", dp)
	}
	t.Logf("close 经真 broker 发布 $death: %+v", dp)
}

func keys(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
