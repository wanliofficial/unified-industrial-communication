package runtime

// MQTT 北向的 TLS 装配。南向驱动自己从 channel 构造（见 driver/mqtt），
// 这里只服务 northbound.mqtt 配置。抽成一处，避免 json sink 与 Sparkplug
// sink 对同一组字段做出两份不同的解释。

import (
	"crypto/tls"

	"uic/internal/config"
	"uic/internal/tlscert"
)

// mqttTLSConfig 按 northbound.mqtt 的 TLS 字段构造客户端配置。
// config.Validate 已在配置期校验过同样一组字段，这里再构造一次是运行期
// 的最后一道闸：配置可以绕过 API 直接改文件，不能让「校验过」成为假设。
func mqttTLSConfig(cfg config.MQTT) (*tls.Config, error) {
	if !cfg.TLS {
		return nil, nil
	}
	return tlscert.ClientConfig(tlscert.ClientOptions{
		CAFile:     cfg.TLSCA,
		CertFile:   cfg.TLSCert,
		KeyFile:    cfg.TLSKey,
		ServerName: cfg.TLSServerName,
	})
}
