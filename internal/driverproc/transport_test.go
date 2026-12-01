package driverproc

// transport_test.go 覆盖 TCP 回退路径的传输原语：网络解析、令牌生成/解码、连接级
// 令牌鉴权（net.Pipe 模拟两端）、会合文件原子写。这些是「回环 TCP 无 UDS 访问控制」
// 时唯一的安全屏障，必须逐项钉住。

import (
	"context"
	"errors"
	"net"
	"net/rpc"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"uic/internal/driver"
)

func TestResolveNetwork(t *testing.T) {
	// 显式值原样返回。
	if got := resolveNetwork(NetworkUnix); got != NetworkUnix {
		t.Fatalf("explicit unix = %q", got)
	}
	if got := resolveNetwork(NetworkTCP); got != NetworkTCP {
		t.Fatalf("explicit tcp = %q", got)
	}
	// 空按平台默认。
	want := NetworkUnix
	if runtime.GOOS == "windows" {
		want = NetworkTCP
	}
	if got := resolveNetwork(""); got != want {
		t.Fatalf("auto = %q, want %q", got, want)
	}
}

func TestTokenRoundTrip(t *testing.T) {
	tok, err := newToken()
	if err != nil {
		t.Fatal(err)
	}
	b, err := decodeToken(tok)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(b) != tokenSize {
		t.Fatalf("token len = %d, want %d", len(b), tokenSize)
	}
	// 不同令牌必须不同（随机性冒烟）。
	tok2, _ := newToken()
	if tok == tok2 {
		t.Fatal("two tokens must differ")
	}
}

func TestDecodeTokenRejectsBad(t *testing.T) {
	if _, err := decodeToken("zz"); err == nil {
		t.Fatal("non-hex token must error")
	}
	if _, err := decodeToken("00"); err == nil {
		t.Fatal("short token must error")
	}
}

// TestAuthConnAccept 验证正确令牌使连接通过鉴权。
func TestAuthConnAccept(t *testing.T) {
	tok, _ := newToken()
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	done := make(chan error, 1)
	go func() { done <- authConn(c1, tok, time.Second) }()

	if err := writeToken(c2, tok); err != nil {
		t.Fatalf("write token: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("correct token rejected: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("authConn hung")
	}
}

// TestAuthConnReject 验证错误令牌被拒绝——这是回环 TCP 上防本地冒充的关键断言。
func TestAuthConnReject(t *testing.T) {
	good, _ := newToken()
	bad, _ := newToken()
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	done := make(chan error, 1)
	go func() { done <- authConn(c1, good, time.Second) }()

	// 客户端发一个「合法但不同」的令牌：必须被拒。
	if err := writeToken(c2, bad); err != nil {
		t.Fatalf("write token: %v", err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("wrong token must be rejected")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("authConn hung")
	}
}

// TestAuthConnRejectShortRead 验证只发半截令牌（或干脆不发）会被判失败。
func TestAuthConnRejectShortRead(t *testing.T) {
	good, _ := newToken()
	c1, c2 := net.Pipe()
	defer c1.Close()

	done := make(chan error, 1)
	go func() { done <- authConn(c1, good, 200*time.Millisecond) }()

	// 只发 3 字节就关连接。
	_, _ = c2.Write([]byte{1, 2, 3})
	_ = c2.Close()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("short token read must fail auth")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("authConn hung")
	}
}

// TestServeTCPAuthGate 验证 Serve 在 TCP 模式下**真的**把令牌鉴权接进了 accept 循环：
// 无令牌/错令牌连接不能进入 RPC，正确令牌才能。这条保证「删掉 Serve 里的 authConn
// 调用」这类回归会被抓住（单测 authConn 本身抓不到「根本没接进 Serve」）。
func TestServeTCPAuthGate(t *testing.T) {
	svc := NewService(nil, nil)
	if err := svc.SetMeta(driver.Meta{ID: "virtual", SDKVersion: driver.SDKVersion}); err != nil {
		t.Fatal(err)
	}
	tok, _ := newToken()
	ep := filepath.Join(t.TempDir(), "ep.addr")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = svc.Serve(ctx, NetworkTCP, ep, tok) }()

	addr := waitEndpoint(t, ep)

	// 1) 错令牌：连接后 RPC 必须失败（未鉴权不进 ServeConn）。
	bad, _ := newToken()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	_ = writeToken(c, bad)
	badClient := rpc.NewClient(c)
	var res MetaResult
	if err := badClient.Call("Service.Meta", MetaArgs{}, &res); err == nil {
		badClient.Close()
		t.Fatal("wrong token must not reach RPC service")
	}
	badClient.Close()

	// 2) 正确令牌：Meta 应成功。
	c2, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial2: %v", err)
	}
	if err := writeToken(c2, tok); err != nil {
		t.Fatalf("write token: %v", err)
	}
	goodClient := rpc.NewClient(c2)
	defer goodClient.Close()
	if err := goodClient.Call("Service.Meta", MetaArgs{}, &res); err != nil {
		t.Fatalf("correct token should reach RPC: %v", err)
	}
}

// waitEndpoint 轮询会合文件直到子进程写出地址（带超时）。
func waitEndpoint(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return string(b)
		}
		if time.Now().After(deadline) {
			t.Fatal("endpoint file not written in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestWriteEndpointFile 验证会合文件原子写并能被读回。
func TestWriteEndpointFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ep.addr")
	if err := writeEndpointFile(path, "127.0.0.1:12345"); err != nil {
		t.Fatalf("write endpoint: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read endpoint: %v", err)
	}
	if string(b) != "127.0.0.1:12345" {
		t.Fatalf("endpoint = %q", b)
	}
	// 不应残留临时文件。
	if _, err := os.Stat(path + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temp file should be renamed away, stat err = %v", err)
	}
}
