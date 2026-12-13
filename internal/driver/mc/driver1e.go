// 1E 帧在驱动层的适配：1E 没有「位批量读」可用命令（0x00 在 FX 上也不
// 常用），统一把位软元件折算成「所在字 + 字内位偏移」按字读写。
//
// 这样位区与字区只有一处差异——地址换算——其余解码、写入、错误分类都和
// 3E 共用同一套代码，不会出现「3E 修好了 1E 还错」的双份逻辑。
package mc

import (
	"context"
	"encoding/binary"
	"fmt"

	mccodec "uic/internal/codec/mc"
	"uic/internal/driver"
	"uic/internal/model"
)

func (c *conn) is1E() bool {
	return c.frame == mccodec.Frame1E || c.frame == mccodec.Frame1EASCII
}

// read1E 按 1E 语义读一段：字区直接读字，位区读「覆盖这段位的整字」后
// 拆成与 3E 相同口径的按位打包字节，让 decodeSpan 不必分支。
func (c *conn) read1E(ctx context.Context, area string, head, points int, bit bool) ([]byte, error) {
	code, ok := mccodec.Lookup1E(area)
	if !ok {
		return nil, driver.E(driver.ErrAddress, "read", c.cfg.Device.ID,
			fmt.Sprintf("MC 1E does not support device %q（支持 d/r/tn/cn/x/y/m/s）", area), false, nil)
	}
	if !bit {
		return c.read1EWords(ctx, code, head, points)
	}
	wordHead := head / 16
	skip := head % 16
	words := (skip + points + 15) / 16
	raw, err := c.read1EWords(ctx, code, wordHead, words)
	if err != nil {
		return nil, err
	}
	return unpack1EBits(raw, skip, points), nil
}

func (c *conn) read1EWords(ctx context.Context, code uint16, head, words int) ([]byte, error) {
	c.serial++
	var req []byte
	var err error
	if c.frame == mccodec.Frame1EASCII {
		req, err = mccodec.BuildRead1EASCII(code, head, words)
	} else {
		req, err = mccodec.BuildRead1E(code, head, words)
	}
	if err != nil {
		return nil, driver.E(driver.ErrAddress, "read", c.cfg.Device.ID, err.Error(), false, err)
	}
	resp, err := c.tr.RoundTrip1E(ctx, req, words*2)
	if err != nil {
		return nil, err
	}
	data, err := mccodec.ParseResponse1E(resp)
	if err != nil {
		return nil, err
	}
	if len(data) != words*2 {
		return nil, driver.E(driver.ErrProtocol, "read", c.cfg.Device.ID,
			fmt.Sprintf("MC 1E response %d bytes, want %d", len(data), words*2), false, nil)
	}
	return data, nil
}

func (c *conn) write1EWords(ctx context.Context, code uint16, head int, data []byte) ([]byte, error) {
	words := len(data) / 2
	c.serial++
	var req []byte
	var err error
	if c.frame == mccodec.Frame1EASCII {
		req, err = mccodec.BuildWrite1EASCII(code, head, words, data)
	} else {
		req, err = mccodec.BuildWrite1E(code, head, words, data)
	}
	if err != nil {
		return nil, driver.E(driver.ErrAddress, "write", c.cfg.Device.ID, err.Error(), false, err)
	}
	resp, err := c.tr.RoundTrip1E(ctx, req, 0)
	if err != nil {
		return nil, err
	}
	if _, err := mccodec.ParseResponse1E(resp); err != nil {
		return nil, err
	}
	return resp, nil
}

// unpack1EBits 从「从 wordHead 开始、低字节在前的字序列」里取出从第 skip
// 位起、共 points 位，按 3E 的口径打包（首点 = 第一个字节 bit0）。
func unpack1EBits(words []byte, skip, points int) []byte {
	out := make([]byte, (points+7)/8)
	for i := 0; i < points; i++ {
		idx := skip + i
		byteOff := (idx / 16) * 2
		if byteOff+1 >= len(words) {
			break
		}
		w := binary.LittleEndian.Uint16(words[byteOff:])
		if w&(1<<uint(idx%16)) != 0 {
			out[i/8] |= 1 << uint(i%8)
		}
	}
	return out
}

// writeBitDevice1E 用「读整字 → 改位 → 写整字」写 1E 位软元件，避免依赖
// 0x02 位写命令的数据格式（不同 FX 型号对位写载荷的打包并不一致）。
func (c *conn) writeBitDevice1E(ctx context.Context, req driver.WriteRequest, dev mccodec.Device) (driver.WriteResult, error) {
	if req.DataType != model.TypeBool {
		err := driver.E(driver.ErrAddress, "write", c.cfg.Device.ID,
			fmt.Sprintf("bit device %s requires bool, got %s", req.Address.Area, req.DataType), false, nil)
		return writeFail(req, err), err
	}
	code, ok := mccodec.Lookup1E(dev.AreaKey())
	if !ok {
		err := driver.E(driver.ErrAddress, "write", c.cfg.Device.ID,
			fmt.Sprintf("MC 1E does not support device %q", dev.AreaKey()), false, nil)
		return writeFail(req, err), err
	}
	off := req.Address.Offset
	wordHead := off / 16
	bit := uint(off % 16)
	raw, err := c.read1EWords(ctx, code, wordHead, 1)
	if err != nil {
		return writeFail(req, err), err
	}
	word := binary.LittleEndian.Uint16(raw)
	if req.Value.Bool {
		word |= 1 << bit
	} else {
		word &^= 1 << bit
	}
	payload := make([]byte, 2)
	binary.LittleEndian.PutUint16(payload, word)
	if _, err := c.write1EWords(ctx, code, wordHead, payload); err != nil {
		return writeFail(req, err), err
	}
	return driver.WriteResult{PointID: req.PointID, OK: true}, nil
}
