package mqtt

// mqtt_wipe_test.go 覆盖等保 2.1.6 c)「剩余信息保护」在 MQTT 连接建立路径上的
// 落地：CONNECT 报文里带 Password 明文（MQTT 3.1.1 的 Password 就是明文字段），
// 报文正文与最终字节缓冲在写出去之后必须清零。
//
// 两处泄漏面：
//   - ConnectPacket 内部先按字段拼出一个 body，再把 body 追加进 out；
//     body 是独立副本，函数返回后没人再读它。
//   - Client.connect 把 out 写进 socket 后，这份缓冲会随连接的整个生命周期
//     留在堆上（连接可能持续数小时）。
//
// 清零本身不可观察，用包内 wipe 接缝做白盒断言。

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"uic/internal/secret"
)

// wipeCall 是一次 wipe 调用的观察记录。
type wipeCall struct {
	buf    []byte
	before []byte
}

func spyWipe(t *testing.T) *[]wipeCall {
	t.Helper()
	var calls []wipeCall
	orig := wipe
	wipe = func(b []byte) {
		calls = append(calls, wipeCall{buf: b, before: append([]byte(nil), b...)})
		secret.Wipe(b)
	}
	t.Cleanup(func() { wipe = orig })
	return &calls
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// TestConnectPacketWipesBody 断言 ConnectPacket 清零了内部报文正文（含口令），
// 且返回的报文仍然完整（口令真的在里面，能正常解析回来）。
func TestConnectPacketWipesBody(t *testing.T) {
	const password = "mqtt-secret-pw"
	calls := spyWipe(t)
	pkt, err := ConnectPacket(ConnectOptions{
		ClientID:  "gw-01",
		Username:  "edge",
		Password:  password,
		KeepAlive: 30,
	})
	if err != nil {
		t.Fatalf("ConnectPacket: %v", err)
	}

	sawBody := false
	for _, c := range *calls {
		if !allZero(c.buf) {
			t.Fatalf("被清的缓冲清后仍非零: %q", c.buf)
		}
		if bytes.Contains(c.before, []byte(password)) {
			sawBody = true
		}
	}
	if !sawBody {
		t.Fatalf("CONNECT 报文正文（含口令）没有被清零: %v", *calls)
	}

	// 返回值必须完好：口令与用户名都还在报文里（否则「清零」把报文也弄坏了）。
	p, err := ReadPacket(bytes.NewReader(pkt), 1<<20)
	if err != nil {
		t.Fatalf("read packet: %v", err)
	}
	info, err := ParseConnect(p.Body)
	if err != nil {
		t.Fatalf("ParseConnect: %v", err)
	}
	if info.Username != "edge" || !info.HasPassword {
		t.Fatalf("报文被清零误伤: user=%q hasPassword=%v", info.Username, info.HasPassword)
	}
	if !bytes.Contains(pkt, []byte(password)) {
		t.Fatal("报文里应当含口令明文（MQTT 3.1.1），否则这条用例没有覆盖到敏感字段")
	}
}

// TestConnectPacketWithoutPasswordDoesNotBreak 钉住「无口令时也照常工作」：
// 清零不应依赖口令存在与否（空 body 上调用 wipe 必须安全）。
func TestConnectPacketWithoutPasswordDoesNotBreak(t *testing.T) {
	pkt, err := ConnectPacket(ConnectOptions{ClientID: "gw-01"})
	if err != nil {
		t.Fatalf("ConnectPacket: %v", err)
	}
	p, err := ReadPacket(bytes.NewReader(pkt), 1<<20)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	info, err := ParseConnect(p.Body)
	if err != nil {
		t.Fatalf("ParseConnect: %v", err)
	}
	if info.HasPassword {
		t.Fatal("未配口令却报告 HasPassword")
	}
}

// TestConnectWipesPacket 断言 Client.Connect 在把 CONNECT 报文写进 socket 之后
// 清零了那份字节缓冲。报文里带 Password 明文，而连接可能持续数小时——不清零
// 等于让口令在整个连接生命周期里留在堆上。
//
// 这里用包内 fake broker 而不是 mqtttest：mqtttest 反向依赖本包，内部测试
// 包引用它会形成 import cycle。
func TestConnectWipesPacket(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan []byte, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		pkt, err := ReadPacket(conn, 1<<20)
		if err != nil {
			return
		}
		got <- pkt.Body
		// CONNACK：会话已存在 = 0，返回码 0 = 接受。
		_, _ = conn.Write([]byte{TypeConnack << 4, 2, 0, ConnAccepted})
		// 保持连接直到客户端关闭，模拟真实 broker。
		buf := make([]byte, 64)
		for {
			if _, err := conn.Read(buf); err != nil {
				return
			}
		}
	}()

	c := New(Options{
		Addr: ln.Addr().String(), ClientID: "gw-wipe",
		Username: "edge", Password: "mqtt-secret-pw",
		KeepAlive: 30 * time.Second, ConnectTimeout: 2 * time.Second,
		AckTimeout: 2 * time.Second,
	})
	calls := spyWipe(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Connect(ctx); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer c.Close()

	// broker 侧必须真的收到了带口令的 CONNECT（否则「清零」这件事没有意义）。
	select {
	case body := <-got:
		if !bytes.Contains(body, []byte("mqtt-secret-pw")) {
			t.Fatal("broker 收到的 CONNECT 里没有口令，测试前提不成立")
		}
	case <-ctx.Done():
		t.Fatal("broker 未收到 CONNECT")
	}

	// 两处都该被清：ConnectPacket 内部的报文正文，以及 Connect 写完后那条
	// 完整报文（首字节是 CONNECT 的报文类型）。
	sawHeader, sawBody := false, false
	for _, c := range *calls {
		if !allZero(c.buf) {
			t.Fatalf("被清的缓冲清后仍非零: %q", c.buf)
		}
		if !bytes.Contains(c.before, []byte("mqtt-secret-pw")) {
			continue
		}
		if len(c.before) > 0 && c.before[0] == TypeConnect<<4 {
			sawHeader = true
		} else {
			sawBody = true
		}
	}
	if !sawHeader {
		t.Fatalf("CONNECT 报文缓冲没有被清零: %v", *calls)
	}
	if !sawBody {
		t.Fatalf("CONNECT 报文正文没有被清零: %v", *calls)
	}
}

// 编译期确认 Options 里确实有凭据字段（防止将来重命名后这条用例静默失效）。
var _ = Options{Username: "", Password: ""}
