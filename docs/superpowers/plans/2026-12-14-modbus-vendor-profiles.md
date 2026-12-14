# P0 后续：Modbus 厂商地址映射实现计划（台达 / 汇川 / 信捷 / 麦格米特）

> **For agentic workers:** REQUIRED SUB-SKILL: 用 superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务执行。步骤用 `- [ ]` 复选框跟踪。

**Goal:** 把「软元件名 → Modbus 区域 + 偏移」做成设备标签 `profile` + 驱动内一张表，让 `D100`/`M100`/`X10`/`MW100` 在对应厂商设备上直接可读写；帧层、功能码、窗口合并、异常码分类零改动，协议数仍 20。

**Architecture:** 新增 `ModbusProfile`（8 档）与 `ModbusAddress`（文法 + 表）。`ModbusBasics.From` 从 `device.Label("profile")` 取档位（参与单例键）；`ModbusDaq` 只在「收集点位」与「写点位」两处把厂商文本归一化成 `area:offset[.bit]` 回填 `AddressName`，其余路径（`BuildWindows`/`ModbusCodec`/分帧）一行不改。

**Tech Stack:** .NET 10（`net10.0`）、C# latest；不引第三方协议库；复用 `Uic.Domain`/`Uic.Driver`/`Uic.Snet.*`/`Uic.Transport`/内置 Modbus 从站（`Uic.Sim.Modbus`）。

**Spec:** `docs/superpowers/specs/2026-12-14-modbus-vendor-profiles-design.md`。

---

## 0. 环境与命令（每次前置）

```bash
export DOTNET_ROOT="$HOME/.dotnet"
export PATH="$HOME/.dotnet:$PATH"
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

- 构建（增量 ~30–60 s）：`dotnet build tests/Uic.Tests/Uic.Tests.csproj -c Release /m:1 -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false -v q`，**必须看退出码**。
- 测试：`./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests [--filter <子串>] [--opcua] [--list]`（必须先导出 `DOTNET_ROOT`）。
- 每任务结束：构建退出 0 + 相关用例绿 + 新增断言做过扰动 + 一次 commit（中文 message，`git commit -F <文件>`）。
- **不 push**；不改引擎/缓存/北向/UI。

**当前基线（MC profile 化后，HEAD `1f80844`）：** 无 `--opcua` **862 passed / 0 failed / 5 skipped**；`--opcua` **867 / 0 / 0**。本计划新增 20 条用例，完成后按实际重算并改写 `testing.md`。

**已知偶发**：`contract/*`（Kestrel 端口争用）、`iec104/driver_probe_reads_snapshot` 偶发 FAIL，单跑即绿；不要为此回滚。

**写断言注意**：`0x1234d` 是十六进制字面量（74573），十进制常量一律加 `d` 后缀（`4196d`）。

---

## 1. 文件结构（先锁边界）

```
dotnet/src/Uic.Driver.Modbus/
  ModbusProfile.cs        # 新：ModbusProfile / ModbusProfiles / ModbusArea / ModbusSpace / ModbusSegment + 8 张表
  ModbusAddress.cs        # 新：厂商文法 → PointAddress（TryResolve）
  ModbusBasics.cs         # 改：Profile 属性 + From 读设备标签
  ModbusDaq.cs            # 改：CollectPoints / ReadAsync / WriteAsync 三处归一化
tests/Uic.Tests/Modbus/
  ModbusProfileTests.cs         # 新：表 + 文法 + 拒绝（15 条）
  ModbusProfileLoopbackTests.cs # 新：内置从站回环（5 条）
  Program.cs（tests 根）        # 改：注册两个新测试类
```

**不改**：`Uic.Codec.Modbus/*`（功能码/组帧/解码）、`ModbusFraming.cs`、`Uic.Sim.Modbus/*`（从站按「区域+偏移」存内存）、`Uic.Driver/AddressText.cs`、`Uic.Host/Program.cs`（协议数 20 不变）、`ContractTests`。

---

## 2. 依赖顺序

```
任务1 表 + 文法（纯函数，无驱动）
  └─ 任务2 ModbusBasics.Profile（设备标签 → 档位，单例键）
        └─ 任务3 ModbusDaq 归一化 + 回环（名字 → 帧 → 回包整条链）
              └─ 任务4 文档同步 + 全量基线
```

任务 1 结束即可编译（表还没人用）；任务 2 让 profile 进配置；任务 3 才让 `D100` 真正上线；任务 4 收口统计与基线。

---

## 任务 1：`ModbusProfile` 档位 + 八张表 + 地址文法

**Files:**
- Add: `src/Uic.Driver.Modbus/ModbusProfile.cs`
- Add: `src/Uic.Driver.Modbus/ModbusAddress.cs`
- Add: `tests/Uic.Tests/Modbus/ModbusProfileTests.cs`
- Modify: `tests/Uic.Tests/Program.cs`（`ModbusProfileTests.Register(tests)`）

**接口**

```csharp
public enum ModbusProfile { None, DeltaDvp, DeltaAs300, XinjeXc, XinjeXd, InovanceH3u, InovanceH5u, InovanceAm, MegmeetMc }

public enum ModbusSpaceKind { Coil, Discrete, Holding, Input }
public enum ModbusRadix { Decimal, Octal }
public enum ModbusBitAddressing { Absolute, WordBit }

public readonly record struct ModbusSegment(int Start, int Base, int Count);

public sealed record ModbusSpace(ModbusSpaceKind Kind, int Base, int Count, IReadOnlyList<ModbusSegment>? Segments = null);

public sealed record ModbusArea(
    string Name,
    ModbusRadix Radix,
    ModbusSpace? Bits,
    ModbusSpace? Words,
    ModbusBitAddressing BitAddressing = ModbusBitAddressing.Absolute);

public static class ModbusProfiles
{
    public static IReadOnlyList<string> Names { get; }        // 8 个标签，按序
    public static ModbusProfile Parse(string? label);         // 空 → None；未知 → Unsupported（列出 Names）
    public static ModbusProfileTable Of(ModbusProfile profile); // 名字 → 区域字典（大写键）
}

public sealed class ModbusProfileTable
{
    public required string Name { get; init; }
    public required IReadOnlyDictionary<string, ModbusArea> Areas { get; init; }
    public bool TryGet(string area, out ModbusArea spec);
    public IReadOnlyList<string> SupportedNames { get; }      // 排序后，错误消息用
}

public static class ModbusAddress
{
    /// <summary>厂商文本 → 结构化地址。profile=None 时直接 AddressText.Parse。</summary>
    public static bool TryResolve(ModbusProfile profile, string? addressName, DataType dataType,
        out PointAddress? address, out string? error);

    /// <summary>厂商文本 → 标准文本（area:offset[.bit]）；失败返回 false。</summary>
    public static bool TryNormalize(ModbusProfile profile, string? addressName, DataType dataType,
        out string? normalized, out string? error);
}
```

**实现要点**

- 每档 profile 一个 `static readonly ModbusProfileTable`；用 `Dictionary<string, ModbusArea>(StringComparer.OrdinalIgnoreCase)`，`SupportedNames` 升序。
- 分段用 `ModbusSegment(Start, Base, Count)`：`offset = segment.Base + (n - segment.Start)`；`Start/Base/Count` 三段必须首尾相接（写一条内部断言或表级用例）。
- 八进制区：编号字符串逐字符校验 `0..7`，否则 `error = "'X8' is not a valid octal address"`；再用 `Convert.ToInt32(text, 8)`。
- 文法：`^([A-Za-z]+)([0-9]+)(?:\.([0-9]+))?$`；先 `Trim()`，含 `:` → `AddressText.TryParse` 原样返回（`Kind` 可能是 `Register`/`File`/`Symbol`/`Object`）；含 `;` 或 `=` → 明确拒绝「本驱动不支持逐点地址段」。
- 分叉（严格照 Spec §3.2）：
  - 有位号 + Bool → `Bits` 必须存在且非 `WordBit`；`PointAddress.Register(Kind, offset, bit)`；
  - 有位号 + 非 Bool → 拒绝；
  - 无位号 + Bool → `Bits` 必须存在；`Absolute` → bit=-1；`WordBit` → 拒绝；
  - 无位号 + 非 Bool → `Words` 必须存在；
  - 物理偏移 `> 0xFFFF` → 拒绝。
- 表内容逐字节照 Spec §3.3；`WordBit` 区（AS300 `X`/`Y`、AM `QX`/`IX`/`MX`）的位号 = `word*16+bit`（AM `QX`/`IX` 是 `byte*8+bit`，`MX` 是 `byte/2` 寄存器 + `(byte%2)*8+bit`，`MB` 要求偶数）。

**表级用例（15 条，全部只测纯函数）**

| 用例 | 断言（节选） |
|---|---|
| `modbus-profile/profile_names` | 8 个标签 ↔ 枚举；`""`/`null` → None；`"Delta-DVP"` 大小写不敏感；`"delta"` → Unsupported 且消息含 8 个名字 |
| `modbus-profile/delta_dvp_table` | `D100→holding:4196`、`D4095→holding:8191`、`D4096→holding:36864`、`M0→coil:2048`、`M1536→coil:45056`、`S0→coil:0`、`X10→discrete:1032`、`Y10→coil:1288`、`T0` Bool→`coil:1536`、`T0` Int16→`holding:1536`、`C0` Int16→`holding:3584` |
| `modbus-profile/delta_dvp_word_bit` | `D100.3` + Bool → `holding:4196.3`；`D100.3` + Int16 → 拒绝；`D100.16` → 拒绝 |
| `modbus-profile/delta_as300_table` | `D100→holding:100`、`M0→coil:0`、`SM0→coil:16384`、`S0→coil:20480`、`X1` UInt16→`input:32769`、`X1.3` Bool→`discrete:24595`、`Y1.3→coil:40979`、`Y1` UInt16→`holding:40961`、`SR0→holding:49152`、`T0` Int16→`holding:57344`、`C0` Int16→`holding:61440`、`E0→holding:65024` |
| `modbus-profile/delta_as300_word_bit_requires_type` | `X1` + Bool → 拒绝（必须写数值类型）；`X1.3` + Int16 → 拒绝 |
| `modbus-profile/xinje_xc_table` | `D100→holding:100`、`D7999→holding:7999`、`D8000→holding:16384`、`M8000→coil:24576`、`X10→discrete:16392`、`Y10→coil:18440`、`S0→coil:20480`、`T0` Int16→`holding:25600`、`C0` Int16→`holding:27648` |
| `modbus-profile/xinje_xd_table` | `D0→holding:0`、`M0→coil:0`、`X10→discrete:20488`、`Y10→coil:24584`、`S0→coil:28672`、`SM0→coil:36864`、`T0` Bool→`coil:40960` |
| `modbus-profile/xinje_xd_rejects` | `D20480` 拒绝（内部命令区）；`T0` Int16 拒绝（当前值基址未确认）；`TD0`/`CD0` 拒绝 |
| `modbus-profile/inovance_h3u_table` | `D100→holding:100`、`R100→holding:12388`、`M100→coil:100`、`SM0→coil:9216`、`S0→coil:57344`、`X10→coil:63496`、`Y10→coil:64520`、`TB0→coil:61440`、`TW0→holding:61440`、`CB0→coil:62464`、`CW0→holding:62464` |
| `modbus-profile/inovance_h5u_table` | `D0→holding:0`、`R0→holding:12288`、`B0→coil:12288`、`S0→coil:57344`、`X10→coil:63496`；`M0` 拒绝 |
| `modbus-profile/inovance_am_table` | `QX0.3→coil:3`、`IX0.3→discrete:3`、`MW100→holding:100`、`MD100→holding:200`、`MB100→holding:50`、`MX101.3→holding:50.11` |
| `modbus-profile/inovance_am_rejects` | `MB101` 奇数拒绝；`QX0.8` 越界拒绝；`SM0`/`SDL0` 拒绝 |
| `modbus-profile/megmeet_table` | `D0→holding:0`、`D12999→holding:12999`、`R0→holding:13000`、`M0→coil:2000`、`M2047→coil:4047` |
| `modbus-profile/megmeet_rejects` | `M2048` 拒绝（分段）；`X10`/`Y10`/`SM0`/`S0`/`T0`/`C0` 拒绝 |
| `modbus-profile/octal_and_unknown_area` | `X8`/`Y9` 拒绝（八进制）；`Z0` 拒绝且消息含 profile 名 + 支持集合；`M010` = 十进制 10 |

**独立扰动（每条改坏 → 只跑 `--filter modbus-profile/` 确认 FAIL → 还原）**

1. DVP `M` 基址 `0x0800` → `0x0000`；
2. DVP `D` 去掉 `D≥4096` 分段；
3. 八进制改十进制（`X10` 当 10）；
4. `T0` 不分叉（数值也走 `Bits`）；
5. AS300 `WordBit` 去掉 `*16`；
6. AM `MD` 去掉 `*2`；
7. 麦格米特 `M` 去掉 `+2000`；
8. 未知区静默按 `holding:0`。

**验证**：`dotnet build ...` 退出 0 → `Uic.Tests --filter modbus-profile/` 15 条绿 → 扰动 8 次。

**Commit：** `feat(modbus): 厂商地址表与 profile 文法（台达/汇川/信捷/麦格米特）`

---

## 任务 2：`ModbusBasics.Profile`（设备标签 → 档位）

**Files:**
- Modify: `src/Uic.Driver.Modbus/ModbusBasics.cs`
- Test: `tests/Uic.Tests/Modbus/ModbusProfileTests.cs`（+2 条）

**实现**

```csharp
public ModbusProfile Profile { get; init; } = ModbusProfile.None;

public static ModbusBasics From(Device device, Channel channel, ModbusLink link) => new()
{
    ...
    Profile = ModbusProfiles.Parse(device.Label("profile")),
};
```

- `Device.Label("profile")` 空 → `None`（既有行为不变）。
- 未知值 → `ModbusProfiles.Parse` 抛 `DriverException.Unsupported("modbus", "config", ...)`，消息列 8 个合法值；**不静默退回标准语法**（拼错一个字母就静默读错地址，比报错贵）。
- `Profile` 参与 `CoreUnify` 结构比较（公开属性自动进键）。

**用例**

| 用例 | 断言 |
|---|---|
| `modbus-profile/device_label_selects_profile` | `labels: {profile: delta-dvp}` → `From(...).Profile == DeltaDvp`；无标签 → `None`；`profile: ""` → `None` |
| `modbus-profile/unknown_profile_fails_fast` | `ModbusBasics.From` 对 `profile: delta` 抛 `DriverException`，`Kind == Unsupported`，消息含 `delta-dvp` 与 `megmeet-mc` |

**扰动**：`Profile = None` 写死 → 第 1 条 FAIL；`Parse` 对未知值返回 `None` → 第 2 条 FAIL。

**验证**：构建退出 0 → `--filter modbus-profile/` 17 条绿（15+2）→ 2 次扰动。

**Commit：** `feat(modbus): 设备标签 profile 进入 ModbusBasics 单例键`

---

## 任务 3：`ModbusDaq` 归一化 + 回环

**Files:**
- Modify: `src/Uic.Driver.Modbus/ModbusDaq.cs`
- Add: `tests/Uic.Tests/Modbus/ModbusProfileLoopbackTests.cs`
- Modify: `tests/Uic.Tests/Program.cs`（注册）

**实现**

```csharp
// CollectPoints 由 static 改实例方法
private (List<PointRef> Points, List<(string Id, string Error)> Failed) CollectPoints(SnetData.Address address)
{
    var points = new List<PointRef>(address.AddressArray.Count);
    var failed = new List<(string, string)>();

    foreach (var details in address.AddressArray)
    {
        if (details.AddressExtendParam is not PointRef point) continue;
        var id = details.AddressName ?? point.Id;
        var candidate = point with { Id = id };

        if (ModbusAddress.TryNormalize(_basics.Profile, candidate.AddressName, candidate.DataType,
                out var normalized, out var error))
            points.Add(candidate with { AddressName = normalized! });
        else
            failed.Add((id, error!));
    }

    return (points, failed);
}
```

- `ReadAsync`：先把 `Failed` 写成 `Bad(id, DataTypeError, error)`；`Points.Count == 0` 时直接返回成功 + 坏点（**不**返回链路失败，否则一个错地址会触发熔断）。
- `WriteAsync`：`write.Point with { Id = name, AddressName = normalized }`；归一化失败 → `Bad(name, DataTypeError, error)` 且 `continue`。
- `ModbusProfile.None` 时 `TryNormalize` 走 `AddressText.Parse` 原样返回：既有 `modbus-*`/`loopback/*` 行为逐字节不变（回归闸门）。

**回环用例（5 条，内置 `ModbusTcpSlaveServer`）**

| 用例 | 播种 / 断言 |
|---|---|
| `modbus-profile/delta_dvp_round_trip` | `SeedHolding(4196, 1234)`、`SeedDiscrete(1032, true)`、`SeedCoils(1288, true, false)`；`D100` 读 1234、`X10` 读 true、`Y10` 写后读回 |
| `modbus-profile/delta_dvp_bit_read` | `SeedHolding(4196, 0x0008)`；`D100.3` 读 true、`D100.2` 读 false（只取指定位） |
| `modbus-profile/delta_dvp_bit_write_rejected` | 写 `D100.3` 被拒绝（消息点名只支持线圈写），从站寄存器不变 |
| `modbus-profile/as300_x_y_words` | `SeedInput(32769, 7)`、`SeedDiscrete(24595, true)`、`SeedHolding(40961, 9)`；`X1` 读 7、`X1.3` 读 true、`Y1` 读 9 |
| `modbus-profile/bad_address_is_point_quality` | 同一 `ReadAsync` 里 `D100`（好）+ `Z0`（坏）：好点 Normal 且值对、坏点 `DataTypeError`、`Status == true`（整轮不失败） |
| `modbus-profile/am_md_mx_read` | `SeedHolding(200, 0x0001, 0x0002)`、`SeedHolding(50, 0x0800)`；`MD100` = 0x00010002、`MX101.3` = true |

**扰动**：`CollectPoints` 坏点改成 `throw` → `bad_address_is_point_quality` 失败；`TryNormalize` 结果不回填 `AddressName` → 5 条回环全失败；`WriteAsync` 不做归一化 → `as300_x_y_words` 失败。

**验证**：构建退出 0 → `--filter modbus-profile/` 22 条绿（17+5）→ 3 次扰动 → 再跑 `--filter loopback/` 20 条确认无回归。

**Commit：** `feat(modbus): 驱动收集/写入点位时归一化厂商地址`

---

## 任务 4：文档同步 + 全量基线

**Files:**（全部 `dotnet/docs/`）
- `protocol-status.md`：Modbus 小节加「厂商地址映射（profile）」；能力表补 8 档；写明「不新增协议 id」「未确认区拒绝」。
- `configuration.md`：Modbus 段加 `labels.profile` + 八张表（按厂商合并）。
- `plc-vendor-gap-assessment.md`：§3.5 改写为「已落地」；§4 E 档 4 页 ✅；§2 页级统计与 §5 顺序同步。
- `snet-integration-assessment.md`：Modbus 行补 profile 证据。
- `requirements-traceability.md`：FR-COL-01/02 补 profile 用例。
- `testing.md`：新基线 + 本组用例与扰动。
- `implementation-notes.md`：Modbus 一条补归一化落点。

**步骤**

1. 两轮全量实测：`Uic.Tests`（无参数）与 `Uic.Tests --opcua`，记录 passed/failed/skipped 与耗时；偶发 `contract/*`/`iec104` 单跑复核。
2. 按实测数字改写 `testing.md` 基线块与 `protocol-status.md`/`plc-vendor-gap-assessment.md` 的统计口径。
3. 确认工作区干净、`git log` 有本计划 4 个提交、**未 push**。

**Commit：** `docs(modbus): 对齐厂商地址映射实现，刷新协议现状/配置/缺口/追溯/测试`

---

## 3. 完成判据

- [ ] 8 个 profile 标签全部可解析；未知值在设备创建时失败。
- [ ] 八张表逐区有表级用例；未确认区有拒绝用例。
- [ ] `D100` / `X10` / `M100` / `T0` / `MW100` 在回环里读写正确。
- [ ] 坏地址落 `DataTypeError`，不拖垮整轮、不触发熔断。
- [ ] `profile` 缺省时 `modbus-*`/`loopback/*`/`serial/*` 全绿（零行为变化）。
- [ ] 协议数仍 20，`contract/drivers_expose_registered_protocols` 不变。
- [ ] 全量两轮 0 failed；文档统计与实测一致；工作区干净、未 push。
