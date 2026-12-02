package runtime

// mqtt_republish_panic_test.go 守护「补发快照触发的 panic 不得崩掉整个网关」。
//
// republish 有两个入口：MQTT 连接的 OnConnect（同步，跑在客户端连接路径上）与升主
// 时的独立协程（setActive）。两处 panic 都会冒到进程顶层，带走所有南向与北向。这里
// 走真实的 setActive 协程入口，用 client 为 nil 的 sink 制造确定性 panic
// （m.client.Publish 的 nil 接收者必炸），断言 panic 被关在这一次补发内、计了
// republish_panic、日志含栈，且本地快照未被误清（下一次仍能重发）。

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"uic/internal/alarm"
	"uic/internal/obs"
)

func TestRepublishPanicIsContained(t *testing.T) {
	var logs bytes.Buffer
	m := obs.New()
	s := &mqttSink{
		met:          m,
		states:       map[string]sinkState{"dev1": {State: "online"}},
		stateCleared: map[string]bool{},
		alarmStates:  map[string]alarm.Status{},
		alarmCleared: map[string]bool{},
		log:          slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError})),
	}

	// 升主：走 go m.republish(...) 这条独立协程入口。
	s.setActive(true)

	deadline := time.Now().Add(2 * time.Second)
	for {
		if v := m.Value("uic_mqtt_publish_total", obs.Labels{"result": "republish_panic"}); v >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("republish panic was not contained/counted")
		}
		time.Sleep(5 * time.Millisecond)
	}

	got := logs.String()
	if !strings.Contains(got, "mqtt_republish_panic") {
		t.Fatalf("panic was not logged: %q", got)
	}
	if !strings.Contains(got, "stack=") {
		t.Fatalf("panic log lacks the stack: %q", got)
	}
	// 快照必须保留：panic 不能顺手把「待补发的当前事实」清掉。
	s.stateMu.Lock()
	n := len(s.states)
	s.stateMu.Unlock()
	if n != 1 {
		t.Fatalf("state snapshot lost after contained panic: %d entries", n)
	}
}
