# 设计：Siemens Fetch/Write（`siemens-fetch-write`）

> 状态：待评审 → 待 plan。
> 上位依据：`docs/plc-vendor-gap-assessment.md` §5 第 4 条「建议新增 P2」、
> `docs/snet-integration-assessment.md`（`Snet.Siemens` 缺 FetchWrite）。
>
> **协议事实出处（逐字节核对，不臆造）**：
> 1. **SIMATIC NET NCM S7 for Industrial Ethernet**，`C79000-G8976-C129-06`，
>    Appendix C *Linking to Other Systems with FETCH/WRITE*，p.211–214
>    （帧结构表 p.212–213、Parameter Values 表 p.214）。
> 2. **Entry-ID 23592043 V2.2**《FETCH/WRITE service in an S7-300/400 CPU via the
>    integrated Ethernet interface》，FB210/220，2010-10，§3.2.1–§3.2.5。
> 3. TIA 手册 *Linking to other systems with FETCH/WRITE*（CP1543-1）Parameter values 表。
>
> 三份来源在帧布局上完全一致；差异只在「各区最大长度」（随 CPU/CP 型号变），
> 本文按 §1.4 处理。

## 1. 目标与边界

### 1.1 为什么做

Fetch/Write 是 Siemens 的 16 字节定长头极简帧协议，承载于**普通 TCP**，是「老 S7-300/400 +
CP 模块（CP343-1 / CP443-1）」现场**唯一的接法**——这类 CP 上的 S7comm 是被动连接（只做
server，拒绝 COTP 连接请求），`s7` 主站连不上。协议数 22 → 23。

### 1.2 承载与通信模型

- **普通 TCP**：16 字节头直接上线，**无 TPKT、无 COTP、无 RFC1006**。
- 默认端口 **102**，可经设备标签 `port` 覆盖（协议本身不约束端口）。
- **严格一问一答**：无握手、无连接建立、无 PDU 引用号、无帧序号（偏移 3 恒为 `0x01`，
  请求与应答同值，**不能用于配对**）。一条连接上并发发帧必然错位。
- 无校验和：帧完整性由 TCP 保证。分帧依据 = 16 字节定长头 + **从已发请求推导**的数据区长度。

### 1.3 帧布局（逐字节）

#### 请求帧（16 字节头 + 可选数据）

| 偏移 | 字段 | 值 | 出处 |
|------|------|-----|------|
| 0 | System ID | `"S"` = `0x53` | p.212/213 |
| 1 | | `"5"` = `0x35` | p.212/213 |
| 2 | Length of header | `16d` = `0x10` | p.212/213 |
| 3 | ID OP code | `0x01` | p.212/213 |
| 4 | Length OP code | `0x03` | p.212/213 |
| 5 | OP code | `0x05`=FETCH（读）、`0x03`=WRITE（写） | p.212/213 |
| 6 | ORG field | `0x03` | p.212/213 |
| 7 | Length ORG field | `0x08` | p.212/213 |
| 8 | ORG ID | `01`=DB、`02`=M、`03`=PII、`04`=PIQ | p.214 |
| 9 | DBNR | DB 号（1..255）；M/I/Q 无关，发 `0` | p.214 |
| 10–11 | Start address | **大端**；DB=DW 字号、M/I/Q=字节号 | p.214 |
| 12–13 | Length | **大端**；DB=**字**、M/I/Q=**字节** | p.214 |
| 14 | Empty field | `0xFF` | p.212/213 |
| 15 | Length empty field | `0x02` | p.212/213 |
| 16.. | Data | 仅 WRITE：待写字节（"Data up to 64 K"）；FETCH 无此段 | p.212 |

#### 响应帧（16 字节头 + 可选数据）

| 偏移 | 字段 | 值 | 出处 |
|------|------|-----|------|
| 0–1 | System ID | `"S5"` | p.212/213 |
| 2 | Length of header | `0x10` | p.212/213 |
| 3 | ID OP code | `0x01` | p.212/213 |
| 4 | Length OP code | `0x03` | p.212/213 |
| 5 | OP code | `0x06`=FETCH 应答、`0x04`=WRITE 应答 | p.212/213 |
| 6 | Ack field | `0x0F` | p.212/213 |
| 7 | Length ack field | `0x03` | p.212/213 |
| 8 | **Error field** | 见 §1.5 | p.212/213 |
| 9 | Empty field | `0xFF` | p.212/213 |
| 10 | Length empty field | `0x07`（**注意：请求头此位是 `0x02`**） | p.212/213 |
| 11–15 | free | **不校验**（原文 "free"） | p.212/213 |
| 16.. | Data | 仅 FETCH 且 `Error field = 0`：读回字节（"Data up to 64 K but only if Error no. = 0"） | p.213 |

**分帧规则**（应答数据区长度必须从已发请求推导，不能从应答自身读出）：

| 应答 OP code | 数据区长度 |
|--------------|-----------|
| `0x04`（写确认） | 0（固定 16 字节） |
| `0x06`（读应答） | `Error field ≠ 0` → 0；`= 0` → 请求长度字段 × (DB ? 2 : 1) |
| 其他 | 协议错 |

### 1.4 参数语义（Parameter Values 表，p.214）

| S7 区 | DB | M | I | Q |
|-------|----|---|---|---|
| ORG ID | `01H` | `02H` | `03H` | `04H` |
| DBNR | 源/目的 DB 号 | 无关 | 无关 | 无关 |
| DBNR 范围 | **1..255** | — | — | — |
| 起始地址 | **DW 字号** | **标志字节号** | **输入字节号** | **输出字节号** |
| 起始地址范围（p.214） | 0..2047 | 0..255 | 0..127 | 0..127 |
| **长度单位** | **字** | **字节** | **字节** | **字节** |
| 长度范围（p.214） | 1..2048 | 1..256 | 1..128 | 1..128 |

> p.214 的范围是**该手册对应 CP 的上限**，不是协议上限。23592043 §3.2.3 给出按 CPU 型号的
> 更大上限（见下），TIA Parameter values 表则统一写 "Up to 8192 bytes"。因此**范围是设备相关
> 的**：本实现只做「协议层硬约束」校验（见 §1.6），设备相关的越界交给 PLC 回错误码 3。

**各区最大长度**（23592043 §3.2.3，按 CPU）：

| ORG | CPU 319-3 PN/DP | CPU 317-2 PN/DP | CPU 315-2 PN/DP |
|-----|-----------------|-----------------|-----------------|
| 01 DB | 8176 B (4088 W) | 8176 B (4088 W) | 8176 B (4088 W) |
| 02 M | 8176 B (4088 W) | 4080 B (2040 W) | 2032 B (1016 W) |
| 03 PII | 4080 B (2040 W) | 2032 B (1016 W) | 2032 B (1016 W) |
| 04 PIQ | 4080 B (2040 W) | 2032 B (1016 W) | 2032 B (1016 W) |

**最大起始地址**（23592043 §3.2.4）：

- ORG `01`：`64 KByte − Length − 16 Byte Header`
- ORG `02/03/04`：`max Length of the data block − Length`

### 1.5 错误码（23592043 §3.2.5，Table 3-8）

| 码 | 官方描述 | 本实现 |
|----|---------|--------|
| `0` | positive acknowledgement | 成功 |
| `2` | Requested block does not exist | 协议错，消息点名「DB 未装载 / 块不存在」 |
| `3` | Requested block is to small | 协议错，消息点名「块太小 / 越界」 |
| `6` | No valid ORG ID | 协议错，消息点名「无效 ORG ID」 |
| 其他 | — | 协议错，消息带 `unknown error 0xNN`（原样，不猜含义） |

**官方明示的例外（必须实现，否则现场表现为「莫名断线」）**：

> "When the area boundaries of the bit memory address area or PII/PIQ are exceeded with a
> WRITE job on TCP connection **the connection is cleared**."

即：**M/I/Q 的 WRITE 越界时 PLC 不回错误码，直接断 TCP**。因此驱动必须：

1. 客户端侧先做范围校验（§1.6），把可预见的越界挡在发帧之前；
2. 若 WRITE 后连接被对端关闭，错误消息必须提示「可能是 M/I/Q 写越界导致 PLC 主动断链」，
   而不是笼统的 "connection closed"。

### 1.6 明确不支持（配置/运行期拒绝，不静默降级）

1. **T/C（定时器/计数器）**：官方 16 字节头 Parameter Values 表（p.214 与 TIA 版）**只列
   ORG 01–04**。TIA 的 *Use of FETCH/WRITE* 页把 C/T 列为「服务可访问的区」，但**没有给出
   它们的 ORG ID 编码**——编码未确认，不实现。`T:`/`C:` 地址在配置校验期报 Address 错，
   消息说明「ORG ID 未在官方 16 字节头文档中定义」。
2. **位操作**：线路层无位寻址。读位 = 读所在字节/字提位；写位 = 读-改-写（**非原子**）。
   驱动注释与文档必须明示非原子性。
3. **DB 的奇数字节偏移 / 奇数长度（非 bool）**：DB 按字寻址，长度字段是字数。非 bool 点位
   要求字节偏移为偶数、字节长度为偶数；违反即 Address 错，**不自动对齐**（自动补 0 会让
   接收侧多拿一个字节，是静默错值）。
4. **DB 号 0**：p.214 明确 `1...255`。`DB0:` 报 Address 错。
5. **S7Plus、ISO / ISO-on-TCP 承载**：仅普通 TCP。
6. **多地址打包**：一帧一个地址（协议无多子项能力）。连续地址合并由驱动按窗口做（§2.2）。

### 1.7 地址文法（协议私有）

`addressName` 沿用 `area:offset[.bit]` 形态，`AddressText.Parse` 可直接解析：

| 写法 | 含义 |
|------|------|
| `DB1:0` | DB1，**字节偏移 0** |
| `DB5:12.3` | DB5，字节偏移 12 的 bit 3 |
| `M:0`、`M:5.2` | 标志区字节 0 / 字节 5 的 bit 2 |
| `I:1`、`I:1.4` | 输入过程映像字节 1 / bit 4 |
| `Q:0`、`Q:0.0` | 输出过程映像字节 0 / bit 0 |

**关键决策：`DB<n>:<offset>` 的 offset 是字节偏移，不是 DW 字号。** 理由：

- 与既有 `s7` 驱动一致（`db1:0` 在 `s7` 里就是字节偏移），同一份点表在两个西门子协议间
  迁移不必换算；
- 现场文档（TIA 在线表、ThingsGateway）也按字节偏移写（"The offset is byte 100, not
  word 50"）。若把 DW 字号暴露给点表，`DB20:100` 会变成字节 200——这是本协议最经典的错值坑。

驱动内部再 `DW = byteOffset / 2` 转成线上字段。

`area` 大小写不敏感（驱动侧 lower 化后比较）；`bit` 允许 0..7（`AddressText` 允许到 15，
驱动收紧到 7，越界报 Address 错）。

### 1.8 值语义

- **字节序四态**（`ABCD`/`BADC`/`CDAB`/`DCBA`）沿用 `ValueCodec`：Fetch/Write 传的就是设备
  内存字节原样，与 `s7` 驱动对 M/I/Q 的处理保持一致。
- **bool 特判**：`DataType.Bool` 的 `Registers()` = 1 → `ByteLength` = 2，但 Fetch/Write 的
  bool 实际只需 1 字节（M/I/Q）或 1 字（DB）。驱动对 bool 单独算长度，不用 `ByteLength`。
- 数组/字符串按元素逐点展开（与 `s7` 驱动一致：点位表一个元素一项）。

## 2. 落点

加到现有 Siemens 三项目，**不新建项目**：

### 2.1 codec：`src/Uic.Codec.S7/FetchWriteFrames.cs`

- `FetchWriteConstants`：`SystemId`（`0x53 0x35`）、`HeaderLength = 16`、`OpFetch = 0x05`、
  `OpWrite = 0x03`、`OpFetchAck = 0x06`、`OpWriteAck = 0x04`、`OrgDb/M/I/Q`、错误码常量、
  `MaxDataBytes = 8192`。
- `FetchWriteAddress`：`Org`（byte）、`Db`（int）、`ByteOffset`（int）、`Bit`（int，-1=无）、
  `IsWordArea`（`Org == OrgDb`）、`StartField`（DB→`ByteOffset/2`，其余→`ByteOffset`）、
  `EncodeLength(byteCount)`（DB→`byteCount/2`，其余→`byteCount`）、`Parse(addressName)`。
- `FetchWriteFrame.BuildRequest(op, address, lengthField, data)` → `byte[]`。
- `FetchWriteFrame.ParseResponse(span, expectedOp, expectedDataBytes)` → `(errorCode, data)`；
  校验 `"S5"`、`0x10`、`0x01`、`0x03`、ack `0x0F`/`0x03`、`0xFF`/`0x07`，**不校验 11–15**。
- `FetchWriteError.Describe(code)` → 中文消息（0/2/3/6 + 未知原样）。

### 2.2 驱动：`src/Uic.Driver.S7/`

- `FetchWriteBasics.cs`：`DeviceId`/`Host`/`Port`（默认 102）/超时，摊平进单例键（与
  `S7Basics` 同范式）；`ParseAddress(addressName)` → `FetchWriteAddress`，含 §1.6 的全部校验。
- `FetchWriteDaq.cs`：`DaqAbstract<FetchWriteDaq, FetchWriteBasics>`。
  - `EnsureSessionAsync`：按需开 TCP（**无握手**），探活 = 读 `M:0` 1 字节。
  - 读：逐点组 FETCH 帧；连续同区地址按窗口合并（受 `MaxDataBytes` 与设备上限约束），
    窗口内按偏移切片解码。
  - 写：逐点组 WRITE 帧；bool 走读-改-写。
  - 错误码 → `DriverException.ProtocolError`；连接被对端关闭且上一帧是 M/I/Q WRITE →
    消息带 §1.5 的越界提示。
- `FetchWriteFactory.cs`：`Protocol => "siemens-fetch-write"`。

### 2.3 从站：`src/Uic.Sim.S7/FetchWriteSlave.cs`

- `FetchWriteSlaveModel`：DB 字典（号 → 字节数组）+ M/I/Q 各 8192 字节；`RequestCount`。
- `FetchWriteSlaveHandler.Handle(model, request)`：纯函数，解析 16 字节头 → 按 ORG 分发 →
  返回响应字节；错误码 2（DB 不存在）/3（越界）/6（无效 ORG）。
- `FetchWriteTcpSlaveServer`：测试用 TCP 监听（回环）。
- `uic sim` **不**提供 Fetch/Write 从站（与 1C 同策略：从站只在测试回环上用）。

### 2.4 注册与契约

- `src/Uic.Host/Program.cs` `CreateDaqs`：`daqs.Register(new FetchWriteFactory());`
- `tests/Uic.Tests/ContractTests.cs`：协议数 **22 → 23**，名单加 `siemens-fetch-write`。

## 3. 非目标

- 不做 S7-300/400 的 S7comm 增强（已有 `s7`）。
- 不做 PPI/MPI（P0 Part C，ROI 未定）。
- 不做位写原子化（协议本身无原子位写）。
- 不做 ISO / ISO-on-TCP 承载（只做普通 TCP）。

## 4. 测试与扰动计划

| 组 | 用例 | 断言要点 |
|----|------|---------|
| 黄金帧 | `fetch_db` / `fetch_m` / `fetch_i` / `fetch_q` | 请求 16 字节逐字节；DB 长度字段 = 字节数÷2，M/I/Q = 字节数 |
| 黄金帧 | `write_db` / `write_m` / `write_i` / `write_q` | 请求头 + 数据段；写确认 16 字节无数据 |
| 黄金帧 | `fetch_response_parse` | 数据从偏移 16 起；11–15 任意值不影响解析 |
| 错误码 | `error_block_missing`(2) / `error_block_too_small`(3) / `error_invalid_org`(6) / `error_unknown`(0x7F) | 消息文案；未知码原样 |
| bool | `db_bool_read_odd_byte` | 奇数字节偏移 → DW=floor(off/2)，取 `off%2` 字节的位 |
| bool | `m_bool_write_rmw` | 读-改-写后同字节其他位不变 |
| 约束 | `db_odd_length_rejected` / `db_odd_offset_rejected` / `db0_rejected` / `tc_rejected` / `bit_gt7_rejected` | Address 错，**不出帧**（断言 `RequestCount == 0`） |
| 回环 | `loopback_read_write` | `FetchWriteSlave` + TCP 回环，写后读回一致 |
| 回环 | `write_boundary_closes_connection` | M 区越界写 → 从站断链 → 驱动消息含越界提示 |
| 配置 | `port_out_of_range` / `host_required` | 配置校验 |
| 契约 | `protocol_count_23` | `ContractTests` 名单 |

**扰动纪律**：每条断言独立扰动（改坏实现 → 只跑该组用例确认 FAIL → 还原 → 文件逐字节回到
原样），build 退出码必须 0。

## 5. 文档同步（7 份）

`protocol-status.md`（新增 §2.x 详段 + 总表行）、`configuration.md`（`siemens-fetch-write`
设备标签与地址文法）、`testing.md`（黄金帧与扰动表）、`snet-integration-assessment.md`
（`Snet.Siemens` 行去掉 FetchWrite 缺口）、`plc-vendor-gap-assessment.md`（§3.2 西门子缺口、
§5 第 4 条标记已落地）、`requirements-traceability.md`、`implementation-notes.md`。
协议数 22 → 23 全部同步。
