// Command logguest 是「进程外驱动日志/埋点回传」端到端测试用的最小驱动子进程。
//
// 它不注册任何真实协议，只做一件事：在 Open/Read 里**直接拿 cfg.Log 打日志、
// 直接拿 cfg.Metrics 计数与观测**，不判空。这既是回传链路的测试载体，也是
// 回归防线——driver.OpenConfig.Log/Metrics 对进程外驱动必须是可用的非 nil 值，
// 内置驱动（iec104/iec101/knx/secs/iec61850/dnp3/mtconnect）就是这样用的；
// 一旦 guest 侧哪天又把 nil 交出去，这里会立刻 panic、子进程崩溃、e2e 变红。
//
// 放在 testdata 下：go 工具不会把它算进 ./... 的构建与遍历，但它仍可被
// `go build ./internal/driverproc/testdata/logguest` 显式编译成测试用二进制。
package main

import (
	"context"
	"log/slog"
	"os"

	"uic/internal/driver"
	"uic/internal/driverproc"
	"uic/internal/model"
)

const protoID = "logguest"

type drv struct{}

func (drv) Meta() driver.Meta {
	return driver.Meta{
		ID:           protoID,
		Name:         "日志/埋点回传测试驱动",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"memory"},
		AddressKinds: []model.AddressKind{model.AddressRegister},
		Capabilities: driver.Capabilities{
			Read: driver.CapSupported, Write: driver.CapSupported,
			MultiRead: driver.CapSupported,
		},
	}
}

func (drv) Open(_ context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	// 故意不判空：契约要求这两个字段可用。nil → panic → 子进程崩溃。
	cfg.Log.Info("logguest_open", "device", cfg.Device.ID)
	cfg.Metrics.Counter("uic_test_logguest_opens_total", map[string]string{"device": cfg.Device.ID})(1)
	return &conn{log: cfg.Log, metrics: cfg.Metrics, dev: cfg.Device.ID}, nil
}

type conn struct {
	log     *slog.Logger
	metrics driver.Metrics
	dev     string
}

func (c *conn) Probe(context.Context) error { return nil }

func (c *conn) Read(_ context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	// With(...) 派生：属性必须叠加到记录里，且不能覆盖 driverLogger 的 device。
	c.log.With("phase", "read").Warn("logguest_read", "spans", len(spans))
	c.metrics.Observe("uic_test_logguest_points", 2, map[string]string{"device": c.dev})
	c.metrics.Counter("uic_test_logguest_reads_total", map[string]string{"device": c.dev})(1)
	c.metrics.Counter("uic_test_logguest_reads_total", map[string]string{"device": c.dev})(1)

	out := make([]driver.RawSample, 0, 4)
	for _, sp := range spans {
		for _, p := range sp.Points {
			out = append(out, driver.RawSample{
				PointID: p.ID, Quality: model.QualityGood,
				Value: model.NumValue(model.TypeFloat32, 7),
			})
		}
	}
	return out, nil
}

func (c *conn) Write(_ context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	out := make([]driver.WriteResult, len(reqs))
	for i, r := range reqs {
		out[i] = driver.WriteResult{PointID: r.PointID, OK: true, Quality: model.QualityGood}
	}
	return out, nil
}

func (c *conn) Close() error { return nil }

func main() {
	// guest 自己的进程日志（driverproc_guest_* 一类）走 stderr：host 已把子进程
	// stdout/stderr 转发到自己的日志流，这条路径与遥测回传互不依赖。
	plog := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	svc := driverproc.NewService(func(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
		return drv{}.Open(ctx, cfg)
	}, plog)
	if err := svc.SetMeta(drv{}.Meta()); err != nil {
		plog.Error("logguest_meta", "error", err.Error())
		os.Exit(1)
	}

	network := os.Getenv(driverproc.EnvNet)
	endpoint := os.Getenv(driverproc.EnvSock)
	token := ""
	if network == driverproc.NetworkTCP {
		endpoint = os.Getenv(driverproc.EnvAddrFile)
		token = os.Getenv(driverproc.EnvToken)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := svc.Serve(ctx, network, endpoint, token); err != nil {
		plog.Error("logguest_exit", "error", err.Error())
		os.Exit(1)
	}
}
