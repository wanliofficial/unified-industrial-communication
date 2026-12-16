# A 档实施计划：三菱 A 兼容 1E ASCII（`mitsubishi-a1e-ascii`）

> **For agentic workers:** REQUIRED SUB-SKILL: 用 superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务执行。步骤用 `- [ ]` 复选框跟踪。

**Goal:** 新增 `mitsubishi-a1e-ascii`（A 兼容 1E ASCII、TCP），复用 `MitsubishiDaq` 的窗口切分/逐点解码与 `McAsciiCodec` 的数据表示转换，只新增一个 1E ASCII codec + 一条方言 + 从站 ASCII 分支；协议数 23 → 24。

**Architecture:** 编码是独立维度——1E ASCII = 方言三元组 `(Mc1eProfiles.Melsec, McEncoding.Ascii, McFrameKind.A1E)`。1E ASCII 的帧头（24 字符、无长度字段、软元件码在前）与 3E ASCII（18 字符头、有长度字段）不同，**不能复用 `McAsciiCodec`**，但可复用它的静态数据转换（`DataToText`/`TextToData`/`WriteHex`/`TryParseHex`）。驱动只在 `Codec()` 的 `A1E` 分支改动。

**Tech Stack:** .NET 10（`net10.0`）、C# latest；不引第三方协议库；复用 `Uic.Driver`/`ValueCodec`/`McWords`/内置从站（`Uic.Sim.Mitsubishi`）。

**Spec:** `docs/superpowers/specs/2026-12-16-mitsubishi-a1e-ascii-design.md`（帧口径出自 SH-080008-AB 第 18 章，手册在 `/tmp/opencode/sh080008.pdf`，第 18 章文本 `/tmp/opencode/mc1e-ch18.txt`）。

---

## 0. 环境与命令（每次前置）

```bash
export DOTNET_ROOT="$HOME/.dotnet"
export PATH="$HOME/.dotnet:$PATH"
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

- 构建（增量 ~35 s，全量 ~4–5 min）：`dotnet build tests/Uic.Tests/Uic.Tests.csproj -c Release /m:1 -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false -v q`，**必须看退出码 0**。
- 测试：`./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests [--filter <子串>] [--opcua] [--list]`（先导出 `DOTNET_ROOT`，否则报 "You must install .NET to run this application"）。
- 每任务结束：构建退出 0 + 相关用例绿 + 新增断言做过扰动（改坏→只跑相关用例确认 FAIL→还原，sha256 校验逐字节回到原样）+ 一次中文 commit（`git commit -F <文件>`）。
- **不 push**；不改引擎/缓存/北向/UI（仅共享注册与文档）。

**当前基线（HEAD `c8045b0`）：** 无 `--opcua` **1016 passed / 0 failed / 5 skipped · 186.0 s**；`--opcua` **1021 / 0 / 0 · 206.6 s**。本计划新增约 22 条用例，完成后按实际重算并改写 `testing.md`。

**已知偶发**：`contract/*`（Kestrel 端口争用）、`iec104/driver_probe_reads_snapshot`、`bacnet/segmented_response_reassembles` 偶发 FAIL，单跑即绿；不要为此回滚。

**写断言注意**：十六进制字面量不加 `d` 后缀（`0x11d` 是 285）；十进制常量加 `d` 后缀。

---

## 1. 文件结构（先锁边界）

```
dotnet/src/Uic.Codec.Mitsubishi/
  Mc1eAsciiCodec.cs   # 新：1E ASCII 组帧/收帧/解析 + Mc1eCodecs.For
  McProtocols.cs      # 改：加 mitsubishi-a1e-ascii 一行方言
  IMcCodec.cs         # 改：编码注释（1E 也有 ASCII）
  Mc1eCodec.cs        # 改：Encoding 注释（1E 两种编码都有）
dotnet/src/Uic.Driver.Mitsubishi/
  MitsubishiBasics.cs # 改：Codec() 的 A1E 分支走 Mc1eCodecs.For(Encoding)
dotnet/src/Uic.Sim.Mitsubishi/
  McSlave.cs          # 改：Handle1eAscii + 从站 A1E+Ascii 收帧
dotnet/src/Uic.Host/Program.cs      # 改：注册 mitsubishi-a1e-ascii（24 个）
dotnet/tests/Uic.Tests/
  ContractTests.cs                        # 改：协议数 23 → 24、名单加 mitsubishi-a1e-ascii
  Mitsubishi/Mc1eAsciiCodecTests.cs       # 新：黄金帧（手册 p.397–409）+ 表 + 拒绝
  Mitsubishi/Mc1eAsciiLoopbackTests.cs    # 新：内置从站回环
  Mitsubishi/McSlaveTests.cs              # 改：补一条 1E ASCII handler 直对字节
  Program.cs                              # 改：注册两个新测试类
```

**不改**：`McWords`、`McAsciiCodec`（只调用其静态方法）、`MitsubishiDaq`、`Uic.Driver/AddressText.cs`、调度器/缓存/北向/UI。

---

## 2. 依赖顺序

```
任务1 codec 层（Mc1eAsciiCodec + Mc1eCodecs + 方言表 + 注释）
  └─ 任务2 驱动分派 + 工厂注册 + 契约计数
        └─ 任务3 内置从站 1E ASCII（回环可跑）
              └─ 任务4 黄金帧 + 从站 + 回环用例
                    └─ 任务5 文档同步 + 全量基线
```

任务 1 结束即可编译（新 codec 还没有调用方）；任务 2 让协议能注册；任务 3 才有回环；任务 4 收测试；任务 5 收文档。

---

## 任务 1：`Mc1eAsciiCodec` + `Mc1eCodecs` + 方言表 + 注释

**Files:**
- Add: `dotnet/src/Uic.Codec.Mitsubishi/Mc1eAsciiCodec.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McProtocols.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/IMcCodec.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/Mc1eCodec.cs`

- [ ] **Step 1** `McProtocols` 加常量 `MitsubishiA1eAscii = "mitsubishi-a1e-ascii"`；`Table` 加
  `(MitsubishiA1eAscii, new McDialect(Mc1eProfiles.Melsec, McEncoding.Ascii, McFrameKind.A1E))`。
- [ ] **Step 2** `Mc1eAsciiCodec`：
  - 常量 `RequestHeaderLength = 24`、`ResponseHeaderLength = 4`；
  - `Encoding => McEncoding.Ascii`、`Protocol => McProtocols.MitsubishiA1eAscii`、
    `HeaderLength => ResponseHeaderLength`、四个 `Max*` = `Mc1eConstants.MaxPoints`；
  - `WireDataLength(count, bits) => 2 * McWords.DataBytes(count, bits)`；
  - `BuildRead/BuildWrite`：`McGuards.GuardRange(...)` → 组 24 字符头
    `副头(2)+PC(2)+定时器(4)+码(4)+号(8)+点数(2)+固定(2)`，点数用
    `Mc1eConstants.EncodePoints` → `WriteHex(2)`；写数据 `McAsciiCodec.DataToText`；
  - `ResponseBodyLength(header, expectedDataBytes)`：先校验副头 `80`–`83`（否则点名
    「A-compatible 1E」）；结束码 `00` → `expectedDataBytes`、`5B` → `2`、其余 → `0`；
  - `ParseRead`：校验副头（位读 `80`/字读 `81`）、结束码（`Mc1eEndCode.ThrowIfFailed`）、
    数据字符数 = `WireDataLength`；位读只取前 `count` 字符（丢 dummy）→ `TextToData`；
  - `ParseWrite`：校验副头（`82`/`83`）、结束码、无数据 → `Mc1eEndCode.Classify`；
  - 文件底加 `public static class Mc1eCodecs { For(encoding) => Ascii ? Mc1eAsciiCodec.Instance : Mc1eCodec.Instance; }`。
- [ ] **Step 3** 修正注释：`IMcCodec` 的 `McEncoding` 注释、`Mc1eCodec.Encoding` 注释，
  改成「编码是独立维度，1E 二进制/ASCII 都有」，删掉「1E 只有二进制」。
- [ ] **Step 4** 构建退出 0。

## 任务 2：驱动分派 + 工厂注册 + 契约计数

**Files:**
- Modify: `dotnet/src/Uic.Driver.Mitsubishi/MitsubishiBasics.cs`
- Modify: `dotnet/src/Uic.Host/Program.cs`
- Modify: `dotnet/tests/Uic.Tests/ContractTests.cs`

- [ ] **Step 1** `MitsubishiBasics.Codec()`：`McFrameKind.A1E => Mc1eCodecs.For(Encoding)`（替换 `Mc1eCodec.Instance`）。
- [ ] **Step 2** `Program.cs` 注册 `new MitsubishiFactory(Mc1eProfiles.Melsec, McEncoding.Ascii, McFrameKind.A1E)`；
  更新注释「七个协议名 → 八个」。
- [ ] **Step 3** `ContractTests` 协议数 23 → 24、名单加 `mitsubishi-a1e-ascii`。
- [ ] **Step 4** 构建退出 0；`--filter contract/drivers_expose_registered_protocols` 绿。

## 任务 3：内置从站 1E ASCII

**Files:**
- Modify: `dotnet/src/Uic.Sim.Mitsubishi/McSlave.cs`

- [ ] **Step 1** `McTcpSlaveServer._headerLength`：`A1E + Ascii` → `Mc1eAsciiCodec.RequestHeaderLength`（24 字符）；
  `A1E + Binary` 仍为 12 字节。
- [ ] **Step 2** `ReadFrameAsync`：`A1E + Ascii` 时从 2 字符命令 + 2 字符点数算写数据长度
  （`02` → `n` 字符、`03` → `4n` 字符；读命令 0；`00` 点数 = 256）。
- [ ] **Step 3** `ServeAsync` 分派：`A1E + Ascii → Handle1eAscii`；其余不变。
- [ ] **Step 4** `McSlaveHandler.Handle1eAscii`：解析 24 字符头 → 语义判定复用 `Execute` →
  组 4 字符响应头（副头 = 命令 + `0x80`，结束码 2 字符）+ 数据（位读奇数点补 `'0'`）；
  端码非零 / 无法服务仍用 `null` 断链（与 `Handle1e` 一致）。
- [ ] **Step 5** 构建退出 0。

## 任务 4：黄金帧 + 从站 + 回环用例

**Files:**
- Add: `dotnet/tests/Uic.Tests/Mitsubishi/Mc1eAsciiCodecTests.cs`
- Add: `dotnet/tests/Uic.Tests/Mitsubishi/Mc1eAsciiLoopbackTests.cs`
- Modify: `dotnet/tests/Uic.Tests/Mitsubishi/McSlaveTests.cs`
- Modify: `dotnet/tests/Uic.Tests/Program.cs`

- [ ] **Step 1（红）** 写 §4 的黄金帧/表用例（前缀 `a1e-ascii/`）：帧字节全部取自手册
  p.397–409 的例子或由其数据推导，不写「编码一次再解码一次」的自洽断言。
- [ ] **Step 2** `McSlaveTests` 补一条 `a1e-ascii/slave_handler_round_trip`：直接对 handler 字节。
- [ ] **Step 3** 写 §4 的回环用例（前缀 `a1e-ascii/`）：读写、位写、256、切窗、编码分会话。
- [ ] **Step 4** `Program.cs` 注册两个新测试类。
- [ ] **Step 5** 逐条扰动：改坏一个字节/一个上限/一处标签/一处补齐 → 只跑该 filter 确认 FAIL → 还原。
- [ ] **Step 6** `--filter a1e-ascii/` 全绿；`--filter a1e/`（二进制）全绿；`--filter mc/` 全绿。

## 任务 5：文档同步 + 全量基线

**Files:**
- Modify: `dotnet/docs/protocol-status.md`（协议数 24、1E ASCII 行）
- Modify: `dotnet/docs/configuration.md`（1E ASCII 通道示例）
- Modify: `dotnet/docs/plc-vendor-gap-assessment.md`（页级/厂商级计数重算）
- Modify: `dotnet/docs/snet-integration-assessment.md`
- Modify: `dotnet/docs/requirements-traceability.md`（补用例）
- Modify: `dotnet/docs/testing.md`（新基线 + 扰动记录 + 子项目计数）
- Modify: `dotnet/docs/implementation-notes.md`（1E ASCII 的「无长度字段/软元件码在前」坑）

- [ ] **Step 1** 按实测重算所有统计口径（7 份文档），不手填。
- [ ] **Step 2** 全量：无 `--opcua` 与 `--opcua` 各跑一次，记录 passed/failed/skipped 与耗时。
- [ ] **Step 3** 构建退出 0、工作区干净、一次中文提交。
