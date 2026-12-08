package inovancelink

// inovancelink_slave_test.go 补齐主站↔从站对称性：主站组帧（BuildReadWords/BuildWriteWords）
// → 从站解帧（ParseRequest）往返保真，从站组应答（BuildResponse/BuildErrorResponse）→
// 主站解应答（ParseResponse）。frame.go 把两侧放同一处正是为防「主站自检过、接真 PLC 全错」
// 的字段漂移，没有往返校验这层保护是空的。全部纯函数、无外部输入。

import (
	"bytes"
	"strings"
	"testing"
)

func TestParseRequestReadRoundTrip(t *testing.T) {
	raw, err := BuildReadWords(0x0A, 'D', 106, 1)
	if err != nil {
		t.Fatalf("BuildReadWords: %v", err)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.Station != 0x0A || req.Cmd != CmdReadWords || req.Device != 'D' || req.Addr != 106 || req.Count != 1 {
		t.Fatalf("req = %+v", req)
	}
	if req.Data != nil {
		t.Fatalf("read request should carry no data, got % X", req.Data)
	}
}

func TestParseRequestWriteRoundTrip(t *testing.T) {
	data := []byte{0xD4, 0x31, 0x00, 0xFF}
	raw, err := BuildWriteWords(0, 'D', 100, data)
	if err != nil {
		t.Fatalf("BuildWriteWords: %v", err)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.Cmd != CmdWriteWords || req.Count != 2 || !bytes.Equal(req.Data, data) {
		t.Fatalf("req = %+v, data = % X", req, req.Data)
	}
}

// TestParseRequestErrorPaths 覆盖从站解请求的 fail-closed 分支。
func TestParseRequestErrorPaths(t *testing.T) {
	good, _ := BuildReadWords(0, 'D', 106, 1)
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"too short", good[:10], "too short"},
		{"bad header", append([]byte{0x00}, good[1:]...), "bad request header"},
		{"bad SUM digits", func() []byte { b := append([]byte(nil), good...); b[len(b)-1] = 'Z'; return b }(), "bad SUM"},
		{"checksum mismatch", func() []byte { b := append([]byte(nil), good...); b[len(b)-1] = flipHex(b[len(b)-1]); return b }(), "SUM mismatch"},
		{"bad station", func() []byte { b := append([]byte(nil), good...); b[1], b[2] = 'F', 'F'; return fixSum(b) }(), "out of range"},
		{"bad PLC id", func() []byte { b := append([]byte(nil), good...); b[3], b[4] = 'X', 'X'; return fixSum(b) }(), "PLC id"},
		{"unknown device", func() []byte { b := append([]byte(nil), good...); b[8] = 'Z'; return fixSum(b) }(), "unknown device letter"},
		{"bad addr", func() []byte {
			b := append([]byte(nil), good...)
			b[9], b[10], b[11], b[12] = 'X', '0', '1', '0'
			return fixSum(b)
		}(), "bad device number"},
		{"bad count", func() []byte { b := append([]byte(nil), good...); b[13], b[14] = 'Z', '0'; return fixSum(b) }(), "bad count"},
		{"unsupported cmd", func() []byte { b := append([]byte(nil), good...); b[5], b[6] = 'B', 'R'; return fixSum(b) }(), "unsupported command"},
	}
	for _, c := range cases {
		_, err := ParseRequest(c.raw)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: want error containing %q, got %v", c.name, c.want, err)
		}
	}

	// 写字数据区非法（非 4 的倍数）也需被拒：构造一条 WW 帧但数据长度错。
	ww, _ := BuildWriteWords(0, 'D', 100, []byte{0x12, 0x34})
	// 截掉 1 个数据字符再补个 SUM：DecodeWords 会因长度非 4 倍数失败。
	bad := append([]byte(nil), ww...)
	// 数据区位于 [15:len-2]，把它缩短 1 字节再重算 SUM。
	body := append([]byte(nil), bad[1:len(bad)-2]...)
	body = body[:len(body)-1]
	frame := append([]byte{ENQ}, body...)
	frame = appendHexByte(frame, Sum(body))
	if _, err := ParseRequest(frame); err == nil || !strings.Contains(err.Error(), "multiple of 4") {
		t.Fatalf("bad write data: %v", err)
	}
}

// TestBuildResponseRoundTrip 从站组应答（含空数据）经主站解出。
func TestBuildResponseRoundTrip(t *testing.T) {
	// 非空数据：D431 一字。
	raw, err := BuildResponse(0x0B, []byte{0xD4, 0x31})
	if err != nil {
		t.Fatalf("BuildResponse: %v", err)
	}
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}
	if resp.Station != 0x0B || resp.Data != "D431" || resp.Words() != 1 {
		t.Fatalf("resp = %+v words=%d", resp, resp.Words())
	}

	// 空数据（错误应答）：Data 为空、Words 0。
	empty, err := BuildErrorResponse(0)
	if err != nil {
		t.Fatalf("BuildErrorResponse: %v", err)
	}
	resp2, err := ParseResponse(empty)
	if err != nil {
		t.Fatalf("ParseResponse(empty): %v", err)
	}
	if resp2.Data != "" || resp2.Words() != 0 {
		t.Fatalf("empty resp = %+v words=%d", resp2, resp2.Words())
	}

	// 站号越界：组帧时即失败。
	if _, err := BuildResponse(16, nil); err == nil {
		t.Fatal("station 16 should be rejected on build")
	}
}

// TestChecksumErrorMessage 校验和错误文本（用户可见诊断，含携带/计算值）。
func TestChecksumErrorMessage(t *testing.T) {
	s := (&ChecksumError{Got: 0x31, Want: 0xCB}).Error()
	if !strings.Contains(s, "SUM mismatch") || !strings.Contains(s, "CBH") || !strings.Contains(s, "31H") {
		t.Fatalf("ChecksumError.Error = %q", s)
	}
}

// flipHex 把一个 hex 字符换成另一个合法 hex 字符（保持可解析、仅值不同），
// 用于制造「SUM 可解析但与计算值不符」的校验和错。
func flipHex(c byte) byte {
	if c == '0' {
		return '1'
	}
	return '0'
}

// fixSum 在改动正文后重算并写回末尾两位 SUM，使错误只出在被测字段上。
func fixSum(b []byte) []byte {
	if len(b) < 3 {
		return b
	}
	s := Sum(b[1 : len(b)-2])
	b[len(b)-2] = hexDigits[s>>4]
	b[len(b)-1] = hexDigits[s&0x0f]
	return b
}

// TestParseResponseErrorPaths 覆盖主站解应答的 fail-closed 分支。
func TestParseResponseErrorPaths(t *testing.T) {
	good, _ := BuildResponse(0, []byte{0xD4, 0x31})
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"too short", make([]byte, 5), "too short"},
		{"bad station", func() []byte { b := append([]byte(nil), good...); b[1], b[2] = 'F', 'F'; return fixSum(b) }(), "out of range"},
		{"bad PLC id", func() []byte { b := append([]byte(nil), good...); b[3], b[4] = 'X', 'X'; return fixSum(b) }(), "PLC id"},
		{"bad SUM digits", func() []byte { b := append([]byte(nil), good...); b[len(b)-2], b[len(b)-1] = 'Z', 'Z'; return b }(), "bad SUM"},
	}
	for _, c := range cases {
		_, err := ParseResponse(c.raw)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: want error containing %q, got %v", c.name, c.want, err)
		}
	}
}

// TestBuildErrorPathRejects 覆盖构造侧的错误分支：BuildResponse 奇数字节、
// BuildWriteWords 超过 64 字 / 非软元件字母 / 站号越界。
func TestBuildErrorPathRejects(t *testing.T) {
	if _, err := BuildResponse(0, []byte{0x01}); err == nil {
		t.Fatal("BuildResponse with odd data should fail at word encode")
	}
	if _, err := BuildWriteWords(0, 'D', 0, make([]byte, 2*(MaxWords+1))); err == nil {
		t.Fatal("> MaxWords should be rejected")
	}
	if _, err := BuildWriteWords(0, 'Z', 0, []byte{0x12, 0x34}); err == nil {
		t.Fatal("non-device letter should be rejected")
	}
	if _, err := BuildWriteWords(16, 'D', 0, []byte{0x12, 0x34}); err == nil {
		t.Fatal("station > 0x0F should be rejected")
	}
}
