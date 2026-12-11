package enip

import (
	"context"
	"testing"
	"time"

	"uic/internal/codec/enip"
	"uic/internal/driver"
	"uic/internal/model"
	enipsim "uic/internal/sim/enip"
)

var _ = enipsim.NewServer

// TestSequenceMismatchMarksPointBad 锁定 A2 序号校验契约：
// SendUnitData 回显序号与请求不符时，该点位标 Bad（点级协议错），
// 不熔断、同轮其它正常点位仍可读。
func TestSequenceMismatchMarksPointBad(t *testing.T) {
	srv := newSim(t)
	srv.SetCorruptSeq(true)
	srv.SetFragmentSize(8) // 逼出分片 → Class 3 → SendUnitData

	c := openSim(t, srv)
	raw := driver.PointRef{
		ID: "raw", DataType: model.TypeBytes,
		Address: model.Address{Kind: model.AddressRegister, Area: "DINT_ARRAY", Length: 16, Bit: -1},
	}
	good := ref("dint", "DINT_TAG", model.TypeInt32)
	// 序号错配只标坏分片点：整轮 err == nil（有成功点），dint 仍 Good。
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{raw, good}}})
	if err != nil {
		t.Fatalf("read with one bad point should not fail whole round: %v", err)
	}
	if len(samples) != 2 {
		t.Fatalf("expected 2 samples, got %d", len(samples))
	}
	byID := map[string]driver.RawSample{}
	for _, s := range samples {
		byID[s.PointID] = s
	}
	if byID["raw"].Quality != model.QualityBad {
		t.Fatalf("corrupt-seq point should be Bad, got %q", byID["raw"].Quality)
	}
	if byID["dint"].Quality != model.QualityGood {
		t.Fatalf("unrelated point should stay Good, got %q", byID["dint"].Quality)
	}

	// 关闭 corrupt 后恢复 Good（证明不是链路被熔断）。
	srv.SetCorruptSeq(false)
	samples, err = c.Read(context.Background(), []driver.ReadSpan{{ID: "s2", Points: []driver.PointRef{raw}}})
	if err != nil || len(samples) != 1 || samples[0].Quality != model.QualityGood {
		t.Fatalf("read after fixing seq: err=%v samples=%+v", err, samples)
	}
}

// deadlineScript 给 scriptStream 加上 DeadlineSetter，使 drainPending 生效。
// Write 之后才把 replyAfterWrite 帧追加进流——模拟真实 TCP：正确应答是
// 请求发出后才到达，因此写之前的排空只能看到滞留帧。
type deadlineScript struct {
	scriptStream
	deadlines int
	writes    int
	// replyAfterWriteN：第几次 Write 之后把应答帧追加进流。
	replyAfterWriteN int
	replyAfterWrite  []byte
}

func (s *deadlineScript) SetDeadline(time.Time) error { s.deadlines++; return nil }

// ReadFull 模拟 TCP：能读多少读多少（最多 n），帧读完就进下一帧；
// 没有数据才返回错误。这样 drainPending 的 ReadFull(512) 能消费掉滞留帧。
func (s *deadlineScript) ReadFull(n int) ([]byte, error) {
	if s.idx >= len(s.frames) {
		return nil, errScript
	}
	frame := s.frames[s.idx]
	cur := s.pos[s.idx]
	avail := len(frame) - cur
	if avail <= 0 {
		s.idx++
		return nil, errScript
	}
	if n > avail {
		n = avail
	}
	out := frame[cur : cur+n]
	s.pos[s.idx] = cur + n
	if s.pos[s.idx] >= len(frame) {
		s.idx++
	}
	return out, nil
}

func (s *deadlineScript) Write(p []byte) error {
	if err := s.scriptStream.Write(p); err != nil {
		return err
	}
	s.writes++
	if s.replyAfterWrite != nil && s.writes == s.replyAfterWriteN {
		s.add(s.replyAfterWrite)
		s.replyAfterWrite = nil
	}
	return nil
}

// ctxReply 生成一条带指定 Sender Context 的 SendRRData 应答帧。
func ctxReply(session uint32, ctx [8]byte, service, status byte, data []byte) []byte {
	reply, err := enip.BuildReply(service, status, nil, data)
	if err != nil {
		panic(err)
	}
	payload, err := enip.BuildSendRRData(reply)
	if err != nil {
		panic(err)
	}
	return packet(enip.CmdSendRRData, session, 0, ctx, payload)
}

// TestStaleResponseDrainedBeforeWrite 锁定 A2 发前排空契约：
// 一条 context 不匹配的应答让 roundTrip 置 stale；下一次 roundTrip 写之前
// 应先排空滞留帧，再读到写后才到达的正确应答。若去掉 drainPending，滞留帧
// 会被当成下一次的应答头而再次错位。
func TestStaleResponseDrainedBeforeWrite(t *testing.T) {
	wantCtx := [8]byte{1, 2, 3, 4, 5, 6, 7, 8}
	wrongCtx := [8]byte{9, 9, 9, 9, 9, 9, 9, 9}
	good := ctxReply(1, wantCtx, enip.ServiceReadTag, 0, []byte{0xC4, 0x00, 0x01, 0x00, 0x00, 0x00})

	// 帧1：context 不匹配（触发 stale）；帧2：滞留帧（写前被排空）；
	// 正确应答由 Write 后置入（replyAfterWrite）。
	s := &deadlineScript{replyAfterWrite: good, replyAfterWriteN: 2}
	s.add(ctxReply(1, wrongCtx, enip.ServiceReadTag, 0, nil))
	s.add(ctxReply(1, wrongCtx, enip.ServiceReadTag, 0, nil))

	cc := &conn{stream: s, cfg: driver.OpenConfig{Channel: testChannel("mem"), Device: model.Device{ID: "plc"}}, session: 1, msp: true}
	pkt, err := enip.BuildPacket(enip.CmdSendRRData, 1, 0, wantCtx, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 第一次：错位 → stale=true。
	_, _, err = cc.roundTrip(context.Background(), enip.CmdSendRRData, wantCtx, pkt)
	if err == nil {
		t.Fatal("expected mismatch error on first roundTrip")
	}
	if !cc.stale {
		t.Fatal("expected stale flag set after mismatch")
	}

	// 第二次：写之前应排空滞留帧，然后读到写后才到达的正确应答。
	_, body, err := cc.roundTrip(context.Background(), enip.CmdSendRRData, wantCtx, pkt)
	if err != nil {
		t.Fatalf("second roundTrip after drain: %v", err)
	}
	if len(body) == 0 {
		t.Fatal("expected non-empty body from correct reply")
	}
	if cc.stale {
		t.Fatal("expected stale cleared after correct reply")
	}
	if s.deadlines == 0 {
		t.Fatal("expected drainPending to set a short deadline")
	}
}
