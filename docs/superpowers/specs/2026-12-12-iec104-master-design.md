# IEC 60870-5-104（电力系统遥测/遥控）主站 · 设计

> **状态**：设计定稿（待实施计划拆分 Task）
> **上游 PRD**：`docs/03-product/01-prd.md` §4.2（协议条目：IEC 60870-5-104）
> **关联**：路线图 `docs/03-product/07-roadmap.md` §4.2 协议行（IEC 60870-5-104，P1）；协议目录
> `docs/02-synthesis/04-protocol-catalog.md`（IEC 60870-5-104：M/S/B、TCP、IOA 寻址）
> **参照子项目**：FINS（`2026-12-11-fins-design.md`）、ADS（`2026-12-11-ads-master-design.md`）

本设计在既有 .NET 10 网关中**自研** IEC 60870-5-104 **主站**，走 **TCP** 显式通道，网关作为
**控制站（主站 / client）**连接 RTU/子站（受控站 / server），经 `IDaq`/`DaqSession`/`addressName`
体系接入。与 FINS/ADS 一致：纯函数编解码独立成 `Uic.Codec.Iec104`，驱动 `Uic.Driver.Iec104`
实现单一 `iec104` `IDaq`，从站 `Uic.Sim.Iec104` 提供进程内 IEC 104 设备供真 TCP 回环与 `uic sim`；
不改引擎/缓存/北向/UI。

---

## 1. 范围与边界

### 1.1 本期交付（In Scope）

| 能力 | 说明 |
|---|---|
| **TCP 传输** | 一条 TCP 连接，默认端口 **2404**；TPKT（RFC 1006）4 字节头 + COTP class 0 分帧 |
| **COTP 建链** | 连上后发一次 COTP **CR**（Connection Request），收 **CC**；标准 src-tsap/dst-tsap = `0x0001` |
| **APCI 三帧** | I（编号信息，带 N(S)/N(R)）、S（编号监督，仅 N(R)）、U（未编号控制：STARTDT/STOPDT/TESTFR 的 act/con） |
| **STARTDT/STOPDT/TESTFR** | 连上发 STARTDT act、等 STARTDT con 才开始收发；STOPDT act 收 STOPDT con 收尾；TESTFR act/con 保活探测 |
| **总召唤** | 发 `C_IC_NA_1`（type 100，QOI=20 站召唤）取整站快照；按 CA 缓存，供点位批量读 |
| **过程信息读** | `M_SP_NA_1`（单点，type 1）、`M_ME_NA_1`（归一化测量值，type 9）、`M_ME_NC_1`（短浮点，type 13），值/质量/时标解析 |
| **写命令** | `C_SC_NA_1`（单点命令，type 45）、`C_SE_NC_1`（短浮点设定命令，type 50）；等激活确认（actcon）判成败 |
| **时钟同步** | `C_CS_NA_1`（type 103）+ CP56Time2a 时标；连上后可选下发（默认开） |
| **addressName** | `ca:ioa`：CA=公共地址（1..65534）、IOA=信息体地址（0..0xFFFFFF）；复用 `PointAddress.Register(area=ca, offset=ioa)` |
| **值字节序** | IEC 104 用「小端在前」（Mode 1），数值字段映射 `DataFormat.DCBA`；复用 `ValueCodec`，不写第二份数组字节序 |
| **质量码** | SIQ（单点）、QDS（测量值）逐位解码成 `QualityType`；IV/SB/NT/BL/OL 位语义 |
| **k/w 窗口（读方向）** | 维护 N(S)/N(R) 收发序号与自增；发送侧 k（未确认 I 帧上限）/w（确认前 I 帧数）约束本期按「单请求在途」轮询模型实现并在驱动内记录，不实现跨窗流水线 |
| **从站** | `Uic.Sim.Iec104`：TPKT/COTP/STARTDT/TESTFR + 总召唤快照 + 单点/设定命令执行 + 真 TCP 回环 |
| **uic sim** | CLI `--iec104-port` + DemoConfig `enableLocalIec104` 示例通道/设备；`Simulator` 起 IEC 104 从站 + 数据泵 |
| **探活** | `OnAsync` 建链 + STARTDT + 一次总召唤，确认整条路径（分帧 + APCI + ASDU + 值解码）通 |

### 1.2 明确不做（Out of Scope）

| 不做 | 原因 |
|---|---|
| **101（串口 FT1.2）** | 101 是另一套链路层帧，走串口；本期只做 104（TCP）。101 另立子项目。 |
| **反向传输 / 过程信息控制方向监控（types 21..40 反向）** | 主站只读/控，不接收反向数据。 |
| **双点 M_DP_NA_1（type 3）、步位 M_ST_NA_1（type 5）、归一化带时标等 40+ 类型** | 本期覆盖最常用的单点 + 归一化/短浮点测量 + 命令；其余类型按需扩展，不一次做全。 |
| **TCP 安全 TLS（IEC 62351）** | 标准明确安全机制超出范围；本期明文 TCP。 |
| **k/w 跨窗流水线 / 多请求在途** | 轮询模型单请求在途即可满足采集；流水线留后续。 |
| **跨连接多 CA 全量路由** | 一条连接可服务多 CA，但本期按 CA 分组读快照，不做网关级 CA 发现。 |
| **文件传输 / 参数载入 / 组召唤细分** | 不做。 |

---

## 2. 协议事实（字节级，黄金帧依据）

以下字段尺寸与码值均按 IEC 60870-5-104:2006+AMD1、其引用标准 IEC 60870-5-4（信息元素）、
Mode 1（`传输模式 1 = 小端在前`）核对。**所有多字节字段小端**（least significant octet first）。

### 2.1 分层与 TPKT/COTP

```
TCP
 └─ TPKT（RFC 1006，4 字节头：03 00 <len:2,大端,含自身>）
     └─ COTP class 0（连接：CR/CC；数据：DT 0xF0 0x80 + 用户数据）
         └─ APDU（0x68 <len:1> <APCI 4 字节> [<ASDU>…]）
             ├─ APCI：I/S/U 控制域（4 字节）
             └─ ASDU：应用服务数据单元
```

- **APDU 长度字段** = APCI(4) + ASDU 字节数，范围 4..253（整帧 0x68.. 最长 255）。
- **COTP CR**（主站发，标准 IEC 104 src-tsap/dst-tsap=0x0001、tpdu-size=1024）：
  `03 00 00 16 11 E0 00 00 00 01 00 C1 02 01 00 C2 02 01 00`（22 字节，TPKT len=0x0016=22）。
- **COTP CC**（子站回）：`03 00 00 16 11 D0 00 01 00 02 00 C0 01 0A C1 02 01 00 C2 02 01 00`（PDU type 0xD0）。
- **COTP DT**（承载 APDU）：`02 F0 80 <APDU>`，LI=2。

### 2.2 APCI（控制域 4 字节，第 1 字节最低两位判格式）

| 格式 | 判据 | 布局（4 字节） | 用途 |
|---|---|---|---|
| **I** | CF1 bit0=0 | `N(S)<<1, N(S)>>7, N(R)<<1, N(R)>>7` | 带 ASDU；收发序号各 15 位，模 32768 |
| **S** | CF1 最低两位=01 | `01 00, N(R)<<1, N(R)>>7` | 仅确认收到的 I 帧 |
| **U** | CF1 最低两位=11 | `<fn>, 00, 00, 00` | STARTDT/STOPDT/TESTFR 的 act/con |

U 帧功能码（CF1）：STARTDT act `0x07` / con `0x0B`；STOPDT act `0x13` / con `0x23`；
TESTFR act `0x43` / con `0x83`。

- 连上后数据传送未自动开始：默认 STOPDT 态；主站必须发 STARTDT act、收 STARTDT con 才收发 I 帧。
- 序号：建链/STARTDT 后 N(S)=N(R)=0；每发一个 I 帧 N(S)+1，每发一个 I/S 帧把 N(R) 设为「已正确收到的下一期望序号」。

**黄金帧 —— STARTDT act（APDU 层，TPKT 外层另加 4 字节）**

```
68 04 07 00 00 00
```

**黄金帧 —— STARTDT con（子站回）**

```
68 04 0B 00 00 00
```

**黄金帧 —— 首个 I 帧，N(S)=0、N(R)=0（空 ASDU 示例，len=4）**

```
68 04 00 00 00 00
```

### 2.3 ASDU 头（数据单元标识，固定 6 字节，其后跟信息体）

| 字段 | 尺寸 | 说明 |
|---|---|---|
| Type identification（TypeID） | 1 | 信息对象类型（见 §2.5） |
| Variable structure qualifier（VSQ） | 1 | bit7 = SQ（0=各对象各自 IOA，1=单对象+连续元素）；bit0..6 = 对象/元素数（1..127） |
| Cause of transmission（COT） | 2 | byte1 = 原因（bit0..5）+ P/N(bit6) + T(bit7)；byte2 = 发端公共地址（originator，通常 0） |
| Common address of ASDU（CA） | 2 | 站地址，**小端**；1..65534 为站地址，0xFFFF 为全局/广播 |
| 信息对象地址（IOA） | 3/对象 | 点位地址，**小端**；0..0xFFFFFF |

**COT 常用原因码**：1 周期；2 背景扫描；3 突发；4 初始化；5 请求/被请求；6 激活；
7 激活确认；8 去激活；9 去激活确认；10 激活终止；11 远程命令反馈；12 本地命令反馈；
20 站总召唤（inrogen）；21..36 组 1..16；44 类型未知；45 原因未知；46 CA 未知；47 IOA 未知。

**黄金帧 —— 总召唤请求 `C_IC_NA_1`（type 100，QOI=20，CA=1，IOA=0）**

```
ASDU：64 01 06 00 01 00 00 00 00 14
      |  |  |     |     |     └ QOI=0x14(20 站召唤)
      |  |  |     |     └ IOA=00 00 00（小端）
      |  |  |     └ CA=01 00（小端 =1）
      |  |  └ originator=00
      |  └ COT=06(激活)
      └ VSQ=01（SQ=0，1 对象）
APCI（I 帧 N(S)=0 N(R)=0）：68 0E 00 00 00 00
整 APDU：68 0E 00 00 00 00 64 01 06 00 01 00 00 00 00 14
TPKT： 03 00 00 14 68 0E 00 00 00 00 64 01 06 00 01 00 00 00 00 14
```

**黄金帧 —— 总召唤响应（过程信息，COT=20，含单点 M_SP_NA_1，IOA=1，SPI=ON）**

```
ASDU：01 01 14 00 01 00 01 00 00 01
      |  |  |     |     |     └ SIQ：bit0 SPI=1(ON)，其余质量位 0
      |  |  |     |     └ IOA=01 00 00（小端 =1）
      |  |  |     └ CA=01 00
      |  |  └ originator=00
      |  └ COT=14(20=站召唤)
      └ VSQ=01
整 APDU：68 0E 00 00 00 00 01 01 14 00 01 00 01 00 00 01
```

### 2.4 质量码 / 单点信息（SIQ / QDS，逐位）

| 位 | M_SP_NA_1 SIQ | M_ME_NA_1/NC_1 QDS | 含义 |
|---|---|---|---|
| bit0 | SPI（单点值 0/1） | OV（测量值溢出） | 值/溢出 |
| bit1..3 | 保留 | 保留 | — |
| bit4 | BL（阻塞） | BL（阻塞） | 阻塞 |
| bit5 | SB（替代值） | SB（替代值） | 替代 |
| bit6 | NT（非当前） | NT（非当前） | 非当前 |
| bit7 | IV（无效） | IV（无效） | 无效 |

映射到 `QualityType`：IV → `Bad`；NT → `Uncertain`（非当前）；SB/BL → `Uncertain`（替代/阻塞）；
全 0 → `Good`。驱动把过程信息值按质量码归一到 `RawSample` 的 `QualityType`。

### 2.5 过程信息 / 命令类型（本期覆盖）

| TypeID | 名称 | 信息元素 | 方向 | 读写 |
|---|---|---|---|---|
| 1 | M_SP_NA_1 单点 | SIQ（1B） | 监控 | 读 |
| 9 | M_ME_NA_1 归一化测量 | 值（2B）+ QDS（1B） | 监控 | 读 |
| 13 | M_ME_NC_1 短浮点测量 | 值（4B IEEE754 小端）+ QDS（1B） | 监控 | 读 |
| 45 | C_SC_NA_1 单点命令 | SCO（1B，bit0=SCS） | 控制 | 写 |
| 50 | C_SE_NC_1 短浮点设定命令 | 值（4B 小端）+ QOI（1B） | 控制 | 写 |
| 100 | C_IC_NA_1 总召唤 | QOI（1B） | 控制 | 总召唤 |
| 103 | C_CS_NA_1 时钟同步 | CP56Time2a（7B） | 控制 | 时钟同步 |

- **M_ME_NC_1 短浮点**：IEEE 754 单精度，**小端在前**（例：2340.5 → 线字节 `00 48 12 45`）。
- **M_ME_NA_1 归一化**：16 位有符号整数（scaled），小端。
- **C_SC_NA_1 的 SCO**：bit0 SCS（0 分/1 合），bit1..2 QU（选择/执行/闭锁），bit3 S/E。
- **C_SE_NC_1 的 QOI**：限定词，通常 0x00。

**黄金帧 —— 单点命令 `C_SC_NA_1`（type 45，合，CA=1，IOA=11）**

```
ASDU：2D 01 06 00 01 00 0B 00 00 01
      |  |  |     |     |     └ SCO：bit0 SCS=1(合)
      |  |  |     |     └ IOA=0B 00 00（=11 小端）
      |  |  |     └ CA=01 00
      |  |  └ COT=06(激活)
      └ VSQ=01
整 APDU：68 0E 00 00 00 00 2D 01 06 00 01 00 0B 00 00 01
```

**黄金帧 —— 短浮点设定命令 `C_SE_NC_1`（type 50，值 2340.5，CA=1，IOA=13）**

```
ASDU：32 01 06 00 01 00 0D 00 00 00 48 12 45 00
      |  |  |     |     |     |     └ QOI=00
      |  |  |     |     |     └ 值 00 48 12 45（2340.5 小端）
      |  |  |     |     └ IOA=0D 00 00（=13）
      |  |  |     └ CA=01 00
      |  |  └ COT=06
      └ VSQ=01
```

### 2.6 CP56Time2a（7 字节时标，IEC 60870-5-4 6.8）

| 字节 | 内容 | 位布局 |
|---|---|---|
| 0..1 | 毫秒（分钟内，0..59999） | 小端 16 位 |
| 2 | 分钟 + IV(bit7) | bit0..5 分钟，bit7 无效 |
| 3 | 小时 + SU(bit7) | bit0..4 小时，bit7 夏令时 |
| 4 | 日 + 星期 | bit0..4 日（1..31），bit5..7 星期（0/1..7） |
| 5 | 月 | bit0..3（1..12） |
| 6 | 年（2000 起，0..99） | bit0..7 |

**黄金帧 —— CP56Time2a（2025-09-21 11:37:00.000，IV=0，SU=0，周日 dow=7）**

```
00 00 25 0B F5 09 19
│  │  │  │  │  └ 年=0x19(25→2025)
│  │  │  │  └ 月=0x09(9)
│  │  │  └ 日=0x15(21) | 星期(7=周日)<<5 = 0xF5
│  │  └ 时=0x0B(11)，SU(bit7)=0
│  └ 分=0x25(37)，IV(bit7)=0
└ 毫秒=0x0000(0)，小端 16 位
```

编/解在 codec 测试里用「先编码再解码往返」+ 这条手算绝对帧双向钉死；IV=1 时分钟字节置 bit7，SU=1 时小时字节置 bit7。

### 2.7 k/w 窗口（IEC 60870-5-104 7.6）

- **k**：发送方允许的未确认 I 帧上限（默认 12，范围 4..127）。
- **w**：接收方须在收到 w 个未确认 I 帧后回确认（默认 8，范围 1..32767）。
- 本期主站是轮询模型（总召唤 → 收快照 → 读缓存），单请求在途：驱动内维护 N(S)/N(R) 计数与
  k/w 参数、按 k 限制未确认 I 帧、按 w 触发 S 帧确认；不实现跨窗多请求流水线（Out of Scope）。

---

## 3. 架构与模块

三新增程序集，与 FINS/ADS 完全同构；复用 `Uic.Driver/ValueCodec`、`Uic.Domain`、仓内传输
`IByteStream`。

```
Uic.Codec.Iec104（纯函数，无 I/O）
 ├─ Iec104Tpkt        TPKT 4 字节头编/解（大端长度）+ COTP CR/CC/DT 封解
 ├─ Iec104Apci        APCI I/S/U 帧编/解（N(S)/N(R)、U 功能码）
 ├─ Iec104Asdu        ASDU 头（VSQ/COT/CA/IOA 小端）+ 各类型信息体编/解
 ├─ Iec104Types       TypeID 常量 + 信息元素布局（SIQ/QDS/SCO/QOI）
 ├─ Iec104Cp56Time2a  CP56Time2a 时标编/解
 ├─ Iec104Address     ca:ioa ↔ (commonAddress, ioa)，复用 PointAddress
 └─ Iec104Quality     SIQ/QDS 位 → QualityType

Uic.Driver.Iec104（IDaq 驱动）
 ├─ Iec104Basics      运行时配置（DeviceId/Host/Port/Timeout/连不上重连）
 ├─ Iec104Factory     IDaqFactory（"iec104" 注册）
 └─ Iec104Daq         DaqAbstract<Iec104Daq,Iec104Basics>：
        OnAsync 建链(TPKT/COTP)+STARTDT+总召唤+时钟同步；OffAsync STOPDT+关链；
        ReadAsync 按 CA 总召唤取快照→逐点位映射；WriteAsync C_SC/C_SE 命令+等确认；
        收发序号/k-w；断链重连；探活

Uic.Sim.Iec104（从站，真 TCP 回环）
 ├─ Iec104SlaveModel  按 (ca,ioa) 存值/质量 + 命令应用 + 故障注入点
 ├─ Iec104SlaveHandler 请求→响应纯函数（总召唤快照/单点命令/设定命令/时钟同步）
 └─ Iec104SlaveServer TcpListener + COTP + STARTDT/TESTFR + 数据泵钩子

Uic.Host：CLI `--iec104-port`；DemoConfig `enableLocalIec104` 示例；Simulator 起从站+泵；
          Program.CreateDaqs 注册 Iec104Factory；ContractTests 期望协议数 12→13。
```

### 3.1 addressName 语义

`addressName = "ca:ioa"`，复用 `PointAddress.Register(area, offset)`：`Area = CA`（站地址字符串）、
`Offset = IOA`。例：`"1:2001"` = CA 1、IOA 2001。这与 Modbus/FINS 的 `area:offset` 寄存器寻址同构，
`AddressText.Parse` 直接解析，`Area`/`Offset` 拿来组 ASDU 的 CA/IOA 字段（均小端）。

- **类型**决定信息体解码：`Bool`→M_SP_NA_1（type 1）；`Int16`→M_ME_NA_1（type 9）；
  `Float`→M_ME_NC_1（type 13）。写命令：`Bool`→C_SC_NA_1（type 45）；`Float`→C_SE_NC_1（type 50）。
- **值字节序**：IEC 104 小端在前，配置 `byteOrder = dcba`（`DataFormat.DCBA`），驱动把它传给
  `ValueCodec.Decode/Encode`，不另写数组字节序实现。
- **数组**：IOA 顺序编址（VSQ SQ=1）下 `Count>1` 表示连续 IOA 的数组，或 VSQ 多对象；
  本期按「一个点位一个 IOA + 可选连续元素数组」处理，复用 `ValueCodec` 的 count 解码。

### 3.2 驱动读模型（总召唤快照）

IEC 104 主站读数据的惯用做法是发总召唤（C_IC_NA_1, QOI=20）让子站回整站快照，而非逐点读。
因此：

1. `OnAsync`/首次 `ReadAsync`：建链 → STARTDT →（可选）时钟同步 → 发一次总召唤。
2. 收子站回的 COT=20 过程信息 I 帧，累积到 `{ (CA,IOA) → (value, quality, ts) } 快照；
   **约定**：子站快照发完后回一个 S 帧表示「无更多数据」（仿真约定，见 §4.4），驱动据此判定快照收齐。
3. `ReadAsync(addresses)`：按 CA 分组，缺快照则按需重发总召唤；逐点位从快照取值；快照里没有的
   IOA 记坏点（Address 质量），不猜、不补。
4. 缓存带时戳；超过配置的陈旧间隔或显式刷新时重发总召唤（采集周期 `Interval`）。

写不经过快照：`WriteAsync` 直接发控制命令帧并等激活确认（actcon, COT=7 且 P/N=0 成功；P/N=1 或
IOA 未知 COT=47 记失败）。

### 3.3 驱动行为不变量

- **连接必须跨轮存活**：`Iec104Daq` 单例（DaqAbstract/InstanceAsync），TCP 连接与 N(S)/N(R)
  序号跨 `ReadAsync` 存活；断链在下次读时重连并重做 STARTDT（序号归零）。
- **写不自动重试**：IEC 104 命令有副作用（合闸/分闸），同一帧重发 = 两次命令，不做自动重试写。
  读/总召唤在链路断开时重连重试一次。
- **取消从接口层贯穿**：所有 `Async` 收 `CancellationToken`；`OperationCanceledException` 且
  `token.IsCancellationRequested` 时上抛，不当错误吞。
- **错误分类**：超时→`ErrorKind.Timeout`；连接拒/断→`ErrorKind.Connection`；分帧/类型/COT 非法→
  `ErrorKind.Protocol`；IOA/CA 越界或快照缺→`ErrorKind.Address`；配置缺字段→`ErrorKind.Unsupported`。
- **探活只读**：`OnAsync` 用一次总召唤探整条路径（分帧+APCI+ASDU+值解码），不写点位。

---

## 4. 从站（仿真）

### 4.1 内存模型

`Iec104SlaveModel` 按 `(int ca, int ioa)` 存单点 bool、测量值（Int16/Float）、质量码、时标；
`Seed*` 预置演示点位。`ApplyCommand` 处理 C_SC/C_SE（写值 + 记成功/失败）。故障注入点（仿 FINS）：

| 注入点 | 作用 |
|---|---|
| `ForcedCot` | 总召唤响应改回指定 COT（测驱动对异常原因的归类） |
| `DropNextIFrames` | 接下来 N 个 I 帧不回（测读超时/重连） |
| `CloseTcpAfterNextResponse` | 回一帧后主动断开（测驱动重连） |
| `ResponseChunkBytes` | I 帧分块写（测驱动 TPKT/COTP 分片重组） |
| `NegativeCommandConfirm` | 命令回 P/N=1 否定确认（测写失败路径） |

### 4.2 服务

`Iec104SlaveServer.Start(port=0)` 绑 `127.0.0.1` 系统分配端口，`Start()` 后回填 `Port`；每连接：
读 TPKT/COTP DT → 解 APDU → 分派：U 帧回对应 con；I 帧的 C_IC_NA_1 → 回总召唤快照（COT=20 过程
信息）+ 一个 S 帧结束；C_SC/C_SE/C_CS_NA_1 → 应用并回激活确认；TESTFR act → con。断线清理。

### 4.3 数据泵（Simulator 集成）

`Simulator` 起 IEC 104 从站，`Pump` 里按同一条脉搏更新演示点位的测量值/单点（与 Modbus/S7/FINS/ADS
曲线同源），让 `uic sim` 多协议曲线可对得上。

### 4.4 仿真约定（需在文档写明）

- **快照结束信号**：子站发完总召唤快照的所有 I 帧后，追加一个 **S 帧**（确认主站已发的 I 帧）作
  为「无更多数据」结束标记。真实设备靠 k/w 与时序隐式判定，仿真用显式 S 帧让驱动收帧判定确定化。
  驱动把「收到 S/U 帧」或「读空闲超时」都当作快照收齐。
- **QOI/CA/类型**：演示从站固定 CA=1，QOI=20；按 IOA 命中预置点位，未命中回 COT=47（IOA 未知）。

---

## 5. 错误码与质量映射

### 5.1 COT → ErrorKind（驱动读快照/命令）

| 场景 | 驱动归类 |
|---|---|
| 读/总召唤超时（子站无响应） | `Timeout` |
| TCP 拒连 / 连接被断 / STARTDT con 未收 | `Connection` |
| TPKT 长度非法 / APCI 格式非法 / TypeID 未知 / VSQ 越界 | `Protocol` |
| CA 未知（COT=46）/ IOA 未知（COT=47） | `Address` |
| 命令否定确认（actcon P/N=1） | `Protocol`（写失败，报告原因） |
| 配置缺 Host/CA/类型不支持 | `Unsupported`（构造期拒绝） |

### 5.2 质量码 → QualityType

| 条件 | QualityType |
|---|---|
| 全 0（无 IV/NT/SB/BL） | `Good` |
| IV=1 | `Bad` |
| NT=1（非当前） | `Uncertain` |
| SB=1 或 BL=1（替代/阻塞） | `Uncertain` |

### 5.3 驱动错误 → OperateResult/WriteResult

`ReadAsync` 返回 `OperateResult`，逐点 `AddressValue` 带 `QualityType` + 错误串（含原始 COT/IOA
便于排查）；链路级失败（连接/超时整轮）返回 `Status=false` 交上层重试，不污染缓存。
`WriteAsync` 返回 `WriteResult`，`.Ok`/`.Status` 按命令确认。

---

## 6. 测试策略（TDD，先红后绿 + 每断言独立扰动）

仓内自包含 runner（`tests/Uic.Tests`），用例前缀 `iec104/`。每个纯函数先写黄金帧断言、跑红、
实现、跑绿，再**独立扰动**（改坏→只跑相关用例确认 FAIL→还原），build 看退出码。

| 组 | 覆盖 |
|---|---|
| `iec104/tpkt_*` | TPKT 头编/解（大端长度含自身）、CR/CC/DT 封解、长度越界拒绝 |
| `iec104/apci_*` | I/S/U 帧编/解；N(S)/N(R) 15 位 + 位 0 判格式；U 功能码；序号回绕 |
| `iec104/asdu_*` | ASDU 头（VSQ/COT 含 P/N+T/CA/IOA 小端）；总召唤/单点/测量/命令/时钟同步信息体 |
| `iec104/cp56time2a_*` | CP56Time2a 编/解 + IV/SU 位 + 往返 |
| `iec104/quality_*` | SIQ/QDS 位 → QualityType |
| `iec104/address_*` | ca:ioa 解析 + 越界拒绝 |
| `iec104/slave_*` | 从站 handler：总召唤快照、命令应用、故障注入（纯函数层） |
| `iec104/loopback_*` | 真 TCP 回环：建链+STARTDT、总召唤读快照、写命令+确认、断链重连、分块重组、超时归类 |
| `iec104/sim_mode_*` | `uic sim`：DemoConfig 示例配置 → 从站 → 主站读一遍，多协议曲线同源 |

- **真回环**：用真 `TcpListener`/`TcpClient` + 端口取 0 系统分配，不用假字节流——只有真回环才
  能同时钉住 TPKT 大端长度、COTP 分片、STARTDT 握手、APCI 序号、总召唤收帧。
- **扰动纪律**：每个 Task 备份改点→只跑相关 `iec104/...` 子串用例确认 FAIL→还原；
  build `dotnet build ... -v q` 必须看退出码 0。备份放 `/tmp/opencode/*.bak`，还原用 python3 断言
  `count==1` 精确替换，不用 `git checkout --`。
- **契约测试**：`drivers_expose_registered_protocols` 期望 12→13、名单加 `iec104`（最后 Task 同步）。

---

## 7. 文件与模块职责

| 文件 | 职责 |
|---|---|
| `src/Uic.Codec.Iec104/Iec104Tpkt.cs` | TPKT 头 + COTP CR/CC/DT 封解（大端长度） |
| `src/Uic.Codec.Iec104/Iec104Apci.cs` | APCI I/S/U 编/解（序号/U 功能码） |
| `src/Uic.Codec.Iec104/Iec104Types.cs` | TypeID + VSQ/COT/CA/IOA 常量与位布局 |
| `src/Uic.Codec.Iec104/Iec104Asdu.cs` | ASDU 头 + 各类型信息体编/解 |
| `src/Uic.Codec.Iec104/Iec104Cp56Time2a.cs` | CP56Time2a 时标 |
| `src/Uic.Codec.Iec104/Iec104Quality.cs` | SIQ/QDS → QualityType |
| `src/Uic.Codec.Iec104/Iec104Address.cs` | ca:ioa ↔ (CA, IOA) |
| `src/Uic.Codec.Iec104/Iec104Constants.cs` | 端口 2404、APDU 上下限、k/w 默认、Mode 说明 |
| `src/Uic.Driver.Iec104/Iec104Basics.cs` | 运行时配置解析 |
| `src/Uic.Driver.Iec104/Iec104Factory.cs` | `IDaqFactory`（"iec104"） |
| `src/Uic.Driver.Iec104/Iec104Daq.cs` | IDaq 驱动主循环 |
| `src/Uic.Sim.Iec104/Iec104SlaveModel.cs` | 从站内存模型 + 命令应用 + 故障注入 |
| `src/Uic.Sim.Iec104/Iec104SlaveHandler.cs` | 请求→响应纯函数 |
| `src/Uic.Sim.Iec104/Iec104SlaveServer.cs` | TcpListener + COTP + STARTDT/TESTFR + 分派 |
| `src/Uic.Host/{Program,Cli,Simulator}.cs` + `src/Uic.Config/DemoConfig.cs` | sim/CLI 接线 |
| `tests/Uic.Tests/Iec104/*.cs` | 上述测试组 + `Program.cs` 注册 |

新增 3 个 project 需同步 `uic.sln` 3 处 + 测试 `.csproj` 加 3 个 `ProjectReference` + 测试
`Program.cs` 注册测试类。

---

## 8. 文档基线（最后一并同步）

- `protocol-status.md`：IEC 60870-5-104 从 §4.2「计划」移入「已实现」，列能力（TCP/TPKT/COTP、
  APCI I/S/U、STARTDT/STOPDT/TESTFR、总召唤、单点/测量读、单点/设定命令写、时钟同步、k/w 序号）。
- `testing.md`：顶部基线更新为实跑数字；增「子项目：IEC 60870-5-104 主站」小节（分层用例数 +
  扰动记录）；`iec104/*` 分组表行；`--filter iec104/` 条数。
- `configuration.md`：增 `iec104` 标签说明（host/port=2404、addressName=ca:ioa、byteOrder=dcba、
  总召唤周期、不支持项）。
- `requirements-traceability.md`：增 FR-COL IEC 104 行，Wave 2 协议计数 +1。
- `ContractTests.cs`：`drivers_expose_registered_protocols` 期望 12→13，名单加 `iec104`。
- 文档引用的每条用例名必须与 `new TestCase("iec104/...")` 注册一致（python3 双向校验）。

---

## 9. 实施顺序（plan 拆分 Task 的依据）

1. **codec 基础**：`Iec104Constants` + `Iec104Tpkt`（TPKT/COTP）+ 黄金帧。
2. **APCI**：`Iec104Apci` I/S/U 编/解 + 序号黄金帧。
3. **ASDU + 类型 + 质量 + 时标**：`Iec104Types`/`Iec104Asdu`/`Iec104Quality`/`Iec104Cp56Time2a` +
   黄金帧（总召唤/单点/测量/命令）。
4. **address + Basics + Factory**：`ca:ioa` + 配置 + 注册（红→绿→扰动）。
5. **驱动传输 + 连接生命周期**：TPKT/COTP 建链 + STARTDT + 序号 + 探活 + 重连。
6. **驱动读（总召唤快照）**：按 CA 分组、收帧判定、逐点映射、缺快照坏点、陈旧刷新。
7. **驱动写（命令 + 确认）**：C_SC/C_SE 编/解、等 actcon、否定确认失败、无自动重试。
8. **从站 + Simulator + CLI + DemoConfig + sim 模式 + 全量回归 + 文档基线**：收口四处文档 + 契约测试。

每个 Task 独立提交（中文 message），spec/plan 各一提交；不 push。
