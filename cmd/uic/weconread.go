package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"uic/internal/driver"
	wecondrv "uic/internal/driver/wecon"
	"uic/internal/model"
)

// uic weconread 是维控 WeCon Modbus 主站自检命令。
//
// 维控 LX 系列走标准 Modbus，但软元件散布到高位段（M/D base 4096、X 57344、
// Y 61440……），驱动按 base 自动翻译，本命令只填区名 + 十进制点序。
//
// 区名/偏移摊开连设备读一次并打印。X/Y 额外打八进制对照（offset 8 = 线上 X10）。
//
// 边界：单次读、单台设备、不做周期轮询；本命令只做 Modbus TCP（串口 RTU/ASCII
// 由驱动层按 Device.Labels["encoding"] 选择，不走本自检命令）。
func weconreadCmd(args []string) {
	fs := flag.NewFlagSet("weconread", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:1502", "维控地址 host:port（Modbus TCP）")
	area := fs.String("area", "d", "区名："+strings.Join(wecondrv.Keys(), "/"))
	offset := fs.Int("offset", 0, "起始偏移（十进制点序）")
	qty := fs.Int("qty", 1, "读取数量")
	bit := fs.Int("bit", -1, "寄存器位（-1 表示整字）")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	asJSON := fs.Bool("json", false, "以 JSON 行输出")
	fs.Parse(args)

	areaLower := strings.ToLower(strings.TrimSpace(*area))
	spec, ok := wecondrv.Lookup(areaLower)
	if !ok {
		fmt.Fprintf(os.Stderr, "未知区名 %q（支持：%s）\n", areaLower, strings.Join(wecondrv.Keys(), ", "))
		os.Exit(2)
	}
	if *qty < 1 {
		fmt.Fprintln(os.Stderr, "-qty 必须 >= 1")
		os.Exit(2)
	}

	ch := model.Channel{
		ID: "ch-wecon", Protocol: "wecon",
		Transport: model.Transport{Kind: "tcp", Address: *addr},
		Timeout:   model.Duration(*timeout),
	}
	dev := model.Device{
		ID: "selfcheck", ChannelID: ch.ID, UnitID: 1, Enabled: true,
		Interval: model.Duration(time.Second), Timeout: model.Duration(*timeout),
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout*3)
	defer cancel()

	c, err := wecondrv.New().Open(ctx, driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		fmt.Fprintln(os.Stderr, "  排查：网口是否 Modbus TCP（端口 502）→ 地址/端口 站号")
		os.Exit(1)
	}
	defer c.Close()

	dt := model.TypeUint16
	if spec.IsBits() {
		dt = model.TypeBool
	}
	pts := make([]driver.PointRef, *qty)
	offsets := make(map[string]int, *qty)
	for i := 0; i < *qty; i++ {
		id := fmt.Sprintf("%s%d", areaLower, *offset+i)
		offsets[id] = *offset + i
		pts[i] = driver.PointRef{
			ID: id,
			Address: model.Address{Kind: model.AddressRegister, Area: areaLower,
				Offset: *offset + i, Length: 1, Bit: *bit},
			DataType: dt, Length: 1,
		}
	}
	got, err := c.Read(ctx, []driver.ReadSpan{{ID: "selfcheck", Points: pts}})
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取失败: %v\n", err)
		os.Exit(1)
	}
	for _, s := range got {
		if s.Err != nil {
			fmt.Fprintf(os.Stderr, "  %s: ERR %v\n", s.PointID, s.Err)
			continue
		}
		off := offsets[s.PointID]
		label := areaLower + strconv.Itoa(off)
		if oct := wecondrv.OctalLabel(areaLower, off); oct != "" {
			label = oct
		}
		if *asJSON {
			fmt.Printf("{\"point\":%q,\"area\":%q,\"label\":%q,\"value\":%v}\n",
				s.PointID, areaLower, label, s.Value.Num)
			continue
		}
		fmt.Printf("  %-10s %-6s = %v\n", s.PointID, label, s.Value.Num)
	}
}
