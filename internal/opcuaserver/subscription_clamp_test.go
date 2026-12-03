package opcuaserver

// subscription_clamp_test.go 守护「订阅参数修订」：Publish 是长轮询，单条在途
// Publish 的 goroutine 会挂到 lifetime = lifetime×interval。若 interval / keepAlive /
// lifetime 只有下限没有上限，一个已激活客户端把它们报成 uint32-max，就能让每条
// Publish goroutine 阻塞「数年」——配合每会话并发 Publish 上限仍把在途协程拖成近乎
// 永久占用（协程放大 DoS）。修复后 CreateSubscription 把三者夹到合理上限，修订值
// 如实回给客户端，最坏阻塞时长被封顶。

import (
	"testing"
	"time"

	ua "uic/internal/codec/opcua"
)

// createSubscriptionReq 直接发一条 CreateSubscription 请求并回读修订值。
// 返回 (修订发布周期ms, 修订keepAlive, 修订lifetime, serviceID, body)。
func createSubscriptionReq(t *testing.T, c *client, token ua.NodeID, intervalMS float64, keepAlive, lifetime uint32) (float64, uint32, uint32, uint32, []byte) {
	t.Helper()
	id, body := c.call(ua.SvcCreateSubscriptionRequest, ua.CreateSubscriptionRequest{
		Header:                      ua.RequestHeader{RequestHandle: 30, AuthenticationToken: token},
		RequestedPublishingInterval: intervalMS,
		RequestedLifetimeCount:      lifetime,
		RequestedMaxKeepAliveCount:  keepAlive,
		PublishingEnabled:           true,
	}.Encode())
	if id != ua.SvcCreateSubscriptionResponse {
		t.Fatalf("create subscription: %v", decodeFault(t, body))
	}
	resp, err := ua.DecodeCreateSubscriptionResponse(body)
	if err != nil {
		t.Fatalf("decode create subscription: %v", err)
	}
	return resp.RevisedPublishingInterval, resp.RevisedMaxKeepAliveCount, resp.RevisedLifetimeCount, id, body
}

// TestCreateSubscriptionClampsPublishingInterval：把发布周期报成 uint32-max 毫秒
// （≈49 天），必须被夹到 maxPublishingInterval，修订值如实回给客户端，而不是一字
// 不动地照收。
func TestCreateSubscriptionClampsPublishingInterval(t *testing.T) {
	srv := newSim(t)
	c := dial(t, srv)
	c.hello(srv)
	c.open()
	token := c.createSession()

	// 一个天文数字的周期（毫秒）：1e12 ms ≈ 31.7 年，远超 uint32 也能安全传 float。
	interval, _, _, _, _ := createSubscriptionReq(t, c, token, 1e12, 10, 30)
	if interval > float64(maxPublishingInterval/time.Millisecond) {
		t.Fatalf("revised interval = %v ms, want <= %v (must clamp)", interval, maxPublishingInterval/time.Millisecond)
	}
	if interval != float64(maxPublishingInterval/time.Millisecond) {
		t.Fatalf("revised interval = %v ms, want exactly %v (clamped to upper bound)",
			interval, maxPublishingInterval/time.Millisecond)
	}
}

// TestCreateSubscriptionClampsKeepAliveAndLifetime：keepAlive 与 lifetime 报成
// uint32-max，必须各被夹到上限，且修订后仍有 lifetime >= 3*keepAlive（协议不变量）。
func TestCreateSubscriptionClampsKeepAliveAndLifetime(t *testing.T) {
	srv := newSim(t)
	c := dial(t, srv)
	c.hello(srv)
	c.open()
	token := c.createSession()

	_, keepAlive, lifetime, _, _ := createSubscriptionReq(t, c, token, 100, 1<<30, 1<<31)
	if keepAlive != maxKeepAliveCount {
		t.Fatalf("revised keepAlive = %d, want %d", keepAlive, maxKeepAliveCount)
	}
	if lifetime != maxLifetimeCount {
		t.Fatalf("revised lifetime = %d, want %d", lifetime, maxLifetimeCount)
	}
	if lifetime < 3*keepAlive {
		t.Fatalf("lifetime %d < 3*keepAlive %d, protocol invariant violated", lifetime, 3*keepAlive)
	}
}

// TestCreateSubscriptionClampedCapsWorstCaseBlock：最坏单条 Publish 阻塞时长 =
// 修订后 lifetime × 修订后 interval。三者都报极大值时，乘积必须被封顶，不允许
// 逼近「数年」级别。
func TestCreateSubscriptionClampedCapsWorstCaseBlock(t *testing.T) {
	srv := newSim(t)
	c := dial(t, srv)
	c.hello(srv)
	c.open()
	token := c.createSession()

	interval, keepAlive, lifetime, _, _ := createSubscriptionReq(t, c, token, 1e12, 1<<30, 1<<31)
	worst := time.Duration(lifetime) * time.Duration(interval*float64(time.Millisecond))
	if worst > maxLifetimeCount*maxPublishingInterval {
		t.Fatalf("worst-case publish block = %v, want <= %v", worst, maxLifetimeCount*maxPublishingInterval)
	}
	// 10h = maxLifetimeCount×maxPublishingInterval（3600×10s）。留一点余量给修订语义。
	const tenHours = 10 * time.Hour
	if worst > tenHours {
		t.Fatalf("worst-case publish block = %v, want <= %v", worst, tenHours)
	}
	_ = keepAlive
}
