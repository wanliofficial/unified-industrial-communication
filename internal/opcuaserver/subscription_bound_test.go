package opcuaserver

// subscription_bound_test.go 守护「订阅 / 监视项数量上限」。
//
// 即便在 MaxClients 之内，单个已激活客户端反复 CreateSubscription /
// CreateMonitoredItems 也能让 s.subs 与各 sub.items 无界增长（远程内存 DoS）。
// 修复后：每会话订阅数、每订阅监视项数都有硬上限，超限用 OPC UA 标准状态码拒绝。

import (
	"testing"

	ua "uic/internal/codec/opcua"
)

func subCount(srv *Server, sessionID uint32) int {
	return srv.countSubscriptions(sessionID)
}

// TestSubscriptionLimitPerSession：建到上限后再建应被拒（BadTooManySubscriptions），
// 且会话持有的订阅数不超过上限。
func TestSubscriptionLimitPerSession(t *testing.T) {
	srv := newSim(t)
	c := dial(t, srv)
	c.hello(srv)
	c.open()
	token := c.createSession()

	for i := 0; i < maxSubscriptionsPerSession; i++ {
		c.createSubscription(token, 100, 10)
	}
	if got := subCount(srv, token.ID); got != maxSubscriptionsPerSession {
		t.Fatalf("subscriptions = %d, want %d", got, maxSubscriptionsPerSession)
	}

	// 再建一条：应返回服务级故障 BadTooManySubscriptions。
	id, body := c.call(ua.SvcCreateSubscriptionRequest, ua.CreateSubscriptionRequest{
		Header:                      ua.RequestHeader{RequestHandle: 900, AuthenticationToken: token},
		RequestedPublishingInterval: 100,
		RequestedLifetimeCount:      30,
		RequestedMaxKeepAliveCount:  10,
		PublishingEnabled:           true,
	}.Encode())
	if id != ua.SvcServiceFaultResponse {
		t.Fatalf("over-limit create must fault, got service id %d", id)
	}
	if f := decodeFault(c.t, body); f.Header.ServiceResult != ua.StatusBadTooManySubscriptions {
		t.Fatalf("over-limit fault = %#x, want BadTooManySubscriptions %#x",
			f.Header.ServiceResult, ua.StatusBadTooManySubscriptions)
	}
	if got := subCount(srv, token.ID); got != maxSubscriptionsPerSession {
		t.Fatalf("subscriptions after rejected create = %d, want %d (must not grow)", got, maxSubscriptionsPerSession)
	}
}

// TestMonitoredItemLimitPerSubscription：监视项建到上限后再建应逐项错误
// （BadTooManyMonitoredItems），已建成的项仍有效（OPC UA per-item 语义）。
func TestMonitoredItemLimitPerSubscription(t *testing.T) {
	srv := newSim(t)
	c := dial(t, srv)
	c.hello(srv)
	c.open()
	token := c.createSession()
	subID := c.createSubscription(token, 100, 10)

	// 先建满上限。
	for i := 0; i < maxMonitoredItemsPerSubscription; i++ {
		res := c.monitor(token, subID, ua.StringNode(2, "Plant.Temperature"))
		if len(res) != 1 || res[0].StatusCode != ua.StatusGood {
			t.Fatalf("warm-up item %d: %+v", i, res)
		}
	}

	// 再请求一个：应被逐项错误，而不拖垮整条请求。
	res := c.monitor(token, subID, ua.StringNode(2, "Plant.Temperature"))
	if len(res) != 1 {
		t.Fatalf("results = %d, want 1", len(res))
	}
	if res[0].StatusCode != ua.StatusBadTooManyMonitoredItems {
		t.Fatalf("over-limit item status = %#x, want BadTooManyMonitoredItems %#x",
			res[0].StatusCode, ua.StatusBadTooManyMonitoredItems)
	}

	// 订阅内的监视项数量不得超过上限。
	srv.mu.RLock()
	got := len(srv.subs[subID].items)
	srv.mu.RUnlock()
	if got != maxMonitoredItemsPerSubscription {
		t.Fatalf("monitored items = %d, want %d", got, maxMonitoredItemsPerSubscription)
	}
}
