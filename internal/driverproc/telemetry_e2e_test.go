package driverproc_test

// telemetry_e2e_test.go 是「进程外驱动的日志与埋点必须跨进程」的端到端回归。
//
// 它拉起 testdata/logguest（一个**直接**用 cfg.Log / cfg.Metrics、完全不判空的最小
// 驱动），经真实的 Host + UDS + gob 跑 Open/Read，然后断言：
//   - 驱动在子进程里打的日志出现在主进程的日志流里（含 device/channel/origin 属性）；
//   - 驱动在子进程里做的计数与观测出现在主进程注入的 driver.Metrics 上；
//   - 计数在子进程侧聚合（两次 +1 → 主进程看到 2，而不是两条 1）。
//
// 反过来说：如果 guest 哪天又把 nil 的 Log/Metrics 交给驱动，logguest 会在 Open 里
// 直接 panic，子进程崩溃，本测试变红——这正是内置驱动（iec104 等）会踩的坑。

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/driverproc"
	"uic/internal/model"
	"uic/internal/obs"
)

var (
	logguestOnce sync.Once
	logguestBin  string
	logguestErr  error
)

// buildLogGuest 编译 testdata/logguest 成测试用子进程二进制（整场只编一次）。
func buildLogGuest(t *testing.T) string {
	t.Helper()
	logguestOnce.Do(func() {
		_, file, _, _ := runtime.Caller(0)
		root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
		dir, err := os.MkdirTemp("", "uic-logguest-testbin")
		if err != nil {
			logguestErr = err
			return
		}
		bin := filepath.Join(dir, "logguest")
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		cmd := exec.Command(goBin(), "build", "-o", bin, "./internal/driverproc/testdata/logguest")
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			logguestErr = err
			t.Logf("build output:\n%s", out)
			return
		}
		logguestBin = bin
	})
	if logguestErr != nil {
		t.Fatalf("编译 logguest 失败: %v", logguestErr)
	}
	return logguestBin
}

// recMetrics 是测试侧的 driver.Metrics 落地：记录被重放进来的增量与观测。
type recMetrics struct {
	mu       sync.Mutex
	counters map[string]float64
	observed map[string][]float64
}

func newRecMetrics() *recMetrics {
	return &recMetrics{counters: map[string]float64{}, observed: map[string][]float64{}}
}

func (m *recMetrics) Counter(name string, _ map[string]string) func(float64) {
	return func(d float64) {
		m.mu.Lock()
		m.counters[name] += d
		m.mu.Unlock()
	}
}

func (m *recMetrics) Observe(name string, v float64, _ map[string]string) {
	m.mu.Lock()
	m.observed[name] = append(m.observed[name], v)
	m.mu.Unlock()
}

func (m *recMetrics) counter(name string) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.counters[name]
}

func (m *recMetrics) observes(name string) []float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]float64(nil), m.observed[name]...)
}

// TestEndToEndTelemetryFromGuest 验证日志与埋点真的从子进程流回宿主。
func TestEndToEndTelemetryFromGuest(t *testing.T) {
	ring := obs.NewRing(4096)
	host := driverproc.NewHost(driverproc.Options{
		Command:          []string{buildLogGuest(t)},
		Log:              slog.New(ring),
		HandshakeTimeout: 10 * time.Second,
	}, "logguest")
	if err := host.EnsureUpForTest(); err != nil {
		t.Fatalf("ensureUp: %v", err)
	}
	t.Cleanup(func() { _ = host.StopForTest() })

	metrics := newRecMetrics()
	ad := driverproc.NewAdapter(host, "logguest", driver.Meta{
		ID: "logguest", Name: "日志/埋点回传测试驱动", Version: "0.1.0",
		SDKVersion: driver.SDKVersion, Roles: []driver.Role{driver.RoleMaster},
		Transports: []string{"memory"},
	})
	dev := model.Device{
		ID: "dev-log", UnitID: 1, Enabled: true,
		Points: []model.Point{{
			ID: "p0", DataType: model.TypeFloat32, Enabled: true,
			Address: model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 2},
		}},
	}
	ctx := context.Background()
	conn, err := ad.Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch-log", Protocol: "logguest", Transport: model.Transport{Kind: "memory"}},
		Device:  dev,
		Metrics: metrics,
	})
	if err != nil {
		t.Fatalf("Open: %v（guest 侧若拿到 nil 的 Log/Metrics 会在此崩溃）", err)
	}
	defer conn.Close()

	// Open 期间的日志与计数必须已经随 OpenResult 回传（不含下一次调用的内容）。
	opens := ring.Query("dev-log", "", 0)
	if !hasMsg(opens, "logguest_open") {
		t.Fatalf("Open 的日志未回传，ring = %+v", opens)
	}
	if got := metrics.counter("uic_test_logguest_opens_total"); got != 1 {
		t.Fatalf("opens counter = %v, want 1（埋点未随 OpenResult 回传）", got)
	}
	for _, e := range opens {
		if e.Message != "logguest_open" {
			continue
		}
		if fmtAttr(e.Attrs["origin"]) != "driverproc" {
			t.Fatalf("origin = %v, want driverproc（证明记录来自子进程而不是宿主本地）", e.Attrs["origin"])
		}
		if fmtAttr(e.Attrs["channel"]) != "ch-log" || fmtAttr(e.Attrs["protocol"]) != "logguest" {
			t.Fatalf("attrs = %+v, want channel/protocol", e.Attrs)
		}
	}

	if err := conn.Probe(ctx); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if _, err := conn.Read(ctx, []driver.ReadSpan{{ID: "s0", Points: []driver.PointRef{{
		ID: "p0", Address: model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 2},
		DataType: model.TypeFloat32, Length: 2,
	}}}}); err != nil {
		t.Fatalf("Read: %v", err)
	}

	logs := ring.Query("dev-log", "", 0)
	if !hasMsg(logs, "logguest_read") {
		t.Fatalf("Read 的 warn 日志未回传，ring = %+v", logs)
	}
	// With("phase","read") 派生的属性必须叠加上去。
	for _, e := range logs {
		if e.Message != "logguest_read" {
			continue
		}
		if e.Level != "warn" {
			t.Fatalf("logguest_read level = %q, want warn", e.Level)
		}
		if fmtAttr(e.Attrs["phase"]) != "read" {
			t.Fatalf("attrs = %+v, want phase=read", e.Attrs)
		}
		if fmtAttr(e.Attrs["device"]) != "dev-log" {
			t.Fatalf("attrs = %+v, want device=dev-log（driverLogger 的基础属性）", e.Attrs)
		}
	}

	// 两次 +1 必须在子进程侧聚合成一个增量 2。
	if got := metrics.counter("uic_test_logguest_reads_total"); got != 2 {
		t.Fatalf("reads counter = %v, want 2（counter 应在 guest 侧聚合）", got)
	}
	if obs := metrics.observes("uic_test_logguest_points"); len(obs) != 1 || obs[0] != 2 {
		t.Fatalf("observes = %v, want [2]", obs)
	}

	// 不应出现「丢弃」告警：缓冲上限远大于本用例的输出量。
	if hasMsg(logs, "driverproc_telemetry_dropped") {
		t.Fatalf("unexpected telemetry drop: %+v", logs)
	}
}

func hasMsg(entries []obs.Entry, msg string) bool {
	for _, e := range entries {
		if e.Message == msg {
			return true
		}
	}
	return false
}

func fmtAttr(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
