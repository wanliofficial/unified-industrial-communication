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
	deltadrv "uic/internal/driver/delta"
	"uic/internal/model"
)

// uic deltaread 是台达 Delta Modbus 主站自检命令。
//
// Delta 的失败模式集中在几处、都不报错只表现为「读不到」：
//   - 串口参数不对（出厂 Modbus ASCII / 7 数据位 / 偶校验）；
//   - 区名写错（d 与 td 不同区，dt 根本不存在）；
//   - 网口被当成串口透传（RTU-over-TCP ≠ Modbus TCP/MBAP）。
//
// 本命令把区名、偏移、数量摊开，连 Delta 从站或真实设备读一次并打印。X/Y
// 额外打八进制对照（如 offset 8 = X10），这是进制混排时最需要对照的东西。
//
// 边界：单次读、单台设备、不做周期轮询；本命令只做 Modbus TCP（串口 RTU/
// ASCII 由驱动层按 Device.Labels["encoding"] 选择，不走本自检命令）。
func deltareadCmd(args []string) {
	fs := flag.NewFlagSet("deltaread", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:1502", "Delta 地址 host:port（Modbus TCP）")
	area := fs.String("area", "d", "区名："+strings.Join(deltadrv.Keys(), "/"))
	offset := fs.Int("offset", 0, "起始偏移（十进制点序）")
	qty := fs.Int("qty", 1, "读取数量")
	bit := fs.Int("bit", -1, "寄存器位（-1 表示整字）")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	asJSON := fs.Bool("json", false, "以 JSON 行输出")
	fs.Parse(args)

	areaLower := strings.ToLower(strings.TrimSpace(*area))
	ma, ok := deltadrv.Lookup(areaLower)
	if !ok {
		fmt.Fprintf(os.Stderr, "未知区名 %q（支持：%s）\n", areaLower, strings.Join(deltadrv.Keys(), ", "))
		os.Exit(2)
	}
	if *qty < 1 {
		fmt.Fprintln(os.Stderr, "-qty 必须 >= 1")
		os.Exit(2)
	}

	ch := model.Channel{
		ID: "ch-delta", Protocol: "delta",
		Transport: model.Transport{Kind: "tcp", Address: *addr},
		Timeout:   model.Duration(*timeout),
	}
	dev := model.Device{
		ID: "selfcheck", ChannelID: ch.ID, UnitID: 1, Enabled: true,
		Interval: model.Duration(time.Second), Timeout: model.Duration(*timeout),
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout*3)
	defer cancel()

	c, err := deltadrv.New().Open(ctx, driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		fmt.Fprintln(os.Stderr, "  排查：网口是否 Modbus TCP（不是 RTU 透传）→ 地址/端口 502 → 站号")
		os.Exit(1)
	}
	defer c.Close()

	dt := model.TypeUint16
	if ma.IsBits() {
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
		if oct := deltadrv.OctalLabel(areaLower, off); oct != "" {
			label = oct
		}
		if *asJSON {
			fmt.Printf("{\"point\":%q,\"area\":%q,\"label\":%q,\"value\":%v}\n",
				s.PointID, ma, label, s.Value.Num)
			continue
		}
		fmt.Printf("  %-10s %-6s = %v\n", s.PointID, label, s.Value.Num)
	}
}
