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

// managerKey 把「协议 + 完整启动参数」哈希成一个稳定键。
func managerKey(protoID string, opt Options) string {
	raw, _ := json.Marshal(struct {
		Proto   string
		Command []string
		Env     []string
		Dir     string
	}{protoID, opt.Command, opt.Env, opt.Dir})
	sum := sha256.Sum256(raw)
	return protoID + ":" + hex.EncodeToString(sum[:16])
}

// 编译期断言：*Adapter 满足 driver.Driver（管理器返回值直接交给采集层）。
var _ driver.Driver = (*Adapter)(nil)
