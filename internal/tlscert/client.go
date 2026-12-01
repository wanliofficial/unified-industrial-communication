package tlscert

// 本文件提供**出站链路**（客户端）的 TLS 配置构造，与 tlscert.go 的服务端
// 自签证书生成互补。存在的理由：MQTT 等出站协议此前只支持明文 TCP，配置里
// 的 `transport.tls` 字段被静默忽略——这是比「不支持」更危险的形态，用户以为
// 配了加密，实际流量仍是明文。这里把「怎么信任对端」收敛成一个显式入口：
// 调用方要么给 CA，要么用系统根，绝不允许跳过校验。

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
)

// ClientOptions 描述出站链路如何验证服务端。
//
// 零值不是「不安全」而是「用系统根 + 必做主机名校验」：CAFile 为空时
// RootCAs 留 nil，crypto/tls 会使用操作系统根证书；ServerName 为空时由
// 调用方（MQTT 客户端）按实际连接地址补齐。两者都不会关闭校验。
//
// 刻意不提供 InsecureSkipVerify 开关：现场自签证书应当通过 CAFile 指向
// 该证书（或签发它的 CA）来信任，而不是一刀切跳过校验。跳过校验的配置
// 在合规审计里无法解释，也把「中间人」变成默认可达。
type ClientOptions struct {
	// CAFile 是追加信任的 PEM 文件路径，可含多张证书。空表示仅用系统根。
	// 文件不存在/为空/不含合法 PEM 证书一律报错（fail-closed）。
	CAFile string
	// CertFile/KeyFile 是双向 TLS 的客户端证书与私钥。两者必须同时配置；
	// 只配一个视为配置错误，而不是「悄悄退回单向 TLS」。
	CertFile string
	KeyFile  string
	// ServerName 是证书校验使用的主机名。空表示由调用方按连接地址补齐。
	// 连接地址是 IP、但证书只签了 DNS 名时必须显式填写。
	ServerName string
}

// ClientConfig 构造出站 TLS 配置。任何一项配置错误都在构造期返回错误，
// 而不是等到第一次握手失败——「配置期失败」比「运行期某次重连失败」更早、
// 更可定位。
//
// MinVersion 显式钉到 TLS 1.2：与服务端同理，Go 的客户端默认下限可被
// GODEBUG=tls10client=1 改回 TLS 1.0，显式字段优先于该环境变量。
func ClientConfig(o ClientOptions) (*tls.Config, error) {
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: o.ServerName,
	}

	if o.CAFile != "" {
		caPEM, err := os.ReadFile(o.CAFile)
		if err != nil {
			return nil, fmt.Errorf("tlscert: read CA %q: %w", o.CAFile, err)
		}
		pool := x509.NewCertPool()
		// AppendCertsFromPEM 会把证书解析进 pool，之后这份缓冲不再被需要。
		// 它只是公开的信任锚（不是私钥），但仍按「用后清零」的同一姿势处理：
		// CA 文件路径由运维任意配置，指向什么内容本包无从预判。
		ok := pool.AppendCertsFromPEM(caPEM)
		wipe(caPEM)
		if !ok {
			return nil, fmt.Errorf("tlscert: CA file %q contains no valid PEM certificate", o.CAFile)
		}
		cfg.RootCAs = pool
	}

	if (o.CertFile == "") != (o.KeyFile == "") {
		return nil, errors.New("tlscert: client cert and key must be configured together")
	}
	if o.CertFile != "" {
		// 不用 tls.LoadX509KeyPair：它在库内部把私钥读进缓冲、解析完就交给 GC，
		// 调用方没有任何句柄可以清零——那正是「剩余信息保护」要收的口子。
		// 这里显式读取两份文件、填进 tls.Certificate、再清零私钥 PEM。
		certPEM, err := os.ReadFile(o.CertFile)
		if err != nil {
			return nil, fmt.Errorf("tlscert: load client certificate: read %q: %w", o.CertFile, err)
		}
		keyPEM, err := os.ReadFile(o.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("tlscert: load client certificate: read key %q: %w", o.KeyFile, err)
		}
		pair, err := tls.X509KeyPair(certPEM, keyPEM)
		// 失败路径同样清零：错误分支不会更安全。
		wipe(keyPEM)
		if err != nil {
			return nil, fmt.Errorf("tlscert: load client certificate: %w", err)
		}
		cfg.Certificates = []tls.Certificate{pair}
	}

	return cfg, nil
}
