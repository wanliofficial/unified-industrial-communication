package opcua

import (
	"log/slog"
	"testing"

	ua "uic/internal/codec/opcua"
	"uic/internal/model"
	"uic/internal/obs"
)

// pushLoop 跑在后台协程里，输入是各驱动采上来的样本；样本值终究来自现场设备
// 的不可信字节，值类型/形态没有穷尽时，编码或地址空间更新仍可能 panic。若
// panic 从 pushLoop 冒到进程顶层，会带走整个网关（所有连接、南向、北向一起
// 退出）——一条异常样本就能做到。safePublish 把 panic 关在这一条样本内。
//
// 这里用一个 srv 为 nil 的 Server 制造确定性 panic（publish 在 EncodeValue 成功
// 后会调用 s.srv.Update，nil 接收者必炸）。断言：不 panic 到调用方、计数 +1、
// 记了日志。若去掉 recover，本用例会直接让测试进程崩溃（红灯）。
func TestSafePublishContainsPanic(t *testing.T) {
	nid, err := ua.ParseNodeID("ns=2;s=plant/line-a/temperature")
	if err != nil {
		t.Fatal(err)
	}
	var sawLog bool
	m := obs.New()
	s := &Server{
		// srv 故意为 nil：EncodeValue 通过后，Update 在 nil 接收者上 panic。
		srv:     nil,
		site:    "plant",
		metrics: m,
		log:     slog.New(slog.NewTextHandler(logSink{&sawLog}, nil)),
		points: map[string]pointRef{
			nid.String(): {spec: floatSpec("line-a", "temperature", false), node: nid},
		},
		byKey: map[string]ua.NodeID{
			pointKey("line-a", "temperature"): nid,
		},
	}

	// 不得 panic 到调用方。
	s.safePublish(model.Sample{
		DeviceID: "line-a", PointID: "temperature",
		Value: model.NumValue(model.TypeFloat64, 1), Quality: model.QualityGood,
	})

	if v := m.Value("uic_opcua_push_panics_total", obs.Labels{"site": "plant"}); v != 1 {
		t.Fatalf("panic counter = %v, want 1", v)
	}
	if !sawLog {
		t.Fatal("panic was not logged")
	}

	// 正对照：地址空间里没有的点位不会走到 Update，不应计数。
	s.safePublish(model.Sample{DeviceID: "nope", PointID: "nope",
		Value: model.NumValue(model.TypeFloat64, 1)})
	if v := m.Value("uic_opcua_push_panics_total", obs.Labels{"site": "plant"}); v != 1 {
		t.Fatalf("unknown point should not panic; counter = %v", v)
	}
}

// logSink 是一个把「写过任何一行」记下来的 io.Writer，用来证明 panic 被记录了。
type logSink struct{ hit *bool }

func (w logSink) Write(p []byte) (int, error) {
	if len(p) > 0 {
		*w.hit = true
	}
	return len(p), nil
}
