package driverproc

// transport.go 是进程外驱动 host↔guest 的「传输选择」与「本地鉴权」层。
//
// 为什么需要它：Unix 域套接字（UDS）在 Unix 上提供「文件系统权限 + 对端身份」层面的
// 信任——只有能访问 socket 文件路径的进程才能连上。但 Windows 没有 UDS，进程外驱动
// 在 Windows 上根本起不来，这与 G8「单二进制 / 三平台交叉编译」的承诺相冲突。
//
// 解决：在 UDS 不可用的平台上回退到 **仅监听 127.0.0.1 的 TCP**。回环 TCP 没有 UDS
// 的文件系统访问控制——同机任意进程都能连上——因此必须补一层显式鉴权，否则本地
// 攻击者可以连上端口冒充驱动、或劫持连接。这里用「连接级共享令牌」：host 每次拉起
// 子进程生成 32 字节随机令牌，经环境变量注入；每条 RPC 连接建立后，客户端先发送令牌
// 原始字节，服务端用常量时间比对，不符即断开。令牌只在两条进程间经环境传递、不落盘、
// 不进配置。
//
// UDS 路径**完全不变**（不引入令牌前置帧），保持既有行为与零迁移风险；令牌鉴权只在
// TCP 回退路径启用。

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"runtime"
	"time"
)

// 传输网络。"" 表示「按平台自动选择」。
const (
	// NetworkUnix 是 Unix 域套接字（Unix 平台默认）。
	NetworkUnix = "unix"
	// NetworkTCP 是仅回环 TCP（Windows 默认；其余平台可用于测试/特殊部署）。
	NetworkTCP = "tcp"
)

// 传给子进程的环境变量名（与 cmd/uic/driverproc.go 的读取保持一致）。
const (
	EnvNet      = "UIC_DRIVERPROC_NET"       // 传输网络：unix | tcp
	EnvSock     = "UIC_DRIVERPROC_SOCK"      // UDS 路径（network=unix）
	EnvAddrFile = "UIC_DRIVERPROC_ADDR_FILE" // TCP 端点会合文件路径（network=tcp）
	EnvToken    = "UIC_DRIVERPROC_TOKEN"     // 连接级共享令牌 hex（network=tcp）
)

// tokenSize 是共享令牌的字节长度。
const tokenSize = 32

// resolveNetwork 把「显式指定 / 空」解析成实际使用的网络。空时按平台默认：
// Windows 没有 UDS → tcp；其余 → unix。
func resolveNetwork(network string) string {
	switch network {
	case NetworkUnix, NetworkTCP:
		return network
	}
	if runtime.GOOS == "windows" {
		return NetworkTCP
	}
	return NetworkUnix
}

// newToken 生成 32 字节随机令牌，返回十六进制串（经环境变量注入子进程）。
func newToken() (string, error) {
	buf := make([]byte, tokenSize)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("driverproc: generate transport token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// decodeToken 把十六进制令牌还原成定长字节，长度不符即拒绝。
func decodeToken(hexStr string) ([]byte, error) {
	b, err := hex.DecodeString(hexStr)
	if err != nil {
		return nil, fmt.Errorf("driverproc: transport token is not valid hex: %w", err)
	}
	if len(b) != tokenSize {
		return nil, fmt.Errorf("driverproc: transport token must be %d bytes, got %d", tokenSize, len(b))
	}
	return b, nil
}

// writeToken 客户端侧：把令牌原始字节写到连接开头（TCP 回退路径）。
func writeToken(conn net.Conn, tokenHex string) error {
	tok, err := decodeToken(tokenHex)
	if err != nil {
		return err
	}
	if _, err := conn.Write(tok); err != nil {
		return fmt.Errorf("driverproc: send transport token: %w", err)
	}
	return nil
}

// authConn 服务端侧：读连接开头的令牌并常量时间比对，不符即拒绝（TCP 回退路径）。
//
// 设读超时防止「连上但不发令牌」的悬挂连接长期占用 goroutine。
func authConn(conn net.Conn, tokenHex string, timeout time.Duration) error {
	want, err := decodeToken(tokenHex)
	if err != nil {
		return err
	}
	if timeout <= 0 {
		timeout = DefaultHandshakeTimeout
	}
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	defer conn.SetReadDeadline(time.Time{})
	got := make([]byte, tokenSize)
	if _, err := io.ReadFull(conn, got); err != nil {
		return fmt.Errorf("driverproc: read transport token: %w", err)
	}
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return fmt.Errorf("driverproc: transport token mismatch (refusing connection)")
	}
	return nil
}
