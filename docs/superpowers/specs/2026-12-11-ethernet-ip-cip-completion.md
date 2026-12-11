# EtherNet/IP + CIP 补齐（6 Wave）· 正式补齐 spec

> 状态：可评审稿（搭建在已冻结公共 API 契约之上，供实现与验收共同参照）。
> 作者席位：EIP-文档基线 ｜ 日期：2026-12-11 ｜ correlationId：`eip-cip-completion-20261211`
> 本文件为**补齐方案的唯一评审入口**：6 Wave 的范围与依赖、文件所有权、冻结 API 引用、
> 验收纪律、风险与全局约束均在此收口。编码期间若本 spec 与源码冲突，以
> `docs/superpowers/notes/2026-12-11-eip-cip-frozen-api.md`（冻结签名基准）和真机/参考实现为准，
> 并同步回填本文件。

## 0. 上位依据与文档关系

| 文档 | 角色 |
|---|---|
| `docs/superpowers/specs/2026-12-09-ethernet-ip-cip-design.md` | v1 设计稿：范围、帧口径、地址/类型/status、从站、测试纪律 |
| `docs/superpowers/plans/2026-12-09-ethernet-ip-cip.md` | v1 实现计划：任务 1–7、黄金帧工作表、依赖顺序 |
| `docs/superpowers/notes/2026-12-09-cip-golden-frames.md` | 黄金帧落地脚手架（参考实现 hex 待回填） |
| `docs/superpowers/notes/2026-12-11-eip-cip-frozen-api.md` | **冻结公共 API 契约（本 spec 的签名基准）** |
| 本文件 | 6 Wave 补齐的正式评审 spec（范围/依赖/所有权/验收/风险） |

v1 设计稿的「明确不支持」项（Class 1 I/O、Connected 传输、CIP Security、结构体/UDT、
在线符号发现）在本轮补齐中**逐项解禁**，解禁范围由 §2 的 6 Wave 界定；未列入 Wave 的仍保持不支持。

---

## 1. 目标与非目标

### 1.1 目标

在 v1 已落地的 EtherNet/IP + CIP 主站（unconnected SendRRData / UCMM、标量 + 数组、方言寻址、
进程内从站回环）之上，补齐三类能力：

1. **连接传输与批量/位寻址**：ForwardOpen/LargeForwardOpen 连接的建立与序号回显、
   MultipleService(0x0A) 批量打包、ReadTagFragmented/WriteTagFragmented 分片、
   ReadModifyWrite(0x4E) 位写、符号路径 `.` 分段与 `Tag.0`/`Tag.DN` 位段。
2. **结构化数据**：UDT 模板解析与结构体整体读写（`ValueStruct`）、在线符号树浏览、
   `.acd` 离线工程文件解析（类型/维度/权限）。
3. **驱动与仿真闭环**：连接/槽号/大包配置、结构体读写与 Browse 服务接入驱动；
   从站补对应服务，黄金帧 + 真 TCP 回环 + 扰动测试齐全；文档基线与能力表据实同步。

### 1.2 非目标（本轮仍明确不支持）

- Class 1 I/O 连接（RPI 周期订阅/生产者-消费者）——本轮只补 Class 3 显式信息连接传输。
- CIP Security / TLS on 44818。
- 不引任何第三方 EtherNet/IP 库、不引 Snet NuGet 包；不碰引擎/缓存/北向/UI。
- 离线 `.acd` 解析只用于类型/维度/权限，**不伪造在线过程值**。

---

## 2. 六 Wave 范围与依赖图

### 2.1 Wave 一览

| Wave | 主题 | 主要交付 | 主责席位 | 对应任务 | 关键产出文件（节选） |
|---|---|---|---|---|---|
| Wave 1 | 连接传输地基 | ForwardOpen / LargeForwardOpen 组帧与响应解析、SendUnitData 地址项+数据项+序号、TryGetUnitDataSequence、slot 的 Port Segment | EIP-编解码核心 | t3 | `EipConstants.cs`、`EipEncap.cs`、`CipPath.cs` |
| Wave 2 | 批量打包与位寻址 | MultipleService(0x0A) 打包与逐内嵌错误拆解、ReadTagFragmented/WriteTagFragmented(0x52/0x53)、ReadModifyWrite(0x4E) 位写、符号路径 `.` 分段与 `Tag.0`/`Tag.DN` 位段 | EIP-编解码核心 | t3 | `CipMessage.cs`、`EipSymbolicParser.cs` |
| Wave 3 | 值模型 + UDT 结构体 | `ValueStruct` 结构体值类型；Template Object(0x6C) 解析、按偏移编解码、句柄三级解析 | EIP-值模型 → EIP-编解码进阶 | t4 → t5 | `Uic.Domain/ValueStruct.cs`、`CipStructCodec.cs`、`CipStructTemplateCache.cs` |
| Wave 4 | 在线变量树 | Symbol Object(0x6B) 属性枚举、ExternalAccess、符号树懒加载、CIP 身份友好名 | EIP-编解码进阶 | t5 | `CipSymbolBrowser.cs`、`CipSymbolTree.cs`、`CipIdentity.cs` |
| Wave 5 | .acd 离线解析 | .acd 三段解析、TagInfo.XML 递归展开、Comps.Dat 权限 | EIP-编解码进阶 | t5 | `AcdArchiveReader.cs`、`AcdSymbolTree.cs` |
| Wave 6 | 集成 · 仿真 · 文档 | 驱动接入连接/批量/结构体/Browse；从站补服务；黄金帧+回环+扰动测试；文档基线与能力表同步 | EIP-驱动集成 / EIP-仿真测试 / EIP-文档基线 | t6 / t7 / t8 | `EipCipBasics.cs`、`EipCipDaq.cs`、`EipCipBrowser.cs`、`EipSlave*.cs`、`dotnet/tests/.../EipCip/`、`dotnet/docs/*` |

> Wave 6 是三席并行收口：驱动（t6）与仿真（t7）完成并各自交付证据后，文档基线（t8）
> 才能据实重算三处基线数字；t8 的看门依赖为 `eip-driver` 与 `eip-simtest`。

### 2.2 依赖图

```
              eip-contract（t9 冻结 API，已完成）
                     │
        ┌────────────┴────────────┐
        │                         │
        ▼                         ▼
 eip-codec-core              eip-domain
  (t3 Wave1+2)          (t4 Wave3 前置 ValueStruct)
        │                         │
        │                         ▼
        │                  eip-codec-adv
        │                  (t5 Wave3/4/5)
        │                         │
        └────────┬────────────────┘
                 ▼
         eip-driver（t6 Wave6）
                 │
                 ▼
         eip-simtest（t7 Wave6）
                 │
                 ▼
      eip-docs-sync（t8 Wave6，据实重算基线）
```

Task board 看门关系：

- `t3`、`t4` 仅依赖 `eip-contract`；
- `t5` 依赖 `eip-contract` + `eip-domain`；
- `t6` 依赖 `eip-codec-core` + `eip-codec-adv` + `eip-domain`；
- `t7` 依赖 `eip-codec-core` + `eip-codec-adv` + `eip-driver`；
- `t8` 依赖 `eip-driver` + `eip-simtest`。

---

## 3. 文件所有权表（一个文件一个 owner）

> 硬规则：**一个文件只有一个 owner**。跨文件需求先 `MessageColleague` 找 EIP-总领裁决，
> 禁止越界修改。下表与冻结契约 §9 一致，是唯一权威清单。

| 席位 | 独占文件 |
|---|---|
| EIP-总领 | `docs/superpowers/notes/2026-12-11-eip-cip-frozen-api.md`（只读基准） |
| EIP-文档基线 | `docs/superpowers/specs/2026-12-11-ethernet-ip-cip-completion.md`、`dotnet/docs/{protocol-status,configuration,architecture,implementation-notes,testing,requirements-traceability}.md`、`README.md` |
| EIP-编解码核心 | `EipConstants.cs`、`EipEncap.cs`、`CipPath.cs`、`CipMessage.cs`、`CipStatus.cs`、`EipAddress.cs`、`EipSymbolicParser.cs` |
| EIP-值模型 | `Uic.Domain/ValueStruct.cs`（新建） |
| EIP-编解码进阶 | `CipTypes.cs` + 新增 `CipStructCodec.cs`、`CipStructTemplateCache.cs`、`CipSymbolBrowser.cs`、`CipSymbolTree.cs`、`CipIdentity.cs`、`AcdArchiveReader.cs`、`AcdSymbolTree.cs` |
| EIP-驱动集成 | `EipCipBasics.cs`、`EipCipDaq.cs`、新增 `EipCipBrowser.cs` |
| EIP-仿真测试 | `EipSlaveHandler.cs`、`EipSlaveModel.cs`、`dotnet/tests/Uic.Tests/EipCip/` 下全部文件 |

---

## 4. 冻结公共 API（引用并复述要点）

**规范来源（唯一）**：`docs/superpowers/notes/2026-12-11-eip-cip-frozen-api.md`，由 EIP-总领独占，各席位只读。
**公共签名变更必须先 `MessageColleague` 找 EIP-总领裁决**；私有实现与文件内类型细节自由。
下面按模块复述要点，签名细节以规范来源为准，不在本 spec 重抄全量代码。

| 模块（owner） | 冻结要点 |
|---|---|
| `EipConstants`（核心） | 新增 `CmdForwardOpen=0x54`、`CmdLargeForwardOpen=0x5B`、`ConnectedAddressItem=0x00A1`、`ConnectedDataItem=0x00B1`；包大小 `DefaultPacketBytes=500` / `LargePacketBytes=4000` / `MaxPacketBytes=65535`。 |
| `EipEncap`（核心） | `ForwardOpenParams` / `ForwardOpenResult` 两个 record struct；`BuildForwardOpen`（large 决定 2B/4B Size 与服务码）、`ParseForwardOpenResponse`、`BuildSendUnitData`（地址项 `0x00A1`+4B CID，数据项 `0x00B1`+2B 序号+CIP）、`TryGetUnitDataSequence`、`CipPayloadOf`。 |
| `CipPath`（核心） | `PortSegment`（port≤0xF 单字节头，>0xF 扩展端口；段长奇数补零字对齐）、`SlotPortSegment`（背板 port=1，linkAddress=slot 单字节）。 |
| `CipService` / `CipMessage`（核心） | 服务码 `MultipleService=0x0A`、`ReadModifyWrite=0x4E`、`GetInstanceAttributeList=0x55`；`EmbeddedReply`、`BuildMultipleService`、`ParseMultipleServiceReply`（**逐内嵌项保留 status，不因首项失败丢其余**）、Fragmented 读/写、`BuildMaskedWrite`、`BuildGetInstanceAttributeList`。 |
| `CipStructCodec` / `CipStructTemplateCache`（进阶） | `CipStructMember` / `CipStructTemplate`；`ParseTemplate`（0x6C 响应）、`Decode`/`Encode`（偏移、BOOL 位打包、STRING 0x0FCE、按官方 StructureSize 对齐）；缓存句柄三级解析（缓存→实例号→符号树反查 CRC），全失败抛明确 `DriverException`。 |
| `CipSymbolBrowser` / `CipSymbolTree` / `CipIdentity`（进阶） | `SymbolExternalAccess`、`CipSymbolNode`；`ParseInstanceAttributeList`（0x55，属性集 `{1,2,3,5,6,8,10}`）、`ParseExternalAccess`、`ShortDescription`（未知回退 RSLinx 风格）。 |
| `AcdArchiveReader` / `AcdSymbolTree`（进阶） | `AcdTagInfo`；`Read(path)/Read(stream)`；.acd 三段（文本头/gzip 1F8B 数据区/528B 尾表）、TagInfo.XML(UTF-16) 递归展开、数组维度只信 XML、权限取 `Comps.Dat` RxTag `u16@48` 与 v20 `u16@0x21E`。 |
| `ValueStruct`（值模型） | `Uic.Domain.ValueStruct`：`Members`、`Create`、`TryGet`、索引器；只承载「成员名→DataValue」，不引入新标量、不写第二份字节序。 |

---

## 5. 验收纪律

四道关卡按序执行，**任一关不过不得宣称完成**：

1. **手算黄金帧逐字节断言**：每条新增帧先按协议口径手算 hex，与 codec 产出逐字节比对；
   符号段长度、类型标记、序号、Port Segment 等易错字段必须落到字节级用例。
2. **真 TCP/UDP 回环**：用真从站 + 真驱动跑批量读、结构体往返、位写、变量树、断线序号错位，
   不用 mock 传输替代（沿用 MC 回环纪律）。
3. **扰动测试**：每处实现改坏 → 只跑相关用例确认 **FAIL** → 还原 → 再确认 GREEN。
   至少覆盖：服务码、类型标记、符号段长度、序号、status 分类、位掩码、模板偏移。
4. **基线重算**：t8 在 t6/t7 完成后，据实重算 `protocol-status.md`、
   `requirements-traceability.md`、`testing.md` 三处基线数字（含能力表与证据用例名），
   把重算口径写进文档。

**构建验证状态**：本机 SDK 已是 `10.0.405`，可正常编译 `net10.0`（增量构建约 26–45 s，
全量约 4.5 min）。交付证据 = 构建通过 + 全量测试实跑 + 扰动记录：默认 748 passed / 5 skipped，
`--opcua` 753 passed，`eip/*` 83 条全绿。

---

## 6. 风险

| 风险 | 说明 | 缓解 |
|---|---|---|
| Gitee 驱动 GPLv3 | 若直接引入 Gitee 上的 EtherNet/IP 驱动实现，其 GPLv3 许可会污染本项目许可。 | 全程纯自研，不引任何第三方 EtherNet/IP 库/源码；只参考公开协议规范与参考实现 hex。 |
| 仅 SoftLogix5800 v21.11 实测 | 当前真机验证只覆盖单一型号/固件，ControlLogix/CompactLogix/PLC-5/SLC 500 的行为差异未实机确认。 | 未知型号按协议规范实现并标注「未在真机验证」；黄金帧以参考实现对齐，能力表如实写明实测范围。 |
| 无变量树冷读时 UDT 协议层不可解 | 离线/冷启动拿不到在线符号树，UDT 的结构体类型无法从协议层自描述还原。 | 依赖 `.acd` 离线解析提供类型/维度/权限；拿不到离线工程时明确报「结构体类型不可解」，不伪造过程值。 |
| SDK 版本 | 早期基线时本机 `dotnet 8.0.401` 与目标 net10.0 不匹配，无法编译。 | 现已升级到 SDK `10.0.405`，构建与全量测试均在本机实跑通过（增量约 26–45 s，全量约 4.5 min）。 |

---

## 7. 全局硬约束

1. 一个文件只有一个 owner；跨文件需求走 `MessageColleague` 找 EIP-总领协调，禁止越界修改。
2. 本机 SDK `10.0.405`，目标 `net10.0`，可正常编译（增量约 26–45 s，全量约 4.5 min）；
   交付证据 = 构建通过 + 全量测试实跑 + 手算黄金帧 + 扰动记录，不得假称通过。
3. **重连退避复用** `Uic.Engine/DeviceActor.cs:389` 的 `ScheduleMath.Backoff`，
   **驱动层禁止另起重连线程**。
4. 命名空间：codec 侧均为 `Uic.Codec.EipCip`，值模型为 `Uic.Domain`；风格沿用现有
   `EipConstants/EipEncap/CipPath/CipMessage/CipTypes`：小端、纯函数无 IO、record struct 承载解析结果、
   错误统一 `DriverException(ErrorKind, protocol, op, msg)`。
5. 所有沟通使用简体中文。

---

## 8. 交付物与检查清单

- [ ] 6 Wave 全部实现，且每个文件仅由 §3 表中的一个 owner 修改。
- [ ] 冻结 API 未被擅自改动（变更均经 EIP-总领裁决）。
- [ ] 每条新增帧有手算黄金帧逐字节断言。
- [ ] 真 TCP/UDP 回环覆盖批量读、结构体往返、位写、变量树、断线序号错位。
- [ ] 扰动测试逐项「改坏 → FAIL → 还原 → GREEN」留痕。
- [ ] `protocol-status.md` §2.6 移除「明确不支持」对应项、能力表与证据用例名更新。
- [ ] `configuration.md` 同步 `transport` / `slot` / `largePacket` 配置。
- [ ] `protocol-status.md`、`requirements-traceability.md`、`testing.md` 三处基线数字据实重算（748/753，`eip/*` 83 条）。
- [ ] 构建与全量测试在本机（SDK `10.0.405`）实跑通过，不假称。
