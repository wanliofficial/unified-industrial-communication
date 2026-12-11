package modbus

import (
	"fmt"
	"net"
	"sync"

	mbcodec "uic/internal/codec/modbus"
)

// UDPServer 是一个内存寄存器模型的 Modbus UDP 从站。
//
// 它按 framing 选择 MBAP / RTU / ASCII 三种帧形态，与 TCP 前端共用 store：
// UDP 只负责「取一条报文 → 解出 (unit, PDU) → 交给 store.handle → 按同一
// 帧形态编码写回」。PDU 语义只实现一份，否则「TCP 回 02、UDP 回 03」这类
// 只在某一种承载上复现的伪故障会无从定位。
//
// 一次 ReadFromUDP 就是一条完整报文，处理完写回源地址——UDP 的报文边界
// 就是协议边界，绝不跨报文拼接。
type UDPServer struct {
	pc      net.PacketConn
	mem     *store
	framing string

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup

	// beforeReply 是测试钩子：非 nil 时用它替代正常应答，返回多条报文
	// 可以模拟「先回错包再回对包」「重复包」。生产路径保持 nil。
	beforeReply func(req []byte) [][]byte
}

// NewUDPServer 创建 UDP 从站；addr 为 "127.0.0.1:0" 时自动分配端口。
// framing 取 "mbap" | "rtu" | "ascii"，空串按 mbap。
func NewUDPServer(addr string, size int, framing string) (*UDPServer, error) {
	// "tcp" 作为 mbap 的别名收下：同一份 MBAP 帧在两种承载上完全一致，
	// 调用方按驱动 ID 传 "tcp" 时不该被迫改名字。
	switch framing {
	case "", "mbap", "tcp":
		framing = "mbap"
	case "rtu", "ascii":
	default:
		return nil, fmt.Errorf("modbus sim: unknown udp framing %q (mbap|rtu|ascii)", framing)
	}
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		return nil, err
	}
	s := &UDPServer{pc: pc, mem: newStore(size), framing: framing}
	s.wg.Add(1)
	go s.loop()
	return s, nil
}

// Addr 返回监听地址（端口为 0 时即内核分配的实际端口）。
func (s *UDPServer) Addr() string { return s.pc.LocalAddr().String() }

// Close 停止收包循环并等待其退出。
func (s *UDPServer) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	err := s.pc.Close()
	s.wg.Wait()
	return err
}

// SetHolding 预置保持寄存器。
func (s *UDPServer) SetHolding(offset int, values ...uint16) { s.mem.setHolding(offset, values...) }

// Holding 读取保持寄存器。
func (s *UDPServer) Holding(offset int) uint16 { return s.mem.holdingAt(offset) }

// SetCoil 预置线圈。
func (s *UDPServer) SetCoil(offset int, v bool) { s.mem.setCoil(offset, v) }

// SetDiscrete 预置离散输入（FC2 的数据源）。
func (s *UDPServer) SetDiscrete(offset int, v bool) { s.mem.setDiscrete(offset, v) }

func (s *UDPServer) loop() {
	defer s.wg.Done()
	// 单个 UDP 报文上限 65507 字节，留足余量即可；更大的报文内核直接丢弃，
	// 读不满也不会截断——ReadFrom 返回的是完整的一条报文。
	buf := make([]byte, 65535)
	for {
		n, addr, err := s.pc.ReadFrom(buf)
		if err != nil {
			return
		}
		req := append([]byte(nil), buf[:n]...)
		for _, out := range s.reply(req) {
			// 写失败（对端端口已关、ICMP 不可达）没有重传语义，主站自己
			// 会超时重试；为此停掉整个从站只会让其余主站的请求一起失败。
			_, _ = s.pc.WriteTo(out, addr)
		}
	}
}

// reply 返回该请求应写回的报文列表（正常为 0 或 1 条）。
//
// 帧形态不认识、长度/CRC 不合法时返回 nil 而不是回异常帧：连事务号或
// 单元号都没解出来的报文，回包只会被正确的主站当成垃圾丢弃，反而给
// 「乱回包」的现场留下误导。
//
// beforeReply 是**一次性**测试钩子：取走即清空，且取用时持 s.mu，这样
// -race 下与赋值方没有读写竞争，钩子也正好只在第一条请求上生效。
func (s *UDPServer) reply(req []byte) [][]byte {
	s.mu.Lock()
	hook := s.beforeReply
	s.beforeReply = nil
	s.mu.Unlock()
	if hook != nil {
		if out := hook(req); out != nil {
			return out
		}
	}
	switch s.framing {
	case "rtu":
		unit, pdu, err := mbcodec.ParseRTU(req)
		if err != nil {
			return nil
		}
		return [][]byte{mbcodec.BuildRTU(unit, s.mem.handle(pdu))}
	case "ascii":
		unit, pdu, err := mbcodec.ParseASCII(req)
		if err != nil {
			return nil
		}
		return [][]byte{mbcodec.BuildASCII(unit, s.mem.handle(pdu))}
	default:
		// MBAP 直接复用 codec 的帧层：长度字段、协议号与回显的事务号/
		// 单元号都由它保证，与 TCP 前端的编码路径是同一条代码。
		f, err := mbcodec.ParseTCP(req)
		if err != nil {
			return nil
		}
		return [][]byte{mbcodec.BuildTCP(mbcodec.Frame{
			Transaction: f.Transaction,
			Unit:        f.Unit,
			PDU:         s.mem.handle(f.PDU),
		})}
	}
}
