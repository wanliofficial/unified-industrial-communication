# A 档实施计划：三菱 MC R Binary（`mitsubishi-mc-4e`，iQ-R 4E 帧）

> **For agentic workers:** REQUIRED SUB-SKILL: 用 superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务执行。步骤用 `- [ ]` 复选框跟踪。

**Goal:** 新增 `mitsubishi-mc-4e`（iQ-R 4E 二进制、TCP），复用 `MitsubishiDaq` 的窗口切分/逐点解码/`.bit` 读-改-写与 `McWords`/`McEndCode`，只新增一个 4E codec + 一条方言 + 从站 4E 分支；协议数 24 → 25。

**Architecture:** 帧代际是独立维度——4E = 方言三元组 `(McProfiles.Melsec, McEncoding.Binary, McFrameKind.R4E)`。4E 与 3E 的差别只有三处：副头多 4 字节序号、软元件区 6 → 8 字节（设备号 4 + 设备码 2）、子命令 `0002/0003`。iQ-R 的软元件码是 3E 码的 2 字节零扩展，所以**复用 `McProfiles.Melsec`**，不新建表。驱动只在 `Codec()` 的 `R4E` 分支改动。

**Tech Stack:** .NET 10（`net10.0`）、C# latest；不引第三方协议库；复用 `Uic.Driver`/`ValueCodec`/`McWords`/内置从站（`Uic.Sim.Mitsubishi`）。

**Spec:** `docs/superpowers/specs/2026-12-16-mitsubishi-mc-4e-design.md`（帧口径出自 SH-080008-AB 第 5/8 章，手册在 `/tmp/opencode/sh080008ab.pdf`，文本 `/tmp/opencode/sh080008ab.txt`）。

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

**当前基线（HEAD `99a5a5f`）：** 无 `--opcua` **1044 passed / 0 failed / 5 skipped · 203.7 s**；`--opcua` **1049 / 0 / 0 · 212.0 s**。本计划新增约 26 条用例，完成后按实际重算并改写 `testing.md`。

**已知偶发**：`contract/*`（Kestrel 端口争用）、`iec104/driver_probe_reads_snapshot`、`bacnet/segmented_response_reassembles` 偶发 FAIL，单跑即绿；不要为此回滚。

**写断言注意**：十六进制字面量不加 `d` 后缀（`0x11d` 是 285）；十进制常量加 `d` 后缀。

---

## 1. 文件结构（先锁边界）

```
dotnet/src/Uic.Codec.Mitsubishi/
  Mc4eConstants.cs    # 新：4E 副头/序号/命令/子命令/头长/点数上限
  Mc4eCodec.cs        # 新：4E 组帧/收帧/解析
  McFrame.cs          # 改：McFrameKind 加 R4E = 3
  McProtocols.cs      # 改：加 mitsubishi-mc-4e 一行方言；Resolve 错误消息去掉「3E」
  McGuards.cs         # 改：GuardRange 加可选 maxOffset；新增 WriteDevice4
dotnet/src/Uic.Driver.Mitsubishi/
  MitsubishiBasics.cs # 改：Codec() 的 R4E 分支；串口/frameFormat 消息补「4E」
dotnet/src/Uic.Sim.Mitsubishi/
  McSlave.cs          # 改：Handle4e + 从站 R4E 收帧/分派
dotnet/src/Uic.Host/Program.cs      # 改：注册 mitsubishi-mc-4e（25 个）
dotnet/tests/Uic.Tests/
  ContractTests.cs                        # 改：协议数 24 → 25、名单加 mitsubishi-mc-4e
  Mitsubishi/Mc4eCodecTests.cs            # 新：黄金帧 + 表 + 拒绝
  Mitsubishi/Mc4eLoopbackTests.cs         # 新：内置从站回环
  Mitsubishi/McSlaveTests.cs              # 改：补一条 4E handler 直对字节
  Mitsubishi/McProfileTests.cs            # 改：协议数 8 → 9、补 a1e-ascii 与 mc-4e
  Program.cs                              # 改：注册两个新测试类
```

**不改**：`McWords`、`McEndCode`、`McRead`/`McWrite`/`McFrame`（3E 路径逐字节不变）、`MitsubishiDaq`、`Uic.Driver/AddressText.cs`、调度器/缓存/北向/UI。

---

## 2. 依赖顺序

```
任务1 codec 层（Mc4eConstants + Mc4eCodec + McFrameKind.R4E + 方言表 + McGuards）
  └─ 任务2 驱动分派 + 工厂注册 + 契约计数
        └─ 任务3 内置从站 4E（回环可跑）
              └─ 任务4 黄金帧 + 从站 + 回环用例
                    └─ 任务5 文档同步 + 全量基线
```

任务 1 结束即可编译（新 codec 还没有调用方）；任务 2 让协议能注册；任务 3 才有回环；任务 4 收测试；任务 5 收文档。

---

## 任务 1：`Mc4eConstants` + `Mc4eCodec` + `McFrameKind.R4E` + 方言表 + `McGuards`

**Files:**
- Add: `dotnet/src/Uic.Codec.Mitsubishi/Mc4eConstants.cs`
- Add: `dotnet/src/Uic.Codec.Mitsubishi/Mc4eCodec.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McFrame.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McProtocols.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McGuards.cs`

- [ ] **Step 1** `McFrameKind` 加 `R4E = 3`（注释：iQ-R 的 4E 帧，副头带序号、设备号 4 字节、码 2 字节）。
- [ ] **Step 2** `Mc4eConstants`：
  - 副头 `54 00` / `D4 00`；序号 `0x0001`（一问一答，不并发）；
  - 命令 `0401`/`1401`；子命令 `0002`/`0003`；
  - `SubheaderLength=6`、`RouteLength=5`、`LengthFieldOffset=11`、`HeaderLength=13`、
    `RequestDataOffset=15`、`CommandLength=4`、`DeviceAreaLength=8`、`MaxOffset=int.MaxValue`；
  - `MaxReadWords=960`、`MaxReadBits=7168`、`MaxWriteWords=960`、`MaxWriteBits=7168`。
- [ ] **Step 3** `McGuards.GuardRange` 加可选 `int maxOffset = 0xFFFFFF`（错误消息用 `0x{maxOffset:X}`）；
  新增 `WriteDevice4(Span<byte> four, int offset)`（`WriteUInt32LittleEndian`）。
- [ ] **Step 4** `Mc4eCodec`：
  - `Encoding => Binary`、`Protocol => McProtocols.MitsubishiMc4e`、`HeaderLength => 13`、四个 `Max*`；
  - `WireDataLength => McWords.DataBytes`；
  - `BuildRead/BuildWrite`：`GuardRange(..., maxOffset: int.MaxValue)` → 12 字节请求数据
    `命令(2)+子命令(2)+设备号(4 小端)+设备码(2 小端)+点数(2)` → 套 15 字节头
    `副头(6)+路径(5)+长度(2)+定时器(2)`；
  - `ResponseBodyLength`：校验副头 `D4 00`、取偏移 11 的 2 字节长度、`2..0x4000` 之外拒绝；
  - `ParseRead`：校验整帧长度 = `13 + 长度`、端码（`McEndCode.ThrowIfFailed`）、
    数据字节数 = `McWords.DataBytes`；
  - `ParseWrite`：校验整帧长度、端码、无数据 → `McEndCode.Classify`。
- [ ] **Step 5** `McProtocols` 加常量 `MitsubishiMc4e = "mitsubishi-mc-4e"`；`Table` 加
  `(MitsubishiMc4e, new McDialect(McProfiles.Melsec, McEncoding.Binary, McFrameKind.R4E))`；
  `Resolve` 的错误消息「is not an MC 3E dialect」改成「is not an MC dialect」。
- [ ] **Step 6** 构建退出 0。

## 任务 2：驱动分派 + 工厂注册 + 契约计数

**Files:**
- Modify: `dotnet/src/Uic.Driver.Mitsubishi/MitsubishiBasics.cs`
- Modify: `dotnet/src/Uic.Host/Program.cs`
- Modify: `dotnet/tests/Uic.Tests/ContractTests.cs`
- Modify: `dotnet/tests/Uic.Tests/Mitsubishi/McProfileTests.cs`

- [ ] **Step 1** `MitsubishiBasics.Codec()`：加 `McFrameKind.R4E => Mc4eCodec.Instance`。
- [ ] **Step 2** `MitsubishiBasics.From`：串口拒绝消息「3E/1E are TCP-only」→「3E/1E/4E」；
  `frameFormat` 拒绝消息「3E/1E have a single message format」→「3E/1E/4E」。
- [ ] **Step 3** `Program.cs` 注册 `new MitsubishiFactory(McProfiles.Melsec, McEncoding.Binary, McFrameKind.R4E)`；
  更新注释「八个协议名 → 九个」。
- [ ] **Step 4** `ContractTests` 协议数 24 → 25、名单加 `mitsubishi-mc-4e`。
- [ ] **Step 5** `McProfileTests`：`expected` 补 `mitsubishi-a1e-ascii` 与 `mitsubishi-mc-4e`；
  协议数 8 → 9；名单断言补两个 id。
- [ ] **Step 6** 构建退出 0；`--filter contract/drivers_expose_registered_protocols` 绿；
  `--filter mc/profile_resolves_registered_protocols` 绿。

## 任务 3：内置从站 4E

**Files:**
- Modify: `dotnet/src/Uic.Sim.Mitsubishi/McSlave.cs`

- [ ] **Step 1** `McTcpSlaveServer._headerLength`：`R4E` → `Mc4eConstants.HeaderLength`（13）。
- [ ] **Step 2** `ReadFrameAsync`：`R4E` 时从偏移 11 取 2 字节长度（与 3E 同构，偏移不同）。
- [ ] **Step 3** `ServeAsync` 分派：`R4E → Handle4e`。
- [ ] **Step 4** `McSlaveHandler.Handle4e`：解析 13 字节头 → 命令/子命令/设备号/设备码/点数 →
  子命令 `0002/0003` 归一化成 `0000/0001` 后复用 `Execute` →
  组 13 字节响应头（回显序号与路径）+ 端码 + 数据。
- [ ] **Step 5** 构建退出 0。

## 任务 4：黄金帧 + 从站 + 回环用例

**Files:**
- Add: `dotnet/tests/Uic.Tests/Mitsubishi/Mc4eCodecTests.cs`
- Add: `dotnet/tests/Uic.Tests/Mitsubishi/Mc4eLoopbackTests.cs`
- Modify: `dotnet/tests/Uic.Tests/Mitsubishi/McSlaveTests.cs`
- Modify: `dotnet/tests/Uic.Tests/Program.cs`

- [ ] **Step 1（红）** 写 §4 的黄金帧/表用例（前缀 `4e/`）：帧字节全部由手册第 5/8 章的字段定义推导，
  不写「编码一次再解码一次」的自洽断言。
- [ ] **Step 2** `McSlaveTests` 补一条 `4e/slave_handler_round_trip`：直接对 handler 字节。
- [ ] **Step 3** 写 §4 的回环用例（前缀 `4e/`）：读写、位写、`.bit`、960 切窗、帧代际分会话。
- [ ] **Step 4** `Program.cs` 注册两个新测试类。
- [ ] **Step 5** 逐条扰动：改坏一个字节/一个上限/一处偏移/一处子命令 → 只跑该 filter 确认 FAIL → 还原。
- [ ] **Step 6** `--filter 4e/` 全绿；`--filter mc/` 全绿；`--filter a1e/` 全绿。

## 任务 5：文档同步 + 全量基线

**Files:**
- Modify: `dotnet/docs/protocol-status.md`（协议数 25、4E 行）
- Modify: `dotnet/docs/configuration.md`（4E 通道示例）
- Modify: `dotnet/docs/plc-vendor-gap-assessment.md`（页级/厂商级计数重算）
- Modify: `dotnet/docs/snet-integration-assessment.md`
- Modify: `dotnet/docs/requirements-traceability.md`（补用例）
- Modify: `dotnet/docs/testing.md`（新基线 + 扰动记录 + 子项目计数）
- Modify: `dotnet/docs/implementation-notes.md`（4E 的「序号/设备号 4 字节/子命令 0002」坑）

- [ ] **Step 1** 按实测重算所有统计口径（7 份文档），不手填。
- [ ] **Step 2** 全量：无 `--opcua` 与 `--opcua` 各跑一次，记录 passed/failed/skipped 与耗时。
- [ ] **Step 3** 构建退出 0、工作区干净、一次中文提交。
