# 子项目 2 · 任务 A：三菱 MC 3E 驱动实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: 用 superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务执行。步骤用 `- [ ]` 复选框跟踪。

**Goal:** 新增纯自研 `mitsubishi-mc-3e` 主站驱动（`IDaq` 形态）：手写 3E 二进制帧、批量读写、位/字寻址、进程内从站回环；不改引擎/缓存/北向/UI。

**Architecture:** 照 S7 的三段分法——`Uic.Codec.Mitsubishi`（纯编解码，黄金帧可直接调用）+ `Uic.Driver.Mitsubishi`（会话与驱动，`DaqAbstract<O,D>` 单例）+ `Uic.Sim.Mitsubishi`（进程内从站）。值编解码复用 `Uic.Driver/ValueCodec`，只在 codec 里做「MC 16 位字小端 → 大端寄存器序列」的协议专属字对调。

**Tech Stack:** .NET 10（`net10.0`）、C# latest；不引 Snet NuGet；复用 `Uic.Domain`/`Uic.Driver`/`Uic.Snet.Core`/`Uic.Snet.Model`/`Uic.Transport`。

**Spec:** `docs/superpowers/specs/2026-12-08-mitsubishi-mc-3e-design.md`。

---

## 0. 环境与命令（每次前置）

```bash
export DOTNET_ROOT=/media/wanli/WD_SSD1/home/wanli/Development/dotnet-sdk-10
export PATH=$DOTNET_ROOT:$PATH
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

- 全解决方案（首次 ~5–9 min，增量 ~1 min，timeout ≥900s）：
  `dotnet build uic.sln -c Release /m:1 -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false`
- 单项目增量：同上，把 `uic.sln` 换成一个或多个 `.csproj`。
- 测试是自包含可执行文件：`./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests [--opcua] [--filter <子串>] [--list]`。
- 每任务结束：构建全绿 + 相关用例绿 + 新增断言做过扰动 + 一次 commit（中文 message，`-F` 文件）。

**当前基线（`snet-1`，实现前）：** 默认 `537 passed / 0 failed / 5 skipped`；`--opcua` `542 passed / 0 failed / 0 skipped`。本任务完成后按实际重算并改写 `testing.md`。

---

## 1. 文件结构（先锁边界）

```
dotnet/src/Uic.Codec.Mitsubishi/
  Uic.Codec.Mitsubishi.csproj
  GlobalUsings.DataType.cs        # global using DataType/DataFormat = Snet.Model
  GlobalUsings.Quality.cs         # global using QualityType = Snet.Model
  McConstants.cs                  # 副头/命令/子命令/限制/软元件表
  McAddress.cs                    # 软元件名 → McDeviceInfo(code,isBit)，大小写不敏感
  McFrame.cs                      # McStation + BuildRequestHeader + ParseResponse
  McRead.cs                       # 批量读请求与响应切片
  McWrite.cs                      # 批量写请求与响应
  McEndCode.cs                    # 端码分类
  McWords.cs                      # 16 位字对调、取位、位打包
dotnet/src/Uic.Driver.Mitsubishi/
  Uic.Driver.Mitsubishi.csproj
  GlobalUsings.DataType.cs
  GlobalUsings.Quality.cs
  MitsubishiBasics.cs             # From(device,channel) + label 校验 + ToChannel()
  MitsubishiFactory.cs            # Protocol = "mitsubishi-mc-3e"
  MitsubishiDaq.cs                # DaqAbstract<MitsubishiDaq, MitsubishiBasics>
dotnet/src/Uic.Sim.Mitsubishi/
  Uic.Sim.Mitsubishi.csproj
  McSlave.cs                      # McSlaveModel + McSlaveHandler + McTcpSlaveServer
tests/Uic.Tests/Mitsubishi/
  McCodecTests.cs
  McLoopbackTests.cs
```

**不改：** `Uic.Engine`、`Uic.Northbound`、`Uic.Config`、`Uic.Runtime`、UI。
**最小改：** `src/Uic.Driver/AddressText.cs`（十六进制偏移）、`src/Uic.Host/Program.cs`（注册）、`tests/Uic.Tests/{Program.cs,Uic.Tests.csproj}`、`tests/Uic.Tests/{ContractTests,SdkTests}.cs`、`dotnet/uic.sln`、`dotnet/docs/*`。

---

## 2. 依赖顺序

```
任务1 AddressText 十六进制
  └─ 任务2 Codec（含黄金帧）
        ├─ 任务3 Driver + 注册（可编译、无回环）
        │     └─ 任务4 Sim
        │           └─ 任务5 回环测试
        └─ 任务6 文档同步 + 基线重算
```

任务 3 之后构建即可绿（驱动可编译，未连真实从站）；任务 4/5 才让链路真正跑通。

---

## 3. 任务 1：`AddressText` 支持十六进制偏移

**为什么：** 三菱 X/Y/B 现场用十六进制书写；共享解析器只认十进制。此改动对 Modbus/S7 的十进制行为不变。

- [ ] `src/Uic.Driver/AddressText.cs` 的 `TryParseRegister`：
  - `offsetText` 接受 `0x` 前缀（`Convert.ToInt32(...,16)`）或 `h`/`H` 后缀；
  - 其它写法仍 `int.TryParse` 十进制；
  - 负数/空/溢出仍拒绝，错误文本给出三种接受形态（`100`、`0x64`、`64h`）。
- [ ] `tests/Uic.Tests/CodecTests.cs`（或就近的解析测试文件）新增 4 条：
  - `address/hex_offset_variants`：`D:0x64`、`D:64h`、`D:100` 三者 `Format` 回同一 `Register("D",100,-1)`；
  - `address/hex_offset_rejects_bad`：`D:0xZZ`、`D:-1`、`D:0x`、`D:100.16` 拒绝且消息点名；
  - `address/decimal_is_unchanged`：`holding:10`、`db1:0.3` 仍解析成十进制偏移；
  - 合成一次：`M:1FH` → 31。
- [ ] 扰动：把 `0x` 分支改成恒十进制 → `address/hex_offset_variants` FAIL；把 `h` 后缀判断删掉 → 同一条 FAIL；还原。
- [ ] 构建 + `--filter address/` 绿。
- [ ] Commit：`mc(地址): AddressText 偏移支持 0x/h 十六进制`

---

## 4. 任务 2：`Uic.Codec.Mitsubishi` + 黄金帧

- [ ] 新建 csproj（`RootNamespace` = `Uic.Codec.Mitsubishi`），引用 `Uic.Domain`、`Uic.Driver`；加两个 `GlobalUsings.*`；加入 `uic.sln`。
- [ ] `McConstants`：副头 `0x5000/0xD000`、命令 `0x0401/0x1401`、子命令 `0x0000/0x0001`、`MaxReadWords=480`、`MaxReadBits=3584`、`MaxWriteWords=480`、`MaxWriteBits=3584`、默认站参数。
- [ ] `McAddress`：软元件表（§2.2 全部），`TryResolve(string area, out McDeviceInfo)`；未知名列出支持集合。`McDeviceInfo(name, code, isBit)`。
- [ ] `McWords`：`SwapInPlace(Span<byte>)`（每 2 字节对调，尾部奇数忽略）；`GetBit(ReadOnlySpan<byte> word, int bit)`；`PackBit(bool)`、`UnpackBit(byte, int indexInByte)`。
- [ ] `McFrame`：`McStation` 记录；`BuildRequest(McStation, ReadOnlySpan<byte> commandAndData)`；`ResponseLength(ReadOnlySpan<byte> header)`；`ParseResponse(ReadOnlySpan<byte> frame, out ushort endCode)`（校验副头 `0xD0`、长度自洽，返回端码后的数据）。
- [ ] `McRead.BuildRequest(station, device, offset, count, bits)`；`McRead.ParseResponse(frame, expectedDataBytes)`。
- [ ] `McWrite.BuildRequest(station, device, offset, count, bits, data)`；`McWrite.ParseResponse(frame, out endCode)`。
- [ ] `McEndCode.Classify(ushort)` → `(bool Ok, ErrorKind Kind, string Description)`，按 §2.5 表；未知非零 → `Protocol`。
- [ ] `tests/Uic.Tests/Mitsubishi/McCodecTests.cs`：§5.1 的 11 组，逐字节 `Hex(...)` 比对；注册进 `Program.cs`，`Uic.Tests.csproj` 加引用。
- [ ] `SdkTests.CodecAssembliesDoNotReferenceIo` 的 codecs 名单加 `typeof(global::Uic.Codec.Mitsubishi.McFrame).Assembly`；反向对照仍要求引用 `Uic.Domain`。
- [ ] 构建 + `--filter mc/` 绿。
- [ ] 扰动（每条独立）：
  - 副头 `0x5000`→`0x5100` → 请求帧 FAIL；
  - 请求数据长度 `+12`→`+11` → 请求帧 FAIL；
  - 设备码 `D=0xA8`→`0xA9` → 请求帧/地址 FAIL；
  - 位打包高/低半字节互换 → 位帧 FAIL；
  - `SwapInPlace` 改成不换 → 字对调与 float32 FAIL；
  - 端码 `0xC059` 归 Address → 分类表 FAIL。
- [ ] Commit：`mc(codec): 3E 二进制帧、软元件表、端码与字对调`

---

## 5. 任务 3：`Uic.Driver.Mitsubishi` + 注册

- [ ] 新建 csproj，引用 `Uic.Domain`/`Uic.Driver`/`Uic.Codec.Mitsubishi`/`Uic.Transport`/`Uic.Snet.Model`/`Uic.Snet.Core` + `Microsoft.Extensions.Logging.Abstractions`；加 `GlobalUsings.*`；加入 `uic.sln`。
- [ ] `MitsubishiBasics.From(device, channel)`：`DeviceId`、`Host`、`Port`（0 → 5000）、`Network/Pc/IoModule/Station/MonitorTimer` 来自设备标签（缺省 0/0xFF/0x03FF/0/0x10，越界报 `Unsupported` 并点名 `labels.*` 与范围）、`ConnectTimeout`；`ToChannel()`。
- [ ] `MitsubishiFactory`：`Protocol => "mitsubishi-mc-3e"`，`Create` → `MitsubishiDaq.InstanceAsync(basics)`。
- [ ] `MitsubishiDaq`：8 个抽象方法。
  - `OnAsync`：建流 + 探活读 `D:0` 1 字；`OffAsync` 幂等拆流；`GetStatusAsync`。
  - `ReadAsync`：`CollectPoints` → 分组窗口（字含 `.bit`，位单独）→ 逐窗往返 → 逐点切片解码（§3.3）。
  - `WriteAsync`：字点批量写、位点单点写、`.bit` 读-改-写；逐点结果。
  - `SubscribeAsync/UnSubscribeAsync` → 明确不支持（轮询）；`GetBaseObjectAsync` → 无底层对象。
  - `EnsureSessionAsync` / `CloseStreamAsync` / `ReadFrameAsync`（先 9 字节头再按长度读）。
- [ ] `Program.CreateDaqs` 注册 `new MitsubishiFactory()`。
- [ ] `ContractTests.DriversExposeRegisteredProtocols`：数量 8→9，存在性加 `mitsubishi-mc-3e`。
- [ ] 构建全绿；`--filter contract/drivers_expose` 绿。
- [ ] 扰动：工厂忘带 `DeviceId` → 单例池复用（由回环「两台设备各自会话」用例在任务 5 钉住；任务 3 先以构造断言 `Basics.DeviceId` 非空）；label 越界范围改宽 → 越界用例 FAIL。
- [ ] Commit：`mc(driver): Mitsubishi MC 3E 主站驱动与工厂注册`

---

## 6. 任务 4：`Uic.Sim.Mitsubishi`

- [ ] 新建 csproj（引用 `Uic.Domain`/`Uic.Driver`/`Uic.Codec.Mitsubishi`），加入 `uic.sln`。
- [ ] `McSlaveModel`：字区 `Dictionary<byte, ushort[]>`（按设备码，默认 8192 字）+ 位区 `Dictionary<byte,bool[]>`；`RequestCount`；`SeedWord/SeedBit/WordAt/BitAt`；越界访问抛 `OutOfRange` 供 handler 折成端码。
- [ ] `McSlaveHandler.Handle(model, request)`：解析头 → 校验副头/长度 → 按命令分派（0x0401 读字/读位，0x1401 写字/写位）→ 组响应（`D0 00` + 端码 + 数据）；越界回 `0xC056`，未知命令回 `0xC059`。
- [ ] `McTcpSlaveServer`：`TcpListener` 循环，按 9 字节头 + 长度读整帧、回整帧；`Port`、`Start()`、`IAsyncDisposable`。
- [ ] 构建 + 一个最小 smoke（`mc/slave_round_trips_one_frame`）绿。
- [ ] 扰动：handler 长字段少 4 → smoke FAIL；设备码表用错 → smoke FAIL；还原。
- [ ] Commit：`mc(sim): 进程内 MC 3E 从站`

---

## 7. 任务 5：主站 ↔ 从站回环

- [ ] `tests/Uic.Tests/Mitsubishi/McLoopbackTests.cs`：§5.2 全清单，走真实 `MitsubishiFactory → MitsubishiDaq → DaqSession`（与生产同一条缝）。
- [ ] 注册进 `Program.cs`。
- [ ] 关键断言写清「为什么」：
  - `read_mixed_word_and_bit`：同一轮字/位窗口各自成帧、值都对；
  - `write_bit_toggles_only_that_bit`：清一位不动其它 15 位；
  - `bit_write_on_word_is_read_modify_write`：先种 `0xF0F0` 改 bit3 → `0xF0F8`，邻位不变；
  - `window_splits_at_word_limit`：>480 字断言多帧（`RequestCount`）；
  - `single_point_over_limit_is_reported`：点名 480；
  - `bool_on_word_without_bit_is_rejected`：`DataTypeError` + 消息含 `.bit`；
  - `bit_device_with_word_type_is_rejected`：`DataTypeError`；
  - `read_beyond_range_is_address_error`：端码 `0xC056` → `address_error`；
  - `silent_slave_times_out`：只 accept 不回 → `Exception` 且快速返回；
  - `reconnect_after_peer_closes`：拆掉从站重建后同实例重连成功；
  - `two_devices_do_not_share_a_session`：两台设备不同 `DeviceId` → 两个实例（钉住工厂必须带 `DeviceId`）；
  - `label_out_of_range_is_rejected`：network/pc/io/station 越界报 `Unsupported`，边界值被接受。
- [ ] 全量测试两遍（默认 + `--opcua`），记录实际通过/跳过数。
- [ ] 扰动：每条回环断言至少一次独立改坏→FAIL→还原；重点覆盖位打包、窗口边界、`.bit` RMW、端码分类、bool 拒绝、label 范围。
- [ ] Commit：`mc(test): 主站↔从站回环与扰动验证`

---

## 8. 任务 6：文档同步 + 基线

- [ ] `docs/protocol-status.md`：总览表 MC 3E 行从「未实现」改为「已实现（主站）/ 已实现（从站·库内仿真）」，新增 §2.x 能力表（帧/命令/软元件/位打包/端码/限制/明确不做），并把「MC 明确不做」的旧结论改成「已实现，见 §2.x」。
- [ ] `docs/configuration.md`：`protocol` 合法值列表加 `mitsubishi-mc-3e`；`addressName` 示例加 `D:100`、`M:10`、`D:100.3`、`X:0x1F`；新增一小节说明 MC 的字节序默认（32 位用 `cdab`、16 位默认）与 `.bit` 语义。
- [ ] `docs/architecture.md`：程序集表加三个新项目行（codec/driver/sim）。
- [ ] `docs/implementation-notes.md`「加一个协议」：把 MC 作为第二个样板点一句（codec+driver+sim 三段）。
- [ ] `docs/testing.md`：分组表新增 `mc/*` 行（数量按实际），并重算总数字。
- [ ] `docs/requirements-traceability.md`：新增 `FR-COL-13`（或紧接 FR-COL-04 的扩展行）指向 MC 3E，证据列全黄金帧与回环用例名。
- [ ] `dotnet/docs/snet-integration-assessment.md` §3.2：MC 行标注「已自研实现（非桥接）」，§7 下一步改为「下一个候选：FINS / ADS」。
- [ ] 全解决方案构建绿 + 全量测试两遍，数字回填。
- [ ] 扰动：文档不改代码，不做扰动；只核对每个点名用例真实存在（`--filter` 能命中）。
- [ ] Commit：`mc(docs): 协议状态、配置、架构、测试与追溯对齐`

---

## 9. 验收与纪律

- 每任务 `dotnet build uic.sln` 绿；未 push。
- 每个新增断言独立扰动，提交说明记录「改坏了什么、哪条 FAIL、如何还原」。
- 不承认「无自动断言」为完成；不采纳分组通配。
- 基线只增不减：新用例全绿，既有 537/542 不被改坏。
- 若某步发现设计口径不成立（例如字对调假设被真实回包推翻），停下改 spec，再继续。