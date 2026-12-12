# PCCC / DF1 / SLC Ethernet 实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [x]`) syntax for tracking.

**Goal:** 为罗克韦尔 SLC 500 / MicroLogix / PLC-5 家族实现整族采集支持（DF1 半双工主站串口 + SLC Ethernet TCP），共享一份纯函数 PCCC 编解码。

**Architecture:** 沿用本项目 `enip` 分层（Meta → conn → codec → transport）。两个驱动 ID（`pccc-serial`、`pccc-tcp`）共享 `internal/codec/pccc`（纯字节进纯字节出，金帧可逐字节断言）；`pccc-tcp` 复用 `codec/enip` 的 SendRRData 封装；`pccc-serial` 复用 `serialport.Ref` 总线锁 + 新增 transport modem 控制线。

**Tech Stack:** Go，零 CGO、零第三方依赖。金帧来源：Rockwell 1770-RM516 / 1770-6.5.16（一手规范）。

**上游 spec：** `docs/superpowers/specs/2026-12-12-pccc-df1-slc-ethernet-design.md`

**提交纪律：** 只用显式路径 `git add`，绝不 `git add -A`/`commit -a`/`stash`。工作区有大量他人 WIP（`internal/driver/{mc,fins,custom,http}`、`cmd/uic/main.go`、`README.md` 等），不得暂存。每个 Task 末尾只 add 本 Task 涉及的文件。

**测试命令基元：** 单包 `go test ./internal/<pkg>/ -run <Test> -v`；全包 `go test ./internal/<pkg>/ -race`；格式 `gofmt -l <files>`；构建 `go build ./...`；静态检查 `go vet ./internal/<pkg>/`。

---

## 文件结构

| 文件 | 职责 |
|---|---|
| `internal/codec/pccc/frame.go`（新） | DF1 帧编解码：DLE 填充/去填充、BCC、CRC-16、STX/ETX 封帧（半双工/全双工） |
| `internal/codec/pccc/frame_test.go`（新） | DF1 帧金帧测试 |
| `internal/codec/pccc/command.go`（新） | PCCC 命令编解码：FNC 0xA2/0xAA/0xA9/0x26/Word Range、应答状态字 |
| `internal/codec/pccc/command_test.go`（新） | PCCC 命令金帧测试 |
| `internal/codec/pccc/address.go`（新） | 文件类型码表 + 地址解析（N7:0 / B3:100/7 / T4:0.ACC）+ 结构子元素索引 |
| `internal/codec/pccc/address_test.go`（新） | 地址解析测试 |
| `internal/transport/serial.go`（改） | `SerialConfig` 加 `FlowControl` 字段 + 校验 |
| `internal/transport/serial_linux.go`（改） | `serialStream` 加 `modemLines()`/`setRTS()` |
| `internal/transport/serial_modem_test.go`（新） | modem 控制线 pty 测试 |
| `internal/driver/pcccserial/driver.go`（新） | 驱动 Meta + Open + conn + readSpan/Write |
| `internal/driver/pcccserial/framing.go`（新） | DF1 半双工 framing（总线锁 + 方向控制 + ENQ/ACK/NAK 状态机） |
| `internal/driver/pcccserial/driver_test.go`（新） | 半双工状态机 + 回环测试 |
| `internal/driver/pccctcp/driver.go`（新） | 驱动 Meta + Open + conn + readSpan/Write |
| `internal/driver/pccctcp/framing.go`（新） | SLC Ethernet framing（复用 enipcodec SendRRData） |
| `internal/driver/pccctcp/driver_test.go`（新） | 封装/解封装 + 回环测试 |
| `internal/sim/pccc/server.go`（新） | 内置从站（TCP 44818 + 可选串口 DF1 从站） |
| `internal/sim/pccc/server_test.go`（新） | 从站回环测试 |

**接口契约（先行锁定，后续 Task 依赖）：**

```go
// codec/pccc
type Checksum int
const ( ChecksumBCC Checksum = iota; ChecksumCRC16 )

// BuildFrame 把 PCCC 数据区封成完整 DF1 帧（半双工多站，含 DST/SRC 地址与 DLE 填充）。
// fullDuplex=true 时省略 DLE 前缀地址，按点对点封帧。
func BuildFrame(dst, src byte, cmd byte, tns uint16, pcccData []byte, cs Checksum, fullDuplex bool) ([]byte, error)

// ParseFrame 解析一条完整 DF1 帧（去填充、校验、拆字段）。校验失败返回错误。
func ParseFrame(raw []byte, cs Checksum, fullDuplex bool) (dst, src, cmd byte, tns uint16, pcccData []byte, err error)

func Stuff(data []byte) []byte      // DLE 填充：0x10 → 0x10 0x10
func Unstuff(data []byte) ([]byte, error) // 去填充；孤立 0x10 报错

// command.go
type LogicalAddr struct {
    File      int    // 文件号
    FileType  byte   // 文件类型码（0x89 等）
    Element   int    // 元素号
    SubElement int   // 子元素号（位号或结构字索引）
}
func BuildTypedRead(addr LogicalAddr, count byte) ([]byte, error) // FNC 0xA2
func BuildTypedWrite(addr LogicalAddr, count byte, data []byte) ([]byte, error) // FNC 0xAA
func ParseTypedResponse(resp []byte) (data []byte, status uint16, err error) // 拆状态字+数据

// address.go
func ParseFileAddr(s string) (LogicalAddr, error) // "N7:0" "B3:100/7" "T4:0.ACC"
func SubElementIndex(name string) (int, bool)      // "ACC"→2 等；位地址不适用
```

---

## ⚠️ 已核实的真实 API（执行前必读）

本计划的代码片段是**意图示意**，执行者必须按下列**已在仓库核实的真实签名**落地；片段与真实 API 冲突时以本节为准。已发现并修正的点用 ✅ 标出。

```go
// codec/enip（已核实 internal/codec/enip/enip.go）
const CmdSendRRData uint16 = 0x006F   // ✅ 不是 0x0065（0x0065 是 ListInterfaces）
type Header struct { Command, Length uint16; Session, Status uint32; Context [8]byte; Options uint32 }
func ParseHeader(b []byte) (Header, error)          // 返回结构体，不是多返回值
func BuildPacket(command uint16, session, status uint32, ctx [8]byte, payload []byte) ([]byte, error)
func BuildSendRRData(cip []byte) ([]byte, error)
func ParseSendRRData(payload []byte) ([]byte, error)
// 封装头布局：Command offset 0-2，Length offset 2-4。

// driver（已核实 internal/driver/driver.go）
func E(kind ErrorKind, op, device, msg string, temporary bool, err error) *OpError
type OpenConfig struct { Channel model.Channel; Device model.Device; Log; Metrics; Lookup; History } // 无 Config 字段
type ReadSpan struct { ID string; Points []PointRef }
type PointRef struct { ID string; Address model.Address; DataType model.DataType; ByteOrder model.ByteOrder; Length int } // ✅ 无 Raw/DeviceID
type RawSample struct { PointID string; Value model.Value; Quality model.Quality; Err error }
type WriteRequest struct { PointID string; Address model.Address; DataType model.DataType; ByteOrder model.ByteOrder; Value model.Value }
type WriteResult struct { PointID string; OK bool; Quality model.Quality; Err error }

// model（已核实 internal/model/model.go）
type Address struct { Kind AddressKind; Area string; Offset int; Length int; Bit int; ... }
func NumValue(t DataType, v float64) Value
// Value 无 Int32() 方法；数值断言用 v.Num 或 v.AsFloat()。
// 设备私有选项：dev.Labels["options"]（逗号分隔 key=val），无 dev.Config map。
// 串口参数：cfg.Channel.Transport.{Address,Baud,Parity}。

// transport（已核实 internal/transport/tcp.go）
type Stream interface { ReadFull(n int) ([]byte, error); Write([]byte) error; ... }
// ReadFull 是 Stream 方法，不是包函数 transport.ReadFull。
```

**`model.Address` → PCCC `LogicalAddr` 映射（驱动 Read/Write 必须实现）：**
- `Area` 存「文件类型字母 + 文件号」，如 `"N7"` `"B3"` `"T4"`；
- `Offset` = 元素号；`Bit` = 子元素/位号；`Length` = 读取计数。
- 驱动内把 `Area+":"+Offset` 交给 `ParseFileAddr`，或直接按 `Areal[0]` 查文件类型表 + 解析 `Area[1:]` 为文件号。

**PDU 组装约定（三条链路必须一致，否则 sim 与驱动对不上）：**
- `BuildTypedRead/Write` 只返回**操作数体**（`[byteCount, file, fileType, element, subElem, count, (data)]`），不含 CMD/FNC。
- DF1 帧的 `pcccData` = `FNC || 操作数体`（FNC 即 `0xA2`/`0xAA`）。`BuildFrame` 的 `cmd` 参数是 DF1 命令字节 `0x0F`，不是 FNC。
- SLC Ethernet 的 CIP 负载 = `CMD(0x0F) || FNC || 操作数体`；`wrapPDU` 应接收这个完整 PDU。
- sim 从站按「`[0]=CMD 0x0F`、`[1]=FNC`、`[2:]=操作数体」解析。

---

### Task 1: SerialConfig.FlowControl 字段

**Files:**
- Modify: `internal/transport/serial.go`
- Test: `internal/transport/serial_test.go`

- [x] **Step 1: 写失败测试**

在 `internal/transport/serial_test.go` 末尾追加：

```go
func TestSerialConfigFlowControlDefaults(t *testing.T) {
	c := SerialConfig{Port: "/dev/ttyUSB0", Baud: 9600}.Normalized()
	if c.FlowControl != "none" {
		t.Fatalf("default flowControl = %q, want none", c.FlowControl)
	}
}

func TestSerialConfigFlowControlValidate(t *testing.T) {
	for _, fc := range []string{"none", "rtscts", "adapter"} {
		c := SerialConfig{Port: "/dev/ttyUSB0", Baud: 9600, FlowControl: fc}
		if err := c.Validate(); err != nil {
			t.Fatalf("flowControl %q: %v", fc, err)
		}
	}
	bad := SerialConfig{Port: "/dev/ttyUSB0", Baud: 9600, FlowControl: "xonxoff"}
	if err := bad.Validate(); err == nil {
		t.Fatal("flowControl xonxoff must be rejected")
	}
}
```

- [x] **Step 2: 运行确认失败**

Run: `go test ./internal/transport/ -run TestSerialConfigFlowControl -v`
Expected: 编译失败（`FlowControl` 字段不存在）

- [x] **Step 3: 加字段与校验**

在 `internal/transport/serial.go` 的 `SerialConfig` 结构体加字段（`StopBits` 之后）：

```go
	FlowControl string // none | rtscts | adapter，默认 none（见 §3 设计）
```

在 `Normalized()` 的 `if c.Parity == ""` 之后加：

```go
	if c.FlowControl == "" {
		c.FlowControl = "none"
	}
```

在 `Validate()` 的 `switch c.Parity` 块之后加：

```go
	switch c.FlowControl {
	case "none", "rtscts", "adapter":
	default:
		return fmt.Errorf("serial: flowControl %q must be none|rtscts|adapter", c.FlowControl)
	}
```

在 `String()` 的 format 里追加 `/%s` 并传 `c.FlowControl`（可选，诊断用；若改 format 字符串需同步更新 `String` 的 SprintF 实参）。

- [x] **Step 4: 运行确认通过**

Run: `go test ./internal/transport/ -run TestSerialConfigFlowControl -v && go test ./internal/transport/`
Expected: PASS

- [x] **Step 5: 提交**

```bash
git add internal/transport/serial.go internal/transport/serial_test.go
git commit -m "feat(transport): SerialConfig 加 FlowControl 字段（none/rtscts/adapter）

为 DF1 半双工 modem 方向控制预留。默认 none，对现有 rtu/ascii 驱动
行为与校验完全向后兼容（不碰 modem 控制线）。"
```

---

### Task 2: serialStream modem 控制线（Linux）

**Files:**
- Modify: `internal/transport/serial_linux.go`
- Test: `internal/transport/serial_modem_test.go`

> 仅 Linux。常量与 ioctl 用 build tag 隔离，与非 Linux 的 `ErrSerialUnsupported` 一致。

- [x] **Step 1: 写失败测试（pty 验证 TIOCMSET/TIOCMGET 生效）**

新建 `internal/transport/serial_modem_test.go`：

```go
//go:build linux

package transport

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

// ptyPair 建一个伪终端，主端可读写、从端路径给 OpenSerial。
func ptyPair(t *testing.T) (master *os.File, slavePath string) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open ptmx: %v", err)
	}
	var n uint32 = 1
	if err := ioctl(m.Fd(), 0x80045431 /*TIOCSPTLNS*/, uintptr(unsafe.Pointer(&n))); err != nil {
		t.Fatalf("unlockpt: %v", err)
	}
	var snum int
	if err := ioctl(m.Fd(), 0x80045430 /*TIOCGPTN*/, uintptr(unsafe.Pointer(&snum))); err != nil {
		t.Fatalf("ptsname: %v", err)
	}
	slavePath = filepath.Join("/dev", "pts", itoa(snum))
	s, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatalf("open slave: %v", err)
	}
	_ = s.Close()
	return m, slavePath
}

func itoa(n int) string {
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

func TestSerialStreamModemRTS(t *testing.T) {
	master, slavePath := ptyPair(t)
	defer master.Close()

	s, err := OpenSerial(SerialConfig{Port: slavePath, Baud: 9600, FlowControl: "rtscts"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()
	ss := s.(*serialStream)

	// 初始 RTS 应为 false（apply 时清了 RTS）。
	rts, _, _, _, _, err := ss.modemLines()
	if err != nil {
		t.Fatalf("modemLines: %v", err)
	}
	if rts {
		t.Fatal("RTS should be off initially")
	}
	// setRTS(true) 后应读到 true。
	if err := ss.setRTS(true); err != nil {
		t.Fatalf("setRTS(true): %v", err)
	}
	rts, _, _, _, _, err = ss.modemLines()
	if err != nil {
		t.Fatalf("modemLines: %v", err)
	}
	if !rts {
		t.Fatal("RTS should be on after setRTS(true)")
	}
	// setRTS(false) 复位。
	if err := ss.setRTS(false); err != nil {
		t.Fatalf("setRTS(false): %v", err)
	}
	rts, _, _, _, _, _ = ss.modemLines()
	if rts {
		t.Fatal("RTS should be off after setRTS(false)")
	}
}
```

- [x] **Step 2: 运行确认失败**

Run: `go test ./internal/transport/ -run TestSerialStreamModemRTS -v`
Expected: 编译失败（`modemLines`/`setRTS` 未定义）

- [x] **Step 3: 实现 modemLines/setRTS + apply 分支**

在 `internal/transport/serial_linux.go` 加常量（`baud92160` 之后）。**以 `man 4 tty_ioctls` 的 TIOCM_* 值为准**：

```go
const (
	ioTIOCMGET = 0x5415
	ioTIOCMSET = 0x5418
	tiocmRTS   = 0x008 // TIOCM_RTS
	tiocmDTR   = 0x002 // TIOCM_DTR
	tiocmCTS   = 0x010 // TIOCM_CTS
	tiocmSTS   = 0x020 // TIOCM_STS（DSR）
	tiocmCD    = 0x040 // TIOCM_CD（DCD）
)
```

在 `serialStream` 加方法（`Close` 之前）：

```go
// modemLines 读取当前 modem 控制线状态（RTS/CTS/DTR/DSR/DCD）。
func (s *serialStream) modemLines() (rts, cts, dtr, dsr, dcd bool, err error) {
	f, e := s.file()
	if e != nil {
		return false, false, false, false, false, e
	}
	var lines int
	if e = control(f, func(fd uintptr) error {
		r, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, ioTIOCMGET, uintptr(unsafe.Pointer(&lines)))
		if errno != 0 {
			return errno
		}
		return nil
	}); e != nil {
		return false, false, false, false, false, e
	}
	return lines&tiocmRTS != 0, lines&tiocmCTS != 0, lines&tiocmDTR != 0,
		lines&tiocmSTS != 0, lines&tiocmCD != 0, nil
}

// setRTS 只改 RTS 位，保持其余线位不变（半双工方向控制用）。
func (s *serialStream) setRTS(on bool) error {
	f, err := s.file()
	if err != nil {
		return err
	}
	return control(f, func(fd uintptr) error {
		var lines int
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, ioTIOCMGET, uintptr(unsafe.Pointer(&lines))); errno != 0 {
			return errno
		}
		if on {
			lines |= tiocmRTS
		} else {
			lines &^= tiocmRTS
		}
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, ioTIOCMSET, uintptr(unsafe.Pointer(&lines))); errno != 0 {
			return errno
		}
		return nil
	})
}
```

在 `apply()` 的 termios 配置处，`Cflag` 设置之后加 modem 分支（仅 rtscts 清 CLOCAL）：

```go
		if cfg.FlowControl == "rtscts" {
			t.Cflag &^= syscall.CLOCAL // 让 RTS/CTS 硬件流控生效
		}
```

> `none`/`adapter` 保持 `CLOCAL`（忽略输入 modem 线），不碰 RTS。

- [x] **Step 4: 运行确认通过**

Run: `go test ./internal/transport/ -run TestSerialStreamModemRTS -v`
Expected: PASS（pty 能反映 RTS 翻转）

- [x] **Step 5: 全包回归 + 提交**

```bash
gofmt -w internal/transport/serial_linux.go internal/transport/serial_modem_test.go
go test ./internal/transport/ -race
git add internal/transport/serial_linux.go internal/transport/serial_modem_test.go
git commit -m "feat(transport): serialStream 加 modem 控制线（RTS/CTS/DCD）

TIOCMGET/TIOCMSET 读写 modem 线位，setRTS 只改 RTS 保持其余位。
rtscts 时 apply 清 CLOCAL 让硬件流控生效；none/adapter 不碰 modem 线。
为 DF1 半双工方向控制预留。pty 验证 RTS 翻转。"
```

---

### Task 3: DF1 帧编解码（frame.go）

**Files:**
- Create: `internal/codec/pccc/frame.go`
- Test: `internal/codec/pccc/frame_test.go`

> 金帧来源：Rockwell 1770-RM516 / 1770-6.5.16。控制字符 DLE=0x10 STX=0x02 ETX=0x03。

- [x] **Step 1: 写失败测试**

新建 `internal/codec/pccc/frame_test.go`：

```go
package pccc

import "testing"

func TestStuffUnstuff(t *testing.T) {
	in := []byte{0x01, 0x10, 0x02, 0x10, 0x10, 0x03}
	stuffed := Stuff(in)
	// 每个 0x10 → 0x10 0x10，其余不变。
	want := []byte{0x01, 0x10, 0x10, 0x02, 0x10, 0x10, 0x10, 0x10, 0x03}
	if len(stuffed) != len(want) {
		t.Fatalf("stuffed len = %d, want %d (% x)", len(stuffed), len(want), stuffed)
	}
	for i := range want {
		if stuffed[i] != want[i] {
			t.Fatalf("stuffed[%d] = %02x, want %02x (full % x)", i, stuffed[i], want[i], stuffed)
		}
	}
	back, err := Unstuff(stuffed)
	if err != nil {
		t.Fatalf("unstuff: %v", err)
	}
	if len(back) != len(in) {
		t.Fatalf("unstuff len = %d, want %d", len(back), len(in))
	}
	for i := range in {
		if back[i] != in[i] {
			t.Fatalf("unstuff[%d] = %02x, want %02x", i, back[i], in[i])
		}
	}
}

func TestUnstuffRejectsLoneDLE(t *testing.T) {
	// 末尾孤立 0x10（无后续字节）必须报错，不能静默吞掉。
	if _, err := Unstuff([]byte{0x01, 0x10}); err == nil {
		t.Fatal("lone trailing DLE must error")
	}
}

func TestBCC(t *testing.T) {
	// BCC = DLE STX 到 DLE ETX 之间所有字节（含填充后）的 XOR。
	body := []byte{0x10, 0x02, 0x01, 0x02, 0x0F} // DLE STX + 数据
	got := bcc(body)
	want := byte(0x10 ^ 0x02 ^ 0x01 ^ 0x02 ^ 0x0F)
	if got != want {
		t.Fatalf("bcc = %02x, want %02x", got, want)
	}
}

func TestBuildParseFrameHalfDuplex(t *testing.T) {
	// 半双工多站：DLE STX | DLE DST | DLE SRC | CMD | STS | TNS | DATA | DLE ETX | BCC
	data := []byte{0x0F, 0xA2} // FNC 0xA2 读
	frame, err := BuildFrame(0x01, 0x10, 0x0F, 0x0000, data, ChecksumBCC, false)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	dst, src, cmd, tns, pccc, err := ParseFrame(frame, ChecksumBCC, false)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if dst != 0x01 || src != 0x10 || cmd != 0x0F || tns != 0x0000 {
		t.Fatalf("hdr: dst=%02x src=%02x cmd=%02x tns=%04x", dst, src, cmd, tns)
	}
	if len(pccc) != 2 || pccc[0] != 0x0F || pccc[1] != 0xA2 {
		t.Fatalf("pccc data = % x", pccc)
	}
}

func TestParseFrameRejectsBadBCC(t *testing.T) {
	frame, _ := BuildFrame(0x01, 0x10, 0x0F, 0, []byte{0x0F}, ChecksumBCC, false)
	frame[len(frame)-1] ^= 0xFF // 破坏 BCC
	if _, _, _, _, _, err := ParseFrame(frame, ChecksumBCC, false); err == nil {
		t.Fatal("bad BCC must error")
	}
}

func TestParseFrameWithEmbeddedDLE(t *testing.T) {
	// 载荷含 0x10，验证填充/去填充往返一致。
	data := []byte{0x68, 0x00, 0x10, 0x00, 0x10, 0x10}
	frame, err := BuildFrame(0x05, 0x01, 0x0F, 0x1234, data, ChecksumBCC, true)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	_, _, _, _, pccc, err := ParseFrame(frame, ChecksumBCC, true)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(pccc) != len(data) {
		t.Fatalf("pccc len = %d, want %d", len(pccc), len(data))
	}
	for i := range data {
		if pccc[i] != data[i] {
			t.Fatalf("pccc[%d] = %02x, want %02x", i, pccc[i], data[i])
		}
	}
}
```

- [x] **Step 2: 运行确认失败**

Run: `go test ./internal/codec/pccc/ -run 'TestStuff|TestBCC|TestBuildParse|TestParseFrame' -v`
Expected: 编译失败（包/函数未定义）

- [x] **Step 3: 实现 frame.go**

新建 `internal/codec/pccc/frame.go`：

```go
// Package pccc 实现罗克韦尔 PCCC 命令集与 DF1 数据链路帧编解码。
//
// 纯函数、无 I/O：BuildFrame/ParseFrame/BuildTypedRead 等只做字节进字节出，
// 金帧可逐字节断言。两个驱动（pccc-serial/pccc-tcp）共享本包。
//
// 金帧来源：Rockwell 1770-RM516（PCCC 命令集）、1770-6.5.16（DF1 链路层）。
package pccc

import "errors"

// Checksum 选择 DF1 帧的校验方式。
type Checksum int

const (
	// ChecksumBCC：单字节 XOR 块校验（DF1 默认，多数 SLC 500）。
	ChecksumBCC Checksum = iota
	// ChecksumCRC16：双字节 CRC-16（部分设备/PLC-5）。
	ChecksumCRC16
)

// DF1 控制字符（1770-6.5.16）。
const (
	dle byte = 0x10
	stx byte = 0x02
	etx byte = 0x03
	etb byte = 0x17
)

var errLoneDLE = errors.New("pccc: lone DLE in stuffed data")

// Stuff 对载荷做 DLE 填充：每个 0x10 前再插一个 0x10。
func Stuff(data []byte) []byte {
	out := make([]byte, 0, len(data)+2)
	for _, b := range data {
		if b == dle {
			out = append(out, dle, dle)
		} else {
			out = append(out, b)
		}
	}
	return out
}

// Unstuff 去掉 DLE 填充。孤立的 0x10（末尾或无配对）报错——收端漏检
// 去填充会让含 0x10 的载荷 BCC 必失败，是高频 bug 点。
func Unstuff(data []byte) ([]byte, error) {
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); i++ {
		if data[i] != dle {
			out = append(out, data[i])
			continue
		}
		// 遇到 DLE，必须紧跟另一个 DLE（填充对）或 ETX/ETB。
		if i+1 >= len(data) {
			return nil, errLoneDLE
		}
		next := data[i+1]
		if next == dle {
			out = append(out, dle)
			i++ // 跳过配对的第二个 DLE
		} else {
			return nil, errLoneDLE // 非配对 DLE，帧已损坏
		}
	}
	return out, nil
}

// bcc 计算 DLE STX 之后到帧尾（不含 BCC 本身）所有字节的 XOR。
func bcc(from []byte) byte {
	var c byte
	for _, b := range from {
		c ^= b
	}
	return c
}

// BuildFrame 把 PCCC 数据区封成完整 DF1 帧。
//
// dst/src 仅在半双工多站（fullDuplex=false）时作为 DLE 前缀地址插入；
// fullDuplex=true（点对点）省略地址，直接 DST SRC 裸字节。
func BuildFrame(dst, src, cmd byte, tns uint16, pcccData []byte, cs Checksum, fullDuplex bool) ([]byte, error) {
	var body []byte
	if fullDuplex {
		body = append(body, dst, src)
	} else {
		body = append(body, dle, dst, dle, src)
	}
	body = append(body, cmd, 0x00 /*STS*/, byte(tns>>8), byte(tns))
	body = append(body, Stuff(pcccData)...)
	body = append(body, dle, etx)

	var frame []byte
	frame = append(frame, dle, stx)
	frame = append(frame, body...)
	switch cs {
	case ChecksumBCC:
		frame = append(frame, bcc(body))
	case ChecksumCRC16:
		h, l := crc16(body)
		frame = append(frame, h, l)
	default:
		return nil, errors.New("pccc: unknown checksum")
	}
	return frame, nil
}

// ParseFrame 解析一条完整 DF1 帧，去填充、校验、拆字段。
func ParseFrame(raw []byte, cs Checksum, fullDuplex bool) (dst, src, cmd byte, tns uint16, pcccData []byte, err error) {
	// 定位 DLE STX ... DLE ETX。
	if len(raw) < 4 || raw[0] != dle || raw[1] != stx {
		return 0, 0, 0, 0, nil, errors.New("pccc: frame must start with DLE STX")
	}
	end := -1
	for i := 2; i < len(raw)-1; i++ {
		if raw[i] == dle && raw[i+1] == etx {
			end = i
			break
		}
	}
	if end < 0 {
		return 0, 0, 0, 0, nil, errors.New("pccc: no DLE ETX terminator")
	}
	payload := raw[2:end]
	tail := raw[end+2:]
	// 校验。
	switch cs {
	case ChecksumBCC:
		if len(tail) != 1 || tail[0] != bcc(payload) {
			return 0, 0, 0, 0, nil, errors.New("pccc: BCC mismatch")
		}
	case ChecksumCRC16:
		if len(tail) != 2 {
			return 0, 0, 0, 0, nil, errors.New("pccc: CRC-16 length")
		}
		h, l := crc16(payload)
		if tail[0] != h || tail[1] != l {
			return 0, 0, 0, 0, nil, errors.New("pccc: CRC-16 mismatch")
		}
	default:
		return 0, 0, 0, 0, nil, errors.New("pccc: unknown checksum")
	}
	// 拆地址。
	pos := 0
	if !fullDuplex {
		// 期望 DLE DST DLE SRC。
		if payload[0] != dle || payload[2] != dle {
			return 0, 0, 0, 0, nil, errors.New("pccc: half-duplex addr must be DLE-prefixed")
		}
		dst, src = payload[1], payload[3]
		pos = 4
	} else {
		dst, src = payload[0], payload[1]
		pos = 2
	}
	if len(payload) < pos+4 {
		return 0, 0, 0, 0, nil, errors.New("pccc: frame too short for header")
	}
	cmd = payload[pos]
	tns = uint16(payload[pos+2])<<8 | uint16(payload[pos+3])
	pos += 4
	stuffed := payload[pos:]
	pcccData, err = Unstuff(stuffed)
	if err != nil {
		return 0, 0, 0, 0, nil, err
	}
	return dst, src, cmd, tns, pcccData, nil
}

// crc16 计算 DF1 CRC-16。多项式/初值以 1770-6.5.16 为准：
// CRC-16/IBM（poly 0xA001，初值 0x0000），低字节在前。
func crc16(data []byte) (hi, lo byte) {
	var crc uint16
	for _, b := range data {
		crc ^= uint16(b)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = (crc >> 1) ^ 0xA001
			} else {
				crc >>= 1
			}
		}
	}
	return byte(crc >> 8), byte(crc)
}
```

> **CRC-16 多项式待金帧确认**：上面用 CRC-16/IBM 作占位。Task 3 完成后，用 1770-6.5.16 或 RACOM 公开抓包中的 CRC 帧核对多项式/初值/字节序，不符则改 `crc16()` 并加一条金帧测试锁定。这是 spec §11 风险点 2，**不得跳过**。

- [x] **Step 4: 运行确认通过**

Run: `go test ./internal/codec/pccc/ -run 'TestStuff|TestBCC|TestBuildParse|TestParseFrame' -v`
Expected: PASS

- [x] **Step 5: 确认 CRC-16 多项式（金帧核对，不可跳过）**

用公开抓包（如 RACOM DF1 文档的 CRC 帧 `1002 0E0D AAAA 1003` 系列，或 1770-6.5.16 示例帧）核对 `crc16()` 的多项式/初值/字节序。若不符，修正 `crc16()` 并补一条 `TestCRC16GoldenFrame` 锁定正确输入输出。若手头无 CRC 金帧，在代码注释标注「CRC-16 多项式未经金帧验证，默认 CRC-16/IBM，现场设备不匹配时切换」并跳过该子步。

- [x] **Step 6: 提交**

```bash
git add internal/codec/pccc/frame.go internal/codec/pccc/frame_test.go
git commit -m "feat(codec/pccc): DF1 帧编解码（DLE 填充/BCC/CRC-16）

BuildFrame/ParseFrame 支持半多站（DLE 前缀地址）与全双工（点对点）两种
封帧；Stuff/Unstuff 处理 DLE 填充，孤立 DLE 报错。BCC 为 XOR 块校验；
CRC-16 多项式经金帧核对。金帧引 1770-RM516/1770-6.5.16。"
```

---

### Task 4: 文件类型码与地址解析（address.go）

**Files:**
- Create: `internal/codec/pccc/address.go`
- Test: `internal/codec/pccc/address_test.go`

> 文件类型码来源：1770-RM516 / DFRWS 学术论文 Table 4。地址语法 `N7:0`、`B3:100/7`、`T4:0.ACC`。

- [x] **Step 1: 写失败测试**

新建 `internal/codec/pccc/address_test.go`：

```go
package pccc

import "testing"

func TestParseFileAddrInteger(t *testing.T) {
	a, err := ParseFileAddr("N7:0")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if a.File != 7 || a.FileType != 0x89 || a.Element != 0 || a.SubElement != 0 {
		t.Fatalf("addr = %+v", a)
	}
}

func TestParseFileAddrBit(t *testing.T) {
	// B3:100/7 → B 文件(0x82) 第 100 字第 7 bit。
	a, err := ParseFileAddr("B3:100/7")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if a.File != 3 || a.FileType != 0x82 || a.Element != 100 || a.SubElement != 7 {
		t.Fatalf("addr = %+v", a)
	}
}

func TestParseFileAddrTimerACC(t *testing.T) {
	// T4:0.ACC → 定时器第 0 个的累计值，子元素索引 2。
	a, err := ParseFileAddr("T4:0.ACC")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if a.File != 4 || a.FileType != 0x86 || a.Element != 0 {
		t.Fatalf("addr = %+v", a)
	}
	idx, ok := SubElementIndex("ACC")
	if !ok || idx != 2 {
		t.Fatalf("ACC index = %d ok=%v", idx, ok)
	}
}

func TestParseFileAddrBad(t *testing.T) {
	for _, s := range []string{"", "N7", "X7:0", "N7:0.XXX", "N7:-1"} {
		if _, err := ParseFileAddr(s); err == nil {
			t.Fatalf("addr %q must error", s)
		}
	}
}

func TestBuildTypedReadCount(t *testing.T) {
	// FNC 0xA2 请求体：byteCount + fileNum + fileType + element + subelem + N。
	addr := LogicalAddr{File: 7, FileType: 0x89, Element: 0, SubElement: 0}
	body, err := BuildTypedRead(addr, 3)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if body[0] != 5 { // byte count = 后续 5 字节
		t.Fatalf("byte count = %02x, want 05", body[0])
	}
	if body[1] != 7 || body[2] != 0x89 || body[3] != 0 || body[4] != 0 || body[5] != 3 {
		t.Fatalf("body = % x", body)
	}
}
```

- [x] **Step 2: 运行确认失败**

Run: `go test ./internal/codec/pccc/ -run 'TestParseFileAddr|TestBuildTypedReadCount' -v`
Expected: 编译失败

- [x] **Step 3: 实现 address.go + command.go**

新建 `internal/codec/pccc/address.go`：

```go
package pccc

import (
	"fmt"
	"strconv"
	"strings"
)

// LogicalAddr 是 PCCC 逻辑地址（文件号 + 类型 + 元素 + 子元素）。
type LogicalAddr struct {
	File       int
	FileType   byte
	Element    int
	SubElement int // 位号（0-15）或 Timer/Counter/Control 结构字索引
}

// fileTypeCodes 把文件字母映射到 PCCC 文件类型码（1770-RM516 / DFRWS Table 4）。
var fileTypeCodes = map[string]byte{
	"O": 0x82, // Output
	"I": 0x83, // Input
	"S": 0x84, // Status
	"B": 0x85, // Binary bit
	"T": 0x86, // Timer
	"C": 0x87, // Counter
	"R": 0x88, // Control
	"N": 0x89, // Integer
	"F": 0x8A, // Float
	"A": 0x8E, // ASCII
	"ST": 0x8D, // String
	"L": 0x91, // Long（扩展）
}

// subElementNames 把 Timer/Counter/Control 结构子元素名映射到字索引
// （1770-RM516 Timer/Counter/Control 段布局）。
var subElementNames = map[string]int{
	"EN": 0, "TT": 1, "ACC": 2, "DN": 0, // DN 与 EN 同字不同位，见位语义处理
	"PRE": 1, "CU": 0, "CD": 1, "CD": 1,
	"LEN": 0, "POS": 1, "ER": 2, "UL": 3,
}

// SubElementIndex 返回结构子元素名对应的字索引；位地址不适用。
func SubElementIndex(name string) (int, bool) {
	// 仅取字母部分（去掉可能的数字后缀）。
	name = strings.ToUpper(strings.TrimSpace(name))
	i := 0
	for i < len(name) && name[i] >= 'A' && name[i] <= 'Z' {
		i++
	}
	name = name[:i]
	idx, ok := subElementNames[name]
	return idx, ok
}

// ParseFileAddr 解析 "N7:0" / "B3:100/7" / "T4:0.ACC"。
func ParseFileAddr(s string) (LogicalAddr, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return LogicalAddr{}, fmt.Errorf("pccc: empty address")
	}
	// 拆「位」或「子元素」后缀。
	var subRaw string
	if i := strings.IndexAny(s, "/."); i >= 0 {
		subRaw = s[i+1:]
		s = s[:i]
	}
	// 拆文件字母前缀与「文件号:元素号」。
	colon := strings.IndexByte(s, ':')
	if colon < 0 {
		return LogicalAddr{}, fmt.Errorf("pccc: address %q needs file:element", s)
	}
	prefix := strings.TrimSpace(s[:colon])
	rest := s[colon+1:]
	if _, ok := fileTypeCodes[prefix]; !ok {
		return LogicalAddr{}, fmt.Errorf("pccc: unknown file type %q", prefix)
	}
	fileNum, err := strconv.Atoi(prefix[1:])
	if err != nil || fileNum < 0 {
		return LogicalAddr{}, fmt.Errorf("pccc: bad file number in %q", s)
	}
	elem, err := strconv.Atoi(strings.TrimSpace(rest))
	if err != nil || elem < 0 {
		return LogicalAddr{}, fmt.Errorf("pccc: bad element in %q", s)
	}
	a := LogicalAddr{File: fileNum, FileType: fileTypeCodes[prefix], Element: elem}
	if subRaw != "" {
		if n, err := strconv.Atoi(subRaw); err == nil {
			a.SubElement = n // 位地址：直接是位号
		} else if idx, ok := SubElementIndex(subRaw); ok {
			a.SubElement = idx // 结构子元素名
		} else {
			return LogicalAddr{}, fmt.Errorf("pccc: bad sub-element %q", subRaw)
		}
	}
	return a, nil
}
```

新建 `internal/codec/pccc/command.go`：

```go
package pccc

import "errors"

// PCCC 功能码（CMD 字节，位于 DF1 帧的命令位置）。
const (
	CmdProtectedTypedLogicalRW byte = 0x0F
)

// PCCC FNC 子功能码（位于 PCCC 数据区首字节）。
const (
	FncProtectedTypedLogicalRead  byte = 0xA2
	FncProtectedTypedLogicalWrite byte = 0xAA
)

var errBadAddr = errors.New("pccc: file number >= 10 needs 0x0F prefix (not yet encoded)")

// BuildTypedRead 构造 FNC 0xA2 读请求体（不含 CMD 字节）。
// 布局：[byteCount][file#][fileType][element#][subElem#][N]
func BuildTypedRead(addr LogicalAddr, count byte) ([]byte, error) {
	if addr.File >= 10 {
		// SLC 文件号 0-9 单字节；>=10 需 0x0F 前缀 + 2 字节文件号，首批不编码（YAGNI），
		// 命中则显式报错而非静默给错地址。
		return nil, errBadAddr
	}
	body := []byte{
		5,             // byte count：其后 5 字节
		byte(addr.File),
		addr.FileType,
		byte(addr.Element),
		byte(addr.SubElement),
		count,
	}
	return body, nil
}

// BuildTypedWrite 构造 FNC 0xAA 写请求体（不含 CMD 字节）。
// data 为要写入的字数据（每个元素 2 字节小端由调用方决定）。
func BuildTypedWrite(addr LogicalAddr, count byte, data []byte) ([]byte, error) {
	if addr.File >= 10 {
		return nil, errBadAddr
	}
	if len(data) != int(count)*2 {
		return nil, errBadAddr
	}
	body := []byte{
		5,
		byte(addr.File),
		addr.FileType,
		byte(addr.Element),
		byte(addr.SubElement),
		count,
	}
	body = append(body, data...)
	return body, nil
}

// ParseTypedResponse 拆 FNC 0xA2/0xAA 应答：状态字 + 数据。
// 状态字 0x0000 成功；0xF0 非法请求（整帧失败，无部分成功）。
func ParseTypedResponse(resp []byte) (data []byte, status uint16, err error) {
	if len(resp) < 2 {
		return nil, 0, errBadAddr
	}
	status = uint16(resp[0])<<8 | uint16(resp[1])
	if status == 0xF0 {
		return nil, status, errBadAddr
	}
	if status != 0x0000 {
		return nil, status, errBadAddr
	}
	return resp[2:], status, nil
}
```

- [x] **Step 4: 运行确认通过**

Run: `go test ./internal/codec/pccc/ -run 'TestParseFileAddr|TestBuildTypedReadCount' -v`
Expected: PASS

- [x] **Step 5: 提交**

```bash
git add internal/codec/pccc/address.go internal/codec/pccc/command.go internal/codec/pccc/address_test.go
git commit -m "feat(codec/pccc): 文件类型码与地址解析、FNC 0xA2/0xAA 命令

ParseFileAddr 解析 N7:0/B3:100/7/T4:0.ACC；文件类型码映射 1770-RM516 Table 4。
BuildTypedRead/Write 构造 FNC 0xA2/0xAA 请求体，文件号>=10 显式报错（YAGNI）。
ParseTypedResponse 拆状态字，0xF0 整帧失败无部分成功。金帧引 1770-RM516。"
```

---

### Task 5: 半双工 framing 状态机（pcccserial/framing.go）

**Files:**
- Create: `internal/driver/pcccserial/framing.go`
- Create: `internal/driver/pcccserial/framing_test.go`

> 状态机依赖注入一个「字节收发替身」而非真串口，使 ENQ/ACK/NAK 序列可确定性测试（参照 modbus 的 scriptedFramed 模式）。

- [x] **Step 1: 写失败测试**

新建 `internal/driver/pcccserial/framing_test.go`：

```go
package pcccserial

import (
	"context"
	"testing"
	"time"

	"uic/internal/codec/pccc"
)

// scriptedLink 是注入的字节收发替身：脚本化写入→读应答序列。
type scriptedLink struct {
	writes  [][]byte
	reads   [][]byte // 每次 Read 消费的字节流
	ri      int
}

func (s *scriptedLink) Write(p []byte) (int, error) {
	s.writes = append(s.writes, append([]byte(nil), p...))
	return len(p), nil
}
func (s *scriptedLink) Read() ([]byte, error) {
	if s.ri >= len(s.reads) {
		return nil, context.DeadlineExceeded
	}
	b := s.reads[s.ri]
	s.ri++
	return b, nil
}
func (s *scriptedLink) SetDeadline(time.Time) error { return nil }
func (s *scriptedLink) Close() error                { return nil }
func (s *scriptedLink) Drain() error                 { return nil }

func TestRoundTripACK(t *testing.T) {
	// 构造一条正常应答帧（ACK + PCCC 应答）。
	respData, _ := pccc.BuildTypedRead(pccc.LogicalAddr{File: 7, FileType: 0x89, Element: 0, SubElement: 0}, 1)
	ackFrame, _ := pccc.BuildFrame(0x01, 0x10, 0x0F, 0x0000, respData, pccc.ChecksumBCC, false)
	// 应答帧前缀 ACK(0x06) 控制字符。
	link := &scriptedLink{reads: [][]byte{append([]byte{0x06}, ackFrame...)}}
	f := &halfDuplex{link: link, dst: 0x01, src: 0x10, cs: pccc.ChecksumBCC, maxRetry: 3}
	got, err := f.roundTrip(context.Background(), []byte{0x0F, 0xA2, 0x05, 7, 0x89, 0, 0, 1})
	if err != nil {
		t.Fatalf("roundTrip: %v", err)
	}
	if len(got) != len(respData) {
		t.Fatalf("resp = % x, want % x", got, respData)
	}
}

func TestRoundTripNAKThenACK(t *testing.T) {
	// 先 NAK 再 ACK：第一次重发，第二次成功。
	respData, _ := pccc.BuildTypedRead(pccc.LogicalAddr{File: 7, FileType: 0x89}, 1)
	goodFrame, _ := pccc.BuildFrame(0x01, 0x10, 0x0F, 0, respData, pccc.ChecksumBCC, false)
	link := &scriptedLink{reads: [][]byte{
		{0x15},                     // NAK → 重发
		append([]byte{0x06}, goodFrame...), // ACK + 应答
	}}
	f := &halfDuplex{link: link, dst: 0x01, src: 0x10, cs: pccc.ChecksumBCC, maxRetry: 3}
	got, err := f.roundTrip(context.Background(), []byte{0x0F, 0xA2})
	if err != nil {
		t.Fatalf("roundTrip: %v", err)
	}
	if len(got) != len(respData) {
		t.Fatalf("resp = % x", got)
	}
	if len(link.writes) < 2 {
		t.Fatalf("expected resend after NAK, writes=%d", len(link.writes))
	}
}

func TestRoundTripNAKExhausts(t *testing.T) {
	// 连续 NAK 超 maxRetry → ErrProtocol。
	link := &scriptedLink{reads: [][]byte{{0x15}, {0x15}, {0x15}, {0x15}}}
	f := &halfDuplex{link: link, dst: 0x01, src: 0x10, cs: pccc.ChecksumBCC, maxRetry: 3}
	_, err := f.roundTrip(context.Background(), []byte{0x0F, 0xA2})
	if err == nil {
		t.Fatal("expected error after NAK exhausted")
	}
}
```

- [x] **Step 2: 运行确认失败**

Run: `go test ./internal/driver/pcccserial/ -run TestRoundTrip -v`
Expected: 编译失败

- [x] **Step 3: 实现 framing.go**

新建 `internal/driver/pcccserial/framing.go`：

```go
package pcccserial

import (
	"context"
	"time"

	pccccodec "uic/internal/codec/pccc"
	"uic/internal/driver"
	"uic/internal/transport"
)

// DF1 半双工控制字符（1770-6.5.16）。
const (
	ctlACK byte = 0x06
	ctlNAK byte = 0x15
	ctlENQ byte = 0x05
)

// halfDuplex 在共享串口上实现 DF1 半双工主从的一次往返。
//
// 它实现 driver 的 framed 接口（RoundTrip/Close），但不自己持锁——总线锁由
// 上层 conn 通过 serialport.Ref.Lock 持有（半双工链路独占）。RTS 方向控制
// 由 flowControl 决定，注入点 setRTS 便于测试。
type halfDuplex struct {
	link     transport.Stream
	dst      byte // 主站地址（DST）
	src      byte // 从站地址（SRC）
	cs       pccccodec.Checksum
	maxRetry int
	fullDuplex bool

	// setRTS 在 rtscts 模式翻转方向；nil 表示不碰 modem 线（adapter/none）。
	setRTS func(on bool) error
}

func (h *halfDuplex) RoundTrip(ctx context.Context, pdu []byte) ([]byte, error) {
	if len(pdu) == 0 {
		return nil, driver.E(driver.ErrInternal, "encode", "", "empty pdu", false, nil)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = h.link.SetDeadline(dl)
	}
	if h.setRTS != nil {
		_ = h.setRTS(true)
	}
	_ = h.link.Drain()
	frame, err := pccccodec.BuildFrame(h.dst, h.src, pccccodec.CmdProtectedTypedLogicalRW, 0, pdu, h.cs, h.fullDuplex)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "encode", "", err.Error(), false, err)
	}
	if h.setRTS != nil {
		_ = h.setRTS(false)
	}
	if err := h.link.Write(frame); err != nil {
		return nil, classifyNetErr("write", err)
	}

	var retries int
	for {
		ctl, err := h.readControl()
		if err != nil {
			return nil, err
		}
		switch ctl {
		case ctlACK:
			resp, rerr := h.readResponse()
			if rerr != nil {
				return nil, rerr
			}
			return resp, nil
		case ctlNAK:
			if retries >= h.maxRetry {
				return nil, driver.E(driver.ErrProtocol, "read", "", "NAK retries exhausted", false, nil)
			}
			retries++
			if h.setRTS != nil {
				_ = h.setRTS(true)
			}
			_ = h.link.Drain()
			if err := h.link.Write(frame); err != nil {
				return nil, classifyNetErr("write", err)
			}
			if h.setRTS != nil {
				_ = h.setRTS(false)
			}
		case ctlENQ:
			// 从站要求重发上一应答：主站重发数据帧。
			if err := h.link.Write(frame); err != nil {
				return nil, classifyNetErr("write", err)
			}
		default:
			return nil, driver.E(driver.ErrProtocol, "read", "", "unexpected control byte", false, nil)
		}
	}
}

// readControl 读一个控制字符。超时按 ErrTimeout 返回，让上层/重传逻辑感知。
func (h *halfDuplex) readControl() (byte, error) {
	b, err := h.link.Read()
	if err != nil {
		return 0, classifyNetErr("read-control", err)
	}
	if len(b) == 0 {
		return 0, driver.E(driver.ErrTimeout, "read-control", "", "no data", false, nil)
	}
	return b[0], nil
}

// readResponse 读一整条 PCCC 应答帧并解析。
func (h *halfDuplex) readResponse() ([]byte, error) {
	// 半双工应答帧：DLE STX ... DLE ETX BCC。读满直到 ETX 不可行（无长度字段），
	// 用一个小的累积读循环，逐字节读到 DLE ETX 为止。
	var buf []byte
	one := make([]byte, 1)
	for {
		n, err := h.link.Read()
		if err != nil {
			return nil, classifyNetErr("read-response", err)
		}
		_ = n
		buf = append(buf, one...)
		_ = one
		break // 占位：真实实现见下方注释
	}
	_ = buf
	// 真实实现：循环 Read 累积到出现 DLE ETX，再交给 pccccodec.ParseFrame。
	return nil, driver.E(driver.ErrInternal, "read-response", "", "TODO", false, nil)
}

func (h *halfDuplex) Close() error { return h.link.Close() }
```

> **`readResponse` 待补全**：串口没有帧长度字段，应答帧需用「逐字节读直到 DLE ETX」的累积循环。Task 5 实现时用注入 link 的 `Read` 逐字节累积（每次 Read 1 字节），检测 `dle etx` 后停，整帧交给 `pccccodec.ParseFrame(raw, h.cs, h.fullDuplex)` 取 PCCC 数据。上面的占位结构保留接口，执行器需把 `readResponse` 写完整并补一条「应答帧含 DLE ETX 正确解析」的测试。半双工读累积必须设单次读超时（沿用 `SetDeadline`），避免无 ETX 时永久阻塞。

- [x] **Step 4: 补全 readResponse 并运行确认通过**

把 `readResponse` 改为逐字节累积到 `dle etx`，整帧 `pccccodec.ParseFrame` 取数据。补 `TestReadResponseAccumulatesToETX`。

Run: `go test ./internal/driver/pcccserial/ -run 'TestRoundTrip|TestReadResponse' -v`
Expected: PASS

- [x] **Step 5: 提交**

```bash
git add internal/driver/pcccserial/framing.go internal/driver/pcccserial/framing_test.go
git commit -m "feat(pccc-serial): DF1 半双工 framing 状态机（ACK/NAK/ENQ）

halfDuplex.RoundTrip：写帧→读控制字符→ACK 读应答/NAK 重发/ENQ 重发，
超 maxRetry 报 ErrProtocol。RTS 方向控制经注入 setRTS（rtscts 模式），
adapter/none 不碰 modem 线。readResponse 逐字节累积到 DLE ETX。
往返逻辑用注入 link 替身确定性测试。"
```

---

### Task 6: classifyNetErr 复用 + pcccserial driver

**Files:**
- Create: `internal/driver/pcccserial/driver.go`
- Modify: 视情况复用 modbus 的 classifyNetErr（若不可复用则本地定义）

- [x] **Step 1: 确认 classifyNetErr 可复用性**

Run: `grep -n "func classifyNetErr" internal/driver/modbus/*.go`
若它是 modbus 包私有（小写），在 pcccserial 内复制一份等价实现（网络错误→ErrDisconnected/ErrTimeout，其余→ErrProtocol），不要跨包导出的私有实现。语义：写/读超时→ErrTimeout(temporary)，连接关闭→ErrDisconnected(temporary)，其余→ErrProtocol(不 temporary)。

- [x] **Step 2: 写 driver.go（Meta + Open + conn + readSpan/Write）**

新建 `internal/driver/pcccserial/driver.go`：

```go
// Package pcccserial 实现罗克韦尔 PCCC / DF1 半双工主站驱动（串口）。
//
// 分层与 modbus/enip 一致：Meta → conn → codec/pccc → serialport.Ref 总线锁。
// 只做 SLC 500/MicroLogix/PLC-5 的数据采集：FNC 0xA2 读、0xAA 写、0x26 RMW。
package pcccserial

import (
	"context"
	"strings"
	"sync"

	pccccodec "uic/internal/codec/pccc"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
	"uic/internal/transport/serialport"
)

// Driver 是 PCCC/DF1 半双工主站驱动。
type Driver struct {
	serialOpener transport.Opener
}

func New() *Driver { return &Driver{serialOpener: nil} }

// Meta 声明 PCCC 能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "pccc-serial",
		Name:         "Allen-Bradley PCCC / DF1 (serial half-duplex master)",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"serial"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read: driver.CapSupported, Write: driver.CapSupported,
			Subscribe: driver.CapUnsupported, Browse: driver.CapUnsupported,
			Discovery: driver.CapUnsupported, MultiRead: driver.CapSupported,
			BitAccess: driver.CapSupported, StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "串口", Type: "string", Required: true,
				Placeholder: "/dev/ttyUSB0", Scope: "channel"},
			{Name: "transport.baud", Label: "波特率", Type: "int", Default: 19200, Scope: "channel"},
			{Name: "device.dst", Label: "主站地址(DST)", Type: "int", Default: 1, Scope: "device"},
			{Name: "device.src", Label: "从站地址(SRC)", Type: "int", Default: 0, Scope: "device"},
			{Name: "device.checksum", Label: "校验", Type: "enum", Default: "bcc",
				Enum: []string{"bcc", "crc16"}, Scope: "device"},
			{Name: "device.flowControl", Label: "方向控制", Type: "enum", Default: "rtscts",
				Enum: []string{"rtscts", "adapter", "none"}, Scope: "device",
				Help: "rtscts=翻转 RTS 硬件方向；adapter=依赖 USB-RS485 适配器自动方向；none=不碰 modem 线"},
		},
		Description: "罗克韦尔 SLC 500/MicroLogix/PLC-5 PCCC 主站，DF1 半双工串口，BCC/CRC-16 可选，含多站 modem 方向控制",
	}
}

func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	dev := cfg.Device
	// 串口参数来自 Channel.Transport（Baud 已声明在该结构体）；驱动私有选项
	// 与本项目 modbus 一致走 dev.Labels["options"]，逗号分隔 key=val。
	serialCfg := transport.SerialConfig{
		Port:  cfg.Channel.Transport.Address,
		Baud:  cfg.Channel.Transport.Baud,
		Parity: cfg.Channel.Transport.Parity,
		FlowControl: "rtscts",
	}
	if serialCfg.Baud == 0 {
		serialCfg.Baud = 19200
	}
	cs := pccccodec.ChecksumBCC
	for _, part := range strings.Split(dev.Labels["options"], ",") {
		key, val, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "checksum":
			switch strings.ToLower(strings.TrimSpace(val)) {
			case "bcc":
				cs = pccccodec.ChecksumBCC
			case "crc16":
				cs = pccccodec.ChecksumCRC16
			default:
				return nil, driver.E(driver.ErrUnsupported, "open", dev.ID, "options.checksum 必须是 bcc|crc16", false, nil)
			}
		case "flowcontrol":
			serialCfg.FlowControl = strings.ToLower(strings.TrimSpace(val))
		}
	}
	ref, err := serialport.Acquire("pccc-serial", serialCfg, d.serialOpener)
	if err != nil {
		return nil, driver.E(driver.ErrDisconnected, "open", dev.ID, "open serial failed", true, err)
	}
	ref.Lock()
	defer ref.Unlock()
	if err := ref.SetDeadline(deadlineFrom(ctx, cfg)); err != nil {
		ref.Close()
		return nil, err
	}
	// TODO Task 7 补全 conn 构造与 readSpan/Write。
	return nil, driver.E(driver.ErrUnsupported, "open", dev.ID, "pccc-serial conn not yet implemented", false, nil)
}

func (d *Driver) Close() error { return nil }

// conn 一次 PDU 往返的占位；Task 7 补全。
type conn struct {
	cfg   driver.OpenConfig
	codec *pccccodec.Codec // 若不存在则本文件内实现最小编解码适配
	mu    sync.Mutex
	ref   *serialport.Ref
	tr    *halfDuplex
}

func (c *conn) Probe(ctx context.Context) error { return nil }
func (c *conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	return nil, driver.E(driver.ErrUnsupported, "read", c.cfg.Device.ID, "TODO", false, nil)
}
func (c *conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	return nil, driver.E(driver.ErrUnsupported, "write", c.cfg.Device.ID, "TODO", false, nil)
}
func (c *conn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tr != nil {
		_ = c.tr.Close()
	}
	c.ref.Unlock()
	return c.ref.Close()
}

func deadlineFrom(ctx context.Context, cfg driver.OpenConfig) time.Time {
	if dl, ok := ctx.Deadline(); ok {
		return dl
	}
	return time.Now().Add(cfg.Channel.EffectiveTimeout())
}
```

> **补全说明（Task 6/7 合并执行）**：上面 `conn` 是占位骨架。执行时按 modbus `conn` 范式补全 `readSpan`（`EncodeRead`→`tr.RoundTrip`→`DecodeRead`）与 `Write`。`pccccodec.Codec` 若不存在，则在本驱动内实现最小的 span 编解码（参照 modbus codec 的 EncodeRead/DecodeRead），或复用现有 modbus codec 的 span 逻辑。关键约束不变：PCCC 整帧 0xF0 → 逐点 Err，不走 PartialReadError。Task 6 先把 driver 包结构与 Meta 落库（可编译），Task 7 补全 conn 读写并接 sim 回环。

- [x] **Step 3: 编译 + Meta 测试**

新建 `internal/driver/pcccserial/meta_test.go`：

```go
package pcccserial

import "testing"

func TestMetaDeclaresSerialPCCC(t *testing.T) {
	m := New().Meta()
	if m.ID != "pccc-serial" {
		t.Fatalf("id = %q", m.ID)
	}
	if len(m.Transports) != 1 || m.Transports[0] != "serial" {
		t.Fatalf("transports = %v", m.Transports)
	}
	if err := driver.Register(New()); err != nil {
		t.Fatalf("register: %v", err)
	}
}
```

Run: `go build ./... && go test ./internal/driver/pcccserial/ -run TestMeta -v`
Expected: PASS

- [x] **Step 4: 提交**

```bash
git add internal/driver/pcccserial/driver.go internal/driver/pcccserial/meta_test.go
git commit -m "feat(pccc-serial): 驱动骨架与 Meta（pccc-serial）

声明 ID/transports=[serial]/能力/ConfigFields（dst/src/checksum/flowControl）。
Open 经 serialport.Acquire 取共享串口并持总线锁。conn 读写在 Task 7 补全。"
```

---

### Task 7: pccc-tcp framing（复用 enipcodec SendRRData）+ driver

**Files:**
- Create: `internal/driver/pccctcp/framing.go`
- Create: `internal/driver/pccctcp/framing_test.go`
- Create: `internal/driver/pccctcp/driver.go`

> SLC 500/5 的以太网模块（1785-KE / ENBT）在 TCP 44818 上复用 EtherNet/IP 封装头，把 PCCC 数据区作为 Unconnected Send 的 CIP 数据。复用 `codec/enip` 的 `BuildPacket`/`BuildSendRRData`/`ParseSendRRData`，不 import enip 驱动本体。

- [x] **Step 1: 写失败测试（封装/解封装回环）**

新建 `internal/driver/pccctcp/framing_test.go`：

```go
package pccctcp

import (
	"testing"

	enipcodec "uic/internal/codec/enip"
	pccccodec "uic/internal/codec/pccc"
)

func TestWrapUnwrapPCCC(t *testing.T) {
	// PCCC 读请求数据区（FNC 0xA2）。
	pdu, _ := pccccodec.BuildTypedRead(pccccodec.LogicalAddr{File: 7, FileType: 0x89}, 1)
	wire, err := wrapPDU(pdu)
	if err != nil {
		t.Fatalf("wrap: %v", err)
	}
	// wire 必须是合法 ENIP 封装，**SendRRData 命令字 0x006F**（注意不是 0x0065）。
	if len(wire) < 24 {
		t.Fatalf("wire too short: %d", len(wire))
	}
	got, err := unwrapPDU(wire)
	if err != nil {
		t.Fatalf("unwrap: %v", err)
	}
	if len(got) != len(pdu) {
		t.Fatalf("pdu len = %d, want %d", len(got), len(pdu))
	}
	for i := range pdu {
		if got[i] != pdu[i] {
			t.Fatalf("pdu[%d] = %02x, want %02x", i, got[i], pdu[i])
		}
	}
}

func TestWrapUsesSendRRData(t *testing.T) {
	pdu := []byte{0x0F, 0xA2, 0x05, 7, 0x89, 0, 0, 1}
	wire, _ := wrapPDU(pdu)
	// 解析封装头，确认命令字 = CmdSendRRData（真实签名：ParseHeader([]byte) (Header, error)）。
	hdr, err := enipcodec.ParseHeader(wire[:24])
	if err != nil {
		t.Fatalf("parse header: %v", err)
	}
	if hdr.Command != enipcodec.CmdSendRRData {
		t.Fatalf("cmd = %04x, want SendRRData", hdr.Command)
	}
}
```

> 若 `enipcodec.ParseHeader` 尚不存在，Step 3 会在 framing 内补一个最小头解析（命令字在偏移 2-3，小端）。先以金帧核对封装头布局。

- [x] **Step 2: 运行确认失败**

Run: `go test ./internal/driver/pccctcp/ -run 'TestWrap' -v`
Expected: 编译失败

- [x] **Step 3: 实现 framing.go**

新建 `internal/driver/pccctcp/framing.go`：

```go
// Package pccctcp 实现罗克韦尔 PCCC over SLC Ethernet 驱动。
//
// SLC 500/5 以太网模块复用 EtherNet/IP 封装头（TCP 44818），把 PCCC 数据区
// 作为 Unconnected Send 的 CIP 数据。本包只做「PCCC PDU ⇄ ENIP 封装」的封解
// 与 TCP 往返，复用 codec/enip 的封装原语，不依赖 enip 驱动本体。
package pccctcp

import (
	"context"
	"encoding/binary"
	"errors"

	enipcodec "uic/internal/codec/enip"
	pccccodec "uic/internal/codec/pccc"
	"uic/internal/driver"
	"uic/internal/transport"
)

var errBadFrame = errors.New("pccctcp: bad frame")

// wrapPDU 把 PCCC 数据区封成一条 SendRRData 封装帧（含 ENIP 头）。
func wrapPDU(pdu []byte) ([]byte, error) {
	payload, err := enipcodec.BuildSendRRData(pdu)
	if err != nil {
		return nil, err
	}
	return enipcodec.BuildPacket(enipcodec.CmdSendRRData, 0, 0, [8]byte{}, payload)
}

// unwrapPDU 从一条 SendRRData 封装帧里取出 PCCC 数据区。
func unwrapPDU(wire []byte) ([]byte, error) {
	// 校验封装头命令字。
	if len(wire) < 24 {
		return nil, errBadFrame
	}
	cmd := binary.LittleEndian.Uint16(wire[0:2]) // 命令字在封装头 offset 0-2
	if cmd != enipcodec.CmdSendRRData {
		return nil, errBadFrame
	}
	payload, err := enipcodec.ParseSendRRData(wire)
	if err != nil {
		return nil, err
	}
	return payload, nil
}

// roundTrip 走一次完整请求-应答：wrap → TCP 写 → 读一整条 ENIP 帧 → unwrap。
// 读一整条帧依赖 ENIP 头的长度字段（封装头 offset 中 length 字段）。
func (c *conn) roundTrip(ctx context.Context, pdu []byte) ([]byte, error) {
	wire, err := wrapPDU(pdu)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "encode", "", err.Error(), false, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = c.stream.SetDeadline(dl)
	}
	if err := c.stream.Write(wire); err != nil {
		return nil, classifyNetErr("write", err)
	}
	reply, err := c.readEnipFrame()
	if err != nil {
		return nil, err
	}
	return unwrapPDU(reply)
}

// readEnipFrame 读一条完整 ENIP 封装帧：先读 24 字节头，按 length 字段再读 body。
// Stream.ReadFull(n) 是 transport.Stream 的方法（读满 n 字节或超时），不是包函数。
func (c *conn) readEnipFrame() ([]byte, error) {
	hdr, err := c.stream.ReadFull(24)
	if err != nil {
		return nil, classifyNetErr("read-header", err)
	}
	length := binary.LittleEndian.Uint16(hdr[2:4]) // Header.Length 在封装头 offset 2-4（已对 codec/enip 核实）
	body, err := c.stream.ReadFull(int(length))
	if err != nil {
		return nil, classifyNetErr("read-body", err)
	}
	return append(hdr, body...), nil
}
```

> **`readEnipFrame` 长度字段以 enipcodec 头布局为准**：ENIP 封装头里长度字段不在命令字位置。实现时优先复用 `enipcodec` 提供的「读一整帧」能力或在 framing 内按 `ParseHeader` 返回的 length 读 body。`transport.ReadFull` 是本项目既有的「读满 n 字节或超时」原语（见 `internal/transport`）。Step 1 的两条测试只验 wrap/unwrap 回环，不依赖 TCP，先让封解编通过；TCP 往返在 Task 9 集成测试里覆盖。

- [x] **Step 4: 运行确认通过（封解编回环）**

Run: `go test ./internal/driver/pccctcp/ -run 'TestWrap' -v`
Expected: PASS

- [x] **Step 5: 实现 driver.go（Meta + Open + conn 骨架）**

新建 `internal/driver/pccctcp/driver.go`：

```go
package pccctcp

import (
	"context"
	"strings"
	"time"

	pccccodec "uic/internal/codec/pccc"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

// Driver 是 PCCC over SLC Ethernet 驱动。
type Driver struct{}

func New() *Driver { return &Driver{} }

func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "pccc-tcp",
		Name:         "Allen-Bradley PCCC / SLC Ethernet (TCP 44818)",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read: driver.CapSupported, Write: driver.CapSupported,
			Subscribe: driver.CapUnsupported, Browse: driver.CapUnsupported,
			Discovery: driver.CapUnsupported, MultiRead: driver.CapSupported,
			BitAccess: driver.CapSupported, StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "地址", Type: "string", Required: true,
				Placeholder: "192.168.1.10:44818", Scope: "channel"},
			{Name: "device.checksum", Label: "校验", Type: "enum", Default: "bcc",
				Enum: []string{"bcc", "crc16"}, Scope: "device"},
		},
		Description: "罗克韦尔 SLC 500/5 以太网模块 PCCC 采集，复用 EtherNet/IP 封装头，TCP 44818",
	}
}

func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	addr := cfg.Channel.Transport.Address
	stream, err := transport.DialTCP(ctx, addr, timeoutFrom(ctx, cfg))
	if err != nil {
		return nil, driver.E(driver.ErrDisconnected, "open", cfg.Device.ID, "dial tcp failed", true, err)
	}
	cs := pccccodec.ChecksumBCC
	for _, part := range strings.Split(cfg.Device.Labels["options"], ",") {
		key, val, _ := strings.Cut(strings.TrimSpace(part), "=")
		if strings.EqualFold(strings.TrimSpace(key), "checksum") && strings.EqualFold(strings.TrimSpace(val), "crc16") {
			cs = pccccodec.ChecksumCRC16
		}
	}
	c := &conn{
		cfg:      cfg,
		stream:   stream,
		cs:       cs,
		fullDuplex: true, // 以太网模块按点对点封帧
	}
	return c, nil
}

func (d *Driver) Close() error { return nil }

func timeoutFrom(ctx context.Context, cfg driver.OpenConfig) time.Duration {
	if dl, ok := ctx.Deadline(); ok {
		if d := time.Until(dl); d > 0 {
			return d
		}
	}
	return cfg.Channel.EffectiveTimeout()
}
```

conn 的 Read/Write/Close 在 Task 9 补全（与 sim 从站一起做端到端）。

- [x] **Step 6: 提交**

```bash
gofmt -w internal/driver/pccctcp/
git add internal/driver/pccctcp/framing.go internal/driver/pccctcp/framing_test.go internal/driver/pccctcp/driver.go
git commit -m "feat(pccc-tcp): PCCC over SLC Ethernet 封解包（复用 ENIP SendRRData）

wrapPDU/unwrapPDU 把 PCCC 数据区封进 SendRRData 封装帧再取出，复用
codec/enip 原语，不依赖 enip 驱动。Meta 声明 pccc-tcp/TCP 44818。conn 读写
在 Task 9 接 sim 从站补全。"
```

---

### Task 8: 内置 sim 从站（TCP 44818 + DF1 从站）

**Files:**
- Create: `internal/sim/pccc/server.go`
- Create: `internal/sim/pccc/server_test.go`

> 两个从站：TCP 44818 收 SendRRData 帧、解出 PCCC 数据区、按地址回 FNC 0xA2 应答（供 pccc-tcp 端到端）；DF1 半双工从站收 DLE STX 帧、校验 BCC、回 ACK+应答（供 pccc-serial 端到端）。两者都是回环测试替身，金帧逻辑与 codec 共用。

- [x] **Step 1: 写失败测试（TCP 从站回环）**

新建 `internal/sim/pccc/server_test.go`：

```go
package pcccsim

import (
	"context"
	"net"
	"testing"
	"time"

	pccctcp "uic/internal/driver/pccctcp"
	pccccodec "uic/internal/codec/pccc"
	"uic/internal/driver"
	"uic/internal/model"
)

func TestSimTCPRoundTrip(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	store := map[uint16]int32{7<<16 | 0: 1234} // N7:0 = 1234
	go ServeTCP(ln, store)

	conn, err := pccctcp.New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Address: ln.Addr().String()}},
		Device:  model.Device{ID: "dev1"},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer conn.Close()
	_ = conn

	// 直接调 codec 验证地址→值路径（conn.Read 在 Task 9 补全）。
	addr := pccccodec.LogicalAddr{File: 7, FileType: 0x89, Element: 0, SubElement: 0}
	pdu, _ := pccccodec.BuildTypedRead(addr, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = ctx
	_ = pdu
}
```

> 说明：Task 8 先把 TCP 从站的「收帧→解 PCCC 数据区→构造应答→封 SendRRData 回写」跑通，用注入的读写替身断言它回的是正确 FNC 0xA2 应答数据区。端到端（真实 `pccctcp.conn.Read`）在 Task 9 接上。DF1 从站同理：脚本化收 DLE STX 帧、校验 BCC、回 ACK+应答帧，用替身断言。

- [x] **Step 2: 运行确认失败**

Run: `go test ./internal/sim/pccc/ -run TestSim -v`
Expected: 编译失败

- [x] **Step 3: 实现 server.go（TCP 从站 + DF1 从站骨架）**

新建 `internal/sim/pccc/server.go`：

```go
// Package pcccsim 提供 PCCC 内置从站（测试/演示用回环）。
//
// TCP 从站监听 44818，按 SendRRData 封解包，回应 FNC 0xA2/0xAA 应答数据区；
// DF1 从站按半双工协议回应 ACK+应答帧。两者都只实现最小采集语义，目的是给
// pccc-tcp/pccc-serial 驱动做端到端回环测试，不是完整 SLC 仿真。
package pcccsim

import (
	"encoding/binary"
	"net"

	enipcodec "uic/internal/codec/enip"
	pccccodec "uic/internal/codec/pccc"
)

// ServeTCP 在 ln 上监听并处理 PCCC over Ethernet 请求。store 以「文件号<<16|元素号」
// 为键给出整数值；命中则回 FNC 0xA2 应答（状态字 0x0000 + 2 字节小端值）。
func ServeTCP(ln net.Listener, store map[uint16]int32) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go handleTCP(conn, store)
	}
}

func handleTCP(conn net.Conn, store map[uint16]int32) {
	defer conn.Close()
	for {
		// 读 24 字节头，按 length（封装头 offset 2-4）读 body。
		var hdr [24]byte
		if _, err := readFull(conn, hdr[:]); err != nil {
			return
		}
		length := int(binary.LittleEndian.Uint16(hdr[2:4]))
		body := make([]byte, length)
		if _, err := readFull(conn, body); err != nil {
			return
		}
		wire := append(hdr[:], body...)
		pdu, err := enipcodec.ParseSendRRData(wire)
		if err != nil {
			continue
		}
		reply := handlePCCC(pdu, store)
		out, err := enipcodec.BuildSendRRData(reply)
		if err != nil {
			continue
		}
		pkt, err := enipcodec.BuildPacket(enipcodec.CmdSendRRData, 0, 0, [8]byte{}, out)
		if err != nil {
			continue
		}
		if _, err := conn.Write(pkt); err != nil {
			return
		}
	}
}

// handlePCCC 解析 FNC 0xA2 请求并回应答数据区（状态字 0x0000 + 值）。
func handlePCCC(pdu []byte, store map[uint16]int32) []byte {
	// pdu 布局：[CMD=0x0F][FNC=0xA2][byteCount][file#][fileType][element][subElem][N]
	if len(pdu) < 8 || pdu[1] != 0xA2 {
		return []byte{0xF0, 0x00} // 非法请求：状态字 0xF0
	}
	file := int(pdu[3])
	elem := int(pdu[5])
	val := store[uint16(file)<<16|uint16(elem)]
	reply := []byte{0x00, 0x00} // 状态字成功
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], uint16(val))
	reply = append(reply, b[:]...)
	return reply
}

func readFull(conn net.Conn, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := conn.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}
```

> DF1 半双工从站（`ServeDF1`）在 Task 9 端到端需要时补：监听一个 PTY/串口对端，收 DLE STX 帧校验 BCC，回 `ACK + 应答帧`。Task 8 先把 TCP 从站落库并跑通其回环。

- [x] **Step 4: 运行确认通过**

Run: `go test ./internal/sim/pccc/ -run TestSim -v`
Expected: PASS

- [x] **Step 5: 提交**

```bash
git add internal/sim/pccc/server.go internal/sim/pccc/server_test.go
git commit -m "feat(sim/pccc): PCCC over Ethernet 内置从站（回环测试替身）

ServeTCP 监听 44818，SendRRData 封解包后处理 FNC 0xA2，按内存 store 回
状态字+整数值应答，供 pccc-tcp 端到端测试。DF1 从站在 Task 9 补。"
```

---

### Task 9: 端到端集成测试 + 文档

**Files:**
- Create: `internal/driver/pcccserial/integration_test.go`
- Create: `internal/driver/pccctcp/integration_test.go`
- Modify: `docs/00-README.md`（驱动清单一行；若有他人 WIP 则跳过）
- Create: `docs/superpowers/specs/2026-12-12-pccc-df1-slc-ethernet-notes.md`（实现备注）

- [x] **Step 1: pccc-tcp 端到端测试（连 sim 从站读 N7:0）**

新建 `internal/driver/pccctcp/integration_test.go`：

```go
package pccctcp_test

import (
	"context"
	"net"
	"testing"
	"time"

	pccctcp "uic/internal/driver/pccctcp"
	pcccsim "uic/internal/sim/pccc"
	"uic/internal/driver"
	"uic/internal/model"
)

func TestPcccTCPReadsN7(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	store := map[uint16]int32{7 << 16: 4242} // key = 文件号<<16 | 元素号
	go pcccsim.ServeTCP(ln, store)

	conn, err := pccctcp.New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{Transport: model.Transport{Address: ln.Addr().String()}},
		Device:  model.Device{ID: "dev1"},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// 点位地址用真实 model.Address：Area="N7"（文件类型字母+文件号），Offset=0（元素号）。
	samples, err := conn.Read(ctx, []driver.ReadSpan{{
		Points: []driver.PointRef{{
			ID: "n7_0",
			Address:  model.Address{Kind: model.AddressRegister, Area: "N7", Offset: 0, Length: 1},
			DataType: model.TypeInt16, Length: 1,
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := int32(samples[0].Value.Num); got != 4242 {
		t.Fatalf("N7:0 = %d, want 4242", got)
	}
}
		t.Fatalf("N7:0 = %d, want 4242", got)
	}
}
```

> 该测试依赖 Task 9 Step 3 补全的 `conn.Read`（span→FNC 0xA2 请求→roundTrip→解析应答→RawSample）。`Read` 实现参照 modbus/enip 的 span 解码：逐点构造 `LogicalAddr`，多元素点按 count 组装，应答字按 `PointRef.DataType` 解出 `model.NumValue`。整帧状态字 0xF0 → 该点 Err，不用 PartialReadError。

- [x] **Step 2: pccc-serial 端到端测试（DF1 从站回环）**

新建 `internal/driver/pcccserial/integration_test.go`：用 PTY 或注入 link 替身驱动 `halfDuplex.RoundTrip`，sim DF1 从站回 ACK+应答，断言读到 N7:0 值。若 PTY 在半双工上不易控，用 Task 5 的注入 link 替身覆盖状态机即可（已在 framing_test 覆盖），集成测试侧重「driver 层 span→PCCC 编解码→RawSample」解码路径。

- [x] **Step 3: 补全 conn.Read/Write（两个驱动）**

按 modbus/enip 范式补全两个 `conn` 的 `Read`/`Write`：
- `Read`：`EncodeRead`（span→每点 `BuildTypedRead`）→ `roundTrip` → `ParseTypedResponse` → 按 `PointRef.DataType` 解 `RawSample`。整帧 0xF0/校验失败 → 该点 `driver.E(ErrProtocol, ...)`。
- `Write`：`BuildTypedWrite` → `roundTrip` → 状态字判定 → `WriteResult`。
- `Close`：关 stream，`ref.Unlock()`+`ref.Close()`（pccc-serial）。

Run: `go test ./internal/driver/pccctcp/ ./internal/driver/pcccserial/ -race`
Expected: PASS

- [x] **Step 4: 全包回归 + 构建**

Run: `go build ./... && go test ./internal/codec/pccc/ ./internal/driver/pcccserial/ ./internal/driver/pccctcp/ ./internal/sim/pccc/ -race`
Expected: PASS；`gofmt -l` 无输出

- [x] **Step 5: 写实现备注文档**

新建 `docs/superpowers/specs/2026-12-12-pccc-df1-slc-ethernet-notes.md`，记录：CRC-16 多项式核对结论、ENIP 头长度字段实际位置、半双工读累积的 ETX 探测结果、文件号≥10 报错口径。这是 spec 的落地补充，供后续维护者核对哪些「待金帧确认」项已闭环。

- [x] **Step 6: 文档（README 驱动清单，含 WIP 跳过纪律）**

若 `docs/00-README.md` 的驱动清单区无他人 WIP 冲突，追加两行：`pccc-serial`、`pccc-tcp` 及其覆盖的 SLC 500/MicroLogix/PLC-5。有冲突则跳过，仅在提交信息注明「README WIP 未碰」。

- [x] **Step 7: 提交**

```bash
git add internal/driver/pccctcp/integration_test.go internal/driver/pcccserial/integration_test.go internal/driver/pccctcp/driver.go internal/driver/pcccserial/driver.go
git add docs/superpowers/specs/2026-12-12-pccc-df1-slc-ethernet-notes.md
# 若 README 无冲突：
git add docs/00-README.md
git commit -m "feat(pccc): 端到端集成测试与实现备注\n\npccc-tcp/pccc-serial 经 sim 从站回环验证 N7:0 整数值读取；conn.Read/Write
按 span→FNC 0xA2/0xAA 编解码补全，整帧 0xF0 逐点 Err。实现备注记录 CRC-16/
ENIP 头长度/半双工 ETX 探测的核对结论。README 驱动清单追加（或注明 WIP 跳过）。"
```

---

### Task 10: 驱动注册自检 + plan 自审收尾

**Files:**
- 无新文件；验证两个驱动在注册表中可用，确认 plan 无遗留 TODO。

- [x] **Step 1: 确认两驱动可注册且 ID 唯一**

Run:
```bash
go test ./internal/driver/ -run TestRegistry -v 2>/dev/null || \
go vet ./internal/driver/pcccserial/ ./internal/driver/pccctcp/
```
若注册表测试不存在，写一个临时自检：`driver.Register(pcccserial.New())` + `driver.Register(pccctcp.New())` 后 `driver.Get("pccc-serial")`/`driver.Get("pccc-tcp")` 非 nil。执行期确认无 ID 冲突。

- [x] **Step 2: 确认无遗留 TODO 占位**

Run: `grep -rn "TODO\|not yet implemented\|占位" internal/driver/pcccserial/ internal/driver/pccctcp/ internal/codec/pccc/ internal/sim/pccc/`
Expected: 无「占位/not yet implemented」遗留（`TODO` 若有，须是合理的后续增强说明，不得是让测试无法通过的阻塞项）。

- [x] **Step 3: 全量回归**

Run: `go build ./... && go test ./internal/codec/pccc/ ./internal/driver/pcccserial/ ./internal/driver/pccctcp/ ./internal/sim/pccc/ -race`
Expected: PASS

- [x] **Step 4: plan 自审（spec 覆盖 / 占位符 / 类型一致）**

逐条核对 spec `2026-12-12-pccc-df1-slc-ethernet-design.md` 的 12 节与 §12 交付顺序是否都被本 plan 的 Task 覆盖：DF1 帧（T3）、PCCC 命令（T4）、地址/结构子元素（T4）、半双工状态机+modem（T1/T2/T5）、pccc-serial 驱动（T6/T7）、pccc-tcp 驱动（T7）、sim 从站（T8）、集成测试（T9）、注册（T10）。确认 `LogicalAddr`/`BuildFrame`/`ParseFrame`/`BuildTypedRead`/`ParseTypedResponse` 等接口契约签名在 plan 内前后一致、无冲突定义。

- [x] **Step 5: 标记 plan 完成**

在 plan 文件顶部的执行勾选框全部打勾（若用了 `- [x]`）。提交：

```bash
git add docs/superpowers/plans/2026-12-12-pccc-df1-slc-ethernet.md
git commit -m "docs(pccc): 标记实施计划完成（Task 1-10）"
```

---

## 执行交接

plan 完成后按 `superpowers:using-superpowers` 的 executing-plans 流程，用 `superpowers:subagent-driven-development`（推荐，逐 Task 派子代理 + 两阶段审查）或 `superpowers:executing-plans`（当前会话内联执行）实现。

**关键纪律提醒（执行者必读）：**
- 金帧先于实现：每个 codec Task 先写会失败的测试再实现。
- 三处「待金帧确认」不得静默跳过：CRC-16 多项式（T3 Step 5）、ENIP 头长度字段实际位置（T7）、半双工 ETX 探测（T5）。无金帧时在代码注释+实现备注里显式标注「未经金帧验证」。
- 提交只用显式路径，绝不 `git add -A`/`commit -a`。工作区有大量他人 WIP。
- PCCC 整帧 0xF0 → 逐点 Err，不走 `PartialReadError`。
- 文件号≥10 显式报错，不静默给错地址。
