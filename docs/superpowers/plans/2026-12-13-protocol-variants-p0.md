# P0 · Part A 实施计划：Modbus 传输矩阵（UDP / RTU-over-TCP / ASCII-over-TCP）

> 上位依据：`docs/superpowers/specs/2026-12-13-protocol-variants-p0-design.md` §1。
> 纪律：每 Task 红→绿→独立扰动→build 退出码 0→中文 commit；不 push。

## 背景

现状 `ModbusLink { Tcp, Rtu, Ascii }`，`RtuFraming`/`AsciiFraming` 把分帧与串口绑死
（`SerialPortTable` / `SerialLease` / 3.5 字符静默）。本计划把它们改为依赖 `IFramingChannel`
抽象，从而让同一份 RTU/ASCII 帧逻辑跑串口或 TCP；再新增 UDP 的 MBAP-over-datagram。
**只新增分支，不改既有 TCP/RTU/ASCII 行为。**

产物：`modbus-rtu-over-tcp`、`modbus-ascii-over-tcp`、`modbus-udp` 三个新 `protocol`。

---

## Task 1：解耦分帧通道 + `modbus-rtu-over-tcp`

**Files**
- Modify: `dotnet/src/Uic.Driver.Modbus/ModbusFraming.cs`
- Modify: `dotnet/src/Uic.Driver.Modbus/ModbusBasics.cs`
- Modify: `dotnet/src/Uic.Driver.Modbus/ModbusFactory.cs`
- Modify: `dotnet/src/Uic.Host/Program.cs`（`CreateDaqs` 注册）
- Modify: `dotnet/tests/Uic.Tests/ContractTests.cs`（协议数 13→14，名单加 `modbus-rtu-over-tcp`）
- Add: `dotnet/tests/Uic.Tests/Modbus/ModbusVariantTests.cs`
- Modify: `dotnet/tests/Uic.Tests/Program.cs`（注册 `ModbusVariantTests.Register`）

**Step 1（红）** 新增 `ModbusVariantTests`：
- `modbus-rtu-over-tcp/rtu_frame_round_trip_over_stream`：用 `LoopbackStream`（responder 把收到的
  RTU 请求按 `ModbusRtuFrame.Build` 组一个合法读响应回灌）→ `StreamFramingChannel` → `RtuFraming`
  `RoundTripAsync` → 断言：写出的字节是 RTU 帧（站号+PDU+CRC，**无 MBAP 7 字节头**）、返回 PDU 正确。
- `modbus-rtu-over-tcp/basics_maps_transport_to_tcp`：`ModbusBasics.From(..., ModbusLink.RtuOverTcp).ToChannel()`
  → `Transport == "tcp"`、`Protocol == "modbus-rtu-over-tcp"`。
先跑 `--filter modbus-rtu-over-tcp/` 确认 FAIL（类型/成员不存在→编译失败也算红）。

**Step 2（绿）** 实现：
- `ModbusFraming.cs` 新增 `internal interface IFramingChannel`（`WriteAsync`/`ReadExactlyAsync`/`DiscardInBuffer`/
  `EnterAsync`/`Exit`/`WaitFrameGapAsync`/`DisposeAsync`）与两个实现：
  - `SerialFramingChannel`：包 `SerialLease`（互斥 + `MarkFrameEnd` + `WaitFrameGapAsync` + `DiscardInBuffer`）。
  - `StreamFramingChannel`：包 `IByteStream`（TCP），`Enter/Exit` 空实现、`WaitFrameGapAsync` 立即返回。
- `RtuFraming`/`AsciiFraming` 改为构造接收 `IFramingChannel`（保留 `(Channel, unitId)` 静态工厂内部建
  `SerialFramingChannel`），`RoundTripAsync` 用 `Enter/Exit`、`WaitFrameGapAsync`、`DiscardInBuffer`，不再直接碰 `SerialPortTable`。
- `ModbusLink` 增 `RtuOverTcp`；`ToChannel()`：`RtuOverTcp` → `transport="tcp"`；`CreateFraming()`：
  `RtuOverTcp` → `new RtuFraming(StreamFramingChannel(OpenTcp), unitId)`；`ProtocolOf` 加 `"modbus-rtu-over-tcp"`。
- `ModbusFactory.RtuOverTcp()`。
- `Program.CreateDaqs` 注册新工厂。
- `ContractTests` 13→14、名单加 id。

**Step 3（扰动）** 备份 → 把 `ProtocolOf(RtuOverTcp)` 改成返回 `"modbus-rtu"`，只跑
`modbus-rtu-over-tcp/basics_maps_transport_to_tcp` 确认 FAIL → 还原。
再把 `StreamFramingChannel.WaitFrameGapAsync` 改成 `Task.Delay(50ms)`？不必要——改为把 `RtuOverTcp`
的分帧错接成 `TcpFraming`（MBAP），跑 `rtu_frame_round_trip_over_stream` 确认 FAIL（写出多 7 字节）→ 还原。

**Step 4** build 退出码 0 → `git commit -F`（中文）→ `git log --oneline -1`。

---

## Task 2：`modbus-ascii-over-tcp`

**Files**：`ModbusBasics.cs`（`ModbusLink.AsciiOverTcp`）、`ModbusFactory.cs`、`Program.cs`、
`ContractTests.cs`（14→15）、`ModbusVariantTests.cs`（新用例）。

**Step 1（红）**
- `modbus-ascii-over-tcp/ascii_frame_round_trip_over_stream`：`LoopbackStream` responder 按
  `ModbusAsciiFrame.Build` 回 ASCII 帧 → `StreamFramingChannel` → `AsciiFraming.RoundTripAsync` → 断言
  写出以 `:` 开头、以 CRLF 结尾、返回 PDU 正确。
- `modbus-ascii-over-tcp/basics_maps_transport_to_tcp`。
先确认 FAIL。

**Step 2（绿）** `ModbusLink.AsciiOverTcp` → transport tcp + `AsciiFraming(StreamFramingChannel)`；
工厂 + 注册 + 契约 14→15。

**Step 3（扰动）** 把 `AsciiOverTcp` 错接到 `RtuFraming`，跑 `ascii_frame_round_trip_over_stream` 确认 FAIL
（期待的 `:` 起始字节对不上）→ 还原。

**Step 4** build 0 → commit。

---

## Task 3：`modbus-udp`

**Files**：`ModbusFraming.cs`（新增 `UdpFraming`）、`ModbusBasics.cs`（`ModbusLink.Udp` → transport udp）、
`ModbusFactory.cs`、`Program.cs`、`ContractTests.cs`（15→16）、`ModbusVariantTests.cs`。

**Step 1（红）**
- `modbus-udp/mbap_over_datagram_round_trip`：起一个进程内 UDP socket 从站（收到 MBAP 请求回 MBAP 响应，
  复用 `ModbusTcpFrame`），`UdpFraming.RoundTripAsync` → 断言返回 PDU、事务号匹配。
- `modbus-udp/basics_maps_transport_to_udp`：`ToChannel().Transport == "udp"`。
先确认 FAIL。

**Step 2（绿）** `UdpFraming`：`ByteStreams.OpenAsync(transport="udp")` → `UdpByteStream`；写 = MBAP 整帧；
读 = 收**一条数据报**（260 缓冲，`ReadAsync` 返回整条长度）→ `ModbusTcpFrame.Parse` → 事务/单元校验（与 TCP 同）。
`ModbusLink.Udp`、工厂、注册、契约 15→16。

**Step 3（扰动）** 把 `UdpFraming` 的读改成「先读 7 字节头再读 body」（像 TCP 那样），跑
`mbap_over_datagram_round_trip` 确认 FAIL（UDP 整条数据报被拆成两段读，超时/长度错）→ 还原。

**Step 4** build 0 → commit。

---

## 收口（Task 4，文档）

- `testing.md`：新增 `modbus-variants/*` 分组行与基线；`protocol-status.md` §1 Modbus 三行拆出
  `modbus-udp`/`modbus-rtu-over-tcp`/`modbus-ascii-over-tcp`；`configuration.md` `protocol` 列表加三个 id
  与 `transport` 说明；`requirements-traceability.md` FR-COL-02/01 补变体证据；`snet-integration-assessment.md`
  §3.4 Modbus 行从 ◐ 改 ✅（UDP/RTUOverTcp/ASCIIOverTcp 已补）。
- 全量基线实测 + build 0 + commit。

## 全局风险

- **既有 TCP/RTU/ASCII 回归**：Task 1 的重构必须保证既有 `loopback/*`、`serial/*` 全绿；这是本计划最大风险，
  所以 Task 1 单独提交、单独验证。
- **UDP 回环测试**：本机 UDP 回环稳定，但端口分配用 `0` 让系统选；从站绑定 `IPAddress.Loopback`。
- **`ContractTests` 计数**：每个 Task 都改一次计数，避免最后一个 Task 一次跳 3。
