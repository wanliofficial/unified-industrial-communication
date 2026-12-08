# ADR-0015｜驱动市场接入面：签名驱动包清单（版本/协议契约/平台兼容性）

- **状态**：已接受（Accepted，2026-12-08）
- **决策日期**：2026-12-08
- **决策者**：架构组
- **影响范围**：新增 `internal/driverpkg`、`cmd/uic/driverpkg.go`；`internal/driverproc`（启动前清单校验）；`internal/model`（`ExtDriver.manifest`/`manifestSig`）；`internal/runtime`（宿主版本透传）；`docs/03-product/04-driver-sdk-spec.md`、`docs/03-product/09-vendor-driver-guest.md`、`docs/03-product/07-roadmap.md`、`docs/todo.md`、`CHANGELOG.md`
- **相关文档**：ADR-0001（零 CGO/零第三方依赖）、ADR-0006（进程外驱动 RPC / `ext` 通道）、ADR-0014（FOCAS/Euromap 经 ext 接入）、`internal/release`（发布通道清单）、`internal/upgrade`（离线升级包）

---

## 1. 决策摘要

1. **「驱动市场」先做离线接入面，不做在线市场。** 本仓库交付一份**签名驱动包清单**（`driver-package.json` + detached `ed25519` 签名）与校验工具链；驱动的分发渠道（U 盘、内网制品库、合作方交付）不在本仓库内实现。
2. **清单把四件事绑定成一条可审计的链**：
   - 发布者身份（ed25519 签名，信任根是部署方配置的 `ext.pubkey`）；
   - 驱动身份（`driverId` 必须等于通道 `protocol` / 握手 DriverID）；
   - 兼容性（`protocolVersion` wire 契约、可选 `sdkVersion`、`minHost`/`maxHost`、`os`/`arch`）；
   - 被运行的具体文件（清单声明二进制 `sha256` + 大小，且必须与实际 `exec` 的文件是**同一 inode**）。
3. **在 `fork/exec` 之前校验**，复用 ADR-0006 已有的「执行前校验」落点：清单模式与既有 `ext.sha256` / `ext.pubkey`+`ext.sigfile` 二选一，配置期互斥。拒绝时**不产生半开监督状态**（`cmd` 尚未 `Start`）。
4. **未签名默认拒绝**。只有显式 `-allow-unsigned` 才放行并打印警告；这与 release/upgrade 的安全默认值一致。
5. **零第三方依赖**：只用标准库 `crypto/ed25519`、`crypto/sha256`、`encoding/json`。

一句话理由：

> 进程外驱动把「第三方代码」引入网关。只锁哈希能防篡改，但不能回答「这是谁发布的、是什么版本、和当前主机/协议兼不兼容、它真的是当前通道要的那个驱动吗」。签名清单把这四个问题一次性钉死，并把答案放在**执行之前**。

---

## 2. 背景与约束

| 约束 | 来源 | 对本决策的约束 |
|---|---|---|
| 零 CGO / 零第三方依赖 / 单二进制 | ADR-0001、ADR-0005 | 不引入包管理器/在线仓库 SDK；签名用标准库 |
| 进程外驱动已存在 | ADR-0006 | 复用 `ext` 配置与 `driverproc` 执行前校验，不新造进程模型 |
| FOCAS/Euromap 由合作方交付 guest | ADR-0014 | 需要一个「合作方交付物如何被声明与校验」的载体 |
| 现有 `ext.sha256`/`ext.pubkey` 只覆盖文件 | `internal/driverproc/signature.go` | 无法表达驱动 ID/版本/平台/协议契约，也无法阻止「签名文件配错通道」 |
| dev 构建版本号不是语义版本 | `cmd/uic` `version = "dev"` | 主机版本区间检查在无法解析时跳过（签名/摘要仍强制） |
| 仓库内无在线服务/密钥托管 | 部署形态 | 明确不做在线市场、吊销/透明日志、密钥分发 |

---

## 3. 设计

### 3.1 清单格式（`uic-driverpkg/v1`）

落盘文件名默认 `driver-package.json`，签名默认 `driver-package.json.sig`（签名覆盖**清单原文**，不做解析后重排）。

```json
{
  "schema": "uic-driverpkg/v1",
  "name": "vendor focas guest",
  "driverId": "focas",
  "version": "1.0.0",
  "protocolVersion": "1",
  "sdkVersion": "1.5",
  "minHost": "1.4.0",
  "maxHost": "2.0.0",
  "os": ["windows"],
  "arch": ["amd64"],
  "binary": {
    "path": "focas-guest.exe",
    "sha256": "<64 hex>",
    "size": 123456
  },
  "createdAt": "2026-12-08T00:00:00Z"
}
```

字段语义：

| 字段 | 必填 | 语义 |
|---|---|---|
| `schema` | 是 | 固定 `uic-driverpkg/v1`；不匹配即拒绝 |
| `driverId` | 是 | 必须等于 `Channel.Protocol` 与握手 DriverID |
| `version` | 是 | 驱动包语义版本 `MAJOR.MINOR.PATCH`（可带 `v` 前缀/预发布后缀，后缀不参与排序） |
| `protocolVersion` | 是 | `driverproc.ProtocolVersion`（当前 `"1"`）；不匹配拒绝拉起 |
| `sdkVersion` | 否 | 面向的 driver SDK 契约版本，审计用 |
| `minHost`/`maxHost` | 否 | 允许加载的主机版本区间（含端点） |
| `os`/`arch` | 否 | Go 平台名白名单；空=不限 |
| `binary.path` | 是 | **只允许 base name**（不得含目录分隔符/`..`） |
| `binary.sha256`/`size` | 是 | 文件内容摘要与字节数，双校验 |

### 3.2 校验链（`driverpkg.Load`）

```
读清单原文
  → JSON 严格解析（未知字段/尾随数据即拒绝）
  → 静态字段校验（schema/版本/路径/摘要格式）
  → 清单签名验签（信任根 = ext.pubkey；未签名默认 ErrUnsigned）
  → driverId 绑定（ExpectedDriverID）
  → 兼容性（protocolVersion / os / arch / 主机版本区间）
  → 二进制 sha256 + 大小
  → （driverproc 追加）清单声明文件 == 实际 exec 文件（os.SameFile）
```

最后一步是 driverpkg 独有的：**只比摘要不足以证明「清单说的发布物就是即将运行的文件」**——内容相同的副本摘要也相同。`BindsTo` 用 inode 身份把二者钉死，避免「校验 A、运行 B」。

### 3.3 配置面（与既有校验二选一）

```json
"ext": {
  "command": ["C:/vendor/focas-guest.exe", "-driverproc"],
  "pubkey": "<ed25519 公钥 hex>",
  "manifest": "driver-package.json",
  "manifestSig": "driver-package.json.sig"
}
```

- 清单模式要求 `pubkey` 作信任根；`sha256` 与 `sigfile` **必须为空**（两套摘要/签名会互相打架），配置期 `Channel.Validate` 拒绝混用。
- `manifest`/`manifestSig` 相对 `ext.dir` 解析，也接受绝对路径；`manifestSig` 空则用 `<manifest>.sig`。
- 未配置任何校验仍放行，但继续打 `driverproc_binary_unverified` 告警（既有行为）。

### 3.4 工具链

```bash
# 签名（私钥不落盘）：
uic driverpkg sign -dir pkg -binary guest.exe -driver focas -version 1.0.0 \
  -protocol-version 1 -min-host 1.4.0 -os windows -arch amd64 -privkey <hex>

# 校验（部署前 / CI）：
uic driverpkg verify -dir pkg -pubkey <hex> -driver focas -host-version 1.5.0
```

退出码与 release/upgrade 对齐：`0` 通过、`1` 运行时/参数错误、`2` 校验失败。

`uic -check -check-ext` 也复用同一路径：宿主版本取当前 `uic version`，清单不兼容会在部署前失败。

### 3.5 明确**不做**（诚实边界）

- **在线市场**：无发现/检索/下载/托管服务；分发渠道由部署方决定。
- **吊销/透明日志/密钥轮换**：无 CRL、无 TUF/Notary 方案；撤销靠更换 `ext.pubkey` 或删除包。
- **信任根分发**：公钥如何安全送达部署方不在本仓库内（与 release/upgrade 同一现状）。
- **恶意代码沙箱**：清单只回答「谁、什么版本、兼不兼容、是不是同一个文件」，不回答「代码是否安全」。进程隔离与资源退避见 ADR-0006。
- **SDK 语义兼容的自动判定**：`sdkVersion` 只记录不推导；真正的接口兼容仍由握手与一致性套件守护。

---

## 4. 验证（本 ADR 落地）

| 项 | 结果 |
|---|---|
| 清单签名/验签 round-trip、篡改清单/二进制/错误公钥均拒绝 | `internal/driverpkg` 单测 |
| 未签名默认拒绝、`-allow-unsigned` 显式放行 | 单测 + CLI 端到端 |
| driverId 绑定、协议版本/平台/主机区间兼容性 | 单测（含边界含端点） |
| 内容相同副本不能冒充清单声明文件 | `BindsTo` 单测（inode 身份） |
| `fork/exec` 前生效：清单有效能拉起真实子进程，替换二进制后拒绝且不留半开进程 | `TestManifestGatedSpawn`（真实 `uic -driverproc` 子进程） |
| 配置期互斥（manifest 缺 pubkey / 与 sha256、sigfile 混用 / manifestSig 无 manifest） | `model` 单测 |
| CLI `sign`/`verify` 正反例、退出码 | `cmd/uic` 端到端 |
| `go build ./...` / `go vet ./...` / `gofmt` / `make check` | 见提交记录 |

---

## 5. 后果与风险

| 风险 | 处置 |
|---|---|
| 私钥泄露即可签发任意驱动包 | 与 release/upgrade 同一信任模型；私钥经环境/命令行注入不落盘，用后清零；轮换靠更换部署方 `ext.pubkey` |
| 清单与二进制路径限制（base name）不覆盖多文件布局 | 驱动包目录内只允许一个可执行文件；复杂布局用启动脚本会失去「直接 exec 文件」的绑定，故不支持 |
| dev/非语义主机版本跳过区间检查 | 显式记录：签名、摘要、协议版本、平台仍强制；生产构建必须注入语义版本（`-ldflags -X main.version=`） |
| 兼容性声明可能与真实行为不符 | 清单只是声明；握手、一致性套件、实机回环仍是事实源 |
| 误以为「签名 = 安全」 | 文档明确边界：签名证明来源与完整性，不证明代码无恶意；沙箱/配额仍属 ADR-0006 缺口 |

---

## 6. 结论

驱动市场的第一步不是建一个网站，而是让「一个第三方驱动包」成为**可声明、可验签、可判兼容、可绑定到具体文件**的交付物。本 ADR 把这一步落在 `ext` 的既有进程边界与执行前校验上：签名清单负责身份/版本/兼容性，`os.SameFile` 负责「说的就是跑的」，配置期互斥负责不给混用留后门。在线市场、吊销与密钥分发仍是明确的非目标——这些是产品与运维域，不是本仓库能在零依赖前提下诚实交付的东西。