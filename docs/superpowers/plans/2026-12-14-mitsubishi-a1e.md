# P0 · Part B-1 实施计划：三菱 A 兼容 1E 帧（`mitsubishi-a1e`）

> **For agentic workers:** REQUIRED SUB-SKILL: 用 superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务执行。步骤用 `- [ ]` 复选框跟踪。

**Goal:** 新增 `mitsubishi-a1e`（A 兼容 1E 二进制、TCP），复用 `MitsubishiDaq` 的窗口切分与逐点解码，只把「帧代际」差异收进一个新 codec + 一张 2 字节软元件码表；协议数 20 → 21。

**Architecture:** `McDeviceInfo.Code` 由 `byte` 放宽到 `ushort`（1E 软元件码是 2 字节 ASCII）；`IMcCodec` 增每帧点数上限与 `ResponseBodyLength`（1E 无长度字段，必须按请求推回包长度）；`McFrameKind` 进 `McDialect` 与 `MitsubishiBasics` 单例键；驱动只在「选 codec / 取上限 / 收帧」三处改动。

**Tech Stack:** .NET 10（`net10.0`）、C# latest；不引第三方协议库；复用 `Uic.Driver`/`ValueCodec`/`McWords`/内置从站（`Uic.Sim.Mitsubishi`）。

**Spec:** `docs/superpowers/specs/2026-12-14-mitsubishi-a1e-design.md`（帧口径出自 SH-080008-AB 第 18 章与附录 5）。

---

## 0. 环境与命令（每次前置）

```bash
export DOTNET_ROOT="$HOME/.dotnet"
export PATH="$HOME/.dotnet:$PATH"
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

- 构建（增量 ~40–60 s）：`dotnet build tests/Uic.Tests/Uic.Tests.csproj -c Release /m:1 -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false -v q`，**必须看退出码**。
- 测试：`./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests [--filter <子串>] [--opcua] [--list]`（先导出 `DOTNET_ROOT`）。
- 每任务结束：构建退出 0 + 相关用例绿 + 新增断言做过扰动 + 一次 commit（中文 message，`git commit -F <文件>`）。
- **不 push**；不改引擎/缓存/北向/UI。

**当前基线（HEAD `18803c5`，Modbus 厂商映射收口后）：** 无 `--opcua` **885 passed / 0 failed / 5 skipped**；`--opcua` **890 / 0 / 0**。本计划新增约 20 条用例，完成后按实际重算并改写 `testing.md`。

**已知偶发**：`contract/*`（Kestrel 端口争用）、`iec104/driver_probe_reads_snapshot` 偶发 FAIL，单跑即绿；不要为此回滚。

**写断言注意**：`0x1234d` 是十六进制字面量（74573），十进制常量一律加 `d` 后缀。

---

## 1. 文件结构（先锁边界）

```
dotnet/src/Uic.Codec.Mitsubishi/
  McProfile.cs        # 改：McDeviceInfo.Code byte → ushort
  McFrame.cs          # 改：McFrameKind 枚举
  McProtocols.cs      # 改：McDialect 增 Frame；表加 mitsubishi-a1e；ToProtocol(dialect)
  IMcCodec.cs         # 改：增 Max* 与 ResponseBodyLength
  McBinaryCodec.cs    # 改：实现新成员（3E 值）
  McAsciiCodec.cs     # 改：实现新成员（3E 值）
  McRead.cs/McWrite.cs# 改：device.Code 显式窄化并拒绝 >0xFF（3E 帧容不下 2 字节码）
  Mc1eConstants.cs    # 新：副头、点数上限 256、固定值、结束码 5B
  Mc1eProfiles.cs     # 新：14 个软元件 → 2 字节码
  Mc1eCodec.cs        # 新：1E 二进制组帧/收帧/解析
  Mc1eEndCode.cs      # 新：1 字节结束码分类
dotnet/src/Uic.Driver.Mitsubishi/
  MitsubishiBasics.cs # 改：Frame 属性；From 按帧代际校验标签；Codec() 选 1E
  MitsubishiFactory.cs# 改：三参构造 + Protocol 走 ToProtocol(dialect)
  MitsubishiDaq.cs    # 改：上限问 codec；RoundTripAsync 传 expectedDataBytes
dotnet/src/Uic.Sim.Mitsubishi/
  McSlave.cs          # 改：内存区键 ushort；Handle1e；1E 模式的收帧
dotnet/src/Uic.Host/Program.cs   # 改：注册 mitsubishi-a1e（21 个）
dotnet/tests/Uic.Tests/
  ContractTests.cs                # 改：协议数 20 → 21
  Mitsubishi/Mc1eCodecTests.cs    # 新：黄金帧（手册 p.398/404/406/408/409）+ 表 + 拒绝
  Mitsubishi/Mc1eLoopbackTests.cs # 新：内置从站回环
  Program.cs                      # 改：注册两个新测试类
```

**不改**：`McWords`（1E 的位/字打包与 3E 完全一致）、`Uic.Driver/AddressText.cs`、调度器/缓存/北向/UI。

---

## 2. 依赖顺序

```
任务1 codec 层（码放宽 + 1E 表 + 1E codec + 接口扩展）
  └─ 任务2 驱动接线（方言/帧代际 → codec，上限与收帧）
        └─ 任务3 内置从站 1E（回环可跑）
              └─ 任务4 黄金帧 + 回环 + 契约用例
                    └─ 任务5 文档同步 + 全量基线
```

任务 1 结束即可编译（1E codec 还没有调用方）；任务 2 让协议能注册；任务 3 才有回环；任务 4 收测试；任务 5 收文档。

---

## 任务 1：`McDeviceInfo.Code` 放宽 + 1E 码表 + 1E codec + 接口扩展

**Files:**
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McProfile.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McFrame.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McProtocols.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/IMcCodec.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McBinaryCodec.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McAsciiCodec.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McRead.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McWrite.cs`
- Add: `dotnet/src/Uic.Codec.Mitsubishi/Mc1eConstants.cs`
- Add: `dotnet/src/Uic.Codec.Mitsubishi/Mc1eProfiles.cs`
- Add: `dotnet/src/Uic.Codec.Mitsubishi/Mc1eCodec.cs`
- Add: `dotnet/src/Uic.Codec.Mitsubishi/Mc1eEndCode.cs`

- [ ] **Step 1** `McDeviceInfo.Code` → `ushort`；`McRead`/`McWrite` 写帧处 `(byte)device.Code`，并在 `McGuards.GuardRange` 里加一条：`device.Code > 0xFF` → `DriverException.Address`，消息点名「2 字节软元件码不能进 3E 帧」。
- [ ] **Step 2** `McFrame.cs` 增 `public enum McFrameKind { Qna3E = 0, A1E = 1 }`。
- [ ] **Step 3** `IMcCodec` 增 `MaxReadWords/MaxReadBits/MaxWriteWords/MaxWriteBits` 与 `ResponseBodyLength(header, expectedDataBytes, protocol)`；`McBinaryCodec`/`McAsciiCodec` 用 `McConstants` 的四个上限，`ResponseBodyLength` 直接转调既有 `ResponseDataLength`。
- [ ] **Step 4** `Mc1eProfiles.Melsec`：14 个软元件（§2.3 表），`Absolute` 位寻址，探活 `D`。
- [ ] **Step 5** `Mc1eCodec`：
  - `BuildRead/BuildWrite`：`[sub][pc][timer:2][head:4][code:2][points:1][fixed:1][data]`；
    `count == 256 → 0x00`；`count > 256` 拒绝；`bits != device.IsBit` 拒绝（复用 `McGuards`）。
  - `HeaderLength = 2`；`ResponseBodyLength` 按 §2.2；
  - `ParseRead` 校验副头 `80/81`、结束码、数据长度；`ParseWrite` 校验副头 `82/83`、结束码、无数据。
- [ ] **Step 6** `Mc1eEndCode.Classify(byte)`：`00` 成功；`5B` → Protocol（附异常码，由调用方拼）；`10`/`11`/`18`/`20` 等手册确认码给出分类；未知码 `Protocol` 且保留两位十六进制。
- [ ] **Step 7** `McDialect` 增 `Frame`；`Table` 加 `(MitsubishiA1e, new(Mc1eProfiles.Melsec, Binary, A1E))`；`ToProtocol(profile, encoding)` 只匹配 3E；新增 `ToProtocol(dialect)`。
- [ ] **Step 8** 构建退出 0。

## 任务 2：驱动接线（方言 → codec，上限与收帧）

**Files:**
- Modify: `dotnet/src/Uic.Driver.Mitsubishi/MitsubishiBasics.cs`
- Modify: `dotnet/src/Uic.Driver.Mitsubishi/MitsubishiFactory.cs`
- Modify: `dotnet/src/Uic.Driver.Mitsubishi/MitsubishiDaq.cs`
- Modify: `dotnet/src/Uic.Host/Program.cs`

- [ ] **Step 1** `MitsubishiBasics` 增 `Frame`；`From` 解析出 `Frame` 并按帧代际校验标签：1E 下 `networkNo`/`ioNo`/`stationNo` 出现即 `Unsupported`（消息点名「1E 只有 pcNo 与 monitorTimer」）。
- [ ] **Step 2** `Codec()`：`Frame == A1E ? Mc1eCodec.Instance : McCodecs.For(Encoding)`。
- [ ] **Step 3** `MitsubishiFactory` 增 `(McProfile, McEncoding, McFrameKind)` 构造，`Protocol` 走 `ToProtocol(dialect)`。
- [ ] **Step 4** `MitsubishiDaq`：单点上限、窗口上限改问 `_codec`；`RoundTripAsync(request, expectedDataBytes, token)`；错误消息 `MC 3E` → `{Protocol}`。
- [ ] **Step 5** `Program.cs` 注册 1E 工厂；`ContractTests` 协议数 20 → 21、名单加 `mitsubishi-a1e`。
- [ ] **Step 6** 构建退出 0。

## 任务 3：内置从站 1E

**Files:**
- Modify: `dotnet/src/Uic.Sim.Mitsubishi/McSlave.cs`

- [ ] **Step 1** `McSlaveModel` 的内存区键 `byte` → `ushort`（3E 调用点按隐式转换继续工作）。
- [ ] **Step 2** `McSlaveHandler.Handle1e`：解析 4 字节站头 + 8 字节软元件区 + 写数据；按 1E 码表反查；语义判定复用 `Execute`；响应 `sub|0x80` + 1 字节结束码 + 数据（`5B` 时补 1 字节异常码）。
- [ ] **Step 3** `McTcpSlaveServer` 增 1E 模式：先读 12 字节定长头，再按命令算写数据长度（`02H` → `⌈n/2⌉`、`03H` → `2n`）。
- [ ] **Step 4** 构建退出 0。

## 任务 4：黄金帧 + 回环 + 契约用例

**Files:**
- Add: `dotnet/tests/Uic.Tests/Mitsubishi/Mc1eCodecTests.cs`
- Add: `dotnet/tests/Uic.Tests/Mitsubishi/Mc1eLoopbackTests.cs`
- Modify: `dotnet/tests/Uic.Tests/Program.cs`

- [ ] **Step 1（红）** 写 §4 的 10 条黄金帧/表用例：帧字节全部取自手册 p.398/404/406/408/409，不写「编码一次再解码一次」的自洽断言。
- [ ] **Step 2** 写 5 条回环用例：读写、字内位读改写、256 切窗、超限拒绝、标签拒绝。
- [ ] **Step 3** 逐条扰动：改坏一个字节/一个上限/一处标签校验 → 只跑该 filter 确认 FAIL → 还原。
- [ ] **Step 4** `--filter a1e/` 全绿；`--filter mc/` 全绿（既有 3E 行为不变）。

## 任务 5：文档同步 + 全量基线

**Files:**
- Modify: `dotnet/docs/protocol-status.md`（协议数 21、1E 行从 ❌ 改 ✅）
- Modify: `dotnet/docs/configuration.md`（1E 通道/标签示例）
- Modify: `dotnet/docs/plc-vendor-gap-assessment.md`（页级/厂商级计数重算）
- Modify: `dotnet/docs/snet-integration-assessment.md`
- Modify: `dotnet/docs/requirements-traceability.md`（FR-COL-01/02 补用例）
- Modify: `dotnet/docs/testing.md`（新基线 + 扰动记录 + 子项目计数）
- Modify: `dotnet/docs/implementation-notes.md`（1E 的「无长度字段」坑）

- [ ] **Step 1** 按实测重算所有统计口径，不手填。
- [ ] **Step 2** 全量：无 `--opcua` 与 `--opcua` 各跑一次，记录 passed/failed/skipped 与耗时。
- [ ] **Step 3** 构建退出 0、工作区干净、一次中文提交。
