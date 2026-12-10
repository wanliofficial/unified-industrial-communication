# 子项目 2 · 任务 C：BACnet/IP 剩余能力实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: 用 superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务执行。步骤用 `- [ ]` 复选框跟踪。

**Goal:** 补齐 `bacnet` 主站的 ReadPropertyMultiple、分段响应重组、COV 订阅、数组索引与写优先级；同时修正 I-Am 服务码与 ReadProperty-ACK 值标签两处只在本仓回环里自洽的协议口径错误。不改引擎/缓存/北向/UI。

**Architecture:** 编解码仍收在 `Uic.Codec.Bacnet`（纯函数 + 黄金帧）；`Uic.Driver.Bacnet` 把「逐请求直接收包」换成常驻接收泵（按 invoke-id 路由、分段重组、COV 通知分发）；`Uic.Sim.Bacnet` 增加 RPM/数组/优先级/分段注入/COV。地址文本扩到 `object:<type>:<instance>:<property>[:<index>[:<priority>]]`。

**Spec:** `docs/superpowers/specs/2026-12-10-bacnet-remaining-design.md`。

---

## 0. 环境、命令与基线（每次前置）

```bash
export DOTNET_ROOT="$HOME/.dotnet"
export PATH="$HOME/.dotnet:$PATH"
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

- 构建（约 55 s；每任务结束必须检查退出码 = 0）：
  `dotnet build tests/Uic.Tests/Uic.Tests.csproj -c Release /m:1 -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false`
- 测试：`./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests [--filter <子串>] [--list] [--opcua]`
- 当前基线（HEAD `40baea0`，实现前）：默认 `616 passed / 0 failed / 5 skipped`；
  `--opcua` `621 passed / 0 failed / 0 skipped`；`bacnet/*` 30 条（16 codec + 13 loopback + 1 sim）。
- 每任务收尾：构建 exit=0 + 定向用例绿 + 新增断言做过扰动 + 一次 commit（中文 message，`-F <文件>`）。
- **不要 push**。扰动前先 `cp` 到 `/tmp/opencode/*.bak`；不要用 `git checkout --` 还原未提交文件。

---

## 1. 文件边界

```
dotnet/src/Uic.Codec.Bacnet/
  BacnetConstants.cs        # 服务码/标签/上下文标签常量（含 I-Am 修正）
  BacnetApdu.cs             # RP/WP/RPM/COV/分段 编解码
  BacnetSegments.cs         # 新增：SegmentACK 构造 + 分段重组器
  BacnetTags.cs             # 不改（复用 TryMeasureApplicationValue）
  BacnetFrame.cs            # 不改
dotnet/src/Uic.Driver.Bacnet/
  BacnetBasics.cs           # 新增 labels.rpm
  BacnetDaq.cs              # 接收泵、RPM、COV、数组/优先级
dotnet/src/Uic.Sim.Bacnet/
  BacnetSlave.cs            # 模型键 + RPM/数组/优先级/分段/COV
dotnet/src/Uic.Driver/
  PointAddress.cs           # PropIndex 默认 -1 + WritePriority
  AddressText.cs            # object 第 5/6 段
dotnet/src/Uic.Config/
  ConfigMigrations.cs       # propIndex 0 仍是「无索引」
dotnet/tests/Uic.Tests/Bacnet/
  BacnetCodecTests.cs
  BacnetLoopbackTests.cs
```

**不改：** `Uic.Engine`、`Uic.Northbound`、`Uic.Runtime`、UI、`DaqSession`、`ValueCodec`、其它协议。
**最小改：** `BacnetBasics`（标签）、`ConfigMigrations`（迁移口径）、文档。

---

## 2. 依赖顺序

```
任务1 协议口径修正（I-Am / ACK [3]）
  └─ 任务2 地址索引/优先级 + RP/WP 编解码
        ├─ 任务3 RPM 编解码
        ├─ 任务4 分段编解码
        └─ 任务5 COV 编解码
              └─ 任务6 接收泵（驱动回归）
                    ├─ 任务7 数组/优先级（sim + driver + 回环）
                    ├─ 任务8 RPM（sim + driver + 回环）
                    ├─ 任务9 分段（sim 注入 + 回环）
                    └─ 任务10 COV（sim + driver + 回环）
                          └─ 任务11 文档 + 基线重算
```

任务 6 之后构建必须一直绿；6–10 每步都能独立回滚。

---

## 3. 任务 1：协议口径修正（I-Am + ReadProperty-ACK）

**为什么：** 真实设备的 I-Am 是 `10 00 …`、ReadProperty-ACK 的值是 `[3]`；现有实现按
`10 10 …` 与 `[2]` 解析，只与自家从站互洽。先修这两处，后面的 RPM/COV 才不会继续错。

- [ ] `BacnetConstants.ServiceIAm = 0x00`；注释写明 「I-Am = 0，Who-Is = 8」。
- [ ] `BacnetApdu`：
  - `ContextReadValue` 从 2 改为 3（ACK 的 propertyValue）；
  - `BuildReadPropertyAck` 打开/关闭标签用 `[3]`；
  - `ParseReadProperty` 找 `[3]` 打开标签；
  - 保留「分段位 → `ErrorKind.Unsupported`」的防御分支（直接调用解析器时仍拒绝分段）。
- [ ] `Uic.Sim.Bacnet` 的 `BuildIAm` 自动跟随常量；从站无需改分支。
- [ ] 测试：
  - `BacnetCodecTests` 的 `i_am_parses_device_instance` 期望从 `1010…` 改成 `1000…`；
  - 新增 `bacnet/read_property_ack_value_tag_is_three`：手算
    `BuildReadPropertyAck(7, analog-input:1, 85, real 42.5)` =
    `30070C0C0000000119553E44422A00003F`；
  - `bacnet/segmented_ack_is_unsupported` 保持（防御分支）。
- [ ] 构建 + `--filter bacnet/i_am`、`--filter bacnet/read_property_ack`、`--filter bacnet/segmented` 绿。
- [ ] 扰动：把 `ServiceIAm` 改回 `0x10` → `bacnet/i_am_*` 与 `bacnet/probe_gets_i_am` FAIL；
  把 `ContextReadValue` 改回 2 → `bacnet/read_property_ack_value_tag_is_three` 与全部读回环 FAIL。还原。
- [ ] Commit：`bacnet(codec): 修正 I-Am 服务码与 ReadProperty-ACK 值标签`

---

## 4. 任务 2：地址索引/优先级 + ReadProperty/WriteProperty

**为什么：** 数组索引与写优先级最终都落在地址文本与两条请求的可选上下文标签上。先锁地址语法与
黄金帧，后面 RPM/COV 复用同一套索引语义。

- [ ] `PointAddress`：
  - `PropIndex` 默认 `-1`（无索引；`0` 是合法数组索引）；
  - 新增 `int WritePriority { get; init; }`（0 = 无）；
  - `Object(string type, int instance, string property, int? propIndex = null, int writePriority = 0)`。
- [ ] `AddressText`：
  - `TryParseObject` 允许 4–6 段：`object:type:inst:prop[:index[:priority]]`；
  - 第 5 段可为空串（仅当第 6 段存在）；索引/优先级都必须是非负整数；
  - 优先级范围 1..16，0 或 >16 明确报错；
  - `Format`：`PropIndex >= 0` 输出 `:{n}`；`WritePriority > 0` 时输出
    `:{index if >=0 else ""}:{priority}`（无索引写作 `::8`）。
- [ ] `ConfigMigrations`：`propIndex` 读 0 仍映射「无索引」，>0 才映射元素索引；注释说明。
- [ ] `BacnetBasics` 不动（`rpm` 留到任务 8）。
- [ ] `BacnetApdu`：
  - `BuildReadProperty(id, property, int arrayIndex, byte invokeId)`（`-1` = 无）；
    保留旧 3 参重载转调；
  - `BuildReadPropertyAck(invokeId, id, property, int arrayIndex, valueWithTag)`；
  - `BuildWriteProperty(id, property, int arrayIndex, int priority, valueWithTag, invokeId)`；
    保留旧 4 参重载；
  - `AckResult` 增加 `int ArrayIndex { get; init; } = -1`；
  - `ParseReadProperty(apdu, expectedInvokeId, expectedArrayIndex = -1)`：解析可选 `[2]`，
    与期望不符 → 协议错；然后找 `[3]`。
- [ ] 测试：
  - `bacnet/object_address_parses_index_and_priority`（`...:2`、`...:2:8`、`...::8`）；
  - `bacnet/object_address_rejects_bad_priority`（0、17、非数字）；
  - `bacnet/object_address_round_trips`（Parse → Format → Parse）；
  - `bacnet/read_property_with_array_index_frame`：
    `0004070C0C0000000119552902`；
  - `bacnet/read_property_ack_checks_array_index`（回包索引 1、请求 2 → 失败）；
  - `bacnet/write_property_index_and_priority_frame`：
    `0004090F0C00000001195529023E443FC000003F4908`；
  - `bacnet/write_property_rejects_priority_out_of_range`。
- [ ] 构建 + `--filter bacnet/object_address`、`--filter bacnet/read_property`、
  `--filter bacnet/write_property` 绿（既有测试若有期望变化一并更新）。
- [ ] 扰动：`Format` 不输出索引 → 往返 FAIL；ACK 索引比较删掉 → 索引校验 FAIL；
  写请求把 `[4]` 放到值前 → 写帧 FAIL。还原。
- [ ] Commit：`bacnet(codec): 对象地址支持数组索引与写优先级`

---

## 5. 任务 3：ReadPropertyMultiple 编解码

**为什么：** RPM 是减少请求数的核心；它的标签结构与 ReadProperty 不同（值 `[4]`、错误 `[5]`），
必须单独用黄金帧钉死。

- [ ] `BacnetConstants.ServiceReadPropertyMultiple = 0x0E`；上下文标签常量集中。
- [ ] `BacnetApdu`：
  - `BuildReadPropertyMultiple(BacnetObjectId id, IReadOnlyList<(int Property, int ArrayIndex)> refs, byte invokeId)`；
    每个引用 `[0] property` + 可选 `[1] index`，整体包在 `[1]` 打开/关闭里；
  - `RpmPropertyResult(int Property, int ArrayIndex, byte[]? ValueWithTag, int ErrorClass, int ErrorCode, string Describe, ErrorKind Kind)`；
  - `RpmAckResult(bool Ok, string Describe, IReadOnlyList<RpmPropertyResult> Results, int ErrorClass, int ErrorCode, ErrorKind Kind, bool Rejected)`：
    组级失败（整条 Error PDU 或 Reject PDU）带 `ErrorClass/ErrorCode/Kind` 与 `Rejected`，
    供驱动判断 `auto` 回退（`Rejected || ErrorClass == 5`，即 services 类错误）；
  - `ParseReadPropertyMultiple(apdu, expectedInvokeId, BacnetObjectId expectedObject)`：
    校验分段位（防御性 Unsupported）、invoke-id、service、`[0]` 对象一致；遍历 `[1]` 结果，
    每个 `[2] property`、可选 `[3] index`、`[4]` 值（用 `TryMeasureApplicationValue`）或
    `[5]` 错误（两个应用标签 enumerated）；必须恰好到 APDU 末尾；
  - 暴露 `KindForError(errorClass, errorCode)` 供 RPM 逐属性错误映射。
- [ ] 测试：
  - `bacnet/rpm_request_frame`：object 1、PV 85 + status-flags 111 →
    `0004030E0C000000011E0955096F1F`；
  - `bacnet/rpm_ack_parses_values_and_errors`：正常值 + `[5]` 错误各一条；
  - `bacnet/rpm_ack_rejects_object_mismatch`；
  - `bacnet/rpm_ack_rejects_trailing_bytes`。
- [ ] 构建 + `--filter bacnet/rpm` 绿。
- [ ] 扰动：值标签从 `[4]` 改成 `[3]` → 解析 FAIL；错误 `[5]` 当值读 → FAIL；
  不校验对象标识 → mismatch 用例 FAIL。还原。
- [ ] Commit：`bacnet(codec): ReadPropertyMultiple 请求/响应编解码`

---

## 6. 任务 4：分段响应重组 + SegmentACK

**为什么：** 设备在回包超过 1024 字节时会分段；把第一段当全值是最危险的静默错值。
先做纯函数重组器，再在任务 6 接进接收泵。

- [ ] 新文件 `BacnetSegments.cs`：
  - `BacnetSegmentAck`（或 `BacnetApdu.BuildSegmentAck`）：
    `{0x40, invokeId, sequenceNumber, windowSize, flags}`，flags bit0 = negative；
  - `BacnetSegmentAssembler`：
    - 构造：`invokeId`、`service`、`maxBytes = 1 << 20`；
    - `TryAccept(ReadOnlySpan<byte> apdu, out SegmentStep step)`：
      - 校验 type = ComplexAck | segmented、invoke-id/service 一致；
      - sequence 必须从 0 连续，跳号/回退 → `error`；
      - 追加 `apdu[5..]`，累计上限；
      - `moreFollows` → `step.Ack = BuildSegmentAck(invoke, seq, 1)`，
        `step.Complete = null`；
      - 末段 → `step.Complete = {0x30, invoke, service} + buffer`；
    - `Reset()` 供重试用。
- [ ] 测试：
  - `bacnet/segment_ack_frame`：`4007000100`；
  - `bacnet/segmented_ack_reassembles`：把一条 ReadProperty-ACK 拆成两段
    （首段 `3C`、末段 `38`），重组结果与原 APDU 逐字节相同；
  - `bacnet/segmented_ack_rejects_gap`：首段 seq=0、第二段 seq=2 → 错误；
  - `bacnet/segmented_ack_rejects_oversize`：超 1 MiB → 错误；
  - `bacnet/segmented_ack_rejects_wrong_invoke`。
- [ ] 构建 + `--filter bacnet/segment` 绿。
- [ ] 扰动：不剥 5 字节段头 → 重组 FAIL；sequence 不校验 → gap FAIL；
  `moreFollows` 看反 → 提前完成 FAIL。还原。
- [ ] Commit：`bacnet(codec): 分段 ComplexAck 重组与 SegmentACK`

---

## 7. 任务 5：COV 订阅 / 退订 / 通知编解码

**为什么：** COV 通知是未确认服务、随时到达，必须先把帧结构固定，接收泵才能安全分发。

- [ ] `BacnetConstants`：`ServiceUnconfirmedCovNotification = 0x02`、`ServiceSubscribeCov = 0x05`。
- [ ] `BacnetApdu`：
  - `BuildSubscribeCov(byte invokeId, ushort subscriberProcessId, BacnetObjectId objectId, bool issueConfirmedNotifications = false, uint? lifetime = null)`；
  - `BuildUnsubscribeCov(byte invokeId, ushort subscriberProcessId, BacnetObjectId objectId)`；
  - `CovValue(int Property, int ArrayIndex, byte[] ValueWithTag)`；
  - `CovNotification(ushort SubscriberProcessId, BacnetObjectId InitiatingDevice, BacnetObjectId MonitoredObject, uint TimeRemaining, IReadOnlyList<CovValue> Values)`；
  - `BuildUnconfirmedCovNotification(...)`（测试/从站用）；
  - `TryParseUnconfirmedCovNotification(apdu, out notification, out error)`：
    校验服务码、`[0]` pid、`[1]/[2]` object id、`[3]` time、`[4]` 值列表
    （`[0] property`、可选 `[1] index`、`[2]` 打开/应用值/关闭）；恰好到末尾。
- [ ] 测试（黄金帧）：
  - `bacnet/subscribe_cov_frame`：
    `0004050509011C0000000128`；
  - `bacnet/unsubscribe_cov_frame`：
    `0004060509011C0000000129`；
  - `bacnet/cov_notification_parses_values`：
    `100209011C020003E91C00000001393C4E09552E44422A00002F4F`；
  - `bacnet/cov_notification_rejects_bad_frames`（截断、值未闭合、尾随字节）。
- [ ] 构建 + `--filter bacnet/cov`、`--filter bacnet/subscribe_cov` 绿。
- [ ] 扰动：通知值标签按 `[3]` 找 → 解析 FAIL；pid/object 不校验 → bad-frame FAIL；
  订阅帧把 `[2]` 编成 unsigned → 黄金帧 FAIL。还原。
- [ ] Commit：`bacnet(codec): COV 订阅、退订与通知编解码`

---

## 8. 任务 6：驱动接收泵（行为不变的重构）

**为什么：** COV 通知与多段响应不能在「请求自己的收包循环」里等；必须有一个常驻收包者。
本任务只换收包方式，**不加新功能**，用现有 13 条回环证明行为没变。

- [ ] `BacnetDaq` 新增：
  - `_pending: ConcurrentDictionary<byte, PendingRequest>`；
  - `_iAm: Channel<byte[]>`；
  - `_pumpCts/_pumpTask`；
  - `_sendLock: SemaphoreSlim(1,1)`；
  - `PendingRequest`：`TaskCompletionSource<byte[]> Result`、`BacnetSegmentAssembler? Segments`、
    `long LastActivityTicks`。
- [ ] `EnsureLinkAsync`：开流 → 启动泵（只启动一次）。COV 订阅状态与重订阅在任务 10
  才引入，本任务不引用 `_cov`/`RestoreCovAsync`。
- [ ] `StartPump`：循环收 APDU：
  - I-Am → `_iAm`；
  - unconfirmed COV → 交给空的 `DispatchCov` 桩（任务 6 只计数/丢弃，任务 10 填实现）；
  - 分段 ComplexAck → 对应 pending 的重组器，回 SegmentACK；
  - 其它带 invoke-id → `_pending`；
  - 其它 → 丢弃。
  泵退出时把 pending 全部以 `Connection` 失败、`_connected=false`。
- [ ] `SendRequestAsync(apdu, invokeId, label, op, ct)`：
  - 注册 pending（invoke-id 冲突时等待/跳过）；
  - 写数据报；
  - 等待 `Task.WhenAny(tcs.Task, Task.Delay(min(remaining, 50ms)))`，
    每 50 ms 检查 `LastActivityTicks`，有进展就把 deadline 推到 `now + Timeout`；
  - 超时移除 pending 并按现有诊断（`seenStray` 计数改成泵计数）报 Timeout。
- [ ] `ProbeAsync`：发 Who-Is 后从 `_iAm` 读，按 `deviceInstance` 过滤；预算不变。
- [ ] `ReadPointAsync`/`WritePointAsync` 改调 `SendRequestAsync`；
  `ReceiveApduAsync` 保留给泵，删除请求内的直接收包循环。
- [ ] `NextInvokeId` 跳过 `_pending` 里仍在的 id。
- [ ] `OffAsync`：取消泵、等泵退出、清 pending、关流；幂等。
- [ ] 构建 + `--filter bacnet/` 全绿（30 条）；特别确认
  `stray_response_is_not_taken_as_value`、`silent_device_times_out`、
  `all_points_down_is_a_link_failure`、`probe_*`。
- [ ] 扰动：泵不按 invoke-id 路由（任意 ack 都完成第一个 pending）→ stray 用例 FAIL；
  超时不移除 pending → 下一请求拿到迟到响应、stray 用例 FAIL。还原。
- [ ] Commit：`bacnet(driver): 统一接收泵与 invoke-id 路由`

---

## 9. 任务 7：数组索引 / 写优先级（sim + driver + 回环）

- [ ] `BacnetSlaveModel`：
  - 键改为 `(Type, Instance, Property, ArrayIndex)`，`-1` = 整段；
  - `Set`/`SetRaw` 保持（写 `-1`）；新增 `SetElement`/`SetRawElement`；
  - `LastWriteArrayIndex`、`LastWritePriority`；
  - `TryGet(..., int index)`；对象存在但属性不存在/索引不存在分别返回 unknown-property /
    invalid-array-index。
- [ ] `BacnetSlaveHandler`：
  - ReadProperty 解析可选 `[2] index`；
  - WriteProperty 解析 `[2] index`、`[4] priority`；
  - 错误码：2/41 invalid-array-index、2/42 property-is-not-an-array（整段不存在但有元素时）；
  - 读写都记录 `LastWrite*`（写）。
- [ ] `BacnetDaq`：
  - `ReadPointAsync` 校验「读带 priority → address 错」「IsArray 且带 index → address 错」；
    请求带 `address.PropIndex`；核对 ACK 的 `ArrayIndex`；
  - `WritePointAsync` 校验并传 `PropIndex`/`WritePriority`；
    `IsArray && PropIndex < 0` 保留原拒绝消息（`bacnet/write_array_point_is_rejected` 必须继续绿）。
- [ ] 测试：
  - `bacnet/read_array_element`（从站元素 2 = 7.5，点地址 `...:85:2`）；
  - `bacnet/write_array_element_and_priority`（写 `...:85:2:8`，断言从站
    `LastWriteArrayIndex=2`、`LastWritePriority=8`、回读元素 2 已变）；
  - `bacnet/read_with_priority_is_rejected`；
  - `bacnet/array_point_with_index_is_rejected`。
- [ ] 构建 + `--filter bacnet/` 绿。
- [ ] 扰动：写请求漏掉 `[2]` → 数组写用例 FAIL；读不核对索引 → `read_array_element` 读回整段或错元素；
  优先级范围不校验 → 拒绝用例 FAIL。还原。
- [ ] Commit：`bacnet: 数组索引读写与写优先级（主站 + 从站）`

---

## 10. 任务 8：ReadPropertyMultiple（sim + driver + 回环）

- [ ] `BacnetSlaveModel.RejectReadPropertyMultiple`（默认 false）。
- [ ] `BacnetSlaveHandler.HandleReadPropertyMultiple`：
  - 解析 `[0] object`、`[1]` 引用列表；
  - 每个引用查模型，正常走 `[4]`，错误走 `[5]`；
  - `RejectReadPropertyMultiple` → `Reject(invoke, service 14, reason 0)`。
- [ ] `BacnetBasics`：`RpmMode`（`auto`/`off`/`require`，默认 `auto`），从 `labels.rpm` 解析，
  非法值明确报错；参与单例比较。
- [ ] `BacnetDaq`：
  - `ReadAsync` 按 object 分组；组内 ≥2 且 `RpmMode != off` → RPM；
  - `BuildRpmChunks`：按 `BuildReadPropertyMultiple(...).Length <= 1000` 贪心分片；
  - 解析结果按 `(property, index)` 回填；缺失/索引不符 → 该点 Protocol；
  - 逐属性错误 → 按 `KindForError` 映射；
  - `auto` 下 Reject 或 services 类错误 → `_rpmUnsupported = true`，该组逐点回退；
  - `require` 下不回退，逐点 `Unsupported`；
  - 组级超时/连接错误仍走现有 `linkFailures` 口径。
- [ ] 测试：
  - `bacnet/rpm_reads_multiple_properties_in_one_request`：同对象 PV + status-flags，
    从站 `RequestCount` 增量 = 1（探活另计），两点都 good；
  - `bacnet/rpm_partial_failure_marks_only_that_point`：PV 有值、status-flags 未种 →
    PV good、另一条 `address_error`（消息含 unknown-property）；
  - `bacnet/rpm_falls_back_when_device_rejects`：`RejectReadPropertyMultiple=true`、
    `labels.rpm=auto` → 两点仍 good，且从站收到至少一条 ReadProperty；
  - `bacnet/rpm_require_does_not_fall_back`：同上但 `rpm=require` → 两点失败、
    不回退到 ReadProperty（`RequestCount` 不增）；
  - `bacnet/rpm_off_uses_read_property`：`rpm=off` → 两点各一条 ReadProperty。
- [ ] 构建 + `--filter bacnet/rpm`、`--filter bacnet/` 绿。
- [ ] 扰动：结果不按 `(property,index)` 匹配 → partial 用例 FAIL；
  `auto` 回退删掉 → fallback FAIL；`require` 也回退 → require FAIL；
  请求分片条件写反（`>=`/`<`）→ 大组用例 FAIL（若没有大组，补一条 20 属性用例）。还原。
- [ ] Commit：`bacnet: ReadPropertyMultiple 批量读与显式回退`

---

## 11. 任务 9：分段响应的从站注入与回环

- [ ] `BacnetSlaveModel`：`ForceSegmentation`、`SegmentPayloadBytes`（默认 480）、
  `SegmentAckCount`。
- [ ] `BacnetSlaveHandler.HandleAll`：
  - 正常响应返回一条；
  - `ForceSegmentation` 时把 ComplexAck 的服务数据按 `SegmentPayloadBytes` 切段，
    首/中段 `0x3C`、末段 `0x38`，每段 5 字节头（seq/window=1）；
  - 收到 SegmentACK（PDU `0x40`）→ `SegmentAckCount++`、不回包。
- [ ] `BacnetUdpSlaveServer` 改用 `HandleAll` 逐条发送；`Handle` 保留为取第一条的包装
  （`StrayingServer` 等既有夹具不改）。
- [ ] 测试：
  - `bacnet/segmented_response_reassembles`：`DataType.String` 点，模型值 1200 字符，
    `ForceSegmentation=true`、`SegmentPayloadBytes=200`；读回字符串逐字符相等、
    `SegmentAckCount > 0`；
  - `bacnet/segmented_response_timeout_does_not_hang`（从站只发首段、不发末段 → 超时）。
- [ ] 构建 + `--filter bacnet/segmented`、`--filter bacnet/` 绿。
- [ ] 扰动：从站末段仍置 more-follows → 驱动超时 FAIL；驱动不回复 SegmentACK →
  `SegmentAckCount` 断言 FAIL；重组后不剥段头 → 字符串错位 FAIL。还原。
- [ ] Commit：`bacnet: 分段响应重组端到端（从站注入 + 主站重组）`

---

## 12. 任务 10：COV 订阅（sim + driver + 回环）

- [ ] `BacnetSlaveModel`：
  - `(object) → (subscriberId, endpoint)` 订阅表；`AddCov/RemoveCov`；
  - `BacnetUdpSlaveServer` 收到 SubscribeCOV 时记录 `received.RemoteEndPoint`；
  - `PublishCov(objectType, instance)`：用当前模型值构造 UnconfirmedCOVNotification 并发送。
- [ ] `BacnetSlaveHandler.HandleAll`：
  - SubscribeCOV → SimpleAck + 初始 COV 通知（同一对象全部已种属性）；
  - UnsubscribeCOV → SimpleAck；
  - 订阅/退订都更新模型表。
- [ ] `BacnetDaq`：
  - `CovState`：subscriber id、`Dictionary<(int Type,int Instance,int Property,int Index), List<PointRef>>`、
    对象集合；
  - `SubscribeAsync`：校验点位、建 `_cov`、逐对象 SubscribeCOV、失败回滚；
  - 泵的 `DispatchCov`：过滤 pid/object/设备实例，逐值按点位类型解码，合成
    `dict<AddressName, AddressValue>` 经 `RaiseDataAsync` 抛出；解码失败落 Exception；
  - `UnSubscribeAsync`：逐对象 UnsubscribeCOV（忽略错误）、清 `_cov`；
  - `OffAsync`：先尽力退订再停泵；
  - `EnsureLinkAsync` 重连后 `RestoreCovAsync`（一次）。
- [ ] 测试（`DaqSession.SubscribeAsync` 通路）：
  - `bacnet/cov_subscription_delivers_initial_and_update`：订阅后收到初始值 1.0；
    `model.Set(...2.0)` + `server.PublishCov(...)` 后收到 2.0；
  - `bacnet/cov_unsubscribe_stops_notifications`：退订后发布不再收到（300 ms 窗口）；
  - `bacnet/cov_notification_ignores_other_subscriber`（从站伪造 pid=99 → 不投递）；
  - `bacnet/cov_subscribe_twice_is_rejected`。
- [ ] 构建 + `--filter bacnet/cov`、`--filter bacnet/` 绿。
- [ ] 扰动：通知按 `[3]` 找值 → 初始值 FAIL；pid 不校验 → other-subscriber FAIL；
  退订后 `_cov` 不清 → unsubscribe FAIL；订阅失败不回滚（保留半订阅）→ 用
  `model.RequestCount`/订阅表断言 FAIL。还原。
- [ ] Commit：`bacnet: COV 订阅生命周期与通知分发（主站 + 从站）`

---

## 13. 任务 11：文档同步与基线重算

- [ ] 构建 + 全量：默认 `./Uic.Tests`（约 175 s）与 `--opcua`（约 195 s），检查退出码。
- [ ] 重算 `bacnet/*` 条数并对照 `--list` 确认新增用例名全部存在。
- [ ] `dotnet/docs/protocol-status.md`：
  - §1 表 BACnet 主站状态改「已实现」；
  - §2.4 能力表补 RPM / 分段 / COV / 数组与优先级；「明确不支持」收敛（见 spec §9）；
  - §4.1 删除 BACnet 延期行；§5 相关表述同步。
- [ ] `dotnet/docs/configuration.md`：地址 5/6 段、`labels.rpm`、COV 说明、
  「采集主路径仍轮询」；旧 `propIndex` 迁移口径。
- [ ] `dotnet/docs/architecture.md`：codec/driver/sim 三行补能力。
- [ ] `dotnet/docs/implementation-notes.md`：删除「剩余 BACnet 能力」延期段。
- [ ] `dotnet/docs/testing.md`：新增「子项目 2：BACnet/IP 剩余能力」段（基线 + 增量拆分 +
  扰动表）；更新 `bacnet/*` 条数。
- [ ] `dotnet/docs/requirements-traceability.md`：FR-COL-12、FR-CFG-01、FR-SDK-04 同步。
- [ ] `dotnet/README.md`（如涉及时）：目录注释补 RPM/COV/分段。
- [ ] 全量通过后 commit：`bacnet(docs): 同步 BACnet 剩余能力文档与测试基线`

---

## 14. 收尾检查

- [ ] `git status` 干净；`git log --oneline` 每个任务一条。
- [ ] 未 push（用户明确要求）。
- [ ] 文档里的用例名与 `--list` 实际名称逐条对照，无「写了没跑」的引用。
- [ ] 基线数字来自本轮实际输出，不沿用旧数字。