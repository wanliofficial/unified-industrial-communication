package modbus

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"uic/internal/model"
)

// 这两个测试钉住 TCP 从站 serve() 的 MBAP 分帧长度校验：
//
//	if length < 2 || length > 254 { return }
//
// 它是入站长度上界控制，但**此前没有任何测试**：去掉上界或把下界改松都不会
// 被发现。两条边界各自防一件不同的坏事：
//
//   - 上界（>254）：对端在 MBAP 里声称一段远超 PDU 上限的长度、却不发正文时，
//     服务端会在 io.ReadFull(pdu) 里一直等到 idle 读超时（默认 5 分钟）才断开，
//     白白占住一个 MaxClients 名额。声称 65535 即可让每条这样的畸形连接拖住
//     一个槽位直到超时——单客户端用少量连接即可耗尽连接槽（连接放大 DoS）。
//   - 下界（<2）：length=1 会让 pdu 为空，respond() 随即取 pdu[0] 构造异常响应，
//     越界 panic。虽有 per-connection recover 兜住（只丢这条连接、badFrames++），
//     但「干净的协议拒绝」退化成「触发一次 panic」，是不该被默许的。
//
// 两条断言都被设计成对变异可判定：上界用「及时 EOF vs 客户端读超时」区分，下界
// 用「badFrames 保持 0 vs 被 +1」区分。

// mbapHead 造一个 7 字节 MBAP 头（不含 PDU）。
func mbapHead(tx uint16, length uint16, unit byte) []byte {
	h := make([]byte, 7)
	binary.BigEndian.PutUint16(h[0:2], tx)
	binary.BigEndian.PutUint16(h[2:4], 0) // protocol id = 0
	binary.BigEndian.PutUint16(h[4:6], length)
	h[6] = unit
	return h
}

// TestServeRejectsOversizedMBAPLength 钉住上界：声称 length>254 且不发正文时，
// 服务端必须立刻关连接，而不是傻等正文直到 idle 超时白占名额。
func TestServeRejectsOversizedMBAPLength(t *testing.T) {
	points := map[string]model.Point{"plc/a": pt(model.TypeUint16, 1, false)}
	src := &fakeSource{samples: map[string]model.Sample{
		"plc/a": goodSample("plc", "a", model.NumValue(model.TypeUint16, 1)),
	}}
	s := newServer(t, model.Slave{ID: "s", MaxConnections: 2, Units: []model.SlaveUnit{{
		UnitID:   1,
		Mappings: []model.SlaveMapping{{Point: "plc/a", Area: model.MappingHolding, Offset: 0}},
	}}}, points, src, &fakeWriter{})

	c, err := net.DialTimeout("tcp", s.Addr(), time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()

	// 声称 length=300（>254），只发 7 字节头、绝不发正文。
	if _, err := c.Write(mbapHead(1, 300, 1)); err != nil {
		t.Fatalf("write head: %v", err)
	}

	// 客户端读截止 2s：远小于服务端 idle（默认 5min）。上界生效时服务端立即关
	// 连接，这里读到 EOF；若上界被去掉，服务端会阻塞在 ReadFull(299 字节) 直到
	// idle 超时，客户端读先超时（deadline exceeded），断言失败。
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(c, make([]byte, 16)); !errors.Is(err, io.EOF) {
		t.Fatalf("oversized MBAP length must close the connection promptly; "+
			"got err=%v (want io.EOF — server likely blocked reading a bogus-length body)", err)
	}
}

// TestServeRejectsEmptyMBAPPDUWithoutPanic 钉住下界：length=1 会切出空 PDU，
// 必须被干净地拒绝，而不是退化成 respond() 里 pdu[0] 的越界 panic（那会让
// badFrames++）。
func TestServeRejectsEmptyMBAPPDUWithoutPanic(t *testing.T) {
	points := map[string]model.Point{"plc/a": pt(model.TypeUint16, 1, false)}
	src := &fakeSource{samples: map[string]model.Sample{
		"plc/a": goodSample("plc", "a", model.NumValue(model.TypeUint16, 1)),
	}}
	s := newServer(t, model.Slave{ID: "s", MaxConnections: 2, Units: []model.SlaveUnit{{
		UnitID:   1,
		Mappings: []model.SlaveMapping{{Point: "plc/a", Area: model.MappingHolding, Offset: 0}},
	}}}, points, src, &fakeWriter{})

	c, err := net.DialTimeout("tcp", s.Addr(), time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()

	// length=1 → PDU 长度 0（空 PDU）。
	if _, err := c.Write(mbapHead(2, 1, 1)); err != nil {
		t.Fatalf("write head: %v", err)
	}
	// 等服务端把这条连接关掉（读到 EOF/关闭），确保它已处理过头。
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.ReadFull(c, make([]byte, 16))

	if bad := s.Stats().BadFrames; bad != 0 {
		t.Fatalf("length=1 (empty PDU) must be rejected cleanly; "+
			"BadFrames=%d (the empty-PDU panic path was reached)", bad)
	}
}
