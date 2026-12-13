# 子项目 3 · P0：协议变体补齐（Modbus 传输矩阵 + 三菱 A-1E/FX + 西门子 PPI）设计

> 状态：设计稿，待复核 → 转实现计划。
> 上位依据：`dotnet/docs/snet-integration-assessment.md` §3.4 缺口矩阵（P0 一行）。
> 现状扫描：`dotnet/src/Uic.Driver.Modbus`（`ModbusFraming.cs` / `ModbusBasics.cs` / `ModbusFactory.cs`）、
> `dotnet/src/Uic.Codec.Modbus/Frames.cs`、`dotnet/src/Uic.Codec.Mitsubishi/*`、
> `dotnet/src/Uic.Codec.S7/S7Frames.cs`、`dotnet/src/Uic.Transport/ByteStreams.cs`、
> `dotnet/tests/Uic.Tests/ContractTests.cs`（协议数 13）。

## 0. 背景与目标

Snet 对齐后确认：已覆盖的 5 个厂商（西门子/三菱/罗克韦尔/欧姆龙/Modbus）都只做了**主变体**，
补齐变体是性价比最高的一块（复用既有 codec + `DaqSession`，只改「链路/帧格式分叉」）。
本子项目按 ROI 分三部分，**先做 A**（真变体、零新协议、低风险），B/C 是独立新协议、各自须对照
厂商手册逐字节确认后再单独落 spec→plan。

**目标**：新增以下 `channel.protocol`，全部纯自研、走既有 `IDaq`/`DaqSession`/`addressName`；
不引第三方库；不碰调度器、缓存、北向与 UI。

| 部分 | 新 protocol id | 性质 | 先做 |
|---|---|---|---|
| A | `modbus-udp` / `modbus-rtu-over-tcp` / `modbus-ascii-over-tcp` | 真变体（复用 Modbus codec，只解耦分帧×传输） | ✅ |
| B | `mitsubishi-a1e` / `mitsubishi-fx-serial` | 新帧格式（A-1E 与 FX 串口编程口协议） | 后续 |
| C | `s7-ppi` / `s7-ppi-over-tcp` | 新协议（S7-200 PPI） | 后续（遗留，先评估 ROI） |

## 1. Part A：Modbus 传输矩阵（本子项目主交付）

### 1.1 现状与症结

`ModbusLink { Tcp, Rtu, Ascii }`，`CreateFraming()` 直接返回 `TcpFraming`/`RtuFraming`/`AsciiFraming`。
症结：`RtuFraming`/`AsciiFraming` **把分帧与串口绑死**——它们内部 `SerialPortTable.AcquireAsync`
拿 `SerialLease`、用 `lease.Mutex`、`WaitFrameGapAsync(3.5 字符)`。要跑 RTU/ASCII over TCP，
帧格式不变，只是「字节从 TCP 流来」而非「从串口来」，且 TCP 有序可靠、不需要 3.5 字符静默。

### 1.2 目标：传输 × 分帧两维解耦

| `protocol` | `transport` | 分帧 | 说明 |
|---|---|---|---|
| `modbus-tcp` | tcp | MBAP | 既有 |
| `modbus-udp` | udp | MBAP | **新**：一条数据报即一整帧 |
| `modbus-rtu` | serial | RTU | 既有 |
| `modbus-ascii` | serial | ASCII | 既有 |
| `modbus-rtu-over-tcp` | tcp | RTU | **新**：RTU 帧过 TCP（串口设备挂 TCP 转换器） |
| `modbus-ascii-over-tcp` | tcp | ASCII | **新**：ASCII 帧过 TCP |

### 1.3 设计

引入「分帧通道」抽象 `IFramingChannel`（内部，`Uic.Driver.Modbus`）：

```csharp
internal interface IFramingChannel : IAsyncDisposable
{
    Task WriteAsync(ReadOnlyMemory<byte> data, CancellationToken ct);
    Task ReadExactlyAsync(Memory<byte> buffer, CancellationToken ct);
    void DiscardInBuffer();
    // 串行链路：真实互斥 + 3.5 字符静默；TCP 链路：立即完成、零静默。
    Task EnterAsync(CancellationToken ct);
    void Exit();
    Task WaitFrameGapAsync(CancellationToken ct);
}
```

- `SerialFramingChannel`：包 `SerialLease`（`Mutex` / `MarkFrameEnd` / `WaitFrameGapAsync` / `DiscardInBuffer`）。
- `StreamFramingChannel`：包 `IByteStream`（TCP）；`Enter/Exit` 空实现、`WaitFrameGapAsync` 直接返回。
- `RtuFraming` / `AsciiFraming` 改为**只依赖 `IFramingChannel`**（不再直接碰 `SerialPortTable`），
  于是同一份 RTU/ASCII 帧逻辑可跑串口或 TCP；`RtuOverTcp`/`AsciiOverTcp` 只是注入 `StreamFramingChannel`。
- UDP：新增 `UdpFraming`。MBAP 头/PDU 复用 `ModbusTcpFrame`，区别只在**读**——UDP 是数据报，
  `IByteStream.ReadAsync` 一次返回一整条报文，不「先读 7 字节头再读 body」。`UdpFraming` 用 260 字节
  缓冲收一条数据报，再 `ModbusTcpFrame.Parse` 取事务/单元/PDU，做与 TCP 相同的事务号/单元号校验。
- `ModbusLink` 增加 `Udp` / `RtuOverTcp` / `AsciiOverTcp`；`ModbusBasics.ToChannel()` 映射
  `transport`（udp / tcp / serial）；`ProtocolOf()` 与 `ModbusFactory` 增加对应工厂（`Udp()`/`RtuOverTcp()`/`AsciiOverTcp()`）。

### 1.4 约束与取舍

- **事务号仅 MBAP 有**：RTU/ASCII 没有事务号，over TCP 时迟到的旧响应会撞进下一次读——与串口
  同样的固有问题，靠「读前 `DiscardInBuffer` + 按功能码定长读」缓解，不引入私有序列号（会离开线协议）。
- **TCP 上不做帧间静默**：3.5 字符静默是 RS-485 半双工概念，TCP 有序可靠无碰撞，加了只是白等。
- **UDP 不重传**：UDP 丢包即失败进坏点，与 Modbus UDP 的固有取舍一致；不在此层做应用层重传。
- **地址/PDU/批量窗口/异常码分类全部复用现有 `ModbusCodec`**，变体只切「怎么收发一帧」。

### 1.5 测试

- 黄金帧：`modbus-udp/...` MBAP 分帧 + 一条数据报收齐；`modbus-rtu-over-tcp/...` RTU 帧过 TCP 流
  的定长读；`modbus-ascii-over-tcp/...` ASCII CRLF 过 TCP。
- 回环：复用既有 `Uic.Sim.Modbus`（TCP 从站）验证 RTU-over-TCP/ASCII-over-TCP（从站按对端帧格式应答）；
  UDP 回环用进程内 UDP 从站或假流。
- 每个新断言做独立扰动（改坏→只跑相关用例 FAIL→还原）。
- `ContractTests` 协议数 13 → 16，名单加三个新 id。

## 2. Part B：三菱 A-1E / FX 串口（新帧格式，后续）

### 2.1 A-1E（A-compatible 1E）

与 3E 同族（同一批 0x0401/0x1401 批量读/写命令、同一套软元件码表、`Uic.Codec.Mitsubishi.McAddress`
可直接复用），差异在**帧头**：1E 的站信息字段与长度字段口径与 3E 不同（3E 头 9 字节；1E 头更短、
I/O 号口径不同）。`addressName` 形态与 3E 一致（`D100`/`M10`），驱动层只多一个「帧头构造/解析」
分支。**字节级布局在实现前对照 MELSEC 手册逐字节确认**，不在此处臆造。
新 protocol id：`mitsubishi-a1e`（二进制；ASCII 形态视需求）。

### 2.2 FX 串口（编程口协议）

FX0/FX1/FX2/FX3U 的编程口协议（不是 MC 帧）：`0x02` 起始 + 命令（读 `0`/写 `1`）+ 软元件地址 +
数据 + `0x03` 结束 + 校验和（累加和取反），走 RS-422/485。`addressName` 复用 `D`/`M`/`X`/`Y` 软元件，
但地址编码（八进制 X/Y）与 MC 不同。新 protocol id：`mitsubishi-fx-serial`。
**字节级布局实现前对照 FX 编程手册确认**。

## 3. Part C：西门子 PPI / PPIOverTcp（遗留，先评估 ROI）

PPI 是 S7-200（已停产）的 RS-485 主站协议：`0x68` 起始 + 长度 + `0x68` + DST/DSAP/SSAP + 帧类型
（SD1/SD2）+ FCS + `0x16` 结束，有自己的「连接建立（Connect）/读写（Read/Write）/释放」会话。
S7-200 已停产多年、PPIOverTcp 现场罕见，**建议先评估现场需求再决定是否投**；真要做的化，
它是与 S7comm 平行的第二套 codec（不复用 `S7Frames`），工作量接近一个新协议。
新 protocol id：`s7-ppi` / `s7-ppi-over-tcp`。

## 4. 不包含

- 罗克韦尔 Micro800/DF1、欧姆龙 HostLink、全新厂商（Keyence/Delta/Panasonic…）—— 见 §3.4 矩阵，
  属后续子项目。
- 任何 3E/S7comm/Modbus 既有路径的行为变更（Part A 只新增分支，不改既有 TCP/RTU/ASCII 语义）。
- 新的字节序表达、新的 `DaqSession` 形态、调度器/缓存/北向改动。

## 5. 交付顺序

1. **Part A**：先解耦 `IFramingChannel`（既有 TCP/RTU/ASCII 回归不变）→ 加 `RtuOverTcp`/`AsciiOverTcp`
   → 加 UDP。每步红→绿→扰动→提交。
2. **Part B**：A-1E 先（复用 3E 大半），FX 串口后。
3. **Part C**：按 ROI 决定。
