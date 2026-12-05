package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	inocodec "uic/internal/codec/inovancelink"
	"uic/internal/driver"
	inodrv "uic/internal/driver/inovancelink"
	"uic/internal/model"
)

// uic inovancelinkread 是汇川 Computer Link（FX-Links）主站自检命令。
//
// 现场失败模式与 Mewtocol 类似，但有 FX-Links 特有的坑：
//   - 串口参数（FX-Links 常见 9600-8-奇-1，以 D8120 为准）；
//   - 站号是**十六进制**（0..15，线上 00H..0FH），与 Mewtocol 的两位十进制相反；
//   - 位设备（X/Y/M/S）本轮未实现（BR/BW 数据打包未核实），会明确报不支持；
//   - X/Y 是八进制编号，-offset 请按八进制语义填。
//
// 本命令只做字设备 D/R/T/C 的整字读写，以及字设备上布尔点位的读（-bit）。
func inovancelinkreadCmd(args []string) {
	fs := flag.NewFlagSet("inovancelinkread", flag.ExitOnError)

	tr := fs.String("transport", "tcp", "传输：serial（串口）| tcp（串口服务器/以太网透传）")
	addr := fs.String("addr", "127.0.0.1:4001", "PLC 地址 host[:port]（tcp）")
	port := fs.String("port", "/dev/ttyUSB0", "串口设备路径（serial）")
	baud := fs.Int("baud", 9600, "波特率（serial）")
	dataBits := fs.Int("dataBits", 8, "数据位 7|8（serial）")
	parity := fs.String("parity", "odd", "校验：none | even | odd（serial）；FX-Links 常见奇校验")
	stopBits := fs.Int("stopBits", 1, "停止位 1|2（serial）")

	station := fs.Int("station", 0, "PLC 站号 0..15（十六进制，D8121 设定）；单机多为 0")

	area := fs.String("area", "d", "区名：d/r/t/c（字设备，WR/WW）；x/y/m/s 位设备本轮未实现")
	offset := fs.Int("offset", 0, "字地址（十进制；X/Y 的八进制语义由用户负责）")
	bit := fs.Int("bit", -1, "字设备上布尔点位的位号 0..15；整字读忽略")
	qty := fs.Int("qty", 1, "读取字数（1..64）")

	write := fs.String("write", "", "写入值：整字写十进制/0x 十六进制（仅字设备）")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	raw := fs.Bool("raw", false, "额外显示线上帧与原始字值（十六进制）")
	probe := fs.Bool("probe", false, "只做探活（读 D0），不按 -area 采集")
	fs.Parse(args)

	*tr = inferTransport(func(name string) bool { return flagSet(fs, name) }, *tr)
	if *tr != "serial" && *tr != "tcp" {
		fmt.Fprintf(os.Stderr, "-transport 必须是 serial 或 tcp，得到 %q\n", *tr)
		os.Exit(2)
	}
	if *station < 0 || *station > 15 {
		fmt.Fprintf(os.Stderr, "-station 必须在 0..15 之间（FX-Links 十六进制站号），得到 %d\n", *station)
		os.Exit(2)
	}

	ch := model.Channel{
		ID: "ch-inovancelink", Protocol: "inovancelink",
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

	c, err := inodrv.New().Open(ctx, driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		fmt.Fprintln(os.Stderr, "  排查顺序：串口参数（-baud/-parity/-dataBits）→ 接线 → 站号（-station 十六进制）")
		os.Exit(1)
	}
	defer c.Close()

	if err := c.Probe(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "探活失败（读 D0 无应答）: %v\n", err)
		fmt.Fprintln(os.Stderr, "  排查顺序：")
		fmt.Fprintln(os.Stderr, "    1. 串口参数：FX-Links 常见 9600/8/奇/1")
		fmt.Fprintln(os.Stderr, "    2. 站号：-station 是十六进制（D8121），0..15")
		fmt.Fprintln(os.Stderr, "    3. PLC 必须处于「计算机链接」模式")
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
	if _, ok := inocodec.Lookup(areaLower); !ok {
		fmt.Fprintf(os.Stderr, "未知区名 %q（支持：%s）\n", areaLower, strings.Join(inocodec.Keys(), ", "))
		os.Exit(2)
	}

	if *write != "" {
		runInoWrite(ctx, c, areaLower, *offset, *qty, *write, *asJSON)
		return
	}
	runInoRead(ctx, c, ch, areaLower, *offset, *bit, *qty, *asJSON, *raw, *station)
}

func runInoRead(ctx context.Context, c driver.Conn, ch model.Channel, area string, offset, bit, qty int, asJSON, raw bool, station int) {
	span, err := inoReadSpan(area, offset, bit, qty)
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

func inoReadSpan(area string, offset, bit, qty int) (driver.ReadSpan, error) {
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

func runInoWrite(ctx context.Context, c driver.Conn, area string, offset, qty int, value string, asJSON bool) {
	dev, _ := inocodec.Lookup(area)
	if dev.Kind == inocodec.KindBit {
		fmt.Fprintf(os.Stderr, "%s 是位设备，本实现仅支持字设备写（位设备 BR/BW 未实现）\n", area)
		os.Exit(2)
	}
	n, err := parseMewNumber(value)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}
	dtype := model.TypeUint16
	if qty >= 2 {
		dtype = model.TypeUint32
	}
	req := driver.WriteRequest{
		PointID:  fmt.Sprintf("%s%d", area, offset),
		Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: offset, Bit: -1, Length: qty},
		DataType: dtype,
		Value:    model.NumValue(dtype, n),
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
