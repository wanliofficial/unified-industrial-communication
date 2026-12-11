# Omron FINS 主站实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: use `executing-plans` to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking. Do not dispatch subagents unless the user asks.

**Goal:** 在 .NET 10 网关中自研 Omron FINS 主站，支持 FINS/TCP 与 FINS/UDP、0101/0102 字/位读写、连续读窗口、EM bank 和 `uic sim` 回环。

**Architecture:** 新增纯函数 `Uic.Codec.Fins` 处理 FINS 地址、消息与 TCP 外层 framing；`Uic.Driver.Fins` 实现单一 `fins` `IDaq`，由 `channel.transport` 选择 TCP/UDP，共用命令/值语义；`Uic.Sim.Fins` 提供双 transport 从站并接入 `uic sim`。word 数值和数组复用 `ValueCodec`；不改 Engine/cache/北向/UI。

**Tech Stack:** `net10.0`、Snet `IDaq`/`DaqSession`、`IByteStream`、仓内自包含测试运行器、真实本机 TCP/UDP loopback。

**Spec:** `docs/superpowers/specs/2026-12-11-fins-design.md`。

---

## 0. 每项任务的运行环境与质量门

```bash
export DOTNET_ROOT="$HOME/.dotnet"
export PATH="$HOME/.dotnet:$PATH"
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

完整构建：

```bash
timeout 400 dotnet build tests/Uic.Tests/Uic.Tests.csproj -c Release /m:1 \
  -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false
```

定向测试：

```bash
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter fins/address_resolves_word_bit_and_em_bank
```

FINS 实施前的 BACnet 收口基线（代码 commit `c16c052`，其后 spec/docs 仅改文档）：默认 `656 passed / 0 failed / 5 skipped`；`--opcua` `661 passed / 0 failed / 0 skipped`；`bacnet/*` 70 条。最终基线必须在 Task 10 重新实测，不以这些数字替代最终结果。

- 每任务先加断言、运行红，再实现、运行绿；每条新增断言都独立扰动确认 FAIL，恢复后再提交。
- C# 测试在新类型不存在时无法编译：测试源必须先写；随后只加使其可编译的最小 public/internal surface（方法体抛 `NotImplementedException`），运行定向用例确认 runtime RED，再用真实实现替换 stub。stub 不得留在绿测或 commit 中。
- 每任务完整 build 必须检查退出码为 0；单任务一个中文 commit，使用 `git commit -F <消息文件>`。
- 不执行 `git reset --hard`、`git checkout --` 或 push。

## 文件与模块职责

| 文件/项目 | 职责 |
|---|---|
| `dotnet/src/Uic.Codec.Fins/FinsConstants.cs` | FINS service、header 长度、标准 area code、FINS/TCP command 与限制常量 |
| `dotnet/src/Uic.Codec.Fins/FinsAddress.cs` | `PointAddress.Register` → FINS word/bit area code 与地址字段；区域名/EM bank 校验 |
| `dotnet/src/Uic.Codec.Fins/FinsMessage.cs` | 10-byte FINS header、0101/0102 请求、响应/SID/end-code 解析 |
| `dotnet/src/Uic.Codec.Fins/FinsEndCode.cs` | W342 MRES/SRES 表到 ErrorKind/可读错误信息的集中映射 |
| `dotnet/src/Uic.Codec.Fins/FinsTcpFrame.cs` | FINS/TCP 外层 `FINS` magic、长度、command/error、节点握手帧纯函数 |
| `dotnet/src/Uic.Driver.Fins/FinsBasics.cs` | channel/device 标签解析；FINS TCP/UDP 运行参数及回落 `Channel` |
| `dotnet/src/Uic.Driver.Fins/FinsFactory.cs` | 注册 ID `fins` 并创建 `FinsDaq` |
| `dotnet/src/Uic.Driver.Fins/FinsDaq.cs` | TCP handshake、UDP datagram、Probe、SID 配对、IDaq 读写与连续窗口 |
| `dotnet/src/Uic.Sim.Fins/FinsSlaveModel.cs` | PLC node id、内存区 word/bit 模型、请求计数、丢响应/关闭连接/拆分 TCP 写故障注入 |
| `dotnet/src/Uic.Sim.Fins/FinsSlaveHandler.cs` | FINS 0101/0102 纯函数服务与结束码响应 |
| `dotnet/src/Uic.Sim.Fins/FinsTcpSlaveServer.cs`, `FinsUdpSlaveServer.cs`, `FinsSlaveServer.cs` | TCP/UDP transport adapters 与同端口 aggregate；TCP 节点握手/长度帧收发 |
| `dotnet/src/Uic.Host/{Program,Cli,Simulator}.cs`、`dotnet/src/Uic.Config/DemoConfig.cs` | 驱动注册、`--fins-port`、`uic sim` 双传输示例 |
| `dotnet/tests/Uic.Tests/Fins/*.cs`、`Program.cs`、`Uic.Tests.csproj` | golden、基础配置、从站、driver 与 sim mode 测试注册/引用 |

---

## Task 1：FINS 区域与 `addressName` 映射

**Files:**
- Create: `src/Uic.Codec.Fins/Uic.Codec.Fins.csproj`
- Create: `src/Uic.Codec.Fins/FinsConstants.cs`
- Create: `src/Uic.Codec.Fins/FinsAddress.cs`
- Modify: `uic.sln`
- Test: `tests/Uic.Tests/Fins/FinsAddressTests.cs`
- Modify: `tests/Uic.Tests/Program.cs`, `tests/Uic.Tests/Uic.Tests.csproj`

- [ ] **Step 1: 写地址区域映射红测**

在 `FinsAddressTests` 注册 `fins/address_resolves_word_bit_and_em_bank`、`fins/area_codes_match_w342`、`fins/address_rejects_unknown_area_and_range`。核心断言：

```csharp
var cioWord = FinsAddress.From(PointAddress.Register("CIO", 100));
t.Equal((byte)0xB0, cioWord.AreaCode, "CIO word code");
t.Equal(100, cioWord.WordAddress, "CIO word address");
t.Ok(!cioWord.IsBit, "no bit suffix means word mode");

var cioBit = FinsAddress.From(PointAddress.Register("CIO", 100, bit: 3));
t.Equal((byte)0x30, cioBit.AreaCode, "CIO bit code");
t.Equal(3, cioBit.BitAddress, "bit suffix");
t.Ok(cioBit.IsBit, "bit suffix selects bit mode");

var emBit = FinsAddress.From(PointAddress.Register("EM7", 100, bit: 3));
t.Equal((byte)0x27, emBit.AreaCode, "EM bank 7 bit code");
```

`fins/area_codes_match_w342` 用固定表逐一断言：`CIO=B0/30`、`WR=B1/31`、`HR=B2/32`、`AR=B3/33`、`DM=82/02`、`EM0=A0/20`、`EM12=AC/2C`（word/bit code）；避免实现只对示例 CIO/DM 值自洽。

**RED:** 构建/运行 `--filter fins/address_resolves_word_bit_and_em_bank`；新类型缺失时先建立编译所需的空 public surface，再确认运行失败来自尚未实现的地址解析，而不是测试编译错误。

- [ ] **Step 2: 实现 area code 表**

Codec project 只引用 Domain/Driver：

```xml
<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup><RootNamespace>Uic.Codec.Fins</RootNamespace></PropertyGroup>
  <ItemGroup>
    <ProjectReference Include="..\Uic.Domain\Uic.Domain.csproj" />
    <ProjectReference Include="..\Uic.Driver\Uic.Driver.csproj" />
  </ItemGroup>
</Project>
```

`FinsAddress` 的公开形态固定为：

```csharp
public readonly record struct FinsAddress(
    string AreaName, byte AreaCode, int WordAddress, int BitAddress, bool IsBit)
{
    public static FinsAddress From(PointAddress address);
}
```

`AreaCode` 按 W342 表选择 word/bit code：CIO `B0/30`、WR `B1/31`、HR `B2/32`、AR `B3/33`、DM `82/02`、EM bank 0..12 `A0..AC/20..2C`。只接受 `PointAddressKind.Register`；`Offset` 限 0..65535；bit 限 0..15；未知 area、EM13+ 与负地址抛 `DriverException.Address("fins", "encode", ...)`。

- [ ] **Step 3: 运行地址定向测试转绿**

Run: `./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter fins/address_`
Expected: 新增区域/范围用例全绿；已有 70 条 `bacnet/*` 不变。

- [ ] **Step 4: 独立扰动 area code**

将 CIO word code `0xB0` 改为 `0x80`，只跑 `--filter fins/address_resolves_word_bit_and_em_bank`，确认 `CIO word code` 断言 FAIL；恢复。

- [ ] **Step 5: build + commit**

完整 build exit=0；commit `fins(codec): 增加 FINS 内存区与地址映射`。

---

## Task 2：FINS header 与 0101/0102 UDP payload codec

**Files:**
- Create: `src/Uic.Codec.Fins/FinsMessage.cs`
- Create: `src/Uic.Codec.Fins/FinsEndCode.cs`
- Test: `tests/Uic.Tests/Fins/FinsCodecTests.cs`
- Modify: `tests/Uic.Tests/Program.cs`

- [ ] **Step 1: 写 UDP golden red tests**

测试注册 `fins/read_word_request_frame_udp`、`fins/read_bit_request_frame_udp`、`fins/write_word_request_frame_udp`、`fins/response_checks_sid_command_and_length`。
测试输入固定：target node `0x21`、source node `0x0A`、SID `0x7B`；DM:100 word 读 1 个的 FINS 帧为：

```text
800002002100000A007B0101820064000001
```

同一节点参数下，CIO:100.3 bit 读一位为 `800002002100000A007B0101300064030001`；DM:100 写 0x1234 为 `800002002100000A007B01028200640000011234`。DM:100 返回 0x1234 的 read response fixture 为 `C00002000A000021007B010100001234`；CIO bit=1 的响应为 `C00002000A000021007B0101000001`。

response fixture 必须逐字节手算，含 response ICF、对调后的 node、回显 SID、命令码、MRES/SRES 与 data；不能只做“编码再解码相等”。

- [ ] **Step 2: 实现纯命令接口**

`FinsMessage` 公开接口：

```csharp
public static byte[] BuildMemoryAreaRead(
    byte sid, byte targetNode, byte sourceNode, FinsAddress address, ushort count);

public static byte[] BuildMemoryAreaWrite(
    byte sid, byte targetNode, byte sourceNode, FinsAddress address,
    ushort count, ReadOnlySpan<byte> data);

public static FinsResponse ParseResponse(
    ReadOnlySpan<byte> frame, byte expectedSid, byte expectedMrc, byte expectedSrc,
    int expectedDataLength);
```

`FinsResponse` 携带 SID、MRC/SRC、原始两字节 end code 与数据。header 固定本地网络/unit 为 0；0101/0102 地址数据为 `area code + 2-byte big-endian word + bit + 2-byte big-endian count`；0102 额外追加 data。bit mode 一个 bit 占一个 byte，写值只允许 `00`/`01`。响应必须校验 ICF、SID、命令回显；end code 为 0 时 data 长度必须等于 `expectedDataLength`，非零时保留 end code 并要求无数据载荷，交由 driver 统一映射。

- [ ] **Step 3: 跑 codec 测试转绿**

Run: `./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter fins/`
Expected: 0101/0102 golden 与响应校验测试通过。

- [ ] **Step 4: 扰动 SID 与 data length**

请求 SID 不校验时，修改 response SID 后 `response_checks_sid_command_and_length` 必须 FAIL；移除 expected data length 校验时，附加一字节的响应 fixture 必须 FAIL；分别执行、分别恢复。

- [ ] **Step 5: build + commit**

完整 build exit=0；commit `fins(codec): 增加 FINS 0101/0102 编解码`。

---

## Task 3：FINS/TCP frame 与节点握手 codec

**Files:**
- Create: `src/Uic.Codec.Fins/FinsTcpFrame.cs`
- Test: `tests/Uic.Tests/Fins/FinsCodecTests.cs`

- [ ] **Step 1: 写 TCP handshake/envelope red tests**

注册 `fins/tcp_node_address_send_frame`、`fins/tcp_node_address_send_response_allocates_nodes`、`fins/tcp_frame_validates_length_and_command`。
节点自动分配请求（source node 0）的 golden frame：

```text
46494E530000000C000000000000000000000000
```

fixture 回 command `0x00000001`、allocated client node `0xC8`、server node `0x21`；普通 FINS frame 请求与响应都用 command `0x00000002` 封装，`0x00000003` 只表示 Frame Send Error Notification（error code 非 0，无 FINS payload）。

- [ ] **Step 2: 实现无 I/O 的 TCP frame codec**

定义：

```csharp
public readonly record struct FinsTcpPacket(uint Command, uint ErrorCode, byte[] Payload);

public static class FinsTcpFrame
{
    public static byte[] Build(uint command, uint errorCode, ReadOnlySpan<byte> payload);
    public static FinsTcpPacket Parse(ReadOnlySpan<byte> frame);
    public static byte[] BuildNodeAddressSend(uint clientNode);
    public static (uint ClientNode, uint ServerNode) ParseNodeAddressResponse(ReadOnlySpan<byte> frame);
}
```

16-byte envelope 使用 `FINS` magic、大端长度/command/error；node send 为 command 0、node response command 1，payload 为 4-byte node 地址（response 再带 server node）。

- [ ] **Step 3: 跑 TCP codec tests 转绿**

Run: `./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter fins/tcp_`
Expected: golden、节点分配与 malformed-length 测试全绿。

- [ ] **Step 4: 独立扰动 TCP length**

将 length 从「length field 后总字节数」改成「payload-only」，只跑 `fins/tcp_frame_validates_length_and_command`，确认长度断言 FAIL；恢复。

- [ ] **Step 5: build + commit**

完整 build exit=0；commit `fins(codec): 增加 FINS TCP framing 与节点握手`。

---

## Task 4：运行配置与 Driver project scaffolding

**Files:**
- Create: `src/Uic.Driver.Fins/Uic.Driver.Fins.csproj`
- Create: `src/Uic.Driver.Fins/FinsBasics.cs`
- Modify: `uic.sln`, `tests/Uic.Tests/Uic.Tests.csproj`
- Modify: `tests/Uic.Tests/Program.cs`
- Test: `tests/Uic.Tests/Fins/FinsBasicsTests.cs`

- [ ] **Step 1: 写 label/transport red tests**

注册 `fins/basics_defaults_and_node_labels` 与 `fins/basics_rejects_invalid_transport_or_nodes`。断言 channel port 0 回落 9600；transport 仅 tcp/udp；targetNode 必填且 1..254；UDP sourceNode 必填 1..254；TCP sourceNode 缺省 0、显式范围 0..254。

- [ ] **Step 2: 实现并注册 `FinsBasics`**

Driver project 依赖 codec、transport 与 Snet 抽象，不新增第三方包：

```xml
<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup><RootNamespace>Uic.Driver.Fins</RootNamespace></PropertyGroup>
  <ItemGroup>
    <ProjectReference Include="..\Uic.Domain\Uic.Domain.csproj" />
    <ProjectReference Include="..\Uic.Driver\Uic.Driver.csproj" />
    <ProjectReference Include="..\Uic.Codec.Fins\Uic.Codec.Fins.csproj" />
    <ProjectReference Include="..\Uic.Transport\Uic.Transport.csproj" />
    <ProjectReference Include="..\Uic.Snet.Model\Uic.Snet.Model.csproj" />
    <ProjectReference Include="..\Uic.Snet.Core\Uic.Snet.Core.csproj" />
  </ItemGroup>
</Project>
```

配置形状：

```csharp
public sealed class FinsBasics
{
    public string DeviceId { get; init; } = "";
    public string? Host { get; init; }
    public string Transport { get; init; } = "tcp";
    public int Port { get; init; } = 9600;
    public byte TargetNode { get; init; }
    public byte SourceNode { get; init; }
    public TimeSpan Timeout { get; init; } = TimeSpan.FromSeconds(1);
    public TimeSpan ConnectTimeout { get; init; } = TimeSpan.FromSeconds(5);

    public static FinsBasics From(Device device, Channel channel);
    public Channel ToChannel();
}
```

新增 driver project 引用 Domain、Driver、Codec、Transport、Snet.Model、Snet.Core；将 Codec/Driver projects 加入 `uic.sln`，tests project 引用两个新 projects，并在 `Program.cs` 注册 `FinsBasicsTests`。Factory 留到 Task 7 与 `FinsDaq` 一起添加，避免未定义 driver 类型。

- [ ] **Step 3: 跑 basics/registry tests 转绿**

Run: `./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter fins/basics_`
Expected: defaults、label 越界与 TCP/UDP 规则全绿；registry 在 Task 7 与 `FinsFactory` 一起验证。

- [ ] **Step 4: 扰动 node label**

把 targetNode 越界检查上限 254 改成 255，只跑 `fins/basics_rejects_invalid_transport_or_nodes`，确认越界断言 FAIL；恢复。

- [ ] **Step 5: build + commit**

完整 build exit=0；commit `fins(driver): 注册 FINS 工厂与运行配置`。

---

## Task 5：FINS slave model 与纯函数 handler

**Files:**
- Create: `src/Uic.Sim.Fins/Uic.Sim.Fins.csproj`
- Create: `src/Uic.Sim.Fins/FinsSlaveModel.cs`
- Create: `src/Uic.Sim.Fins/FinsSlaveHandler.cs`
- Modify: `uic.sln`, `tests/Uic.Tests/Uic.Tests.csproj`, `tests/Uic.Tests/Program.cs`
- Test: `tests/Uic.Tests/Fins/FinsSlaveTests.cs`

- [ ] **Step 1: 写 model/handler red tests**

注册 `fins/slave_round_trips_word_read_write`、`fins/slave_round_trips_bit_read_write`、`fins/slave_maps_end_codes`。输入用 W342 area code 与 `FinsMessage` 生成的 FINS frame，测试 read response data、write 后模型值、错误码和 RequestCount。核心测试形状：

```csharp
var model = new FinsSlaveModel();
var dm100 = FinsAddress.From(PointAddress.Register("DM", 100));
model.SeedWord(dm100, 0x1234);

var read = FinsMessage.BuildMemoryAreaRead(0x7B, 0x21, 0x0A, dm100, 1);
var reply = FinsSlaveHandler.Handle(model, read);
var parsed = FinsMessage.ParseResponse(reply, 0x7B, 0x01, 0x01, expectedDataLength: 2);
t.Equal("1234", Convert.ToHexString(parsed.Data), "the modeled DM word is returned");
```

- [ ] **Step 2: 实现 slave model/handler 接口**

Simulator project 只依赖 Domain/Driver 的错误与基础契约及 protocol codec，不依赖 Host 或 Transport：

```xml
<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup><RootNamespace>Uic.Sim.Fins</RootNamespace></PropertyGroup>
  <ItemGroup>
    <ProjectReference Include="..\Uic.Domain\Uic.Domain.csproj" />
    <ProjectReference Include="..\Uic.Driver\Uic.Driver.csproj" />
    <ProjectReference Include="..\Uic.Codec.Fins\Uic.Codec.Fins.csproj" />
  </ItemGroup>
</Project>
```

`FinsSlaveModel.NodeAddress` 默认 1，TCP handshake 与 UDP FINS header 都使用它；模型对 `(areaCode, wordAddress)` 存 `ushort`，对 bit address 提供 bit 读写；公开 `SeedWord(FinsAddress, ushort)` / `SeedBit(FinsAddress, bool)` / `WordAt(FinsAddress)` / `BitAt(FinsAddress)` 与原子 `RequestCount`，并提供 `ForcedEndCode`、`ReplySidOverride`、`DropNextResponses`、`CloseTcpAfterNextResponse`、`TcpResponseChunkBytes` 五个测试注入点。`FinsSlaveHandler.Handle(model, finsFrame)` 只实现 0101/0102；bit mode 每 bit 读/写一个 `00`/`01` byte；严格检查请求长度、area code、地址范围、count、payload 长度，按 MRES/SRES 返回错误，不自动补齐或截短。

- [ ] **Step 3: 跑纯函数 tests 转绿**

Run: `./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter fins/slave_`
Expected: word/bit 与 end-code cases 全绿。

- [ ] **Step 4: 独立扰动 bit addressing**

将 FINS bit area response 错当 word area 返回，只跑 `fins/slave_round_trips_bit_read_write`，确认位值断言 FAIL；恢复。

- [ ] **Step 5: build + commit**

完整 build exit=0；commit `fins(sim): 增加内存区模型与 FINS 命令 handler`。

---

## Task 6：FINS TCP/UDP slave servers

**Files:**
- Create: `src/Uic.Sim.Fins/FinsTcpSlaveServer.cs`, `src/Uic.Sim.Fins/FinsUdpSlaveServer.cs`
- Create: `src/Uic.Sim.Fins/FinsSlaveServer.cs` (starts both adapters on the same numeric port)
- Test: `tests/Uic.Tests/Fins/FinsSlaveTests.cs`

- [ ] **Step 1: 写真实 socket red tests**

注册 `fins/slave_udp_serves_one_datagram`、`fins/slave_tcp_allocates_node_and_serves_frames`、`fins/slave_tcp_handles_partial_reads`。TCP server 的 input path 用小块读取模拟调用端 fragmented writes，output path 用 `TcpResponseChunkBytes=3` 分块写响应。例如 UDP 测试发送由纯 codec 构造的 FINS 帧并验证回包：

```csharp
await using var server = FinsSlaveServer.Start(port: 0, model: model);
using var udp = new UdpClient(AddressFamily.InterNetwork);
var request = FinsMessage.BuildMemoryAreaRead(
    sid: 0x7B, targetNode: 1, sourceNode: 2, address: dm100, count: 1);
await udp.SendAsync(request, new IPEndPoint(IPAddress.Loopback, server.Port), t.Ct);
var received = await udp.ReceiveAsync(t.Ct);
var response = FinsMessage.ParseResponse(received.Buffer, 0x7B, 0x01, 0x01, expectedDataLength: 2);
t.Equal("1234", Convert.ToHexString(response.Data), "UDP slave returns the seeded word");
```

TCP partial-read 测试对握手 request frame 分两次 `NetworkStream.WriteAsync`，随后读取 server response，再发 command-2 frame；断言响应是 command 3 且 FINS SID/data 正确。

- [ ] **Step 2: 实现双 transport server**

`FinsSlaveServer.Start(port, model)` 在 loopback 同一数字端口分别启动 `FinsTcpSlaveServer` 与 `FinsUdpSlaveServer`；`port=0` 时先绑定 TCP 获取实际端口，再让 UDP 绑定同一端口。TCP adapter 要求先接 node-address command 0、回 command 1（server node 取 `model.NodeAddress`），再接 command 2 FINS frame 并用 command 2 回 FINS response（解析失败时回 command 3 error notification）；UDP adapter 每个 datagram 直接交给 handler（response source node 同样取 model）。Aggregate 的 `Port` 返回两种 transport 共用的端口；Shutdown 取消 accept/receive 并 await 所有 client tasks。

- [ ] **Step 3: 跑 slave TCP/UDP tests 转绿**

Run: `./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter fins/slave_`
Expected: 同一测试端口上的 TCP、UDP server 都完成读写。

- [ ] **Step 4: 独立扰动 TCP handshake**

删除 server 的 command-0 node allocation 分支，只跑 `fins/slave_tcp_allocates_node_and_serves_frames`，确认 handshake assertion FAIL；恢复。

- [ ] **Step 5: build + commit**

完整 build exit=0；commit `fins(sim): 增加 FINS TCP 与 UDP 从站`。

---

## Task 7：Driver 单点读写、Probe 与重连

**Files:**
- Create: `src/Uic.Driver.Fins/FinsDaq.cs`, `src/Uic.Driver.Fins/FinsFactory.cs`
- Modify: `src/Uic.Host/Program.cs`, `src/Uic.Host/Uic.Host.csproj`
- Create: `tests/Uic.Tests/Fins/FinsLoopbackTests.cs`
- Modify: `tests/Uic.Tests/Fins/FinsBasicsTests.cs`
- Modify: `tests/Uic.Tests/Program.cs`

- [ ] **Step 1: 写真实 loopback red tests**

注册 `fins/factory_is_registered_in_host`、`fins/driver_probe_reads_cio_zero`、`fins/driver_reads_words_over_udp`、`fins/driver_reads_words_over_tcp`、`fins/driver_reads_tcp_partial_frames`、`fins/driver_writes_word_and_bit`、`fins/driver_udp_timeout_is_scoped`、`fins/driver_reconnects_tcp_session`、`fins/driver_rejects_wrong_sid`、`fins/driver_maps_remote_end_codes`。通过 `FinsFactory` → `FinsDaq` → `DaqSession` 使用真实 loopback server。

先写测试；新类型缺失时按 §0 的 TDD scaffolding rule 补最小可编译 surface，再运行定向用例确认 runtime RED。

`fins/factory_is_registered_in_host` 调用真实 `Program.CreateDaqs()` 并断言 `TryGet("fins", out factory)` 成功且 `factory.Protocol == "fins"`，避免只在测试里手动 `new FinsFactory`、生产 registry 漏注册。

`fins/driver_reads_tcp_partial_frames` 必须将 `model.TcpResponseChunkBytes=3`，确保 client 的 header/payload `ReadExactlyAsync` 真实跨多次读完成；普通 `driver_reads_words_over_tcp` 使用默认一次写。`fins/driver_reads_words_over_udp` 的端到端断言形状：

```csharp
private static (Channel Channel, Device Device) Setup(
    string transport, int port, int sourceNode, int targetNode) => (
    new Channel
    {
        Id = "fins-ch", Protocol = "fins", Transport = transport,
        Host = "127.0.0.1", Port = port,
        Timeout = TimeSpan.FromMilliseconds(700),
        ConnectTimeout = TimeSpan.FromSeconds(2),
    },
    new Device
    {
        Id = "fins-device", ChannelId = "fins-ch",
        Labels = new Dictionary<string, string>(StringComparer.Ordinal)
        {
            ["sourceNode"] = sourceNode.ToString(),
            ["targetNode"] = targetNode.ToString(),
        },
        Points = new List<Point>(),
    });

var model = new FinsSlaveModel();
model.SeedWord(FinsAddress.From(PointAddress.Register("DM", 100)), 0x1234);
await using var server = FinsSlaveServer.Start(port: 0, model: model);
var (channel, device) = Setup("udp", server.Port, sourceNode: 2, targetNode: 1);
await using var session = new DaqSession(new FinsFactory().Create(device, channel), "fins");
var point = new PointRef("dm100", "DM:100", DataType.UInt16, DataFormat.ABCD, 1);

var samples = await session.ReadAsync(new[] { point }, t.Ct);
t.Equal(QualityType.Normal, samples[0].Quality, "FINS/UDP word read");
t.Equal(4660d, samples[0].Value!.AsNumber(), "DM word value");
```

- [ ] **Step 2: 实现 Driver 内部请求通道**

`FinsDaq : DaqAbstract<FinsDaq,FinsBasics>` 内部只暴露 Snet `IDaq`；`FinsFactory.Protocol == "fins"`，`Create` 使用 `FinsBasics.From` 与 `FinsDaq.InstanceAsync`。将工厂在 `Program.CreateDaqs` 注册，并注册 FINS loopback tests。`EnsureLinkAsync` 对 TCP 建 stream 并运行一次 W421 handshake：校验 response command/error/node 范围，将 auto-allocated source node 保存在连接状态中（不改 immutable Basics）；关闭/重连后清空并重新握手。UDP 打开 datagram stream。`RoundTripAsync` 串行分配 SID、封装请求、按 transport 收完整 frame、检查 SID/MRC/SRC 与返回长度。

- [ ] **Step 3: 实现 Probe、Read、Write**

`OnAsync` 只读 CIO:0 一个 UInt16；word Read/Write 用 `FinsMessage` + `ValueCodec`；`.bit` 只允许 Bool 标量；写入异常逐点返回，读组级超时保留当前 Driver 约定。`OffAsync` 幂等关闭 TCP/UDP stream。
`driver_udp_timeout_is_scoped` 先让 server 丢弃一条 UDP 回包，断言单个点为 timeout/Exception；`driver_reconnects_tcp_session` 在 server 回完一帧后关闭 TCP client，断言下一次读重新握手后成功。

- [ ] **Step 4: 跑 driver loopback tests 转绿**

Run: `./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter fins/driver_`
Expected: TCP/UDP 探活与读写、重连、错误质量映射通过。

- [ ] **Step 5: 扰动 SID 与 TCP reconnect**

删除响应 SID 比较，只跑 `fins/driver_rejects_wrong_sid` 确认失败；另将重连复用旧 TCP stream，只跑 `fins/driver_reconnects_tcp_session` 确认失败；分别恢复。

- [ ] **Step 6: build + commit**

完整 build exit=0；commit `fins(driver): 实现 FINS 会话与单点读写`。

---

## Task 8：连续地址窗口与数值数组

**Files:**
- Modify: `src/Uic.Driver.Fins/FinsDaq.cs`
- Create: `src/Uic.Driver.Fins/FinsReadWindow.cs`
- Test: `tests/Uic.Tests/Fins/FinsLoopbackTests.cs`

- [ ] **Step 1: 写窗口红测**

注册 `fins/read_adjacent_words_in_one_request`、`fins/read_does_not_merge_across_gap_or_area`、`fins/read_splits_at_word_limit`、`fins/read_adjacent_bits_in_one_request`、`fins/reads_numeric_array_with_value_codec`。每个 simulator model 暴露 `RequestCount`，对相邻同区点断言一次请求，对跨 gap/area 断言分开请求。

相邻 word 测试使用真实 session，并验证返回点位值与单次命令数：

```csharp
model.SeedWord(FinsAddress.From(PointAddress.Register("DM", 100)), 0x1234);
model.SeedWord(FinsAddress.From(PointAddress.Register("DM", 101)), 0x5678);
var points = new[]
{
    new PointRef("a", "DM:100", DataType.UInt16, DataFormat.ABCD, 1),
    new PointRef("b", "DM:101", DataType.UInt16, DataFormat.ABCD, 1),
};
var samples = await session.ReadAsync(points, t.Ct);
t.Equal(2, samples.Count, "both points are returned");
t.Equal(1, model.RequestCount, "adjacent words share one 0101 request");
```

- [ ] **Step 2: 实现窗口规划接口**

```csharp
internal sealed record FinsReadWindow(
    byte AreaCode, bool IsBit, int StartWord, int StartBit,
    int ItemCount, IReadOnlyList<(PointRef Point, int OffsetInWindow)> Points);
```

word 点占 `ValueCodec.ElementBytes(type) * point.Elements / 2` words；bit 点占一个 bit。`OffsetInWindow` 的单位为 word mode 下的 word、bit mode 下的 bit。只将“当前窗口末地址 == 下一个点起始地址”、area code 相同且 word/bit mode 相同的点并窗；分别限制 499 words / 998 bits；任何 gap、重叠、超限或 area/mode 变化都开始新窗。

- [ ] **Step 3: 实现窗口读回填**

对每窗发一次 0101，要求 data 长度与窗口精确一致；按 `OffsetInWindow` 切出每个点的数据，word 点经 `ValueCodec.Decode(raw,type,byteOrder,count)`，bit 点按每 bit 一个 FINS byte 生成 `DataValue.Boolean`。一个窗口失败只标坏该窗内点。

- [ ] **Step 4: 跑窗口/数组 tests 转绿**

Run: `./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter fins/read_`
Expected: 相邻合并、gap 隔离、499-word 分片、bit 合并与数组数值断言全绿。

- [ ] **Step 5: 独立扰动窗口语义**

把连续条件从 `nextStart == currentEnd` 改为 `nextStart >= currentEnd`，只跑 `fins/read_does_not_merge_across_gap_or_area`；把 word span 算成点数而非 ValueCodec word width，只跑 `fins/reads_numeric_array_with_value_codec`；分别确认 FAIL 并恢复。

- [ ] **Step 6: build + commit**

完整 build exit=0；commit `fins(driver): 合并连续 FINS 读取窗口`。

---

## Task 9：`uic sim` 双传输端到端集成

**Files:**
- Modify: `src/Uic.Host/Simulator.cs`, `src/Uic.Host/Cli.cs`, `src/Uic.Host/Program.cs`
- Modify: `src/Uic.Host/Uic.Host.csproj` (add `Uic.Sim.Fins` reference; Driver reference lands in Task 7)
- Modify: `src/Uic.Config/DemoConfig.cs`
- Create: `tests/Uic.Tests/Fins/FinsSimModeTests.cs`
- Modify: `tests/Uic.Tests/Program.cs`

- [ ] **Step 1: 写 sim mode red test**

新增 `fins/sim_mode_demo_config_reads_tcp_and_udp_points`：启动 `Simulator` 的实际 port=0 监听器，以 `DemoConfig.Build(enableLocalFins:true, finsPort: simulator.FinsPort)` 生成一条 TCP 设备和一条 UDP 设备；`FinsFactory`/`DaqSession` 分别读取 word、bit 与数组点并断言每点 `QualityType.Normal` 与 seed 值。

```csharp
await using var simulator = new Simulator(
    port: 0, s7Port: 0, bacnetPort: 0, mcPort: 0, finsPort: 0,
    log: NullLogger.Instance, period: TimeSpan.FromMilliseconds(50));
simulator.Start();
var document = DemoConfig.Build(enableLocalFins: true, finsPort: simulator.FinsPort);
var finsDevices = document.Devices.Where(d => d.ChannelId.StartsWith("fins-", StringComparison.Ordinal)).ToArray();
t.Equal(2, finsDevices.Length, "demo has one TCP and one UDP FINS device");

foreach (var device in finsDevices)
{
    var channel = document.Channels.Single(c => c.Id == device.ChannelId);
    await using var session = new DaqSession(
        new FinsFactory().Create(device, channel), channel.Protocol);
    await session.ProbeAsync(t.Ct);
    var points = device.Points.Select(p => PointRef.Of(device, p)).ToArray();
    var samples = await session.ReadAsync(points, t.Ct);
    t.Equal(points.Length, samples.Count, $"{channel.Transport} returns every point");
    foreach (var sample in samples)
        t.Equal(QualityType.Normal, sample.Quality, $"{channel.Transport}/{sample.PointId} quality");
}
```

- [ ] **Step 2: 增加 CLI 和 Simulator 参数**

`CliOptions.SimFinsPort` 默认 `9601`；解析 `--fins-port <n>` 与 `--fins-port=<n>`，Usage 帮助显示该选项。`Simulator` 创建 `FinsSlaveServer`，持有 `FinsSlaveModel`，种入 DemoConfig 地址并与现有脉搏泵同源更新；Dispose 时关闭 TCP 与 UDP server。

- [ ] **Step 3: 扩展 DemoConfig 与驱动注册**

`DemoConfig.Build` 增加可选 `enableLocalFins`/`finsPort` 参数；启用时新增 `fins-tcp-1` 与 `fins-udp-1` 两条 channel/设备，labels 使用 `targetNode=1`、TCP `sourceNode=0`、UDP `sourceNode=2`。两设备都定义相同的 `DM:100` UInt16、`CIO:0.0` Bool 与 `DM:200` 两元素 UInt16Array；Simulator 在 TCP/UDP 共用模型中种相同值。`Program.RunAsync` 把 `SimFinsPort` 传给 `Simulator`（driver registry 已在 Task 7 注册）。

- [ ] **Step 4: 跑端到端测试转绿**

Run: `./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter fins/sim_mode_demo_config_reads_tcp_and_udp_points`
Expected: TCP/UDP 两套真实本机从站、主站、示例配置都读到各自 seed 值。

- [ ] **Step 5: 扰动 sim wiring**

将 DemoConfig TCP channel port 改成 UDP-only server port 的错误值或不传 simulator port，只跑本测试，确认 Probe/读超时 FAIL；恢复。

- [ ] **Step 6: build + commit**

完整 build exit=0；commit `fins(sim): 接入 TCP/UDP FINS uic sim 演示`。

---

## Task 10：文档、全量回归与基线

**Files:**
- Modify: `docs/protocol-status.md`
- Modify: `docs/configuration.md`
- Modify: `docs/architecture.md`
- Modify: `docs/implementation-notes.md`
- Modify: `docs/testing.md`
- Modify: `docs/requirements-traceability.md`
- Modify: `README.md`

- [ ] **Step 1: 文档按 spec 更新**

protocol-status §1 将 FINS 标为已实现，summary 区区分「IEC104 仍不做」与「FINS 为 Wave 2 已落地」，§2.7 增能力表并标注 §4.2 路线图项已实现；configuration 记录 `labels.targetNode/sourceNode` 和地址语法；architecture/README 更新 codec/driver/sim 三行；implementation-notes 从待做协议清单移除 FINS；traceability 更新 FINS 的现有 FR-CFG/FR-SDK 扩展说明，不新造 PRD FR 编号。

- [ ] **Step 2: 重跑完整构建和两套全量测试**

Run build command from §0；然后：

```bash
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --opcua
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --list | grep '^fins/'
```

Expected: build exit=0；默认/`--opcua` 0 failed；用 `--list` 实际计数并记录所有 FINS case 名。

- [ ] **Step 3: 更新 testing.md 基线与扰动表**

用上一步实际输出替换基线，记录 FINS tests 的 codec、driver、sim mode 数量与关键独立扰动；不要从预估数或旧 BACnet baseline 推算最终全量数字。

- [ ] **Step 4: 文档自检**

Run: `git diff --check`；将计划/traceability/protocol status 内所有新 `fins/...` 引用与 `--list` 输出逐名核对。确认无引擎/cache/北向/UI 文件变化。

- [ ] **Step 5: commit**

提交 `fins(docs): 同步 FINS 能力与测试基线`。不 push。

---

## 收尾检查

- [ ] 工作树干净；Task 1–10 各有一个中文 commit，spec/plan 也有自己的提交。
- [ ] 默认全量与 `--opcua` 均以本轮真实输出为准；未 push。
- [ ] 新增的 `fins/*` 名称均存在于 `--list`，文档无悬空测试引用。
- [ ] 所有新增断言都有独立扰动失败证据，测试恢复后重新构建并跑全量。
