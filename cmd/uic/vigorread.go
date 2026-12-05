package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	vigcodec "uic/internal/codec/vigor"
	"uic/internal/driver"
	vigdrv "uic/internal/driver/vigor"
	"uic/internal/model"
)

// uic vigorread 是丰炜 Vigor（VS 系列串口协议）主站自检命令。
//
// 丰炜的失败模式：
//   - 串口参数（出厂 19200-8-N-1，与多数 PLC 不同，容易照旧填 9600）；
//   - 站号 0..254（默认 0）；
//   - 地址进制：X/Y 是八进制编号，D 是十进制；D≥9000 自动归 SD、M≥9000 归 SM；
//   - 字设备布尔点位用 -bit 0..15 走 D.b/R.b 原子位写（不做读-改-写）。
//
// 本命令支持字设备 D/SD/R/T/C 的整字读写与位设备 X/Y/M/S/SM 的整点读写。
func vigorreadCmd(args []string) {
	fs := flag.NewFlagSet("vigorread", flag.ExitOnError)

	tr := fs.String("transport", "tcp", "传输：serial（串口）| tcp（串口服务器/以太网透传）")
	addr := fs.String("addr", "127.0.0.1:4001", "PLC 地址 host[:port]（tcp）")
	port := fs.String("port", "/dev/ttyUSB0", "串口设备路径（serial）")
	baud := fs.Int("baud", 19200, "波特率（serial）；丰炜出厂多为 19200")
	dataBits := fs.Int("dataBits", 8, "数据位 7|8（serial）")
	parity := fs.String("parity", "none", "校验：none | even | odd（serial）；丰炜出厂无校验")
	stopBits := fs.Int("stopBits", 1, "停止位 1|2（serial）")

	station := fs.Int("station", 0, "PLC 站号 0..254（255 广播）；默认 0")

	area := fs.String("area", "d", "区名：d/sd/r/t/c（字） x/y/m/s/sm（位）")
	offset := fs.Int("offset", 0, "点序（字设备是字号；位设备是位号；X/Y 八进制由用户负责）")
	bit := fs.Int("bit", -1, "字设备布尔点位的位号 0..15（走 D.b/R.b 原子位写）；整字/位设备忽略")
	qty := fs.Int("qty", 1, "读取数量（字 1..64 / 位 1..1024）")

	write := fs.String("write", "", "写入值：字为十进制/0x 十六进制；位/布尔为 on|off|1|0")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	raw := fs.Bool("raw", false, "额外显示原始字值（十六进制）")
	probe := fs.Bool("probe", false, "只做探活（读 D0），不按 -area 采集")
	fs.Parse(args)

	*tr = inferTransport(func(name string) bool { return flagSet(fs, name) }, *tr)
	if *tr != "serial" && *tr != "tcp" {
		fmt.Fprintf(os.Stderr, "-transport 必须是 serial 或 tcp，得到 %q\n", *tr)
		os.Exit(2)
	}
	if *station < 0 || *station > 254 {
		fmt.Fprintf(os.Stderr, "-station 必须在 0..254 之间，得到 %d\n", *station)
		os.Exit(2)
	}

	ch := model.Channel{
		ID: "ch-vigor", Protocol: "vigor",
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
		UnitID: *station, Interval: model.Duration(time.Second), Timeout: model.Duration(*timeout),
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout*3)
	defer cancel()

	c, err := vigdrv.New().Open(ctx, driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		fmt.Fprintln(os.Stderr, "  排查顺序：串口参数（-baud/-parity/-dataBits）→ 接线 → 站号（-station）")
		os.Exit(1)
	}
	defer c.Close()

	if err := c.Probe(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "探活失败（读 D0 无应答）: %v\n", err)
		fmt.Fprintln(os.Stderr, "  排查顺序：")
		fmt.Fprintln(os.Stderr, "    1. 串口参数：丰炜出厂 19200/8/无校验/1")
		fmt.Fprintln(os.Stderr, "    2. 站号：-station 0..254（默认 0）")
		os.Exit(1)
	}

	if *probe {
		if *asJSON {
			emitJSON(map[string]any{"transport": ch.Transport.Kind, "target": describeTarget(ch.Transport, *addr),
				"station": *station, "link": "up", "probe": "read D0"})
			return
		}
		fmt.Printf("链路正常: %s 站号=%d（读 D0 通过）\n", describeTarget(ch.Transport, *addr), *station)
		return
	}

	areaLower := strings.ToLower(strings.TrimSpace(*area))
	if _, ok := vigcodec.Lookup(areaLower); !ok {
		fmt.Fprintf(os.Stderr, "未知区名 %q（支持：%s）\n", areaLower, strings.Join(vigcodec.Keys(), ", "))
		os.Exit(2)
	}

	if *write != "" {
		runVigWrite(ctx, c, areaLower, *offset, *bit, *qty, *write, *asJSON)
		return
	}
	runVigRead(ctx, c, ch, areaLower, *offset, *bit, *qty, *asJSON, *raw, *station)
}

func runVigRead(ctx context.Context, c driver.Conn, ch model.Channel, area string, offset, bit, qty int, asJSON, raw bool, station int) {
	span, err := vigReadSpan(area, offset, bit, qty)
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
		emitJSON(map[string]any{"transport": ch.Transport.Kind, "target": describeTarget(ch.Transport, ch.Transport.Address),
			"station": station, "area": area, "rows": rows})
		return
	}
	fmt.Printf("从站 %s 站号=%d 区=%s\n", describeTarget(ch.Transport, ch.Transport.Address), station, area)
	for _, s := range samples {
		if s.Err != nil {
			fmt.Printf("%s 错误[%s]: %v\n", s.PointID, s.Quality, s.Err)
			continue
		}
		if raw {
			fmt.Printf("%s = %s (%s)  [原始 %s]\n", s.PointID, s.Value.String(), s.Quality, rawWord(s.Value))
			continue
		}
		fmt.Printf("%s = %s (%s)\n", s.PointID, s.Value.String(), s.Quality)
	}
}

func vigReadSpan(area string, offset, bit, qty int) (driver.ReadSpan, error) {
	dev, ok := vigcodec.Lookup(area)
	if !ok {
		return driver.ReadSpan{}, fmt.Errorf("未知区名 %q", area)
	}
	if dev.Kind == vigcodec.KindBit {
		span := driver.ReadSpan{ID: "read"}
		for i := 0; i < qty; i++ {
			span.Points = append(span.Points, driver.PointRef{
				ID:       fmt.Sprintf("%s%d", area, offset+i),
				Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: offset + i, Bit: -1},
				DataType: model.TypeBool,
			})
		}
		return span, nil
	}
	if bit >= 0 {
		return driver.ReadSpan{ID: "read", Points: []driver.PointRef{{
			ID:       fmt.Sprintf("%s%d.%d", area, offset, bit),
			Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: offset, Bit: bit, Length: 1},
			DataType: model.TypeBool,
		}}}, nil
	}
	span := driver.ReadSpan{ID: "read"}
	for i := 0; i < qty; i++ {
		span.Points = append(span.Points, driver.PointRef{
			ID:       fmt.Sprintf("%s%d", area, offset+i),
			Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: offset + i, Length: 1, Bit: -1},
			DataType: model.TypeUint16,
		})
	}
	return span, nil
}

func runVigWrite(ctx context.Context, c driver.Conn, area string, offset, bit, qty int, value string, asJSON bool) {
	dev, _ := vigcodec.Lookup(area)
	isBit := dev.Kind == vigcodec.KindBit || bit >= 0

	var req driver.WriteRequest
	if isBit {
		v, err := parseOnOff(value)
		if err != nil {
			fmt.Fprintf(os.Stderr, "布尔量写入值必须是 on|off|1|0: %v\n", err)
			os.Exit(2)
		}
		b := bit
		if dev.Kind == vigcodec.KindBit {
			b = -1
		}
		req = driver.WriteRequest{
			PointID:  fmt.Sprintf("%s%d", area, offset),
			Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: offset, Bit: b, Length: 1},
			DataType: model.TypeBool,
			Value:    model.BoolValue(v),
		}
	} else {
		n, err := parseMewNumber(value)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			os.Exit(2)
		}
		dtype := model.TypeUint16
		if qty >= 2 {
			dtype = model.TypeUint32
		}
		req = driver.WriteRequest{
			PointID:  fmt.Sprintf("%s%d", area, offset),
			Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: offset, Bit: -1, Length: qty},
			DataType: dtype,
			Value:    model.NumValue(dtype, n),
		}
	}

	res, err := c.Write(ctx, []driver.WriteRequest{req})
	ok := err == nil && len(res) == 1 && res[0].OK
	if asJSON {
		out := map[string]any{"point": req.PointID, "area": area, "value": value, "ok": ok}
		if err != nil {
			out["error"] = err.Error()
		}
		if len(res) == 1 {
			out["quality"] = string(res[0].Quality)
		}
		emitJSON(out)
		if err != nil {
			os.Exit(1)
		}
		return
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "写入失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("写入 %s = %s 完成\n", req.PointID, value)
}
