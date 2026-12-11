# `enip-io`：EtherNet/IP Class 1 隐式 I/O Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 新增 `enip-io` 驱动，实现 EtherNet/IP Class 1 隐式 I/O（Cyclic）读写双向：TCP 44818 上做 RegisterSession + Forward Open/Close 控制面，UDP 2222 上按 RPI 收 T→O 输入、按需发 O→T 输出。`Meta.Transports` 同时声明 `tcp` 与 `udp`。

**Architecture:** 控制面复用 `internal/codec/enip` 的封装层与 `Message Router Path` 的 Forward Open 机制，只新增隐式 I/O 需要的连接路径、传输类别（0xA3 → 0x01）、双向尺寸、Socket Address Info（0x8000/0x8001）。数据面不走封装头，是 `Item Count=2` 的裸 CPF：`0x8002`（连接 ID u32 + 序列号 u32）+ `0x00B1`（应用数据）。仿真从站在现有 TCP 显式从站之上增加 UDP 隐式端点，供回环测试。

**Tech Stack:** Go（零 CGO、零第三方依赖）、`internal/transport`（`Stream` + `Datagram`）、`internal/codec/value`。

上游设计：`docs/superpowers/specs/2026-12-11-udp-transport-and-enip-implicit-io-design.md` §5、§7、§8.2、§9、§10.3。

---

## 提交纪律（本计划执行前必读）

工作区里有**他人未提交的 WIP**：`README.md`、`docs/00-README.md`、`cmd/uic/main.go`、`internal/runtime/runtime.go`、`docs/02-synthesis/04-protocol-catalog.md` 以及 `custom`/`http`/`mc`/`fins` 相关文件。

- 新建文件（`internal/codec/enip/implicit*.go`、`internal/driver/enipio/*`、`internal/sim/enip/io*.go`、`cmd/uic/enipioread.go`、`examples/enip-io.json`）可以直接 `git add <路径>`。
- 已有他人改动的文件（`internal/runtime/runtime.go`、`cmd/uic/main.go`、`README.md`、`docs/00-README.md`）**禁止整文件 `git add`**，只能 `git add -p <路径>` 逐个确认只暂存本计划的 hunk。若无法确认，先跳过这两个文件的注册/CLI 改动，把它们挪到 WIP 落地之后再做——**不要**为了跑通自检而把别人的改动一起提交。
- `docs/02-synthesis/04-protocol-catalog.md` 有 WIP：**不改**它。

---

## 关键协议事实（写死在计划里，防止实现时临场猜测）

| 项 | 值 | 来源 |
|---|---|---|
| 隐式 UDP 端口 | 2222 | CIP Vol 2 §2-4.1（EtherNet/IP 默认 I/O 端口） |
| 数据面 CPF | Item Count=2：`0x8002`(len 8) + `0x00B1`(len N)，**无** 24 字节封装头 | ODVA ENIP Spec Vol 2 Table 2-4.1 / OpENer `cipconnectionmanager.c` |
| 0x8002 负载 | 连接 ID(u32 LE) + 序列号(u32 LE) | 同上 |
| Class 1 transport class | `0x01`（不是显式的 0xA3） | CIP Vol 1 Table 3-5.3 |
| 连接类型 点对点 | `0x02` | CIP Vol 1 Table 3-5.4 |
| 生产触发方式 循环 | `0x00` | CIP Vol 1 Table 3-5.6 |
| 方向 客户端 | `0x00` | CIP Vol 1 Table 3-5.7 |
| 连接路径 | `20 04 24 <config>` → `2C <output>` → `2C <input>`（Class 0x04 → 配置 → O→T → T→O） | OpENer `eip_connection_manager.c`；Hilscher EIPScanner |
| Forward Open 需带 Socket Address | CPF `0x8000`/`0x8001`，len 16：family=htons(2)、port BE、addr 4 字节、8 字节零 | ODVA ENIP Vol 2 Table 2-4.4 |
| 序列号判定 | 用 `0x8002` 的 u32，模 2^32 算术判旧帧/重复帧；**不用** `0x00B1` 的 u16（cyclic 下不保证自增） | 实测 + OpENer |

> **写语义约定（必须写进 `Meta.Description`、README、CHANGELOG）**：`Write` 只把值写入 O→T 输出缓冲并立即返回成功，**不表示设备已确认**。要确认只能靠设备把回显放进 input 程序集，由下一轮 `Read` 读回。

---

## 文件结构

| 文件 | 职责 |
|---|---|
| `internal/codec/enip/implicit.go`（新建） | `BuildConnectionPath`、`BuildImplicitFrame`、`ParseImplicitFrame`、`ForwardOpenCPFItems` |
| `internal/codec/enip/connected.go`（修改） | `ForwardOpen` 加 `TransportClass`/`OTConnectionSize`/`TOConnectionSize`；`BuildForwardOpen` 使用它们（零值退回现有 Class 3 行为） |
| `internal/codec/enip/implicit_test.go`（新建） | 金帧 + 路径 + sockaddr 条目的字节级断言 |
| `internal/codec/enip/connected_test.go`（修改） | 追加「零值等价于旧行为」的回归测试 |
| `internal/driver/enipio/`（新建包） | `driver.go`（Meta/Open）、`session.go`（TCP 控制面）、`io.go`（UDP 数据面、序列号、读写缓冲）、`driver_test.go`、`session_test.go`、`meta_test.go` |
| `internal/sim/enip/io.go`（新建） | `NewServerWithIO`、UDP 隐式端点、T→O 生产循环、O→T 接收回调 |
| `internal/sim/enip/io_test.go`（新建） | 从站侧 UDP 隐式端点测试 |
| `internal/sim/enip/server.go`（修改） | `Server` 加 `pc`/`io`；`forwardOpen` 解析连接路径与双向尺寸；`Close` 覆盖 UDP |
| `internal/runtime/runtime.go`（修改） | `RegisterBuiltins` 注册 `enipio.New()` |
| `cmd/uic/enipioread.go`（新建） | 自检命令 |
| `cmd/uic/main.go`（修改） | `enipioread` 子命令 + `sim -protocol enip-io` |
| `examples/enip-io.json`（新建） | 示例 |
| `CHANGELOG.md`、`README.md`、`docs/00-README.md`、`docs/02-synthesis/05-repo-southbound-coverage.md`（修改） | 文档（只改本轮 hunk） |

---

### Task 1: codec — 连接路径与隐式帧

**Files:**
- Create: `internal/codec/enip/implicit.go`
- Test: `internal/codec/enip/implicit_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/codec/enip/implicit_test.go`：

```go
package enip

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestBuildConnectionPathClass1(t *testing.T) {
	got, err := BuildConnectionPath(0, 1, 2)
	if err != nil {
		t.Fatalf("BuildConnectionPath: %v", err)
	}
	// 20 04 24 01 | 2C 01 | 2C 02
	want := []byte{0x20, 0x04, 0x24, 0x01, 0x2C, 0x01, 0x2C, 0x02}
	if !bytes.Equal(got, want) {
		t.Fatalf("path = % x, want % x", got, want)
	}
}

func TestBuildConnectionPathConfigZero(t *testing.T) {
	got, err := BuildConnectionPath(0, 100, 101)
	if err != nil {
		t.Fatalf("BuildConnectionPath: %v", err)
	}
	// 配置程序集用实例段 24 00；输出/输入用连接点段 2C 64 / 2C 65。
	// 注意：2C 是「连接点」段，不是 LogicalPath 生成的 20 2C 24 xx。
	want := []byte{0x20, 0x04, 0x24, 0x00, 0x2C, 0x64, 0x2C, 0x65}
	if !bytes.Equal(got, want) {
		t.Fatalf("path = % x, want % x", got, want)
	}
}

func TestBuildConnectionPathPadsToWords(t *testing.T) {
	got, err := BuildConnectionPath(300, 100, 101)
	if err != nil {
		t.Fatalf("BuildConnectionPath: %v", err)
	}
	// 配置实例 300 = 0x012C 用 16 位实例段 25 2C 01（3 字节），
	// 连接点仍是 8 位；总长 9 是奇数，末尾补一个 0 字节凑成整字。
	want := []byte{0x20, 0x04, 0x25, 0x2C, 0x01, 0x2C, 0x64, 0x2C, 0x65, 0x00}
	if !bytes.Equal(got, want) {
		t.Fatalf("path = % x, want % x", got, want)
	}
	if len(got)%2 != 0 {
		t.Fatalf("path length %d is not 16-bit aligned", len(got))
	}
}

func TestBuildImplicitFrameGolden(t *testing.T) {
	payload := []byte{0xDE, 0xAD, 0xBE, 0xEF}
	got, err := BuildImplicitFrame(0x11223344, 7, payload)
	if err != nil {
		t.Fatalf("BuildImplicitFrame: %v", err)
	}
	// 隐式帧没有 Interface Handle/Timeout 头。Sequence Count(2) 在前面，
	// 然后才是应用数据。
	// 02 00 | 02 80 08 00 | 44 33 22 11 | 07 00 00 00
	// | B1 00 06 00 | 07 00 | DE AD BE EF
	want := []byte{
		0x02, 0x00, 0x02, 0x80, 0x08, 0x00,
		0x44, 0x33, 0x22, 0x11, 0x07, 0x00, 0x00, 0x00,
		0xB1, 0x00, 0x06, 0x00, 0x07, 0x00, 0xDE, 0xAD, 0xBE, 0xEF,
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("frame = % x\nwant    % x", got, want)
	}
}

func TestBuildImplicitFrameOddPayloadPads(t *testing.T) {
	got, err := BuildImplicitFrame(1, 0, []byte{0xAA, 0xBB, 0xCC})
	if err != nil {
		t.Fatalf("BuildImplicitFrame: %v", err)
	}
	// 0x00B1 的数据是 seqCount(2) + 3 字节载荷 = 5（奇数），必须补齐到
	// 16 位边界；长度字段仍然是 5（不含补齐）。
	last := got[len(got)-1]
	if last != 0 {
		t.Fatalf("odd payload not padded: last byte %#x", last)
	}
	if n := binary.LittleEndian.Uint16(got[16:18]); n != 5 {
		t.Fatalf("item length = %d, want 5", n)
	}
}

func TestParseImplicitFrameRoundTrip(t *testing.T) {
	payload := []byte{1, 2, 3, 4, 5}
	raw, err := BuildImplicitFrame(0xDEADBEEF, 0xFFFFFFFF, payload)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	id, seq, data, err := ParseImplicitFrame(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if id != 0xDEADBEEF || seq != 0xFFFFFFFF {
		t.Fatalf("id/seq = %#x/%#x", id, seq)
	}
	if !bytes.Equal(data, payload) {
		t.Fatalf("payload = % x", data)
	}
}

func TestParseImplicitFrameRejectsExplicitEncoding(t *testing.T) {
	// 显式报文用 0x00A1 作地址条目；隐式解析必须拒绝，而不是把它当连接 ID。
	raw := []byte{
		0x02, 0x00, 0xA1, 0x00, 0x04, 0x00, 1, 2, 3, 4,
		0xB1, 0x00, 0x04, 0x00, 0x00, 0x00, 0xAA, 0xBB,
	}
	if _, _, _, err := ParseImplicitFrame(raw); err == nil {
		t.Fatal("expected error for 0x00A1 address item")
	}
}

func TestParseImplicitFrameRejectsMissingData(t *testing.T) {
	raw := []byte{
		0x01, 0x00, 0x02, 0x80, 0x08, 0x00,
		0x44, 0x33, 0x22, 0x11, 0x00, 0x00, 0x00, 0x00,
	}
	if _, _, _, err := ParseImplicitFrame(raw); err == nil {
		t.Fatal("expected error for frame without 0x00B1")
	}
}

func TestBuildForwardOpenCPFItems(t *testing.T) {
	items, err := ForwardOpenCPFItems("192.168.1.10", 2222)
	if err != nil {
		t.Fatalf("ForwardOpenCPFItems: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
	if items[0].Type != ItemSocketAddressInfoOT || items[1].Type != ItemSocketAddressInfoTO {
		t.Fatalf("types = %#x/%#x", items[0].Type, items[1].Type)
	}
	for _, it := range items {
		if len(it.Data) != 16 {
			t.Fatalf("item %#x length = %d, want 16", it.Type, len(it.Data))
		}
		if n := binary.BigEndian.Uint16(it.Data[0:2]); n != 2 { // AF_INET
			t.Fatalf("family = %d, want 2", n)
		}
		if p := binary.BigEndian.Uint16(it.Data[2:4]); p != 2222 {
			t.Fatalf("port = %d, want 2222", p)
		}
		if !bytes.Equal(it.Data[4:8], []byte{192, 168, 1, 10}) {
			t.Fatalf("addr = % x", it.Data[4:8])
		}
		if !bytes.Equal(it.Data[8:16], make([]byte, 8)) {
			t.Fatalf("trailing bytes must be zero: % x", it.Data[8:16])
		}
	}
}

func TestForwardOpenCPFItemsRejectIPv6(t *testing.T) {
	if _, err := ForwardOpenCPFItems("::1", 2222); err == nil {
		t.Fatal("expected error for IPv6 address")
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/codec/enip/ -run 'ConnectionPath|ImplicitFrame|ForwardOpenCPF' -v`
Expected: 编译失败 `undefined: BuildConnectionPath`。

- [ ] **Step 3: 实现 `internal/codec/enip/implicit.go`**

```go
package enip

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
)

// 隐式（Class 1）I/O 相关的 CPF 条目类型。
const (
	// ItemSocketAddressInfoOT / TO 是 Forward Open 的 CPF 里告诉目标
	// 「我这一端监听哪个 UDP 端点」的条目。少了它们，目标不知道往哪里
	// 送 T→O 数据，连接能开成功但永远收不到数据。
	ItemSocketAddressInfoOT uint16 = 0x8000
	ItemSocketAddressInfoTO uint16 = 0x8001
)

// BuildConnectionPath 生成 Class 1 I/O 的连接路径。
//
// 顺序是 Class 0x04（Assembly Object）→ 配置程序集 → O→T 输出程序集 →
// T→O 输入程序集。**顺序错了设备会回 0x01（连接大小不符）而不是报路径
// 错**，所以这里不接受调用方自定义顺序。
//
// 段类型码有两种，不能混：
//
//	0x24 / 0x25  实例段（Instance ID）——配置程序集用这个
//	0x2C / 0x2D  连接点段（Connection Point）——O→T / T→O 程序集用这个
//
// 不能用 LogicalPath(0x2C, n)：它会生成 `20 2C 24 n`（把 0x2C 当 Class），
// 设备会把它当成 Class 0x2C 的实例 n，路径解析失败或匹配到错误的连接点。
func BuildConnectionPath(config, output, input int) ([]byte, error) {
	if config < 0 || config > 0xFFFF || output < 0 || output > 0xFFFF || input < 0 || input > 0xFFFF {
		return nil, errors.New("enip: assembly instance must be 0..65535")
	}
	seg := func(base byte, v int) []byte {
		if v <= 0xFF {
			return []byte{base, byte(v)}
		}
		return []byte{base + 1, byte(v), byte(v >> 8)}
	}
	out := []byte{0x20, 0x04} // Class Segment: Assembly Object (04)
	out = append(out, seg(0x24, config)...)
	out = append(out, seg(0x2C, output)...)
	out = append(out, seg(0x2C, input)...)
	// 连接路径按 16 位字数报长度，奇数长度必须补一个 0 字节：少补这一字节，
	// 设备按 words*2 读到的路径会缺最后半个字节。
	if len(out)%2 != 0 {
		out = append(out, 0)
	}
	return out, nil
}

// BuildImplicitFrame 生成一条 Class 1 隐式 I/O 帧。
//
// 布局与显式报文的 CPF **不同**：隐式报文没有 Interface Handle(4) 与
// Timeout(2) 这两个字段，开头直接是 Item Count。OpENer 的
// AssembleLinearMessage 只在 message_router_response 非空（SendRRData/
// SendUnitData）时才写那 6 个字节；AssembleIOMessage 传 NULL，因此隐式帧
// 从 Item Count 开始。用 BuildCPF 会多写 8 字节，目标侧会把 item count
// 读成 0，整帧被丢弃。
//
// 第二个差别：Class 1 的 Connected Data Item 以 2 字节 Sequence Count 开头，
// 之后才是程序集数据。这个 16 位计数器与 0x8002 里的 32 位序列号是两个
// 独立字段；这里用 sequence 的低 16 位填它，保证单调。
func BuildImplicitFrame(connID, sequence uint32, data []byte) ([]byte, error) {
	if len(data) > MaxPayload-2 {
		return nil, fmt.Errorf("enip: implicit payload too large: %d", len(data))
	}
	out := make([]byte, 0, 2+4+8+4+2+len(data)+1)
	out = appendU16(out, 2) // item count
	out = appendU16(out, ItemSequencedAddress)
	out = appendU16(out, 8)
	out = appendU32(out, connID)
	out = appendU32(out, sequence)
	out = appendU16(out, ItemConnectedData)
	out = appendU16(out, uint16(len(data)+2))
	out = appendU16(out, uint16(sequence))
	out = append(out, data...)
	if len(out)%2 == 1 {
		out = append(out, 0) // CPF 条目按 16 位对齐
	}
	return out, nil
}

// ParseImplicitFrame 解析一条隐式 I/O 帧，返回连接 ID、序列号与应用数据。
//
// 只接受 0x8002 作地址：0x00A1 是显式 Class 3 的地址条目，把它当连接 ID
// 解析出来的值会让「按连接 ID 过滤」失效，结果是拿别人的数据当自己的。
//
// 返回的 data 已剥掉 Connected Data Item 开头的 2 字节 Sequence Count。
func ParseImplicitFrame(b []byte) (connID, sequence uint32, data []byte, err error) {
	if len(b) < 2 {
		return 0, 0, nil, errors.New("enip: implicit frame too short")
	}
	count := int(binary.LittleEndian.Uint16(b[0:2]))
	if count < 1 || count > 8 {
		return 0, 0, nil, fmt.Errorf("enip: implausible implicit item count %d", count)
	}
	off := 2
	readItem := func() (typ uint16, payload []byte, err error) {
		if off+4 > len(b) {
			return 0, nil, errors.New("enip: truncated implicit item header")
		}
		typ = binary.LittleEndian.Uint16(b[off:])
		n := int(binary.LittleEndian.Uint16(b[off+2:]))
		off += 4
		if off+n > len(b) {
			return 0, nil, errors.New("enip: truncated implicit item body")
		}
		payload = b[off : off+n]
		off += n
		if n%2 == 1 {
			off++ // 跳过 16 位对齐填充
		}
		return typ, payload, nil
	}

	var haveAddr, haveData bool
	for i := 0; i < count; i++ {
		typ, payload, ierr := readItem()
		if ierr != nil {
			return 0, 0, nil, ierr
		}
		switch typ {
		case ItemSequencedAddress:
			if len(payload) != 8 {
				return 0, 0, nil, fmt.Errorf("enip: sequenced address length %d, want 8", len(payload))
			}
			connID = binary.LittleEndian.Uint32(payload[0:])
			sequence = binary.LittleEndian.Uint32(payload[4:])
			haveAddr = true
		case ItemConnectedData:
			if haveData {
				return 0, 0, nil, errors.New("enip: multiple connected data items")
			}
			if len(payload) < 2 {
				return 0, 0, nil, errors.New("enip: connected data item shorter than its sequence count")
			}
			data = payload[2:]
			haveData = true
		case ItemConnectedAddress:
			return 0, 0, nil, errors.New("enip: 0x00A1 address item found in implicit I/O frame")
		}
	}
	if !haveAddr {
		return 0, 0, nil, errors.New("enip: implicit I/O frame missing 0x8002")
	}
	if !haveData {
		return 0, 0, nil, errors.New("enip: implicit I/O frame missing 0x00B1")
	}
	return connID, sequence, data, nil
}

// ForwardOpenCPFItems 生成 Forward Open 的 CPF 条目：本端 O→T 与 T→O 的
// UDP 端点。addr 是本机网卡地址（IPv4），port 是本端 UDP 端口。
func ForwardOpenCPFItems(addr string, port uint16) ([]Item, error) {
	ip := net.ParseIP(addr)
	if ip == nil {
		return nil, fmt.Errorf("enip: bad local address %q", addr)
	}
	v4 := ip.To4()
	if v4 == nil {
		return nil, fmt.Errorf("enip: socket address info requires IPv4, got %q", addr)
	}
	build := func(t uint16) Item {
		d := make([]byte, 16)
		// family 与 port 是网络字节序；地址本身是 4 个字节原样。
		binary.BigEndian.PutUint16(d[0:], 2) // AF_INET
		binary.BigEndian.PutUint16(d[2:], port)
		copy(d[4:8], v4)
		return Item{Type: t, Data: d}
	}
	return []Item{build(ItemSocketAddressInfoOT), build(ItemSocketAddressInfoTO)}, nil
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./internal/codec/enip/ -run 'ConnectionPath|ImplicitFrame|ForwardOpenCPF' -v`
Expected: 全部 PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/codec/enip/implicit.go internal/codec/enip/implicit_test.go
git commit -m "feat(codec/enip): 隐式 I/O 帧、连接路径与 Socket Address 条目"
```

---

### Task 2: codec — `ForwardOpen` 支持 Class 1 双向尺寸

**Files:**
- Modify: `internal/codec/enip/connected.go:34-56`（结构体）、`internal/codec/enip/connected.go:56-98`（构建）
- Modify: `internal/codec/enip/connected.go:147-160`（`BuildForwardClose` 带 path）
- Test: `internal/codec/enip/connected_test.go`（追加）

- [ ] **Step 1: 写回归测试（先确认现状，再确认扩展不改旧行为）**

追加到 `internal/codec/enip/connected_test.go`：

```go
func TestForwardOpenDefaultsStayClass3(t *testing.T) {
	path, err := MessageRouterPath()
	if err != nil {
		t.Fatalf("path: %v", err)
	}
	req, err := BuildForwardOpen(ForwardOpen{
		SerialNumber: 1, VendorID: 1, OriginatorSerial: 1,
		OTRPI: 2_000_000, TORPI: 2_000_000,
		ConnectionSize: 500, ConnectionPath: path,
	})
	if err != nil {
		t.Fatalf("BuildForwardOpen: %v", err)
	}
	// 传输类别字节紧跟连接路径长度字节，位置随字段长度变化，这里只断言
	// 「路径之前的最后一个非路径字节是 0xA3」——它就是 TransportClass3。
	body := req[len(req)-len(path)-2:]
	if body[0] != TransportClass3 {
		t.Fatalf("transport class = %#x, want %#x", body[0], TransportClass3)
	}
}

func TestForwardOpenClass1DirectionalSizes(t *testing.T) {
	path, err := BuildConnectionPath(0, 1, 2)
	if err != nil {
		t.Fatalf("path: %v", err)
	}
	req, err := BuildForwardOpen(ForwardOpen{
		TransportClass:     TransportClass1,
		SerialNumber: 1, VendorID: 1, OriginatorSerial: 1,
		OTRPI: 100_000, TORPI: 100_000,
		OTConnectionSize: 4, TOConnectionSize: 8,
		ConnectionPath: path,
	})
	if err != nil {
		t.Fatalf("BuildForwardOpen: %v", err)
	}
	// 网络连接参数：0x4200 | 尺寸。Class 1 必须带方向位（客户端=0x00），
	// 尺寸按方向分别写入。
	netParams := func(size uint16) []byte {
		v := uint16(0x4200) | size&0x01FF
		return []byte{byte(v), byte(v >> 8)}
	}
	if !bytes.Contains(req, netParams(4)) {
		t.Fatalf("O→T size 4 not encoded: % x", req)
	}
	if !bytes.Contains(req, netParams(8)) {
		t.Fatalf("T→O size 8 not encoded: % x", req)
	}
	if !bytes.Contains(req, []byte{TransportClass1, byte(len(path) / 2)}) {
		t.Fatalf("transport class/path length not encoded: % x", req)
	}
}

func TestForwardOpenRejectsAsymmetricWithoutClass1(t *testing.T) {
	path, _ := MessageRouterPath()
	_, err := BuildForwardOpen(ForwardOpen{
		SerialNumber: 1, VendorID: 1, OriginatorSerial: 1,
		OTRPI: 1e6, TORPI: 1e6,
		OTConnectionSize: 4, TOConnectionSize: 8,
		ConnectionPath: path,
	})
	if err == nil {
		t.Fatal("expected error: Class 3 cannot have asymmetric sizes")
	}
}

func TestForwardCloseCarriesPath(t *testing.T) {
	path, err := BuildConnectionPath(0, 1, 2)
	if err != nil {
		t.Fatalf("path: %v", err)
	}
	req, err := BuildForwardClose(0x0A, 0x0E, 7, 1, 1, path)
	if err != nil {
		t.Fatalf("BuildForwardClose: %v", err)
	}
	if !bytes.HasSuffix(req, path) {
		t.Fatalf("close request does not end with connection path: % x", req)
	}
	if req[len(req)-len(path)-1] != byte(len(path)/2) {
		t.Fatalf("path length byte = %#x", req[len(req)-len(path)-1])
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/codec/enip/ -run 'ForwardOpen|ForwardClose' -v`
Expected: 编译失败（`undefined: TransportClass1`、字段不存在、`BuildForwardClose` 参数个数不符）。

- [ ] **Step 3: 扩展 `ForwardOpen`**

`connected.go` 常量区加：

```go
// TransportClass1 是 Class 1（隐式 I/O、循环生产/消费）的传输类别字节。
// 低 4 位 0x01 = Class 1；高 4 位保留为 0（Class 3 用 0xA3 表示「应用对象
// 触发」，两者不能混）。
const TransportClass1 byte = 0x01
```

结构体替换 `ConnectionSize uint16` 为：

```go
	// OTConnectionSize / TOConnectionSize 是 O→T 与 T→O 两个方向的连接
	// 可承载字节数。Class 1 下两者可以不同（输出 4 字节、输入 8 字节是
	// 常见配置）；Class 3 必须相等，此时只填 ConnectionSize。
	OTConnectionSize uint16
	TOConnectionSize uint16
	// ConnectionSize 保留给 Class 3 的单尺寸写法；为 0 时才读上面两个。
	ConnectionSize uint16
	// TransportClass 为 0 时按 TransportClass3 处理（保持既有调用点不动）。
	TransportClass byte
```

- [ ] **Step 4: 改 `BuildForwardOpen`**

在 `words` 计算之后、原尺寸校验之前插入：

```go
	class := o.TransportClass
	if class == 0 {
		class = TransportClass3
	}
	otSize, toSize := o.OTConnectionSize, o.TOConnectionSize
	if otSize == 0 && toSize == 0 {
		// 旧调用点只填 ConnectionSize：按单尺寸处理，行为与改前一致。
		otSize, toSize = o.ConnectionSize, o.ConnectionSize
	}
	if otSize == 0 || toSize == 0 {
		return nil, errors.New("enip: Forward Open connection size must be >= 1")
	}
	if otSize != toSize && class != TransportClass1 {
		return nil, errors.New("enip: asymmetric connection sizes require TransportClass1")
	}
	if !o.Extended && (otSize > 511 || toSize > 511) {
		return nil, fmt.Errorf("enip: connection size %d/%d exceeds 511; use a large Forward Open", otSize, toSize)
	}
```

把原来两处 `appendNetParams(data, o.ConnectionSize, o.Extended)` 分别改为 `appendNetParams(data, otSize, o.Extended)` 与 `appendNetParams(data, toSize, o.Extended)`，并把 `TransportClass3` 改为 `class`。

**并删除原来基于 `o.ConnectionSize` 的三段校验**（已由上段覆盖），避免两套规则打架。要删的正好是这三段（函数开头 `words`/`wireWords` 计算之前的那一块）：

```go
	if o.ConnectionSize == 0 {
		return nil, errors.New("enip: Forward Open connection size must be >= 1")
	}
	if !o.Extended && o.ConnectionSize > 511 {
		// 标准格式的网络连接参数只有 9 位给尺寸。硬塞 16 位会把高字节
		// 写进方向/类型位，设备读到的连接参数完全是另一个东西。
		return nil, fmt.Errorf("enip: connection size %d exceeds 511; use a large Forward Open", o.ConnectionSize)
	}
```

删完后 `ConnectionSize` 仍然保留在 `ForwardOpen` 结构体里，但**只有**在 `OTConnectionSize`/`TOConnectionSize` 都为 0 时作为兜底（见 Step 4 开头的赋值）。不要在同一次改动里顺手删掉字段——`internal/driver/enip/driver.go` 与既有测试还在用它。

- [ ] **Step 5: `appendNetParams` 加方向位**

Class 1 的网络连接参数必须声明方向与触发方式，否则设备按默认值理解为「任意方向、应用触发」，连接会开成错的形状。改成：

```go
func appendNetParams(b []byte, size uint16, extended bool) []byte {
	// 0x4200：点对点 + 可变长度 + 低优先级。Class 1 额外要求方向位
	// （客户端 0x00 已在 0x4200 里）与生产触发方式（循环 0x00）。
	const base uint32 = 0x4200
	if extended {
		return appendU32(b, base<<16|uint32(size))
	}
	return appendU16(b, uint16(base)|size&0x01FF)
}
```

> 说明：`0x4200` 的高 4 位方向本来就是客户端，因此这里**不改常量**——改它会让现有 Class 3 报文变形状。只在计划里记录语义，避免实现者「顺手优化」。

- [ ] **Step 6: `BuildForwardClose` 带 path**

签名与实现改为：

```go
func BuildForwardClose(priority, ticks byte, serialNumber, vendorID uint16, originatorSerial uint32, connectionPath []byte) ([]byte, error) {
	cm, err := ConnectionManagerPath()
	if err != nil {
		return nil, err
	}
	if len(connectionPath) == 0 {
		return nil, errors.New("enip: Forward Close needs a connection path")
	}
	if len(connectionPath)%2 != 0 {
		return nil, fmt.Errorf("enip: connection path must be 16-bit aligned, got %d bytes", len(connectionPath))
	}
	if len(connectionPath)/2 > 255 {
		return nil, fmt.Errorf("enip: connection path too long: %d words", len(connectionPath)/2)
	}
	data := make([]byte, 0, 10+len(connectionPath))
	data = append(data, priority, ticks)
	data = appendU16(data, serialNumber)
	data = appendU16(data, vendorID)
	data = appendU32(data, originatorSerial)
	data = append(data, byte(len(connectionPath)/2))
	data = append(data, connectionPath...)
	return BuildRequest(ServiceForwardClose, cm, data)
}
```

- [ ] **Step 7: 修 3 处既有调用点**

**(a) `internal/driver/enip/driver.go:395`** — `BuildForwardClose(linkPriority, linkTimeoutTicks, st.serial, st.vendor, st.origSerial)` 追加 path 参数：

```go
	path, perr := enipcodec.MessageRouterPath()
	if perr != nil {
		return driver.E(driver.ErrInternal, "forward-close", c.cfg.Device.ID, perr.Error(), false, perr)
	}
	req, err := enipcodec.BuildForwardClose(linkPriority, linkTimeoutTicks, st.serial, st.vendor, st.origSerial, path)
```

（把原有 `req, err := ...` 一行替换掉，`perr` 检查插在它前面。）

**(b) `internal/codec/enip/connected_test.go` 的 `TestBuildForwardCloseGolden`** — 金帧末尾多了「路径字数 + 路径」：

```go
func TestBuildForwardCloseGolden(t *testing.T) {
	path, err := MessageRouterPath()
	if err != nil {
		t.Fatal(err)
	}
	b, err := BuildForwardClose(0x0A, 0x0E, 0x99AA, 0xBBCC, 0xDDEEFF00, path)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{
		0x4E, 0x02, 0x20, 0x06, 0x24, 0x01,
		0x0A, 0x0E,
		0xAA, 0x99,
		0xCC, 0xBB,
		0x00, 0xFF, 0xEE, 0xDD,
		0x02,                   // 路径字数
		0x20, 0x02, 0x24, 0x01, // Message Router Path
	}
	if !bytes.Equal(b, want) {
		t.Fatalf("Forward Close =\n% x\nwant\n% x", b, want)
	}
}
```

**(c) `internal/sim/enip/server_more_test.go:418`** — 补 path：

```go
	closePath, _ := enipcodec.MessageRouterPath()
	closeReq, _ := enipcodec.BuildForwardClose(0, 0, 0x1234, 0x5678, 0x9ABCDEF0, closePath)
```

- [ ] **Step 8: 跑全部 ENIP 测试**

Run: `go test ./internal/codec/enip/ ./internal/driver/enip/ ./internal/sim/enip/`
Expected: 全绿。若 `internal/sim/enip/forwardClose` 因新增 path 长度字节而错位，按 Step 9 修。

- [ ] **Step 9: 修仿真从站的 Forward Close 解析**

`internal/sim/enip/server.go` 的 `forwardClose` 原来从 `req.Data[2:]` 读序列号，新增一个字节（路径长度）后偏移不变（长度字节在末尾），**但**必须容忍路径存在以验证格式。把它改为：

```go
func (s *Server) forwardClose(req enipcodec.Request) []byte {
	if len(req.Data) < 11 {
		return mustReply(req.Service, 0x03, nil, nil)
	}
	serial := binary.LittleEndian.Uint16(req.Data[2:])
	words := int(req.Data[10])
	if len(req.Data) < 11+words*2 {
		return mustReply(req.Service, 0x03, nil, nil)
	}
	s.mu.Lock()
	for id, sn := range s.links {
		if sn == serial {
			delete(s.links, id)
		}
	}
	s.mu.Unlock()
	return mustReply(req.Service, 0, nil, nil)
}
```

- [ ] **Step 10: 提交**

```bash
git add internal/codec/enip/connected.go internal/codec/enip/connected_test.go \
        internal/driver/enip/driver.go internal/sim/enip/server.go internal/sim/enip/server_more_test.go
git commit -m "feat(codec/enip): ForwardOpen 支持 Class 1 双向尺寸，ForwardClose 携带连接路径"
```

---

### Task 3: `enip-io` 驱动骨架（Meta + Open 参数校验）

**Files:**
- Create: `internal/driver/enipio/driver.go`
- Test: `internal/driver/enipio/meta_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/driver/enipio/meta_test.go`：

```go
package enipio

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
)

func baseConfig(kind, addr string) driver.OpenConfig {
	return driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch", Protocol: "enip-io",
			Transport: model.Transport{Kind: kind, Address: addr},
			Timeout:   model.Duration(2 * time.Second),
		},
		Device: model.Device{
			ID: "dev", ChannelID: "ch", Enabled: true,
			Interval: model.Duration(100 * time.Millisecond),
			Labels:   map[string]string{"inputBytes": "8", "outputBytes": "4"},
			Points: []model.Point{{
				ID: "in0", Enabled: true, DataType: model.TypeUint16,
				Address: model.Address{Kind: model.AddressRegister, Area: "input", Offset: 0, Length: 2, Bit: -1},
			}},
		},
	}
}

func TestMetaDeclaresTCPAndUDP(t *testing.T) {
	m := New().Meta()
	if m.ID != "enip-io" {
		t.Fatalf("ID = %q", m.ID)
	}
	has := map[string]bool{}
	for _, tr := range m.Transports {
		has[tr] = true
	}
	if !has["tcp"] || !has["udp"] {
		t.Fatalf("Transports = %v, want tcp+udp", m.Transports)
	}
	if m.Capabilities.Read != driver.CapSupported || m.Capabilities.Write != driver.CapSupported {
		t.Fatalf("read/write must be supported: %+v", m.Capabilities)
	}
	if m.Capabilities.Subscribe != driver.CapUnsupported {
		t.Fatalf("Subscribe = %q; I/O is polled from a buffer, not pushed to the collector", m.Capabilities.Subscribe)
	}
	if m.Description == "" || !strings.Contains(m.Description, "Write") ||
		!strings.Contains(m.Description, "不表示设备已确认") {
		t.Fatalf("Description must state the write semantics, got %q", m.Description)
	}
}

func TestOpenRejectsBadConfig(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*driver.OpenConfig)
		want   driver.ErrorKind
	}{
		{"serial transport", func(c *driver.OpenConfig) { c.Channel.Transport.Kind = "serial" }, driver.ErrUnsupported},
		{"missing address", func(c *driver.OpenConfig) { c.Channel.Transport.Address = "" }, driver.ErrUnsupported},
		{"missing inputBytes", func(c *driver.OpenConfig) { delete(c.Device.Labels, "inputBytes") }, driver.ErrUnsupported},
		{"zero outputBytes", func(c *driver.OpenConfig) { c.Device.Labels["outputBytes"] = "0" }, driver.ErrUnsupported},
		{"bad rpi", func(c *driver.OpenConfig) { c.Device.Labels["rpi"] = "soon" }, driver.ErrUnsupported},
		{"negative localPort", func(c *driver.OpenConfig) { c.Device.Labels["localPort"] = "-1" }, driver.ErrUnsupported},
		{"bad staleAfter", func(c *driver.OpenConfig) { c.Device.Labels["staleAfter"] = "never" }, driver.ErrUnsupported},
		{"bad timeoutMultiplier", func(c *driver.OpenConfig) { c.Device.Labels["timeoutMultiplier"] = "9" }, driver.ErrUnsupported},
		{"odd connectionPath", func(c *driver.OpenConfig) { c.Device.Labels["connectionPath"] = "20042401" }, driver.ErrUnsupported},
		{"non-hex connectionPath", func(c *driver.OpenConfig) { c.Device.Labels["connectionPath"] = "zzzz" }, driver.ErrUnsupported},
		{"short output buffer", func(c *driver.OpenConfig) {
			c.Device.Labels["outputBytes"] = "2"
			c.Device.Points[0].Address = model.Address{Kind: model.AddressRegister, Area: "output", Offset: 0, Length: 4, Bit: -1}
			c.Device.Points[0].DataType = model.TypeUint32
		}, driver.ErrAddress},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseConfig("tcp", "127.0.0.1:1")
			tc.mutate(&cfg)
			_, err := New().Open(context.Background(), cfg)
			if err == nil {
				t.Fatal("expected error")
			}
			if k := driver.KindOf(err); k != tc.want {
				t.Fatalf("kind = %q, want %q (%v)", k, tc.want, err)
			}
		})
	}
}

func TestBuildPlanDefaultsAndRawPath(t *testing.T) {
	cfg := baseConfig("tcp", "10.0.0.5")
	p, err := buildPlan(cfg)
	if err != nil {
		t.Fatalf("buildPlan: %v", err)
	}
	// 默认 staleAfter = max(3*rpi, 500ms)；默认 rpi 100ms → 500ms。
	if p.staleAfter != 500*time.Millisecond {
		t.Fatalf("staleAfter = %v, want 500ms", p.staleAfter)
	}
	if p.timeoutMult != 3 || p.timeoutTicks < 1 {
		t.Fatalf("watchdog = ticks %d mult %d", p.timeoutTicks, p.timeoutMult)
	}
	if len(p.path) != 0 {
		t.Fatalf("path should be empty when connectionPath is absent, got % x", p.path)
	}
	// 没写端口时：kind=tcp → 控制面默认 44818，数据面 2222。
	if p.controlAddr != "10.0.0.5:44818" || p.ioAddr != "10.0.0.5:2222" {
		t.Fatalf("addr = %q / %q", p.controlAddr, p.ioAddr)
	}

	cfg.Device.Labels["connectionPath"] = "20 04 2C 64 2C 65"
	cfg.Device.Labels["staleAfter"] = "2s"
	cfg.Device.Labels["localPort"] = "2222"
	p, err = buildPlan(cfg)
	if err != nil {
		t.Fatalf("buildPlan with raw path: %v", err)
	}
	if want := []byte{0x20, 0x04, 0x2C, 0x64, 0x2C, 0x65}; !bytes.Equal(p.path, want) {
		t.Fatalf("path = % x, want % x", p.path, want)
	}
	if p.staleAfter != 2*time.Second || p.localPort != 2222 {
		t.Fatalf("staleAfter/localPort = %v/%d", p.staleAfter, p.localPort)
	}

	// kind=udp：地址上的端口是数据面端口，控制面回到默认 44818。
	cfg = baseConfig("udp", "10.0.0.5:22220")
	p, err = buildPlan(cfg)
	if err != nil {
		t.Fatalf("buildPlan udp: %v", err)
	}
	if p.ioAddr != "10.0.0.5:22220" || p.controlAddr != "10.0.0.5:44818" {
		t.Fatalf("udp addr = %q / %q", p.ioAddr, p.controlAddr)
	}
}
```

> 若 `driver.KindOf` 不存在，用仓库现成的错误分类入口（`driver.E` 返回的 `*OpError` 上取 `Kind`）。先 `grep -n "func KindOf\|Kind ErrorKind" internal/driver/driver.go` 确认，按实际名字写。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/driver/enipio/ -v`
Expected: 编译失败 `no Go files` / `undefined: New`。

- [ ] **Step 3: 写 `internal/driver/enipio/driver.go`**

```go
// Package enipio 实现 EtherNet/IP Class 1 隐式 I/O（Cyclic）主站。
//
// 与 enip（显式报文、按标签寻址）是两个驱动，不是一个驱动的两种模式：
// 寻址模型（程序集字节偏移 vs 标签名）、数据面（UDP 裸 CPF vs TCP 封装）、
// 失败语义（周期性数据丢一帧只是缺一轮采样 vs 显式请求必须成功）全都
// 不同。合在一起只会让每个分支都要先判断「现在是哪种」，然后把两种语义
// 互相污染。
package enipio

import (
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
)

// 默认端口。
const (
	// DefaultControlPort 是显式报文的 TCP 端口（RegisterSession / Forward Open）。
	DefaultControlPort = 44818
	// DefaultIOPort 是 Class 1 隐式 I/O 的 UDP 端口。
	DefaultIOPort = 2222
	// DefaultRPI 是默认的请求报文间隔。
	DefaultRPI = 100 * time.Millisecond
)

// Driver 是 EtherNet/IP 隐式 I/O 主站驱动。
type Driver struct{}

// New 返回驱动实例。
func New() *Driver { return &Driver{} }

// Meta 声明 enip-io 的能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "enip-io",
		Name:         "EtherNet/IP Class 1 I/O（隐式/Cyclic）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp", "udp"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Description: "EtherNet/IP 隐式 I/O 主站：TCP 44818 建立 Forward Open，" +
			"UDP 2222 按 RPI 接收输入程序集、发送输出程序集。" +
			"注意：Write 只更新本地输出缓冲并立即返回成功，不表示设备已确认；" +
			"要确认只能靠设备把回显放进输入程序集，由下一轮读取看到。",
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
			{Name: "transport.address", Label: "地址", Type: "string", Required: true,
				Placeholder: "192.168.1.10:44818", Scope: "channel",
				Help: "kind=tcp 时为控制面 host:44818（UDP 目标端口取 labels.ioPort）；" +
					"kind=udp 时为数据面 host:2222（TCP 控制端口取 labels.controlPort）"},
			{Name: "concurrency", Label: "并发上限", Type: "int", Default: 1, Scope: "channel",
				Help: "隐式 I/O 共用一条连接；固定 1"},
			{Name: "labels.inputBytes", Label: "T→O 长度", Type: "int", Required: true, Scope: "device",
				Help: "输入程序集字节数（设备→主站）"},
			{Name: "labels.outputBytes", Label: "O→T 长度", Type: "int", Required: true, Scope: "device",
				Help: "输出程序集字节数（主站→设备）；0 不允许，零长连接承载不了 Forward Open"},
			{Name: "labels.rpi", Label: "RPI", Type: "duration", Default: "100ms", Scope: "device",
				Help: "请求报文间隔，10ms..10s"},
			{Name: "labels.configAssembly", Label: "配置程序集", Type: "int", Default: 0, Scope: "device"},
			{Name: "labels.inputAssembly", Label: "输入程序集实例", Type: "int", Default: 101, Scope: "device"},
			{Name: "labels.outputAssembly", Label: "输出程序集实例", Type: "int", Default: 100, Scope: "device"},
			{Name: "labels.ioPort", Label: "UDP 端口", Type: "int", Default: DefaultIOPort, Scope: "device",
				Help: "kind=tcp 时使用：目标数据面 UDP 端口"},
			{Name: "labels.controlPort", Label: "TCP 端口", Type: "int", Default: DefaultControlPort, Scope: "device",
				Help: "kind=udp 时使用：控制面 TCP 端口"},
			{Name: "labels.connectionPath", Label: "原始连接路径", Type: "string", Scope: "device",
				Help: "十六进制 EPATH（可含设备特定段，如电子钥匙）；给出时忽略 configAssembly/" +
					"inputAssembly/outputAssembly。必须是偶数长度、不超过 255 个 16 位字"},
			{Name: "labels.localPort", Label: "本地 UDP 端口", Type: "int", Default: 0, Scope: "device",
				Help: "0 = 内核分配；部分设备要求固定 2222 才回包"},
			{Name: "labels.staleAfter", Label: "数据陈旧阈值", Type: "duration", Default: "", Scope: "device",
				Help: "超过此时长没收到 T→O 帧，Read 返回 stale 质量；默认 max(3*rpi, 500ms)"},
			{Name: "labels.timeoutTicks", Label: "连接看门狗 ticks", Type: "int", Default: "", Scope: "device",
				Help: "1..255；与 timeoutMultiplier 相乘得连接超时毫秒数。默认按 RPI 推导"},
			{Name: "labels.timeoutMultiplier", Label: "看门狗乘数", Type: "int", Default: 3, Scope: "device",
				Help: "2..7"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "方向", Type: "enum", Required: true, Scope: "point",
				Help: "input（T→O，设备→主站）| output（O→T，主站→设备）"},
			{Name: "address.offset", Label: "字节偏移", Type: "int", Required: true, Scope: "point",
				Help: "在程序集数据区内的字节偏移"},
			{Name: "address.length", Label: "字节长度", Type: "int", Required: true, Scope: "point"},
			{Name: "address.bit", Label: "位偏移", Type: "int", Default: -1, Scope: "point",
				Help: "bool 点位填写 0..7"},
		},
	}
}

// Open 校验配置并建立会话。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	plan, err := buildPlan(cfg)
	if err != nil {
		return nil, err
	}
	c := &conn{cfg: cfg, plan: plan}
	if err := c.start(ctx); err != nil {
		c.closeAll()
		return nil, err
	}
	return c, nil
}

// plan 是配置解析结果。
type plan struct {
	controlAddr string // TCP host:port
	ioAddr      string // UDP host:port
	inputBytes  int
	outputBytes int
	rpi         time.Duration
	configAsm   int
	inputAsm    int
	outputAsm   int
	// path 是原始 EPATH（labels.connectionPath）；非空时优先于上面三个实例号。
	path []byte
	// localPort 是本地 UDP 绑定端口；0 表示内核分配。
	localPort int
	// staleAfter 之后没收到 T→O 帧，Read 返回 stale 质量。
	staleAfter time.Duration
	// timeoutTicks/timeoutMult 是连接看门狗参数（ms × 乘数）。
	timeoutTicks byte
	timeoutMult  byte
}

func buildPlan(cfg driver.OpenConfig) (plan, error) {
	t := cfg.Channel.Transport
	if t.Kind != "tcp" && t.Kind != "udp" {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			fmt.Sprintf("enip-io requires tcp or udp transport, got %q", t.Kind), false, nil)
	}
	addr := strings.TrimSpace(t.Address)
	if addr == "" {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			"transport.address required (host[:port])", false, nil)
	}
	host, port, hasPort := splitHostPort(addr)

	p := plan{
		rpi:       DefaultRPI,
		inputAsm:  101,
		outputAsm: 100,
	}
	labels := cfg.Device.Labels

	inBytes, err := labelInt(labels, "inputBytes", 0, 511)
	if err != nil {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			"labels.inputBytes: "+err.Error(), false, err)
	}
	outBytes, err := labelInt(labels, "outputBytes", 0, 511)
	if err != nil {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			"labels.outputBytes: "+err.Error(), false, err)
	}
	if inBytes <= 0 {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			"labels.inputBytes required (T->O size in bytes)", false, nil)
	}
	if outBytes <= 0 {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			"labels.outputBytes required (O->T size in bytes; 0 is not allowed because a zero-sized connection cannot carry a Forward Open)", false, nil)
	}
	p.inputBytes, p.outputBytes = inBytes, outBytes

	if raw := strings.TrimSpace(labels["rpi"]); raw != "" {
		d, derr := time.ParseDuration(raw)
		if derr != nil {
			return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
				fmt.Sprintf("labels.rpi %q: %v", raw, derr), false, derr)
		}
		if d < 10*time.Millisecond || d > 10*time.Second {
			return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
				fmt.Sprintf("labels.rpi %s out of range 10ms..10s", d), false, nil)
		}
		p.rpi = d
	}

	// staleAfter 的默认值必须随 rpi 走：固定 500ms 在 rpi=1s 的慢设备上
	// 会让每一轮 Read 都报 stale。
	p.staleAfter = 3 * p.rpi
	if p.staleAfter < 500*time.Millisecond {
		p.staleAfter = 500 * time.Millisecond
	}
	if raw := strings.TrimSpace(labels["staleAfter"]); raw != "" {
		d, derr := time.ParseDuration(raw)
		if derr != nil {
			return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
				fmt.Sprintf("labels.staleAfter %q: %v", raw, derr), false, derr)
		}
		if d <= 0 {
			return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
				"labels.staleAfter must be > 0", false, nil)
		}
		p.staleAfter = d
	}

	if p.localPort, err = labelInt(labels, "localPort", 0, 65535); err != nil {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID, "labels.localPort: "+err.Error(), false, err)
	}

	mult, err := labelIntDefault(labels, "timeoutMultiplier", 3)
	if err != nil || mult < 2 || mult > 7 {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			"labels.timeoutMultiplier must be 2..7", false, err)
	}
	p.timeoutMult = byte(mult)
	// ticks 一个 tick 是 1ms，8 位字段；默认取 RPI 的毫秒数，至少 1。
	ticks := int(p.rpi / time.Millisecond)
	if ticks < 1 {
		ticks = 1
	}
	if ticks > 255 {
		ticks = 255
	}
	if p.timeoutTicks, err = labelIntDefault(labels, "timeoutTicks", ticks); err != nil {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID, "labels.timeoutTicks: "+err.Error(), false, err)
	}
	if p.timeoutTicks < 1 {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			"labels.timeoutTicks must be 1..255", false, nil)
	}

	if p.configAsm, err = labelIntDefault(labels, "configAssembly", 0); err != nil {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID, "labels.configAssembly: "+err.Error(), false, err)
	}
	if p.inputAsm, err = labelIntDefault(labels, "inputAssembly", 101); err != nil {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID, "labels.inputAssembly: "+err.Error(), false, err)
	}
	if p.outputAsm, err = labelIntDefault(labels, "outputAssembly", 100); err != nil {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID, "labels.outputAssembly: "+err.Error(), false, err)
	}

	// 原始 EPATH 优先：给了它就不再拼 Class/实例段，让用户原样下发设备
	// 特定段（电子钥匙等）。这里只校验长度与 16 位对齐，不解释内容。
	if raw := strings.TrimSpace(labels["connectionPath"]); raw != "" {
		raw = strings.NewReplacer(" ", "", ":", "", "-", "", "\n", "", "\t", "").Replace(raw)
		b, herr := hex.DecodeString(raw)
		if herr != nil {
			return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
				"labels.connectionPath must be hex: "+herr.Error(), false, herr)
		}
		if len(b) == 0 || len(b)%2 != 0 {
			return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
				fmt.Sprintf("labels.connectionPath must be a non-empty even number of bytes, got %d", len(b)), false, nil)
		}
		if len(b)/2 > 255 {
			return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
				fmt.Sprintf("labels.connectionPath too long: %d bytes (%d words, max 255)", len(b), len(b)/2), false, nil)
		}
		p.path = b
	}

	ioPort, err := labelIntDefault(labels, "ioPort", DefaultIOPort)
	if err != nil || ioPort <= 0 || ioPort > 65535 {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID, "labels.ioPort must be 1..65535", false, err)
	}
	ctlPort, err := labelIntDefault(labels, "controlPort", DefaultControlPort)
	if err != nil || ctlPort <= 0 || ctlPort > 65535 {
		return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID, "labels.controlPort must be 1..65535", false, err)
	}

	switch t.Kind {
	case "tcp":
		ctl := ctlPort
		if hasPort {
			ctl, err = strconv.Atoi(port)
			if err != nil {
				return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
					fmt.Sprintf("transport.address port %q is not a number", port), false, err)
			}
		}
		p.controlAddr = fmt.Sprintf("%s:%d", host, ctl)
		p.ioAddr = fmt.Sprintf("%s:%d", host, ioPort)
	default: // udp
		io := ioPort
		if hasPort {
			io, err = strconv.Atoi(port)
			if err != nil {
				return plan{}, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
					fmt.Sprintf("transport.address port %q is not a number", port), false, err)
			}
		}
		p.ioAddr = fmt.Sprintf("%s:%d", host, io)
		p.controlAddr = fmt.Sprintf("%s:%d", host, ctlPort)
	}

	// 点位必须落在程序集范围内：越界点位在运行期只会表现为「这一位永远
	// 不变」，比 Open 期拒绝难查一百倍。
	for _, pt := range cfg.Device.Points {
		if !pt.Enabled {
			continue
		}
		a := pt.Address
		width := 1
		if pt.DataType != model.TypeBool {
			width = pt.DataType.Bytes()
			if a.Length > 0 {
				width = a.Length
			}
		}
		if width <= 0 {
			return plan{}, driver.E(driver.ErrAddress, "open", cfg.Device.ID,
				fmt.Sprintf("point %q: data type %q needs an explicit address.length", pt.ID, pt.DataType), false, nil)
		}
		if a.Offset < 0 {
			return plan{}, driver.E(driver.ErrAddress, "open", cfg.Device.ID,
				fmt.Sprintf("point %q: negative offset %d", pt.ID, a.Offset), false, nil)
		}
		var size int
		switch a.Area {
		case "input":
			size = p.inputBytes
		case "output":
			size = p.outputBytes
		default:
			return plan{}, driver.E(driver.ErrAddress, "open", cfg.Device.ID,
				fmt.Sprintf("point %q: address.area must be input|output, got %q", pt.ID, a.Area), false, nil)
		}
		if a.Offset+width > size {
			return plan{}, driver.E(driver.ErrAddress, "open", cfg.Device.ID,
				fmt.Sprintf("point %q: %s[%d..%d] exceeds %s assembly size %d", pt.ID, a.Area, a.Offset, a.Offset+width-1, a.Area, size), false, nil)
		}
		if pt.DataType == model.TypeBool && (a.Bit < 0 || a.Bit > 7) {
			return plan{}, driver.E(driver.ErrAddress, "open", cfg.Device.ID,
				fmt.Sprintf("point %q: bool point needs address.bit 0..7", pt.ID), false, nil)
		}
	}
	return p, nil
}

func splitHostPort(addr string) (host, port string, hasPort bool) {
	// 用标准库而不是自己切：自己切会把裸 IPv6（"::1"）当成 host ":" + port "1"，
	// 结果连到一个根本不存在的地址，而不是在配置期报错。
	if h, p, err := net.SplitHostPort(addr); err == nil {
		return h, p, true
	}
	return addr, "", false
}

func labelInt(labels map[string]string, key string, lo, hi int) (int, error) {
	raw := strings.TrimSpace(labels[key])
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%q is not an integer", raw)
	}
	if n < lo || n > hi {
		return 0, fmt.Errorf("%d out of range %d..%d", n, lo, hi)
	}
	return n, nil
}

func labelIntDefault(labels map[string]string, key string, def int) (int, error) {
	raw := strings.TrimSpace(labels[key])
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%q is not an integer", raw)
	}
	return n, nil
}
```

- [ ] **Step 4: 写最小 `conn` 让包能编译（会话在 Task 4 补）**

同包新文件 `internal/driver/enipio/io.go`，暂时只放结构体与占位方法：

```go
package enipio

import (
	"context"

	"uic/internal/driver"
)

// conn 是 enip-io 的一条连接：TCP 控制面 + UDP 数据面。
type conn struct {
	cfg  driver.OpenConfig
	plan plan
}

func (c *conn) start(ctx context.Context) error { return errNotImplemented }
func (c *conn) closeAll()                       {}

func (c *conn) Probe(context.Context) error { return errNotImplemented }
func (c *conn) Read(context.Context, []driver.ReadSpan) ([]driver.RawSample, error) {
	return nil, errNotImplemented
}
func (c *conn) Write(context.Context, []driver.WriteRequest) ([]driver.WriteResult, error) {
	return nil, errNotImplemented
}
func (c *conn) Close() error { return nil }
```

以及 `var errNotImplemented = errors.New("enip-io: not implemented")`（放 `driver.go` 末尾，import `errors`）。

- [ ] **Step 5: 跑测试**

Run: `go test ./internal/driver/enipio/ -run 'TestMeta|TestOpenRejects' -v`
Expected: `TestMetaDeclaresTCPAndUDP` PASS；`TestOpenRejectsBadConfig` PASS（校验都在 `buildPlan` 里，不需要真实网络）。

- [ ] **Step 6: 提交**

```bash
git add internal/driver/enipio/driver.go internal/driver/enipio/io.go internal/driver/enipio/meta_test.go
git commit -m "feat(enip-io): 驱动骨架、Meta 与配置校验"
```

---

### Task 4: TCP 控制面（RegisterSession + Forward Open/Close）

**Files:**
- Create: `internal/driver/enipio/session.go`
- Modify: `internal/driver/enipio/io.go`（`conn` 扩展）
- Test: `internal/driver/enipio/session_test.go`

- [ ] **Step 1: 写失败的仿真从站集成测试所需的从站接口（先声明）**

`session_test.go` 依赖 `sim.NewServerWithIO`，它在 Task 5 实现。为避免跨任务循环依赖，本步骤先写**纯 codec 断言**测试（不需要从站）：

```go
package enipio

import (
	"encoding/binary"
	"testing"

	enipcodec "uic/internal/codec/enip"
)

func TestForwardOpenRequestShape(t *testing.T) {
	path, err := enipcodec.BuildConnectionPath(0, 100, 101)
	if err != nil {
		t.Fatalf("path: %v", err)
	}
	req, err := enipcodec.BuildForwardOpen(enipcodec.ForwardOpen{
		TransportClass:   enipcodec.TransportClass1,
		OTConnectionID:   0x01000001,
		TOConnectionID:   0,
		SerialNumber:     linkSerialFor(0x01000001),
		VendorID:         originatorVendor,
		OriginatorSerial: originatorSerial,
		OTRPI:            100_000,
		TORPI:            100_000,
		OTConnectionSize: 4,
		TOConnectionSize: 8,
		Priority:         linkPriority,
		TimeoutTicks:     linkTimeoutTicks,
		TimeoutMultiplier: linkTimeoutMultiplier,
		ConnectionPath:   path,
	})
	if err != nil {
		t.Fatalf("BuildForwardOpen: %v", err)
	}
	ready, err := enipcodec.BuildReply(enipcodec.ServiceForwardOpen, 0, nil, make([]byte, 26))
	if err != nil {
		t.Fatalf("BuildReply: %v", err)
	}
	reply, err := enipcodec.ParseReply(ready)
	if err != nil {
		t.Fatalf("ParseReply: %v", err)
	}
	if reply.Service != enipcodec.ServiceForwardOpen || len(reply.Data) != 26 {
		t.Fatalf("reply service/data = %#x/%d", reply.Service, len(reply.Data))
	}
	// 只断言关键字节：连接路径必须在请求里。
	if !containsBytes(req, path) {
		t.Fatal("connection path missing from Forward Open")
	}
	if binary.LittleEndian.Uint16(req[0:]) == 0 {
		t.Fatal("service code missing")
	}
}

func containsBytes(hay, needle []byte) bool {
	for i := 0; i+len(needle) <= len(hay); i++ {
		match := true
		for j := range needle {
			if hay[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/driver/enipio/ -run TestForwardOpenRequestShape -v`
Expected: 编译失败 `undefined: linkSerialFor`。

- [ ] **Step 3: 写 `internal/driver/enipio/session.go`**

```go
package enipio

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	enipcodec "uic/internal/codec/enip"
	"uic/internal/driver"
	"uic/internal/transport"
)

// 与 enip 显式驱动保持同一组连接参数（同一份刀片机/PLC 常见默认值）。
const (
	linkPriority          = 0x0A
	linkTimeoutTicks      = 0x0E
	linkTimeoutMultiplier = 0x07
	originatorVendor      = 0x1337
	originatorSerial      = 0x01020304
	// maxDiscard 是「同链路上读到的、不属于本连接的报文」上限。
	maxDiscard = 64
)

var connIDSeq atomic.Uint32

func init() { connIDSeq.Store(0x01000000) }

// nextConnID 返回一个本端建议的 O→T 连接 ID。目标可以改写，但请求里必须
// 给出非零值：0 在部分实现里表示「请对端分配」，应答回的 TO ID 会落到
// 同一个槽位，最终两个方向共用一个 ID，读到的数据互相串台。
func nextConnID() uint32 { return connIDSeq.Add(1) }

// linkSerialFor 由连接 ID 派生 16 位序列号，保证 Forward Close 能对上。
func linkSerialFor(id uint32) uint16 { return uint16(id>>16) ^ uint16(id) }

// session 是 TCP 控制面：注册会话、建立/关闭 Class 1 连接。
type session struct {
	mu       sync.Mutex
	stream   transport.Stream
	session  uint32
	serial   uint16
	connID   uint32 // 应答里的 T→O 连接 ID（用于过滤输入帧）
	otConnID uint32 // 应答里的 O→T 连接 ID（发输出帧时用）
	open     bool
	seq      uint64
}

func (s *session) nextContext() [8]byte {
	n := atomic.AddUint64(&s.seq, 1)
	var b [8]byte
	for i := 0; i < 8; i++ {
		b[i] = byte(n >> (8 * i))
	}
	return b
}

// dialAndRegister 建立 TCP 会话并注册。
func (c *conn) dialAndRegister(ctx context.Context) error {
	stream, err := transport.DialTCP(ctx, c.plan.controlAddr, c.cfg.Channel.EffectiveTimeout())
	if err != nil {
		return driver.E(driver.ErrDisconnected, "dial", c.cfg.Device.ID,
			fmt.Sprintf("connect control %s failed", c.plan.controlAddr), true, err)
	}
	s := &session{stream: stream}
	ctxBytes := s.nextContext()
	pkt, err := enipcodec.BuildPacket(enipcodec.CmdRegisterSession, 0, 0, ctxBytes,
		enipcodec.BuildRegisterSession(1))
	if err != nil {
		_ = stream.Close()
		return driver.E(driver.ErrInternal, "encode", c.cfg.Device.ID, err.Error(), false, err)
	}
	deadline := time.Now().Add(c.cfg.Channel.EffectiveTimeout())
	if dl, ok := ctx.Deadline(); ok {
		deadline = dl
	}
	s.setDeadline(deadline)
	if err := stream.Write(pkt); err != nil {
		_ = stream.Close()
		return driver.E(driver.ErrDisconnected, "register", c.cfg.Device.ID, "write failed", true, err)
	}
	h, body, err := readPacket(stream, enipcodec.CmdRegisterSession, ctxBytes, c.cfg.Device.ID)
	if err != nil {
		_ = stream.Close()
		return err
	}
	if h.Session == 0 {
		_ = stream.Close()
		return driver.E(driver.ErrProtocol, "register", c.cfg.Device.ID,
			"device returned session handle 0", false, nil)
	}
	if _, _, err := enipcodec.ParseRegisterSession(body); err != nil {
		_ = stream.Close()
		return driver.E(driver.ErrProtocol, "register", c.cfg.Device.ID, err.Error(), false, err)
	}
	s.session = h.Session
	c.sess = s
	return nil
}

// readPacket 读一条封装报文并校验命令/上下文/状态。
func readPacket(stream transport.Stream, wantCmd uint16, wantCtx [8]byte, devID string) (enipcodec.Header, []byte, error) {
	head, err := stream.ReadFull(enipcodec.HeaderLen)
	if err != nil {
		return enipcodec.Header{}, nil, driver.E(driver.ErrDisconnected, "read", devID, "read header failed", true, err)
	}
	h, err := enipcodec.ParseHeader(head)
	if err != nil {
		return enipcodec.Header{}, nil, driver.E(driver.ErrProtocol, "read", devID, err.Error(), false, err)
	}
	var body []byte
	if h.Length > 0 {
		body, err = stream.ReadFull(int(h.Length))
		if err != nil {
			return enipcodec.Header{}, nil, driver.E(driver.ErrDisconnected, "read", devID, "read body failed", true, err)
		}
	}
	if h.Command != wantCmd {
		return enipcodec.Header{}, nil, driver.E(driver.ErrProtocol, "read", devID,
			fmt.Sprintf("command 0x%04X, want 0x%04X", h.Command, wantCmd), false, nil)
	}
	if h.Context != wantCtx {
		return enipcodec.Header{}, nil, driver.E(driver.ErrProtocol, "read", devID,
			"encapsulation context mismatch", false, nil)
	}
	if h.Status != 0 {
		return enipcodec.Header{}, nil, driver.E(driver.ErrProtocol, "read", devID,
			fmt.Sprintf("encapsulation status 0x%08X (%s)", h.Status, enipcodec.EncapsulationStatusText(h.Status)), false, nil)
	}
	return h, body, nil
}

// sendRR 发一条未连接 SendRRData（两个条目的标准形态）并返回 CIP 应答。
func (c *conn) sendRR(ctx context.Context, op string, cip []byte) (enipcodec.Reply, error) {
	payload, err := enipcodec.BuildSendRRData(cip)
	if err != nil {
		return enipcodec.Reply{}, driver.E(driver.ErrInternal, "encode", c.cfg.Device.ID, err.Error(), false, err)
	}
	return c.exchange(ctx, op, payload)
}

// exchangeDeadline 给出本轮请求-应答的截止时间：ctx 有 deadline 用 ctx 的，
// 否则用通道级 EffectiveTimeout 兜底。绝不返回零值时间——零值等于 Unix
// epoch，会让 net 包立刻报 i/o timeout。
func exchangeDeadline(ctx context.Context, fallback time.Duration) time.Time {
	if dl, ok := ctx.Deadline(); ok {
		return dl
	}
	return time.Now().Add(fallback)
}

// setDeadline 设置这条 TCP 会话的 I/O 截止时间。
//
// transport.Stream 只声明 Write/ReadFull/Close；设置截止时间是可选扩展
// （transport.DeadlineSetter）。直接调 stream.SetDeadline 编译不过，且
// 假设「所有 Stream 都能设截止时间」在未来的进程外驱动上会炸。
func (s *session) setDeadline(t time.Time) {
	if setter, ok := s.stream.(transport.DeadlineSetter); ok {
		_ = setter.SetDeadline(t)
	}
}

// forwardOpen 建立 Class 1 连接。localAddr/localPort 是本机 UDP 端点。
//
// Forward Open 的 CPF 必须是四个条目：
//
//	0x8000 本端 O→T 的 UDP 端点（16 字节）
//	0x8001 本端 T→O 的 UDP 端点（16 字节）
//	0x0000 Null Address（未连接报文的规定前缀）
//	0x00B2 Unconnected Data（Forward Open 的 CIP 请求）
//
// 少了 0x8000/0x8001，目标只能按「同一条 TCP 会话的来源地址」猜 UDP 端点：
// 同网段常常碰巧猜对，跨网段/多网卡时猜错，表现是 Forward Open 成功但
// 一个输入帧都收不到——这种「成功但没数据」比直接失败难查得多。
// connectionPath 返回 Forward Open / Close 共用的连接路径：用户给的原始
// EPATH 优先，否则按程序集实例号生成。
//
// 两次必须一致：设备按路径匹配已建立的连接，Forward Close 带错路径会被
// 当成「没这条连接」而拒绝，连接只能在设备看门狗超时后才消失。
func (c *conn) connectionPath() ([]byte, error) {
	if len(c.plan.path) > 0 {
		return c.plan.path, nil
	}
	return enipcodec.BuildConnectionPath(c.plan.configAsm, c.plan.outputAsm, c.plan.inputAsm)
}

func (c *conn) forwardOpen(ctx context.Context, localAddr string, localPort uint16) error {
	path, err := c.connectionPath()
	if err != nil {
		return driver.E(driver.ErrInternal, "forward-open", c.cfg.Device.ID, err.Error(), false, err)
	}
	otID := nextConnID()
	cip, err := enipcodec.BuildForwardOpen(enipcodec.ForwardOpen{
		TransportClass:    enipcodec.TransportClass1,
		OTConnectionID:    otID,
		TOConnectionID:    0,
		SerialNumber:      linkSerialFor(otID),
		VendorID:          originatorVendor,
		OriginatorSerial:  originatorSerial,
		OTRPI:             uint32(c.plan.rpi / time.Microsecond),
		TORPI:             uint32(c.plan.rpi / time.Microsecond),
		OTConnectionSize:  uint16(c.plan.outputBytes),
		TOConnectionSize:  uint16(c.plan.inputBytes),
		Priority:          linkPriority,
		TimeoutTicks:      c.plan.timeoutTicks,
		TimeoutMultiplier: c.plan.timeoutMult,
		ConnectionPath:    path,
	})
	if err != nil {
		return driver.E(driver.ErrInternal, "forward-open", c.cfg.Device.ID, err.Error(), false, err)
	}
	sock, err := enipcodec.ForwardOpenCPFItems(localAddr, localPort)
	if err != nil {
		return driver.E(driver.ErrInternal, "forward-open", c.cfg.Device.ID, err.Error(), false, err)
	}
	items := append(sock,
		enipcodec.Item{Type: enipcodec.ItemNullAddress},
		enipcodec.Item{Type: enipcodec.ItemUnconnectedData, Data: cip},
	)
	payload, err := enipcodec.BuildCPF(items)
	if err != nil {
		return driver.E(driver.ErrInternal, "forward-open", c.cfg.Device.ID, err.Error(), false, err)
	}

	reply, err := c.exchange(ctx, "forward-open", payload)
	if err != nil {
		return err
	}
	res, err := enipcodec.ParseForwardOpenReply(reply)
	if err != nil {
		return driver.E(driver.ErrProtocol, "forward-open", c.cfg.Device.ID, err.Error(), false, err)
	}
	c.sess.mu.Lock()
	c.sess.otConnID = res.OTConnectionID
	c.sess.connID = res.TOConnectionID
	c.sess.serial = res.SerialNumber
	c.sess.open = true
	c.sess.mu.Unlock()
	return nil
}

// exchange 用一条现成的 CPF 负载做一次 SendRRData 往返。调用方持 s.mu? 否：
// 这里自己持锁，保证同一条 TCP 会话上一问一答不交错。
func (c *conn) exchange(ctx context.Context, op string, payload []byte) (enipcodec.Reply, error) {
	s := c.sess
	s.mu.Lock()
	defer s.mu.Unlock()
	ctxBytes := s.nextContext()
	pkt, err := enipcodec.BuildPacket(enipcodec.CmdSendRRData, s.session, 0, ctxBytes, payload)
	if err != nil {
		return enipcodec.Reply{}, driver.E(driver.ErrInternal, "encode", c.cfg.Device.ID, err.Error(), false, err)
	}
	s.setDeadline(exchangeDeadline(ctx, c.cfg.Channel.EffectiveTimeout()))
	if err := s.stream.Write(pkt); err != nil {
		return enipcodec.Reply{}, driver.E(driver.ErrDisconnected, op, c.cfg.Device.ID, "write failed", true, err)
	}
	_, body, err := readPacket(s.stream, enipcodec.CmdSendRRData, ctxBytes, c.cfg.Device.ID)
	if err != nil {
		return enipcodec.Reply{}, err
	}
	raw, err := enipcodec.ParseSendRRData(body)
	if err != nil {
		return enipcodec.Reply{}, driver.E(driver.ErrProtocol, op, c.cfg.Device.ID, err.Error(), false, err)
	}
	reply, err := enipcodec.ParseReply(raw)
	if err != nil {
		return enipcodec.Reply{}, driver.E(driver.ErrProtocol, op, c.cfg.Device.ID, err.Error(), false, err)
	}
	if reply.Status != 0 {
		return enipcodec.Reply{}, driver.E(driver.ErrProtocol, op, c.cfg.Device.ID,
			fmt.Sprintf("CIP status 0x%02X (extra % x)", reply.Status, reply.Extra), false, nil)
	}
	return reply, nil
}

// forwardClose 关闭 Class 1 连接并注销会话。
//
// Forward Close 失败要返回错误（Close 会把它上抛），但本地资源该关的
// 照关——留着套接字不放只会泄漏。设备侧的连接最终会靠它自己的看门狗
// 超时消失。
func (c *conn) forwardClose(ctx context.Context) error {
	s := c.sess
	if s == nil {
		return nil
	}
	s.mu.Lock()
	open := s.open
	s.mu.Unlock()
	var closeErr error
	if open {
		path, err := c.connectionPath()
		if err != nil {
			closeErr = driver.E(driver.ErrInternal, "forward-close", c.cfg.Device.ID, err.Error(), false, err)
		} else {
			s.mu.Lock()
			req, berr := enipcodec.BuildForwardClose(linkPriority, c.plan.timeoutTicks, c.plan.timeoutMult,
				s.serial, originatorVendor, originatorSerial, path)
			s.mu.Unlock()
			if berr != nil {
				closeErr = driver.E(driver.ErrInternal, "forward-close", c.cfg.Device.ID, berr.Error(), false, berr)
			} else if _, err := c.sendRR(ctx, "forward-close", req); err != nil {
				closeErr = err
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session != 0 {
		ctxBytes := s.nextContext()
		pkt, err := enipcodec.BuildPacket(enipcodec.CmdUnregister, s.session, 0, ctxBytes, nil)
		if err == nil {
			if setter, ok := s.stream.(transport.DeadlineSetter); ok {
				_ = setter.SetDeadline(time.Now().Add(time.Second))
			}
			_, _ = s.stream.Write(pkt)
		}
		s.session = 0
	}
	return closeErr
}

// localUDPAddr 返回本端在 UDP 套接字上实际使用的地址与端口，
// 供 Forward Open 的 Socket Address 条目使用。
//
// transport.Datagram 接口本身不声明本端地址；`udpConn` 额外提供的是
// `LocalAddr() string`（不是 net.Addr）。断言成 net.Addr 会永远失败，
// 于是每次 Open 都去拨一次目标端口 9 探路——设备/网段不可达时这条兜底
// 会直接把 Open 拖失败，而套接字其实早就绑好了。
func localUDPAddr(d transport.Datagram, target net.IP) (string, uint16, error) {
	if a, ok := d.(interface{ LocalAddr() string }); ok {
		host, port, hasPort := splitHostPort(a.LocalAddr())
		if hasPort {
			if p, err := strconv.Atoi(port); err == nil && p > 0 && host != "" &&
				host != "0.0.0.0" && host != "::" {
				return host, uint16(p), nil
			}
		}
	}
	// 走到这里说明实现没暴露本端地址，或地址是未指定的通配地址：用
	// 「到目标的路由出口地址」——这正是目标能回包的那个地址。
	dialer := net.Dialer{}
	n, err := dialer.Dial("udp", net.JoinHostPort(target.String(), "9"))
	if err != nil {
		return "", 0, err
	}
	defer n.Close()
	la := n.LocalAddr().(*net.UDPAddr)
	return la.IP.String(), uint16(la.Port), nil
}
```

> `session.go` 的 import 是 `context`、`fmt`、`net`、`strconv`、`sync`、`sync/atomic`、`time` 与三个 `uic/internal` 包；`strings` 不属于它（`splitHostPort` 在 `driver.go`）。

- [ ] **Step 3b: `transport.DialUDPFrom`（绑定本地端口）**

`labels.localPort` 需要把本端绑到固定端口，`DialUDP` 做不到。在
`internal/transport/udp.go` 里加一个薄封装（不改 `DialUDP` 的行为，零风险）：

```go
// DialUDPFrom 与 DialUDP 相同，但把本端绑到 localPort（0 表示由内核分配）。
//
// 只有 EtherNet/IP 隐式 I/O 用得上：部分设备的 T→O 生产端固定往 2222 回包，
// 内核分配的临时端口收不到任何帧，表现是「Forward Open 成功但一帧没有」。
func DialUDPFrom(ctx context.Context, addr string, localPort int, timeout time.Duration) (Datagram, error) {
	if localPort <= 0 {
		return DialUDP(ctx, addr, timeout)
	}
	if localPort > 65535 {
		return nil, fmt.Errorf("udp: local port %d out of range", localPort)
	}
	raddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("udp: resolve %q: %w", addr, err)
	}
	d := net.Dialer{Timeout: timeout, LocalAddr: &net.UDPAddr{Port: localPort}}
	conn, err := d.DialContext(ctx, "udp", raddr.String())
	if err != nil {
		return nil, fmt.Errorf("udp: dial %q from port %d: %w", addr, localPort, err)
	}
	uc, ok := conn.(*net.UDPConn)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("udp: dial %q returned %T", addr, conn)
	}
	return &udpConn{conn: uc}, nil
}
```

再补一个单测 `internal/transport/udp_from_test.go`：

```go
func TestDialUDPFromBindsLocalPort(t *testing.T) {
	srv, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srvPort := srv.LocalAddr().(*net.UDPAddr).Port

	// 先借一个空闲端口：绑 0 拿到端口号后立刻释放，再显式绑它。
	probe, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	want := probe.LocalAddr().(*net.UDPAddr).Port
	_ = probe.Close()

	d, err := DialUDPFrom(context.Background(), net.JoinHostPort("127.0.0.1", strconv.Itoa(srvPort)), want, time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer d.Close()
	la, ok := d.(interface{ LocalAddr() string })
	if !ok {
		t.Fatal("datagram does not expose LocalAddr() string")
	}
	if _, port, hasPort := splitHostPortTest(la.LocalAddr()); !hasPort || port != strconv.Itoa(want) {
		t.Fatalf("local addr = %q, want port %d", la.LocalAddr(), want)
	}
}

func splitHostPortTest(s string) (string, string, bool) {
	h, p, err := net.SplitHostPort(s)
	if err != nil {
		return s, "", false
	}
	return h, p, true
}
```

- [ ] **Step 4: `conn` 扩展与 `start`**

`io.go` 的 `conn` 改为：

```go
type conn struct {
	cfg  driver.OpenConfig
	plan plan
	sess *session
	io   transport.Datagram

	mu      sync.Mutex
	inputs  []byte // 最近一帧 T→O 数据
	outputs []byte // O→T 待发送数据

	// inputAt 是最后一帧有效输入的时间，Read 用它判陈旧。
	inputAt time.Time
	// lastSeq 是最后一帧 0x8002 序列号。
	lastSeq uint32
	haveSeq bool
	// lastOutSeq 是 O→T 方向的 0x8002 序列号，每发一帧加一。
	lastOutSeq uint32
	// discards 是连续被丢弃的非法帧数；超上限后 discardErr 被置为
	// ErrProtocol，由下一次 Read 上抛。
	discards  int
	discardErr error
	// writeErr 是数据面写入失败（ErrDisconnected 等），由下一次 Read 上抛。
	writeErr error

	stop      chan struct{} // Close 关闭它，两个循环据此退出
	done      chan struct{} // readLoop 退出时关闭（阻塞读因此结束）
	closeOnce sync.Once
	closed    bool
}
```

`start` 实现：

```go
func (c *conn) start(ctx context.Context) error {
	if err := c.dialAndRegister(ctx); err != nil {
		return err
	}
	dgram, err := transport.DialUDPFrom(ctx, c.plan.ioAddr, c.plan.localPort, c.cfg.Channel.EffectiveTimeout())
	if err != nil {
		return driver.E(driver.ErrDisconnected, "dial", c.cfg.Device.ID,
			fmt.Sprintf("connect io %s (local port %d) failed", c.plan.ioAddr, c.plan.localPort), true, err)
	}
	c.io = dgram
	c.inputs = make([]byte, c.plan.inputBytes)
	c.outputs = make([]byte, c.plan.outputBytes)

	// 目标 IP 用 splitHostPort 取，别用 LastIndex(":")：IPv6 地址
	// （[::1]:2222）用 LastIndex 切出来的是 "]" 之类的垃圾，net.ParseIP
	// 返回 nil，随后 localUDPAddr 的兜底分支会以 nil target panic。
	host, _, _ := splitHostPort(c.plan.ioAddr)
	target := net.ParseIP(host)
	if target == nil {
		_ = dgram.Close()
		return driver.E(driver.ErrUnsupported, "open", c.cfg.Device.ID,
			fmt.Sprintf("transport.address %q: cannot parse host %q", c.plan.ioAddr, host), false, nil)
	}
	localAddr, localPort, err := localUDPAddr(dgram, target)
	if err != nil {
		_ = dgram.Close()
		return driver.E(driver.ErrInternal, "open", c.cfg.Device.ID, "resolve local udp address: "+err.Error(), false, err)
	}
	if err := c.forwardOpen(ctx, localAddr, localPort); err != nil {
		_ = dgram.Close()
		return err
	}
	c.stop = make(chan struct{})
	c.done = make(chan struct{})
	go c.cycleLoop()
	go c.readLoop()
	// 立刻发一帧（输出缓冲此时全零），建立数据面的对端地址。
	//
	// 为什么不能等第一次 Write：Class 1 的 T→O 生产端不一定从 Forward Open
	// 的 Socket Address 条目学到主站地址。OpENer 用的是「TCP 对端 IP + 固定
	// 端口 2222」，也有实现只在收到第一帧 O→T 时才记录 remote_address
	// （OpENer 的 HandleReceivedIoConnectionData 就是这样）。不发这一帧，
	// 表现是 Forward Open 成功、Read 一直超时——最难查的一类「连上了但没数据」。
	//
	// 这一帧的内容是当前输出缓冲（初值全零），与随后 RPI 周期的首帧等价，
	// 不会额外改变设备状态。
	if err := c.sendOutputFrame(0); err != nil {
		c.closeAll()
		_ = dgram.Close()
		return driver.E(driver.ErrDisconnected, "open", c.cfg.Device.ID,
			"send initial output frame: "+err.Error(), true, err)
	}
	return nil
}

// sendOutputFrame 发一帧 O→T。调用方负责节奏与序号；这里只做编码与发送。
func (c *conn) sendOutputFrame(seq uint32) error {
	c.mu.Lock()
	data := append([]byte(nil), c.outputs...)
	c.mu.Unlock()

	c.sess.mu.Lock()
	connID := c.sess.otConnID
	c.sess.mu.Unlock()

	frame, err := enipcodec.BuildImplicitFrame(connID, seq, data)
	if err != nil {
		return err
	}
	_ = c.io.SetDeadline(time.Now().Add(c.cfg.Channel.EffectiveTimeout()))
	return c.io.Write(frame)
}
```

> `transport.DialUDPFrom` 是本计划在 `internal/transport/udp.go` 里新增的小函数：与 `DialUDP` 相同，只是把 `net.Dialer.LocalAddr` 设成 `&net.UDPAddr{Port: localPort}`（`localPort=0` 时与 `DialUDP` 完全等价）。`labels.localPort` 存在的理由：部分设备的 T→O 生产端只往 2222 回包，内核分配的临时端口收不到任何帧。
>
> 反过来，`udpConn` 的 `LocalAddr()` 返回 **string**，不是 `net.Addr`，所以 `localUDPAddr` 断言的是 `interface{ LocalAddr() string }`；断言错的接口会让它每次都走「拨到目标端口 9」的兜底路径，设备不可达时 Open 直接失败。

- [ ] **Step 5: `Probe`**

隐式 I/O 没有「请求-应答」可发：能证明设备在线的最小证据是收到一帧输入。
因此 `Probe` 必须等到一帧为止（上限由 ctx 决定），而不是看一眼就报错——
Open 刚返回时第一帧通常还没到。

```go
func (c *conn) Probe(ctx context.Context) error {
	c.mu.Lock()
	open := c.sess != nil && c.sess.open
	c.mu.Unlock()
	if !open {
		return driver.E(driver.ErrDisconnected, "probe", c.cfg.Device.ID, "no forward open", true, nil)
	}
	interval := c.plan.rpi / 2
	if interval < 5*time.Millisecond {
		interval = 5 * time.Millisecond
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		c.mu.Lock()
		have := c.haveSeq
		c.mu.Unlock()
		if have {
			return nil
		}
		select {
		case <-ctx.Done():
			return driver.E(driver.ErrTimeout, "probe", c.cfg.Device.ID,
				"no input frame received from device", true, ctx.Err())
		case <-c.stop:
			return driver.E(driver.ErrDisconnected, "probe", c.cfg.Device.ID, "connection closed", false, nil)
		case <-timer.C:
			timer.Reset(interval)
		}
	}
}
```

- [ ] **Step 6: 跑测试**

Run: `go test ./internal/driver/enipio/ -v`
Expected: 全绿（`cycleLoop`/`Read`/`Write` 在 Task 6 才实现，需临时在 `io.go` 里保留返回 `errNotImplemented` 的桩，确保能编译）。

- [ ] **Step 7: 提交**

```bash
git add internal/driver/enipio/session.go internal/driver/enipio/io.go internal/driver/enipio/session_test.go
git commit -m "feat(enip-io): TCP 控制面（RegisterSession + Forward Open/Close）"
```

---

### Task 5: 仿真从站支持隐式 I/O（UDP 2222）

**Files:**
- Create: `internal/sim/enip/io.go`
- Create: `internal/sim/enip/io_test.go`
- Modify: `internal/sim/enip/server.go`（`Server` 字段、`forwardOpen`、`Close`）

- [ ] **Step 1: 写失败的测试**

`internal/sim/enip/io_test.go`：

```go
package enip

import (
	"net"
	"testing"
	"time"

	enipcodec "uic/internal/codec/enip"
)

func TestServerWithIOStartsAndCloses(t *testing.T) {
	s, err := NewServerWithIO("127.0.0.1:0", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewServerWithIO: %v", err)
	}
	if s.Addr() == "" || s.IOAddr() == "" {
		t.Fatalf("addr=%q io=%q", s.Addr(), s.IOAddr())
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestIOProducesCyclicInputFrames(t *testing.T) {
	s, err := NewServerWithIO("127.0.0.1:0", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewServerWithIO: %v", err)
	}
	defer s.Close()

	// 直接注册一条隐式连接（跳过 Forward Open 的控制面，只验数据面形状）。
	connID := s.AddIOLink(8, 4)

	raddr, err := net.ResolveUDPAddr("udp", s.IOAddr())
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	c, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()

	// 先发一帧 O→T 让从站学到对端地址（真实设备靠 Forward Open 学）。
	req, err := enipcodec.BuildImplicitFrame(connID, 1, make([]byte, 4))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if _, err := c.Write(req); err != nil {
		t.Fatalf("write: %v", err)
	}
	s.SetInput(0, []byte{0x11, 0x22, 0x33, 0x44})

	deadline := time.Now().Add(2 * time.Second)
	_ = c.SetReadDeadline(deadline)
	buf := make([]byte, 2048)
	for time.Now().Before(deadline) {
		n, err := c.Read(buf)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		gotID, _, data, perr := enipcodec.ParseImplicitFrame(buf[:n])
		if perr != nil {
			t.Fatalf("parse: %v", perr)
		}
		if gotID != connID {
			continue
		}
		if len(data) != 8 || data[0] != 0x11 || data[3] != 0x44 {
			t.Fatalf("input data = % x", data)
		}
		return
	}
	t.Fatal("no cyclic input frame")
}

func TestIOWriteReachesOutputAssembly(t *testing.T) {
	s, err := NewServerWithIO("127.0.0.1:0", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewServerWithIO: %v", err)
	}
	defer s.Close()
	connID := s.AddIOLink(8, 4)

	raddr, _ := net.ResolveUDPAddr("udp", s.IOAddr())
	c, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()

	req, _ := enipcodec.BuildImplicitFrame(connID, 9, []byte{0xAA, 0xBB, 0xCC, 0xDD})
	if _, err := c.Write(req); err != nil {
		t.Fatalf("write: %v", err)
	}
	// 从站处理是异步的：等一小会儿。
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if got := s.Output(); len(got) == 4 && got[0] == 0xAA && got[3] == 0xDD {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("output assembly = % x", s.Output())
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/sim/enip/ -run 'TestServerWithIO|TestIO' -v`
Expected: 编译失败 `undefined: NewServerWithIO`。

- [ ] **Step 3: `Server` 加字段并扩展 `Close`**

`server.go` 的 `Server` 结构体加：

```go
	// pc 是隐式 I/O 的 UDP 端点；为 nil 表示只跑显式报文（旧测试的形态）。
	pc net.PacketConn
	// io 保护隐式 I/O 状态：打开的连接表、输入/输出程序集、对端地址。
	io ioState
```

把 `Close` 改为：

```go
func (s *Server) Close() error {
	select {
	case <-s.closed:
	default:
		close(s.closed)
	}
	if s.pc != nil {
		_ = s.pc.Close()
	}
	return s.ln.Close()
}
```

- [ ] **Step 4: 写 `internal/sim/enip/io.go`**

```go
package enip

import (
	"encoding/binary"
	"net"
	"sync"
	"time"

	enipcodec "uic/internal/codec/enip"
)

// ioLink 是一条打开的 Class 1 连接。
type ioLink struct {
	connID   uint32 // T→O（从站 → 主站）
	otConnID uint32 // O→T（主站 → 从站）
	serial   uint16 // Forward Open 的连接序列号，Forward Close 用它定位
	inputLen int
	outputLen int
	peer     net.Addr
	seqOut   uint32
	// lastProduce 用于限速：按 RPI 生产，而不是忙循环。
	lastProduce time.Time
}

type ioState struct {
	mu       sync.Mutex
	links    map[uint32]*ioLink // T→O 连接 ID
	byOT     map[uint32]*ioLink // O→T 连接 ID
	inputs   []byte
	outputs  []byte
	rpi      time.Duration
	nextID   uint32
	produced uint64
}

// IOAddr 返回隐式 I/O 的 UDP 监听地址。
func (s *Server) IOAddr() string {
	if s.pc == nil {
		return ""
	}
	return s.pc.LocalAddr().String()
}

// IOPort 只返回端口字符串。监听地址用 :0 由内核分配时，自检命令需要这个
// 端口才能指向同一个端点。
func (s *Server) IOPort() string {
	_, p, err := net.SplitHostPort(s.IOAddr())
	if err != nil {
		return ""
	}
	return p
}

// NewServerWithIO 同时启动显式 TCP 从站与隐式 UDP 从站。
func NewServerWithIO(tcpAddr, udpAddr string) (*Server, error) {
	s, err := NewServer(tcpAddr)
	if err != nil {
		return nil, err
	}
	if udpAddr == "" {
		udpAddr = "127.0.0.1:0"
	}
	pc, err := net.ListenPacket("udp", udpAddr)
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	s.pc = pc
	s.io = ioState{
		links:  map[uint32]*ioLink{},
		byOT:   map[uint32]*ioLink{},
		rpi:    50 * time.Millisecond,
		nextID: 0x40000000,
	}
	go s.ioLoop()
	go s.produceLoop()
	return s, nil
}

// ensure 在 s.io.mu 已持有时把程序集缓冲拉到至少 n 字节。
func (s *Server) ensureIOBuffers(inputLen, outputLen int) {
	if len(s.io.inputs) < inputLen {
		s.io.inputs = append(s.io.inputs, make([]byte, inputLen-len(s.io.inputs))...)
	}
	if len(s.io.outputs) < outputLen {
		s.io.outputs = append(s.io.outputs, make([]byte, outputLen-len(s.io.outputs))...)
	}
}

// AddIOLink 直接登记一条连接（测试用，跳过 Forward Open 的控制面）。
func (s *Server) AddIOLink(inputLen, outputLen int) uint32 {
	s.io.mu.Lock()
	defer s.io.mu.Unlock()
	if s.io.links == nil {
		s.io.links = map[uint32]*ioLink{}
		s.io.byOT = map[uint32]*ioLink{}
		s.io.nextID = 0x40000000
	}
	id := s.io.nextID
	s.io.nextID += 2
	l := &ioLink{connID: id, otConnID: id + 1, inputLen: inputLen, outputLen: outputLen}
	s.io.links[id] = l
	s.io.byOT[l.otConnID] = l
	s.ensureIOBuffers(inputLen, outputLen)
	return id
}

// SetInput 写入输入程序集（设备 → 主站）。超出当前缓冲长度时自动扩展：
// 从站只靠 Forward Open 知道程序集大小，测试里也可能先写数据再建连接。
func (s *Server) SetInput(offset int, v []byte) {
	s.io.mu.Lock()
	defer s.io.mu.Unlock()
	if offset < 0 {
		return
	}
	if need := offset + len(v); need > len(s.io.inputs) {
		s.io.inputs = append(s.io.inputs, make([]byte, need-len(s.io.inputs))...)
	}
	copy(s.io.inputs[offset:], v)
}

// Output 返回输出程序集副本（主站 → 设备）。
func (s *Server) Output() []byte {
	s.io.mu.Lock()
	defer s.io.mu.Unlock()
	return append([]byte(nil), s.io.outputs...)
}

// SetRPI 设置数据面生产周期。
func (s *Server) SetRPI(d time.Duration) {
	s.io.mu.Lock()
	defer s.io.mu.Unlock()
	s.io.rpi = d
}

func (s *Server) ioLoop() {
	buf := make([]byte, 65535)
	for {
		n, addr, err := s.pc.ReadFrom(buf)
		if err != nil {
			return
		}
		connID, _, data, perr := enipcodec.ParseImplicitFrame(buf[:n])
		if perr != nil {
			continue
		}
		s.io.mu.Lock()
		l := s.io.byOT[connID]
		if l == nil {
			// 也可能是主站用 T→O ID 试探；两种情况都按 O→T 处理。
			l = s.io.links[connID]
		}
		if l != nil {
			l.peer = addr
			n := len(data)
			if l.outputLen > 0 && n > l.outputLen {
				n = l.outputLen
			}
			if len(s.io.outputs) < n {
				s.io.outputs = append(s.io.outputs, make([]byte, n-len(s.io.outputs))...)
			}
			copy(s.io.outputs[:n], data[:n])
		}
		s.io.mu.Unlock()
	}
}

func (s *Server) produceLoop() {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-s.closed:
			return
		case <-tick.C:
			s.produceOnce()
		}
	}
}

func (s *Server) produceOnce() {
	s.io.mu.Lock()
	defer s.io.mu.Unlock()
	now := time.Now()
	for _, l := range s.io.links {
		if l.peer == nil || l.inputLen <= 0 {
			continue
		}
		if now.Sub(l.lastProduce) < s.io.rpi {
			continue
		}
		l.lastProduce = now
		data := make([]byte, l.inputLen)
		copy(data, s.io.inputs)
		out, err := enipcodec.BuildImplicitFrame(l.connID, l.seqOut, data)
		if err != nil {
			continue
		}
		l.seqOut++
		s.io.produced++
		_, _ = s.pc.WriteTo(out, l.peer)
	}
}

// registerIOLink 判断这次 Forward Open 是不是 Class 1 的 Assembly 连接；
// 是则按 ot/to 登记一条隐式连接，返回 true。
//
// ot/to 必须用 forwardOpen 里已经决定好的那两个 ID：应答里回给主站的就是
// 它们，主站按应答过滤输入帧。这里若自己另分配一套，从站会往 A 发、主站
// 按 B 过滤，结果是「Forward Open 成功但一帧都收不到」。
//
// 字节布局（BuildForwardOpen 的 data 部分）：
//
//	[0]      priority
//	[1]      timeout ticks
//	[2:6]    OT connection ID
//	[6:10]   TO connection ID
//	[10:12]  serial
//	[12:14]  vendor
//	[14:18]  originator serial
//	[18]     timeout multiplier
//	[19:22]  reserved (3)
//	[22:26]  O→T RPI
//	[26:28]  O→T network params（低 9 位是尺寸）
//	[28:32]  T→O RPI
//	[32:34]  T→O network params（低 9 位是尺寸）
//	[34]     transport class
//	[35]     path words
//	[36:]    connection path
func (s *Server) registerIOLink(ot, to uint32, serial uint16, data []byte) bool {
	if len(data) < 36 {
		return false
	}
	// O→T 尺寸 = 主站写给从站的字节数；T→O 尺寸 = 从站生产给主站的字节数。
	otNet := binary.LittleEndian.Uint16(data[26:]) & 0x01FF
	toNet := binary.LittleEndian.Uint16(data[32:]) & 0x01FF
	class := data[34]
	words := int(data[35])
	if class != enipcodec.TransportClass1 || len(data) < 36+words*2 {
		return false
	}
	if _, _, ok := parseAssemblyPath(data[36 : 36+words*2]); !ok {
		// 路径不是 Assembly Object 形态：这不是 Class 1 I/O 的连接请求，
		// 按显式连接处理，不登记隐式连接。
		return false
	}
	s.io.mu.Lock()
	defer s.io.mu.Unlock()
	if s.io.links == nil {
		// 只跑显式报文的从站（NewServer）不会初始化 io 状态；这里补上，
		// 避免 nil map 写入直接 panic。
		s.io.links = map[uint32]*ioLink{}
		s.io.byOT = map[uint32]*ioLink{}
	}
	l := &ioLink{connID: to, otConnID: ot, serial: serial,
		inputLen: int(toNet), outputLen: int(otNet)}
	s.io.links[to] = l
	s.io.byOT[ot] = l
	s.ensureIOBuffers(int(toNet), int(otNet))
	return true
}

// closeIOLinks 按 Forward Close 的序列号清掉隐式连接。
func (s *Server) closeIOLinks(serial uint16) {
	s.io.mu.Lock()
	defer s.io.mu.Unlock()
	for id, l := range s.io.links {
		if l.serial == serial {
			delete(s.io.links, id)
			delete(s.io.byOT, l.otConnID)
		}
	}
}

// parseAssemblyPath 解析 `20 04 24 <cfg> 2C <out> 2C <in>`（末尾可能有一个
// 对齐补零字节）。
//
// 段类型码有 8 位/16 位两种形态，按 LogicalPath 的规则读：
//
//	0x24/0x25 实例段——配置程序集
//	0x2C/0x2D 连接点段——O→T / T→O 程序集
//
// 不能靠「下一字节是不是 0x2C」来猜宽度：16 位实例 `2D 64 00` 会被误判成
// 8 位实例 0x64 后面再跟一个 0x00 段。
func parseAssemblyPath(p []byte) (input, output int, ok bool) {
	if len(p) < 8 || p[0] != 0x20 || p[1] != 0x04 {
		return 0, 0, false
	}
	_, i, ok := readLogicalSeg(p, 2, 0x24)
	if !ok {
		return 0, 0, false
	}
	out, i, ok := readLogicalSeg(p, i, 0x2C)
	if !ok {
		return 0, 0, false
	}
	in, _, ok := readLogicalSeg(p, i, 0x2C)
	if !ok {
		return 0, 0, false
	}
	return in, out, true
}

// readLogicalSeg 读一个逻辑段：base 是 8 位形态的段类型码（0x24 或 0x2C），
// base+1 是 16 位形态（0x25 / 0x2D），后者带两字节小端实例号。
func readLogicalSeg(p []byte, i int, base byte) (val, next int, ok bool) {
	if i >= len(p) {
		return 0, i, false
	}
	switch p[i] {
	case base:
		if i+1 >= len(p) {
			return 0, i, false
		}
		return int(p[i+1]), i + 2, true
	case base + 1:
		if i+2 >= len(p) {
			return 0, i, false
		}
		return int(binary.LittleEndian.Uint16(p[i+1:])), i + 3, true
	}
	return 0, i, false
}
```

- [ ] **Step 5: `forwardOpen` 识别 Class 1 并登记连接**

在 `server.go` 的 `forwardOpen` 现在是：

```go
	s.mu.Lock()
	if ot == 0 {
		ot = s.newConnID()
	}
	if to == 0 || to == 0xFFFFFFFF {
		to = s.newConnID()
	}
	s.links[ot] = serial
	s.mu.Unlock()
```

保持不变，只在 `s.mu.Unlock()` 之后补一行——必须用**同一对** `ot`/`to`，因为它们会原样写进应答，主站按应答值过滤输入帧：

```go
	// Class 1 隐式连接：用即将回给主站的同一对 ot/to 登记，尺寸取自网络
	// 连接参数。非隐式请求（路径不是 Assembly 形态）直接返回 false。
	s.registerIOLink(ot, to, serial, req.Data)
```

同时把 `forwardClose` 的清理扩到隐式连接：

```go
func (s *Server) forwardClose(req enipcodec.Request) []byte {
	if len(req.Data) < 11 {
		return mustReply(req.Service, 0x03, nil, nil)
	}
	serial := binary.LittleEndian.Uint16(req.Data[2:])
	words := int(req.Data[10])
	if len(req.Data) < 11+words*2 {
		return mustReply(req.Service, 0x03, nil, nil)
	}
	s.mu.Lock()
	for id, sn := range s.links {
		if sn == serial {
			delete(s.links, id)
		}
	}
	s.mu.Unlock()
	s.closeIOLinks(serial)
	return mustReply(req.Service, 0, nil, nil)
}
```

> `registerIOLink`/`closeIOLinks` 自己取 `s.io.mu`，调用处不持有任何锁——`s.mu` 与 `s.io.mu` 从不嵌套获取，不会死锁。

- [ ] **Step 6: 跑测试**

Run: `go test ./internal/sim/enip/ -v`
Expected: 新增 3 个测试 PASS，既有显式测试仍全绿。

- [ ] **Step 7: 提交**

```bash
git add internal/sim/enip/io.go internal/sim/enip/io_test.go internal/sim/enip/server.go
git commit -m "feat(sim/enip): 隐式 I/O UDP 从站（循环生产 + 输出程序集）"
```

---

### Task 6: 数据面循环与 Read/Write

**Files:**
- Modify: `internal/driver/enipio/io.go`
- Test: `internal/driver/enipio/io_test.go`

- [ ] **Step 1: 写失败的端到端回环测试**

```go
package enipio

import (
	"context"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	enipsim "uic/internal/sim/enip"
)

func roundTripConn(t *testing.T) (driver.Conn, *enipsim.Server) {
	t.Helper()
	srv, err := enipsim.NewServerWithIO("127.0.0.1:0", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	srv.SetRPI(20 * time.Millisecond)

	chHost := srv.Addr()
	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch", Protocol: "enip-io",
			Transport: model.Transport{Kind: "tcp", Address: chHost},
			Timeout:   model.Duration(2 * time.Second),
		},
		Device: model.Device{
			ID: "dev", ChannelID: "ch", Enabled: true,
			Interval: model.Duration(50 * time.Millisecond),
			Labels: map[string]string{
				"inputBytes": "8", "outputBytes": "4", "rpi": "20ms",
				"ioPort": portOf(t, srv.IOAddr()),
			},
			Points: []model.Point{
				{ID: "in_word", Enabled: true, DataType: model.TypeUint16,
					Address: model.Address{Kind: model.AddressRegister, Area: "input", Offset: 0, Length: 2, Bit: -1}},
				{ID: "out_word", Enabled: true, DataType: model.TypeUint16,
					Address: model.Address{Kind: model.AddressRegister, Area: "output", Offset: 0, Length: 2, Bit: -1}},
			},
		},
	}
	conn, err := New().Open(context.Background(), cfg)
	if err != nil {
		srv.Close()
		t.Fatalf("open: %v", err)
	}
	return conn, srv
}

func portOf(t *testing.T, addr string) string {
	t.Helper()
	_, p, ok := splitHostPort(addr)
	if !ok || p == "" {
		t.Fatalf("port of %q", addr)
	}
	return p
}

func TestEndToEndInputOutput(t *testing.T) {
	conn, srv := roundTripConn(t)
	defer srv.Close()
	defer conn.Close()

	srv.SetInput(0, []byte{0x04, 0xD2}) // 1234

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := conn.Probe(ctx); err != nil {
		t.Fatalf("probe: %v", err)
	}
	samples, err := conn.Read(ctx, []driver.ReadSpan{{
		ID: "s",
		Points: []driver.PointRef{{
			ID: "in_word", DataType: model.TypeUint16,
			Address: model.Address{Kind: model.AddressRegister, Area: "input", Offset: 0, Length: 2, Bit: -1},
		}},
	}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(samples) != 1 || samples[0].Value.Num != 1234 {
		t.Fatalf("samples = %+v", samples)
	}

	res, err := conn.Write(ctx, []driver.WriteRequest{{
		PointID: "out_word", DataType: model.TypeUint16,
		Address: model.Address{Kind: model.AddressRegister, Area: "output", Offset: 0, Length: 2, Bit: -1},
		Value:   model.NumValue(model.TypeUint16, 4321),
	}})
	if err != nil || len(res) != 1 || !res[0].OK {
		t.Fatalf("write: res=%+v err=%v", res, err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got := srv.Output()
		if len(got) >= 2 && got[0] == 0x10 && got[1] == 0xE1 { // 4321
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("output assembly = % x", srv.Output())
}

func TestStaleInputFrameIgnored(t *testing.T) {
	c := &conn{}
	if !c.acceptSeq(10) {
		t.Fatal("first frame must be accepted")
	}
	if c.acceptSeq(9) {
		t.Fatal("older frame must be rejected")
	}
	if c.acceptSeq(10) {
		t.Fatal("duplicate frame must be rejected")
	}
	if !c.acceptSeq(11) {
		t.Fatal("newer frame must be accepted")
	}
	// 回绕：4294967295 之后是 0。
	c.lastSeq = 0xFFFFFFFF
	if !c.acceptSeq(0) {
		t.Fatal("wrapped sequence must be accepted")
	}
}

func TestReadStaleAndOutputUncertain(t *testing.T) {
	c := &conn{
		cfg:     driver.OpenConfig{Device: model.Device{ID: "dev"}},
		plan:    plan{staleAfter: 10 * time.Millisecond},
		inputs:  []byte{0x00, 0x01},
		outputs: []byte{0x00, 0x02},
		haveSeq: true,
		inputAt: time.Now().Add(-time.Second),
	}
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "in", DataType: model.TypeUint16,
			Address: model.Address{Kind: model.AddressRegister, Area: "input", Offset: 0, Length: 2, Bit: -1}},
		{ID: "out", DataType: model.TypeUint16,
			Address: model.Address{Kind: model.AddressRegister, Area: "output", Offset: 0, Length: 2, Bit: -1}},
	}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if samples[0].Quality != model.QualityStale || samples[0].Value.Num != 1 {
		t.Fatalf("input sample = %+v; stale frame must yield QualityStale with the last good value", samples[0])
	}
	if samples[1].Quality != model.QualityUncertain || samples[1].Value.Num != 2 {
		t.Fatalf("output sample = %+v; output reads are staged values, never device-confirmed", samples[1])
	}
}

func TestWriteThenReadOutputIsStaged(t *testing.T) {
	c := &conn{
		cfg:     driver.OpenConfig{Device: model.Device{ID: "dev"}},
		plan:    plan{staleAfter: time.Second},
		inputs:  make([]byte, 2),
		outputs: make([]byte, 2),
		haveSeq: true,
		inputAt: time.Now(),
	}
	addr := model.Address{Kind: model.AddressRegister, Area: "output", Offset: 0, Length: 2, Bit: -1}
	if _, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "out", DataType: model.TypeUint16, Address: addr,
		Value: model.NumValue(model.TypeUint16, 4321),
	}}); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := c.outputs; len(got) != 2 || got[0] != 0x10 || got[1] != 0xE1 {
		t.Fatalf("output buffer = % x, want 10 e1", got)
	}
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "out", DataType: model.TypeUint16, Address: addr,
	}}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if samples[0].Value.Num != 4321 || samples[0].Quality != model.QualityUncertain {
		t.Fatalf("sample = %+v", samples[0])
	}
}

func TestDiscardFloodBecomesProtocolError(t *testing.T) {
	c := &conn{
		cfg:     driver.OpenConfig{Device: model.Device{ID: "dev"}},
		inputs:  make([]byte, 2),
		outputs: make([]byte, 2),
		haveSeq: true,
		inputAt: time.Now(),
	}
	c.mu.Lock()
	for i := 0; i <= maxDiscard; i++ {
		c.noteDiscard("test")
	}
	c.mu.Unlock()
	if c.discardErr == nil || driver.KindOf(c.discardErr) != driver.ErrProtocol {
		t.Fatalf("discard flood must record a protocol error, got %v", c.discardErr)
	}
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{
		ID: "in", DataType: model.TypeUint16,
		Address: model.Address{Kind: model.AddressRegister, Area: "input", Offset: 0, Length: 2, Bit: -1},
	}}}})
	if err == nil {
		t.Fatal("read must surface the protocol error instead of a stable good value")
	}
	if samples[0].Quality != model.QualityCommError {
		t.Fatalf("quality = %q, want comm error", samples[0].Quality)
	}
}

func TestCloseWithoutSessionIsIdempotent(t *testing.T) {
	c := &conn{cfg: driver.OpenConfig{Device: model.Device{ID: "dev"}}}
	if err := c.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/driver/enipio/ -run 'TestEndToEnd|TestStaleInput' -v`
Expected: `undefined: acceptSeq` 与 `Open` 的 `not implemented`。

- [ ] **Step 3: 实现 `acceptSeq` 与循环**

追加到 `io.go`：

```go
// acceptSeq 用模 2^32 算术判断序列号是否比上一帧新。
//
// 为什么用 0x8002 的 u32 而不是 0x00B1 的 u16：Cyclic 生产下 0x00B1 的
// 序列号并不保证每帧自增（部分设备每 N 帧才加一），拿它判重会把正常帧
// 全丢掉。0x8002 的序列号按规范每帧递增。
func (c *conn) acceptSeq(seq uint32) bool {
	if !c.haveSeq {
		c.lastSeq = seq
		c.haveSeq = true
		return true
	}
	diff := int32(seq - c.lastSeq)
	if diff <= 0 {
		return false
	}
	c.lastSeq = seq
	return true
}

// cycleLoop 每个 RPI 发一帧 O→T。
//
// 即使输出数据没变也必须发：Class 1 的连接看门狗靠「周期性有帧到达」维持，
// 只在数据变化时才发会让目标在 timeoutTicks×multiplier 之后单方面拆掉连接，
// 表现是「跑了几分钟后 Read 全都超时，重连又好了」。
func (c *conn) cycleLoop() {
	tick := time.NewTicker(c.plan.rpi)
	defer tick.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-tick.C:
			c.mu.Lock()
			c.lastOutSeq++
			seq := c.lastOutSeq
			c.mu.Unlock()
			// 输出丢一帧只是晚一个 RPI，不当场升级成链路错误；但连续失败
			// 必须能被 Read 看见——静默停发是最糟的一种失败。
			if err := c.sendOutputFrame(seq); err != nil && !c.isClosed() {
				c.mu.Lock()
				if c.writeErr == nil {
					c.writeErr = err
				}
				c.mu.Unlock()
			}
		}
	}
}

// readLoop 持续收输入帧，按连接 ID、长度与序列号过滤。
func (c *conn) readLoop() {
	defer close(c.done)
	for {
		select {
		case <-c.stop:
			return
		default:
		}
		_ = c.io.SetDeadline(time.Now().Add(c.plan.rpi * 2))
		pkt, err := c.io.Read()
		if err != nil {
			if ne, ok := err.(interface{ Timeout() bool }); ok && ne.Timeout() {
				continue // 一个 RPI 没数据：正常，继续等
			}
			if c.isClosed() {
				return
			}
			continue
		}
		connID, seq, data, perr := enipcodec.ParseImplicitFrame(pkt)
		if perr != nil {
			c.mu.Lock()
			c.noteDiscard("parse: " + perr.Error())
			c.mu.Unlock()
			continue
		}
		c.sess.mu.Lock()
		want := c.sess.connID
		c.sess.mu.Unlock()
		c.mu.Lock()
		switch {
		case connID != want:
			c.noteDiscard(fmt.Sprintf("connection id %08X != %08X", connID, want))
		case len(data) != len(c.inputs):
			c.noteDiscard(fmt.Sprintf("input length %d != %d", len(data), len(c.inputs)))
		case !c.acceptSeq(seq):
			c.noteDiscard(fmt.Sprintf("stale sequence %d (last %d)", seq, c.lastSeq))
		default:
			copy(c.inputs, data)
			c.inputAt = time.Now()
			// 收到合法帧就清零连续丢弃计数：现场偶尔一个迟到/串台报文
			// 不该累积到把整轮采集打成 ErrProtocol。
			c.discards = 0
		}
		c.mu.Unlock()
	}
}

// noteDiscard 记一次被丢弃的帧；连续超过 maxDiscard 后记录协议错。
// 调用方必须持有 c.mu。
func (c *conn) noteDiscard(msg string) {
	c.discards++
	if c.discards > maxDiscard && c.discardErr == nil {
		c.discardErr = driver.E(driver.ErrProtocol, "read", c.cfg.Device.ID,
			fmt.Sprintf("discarded %d consecutive non-matching frames, last: %s", c.discards, msg), false, nil)
	}
}
```

- [ ] **Step 4: 实现 `Read` / `Write` / `Close`**

替换 `io.go` 里的桩。最终 `io.go` 的 import 是：

```go
import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	enipcodec "uic/internal/codec/enip"
	"uic/internal/codec/value"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)
```

```go
// Read 从最近一帧输入程序集里取值。
//
// 语义是「读最后收到的状态」而不是「发起一次请求」：隐式 I/O 是设备按
// RPI 主动生产，主站没有请求可发。因此这里不等设备，拿不到数据就按
// 超时返回——把「设备还在生产」和「设备离线」区分开。
func (c *conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	c.mu.Lock()
	have := c.haveSeq
	at := c.inputAt
	linkErr := c.discardErr
	if linkErr == nil {
		linkErr = c.writeErr
	}
	inputs := append([]byte(nil), c.inputs...)
	outputs := append([]byte(nil), c.outputs...)
	c.mu.Unlock()

	// 陈旧判定在这里做而不是在接收循环里：接收循环只负责收，判「多久没
	// 收到」是读侧的时间语义，放在接收侧会把时钟耦合进过滤逻辑。
	stale := have && !at.IsZero() && time.Since(at) > c.plan.staleAfter

	var samples []driver.RawSample
	var firstErr error
	if !have {
		firstErr = driver.E(driver.ErrTimeout, "read", c.cfg.Device.ID,
			"no input frame received yet", true, nil)
	}
	for _, span := range spans {
		for _, ref := range span.Points {
			s, err := sampleFrom(inputs, outputs, ref, c.cfg.Device.ID, have, stale)
			samples = append(samples, s)
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	ok := 0
	for _, s := range samples {
		if s.Err == nil {
			ok++
		}
	}

	// 链路级错误（连续非法帧超上限，或数据面写入失败）整轮报出，而不是
	// 把「网段里另一条连接在刷屏」「UDP 已经写不出去」伪装成稳定的好值。
	if linkErr != nil {
		for i := range samples {
			if samples[i].Err == nil {
				samples[i].Quality = qualityOf(linkErr)
				samples[i].Err = linkErr
			}
		}
		ok = 0
		if firstErr == nil {
			firstErr = linkErr
		}
	}
	return samples, driver.PartialReadError(ok, firstErr)
}

// sampleFrom 从输入快照（area=input）或输出缓冲（area=output）解码一个点位。
//
// stale 只降质量码，不返回错误：设备还在、只是最近没生产，整轮采集不该
// 因此失败；上层按 stale 决定要不要报警。
func sampleFrom(input, output []byte, ref driver.PointRef, devID string, have, stale bool) (driver.RawSample, error) {
	fail := func(kind driver.ErrorKind, msg string) (driver.RawSample, error) {
		e := driver.E(kind, "read", devID, msg, false, nil)
		return driver.RawSample{PointID: ref.ID, Quality: qualityOf(e), Err: e}, e
	}
	if !have {
		return fail(driver.ErrTimeout, "no input frame received yet")
	}

	var buf []byte
	quality := model.QualityGood
	switch ref.Address.Area {
	case "input":
		buf = input
		if stale {
			quality = model.QualityStale
		}
	case "output":
		// 输出点位的 Read 返回本端最近一次下发的值，**不是**设备回读。
		// 质量必须标 uncertain，否则上层会把它当成设备已确认。
		buf = output
		quality = model.QualityUncertain
	default:
		return fail(driver.ErrAddress, fmt.Sprintf("point %q: address.area must be input|output, got %q", ref.ID, ref.Address.Area))
	}

	off := ref.Address.Offset
	if ref.DataType == model.TypeBool {
		if off < 0 || off >= len(buf) {
			return fail(driver.ErrAddress, fmt.Sprintf("point %q: offset %d outside %s assembly", ref.ID, off, ref.Address.Area))
		}
		if ref.Address.Bit < 0 || ref.Address.Bit > 7 {
			return fail(driver.ErrAddress, fmt.Sprintf("point %q: bool needs address.bit 0..7", ref.ID))
		}
		v := buf[off]&(1<<uint(ref.Address.Bit)) != 0
		return driver.RawSample{PointID: ref.ID, Value: model.BoolValue(v), Quality: quality}, nil
	}
	width := ref.DataType.Bytes()
	if ref.Address.Length > 0 {
		width = ref.Address.Length
	}
	if width <= 0 || off < 0 || off+width > len(buf) {
		return fail(driver.ErrAddress, fmt.Sprintf("point %q: [%d,%d) outside %s assembly", ref.ID, off, off+width, ref.Address.Area))
	}
	v, err := value.Decode(buf[off:off+width], ref.DataType, ref.ByteOrder)
	if err != nil {
		return fail(driver.ErrAddress, fmt.Sprintf("point %q: %v", ref.ID, err))
	}
	return driver.RawSample{PointID: ref.ID, Value: v, Quality: quality}, nil
}

// Write 把整批值一次性写入本地 O→T 缓冲。
//
// 这不是设备确认：帧会在下一个 RPI 被发出，设备是否接受只能靠它把回显
// 放进输入程序集、主站下一轮读到才知道。整批在 c.mu 内一次应用，避免
// 下一帧发出半批数据。
func (c *conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	var out []driver.WriteResult
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range reqs {
		if err := c.writeInto(r); err != nil {
			out = append(out, driver.WriteResult{PointID: r.PointID, OK: false, Quality: qualityOf(err), Err: err})
			continue
		}
		out = append(out, driver.WriteResult{PointID: r.PointID, OK: true, Quality: model.QualityGood})
	}
	return out, nil
}

func (c *conn) writeInto(r driver.WriteRequest) error {
	a := r.Address
	if a.Area != "output" {
		return driver.E(driver.ErrAddress, "write", c.cfg.Device.ID,
			fmt.Sprintf("point %q: write requires address.area=output", r.PointID), false, nil)
	}
	if a.Offset < 0 || a.Offset >= len(c.outputs) {
		return driver.E(driver.ErrAddress, "write", c.cfg.Device.ID,
			fmt.Sprintf("point %q: offset %d outside output assembly", r.PointID, a.Offset), false, nil)
	}
	if r.DataType == model.TypeBool {
		if a.Bit < 0 || a.Bit > 7 {
			return driver.E(driver.ErrAddress, "write", c.cfg.Device.ID,
				fmt.Sprintf("point %q: bool needs address.bit 0..7", r.PointID), false, nil)
		}
		if r.Value.Bool {
			c.outputs[a.Offset] |= 1 << uint(a.Bit)
		} else {
			c.outputs[a.Offset] &^= 1 << uint(a.Bit)
		}
		return nil
	}
	width := r.DataType.Bytes()
	if a.Length > 0 {
		width = a.Length
	}
	if width <= 0 || a.Offset+width > len(c.outputs) {
		return driver.E(driver.ErrAddress, "write", c.cfg.Device.ID,
			fmt.Sprintf("point %q: [%d,%d) outside output assembly", r.PointID, a.Offset, a.Offset+width), false, nil)
	}
	raw, err := value.Encode(r.Value, r.DataType, r.ByteOrder)
	if err != nil {
		return driver.E(driver.ErrAddress, "write", c.cfg.Device.ID,
			fmt.Sprintf("point %q: %v", r.PointID, err), false, err)
	}
	if len(raw) > width {
		raw = raw[:width]
	}
	copy(c.outputs[a.Offset:], raw)
	return nil
}

func (c *conn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// qualityOf 把错误映射到品质位，与其它驱动的约定一致。
func qualityOf(err error) model.Quality {
	if err == nil {
		return model.QualityGood
	}
	switch driver.KindOf(err) {
	case driver.ErrTimeout:
		return model.QualityTimeout
	case driver.ErrAddress:
		return model.QualityAddressError
	default:
		return model.QualityCommError
	}
}

// Close 关闭连接。
//
// 顺序有讲究：先关 stop（cycleLoop 停发），再关 UDP（readLoop 的阻塞
// Read 立刻返回），最后等 readLoop 退出，然后才走 TCP 控制面的
// Forward Close。反过来做会让 readLoop 在控制面已经断开之后还在读一个
// 已关闭的套接字，日志里出现一串无意义的超时。
func (c *conn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		stop, done := c.stop, c.done
		c.mu.Unlock()

		if stop != nil {
			close(stop)
		}
		if c.io != nil {
			_ = c.io.Close()
		}
		if done != nil {
			select {
			case <-done:
			case <-time.After(time.Second):
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), c.cfg.Channel.EffectiveTimeout())
		defer cancel()
		// ForwardClose 失败要上抛（调用方要知道设备侧连接可能还挂着），
		// 但本地资源无论如何都关掉。
		err = c.forwardClose(ctx)
		c.closeAll()
	})
	return err
}

func (c *conn) closeAll() {
	if c.sess != nil && c.sess.stream != nil {
		_ = c.sess.stream.Close()
	}
}
```

- [ ] **Step 4b: 删除占位符**

删掉 `driver.go` 里的 `var errNotImplemented = errors.New("enip-io: not implemented")` 与 `errors` import（如果不再使用）。`io.go` 里所有 `errNotImplemented` 的桩都已被上面的实现替换；`go build ./internal/driver/enipio/` 不报「已声明未使用」即完成。

- [ ] **Step 5: 跑测试**

Run: `go test ./internal/driver/enipio/ -race -v`
Expected: 全绿（含 `-race`）。

- [ ] **Step 6: 提交**

```bash
git add internal/driver/enipio/io.go internal/driver/enipio/io_test.go
git commit -m "feat(enip-io): UDP 数据面循环、序列号过滤与读写"
```

---

### Task 7: UDP 入口、注册与 CLI

**Files:**
- Test: `internal/driver/enipio/io_test.go`（追加）
- Modify: `internal/runtime/runtime.go:295-350`
- Create: `cmd/uic/enipioread.go`
- Modify: `cmd/uic/main.go`

- [ ] **Step 1: 写 UDP 入口测试**

```go
func TestOpenWithUDPTransport(t *testing.T) {
	srv, err := enipsim.NewServerWithIO("127.0.0.1:0", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("sim: %v", err)
	}
	defer srv.Close()
	srv.SetRPI(20 * time.Millisecond)
	ctlPort := portOf(t, srv.Addr())

	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch", Protocol: "enip-io",
			Transport: model.Transport{Kind: "udp", Address: srv.IOAddr()},
			Timeout:   model.Duration(2 * time.Second),
		},
		Device: model.Device{
			ID: "dev", ChannelID: "ch", Enabled: true,
			Labels: map[string]string{
				"inputBytes": "4", "outputBytes": "4", "rpi": "20ms",
				"controlPort": ctlPort,
			},
			Points: []model.Point{{
				ID: "b0", Enabled: true, DataType: model.TypeBool,
				Address: model.Address{Kind: model.AddressRegister, Area: "input", Offset: 0, Bit: 0},
			}},
		},
	}
	srv.SetInput(0, []byte{0x01})
	conn, err := New().Open(context.Background(), cfg)
	if err != nil {
		t.Fatalf("open over udp: %v (io=%s ctl=%s)", err, srv.IOAddr(), srv.Addr())
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := conn.Probe(ctx); err != nil {
		t.Fatalf("probe: %v", err)
	}
}
```

- [ ] **Step 2: 跑测试**

Run: `go test ./internal/driver/enipio/ -run TestOpenWithUDPTransport -v`
Expected: PASS（`kind=udp` 时地址给 IO 端口、控制端口从 `labels.controlPort` 取）。

- [ ] **Step 3: 注册驱动**

`internal/runtime/runtime.go` 的 `RegisterBuiltins` 列表里 `enipdrv.New(),` 之后加 `enipiodrv.New(),`，import 加：

```go
	enipiodrv "uic/internal/driver/enipio"
```

- [ ] **Step 4: 写 `cmd/uic/enipioread.go`**

```go
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"uic/internal/driver"
	enipiodrv "uic/internal/driver/enipio"
	"uic/internal/model"
)

// enipioread 是一个极小的 EtherNet/IP 隐式 I/O 自检命令。
//
// 它回答的是「这台设备的隐式连接能不能开、输入程序集有没有数据」，
// 而不是「点位值对不对」。Forward Open 失败的原因（连接尺寸不符、程序集
// 实例错、RPI 越界）在 PLC 侧只给一个 0x01，看不出是哪一个；这里把每一段
// 单独打出来才能定位。
//
// 边界：只做一次建立 + 等 N 秒收几帧 + 可选写一次输出程序集；不做轮询、
// 不做多连接、不做配置程序集下载。
func enipioreadCmd(args []string) {
	fs := flag.NewFlagSet("enipioread", flag.ExitOnError)
	tr := fs.String("transport", "tcp", "传输：tcp（地址为控制面 44818）| udp（地址为数据面 2222）")
	addr := fs.String("addr", "127.0.0.1:44818", "设备地址 host[:port]")
	inBytes := fs.Int("inputBytes", 8, "输入程序集字节数（T→O）")
	outBytes := fs.Int("outputBytes", 4, "输出程序集字节数（O→T）")
	rpi := fs.Duration("rpi", 100*time.Millisecond, "RPI 10ms..10s")
	wait := fs.Duration("wait", 2*time.Second, "等待输入帧的时间")
	hex := fs.String("dump", "", "把这段十六进制写入输出程序集（如 0102AABB）")
	ioPort := fs.Int("ioPort", enipiodrv.DefaultIOPort, "kind=tcp 时的数据面 UDP 端口")
	ctlPort := fs.Int("controlPort", enipiodrv.DefaultControlPort, "kind=udp 时的控制面 TCP 端口")

	fs.Parse(args)

	labels := map[string]string{
		"inputBytes":   fmt.Sprint(*inBytes),
		"outputBytes":  fmt.Sprint(*outBytes),
		"rpi":          rpi.String(),
		"ioPort":       fmt.Sprint(*ioPort),
		"controlPort":  fmt.Sprint(*ctlPort),
	}
	dev := model.Device{
		ID: "probe", ChannelID: "ch", Enabled: true,
		Interval: model.Duration(100 * time.Millisecond),
		Timeout:  model.Duration(2 * time.Second),
		Labels:   labels,
		Points: []model.Point{{
			ID: "probe", Enabled: true, DataType: model.TypeUint16,
			Address: model.Address{Kind: model.AddressRegister, Area: "input", Offset: 0, Length: 2, Bit: -1},
		}},
	}
	if *outBytes >= 2 {
		dev.Points = append(dev.Points, model.Point{
			ID: "out", Enabled: true, DataType: model.TypeUint16,
			Address: model.Address{Kind: model.AddressRegister, Area: "output", Offset: 0, Length: 2, Bit: -1},
		})
	}
	ch := model.Channel{
		ID: "ch", Protocol: "enip-io",
		Transport: model.Transport{Kind: *tr, Address: *addr},
		Timeout:   model.Duration(2 * time.Second),
	}

	ctx, cancel := context.WithTimeout(context.Background(), *wait+5*time.Second)
	defer cancel()
	conn, err := enipiodrv.New().Open(ctx, driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Forward Open 失败: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()
	fmt.Printf("Forward Open 成功: %s → 输入 %d 字节 / 输出 %d 字节，RPI %s\n", *addr, *inBytes, *outBytes, *rpi)

	if *hex != "" {
		raw, err := parseHex(*hex)
		if err != nil {
			fmt.Fprintf(os.Stderr, "dump 不是合法十六进制: %v\n", err)
			os.Exit(2)
		}
		if len(raw) > *outBytes {
			fmt.Fprintf(os.Stderr, "dump 长度 %d 超过输出程序集 %d\n", len(raw), *outBytes)
			os.Exit(2)
		}
		var v model.Value
		var dt model.DataType
		var n int
		if len(raw) >= 2 {
			v = model.NumValue(model.TypeUint16, float64(uint16(raw[0])<<8|uint16(raw[1])))
			dt, n = model.TypeUint16, 2
		} else {
			v = model.BoolValue(raw[0]&0x01 != 0)
			dt, n = model.TypeBool, 1
		}
		res, werr := conn.Write(ctx, []driver.WriteRequest{{
			PointID:  "out",
			DataType: dt,
			Address:  model.Address{Kind: model.AddressRegister, Area: "output", Offset: 0, Length: n, Bit: -1},
			Value:    v,
		}})
		if werr != nil || len(res) == 0 || !res[0].OK {
			fmt.Fprintf(os.Stderr, "写输出失败: %v %+v\n", werr, res)
		} else {
			fmt.Println("已写入输出缓冲（注意：这不代表设备已确认，确认要靠回读输入程序集）")
		}
	}

	deadline := time.Now().Add(*wait)
	frames := 0
	for time.Now().Before(deadline) {
		samples, _ := conn.Read(ctx, []driver.ReadSpan{{
			ID: "probe",
			Points: []driver.PointRef{{
				ID: "probe", DataType: model.TypeUint16,
				Address: model.Address{Kind: model.AddressRegister, Area: "input", Offset: 0, Length: 2, Bit: -1},
			}},
		}})
		if len(samples) > 0 && samples[0].Err == nil {
			frames++
			if frames == 1 {
				fmt.Printf("收到第一个输入帧: 前 2 字节 = 0x%04X\n", uint16(samples[0].Value.Num))
			}
		}
		time.Sleep(*rpi)
	}
	if frames == 0 {
		fmt.Fprintln(os.Stderr, "在等待期内没有收到任何输入帧：检查目标 UDP 端口、防火墙与 Forward Open 的 Socket Address")
		os.Exit(1)
	}
	fmt.Printf("共收到约 %d 个输入帧\n", frames)
}

func parseHex(s string) ([]byte, error) {
	out := make([]byte, 0, len(s)/2)
	var hi = -1
	for _, c := range s {
		var v int
		switch {
		case c >= '0' && c <= '9':
			v = int(c - '0')
		case c >= 'a' && c <= 'f':
			v = int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v = int(c-'A') + 10
		case c == ' ' || c == ':' || c == '-':
			continue
		default:
			return nil, fmt.Errorf("非法字符 %q", c)
		}
		if hi < 0 {
			hi = v
		} else {
			out = append(out, byte(hi<<4|v))
			hi = -1
		}
	}
	if hi >= 0 {
		return nil, fmt.Errorf("十六进制长度为奇数")
	}
	return out, nil
}
```

- [ ] **Step 5: 挂到 `main` 与 `sim`**

`cmd/uic/main.go` 有三处要动：

1. `commands` map 里加 `"enipioread": enipioreadCmd,`（该表是子命令的唯一事实源）。
2. `usageText` 里加一行，否则用户看不到（`TestCommandTableCoversUsage` 只校验 usage→commands 方向，所以这条不加不会红，但等于藏起来）：
   ```
     uic enipioread -addr 127.0.0.1:44818 -inputBytes 8 -outputBytes 4 -wait 2s
   ```
3. 文件头第 1 行的入口清单补 `enipioread`。

`simCmd` 的 `-protocol` 帮助文本加 `enip-io`，新增 flag 与分支：

```go
	ioAddr := fs.String("io-listen", "127.0.0.1:22220", "enip-io：隐式 I/O 的 UDP 监听地址")
```

```go
	case "enip-io":
		srv, err := enipsim.NewServerWithIO(*addr, *ioAddr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "启动 EtherNet/IP I/O 从站失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("enip-io tcp slave listening on %s\n", srv.Addr())
		fmt.Printf("enip-io udp slave listening on %s\n", srv.IOAddr())
		fmt.Println("  自检: uic enipioread -transport tcp -addr", srv.Addr(), "-ioPort", srv.IOPort())
		fmt.Println("  Ctrl+C 停止")
		<-ctx.Done()
		_ = srv.Close()
		return
```

> `simCmd` 没有 `ctx`——用 `signal.NotifyContext` 在本函数内建一个（其它 sim 分支是靠阻塞调用被动退出，这里需要 `<-ctx.Done()`）。若不想引入 signal，改成 `select {}` 前的 `_ = srv` 也行，但显式 Ctrl+C 退出更干净。

- [ ] **Step 6: 构建 + 全量测试**

Run: `go build ./... && go test ./internal/driver/enipio/ ./internal/sim/enip/ ./internal/runtime/`
Expected: 全绿。`TestBuiltinDriversMetaContract` 会覆盖 `enip-io` 的 8 项能力位与配置字段。

- [ ] **Step 7: 提交**

```bash
git add internal/driver/enipio/io_test.go cmd/uic/enipioread.go
# 这两个文件有他人 WIP：逐个 hunk 确认，只暂存本轮改动。
git add -p internal/runtime/runtime.go cmd/uic/main.go
git commit -m "feat(enip-io): UDP 入口、驱动注册与 enipioread 自检命令"
```

---

### Task 8: 示例与文档

**Files:**
- Create: `examples/enip-io.json`
- Modify: `README.md`、`docs/00-README.md`、`docs/02-synthesis/05-repo-southbound-coverage.md`、`CHANGELOG.md`

- [ ] **Step 1: 写示例**

```json
{
  "schemaVersion": 1,
  "site": "enip-io",
  "server": { "listen": "127.0.0.1:8081", "token": "dev-token-0123456789" },
  "storage": { "dir": "./data-enip-io", "journal": true },
  "channels": [
    {
      "id": "ch-enip-io",
      "protocol": "enip-io",
      "transport": { "kind": "tcp", "address": "127.0.0.1:44818" },
      "concurrency": 1,
      "timeout": "2s"
    }
  ],
  "devices": [
    {
      "id": "io-1",
      "name": "EtherNet/IP I/O 模块",
      "channel": "ch-enip-io",
      "interval": "100ms",
      "enabled": true,
      "labels": {
        "inputBytes": "8",
        "outputBytes": "4",
        "rpi": "100ms",
        "inputAssembly": "101",
        "outputAssembly": "100",
        "ioPort": "2222"
      },
      "points": [
        {
          "id": "in_word0",
          "name": "输入字 0",
          "address": { "kind": "register", "area": "input", "offset": 0, "length": 2, "bit": -1 },
          "dataType": "uint16",
          "enabled": true
        },
        {
          "id": "out_word0",
          "name": "输出字 0",
          "address": { "kind": "register", "area": "output", "offset": 0, "length": 2, "bit": -1 },
          "dataType": "uint16",
          "enabled": true
        }
      ]
    }
  ]
}
```

- [ ] **Step 2: 校验示例**

Run: `go test ./internal/runtime/ -run TestExamplesAreValid -v`
Expected: PASS。

- [ ] **Step 3: 文档同步**

- `README.md` 驱动表新增一行：`enip-io`，传输 `tcp + udp`，备注「Class 1 隐式 I/O；Write 不表示设备已确认」。
- `docs/00-README.md` 驱动清单加 `enip-io`。
- `docs/02-synthesis/05-repo-southbound-coverage.md`：在 EtherNet/IP 条目下补「隐式 I/O（`enip-io`）：tcp+udp，Class 1 Cyclic」。
- `CHANGELOG.md` 的 `[Unreleased] / Added` 加：

```md
- **enip-io**：EtherNet/IP Class 1 隐式 I/O（Cyclic）主站，TCP 44818 建立 Forward Open、UDP 2222 收发数据。
  - `transport.kind` 支持 `tcp`（地址为控制面）与 `udp`（地址为数据面）。
  - **`Write` 只更新本地输出缓冲并立即返回成功，不表示设备已确认**；确认只能靠设备把回显放进输入程序集后由下一轮读取看到。
  - 输入帧按 `0x8002` 的 u32 序列号做去重与乱序丢弃（模 2^32）。
```

> `docs/02-synthesis/04-protocol-catalog.md` 有他人未提交 WIP：**不改**它。

- [ ] **Step 4: 全量检查**

Run: `make check`
Expected: build + vet + gofmt + race 全部通过。

- [ ] **Step 5: 提交**

```bash
git add examples/enip-io.json docs/02-synthesis/05-repo-southbound-coverage.md
# README/00-README/CHANGELOG 有他人 WIP：逐个 hunk 确认。
git add -p README.md docs/00-README.md CHANGELOG.md
git commit -m "docs(enip-io): 补示例、传输矩阵与写语义说明"
```

---

## 验收清单（对应 spec §9 / §10.5 / §12）

- [ ] `go test ./internal/codec/enip/ ./internal/driver/enipio/ ./internal/sim/enip/ -race` 全绿。
- [ ] 隐式帧金帧字节完全一致（`TestBuildImplicitFrameGolden`）。
- [ ] 连接路径顺序固定为 Class 0x04 → 配置 → O→T → T→O，且 16 位对齐（`TestBuildConnectionPathClass1` / `…ConfigZero` / `…PadsToWords`）。
- [ ] 显式转发（`0x00A1`）帧被隐式解析拒绝（`TestParseImplicitFrameRejectsExplicitEncoding`）。
- [ ] 缺 `0x00B1` 的帧被拒绝（`TestParseImplicitFrameRejectsMissingData`）。
- [ ] `ForwardOpen` 零值行为与旧版一致（`TestForwardOpenDefaultsStayClass3` + 既有 `internal/driver/enip` 测试一条不改）。
- [ ] Socket Address 条目为 16 字节、family=2、端口大端、地址 4 字节、尾部 8 字节零；IPv6 拒绝（`TestBuildForwardOpenCPFItems*`）。
- [ ] 序列号模 2^32 去重与回绕（`TestStaleInputFrameIgnored`）。
- [ ] 输入帧陈旧时 Read 返回 `stale` 质量而不是整轮失败（`TestReadStaleAndOutputUncertain`）。
- [ ] `area=output` 的 Read 返回暂存值且质量为 `uncertain`（`TestReadStaleAndOutputUncertain` / `TestWriteThenReadOutputIsStaged`）。
- [ ] 连续非法帧超上限后 Read 报 `ErrProtocol`（`TestDiscardFloodBecomesProtocolError`）。
- [ ] TCP 入口端到端读输入、写输出（`TestEndToEndInputOutput`）。
- [ ] UDP 入口端到端（`TestOpenWithUDPTransport`）。
- [ ] `localPort` 显式绑定时本端端口正确（`TestDialUDPFromBindsLocalPort`）；`localPort=0` 时 sockaddr 条目带实际临时端口（`TestEndToEndInputOutput` 走的就是 0）。
- [ ] `kind` 非法、缺 `inputBytes`/`outputBytes`、RPI 越界、`connectionPath` 非十六进制/奇数长度、`timeoutMultiplier` 越界、点位越界均在 Open 期显式失败（`TestOpenRejectsBadConfig`）。
- [ ] `Close` 幂等（`TestCloseWithoutSessionIsIdempotent`），ForwardClose 失败会从 `Close` 上抛而不是静默吞掉。
- [ ] `Meta.Description`、README、CHANGELOG 都写明 **Write 不是设备确认**。
- [ ] `TestBuiltinDriversMetaContract` 覆盖 `enip-io`（8 项能力位、配置字段齐全）。
- [ ] `make check` 通过。
