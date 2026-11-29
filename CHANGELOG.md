# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/zh-CN/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/lang/zh-CN/).

## [Unreleased]

### Added
- MQTT 现场集成验证（opt-in，CI 默认跳过）：新增 `internal/mqtt/live_rabbitmq_test.go` 与
  `internal/runtime/mqtt_sink_live_test.go`，用真 internal/mqtt 客户端连真 MQTT broker
  验证协议语义——裸客户端 CONNECT/SUBSCRIBE/QoS1 PUBACK/retained 补发；生产代码
  mqtt_sink 的 deliver/$state retained/$death will 全链路对真 broker 成立。
  `UIC_LIVE_MQTT=1` 门控，文件内不含任何真实 host / 账号 / 密码。
- 敏感密钥用后清零：新增 `internal/secret` 包，`Wipe([]byte)` 提供尽力清零原语
  （写零 + 逃逸到全局的 blackhole 抵抗死存储消除，`//go:noinline`）；接进配置信封
  KEK 与 release 签名私钥两处真实密钥材料。

### Changed
- MQTT 南北向 TLS 显式开启：`transport.tls` / `northbound.mqtt.tls` 字段不再被静默
  忽略；协议下限钉死 TLS 1.2，握手失败不回退明文，配置期拒绝孤儿证书字段与未声明
  TLS 能力的驱动配 `tls=true`。

### Fixed
- 窗口引用纳入计算点环检测，拒绝纯窗口 / 混合依赖环。
- 重启段边界取真实 min/max，修复非单调段查询漏样本。
- CoAP Observe 对 CON 通知逐条回 ACK（RFC 7641 §4.5）。
- TLS fail-closed：`enabled` 却无证书且无 `auto` 时配置期拒绝，不再静默降级明文；
  同时实现 `server.tls.auto` 自签证书，免证书分发即可拿到传输加密。

### Security
- 配置链路凭据信封加密（AES-256-GCM），消除落盘明文（R-2）。
- 登录失败锁定 + 全局熔断 + 会话闲置超时 + 可信代理白名单（R-3）。
- Token 到期强制更换（tokenIssuedAt + tokenMaxAge）（R-4）。
- AST 测试守护工具链 advisory 不可达前提，收口依赖面零 goroutine 缺口（R-5）。
- 发布通道清单 ed25519 签名 / 逐产物 sha256+大小双重校验，默认拒绝未签名清单（R-6）。

## [0.1.0] - 2026-11-24

### Added
- 30+ 协议驱动（Modbus / S7 / OPC UA / MQTT / IEC 60870-5-104 / IEC 101 /
  DNP3 / BACnet-IP / BACnet MS/TP / KNX / IEC 61850 / EtherNet-IP / FINS /
  Host Link / M-Bus / DLMS / SL 651 / MTConnect / CoAP / DLT645 / CJ/T 188 /
  ADS / SECS / Toledo / SNMP / MC / Mewtocol / virtual / computed）
- 安全基线：RBAC（三角色 viewer/operator/admin）、审计哈希链、TLS 1.2 下限钉死、
  API 安全响应头、Token 最小复杂度。
- 边缘自治：Outbox 断网补发、配置版本快照 / 一键回滚、看门狗进程保护、
  心跳文件 stale 降级。
- 跨平台构建：linux/amd64 · linux/arm64 · windows/amd64 三平台二进制，
  Makefile 统一入口 `make build/vet/fmt/test/race/check/release`。
- 发布通道：SBOM（CycloneDX）内嵌 + ed25519 清单签名 / 验签 + 离线升级包
  （gzip+tar，校验分层，原子安装）。
- 数据契约双版本：schemaVersion / contractVersion，v2 双发过渡不重启采集。
- 时钟监测：单调钟跳变检测，health / 指标 / 日志三维度输出。
- 驱动能力声明机读事实源：`spec52_test.go` 对 17 驱动 × 7 能力维度逐行断言。
