# 子项目 3：Omron FINS 主站设计

> 状态：设计稿，待用户复核；批准后再写实现计划。
> 目标仓库分支：`net10-beta`；目标框架：`net10.0`。

## 0. 背景与目标

FINS 是路线图 Wave 2 的 Omron 主站协议。当前 `dotnet/` 没有 FINS codec、driver、simulator 或测试；仓库中的 PA-30 仅是 UDP/0101/DM 单字读取演示，地址、错误处理、超时、写入与点位表都不完整，**只用于核对协议形状，不复用其代码**。

本项目新增纯自研 FINS 主站，沿用 Snet `IDaq` / `DaqSession` / `PointRef` / `addressName` 路径。v1 支持 FINS/TCP 与 FINS/UDP、0101 Memory Area Read、0102 Memory Area Write、字/位访问、常见内存区与 EM bank、连续地址块读、数值数组，并接入 `uic sim`。不修改 Engine、缓存、北向或 UI；共享代码只做驱动注册与确有必要的传输适配。

## 1. 用户确认的决策

| 决策 | 结论 |
|---|---|
| 传输 | 同一 `fins` 协议支持 TCP 与 UDP；`channel.transport` 选择传输方式 |
| 命令 | 0101 读、0102 写；不只做只读 |
| 访问形态 | 字访问与位访问都支持 |
| 内存区 | CIO、WR、HR、AR、DM，以及 EM bank |
| 地址文本 | 复用 `area:offset[.bit]` 风格，不支持 `D100` 等别名；EM bank 体现在 area token |
| 路由 | 只访问本地网络 CPU 单元；FINS network/unit 字段固定为本地 CPU 取值，不做多网络路由 |
| 批量读取 | 只合并相同区域、相同字/位模式下地址严格连续的点；不跨 gap 读跨度 |
| 值类型 | 定宽数值标量/数组经 `Uic.Driver/ValueCodec.cs` 编解码；`.bit` 只接受单个 `Bool`。v1 不定义字符串、ByteArray、DateTime 编码 |
| 节点参数 | `labels.targetNode` 显式指定；UDP 需 `labels.sourceNode`；TCP `sourceNode=0` 表示按握手请求自动分配 |
| 仿真 | 增加 `Uic.Sim.Fins`，并接入 `uic sim` 的示例配置与 TCP/UDP 监听 |

## 2. 方案比较

### A. 单一 FINS 驱动，内部按 TCP/UDP 分流（推荐，已按此方向设计）

注册一个 `fins` 协议；channel 的 `transport` 选择 TCP 或 UDP。两个 transport 使用同一套 FINS 命令体、内存区解析、SID 配对、值编解码与错误映射；TCP 适配额外处理 FINS/TCP 外层帧和节点握手，UDP 适配按一个 datagram 收发。

**取舍：**调用方只有一个协议配置模型，传输差异封装在 driver/codec 内；测试可以证明同一 `PointRef` 语义在两种链路上相同。需要单独覆盖 TCP 会话生命周期与 UDP 数据报边界。

### B. 分成 `fins-tcp` 与 `fins-udp` 两个协议

**优点：**连接生命周期和故障语义隔离。**代价：**重复 `FinsBasics`、地址/写入入口、注册、配置与一致性测试；同一协议的两个承载方式会变成两个公共协议 ID。

### C. 先做 UDP，再把 TCP 作为后续项目

**优点：**首个实现切片更小。**代价：**不满足本轮已确认的双传输范围；之后仍需另做 TCP 外层 framing、节点握手、重连状态和测试。

**结论：**采用 A；不把 TCP 与 UDP 暴露成两个协议。

## 3. 地址、值与读写语义

### 3.1 地址

FINS 使用 `PointAddressKind.Register`，area token 由 FINS driver 解释：

```text
CIO:100       CIO word 100
CIO:100.3     CIO word 100 bit 3
DM:100        DM word 100
WR:10.3       WR word 10 bit 3
EM7:100       EM bank 7 word 100
EM7:100.3     EM bank 7 word 100 bit 3
```

- area 名大小写不敏感；只接受 `CIO`、`WR`、`HR`、`AR`、`DM`、`EM0`…`EM12`，不接受别名 `D`、`W`、`H` 或紧凑写法 `D100`。
- offset 是非负 word 地址，bit 后缀是 `0..15`；省略 bit 表示 word 访问。
- v1 的 EM 编码范围按 W342 的 CS/CJ/CP/NSJ 通用表限定为 bank 0..12。PLC 实际未安装/未开放的 bank 由 FINS 结束码说明，不由驱动猜测型号内存大小。
- 仅支持本地 network address 0 与 CPU unit address 0。非本地网络及特殊 I/O unit 地址不由 v1 寻址语法表达。

### 3.2 值类型和 FINS 命令

- 无 bit 后缀的点使用 0101/0102 word 模式；只接受 `ValueCodec` 可编码、且编码宽度为 16-bit word 整数倍的数值标量与数组（Int/UInt16/32/64、Float/Double 及别名；不含 Byte）。word 数 = `ValueCodec` 元素字节宽度 × 元素数 ÷ 2，编码/解码仅复用 `ValueCodec`，不另写数组字节序。
- 带 `.bit` 的点使用对应内存区的 bit area code；只接受 `Bool` 标量，读写一个指定 bit。一个 Bool 点不可用 word 模式表达。
- FINS 0101/0102 bit-mode 的数据按每 bit 一个 byte 表达（`00`=OFF、`01`=ON）；driver 负责在 FINS byte 与 `DataValue.Boolean` 之间转换，不把 word-mode Bool 解释成 bit。
- FINS 每个 word 在线上为 16 位、高字节先发；`PointRef.ByteOrder` / `DataFormat` 控制多 word 数值的排列，默认遵从 `ValueCodec` 的 ABCD 语义。
- 不支持 `String`、`ByteArray`、`DateTime`、非定宽/结构化类型；FINS 内存区只是原始 word/bit 存储，并没有通用字符串或日期编码。
- 写使用 0102，每个 `WriteCommand` 独立请求与裁决，保留逐点写结果。数组值需与点位 `Count` 一致；写入前完成类型、元素数、地址模式和范围校验。
- `ReadAsync` 先按 area 与 word/bit 模式分组，仅合并精确连续的地址范围；任何 gap、模式变化或 area 变化都会结束当前窗口。对 numeric 数组按其 word 宽度计算 span；窗口到上限后分块。
- 以 Omron CP2E 等官方规格中的 1016-byte FINS message 为保守兼容预算：word-mode 单次最多 499 words，bit-mode 单次最多 998 bits；窗口上限对 TCP/UDP 一致。设备内存区本身的有效地址范围以设备 FINS 结束码为准。

## 4. 配置、会话与数据流

### 4.1 Channel 与 device labels

```json
{
  "id": "omron-ch",
  "protocol": "fins",
  "transport": "tcp",
  "host": "192.168.1.20",
  "port": 9600
}
```

| Label | 范围/默认 | 语义 |
|---|---|---|
| `targetNode` | 必填，1..254 | PLC FINS node address，写入 `DA1` |
| `sourceNode` | UDP 必填 1..254；TCP 默认 `0`，可显式给 1..254 | FINS/UDP 写入 `SA1`；FINS/TCP 的 0 表示请求服务器自动分配 client node，握手响应中的分配值用于后续 `SA1` |

`DNA/SNA` 与 `DA2/SA2` 固定为本地 network / CPU unit 的 0；v1 不新增路由表或 unit-address 标签。TCP/UDP 默认端口均为 9600，非零 `channel.port` 覆盖默认值。

### 4.2 Transport 与请求生命周期

- **UDP：**一个 datagram 是一条完整 FINS frame（10-byte FINS header + command）；由 SID 与命令码校验响应。UDP 无连接握手。
- **TCP：**建立字节流后发送 W421 定义的 FINS/TCP Node Address Data Send（request command `0x00000000`，response command `0x00000001`）。`sourceNode=0` 时请求自动分配；握手成功后保存分配的 client node。普通 FINS frame 由 FINS/TCP 外层 16-byte header 封装：magic `FINS`、大端长度、4-byte command、4-byte error；长度是 length field 之后的字节数。普通 FINS 帧的请求与响应都用 Frame Send command `0x00000002` 封装；`0x00000003` 是 Frame Send Error Notification（外层 error 非 0、无 FINS payload）。一次 TCP 连接只握手一次，断线重建后重新握手。
- 一个 `FinsDaq` 实例串行处理请求，SID 递增并在响应中核对；TCP 使用精确长度读取处理拆分/合并的 stream read，UDP 一次读一个 datagram。
- `ProbeAsync` 不执行写：TCP 先握手；TCP 与 UDP 都只读 `CIO:0` 一个 word，验证 FINS 命令路径与响应解析。`OffAsync` 幂等关闭流；TCP 断线后下一轮重新连接和握手。

### 4.3 错误与质量

- TCP connect/UDP send/receive 超时或 socket 故障映射为 `Timeout` / `Connection`；FINS/TCP 外层错误码与内层 FINS MRES/SRES 分开保留。
- W342 明确标为内存区码、地址或范围非法的结束码映射 `ErrorKind.Address`；明确的保护/不可写结束码映射 `Permission`；其余非零结束码与协议结构错误映射 `Protocol`。消息包含原始 MRES/SRES，避免丢失 PLC 诊断信息。
- 重点错误映射固定为：`0x1101` area code、`0x1102` access size、`0x1103` start address range、`0x1104` range exceeded → `Address`；`0x2002` protected memory → `Permission`；其它未收录结束码 → `Protocol`。FINS/TCP 外层握手失败保留外层 32-bit error code。
- 统一复用 `QualityMap`：Address 映射 `DataTypeError`，其余错误映射 `Exception`。单个点的配置/解码错误不污染同批其它点；整段窗口失败时仅影响该窗口包含的点。

## 5. Simulator 与验证

- 新增 `Uic.Sim.Fins`：内存模型按 area/word 保存 16-bit word，bit access 对 word 的指定 bit 读取/更新；TCP server 支持 FINS/TCP 节点握手与命令帧，UDP server 支持完整 FINS datagram。
- 将 FINS simulator 注册到 `uic sim`，TCP/UDP 共用仿真端口默认 `9601`（两种 IP transport 可绑定相同数字端口，不占标准 PLC 的 9600）；提供 `--fins-port` CLI 覆盖，并在示例配置中分别演示 TCP 与 UDP。
- Codec 用例覆盖两种 transport envelope、FINS/TCP 自动节点握手、0101/0102 word 与 bit golden frame、响应 SID/命令/结束码校验、EM bank area code、地址解析/格式化、非法标签与窗口上限。
- 真实 loopback 用例覆盖 TCP 与 UDP word/bit 读写、数组数值、连续窗口合并、窗口上限分块、EM bank、写入与读回、坏地址/设备结束码、SID 错配、超时/断线重连、TCP partial stream reads 和 `uic sim` 示例配置端到端。
- 每个新增协议断言独立扰动验证；每任务 `net10.0` Release build、定向测试、全量默认与 `--opcua`；每任务一个中文 commit，**不 push**。

## 6. 明确不支持

- FINS routing（非零 DNA/SNA）、非 CPU unit、FINS/UDP 与 FINS/TCP 之外的 Host Link/串口封装；
- 0103 Memory Area Fill、0104 Multiple Memory Area Read、程序区/参数区/CPU Run-Stop、强制置位/复位等非 0101/0102 命令；
- `Byte`（FINS 没有 byte address）、`String`、`ByteArray`、`DateTime`、BCD 约定型二次语义、结构体和不定长数据；
- EM bank 0..12 之外的编码、超出单次 499-word / 998-bit 窗口预算的单请求（驱动分块）。

## 7. 一手资料与仓库依据

1. OMRON, **SYSMAC CS/CJ/CP/NSJ Series Communications Commands Reference Manual**, W342：FINS 0101/0102 命令结构、内存区 code/word/bit 表、地址字段与结束码；[官方 PDF](https://files.omron.eu/downloads/latest/manual/en/w342_cs_cj_cp_nsj_communications_commands_reference_manual_en.pdf?v=1790943010)。
2. OMRON, **Ethernet Units Operation Manual — Construction of Applications**, W421 §7-4：FINS/TCP 外层 framing、Node Address Data Send、自动 client-node 分配及 FINS Frame Send；[官方 PDF](https://files.omron.eu/downloads/latest/manual/en/w421_cj1w-etn21_cs1w-etn21_ethernet_units_-_construction_of_applications_operation_manual_en.pdf?v=1)。
3. OMRON, **CJ1W-EIP21S specifications**：FINS/UDP 与 FINS/TCP 的端口表；[官方产品规格](https://ia.omron.com/products/family/3927/specification.html)。
4. OMRON, **CP2E Series Datasheet**：FINS/UDP、FINS/TCP 支持与 1016-byte message size；[官方 PDF](https://assets.omron.com/m/79b5d624707bfd69/original/CP2E-Series-Programmable-Controller-Datasheet.pdf)。
5. 仓库参照：[PA-30 C++ FINS/UDP demo 分析](../01-project-analysis/PA-30-cpp-fins-implementation.md)（只用于识别旧 demo 的边界，不复用代码）、[协议目录](../02-synthesis/04-protocol-catalog.md) §4.2、当前 [protocol-status](../../dotnet/docs/protocol-status.md)。

## 8. 设计决策记录

1. TCP 与 UDP 属于同一 `fins` 协议，由 channel transport 选择；不拆成两个协议 ID。
2. 首版使用标准化 `area:offset[.bit]` 地址，不兼容模糊简写；EM bank 编在 area token 中。
3. 只合并严格连续的读地址，不为减少请求而读取未配置的 gap。
4. 只用协议标准 0101/0102 做读写；Probe 使用只读 CIO:0，避免写探活或额外引入状态控制命令。
5. 设备节点显式配置；TCP sourceNode=0 时使用标准自动分配，UDP sourceNode 明确配置，避免猜测多网卡/IP 转换。
