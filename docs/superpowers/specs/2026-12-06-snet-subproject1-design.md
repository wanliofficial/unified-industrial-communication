# 子项目 1：引擎接线与驱动迁移到 `IDaq` 设计

> 状态：设计稿，待复核 → 转实现计划。
> 上位依据：`docs/superpowers/specs/2026-12-06-snet-abstraction-layer-design.md`（子项目 0，已封版，标签 `snet-0a`/`snet-0b`）§5「引擎对接映射」、§6「真删清单」。
> 现状扫描：`dotnet/src/Uic.Driver/{Contracts,DriverRegistry}.cs`、`dotnet/src/Uic.Engine/{DeviceActor,Scheduler,ReadPlanner,Pipeline}.cs`、`dotnet/src/Uic.Driver.Virtual/VirtualDriver.cs`、`dotnet/src/Uic.Driver.{Modbus,S7,Bacnet,OpcUa,Mqtt}`、`dotnet/src/Uic.Domain/{Address,DataValue,Sample,Types}.cs`、`dotnet/src/Uic.Northbound/{RestApi.Drivers,SseHub,ApiModels}.cs`、`dotnet/src/Uic.Host/Program.cs`。

## 0. 背景与目标

子项目 0 已落地 `Snet.Model` + `Snet.Core`（`IDaq`/15 接口、`DaqAbstract<O,D>`、`CoreUnify<O,D>`、`OperateResult`、`AddressValue`、6 态 `QualityType`、40 值 `DataType`）。本子项目把**引擎和 8 个驱动**从现有 `IDriver`/`IConn` 改口到 `IDaq`，并在末端删除 `Uic.Driver` 这一套旧抽象。

三个已由用户拍板的决定（本轮澄清）：

1. **引擎如何拿到 `IDaq`**：编译期工厂表 + 引擎适配器。照搬现 `DriverRegistry` 思路，新增「协议 → 能造出该协议 `IDaq` 的工厂」，引擎再写一层 `Point ↔ Address` / `AddressValue ↔ Sample` 适配。
2. **批量读规划**：忠实 Snet。`AddressName` 不透明，`ReadPlanner` 的 `area/offset` 相邻窗口合并不再成立；每轮把**到期点位**组装成一个 `Address` 容器，一次 `ReadAsync` 拿回 `dict`。删除 `ReadPlanner` 及其 `area/offset/bits` 断言。
3. **重试与熔断**：`ErrorKind`/`Temporary` 真删。`DeviceActor` 的重试/退避/熔断改为**只看 `OperateResult.Status`**：`Status=false` 即计一次连续失败并触发退避；放弃「地址错不计入熔断」「只重试临时错」的细粒度区分。

目标态（完全对齐 Snet，接受语义降级）：

- 一台设备一个 `IDaq`（经 `CoreUnify.InstanceAsync(basics)` 单例获取）。
- 上线 = `OnAsync() + GetStatusAsync()`；采集 = `ReadAsync(Address) → OperateResult{ResultData=dict<string,AddressValue>}`；写入 = `WriteAsync(dict<string,(object,EncodingType?)>)`；订阅 = `SubscribeAsync(Address) + OnDataEventAsync`。
- 质量只用 6 态 `QualityType`；`Capabilities` 八项四态删除；驱动不改北向，北向随之收敛。

### 0.1 为什么分三段而不是一次切完

`Uic.Domain.DataType`(14)/`Quality`(9)、`Point` 的结构化 `Address`+`ByteOrder`、北向 `quality` 线格式、历史 Parquet 的 `type` 列、OPC UA 节点、UI 徽标——这些全都直接依赖旧原语。如果一次性改，`dotnet build uic.sln` 会在中途长时间处于红态，无法逐任务验收，也违背「每任务一 commit、每步可构建」的纪律。因此按下列三段推进，**前两段保持构建绿 + `Uic.Tests` 524 基线不动**，第三段做一次性类型收口大扫除：

- **1a｜桥接 + Virtual 样板**：造 `IDaqFactory` 工厂表、引擎适配器（`IDaq → IConn` 的临时垫片）、`VirtualDaq : DaqAbstract<O,D>`；`DeviceActor` 改走新路径但**只接 Virtual**，其余驱动仍走旧 `IDriver`；重试/熔断按 `Status` 重建。仅 Virtual 的驱动单测 + 引擎用例覆盖新链路。
- **1b｜8 驱动逐个迁移**：Modbus/S7/Bacnet/OPC UA/MQTT 各落 `XxxDaq : DaqAbstract<O,D>` + 同名垫片，逐个替换 `Program.CreateDrivers()` 的注册。每迁一个，该协议既有测试改走新链路并保持通过。
- **1c｜删旧抽象 + 类型收口 + 北向/配置/文档/测试大扫除**：删除 `Uic.Driver` 全部旧类型；`Uic.Domain` 改引用 `Uic.Snet.Model`，删 `DataType`/`Quality`/`ByteOrder`/`AddressKind`、`Point` 改 `AddressName` 字符串；北向 `quality`/`dataType` 线格式与 `/api/v1/drivers` 收敛；改写受影响的 `Uic.Tests`；同步 `dotnet/docs/`。

> 1a/1b 期间用「临时垫片 + 9 态→6 态兼容映射」，是为保绿；**1c 结束时垫片与兼容映射全部移除**，终态只留一套 Snet 抽象，符合「真删、完全对齐」。

## 1. 范围

### 1.1 包含

- `Uic.Driver` 的 `IDriver`/`IConn`/`ISubscriptionConn`/`RawSample`/`WriteCommand`/`WriteResult`/`ErrorKind`/`DriverException`/`QualityMap`/`Capabilities`/`CapState`/`ConfigField`/`DriverMeta`/`DriverSdk`/`ReadSpan`/`PointRef` 的迁移与最终删除。
- `DriverRegistry` → `DaqRegistry`（编译期工厂表），`Program.CreateDrivers()` 的注册改为注册工厂。
- 引擎 `DeviceActor`/`Scheduler`/`Pipeline`/`ReadPlanner` 的改口与适配层。
- 8 个驱动（Virtual、Modbus、S7、Bacnet、OPC UA、MQTT）落到 `DaqAbstract<O,D>`。
- `Uic.Domain` 的类型收口到 `Snet.Model`。
- 北向 `quality`/`dataType` 线格式、`/api/v1/drivers`、SSE、配置模型、模板/CSV/校验、历史 schema 的连带收敛。
- `dotnet/docs/`（`northbound-api.md`、`architecture.md`、`requirements-traceability.md`、`testing.md`）同步。

### 1.2 不包含（后续子项目）

- Snet 的通信层（TCP/串口/WS/UDP/HTTP）、内置 WebAPI 宿主、插件热加载、订阅引擎调度、MQ 编排器、6 种中间件。
- 35+ 协议全量补齐（本子项目只迁既有 5 类 8 个驱动实例）。
- `protobuf-net` 真依赖（继续 POCO + 特性占位）。
- 单例池 255 上限的扩容策略（只在风险里评估，不实现）。

### 1.3 关键现状数据

- 驱动代码规模：ModbusMasterDriver 566 行、S7MasterDriver 491、BacnetMasterDriver 402、OpcUaClientDriver 745、MqttClientDriver 379、VirtualDriver 242。
- `DeviceActor` 965 行，是旧抽象的最深耦合点（`IDriver _driver`、`IConn _conn`、9 态 `Quality`、`ReadPlanner`、`DriverException.Temporary`）。
- `Uic.Tests` 默认基线：519 passed + 5 skipped（=524）；`--filter snet` 基线 94 passed。

## 2. 现状 ↔ 目标（1a/1b 的桥接口径）

| 现（`Uic.Driver`） | 目标（`Snet`） | 本子项目落点 |
|---|---|---|
| `IDriver.Open(OpenContext)→IConn` | `O.InstanceAsync(basics)→IDaq` | `IDaqFactory.Create(device, channel)→IDaq`，内部调协议静态 `InstanceAsync` |
| `conn.ProbeAsync()` | `daq.OnAsync()` + `daq.GetStatusAsync()` | 适配器 `ConnectAsync` = On + GetStatus |
| `conn.ReadAsync(spans)→RawSample[]` | `daq.ReadAsync(Address)→{dict<AddressValue>}` | 适配器把到期点打包成一个 `Address`，回包逐点映射成 `Sample` |
| `conn.WriteAsync(commands)→WriteResult[]` | `daq.WriteAsync(dict<string,(object,EncodingType?)>)` | 适配器按 `AddressName` 键写，回包逐键映射成 `WriteResult` |
| `ISubscriptionConn.Subscribe(points,onSample)` | `daq.SubscribeAsync(Address)` + `OnDataEventAsync` | 适配器订阅 `OnDataEventAsync`，把 `EventDataResult` 转样本进缓存 |
| `ErrorKind.Temporary` 决定重试 | 无 | 1a 起：只看 `OperateResult.Status`；`false` 即退避/熔断 |
| 9 态 `Quality` 分桶健康 | 6 态 `QualityType` | 1a/1b：`Normal→Good`、其余→`Bad` 兼容映射；1c 真删 9 态 |
| `ReadPlanner` 窗口合并 | 无 | 删除；按桶到期点组装一个 `Address` |
| `Capabilities`/`ConfigFields` 元数据 | 无 | 1c 删除 `/api/v1/drivers` 的 capabilities/configFields |

## 3. 引擎桥接设计（1a 核心）

### 3.1 工厂表 `DaqRegistry`

`DriverRegistry`（键 `Meta.Id`，值 `IDriver`）改为两层：

```csharp
// 协议工厂：把「设备 + 通道」翻译成该协议的 basics，再走 CoreUnify 单例池拿 IDaq。
public interface IDaqFactory
{
    string Protocol { get; }               // 与 Channel.Protocol 对齐，如 "modbus-tcp"
    IDaq Create(Device device, Channel channel);
}

public sealed class DaqRegistry
{
    void Register(IDaqFactory factory);
    IDaqFactory Get(string protocol);      // 未注册 → 抛/回退
    IReadOnlyList<string> Protocols { get; }
}
```

**为什么保留工厂而不是让引擎直接 `new` `IDaq`**：每个协议在自己的程序集、有自己的 `O`/`D` 泛型参数；引擎不能也不该知道 `ModbusBasics` 这类协议私有类型。工厂是「协议私有知识的唯一落点」，引擎只认 `IDaq`。

**每设备一个实例**：`Create` 里把 `device.Id`（及通道连接参数、`UnitId` 等）放进 `D` basics，保证不同设备映射到不同配置、从而 `InstanceAsync` 返回不同实例。这与现状「每 `DeviceActor` 一个 `IConn`」等价，不改变并发/串行模型。`CoreUnify` 的深比较保证「同一设备的 basics 每次相等 → 复用同一 `IDaq`」，热更新重建 actor 时不会泄漏连接。

> 风险：`CoreUnify` 有 255 上限；设备 >255 会触顶复用。1a 只在适配器单测里钉住 ≤255 的正常路径，扩容留后续子项目（见 §8）。

### 3.2 适配器 `DaqSession`

引擎侧新增 `IDeviceSession`（临时名，1c 后即为引擎唯一驱动接口），由 `DaqSession` 实现，包住一个 `IDaq` + 当前 `Device`：

```csharp
public interface IDeviceSession : IAsyncDisposable
{
    Task ProbeAsync(CancellationToken ct);                          // On + GetStatus
    Task<IReadOnlyList<RawSample>> ReadAsync(IReadOnlyList<ReadSpan> spans, CancellationToken ct);
    Task<IReadOnlyList<WriteResult>> WriteAsync(IReadOnlyList<WriteCommand> commands, CancellationToken ct);
}
```

`DaqSession` 的三段职责：

1. **Point → Address**：`ReadAsync(spans)` 收拢 `spans.SelectMany(s=>s.Points)`，去重后为每点建一条 `AddressDetails{ AddressName = point.Id /* 1a 用点位 Id 作地址名 */, AddressDataType = MapDataType(point.DataType), Length = (ushort)point.RegisterCount() }`，装进 `Snet.Model.data.Address{ AddressArray = ... }`。
   - **1a 的地址名取 `point.Id`**：Virtual 驱动不需要真实 PLC 地址；1c 起 `Point.AddressName` 才是用户在配置里填的协议地址。为不提前引入配置模型改动，1a 用 Id 兜底，适配器单测覆盖「Id→AddressName→回包键」三段一致。
2. **AddressValue → RawSample**：`ResultData as ConcurrentDictionary<string,AddressValue>`（或 `IDictionary`）逐项取 `ResultValue`（`object`）转 `DataValue`，取 `Quality`（`QualityType`）、`Time`、`Message`。适配器内置一个 `object→DataValue` 转换（`double/float/int/…/bool/string/byte[]/DateTime` 覆盖到 `Uic.Domain.DataValue` 的字段）。
3. **WriteCommand → dict**：`commands` 每项 `(point.AddressName→ point.Id, (rawValue object, EncodingType?))`；`WriteResult` 由 `OperateResult.Status` + 回包 `addressValue.Quality` 合成。

`ISubscriptionConn` 的迁入：`DaqSession` 实现可选订阅路径，`SubscribeAsync(Address)` 后挂 `OnDataEventAsync`，把 `EventDataResult.ResultData`（`dict<AddressValue>`）转 `RawSample` 回调。Virtual 无订阅需求，订阅链路在 OPC UA/MQTT 迁移（1b）时落地，1a 只留接口与桩。

> **为什么用适配器而不是让 `DeviceActor` 直接吞 `AddressValue`**：`Pipeline`/`PointCache`/`Sample`/北向都围绕 `Uic.Domain.DataValue`；适配器把 Snet 的 `object` 载荷一次性归一，避免把「object 装箱」渗进热路径与整个北向。1c 收口后，适配器仍是「引擎域模型 ↔ Snet 驱动模型」的唯一缝。

## 4. `DeviceActor` 改造（1a）

- 字段 `IDriver _driver` / `IConn? _conn` → `IDaqFactory _factory` + `IDeviceSession? _session`。
- `EnsureConnAsync` → `EnsureSessionAsync`：`_factory.Create(_device,_channel)` 拿 `IDaq`，`session.ProbeAsync`（= `OnAsync`+`GetStatusAsync`）。
- `CollectOnceAsync`：
  - 重试循环保留，但判据由 `ErrorKind.Temporary`/`Quality` 改为 `OperateResult.Status`——`ReadAsync` 返回的 `RawSample` 里只要全坏（`allBad`）或适配器抛出，即视为失败；`attempt<attempts` 时断开重连再试。
  - `IsTemporary(Quality)` 删除；超时判定改由适配器把「设备级 deadline」异常转成统一失败。
- `Fail(...)`：`countsTowardBreaker`（`quality != AddressError`）删除——所有失败一律计入连续失败（对齐「放弃临时/永久区分」）。
- `VerifyWriteAsync`：回读仍走 `session.ReadAsync(ReadPlanner.Plan(refs))`——`ReadSpan` 在 1a/1b 内保留为「引擎内部打包单位」，`ReadPlanner` 本身删除，改为 `refs.Select(p=> new ReadSpan(p.Id,new[]{p}))` 或直接让适配器吃 `PointRef[]`。
- `ReadPlanner` 删除其窗口合并逻辑；`DeviceActor` 的 `_spans`/`_buckets` 改为「到期点集合」，每轮直接交给适配器打包成一个 `Address`。
- `SelfTestAsync` = `session.ProbeAsync`。

**`ChannelGate` 保留**：它限的是「同一通道的并发」，与驱动形态无关。`Scheduler` 的 `DriverRegistry` 依赖改名为 `DaqRegistry`。

## 5. 驱动迁移（1b）

统一套路（以 Virtual 为样板）：

1. 新类 `XxxDaq : DaqAbstract<XxxDaq, XxxBasics>`，实现 8 个异步方法：
   - `OnAsync` = 建连（协议自有 transport）；`OffAsync` = 关连；`GetStatusAsync` = 连接/会话状态。
   - `ReadAsync(Address)`：按 `Address.AddressArray` 逐点读，产出 `ConcurrentDictionary<string,AddressValue>`（键 = `AddressName`）。原 `span/Offset/Area` 逻辑下移到驱动内部的「地址名 → 帧」解析。
   - `WriteAsync(dict)`：按地址名写。
   - `SubscribeAsync`/`UnSubscribeAsync`：OPC UA/MQTT 才真实现，其余返回「不支持」失败结果。
   - `GetBaseObjectAsync`：返回底层栈对象或 `null`。
2. `XxxBasics : class, new()`：把设备/通道参数（`Host`/`Port`/`UnitId`/串口/超时/`Labels`/节点表等）收敛成一个可深比较的配置类；含 `device.Id` 以保证设备间不共享实例。
3. 临时垫片 `XxxFactory : IDaqFactory`：`Create(device,channel) => XxxDaq.InstanceAsync(basics)`。
4. 迁移顺序：**Virtual（1a 样板）→ Modbus → S7 → Bacnet → OPC UA → MQTT**（按「寄存器型 → 对象型 → 订阅型」递增复杂度）。
5. 每迁一个：该协议的既有单测（`Modbus*`/`S7*`/`Bacnet*`/`OpcUa*`/`Mqtt*`）改走 `DaqSession` 或直接对 `XxxDaq` 断言；`Program.CreateDrivers()` 注册从 `Register(driver)` 换成 `Register(factory)`。

### 5.1 驱动内 `DataType`/`ByteOrder`/BCD 处理

- `Uic.Domain.DataType`(14) → `Snet.DataType`(40)：在 `XxxBasics`/`AddressDetails` 构造处做**点位声明映射**（`Float32→Float`、`UInt16→UInt16`、`Int32→Int`、`Bool→Bool`、`String→String`、`DateTime→DateTime`）。别名（`Float` vs `Single`）按 Snet 语义保留不合并。
- `ByteOrder`(ABCD/CDAB/BADC/DCBA) → `DataFormat`：只在驱动内部的字节解释处映射；`Point.ByteOrder` 在 1c 由 `BytesModel.DataFormat` 取代。
- `Bcd16/Bcd32`：Snet 无此类型。驱动内部按 `UInt16/UInt32` + 自行 BCD 换算；`Bytes` → `ByteArray`。此三项在 Modbus 迁移时专门处理并加断言。

## 6. 类型收口（1c）

`Uic.Domain` 增加对 `Uic.Snet.Model` 的项目引用，然后：

| 旧（`Uic.Domain`） | 处理 |
|---|---|
| `DataType`(14) | **删除**，改用 `Snet.Model.@enum.DataType`(40)。`Bcd16/Bcd32/Bytes` 退出线格式；`Bytes→ByteArray`。 |
| `Quality`(9) | **删除**，改用 `QualityType`(6)：`Good→Normal`、`Uncertain→Exception`、其余（Stale/Timeout/CommError/AddressError/NotConnected/Disabled）并入 `Exception`/`None`。 |
| `ByteOrder` | **删除**，`DataFormat` 内部使用；配置层点位不再暴露 `byteOrder`。 |
| `AddressKind` + `Address` | **删除**结构化地址，`Point` 改为 `string AddressName`（协议私有、不透明）。 |
| `Sample.Quality` / `WriteResult.Quality` / `PointView.Quality` | 类型改 `QualityType`；北向 `quality` 线格式收敛到 6 值。 |
| `ReadPlanner`/`ReadSpan`/`PointRef` | `ReadPlanner` 删；`ReadSpan` 降级为适配器内部打包（或直接 `PointRef[]`）。 |

**线格式决策**：`Snet.DataType`/`QualityType` 自带 `[JsonStringEnumConverter]`（输出 `"Float"`/`"Normal"`）。北向/历史/UI 已在用稳定的 snake_case（`"float32"`/`"good"`）。为不做无谓破坏，`Uic.Domain` 保留一个**网关自有的** `JsonEnum` 映射器（在 40 值与线名之间），配置与北向继续输出小写稳定名；Snet 类型自身的 converter 只用于驱动内部。此点写入 §10 决策记录待确认。

**历史 Parquet 兼容**：`type` 列存的是线上小写名；1c 保持同一映射器，老数据仍可读，新数据沿用同名。不做历史数据迁移。

## 7. 北向 / 配置 / 测试 / 文档影响清单

### 7.1 北向

- `SseHub.KnownQualities`：9 → 6（`normal/exception/data_type_error/parse_unknown/parse_error/none`）；`JsonEnum.ToWire(QualityType)` 新实现。
- `RestApi.Drivers`：`DriverDto` 删 `Capabilities`/`ConfigFields`/`PointFields`/`AddressKinds`/`Roles`/`Transports`（全部 Snet 没有）；`/api/v1/drivers` 退化为「协议名 + 版本 + 描述」或直接下线（1c 确认）。
- `ApiModels`/`RestApi.Devices`：`quality` 过滤值集合随 6 态收敛；`PointView`/`WriteResult` 质量字段改类型。

### 7.2 配置模型

- `Point`：删 `Address`/`ByteOrder`/`Length` 中的结构化假设，加 `AddressName`（字符串，协议私有）。`DataType`/`Quality` 字段换 Snet 类型。
- 点表 CSV、`Template`、`Validation`：`address.*` 校验改为「`addressName` 非空」；删除 offset/area/bit/file/object 的结构化校验。
- `ConfigDocument`/`ConfigDraft`：序列化契约随字段变化；提供旧配置迁移（结构化 address → 拼出 addressName 的尽力而为，或明确报「需手工重配」）。

### 7.3 测试（`Uic.Tests` 524 基线）

- 删除/改写：`PlannerTests`（ReadPlanner）、`FaultTests`（ErrorKind/Temporary/9 态分桶）、`ContractTests`（Capabilities/ConfigFields）、`SdkTests`（DriverSdk/DriverMeta）、`Virtual/VirtualDriverTests`（改 `VirtualDaq`）、以及任何断言 9 态质量/结构化地址的用例。
- 保留：`Pipeline`（死区/缩放）核心断言，只换质量类型；`ScheduleTests`（退避公式）保留，重试判据改 Status。
- 新增：`DaqRegistry`（协议查找/未注册）、`DaqSession`（Point→Address→回包键三段一致、object→DataValue 转换、Status→失败映射）、`VirtualDaq`（8 方法 + 故障注入）。
- 每新增断言做**独立扰动**（改坏实现→FAIL→还原），记录在提交说明。

### 7.4 文档

`dotnet/docs/northbound-api.md`（quality 6 值、drivers 端点收敛）、`architecture.md`（IDaq/工厂/适配器层图）、`requirements-traceability.md`（删 capabilities/9 态条目）、`testing.md`（新测试与基线数）。

## 8. 风险与开放问题

1. **255 单例上限 vs 多设备**：basics 含 `device.Id` 后，设备数 >255 触顶复用会串设备。1a 不解决，只在适配器单测钉 ≤255；超限策略留后。
2. **实例共享与通道闸门**：现状每设备一条连接、`ChannelGate` 限同通道并发。新模型每设备一个 `IDaq`（各自 transport），语义等价；但若某协议 basics 去掉了 `device.Id`，会退化成共享实例、破坏串行——工厂必须强制含设备标识。
3. **语义损失**：`Stale/Timeout/CommError/AddressError` 分桶、`Temporary` 重试区分、`Capabilities` 四态全部消失。健康页/告警文案会变粗（只有 good/坏）。这是「真删」的既定代价，需在 `architecture.md` 显式记录。
4. **`AddressName` 不透明 ↔ 批量合并**：删除窗口合并后，一轮读的往返次数可能上升（尤其 Modbus 多点）。以「一次 `ReadAsync` 打一个多点 `Address`」缓解，但帧级合并在驱动内，需 Modbus 迁移时验证不退化。
5. **BCD/Bytes 迁移**：Snet 无 BCD；Modbus 的 BCD 点需驱动内换算，容易漏测。列为 Modbus 迁移的强制断言。
6. **1c 的类型收口是原子大改**：中途不可构建。用「1a/1b 全绿 + 1c 一次性大扫除」的节奏，1c 内部再用「先删 Quality → 再删 DataType → 再删 Address」的小步提交，每小步全解决方案构建。
7. **`DataValue` 数组 vs Snet 数组类型**：Snet 用 `FloatArray` 等数组枚举，网关用「元素类型 + `Array` 字段」正交模型。适配器需把 `AddressValue.ResultValue`（可能 `double[]`/`float[]`）按「元素类型 + 数组」还原，不能直接照搬数组枚举。此点在适配器单测覆盖。
8. **protobuf 占位**：`AddressValueSimplify` 的 `[ProtoContract]` 仍是占位；本子项目不引 `protobuf-net`，不影响接线。

## 9. 验收标准（非空验证纪律）

每个断言必须**可独立扰动**（改动对应实现即该断言 FAIL，扰动互不掩盖），不采纳分组通配、不以「无自动断言」为完成。至少覆盖：

- **工厂/注册**：`DaqRegistry.Register` 重复协议拒绝；`Get` 未注册的行为；`Program` 注册项与协议名一一对应。
- **适配器 `DaqSession`**：
  - `Point → Address`：点的 `Id`/数据类型/寄存器数正确进 `AddressDetails`；多点合成一个 `Address`。
  - `AddressValue → RawSample`：`ResultValue` 各 CLR 类型（`double/float/int/long/bool/string/byte[]/DateTime/double[]`）都正确变 `DataValue`；`Quality`（6 态）与 `Time`/`Message` 保真。
  - `Status=false → 失败 WriteResult`；回包缺键 → 占位失败结果。
  - 订阅：`EventDataResult` 载荷 → 样本回调；`ISubscription` 释放取消订阅。
- **`DeviceActor` 新语义**：`Status=false` 计入连续失败并退避；达阈值熔断；地址错不再豁免；全坏一轮算失败；代次隔离仍丢弃旧结果。
- **VirtualDaq**：8 个异步方法各自可扰动；故障注入（timeout/disconnect/address/bad）分别映射到正确的 `OperateResult`/`QualityType`。
- **类型收口（1c）**：`JsonEnum` 40 值双向映射；`QualityType` 6 值线名；`Point.AddressName` 校验；旧配置迁移路径。

## 10. 决策记录

| 决策 | 选择 | 依据 |
|---|---|---|
| 引擎取 IDaq 的方式 | 编译期工厂表 + 适配器 | 用户本轮明确 |
| 批量读 | 按到期点组一个 Address，一次 ReadAsync；删 ReadPlanner | 用户本轮明确 |
| 重试/熔断 | 只看 OperateResult.Status，放弃临时/永久区分 | 用户本轮明确 |
| 9 态质量 / ErrorKind / Capabilities | 真删 | 子项目 0 既定 |
| 线格式（dataType/quality） | 网关自有 JsonEnum 保持小写稳定名 | 待复核（§6） |
| 推进节奏 | 1a 桥接+Virtual → 1b 逐驱动 → 1c 收口大扫除 | 保绿 + 可逐任务验收 |
| 地址名 | 1a 用 `point.Id` 兜底，1c 用配置 `AddressName` | 避免提前改配置模型 |