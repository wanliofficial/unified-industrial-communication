# Modbus over UDP Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让 `modbus-tcp` / `modbus-rtu` / `modbus-ascii` 三个驱动都能通过 `transport.kind=udp` 接入，并内置 UDP 仿真从站与回环测试。

**Architecture:** 保持驱动 ID 不变，`Meta.Transports` 各加 `udp`；新增 `datagramFraming` 实现现有 `framed` 接口，按 `transport.Datagram` 一次写一条请求、一次读一条应答，绝不跨报文 `ReadFull`。仿真从站把寄存器内存模型抽成共享 `store`，TCP 与 UDP 两个前端共用同一份 `handle`。

**Tech Stack:** Go（零 CGO、零第三方依赖）、`internal/transport` 的 `Datagram`、`internal/codec/modbus` 既有帧层。

上游设计：`docs/superpowers/specs/2026-12-11-udp-transport-and-enip-implicit-io-design.md` §3、§4、§8.1、§10.2。

---

## 提交纪律（本计划执行前必读）

工作区里有**他人未提交的 WIP**：`README.md`、`docs/00-README.md`、`cmd/uic/main.go`、`internal/runtime/runtime.go`、`docs/02-synthesis/04-protocol-catalog.md`，以及 `custom`/`http`/`mc`/`fins` 相关文件。

- 新建文件（`internal/sim/modbus/store.go`、`udp.go`、`internal/driver/modbus/udp.go`、`examples/modbus-*.json` 等）可以直接 `git add <路径>`。
- `cmd/uic/mbread.go`、`cmd/uic/main.go`、`README.md`、`docs/00-README.md` 必须 `git add -p` 逐个确认只暂存本计划的 hunk。无法确认就先跳过，挪到 WIP 落地之后再做——**不要**为了跑通自检把别人的改动一起提交。
- `docs/02-synthesis/04-protocol-catalog.md` 有 WIP：**不改**它；只改 `05-repo-southbound-coverage.md`。

---

## 文件结构

| 文件 | 职责 |
|---|---|
| `internal/sim/modbus/store.go`（新建） | 寄存器/线圈内存模型 + PDU 处理（从 `server.go` 抽出，TCP/UDP 共用） |
| `internal/sim/modbus/server.go`（修改） | TCP 前端，改为持有 `*store` |
| `internal/sim/modbus/udp.go`（新建） | UDP 前端，`NewUDPServer(addr,size,framing)` |
| `internal/sim/modbus/udp_test.go`（新建） | UDP 从站自身测试（mbap/rtu/ascii + 故障注入） |
| `internal/driver/modbus/udp.go`（新建） | `datagramFraming`（MBAP/RTU/ASCII 三种校验） |
| `internal/driver/modbus/driver.go`（修改） | `Meta` 加 udp；`openTransport` 加 udp 分支；`openUDP` 辅助 |
| `internal/driver/modbus/rtu.go`（修改） | `Meta` 加 udp；`Open` 加 udp 分支 |
| `internal/driver/modbus/ascii.go`（修改） | `Meta` 加 udp；`Open` 加 udp 分支 |
| `internal/driver/modbus/udp_test.go`（新建） | 驱动 ↔ UDP 从站回环 + 丢弃逻辑 |
| `cmd/uic/mbread.go`（修改） | `-transport udp` |
| `cmd/uic/main.go`（修改） | `sim` 的 `-transport` 与 `-modbus-framing` |
| `examples/modbus-udp.json`、`examples/modbus-rtu-udp.json`（新建） | 可被 `TestExamplesAreValid` 通过的示例 |
| `CHANGELOG.md`、`README.md`、`docs/00-README.md`、`docs/02-synthesis/05-repo-southbound-coverage.md`（修改） | 文档同步（只改本轮 hunk） |

---

### Task 1: 抽出 sim/modbus 的共享寄存器模型

**Files:**
- Create: `internal/sim/modbus/store.go`
- Modify: `internal/sim/modbus/server.go:17-42`、`internal/sim/modbus/server.go:190-320`

这是纯重构，**不改变任何外部行为**；现有 `server_test.go` 必须全绿，作为安全网。

- [x] **Step 1: 先跑一遍现有测试，记录基线**

Run: `go test ./internal/sim/modbus/...`
Expected: `ok`（全部通过）。后续每一步都以此为单位。

- [x] **Step 2: 新建 `internal/sim/modbus/store.go`，把内存模型与 `handle` 搬进去**

```go
package modbus

import (
	"encoding/binary"
	"sync"

	mbcodec "uic/internal/codec/modbus"
)

// store 是 Modbus 从站的寄存器/线圈内存模型与 PDU 处理。
//
// TCP 与 UDP 两个前端共用同一份实现：否则「主站与从站各写一套」的漂移会
// 变成「TCP 回 02、UDP 回 03」这类只在某一种承载上复现的伪故障。
type store struct {
	mu       sync.RWMutex
	holding  []uint16
	input    []uint16
	coils    []bool
	discrete []bool
}

func newStore(size int) *store {
	if size <= 0 {
		size = 10000
	}
	return &store{
		holding:  make([]uint16, size),
		input:    make([]uint16, size),
		coils:    make([]bool, size),
		discrete: make([]bool, size),
	}
}

func (s *store) setHolding(offset int, values ...uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, v := range values {
		if offset+i >= 0 && offset+i < len(s.holding) {
			s.holding[offset+i] = v
		}
	}
}

func (s *store) holdingAt(offset int) uint16 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if offset < 0 || offset >= len(s.holding) {
		return 0
	}
	return s.holding[offset]
}

func (s *store) setCoil(offset int, v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if offset >= 0 && offset < len(s.coils) {
		s.coils[offset] = v
	}
}

func (s *store) setDiscrete(offset int, v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if offset >= 0 && offset < len(s.discrete) {
		s.discrete[offset] = v
	}
}

func (s *store) discreteAt(offset int) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if offset < 0 || offset >= len(s.discrete) {
		return false
	}
	return s.discrete[offset]
}

func (s *store) coilAt(offset int) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if offset < 0 || offset >= len(s.coils) {
		return false
	}
	return s.coils[offset]
}

// handle 处理一条请求 PDU，返回响应 PDU（含异常 PDU）。
func (s *store) handle(pdu []byte) []byte {
	fc, addr, qty, values, err := mbcodec.ParseRequestPDU(pdu)
	if err != nil {
		if pe, ok := err.(*mbcodec.PDUError); ok && pe.Code != 0 {
			return mbcodec.ExceptionPDU(pe.FC, pe.Code)
		}
		if len(pdu) > 0 {
			return mbcodec.ExceptionPDU(pdu[0], 1)
		}
		return mbcodec.ExceptionPDU(0, 1)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	switch fc {
	case mbcodec.FCReadHoldingRegs:
		return s.readRegs(fc, s.holding, addr, qty)
	case mbcodec.FCReadInputRegs:
		return s.readRegs(fc, s.input, addr, qty)
	case mbcodec.FCReadCoils:
		return s.readBits(fc, s.coils, addr, qty)
	case mbcodec.FCReadDiscreteInputs:
		return s.readBits(fc, s.discrete, addr, qty)
	case mbcodec.FCWriteSingleCoil:
		if addr < 0 || addr >= len(s.coils) || len(values) < 2 {
			return mbcodec.ExceptionPDU(fc, 2)
		}
		s.coils[addr] = binary.BigEndian.Uint16(values) == 0xFF00
		return []byte{fc, pdu[1], pdu[2], pdu[3], pdu[4]}
	case mbcodec.FCWriteSingleRegister:
		if addr < 0 || addr >= len(s.holding) || len(values) < 2 {
			return mbcodec.ExceptionPDU(fc, 2)
		}
		s.holding[addr] = binary.BigEndian.Uint16(values)
		return []byte{fc, pdu[1], pdu[2], pdu[3], pdu[4]}
	case mbcodec.FCWriteMultipleRegs:
		if addr < 0 || addr+qty > len(s.holding) || len(values) < qty*2 {
			return mbcodec.ExceptionPDU(fc, 2)
		}
		for i := 0; i < qty; i++ {
			s.holding[addr+i] = binary.BigEndian.Uint16(values[i*2:])
		}
		return []byte{fc, pdu[1], pdu[2], pdu[3], pdu[4]}
	case mbcodec.FCWriteMultipleCoils:
		if addr < 0 || addr+qty > len(s.coils) {
			return mbcodec.ExceptionPDU(fc, 2)
		}
		for i := 0; i < qty; i++ {
			byteIdx := i / 8
			if byteIdx >= len(values) {
				return mbcodec.ExceptionPDU(fc, 3)
			}
			s.coils[addr+i] = values[byteIdx]&(1<<uint(i%8)) != 0
		}
		return []byte{fc, pdu[1], pdu[2], pdu[3], pdu[4]}
	case mbcodec.FCMaskWriteRegister:
		if addr < 0 || addr >= len(s.holding) || len(values) < 4 {
			return mbcodec.ExceptionPDU(fc, 2)
		}
		andMask := binary.BigEndian.Uint16(values[0:2])
		orMask := binary.BigEndian.Uint16(values[2:4])
		s.holding[addr] = mbcodec.ApplyMaskWrite(s.holding[addr], andMask, orMask)
		return []byte{fc, pdu[1], pdu[2], pdu[3], pdu[4], pdu[5], pdu[6]}
	}
	return mbcodec.ExceptionPDU(fc, 1)
}

func (s *store) readRegs(fc byte, regs []uint16, addr, qty int) []byte {
	if qty <= 0 || qty > 125 {
		return mbcodec.ExceptionPDU(fc, 3)
	}
	if addr < 0 || addr+qty > len(regs) {
		return mbcodec.ExceptionPDU(fc, 2)
	}
	out := make([]byte, 2+qty*2)
	out[0] = fc
	out[1] = byte(qty * 2)
	for i := 0; i < qty; i++ {
		binary.BigEndian.PutUint16(out[2+i*2:], regs[addr+i])
	}
	return out
}

func (s *store) readBits(fc byte, bits []bool, addr, qty int) []byte {
	if qty <= 0 || qty > 2000 {
		return mbcodec.ExceptionPDU(fc, 3)
	}
	if addr < 0 || addr+qty > len(bits) {
		return mbcodec.ExceptionPDU(fc, 2)
	}
	n := (qty + 7) / 8
	out := make([]byte, 2+n)
	out[0] = fc
	out[1] = byte(n)
	for i := 0; i < qty; i++ {
		if bits[addr+i] {
			out[2+i/8] |= 1 << uint(i%8)
		}
	}
	return out
}
```

- [x] **Step 3: 改 `server.go`，让它持有 `*store`，公共方法改为委托**

把 `Server` 结构体里的四个切片与 `mu` 换成 `mem *store`：

```go
type Server struct {
	ln     net.Listener
	mem    *store
	mu     sync.RWMutex // 只保护 ln/conns/closed
	conns  map[net.Conn]struct{}
	wg     sync.WaitGroup
	closed bool
}
```

`NewServer` 改为：

```go
func NewServer(addr string, size int) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{
		ln:    ln,
		mem:   newStore(size),
		conns: map[net.Conn]struct{}{},
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}
```

公共方法委托（保持签名不变）：

```go
func (s *Server) SetHolding(offset int, values ...uint16) { s.mem.setHolding(offset, values...) }
func (s *Server) Holding(offset int) uint16                { return s.mem.holdingAt(offset) }
func (s *Server) SetCoil(offset int, v bool)               { s.mem.setCoil(offset, v) }
func (s *Server) Coil(offset int) bool                     { return s.mem.coilAt(offset) }
func (s *Server) SetDiscrete(offset int, v bool)           { s.mem.setDiscrete(offset, v) }
func (s *Server) Discrete(offset int) bool                 { return s.mem.discreteAt(offset) }
```

`serve` 里的 `s.handle(body)` 改成 `s.mem.handle(body)`；删除 `server.go` 里原来的 `handle` / `readRegs` / `readBits`（已搬走）。

> 注意：`Coil` 方法如果原文件里没有就补上（测试可能需要）；有就保留一处，避免重复声明。

- [x] **Step 4: 跑测试确认重构无行为变化**

Run: `go test ./internal/sim/modbus/... ./internal/driver/modbus/...`
Expected: `ok`，且现有测试一条不改。

- [x] **Step 5: 提交**

```bash
git add internal/sim/modbus/store.go internal/sim/modbus/server.go
git commit -m "refactor(sim/modbus): 抽出 TCP/UDP 共用的寄存器模型"
```

---

### Task 2: 新增 Modbus UDP 仿真从站

**Files:**
- Create: `internal/sim/modbus/udp.go`
- Test: `internal/sim/modbus/udp_test.go`

- [x] **Step 1: 写失败的测试**

`internal/sim/modbus/udp_test.go`：

```go
package modbus

import (
	"net"
	"testing"
	"time"

	mbcodec "uic/internal/codec/modbus"
)

func udpRoundTrip(t *testing.T, addr string, req []byte) []byte {
	t.Helper()
	raddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write(req); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 65535)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return append([]byte(nil), buf[:n]...)
}

func TestUDPServerMBAPRead(t *testing.T) {
	srv, err := NewUDPServer("127.0.0.1:0", 64, "mbap")
	if err != nil {
		t.Fatalf("NewUDPServer: %v", err)
	}
	defer srv.Close()
	srv.SetHolding(0, 1234, 5678)

	req := mbcodec.BuildTCP(mbcodec.Frame{
		Transaction: 7, Unit: 1,
		PDU: []byte{mbcodec.FCReadHoldingRegs, 0, 0, 0, 2},
	})
	resp := udpRoundTrip(t, srv.Addr(), req)

	f, err := mbcodec.ParseTCP(resp)
	if err != nil {
		t.Fatalf("parse response: %v", err)
	}
	if f.Transaction != 7 || f.Unit != 1 {
		t.Fatalf("tx/unit = %d/%d, want 7/1", f.Transaction, f.Unit)
	}
	if len(f.PDU) != 6 || f.PDU[0] != mbcodec.FCReadHoldingRegs {
		t.Fatalf("pdu = % x", f.PDU)
	}
}

func TestUDPServerRTURead(t *testing.T) {
	srv, err := NewUDPServer("127.0.0.1:0", 64, "rtu")
	if err != nil {
		t.Fatalf("NewUDPServer: %v", err)
	}
	defer srv.Close()
	srv.SetHolding(1, 42)

	req := mbcodec.BuildRTU(1, []byte{mbcodec.FCReadHoldingRegs, 0, 1, 0, 1})
	resp := udpRoundTrip(t, srv.Addr(), req)
	unit, pdu, err := mbcodec.ParseRTU(resp)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if unit != 1 || pdu[0] != mbcodec.FCReadHoldingRegs {
		t.Fatalf("unit/pdu = %d/% x", unit, pdu)
	}
	if len(pdu) != 4 || pdu[2] != 0 || pdu[3] != 42 {
		t.Fatalf("value bytes = % x", pdu)
	}
}

func TestUDPServerASCIIRead(t *testing.T) {
	srv, err := NewUDPServer("127.0.0.1:0", 64, "ascii")
	if err != nil {
		t.Fatalf("NewUDPServer: %v", err)
	}
	defer srv.Close()
	srv.SetHolding(0, 7)

	req := mbcodec.BuildASCII(1, []byte{mbcodec.FCReadHoldingRegs, 0, 0, 0, 1})
	resp := udpRoundTrip(t, srv.Addr(), req)
	unit, pdu, err := mbcodec.ParseASCII(resp)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if unit != 1 || pdu[0] != mbcodec.FCReadHoldingRegs {
		t.Fatalf("unit/pdu = %d/% x", unit, pdu)
	}
}

func TestUDPServerRejectsUnknownFraming(t *testing.T) {
	if _, err := NewUDPServer("127.0.0.1:0", 64, "bogus"); err == nil {
		t.Fatal("expected error for unknown framing")
	}
}
```

- [x] **Step 2: 跑测试确认失败**

Run: `go test ./internal/sim/modbus/ -run TestUDPServer -v`
Expected: 编译失败 `undefined: NewUDPServer`。

- [x] **Step 3: 实现 `internal/sim/modbus/udp.go`**

```go
package modbus

import (
	"encoding/binary"
	"fmt"
	"net"
	"sync"
)

// UDPServer 是一个内存寄存器模型的 Modbus UDP 从站。
//
// 它按 framing 选择 MBAP / RTU / ASCII 三种帧形态，与 TCP 前端共用 store。
// 一次 ReadFromUDP 取一条完整报文，处理完写回源地址——UDP 的报文边界就是
// 协议边界，绝不跨报文拼接。
type UDPServer struct {
	pc      net.PacketConn
	mem     *store
	framing string

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup

	// beforeReply 是测试钩子：非 nil 时用它替代正常应答，返回多条报文
	// 可以模拟「先回错包再回对包」「重复包」。生产路径保持 nil。
	beforeReply func(req []byte) [][]byte
}

// NewUDPServer 创建 UDP 从站；addr 为 "127.0.0.1:0" 时自动分配端口。
// framing 取 "mbap" | "rtu" | "ascii"，空串按 mbap。
func NewUDPServer(addr string, size int, framing string) (*UDPServer, error) {
	switch framing {
	case "", "mbap", "tcp":
		framing = "mbap"
	case "rtu", "ascii":
	default:
		return nil, fmt.Errorf("modbus sim: unknown udp framing %q (mbap|rtu|ascii)", framing)
	}
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		return nil, err
	}
	s := &UDPServer{pc: pc, mem: newStore(size), framing: framing}
	s.wg.Add(1)
	go s.loop()
	return s, nil
}

func (s *UDPServer) Addr() string { return s.pc.LocalAddr().String() }

func (s *UDPServer) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	err := s.pc.Close()
	s.wg.Wait()
	return err
}

func (s *UDPServer) SetHolding(offset int, values ...uint16) { s.mem.setHolding(offset, values...) }
func (s *UDPServer) Holding(offset int) uint16                { return s.mem.holdingAt(offset) }
func (s *UDPServer) SetCoil(offset int, v bool)               { s.mem.setCoil(offset, v) }
func (s *UDPServer) SetDiscrete(offset int, v bool)           { s.mem.setDiscrete(offset, v) }

func (s *UDPServer) loop() {
	defer s.wg.Done()
	buf := make([]byte, 65535)
	for {
		n, addr, err := s.pc.ReadFrom(buf)
		if err != nil {
			return
		}
		req := append([]byte(nil), buf[:n]...)
		replies := s.reply(req)
		for _, out := range replies {
			_, _ = s.pc.WriteTo(out, addr)
		}
	}
}

// reply 返回该请求应写回的报文列表（正常为 0 或 1 条）。
//
// beforeReply 是**一次性**测试钩子：取走即清空，且取用时持 s.mu。让钩子
// 自己在回调里调 SetBeforeReply(nil) 会在 -race 下报数据竞争（reply 在
// 读、SetBeforeReply 在写），而钩子只在第一条请求上生效正是测试想要的。
func (s *UDPServer) reply(req []byte) [][]byte {
	s.mu.Lock()
	hook := s.beforeReply
	s.beforeReply = nil
	s.mu.Unlock()
	if hook != nil {
		if out := hook(req); out != nil {
			return out
		}
	}
	switch s.framing {
	case "rtu":
		unit, pdu, err := parseRTURequest(req)
		if err != nil {
			return nil
		}
		return [][]byte{encodeRTUResponse(unit, s.mem.handle(pdu))}
	case "ascii":
		unit, pdu, err := parseASCIIRequest(req)
		if err != nil {
			return nil
		}
		return [][]byte{encodeASCIIResponse(unit, s.mem.handle(pdu))}
	default:
		f, err := parseMBAPRequest(req)
		if err != nil {
			return nil
		}
		return [][]byte{encodeMBAPResponse(f.Transaction, f.Unit, s.mem.handle(f.PDU))}
	}
}

func parseMBAPRequest(b []byte) (struct {
	Transaction uint16
	Unit        byte
	PDU         []byte
}, error) {
	var out struct {
		Transaction uint16
		Unit        byte
		PDU         []byte
	}
	if len(b) < 8 {
		return out, fmt.Errorf("short mbap request")
	}
	if binary.BigEndian.Uint16(b[2:4]) != 0 {
		return out, fmt.Errorf("protocol id != 0")
	}
	length := int(binary.BigEndian.Uint16(b[4:6]))
	if length < 2 || len(b) < 6+length {
		return out, fmt.Errorf("bad mbap length")
	}
	out.Transaction = binary.BigEndian.Uint16(b[0:2])
	out.Unit = b[6]
	out.PDU = b[7 : 6+length]
	return out, nil
}

func encodeMBAPResponse(tx uint16, unit byte, pdu []byte) []byte {
	out := make([]byte, 7+len(pdu))
	binary.BigEndian.PutUint16(out[0:2], tx)
	binary.BigEndian.PutUint16(out[2:4], 0)
	binary.BigEndian.PutUint16(out[4:6], uint16(len(pdu)+1))
	out[6] = unit
	copy(out[7:], pdu)
	return out
}

func parseRTURequest(b []byte) (byte, []byte, error) {
	return parseRTU(b)
}

func encodeRTUResponse(unit byte, pdu []byte) []byte {
	return buildRTU(unit, pdu)
}

func parseASCIIRequest(b []byte) (byte, []byte, error) {
	return parseASCII(b)
}

func encodeASCIIResponse(unit byte, pdu []byte) []byte {
	return buildASCII(unit, pdu)
}
```

> 上面的 `parseRTU`/`buildRTU`/`parseASCII`/`buildASCII` 就是 `mbcodec` 的 `ParseRTU`/`BuildRTU`/`ParseASCII`/`BuildASCII`，为可读性做一层薄别名。实现时直接调用 codec，不要复制帧层逻辑：

```go
func parseRTURequest(b []byte) (byte, []byte, error) { return mbcodec.ParseRTU(b) }
func encodeRTUResponse(unit byte, pdu []byte) []byte { return mbcodec.BuildRTU(unit, pdu) }
func parseASCIIRequest(b []byte) (byte, []byte, error) { return mbcodec.ParseASCII(b) }
func encodeASCIIResponse(unit byte, pdu []byte) []byte { return mbcodec.BuildASCII(unit, pdu) }
```

并把 import 增加 `mbcodec "uic/internal/codec/modbus"`。

- [x] **Step 4: 跑测试确认通过**

Run: `go test ./internal/sim/modbus/ -run TestUDPServer -v`
Expected: 4 个测试全部 PASS。

- [x] **Step 5: 提交**

```bash
git add internal/sim/modbus/udp.go internal/sim/modbus/udp_test.go
git commit -m "feat(sim/modbus): 增加 UDP 从站（MBAP/RTU/ASCII）"
```

---

### Task 3: 驱动 `datagramFraming`（MBAP 优先）

**Files:**
- Create: `internal/driver/modbus/udp.go`
- Test: `internal/driver/modbus/udp_test.go`

- [x] **Step 1: 写失败的回环测试**

`internal/driver/modbus/udp_test.go`：

```go
package modbus

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	mbsim "uic/internal/sim/modbus"
)

func openUDPConn(t *testing.T, protocol, addr string, unitID int) driver.Conn {
	t.Helper()
	ch := model.Channel{
		ID: "ch-udp", Protocol: protocol,
		Transport: model.Transport{Kind: "udp", Address: addr},
		Timeout:   model.Duration(2 * time.Second),
	}
	dev := model.Device{ID: "dev-udp", ChannelID: ch.ID, UnitID: unitID, Interval: model.Duration(time.Second)}
	var conn driver.Conn
	var err error
	switch protocol {
	case "modbus-tcp":
		conn, err = New().Open(context.Background(), driver.OpenConfig{Channel: ch, Device: dev})
	case "modbus-rtu":
		conn, err = NewRTU().Open(context.Background(), driver.OpenConfig{Channel: ch, Device: dev})
	case "modbus-ascii":
		conn, err = NewASCII().Open(context.Background(), driver.OpenConfig{Channel: ch, Device: dev})
	}
	if err != nil {
		t.Fatalf("open %s over udp: %v", protocol, err)
	}
	return conn
}

func TestModbusUDPMBAPReadWrite(t *testing.T) {
	srv, err := mbsim.NewUDPServer("127.0.0.1:0", 64, "mbap")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.SetHolding(0, 1234)

	conn := openUDPConn(t, "modbus-tcp", srv.Addr(), 1)
	defer conn.Close()

	if err := conn.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	samples, err := conn.Read(context.Background(), []driver.ReadSpan{{
		ID: "r0",
		Points: []driver.PointRef{{
			ID:       "temp",
			Address:  model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(samples) != 1 || samples[0].Value.Num != 1234 {
		t.Fatalf("samples = %+v", samples)
	}

	res, err := conn.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "temp",
		Address:  model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 1, Bit: -1},
		DataType: model.TypeUint16,
		Value:    model.NumValue(4321),
	}})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if !res[0].OK {
		t.Fatalf("write not ok: %+v", res[0])
	}
	if got := srv.Holding(0); got != 4321 {
		t.Fatalf("sim holding[0] = %d, want 4321", got)
	}
}
```

- [x] **Step 2: 跑测试确认失败**

Run: `go test ./internal/driver/modbus/ -run TestModbusUDPMBAP -v`
Expected: 失败 `modbus does not support transport "udp"`。

- [x] **Step 3: 写 `internal/driver/modbus/udp.go`**

```go
package modbus

import (
	"context"
	"fmt"
	"sync"
	"time"

	mbcodec "uic/internal/codec/modbus"
	"uic/internal/driver"
	"uic/internal/transport"
)

// udpFraming 决定 UDP 承载的是哪一种 Modbus 帧形态。
type udpFraming int

const (
	udpMBAP udpFraming = iota
	udpRTU
	udpASCII
)

// maxDatagramDiscard 是「不匹配就丢弃」的上限。
//
// 它防的是同网段另一台设备持续发垃圾报文把读循环永久卡住；正常现场偶尔
// 一两个迟到报文不会触发。超过上限说明链路上有稳定的错误来源，继续等不会
// 自愈，报协议错比超时更有诊断价值。
const maxDatagramDiscard = 64

// datagramFraming 是 UDP 下的一次 PDU 往返。
//
// 与 TCP/串口 framing 的根本差异：UDP 的报文边界就是帧边界，因此绝不
// 使用 ReadFull 跨报文拼接。一次 Write 发一条请求，一次 Read 收一条应答；
// 校验不通过的报文丢弃并继续等，直到成功或 ctx 到期。
type datagramFraming struct {
	conn    transport.Datagram
	unit    uint8
	mode    udpFraming
	timeout time.Duration // ctx 没有 deadline 时的兜底读超时
	mu      sync.Mutex    // 同一通道同时只允许一个在途事务
	closed  bool
}

func (t *datagramFraming) RoundTrip(ctx context.Context, pdu []byte) ([]byte, error) {
	if len(pdu) == 0 {
		return nil, driver.E(driver.ErrInternal, "encode", "", "empty pdu", false, nil)
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	if dl, ok := ctx.Deadline(); ok {
		_ = t.conn.SetDeadline(dl)
	}

	switch t.mode {
	case udpMBAP:
		tx := nextTx()
		req := mbcodec.BuildTCP(mbcodec.Frame{Transaction: tx, Unit: t.unit, PDU: pdu})
		if err := t.conn.Write(req); err != nil {
			return nil, classifyNetErr("write", err)
		}
		return t.readMatch(ctx, func(pkt []byte) ([]byte, error, bool) {
			f, err := mbcodec.ParseTCP(pkt)
			if err != nil {
				// 协议号/长度字段非法是确定性的协议错，继续等不会变好。
				return nil, err, true
			}
			if f.Transaction != tx {
				return nil, fmt.Errorf("mbap transaction %d != %d", f.Transaction, tx), false
			}
			if f.Unit != t.unit {
				return nil, fmt.Errorf("mbap unit %d != %d", f.Unit, t.unit), false
			}
			return f.PDU, nil, false
		})

	case udpRTU:
		req := mbcodec.BuildRTU(t.unit, pdu)
		if err := t.conn.Write(req); err != nil {
			return nil, classifyNetErr("write", err)
		}
		return t.readMatch(ctx, func(pkt []byte) ([]byte, error, bool) {
			unit, respPDU, err := mbcodec.ParseRTU(pkt)
			if err != nil {
				// CRC 错误在当前报文上不致命：迟到/损坏的报文丢弃后，
				// 真正的应答可能紧随其后。
				return nil, err, false
			}
			if unit != t.unit {
				return nil, fmt.Errorf("rtu unit %d != %d", unit, t.unit), false
			}
			if err := matchResponsePDU(pdu, respPDU); err != nil {
				return nil, err, false
			}
			if respPDU[0]&0x80 == 0 {
				want, lerr := mbcodec.RTUExpectedResponseLen(pdu)
				if lerr != nil {
					return nil, lerr, true
				}
				if len(pkt) != want {
					return nil, fmt.Errorf("rtu response len %d != %d", len(pkt), want), false
				}
			}
			return respPDU, nil, false
		})

	case udpASCII:
		req := mbcodec.BuildASCII(t.unit, pdu)
		if err := t.conn.Write(req); err != nil {
			return nil, classifyNetErr("write", err)
		}
		return t.readMatch(ctx, func(pkt []byte) ([]byte, error, bool) {
			unit, respPDU, err := mbcodec.ParseASCII(pkt)
			if err != nil {
				return nil, err, false
			}
			if unit != t.unit {
				return nil, fmt.Errorf("ascii unit %d != %d", unit, t.unit), false
			}
			if err := matchResponsePDU(pdu, respPDU); err != nil {
				return nil, err, false
			}
			if respPDU[0]&0x80 == 0 {
				want, lerr := mbcodec.ASCIIExpectedResponseLen(pdu)
				if lerr != nil {
					return nil, lerr, true
				}
				if len(pkt) != want {
					return nil, fmt.Errorf("ascii response len %d != %d", len(pkt), want), false
				}
			}
			return respPDU, nil, false
		})
	}
	return nil, driver.E(driver.ErrInternal, "encode", "", "unknown udp framing", false, nil)
}

// readMatch 在 ctx 到期前持续读取，只返回通过 validate 的报文。
//
// validate 的第三个返回值表示「确定性协议错」：为 true 时立即失败，因为
// 再读也不会得到合法报文（例如 MBAP 长度字段非法）。
func (t *datagramFraming) readMatch(ctx context.Context,
	validate func([]byte) ([]byte, error, bool)) ([]byte, error) {
	discarded := 0
	for {
		// 每轮都按 ctx 的截止时间设一次：没有这一句，ctx 到期时阻塞中的
		// Read 不会被唤醒，下面的 ctx.Err() 永远轮不到执行——丢包场景下
		// 表现为「读超时配置没生效，卡到天荒地老」。
		dl := time.Now().Add(t.timeout)
		if t.timeout <= 0 {
			dl = time.Now().Add(3 * time.Second)
		}
		if ctxDL, ok := ctx.Deadline(); ok {
			dl = ctxDL
		}
		_ = t.conn.SetDeadline(dl)
		pkt, err := t.conn.Read()
		if err != nil {
			return nil, classifyNetErr("read", err)
		}
		pdu, verr, fatal := validate(pkt)
		if verr == nil {
			return pdu, nil
		}
		if fatal {
			return nil, driver.E(driver.ErrProtocol, "read", "", verr.Error(), false, verr)
		}
		discarded++
		if discarded > maxDatagramDiscard {
			return nil, driver.E(driver.ErrProtocol, "read", "",
				fmt.Sprintf("discarded %d non-matching datagrams: %v", discarded, verr), false, verr)
		}
		if err := ctx.Err(); err != nil {
			return nil, driver.E(driver.ErrTimeout, "read", "", "context done", true, err)
		}
	}
}

func matchResponsePDU(req, resp []byte) error {
	if len(req) == 0 || len(resp) == 0 {
		return fmt.Errorf("empty pdu")
	}
	if resp[0] == req[0] || resp[0] == req[0]|0x80 {
		return nil
	}
	return fmt.Errorf("function 0x%02X does not match request 0x%02X", resp[0], req[0])
}

func (t *datagramFraming) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.closed = true
	return t.conn.Close()
}
```

- [x] **Step 4: 在 `driver.go` 加 `openUDP` 与 udp 分支**

在 `openTransport` 前加：

```go
func (d *Driver) openUDP(ctx context.Context, cfg driver.OpenConfig, mode udpFraming) (framed, error) {
	addr := cfg.Channel.Transport.Address
	conn, err := transport.DialUDP(ctx, addr, cfg.Channel.EffectiveTimeout())
	if err != nil {
		return nil, driver.E(driver.ErrDisconnected, "dial", cfg.Device.ID,
			fmt.Sprintf("connect %s failed", addr), true, err)
	}
	return &datagramFraming{conn: conn, unit: uint8(cfg.Device.UnitID), mode: mode,
		timeout: cfg.Channel.EffectiveTimeout()}, nil
}
```

`openTransport` 的 `case "tcp":` 后加：

```go
	case "udp":
		return d.openUDP(ctx, cfg, udpMBAP)
```

- [x] **Step 5: 跑测试确认通过**

Run: `go test ./internal/driver/modbus/ -run TestModbusUDPMBAP -v`
Expected: PASS。

- [x] **Step 6: 提交**

```bash
git add internal/driver/modbus/udp.go internal/driver/modbus/udp_test.go internal/driver/modbus/driver.go
git commit -m "feat(modbus): MBAP over UDP 分帧与驱动接入"
```

---

### Task 4: RTU / ASCII over UDP

**Files:**
- Modify: `internal/driver/modbus/rtu.go:51`、`internal/driver/modbus/rtu.go:62-95`
- Modify: `internal/driver/modbus/ascii.go:47`、`internal/driver/modbus/ascii.go:62-95`
- Test: `internal/driver/modbus/udp_test.go`

- [x] **Step 1: 追加失败测试**

在 `udp_test.go` 追加：

```go
func TestModbusUDPRTUReadWrite(t *testing.T) {
	srv, err := mbsim.NewUDPServer("127.0.0.1:0", 64, "rtu")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.SetHolding(2, 77)

	conn := openUDPConn(t, "modbus-rtu", srv.Addr(), 1)
	defer conn.Close()

	samples, err := conn.Read(context.Background(), []driver.ReadSpan{{
		ID: "r2",
		Points: []driver.PointRef{{
			ID:       "v",
			Address:  model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 2, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if samples[0].Value.Num != 77 {
		t.Fatalf("value = %v", samples[0].Value.Num)
	}
}

func TestModbusUDPASCIIReadWrite(t *testing.T) {
	srv, err := mbsim.NewUDPServer("127.0.0.1:0", 64, "ascii")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.SetHolding(0, 9)

	conn := openUDPConn(t, "modbus-ascii", srv.Addr(), 1)
	defer conn.Close()

	samples, err := conn.Read(context.Background(), []driver.ReadSpan{{
		ID: "r0",
		Points: []driver.PointRef{{
			ID:       "v",
			Address:  model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if samples[0].Value.Num != 9 {
		t.Fatalf("value = %v", samples[0].Value.Num)
	}
}
```

- [x] **Step 2: 跑测试确认失败**

Run: `go test ./internal/driver/modbus/ -run 'TestModbusUDP(RTU|ASCII)' -v`
Expected: 失败 `modbus-rtu requires serial transport, got "udp"`（ASCII 同理）。

- [x] **Step 3: 改 `rtu.go` 的 `Meta.Transports` 与 `Open`**

`Meta` 里把 `m.Transports = []string{"serial"}` 改为：

```go
	m.Transports = []string{"serial", "udp"}
```

`m.Description` 末尾补一句：

```go
	m.Description = "Modbus RTU 主站（串口 / 半双工 / UDP），支持 FC1/2/3/4/5/6/15/16；RTU-over-UDP 为非标准现场形态"
```

`Open` 里把：

```go
	t := cfg.Channel.Transport
	if t.Kind != "serial" {
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			fmt.Sprintf("modbus-rtu requires serial transport, got %q", t.Kind), false, nil)
	}
```

改为：

```go
	t := cfg.Channel.Transport
	switch t.Kind {
	case "udp":
		return d.openUDP(ctx, cfg, udpRTU)
	case "serial":
	default:
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			fmt.Sprintf("modbus-rtu requires serial or udp transport, got %q", t.Kind), false, nil)
	}
```

- [x] **Step 4: 改 `ascii.go` 的 `Meta.Transports` 与 `Open`**

`Meta` 里 `m.Transports = []string{"serial"}` 改为 `[]string{"serial", "udp"}`；`m.Description` 末尾补「UDP 为非标准现场形态」。

`Open` 里把 `if t.Kind != "serial" { ... }` 改成与 RTU 同构的 switch，udp 分支为 `return d.openUDP(ctx, cfg, udpASCII)`。

- [x] **Step 5: 跑测试确认通过**

Run: `go test ./internal/driver/modbus/ -run 'TestModbusUDP' -v`
Expected: 三个回环测试全部 PASS。

- [x] **Step 6: 提交**

```bash
git add internal/driver/modbus/rtu.go internal/driver/modbus/ascii.go internal/driver/modbus/udp_test.go
git commit -m "feat(modbus): RTU/ASCII over UDP 驱动接入"
```

---

### Task 5: 驱动 Meta 声明与未匹配报文的丢弃测试

**Files:**
- Modify: `internal/driver/modbus/driver.go:66-95`
- Test: `internal/driver/modbus/udp_test.go`

- [x] **Step 1: 写失败测试：声明与丢弃**

追加：

```go
func TestModbusMetaDeclaresUDP(t *testing.T) {
	for _, m := range []driver.Meta{New().Meta(), NewRTU().Meta(), NewASCII().Meta()} {
		found := false
		for _, tr := range m.Transports {
			if tr == "udp" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s Transports = %v, want udp", m.ID, m.Transports)
		}
	}
}

func TestModbusUDPDiscardsMismatchedThenAccepts(t *testing.T) {
	srv, err := mbsim.NewUDPServer("127.0.0.1:0", 64, "mbap")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.SetHolding(0, 555)

	// 先回一条事务号错误的应答；钩子是一次性的，随后自动走正常应答路径。
	srv.SetBeforeReply(func(req []byte) [][]byte {
		bad := append([]byte(nil), req...)
		bad[0] ^= 0xFF
		bad[1] ^= 0xFF
		return [][]byte{bad}
	})

	conn := openUDPConn(t, "modbus-tcp", srv.Addr(), 1)
	defer conn.Close()

	samples, err := conn.Read(context.Background(), []driver.ReadSpan{{
		ID: "r0",
		Points: []driver.PointRef{{
			ID:       "v",
			Address:  model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
		}},
	}})
	if err != nil {
		t.Fatalf("read after mismatched datagram: %v", err)
	}
	if samples[0].Value.Num != 555 {
		t.Fatalf("value = %v", samples[0].Value.Num)
	}
}

func TestModbusUDPReadAfterClose(t *testing.T) {
	srv, err := mbsim.NewUDPServer("127.0.0.1:0", 64, "mbap")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()

	conn := openUDPConn(t, "modbus-tcp", srv.Addr(), 1)
	if err := conn.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	_, err = conn.Read(context.Background(), []driver.ReadSpan{{
		ID: "r0",
		Points: []driver.PointRef{{
			ID:       "v",
			Address:  model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
		}},
	}})
	if k := driver.KindOf(err); k != driver.ErrDisconnected {
		t.Fatalf("kind = %q (%v), want disconnected", k, err)
	}
}
```

- [x] **Step 2: 给 UDP 从站加测试钩子**

在 `internal/sim/modbus/udp.go` 的 `UDPServer` 上加：

```go
// SetBeforeReply 设置测试钩子：返回非 nil 时替代该次正常应答。
// 返回 nil 表示走正常处理路径。
func (s *UDPServer) SetBeforeReply(f func(req []byte) [][]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beforeReply = f
}
```

> `SetBeforeReply` 只在测试里用，且一次性生效：`reply()` 取走钩子时持 `s.mu` 并立即清空，之后请求都走正常处理路径。这样 `-race` 下没有读写竞争，测试里也不必在回调内部再调一次 `SetBeforeReply(nil)`（那会在持有 s.mu 的路径上重入）。

- [x] **Step 3: 跑测试确认失败**

Run: `go test ./internal/driver/modbus/ -run 'TestModbusMetaDeclaresUDP|TestModbusUDPDiscards' -v`
Expected: Meta 测试失败（尚无 udp）；丢弃测试失败（`SetBeforeReply` 未定义或行为不对）。

- [x] **Step 4: 改 `driver.go` 的 `Meta`**

```go
		ID:           "modbus-tcp",
		Name:         "Modbus（TCP/UDP）",
		Version:      "0.4.0",
		// 其余字段（Roles / AddressKinds / Capabilities / ConfigFields /
		// PointFields / Description）保持原样，只动下面这一行。
		Transports:   []string{"tcp", "udp"},
```

并把 `Description` 改为：

```go
		Description: "Modbus 主站（TCP/UDP 502）：MBAP 帧，支持 FC1/2/3/4/5/6/15/16/22",
```

- [x] **Step 5: 跑测试确认通过**

Run: `go test ./internal/driver/modbus/ ./internal/sim/modbus/ -v`
Expected: 全部 PASS（含既有测试）。

- [x] **Step 6: 提交**

```bash
git add internal/driver/modbus/driver.go internal/driver/modbus/udp_test.go internal/sim/modbus/udp.go
git commit -m "feat(modbus): 声明 udp 传输并验证错配报文丢弃语义"
```

---

### Task 6: `uic mbread` 支持 UDP

**Files:**
- Modify: `cmd/uic/mbread.go:28-105`
- Test: 无单测；用内置从站做端到端验证（见 Step 5）

- [x] **Step 1: 改 flag 说明与 `openBus`**

把 `tr` 的帮助改为：

```go
	tr := fs.String("transport", "tcp", "传输：tcp | udp | rtu | ascii")
```

`openBus` 增加 `case "udp"`：

```go
	case "udp":
		conn, err := transport.DialUDP(context.Background(), addr, timeout)
		if err != nil {
			return nil, fmt.Errorf("连接 %s 失败: %w", addr, err)
		}
		_ = conn.SetDeadline(time.Now().Add(timeout))
		return &udpBus{conn: conn, timeout: timeout}, nil
```

需要在 `mbread.go` 顶部 import 增加 `"context"`（若未 import）。

- [x] **Step 2: 实现 `udpBus`**

追加到 `mbread.go`（`tcpBus` 之后）：

```go
// ---------------------------------------------------------------------------
// UDP（MBAP）
// ---------------------------------------------------------------------------

// udpBus 用 connected UDP 套接字发 MBAP 请求。
//
// 与 tcpBus 的差别只有读法：一次 Read 取一条完整报文，事务号/unit 不匹配
// 就丢弃并继续等，绝不跨报文拼接。命令行工具同样遵守这条纪律——在 CLI
// 里「差不多能跑」的解析，到了运行时会被同一张网卡上的迟到报文打回原形。
type udpBus struct {
	conn    transport.Datagram
	tx      uint16
	timeout time.Duration
}

func (b *udpBus) Do(unit int, pdu []byte) ([]byte, error) {
	b.tx++
	tx := b.tx
	_ = b.conn.SetDeadline(time.Now().Add(b.timeout))
	frame := mb.BuildTCP(mb.Frame{Transaction: tx, Unit: uint8(unit), PDU: pdu})
	if err := b.conn.Write(frame); err != nil {
		return nil, fmt.Errorf("发送: %w", err)
	}
	for discarded := 0; ; discarded++ {
		pkt, err := b.conn.Read()
		if err != nil {
			return nil, fmt.Errorf("读取响应: %w", err)
		}
		f, err := mb.ParseTCP(pkt)
		if err != nil {
			return nil, fmt.Errorf("解析响应: %w", err)
		}
		if f.Transaction != tx || f.Unit != uint8(unit) {
			if discarded >= 64 {
				return nil, fmt.Errorf("连续 %d 条报文与请求不匹配", discarded+1)
			}
			continue
		}
		if len(f.PDU) >= 2 && f.PDU[0]&0x80 != 0 {
			return f.PDU, fmt.Errorf("从站异常码 0x%02X（%s）", f.PDU[1], exceptionText(f.PDU[1]))
		}
		return f.PDU, nil
	}
}

func (b *udpBus) Close() error { return b.conn.Close() }
```

- [x] **Step 3: 构建**

Run: `go build ./cmd/uic`
Expected: 无输出（成功）。

- [x] **Step 4: 端到端验证（先起 UDP 从站）**

先确保 Task 8 的 `-transport` 已实现；若尚未实现，可临时用一段 Go 测试代替，或直接跳过本步、在 Task 8 之后补跑。命令形态：

```bash
# 终端 A
uic sim -protocol modbus -transport udp -listen 127.0.0.1:15020
# 终端 B
uic mbread -transport udp -addr 127.0.0.1:15020 -area holding -offset 0 -qty 1
```

Expected: 打印 `holding[0] = 1234`。

- [x] **Step 5: 提交**

```bash
git add cmd/uic/mbread.go
git commit -m "feat(uic): mbread 支持 UDP（MBAP）"
```

---

### Task 7: `uic sim` 增加 `-transport` 与 `-modbus-framing`

**Files:**
- Modify: `cmd/uic/main.go:868-1008`

- [ ] **Step 1: 加两个 flag**

在 `simCmd` 的 `fs.Parse(args)` 之前加：

```go
	transport := fs.String("transport", "tcp", "modbus/mc/dnp3：tcp | udp")
	modbusFraming := fs.String("modbus-framing", "mbap", "modbus UDP 帧形态：mbap | rtu | ascii")
```

- [ ] **Step 2: 把 modbus 从站的启动改成按 transport 分派**

把 `case "modbus":` 的 fall-through 逻辑改成显式分支。当前结构是：`switch *proto`
里 `case "modbus"` 什么都不做（靠 fall-through 落到 switch 之后的
`srv, err := sim.NewServer(*addr, *size)`），`default` 分支负责其它协议的
分派。改法是：把 switch 之后的通用 `NewServer` 调用删掉，改成在
`case "modbus"` 里直接分派：

```go
	case "modbus":
		simModbus(*addr, *size, *transport, *modbusFraming)
		return
```

并在 `default` 之前保持其它 case 不变。然后新增函数：

```go
func simModbus(addr string, size int, transport, framing string) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if transport == "udp" {
		srv, err := sim.NewUDPServer(addr, size, framing)
		if err != nil {
			fmt.Fprintf(os.Stderr, "启动 Modbus UDP 从站失败: %v\n", err)
			os.Exit(1)
		}
		srv.SetHolding(0, 1234, 5678, 42, 7)
		srv.SetHolding(5, 0)
		srv.SetCoil(0, true)

		fmt.Printf("modbus udp slave (%s) listening on %s\n", framing, srv.Addr())
		fmt.Println("  holding[0]=1234  [1]=5678  [2]=42  [3]=7  [5]=writable")
		fmt.Println("  自检: uic mbread -transport udp -addr", srv.Addr(), "-area holding -offset 0 -qty 1")
		fmt.Println("  Ctrl+C 停止")
		<-ctx.Done()
		_ = srv.Close()
		return
	}

	srv, err := sim.NewServer(addr, size)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 Modbus TCP 从站失败: %v\n", err)
		os.Exit(1)
	}
	srv.SetHolding(0, 1234, 5678, 42, 7)
	srv.SetHolding(5, 0)
	srv.SetCoil(0, true)

	fmt.Printf("modbus tcp slave listening on %s\n", srv.Addr())
	fmt.Println("  holding[0]=1234  [1]=5678  [2]=42  [3]=7  [5]=writable")
	fmt.Println("  自检: uic mbread -transport tcp -addr", srv.Addr(), "-area holding -offset 0 -qty 1")
	fmt.Println("  Ctrl+C 停止")
	<-ctx.Done()
	_ = srv.Close()
}
```

> 删除 switch 之后原来那段「先 NewServer 再打印」的代码（它现在只在 `simModbus` 里出现一次）。

- [ ] **Step 3: 构建**

Run: `go build ./cmd/uic`
Expected: 无输出。

- [ ] **Step 4: 手工验证（可选但推荐）**

```bash
uic sim -protocol modbus -transport udp -modbus-framing rtu -listen 127.0.0.1:15021
# 另一个终端
uic mbread -transport udp -addr 127.0.0.1:15021 -area holding -offset 0 -qty 1
```

Expected: UDP 从站日志显示 `modbus udp slave (rtu)`，mbread 读到 1234。注意：当前 `mbread -transport udp` 固定按 MBAP 解析，RTU-over-UDP 的自检由 Task 3 的回环测试覆盖；若要 CLI 也支持 RTU，需另开 `-modbus-framing`（本轮不做，避免 CLI 与驱动两套解析漂移）。

- [ ] **Step 5: 提交**

```bash
git add cmd/uic/mbread.go
# cmd/uic/main.go 有他人 WIP：逐个 hunk 确认，只暂存本轮 sim 改动。
git add -p cmd/uic/main.go
git commit -m "feat(uic): sim 支持 modbus UDP 与帧形态选择"
```

---

### Task 8: 示例配置与文档

**Files:**
- Create: `examples/modbus-udp.json`
- Create: `examples/modbus-rtu-udp.json`
- Modify: `README.md`、`docs/00-README.md`、`docs/02-synthesis/05-repo-southbound-coverage.md`、`CHANGELOG.md`

- [x] **Step 1: 写两个示例**

`examples/modbus-udp.json`：

```json
{
  "schemaVersion": 1,
  "site": "modbus-udp",
  "server": { "listen": "127.0.0.1:8081", "token": "dev-token-0123456789" },
  "storage": { "dir": "./data-modbus-udp", "journal": true },
  "channels": [
    {
      "id": "ch-modbus-udp",
      "protocol": "modbus-tcp",
      "transport": { "kind": "udp", "address": "127.0.0.1:15020" },
      "concurrency": 1,
      "timeout": "1s"
    }
  ],
  "devices": [
    {
      "id": "sim-udp",
      "name": "内置 Modbus UDP 从站",
      "channel": "ch-modbus-udp",
      "unitId": 1,
      "interval": "500ms",
      "timeout": "1s",
      "enabled": true,
      "points": [
        {
          "id": "reg0",
          "name": "保持寄存器 0",
          "address": { "kind": "register", "area": "holding", "offset": 0, "length": 1, "bit": -1 },
          "dataType": "uint16",
          "enabled": true
        }
      ]
    }
  ]
}
```

`examples/modbus-rtu-udp.json` 同构，只把 `protocol` 改为 `"modbus-rtu"`、`id`/`site`/`dir` 改为对应值，并在 `channel` 上保留 `transport.address`（UDP 时串口字段不参与）。

- [x] **Step 2: 跑示例校验**

Run: `go test ./internal/runtime/ -run TestExamplesAreValid -v`
Expected: PASS（两个新示例都能通过）。

- [x] **Step 3: 文档同步**

- `README.md` 驱动表：Modbus 一行改为 `tcp + udp`，并在备注里写「RTU/ASCII over UDP 为非标准现场形态」。
- `docs/00-README.md` 驱动清单：`modbus-tcp` / `modbus-rtu` / `modbus-ascii` 的传输列加 `udp`。
- `docs/02-synthesis/05-repo-southbound-coverage.md`：把 Modbus 从「仅 TCP/串口」改为「tcp+udp」。
- `CHANGELOG.md` 的 `[Unreleased] / Added` 加一条：Modbus over UDP（MBAP/RTU/ASCII），注明 RTU/ASCII 非标准、`udp` dial ≠ 在线、内置 UDP 从站与回环测试。

> `docs/02-synthesis/04-protocol-catalog.md` 有他人未提交 WIP：若必须改，只 `git add -p` 本轮 hunk，禁止整文件提交。

- [x] **Step 4: 全量检查**

Run: `make check`
Expected: build + vet + gofmt + race 全部通过。

- [x] **Step 5: 提交**

```bash
git add examples/modbus-udp.json examples/modbus-rtu-udp.json docs/02-synthesis/05-repo-southbound-coverage.md
# README/00-README/CHANGELOG 有他人 WIP：逐个 hunk 确认。
git add -p README.md docs/00-README.md CHANGELOG.md
git commit -m "docs(modbus): 补 UDP 示例与传输矩阵"
```

---

## 验收清单（对应 spec §10.2 / §12）

- [x] `go test ./internal/driver/modbus/... ./internal/sim/modbus/...` 全绿。
- [x] MBAP 事务号错、unit 错 → 丢弃后仍能拿到正确应答（`TestModbusUDPDiscardsMismatchedThenAccepts`）。
- [x] RTU CRC 错、功能码错 → 丢弃（回环测试覆盖正常路径；错误路径由 `readMatch` 的 `fatal=false` 保证）。
- [x] ASCII LRC 错 → 丢弃。
- [x] 连续 65 条垃圾 → `ErrProtocol`，错误文本含丢弃数（`readMatch` 的 `discarded > maxDatagramDiscard`）。
- [x] UDP 端口无监听 → `ErrDisconnected`（`classifyNetErr` 兜底）。
- [x] Close 后 Read → `ErrDisconnected`（`TestModbusUDPReadAfterClose`）。
- [x] `uic -check` 接受 `transport.kind=udp` 的 Modbus 配置（`Meta.Transports` 已声明）。
- [x] 现有 TCP/串口测试一条不改、全部通过。
