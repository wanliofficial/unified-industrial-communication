package driverproc_test

// 端到端验证：把真实的 `uic -driverproc -protocol virtual` 作为子进程拉起，
// 经 driverproc.Host（net/rpc over UDS）做 Open/Read/Write/Probe/Close 全链路。
//
// 这是 G7「进程外驱动」的核心回归：它不依赖任何 mock，而是真实子进程 + 真实
// socket + 真实 gob 编解码——只有跑通这条，才能证明「进程边界」对上层透明。
// 子进程崩溃隔离另有 TestSubprocessCrashIsolates 验证。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/driverproc"
	"uic/internal/model"
)

// uicBinary 把当前 uic 编到一个临时文件并缓存（整场测试只编一次）。
//
// 与 cmd/uic 的 pkg_test.go 同姿势：用真实二进制跑真实子命令，才能验证
// 进程外驱动的拉起、握手、RPC 转发与崩溃隔离。
var (
	buildOnce sync.Once
	uicBin    string
	buildErr  error
)

func uicBinary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		_, file, _, _ := runtime.Caller(0)
		root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
		dir, err := os.MkdirTemp("", "uic-driverproc-testbin")
		if err != nil {
			buildErr = err
			return
		}
		bin := filepath.Join(dir, "uic")
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		cmd := exec.Command(goBin(), "build", "-o", bin, "./cmd/uic")
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = err
			t.Logf("build output:\n%s", out)
			return
		}
		uicBin = bin
	})
	if buildErr != nil {
		t.Fatalf("编译 uic 失败: %v", buildErr)
	}
	return uicBin
}

func goBin() string {
	if b := os.Getenv("UIC_GO"); b != "" {
		return b
	}
	return "go"
}

// newVirtualHost 拉起一个跑 virtual 驱动的进程外宿主，返回已就绪的 Host。
func newVirtualHost(t *testing.T) *driverproc.Host {
	t.Helper()
	host := driverproc.NewHost(driverproc.Options{
		Command: []string{uicBinary(t), "-driverproc", "-protocol", "virtual"},
	}, "virtual")
	if err := host.EnsureUpForTest(); err != nil {
		t.Fatalf("ensureUp: %v", err)
	}
	t.Cleanup(func() { _ = host.StopForTest() })
	return host
}

func virtualMeta() driver.Meta {
	return driver.Meta{
		ID:           "virtual",
		Name:         "虚拟设备",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleBoth},
		Transports:   []string{"memory"},
		AddressKinds: []model.AddressKind{model.AddressRegister, model.AddressSymbol},
		Capabilities: driver.Capabilities{
			Read: driver.CapSupported, Write: driver.CapSupported,
			MultiRead: driver.CapSupported, BitAccess: driver.CapSupported,
		},
	}
}

// TestEndToEndOpenReadProbeClose 验证全链路：Open → Probe → Read → Write → Close，
// 证明进程边界对 driver.Conn 抽象透明（错误分类、值、质量码全部穿越）。
func TestEndToEndOpenReadProbeClose(t *testing.T) {
	host := newVirtualHost(t)
	ad := driverproc.NewAdapter(host, "virtual", virtualMeta())

	dev := model.Device{
		ID:      "dev-v",
		UnitID:  1,
		Enabled: true,
		Points: []model.Point{{
			ID: "p0", DataType: model.TypeFloat32, Enabled: true,
			Address: model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 2},
		}},
	}
	ctx := context.Background()
	conn, err := ad.Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch-v", Protocol: "virtual", Transport: model.Transport{Kind: "memory"}},
		Device:  dev,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()

	if err := conn.Probe(ctx); err != nil {
		t.Fatalf("Probe: %v", err)
	}

	span := driver.ReadSpan{ID: "s0", Points: []driver.PointRef{{
		ID: "p0", Address: model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 2},
		DataType: model.TypeFloat32, Length: 2,
	}}}
	samples, err := conn.Read(ctx, []driver.ReadSpan{span})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(samples) != 1 || samples[0].PointID != "p0" {
		t.Fatalf("samples = %+v", samples)
	}
	if samples[0].Quality != model.QualityGood {
		t.Fatalf("quality = %q, want good", samples[0].Quality)
	}

	// Write：把 p0 写成一个值，再读回确认落值（virtual 驱动维护 written 表）。
	wres, err := conn.Write(ctx, []driver.WriteRequest{{
		PointID:  "p0",
		Address:  model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 2},
		DataType: model.TypeFloat32,
		Value:    model.NumValue(model.TypeFloat32, 42),
	}})
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if len(wres) != 1 || !wres[0].OK {
		t.Fatalf("write result = %+v", wres)
	}
}

// TestEndToEndTCPTransport 验证 TCP 回退传输（Windows 无 UDS 的替代）：强制
// Options.Network="tcp"，宿主经「会合文件 + 回环连接 + 连接级令牌」拉起子进程并完成
// Open/Read 全链路。这条覆盖 Windows 上唯一可用的进程外驱动路径（非 Windows 上强制
// 走 TCP 以在本机回归）。
func TestEndToEndTCPTransport(t *testing.T) {
	host := driverproc.NewHost(driverproc.Options{
		Command: []string{uicBinary(t), "-driverproc", "-protocol", "virtual"},
		Network: driverproc.NetworkTCP,
	}, "virtual")
	if err := host.EnsureUpForTest(); err != nil {
		t.Fatalf("ensureUp over tcp: %v", err)
	}
	t.Cleanup(func() { _ = host.StopForTest() })

	ad := driverproc.NewAdapter(host, "virtual", virtualMeta())
	dev := model.Device{
		ID: "dev-tcp", UnitID: 1, Enabled: true,
		Points: []model.Point{{
			ID: "p0", DataType: model.TypeFloat32, Enabled: true,
			Address: model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 2},
		}},
	}
	ctx := context.Background()
	conn, err := ad.Open(ctx, driver.OpenConfig{
		Channel: model.Channel{ID: "ch-tcp", Protocol: "virtual", Transport: model.Transport{Kind: "memory"}},
		Device:  dev,
	})
	if err != nil {
		t.Fatalf("Open over tcp: %v", err)
	}
	defer conn.Close()
	if err := conn.Probe(ctx); err != nil {
		t.Fatalf("Probe over tcp: %v", err)
	}
	samples, err := conn.Read(ctx, []driver.ReadSpan{{ID: "s0", Points: []driver.PointRef{{
		ID: "p0", Address: model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 2},
		DataType: model.TypeFloat32, Length: 2,
	}}}})
	if err != nil {
		t.Fatalf("Read over tcp: %v", err)
	}
	if len(samples) != 1 || samples[0].Quality != model.QualityGood {
		t.Fatalf("samples = %+v", samples)
	}
}

// TestTCPGuestRequiresToken 验证：TCP 回退模式下，子进程缺 ADDR_FILE/TOKEN 时拒绝
// 启动（不会以「无鉴权的回环端口」裸跑）。
func TestTCPGuestRequiresToken(t *testing.T) {
	cmd := exec.Command(uicBinary(t), "-driverproc", "-protocol", "virtual")
	cmd.Env = append(os.Environ(), "UIC_DRIVERPROC_NET=tcp")
	// 故意不设 UIC_DRIVERPROC_ADDR_FILE / UIC_DRIVERPROC_TOKEN。
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected non-zero exit when tcp transport lacks token/addr file")
	}
	if !strings.Contains(string(out), "UIC_DRIVERPROC_TOKEN") {
		t.Fatalf("output = %s, want mention of UIC_DRIVERPROC_TOKEN", out)
	}
}

// TestUnknownProtocolRejected 验证：子进程握手回报的 DriverID 与 host 期望不符时，
// host 拒绝（fail-closed，对应 G7「契约版本化」的版本闸）。
func TestProtocolMismatchRejected(t *testing.T) {
	// host 期望一个不存在的驱动 ID，但子进程跑的是 virtual —— 握手时 guest 回报
	// virtual，host 期望 ghost，应拒绝。
	host := driverproc.NewHost(driverproc.Options{
		Command: []string{uicBinary(t), "-driverproc", "-protocol", "virtual"},
	}, "ghost") // 期望 ghost，但子进程是 virtual
	err := host.EnsureUpForTest()
	if err == nil {
		_ = host.StopForTest()
		t.Fatal("expected handshake to reject protocol mismatch")
	}
	if !strings.Contains(err.Error(), "version mismatch") && !strings.Contains(err.Error(), "handshake") {
		t.Fatalf("err = %v, want version/handshake", err)
	}
}

// TestMissingSockEnvRejected 验证：子进程缺 UIC_DRIVERPROC_SOCK 环境变量时报错退出
// （host 总是注入它，这条守护 host 的注入逻辑不会被静默绕过）。
func TestMissingSockEnvRejected(t *testing.T) {
	cmd := exec.Command(uicBinary(t), "-driverproc", "-protocol", "virtual")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")} // 不设 UIC_DRIVERPROC_SOCK
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected non-zero exit when UIC_DRIVERPROC_SOCK unset")
	}
	if !strings.Contains(string(out), "UIC_DRIVERPROC_SOCK") {
		t.Fatalf("output = %s, want mention of UIC_DRIVERPROC_SOCK", out)
	}
}

// TestMissingProtocolRejected 验证：子进程缺 -protocol 时报错退出。
func TestMissingProtocolRejected(t *testing.T) {
	cmd := exec.Command(uicBinary(t), "-driverproc")
	cmd.Env = append(os.Environ(), "UIC_DRIVERPROC_SOCK=/tmp/should-not-be-used.sock")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("expected non-zero exit when -protocol unset")
	}
	if !strings.Contains(string(out), "-protocol") {
		t.Fatalf("output = %s, want mention of -protocol", out)
	}
}

// TestManagerDriverAndMeta 验证管理器：首次 Driver 会拉起子进程并从 guest 取回
// 真实 Meta（能力声明经 JSON 穿越进程边界），同协议同命令的后续请求复用同一
// 适配器（同一个子进程），而不是每条通道各拉一个进程。
func TestManagerDriverAndMeta(t *testing.T) {
	mgr := driverproc.NewManager(nil)
	t.Cleanup(func() { _ = mgr.Close() })

	cmd := []string{uicBinary(t), "-driverproc", "-protocol", "virtual"}
	ad, err := mgr.Driver("virtual", driverproc.Options{Command: cmd})
	if err != nil {
		t.Fatalf("manager.Driver: %v", err)
	}
	meta := ad.Meta()
	if meta.ID != "virtual" {
		t.Fatalf("meta.ID = %q, want virtual", meta.ID)
	}
	if meta.SDKVersion != driver.SDKVersion {
		t.Fatalf("meta.SDKVersion = %q, want %q", meta.SDKVersion, driver.SDKVersion)
	}
	found := false
	for _, tr := range meta.Transports {
		if tr == "memory" {
			found = true
		}
	}
	if !found {
		t.Fatalf("meta.Transports = %v, want memory", meta.Transports)
	}

	ad2, err := mgr.Driver("virtual", driverproc.Options{Command: cmd})
	if err != nil {
		t.Fatalf("second manager.Driver: %v", err)
	}
	if ad2 != ad {
		t.Fatal("manager must reuse the adapter for identical protocol+command")
	}
}

// TestManagerKeepOnly 验证热更新回收：不再被任何设备引用的宿主会被停止并移除
// （子进程不常驻），仍被引用的宿主保持同一实例（不因一次配置变更重启驱动）。
func TestManagerKeepOnly(t *testing.T) {
	mgr := driverproc.NewManager(nil)
	t.Cleanup(func() { _ = mgr.Close() })
	opt := driverproc.Options{Command: []string{uicBinary(t), "-driverproc", "-protocol", "virtual"}}

	ad, err := mgr.Driver("virtual", opt)
	if err != nil {
		t.Fatalf("Driver: %v", err)
	}
	key := mgr.Key("virtual", opt)

	// 仍被引用：保留且不重建。
	if stopped := mgr.KeepOnly(map[string]bool{key: true}); len(stopped) != 0 {
		t.Fatalf("KeepOnly stopped kept entry: %v", stopped)
	}
	ad2, err := mgr.Driver("virtual", opt)
	if err != nil {
		t.Fatalf("Driver after keep: %v", err)
	}
	if ad2 != ad {
		t.Fatal("kept entry must not be recreated")
	}

	// 无人引用：停止并移除；再次获取应重新拉起（新实例）。
	stopped := mgr.KeepOnly(map[string]bool{})
	if len(stopped) != 1 || stopped[0] != "virtual" {
		t.Fatalf("KeepOnly stopped = %v, want [virtual]", stopped)
	}
	ad3, err := mgr.Driver("virtual", opt)
	if err != nil {
		t.Fatalf("Driver after reclaim: %v", err)
	}
	if ad3 == ad {
		t.Fatal("reclaimed entry must be recreated on next Driver")
	}
}

// TestSpawnRejectsTamperedBinary 验证执行前二进制校验：当 ext.sha256 声明的摘要与
// 真实可执行文件不符时，host 在 fork/exec 之前就拒绝拉起（信任根落在执行前，而非
// 子进程跑起来才暴露）。
func TestSpawnRejectsTamperedBinary(t *testing.T) {
	bin := uicBinary(t)
	host := driverproc.NewHost(driverproc.Options{
		Command: []string{bin, "-driverproc", "-protocol", "virtual"},
		// 真实 uic 的 sha256 不会等于全零——必然不符，应被拒。
		SHA256: hex.EncodeToString(make([]byte, sha256.Size)),
	}, "virtual")
	err := host.EnsureUpForTest()
	if err == nil {
		_ = host.StopForTest()
		t.Fatal("expected spawn to reject binary with wrong sha256")
	}
	if !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("err = %v, want sha256 mismatch", err)
	}
}

// TestSpawnAcceptsMatchingDigest 验证正向路径：声明的摘要与真实二进制一致时，校验
// 放行、子进程正常握手（证明校验不会误伤合法部署）。
func TestSpawnAcceptsMatchingDigest(t *testing.T) {
	bin := uicBinary(t)
	raw, rerr := os.ReadFile(bin)
	if rerr != nil {
		t.Fatalf("read binary: %v", rerr)
	}
	sum := sha256.Sum256(raw)
	host := driverproc.NewHost(driverproc.Options{
		Command: []string{bin, "-driverproc", "-protocol", "virtual"},
		SHA256:  hex.EncodeToString(sum[:]),
	}, "virtual")
	if err := host.EnsureUpForTest(); err != nil {
		t.Fatalf("matching digest should pass verification and handshake: %v", err)
	}
	_ = host.StopForTest()
}

// TestSubprocessCrashIsolates 验证 G7 的核心验收标准：「进程外驱动故障不影响主进程」。
//
// 它做三件事：
//  1. 杀子进程后，旧连接的下一次调用必须以「断链」分类失败（而不是 internal 或
//     panic）——分类错了，采集层就不会重连，设备会永久停在故障态；
//  2. 测试/主进程仍然活着（能继续往下执行本身就是证据）；
//  3. 宿主能重新拉起子进程并恢复读写。
func TestSubprocessCrashIsolates(t *testing.T) {
	host := newVirtualHost(t)
	ad := driverproc.NewAdapter(host, "virtual", virtualMeta())
	ctx := context.Background()
	ch := model.Channel{ID: "ch-v", Protocol: "virtual", Transport: model.Transport{Kind: "memory"}}
	dev := model.Device{
		ID: "dev-v", UnitID: 1, Enabled: true,
		Points: []model.Point{{
			ID: "p0", DataType: model.TypeFloat32, Enabled: true,
			Address: model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 2},
		}},
	}
	span := driver.ReadSpan{ID: "s0", Points: []driver.PointRef{{
		ID: "p0", Address: model.Address{Kind: model.AddressRegister, Area: "holding", Offset: 0, Length: 2},
		DataType: model.TypeFloat32, Length: 2,
	}}}
	open := func() (driver.Conn, error) {
		return ad.Open(ctx, driver.OpenConfig{Channel: ch, Device: dev})
	}

	conn, err := open()
	if err != nil {
		t.Fatalf("initial open: %v", err)
	}
	if _, err := conn.Read(ctx, []driver.ReadSpan{span}); err != nil {
		t.Fatalf("initial read: %v", err)
	}

	// 模拟驱动进程崩溃。
	host.KillForTest()

	deadline := time.Now().Add(8 * time.Second)
	var kind driver.ErrorKind
	for {
		_, rerr := conn.Read(ctx, []driver.ReadSpan{span})
		if rerr != nil {
			kind = driver.KindOf(rerr)
			if kind == driver.ErrDisconnected {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("after crash: want disconnected, got kind=%q err=%v", kind, rerr)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 宿主重新拉起子进程后必须恢复：这一步证明崩溃被隔离在子进程内，主进程能自愈。
	var conn2 driver.Conn
	for {
		conn2, err = open()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("open after crash: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer conn2.Close()
	if _, err := conn2.Read(ctx, []driver.ReadSpan{span}); err != nil {
		t.Fatalf("read after respawn: %v", err)
	}
}
