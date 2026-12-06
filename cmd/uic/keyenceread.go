package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	keycodec "uic/internal/codec/keyence"
	"uic/internal/driver"
	keydrv "uic/internal/driver/keyence"
	"uic/internal/model"
)

// uic keyenceread 是基恩士（KEYENCE）KV 系列**上位链路**的自检命令。
//
// 与 mewtocolread/faconread 同理由：现场最缺「不装任何第三方软件就能自证链路
// 通」的手段。上位链路的失败模式几乎都不报错、只表现为「读不到」或「值不对」：
//
//   - 端口选错：TCP 透传是 8501，不是 8500（8500 是旧型号的另一套协议）；
//   - 串口参数不对：上位链路通常 9600/8/无/1，改成别的会「能发不能收」；
//   - 没握手：上位链路要先发 CR 收到 CC 再发业务命令，未握手时 PLC 回 E1；
//   - 继电器编号：R100 = 通道 1 位 0、MR1015 = 通道 10 位 15，末两位是位号；
//   - 数据格式：.D 是 32 位无符号、.L 是有符号 32 位，一个值占 2 字；冒然
//     按 .U 读 32 位值会只拿到低半字。
//
// 这条命令把这些变量摊开：先握手探活（读 DM0），再做一次读写。`-raw` 打出
// **线上软元件编码**（`DM200.S`、`R100`）与原始值，这正是端口/格式/继电器
// 编号出错时最需要对照的两样东西。
//
// 边界：单次读写、单台设备、不做周期轮询、不做多落点站号寻址（帧内不带站号）。
func keyencereadCmd(args []string) {
	fs := flag.NewFlagSet("keyenceread", flag.ExitOnError)

	tr := fs.String("transport", "tcp", "传输：serial（串口）| tcp（串口服务器/以太网透传）")
	addr := fs.String("addr", "127.0.0.1:8501", "PLC 地址 host[:port]（tcp）；端口省略时按 8501")
	port := fs.String("port", "/dev/ttyUSB0", "串口设备路径（serial）")
	baud := fs.Int("baud", 9600, "波特率（serial）；上位链路常见 9600")
	dataBits := fs.Int("dataBits", 8, "数据位 7|8（serial）；上位链路通常 8 位")
	parity := fs.String("parity", "none", "校验：none | even | odd（serial）；上位链路通常无校验")
	stopBits := fs.Int("stopBits", 1, "停止位 1|2（serial）；上位链路通常 1 位")
	handshake := fs.Bool("handshake", true, "是否先发握手 CR（→ CC）；有的透传网关不回应握手时用 -handshake=false")

	area := fs.String("area", "dm", "区名：继电器 r/mr/lr/cr/b/vb（offset 是通道、-bit 是位号） 字区 dm/w/em/t/c/tc/ts/cc/cs（offset 是编号）")
	offset := fs.Int("offset", 0, "继电器是通道号（R100 → -offset 1 -bit 0）；字区是编号（DM200 → 200）")
	bit := fs.Int("bit", 0, "继电器位号 0..15；字区布尔量的位号 0..15（字区数值不要给 -bit）")
	qty := fs.Int("qty", 1, "读取数量：继电器为点数；字区为值的个数（每个值占 -type 推导的字数）")
	typ := fs.String("type", "uint16", "数据类型：uint16|int16|uint32|int32|uint64|float32|float64|bool")

	write := fs.String("write", "", "写入值：数值为十进制/0x 十六进制；布尔量为 on|off|1|0")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	raw := fs.Bool("raw", false, "额外显示线上软元件编码与原始值")
	probe := fs.Bool("probe", false, "只做探活（握手 + 读 DM0），不按 -area 采集")
	fs.Parse(args)

	*tr = inferTransport(func(name string) bool { return flagSet(fs, name) }, *tr)
	if *tr != "serial" && *tr != "tcp" {
		fmt.Fprintf(os.Stderr, "-transport 必须是 serial 或 tcp，得到 %q\n", *tr)
		os.Exit(2)
	}
	dt, err := parseDataTypeFlag(*typ)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}

	areaLower := strings.ToLower(strings.TrimSpace(*area))
	a, ok := keycodec.Lookup(areaLower)
	if !ok {
		fmt.Fprintf(os.Stderr, "未知区名 %q（支持：%s）\n", areaLower, strings.Join(keycodec.Keys(), ", "))
		os.Exit(2)
	}

	ch := model.Channel{
		ID: "ch-keyence", Protocol: "keyence",
		Transport: model.Transport{
			Kind: *tr, Address: *addr, Port: *port,
			Baud: *baud, DataBits: *dataBits, Parity: *parity, StopBits: *stopBits,
		},
		Timeout: model.Duration(*timeout),
	}
	if ch.Transport.Kind == "serial" {
		ch.Transport.Address = ""
	}

	dev := model.Device{
		ID: "selfcheck", ChannelID: ch.ID, Enabled: true,
		Interval: model.Duration(time.Second),
		Timeout:  model.Duration(*timeout),
		Labels:   map[string]string{"options": fmt.Sprintf("handshake=%t", *handshake)},
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout*3)
	defer cancel()

	c, err := keydrv.New().Open(ctx, driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		fmt.Fprintln(os.Stderr, "  排查顺序：串口参数（-baud/-dataBits/-parity/-stopBits）→ 接线 → 端口（TCP 8501）→ 握手")
		os.Exit(1)
	}
	defer c.Close()

	// 探活：读 DM0。DM 是最基础的字区，出厂配置里一定存在。这一步把「物理
	// 链路 + 握手 + PLC 模式」三件事一起验证。
	if err := c.Probe(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "探活失败（读 DM0 无应答）: %v\n", err)
		fmt.Fprintln(os.Stderr, "  排查顺序：")
		fmt.Fprintln(os.Stderr, "    1. 端口：TCP 透传是 8501，不是 8500")
		fmt.Fprintln(os.Stderr, "    2. 串口参数：上位链路通常 9600/8/无/1")
		fmt.Fprintln(os.Stderr, "    3. 握手：-handshake=false 试一下（有的透传网关不回应握手）")
		os.Exit(1)
	}

	if *probe {
		if *asJSON {
			emitJSON(map[string]any{
				"transport": ch.Transport.Kind, "target": describeTarget(ch.Transport, *addr),
				"link": "up", "probe": "handshake + read DM0",
			})
			return
		}
		fmt.Printf("链路正常: %s（握手 + 读 DM0 通过）\n", describeTarget(ch.Transport, *addr))
		return
	}

	if *write != "" {
		runKeyenceWrite(ctx, c, a, *offset, *bit, dt, *write, *asJSON)
		return
	}
	runKeyenceRead(ctx, c, ch, a, *offset, *bit, *qty, dt, *asJSON, *raw)
}

func runKeyenceRead(ctx context.Context, c driver.Conn, ch model.Channel, a keycodec.Area,
	offset, bit, qty int, dt model.DataType, asJSON, raw bool) {
	span, err := keyenceReadSpan(a, offset, bit, qty, dt)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	samples, err := c.Read(ctx, []driver.ReadSpan{span})
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取失败: %v\n", err)
		os.Exit(1)
	}
	if asJSON {
		rows := make([]map[string]any, 0, len(samples))
		for _, s := range samples {
			row := map[string]any{"point": s.PointID, "quality": string(s.Quality)}
			if s.Err != nil {
				row["error"] = s.Err.Error()
			} else {
				row["value"] = s.Value.String()
			}
			rows = append(rows, row)
		}
		emitJSON(map[string]any{
			"transport": ch.Transport.Kind, "target": describeTarget(ch.Transport, ch.Transport.Address),
			"area": a.Key, "rows": rows,
		})
		return
	}

	fmt.Printf("从站 %s 区=%s（%s）\n", describeTarget(ch.Transport, ch.Transport.Address), a.Key, a.Name)
	addrByID := make(map[string]model.Address, len(span.Points))
	dtByID := make(map[string]model.DataType, len(span.Points))
	for _, p := range span.Points {
		addrByID[p.ID] = p.Address
		dtByID[p.ID] = p.DataType
	}
	for _, s := range samples {
		if s.Err != nil {
			fmt.Printf("%s 错误[%s]: %v\n", s.PointID, s.Quality, s.Err)
			continue
		}
		if raw {
			fmt.Printf("%s = %s (%s)  [线上 %s]\n",
				s.PointID, s.Value.String(), s.Quality,
				keyenceWireAddr(a, addrByID[s.PointID], dtByID[s.PointID]))
			continue
		}
		fmt.Printf("%s = %s (%s)\n", s.PointID, s.Value.String(), s.Quality)
	}
}

// keyenceReadSpan 把「区 + 偏移 + 位号 + 数量 + 类型」翻译成读 span。
//
// 继电器区是「通道×100+位号」的平面编号：从 -offset/-bit 起取 qty 个连续
// 平面编号，再拆回 (通道,位号)。字区的布尔量必须给位号（读整字取位）。
func keyenceReadSpan(a keycodec.Area, offset, bit, qty int, dt model.DataType) (driver.ReadSpan, error) {
	if qty < 1 {
		return driver.ReadSpan{}, fmt.Errorf("-qty 必须 >= 1，得到 %d", qty)
	}
	span := driver.ReadSpan{ID: "read"}
	if a.Kind == keycodec.KindBit {
		if dt != model.TypeBool {
			return driver.ReadSpan{}, fmt.Errorf("%s 是继电器（位）区，只支持 -type bool（数值请用字区）", a.Key)
		}
		if bit < 0 || bit > 15 {
			return driver.ReadSpan{}, fmt.Errorf("%s 的 -bit 必须在 0..15，得到 %d", a.Key, bit)
		}
		flat0 := offset*100 + bit
		for i := 0; i < qty; i++ {
			flat := flat0 + i
			ch, b := flat/100, flat%100
			span.Points = append(span.Points, driver.PointRef{
				ID:       fmt.Sprintf("%s%d", a.Key, flat),
				Address:  model.Address{Kind: model.AddressRegister, Area: a.Key, Offset: ch, Length: 1, Bit: b},
				DataType: model.TypeBool,
			})
		}
		return span, nil
	}
	if dt == model.TypeBool {
		if bit < 0 || bit > 15 {
			return driver.ReadSpan{}, fmt.Errorf("%s 是字区，布尔量需要 -bit 0..15，得到 %d", a.Key, bit)
		}
		for i := 0; i < qty; i++ {
			p := offset + i
			span.Points = append(span.Points, driver.PointRef{
				ID:       fmt.Sprintf("%s%d.%d", a.Key, p, bit),
				Address:  model.Address{Kind: model.AddressRegister, Area: a.Key, Offset: p, Length: 1, Bit: bit},
				DataType: model.TypeBool,
			})
		}
		return span, nil
	}
	step := dt.Registers()
	if step < 1 {
		step = 1
	}
	for i := 0; i < qty; i++ {
		off := offset + i*step
		span.Points = append(span.Points, driver.PointRef{
			ID:       fmt.Sprintf("%s%d", a.Key, off),
			Address:  model.Address{Kind: model.AddressRegister, Area: a.Key, Offset: off, Length: step, Bit: -1},
			DataType: dt,
		})
	}
	return span, nil
}

// keyenceWireAddr 给出点位在线上帧里的软元件编码（诊断对照用）。
func keyenceWireAddr(a keycodec.Area, addr model.Address, dt model.DataType) string {
	if a.Kind == keycodec.KindBit {
		return keycodec.DeviceText(a, addr.Offset, addr.Bit, keycodec.FormatNone)
	}
	if dt == model.TypeBool && addr.Bit >= 0 {
		return fmt.Sprintf("%s（取第 %d 位）", keycodec.DeviceText(a, addr.Offset, -1, keycodec.FormatH), addr.Bit)
	}
	f := keycodec.FormatU
	switch dt {
	case model.TypeInt32, model.TypeUint32, model.TypeFloat32:
		f = keycodec.FormatD
	case model.TypeInt64, model.TypeUint64, model.TypeFloat64:
		f = keycodec.FormatD
	case model.TypeInt16, model.TypeBCD16:
		f = keycodec.FormatH
	}
	return keycodec.DeviceText(a, addr.Offset, -1, f)
}

func runKeyenceWrite(ctx context.Context, c driver.Conn, a keycodec.Area,
	offset, bit int, dt model.DataType, value string, asJSON bool) {
	var req driver.WriteRequest
	if dt == model.TypeBool {
		if a.Kind != keycodec.KindBit {
			fmt.Fprintf(os.Stderr, "%s 是字区：协议没有「数据寄存器第 n 位」的原子写命令。改用 -type uint16 按整字写。\n", a.Key)
			os.Exit(2)
		}
		if bit < 0 || bit > 15 {
			fmt.Fprintf(os.Stderr, "%s 的 -bit 必须在 0..15，得到 %d\n", a.Key, bit)
			os.Exit(2)
		}
		v, err := parseOnOff(value)
		if err != nil {
			fmt.Fprintf(os.Stderr, "布尔量写入值必须是 on|off|1|0: %v\n", err)
			os.Exit(2)
		}
		req = driver.WriteRequest{
			PointID:  fmt.Sprintf("%s%d", a.Key, offset*100+bit),
			Address:  model.Address{Kind: model.AddressRegister, Area: a.Key, Offset: offset, Bit: bit, Length: 1},
			DataType: model.TypeBool,
			Value:    model.BoolValue(v),
		}
	} else {
		if a.Kind == keycodec.KindBit {
			fmt.Fprintf(os.Stderr, "%s 是继电器（位）区：不支持数值写（改用 -type bool）\n", a.Key)
			os.Exit(2)
		}
		n, err := parseMewNumber(value)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			os.Exit(2)
		}
		step := dt.Registers()
		if step < 1 {
			step = 1
		}
		req = driver.WriteRequest{
			PointID:  fmt.Sprintf("%s%d", a.Key, offset),
			Address:  model.Address{Kind: model.AddressRegister, Area: a.Key, Offset: offset, Bit: -1, Length: step},
			DataType: dt,
			Value:    model.NumValue(dt, n),
		}
	}
	runPrivateWrite(ctx, c, req, value, asJSON)
}
