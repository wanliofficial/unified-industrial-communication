package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"uic/internal/driver"
	xindrv "uic/internal/driver/xininternalnet"
	"uic/internal/model"
)

// uic xininternalnetread 是信捷（Xinje）InternalNet 私有协议的**逆向自检**命令。
//
// ============================ 诚实边界 ============================
//
// B 档：帧格式来自采集框架 VIP 文档 + 官方手册帧级描述，**DataCode 27 项表未公开**，
// 地址字节序、位打包序、多字字序均为逆向假设。本命令只用于配合内置从站或对照
// 自己的抓包联调，**不能当作「协议已验证」的证明**。
//
// DataCode 必须显式给出（驱动不猜）：
//   - -dataCodes "d=0x00,m=0x01" 配符号区名→字节；或
//   - -area 0x0A 直接把 area 写成十六进制字节。
func xininternalnetreadCmd(args []string) {
	fs := flag.NewFlagSet("xininternalnetread", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:502", "PLC 地址 host:port（TCP，默认端口 502）")
	station := fs.Int("station", 1, "站号 1..255（默认 1）")
	area := fs.String("area", "d", "区名（符号名需 -dataCodes 配置；或直接写 0x0A 十六进制字节）")
	offset := fs.Int("offset", 0, "偏移（字设备为字偏移，位设备 bool 为位偏移）")
	qty := fs.Int("qty", 1, "读取点数")
	typ := fs.String("type", "uint16", "数据类型：bool|uint16|int16|uint32|int32|float32")
	dataCodes := fs.String("dataCodes", "", "DataCode 映射 name=byte，如 d=0x00,m=0x01（27 项表未公开，须按厂商文档给）")
	write := fs.String("write", "", "写入值；给了就写、不读")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	raw := fs.Bool("raw", false, "额外显示原始字值（十六进制）")
	probe := fs.Bool("probe", false, "只探活（读映射里第一个 DataCode 的 0 号字）")
	fs.Parse(args)

	if *station < 1 || *station > 255 {
		fmt.Fprintf(os.Stderr, "-station 必须在 1..255 之间，得到 %d\n", *station)
		os.Exit(2)
	}
	dt, err := parseDataTypeFlag(*typ)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	areaLower := strings.ToLower(strings.TrimSpace(*area))
	labels := map[string]string{}
	dc := strings.TrimSpace(*dataCodes)
	if dc == "" && strings.HasPrefix(areaLower, "0x") {
		// 只用 hex area 时，给 Probe 一个可读的 DataCode。
		dc = "probe=" + areaLower
	}
	if dc != "" {
		labels["dataCodes"] = dc
	}

	ch := model.Channel{
		ID: "ch-xininternalnet", Protocol: "xininternalnet",
		Transport: model.Transport{Kind: "tcp", Address: *addr},
		Timeout:   model.Duration(*timeout),
	}
	dev := model.Device{ID: "selfcheck", ChannelID: ch.ID, Enabled: true, UnitID: *station,
		Labels: labels, Interval: model.Duration(time.Second), Timeout: model.Duration(*timeout)}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout*3)
	defer cancel()

	c, err := xindrv.New().Open(ctx, driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		fmt.Fprintln(os.Stderr, "  排查：PLC 是否在 InternalNet 模式、-addr 的 host:port（默认 502）、站号 -station")
		os.Exit(1)
	}
	defer c.Close()

	if err := c.Probe(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "探活失败: %v\n", err)
		fmt.Fprintln(os.Stderr, "  DataCode 必须显式配置：-dataCodes \"d=0x00,m=0x01\" 或 -area 0x0A")
		os.Exit(1)
	}
	if *probe {
		if *asJSON {
			emitJSON(map[string]any{"transport": "tcp", "target": *addr, "station": *station, "link": "up"})
			return
		}
		fmt.Printf("链路正常: %s 站号=%d（逆向、未经真机验证）\n", *addr, *station)
		return
	}

	if *write != "" {
		runXinWrite(ctx, c, areaLower, *offset, dt, *write, *asJSON)
		return
	}
	runXinRead(ctx, c, *addr, areaLower, *offset, *qty, dt, *station, *asJSON, *raw)
}

func runXinRead(ctx context.Context, c driver.Conn, addr, area string, offset, qty int, dt model.DataType, station int, asJSON, raw bool) {
	span := registerReadSpan(area, offset, qty, dt)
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
		emitJSON(map[string]any{"transport": "tcp", "target": addr, "station": station, "area": area, "rows": rows})
		return
	}
	fmt.Printf("InternalNet %s 站号=%d 区=%s（逆向、未经真机验证）\n", addr, station, area)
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

func runXinWrite(ctx context.Context, c driver.Conn, area string, offset int, dt model.DataType, value string, asJSON bool) {
	var req driver.WriteRequest
	if dt == model.TypeBool {
		v, err := parseOnOff(value)
		if err != nil {
			fmt.Fprintf(os.Stderr, "布尔量写入值必须是 on|off|1|0: %v\n", err)
			os.Exit(2)
		}
		req = driver.WriteRequest{PointID: fmt.Sprintf("%s%d", area, offset),
			Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: offset, Bit: -1},
			DataType: model.TypeBool, Value: model.BoolValue(v)}
	} else {
		n, err := parseMewNumber(value)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		req = driver.WriteRequest{PointID: fmt.Sprintf("%s%d", area, offset),
			Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: offset, Bit: -1, Length: dt.Registers()},
			DataType: dt, Value: model.NumValue(dt, n)}
	}
	runPrivateWrite(ctx, c, req, value, asJSON)
}
