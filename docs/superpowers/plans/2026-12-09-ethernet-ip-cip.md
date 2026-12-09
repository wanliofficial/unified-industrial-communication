# 子项目 2 · 任务 B：EtherNet/IP + CIP 驱动实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: 用 superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务执行。步骤用 `- [ ]` 复选框跟踪。

**Goal:** 新增纯自研 `ethernet-ip-cip` 主站驱动（`IDaq` 形态）：手写 EtherNet/IP 封装头、Register Session、SendRRData/UCMM、CIP 报文路由、多方言标签寻址（CL/CCX 符号 + PLC-5/SLC 500 文件）、标量 + 数组读写、进程内从站回环；不改引擎/缓存/北向/UI。

**Architecture:** 照 MC 3E 的三段分法——`Uic.Codec.EipCip`（纯编解码，黄金帧可直接调用）+ `Uic.Driver.EipCip`（会话与驱动，`DaqAbstract<O,D>` 单例）+ `Uic.Sim.EipCip`（进程内从站，TCP + UDP）。封装层与 CIP 报文路由单源；方言做成本层解析器（`IEipAddressParser` + 两实现），产出统一 `EipTarget` 交编码器。值编解码复用 `Uic.Driver/ValueCodec`，不写第二份字节序实现。

**Tech Stack:** .NET 10（`net10.0`）、C# latest；不引 Snet NuGet、不引第三方 EtherNet/IP 库；复用 `Uic.Domain`/`Uic.Driver`/`Uic.Snet.Core`/`Uic.Snet.Model`/`Uic.Transport`。

**Spec:** `docs/superpowers/specs/2026-12-09-ethernet-ip-cip-design.md`。

> **构建前提：** 每步的构建/测试命令需要本机有 .NET 10 SDK（`global.json` 钉 `10.0.403`）。若 SDK 不在 `DOTNET_ROOT=/media/wanli/WD_SSD1/home/wanli/Development/dotnet-sdk-10`，先挂回或改此路径再执行。本计划本身是纯 markdown，可先落库；实现须待 SDK 可用。

---

## 0. 环境与命令（每次前置）

```bash
export DOTNET_ROOT=/media/wanli/WD_SSD1/home/wanli/Development/dotnet-sdk-10
export PATH=$DOTNET_ROOT:$PATH
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

- 全解决方案（首次 ~5–9 min，增量 ~1 min，timeout ≥900s，偶发 900s+ 用 1500000）：
  `dotnet build uic.sln -c Release /m:1 -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false`
- 测试是自包含可执行文件：`./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests [--opcua] [--filter <子串>] [--list]`；运行前设 `DOTNET_ROOT`。
- 每任务结束：构建全绿 + 相关用例绿 + 新增断言做过扰动（改坏 → 只跑相关用例确认 FAIL → 还原）+ 一次 commit（中文 message，`-F <文件>`）。

**当前基线（MC 3E 收口后，实现前）：** 默认 `579 passed / 0 failed / 5 skipped`；`--opcua` `584 passed / 0 failed / 0 skipped`。本任务完成后按实际重算并改写 `testing.md`。

> 已知 flake：`contract/auth_users_require_manage` 偶发 HttpClient 10s 超时（单跑通过、约 23.5 s），与本任务无关，重跑为准。

---

## 1. 文件结构（先锁边界）

```
dotnet/src/Uic.Codec.EipCip/
  Uic.Codec.EipCip.csproj
  GlobalUsings.DataType.cs        # global using DataType = Snet.Model
  GlobalUsings.Quality.cs         # global using QualityType = Snet.Model
  EipConstants.cs                 # 封装命令字/默认端口/超时/数组上限
  EipEncap.cs                     # 24B 头 BuildRequestHeader + ParseResponseHeader + 状态字段
  EipSession.cs                   # RegisterSession 请求/响应编解码（会话句柄）
  CipPath.cs                      # 路径段：逻辑段(Class/Instance/Attribute) + 符号段 + 文件段
  CipTypes.cs                     # CIP elementary 类型标记字节 ↔ DataType 映射
  CipMessage.cs                   # ReadTag/WriteTag/GetAttributes 请求与响应切片
  CipStatus.cs                    # general status → (Ok, ErrorKind, Description) 分类表
  EipAddress.cs                   # IEipAddressParser + EipTarget + 方言识别
  EipSymbolicParser.cs            # ControlLogix/CompactLogix 符号标签解析
  EipFileParser.cs                # PLC-5/SLC 500 文件地址解析
dotnet/src/Uic.Driver.EipCip/
  Uic.Driver.EipCip.csproj
  GlobalUsings.DataType.cs
  GlobalUsings.Quality.cs
  EipCipBasics.cs                 # From(device,channel) + label 校验 + ToChannel()
  EipCipFactory.cs                # Protocol = "ethernet-ip-cip"
  EipCipDaq.cs                    # DaqAbstract<EipCipDaq, EipCipBasics>（会话/读写/重连）
dotnet/src/Uic.Sim.EipCip/
  Uic.Sim.EipCip.csproj
  EipSlave.cs                     # EipSlaveModel(身份+tag字典) + Handler + TcpServer(UdpServer)
tests/Uic.Tests/EipCip/
  EipCipCodecTests.cs             # 黄金帧 + 地址 + status 分类
  EipCipLoopbackTests.cs          # 主站↔从站（TCP + UDP）
tests/Uic.Tests/EipCip/Dialect/   # 两方言地址解析各一组（可并入 EipCipCodecTests）
```

**不改：** `Uic.Engine`、`Uic.Northbound`、`Uic.Config`（除 `DemoConfig` 的 `uic sim` 接线留后续，本任务不动）、`Uic.Runtime`、UI。
**最小改：** `src/Uic.Host/Program.cs`（注册）、`tests/Uic.Tests/Program.cs`（注册用例）、`tests/Uic.Tests/Uic.Tests.csproj`（引用）、`tests/Uic.Tests/ContractTests.cs`（驱动数量）、`dotnet/uic.sln`、`dotnet/docs/*`、`examples/`（新增 `eip-cip-loopback.json`）。

---

## 2. 依赖顺序

```
任务1 EipAddress 方言解析（纯 EipTarget）
  └─ 任务2 Codec 封装头 + 会话（黄金帧）
        └─ 任务3 Codec CIP 路径 + 类型 + 报文 + status（黄金帧）
              ├─ 任务4 Driver + 注册（可编译、无回环）
              │     └─ 任务5 Sim
              │           └─ 任务6 回环测试（TCP + UDP）
              └─ 任务7 文档同步 + 基线重算
```

任务 4 之后构建即可绿（驱动可编译，未连真实从站）；任务 5/6 才让链路真正跑通。

---

## 3. 任务 1：地址方言解析（`EipTarget` + 两解析器）

**为什么：** 多方言是本项目 CIP 的核心分歧点。先锁「两方言 → 同一 `EipTarget`」这一职责边界，编码器只认 `EipTarget`，方言差异被隔离在解析器里。

- [ ] 新建 `Uic.Codec.EipCip` csproj（`RootNamespace=Uic.Codec.EipCip`），引用 `Uic.Domain`；加 `GlobalUsings.*`；加入 `uic.sln`。
- [ ] `EipTarget` 记录：`enum EipDialect { Symbolic, File }`、`enum EipKind { Tag, Object }`；字段 `EipDialect Dialect`、`EipKind Kind`、`string? TagPath`（Tag）、`int Class, Instance, Attribute`（Object）、`int Elements = 1`。
- [ ] `IEipAddressParser { bool TryParse(string addressName, out EipTarget target, out string error); string Dialect { get; } }`。
- [ ] `EipSymbolicParser`（Dialect=Symbolic）：`Motor1.Run` → `Kind=Tag, TagPath="Motor1.Run"`；`Speed` → `TagPath="Speed"`；空/非法 → 拒绝并点名。**本方言不解析对象逻辑段**（走 tag）。数组后缀 `Speed[3]` → `TagPath="Speed", Elements=3`。
- [ ] `EipFileParser`（Dialect=File）：`N7:0` → `TagPath="N7:0"`；`F8:1` → `TagPath="F8:1"`；`T4:2.ACC`（PLC-5 分段）→ `TagPath="T4:2.ACC"`；`N7[0]` 元素数组 → `TagPath="N7", Elements=n`（文件方言数组形态待实现期按真机校正，先支持 `file[elem]` 记法并在文档写明）。
- [ ] 方言识别 `EipAddress.DetectDialect(device, addressName)`：优先设备标签 `dialect: symbolic|file`（大小写不敏感）；缺省按形态——含 `:` 且前缀是字母数字文件区（`[A-Z]?[0-9]+:`）→ File，否则 Symbolic。解析器按识别结果派发。
- [ ] `tests/Uic.Tests/EipCip/EipCipCodecTests.cs`（先建文件、`Program.cs` 注册、`csproj` 加引用）新增地址解析用例：
  - `eip/address_symbolic_parses`：`Motor1.Run`、`Speed`、`Speed[3]` 三者产出预期 `EipTarget`；
  - `eip/address_file_parses`：`N7:0`、`F8:1`、`T4:2.ACC` 产出预期 `EipTarget`；
  - `eip/address_detect_dialect`：标签 `dialect=file` 覆盖形态猜测；缺省形态猜测正确；
  - `eip/address_rejects_garbage`：空串、`Motor1..`、`:0`、非法数组下标拒绝并点名。
- [ ] 构建 + `--filter eip/address` 绿。
- [ ] 扰动：把 `EipSymbolicParser` 的数组下标解析删掉 → `Speed[3]` 用例 FAIL；把方言识别恒返回 Symbolic → `eip/address_detect_dialect` 的 file 分支 FAIL；还原。
- [ ] Commit：`eip(codec): 方言地址解析与统一 EipTarget`

---

## 4. 任务 2：封装头 + Register Session（黄金帧）

**为什么：** 封装头是 EtherNet/IP 的地基，24B 定长、命令字明确，适合先做黄金帧钉死。Register Session 是会话句柄的来源，驱动 `OnAsync` 依赖它。

- [ ] `EipConstants`：`CmdListIdentity=0x0063`、`CmdRegisterSession=0x0065`、`CmdUnRegisterSession=0x0066`、`CmdSendRRData=0x006F`、`CmdSendUnitData=0x0070`；`DefaultTcpPort=44818`、`DefaultUdpPort=2222`；`ProtocolVersion=1`；`MaxReadElements=500`、`MaxWriteElements=500`（保守值，实现期按真机缓冲校正）；`DefaultTimeoutTicks=100`。
- [ ] `EipEncap`：`BuildHeader(command, length, sessionHandle, senderContext, status=0)` → 24B 小端头（Command/Length/Handle/Status/SenderContext[8]/Options）；`ParseHeader(ReadOnlySpan<byte>)` → 命令/长度/句柄/状态/上下文；校验长度自洽（`Length == frameLen - 24`）。
- [ ] `EipSession.BuildRegisterRequest(context)`：命令 `0x0065`，数据 = 协议版本 `0x0001`(2B) + 选项标志 `0x0000`(2B)，共 4B；`ParseRegisterResponse(frame, out uint handle, out ushort protocolVersion)`（校验命令/状态、读回 handle）。
- [ ] `EipSession.BuildUnregisterRequest(handle, context)`：命令 `0x0066`，无数据。
- [ ] `tests/Uic.Tests/EipCip/EipCipCodecTests` 新增：
  - `eip/encap_header_golden`：对已知 24B 头逐字节比对（构造一帧 RegisterSession 请求头，`Hex(...)` 相等）；
  - `eip/register_session_golden`：RegisterSession 请求 28B（24 头 + 4 数据）整帧逐字节；
  - `eip/register_session_parses_handle`：喂一条响应帧，断言读回 handle 与协议版本；
  - `eip/encap_rejects_length_mismatch`：`Length` 与实际不符 → 拒绝。
- [ ] 构建 + `--filter eip/` 绿。
- [ ] 扰动：命令字 `0x0065`→`0x0064` → 黄金帧 FAIL；`Length` 偏移算错 → header/长度 FAIL；协议版本字节序写成大端 → register FAIL；还原。
- [ ] Commit：`eip(codec): 24B 封装头与 Register Session 黄金帧`

---

## 5. 任务 3：CIP 路径 + 类型 + 报文 + status（黄金帧）

**为什么：** CIP 报文路由是协议主体。路径段、类型标记、读写服务、status 分类彼此正交，一起做完 codec 即可驱动组装。

- [ ] `CipPath`：
  - `BuildLogical(classId, instanceId, attributeId)` → 逻辑段字节（`0x20`+class、`0x24`+instance、`0x30`+attribute，各小端 16 位）；
  - `BuildSymbolic(string tagPath)` → 符号段（`0x91` + NUL 结尾 ASCII，长度前缀按黄金帧校正）；
  - `BuildFile(string fileRef)` → 文件段（PLC-5 形态经符号段或专用段，按黄金帧校正）。
- [ ] `CipTypes`：CIP 类型标记字节 ↔ `DataType` 映射表（§spec 2.4）：BOOL 0xC1/SINT 0xC2/USINT 0xC6/INT 0xC3/UINT 0xD2/DINT 0xC4/UDINT 0xD3/REAL 0xCA/LINT 0xC5/ULINT 0xD4/DWORD 0xD3/STRING 0xD0。`MarkerFor(DataType)` + `DataTypeFor(byte marker)`；SINT 无对应本项目标量 → 抛 `DriverException(Address)` 并在消息点名「SINT 无对应标量」（spec §8.1 决定：拒绝不拓宽）。
- [ ] `CipMessage`：
  - `BuildReadTag(EipTarget, elements)`：服务 `0x4C` + 路径（Tag 用符号/文件段，Object 用逻辑段）+ 无数据；`0x52` ReadTagFragmented 同结构（超 `MaxReadElements` 时由驱动选）。
  - `BuildWriteTag(EipTarget, DataType, byte[] values, elements)`：服务 `0x4D` + 路径 + 类型标记字节 + 值；`0x53` WriteTagFragmented 同。
  - `BuildGetAttributesAll(class, instance)`：`0x01` + 逻辑段；`BuildGetAttributesSingle(class, instance, attr)`：`0x0E` + 逻辑段。
  - `ParseReadResponse(frame, expectedBytes, elements)`：剥 CIP 头（service|0x80 + 保留 + status + 附加尺寸）、按类型标记解出标量/数组字节。
  - `ParseWriteResponse(frame, out status)`。
- [ ] `CipStatus.Classify(ushort generalStatus)` → `(bool Ok, ErrorKind Kind, string Description)`，按 spec §2.5 表；未知非零 → `Protocol`。
- [ ] `tests/Uic.Tests/EipCip/EipCipCodecTests` 新增：
  - `eip/read_tag_golden`：一条 `Motor1.Run`（DINT，1 元素）ReadTag 请求整帧逐字节；
  - `eip/write_tag_golden`：一条 WriteTag（REAL）请求整帧；
  - `eip/get_attributes_golden`：Identity GetAttributesAll（0x01, class 0x01 instance 0x01）请求整帧；
  - `eip/ucmm_read_golden`：UDP 路径下同一 ReadTag 的裸 CIP 报文（无 24B 封装头）逐字节；
  - `eip/type_marker_maps`：各 `DataType` ↔ 标记字节往返；
  - `eip/sint_is_rejected`：SINT 组帧抛 Address 且消息点名；
  - `eip/status_maps_to_quality`：逐 general status 钉质量码（含未知码 → Protocol）；
  - `eip/read_response_parses_scalar_and_array`：喂构造的响应帧，断言标量与数组解码。
- [ ] `SdkTests.CodecAssembliesDoNotReferenceIo` 的 codecs 名单加 `typeof(global::Uic.Codec.EipCip.EipEncap).Assembly`。
- [ ] 构建 + `--filter eip/` 绿。
- [ ] 扰动：服务码 `0x4C`→`0x4D` → read golden FAIL；类型标记字节错 → type marker FAIL；`0x05` 归 Address→改成 Protocol → status 分类 FAIL；符号段长度前缀错 → read golden FAIL；还原。
- [ ] Commit：`eip(codec): CIP 路径、类型标记、读写报文与 status 分类`

---

## 6. 任务 4：`Uic.Driver.EipCip` + 注册

- [ ] 新建 csproj，引用 `Uic.Domain`/`Uic.Driver`/`Uic.Codec.EipCip`/`Uic.Transport`/`Uic.Snet.Model`/`Uic.Snet.Core` + `Microsoft.Extensions.Logging.Abstractions`；加 `GlobalUsings.*`；加入 `uic.sln`。
- [ ] `EipCipBasics.From(device, channel)`：`DeviceId`、`Host`、`Port`（0 → 44818）、`UdpPort`（0 → 2222）、`Dialect`（标签 `dialect`，缺省 `auto`）、`ConnectTimeout`；`ToChannel()`。
- [ ] `EipCipFactory`：`Protocol => "ethernet-ip-cip"`，`Create` → `EipCipDaq.InstanceAsync(basics)`。
- [ ] `EipCipDaq`：8 个抽象方法。
  - `OnAsync`：建 TCP + Register Session 拿 handle + GetAttributesAll(Identity) 探活；`OffAsync(hardClose)`：UnRegister + 幂等拆流；`GetStatusAsync`。
  - `ReadAsync`：`CollectPoints` → 按 `EipTarget` 分组（连续元素合并）→ 逐目标 SendRRData ReadTag（超 `MaxReadElements` 走 fragmented）→ 按类型标记 + `ValueCodec` 逐点切片解码（复用 `McWords.SwapInPlace` 同法做小端归一，不写第二份字节序）；逐点失败粒度。
  - `WriteAsync`：WriteTag（超长按 fragmented）；逐点裁决 `WriteResult`。
  - UCMM 路径：`SendUcmmAsync`（UDP 2222，无 handle），用于「不建会话也能读」；驱动默认读走已注册会话 SendRRData，UCMM 在回环第二条路径与无会话场景用。
  - `SubscribeAsync/UnSubscribeAsync` → 不支持（轮询）；`GetBaseObjectAsync` → 无底层对象。
  - `EnsureSessionAsync` / `CloseStreamAsync` / `ReadExactAsync` / `SendAndReceiveAsync`（配 24B 头 + 长度读）。
- [ ] `Program.CreateDaqs` 注册 `new EipCipFactory()`。
- [ ] `ContractTests.DriversExposeRegisteredProtocols`：数量 9→10，存在性加 `ethernet-ip-cip`。
- [ ] 构建全绿；`--filter contract/drivers_expose` 绿。
- [ ] 扰动：工厂忘带 `DeviceId` → 单例池复用（由任务 6「两台设备各自会话」用例钉住；任务 4 先以构造断言 `Basics.DeviceId` 非空）；`Port` 缺省不回落 44818 → 探活用例 FAIL；还原。
- [ ] Commit：`eip(driver): EtherNet/IP CIP 主站驱动与工厂注册`

---

## 7. 任务 5：`Uic.Sim.EipCip`

- [ ] 新建 csproj，引用 `Uic.Codec.EipCip`；加入 `uic.sln`。
- [ ] `EipSlaveModel`：Identity（固定厂商 `0x0001`？按黄金帧校正、产品码、状态 `0x0000`）+ `ConcurrentDictionary<string, object>` tag/属性字典；`Seed(tagPath, value)` / `ValueAt` / `Set`。
- [ ] `EipSlaveHandler`：处理一条 CIP 报文 → 按服务码分派：ReadTag/WriteTag 查字典；GetAttributesAll/Single 回 Identity；未知 tag → `0x05`；不支持服务 → `0x08`；类型不匹配 → `0x09`。
- [ ] `EipTcpSlaveServer`：`Start()` 绑 127.0.0.1:0（系统分配），accept 循环：读 24B 头 → 按 Length 读数据 → 处理 → 回 24B 响应头 + 数据；RegisterSession 回递增 handle。`Port` 属性。
- [ ] `EipUdpSlaveServer`：UDP 2222，收裸 CIP 报文 → 处理 → 回裸响应（无封装头）。与 TCP 共用 `EipSlaveModel`。
- [ ] `tests/Uic.Tests/EipCip/McSlaveTests` 对应位置（就近 `EipSlaveTests`）：从站 smoke——`eip/slave_round_trips_one_frame`（TCP RegisterSession + 一次 ReadTag 往返）、`eip/slave_udp_round_trips`（UCMM 往返）。
- [ ] 构建 + `--filter eip/slave` 绿。
- [ ] 扰动：RegisterSession 不回 handle → 探活 FAIL；未知 tag 回 `0x00` 而非 `0x05` → 未知 tag 用例 FAIL；还原。
- [ ] Commit：`eip(sim): 进程内 EtherNet/IP CIP 从站（TCP + UDP）`

---

## 8. 任务 6：主站 ↔ 从站回环

- [ ] `tests/Uic.Tests/EipCip/EipCipLoopbackTests.cs`：照 `McLoopbackTests` 结构（`Setup(port, dialect)` + `Open(channel, device)` + `StartSlaveAsync`）。
- [ ] 用例：
  - `eip/probe_establishes_full_session`：`OnAsync` 打通（Register Session + Identity）；
  - `eip/read_scalar_tag`：Seed `Motor1.Run=1`(DINT) 读回；
  - `eip/read_real_tag`：Seed `Speed=55.5`(REAL) 读回；
  - `eip/read_array_tag`：Seed `Values[3]` 读回 3 元素；
  - `eip/read_object_identity`：GetAttributesAll 读回产品码/状态；
  - `eip/read_mixed_dialects`：一个 symbolic（`Motor1.Run`）+ 一个 file（`N7:0`）同批；
  - `eip/write_then_read_back`：写 DINT/REAL 回读一致；
  - `eip/write_bit_tag`：写 BOOL 位标签；
  - `eip/unknown_tag_is_address_error`：未 seed tag → `0x05` → Address，值空；
  - `eip/ucmm_read_path`：走 UCMM UDP 读通；
  - `eip/silent_slave_times_out`：只 accept 不回应 → 超时 → Exception；
  - `eip/reconnect_after_peer_closes`：从站消失后重连重建会话（handle 可能变）；
  - `eip/devices_do_not_share_a_session`：两台设备各自会话。
- [ ] `examples/eip-cip-loopback.json`：同 `examples/modbus-loopback.json` 形态，channel `ethernet-ip-cip`/tcp/127.0.0.1/<从站端口>，两设备（symbolic + file）。
- [ ] 注册进 `Program.cs`；构建 + `--filter eip/` 全绿。
- [ ] 扰动（每条独立）：
  - 端口错位 → 探活 FAIL；
  - 会话 handle 重连后不更新 → 重连用例 FAIL；
  - 类型标记写死 DINT → REAL/BOOL 用例 FAIL；
  - `0x05` 归 Protocol → 未知 tag 用例 FAIL；
  - file 设备 transport/方言标错 → mixed 用例 FAIL；
  - 从站 seed 与驱动读的 tag 名大小写不一致 → 读标量 FAIL。
- [ ] Commit：`eip(test): 主站↔从站回环、UCMM 与扰动验证`

---

## 9. 任务 7：文档同步 + 基线重算

- [ ] `protocol-status.md`：协议目录「EtherNet/IP + CIP」从「未实现/Wave 2」改「已实现」+ 证据列；新增 §2.6 CIP 小节（帧口径/地址/类型/范围/明确不支持）。
- [ ] `configuration.md`：新增「EtherNet/IP + CIP 通道（主站）」小节（`addressName` 两方言、类型、默认端口、标签 `dialect`）。
- [ ] `architecture.md`：南向清单 + codec/driver/sim 行。
- [ ] `implementation-notes.md`：扩展点/协议表加 CIP 一行。
- [ ] `testing.md`：基线 579/584 → 加本任务增量（`eip/` 条数）；`mc/` 不变。
- [ ] `requirements-traceability.md`：FR-COL 表加一行 `ethernet-ip-cip`；顶部基线数字同步。
- [ ] `README.md`：协议列表加一行（若列出）。
- [ ] `docs/00-README.md` 等总索引：若逐份列协议则同步。
- [ ] 构建全绿 + `--filter eip/` 全绿 + 全量默认/`--opcua` 重算并写入 `testing.md` 顶部。
- [ ] Commit：`eip(docs): 同步 EtherNet/IP CIP 文档与测试基线`

---

## 10. 验收与纪律

- 每任务 `dotnet build uic.sln` 绿；未 push。
- 每任务新增断言做过扰动（改坏 → 只跑相关用例确认 FAIL → 还原）。
- 黄金帧字节序在实现期若与真机/参考实现不符，以参考实现为准并回填黄金帧，spec §2 的口径同步修订。
- 全程不改引擎/缓存/北向/UI；不引第三方库。
