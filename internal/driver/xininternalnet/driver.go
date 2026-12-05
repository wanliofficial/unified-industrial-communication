// Package xininternalnet 实现信捷（Xinje）InternalNet 私有协议主站驱动。
//
// ============================ 诚实边界 ============================
//
// B 档：逆向实现、未经真机验证。帧格式来自采集框架 VIP 文档 + 官方手册的帧级
// 描述；DataCode 完整 27 项表（位 13 + 字 14）**未公开**，地址 3 字节字节序、
// 位打包序、多字字序均为逆向假设。回环仅证 codec 契约自洽（sim 镜像），**不证明
// 与真机一致**。详见 internal/codec/xininternalnet 包注释。
//
// ============================ DataCode 配置 ============================
//
// 因为 27 项 DataCode 表拿不到，本驱动**不硬编任何未核实的字节值**。DataCode
// 来源二选一：
//
//  1. `Device.Labels["dataCodes"]` 显式给出符号区名→字节，如 `"d=0x00,m=0x01"`；
//  2. 点位 `address.area` 直接写十六进制/十进制字节，如 `"0x0A"` / `"10"`。
//
// 两者都没有时返回 ErrUnsupported，并在错误里告诉用户如何配置——**绝不猜**。
// 这样一旦用户拿到厂商文档，可立即使用；文档没给的部分也不会被伪造成「已验证」。
//
// ============================ 地址与位 ============================
//
//   - 字设备（D 等）：`address.offset` 为字偏移；读/写走 FC 0x20/0x21。
//   - 位设备（M/X/Y/S 等）：`dataType=bool`；`address.offset` 为位偏移；读/写走
//     FC 0x1E/0x1F，位按 8 位/字节 LSB 在前打包（逆向假设）。
//   - 同一 ReadSpan 内的点位按 (是否位, DataCode) 分组读，避免跨区误合并。
package xininternalnet

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"uic/internal/codec/value"
	xin "uic/internal/codec/xininternalnet"
	"uic/internal/driver"
	"uic/internal/driver/link"
	"uic/internal/model"
	"uic/internal/transport/serialport"
)

const (
	defaultStation = 1
	defaultGap     = 5 * time.Millisecond

	// 单帧上限：字读响应字节数 1 字节 ≤255，留余量取 120 字；位读 1920 位 = 240 字节。
	maxReadWords = 120
	maxReadBits  = 1920
	// 写单帧 PDU ≤ 255 字节：fc+code+addr(3)+count(2)+data → data ≤ 248 字节 = 124 字。
	maxWriteWords = 120

	// MBAP 前 6 字节（事务 2 + 协议 2 + 长度 2）；长度域含站号，故整帧 = 6 + 长度。
	mbapHead = 6
)

// Driver 是 InternalNet 主站驱动。
type Driver struct {
	serial serialport.Opener
}

// New 返回使用真实串口的驱动（InternalNet 通常走 TCP，serial 仅占位）。
func New() *Driver { return &Driver{} }

// NewWithSerial 返回注入串口实现的驱动（测试用）。
func NewWithSerial(o serialport.Opener) *Driver { return &Driver{serial: o} }

// Meta 声明能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "xininternalnet",
		Name:         "信捷 InternalNet（私有 Modbus 扩展，逆向）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read:        driver.CapSupported,
			Write:       driver.CapSupported,
			MultiRead:   driver.CapSupported,
			BitAccess:   driver.CapSupported, // FC 0x1E/0x1F 位读写
			Subscribe:   driver.CapUnsupported,
			Browse:      driver.CapUnsupported,
			Discovery:   driver.CapUnsupported,
			StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "PLC 地址", Type: "string", Scope: "channel",
				Placeholder: "192.168.1.10:502", Help: "信捷 PLC 的 host:port（默认端口 502）"},
			{Name: "labels.dataCodes", Label: "DataCode 映射", Type: "string", Scope: "device",
				Placeholder: "d=0x00,m=0x01", Help: "符号区名→DataCode 字节；27 项表未公开，须按厂商文档显式给出"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "软元件区", Type: "string", Required: true, Scope: "point",
				Help: "符号区名（需在 labels.dataCodes 配 DataCode）或直接写十六进制字节（如 0x0A）"},
			{Name: "address.offset", Label: "偏移", Type: "int", Required: true, Scope: "point",
				Help: "字设备为字偏移，位设备为位偏移"},
			{Name: "dataType", Label: "数据类型", Type: "enum", Required: true, Scope: "point",
				Enum: []string{"bool", "uint16", "int16", "uint32", "int32", "float32"},
				Help: "bool 走位读写，其余走字读写"},
		},
		Description: "信捷 InternalNet 私有 Modbus 扩展主站（逆向、未经真机验证）：" +
			"MBAP 外壳 + 私有功能码 0x1E/0x1F 位读写、0x20/0x21 字读写，地址 3 字节、" +
			"DataCode 一字节。DataCode 表未公开，须经 labels.dataCodes 显式配置。",
	}
}

// Open 建链（TCP）。DataCode 映射在 Open 时从 Device.Labels["dataCodes"] 解析。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	codes, err := parseDataCodes(cfg.Device.Labels["dataCodes"])
	if err != nil {
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID, err.Error(), false, err)
	}
	station := cfg.Device.UnitID
	if station <= 0 || station > 255 {
		station = defaultStation
	}
	l, err := link.Open(ctx, link.Options{
		Proto:       "xininternalnet",
		DefaultPort: "502",
		Opener:      d.serial,
	}, cfg.Channel.Transport, cfg.Channel.EffectiveTimeout(), cfg.Device.ID)
	if err != nil {
		return nil, err
	}
	return &conn{
		link:    l,
		devID:   cfg.Device.ID,
		station: byte(station),
		timeout: cfg.Channel.EffectiveTimeout(),
		codes:   codes,
	}, nil
}

type conn struct {
	link    link.Link
	devID   string
	station byte
	timeout time.Duration
	codes   map[string]byte

	mu     sync.Mutex
	closed bool
	txid   uint16
}

func (c *conn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()
	return c.link.Close()
}

// Probe 读区里第一个 DataCode 的 0 号字。未配置 DataCode 时明确报错（不猜）。
func (c *conn) Probe(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return driver.E(driver.ErrDisconnected, "probe", c.devID, "connection closed", false, nil)
	}
	if len(c.codes) == 0 {
		return driver.E(driver.ErrUnsupported, "probe", c.devID,
			`未配置 DataCode：请在 Device.Labels["dataCodes"] 按厂商文档给出区名→字节（如 d=0x00）`, false, nil)
	}
	code := firstCode(c.codes)
	resp, err := c.exchange(ctx, func(txid uint16) ([]byte, error) {
		return xin.BuildReadWords(txid, c.station, code, 0, 1)
	}, "probe")
	if err != nil {
		return err
	}
	if resp.FC != xin.FCWordRead {
		return driver.E(driver.ErrProtocol, "probe", c.devID,
			fmt.Sprintf("应答功能码 %02X，期望 20", resp.FC), false, nil)
	}
	return nil
}

// ---------------------------------------------------------------------------
// 读
// ---------------------------------------------------------------------------

func (c *conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	if len(spans) == 0 {
		return nil, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, driver.E(driver.ErrDisconnected, "read", c.devID, "connection closed", false, nil)
	}

	var out []driver.RawSample
	var firstErr error
	good := 0
	var firstSampleErr error
	for i, span := range spans {
		if err := ctx.Err(); err != nil {
			linkErr := driver.E(driver.ErrTimeout, "read", c.devID, "context done", true, err)
			if firstErr == nil {
				firstErr = linkErr
			}
			for _, s := range spans[i:] {
				for _, p := range s.Points {
					out = append(out, errSample(p.ID, linkErr))
				}
			}
			break
		}
		samples, err := c.readSpan(ctx, span)
		for _, s := range samples {
			if s.Err == nil {
				good++
			} else if firstSampleErr == nil {
				firstSampleErr = s.Err
			}
			out = append(out, s)
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			if driver.IsLinkFailure(err) {
				for _, s := range spans[i+1:] {
					for _, p := range s.Points {
						out = append(out, errSample(p.ID, err))
					}
				}
				break
			}
		}
	}
	if good == 0 && firstSampleErr == nil {
		firstSampleErr = firstErr
	}
	return out, driver.PartialReadError(good, firstSampleErr)
}

type groupKey struct {
	bit  bool
	code byte
}

// readSpan 把一个 span 的点位按 (是否位, DataCode) 分组，各组连续读。
func (c *conn) readSpan(ctx context.Context, span driver.ReadSpan) ([]driver.RawSample, error) {
	results := make([]driver.RawSample, len(span.Points))
	groups := make(map[groupKey][]int, 4)
	var order []groupKey
	var firstErr error

	for i, p := range span.Points {
		code, err := c.codeFor(p.Address.Area)
		if err != nil {
			e := driver.E(driver.ErrUnsupported, "read", c.devID, err.Error(), false, err)
			results[i] = errSample(p.ID, e)
			if firstErr == nil {
				firstErr = e
			}
			continue
		}
		k := groupKey{bit: p.DataType == model.TypeBool, code: code}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], i)
	}

	for gi, k := range order {
		idxs := groups[k]
		lo := span.Points[idxs[0]].Address.Offset
		hi := lo
		for _, i := range idxs {
			off := span.Points[i].Address.Offset
			if off < lo {
				lo = off
			}
			end := off + elementWidth(k.bit, span.Points[i])
			if end > hi {
				hi = end
			}
		}
		count := hi - lo
		if count < 1 {
			count = 1
		}
		data, err := c.readGroup(ctx, k.bit, k.code, lo, count)
		if err != nil {
			for _, i := range idxs {
				results[i] = errSample(span.Points[i].ID, err)
			}
			if firstErr == nil {
				firstErr = err
			}
			if driver.IsLinkFailure(err) {
				// 链路已断，剩余组统标记同一错误。
				for _, rk := range order[gi+1:] {
					for _, i := range groups[rk] {
						results[i] = errSample(span.Points[i].ID, err)
					}
				}
				return results, err
			}
			continue
		}
		for _, i := range idxs {
			s := decodeElement(k.bit, data, lo, span.Points[i])
			results[i] = s
			if s.Err != nil && firstErr == nil {
				firstErr = s.Err
			}
		}
	}
	return results, firstErr
}

// elementWidth 返回一个点位在组内覆盖的元素个数（位为位、字为字）。
func elementWidth(bit bool, p driver.PointRef) int {
	if bit {
		return 1
	}
	return pointWords(p)
}

// readGroup 读 [lo, lo+count) 连续元素并拼成连续缓冲（按元素语义）。
//
// 位组：count 位，返回 ceil(count/8) 字节、LSB 在前打包；分块边界按 8 的倍数
// 对齐（maxReadBits 是 8 的倍数），故每块可直接拷到对应字节偏移。
// 字组：count 字，返回 2*count 字节（每字线上小端）。
func (c *conn) readGroup(ctx context.Context, bit bool, code byte, lo, count int) ([]byte, error) {
	if bit {
		out := make([]byte, (count+7)/8)
		for off := 0; off < count; {
			n := min(maxReadBits, count-off)
			chunk, err := c.readBits(ctx, code, uint32(lo+off), n)
			if err != nil {
				return nil, err
			}
			copy(out[off/8:], chunk)
			off += n
		}
		return out, nil
	}
	out := make([]byte, count*2)
	for off := 0; off < count; {
		n := min(maxReadWords, count-off)
		chunk, err := c.readWords(ctx, code, uint32(lo+off), n)
		if err != nil {
			return nil, err
		}
		copy(out[off*2:], chunk)
		off += n
	}
	return out, nil
}

// readWords 读 [addr, addr+count) 字，返回 2*count 字节（每字线上小端）。
func (c *conn) readWords(ctx context.Context, code byte, addr uint32, count int) ([]byte, error) {
	resp, err := c.exchange(ctx, func(txid uint16) ([]byte, error) {
		return xin.BuildReadWords(txid, c.station, code, addr, uint16(count))
	}, "read")
	if err != nil {
		return nil, err
	}
	if resp.FC != xin.FCWordRead {
		return nil, driver.E(driver.ErrProtocol, "read", c.devID,
			fmt.Sprintf("应答功能码 %02X，期望 20", resp.FC), false, nil)
	}
	if resp.ByteCount != count*2 || len(resp.Data) != count*2 {
		return nil, driver.E(driver.ErrProtocol, "read", c.devID,
			fmt.Sprintf("字读应答回 %d 字节，请求 %d 字", resp.ByteCount, count), true, nil)
	}
	return resp.Data, nil
}

// readBits 读 [addr, addr+count) 位，返回 ceil(count/8) 字节、LSB 在前打包。
func (c *conn) readBits(ctx context.Context, code byte, addr uint32, count int) ([]byte, error) {
	wantBytes := (count + 7) / 8
	resp, err := c.exchange(ctx, func(txid uint16) ([]byte, error) {
		return xin.BuildReadBits(txid, c.station, code, addr, uint16(count))
	}, "read")
	if err != nil {
		return nil, err
	}
	if resp.FC != xin.FCBitRead {
		return nil, driver.E(driver.ErrProtocol, "read", c.devID,
			fmt.Sprintf("应答功能码 %02X，期望 1E", resp.FC), false, nil)
	}
	if len(resp.Data) < wantBytes {
		return nil, driver.E(driver.ErrProtocol, "read", c.devID,
			fmt.Sprintf("位读应答回 %d 字节，请求 %d 位", len(resp.Data), count), true, nil)
	}
	return resp.Data[:wantBytes], nil
}

// decodeElement 从组缓冲解出一个点位。
func decodeElement(bit bool, data []byte, lo int, p driver.PointRef) driver.RawSample {
	if bit {
		idx := p.Address.Offset - lo
		if idx < 0 || idx/8 >= len(data) {
			return errSample(p.ID, driver.E(driver.ErrInternal, "decode", p.ID, "位窗口越界", false, nil))
		}
		v := (data[idx/8] >> uint(idx%8)) & 1
		return driver.RawSample{PointID: p.ID, Value: model.BoolValue(v == 1), Quality: model.QualityGood}
	}
	width := pointWords(p)
	byteOff := (p.Address.Offset - lo) * 2
	if byteOff < 0 || byteOff+width*2 > len(data) {
		return errSample(p.ID, driver.E(driver.ErrInternal, "decode", p.ID, "字窗口越界", false, nil))
	}
	v, err := value.Decode(data[byteOff:byteOff+width*2], p.DataType, wordOrder(p.ByteOrder))
	if err != nil {
		return errSample(p.ID, driver.E(driver.ErrProtocol, "decode", p.ID, err.Error(), false, err))
	}
	return driver.RawSample{PointID: p.ID, Value: v, Quality: model.QualityGood}
}

// ---------------------------------------------------------------------------
// 写
// ---------------------------------------------------------------------------

func (c *conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, driver.E(driver.ErrDisconnected, "write", c.devID, "connection closed", false, nil)
	}
	results := make([]driver.WriteResult, 0, len(reqs))
	var firstErr error
	for _, req := range reqs {
		if err := ctx.Err(); err != nil {
			e := driver.E(driver.ErrTimeout, "write", c.devID, "context done", true, err)
			results = append(results, writeFail(req, e))
			if firstErr == nil {
				firstErr = e
			}
			continue
		}
		res, err := c.writeOne(ctx, req)
		results = append(results, res)
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return results, firstErr
}

func (c *conn) writeOne(ctx context.Context, req driver.WriteRequest) (driver.WriteResult, error) {
	code, err := c.codeFor(req.Address.Area)
	if err != nil {
		e := driver.E(driver.ErrUnsupported, "write", c.devID, err.Error(), false, err)
		return writeFail(req, e), e
	}
	addr := uint32(req.Address.Offset)

	if req.DataType == model.TypeBool {
		bits := []byte{0}
		if req.Value.Bool {
			bits[0] = 1
		}
		resp, err := c.exchange(ctx, func(txid uint16) ([]byte, error) {
			return xin.BuildWriteBits(txid, c.station, code, addr, 1, bits)
		}, "write")
		if err != nil {
			return writeFail(req, err), err
		}
		if resp.FC != xin.FCBitWrite {
			e := driver.E(driver.ErrProtocol, "write", c.devID,
				fmt.Sprintf("应答功能码 %02X，期望 1F", resp.FC), false, nil)
			return writeFail(req, e), e
		}
		return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
	}

	words := reqWords(req)
	if words > maxWriteWords {
		e := driver.E(driver.ErrAddress, "write", c.devID,
			fmt.Sprintf("%s 占 %d 字，一帧最多 %d", req.DataType, words, maxWriteWords), false, nil)
		return writeFail(req, e), e
	}
	data, err := value.Encode(req.Value, req.DataType, wordOrder(req.ByteOrder))
	if err != nil {
		if errors.Is(err, value.ErrRange) {
			e := driver.E(driver.ErrAddress, "write", c.devID, err.Error(), false, err)
			return writeFail(req, e), e
		}
		e := driver.E(driver.ErrUnsupported, "write", c.devID, err.Error(), false, err)
		return writeFail(req, e), e
	}
	resp, err := c.exchange(ctx, func(txid uint16) ([]byte, error) {
		return xin.BuildWriteWords(txid, c.station, code, addr, data)
	}, "write")
	if err != nil {
		return writeFail(req, err), err
	}
	if resp.FC != xin.FCWordWrite {
		e := driver.E(driver.ErrProtocol, "write", c.devID,
			fmt.Sprintf("应答功能码 %02X，期望 21", resp.FC), false, nil)
		return writeFail(req, e), e
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

// ---------------------------------------------------------------------------
// 事务
// ---------------------------------------------------------------------------

// buildFunc 用当前事务 id 构造请求帧。
type buildFunc func(txid uint16) ([]byte, error)

func (c *conn) exchange(ctx context.Context, build buildFunc, op string) (xin.Response, error) {
	c.link.Lock()
	defer c.link.Unlock()

	select {
	case <-ctx.Done():
		return xin.Response{}, driver.E(driver.ErrTimeout, op, c.devID, "context done", true, ctx.Err())
	case <-time.After(defaultGap):
	}
	_ = c.link.Drain()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.link.SetDeadline(dl)
	} else {
		_ = c.link.SetDeadline(time.Now().Add(c.deadline()))
	}

	txid := c.txid
	c.txid++
	frame, err := build(txid)
	if err != nil {
		return xin.Response{}, driver.E(driver.ErrAddress, op, c.devID, err.Error(), false, err)
	}
	if err := c.link.Write(frame); err != nil {
		return xin.Response{}, driver.E(driver.ErrDisconnected, op, c.devID, "write failed", true, err)
	}
	// 先读 6 字节拿长度域，再读「长度」字节（长度含站号，故整帧 = 6 + 长度）。
	head, err := c.link.ReadFull(mbapHead)
	if err != nil {
		return xin.Response{}, classify(op, c.devID, err)
	}
	n := int(binary.BigEndian.Uint16(head[4:6]))
	rest, err := c.link.ReadFull(n)
	if err != nil {
		return xin.Response{}, classify(op, c.devID, err)
	}
	raw := append(head, rest...)
	resp, err := xin.ParseResponse(raw)
	if err != nil {
		return xin.Response{}, classify(op, c.devID, err)
	}
	if resp.TXID != txid {
		return xin.Response{}, driver.E(driver.ErrProtocol, op, c.devID,
			fmt.Sprintf("事务 id %d 与应答 %d 不一致", txid, resp.TXID), false, nil)
	}
	return resp, nil
}

func (c *conn) deadline() time.Duration {
	if c.timeout > 0 {
		return c.timeout
	}
	return 3 * time.Second
}

func classify(op, devID string, err error) error {
	if isTimeout(err) {
		return driver.E(driver.ErrTimeout, op, devID,
			"无应答；检查 PLC 是否在 InternalNet 模式、地址与端口", true, err)
	}
	return driver.E(driver.ErrDisconnected, op, devID, "read failed", true, err)
}

// ---------------------------------------------------------------------------
// DataCode 映射
// ---------------------------------------------------------------------------

// codeFor 把区名解析成 DataCode 字节：先查 Device.Labels 映射，再尝试按数字
// （0x.. / 十进制）直读。两者都失败即 ErrUnsupported——不猜。
func (c *conn) codeFor(area string) (byte, error) {
	a := strings.ToLower(strings.TrimSpace(area))
	if a == "" {
		return 0, fmt.Errorf("点位 area 为空")
	}
	if v, ok := c.codes[a]; ok {
		return v, nil
	}
	if v, err := parseByte(a); err == nil {
		return v, nil
	}
	return 0, fmt.Errorf(`未知区 %q：DataCode 27 项表未公开，请在 Device.Labels["dataCodes"] 配置（如 d=0x00,m=0x01）`, area)
}

// parseDataCodes 解析 "d=0x00,m=0x01" 形式的映射。
func parseDataCodes(s string) (map[string]byte, error) {
	m := make(map[string]byte)
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("dataCodes: %q 不是 name=byte 形式", part)
		}
		name := strings.ToLower(strings.TrimSpace(kv[0]))
		if name == "" {
			return nil, fmt.Errorf("dataCodes: %q 缺少区名", part)
		}
		v, err := parseByte(kv[1])
		if err != nil {
			return nil, fmt.Errorf("dataCodes: %q 的字节 %q 非法", part, strings.TrimSpace(kv[1]))
		}
		m[name] = v
	}
	return m, nil
}

// parseByte 解析 0x.. 或十进制字节（base 0 同时接受两者）。
func parseByte(s string) (byte, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(s), 0, 8)
	if err != nil {
		return 0, err
	}
	return byte(n), nil
}

// firstCode 取映射里排序最小的 DataCode（供 Probe 用）。
func firstCode(codes map[string]byte) byte {
	names := make([]string, 0, len(codes))
	for k := range codes {
		names = append(names, k)
	}
	sort.Strings(names)
	return codes[names[0]]
}

// ---------------------------------------------------------------------------
// 辅助
// ---------------------------------------------------------------------------

// wordOrder 内部字序：ADR 记 CDAB（低字在前）+ 16 位低字节在前，合成即 DCBA。
// 若用户显式指定字节序则尊重。**此字序为逆向假设，未经真机验证。**
func wordOrder(order model.ByteOrder) model.ByteOrder {
	if order != "" {
		return order
	}
	return model.OrderDCBA
}

func pointWords(p driver.PointRef) int {
	if p.Length > 0 {
		return p.Length
	}
	if n := p.DataType.Registers(); n > 0 {
		return n
	}
	return 1
}

func reqWords(req driver.WriteRequest) int {
	if req.Address.Length > 0 {
		return req.Address.Length
	}
	if n := req.DataType.Registers(); n > 0 {
		return n
	}
	return 1
}

func errSample(id string, err error) driver.RawSample {
	return driver.RawSample{PointID: id, Quality: qualityOf(err), Err: err}
}

func writeFail(req driver.WriteRequest, err error) driver.WriteResult {
	return driver.WriteResult{PointID: req.PointID, Quality: qualityOf(err), Err: err}
}

func qualityOf(err error) model.Quality {
	switch driver.KindOf(err) {
	case driver.ErrTimeout:
		return model.QualityTimeout
	case driver.ErrAddress, driver.ErrUnsupported:
		return model.QualityAddressError
	case driver.ErrDisconnected:
		return model.QualityCommError
	case driver.ErrPermission:
		return model.QualityBad
	}
	return model.QualityBad
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var t interface{ Timeout() bool }
	if errors.As(err, &t) {
		return t.Timeout()
	}
	return false
}
