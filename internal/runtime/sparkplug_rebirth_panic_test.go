package runtime

// sparkplug_rebirth_panic_test.go 守护「Broker 发来的一条 Rebirth 命令触发的 panic
// 不得崩掉整个网关」。
//
// Rebirth 由 NCMD/DCMD 触发，内容来自网络、不可信；handleCommand 在 MQTT 读循环里
// 只做解析，真正的发布放到独立协程。那个协程里的 panic 若冒到进程顶层，会带走整个
// 网关——一条畸形命令就能停掉所有南向与北向。这里用 client 为 nil 的 sink 制造确定性
// panic（ensureSession 的 c.state.Load() 必炸），走真实的 handleCommand，断言 panic
// 被关在这条命令内、计了 rebirth_panic、日志含栈，且没有波及进程。

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	codec "uic/internal/codec/sparkplug"
	"uic/internal/mqtt"
	"uic/internal/obs"
)

func TestHandleCommandRebirthPanicIsContained(t *testing.T) {
	raw, err := (codec.Payload{Metrics: []codec.Metric{{
		Name: "Node Control/Rebirth", DataType: codec.TypeBoolean, Value: true,
	}}, OmitSeq: true}).Encode()
	if err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	m := obs.New()
	s := &sparkplugSink{
		met:     m,
		devices: map[string]*sparkplugDevice{},
		log:     slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError})),
	}

	// client 为 nil：rebirth -> ensureSession -> c.state.Load() 确定性 panic。
	s.handleCommand(mqtt.Publish{Topic: "spBv1.0/plant-a/NCMD/gw-01", Payload: raw})

	deadline := time.Now().Add(2 * time.Second)
	for {
		if v := m.Value("uic_mqtt_publish_total", obs.Labels{"result": "rebirth_panic"}); v >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("rebirth panic was not contained/counted")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// 证据必须留下：日志里要有 panic、设备上下文与栈。
	got := logs.String()
	if !strings.Contains(got, "sparkplug_rebirth_panic") {
		t.Fatalf("panic was not logged: %q", got)
	}
	if !strings.Contains(got, "stack=") {
		t.Fatalf("panic log lacks the stack: %q", got)
	}
	if s.closed {
		t.Fatal("sink must not be marked closed by a contained rebirth panic")
	}
}

// resync 由 MQTT 客户端的 OnConnect 协程调用（每次重连）。它编码 NBIRTH/
// DBIRTH 并写 Broker；这个裸协程里的 panic 若冒到顶层会带走整个网关，且正好
// 发生在「刚连上」的时刻，会让重连变成崩溃循环。用 client 为 nil 的 sink
// 制造确定性 panic，断言被关住、计数与日志都在。
func TestResyncPanicIsContained(t *testing.T) {
	var logs bytes.Buffer
	m := obs.New()
	s := &sparkplugSink{
		met:     m,
		devices: map[string]*sparkplugDevice{},
		log:     slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError})),
	}

	// client 为 nil：ensureSession -> client.Connect 确定性 panic。
	s.resync(context.Background())

	if v := m.Value("uic_mqtt_publish_total", obs.Labels{"result": "resync_panic"}); v != 1 {
		t.Fatalf("resync panic counter = %v, want 1", v)
	}
	got := logs.String()
	if !strings.Contains(got, "sparkplug_resync_panic") || !strings.Contains(got, "stack=") {
		t.Fatalf("panic log missing evidence: %q", got)
	}
	if s.closed {
		t.Fatal("sink must not be marked closed by a contained resync panic")
	}
}
