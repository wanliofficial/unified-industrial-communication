# ADR-0010｜R4 私有协议②：永宏 FATEK FACON / 基恩士 KV 上位链路 / 麦格米特 Modbus profile

- **状态**：已接受（Accepted，2026-12-06）——子轮 4a（永宏 FACON）已落地并经厂商手册逐字节核实；4b（基恩士 KV 上位链路）已落地（核心命令 A 档手册金帧、扩展命令 codec 自洽）；4c（麦格米特 Modbus profile）已落地为**配置式 profile**（无厂商地址表，需现场配置 `labels.areas`，不标 ✅）
- **决策日期**：2026-12-06
- **决策者**：架构组
- **影响范围**：`internal/codec/facon/`（新 codec）、`internal/driver/facon/`（新驱动）、`internal/sim/facon/`（新从站）、`cmd/uic/faconread.go`（新自检 CLI）、`cmd/uic/main.go`（命令表 / usage / `sim -protocol facon`）、`internal/pointtable/address.go`（facon 地址策略 + FINS 单字母别名按协议收窄）、`internal/runtime/runtime.go`（`RegisterBuiltins` 注册）、`README.md`（品牌支持表 / 目录表）、`CHANGELOG.md`
- **相关文档**：ADR-0009（R3 私有协议①，R4 排期来源）、ADR-0008（R2 维控/信捷 Modbus，profile 复用模板）、`docs/03-product/04-driver-sdk-spec.md`（驱动契约）、`docs/01-project-analysis/PA-analysis-competitor-gateways.md`（南向缺口盘点）

---

## 1. 决策摘要

1. **R4 承接 ADR-0009 §7 的排期**：私有协议②共三个对象——**永宏 FATEK FBs（FACON）**、**基恩士 KEYENCE KV（上位链路）**、**麦格米特（Megmeet）**。用户已拍板三者全做，顺序为 **FACON → KV 上位链路 → 麦格米特**。
2. **按「帧级细节可得性」分档，而不是按品牌大小**：
   - **A 档｜可验证**：**永宏 FACON**——厂商一手手册《Appendix 1 FATEK Communication Protocol》（resource.fatek.com）有完整帧图与逐字节示例，可做金帧 + 回环，标「已验证」。**基恩士 KV 上位链路**同为 A 档候选（ASCII 全帧、握手 `CR`/`CQ`、`RDS`/`WRS`、错误码 E0~E6，有厂商手册 + 社区逐字符测试佐证），子轮 4b 落地。
   - **profile｜复用 Modbus**：**麦格米特**不做新 codec，而是**标准 Modbus 地址映射 profile**（复用 `internal/driver/modbus`，只补软元件区 → 四区的映射与地址基准），子轮 4c 落地。这是 R1/R2 已反复验证的形态。
3. **每个子轮独立走「设计(ADR) → 计划 → 实现 → 验收 → 提交」闭环**，独立可交付、可回滚；4a 先做（一手来源最硬），4b 次之，4c 最后（纯映射，风险最低但需现场地址表）。
4. **零 CGO、零第三方依赖、Go、三平台交叉编译**（ADR-0001/0004）；serial 走既有 `internal/transport/serialport` + `internal/driver/link`，不新增依赖。

一句话理由：

> R4 里真正需要「新写并验证 codec」的只有 FACON 与 KV；麦格米特本质是 Modbus 地址翻译。把三者都当成「新 codec」会平白放大风险，把 FACON 也当成「逆向」则会浪费一份现成的一手手册。因此本轮的核心决策是**「哪一个值得新写 codec、哪一个只需 profile」**，以及**「A 档用厂商手册的哪个示例当金帧」**。

---

## 2. 背景：为什么 R4 不是「再写三个 codec」

### 2.1 三个对象的协议本质不同

| 对象 | 承载 | 帧形态 | 是否新写 codec |
|---|---|---|---|
| 永宏 FATEK FBs | serial（RS-232/485）/ 串口服务器 TCP 透传 | **ASCII**：`STX 站号(2 hex) 命令(2) 本文 LRC(2 hex) ETX` | **是**（A 档，厂商手册） |
| 基恩士 KV 上位链路 | serial / TCP 8501 透传 | **ASCII**：`CR`/`CQ` 握手、`RDS`/`WRS` 批量、错误码 `E0`~`E6` | **是**（A 档候选） |
| 麦格米特 | Modbus RTU/ASCII/TCP | 标准 Modbus 帧 | **否**（复用 `internal/codec/modbus`，只加地址 profile） |

### 2.2 被触碰的硬约束

| 约束 | 来源 | 本决策如何处置 |
|---|---|---|
| 零 CGO、单二进制、三平台交叉编译 | ADR-0001 | 纯标准库实现 codec；`go.mod` 不变 |
| 依赖有限且可枚举 | ADR-0004/0005 | **不新增依赖** |
| 驱动契约稳定 | driver-sdk-spec | 新驱动实现既有 `driver.Driver`，不改 SDK 契约；麦格米特复用 modbus 驱动 |
| 测试纪律（金帧 + 变异体 + 回环 + `-race`） | 仓库惯例 | A 档走完整金帧 + 回环 + 变异体；profile 走 modbus 现有测试链路 |
| **诚实：不假装验证过** | 本会话纪律（贯穿 R1–R3） | 金帧只引用**厂商手册原样示例**；回环只证 codec 自洽，不冒充真机 |

### 2.3 地址层的一处真实冲突（本轮必须处理）

`internal/pointtable/address.go` 的寄存器前缀识别用一张**全局区名并集**，且 FINS 的 `d`→`dm` 单字母别名此前**无条件应用**。FACON 的数据寄存器恰好也叫 `D`：若不加约束，点表里 `d:12`（FACON 的 D12）会被归一化成 `dm:12`，于是「同一份点表换个 `protocol` 就报 area 无效」。

处置：**别名只在拥有它的协议里生效**（`protocol == "fins" || "hostlink"` 才应用 FINS 别名），并新增 facon 白名单（位区 `x/y/m/s/t/c` + 字区 `d/r/rt/rc/f`）与 bitless 集（位区的布尔量按点号、不带位号）。这是本轮唯一动到共享地址层的改动，必须有回归测试钉死 `d:12` 不被吃掉。

---

## 3. 各协议的帧事实（只记录已查证到字节级的部分）

> §3.1 已由厂商手册逐字节核实；§3.2 为 4b 待落地前的事实备忘；§3.3 为 profile 形态。查证不到的明确写「未查到」，不臆造。

### 3.1 永宏 FATEK FACON（A 档，已验证）

- **承载**：RS-232/485 编程口，或串口服务器 TCP 透传（同一串字节）。出厂参数多为 **9600-7-E-2**（驱动 `ConfigFields` 默认即此；改成 8/无校验会「能发不能收」）。
- **帧形**（ASCII）：
  ```
  STX(0x02) 站号(2 hex) 命令(2) 本文(n) LRC(2 hex) ETX(0x03)
  ```
- **站号**：**两位十六进制**（站号 16 在线上是 `"10"`，不是 `"16"`）。与 Mewtocol 的十进制站号相反，是跨协议迁移最易带错的一处。
- **LRC**：从 **STX 起**逐字节累加、mod 256，再编两位大写 HEX。手册命令 40 示例 `02 30 31 34 30 43 37 03` 的 `C7` 已复算：`02+30+31+34+30 = C7`。**务必记住范围含 STX、不含 LRC 自身与 ETX。**
- **命令**：
  - `44H` 读连续位（1~256 点，`N=00H` 表示 256）；`45H` 写连续位；
  - `46H` 读连续字（1~64 字）；`47H` 写连续字；
  - `40H` 读 PLC 状态；`41H` RUN/STOP。
- **计数在地址之前**（手册示例钉死）：读 R12 起 3 字 → 本文 `03` + `R00012`；写 WY8 起 2 字 → 本文 `02` + `WY0008` + `AAAA5555`。
- **地址宽度**：
  - 位区**单点**定长 **5 字符**：区码 + 4 位十进制（`M0100`）；
  - 字区定长 **6 字符**：`D/R/F` = 1 字母 + 5 位（`D00012`），`RT/RC` = 2 字母 + 4 位（`RT0000`）；
  - 位区**按字**访问：`W` + 区码 + 4 位（`WX0000` / `WY0008`）。
- **字内字节序**：**高字节在前**。手册 §46 示例 R12=`10A5H` 在线上即 `"10A5"`；多字值默认按大端（ABCD）解释，需要交换的现场显式配置 `byteOrder`。
- **错误码**：`0` 无错 / `2` 非法值 / `4` 格式非法或命令不可执行 / `5` 梯形图校验错 / `6` PLC ID 不符 / `7` 语法错 / `9` 功能不支持 / `A` 非法地址。
- **收帧**：无长度字段，唯一边界是 `ETX(0x03)`；`Reader` 丢弃 STX 之前的噪声（防止上一轮迟到应答被当成新应答，导致值永远滞后一轮）。
- **落地范围**：位区布尔量按点走 44/45；字区（含位区按字、字区上的布尔量）走 46/47。**字区上的布尔点位可读不可写**——协议没有「数据寄存器第 n 位」的写命令，写它只能读字改位再写回（一次非原子写），故明确拒绝并提示按整字写。

### 3.2 基恩士 KV 上位链路（4b 已落地；核心命令 A 档、扩展命令 codec 自洽）

- **承载**：serial 或 TCP 8501 透传；**ASCII**。
- **握手**：上位机发 `CR`，PLC 回 `CC`；`CQ`→`CF`（可继续）。`RDS` 批量读、`WRS` 批量写。
- **错误码**：`E0`~`E6`（命令/地址/数据长度/执行故障等），`OK` 表成功。
- **证据强度**：厂商上位链路手册 + 社区逐字符测试/服务类名。子轮 4b 落地时须按手册把**每条命令的正文布局、地址宽度、批量上限、数据打包**逐条核实后再写金帧；核实不到的按「未查到」标注，不硬编。

### 3.3 麦格米特 Modbus profile（4c 已落地，配置式）

- **形态**：**不写新 codec**，复用 `internal/driver/modbus`。只新增一个 profile：把麦格米特的软元件区（如 `D`/`M`/`X`/`Y` 等）映射到 Modbus 四区并给出地址基准，与 R1 Delta、R2 维控/信捷同一做法。
- **前提**：需要现场的软元件地址表（区 → Modbus 区 + base，X/Y 是否八进制）。**没有地址表就不猜**：profile 以 `labels` 显式配置为主，缺省只覆盖能确证的区。
- **落地结论**：仓库没有经确认的麦格米特地址表，因此 4c 交付的是**完全配置式 profile**——厂商区名一律由 `labels.areas` 给出目标区与 base；缺省只保留四个标准 Modbus 区的恒等映射（这是 Modbus 定义，不是猜测）。详见 §8.3。

---

## 4. 方案形态

### 4.1 分层（沿用 serial-codec 模板，参照 `codec/driver/sim/mewtocol`）

```
cmd/uic/<name>read.go ───────► 自检 CLI（连设备读点）
        │
internal/driver/<name>/ ─────► 驱动：Meta + conn（事务/错误分类/span 切分），委托 codec
        │                        A 档走 link(serial|串口服务器 TCP 透传)
internal/codec/<name>/ ──────► 纯函数编解码：Build*/Parse*/FrameLen/校验 + 金帧测试
        │
internal/sim/<name>/ ────────► 从站：镜像 codec 的收帧/组帧（主从共用同一份，防漂移）
```

麦格米特例外：没有 `codec/<name>`、`driver/<name>`、`sim/<name>` 新包，只在地址策略/profile 层登记，主体复用 modbus。

### 4.2 每个 codec 包的契约

- 纯函数：`Build*`（组请求）、`ParseRequest`/`ParseResponse`（校验 + 解析）、`FrameLen`（帧定界）、校验和（FACON 的 LRC）。
- 金帧测试：至少一条**厂商手册原样**正常帧 + 每条校验/边界一条变异体（错 LRC、截断、错站号、越界计数）。
- codec 包不建连接、不读时钟、不持状态（与 `codec/mewtocol` 一致）。

### 4.3 每个 driver 包的契约

- 实现 `driver.Driver`；`Meta` 声明能力（FACON 的 Read/Write/MultiRead/BitAccess 均按协议实际）。
- `Open` 建链 + 校验参数；`conn.Read/Write/Close`；`exchange`（drain + 总线锁 + 超时 + 站号/回显校验 + 错误分类）；span 按区/按协议上限切分；错误映射到 `model.Quality*`。
- A 档有真实回环（主站读内置从站）；测试名与注释显式写「codec 自洽 / 真机待核」。

### 4.4 子轮切分

| 子轮 | 内容 | 交付证据 |
|---|---|---|
| **4a（已完成）** | 永宏 FACON：codec + driver + sim + CLI + 地址策略 + 注册 | 厂商手册金帧 + LRC 变异 + 回环 + `uic faconread` |
| **4b（已完成）** | 基恩士 KV 上位链路：新 codec + driver + sim + CLI + 地址策略 + 注册 | 核心命令手册金帧（标 `✅`）+ 扩展命令 codec 自洽 + 回环 + `uic keyenceread` |
| 4c | 麦格米特：Modbus 地址 profile | 复用 modbus 回环 + 地址映射测试 |

---

## 5. 测试与验收

### 5.1 测试清单（4a 实际落地）

| 层 | 覆盖 |
|---|---|
| codec 金帧 | 手册命令 40/41/46/47 请求与应答逐字节断言；44 用独立复算的 `LRC=4AH` |
| codec 变异体 | 改正文/改 LRC → `ChecksumError`；奇偶长度/非 hex 字数据被拒；257 点 / 65 字越界被拒 |
| 地址文法 | `D00012`/`RT0007`/`WX0008`/`M0100` 宽度；`d:12` 不被 FINS 别名吃掉；位区 bitless、字区 bool 需位号 |
| 帧定界 | `FrameLen` 完整/截断/前缀噪声；`Reader` 单帧/分片/双帧/超长/EOF |
| 回环 | 字区往返、uint32 跨两字、位区往返、位区按字、字区 bool 读、Probe、错站号无应答 |
| 自检 CLI | `faconread` span 构造（位区/字区/字区 bool/位区按字）单测；命令表与 usage 一致性测试 |

### 5.2 收尾仪式（每个子轮）

- `CGO_ENABLED=0 go build ./... && go vet ./...`；`gofmt -l internal cmd tools` 为空。
- 受影响包 `TMPDIR=/tmp/opencode CGO_ENABLED=1 go test -race -count=1`。
- `GOOS=windows/amd64`、`GOOS=linux/arm64` 交叉编译通过（`CGO_ENABLED=0`）。
- `make check` 全绿；全量 `go test ./...` 无 FAIL/panic。
- 提交 `type(scope):描述` → `git fetch origin main` → rebase → push → 验 HEAD==origin/main、工作区干净。

### 5.3 验收标准（R4 整体）

- 4a：FACON 完整 codec + 回环 + 厂商手册金帧，标 `✅ 已验证`。
- 4b：KV 上位链路核心命令（握手/RDS/WRS/位读写/错误码/格式/软元件表）手册金帧标 `✅`；扩展命令（ST/RS/STS/RSS/MBS/MWS/MBR/MWR/M0/M1/?K/?M/?E/WRT/RDC/BE/URD/UWR）与 64 位拼装标「codec 自洽」。
- 4c：麦格米特 Modbus profile 可读可写，复用 modbus 回环与地址映射测试。
- 无新依赖、零 CGO、三平台交叉编译通过；README/CHANGELOG 诚实反映各子轮证据强度。

---

## 6. 风险与缺口

| 风险 | 处置 |
|---|---|
| 共享地址层加 facon 白名单时误伤其它协议 | FINS 单字母别名按协议收窄 + `TestPolicyForFacon` 回归钉死 `d:12` |
| 手册示例之外的命令/地址边界未逐条验证 | 金帧只引用手册原样示例；其它边界用「codec 自洽」测试，不冒充真机 |
| KV 上位链路细节（地址/批量/打包）核实不全 | 4b 先按手册逐条核实再写金帧，缺的部分标「未查到」，不硬编 |
| 麦格米特缺现场软元件地址表 | profile 以显式配置为主，缺省只覆盖能确证的区，绝不猜 base |
| 真机字节序差异 | FACON 字内高字节在前已由手册确认；多字顺序默认 ABCD，可用 `byteOrder` 覆盖 |
| serial 现场参数（7E2/8N1）差异 | `ConfigFields` 给出出厂默认并在 `faconread` 探活失败时打印排查顺序 |

---

## 7. 后续轮次（承接 ADR-0009 §7）

| 轮次 | 内容 | 形态 |
|---|---|---|
| **R4（本 ADR）** | 永宏 FATEK（FACON）/ 基恩士 KV（上位链路）/ 麦格米特（Modbus profile） | 新 codec ×2 + profile ×1 |
| R5 | 机器人/机床：ABB RWS → KUKA → FANUC → 安川 → 海德汉 → Euromap | HTTP/Socket 私有 |
| R6 | 其余（横河/山武/理化/施耐德/通用电气/丰田/现代/UR）按资料可得性 | 文档逆向 |

> 每轮独立走「设计 → 计划 → 实现 → 验收 → 提交」闭环；本 ADR 锁定 R4，后续轮次各自立项。

---

## 8. 落地说明（各子轮实现完成后补记）

### 8.1 子轮 4a：永宏 FATEK FACON（2026-12-06，已完成）

- **codec** `internal/codec/facon`：`STX`/`ETX` 定界、`LRC`（含 STX）、站号两位 HEX、区域表（位区 `x/y/m/s/t/c` + 字区 `d/r/rt/rc/f`）、命令 44/45/46/47/40/41 的 `Build*` 与 `ParseResponse`/`ParseRequest`/`BuildResponse`/`BuildErrorResponse`、位/字地址文法、`DecodeBits`/`DecodeWords`/`ParseCount`、`FrameLen`、`Reader`。金帧取手册 40/41/46/47 原样示例 + 44 的独立复算帧（`LRC=4AH`）；LRC 变异、切帧、回环全绿。
- **driver** `internal/driver/facon`：位区按点 44/45、字区按字 46/47、跨区拆分、64 字切分、字区 bool 读整字取位并拒绝写、站号与命令回显校验、串口 `9600-7-E-2` / TCP 透传双承载。
- **sim** `internal/sim/facon`：位区点表 + 字区字号表；`W` 前缀把 16 接点打包成字；实现 44/45/46/47/40/41 与站号过滤、LRC 校验。回环测试覆盖字区往返、uint32 跨两字、位区往返、位区按字、字区 bool 读、Probe、错站号无应答。
- **地址策略**：`pointtable.PolicyFor("facon")`（`WidthRegisters`、facon 区白名单、bitless 位区）；FINS 单字母别名按协议收窄，修复 `d:12` 被误归一化。
- **注册与 CLI**：`runtime.RegisterBuiltins` 注册 `facondrv.New()`（`TestRegisterBuiltinsFacon`）；`uic faconread`（serial/TCP、`-station`、`-area/-offset/-bit/-qty/-type`、`-write`、`-probe`、`-json/-raw`）+ `uic sim -protocol facon`；span 构造单测。
- **诚实边界**：帧事实全部来自厂商一手手册并逐字节核实；回环只证明「主站 codec 与内置从站自洽」，**不代表已在某台真机上验证**。手册示例之外的命令/地址边界标为「codec 自洽」。

### 8.2 子轮 4b：基恩士 KV 上位链路（2026-12-06，已完成）

- **证据分档（本子轮最关键的诚实边界）**：KV 一手资料是厂商上位链路手册的命令页 + 数据格式页，但它**不像 FACON 那样对每条命令都给逐字节示例**。因此本子轮把实现分成两档，绝不混为一谈：
  - **A 档｜手册逐字节金帧（标 `✅`）**：握手 `CR`→`CC`、断开 `CQ`→`CF`；连续读 `RDS DM200.S 3`；连续写 `WRS DM200.S 3 +15025 -05400 200`；位读 `RDS R100 4`（`1 0 1 0`）；错误应答 `E0`~`E6`；数据格式 `.U/.S/.H/.D/.L/位` 的定宽与符号；软元件表（27 区）。这些都在 `codec/keyence/keyence_test.go` 里逐字节断言（手册 §5-17~§5-23、§5-32）。
  - **扩展档｜按手册语义实现、无逐字节金帧（标「codec 自洽」，不标 `✅`）**：`ST`/`RS`/`STS`/`RSS` 强制置位复位、`MBS`/`MWS`/`MBR`/`MWR` 位批、`M0`/`M1` 监视、`?K`/`?M`/`?E` 查询、`WRT`/`RDC`/`BE`、`URD`/`UWR`。这些命令的帧布局按手册命令表与社区逐字符测试重建，但**没有厂商原样示例可逐字节比对**，故只在 sim 回环里证明「主站 codec 与内置从站自洽」，不冒充真机验证。
- **codec** `internal/codec/keyence`：`frame.go`（命令码、`CR`/`CRLF` 定界、`E0`~`E6`、`MaxFrame`）、`device.go`（27 区软元件表 + 格式表 + `Lookup`/`Keys`/`DeviceText`/`MaxBits=256`/`maxPoints`）、`request.go`（`parseDevice` 最长合法区码前缀切分 + `ParseRequest`/`Build*`）、`response.go`（`ParseResponse`/`Build*`/`EncodeValues`/`DecodeValues`/T·C 三值 `EncodeTimerCounter`）、`value_format.go`（定宽+符号）、`io.go`（按 `CR` 切帧、丢开头 `CR`/`LF` 噪声、溢出保护）。变异体覆盖计数越界、未知区/格式、写计数不符、字区强制置位被拒、未知命令、空应答、`.D`/`.L` 宽度、值域。
- **driver** `internal/driver/keyence`：值一律以「原始位模式」读写再由点位类型解释——16 位读 `.H`、32 位读 `.D`、64 位读 2 个 `.D`（低字在前，codec 自洽），PLC 内部完成 32 位高低字拼装以绕开字序争议；继电器区（r/mr/lr/cr/b/vb）只做布尔（位格式读 + ST/RS 原子位写），字区数值走 `.U`/`.D`，字区上的 bool 可读（读字取位）**写一律拒** `ErrUnsupported`（无原子位写）；无站号（帧内不带）；serial + TCP 8501 透传双承载；`Open` 可选握手 `CR`→`CC`（`labels.options` 的 `handshake`/`gap`）。
- **sim** `internal/sim/keyence`：字区/继电器内存表，复用 codec 的 `ParseRequest`/`Build*`；`.D` 低字在前、T/C 三值、TS/CS 写回 `E4`；回环覆盖 16/32/64 位、int16 负、float32、继电器往返、字区 bool 读/写拒绝、Probe、`E4`→Permission、继电器数值拒绝、原始握手/查询、T/C 三值。
- **地址策略**：`pointtable.PolicyFor("keyence")`（`WidthRegisters`、keyence 区白名单；继电器 `r:1.0` = 通道 1 位 0 = 平面编号 R100，非 bitless，布尔必须给位号）；`TestPolicyForKeyence` 钉死 `r:1.0`/`dm:200`/`dm:200.3` 与外来区拦截。
- **注册与 CLI**：`runtime.RegisterBuiltins` 注册 `keyencedrv.New()`（`TestRegisterBuiltinsKeyence`）；`uic keyenceread`（serial/TCP、`-area/-offset/-bit/-qty/-type`、`-write`、`-probe`、`-handshake`、`-json/-raw`）+ `uic sim -protocol keyence`；`examples/keyence.json` 与 sim 预置值对应（DM0..1=0x12345678、DM2..3=25.5、R100/R102 on），经 `TestExamplesAreValid` 校验。
- **诚实边界**：A 档命令事实来自厂商手册并逐字节核实；扩展命令与 64 位/多字拼装仅证「codec 自洽」。回环只证明「主站 codec 与内置从站自洽」，**不代表已在某台真机上验证**；单落点（不做 RS-485 多站站号寻址）是明确限制。

### 8.3 子轮 4c：麦格米特 Modbus profile（2026-12-06，已完成，配置式）

- **证据分档（本子轮最关键的诚实边界）**：仓库与公开资料里**没有一份经确认的麦格米特软元件地址表**（区 → Modbus 四区、base、X/Y 进制）。因此本子轮不写死任何厂商区默认映射，也不标 ✅：
  - **可确证（复用既有实现）**：Modbus 四区 `holding/input/coil/discrete` 的恒等映射；标准 Modbus TCP/RTU/ASCII 帧与功能码（FC1/2/3/4/5/6/15/16）——直接复用 `internal/driver/modbus` 的 tcp/rtu/ascii 三个驱动。
  - **配置式（需现场地址表，不标 ✅）**：厂商区名 `d/r/m/s/x/y/t/c` 的目标区、base、octal 全部由设备 `labels.areas` 显式给出；未声明即不可用，Open 期明确报错。
- **profile** `internal/driver/megmeet`：不新写 codec，只做「区名 → {Modbus 区, base, octal}」翻译后委托 modbus 三驱动。`areaSpec{Area model.MappingArea; Base int; Octal bool}`；`ParseAreaTable` 解析 `name=area:base[:octal]`（逗号/分号/换行分隔；重复、未知区名、目标区非法、base 越界、重定义标准区均报错）；四个标准区恒定恒等映射，无需配置。`OctalLabel` 只作显示提示，不改 offset。
- **装配期校验**：`Open` 先解析 `labels.areas`，再逐点检查「区已定义 / 位区只收 bool / 字区 bool 必须给位号 / base+offset ≤ 65535」，全部在拨号前完成——配置错误在启动时暴露，而不是每个周期返回 address_error。运行期 `translateRef` 再查一次，避免 Conn 被直接调用时绕过。
- **地址策略**：`pointtable.PolicyFor("megmeet")` 用 `WidthRegisters` + 区名前缀白名单（标准四区 + d/r/m/s/x/y/t/c）；厂商区名放行「bool 不带位号」（目标区是设备级配置，点表层静态判断不了），实际目标区由驱动裁决。`TestPolicyForMegmeet` 钉死标准区、厂商区、`sd` 外来区与位号规则。
- **注册与示例**：`runtime.RegisterBuiltins` 注册 `megmeetdrv.New()`（`TestRegisterBuiltinsMegmeet`）；`examples/megmeet.json`（显式 `labels.areas` + 一个标准 holding 点，经 `TestExamplesAreValid` 校验）。无 `labels.areas` 时仍可用标准 Modbus 区直连。
- **回环证据**：用 `internal/sim/modbus` 做真实 TCP 回环，覆盖字区读（1234）、线圈/离散输入读、字区写回读、线圈写回读；只证明「profile 翻译 + 既有 modbus 栈」自洽，**不代表已在任何一台麦格米特真机上验证**。
- **诚实边界**：厂商区名与地址基准**没有任何一手来源**，本子轮不提供默认表、不标 ✅；用户须提供现场软元件地址表（区 → Modbus 区 + base，X/Y 是否八进制）后，通过 `labels.areas` 落地。