package consensus

// handshake_timeout_test.go 守护入站 TLS 连接的「握手截止时间」：raft 的 inbound
// handleConn 全程不设截止，而 tls.Listener 惰性返回连接（握手推迟到首次 I/O）。
// 对端 TCP 连上却不发（或发不全）ClientHello 时，handleConn 的首读会永久阻塞，
// 白占一个处理协程 + 256KB 读缓冲；maxConn 条半开连接即可把节点间传输拖成内存
// 耗尽。Accept 返回的 handshakeDeadlineConn 给首次 I/O 设一个握手截止，让这类
// 「只连不握手」的连接被及时回收。Dial 侧的握手截止早已具备，这里补的是入站侧。

import (
	"crypto/tls"
	"io"
	"net"
	"testing"
	"time"
)

// TestHandshakeDeadlineConnClearsAfterFirstRead：包装层必须在首次读后清掉截止，
// 否则「握手窗口」之后的所有读都会立刻超时（截止时间已过），把正常长连接读死。
// 用记录截止时间的假 conn 断言：首读前设了未来截止、首读后清成零值。
func TestHandshakeDeadlineConnClearsAfterFirstRead(t *testing.T) {
	fc := &recordingConn{readData: []byte("hi")}
	h := &handshakeDeadlineConn{Conn: fc}

	buf := make([]byte, 2)
	if _, err := h.Read(buf); err != nil && err != io.EOF {
		t.Fatalf("first read: %v", err)
	}
	if string(buf) != "hi" {
		t.Fatalf("read got %q, want hi", buf)
	}
	if !fc.readDeadlineSet || !fc.readDeadline.IsZero() {
		t.Fatalf("read deadline not cleared after first read (set=%v dl=%v)", fc.readDeadlineSet, fc.readDeadline)
	}
	if fc.writeDeadlineSet && !fc.writeDeadline.IsZero() {
		t.Fatalf("write deadline not cleared after first read (dl=%v)", fc.writeDeadline)
	}
}

// TestHandshakeDeadlineConnTimesOutSilentPeer：对端连上后一个字节不发，首次读必须
// 在握手截止后被唤醒（返回超时错误），而不是无限阻塞。用 net.Pipe 提供真实阻塞
// 读语义，注入一个极短的握手截止。
func TestHandshakeDeadlineConnTimesOutSilentPeer(t *testing.T) {
	old := serverHandshakeTimeout
	serverHandshakeTimeout = 120 * time.Millisecond
	defer func() { serverHandshakeTimeout = old }()

	server, client := net.Pipe()
	t.Cleanup(func() { _ = server.Close(); _ = client.Close() })
	h := &handshakeDeadlineConn{Conn: server}

	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 8)
		_, err := h.Read(buf) // 对端不发数据，本读应被握手截止唤醒
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("read from silent peer returned nil error; want timeout")
		}
		ne, ok := err.(net.Error)
		if !ok || !ne.Timeout() {
			t.Fatalf("read error = %v, want a net.Error timeout", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("read from silent peer blocked past handshake deadline; conn would leak")
	}
}

// TestAcceptReapsSilentPeer：端到端——经 tlsStreamLayer.Accept 拿到连接，对端只
// TCP 连上、不发 TLS 握手，服务端的首次读必须被握手截止及时唤醒并结束，而不是
// 永久阻塞。对照：若 Accept 退回裸 tls.Listener 惰性连接、无包装，这条首读会
// 无限挂起（测试会因 3s 超时而失败）。
func TestAcceptReapsSilentPeer(t *testing.T) {
	const host = "127.0.0.1"
	old := serverHandshakeTimeout
	serverHandshakeTimeout = 150 * time.Millisecond
	defer func() { serverHandshakeTimeout = old }()

	ca := newTestCA(t)
	caPool := ca.pool
	srvCfg := &tls.Config{
		Certificates: []tls.Certificate{ca.issueLeaf(t, host, 1)},
		RootCAs:      caPool,
		ClientCAs:    caPool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		MinVersion:   tls.VersionTLS12,
	}
	stream, err := newTLSStreamLayer("127.0.0.1:0", srvCfg)
	if err != nil {
		t.Fatalf("newTLSStreamLayer: %v", err)
	}
	defer stream.Close()

	// 对端只建立 TCP 连接、不发 ClientHello（模拟「只连不握手」的半开连接）。
	raw, err := net.Dial("tcp", stream.Addr().String())
	if err != nil {
		t.Fatalf("raw dial: %v", err)
	}
	defer raw.Close()

	accepted := make(chan error, 1)
	go func() {
		conn, err := stream.Accept()
		if err != nil {
			accepted <- err
			return
		}
		defer conn.Close()
		// 触发服务端握手的首读：应在握手截止后被唤醒。
		buf := make([]byte, 8)
		_, err = io.ReadFull(conn, buf)
		accepted <- err
	}()

	select {
	case err := <-accepted:
		if err == nil {
			t.Fatal("handshake against silent peer unexpectedly succeeded")
		}
		if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
			t.Fatalf("accept-side read error = %v, want timeout", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("Accept-side read blocked past handshake deadline; half-open conn would leak")
	}
}

// recordingConn 记录被设置的读/写截止时间，并在 Read 时返回预设数据。用来精确
// 断言包装层的「首读前设截止、首读后清截止」时序，不依赖真实网络。
type recordingConn struct {
	readData         []byte
	readDeadline     time.Time
	readDeadlineSet  bool
	writeDeadline    time.Time
	writeDeadlineSet bool
}

func (c *recordingConn) Read(p []byte) (int, error) {
	n := copy(p, c.readData)
	return n, io.EOF
}
func (c *recordingConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *recordingConn) Close() error                { return nil }
func (c *recordingConn) LocalAddr() net.Addr         { return nil }
func (c *recordingConn) RemoteAddr() net.Addr        { return nil }
func (c *recordingConn) SetDeadline(time.Time) error { return nil }
func (c *recordingConn) SetReadDeadline(t time.Time) error {
	c.readDeadline, c.readDeadlineSet = t, true
	return nil
}
func (c *recordingConn) SetWriteDeadline(t time.Time) error {
	c.writeDeadline, c.writeDeadlineSet = t, true
	return nil
}
