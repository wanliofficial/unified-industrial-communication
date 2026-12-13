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
	hostlinkcdrv "uic/internal/driver/hostlinkc"
	"uic/internal/model"
	hlcsim "uic/internal/sim/hostlinkc"
)

// uic hostlinkcread 是 Omron Host Link C-mode 的自检命令。
//
// C-mode 的地址/数量是 4 位**十进制**，与 FINS 帧（十六进制正文）不同；
// 字区上的 bool 必须给 -bit，C-mode 没有位写命令。
func hostlinkcreadCmd(args []string) {
	fs := flag.NewFlagSet("hostlinkcread", flag.ExitOnError)
	tr := fs.String("transport", "tcp", "传输：serial（串口）| tcp（串口服务器透传）")
	addr := fs.String("addr", "127.0.0.1:2000", "PLC 地址 host[:port]（tcp）")
	port := fs.String("port", "/dev/ttyUSB0", "串口设备路径（serial）")
	baud := fs.Int("baud", 9600, "波特率（serial）")
	dataBits := fs.Int("dataBits", 7, "数据位（serial，出厂 7）")
	parity := fs.String("parity", "even", "校验：none|even|odd（serial，出厂 even）")
	stopBits := fs.Int("stopBits", 2, "停止位（serial，出厂 2）")
	unit := fs.Int("unit", 0, "单元号 0..31")
	area := fs.String("area", "dm", "区：cio|lr|hr|dm|ar|tc|status")
	offset := fs.Int("offset", 0, "地址（4 位十进制）")
	bit := fs.Int("bit", -1, "字区上的位号 0..15；不解位留 -1")
	typ := fs.String("type", "uint16", "数据类型：uint16|int16|uint32|int32|float32|float64|bool")
	write := fs.String("write", "", "写入值；留空为读取")
	probe := fs.Bool("probe", false, "只读 DM0 探活")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	fs.Parse(args)

	dt, err := parseDataTypeFlag(*typ)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}
	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch-hlc", Protocol: "hostlink-cmode", Timeout: model.Duration(*timeout),
			Transport: model.Transport{
				Kind: *tr, Address: *addr, Port: *port,
				Baud: *baud, DataBits: *dataBits, Parity: *parity, StopBits: *stopBits,
			},
		},
		Device: model.Device{ID: "hlc-probe", ChannelID: "ch-hlc", UnitID: *unit},
	}
	conn, err := hostlinkcdrv.New().Open(context.Background(), cfg)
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
		fmt.Println("DM0 read ok")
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
			fmt.Printf("%s:%04d = %v  quality=%s\n", *area, *offset, s.Value, s.Quality)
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
		fmt.Printf("write %s:%04d ok=%v\n", *area, *offset, r.OK)
	}
}

func simHostLinkC(addr string) {
	st := hlcsim.NewStore()
	hlcsim.PopulateDemo(st)
	ln, err := hlcsim.ListenAndServe(addr, st)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 Host Link C-mode 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = ln.Close() }()
	fmt.Printf("hostlink-cmode slave listening on %s\n", ln.Addr())
	fmt.Println("  DM0=1234  DM1=0x0004（bit2=on）  AR0=7")
	fmt.Printf("  自检: uic hostlinkcread -addr %s -area dm -offset 0\n", ln.Addr())
	fmt.Println("  Ctrl+C 停止")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
}
