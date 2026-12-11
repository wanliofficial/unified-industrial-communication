# 罗克韦尔 PCCC / SLC Ethernet / DF1 串行 —— 可实现性深研（2026-12）

> **文档性质**：针对 ThingsGateway「PLC 与控制器 → Allen-Bradley」三个采集插件（DF1 Master、PCCC Master、SLC Ethernet Master）的帧级可行性评估，结合本项目 `unified-industrial-communication` 现有代码，给出「可实现性 + 实现范围」结论。
> **配套总览**：`06-thingsgateway-plc-coverage.md`。
> **一手来源**：全部结论基于下列公开一手规范/厂商手册，未采信任何「看起来对」的二手转述。
> - Rockwell **1770-RM516**《DF1 Protocol and Command Set Reference Manual》（DF1/PCCC 字节级权威）
> - Rockwell **1770-6.5.16**《DF1 Protocol》（数据链路层，半双工/全双工/电台 modem 三变体）
> - ODVA《EtherNet/IP Specification》Vol.1（SLC Ethernet = 封装 PCCC over CIP）
> - 交叉印证：apache plc4x `df1.mspec`（Apache-2.0，Go 生成模型存在但无可连接实现）

---

## 0. 一句话结论

**三者均有公开一手规范，纯 Go 可完整实现，无 CGO、无硬件依赖。** 实现顺序建议 **DF1 半双工 framing → PCCC 应用层 → SLC Ethernet（PCCC over TCP）**——后者复用前两者的编解码，只换外层封装。这是本次查漏补缺里**性价比最高**的一族：一个驱动覆盖 ThingsGateway 罗克韦尔章节 6 条目中的 3 个，且规范字节级完整、可做金帧单测。

> **与既有「不做」边界的对账**：`05-repo-southbound-coverage.md` 曾把 DF1/PCCC 标为「已明确不做（apache/plc4x）」。理由是 plc4x **没有任何可连接的 DF1 驱动**（官方页面原文：*"There is no DF1 driver you can connect with"*）。这是**上游实现缺失**，不是规范缺失——规范（1770-RM516 / 1770-6.5.16）完整公开。按本项目「有公开一手规范即可做」的纪律，原「不做」是优先级取舍，可重开。详见 `06` §4。

---

## 1. 三协议定义与分层

| 协议 | 层 | 传输 | 端口 | 说明 |
|---|---|---|---|---|
| **DF1 半双工** | 数据链路层 | RS-485 串口 / 多站 | — | 一对多主从，主站轮询从站；ACK/NAK 流控 |
| **DF1 全双工** | 数据-link 层 | RS-232 串口 / 点对点 | — | 对等双向，帧内嵌应答 |
| **PCCC** | 应用层 | 跑在 DF1 之上（或 DH+/CSP） | — | DF1 帧内的 CMD/FNC 命令集 |
| **SLC Ethernet** | 应用层 | PCCC over EtherNet/IP CIP | **TCP 44818** | PCCC payload 封装进 CIP SendRRData(0x0065) |

**关键认知**：PCCC 不是传输协议，是**载荷**。同一套 PCCC 命令（CMD 0x0F + FNC 0xA2 等）可经 DF1 串行、DH+、或 EtherNet/IP 封装三种方式上线。因此实现上 **PCCC 编解码是一份，DF1 framing 是一份，SLC Ethernet 是第三层薄封装**。

---

## 2. 帧结构要点（来自 1770-RM516 / 1770-6.5.16）

### 2.1 DF1 数据链路帧

**全双工点对点帧**（最常用于编程口/SCADA）：

```
DLE STX | DST | SRC | CMD | STS | TNS(2) | [DATA] | DLE ETX | BCC(1) | CRC(2,可选)
0x10 02 |     |     |     |     |        |        | 0x10 03 |         |
```

**半双工多站帧**：在 STX 后插入地址字节 `0x10 DST 0x10 SRC`（DLE 前缀的地址，需转义）：

```
DLE STX | DLE DST | DLE SRC | CMD | STS | TNS(2) | [DATA] | DLE ETX | BCC/CRC
```

字段要点：
- **DLE=0x10、STX=0x02、ETX=0x03、ETB=0x17、CR=0x0D、NAK=0x15、ACK=0x06、ENQ=0x05、EOT=0x04**。
- **字节填充（byte-stuffing）**：载荷中任何 `0x10(DLE)` 必须再跟一个 `0x10`（转义）；收端需去填充。**常见自研 bug：接收路径漏去填充 → 含 0x10 的载荷 BCC 必失败。**
- **校验**：`BCC` = DLE STX 与 DLE ETX 之间所有字节的 **XOR**（1 字节）；或 **CRC-16**（2 字节，默认）。设备不匹配校验方式则不应答。
- **控制字符语义（半双工）**：主站发完帧 → 收 `ACK(0x06)`=完成 / `NAK(0x15)`=重发（第二字节为错误码：0x00 坏 BCC、0x10 重复令牌、0x20 无缓冲）/ 超时无应答 → 发 `ENQ(0x05)` 请求重发上一应答。从站收 ENQ → 重发最后一条 ACK/NAK。
- **半双工参数**：8 数据位、无校验、1 停止位（8N1）；多站需 modem（RTS/CTS/DCD/DSR/DTR），单直连从站可省。

### 2.2 PCCC 应用层命令（跑在 DF1 DATA 区）

PCCC 命令由 DF1 帧的 `CMD` 字节 + DATA 区内 FNC 选择。采集数据最常用：

| CMD(hex) | FNC(hex) | 名称 | 用途 |
|---|---|---|---|
| `0x0F` | `0xA2` | Protected Typed Logical Read（3 地址字段） | **SLC/MicroLogix 默认读**，跨文件类型多元素 |
| `0x0F` | `0xAA` | Protected Typed Logical Write（3 地址字段） | **写**，含单 bit（sub-element=bit 号） |
| `0x0F` | `0xA9` | Protected Typed Logical Read（旧 2 字段变体） | PLC-5 老主机 |
| `0x0F` | `0x26` | Read-Modify-Write | 原子 bit/word 改 |
| `0x68` | `0x00` | PLC-3 Typed Read | PLC-5/3 |
| `0x01`/`0x00` | — | Word Range Write/Read | PLC-5 逻辑二进制寻址主路径 |
| `0x06` | `0x03` | Diagnostic Status | 识别控制器类型/固件 |
| `0x06` | `0x01` | Read Diagnostic Counters | 通信计数器 |

**FNC 0xA2 请求体**（CMD 0x0F）：
```
[byte count] | [file#] | [file type] | [element#] | [sub-element#] | [N=传输字数]
```
- `file#`/`element#` ≥10 时前置 `0x0F` 变 2 字节（`0F xx`）。
- **应答**：2 字节状态字（`0x0000` 成功 / `0xF0` 非法请求）+ 拼接数据。**任一元素失败 → 整帧 `STS=0xF0`、丢弃全部，无部分成功**（与本项目 Modbus「部分失败保留好样本」语义**不同**，须特殊处理）。

**File-type 码**（DF1 DATA 首字节，标识数据文件结构）：
```
0x82 Output  0x83 Input  0x84 Status  0x85 Binary bit  0x86 Timer
0x87 Counter 0x88 Control 0x89 Integer 0x8A Float      0x8E ASCII  0x8D String
扩展：0x91 Long 0x92…0x96 (L/MG/PID/PLS/RI/RIX)
```
寻址形如 `N7:0`（文件 7 号整数第 0 元素）、`B3:100/7`（B 文件第 100 字第 7 bit）、`T4:0.ACC`（定时器累计值）。

### 2.3 SLC Ethernet（PCCC over EtherNet/IP）

SLC 5/05 等把 PCCC payload 封装进 CIP，走 **TCP 44818**（**不支持** Logix 的 UDP I/O 2222）：

```
EtherNet/IP 封装头 | SendRRData(0x0065) | CPF | PCCC 载荷(DF1 DATA 区内容)
```

- 复用本项目 `enip` 的 `BuildPacket`/`SendRRData`/`roundTrip` 连接管理即可——**PCCC 只是替换 CIP 路径为一段 PCCC 字节**。
- 注意：SLC Ethernet 的 PCCC 帧**不带** DF1 的 DLE/STX/ETX/BCC 链路层（那是串行的），只有 CMD/FNC/数据部分被封装。

---

## 3. 与现有代码的复用点

| 需求 | 现成可复用 | 说明 |
|---|---|---|
| 串口半双工总线串行化 | ✅ `internal/transport/serialport` 的 `Ref.Lock()/Unlock()` | `serialport.go:143-146`，`rtuPortFraming` 已用同一总线锁模式，DF1 半双工直接套用 |
| 串口流抽象 | ✅ `transport.Stream`（`tcp.go:18`）+ `serialStream.SetDeadline` | DF1 全双工/半双工 framing 在 `Stream` 上做 |
| SLC Ethernet 连接管理 | ✅ `internal/driver/enip` 的 `register`/`roundTrip`/`SendRRData` | `driver.go:194-311`，PCCC-over-TCP 复用其会话/封装，换 payload |
| 新 codec | 🆕 `internal/codec/pccc/` | PCCC 命令编解码（FNC 0xA2/0xAA 等）+ DF1 framing（DLE 填充/BCC/CRC-16/ACK/NAK） |
| 新驱动 | 🆕 `internal/driver/pccc/` | Meta 声明 transports `[serial tcp]`；serial 走 DF1 半双工 framing，tcp 走 SLC Ethernet |

**DF1 半双工 vs Modbus RTU 串口**的异同：两者都是「总线串行化 + 帧间静默 + 主从轮询」，但 DF1 多了 **ACK/NAK/ENQ 链路级确认与重传**、DLE 字节填充、BCC/CRC 双校验选项。可复用 `serialport.Ref` 的锁，但 framing 需新写（不能复用 `rtuFraming`）。

---

## 4. 可实现性判定

| 协议 | 判定 | 依据 |
|---|---|---|
| **DF1 半双工（主从）** | ✅ **可实现-公开规范** | 1770-6.5.16 完整给出帧格式、控制字符、半双工参数、ACK/NAK/ENQ 流 |
| **DF1 全双工** | ✅ **可实现-公开规范** | 同上，帧内嵌应答、点对点，比半双工更简单 |
| **PCCC 应用层** | ✅ **可实现-公开规范** | 1770-RM516 给出全部 CMD/FNC、file-type、寻址、应答状态字（含金帧示例） |
| **SLC Ethernet** | ✅ **可实现-公开规范** | EtherNet/IP(ODVA) 封装 + PCCC 载荷；复用 `enip` 已有 CIP 栈 |

无「缺一手来源」项——这一族**整族公开规范**，与项目现有 `ineasy`/`weconprivate`（逆向/无来源）有本质区别，应**完整实现**而非骨架。

---

## 5. 实现范围草案（若立项）

**驱动 ID**：`pccc`（一个驱动，双 transport）
**文件结构**：
```
internal/codec/pccc/
  df1.go        # DF1 framing：DLE 填充/去填充、BCC/CRC-16、半双工 ACK/NAK/ENQ 状态机
  pccc.go       # PCCC 命令编解码：FNC 0xA2/0xAA 请求/应答、file-type、寻址解析
  pccc_test.go  # 金帧（来自 1770-RM516 示例）
internal/driver/pccc/
  driver.go     # Meta(transports=[serial tcp])、Open、readSpan/Write
  framing.go    # serial→DF1 半双工 framing（复用 serialport.Ref 总线锁）；tcp→SLC Ethernet（复用 enip CIP 封装）
  driver_test.go
```

**TDD 金帧来源**（一手规范自带示例，可逐字节断言）：
- DF1 帧：`DLE STX … DLE ETX BCC` 完整字节序列（1770-6.5.16 帧图 + RACOM 公开抓包 `1002 0E0D AAAA 1003 91`）。
- PCCC 0xA2 读：`0F A2 …` 请求体 + `0x0000` 状态字应答（Chipkin/plc4x 公开示例 + 1770-RM516）。
- DLE 填充：构造含 `0x10` 的载荷，断言收发填充/去填充往返一致（这是最易漏测点）。

**分阶段可测点**：
1. DF1 framing 单测（填充、BCC、CRC-16、半双工状态机用注入 `Stream` 替身，不需真串口）。
2. PCCC codec 单测（金帧往返）。
3. 驱动 readSpan/Write 用 DF1 仿真从站回环（仿照 `internal/sim/modbus` 的 UDP/TCP 从站）。
4. SLC Ethernet 用 `enip` 现有 `Dialer` 注入 + 脚本应答测封装。

---

## 6. 风险 / 不确定点

1. **PCCC 无部分成功语义**：FNC 0xA2 任一元素失败即整帧 `0xF0`。本项目 `driver.PartialReadError`（部分失败保留好样本）在此**不直接适用**——需在驱动层把「整帧失败」翻译成逐点错误，而非依赖 codec 部分成功。实现时注意。
2. **半双工 modem 依赖**：多站半双工 RS-485 现场多经 modem（RTS/CTS/DCD/DSR/DTR）。`serialport` 抽象当前是否覆盖 modem 控制信号流需确认；若仅做单直连从站（编程口）可规避。
3. **设备族差异**：MicroLogix 1000 **不支持** FNC 0xA2（只支持 PLC2/CIF 非保护读）；SLC 500 与 Logix 的 file-type 兼容子集不同。驱动需按设备族选择命令集（参照 `enip` 已有的「子集」处理思路）。
4. **字节填充实现**：收端去填充是高频 bug 点，必须有专项金帧测试。
5. **校验方式协商**：BCC vs CRC-16 须与设备一致，否则静默无应答——配置项需显式（不可静默默认）。

---

## 7. 要点摘要（≤200 字）

罗克韦尔 **DF1/PCCC/SLC Ethernet 整族有公开一手规范**（Rockwell 1770-RM516/1770-6.5.16 + ODVA EtherNet/IP），纯 Go、零 CGO、可完整实现，是本次查漏性价比最高一族。实现按 DF1 framing→PCCC codec→SLC Ethernet 分层，串口复用 `serialport.Ref` 总线锁、以太网复用 `enip` CIP 栈。唯一硬约束：PCCC 无部分成功语义（整帧 0xF0），需驱动层特殊翻译；多站半双工依赖 modem 控制信号。原「不做」仅因 plc4x 无可连接实现，非规范缺失，可重开。
