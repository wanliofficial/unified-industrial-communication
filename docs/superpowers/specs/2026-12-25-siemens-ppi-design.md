# 子项目 · 西门子 S7-200 PPI 主站驱动设计

## 0. 背景与目标

`plc-vendor-gap-assessment.md` 把「西门子 PPI」一页列在 B 档（简单 ASCII 串行 /
一问一答）。它是 S7-200 CPU 串口编程口（RS-485）的私有协议：主从、令牌环，
`68` 变长帧 + 和校验、链路层 `DA/SA` 站号，应用层是 **S7 作业**（`32 01 00 00 …`
+ `04/05` 读写 + S7-Any 地址项）。

本仓库已有 `s7`（S7comm，S7-300/400/1200/1500 over TCP），但那是 **TPKT + COTP**
的以太网承载，与 PPI 的 RS-485 串行链路没有可复用的帧层。落地后 B 档里
「简单一问一答」只剩更小或 ROI 更低的项（PPI 是当前 B 档唯一明确列出的项）。

**关键复用点**：PPI 的应用层作业与 S7 **逐字节同构**。读 VB100 的一帧
`68 1B 1B 68 02 00 6C 32 01 00 00 00 00 00 0E 00 00 04 01 12 0A 10 02 00 02 00 01 84 00 03 20 …`
里的 S7 部分 `32 01 00 00 00 00 00 0E 00 00 04 01 12 0A 10 02 00 02 00 01 84 00 03 20`
正是本仓库 `Uic.Codec.S7` 的 `S7Read.BuildRequest` 产物（`S7Address(AreaDataBlock=0x84,
Db=1, ByteOffset=100)` + 2 字节读）。libnodave 注释亦确认「读 S7-200 的 VD 用
`daveReadBytes(dc, daveDB, 1, …)`」——**S7-200 的 V 内存 = area 0x84 + DB1**，
与现有 S7 区码完全一致。因此本驱动 = **复用 S7 应用层编解码 + 新增 PPI 链路层**。

**依据**：本仓库无法取得西门子保密的 PPI 规范（order number 6ES7 298-8GA00-8XH0，
NDA 后已绝版）。帧布局、字段取值、FCS、事务流程与示例均取自公开可核对的资料：
libnodave（开源参考实现，`nodave.h` 区码 + `testPPI.c` 用法）、以及逐字节拆解的
读写示例（含可手算验证的 FCS）。**所有帧常量都用 Python 独立复算 FCS 对拍**，
不靠「看起来对」。S7 应用层部分因与上仓库 `Uic.Codec.S7` 字节一致而直接复用，
不重复造轮子。

**目标**：新增协议名 `siemens-ppi`（RS-485 串行，或串口服务器转 TCP），实现
S7-200 的 **S7-Any 变量读 / 写**（`V`/`I`/`Q`/`M`/`AI`/`AQ` 区），链路层
`68` 变长帧 + 和校验 + 两段式事务（作业 → `E5` → 确认 → 数据）。

**非目标**（明确报错，不静默降级）：

- **S7-200 的 SM / S / T / C / HC 区**：SM（特殊内存，area 0x05）语义特殊、
  S/T/C（步进/定时/计数，area 0x04/0x1F/0x1E）是「位 + 当前值」复合体、
  HC（高速计数，area 0x1B）只读且 DWord。本版只做 `V/I/Q/M`（数据收集主力）
  与 `AI/AQ`（纯字读写），其余明确拒绝。T/C 的完整支持需要「位 + 当前值」的
  双解释，留待后续按需扩展。
- **半双工 / 令牌环多主**（`10` 短帧轮询、令牌传递、`E5`/`F9` 之外的令牌帧）：
  本版按「单一主站 + 若干从站」的轮询模型实现，不做多主令牌环。首帧寻呼
  （`10 02 00 49 4B 16`）可选，轮询已知站号不需要，本版不发。
- **STOP / RUN 命令**（`68 … 29 …` 停机、`… 14 …` 运行）：这是写 PLC 运行状态的
  运维命令，不在采集/写入点位的范围。
- **密码读取**（SMB 密码区 `05E0`）、**固件下载**（`1A`）、PLC-2/无保护读写。
- **自由口（Freeport）模式**：那是 S7-200 让 PLC 主动说 Modbus/自定义协议，
  与 PPI 互斥（同一端口），不是 PPI 本身。
- **PPI Over Ethernet / PROFINET**：那是 S7-1200/1500 的开放协议，走本仓库的 `s7`。

## 1. 协议口径

### 1.1 物理层与链路帧（PPI 变长帧，SD2）

RS-485 二线半双工，字符格式 **8 数据位 / 偶校验 / 1 停止位（8/E/1），LSB 先**，
波特率 9600 / 19200 / 187.5（S7-200 出厂默认 187.5）。字符间隔按 **35 bit 时间**
门控（9.6k 时 ≈3.65 ms，187.5k 时 ≈0.186 ms），这是「总线静默多久算一帧结束」。

```
SD LE LER SD DA SA FC [S7 应用载荷] FCS ED
```

| 字段 | 长度 | 值 | 说明 |
|---|---|---|---|
| `SD` | 1 | `68` | 起始定界符（变长帧） |
| `LE` | 1 | 计算 | 从 `DA` 到末数据字节的字节数（= 整帧长 − 6） |
| `LER` | 1 | 同 `LE` | 重复长度 |
| `SD` | 1 | `68` | 第二次起始定界符 |
| `DA` | 1 | 站号 | 目标（PLC）PPI 地址，通常 2–126；0 为广播 |
| `SA` | 1 | 站号 | 源（主站/PC）PPI 地址，通常 0 |
| `FC` | 1 | 见下 | 功能码 |
| 载荷 | n | — | 对读写命令，就是一段 **S7 作业**（`32 01 00 00 …`） |
| `FCS` | 1 | 计算 | `DA` 到末数据字节的**累加和 mod 256** |
| `ED` | 1 | `16` | 结束定界符 |

**功能码（FC）**：

| FC | 含义 |
|---|---|
| `6C` | 读变量（应用层 S7 READ，func `04`） |
| `7C` | 写变量（应用层 S7 WRITE，func `05`） |
| `08` | 从站回的数据（响应帧的外层 FC） |

**短帧（SD1，`10` 开头）**——用于主站确认 / 从站应答：

```
SD DA SA FC FCS ED        （SD=10, ED=16, FCS = DA+SA+FC mod 256）
```

| FC | 含义 |
|---|---|
| `5C` | 主站对 `E5` 的「请执行」确认 |
| `E5` | 从站「已收到命令」（单字节，无 ED） |
| `F9` | 从站「已收到命令」（单字节，另一种应答） |

### 1.2 两段式事务（PPI 主站标准流程）

PPI 的读写要**往复两次**才完成一次数据交换（比一问一答「较严谨，不易出错」）：

```
主站                                  从站(PLC)
  |  ① 作业帧  68 … FC=6C/7C … FCS 16  |-->
  |                                     | 校验命令
  |  <-- E5（已收到）                   |
  |  ② 确认帧  10 DA SA 5C FCS 16       |-->
  |                                     | 执行命令
  |  <-- 数据帧 68 … FC=08 … FCS 16     |   （读：含 S7 响应；写：再一个 E5）
```

- **读**：作业(FC=6C) → 等 `E5` → 发确认(FC=5C) → 等数据帧(FC=08)，数据帧里是
  S7 `04 01 …` 读响应，交 `Uic.Codec.S7` 的 `S7Read.ParseResponse` 解。
- **写**：作业(FC=7C) → 等 `E5` → 发确认(FC=5C) → 等 `E5`（写成功，无数据帧）。

**健壮性**：链路层对「作业发完后直接回了数据帧（FC=08），没有 `E5`/确认」的
**一阶段**从站也兼容——读到 `68` 数据帧就直接用，读到 `E5/F9` 才走确认。
（默认按两段式；一阶段兼容是为了对接不同 PLC 配置 / 不同 PC/PPI 电缆行为，
硬件验证后若确认本目标 PLC 恒为一阶段，可简化。）

### 1.3 FCS 与 LE 的精确口径（手算验证）

- **FCS** = 从 `DA`（含）到末数据字节（含，即 S7 作业最后一字节）的**算术累加和
  mod 256**。**不含** `SD/LE/LER/第二个 SD`，也**不含** `FCS` 自身。
- **LE = LER** = 上述同一段（`DA` 到末数据字节）的字节数。

手算验证（读 VB100 一帧，DA=02 SA=00 FC=6C，S7 载荷 24 字节）：

```
求和 = 02+00+6C + (32+01+00+00+00+00+00+0E+00+00+04+01+12+0A+10+02+00+02+00+01+84+00+03+20)
     = 0x6E + 0x1D = 0x8B
```

公开示例给该帧 FCS = `8B` ✓（`68 1B 1B 68 02 00 6C 32 01 00 00 00 00 00 0E 00 00
04 01 12 0A 10 02 00 02 00 01 84 00 03 20 8B 16`）。LE=`1B`=27 = DA(1)+SA(1)+FC(1)
+S7(24)，= 整帧 33 − 6 ✓。

### 1.4 应用层 = 复用 S7（关键决策）

PPI 读写命令的内层就是一段标准 S7 作业，本仓库 `Uic.Codec.S7` 已实现其装配与拆解：

- **读**：`S7Read.BuildRequest(pduRef, items)` 产 `32 01 00 00 … 00 0E 00 00 04 01
  <12 字节 S7-Any 项>…`；`S7Frame.Parse` + `S7Read.ParseResponse` 解响应。
- **写**：`S7Write.BuildRequest` / `S7Write.ParseResponse`。
- **地址项**：`S7ReadItem`（`12 0A 10 <type> <len16> <db16> <area> <addr24>`），
  与 `S7WriteItem.AsReadItem` 复用同一份 `S7Address` 编码。
- **响应质量码**：`S7Write.QualityFor(returnCode)`。

因此 `Uic.Codec.Ppi` **不重新实现 S7 作业编解码**，只做两件事：
1. **链路层**：把 S7 作业包进 `68 LE LER 68 DA SA FC … FCS 16`（`PpiFrame.Encode`），
   并解链路帧（`PpiFrame.Decode`，剥出内层 S7 作业 + 外层 FC）。
2. **地址入口**：`PpiAddress.Parse(text)` 把配置文本 `V100`/`M10.3`/`IW0` 翻成
   `S7Address`（区码映射见 §1.5），供驱动构造 `S7ReadItem`/`S7WriteItem`。

### 1.5 S7-200 区码映射（与 S7-300/400 的差异）

| 区文本 | 区码 | DB | 说明 |
|---|---|---|---|
| `V` / `VB` / `VW` / `VD` | `84`（DataBlock） | **1** | S7-200 的 V 内存 = DB1（libnodave 口径）。前缀 B/W/D 不影响字节偏移，只影响点位 `dataType` |
| `M` / `MB` / `MW` / `MD` | `83`（Flag） | 0 | 位存储区 |
| `I` / `IB` / `IW` | `81`（Input） | 0 | 过程映像输入 |
| `Q` / `QB` / `QW` | `82`（Output） | 0 | 过程映像输出 |
| `AI` / `AIW` | `06` | 0 | 模拟输入，字读写（本版只字、不位） |
| `AQ` / `AQW` | `07` | 0 | 模拟输出，字读写（本版只字、不位） |

区码 `81/82/83/84` 与 S7-300/400 一致；`06/07`（AI/AQ）是 S7-200 特有、
S7 驱动没有，但帧层格式相同，直接落进 `S7Address.Area` 即可。

**字节序**：S7-200 V 内存线上是**大端**（与所有 S7 一致）。多字节值按元素整段
解码（`ABCD` / 大端），沿用 S7 驱动的 `point.ByteOrder`（平台默认即大端，
与本线一致）。

### 1.6 地址语法（配置 `addressName`）

```
V100        V 内存字节 100（区 84/DB1，偏移 100）
VW100      V 内存字，起始字节 100（dataType 决定读几个字节）
VD100      V 内存双字，起始字节 100
V100.3     V 内存字节 100 的 bit 3
M10.0      位存储字节 10 的 bit 0
I0.0 / Q0.0 输入/输出位
IW0 / QB0  字
AIW0 / AQW0 模拟字
```

- 偏移 = 字节偏移（非字偏移）；`.bit` 可选 0–7。
- `V*` 恒映射到 DB1；`M/I/Q` DB=0；`AI/AQ` DB=0 且只支持字（bit 访问报错）。
- 表外区（`SM/S/T/C/HC`）、越界 bit、AI/AQ 的位访问一律 `address_error` 明确拒绝。

### 1.7 上限

- **读**：单帧读 ≤ **208 字节**（S7-200 PPI 单读上限，公开示例「最多 208 字节」；
  另有资料写 222，取保守值）。驱动按连续字合并窗口、超上限切帧。
- **写**：单帧写 ≤ 208 字节（同上，按值字节数切）。
- LE 字段 1 字节，理论上限 255；208 留足余量。

## 2. 项目与分层

复用现有 `s7` 驱动的骨架（`DaqAbstract` + `IByteStream` + `ValueCodec` +
逐点 `ByteOrder` + 逐项请求 / PDU 预算切片），只替换链路层与地址入口。

### 2.1 `src/Uic.Codec.Ppi/`（新，`Uic.Domain` + `Uic.Driver` + `Uic.Codec.S7` 引用）

- `PpiConstants.cs`：`ProtocolName = "siemens-ppi"`、`SD=0x68`/`SD1=0x10`/
  `ED=0x16`、`FcRead=0x6C`/`FcWrite=0x7C`/`FcData=0x08`/`FcConfirm=0x5C`/
  `Ack=0xE5`/`AckAlt=0xF9`、`MaxStation=126`、`DefaultStation=2`、
  `DefaultMaster=0`、`MaxReadBytes=208`、`MaxWriteBytes=208`、`Retries=3`、
  `TimeoutMs=1000`、区码常量（复用 `S7Constants` 的 `AreaInput/Output/Flag/DataBlock`）。
- `PpiFcs.cs`：`SumCheck(span)` = 累加和 mod 256；`FrameLength` 由 LE 推。
- `PpiFrame.cs`：
  - `EncodeRead(s7job, da, sa)` / `EncodeWrite(s7job, da, sa)`：套 `68 LE LER 68
    DA SA 6C/7C [s7job] FCS 16`（LE/FCS 由 §1.3 口径算）。
  - `EncodeConfirm(da, sa)`：短帧 `10 DA SA 5C FCS 16`。
  - `Decode(frame)`：识别 `68` 数据帧 → 返回 `(Fc, S7Job)`；识别 `10` 短帧 /
    `E5`/`F9` 单字节 → 返回 Ack 事件。校验 LE 自洽、FCS 正确、ED=16。
- `PpiAddress.cs`：`Parse(text)` → `S7Address`（区码映射 §1.5）+ `Describe()`
  （`V100`/`M10.0`/`AIW0` 形态）；表外区 / 越界 bit / AI·AQ 位访问拒绝。
- `PpiTransaction.cs`（可选，纯函数）：给定「作业 FC + 内层 S7 作业」，
  编排「作业帧 →（等 E5）→ 确认帧 →（等数据帧/E5）」的字节序列，供驱动调用、
  供测试断言。

### 2.2 `src/Uic.Driver.Ppi/`（新，`Uic.Codec.Ppi` + `Uic.Codec.S7` + `Uic.Transport` 引用）

- `PpiBasics.cs`：标签 `stationNo`(2)/`masterNo`(0)/`baud`(187500)/
  `dataBits`(8)/`parity`(even)/`stopBits`(one)/`retries`(3)/`timeoutMs`(1000)/
  `maxReadBytes`(208)/`maxWriteBytes`(208)/`probeAddress`(VW0)；串口或 TCP 的
  `Channel` 视图；`ParseAddress`（文本 → `S7Address`）。
- `PpiSerialBus.cs`：串口按路径复用 + 事务锁 + 帧间隔门控（35 bit 时间，按 baud
  折算）。与 `SerialPortTable`/`McSerialBusTable`/`Df1SerialBusTable` 各自独立，
  理由同前：不动现场验证过的路径（同一物理口只独占一种协议）。
- `PpiDaq.cs`：`On/Off/Status/Read/Write`（`DaqAbstract<PpiDaq, PpiBasics>`）。
  - `OnAsync`：开流（§1.2 两段式握手可选——S7-200 无 COTP/PDU 协商，探活用一次
    `VW0` 读确认整条链路通）。
  - `ReadAsync`：逐点 → `S7ReadItem`（`PpiAddress.Parse` → `S7Address`），
    `S7Read.BuildRequest` → `PpiFrame.EncodeRead` → 两段式事务 → `S7Frame.Parse`
    + `S7Read.ParseResponse` → `ValueCodec` 解码（`point.ByteOrder`）。
  - `WriteAsync`：`S7Write.BuildRequest` → `EncodeWrite` → 两段式（写） →
    `S7Write.ParseResponse` 质量码。
  - 地址错逐点标坏、链路级失败整轮回 `Status=false`（同 `S7Daq` 语义）。
- `PpiFactory.cs`：`Protocol = "siemens-ppi"`。
- `src/Uic.Host/Program.cs`：注册 `new PpiFactory()`。
- 解决方案（`dotnet/src/Uic.sln`）手工插入 codec/driver 两个项目 +
  Host / tests 引用（GUID 新分配）。

### 2.3 `src/Uic.Sim.Ppi/`（新，内置从站，仅仿真）

- `PpiSlaveModel.cs`：按区（V/I/Q/M 字 + 位、AI/AQ 字）存值，种子/读写辅助。
- `PpiSlaveHandler.cs`：纯函数（PPI 作业帧 → PPI 响应帧）：校验 FCS/LE →
  按外层 FC 走「读 → 回 E5、收确认 → 回数据帧(FC=08)/写 → 回 E5」两段式；
  内层解 `S7Read.ParseResponse` / `S7Write` 语义，越界/未知区按 S7 返回码回。
- `PpiStreamSlave.cs`：跑在任意 `Stream`（pty / TCP）上的从站，实现两段式
  应答时序（作业 → E5 → 确认 → 数据）。
- `dotnet/src/Uic.sln` 插入 + tests 引用。

## 3. 测试与验证口径

- **黄金帧**（均已用独立脚本按 §1.3 口径复算 FCS/LE 对拍；读 VB100 与写 VB100=12
  与公开示例逐字节一致，读 M10.0 与「读 M0.0」示例仅地址字段不同）：
  - 读 VB100（1 字节）：`68 1B 1B 68 02 00 6C 32 01 00 00 00 00 00 0E 00 00 04 01 12 0A 10 02 00 01 00 01 84 00 03 20 8B 16`
  - 读 VW100（2 字节）：`68 1B 1B 68 02 00 6C 32 01 00 00 00 00 00 0E 00 00 04 01 12 0A 10 02 00 02 00 01 84 00 03 20 8C 16`
  - 读 M10.0（位）：`68 1B 1B 68 02 00 6C 32 01 00 00 00 00 00 0E 00 00 04 01 12 0A 10 01 00 01 00 00 83 00 00 50 B5 16`
  - 主站确认：`10 02 00 5C 5E 16`
  - 读响应（VW0=FFFF，rosctr=03 Ack_Data）：`68 17 17 68 00 02 08 32 03 00 00 00 00 00 02 00 06 00 00 04 01 FF 04 00 10 FF FF 5D 16`
  - 写 VB100=12：`68 20 20 68 02 00 7C 32 01 00 00 00 00 00 0E 00 05 05 01 12 0A 10 02 00 01 00 01 84 00 03 20 00 04 00 08 12 BF 16`
  - 寻呼（不发，仅备查）：`10 02 00 49 4B 16`
- **codec 用例**（`PpiCodecTests`）：FCS 累加和（正/误）、LE 自洽、读/写作业帧
  黄金对拍、确认帧、链路帧解析（数据帧 FC=08 剥 S7、短帧、E5/F9、坏 FCS/坏
  ED/坏 LE 拒绝）、`PpiAddress`（V→DB1、M/I/Q、AI/AQ 字、bit、表外区拒绝、
  AI/AQ 位拒绝）、内层 S7 读/写请求字节与 `S7Read.BuildRequest` 一致、常量与
  手册一致。
- **回环用例**（`PpiLoopbackTests`）：pty 读 `VW0`、写后读回、`VD100`、
  `M10.0` bit、`I0.0`/`Q0.0`、超 208 字节切帧、TCP 串口服务器形态；两段式
  时序（作业→E5→确认→数据）与一阶段兼容路径各一条。
- **扰动验证**：改坏 FCS（累加和取反）、LE（少 1）、区码（V 的 84→83）、
  bit 掩码，各自只跑相关用例确认 FAIL → 还原 → sha256 复原。
- `ContractTests.cs`：协议数 29 → 30；`mc/profile_resolves_registered_protocols`
  若含协议数断言一并改；`Program.cs` 注册两个测试类。测试项目引用三个新项目。

## 4. 明确不做（重申）

半双工 / 多主令牌环、STOP/RUN、密码读取、固件下载、PLC-2 无保护读写、
SM/S/T/C/HC 区、AI/AQ 位访问、自由口模式、PPI Over Ethernet / PROFINET
（走 `s7`）。均在文档与驱动入口点名报错。

## 5. 落地顺序（一任务一提交，build 退出 0，自测全绿，不 push）

1. spec（本文）
2. plan
3. codec（`Uic.Codec.Ppi`：链路层 + FCS + 地址 + 事务编排，复用 S7 作业）
4. 驱动（`Uic.Driver.Ppi` + Host 注册 + sln + `ContractTests` 29→30）
5. 内置从站（`Uic.Sim.Ppi` + sln + tests 引用）
6. 用例（codec + 回环 + `Program.cs` 注册）
7. 文档同步（7 份，协议数 29→30；Siemens PPI 页 ❌→✅；B 档 15→14 页、
   小计 25→24、A 档 2→3）
