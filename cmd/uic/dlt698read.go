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
	dlt698drv "uic/internal/driver/dlt698"
	"uic/internal/model"
	dl698sim "uic/internal/sim/dl698"
)

// uic dlt698read 是 DL/T 698.45 只读采集的自检命令。
//
// 最需要摊开的变量：服务器地址 SA（压缩 BCD）、OAD 写法、以及「数组必须
// 用 [n] 选元素」——不选就直接报错，绝不静默取第 0 项。
func dlt698readCmd(args []string) {
	fs := flag.NewFlagSet("dlt698read", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8000", "终端/表计地址 host:port")
	sa := fs.String("sa", "", "服务器地址 SA（十进制，必填）")
	ca := fs.Int("ca", 0, "客户机地址 CA")
	login := fs.Bool("login", true, "先发链路登录；部分设备可直接 CONNECT")
	oad := fs.String("oad", "40010200", "OAD：40010200 或 4001:2:0[0]")
	typ := fs.String("type", "float64", "数据类型：uint16|int16|uint32|int32|float32|float64|string")
	probe := fs.Bool("probe", false, "只做登录 + 建连")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	fs.Parse(args)

	dt, err := parseDataTypeFlag(*typ)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}
	if *sa == "" && !*probe {
		fmt.Fprintln(os.Stderr, "-sa 必填（服务器地址）")
		os.Exit(2)
	}
	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch-698", Protocol: "dlt698", Timeout: model.Duration(*timeout),
			Transport: model.Transport{Kind: "tcp", Address: *addr},
		},
		Device: model.Device{
			ID: "dlt698-probe", ChannelID: "ch-698",
			Labels: map[string]string{"sa": *sa, "ca": fmt.Sprint(*ca), "login": fmt.Sprint(*login)},
		},
	}
	conn, err := dlt698drv.New().Open(context.Background(), cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = conn.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	if *probe {
		if err := conn.Probe(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "登录/建连失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("login + connect ok")
		return
	}
	samples, err := conn.Read(ctx, []driver.ReadSpan{{ID: "cli", Points: []driver.PointRef{{
		ID:       "cli",
		Address:  model.Address{Kind: model.AddressSymbol, Path: *oad},
		DataType: dt,
	}}}})
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取失败: %v\n", err)
		os.Exit(1)
	}
	for _, s := range samples {
		if s.Err != nil {
			fmt.Fprintf(os.Stderr, "%s 错误: %v\n", s.PointID, s.Err)
			continue
		}
		fmt.Printf("%s = %v  quality=%s\n", *oad, s.Value, s.Quality)
	}
}

func simDlt698(addr string) {
	st := dl698sim.NewStore()
	dl698sim.PopulateDemo(st)
	ln, err := dl698sim.ListenAndServe(addr, st)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 698 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = ln.Close() }()
	fmt.Printf("dlt698 slave listening on %s\n", ln.Addr())
	fmt.Println("  40010200 = octet-string(123456789012)")
	fmt.Println("  20000200 = array(3) of long-unsigned(2413,2413,2413)")
	fmt.Println("  20010200 = double-long(12345678)")
	fmt.Printf("  自检: uic dlt698read -addr %s -sa 201605190907 -oad 20000200[0] -type uint16\n", ln.Addr())
	fmt.Println("  Ctrl+C 停止")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
}
