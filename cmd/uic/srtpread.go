package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"uic/internal/driver"
	gesrtpdrv "uic/internal/driver/gesrtp"
	"uic/internal/model"
	gesrtpsim "uic/internal/sim/gesrtp"
)

// uic srtpread 是 GE SRTP 的自检命令。
//
// 最需要摊开的变量：区字母（%R 是字区，%I/%Q/%M 是位/字节区）、1 起地址、
// 以及「%R 上的 bool 不可能」这条硬边界。
func srtpreadCmd(args []string) {
	fs := flag.NewFlagSet("srtpread", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:18245", "PLC 地址 host:port")
	area := fs.String("area", "R", "区：R|AI|AQ|I|Q|M|T|S|G")
	offset := fs.Int("offset", 1, "地址（1 起）")
	typ := fs.String("type", "uint16", "数据类型：uint16|int16|uint32|int32|uint64|int64|float32|float64|bool")
	write := fs.String("write", "", "写入值；留空为读取")
	probe := fs.Bool("probe", false, "只做握手探活")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	fs.Parse(args)

	dt, err := parseDataTypeFlag(*typ)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}
	cfg := driver.OpenConfig{
		Channel: model.Channel{
			ID: "ch-srtp", Protocol: "ge-srtp", Timeout: model.Duration(*timeout),
			Transport: model.Transport{Kind: "tcp", Address: *addr},
		},
		Device: model.Device{ID: "srtp-probe", ChannelID: "ch-srtp"},
	}
	d := gesrtpdrv.New()
	conn, err := d.Open(context.Background(), cfg)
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
		fmt.Println("handshake ok")
		return
	}

	a := model.Address{Kind: model.AddressRegister, Area: strings.ToUpper(*area), Offset: *offset, Bit: -1}
	if *write == "" {
		samples, err := conn.Read(ctx, []driver.ReadSpan{{ID: "cli", Points: []driver.PointRef{{
			ID: "cli", Address: a, DataType: dt,
		}}}})
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取失败: %v\n", err)
			os.Exit(1)
		}
		for _, s := range samples {
			fmt.Printf("%s%d (%s) = %v  quality=%s\n", a.Area, a.Offset, dt, s.Value, s.Quality)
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
		fmt.Printf("write %s%d ok=%v\n", a.Area, a.Offset, r.OK)
	}
}

func simSRTP(addr string) {
	st := gesrtpsim.NewStore()
	gesrtpsim.PopulateDemo(st)
	ln, err := gesrtpsim.ListenAndServe(addr, st)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 SRTP 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = ln.Close() }()
	fmt.Printf("ge-srtp slave listening on %s\n", ln.Addr())
	fmt.Println("  %R1=1234  %R2=42  %M1=on")
	fmt.Printf("  自检: uic srtpread -addr %s -area R -offset 1\n", ln.Addr())
	fmt.Println("  Ctrl+C 停止")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
}

// parseTypedValue 按目标数据类型解析命令行写入值。
func parseTypedValue(s string, dt model.DataType) (model.Value, error) {
	if dt == model.TypeBool {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "on", "1", "true":
			return model.BoolValue(true), nil
		case "off", "0", "false":
			return model.BoolValue(false), nil
		}
		return model.Value{}, fmt.Errorf("bool 写入值必须是 on|off|1|0，得到 %q", s)
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return model.Value{}, fmt.Errorf("非法数字 %q: %w", s, err)
	}
	return model.NumValue(dt, n), nil
}
