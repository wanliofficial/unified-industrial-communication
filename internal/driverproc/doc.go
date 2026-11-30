// Package driverproc 实现「进程外驱动」的承载层：主进程把第三方/不可信协议驱动
// 跑在独立子进程里，经 Unix 域套接字上的标准库 net/rpc（gob 编码）调用，
// 而不是 `plugin`（ADR-0001 §5.2：plugin 要求宿主与插件同 Go 版本且仅 Linux/
// macOS）。子进程崩溃只影响该驱动，不拖垮主采集循环——对应验收标准
// 「进程外驱动故障不影响主进程」（07-roadmap Wave 3）。
//
// 为什么用 net/rpc 而不是真正的 gRPC：ADR-0001 的 C7 钉死「无 CGO + 单二进制可
// 交叉编译」，google.golang.org/grpc + protobuf 会引入重量级依赖、protobuf 代码生成
// 工具链，破坏这三条。net/rpc 是标准库、gob 编码、同样满足 G7「契约可版本化 + 可
// 隔离 + 异构语言支持」的语义目标（传输层不同，语义等价）。这层边界在 ADR-0006 如实
// 登记：ADR-0001 字面写的「gRPC」是传输意图，落地为「进程外 RPC」，未偏离隔离与
// 版本化的实质。
//
// 包结构：
//   - wire.go：RPC 报文类型 + 错误分类编解码（唯一被两侧共享的契约）。
//   - host.go：主进程侧——拉起子进程、握手、supervise 重启、把子进程包装成
//     driver.Driver / driver.Conn（runtime 采集层零改动）。
//   - guest.go：子进程侧——读取 OpenConfig、跑真正的 driver.Conn、把结果经 net/rpc
//     回传。由 cmd/uic 的 -driverproc 模式调用。
package driverproc
