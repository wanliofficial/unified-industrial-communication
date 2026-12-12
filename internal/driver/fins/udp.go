// FINS/UDP 承载。
//
// FINS 有两种以太网信封：FINS/TCP 在 FINS 帧外面套 16 字节的
// `FINS + 长度 + 命令 + 错误码`，并且建链时要做节点号协商；FINS/UDP
// 则是**一条报文就是一帧 FINS**，没有 magic、没有长度前缀、没有协商。
// 所以这里不能复用 framing——它俩唯一相同的只有「发一帧、收一帧」。
//
// 三处与 TCP 的实质差别，都会在实现里体现：
//
//  1. **没有协商。** DA1（目标节点）只能来自配置；SA1（源节点）通常填 0，
//     由 PLC 按 IP 反查。填 0 不是「省略」，而是 UDP 信封的合法取值，
//     与 TCP 里「协商前 DA1 无意义」完全不同。
//  2. **报文边界由 UDP 提供。** 一次 Read 就是一条完整帧，因此不需要
//     ReadFull 拼长度；反过来说，也**不能**按长度字段去拼——长度字段在
//     这里根本不存在。
//  3. **会收到迟到/重复的应答。** UDP 无连接，上一轮的应答可能在下一次
//     请求之后才到；SID 不匹配的报文必须丢掉继续等，而不是当成应答。
//     按 SID 丢弃是这里唯一能用的去重手段（TCP 上几乎不会发生，所以
//     framing 只校验不重试）。
package fins

import (
	"context"
	"fmt"
	"sync"
	"time"

	finscodec "uic/internal/codec/fins"
	"uic/internal/driver"
	"uic/internal/driver/finscore"
	"uic/internal/transport"
)

// DatagramDialer 允许测试注入内存报文通道。
type DatagramDialer func(ctx context.Context, addr string, timeout time.Duration) (transport.Datagram, error)

// defaultUDPPort 与 FINS/TCP 相同（9600）。欧姆龙以太网单元两种信封共用一个
// 端口号，靠报文内容区分，因此端口默认值可以复用。
const defaultUDPPort = finscodec.DefaultPort

// udpFraming 实现 finscore.Transactor：UDP 报文 ↔ FINS 帧。
type udpFraming struct {
	dgram transport.Datagram
	da1   byte
	sa1   byte

	mu  sync.Mutex
	sid byte
}

// Header 返回本次事务的 FINS 请求帧头。
//
// SID 由 RoundTrip 分配，这里固定填 0，与 framing 的约定一致。
func (f *udpFraming) Header() finscodec.Header {
	return finscodec.CommandHeader(f.da1, f.sa1, 0)
}

// RoundTrip 发一帧、收一帧。SID 不匹配的报文（迟到的上一轮应答）丢弃重收。
func (f *udpFraming) RoundTrip(ctx context.Context, req []byte) (finscodec.Frame, error) {
	if len(req) < 12 {
		return finscodec.Frame{}, driver.E(driver.ErrInternal, "request", "",
			"FINS frame too short", false, nil)
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	f.sid++
	sid := f.sid
	frame := append([]byte(nil), req...)
	frame[9] = sid

	if dl, ok := ctx.Deadline(); ok {
		if err := f.dgram.SetDeadline(dl); err != nil {
			return finscodec.Frame{}, driver.E(driver.ErrInternal, "request", "",
				"set deadline", false, err)
		}
	}
	if err := f.dgram.Write(frame); err != nil {
		return finscodec.Frame{}, classifyNetErr("write", err)
	}

	// 丢掉多少条噪声：只在错误消息里体现。UDP 现场（尤其是广播发现之后）
	// 收到别人应答是常态，把「收到 3 条 SID 不符的报文」写进错误里，
	// 运维能立刻分清「没人应答」和「应答串了台」。
	stale := 0
	for {
		raw, err := f.dgram.Read()
		if err != nil {
			if isTimeout(err) {
				if stale > 0 {
					return finscodec.Frame{}, driver.E(driver.ErrTimeout, "read", "",
						fmt.Sprintf("no matching FINS/UDP reply (dropped %d stale datagrams)", stale), true, err)
				}
				return finscodec.Frame{}, driver.E(driver.ErrTimeout, "read", "", "i/o timeout", true, err)
			}
			return finscodec.Frame{}, classifyNetErr("read", err)
		}
		resp, err := finscodec.Parse(raw)
		if err != nil {
			// 单条畸形报文不该毁掉整次事务：它可能只是同一端口上别的服务
			// 发来的包。计数后继续等真正的应答。
			stale++
			continue
		}
		if !resp.IsResponse() || resp.Header.SID != sid {
			stale++
			continue
		}
		if resp.EndCode != 0 {
			return resp, &finscodec.EndCodeError{Code: resp.EndCode}
		}
		return resp, nil
	}
}

func (f *udpFraming) Close() error { return f.dgram.Close() }

// openUDP 建立 FINS/UDP 链路。与 TCP 不同，这里**没有握手**：
// 连上就是可用的，第一帧业务请求同时充当探活。
func (d *Driver) openUDP(ctx context.Context, cfg driver.OpenConfig, addr string) (driver.Conn, error) {
	da1, sa1, err := udpNodes(cfg)
	if err != nil {
		return nil, err
	}
	dgram, err := d.udpDial(ctx, addr, cfg.Channel.EffectiveTimeout())
	if err != nil {
		return nil, driver.E(driver.ErrDisconnected, "dial", cfg.Device.ID,
			fmt.Sprintf("connect udp %s failed", addr), true, err)
	}
	return finscore.New(cfg, &udpFraming{dgram: dgram, da1: da1, sa1: sa1}, finscore.DefaultLimits()), nil
}

// udpNodes 解析 UDP 信封要用的 DA1/SA1。
//
// DA1 来自 device.unitId（FINS 里叫目标节点号）；UDP 没有协商，0 会被部分
// 机型理解为「本网段按 IP 定位」，但更多机型会直接回 0x0301（目标节点不在
// 网内）。因此 0 只作兜底，不猜：配置里没给就按 0 发，错误码原样上报。
func udpNodes(cfg driver.OpenConfig) (byte, byte, error) {
	da1 := cfg.Device.UnitID
	if da1 < 0 || da1 > 254 {
		return 0, 0, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			fmt.Sprintf("FINS/UDP 目标节点号 %d 越界（0..254）", da1), false, nil)
	}
	sa1 := 0
	if v, ok := cfg.Device.Labels["sa1"]; ok {
		n, err := parseByteLabel(v)
		if err != nil {
			return 0, 0, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
				fmt.Sprintf("labels.sa1 %q 不是 0..254 的整数", v), false, err)
		}
		sa1 = n
	}
	return byte(da1), byte(sa1), nil
}

func parseByteLabel(s string) (int, error) {
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		return 0, err
	}
	if n < 0 || n > 254 {
		return 0, fmt.Errorf("out of range: %d", n)
	}
	return n, nil
}
