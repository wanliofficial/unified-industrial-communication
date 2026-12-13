package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"uic/internal/driver"
	lsisxgtdrv "uic/internal/driver/lsisxgt"
	"uic/internal/model"
	xgtsim "uic/internal/sim/lsisxgt"
)

// uic xgtread 是 LS XGT 的自检命令。
//
// 与 faconread 同理由：地址是「内存字母 + 类型字母 + 十进制地址」的变量名，
// 位设备与字设备的布尔量规则不同，命令行先把这两件事摊开：
//   - 字设备（D/M…）上的 bool 必须给 -bit，驱动换算 %MX<字*16+位>；
//   - 位设备（P/M/L/K/F）的 bool 直接按 -offset 作为位号。
func xgtreadCmd(args []string) {
	fs := flag.NewFlagSet("xgtread", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:2004", "PLC 地址 host:port")
	area := fs.String("area", "D", "内存字母：P|M|L|K|F|T|C|D|N|R")
	offset := fs.Int("offset", 0, "地址（十进制）")
	bit := fs.Int("bit", -1, "字设备上的位号 0..15；不解位留 -1")
	typ := fs.String("type", "uint16", "数据类型：uint16|int16|uint32|int32|uint64|int64|float32|float64|bool")
	cpu := fs.String("cpu", "xgk", "CPU 型号：xgk|xgi|xgr|xgb（只影响请求头）")
	write := fs.String("write", "", "写入值；留空为读取")
	probe := fs.Bool("probe", false, "只做一次 %DW0 探活")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	fs.Parse(args)

	dt, err := parseDataTypeFlag(*typ)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}
	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch-xgt", Protocol: "lsis-xgt", Timeout: model.Duration(*timeout),
			Transport: model.Transport{Kind: "tcp", Address: *addr},
		},
		Device: model.Device{ID: "xgt-probe", ChannelID: "ch-xgt", Labels: map[string]string{"cpu": *cpu}},
	}
	conn, err := lsisxgtdrv.New().Open(context.Background(), cfg)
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
		fmt.Println("%DW0 read ok")
		return
	}

	a := model.Address{Kind: model.AddressRegister, Area: strings.ToUpper(*area), Offset: *offset, Bit: *bit}
	if *write == "" {
		samples, err := conn.Read(ctx, []driver.ReadSpan{{ID: "cli", Points: []driver.PointRef{{
			ID: "cli", Address: a, DataType: dt,
		}}}})
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取失败: %v\n", err)
			os.Exit(1)
		}
		for _, s := range samples {
			fmt.Printf("%%%s%s%d = %v  quality=%s\n", a.Area, typeLetter(dt), a.Offset, s.Value, s.Quality)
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
		fmt.Printf("write %%%s%s%d ok=%v\n", a.Area, typeLetter(dt), a.Offset, r.OK)
	}
}

func typeLetter(dt model.DataType) string {
	switch dt {
	case model.TypeBool:
		return "X"
	case model.TypeInt16, model.TypeUint16:
		return "W"
	case model.TypeInt32, model.TypeUint32, model.TypeFloat32:
		return "D"
	case model.TypeInt64, model.TypeUint64, model.TypeFloat64:
		return "L"
	}
	return "W"
}

func simXGT(addr string) {
	st := xgtsim.NewStore()
	xgtsim.PopulateDemo(st)
	ln, err := xgtsim.ListenAndServe(addr, st)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 XGT 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = ln.Close() }()
	fmt.Printf("lsis-xgt slave listening on %s\n", ln.Addr())
	fmt.Println("  %DW0=1234  %DW1=42  %MX0=on")
	fmt.Printf("  自检: uic xgtread -addr %s -area D -offset 0\n", ln.Addr())
	fmt.Println("  Ctrl+C 停止")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
}
