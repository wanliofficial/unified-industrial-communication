# 实施计划：三菱 1C 帧格式 4（`mitsubishi-1c` 的 `frameFormat`）

> **For agentic workers:** REQUIRED SUB-SKILL: 用 superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务执行。步骤用 `- [ ]` 复选框跟踪。

**Goal:** 给已落地的 `mitsubishi-1c`（1C 帧 format 1）增加一个设备标签 `frameFormat`（`1`|`4`，默认 `1`），实现格式 4 的组帧与收帧。格式 4 = 格式 1 报文体 + 尾部 `CR LF`（`0DH 0AH`），报文体/软元件表/编号基数/位字打包/和校验范围全部不变。**协议数不变（22）**，不新增协议名。

**Architecture:** codec 层把 `Mc1cCodec` 从「无状态单例」改为「携带 `Format` 的按格式缓存实例」（`Mc1cCodec.For(format)`，`Instance` 保留格式 1）；`IMcCodec` 接口零改动。驱动层把 `frameFormat` 落进 `MitsubishiBasics.FrameFormat`（`StructuralEqualityComparer` 反射属性自动进单例键）。内置从站的 `Mc1cSlaveHandler.Handle`/`Mc1cStreamSlave` 增 `Mc1cFormat` 参数（默认格式 1），格式 4 只在测试的 pty 回环上用（`uic sim` 仍不提供 1C 从站）。

**Tech Stack:** .NET 10（`net10.0`）、C# latest；不引第三方协议库；复用 `Uic.Codec.Mitsubishi`/`MitsubishiBasics`/`Mc1cSlaveHandler`/`SerialByteStream`/`PtyPair`。

**Spec:** `docs/superpowers/specs/2026-12-15-mitsubishi-1c-format4-design.md`（帧口径出自 SH-080008-AB §4.2 p.32、§4.3 p.36–37、§17 p.344–369）。

---

## 0. 环境与命令（每次前置）

```bash
export DOTNET_ROOT="$HOME/.dotnet"
export PATH="$HOME/.dotnet:$PATH"
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

- 构建（全量 ~4–5 min）：`dotnet build tests/Uic.Tests/Uic.Tests.csproj -c Release /m:1 -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false -v q > "$TMPDIR/build.log" 2>&1; echo "EXIT=$?"`
- 测试：`./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests [--filter <x>] [--opcua] [--list]`
- 扰动脚本：`bash /tmp/opencode/perturb.sh <file> <filter>`（备份→改坏→跑 filter→还原→逐字节核对）。
- 每任务结束：构建退出 0 + 相关用例绿 + 新增断言做过扰动 + 一次 commit（中文 message，`git commit -F <文件>`）。

## 1. 文件结构（先锁边界）

| 文件 | 改动 | 任务 |
|---|---|---|
| `src/Uic.Codec.Mitsubishi/Mc1cConstants.cs` | 增 `enum Mc1cFormat`、`Cr`/`Lf`、`TrailerLength` | 1 |
| `src/Uic.Codec.Mitsubishi/Mc1cCodec.cs` | `Format` 字段、`For()`、`Build` 追加 `CR LF`、`ResponseBodyLength` +2、`GuardFrame` 按 trailer 定位 | 1 |
| `src/Uic.Driver.Mitsubishi/MitsubishiBasics.cs` | 增 `FrameFormat` 属性，`From` 读 `labels.frameFormat`，`Codec()` 返回 `For()` | 2 |
| `src/Uic.Sim.Mitsubishi/Mc1cSlave.cs` | `Handle`/`Mc1cStreamSlave` 增 `Mc1cFormat` 参数，组响应追加 `CR LF`、解析剥/校验 trailer | 3 |
| `tests/Uic.Tests/Mitsubishi/Mc1cCodecFormat4Tests.cs`（新） | `1c-f4/*` 黄金帧、回包三型、边界 | 4 |
| `tests/Uic.Tests/Mitsubishi/Mc1cFormat4LoopbackTests.cs`（新） | pty 主从回环（格式 4） | 4 |
| `tests/Uic.Tests/Program.cs` | 注册两个新测试类 | 4 |
| 7 份 `dotnet/docs/*.md` | 统计口径与 `frameFormat` 同步 | 5 |

**只读不改**：`IMcCodec`、`Mc1cAddress`、`Mc1cProfiles`、`Mc1cNumber`、`McSerialBusTable`、`MitsubishiFactory`、`McSlaveHandler.Execute`、`PtyPair`。

## 2. 依赖顺序

任务1 codec 层（常量 + `Format` + `For` + `Build`/`ResponseBodyLength`/`GuardFrame`）
  └─ 任务2 驱动接线（`FrameFormat` 属性 + 读标签 + codec 选择 + guard 3E/1E 拒收）
        └─ 任务3 内置从站（`Handle`/`Mc1cStreamSlave` 增 format 参数）
              └─ 任务4 用例（黄金帧 + 回包三型 + 边界 + 配置 + pty 回环）
                    └─ 任务5 文档同步 + 全量基线

任务 1 结束即可编译（codec 层自洽）；任务 2 让 `frameFormat` 生效；任务 3 让回环能验格式 4；任务 4 收测试；任务 5 收文档。

## 3. 任务

- [ ] **Step 1** 任务 1：codec 层（见 §4.1）
- [ ] **Step 2** 任务 2：驱动接线（见 §4.2）
- [ ] **Step 3** 任务 3：内置从站（见 §4.3）
- [ ] **Step 4** 任务 4：用例（见 §4.4）
- [ ] **Step 5** 任务 5：文档同步 + 全量基线（见 §4.5）

## 4. 任务详情

### 4.1 任务 1：codec 层（`Uic.Codec.Mitsubishi`）

1. `Mc1cConstants.cs` 增：
   - `public enum Mc1cFormat { Format1 = 1, Format4 = 4 }`；
   - `public const byte Cr = 0x0D; public const byte Lf = 0x0A;`；
   - `public static int TrailerLength(Mc1cFormat format) => format == Mc1cFormat.Format4 ? 2 : 0;`（用 `switch` 表达式，默认抛 `ArgumentOutOfRangeException`）。
2. `Mc1cCodec.cs`：
   - 增 `private Mc1cFormat _format;` 与 `public Mc1cFormat Format => _format;`；保留 `public static Mc1cCodec Instance { get; } = new(Mc1cFormat.Format1);`（改构造为私有带参）；新增 `public static Mc1cCodec For(Mc1cFormat format)` 用两个静态字段缓存格式 1/4 实例（或直接 `new`，规格未要求进程级缓存，二选一；倾向静态字段缓存避免每点新建）。`Instance` 复用格式 1 缓存。
   - `Build`：在追加和校验之后，`if (_format == Mc1cFormat.Format4) { bytes.Add(Cr); bytes.Add(Lf); }`。
   - `ResponseBodyLength`：格式 4 三型各 `+ Mc1cConstants.TrailerLength(_format)`（`ACK` → 6+trailer、`NAK` → 8+trailer、`STX` → `data.Length + 5 + trailer`）。**不**扫 `ETX`（读 1 字节头的既有口径）。
   - `GuardFrame`：算 `trailer = TrailerLength(_format)`；`STX` 分支的 `ETX` 索引 `frame.Length - 3 - trailer`、和校验子串 `frame[1..^（sum+trailer）]`；`ACK`/`NAK` 分支的索引同样按 trailer 偏移。`CR LF` 内容（`Cr`,`Lf`）必须匹配，否则 `ProtocolError`。`GuardEcho` 不变（只看 `frame[1..5]`）。
3. 新增 `Mc1cCodecFormat4Tests`（可先放任务 4 一起写，但 codec 单测只依赖 codec 层，本任务即可写黄金帧用例）。
4. 构建退出 0；`--filter 1c-f4` 相关绿（若用例在任务 4 才写，本任务先保 `1c/` 全绿无回归）。中文提交。

### 4.2 任务 2：驱动接线（`Uic.Driver.Mitsubishi`）

1. `MitsubishiBasics` 增 `public Mc1cFormat FrameFormat { get; init; } = Mc1cFormat.Format1;`（`using Uic.Codec.Mitsubishi;` 已有）。
2. `From`：
   - 构造 `basics` 时（1C 分支）`FrameFormat = ParseFrameFormat(device, protocol)`；
   - 新增 `ParseFrameFormat`：仅 `Frame == Mc1C` 读 `labels.frameFormat`（`McFrame`/`MitsubishiBasics` 可见 `Frame`），缺省 `Format1`；值只接受 `"1"`/`"4"`（字符串比较，允许前后空白？不 trim，保持严格），其余 `Unsupported` 并点名合法集 `{1,4}`；
   - 非 1C 且 `labels` 含 `frameFormat` → 拒绝（`Unsupported`，点名「`frameFormat` 仅对 `mitsubishi-1c` 有效」）。把这条并入 guard：`Mc1eLabels` 走 1E 时、3E 分支时各加一检查，或直接用 `ParseFrameFormat` 的 `Frame==Mc1C` 前提 + 一个「非 1C 出现该标签即拒」的独立判断。**注意 `From` 里 1E/3E 是否也调 `ParseFrameFormat`**——应统一：无论帧代际都先探测标签存在性，非 1C 且有标签即拒。
3. `Codec()`：`Mc1C => Mc1cCodec.For(FrameFormat)`（其余不变）。
4. 构建退出 0；`1c/`、`mc/` 全绿（格式 1 默认路径不变）。中文提交。

### 4.3 任务 3：内置从站（`Uic.Sim.Mitsubishi`）

1. `Mc1cSlaveHandler.Handle(McSlaveModel model, ReadOnlySpan<byte> request)` 增末参 `Mc1cFormat format = Mc1cFormat.Format1`。`TryTakeFrame` 长度公式 `+ trailer`；请求体尾部 `CR LF` 按 `format` 校验（格式 1 时 trailer=0，行为不变；格式 4 时剥 `CR LF` 后再按报文体算和校验/切字段）。
2. `Handle` 内构造响应 `response` 时：格式 4 在末尾追加 `Cr`,`Lf`（`STX` 含 `ETX` 之后、和校验之后、`CR LF` 之前——即和校验算完再 append `CR LF`）。
3. `Mc1cStreamSlave`：构造/属性增 `Mc1cFormat Format`，调 `Handle` 时传入；`TryTakeFrame` 长度 `+ trailer`。
4. 构建退出 0；`1c/`（格式 1 回环）全绿。中文提交。

### 4.4 任务 4：用例（`1c-f4/*`）

`Mc1cCodecFormat4Tests.cs`（codec 单测，直接用 `Mc1cCodec.For(Mc1cFormat.Format4)`）：

- `1c-f4/read_words_golden`：读 D100×3 请求 = 格式 1 黄金帧 + `0D0A`。
- `1c-f4/read_bits_golden`：读 M100×12 请求。
- `1c-f4/write_words_golden`：写 D100×2。
- `1c-f4/write_bits_golden`：写 M50×12。
- `1c-f4/read_timer_counter_golden`：读 TN10×2（`TN010` 三位编号）。
- `1c-f4/ack_length_is_7`：`ACK` 响应定长 7，末两字节 `0D 0A`。
- `1c-f4/nak_length_is_9`：`NAK` 响应定长 9，错误码位置在 `0D 0A` 之前。
- `1c-f4/stx_length_plus_two`：`STX` 响应按点数 `+2`，和校验不含 `CR LF`（用 `Sum` 子串比对格式 1 的和校验值相同）。
- `1c-f4/missing_cr_lf_is_protocol_error`：截断 `CR LF` → `ProtocolError`。
- `1c-f4/sum_check_excludes_cr_lf`：和校验值与格式 1 相同（同报文体）。
- `1c-f4/default_format_is_one`：无标签时 `Codec()` 返回格式 1（`Instance`）。
- `1c-f4/frame_format_four_in_3e_rejected`：3E 设备带 `frameFormat` → 创建期 `Unsupported`。
- `1c-f4/two_formats_distinct_sessions`：`frameFormat=1` 与 `=4` 的 `MitsubishiBasics` 单例键不等（`StructuralEqualityComparer`）。

`Mc1cFormat4LoopbackTests.cs`（pty 回环，`Mc1cStreamSlave` 传 `Format4`）：

- `1c-f4/pty_read_words`：格式 4 读字回环。
- `1c-f4/pty_write_read_back`：格式 4 写后读回。
- `1c-f4/pty_read_bit_dot`：格式 4 `.bit` 读-改-写。

`Program.cs` 注册两个新测试类。逐条扰动（改坏对应 codec/从站/驱动 → 只跑 `1c-f4` 确认 FAIL → 还原 → 逐字节核对）；`1c/`（格式 1）无回归。中文提交。

### 4.5 任务 5：文档同步 + 全量基线

| 文件 | 改动 |
|---|---|
| `configuration.md` | `mitsubishi-1c` 段加 `labels.frameFormat`（`1`|`4`，默认 1，模块侧设置，同口同格式），给示例 |
| `protocol-status.md` | §2.5 的 1C 段标「格式 1 / 格式 4（`frameFormat`）✅」，页统计 ◐5→4、✅16→17 |
| `testing.md` | 新增 `1c-f4/*` 用例行 |
| `implementation-notes.md` | 记「codec 按格式缓存实例、`frameFormat` 进单例键、黄金帧由格式 1 推导」 |
| `requirements-traceability.md` | FR-COL-13 追加格式 4 证据 |
| `plc-vendor-gap-assessment.md` | FX Links 页「格式 1/4」→ ✅，页统计 ◐5→4、✅16→17 |
| `snet-integration-assessment.md` | 若列了 1C 格式覆盖，同步格式 4 |

全量两轮基线：无 `--opcua` 948+/0/5，带 `--opcua` 953+/0/0（已知偶发 `contract/*`、`iec104/driver_probe_reads_snapshot` 单跑即绿）。协议数 `ContractTests` 仍 22。一次中文提交。

## 5. 验收清单

| 项 | 判据 |
|---|---|
| 构建 | `dotnet build` 退出码 0 |
| 新用例 | `--filter 1c-f4` 全绿，且每条新断言都做过扰动 |
| 回归 | `1c/`（格式 1）、`mc/`、`serial/` 全绿，全量两轮基线 |
| 协议数 | `ContractTests` 22、无新协议名 |
| 文档 | 7 份统计口径一致，无手填数字 |
| 提交 | 每任务一个中文 commit，spec/plan 各一个，未 push |
