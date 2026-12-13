// Package mc 实现三菱 MC 协议（3E 帧，二进制）主站驱动。
//
// 分层与 Modbus/S7 相同：Meta（能力声明）→ conn（事务/错误分类）→
// codec/mc（纯函数编解码）→ transport（TCP 字节流）。
//
// 两个刻意的边界：
//  1. 只做 3E 二进制帧。ASCII 帧、4E 帧、SLMP 的 UDP 形态都不在范围内；
//     配置期就把不支持的能力挡掉，比运行期降级更容易解释。
//  2. 位软元件按位读写；字软元件上的 bool 点位要求显式给 `address.bit`
//     （0..15），驱动做「读整字 → 改目标位 → 写整字」。没有位号的 bool
//     在字软元件上没有意义，直接判地址错，而不是猜一个位。
package mc

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	mccodec "uic/internal/codec/mc"
	"uic/internal/codec/value"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

// Dialer 允许测试注入内存链路。
type Dialer func(ctx context.Context, addr string, timeout time.Duration) (transport.Stream, error)

// Driver 是 MC 3E 主站驱动。
type Driver struct {
	dial Dialer
}

// New 返回使用真实 TCP 的驱动。
func New() *Driver {
	return &Driver{dial: func(ctx context.Context, addr string, timeout time.Duration) (transport.Stream, error) {
		return transport.DialTCP(ctx, addr, timeout)
	}}
}

// NewWithDialer 返回注入链路的驱动（测试用）。
func NewWithDialer(d Dialer) *Driver { return &Driver{dial: d} }

// Meta 声明 MC 能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "mc",
		Name:         "Mitsubishi MC 3E (binary)",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read:        driver.CapSupported,
			Write:       driver.CapSupported,
			Subscribe:   driver.CapUnsupported,
			Browse:      driver.CapUnsupported,
			Discovery:   driver.CapUnsupported,
			MultiRead:   driver.CapSupported,
			BitAccess:   driver.CapSupported,
			StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "地址", Type: "string", Required: true,
				Placeholder: "192.168.1.10:5000", Scope: "channel"},
			{Name: "concurrency", Label: "并发上限", Type: "int", Default: 2, Scope: "channel",
				Help: "多数 PLC 的 3E 帧并发能力有限；建议 1..2"},
			{Name: "labels.frame", Label: "帧类型", Type: "enum", Default: "3e", Scope: "device",
				Enum: []string{"3e", "4e", "ascii", "1e", "1e-ascii"},
				Help: "3e=QnA 兼容二进制（默认）；4e=带串行号的多网络二进制；ascii=3E 十六进制文本；1e=FX 系列 A 兼容 1E 二进制；1e-ascii=1E 十六进制文本"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.area", Label: "软元件", Type: "enum", Required: true,
				Enum: mccodec.Areas(), Scope: "point",
				Help: "D/W/R/ZR/SD/SW/TN/CN 是字软元件；M/X/Y/B/F/L/SM/SB/S 是位软元件"},
			{Name: "address.offset", Label: "起始编号", Type: "int", Required: true, Scope: "point",
				Help: "线上数值的十进制表示：X1F 填 31，D100 填 100"},
			{Name: "address.length", Label: "长度", Type: "int", Scope: "point",
				Help: "字软元件是字数；位软元件固定 1"},
			{Name: "address.bit", Label: "位号", Type: "int", Default: -1, Scope: "point",
				Help: "仅字软元件上的 bool 点位：0..15（0 = LSB）"},
		},
		Description: "三菱 MC 协议（3E/4E 二进制、3E ASCII、A 兼容 1E 二进制/ASCII，TCP 5000），1E 支持 D/R/TN/CN/X/Y/M/S",
	}
}

// Open 建立 TCP 链路。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	t := cfg.Channel.Transport
	if t.Kind != "tcp" {
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			fmt.Sprintf("mc requires tcp transport, got %q", t.Kind), false, nil)
	}
	if t.Address == "" {
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			"transport.address required (host:port)", false, nil)
	}
	// 帧类型是**设备级**配置：同一台 PLC 上 3E 与 4E 是互斥的，混用会让
	// 副头部对不上而整条链路协议错。因此在 Open 期解析一次，之后不再变。
	frame, err := mccodec.ParseFrame(cfg.Device.Labels["frame"])
	if err != nil {
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID, err.Error(), false, err)
	}
	stream, err := d.dial(ctx, t.Address, cfg.Channel.EffectiveTimeout())
	if err != nil {
		return nil, driver.E(driver.ErrDisconnected, "dial", cfg.Device.ID,
			fmt.Sprintf("connect %s failed", t.Address), true, err)
	}
	return &conn{cfg: cfg, frame: frame, tr: &framing{stream: stream, frame: frame}}, nil
}

type conn struct {
	cfg   driver.OpenConfig
	frame mccodec.Frame
	// serial 是 4E 的串行号。按契约同一 Conn 不会被并发调用，因此不需要
	// 原子操作；递增而不是固定值，是为了让「迟到的上一轮应答」能被识别。
	serial uint16
	tr     *framing
	// wmu 只保护「读整字 → 改位 → 写整字」这类复合写入，避免两次写入
	// 交错后互相覆盖。按契约同一 Conn 不会被并发调用，这里仍加锁：错误
	// 使用方式下宁可慢一点，也不要静默丢位。
	wmu sync.Mutex
}

func (c *conn) Probe(ctx context.Context) error {
	// 读一个 D0：只要是合法从站（3E/4E/ASCII 任一帧）都一定会应答。
	_, err := c.read(ctx, "d", 0, 1, false)
	return err
}

func (c *conn) Close() error { return c.tr.Close() }

// ---------------------------------------------------------------------------
// 读
// ---------------------------------------------------------------------------

func (c *conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	if len(spans) == 0 {
		return nil, nil
	}
	var out []driver.RawSample
	var firstErr error
	good := 0
	for si, span := range spans {
		if err := ctx.Err(); err != nil {
			e := driver.E(driver.ErrTimeout, "read", c.cfg.Device.ID, "context done", true, err)
			// 剩余 span 的点位必须显式标坏，不能让它们从结果里消失——消失
			// 的点位在采集层表现为「没有新样本」，会被当成设备安静。
			for _, rest := range spans[si:] {
				out = append(out, failed(rest, e)...)
			}
			return out, e
		}
		samples, err := c.readSpan(ctx, span)
		if err != nil {
			// 链路级失败：立即返回，不由下面的闸门吞掉——一轮采集被周期超时
			// 打断本身就是「设备太慢」的信号。已读回的好样本必须保留（§3.3.1）。
			if driver.IsLinkFailure(err) {
				out = append(out, withPendingFailed(span, samples, err)...)
				for _, rest := range spans[si+1:] {
					out = append(out, failed(rest, err)...)
				}
				return out, err
			}
			if firstErr == nil {
				firstErr = err
			}
			// 只把没拿到值的点位标坏；前几块已解出的好样本保留。
			out = append(out, withPendingFailed(span, samples, err)...)
			continue
		}
		// span 成功不等于「有成功的点位」：解码阶段的错误（位软元件配成数值、
		// 宽度超出应答）是逐点记在样本上的，readSpan 仍返回 nil error。按 span
		// 计数会把这批「全员失败」当成成功、`Read` 返回 nil error——正是 §3.3.1
		// 点名禁止的那种静默。
		if n := goodSamples(samples); n > 0 {
			good += n
		} else if e := firstSampleErr(samples); e != nil && firstErr == nil {
			firstErr = e
		}
		out = append(out, samples...)
	}
	// 部分失败语义（docs §3.3.1）：有成功点就不向上返回错误。
	return out, driver.PartialReadError(good, firstErr)
}

// goodSamples 数一段结果里真正带值的点位（失败样本一律带 Err）。
func goodSamples(samples []driver.RawSample) int {
	n := 0
	for _, s := range samples {
		if s.Err == nil {
			n++
		}
	}
	return n
}

// firstSampleErr 返回一段结果里的第一个点位级错误，供「整段全失败但 span
// 本身没报错」时喂给部分失败闸门。
func firstSampleErr(samples []driver.RawSample) error {
	for _, s := range samples {
		if s.Err != nil {
			return s.Err
		}
	}
	return nil
}

// withPendingFailed 把「还没拿到值」的点位按 err 标坏，已解出的好样本原样保留。
//
// readSpan 逐块读、逐点解：前面的块已解出好值，后面的块失败时返回 (部分结果,
// err)。把成功点也回填成错误会让调用方把一条已读到的点当成失败去重试，且违反
// §3.3.1 的语义。
func withPendingFailed(span driver.ReadSpan, samples []driver.RawSample, err error) []driver.RawSample {
	q := qualityOf(err)
	if len(samples) == 0 {
		return failed(span, err)
	}
	out := make([]driver.RawSample, 0, len(span.Points))
	for i, p := range span.Points {
		if i < len(samples) {
			// 已经逐点标坏（解码期错误）时保留它自己的错误，诊断更准。
			if samples[i].Err != nil || samples[i].Quality == model.QualityGood {
				out = append(out, samples[i])
				continue
			}
		}
		out = append(out, driver.RawSample{PointID: p.ID, Quality: q, Err: err})
	}
	return out
}

func (c *conn) readSpan(ctx context.Context, span driver.ReadSpan) ([]driver.RawSample, error) {
	if len(span.Points) == 0 {
		return nil, nil
	}
	area := strings.ToLower(span.Points[0].Address.Area)
	dev, ok := mccodec.Lookup(area)
	if !ok {
		return nil, driver.E(driver.ErrAddress, "read", c.cfg.Device.ID,
			fmt.Sprintf("unknown MC device %q", area), false, nil)
	}
	for _, p := range span.Points {
		if strings.ToLower(p.Address.Area) != area {
			return nil, driver.E(driver.ErrInternal, "read", c.cfg.Device.ID,
				"span mixes MC device areas", false, nil)
		}
	}

	min, max := spanRange(span, dev.Bit)
	if max-min <= 0 {
		return nil, nil
	}
	limit := 960
	if dev.Bit {
		limit = 7168
	}
	if c.is1E() {
		// 1E 单条请求的字点数上限是 64（位区按「16 位一字」折算成 160 位）。
		limit = mccodec.Max1EWords
		if dev.Bit {
			limit = mccodec.Max1EWords * 16
		}
	}
	if max-min > limit {
		// 规划层通常已经切成小段；这里兜底，避免一个手工构造的 span
		// 被 PLC 以「点数无效」拒绝。
		return c.readChunked(ctx, span, dev, min, max, limit)
	}
	data, err := c.read(ctx, area, min, max-min, dev.Bit)
	if err != nil {
		return nil, err
	}
	return decodeSpan(span, dev, min, data)
}

func (c *conn) readChunked(ctx context.Context, span driver.ReadSpan, dev mccodec.Device, min, max, limit int) ([]driver.RawSample, error) {
	// 逐块读、逐块解。out 的槽位与 span.Points 一一对应（未读到的留零值），
	// 失败时把已解出的部分连同错误一起返回——调用方据此只标坏还没拿到值的
	// 点位，而不是把前几块的好值一起丢掉。
	out := make([]driver.RawSample, len(span.Points))
	done := make([]bool, len(span.Points))
	for start := min; start < max; start += limit {
		end := start + limit
		if end > max {
			end = max
		}
		data, err := c.read(ctx, strings.ToLower(span.Points[0].Address.Area), start, end-start, dev.Bit)
		if err != nil {
			return compactSamples(out, done, span), err
		}
		var part driver.ReadSpan
		part = driver.ReadSpan{ID: span.ID}
		pos := make([]int, 0, len(span.Points))
		for i, p := range span.Points {
			if p.Address.Offset >= start && p.Address.Offset < end {
				part.Points = append(part.Points, p)
				pos = append(pos, i)
			}
		}
		samples, err := decodeSpan(part, dev, start, data)
		if err != nil {
			return compactSamples(out, done, span), err
		}
		for k, s := range samples {
			out[pos[k]] = s
			done[pos[k]] = true
		}
	}
	return compactSamples(out, done, span), nil
}

// compactSamples 按 span.Points 的顺序输出「已解出的样本」，未解出的点位不出现
// （由调用方按 err 补坏）。withPendingFailed 依赖这个顺序：它按下标与
// span.Points 对齐。
func compactSamples(out []driver.RawSample, done []bool, span driver.ReadSpan) []driver.RawSample {
	samples := make([]driver.RawSample, 0, len(span.Points))
	for i := range span.Points {
		if done[i] {
			samples = append(samples, out[i])
		}
	}
	return samples
}

func (c *conn) read(ctx context.Context, area string, head, points int, bit bool) ([]byte, error) {
	dev, ok := mccodec.Lookup(area)
	if !ok {
		return nil, driver.E(driver.ErrAddress, "read", c.cfg.Device.ID,
			fmt.Sprintf("unknown MC device %q", area), false, nil)
	}
	if c.is1E() {
		return c.read1E(ctx, area, head, points, bit)
	}
	c.serial++
	req, err := mccodec.BuildReadFrame(c.frame, c.serial, dev.Code, head, points, bit)
	if err != nil {
		return nil, driver.E(driver.ErrAddress, "read", c.cfg.Device.ID, err.Error(), false, err)
	}
	resp, err := c.tr.RoundTrip(ctx, req)
	if err != nil {
		return nil, err
	}
	return mccodec.ParseResponseFrame(c.frame, bit, resp)
}

func spanRange(span driver.ReadSpan, bit bool) (int, int) {
	min := span.Points[0].Address.Offset
	max := min
	for _, p := range span.Points {
		width := 1
		if !bit {
			width = p.Length
			if width <= 0 {
				width = registerWidth(p.DataType)
			}
		}
		if p.Address.Offset < min {
			min = p.Address.Offset
		}
		if e := p.Address.Offset + width; e > max {
			max = e
		}
	}
	return min, max
}

func registerWidth(dt model.DataType) int {
	if n := dt.Registers(); n > 0 {
		return n
	}
	return 1
}

// reqWords 计算一次写入占的字数。写请求不带点位定义，长度只能从地址与
// 数据类型自身推断：显式给了 address.length 就用它，否则按类型宽度。
func reqWords(req driver.WriteRequest) int {
	if req.Address.Length > 0 {
		return req.Address.Length
	}
	if n := req.DataType.Registers(); n > 0 {
		return n
	}
	return 1
}

func decodeSpan(span driver.ReadSpan, dev mccodec.Device, min int, data []byte) ([]driver.RawSample, error) {
	out := make([]driver.RawSample, 0, len(span.Points))
	for _, p := range span.Points {
		idx := p.Address.Offset - min
		if dev.Bit {
			if p.DataType != model.TypeBool {
				out = append(out, errSample(p.ID, driver.E(driver.ErrAddress, "decode", "",
					fmt.Sprintf("bit device %s requires bool, got %s", p.Address.Area, p.DataType), false, nil)))
				continue
			}
			if idx/8 >= len(data) {
				out = append(out, errSample(p.ID, driver.E(driver.ErrProtocol, "decode", "",
					"response shorter than requested bits", false, nil)))
				continue
			}
			out = append(out, driver.RawSample{
				PointID: p.ID,
				Value:   model.BoolValue(data[idx/8]&(1<<uint(idx%8)) != 0),
				Quality: model.QualityGood,
			})
			continue
		}

		width := p.Length
		if width <= 0 {
			width = registerWidth(p.DataType)
		}
		byteOff := idx * 2
		if byteOff+width*2 > len(data) {
			out = append(out, errSample(p.ID, driver.E(driver.ErrProtocol, "decode", "",
				"response shorter than requested words", false, nil)))
			continue
		}
		raw := data[byteOff : byteOff+width*2]

		if p.DataType == model.TypeBool {
			if p.Address.Bit < 0 || p.Address.Bit > 15 {
				out = append(out, errSample(p.ID, driver.E(driver.ErrAddress, "decode", "",
					fmt.Sprintf("bool point on word device %s needs address.bit 0..15", p.Address.Area), false, nil)))
				continue
			}
			word := binary.LittleEndian.Uint16(raw)
			out = append(out, driver.RawSample{
				PointID: p.ID,
				Value:   model.BoolValue(word&(1<<uint(p.Address.Bit)) != 0),
				Quality: model.QualityGood,
			})
			continue
		}

		v, err := value.Decode(normalizeWords(raw), p.DataType, mcOrder(p.ByteOrder))
		if err != nil {
			out = append(out, errSample(p.ID, driver.E(driver.ErrProtocol, "decode", p.ID, err.Error(), false, err)))
			continue
		}
		out = append(out, driver.RawSample{PointID: p.ID, Value: v, Quality: model.QualityGood})
	}
	return out, nil
}

// mcOrder 返回该点位使用的字序。MC 的原生布局是「字内小端、低字在前」，
// 归一化字内字节后正好对应 CDAB；用户显式配置时以配置为准。
func mcOrder(order model.ByteOrder) model.ByteOrder {
	if order == "" {
		return model.OrderCDAB
	}
	return order
}

// normalizeWords 把每个 16 位字的两个字节对调，把 MC 的线上布局
// （字内小端）转成 value 包约定的「字内大端」。
func normalizeWords(b []byte) []byte {
	out := append([]byte(nil), b...)
	for i := 0; i+1 < len(out); i += 2 {
		out[i], out[i+1] = out[i+1], out[i]
	}
	return out
}

// ---------------------------------------------------------------------------
// 写
// ---------------------------------------------------------------------------

func (c *conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()

	results := make([]driver.WriteResult, 0, len(reqs))
	var firstErr error
	for i, req := range reqs {
		if err := ctx.Err(); err != nil {
			e := driver.E(driver.ErrTimeout, "write", c.cfg.Device.ID, "context done", true, err)
			// 剩余条目必须显式标坏，不能让它们从结果里消失。
			for _, rest := range reqs[i:] {
				results = append(results, writeFail(rest, e))
			}
			return results, e
		}
		res, err := c.writeOne(ctx, req)
		results = append(results, res)
		if err != nil {
			// 链路级失败：后续每条都只会等满一次超时，必须短路并把剩余条目
			// 显式标坏。地址/权限/不支持是点级问题，继续写下一条。
			if driver.IsLinkFailure(err) {
				for _, rest := range reqs[i+1:] {
					results = append(results, writeFail(rest, err))
				}
				return results, err
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	// 逐项返回（docs §3.4）：成功的条目**不能**因为同批另一条失败而被回填
	// 上错误。回填会让调用方把一条已经写下去的点位当成失败去重发——对计数
	// 类点位就是重复累加；真正失败的那条也会淹没在一片错误里。
	return results, firstErr
}

func (c *conn) writeOne(ctx context.Context, req driver.WriteRequest) (driver.WriteResult, error) {
	area := strings.ToLower(req.Address.Area)
	dev, ok := mccodec.Lookup(area)
	if !ok {
		err := driver.E(driver.ErrAddress, "write", c.cfg.Device.ID,
			fmt.Sprintf("unknown MC device %q", area), false, nil)
		return writeFail(req, err), err
	}
	if dev.Bit {
		if c.is1E() {
			return c.writeBitDevice1E(ctx, req, dev)
		}
		return c.writeBitDevice(ctx, req, dev)
	}
	if req.DataType == model.TypeBool {
		return c.writeWordBit(ctx, req, dev)
	}
	return c.writeWords(ctx, req, dev)
}

func (c *conn) writeBitDevice(ctx context.Context, req driver.WriteRequest, dev mccodec.Device) (driver.WriteResult, error) {
	if req.DataType != model.TypeBool {
		err := driver.E(driver.ErrAddress, "write", c.cfg.Device.ID,
			fmt.Sprintf("bit device %s requires bool, got %s", req.Address.Area, req.DataType), false, nil)
		return writeFail(req, err), err
	}
	data := mccodec.PackBits([]bool{req.Value.Bool})
	return c.write(ctx, dev, req.Address.Offset, 1, true, data, req)
}

func (c *conn) writeWordBit(ctx context.Context, req driver.WriteRequest, dev mccodec.Device) (driver.WriteResult, error) {
	if req.Address.Bit < 0 || req.Address.Bit > 15 {
		err := driver.E(driver.ErrAddress, "write", c.cfg.Device.ID,
			fmt.Sprintf("bool point on word device %s needs address.bit 0..15", req.Address.Area), false, nil)
		return writeFail(req, err), err
	}
	// 读整字 → 只改目标位 → 写整字：邻位属于别的点位，不能被清零。
	data, err := c.read(ctx, strings.ToLower(req.Address.Area), req.Address.Offset, 1, false)
	if err != nil {
		return writeFail(req, err), err
	}
	if len(data) < 2 {
		err := driver.E(driver.ErrProtocol, "write", c.cfg.Device.ID, "short word read", false, nil)
		return writeFail(req, err), err
	}
	word := binary.LittleEndian.Uint16(data)
	if req.Value.Bool {
		word |= 1 << uint(req.Address.Bit)
	} else {
		word &^= 1 << uint(req.Address.Bit)
	}
	payload := make([]byte, 2)
	binary.LittleEndian.PutUint16(payload, word)
	return c.write(ctx, dev, req.Address.Offset, 1, false, payload, req)
}

func (c *conn) writeWords(ctx context.Context, req driver.WriteRequest, dev mccodec.Device) (driver.WriteResult, error) {
	words := reqWords(req)
	if words <= 0 {
		err := driver.E(driver.ErrProtocol, "write", c.cfg.Device.ID,
			fmt.Sprintf("point %q has no width", req.PointID), false, nil)
		return writeFail(req, err), err
	}
	var payload []byte
	if req.DataType == model.TypeString || req.DataType == model.TypeBytes {
		// 字符串/字节：按地址宽度补零，再转成线上字内小端。
		//
		// 超长**拒绝**而不是静默截断：`copy` 在超出 words*2 时悄悄丢尾部，
		// 调用方收到 OK 却只有前半段写进了 PLC（§3.4 规则 3「写入失败不得
		// 静默」）。与数值分支的越界检查一致。
		if len(req.Value.Text) > words*2 {
			err := driver.E(driver.ErrAddress, "write", c.cfg.Device.ID,
				fmt.Sprintf("point %q: value is %d bytes but address.length is %d words (%d bytes)",
					req.PointID, len(req.Value.Text), words, words*2), false, nil)
			return writeFail(req, err), err
		}
		raw := make([]byte, words*2)
		copy(raw, req.Value.Text)
		payload = swapWords(raw)
	} else {
		// 数值范围校验必须在编码/发报文之前：value.Encode 用强制转换落地，
		// 70000 写 int16 会静默变成 4464，1e300 写 float32 会静默变成 +Inf。
		// 写入「成功」了，设备上的值却不是调用方给的值（§3.4 规则 3）。
		if err := checkRange(req.DataType, req.Value.Num); err != nil {
			err = driver.E(driver.ErrAddress, "write", c.cfg.Device.ID,
				fmt.Sprintf("point %q: %v", req.PointID, err), false, err)
			return writeFail(req, err), err
		}
		raw, err := value.Encode(req.Value, req.DataType, mcOrder(req.ByteOrder))
		if err != nil {
			err = driver.E(driver.ErrProtocol, "write", c.cfg.Device.ID, err.Error(), false, err)
			return writeFail(req, err), err
		}
		if len(raw) > words*2 {
			err := driver.E(driver.ErrAddress, "write", c.cfg.Device.ID,
				fmt.Sprintf("point %q needs %d bytes but address has %d", req.PointID, len(raw), words*2), false, nil)
			return writeFail(req, err), err
		}
		raw = append(raw, make([]byte, words*2-len(raw))...)
		payload = swapWords(raw)
	}
	return c.write(ctx, dev, req.Address.Offset, words, false, payload, req)
}

// checkRange 拒绝越界与带小数的整数写入，以及 float32 溢出成 ±Inf / 下溢成 0。
// 与 ADS/DNP3/ENIP/FINS 的既有处理一致。
func checkRange(dt model.DataType, v float64) error {
	switch dt {
	case model.TypeInt16:
		if v != math.Trunc(v) || v < math.MinInt16 || v > math.MaxInt16 {
			return fmt.Errorf("%v 超出 int16 范围或不是整数", v)
		}
	case model.TypeUint16:
		if v != math.Trunc(v) || v < 0 || v > math.MaxUint16 {
			return fmt.Errorf("%v 超出 uint16 范围或不是整数", v)
		}
	case model.TypeInt32:
		if v != math.Trunc(v) || v < math.MinInt32 || v > math.MaxInt32 {
			return fmt.Errorf("%v 超出 int32 范围或不是整数", v)
		}
	case model.TypeUint32:
		if v != math.Trunc(v) || v < 0 || v > math.MaxUint32 {
			return fmt.Errorf("%v 超出 uint32 范围或不是整数", v)
		}
	case model.TypeInt64:
		if v != math.Trunc(v) || v < math.MinInt64 || v >= 9223372036854775808.0 {
			return fmt.Errorf("%v 超出 int64 范围或不是整数", v)
		}
	case model.TypeUint64:
		if v != math.Trunc(v) || v < 0 || v >= 18446744073709551616.0 {
			return fmt.Errorf("%v 超出 uint64 范围或不是整数", v)
		}
	case model.TypeFloat32:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("%v 不是合法的 float32 值", v)
		}
		if v != 0 {
			f := float32(v)
			if math.IsInf(float64(f), 0) || f == 0 {
				return fmt.Errorf("%v 超出 float32 可表示范围", v)
			}
		}
	case model.TypeFloat64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("%v 不是合法的 float64 值", v)
		}
	}
	return nil
}

func (c *conn) write(ctx context.Context, dev mccodec.Device, head, points int, bit bool, data []byte, req driver.WriteRequest) (driver.WriteResult, error) {
	if c.is1E() {
		if bit {
			err := driver.E(driver.ErrUnsupported, "write", c.cfg.Device.ID,
				"1E 位写走读改写，不应到达位写命令", false, nil)
			return writeFail(req, err), err
		}
		code, ok := mccodec.Lookup1E(dev.AreaKey())
		if !ok {
			err := driver.E(driver.ErrAddress, "write", c.cfg.Device.ID,
				fmt.Sprintf("MC 1E does not support device %q", dev.AreaKey()), false, nil)
			return writeFail(req, err), err
		}
		resp, err := c.write1EWords(ctx, code, head, data)
		if err != nil {
			return writeFail(req, err), err
		}
		if _, err := mccodec.ParseResponse1E(resp); err != nil {
			err = driver.E(driver.KindOf(err), "write", c.cfg.Device.ID, err.Error(), false, err)
			return writeFail(req, err), err
		}
		return driver.WriteResult{PointID: req.PointID, OK: true}, nil
	}
	c.serial++
	pkt, err := mccodec.BuildWriteFrame(c.frame, c.serial, dev.Code, head, points, bit, data)
	if err != nil {
		err = driver.E(driver.ErrAddress, "write", c.cfg.Device.ID, err.Error(), false, err)
		return writeFail(req, err), err
	}
	resp, err := c.tr.RoundTrip(ctx, pkt)
	if err != nil {
		return writeFail(req, err), err
	}
	if _, err := mccodec.ParseResponseFrame(c.frame, bit, resp); err != nil {
		return writeFail(req, err), err
	}
	return driver.WriteResult{PointID: req.PointID, OK: true, Quality: model.QualityGood}, nil
}

func swapWords(b []byte) []byte {
	out := append([]byte(nil), b...)
	for i := 0; i+1 < len(out); i += 2 {
		out[i], out[i+1] = out[i+1], out[i]
	}
	return out
}

// ---------------------------------------------------------------------------
// 错误与工具
// ---------------------------------------------------------------------------

func failed(span driver.ReadSpan, err error) []driver.RawSample {
	q := qualityOf(err)
	out := make([]driver.RawSample, 0, len(span.Points))
	for _, p := range span.Points {
		out = append(out, driver.RawSample{PointID: p.ID, Quality: q, Err: err})
	}
	return out
}

func errSample(id string, err error) driver.RawSample {
	return driver.RawSample{PointID: id, Quality: qualityOf(err), Err: err}
}

func qualityOf(err error) model.Quality {
	switch driver.KindOf(err) {
	case driver.ErrTimeout:
		return model.QualityTimeout
	case driver.ErrAddress, driver.ErrUnsupported:
		return model.QualityAddressError
	case driver.ErrDisconnected:
		return model.QualityCommError
	}
	var ec *mccodec.EndCodeError
	if ok := asEndCode(err, &ec); ok {
		switch ec.Code {
		case 0xC052, 0xC053, 0xC054, 0xC056:
			return model.QualityAddressError
		}
	}
	return model.QualityBad
}

func asEndCode(err error, target **mccodec.EndCodeError) bool {
	for err != nil {
		if e, ok := err.(*mccodec.EndCodeError); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func writeFail(req driver.WriteRequest, err error) driver.WriteResult {
	return driver.WriteResult{PointID: req.PointID, Quality: qualityOf(err), Err: err}
}

// ---------------------------------------------------------------------------
// TCP 分帧
// ---------------------------------------------------------------------------

type framing struct {
	stream transport.Stream
	frame  mccodec.Frame
}

// RoundTrip 写一条请求，按响应头里的长度读满整帧。
//
// 三种帧的头长与长度字段位置不同，必须分开处理：
//   - 3E 二进制：头 9 字节，长度在 [7:9]，单位字节；
//   - 4E 二进制：头 13 字节（多出串行号+固定值），长度在 [11:13]，单位字节；
//   - 3E ASCII ：头 18 **字符**，长度在 [14:18]（十六进制文本），单位字符。
//
// 把 ASCII 的长度当成字节数是这里最容易犯的错：18 字符的头按 9 字节读，
// 会读进半条数据段，之后每次事务都错位半个字符。
func (f *framing) RoundTrip(ctx context.Context, req []byte) ([]byte, error) {
	if dl, ok := ctx.Deadline(); ok {
		if s, ok := f.stream.(transport.DeadlineSetter); ok {
			_ = s.SetDeadline(dl)
		}
	}
	if err := f.stream.Write(req); err != nil {
		return nil, classifyNetErr("write", err)
	}
	if f.frame == mccodec.FrameASCII {
		return f.roundTripASCII(req)
	}
	return f.roundTripBinary(req)
}

// RoundTrip1E 写一条 1E 请求并按 dataBytes 定长收应答。
//
// 1E 没有长度字段：正常应答固定为 2 字节头 + dataBytes 数据；异常应答是
// 3 字节（副头部 + 结束码 + 错误码）。因此必须由调用方按请求点数告知
// dataBytes——框架层无从推断。
func (f *framing) RoundTrip1E(ctx context.Context, req []byte, dataBytes int) ([]byte, error) {
	if dl, ok := ctx.Deadline(); ok {
		if s, ok := f.stream.(transport.DeadlineSetter); ok {
			_ = s.SetDeadline(dl)
		}
	}
	if err := f.stream.Write(req); err != nil {
		return nil, classifyNetErr("write", err)
	}
	if f.frame == mccodec.Frame1EASCII {
		return f.roundTrip1EASCII(dataBytes)
	}
	return f.roundTrip1EBinary(dataBytes)
}

func (f *framing) roundTrip1EBinary(dataBytes int) ([]byte, error) {
	head, err := f.stream.ReadFull(2)
	if err != nil {
		return nil, classifyNetErr("read-header", err)
	}
	if head[0] != mccodec.Subheader1EResponseWord && head[0] != mccodec.Subheader1EResponseBit {
		// 副头部不对说明流已错位。1E 无法按长度排空，只能报协议错让上层
		// 重连——残留的定长体会在重连后随旧连接一起丢弃。
		return nil, driver.E(driver.ErrProtocol, "read", "",
			fmt.Sprintf("bad MC 1E subheader %#02x", head[0]), false, nil)
	}
	if head[1] != 0 {
		detail, err := f.stream.ReadFull(1)
		if err != nil {
			return nil, classifyNetErr("read-error-code", err)
		}
		return append(head, detail...), nil
	}
	if dataBytes <= 0 {
		return head, nil
	}
	body, err := f.stream.ReadFull(dataBytes)
	if err != nil {
		return nil, classifyNetErr("read-body", err)
	}
	return append(head, body...), nil
}

func (f *framing) roundTrip1EASCII(dataBytes int) ([]byte, error) {
	headText, err := f.stream.ReadFull(4)
	if err != nil {
		return nil, classifyNetErr("read-header", err)
	}
	head, err := decodeHexBytes(headText)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "read", "",
			fmt.Sprintf("invalid MC 1E ASCII header %q", headText), false, err)
	}
	if head[0] != mccodec.Subheader1EResponseWord && head[0] != mccodec.Subheader1EResponseBit {
		return nil, driver.E(driver.ErrProtocol, "read", "",
			fmt.Sprintf("bad MC 1E ASCII subheader %q", headText[0:2]), false, nil)
	}
	if head[1] != 0 {
		detailText, err := f.stream.ReadFull(2)
		if err != nil {
			return nil, classifyNetErr("read-error-code", err)
		}
		detail, err := decodeHexBytes(detailText)
		if err != nil {
			return nil, driver.E(driver.ErrProtocol, "read", "",
				fmt.Sprintf("invalid MC 1E ASCII error code %q", detailText), false, err)
		}
		return append(head, detail...), nil
	}
	if dataBytes <= 0 {
		return head, nil
	}
	bodyText, err := f.stream.ReadFull(dataBytes * 2)
	if err != nil {
		return nil, classifyNetErr("read-body", err)
	}
	body, err := decodeHexBytes(bodyText)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "read", "",
			"invalid MC 1E ASCII response body", false, err)
	}
	return append(head, body...), nil
}

// decodeHexBytes 把十六进制文本按「每 2 字符 1 字节」还原。
func decodeHexBytes(s []byte) ([]byte, error) {
	if len(s)%2 != 0 {
		return nil, fmt.Errorf("odd hex length %d", len(s))
	}
	out := make([]byte, 0, len(s)/2)
	for i := 0; i < len(s); i += 2 {
		v, err := hexUint(s[i : i+2])
		if err != nil {
			return nil, err
		}
		out = append(out, byte(v))
	}
	return out, nil
}

func (f *framing) roundTripASCII(req []byte) ([]byte, error) {
	const headerLen = 18
	head, err := f.stream.ReadFull(headerLen)
	if err != nil {
		return nil, classifyNetErr("read-header", err)
	}
	if string(head[0:4]) != "D000" {
		// 副头部不对说明流已错位。ASCII 帧的定界全靠头里的长度，因此仍按
		// 它把滞留数据读掉再报错，避免下一次事务从半条报文开始解析。
		if n, perr := hexUint(head[14:18]); perr == nil && n >= 4 && n <= 4096 {
			_, _ = f.stream.ReadFull(n)
		}
		return nil, driver.E(driver.ErrProtocol, "read", "",
			fmt.Sprintf("bad MC ASCII subheader %q", head[0:4]), false, nil)
	}
	dataLen, err := hexUint(head[14:18])
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "read", "",
			fmt.Sprintf("invalid MC ASCII data length %q", head[14:18]), false, err)
	}
	if dataLen < 4 || dataLen > 4096 {
		return nil, driver.E(driver.ErrProtocol, "read", "",
			fmt.Sprintf("invalid MC ASCII data length %d", dataLen), false, nil)
	}
	body, err := f.stream.ReadFull(dataLen)
	if err != nil {
		return nil, classifyNetErr("read-body", err)
	}
	return append(head, body...), nil
}

func (f *framing) roundTripBinary(req []byte) ([]byte, error) {
	headerLen, lenAt, wantSub := 9, 7, uint16(mccodec.SubheaderResponse)
	if f.frame == mccodec.Frame4E {
		headerLen, lenAt, wantSub = 13, 11, uint16(mccodec.Subheader4EResponse)
	}
	head, err := f.stream.ReadFull(headerLen)
	if err != nil {
		return nil, classifyNetErr("read-header", err)
	}
	if binary.LittleEndian.Uint16(head[0:]) != wantSub {
		// 副头部不对说明这条不是本次事务的应答（上一个请求的迟到应答、别的主站
		// 的报文、或流已经错位）。必须按长度把它的体读掉再报错，否则残留体会
		// 留在 TCP 流里，下一次请求把体当头部读，整条流从此错位——而协议错
		// 不是链路级失败，上层不会重连，于是后续每个点位都莫名其妙地协议错。
		f.drainBody(int(binary.LittleEndian.Uint16(head[lenAt:])))
		return nil, driver.E(driver.ErrProtocol, "read", "",
			fmt.Sprintf("bad MC subheader % x", head[0:2]), false, nil)
	}
	dataLen := int(binary.LittleEndian.Uint16(head[lenAt:]))
	if dataLen < 2 || dataLen > 4096 {
		return nil, driver.E(driver.ErrProtocol, "read", "",
			fmt.Sprintf("invalid MC data length %d", dataLen), false, nil)
	}
	body, err := f.stream.ReadFull(dataLen)
	if err != nil {
		return nil, classifyNetErr("read-body", err)
	}
	// 4E 的串行号必须与请求一致。不一致说明是上一轮的应答：数据本身可能
	// 完全合法，只是属于别的点位——按位置返回比超时更危险，必须判协议错。
	if f.frame == mccodec.Frame4E && len(req) >= 4 && len(body) >= 0 {
		sent := binary.LittleEndian.Uint16(req[2:4])
		got := binary.LittleEndian.Uint16(head[2:4])
		if sent != got {
			return nil, driver.E(driver.ErrProtocol, "read", "",
				fmt.Sprintf("MC 4E serial mismatch: sent %d, got %d", sent, got), false, nil)
		}
	}
	return append(head, body...), nil
}

// hexUint 解析 ASCII 长度字段（无前缀十六进制文本）。
func hexUint(b []byte) (int, error) {
	v := 0
	if len(b) == 0 {
		return 0, fmt.Errorf("empty")
	}
	for _, c := range b {
		v <<= 4
		switch {
		case c >= '0' && c <= '9':
			v += int(c - '0')
		case c >= 'a' && c <= 'f':
			v += int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v += int(c-'A') + 10
		default:
			return 0, fmt.Errorf("not hex: %q", c)
		}
	}
	return v, nil
}

func (f *framing) Close() error { return f.stream.Close() }

// drainBody 尽力读掉一条滞留报文的体。读失败时链路本身已经不可用——由随后的
// 协议错返回让上层决定重连，这里不覆盖错误。
func (f *framing) drainBody(n int) {
	if n <= 0 || n > 4096 {
		return
	}
	_, _ = f.stream.ReadFull(n)
}

func classifyNetErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if isTimeout(err) {
		return driver.E(driver.ErrTimeout, op, "", "i/o timeout", true, err)
	}
	return driver.E(driver.ErrDisconnected, op, "", "connection lost", true, err)
}

func isTimeout(err error) bool {
	type timeout interface{ Timeout() bool }
	if t, ok := err.(timeout); ok && t.Timeout() {
		return true
	}
	return false
}
