# LS XGT / GE SRTP / 横河 FA-M3 Link —— 可实现性深研（2026-12）

> **文档性质**：针对 ThingsGateway「PLC 与控制器」三个采集插件（LS XGT、GE SRTP、Yokogawa Link）的帧级可行性评估，结合本项目 `unified-industrial-communication` 现有代码，给出「一手来源可得性 + 可实现性 + 实现范围」结论。
> **配套总览**：`06-thingsgateway-plc-coverage.md`。
> **一手来源**：全部基于官方手册/权威规范，未采信二手转述。
> - **LS XGT**：LSIS 官方 XGL-XGK/XGI Ethernet 模块手册（`sol.ls-electric.com` / `ssq.ls-electric.com` 多版本 EN PDF）+ PMC 学术论文《Sensors》表 2/3/4（独立交叉印证帧结构）+ ciaoly Wireshark XGT 解析器。
> - **GE SRTP**：GE 官方 Horner《SRTP》内置协议说明 + CISA ICSNPP-GE-SRTP（Zeek/Spicy 官方解析器）+ 学术论文《Leveraging the SRTP protocol…Series 90-30》。**注意：GE 无免费独立规范，详见 §0 与 §4 判定。**
> - **横河 FA-M3**：Yokogawa 官方《Personal Computer Link Command》IM 34M6P41-01E（完整命令手册，含帧格式/校验和/设备码）。

---

## 0. 一句话结论

| 协议 | 一手来源 | 可实现性 |
|---|---|---|
| **LS XGT** | ✅ 官方英文手册完整公开 | **可实现**（二进制 TCP/UDP + ASCII，规范齐全） |
| **横河 FA-M3 PC Link** | ✅ 官方命令手册完整公开 | **可实现**（串口 ASCII 请求-响应，规范齐全） |
| **GE SRTP** | ⚠️ **无免费独立规范**，仅 NDA 手册 + 逆向/官方解析器 | **谨慎可实现**（一手规范需 NDA，但帧结构已被 CISA 解析器 + 学术论文完整还原，可作「事实标准」实现，须在文档标注来源） |

> **关键差异**：LS XGT 与横河 FA-M3 有**完整公开官方手册**，属正常「可实现」；GE SRTP 的**字节级规范在 GE 是 NDA -only**（Emerson 注册才能下 GFK-2224/1856/2225、GFK-0528），但其帧结构已被 **CISA 官方 ICSNPP 解析器（Spicy/Zeek，Apache-2.0）** 和学术论文完整还原——按项目纪律可基于「事实标准 + 官方解析器」实现，但必须在驱动描述/注释里**显式标注一手规范来源为 NDA**，不可声称「官方公开规范」。

---

## 1. LS Electric XGT

### 1.1 定义与传输
- **传输**：XGT dedicated protocol，可走 **TCP（端口 2004）与 UDP（端口 2005）**——两种都支持，本项目 `transport.DialTCP`/`transport.DialUDP` 都可用。
- **变体**：① **XGT 专用二进制帧**（主，下面详述）；② **ASCII 帧**（ENQ/ACK/NAK/EOT/ETX 控制码，见 Cnet 模块手册 §7.2）。优先实现二进制帧。

### 1.2 帧结构（来自官方手册 + PMC 学术表，双源印证）

**Company Header（固定 20 字节）**：
| 字段 | 大小 | 值 |
|---|---|---|
| Company ID | 10 | `"LSIS-XGT"` + `00 00`（4C 53 49 53 2D 58 47 54 00 00）或 `"LGIS-GLOFA"` |
| PLC Info | 2 | 客户端→服务端忽略；服务端→客户端含 CPU 类型/系统状态位 |
| CPU Info | 1 | XGK=0xA0、XGI=0xA4、XGR=0xA8、XGB(MK)=0xB0… |
| Source of Frame | 1 | 客户端(HMI)→服务器：`0x33`；服务器→客户端：`0x11` |
| Invoke ID | 2 | 帧序号，应答需回带（匹配请求/应答，**复用本项目事务号匹配模式**） |
| Length | 2 | 命令结构字节数（大端？需按金帧确认字节序——手册示例 `0E00`→实为 0x000E，即**小端**） |
| Ethernet Position | 1 | bit0-3 槽号、bit4-7 基座号 |
| Reserved(BCC) | 1 | `0x00`（手册示例填 00，可不校验） |

**Command 区（4 字节）**：指令码（2，小端如 `5400`=读）+ 数据类型（2，如 `0200`=Word、`0000`=Bit、`0300`=DWord、`0400`=LWord、`1400`=连续 Byte）

**结构化数据区**：Reserved(2) + Number of blocks(2) + Length of variables(2) + 变量名（如 `%MW0`、`%MB0`、`%MX2764`）+ 数据个数(2) + 数据

**应答**：ACK 帧（Error status = `0000`）或 NAK 帧（Error status ≠ 0 + 2 字节错误码）。

### 1.3 命令码
读请求 `5400` / 读应答 `5500` / 写请求 `5800` / 写应答 `5900`（小端字节序）。

### 1.4 可实现性
✅ **可实现**。官方手册字节级完整，PMC 学术论文 + CISA 级 Wireshark 解析器提供**金帧交叉印证**。设备地址用直接变量名（`%MW0`/`%MX2764`），位寻址 `%MX<字>*16+<位>`（手册明确公式）。
- 复用：`transport.DialTCP`/`DialUDP`；Invoke ID 匹配复用 `enip`/`modbus` 的「请求记序号、应答只认相等」模式。
- 新写：`internal/codec/xgt/`（Company Header 编解码 + 变量名解析 + 校验和）。

---

## 2. GE SRTP

### 2.1 定义与传输
- **传输**：**TCP 端口 18245**（标准 GE 端口，现场少改）。
- **本质**：SRTP = SNP（Serial Network Protocol）over TCP，类似「Modbus TCP 承载 Modbus RTU」——应用命令不变，校验交给 TCP（**帧内无 CRC/LRC**）。
- **握手**：建连后先发一帧 **56 字节全零帧**，PLC 应答即会话建立，之后读写。

### 2.2 帧结构（来自 Horner 官方 + CISA ICSNPP + 学术论文）
- **固定 56 字节帧头 + N 字节数据**。
- **Length 字段**：offset 4–5，小端。
- **帧标识（首字节）**：请求 `0x02` / 应答 `0x03`；非 `0x03` 即错误。
- **服务请求码**（Horner 官方列出）：
  | 码 | 服务 | 用途 |
  |---|---|---|
  | `0x00` | PLC_SSTAT | 读 PLC 状态 |
  | `0x01` | PLC_LSTAT | 读逻辑状态 |
  | `0x04` | READ_SMEM | **读寄存器**（采集主力） |
  | `0x07` | WRITE_SMEM | **写寄存器** |
  | `0x10` | CHG_PRIV_LEVEL | 改权限级 |
  | `0x43` | RET_CONFIG_INFO | 配置信息 |
  | `0x4F` | SESSION_CONTROL | 会话控制 |
  | `0x61` | PLC_FEATURES_SUPP | 特性查询 |
- **寄存器类型码**（READ/WRITE_SMEM 用）：`%R`=8(16bit)/`%AI`=10(16bit)/`%AQ`=12(16bit)/`%I`=16(1bit)/`%Q`=18(1bit)/`%T`=20/`%M`=22/`%S`=30(1bit) 等。
- **数据类型**：16 位有符号整数为主；`%RD`=32 位有符号（两个连续 %R）、`%RF`=32 位浮点（两个 %R，低字在前）。

### 2.3 可实现性判定
⚠️ **谨慎可实现（一手规范 NDA，但事实标准已还原）**。
- **一手来源状态**：GE **没有免费公开的字节级规范**。官方手册 GFK-2224/1856/2225（SRTP）、GFK-0528（SNP 串口）需 Emerson 注册 NDA 下载。Chipkin FieldServer 文档、学术论文为**逆向**。
- **但事实标准充分**：**CISA 官方 ICSNPP-GE-SRTP 解析器**（Spicy，Apache-2.0，GitHub `cisagov/icsnpp-ge-srtp`）已实现字段解析，学术论文给出 56 字节头 + 服务码 + 寄存器类型，足以做金帧。
- **结论**：可基于「CISA 官方解析器 + 学术论文」实现，驱动描述**必须标注**「一手规范为 GE NDA 手册，帧结构依据 CISA ICSNPP 解析器与公开论文还原」，符合项目「缺公开一手来源时标注来源、不静默」的纪律。若坚持「必须有公开官方手册」硬标准，则归「骨架」档；但 SRTP 与纯私有协议（`ineasy`）不同——它有官方解析器级事实标准，建议按可实现但显式标注来源处理。

### 2.4 复用点
- `transport.DialTCP`（端口 18245）；56 字节头 + 全零握手帧是新 codec 逻辑。
- SNP 串口形态（如需）走 `serialport`，但 SRTP 本身是 TCP。

---

## 3. 横河 FA-M3 Personal Computer Link

### 3.1 定义与传输
- **传输**：**串口 RS-485**（PC Link 模块 F3LC11/F3LC12，或 UT Link 模块）。注意 FA-M3 的 **FA Link H** 是控制器间令牌总线（不在本协议范围），**PC Link** 才是上位机采集协议。
- **形态**：串口 ASCII 请求-响应，与本项目 `hostlink`（Omron Host Link）**结构高度同型**（STX/命令/参数/校验和/ETX）。

### 3.2 帧结构（来自官方 IM 34M6P41-01E）
```
命令帧： STX | 站号 | CPU号 | 响应等待时间 | 命令 | 参数 | 校验和 | ETX | 结束符
应答帧： STX | 站号 | CPU号 | 命令响应 | 校验和 | ETX | 结束符
```
- **STX=0x02、ETX=0x03**；命令字符**只用大写 A–Z**（ASCII 0x41–0x5A）。
- **校验和**：命令帧与应答帧各算各的（手册明说）。
- **站号/CPU号**用于多站寻址（FA-M3 支持）。
- **设备位访问 / 字访问**两组命令；设备码见手册设备表（D 数据寄存器、B 文件寄存器、X/Y/I 继电器、T/C 定时计数器等）。

### 3.3 可实现性
✅ **可实现**。官方命令手册完整公开（Yokogawa `web-material3.yokogawa.com` PDF），帧格式/校验和/设备码齐全。
- 复用：`internal/driver/hostlink` + `internal/codec/hostlink` 的**串口 ASCII 主控范式**（STX/ETX 分帧、站号、校验和、命令-响应）——结构与 FA-M3 PC Link 几乎同型，可直接借鉴/部分复用 framing。
- 新写：`internal/codec/yokogawa/`（PC Link 命令编解码 + 设备码解析）。

---

## 4. 汇总判定

| 协议 | 公开官方手册 | 官方解析器/事实标准 | 判定 | 驱动 ID 建议 |
|---|---|---|---|---|
| LS XGT | ✅ 有（多版本 EN PDF） | ✅ Wireshark 解析器 | **可实现** | `lsis-xgt`（transports tcp+udp） |
| 横河 FA-M3 PC Link | ✅ 有（IM 34M6P41） | — | **可实现** | `yokogawa-link`（transport serial） |
| GE SRTP | ❌ NDA-only | ✅ CISA ICSNPP | **可实现但须标注来源** | `ge-srtp`（transport tcp 18245） |

三者均**纯 Go、零 CGO、可交叉编译**，完全符合核心硬边界。无一是「缺一手来源只能骨架」——SRTP 的 NDA 限制由「CISA 官方解析器事实标准 + 显式来源标注」补足。

---

## 5. 实现范围草案

### 5.1 LS XGT（优先，规范最全 + 双传输）
```
internal/codec/xgt/xgt.go     # Company Header(20B) 编解码、命令码、变量名解析、校验和
internal/driver/lsisxgt/       # Meta(transports=[tcp udp])、Open、Invoke ID 匹配读写
internal/sim/lsisxgt/          # 内置从站回环测试（仿 sim/modbus）
```
金帧来源：官方手册示例 `4C5349532D584754…5400 0200 0000 0100 0400 254D5730`（读 %MW0）+ PMC 表 + Wireshark 解析器样本。

### 5.2 横河 FA-M3 PC Link
```
internal/codec/yokogawa/       # PC Link 命令、校验和、设备码
internal/driver/yokogawalink/  # Meta(transports=[serial])，复用 hostlink 串口 framing 范式
```
金帧来源：IM 34M6P41 命令/应答图（STX…ETX）+ 校验和算法。

### 5.3 GE SRTP
```
internal/codec/srtp/           # 56 字节头、全零握手、READ/WRITE_SMEM 服务码、寄存器类型
internal/driver/gesrtp/        # Meta(transports=[tcp])，端口 18245
```
金帧来源：CISA ICSNPP-GE-SRTP 解析器字段定义 + 学术论文帧图。**驱动描述须标注 NDA 来源限制。**

---

## 6. 风险 / 不确定点

1. **LS XGT 字节序**：Length 字段手册示例 `0E00`/`1000` 显示为小端，但需金帧最终确认（PMC 表与手册示例要交叉验证）。Invoke ID 匹配务必正确（UDP 形态尤甚）。
2. **LS XGT 变量名解析**：直接变量（`%MW0`）vs 位变量（`%MX2764`=字*16+位）的换算要严格按手册；地址→寄存器偏移的映射表需覆盖常用设备。
3. **GE SRTP 来源合规**：必须在驱动 Meta.Description / 注释显式写「一手规范为 GE NDA 手册，帧结构依据 CISA ICSNPP 解析器 + 公开论文还原」，否则违反项目「不声称有公开规范」纪律。**这是本族唯一合规敏感点。**
4. **GE SRTP 设备族差异**：90-30/90-70/PACSystems/RX3i 的寄存器可用范围不同（PcVue 给出各型号 I/Q/R/AI/AQ 范围表），驱动需按设备类型约束。
5. **横河 PC Link 串口参数**：8 数据位/偶校验/1 停止位（手册默认），需与 `serialport` 配置对齐；多站需站号寻址。
6. **三协议仿真从站**：LS XGT/横河/GE 都需内置从站做可复现回环测试（仿 `internal/sim/modbus`），否则金帧无法端到端验证。

---

## 7. 要点摘要（≤250 字）

- **LS XGT**：✅ 可实现。LSIS 官方英文手册完整公开（TCP 2004/UDP 2005），20 字节 Company Header + 命令码 + 变量名寻址，PMC 论文 + Wireshark 解析器双源印证金帧。**规范最全，建议优先。**
- **横河 FA-M3 PC Link**：✅ 可实现。官方命令手册 IM 34M6P41 公开，串口 ASCII（STX/站号/CPU/命令/校验和/ETX），与本项目 `hostlink` 串口范式同型，可复用 framing。
- **GE SRTP**：⚠️ 谨慎可实现。一手字节级规范是 GE **NDA-only**（需注册），但帧结构已被 **CISA 官方 ICSNPP 解析器 + 学术论文完整还原**（56 字节头、TCP 18245、全零握手、READ/WRITE_SMEM）。可按事实标准实现，但驱动**必须显式标注**「规范为 NDA，来源为 CISA 解析器」，不可声称公开官方手册。

三者均纯 Go、零 CGO、可交叉编译。合规上唯一敏感点是 GE SRTP 的来源标注。建议落地顺序：LS XGT → 横河 FA-M3 → GE SRTP。
