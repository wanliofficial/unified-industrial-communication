# 子项目 2 · 任务 C：BACnet/IP 剩余能力（COV / 分段 / RPM / 写优先级与数组索引）设计

> 状态：设计稿，待复核 → 转实现计划。
> 上位依据：`dotnet/docs/protocol-status.md` §2.4 与 §4.1、`requirements-traceability.md` FR-COL-12 与 FR-CFG-01、`docs/03-product/07-roadmap.md` Wave 2。
> 现状扫描：`dotnet/src/Uic.Codec.Bacnet/{BacnetConstants,BacnetFrame,BacnetApdu,BacnetTags}.cs`、`Uic.Driver.Bacnet/{BacnetBasics,BacnetDaq}.cs`、`Uic.Sim.Bacnet/BacnetSlave.cs`、`tests/Uic.Tests/Bacnet/*.cs`。

## 0. 背景与目标

子项目 2 已收口 MC 3E（任务 A）与 EtherNet/IP CIP（任务 B）。BACnet/IP 的核心闭环
（ReadProperty / WriteProperty / Who-Is）已落地并有回环用例，但 `protocol-status.md` §4.1
把它列为**唯一的协议能力延期项**：COV 订阅、分段响应重组、ReadPropertyMultiple（RPM）、
写优先级与数组索引都明确报错。

本任务把这四项补齐，让 BACnet/IP 从「一条请求换一个值」走到「一套完整的对象采集链路」：

- **RPM**：同一对象多个属性合并成一次读，减少请求数，并支持逐属性部分失败；
- **分段**：设备回包超过 1024 字节时按 sequence/invoke-id 重组，不再把第一段当全值；
- **COV**：通过 `ISubscriptionSession` 建立 SubscribeCOV 订阅，接收 UnconfirmedCOVNotification；
- **数组索引 / 写优先级**：`object:类型:实例:属性[:索引[:优先级]]`，读/写数组元素和命令优先级。

**范围外**：不把 COV 接进调度器主循环（采集主路径仍按周期轮询，与 OPC UA/MQTT 一致）；
不做 WritePropertyMultiple、SubscribeCOVProperty、ConfirmedCOVNotification、事件通知、
跨 BACnet 路由器。

### 0.1 设计过程中发现的两处协议口径错误（必须先修）

对着 ASHRAE 135 与 `bacnet.org` 的公开编码样例逐字节核对后，现有 codec 有两处**只在自己的
回环里自洽、对真实设备会失败**的错误。它们不是新功能，但不修的话 RPM/COV 会继续建立在
错误的标签上：

| 位置 | 现状 | 规范 | 后果 |
|---|---|---|---|
| I-Am 服务码 | `ServiceIAm = 0x10` | Unconfirmed service choice `I-Am = 0`（Who-Is = 8） | 真实设备回的 I-Am 是 `10 00 …`，驱动按 `10 10 …` 判定，探活永远超时；内置从站与主站一起错，所以回环全绿 |
| ReadProperty-ACK 值标签 | `[2]` | `[3]`（`[0]` object、`[1]` property、`[2]` 可选 array index、`[3]` propertyValue） | 真实设备回 `30 … 3E … 3F`，驱动找 `[2]` 打开标签，所有读都报「no open tag for the property value」 |

这两条在任务 1 里先修，并把黄金帧改成规范字节；RPM/COV 的标签设计随后建立在同一套口径上。

## 1. 范围

### 1.1 包含

- `Uic.Codec.Bacnet`：
  - 修正 I-Am 服务码与 ReadProperty-ACK 值标签；
  - ReadProperty 请求/ACK 的可选 array index；
  - WriteProperty 请求的可选 array index 与 priority；
  - ReadPropertyMultiple 请求/ACK（值结果 + 逐属性错误）；
  - SegmentACK 构造与分段 ComplexAck 重组器（按 invoke-id/sequence，带窗口 ACK）；
  - SubscribeCOV / UnsubscribeCOV / UnconfirmedCOVNotification 编解码；
  - 新服务码/上下文标签/错误码常量与黄金帧。
- `Uic.Driver.Bacnet`：
  - 统一接收泵：一个后台任务收数据报，按 invoke-id 路由响应，I-Am 单独入队，COV 通知分发；
  - 分段重组接入接收泵；读/写超时按「无进展」计时；
  - RPM 分组（同对象多点一批）、请求按 APDU 预算分片、`auto/off/require` 三种标签模式与回退；
  - 数组索引读/写、写优先级；地址校验（读带优先级、数组点位带索引等矛盾组合明确拒绝）；
  - COV 订阅生命周期：按对象去重 SubscribeCOV、通知按 `(object, property, index)` 匹配
    点位、退订、链路重建后尽力重订阅。
- `Uic.Sim.Bacnet`：
  - 属性存储支持 `(type, instance, property, arrayIndex)`；
  - ReadProperty/WriteProperty 的数组索引与优先级；RPM 处理与逐属性错误；
  - 分段响应注入（可控段大小）；SubscribeCOV/UnsubscribeCOV 与初始/主动 COV 通知；
  - 记录最近一次写的 priority/index 供用例断言。
- 地址文本：`PointAddress.PropIndex` 用 `-1` 表示「无索引」，新增 `WritePriority`；
  `AddressText.TryParseObject`/`Format` 支持第 5/6 段。
- 测试：codec 黄金帧 + 地址、主站↔从站回环（数组/优先级/RPM/回退/部分失败/分段/COV/退订）、
  每个新断言独立扰动。
- 文档：`protocol-status.md`、`configuration.md`、`architecture.md`、`implementation-notes.md`、
  `testing.md`、`requirements-traceability.md`。

### 1.2 不包含（明确推迟）

- **WritePropertyMultiple / ReadPropertyMultiple 的数组范围读**（一次读一段元素）。
- **SubscribeCOVProperty**（按单个属性订阅）；本版按对象订阅，通知里按属性匹配。
- **ConfirmedCOVNotification**；订阅时 `issueConfirmedNotifications=false`，只处理 Unconfirmed。
- **事件/告警通知**（UnconfirmedEventNotification）、`SubscribeCOVPropertyMultiple`。
- **分段请求**：主站发出的请求永远不分段；`max-segments-accepted` 保持 `0x04`（第 2 字节
  高 3 位 = 0，表示段数未指定；低 4 位 = 4，表示最大 APDU 1024），只做**响应侧**重组。
- **跨 BACnet 路由器**：NPDU 控制字节仍固定 0；带 DNET/SNET 的报文明确拒绝。
- **COV 接入调度器**：`ISubscriptionSession` 可用且有回环用例，但 `DeviceActor` 仍按周期轮询。
- **断线自动重订阅的无限重试**：链路重建时尽力重订阅一次；失败则清空订阅状态并停止投递，
  由调用方重新 `SubscribeAsync`。不做指数退避后台重连。

## 2. 协议口径

### 2.1 地址文本

```
object:<type>:<instance>:<property>[:<arrayIndex>[:<writePriority>]]
```

| 片段 | 范围 | 说明 |
|---|---|---|
| `type` | 0..1023 | 对象类型号（整数）；0=analog-input、3=binary-input、8=device |
| `instance` | 0..4194303 | 22 位实例号 |
| `property` | 0..4194303 | 属性标识符；缺省整段时驱动按 85=present-value |
| `arrayIndex` | 0..2147483647 | 可选。`0` 是合法索引（数组长度），因此「有没有索引」不能用 0 当哨兵 |
| `writePriority` | 1..16 | 可选，只对写有意义；写命令的优先级数组，1 最高 |

写法与语义：

- `object:0:1:85`：读/写整个 present-value（无索引、无优先级）；
- `object:0:1:85:2`：读/写第 2 个数组元素；
- `object:0:1:85:2:8`：把第 2 个元素写到优先级 8；
- `object:0:1:85::8`：写整个 present-value 到优先级 8（索引段留空，仅当后面有优先级时允许）；
- 读地址带优先级 → `address_error`（优先级只属于写）；
- 声明的数组点位（`count > 1`）再带 arrayIndex → `address_error`（一元素一标量，不能叠加）；
- 数组点位不带索引 → 保持现有行为：写整体数组明确拒绝（COV/编码都不支持数组值）。

`PointAddress.PropIndex` 的默认值从 `0` 改为 `-1`；`AddressText.Format` 仅在 `>= 0` 时输出。
旧结构化配置迁移时 `propIndex = 0` 仍按「无索引」处理（旧驱动本来就不带索引），
`propIndex > 0` 才映射成元素索引；这条差异写进 `configuration.md`。

### 2.2 ReadProperty / ReadProperty-ACK

请求（confirmed service 12）：

```
[0] objectIdentifier
[1] propertyIdentifier
[2] arrayIndex (OPTIONAL, unsigned)
```

ACK（ComplexAck service 12）：

```
[0] objectIdentifier
[1] propertyIdentifier
[2] arrayIndex (OPTIONAL, unsigned)   ← 与请求一致；不一致按协议错
[3] propertyValue (opening [3] + 应用标签值 + closing [3])
```

**这是修正项**：现有实现把值放在 `[2]`。真实设备与 `bacnet.org` 样例都是 `[3]`，
且 `[2]` 被数组索引占用。`AckResult` 增加 `ArrayIndex`，驱动核对「请求要的索引」与
「回包给的索引」完全一致；设备忽略索引返回整段时不能拿第一个元素冒充。

### 2.3 WriteProperty

请求（confirmed service 15）：

```
[0] objectIdentifier
[1] propertyIdentifier
[2] arrayIndex (OPTIONAL, unsigned)
[3] propertyValue (opening [3] + 应用标签值 + closing [3])
[4] priority (OPTIONAL, unsigned 1..16)
```

优先级与索引都是「可选的上下文标签」，**不是**属性值的一部分；顺序固定 `[2]` 在 `[3]` 前、
`[4]` 在 `[3]` 后。把 priority 编进值里会让设备把 8 当成 REAL 的载荷。

### 2.4 ReadPropertyMultiple（service 14）

请求：

```
[0] objectIdentifier
[1] listOfProperties (opening [1])
    [0] propertyIdentifier
    [1] arrayIndex (OPTIONAL)
    ...（可重复；同一对象多个属性）
    closing [1]
```

响应（ComplexAck service 14）：

```
[0] objectIdentifier
[1] listOfResults (opening [1])
    [2] propertyIdentifier
    [3] arrayIndex (OPTIONAL)
    [4] propertyValue (opening + 应用标签值 + closing)   ← 正常
    或
    [5] propertyAccessError (opening + error-class/error-code 两个应用标签 enumerated + closing)
    ...
    closing [1]
```

- 逐属性错误用 `[5]`，**不是**整个 APDU 的 Error PDU；解析后逐点映射 `ErrorKind`，
  一个属性 unknown-property 不影响同一响应里的其它属性。
- 请求按 APDU 预算（≤1000 字节，给 1024 的 max-APDU 留头）分片：一个对象属性太多时拆成
  多条 RPM 请求，结果按 `(property, index)` 合并。
- 标签口径来自 ASHRAE 135 与公开样例：`30 05 0E 0C 00 00 00 01 1E 29 55 5E 91 01 91 1F 5F 1F`
  （object 1、property 85、error class 1 code 31）。

### 2.5 分段响应

ComplexAck 的首字节：

- bit3 = segmented（0x08）；
- bit2 = more-follows（0x04）；
- 非分段响应首字节 `0x30`；分段首段 `0x3C`，中间段 `0x3C`，末段 `0x38`。

分段响应头（5 字节）：`type | invoke-id | service | sequence-number | proposed-window-size`，
其后是服务数据片段。重组：

1. 只在**同一 invoke-id、同一 service** 上攒段；sequence 从 0 连续递增，跳号/回退 = 协议错；
2. 每段把 `[5..]` 追加到缓冲；总长度上限 1 MiB，超过明确报错（不无限吃内存）；
3. 每收一段回一条 SegmentACK：`{0x40, invoke-id, sequence-number, actual-window-size=1, flags=0}`；
4. `more-follows=0` 的那一段完成后，拼成 `{0x30, invoke-id, service} + 全部片段`，
   交给现有的 `ParseReadProperty` / `ParseReadPropertyMultiple`；
5. 超时按「无进展」重置：每收到一段把 deadline 推到 `now + Timeout`，而不是整条响应共用
   一个固定预算；静默到预算耗尽才报 Timeout；
6. 重组的段不交给上层解析器时，解析器仍保留「遇到分段位直接报 Unsupported」的防御分支。

**为什么不做请求分段**：我们的请求都很小（RPM 已在驱动侧按 1000 字节分片）。请求分段需要
额外的 confirmed-request sequence/window 状态机与对端 SegmentACK 解析，收益低、风险高。

### 2.6 COV

订阅（confirmed service 5，`SubscribeCOV`）：

```
[0] subscriberProcessIdentifier (unsigned)
[1] monitoredObjectIdentifier (object id)
[2] issueConfirmedNotifications (BOOLEAN, OPTIONAL)
[3] lifetime (unsigned, OPTIONAL)
```

本版固定 `issueConfirmedNotifications=false`、不带 lifetime（永久直到退订）。同一对象只发一次
SubscribeCOV（多个属性共享一个对象订阅）。

退订（同样是 service 5，`UnsubscribeCOV`）：

```
[0] subscriberProcessIdentifier
[1] monitoredObjectIdentifier
[2] cancelCOV (BOOLEAN, OPTIONAL；本版发 true)
```

通知（unconfirmed service 2，`UnconfirmedCOVNotification`）：

```
[0] subscriberProcessIdentifier
[1] initiatingDeviceIdentifier (object id)
[2] monitoredObjectIdentifier (object id)
[3] timeRemaining (unsigned)
[4] listOfValues (opening [4])
    [0] propertyIdentifier
    [1] arrayIndex (OPTIONAL)
    [2] propertyValue (opening [2] + 应用标签值 + closing [2])
    ...
    closing [4]
```

注意这里的 propertyValue 是 `[2]`（与 ReadProperty-ACK 的 `[3]` 不同）；逐段用
`TryMeasureApplicationValue` 按标签长度跳过，不能扫 `2F` 找关闭标签。

驱动只接受：`subscriberProcessIdentifier` 与本连接一致、`monitoredObjectIdentifier` 在订阅集合里、
（配置了 `deviceInstance` 时）`initiatingDeviceIdentifier` 与期望实例一致。未匹配的通知静默丢弃。

### 2.7 服务码与标签常量（新增/修正）

| 常量 | 值 | 说明 |
|---|---|---|
| `ServiceIAm` | `0x00` | **修正**（原 `0x10`） |
| `ServiceUnconfirmedCovNotification` | `0x02` | 未确认 COV 通知 |
| `ServiceSubscribeCov` | `0x05` | SubscribeCOV / UnsubscribeCOV 共用 |
| `ServiceReadPropertyMultiple` | `0x0E` | RPM |
| `ApduSegmentAck` | `0x40` | SegmentACK PDU 类型 |
| `ApduSegmented` | `0x08` | 分段位 |
| `ApduMoreFollows` | `0x04` | 还有后续段 |

## 3. 驱动架构

### 3.1 统一接收泵（替换「读请求里直接收包」）

现状是每个请求在自己的 `AwaitResponseAsync` 里直接 `ReadAsync`；这对「一问一答」够用，
但 COV 通知随时会到、分段响应要连续收多段，必须有一个常驻收包者。设计：

```
BacnetDaq
  _stream / _pumpCts / _pumpTask
  _pending: ConcurrentDictionary<byte, PendingRequest>   // invoke-id → 等待者
  _iAm: Channel<byte[]>                                  // 探活等待的 I-Am
  _cov: CovState?                                        // 活动订阅
  _sendLock: SemaphoreSlim(1,1)                          // 请求串行，保持旧行为
```

- `EnsureLinkAsync`：取/开 `_stream`，启动接收泵（只启动一次）；链路重建时重启泵并
  `RestoreCovAsync`。
- `SendRequestAsync(apdu, invokeId, label, op, ct)`：把 `PendingRequest` 放进 `_pending`，
  写数据报，等 `TaskCompletionSource<byte[]>`。超时由调用方用 `Task.WhenAny(task, delay)` +
  取消注册；迟到的响应因 `_pending` 已移除而被丢弃。
- 接收泵：循环 `ReadAsync` → 取 APDU →
  1. Unconfirmed COV Notification → `DispatchCov`；
  2. I-Am → `_iAm.Writer.TryWrite`；
  3. 其它带 invoke-id 的 PDU（ComplexAck/SimpleAck/Error/Reject）→
     `_pending[apdu[1]]`；分段 ComplexAck 交给该等待者的重组器，SegmentACK 由泵回发；
  4. 其它 → 丢弃并计数（广播域噪音）。
- 泵退出（socket 异常/流关闭）：把所有 pending 以 `Connection` 失败收尾，`_connected=false`；
  下一次 `EnsureLinkAsync` 会重开流、重启泵。
- `NextInvokeId` 跳过仍在 `_pending` 里的 id（0..255 环形），避免请求未回时回绕撞号。
- 探活仍用 Who-Is（无 invoke-id），从 `_iAm` 里按实例号筛选；泵先启动再发 Who-Is，
  这样不会漏掉紧跟着的 I-Am。

这样做的收益：`stray_response_is_not_taken_as_value`（迟到响应）与 `silent_device_times_out`
的语义保持不变，且分段/通知不需要第二条收包路径。

### 3.2 读路径与 RPM

`ReadAsync(address)` 拿到一批 `PointRef` 后：

1. 逐点校验地址（读不许带 priority；数组点位不许带 index；索引范围）；
2. 按 `(objectType, instance)` 分组；
3. 每组：
   - 组内 1 点 → `ReadProperty`（带可选 index）；
   - 组内 ≥2 点且 `rpm != off` → 一条或多条 RPM；`rpm=auto` 下如果设备 Reject 或回
     `services` 类错误，标记本驱动实例「RPM 不支持」，对该组回退到逐点 ReadProperty，
     后续轮次不再尝试。对应 `RpmAckResult` 的组级字段：`Rejected` 表示整条 Reject，
     `ErrorClass/ErrorCode/Kind` 表示整条 Error PDU；回退条件是 `Rejected || ErrorClass == 5`，
     超时/链路故障不算「不支持」；
   - `rpm=require` 下 RPM 失败即逐点失败，不静默回退；
4. 每个 RPM 结果按 `(property, index)` 回填到点位；缺失结果或索引不符 → 该点协议错；
   逐属性错误按错误类映射质量码；
5. 整组失败/超时仍按现有规则累计 `linkFailures`：所有点都栽在 Timeout/Connection 才让
   `ReadAsync` 返回 `Status=false`，否则只坏相关点。

`labels.rpm`：

| 值 | 行为 |
|---|---|
| `auto`（默认） | ≥2 点同对象用 RPM；显式不支持时回退并记住 |
| `off` | 永远逐点 ReadProperty |
| `require` | 必须 RPM；失败不回退 |

### 3.3 写路径

`WritePointAsync`：

- 取 `address.PropIndex` / `address.WritePriority`；
- 数组点位（`IsArray`）且无 index → 保持「明确拒绝」；
- 数组点位且带 index → 拒绝（不能把整数组与单元素混写）；
- 标量点位带 index → 写该元素；
- priority 有值 → 编进 `[4]`；无值不写；
- 其余错误映射不变。

### 3.4 COV 生命周期

- `SubscribeAsync(address)`：
  1. 取点位、校验地址（只允许读口径：不许 priority；index 允许，用于数组元素订阅）；
  2. 若已有活动订阅 → 失败「先退订」；
  3. 分配一个 16 位 subscriberProcessIdentifier（每连接从 1 开始）；
  4. 先把 `_cov` 建好（按 `(object, property, index)` 建索引），再逐对象发 SubscribeCOV；
     这样订阅确认后紧跟着的初始通知不会因状态未就绪而丢；
  5. 任一对象订阅失败 → 对已成功的对象尽力 UnsubscribeCOV，清空 `_cov`，返回失败；
  6. 成功返回 `Success("subscribed")`；发布周期未知，`ResultData` 留空。
- 通知分发：解析 → 过滤 → 逐个值按点位声明的 `DataType` 解码 → 每次通知合成一个
  `dict<AddressName, AddressValue>` 经 `RaiseDataAsync` 抛出；解码失败的值落 `Exception` 质量，
  不把整条通知丢掉。
- `UnSubscribeAsync(address)`：逐对象发 UnsubscribeCOV（失败忽略），清空 `_cov`；幂等。
- `OffAsync`：先尽力退订再停泵/关流；幂等。
- 链路重建：`EnsureLinkAsync` 重开流后，若 `_cov` 还在，重发 SubscribeCOV（一次）；失败则
  清空订阅（通知停止），不阻塞读路径。

**为什么 COV 不接调度器**：与 FR-COL-12 的既有口径一致——把订阅接到 `DeviceActor` 需要
「推送驱动的重试/熔断/死区」另一套语义，不在本版范围。本版提供的是可用的
`ISubscriptionSession` 通路与回环证据；采集主路径仍是轮询。

## 4. 从站（`Uic.Sim.Bacnet`）

- `BacnetSlaveModel` 属性键从 `(type, instance, property)` 扩展到
  `(type, instance, property, arrayIndex)`；`arrayIndex = -1` 表示整段。保留现有 `Set`/`TryGet`
  重载，新增 `SetElement`。
- 新增开关：`RejectReadPropertyMultiple`、`ForceSegmentation`、`SegmentPayloadBytes`；
  记账：`LastWritePriority`、`LastWriteArrayIndex`、`SegmentAckCount`。
- `HandleAll` 返回**多条**要回写的帧（`Handle` 保留为取第一条的兼容包装）：
  - SubscribeCOV → SimpleAck + 该对象的初始 COV 通知（真实设备行为）；
  - UnsubscribeCOV → SimpleAck；
  - 强制分段 → 把一条 ComplexAck 拆成多条 SegmentACK 响应帧；
  - SegmentACK（客户端发来的）→ 不回包，只 `SegmentAckCount++`。
- 新增 `BacnetUdpSlaveServer.PublishCov(objectType, instance)`：用当前模型值构造通知，发给
  该对象已登记的订阅端点。订阅端点由服务器在收到 SubscribeCOV 时记录（模型只存
  subscriber id/object，不持有 socket）。
- 读/写/数组/RPM 的错误码：unknown-object(1/31)、unknown-property(2/32)、
  invalid-array-index(2/41)、property-is-not-an-array(2/42)；RPM 的逐属性错误用 `[5]`。
- 写优先级只记录，不实现完整的 16 级优先级数组（从站是测试夹具，不模拟命令仲裁）。

## 5. 错误与质量映射

Reuse existing `ErrorKind` 分类：

| 场景 | ErrorKind / 质量 |
|---|---|
| 设备回 Reject / 协议错 | `Protocol` → `bad` |
| unknown-object / unknown-property / invalid-array-index / property-is-not-an-array | `Address` → `address_error` |
| security | `Permission` |
| 读/写超时 | `Timeout`（全组超时才让整轮 `Status=false`） |
| RPM 设备不支持（Reject 或 services 类错误） | `auto` 回退；`require` 才报 `Unsupported` |
| RPM 单个属性错误 | 该点按错误类映射，其它点正常 |
| 分段跳号/超长/首段不是 0 | `Protocol` |
| COV 通知解析失败/未匹配 | 丢弃（不产生样本）；连接级错误由泵按 `Connection` 收尾 |

## 6. 配置与标签

- `labels.rpm` = `auto`（默认）| `off` | `require`；
- `labels.deviceInstance` 行为不变；
- COV 没有额外标签：订阅周期由设备决定，订阅对象来自点位地址；
- 地址语法见 §2.1；`configuration.md` 与 `protocol-status.md` 同步示例。

## 7. 测试与扰动清单

### 7.1 codec（`BacnetCodecTests`）

- `bacnet/i_am_service_choice_is_zero`：`1010…` → `1000…`；
- `bacnet/read_property_ack_value_tag_is_three`：ACK 黄金帧 `30 … 3E … 3F`；
- `bacnet/read_property_with_array_index_frame`：请求带 `29 02`；
- `bacnet/read_property_ack_checks_array_index`：回包索引不符拒绝；
- `bacnet/write_property_index_and_priority_frame`：`[2]` 在值前、`[4]` 在值后；
- `bacnet/write_property_rejects_priority_zero_or_17`；
- `bacnet/rpm_request_frame` / `bacnet/rpm_ack_parses_values_and_errors`；
- `bacnet/segment_ack_frame` / `bacnet/segmented_ack_reassembles` /
  `bacnet/segmented_ack_rejects_gap`；
- `bacnet/subscribe_cov_frame` / `bacnet/unsubscribe_cov_frame`；
- `bacnet/cov_notification_parses_values` / `bacnet/cov_notification_rejects_bad_frames`。

### 7.2 地址（可并入 codec 文件）

- `bacnet/object_address_parses_index_and_priority`（含 `::8`）；
- `bacnet/object_address_rejects_bad_priority`；
- `bacnet/object_address_round_trips`（Format → Parse）。

### 7.3 回环（`BacnetLoopbackTests`）

- `bacnet/read_array_element`；
- `bacnet/write_array_element_and_priority`（从站记账 priority/index）；
- `bacnet/rpm_reads_multiple_properties_in_one_request`（请求数增量 = 1）；
- `bacnet/rpm_partial_failure_marks_only_that_point`；
- `bacnet/rpm_falls_back_when_device_rejects` / `bacnet/rpm_require_does_not_fall_back`；
- `bacnet/segmented_response_reassembles`（长字符串 + 从站强制分段 + SegmentACK 计数）；
- `bacnet/cov_subscription_delivers_initial_and_update`；
- `bacnet/cov_unsubscribe_stops_notifications`；
- 既有 13 条回环与 `uic sim` 端到端继续全绿（接收泵回归）。

### 7.4 扰动（每项独立改坏 → 只跑相关用例确认 FAIL → 还原）

| 改坏点 | 预期命中的用例 |
|---|---|
| I-Am 服务码改回 `0x10` | `i_am_service_choice_is_zero` / `probe_gets_i_am` |
| ACK 值标签改回 `[2]` | `read_property_ack_value_tag_is_three` / 所有读回环 |
| 回包索引不做一致性校验 | `read_property_ack_checks_array_index` |
| 写请求把 priority 放在值前 | `write_property_index_and_priority_frame` |
| 分段 sequence 不校验 | `segmented_ack_rejects_gap` |
| 重组后不剥分段头 | `segmented_ack_reassembles` |
| RPM 结果不按 `(property,index)` 匹配 | `rpm_partial_failure_marks_only_that_point` |
| `auto` 回退删掉 | `rpm_falls_back_when_device_rejects` |
| 通知按 `[3]` 找值 | `cov_notification_parses_values` |
| 退订后仍分发 | `cov_unsubscribe_stops_notifications` |
| 数组点位带 index 不拒绝 | 对应地址/写用例 |
| 读带 priority 不拒绝 | 对应地址用例 |

## 8. 文档同步

- `protocol-status.md` §2.4：能力表加 RPM/分段/COV/数组与优先级；「明确不支持」收敛为
  WritePropertyMultiple、SubscribeCOVProperty、Confirmed 通知、事件、跨路由器；
  §1 状态列从「部分实现（核心闭环）」改为「已实现」；§4.1 删除 BACnet 延期行。
- `configuration.md`：地址语法、`labels.rpm`、COV 订阅说明与「采集主路径仍轮询」。
- `architecture.md`：codec 行补 RPM/分段/COV；driver 行补接收泵与订阅；sim 行补 COV/分段。
- `implementation-notes.md`：删除「剩余 BACnet 能力」延期段，改为「已补齐 + 不做清单」。
- `testing.md`：新增本任务段落（基线 + 增量拆分 + 扰动表），重算 `bacnet/*` 条数。
- `requirements-traceability.md`：FR-COL-12 改为「BACnet COV 通过 ISubscriptionSession 提供，
  引擎仍轮询」；FR-CFG-01 证据列表补新用例；FR-SDK-04 的 bacnet 条数更新。

## 9. 明确不支持的最终清单

- WritePropertyMultiple、ReadPropertyMultiple 的数组范围读；
- SubscribeCOVProperty、ConfirmedCOVNotification、事件通知；
- 请求分段、跨路由器多跳（NPDU 控制字节非 0）；
- 数组整体值编解码（bit-string、日期/时间、构造类型仍不支持）；
- COV 接调度器与断线无限重订阅。

## 10. 关键决策记录

1. **RPM 默认 `auto`**：同对象 ≥2 点时自动批量；设备显式拒绝才回退，回退后本实例记住。
   理由：RPM 是 BACnet 的常规能力，收益（请求数）明显；`auto` 用「显式拒绝」作为回退条件，
   不会把超时/链路故障误判成不支持。
2. **COV 走 `ISubscriptionSession`，不接调度器**：与 OPC UA/MQTT 的既有口径一致，
   改动只在驱动与 `DaqSession` 既有桥接内，不动引擎。
3. **只做响应侧分段**：请求小且已在驱动侧分片；请求分段的状态机与收益不匹配。
4. **地址第 5/6 段表达索引/优先级**：索引必须能表达 0，所以 `PropIndex` 用 `-1` 作无索引哨兵；
   优先级用第 6 段、索引可留空。设备标签无法表达「每点不同优先级」，地址可以。
5. **先修 I-Am 与 ACK 标签**：这两处不修，真实设备的探活与读都会失败，RPM/COV 也建立在
   错误标签上；回环全绿只能证明两端一起错。