# Snet 统一抽象层复刻（子项目 0）实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在 `net10-beta` 上自建 Snet 风格的统一抽象层（`Uic.Snet.Model` + `Uic.Snet.Core` 的模型与抽象基类），配隔离单测；不接线引擎、不改既有 `Uic.Driver`。

**Architecture:** 新建两个类库项目（命名空间照搬 `Snet.Model.*` / `Snet.Core.*`）与一个独立测试工程。先落 Model 层（枚举/事件/结果/地址/配置），再落 Core 层（`IDaq` 15 接口、`CoreUnify<O,D>` 单例池、`DaqAbstract<O,D>` 8 抽象方法、`AddressHandler` 管道、`IPacker` 骨架）。重型运行时（通信/WebAPI/插件/MQ）留签名桩，后续子项目实现。

**Tech Stack:** .NET 10（`net10.0`）、C# latest、`System.Text.Json`、`System.Text.Encoding.CodePages`（`CodePagesEncodingProvider`）、仓库自带自包含测试运行器。不引 Snet NuGet 包、不引 `protobuf-net`。

---

## 0. 环境与命令（每次构建/测试前置）

```bash
export DOTNET_ROOT=/media/wanli/WD_SSD1/home/wanli/Development/dotnet-sdk-10
export PATH=$DOTNET_ROOT:$PATH
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

- 构建（首次需还原，异步如常）：`dotnet build -c Release /m:1 -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false <项目>`
- 跑 snet 测试：`dotnet run --project tests/Uic.Snet.Tests -c Release -- --filter snet`
- 本计划**不**触碰 `tests/Uic.Tests` 的 524 基线；`snet/*` 用例全部在新工程里。

## 1. 文件结构（先锁定边界）

```
dotnet/src/Uic.Snet.Model/                 # 类库：Snet.Model.*
  Uic.Snet.Model.csproj
  Enum/Enums.cs                            # 全部枚举
  Event/EventArgsAsync.cs                  # 事件基类/委托/包装器
  Result/Models.cs                         # BaseModel 结果模型族 + CustomException
  Data/Address.cs                          # Address / AddressDetails
  Data/AddressValue.cs                     # AddressValue / AddressValueSimplify / …Protobuf
  Data/ConfigModels.cs                     # WriteModel/WAModel/AddressMq/…/BytesModel/ParamModel
  Subscribe/SCData.cs                      # SubscribeData.SCData

dotnet/src/Uic.Snet.Core/                  # 类库：Snet.Core.*
  Uic.Snet.Core.csproj
  Core/Data/ByteConverter.cs               # 类型转换（对齐 Snet 转换规则）
  Core/Data/AddressValueModel.cs           # ResultData / ResultDataArray / ModelToAddress
  Core/Data/AddressHandler.cs              # 读/写/订阅处理管道（核心）
  Core/Data/Packer.cs                      # IPacker / IBasePacker / PackerManager
  Core/Data/UnifyManager.cs                # CoreUnify<O,D> 单例池
  Core/Data/LogManager.cs                  # LogManager 静态日志门面
  Core/Instance/InstanceManager.cs         # 实例注册表（Id→IInstance）
  Core/Instance/InstanceWindow.cs          # 实例窗口（生命周期）
  Core/Management/ServiceManager.cs        # ServiceManager<O,D> 组件生命周期
  Core/Communication/*.cs                  # ICommunication 接口族（签名桩）
  Core/Management/IEventManager.cs         # IEventManager + 委托类型
  Core/Management/ILanguageManager.cs      # ILanguageManager
  Core/Object/IObjectManager.cs            # IObject + 对象基类（签名桩）
  Core/Communication/MessageBus/*.cs       # IEventBus/IEventBusHandle（签名桩）
  Core/Communication/MQ/*.cs               # IMQManager（签名桩）
  Core/Communication/WebAPI/*.cs           # IWebApiManager（签名桩）
  Core/Icq/*.cs                            # ICQ/IMemoryManager/ITimeManager（签名桩）
  Core/Instance/IClone.cs                  # IClone
  Core/IDA/IDaq.cs                         # IDaq 15 组件接口
  Core/IDA/DaqAbstract.cs                  # DaqAbstract<O,D> 抽象基类
  Core/IDA/EncodingHelper.cs               # CodePagesEncodingProvider 静态构造

dotnet/tests/Uic.Snet.Tests/               # 独立测试工程（隔离）
  Uic.Snet.Tests.csproj
  Framework/TestRunner.cs                  # 链接既有 TestRunner（见任务 1c）
  Program.cs                                # Register + RunAsync
  Snet/EnumsTests.cs
  Snet/AddressTests.cs
  Snet/AddressValueTests.cs
  Snet/ResultTests.cs
  Snet/EventTests.cs
  Snet/CoreUnifyTests.cs
  Snet/DaqAbstractTests.cs
  Snet/PackerTests.cs
  Snet/ConverterTests.cs
```

## 2. 构建顺序与依赖

```
Model（任务 1–5，纯 POCO，无外部依赖）
  └─ Core 依赖 Model（任务 6–16）
       └─ 测试工程引用 Model + Core（任务 1c，随任务 2 一起建好骨架，后续每任务加用例文件）
```

- 每个任务 = 一次提交，中文 message，`git add -A && git commit -F <file>`。
- 每个断言任务须含**独立扰动点**：临时改坏一处，确认新用例 FAIL 后再还原；不采纳分组通配。
- 不改 `Uic.Driver`、不改 `Uic.Domain`、不动引擎。`dotnet/uic.sln` 仅在任务 2 加入新项目。

## 3. 参考事实（照抄，勿凭记忆）

- `IDaq`（15 组件接口）：`IOn IOff(bool)` / `IOn IRead(Address, Action<ResultData>)` / `IOn IWrite(Address, Action<ResultData>)` / `ISubscribe ISubscribe(Address, Action<SCData>)` / `IStatus IStatus()` / `IEvent IEvent` / `IArgs IArgs` / `IInstance IInstance` / `ILog ILog` / `IWA IWA` / `IObject IObject` / `ILanguage ILanguage` / `IClone IClone` / `IPacker IPacker`，外加 `IAsyncDisposable` + `IDisposable`。**无独立 `IUnSubscribe`**（`UnSubscribeAsync` 归 `ISubscribe`）。
- `DaqAbstract<O,D>`（8 抽象方法）：`IOffAsync` / `IReadAsync` / `IWriteAsync` / `ISubscribeAsync` / `IUnSubscribeAsync` / `GetStatus` / `GetBaseObject` + 同步包装 `On()` / `Off()` / `Read()` / `Write()` / `Subscribe()` / `UnSubscribe()` / `Status()`。
- `CoreUnify<O,D>`：按深比较配置复用，上限 255，静态 `Core` 单例。
- `IPacker`（6 方法）：`GetBytes(object)` / `GetBytes(string)` / `GetObject(byte[])` / `GetObject(string)` / `GetString(byte[])` / `GetString(string)`。
- `AddressValue` 逐点 `Quality`；6 值 `QualityType`：None=-1/Exception=0/Normal=1/DataTypeError=2/ParseUnknown=3/ParseError=4。
- `DataType` 40 值：标量 0–22，数组 23–39。**别名是不相等的不同枚举值**（`Single`=4 ≠ `Float`=5，`Int16`=6 ≠ `Short`=7，`Int32`=10 ≠ `Int`=11，`Int64`=14 ≠ `Long`=15，`UInt32`=12 ≠ `Uint`=13，`UInt64`=16 ≠ `Ulong`=17）。测试须逐一断言不相等。
- `EncodingType` 8 值：ANSI=0/GB2312=936/Unicode=1200/BigEndianUnicode=1201/ASCII=20127/UTF32=12000/BigEndianUTF32=12001/UTF8=65001。
- `OperateResult` 工厂：`Operate.CreateSuccessResult()` / `Operate.CreateSuccessResult(data)` / `Operate.CreateFailedResult(msg)` / `Operate.CreateFailedResult<T>(msg)`。
- `ResultData` 默认 `ConcurrentDictionary<string, AddressValue>`；含 `IsSuccess`/`ResultValue`/`Message`/`ToAddressValue`。

## 4. 任务清单

每个任务含：目标、产物（文件）、关键代码骨架、验收（含**独立扰动点**）、提交。扰动点写进测试注释，执行者须逐一实测（改坏→FAIL→还原）。

---

### 任务 1 — 项目骨架与测试工程（0a 前置）

**目标**：建 `Uic.Snet.Model`、`Uic.Snet.Core`、测试工程 `Uic.Snet.Tests`，能空跑构建 + 空测试通过；不动解决方案既有项以外的东西。

**产物**：
- `src/Uic.Snet.Model/Uic.Snet.Model.csproj`（`net10.0`，`LangVersion=latest`，`InvariantGlobalization=false`，无第三方依赖）。
- `src/Uic.Snet.Core/Uic.Snet.Core.csproj`（`net10.0`，`ProjectReference` → `Uic.Snet.Model`）。
- `tests/Uic.Snet.Tests/Uic.Snet.Tests.csproj`（`Exe`，`FrameworkReference Microsoft.AspNetCore.App` 非必需——本层不碰 Kestrel，可省；`ProjectReference` → Model + Core）。
- `tests/Uic.Snet.Tests/Framework/TestRunner.cs`：以 `<Compile Include="..\..\..\Uic.Tests\Framework\TestRunner.cs" Link="Framework/TestRunner.cs"/>` 链接既有运行器（不复制，避免双份漂移）。
- `tests/Uic.Snet.Tests/Program.cs`：只 `Register` 一个 `snet/placeholder` 占位用例并 `RunAsync`。

**骨架 csproj（Model）**：
```xml
<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFramework>net10.0</TargetFramework>
    <LangVersion>latest</LangVersion>
    <Nullable>enable</Nullable>
    <ImplicitUsings>enable</ImplicitUsings>
    <InvariantGlobalization>false</InvariantGlobalization>
    <RootNamespace>Snet.Model</RootNamespace>
  </PropertyGroup>
</Project>
```

**Program.cs**：
```csharp
using Uic.Tests;
var tests = new List<TestCase>();
Snet.PlaceholderTests.Register(tests);
return await TestRunner.RunAsync(tests, args);
```

**验收**：`dotnet build -c Release`（三工程）+ `dotnet run --project tests/Uic.Snet.Tests -c Release -- --filter snet` 输出 1 passed。`Uic.Tests` 的 524 基线**不参与**本任务构建（未引用新项目，互不感知）。

**扰动点**：把占位用例断言从 `Equal(1,1)` 改成 `Equal(1,2)` → FAIL；还原。

**提交**：`git add -A && git commit -F <msg文件>`，message「snet(0a): 搭建 Snet.Model/Core 与隔离测试工程骨架」。

---

### 任务 2 — 枚举（Model）+ 枚举测试

**目标**：`Snet.Model.@enum.Enums.cs` 落全部枚举，数值/别名严格照 spec 3.1。

**产物**：`Enum/Enums.cs`——`DataType`(40)、`QualityType`(6)、`EncodingType`(8)、`AddressType`(6)、`DataFormat`、`LanguageType`、`PluginType`。除 `DataFormat` 外均加 `[JsonConverter(typeof(JsonStringEnumConverter))]`。

**关键骨架**：
```csharp
namespace Snet.Model.@enum;

[JsonConverter(typeof(JsonStringEnumConverter))]
public enum DataType : byte
{
    None = 0, Byte = 1, Bool = 2, Double = 3, Float = 4, Single = 5, Short = 6, Int16 = 7,
    Ushort = 8, UInt16 = 9, Int = 10, Int32 = 11, Uint = 12, UInt32 = 13, Long = 14, Int64 = 15,
    Ulong = 16, UInt64 = 17, DateTime = 18, Date = 19, Time = 20, String = 21, Char = 22,
    ByteArray = 23, BoolArray = 24, DoubleArray = 25, FloatArray = 26, SingleArray = 27,
    ShortArray = 28, Int16Array = 29, UshortArray = 30, UInt16Array = 31, IntArray = 32,
    Int32Array = 33, UintArray = 34, UInt32Array = 35, LongArray = 36, Int64Array = 37,
    UlongArray = 38, UInt64Array = 39
}

[JsonConverter(typeof(JsonStringEnumConverter))]
public enum QualityType : sbyte { None = -1, Exception = 0, Normal = 1, DataTypeError = 2, ParseUnknown = 3, ParseError = 4 }

[JsonConverter(typeof(JsonStringEnumConverter))]
public enum EncodingType : int { ANSI = 0, GB2312 = 936, Unicode = 1200, BigEndianUnicode = 1201, ASCII = 20127, UTF32 = 12000, BigEndianUTF32 = 12001, UTF8 = 65001 }

[JsonConverter(typeof(JsonStringEnumConverter))]
public enum AddressType : byte { Reality = 0, VirtualStatic = 1, VirtualDynamic_Random = 2, VirtualDynamic_RandomScope = 3, VirtualDynamic_Order = 4, VirtualDynamic_OrderScope = 5 }
// DataFormat: ABCD/CDAB/BADC/DCBA 等（字符串或枚举，取 Snet 原样）；LanguageType；PluginType(Daq=0,Mq=1)
```

**验收**（`Snet/EnumsTests.cs`，`Register` 加 `snet/enums/*`）：逐一断言 `DataType` 40 值数值；6 组别名**不相等**（`Single!=Float`、`Int16!=Short`、`Int32!=Int`、`UInt32!=Uint`、`Int64!=Long`、`UInt64!=Ulong`）；`QualityType` 6 值含 `None=-1`；`EncodingType.GB2312==936 && UTF8==65001`；`AddressType` 6 值；JSON 序列化 `DataType.Float` → `"Float"`（字符串线格式）。

**扰动点**：把 `Float` 改成 `=5`（与 `Single` 同值）→ 别名不相等断言 FAIL；还原。把 `GB2312` 改 930 → 代码页断言 FAIL。

**提交**：「snet(0a): 落 Snet.Model 枚举（DataType40/Quality6/Encoding8/Address6）」。

---

### 任务 3 — 事件基础设施（Model）+ 事件测试

**目标**：`Snet.Model.@event` 落 `EventArgsAsync`/`EventHandlerAsync<TEvent>`/`EventingWrapperAsync<TEvent>`。

**产物**：`Event/EventArgsAsync.cs`。

**骨架**：
```csharp
namespace Snet.Model.@event;

public class EventArgsAsync
{
    public CancellationToken CancellationToken { get; init; }
    public static EventArgsAsync Empty { get; } = new();
    public static EventArgsAsync CreateOrDefault(CancellationToken ct = default) => ct.CanBeCanceled ? new() { CancellationToken = ct } : Empty;
}

public delegate Task EventHandlerAsync<in TEvent>(object? sender, TEvent e) where TEvent : EventArgsAsync;

public struct EventingWrapperAsync<TEvent> where TEvent : EventArgsAsync
{
    private volatile EventHandlerAsync<TEvent>? _handlers;
    private readonly Action<Exception>? _onException;
    public EventingWrapperAsync(Action<Exception>? onException = null) => _onException = onException;
    public void AddHandler(EventHandlerAsync<TEvent> h) { /* CAS 合并不可变快照 */ }
    public void RemoveHandler(EventHandlerAsync<TEvent> h) { /* CAS 移除 */ }
    public async Task InvokeAsync(object? sender, TEvent e)
    {
        var snap = _handlers; if (snap is null) return;
        foreach (EventHandlerAsync<TEvent> h in snap.GetInvocationList())
        {
            try { await h(sender, e); }
            catch (OperationCanceledException) { /* 静默 */ }
            catch (Exception ex) { _onException?.Invoke(ex); }
        }
    }
}
```

**验收**（`Snet/EventTests.cs`）：注册 3 个 handler 按注册**顺序** await 执行（用 `List<int>` 记录序号）；抛 `OperationCanceledException` 的 handler 后续仍执行且不计异常；普通异常路由到 `onException`；`RemoveHandler` 后不再触发；`Takeover`（替换快照）后旧 handler 失效。

**扰动点**：把 `foreach` 改成不 await（并发）→ 顺序断言（`SequenceEqual([1,2,3])`）FAIL；还原。把 `catch (OperationCanceledException)` 删除 → 静默断言 FAIL。

**提交**：「snet(0a): 落 Snet.Model 事件基础设施（EventArgsAsync/EventingWrapperAsync）」。

---

### 任务 4 — 结果模型（Model）+ 结果测试

**目标**：`Snet.Model.data` 落结果模型族 + `CustomException`，继承链照 spec 3.3。

**产物**：`Result/Models.cs`。

**骨架**：
```csharp
namespace Snet.Model.data;

public abstract class EventArgsAsync { /* 见任务 3，Model 内不重复：实际类型在 @event，这里 using */ }

public abstract class BaseModel
{
    public bool Status { get; set; }
    public string? Message { get; set; }
    public DateTime Time { get; set; } = DateTime.Now;
    protected BaseModel() { }
    protected BaseModel(bool status, string? message) { Status = status; Message = message; }
    protected BaseModel(BaseModel r) { Status = r.Status; Message = r.Message; Time = r.Time; }
    public bool GetDetails(out string? message) { message = Message; return Status; }
    public bool GetDetails(out BaseModel result) { result = this; return Status; }
    public override string ToString() => JsonSerializer.Serialize(this);
}

public class ResultModel : BaseModel
{
    public object? ResultData { get; set; }
    public T? GetSource<T>() => ResultData is T t ? t : default;
    public bool GetDetails(out object? resultData) { resultData = ResultData; return Status; }
    public bool GetDetails<T>(out T? resultData) { resultData = ResultData is T t ? t : default; return Status; }
    public bool GetDetails(out object? resultData, out string? message) { resultData = ResultData; message = Message; return Status; }
    public bool GetDetails(out string? message, out object? resultData) { message = Message; resultData = ResultData; return Status; }
    public bool GetDetails<T>(out T? resultData, out string? message) { resultData = ResultData is T t ? t : default; message = Message; return Status; }
    public bool GetDetails(out string? message, out T? resultData) { message = Message; resultData = ResultData is T t ? t : default; return Status; }
}

public class OperateResult : ResultModel
{
    public int RunTime { get; set; }
    public OperateResult() { }
    public OperateResult(bool status, string? message, int runTime = 8, object? resultData = null)
    { Status = status; Message = message; RunTime = runTime; ResultData = resultData; }
    public static OperateResult CreateSuccessResult(string msg, int? runTime = null) => new(true, msg, runTime ?? 8);
    public static OperateResult CreateSuccessResult<T>(string msg, T data, int? runTime = null) => new(true, msg, runTime ?? 8, data);
    public static OperateResult CreateFailureResult(string msg, int? runTime = null) => new(false, msg, runTime ?? 8);
}

public class EventInfoResult : BaseModel { /* 工厂成功/失败 */ }
public class EventDataResult : ResultModel { /* 工厂 + GetDetails(out EventDataResult) */ }
public class EventLanguageResult : EventArgsAsync { /* Status/Message/Language/Time，平行分支，4 GetDetails + 4 工厂 */ }

public class CustomException : Exception
{
    public CustomException() { }
    public static CustomException Create(string? msg, [CallerFilePath] string file = "", [CallerMemberName] string member = "", [CallerLineNumber] int line = 0)
        => new($"file {Path.GetFileName(file)} the {member} method {line} line exception: {msg}");
    public static CustomException CreateAsync(Task t, [CallerFilePath] string file = "", [CallerMemberName] string member = "", [CallerLineNumber] int line = 0)
        => Create(t.Exception?.Message, file, member, line);
}
```

> 注意：`EventArgsAsync` 定义在 `Snet.Model.@event`（任务 3），`BaseModel` 继承它。执行者按真实继承 `Snet.Model.@event.EventArgsAsync`。

**验收**（`Snet/ResultTests.cs`）：`CreateSuccessResult("ok")` → `Status==true && Message=="ok" && RunTime==8`；`CreateSuccessResult<dict>("ok",d)` → `GetSource<dict>()` 同一引用；`CreateFailureResult("bad")` → `Status==false && RunTime==8`；`GetSource<int>()` 对非 int `ResultData` 返回 `default`；各 `GetDetails` 重载解构正确；`ToString()` 含 `Status`/`Message` 字段名（JSON 稳定）；`CustomException.Create` 消息含文件名/方法名/行号。

**扰动点**：把 `RunTime ?? 8` 的 `8` 改 `0` → RunTime 断言 FAIL；还原。删 `CreateSuccessResult<T>` 的 `GetSource` 分支 → `GetSource` 断言 FAIL。

**提交**：「snet(0a): 落 Snet.Model 结果模型族（BaseModel/ResultModel/OperateResult 等）」。

---

### 任务 5 — 地址系统 + 配置模型 + SCData（Model）+ 地址测试

**目标**：`Snet.Model.data` 落 `Address`/`AddressDetails`/`AddressValue`/`AddressValueSimplify`(+Protobuf 容器)、配置模型、`SubscribeData.SCData`。

**产物**：`Data/Address.cs`、`Data/AddressValue.cs`、`Data/ConfigModels.cs`、`Subscribe/SCData.cs`。

**骨架要点**（照 spec 3.4/3.5/3.6）：
- `Address`：`SN`(init `Guid.NewGuid().ToUpperNString()`)、`List<AddressDetails> AddressArray`、`CreationTime`；`GetAddressInfo(name, anotherName=null)`、`CheckAddress()`（`AddressName` 空 → false）、`RemoveVirtualAddress()`、`GetRealityAddressCount()`（`AddressType==Reality` 计数）。
- `AddressDetails`：独立 POCO，多构造重载；`EncodingType` 默认 `UTF8`（`null` 入参映射 UTF8）；`AddressDataType` 默认 `String`；`AddressType` 默认 `Reality`；`IsEnable` 默认 true。
- `AddressValue : AddressDetails`：`Quality`(默认 None)、`Message`、`ResultValue`、`OriginalValue`、`Time`；`GetDetails(...out QualityType)`、`GetSimplify()`、`SET(AddressDetails)`（复制全部基础属性）、`SET(object? value, byte[] source, DateTime time, BytesModel param, string? msg, QualityType quality)`。
- `AddressValueSimplify`：9 字段 `[ProtoContract]`+`[ProtoMember(1..9)]`（POCO 占位，不引 protobuf-net）。
- `BytesModel`：`Address`/`Describe`/`StartBit=0`/`Length=1`/`BoolIndex=0`(-1 非布尔)/`DataType=Bool`/`EncodingType=UTF8`/`DataFormat=DCBA`。
- 其余配置：`WriteModel`(Value 非空校验)、`WAModel`(127.0.0.1/6688/CrossDomain=false)、`AddressMq`、`AddressParse`(ReflectionParam[0]基础[1]SN)、`ResponseModel`、`LanguageModel`、`PluginModel`、`ParamModel`。
- `SubscribeData.SCData`：`HandleInterval=1000`、`ChangeOut=true`、`AllOut=false`、`TaskNumber=5`。

**验收**（`Snet/AddressTests.cs` + `Snet/AddressValueTests.cs`）：
- `CheckAddress()`：`AddressName` 空 → false，非空 → true。
- `RemoveVirtualAddress()` 后 `GetRealityAddressCount()` 只数 Reality。
- `AddressValue.SET(AddressDetails)` 复制后各属性相等；`GetSimplify()` 9 字段与源一致（`Ts` 保真）。
- `AddressValue.Setting` 失败态 `Quality`。
- 配置默认值断言（`WAModel.Port==6688`、`BytesModel.Length==1 && BoolIndex==0`、`SCData.HandleInterval==1000 && ChangeOut==true`）。
- JSON 序列化 `AddressValueSimplify.VAL` 走字符串、`Ts` 为 long ticks。

**扰动点**：`CheckAddress` 去掉空判 → 空名断言 FAIL；`GetSimplify` 漏赋 `Ts` → 保真断言 FAIL；`SCData.ChangeOut` 默认改 false → 断言 FAIL。

**提交**：「snet(0a): 落 Snet.Model 地址系统/配置模型/SCData」。

> **0a 里程碑**：Model 层全量落地，`Uic.Snet.Tests` 全绿，`Uic.Tests` 524 基线不受影响（未引用）。执行者在此打标签 `snet-0a`。

---

## 4b. Core 层任务（0b）

### 任务 6 — ByteConverter（Core）+ 转换测试

**目标**：`Snet.Core.handler` 或 `Snet.Core.data` 落类型转换骨架（字符串 ↔ 30+ `DataType`、数组 JSON 反序列化）。

**产物**：`Core/Data/ByteConverter.cs`（静态类，`ConvertString(string, DataType)` / `ConvertBack(object, DataType)`，未支持类型抛 `InvalidCastException`）。

**验收**（`Snet/ConverterTests.cs`）：`"1.5"→Float==1.5f`；`"65"→Byte`；数组 `"[1,2,3]"→IntArray` 长度 3；不支持类型 → `Throws<InvalidCastException>`。

**扰动点**：`ConvertBack` 对未支持类型返回 null 而非抛 → `Throws` 断言 FAIL。

**提交**：「snet(0b): 落 ByteConverter 类型转换骨架」。

---

### 任务 7 — ResultData / ModelToAddress（Core）+ 测试

**目标**：`Snet.Core.data` 落 `ResultData`（`ConcurrentDictionary<string, AddressValue>` 封装，`IsSuccess`/`ResultValue`/`ToAddressValue`）、`ResultDataArray`、`ModelToAddress`。

**骨架**：
```csharp
namespace Snet.Core.data;

public class ResultData : ConcurrentDictionary<string, AddressValue>
{
    public bool IsSuccess => Values.All(v => v.Quality is QualityType.Normal or QualityType.None);
    public object? ResultValue => Count == 1 ? Values.First().ResultValue : Values.ToDictionary(k => k.Key, v => v.ResultValue);
    public AddressValue ToAddressValue() => Count == 1 ? Values.First() : new AddressValue();
}
```

**验收**（`Snet/Core/ResultDataTests.cs` 或并入 ResultTests）：单值 `ResultValue` 取该值；多值 `ResultValue` 为字典；全 Normal → `IsSuccess==true`；含 Exception → false；空字典 `ToAddressValue()` 不抛。

**扰动点**：`IsSuccess` 去掉 None 分支 → None 场景断言 FAIL。

**提交**：「snet(0b): 落 ResultData/ModelToAddress」。

---

### 任务 8 — IDaq + 15 组件接口（Core，@interface）+ 编译/契约测试

**目标**：`Snet.Model.@interface`（Core 引用 Model）落 `IDaq` 15 接口 + `IDisposable`/`IAsyncDisposable`，签名严格照 spec 4.1。

**产物**：`Core/IIDA/IDaq.cs` 及同目录各接口文件（或单文件分区）。

**骨架**（节选，全部照抄）：
```csharp
namespace Snet.Model.@interface;

public interface IOn { Task<OperateResult> OnAsync(CancellationToken token = default); }
public interface IOff { Task<OperateResult> OffAsync(bool hardClose = false, CancellationToken token = default); }
public interface IRead { Task<OperateResult> ReadAsync(Address address, CancellationToken token = default); }
public interface IWrite
{
    Task<OperateResult> WriteAsync(ConcurrentDictionary<string, object> values, CancellationToken token = default);
    Task<OperateResult> WriteAsync(ConcurrentDictionary<string, (object value, EncodingType? encodingType)> values, CancellationToken token = default);
    Task<OperateResult> WriteAsync(ConcurrentDictionary<string, WriteModel> values, CancellationToken token = default);
}
public interface ISubscribe { Task<OperateResult> SubscribeAsync(Address a, CancellationToken t = default); Task<OperateResult> UnSubscribeAsync(Address a, CancellationToken t = default); }
public interface IStatus { Task<OperateResult> GetStatusAsync(CancellationToken token = default); }
public interface IEvent { /* OnDataEvent/OnDataEventAsync/OnInfoEvent/OnInfoEventAsync/OnLanguageEvent/OnLanguageEventAsync */ }
public interface IArgs { /* GetArgsAsync 系列 */ }
public interface IInstance { /* CreateInstance/CreateInstanceAsync 泛型 + JSON 变体 */ }
public interface ILog { /* LogOperateSet/Get 同步+异步 */ }
public interface IWA { /* WAOnAsync/WAOffAsync/WAStatusAsync/WARequestExampleAsync */ }
public interface IObject { Task<OperateResult> GetBaseObjectAsync(CancellationToken token = default); }
public interface ILanguage { Task<OperateResult> SetLanguageAsync(LanguageType l, CancellationToken t = default); Task<OperateResult> GetLanguageAsync(CancellationToken t = default); }
public interface IClone { OperateResult CloneThis(); Task<OperateResult> CloneThisAsync(CancellationToken t = default); }
public interface IPacker { /* 见任务 13 */ }

public interface IDaq : IOn, IOff, IRead, IWrite, ISubscribe, IStatus, IEvent, IArgs, IInstance,
                   ILog, IWA, IObject, ILanguage, IClone, IPacker, IDisposable, IAsyncDisposable { }
```

> 说明：`IRead`/`IStatus`/`IInstance` 等在真实 Snet 里方法多带 `CancellationToken` 且部分有同步孪生；本计划按 spec 4.1 表落**最小可用签名**，`CancellationToken` 一律 `= default` 可省参。执行时若能从 gitee 抓到更精确签名，以「一模一样」为准对齐（本任务允许补建一个 `{Vendor}Operate` 编译探针确保接口可继承，探针不入库或放测试工程内）。

**验收**：测试工程内定义 `class Probe : IDaq { /* 全部显式实现，方法体返回 CreateSuccessResult */ }`，编译通过即证明 15 接口签名自洽、可多重继承（`IEvent` 的 `event` 用字段实现）。断言：`Probe` 实现 `IDaq`；`(IDaq)probe` 非 null；调用 `OnAsync` 返回 `Status==true`。

**扰动点**：删掉 `IDaq` 继承列表里任一接口（如 `IWA`）→ `Probe` 未实现全部 → 编译失败（契约测试 FAIL）。

**提交**：「snet(0b): 落 IDaq 与 15 组件接口」。

---

### 任务 9 — CoreUnify<O,D>（Core.extend）+ 单例测试

**目标**：落单例池 + 深比较复用 + 255 上限 + 计时 + 事件三对 + 安全文件名，`static Core` 单例。

**产物**：`Core/extend/CoreUnify.cs`。

**骨架**（照 spec 4.2 + 抓取事实）：
```csharp
namespace Snet.Core.extend;

public abstract class CoreUnify<O, D> : IArgs, IInstance, IEvent, ILog, ILanguage, IClone, IDisposable, IAsyncDisposable
    where O : class, new() where D : class, new()
{
    protected static readonly ConcurrentDictionary<D, O> objList = new();
    protected static readonly int maxInstanceCount = byte.MaxValue; // 255
    protected static readonly SemaphoreSlim sem = new(1, 1);
    protected virtual string CN => O.Name; protected virtual string CD => O.Name;

    public static async Task<O> InstanceAsync(D? param = null, CancellationToken token = default)
    {
        param ??= new D();
        await sem.WaitAsync(token);
        try
        {
            if (objList.TryGetValue(param, out var exist)) return exist;
            foreach (var kvp in objList) if (kvp.Key.Comparer(param)) { objList.TryAdd(param, kvp.Value); return kvp.Value; }
            if (objList.Count >= maxInstanceCount) return objList.Values.First(); // 触顶返回已登记
            var inst = CreateInstance(param);
            objList.TryAdd(param, inst);
            return inst;
        }
        finally { sem.Release(); }
    }
    protected abstract O CreateInstance(D param); // 反射调 ctor(D)
    protected bool Comparer(D a, D b) => StructuralEqualityComparer.Equals(a, b); // 见下
    public static O Instance(D? p = null) => InstanceAsync(p).GetAwaiter().GetResult();
    // 事件三对、BegOperate/EndOperate、SafeFileName、CloneThis(不入池)、Dispose 按身份移除
    public static string SafeFileName(string? p) => string.IsNullOrEmpty(p) ? "" : p.Replace('\\','/').Split('/').Last();
}

// 结构相等：按公开属性值比较（D 为 record/普通类均可）。0 阶段用简单反射实现：
internal static class StructuralEqualityComparer { public static bool Equals(D a, D b) { /* 逐属性 ValueEquality */ } }
```

> `D` 约束：spec 说 `where D : class`。测试里用 `record class Basics(string Ip, int Port)` 以获得值相等；`CoreUnify` 深比较对 record 直接 `==`。为避免过约束，实现按 `EqualityComparer<D>.Default` + 可选自定义 Comparer 双通道。执行者据实际抓到的 Snet 源码对齐。

**验收**（`Snet/CoreUnifyTests.cs`）：定义 `class TestOp : CoreUnify<TestOp, TestCfg>`（`TestCfg` 为 record），测同配置 `InstanceAsync` 两次返回**同一引用**；不同配置返回不同实例；`CloneThis` 结果与源不等且不在 `objList`；`Dispose` 按身份移除后同配置可重建；`SafeFileName("a/b\\c.txt")=="c.txt"`、`SafeFileName(null)==""`；255 边界（用反射清空 `objList` 后灌满 255 再要第 256 → 返回已登记实例，`Count` 不增）。

**扰动点**：`InstanceAsync` 去掉 `Comparer` 深比较分支 → 深比较相等但非同引用场景 FAIL；`Dispose` 改成 `objList.Clear()` → 「按身份移除」断言（误删同键另一实例）FAIL。

**提交**：「snet(0b): 落 CoreUnify<O,D> 单例池与生命周期」。

---

### 任务 10 — EncodingHelper + DaqAbstract<O,D>（Core）+ DaqAbstract 测试

**目标**：落 8 抽象方法 + 同步包装 + 便捷写重载 + 静态构造注册 `CodePagesEncodingProvider`，暴露 `packerHandler`/`bytesHandler`（桩）。

**产物**：`Core/abstract/DaqAbstract.cs`、`Core/abstract/EncodingHelper.cs`。

**骨架**（照 spec 4.3）：
```csharp
namespace Snet.Core;

public abstract class DaqAbstract<O, D> : CoreUnify<O, D>, IDaq where O : class, new() where D : class, new()
{
    static DaqAbstract() => EncodingHelper.Register(); // CodePagesEncodingProvider
    protected PackerHandler packerHandler; protected BytesHandler bytesHandler;
    protected DaqAbstract() { packerHandler = PackerHandler.Instance(typeof(O).Name); bytesHandler = BytesHandler.Instance(typeof(O).Name); }

    public abstract Task<OperateResult> OnAsync(CancellationToken token = default);
    public abstract Task<OperateResult> OffAsync(bool hardClose = false, CancellationToken token = default);
    public abstract Task<OperateResult> ReadAsync(Address address, CancellationToken token = default);
    public abstract Task<OperateResult> WriteAsync(ConcurrentDictionary<string, (object value, EncodingType? encodingType)> values, CancellationToken token = default);
    public abstract Task<OperateResult> SubscribeAsync(Address address, CancellationToken token = default);
    public abstract Task<OperateResult> UnSubscribeAsync(Address address, CancellationToken token = default);
    public abstract Task<OperateResult> GetStatusAsync(CancellationToken token = default);
    public abstract Task<OperateResult> GetBaseObjectAsync(CancellationToken token = default);

    // 便捷重载：object → ASCII 委托；WriteModel → 按 AddressDataType 转换，失败 catch → CreateFailureResult("{key} 地址数据类型转换异常:{msg}")
    public virtual async Task<OperateResult> WriteAsync(ConcurrentDictionary<string, object> values, CancellationToken token = default)
    { /* 转 (object,EncodingType?) 后委托主重载 */ }

    // 同步包装 On()/Off(bool)/Read(Address)/Write(...)/Subscribe/UnSubscribe/GetStatus/GetBaseObject
    public OperateResult Read(Address a) => ReadAsync(a).GetAwaiter().GetResult();
    // ...
}

public static class EncodingHelper
{
    private static bool _registered;
    public static void Register() { if (!_registered) { Encoding.RegisterProvider(CodePagesEncodingProvider.Instance); _registered = true; } }
    public static Encoding GetEncoding(EncodingType t) => t switch { EncodingType.GB2312 => Encoding.GetEncoding(936), _ => Encoding.UTF8 };
}
```

**验收**（`Snet/DaqAbstractTests.cs`）：定义 `class FakeDev : DaqAbstract<FakeDev, FakeCfg>`，8 方法返回 `CreateSuccessResult`；同步 `Read(addr)` 返回成功；`WriteAsync(dict<string,WriteModel>)` 传无效值 → 失败 `OperateResult` 且消息含「地址数据类型转换异常」+ key；`EncodingHelper.GetEncoding(GB2312)` 可编码 GB2312 字节（验证静态构造已注册 CodePages）；`packerHandler`/`bytesHandler` 非 null（`Instance(name)` 返回同单例）。

**扰动点**：`WriteAsync(WriteModel)` 去掉 try/catch → 异常直接抛出而非失败结果，断言 FAIL；静态构造去掉 `Register` → GB2312 编码抛 `NotSupportedException`，FAIL。

**提交**：「snet(0b): 落 DaqAbstract<O,D> 8 抽象方法与同步包装」。

---

### 任务 11 — AddressHandler.ExecuteDispose（Core.handler）+ 测试

**目标**：落管道前两段（空值检查、`DataTypeConvert`），后两段（`Parse`/`Produce`）留桩返回成功。

**产物**：`Core/handler/AddressHandler.cs`。

**骨架**：
```csharp
namespace Snet.Core.handler;

public class AddressHandler
{
    // 空 → QualityType.Exception；否则走 DataTypeConvert（字符串→DataType；数组 JSON），成功 QualityType 由调用方决定
    public OperateResult ExecuteDispose(Address address, /* 后续参数 */)
    {
        if (address is null || address.AddressArray.Count == 0) return OperateResult.CreateFailureResult("地址为空");
        // DataTypeConvert：逐 AddressDetails 用 ByteConverter
        // Parse 桩：AddressParseParam 为空 → 直接成功
        return OperateResult.CreateSuccessResult("转换完成");
    }
}
```

**验收**（`Snet/AddressHandlerTests.cs`）：null/空 `AddressArray` → `CreateFailureResult`；含字符串地址 → 成功且内部已转换；`DataTypeConvert` 对数组 `AddressDetails` 走 JSON 反序列化。

**扰动点**：去掉空值检查 → null 场景断言 FAIL（期望失败结果却成功）。

**提交**：「snet(0b): 落 AddressHandler 转换管道（前两段）」。

---

### 任务 12 — IPacker / PackerHandler / BytesHandler 骨架（Core）+ 测试

**目标**：`IPacker` 6 方法 + 透传语义 + 单例处理器。

**产物**：`Core/data/Packer.cs`（`IPacker`/`IBasePacker`/`PackerHandler`/`BytesHandler`）。

**骨架**（照 spec 4.4）：
```csharp
public interface IPacker
{
    OperateResult Packer(Address? address, string protocolTypeKey, int maxByteLength = 0, DataFormat format = DataFormat.ABCD);
    Task<OperateResult> PackerAsync(Address? a, string k, int m = 0, DataFormat f = DataFormat.ABCD, CancellationToken t = default);
    OperateResult UnPacker(AddressValue av, bool isStringReverseByteWord = false);
    Task<OperateResult> UnPackerAsync(AddressValue av, bool r = false, CancellationToken t = default);
    OperateResult UnPacker(ConcurrentDictionary<string, AddressValue> pairs, bool r = false);
    Task<OperateResult> UnPackerAsync(ConcurrentDictionary<string, AddressValue> pairs, bool r = false, CancellationToken t = default);
}
public class PackerHandler : IPacker { /* 透传：不支持协议原样、null/空点集返回 null；Instance(name) 单例 */ }
public class BytesHandler { /* Instance(name) 单例；端序按 DataFormat 的骨架 */ }
```

**验收**（`Snet/PackerTests.cs`）：`Packer` 不支持协议 → 原样返回输入地址；`UnPacker(null/空)` → 返回 null 或失败；`UnPacker(dict)` 结果键为地址名且 `AddressName` 保留原地址；`PackerHandler.Instance("X")` 两次同引用。

**扰动点**：`UnPacker(dict)` 把键改成序号 → 键为地址名断言 FAIL。

**提交**：「snet(0b): 落 IPacker/PackerHandler/BytesHandler 骨架」。

---

### 任务 13 — 其余运行时桩 + 里程碑收口

**目标**：为「编译可继承 IDaq 且不引入重型运行时」落最小桩：`LogManager`（静态门面，写 `Debug`/Trace）、`InstanceManager`/`InstanceWindow`（Id→IInstance 注册，供子项目 1）、`ServiceManager<O,D>`（组件生命周期，包 `CoreUnify`）、`IEventManager`/`ILanguageManager`、`IObject` 基类、`MessageBus`/`MQ`/`WebAPI`/`ICQ` 签名桩（空实现 + `CreateSuccessResult`）。全部标「子项目 0 桩，具体能力后续子项目实现」。

**产物**：`Core/Management/*`、`Core/Communication/*`、`Core/Icq/*`、`Core/Instance/*`。

**验收**：测试工程内 `FullProbe : DaqAbstract<FullProbe, FullCfg>` 叠加全部桩接口成员（`IWA`/`IObject`/`ILanguage`/`ILog`）能编译通过；`LogManager` 写一条不抛；`InstanceManager` 注册-取回同引用。

**扰动点**：任一桩接口方法缺失 → `FullProbe` 编译失败。

**提交**：「snet(0b): 落运行时组件签名桩（Log/Instance/Service/EventBus/MQ/WebAPI/ICQ）」。

> **0b 里程碑**：`Uic.Snet.Tests` 全绿，`dotnet build uic.sln` 中新项目通过，`Uic.Tests` 524 基线不受影响。打标签 `snet-0b`。

---

## 5. 执行纪律（每个任务适用）

1. **TDD**：先写会失败的验收测试 → 跑红 → 落实现 → 跑绿。
2. **独立扰动**：每任务完成后，按任务里的「扰动点」逐一实测（改坏→FAIL→还原），把结果记进提交说明或执行日志；不采纳分组通配，不承认「无自动断言」为完成。
3. **基线守护**：`Uic.Tests` 的 524 基线（`--opcua`）在 0a/0b 全程**不得下降**；本计划不碰 `Uic.Tests` 工程，若误改既有项目须立即还原。
4. **中文文档/注释**：讲「为什么」；改语义时同一提交同步 `dotnet/docs/`（0a/0b 只增抽象，通常无需改既有文档，除非 spec 决策落地需补一段说明）。
5. **提交粒度**：每任务一次提交，中文 message，`-F <msg文件>`；`git add -A` 前确认无越界改动。
6. **抓真实源**：gitee raw 路径可能随仓库结构调整；执行者遇 404 时用 `https://docs.snet.cn` 对应 API 页或搜索仓库文件树定位，以「一模一样」为准对齐签名（尤其任务 8/9 的接口与单例语义）。

## 6. 后续衔接（非本计划范围，仅指针）

- 0b 完成后进入**子项目 1**：接线 `DeviceActor`/`Scheduler`/`ReadPlanner`/`Pipeline` 改口 `IDaq`，先迁 `Virtual` 作样板，再逐个迁 8 驱动，最后删 `Uic.Driver`、改北向与配置模型、改写受影响测试。子项目 1 单独走 spec→plan。
- `SCData`：`Name`/`Value`(object)/`Quality`/`TimeStamp`(DateTime)/`DataType`/`Count`。
