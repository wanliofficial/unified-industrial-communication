package driverproc

// guest.go 的这些helper 只在子进程里被走到（逐包覆盖率统计不到），但都是纯函数
// 或进程内状态操作，可在这里直接单测：它们负责把驱动返回值编码回 host、以及给
// 每条连接生成唯一 ID。一个字段漏编码，host 侧就会拿到缺字段的结果。

import (
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

func TestSamplesToWire(t *testing.T) {
	in := []driver.RawSample{
		{PointID: "p1", Value: model.NumValue(model.TypeUint16, 7), Quality: model.QualityGood},
		{PointID: "p2", Quality: model.QualityBad,
			Err: &driver.OpError{Kind: driver.ErrAddress, Msg: "no such point"}},
		{PointID: "p3", Quality: model.QualityTimeout,
			Err: &driver.OpError{Kind: driver.ErrTimeout, Msg: "slow", Temporary: true}},
	}
	out := samplesToWire(in)
	if len(out) != len(in) {
		t.Fatalf("len = %d, want %d", len(out), len(in))
	}
	if out[0].PointID != "p1" || out[0].Value != in[0].Value || out[0].Quality != model.QualityGood || out[0].Err != nil {
		t.Fatalf("p1 not preserved / unexpected error: %+v", out[0])
	}
	if out[1].Err == nil || out[1].Err.Kind != driver.ErrAddress || out[1].Err.Temporary {
		t.Fatalf("p2 error projection wrong: %+v", out[1].Err)
	}
	if out[2].Err == nil || out[2].Err.Kind != driver.ErrTimeout || !out[2].Err.Temporary {
		t.Fatalf("p3 error projection wrong: %+v", out[2].Err)
	}
}

func TestResultsToWire(t *testing.T) {
	in := []driver.WriteResult{
		{PointID: "p1", OK: true, Quality: model.QualityGood},
		{PointID: "p2", OK: false, Quality: model.QualityBad,
			Err: &driver.OpError{Kind: driver.ErrPermission, Msg: "denied", Temporary: true}},
	}
	out := resultsToWire(in)
	if !out[0].OK || out[0].Err != nil || out[0].Quality != model.QualityGood {
		t.Fatalf("p1 not preserved: %+v", out[0])
	}
	if out[1].OK || out[1].Err == nil || out[1].Err.Kind != driver.ErrPermission || !out[1].Err.Temporary {
		t.Fatalf("p2 error projection wrong: %+v", out[1])
	}
}

func TestItoa(t *testing.T) {
	cases := map[uint64]string{
		0:          "0",
		1:          "1",
		9:          "9",
		10:         "10",
		1234567890: "1234567890",
		^uint64(0): "18446744073709551615", // MaxUint64：验证不自造 signedness 错误
	}
	for in, want := range cases {
		if got := itoa(in); got != want {
			t.Fatalf("itoa(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestNewConnID(t *testing.T) {
	a, b := newConnID(), newConnID()
	if a == b {
		t.Fatalf("conn IDs must be unique per call, both %q", a)
	}
	if len(a) < 2 || a[0] != 'c' {
		t.Fatalf("conn ID should start with 'c', got %q", a)
	}
}

func TestServiceLookup(t *testing.T) {
	s := NewService(nil, nil)
	if _, ok := s.lookup("missing"); ok {
		t.Fatal("missing conn should not be found")
	}
	// 直接塞进连接表验证命中路径（guest 侧按 ConnID 复用 / 查不到即报错）。
	s.conns["c1"] = nil
	if c, ok := s.lookup("c1"); !ok || c != nil {
		t.Fatalf("existing conn should be (nil,true), got (%v,%v)", c, ok)
	}
}
