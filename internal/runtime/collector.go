package runtime

import (
	"context"
	"math"
	"path/filepath"
	"sync"
	"time"

	"uic/internal/driver"
	"uic/internal/driverpkg"
	"uic/internal/driverproc"
	"uic/internal/model"
	"uic/internal/northbound/httpapi"
	"uic/internal/obs"
	"uic/internal/pipeline"
	"uic/internal/planner"
	"uic/internal/scheduler"
)

// collector 是一台设备的采集器：持有连接、批读计划、死区处理器与序号。
//
// 生命周期由调度器驱动：调度器保证同一台设备的 Collect 不会并发；
// collector 自己再用 mu 保护「Close / 手工探活 / 写入」这些可能来自
// 其他协程的入口。连接是懒建立的，因此重启设备不需要 runtime 参与。
type collector struct {
	rt     *Runtime
	dev    model.Device
	ch     model.Channel
	drv    driver.Driver
	plan   []driver.ReadSpan
	points map[string]model.Point
	pipe   *pipeline.Processor

	mu      sync.Mutex
	conn    driver.Conn
	openGen uint64
	opened  bool
	seq     uint64
}

func newCollector(rt *Runtime, dev model.Device, ch model.Channel) (*collector, error) {
	drv, err := resolveDriver(rt, dev, ch)
	if err != nil {
		return nil, err
	}
	if err := checkTransportSupport(drv.Meta(), ch); err != nil {
		return nil, err
	}
	plan, _ := planner.Build(dev, planner.Options{})
	points := make(map[string]model.Point, len(dev.Points))
	for _, p := range dev.Points {
		points[p.ID] = p
	}
	return &collector{
		rt: rt, dev: dev, ch: ch, drv: drv, plan: plan,
		points: points, pipe: pipeline.NewProcessor(),
	}, nil
}

// resolveDriver 决定一条通道用哪个驱动：Ext 非空 → 进程外驱动（子进程），
// 否则 → 进程内注册表。
//
// 优先级明确为「Ext 胜出」：运维显式给通道配了 ext，就是要求这个协议跑在子进程
// 里；即便主进程恰好也注册了同 ID 的内置驱动，也不该悄悄改回进程内执行——那会
// 让「我明明配了隔离」变成一句空话。
func resolveDriver(rt *Runtime, dev model.Device, ch model.Channel) (driver.Driver, error) {
	if ch.Ext != nil {
		if rt.ext == nil {
			return nil, httpapi.Errf(500, "runtime.ext_unavailable", "channel %q: driver process manager not initialized", ch.ID)
		}
		opt := extDriverOptions(ch)
		// 主机版本供驱动包清单做 minHost/maxHost 兼容性判断；dev 构建的
		// "dev" 无法解析为语义版本，清单校验会跳过区间检查（摘要/签名仍强制）。
		opt.HostVersion = rt.version.Version
		// 宿主日志只带「通道/协议」级属性，绝不带设备级：一个子进程按
		// (protocol, command) 复用给多个设备，若把首个设备的 ID 固化成宿主的
		// logger 属性，其余设备回传的日志就会被贴上错的 device 标签。设备归属
		// 由 guest 侧在 Open 时按 args.Device.ID 打在自己的记录里（见
		// driverproc.driverLogger），这里只负责「这是哪个 ext 通道」。
		opt.Log = rt.log.With("channel", ch.ID, "protocol", ch.Protocol, "ext", true)
		ad, err := rt.ext.Driver(ch.Protocol, opt)
		if err != nil {
			return nil, httpapi.Errf(422, "config.ext_driver",
				"channel %q: start driver process %q: %v", ch.ID, ch.Protocol, err)
		}
		return ad, nil
	}
	d, ok := driver.Get(ch.Protocol)
	if !ok {
		return nil, httpapi.Errf(422, "config.invalid_protocol", "protocol %q not registered", ch.Protocol)
	}
	return d, nil
}

// extDriverOptions 从通道的 ext 块构造宿主选项。键只看 Command/Env/Dir（Log 不参与），
// 因此 resolveDriver 与 reconcileExtDrivers 必须用同一个构造函数，否则对账会算错键。
func extDriverOptions(ch model.Channel) driverproc.Options {
	return driverproc.Options{
		Command:     ch.Ext.Command,
		Env:         ch.Ext.Env,
		Dir:         ch.Ext.Dir,
		SHA256:      ch.Ext.SHA256,
		PubKey:      ch.Ext.PubKey,
		SigFile:     ch.Ext.SigFile,
		Manifest:    ch.Ext.Manifest,
		ManifestSig: ch.Ext.ManifestSig,
	}
}

// reconcileExtDrivers 按「最终配置还需哪些进程外驱动」回收不再被引用的子进程。
//
// 判据是「仍有设备挂在该 ext 通道上」：没有设备引用时，子进程即使还活着也只是
// 空占资源。与 KeepOnly 的对账语义配套，避免热更新移除通道/设备后子进程常驻。
func (r *Runtime) reconcileExtDrivers(channels []model.Channel, devices []model.Device) {
	if r.ext == nil {
		return
	}
	chans := make(map[string]model.Channel, len(channels))
	for _, ch := range channels {
		chans[ch.ID] = ch
	}
	keep := make(map[string]bool, len(channels))
	for _, d := range devices {
		ch, ok := chans[d.ChannelID]
		if !ok || ch.Ext == nil {
			continue
		}
		keep[r.ext.Key(ch.Protocol, extDriverOptions(ch))] = true
	}
	if stopped := r.ext.KeepOnly(keep); len(stopped) > 0 {
		r.log.Info("driverproc_reclaimed", "protocols", stopped)
	}
}

// checkExtManifest 在 `uic -check` 静态阶段校验驱动包清单：签名、schema 与
// driverId 绑定。不校验二进制摘要与平台/协议/主机兼容性——那些由
// CheckExtDriverBindings（`-check-ext`）与运行期做。清单与签名文件路径相对
// ext.dir 解析（与 driverproc 的解析规则一致），dir 未配置时用当前目录。
func checkExtManifest(ch model.Channel) error {
	if ch.Ext == nil || ch.Ext.Manifest == "" {
		return nil
	}
	pub, err := driverpkg.DecodePublicKeyHex(ch.Ext.PubKey)
	if err != nil {
		return httpapi.Errf(422, "config.ext_pubkey", "channel %q: ext.manifest requires ext.pubkey: %v", ch.ID, err)
	}
	dir := ch.Ext.Dir
	if dir == "" {
		dir = "."
	}
	manifest := ch.Ext.Manifest
	if !filepath.IsAbs(manifest) {
		manifest = filepath.Join(dir, manifest)
	}
	sig := ch.Ext.ManifestSig
	if sig == "" {
		sig = ch.Ext.Manifest + ".sig"
	}
	if !filepath.IsAbs(sig) {
		sig = filepath.Join(dir, sig)
	}
	// SkipBinary + 空的 Host：只做签名/字段/绑定，不碰摘要与兼容性。
	if _, err := driverpkg.Load(driverpkg.VerifyOptions{
		Dir:              dir,
		ManifestPath:     manifest,
		SignaturePath:    sig,
		PublicKey:        pub,
		ExpectedDriverID: ch.Protocol,
		SkipBinary:       true,
	}); err != nil {
		return httpapi.Errf(422, "config.ext_manifest", "channel %q: driver package check: %v", ch.ID, err)
	}
	return nil
}

// CheckDriverBindings 校验每条通道声明的协议与传输方式是否匹配。
//
// 供 `uic -check` 与 runtime 装配共用，避免两处规则漂移：CI 里 `-check` 通过
// 而运行时启动失败，是最令人困惑的一类不一致。
func CheckDriverBindings(channels []model.Channel) error {
	for _, ch := range channels {
		// 进程外驱动：协议由子进程实现，注册表里查不到。默认的 `uic -check` 不
		// 拉起子进程，因此这里只做结构性校验；传输/地址类型的能力校验留到运行时
		// （resolveDriver 取回真实 Meta 后再 checkTransportSupport）。若需在部署前
		// 覆盖 ext 能力，用 `uic -check -check-ext` 触发 CheckExtDriverBindings。
		if ch.Ext != nil {
			if len(ch.Ext.Command) == 0 || ch.Ext.Command[0] == "" {
				return httpapi.Errf(422, "config.ext_command", "channel %q: ext.command required", ch.ID)
			}
			// 清单校验不需要子进程：验签、schema、driverId 绑定都是纯本地计算。
			// 把失败挡在 `uic -check` 而不是运行期，能省下「部署才发现驱动包
			// 被换掉」的往返。二进制摘要与平台/协议/主机兼容性仍留给
			// `-check-ext`/运行期（摘要要读包目录、兼容性要读当前平台）。
			if err := checkExtManifest(ch); err != nil {
				return err
			}
			continue
		}
		drv, ok := driver.Get(ch.Protocol)
		if !ok {
			return httpapi.Errf(422, "config.invalid_protocol",
				"channel %q: protocol %q not registered", ch.ID, ch.Protocol)
		}
		if err := checkTransportSupport(drv.Meta(), ch); err != nil {
			return err
		}
	}
	return nil
}

// CheckExtDriverBindings 在与 `uic -check` 配套的「可选拉起子进程」模式下，对每个
// ext 通道拉起一次子进程、取回真实 Meta，校验其声明的传输/TLS 能力。这是
// CheckDriverBindings 无法覆盖的部分——ext 驱动的协议由子进程实现，主进程注册表里
// 查不到，能力也只有拉起后才知道。
//
// 默认不启用：`uic -check` 的定位是「纯静态校验、不拉起任何子进程」（CI 里不应
// 因为一次 check 而启动第三方二进制）。仅在运维显式开启 `-check-ext` 时调用本函数；
// mgr 由调用方持有并在结束后 Close，确保 check 退出不残留子进程。
func CheckExtDriverBindings(ctx context.Context, channels []model.Channel, mgr *driverproc.Manager, hostVersion string) error {
	if mgr == nil {
		return httpapi.Errf(500, "runtime.ext_unavailable", "driver process manager not initialized")
	}
	for _, ch := range channels {
		if ch.Ext == nil {
			continue
		}
		opt := extDriverOptions(ch)
		opt.HostVersion = hostVersion
		ad, err := mgr.Driver(ch.Protocol, opt)
		if err != nil {
			return httpapi.Errf(422, "config.ext_driver",
				"channel %q: start driver process %q: %v", ch.ID, ch.Protocol, err)
		}
		if err := checkExtMeta(ad.Meta(), ch); err != nil {
			return err
		}
	}
	return nil
}

// checkExtMeta 校验 ext 驱动声明的能力是否覆盖通道配置（传输 + TLS）。从
// CheckExtDriverBindings 抽出，便于用合成 Meta 单测，无需真拉子进程。
func checkExtMeta(meta driver.Meta, ch model.Channel) error {
	if err := checkTransportSupport(meta, ch); err != nil {
		return err
	}
	// TLS 是能力问题不是转发表问题：ext 驱动没声明 TLSTransports 就配
	// transport.tls=true，说明这份配置「以为加密了」，必须在校验期拒绝，
	// 而不是让它在运行期静默走明文。
	if ch.Transport.TLS && !containsString(meta.TLSTransports, ch.Transport.Kind) {
		return httpapi.Errf(422, "config.unsupported_tls",
			"channel %q: protocol %q does not support TLS over %q (declared TLS transports: %v)",
			ch.ID, ch.Protocol, ch.Transport.Kind, meta.TLSTransports)
	}
	return nil
}

// containsString 判断切片是否包含目标值（Meta 能力集合这类小集合用）。
func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// checkTransportSupport 校验通道的传输方式是否在该驱动的声明范围内。
//
// 这项校验放在装配期而不是 Open 期，是因为它是**静态配置错误**：把
// modbus-tcp 配到串口上永远不会成功，重试一万次也没用。若留到 Open，
// 现场看到的是设备一直「连接失败」，而不是「配置写错了」。
func checkTransportSupport(m driver.Meta, ch model.Channel) error {
	kind := ch.Transport.Kind
	for _, t := range m.Transports {
		if t == kind {
			return nil
		}
	}
	return httpapi.Errf(422, "config.unsupported_transport",
		"channel %q: protocol %q supports transports %v, got %q",
		ch.ID, ch.Protocol, m.Transports, kind)
}

// fingerprint 决定热更新时该设备是否需要重建。通道参数变化也会导致重建，
// 因为地址/超时/并发都是连接级属性。
func fingerprint(dev model.Device, ch model.Channel) string {
	return hashJSON(struct {
		Device  model.Device  `json:"device"`
		Channel model.Channel `json:"channel"`
	}{dev, ch})
}

func (c *collector) ensure(ctx context.Context, gen uint64) error {
	if c.opened && c.conn != nil && c.openGen == gen {
		return nil
	}
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
		c.opened = false
	}
	conn, err := c.drv.Open(ctx, driver.OpenConfig{
		Channel: c.ch,
		Device:  c.dev,
		Log:     c.rt.log.With("device", c.dev.ID, "channel", c.ch.ID, "protocol", c.ch.Protocol),
		Metrics: obs.DriverAdapter{M: c.rt.metrics},
		// 只注入只读的 Get：计算点驱动能读到别的点位，但拿不到写入与订阅
		// 能力，因此不可能绕过采集层的治理。
		Lookup: c.rt.cache.Get,
		// 历史窗口聚合（avg(x, 5m) 等）的只读数据源；同样带 TTL 缓存。
		History: c.rt.historyWindow,
	})
	if err != nil {
		return err
	}
	if err := conn.Probe(ctx); err != nil {
		_ = conn.Close()
		return err
	}
	c.conn = conn
	c.openGen = gen
	c.opened = true
	c.rt.metrics.Inc("uic_driver_connect_total", obs.Labels{
		"device": c.dev.ID, "protocol": c.ch.Protocol, "status": "ok",
	})
	return nil
}

// Collect 执行一轮采集：建链 → 批量读 → 缩放/死区 → 写缓存 → 入 Outbox。
func (c *collector) Collect(ctx context.Context, lease *scheduler.Lease) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	// leader 闸：非 leader 副本不产生采集请求。正常路径下设备已被
	// clusterLoop 停用、根本不会被调度；这里是「角色刚切换、调度器已派发」
	// 的窗口兜底——返回 nil 而不是错误，避免把一次正常的停采记成设备故障。
	if !c.rt.isLeader() {
		return nil
	}

	if err := c.ensure(ctx, lease.Generation); err != nil {
		c.rt.metrics.Inc("uic_driver_connect_total", obs.Labels{
			"device": c.dev.ID, "protocol": c.ch.Protocol, "status": "error",
		})
		c.markUnavailable(lease, err)
		return err
	}

	rctx, cancel := context.WithTimeout(ctx, c.dev.TimeoutOrDefault())
	defer cancel()

	raws, err := c.conn.Read(rctx, c.plan)
	if err != nil {
		// 断链/超时：立刻丢弃连接，下一轮重新建链。
		switch driver.KindOf(err) {
		case driver.ErrDisconnected, driver.ErrTimeout, driver.ErrProtocol:
			_ = c.conn.Close()
			c.conn = nil
			c.opened = false
		}
	}
	if len(c.plan) == 0 {
		return err
	}

	now := time.Now().UTC()
	c.seq++
	seen := make(map[string]bool, len(raws))
	for _, raw := range raws {
		pt, ok := c.points[raw.PointID]
		if !ok {
			continue
		}
		seen[raw.PointID] = true
		c.apply(lease, pt, raw, now)
	}
	// 驱动没有返回的点位不能「保持旧值看起来正常」，必须显式降级。
	for id, pt := range c.points {
		if seen[id] || !pt.Enabled {
			continue
		}
		c.apply(lease, pt, driver.RawSample{
			PointID: id, Quality: model.QualityBad,
			Err: driver.E(driver.ErrProtocol, "read", c.dev.ID, "point missing from response", false, nil),
		}, now)
	}
	return err
}

// Probe 只做连通性检查，不读点位；用于熔断后的探活。
func (c *collector) Probe(ctx context.Context, lease *scheduler.Lease) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.rt.isLeader() {
		return nil
	}
	if err := c.ensure(ctx, lease.Generation); err != nil {
		c.markUnavailable(lease, err)
		return err
	}
	if err := c.conn.Probe(ctx); err != nil {
		_ = c.conn.Close()
		c.conn = nil
		c.opened = false
		return err
	}
	return nil
}

// probeNow 供 device.selftest 命令使用（不经过调度器的探活周期）。
func (c *collector) probeNow(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	gen := uint64(0)
	if c.rt.sched != nil {
		if g, ok := c.rt.sched.Generation(c.dev.ID); ok {
			gen = g
		}
	}
	if err := c.ensure(ctx, gen); err != nil {
		return err
	}
	return c.conn.Probe(ctx)
}

func (c *collector) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	c.conn = nil
	c.opened = false
	return err
}

func (c *collector) apply(lease *scheduler.Lease, pt model.Point, raw driver.RawSample, at time.Time) {
	if !pt.Enabled {
		raw = driver.RawSample{
			PointID: pt.ID, Quality: model.QualityDisabled,
			Err: driver.E(driver.ErrUnsupported, "read", c.dev.ID, "point disabled", false, nil),
		}
	}
	res := c.pipe.Apply(c.dev, pt, raw, at, c.seq)
	if !lease.Live() {
		return
	}
	c.rt.cache.Set(res.Sample)
	if res.Changed {
		c.rt.publish(res.Sample)
	}
}

// markUnavailable 在建链失败时把全部点位置为不可用，避免 API 里留着上一次的好值。
func (c *collector) markUnavailable(lease *scheduler.Lease, err error) {
	q := qualityOf(err)
	now := time.Now().UTC()
	c.seq++
	for _, pt := range c.points {
		if !pt.Enabled {
			continue
		}
		c.apply(lease, pt, driver.RawSample{PointID: pt.ID, Quality: q, Err: err}, now)
	}
}

func qualityOf(err error) model.Quality {
	switch driver.KindOf(err) {
	case driver.ErrTimeout:
		return model.QualityTimeout
	case driver.ErrAddress:
		return model.QualityAddressError
	case driver.ErrDisconnected:
		return model.QualityCommError
	case driver.ErrUnsupported, driver.ErrPermission:
		return model.QualityBad
	}
	return model.QualityBad
}

// ---------------------------------------------------------------------------
// 写入
// ---------------------------------------------------------------------------

type preparedWrite struct {
	item httpapi.WriteItem
	pt   model.Point
	req  driver.WriteRequest
}

// write 在设备 actor 内执行写入，并对成功项做乐观更新（Uncertain），
// confirm=true 时再回读一次确认。
func (c *collector) write(ctx context.Context, reqs []preparedWrite, confirm bool) []httpapi.WriteResult {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now().UTC()
	at := now
	results := make([]httpapi.WriteResult, len(reqs))
	fail := func(i int, q model.Quality, code, msg string) {
		results[i] = httpapi.WriteResult{
			Point: reqs[i].item.Point, OK: false, Quality: q,
			Code: code, Message: msg,
		}
	}

	gen := uint64(0)
	if c.rt.sched != nil {
		if g, ok := c.rt.sched.Generation(c.dev.ID); ok {
			gen = g
		}
	}
	if err := c.ensure(ctx, gen); err != nil {
		for i := range reqs {
			fail(i, qualityOf(err), "driver.write_failed", err.Error())
		}
		return results
	}

	drivers := make([]driver.WriteRequest, 0, len(reqs))
	index := make(map[string]int, len(reqs))
	for i, p := range reqs {
		drivers = append(drivers, p.req)
		index[p.item.Point] = i
	}

	wrs, err := c.conn.Write(ctx, drivers)
	if err != nil && len(wrs) == 0 {
		for i := range reqs {
			fail(i, model.QualityCommError, "driver.write_failed", err.Error())
		}
		return results
	}

	c.seq++
	for _, wr := range wrs {
		i, ok := index[wr.PointID]
		if !ok {
			continue
		}
		if !wr.OK {
			q := wr.Quality
			if q == "" {
				q = model.QualityBad
			}
			msg := "write rejected"
			if wr.Err != nil {
				msg = wr.Err.Error()
			}
			results[i] = httpapi.WriteResult{
				Point: wr.PointID, OK: false, Quality: q,
				Code: "driver.write_failed", Message: msg,
			}
			continue
		}
		results[i] = httpapi.WriteResult{
			Point: wr.PointID, OK: true, Quality: model.QualityUncertain, AppliedAt: &at,
		}
		// 乐观更新：让 UI/SSE 立刻看到目标值，下一次采集负责确认。
		//
		// 必须用 req.Value 而不是 item.Value：调用方可以省略 value.type，
		// 由运行时按点位 dataType 补齐。item.Value 是补之前的原始请求，
		// 拿它写进缓存会得到一个「没有类型」的采样。
		c.rt.cache.Set(model.Sample{
			DeviceID: c.dev.ID, PointID: wr.PointID,
			Value: reqs[i].req.Value, Quality: model.QualityUncertain,
			CollectedAt: now, Seq: c.seq, Unit: reqs[i].pt.Unit,
		})
	}

	// 写入未知点位 / 驱动少返回：显式失败，不能静默。
	for i := range reqs {
		if results[i].Point == "" {
			fail(i, model.QualityBad, "driver.write_failed", "driver returned no result for point")
		}
	}

	if confirm {
		c.confirm(ctx, reqs, results, now)
	}
	return results
}

func (c *collector) confirm(ctx context.Context, reqs []preparedWrite, results []httpapi.WriteResult, at time.Time) {
	for i := range reqs {
		if !results[i].OK {
			continue
		}
		p := reqs[i]
		span := driver.ReadSpan{
			ID:     "confirm:" + p.item.Point,
			Points: []driver.PointRef{driver.PointRefOf(c.dev, p.pt)},
		}
		rctx, cancel := context.WithTimeout(ctx, c.dev.TimeoutOrDefault())
		raws, err := c.conn.Read(rctx, []driver.ReadSpan{span})
		cancel()
		if err != nil || len(raws) == 0 {
			results[i].Quality = model.QualityUncertain
			results[i].Message = "write applied but read-back failed"
			continue
		}
		got := raws[0]
		if got.Quality.IsUsable() && valuesMatch(got.Value, p.req.Value) {
			results[i].Quality = model.QualityGood
			c.rt.cache.Set(model.Sample{
				DeviceID: c.dev.ID, PointID: p.item.Point, Value: got.Value,
				Quality: model.QualityGood, CollectedAt: at, Seq: c.seq, Unit: p.pt.Unit,
			})
			continue
		}
		results[i].Quality = model.QualityUncertain
		results[i].Message = "read-back value differs from written value"
		c.rt.cache.Set(model.Sample{
			DeviceID: c.dev.ID, PointID: p.item.Point, Value: got.Value,
			Quality: model.QualityUncertain, CollectedAt: at, Seq: c.seq, Unit: p.pt.Unit,
		})
	}
}

// valuesMatch 判断读回值是否等于刚写入的值。
//
// 不能直接用 Value.Equal 做逐位比较，两点原因：
//
//  1. 调用方可以省略 value.type，由运行时按点位 dataType 补齐。要比较的
//     是「补齐后的请求值」，而不是原始 JSON——否则空类型永远不等于读回
//     类型，每次写都报「读回不一致」。
//  2. 设备把浮点存成 32/64 位。写入 0.1 读回 0.10000000149 是正常的
//     二次舍入，逐位相等会把一次成功写入报成 uncertain。
//
// 布尔与字符串保持严格：`true` 读成 `false`、`on` 读成 `on ` 都是真问题，
// 放宽只会把它掩盖成「已写入」。
func valuesMatch(got, want model.Value) bool {
	switch want.Type {
	case model.TypeBool:
		return got.Type == want.Type && got.Bool == want.Bool
	case model.TypeString, model.TypeBytes:
		return got.Type == want.Type && got.Text == want.Text
	}
	if !want.Type.IsNumeric() || !got.Type.IsNumeric() {
		return want.Type == got.Type && got.Equal(want)
	}
	var eps float64
	switch want.Type {
	case model.TypeFloat32:
		// float32 的有效位约 7 位十进制，1e-6 留一位余量。
		eps = 1e-6
	case model.TypeFloat64:
		eps = 1e-12
	case model.TypeBCD16, model.TypeBCD32:
		eps = 1e-6
	default:
		// 整数：必须完全相等。读回 777.0000001 说明设备做了缩放，
		// 那不是这次写入的值。
		return got.Num == want.Num
	}
	scale := math.Abs(want.Num)
	if scale < 1 {
		scale = 1
	}
	return math.Abs(got.Num-want.Num) <= eps*scale
}
