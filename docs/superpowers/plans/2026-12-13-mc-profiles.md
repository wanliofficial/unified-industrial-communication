# P1 第二步：MC 软元件表 profile 化实现计划（基恩士 / 松下 MC）

> **For agentic workers:** REQUIRED SUB-SKILL: 用 superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务执行。步骤用 `- [ ]` 复选框跟踪。

**Goal:** 把 MC 3E 的软元件表从一张写死的三菱全集中拆成可按协议选择的 profile，新增 `keyence-mc-3e` / `keyence-mc-3e-ascii` / `panasonic-mc-3e` 三个协议；三菱二进制/ASCII 行为不变。

**Architecture:** 帧层与编码层（`IMcCodec` + `McBinaryCodec`/`McAsciiCodec`）已就绪且 profile 无关；本计划只加「名字 → 设备码」的查表层（`McProfile`）与位寻址换算（`McBitAddressing.Absolute/WordBit`），驱动按 profile 解析地址。内置从站按设备码存内存，零改动。

**Tech Stack:** .NET 10（`net10.0`）、C# latest；不引 Snet NuGet；复用 `Uic.Domain`/`Uic.Driver`/`Uic.Snet.Core`/`Uic.Snet.Model`/`Uic.Transport`。

**Spec:** `docs/superpowers/specs/2026-12-13-mc-profiles-design.md`。

---

## 0. 环境与命令（每次前置）

```bash
export DOTNET_ROOT="$HOME/.dotnet"
export PATH="$HOME/.dotnet:$PATH"
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

- 构建（增量 ~50 s；首次更久）：`dotnet build tests/Uic.Tests/Uic.Tests.csproj -c Release /m:1 -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false -v q`，**必须看退出码**。
- 测试：`./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests [--filter <子串>] [--opcua] [--list]`（必须先导出 `DOTNET_ROOT`）。
- 每任务结束：构建退出 0 + 相关用例绿 + 新增断言做过扰动 + 一次 commit（中文 message，`git commit -F <文件>`）。
- **不 push**；不改引擎/缓存/北向/UI。

**当前基线（P1 第一步后，HEAD `91367b0`）：** 无 `--opcua` 849 passed / 5 skipped；`--opcua` 854 passed。本计划完成后按实际重算并改写 `testing.md`。

**已知偶发**：`contract/*`（Kestrel 端口争用）、`iec104/driver_probe_reads_snapshot` 偶发 FAIL，单跑即绿；不要为此回滚。

---

## 1. 文件结构（先锁边界）

```
dotnet/src/Uic.Codec.Mitsubishi/
  McAddress.cs           # 改：McDeviceInfo 保留，McAddress 表迁到 McProfiles（保留兼容入口）
  McProfile.cs           # 新：McProfile / McBitAddressing / McProfiles / 绝对位换算
  McProtocols.cs         # 新：McDialect（profile+encoding）与协议名解析
  IMcCodec.cs            # 改：ToProtocol/FromProtocol 挪到 McProtocols（保留转发）
  McConstants.cs         # 不改
dotnet/src/Uic.Driver.Mitsubishi/
  MitsubishiBasics.cs    # 改：Profile + Protocol 由 dialect 得到
  MitsubishiFactory.cs   # 改：(McProfile, McEncoding) 构造
  MitsubishiDaq.cs       # 改：ResolveDevice / Classify / 窗口 / 探活点随 profile
dotnet/src/Uic.Driver/
  AddressText.cs         # 最小改：位号接受 0x/h
tests/Uic.Tests/
  AddressTextTests.cs    # 加 2 条
  Mitsubishi/McProfileTests.cs   # 新：表 + 协议解析 + 绝对位换算 + 黄金帧
  Mitsubishi/McLoopbackTests.cs  # 加基恩士/松下回环 5 条
  ContractTests.cs       # 协议数 17 → 20
src/Uic.Host/Program.cs  # 注册 5 个 MC 协议
```

**不改**：`Uic.Codec.Mitsubishi/McSlave*`（在 `Uic.Sim.Mitsubishi`）、`Uic.Sim.Mitsubishi`、`Uic.Engine`、`Uic.Northbound`、`Uic.Config`、`Uic.Runtime`、UI。

---

## 2. 依赖顺序

```
任务1 AddressText 位号十六进制（共享层，独立可测）
  └─ 任务2 McProfile + McProtocols（纯查表/解析，无驱动）
        └─ 任务3 驱动接线 + 绝对值换算 + 注册（17→20）
              └─ 任务4 回环（基恩士 二进制/ASCII、松下 字/位）
                    └─ 任务5 文档同步 + 基线重算
```

任务 2 结束即可编译（profile 未被驱动使用）；任务 3 才让新协议真正可连；任务 4 钉住「表 → 代码 → 回包」整条链。

---

## 任务 1：`AddressText` 位号接受 `0x`/`h`

**Files:**
- Modify: `src/Uic.Driver/AddressText.cs`
- Test: `tests/Uic.Tests/AddressTextTests.cs`

- [ ] 1.1 把位号解析从 `int.TryParse(bitText)` 改为与偏移同一套 `TryParseNumber`（提取 `TryParseOffset` 的十进制/`0x`/`h` 分支为私有 `TryParseInteger`，偏移与位号共用），保留 `0..15` 范围检查。
- [ ] 1.2 错误消息补上位的合法写法：`bit 'A' in 'R:10.A' must be 0..15 in decimal, 0x-hex (0x0A), or h-suffixed hex (Ah)`。
- [ ] 1.3 测试 `address/hex_bit_variants`：`D:100.3`、`D:100.0x3`、`D:100.3h`、`R:10.0xA` 全部解析为 bit=3/10；`AddressText.Format` 仍输出十进制 `D:100.3`。
- [ ] 1.4 测试 `address/hex_bit_rejects_bad`：`.A`（裸写）、`.0x10`、`.16`、`.0xZZ` 均报 `ErrorKind.Address`，消息含 `0x`。
- [ ] 1.5 **扰动**：把位号解析改回 `int.TryParse` → 两条新用例 FAIL；还原。
- [ ] 1.6 构建退出 0；`--filter address/` 全绿。commit：`feat(driver): addressName 位号接受 0x/h 写法`。

## 任务 2：`McProfile` / `McProfiles` / `McProtocols`

**Files:**
- Create: `src/Uic.Codec.Mitsubishi/McProfile.cs`、`src/Uic.Codec.Mitsubishi/McProtocols.cs`
- Modify: `src/Uic.Codec.Mitsubishi/McAddress.cs`
- Test: `tests/Uic.Tests/Mitsubishi/McProfileTests.cs`（新文件，记得在 `tests/Uic.Tests/Program.cs` 注册）

- [ ] 2.1 `McBitAddressing { Absolute = 0, WordBit = 1 }`。
- [ ] 2.2 `McProfile`：`Name`、`BitAddressing`、`Devices`（`IReadOnlyDictionary<string, McDeviceInfo>`，键为大写名）、`TryResolve`、`SupportedDeviceNames`、`FirstWordDevice`（探活用）。构造时把名字统一大写、重复名抛 `InvalidOperationException`（表写错的编码期问题，不是运行期）。
- [ ] 2.3 `McProfiles.Melsec`：现有 23 项 + `TC(0xC0)` / `CC(0xC3)`；`McAddress` 改为转发 `McProfiles.Melsec`（保持 `McAddress.TryResolve/SupportedDeviceNames` 兼容签名，避免改既有调用点）。
- [ ] 2.4 `McProfiles.Keyence`：字 `D A8 / SD A9 / R AF / TN C2 / CN C5 / ZR B0 / W B4`；位 `X 9C / Y 9D / B A0 / M 90 / L 92 / SM 91 / TS C1 / TC C0 / CS C4 / CC C3`。`Absolute`。
- [ ] 2.5 `McProfiles.Panasonic`：字 `DT A8 / LD B4 / TN C2 / CN C5 / SD A9`；位 `X 9C / Y 9D / L 92 / R 90 / TS C1 / CS C4 / SM 91`。`WordBit`。
- [ ] 2.6 `McProtocols`：
  - `McDialect(McProfile Profile, McEncoding Encoding)`，`Protocol` 由上表反查；
  - `Resolve(string? protocol)`：`null`/空 → `(Melsec, Binary)`；5 个 id 精确匹配；其余抛 `DriverException(Unsupported, protocol, "open", ...)` 并列出合法 id；
  - `Names` 列出 5 个 id（注册顺序固定，测试用）。
  - `McCodecs.FromProtocol/ToProtocol` 保留并转调 `McProtocols`（既有用例 `mc/ascii_codec_registry` 不破）。
- [ ] 2.7 `McProfile.AbsoluteBit(int offset, int bit)`：`Absolute` → `offset`（并要求 `bit == -1`）；`WordBit` → `offset * 16 + bit`（`bit` 必须 0..15）；越界 `> 0xFFFFFF` 抛 `DriverException(Address)`。
- [ ] 2.8 测试 `mc/profile_resolves_five_protocols`：5 组 `(id, profile.Name, encoding, Protocol 回环)`；`modbus-tcp` 报 `Unsupported` 且消息含合法 id 列表；`Resolve(null)` = 三菱二进制。
- [ ] 2.9 测试 `mc/keyence_device_table`：17 项逐项断言 `Code/IsBit`；`Z`/`F`/`V`/`S`/`SB`/`DX`/`DY` 被拒，错误消息含 `keyence`（由驱动侧拼）与支持集合。
- [ ] 2.10 测试 `mc/panasonic_device_table`：12 项逐项；`D`/`M`/`WR` 被拒；`R` = `0x90`（不是 `0xAF`）。
- [ ] 2.11 测试 `mc/panasonic_word_bit_maps_to_absolute`：`R:10.0xA` → 170、`X:0.0` → 0、`R:0.15` → 15、`R:10.16`（越界位）/ `R:0x10000.0`（超 3 字节）被拒。
- [ ] 2.12 **扰动**：`WordBit` 换算去掉 `*16` → 2.11 FAIL；`Keyence` 表加入 `Z` → 2.9 的拒绝断言 FAIL；`Panasonic.R` 改 `0xAF` → 2.10 FAIL；`Resolve` 把 keyence 映射成 Melsec → 2.9 FAIL。逐项还原。
- [ ] 2.13 构建退出 0；`--filter mc/` 全绿。commit：`feat(mitsubishi): MC 软元件表 profile 化（三菱/基恩士/松下）`。

## 任务 3：驱动接线 + 绝对值换算 + 注册（17 → 20）

**Files:**
- Modify: `src/Uic.Driver.Mitsubishi/{MitsubishiBasics,MitsubishiFactory,MitsubishiDaq}.cs`
- Modify: `src/Uic.Host/Program.cs`
- Test: `tests/Uic.Tests/Mitsubishi/McProfileTests.cs`、`tests/Uic.Tests/ContractTests.cs`

- [ ] 3.1 `MitsubishiBasics`：`Profile` 属性；`From` 用 `McProtocols.Resolve(channel.Protocol)`；`Protocol` 由 dialect 带出（三菱两个 id 与现状一致）；`ResolveEncoding` 删除（逻辑并入 `McProtocols`）。
- [ ] 3.2 `MitsubishiFactory`：字段 `(McProfile, McEncoding)`；`MitsubishiFactory()` = `(McProfiles.Melsec, Binary)`；`Protocol => McProtocols.ToProtocol(profile, encoding)`。
- [ ] 3.3 `MitsubishiDaq`：
  - `_basics.Profile` 存字段；`ResolveDevice` 走 `_profile.TryResolve`，错误消息 `unsupported device 'Z' for keyence MC; supported: ...`；
  - `Classify` 的分支表见 spec §3.5；`WordBit` 位区 bool 必须 `.bit`，折绝对位；非 bool 报 `DataTypeError`；
  - `BuildWindows`/`AppendWindows`/`ReadWindowAsync` 用绝对位号（`point.Address` 的 offset 与 bit 先折一次，避免三处各折）；
  - 写路径（位写、字 `.bit` 读改写）用同一折算；
  - `ProbeAsync` 读 `_profile.FirstWordDevice` 的 `0`（Melsec `D`、Keyence `D`、Panasonic `DT`）。
- [ ] 3.4 `Program.CreateDaqs` 注册 5 个工厂（顺序：Melsec Binary/Ascii、Keyence Binary/Ascii、Panasonic Binary）。
- [ ] 3.5 `ContractTests.DriversExposeRegisteredProtocols`：17 → 20，存在性加 3 个 id。
- [ ] 3.6 测试 `mc/panasonic_bit_request_frame`（黄金帧）：`R:10.13` 单点读 → 二进制请求 `500000FFFF03000C00100001040100AD0000900100`（起点 `0x0000AD`=173、码 `0x90`、点数 1、子命令位）；ASCII 对照 `500000FF03FF0000180010040100010000AD900001`。
- [ ] 3.7 测试 `mc/keyence_frames_are_identical_to_mitsubishi`：`D:100` 在 Melsec/Keyence 下组帧逐字节相同（证明帧层同源、只有表不同）。
- [ ] 3.8 测试 `mc/panasonic_rejects_word_read_of_bit_region`：`R:100` + UInt16 → `DataTypeError`，消息含「bit region」与 `.bit` 写法。
- [ ] 3.9 **扰动**：`ProbeAsync` 仍写死 `D` → `mc/panasonic_*` 回环（任务 4）与探活断言 FAIL（先在 3.6 用探活点断言：`_profile.FirstWordDevice.Name == "DT"`）；`Classify` 放行 `WordBit` 非 bool → 3.8 FAIL；窗口不折绝对位（用 offset）→ 3.6 FAIL。还原。
- [ ] 3.10 构建退出 0；`--filter mc/` 与 `--filter contract/drivers` 全绿。commit：`feat(mitsubishi): 按 profile 解析软元件并注册基恩士/松下 MC`。

## 任务 4：回环（基恩士 二进制/ASCII、松下 字/位）

**Files:**
- Test: `tests/Uic.Tests/Mitsubishi/McLoopbackTests.cs`

- [ ] 4.1 `Setup` 增 `McProfile`/protocol 参数（现有 ASCII 用例继续用三菱 ASCII）。
- [ ] 4.2 `mc/keyence_binary_read_write`：`D:100` 读（`0x1234`）、`M:10` 写 true；断言从站 `WordAt(0xA8,100)` 与 `BitAt(0x90,10)`；再读回。
- [ ] 4.3 `mc/keyence_ascii_read_write`：同点位走 ASCII 口（`McEncoding.Ascii` + keyence id），证明「表 × 编码」两维独立。
- [ ] 4.4 `mc/panasonic_reads_dt_and_r_bits`：`DT:100` 字 + `R:10.10` 位同时读；`R:10.10` 对应从站绝对位 170（`BitAt(0x90, 170)`），字值来自 `0xA8`。
- [ ] 4.5 `mc/panasonic_writes_relay_bit`：写 `R:10.10` 只翻绝对 170，相邻 169/171 不变。
- [ ] 4.6 `mc/panasonic_bit_region_word_rejected`：`R:100` + UInt16 → 回环里也是 `DataTypeError`（不是 Exception/超时）。
- [ ] 4.7 **扰动**：折算少 `*16` → 4.4/4.5 FAIL；`R` 码改 `0xAF` → 4.4 FAIL（从站读不到）；写路径用 offset 而非绝对位 → 4.5 FAIL。还原。
- [ ] 4.8 构建退出 0；`--filter mc/` 全绿。commit：`test(mitsubishi): 基恩士/松下 MC 主站↔从站回环`。

## 任务 5：文档同步 + 基线重算

**Files:**
- Modify: `dotnet/docs/{protocol-status,configuration,testing,snet-integration-assessment,plc-vendor-gap-assessment,requirements-traceability,implementation-notes}.md`

- [ ] 5.1 全量实测两轮（无 `--opcua`、`--opcua`），记数字与耗时；偶发 FAIL 单跑复核。
- [ ] 5.2 `protocol-status.md` §2.5：标题「MC 3E 族（三菱 / 基恩士 / 松下）」；能力表加「软元件表」行（三张表的名字集合）；证据补新用例；不支持项按厂商分列（含松下只二进制、KV 型号门槛）。
- [ ] 5.3 `configuration.md`：`protocol` 清单 17 → 20；三菱小节后加「基恩士 MC」「松下 MC」两小节（地址表、`R10.A` ↔ `R:10.0xA` 对照、只二进制、sim 单口可接三家）。
- [ ] 5.4 `plc-vendor-gap-assessment.md`：页级 8✅/10◐ → 11✅/7◐（Keyence MC Binary/ASCII、Panasonic MC），A 档 9 → 6、小计 43 → 40；§2.1 厂商行、§2.2 页级、§3.1、§3.6、§4、§5、§7 同步。
- [ ] 5.5 `snet-integration-assessment.md`：17 → 20（三处），§2 表加 2 行（keyence ascii 可与 binary 合并说明），§3.4 日系行改写。
- [ ] 5.6 `requirements-traceability.md` FR-COL-13：扩为「MC 3E 族（三菱/基恩士/松下）」，补 3 个协议名与用例证据。
- [ ] 5.7 `testing.md`：新基线块（本轮 +14 条）+ 用例/扰动说明；`implementation-notes.md` MC bullet 补「表是 profile、位寻址两种形态」。
- [ ] 5.8 交叉引用检查：`grep -rn "17 个协议\|17 个（" dotnet/docs` 应为 0（除历史段落）。
- [ ] 5.9 commit：`docs(mc): 对齐 MC profile 化实现，刷新协议现状/配置/缺口/追溯/测试`。

---

## 3. 收尾核对

- [ ] 构建退出码 0（允许既有的 `ContractTests.cs` CS8604 警告）。
- [ ] `mc/` 组全绿；`contract/drivers_expose_registered_protocols` 绿（20）。
- [ ] 每条新增断言至少一次「改坏 → 相关用例 FAIL → 还原」记录。
- [ ] 三菱既有 `mc/*`（含 ASCII 15 条）无回归。
- [ ] 工作区干净，未 push。