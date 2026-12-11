# EtherNet/IP + CIP 补齐（6 Wave）实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: use `executing-plans` to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking. Do not dispatch subagents unless the user asks.

**Goal:** 在既有 EtherNet/IP + CIP 显式信息主站之上补齐 6 Wave：连接传输与批量/位寻址、UDT 结构体值模型、在线变量树、`.acd` 离线解析、从站与回环闭环、文档基线。交付以「手算黄金帧 + 真 TCP 回环 + 扰动记录 + 据实基线」为准。

**Architecture:** 纯函数编解码继续留在 `Uic.Codec.EipCip`（`EipEncap`/`CipMessage`/`CipPath` 承载 Wave1+2，`CipStructCodec`/`CipSymbolBrowser`/`AcdArchiveReader` 承载 Wave3–5）；`Uic.Domain/ValueStruct.cs` 只承载「成员名→DataValue」；驱动 `Uic.Driver.EipCip` 统一经 `EipCipDaq.SendAsync` 收发，按 `transport` 选 SendRRData / SendUnitData；从站 `Uic.Sim.EipCip` 补新服务供真 TCP 回环；不改引擎/缓存/北向/UI。

**Tech Stack:** `net10.0`、Snet `IDaq`/`DaqSession`、`IByteStream`、仓内自包含测试运行器、真实本机 TCP 回环。

**Spec:** `docs/superpowers/specs/2026-12-11-ethernet-ip-cip-completion.md`
**冻结 API 基准:** `docs/superpowers/notes/2026-12-11-eip-cip-frozen-api.md`

---

## 0. 每项任务的运行环境与质量门

```bash
export DOTNET_ROOT="$HOME/.dotnet"
export PATH="$HOME/.dotnet:$PATH"
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

完整构建（必须看退出码）：

```bash
timeout 560 dotnet build tests/Uic.Tests/Uic.Tests.csproj -c Release /m:1 \
  -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false -v q
```

定向测试：

```bash
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter eip/forward_open_golden
```

- **SDK 现状**：本机 `dotnet 10.0.405`，目标 `net10.0`，可正常构建与跑测；spec §5/§7 的「构建阻塞」是 2026-12-11 上午的旧口径，本计划按「可构建、每任务实测」执行，收尾时由文档基线任务把 spec 与 `testing.md` 的口径一起更正。
- **基线**：FINS 收口后默认 `692 passed / 0 failed / 5 skipped`，`--opcua` `697 passed / 0 failed / 0 skipped`。工作区当前另有 4 条未提交 `value_struct/*`，含它们为 `696/701`。最终数字在 Task 8 重算，不以本节数字替代最终实测。
- **每任务先加断言、跑红，再实现、跑绿；每条新增断言独立扰动确认 FAIL，还原后再提交。**
- **扰动纪律**：改动前 `cp <file> /tmp/opencode/<name>.bak`；用 `python3` 断言 `s.count(old) == 1` 再替换；**禁止 `git checkout --` / `git reset --hard` 还原未提交文件**（工作区有用户未提交改动）。
- 每任务一个中文 commit，使用 `git commit -F <消息文件>`；不 push。
- 单用例硬超时 180s；`--filter` 只接受一个子串。

## 现状盘点（进入 Task 1 前的事实）

工作区（`net10-beta`，未提交）已存在下列实现，本计划**不重写**，只做测试加固、缺陷修复与集成：

| Wave | 已存在的文件 | 尚缺 |
|---|---|---|
| 1 | `EipConstants.CmdForwardOpen/CmdLargeForwardOpen/Connected*Item/Default*Bytes/MaxPacketBytes`；`EipEncap.BuildForwardOpen/ParseForwardOpenResponse/BuildSendUnitData/TryGetUnitDataSequence/CipPayloadOf(connected)`；`CipPath.PortSegment/SlotPortSegment` | 全部黄金帧/边界用例；`CipPath.Logical` 奇数长 EPATH 的字对齐缺口（见 Task 2、Task 6） |
| 2 | `CipService.MultipleService/ReadModifyWrite/GetInstanceAttributeList`；`CipMessage.BuildMultipleService/ParseMultipleServiceReply/BuildReadTagFragmented/BuildWriteTagFragmented/BuildMaskedWrite/BuildGetInstanceAttributeList`；`CipPath.Symbolic` 的 `.` 分段与数字位段 | 打包/逐项 status/分片/掩码/位段黄金帧；`Tag.DN` 走符号段的负例 |
| 3 | `Uic.Domain/ValueStruct.cs`、`CipStructCodec.cs`、`CipStructTemplateCache.cs` | 除 4 条 `value_struct/*` 外的模板解析/偏移/BOOL 位/STRING/编码用例 + 句柄三级解析用例 |
| 4 | `CipSymbolBrowser.cs`、`CipSymbolTree.cs`、`CipIdentity.cs` | 0x55 解析、权限枚举、树父子/懒加载、CRC 反查、身份友好名用例 |
| 5 | `AcdArchiveReader.cs`、`AcdSymbolTree.cs` | 合成最小 `.acd` 夹具 + 三段解析/维度/权限/负例；无公共构造器，测试须走 `Read(Stream)` |
| 6 | `EipCipBasics.Transport/Slot/LargePacket/PacketBytes`；`EipCipDaq` 连接、批量、结构体、位写；`EipCipBrowser` | 从站 0x54/0x5B/0x0A/0x52/0x53/0x4E/0x6C/0x6B/0x55 服务；真 TCP 回环；`transport/slot/largePacket` 标签用例 |

---

## Task 1：Wave 1 连接传输黄金帧（ForwardOpen / SendUnitData / Port Segment）

**Files:**
- Create: `tests/Uic.Tests/EipCip/EipConnectionCodecTests.cs`
- Modify: `tests/Uic.Tests/Program.cs`（注册）
- 被测（不改）：`src/Uic.Codec.EipCip/EipEncap.cs`、`EipConstants.cs`、`CipPath.cs`

- [ ] **Step 1: 写黄金帧红测**

注册以下用例（全部 `eip/` 前缀，沿用现有命名）：

```text
eip/forward_open_golden
eip/large_forward_open_golden
eip/forward_open_parses_response
eip/forward_open_rejects_bad_path
eip/send_unit_data_golden
eip/unit_data_sequence_roundtrip
eip/port_segment_golden
eip/slot_port_segment_golden
```

黄金帧口径（手算，逐字节断言）：

- 帧结构（两种帧 CIP 载荷都是 `1B 服务码 + 32B 参数 + 1B 路径字长 + 字对齐路径`，外层 `BuildSendRRData` 24B 头）：
  - 标准（0x54）32B 参数：`[0]=priority<<5|tick`、`[1]=timeoutMultiplier`、`[2..6]=O→T CID`、`[6..10]=T→O CID`、`[10]=timeoutExponent`、`[11..15]=O→T RPI(0)`、`[15..17]=O→T Size(2B)`、`[17]=timeoutExponent`、`[18..22]=T→O RPI(0)`、`[22..24]=T→O Size(2B)`、`[24..26]=VendorId`、`[26..28]=ProductCode(0)`、`[28][29]=Major/Minor(0)`、`[30..32]=保留(0)`。
  - 大包（0x5B）32B 参数：`[10]=timeoutExponent`、`[11..15]=O→T RPI(0)`、`[15..19]=O→T Size(4B)`、`[19]=timeoutExponent`、`[20..24]=T→O RPI(0)`、`[24..28]=T→O Size(4B)`、`[28..32]=PIN(4B)`。
  - 测试里用 `EipEncap.BuildForwardOpen(session, 0x0123456789ABCDEF, false, p)`（`p.ConnectionPath = SlotPortSegment(1, Logical(2,1))`、Size 500）取整帧，断言 24B 头 + 完整 CIP 载荷 hex；`SenderContext` 原样回显；标准/大包两帧长度相同，只有 Size 字段宽度与位置不同。
- 响应解析：手工拼 `D4 00 00 00 <O→T 4B> <T→O 4B> <O→T size 2B> <T→O size 2B> <seq 2B>`（16B CIP），断言 `ForwardOpenResult` 四个字段与 `SequenceNumber`；大包响应服务码改 `DB`、两个 Size 改 4B、路径尾追加 `seq`，共 18B；再喂一条 `status != 0` 的响应，断言抛 `DriverException` 且 `Kind == Protocol`。
- `BuildSendUnitData(session, ctx, cid, seq, cip, large:false)`：断言头 Command `0x0070`、地址项 `A1 00 04 00 <cid 4B>`、数据项 `B1 00 <2B 长度>` + `<seq 2B>` + `<CIP>`，且 `EipEncap.TryGetUnitDataSequence` 能读回同一序号；`large` 参数只为冻结签名保留，帧格式不变（断言两种取值产出相同字节）。喂 `SendRRData` 帧给 `TryGetUnitDataSequence` 断言 `false`。
- `CipPath.PortSegment(1, new byte[]{0x07})` → `11 07`（头 `(port<<4)|len`）；`SlotPortSegment(7, Logical(2,1))` → `11 07` + `20 02 24 01`，偶数长不补零；slot=0 也得 `11 00`。`PortSegment(0x10, {0x01})` → `F1 10 01 00`（扩展端口 + 奇长补零）；`WordSize` 对奇长路径抛 `Protocol`。

**RED:** 新文件先只写 `Register` 与空实现体，构建通过但测试运行报 `CheckFailedException`/`NotImplementedException`；确认失败原因是断言而不是编译错误。

- [ ] **Step 2: 用实现对齐**

以 `docs/superpowers/notes/2026-12-11-eip-cip-frozen-api.md` §2 为准核对 `EipEncap` 字段顺序；发现实现与手算不一致时**先改实现**（这些文件属于本补齐项目内的编解码核心），不得改黄金帧去迁就实现。

- [ ] **Step 3: 跑绿**

```bash
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter eip/forward_open
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter eip/send_unit_data
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter eip/port_segment
```

Expected：新增 8 条全绿；既有 `eip/*` 33 条不变。

- [ ] **Step 4: 独立扰动（逐条）**

1. 标准帧 Size 由 2B 写成 4B → 只跑 `eip/forward_open_golden`，确认 FAIL 后还原。
2. `BuildSendUnitData` 数据项序号改成「序号+1」→ 跑 `eip/unit_data_sequence_roundtrip`，确认 FAIL 后还原。
3. `SlotPortSegment` 的 port 由 1 改成 2 → 跑 `eip/slot_port_segment_golden`，确认 FAIL 后还原。

- [ ] **Step 5: build + commit**

完整 build 退出码 0；commit：`eip(codec): 补齐连接传输黄金帧用例`。

---

## Task 2：Wave 2 批量 / 分片 / 位寻址黄金帧

**Files:**
- Create: `tests/Uic.Tests/EipCip/CipBatchCodecTests.cs`
- Modify: `tests/Uic.Tests/Program.cs`
- 被测（不改）：`src/Uic.Codec.EipCip/CipMessage.cs`、`CipPath.cs`、`EipSymbolicParser.cs`

- [ ] **Step 1: 写红测**

```text
eip/multiple_service_golden
eip/multiple_service_parses_each_status
eip/multiple_service_rejects_truncated
eip/read_tag_fragmented_golden
eip/write_tag_fragmented_golden
eip/masked_write_golden
eip/get_instance_attribute_list_golden
eip/symbolic_bit_segment
eip/symbolic_mnemonic_bit_stays_symbol
```

断言要点：

- `BuildMultipleService`：断言 `0A 02 <count 2B> <每项长度 2B> <每项 CIP>`；3 项时逐字节核对长度前缀与偏移；空列表抛 `DriverException(Address)`。
- `ParseMultipleServiceReply`：构造「第 1 项 status `0x04`、第 2 项 `0x00` + 数据」的字节流，断言 `replies.Count==2`、`replies[0].Status==0x04`、`replies[1].Data` 原样，**不因首项失败丢后项**；声明长度超出缓冲区时抛 `DriverException(Protocol)`。
- Fragmented 读：`BuildReadTagFragmented(target, 250, 0x000001F4)` → 断言服务码 `0x52`、路径后 `elements 2B` + `byteOffset 4B`；写：`0x53` + `elements` + `offset` + `u16 type` + `u16 元素数` + 值字节（与 `BuildWriteTag` 的尾部口径一致）。
- `BuildMaskedWrite`：断言服务码 `0x4E`、`u16 type`、`u16 elements`、`u32 mask`、`u32 值`，且 `mask` 与值按调用参数原样小端。
- `BuildGetInstanceAttributeList`：断言 `0x55`、`u16 count`、属性号逐个 `u16`。
- `CipPath.Symbolic("Motor1.Run")` → 两段 `91 06 "Motor1" 91 03 "Run" 00`（每段奇数长各自补零）；`"Tag.0"` → `91 03 "Tag" 00 00`（BitSegment）；`"Tag.DN"` → 两段符号段（**不得**被数字规则误伤）；`"Tag.32"` → `00 20`（位段按 1 字节 0..255 约束）；`"Tag.256"` 抛 `DriverException(Address)`。

**RED:** 先写用例，确认运行红；新 public API 缺失时只在测试侧补最小 stub，绿前必须换成真实现。

- [ ] **Step 2: 对齐实现**

`CipMessage` 的 Fragmented 写尾部顺序若与 `BuildWriteTag` 不一致，以 pycomm3 口径为准改实现并回填 spec §4；`CipPath.Symbolic` 的数字判定必须是「最后一段且 0..31」，不是任意数字段。

- [ ] **Step 3: 跑绿 + 扰动**

跑 `--filter eip/multiple_service`、`eip/fragmented`、`eip/masked_write`、`eip/symbolic`。扰动：

1. `ParseMultipleServiceReply` 遇首项非 0 直接返回 → `eip/multiple_service_parses_each_status` FAIL。
2. 位段上限由 255 改 15 → `eip/symbolic_bit_segment` FAIL。
3. Fragmented 写 offset 用元素数而非字节数 → `eip/write_tag_fragmented_golden` FAIL。

- [ ] **Step 4: build + commit**

commit：`eip(codec): 补齐批量分片与位寻址黄金帧用例`。

---

## Task 3：Wave 3 UDT 模板解析与结构体编解码

**Files:**
- Modify: `tests/Uic.Tests/EipCip/ValueStructTests.cs`（保留现有 4 条）
- Create: `tests/Uic.Tests/EipCip/CipStructCodecTests.cs`
- Modify: `tests/Uic.Tests/Program.cs`
- 被测（不改）：`src/Uic.Codec.EipCip/CipStructCodec.cs`、`CipStructTemplateCache.cs`、`src/Uic.Domain/ValueStruct.cs`

- [ ] **Step 1: 写红测**

```text
value_struct/nested_and_ordinal_lookup
eip/struct_template_parses_members
eip/struct_template_bool_alias_bit
eip/struct_template_string_0fce
eip/struct_decode_scalars_by_offset
eip/struct_decode_bool_bit_and_array
eip/struct_encode_roundtrip_is_byte_exact
eip/struct_encode_rejects_unknown_member
eip/struct_handle_resolve_three_levels
eip/struct_handle_resolve_fails_loudly
```

构造 0x6C 响应（`GetInstanceAttributeList` 形态）：属性 1=StructureHandle、2=StructureSize、4=memberCount、5=member list 字节块；成员条目按「2B type + 4B offset + 1B info + 1B nameLen + name + 补 0 对齐」手算。断言：

- `ParseTemplate` 的 `StructureSize`、成员数、每个成员 `Name/RawType/BitOffset/BitLength/DataType`；内建 STRING 成员位长 `704`、`BitLength = 88*8`；BOOL 位成员 `BitLength = 1` 且 `BitOffset = 字节偏移*8 + info 低 3 位`。
- `Decode`：手工拼 `INT@0 / DINT@4 / REAL@8 / BOOL@12.0 / BOOL@12.1 / STRING@32`，断言逐成员值与类型；`ValueStruct` 保序（Ordinal）。
- `Encode(Decode(bytes))` 必须**逐字节相等**（含 BOOL 位打包与 STRING 长度字节 + 补零）；未知成员抛 `DriverException(Address)`。
- 句柄三级解析：① `Put(0x0FCE, stringTemplate)` 后 `TryResolve(instanceId:0x1234, name:"X", crc:0x0FCE)` 命中；② `Put(0x0102, t)` 后 `TryResolve(0x0102, ..., 0xFFFF)` 命中；③ 通过 `CipSymbolRegistry.Register` 登记 `CRC→实例号` 后 `TryResolve` 命中；三级全失败抛 `DriverException` 且消息含 tag 名与 crc。

- [ ] **Step 2: 对齐/修实现**

BOOL 别名位、STRING 0x0FCE、member 条目对齐三处最易错；以 spec §4 与 `CipStructCodec` 文档注释为准。发现 `CipStructCodec` 与 `Encode/Decode` 不自洽时改实现（而非放宽断言）。

- [ ] **Step 3: 跑绿 + 扰动**

```bash
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter value_struct/
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter eip/struct_
```

扰动：

1. 成员位偏移少乘 8 → `eip/struct_decode_bool_bit_and_array` FAIL。
2. STRING 位长由 704 改 640 → `eip/struct_template_string_0fce` FAIL。
3. `Encode` 的 DINT 偏移写 0 而非模板值 → `eip/struct_encode_roundtrip_is_byte_exact` FAIL。

- [ ] **Step 4: build + commit**

commit：`eip(codec): 补齐 UDT 模板与结构体编解码用例`（把现有 4 条 `value_struct/*` 一并纳入本提交）。

---

## Task 4：Wave 4 在线变量树与 CIP 身份

**Files:**
- Create: `tests/Uic.Tests/EipCip/CipSymbolTreeTests.cs`
- Modify: `tests/Uic.Tests/Program.cs`
- 被测（不改）：`CipSymbolBrowser.cs`、`CipSymbolTree.cs`、`CipIdentity.cs`

- [ ] **Step 1: 写红测**

```text
eip/symbol_attribute_list_parses
eip/symbol_external_access_maps
eip/symbol_tree_builds_parents
eip/symbol_tree_lazy_children
eip/symbol_crc_reverse_lookup
eip/identity_short_description_fallback
```

- 0x55 回包：`u16 count` + 每项 `u16 typeCode + u16 instanceId + u16 nameLen + name` + `u16 externalAccess`；断言 `CipSymbolNode.FullName/Name/InstanceId/TypeCode/Access`，属性集 `{1,2,3,5,6,8,10}` 的解析对缺失属性容错（缺 10 → `Unknown`，不抛）。
- `ParseExternalAccess`：`0=ReadWrite / 2=ReadOnly / 3=None`，`1/255/其它=Unknown`（不得把未知猜成 ReadWrite/ReadOnly）。
- `CipSymbolTree.Add`：`A.B.C` 自动建 `A`、`A.B` 占位父节点（`Loaded=false`）；真实父节点后到会替换占位并迁移子节点；重复 Add 用后到节点替换（同一父下不出现两份）。
- CRC 反查：`CipSymbolRegistry.Register(node)` 后 `TryResolveByCrc/TryResolveByName` 命中；`Clear()` 后不命中。
- `CipIdentity.ShortDescription`：已知 vendor/device type 返回友好名；未知 code 回退 `"Vendor 0x…"`/`"Device 0x…"` 风格且不抛。

- [ ] **Step 2: 跑绿 + 扰动**

跑 `--filter eip/symbol_`、`eip/identity_`。扰动：

1. 外部访问映射把 `2` 判成 `ReadOnly` → `eip/symbol_external_access_maps` FAIL。
2. 树 `Add` 不建父节点 → `eip/symbol_tree_builds_parents` FAIL。
3. 未知 vendor 抛异常 → `eip/identity_short_description_fallback` FAIL。

- [ ] **Step 3: build + commit**

commit：`eip(codec): 补齐在线变量树与身份解析用例`。

---

## Task 5：Wave 5 `.acd` 离线解析

**Files:**
- Create: `tests/Uic.Tests/EipCip/AcdArchiveTests.cs`
- Modify: `tests/Uic.Tests/Program.cs`
- 被测（不改）：`AcdArchiveReader.cs`、`AcdSymbolTree.cs`

- [ ] **Step 1: 造夹具（测试内生成，不落二进制）**

在 `TestContext.TempFile("sample.acd")` 内按三段手写：

1. 文本头（任意 ASCII，含 `RSLogix` 标记即可）；
2. 文件数据区：`TagInfo.XML`（UTF-16 LE，根 `LogixTagInfo`，两层嵌套标签 + `Dimensions` 属性）、`Comps.Dat`（含 `RxTag` 标记 + `u16@48` 权限值）；
3. 尾表：每条 528B = 520B UTF-16 文件名 + `u32 长度` + `u32 偏移`。

- [ ] **Step 2: 写红测**

```text
acd/reads_tag_xml_tree
acd/reads_external_access_comps
acd/reads_legacy_v20_access
acd/rejects_truncated_archive
```

断言 `AcdSymbolTree.TryFind("Program:Main.Unit1")` 的 `DataType/Dimensions/Access`；只信 XML 的维度（Comps 里冲突维度不采信）；截断尾表/偏移越界抛 `DriverException(Protocol)` 而非 `IndexOutOfRange`。

- [ ] **Step 3: 跑绿 + 扰动**

扰动：`Comps.Dat` 权限偏移由 48 改 0x21E → `acd/reads_external_access_comps` FAIL；`TagInfo.XML` 解码由 UTF-16 改 UTF-8 → `acd/reads_tag_xml_tree` FAIL。

- [ ] **Step 4: build + commit**

commit：`eip(codec): 补齐 .acd 离线工程解析用例`。

---

## Task 6：从站服务补齐（0x54/0x5B/0x0A/0x52/0x53/0x4E/0x6C/0x6B/0x55）

**Files:**
- Modify: `src/Uic.Sim.EipCip/EipSlaveHandler.cs`
- Modify: `src/Uic.Sim.EipCip/EipSlaveModel.cs`
- Test: `tests/Uic.Tests/EipCip/EipSlaveTests.cs`（追加）

- [ ] **Step 1: 写从站红测**

```text
eip/slave_multiple_service_reads_each_item
eip/slave_multiple_service_reports_item_status
eip/slave_fragmented_read_and_write
eip/slave_masked_write_bit
eip/slave_template_and_symbol_list
eip/slave_forward_open_and_unit_data
```

- [ ] **Step 2: model 扩展**

`EipSlaveModel` 增加：结构体模板表（`handle → 成员定义`，供 0x6C 与结构体标签读写）、符号表（`name → instanceId/type/access`，供 0x6B）、`RequestCount` 之外的 `SequenceGuard`（记录最近 O→T 序号，供回环断线错位用例）。所有新增状态用 `ConcurrentDictionary`/`Interlocked`，与现有线程模型一致。

- [ ] **Step 3: handler 扩展**

- `0x0A`：按 `u16 count` 逐项解析内嵌 CIP，逐项回 `status + data`；单条路径错只影响该项。
- `0x52/0x53`：按 `byteOffset` 切片；越界回 `0x03`；写后按片更新标签字节。
- `0x4E`：读宿主 DINT/DWORD → `(old & ~mask) | (value & mask)` 写回。
- `0x6C`：按 handle 回 `StructureSize/memberCount/member list`（与 Task 3 夹具同一口径，但由 model 动态生成）。
- `0x6B`：回属性列表 `{1,2,3,5,6,8,10}`，8=`u16 externalAccess`。
- `0x55`：解析 class/instance/attribute 列表，用于模板与符号；路径奇长时按字对齐读取（与驱动 `BuildPaddedInstanceAttributeList` 对齐）。
- `0x54/0x5B`（经封装层 `EipTcpSlaveServer`）：返回协商 CID/Size/起始序号；`SendUnitData` 回包原样回显序号；序号不匹配时按测试开关丢帧或延迟（故障注入）。

- [ ] **Step 4: 跑绿 + 扰动**

先只跑 handler 单测（不启服务）：

```bash
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter eip/slave_
```

扰动：0x0A 首项失败即整包失败 → `eip/slave_multiple_service_reports_item_status` FAIL；0x53 忽略 offset → `eip/slave_fragmented_read_and_write` FAIL；0x4E 未做掩码直接赋值 → `eip/slave_masked_write_bit` FAIL。

- [ ] **Step 5: build + commit**

完整 build 退出码 0；commit：`eip(sim): 从站补齐批量分片掩码与变量树服务`。

---

## Task 7：驱动集成与真 TCP 回环

**Files:**
- Modify: `tests/Uic.Tests/EipCip/EipCipLoopbackTests.cs`、`EipDriverTests.cs`
- Modify: `tests/Uic.Tests/Program.cs`（如新增测试类）
- 被测（不改）：`EipCipDaq.cs`、`EipCipBasics.cs`、`EipCipBrowser.cs`

- [ ] **Step 1: 写红测**

```text
eip/basics_reads_transport_slot_large_packet
eip/connected_transport_round_trips
eip/connected_large_packet_falls_back
eip/batch_read_splits_and_merges
eip/struct_round_trips_over_tcp
eip/bit_write_uses_masked_write
eip/browse_online_tree_and_describe
eip/connected_sequence_resync_after_reconnect
```

- [ ] **Step 2: 实现缺口**

- `EipCipBasics` 标签解析：`transport=connected|unconnected`（其它值抛 `DriverException.Address`）、`slot=0..255`、`largePacket=true|false`。
- `EipCipDaq`：`OpenConnectionAsync` 失败回退链、`_packetBytes` 协商、`ReadGroupDispatchAsync` 批量降级、`ToReadResultAsync` 结构体句柄、`WriteStructAsync`、`TryBitAddress` + `BuildMaskedWrite` 位写（读-改-写）、`SendUnitDataAsync` 序号错位续等。
- `EipCipBrowser.LoadOnlineAsync` 懒加载与 `Describe` 文本。

- [ ] **Step 3: 回环跑绿**

用 `EipTcpSlaveServer` 真监听 127.0.0.1:0 起从站，`EipCipDaq` 真建 TCP：

```bash
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter eip/connected_
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter eip/batch_read
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter eip/struct_round_trips_over_tcp
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter eip/browse_online
```

- [ ] **Step 4: 扰动**

1. `SendUnitDataAsync` 序号固定不发自增 → `eip/connected_sequence_resync_after_reconnect` FAIL（错位帧）。
2. 批量预算溢出不分批 → `eip/batch_read_splits_and_merges` FAIL。
3. 位写不走 0x4E 而整字节写 → `eip/bit_write_uses_masked_write` FAIL（相邻位被清）。
4. `LargePacket` 失败不回退 → `eip/connected_large_packet_falls_back` FAIL。

- [ ] **Step 5: 全量 eip 回归 + commit**

```bash
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --filter eip/
```

Expected：`eip/*` 全绿（含 Task 1–6 新增）。commit：`eip(driver): 接入连接传输批量与结构体读写`。

---

## Task 8：文档基线与全量回归

**Files:**
- Modify: `dotnet/docs/protocol-status.md`（§1 表、§2.6）
- Modify: `dotnet/docs/configuration.md`（EIP `transport`/`slot`/`largePacket`）
- Modify: `dotnet/docs/architecture.md`、`implementation-notes.md`、`README.md`（能力描述）
- Modify: `dotnet/docs/testing.md`（基线 + `eip/*` 明细）
- Modify: `dotnet/docs/requirements-traceability.md`（FR-COL-14/15）
- Modify: `docs/superpowers/specs/2026-12-11-ethernet-ip-cip-completion.md`（构建状态与验收口径更正）

- [ ] **Step 1: 实测基线**

```bash
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --opcua
./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests --list | grep -c '^eip/'
```

记录 passed/failed/skipped 与 `eip/*` 条数；默认与 `--opcua` 两次都要留输出。

- [ ] **Step 2: 能力表据实重算**

- `protocol-status.md` §2.6 移除已解禁项：Connected 传输、结构体/UDT、在线符号发现、分片读写、批量读、位写；保留「明确不支持」：Class 1 I/O、CIP Security、第三方库。
- `configuration.md` 增补 `transport`（缺省 `unconnected`）、`slot`（0=本地）、`largePacket`（4000B，失败回退 500B）与示例。
- `testing.md` 加「子项目 3 · EtherNet/IP + CIP 补齐」小节：黄金帧/回环/扰动证据用例名 + 新基线。
- `requirements-traceability.md` 更新 FR-COL-14/15 的覆盖用例与基线数字。

- [ ] **Step 3: 一致性校验**

```bash
cd /home/wanli/workspace/uic-net10
git diff --check
```

用脚本核对文档中出现的 `eip/*` 用例名与 `--list` 双向无悬空、无遗漏。

- [ ] **Step 4: 最终提交**

commit：`eip(docs): 同步补齐能力表与测试基线`。

---

## 收尾检查

- [ ] 6 Wave 全部有对应用例；`--filter eip/` 全绿，且默认/`--opcua` 全量 failed=0。
- [ ] 每条新增断言都有一次「改坏 → 只跑相关用例 FAIL → 还原」记录。
- [ ] 工作区只剩预期改动（用户未提交的 EIP/CIP 文件全部纳入本项目提交，不留半成品）。
- [ ] 未 push；`net10-beta` 保留。
- [ ] `git log --oneline` 每个任务一个中文 commit。
