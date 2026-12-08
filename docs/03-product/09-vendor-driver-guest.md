# 合作方 vendor 驱动 guest 撰写指南（FOCAS / Euromap 等闭源 SDK 协议）

> **版本**：1.0 ｜ **状态**：接入面已就绪，vendor codec 由合作方实现
> **上游**：ADR-0006（进程外驱动 RPC）、ADR-0014（R5 扩范围：FOCAS/Euromap 经进程外 SDK）、`04-driver-sdk-spec.md`
> **代码对应**：`internal/driverproc`（RPC 契约 / 宿主 / 适配器）、`internal/model` 的 `Channel.Ext`、`internal/pointtable` 的 `focas`/`euromap` 策略

---

## 1. 「支持 FOCAS/Euromap」到底是什么

FOCAS 是 FANUC 的 **Windows-only DLL（`Fwlib32.dll`）**，Euromap 63 是**文件交换接口**（无官方 DTD/样本可内置）。它们都**不能**在「零 CGO / 单二进制 / 无厂商授权」的本仓库进程内实现。

因此本项目的定义是：**经 ADR-0006 的进程外驱动（`ext` 通道 + net/rpc over UDS/TCP）由合作方在 guest 进程里实现 vendor codec**。本仓库负责：

- `ext` 配置面与装配（拉起 / 握手 / 监督 / 重启 / 签名校验）；
- 点表策略（`focas`/`euromap` 的地址不推导宽度、不强迫 length）；
- 本指南与参考 guest（`testdata/vendorguest`，模板）。

**合作方负责**：把 FOCAS DLL 封装 / Euromap 文件处理器做成一个**实现本 RPC 契约的可执行文件**，在持有厂商授权的那一侧运行。

---

## 2. 配置形态（主进程侧，无需改本仓库代码）

```json
{
  "channels": [
    {
      "id": "ch-focas",
      "protocol": "focas",
      "transport": { "kind": "tcp", "address": "192.168.0.10:8193" },
      "ext": {
        "command": ["C:/vendor/focas-guest.exe", "-driverproc"],
        "sha256": "<合作方 guest 可执行文件的 sha256 hex>"
      },
      "timeout": "3s"
    }
  ]
}
```

- `protocol` 是 guest 实现的驱动 ID；主进程注册表里**不必**存在同 ID 的驱动（`ext` 优先）。
- `ext.command` 可指向**任意**实现本契约的进程，不限于 `uic` 自身。
- `ext.sha256` 锁定 guest 版本哈希；或用 `ext.pubkey`+`ext.sigfile` 做 ed25519 验签（二选一）。未配置时放行但打 `driverproc_binary_unverified` 告警。
- **推荐第三方交付用驱动包清单**（ADR-0015）：`ext.pubkey` + `ext.manifest`（默认 `driver-package.json`，签名 `<manifest>.sig`）。清单额外声明 `driverId`/`version`/`protocolVersion`/平台/主机版本区间，并在 `fork/exec` 前校验「清单声明的文件 == 实际执行的文件」。签发与校验：

  ```bash
  uic driverpkg sign -dir vendor -binary focas-guest.exe -driver focas \
    -version 1.0.0 -protocol-version 1 -os windows -arch amd64 -privkey <hex>
  uic driverpkg verify -dir vendor -pubkey <hex> -driver focas -host-version 1.5.0
  ```

  `ext.manifest` 与 `ext.sha256`/`ext.sigfile` 互斥（配置期拒绝混用）。
- Windows 上 `ext` 走 TCP 回退（`127.0.0.1:0` + 32 字节令牌鉴权），UDS 仅 Unix。

点表地址用 **symbol / object / file / register** 任一表达即可（如 `MAIN.value`、`d:100`），语义由 guest 解释；`protocol=focas|euromap` 的策略是 `WidthNone`，不强迫写 `length`。

---

## 3. RPC 契约（详见 ADR-0006 §4）

guest 必须实现 net/rpc 服务 `Service`，方法：`Handshake / Meta / Open / Read / Write / Probe / Close`。

- **握手双向版本闸**：交换 `ProtocolVersion`（当前 `"1"`）+ `SDKVersion` + `DriverID`，任一侧不匹配即**拒绝连接**（fail-closed），不做静默半通。
- **错误穿越**：`driver.OpError` ↔ `WireError{Kind, Msg, Temporary}`；逐点位错误（`RawSample.Err` / `WriteResult.Err`）也投影，分类语义不丢。传输层失败统一归 `ErrDisconnected + Temporary`，让采集层重连而非熔断。
- **元数据走 JSON**（`MetaResult.JSON`）：`ConfigField.Default` 是 `any`，gob 编码接口值要逐类型注册，JSON 天然宽容。
- **日志/埋点搭车**：guest 侧给驱动非 nil 的 `cfg.Log`/`cfg.Metrics`，随应答回传 `Telemetry`，宿主重放；有界 256 条，溢出丢新并计数。
- **gob 非跨语言**：若用 C++/C# 写 guest，需自行实现 gob 或加桥接（ADR-0006 §5 允许在未来加 JSON 编解码，不破坏契约）。

---

## 4. 两种落地方式

### 4.1 派生构建（guest 仍是 `uic`）

在自己的构建里把 `focas` 驱动注册进 builtins（`internal/runtime.RegisterBuiltins` 加一行），重新编译出 `uic`，`ext.command = ["<your-uic>", "-driverproc", "-protocol", "focas"]`。适合能在 Go 侧封装 FOCAS（Windows + CGO）。

### 4.2 独立 guest 进程（推荐给 C++/C# 团队）

写一个独立可执行文件，直接实现 §3 的 net/rpc 契约 + `driver.Driver` 语义，`ext.command` 指向它。这是「异构语言」路径——契约很小，只是 gob 编码需自理。FOCAS DLL 在 guest 进程内被 CGO/原生调用，本仓库主进程保持零 CGO。

### 4.3 FOCAS / Euromap 各自要点

- **FOCAS**：在 Windows guest 内 `LoadLibrary("Fwlib32.dll")` 或静态链接，按参数/寄存器号 `Read`；把 FOCAS 错误码映射到 `WireError.Kind`（不可重试的授权/参数错 vs 可重试的通信错）。
- **Euromap 63**：在 guest 内实现「写 `.req` → 轮询 `.res` → 归档」的文件生命周期；XML 字段名严格按官方 63.1 规范，**不在本仓库内硬编码**。
- **Euromap 77**：OPC UA 伴生规范，**无需 guest**——直接用本仓库 `opcua` 驱动（`protocol=opcua`，按 OPC UA 节点寻址）。

---

## 5. 验证与诚实边界

- **本仓库验证什么**：拉起 guest、走 RPC、读写、监督重启、签名校验——证明**接入面**自洽。`testdata/vendorguest` 是参考/仿真，**不冒充**真实 vendor codec。
- **本仓库不验证什么**：某一台真实 FANUC/注塑机的采集行为。那必须由合作方在他们持有厂商 SDK 的侧、对着真机验证。
- **因此**：`focas`/`euromap` 在本仓库的品牌/能力表标 **⚠️（ext 接入面；vendor codec 合作方侧、未验证）**，**不标 ✅**。任何「开箱即采某型号」的说法都不成立。

---

## 6. 参考配置与可运行的参考 guest

仓库内提供了两个**可直接跑通**的示例（用仓库自带的参考 guest 做仿真）：

- `examples/focas-ext.json`（寄存器寻址，`protocol=focas`）
- `examples/euromap-ext.json`（符号寻址，`protocol=euromap`）

它们引用 `./vendorguest` 这个**参考/仿真** guest。构建它：

```bash
go build -o ./vendorguest ./internal/driverproc/testdata/vendorguest
```

然后在仓库根目录启动即可（`ext.env` 里的 `VENDORGUEST_PROTO` 让它以 `focas`/`euromap` 注册）：

```bash
./uic -config examples/focas-ext.json      # 或 euromap-ext.json
```

> 这两个示例与参考 guest 证明的是「`ext` 接入面对 FOCAS/Euromap 形态成立」——
> **它们是仿真，不是真实 vendor codec**。真实部署时把 `ext.command` 换成合作方
> 实现本 RPC 契约的 guest 可执行文件（FOCAS DLL 封装 / Euromap 63 文件处理器），
> 并用 `ext.sha256` 锁版本哈希（或 `ext.pubkey`+`ext.sigfile` 验签）。
> 端到端回归见 `internal/driverproc/vendorguest_e2e_test.go`（`TestVendorGuestExtFocas` / `TestVendorGuestExtEuromap`）。

**已验证**（2026-12-08）：

- `./uic -check -check-ext -config examples/{focas,euromap}-ext.json` —— 配置有效、**真实拉起 ext 子进程**并完成握手，退出 0；
- `./uic -config examples/{focas,euromap}-ext.json` 实跑 —— 日志出现 `driverproc_spawned` → `vendorguest_open` → `device_state: collecting`，即从 ext guest 正常采集；
- 完整 Read/Write 回归由 `vendorguest_e2e_test.go` 用真实子进程 + net/rpc 覆盖。

> 这只证明「接入面 + RPC 契约 + 一条配置能真跑起来」，仍**不**证明任何真实 FANUC/注塑机可采——那需合作方对真机验证。