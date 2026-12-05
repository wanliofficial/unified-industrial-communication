package vigor

import "fmt"

// Request 是一条已解析的请求帧（供内置从站使用）。
//
// 把「主站组帧」与「从站解帧」放在同一处定义，避免两边字段布局漂移。
type Request struct {
	Station int
	Cmd     byte
	Device  [4]byte // 元件码（4 字节）
	Count   int     // 读/写点数（字或位）
	// Data 是写字请求的数据（大端规范化字节，每字 2 字节，高在前）；读请求为空。
	Data []byte
	Raw  []byte
}

// ParseRequest 校验并解析一条完整请求帧（DLE STX … DLE ETX BCC）。
//
// 命令区结构（请求）：站号 + 数据字节数(L) + 数据字节数(H) + 命令字 + 元件码(4) +
// 数量(2) + [写字数据]。数据字节数包含命令字到数据区块结束的总字节数。
func ParseRequest(raw []byte) (Request, error) {
	if len(raw) < 6 || raw[0] != DLE || raw[1] != STX {
		return Request{}, fmt.Errorf("vigor: bad request header % X", first(raw, 2))
	}
	if len(raw) < 6 || raw[len(raw)-4] != DLE || raw[len(raw)-3] != ETX {
		return Request{}, fmt.Errorf("vigor: request lacks DLE ETX terminator")
	}
	cmdArea, err := unescape(raw[2 : len(raw)-4])
	if err != nil {
		return Request{}, err
	}
	want, err := parseBCC(raw[len(raw)-2:])
	if err != nil {
		return Request{}, err
	}
	if got := sum(cmdArea); got != want {
		return Request{}, &ErrChecksum{Got: got, Want: want}
	}
	if len(cmdArea) < 10 {
		return Request{}, fmt.Errorf("vigor: request command area too short (%d bytes)", len(cmdArea))
	}
	req := Request{
		Station: int(cmdArea[0]),
		Cmd:     cmdArea[3],
		Count:   int(cmdArea[8]) | int(cmdArea[9])<<8,
		Raw:     raw,
	}
	copy(req.Device[:], cmdArea[4:8])
	switch req.Cmd {
	case CmdReadWord, CmdReadBit:
		// 无数据区。
	case CmdWriteWord:
		// 写字数据区 = 命令区头部（10 字节）之后的原始值字节，每字 2 字节高在前。
		body := cmdArea[10:]
		if len(body) != req.Count*2 {
			return Request{}, fmt.Errorf("vigor: write data %d bytes, count %d words expects %d", len(body), req.Count, req.Count*2)
		}
		req.Data = append([]byte(nil), body...)
	case CmdWriteBit:
		// 写位数据区：整点写是 8 位/字节打包的位字节；D.b/R.b 单位是 1 字节位值。
		// 统一把尾部字节交给 Data，由从站按元件码种类解释。
		req.Data = append([]byte(nil), cmdArea[10:]...)
	default:
		return Request{}, fmt.Errorf("vigor: unsupported command %02XH", req.Cmd)
	}
	return req, nil
}

// BuildResponse 组一条应答帧：DLE ACK + 站号 + 数据字节数 + 错误码 + 数据区块 +
// DLE ETX + BCC。
//
// data 是数据区块原始字节（读字：每字 2 字节高在前；读位：位打包字节；写字/写位
// 应答：空）。数据字节数 = 1（错误码）+ len(data)。
func BuildResponse(station int, data []byte) ([]byte, error) {
	return BuildResponseErr(station, 0x00, data)
}

// BuildResponseErr 组一条带错误码的应答帧。data 在错误时应为空。
func BuildResponseErr(station int, errCode byte, data []byte) ([]byte, error) {
	n := 1 + len(data) // 含错误码
	cmd := make([]byte, 0, 4+len(data))
	cmd = append(cmd, byte(station&0xFF), byte(n&0xFF), byte(n>>8), errCode)
	cmd = append(cmd, data...)
	return frame(ACK, cmd), nil
}
