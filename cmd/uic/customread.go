package main

import (
	"context"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	customcodec "uic/internal/codec/custom"
	"uic/internal/driver"
	customdrv "uic/internal/driver/custom"
	"uic/internal/model"
	"uic/internal/transport"
)

// uic customread 是配置式原始帧的自检命令。
//
// 它存在的理由与 mbread/mcread/finsread 不同：那几个是「验证一台已知协议
// 的设备」，而这一条是**在还不知道协议的时候**用。现场拿到一台私有设备，
// 手上只有一段抓包，第一步永远是「把同一串字节发出去，看它回什么」。
//
// 因此它有两种模式：
//   - 默认：走驱动解码，证明模板、应答偏移、数据类型三者配得对；
//   - -raw：只发模板、把应答原样打成十六进制，用于比对抓包。
//
// 边界：只做单次事务，不做轮询、不做重试。
func customreadCmd(args []string) {
	fs := flag.NewFlagSet("customread", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:9000", "设备地址 host:port")
	proto := fs.String("proto", "tcp", "承载：tcp / udp")
	tpl := fs.String("read", "", "读请求模板（必填），例：01 03 {addr} {count} {crc16}")
	writeTpl := fs.String("write-tpl", "", "写请求模板，例：01 06 {addr} {data} {crc16}")
	skip := fs.Int("skip", 0, "应答里数据之前的固定字节数（定长模式=头长；变长模式=头部总长）")
	trailer := fs.Int("trailer", 0, "数据之后的固定字节数（CRC/结束符）")
	lenAt := fs.Int("len-at", -1, "长度字段在应答头里的偏移；-1=定长应答")
	lenWidth := fs.Int("len-width", 2, "长度字段宽度 1/2/4")
	lenEndian := fs.String("len-endian", "be", "长度字段字节序 be/le（与 -endian 分开）")
	lenBias := fs.Int("len-bias", 0, "要读的字节数 = 长度值 + 本值")
	writeResp := fs.Int("write-response", 0, "写入后设备回几个字节")
	offset := fs.Int("offset", 0, "数据在设备数据区中的字节偏移")
	length := fs.Int("length", 2, "读取字节数")
	typ := fs.String("type", "uint16", "数据类型：uint16/int16/uint32/int32/float32/uint64/int64/float64")
	order := fs.String("endian", "be", "数值字节序：be / le")
	write := fs.String("write", "", "写入值（十进制或 0x 十六进制）")
	raw := fs.Bool("raw", false, "原样打印请求与应答的十六进制，用于与抓包比对")
	want := fs.Int("want", 0, "配合 -raw：要收多少字节（0 表示按 -skip + -length）")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	fs.Parse(args)

	if strings.TrimSpace(*tpl) == "" {
		fmt.Fprintln(os.Stderr, "-read 必填，例：-read '01 03 {addr} {count} {crc16}'")
		os.Exit(2)
	}

	if *raw {
		customReadRaw(*addr, *proto, *tpl, *offset, *length, *skip, *trailer, *lenAt, *lenWidth,
			*lenEndian, *lenBias, *want, *timeout)
		return
	}

	dt, err := parseDataType(*typ)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}
	bo := model.ByteOrder(*order)

	ch := model.Channel{
		ID: "ch-custom", Protocol: "custom",
		Transport: model.Transport{Kind: *proto, Address: *addr},
		Timeout:   model.Duration(*timeout),
	}
	labels := map[string]string{
		"readTemplate":    *tpl,
		"responseSkip":    fmt.Sprint(*skip),
		"responseTrailer": fmt.Sprint(*trailer),
		"writeResponse":   fmt.Sprint(*writeResp),
	}
	if *lenAt >= 0 {
		labels["responseLengthAt"] = fmt.Sprint(*lenAt)
		labels["responseLengthWidth"] = fmt.Sprint(*lenWidth)
		labels["responseLengthEndian"] = *lenEndian
		labels["responseLengthBias"] = fmt.Sprint(*lenBias)
	}
	if *writeTpl != "" {
		labels["writeTemplate"] = *writeTpl
	}
	pt := model.Point{
		ID:       "value",
		Address:  model.Address{Kind: model.AddressRegister, Offset: *offset, Length: *length},
		DataType: dt, ByteOrder: bo, Enabled: true,
	}
	c, err := customdrv.New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device: model.Device{ID: "selfcheck", ChannelID: ch.ID,
			Interval: model.Duration(time.Second), Enabled: true,
			Labels: labels, Points: []model.Point{pt}},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		os.Exit(1)
	}
	defer c.Close()

	if *write != "" {
		n, err := parseNumber(*write)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			os.Exit(2)
		}
		res, err := c.Write(context.Background(), []driver.WriteRequest{{
			PointID:   "value",
			Address:   pt.Address,
			DataType:  dt,
			ByteOrder: bo,
			Value:     model.NumValue(dt, n),
		}})
		if err != nil {
			fmt.Fprintf(os.Stderr, "写入失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("写入 offset=%d 完成（ok=%v）\n", *offset, res[0].OK)
		return
	}

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{
		ID:     "read",
		Points: []driver.PointRef{{ID: "value", Address: pt.Address, DataType: dt, ByteOrder: bo}},
	}})
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取失败: %v\n", err)
		os.Exit(1)
	}
	for _, s := range samples {
		if s.Err != nil {
			fmt.Fprintf(os.Stderr, "%s 错误: %v\n", s.PointID, s.Err)
			continue
		}
		fmt.Printf("offset=%d length=%d %s = %v\n", *offset, *length, dt, s.Value)
	}
}

// customReadRaw 只发一条模板请求，把应答原样打出来。
//
// 这条路径刻意不走驱动：驱动会按 responseSkip 切片并按类型解码，而调试
// 阶段需要的恰恰是**未经解释的字节**——解码后的数字看不出「设备其实回了
// 一个错误码」。
func customReadRaw(addr, proto, tpl string, offset, length, skip, trailer, lenAt, lenWidth int,
	lenEndian string, lenBias, want int, timeout time.Duration) {
	t, err := customcodec.Parse(tpl)
	if err != nil {
		fmt.Fprintf(os.Stderr, "模板解析失败: %v\n", err)
		os.Exit(2)
	}
	req, err := t.Render(customcodec.Params{Addr: offset, Count: length, AddrWidth: 2, CountWidth: 2, Endian: binary.BigEndian})
	if err != nil {
		fmt.Fprintf(os.Stderr, "模板渲染失败: %v\n", err)
		os.Exit(2)
	}

	// 变长模式下的收帧计划：先收头，再按头里的长度收剩下的部分。
	// 计划在发请求**之前**算好，是为了让「配置错」和「对端不回」在报错里
	// 能分开——前者不该等到超时才暴露。
	var plan readPlan
	if lenAt >= 0 {
		var order binary.ByteOrder = binary.BigEndian
		switch strings.ToLower(strings.TrimSpace(lenEndian)) {
		case "be", "big":
		case "le", "little":
			order = binary.LittleEndian
		default:
			fmt.Fprintf(os.Stderr, "-len-endian 只能是 be 或 le，得到 %q\n", lenEndian)
			os.Exit(2)
		}
		if lenAt+lenWidth > skip {
			fmt.Fprintf(os.Stderr, "长度字段 [-len-at %d, 宽 %d) 落在应答头之外（-skip %d）："+
				"长度字段必须在头里，否则「先读头再按长度读体」不成立\n", lenAt, lenWidth, skip)
			os.Exit(2)
		}
		plan = readPlan{variable: true, head: skip, lenAt: lenAt, lenWidth: lenWidth,
			order: order, bias: lenBias, trailer: trailer}
	} else {
		if want <= 0 {
			want = skip + length + trailer
		}
		plan = readPlan{head: want}
	}

	fmt.Printf("请求 (%d 字节): % x\n", len(req), req)

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var resp []byte
	switch proto {
	case "udp":
		dg, err := transport.DialUDP(ctx, addr, timeout)
		if err != nil {
			fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
			os.Exit(1)
		}
		defer dg.Close()
		_ = dg.SetDeadline(time.Now().Add(timeout))
		if err := dg.Write(req); err != nil {
			fmt.Fprintf(os.Stderr, "发送失败: %v\n", err)
			os.Exit(1)
		}
		raw, err := dg.Read()
		if err != nil {
			fmt.Fprintf(os.Stderr, "接收失败: %v\n", err)
			os.Exit(1)
		}
		resp, err = plan.fromDatagram(raw)
		if err != nil {
			fmt.Fprintf(os.Stderr, "收帧失败: %v\n", err)
			os.Exit(1)
		}
	case "tcp":
		s, err := transport.DialTCP(ctx, addr, timeout)
		if err != nil {
			fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
			os.Exit(1)
		}
		defer s.Close()
		if ds, ok := s.(transport.DeadlineSetter); ok {
			_ = ds.SetDeadline(time.Now().Add(timeout))
		}
		if err := s.Write(req); err != nil {
			fmt.Fprintf(os.Stderr, "发送失败: %v\n", err)
			os.Exit(1)
		}
		resp, err = plan.readStream(s)
		if err != nil {
			fmt.Fprintf(os.Stderr, "接收失败: %v\n", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "-proto 只能是 tcp 或 udp，得到 %q\n", proto)
		os.Exit(2)
	}

	fmt.Printf("应答 (%d 字节): % x\n", len(resp), resp)
	if skip > 0 && skip <= len(resp) {
		end := len(resp) - trailer
		if end < skip {
			end = skip
		}
		fmt.Printf("跳过 %d 字节后的数据: % x\n", skip, resp[skip:end])
	}
}

// readPlan 描述「这条应答该怎么收完」。
//
// 定长模式只有一个数；变长模式要分两段收，而分两段收正是 -raw 调试最容易
// 出错的地方（头收对了、体收多了，之后每次都对不上）。所以两种模式在这里
// 用同一个结构表达，报错也走同一条路径。
type readPlan struct {
	variable bool
	head     int
	lenAt    int
	lenWidth int
	order    binary.ByteOrder
	bias     int
	trailer  int
}

// readStream 从 TCP 流上按计划收完一条应答。
func (p readPlan) readStream(s transport.Stream) ([]byte, error) {
	head, err := s.ReadFull(p.head)
	if err != nil {
		return nil, fmt.Errorf("读头部 %d 字节: %w", p.head, err)
	}
	if !p.variable {
		return head, nil
	}
	rest, err := p.rest(head)
	if err != nil {
		return nil, err
	}
	body, err := s.ReadFull(rest)
	if err != nil {
		return nil, fmt.Errorf("按长度读 %d 字节: %w", rest, err)
	}
	return append(head, body...), nil
}

// fromDatagram 从一条 UDP 报文里按计划切出应答。
func (p readPlan) fromDatagram(raw []byte) ([]byte, error) {
	if len(raw) < p.head {
		return nil, fmt.Errorf("报文 %d 字节，不足头部 %d", len(raw), p.head)
	}
	if !p.variable {
		return raw, nil
	}
	rest, err := p.rest(raw[:p.head])
	if err != nil {
		return nil, err
	}
	if len(raw) < p.head+rest {
		return nil, fmt.Errorf("报文 %d 字节，按长度需要 %d（头 %d + 体 %d）", len(raw), p.head+rest, p.head, rest)
	}
	return raw[:p.head+rest], nil
}

// rest 算出「头部之后还要收多少字节」。
func (p readPlan) rest(head []byte) (int, error) {
	if p.lenAt+p.lenWidth > len(head) {
		return 0, fmt.Errorf("长度字段 [%d,%d) 超出已读头部 %d 字节", p.lenAt, p.lenAt+p.lenWidth, len(head))
	}
	b := head[p.lenAt : p.lenAt+p.lenWidth]
	var v uint32
	switch p.lenWidth {
	case 1:
		v = uint32(b[0])
	case 2:
		v = uint32(p.order.Uint16(b))
	case 4:
		v = p.order.Uint32(b)
	default:
		return 0, fmt.Errorf("长度字段宽度只能是 1/2/4，得到 %d", p.lenWidth)
	}
	n := int(v) + p.bias
	if n < p.trailer || n > 0x10000 {
		return 0, fmt.Errorf("长度字段=%d 加 bias(%d) 得 %d，不足以覆盖尾部(%d)或超出上限",
			v, p.bias, n, p.trailer)
	}
	return n, nil
}

// parseDataType 把命令行里的类型名映射成 model.DataType。
func parseDataType(s string) (model.DataType, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "uint16", "u16", "word":
		return model.TypeUint16, nil
	case "int16", "i16":
		return model.TypeInt16, nil
	case "uint32", "u32", "dword":
		return model.TypeUint32, nil
	case "int32", "i32":
		return model.TypeInt32, nil
	case "float32", "f32", "float":
		return model.TypeFloat32, nil
	case "uint64", "u64":
		return model.TypeUint64, nil
	case "int64", "i64":
		return model.TypeInt64, nil
	case "float64", "f64", "double":
		return model.TypeFloat64, nil
	}
	return "", fmt.Errorf("-type 不支持 %q", s)
}
