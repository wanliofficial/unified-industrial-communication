# ADS（Beckhoff TwinCAT）主站实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: use `executing-plans` to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking. Do not dispatch subagents unless the user asks.

**Goal:** 在 .NET 10 网关中自研 Beckhoff TwinCAT **ADS** 主站（AMS over TCP），支持符号名 `addressName` 读写、按句柄读写、ReadWrite、ReadDeviceInfo/ReadState 探活、句柄缓存与 0x711 失效重建、`uic sim` 与真 TCP 回环。交付以「手算黄金帧 + 真 TCP 回环 + 扰动记录 + 据实基线」为准。

**Architecture:** 纯函数编解码在 `Uic.Codec.Ads`（`AdsNetId`/`AdsAmsHeader`/`AdsCommands`/`AdsSymbolAddress`/`AdsErrorCode` 承载黄金帧）；`Uic.Domain/ValueCodec` 只承载值；驱动 `Uic.Driver.Ads` 统一经 `AdsDaq` 收发，按 `addressName` 缓存句柄、InvokeId 配对、0x711 自愈；从站 `Uic.Sim.Ads` 提供进程内 ADS 设备供真 TCP 回环；不改引擎/缓存/北向/UI。

**Tech Stack:** `net10.0`、Snet `IDaq`/`DaqSession`、`IByteStream`、仓内自包含测试运行器、真实本机 TCP 回环。

**Spec:** `docs/superpowers/specs/2026-12-11-ads-master-design.md`

---

## 0. 每项任务的运行环境与质量门

```bash
export DOTNET_ROOT="$HOME/.dotnet"
export PATH="$HOME/.dotnet:$PATH"
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

完整构建（必须看退出码）：

```bash
timeout 560 dotnet build tests/Uic.Tests/Uic.Tests.csproj -c Release /m:1 \
  -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false
```

定向测试：

```bash
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter ads/read_request_golden
```

ADS 实施前的 BACnet 收口基线（代码 commit `c16c052`，其后 spec/docs 仅改文档）：默认 `656 passed / 0 failed / 5 skipped`；`--opcua` `661 passed / 0 failed / 0 skipped`；`bacnet/*` 70 条。EIP/CIP 6 Wave 收口后基线默认 `748/0/5`、`--opcua` `753/0/0`、`eip/*` 83 条。最终基线必须在 Task 9 重新实测，不以这些数字替代最终结果。

- 每任务先加断言、运行红，再实现、运行绿；每条新增断言都独立扰动确认 FAIL，恢复后再提交。
- C# 测试在新类型不存在时无法编译：测试源必须先写；随后只加使其可编译的最小 public/internal surface（方法体抛 `NotImplementedException`），运行定向用例确认 runtime RED，再用真实实现替换 stub。stub 不得留在绿测或 commit 中。
- 每任务完整 build 必须检查退出码为 0；单任务一个中文 commit，使用 `git commit -F <消息文件>`。
- 不执行 `git reset --hard`、`git checkout --` 或 push；扰动备份放 `/tmp/opencode/*.bak`，还原用 python3 断言 `s.count(old)==1` 精确替换。

## 文件与模块职责

| 文件/项目 | 职责 |
|---|---|
| `dotnet/src/Uic.Codec.Ads/AdsConstants.cs` | 命令字(0x0001..0x0009)、StateFlags(0x0004/0x0005)、索引组(0xF003/0xF005/0xF006/0xF009)、AMS 头长度、默认端口 48898、MaxReadBytes |
| `dotnet/src/Uic.Codec.Ads/AdsNetId.cs` | NetId 6B 文本 ⇄ 字节（`a.b.c.d.e.f`） |
| `dotnet/src/Uic.Codec.Ads/AdsAmsHeader.cs` | 32B AMS 头组帧/解析（Target/Source NetId+Port、CommandId、StateFlags、DataLength、ErrorCode、InvokeId，多字节小端） |
| `dotnet/src/Uic.Codec.Ads/AdsCommands.cs` | Read/Write/ReadWrite/ReadDeviceInfo/ReadState 请求/响应纯函数 |
| `dotnet/src/Uic.Codec.Ads/AdsSymbolAddress.cs` | 符号名 → GET_SYMHANDLE_BYNAME(0xF003) 与 READ/WRITE_SYMVAL_BYHANDLE(0xF005) 请求体构造、响应解析、RELEASE(0xF006) |
| `dotnet/src/Uic.Codec.Ads/AdsErrorCode.cs` | ADS Result/AMS ErrorCode → ErrorKind 映射（0x6/0x7/0x712→Connection，0x701..0x711→Protocol，0x711 标可重建） |
| `dotnet/src/Uic.Driver.Ads/AdsBasics.cs` | channel/device 标签解析（host/port/targetNetId/targetPort/sourceNetId/sourcePort/invoke 起点）与回落 `Channel` |
| `dotnet/src/Uic.Driver.Ads/AdsFactory.cs` | 注册 ID `ads` 并创建 `AdsDaq`（单例池） |
| `dotnet/src/Uic.Driver.Ads/AdsDaq.cs` | 连接、InvokeId 配对、句柄缓存、Read/Write/ReadWrite、探活、0x711 自愈、IDaq 8 方法 |
| `dotnet/src/Uic.Sim.Ads/AdsSlaveModel.cs` | 符号表(name→bytes/type/version)、句柄表、请求计数、丢响应/错 InvokeId/断连/分片写/0x711 故障注入 |
| `dotnet/src/Uic.Sim.Ads/AdsSlaveHandler.cs` | 按 CommandId 的纯函数服务与响应体 |
| `dotnet/src/Uic.Sim.Ads/AdsSlaveServer.cs` | AMS/TCP 监听、按 Length 拼帧、InvokeId 回显/错配、分片写 |
| `dotnet/src/Uic.Host/{Program,Cli,Simulator}.cs`、`dotnet/src/Uic.Config/DemoConfig.cs` | 驱动注册、`--ads-port`、`uic sim` ADS 示例 |
| `dotnet/tests/Uic.Tests/Ads/*.cs`、`Program.cs`、`Uic.Tests.csproj`、`uic.sln` | golden、地址/句柄、错误码、driver、从站回环、sim mode 测试注册/引用 |

---

## Task 1：ADS 常量 + NetId + AMS 头黄金帧

**Files:**
- Create: `src/Uic.Codec.Ads/Uic.Codec.Ads.csproj`
- Create: `src/Uic.Codec.Ads/AdsConstants.cs`
- Create: `src/Uic.Codec.Ads/AdsNetId.cs`
- Create: `src/Uic.Codec.Ads/AdsAmsHeader.cs`
- Modify: `uic.sln`
- Test: `tests/Uic.Tests/Ads/AdsCodecTests.cs`
- Modify: `tests/Uic.Tests/Program.cs`, `tests/Uic.Tests/Uic.Tests.csproj`

- [ ] **Step 1: 写 golden 红测**

`AdsCodecTests` 注册：`ads/netid_roundtrip`、`ads/ams_header_golden`、`ads/ams_header_parse_sets_response_bit`、`ads/ams_header_rejects_short`。

```csharp
// NetId：文本 ⇄ 6 字节
var bytes = AdsNetId.ToBytes("172.16.17.10.1.1");
t.Equal(new byte[]{172,16,17,10,1,1}, bytes, "netid octets");
t.Equal("172.16.17.10.1.1", AdsNetId.ToString(bytes), "netid roundtrip");

// AMS 头 32B 黄金帧（小端）
var hdr = AdsAmsHeader.BuildRequest(
    AdsNetId.ToBytes("172.16.17.10.1.1"), 851,
    AdsNetId.ToBytes("172.16.17.10.2.2"), 65534,
    AdsConstants.CmdRead, invokeId: 7, data: new byte[]{0xAA,0xBB});
t.Equal(32 + 2, hdr.Length, "header 32 + data 2");
t.Equal((byte)0x00, hdr[0], "target netid b0");
// TargetPort=851=0x0353 小端 → 53 03
t.Equal((byte)0x53, hdr[6], "target port lo");
t.Equal((byte)0x03, hdr[7], "target port hi");
// CommandId=0x0002 小端 → 02 00（头偏移 16）
t.Equal(0x02, hdr[16], "cmd lo");
t.Equal(0x00, hdr[17], "cmd hi");
// StateFlags=0x0004 请求（头偏移 18）
t.Equal(0x04, hdr[18], "stateflags request lo");
// DataLength=2 小端（头偏移 20）
t.Equal(0x02, hdr[20], "datalen lo");
// InvokeId=7 小端（头偏移 28）
t.Equal(0x07, hdr[28], "invoke lo");

// 解析：响应 StateFlags=0x0005
var resp = AdsAmsHeader.Parse(hdr.AsSpan(0, 32).ToArray().Concat(new byte[]{0xAA,0xBB}).ToArray());
// 直接构造一个响应头解析验证 IsResponse：
t.Ok(resp.IsResponse, "response bit");
t.Equal(7u, resp.InvokeId, "invoke parsed");
```

**RED:** 新类型缺失先建空 public surface，运行 `--filter ads/netid_roundtrip` 确认 runtime RED。

- [ ] **Step 2: 实现常量 + NetId + AMS 头**

Codec csproj 仅引用 Domain/Driver：

```xml
<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup><RootNamespace>Uic.Codec.Ads</RootNamespace></PropertyGroup>
  <ItemGroup>
    <ProjectReference Include="..\Uic.Domain\Uic.Domain.csproj" />
    <ProjectReference Include="..\Uic.Driver\Uic.Driver.csproj" />
  </ItemGroup>
</Project>
```

`AdsConstants`：`CmdReadDeviceInfo=0x0001`、`CmdRead=0x0002`、`CmdWrite=0x0003`、`CmdReadState=0x0004`、`CmdWriteControl=0x0005`、`CmdAddNotification=0x0006`、`CmdDelNotification=0x0007`、`CmdDeviceNotification=0x0008`、`CmdReadWrite=0x0009`；
`StateFlagsRequest=0x0004`、`StateFlagsResponse=0x0005`；`IdxGroupGetSymHandleByName=0xF003`、`IdxGroupReadWirSymValByHandle=0xF005`、`IdxGroupReleaseSymHandle=0xF006`、`IdxGroupSymInfoByNameEx=0xF009`；
`AmsHeaderLength=32`、`AmsTcpHeaderLength=6`、`DefaultPort=48898`、`MaxReadBytes=65535`。

`AdsNetId`：`ToBytes(string)`（`a.b.c.d.e.f`，每段 0..255，抛 `DriverException.Address`）、`ToString(ReadOnlySpan<byte>)`。

`AdsAmsHeader`：`BuildRequest(targetNetId6, targetPort, sourceNetId6, sourcePort, commandId, invokeId, data)` → `byte[32+data]`（所有多字节小端）；`Parse(ReadOnlySpan<byte>)` → 记录 `AmsHeader`(TargetNetId6/TargetPort/SourceNetId6/SourcePort/CommandId/StateFlags/DataLength/ErrorCode/InvokeId/IsResponse)。

- [ ] **Step 3: 运行转绿 + 扰动**

Run `--filter ads/netid_roundtrip` 与 `ads/ams_header_`：全绿。
**扰动**：把 AMS 头 `TargetPort` 的 hi 字节写入改为大端（或把 851 写成 0x03,0x53），跑 `ads/ams_header_golden` 确认 FAIL，还原。

- [ ] **Step 4: build + commit**

```bash
timeout 560 dotnet build tests/Uic.Tests/Uic.Tests.csproj -c Release /m:1 -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false
echo "exit=$?"
git commit -F /tmp/opencode/ads-t1.msg
```

---

## Task 2：ADS 命令请求/响应纯函数（Read/Write/ReadWrite/ReadDeviceInfo/ReadState）

**Files:**
- Create: `src/Uic.Codec.Ads/AdsCommands.cs`
- Modify: `uic.sln`, `tests/Uic.Tests/Program.cs`
- Test: `tests/Uic.Tests/Ads/AdsCommandsTests.cs`

- [ ] **Step 1: 写 golden 红测**

`AdsCommandsTests` 注册：`ads/read_request_golden`、`ads/write_request_golden`、`ads/readwrite_request_golden`、`ads/read_response_parses_data`、`ads/read_state_response_golden`、`ads/device_info_response_golden`。

```csharp
// Read 请求：IndexGroup(4)+IndexOffset(4)+Length(4)
var r = AdsCommands.BuildRead(indexGroup: 0xF005, indexOffset: 0x1000, length: 4);
t.Equal(12, r.Length, "read body 12B");
// indexGroup 小端
t.Equal(0x05, r[0], "grp lo"); t.Equal(0xF0, r[3], "grp hi");
// indexOffset=0x1000 → 00 10 00 00
t.Equal(0x00, r[4], "off lo"); t.Equal(0x10, r[5], "off b1");
// length=4 → 04 00 00 00
t.Equal(0x04, r[8], "len lo");

// Read 响应：Result(4)+Length(4)+Data(n)
var readResp = AdsCommands.ParseRead(new byte[]{0,0,0,0, 4,0,0,0, 1,0,0,0});
t.Equal(new byte[]{1,0,0,0}, readResp.Data, "read data");

// ReadWrite 请求：IndexGroup+IndexOffset+ReadLength(4)+WriteLength(4)+WriteData
var rw = AdsCommands.BuildReadWrite(0xF005, 0x1000, readLength: 4, writeLength: 3, new byte[]{9,9,9});
t.Equal(16 + 3, rw.Length, "rw body 16+data");

// ReadState 响应：Result(4)+AdsState(2)+DeviceState(2)
var rs = AdsCommands.ParseReadState(new byte[]{0,0,0,0, 5,0, 2,0});
t.Equal(5, rs.AdsState, "adsstate"); t.Equal(2, rs.DeviceState, "devicestate");

// DeviceInfo 响应：Result(4)+Major(1)+Minor(1)+Build(2)+Name(16)
var di = AdsCommands.ParseDeviceInfo(new byte[]{0,0,0,0, 10,2, 0x34,0x12}.Concat(Encoding.ASCII.GetBytes("CU1234\0\0\0\0\0\0\0\0\0\0")).ToArray());
t.Equal(10, di.Major, "major"); t.Equal(0x1234, di.Build, "build");
t.Equal("CU1234", di.DeviceName, "device name trim null");
```

**RED:** `--filter ads/read_request_golden` runtime RED。

- [ ] **Step 2: 实现 AdsCommands**

静态纯函数，小端，引用 `DriverException`/`AdsErrorCode`：
- `BuildRead(ulong indexGroup, uint indexOffset, uint length)` → 12B。
- `BuildWrite(ulong indexGroup, uint indexOffset, ReadOnlySpan<byte> data)` → 8+len。
- `BuildReadWrite(ulong indexGroup, uint indexOffset, uint readLength, uint writeLength, ReadOnlySpan<byte> writeData)` → 16+writeLen。
- `BuildReadDeviceInfoRequest()` → 空；`BuildReadStateRequest()` → 空。
- `ParseRead(ReadOnlySpan<byte> resp)` → record `(uint Result, uint Length, byte[] Data)`；`Result!=0` 抛 `DriverException(AdsErrorCode.KindOf(result),"ads","read",...)`。
- `ParseWrite(ReadOnlySpan<byte>)` → `(uint Result)`。
- `ParseReadWrite(ReadOnlySpan<byte>)` → `(uint Result, byte[] Data)`。
- `ParseReadState(ReadOnlySpan<byte>)` → `(uint Result, ushort AdsState, ushort DeviceState)`。
- `ParseDeviceInfo(ReadOnlySpan<byte>)` → `(uint Result, byte Major, byte Minor, ushort Build, string DeviceName)`（DeviceName 去尾部 `\0`/空格）。

- [ ] **Step 3: 运行转绿 + 扰动**

Run `--filter ads/` 新增命令用例全绿。
**扰动**：把 Read 请求 `Length` 改为大端写入，跑 `ads/read_request_golden` 确认 `len lo` FAIL，还原；扰动 `ParseDeviceInfo` 的 Build 字节序，确认 `build` FAIL。

- [ ] **Step 4: build + commit**

`git commit -F /tmp/opencode/ads-t2.msg`

---

## Task 3：符号访问（GET_SYMHANDLE_BYNAME / SYMVAL_BYHANDLE / RELEASE）+ 错误码映射

**Files:**
- Create: `src/Uic.Codec.Ads/AdsSymbolAddress.cs`
- Create: `src/Uic.Codec.Ads/AdsErrorCode.cs`
- Modify: `uic.sln`, `tests/Uic.Tests/Program.cs`
- Test: `tests/Uic.Tests/Ads/AdsSymbolAddressTests.cs`

- [ ] **Step 1: 写红测**

`AdsSymbolAddressTests` 注册：`ads/symhandle_byname_request_golden`、`ads/symval_byhandle_request_golden`、`ads/release_handle_request_golden`、`ads/symhandle_response_parses_handle`、`ads/error_code_maps_kind`、`ads/symbol_version_invalid_is_rebuildable`。

```csharp
// GET_SYMHANDLE_BYNAME：写 符号名 + null(UTF-8)，读 4B 句柄
var req = AdsSymbolAddress.BuildGetHandleByName("MAIN.Temp");
// 索引组 0xF003 小端：03 F0 00 00
t.Equal(0x03, req[0], "grp lo"); t.Equal(0xF0, req[1], "grp hi");
// 写数据以 null 结尾
t.Equal((byte)0, req[req.Length-1], "name null terminated");
t.Ok(req.AsSpan(8).ToArray().Contains("MAIN.Temp"u8) , "name bytes present");

// SYMVAL_BYHANDLE：IndexOffset=句柄
var val = AdsSymbolAddress.BuildReadByHandle(handle: 0x1000, length: 4);
// indexOffset=0x1000 小端 → 00 10 00 00
t.Equal(0x00, val[4], "handle lo"); t.Equal(0x10, val[5], "handle b1");

// RELEASE_SYMHANDLE：写 4B 句柄
var rel = AdsSymbolAddress.BuildReleaseHandle(0x1000);
t.Equal(0x00, rel[4], "release handle lo"); t.Equal(0x10, rel[5], "release handle b1");

// 句柄响应解析：Result(4)+Handle(4)
var h = AdsSymbolAddress.ParseHandleResponse(new byte[]{0,0,0,0, 0x10,0x00,0x00,0x00});
t.Equal(0x1000u, h, "handle");

// 错误码映射
t.Equal(ErrorKind.Connection, AdsErrorCode.KindOf(0x6), "port not found");
t.Equal(ErrorKind.Connection, AdsErrorCode.KindOf(0x7), "route not found");
t.Equal(ErrorKind.Protocol, AdsErrorCode.KindOf(0x710), "symbol not found");
t.Ok(AdsErrorCode.IsSymbolVersionInvalid(0x711), "0x711 rebuildable");
```

**RED:** `--filter ads/symhandle_byname_request_golden` runtime RED。

- [ ] **Step 2: 实现 AdsSymbolAddress + AdsErrorCode**

`AdsSymbolAddress`：
- `BuildGetHandleByName(string name)` → `BuildWrite(0xF003, 0, utf8(name)+0x00)`。
- `BuildReadByHandle(uint handle, uint length)` → `BuildRead(0xF005, handle, length)`。
- `BuildWriteByHandle(uint handle, ReadOnlySpan<byte> data)` → `BuildWrite(0xF005, handle, data)`。
- `BuildReadWriteByHandle(uint handle, uint readLength, ReadOnlySpan<byte> writeData)` → `BuildReadWrite(0xF005, handle, readLength, (uint)writeData.Length, writeData)`。
- `BuildReleaseHandle(uint handle)` → `BuildWrite(0xF006, 0, le(handle))`。
- `ParseHandleResponse(ReadOnlySpan<byte>)` → `uint`（Result!=0 抛 DriverException；否则读 4B 句柄）。

`AdsErrorCode`：`KindOf(uint code)` → `ErrorKind`（0x6/0x7/0x712→Connection；0x701/0x702/0x703/0x704/0x705/0x710/0x711→Protocol；缺省→Protocol）；`IsSymbolVersionInvalid(uint code)`；`Describe(uint code)` 可读信息。

- [ ] **Step 3: 运行转绿 + 扰动**

Run `--filter ads/` 全绿。
**扰动**：把 `BuildGetHandleByName` 的索引组写成 0xF005，跑 `symhandle_byname_request_golden` 确认 `grp` FAIL，还原；把 `KindOf(0x6)` 改成 `Protocol`，确认 `error_code_maps_kind` FAIL。

- [ ] **Step 4: build + commit**

`git commit -F /tmp/opencode/ads-t3.msg`

---

## Task 4：驱动运行时配置 + 工厂（`ads` 注册）

**Files:**
- Create: `src/Uic.Driver.Ads/Uic.Driver.Ads.csproj`
- Create: `src/Uic.Driver.Ads/AdsBasics.cs`
- Create: `src/Uic.Driver.Ads/AdsFactory.cs`
- Modify: `uic.sln`, `src/Uic.Host/Uic.Host.csproj`, `src/Uic.Host/Program.cs`
- Test: `tests/Uic.Tests/Ads/AdsBasicsTests.cs`

- [ ] **Step 1: 写红测**

`AdsBasicsTests` 注册：`ads/basics_parses_channel_labels`、`ads/basics_defaults_source_port_and_netid`、`ads/basics_requires_target_netid`、`ads/factory_is_registered_in_host`。

```csharp
var b = AdsBasics.From(DemoDevice(), DemoChannel(labels:
  "host=172.16.17.10;port=48898;targetNetId=172.16.17.10.1.1;targetPort=851;sourceNetId=172.16.17.10.2.2;sourcePort=65534"));
t.Equal("172.16.17.10.1.1", AdsNetId.ToString(b.TargetNetId), "target netid");
t.Equal(851, b.TargetPort, "target port");
t.Equal(65534, b.SourcePort, "source port explicit");

var dflt = AdsBasics.From(DemoDevice(), DemoChannel(labels: "host=172.16.17.10;targetNetId=172.16.17.10.1.1"));
t.Equal(48898, dflt.Port, "default port");
t.Equal("172.16.17.10.1.1", AdsNetId.ToString(DefaultSourceNetId(dflt)), "source netid derived from host");
t.Ok(DefaultSourcePort(dflt) != 851 && DefaultSourcePort(dflt) != 0, "source port avoids runtime ports");

// 缺 targetNetId 抛
t.Throws<DriverException>(() => AdsBasics.From(DemoDevice(), DemoChannel(labels: "host=172.16.17.10")));

// 工厂注册
t.Ok(HostHasFactory("ads"), "ads factory registered");
```

**RED:** 新类型缺失先建 surface，`--filter ads/basics_parses_channel_labels` runtime RED。

- [ ] **Step 2: 实现 AdsBasics + AdsFactory**

`AdsBasics`：`DeviceId/Host/Port(48898)/TargetNetId(6B,必填)/TargetPort(851)/SourceNetId(6B,默认=host+".1.1")/SourcePort(默认 65534，须非 851/852)/DataFormat(LittleEndian)`；
`From(Device, Channel)` 解析 channel/device labels（`host/port/targetNetId/targetPort/sourceNetId/sourcePort`），缺失必填抛 `DriverException.Address`。
`AdsFactory`：`Protocol="ads"`，`Create → AdsDaq.InstanceAsync(AdsBasics.From(...))`（单例池）。
Host：`Program.CreateDaqs` 加 `daqs.Register(new AdsFactory())`；Host csproj 引用 `Uic.Driver.Ads`（及 `Uic.Sim.Ads` 占位引用在 Task 7）。

- [ ] **Step 3: 运行转绿 + 扰动**

Run `--filter ads/basics_` 与 `ads/factory_is_registered_in_host` 全绿。
**扰动**：把 `DefaultSourcePort` 改成返回 851，跑 `ads/basics_defaults_source_port_and_netid` 确认 FAIL，还原；把必填校验去掉，确认 `requires_target_netid` FAIL。

- [ ] **Step 4: build + commit**

`git commit -F /tmp/opencode/ads-t4.msg`

---

## Task 5：驱动连接、InvokeId 配对、Read/Write/ReadWrite 主循环

**Files:**
- Create: `src/Uic.Driver.Ads/AdsDaq.cs`
- Modify: `uic.sln`, `tests/Uic.Tests/Program.cs`
- Test: `tests/Uic.Tests/Ads/AdsDriverTests.cs`

- [ ] **Step 1: 写红测（假字节流，先于真回环）**

`AdsDriverTests` 注册：`ads/driver_reads_symbol_with_fake_stream`、`ads/driver_writes_symbol_with_fake_stream`、`ads/driver_readwrite_command_with_fake_stream`、`ads/driver_ignores_wrong_invoke_id`、`ads/driver_probe_read_state`。

```csharp
// 用可编排读写的 FakeByteStream：先排 GET_SYMHANDLE 响应，再排 SYMVAL 读响应
var fake = new FakeByteStream();
fake.EnqueueResponse(BuildGetHandleResponse(handle: 0x1000));
fake.EnqueueResponse(BuildReadResponse(data: LE32(42))); // MAIN.Temp = 42
var daq = AdsDaq.InstanceAsync(Basics("127.0.0.1", 48898)).GetAwaiter().GetResult();
daq.AttachStream(fake); // internal 注入口，测试用
var val = daq.ReadAsync(Point(...,"MAIN.Temp",DataType.Int)).GetAwaiter().GetResult();
t.Equal(42, AsInt(val), "read temp");

// 错 InvokeId：先回一个 invokeId=999 的响应，再回正确响应；驱动应丢弃前者
fake.EnqueueResponse(WithInvoke(BuildReadResponse(LE32(7)), invokeId: 999));
fake.EnqueueResponse(BuildReadResponse(LE32(8)));
var v2 = daq.ReadAsync(Point(...,"MAIN.Temp",DataType.Int)).GetAwaiter().GetResult();
t.Equal(8, AsInt(v2), "wrong invoke ignored");

// ReadState 探活
fake.EnqueueResponse(BuildReadStateResponse(adsState: 5, deviceState: 2));
t.Ok(daq.GetStatusAsync().GetAwaiter().GetResult().Success, "probe ok");
```

**RED:** `--filter ads/driver_reads_symbol_with_fake_stream` runtime RED。

- [ ] **Step 2: 实现 AdsDaq 连接与主循环**

`AdsDaq : DaqAbstract<AdsDaq, AdsBasics>`：
- 字段：`IByteStream? _stream`、`ConcurrentDictionary<uint>` 句柄缓存 `Dictionary<string,uint>`、`uint _nextInvoke=1`、`SemaphoreSlim`(串行化一问一答)。
- `EnsureLinkAsync`：未连则 `ByteStreams.OpenAsync(Channel)`（连接层失败回 `OperateResult` fail）；AMS/TCP 无握手，直接就绪。
- `ExchangeAsync(commandId, adsData)`：组 AMS 头（InvokeId 递增）→ 写 → 读 AMS/TCP 头按 Length 拼帧 → 校验 AMS 头 `InvokeId`/`StateFlags`/`ErrorCode` → 返回 ADS 数据段；InvokeId 不匹配则丢弃继续读（防错配）。
- `GetHandleAsync(name)`：缓存命中直接用；否则 `ExchangeAsync(CmdWrite, BuildGetHandleByName(name))` → `ParseHandleResponse` → 缓存（键含 DeviceId 由实例池保证）。
- `ReadAsync`：`GetHandleAsync` → `ExchangeAsync(CmdRead, BuildReadByHandle(h, len))` → `ParseRead` → `ValueCodec.Decode`；`details.AddressName` 覆盖 Id。
- `WriteAsync`：取/缓存句柄 → `ExchangeAsync(CmdWrite, BuildWriteByHandle)`（不自动重试）。
- `ReadWriteAsync`（供命令字类点）：`ExchangeAsync(CmdReadWrite, BuildReadWriteByHandle)`。
- `OnAsync/GetStatusAsync`：ReadState 探活；`GetBaseObjectAsync`：ReadDeviceInfo 取身份（失败回 fail）。
- `SubscribeAsync/UnSubscribeAsync`：good 空。
- 连接层 `ErrorKind.Connection` 失败：关流重连、当前读重试一次。

- [ ] **Step 3: 运行转绿 + 扰动**

Run `--filter ads/driver_` 全绿（fake stream）。
**扰动**：把 InvokeId 匹配校验去掉（取第一条响应即用），跑 `ads/driver_ignores_wrong_invoke_id` 确认 FAIL，还原；把 `GetHandleAsync` 缓存改成不缓存，确认 `driver_reads_symbol` 仍绿但多发一次句柄请求（断言 `fake.RequestCount`）。

- [ ] **Step 4: build + commit**

`git commit -F /tmp/opencode/ads-t5.msg`

---

## Task 6：句柄失效自愈（0x711 重建）

**Files:**
- Modify: `src/Uic.Driver.Ads/AdsDaq.cs`
- Modify: `tests/Uic.Tests/Program.cs`
- Test: `tests/Uic.Tests/Ads/AdsRebuildTests.cs`

- [ ] **Step 1: 写红测**

`AdsRebuildTests` 注册：`ads/driver_rebuilds_handle_on_711`、`ads/driver_throws_when_rebuild_still_711`、`ads/rebuild_releases_old_handle_best_effort`。

```csharp
// 第一次 by-handle 读返回 0x711；随后 GET_SYMHANDLE 返回新句柄 0x2000；再读返回 99
var fake = new FakeByteStream();
fake.EnqueueResponse(BuildGetHandleResponse(0x1000));        // 初次取句柄
fake.EnqueueResponse(BuildReadResponse(result: 0x711));     // 首次读：版本失效
fake.EnqueueResponse(BuildWriteResponse());                 // RELEASE 0x1000
fake.EnqueueResponse(BuildGetHandleResponse(0x2000));       // 重取句柄
fake.EnqueueResponse(BuildReadResponse(LE32(99)));          // 重读
var daq = ...; var v = daq.ReadAsync(Point(...,"MAIN.Temp",DataType.Int))...;
t.Equal(99, AsInt(v), "rebuilt read");
t.Ok(fake.SawCommand(AdsConstants.CmdWrite, idxGroup: 0xF006), "released old handle");
```

**RED:** `--filter ads/driver_rebuilds_handle_on_711` runtime RED。

- [ ] **Step 2: 实现 0x711 自愈**

`ReadAsync/WriteAsync/ReadWriteAsync` 在 `ParseXxx` 抛 `DriverException` 且 `Result==0x711` 时：捕获→`Write(RELEASE_SYMHANDLE, oldHandle)`(best-effort)→`GetHandleAsync(name)`（强制重取，绕过缓存）→重发一次→仍 0x711/他错则上抛。`GetHandleAsync(name, forceRefresh:false)` 增 force 参数。

- [ ] **Step 3: 运行转绿 + 扰动**

Run `--filter ads/driver_rebuilds_handle_on_711` 与 `ads/rebuild_` 全绿。
**扰动**：把 0x711 捕获分支注释掉（直接上抛），确认 `driver_rebuilds_handle_on_711` FAIL，还原。

- [ ] **Step 4: build + commit**

`git commit -F /tmp/opencode/ads-t6.msg`

---

## Task 7：ADS 从站 + AMS/TCP 服务 + 真 TCP 回环

**Files:**
- Create: `src/Uic.Sim.Ads/Uic.Sim.Ads.csproj`
- Create: `src/Uic.Sim.Ads/AdsSlaveModel.cs`
- Create: `src/Uic.Sim.Ads/AdsSlaveHandler.cs`
- Create: `src/Uic.Sim.Ads/AdsSlaveServer.cs`
- Modify: `uic.sln`, `src/Uic.Host/Uic.Host.csproj`, `src/Uic.Host/Simulator.cs`
- Test: `tests/Uic.Tests/Ads/AdsLoopbackTests.cs`

- [ ] **Step 1: 写红测（真 TCP）**

`AdsLoopbackTests` 注册：`ads/loopback_read_write`、`ads/loopback_readwrite_command`、`ads/slave_returns_710_for_unknown_symbol`、`ads/slave_chunked_tcp_write`、`ads/slave_force_711_then_rebuild`、`ads/sim_mode_lists_device`、`ads/sim_mode_reads_symbol`。

```csharp
// 起从站：预置 MAIN.Temp=42(int)
var server = new AdsSlaveServer(IPAddress.Loopback, 0, new AdsSlaveModel()
    .WithSymbol("MAIN.Temp", DataType.Int, LE32(42), version: 1));
server.Start();
var ch = Channel("ads", $"127.0.0.1:{server.Port}", "host=127.0.0.1;targetNetId=127.0.0.1.1;targetPort=851");
var val = await AdsDaq.InstanceAsync(BasicsFrom(ch)).ReadAsync(Point(...,"MAIN.Temp",DataType.Int));
t.Equal(42, AsInt(val), "loopback read");

// 未知符号 → 0x710
t.Throws(() => daq.ReadAsync(Point(...,"NO.SUCH",DataType.Int)));
// 分片写：server.TcpResponseChunkBytes = 8；驱动应正确拼帧
// 0x711：server.ForceSymbolVersionInvalidNext = true → 驱动重建后读到新值
```

**RED:** `--filter ads/loopback_read_write` runtime RED（从站不存在）。

- [ ] **Step 2: 实现从站 model/handler/server**

`AdsSlaveModel`：`ConcurrentDictionary<string,(bytes,type,version)>` 符号表、`Dictionary<string,uint>` 句柄名、单调句柄计数、`RequestCount`、故障注入（`ForcedResult/ReplyInvokeIdOverride/DropNextResponses/CloseAfterNextResponse/TcpResponseChunkBytes/ForceSymbolVersionInvalidNext`）。
`AdsSlaveHandler`（纯函数）：按 CommandId 分派——0x0001 DeviceInfo、0x0002 Read(0xF005 按句柄)、0x0003 Write、0x0004 ReadState、0x0009 ReadWrite、0xF003 GET_SYMHANDLE(未知→0x710)、0xF006 RELEASE；响应体前置 4B Result。
`AdsSlaveServer`：TcpListener、按 AMS/TCP `Length` 拼帧、解析 AMS 头、分发 handler、回填响应 AMS 头（StateFlags=0x0005、InvokeId 回显或 `ReplyInvokeIdOverride`、ErrorCode=0）、支持分片写与断连。

- [ ] **Step 3: 运行转绿 + 扰动**

Run `--filter ads/loopback_`、`ads/slave_`、`ads/sim_mode_` 全绿。
**扰动**：把从站 GET_SYMHANDLE 的未知符号返回改成 0x0000，确认 `loopback` 未知符号用例 FAIL，还原；把 AMS 响应头 InvokeId 回显去掉，确认错配/回环配对用例 FAIL。

- [ ] **Step 4: build + commit**

`git commit -F /tmp/opencode/ads-t7.msg`

---

## Task 8：CLI `--ads-port` + `uic sim` ADS 示例 + 全量 eip/fins 回归

**Files:**
- Modify: `src/Uic.Host/Cli.cs`, `src/Uic.Host/Simulator.cs`, `src/Uic.Config/DemoConfig.cs`
- Modify: `tests/Uic.Tests/Program.cs`
- Test: `tests/Uic.Tests/Ads/AdsSimModeTests.cs`

- [ ] **Step 1: 写红测**

`AdsSimModeTests` 注册：`ads/sim_mode_exposes_ads_device`、`ads/sim_mode_reads_symbol_via_host`：用 `Simulator` 起 ADS 从站，经 `Program.CreateDaqs()` 的 `ads` 工厂按 channel 读到 `MAIN.Temp`。

**RED:** `--filter ads/sim_mode_exposes_ads_device` runtime RED。

- [ ] **Step 2: 实现 CLI + sim 示例**

`Cli` 增 `--ads-port`（默认 48898）传给 `Simulator`；`Simulator` 起 `AdsSlaveServer`（预置 `MAIN.Temp/GVL.Speed` 等），DemoConfig 增一个 `ads` 设备与点（`MAIN.Temp` Int、`GVL.Flag` Bool），`uic sim` 能列出并读取。

- [ ] **Step 3: 运行转绿 + 回归**

Run `--filter ads/sim_mode_` 全绿；再跑全量 `eip/*` 与 `fins/*` 确认 83+ 现有用例不回归。

- [ ] **Step 4: build + commit**

`git commit -F /tmp/opencode/ads-t8.msg`

---

## Task 9：文档基线与全量实测

**Files:**
- Modify: `dotnet/docs/testing.md`, `dotnet/docs/protocol-status.md`, `dotnet/docs/configuration.md`, `dotnet/docs/requirements-traceability.md`

- [ ] **Step 1: 实测全量基线**

```bash
export DOTNET_ROOT="$HOME/.dotnet"; export PATH="$HOME/.dotnet:$PATH"; export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
timeout 560 ./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests
timeout 560 ./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --opcua
timeout 560 ./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter ads/
```
记录真实 `passed/failed/skipped` 与 `ads/*` 条数；所有断言以实跑数字为准。

- [ ] **Step 2: 同步四处文档**

`testing.md` 增「子项目 4：ADS」（范围、命令字覆盖、句柄缓存与 0x711 自愈、真回环、sim mode、最终基线数字）；
`protocol-status.md` 增 ADS 行/节（能力：AMS/TCP、符号读写、ReadWrite、探活；不支持：订阅/UDP/路由/浏览）；
`configuration.md` 增 `ads` 标签说明（host/port/targetNetId/targetPort/sourceNetId/sourcePort/addressName=符号名）与不支持项；
`requirements-traceability.md` 增 FR-COL ADS 行。
文档引用的每条用例名必须与 `new TestCase("ads/...")` 注册一致（python3 双向校验）。

- [ ] **Step 3: 校验 + build + commit**

Run `--filter ads/` 复跑；python3 校验文档用例名↔注册一致。
```bash
timeout 560 dotnet build tests/Uic.Tests/Uic.Tests.csproj -c Release /m:1 -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false
echo "exit=$?"
git commit -F /tmp/opencode/ads-t9.msg
```

---

## 扰动纪律（每个 Task 一致）

1. 只跑与新增断言相关的 `--filter ads/<case>`；单用例硬超时 180s。
2. 改坏实现（黄金帧字节序、命令字、InvokeId 配对、0x711 分支、错误码映射、从站响应）→ 确认目标断言 FAIL 且**只**目标断言 FAIL。
3. 还原后复跑确认目标断言回绿，再确认未波及其他 `ads/*` 用例。
4. build 退出码必须为 0 才提交；每 Task 一中文 commit；不 push。

## SDK / 构建口径

本机 SDK `10.0.405`，目标 `net10.0`，可编译。构建看退出码；测试运行前导出 `DOTNET_ROOT/PATH/TMPDIR`。
不新增第三方依赖；值编解码复用 `Uic.Driver.ValueCodec`；AMS 多字节字段一律小端；AMS/TCP `Reserved` 恒 0、`Length` 不含自身 6 字节。
