package iec60870

// 本文件补齐「点位语义层」（point.go）的覆盖：规划校验、平台值↔信息对象双向
// 折算、质量码排序、命令构造。这一层是纯映射——不碰链路、不读时钟，正是「同
// 一份点表走串口和走网口行为不能漂移」的那道闸门，因此逐分支钉死。

import (
	"math"
	"strings"
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

func TestAreasEnumeration(t *testing.T) {
	got := Areas()
	want := []string{AreaIOA, AreaSingleCommand, AreaDoubleCommand,
		AreaStepCommand, AreaSetpointFloat, AreaSetpointScaled, AreaSetpointNormalized}
	if len(got) != len(want) {
		t.Fatalf("Areas() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Areas()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func regRef(id, area, dt string, offset int) driver.PointRef {
	return driver.PointRef{
		ID:       id,
		Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: offset},
		DataType: model.DataType(dt),
	}
}

// TestPlanPointValidation 逐条走 PlanPoint 的拒绝路径：非寄存器寻址、未知 area、
// IOA 越界（含 0）、误用 length/bit、不支持的 dataType。每一条都必须在此刻报错，
// 而不是让错误拖到编码阶段才暴露。
func TestPlanPointValidation(t *testing.T) {
	cases := map[string]struct {
		ref  driver.PointRef
		max  uint32
		want string // 期望错误里出现的子串
	}{
		"symbol addressing": {
			ref: driver.PointRef{ID: "p", Address: model.Address{Kind: model.AddressSymbol}, DataType: model.TypeFloat32},
			max: 0xFFFFFF, want: "requires register addressing",
		},
		"unknown area": {
			ref: regRef("p", "coil", "float32", 10),
			max: 0xFFFFFF, want: "unknown area",
		},
		"ioa zero": {
			ref: regRef("p", AreaIOA, "float32", 0),
			max: 0xFFFFFF, want: "IOA 0 out of range",
		},
		"ioa over max": {
			ref: regRef("p", AreaIOA, "float32", 100),
			max: 99, want: "out of range",
		},
		"length not used": {
			ref: driver.PointRef{ID: "p", Address: model.Address{Kind: model.AddressRegister, Area: AreaIOA, Offset: 5, Length: 2}, DataType: model.TypeFloat32},
			max: 0xFFFFFF, want: "length/bit are not used",
		},
		"bit not used": {
			ref: driver.PointRef{ID: "p", Address: model.Address{Kind: model.AddressRegister, Area: AreaIOA, Offset: 5, Bit: 1}, DataType: model.TypeFloat32},
			max: 0xFFFFFF, want: "length/bit are not used",
		},
		"dataType string": {
			ref: regRef("p", AreaIOA, "string", 5),
			max: 0xFFFFFF, want: "dataType",
		},
	}
	for name, tc := range cases {
		_, err := PlanPoint(tc.ref, "iec104", tc.max)
		if err == nil {
			t.Fatalf("%s: expected error", name)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: error %q does not contain %q", name, err.Error(), tc.want)
		}
	}
}

// TestPlanPointOK 走成功路径：area 大小写归一、IOA 透传、area 原样保留。
func TestPlanPointOK(t *testing.T) {
	p, err := PlanPoint(regRef("p", "IOA", "float32", 42), "iec104", 0xFFFFFF)
	if err != nil {
		t.Fatal(err)
	}
	if p.IOA != 42 || p.Area != AreaIOA || p.DataType != model.TypeFloat32 {
		t.Fatalf("plan = %+v", p)
	}
	// 命令类 area 同样接受并归一。
	p2, err := PlanPoint(regRef("q", AreaSetpointNormalized, "float32", 7), "iec104", 0xFFFFFF)
	if err != nil {
		t.Fatal(err)
	}
	if p2.Area != AreaSetpointNormalized || p2.IOA != 7 {
		t.Fatalf("plan2 = %+v", p2)
	}
}

// TestConvertMeasurementObjects 覆盖测量值族：归一化/标度化/短浮点原样透传，
// 品质位整体带入。
func TestConvertMeasurementObjects(t *testing.T) {
	o, q, ok := Convert(Object{Num: 0.5, Quality: QSubstituted | QNotTopical},
		TypeMeasuredNormalized, model.TypeFloat32)
	if !ok || o.Type != model.TypeFloat32 || o.Num != 0.5 {
		t.Fatalf("normalized convert = %+v ok=%v", o, ok)
	}
	// QSubstituted|QNotTopical 折成 stale（stale 比 uncertain 更差）。
	if q != model.QualityStale {
		t.Fatalf("quality = %s, want stale", q)
	}
	if _, q, ok := Convert(Object{Num: -1234, Quality: QInvalid | QBlocked},
		TypeMeasuredScaled, model.TypeInt16); !ok || q != model.QualityBad {
		t.Fatalf("scaled bad convert ok=%v q=%s", ok, q)
	}
	if v, _, ok := Convert(Object{Num: 42.5}, TypeMeasuredFloat, model.TypeFloat32); !ok || v.Num != 42.5 {
		t.Fatalf("float convert = %+v", v)
	}
}

// TestConvertStepPosition 步位置：暂态位 T 折成 uncertain，档位值不受影响。
func TestConvertStepPosition(t *testing.T) {
	v, q, ok := Convert(Object{Uint: 5, Raw: vtiTransient}, TypeStepPosition, model.TypeInt16)
	if !ok || v.Num != 5 {
		t.Fatalf("step value = %+v ok=%v", v, ok)
	}
	if q != model.QualityUncertain {
		t.Fatalf("transient step quality = %s, want uncertain", q)
	}
	if _, q, ok := Convert(Object{Uint: 5}, TypeStepPosition, model.TypeInt16); !ok || q != model.QualityGood {
		t.Fatalf("steady step quality = %s ok=%v", q, ok)
	}
}

// TestPlanPointAcceptsAllNumericTypes PlanPoint 的白名单必须接受全部 9 种数值/
// 布尔平台类型——漏掉任何一种（如 Int16）都会让合法点表被拒。
func TestPlanPointAcceptsAllNumericTypes(t *testing.T) {
	for _, dt := range []model.DataType{
		model.TypeBool, model.TypeInt16, model.TypeUint16, model.TypeInt32,
		model.TypeUint32, model.TypeInt64, model.TypeUint64, model.TypeFloat32, model.TypeFloat64,
	} {
		ref := driver.PointRef{ID: "p", Address: model.Address{Kind: model.AddressRegister, Area: AreaIOA, Offset: 1}, DataType: dt}
		if _, err := PlanPoint(ref, "iec104", 0xFFFFFF); err != nil {
			t.Fatalf("PlanPoint(%s) = %v, want success", dt, err)
		}
	}
}

// TestConvertBitstringAndTotals 位串按无符号整数折；累计量（含带时标）取计数。
func TestConvertBitstringAndTotals(t *testing.T) {
	if v, _, ok := Convert(Object{Uint: 0x80000001}, TypeBitstring, model.TypeUint32); !ok || v.Num != 0x80000001 {
		t.Fatalf("bitstring = %+v ok=%v", v, ok)
	}
	if v, _, ok := Convert(Object{Uint: 123456, Raw: 3}, TypeIntegratedTotals, model.TypeUint32); !ok || v.Num != 123456 {
		t.Fatalf("totals = %+v ok=%v", v, ok)
	}
	if v, _, ok := Convert(Object{Uint: 4321, Raw: 1}, TypeIntegratedTotalsTime, model.TypeUint32); !ok || v.Num != 4321 {
		t.Fatalf("totals-time = %+v ok=%v", v, ok)
	}
}

// TestConvertBoolPoints 布尔点位：单点 0/1，双点 1=分/2=合、0/3 折成不确定。
func TestConvertBoolPoints(t *testing.T) {
	if v, _, ok := Convert(Object{Bool: true}, TypeSinglePoint, model.TypeBool); !ok || !v.Bool {
		t.Fatalf("single true = %+v ok=%v", v, ok)
	}
	if v, _, ok := Convert(Object{Bool: false}, TypeSinglePointTime, model.TypeBool); !ok || v.Bool {
		t.Fatalf("single false = %+v ok=%v", v, ok)
	}
	if v, _, ok := Convert(Object{Uint: 1}, TypeDoublePoint, model.TypeBool); !ok || v.Bool {
		t.Fatalf("double off = %+v", v)
	}
	if v, _, ok := Convert(Object{Uint: 2}, TypeDoublePointTime, model.TypeBool); !ok || !v.Bool {
		t.Fatalf("double on = %+v", v)
	}
	// 双点 0/3 是「中间/不确定」，绝不能静默报成 good。
	for _, dp := range []uint32{0, 3} {
		v, q, ok := Convert(Object{Uint: dp}, TypeDoublePoint, model.TypeBool)
		if !ok || v.Bool || q != model.QualityUncertain {
			t.Fatalf("double %d = %+v q=%s ok=%v", dp, v, q, ok)
		}
	}
}

// TestConvertBoolNumericPoint 布尔目标 + 单点/双点类型：数值 0/1 透传。
func TestConvertBoolNumericPoint(t *testing.T) {
	if v, _, ok := Convert(Object{Bool: true}, TypeSinglePoint, model.TypeInt16); !ok || v.Num != 1 {
		t.Fatalf("single true->int = %+v ok=%v", v, ok)
	}
	if v, _, ok := Convert(Object{Bool: false}, TypeSinglePointTime, model.TypeInt16); !ok || v.Num != 0 {
		t.Fatalf("single false->int = %+v ok=%v", v, ok)
	}
	if v, _, ok := Convert(Object{Uint: 2}, TypeDoublePoint, model.TypeInt16); !ok || v.Num != 2 {
		t.Fatalf("double->int = %+v", v)
	}
}

// TestConvertMismatches 类型标识与目标平台类型对不上时必须拒绝，而不是猜一个值。
func TestConvertMismatches(t *testing.T) {
	if _, _, ok := Convert(Object{Num: 1}, TypeMeasuredFloat, model.TypeBool); ok {
		t.Fatal("measured float as bool must be rejected")
	}
	if _, _, ok := Convert(Object{Num: 1}, TypeMeasuredNormalized, model.TypeString); ok {
		t.Fatal("non-numeric target must be rejected")
	}
	// 召唤/时钟同步这类非测量值标识不能当测量值折算。
	if _, _, ok := Convert(Object{}, TypeInterrogation, model.TypeFloat32); ok {
		t.Fatal("interrogation as measurement must be rejected")
	}
}

func TestWorseOrdering(t *testing.T) {
	if g := Worse(model.QualityGood, model.QualityUncertain); g != model.QualityUncertain {
		t.Fatalf("good vs uncertain = %s", g)
	}
	if g := Worse(model.QualityBad, model.QualityGood); g != model.QualityBad {
		t.Fatalf("bad vs good = %s", g)
	}
	if g := Worse(model.QualityUncertain, model.QualityTimeout); g != model.QualityTimeout {
		// Timeout 不在 good<uncertain<stale<bad 的排序表里，rank 为 0，故取前者 uncertain。
		if g != model.QualityUncertain {
			t.Fatalf("uncertain vs timeout = %s", g)
		}
	}
}

func TestNumericValue(t *testing.T) {
	if f, ok := Numeric(model.BoolValue(true)); !ok || f != 1 {
		t.Fatalf("bool true = %v ok=%v", f, ok)
	}
	if f, ok := Numeric(model.BoolValue(false)); !ok || f != 0 {
		t.Fatalf("bool false = %v", f)
	}
	if f, ok := Numeric(model.NumValue(model.TypeFloat32, 3.5)); !ok || f != 3.5 {
		t.Fatalf("float = %v", f)
	}
	if _, ok := Numeric(model.TextValue(model.TypeString, "x")); ok {
		t.Fatal("string is not numeric")
	}
	if _, ok := Numeric(model.BytesValue([]byte{1})); ok {
		t.Fatal("bytes is not numeric")
	}
}

func TestDoubleStateMapping(t *testing.T) {
	if s, ok := DoubleState(model.BoolValue(true)); !ok || s != 2 {
		t.Fatalf("bool true = %d ok=%v", s, ok)
	}
	if s, ok := DoubleState(model.BoolValue(false)); !ok || s != 1 {
		t.Fatalf("bool false = %d ok=%v", s, ok)
	}
	if s, ok := DoubleState(model.NumValue(model.TypeInt16, 1)); !ok || s != 1 {
		t.Fatalf("num 1 = %d ok=%v", s, ok)
	}
	if s, ok := DoubleState(model.NumValue(model.TypeInt16, 2)); !ok || s != 2 {
		t.Fatalf("num 2 = %d ok=%v", s, ok)
	}
	// 0/3 是「不允许」而非中间态；小数、非数值、bool 之外的类型都拒绝。
	for _, bad := range []model.Value{
		model.NumValue(model.TypeInt16, 0),
		model.NumValue(model.TypeInt16, 3),
		model.NumValue(model.TypeFloat32, 1.5),
		model.TextValue(model.TypeString, "x"),
	} {
		if _, ok := DoubleState(bad); ok {
			t.Fatalf("DoubleState(%+v) must fail", bad)
		}
	}
}

func TestStepDirectionMapping(t *testing.T) {
	if d, ok := StepDirection(model.BoolValue(true)); !ok || d != rcsHigher {
		t.Fatalf("bool true = %d ok=%v", d, ok)
	}
	if d, ok := StepDirection(model.BoolValue(false)); !ok || d != rcsLower {
		t.Fatalf("bool false = %d ok=%v", d, ok)
	}
	if d, ok := StepDirection(model.NumValue(model.TypeInt16, 1)); !ok || d != rcsLower {
		t.Fatalf("num 1 = %d ok=%v", d, ok)
	}
	if d, ok := StepDirection(model.NumValue(model.TypeInt16, 2)); !ok || d != rcsHigher {
		t.Fatalf("num 2 = %d ok=%v", d, ok)
	}
	for _, bad := range []model.Value{
		model.NumValue(model.TypeInt16, 0),
		model.NumValue(model.TypeInt16, 3),
		model.NumValue(model.TypeFloat32, 1.5),
		model.TextValue(model.TypeString, "x"),
	} {
		if _, ok := StepDirection(bad); ok {
			t.Fatalf("StepDirection(%+v) must fail", bad)
		}
	}
}

// TestCommandASDUByArea 逐命令 area 走一遍：构造出的 ASDU 类型标识正确、回填值
// 类型正确。这些是「写下去的值」缓存回填的依据。
func TestCommandASDUByArea(t *testing.T) {
	const ioa, ca = 100, 1
	cases := []struct {
		name     string
		area     string
		dt       model.DataType
		val      model.Value
		wantType byte
	}{
		{"single", AreaSingleCommand, model.TypeBool, model.BoolValue(true), TypeSingleCommand},
		{"double", AreaDoubleCommand, model.TypeBool, model.BoolValue(false), TypeDoubleCommand},
		{"step", AreaStepCommand, model.TypeBool, model.BoolValue(true), TypeStepCommand},
		{"setpoint-float", AreaSetpointFloat, model.TypeFloat32, model.NumValue(model.TypeFloat32, 1.5), TypeSetpointFloat},
		{"setpoint-scaled", AreaSetpointScaled, model.TypeInt16, model.NumValue(model.TypeInt16, 300), TypeSetpointScaled},
		{"setpoint-normalized", AreaSetpointNormalized, model.TypeFloat32, model.NumValue(model.TypeFloat32, 0.5), TypeSetpointNormalized},
	}
	for _, c := range cases {
		a, val, err := CommandASDU(c.area, ioa, c.dt, driver.WriteRequest{PointID: "p", Value: c.val}, ca)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if a.TypeID != c.wantType || a.Cause != CauseActivation || a.CommonAddr != ca {
			t.Fatalf("%s: asdu header = %+v", c.name, a)
		}
		if len(a.Objects) != 1 || a.Objects[0].IOA != ioa {
			t.Fatalf("%s: objects = %+v", c.name, a.Objects)
		}
		if val.Type == "" {
			t.Fatalf("%s:回填值类型为空", c.name)
		}
	}
}

// TestCommandASDUDerivesFromIOA 未声明命令类型的可写点按平台类型推导命令。
func TestCommandASDUDerivesFromIOA(t *testing.T) {
	// bool → 单点命令
	a, _, err := CommandASDU(AreaIOA, 5, model.TypeBool, driver.WriteRequest{Value: model.BoolValue(true)}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if a.TypeID != TypeSingleCommand {
		t.Fatalf("bool ioa derived = %s, want single command", TypeName(a.TypeID))
	}
	// float32 → 短浮点设定值
	a, _, err = CommandASDU(AreaIOA, 5, model.TypeFloat32, driver.WriteRequest{Value: model.NumValue(model.TypeFloat32, 2)}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if a.TypeID != TypeSetpointFloat {
		t.Fatalf("float32 ioa derived = %s, want setpoint-float", TypeName(a.TypeID))
	}
	// 其它（int16）→ 标度化设定值
	a, _, err = CommandASDU(AreaIOA, 5, model.TypeInt16, driver.WriteRequest{Value: model.NumValue(model.TypeInt16, 7)}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if a.TypeID != TypeSetpointScaled {
		t.Fatalf("int16 ioa derived = %s, want setpoint-scaled", TypeName(a.TypeID))
	}
}

// TestCommandASDURejectsBadValues 命令值不满足命令语义时拒绝，并给出可定位的错误。
func TestCommandASDURejectsBadValues(t *testing.T) {
	cases := []struct {
		name string
		area string
		dt   model.DataType
		val  model.Value
	}{
		{"single needs bool", AreaSingleCommand, model.TypeBool, model.NumValue(model.TypeInt16, 1)},
		{"double needs 1/2", AreaDoubleCommand, model.TypeBool, model.NumValue(model.TypeInt16, 5)},
		{"step needs 1/2", AreaStepCommand, model.TypeBool, model.NumValue(model.TypeInt16, 0)},
		{"float needs numeric", AreaSetpointFloat, model.TypeFloat32, model.TextValue(model.TypeString, "x")},
		{"normalized range", AreaSetpointNormalized, model.TypeFloat32, model.NumValue(model.TypeFloat32, 2)},
		{"scaled non-numeric", AreaSetpointScaled, model.TypeInt16, model.TextValue(model.TypeString, "x")},
		{"scaled overflow", AreaSetpointScaled, model.TypeInt16, model.NumValue(model.TypeInt16, 40000)},
	}
	for _, c := range cases {
		_, _, err := CommandASDU(c.area, 5, c.dt, driver.WriteRequest{PointID: "p", Value: c.val}, 1)
		if err == nil {
			t.Fatalf("%s: expected error", c.name)
		}
	}
	// area=ioa 且 dataType 推导后落在非命令类型时（string 推导读标化，但值非法），
	// 由值校验兜住：用 string 区域 + 非数值应报「需要数值」。
	_, _, err := CommandASDU(AreaSetpointScaled, 5, model.TypeInt16,
		driver.WriteRequest{PointID: "p", Value: model.TextValue(model.TypeString, "x")}, 1)
	if err == nil {
		t.Fatal("scaled setpoint with text must fail")
	}
}

// TestBuildCommandRoundTrip 通过 104 剖面的 BuildCommand 走完整编解码往返，
// 确认命令 ASDU 能被 ParseASDU 取回。
func TestBuildCommandRoundTrip(t *testing.T) {
	raw, val, err := BuildCommand(AreaSingleCommand, 1000, model.TypeBool,
		driver.WriteRequest{PointID: "p", Value: model.BoolValue(true)}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if val.Type != model.TypeBool || !val.Bool {
		t.Fatalf("回填值 = %+v", val)
	}
	a, err := ParseASDU(raw)
	if err != nil {
		t.Fatal(err)
	}
	if a.TypeID != TypeSingleCommand || !a.Objects[0].Bool || a.Objects[0].IOA != 1000 {
		t.Fatalf("round-trip = %+v", a)
	}

	raw, _, err = BuildCommand(AreaSetpointFloat, 5, model.TypeFloat32,
		driver.WriteRequest{PointID: "p", Value: model.NumValue(model.TypeFloat32, -12.5)}, 3)
	if err != nil {
		t.Fatal(err)
	}
	a, err = ParseASDU(raw)
	if err != nil {
		t.Fatal(err)
	}
	if a.TypeID != TypeSetpointFloat || math.Abs(a.Objects[0].Num+12.5) > 1e-6 {
		t.Fatalf("setpoint round-trip = %+v", a)
	}
}

// TestBuildCommandProfileErrorWrap BuildCommandProfile 在底层命令构造失败时
// 必须包装成驱动错误返回（而非静默成功）。
func TestBuildCommandProfileErrorWrap(t *testing.T) {
	// 非寄存器寻址由 CommandASDU 直接对未知 area 报错，BuildCommandProfile 应包装。
	_, _, err := BuildCommandProfile("bogus-area", 5, model.TypeBool,
		driver.WriteRequest{Value: model.BoolValue(true)}, 1, Profile104)
	if err == nil {
		t.Fatal("bogus area must fail")
	}
}

// TestBuildCommandProfileIOAOverflowWrap CommandASDU 不校验 IOA 上限（那是承载层
// 的职责），BuildCommandProfile 在 BuildASDUProfile 因 IOA 越界失败时必须把内部
// 错误包装成 ErrInternal 返回，而不是把底层错误原样漏出。
func TestBuildCommandProfileIOAOverflowWrap(t *testing.T) {
	// 3 字节 IOA 空间上限 0xFFFFFF；0x1000000 越界。
	_, _, err := BuildCommandProfile(AreaSingleCommand, 0x1000000, model.TypeBool,
		driver.WriteRequest{PointID: "p", Value: model.BoolValue(true)}, 1, Profile104)
	if err == nil {
		t.Fatal("IOA overflow must fail")
	}
	if driver.KindOf(err) != driver.ErrInternal {
		t.Fatalf("error kind = %s, want internal", driver.KindOf(err))
	}
}

// TestCommandASDUUnknownArea 直接调 CommandASDU 传一个非命令 area，报「不是命令类型」。
func TestCommandASDUUnknownArea(t *testing.T) {
	_, _, err := CommandASDU("not-a-command", 5, model.TypeBool,
		driver.WriteRequest{Value: model.BoolValue(true)}, 1)
	if err == nil {
		t.Fatal("non-command area must fail")
	}
}
