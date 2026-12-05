# R2 驱动实现计划：维控 WeCon + 信捷 Xinje（带基准偏移的 Modbus profile）

**Goal:** 为维控 WeCon 与信捷 Xinje 各增加一个复用现有 Modbus 主站栈的「驱动 profile」（`internal/driver/wecon`、`internal/driver/xinje`）+ 内置从站 + 自检 CLI，把 README 品牌支持表里的维控/信捷从 ❌ 改为 ✅。两者都是标准 Modbus（FC1/2/3/4/5/6/15/16），**不新写 codec**；与 R1 台达的关键区别是软元件区→Modbus 四区**带基准偏移**（信捷还带系列选择）。

**Architecture:** 与 R1 同构——driver 按 `Channel.Transport.Kind` + 串口编码 dispatch 到 `modbus-tcp/rtu/ascii` 内层驱动，委托其帧编解码；品牌差异只在地址翻译层：把「区名+十进制点序」翻成 `Modbus 区名 + (base + 点序)`。维控用单张 `areaSpec` 表（区→{区, base, 八进制}）；信捷用 `Lookup(area, series)`（M/D 恒等、X/Y/S 按系列取 base、X/Y 八进制）。内置从站复用 `internal/sim/modbus`，在对应高位段预置软元件值。`internal/planner` 按 `Address.Area` 拆 span，跨区批量读不会塞进同一帧。

**技术栈：** Go，零 CGO，零第三方依赖。`-race` 用 `CGO_ENABLED=1`，build/vet 用 `CGO_ENABLED=0`。Go 工具链 `export PATH=/home/wanli/Development/go1.26.10/bin:$PATH`，race 用 `TMPDIR=/tmp/opencode`。

**依据：** ADR-0008（设计 + 协议事实，本次已核对一手来源）。参照 R1 已交付的 `internal/driver/delta/*`、`internal/sim/delta/*`、`cmd/uic/deltaread.go` 结构与 `docs/superpowers/plans/2026-12-05-delta-modbus-driver.md`。

---

## 文件地图

| 文件 | 职责 | 动作 |
|---|---|---|
| `internal/driver/wecon/area.go` | 维控区描述子表 + `Lookup`/`Keys`/`OctalLabel`/`TranslateOffset` | 新建 |
| `internal/driver/wecon/driver.go` | `Driver`（dispatch）+ `Conn`（区+base 翻译） | 新建 |
| `internal/driver/wecon/driver_test.go` | Meta / 地址翻译 / dispatch 测试 | 新建 |
| `internal/driver/wecon/area_test.go` | 区表驱动测试（base、八进制） | 新建 |
| `internal/driver/xinje/area.go` | 信捷 XC/XD-XL 两套表 + `Lookup(area,series)` | 新建 |
| `internal/driver/xinje/driver.go` | `Driver` + `Conn`（区+base+系列翻译） | 新建 |
| `internal/driver/xinje/*_test.go` | Meta / 地址翻译（两系列）/ dispatch | 新建 |
| `internal/sim/wecon/server.go` (+test) | 维控内置从站（复用 modbus slave，高位段预置） | 新建 |
| `internal/sim/xinje/server.go` (+test) | 信捷内置从站 | 新建 |
| `cmd/uic/weconread.go` | 维控自检 CLI | 新建 |
| `cmd/uic/xinjeread.go` | 信捷自检 CLI | 新建 |
| `internal/runtime/runtime.go` | `RegisterBuiltins` 注册两驱动 | 改 |
| `internal/runtime/wecon_register_test.go` + `xinje_register_test.go` | 注册冒烟 | 新建 |
| `README.md` | 品牌表维控/信捷行 ❌→✅ | 改 |
| `CHANGELOG.md` | 记录（引用 ADR-0008） | 改 |

> 每个 Task 独立 TDD + 变异体 + 收尾小仪式，按 Conventional Commits 提交。**一个 Task 一次提交**，便于审查与回滚。

---

## Task 1: 维控区描述子表（area.go）

维控区→{Modbus 区, base, 八进制}（ADR-0008 §2.2，Snet `WeCon_Lx5v`）：

| 区 | 含义 | Modbus 区 | base |
|---|---|---|---|
| d | 数据寄存器 | holding | 4096 |
| r | 文件寄存器 | holding | 32768 |
| m | 内部线圈 | coil | 4096 |
| s | 状态线圈 | coil | 49152 |
| t | 定时器触点 | coil | 0 |
| c | 计数器触点 | coil | 1536 |
| td/tv | 定时器当前值 | holding | 61440 |
| tc/cv | 计数器当前值 | holding | 62464 |
| x | 输入 | discrete | 57344（八进制） |
| y | 输出 | coil | 61440（八进制） |

`td/tv`、`tc/cv` 只是别名键，指向同一 spec。step 1 先写测试（红），再写实现（绿）。

### Step 1: 写 `internal/driver/wecon/area_test.go`

```go
package wecon

import "testing"

func TestLookupAreas(t *testing.T) {
	cases := []struct {
		area      string
		wantArea  string // 期望 model 区小写名
		wantBase  int
		wantOctal bool
	}{
		{"d", "holding", 4096, false},
		{"D", "holding", 4096, false},
		{"m", "coil", 4096, false},
		{"M100", "", 0, false}, // 带数字的区名不应命中（区名与偏移分离）
		{"s", "coil", 49152, false},
		{"t", "coil", 0, false},
		{"c", "coil", 1536, false},
		{"td", "holding", 61440, false},
		{"tc", "holding", 62464, false},
		{"x", "discrete", 57344, true},
		{"y", "coil", 61440, true},
	}
	for _, c := range cases {
		spec, ok := Lookup(c.area)
		if c.wantBase == 0 && c.wantArea == "" {
			if ok {
				t.Errorf("Lookup(%q) 期望未命中，却得到 %+v", c.area, spec)
			}
			continue
		}
		if !ok {
			t.Errorf("Lookup(%q) 未命中", c.area)
			continue
		}
		if string(spec.area) != c.wantArea || spec.base != c.wantBase || spec.octal != c.wantOctal {
			t.Errorf("Lookup(%q) = {area:%s base:%d octal:%v}, 期望 {area:%s base:%d octal:%v}",
				c.area, spec.area, spec.base, spec.octal, c.wantArea, c.wantBase, c.wantOctal)
		}
	}
}

func TestKeysSorted(t *testing.T) {
	k := Keys()
	for i := 1; i < len(k); i++ {
		if k[i-1] > k[i] {
			t.Fatalf("Keys 未排序: %v", k)
		}
	}
}

func TestOctalLabelXY(t *testing.T) {
	if got := OctalLabel("x", 8); got != "X10" {
		t.Errorf("OctalLabel(x,8) = %q, 期望 X10", got)
	}
	if got := OctalLabel("d", 8); got != "" {
		t.Errorf("OctalLabel(d,8) = %q, 期望空（非 X/Y）", got)
	}
}
```

注：`spec.area` 是 `model.MappingArea`，`string(spec.area)` 为其小写名（"holding"/"coil"/"discrete"）——先确认 `model.MappingHolding` 等常量的字符串值就是这几个小写词（R1 delta 已用 `string(model.MappingHolding)` 作 `Address.Area`，一致）。跑测试前先 `grep -n "MappingHolding\|MappingCoil\|MappingDiscrete\|MappingInput" internal/model/model.go` 确认常量名与字符串值。

### Step 2: 跑测试确认红

```
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
go test ./internal/driver/wecon/ 2>&1 | tail -5
```
期望：编译失败（`Lookup`/`Keys`/`OctalLabel`/`areaSpec` undefined）= 红。

### Step 3: 写 `internal/driver/wecon/area.go`

```go
// Package wecon 实现维控 WeCon PLC 的驱动 profile。
//
// 维控 LX 系列（本包锁 LX5V 约定，见 ADR-0008）的串口（Modbus RTU/ASCII）与
// 网口（Modbus TCP，端口 502）都是标准 Modbus——不新写任何帧编解码。与台达
// 不同，维控把软元件散布到 Modbus 地址空间的高段，本包做两件事：
//
//  1. 软元件区名 → {Modbus 四区, 基准偏移}（见 Lookup）。Modbus 索引 = base +
//     十进制点序。例：M100→coil 4196、D100→holding 4196、X10(八进制)→discrete 57352。
//  2. X/Y 区的八进制命名提示（见 OctalLabel），仅用于 CLI 显示，不改 offset。
//
// 真正的帧编解码、事务、批读、异常分类全部委托 internal/driver/modbus 的
// tcp/rtu/ascii 三个驱动。
package wecon

import (
	"sort"
	"strconv"
	"strings"

	"uic/internal/model"
)

// areaSpec 描述一个软元件区落到 Modbus 的方式。
type areaSpec struct {
	area  model.MappingArea // 目标 Modbus 四区
	base  int              // 基准偏移：Modbus 索引 = base + 十进制点序
	octal bool             // X/Y：点序按八进制命名提示
}

// areaTable 把维控软元件区名映射到 areaSpec。键一律小写。
// 依据 ADR-0008 §2.2（Snet WeCon_Lx5v 映射，多方交叉一致）。
var areaTable = map[string]areaSpec{
	"d":  {model.MappingHolding, 4096, false},   // 数据寄存器
	"r":  {model.MappingHolding, 32768, false},  // 文件寄存器
	"m":  {model.MappingCoil, 4096, false},      // 内部线圈
	"s":  {model.MappingCoil, 49152, false},     // 状态线圈
	"t":  {model.MappingCoil, 0, false},         // 定时器触点
	"c":  {model.MappingCoil, 1536, false},      // 计数器触点
	"td": {model.MappingHolding, 61440, false},  // 定时器当前值
	"tv": {model.MappingHolding, 61440, false},  // 定时器当前值（别名）
	"tc": {model.MappingHolding, 62464, false},  // 计数器当前值
	"cv": {model.MappingHolding, 62464, false},  // 计数器当前值（别名）
	"x":  {model.MappingDiscrete, 57344, true},  // 输入（八进制）
	"y":  {model.MappingCoil, 61440, true},      // 输出（八进制）
}

// Lookup 把维控区名映射到 areaSpec。未知/空区名返回 ok=false。
func Lookup(area string) (areaSpec, bool) {
	s, ok := areaTable[strings.ToLower(strings.TrimSpace(area))]
	return s, ok
}

// Keys 返回全部维控区名（小写、已排序），供 CLI/配置界面枚举。
func Keys() []string {
	out := make([]string, 0, len(areaTable))
	for k := range areaTable {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// OctalLabel 返回 X/Y 区的八进制对照标签（如 offset 8 → "X10"），其余区返回空串。
// 仅用于人类可读提示，不参与地址计算：平台统一用十进制点序，offset 原样透传。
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

**变异体自检**（人工或临时改）：把 `m` 的 base 从 4096 改成 0 → `TestLookupAreas` 应变红；还原。把 `x` 的 octal 改 false → 不影响本测试（octal 仅显示），故另加一条断言或依赖回环测试守护（见 Task 3）。跑完必须还原。

### Step 4: 跑测试确认绿 + gofmt + vet + commit

```
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
go test ./internal/driver/wecon/ -count=1
gofmt -w internal/driver/wecon/area.go internal/driver/wecon/area_test.go
go vet ./internal/driver/wecon/
git add internal/driver/wecon/area.go internal/driver/wecon/area_test.go
git commit -m "feat(wecon): 维控软元件区→{Modbus区,base} 描述子表"
```

---

## Task 2: 维控主站驱动（driver.go）

复用 R1 delta 的 dispatch/Conn 结构，把「只换 Area」改为「换 Area + 加 base」。`spanTranslate`/`reqTranslate` 除改 `Area` 外，把 `Offset` 改为 `base + Offset`。

### Step 1: 写 `internal/driver/wecon/driver_test.go`

```go
package wecon

import (
	"strings"
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

// fakeConn 记录 Read/Write 收到的 span/请求，用于验证地址翻译。
type fakeConn struct {
	readSpans  []driver.ReadSpan
	writeReqs  []driver.WriteRequest
	readErr    error
	writeRes   []driver.WriteResult
}

func (f *fakeConn) Probe(_ interface{ Done() <-chan struct{} }) error { return nil }

func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "wecon" {
		t.Fatalf("Meta.ID = %q", m.ID)
	}
	if !contains(m.Transports, "tcp") || !contains(m.Transports, "serial") {
		t.Fatalf("Transports = %v", m.Transports)
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
```

> 说明：R1 已有可运行的 `driver_test.go` 结构可参考。**实现前先读 `internal/driver/delta/driver_test.go`**，照其 `fakeInner`/注入方式复刻（`NewWithDialer`/`NewWithSerial` + 一个记录 span 的假 `driver.Conn`）。上面的骨架只示意的部分以 delta 版为准，务必保证编译通过后再往下。

参照 delta 的做法，`Conn.Read` 收到的每个点位翻译：`Area=spec.area`，`Offset=spec.base+原Offset`。测试断言：读 `m100` 得到 `Area=coil, Offset=4196`；读 `x8` 得到 `Area=discrete, Offset=57352`。

### Step 2: 跑红 → Step 3 写 `driver.go` → Step 4 跑绿

`driver.go` 结构 = delta 版，改动点：
- `Meta.ID = "wecon"`，Name/Description 提维控。
- `PointFields` 的 area 枚举用 `Keys()`。
- `spanTranslate`/`reqTranslate`：

```go
func translateRef(p driver.PointRef) (driver.PointRef, error) {
	spec, ok := Lookup(p.Address.Area)
	if !ok {
		return p, errUnknownArea(p.Address.Area, p.ID)
	}
	np := p
	np.Address.Area = string(spec.area)
	np.Address.Offset = spec.base + p.Address.Offset
	return np, nil
}
```

（写入请求 `reqTranslate` 同理，`PointID` 用于错误信息。）

dispatch（`openInner`）与 delta 完全一致（tcp→New/NewWithDialer；serial 按 `Labels["encoding"]` ascii 默认/rtu）。

```
go test ./internal/driver/wecon/ -count=1
gofmt -w internal/driver/wecon/driver.go internal/driver/wecon/driver_test.go
go vet ./internal/driver/wecon/
git add internal/driver/wecon/driver.go internal/driver/wecon/driver_test.go
git commit -m "feat(wecon): 维控主站驱动（按传输 dispatch + 区/base 翻译）"
```

---

## Task 3: 维控内置从站 + 端到端回环

`internal/sim/wecon` 复用 `internal/sim/modbus`（R1 已为其补 `SetDiscrete`/`Discrete`）。预置高位段软元件值，维控主站经**真实 TCP** 读回。参考 `internal/sim/delta/server.go` + `server_test.go`。

### Step 1: 写 `internal/sim/wecon/server.go` + `server_test.go`

```go
// 维控内置从站：复用标准 modbus slave，预置高位段软元件。见 ADR-0008 §3.1。
package wecon

import (
	mbsim "uic/internal/sim/modbus"
)

type Server struct{ inner *mbsim.Server }

func NewServer(addr string) (*Server, error) {
	s, err := mbsim.NewServer(addr, 65536) // 地址可到 65535，需覆盖高位段
	if err != nil {
		return nil, err
	}
	return &Server{inner: s}, nil
}
func (s *Server) Addr() string        { return s.inner.Addr() }
func (s *Server) Close() error        { return s.inner.Close() }
func (s *Server) SetHolding(o int, v ...uint16) { s.inner.SetHolding(o, v...) }
func (s *Server) Holding(o int) uint16           { return s.inner.Holding(o) }
func (s *Server) SetCoil(o int, v bool)          { s.inner.SetCoil(o, v) }
func (s *Server) Discrete(o int) bool            { return s.inner.Discrete(o) }
func (s *Server) SetDiscrete(o int, v bool)      { s.inner.SetDiscrete(o, v) }
```

> **实现前先读 `internal/sim/modbus/server.go` 确认 `NewServer(addr, size)` 的 size 语义**（R1 delta 用 256，但维控/信捷地址可到 65535，需确认从站数组上界是否可配或需足够大；若 size 受 65535 限制则传 65536 或按其语义传最大索引+1）。以实际签名为准，调整上面代码。

回环测试要点（`TestWeConRoundTrip`）：
- 预置 `SetHolding(4196, 0x1234)`（= D100）、`SetCoil(4196, true)`（= M100）、`SetDiscrete(57352, true)`（= X10，八进制 8）。
- 用 `wecon.NewWithDialer` 经真实 TCP 连从站，读 `d100`→0x1234、`m100`→true、`x8`→true。
- **按区拆 span**（R1 已验证：一个 span 不能混 Modbus 区），d/m/x 各一 span。

```
go test ./internal/sim/wecon/ -count=1
gofmt -w internal/sim/wecon/
go vet ./internal/sim/wecon/
git add internal/sim/wecon/
git commit -m "feat(wecon): 内置维控从站 + 主站回环"
```

---

## Task 4: 信捷区描述子表（area.go，系列相关）

信捷两套 base（ADR-0008 §2.2）：

| 区 | Modbus 区 | XC base | XD/XL base | octal |
|---|---|---|---|---|
| d | holding | 0 | 0 | false |
| m | coil | 0 | 0 | false |
| s | coil | 20480 | 28672 | false |
| x | discrete | 16384 | 20480 | true |
| y | coil | 18432 | 24576 | true |

`Lookup(area, series)`——series ∈ {"xc","xd"}（默认 xd）。别名：`td→d`? 否，信捷 TD/CD 是 holding 高位段（TD0→12288），但 R2 只锁核心 d/m/s/x/y（ADR-0008 §1），TD/CD/扩展模块不在 R2，故本包 Keys 只暴露 d/m/s/x/y。

### Step 1: 写 `internal/driver/xinje/area_test.go`

```go
package xinje

import "testing"

func TestLookupSeries(t *testing.T) {
	// XC 系列
	cases := []struct {
		series, area string
		wantArea     string
		wantBase     int
		wantOctal    bool
	}{
		{"xc", "d", "holding", 0, false},
		{"xc", "m", "coil", 0, false},
		{"xc", "x", "discrete", 16384, true},
		{"xc", "y", "coil", 18432, true},
		{"xc", "s", "coil", 20480, false},
		{"xd", "x", "discrete", 20480, true},
		{"xd", "y", "coil", 24576, true},
		{"xd", "s", "coil", 28672, false},
		{"", "m", "coil", 0, false}, // 空系列默认 XD
	}
	for _, c := range cases {
		spec, ok := Lookup(c.area, c.series)
		if !ok {
			t.Errorf("Lookup(%q,%q) 未命中", c.area, c.series)
			continue
		}
		if string(spec.area) != c.wantArea || spec.base != c.wantBase || spec.octal != c.wantOctal {
			t.Errorf("Lookup(%q,%q) = {%s base:%d octal:%v}, 期望 {%s base:%d octal:%v}",
				c.area, c.series, spec.area, spec.base, spec.octal, c.wantArea, c.wantBase, c.wantOctal)
		}
	}
	if _, ok := Lookup("q", "xd"); ok {
		t.Error("未知区 q 不应命中")
	}
}

func TestOctalLabelXY(t *testing.T) {
	if got := OctalLabel("y", 8); got != "Y10" {
		t.Errorf("OctalLabel(y,8) = %q, 期望 Y10", got)
	}
	if got := OctalLabel("m", 8); got != "" {
		t.Errorf("OctalLabel(m,8) = %q, 期望空", got)
	}
}
```

### Step 2: 红 → Step 3 实现 `area.go`

```go
// Package xinje 实现信捷 PLC 的驱动 profile。
//
// 信捷 XC / XD / XL 系列（本包锁 XC + XD/XL 两套，见 ADR-0008）的串口
// （Modbus RTU/ASCII）与网口（Modbus TCP，端口 502）都是标准 Modbus——不新写
// 任何帧编解码。与台达不同，信捷 X/Y/S 区有基准偏移且**随系列不同**，本包按
// Device.Labels["series"]（xc/xd，默认 xd）选表：
//
//   - M/D 恒等（base 0）；X→discrete、Y→coil、S→coil，base 见 seriesTable。
//   - X/Y 八进制命名提示（见 OctalLabel），仅用于 CLI 显示，不改 offset。
//
// 真正的帧编解码、事务、批读、异常分类全部委托 internal/driver/modbus。
// 扩展模块地址（X10000…）与私有 InternalNet 不在本包（ADR-0008 §1/§6）。
package xinje

import (
	"sort"
	"strconv"
	"strings"

	"uic/internal/model"
)

type areaSpec struct {
	area  model.MappingArea
	base  int
	octal bool
}

// seriesTable[series][area] → areaSpec。键：series ∈ {xc, xd}，area ∈ {d,m,s,x,y}。
var seriesTable = map[string]map[string]areaSpec{
	"xc": {
		"d": {model.MappingHolding, 0, false},
		"m": {model.MappingCoil, 0, false},
		"s": {model.MappingCoil, 20480, false},
		"x": {model.MappingDiscrete, 16384, true},
		"y": {model.MappingCoil, 18432, true},
	},
	"xd": {
		"d": {model.MappingHolding, 0, false},
		"m": {model.MappingCoil, 0, false},
		"s": {model.MappingCoil, 28672, false},
		"x": {model.MappingDiscrete, 20480, true},
		"y": {model.MappingCoil, 24576, true},
	},
}

// Lookup 按区名与系列映射。series 空或未知按 xd（默认）。未知区返回 ok=false。
func Lookup(area, series string) (areaSpec, bool) {
	s := strings.ToLower(strings.TrimSpace(series))
	if s != "xc" {
		s = "xd" // 默认
	}
	tbl, ok := seriesTable[s]
	if !ok {
		tbl = seriesTable["xd"]
	}
	spec, ok := tbl[strings.ToLower(strings.TrimSpace(area))]
	return spec, ok
}

// Keys 返回核心信捷区名（小写、已排序）。
func Keys() []string {
	return []string{"d", "m", "s", "x", "y"}
}

// OctalLabel 返回 X/Y 的八进制对照标签，其余区返回空串。仅提示，不参与计算。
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

### Step 4: 绿 + gofmt + vet + commit

```
go test ./internal/driver/xinje/ -run 'TestLookup|TestOctal' -count=1
gofmt -w internal/driver/xinje/area.go internal/driver/xinje/area_test.go
go vet ./internal/driver/xinje/
git add internal/driver/xinje/area.go internal/driver/xinje/area_test.go
git commit -m "feat(xinje): 信捷 XC/XD-XL 软元件区描述子表（系列相关）"
```

---

## Task 5: 信捷主站驱动（driver.go）

= Task 2 的信捷版，差别：
- `Meta.ID = "xinje"`，series 走 `Device.Labels["series"]`（默认 xd）。
- `Conn` 持有一个 series 字符串，翻译时 `Lookup(area, series)`。

```go
// 关键片段：Conn 记住系列
type Conn struct {
	inner  driver.Conn
	series string
}

func translateRef(series string, p driver.PointRef) (driver.PointRef, error) {
	spec, ok := Lookup(p.Address.Area, series)
	if !ok {
		return p, fmt.Errorf("xinje: 未知区名 %q（点位 %s）", p.Address.Area, p.ID)
	}
	np := p
	np.Address.Area = string(spec.area)
	np.Address.Offset = spec.base + p.Address.Offset
	return np, nil
}
```

测试断言：series=xc 读 `x0`→discrete offset 16384；series=xd 读 `x0`→discrete offset 20480；`d0`→holding 0（两系列同）。

```
go test ./internal/driver/xinje/ -count=1
gofmt -w internal/driver/xinje/driver.go internal/driver/xinje/driver_test.go
go vet ./internal/driver/xinje/
git add internal/driver/xinje/driver.go internal/driver/xinje/driver_test.go
git commit -m "feat(xinje): 信捷主站驱动（系列选择 + 区/base 翻译）"
```

---

## Task 6: 信捷内置从站 + 回环

= Task 3 的信捷版。预置 XC 或 XD 高位段（测试选一个系列，如 xd）：`SetHolding(0,..)`(D0)、`SetCoil(24576,true)`(Y0 base 24576)、`SetDiscrete(20480,true)`(X0 base 20480)。主站 `xinje.NewWithDialer` 经真实 TCP，series=xd 读回 `d0`/`x0`/`y0`。按区拆 span。

```
go test ./internal/sim/xinje/ -count=1
gofmt -w internal/sim/xinje/
go vet ./internal/sim/xinje/
git add internal/sim/xinje/
git commit -m "feat(xinje): 内置信捷从站 + 主站回环"
```

---

## Task 7: 自检 CLI（weconread / xinjeread）

参照 `cmd/uic/deltaread.go`（R1）与 `cmd/uic/main.go` 的命令注册。两个 CLI：`uic weconread`、`uic xinjeread`。结构一致：`-addr`、`-area`、`-offset`、`-qty`、`-bit`、`-timeout`、`-json`；信捷多一个 `-series`（默认 xd）。区名校验用各自 `Keys()`。X/Y 打八进制对照（`OctalLabel`）。usage 文本各加一行。

信捷 CLI 的 `OpenConfig` 里 `Device.Labels["series"] = *series`。

```
go build ./cmd/uic/
go test ./cmd/uic/ -count=1
gofmt -w cmd/uic/weconread.go cmd/uic/xinjeread.go cmd/uic/main.go
go vet ./cmd/uic/
git add cmd/uic/weconread.go cmd/uic/xinjeread.go cmd/uic/main.go
git commit -m "feat(uic): weconread/xinjeread 自检 CLI + 命令注册"
```

> 参照 delta CLI 里被修正过的那条边界注释（CLI 只做 TCP，串口编码由驱动层按 Labels 选），不要复制误导性文案。

---

## Task 8: 注册到 runtime + 冒烟 + README/CHANGELOG + 收尾仪式

### Step 1: 注册

`internal/runtime/runtime.go`：
- import 加 `wecon "uic/internal/driver/wecon"` 与 `xinje "uic/internal/driver/xinje"`（gofmt 排序）。
- `RegisterBuiltins()` 的 driver slice 加 `wecon.New(),` 与 `xinje.New(),`。

新建 `internal/runtime/wecon_register_test.go` + `xinje_register_test.go`（照 `delta_register_test.go`）：

```go
func TestRegisterBuiltinsWeCon(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("RegisterBuiltins: %v", err)
	}
	d, ok := driver.Get("wecon")
	if !ok {
		t.Fatal("driver.Get(\"wecon\") 未注册")
	}
	if d.Meta().ID != "wecon" {
		t.Fatalf("Meta().ID = %q", d.Meta().ID)
	}
}
```

信捷同理 `xinje`。

```
go test ./internal/runtime/ -run 'RegisterBuiltins(WeCon|Xinje)' -v
```

### Step 2: README

维控行改为：
`| 维控 | ✅ | Modbus（LX 系列，RTU/ASCII/TCP；专用驱动 profile：软元件区基准偏移 + X/Y 八进制） |`

信捷行改为：
`| 信捷 Xinje | ✅ | Modbus（XC/XD/XL，RTU/ASCII/TCP；专用驱动 profile：系列相关区映射 + X/Y 八进制） |`

在说明 blockquote 后补一句诚实注记（仿 R1）：
`> 维控走其原生 Modbus（软元件散布到高位段，驱动按基准偏移翻译）；信捷 Modbus 映射路径按系列（XC / XD-XL）选表。私有 WECON 协议 / InternalNet 不在内建 Modbus 驱动，属后续私有 codec 轮次。`

### Step 3: CHANGELOG

`## [Unreleased]` → `### Added` 顶部加：

```
- **维控 WeCon + 信捷 Xinje Modbus 驱动（R2 缺口）**：复用现有 internal/driver/modbus
  不新写 codec。维控区→{Modbus区,base}（M/D base 4096、X 八进制 base 57344、Y base 61440）；
  信捷按系列（Device.Labels["series"]，默认 XD）选 base（M/D 恒等，X/Y/S 随 XC/XD-XL）。
  各含内置从站 + uic weconread/xinjeread 自检 CLI。私有 WECON 协议 / InternalNet 不在
  R2。ADR-0008。
```

### Step 4: 收尾仪式（全部跑，报告输出）

```
cd /home/wanli/workspace/unified-industrial-communication
export PATH=/home/wanli/Development/go1.26.10/bin:$PATH
CGO_ENABLED=0 go build ./... && echo BUILD_OK
CGO_ENABLED=0 go vet ./... && echo VET_OK
out=$(gofmt -l internal cmd tools); [ -z "$out" ] && echo GOFMT_CLEAN || echo "GOFMT_DIRTY:$out"
TMPDIR=/tmp/opencode CGO_ENABLED=1 go test -race -count=1 \
  ./internal/driver/wecon/ ./internal/driver/xinje/ \
  ./internal/sim/wecon/ ./internal/sim/xinje/ ./cmd/uic/ ./internal/runtime/ 2>&1 | tail -12
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./... && echo WIN_OK
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build ./... && echo ARM64_OK
```

全绿后 commit：

```
git add internal/runtime/runtime.go internal/runtime/wecon_register_test.go \
        internal/runtime/xinje_register_test.go README.md CHANGELOG.md
git commit -m "feat(wecon,xinje): 注册驱动 + README/CHANGELOG 收尾（R2 缺口）"
```

### Step 5: 全量回归

```
TMPDIR=/tmp/opencode CGO_ENABLED=1 go test -count=1 ./... 2>&1 | grep -E "FAIL|panic" | head; echo "GREP_EXIT=$?"
```
报告是否有 FAIL/panic 包（预存无关失败需列出）。驱动/从站/CLI/runtime 包必须绿。

---

## 验收标准（R2）

- 内置 WeCon/Xinje 从站 + 主站回环，高位段软元件（维控 M100/D100/X10；信捷 XC/XD 的 X0/Y0/S）读到预期值。
- `uic weconread`/`xinjeread` 读回各区预期值；信捷 `-series` 切换生效。
- 无新依赖、零 CGO、三平台交叉编译通过、`make check` 全绿。
- README 维控/信捷 ❌→✅；CHANGELOG 记录（引用 ADR-0008）。
- 收尾仪式全绿，全量回归无新增 FAIL。

## 边界与诚实声明

- 维控只锁 LX5V 约定；LX3V/LEO 一致性【推断】，不同则后续按系列参数化（ADR-0008 §6）。
- 信捷只锁 XC + XD/XL 核心 d/m/s/x/y；TD/CD 当前值区、扩展模块（X10000…）、私有 InternalNet 不在 R2。
- 两者均只做 Modbus 主站（TCP/RTU/ASCII），不做各自私有协议栈。
- 维控出厂串口参数（9600-8-N-1）为查证【推断】，配置可覆盖，实测以设备为准。
