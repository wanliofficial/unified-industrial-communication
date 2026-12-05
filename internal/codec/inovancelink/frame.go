package inovancelink

import (
	"fmt"
	"strconv"
)

// Request 是一条已解析的请求帧（供内置从站使用）。
//
// 它把「主站组帧」与「从站解帧」放在同一处定义，避免两边对同一条帧的
// 字段位置各自实现而漂移（漂移的典型症状是「主站自检通过、接真 PLC 全错」）。
type Request struct {
	Station int
	Cmd     string
	Device  byte
	Addr    int
	Count   int
	// Data 是写字请求的数据（大端规范化字节）；读请求为空。
	Data []byte
}

// ParseRequest 校验并解析一条完整请求帧（含 ENQ 与 SUM）。
//
// 请求无 ETX，长度由结构决定：ENQ + 站号2 + FF2 + 命令2 + 延时1 + 首元件5 +
// 数量2 + [数据] + SUM2。SUM 覆盖「站号..数量[..数据]」（ENQ 之后、SUM 之前）。
func ParseRequest(raw []byte) (Request, error) {
	const headerLen = 15 // ENQ..数量
	if len(raw) < headerLen+2 {
		return Request{}, fmt.Errorf("inovancelink: request too short (%d bytes)", len(raw))
	}
	if raw[0] != ENQ {
		return Request{}, fmt.Errorf("inovancelink: bad request header %#x (want ENQ 0x05)", raw[0])
	}
	want, err := parseHexByte(string(raw[len(raw)-2:]))
	if err != nil {
		return Request{}, fmt.Errorf("inovancelink: bad SUM %q: %w", raw[len(raw)-2:], err)
	}
	if got := Sum(raw[1 : len(raw)-2]); got != want {
		return Request{}, &ChecksumError{Got: got, Want: want}
	}
	station, err := ParseStation(string(raw[1:3]))
	if err != nil {
		return Request{}, err
	}
	if string(raw[3:5]) != PLCID {
		return Request{}, fmt.Errorf("inovancelink: PLC id %q is not %q", raw[3:5], PLCID)
	}
	device := raw[8]
	if !isDeviceLetter(device) {
		return Request{}, fmt.Errorf("inovancelink: unknown device letter %q", device)
	}
	addr, err := strconv.Atoi(string(raw[9:13]))
	if err != nil {
		return Request{}, fmt.Errorf("inovancelink: bad device number %q: %w", raw[9:13], err)
	}
	count, err := parseHex2(string(raw[13:15]))
	if err != nil {
		return Request{}, fmt.Errorf("inovancelink: bad count %q: %w", raw[13:15], err)
	}
	req := Request{Station: station, Cmd: string(raw[5:7]), Device: device, Addr: addr, Count: int(count)}
	if req.Cmd == CmdWriteWords {
		data, derr := DecodeWords(string(raw[15 : len(raw)-2]))
		if derr != nil {
			return Request{}, derr
		}
		req.Data = data
	} else if req.Cmd != CmdReadWords {
		return Request{}, fmt.Errorf("inovancelink: unsupported command %q (only WR/WW)", req.Cmd)
	}
	return req, nil
}

// BuildResponse 组一条应答帧：STX + 站号 + FF + 数据 + ETX + SUM。
//
// data 是大端规范化的原始字节（每字 2 字节），线上换成每字 4 hex、高位在前。
func BuildResponse(station int, data []byte) ([]byte, error) {
	st, err := formatStation(station)
	if err != nil {
		return nil, err
	}
	enc, err := EncodeWords(data)
	if err != nil {
		return nil, err
	}
	frame := make([]byte, 0, 1+2+2+len(enc)+1+2)
	frame = append(frame, STX)
	frame = append(frame, st...)
	frame = append(frame, PLCID...)
	frame = append(frame, enc...)
	frame = append(frame, ETX)
	frame = appendHexByte(frame, Sum(frame[1:]))
	return frame, nil
}

// BuildErrorResponse 组一条空数据应答（用于地址越界等；FX-Links 用短应答
// 表示失败时，本实现用「数据区为空」表达，由主站按字数不符判错）。
func BuildErrorResponse(station int) ([]byte, error) {
	return BuildResponse(station, nil)
}
