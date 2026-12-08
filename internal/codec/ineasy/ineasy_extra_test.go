package ineasy

// 本文件补齐 ineasy.go 的入参校验、三个错误类型的 Error() 文案、以及 ParseRequest
// 的各分支（帧头/长度/CRC 错误、读请求解析、各功能码的「过短」拒绝、不支持功能码）。
// 既有测试钉了黄金字节与写单/批写往返，但这些防御与解析分支此前没有逐一覆盖。

import (
	"bytes"
	"strings"
	"testing"
)

// TestBuildReadCountCheck BuildRead 的 count 必须 >= 1。
func TestBuildReadCountCheck(t *testing.T) {
	if _, err := BuildRead(0, 0); err == nil || !strings.Contains(err.Error(), "count") {
		t.Fatalf("BuildRead count=0 err = %v", err)
	}
	// count=1 正常。
	if _, err := BuildRead(0, 1); err != nil {
		t.Fatalf("BuildRead count=1: %v", err)
	}
}

// TestBuildWriteMultiLenCheck BuildWriteMulti 要求非空且偶数字节。
func TestBuildWriteMultiLenCheck(t *testing.T) {
	if _, err := BuildWriteMulti(0, nil); err == nil {
		t.Fatal("empty words must fail")
	}
	if _, err := BuildWriteMulti(0, []byte{0x01}); err == nil || !strings.Contains(err.Error(), "even") {
		t.Fatalf("odd words err = %v", err)
	}
}

// TestErrorTexts 三个错误类型的 Error() 文案都带上有用的诊断信息。
func TestErrorTexts(t *testing.T) {
	// ErrChecksum 的方向是「frame carries <Want>, computed <Got>」：Want 是帧里
	// 带的、Got 是本地算的。断言整串而非「两个数都在」，否则把 Want/Got 写反也测不出。
	cs := (&ErrChecksum{Got: 0x1234, Want: 0x5678}).Error()
	if cs != "ineasy: CRC mismatch: frame carries 5678, computed 1234" {
		t.Fatalf("ErrChecksum.Error = %q", cs)
	}
	if s := (&ErrHeader{}).Error(); !strings.Contains(s, "AA BB") {
		t.Fatalf("ErrHeader.Error = %q", s)
	}
	if s := (&ErrLength{Declared: 10, Actual: 4}).Error(); !strings.Contains(s, "10") || !strings.Contains(s, "4") {
		t.Fatalf("ErrLength.Error = %q", s)
	}
}

// TestParseRequestReadRequest 读请求解析：BuildRead → ParseRequest 往返，覆盖 FcRead 分支。
func TestParseRequestReadRequest(t *testing.T) {
	frame, err := BuildRead(0x1234, 3)
	if err != nil {
		t.Fatalf("BuildRead: %v", err)
	}
	req, err := ParseRequest(frame)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.FC != FcRead || req.Addr != 0x1234 || req.Count != 3 {
		t.Fatalf("req = {fc:%02X addr:%X count:%d}, want {01 1234 3}", req.FC, req.Addr, req.Count)
	}
}

// TestParseRequestHeaderLenCRCErrors ParseRequest 的帧头/长度/CRC 三类错误与 ParseResponse 同构。
func TestParseRequestHeaderLenCRCErrors(t *testing.T) {
	good := hexb(t, "AA BB 06 00 01 00 0A 00 01 00 03 82")
	// 坏帧头。
	badHdr := append([]byte(nil), good...)
	badHdr[0] = 0x00
	if _, err := ParseRequest(badHdr); err == nil {
		t.Fatal("bad header must error")
	}
	// 长度不足（缺 CRC）。
	if _, err := ParseRequest(good[:len(good)-2]); err == nil {
		t.Fatal("short frame must error")
	}
	// 坏 CRC。
	badCRC := append([]byte(nil), good...)
	badCRC[len(badCRC)-1] ^= 0xFF
	if _, err := ParseRequest(badCRC); err == nil {
		t.Fatal("bad CRC must error")
	}
}

// TestParseRequestTooShort 每个功能码的 body 短于 1+addrSize+2 时必须各自报错。
func TestParseRequestTooShort(t *testing.T) {
	// 只有 fc + 2 字节（共 3 字节），短于 1+3+2=6。
	for _, fc := range []byte{FcRead, FcWriteSingle, FcWriteMulti} {
		frame := wrap([]byte{fc, 0x01, 0x02})
		_, err := ParseRequest(frame)
		if err == nil || !strings.Contains(err.Error(), "too short") {
			t.Fatalf("fc=%02X too-short err = %v", fc, err)
		}
	}
}

// TestParseRequestUnsupportedFC 未知功能码走 default 分支。
func TestParseRequestUnsupportedFC(t *testing.T) {
	frame := wrap([]byte{0x99, 0x01, 0x02, 0x03, 0x04, 0x05}) // body 够长，但 fc 未知
	_, err := ParseRequest(frame)
	if err == nil || !strings.Contains(err.Error(), "unsupported function code") {
		t.Fatalf("unsupported fc err = %v", err)
	}
}

// TestResponseRawIsSlice ParseResponse 的 Raw 指向收到的原始帧（等值即可用）。
func TestResponseRawIsSlice(t *testing.T) {
	frame, err := BuildResponse(FcRead, []byte{0x34, 0x12})
	if err != nil {
		t.Fatalf("BuildResponse: %v", err)
	}
	resp, err := ParseResponse(frame)
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}
	if !bytes.Equal(resp.Raw, frame) {
		t.Fatalf("Raw = % X, want % X", resp.Raw, frame)
	}
}
