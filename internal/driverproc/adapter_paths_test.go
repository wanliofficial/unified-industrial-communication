package driverproc

// adapter_paths_test.go 补齐 adapter.go 的进程内确定性错误路径：linkError 的三种
// 归一形态，以及「子进程未起来」时 Open/Probe/Read/Write/Close 把 RPC 失败（errNotUp）
// 经 linkError 归一为链路级 ErrDisconnected+Temporary。这些不依赖真实子进程时序，
// 决定「进程边界上的失败能否被采集层识别为断链并重连」——归类错就是设备永久停在故障态。
//
// res.Err.toError() 分支需要子进程真实应答才走到，属子进程侧，端到端用例覆盖，这里不追。

import (
	"context"
	"errors"
	"testing"

	"uic/internal/driver"
)

// notUpHost 返回一个未拉起子进程的 Host：call 会返回 errNotUp，ensureUp 因空 Command
// 返回 "empty command"。两者都是 linkError 的输入，无需真子进程。
func notUpHost() *Host {
	return NewHost(Options{}, "virtual")
}

func TestLinkErrorThreeStates(t *testing.T) {
	if got := linkError(nil); got != nil {
		t.Fatalf("linkError(nil) should be nil, got %v", got)
	}

	// ctx 取消/超时原样透传：KindOf 把它们映射到 ErrTimeout，采集层据此走「链路级、
	// 本轮回退」，而不是整台熔断。
	cases := []struct {
		name string
		err  error
	}{
		{"canceled", context.Canceled},
		{"deadline", context.DeadlineExceeded},
	}
	for _, c := range cases {
		got := linkError(c.err)
		if got != c.err {
			t.Fatalf("linkError(%s) should pass ctx error through unchanged, got %v", c.name, got)
		}
		if k := driver.KindOf(got); k != driver.ErrTimeout {
			t.Fatalf("ctx %s should classify as ErrTimeout, got %q", c.name, k)
		}
	}

	// 其余 RPC 失败（子进程崩溃/未启动/socket 断开）归一为 ErrDisconnected+Temporary，
	// 采集层才会 Close 重连；若归成 ErrInternal 就既不重试也不重连，设备永久停故障态。
	base := errors.New("dial: connection refused")
	got := linkError(base)
	var oe *driver.OpError
	if !errors.As(got, &oe) {
		t.Fatalf("linkError(RPC failure) should be *driver.OpError, got %T: %v", got, got)
	}
	if oe.Kind != driver.ErrDisconnected {
		t.Fatalf("linkError should classify as ErrDisconnected, got %q", oe.Kind)
	}
	if !oe.Temporary {
		t.Fatal("linkError must mark the error Temporary so the collector reconnects")
	}
	if !errors.Is(got, base) {
		t.Fatal("linkError must wrap the original error (errors.Is should find it)")
	}
}

// TestLinkErrorNotUp 钉住「RPC 未起来」这一最常见断链的分类：无论底层是
// errNotUp 还是 spawn 的 "empty command"，都要归一为 ErrDisconnected+Temporary。
func TestLinkErrorNotUp(t *testing.T) {
	h := notUpHost()

	// Open 的 ensureUp 失败路径：空 Command → "empty command" → linkError。
	if _, err := NewAdapter(h, "virtual", driver.Meta{}).Open(context.Background(), driver.OpenConfig{}); err == nil {
		t.Fatal("Open with no subprocess should fail")
	} else {
		assertDisconnected(t, err)
	}

	c := &conn{host: h, connID: "c1", dev: "dev1"}

	// Probe/Read/Write/Close 走 call → errNotUp → linkError。
	if err := c.Probe(context.Background()); err == nil {
		t.Fatal("Probe with no subprocess should fail")
	} else {
		assertDisconnected(t, err)
	}
	_, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s1"}})
	if err == nil {
		t.Fatal("Read with no subprocess should fail")
	} else {
		assertDisconnected(t, err)
	}
	if _, err := c.Write(context.Background(), []driver.WriteRequest{{PointID: "p1"}}); err == nil {
		t.Fatal("Write with no subprocess should fail")
	} else {
		assertDisconnected(t, err)
	}
	// Close 自带 2s 超时上限，但 errNotUp 立即返回。
	if err := c.Close(); err == nil {
		t.Fatal("Close with no subprocess should fail")
	} else {
		assertDisconnected(t, err)
	}
}

func assertDisconnected(t *testing.T, err error) {
	t.Helper()
	var oe *driver.OpError
	if !errors.As(err, &oe) {
		t.Fatalf("expected *driver.OpError, got %T: %v", err, err)
	}
	if oe.Kind != driver.ErrDisconnected || !oe.Temporary {
		t.Fatalf("expected ErrDisconnected+Temporary, got kind=%q temporary=%v", oe.Kind, oe.Temporary)
	}
	// 分类必须是 driver.KindOf 认得的，采集层才能据此丢连接重连。
	if k := driver.KindOf(err); k != driver.ErrDisconnected {
		t.Fatalf("KindOf should be ErrDisconnected, got %q", k)
	}
}

// TestCloseIsIdempotent 覆盖 conn.Close 的已关闭短路（c.closed）：第一次 Close 即便因
// 子进程未起来而失败，也已把 closed 置真；第二次 Close 不再打 RPC，直接返回 nil。
func TestCloseIsIdempotent(t *testing.T) {
	c := &conn{host: notUpHost(), connID: "c1", dev: "dev1"}
	// 第一次 Close 会因 errNotUp 失败（子进程未起来），但已置 closed=true。
	if err := c.Close(); err == nil {
		t.Fatal("first Close should fail with no subprocess")
	}
	// 第二次 Close 必须短路返回 nil，不再打 RPC。
	if err := c.Close(); err != nil {
		t.Fatalf("second Close on already-closed conn should be nil, got %v", err)
	}
}

// TestAdapterMetaPassthrough 钉住 Adapter.Meta 的能力声明透传：采集层据主进程侧的 meta
// 做传输/地址类型校验，必须是配置声明的那一份（Meta 是配置即真相），而非子进程回报。
func TestAdapterMetaPassthrough(t *testing.T) {
	meta := driver.Meta{ID: "virtual"}
	a := NewAdapter(notUpHost(), "virtual", meta)
	if a.Meta().ID != "virtual" {
		t.Fatalf("Adapter.Meta should return declared meta, got %+v", a.Meta())
	}
}
