# 实施计划：Siemens Fetch/Write（`siemens-fetch-write`）

> **For agentic workers:** REQUIRED SUB-SKILL: 用 superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务执行。步骤用 `- [ ]` 复选框跟踪。

**Goal:** 新增 `siemens-fetch-write`——16 字节定长头的 S5 协议族极简帧，承载于普通 TCP，无握手、无帧序号、严格一问一答。协议数 22 → 23。

**Architecture:** 与 `s7` 完全独立的一条链路（不共用 TPKT/COTP/S7Frame）。codec 层只做「16 字节头 + 可选数据段」的组帧与解析；驱动层复用 `DaqAbstract` 的会话/读/写骨架，但**没有握手**——`EnsureSessionAsync` 只开 TCP 并读 `M:0` 探活。地址文法沿用 `AddressText.Parse` 的 `area:offset[.bit]`，驱动再解释成 ORG ID / DBNR / 起始地址 / 长度字段。

**Tech Stack:** .NET 10（`net10.0`）、C# latest；不引第三方协议库；复用 `Uic.Driver`/`ValueCodec`/`AddressText`/`DaqAbstract`/`IByteStream`。

**Spec:** `docs/superpowers/specs/2026-12-15-siemens-fetch-write-design.md`（帧口径出自 NCM S7 手册 `C79000-G8976-C129-06` Appendix C p.211–214 与 Entry-ID 23592043 V2.2 §3.2.1–§3.2.5）。

---

## 0. 环境与命令（每次前置）

```bash
export DOTNET_ROOT="$HOME/.dotnet"
export PATH="$HOME/.dotnet:$PATH"
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

- 构建（全量 ~4–5 min，前台 120 s 会超时 → 重定向到 `/tmp/opencode/*.log` 并给大 timeout）：
  ```bash
  dotnet build tests/Uic.Tests/Uic.Tests.csproj -c Release /m:1 -nodeReuse:false \
    --disable-build-servers -p:UseSharedCompilation=false -v q > /tmp/opencode/build.log 2>&1
  echo "EXIT=$?"
  ```
  **必须看退出码 0**，不看 `-v q` 的静默输出。
- 测试：`./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests [--filter <子串>] [--opcua] [--list]`（先导出 `DOTNET_ROOT`）。
- 每任务结束：构建退出 0 + 相关用例绿 + 新增断言做过扰动 + 一次 commit（中文 message，`git commit -F <文件>`）。
- **不 push**；不改引擎/缓存/北向/UI。

**当前基线（HEAD `f0bf72f`，Fetch/Write spec 提交后）：** 无 `--opcua` **966 passed / 0 failed / 5 skipped · 190.5 s**；`--opcua` **971 / 0 / 0 · 203.0 s**。本计划新增约 30 条用例，完成后按实际重算并改写 `testing.md`。

**已知偶发**：`contract/*`（Kestrel 端口争用）、`iec104/driver_probe_reads_snapshot`、`bacnet/segmented_response_reassembles` 偶发 FAIL，单跑即绿；不要为此回滚。

**写断言注意**：十六进制字面量加 `0x`；十进制常量一律加 `d` 后缀（`0x1234d` 是 74573）。

---

## 1. 文件结构（先锁边界）

```
dotnet/src/Uic.Codec.S7/
  FetchWriteFrames.cs   # 新：常量 + FetchWriteAddress + 组帧 + 解析 + 错误码
dotnet/src/Uic.Driver.S7/
  FetchWriteBasics.cs   # 新：配置摊平 + 地址解析/校验
  FetchWriteDaq.cs      # 新：DaqAbstract 驱动（无握手、逐点/窗口、bool 读改写）
  FetchWriteFactory.cs  # 新：IDaqFactory，Protocol => "siemens-fetch-write"
dotnet/src/Uic.Sim.S7/
  FetchWriteSlave.cs    # 新：内存模型 + 纯函数 handler + TCP 从站（测试用）
dotnet/src/Uic.Host/Program.cs          # 改：注册 FetchWriteFactory（23 个）
dotnet/tests/Uic.Tests/
  ContractTests.cs                      # 改：协议数 22 → 23、名单加 siemens-fetch-write
  S7/FetchWriteCodecTests.cs            # 新：黄金帧 + 错误码 + 地址解析 + 约束
  S7/FetchWriteLoopbackTests.cs         # 新：TCP 回环读写 + bool 读改写 + 断链
  Program.cs                            # 改：注册两个新测试类
```

**不改**：`S7Frames.cs`（TPKT/COTP/S7Frame 一行不动）、`S7Daq.cs`、`S7Basics.cs`、`S7Factory.cs`、`S7Slave.cs`、`AddressText`、`ValueCodec`、`PointRef`、调度器/缓存/北向/UI。

---

## 2. 依赖顺序

```
任务1 codec（常量 + 地址 + 组帧 + 解析 + 错误码）
  └─ 任务2 驱动（Basics + Daq 逐点 + Factory + 注册 23 + 契约）
        └─ 任务3 内置从站（模型 + handler + TCP server）
              └─ 任务4 用例（黄金帧 + 约束 + 回环 + 断链）
                    └─ 任务5 窗口合并（连续同区地址合并成一帧）
                          └─ 任务6 文档同步 + 全量基线
```

任务 1 结束即可编译（codec 还没有调用方）；任务 2 让协议能注册并连真机；任务 3 才有回环；任务 4 收测试；任务 5 收性能；任务 6 收文档。

---

## 任务 1：codec 层

**Files:**
- Add: `dotnet/src/Uic.Codec.S7/FetchWriteFrames.cs`

### Step 1.1 常量

```csharp
public static class FetchWriteConstants
{
    public const int HeaderLength = 16;
    public const byte SystemId0 = 0x53;   // 'S'
    public const byte SystemId1 = 0x35;   // '5'
    public const byte HeaderLengthField = 0x10;  // 16d
    public const byte OpCodeId = 0x01;
    public const byte OpCodeLength = 0x03;
    public const byte OrgField = 0x03;
    public const byte OrgFieldLength = 0x08;
    public const byte EmptyField = 0xFF;
    public const byte RequestEmptyLength = 0x02;
    public const byte AckField = 0x0F;
    public const byte AckFieldLength = 0x03;
    public const byte ResponseEmptyLength = 0x07;

    public const byte OpFetch = 0x05;
    public const byte OpWrite = 0x03;
    public const byte OpFetchAck = 0x06;
    public const byte OpWriteAck = 0x04;

    public const byte OrgDb = 0x01;
    public const byte OrgM  = 0x02;
    public const byte OrgI  = 0x03;
    public const byte OrgQ  = 0x04;

    public const byte ErrOk = 0;
    public const byte ErrBlockMissing = 2;
    public const byte ErrBlockTooSmall = 3;
    public const byte ErrInvalidOrg = 6;

    /// <summary>协议层硬上限（官方 "Data up to 64 K"，但各区实际上限远小于此）。</summary>
    public const int MaxDataBytes = 8192;
}
```

### Step 1.2 `FetchWriteAddress`

字段：`Org`（byte）、`Db`（int）、`ByteOffset`（int）、`Bit`（int，-1 = 无）。

- `IsWordArea => Org == OrgDb`
- `StartField => IsWordArea ? ByteOffset / 2 : ByteOffset`（DB 转 DW 字号）
- `EncodeLength(int byteCount) => IsWordArea ? byteCount / 2 : byteCount`
- `Describe()` → `DB1:0` / `M:100` / `I:1.4` 形态，供错误消息用
- `static Parse(string? addressName, string protocol)`：
  - `AddressText.Parse(addressName, protocol)` 拿 `Area`/`Offset`/`Bit`
  - `Area` lower 化后映射：`db<n>` → `OrgDb` + `Db = n`；`m`/`i`/`q` → 对应 ORG
  - 拒绝：`db` 无号或号不在 `1..255`（spec §1.6 第 4 条）、`t`/`c` 及其他区（第 1 条）、
    `Bit > 7`（第 2 条）、`Offset < 0`
  - 全部抛 `DriverException.Address(protocol, "encode", ...)`，消息点名是哪个字段、合法范围

### Step 1.3 组帧

```csharp
public static byte[] BuildRequest(byte op, FetchWriteAddress address, int lengthField, ReadOnlySpan<byte> data)
```

- 16 字节头按 spec §1.3 逐字节填；`data` 从偏移 16 起追加（仅 WRITE）
- `lengthField` 由调用方给（读=请求字节数、写=数据字节数，均已过 `EncodeLength`）
- 断言 `lengthField` 在 `0..0xFFFF`，否则 `DriverException.Address`

### Step 1.4 解析

```csharp
public readonly record struct FetchWriteResponse(byte ErrorCode, byte[] Data);

public static FetchWriteResponse ParseResponse(
    ReadOnlySpan<byte> frame, byte expectedOp, int expectedDataBytes, string protocol)
```

- 校验 `"S5"`、`[2]==0x10`、`[3]==0x01`、`[4]==0x03`、`[5]==expectedOp`、
  `[6]==0x0F`、`[7]==0x03`、`[9]==0xFF`、`[10]==0x07`
- **不校验 `[11..15]`**（官方原文 "free"）
- `ErrorCode != 0` → `Data` 为空（官方：数据段只在 `Error no. = 0` 时存在）
- `ErrorCode == 0` 且 `expectedDataBytes > 0` → 要求 `frame.Length >= 16 + expectedDataBytes`，
  否则协议错（分帧长度必须从已发请求推导，不能从应答自身读）

### Step 1.5 错误码文案

```csharp
public static string DescribeError(byte code) => code switch
{
    FetchWriteConstants.ErrOk => "ok",
    FetchWriteConstants.ErrBlockMissing => "requested block does not exist (DB not loaded?)",
    FetchWriteConstants.ErrBlockTooSmall => "requested block is too small (length or area boundary exceeded)",
    FetchWriteConstants.ErrInvalidOrg => "no valid ORG ID",
    _ => $"unknown error 0x{code:x2}",
};
```

### Step 1.6 验证

- [ ] 构建退出码 0
- [ ] commit：`feat(s7): 新增 Fetch/Write 帧编解码`

---

## 任务 2：驱动 + 注册

**Files:**
- Add: `dotnet/src/Uic.Driver.S7/FetchWriteBasics.cs`
- Add: `dotnet/src/Uic.Driver.S7/FetchWriteDaq.cs`
- Add: `dotnet/src/Uic.Driver.S7/FetchWriteFactory.cs`
- Modify: `dotnet/src/Uic.Host/Program.cs`
- Modify: `dotnet/tests/Uic.Tests/ContractTests.cs`

### Step 2.1 `FetchWriteBasics`

照 `S7Basics` 的摊平范式（`DeviceId`/`Host`/`Port`/`Timeout`/`ConnectTimeout` 进单例键）：

- `Port` 默认 **102**，校验 `1..65535`
- `Host` 必填
- `From(Device, Channel)` 静态构造
- `ParseAddress(string? addressName)` → `FetchWriteAddress.Parse(addressName, Protocol)`

### Step 2.2 `FetchWriteDaq`

`DaqAbstract<FetchWriteDaq, FetchWriteBasics>`，`Protocol = "siemens-fetch-write"`。

- `EnsureSessionAsync`：`_stream` 为空/已断 → 开 TCP（`ConnectTimeout`）；**无握手**。
  探活 = 发 `FETCH M:0` 1 字节，`ErrorCode == 0` 即通。
- `ReadAsync`：`CollectPoints` → 逐点 `ToReadItem`（算 `FetchWriteAddress` + 请求字节数）→
  `RoundTripAsync`（写请求 → 读 16 字节头 → 按请求推导的数据长度读剩余）→ `Decode`。
  地址错逐点标坏，不拖垮同轮其它点（与 `S7Daq` 一致）。
- `WriteAsync`：逐点组 WRITE 帧；`Bool` 走读-改-写（先 FETCH 所在字节/字，改位，再 WRITE）。
- 错误码 → `DriverException.ProtocolError`，消息带 `DescribeError`。
- **连接被对端关闭且上一帧是 M/I/Q 的 WRITE** → 消息追加
  「可能是 M/I/Q 写越界导致 PLC 主动断链（官方明示例外）」（spec §1.5）。
- `OffAsync` 幂等关流；`GetStatusAsync` 返回 `_connected`。

**bool 长度特判**（spec §1.8）：`DataType.Bool` 不用 `PointRef.ByteLength`（那是 2），
DB 区读 1 字（2 字节）、M/I/Q 读 1 字节；写同理。

### Step 2.3 `FetchWriteFactory`

```csharp
public sealed class FetchWriteFactory : IDaqFactory
{
    public string Protocol => "siemens-fetch-write";
    public IDaq Create(Device device, Channel channel)
        => FetchWriteDaq.InstanceAsync(FetchWriteBasics.From(device, channel)).GetAwaiter().GetResult();
}
```

### Step 2.4 注册与契约

- `Program.cs` `CreateDaqs`：`daqs.Register(new FetchWriteFactory());`（紧跟 `new S7Factory()`）
- `ContractTests.cs`：`t.Equal(22, ids.Length, ...)` → `23`，名单加 `siemens-fetch-write`

### Step 2.5 验证

- [ ] 构建退出码 0
- [ ] `./tests/Uic.Tests --filter contract` 绿（协议数 23）
- [ ] commit：`feat(s7): 新增 Fetch/Write 主站驱动并注册协议`

---

## 任务 3：内置从站

**Files:**
- Add: `dotnet/src/Uic.Sim.S7/FetchWriteSlave.cs`

### Step 3.1 内存模型

`FetchWriteSlaveModel`：`ConcurrentDictionary<int, byte[]> _dataBlocks` + `_m`/`_i`/`_q` 各
`8192` 字节；`RequestCount`；`DataBlock(db, size = 4096)`；`SeedDataBlock`/`SeedFlagBit` 等
（照 `S7SlaveModel` 的 API 形状）。

### Step 3.2 纯函数 handler

```csharp
public static byte[] Handle(FetchWriteSlaveModel model, ReadOnlySpan<byte> request)
```

- 校验 16 字节头（`"S5"`/`0x10`/`0x01`/`0x03`/ORG field/empty field），坏帧抛 `DriverException`
- 按 `[8]` ORG 分发：`01`→DB（`[9]` 号，不存在 → 错误码 2）、`02/03/04`→M/I/Q
- 越界（起始 + 长度 > 区大小）→ 错误码 3
- 未知 ORG → 错误码 6
- FETCH：成功时响应 = 16 字节头 + 数据；WRITE：读 `[16..]` 写入，响应 = 16 字节确认
- **M/I/Q 的 WRITE 越界**：按官方例外**直接断链**（handler 返回 `null` 表示「关连接」，
  由 server 处理），而不是回错误码 3

### Step 3.3 TCP 从站

`FetchWriteTcpSlaveServer`：`TcpListener` + 每连接一个循环；读 16 字节头 → 按 `[5]`/`[12..13]`
推导数据长度 → 读剩余 → `Handle` → 写响应。`IAsyncDisposable`（照 `S7TcpSlaveServer`）。

### Step 3.4 验证

- [ ] 构建退出码 0
- [ ] commit：`feat(sim): 新增 Fetch/Write 内置从站`

---

## 任务 4：用例

**Files:**
- Add: `dotnet/tests/Uic.Tests/S7/FetchWriteCodecTests.cs`
- Add: `dotnet/tests/Uic.Tests/S7/FetchWriteLoopbackTests.cs`
- Modify: `dotnet/tests/Uic.Tests/Program.cs`

### Step 4.1 黄金帧（`FetchWriteCodecTests`）

每串 hex 对着 spec §1.3 逐字段手算，**不用「编码一次解码一次相等」的自洽断言**。

| 用例 | 期望字节 |
|------|---------|
| `fetch_db` | `53 35 10 01 03 05 03 08 01 01 00 00 00 02 FF 02`（DB1，字节 0，4 字节 = 2 字） |
| `fetch_m` | `53 35 10 01 03 05 03 08 02 00 00 64 00 04 FF 02`（M:100，4 字节） |
| `fetch_i` | `53 35 10 01 03 05 03 08 03 00 00 00 00 01 FF 02`（I:0，1 字节） |
| `fetch_q` | `53 35 10 01 03 05 03 08 04 00 00 00 00 01 FF 02`（Q:0，1 字节） |
| `write_db` | `53 35 10 01 03 03 03 08 01 02 00 C8 00 01 FF 02 AB CD`（DB2，字节 200，1 字） |
| `write_m` | `53 35 10 01 03 03 03 08 02 00 00 64 00 02 FF 02 03 E8`（M:100，2 字节） |
| `fetch_response` | `53 35 10 01 03 06 0F 03 00 FF 07 00 00 00 00 00 DE AD BE EF` |
| `write_ack` | `53 35 10 01 03 04 0F 03 00 FF 07 00 00 00 00 00` |
| `response_free_bytes_ignored` | 把 `[11..15]` 改成 `AA BB CC DD EE` 仍解析成功 |
| `error_response_has_no_data` | `[8]=02` → `ErrorCode=2`、`Data` 空 |

### Step 4.2 错误码与约束

- `error_block_missing`(2) / `error_block_too_small`(3) / `error_invalid_org`(6) /
  `error_unknown`(0x7F) → `DescribeError` 文案
- `db_odd_length_rejected`：DB 3 字节 → Address 错
- `db_odd_offset_rejected`：`DB1:3` 非 bool → Address 错
- `db0_rejected`：`DB0:0` → Address 错
- `tc_rejected`：`T:0` / `C:0` → Address 错，消息含「ORG ID 未在官方 16 字节头文档中定义」
- `bit_gt7_rejected`：`M:0.8` → Address 错
- `db_offset_is_bytes_not_words`：`DB20:100` → `StartField == 50`（防「字节 100 变字节 200」）

### Step 4.3 回环（`FetchWriteLoopbackTests`）

照 `S7LoopbackTests` 的 `Setup`/`Open`/`StartSlaveAsync` 形状，走真实
`FetchWriteFactory → FetchWriteDaq → DaqSession`：

- `probe_establishes_session`：`OnAsync` 成功（读 M:0）
- `read_db_bytes` / `read_mixed_areas`：DB/M/I/Q 各读一段
- `read_bit_address`：`M:5.2` 读位
- `write_then_read_back`：写 DB 后读回一致
- `write_bit_toggles_only_that_bit`：`M:5.2` 写 true，同字节其他位不变
- `db_bool_read_odd_byte`：`DB1:3.0`（奇数字节偏移）→ DW=1，取高字节
- `read_beyond_block_is_address_error`：越界读 → 该点坏值，其它点正常
- `write_boundary_closes_connection`：M 区越界写 → 从站断链 → 驱动消息含越界提示
- `reconnect_after_peer_closes`：对端关闭后下一次读自动重建
- `silent_plc_times_out`：不回包 → 超时
- `port_out_of_range` / `host_required`：配置校验

### Step 4.4 注册

`Program.cs` 加 `FetchWriteCodecTests.Register(tests);` 与 `FetchWriteLoopbackTests.Register(tests);`
（紧跟 `S7LoopbackTests.Register`）。

### Step 4.5 扰动（每条断言独立）

对每条新断言：改坏实现 → 只跑该组用例确认 **FAIL** → 还原 → `git diff` 确认文件逐字节回到
原样。至少覆盖：`[12..13]` 长度单位（DB ÷2 vs 不除）、`[10..11]` 起始地址（DB ÷2）、
响应 `[8]` 错误码位置、`[10]` 请求 `0x02` vs 应答 `0x07`、bool 长度特判、DB 偶数约束。

### Step 4.6 验证

- [ ] 构建退出码 0
- [ ] `--filter fetchwrite` 全绿
- [ ] 扰动记录写进 `testing.md`（任务 6）
- [ ] commit：`test(s7): 新增 Fetch/Write 黄金帧与回环用例`

---

## 任务 5：窗口合并

**Files:**
- Modify: `dotnet/src/Uic.Driver.S7/FetchWriteDaq.cs`
- Modify: `dotnet/tests/Uic.Tests/S7/FetchWriteLoopbackTests.cs`

Fetch/Write 无多子项能力，一帧一个地址。连续同区地址合并成一帧是唯一的效率杠杆。

### Step 5.1 合并规则

- 同 `Org` + 同 `Db` + 地址连续（`next.ByteOffset == cur.ByteOffset + cur.ByteCount`）
  + 合并后字节数 ≤ `MaxDataBytes` → 合并
- DB 区合并后总字节数必须偶数（否则截断到偶数，剩余部分另起一帧）
- bool 点不参与合并（它只读 1 字节/1 字，合并会多读）
- 合并后按偏移切片解码，逐点回填

### Step 5.2 用例

- `consecutive_points_share_one_frame`：3 个连续 M 点 → `RequestCount == 1`
- `non_consecutive_points_use_separate_frames`：间隔点 → 各自一帧
- `db_merge_keeps_even_length`：DB 合并后长度字段为偶数
- `merge_respects_max_data_bytes`：超上限时切帧

### Step 5.3 验证

- [ ] 构建退出码 0
- [ ] `--filter fetchwrite` 全绿
- [ ] commit：`perf(s7): Fetch/Write 合并连续同区地址为一帧`

---

## 任务 6：文档同步 + 全量基线

**Files:**
- Modify: `dotnet/docs/protocol-status.md`
- Modify: `dotnet/docs/configuration.md`
- Modify: `dotnet/docs/testing.md`
- Modify: `dotnet/docs/snet-integration-assessment.md`
- Modify: `dotnet/docs/plc-vendor-gap-assessment.md`
- Modify: `dotnet/docs/requirements-traceability.md`
- Modify: `dotnet/docs/implementation-notes.md`

### Step 6.1 逐份改

- `protocol-status.md`：总表加 `siemens-fetch-write` 行；新增 §2.x 详段（帧布局、ORG ID、
  长度单位、错误码、bool 读改写非原子、T/C 拒绝、M/I/Q 写越界断链）
- `configuration.md`：设备标签（`host`/`port` 默认 102）+ 地址文法
  `DB<n>:<字节偏移>[.bit]` / `M:` / `I:` / `Q:`，**强调 DB 偏移是字节不是 DW 字号**
- `testing.md`：顶部加 Fetch/Write 段（黄金帧表 + 扰动表 + 新基线）
- `snet-integration-assessment.md`：`Snet.Siemens` 行去掉 FetchWrite 缺口；西门子缺口行同步
- `plc-vendor-gap-assessment.md`：§3.2 西门子缺口、§5 第 4 条标记已落地
- `requirements-traceability.md`、`implementation-notes.md`：协议数 22 → 23

### Step 6.2 全量基线两轮

```bash
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests            # 无 --opcua
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --opcua    # 带 --opcua
```

把实际数字写回 `testing.md` 顶部（替换 966/971 那两行）。

### Step 6.3 验证

- [ ] 构建退出码 0
- [ ] 两轮全量 0 failed（偶发项单跑确认）
- [ ] commit：`docs(s7): 同步 Fetch/Write 的协议状态、配置、测试与缺口评估`

---

## 3. 完成判据

- [ ] `siemens-fetch-write` 出现在 `uic check` 与 `ContractTests` 名单里，协议数 23
- [ ] 黄金帧 10 条、错误码/约束 7 条、回环 11 条、窗口 4 条全绿
- [ ] 每条新断言都做过独立扰动并还原
- [ ] 7 份文档统计口径一致
- [ ] 两轮全量 0 failed
- [ ] 6 个 commit，工作区干净，未 push
