package enip

import (
	"encoding/binary"
	"net"
	"strings"
	"testing"
	"time"

	enipcodec "uic/internal/codec/enip"
)

// 本文件补齐 server_test.go 没覆盖到的服务与错误分支：分片读写（0x52/0x53）、
// Class 3 连接（Forward Open/Close + SendUnitData 0x0070）、fragment 上限、
// 后台 tick，以及各层构造/解析失败时的状态码。全部走真实 TCP 回环，只有少数
// 防御性辅助函数（mustPacket/mustReply）直接单测。

func (c *rawClient) unitCIP(connID uint32, seq uint16, cip []byte) (enipcodec.Reply, enipcodec.Header) {
	c.t.Helper()
	payload, err := enipcodec.BuildSendUnitData(connID, seq, cip)
	if err != nil {
		c.t.Fatalf("build unit data: %v", err)
	}
	h, body := c.send(enipcodec.CmdSendUnitData, c.sid, payload)
	if h.Status != 0 {
		return enipcodec.Reply{}, h
	}
	_, _, raw, err := enipcodec.ParseSendUnitData(body)
	if err != nil {
		c.t.Fatalf("parse unit data: %v", err)
	}
	reply, err := enipcodec.ParseReply(raw)
	if err != nil {
		c.t.Fatalf("parse unit reply: %v", err)
	}
	return reply, h
}

func (c *rawClient) forwardOpen(o enipcodec.ForwardOpen) enipcodec.ForwardOpenReply {
	c.t.Helper()
	req, err := enipcodec.BuildForwardOpen(o)
	if err != nil {
		c.t.Fatalf("build forward open: %v", err)
	}
	reply, _ := c.cip(req)
	fo, err := enipcodec.ParseForwardOpenReply(reply)
	if err != nil {
		c.t.Fatalf("forward open reply: %v", err)
	}
	return fo
}

func defaultOpen(o enipcodec.ForwardOpen) enipcodec.ForwardOpen {
	path, _ := enipcodec.MessageRouterPath()
	o.ConnectionPath = path
	if o.ConnectionSize == 0 {
		o.ConnectionSize = 500
	}
	return o
}

// 默认构造必须监听在 127.0.0.1 的随机端口；Addr 可拨号；SetFragmentSize 对
// 非法值钳到 1；Tag 对未知名字返回 ok=false；SetString 把容量错误透传出来。
func TestConfigAndAccessors(t *testing.T) {
	srv, err := NewServer("")
	if err != nil {
		t.Fatalf("NewServer(\"\"): %v", err)
	}
	defer func() { _ = srv.Close() }()
	if srv.Addr() == "" {
		t.Fatal("default listener has no address")
	}
	if c := dialRaw(t, srv); c.conn == nil {
		t.Fatal("default listener is not dialable")
	}

	srv.SetFragmentSize(0)
	if got := srv.fragmentSize(); got != 1 {
		t.Fatalf("SetFragmentSize(0) = %d, want 1", got)
	}
	srv.SetFragmentSize(-9)
	if got := srv.fragmentSize(); got != 1 {
		t.Fatalf("SetFragmentSize(-9) = %d, want 1", got)
	}
	srv.SetFragmentSize(37)
	if got := srv.fragmentSize(); got != 37 {
		t.Fatalf("SetFragmentSize(37) = %d, want 37", got)
	}

	// 端口已被占用时 NewServer 必须把监听错误原样返回。
	if _, err := NewServer(srv.Addr()); err == nil {
		t.Fatal("NewServer accepted an already-bound address")
	}

	if typ, count, data, ok := srv.Tag("does-not-exist"); ok || typ != 0 || count != 0 || data != nil {
		t.Fatalf("Tag(unknown) = %d/%d/%v/%v", typ, count, data, ok)
	}

	// STRING 值超过容量、容量为 0 都必须报错，而不是静默截断。
	if err := srv.SetString("S", strings.Repeat("x", 5), 2); err == nil {
		t.Fatal("SetString over capacity accepted")
	}
	if err := srv.SetString("S", "x", 0); err == nil {
		t.Fatal("SetString with zero capacity accepted")
	}
	if err := srv.SetString("S", "ok", 4); err != nil {
		t.Fatalf("SetString within capacity: %v", err)
	}

	// 零元素的定长标签必须被拒绝（count<1）。
	if err := srv.SetTag("Z", enipcodec.TypeDINT, 0, nil); err == nil {
		t.Fatal("zero-element DINT accepted")
	}

	// SetTag 必须拷贝入参、Tag 必须返回副本：外部改写都不能穿透内部状态。
	buf := make([]byte, 4)
	binary.LittleEndian.PutUint32(buf, 5)
	if err := srv.SetTag("ALIAS", enipcodec.TypeDINT, 1, buf); err != nil {
		t.Fatalf("SetTag(ALIAS): %v", err)
	}
	binary.LittleEndian.PutUint32(buf, 99)
	_, _, got, _ := srv.Tag("ALIAS")
	if binary.LittleEndian.Uint32(got) != 5 {
		t.Fatalf("SetTag kept an alias to the caller buffer: % x", got)
	}
	got[0] = 0xFF
	if _, _, again, _ := srv.Tag("ALIAS"); again[0] == 0xFF {
		t.Fatal("Tag handed out its internal buffer")
	}

	// Close 的 closed 通道关闭是幂等的（第二次不能再 panic）；底层监听第二次
	// 关闭会返回「use of closed」错误，这是 net.Listener 的既定行为。
	if err := srv.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := srv.Close(); err == nil {
		t.Fatal("second Close unexpectedly returned nil; listener error should surface")
	}
}

// tick 每秒让 counter 自增；counter 被删掉后 tick 不能空指针。
func TestTickIncrementsCounter(t *testing.T) {
	srv := newTestServer(t)
	_, _, before, _ := srv.Tag("COUNTER")
	start := binary.LittleEndian.Uint32(before)

	deadline := time.Now().Add(4 * time.Second)
	for {
		_, _, now, _ := srv.Tag("COUNTER")
		if binary.LittleEndian.Uint32(now) > start {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("counter never advanced")
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 删掉 counter 后再等一个周期：ok=false 分支不能 panic，也不能又冒出来。
	srv.mu.Lock()
	delete(srv.tags, "counter")
	srv.mu.Unlock()
	time.Sleep(1100 * time.Millisecond)
	if _, _, _, ok := srv.Tag("COUNTER"); ok {
		t.Fatal("deleted counter came back")
	}
}

// readTag 的 STRING、分片、长度异常分支。
func TestReadTagStringAndFragment(t *testing.T) {
	srv := newTestServer(t)
	c := dialRaw(t, srv)
	c.register()

	// STRING 只按 1 个元素返回完整结构（4 字节长度 + 容量）。
	req, _ := enipcodec.BuildReadTag("STRING_TAG", 1)
	reply, _ := c.cip(req)
	if reply.Status != 0 {
		t.Fatalf("string read status = %d", reply.Status)
	}
	typ, data, err := enipcodec.ParseReadTagReply(reply)
	if err != nil {
		t.Fatalf("parse string reply: %v", err)
	}
	if typ != enipcodec.TypeSTRING {
		t.Fatalf("string type = %02X", typ)
	}
	if got, _ := enipcodec.DecodeString(data); got != "PUMP-01" {
		t.Fatalf("string = %q", got)
	}

	// 请求数据不足（< 2 字节）→ 0x03。
	path, _ := enipcodec.SymbolicPath("DINT_TAG")
	req, _ = enipcodec.BuildRequest(enipcodec.ServiceReadTag, path, nil)
	if reply, _ := c.cip(req); reply.Status != 0x03 {
		t.Fatalf("short read data status = %d, want 0x03", reply.Status)
	}

	// 命中一个数据长度与类型不一致的坏标签（人为注入）→ 0x03，而不是越界切片。
	srv.mu.Lock()
	srv.tags["bad"] = &tag{typ: enipcodec.TypeDINT, count: 1, data: []byte{1}}
	srv.mu.Unlock()
	req, _ = enipcodec.BuildReadTag("bad", 1)
	if reply, _ := c.cip(req); reply.Status != 0x03 {
		t.Fatalf("truncated tag status = %d, want 0x03", reply.Status)
	}

	// 类型宽度为 0 的坏标签（人为注入）→ 0x03，不能拿 size=0 去切片。
	srv.mu.Lock()
	srv.tags["struct"] = &tag{typ: enipcodec.TypeStruct, count: 1, data: []byte{0, 0}}
	srv.mu.Unlock()
	req, _ = enipcodec.BuildReadTag("struct", 1)
	if reply, _ := c.cip(req); reply.Status != 0x03 {
		t.Fatalf("zero-width tag status = %d, want 0x03", reply.Status)
	}

	// 恰好等于 fragSize 时不算越界：必须整段回 0x00，而不是多分一片。
	srv.SetFragmentSize(4)
	req, _ = enipcodec.BuildReadTag("DINT_TAG", 1)
	if reply, _ = c.cip(req); reply.Status != 0 {
		t.Fatalf("exact-limit read status = %d, want 0", reply.Status)
	}

	// 单帧放不下：只回前 fragSize 字节并置 0x06。
	srv.SetFragmentSize(2)
	req, _ = enipcodec.BuildReadTag("DINT_ARRAY", 4)
	reply, _ = c.cip(req)
	if reply.Status != 0x06 {
		t.Fatalf("fragmented read status = %d, want 0x06", reply.Status)
	}
	if len(reply.Data) != 2+2 {
		t.Fatalf("partial payload len = %d, want type(2)+data(2)", len(reply.Data))
	}
}

// Read Tag Fragmented（0x52）全分支。
func TestReadTagFragmented(t *testing.T) {
	srv := newTestServer(t)
	c := dialRaw(t, srv)
	c.register()

	req, _ := enipcodec.BuildReadTagFrag("DINT_ARRAY", 4, 0)
	reply, _ := c.cip(req)
	typ, data, more, err := enipcodec.ParseReadTagFragReply(reply)
	if err != nil {
		t.Fatalf("fragment reply: %v", err)
	}
	if typ != enipcodec.TypeDINT || more || len(data) != 16 {
		t.Fatalf("full fragment = %02X more=%v len=%d", typ, more, len(data))
	}

	// 调小帧后，从偏移 0 读回前 2 字节并置 0x06；末片回 0x00。
	srv.SetFragmentSize(2)
	req, _ = enipcodec.BuildReadTagFrag("DINT_ARRAY", 4, 0)
	reply, _ = c.cip(req)
	if reply.Status != 0x06 {
		t.Fatalf("first partial status = %d, want 0x06", reply.Status)
	}
	req, _ = enipcodec.BuildReadTagFrag("DINT_ARRAY", 4, 14)
	reply, _ = c.cip(req)
	if reply.Status != 0 {
		t.Fatalf("final partial status = %d, want 0", reply.Status)
	}

	path, _ := enipcodec.SymbolicPath("DINT_TAG")
	cases := []struct {
		name   string
		req    []byte
		status byte
	}{
		{"short data", mustReq(t, enipcodec.ServiceReadFrag, path, []byte{1, 0, 0}), 0x03},
		{"zero count", mustReq(t, enipcodec.ServiceReadFrag, path, make([]byte, 6)), 0x03},
		{"unknown tag", mustFrag(t, "GHOST", 1, 0), 0x05},
		{"too many elements", mustFrag(t, "DINT_TAG", 2, 0), 0x15},
		{"string count != 1", mustFrag(t, "STRING_TAG", 2, 0), 0x15},
		{"offset past end", mustFrag(t, "DINT_TAG", 1, 100), 0x03},
		{"non symbolic path", mustReq(t, enipcodec.ServiceReadFrag, mustLogical(t), make([]byte, 6)), 0x04},
	}
	for _, tc := range cases {
		if got, _ := c.cip(tc.req); got.Status != tc.status {
			t.Fatalf("%s: status = %d, want %d", tc.name, got.Status, tc.status)
		}
	}

	// 类型宽度为 0 的坏标签（人为注入）→ 0x03，不能拿 size=0 去切片。
	srv.mu.Lock()
	srv.tags["struct"] = &tag{typ: enipcodec.TypeStruct, count: 1, data: []byte{0, 0}}
	srv.mu.Unlock()
	if got, _ := c.cip(mustFrag(t, "struct", 1, 0)); got.Status != 0x03 {
		t.Fatalf("zero-width tag status = %d, want 0x03", got.Status)
	}
}

// Write Tag Fragmented（0x53）全分支。
func TestWriteTagFragmented(t *testing.T) {
	srv := newTestServer(t)
	c := dialRaw(t, srv)
	c.register()

	// 一次写满 4 个 DINT，末片回 0x00。
	full := make([]byte, 16)
	for i := 0; i < 4; i++ {
		binary.LittleEndian.PutUint32(full[i*4:], uint32(100+i))
	}
	req, _ := enipcodec.BuildWriteTagFrag("DINT_ARRAY", enipcodec.TypeDINT, 4, 0, full)
	if reply, _ := c.cip(req); reply.Status != 0 {
		t.Fatalf("full write status = %d", reply.Status)
	}
	if _, _, data, _ := srv.Tag("DINT_ARRAY"); binary.LittleEndian.Uint32(data[12:]) != 103 {
		t.Fatalf("array tail = % x", data)
	}

	// 分两片写：前 2 字节回 0x06，后 14 字节回 0x00。
	req, _ = enipcodec.BuildWriteTagFrag("DINT_ARRAY", enipcodec.TypeDINT, 4, 0, full[:2])
	if reply, _ := c.cip(req); reply.Status != 0x06 {
		t.Fatalf("first write fragment status = %d, want 0x06", reply.Status)
	}
	req, _ = enipcodec.BuildWriteTagFrag("DINT_ARRAY", enipcodec.TypeDINT, 4, 2, full[2:])
	if reply, _ := c.cip(req); reply.Status != 0 {
		t.Fatalf("last write fragment status = %d, want 0", reply.Status)
	}

	// STRING 分片写必须 count=1 且整段放得下。
	str, _ := enipcodec.EncodeString("HI", 82)
	req, _ = enipcodec.BuildWriteTagFrag("STRING_TAG", enipcodec.TypeSTRING, 1, 0, str)
	if reply, _ := c.cip(req); reply.Status != 0 {
		t.Fatalf("string write status = %d", reply.Status)
	}
	if _, _, raw, _ := srv.Tag("STRING_TAG"); mustDecode(t, raw) != "HI" {
		t.Fatalf("string = %q", raw)
	}

	path, _ := enipcodec.SymbolicPath("DINT_TAG")
	manualCountZero := []byte{enipcodec.TypeDINT, 0, 0, 0, 0, 0, 0, 0, 0xAA}
	cases := []struct {
		name   string
		req    []byte
		status byte
	}{
		{"short data", mustReq(t, enipcodec.ServiceWriteFrag, path, []byte{1, 2, 3}), 0x03},
		{"zero count", mustReq(t, enipcodec.ServiceWriteFrag, path, manualCountZero), 0x03},
		{"empty payload", mustReq(t, enipcodec.ServiceWriteFrag, path, []byte{enipcodec.TypeDINT, 0, 1, 0, 0, 0, 0, 0}), 0x03},
		{"unknown tag", mustWriteFrag(t, "GHOST", enipcodec.TypeDINT, 1, 0, []byte{1, 2, 3, 4}), 0x05},
		{"type mismatch", mustWriteFrag(t, "DINT_TAG", enipcodec.TypeREAL, 1, 0, make([]byte, 4)), 0x03},
		{"string count != 1", mustWriteFrag(t, "STRING_TAG", enipcodec.TypeSTRING, 2, 0, make([]byte, 8)), 0x15},
		{"too many elements", mustWriteFrag(t, "DINT_TAG", enipcodec.TypeDINT, 2, 0, make([]byte, 8)), 0x15},
		{"offset overrun", mustWriteFrag(t, "DINT_TAG", enipcodec.TypeDINT, 1, 2, make([]byte, 4)), 0x13},
		{"non symbolic path", mustReq(t, enipcodec.ServiceWriteFrag, mustLogical(t), make([]byte, 8)), 0x04},
	}
	for _, tc := range cases {
		if got, _ := c.cip(tc.req); got.Status != tc.status {
			t.Fatalf("%s: status = %d, want %d", tc.name, got.Status, tc.status)
		}
	}
}

// Forward Open / SendUnitData / Forward Close 的完整生命周期，以及未知连接、
// 已关闭连接、短报文等错误分支。
func TestConnectedLifecycle(t *testing.T) {
	srv := newTestServer(t)
	c := dialRaw(t, srv)
	c.register()

	// 首次 Open：OT/TO 都为 0，由从站分配两个连接 ID。
	fo := c.forwardOpen(defaultOpen(enipcodec.ForwardOpen{
		SerialNumber: 0x1234, VendorID: 0x5678, OriginatorSerial: 0x9ABCDEF0,
	}))
	if fo.OTConnectionID == 0 || fo.TOConnectionID == 0 {
		t.Fatalf("assigned ids = %08X/%08X", fo.OTConnectionID, fo.TOConnectionID)
	}

	// 已连接通道上读标签。
	req, _ := enipcodec.BuildReadTag("DINT_TAG", 1)
	reply, h := c.unitCIP(fo.OTConnectionID, 1, req)
	if h.Status != 0 || reply.Status != 0 {
		t.Fatalf("unit read status = %d/%d", h.Status, reply.Status)
	}
	typ, data, err := enipcodec.ParseReadTagReply(reply)
	if err != nil || typ != enipcodec.TypeDINT || binary.LittleEndian.Uint32(data) != 1234 {
		t.Fatalf("unit read = %02X/% x/%v", typ, data, err)
	}

	// 未知连接 → CIP 0x07（connection lost），且能携带服务码回显。
	reply, _ = c.unitCIP(0xDEADBEEF, 1, req)
	if reply.Status != 0x07 {
		t.Fatalf("unknown connection status = %02X, want 0x07", reply.Status)
	}
	// 连服务码都解析不出来时也要回 0x07，不能崩。
	reply, _ = c.unitCIP(0xDEADBEEF, 1, []byte{0x4C})
	if reply.Status != 0x07 {
		t.Fatalf("garbled cip on unknown connection status = %02X, want 0x07", reply.Status)
	}

	// 第二次 Open：OT 非 0（保留请求值），TO=0xFFFFFFFF（要求从站分配）。
	path, _ := enipcodec.MessageRouterPath()
	fo2 := c.forwardOpen(enipcodec.ForwardOpen{
		OTConnectionID: 0x11112222, TOConnectionID: 0xFFFFFFFF,
		SerialNumber: 0x2222, VendorID: 0x3333, OriginatorSerial: 0x44445555,
		ConnectionSize: 500, ConnectionPath: path,
	})
	if fo2.OTConnectionID != 0x11112222 {
		t.Fatalf("explicit OT id overwritten: %08X", fo2.OTConnectionID)
	}
	if fo2.TOConnectionID == 0 || fo2.TOConnectionID == 0xFFFFFFFF {
		t.Fatalf("TO id not assigned: %08X", fo2.TOConnectionID)
	}

	// Large Forward Open 走同一个处理函数。
	fo3 := c.forwardOpen(defaultOpen(enipcodec.ForwardOpen{
		Extended: true, ConnectionSize: 4000,
		SerialNumber: 0x3333, VendorID: 0x4444, OriginatorSerial: 0x55556666,
	}))
	if fo3.OTConnectionID == 0 {
		t.Fatal("large forward open produced no connection id")
	}

	// Forward Close 用同一序列号，关掉第一条连接。
	closeReq, _ := enipcodec.BuildForwardClose(0, 0, 0x1234, 0x5678, 0x9ABCDEF0)
	if reply, _ := c.cip(closeReq); reply.Status != 0 {
		t.Fatalf("forward close status = %d", reply.Status)
	}
	if reply, _ := c.unitCIP(fo.OTConnectionID, 2, req); reply.Status != 0x07 {
		t.Fatalf("closed connection status = %02X, want 0x07", reply.Status)
	}

	// 短报文：Forward Open < 36 字节、Forward Close < 10 字节都回 0x03。
	cm, _ := enipcodec.ConnectionManagerPath()
	if reply, _ := c.cip(mustReq(t, enipcodec.ServiceForwardOpen, cm, make([]byte, 35))); reply.Status != 0x03 {
		t.Fatalf("short forward open status = %d, want 0x03", reply.Status)
	}
	if reply, _ := c.cip(mustReq(t, enipcodec.ServiceForwardClose, cm, make([]byte, 9))); reply.Status != 0x03 {
		t.Fatalf("short forward close status = %d, want 0x03", reply.Status)
	}
}

// 封装层与会话错误：坏注册体、坏 CPF、无会话、未知功能码。
func TestEncapsulationErrorBranches(t *testing.T) {
	srv := newTestServer(t)
	c := dialRaw(t, srv)

	// 注册体不足 4 字节 → 0x69。
	if h, _ := c.send(enipcodec.CmdRegisterSession, 0, []byte{1}); h.Status != 0x69 {
		t.Fatalf("short register status = %d, want 0x69", h.Status)
	}

	// 未注册会话发 SendUnitData → 0x64。
	payload, _ := enipcodec.BuildSendUnitData(1, 1, []byte{0x4C})
	if h, _ := c.send(enipcodec.CmdSendUnitData, 0xDEAD, payload); h.Status != 0x64 {
		t.Fatalf("no-session unit data status = %d, want 0x64", h.Status)
	}

	c.register()

	// 坏 CPF 体 → 0x03（RRData / UnitData 各一条）。
	if h, _ := c.send(enipcodec.CmdSendRRData, c.sid, []byte{1, 2, 3}); h.Status != 0x03 {
		t.Fatalf("bad RRData body status = %d, want 0x03", h.Status)
	}
	if h, _ := c.send(enipcodec.CmdSendUnitData, c.sid, []byte{1, 2, 3}); h.Status != 0x03 {
		t.Fatalf("bad unit body status = %d, want 0x03", h.Status)
	}

	// CIP 请求本身截断（< 2 字节）→ dispatch 回 0x03。
	rrdata, _ := enipcodec.BuildSendRRData([]byte{0x4C})
	if h, _ := c.send(enipcodec.CmdSendRRData, c.sid, rrdata); h.Status != 0 {
		t.Fatalf("truncated cip encapsulation status = %d", h.Status)
	}
	// 重新解析上一步的应答，确认 CIP 状态是 0x03。
	payload2, _ := enipcodec.BuildSendRRData([]byte{0x4C})
	h, body := c.send(enipcodec.CmdSendRRData, c.sid, payload2)
	if h.Status != 0 {
		t.Fatalf("status = %d", h.Status)
	}
	raw, _ := enipcodec.ParseSendRRData(body)
	if reply, err := enipcodec.ParseReply(raw); err != nil || reply.Status != 0x03 {
		t.Fatalf("truncated cip reply = %+v/%v", reply, err)
	}
}

// 单条 CIP 应答大到超过封装上限时，RRData 与 UnitData 两个构造点都要回 0x03，
// 而不是写出一个长度字段溢出的畸形帧。
func TestOversizedReplyRejected(t *testing.T) {
	srv := newTestServer(t)
	srv.SetFragmentSize(200000)
	if err := srv.SetArray("BIG", make([]int32, 30000)); err != nil {
		t.Fatalf("SetArray: %v", err)
	}
	c := dialRaw(t, srv)
	c.register()

	req, _ := enipcodec.BuildReadTag("BIG", 30000)
	rrdata, _ := enipcodec.BuildSendRRData(req)
	if h, _ := c.send(enipcodec.CmdSendRRData, c.sid, rrdata); h.Status != 0x03 {
		t.Fatalf("oversized RRData reply status = %d, want 0x03", h.Status)
	}

	// 先开连接，再在已连接通道上取同样的大应答。
	fo := c.forwardOpen(defaultOpen(enipcodec.ForwardOpen{SerialNumber: 1, VendorID: 1}))
	payload, _ := enipcodec.BuildSendUnitData(fo.OTConnectionID, 1, req)
	if h, _ := c.send(enipcodec.CmdSendUnitData, c.sid, payload); h.Status != 0x03 {
		t.Fatalf("oversized UnitData reply status = %d, want 0x03", h.Status)
	}
}

// Multiple Service Packet 的每一项格式校验。
func TestMultipleValidation(t *testing.T) {
	srv := newTestServer(t)
	c := dialRaw(t, srv)
	c.register()

	cases := []struct {
		name   string
		data   []byte
		status byte
	}{
		{"short", []byte{1}, 0x03},
		{"zero count", []byte{0, 0}, 0x03},
		{"too many", []byte{33, 0}, 0x03},
		{"truncated table", []byte{2, 0, 0, 0}, 0x03},
		{"offset before table", []byte{1, 0, 2, 0}, 0x03},
		{"non monotonic", []byte{2, 0, 8, 0, 6, 0, 0, 0}, 0x03},
	}
	for _, tc := range cases {
		req := mustReq(t, enipcodec.ServiceMultiple, mustLogical(t), tc.data)
		if got, _ := c.cip(req); got.Status != tc.status {
			t.Fatalf("%s: status = %d, want %d", tc.name, got.Status, tc.status)
		}
	}
}

// mustPacket / mustReply 的构造失败分支：长度或对齐不合法时返回 nil，
// 调用方据此回错误状态，而不是用半截缓冲。
func TestHelperBuildFailures(t *testing.T) {
	if b := mustPacket(enipcodec.CmdSendRRData, 0, 0, [8]byte{}, make([]byte, enipcodec.MaxPayload+1)); b != nil {
		t.Fatalf("mustPacket accepted an oversized payload: %d bytes", len(b))
	}
	if b := mustPacket(enipcodec.CmdSendRRData, 0, 0, [8]byte{}, []byte{1}); b == nil {
		t.Fatal("mustPacket rejected a valid payload")
	}
	if b := mustReply(0x01, 0, []byte{1}, nil); b != nil {
		t.Fatalf("mustReply accepted odd additional status: % x", b)
	}
	if b := mustReply(0x01, 0, []byte{1, 2}, nil); b == nil {
		t.Fatal("mustReply rejected aligned additional status")
	}
}

// writeTag 的路径/数据/标签/类型错误分支。
func TestWriteTagErrorBranches(t *testing.T) {
	srv := newTestServer(t)
	c := dialRaw(t, srv)
	c.register()

	path, _ := enipcodec.SymbolicPath("DINT_TAG")
	data := make([]byte, 4)
	cases := []struct {
		name   string
		req    []byte
		status byte
	}{
		{"non symbolic path", mustReq(t, enipcodec.ServiceWriteTag, mustLogical(t), data), 0x04},
		{"short header", mustReq(t, enipcodec.ServiceWriteTag, path, []byte{0xC4, 0}), 0x03},
		{"zero count", mustReq(t, enipcodec.ServiceWriteTag, path, []byte{0xC4, 0, 0, 0, 0, 0, 0, 0}), 0x03},
		{"unknown tag", mustWriteTag(t, "GHOST", enipcodec.TypeDINT, 1, data), 0x05},
	}
	for _, tc := range cases {
		if got, _ := c.cip(tc.req); got.Status != tc.status {
			t.Fatalf("%s: status = %d, want %d", tc.name, got.Status, tc.status)
		}
	}

	// STRING 数据不足 4 字节（长度头都不全）→ 0x13。
	if got, _ := c.cip(mustWriteTag(t, "STRING_TAG", enipcodec.TypeSTRING, 1, []byte{1, 2})); got.Status != 0x13 {
		t.Fatalf("short string write status = %d, want 0x13", got.Status)
	}
}

// handle 的报文读取错误：先读满 24 字节头并声称有 8 字节体，随即断开；
// 从站的 io.ReadFull(body) 失败后要安静退出，不能卡死或 panic。
func TestHandleDropsOnTruncatedBody(t *testing.T) {
	srv := newTestServer(t)
	c := dialRaw(t, srv)
	head := enipcodec.BuildHeader(enipcodec.Header{Command: enipcodec.CmdSendRRData, Length: 8})
	if _, err := c.conn.Write(head); err != nil {
		t.Fatal(err)
	}
	_ = c.conn.Close()
	// 给处理协程时间跑完退出路径；连接已断，不会再有可读数据。
	time.Sleep(100 * time.Millisecond)
}

// 客户端用 SO_LINGER=0 关闭会发 RST，从站对这条已断连接写应答必须失败并退出。
func TestHandleWriteError(t *testing.T) {
	srv := newTestServer(t)
	c := dialRaw(t, srv)
	// 注册一次以确认链路正常。
	c.register()

	req, _ := enipcodec.BuildReadTag("DINT_TAG", 1)
	payload, _ := enipcodec.BuildSendRRData(req)
	pkt, _ := enipcodec.BuildPacket(enipcodec.CmdSendRRData, c.sid, 0, [8]byte{}, payload)
	if _, err := c.conn.Write(pkt); err != nil {
		t.Fatal(err)
	}
	if tc, ok := c.conn.(*net.TCPConn); ok {
		_ = tc.SetLinger(0)
	}
	_ = c.conn.Close()
	time.Sleep(100 * time.Millisecond)
}

func mustWriteTag(t *testing.T, tag string, typ byte, count uint16, data []byte) []byte {
	t.Helper()
	b, err := enipcodec.BuildWriteTag(tag, typ, count, data)
	if err != nil {
		t.Fatalf("BuildWriteTag: %v", err)
	}
	return b
}

// ---------------------------------------------------------
// 构造辅助
// ---------------------------------------------------------

func mustReq(t *testing.T, service byte, path, data []byte) []byte {
	t.Helper()
	b, err := enipcodec.BuildRequest(service, path, data)
	if err != nil {
		t.Fatalf("BuildRequest: %v", err)
	}
	return b
}

func mustFrag(t *testing.T, tag string, count uint16, offset uint32) []byte {
	t.Helper()
	b, err := enipcodec.BuildReadTagFrag(tag, count, offset)
	if err != nil {
		t.Fatalf("BuildReadTagFrag: %v", err)
	}
	return b
}

func mustWriteFrag(t *testing.T, tag string, typ byte, count uint16, offset uint32, data []byte) []byte {
	t.Helper()
	b, err := enipcodec.BuildWriteTagFrag(tag, typ, count, offset, data)
	if err != nil {
		t.Fatalf("BuildWriteTagFrag: %v", err)
	}
	return b
}

func mustLogical(t *testing.T) []byte {
	t.Helper()
	p, err := enipcodec.MessageRouterPath()
	if err != nil {
		t.Fatalf("MessageRouterPath: %v", err)
	}
	return p
}

func mustDecode(t *testing.T, b []byte) string {
	t.Helper()
	s, err := enipcodec.DecodeString(b)
	if err != nil {
		t.Fatalf("DecodeString: %v", err)
	}
	return s
}
