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
	fxserialdrv "uic/internal/driver/fxserial"
	"uic/internal/model"
	fxsim "uic/internal/sim/fxserial"
)

// uic fxread 是三菱 FX 编程口（只读 D 寄存器）的自检命令。
func fxreadCmd(args []string) {
	fs := flag.NewFlagSet("fxread", flag.ExitOnError)
	tr := fs.String("transport", "tcp", "传输：serial（RS-422/485 编程口）| tcp（串口服务器）")
	addr := fs.String("addr", "127.0.0.1:5000", "PLC 地址 host[:port]（tcp）")
	port := fs.String("port", "/dev/ttyUSB0", "串口设备路径（serial）")
	baud := fs.Int("baud", 9600, "波特率（serial）")
	dataBits := fs.Int("dataBits", 7, "数据位（serial，出厂 7）")
	parity := fs.String("parity", "even", "校验：none|even|odd（serial，出厂 even）")
	stopBits := fs.Int("stopBits", 1, "停止位（serial）")
	offset := fs.Int("offset", 0, "D 号（0 起）")
	typ := fs.String("type", "uint16", "数据类型：uint16|int16|uint32|int32|float32|float64")
	probe := fs.Bool("probe", false, "只读 D0 探活")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	fs.Parse(args)

	dt, err := parseDataTypeFlag(*typ)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}
	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch-fx", Protocol: "fxserial", Timeout: model.Duration(*timeout),
			Transport: model.Transport{
				Kind: *tr, Address: *addr, Port: *port,
				Baud: *baud, DataBits: *dataBits, Parity: *parity, StopBits: *stopBits,
			},
		},
		Device: model.Device{ID: "fx-probe", ChannelID: "ch-fx"},
	}
	conn, err := fxserialdrv.New().Open(context.Background(), cfg)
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
		fmt.Println("D0 read ok")
		return
	}
	samples, err := conn.Read(ctx, []driver.ReadSpan{{ID: "cli", Points: []driver.PointRef{{
		ID: "cli", Address: model.Address{Kind: model.AddressRegister, Area: "d", Offset: *offset, Bit: -1}, DataType: dt,
	}}}})
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取失败: %v\n", err)
		os.Exit(1)
	}
	for _, s := range samples {
		fmt.Printf("D%d = %v  quality=%s\n", *offset, s.Value, s.Quality)
	}
}

func simFXSerial(addr string) {
	st := fxsim.NewStore()
	fxsim.PopulateDemo(st)
	ln, err := fxsim.ListenAndServe(addr, st)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 FX 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = ln.Close() }()
	fmt.Printf("fxserial slave listening on %s\n", ln.Addr())
	fmt.Println("  D0=1234  D1=42  D2..D3=float32(25.5)")
	fmt.Printf("  自检: uic fxread -addr %s -offset 0\n", ln.Addr())
	fmt.Println("  Ctrl+C 停止")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
}
