package driverproc

// wire.go 是 host↔guest 唯一的跨进程契约。这些纯转换函数保证「错误分类 / 读写
// 请求 / 返回值」能无损穿越进程边界；它们平时只在子进程里被走到，逐包覆盖率统计
// 不到，因此在这里直接单测：一个字段漏映射，就是线上静默丢点位或错误分类失真。

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

func TestWireErrorToError(t *testing.T) {
	// nil 投影成 nil（错误通道的「无错误」）。
	if got := (*WireError)(nil).toError(); got != nil {
		t.Fatalf("nil WireError should map to nil error, got %v", got)
	}
	// 非 nil → *driver.OpError，分类/Temporary/消息必须完整穿越边界。
	we := &WireError{Kind: driver.ErrTimeout, Msg: "read timed out", Temporary: true}
	err := we.toError()
	var oe *driver.OpError
	if !errors.As(err, &oe) {
		t.Fatalf("want *driver.OpError, got %T (%v)", err, err)
	}
	if oe.Kind != driver.ErrTimeout || oe.Op != "driverproc" || oe.Msg != "read timed out" || !oe.Temporary {
		t.Fatalf("op error fields not preserved: %+v", oe)
	}
}

func TestWireErrorFromErr(t *testing.T) {
	if got := wireErrorFromErr(nil); got != nil {
		t.Fatalf("nil error should map to nil WireError, got %+v", got)
	}
	// 普通 error：分类回落 internal，不临时。
	plain := wireErrorFromErr(errors.New("boom"))
	if plain.Kind != driver.ErrInternal || plain.Msg != "boom" || plain.Temporary {
		t.Fatalf("plain error projection wrong: %+v", plain)
	}
	// *driver.OpError：分类与 Temporary 保留；即使被 %w 包裹也要能提取。
	wrapped := fmt.Errorf("outer: %w",
		&driver.OpError{Kind: driver.ErrDisconnected, Msg: "link down", Temporary: true})
	we := wireErrorFromErr(wrapped)
	if we.Kind != driver.ErrDisconnected || !we.Temporary {
		t.Fatalf("classified error projection wrong: %+v", we)
	}
	if we.Msg != wrapped.Error() {
		t.Fatalf("msg should be full error text: got %q want %q", we.Msg, wrapped.Error())
	}
}

func TestAsErr(t *testing.T) {
	var oe *driver.OpError
	if asErr(errors.New("x"), &oe) {
		t.Fatal("plain error should not match *driver.OpError")
	}
	if !asErr(driver.E(driver.ErrProtocol, "op", "", "bad", false, nil), &oe) {
		t.Fatal("OpError should match *driver.OpError")
	}
}

func TestFromWireSpansRoundTrip(t *testing.T) {
	in := []driver.ReadSpan{{
		ID: "span-1",
		Points: []driver.PointRef{
			{ID: "p1", Address: model.Address{Kind: model.AddressRegister, Area: "hr", Offset: 0, Length: 1},
				DataType: model.TypeUint16, ByteOrder: model.OrderABCD, Length: 1},
			{ID: "p2", Address: model.Address{Kind: model.AddressSymbol, Path: "DB1.DBD0"},
				DataType: model.TypeFloat32, ByteOrder: model.OrderCDAB, Length: 2},
		},
	}}
	out := fromWireSpans(toWireSpans(in))
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("read spans round-trip mismatch:\n in=%+v\nout=%+v", in, out)
	}
	if got := fromWireSpans(nil); len(got) != 0 {
		t.Fatalf("nil spans should map to empty slice, got %v", got)
	}
}

func TestFromWireWriteReqsRoundTrip(t *testing.T) {
	in := []driver.WriteRequest{{
		PointID:   "p1",
		Address:   model.Address{Kind: model.AddressRegister, Area: "hr", Offset: 5, Length: 1},
		DataType:  model.TypeUint16,
		ByteOrder: model.OrderABCD,
		Value:     model.NumValue(model.TypeUint16, 42),
	}}
	out := fromWireWriteReqs(toWireWriteReqs(in))
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("write reqs round-trip mismatch:\n in=%+v\nout=%+v", in, out)
	}
	if got := fromWireWriteReqs(nil); len(got) != 0 {
		t.Fatalf("nil reqs should map to empty slice, got %v", got)
	}
}

func TestMarshalValueIsIdentity(t *testing.T) {
	v := model.TextValue(model.TypeString, "hi")
	if got := MarshalValue(v); got != v {
		t.Fatalf("MarshalValue should be identity: got %+v want %+v", got, v)
	}
}
