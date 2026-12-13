package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"uic/internal/driver"
	ppidrv "uic/internal/driver/ppi"
	"uic/internal/model"
	ppisim "uic/internal/sim/ppi"
)

// uic ppiread 是 Siemens S7-200 PPI 的自检命令。
func ppireadCmd(args []string) {
	fs := flag.NewFlagSet("ppiread", flag.ExitOnError)
	tr := fs.String("transport", "tcp", "传输：serial（RS-485）| tcp（串口服务器）")
	addr := fs.String("addr", "127.0.0.1:5000", "PLC 地址 host[:port]（tcp）")
	port := fs.String("port", "/dev/ttyUSB0", "串口设备路径（serial）")
	baud := fs.Int("baud", 9600, "波特率（serial）")
	dataBits := fs.Int("dataBits", 8, "数据位（serial，出厂 8）")
	parity := fs.String("parity", "even", "校验：none|even|odd（serial，出厂 even）")
	stopBits := fs.Int("stopBits", 1, "停止位（serial）")
	unit := fs.Int("unit", 2, "PLC 站号 0..126")
	area := fs.String("area", "v", "区：i|q|m|v|sm|s|ai|aq")
	offset := fs.Int("offset", 0, "字节偏移")
	bit := fs.Int("bit", -1, "bool 位号 0..7；非 bool 留 -1")
	typ := fs.String("type", "uint16", "数据类型：uint16|int16|uint32|int32|float32|float64|bool")
	write := fs.String("write", "", "写入值；留空为读取")
	probe := fs.Bool("probe", false, "只读 M0.0 探活")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	fs.Parse(args)

	dt, err := parseDataTypeFlag(*typ)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}
	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch-ppi", Protocol: "ppi", Timeout: model.Duration(*timeout),
			Transport: model.Transport{
				Kind: *tr, Address: *addr, Port: *port,
				Baud: *baud, DataBits: *dataBits, Parity: *parity, StopBits: *stopBits,
			},
		},
		Device: model.Device{ID: "ppi-probe", ChannelID: "ch-ppi", UnitID: *unit},
	}
	conn, err := ppidrv.New().Open(context.Background(), cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = conn.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	if *probe {
		if err := conn.Probe(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "探活失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("M0.0 read ok")
		return
	}
	a := model.Address{Kind: model.AddressRegister, Area: *area, Offset: *offset, Bit: *bit}
	if *write == "" {
		samples, err := conn.Read(ctx, []driver.ReadSpan{{ID: "cli", Points: []driver.PointRef{{
			ID: "cli", Address: a, DataType: dt,
		}}}})
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取失败: %v\n", err)
			os.Exit(1)
		}
		for _, s := range samples {
			fmt.Printf("%s%d = %v  quality=%s\n", *area, *offset, s.Value, s.Quality)
		}
		return
	}
	v, err := parseTypedValue(*write, dt)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}
	res, err := conn.Write(ctx, []driver.WriteRequest{{
		PointID: "cli", Address: a, DataType: dt, Value: v,
	}})
	if err != nil {
		fmt.Fprintf(os.Stderr, "写入失败: %v\n", err)
		os.Exit(1)
	}
	for _, r := range res {
		fmt.Printf("write %s%d ok=%v\n", *area, *offset, r.OK)
	}
}

func simPPI(addr string) {
	st := ppisim.NewStore(2)
	ppisim.PopulateDemo(st)
	ln, err := ppisim.ListenAndServe(addr, st)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 PPI 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = ln.Close() }()
	fmt.Printf("ppi slave listening on %s (station 2)\n", ln.Addr())
	fmt.Println("  M0.0=on  V0=1234  V2=42")
	fmt.Printf("  自检: uic ppiread -addr %s -area v -offset 0 -unit 2\n", ln.Addr())
	fmt.Println("  Ctrl+C 停止")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
}
