# 子项目 2 · 任务 B：EtherNet/IP + CIP（罗克韦尔/AB）驱动设计

> 状态：设计稿，待复核 → 转实现计划。
> 上位依据：`dotnet/docs/protocol-status.md` §2 协议目录「EtherNet/IP + CIP（罗克韦尔/AB）主站，Wave 2」与 `requirements-traceability.md` FR-COL 表。
> 现状扫描：`dotnet/src/Uic.Driver.Mitsubishi/*`（最接近的「自有 TCP 帧 + 设备地址 + 批量窗口 + 单例会话」样板）、`dotnet/src/Uic.Codec.Mitsubishi/*`（黄金帧 + 纯函数编解码 + 地址解析 + 端码分类的样板）、`dotnet/src/Uic.Sim.Mitsubishi/McSlave.cs`（进程内从站回环样板）、`dotnet/src/Uic.Driver/{AddressText,PointAddress,DriverCore,ValueCodec,DaqSession}.cs`、`dotnet/src/Uic.Snet.Core/Abstract/DaqAbstract.cs`。

## 0. 背景与目标

子项目 2「自研补缺失协议驱动」已收口三菱 MC 3E（任务 A，标签对应提交 `ff4ce80`/`6343c72`）。本任务是子项目 2 的第二个协议：**EtherNet/IP + CIP（ControlLogix / CompactLogix / PLC-5 / SLC 500）主站**。

选它的理由已与用户确认：

- CIP 是「对象模型 + 报文路由」协议，与 MC 的「软元件 + 端码」是不同形状，补齐它能验证「不透明 `addressName` + 驱动自解析」这条主线不止一种协议形态；
- 罗克韦尔系在国内存量大，是工业网关的刚需；
- EtherNet/IP 封装层有明确的 24 字节头与握手（Register Session），帧级黄金帧与进程内从站回环都能逐字节做，符合仓库「黄金帧 + 回环 + 扰动」的测试纪律。

目标：新增 `channel.protocol = "ethernet-ip-cip"` 的纯自研主站驱动，走既有 `IDaq`/`DaqSession`/`addressName` 体系；不引任何 Snet NuGet 包、不引第三方 EtherNet/IP 库（如 cpppo/ethernet-ip）；不碰调度器、缓存、北向与 UI。

> **构建前提**：本设计在实现阶段的每一步都要求 `dotnet build uic.sln` 绿 + 相关用例绿。当前机器若缺少 .NET 10 SDK（`global.json` 钉 `10.0.403`），实现须等 SDK 挂回；本 spec 与实现计划本身是纯 markdown，可先落。

## 1. 范围

### 1.1 包含

- `Uic.Codec.EipCip`：
  - EtherNet/IP 封装头编解码（24 字节）；
  - Register Session 请求/响应；
  - SendRRData（Class 3 unconnected）与 UCMM（UDP 无连接）两条承载；
  - CIP 报文构造：服务码、路径段（逻辑段 + 符号/文件段）、数据类型标记字节 + 值；
  - 黄金帧（手算字节）+ 地址解析 + CIP general status → 质量码分类的纯函数。
- `Uic.Driver.EipCip`：`EipCipBasics` / `EipCipFactory` / `EipCipDaq : DaqAbstract<O,D>`（会话生命周期、句柄、读写、窗口、错误分类、断线重连）。
- `Uic.Sim.EipCip`：进程内从站（Identity 对象 + Tag Server 模拟 + TCP/UDP 服务），供回环。
- 方言解析：`IEipAddressParser` + 两实现——ControlLogix/CompactLogix 符号标签、PLC-5/SLC 500 文件地址，产出统一内部目标模型 `EipTarget`。
- `Program.CreateDaqs` 注册新工厂。
- 测试：`EipCip/EipCipCodecTests.cs`（黄金帧 + 地址 + status 分类）、`EipCip/EipCipLoopbackTests.cs`（主站↔从站）、方言两实现的地址解析各一组。
- 文档同步：`protocol-status.md`、`configuration.md`、`architecture.md`、`implementation-notes.md`、`testing.md`、`requirements-traceability.md`、`README.md`。

### 1.2 不包含（明确推迟）

- Class 1 I/O 连接（RPI 周期采样、生产者/消费者）。本版只做 Class 3（显式信息，客户端发起请求-响应）+ UCMM。这与本项目「按周期轮询取数」的采集主路径一致：CIP 显式信息由驱动按设备周期发起，不需要 Class 1 的订阅推送。
- Connected 传输（Large Forward Open / 连接 ID）。只做 unconnected SendRRData 与 UCMM。
- CIP 安全（CIP Security / TLS on 44818）、符号实例的在线枚举（ListServices 之外的动态发现）。
- 结构体 / UDT（用户自定义类型）、字符串数组的元素级读写（STRING 只做标量）。
- 消息路由器之外的 CIP 对象全集；本版只实现驱动实际用到的服务（ReadTag/WriteTag/ReadTagFragmented/WriteTagFragmented/GetAttributesSingle/GetAttributesAll）。
- 从站接入 `uic sim` 一键仿真与 `DemoConfig` 示例（库内从站先满足回环；`uic sim` 接线留后续，与 MC 任务 A 收尾时的处理一致）。

## 2. 协议口径

### 2.1 EtherNet/IP 封装头（24 字节，小端）

| 偏移 | 字段 | 长度 | 说明 |
|---|---|---|---|
| 0 | Command | 2 | `0x0063` ListIdentity / `0x0065` RegisterSession / `0x0066` UnRegisterSession / `0x006F` SendRRData / `0x0070` SendUnitData |
| 2 | Length | 2 | 命令专属数据长度（不含本 24 字节头） |
| 4 | Session Handle | 4 | RegisterSession 响应回读；UCMM 为 0 |
| 8 | Status | 4 | 0=成功；非零见 §2.5 |
| 12 | Sender Context | 8 | 原样回显，用于请求/响应配对 |
| 20 | Options | 4 | 0 |

- **RegisterSession**：命令数据 = 协议版本（`0x0001`，2B）+ 选项标志（`0x0000`，2B）。响应回 session handle + 实际协议版本。
- **SendRRData（0x006F）**：命令数据 = 接口句柄（4B，0）+ 超时（2B）+ 项计数（2B，恒 2）+ 「Null Address Item」（类型 `0x0000` 长度 0）+ 「Unconnected Data Item」（类型 `0x00B2` 长度 = CIP 报文长）+ CIP 报文。**注意**：`0x00B1` 是 Connected Data Item，`0x00B2` 才是 Unconnected；v1 用 `0x00B2`。
- **UCMM**：UDP，无 24 字节封装头，直接是 CIP 报文（用于无会话的读）。本版在驱动侧按需选择 UCMM 或已注册会话的 SendRRData；默认显式读走已注册会话 SendRRData，UCMM 用于「不建会话也能读一点」与回环的另一条路径。

### 2.2 CIP 报文（封装承载的有效载荷）

| 字段 | 说明 |
|---|---|
| Service Code | 1B：`0x4C` ReadTag / `0x4D` WriteTag / `0x52` ReadTagFragmented / `0x53` WriteTagFragmented / `0x01` GetAttributesAll / `0x0E` GetAttributesSingle |
| Path Size | 1B，以 16 位字为单位的路径长度 |
| Path | 逻辑段 + 符号/文件段（见 §2.3） |
| Request Data | 服务参数（ReadTag = `UINT(elements)`；WriteTag = `UINT(typeCode)` + `UINT(elements)` + 值；GetAttributes* = 无） |

响应：CIP 头（service | 0x80 表示响应）+ 保留字节 + 通用状态（1B）+ 附加状态尺寸（1B）+ 数据。ReadTag 的数据前 2 字节是类型码（UINT），其后是值字节。

### 2.3 路径段

- **逻辑段（Class 3 / 对象寻址）**：Class ID（段类型 `0x20`）、Instance ID（`0x24`）、Attribute ID（`0x30`）。用于 Identity 等标准对象。
- **符号段（Tag Server，段类型 `0x91`）**：后接 NUL 结尾的 ASCII tag 名（如 `Motor1.Run`）。ControlLogix/CompactLogix 用此段定位控制器标签。
- **文件段（PLC-5/SLC 500）**：元素/文件地址按 ControlLogix 的「文件:元素」符号段同样以 ASCII 表达（如 `N7:0`），由方言解析器归一。

> 路径段的具体编码（段类型字节、字节序、符号段长度前缀）以实现的黄金帧为准，spec 只锁定「两方言产出同一 `EipTarget`、编码器从 `EipTarget` 组路径」这一职责边界。

### 2.4 CIP elementary 数据类型 → DataType 映射

| CIP 类型 | 类型码 | 本项目 DataType |
|---|---|---|
| BOOL | 0xC1 | Bool |
| SINT | 0xC2 | 本项目无 Sbyte 标量 → 读取时拒绝并点名「SINT 无对应标量」（§8.1） |
| INT | 0xC3 | Short |
| DINT | 0xC4 | Int |
| LINT | 0xC5 | Long |
| USINT | 0xC6 | Byte |
| UINT | 0xC7 | Ushort |
| UDINT | 0xC8 | Uint |
| ULINT | 0xC9 | Ulong |
| REAL | 0xCA | Float / Single |
| LREAL | 0xCB | Double |
| STRING | 0xD0 | String（v1 只映射码，赋值/定长宽度不支持） |

> 类型码以 CIP Vol1 的 elementary type code 为准（与 pycomm3 `data_types` 同表），线上以 **2 字节 UINT 小端**出现（如 DINT = `C4 00`，REAL = `CA 00`）。早期草案误把 UINT/UDINT/ULINT 记为 0xD2/0xD3/0xD4，已按参考实现纠正为 0xC7/0xC8/0xC9。

- 数组：`EipTarget.Elements > 1` 时读/写 N 个元素，类型标记后跟 N 个标量；走 ReadTagFragmented/WriteTagFragmented 或驱动侧窗口。
- **不写第二份字节序实现**：CIP 数值字段小端，与 `ValueCodec` 的四态对齐方式与 MC 相同（先归一成「大端寄存器序列」或直接按标量交给 `ValueCodec`）。具体归一在实现时按 MC 的 `McWords.SwapInPlace` 同法处理，spec 只锁定「四态与数组仍在 `ValueCodec`」。
- SINT 这类本项目无对应标量的类型，映射策略在编码时钉死（默认拒绝或拓宽到 `Short`），文档写明，不静默塞进一个错的类型。

### 2.5 CIP general status → 错误分类

`0x00` 正常。其余按下表归类；**消息始终带原始 status 十六进制**，分类只决定质量码（沿用 MC §2.5 风格）：

| general status | 含义 | 分类 |
|---|---|---|
| `0x01` | 连接失败 / 会话不存在 | Protocol |
| `0x02` | 资源不足 / 缓冲太小 | Temporary |
| `0x03` | 参数错误（tag/路径非法） | Address |
| `0x04` | 路径段错误 | Address |
| `0x05` | 路径目的未知（对象/实例不存在） | Address |
| `0x06` | 部分传输 | Protocol |
| `0x07` | 连接丢失 | Protocol |
| `0x08` | 服务不支持 | Unsupported |
| `0x09` | 无效数据值 | Address |
| `0x0A` | 属性不可由本服务读写 | Address |
| `0x0C` | 对象状态冲突 | Protocol |
| `0x1F` | 权限不足 | Unsupported |
| 其它非零 | 设备侧其它错误 | Protocol |

这张表是对常见 status 的**可解释映射**，不是对某型号 PLC 的完备承诺；未知码保守归 `Protocol`，宁可让链路按故障处理，也不把「设备拒绝」伪装成「点表写错」。

## 3. 地址与驱动行为

### 3.1 `addressName` 语法（两方言）

统一内部模型：

```
EipTarget {
    Dialect: Symbolic | File;         // 方言
    Kind: Tag | Object;               // 标签 或 对象属性
    TagPath: string?;                 // 符号/文件 tag 名（Kind=Tag）："Motor1.Run" / "N7:0"
    Class/Instance/Attribute: int?;   // 逻辑段（Kind=Object）
    Elements: int;                    // 元素数，默认 1
}
```

- 方言识别：`addressName` 含逻辑段前缀或明显对象形态 → Object；含 `名.成员` 或 `N7:0` 形态 → 按配置/标签指定的方言解析。方言选择优先用设备标签 `dialect: symbolic|file`，缺省按形态猜测（`:` 且字母前缀 → file；否则 symbolic）。
- `PointRef.DataType` 决定 CIP 类型标记字节（与 MC 一致，`addressName` 不带类型）；类型与 tag 不匹配在组帧前报 `address` 错。
- bool 点：CIP BOOL 直接读写；不需 `.bit` 后缀（与 MC 的字软元件不同）。
- 数组：`Elements > 1` 从 `PointRef.Elements`（`count`）来。

### 3.2 连接与探活

- `OnAsync`：建 TCP、Register Session 拿 handle、读一次 Identity（GetAttributesAll 0x01）确认整条路径通；`GetStatus` 反映会话状态。
- `OffAsync(hardClose)`：UnRegisterSession + 关流。
- 断线/超时后下一次读自动重连（不依赖 `TcpClient.Connected`），重连重新 Register Session（handle 可能变）。
- 默认端口 44818（TCP）/ 2222（UDP），配置未给端口时取默认。

### 3.3 读

1. 收集 `AddressExtendParam` 里的 `PointRef`，解析成 `EipTarget`，按目标（同 tag 连续元素可合并）分组。
2. 每目标一帧 ReadTag（超 `Elements` 上限走 ReadTagFragmented）；对象类走 GetAttributes(Single/All)。
3. 回包按类型标记字节解出标量/数组 → `ValueCodec` 归一（四态）；逐点失败粒度沿用 MC（一个 tag 失败不拖垮整批）。

### 3.4 写

1. WriteTag：类型标记字节 + 值；多点按 tag 分帧，超长按 WriteTagFragmented。
2. bool → CIP BOOL；标量 → 对应类型；数组逐元素。
3. 逐点裁决，失败质量落到 6 态（沿用 `WriteResult`）。

## 4. 进程内从站（回环用）

- `Uic.Sim.EipCip`：TCP 服务（44818）+ UDP 服务（2222）。
- 内存模型：一张「tag/属性 → 值」字典 + Identity 对象（固定厂商/产品码/状态）。
- 行为：RegisterSession 回 handle；ReadTag/WriteTag 查字典；GetAttributes 回 Identity；未知 tag 回 `0x05`、不支持服务回 `0x08`。
- 回环测试用真 TCP/UDP + 真驱动，不用 mock 传输（与 MC 回环同纪律）。

## 5. 错误处理与边界

- 未知 tag / 属性不存在 → `0x05` → Address，值空。
- 服务不支持 → `0x08` → Unsupported。
- 会话失效（handle 过期）→ `0x01`/`0x07` → Protocol，驱动重连。
- 类型不匹配在组帧前报 Address（不走到线上）。
- 端口被占 / 静默从站 → 超时 → Exception（沿用 MC `silent_slave_times_out` 风格）。

## 6. 测试纪律

- **黄金帧（手算字节）**：RegisterSession 请求/响应、SendRRData 封装 ReadTag、WriteTag、UCMM 裸读、GetAttributesAll —— 逐字节比对。
- **地址解析**：两方言各一组（`Motor1.Run`/`Speed` 符号、`N7:0`/`F8:1` 文件）产出 `EipTarget` 的断言。
- **status 分类**：`cip_status_maps_to_quality` 逐码钉质量码 + 原始 status 进消息。
- **回环**：探活、读标量、读数组、写后回读、未知 tag、断线重连、UCMM 路径。
- **扰动**：每处坏法（端口错位、handle 不更新、类型标记错、status 归错类、tag 名种错）改坏 → 只跑相关用例确认 FAIL → 还原。
- 全量基线重算：`protocol-status.md`、`requirements-traceability.md`、`testing.md` 三处基线数字同步。

## 7. 交付物清单

- `Uic.Codec.EipCip`（无依赖，纯函数 + 黄金帧）。
- `Uic.Driver.EipCip`（依赖 `Uic.Codec.EipCip` + `Uic.Snet.Core` + `Uic.Driver`）。
- `Uic.Sim.EipCip`（依赖 `Uic.Codec.EipCip`）。
- `Program.CreateDaqs` 注册 `EipCipFactory`（`Protocol => "ethernet-ip-cip"`）。
- 新增 `examples/eip-cip-loopback.json`（同 `examples/modbus-loopback.json` 形态，指向回环从站）。
- 测试三文件 + `Program.cs` 注册。
- 文档七处同步 + 基线重算。

## 8. 开放问题（实现前若卡住再定，不阻塞 spec）

1. SINT（本项目无 sbyte 标量）的映射：拓宽到 `Short` 还是拒绝？倾向拒绝 + 文档写明，避免隐式拓宽掩盖配置错。
2. Connected 传输是否真的永远不需要：若现场要求 Class 1，另立任务，不在本版。
3. 方言自动识别的误判风险：`N7:0`（file）与 `Motor1.Run`（symbolic）形态差异大，误判概率低；仍提供 `dialect` 标签显式覆盖。
