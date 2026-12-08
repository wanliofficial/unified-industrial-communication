package vigor

// vigor_slave_test.go 补齐主站↔从站两侧的对称性：
//   - 主站组帧（Build*）→ 从站解帧（ParseRequest）往返保真——frame.go 把两者放在
//     同一处定义就是为了防「两边字段布局漂移」，一次漏映射就是线上错点位/静默丢写；
//   - 从站组应答（BuildResponse/BuildResponseErr）→ 主站解应答（ParseResponse）；
//   - ParseRequest/ParseResponse 的 fail-closed 错误路径、错误码→错误类型映射、
//     以及 ReadBits/WriteBits/WriteBitOnReg 这几条此前 0% 的构造路径。
// 全部纯函数、无外部输入；金帧逐字节的 BCC 由手算给出，不靠被测代码自证。

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// TestBuildReadBitsRoundTrip 读位请求（0x21）经从站解帧应与组的字段一致。
// 位设备 X15 → 元件码 90 15 00 00（"000015" 倒序 BCD），站号 0、读 3 位。
func TestBuildReadBitsRoundTrip(t *testing.T) {
	raw, err := BuildReadBits(0, "x", 15, 3)
	if err != nil {
		t.Fatalf("BuildReadBits: %v", err)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.Station != 0 || req.Cmd != CmdReadBit || req.Count != 3 {
		t.Fatalf("req = %+v, want station0 cmd21 count3", req)
	}
	if req.Device != [4]byte{0x90, 0x15, 0x00, 0x00} {
		t.Fatalf("device = % X, want 90 15 00 00", req.Device)
	}
	if req.Data != nil {
		t.Fatalf("read request should carry no data, got % X", req.Data)
	}

	// 错误路径：数量越界与区名不是位设备。
	if _, err := BuildReadBits(0, "x", 0, 0); err == nil {
		t.Fatal("count 0 should be rejected")
	}
	if _, err := BuildReadBits(0, "x", 0, MaxBits+1); err == nil {
		t.Fatal("count > MaxBits should be rejected")
	}
	if _, err := BuildReadBits(0, "d", 0, 1); err == nil {
		t.Fatal("word area for bit read should be rejected")
	}
}

// TestBuildWriteWordsRoundTrip 写字请求（0x28）的数据区块要逐字节穿过从站解帧。
func TestBuildWriteWordsRoundTrip(t *testing.T) {
	words := []byte{0x12, 0x34, 0xAB, 0xCD}
	raw, err := BuildWriteWords(1, "d", 100, words)
	if err != nil {
		t.Fatalf("BuildWriteWords: %v", err)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.Station != 1 || req.Cmd != CmdWriteWord || req.Count != 2 {
		t.Fatalf("req = %+v", req)
	}
	if !bytes.Equal(req.Data, words) {
		t.Fatalf("write data = % X, want % X", req.Data, words)
	}

	// 错误路径：奇数字节、空、超过 64 字、不可写区名。
	if _, err := BuildWriteWords(0, "d", 0, []byte{0x01}); err == nil {
		t.Fatal("odd byte count should be rejected")
	}
	if _, err := BuildWriteWords(0, "d", 0, nil); err == nil {
		t.Fatal("empty words should be rejected")
	}
	if _, err := BuildWriteWords(0, "d", 0, make([]byte, 2*(MaxWords+1))); err == nil {
		t.Fatal("> MaxWords should be rejected")
	}
	if _, err := BuildWriteWords(0, "x", 0, []byte{0x00, 0x01}); err == nil {
		t.Fatal("bit area for word write should be rejected")
	}
}

// TestBuildWriteBitsRoundTrip 整点写位请求（0x29）的数据区块往返。
func TestBuildWriteBitsRoundTrip(t *testing.T) {
	bits := []byte{0b1010_0101}
	raw, err := BuildWriteBits(2, "y", 7, 8, bits)
	if err != nil {
		t.Fatalf("BuildWriteBits: %v", err)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.Station != 2 || req.Cmd != CmdWriteBit || req.Count != 8 {
		t.Fatalf("req = %+v", req)
	}
	if !bytes.Equal(req.Data, bits) {
		t.Fatalf("bit data = % X, want % X", req.Data, bits)
	}

	if _, err := BuildWriteBits(0, "y", 0, 0, bits); err == nil {
		t.Fatal("count 0 should be rejected")
	}
	if _, err := BuildWriteBits(0, "y", 0, MaxBits+1, bits); err == nil {
		t.Fatal("count > MaxBits should be rejected")
	}
	if _, err := BuildWriteBits(0, "d", 0, 1, bits); err == nil {
		t.Fatal("word area for bit write should be rejected")
	}
}

// TestBuildWriteBitOnRegGolden 寄存器位原子写 D100.B：厂商手册金帧元件码 95 0B 10 00，
// 数量 1 位、置位值 1。逐字节对照命令区（BCC 由 frame 计算，另用往返校验）。
func TestBuildWriteBitOnRegGolden(t *testing.T) {
	raw, err := BuildWriteBitOnReg(0, "d", 100, 11, 1)
	if err != nil {
		t.Fatalf("BuildWriteBitOnReg: %v", err)
	}
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.Device != [4]byte{0x95, 0x0B, 0x10, 0x00} {
		t.Fatalf("device = % X, want 95 0B 10 00 (D100.B)", req.Device)
	}
	if req.Count != 1 || !bytes.Equal(req.Data, []byte{0x01}) {
		t.Fatalf("count/data = %d/% X, want 1/01", req.Count, req.Data)
	}
	// 置位值 0（复位）落 00。
	raw0, err := BuildWriteBitOnReg(0, "d", 100, 11, 0)
	if err != nil {
		t.Fatalf("BuildWriteBitOnReg off: %v", err)
	}
	req0, _ := ParseRequest(raw0)
	if !bytes.Equal(req0.Data, []byte{0x00}) {
		t.Fatalf("off payload = % X, want 00", req0.Data)
	}

	// 错误路径：非 d/r 区、地址或位号越界。
	if _, err := BuildWriteBitOnReg(0, "x", 0, 0, 1); err == nil {
		t.Fatal("non-register area should be rejected")
	}
	if _, err := BuildWriteBitOnReg(0, "d", 30000, 0, 1); err == nil {
		t.Fatal("addr out of range should be rejected")
	}
	if _, err := BuildWriteBitOnReg(0, "d", 0, 16, 1); err == nil {
		t.Fatal("bit out of range should be rejected")
	}
}

// TestBuildResponseGolden 从站组应答：手算 BCC 逐字节对照，再经主站 ParseResponse 解出。
func TestBuildResponseGolden(t *testing.T) {
	// 空数据、站号 0：命令区 00 01 00 00，SUM=01 → BCC "01"。
	raw, err := BuildResponse(0, nil)
	if err != nil {
		t.Fatalf("BuildResponse: %v", err)
	}
	want := hexb(t, "10 06 00 01 00 00 10 03 30 31")
	if !bytes.Equal(raw, want) {
		t.Fatalf("empty response mismatch:\n got %s\nwant %s", show(raw), show(want))
	}
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}
	if resp.Station != 0 || resp.ErrCode != 0 || resp.Words != nil {
		t.Fatalf("resp = %+v", resp)
	}

	// 单字数据 12 34、站号 1：命令区 01 03 00 00 12 34，SUM=4A → BCC "4A"。
	raw2, err := BuildResponse(1, []byte{0x12, 0x34})
	if err != nil {
		t.Fatalf("BuildResponse: %v", err)
	}
	want2 := hexb(t, "10 06 01 03 00 00 12 34 10 03 34 41")
	if !bytes.Equal(raw2, want2) {
		t.Fatalf("word response mismatch:\n got %s\nwant %s", show(raw2), show(want2))
	}
	resp2, err := ParseResponse(raw2)
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}
	if len(resp2.Words) != 1 || resp2.Words[0].Hi != 0x12 || resp2.Words[0].Lo != 0x34 {
		t.Fatalf("words = %+v, want [{12 34}]", resp2.Words)
	}
}

// TestBuildResponseErrMapsError 从站带错误码的应答经主站解析应返回对应具体错误类型。
func TestBuildResponseErrMapsError(t *testing.T) {
	// 站号 1、错误码 06（地址越界）：命令区 01 01 00 06，SUM=08 → BCC "08"。
	raw, err := BuildResponseErr(1, 0x06, nil)
	if err != nil {
		t.Fatalf("BuildResponseErr: %v", err)
	}
	want := hexb(t, "10 06 01 01 00 06 10 03 30 38")
	if !bytes.Equal(raw, want) {
		t.Fatalf("error response mismatch:\n got %s\nwant %s", show(raw), show(want))
	}
	resp, err := ParseResponse(raw)
	var ea *ErrAddress
	if !errors.As(err, &ea) {
		t.Fatalf("want *ErrAddress, got %T: %v", err, err)
	}
	if resp.ErrCode != 0x06 || ea.Code != 0x06 {
		t.Fatalf("err code = %02X / %02X", resp.ErrCode, ea.Code)
	}
}

// TestErrFromCodeAllCodes 钉住错误码→错误类型的完整映射（含未知码回落通用错误）。
func TestErrFromCodeAllCodes(t *testing.T) {
	cases := []struct {
		code byte
		want string // "nil" 表示无错；其余匹配 *ErrXxx 类型名
	}{
		{0x00, "nil"},
		{0x02, "*vigor.ErrChecksumComm"},
		{0x04, "*vigor.ErrCount"},
		{0x06, "*vigor.ErrAddress"},
		{0x31, "*vigor.ErrCommand"},
	}
	for _, c := range cases {
		err := errFromCode(c.code)
		if c.want == "nil" {
			if err != nil {
				t.Fatalf("code %02X should be nil, got %v", c.code, err)
			}
			continue
		}
		if err == nil {
			t.Fatalf("code %02X should be an error", c.code)
		}
		// 用 Error() 前导区分类型（类型名跨包带前缀，字符串断言更稳）。
		if got := typeName(err); got != c.want {
			t.Fatalf("code %02X -> %s, want %s", c.code, got, c.want)
		}
	}
	// 未知码回落通用错误。
	if err := errFromCode(0x99); err == nil || !strings.Contains(err.Error(), "unknown error code 99H") {
		t.Fatalf("unknown code should be a generic error, got %v", err)
	}
}

// TestErrorMessages 覆盖各错误类型的 Error() 文本（用户可见诊断，含十六进制码）。
func TestErrorMessages(t *testing.T) {
	if s := (&ErrChecksum{Got: 0x12, Want: 0x34}).Error(); !strings.Contains(s, "SUM mismatch") ||
		!strings.Contains(s, "34H") || !strings.Contains(s, "12H") {
		t.Fatalf("ErrChecksum.Error = %q", s)
	}
	if s := (&ErrCommand{Code: 0x31}).Error(); !strings.Contains(s, "command not supported") || !strings.Contains(s, "31H") {
		t.Fatalf("ErrCommand.Error = %q", s)
	}
	if s := (&ErrAddress{Code: 0x06}).Error(); !strings.Contains(s, "address out of range") || !strings.Contains(s, "06H") {
		t.Fatalf("ErrAddress.Error = %q", s)
	}
	if s := (&ErrChecksumComm{Code: 0x02}).Error(); !strings.Contains(s, "communication SUM error") || !strings.Contains(s, "02H") {
		t.Fatalf("ErrChecksumComm.Error = %q", s)
	}
	if s := (&ErrCount{Code: 0x04}).Error(); !strings.Contains(s, "zero data bytes") || !strings.Contains(s, "04H") {
		t.Fatalf("ErrCount.Error = %q", s)
	}
}

// TestParseRequestErrorPaths 覆盖从站解帧的 fail-closed 分支。
func TestParseRequestErrorPaths(t *testing.T) {
	// 头不对（用 ACK 而非 STX）。
	if _, err := ParseRequest(hexb(t, "10 06 00 07 00 20 A0 34 12 00 05 00 10 03 31 32")); err == nil ||
		!strings.Contains(err.Error(), "bad request header") {
		t.Fatalf("wrong header: %v", err)
	}
	// 缺 DLE ETX 终止符。
	if _, err := ParseRequest(hexb(t, "10 02 00 07 00 20 AA AA AA AA AA AA 10 00 30 30")); err == nil ||
		!strings.Contains(err.Error(), "lacks DLE ETX") {
		t.Fatalf("missing terminator: %v", err)
	}
	// 命令区里的悬空 DLE（10 后不是 10）→ unescape 失败。
	if _, err := ParseRequest([]byte{DLE, STX, 0x10, 0x00, DLE, ETX, '0', '0'}); err == nil ||
		!strings.Contains(err.Error(), "dangling DLE") {
		t.Fatalf("dangling DLE: %v", err)
	}
	// BCC 错：取一条合法帧，把末字节改成另一个合法 hex 数字（保持可解析，仅值不符）。
	good, _ := BuildReadWords(0, "d", 1234, 5)
	bad := append([]byte(nil), good...)
	if bad[len(bad)-1] == '0' {
		bad[len(bad)-1] = '1'
	} else {
		bad[len(bad)-1] = '0'
	}
	var eck *ErrChecksum
	if _, err := ParseRequest(bad); !errors.As(err, &eck) {
		t.Fatalf("bad BCC should be *ErrChecksum, got %v", err)
	}
	// 命令区过短（<10）。
	short := frame(STX, []byte{0x00, 0x00}) // BCC 正确，但命令区仅 2 字节
	if _, err := ParseRequest(short); err == nil || !strings.Contains(err.Error(), "too short") {
		t.Fatalf("short cmd area: %v", err)
	}
	// 写字数据长度与数量不符：命令字 0x28、数量 2 字（期望 4 字节），实际 2 字节。
	cmd := []byte{0x00, 0x09, 0x00, CmdWriteWord, 0xA0, 0x00, 0x00, 0x00, 0x02, 0x00, 0xDE, 0xAD}
	if _, err := ParseRequest(frame(STX, cmd)); err == nil || !strings.Contains(err.Error(), "expects 4") {
		t.Fatalf("write data mismatch: %v", err)
	}
	// 未知命令字。
	cmd2 := []byte{0x00, 0x08, 0x00, 0x99, 0xA0, 0x00, 0x00, 0x00, 0x01, 0x00}
	if _, err := ParseRequest(frame(STX, cmd2)); err == nil || !strings.Contains(err.Error(), "unsupported command") {
		t.Fatalf("unsupported command: %v", err)
	}
}

// TestParseResponseErrorPaths 覆盖主站解应答的 fail-closed 分支。
func TestParseResponseErrorPaths(t *testing.T) {
	if _, err := ParseResponse(hexb(t, "10 02 00 01 00 00 10 03 30 31")); err == nil ||
		!strings.Contains(err.Error(), "bad response header") {
		t.Fatalf("wrong header: %v", err)
	}
	if _, err := ParseResponse(hexb(t, "10 06 00 01 00 00 10 00 30 31")); err == nil ||
		!strings.Contains(err.Error(), "lacks DLE ETX") {
		t.Fatalf("missing terminator: %v", err)
	}
	// 命令区过短（<4）。
	if _, err := ParseResponse(frame(ACK, []byte{0x00, 0x00})); err == nil ||
		!strings.Contains(err.Error(), "too short") {
		t.Fatalf("short cmd area: %v", err)
	}
	// BCC 错（改成另一个合法 hex 数字，保持可解析）。
	good, _ := BuildResponse(0, nil)
	bad := append([]byte(nil), good...)
	if bad[len(bad)-1] == '0' {
		bad[len(bad)-1] = '1'
	} else {
		bad[len(bad)-1] = '0'
	}
	var eck *ErrChecksum
	if _, err := ParseResponse(bad); !errors.As(err, &eck) {
		t.Fatalf("bad BCC should be *ErrChecksum, got %v", err)
	}
}

// TestBitData 读位应答的数据区块从命令区第 5 字节起（前 4 字节是站号/长度/错误码）。
func TestBitData(t *testing.T) {
	// Data 恰好 4 字节：没有数据区块 → nil。
	if got := (Response{Data: []byte{0x00, 0x01, 0x00, 0x00}}).BitData(); got != nil {
		t.Fatalf("no body should yield nil, got % X", got)
	}
	// Data 含数据区块：取 [4:]，并确认是拷贝（改原切片不影响返回）。
	data := []byte{0x00, 0x05, 0x00, 0x00, 0xA5, 0x0F}
	got := (Response{Data: data}).BitData()
	if !bytes.Equal(got, []byte{0xA5, 0x0F}) {
		t.Fatalf("BitData = % X, want A5 0F", got)
	}
	got[0] = 0xFF
	if data[4] != 0xA5 {
		t.Fatal("BitData must return a copy, not alias the response buffer")
	}
}

// TestFirstSlice 边界：n 超过长度时返回整个切片，否则前 n 字节。
func TestFirstSlice(t *testing.T) {
	if got := first([]byte{1, 2, 3}, 5); !bytes.Equal(got, []byte{1, 2, 3}) {
		t.Fatalf("first(len<n) = %v", got)
	}
	if got := first([]byte{1, 2, 3}, 2); !bytes.Equal(got, []byte{1, 2}) {
		t.Fatalf("first(len>=n) = %v", got)
	}
}

// typeName 返回错误的反射类型名（不含包路径前缀之外的差异），用于错误类型断言。
func typeName(err error) string {
	switch err.(type) {
	case *ErrChecksumComm:
		return "*vigor.ErrChecksumComm"
	case *ErrCount:
		return "*vigor.ErrCount"
	case *ErrAddress:
		return "*vigor.ErrAddress"
	case *ErrCommand:
		return "*vigor.ErrCommand"
	case *ErrChecksum:
		return "*vigor.ErrChecksum"
	default:
		return "other"
	}
}
