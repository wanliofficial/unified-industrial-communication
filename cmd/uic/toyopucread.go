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
	toyopucdrv "uic/internal/driver/toyopuc"
	"uic/internal/model"
	tpsim "uic/internal/sim/toyopuc"
)

// uic toyopucread 是 TOYOPUC Computer Link 的自检命令。
func toyopucreadCmd(args []string) {
	fs := flag.NewFlagSet("toyopucread", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:5000", "PLC 地址 host:port")
	area := fs.String("area", "d", "区：字 d/r/s/n；位 m/x/y/l/k/v/p/t/c")
	offset := fs.Int("offset", 0, "序号")
	bit := fs.Int("bit", -1, "字区上的位号 0..15；位区留 -1")
	typ := fs.String("type", "uint16", "数据类型：uint16|int16|uint32|int32|float32|float64|bool")
	write := fs.String("write", "", "写入值；留空为读取")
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
			ID: "ch-tp", Protocol: "toyopuc", Timeout: model.Duration(*timeout),
			Transport: model.Transport{Kind: "tcp", Address: *addr},
		},
		Device: model.Device{ID: "tp-probe", ChannelID: "ch-tp"},
	}
	conn, err := toyopucdrv.New().Open(context.Background(), cfg)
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
			fmt.Printf("%s:%d = %v  quality=%s\n", *area, *offset, s.Value, s.Quality)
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
		fmt.Printf("write %s:%d ok=%v\n", *area, *offset, r.OK)
	}
}

func simToyopuc(addr string) {
	st := tpsim.NewStore()
	tpsim.PopulateDemo(st)
	ln, err := tpsim.ListenAndServe(addr, st)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 TOYOPUC 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = ln.Close() }()
	fmt.Printf("toyopuc slave listening on %s\n", ln.Addr())
	fmt.Println("  D0=1234  D1=42  M0=on")
	fmt.Printf("  自检: uic toyopucread -addr %s -area d -offset 0\n", ln.Addr())
	fmt.Println("  Ctrl+C 停止")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
}
