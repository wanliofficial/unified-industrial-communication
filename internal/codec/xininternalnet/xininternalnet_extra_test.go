package xininternalnet

// 本文件补齐 xininternalnet.go 的边角分支：ErrLength/ErrHeader 的 Error 文案、
// BuildReadBits/BuildWriteBits 的数量下界、ParseRequest 的头过短/长度不足/空 PDU/
// 读请求过短/写请求过短、ParseResponse 的头过短/协议 id 非 0/PDU 过短。既有测试
// 钉了金帧、往返、ErrLength（应答侧）、协议 id（请求侧）与未知功能码，这些分支
// 此前没有逐一覆盖。

import (
	"errors"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// 两个错误类型（此前 0% 覆盖）的文案
// ---------------------------------------------------------------------------

func TestErrLengthError(t *testing.T) {
	e := &ErrLength{Declared: 8, Actual: 3}
	if got, want := e.Error(), "xininternalnet: MBAP length declares 8, frame has 3"; got != want {
		t.Fatalf("ErrLength.Error() = %q, want %q", got, want)
	}
}

func TestErrHeaderError(t *testing.T) {
	if got, want := (&ErrHeader{}).Error(), "xininternalnet: bad MBAP header"; got != want {
		t.Fatalf("ErrHeader.Error() = %q, want %q", got, want)
	}
}

// ---------------------------------------------------------------------------
// 位读/位写数量下界
// ---------------------------------------------------------------------------

func TestBuildBitRejectsZeroCount(t *testing.T) {
	if _, err := BuildReadBits(1, 1, 0x55, 0, 0); err == nil {
		t.Fatal("bit read zero count accepted")
	}
	if _, err := BuildWriteBits(1, 1, 0x55, 0, 0, []byte{0xFF}); err == nil {
		t.Fatal("bit write zero count accepted")
	}
}

// ---------------------------------------------------------------------------
// ParseRequest 的各类拒绝
// ---------------------------------------------------------------------------

func TestParseRequestShortHeader(t *testing.T) {
	// 不足 7 字节 MBAP。
	_, err := ParseRequest([]byte{0x00, 0x01, 0x00})
	var eh *ErrHeader
	if !errors.As(err, &eh) {
		t.Fatalf("short header err = %v, want *ErrHeader", err)
	}
}

func TestParseRequestErrLength(t *testing.T) {
	// 长度域声明 8（站号+PDU），但只给了站号+1 字节 PDU。
	raw := hexb(t, "00 01 00 00 00 08 01 20")
	_, err := ParseRequest(raw)
	var el *ErrLength
	if !errors.As(err, &el) {
		t.Fatalf("truncated err = %v, want *ErrLength", err)
	}
	if el.Declared != 8 || el.Actual != 2 {
		t.Fatalf("ErrLength = %+v, want {8,2}", el)
	}
}

func TestParseRequestEmptyPDU(t *testing.T) {
	// 长度域 = 1（站号 + 0 字节 PDU）：MBAP 完整但 PDU 为空。
	raw := hexb(t, "00 01 00 00 00 01 01")
	_, err := ParseRequest(raw)
	if err == nil || !strings.Contains(err.Error(), "empty PDU") {
		t.Fatalf("empty pdu err = %v, want empty PDU", err)
	}
}

func TestParseRequestShortRead(t *testing.T) {
	// 读请求 PDU 只有 fc + 若干字节，不足 pduHead(7)。
	raw := hexb(t, "00 01 00 00 00 02 01 20")
	_, err := ParseRequest(raw)
	if err == nil || !strings.Contains(err.Error(), "read request too short") {
		t.Fatalf("short read err = %v, want read request too short", err)
	}
}

func TestParseRequestShortWrite(t *testing.T) {
	raw := hexb(t, "00 01 00 00 00 02 01 21")
	_, err := ParseRequest(raw)
	if err == nil || !strings.Contains(err.Error(), "write request too short") {
		t.Fatalf("short write err = %v, want write request too short", err)
	}
}

// ---------------------------------------------------------------------------
// ParseResponse 的各类拒绝
// ---------------------------------------------------------------------------

func TestParseResponseShortHeader(t *testing.T) {
	_, err := ParseResponse([]byte{0x00, 0x01, 0x00})
	var eh *ErrHeader
	if !errors.As(err, &eh) {
		t.Fatalf("short header err = %v, want *ErrHeader", err)
	}
}

func TestParseResponseBadProtocolID(t *testing.T) {
	raw := hexb(t, "00 01 00 01 00 07 01 20 04 34 12 56 78")
	_, err := ParseResponse(raw)
	var eh *ErrHeader
	if !errors.As(err, &eh) {
		t.Fatalf("bad protocol id err = %v, want *ErrHeader", err)
	}
}

func TestParseResponseShortPDU(t *testing.T) {
	// PDU 只有 fc 一字节，不足 2（fc + 字节数）。
	raw := hexb(t, "00 01 00 00 00 02 01 20")
	_, err := ParseResponse(raw)
	if err == nil || !strings.Contains(err.Error(), "response PDU too short") {
		t.Fatalf("short response pdu err = %v, want response PDU too short", err)
	}
}
