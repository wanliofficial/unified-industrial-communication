package iec101

import (
	"bytes"
	"os"
	"testing"
)

// sliceStream 是一个「字节都已在缓冲里」的假字节流：ReadFull 从这里按需取，
// 取不够就返回 os.ErrDeadlineExceeded（模拟总线静默）。它记录被读走的字节数，
// 用来断言分帧器不会越界读取。
type sliceStream struct {
	buf []byte
	n   int
}

func (s *sliceStream) Write([]byte) error { return nil }
func (s *sliceStream) Close() error       { return nil }

func (s *sliceStream) ReadFull(n int) ([]byte, error) {
	if n <= 0 || s.n+n > len(s.buf) {
		return nil, os.ErrDeadlineExceeded
	}
	out := make([]byte, n)
	copy(out, s.buf[s.n:s.n+n])
	s.n += n
	return out, nil
}

// Reader 是驱动与内置从站共用的收帧层，解析的是串行总线上的不可信字节。
// 这层此前**完全没有测试**：噪声如何跳过、坏帧之后如何回到同步、连续两帧
// 是否各取一次、可变帧如何跨多次读组装——都只能靠现场偶发故障来发现。
// 本文件钉住这些行为，并用变异体验证（清空全缓冲区代替「前进一字节」会
// 把紧随坏帧的好帧一起吞掉）。

// TestReaderSkipsNoiseAndBadFrameBeforeValidFrame：起始标识之前的噪声、
// 以及一条校验和对不上的坏帧，都必须被逐个跳过，最终仍能取到后面那条好帧。
//
// 这条钉住的是「坏帧只前进一字节、不清空整段缓冲」：总线上一条坏帧后面
// 紧跟的往往就是好数据，整段丢弃会让这一轮采集全空。
func TestReaderSkipsNoiseAndBadFrameBeforeValidFrame(t *testing.T) {
	good, err := BuildFixed(Control{Func: FCLinkStatus}, 1, 1)
	if err != nil {
		t.Fatalf("BuildFixed: %v", err)
	}

	// 造一条结构相同但校验和错的坏帧（改 CS 字节且保证不落在起始标识上）。
	bad := append([]byte(nil), good...)
	bad[len(bad)-2] = 0x00
	if good[len(good)-2] == 0x00 {
		bad[len(bad)-2] = 0x01
	}

	var in []byte
	in = append(in, 0x00, 0xFF) // 起始标识之前的噪声
	in = append(in, bad...)
	in = append(in, good...)

	// 把这整段直接预置进 Reader 缓冲区：这正是「上一次 Next 留下的残余 + 本次
	// 收到的字节」的形态，也让「坏帧与好帧同时在缓冲里」这一条件确定成立——
	// 若处理坏帧时清空整段缓冲（而不是只前进一字节），紧随其后的好帧会被
	// 一起吞掉，本用例随即失败。
	r := &Reader{st: &sliceStream{}, buf: in, addrSize: 1, maxFrame: MaxLen}
	fr, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if fr.Kind != KindFixed || fr.Ctrl.Func != FCLinkStatus {
		t.Fatalf("frame = %+v, want fixed frame with fc=%d", fr, FCLinkStatus)
	}
	if fr.LinkAddr != 1 {
		t.Fatalf("LinkAddr = %d, want 1", fr.LinkAddr)
	}
	if got := r.Buffered(); got != 0 {
		t.Fatalf("Buffered = %d, want 0 (the good frame should have consumed everything)", got)
	}
}

// TestReaderReturnsConsecutiveFrames：缓冲区里叠了两帧，两次 Next 必须各返回
// 一帧且顺序正确，取完后缓冲清空。钉住「成功分支必须 r.buf = r.buf[Consumed:]」：
// 少这步，第二次 Next 会把第一帧再返回一遍（主站就会把同一条应答当两次）。
func TestReaderReturnsConsecutiveFrames(t *testing.T) {
	f1, err := BuildFixed(Control{Func: FCResetLink}, 1, 1)
	if err != nil {
		t.Fatalf("BuildFixed f1: %v", err)
	}
	f2, err := BuildFixed(Control{Func: FCRequestLinkStatus}, 1, 1)
	if err != nil {
		t.Fatalf("BuildFixed f2: %v", err)
	}
	in := append(append([]byte(nil), f1...), f2...)

	r := NewReader(&sliceStream{buf: in}, 1)
	a, err := r.Next()
	if err != nil {
		t.Fatalf("Next #1: %v", err)
	}
	b, err := r.Next()
	if err != nil {
		t.Fatalf("Next #2: %v", err)
	}
	if a.Ctrl.Func != FCResetLink {
		t.Fatalf("first frame func = %d, want %d", a.Ctrl.Func, FCResetLink)
	}
	if b.Ctrl.Func != FCRequestLinkStatus {
		t.Fatalf("second frame func = %d, want %d", b.Ctrl.Func, FCRequestLinkStatus)
	}
	if got := r.Buffered(); got != 0 {
		t.Fatalf("Buffered = %d, want 0", got)
	}
}

// TestReaderAssemblesVariableFrameAcrossReads：可变帧的长度由 L 字段决定，
// 分帧器要先读 2 字节拿到 L、再一次读满剩余部分。断言取到的可变帧 Payload
// 与建帧时的 ASDU 完全一致、地址宽度保留。
func TestReaderAssemblesVariableFrameAcrossReads(t *testing.T) {
	asdu := []byte{0x01, 0x02, 0x03, 0x04}
	frame, err := BuildVariable(Control{Func: FCUserData}, 1, 1, asdu)
	if err != nil {
		t.Fatalf("BuildVariable: %v", err)
	}
	r := NewReader(&sliceStream{buf: frame}, 1)
	fr, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if fr.Kind != KindVariable {
		t.Fatalf("Kind = %v, want variable", fr.Kind)
	}
	if !bytes.Equal(fr.Payload, asdu) {
		t.Fatalf("Payload = % x, want % x", fr.Payload, asdu)
	}
	if fr.LinkAddrSize != 1 || fr.LinkAddr != 1 {
		t.Fatalf("addr = %d (size %d), want 1 (size 1)", fr.LinkAddr, fr.LinkAddrSize)
	}
	if got := r.Buffered(); got != 0 {
		t.Fatalf("Buffered = %d, want 0", got)
	}
}

// TestReaderVariableFrameLengthStaysWithinMaxLen：L 字段是单字节（<=255），
// 整帧因此不可能超过 MaxLen(261)。断言一个「L 报满 255」的可变帧长度落在
// MaxLen 之内——这条把「L 只计控制域+地址+ASDU、整帧 = L+6」的换算钉死，
// 防止有人把上限算成 255 而把满载的合法帧判成非法（现场表现为偶发丢最后一条）。
func TestReaderVariableFrameLengthStaysWithinMaxLen(t *testing.T) {
	// L = 255 需要 body = 255 字节，addrSize=0 时 body = ctrl(1) + asdu(254)。
	asdu := bytes.Repeat([]byte{0x5A}, 254)
	frame, err := BuildVariable(Control{Func: FCUserData}, 0, 0, asdu)
	if err != nil {
		t.Fatalf("BuildVariable: %v", err)
	}
	if len(frame) != MaxLen {
		t.Fatalf("max variable frame = %d bytes, want MaxLen=%d", len(frame), MaxLen)
	}
	r := NewReader(&sliceStream{buf: frame}, 0)
	fr, err := r.Next()
	if err != nil {
		t.Fatalf("Next rejected a full-length frame: %v", err)
	}
	if !bytes.Equal(fr.Payload, asdu) {
		t.Fatalf("Payload length = %d, want %d", len(fr.Payload), len(asdu))
	}
}
