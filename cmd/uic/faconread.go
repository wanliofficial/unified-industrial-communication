package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	faconcodec "uic/internal/codec/facon"
	"uic/internal/driver"
	facondrv "uic/internal/driver/facon"
	"uic/internal/model"
)

// uic faconread 是永宏（FATEK）FBs 系列 FACON 协议的**自检**命令。
//
// 与 mewtocolread/mcread 同理由：现场最缺「不装任何第三方软件就能自证链路
// 通」的手段。FACON 的失败模式几乎都不报错、只表现为「读不到」或「值不对」：
//
//   - 串口参数不对：出厂多为 9600/7/偶/2，改成 8/无校验会「能发不能收」；
//   - 站号配错：PLC 听懂了但不回答，主站只看到超时；帧里站号是**两位十六
//     进制**，站号 16 在线上是 "10"，不是 "16"；
//   - 地址空间搞混：位区 X/Y/M/S/T/C 的 offset 是**点号**（命令 44/45），
//     字区 D/R/RT/RC/F 的 offset 是**字号**（命令 46/47）。同一个数字在两套
//     空间里指的不是同一样东西；
//   - 字内字节序：FACON 是**高字节在前**，跨协议迁移时最容易按低字节在前
//     去读，值「看起来有」但高低半字颠倒。
//
// 这条命令把这些变量摊开：先探活（读 D0），再做一次读写。`-raw` 打出**线上
// 地址编码**（`M0100`、`D00012`、`WY0008`）与原始字值，这正是「点号 vs 字号」
// 混淆、进制与字节序出错时最需要对照的两样东西。
//
// 边界：单次读写、单台设备、不做周期轮询、不做 32 位寄存器的专用文法
// （32 位点位由两个连续 16 位字承载，宽度由 -type 推导）。
func faconreadCmd(args []string) {
	fs := flag.NewFlagSet("faconread", flag.ExitOnError)

	// 承载：现场串口是常态，调试时常用串口服务器（TCP 透传）。
	tr := fs.String("transport", "tcp", "传输：serial（串口）| tcp（串口服务器/以太网透传）")
	addr := fs.String("addr", "127.0.0.1:5000", "PLC 地址 host[:port]（tcp）；端口省略时按 5000")
	port := fs.String("port", "/dev/ttyUSB0", "串口设备路径（serial）")
	baud := fs.Int("baud", 9600, "波特率（serial）；FBs 出厂多为 9600")
	dataBits := fs.Int("dataBits", 7, "数据位 7|8（serial）；编程口出厂为 7 位")
	parity := fs.String("parity", "even", "校验：none | even | odd（serial）；编程口出厂为偶校验")
	stopBits := fs.Int("stopBits", 2, "停止位 1|2（serial）；编程口出厂为 2 位")

	// 站号是数值身份 1..254，帧内编两位十六进制（16 号在线上是 "10"）。
	station := fs.Int("station", 1, "PLC 站号 1..254（帧内编两位十六进制）；必须与 PLC 通讯设置一致")

	// 点位：区名 + 偏移（点号或字号）+ 位号。
	area := fs.String("area", "d", "区名：位区 x/y/m/s/t/c（offset 是点号） 字区 d/r/rt/rc/f（offset 是字号）")
	offset := fs.Int("offset", 0, "位区是点号（M100 → 100）；字区是字号（D12 → 12）")
	bit := fs.Int("bit", -1, "位号 0..15：仅字区上的布尔量使用（d:12.3）；位区的布尔量不要给 -bit")
	qty := fs.Int("qty", 1, "读取数量：位区为点数；字区为值的个数（每个值占 -type 推导的字数）")
	typ := fs.String("type", "uint16", "数据类型：uint16|int16|uint32|int32|uint64|float32|float64|bool")

	write := fs.String("write", "", "写入值：数值为十进制/0x 十六进制；布尔量为 on|off|1|0")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	raw := fs.Bool("raw", false, "额外显示线上地址编码与原始字值（十六进制）")
	probe := fs.Bool("probe", false, "只做探活（读 D0），不按 -area 采集")
	fs.Parse(args)

	*tr = inferTransport(func(name string) bool { return flagSet(fs, name) }, *tr)
	if *tr != "serial" && *tr != "tcp" {
		fmt.Fprintf(os.Stderr, "-transport 必须是 serial 或 tcp，得到 %q\n", *tr)
		os.Exit(2)
	}
	if *station < 1 || *station > 254 {
		fmt.Fprintf(os.Stderr, "-station 必须在 1..254 之间，得到 %d\n", *station)
		os.Exit(2)
	}
	dt, err := parseDataTypeFlag(*typ)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}

	areaLower := strings.ToLower(strings.TrimSpace(*area))
	a, ok := faconcodec.Lookup(areaLower)
	if !ok {
		fmt.Fprintf(os.Stderr, "未知区名 %q（支持：%s）\n", areaLower, strings.Join(faconcodec.Keys(), ", "))
		os.Exit(2)
	}

	ch := model.Channel{
		ID: "ch-facon", Protocol: "facon",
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
		UnitID:   *station,
		Interval: model.Duration(time.Second),
		Timeout:  model.Duration(*timeout),
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout*3)
	defer cancel()

	c, err := facondrv.New().Open(ctx, driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		fmt.Fprintln(os.Stderr, "  排查顺序：串口参数（-baud/-dataBits/-parity/-stopBits）→ 接线 → 站号（-station）")
		os.Exit(1)
	}
	defer c.Close()

	// 探活：读 D0。46 是最基础的字读命令，D0 在出厂配置里一定存在。这一步
	// 把「物理链路 + 站号 + PLC 模式」三件事一起验证。
	if err := c.Probe(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "探活失败（读 D0 无应答）: %v\n", err)
		fmt.Fprintln(os.Stderr, "  排查顺序：")
		fmt.Fprintln(os.Stderr, "    1. 串口参数：编程口出厂 9600/7/偶/2；先确认不是 8/无校验")
		fmt.Fprintln(os.Stderr, "    2. 站号：-station 是数值身份 1..254，帧内编两位十六进制")
		fmt.Fprintln(os.Stderr, "    3. 地址：D0 被占用时用 -area r 或其它字区试")
		os.Exit(1)
	}

	if *probe {
		if *asJSON {
			emitJSON(map[string]any{
				"transport": ch.Transport.Kind, "target": describeTarget(ch.Transport, *addr),
				"station": *station, "link": "up", "probe": "read D0",
			})
			return
		}
		fmt.Printf("链路正常: %s 站号=%d（读 D0 通过）\n",
			describeTarget(ch.Transport, *addr), *station)
		return
	}

	if *write != "" {
		runFaconWrite(ctx, c, a, *offset, *bit, dt, *write, *asJSON)
		return
	}
	runFaconRead(ctx, c, ch, a, *offset, *bit, *qty, dt, *asJSON, *raw, *station)
}

func runFaconRead(ctx context.Context, c driver.Conn, ch model.Channel, a faconcodec.Area,
	offset, bit, qty int, dt model.DataType, asJSON, raw bool, station int) {
	span, err := faconReadSpan(a, offset, bit, qty, dt)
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
			"station": station, "area": a.Key, "rows": rows,
		})
		return
	}

	fmt.Printf("从站 %s 站号=%d 区=%s（%s）\n", describeTarget(ch.Transport, ch.Transport.Address), station, a.Key, a.Name)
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
			fmt.Printf("%s = %s (%s)  [线上 %s, 原始 %s]\n",
				s.PointID, s.Value.String(), s.Quality,
				faconWireAddr(a, addrByID[s.PointID], dtByID[s.PointID]), rawWord(s.Value))
			continue
		}
		fmt.Printf("%s = %s (%s)\n", s.PointID, s.Value.String(), s.Quality)
	}
}

// faconReadSpan 把「区 + 偏移 + 位号 + 数量 + 类型」翻译成读 span。
//
// 两套地址空间必须在这里分开：位区的布尔量按点号（offset+i），字区的布尔量
// 按「字号 + 位号」。位区若声明为数值类型，则 offset 视为字号（W 前缀，一个
// 字号 = 16 个连续接点）。
func faconReadSpan(a faconcodec.Area, offset, bit, qty int, dt model.DataType) (driver.ReadSpan, error) {
	if qty < 1 {
		return driver.ReadSpan{}, fmt.Errorf("-qty 必须 >= 1，得到 %d", qty)
	}
	span := driver.ReadSpan{ID: "read"}
	if dt == model.TypeBool {
		if a.Kind == faconcodec.KindBit {
			if bit >= 0 {
				return driver.ReadSpan{}, fmt.Errorf("%s 是按点号寻址的位区，布尔量直接写 %s:%d，不要再给 -bit", a.Key, a.Key, offset)
			}
			for i := 0; i < qty; i++ {
				p := offset + i
				span.Points = append(span.Points, driver.PointRef{
					ID:       fmt.Sprintf("%s%d", a.Key, p),
					Address:  model.Address{Kind: model.AddressRegister, Area: a.Key, Offset: p, Length: 1, Bit: -1},
					DataType: model.TypeBool,
				})
			}
			return span, nil
		}
		// 字区上的布尔量：必须给位号，驱动读整字后取位。
		if bit < 0 {
			return driver.ReadSpan{}, fmt.Errorf("%s 是字区，布尔量需要位号：-area %s -offset %d -bit 0..15", a.Key, a.Key, offset)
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

// faconWireAddr 给出点位在线上帧里的地址编码，用于对照「点表写的」与「实际发的」。
func faconWireAddr(a faconcodec.Area, addr model.Address, dt model.DataType) string {
	if dt == model.TypeBool && a.Kind == faconcodec.KindBit {
		if s, err := faconcodec.FormatBitAddress(a, addr.Offset); err == nil {
			return s
		}
		return "?"
	}
	s, err := faconcodec.FormatWordAddress(a, addr.Offset)
	if err != nil {
		return "?"
	}
	if dt == model.TypeBool && addr.Bit >= 0 {
		return fmt.Sprintf("%s.%d 位", s, addr.Bit)
	}
	return s
}

func runFaconWrite(ctx context.Context, c driver.Conn, a faconcodec.Area,
	offset, bit int, dt model.DataType, value string, asJSON bool) {
	var req driver.WriteRequest
	if dt == model.TypeBool {
		// 字区布尔量没有原子位写：与其读字改位再写回（非原子），不如直接拒绝。
		if a.Kind == faconcodec.KindWord {
			fmt.Fprintf(os.Stderr, "%s 是字区：协议没有「数据寄存器第 n 位」的写命令，无法原子写单个位。改用 -type uint16 按整字写。\n", a.Key)
			os.Exit(2)
		}
		if bit >= 0 {
			fmt.Fprintf(os.Stderr, "%s 是按点号寻址的位区，布尔量直接写 %s:%d，不要再给 -bit\n", a.Key, a.Key, offset)
			os.Exit(2)
		}
		v, err := parseOnOff(value)
		if err != nil {
			fmt.Fprintf(os.Stderr, "布尔量写入值必须是 on|off|1|0: %v\n", err)
			os.Exit(2)
		}
		req = driver.WriteRequest{
			PointID:  fmt.Sprintf("%s%d", a.Key, offset),
			Address:  model.Address{Kind: model.AddressRegister, Area: a.Key, Offset: offset, Bit: -1, Length: 1},
			DataType: model.TypeBool,
			Value:    model.BoolValue(v),
		}
	} else {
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
