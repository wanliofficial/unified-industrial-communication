package driverproc

// manager.go 管理进程外驱动宿主的生命周期，并按「协议 + 启动命令」复用。
//
// 为什么要按命令而不是只按协议复用：灰度期间可能同时存在「旧版驱动」与「新版
// 驱动」两条命令，只按协议做键会把它们错误地合并成同一个子进程。反过来，同一
// 协议 + 同一命令的多条通道理应共享一个子进程（子进程内部按 ConnID 区分设备），
// 否则每条通道都拉起一个进程，资源与端口占用都会失控。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"sync"

	"uic/internal/driver"
)

// Manager 是进程外驱动宿主的注册表。零值不可用，用 NewManager 构造。
type Manager struct {
	mu      sync.Mutex
	entries map[string]*Adapter
	log     *slog.Logger
}

// NewManager 构造管理器。log 为 nil 时用 slog.Default()。
func NewManager(log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	return &Manager{entries: map[string]*Adapter{}, log: log}
}

// Driver 返回 protoID 对应的进程外驱动适配器；首次调用会拉起子进程并取回
// 元数据（能力声明），之后按 key 复用。
//
// 返回 error 的情形：命令为空、子进程起不来、握手/元数据失败。装配期拿到错误
// 比运行期反复「设备连接失败」更早暴露问题。
func (m *Manager) Driver(protoID string, opt Options) (*Adapter, error) {
	key := managerKey(protoID, opt)

	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.entries[key]; ok {
		return a, nil
	}
	if opt.Log == nil {
		opt.Log = m.log
	}
	host := NewHost(opt, protoID)
	meta, err := host.Meta()
	if err != nil {
		// 半成品子进程必须收掉：否则每次装配失败都漏一个进程。
		_ = host.Stop()
		return nil, err
	}
	a := NewAdapter(host, protoID, meta)
	m.entries[key] = a
	return a, nil
}

// Close 停止全部子进程并清空注册表。可重复调用。
func (m *Manager) Close() error {
	m.mu.Lock()
	entries := m.entries
	m.entries = map[string]*Adapter{}
	m.mu.Unlock()

	var first error
	for _, a := range entries {
		if err := a.host.Stop(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Key 返回 (protoID, opt) 对应的宿主键。热更新时用它计算「当前配置还需要哪些
// 宿主」，与 KeepOnly 配合做回收。Log 不参与键。
func (m *Manager) Key(protoID string, opt Options) string {
	return managerKey(protoID, opt)
}

// KeepOnly 停止并移除键不在 keep 里的宿主，返回被回收的协议 ID 列表。
//
// 采用「按配置对账」而不是「每个 collector 引用计数」：热更新里旧 collector 的
// Close 是异步的（scheduler.Remove 起 goroutine 关连接），引用计数会在「旧设备
// 重建」的窗口里瞬间归零，把仍在用的子进程误杀再重拉——一次改点位就重启驱动。
// 对账只看「最终配置还需要谁」，与 Close 的时序无关。
func (m *Manager) KeepOnly(keep map[string]bool) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var stopped []string
	for k, a := range m.entries {
		if keep[k] {
			continue
		}
		_ = a.host.Stop()
		delete(m.entries, k)
		stopped = append(stopped, a.protoID)
	}
	return stopped
}

// managerKey 把「协议 + 完整启动参数」哈希成一个稳定键。
func managerKey(protoID string, opt Options) string {
	raw, _ := json.Marshal(struct {
		Proto       string
		Command     []string
		Env         []string
		Dir         string
		SHA256      string
		PubKey      string
		SigFile     string
		Manifest    string
		ManifestSig string
		Network     string
	}{protoID, opt.Command, opt.Env, opt.Dir, opt.SHA256, opt.PubKey, opt.SigFile,
		opt.Manifest, opt.ManifestSig, resolveNetwork(opt.Network)})
	sum := sha256.Sum256(raw)
	return protoID + ":" + hex.EncodeToString(sum[:16])
}

// 编译期断言：*Adapter 满足 driver.Driver（管理器返回值直接交给采集层）。
var _ driver.Driver = (*Adapter)(nil)
