package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"uic/internal/driver"
	ineasydrv "uic/internal/driver/ineasy"
	"uic/internal/model"
)

// uic ineasyread 是汇川（Inovance）EasyNet 私有以太网协议的**逆向自检**命令。
//
// ============================ 诚实边界 ============================
//
// B 档：帧格式来自单一逆向博客 + HSL 闭源类名，**未经真机验证**。本命令只用于
// 配合内置从站（uic sim）或对照自己的抓包做联调，**不能当作「协议已验证」的
// 证据**。字节序（DCBA 假设）、len 语义、CRC 覆盖范围都需真机核对。
//
// EasyNet 是扁平地址空间：
//   - -offset 是设备地址（codec 内 3 字节小端）；
//   - -area 仅作点位标识，不参与寻址；
//   - -type 决定每点占几个字（uint16=1 / uint32=2 …）。
func ineasyreadCmd(args []string) {
	fs := flag.NewFlagSet("ineasyread", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:6000", "PLC 地址 host:port（TCP）")
	area := fs.String("area", "d", "区名（仅标识，EasyNet 扁平寻址忽略）")
	offset := fs.Int("offset", 0, "设备地址（codec 内 3 字节小端）")
	qty := fs.Int("qty", 1, "读取点数")
	typ := fs.String("type", "uint16", "数据类型：uint16|int16|uint32|int32|float32|float64")
	write := fs.String("write", "", "写入值（十进制或 0x 十六进制）；给了就写、不读")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	raw := fs.Bool("raw", false, "额外显示原始字值（十六进制）")
	probe := fs.Bool("probe", false, "只探活（读地址 0 一个字）")
	fs.Parse(args)

	dt, err := parseDataTypeFlag(*typ)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	ch := model.Channel{
		ID: "ch-ineasy", Protocol: "ineasy",
		Transport: model.Transport{Kind: "tcp", Address: *addr},
		Timeout:   model.Duration(*timeout),
	}
	dev := model.Device{ID: "selfcheck", ChannelID: ch.ID, Enabled: true,
		Interval: model.Duration(time.Second), Timeout: model.Duration(*timeout)}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout*3)
	defer cancel()

	c, err := ineasydrv.New().Open(ctx, driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		fmt.Fprintln(os.Stderr, "  排查：PLC 是否在 EasyNet 模式、-addr 的 host:port、防火墙")
		os.Exit(1)
	}
	defer c.Close()

	if err := c.Probe(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "探活失败（读地址 0 无应答）: %v\n", err)
		fmt.Fprintln(os.Stderr, "  逆向协议未经真机验证；先确认 PLC 支持 EasyNet 且地址/端口正确")
		os.Exit(1)
	}
	if *probe {
		if *asJSON {
			emitJSON(map[string]any{"transport": "tcp", "target": *addr, "link": "up", "probe": "read addr 0"})
			return
		}
		fmt.Printf("链路正常: %s（读地址 0 通过；逆向、未经真机验证）\n", *addr)
		return
	}

	if *write != "" {
		runEasyWrite(ctx, c, strings.ToLower(strings.TrimSpace(*area)), *offset, dt, *write, *asJSON)
		return
	}
	runEasyRead(ctx, c, *addr, strings.ToLower(strings.TrimSpace(*area)), *offset, *qty, dt, *asJSON, *raw)
}

func runEasyRead(ctx context.Context, c driver.Conn, addr, area string, offset, qty int, dt model.DataType, asJSON, raw bool) {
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
		emitJSON(map[string]any{"transport": "tcp", "target": addr, "area": area, "rows": rows})
		return
	}
	fmt.Printf("EasyNet %s 区=%s（逆向、未经真机验证）\n", addr, area)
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

func runEasyWrite(ctx context.Context, c driver.Conn, area string, offset int, dt model.DataType, value string, asJSON bool) {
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

// registerReadSpan 构造按 DataType 逐点推进的读段（字设备按字、位设备按位）。
func registerReadSpan(area string, offset, qty int, dt model.DataType) driver.ReadSpan {
	step := dt.Registers()
	if step < 1 {
		step = 1
	}
	span := driver.ReadSpan{ID: "read"}
	for i := 0; i < qty; i++ {
		span.Points = append(span.Points, driver.PointRef{
			ID:       fmt.Sprintf("%s%d", area, offset+i*step),
			Address:  model.Address{Kind: model.AddressRegister, Area: area, Offset: offset + i*step, Bit: -1, Length: step},
			DataType: dt,
		})
	}
	return span
}

// runWrite 是 write 命令的公共收尾（JSON / 文本）。
func runPrivateWrite(ctx context.Context, c driver.Conn, req driver.WriteRequest, value string, asJSON bool) {
	res, err := c.Write(ctx, []driver.WriteRequest{req})
	ok := err == nil && len(res) == 1 && res[0].OK
	if asJSON {
		out := map[string]any{"point": req.PointID, "value": value, "ok": ok}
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

// parseDataTypeFlag 把命令行类型名解析成模型数据类型。
func parseDataTypeFlag(s string) (model.DataType, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "uint16":
		return model.TypeUint16, nil
	case "int16":
		return model.TypeInt16, nil
	case "uint32":
		return model.TypeUint32, nil
	case "int32":
		return model.TypeInt32, nil
	case "uint64":
		return model.TypeUint64, nil
	case "float32":
		return model.TypeFloat32, nil
	case "float64":
		return model.TypeFloat64, nil
	case "bool":
		return model.TypeBool, nil
	}
	return "", fmt.Errorf("未知 -type %q（支持 uint16|int16|uint32|int32|uint64|float32|float64|bool）", s)
}
