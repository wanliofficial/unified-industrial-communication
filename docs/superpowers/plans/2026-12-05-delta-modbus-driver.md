# 台达 Delta Modbus 驱动实现计划（R1 缺口）

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 为台达 Delta PLC 增加一个复用现有 Modbus 主站栈的「驱动 profile」（`internal/driver/delta`）+ 内置从站 + 自检 CLI，把 README 品牌支持表里的台达从 ❌ 改为 ✅。

**Architecture:** Delta DVP/AS/AH 系列的串口（Modbus RTU/ASCII）与网口（Modbus TCP，端口 502）都是**标准 Modbus**，因此 Delta 驱动**不新写任何 codec**。本仓库的 Modbus 主站按传输/分帧拆成**三个**驱动：`modbus-tcp`（`modbus.New()`）、`modbus-rtu`（`modbus.NewRTU()`）、`modbus-ascii`（`modbus.NewASCII()`）——`modbus.Driver.Open` 对 `serial` 直接返回 unsupported，串口必须走 RTU/ASCII 驱动。所以 `delta.Driver.Open` 的职责是**按 `Channel.Transport.Kind`（tcp/serial）与串口编码（ASCII 默认 / RTU 可选）挑一个内层 Modbus 驱动**，并在读/写前把每个点位的「Delta 软元件区名」（d/r/m/s/y/t/c/x/...）翻译成 Modbus 四区名（holding/input/coil/discrete），然后委托内层 `driver.Conn` 完成真正的帧编解码与事务。Delta 特有的三件事——出厂串口参数、区名映射、X/Y 八进制语义——都在这一层处理，不触碰 modbus 实现。

**Tech Stack:** Go 标准库（零 CGO、零第三方依赖）、既有 `internal/codec/modbus`、`internal/driver/modbus`（tcp/rtu/ascii）、`internal/model`、`internal/sim/modbus`。

**设计依据：** `docs/04-decisions/0007-delta-modbus-driver.md`（ADR-0007）。

---

## 关键事实（已核对源码，非假设）

| 事实 | 来源 | 对本计划的影响 |
|---|---|---|
| `modbus.Driver.Open` 对 `Kind:"serial"` 返回 `ErrUnsupported`（「serial transport requires driver modbus-rtu」） | `internal/driver/modbus/driver.go:188-192` | Delta 串口必须 dispatch 到 `NewRTU()`/`NewASCII()`，不能只 `New()` |
| 三个内层驱动：`modbus-tcp`/`modbus-rtu`/`modbus-ascii`，共享 `conn`+`codec` | `driver.go:68`、`rtu.go:34`、`ascii.go:35` | 用内层驱动的 `Meta().ID` 做 dispatch 断言 |
| 内层 `parseOptions` 只读 `cfg.Device.Labels["options"]` | `driver.go:139-177` | 用 `cfg.Device.Labels["encoding"]`（ascii/rtu）选串口编码，**不与 options 冲突** |
| codec 用 `mbcodec.IsCoilArea`/`IsHoldingArea` 按 `Address.Area` 选 FC，接受 `holding/input/coil/discrete` | `codec/modbus/modbus.go:59-65` | 翻译后的区名必须精确是这四个 |
| `model.MappingArea` 常量：`MappingHolding/Input/Coil/Discrete` | `internal/model/model.go:1130-1152` | 映射表返回这些值 |
| `sim/modbus.Server` 有 `holding/input/coils/discrete` 四个底层数组，但**只有** `SetHolding/Holding/SetCoil`，**缺** `SetDiscrete` | `internal/sim/modbus/server.go:17-27,79-106` | 需补 `SetDiscrete`/`Discrete` 方法（非破坏） |
| `sim` 的 FC2 读 `s.discrete` | `server.go:191-192` | 补的方法要写同一个数组 |
| `driver.Register` 重复 ID 返回 `"driver %q: already registered"` | `internal/driver/driver.go:400-405` | 测试断言用 `driver.Get` 更稳，避免依赖错误串 |
| 现有回环测试用**真实 TCP** 连 `sim/modbus`（`openConn`→`s.Addr()`） | `driver_test.go:114-131` | Delta 回环同样用真实 TCP，无需注入 dialer |

**地址翻译 = 只改 `Area`，Offset/Bit/Length 透传。** Delta 各区的 Modbus 索引与「十进制点序」一一对应（D0→holding 0、M0→coil 0、X0→discrete 0……），offset 不需要数值转换。X/Y 的「八进制」只影响**人类如何命名**该点（Delta 手册里 X10 是第 9 个点 = 十进制 offset 8），平台统一用十进制点序，故 offset 透传，另用 `OctalLabel` 给 CLI 显示对照提示。这与 ADR-0007 §3.3 的「点表按十进制书写」一致。

---

## 文件结构

| 文件 | 职责 | 新建/改 |
|---|---|---|
| `internal/sim/modbus/server.go` | 补 `SetDiscrete`/`Discrete` 方法 | 改 |
| `internal/sim/modbus/server_test.go` | 补离散输入 setter/getter 测试 | 改 |
| `internal/driver/delta/area.go` | Delta 区名 ↔ Modbus 四区映射表 + `Lookup`/`Keys`/`OctalLabel` | 新建 |
| `internal/driver/delta/area_test.go` | 映射表 + 未知区拒绝 + 八进制标签测试 | 新建 |
| `internal/driver/delta/driver.go` | `delta.Driver`（按传输 dispatch 内层驱动）/`delta.Conn`（地址翻译委托） | 新建 |
| `internal/driver/delta/driver_test.go` | Meta + dispatch 选择 + 地址翻译 + 未知区拒绝测试 | 新建 |
| `internal/sim/delta/server.go` | 内置 Delta 从站（复用 modbus slave） | 新建 |
| `internal/sim/delta/server_test.go` | 端到端回环（真实 TCP 读各 Delta 区） | 新建 |
| `cmd/uic/deltaread.go` | `uic deltaread` 自检 CLI | 新建 |
| `cmd/uic/main.go` | 注册 `deltareadCmd` 到 commands 表 + usage | 改 |
| `internal/runtime/runtime.go` | `RegisterBuiltins` 加 `deltadrv.New()` | 改 |
| `README.md` | 品牌表台达行 ❌→✅ | 改 |
| `CHANGELOG.md` | 记录 R1 落地 | 改 |

---

## Task 0: 补 `sim/modbus` 的离散输入读写

**Files:**
- Modify: `internal/sim/modbus/server.go`
- Modify: `internal/sim/modbus/server_test.go`

sim 的底层数组 `discrete []bool` 已存在、FC2 已读它，只差 setter/getter。

- [ ] **Step 1: 加失败测试**

在 `internal/sim/modbus/server_test.go` 末尾追加（包名以文件实际为准，通常是 `package modbus`）：

```go
// TestSetDiscrete 验证离散输入 setter/getter 写读同一数组（FC2 的数据源）。
func TestSetDiscrete(t *testing.T) {
	s, err := NewServer("127.0.0.1:0", 16)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer s.Close()
	s.SetDiscrete(8, true)
	if !s.Discrete(8) {
		t.Fatal("Discrete(8) = false, want true")
	}
	if s.Discrete(7) {
		t.Fatal("Discrete(7) = true, want false")
	}
	s.SetDiscrete(8, false)
	if s.Discrete(8) {
		t.Fatal("Discrete(8) = true after clear, want false")
	}
}
```

- [ ] **Step 2: 运行确认失败**

```bash
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
go test ./internal/sim/modbus/ -run TestSetDiscrete -v
```
Expected: FAIL（`SetDiscrete`/`Discrete` 未定义）。

- [ ] **Step 3: 实现**

在 `internal/sim/modbus/server.go` 的 `SetCoil` 之后（约 line 106 后）加：

```go
// SetDiscrete 预置离散输入（FC2 的数据源）。
func (s *Server) SetDiscrete(offset int, v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if offset >= 0 && offset < len(s.discrete) {
		s.discrete[offset] = v
	}
}

// Discrete 读取离散输入。
func (s *Server) Discrete(offset int) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if offset < 0 || offset >= len(s.discrete) {
		return false
	}
	return s.discrete[offset]
}
```

- [ ] **Step 4: 运行确认通过**

```bash
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
go test ./internal/sim/modbus/ -run TestSetDiscrete -v
```
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
cd /home/wanli/workspace/unified-industrial-communication
git add internal/sim/modbus/server.go internal/sim/modbus/server_test.go
git commit -m "feat(sim/modbus): 补离散输入 SetDiscrete/Discrete"
```

---

## Task 1: Delta 区名 → Modbus 四区映射表

**Files:**
- Create: `internal/driver/delta/area.go`
- Test: `internal/driver/delta/area_test.go`

Delta 软元件区与 Modbus 四区对应（ADR-0007 §3.3）：

| Delta 区 | 含义 | Modbus 区 |
|---|---|---|
| `d`, `r` | 数据寄存器 / 文件寄存器 | holding |
| `m`, `s`, `y` | 内部线圈 / 辅助继电器 / 输出 | coil |
| `t`, `c` | 定时器/计数器（触点位） | coil |
| `x` | 输入 | discrete |
| `td`, `tc`, `tn`, `cn` | 定时器/计数器当前值（字） | holding |

- [ ] **Step 1: 写失败测试**

Create `internal/driver/delta/area_test.go`:

```go
package delta

import (
	"testing"

	"uic/internal/model"
)

// TestLookupWordAreas 字区 d/r 及当前值区映射到 holding。
func TestLookupWordAreas(t *testing.T) {
	cases := map[string]model.MappingArea{
		"d":  model.MappingHolding,
		"r":  model.MappingHolding,
		"td": model.MappingHolding,
		"tc": model.MappingHolding,
		"tn": model.MappingHolding,
		"cn": model.MappingHolding,
	}
	for area, want := range cases {
		got, ok := Lookup(area)
		if !ok {
			t.Fatalf("Lookup(%q) ok=false, want true", area)
		}
		if got != want {
			t.Fatalf("Lookup(%q) = %v, want %v", area, got, want)
		}
	}
}

// TestLookupBitAreas 位区映射到 coil/discrete。
func TestLookupBitAreas(t *testing.T) {
	cases := map[string]model.MappingArea{
		"m": model.MappingCoil,
		"s": model.MappingCoil,
		"y": model.MappingCoil,
		"t": model.MappingCoil,
		"c": model.MappingCoil,
		"x": model.MappingDiscrete,
	}
	for area, want := range cases {
		got, ok := Lookup(area)
		if !ok {
			t.Fatalf("Lookup(%q) ok=false", area)
		}
		if got != want {
			t.Fatalf("Lookup(%q) = %v, want %v", area, got, want)
		}
	}
}

// TestLookupNormalizesCaseAndSpace 区名不区分大小写、忽略首尾空白。
func TestLookupNormalizesCaseAndSpace(t *testing.T) {
	if _, ok := Lookup("  D "); !ok {
		t.Fatal(`Lookup("  D ") ok=false`)
	}
	if _, ok := Lookup("X"); !ok {
		t.Fatal(`Lookup("X") ok=false`)
	}
}

// TestLookupRejectsUnknown 未知/空区名必须拒绝（不能悄悄落 holding）。
func TestLookupRejectsUnknown(t *testing.T) {
	for _, a := range []string{"", "zzz", "dt"} {
		if _, ok := Lookup(a); ok {
			t.Fatalf("Lookup(%q) ok=true, want false", a)
		}
	}
}

// TestKeys 覆盖全部 12 个区，且已排序。
func TestKeys(t *testing.T) {
	keys := Keys()
	if len(keys) != 12 {
		t.Fatalf("len(Keys()) = %d, want 12: %v", len(keys), keys)
	}
	for i := 1; i < len(keys); i++ {
		if keys[i-1] >= keys[i] {
			t.Fatalf("Keys() 未排序: %v", keys)
		}
	}
}

// TestOctalLabel 只有 X/Y 输出八进制对照，其余返回空串。
func TestOctalLabel(t *testing.T) {
	if got := OctalLabel("x", 8); got != "X10" {
		t.Fatalf(`OctalLabel("x", 8) = %q, want "X10"`, got)
	}
	if got := OctalLabel("y", 7); got != "Y7" {
		t.Fatalf(`OctalLabel("y", 7) = %q, want "Y7"`, got)
	}
	if got := OctalLabel("d", 8); got != "" {
		t.Fatalf(`OctalLabel("d", 8) = %q, want ""`, got)
	}
}
```

- [ ] **Step 2: 运行确认失败**

```bash
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
go test ./internal/driver/delta/ -run 'TestLookup|TestKeys|TestOctalLabel' -v
```
Expected: FAIL（包/符号未定义）。

- [ ] **Step 3: 实现**

Create `internal/driver/delta/area.go`:

```go
// Package delta 实现台达 Delta PLC 的驱动 profile。
//
// Delta DVP/AS/AH 系列的串口（Modbus RTU/ASCII）与网口（Modbus TCP，端口
// 502）都是标准 Modbus——不新写任何帧编解码。本包只做三件 Delta 特有而
// 通用 modbus 栈不默认的事：
//
//  1. 软元件区名（d/r/m/x/y/s/t/c/...）到 Modbus 四区（holding/input/
//     coil/discrete）的映射（见 Lookup）。
//  2. 出厂串口参数（Modbus ASCII、7 数据位、偶校验），由 Meta 的 ConfigFields
//     声明；串口编码（ascii/rtu）由 Device.Labels["encoding"] 选择，默认 ascii。
//  3. X/Y 区的八进制命名提示（见 OctalLabel），仅用于 CLI 显示，不改 offset。
//
// 真正的帧编解码、事务、批读、异常分类全部委托 internal/driver/modbus 的
// tcp/rtu/ascii 三个驱动。
package delta

import (
	"sort"
	"strconv"
	"strings"

	"uic/internal/model"
)

// areaTable 把 Delta 软元件区名映射到 Modbus 四区。键一律小写。
//
// 依据 ADR-0007 §3.3 与 Delta 手册：D/R 是保持寄存器、M/S/Y/T/C 触点是
// 线圈、X 是输入离散量、TD/TC/TN/CN 是当前值字寄存器。
var areaTable = map[string]model.MappingArea{
	"d":  model.MappingHolding,  // 数据寄存器
	"r":  model.MappingHolding,  // 文件寄存器
	"m":  model.MappingCoil,     // 内部线圈
	"s":  model.MappingCoil,     // 辅助继电器
	"y":  model.MappingCoil,     // 输出
	"t":  model.MappingCoil,     // 定时器触点
	"c":  model.MappingCoil,     // 计数器触点
	"x":  model.MappingDiscrete, // 输入
	"td": model.MappingHolding,  // 定时器当前值
	"tc": model.MappingHolding,  // 定时器当前值
	"tn": model.MappingHolding,  // 定时器当前值
	"cn": model.MappingHolding,  // 计数器当前值
}

// Lookup 把 Delta 区名映射到 Modbus 四区。未知/空区名返回 ok=false。
func Lookup(area string) (model.MappingArea, bool) {
	m, ok := areaTable[strings.ToLower(strings.TrimSpace(area))]
	return m, ok
}

// Keys 返回全部 Delta 区名（小写、已排序），供 CLI/配置界面枚举。
func Keys() []string {
	out := make([]string, 0, len(areaTable))
	for k := range areaTable {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// OctalLabel 返回 X/Y 区的八进制对照标签（如 offset 8 → "X10"），其余区
// 返回空串。仅用于人类可读提示，不参与地址计算：平台统一用十进制点序，
// offset 原样作为 Modbus 索引。
func OctalLabel(area string, offset int) string {
	a := strings.ToLower(strings.TrimSpace(area))
	if a != "x" && a != "y" {
		return ""
	}
	if offset < 0 {
		return ""
	}
	return strings.ToUpper(a) + strconv.FormatInt(int64(offset), 8)
}
```

- [ ] **Step 4: 运行确认通过**

```bash
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
go test ./internal/driver/delta/ -run 'TestLookup|TestKeys|TestOctalLabel' -v
```
Expected: PASS（全部用例）。

- [ ] **Step 5: 变异体（守护映射表与八进制）**

```bash
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
cp internal/driver/delta/area.go /tmp/opencode/area.go.bak
# 变异体 1：m→coil 改成 m→holding
sed -i 's/"m":  model.MappingCoil,/"m":  model.MappingHolding,/' internal/driver/delta/area.go
go test ./internal/driver/delta/ -run TestLookupBitAreas 2>&1 | tail -3
cp /tmp/opencode/area.go.bak internal/driver/delta/area.go
# 变异体 2：未知区也返回 ok=true
sed -i 's/m, ok := areaTable\[strings.ToLower(strings.TrimSpace(area))\]/m, ok := areaTable[strings.ToLower(strings.TrimSpace(area))]; _ = ok; ok = true/' internal/driver/delta/area.go
go test ./internal/driver/delta/ -run TestLookupRejectsUnknown 2>&1 | tail -3
cp /tmp/opencode/area.go.bak internal/driver/delta/area.go
# 变异体 3：八进制用十进制格式化
sed -i 's/strconv.FormatInt(int64(offset), 8)/strconv.FormatInt(int64(offset), 10)/' internal/driver/delta/area.go
go test ./internal/driver/delta/ -run TestOctalLabel 2>&1 | tail -3
cp /tmp/opencode/area.go.bak internal/driver/delta/area.go
go test ./internal/driver/delta/ -run 'TestLookup|TestKeys|TestOctalLabel' 2>&1 | tail -2
```
Expected：三个变异体各自变红，还原后复绿。

- [ ] **Step 6: 提交**

```bash
cd /home/wanli/workspace/unified-industrial-communication
git add internal/driver/delta/area.go internal/driver/delta/area_test.go
git commit -m "feat(delta): Delta 软元件区到 Modbus 四区的映射表"
```

---

## Task 2: delta.Driver / delta.Conn（按传输 dispatch + 地址翻译）

**Files:**
- Create: `internal/driver/delta/driver.go`
- Test: `internal/driver/delta/driver_test.go`

`delta.Driver.Open` 依 `Channel.Transport.Kind` 挑内层 Modbus 驱动，`delta.Conn` 在读/写前把点位 `Address.Area` 翻译成 Modbus 四区名再委托。

- [ ] **Step 1: 写失败测试**

Create `internal/driver/delta/driver_test.go`:

```go
package delta

import (
	"context"
	"testing"

	mbdrv "uic/internal/driver/modbus"
	"uic/internal/driver"
	"uic/internal/model"
)

// TestMeta 声明 Delta 是 Modbus 主站，支持读写/批读/位访问，不支持订阅/浏览/发现。
func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "delta" {
		t.Fatalf("Meta.ID = %q, want delta", m.ID)
	}
	if m.SDKVersion != driver.SDKVersion {
		t.Fatalf("SDKVersion = %q, want %q", m.SDKVersion, driver.SDKVersion)
	}
	if len(m.Roles) != 1 || m.Roles[0] != driver.RoleMaster {
		t.Fatalf("Roles = %v, want [master]", m.Roles)
	}
	wantTr := map[string]bool{"tcp": false, "serial": false}
	for _, tr := range m.Transports {
		if _, ok := wantTr[tr]; ok {
			wantTr[tr] = true
		}
	}
	for tr, seen := range wantTr {
		if !seen {
			t.Fatalf("Transports 缺 %q: %v", tr, m.Transports)
		}
	}
	if !m.Accepts(model.AddressRegister) {
		t.Fatal("AddressKinds 必须含 register")
	}
	c := m.Capabilities
	if c.Read != driver.CapSupported || c.Write != driver.CapSupported ||
		c.MultiRead != driver.CapSupported || c.BitAccess != driver.CapSupported {
		t.Fatalf("Capabilities = %+v, want Read/Write/MultiRead/BitAccess supported", c)
	}
	if c.Subscribe != driver.CapUnsupported || c.Browse != driver.CapUnsupported ||
		c.Discovery != driver.CapUnsupported || c.StructTypes != driver.CapUnsupported {
		t.Fatalf("Capabilities = %+v, want Subscribe/Browse/Discovery/StructTypes unsupported", c)
	}
}

// TestOpenInnerSelectsDriver 按传输与串口编码挑内层驱动。
func TestOpenInnerSelectsDriver(t *testing.T) {
	d := New()
	cases := []struct {
		name string
		cfg  driver.OpenConfig
		want string
	}{
		{"tcp", driver.OpenConfig{Channel: model.Channel{Transport: model.Transport{Kind: "tcp", Address: "x:502"}}}, "modbus-tcp"},
		{"serial-default-ascii", driver.OpenConfig{Channel: model.Channel{Transport: model.Transport{Kind: "serial"}}}, "modbus-ascii"},
		{"serial-ascii", driver.OpenConfig{Channel: model.Channel{Transport: model.Transport{Kind: "serial"}}, Device: model.Device{Labels: map[string]string{"encoding": "ascii"}}}, "modbus-ascii"},
		{"serial-rtu", driver.OpenConfig{Channel: model.Channel{Transport: model.Transport{Kind: "serial"}}, Device: model.Device{Labels: map[string]string{"encoding": "rtu"}}}, "modbus-rtu"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inner, err := d.openInner(tc.cfg)
			if err != nil {
				t.Fatalf("openInner: %v", err)
			}
			if got := inner.Meta().ID; got != tc.want {
				t.Fatalf("inner = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestOpenInnerRejects 未知编码与未知传输必须报错。
func TestOpenInnerRejects(t *testing.T) {
	d := New()
	if _, err := d.openInner(driver.OpenConfig{Channel: model.Channel{Transport: model.Transport{Kind: "serial"}}, Device: model.Device{Labels: map[string]string{"encoding": "utf8"}}}); err == nil {
		t.Fatal("未知 encoding 应报错")
	}
	if _, err := d.openInner(driver.OpenConfig{Channel: model.Channel{Transport: model.Transport{Kind: "udp"}}}); err == nil {
		t.Fatal("未知 transport 应报错")
	}
}

// TestSpanTranslate 把 Delta 区名换成 Modbus 区名，offset/bit/length 原样透传。
func TestSpanTranslate(t *testing.T) {
	in := []driver.ReadSpan{{ID: "s1", Points: []driver.PointRef{
		{ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 1, Bit: -1}, DataType: model.TypeUint16},
		{ID: "m3", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 3, Length: 1, Bit: -1}, DataType: model.TypeBool},
		{ID: "x8", Address: model.Address{Kind: model.AddressRegister, Area: "x", Offset: 8, Length: 1, Bit: -1}, DataType: model.TypeBool},
	}}}
	out, err := spanTranslate(in)
	if err != nil {
		t.Fatalf("spanTranslate: %v", err)
	}
	areas := []string{"holding", "coil", "discrete"}
	offs := []int{0, 3, 8}
	for i, p := range out[0].Points {
		if p.Address.Area != areas[i] {
			t.Fatalf("point %d area = %q, want %q", i, p.Address.Area, areas[i])
		}
		if p.Address.Offset != offs[i] {
			t.Fatalf("point %d offset = %d, want %d（透传）", i, p.Address.Offset, offs[i])
		}
	}
}

// TestSpanTranslateRejectsUnknown 未知区名必须在翻译期报错。
func TestSpanTranslateRejectsUnknown(t *testing.T) {
	in := []driver.ReadSpan{{ID: "s1", Points: []driver.PointRef{
		{ID: "z0", Address: model.Address{Kind: model.AddressRegister, Area: "zzz"}},
	}}}
	if _, err := spanTranslate(in); err == nil {
		t.Fatal("未知区名应报错")
	}
}

// TestReqTranslate 写入请求的区名同样翻译，未知区报错。
func TestReqTranslate(t *testing.T) {
	out, err := reqTranslate([]driver.WriteRequest{{PointID: "w", Address: model.Address{Kind: model.AddressRegister, Area: "s", Offset: 5}, Value: model.BoolValue(true)}})
	if err != nil {
		t.Fatalf("reqTranslate: %v", err)
	}
	if out[0].Address.Area != "coil" {
		t.Fatalf("area = %q, want coil", out[0].Address.Area)
	}
	if _, err := reqTranslate([]driver.WriteRequest{{PointID: "w", Address: model.Address{Kind: model.AddressRegister, Area: "zzz"}}}); err == nil {
		t.Fatal("未知区名应报错")
	}
}

// 确保 mbdrv 导入被使用（真实回环在 sim/delta 测试里）。
var _ = mbdrv.New
var _ = context.Background
```

- [ ] **Step 2: 运行确认失败**

```bash
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
go test ./internal/driver/delta/ -run 'TestMeta|TestOpenInner|TestSpanTranslate|TestReqTranslate' -v
```
Expected: FAIL（`New`/`openInner`/`spanTranslate`/`reqTranslate` 未定义）。

- [ ] **Step 3: 实现**

Create `internal/driver/delta/driver.go`:

```go
// delta 驱动：Delta Modbus 主站 profile。见包注释（area.go）。
package delta

import (
	"context"
	"fmt"
	"strings"

	mbdrv "uic/internal/driver/modbus"
	"uic/internal/driver"
	"uic/internal/model"
)

// Driver 是台达 Delta Modbus 主站驱动。
//
// 它本身不做 I/O，只按传输挑一个内层 Modbus 驱动（tcp/rtu/ascii），并在
// 委托前翻译地址区名。
type Driver struct {
	dial   mbdrv.Dialer
	serial mbdrv.SerialOpener
}

// New 返回使用真实 TCP 与真实串口的 Delta 驱动。
func New() *Driver { return &Driver{} }

// NewWithDialer 返回 TCP 链路可注入的驱动（测试用）。
func NewWithDialer(d mbdrv.Dialer) *Driver { return &Driver{dial: d} }

// NewWithSerial 返回串口可注入的驱动（测试用）。
func NewWithSerial(o mbdrv.SerialOpener) *Driver { return &Driver{serial: o} }

// Meta 声明能力。Delta 与 Modbus 一样不支持订阅、浏览与设备发现。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "delta",
		Name:         "台达 Delta（DVP/AS/AH，Modbus RTU/ASCII/TCP）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp", "serial"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read:        driver.CapSupported,
			Write:       driver.CapSupported,
			Subscribe:   driver.CapUnsupported,
			Browse:      driver.CapUnsupported,
			Discovery:   driver.CapUnsupported,
			MultiRead:   driver.CapSupported,
			BitAccess:   driver.CapSupported,
			StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "TCP 地址", Type: "string", Scope: "channel",
				Placeholder: "192.168.1.10:502", Help: "Delta 网口作 Modbus TCP Server，默认端口 502"},
			{Name: "transport.port", Label: "串口", Type: "string", Scope: "channel",
				Placeholder: "/dev/ttyUSB0", Help: "Delta 串口出厂为 Modbus ASCII，7 数据位、偶校验"},
			{Name: "transport.baud", Label: "波特率", Type: "int", Default: 9600, Scope: "channel"},
			{Name: "transport.dataBits", Label: "数据位", Type: "int", Default: 7, Scope: "channel",
				Help: "Delta DVP 串口出厂 7 数据位；RTU 视设备可调 8"},
			{Name: "transport.parity", Label: "校验", Type: "enum", Default: "even", Scope: "channel",
				Enum: []string{"none", "even", "odd"}, Help: "Delta 串口出厂偶校验"},
			{Name: "transport.stopBits", Label: "停止位", Type: "int", Default: 1, Scope: "channel"},
			{Name: "labels.encoding", Label: "串口编码", Type: "enum", Default: "ascii", Scope: "device",
				Enum: []string{"ascii", "rtu"}, Help: "串口分帧：ascii（出厂默认）或 rtu；TCP 忽略此项"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "区", Type: "enum", Required: true,
				Enum: []string{"d", "r", "m", "s", "y", "t", "c", "x", "td", "tc", "tn", "cn"}, Scope: "point",
				Help: "Delta 软元件区；X/Y 用八进制命名，offset 仍按十进制点序填写"},
			{Name: "address.offset", Label: "偏移", Type: "int", Required: true, Scope: "point"},
			{Name: "address.bit", Label: "位", Type: "int", Default: -1, Scope: "point"},
		},
		Description: "台达 Delta Modbus 主站（TCP/RTU/ASCII），软元件区映射到 Modbus 四区，支持 FC1/2/3/4/5/6/15/16",
	}
}

// openInner 按传输类型与串口编码挑一个内层 Modbus 驱动。
func (d *Driver) openInner(cfg driver.OpenConfig) (driver.Driver, error) {
	t := cfg.Channel.Transport
	switch t.Kind {
	case "tcp":
		if d.dial != nil {
			return mbdrv.NewWithDialer(d.dial), nil
		}
		return mbdrv.New(), nil
	case "serial":
		enc := strings.ToLower(strings.TrimSpace(cfg.Device.Labels["encoding"]))
		switch enc {
		case "", "ascii":
			if d.serial != nil {
				return mbdrv.NewASCIIWithSerial(d.serial), nil
			}
			return mbdrv.NewASCII(), nil
		case "rtu":
			if d.serial != nil {
				return mbdrv.NewRTUWithSerial(d.serial), nil
			}
			return mbdrv.NewRTU(), nil
		default:
			return nil, fmt.Errorf("delta: 未知串口编码 encoding=%q（支持 ascii|rtu）", enc)
		}
	default:
		return nil, fmt.Errorf("delta: 不支持的传输 %q（支持 tcp|serial）", t.Kind)
	}
}

// Open 挑内层驱动并建立连接。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	inner, err := d.openInner(cfg)
	if err != nil {
		return nil, err
	}
	c, err := inner.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Conn{inner: c}, nil
}

// Conn 包装一个内层 Modbus 连接，在读/写前翻译 Delta 区名。
type Conn struct {
	inner driver.Conn
}

// Probe 透传。
func (c *Conn) Probe(ctx context.Context) error { return c.inner.Probe(ctx) }

// Read 翻译地址后委托。
func (c *Conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	translated, err := spanTranslate(spans)
	if err != nil {
		return nil, err
	}
	return c.inner.Read(ctx, translated)
}

// Write 翻译地址后委托。
func (c *Conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	translated, err := reqTranslate(reqs)
	if err != nil {
		return nil, err
	}
	return c.inner.Write(ctx, translated)
}

// Close 透传。
func (c *Conn) Close() error { return c.inner.Close() }

// spanTranslate 把一批 span 里每个点位的 Delta 区名换成 Modbus 区名；未知区报错。
func spanTranslate(spans []driver.ReadSpan) ([]driver.ReadSpan, error) {
	out := make([]driver.ReadSpan, len(spans))
	for i, s := range spans {
		pts := make([]driver.PointRef, len(s.Points))
		for j, p := range s.Points {
			m, ok := Lookup(p.Address.Area)
			if !ok {
				return nil, fmt.Errorf("delta: 未知区名 %q（点位 %s）", p.Address.Area, p.ID)
			}
			np := p
			np.Address.Area = string(m)
			pts[j] = np
		}
		out[i] = driver.ReadSpan{ID: s.ID, Points: pts}
	}
	return out, nil
}

// reqTranslate 把写入请求的 Delta 区名换成 Modbus 区名；未知区报错。
func reqTranslate(reqs []driver.WriteRequest) ([]driver.WriteRequest, error) {
	out := make([]driver.WriteRequest, len(reqs))
	for i, r := range reqs {
		m, ok := Lookup(r.Address.Area)
		if !ok {
			return nil, fmt.Errorf("delta: 未知区名 %q（点位 %s）", r.Address.Area, r.PointID)
		}
		nr := r
		nr.Address.Area = string(m)
		out[i] = nr
	}
	return out, nil
}
```

- [ ] **Step 4: 运行确认通过**

```bash
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
go test ./internal/driver/delta/ -v
```
Expected: PASS（全部用例）。

- [ ] **Step 5: 变异体（守护 dispatch 与翻译）**

```bash
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
cp internal/driver/delta/driver.go /tmp/opencode/driver.go.bak
# 变异体 1：串口一律 RTU（默认 ascii 失效）
sed -i 's/return mbdrv.NewASCII(), nil/return mbdrv.NewRTU(), nil/' internal/driver/delta/driver.go
go test ./internal/driver/delta/ -run TestOpenInnerSelectsDriver 2>&1 | tail -3
cp /tmp/opencode/driver.go.bak internal/driver/delta/driver.go
# 变异体 2：翻译时不改区名（Area 原样）
sed -i 's/np.Address.Area = string(m)/_ = m/' internal/driver/delta/driver.go
go test ./internal/driver/delta/ -run TestSpanTranslate 2>&1 | tail -3
cp /tmp/opencode/driver.go.bak internal/driver/delta/driver.go
go test ./internal/driver/delta/ 2>&1 | tail -2
```
Expected：两个变异体各自变红，还原后复绿。

- [ ] **Step 6: 提交**

```bash
cd /home/wanli/workspace/unified-industrial-communication
git add internal/driver/delta/driver.go internal/driver/delta/driver_test.go
git commit -m "feat(delta): Delta 主站驱动（按传输 dispatch + 地址翻译）"
```

---

## Task 3: 内置 Delta 从站 + 端到端回环

**Files:**
- Create: `internal/sim/delta/server.go`
- Test: `internal/sim/delta/server_test.go`

`internal/sim/delta` 复用 `internal/sim/modbus` 的标准从站，提供 Delta 语义的预置辅助。主站经**真实 TCP** 连它，读 Delta 地址 == 读标准 Modbus 从站。

- [ ] **Step 1: 写失败测试（真实 TCP 回环）**

Create `internal/sim/delta/server_test.go`:

```go
package delta_test

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	deltadrv "uic/internal/driver/delta"
	"uic/internal/model"
	deltasim "uic/internal/sim/delta"
)

// TestDeltaRoundTrip 从站预置，Delta 主站按 Delta 区名读回各 Modbus 区。
func TestDeltaRoundTrip(t *testing.T) {
	srv, err := deltasim.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("delta sim: %v", err)
	}
	defer srv.Close()

	srv.SetHolding(0, 0x1234) // D0
	srv.SetCoil(3, true)      // M3
	srv.SetDiscrete(8, true)  // X10（八进制）→ 十进制 offset 8

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	c, err := deltadrv.New().Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "delta",
			Transport: model.Transport{Kind: "tcp", Address: srv.Addr()}},
		Device: model.Device{ID: "dev", ChannelID: "ch", UnitID: 1, Enabled: true},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	got, err := c.Read(ctx, []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "d0", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: 0, Length: 1, Bit: -1}, DataType: model.TypeUint16, Length: 1},
		{ID: "m3", Address: model.Address{Kind: model.AddressRegister, Area: "m", Offset: 3, Length: 1, Bit: -1}, DataType: model.TypeBool, Length: 1},
		{ID: "x8", Address: model.Address{Kind: model.AddressRegister, Area: "x", Offset: 8, Length: 1, Bit: -1}, DataType: model.TypeBool, Length: 1},
	}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	byID := map[string]driver.RawSample{}
	for _, s := range got {
		byID[s.PointID] = s
	}
	if v := byID["d0"].Value.Num; v != 0x1234 {
		t.Fatalf("D0 = %#x, want 0x1234", uint32(v))
	}
	if !byID["m3"].Value.Bool {
		t.Fatal("M3 = false, want true")
	}
	if !byID["x8"].Value.Bool {
		t.Fatal("X10(offset 8) = false, want true")
	}
}
```

- [ ] **Step 2: 运行确认失败**

```bash
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
go test ./internal/sim/delta/ -v
```
Expected: FAIL（`deltasim.NewServer` 未定义）。

- [ ] **Step 3: 实现**

Create `internal/sim/delta/server.go`:

```go
// Package delta 的内置从站：复用标准 Modbus TCP 从站，提供 Delta 语义的
// 预置辅助。
//
// Delta 各软元件区在 Modbus 从站侧就是标准 holding/coil/discrete/input 区，
// 因此本包不做任何地址翻译——它只是 modbus 从站的一层薄封装，让调用方用
// 「Delta 概念」预置值，而不必关心 Modbus 区名。
package delta

import (
	mbsim "uic/internal/sim/modbus"
)

// Server 是内置 Delta 从站（底层为 Modbus TCP 从站）。
type Server struct{ inner *mbsim.Server }

// NewServer 在 addr 上起从站（"127.0.0.1:0" 自动分配端口）。
func NewServer(addr string) (*Server, error) {
	s, err := mbsim.NewServer(addr, 256)
	if err != nil {
		return nil, err
	}
	return &Server{inner: s}, nil
}

// Addr 返回监听地址。
func (s *Server) Addr() string { return s.inner.Addr() }

// Close 关闭从站。
func (s *Server) Close() error { return s.inner.Close() }

// SetHolding 预置保持寄存器（Delta D/R/TD/TC/TN/CN）。
func (s *Server) SetHolding(offset int, values ...uint16) { s.inner.SetHolding(offset, values...) }

// Holding 读回保持寄存器。
func (s *Server) Holding(offset int) uint16 { return s.inner.Holding(offset) }

// SetCoil 预置线圈（Delta M/S/Y/T/C 触点）。
func (s *Server) SetCoil(offset int, v bool) { s.inner.SetCoil(offset, v) }

// SetDiscrete 预置离散输入（Delta X 区）。
func (s *Server) SetDiscrete(offset int, v bool) { s.inner.SetDiscrete(offset, v) }
```

- [ ] **Step 4: 运行确认通过**

```bash
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
go test ./internal/sim/delta/ -v
```
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
cd /home/wanli/workspace/unified-industrial-communication
git add internal/sim/delta/
git commit -m "feat(delta): 内置 Delta 从站（复用 modbus slave）"
```

---

## Task 4: 自检 CLI `uic deltaread`

**Files:**
- Create: `cmd/uic/deltaread.go`
- Modify: `cmd/uic/main.go`

- [ ] **Step 1: 先看命令表测试的断言方式**

```bash
cd /home/wanli/workspace/unified-industrial-communication
grep -rn "commands\[" cmd/uic/*_test.go | head
grep -rn "func Test.*Command" cmd/uic/*_test.go | head
```
记录现有「usage 宣传的子命令都在 commands 表」测试名，Step 4 用同款断言。

- [ ] **Step 2: 注册命令 + usage（先让测试失败）**

在 `cmd/uic/main.go` 的 `commands` map 里（`"mewtocolread":  mewtocolreadCmd,` 附近）加：

```go
	"deltaread":     deltareadCmd,
```

在 `usageText` 里 `uic mewtocolread` 那行上方加一行：

```
  uic deltaread -addr 127.0.0.1:1502 -area d -offset 0 -qty 2
```

- [ ] **Step 3: 运行确认失败**

```bash
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
go build ./cmd/uic/ 2>&1 | head
```
Expected: FAIL（`deltareadCmd` 未定义）。

- [ ] **Step 4: 实现**

Create `cmd/uic/deltaread.go`:

```go
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	deltadrv "uic/internal/driver/delta"
	"uic/internal/driver"
	"uic/internal/model"
)

// uic deltaread 是台达 Delta Modbus 主站自检命令。
//
// Delta 的失败模式集中在几处、都不报错只表现为「读不到」：
//   - 串口参数不对（出厂 Modbus ASCII / 7 数据位 / 偶校验）；
//   - 区名写错（d 与 td 不同区，dt 根本不存在）；
//   - 网口被当成串口透传（RTU-over-TCP ≠ Modbus TCP/MBAP）。
//
// 本命令把区名、偏移、数量摊开，连 Delta 从站或真实设备读一次并打印。X/Y
// 额外打八进制对照（如 offset 8 = X10），这是进制混排时最需要对照的东西。
//
// 边界：单次读、单台设备、不做周期轮询；串口编码用 -encoding ascii|rtu。
func deltareadCmd(args []string) {
	fs := flag.NewFlagSet("deltaread", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:1502", "Delta 地址 host:port（Modbus TCP）")
	area := fs.String("area", "d", "区名："+strings.Join(deltadrv.Keys(), "/"))
	offset := fs.Int("offset", 0, "起始偏移（十进制点序）")
	qty := fs.Int("qty", 1, "读取数量")
	bit := fs.Int("bit", -1, "寄存器位（-1 表示整字）")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	asJSON := fs.Bool("json", false, "以 JSON 行输出")
	fs.Parse(args)

	areaLower := strings.ToLower(strings.TrimSpace(*area))
	ma, ok := deltadrv.Lookup(areaLower)
	if !ok {
		fmt.Fprintf(os.Stderr, "未知区名 %q（支持：%s）\n", areaLower, strings.Join(deltadrv.Keys(), ", "))
		os.Exit(2)
	}
	if *qty < 1 {
		fmt.Fprintln(os.Stderr, "-qty 必须 >= 1")
		os.Exit(2)
	}

	ch := model.Channel{
		ID: "ch-delta", Protocol: "delta",
		Transport: model.Transport{Kind: "tcp", Address: *addr},
		Timeout:   model.Duration(*timeout),
	}
	dev := model.Device{
		ID: "selfcheck", ChannelID: ch.ID, UnitID: 1, Enabled: true,
		Interval: model.Duration(time.Second), Timeout: model.Duration(*timeout),
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout*3)
	defer cancel()

	c, err := deltadrv.New().Open(ctx, driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		fmt.Fprintln(os.Stderr, "  排查：网口是否 Modbus TCP（不是 RTU 透传）→ 地址/端口 502 → 站号")
		os.Exit(1)
	}
	defer c.Close()

	dt := model.TypeUint16
	if ma.IsBits() {
		dt = model.TypeBool
	}
	pts := make([]driver.PointRef, *qty)
	offsets := make(map[string]int, *qty)
	for i := 0; i < *qty; i++ {
		id := fmt.Sprintf("%s%d", areaLower, *offset+i)
		offsets[id] = *offset + i
		pts[i] = driver.PointRef{
			ID: id,
			Address: model.Address{Kind: model.AddressRegister, Area: areaLower,
				Offset: *offset + i, Length: 1, Bit: *bit},
			DataType: dt, Length: 1,
		}
	}
	got, err := c.Read(ctx, []driver.ReadSpan{{ID: "selfcheck", Points: pts}})
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取失败: %v\n", err)
		os.Exit(1)
	}
	for _, s := range got {
		if s.Err != nil {
			fmt.Fprintf(os.Stderr, "  %s: ERR %v\n", s.PointID, s.Err)
			continue
		}
		off := offsets[s.PointID]
		label := areaLower + strconv.Itoa(off)
		if oct := deltadrv.OctalLabel(areaLower, off); oct != "" {
			label = oct
		}
		if *asJSON {
			fmt.Printf("{\"point\":%q,\"area\":%q,\"label\":%q,\"value\":%v}\n",
				s.PointID, ma, label, s.Value.Num)
			continue
		}
		fmt.Printf("  %-10s %-6s = %v\n", s.PointID, label, s.Value.Num)
	}
}
```

- [ ] **Step 5: 运行确认通过**

```bash
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
go build ./cmd/uic/ && echo BUILD_OK
go test ./cmd/uic/ -run . -count=1 2>&1 | tail -5
```
Expected: BUILD_OK + 命令表测试通过。

- [ ] **Step 6: 提交**

```bash
cd /home/wanli/workspace/unified-industrial-communication
git add cmd/uic/deltaread.go cmd/uic/main.go
git commit -m "feat(delta): uic deltaread 自检 CLI"
```

---

## Task 5: 注册到 runtime + README/CHANGELOG 收尾

**Files:**
- Modify: `internal/runtime/runtime.go`
- Modify: `README.md`
- Modify: `CHANGELOG.md`

- [ ] **Step 1: 注册 delta 驱动**

`internal/runtime/runtime.go` 顶部 import 块加（与现有 `*drv` 同组，按 gofmt 排序）：

```go
	deltadrv "uic/internal/driver/delta"
```

`RegisterBuiltins` 的驱动切片里（`toledodrv.New(),` 之后）加：

```go
			deltadrv.New(),
```

- [ ] **Step 2: 写注册冒烟测试**

在 `internal/runtime/` 新增 `delta_register_test.go`：

```go
package runtime

import (
	"testing"

	"uic/internal/driver"
)

// TestRegisterBuiltinsDelta 注册后能按 ID 取到 delta 驱动。
func TestRegisterBuiltinsDelta(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("delta")
	if !ok {
		t.Fatal("driver.Get(\"delta\") 未注册")
	}
	if d.Meta().ID != "delta" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
}
```

- [ ] **Step 3: 运行确认通过**

```bash
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
go test ./internal/runtime/ -run TestRegisterBuiltinsDelta -v
```
Expected: PASS。

- [ ] **Step 4: 更新 README 品牌表**

把 README「设备品牌与协议支持现状」里**台达**行的 `❌` 改为 `✅`，驱动列填 `Delta（DVP/AS/AH，Modbus RTU/ASCII/TCP）`（与同表其他行格式一致）。若表格有「备注」列，注明「复用 Modbus 主站，软元件区映射到 Modbus 四区」。

- [ ] **Step 5: 更新 CHANGELOG**

在 `CHANGELOG.md` 的 `### Added` 下加：

```
- **台达 Delta Modbus 驱动（R1 缺口）**：复用现有 internal/codec/modbus 不新写
  codec；delta.Driver 按传输 dispatch 到 modbus-tcp/rtu/ascii，只做三件 Delta
  特有而通用栈不默认的事——软元件区名到 Modbus 四区的映射、X/Y 八进制命名提示、
  出厂 7 数据位/偶校验默认参数；内置 Delta 从站 + uic deltaread 自检 CLI。
  刻意不做 EtherNet/IP/CANopen/DeviceNet。ADR-0007。
```

- [ ] **Step 6: 收尾仪式**

```bash
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
CGO_ENABLED=0 go build ./... && echo BUILD_OK
CGO_ENABLED=0 go vet ./... && echo VET_OK
out=$(gofmt -l internal cmd tools); [ -z "$out" ] && echo GOFMT_CLEAN || echo "GOFMT_DIRTY:$out"
TMPDIR=/tmp/opencode CGO_ENABLED=1 go test -race -count=1 ./internal/driver/delta/ ./internal/sim/delta/ ./internal/sim/modbus/ ./cmd/uic/ ./internal/runtime/ 2>&1 | tail -8
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./... && echo WIN_OK
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build ./... && echo ARM64_OK
```
Expected：BUILD_OK / VET_OK / GOFMT_CLEAN / 全绿 / WIN_OK / ARM64_OK。

- [ ] **Step 7: 全量回归 + 提交**

```bash
cd /home/wanli/workspace/unified-industrial-communication
TMPDIR=/tmp/opencode CGO_ENABLED=1 go test -count=1 ./... 2>&1 | grep -E "FAIL|panic" | head; echo "EXIT=${PIPESTATUS[0]}"
git add internal/runtime/runtime.go internal/runtime/delta_register_test.go README.md CHANGELOG.md
git commit -m "feat(delta): 注册 delta 驱动 + README/CHANGELOG 收尾（R1 缺口）"
git fetch origin main && git rebase origin/main && git push
git rev-parse HEAD && git rev-parse origin/main && git status --short
```
Expected：无 FAIL/panic；HEAD == origin/main；工作区干净。

---

## Self-Review（写计划后自检）

- **Spec coverage**：ADR-0007 的每条都能落到任务——映射表(Task1)、dispatch+委托驱动(Task2)、sim(Task3)、CLI(Task4)、注册+README(Task5)、出厂 7E1 参数(Task2 ConfigFields)、八进制(Task1 OctalLabel + Task4 显示)、测试纪律(Task1/2 变异体 + Task3 回环)。✓
- **Placeholder scan**：无 TBD/TODO；Task 4 的 CLI 代码块用 `offsets` map 把 PointID 反查 offset 显示八进制标签，可直接编译。✓
- **Type consistency**：`Lookup`/`Keys`/`OctalLabel`/`openInner`/`spanTranslate`/`reqTranslate`/`New`/`NewWithDialer`/`NewWithSerial` 在定义、测试、CLI、runtime 处签名一致；`model.MappingArea` 与 `Address.Area`（string）转换用 `string(m)`。✓
- **API 真实性**：所有内层构造器（`mbdrv.New/NewWithDialer/NewWithSerial/NewRTU/NewRTUWithSerial/NewASCII/NewASCIIWithSerial`）、`driver.Register/Get`、`sim/modbus.Server` 方法、`model` 常量均已核对源码。✓

## 风险

- **串口 dispatch 的编码来源**：用 `Device.Labels["encoding"]`（ascii 默认 / rtu），因为它与内层 `parseOptions` 读的 `Labels["options"]` 不冲突。若未来想走通道级配置，再扩展。
- **真实串口回环**：Task 3 用 **TCP** 回环（模拟器只做 TCP）。RTU/ASCII 串口路径由 delta 的 `openInner` 选择 + 内层驱动既有 PTY 测试覆盖，不在本计划重复造 PTY。
- **X/Y 八进制**：offset 一律十进制透传（平台统一语义），八进制只做命名提示；若要「点表按八进制书写」，属另一个决策，不在 R1。
- **sim 端口冲突**：`NewServer("127.0.0.1:0")` 自动分配端口，回环测试无冲突。
