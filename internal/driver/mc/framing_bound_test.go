package mc

import (
	"context"
	"encoding/binary"
	"strings"
	"testing"

	mccodec "uic/internal/codec/mc"
	"uic/internal/driver"
)

// MC（3E 帧）的副头部之后是一个 16 位「数据长度」，由对端决定；RoundTrip 会
// 按它 ReadFull 一段等长缓冲。长度必须收紧到 [2, 4096]：否则一条声称 0..1
// 或 4097..65535 的畸形/恶意应答就会让驱动按声称长度分配（或被 0 长度骗过
// 读取边界），而 3E 单帧的数据区本就不会超过 4 KiB。这里用内存流注入一条
// 只有 9 字节头、长度字段畸形的应答，断言驱动在 **读正文之前** 就判协议错。
func TestRoundTripRejectsOversizeDataLen(t *testing.T) {
	for _, tc := range []struct {
		name    string
		dataLen uint16
	}{
		{"zero", 0},
		{"below min", 1},
		{"above max", 4097},
		{"max uint16", 65535},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hdr := make([]byte, 9)
			binary.LittleEndian.PutUint16(hdr[0:], mccodec.SubheaderResponse)
			binary.LittleEndian.PutUint16(hdr[7:], tc.dataLen)
			m := &memStream{frames: [][]byte{hdr}, pos: []int{0}}
			f := &framing{stream: m}

			_, err := f.RoundTrip(context.Background(), []byte{0x50, 0x00})
			if err == nil {
				t.Fatal("expected rejection")
			}
			if driver.KindOf(err) != driver.ErrProtocol {
				t.Fatalf("kind = %s, want protocol", driver.KindOf(err))
			}
			if !strings.Contains(err.Error(), "invalid MC data length") {
				t.Fatalf("unexpected error %q", err)
			}
		})
	}
}

// 边界：数据长度恰为下限 2（只有结束代码、无数据）与上限 4096 时必须放行，
// 钉住判定是 `dataLen < 2 || dataLen > 4096` 而不是任一侧写成 >=/<=。
func TestRoundTripAcceptsBoundaryDataLen(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload []byte // BuildResponse 会让 dataLen = 2 + len(payload)
	}{
		{"min (dataLen 2)", nil},
		{"max (dataLen 4096)", make([]byte, 4094)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame := mccodec.BuildResponse(0, tc.payload)
			m := &memStream{frames: [][]byte{frame}, pos: []int{0}}
			f := &framing{stream: m}

			got, err := f.RoundTrip(context.Background(), []byte{0x50, 0x00})
			if err != nil {
				t.Fatalf("boundary dataLen must pass: %v", err)
			}
			if len(got) != len(frame) {
				t.Fatalf("frame = %d bytes, want %d", len(got), len(frame))
			}
		})
	}
}
