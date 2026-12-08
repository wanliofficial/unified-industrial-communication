package ads

// 本文件补齐 ads 的边角分支：State.String 全表与未知兜底、Command.String 的
// Invalid、MustParseNetID 的 panic、Decode 的 AMS 长度上界、FrameLen 的 reserved
// 校验、ParseReadDeviceInfo 的过短与错误码、ParseReadState 的过短。既有测试钉了
// 金帧、往返、下界与错误码分类，但这些分支此前没有逐一覆盖。

import (
	"encoding/binary"
	"strings"
	"testing"
)

// TestStateStringAll 逐个钉住 20 个状态值，外加未知兜底。
func TestStateStringAll(t *testing.T) {
	cases := []struct {
		s    State
		want string
	}{
		{StateInvalid, "Invalid"},
		{StateIdle, "Idle"},
		{StateReset, "Reset"},
		{StateInit, "Init"},
		{StateStart, "Start"},
		{StateRun, "Run"},
		{StateStop, "Stop"},
		{StateSaveConfig, "SaveConfig"},
		{StateLoadConfig, "LoadConfig"},
		{StatePowerFailure, "PowerFailure"},
		{StatePowerGood, "PowerGood"},
		{StateError, "Error"},
		{StateShutdown, "Shutdown"},
		{StateSuspend, "Suspend"},
		{StateResume, "Resume"},
		{StateConfig, "Config"},
		{StateReconfig, "Reconfig"},
		{StateStopping, "Stopping"},
		{StateIncompatible, "Incompatible"},
		{StateException, "Exception"},
		{State(99), "State(99)"}, // 未知兜底
	}
	for _, c := range cases {
		if got := c.s.String(); got != c.want {
			t.Fatalf("State(%d).String() = %q, want %q", uint16(c.s), got, c.want)
		}
	}
}

// TestCommandStringInvalid 钉住命令 0 的短名（其余命名由既有测试的循环覆盖）。
func TestCommandStringInvalid(t *testing.T) {
	if got := CmdInvalid.String(); got != "Invalid" {
		t.Fatalf("CmdInvalid.String() = %q", got)
	}
}

// TestMustParseNetIDPanics 非法输入必须 panic（供常量/测试用的便捷包装）。
func TestMustParseNetIDPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("MustParseNetID(bad) must panic")
		}
	}()
	MustParseNetID("1.2.3")
}

// TestDecodeAMSLengthTooLong AMS 长度超过 MaxDatagram 必须在分配前拒绝。
// 断言具体文案：否则超界值会先触发后续「tcp 长度与实际不符」检查而蒙混过关。
func TestDecodeAMSLengthTooLong(t *testing.T) {
	good, err := Peer{}.ReadDeviceInfo(1).Encode()
	if err != nil {
		t.Fatal(err)
	}
	bad := append([]byte(nil), good...)
	binary.LittleEndian.PutUint32(bad[2:6], uint32(MaxDatagram+1))
	if _, err := Decode(bad); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("ams length above MaxDatagram err = %v, want exceeds", err)
	}
}

// TestFrameLenReservedNonZero TCP 头 reserved 非 0 必须拒绝（与 Decode 同构）。
// length 填成合法值，使「去掉 reserved 校验」会直接放行——否则会被长度下界兜住。
func TestFrameLenReservedNonZero(t *testing.T) {
	hdr := make([]byte, TCPHeaderLen)
	binary.LittleEndian.PutUint16(hdr[0:2], 1)
	binary.LittleEndian.PutUint32(hdr[2:6], HeaderLen)
	if _, err := FrameLen(hdr); err == nil {
		t.Fatal("non-zero reserved must be rejected")
	}
}

// TestParseReadDeviceInfoErrors 设备信息应答的「过短」与「错误码」两条分支：
// 错误码非 0 时允许只回 4 字节，不能当成畸形。
func TestParseReadDeviceInfoErrors(t *testing.T) {
	// 不足 4 字节：连 result 都没有。
	if _, _, err := ParseReadDeviceInfo(Frame{Data: []byte{1, 2}}); err == nil {
		t.Fatal("short result must error")
	}
	// result != 0：合法错误应答（只有 4 字节），不报错，返回错误码。
	info, code, err := ParseReadDeviceInfo(Frame{Data: []byte{0x04, 0x07, 0, 0}})
	if err != nil {
		t.Fatalf("error-code device-info should not be malformed: %v", err)
	}
	if code != CodeInvalidAccess {
		t.Fatalf("code = %v, want CodeInvalidAccess", code)
	}
	_ = info
	// result == 0 但不足 24：判畸形。
	if _, _, err := ParseReadDeviceInfo(Frame{Data: []byte{0, 0, 0, 0}}); err == nil {
		t.Fatal("ok result with short payload must error")
	}
}

// TestParseReadStateShort 状态应答不足 4 字节：连 result 都没有。
func TestParseReadStateShort(t *testing.T) {
	if _, _, err := ParseReadState(Frame{Data: []byte{0, 0}}); err == nil {
		t.Fatal("short result must error")
	}
}

// TestCStringEdge 引用 cString 的两个截断方向，确保 DeviceInfo.Name 的清洗稳定：
// 无 NUL 时整段取值、尾部空格去掉。
func TestCStringEdge(t *testing.T) {
	if got := cString([]byte("AB")); got != "AB" {
		t.Fatalf("no-NUL cString = %q", got)
	}
	if got := cString([]byte("AB\x00CD")); got != "AB" {
		t.Fatalf("NUL-terminated = %q", got)
	}
	if got := cString([]byte("AB   ")); got != "AB" {
		t.Fatalf("trailing spaces = %q", got)
	}
}
