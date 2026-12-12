// Package custom 实现「配置式原始帧」主站驱动：请求帧由模板拼出，应答按
// 固定偏移切片，点位按**字节偏移**寻址。
//
// # 为什么需要它
//
// 现场总有一批设备没有任何公开协议栈：说明书只有一页，能拿到的资料是一段
// 抓包。这类设备过去只能靠厂商工具或写死一个脚本。本驱动把「抓包里能直接
// 读出来的部分」变成配置：请求模板 + 地址宽度/字节序 + 应答起始偏移。
//
// # 边界（写清楚，比多支持一点更重要）
//
//   - **应答定界只支持两种**：定长（数据长度由请求决定）与长度前缀（长度字段
//     在应答头里）。两者覆盖了抓包能直接读出来的绝大多数私有协议；变长 TLV、
//     长度字段不在头部、或靠结束符定界的协议不在这里做——那需要一整套扫描
//     状态机，塞进来会变成没人维护得动的 DSL，应当走 ext 通道。
//   - **不做应答校验**：不校验 CRC、不比对回显的地址/功能码。私有设备的应答
//     校验规则千差万别，猜错会把好数据判坏；需要校验时用 ext 通道实现。
//   - **应答尾长度必须配准**（`labels.responseTrailer`）：数据之后若还有
//     CRC/结束符，必须把字节数写进配置。少读会把残留字节留在流里，下一次
//     读从半条报文开始，之后**每次都整体错位**——而错位后解出来的仍然是
//     合法数值，既不报错也不超时。同理，`labels.writeResponse` 配 0 而设备
//     实际有回包时也会这样错位。这两条都写在配置帮助里，不靠运行期猜。
//   - **长度字段只认「头部之内」**：长度前缀模式下先读 `responseSkip` 字节的
//     头，从头部取长度，再按它读剩余字节。长度字段落在数据区里的协议做不到
//     「先读头再决定读多少」，配置期直接拒绝。
//
// # 与 Modbus 的关系
//
// 它不是 Modbus 的替代品：Modbus 有事务号、异常码、批量上限，这些是协议
// 语义，本驱动一概没有。它只负责「把这段字节发出去、把那段字节收回来」。
package custom

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	customcodec "uic/internal/codec/custom"
	"uic/internal/codec/value"
	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/transport"
)

// Dialer 允许测试注入内存链路（TCP）。
type Dialer func(ctx context.Context, addr string, timeout time.Duration) (transport.Stream, error)

// DatagramDialer 允许测试注入内存报文通道（UDP）。
type DatagramDialer func(ctx context.Context, addr string, timeout time.Duration) (transport.Datagram, error)

// Driver 是配置式原始帧驱动。
type Driver struct {
	dialTCP Dialer
	dialUDP DatagramDialer
}

// New 返回使用真实 TCP/UDP 的驱动。
func New() *Driver {
	return &Driver{
		dialTCP: func(ctx context.Context, addr string, timeout time.Duration) (transport.Stream, error) {
			return transport.DialTCP(ctx, addr, timeout)
		},
		dialUDP: func(ctx context.Context, addr string, timeout time.Duration) (transport.Datagram, error) {
			return transport.DialUDP(ctx, addr, timeout)
		},
	}
}

// NewWithDialers 返回注入链路的驱动（测试用）。任一为 nil 时对应传输不可用。
func NewWithDialers(tcp Dialer, udp DatagramDialer) *Driver {
	return &Driver{dialTCP: tcp, dialUDP: udp}
}

// Meta 声明能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "custom",
		Name:         "自定义原始帧（配置式）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp", "udp"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read:        driver.CapSupported,
			Write:       driver.CapSupported,
			Subscribe:   driver.CapUnsupported,
			Browse:      driver.CapUnsupported,
			Discovery:   driver.CapUnsupported,
			MultiRead:   driver.CapSupported,
			BitAccess:   driver.CapUnsupported,
			StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "地址", Type: "string", Required: true,
				Placeholder: "192.168.1.10:9000", Scope: "channel"},
			{Name: "labels.readTemplate", Label: "读请求模板", Type: "string", Required: true,
				Scope:       "device",
				Placeholder: "01 03 {addr} {count} {crc16}",
				Help:        "十六进制字节，可夹占位符：{addr} 起始地址、{count} 数量、{crc16} CRC-16/MODBUS（低字节在前）、{sum8} 累加和"},
			{Name: "labels.writeTemplate", Label: "写请求模板", Type: "string", Scope: "device",
				Placeholder: "01 06 {addr} {data} {crc16}",
				Help:        "留空则本设备不可写（写操作会明确报错，不静默丢弃）"},
			{Name: "labels.addrWidth", Label: "地址宽度", Type: "enum", Default: "2", Scope: "device",
				Enum: []string{"1", "2", "4"}, Help: "地址字段占几个字节"},
			{Name: "labels.countWidth", Label: "数量宽度", Type: "enum", Default: "2", Scope: "device",
				Enum: []string{"1", "2", "4"}, Help: "数量字段占几个字节"},
			{Name: "labels.numEndian", Label: "数值字节序", Type: "enum", Default: "be", Scope: "device",
				Enum: []string{"be", "le"}, Help: "地址与数量字段的字节序"},
			{Name: "labels.responseSkip", Label: "应答头长度", Type: "int", Default: 0, Scope: "device",
				Help: "应答里数据之前的固定字节数（地址/功能码/字节数等）"},
			{Name: "labels.responseLengthAt", Label: "长度字段偏移", Type: "int", Default: -1, Scope: "device",
				Help: "-1=定长应答（数据长度由请求决定）；>=0 表示应答头里第几个字节起是长度字段。" +
					"必须落在应答头（responseSkip）之内"},
			{Name: "labels.responseLengthWidth", Label: "长度字段宽度", Type: "enum", Default: "2", Scope: "device",
				Enum: []string{"1", "2", "4"}},
			{Name: "labels.responseLengthEndian", Label: "长度字段字节序", Type: "enum", Default: "be", Scope: "device",
				Enum: []string{"be", "le"},
				Help: "与 numEndian 分开配：不少私有协议的地址是大端、长度却是小端"},
			{Name: "labels.responseLengthBias", Label: "长度字段修正", Type: "int", Default: 0, Scope: "device",
				Help: "要读的字节数 = 长度值 + 本值。长度=数据字节数且尾部 2 字节 CRC 时填 2；" +
					"长度=整帧长度时填 -responseSkip；长度就是数据字节数时填 0"},
			{Name: "labels.responseTrailer", Label: "应答尾长度", Type: "int", Default: 0, Scope: "device",
				Help: "数据之后的固定字节数（CRC/结束符等）。**必须配准**：少读会把残留字节留在流里，" +
					"下一次读整体错位，而错位后的值仍然合法、不会报错"},
			{Name: "labels.writeResponse", Label: "写应答长度", Type: "int", Default: 0, Scope: "device",
				Help: "写入后设备回几个字节；必须与实际一致，配 0 而设备有回包会让后续读错位。" +
					"配了 responseLengthAt 时这里只区分「有应答(>0)」与「无应答(0)」，实际读多少由长度字段决定"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.offset", Label: "字节偏移", Type: "int", Required: true, Scope: "point",
				Help: "数据在设备数据区中的字节偏移；一次读会覆盖 [最小偏移, 最大偏移+宽度)"},
			{Name: "address.length", Label: "字节数", Type: "int", Scope: "point",
				Help: "留空按数据类型宽度推导"},
		},
		Description: "用配置拼出私有协议请求帧、按固定偏移取应答数据。适合抓包能直接读出帧结构的设备。" +
			"应答定界支持定长（数据长度由请求决定）与长度前缀（长度字段在应答头里）两种；" +
			"变长 TLV、长度字段不在头部、或需要应答校验的协议请用 ext 通道实现 vendor codec。",
	}
}

// options 是解析后的设备级配置。
type options struct {
	readTpl       *customcodec.Template
	writeTpl      *customcodec.Template
	addrWidth     int
	countWidth    int
	endian        binary.ByteOrder
	responseSkip  int
	responseTrail int
	writeResponse int

	// 长度前缀应答（lenAt >= 0 时启用）。长度字段必须落在 responseSkip
	// 覆盖的头部里——那是唯一能在「还不知道应答有多长」时先读到的字节。
	lenAt     int
	lenWidth  int
	lenEndian binary.ByteOrder
	lenBias   int
}

func parseOptions(dev model.Device) (options, error) {
	o := options{addrWidth: 2, countWidth: 2, endian: binary.BigEndian,
		lenAt: -1, lenWidth: 2, lenEndian: binary.BigEndian}
	raw := strings.TrimSpace(dev.Labels["readTemplate"])
	if raw == "" {
		return o, fmt.Errorf("labels.readTemplate 必填（例：01 03 {addr} {count} {crc16}）")
	}
	tpl, err := customcodec.Parse(raw)
	if err != nil {
		return o, err
	}
	o.readTpl = tpl
	if w := strings.TrimSpace(dev.Labels["writeTemplate"]); w != "" {
		wt, err := customcodec.Parse(w)
		if err != nil {
			return o, fmt.Errorf("writeTemplate: %w", err)
		}
		o.writeTpl = wt
	}
	if v := strings.TrimSpace(dev.Labels["addrWidth"]); v != "" {
		n, err := parseIntEnum(v, 1, 2, 4)
		if err != nil {
			return o, fmt.Errorf("addrWidth: %w", err)
		}
		o.addrWidth = n
	}
	if v := strings.TrimSpace(dev.Labels["countWidth"]); v != "" {
		n, err := parseIntEnum(v, 1, 2, 4)
		if err != nil {
			return o, fmt.Errorf("countWidth: %w", err)
		}
		o.countWidth = n
	}
	switch strings.ToLower(strings.TrimSpace(dev.Labels["numEndian"])) {
	case "", "be", "big":
		o.endian = binary.BigEndian
	case "le", "little":
		o.endian = binary.LittleEndian
	default:
		return o, fmt.Errorf("numEndian 只能是 be 或 le")
	}
	if v := strings.TrimSpace(dev.Labels["responseSkip"]); v != "" {
		n, err := parseIntEnum(v, 0, 0x10000)
		if err != nil {
			return o, fmt.Errorf("responseSkip: %w", err)
		}
		o.responseSkip = n
	}
	if v := strings.TrimSpace(dev.Labels["responseTrailer"]); v != "" {
		n, err := parseIntEnum(v, 0, 0x10000)
		if err != nil {
			return o, fmt.Errorf("responseTrailer: %w", err)
		}
		o.responseTrail = n
	}
	if v := strings.TrimSpace(dev.Labels["responseLengthAt"]); v != "" {
		n, err := parseIntEnum(v, -1, 0x10000)
		if err != nil {
			return o, fmt.Errorf("responseLengthAt: %w", err)
		}
		o.lenAt = n
	}
	if v := strings.TrimSpace(dev.Labels["responseLengthWidth"]); v != "" {
		n, err := parseIntEnum(v, 1, 4, 1, 2, 4)
		if err != nil {
			return o, fmt.Errorf("responseLengthWidth: %w", err)
		}
		o.lenWidth = n
	}
	switch strings.ToLower(strings.TrimSpace(dev.Labels["responseLengthEndian"])) {
	case "", "be", "big":
		o.lenEndian = binary.BigEndian
	case "le", "little":
		o.lenEndian = binary.LittleEndian
	default:
		return o, fmt.Errorf("responseLengthEndian 只能是 be 或 le")
	}
	if v := strings.TrimSpace(dev.Labels["responseLengthBias"]); v != "" {
		n := 0
		if _, err := fmt.Sscanf(v, "%d", &n); err != nil {
			return o, fmt.Errorf("responseLengthBias: %q 不是整数", v)
		}
		o.lenBias = n
	}
	if o.lenAt >= 0 {
		// 长度字段必须能被头部读到：否则「先读头再按长度读体」这套逻辑
		// 根本不成立，配置会一直超时而不是给出一个能看懂的错误。
		if o.lenAt+o.lenWidth > o.responseSkip {
			return o, fmt.Errorf("responseLengthAt(%d)+宽度(%d) 超出应答头长度 responseSkip(%d)：长度字段必须在头部里",
				o.lenAt, o.lenWidth, o.responseSkip)
		}
	}
	if v := strings.TrimSpace(dev.Labels["writeResponse"]); v != "" {
		n, err := parseIntEnum(v, 0, 0x10000)
		if err != nil {
			return o, fmt.Errorf("writeResponse: %w", err)
		}
		o.writeResponse = n
	}
	return o, nil
}

func parseIntEnum(s string, lo, hi int, extra ...int) (int, error) {
	n := 0
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		return 0, fmt.Errorf("%q 不是整数", s)
	}
	ok := n >= lo && n <= hi
	for _, e := range extra {
		if n == e {
			ok = true
		}
	}
	if !ok {
		return 0, fmt.Errorf("%d 超出允许范围", n)
	}
	return n, nil
}

// pointState 是一个点位的字节布局。
type pointState struct {
	id     string
	offset int
	length int
	dt     model.DataType
	order  model.ByteOrder
}

// conn 是一条自定义协议连接。
type conn struct {
	deviceID string
	opt      options

	stream transport.Stream
	dgram  transport.Datagram

	mu     sync.Mutex
	points []pointState
	closed bool

	// udpBuf 暂存「已读进内存但还没被消费」的报文余量。
	//
	// UDP 一次 Read 拿到的是一整条报文，而长度前缀模式要分两次「读」：先读头、
	// 再按长度读体。若两次都直接 Read 报文，第二次会等一条永远不会来的报文
	// （对端一条请求只回一条应答），表现为每次读都超时——而不是报错。
	// 因此第一次把整条报文收下，后续的「读」从余量里切。
	udpBuf []byte
}

// Open 建链并解析模板。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	t := cfg.Channel.Transport
	if t.Kind != "tcp" && t.Kind != "udp" {
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			fmt.Sprintf("custom requires tcp or udp transport, got %q", t.Kind), false, nil)
	}
	if strings.TrimSpace(t.Address) == "" {
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			"transport.address required (host:port)", false, nil)
	}
	opt, err := parseOptions(cfg.Device)
	if err != nil {
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID, err.Error(), false, nil)
	}

	pts := make([]pointState, 0, len(cfg.Device.Points))
	for _, p := range cfg.Device.Points {
		if !p.Enabled {
			continue
		}
		if p.Address.Kind != model.AddressRegister {
			return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
				fmt.Sprintf("point %q: custom requires register addresses", p.ID), false, nil)
		}
		if p.Address.Offset < 0 {
			return nil, driver.E(driver.ErrAddress, "open", cfg.Device.ID,
				fmt.Sprintf("point %q: 字节偏移不能为负", p.ID), false, nil)
		}
		// 宽度按**字节**推导，与 s7 同语义：本协议的应答是按字节切的，
		// 用 Point.Length()（寄存器个数）会把 float32 当成 2 字节读。
		n := p.Address.Length
		if n <= 0 {
			n = p.DataType.Bytes()
		}
		if n <= 0 {
			return nil, driver.E(driver.ErrAddress, "open", cfg.Device.ID,
				fmt.Sprintf("point %q: 无法推导字节数，请填 address.length", p.ID), false, nil)
		}
		pts = append(pts, pointState{id: p.ID, offset: p.Address.Offset, length: n,
			dt: p.DataType, order: p.ByteOrder})
	}
	if len(pts) == 0 {
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			"device has no enabled points", false, nil)
	}

	c := &conn{deviceID: cfg.Device.ID, opt: opt, points: pts}
	switch t.Kind {
	case "tcp":
		stream, err := d.dialTCP(ctx, t.Address, cfg.Channel.EffectiveTimeout())
		if err != nil {
			return nil, driver.E(driver.ErrDisconnected, "dial", cfg.Device.ID,
				fmt.Sprintf("connect %s failed", t.Address), true, err)
		}
		c.stream = stream
	case "udp":
		dg, err := d.dialUDP(ctx, t.Address, cfg.Channel.EffectiveTimeout())
		if err != nil {
			return nil, driver.E(driver.ErrDisconnected, "dial", cfg.Device.ID,
				fmt.Sprintf("connect udp %s failed", t.Address), true, err)
		}
		c.dgram = dg
	}
	return c, nil
}

// Probe 读第一个点位的 1 个字节，验证模板与应答偏移能对上。
func (c *conn) Probe(ctx context.Context) error {
	min := c.points[0].offset
	_, err := c.roundTrip(ctx, min, 1)
	return err
}

// Close 关闭链路。
func (c *conn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	if c.stream != nil {
		return c.stream.Close()
	}
	if c.dgram != nil {
		return c.dgram.Close()
	}
	return nil
}

// roundTrip 发送一次读请求并返回数据区（已跳过 responseSkip、去掉尾部）。
//
// 两种定界方式：
//   - 定长：数据长度由**请求**决定（count），读完 skip+count+trailer 即可；
//   - 长度前缀：先读头部，从头部取出长度字段，再按它读完剩余字节。
//
// 后者之所以必须拆成两次读，是因为在读到头部之前根本不知道应答有多长；
// 这也是「先读一段、再决定读多少」在 TCP 上的唯一正确形态。
func (c *conn) roundTrip(ctx context.Context, addr, count int) ([]byte, error) {
	req, err := c.opt.readTpl.Render(customcodec.Params{
		Addr: addr, Count: count,
		AddrWidth: c.opt.addrWidth, CountWidth: c.opt.countWidth, Endian: c.opt.endian,
	})
	if err != nil {
		return nil, driver.E(driver.ErrAddress, "read", c.deviceID, err.Error(), false, err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, driver.E(driver.ErrDisconnected, "read", c.deviceID, "connection closed", true, nil)
	}
	// 一条请求只对应一条应答。上一次事务若留下余量（对端回的字节比驱动认的
	// 多），说明 responseTrailer / responseSkip 配小了；留着会被当成新应答的
	// 开头，让之后每次读都整体错位。这里清掉，让错位停在当次。
	c.udpBuf = nil
	if err := c.sendLocked(ctx, req); err != nil {
		return nil, err
	}
	if c.opt.lenAt >= 0 {
		return c.readLengthPrefixedLocked(ctx, count)
	}

	// 应答 = 头部 + 数据 + 尾部。尾部（CRC、结束符等）必须一起读掉：
	// 少读它，残留字节会留在 TCP 流里，下一次事务把尾部当成应答头，从此
	// **每次读都整体错位**——而错位后解出来的仍然是合法数值，不会报错。
	want := c.opt.responseSkip + count + c.opt.responseTrail
	if want <= 0 || want > 0x10000 {
		return nil, driver.E(driver.ErrUnsupported, "read", c.deviceID,
			fmt.Sprintf("应答长度 %d 不合理（responseSkip=%d, count=%d, responseTrailer=%d）",
				want, c.opt.responseSkip, count, c.opt.responseTrail), false, nil)
	}
	raw, err := c.readLocked(ctx, want)
	if err != nil {
		return nil, err
	}
	return raw[c.opt.responseSkip : c.opt.responseSkip+count], nil
}

// readLengthPrefixedLocked 按头部里的长度字段读完整条应答，返回数据区。
//
// 调用前请求已经发出、c.mu 已被持有。
func (c *conn) readLengthPrefixedLocked(ctx context.Context, count int) ([]byte, error) {
	head, err := c.readLocked(ctx, c.opt.responseSkip)
	if err != nil {
		return nil, err
	}
	lenVal, err := decodeLen(head[c.opt.lenAt:c.opt.lenAt+c.opt.lenWidth], c.opt.lenEndian)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "read", c.deviceID, err.Error(), false, err)
	}
	// rest = 头部之后还要读的字节数（**含**尾部）。
	//
	// bias 是这里唯一需要人填的东西，因为它取决于「长度字段到底在数什么」：
	// 数的是数据字节数、整帧长度、还是不含校验的数据长度，各厂商都不一样。
	// 用「要读的字节数 = 长度值 + bias」一个式子覆盖全部三种：
	//   长度=数据字节数、尾部 2 字节 CRC → bias=+2
	//   长度=整帧长度                    → bias=-responseSkip
	//   长度=数据字节数、无尾部          → bias=0
	rest := lenVal + c.opt.lenBias
	if rest < c.opt.responseTrail || rest > 0x10000 {
		// 长度值算出来的数据区是负数或过大，说明 bias 或字段位置配错了。
		// 直接报错而不是「尽力读一点」：读少了错位、读多了阻塞，两种都
		// 比一个能看懂的配置错误更难查。
		return nil, driver.E(driver.ErrProtocol, "read", c.deviceID,
			fmt.Sprintf("应答长度字段=%d，加 bias(%d) 后为 %d，不足以覆盖尾部(%d)或超出上限",
				lenVal, c.opt.lenBias, rest, c.opt.responseTrail), false, nil)
	}
	body, err := c.readLocked(ctx, rest)
	if err != nil {
		return nil, err
	}
	dataLen := rest - c.opt.responseTrail
	if count > 0 && dataLen < count {
		return nil, driver.E(driver.ErrProtocol, "read", c.deviceID,
			fmt.Sprintf("应答数据区只有 %d 字节，少于请求的 %d 字节", dataLen, count), false, nil)
	}
	return body[:dataLen], nil
}

// decodeLen 按宽度与字节序解出长度字段。
func decodeLen(b []byte, order binary.ByteOrder) (int, error) {
	switch len(b) {
	case 1:
		return int(b[0]), nil
	case 2:
		return int(order.Uint16(b)), nil
	case 4:
		v := order.Uint32(b)
		if v > 0x7FFFFFFF {
			return 0, fmt.Errorf("长度字段 %d 超出可解析范围", v)
		}
		return int(v), nil
	}
	return 0, fmt.Errorf("长度字段宽度只能是 1/2/4，得到 %d", len(b))
}

// sendLocked 把请求写出去。调用方持有 c.mu。
func (c *conn) sendLocked(ctx context.Context, req []byte) error {
	if c.stream != nil {
		if dl, ok := ctx.Deadline(); ok {
			if s, ok := c.stream.(transport.DeadlineSetter); ok {
				_ = s.SetDeadline(dl)
			}
		}
		if err := c.stream.Write(req); err != nil {
			return classifyNetErr("write", err)
		}
		return nil
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = c.dgram.SetDeadline(dl)
	}
	if err := c.dgram.Write(req); err != nil {
		return classifyNetErr("write", err)
	}
	return nil
}

// readLocked 读满 n 字节（UDP 下是一条报文，不足即判协议错）。
// 调用方持有 c.mu。
func (c *conn) readLocked(ctx context.Context, n int) ([]byte, error) {
	if c.stream != nil {
		out, err := c.stream.ReadFull(n)
		if err != nil {
			return nil, classifyNetErr("read", err)
		}
		return out, nil
	}
	// 先把上一次报文没用完的余量消费掉，再决定要不要收新报文。
	if len(c.udpBuf) == 0 {
		raw, err := c.dgram.Read()
		if err != nil {
			return nil, classifyNetErr("read", err)
		}
		c.udpBuf = raw
	}
	if len(c.udpBuf) < n {
		return nil, driver.E(driver.ErrProtocol, "read", c.deviceID,
			fmt.Sprintf("应答 %d 字节，不足 %d", len(c.udpBuf), n), false, nil)
	}
	out := c.udpBuf[:n]
	c.udpBuf = c.udpBuf[n:]
	return out, nil
}

// exchange 发送 req 并收完这条应答（写路径用；读路径走 roundTrip）。
//
// want 是「设备会回几个字节」，语义随定界模式变：
//   - 定长模式：就是要读的字节数，<=0 表示设备不应答；
//   - 长度前缀模式：只有 >0 / <=0 有意义（有应答 / 没有应答），实际读多少
//     由应答头里的长度字段决定。
//
// 为什么长度前缀模式下不按 want 硬读：同一台设备的读写应答几乎必然是同一种
// 定界方式（固件里通常就是同一个打包函数）。按固定字节数读一条变长应答，
// 读少了残留字节留在流里，之后每次读都整体错位——正是读路径已经修过的那个
// 失败模式，不该在写路径上再留一份。
func (c *conn) exchange(ctx context.Context, req []byte, want int) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, driver.E(driver.ErrDisconnected, "exchange", c.deviceID, "connection closed", true, nil)
	}
	c.udpBuf = nil
	if err := c.sendLocked(ctx, req); err != nil {
		return nil, err
	}
	if want <= 0 {
		return nil, nil
	}
	if c.opt.lenAt >= 0 {
		return c.readLengthPrefixedLocked(ctx, 0)
	}
	return c.readLocked(ctx, want)
}

// Read 按 span 读：一次事务覆盖 [min, max+width)。
func (c *conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	var out []driver.RawSample
	var firstErr error
	good := 0
	for _, span := range spans {
		samples, err := c.readSpan(ctx, span)
		out = append(out, samples...)
		for _, s := range samples {
			if s.Err == nil {
				good++
			} else if firstErr == nil {
				firstErr = s.Err
			}
		}
		if err != nil {
			if driver.IsLinkFailure(err) {
				return out, err
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return out, driver.PartialReadError(good, firstErr)
}

func (c *conn) readSpan(ctx context.Context, span driver.ReadSpan) ([]driver.RawSample, error) {
	if len(span.Points) == 0 {
		return nil, nil
	}
	byID := make(map[string]pointState, len(c.points))
	for _, p := range c.points {
		byID[p.id] = p
	}
	min, max := 0, 0
	first := true
	for _, ref := range span.Points {
		p, ok := byID[ref.ID]
		if !ok {
			continue
		}
		if first {
			min, max, first = p.offset, p.offset+p.length, false
			continue
		}
		if p.offset < min {
			min = p.offset
		}
		if p.offset+p.length > max {
			max = p.offset + p.length
		}
	}
	if first {
		return nil, nil
	}
	data, err := c.roundTrip(ctx, min, max-min)
	if err != nil {
		return errSamples(span, byID, err), err
	}
	out := make([]driver.RawSample, 0, len(span.Points))
	for _, ref := range span.Points {
		p, ok := byID[ref.ID]
		if !ok {
			out = append(out, driver.RawSample{PointID: ref.ID, Quality: model.QualityBad,
				Err: driver.E(driver.ErrAddress, "decode", c.deviceID,
					"point not configured for this device", false, nil)})
			continue
		}
		off := p.offset - min
		if off+p.length > len(data) {
			out = append(out, driver.RawSample{PointID: ref.ID, Quality: model.QualityBad,
				Err: driver.E(driver.ErrProtocol, "decode", c.deviceID,
					"应答短于点位需要的字节数", false, nil)})
			continue
		}
		v, err := value.Decode(data[off:off+p.length], p.dt, p.order)
		if err != nil {
			out = append(out, driver.RawSample{PointID: ref.ID, Quality: model.QualityBad,
				Err: driver.E(driver.ErrProtocol, "decode", c.deviceID, err.Error(), false, err)})
			continue
		}
		out = append(out, driver.RawSample{PointID: ref.ID, Value: v, Quality: model.QualityGood})
	}
	return out, nil
}

func errSamples(span driver.ReadSpan, byID map[string]pointState, err error) []driver.RawSample {
	out := make([]driver.RawSample, 0, len(span.Points))
	for _, ref := range span.Points {
		out = append(out, driver.RawSample{PointID: ref.ID, Quality: model.QualityBad, Err: err})
	}
	return out
}

// Write 逐条写。没有 writeTemplate 的设备直接报错，不静默丢弃。
func (c *conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	if c.opt.writeTpl == nil {
		err := driver.E(driver.ErrUnsupported, "write", c.deviceID,
			"未配置 labels.writeTemplate，本设备不可写", false, nil)
		out := make([]driver.WriteResult, 0, len(reqs))
		for _, r := range reqs {
			out = append(out, driver.WriteResult{PointID: r.PointID, Quality: model.QualityBad, Err: err})
		}
		return out, err
	}
	out := make([]driver.WriteResult, 0, len(reqs))
	var firstErr error
	for _, r := range reqs {
		res, err := c.writeOne(ctx, r)
		out = append(out, res)
		if err != nil {
			if driver.IsLinkFailure(err) {
				return out, err
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return out, firstErr
}

func (c *conn) writeOne(ctx context.Context, r driver.WriteRequest) (driver.WriteResult, error) {
	payload, err := value.Encode(r.Value, r.DataType, r.ByteOrder)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID, err.Error(), false, err)
		return driver.WriteResult{PointID: r.PointID, Quality: model.QualityBad, Err: e}, e
	}
	pkt, err := c.opt.writeTpl.Render(customcodec.Params{
		Addr: r.Address.Offset, Count: len(payload), Data: payload,
		AddrWidth: c.opt.addrWidth, CountWidth: c.opt.countWidth, Endian: c.opt.endian,
	})
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.deviceID, err.Error(), false, err)
		return driver.WriteResult{PointID: r.PointID, Quality: model.QualityBad, Err: e}, e
	}
	if _, err := c.exchange(ctx, pkt, c.opt.writeResponse); err != nil {
		return driver.WriteResult{PointID: r.PointID, Quality: model.QualityBad, Err: err}, err
	}
	return driver.WriteResult{PointID: r.PointID, OK: true, Quality: model.QualityGood}, nil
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
	var t timeout
	if errors.As(err, &t) && t.Timeout() {
		return true
	}
	return false
}
