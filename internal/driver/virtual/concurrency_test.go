package virtual

import (
	"context"
	"sync"
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
)

// 回归：written map 同时被 Write（写）与 sample（读）访问。Write 漏锁曾经是
// 真实数据竞争——go test -race 直接报，并发写 map 还会触发 fatal error。
// 这里让多个 Write 与 Read 并发跑，确保 written 的读写都在 conn.mu 保护下。
func TestConcurrentWriteReadNoRace(t *testing.T) {
	c := open(t, map[string]string{"mode": "const"})
	p := floatPoint("p1")
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = c.Write(context.Background(), []driver.WriteRequest{{
				PointID: "p1", Address: p.Address, DataType: model.TypeFloat32,
				Value: model.NumValue(model.TypeFloat32, 1.0),
			}})
		}()
		go func() {
			defer wg.Done()
			_, _ = c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{p}}})
		}()
	}
	wg.Wait()
}
