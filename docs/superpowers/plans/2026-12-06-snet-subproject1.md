# 子项目 1：引擎接线与驱动迁移到 `IDaq` 实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务执行。步骤用 `- [ ]` 复选框跟踪。

**Goal:** 把引擎与 8 个驱动从 `Uic.Driver` 的 `IDriver`/`IConn` 改口到 `Snet` 的 `IDaq`；引擎经编译期工厂表拿 `IDaq`，经适配器在 `Snet` 载荷与 `Uic.Domain` 模型间转换；末端删除 `Uic.Driver` 全部旧抽象，并把 `Uic.Domain` 的 `DataType`/`Quality`/`Address` 收口到 `Snet.Model`。

**Architecture:** 三段推进保构建绿——
- **1a**：`DaqRegistry`（工厂表）+ `DaqSession`（适配器）+ `VirtualDaq : DaqAbstract<O,D>`；`DeviceActor` 走新路径但只接 Virtual，其余仍走旧 `IDriver`；重试/熔断改为只看 `OperateResult.Status`。`Uic.Tests` 524 基线不动。
- **1b**：Modbus → S7 → Bacnet → OPC UA → MQTT 逐驱动迁移并替换注册，每迁一个该协议测试改走新链路。
- **1c**：删除 `Uic.Driver`；`Uic.Domain` 引用 `Uic.Snet.Model` 并收口类型；北向/配置/历史/UI/测试/文档大扫除。

**Tech Stack:** .NET 10（`net10.0`）、C# latest、`System.Text.Json`、`System.Text.Encoding.CodePages`；已就绪的 `Uic.Snet.Model` + `Uic.Snet.Core`。不引 Snet NuGet 包、不引 `protobuf-net`。

**Spec:** `docs/superpowers/specs/2026-12-06-snet-subproject1-design.md`。

---

## 0. 环境与命令（每次前置）

```bash
export DOTNET_ROOT=/media/wanli/WD_SSD1/home/wanli/Development/dotnet-sdk-10
export PATH=$DOTNET_ROOT:$PATH
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

- 全解决方案构建（约 8.5 分钟）：`dotnet build -c Release uic.sln /m:1 -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false`
- 增量单项目构建（约 17–30s）：`dotnet build -c Release /m:1 ... <项目.csproj>`
- 主测试基线：`dotnet run --project tests/Uic.Tests -c Release --no-build` → 519 passed + 5 skipped（=524）。
- snet 隔离测试：`dotnet run --project tests/Uic.Snet.Tests -c Release --no-build -- --filter snet` → 94 passed。

## 1. 文件结构（先锁边界）

```
dotnet/src/Uic.Driver/
  DaqRegistry.cs            # 新：IDaqFactory + DaqRegistry（替代 DriverRegistry）
  DaqSession.cs             # 新：适配器（IDaq ↔ Uic.Domain）
  DaqBasics.cs              # 新（可选）：工厂用的通用 basics 过渡契约（1c 后退役）
  Contracts.cs              # 1a 保留旧类型；1c 删除
  DriverRegistry.cs         # 1a 保留（旧路径）；1c 删除
dotnet/src/Uic.Driver.Virtual/
  VirtualDaq.cs             # 新：DaqAbstract<VirtualDaq, VirtualBasics>
  VirtualFactory.cs         # 新：IDaqFactory
  VirtualDriver.cs          # 1a 保留旧实现（旁路）；1c 删除
dotnet/src/Uic.Driver.{Modbus,S7,Bacnet,OpcUa,Mqtt}/
  XxxDaq.cs / XxxFactory.cs # 1b 新增
dotnet/src/Uic.Engine/
  DeviceActor.cs            # 改：IDriver→IDeviceSession/IDaqFactory；Status 重试
  Scheduler.cs              # 改：DriverRegistry→DaqRegistry
  ReadPlanner.cs            # 改：删窗口合并，仅留 PointRef 分组；1c 删除
  Pipeline.cs               # 改：质量类型过渡（1c 收口）
dotnet/src/Uic.Domain/      # 1c 收口：引用 Uic.Snet.Model
dotnet/src/Uic.Host/Program.cs   # 注册改工厂
dotnet/tests/Uic.Tests/     # 各阶段相应改写
```

## 2. 依赖顺序

```
1a: DaqRegistry + DaqSession + VirtualDaq（依赖 Uic.Snet.Core/Model，任务 1–5）
     └─ DeviceActor/Scheduler 改口（任务 6–7）
         └─ Program 注册 + 引擎用例（任务 8）
1b: 每协议 Daq（Modbus/S7/Bacnet/OPCUA/MQTT）逐个替换（任务 9–13）
1c: 删 Uic.Driver + 类型收口 + 北向/配置/测试/文档（任务 14–20）
```

- 每任务 = 一次提交，中文 message，`git add -A && git commit -F <文件>`。
- 每新增断言须含**独立扰动点**（改坏一处→该断言 FAIL→还原），写进测试注释；不采纳分组通配。
- 1a/1b 全程 `dotnet build uic.sln` 绿 + `Uic.Tests` 524 基线不动；1c 允许库间短暂共改，但每次提交后全解决方案必须能构建。

---

## 3. 阶段 1a：桥接 + Virtual 样板

### 任务 1 — `IDaqFactory` + `DaqRegistry`

**目标**：新增工厂表，支持按 `Channel.Protocol` 找工厂；旧 `DriverRegistry` 暂留。

**产物**：
- `src/Uic.Driver/DaqRegistry.cs`：
  ```csharp
  using Snet.Model.@interface;
  public interface IDaqFactory
  {
      string Protocol { get; }
      IDaq Create(Domain.Device device, Domain.Channel channel);
  }
  public sealed class DaqRegistry
  {
      readonly ConcurrentDictionary<string, IDaqFactory> _map = new(StringComparer.OrdinalIgnoreCase);
      public void Register(IDaqFactory f);      // 重复协议抛 InvalidOperationException
      public IDaqFactory Get(string protocol);  // 未注册抛 KeyNotFoundException
      public bool TryGet(string protocol, out IDaqFactory f);
      public IReadOnlyList<string> Protocols { get; } // 排序
  }
  ```

**验收**：单测 `DaqRegistryTests`——注册/重复拒绝/`Get` 命中/未注册抛/`Protocols` 排序。

**独立扰动**：
- 把 `TryAdd` 改 `_map[..]=f` → 重复注册用例 FAIL。
- 把 `Get` 的抛错改成返回 null → 未注册用例 FAIL。

**提交**：message「snet(1a): 新增 IDaqFactory 与 DaqRegistry 工厂表」。

### 任务 2 — 适配器 `DaqSession`（Point↔Address / AddressValue↔RawSample）✅ 核心

**目标**：实现引擎侧 `IDeviceSession`，包住一个 `IDaq`，完成三段映射。

**产物**：`src/Uic.Driver/DaqSession.cs`
```csharp
public interface IDeviceSession : IAsyncDisposable
{
    Task ProbeAsync(CancellationToken ct);
    Task<IReadOnlyList<RawSample>> ReadAsync(IReadOnlyList<ReadSpan> spans, CancellationToken ct);
    Task<IReadOnlyList<WriteResult>> WriteAsync(IReadOnlyList<WriteCommand> commands, CancellationToken ct);
}
public sealed class DaqSession : IDeviceSession
{
    public DaqSession(IDaq daq, Device device);
    // ProbeAsync: daq.OnAsync() + daq.GetStatusAsync(); 两者 Status 皆 true 才成功，否则抛 DriverException(Connection)
    // ReadAsync: 把 spans 的点去重 → 建 Snet Address(AddressDetails{AddressName=p.Id, AddressDataType=MapDataType(p.DataType), Length=(ushort)p.RegisterCount()})
    //            → daq.ReadAsync(address) → ResultData as IDictionary<string,AddressValue> / ConcurrentDictionary
    //            → 每项 ToRawSample(p.Id, av)
    // WriteAsync: 每 cmd → (key=p.Id, (value: ToObject(cmd.Value), encodingType: null)); daq.WriteAsync(dict)
    //            → 由 OperateResult.Status + 回包逐键 Quality 合成 WriteResult
    // MapDataType: Uic.Domain.DataType(14) → Snet.Model.DataType(40)
    // ToDataValue(object?): double/float/int/long/short/uint/.../bool/string/byte[]/DateTime/double[] → Uic.Domain.DataValue
    // ToObject(DataValue): 反向：数值→boxed 对应 CLR，bool→bool，text→string，array→object[]
    // QualityMapCompat: QualityType(6) → Uic.Domain.Quality(9) 临时兼容：Normal→Good，其余→Bad（1c 删）
}
```

**验收**：`DaqSessionTests`（用假 `IDaq` 桩，桩返回构造好的 `AddressValue`）
- Point→Address：`AddressName == point.Id`；`AddressDataType` 映射正确（Bool/UInt16/Int32/Float32/Float64/String/DateTime）；`Length == RegisterCount`；多点合成一个 `Address`。
- AddressValue→RawSample：`ResultValue` 覆盖 `double/int/long/bool/string/byte[]/DateTime/double[]` → `DataValue` 类型/值正确；`Quality`/`Time`/`Message` 保真。
- Write：`Status=true` → 全 `Ok`；`Status=false` → 全失败且 `Error` 带 message；回包缺键 → 占位失败。
- Probe：On `Status=false` → 抛。

**独立扰动**：
- 把 `AddressName = p.Id` 改成 `p.DataType.ToString()` → Point→Address 用例 FAIL。
- `ToDataValue` 里 `bool` 分支改走 `AsNumber` → bool 用例 FAIL。
- `QualityMapCompat` 把 `Normal` 映射成 `Bad` → 质量用例 FAIL。
- Probe 忽略 `GetStatus` 的 `Status` → On 成功/GetStatus 失败用例 FAIL。

**提交**：message「snet(1a): 新增 DaqSession 适配器（Point↔Address、AddressValue↔RawSample）」。

### 任务 3 — Virtual 驱动迁移为 `VirtualDaq : DaqAbstract<O,D>`

**目标**：Virtual 落 Snet 形态，保留波形 + 五类故障注入。

**产物**：`src/Uic.Driver.Virtual/VirtualDaq.cs` + `VirtualBasics.cs`
- `VirtualBasics : class, new()`：`DeviceId`、`Mode`、`Fault`、`FaultAt`、`PeriodSeconds`、`Amplitude`、`Baseline`（从 `Device.Label(...)` 解析）。
- `VirtualDaq : DaqAbstract<VirtualDaq, VirtualBasics>`：
  - `OnAsync`：注入 `Disconnect` → 失败 `OperateResult`；否则成功。
  - `OffAsync`：成功。
  - `GetStatusAsync`：连上→成功。
  - `ReadAsync(Address)`：对 `AddressArray` 逐点产出波形值；故障注入（timeout/disconnect/address/bad）→ 返回 `OperateResult{Status=false,...}` 或按点的 `AddressValue.Quality=Exception`；成功点 `Quality=Normal`、`ResultValue=值`、`Time=now`。
  - `WriteAsync(dict)`：把值存 `_written`，`Const` 波形回读该值；返回成功 + 回包 `AddressValue`。
  - `SubscribeAsync`/`UnSubscribeAsync`：Virtual 不支持 → 失败结果（与旧驱动一致）。
  - `GetBaseObjectAsync`：返回 `null`。

**验收**：`VirtualDaqTests`（直接对 `VirtualDaq` 断言，不经引擎）——波形（sine/ramp/random/const）、五类故障注入各自的 `OperateResult.Status`/`AddressValue.Quality`、写入后 `const` 回读值、数组点位每元素相位差。

**独立扰动**：
- `ReadAsync` 里 `AddressName` 键改用序号 → 回包键用例 FAIL。
- `Fault==Timeout` 分支改成成功 → 故障注入用例 FAIL。
- `const` 回读忽略 `_written` → 写入回读用例 FAIL。

**提交**：message「snet(1a): Virtual 驱动迁移为 DaqAbstract<O,D>（VirtualDaq）」。

### 任务 4 — `VirtualFactory : IDaqFactory`

**目标**：把 `Device/Channel` 翻成 `VirtualBasics`，经 `VirtualDaq.InstanceAsync` 拿单例。

**产物**：`src/Uic.Driver.Virtual/VirtualFactory.cs`
```csharp
public sealed class VirtualFactory : IDaqFactory
{
    public string Protocol => "virtual";
    public IDaq Create(Device d, Channel c)
        => VirtualDaq.InstanceAsync(VirtualBasics.From(d, c)).GetAwaiter().GetResult();
}
```
- `VirtualBasics.From` **必须含 `DeviceId`**（防多设备共享实例）。

**验收**：同 `Device` 两次 `Create` 返回同一引用；不同 `Device.Id` 返回不同引用；`Protocol=="virtual"`。

**独立扰动**：`From` 去掉 `DeviceId` → 「不同设备不同实例」用例 FAIL。

**提交**：message「snet(1a): 新增 VirtualFactory 协议工厂」。

### 任务 5 — `DeviceActor` 改口 `IDeviceSession` + Status 重试

**目标**：`DeviceActor` 持会话而非 `IConn`；重试/熔断只看 `Status`。

**产物**：改 `src/Uic.Engine/DeviceActor.cs`
- 构造参数 `IDriver driver` → `IDeviceSession session`（或 `IDaqFactory` + 内部建会话，二选一；推荐构造注入 `IDeviceSession` 便于测试）。
- `EnsureConnAsync`/`CloseConnAsync` → `EnsureSessionAsync`/`CloseSessionAsync`。
- 删 `IsTemporary(Quality)`；`CollectOnceAsync` 的 `allBad && IsTemporary` 分支改为 `allBad && attempt<attempts`——**能否重试只由「本轮是否全坏 + 还有重试次数」决定**。
- `catch DriverException` 分支：不再读 `Temporary`，一律 `attempt<attempts` 时重试。
- `Fail(...)`：删 `countsTowardBreaker = quality != AddressError`，所有失败一律 `_consecutiveFailures++`。
- `VerifyWriteAsync` 用 `session.ReadAsync`。

**验收**：`EngineTests`/`FaultTests` 改写后覆盖——全坏一轮→失败并退避；`Status=false` 连续达阈值→Faulted；地址错不再豁免（计入熔断）；代次隔离仍丢旧结果。

**独立扰动**：
- `Fail` 里恢复「地址错不计入」→ 地址错熔断用例 FAIL。
- 重试判据改回「仅 `Quality==Timeout` 才重试」→ 全坏重试用例 FAIL。

**提交**：message「snet(1a): DeviceActor 改口 IDeviceSession，重试/熔断只看 OperateResult.Status」。

### 任务 6 — `Scheduler`/`Program` 接线 DaqRegistry（仅 Virtual）

**目标**：`Scheduler` 依赖 `DaqRegistry`；`Program` 注册 Virtual 工厂，其余仍注册旧 `DriverRegistry`。

**产物**：改 `Scheduler` 构造/字段；改 `Program.CreateDrivers()` → `CreateDaqs()`（1a 只注册 Virtual，其它驱动经旧路径并存——用一个 `LegacyDriverAdapter : IDaqFactory` 包旧 `IDriver`，或让 `DeviceActor` 同时接受两种会话，取其一）。

> **1a 的过渡策略**：最省事且可逆——`Scheduler` 同时持 `DaqRegistry`（新：virtual）与旧 `DriverRegistry`（其它协议），`DeviceActor` 按 `channel.Protocol` 是否在 `DaqRegistry` 决定走哪条。这样其它驱动零改动、构建绿。1b 逐个把协议从旧表搬到新表，直至 1c 旧表为空被删。

**验收**：`HostTests` 启动一个含 Virtual + 一个旧协议设备的配置，两者都采集；`/api/v1/devices` 均正常。

**独立扰动**：把 Virtual 从新表移除改回旧表 → 新链路用例 FAIL。

**提交**：message「snet(1a): Scheduler/Program 接入 DaqRegistry（Virtual 走新链路，其余走旧路径）」。

---

## 4. 阶段 1b：逐驱动迁移

> 每个任务套路同 Virtual：`XxxDaq : DaqAbstract<XxxDaq, XxxBasics>` + `XxxFactory : IDaqFactory`，替换注册；该协议既有测试改走新链路。每任务一提交。

### 任务 7 — Modbus（Register/File + BCD/ByteOrder 映射）
- **产物**：`ModbusDaq.cs`、`ModbusBasics.cs`、`ModbusFactory.cs`（Tcp/Rtu/Ascii 三工程合并为三个工厂或一个带 framing 字段的工厂）。
- **重点**：`Area/Offset` 下移为地址名解析；`ByteOrder`→`DataFormat`；BCD 点内部换算；批量窗口合并在驱动内按 `AddressArray` 排序分帧。
- **验收**：`Modbus*` 既有测试全绿（改走 `DaqSession`/`ModbusDaq`）；新增 BCD 断言；多点顺序读不退化（往返计数断言）。
- **扰动**：`DataFormat` 映射错一位 → 字节序用例 FAIL；BCD 换算去掉 → BCD 用例 FAIL。

### 任务 8 — S7（Register）
- **产物**：`S7Daq.cs`、`S7Basics.cs`、`S7Factory.cs`。
- **重点**：DB 地址名解析（`DB1.DBX0.0` 这类）下移；PDU 协商仍在驱动内。
- **验收/扰动**：`S7*` 测试改走新链路；地址名解析错 → 对应用例 FAIL。

### 任务 9 — Bacnet（Object）
- **产物**：`BacnetDaq.cs`、`BacnetBasics.cs`、`BacnetFactory.cs`。
- **重点**：对象寻址（`ObjectType/Instance/Property`）下移为 `AddressName`（如 `"analogInput,1,presentValue"`）；读超时映射 `Status=false`。
- **验收/扰动**：`Bacnet*` 测试；对象名拼错 → 用例 FAIL。

### 任务 10 — OPC UA（Symbol + 订阅）✅ 订阅链路
- **产物**：`OpcUaDaq.cs`、`OpcUaBasics.cs`、`OpcUaFactory.cs`。
- **重点**：`SubscribeAsync(Address)` 建监控项、`OnDataEventAsync` 推 `AddressValue`；`DaqSession` 挂事件转样本进 `PointCache`。
- **验收**：`OpcUa/` 测试改走新链路；订阅回调→缓存链路用例（可注入假 `IDaq` 触发事件）。
- **扰动**：订阅不挂事件 → 订阅用例 FAIL；节点名解析错 → 用例 FAIL。

### 任务 11 — MQTT（Symbol + 订阅 + Stale 语义降级）
- **产物**：`MqttDaq.cs`、`MqttBasics.cs`、`MqttFactory.cs`。
- **重点**：原 `Quality.Stale`/`Bad`/`AddressError` 三态收敛到 `QualityType`（`Stale→Exception`、`Bad→Exception`、`AddressError→DataTypeError`/`ParseError`，按语义）；载荷非 JSON → `ParseError`。
- **验收/扰动**：`Mqtt/` 测试；JSON 失败映射 → 用例 FAIL。

---

## 5. 阶段 1c：删旧抽象 + 类型收口 + 大扫除

### 任务 12 — 删 `Uic.Driver` 旧类型（保留 `DaqRegistry`/`DaqSession`）
- 删 `Contracts.cs` 全部旧类型（`IDriver/IConn/ISubscriptionConn/RawSample/WriteCommand/WriteResult/ErrorKind/DriverException/QualityMap/Capabilities/CapState/ConfigField/DriverMeta/DriverSdk/ReadSpan/PointRef`）、`DriverRegistry.cs`、`ValueCodec.cs`（若仅旧路径用）。
- `DaqSession` 改用 Snet 的 `RawSample`/`WriteCommand` 替身或直接返回 `Sample`；`ReadSpan` 降级为适配器内部结构。
- 各驱动旧 `XxxDriver.cs` 删除。
- **验收**：全解决方案构建绿；旧类型 `grep` 无残留。
- **提交**：message「snet(1c): 删除 Uic.Driver 旧抽象，引擎只依赖 DaqSession」。

### 任务 13 — `Uic.Domain` 收口（一）：质量 9→6
- `Uic.Domain` 引用 `Uic.Snet.Model`；删 `Quality`(9)，`Sample/WriteResult/PointView/HealthView` 质量字段改 `QualityType`。
- `Pipeline.Fail`/`DeviceActor.Fail`/健康分桶改 6 态；`SseHub.KnownQualities` 收敛。
- **验收**：全解决方案构建；质量相关测试改写；健康分桶断言。
- **扰动**：`JsonEnum.ToWire(QualityType)` 少一态 → 对应用例 FAIL。

### 任务 14 — `Uic.Domain` 收口（二）：`DataType` 14→40
- 删 `Uic.Domain.DataType`，全量改 `Snet.Model.DataType`；`JsonEnum` 扩到 40 值双向映射（保持小写线名）；`Bcd16/Bcd32/Bytes` 退出（`Bytes→ByteArray`）。
- `DataValue.Type` 改 Snet 类型；codec/history/OPC UA/UI 随改。
- **验收**：40 值映射用例；历史 Parquet 旧名可读；全解决方案构建。
- **扰动**：某别名映射合并 → 别名不相等/线名用例 FAIL。

### 任务 15 — `Uic.Domain` 收口（三）：`Address` → `AddressName`
- 删 `Address`/`AddressKind`/`ByteOrder`（必要时留 `DataFormat` 供驱动）；`Point` 改 `string AddressName`；`ReadPlanner` 彻底删除。
- 点表 CSV、`Template`、`Validation`、`ConfigDocument`/`ConfigDraft` 随改；旧配置迁移（结构化 address→拼 addressName 或显式报错）。
- **验收**：配置模型测试；旧配置迁移用例；全解决方案构建。
- **扰动**：`AddressName` 空校验去掉 → 校验用例 FAIL。

### 任务 16 — 北向 `/api/v1/drivers` 与北向契约收敛
- `DriverDto` 删 capabilities/configFields/pointFields/addressKinds/roles/transports；或下线该端点（确认后）。
- `quality` 过滤值集合、`dataType` 线名、`RestApi.Devices`/`ApiModels` 随 6 态/40 值收敛。
- **验收**：`ContractTests`/`SseHubTests`/`RestApi` 测试改写；OpenAPI/示例同步。
- **扰动**：drivers 端点仍吐 capabilities → 契约用例 FAIL。

### 任务 17 — UI 随改（质量徽标/能力徽标/地址编辑）
- `DevicesPage`/`MonitorPage`/`PointsPage`/`DriversPage`/`GatewayApi` 随 6 态质量、无 capabilities、`addressName` 编辑。
- **验收**：UI 编译绿；相关快照/契约测试（若有）改写。

### 任务 18 — 测试大扫除（`Uic.Tests` 基线重算）
- 删/改写 `PlannerTests`、`FaultTests`、`ContractTests`、`SdkTests`、`Virtual/VirtualDriverTests`、任何 9 态/结构化地址断言。
- 新基线数写入 `testing.md`。
- **验收**：`dotnet run --project tests/Uic.Tests` 全绿，输出新 passed/skipped；无 9 态/address 残留断言。

### 任务 19 — `dotnet/docs/` 同步
- `northbound-api.md`（quality 6 值、drivers 收敛）、`architecture.md`（IDaq/工厂/适配器图 + 语义损失记录）、`requirements-traceability.md`（删 capabilities/9 态条目）、`testing.md`（新基线）。
- **验收**：文档与代码一致；`architecture.md` 显式记录 §8 的三项语义损失。

### 任务 20 — 收尾：标签 + 清理
- 全解决方案构建绿 + 全测试绿；`grep` 确认旧抽象零残留；打标签 `snet-1`。
- **提交**：message「snet(1c): 收口完成，打标签 snet-1」。

---

## 6. 验收与扰动纪律（贯穿全程）

- 每个新增断言做**独立扰动**：改坏对应实现一处 → 该断言 FAIL → 还原；写入测试注释，提交说明记录扰动了什么。
- 不承认「无自动断言」为完成；不采纳分组通配。
- 每阶段末跑全解决方案构建 + `Uic.Tests`；阶段 1a/1b 基线必须仍是 524（或改写后明确的新基线，仅 1c 允许变）。
- 1c 的原子大改内部，仍按「质量→DataType→Address」小步提交，每小步 `dotnet build uic.sln` 绿。

## 7. 风险速查

- 工厂 basics 忘带 `DeviceId` → 设备共享实例、破坏串行（任务 4/7–11 强制断言）。
- 255 单例上限 → 设备 >255 触顶；1a 不解决，风险记录在 `architecture.md`。
- 语义损失（9 态/临时错/Capabilities）→ 健康与告警变粗；文档显式记录。
- 1c 中途不可构建 → 用小步提交 + 每步全解决方案构建兜底。
- Modbus BCD/ByteOrder 映射错 → 强制断言 + 扰动。