package driverproc

// adapter.go 把 Host（子进程 RPC 客户端）包装成标准库的 driver.Driver /
// driver.Conn，让 runtime 采集层零改动——它只认 driver.Get(protocol) 返回的 Driver。
//
// 一个 Host 对应一个子进程。Adapter 实现 driver.Driver，其 Open 返回的 conn 实现
// driver.Conn，每次 Read/Write/Probe/Close 都经 Host.call 转发到子进程。Conn 是
// per-device 的（每条 host 连接有独立 ConnID），但共享同一个子进程与同一个 Host。
//
// 这与「同进程 driver」的语义差异只有一处：进程边界。错误分类、部分失败语义、
// 能力声明全部原样穿越——这正是把进程边界藏进 driver.Conn 抽象的价值。

import (
	"context"
	"errors"
	"sync"
	"time"

	"uic/internal/driver"
)

// Adapter 是一个进程外驱动的 driver.Driver 适配器。它背后是一个 Host（子进程）。
type Adapter struct {
	host    *Host
	protoID string
	meta    driver.Meta
}

// NewAdapter 构造一个进程外驱动适配器。
//
// meta 来自配置声明（ext:<name> 通道的能力声明）+ 握手时子进程回报的 SDKVersion/
// DriverID 校验。host 必须已能 ensureUp。
func NewAdapter(host *Host, protoID string, meta driver.Meta) *Adapter {
	return &Adapter{host: host, protoID: protoID, meta: meta}
}

// Meta 返回进程外驱动的能力声明。
func (a *Adapter) Meta() driver.Meta { return a.meta }

// Open 在子进程里打开一条设备连接，返回包装后的 driver.Conn。
func (a *Adapter) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	// 先把埋点落地目标交给宿主：子进程里的 driver.Metrics 写入有界缓冲，随应答
	// 回传后由宿主重放进这里注入的注册表。放在 ensureUp 之前，这样连「拉起子进程」
	// 那条 Open 应答里带的日志/埋点也不会丢。
	a.host.setMetrics(cfg.Metrics)
	if err := a.host.ensureUp(); err != nil {
		return nil, linkError(err)
	}
	var res OpenResult
	if err := a.host.call(ctx, "Service.Open", OpenArgs{Channel: cfg.Channel, Device: cfg.Device}, &res); err != nil {
		return nil, linkError(err)
	}
	if res.Err != nil {
		return nil, res.Err.toError()
	}
	return &conn{host: a.host, connID: res.ConnID, dev: cfg.Device.ID}, nil
}

// conn 是一条到进程外设备的连接，实现 driver.Conn。
type conn struct {
	host   *Host
	connID string
	dev    string
	mu     sync.Mutex
	closed bool
}

func (c *conn) Probe(ctx context.Context) error {
	var res ProbeResult
	if err := c.host.call(ctx, "Service.Probe", ProbeArgs{ConnID: c.connID}, &res); err != nil {
		return linkError(err)
	}
	return res.Err.toError()
}

func (c *conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	var res ReadResult
	if err := c.host.call(ctx, "Service.Read", ReadArgs{ConnID: c.connID, Spans: toWireSpans(spans)}, &res); err != nil {
		return nil, linkError(err)
	}
	samples := fromWireSamples(res.Samples)
	if res.Err != nil {
		// 契约 PartialReadError：有成功点则 err 仍可能为 nil——但 res.Err 是子进程
		// 报的整体错误（仅在「全部失败/链路级」时非 nil）。直接返回，让上层按
		// PartialReadError 语义处理（samples 里已有好样本）。
		return samples, res.Err.toError()
	}
	return samples, nil
}

func (c *conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	var res WriteResult
	if err := c.host.call(ctx, "Service.Write", WriteArgs{ConnID: c.connID, Reqs: toWireWriteReqs(reqs)}, &res); err != nil {
		return nil, linkError(err)
	}
	results := fromWireWriteResults(res.Results)
	if res.Err != nil {
		return results, res.Err.toError()
	}
	return results, nil
}

func (c *conn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()
	// Close 没有 ctx 入参，但子进程卡死时不能永久阻塞；给一个短上限。
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var res CloseResult
	if err := c.host.call(ctx, "Service.Close", CloseArgs{ConnID: c.connID}, &res); err != nil {
		return linkError(err)
	}
	return res.Err.toError()
}

// linkError 把「进程边界上的失败」归一成 driver 契约的链路级错误。
//
// 关键点：RPC 失败（子进程崩溃、socket 断开、未启动）在语义上是**断链**，必须
// 归类 ErrDisconnected + Temporary，采集层才会 Close 重连（Open 会经 ensureUp
// 重新拉起子进程）；若归类成 ErrInternal 就既不重试也不重连，设备会永久停在故障态。
//
// ctx 的取消/超时原样透传：KindOf 会把 context.* 映射到 ErrTimeout，采集层据此
// 走「链路级、本轮回退」而不是「配置错、整台熔断」。
func linkError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return driver.E(driver.ErrDisconnected, "driverproc", "", "driver process link lost", true, err)
}

// 编译期断言：conn 实现 driver.Conn，Adapter 实现 driver.Driver。
var (
	_ driver.Driver = (*Adapter)(nil)
	_ driver.Conn   = (*conn)(nil)
)
