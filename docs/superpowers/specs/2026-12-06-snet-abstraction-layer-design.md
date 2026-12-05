# Snet 统一抽象层复刻（子项目 0）设计

> 状态：设计已获口头批准，待落 spec → 复核 → 转实现计划。
> 依据：`https://docs.snet.cn` 官方文档（`/protocols/overview`、`/api/idaq`、`/core/daq-abstract`、`/api/core-unify`、`/api/data-models`、`/api/address-models`、`/api/enums`、`/api/events`、`/api/ipacker`、`/core/address-system`），以及本仓库 `dotnet/src/Uic.Driver/Contracts.cs`、`dotnet/src/Uic.Domain/*`、`dotnet/src/Uic.Engine/*`、`dotnet/src/Uic.Northbound/RestApi.Drivers.cs` 的现状盘查。

## 0. 背景与目标

用户要求：**参照 Snet，实现一个一模一样的版本，功能完全对齐，包括统一架构和抽象层**；不复用 Snet NuGet 包，而是在本仓库内自建等价体系。经三轮澄清，确定如下**不可回退的前提**：

1. **全量对齐（含 35+ 协议）** → 这是多子项目工程，先分解路线图，再逐个子项目走 spec→plan。
2. **重构现有驱动层（演进）** → 把现有 `IDriver`/`IConn`/`Capabilities` 重构成 Snet 的 `DaqAbstract<O,D>`/`IDaq` 形态，现有 8 个驱动一并迁移；端态只留**一套**抽象，`Uic.Driver` 退场。
3. **严格 Snet 原样优先** → 类型冲突时以 Snet 为准，采用 `QualityType`(6 态)、`AddressName` 扁平地址、单例生命周期、无能力声明。
4. **真删、完全对齐 Snet** → 网关原有的 9 态质量、`ErrorKind`/`Temporary` 重试熔断、结构化批量规划、`Capabilities` 八项四态这些 **Snet 没有的原语**，接受删除/降级；受影响的测试与文档随之改写。

本子项目（**子项目 0**）只交付「统一抽象层」这层地基：`Snet.Model` + `Snet.Core` 的模型与抽象基类，并配隔离单测。**引擎接线、8 驱动迁移、删 `Uic.Driver` 放在子项目 1**，避免一次性巨变，也让抽象层先被独立验证。

## 1. 范围

### 1.1 包含

- **Model 层**（对应 `Snet.Model`）：全部枚举、事件基础设施、结果模型层次、地址模型、配置模型、订阅配置 `SCData`。
- **Core 层抽象**（对应 `Snet.Core` 的抽象面）：`IDaq` + 15 个组件接口、`CoreUnify<O,D>`、`DaqAbstract<O,D>`（8 抽象方法 + 同步包装 + `IPacker` 内置）、`AddressHandler.ExecuteDispose` 管道、`PackerHandler`/`BytesHandler` 的骨架与单例。

### 1.2 不包含（后续子项目）

通信层（TCP/串口/WS/UDP/HTTP）、内置 WebAPI 宿主、插件热加载（`AssemblyLoadContext`）、事件总线的完整线程模型、订阅引擎调度、MQ 编排器、6 种中间件（MQTT/Kafka/RabbitMQ/RocketMQ/NetMQ/Netty）、`MqAbstract`/`CommunicationAbstract`/`CommunicationServiceAbstract` 的具体能力、以及 35+ 协议驱动。子项目 0 只落**类型与抽象签名**，重型运行时留桩、按子项目推进。

### 1.3 验证顺序总览

- **0a**：`Uic.Snet.Model`（全部类型 + 序列化契约 + `SCData`）+ 隔离单测。只增不改，基线不动。
- **0b**：`Uic.Snet.Core`（`IDaq`/15 接口/`CoreUnify`/`DaqAbstract`/`AddressHandler` 前两段）+ 隔离单测。只增不改。
- **1**：接线 `DeviceActor`/`Scheduler`/`ReadPlanner`/`Pipeline` 改口 `IDaq`；先迁 `Virtual` 作样板，再逐个迁 Modbus/S7/Bacnet/OPCUA/MQTT；最后删 `Uic.Driver`、改北向/UI/配置模型、删/改写受影响测试、同步 `dotnet/docs/`。

> 说明：0a/0b 阶段 `Snet.Model.DataType`（40 值）与 `Uic.Domain.DataType`（14 值）会短暂并存，只在新项目内部引用，不改既有文件的 `using`，故不会命名冲突；子项目 1 接线时统一收口。

## 2. 项目与命名空间

为「一模一样」，命名空间照搬 Snet 的公开面（不引 Snet 包，纯自建）：

| 新项目 | 命名空间 | 对应 Snet | 依赖 |
|---|---|---|---|
| `dotnet/src/Uic.Snet.Model` | `Snet.Model`、`Snet.Model.data`、`Snet.Model.@enum`、`Snet.Model.@event`、`Snet.Model.@interface` | `Snet.Model` | 无（不依赖 Core） |
| `dotnet/src/Uic.Snet.Core` | `Snet.Core`、`Snet.Core.extend`、`Snet.Core.handler` | `Snet.Core` | → `Uic.Snet.Model` |

- 命名空间用 `Snet.*`（而非 `Uic.*`）：从 Snet 文档/示例抄来的代码能原样编译，是「一模一样」的最直接证据。
- `@interface` 是对 C# 关键字 `interface` 的转义，Snet 官方即如此，照抄。
- 目标框架：`net10.0`（与仓库其余项目一致）。
- **为什么拆 Model/Core 两层**：Snet 的 `Snet.Model` 只含数据/Poco，`Snet.Core` 才含 `CoreUnify`/`DaqAbstract` 与运行时。保持同构，后续协议驱动只需引用这两层，避免把运行时拖进数据模型。

## 3. Model 层类型（严格照 Snet）

### 3.1 枚举（`Snet.Model.@enum`）

- **`DataType`：40 值**（标量 0–22 + 数组 23–39），含兼容别名。**必须照抄数值与别名不相等语义**：
  - 标量：`None`(0)、`Byte`(1)、`Bool`(2)、`Double`(3)、`Float`(4)、`Single`(5)、`Short`(6)、`Int16`(7)、`Ushort`(8)、`UInt16`(9)、`Int`(10)、`Int32`(11)、`Uint`(12)、`UInt32`(13)、`Long`(14)、`Int64`(15)、`Ulong`(16)、`UInt64`(17)、`DateTime`(18)、`Date`(19)、`Time`(20)、`String`(21)、`Char`(22)。
  - 数组：`ByteArray`(23)、`BoolArray`(24)、`DoubleArray`(25)、`FloatArray`(26)、`SingleArray`(27)、`ShortArray`(28)、`Int16Array`(29)、`UshortArray`(30)、`UInt16Array`(31)、`IntArray`(32)、`Int32Array`(33)、`UintArray`(34)、`UInt32Array`(35)、`LongArray`(36)、`Int64Array`(37)、`UlongArray`(38)、`UInt64Array`(39)。
  - **别名语义（易错，必须钉住）**：`DataType.Single != DataType.Float`（5≠4）、`Int16 != Short`（7≠6）、`Int32 != Int`（11≠10）、`UInt32 != Uint`（13≠12）、`Int64 != Long`（15≠14）、`UInt64 != Ulong`（17≠16）。它们是**不同枚举值**，读写行为相同。
  - 网关现有 `Bcd16/Bcd32/Bytes` 在 Snet **没有**：BCD 由驱动内部按 `DataType` 自行换算；`Bytes` 用 `ByteArray`。此差异在子项目 1 的驱动迁移中处理。
- **`QualityType`：6 值**：`None`(-1)、`Exception`(0)、`Normal`(1)、`DataTypeError`(2)、`ParseUnknown`(3)、`ParseError`(4)。**替换**网关 9 值 `Quality`。
- **`EncodingType`：8 值**（映射代码页）：`ANSI`(0)、`GB2312`(936)、`Unicode`(1200)、`BigEndianUnicode`(1201)、`ASCII`(20127)、`UTF32`(12000)、`BigEndianUTF32`(12001)、`UTF8`(65001)。
- **`AddressType`：6 值**：`Reality`(0)、`VirtualStatic`(1)、`VirtualDynamic_Random`(2)、`VirtualDynamic_RandomScope`(3)、`VirtualDynamic_Order`(4)、`VirtualDynamic_OrderScope`(5)。
- **`DataFormat`**：字节序（`ABCD`/`CDAB`/`BADC`/`DCBA` 等，`BytesModel` 默认 `DCBA`，`Packer` 默认 `ABCD`）。
- **`LanguageType`**：`zh`/`en` 等（多语言）。
- **`PluginType`**：`Daq`(0)、`Mq`(1)。

> 所有枚举用 `[JsonConverter(typeof(JsonStringEnumConverter))]` 以字符串序列化（Snet 明确如此）；`AddressValueSimplify` 另有 protobuf 形态（见 3.4）。

### 3.2 事件基础设施（`Snet.Model.@event`）

- **`EventArgsAsync`**：`CancellationToken`（只读，JSON 忽略）+ `static readonly Empty`；工厂 `CreateOrDefault(CancellationToken)`。
- **`EventHandlerAsync<in TEvent>`**：`Task (object? sender, TEvent e) where TEvent : EventArgsAsync`。
- **`EventingWrapperAsync<TEvent>`（struct，线程安全）**：`AddHandler`/`RemoveHandler`/`InvokeAsync`/`Takeover`；CAS 发布不可变委托快照；调用开始捕获一次快照；捕获 `OperationCanceledException` 后静默；其他异常交可空 `onException`。

### 3.3 结果模型（`Snet.Model.data`）

继承层次：

```
EventArgsAsync
 ├── BaseModel (Status, Message, Time)
 │    ├── EventInfoResult
 │    └── ResultModel (+ ResultData)
 │         ├── EventDataResult
 │         └── OperateResult (+ RunTime)
 └── EventLanguageResult (Status, Message, Language, Time)   // 平行分支
```

- **`BaseModel : EventArgsAsync`**：`Status`(bool, 默认 false)、`Message`(string?, 默认 null)、`Time`(DateTime, 默认 `Now`)；`GetDetails(out string?)`/`GetDetails(out BaseModel)`；`ToString()` 走 JSON。
- **`ResultModel : BaseModel`**：+ `ResultData`(object?, 默认 null)；`GetSource<T>() -> T?`；7 个 `GetDetails` 重载（`out object?`/`out T?`，各自可与 `out string? message` 组合、两种顺序）。
- **`OperateResult : ResultModel`**：+ `RunTime`(int, ms)；工厂 `CreateSuccessResult(string msg, int? runTime)`（默认 8ms）、`CreateSuccessResult<T>(string msg, T data, int? runTime)`、`CreateFailureResult(string msg, int? runTime)`。
- **`EventInfoResult : BaseModel`**：工厂成功/失败。
- **`EventDataResult : ResultModel`**：工厂成功/成功带数据/失败；自带 `GetDetails(out EventDataResult)`。
- **`EventLanguageResult : EventArgsAsync`**：独立 `Status/Message/Language/Time`；4 个 `GetDetails` 重载；4 个工厂。
- **`CustomException : Exception`**：`Create`/`CreateAsync`，用 `[CallerFilePath]`/`[CallerMemberName]`/`[CallerLineNumber]` 捕获调用点；消息格式 `file {文件名} the {方法名} method {行号} line exception: {消息}`。

> **为什么质量/时间挂在 `AddressValue` 而非 `OperateResult`**：`ReadAsync` 的 `ResultData` 是 `ConcurrentDictionary<string, AddressValue>`，**逐点**携带 `Quality`/`ResultValue`/`Message`/`Time`。这是 Snet 保住「每点质量与时标」的机制，也是子项目 1 引擎能从「6 态质量」映射健康状态的唯一信息来源。

### 3.4 地址系统（`Snet.Model.data`）

- **`Address`**（容器）：`SN`(string, `Guid.NewGuid().ToUpperNString()`)、`AddressArray`(List<AddressDetails>)、`CreationTime`(DateTime)；`GetAddressInfo(name, anotherName)`/`CheckAddress()`/`RemoveVirtualAddress()`/`GetRealityAddressCount()`。
- **`AddressDetails`**（独立类）：`SN`、`AddressName`(string, PLC 地址串)、`Length`(ushort, 默认 1)、`EncodingType`(默认 UTF8，构造参数 `null` 也映射 UTF8)、`AddressAnotherName`、`AddressPropertyName`、`AddressDescribe`、`AddressExtendParam`、`IsEnable`(默认 true)、`AddressMqParam`、`AddressParseParam`、`AddressDataType`(默认 String)、`AddressType`(默认 Reality)。多种构造重载（最简 `(addressName, dataType)`）。
- **`AddressValue : AddressDetails`**：+ `Quality`(QualityType, 默认 None)、`Message`、`ResultValue`(object?)、`OriginalValue`(object?)、`Time`(DateTime)；`GetDetails(out resultValue, out originalValue, out message, out time) -> QualityType`、`GetSimplify() -> AddressValueSimplify`、`SET(AddressDetails)`、`SET(object? value, byte[] source, DateTime time, BytesModel param, string? msg, QualityType quality)`。
- **`AddressValueSimplify`**（protobuf POCO）：9 个字段 `SN`/`Add`/`L`(ushort)/`ENC`/`Q`/`Msg`/`VAL`(JSON 字符串)/`Ts`(long ticks)/`DT`；`[ProtoContract]` + `[ProtoMember(1..9)]`。
- **`AddressValueSimplifyProtobuf`**（protobuf 容器）：`Ts`(long) + `ITM`(IEnumerable<AddressValueSimplify>)；`ProtoMember(1)`/`(2)`。

> **protobuf 依赖**：Snet 用 `protobuf-net`。子项目 0 只落 **POCO 形态 + `[ProtoContract]` 特性占位**；真正的 `protobuf-net` 引用放入「序列化」子项目，避免过早引入第三方依赖。若需在 0 阶段即可序列化，用 `System.Text.Json` 的等价契约先行，字段名/顺序不变。

### 3.5 配置模型（`Snet.Model.data`）

- **`WriteModel`**：`Value`(object, 不能为空)、`AddressDataType`(默认 String)、`EncodingType`(默认 ANSI)。
- **`WAModel`**：`IpAddress`(默认 127.0.0.1)、`Port`(默认 6688)、`CrossDomain`(默认 false)。
- **`AddressMq`**：`Topic`、`ContentFormat`(含 `{0}`)、`ISns`(List<string>?)。
- **`AddressParse`**：`ReflectionParam`(object[]?)：`[0]`=基础数据、`[1]`=方法 SN。
- **`ResponseModel`**：`Topic`、`Content`。
- **`BytesModel`**：`Address`、`Describe`、`StartBit`(默认 0)、`Length`(默认 1)、`BoolIndex`(默认 0，-1 表示非布尔位)、`DataType`(默认 Bool)、`EncodingType`(默认 UTF8)、`DataFormat`(默认 DCBA)。
- **`LanguageModel`**：`Source`/`Dictionary`/`AssemblyFile`。
- **`PluginModel`**：`Name`/`Namespace`/`ConfigFormat`/`Path`/`Type`(PluginType)/`Version`。
- **`ParamModel`**：反射 UI 模型（`dataCate`/`subset`/`propertie`/`options` 嵌套）。

### 3.6 订阅配置（`Snet.Core.subscribe.SubscribeData.SCData` 对应）

- **`SubscribeData.SCData`**：`HandleInterval`(默认 1000ms)、`ChangeOut`(默认 true)、`AllOut`(默认 false)、`TaskNumber`(默认 5)。
- 过渡期放 `Snet.Model` 或 `Snet.Core` 均可，**推荐 `Snet.Core.subscribe`**（与 Snet 命名一致），供各 `{Vendor}Data.Basics : SCData` 继承。

## 4. Core 层抽象（`Snet.Core`）

### 4.1 `IDaq` 与 15 个组件接口（`Snet.Model.@interface`）

`IDaq` = 15 个能力接口 + `IDisposable` + `IAsyncDisposable`：

| 接口 | 关键方法 |
|---|---|
| `IOn` | `OnAsync(token)` |
| `IOff` | `OffAsync(hardClose, token)`（同步与异步） |
| `IRead` | `ReadAsync(Address, token)`（多地址走 `Address.AddressArray`） |
| `IWrite` | `WriteAsync(ConcurrentDictionary<string,object>)`、`WriteAsync(ConcurrentDictionary<string,(object value, EncodingType?)>)`、`WriteAsync(ConcurrentDictionary<string,WriteModel>)` |
| `ISubscribe` | `SubscribeAsync(Address, token)`、`UnSubscribeAsync(Address, token)` |
| `IStatus` | `GetStatusAsync(token)` |
| `IEvent` | `OnDataEvent`/`OnDataEventAsync`、`OnInfoEvent`/`OnInfoEventAsync`、`OnLanguageEvent`/`OnLanguageEventAsync` |
| `IArgs` | `GetArgsAsync(...)` |
| `IInstance` | `CreateInstance<T>`/`CreateInstanceAsync<T>`、JSON 变体 |
| `ILog` | `LogOperateSet/Get`（同步 + 异步） |
| `IWA` | `WAOnAsync`/`WAOffAsync`/`WAStatusAsync`/`WARequestExampleAsync` |
| `IObject` | `GetBaseObject()`/`GetBaseObjectAsync()` |
| `ILanguage` | `SetLanguageAsync(LanguageType)`/`GetLanguageAsync()` |
| `IClone` | `CloneThis()`/`CloneThisAsync()` |
| `IPacker` | 见 4.4 |

> Snet 没有独立的 `IUnSubscribe` 接口——`UnSubscribeAsync` 归在 `ISubscribe`。审阅时请以此为准（早期草稿误列 `IUnSubscribe`）。

### 4.2 `CoreUnify<O,D>`（`Snet.Core.extend`）

- **单例管理**：每个闭合 `CoreUnify<O,D>` 按**深度比较的基础配置**为键复用实例，**上限 255 个**（`byte.MaxValue`）；达上限仍返回已登记/深比较相等的实例；`Dispose`/参数更新按键与对象身份移除登记，不误删同键的另一实例。
- **`static Task<O> InstanceAsync(D config, CancellationToken token = default)`**（另有同步 `Instance`）。
- **事件**：经 `IEvent` 提供 3 对事件（6 个）；异步处理器顺序执行，同步按注册顺序。
- **计时**：`BegOperate`/`EndOperate` 自动填充 `OperateResult.RunTime`；`EndOperateAsync` 用 `CancellationToken.None` 收尾（调用方已取消也能返回）。
- **日志**：Serilog（子项目 0 只留接口/适配点）。
- **多语言**：`SetLanguageAsync`/`GetLanguageAsync`，经 `OnLanguageEvent` 广播。
- **实例操作**：`CreateInstance<T>`/`CreateInstanceAsync<T>`（可 JSON）→ 单例池；`GetArgsAsync`/`UpdateArgs`/`GetBasicsArgs`/`GetAutoAllocatingArgsAsync`/`ExistsAutoAllocatingArgs`；`CloneThisAsync`（克隆**不入池**）。
- **`SafeFileName(string?)`**：只取最后一段文件名，跨平台识别 `/` 与 `\`；null/空返回空串。
- **`protected virtual string CN`/`CD`**：中文名/描述，供 `GetArgsAsync` 元数据。

> **为什么单例 + 255 上限**：Snet 一个进程内按配置复用驱动实例（同一 IP/站号不重复建连），255 是单例槽上限。子项目 1 里「每设备一个 `IDaq`」正好映射为「每设备的 `Basics` 配置 → 一个单例」。需在 4.2 的实现单测里钉住「同配置复用 / 深比较相等复用 / 达上限不新建 / Dispose 按身份移除」。

### 4.3 `DaqAbstract<O,D> : CoreUnify<O,D>, IDaq`（`Snet.Core`）

8 个抽象方法（**精确签名**，`token = default`）：

```csharp
public abstract Task<OperateResult> OnAsync(CancellationToken token = default);
public abstract Task<OperateResult> OffAsync(bool hardClose = false, CancellationToken token = default);
public abstract Task<OperateResult> ReadAsync(Address address, CancellationToken token = default);
public abstract Task<OperateResult> WriteAsync(
    ConcurrentDictionary<string, (object value, EncodingType? encodingType)> values,
    CancellationToken token = default);
public abstract Task<OperateResult> SubscribeAsync(Address address, CancellationToken token = default);
public abstract Task<OperateResult> UnSubscribeAsync(Address address, CancellationToken token = default);
public abstract Task<OperateResult> GetStatusAsync(CancellationToken token = default);
public abstract Task<OperateResult> GetBaseObjectAsync(CancellationToken token = default);
```

- **便捷重载（非抽象）**：`WriteAsync(ConcurrentDictionary<string,object>)`（自动 ASCII 后委托）、`WriteAsync(ConcurrentDictionary<string,WriteModel>)`（按 `AddressDataType` 转换后委托；无效值 → `InvalidCastException` 被 catch → 失败 `OperateResult`，消息 `{key} 地址数据类型转换异常:{message}`）。
- **同步包装**：`On()`/`Off(bool)`/`Read(Address)`/`Write(...)`/`Subscribe(Address)`/`UnSubscribe(Address)`/`GetStatus()`/`GetBaseObject()`，内部阻塞等待。
- **静态构造**：注册 `CodePagesEncodingProvider`（GB2312 支持）。
- **`ReadAsync` 管道**：解析 `AddressDetails` → `AddressHandler.ExecuteDispose`（虚拟地址拦截）→ 构帧 → 发送 → 收响应 → 校验 → 按 `DataFormat` 转字节 → 按 `AddressDataType` 解析 → 填 `AddressArray` → 触发 `OnDataEvent` → 返回 `OperateResult`（`ResultData` = `ConcurrentDictionary<string, AddressValue>`）。
- **`GetBaseObjectAsync`**：返回底层通信/驱动对象。

### 4.4 `IPacker` / `PackerHandler` / `BytesHandler`（骨架）

`IPacker` 6 个方法（同步+异步）：

```csharp
OperateResult Packer(Address? address, string protocolTypeKey, int maxByteLength = 0, DataFormat format = DataFormat.ABCD);
Task<OperateResult> PackerAsync(Address? address, string protocolTypeKey, int maxByteLength = 0, DataFormat format = DataFormat.ABCD, CancellationToken token = default);
OperateResult UnPacker(AddressValue addressValue, bool isStringReverseByteWord = false);
Task<OperateResult> UnPackerAsync(AddressValue addressValue, bool isStringReverseByteWord = false, CancellationToken token = default);
OperateResult UnPacker(ConcurrentDictionary<string, AddressValue> pairs, bool isStringReverseByteWord = false);
Task<OperateResult> UnPackerAsync(ConcurrentDictionary<string, AddressValue> pairs, bool isStringReverseByteWord = false, CancellationToken token = default);
```

- `DaqAbstract` 暴露公共字段 `packerHandler : PackerHandler`（`PackerHandler.Instance(typeof(O).Name)`）与 `bytesHandler : BytesHandler`（`BytesHandler.Instance(typeof(O).Name)`）。
- 子项目 0 只落**接口 + 单例处理器骨架 + 透传语义**（协议不支持/符号地址原样返回、null/空点集可返回 null）；具体协议组包引擎（`Snet.Core.packer.IPackerCore`）属协议子项目。

### 4.5 `AddressHandler.ExecuteDispose`（`Snet.Core.handler`）

管道阶段（子项目 0 实现前两段，后两段留桩）：

1. 空值检查 → `QualityType.Exception` 返回。
2. `DataTypeConvert`：字符串 → 30+ 种 `DataType` 变体；数组类型从 JSON 反序列化。
3. `Parse`：按 `AddressParseParam.ReflectionParam[0..1]` 反射执行 → `ParseUnknown`/`ParseError`。
4. `Produce`：`AddressMqParam` 存在时按 `ContentFormat` 发布（即发即弃）。

## 5. 引擎对接映射（子项目 1 目标态）

| 现状（`Uic.Driver`） | 严格 Snet 后 | 代价 |
|---|---|---|
| `IDriver.Open(ctx)` → `IConn` | `O.InstanceAsync(config)` → `IDaq` | 每设备一个 `IDaq` 单例；`config` = 设备 `{Vendor}Data.Basics` |
| `conn.ProbeAsync` | `daq.OnAsync()` + `daq.GetStatusAsync()` | — |
| `conn.ReadAsync(spans)` → `RawSample[]` | `daq.ReadAsync(Address)` → `OperateResult{ResultData=dict<AddressValue>}` | 无批量 `spans`；质量看 `AddressValue.Quality` |
| `conn.WriteAsync(commands)` | `daq.WriteAsync(dict<string,(object,EncodingType?)>)` | 按 `AddressName` 键写；`ByteOrder` 移入驱动 |
| `ISubscriptionConn.Subscribe(points,onSample)` | `daq.SubscribeAsync(Address)` + `OnDataEventAsync` | 订阅引擎轮询 + 事件总线 |
| `ErrorKind`/`Temporary` → 重试/熔断 | `OperateResult.Status/Message` | **丢失可重试判定** |
| 9 态 `Quality` → 健康分桶 | 6 态 `QualityType` | **丢失 Stale/Timeout/CommError/AddressError** |
| `ReadPlanner`（area/offset 合并去重） | 无（`AddressName` 不透明） | **批量合并下移或缺省** |
| `Capabilities` → `/api/v1/drivers` + UI 徽标 | 无 | **删除** |

## 6. 真删清单与测试/文档影响（子项目 1 才执行）

- **删/改写**：9 态质量相关（`contract/health_*`、`fault/*` 质量分桶）、`Capabilities` 元数据断言、`ErrorKind` 退避/熔断断言、`ReadPlanner` 结构化批量断言。
- **北向契约**：`quality` 线格式、`/api/v1/drivers` 的 `capabilities` 字段——`dotnet/docs/northbound-api.md`、`architecture.md`、`requirements-traceability.md`、`testing.md` 同步改。
- **配置模型**：点位从「结构化 `address` + `byteOrder`」变为「`addressName` 字符串」——`Point` 结构、点表 CSV、模板、校验都要改。
- **保留并重算**：样本发布/outbox/SSE 等不依赖驱动原语的部分。

> 影响清单以子项目 1 的实际代码扫描为准；本 spec 先锁定方向，不逐个列用例编号。

## 7. 风险与开放问题

1. **`DataType`/`Address` 命名并存**：0a/0b 期间 `Snet.Model` 与 `Uic.Domain` 同名类型共存。措施：新项目不进入现有项目的 `using` 引用链；子项目 1 一次性切换并删除旧类型。
2. **255 单例上限 vs 多设备**：若一进程设备 >255 且配置各异，会触顶。措施：在 `CoreUnify` 单测里钉住边界行为（返回已登记/深比较相等实例，只在确需新建时拒绝），子项目 1 前评估设备规模。
3. **`ByteOrder` 消失**：Snet 用 `DataFormat`（`BytesModel`/`Packer`）+ 驱动内部端序，网关的 `ByteOrder` 四态需在驱动迁移时映射到 `DataFormat`，不是简单删除。
4. **BCD/Bytes**：Snet `DataType` 无 BCD；Modbus BCD 点需驱动内部换算，`Bytes` 用 `ByteArray`。
5. **protobuf 依赖**：`AddressValueSimplify` 的 `[ProtoContract]` 只落 POCO 特性占位；真引用放「序列化」子项目，先以 `System.Text.Json` 等价契约跑通。
6. **单例键的「深度比较」**：`Basics` 可能含大量字段，深比较需要稳定实现（`ValueType`/记录/自定义 Equals）。子项目 0 先规定「按公开属性值做结构相等」，实现细节在计划里定。
7. **`TImer`/`RunTime` 语义**：`RunTime` 默认 8ms 常数、父子工厂默认值需与 Snet 一致，避免「耗时永远是 8」的误导（单测钉住）。

## 8. 验收标准（非空验证纪律）

子项目 0 的每个断言必须**可独立扰动**（改动对应实现即该断言 FAIL，扰动互不掩盖），不采纳分组通配、不以「无自动断言」为完成。至少覆盖：

- **枚举**：40 个 `DataType` 数值正确；别名两两**不相等**（`Single≠Float` 等 6 组）；`QualityType`/`EncodingType` 代码页/`AddressType` 数值。
- **结果模型**：`OperateResult.CreateSuccessResult`/`Failure` 的 `Status/Message/RunTime/ResultData` 正确；`GetSource<T>` 仅转换非空 `ResultData`；`GetDetails` 各重载；`ToString()` JSON 字段名稳定。
- **地址模型**：`Address.CheckAddress()` 对空 `AddressName` 拒绝；`RemoveVirtualAddress`/`GetRealityAddressCount`；`AddressValue.SET` 复制全部基础属性；`GetSimplify` 的 9 字段与 `Ts` 保真。
- **事件**：`EventingWrapperAsync` 顺序触发；`OperationCanceledException` 静默；异常路由到 `onException`；`Takeover` 快照。
- **`CoreUnify`**：`InstanceAsync` 同配置复用、深比较相等复用、`Dispose` 按身份移除、255 边界、`CloneThis` 不入池。
- **`DaqAbstract`**：8 抽象方法签名（编译期）；便捷写重载的 `InvalidCastException` → 失败 `OperateResult` 语义；静态构造注册 `CodePagesEncodingProvider`。
- **`AddressHandler`**：null/空 → `Exception`；`DataTypeConvert` 标量/数组；`Parse` 成功 → `ParseUnknown`、失败 → `ParseError`。
- **`IPacker`**：不支持协议原样透传；null/空点集返回 null；`UnPacker` 键为地址名、`AddressName` 保留原地址。

## 9. 非目标（本子项目不做）

- 不实现任何具体协议（Modbus/S7/三菱/…）。
- 不实现通信层/WebAPI/插件/订阅引擎/MQ/MQTT 等重型运行时。
- 不改引擎、北向、UI、配置模型（子项目 1）。
- 不引 Snet NuGet 包、不引 `protobuf-net`。

## 10. 决策记录

| 决策 | 选择 | 依据 |
|---|---|---|
| 复刻层次 | 全量对齐（含 35+ 协议） | 用户明确 |
| 复刻形态 | 重构现有驱动层（演进） | 用户明确 |
| 冲突取舍 | 严格 Snet 原样优先 | 用户明确 |
| 网关运维原语 | 真删、完全对齐 Snet | 用户明确 |
| 命名空间 | `Snet.*`（项目名 `Uic.Snet.*`） | 「一模一样」 |
| 目标框架 | `net10.0` | 仓库一致 |
| protobuf | POCO + 特性占位，依赖延后 | 避免过早引第三方 |