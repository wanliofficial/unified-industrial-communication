// FINS/UDP 从站。
//
// 与 TCP 从站共用同一份内存表（sim/finsmem），因此「换信封行为不变」这条
// 自检性质在 UDP 上同样成立：同一请求在 TCP 与 UDP 下的应答逐字节相同
// （差别只有外面那层 16 字节 TCP 封套）。
//
// 三个与 TCP 从站不同的地方：
//  1. 没有握手：第一条报文就是业务帧；
//  2. 一条报文就是一帧，不需要按长度字段拼；
//  3. 应答必须发回**源地址**（ReadFromUDP 得到的那个），不能发给监听地址。
package fins

import (
	"log/slog"
	"net"

	finscodec "uic/internal/codec/fins"
	"uic/internal/sim/finsmem"
)

// UDPServer 是 FINS/UDP 从站。
type UDPServer struct {
	conn *net.UDPConn
	mem  *finsmem.Mem
}

// NewUDPServer 在 addr 上监听 UDP。addr 为 "127.0.0.1:0" 时由系统分配端口。
func NewUDPServer(addr string) (*UDPServer, error) {
	uaddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp", uaddr)
	if err != nil {
		return nil, err
	}
	s := &UDPServer{conn: conn, mem: finsmem.New()}
	go s.serve()
	return s, nil
}

// Addr 返回实际监听地址。
func (s *UDPServer) Addr() string { return s.conn.LocalAddr().String() }

// Close 关闭监听。
func (s *UDPServer) Close() error { return s.conn.Close() }

// Mem 暴露内存表，便于预置初值与断言。
func (s *UDPServer) Mem() *finsmem.Mem { return s.mem }

// SetWord 预置一个字的初值。
func (s *UDPServer) SetWord(area string, index int, v uint16) { s.mem.SetWord(area, index, v) }

// GetWord 读取一个字（测试/演示用）。
func (s *UDPServer) GetWord(area string, index int) uint16 { return s.mem.GetWord(area, index) }

// SetBit 预置一个位的初值。
func (s *UDPServer) SetBit(area string, word, bit int, v bool) { s.mem.SetBit(area, word, bit, v) }

func (s *UDPServer) serve() {
	buf := make([]byte, 2048)
	for {
		n, raddr, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		req, err := finscodec.Parse(buf[:n])
		if err != nil {
			// 单条畸形报文不该让从站退出：UDP 端口上什么都可能进来。
			slog.Default().Debug("fins udp sim parse", "err", err, "from", raddr.String())
			continue
		}
		if req.IsResponse() {
			continue
		}
		if _, err := s.conn.WriteToUDP(s.mem.Respond(req), raddr); err != nil {
			return
		}
	}
}
