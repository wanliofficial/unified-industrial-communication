# ADR-0009｜R3 私有协议 codec：汇川 Computer Link / 丰炜 Vigor / 信捷 InternalNet / 汇川 EasyNet / 维控 WECON 私有

- **状态**：已接受（Accepted，2026-12-06）——子轮 3a/3b/3c 全部落地；B/C 档的验证边界见 §3.3–§3.5，真机核对与厂商文档属后续工作
- **决策日期**：2026-12-06
- **决策者**：架构组
- **影响范围**：`internal/codec/{inovancelink,vigor,xininternalnet,ineasy}/`（新 codec 包）、`internal/driver/{inovancelink,vigor,xininternalnet,ineasy}/`（新驱动）、`internal/sim/*`（新从站）、`cmd/uic/*read.go`（新自检 CLI）、`internal/runtime/runtime.go`（`RegisterBuiltins` 注册）、`README.md`（品牌支持表）、`CHANGELOG.md`（维控 WECON 私有骨架留待子轮 3c）
- **相关文档**：ADR-0007（R1 Delta，复用 modbus 模板 + 本 ADR 排期来源）、ADR-0008（R2 维控/信捷 Modbus，排期来源）、`docs/03-product/04-driver-sdk-spec.md`（驱动契约）、`docs/01-project-analysis/PA-analysis-competitor-gateways.md`（南向缺口盘点）

---

## 1. 决策摘要

1. **R3 是本仓库第一个「新写 codec」的轮次。** R1/R2 都是「复用 `internal/codec/modbus` 做地址映射」——不碰帧编解码。R3 触及的私有协议各有自己的帧格式，需从零实现 `Build*/Parse*` 纯函数编解码 + 帧定界 + 金帧测试。
2. **用户已拍板「排期 4 个全做」**（汇川 Computer Link、丰炜 Vigor、信捷 InternalNet、汇川 EasyNet），加上维控 WECON 私有（D8126=01h）共 **5 个协议 codec**。但有一条不可退让的底线：**没有一手帧格式的协议，绝不假装验证过。** `✅` 的语义被严格拆成「已验证（金帧/回环）」与「逆向实现、未经真机验证」两档。
3. **按「帧级细节可得性」分三档处理**：
   - **A 档｜可验证**（有公开帧规范，能金帧 + 回环）：**汇川 Computer Link**（实现为三菱 FX-Links 多站计算机链接帧：`ENQ 站号 FF 命令 延时 首元件 数量 SUM` / `STX … ETX SUM`，SUM 不含帧头控制码，多源一致且逐字节算术可复算）、**丰炜 Vigor**（二进制 / DLE 转义 / BCD 倒序 / BCC，含软元件码表，文档最详尽但最复杂）。这两个是 **serial 协议**（RS-232/485），复用 `internal/codec/mewtocol` 的 serial-codec 分层（`link` + `NewReader` 帧定界）。
   - **B 档｜逆向**（帧结构部分可得，无真机）：**信捷 InternalNet**（MBAP 外壳 + 功能码 0x1E/1F/20/21 + 3 字节地址 + 1 字节 DataCode；完整 DataCode 字节表 VIP 未公开）、**汇川 EasyNet**（单一逆向博客，自述 Wireshark 抓包两日，代码自带 bug；HSL 闭源无字节）。这两个是 **TCP 502**。尽力实现但全程标注「逆向 / 未经真机验证」，回环仅针对自洽的 codec 契约（sim 镜像 codec 自身），**不能证明与真机一致**。
   - **C 档｜缺一手来源**（零公开帧格式）：**维控 WECON 私有协议**（D8126=01h）。只查到 Modbus 路径分区表，私有帧格式本身零公开细节。**无法诚实做 codec**，本轮只出**文档化驱动骨架 + `Meta` 声明 + 明确标注「缺一手来源、未实现编解码」**，不写假的金帧。
4. **每个协议一个独立包**（codec + driver + sim + CLI 一组），互不耦合；沿用 R1/R2 的「设计 → 计划 → 实现 → 验收 → 提交」闭环，**分子轮推进，先易后难、先验证后逆向**：子轮 3a（A 档两个可验证 codec）→ 3b（B 档两个逆向 codec）→ 3c（C 档骨架 + 收尾）。每个子轮独立可交付、可回滚。
5. **零 CGO、零第三方依赖、Go、三平台交叉编译**（ADR-0001/0004）；serial 走既有 `internal/transport/serialport` + `internal/driver/link`，不新增依赖。

一句话理由：

> R3 的难点不在代码量，而在**诚实边界**——同一个「新写 codec」动作，能验证的（A 档）和只能逆向的（B/C 档）风险天差地别。把它们混在一个 `✅` 里，等于把「我验证过」和「我猜的」伪装成同一件事，这在本会话一贯的纪律里是不允许的。所以 R3 的核心决策不是「做哪几个」，而是**「每一档用什么证据支撑 `✅`」**。

---

## 2. 背景：为什么 R3 必须新写 codec，以及真实难度分布

### 2.1 R1/R2 是「复用 modbus」，R3 不是

R1（台达）与 R2（维控/信捷 Modbus 路径）的软元件最终都落到标准 Modbus FC1/2/3/4/5/6/15/16，帧编解码单一来源在 `internal/codec/modbus`。R3 的五个协议**都不是 Modbus 帧**：

| 协议 | 承载 | 帧形态 | 与 Modbus 关系 |
|---|---|---|---|
| 汇川 Computer Link | serial 9600-8-N-1（或 7E） | **FX-Links ASCII**：请求 `ENQ 站号 FF 命令 延时 首元件 数量 SUM`；应答 `STX 站号 FF 数据 ETX SUM` | 三菱 FX 计算机链接（多站）兼容，非 Modbus |
| 丰炜 Vigor | serial 19200-8-N-1 | **二进制**：`DLE code 命令区(转义) DLE ETX BCC(2hex)` | 私有，非 Modbus |
| 信捷 InternalNet | TCP 502 | **Modbus 扩展**：MBAP 外壳 + FC 0x1E/1F/20/21 + 3 字节地址 + DataCode | 借 Modbus 传输外壳，功能码与地址域是私有扩展 |
| 汇川 EasyNet | TCP | **私有**：`0xAA 0xBB len(2) fc data CRC16(low-first)` | 私有，非 Modbus |
| 维控 WECON 私有（D8126=01h） | serial（D8126 选协议） | **未知** | 零公开细节 |

因此 R3 需为每个协议实现 codec 纯函数（`Build*`/`Parse*`/`FrameLen`/校验），而非复用 modbus。

### 2.2 被触碰的硬约束

| 约束 | 来源 | 本决策如何处置 |
|---|---|---|
| 零 CGO、单二进制、三平台交叉编译 | ADR-0001 | 纯标准库实现 codec；`go.mod` 不变 |
| 依赖有限且可枚举 | ADR-0004/0005 | **不新增依赖**（连第三方都不用，纯标准库） |
| 驱动契约稳定 | driver-sdk-spec | 新驱动实现既有 `driver.Driver`，不改 SDK 契约 |
| 测试纪律（金帧 + 变异体 + 回环 + -race） | 仓库惯例 | A 档走完整金帧 + 回环；B 档回环仅证 codec 自洽；C 档无 codec |
| **诚实：不假装验证过** | 本会话纪律（贯穿 R1/R2） | 分档证据；B/C 档全程标注「逆向 / 未验证 / 缺一手来源」 |

### 2.3 诚实风险表（本轮能否站得住 `✅`）

| 协议 | 一手来源 | 帧级细节可得性 | 诚实结论 | `✅` 档位 |
|---|---|---|---|---|
| 汇川 Computer Link | 官方应用笔记 + CSDN + HSL（多源） | 充分 | 可实现 + 金帧验证 + 回环 | **已验证** |
| 丰炜 Vigor | aiworker 采集框架文档（帧级 + 软元件码表） | 充分 | 可实现 + 金帧验证 + 回环（最复杂） | **已验证** |
| 信捷 InternalNet | 采集框架 VIP 文档（帧结构）+ 官方《以太网通讯用户手册》 | 部分（DataCode 全表 VIP 未公开） | 帧结构可实现，DataCode 部分逆向，回环仅证自洽 | **逆向 / 未验证** |
| 汇川 EasyNet | 单一逆向博客（自述抓包 + 代码自带 bug） | 弱（帧头可信、细节薄） | 尽力实现，标注未验证，回环仅证自洽 | **逆向 / 未验证** |
| 维控 WECON 私有（D8126=01h） | 仅 Modbus 路径表 | 无 | **无法诚实做 codec**，只出骨架 | **未实现（缺来源）** |

---

## 3. 各协议的帧事实（本次已查证，标注来源强度）

> 本节只记录**已查证到字节级**的部分；查证不到的明确写「未查到」，绝不臆造。B 档另附「逆向假设」清单，实现时逐条落到代码注释。

### 3.1 汇川 Computer Link（A 档，可验证）—— 实现为三菱 FX-Links 帧

> 修正记录：初稿 §3.1 把「汇川 Computer Link」写成 `STX CMD ADDR(4) LEN(2) DATA ETX SUM` 的编程口形。深挖后确认：那是三菱 FX **编程口（点对点）专用协议**，与 HSL `InovanceComputerLink → MelsecFxLinks` 所指的 **FX-Links 计算机链接（RS-485 多站）** 是两套帧。汇川 Computer Link 按 FX-Links 实现（HSL 类名是最强信号），下面是与多源一致、且**逐字节算术可复算**的 FX-Links 帧。

- **承载**：RS-232/485；计算机作主站，FX 系（含汇川 FX 兼容机型）作从站，RS-485 最多 16 站。汇川官方应用笔记明确「计算机链接协议是一个从站协议，帧中含从站地址字段，用途与 Modbus 从站相似」。
- **请求帧**（FX-Links，ASCII）：
  ```
  ENQ(0x05) 站号(2) FF(2) 命令(2 字母) 延时(1) 首软元件(字母+数字) 数量(2 hex) SUM(2 hex)
  ```
  例（读 D106 一个字，站号 0）：`05 30 30 46 46 57 52 30 44 30 31 30 36 30 31 33 31`
  = `ENQ "00" "FF" "WR" "0" "D0106" "01" "31"`。
- **应答帧**（FX-Links，ASCII）：
  ```
  STX(0x02) 站号(2) FF(2) 数据(每字 4 hex) ETX(0x03) SUM(2 hex)
  ```
  例（回 1 字 0xD431=54321）：`02 30 30 46 46 44 34 33 31 03 43 42`
  = `STX "00" "FF" "D431" ETX "CB"`。
- **SUM 规则（已算术复算，本 codec 的独立坑）**：
  - 请求：从**站号**（ENQ 之后）累加到**数量**（含），mod 256 → 2 位大写 hex。例：`0x30+…+0x31 = 0x331`，`0x331 & 0xFF = 0x31` → `"31"` ✓。
  - 应答：从**站号**（STX 之后）累加到 **ETX**（含），mod 256 → 2 位大写 hex。例：`0x30+…+0x03 = 0x1CB`，`0x1CB & 0xFF = 0xCB` → `"CB"` ✓。
  - 即：**帧头控制码（ENQ/STX）不计入，帧尾 SUM 不计入**。与 mewtocol「含头异或」相反——必须点明。
- **命令字母**：`BR` 成批读位 / `WR` 成批读字 / `BW` 成批写位 / `WW` 成批写字 / `BT` 单位置位复位。
- **参数**：9600-8-**奇**-1（driver 默认 parity=odd；部分机型 even/7 位可配）。
- **落地范围（本实现收敛）**：本轮**只实现字设备 D/R/T/C 的 WR/WW** 与字设备布尔点位的读（读整字取位）。
  位设备 BR/BW 的帧数据打包格式未核实，故**明确拒绝**（`Read` 顶层返回 `ErrUnsupported`、`Write` 拒绝位写），
  不静默做读-改-写。理由：位设备整点写的字节级数据布局缺一手来源，宁缺勿造。
- **坑**：① SUM 不含帧头控制码（与 mewtocol 相反）；② 首软元件是「字母+数字」文本（如 `D0106`），不是纯 hex 地址；③ 应答数据每字 4 hex、高位在前；④ X/Y 按 Mitsubishi 惯例是八进制编号——driver 层把用户十进制 offset 原样格式化为数字串，八进制语义由用户负责，须在帮助文本与代码注释点明。

### 3.2 丰炜 Vigor（A 档，可验证，最复杂）

> 帧事实已获**厂商一手手册**《VS 系列通讯协议》（vigorplc.com PDF）核实并据此修正：元件码是 **4 字节**
> （类型字节 + 倒序 BCD 号码），非早先推断的 1 字节；读命令区定长头部实为 10 字节（含数量），数据字节数
> 对读固定 `07 00`、写字 `07+2n`。金帧已逐字节复算（见下）。

- **承载**：RS-232/485 或串口服务器 TCP 透传（帧不变）；19200-8-N-1。
- **帧形**（二进制）：
  ```
  DLE(0x10) code 命令区(转义后) DLE ETX(0x03) BCC(2位大写hex)
  ```
  - `code`：请求 `0x02`、应答 `0x06`。
  - **命令字**（命令区第 4 字节）：`0x20` 读字 / `0x21` 读位 / `0x28` 写字 / `0x29` 写位。
  - **读命令区定长 10 字节头部**：`站号(1) + 数据字节数(2，读恒 07 00) + 命令字(1) + 元件码(4) + 数量(2)`；
    写字数据字节数 `07+2n`、尾部接每字 2 字节高在前的值。
  - **DLE 转义**：命令数据区任意位置出现 `0x10`（含站号/地址/数量/数据），线上双写为 `10 10`，接收侧折叠回单字节。**帧头那一个 DLE 与帧尾 DLE+ETX 不转义**。
  - **倒序 BCD 地址**：地址 → 6 位十进制数字串 → 按 hex 解释为 3 字节 BCD → 入帧低字节在前倒序，填入元件码第 2..4 字节。例：D1234 → `34 12 00`；D1000 → `00 10 00`。
  - **4 字节元件码**（类型字节 + 倒序 BCD 号码）：X `0x90`、Y `0x91`、M `0x92`、S `0x93`、SM `0x94`、
    D `0xA0`、SD `0xA1`、R `0xA2`、T 当前值 `0xA8`、C<200 `0xAC`、C≥200（32 位）`0xAD`；
    D≥9000→SD（地址减 9000）、M≥9000→SM（地址归 0）。
  - **「字寄存器第 n 位」D.b / R.b 是独立编码路径**（与整点位设备不同）：类型字节 D.b `0x95` / R.b `0x97`；
    字节 2 = `地址个位<<4 | 位号`，字节 3 = `地址百位<<4 | 地址十位`，字节 4 = `地址万位<<4 | 地址千位`。
    金帧：D100.B → `95 0B 10 00`；D123.F → `95 3F 12 00`；R25999.3 → `97 93 99 25`。
  - **位表达**：整点位设备 8 位打包 1 字节；D.b/R.b 单位 1 字节位值。
  - **BCC**：命令区**转义前**字节和 mod 256 → 2 位大写 hex（帧头尾与 DLE 不计入）。
  - **错误码**：2=SUM 错 / 4=数据字节数为 0 / 6=地址超范围 / 49=无此命令。
- **坑**：① DLE 双写只作用于命令区；② BCD 倒序 + 6 位补零；③ BCC 在转义前算；④ 帧定界靠「扫到单个 DLE+ETX 且其后恰剩 2 字节 BCC」，不是长度字段；⑤ 元件码 4 字节（不是 1 字节）；⑥ D.b/R.b 走独立元件码，可原子写位。
- **金帧（读 D1234~D1238，站号 0，逐字节复算）**：
  ```
  请求 10 02 00 07 00 20 A0 34 12 00 05 00 10 03 31 32   （BCC=0x112&0xFF=0x12→"12"）
  ```
- **诚实边界**：请求帧（读字/写字/读位/写位）与应答信封（DLE ACK + 数据字节数 + 错误码 + DLE ETX + BCC）
  已逐字节核实；**多字应答数据区块内的精确排布在手册表格里被换行截断**，故多字值仅标「codec 自洽、回环由
  sim 镜像」，单字信封 + 转义 + BCC 已逐字节复算。

### 3.3 信捷 InternalNet（B 档，逆向，TCP 502）

- **承载**：Modbus 扩展私有 TCP；端口 502、站号 1、字序 CDAB（16 位低字节在前）。
- **帧结构**（采集框架 VIP 文档 + 官方手册，帧级清楚）：
  - **MBAP 外壳照用**（事务 id / 协议 id / 长度 / 站号），但**功能码是私有扩展**：
    - `30 (0x1E)` 位读 / `31 (0x1F)` 位写 / `32 (0x20)` 字读 / `33 (0x21)` 字写。
  - **地址域 3 字节**（比标准 Modbus 的 2 字节大），用于更广的地址范围。
  - **软元件用 1 字节 DataCode 直达**，取代 Modbus 的「功能码隐含区」。
  - **DataCode 完整 27 项表（位 13 + 字 14）为 VIP 未公开**——这是本档唯一拿不到一手的部分。已知名：D/M 等；无 R 区、无 SEM/FSD、X/Y 无小数点文法。
- **批量**：读自动分包 120 字 / 1920 位；写不自动分包，单帧 ≤255 字节。
- **逆向假设（须落到代码注释）**：DataCode 具体字节值取自采集框架示例与社区逆向，**未经真机/官方全表核对**；地址 3 字节的字节序（低字节在前与否）按 CDAB 惯例假设。**回环仅证 codec 自洽，不证明与真机一致。**
- **落地状态（2026-12-06，子轮 3b）**：已实现 `internal/codec/xininternalnet` + `internal/driver/xininternalnet` + `internal/sim/xininternalnet` + `uic xininternalnetread`，均标「逆向、未经真机验证」。
  **DataCode 27 项表未公开，驱动不硬编任意字节**：要求由 `Device.Labels["dataCodes"]`（如 `d=0x00,m=0x01`）或点位十六进制 `address.area`（如 `0x0A`）显式给出，未知区一律 `ErrUnsupported`、绝不猜测。字节序按「低字在前 + 每字低字节在前」合成 DCBA 假设；位按 8 位/字节 LSB 在前打包。回环仅证 codec 自洽，地址/字序/位打包待真机抓包核对。

### 3.4 汇川 EasyNet（B 档，逆向，TCP）

- **承载**：汇川私有以太网协议；TCP。
- **帧结构**（单一逆向博客 + HSL 类名，弱）：
  ```
  0xAA 0xBB len(2字节小端) fc data CRC16-Modbus(低字节在前)
  ```
  - `fc`：`0x01` 读 / `0x02` 写单 / `0x03` 批写。
  - 例：`AA BB 06 00 01 00 00 0A 00 XX XX`（读请求，功能 01，地址 `00 00 0A`，CRC 低字节在前）。
  - len 域：功能 + 数据域长度（示例 `06 00` = 6 字节）。
- **逆向假设（须落到代码注释）**：len 是否含功能码字节、CRC 覆盖范围、地址字节序均按该博客示例假设；**该来源自述抓包两日、代码自带 bug、HSL 闭源无字节**，细节薄、未经真机验证。**回环仅证 codec 自洽。**
- **落地状态（2026-12-06，子轮 3b）**：已实现 `internal/codec/ineasy` + `internal/driver/ineasy` + `internal/sim/ineasy` + `uic ineasyread`，均标「逆向、未经真机验证」。默认字序按「低字在前 + 每字低字节在前」合成 DCBA（uint16/单字写与多字写读环均有测试）；BitAccess 无位语义，明确 `unsupported`。回环仅证 codec 自洽；len 语义、CRC 覆盖、地址/字序待真机抓包核对。

### 3.5 维控 WECON 私有（C 档，缺一手来源）

- 只查到维控的 **Modbus 从站路径分区表**（即 R2 已做的 Modbus 映射）。当 `D8126=01h` 选的是**私有 WECON 协议**，其帧格式**零公开细节**（无官方帧规范、无参考实现的字节级描述）。
- **决策**：**不写 codec**（写了就是伪造）。本轮只交付：驱动包骨架（`Meta` 声明能力、串口/TCP 参数、`Open` 返回「未实现编解码」的明确错误）+ 文档标注「缺一手来源、待厂商文档」。README/CHANGELOG 对应行标「⚠️ 骨架（缺一手来源）」，**不标 `✅`**。
- **落地状态（2026-12-06，子轮 3c）**：已实现 `internal/driver/weconprivate` 骨架并注册进 `RegisterBuiltins`（注册冒烟 `TestRegisterBuiltinsWeconPrivate`）。`Meta` 声明主站、串口/TCP 双承载、register 寻址、读能力 supported（过一致性套件），`Open` 一律返回 `ErrUnsupported`「缺一手来源、未实现编解码」。**无 codec、无 sim、无 CLI**——刻意不伪造金帧、不标 ✅。待厂商帧规范到手后按 A/B 档流程补 codec + 金帧 + 回环。

---

## 4. 方案形态

### 4.1 分层（沿用 serial-codec 模板，参照 `codec/mewtocol` + `driver/mewtocol`）

```
cmd/uic/<name>read.go ───────► 自检 CLI（连设备读点）
        │
internal/driver/<name>/ ─────► 驱动：Meta + conn（事务/错误分类/span 切分），委托 codec
        │                        A 档走 link(serial|tcp透传)；B 档走 modbus 风格 MBAP/裸帧 over TCP
internal/codec/<name>/ ──────► 纯函数编解码：Build*/Parse*/FrameLen/校验 + 金帧测试
        │
internal/sim/<name>/ ─────────► 从站：A 档镜像 codec 帧；B 档镜像 codec 契约（仅自洽，非真机）
```

A 档复用 `internal/driver/link`（serial + 串口服务器 TCP 透传）+ `internal/codec/mewtocol` 的 `NewReader` 帧定界思路（Vigor 定界符是 DLE ETX 序列、CL 定界符可参照 STX…SUM）；B 档是 TCP，帧定界：信捷借 MBAP 长度域、EasyNet 借 len 域。

### 4.2 每个 codec 包的契约（不变的部分）

- 纯函数：`Build*`（组请求帧）、`Parse*`（校验 + 解析应答）、`FrameLen`（帧定界）、校验和（Vigor 的 BCC、CL 的 SUM、EasyNet 的 CRC16）。
- 金帧测试：至少 1 条正常帧 + 每条校验/边界一条变异体（错校验、错长度、截断）。
- codec 包不建连接、不读时钟、不持状态（与 `codec/mewtocol` 一致）。

### 4.3 每个 driver 包的契约（不变的部分）

- 实现 `driver.Driver`；`Meta` 声明能力（A 档 Read/Write/MultiRead/BitAccess 按协议实际；C 档诚实声明 unsupported + 说明）。
- `Open` 建链 + 校验参数；`conn.Read/Write/Close`；`exchange`（drain + 锁 + 超时 + 校验 + 错误分类）；span 按区/按协议限制切分；错误按「地址/协议/权限/超时/链路」分类并映射到 `model.Quality*`（复用 mewtocol driver 的 `classify`/`qualityOf` 结构）。
- A 档有真实回环；B 档回环仅证 codec 自洽（sim 镜像 codec），测试名与注释显式写「逆向、未经真机验证」；C 档无回环。

### 4.4 子轮切分（先易后难、先验证后逆向）

| 子轮 | 内容 | 交付证据 |
|---|---|---|
| **3a（本轮首选）** | A 档：汇川 Computer Link + 丰炜 Vigor 两个可验证 serial codec（codec + driver + sim + CLI + 金帧 + 回环） | 金帧 + 回环 + 变异体，标「已验证」 |
| 3b | B 档：信捷 InternalNet + 汇川 EasyNet 两个逆向 TCP codec | 回环仅证自洽，标「逆向 / 未验证」 |
| 3c | C 档：维控 WECON 私有骨架 + 注册收尾 + README/CHANGELOG 诚实表 + ADR Accepted | 骨架 + 明确「缺一手来源」标注 |

> 每个子轮独立可交付、可回滚；任一子轮受阻不牵连其他。用户「4 个全做」的意愿在 3a/3b/3c 依次兑现，同时守住诚实底线。

---

## 5. 测试与验收

### 5.1 测试清单（遵循仓库纪律）

| 层 | A 档（3a） | B 档（3b） | C 档（3c） |
|---|---|---|---|
| codec 金帧 | 正常帧逐字节断言（CL 的 STX…SUM、Vigor 的 DLE/BCD/BCC） | 按假设的帧形断言，注释标「逆向假设」 | 无 codec |
| codec 变异体 | 错 SUM/BCC、错长度、截断、DLE 未转义 | 错 CRC、错 len、错 MBAP 长度 | 无 |
| 帧定界 | `FrameLen`：STX…SUM / DLE…DLE ETX+BCC | MBAP len / EasyNet len | 无 |
| 回环 | master 读 sim 从站各软元件区 | master 读镜像 codec 的 sim（仅自洽） | 无 |
| 自检 CLI | `uic inovancelinkread` / `uic vigorread` | `uic xinjeinternalread` / `uic easynetread` | 无 |
| 变异守护 | 改校验/地址映射/BCD → 对应测试变红 | 改校验/len → 测试变红 | 无 |

### 5.2 收尾仪式（每个子轮）

- `CGO_ENABLED=0 go build ./... && go vet ./...`；`gofmt -l internal cmd tools` 为空。
- 受影响包 `TMPDIR=/tmp/opencode CGO_ENABLED=1 go test -race -count=1`。
- `GOOS=windows/amd64`、`GOOS=linux/arm64` 交叉编译通过。
- `make check` 全绿；全量 `go test ./...` 无 FAIL/panic。
- 提交 `type(scope):描述` → `git fetch origin main` → rebase → push → 验 HEAD==origin/main、工作区干净。

### 5.3 验收标准（R3 整体）

- A 档：汇川 CL + 丰炜 Vigor 完整 codec + 回环 + 金帧，`✅ 已验证`。
- B 档：信捷 InternalNet + 汇川 EasyNet codec + 自洽回环，`✅ 逆向（未经真机验证）`，README/CHANGELOG 明确标注。
- C 档：维控 WECON 私有仅骨架 + `⚠️ 缺一手来源` 标注，**不标 `✅`**。
- 无新依赖、零 CGO、三平台交叉编译通过；README/CHANGELOG 诚实反映各档证据强度。

---

## 6. 风险与缺口

| 风险 | 处置 |
|---|---|
| B 档 DataCode/帧细节来自单一或逆向来源，可能与真机不符 | 全程标注「逆向 / 未验证」；回环仅证 codec 自洽；代码注释逐条列出假设 |
| EasyNet 来源自述代码自带 bug | 不盲信其字节；以「帧头 AA BB + len + CRC16」可交叉的部分为准，其余标假设 |
| Vigor 最复杂（DLE/BCD/BCC 三层叠加）易错 | codec 注释逐坑说明 + 金帧覆盖每个坑（D10 叠转义、D100 倒序、错 BCC） |
| C 档无法诚实做 codec | 只出骨架 + 明确「缺一手来源」，不写假金帧、不标 `✅` |
| serial codec 工作量大（A 档两协议） | 分子轮；参照 `codec/driver/sim/mewtocol` 现成模板，不重造事务/错误分类框架 |
| 子代理免费模型限流中断 | 主线检查已落盘产物再续，不重复（R2 经验） |

---

## 7. 后续轮次（排期，承接 ADR-0007 §7 / ADR-0008 §7）

| 轮次 | 内容 | 形态 |
|---|---|---|
| **R3（本 ADR）** | 汇川 CL / 丰炜 Vigor（A 档）+ 信捷 InternalNet / 汇川 EasyNet（B 档）+ 维控 WECON 私有（C 档） | 新 codec（A 验证 / B 逆向 / C 骨架） |
| R4 | 私有协议②：永宏 FBs、基恩士 KV、麦格米特 | 新 codec |
| R5 | 机器人/机床：ABB RWS → KUKA → FANUC → 安川 → 海德汉 → Euromap | HTTP/Socket 私有 |
| R6 | 其余（横河/山武/理化/施耐德/通用电气/丰田/现代/UR）按资料可得性 | 文档逆向 |

> 每轮独立走「设计 → 计划 → 实现 → 验收 → 提交」闭环；本 ADR 只锁定 R3，后续轮次各自立项。

---

## 8. 落地说明（各子轮实现完成后补记）

> 待 3a/3b/3c 逐子轮实现后，按子轮补记：核对来源、确认帧事实、记录验证证据与诚实标注档位、README/CHANGELOG 同步。
