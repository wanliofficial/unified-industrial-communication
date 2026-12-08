// Command vendorguest 是「进程外 vendor 驱动」的**参考 guest 模板**（ADR-0014 / R5-5d-ref）。
//
// 它不实现任何真实的 FOCAS / Euromap 编解码——那不是本仓库能做的事（零 CGO、
// 无厂商 DLL、无 Euromap 63 官方 DTD）。它做的是：用一个**仿真的寄存器/符号内存**
// 充当「厂商设备」，把「一个实现 driver.Driver 契约的进程」该如何经 ADR-0006 的
// net/rpc 契约被拉起、握手、Open/Read/Write/Close 走一遍——**证明 `ext` 接入面对
// FOCAS/Euromap 形态成立**，并给合作方一个可克隆的骨架：
//
//	合作方把 Open/Read/Write 里的「仿真内存」换成真实厂商 SDK 调用
//	（FOCAS 的 Fwlib32.dll / Euromap 63 的文件处理器），其余（Meta/服务注册/
//	环境变量/监听）原样复用，即可产出他们那一侧的真实 vendor guest。
//
// 协议 ID 由环境变量 VENDORGUEST_PROTO 指定（默认 "vendorguest"），使同一份 guest
// 能以 protocol=focas / euromap 注册，从而在 e2e 里真正以这两个 ID 走一次
// ext 全链路。放在 testdata 下：go 工具不把它算进 ./... 的构建与遍历，但仍可被
// `go build ./internal/driverproc/testdata/vendorguest` 显式编译成测试用二进制。
//
// 诚实边界：这是**参考/仿真**，不是真实 vendor codec；它的通过只证明「接入面 +
// RPC 契约」自洽，不代表任何真实 FOCAS/Euromap 设备可采。
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"

	"uic/internal/driver"
	"uic/internal/driverproc"
	"uic/internal/model"
)

// protoID 返回本 guest 注册的驱动 ID：默认 "vendorguest"，可用 VENDORGUEST_PROTO
// 覆盖成 "focas"/"euromap" 等，便于 e2e 以真实协议名验证握手与 ext 路径。
func protoID() string {
	if v := os.Getenv("VENDORGUEST_PROTO"); v != "" {
		return v
	}
	return "vendorguest"
}

type drv struct{ id string }

func (d drv) Meta() driver.Meta {
	return driver.Meta{
		ID:           d.id,
		Name:         "参考 vendor guest（FOCAS/Euromap 形态，仿真）",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp"},
		AddressKinds: []model.AddressKind{model.AddressRegister, model.AddressSymbol},
		Capabilities: driver.Capabilities{
			Read: driver.CapSupported, Write: driver.CapSupported, MultiRead: driver.CapSupported,
		},
		Description: "参考/仿真：证明进程外 vendor 驱动接入面（ADR-0014）。真实 FOCAS/Euromap codec 由合作方实现。",
	}
}

// Open 在合作方实现里应是「连接真实厂商 SDK / 打开 Euromap 文件目录」的地方；
// 这里只初始化一块仿真内存。
func (d drv) Open(_ context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	if cfg.Log != nil {
		cfg.Log.Info("vendorguest_open", "device", cfg.Device.ID, "proto", d.id)
	}
	return &conn{values: map[string]model.Value{}}, nil
}

type conn struct {
	mu     sync.Mutex
	values map[string]model.Value // 已写入的值：按地址规范化键存放
}

// addrKey 把点位地址规范化成稳定的字符串键，兼容 register（area/offset/bit）、
// symbol（path）与 file（fileId/recordId）三种形态——FOCAS 多为 register、Euromap
// 多为 symbol/file。
func addrKey(a model.Address) string {
	switch a.Kind {
	case model.AddressSymbol:
		if a.Path != "" {
			return "sym:" + a.Path
		}
		return fmt.Sprintf("sym:%s:%d", a.Area, a.Offset)
	case model.AddressFile:
		return fmt.Sprintf("file:%d/%d", a.FileID, a.RecordID)
	default:
		return fmt.Sprintf("reg:%s:%d.%d", a.Area, a.Offset, a.Bit)
	}
}

// defaultValue 是「从未写过」时的仿真读数：数值取 offset，布尔取奇偶。
func defaultValue(dt model.DataType, a model.Address) model.Value {
	if dt == model.TypeBool {
		bit := a.Bit
		if bit < 0 {
			bit = a.Offset
		}
		return model.BoolValue(bit%2 == 0)
	}
	return model.NumValue(dt, float64(a.Offset))
}

func (c *conn) Probe(context.Context) error { return nil }

func (c *conn) Read(_ context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]driver.RawSample, 0, 4)
	for _, sp := range spans {
		for _, p := range sp.Points {
			v, ok := c.values[addrKey(p.Address)]
			if !ok {
				v = defaultValue(p.DataType, p.Address)
			}
			out = append(out, driver.RawSample{PointID: p.ID, Quality: model.QualityGood, Value: v})
		}
	}
	return out, nil
}

func (c *conn) Write(_ context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]driver.WriteResult, len(reqs))
	for i, r := range reqs {
		c.values[addrKey(r.Address)] = r.Value
		out[i] = driver.WriteResult{PointID: r.PointID, OK: true, Quality: model.QualityGood}
	}
	return out, nil
}

func (c *conn) Close() error { return nil }

func main() {
	plog := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	d := drv{id: protoID()}

	svc := driverproc.NewService(func(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
		return d.Open(ctx, cfg)
	}, plog)
	if err := svc.SetMeta(d.Meta()); err != nil {
		plog.Error("vendorguest_meta", "error", err.Error())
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
		plog.Error("vendorguest_exit", "error", err.Error())
		os.Exit(1)
	}
}
