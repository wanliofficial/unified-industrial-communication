# 西门子 S7-200 PPI 实施计划

6 个任务（spec 已提交），每任务独立扰动验证，build 退出 0，一任务一中文提交，不 push。
复用 `Uic.Codec.S7` 的应用层作业，只新增 PPI 链路层与地址入口。

## 任务 1：codec 层 — 链路帧 + FCS + 地址 + 事务编排

新项目 `src/Uic.Codec.Ppi/`（引用 `Uic.Domain` + `Uic.Driver` + `Uic.Codec.S7`）：
- `PpiConstants.cs`：`ProtocolName = "siemens-ppi"`、`SD=0x68`/`SD1=0x10`/`ED=0x16`、
  `FcRead=0x6C`/`FcWrite=0x7C`/`FcData=0x08`/`FcConfirm=0x5C`/`Ack=0xE5`/`AckAlt=0xF9`、
  `MaxStation=126`/`DefaultStation=2`/`DefaultMaster=0`、`MaxReadBytes=208`/
  `MaxWriteBytes=208`、`DefaultRetries=3`/`DefaultTimeoutMs=1000`；区码引用
  `S7Constants`（Input/Output/Flag/DataBlock）+ `AreaAnalogIn=0x06`/`AreaAnalogOut=0x07`。
- `PpiFcs.cs`：`SumCheck(span)`（累加和 mod 256；与 S7-200「偶校验」口径一致，
  **不是**异或）。
- `PpiFrame.cs`：
  - `EncodeRead(s7job, da, sa)` / `EncodeWrite(s7job, da, sa)`：`68 LE LER 68 DA SA
    6C/7C [s7job] FCS 16`；LE=DA..末数据字节数（=整帧−6），FCS=同段累加和 mod 256。
  - `EncodeConfirm(da, sa)`：`10 DA SA 5C FCS 16`（FCS=DA+SA+5C mod 256）。
  - `Decode(frame)`：`PpiFrameResult`——`Data(Fc, S7Job)` / `Ack(E5|F9)` /
    `Short(DA,SA,FC)`；校验 LE 自洽、FCS、ED==16；坏帧抛 `DriverException.ProtocolError`。
- `PpiAddress.cs`：`Parse(text)` → `S7Address`（§1.5 区码映射：V/84+DB1、M/83、I/81、
  Q/82、AI/06、AQ/07）+ `Describe()`；`VB/VW/VD`/`MB/MW/MD`/`IB/IW`/`QB/QW`/`AIW/AQW`
  前缀只影响语义、字节偏移取数字；`.bit` 0–7；表外区（SM/S/T/C/HC）/越界 bit/
  AI·AQ 位访问 → `DriverException.Address`。
- `PpiTransaction.cs`：纯函数编排——`ReadSteps(s7job, da, sa)` 返回
  `[JobFrame(read), ConfirmFrame]`；`WriteSteps(...)`；`ResponseNeedsConfirm(bytes)`
  （首字节 `E5/F9` → 需确认；`68` 数据帧 → 直接用，一阶段兼容）。

黄金帧：见 spec §3（读 VB100 `… 8B 16`、读 VW100 `… 8C 16`、读 M10.0 `… B5 16`、
确认 `10 02 00 5C 5E 16`、读响应 `… 5D 16`、写 VB100=12 `… BF 16`）。

## 任务 2：驱动 — 标签、会话、读写、两段式事务

新项目 `src/Uic.Driver.Ppi/`（引用 `Uic.Codec.Ppi` + `Uic.Codec.S7` + `Uic.Transport`）：
- `PpiBasics.cs`：标签 `stationNo`(2)/`masterNo`(0)/串口参数（缺省 187500-8-even-1）/
  `retries`(3)/`timeoutMs`(1000)/`maxReadBytes`(208)/`maxWriteBytes`(208)/
  `probeAddress`(VW0)；`Channel` 视图（串口或 TCP 转串口）；`ParseAddress`。
- `PpiSerialBus.cs`：按串口路径复用 + 事务锁 + 帧间隔门控（35 bit 时间，按 baud
  折算）；与既有各串口总线表独立。
- `PpiDaq.cs`：`DaqAbstract<PpiDaq, PpiBasics>` 的 `On/Off/Status/Read/Write`：
  - `OnAsync`：开流 + 一次 `VW0` 读确认链路（无 COTP/PDU 协商）。
  - `ReadAsync`：逐点 `S7ReadItem`（`PpiAddress.Parse`），`S7Read.BuildRequest`
    → `PpiFrame.EncodeRead` → 两段式 → `S7Frame.Parse` + `S7Read.ParseResponse`
    → `ValueCodec.Decode(..., point.ByteOrder, ...)`；按 208 字节合并窗口切帧。
  - `WriteAsync`：`S7Write.BuildRequest` → `EncodeWrite` → 两段式（写回 E5）→
    `S7Write.ParseResponse` 质量码。
  - 地址错逐点标坏、链路级失败整轮 `Status=false`（同 `S7Daq`）。
- `PpiFactory.cs`：`Protocol = "siemens-ppi"`。
- `src/Uic.Host/Program.cs`：注册 `new PpiFactory()`；`ContractTests` 协议数 29 → 30。
- `src/Uic.sln` 手工插入 codec/driver 项目 + Host/tests 引用（新 GUID）。

## 任务 3：内置从站

新项目 `src/Uic.Sim.Ppi/`（引用 `Uic.Codec.Ppi` + `Uic.Codec.S7`）：
- `PpiSlaveModel.cs`：按区（V/I/Q/M 的字/位、AI/AQ 字）存值，种子/读写辅助。
- `PpiSlaveHandler.cs`：纯函数（PPI 作业帧 → PPI 响应帧）；校验 LE/FCS →
  外层 FC 读/写：读回 `E5`（由 stream 层发）→ 收确认后回数据帧(FC=08，rosctr=03)，
  写回收 `E5`；内层复用 `S7Read.ParseResponse`/`S7Write` 语义，越界/未知区
  按 S7 返回码回。
- `PpiStreamSlave.cs`：跑在任意 `Stream`（pty / TCP）上的两段式从站。
- `src/Uic.sln` 插入 + tests 引用。

## 任务 4：用例

`tests/Uic.Tests/Ppi/`：
- `PpiCodecTests.cs`：FCS 累加和（正/误）、LE 自洽、读/写作业帧黄金对拍、确认帧、
  读响应解析（rosctr=03）、链路帧解析（数据帧剥 S7、短帧、E5/F9、坏 FCS/坏 ED/坏
  LE 拒绝）、`PpiAddress`（V→DB1、M/I/Q、AI/AQ 字、bit、表外区/SM·T·C 拒绝、
  AI/AQ 位拒绝）、内层 S7 读/写请求与 `S7Read.BuildRequest` 一致、常量与手册一致。
- `PpiLoopbackTests.cs`：pty 读 `VW0`、写后读回、`VD100`、`M10.0` bit、`I0.0`/`Q0.0`、
  超 208 字节切帧、TCP 串口服务器形态；两段式时序 + 一阶段兼容各一条。
- `ContractTests.cs`：协议数 29 → 30；`Program.cs` 注册两个测试类；测试项目引用
  三个新项目。

## 任务 5：文档同步

`protocol-status.md` / `configuration.md` / `plc-vendor-gap-assessment.md` / `testing.md` /
`requirements-traceability.md` / `snet-integration-assessment.md` / `implementation-notes.md`：
- 协议数 29 → 30；西门子 PPI 页 ❌ → ✅（B 档 15 → 14 页、小计 25 → 24、A 档 2 → 3）。
- `configuration.md` 加 `siemens-ppi` 节（串口/TCP、`stationNo`/`masterNo`、串口参数、
  `retries`/`timeoutMs`、上限、地址语法 `V/M/I/Q/AI/AQ`、两段式、不支持项）。
- 全量基线两组据实填。

## 验收

- 无 `--opcua` / `--opcua` 全量据实填 `testing.md` 与 `requirements-traceability.md`。
- `contract/drivers_expose_registered_protocols` 协议数 30。
- 每处新增断言独立扰动验证（FCS 取反 / LE 少 1 / V 区码 84→83 / bit 掩码），
  sha256 复原；`dotnet build` 退出 0。
