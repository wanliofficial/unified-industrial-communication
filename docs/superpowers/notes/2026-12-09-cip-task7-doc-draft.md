# Task 7 文档同步草案（EtherNet/IP + CIP）· 未应用

> **状态：草案，未落库。** 对应 plan 任务 7，需在 Task 1–6 全绿（构建 + `--filter eip/` 全绿 +
> 基线重算）后，把下列改动应用到正式文档。现在应用会让文档谎报「已实现」。每处改动附**定位锚点**，
> 应用时用 Edit 精确替换。

---

## 1. `dotnet/docs/protocol-status.md`

### 1a. 协议目录行（当前 line 40）

**锚点**（唯一）：
```
| EtherNet/IP + CIP（罗克韦尔/AB） | 主站 | 未实现 | — | Wave 2 |
```
**改为**：
```
| EtherNet/IP + CIP（罗克韦尔/AB） | 主站 | 已实现 | `Uic.Codec.EipCip` + `Uic.Driver.EipCip` | FR-COL-14 |
```
> FR 号待 `requirements-traceability.md` 定号后回填（见 §1f）。

### 1b. 能力表（§2.5 之后新增 §2.6）

**插入点**：紧接 §2.5「MC 3E」整节结束、`## 3.` 之前。

**新增整节**（表内容照 MC 3E §2.5 的风格；范围严格按 spec v1）：
```markdown
## 2.6 EtherNet/IP + CIP（罗克韦尔/AB）主站

`protocol: "ethernet-ip-cip"` 表示网关作为主站，走 EtherNet/IP 封装 + CIP 显式报文。
只做 **Class 3 unconnected（SendRRData）+ UCMM（UDP 2222）**；不做 Class 1 I/O 连接、
不做 Connected 传输（Large Forward Open）——这与本项目「按周期轮询取数」的主路径一致：CIP
显式信息由驱动按设备周期发起，不需要 Class 1 的订阅推送。

| 能力 | 实现情况 |
|---|---|
| 封装 | 24 字节头（小端）；命令字 ListIdentity `0x0063` / RegisterSession `0x0065` / UnRegister `0x0066` / SendRRData `0x006F` / SendUnitData `0x0070`；RegisterSession 回读 handle |
| 承载 | SendRRData（Class 3 unconnected，Null 地址项 `0x0000` + Unconnected 数据项 `0x00B1`）+ UCMM（UDP 裸 CIP 报文，无封装头） |
| 报文路由 | ReadTag `0x4C` / WriteTag `0x4D`；GetAttributesAll `0x01` / GetAttributesSingle `0x0E`；超长按 Fragmented 变体（驱动侧窗口） |
| 类型标记 | `DataType` ↔ CIP 标记字节（spec §2.4）；复用 `ValueCodec` 四态/数组字节序，不写第二份 |
| 地址（两方言） | ControlLogix/CompactLogix 符号标签（`Motor1.Run`、`Speed[3]`）；PLC-5/SLC 500 文件地址（`N7:0`、`F8:1`、`T4:2.ACC`）。设备标签 `dialect` 指定或按形态（含冒号→file）自动识别 |
| 端口 | 默认 TCP `44818` / UDP `2222`（标签 `tcpPort`/`udpPort` 可改） |
| status | CIP general status → `(Ok, ErrorKind, Description)`（spec §2.5）；未知非零码 → `protocol` |
| 会话 | `OnAsync` Register Session + GetAttributesAll(Identity) 探活；断线后下一次读自动重连并重 Register（handle 可能变） |

**明确不支持（v1）**：Class 1 I/O 连接与 RPI 周期采样、Connected 传输、结构体/数组多维、
CIP 事件/报警订阅、Logix 的 `Slot` 路由到背plane——每加一项都是另一套会话/连接模型，
v1 先把「显式轮询标签读 + 写」这条主路径做扎实。

**从站（`Uic.Sim.EipCip`）**：进程内从站，回环自测用（TCP + UDP 双路）；`uic sim` 接线与
`examples/eip-cip-loopback.json` 随 Task 7 补（同 MC 3E 收尾处理）。
```

### 1c. 摘要段（line 59–62 附近）

**锚点**（MC 3E 已实现那条 bullet 之后）新增一条：
```
- **EtherNet/IP + CIP 已落主站**（罗克韦尔/AB，Class 3 unconnected + UCMM），符号标签与
  PLC-5/SLC 500 文件地址两方言、标量 + 数组读写；范围见 §2.6。
```

### 1d. 缺口表（line 406–411）

**锚点**：`| EtherNet/IP + CIP | Wave 2 | 同上 |`（line 408）——从缺口表删除该行；
**锚点**：line 411 那句「本表其余各行仍是未做…」保持不变（CIP 落地后从缺口移除，与 MC 3E 同）。

### 1e. 验证清单（line 445–454 附近）

**锚点**：MC 3E 走同一条路那句之后，补一句「CIP 走同一条路（三段分法 + 黄金帧 + 回环 + 扰动），
`Uic.Codec.EipCip` + `Uic.Driver.EipCip` + `Uic.Sim.EipCip` + `eip/*` 用例」。

### 1f. `requirements-traceability.md`

FR-COL 表加一行 `ethernet-ip-cip`（号按现有续号回填，草案暂记 FR-COL-14）；顶部基线数字在
Task 7 末尾按实际重算写入（替换 plan 记录的 579/584 旧值）。

---

## 2. `dotnet/docs/configuration.md`

新增「EtherNet/IP + CIP 通道（主站）」小节：channel 字段 `protocol: ethernet-ip-cip`、
`addressName` 两方言示例、设备标签 `dialect`（symbolic/file/auto）、`tcpPort`/`udpPort` 默认、
`DataType` 与 tag 类型一致性要求（不一致组帧前报 address 错）。锚点：紧跟 MC 3E 配置小节之后。

## 3. `dotnet/docs/architecture.md`

南向清单加 codec/driver/sim 三行：`Uic.Codec.EipCip`、`Uic.Driver.EipCip`、`Uic.Sim.EipCip`。

## 4. `dotnet/docs/implementation-notes.md`

扩展点/协议表加 CIP 一行（三段分法、复用 ValueCodec）。

## 5. `dotnet/docs/testing.md`

基线 579/584 → 加 `eip/` 实际条数（Task 6 后统计）；`mc/` 不变。

## 6. `README.md` / `docs/00-README.md`

若逐份列协议则加一行 `ethernet-ip-cip`；若只列大类则不动。

---

> **应用顺序**：Task 1–6 全绿 → 应用 §1–§6 → 构建全绿 + `--filter eip/` 全绿 + 全量默认/`--opcua`
> 重算写入 testing.md → 一次 commit（中文 message）。**任一步没绿就不提交，回 Task 6。**
