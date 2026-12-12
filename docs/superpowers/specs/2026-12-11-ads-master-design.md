# ADS（Beckhoff TwinCAT）主站 · 设计

> **状态**：设计定稿（待实施计划拆分 Task）
> **上游 PRD**：`docs/03-product/01-prd.md` §4.2（协议条目：ADS）
> **关联**：路线图 `docs/03-product/07-roadmap.md` §4.2 协议行（ADS）
> **参照子项目**：FINS（`2026-12-11-fins-design.md`）、EtherNet/IP+CIP（`2026-12-11-ethernet-ip-cip-completion.md`）

本设计在既有 .NET 10 网关中**自研** Beckhoff TwinCAT **ADS（Automation Device Specification）**
主站，走 **AMS over TCP** 显式通道，经 `IDaq`/`DaqSession`/`addressName` 体系接入。
与 FINS/EIP 一致：纯函数编解码独立成 `Uic.Codec.Ads`，驱动 `Uic.Driver.Ads` 实现单一 `ads` `IDaq`，
从站 `Uic.Sim.Ads` 提供进程内 ADS 设备供真 TCP 回环与 `uic sim`；不改引擎/缓存/北向/UI。

---

## 1. 范围与边界

### 1.1 本期交付（In Scope）

| 能力 | 说明 |
|---|---|
| AMS/TCP 传输 | AMS over TCP（默认端口 **48898**），一条 TCP 连接承载多路 AMS 会话（按 AMS 端口区分） |
| AMS 头编解码 | 32 字节 AMS 头：NetId×2、Port×2、CommandId、StateFlags、DataLength、ErrorCode、InvokeId，多字节字段**小端** |
| 符号名寻址 | `addressName` = 符号名（如 `MAIN.Variable`、`GVL.MyArray[3]`），经 `GET_SYMHANDLE_BYNAME`(0xF003) 取句柄后按句柄读写 |
| Read / Write | 经 `READ/WRITE_SYMVAL_BYHANDLE`(0xF005) 按句柄读写值；标量/数组按 `DataType`+字节序编解码 |
| ReadWrite | `ADS ReadWrite`(0x0009)：一次请求内先写后读（写数据 + 读长度），用于「写命令字并读回状态」类点 |
| Read Device Info | CommandId `0x0001`：设备名（16B 定长）+ 版本号，用于 `GetBaseObjectAsync`/身份探活 |
| Read State | CommandId `0x0004`：AdsState(2B)+DeviceState(2B)，用于在线/运行状态探活与故障注入识别 |
| 句柄缓存与失效重建 | 符号名→句柄缓存；`0x711 SYMBOLVERSIONINVALID` 时释放旧句柄、重新 `GET_SYMHANDLE_BYNAME`、重读一次 |
| 值编解码 | 复用 `Uic.Driver.ValueCodec`；ADS 值为 PLC 原生**小端**，`DataFormat` 默认 `LittleEndian` |
| 真 TCP 回环 + `uic sim` | 进程内 ADS 从站（`Uic.Sim.Ads`），真套接字回环；`uic sim` 起示例 ADS 设备并注册 `ads` 驱动 |
| 从站故障注入 | 丢响应、错 InvokeId、返回 ADS 错误码、断连、TCP 分片写、句柄版本失效 |

### 1.2 明确不做（Out of Scope，后续 Wave）

- **AddNotification(0x0006)/DelNotification(0x0007)/DeviceNotification(0x0008)** 订阅推送：`SubscribeAsync`/`UnSubscribeAsync` 返回 `good`+空（与 FINS 的 UDP 同口径），不维持通知连接。
- **AMS/UDP**：只做 AMS/TCP；UDP 路由在多数 TwinCAT 默认关闭且不加密，本期不碰。
- **路由管理（AddRemoteRoute 等）**：跨网段/跨路由的手动路由添加不做；假定目标已在 TwinCAT 侧配好 route。
- **WriteControl(0x0005)** 写状态（重启/停 PLC）：不在点表写入路径内，不做。
- **符号浏览/上传（SymbolUpload, 0xF00B/F00C/F001..F008）**：在线变量树浏览属后续 Wave；本期只按 `addressName` 精确读写，`GetBaseObjectAsync` 仅回身份。
- **Sum Command（AMS 多请求聚合）**：ADS Sum Command 优化属后续 Wave；本期一次 AMS 请求一条服务。
- **写自动重试幂等**：ADS Write 无幂等标记，不自动重发（同 FINS 口径）；读在连接层失败重连重试一次。

### 1.3 与既有子项目的口径一致性

- 目标框架 `net10.0`，纯自研，不引第三方协议库（pyads/Beckhoff.Ads 等）。
- 错误统一 `DriverException(ErrorKind, protocol, op, msg)`；`ErrorKind` 映射集中在 codec 的 `AdsErrorCode`。
- 数值/数组复用 `ValueCodec`；`DataType.Int`=Int32/DINT，16 位 INT 用 `DataType.Short`。
- 测试用仓内自包含 runner；`addressName` 是协议私有文本，`PointRef.Address` 惰性解析。
- 单任务一 commit、中文 message、`git commit -F`；用户未要求不 push。

---

## 2. 协议事实（已核实，字节级）

来源：Beckhoff InfoSys「Index tables of the TwinCAT ADS system services」、ADS Return Codes、
TwinCAT 3 ADS Intro（TE1000）命令表、pyads 常量。

### 2.1 AMS/TCP 帧

```
┌────────────────────── AMS/TCP 头（6 字节）──────────────────────┐
│ Reserved (2B, 必须 0) │ Length (4B, 小端)                       │
└────────────────────────────────────────────────────────────────┘
   Length = 32（AMS 头）+ AdsData 字节数
```

- 默认端口 **48898**；`Reserved` 恒 0；`Length` 不含自身与 reserved 的 6 字节。
- AMS/TCP 无握手、无 magic：连接建立后即可发第一条 AMS 请求。

### 2.2 AMS 头（32 字节，其后紧跟 ADS 数据）

| 偏移 | 字段 | 长度 | 字节序 | 说明 |
|---|---|---|---|---|
| 0 | Target NetId | 6 | 字节数组 | 目标 AMS NetId（形如 `172.16.17.10.1.1`） |
| 6 | Target Port | 2 | 小端 | 目标 AMS 端口（TC3 PLC runtime1=851，runtime2=852，SystemService=10000） |
| 8 | Source NetId | 6 | 字节数组 | 源 AMS NetId |
| 14 | Source Port | 2 | 小端 | 源 AMS 端口 |
| 16 | CommandId | 2 | 小端 | 服务命令字（见 §2.4） |
| 18 | StateFlags | 2 | 小端 | 请求 `0x0004`；响应 `0x0005`（bit0=response） |
| 20 | DataLength | 4 | 小端 | ADS 数据长度（不含 32B AMS 头） |
| 24 | ErrorCode | 4 | 小端 | AMS 层错误；0=OK |
| 28 | InvokeId | 4 | 小端 | 请求/响应配对用，客户端递增 |

### 2.3 索引组/索引偏移（symbol 访问标准路径）

| IndexGroup | 值 | Access | 用途 |
|---|---|---|---|
| GET_SYMHANDLE_BYNAME | `0xF003` | R&W | 写=符号名(null 结尾)，读=4B 句柄(uint32) |
| READ/WRITE_SYMVAL_BYHANDLE | `0xF005` | R/W | IndexOffset=句柄，读写值 |
| RELEASE_SYMHANDLE | `0xF006` | W | 写 4B 句柄，释放 |
| SYM_INFO_BY_NAME_EX | `0xF009` | R | 符号元信息（浏览，本期仅占位常量） |

### 2.4 命令字与请求/响应体

- **Read(0x0002)** 请求：`IndexGroup(4) + IndexOffset(4) + Length(4)`；响应：`Result(4) + Length(4) + Data(n)`。
- **Write(0x0003)** 请求：`IndexGroup(4) + IndexOffset(4) + Length(4) + Data(n)`；响应：`Result(4)`。
- **ReadWrite(0x0009)** 请求：`IndexGroup(4) + IndexOffset(4) + ReadLength(4) + WriteLength(4) + WriteData(n)`；
  响应：`Result(4) + Length(4=ReadLength) + ReadData(n)`。
- **Read Device Info(0x0001)** 请求：无附加数据；响应：`Result(4) + Major(1) + Minor(1) + Build(2) + DeviceName(16)`。
- **Read State(0x0004)** 请求：无附加数据；响应：`Result(4) + AdsState(2) + DeviceState(2)`。

> 所有命令的 ADS 数据段前 4 字节 `Result`：值 0 表示该命令成功；非 0 为 ADS 返回码（见 §2.5），
> 与 AMS 头 `ErrorCode`（AMS 传输/路由层，如端口未开）是两个独立错误源。

### 2.5 ADS 返回码（Result / ErrorCode 常用值）

| 码 | 名称 | ErrorKind（驱动映射） | 说明 |
|---|---|---|---|
| 0x0 | — | — | 成功 |
| 0x6 | target port not found | `Connection` | 目标 AMS 端口未开 |
| 0x7 | target machine/route not found | `Connection` | 路由未配 |
| 0x701 | Service not supported | `Protocol` | 服务未支持 |
| 0x702 | Invalid index group | `Protocol` | 索引组非法 |
| 0x703 | Invalid index offset | `Protocol` | 索引偏移非法 |
| 0x704 | Invalid access | `Protocol` | 访问类型不符 |
| 0x705 | Invalid size | `Protocol` | 长度非法 |
| 0x710 | Symbol not found | `Protocol` | 符号名不存在 |
| 0x711 | Symbol version invalid | `Protocol`（触发句柄重建） | online change，需重建句柄 |
| 0x712 | Device invalid state | `Connection` | 设备状态非法 |

映射集中在 `AdsErrorCode`：码→`ErrorKind`；`0x711` 单独可被驱动识别以触发句柄重建（其余按 `Protocol`）。

---

## 3. 架构与模块

```
Uic.Codec.Ads   （纯函数，无 IO，引用 Domain/Driver）
  AdsConstants        命令字/StateFlags/索引组/长度/端口/MaxReadBytes
  AdsNetId            NetId 6B 文本 ⇄ 字节解析
  AdsAmsHeader        32B AMS 头组帧/解析（含小端字段）
  AdsSymbolAddress    addressName(符号名) → 句柄获取/读写请求体构造与响应解析
  AdsCommands         Read/Write/ReadWrite/ReadDeviceInfo/ReadState 请求/响应纯函数
  AdsErrorCode        Result/ErrorCode → ErrorKind 映射

Uic.Driver.Ads   （IDaq，引用 Codec.Ads + Domain + Driver + Transport + Snet）
  AdsBasics        channel/device → 运行参数（host/port/netid/amsport/sourceNetId/sourcePort）
  AdsFactory       注册 ID "ads"，创建 AdsDaq（单例池）
  AdsDaq           连接、InvokeId 配对、句柄缓存、Read/Write/ReadWrite、探活、IDaq 8 方法

Uic.Sim.Ads      （从站，引用 Codec.Ads）
  AdsSlaveModel    符号表(name→值/类型/版本)、句柄表、故障注入
  AdsSlaveHandler  按 CommandId 的纯函数服务（0x0001/0x0002/0x0003/0x0004/0x0009 + 0xF003/0xF005/0xF006）
  AdsSlaveServer   AMS/TCP 监听、按长度拼帧、InvokeId 回显/错配、分片写
```

依赖方向单向（与 FINS 一致）：`Codec.Ads → Domain, Driver`；`Driver.Ads → Codec.Ads, Domain, Driver, Transport, Snet.Model, Snet.Core`；
`Sim.Ads → Codec.Ads`；`Host → Driver.Ads, Sim.Ads`。

### 3.1 为什么句柄缓存在驱动、不在一处集中

ADS 符号访问是「两步」：`GET_SYMHANDLE_BYNAME`（名字→句柄）再 `READ/WRITE_SYMVAL_BYHANDLE`（句柄→值）。
句柄获取是每点一次额外往返，故驱动按 `addressName` 缓存句柄（`ConcurrentDictionary<string,uint>`），
一轮采集每点至多一次句柄请求（缓存未命中时）。`0x711` 在线变更使旧句柄失效：捕获该码→释放→重取→重读一次，
不向上抛（对上层是「换了一次路径仍读到新值」）。句柄缓存键必须含 `DeviceId`（单例池跨设备复用同型实例），
否则同地址两点串句柄——与 FINS `FinsBasics` 的 `DeviceId` 同理。

---

## 4. 地址与标签

### 4.1 addressName 语义

`addressName` = **符号名**，原样作为 `GET_SYMHANDLE_BYNAME` 的写数据（null 结尾 UTF-8）：
- 简单变量：`MAIN.Temp`、`GVL.Speed`
- 数组元素：`GVL.Arr[3]`
- 结构成员：`MainStruct.Field1`

不做 `area:offset` 结构化解析（`PointRef.Address` 惰性、仅 `Register` 类才解析，ADS 不触发该路径）。
类型来自点表的 `DataType`/`DataFormat`，不依赖符号类型信息（符号浏览属后续 Wave）。

### 4.2 值字节序

ADS 值为 PLC 原生**小端**。`AdsBasics` 默认 `DataFormat = LittleEndian`；
若点表显式给 `DataFormat`（如 BigEndian）则以点表为准并交由 `ValueCodec` 处理。
数组 `Count` 语义同 FINS：`ValueCodec.Decode(raw, type, order, count)`。

### 4.3 读长度

`Length`（Read 的读取字节数）= `ValueCodec.ElementBytes(type) × count`。
超过 `AdsConstants.MaxReadBytes`（默认 65535，可分片）时按元素边界分片循环读并拼接——
本期首版可直接一次性读（单变量/小数组），分片仅作为常量与占位，避免超大数组打爆 AMS 报文。

---

## 5. 驱动运行时行为

### 5.1 连接与会话

- 一条 TCP 连接（`IByteStream`）承载整个设备会话；采集循环串行复用，不每轮重连。
- `SourceNetId`/`SourcePort`：默认由 `AdsBasics` 从 host 推（NetId=host+`.1.1`，SourcePort 取一个非 0 非 851/852 的空闲口如 65534）；
  可被 channel/device 显式覆盖。`TargetNetId` 必填（=host 的 6B NetId），`TargetPort` 默认 851。
- 无握手（AMS/TCP 无节点握手，区别于 FINS TCP 的 W421）；连接建立即可发请求。

### 5.2 请求/响应配对（InvokeId）

- 客户端维护单调递增 `InvokeId`（从 1 起，避免 0）。
- 每条请求带唯一 InvokeId；驱动按 InvokeId 匹配响应（一条连接串行请求-等待，天然单飞）。
- 从站在 `ReplyInvokeIdOverride` 非空时回错 InvokeId，用于验证驱动「非本请求响应必须丢弃、继续等」的纪律。

### 5.3 探活

- `OnAsync`/`GetStatusAsync`/`GetBaseObjectAsync` 用 **Read State**（轻）或 **Read Device Info**（重，带身份）探活。
- `GetBaseObjectAsync` 回设备名/版本（Read Device Info）；失败按 `ErrorKind` 映射回 `OperateResult`。

### 5.4 句柄失效重建（0x711）

```
Read/Write by handle  →  Result == 0x711
  →  Write(RELEASE_SYMHANDLE, oldHandle)  （best-effort，失败忽略）
  →  ReadWrite(GET_SYMHANDLE_BYNAME, name) 取新句柄
  →  更新缓存
  →  重发一次 Read/Write by handle
  →  仍 0x711 或他错 → 上抛 DriverException
```

### 5.5 读写主循环（对齐 FINS CollectPoints）

- `ReadAsync`：按 `addressName` 分组，缓存未命中先取句柄；同句柄连续元素合并窗口（可选，首版逐点）；
  值用 `ValueCodec.Decode`；`details.AddressName` 覆盖 `Id`（同 FINS）。
- `WriteAsync`：取/缓存句柄 → `Write(0xF005, handle, bytes)`；不自动重试（无幂等）。
- 连接层失败（`ErrorKind.Connection`）：关流、重连、当前读重试一次（同 FINS 口径）。

### 5.6 Subscribe/UnSubscribe

返回成功空（不支持订阅，同 FINS UDP）。文档标注 `Subscribe` 为 no-op good。

---

## 6. 从站（Uic.Sim.Ads）

- **符号表**：`name → (bytes, DataType, version)`，预置若干符号（`MAIN.Temp` 等）。
- **句柄表**：`GET_SYMHANDLE_BYNAME` 分配单调递增句柄并登记 `name`；`RELEASE_SYMHANDLE` 删除。
- **服务**（`AdsSlaveHandler`，纯函数）：0x0001/0x0002/0xF005（按句柄）/0x0004/0x0009/0xF003/0xF006。
- **故障注入**（对齐 FINS 从站）：`ForcedResult`（非空时该命令返回此码且不回数据）、
  `ReplyInvokeIdOverride`、`DropNextResponses`、`CloseAfterNextResponse`、`TcpResponseChunkBytes`、
  `ForceSymbolVersionInvalid`（下一次 by-handle 读写返回 0x711）。
- **transport**：`AdsSlaveServer` 监听 AMS/TCP（默认 `--ads-port` 可配），按 AMS/TCP `Length` 精确拼帧，
  解析 AMS 头取 CommandId 分发，回响应时回填 AMS 头（StateFlags=0x0005、InvokeId 回显、ErrorCode=0）。

---

## 7. 错误处理与质量码

- ADS `Result`/`ErrorCode` 经 `AdsErrorCode` → `ErrorKind`；`ErrorKind` 缺失时回退 `Protocol`（同 FINS）。
- `0x711` 驱动内自愈（重建句柄重读）；其余错误码映射后按 `DriverException` 抛出/回 `OperateResult`。
- 点级失败回 `DataValue` 的 Quality：`good`/`bad` 映射沿用 `QualityMap`；整设备连接失败置该轮全部 `bad`。

---

## 8. 测试策略

| 层 | 用例（前缀 `ads/`） | 要点 |
|---|---|---|
| 编解码 golden | `ads/netid_roundtrip`, `ads/ams_header_golden`, `ads/read_request_golden`, `ads/write_request_golden`, `ads/readwrite_request_golden`, `ads/device_info_response_golden`, `ads/read_state_response_golden` | 手算黄金帧逐字节 |
| 地址/句柄 | `ads/symhandle_byname_request_golden`, `ads/symval_byhandle_request_golden` | 0xF003/0xF005 体 |
| 错误码 | `ads/error_code_maps_kind`, `ads/symbol_version_invalid_is_rebuildable` | 表驱动 |
| 驱动 | `ads/factory_is_registered_in_host`, `ads/driver_probe_read_state`, `ads/driver_reads_symbol`, `ads/driver_writes_symbol`, `ads/driver_readwrite_command`, `ads/driver_reconnects_on_connection_error`, `ads/driver_rebuilds_handle_on_711`, `ads/driver_ignores_wrong_invoke_id` | 真回环 |
| 从站/回环 | `ads/loopback_read_write`, `ads/slave_returns_710_for_unknown_symbol`, `ads/slave_chunked_tcp_write`, `ads/slave_force_711_then_rebuild` | 真 TCP |
| sim mode | `ads/sim_mode_lists_device`, `ads/sim_mode_reads_symbol` | `uic sim` 列表+读 |

- 每条新增断言独立扰动（改坏→只跑相关用例→FAIL→还原）；build 检查退出码。
- C# 测试在新类型不存在时不编译：测试源先写→最小 stub 使其编译→运行 RED→真实现→绿→扰动→提交。

---

## 9. 文件与模块职责

| 文件/项目 | 职责 |
|---|---|
| `dotnet/src/Uic.Codec.Ads/AdsConstants.cs` | 命令字、StateFlags、索引组、长度、默认端口、MaxReadBytes |
| `dotnet/src/Uic.Codec.Ads/AdsNetId.cs` | NetId 6B 文本 ⇄ 字节 |
| `dotnet/src/Uic.Codec.Ads/AdsAmsHeader.cs` | 32B AMS 头组帧/解析（小端字段） |
| `dotnet/src/Uic.Codec.Ads/AdsSymbolAddress.cs` | 符号名 → GET_SYMHANDLE/读写请求体与响应解析 |
| `dotnet/src/Uic.Codec.Ads/AdsCommands.cs` | Read/Write/ReadWrite/ReadDeviceInfo/ReadState 请求响应纯函数 |
| `dotnet/src/Uic.Codec.Ads/AdsErrorCode.cs` | Result/ErrorCode → ErrorKind |
| `dotnet/src/Uic.Driver.Ads/AdsBasics.cs` | channel/device → 运行参数及回落 |
| `dotnet/src/Uic.Driver.Ads/AdsFactory.cs` | 注册 ID `ads` 并创建 `AdsDaq` |
| `dotnet/src/Uic.Driver.Ads/AdsDaq.cs` | 连接、InvokeId 配对、句柄缓存、读写、探活、IDaq |
| `dotnet/src/Uic.Sim.Ads/AdsSlaveModel.cs` | 符号表/句柄表、故障注入 |
| `dotnet/src/Uic.Sim.Ads/AdsSlaveHandler.cs` | 按 CommandId 的纯函数服务 |
| `dotnet/src/Uic.Sim.Ads/AdsSlaveServer.cs` | AMS/TCP 监听、拼帧、InvokeId 回显/错配、分片写 |
| `dotnet/src/Uic.Host/{Program,Cli,Simulator}.cs`、`dotnet/src/Uic.Config/DemoConfig.cs` | 驱动注册、`--ads-port`、`uic sim` ADS 示例 |
| `dotnet/tests/Uic.Tests/Ads/*.cs`、`Program.cs`、`Uic.Tests.csproj`、`uic.sln` | 测试注册/引用 |

---

## 10. 文档基线（收尾同步）

`dotnet/docs/testing.md`（新增「子项目 4：ADS」）、`protocol-status.md`（新增 ADS 行/节）、
`configuration.md`（`ads` 标签/地址/不支持项）、`requirements-traceability.md`（FR-COL ADS 行）。
最终基线在 Task 末实测，不引用中间数字。
