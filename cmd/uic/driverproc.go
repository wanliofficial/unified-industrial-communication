package main

// driverproc.go 是「进程外驱动」子进程的入口：被主进程以 `uic -driverproc` 拉起，
// 读环境变量拿到 host 分配的传输端点（Unix：UIC_DRIVERPROC_SOCK 的 UDS 路径；
// Windows/回退：UIC_DRIVERPROC_ADDR_FILE 会合地址 + UIC_DRIVERPROC_TOKEN 连接令牌），
// 起 net/rpc 服务，把 host 转发的 Open/Read/Write/Probe/Close 调用转发给一个真正的
// driver.Conn（由 -protocol 指定的已注册驱动提供）。
//
// 这是 G7「进程外驱动」的落地：第三方/异构协议驱动跑在独立进程里，与主进程用
// 标准库 net/rpc over UDS 通信（ADR-0001 §5.2 + ADR-0006：不引入 gRPC/protobuf，
// 守住零依赖与无 CGO）。子进程崩溃只影响走它的设备，不拖垮主采集循环。
//
// 用法（host 侧配置 exec 块给出）：
//
//	uic -driverproc -protocol virtual -log-level info
//
// 协议必须是已注册的驱动 ID（RegisterBuiltins 之后）。当前用内置 virtual 作
// 端到端验证的参考实现；第三方场景替换为编译进该子进程的任意驱动即可。

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	goruntime "runtime"

	"uic/internal/driver"
	"uic/internal/driverproc"
	uicruntime "uic/internal/runtime"
)

// driverprocCmd 是 `uic -driverproc` 的入口。
func driverprocCmd(args []string) {
	fs := flag.NewFlagSet("driverproc", flag.ExitOnError)
	protocol := fs.String("protocol", "", "实现的驱动协议 ID（必须是已注册的驱动）")
	logLevel := fs.String("log-level", "info", "日志级别：debug|info|warn|error")
	fs.Parse(args)

	if *protocol == "" {
		fmt.Fprintln(os.Stderr, "-protocol 不能为空（进程外驱动必须指定驱动 ID）")
		os.Exit(2)
	}

	// 传输选择：Unix 用 UDS（UIC_DRIVERPROC_SOCK），Windows/回退用仅回环 TCP
	// （UIC_DRIVERPROC_ADDR_FILE 会合地址 + UIC_DRIVERPROC_TOKEN 连接级令牌）。
	// 未显式指定网络时按平台默认（driverproc.Serve 内部同口径）。
	network := os.Getenv(driverproc.EnvNet)
	endpoint := os.Getenv(driverproc.EnvSock)
	token := ""
	if network == driverproc.NetworkTCP {
		endpoint = os.Getenv(driverproc.EnvAddrFile)
		token = os.Getenv(driverproc.EnvToken)
		if endpoint == "" || token == "" {
			fmt.Fprintln(os.Stderr, "TCP 回退需要 UIC_DRIVERPROC_ADDR_FILE 与 UIC_DRIVERPROC_TOKEN（应由主进程注入）")
			os.Exit(2)
		}
	} else if endpoint == "" {
		fmt.Fprintln(os.Stderr, "环境变量 UIC_DRIVERPROC_SOCK 未设置（应由主进程拉起时注入）")
		os.Exit(2)
	}

	// 注册内置驱动，使 -protocol 能解析到真实 driver.Driver。runtime 已 import
	// 整个二进制，复用其 RegisterBuiltins 避免在两处维护驱动清单。
	if err := uicruntime.RegisterBuiltins(); err != nil {
		fmt.Fprintf(os.Stderr, "注册驱动失败: %v\n", err)
		os.Exit(1)
	}

	drv, ok := driver.Get(*protocol)
	if !ok {
		fmt.Fprintf(os.Stderr, "驱动 %q 未注册\n", *protocol)
		os.Exit(2)
	}

	log := newDriverprocLogger(*logLevel)
	meta := drv.Meta()

	svc := driverproc.NewService(func(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
		return drv.Open(ctx, cfg)
	}, log)
	if err := svc.SetMeta(meta); err != nil {
		log.Error("driverproc_guest_meta", "error", err.Error())
		os.Exit(1)
	}

	log.Info("driverproc_guest_started", "protocol", *protocol, "network", resolveGuestNetwork(network),
		"endpoint", endpoint, "sdkVersion", meta.SDKVersion)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := svc.Serve(ctx, resolveGuestNetwork(network), endpoint, token); err != nil {
		log.Error("driverproc_guest_exit", "error", err.Error())
		os.Exit(1)
	}
}

// resolveGuestNetwork 把空网络解析成平台默认，供日志与 Serve 使用（与 host 侧
// driverproc.resolveNetwork 同口径；此处以显式常量表达，避免依赖内部函数）。
func resolveGuestNetwork(network string) string {
	if network == driverproc.NetworkTCP {
		return driverproc.NetworkTCP
	}
	if network == driverproc.NetworkUnix {
		return driverproc.NetworkUnix
	}
	if goruntime.GOOS == "windows" {
		return driverproc.NetworkTCP
	}
	return driverproc.NetworkUnix
}

// newDriverprocLogger 构造子进程日志（stderr 输出，host 会把它并进自己的日志）。
func newDriverprocLogger(level string) *slog.Logger {
	var lv slog.Level
	switch level {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lv}))
}
