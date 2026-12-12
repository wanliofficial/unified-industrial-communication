# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/zh-CN/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/lang/zh-CN/).

## [Unreleased]

### Added
- **Modbus over UDP（MBAP / RTU / ASCII）**：Modbus 主站从「仅 TCP/串口」扩到 `tcp + udp` 三类承载。`datagramFraming` 用 connected UDP 套接字做「一报文一 PDU 往返」，事务号/unit 不匹配的迟到报文（MBAP）、CRC/LRC 错报文（RTU/ASCII）**一律丢弃重读、绝不跨报文拼接**，连续超 `maxDatagramDiscard`（64）条才报 `ErrProtocol`；UDP 无连接，首次应答前任何 `dial` 成功都只代表本地套接字就绪（`udp` dial ≠ 在线）。新增 `internal/sim/modbus` 的 UDP 从站（`NewUDPServer`，MBAP/RTU/ASCII 三形态）与共享寄存器模型（TCP/UDP 复用），`modbus-tcp`/`modbus-rtu`/`modbus-ascii` 的 `Meta.Transports` 均声明 `udp`（否则装配期 `checkTransportSupport` 会把合法 UDP 配置当静态错误拒掉），`uic mbread -transport udp` 支持一行自检。示例 `examples/modbus-udp.json`（MBAP over UDP）、`examples/modbus-rtu-udp.json`（RTU over UDP）。**边界**：RTU/ASCII over UDP 是**非标准现场形态**（真实设备多为 RTU/ASCII over 串口），仅为兼容以 UDP 封装 RTU/ASCII 的网关；错配报文丢弃语义由 `scriptedDatagram` 替身单测覆盖。零 CGO、零第三方依赖。
- **EtherNet/IP 驱动完善：LargeForwardOpen 回退 + 连接健壮性 + 设备信息 + 标签树 + `.acd` + UDT 整块读取（ADR-0016，⚠️ 分层标注：状态机行为据实落地，缺一手规范的帧解析标实验性、不标 ✅）**：对照公众号文章《为罗克韦尔 PLC 开发 EtherNet/IP 通讯协议驱动》与 Gitee `lircy/Rockwell-AllenBradleyEipDriver` 的 5 项差距做分层完善。**据实落地**：① `LargeForwardOpen` 被老固件以 0x08/0x14 拒后自动降级标准 `ForwardOpen`(0x54)，按设备地址 sticky 记忆，`labels.forwardOpen=large` 显式开启（`ensureLink`/`openLink`，sim `SetRejectLargeForwardOpen`，变异 V1）；② `SendUnitData` 回显序号校验（gotSeq≠0 且≠want → 点级 `ErrProtocol`，不污染同轮其它点）+ 写前 `drainPending` 短 deadline 排空滞留帧解幽灵响应（sim `SetCorruptSeq`/内存流 `deadlineScript`，变异 V2/V3）；③ 结构标签 `0x02A0` 可按句柄整块读成 bytes（`codec/template.go` + `driver.planBytes` 结构分支 + sim `SetStructTag`，变异）。**实验性（C 档 codec 自洽、未经真机、不进能力位、不标 ✅）**：④ 设备信息 `codec/enip/identity.go`（ODVA Identity 属性序）+ `codes.go`（vendor/product-type 码表 + `ShortDescription`）+ `driver.DeviceInfo` + `uic enipread -info`（变异 V4/V5）；⑤ 在线符号树 `codec/enip/symbols.go`（Symbol Object 0x6B + `Get_Attribute_List` 0x55，分页）+ 包级 `Browse`（仿 IEC61850，独立建链不改 `driver.Conn`）+ `uic enipread -browse/-program` + sim `SetSymbols`（变异 V6/V7）；⑥ `internal/enipacd` 启发式解析 `.acd` 尾部 528 字节文件表 → gzip/UTF-16 `TagInfo.XML` → 符号清单（名称/类型/维度/External Access）+ `uic enip-acd`，合成夹具测试（明确非厂商真实文件）。**成员级 UDT 寻址需改 `model.Address/Value` 并推翻 SDK 已 accepted 的「刻意不做」边界，本轮不做，见 ADR-0016**；KeepAlive/断线退避重连遵循 `driver` 契约交调度器，不在驱动层自建；隐式 I/O（UDP 2222）/广播发现仍明确不做。验收：`make check`、全量 `go test -race`、8 变异体「编译通过→变红→还原复绿」、CLI 手工验证。零 CGO、零第三方依赖。
- **驱动市场离线接入面：签名驱动包清单（ADR-0015，`uic driverpkg sign|verify` + `ext.manifest`）**：把「第三方驱动包」变成可声明/可验签/可判兼容/可绑定到具体文件的交付物。新增 `internal/driverpkg`：`driver-package.json`（schema `uic-driverpkg/v1`）声明 `driverId`/`version`/`protocolVersion`（wire 契约，当前 `"1"`）/`sdkVersion`/`minHost`/`maxHost`/`os`/`arch`/二进制 `sha256`+大小，签名覆盖清单原文（ed25519，未签名默认拒绝，`-allow-unsigned` 显式放行）。`driverproc` 在 `fork/exec` **之前**完成「验签 → driverId 绑定通道协议 → 协议/平台/主机版本兼容性 → 二进制摘要 → `os.SameFile` 确认清单声明文件就是实际执行文件」；`ext.manifest`/`manifestSig` 与既有 `ext.sha256`/`ext.sigfile` 配置期互斥（清单必须配 `ext.pubkey` 作信任根）。`uic driverpkg sign` 生成清单+签名并打印派生公钥；`verify` 退出码 0/1/2 与 release 对齐。含 `internal/driverpkg` 正反例单测、`driverproc` 执行前闸单测与**真实子进程** `TestManifestGatedSpawn`（清单有效能拉起、替换二进制后拒绝且不留半开进程）、`model` 配置互斥单测、`cmd/uic` CLI 端到端。**`uic -check`（不拉起子进程）也校验清单签名/schema/`driverId` 绑定**（`SkipBinary`），把「驱动包被换掉、通道协议与包不符」挡在部署前。**边界**：只做离线接入面，在线市场/吊销/透明日志/公钥分发为非目标（ADR-0015 §3.5）。零 CGO、零第三方依赖。
- **`make cover` 交叉包覆盖率目标（开发者工具）**：逐包 `go test -cover` 只统计包内测试，而本仓库的驱动主要靠 `internal/sim/<proto>` 回环测试驱动，于是 `internal/driver/ineasy|vigor|inovancelink|xininternalnet` 等的逐包覆盖率被低估到 1–8%（看着像没测），实际上它们都由 sim 回环真实驱动（`Open`+`Read`+质量断言）。新增 `make cover`：用 `-coverpkg=./internal/driver/...,./internal/codec/...` 让 sim 回环测试计入驱动/编解码覆盖率，得到诚实数字（当前 **70.3%**，实测约 55s）。仅测量、非门禁（`check` 才是门禁），产物落 `dist/coverage.out`（gitignored，`make clean` 清理）。
- **麦格米特 / 安川 profile 级回环自检示例（R5-5e 补强，⚠️ 回环自洽、非真机）**：`examples/megmeet.json` / `examples/yaskawa.json` 指向 `127.0.0.1:502`（真实 Modbus 端口，Linux 非 root 无法绑定），此前无法直接配合 `uic sim` 做无真机自检。新增 `examples/megmeet-loopback.json` / `examples/yaskawa-loopback.json`：指向 `127.0.0.1:15020`（`uic sim -protocol modbus` 默认端口），区映射 `d=holding:0,m=coil:0,x=discrete:0` 与虚拟从站种子值对齐（`holding[0..3]=1234,5678,42,7`、`coil[0]=true`、`holding[10]` 每秒自增），因此不仅连通、还能读到有意义的数值并观察变化。实测两示例均达 `device_state: collecting`，`TestExamplesAreValid` 通过。demonstrates 的是**厂商区名 → Modbus 四区 + base 的翻译**——正是这两个配置式 profile 的独有能力。只证「profile 翻译 + modbus 栈 + sim 自洽」，**不代表真机**，仍标 ⚠️、不标 ✅。零 CGO、零依赖。
- **ABB RWS 自检 CLI `abbread`（R5-5a 补强，⚠️ 回环自洽、非真机）**：给上一轮落地的 ABB 虚拟控制器配上对应的一行自检命令，使 ABB 与其它协议一样具备 `uic sim` + `uic <proto>read` 的完整无真机闭环（此前只有 `sim` 和 `uic -config` 示例，没有像其它协议那样的 `*read` 自检）。`uic abbread -addr 127.0.0.1:15023 -probe` 用真实 Digest GET 校验链路；不带 `-probe` 则读全部 4 个只读资源，`-points rw/panel/speedratio,rw/rapid/execution` 读子集。资源路径与解释类型都取自驱动的封闭表 `abb.LookupResource`/`ResourcePaths`（文本枚举→string、数值→uint16），自检口径与驱动永不漂移。实测：`-probe` 成功、全 4 资源读到 `motoron/AUTO/100/stopped`、`-points` 子集正确；错误口令回 `HTTP 401 … Digest authentication failed`（rc=1）、未知资源被拒并列出支持路径（rc=2）。含 `cmd/uic/abbread_test.go`（`pickResources`/`resourcePoint` 纯函数单测：全量/子集/未知资源/纯空白/仅分隔符/类型映射），网络与解析由 driver/abb+sim/abb 覆盖。只证「命令↔驱动↔sim 自洽」，**不**代表真实控制器，ABB 仍标 ⚠️、不标 ✅。零 CGO、零依赖。
- **ABB RWS 虚拟控制器 + 回环自检（R5-5a 补强，⚠️ 回环自洽、非真机）**：ABB 是当时唯一「有驱动却无 `sim`/自检」的非骨架驱动，缺的正是本项目力推的「无真机验收驱动」能力（G3）。新增 `internal/sim/abb`——一个复刻 RWS **HTTP Digest（MD5,qop=auth）+ HAL JSON** 的虚拟控制器，只模拟驱动覆盖的 4 个只读资源（`rw/panel/ctrlstate|speedratio|opmode`、`rw/rapid/execution`），字段名取自驱动封闭资源表 `abb.LookupResource`（与驱动解析口径永不漂移）。`uic sim -protocol abb-rws -listen 127.0.0.1:15023` 启动；`examples/abb-rws-loopback.json` 指向它即可实跑（日志 `device_state: collecting`）。回环测试用**真实 abb-rws 驱动**连 sim 读全部 4 资源并断言值/质量码（`TestSimLoopbackReadsAllResources`），另证 `Set` 改读数会反映到下次读、未知资源被拒。只证「驱动↔sim 自洽」，**不**代表真实控制器行为，ABB 仍标 ⚠️、不标 ✅。零 CGO、零依赖。
- **参考 vendor guest + `ext` 端到端（R5-5d-ref，⚠️ 参考/仿真、非真实 codec、不标 ✅）**：把 ADR-0014 的「FOCAS/Euromap 经进程外驱动 SDK 接入」从**接入面**推进到**可运行证明**。新增 `internal/driverproc/testdata/vendorguest`——一个仿真寄存器/符号内存的参考 guest（`VENDORGUEST_PROTO` 环境变量让它以 `focas`/`euromap` 注册），给合作方一个可克隆的骨架（把 Open/Read/Write 里的仿真内存换成真实厂商 SDK 调用即可）。`internal/driverproc/vendorguest_e2e_test.go` 以真实子进程 + net/rpc + gob 验证 `TestVendorGuestExtFocas`（寄存器寻址 d:0 float32 / d:100 uint16，Write→读回）与 `TestVendorGuestExtEuromap`（符号 MAIN.value）全链路。新增可跑通示例 `examples/focas-ext.json` / `examples/euromap-ext.json`（引用 `./vendorguest`，`TestExamplesAreValid` 通过）。**它是参考/仿真，不是真实 FOCAS/Euromap codec**：只证 `ext` 接入面 + RPC 契约自洽，真实厂商协议行为须由持授权 SDK 的合作方对真机验证，故不标 ✅。零 CGO、零依赖。
- **FOCAS / Euromap 范围修订：由「明确不做」改为「经进程外驱动 SDK 接入（合作方实现 vendor codec）」（R5-5d/5g，⚠️ ext 接入面、未经真机、不标 ✅）**：用户明确选择扩范围并接受厂商授权/法律风险，故修订权威范围文档 `docs/02-synthesis/04-protocol-catalog.md` §643。但**零 CGO + 无厂商 DLL（FOCAS `Fwlib32.dll`）+ 无 Euromap 63 官方 DTD/样本**是硬约束，仓库内写不出真实 vendor codec（硬写即伪造）。因此走 ADR-0006 的进程外驱动：`protocol=focas|euromap` 经 `ext` 通道承载，**vendor codec 由持授权 SDK 的合作方在 guest 进程实现**，本仓库只提供接入面。本次落地：`pointtable.PolicyFor("focas"|"euromap")`（`WidthNone`，放行 register/symbol/object/file，不强迫 length，避免未知协议兜底的误报）+ 单测；`docs/03-product/09-vendor-driver-guest.md`（合作方 guest 撰写指南：`ext` 配置、RPC 契约、gRPC-vs-net/rpc、FOCAS/Euromap 各自要点、签名校验、诚实边界）。Euromap 77 是 OPC UA 伴生规范，直接用既有 `opcua` 驱动、无需新 codec。README/docs/00/能力矩阵/ADR-0011/0012 同步标注。**本仓库不内置 FOCAS/Euromap codec、不标 ✅**——进程外回环只证接入面自洽，vendor 协议行为须由合作方对真机验证。零 CGO、零依赖，ADR-0014。
- **安川 Yaskawa MEMOBUS 配置式 profile + `modbusprofile` 共享包抽取（R5-5e，⚠️ 需现场地址表 / 非真机验证、不标 ✅）**：MEMOBUS **在协议层就是标准 Modbus**（RTU/ASCII/TCP），与麦格米特同构。为不复制两份 200 行的翻译逻辑，把原先麦格米特包内的「厂商区名 → Modbus 四区 + base」机制抽进共享包 `internal/driver/modbusprofile`（`AreaSpec`/`ParseAreaTable`/`Lookup`/`Keys`/`OctalLabel`/`SpanTranslate`/`ReqTranslate`/`checkType`/`Driver`/`Conn`），`megmeet` 与新的 `yaskawa` 都只留「区名集合 + 展示用 Meta」做薄封装。**没有经确认的安川寄存器映射表**，不内置任何默认 base：厂商区名 `d/r/m/s/x/y/t/c` 的目标区/base 由设备 `labels.areas` 现场给出（`name=holding|input|coil|discrete:base[:octal]`），四个标准 Modbus 区恒等映射、无需声明；`Open` 在拨号前校验「区已定义 / 位区只收 bool / 字区 bool 必须给位号 / base+offset ≤ 65535」。含 `pointtable.PolicyFor("yaskawa")`（与 megmeet 共用 `modbusProfileAreas`/`modbusProfileBitless` 白名单）、`runtime.RegisterBuiltins` 注册（冒烟 `TestRegisterBuiltinsYaskawa`）。真实 TCP 回环覆盖字区/线圈/离散输入读写，只证「profile 翻译 + 既有 modbus 栈」自洽，**不代表已在某台安川控制器上验证**，故标 ⚠️、**不标 ✅**。零 CGO、零第三方依赖，ADR-0013。
- **库卡 KUKA 机器人控制器骨架（R5-5c，C 档缺一手来源）**：R5 进入机器人/机床，下一个对象是 KUKA。但**当前环境无外网，仓库内也无 KUKA（VarProxy/EKRL/KRL-over-Ethernet 各变体）的一手帧规范**——PA 分析只到协议名、无帧细节。因此**不写 codec、不编造金帧**，只交付 `internal/driver/kuka` 骨架：`Meta` 声明主站、`tcp` 承载、`symbol` 寻址、读能力 supported（过一致性套件），`Open` 一律返回 `ErrUnsupported`「缺一手来源，请改用 KUKA 的 OPC UA 路径或提供所选变体的一手规范与样本」。含 `pointtable.PolicyFor("kuka")`（纯符号占位）、`runtime.RegisterBuiltins` 注册（冒烟 `TestRegisterBuiltinsKuka`）、`TestMeta`/`TestOpenUnimplemented`。**无 codec/无 sim/无 CLI/无 example**，刻意不伪造金帧，README/文档标「⚠️ 骨架（缺一手来源）」，**不标 ✅**。与维控 WECON 私有骨架同纪律（ADR-0009 §3.5）。零 CGO、零第三方依赖，ADR-0012。
- **ABB RWS 只读状态驱动（R5-5a，文档核实、HTTP 回环自洽、未经真机验证）**：ABB Robot Web Services
  （HTTP + Digest + HAL JSON）的机器人状态只读核心。**接口事实来自 ABB 官方 RWS 文档，但没有真机可验证**，
  因此本驱动标「文档核实、HTTP 回环自洽、未经真机验证」，**不标 ✅**——回环用 `httptest` 假控制器
  （对 Digest 做真实校验）只证「驱动与内置假控制器自洽」，不代表已在某台控制器上跑过。
  只覆盖四个封闭资源：`rw/panel/ctrlstate`（面板状态）、`rw/panel/speedratio`（速度倍率）、
  `rw/panel/opmode`（操作模式）、`rw/rapid/execution`（RAPID 执行状态）；`?json=1` 取 HAL JSON，
  状态在 `_embedded._state[0]`（对数组/对象/单键/扁平形态容错）。地址用 `symbol`，`Path` 就是资源路径，
  驱动维护封闭资源表，表外路径在 `Open` 期即报 `ErrAddress`（不开放任意 `rw/...` 透传）。
  Digest 只实现 RWS 默认的 MD5 + `qop=auth`（SHA-256/auth-int 显式 `ErrUnsupported`，不静默降级），
  `ABBCX` cookie 用 `net/http/cookiejar` 回放，`stale` 重试一次。同一 Read 内按资源路径去重；单点问题
  （404/字段缺失/类型不符）只降该点质量，有成功点则 `Read` 返回 `nil`，链路级失败（超时/断连）整轮判失败；
  文本枚举只接受 `string`（bool 派生交给 computed），`speedratio` 接受数值类型；不使用控制器时钟。
  写能力诚实标 `unsupported`（`action=set` 的互锁/权限/回读语义无真机无法确证），IO 信号、jointtarget、
  RAPID 符号写留到 5b+。含 `internal/driver/abb`（`driver.go`/`digest.go`/`resources.go`）、
  `internal/pointtable` 的 `abb-rws` 地址策略（`WidthNone + AllowSymbol`）、`runtime.RegisterBuiltins` 注册、
  `examples/abb-rws.json`、`RFC 2617` 摘要金向量测试与 `httptest` 回环。零 CGO、零第三方依赖，ADR-0011。
- **麦格米特（Megmeet）Modbus 配置式 profile（R4-4c，无厂商地址表，需现场配置）**：不新写 codec，复用
  `internal/driver/modbus` 的 TCP/RTU/ASCII 三驱动，只做「厂商区名 → Modbus 四区 + 地址基准」的翻译。
  **诚实边界**：仓库与公开资料里**没有一份经确认的麦格米特软元件地址表**（区 → Modbus 区、base、X/Y 进制），
  因此本 profile **不内置任何厂商区默认映射、不标 ✅**。四个标准 Modbus 区（holding/input/coil/discrete）
  恒定恒等映射（这是 Modbus 定义，不是猜测）；厂商区名 `d/r/m/s/x/y/t/c` 必须由设备 `labels.areas` 显式给出
  （语法 `name=holding|input|coil|discrete:base[:octal]`，逗号/分号/换行分隔），未声明即在 `Open` 期明确报错。
  `Open` 在拨号前校验「区已定义 / 位区只收 bool / 字区 bool 必须给位号 / base+offset ≤ 65535」，配置错误
  在启动时暴露；运行期翻译再查一次。含 `internal/driver/megmeet`（`ParseAreaTable`/`Lookup`/`OctalLabel`）、
  地址策略 `PolicyFor("megmeet")`（标准四区 + 厂商区名前缀白名单，厂商区名放行 bool 无位号、实际目标区由
  驱动裁决）、`runtime.RegisterBuiltins` 注册、`examples/megmeet.json`，以及真实 TCP 回环（字区读、线圈/
  离散输入读、字区/线圈写回读）。回环只证「profile 翻译 + 既有 modbus 栈」自洽，**不代表已在真机验证**。
  零 CGO、零第三方依赖，ADR-0010 §8.3。
- **基恩士 KEYENCE KV 上位链路驱动（R4-4b，核心 A 档手册金帧、扩展命令 codec 自洽）**：KV 系列 Host Link
  （上位リンク）ASCII 一问一答驱动。帧 = `命令 + 空格分隔字段 + CR`，应答尾 `CR LF`（**不回显命令**，靠
  顺序对帧）；握手 `CR`→`CC`、`CQ`→`CF`，未握手先发业务命令会回 `E1`。数据格式**定宽**：`.U`5 位无符号、
  `.S`6 位带符号（0 也带 `+`）、`.H`4 位十六进制、`.D`10 位无符号 32 位、`.L`11 位带符号 32 位、位 1 字符；
  一次读写上限 16 位 256 点、32 位 128 点。继电器区 `R/MR/LR/CR` 是「通道×100+位号」（`R100`=通道 1 位 0、
  `MR1015`=通道 10 位 15）。**TCP 端口是 8501 不是 8500**。驱动按「原始位模式」取数再按点位类型解释（16 位
  读 `.H`、32 位读 `.D`、64 位读 2×`.D` 低字在前），继电器只做布尔（位格式读 + `ST`/`RS` 原子置位复位），
  字区 bool 读整字取位、写拒绝（无原子位写）；单落点、帧内不带站号，不做 RS-485 多站寻址。含纯函数 codec +
  主站驱动 + 内置从站 + 回环 + `uic keyenceread` 自检 CLI + `uic sim -protocol keyence` + `examples/keyence.json`。
  **诚实分档**：握手 `CR`/`CQ`、`RDS DM200.S 3`、`WRS DM200.S 3 +15025 -05400 200`、位读 `RDS R100 4`、
  错误码 `E0`~`E6`、数据格式、27 区软元件表为**厂商手册逐字节金帧（✅）**；`ST/RS/STS/RSS/MBS/MWS/MBR/MWR/
  M0/M1/?K/?M/?E/WRT/RDC/BE/URD/UWR` 与 64 位拼装按手册语义实现但**无逐字节金帧，只证 codec 自洽**，不冒充
  真机验证。零 CGO、零第三方依赖，ADR-0010。
- **永宏 FATEK FBs（FACON）私有协议驱动（R4-4a，A 档，厂商手册核实）**：本仓库又一轮
  「新写 codec」的 A 档——帧事实取自厂商一手手册《Appendix 1 FATEK Communication Protocol》
  （resource.fatek.com）并逐字节复算。帧 = `STX(02) + 站号(2 hex) + 命令(2) + 本文 + LRC(2 hex) + ETX(03)`，
  **LRC 从 STX 起逐字节累加 mod 256**（手册命令 40 示例 `C7` 已复算）。站号是**两位十六进制**（16 号在线上是 `10`）。
  **计数在地址之前**（读 R12 起 3 字 → 本文 `03`+`R00012`）。字区地址定长 6 字符（`D/R/F`=1 字母+5 位，`RT/RC`=2 字母+4 位），
  位区单点定长 5 字符（`M0100`），位区按字加 `W` 前缀（`WX0000`/`WY0008`）；**字数据高字节在前**（R12=10A5H 收 `10A5`，
  已由手册示例确认）。命令 44/45 位读写（1~256 点，N=00H→256）、46/47 字读写（1~64 字）、40 状态、41 RUN/STOP；
  错误码 0/2/4/5/6/7/9/A。含纯函数 codec + 主站驱动 + 内置从站 + 回环 + `uic faconread` 自检 CLI + `uic sim -protocol facon`。
  位区布尔量按点号 44/45，字区按字 46/47；字区上的布尔点可读不可写（协议无原子位写，明确拒绝而非静默读-改-写）。
  地址层修复：FINS 的 `d`→`dm` 单字母别名按协议收窄，避免 FACON 的 `d:12` 被误归一化。零 CGO、零第三方依赖，ADR-0010。
- **维控 WECON 私有协议骨架（R3-3c，C 档缺一手来源）**：维控 LX 的 Modbus 路径已在 R2 接入
  （internal/driver/wecon，已验证）。当 D8126=01h 选的是私有 WECON 协议时，其帧格式零公开细节、
  无一手来源——**不写假 codec、不编造金帧**。本轮只交付 `internal/driver/weconprivate` 骨架：
  `Meta` 声明预期能力与串口/TCP 参数，`Open` 明确返回 `ErrUnsupported`「缺一手来源、未实现编解码」。
  README/CHANGELOG 标「⚠️ 骨架（缺一手来源）」，**不标 ✅**；待厂商帧规范到手再按 A/B 档流程补。
- **汇川 EasyNet + 信捷 InternalNet 私有协议驱动（R3-3b 缺口，B 档逆向）**：本仓库首个「纯逆向、
  未经真机验证」的私有 codec 轮次。汇川 EasyNet 帧 = `AA BB` 帧头 + len(小端) + fc/data +
  CRC16-Modbus（fc 0x01 读 / 0x02 写单 / 0x03 批写，3 字节小端地址）；信捷 InternalNet = MBAP
  外壳 + 私有功能码 0x1E/0x1F 位读写、0x20/0x21 字读写，3 字节地址、DataCode 一字节。各含纯函数
  codec + 主站驱动 + 内置从站 + 回环 + uic 自检 CLI（ineasyread/xininternalnetread）。
  **诚实边界**：两者帧格式均缺一手手册逐字节核实（EasyNet 仅单一逆向博客 + HSL 闭源类名；InternalNet
  的 DataCode 27 项表未公开），地址/字序/位打包/CRC 覆盖范围均为逆向假设，**均未经真机验证，回环仅证
  codec 契约自洽**。InternalNet 的 DataCode 不硬编，要求 `labels.dataCodes` 或十六进制 area 显式给出，
  未知区一律 ErrUnsupported、绝不猜测。EasyNet 无位访问语义，BitAccess 明确 unsupported。文档/品牌表
  标「⚠️ 逆向、未经真机验证」，不标验证通过。零 CGO、零第三方依赖，ADR-0009。
- **汇川 Inovance Computer Link + 丰炜 Facon Vigor 私有协议驱动（R3-3a 缺口）**：本仓库首个「新写
  codec」轮次的 A 档（有厂商一手来源、可逐字节验证）。汇川 Computer Link 帧 = 三菱 FX-Links 多站帧
  （ASCII；SUM 从站号起算、不含 ENQ/STX 帧头，与 Mewtocol 相反；站号十六进制）；丰炜 Vigor = DLE 命令区
  转义 + 倒序 BCD 地址 + 4 字节元件码 + 0x95/0x97 位在寄存器编码 + BCC（命令区转义前字节和）。各含纯函数
  codec + 主站驱动 + 内置从站 + 回环 + uic 自检 CLI（inovancelinkread/vigorread）。
  汇川本轮仅字设备 D/R/T/C 的 WR/WW 与字设备布尔量读位；位设备 BR/BW 的数据打包未核实，明确拒绝、不
  静默读-改-写。丰炜多字应答数据区块内排布在手册表格被换行截断，多字值仅标「codec 自洽」，单字信封
  + 转义 + BCC 已逐字节核实。均零 CGO、零第三方依赖，ADR-0009。
- **维控 WeCon + 信捷 Xinje Modbus 驱动（R2 缺口）**：复用现有 internal/driver/modbus
  不新写 codec。维控区→{Modbus区,base}（M/D base 4096、X 八进制 base 57344、Y base 61440）；
  信捷按系列（Device.Labels["series"]，默认 XD）选 base（M/D 恒等，X/Y/S 随 XC/XD-XL）。
  各含内置从站 + uic weconread/xinjeread 自检 CLI。私有 WECON 协议 / InternalNet 不在
  R2。ADR-0008。
  codec；delta.Driver 按传输 dispatch 到 modbus-tcp/rtu/ascii，只做三件 Delta
  特有而通用栈不默认的事——软元件区名到 Modbus 四区的映射、X/Y 八进制命名提示、
  出厂 7 数据位/偶校验默认参数；内置 Delta 从站 + uic deltaread 自检 CLI。
  刻意不做 EtherNet/IP/CANopen/DeviceNet。ADR-0007。
- **审计外发批次上界的回归测试**（资源滥用）：`ForwardOptions.Batch` 决定一次 `Flush` 从 Store
  取多少条记录、编码成一整块 NDJSON 再 POST，直接决定峰值内存。配置层 `validateAudit` 已拒绝
  大于 `MaxForwardBatch` 的值，但 `NewForwarder` 是公开 API、可被程序化构造（测试/嵌入式集成）
  绕过配置：构造期夹取（零值/负值回落到 `DefaultForwardBatch`、超上界夹到 `MaxForwardBatch`）
  此前无测试。新增 `TestForwarderClampsBatch`：0 与 -1 回落默认、恰好上界原样保留、超上界夹到
  上界。两个变异体（去掉上界夹取、去掉默认回落）均先编译通过再变红、还原复绿。
- **审计 Detail 键截断的回归测试**（资源滥用）：`boundRecord` 对审计记录的 Detail 条目既截值
  （512 字节）也截**键**（128 字节），且都按 rune 边界。但此前只测了值与条目数，**没测键**——
  而 Detail 的键来自命令 `params` 的 `"param."+k`，k 完全由请求体决定（等保「审计记录保护」的
  可用性面）。新增断言：构造「第 128 字节正好劈开一个 3 字节汉字」的超长键，落盘后键长度必须
  有界且是合法 UTF-8。两个变异体（去掉 `truncateField(k, …)` 的键截断、用裸切片 `k[:max]`
  劈开 rune）均先编译通过再变红、还原复绿。命令 `detail` map 虽是逐键构造，但条目数受 4MB 请求
  体上界约束、持久化记录又由 `boundRecord` 截到 64 条，属有界放大，无新的无界缺口。
- **SNMP 单报文 varbind 数量上限的回归测试**（资源滥用）：`MaxVarbinds`（2048）是防御而非协议
  限制——同一条 UDP 报文（≤64KB）里每个 varbind 只需十几字节，2048 个仅占约 28KB，畸形长度
  字段可以声明「几万个 varbind」，让解析器把整轮采集的时间/内存耗在一条恶意应答上。`parsePDU`
  在逐项解析前用 `if len(p.Varbinds) >= MaxVarbinds` 拒绝，但**此前没有任何测试**——去掉上限
  或把 `>=` 放宽都不会被发现。新增 `TestParseVarbindCountBound`：恰好 2048 放行（锁住「>」与
  「>=」的边界）、2049 在读满前以「more than」错误拒绝。两个变异体（去掉上限、`>=` 改 `>`）
  均先编译通过再变红、还原复绿。
- **灰度发布入口 body 上限的行为回归测试**（资源滥用/输入校验）：`POST /api/v1/config/staged`
  是又一处独立的读 body 路径（`MaxBytesReader` → `json.Decoder`，`body.Config` 承载整份目标
  配置），此前无行为测试。静态守护 `TestMaxBytesReaderSites` 只钉住调用存在，挡不住「把上限调成
  天文数字」——那样一次超大 body 会被 `Decode` 原样塞进 `json.RawMessage` 再交给后端。新增
  `TestStagedBeginBodyLimit`：小 body 放行、超过 `MaxBodyBytes` 的 body 以 400 拒绝。变异体把
  上限改成 `1<<40`（静态守护仍通过）时该测试变红、还原复绿。至此静态守护列出的五处读 body 路径
  （`Server.body`、`readConfig`、staged 入口，以及 `auth/revoke`、`auth/revoke-all`——后两者已有行为测试）都有了行为测试。
- **配置端点 body 上限的行为回归测试**（资源滥用/输入校验）：配置的 validate/apply/staged
  走 `readConfig`（`http.MaxBytesReader` → `io.ReadAll`），与其它端点的 `json.Decoder` 是
  **不同**的读 body 路径，但**此前没有任何行为测试**。静态守护 `TestMaxBytesReaderSites` 只钉
  住「`MaxBytesReader` 调用存在」，挡不住「把上限调成天文数字」这种变异——那样 `io.ReadAll`
  会把整段超大 body 读进内存（一次 OOM 攻击）。新增 `TestReadConfigBodyLimit`：用很小的
  `MaxBodyBytes` 放大，合法小配置放行、超过上限的 body 必须以 400 拒绝。变异体把 `readConfig`
  的上限改成 `1<<40`（此时静态守护仍通过）时该测试变红、还原复绿，正好补上静态守护覆盖不到、
  却决定「一次配置 POST 会不会 OOM」的那一格。
- **管理 API 响应条数上限的回归测试**（资源滥用/输入校验）：`GET /api/v1/logs` 用
  `if limit > 2000 { limit = 2000 }`、`GET /api/v1/points` 用 `if limit > 1000 { limit = 1000 }`
  夹取单次响应条数，但**此前都没有测试**——去掉上界后，客户端用 `?limit=999999` 就能让
  单条请求拉取远超需要的日志/点位，响应体积与后端逐条组装的工作同时放大（与 `writeBatch`
  的 100 条目上限同类）。新增 `TestLogsLimitClamp`、`TestPointsLimitClamp`：用 `fakeBackend`
  记录实际传入后端的 limit，断言夹取到 2000 / 1000、默认值 200 / 100 生效、边界值
  （恰好 2000 / 1000）不误伤。两个变异体（各自把上界改成 `> 999999`）均先编译通过再变红、
  还原复绿。
- **管理 API 批量写入条目数上限的回归测试**（资源滥用/输入校验）：`POST /api/v1/points/{device}/write`
  的 `writeBatch` 用 `if len(body.Writes) > 100` 限制单次批量写入的条目数，但**此前没有
  任何测试**——去掉上界或把一百放宽到十万都不会被发现。每条写入都会进 `doWrite` 的逐项
  处理（幂等键、审计记录、驱动下发），没有上限时一个 4MB 的默认 body 就能塞进上万个写入
  项，让单条请求做无界工作、并写出海量审计记录（与 `alarms/ack` 的 `maxAckIDs` 同类放大）。
  新增 `TestWriteBatchCap`：恰好 100 放行（锁住 `>` 而非 `>=` 的边界）、101 拒绝且后端
  `writeFn` 根本不被调用（不做无界工作）。变异体把 `> 100` 改成 `> 100000` 先编译通过再
  变红、还原复绿。
- **IEC 60870-5-101 串口收帧层的回归测试**（输入校验/健壮性）：`internal/codec/iec101`
  的 `Reader.Next()` 是主站与内置从站共用的收帧逻辑，解析的是串行总线上的不可信
  字节，但**此前完全没有测试**。新增 4 个用例钉住那些"只在现场偶发"的语义：噪声与
  坏帧必须只前进一字节、不清空整段缓冲（整段丢弃会把紧随坏帧的好帧一起吞掉，这一轮
  采集全空）；连续两帧各取一次（少一步"前进"会把同一帧返回两遍，主站把一条应答当两
  次）；可变帧按 L 字段跨多次读组装；L 报满 255 的满载帧（261 字节 = `MaxLen`）仍被
  接受（把上限算成 255 会把满载的合法帧判成非法）。3 个变异体（成功分支不前进、坏帧
  清空全缓冲、可变帧长度加 7 而非加 6）均先编译通过再变红、还原复绿；收帧上限本身由
  「L 是单字节」按构造保证有界，`Reader` 的 `maxFrame` 是兜底。
- **Modbus 串口从站 RTU/ASCII 分帧长度上界的回归测试**（资源滥用/输入校验）：串口
  从站与 TCP 不同，RTU 没有长度前缀，只能按功能码推导帧长；推导不出来时读静默，
  并以 `len(frame) > mb.RTUMaxFrame` 兜底。三条上界此前都没有测试：总线上持续
  吐字节的故障设备（或写坏的长度字段）能否被及时截断，改动不会被发现。新增
  `TestReadRTUFrameBoundsUnknownFuncCode`（未知功能码 + 超过 `RTUMaxFrame` 的字节流
  必须在读满上限时丢弃，消费字节数不超过上限）、
  `TestReadRTUFrameRejectsCorruptByteCount`（FC16 字节数写成 0xFF 推导出 264 字节
  帧长，必须直接丢弃，绝不照它去读一段不存在的长帧、把后续请求一起吞掉）、
  `TestReadASCIIFrameBoundsOverlongFrame`（无 CRLF 的字节流必须在 `ASCIIMaxFrame`
  处截断）。三个用例都用计数式内存串口断言实际消费字节数，3 个变异体（三处上界
  都抬到 `1<<20`）均先编译通过再变红、还原复绿。
- **Modbus TCP 从站 MBAP 分帧长度上界的回归测试**（资源滥用/输入校验）：从站的
  TCP `serve()` 用 `if length < 2 || length > 254 { return }` 校验 MBAP 长度
  字段，但**此前没有测试钉住**，去掉上界或把下界改松都不会被发现。上界防的是
  「对端声称 length=65535 却不发正文」：服务端会在 `io.ReadFull(pdu)` 里一直
  等到 idle 读超时（默认 5 分钟）才断开，白占一个 MaxClients 名额，单客户端用
  少量连接即可耗尽连接槽（连接放大 DoS）；下界防的是 length=1 切出空 PDU 后
  `respond()` 取 `pdu[0]` 越界 panic。新增
  `TestServeRejectsOversizedMBAPLength`（length=300 且不发正文时，服务端须立即
  关连接——断言读到 EOF 而非客户端读超时）与
  `TestServeRejectsEmptyMBAPPDUWithoutPanic`（length=1 时干净拒绝，`BadFrames`
  保持 0）；2 个变异体（`>254` 改 `>65535`、`<2` 改 `<1`）均先编译通过再变红、
  还原复绿。
- **BACnet MS/TP 分帧器长度上界的回归测试**（资源滥用/输入校验）：MS/TP 的
  长度字段是 2 字节，`frameScanner.next` 会据它 `more(need-len)` 预取正文；代码
  已在预取前检查 `length <= MSTPMaxData`(501)，但**没有测试钉住**。不检查时，
  一条声称 502/65535 的畸形头即可让每条连接按声称长度多读至多 64 KiB（RS-485
  上还会一直等到超时）。新增 `TestFrameScannerRejectsOversizeLengthBeforeReading`
  （502/65535 均在读正文前拒绝，且断言单次 `ReadFull` 索要 ≤ 8 字节头）与
  `TestFrameScannerAcceptsMaxDataLength`（恰好 501 的合法帧完整读出，钉住
  `<=` 而非 `<`）；2 个变异体（去长度上界、`<=` 改 `<`）均先编译通过再变红、
  还原复绿。
- **outbox「死记录」压缩已补（资源滥用）**：`internal/outbox` 对单个 sink 承诺
  「条数 / 字节 / TTL」三重上限，但 `enforce` 丢旧记录时只推进 `head`，被丢记录
  仍占着内存里的 `entries` 索引与 WAL 文件字节；真正的 `compact` 只由 `Ack`
  路径触发。于是「下游长期不可达、从不 Ack」的 sink 永远等不到那次压缩——
  `len(entries)` 与 `fileSize` 随入队次数线性增长，`MaxRecords`/`MaxBytes` 只
  约束了「存活记录」，约束不住这份死空间。边缘网关可连续运行数月，单个 sink
  即可吃掉数十 MB 内存 + 数百 MB 磁盘（多 sink 叠加更甚），而这正是断网队列
  最该待得住的场景。现在 `enforce` 在丢弃后检查死字节占比：`dead = fileSize -
  bytes`，当 `dead ≥ 1 MiB` 且 `dead ≥ live`（死记录过半）时就地 `compact`，
  把索引与文件一起收紧到存活集规模；判据用字节而非条数，WAL 大小由字节决定，
  死记录过半才压缩可把文件稳定控制在「约两倍存活集 + 一次入队」以内。
  新增 `TestNeverAckedSinkStaysBounded`：`MaxRecords=100`、不 Ack、连入 3 万条
  200B 载荷，断言存活记录仍为 100、`entries` 索引 < 15000（无修复时为 30000）、
  WAL < 3 MiB（无修复时约 10 MB），且最新一条记录与载荷经压缩后完好可读；
  2 个变异体（禁用压缩调用、把 `dead` 算成 `live - fileSize`）均先用 `go vet`
  过编译再变红、还原复绿。顺带复核 `internal/audit.readSegment` 的 `size` 入参：
  它完全未使用 `size`，唯一的 `size` 驱动分配在 `lastRecord` 且数学上封顶
  `64 KiB`（`off = max(0, size-tail)`），`seg.size` 又来自 `os.FileInfo.Size()`
  而非持久化索引——无缺口，不改。
- **S7 驱动 TPKT 长度上界的回归测试**（资源滥用/输入校验）：S7（ISO-on-TCP）
  的 TPKT 长度字段由对端给出，`readFrame` 会按它 `ReadFull(n-4)` 读取正文。长度
  已收紧到 `[4, 8192]`（`if n < 4 || n > 8192`），但**没有测试钉住**：去掉任一侧
  或把比较符写成 `<=`/`>=` 都不会被发现。新增
  `TestReadFrameRejectsOversizeTPKTLength`（0/3/8193/65535 均在该正文之前判协议错，
  断言没有去 `ReadFull` 那段并不存在的正文）与
  `TestReadFrameAcceptsBoundaryTPKTLength`（恰为下限 4 的空帧与上限 8192 放行）；
  4 个变异体（去上界、去下界、上界改 `>=`、下界改 `>`）均先编译通过再变红、还原复绿。
- **MC（3E）驱动数据长度上界的回归测试**（资源滥用/输入校验）：MC 副头部之后
  的 16 位「数据长度」由对端决定，`framing.RoundTrip` 会按它 `ReadFull` 一段等长
  缓冲。长度此前已收紧到 `[2, 4096]`（`if dataLen < 2 || dataLen > 4096`），但
  **没有测试钉住**：去掉任一侧或把 `<`/`>` 写成 `<=`/`>=` 都不会被发现。新增
  `TestRoundTripRejectsOversizeDataLen`（0/1/4097/65535 均在该正文之前判协议错）
  与 `TestRoundTripAcceptsBoundaryDataLen`（恰为下限 2 与上限 4096 放行）；4 个
  变异体（去上界、去下界、上界改 `>=`、下界改 `>`）均先编译通过再变红、还原复绿。
- **OPC UA 驱动入站报文上界的回归测试**（资源滥用/输入校验）：驱动的
  `readSecureMessage`/`readConnMessage` 在 `transport.Stream.ReadFull(int(ch.Size)-8)`
  之前，把服务端声明的 `MessageSize` 收紧到协商的接收缓冲 **`bufferSize`(65535)**。
  codec 的 `DecodeConnHeader` 只做绝对健全性上界（`>64 MiB`），而 `ReadFull` 会
  立刻 `make([]byte, n)`；本驱动在 HEL 里声明的 `ReceiveBufSize` 正是 `bufferSize`
  且**不支持分块**（收到 `Chunk!='F'` 直接报错），所以对端本应发送的单条报文不会
  超过它。不收紧的话，一个失配/恶意的服务端即可让每次读按声称长度分配至多
  **64 MiB**（每条连接每轮采集/每次 Publish 都来一次）——与发送侧
  `len(frame) > bufferSize` 的检查完全不对称，且后者已有 `TestWriteOversizedFrameRejectedLocally`。
  新增 `inboundSizeOK` 帮助函数 + 三条测试：`TestReadSecureMessageRejectsOversizeInbound`
  与 `TestReadConnMessageRejectsOversizeInbound`（`bufferSize+1`/`8 MiB`/`64 MiB` 均在
  **读正文之前**判协议错，且断言没有向流索要超出 8 字节头的任何字节）、
  `TestReadSecureMessageAtBufferSizePassesGate`（恰好等于 `bufferSize` 放行大小判定，
  钉住 `>` 而非 `>=`）。2 个变异体（去上界、`>` 改 `>=`）均先编译通过再变红、还原复绿。
- **幂等表容量治理的边界回归测试**（资源滥用）：`Runtime.idemPutAt` 对
  `X-Idempotency-Key → 写结论` 表做容量治理——仅当「**新** key 且已达
  `maxIdemEntries`(4096)」时才触发：先清过期（`idemTTL`），仍达上限再按 `at`
  淘汰最旧到低水位 `idemLowWater`(3072)。硬上限与「淘汰最旧/保留最新」已由
  `TestIdemMapBounded` 钉住，但两条更易被改坏的边界**没有测试**：①**同 key
  覆盖不触发淘汰**——守卫若写成「达上限就淘汰」（漏掉 `!exists`），同一 key 的
  高频重试会误删其它仍在有效期内的幂等记录，让重放保护失效；②**过期项先被
  清掉**——若删掉 TTL 清理只剩按 `at` 淘汰，会白删新近记录、留下本可直接
  清掉的过期项。新增 `TestIdemSameKeyDoesNotEvict` 与
  `TestIdemPurgesExpiredBeforeEvicting`；2 个变异体（`!exists` 守卫去掉、删
  TTL 清理循环）均先编译通过再变红、还原复绿。
- **OPC UA 服务端入站消息上界的回归测试**（资源滥用/输入校验）：服务端在
  `make([]byte, Size-8)` 之前把 `Size` 上界收紧到 **8 MiB**（`server.go` 的
  `if int(h.Size) < 8 || h.Size > 8<<20`）。codec 的 `DecodeConnHeader` 只拦
  `>64 MiB`，若不在这里再收紧，一条声称 8 MiB..64 MiB 的畸形报文就会让每条
  连接按声称长度预分配——`MaxClients` 条连接即可把内存放大到数 GB（激活后头部
  读取刻意不设超时，正文读取虽有超时但 `make` 在读到正文之前就已发生）。该
  上界此前**没有测试钉住**。新增 `TestOversizeMessageRejected`（`above max` =
  `8<<20+1` 走手工检查被拒、`below min` = `7` 走更早的 `DecodeConnHeader`
  被拒，均断言服务端回 `ERR` 而非分配/崩连接）；2 个可独立观测的变异体（删上界、
  把上界抬到 codec 的 `64<<20`）均先编译通过再变红、还原复绿。下界 `<8` 与
  `DecodeConnHeader` 重复，属纵深防御、不可独立变异验证，已在测试注释中说明。
- **ADS 帧长上界的回归测试**（资源滥用/输入校验）：ADS（AMS/TCP）的 TCP 头
  length 字段是 32 位，驱动 `readFrame` 在 `FrameLen` 之后直接
  `make([]byte, n)`。`FrameLen` 已校验 `n <= MaxDatagram`（4 MiB），但一条
  声称 4 GB 的畸形/恶意报文若绕过这道上界，就会让进程按声称长度分配而被打爆。
  该上界此前**没有测试钉住**（`TestFrameLen` 只覆盖正常帧与短头）。新增
  `TestFrameLenBounds`：恰好等于 `MaxDatagram` 放行、超一字节拒绝、小于 AMS
  头拒绝；3 个变异体（去上界、去下界、`>` 改 `>=`）均先编译通过再变红、还原
  复绿。
- **MTConnect 响应体上限的回归测试**（资源滥用/输入校验）：MTConnect 驱动把
  `transport.address` 指向的 Agent 返回的文档整份读入内存，`readBody` 有两道
  上限——原始字节与 **gzip 解压后**字节各不得超过 `maxDocumentBytes`（32 MiB）。
  后者是真缺口：`gzip` 压缩比可达上千倍，一个几十字节的响应体解开就是 GB 级，
  只按「读到的压缩字节数」判断等于没有上限（被入侵或误配置的 Agent 可把驱动
  撑爆）。这两道上限此前**没有任何回归测试钉住**。新增 `TestReadBodyCapsRawSize`
  （恰好等于上限放行、超 1 字节报 `errBodyTooLarge`）与
  `TestReadBodyCapsGzipExpansion`（gzip 炸弹被解压后上限拦下、解压后正好等于
  上限放行），用小 limit 直接测 `readBody`，无需真造 32 MiB；3 个变异体（去
  原始上限、去解压后上限、`>` 改 `>=`）均先编译通过再变红、还原复绿。
- **日志环形缓冲的单条字段体积上限**（资源滥用）：ring 是常驻内存的「最近 2000
  条日志」，单条内容却可能由外部输入决定——设备/Broker 返回的错误会被 scheduler
  记成 `lastErr` 再落日志，而 `textval` 等解码错误的串里会嵌入原始 payload
  （`cannot parse %q as …`）。原先 `Ring.Handle` 对 `Message` 与 `string`/`[]byte`
  属性**没有任何体积上限**，一条 MB 级日志乘上 2000 条容量即可长期占住几十 MB，
  并随每次 `/api/v1/logs` 查询整段返回。现在在唯一累积点统一封顶：单字段截到
  4 KiB，按 rune 边界回退并追加 `…(truncated)` 标记（劈开多字节字符会让 JSON
  响应出现 U+FFFD 乱码）；数字/布尔/时间等定长类型原样保留，恰好等于上界的值
  不被动。测试 `TestRingCapsEntryField` 覆盖超长 `Message`、`string` 属性、`[]byte`
  属性、边界值不变与短值不变；4 个变异体（去 Message 截断、去属性截断、`<=` 改
  `<`、去掉 rune 回退）均先编译通过再变红、还原复绿。
- **Modbus TCP 从站入站数量上限的回归测试**（资源滥用/输入校验）：从站在**触碰
  映射表之前**先校验主站请求的数量与字节数（FC03/04 寄存器 ≤125、FC01/02 位
  ≤2000、FC15 线圈 ≤1968、FC16 寄存器 ≤123，且 FC15/16 的数量字段必须与字节数
  字段自洽，地址区间 `addr+qty>65536` 回 0x02、数量非法回 0x03）。这些上限此前
  已在代码里，但**没有任何回归测试钉住**——一次重构删掉某条判定，一条 qty=65535
  的 FC03 就会让从站按 qty 预分配并循环 qty 次做映射查找（单条请求的 CPU/分配
  放大）。新增 `TestReadQuantityBoundsRejected`（FC03/04 超 125、FC01/02 超 2000、
  读数量 0、地址越界回 0x02）与 `TestWriteQuantityBoundsRejected`（FC15 超 1968、
  FC16 数量/字节数不一致、写数量 0），并断言被拒的写**不会**下发到驱动。6 个
  变异体（逐条删除 125/2000/1968 上限、删字节数一致性、删读/写 `qty<1`）均先
  编译通过再变红、还原复绿。
- **审计 fail-closed 模式**（`storage.audit.required`，收窄等保 2.1.3 c「审计中断，
  确保日志记录受到保护」）：默认行为不变（审计写失败只让 `/healthz` 降级，
  不阻断业务）；显式打开 `required` 后，审计**第一次**写失败即关门，变更类请求
  返回 `503 audit.unavailable` + `Retry-After: 5`，业务处理器根本不执行：
  - 读请求与只读语义的 POST（`/api/v1/config/validate`）不受影响——审计故障时
    更需要看清状态、校验配置；
  - 门控不止在 HTTP 层：`Runtime.Write` 同样挡一次，从站主站（Modbus / OPC UA
    server）的写不经过北向 API，但同样是会被审计的事实；
  - HTTP 层缓冲变更类响应并给请求挂审计标记：若**这个请求自己的**审计写失败，
    原本的 2xx 会被改写成 503，消息明确写「操作可能已执行但未留痕，重试前请先
    核对现场状态」；已经返回 4xx 的请求保持原错误，不被 503 掩盖；
  - 门是熔断器而不是永久开关：关门期间每个变更类请求触发一次限流（5s）的探测
    写入，成功即清掉失败计数、门重新打开。没有探测会死锁——门关后没有业务
    写入，磁盘修好了也永远证明不了它好了；
  - `required` 必须与 `enabled=true` 同时成立：拒绝所有写却又不记审计，只会把
    服务变成一台什么都不做的机器，配置期直接拒绝。
  `/api/v1/audit/stats` 增加 `required`/`blocked` 两个字段，便于运维直接确认
  「为什么写请求都被拒」。测试：`internal/config/audit_required_test.go`、
  `internal/runtime/audit_gate_test.go`、`internal/northbound/httpapi/audit_gate_test.go`；
  18 个变异体（阈值不降、永不 Blocked、失败不计数、健康不降级、探测永远失败 /
  不限流、白名单失效、门控恒放行、不改写 2xx、连 4xx 也改写、缓冲丢响应头、
  标记不生效、`Runtime.Write` 不挡）均先编译通过再变红、还原复绿。
  **仍如实登记的边界**：进程内审计库无法阻止有 OS 权限者 `kill -9` 或改目录权限；
  失败那一条审计记录仍会丢（只能在响应里说明，不做两阶段提交——那会引入设备侧
  双写不一致）；内部定时任务（报警状态机、`outbox` 重投）不在门控范围，它们不
  改变现场设备状态。
- **敏感信息用后清零扩到 7 条真实材料路径**（收窄等保 2.1.6 c「剩余信息保护」
  的缺口）：此前只有两处接入 `internal/secret.Wipe`（`injectConfigKEK` 的 KEK
  副本、`release sign` 命令行自己解码的私钥），真正经手密钥的中间缓冲仍随 GC
  留在堆上。本次补齐：
  - `release.Sign`：由 `decodePrivateKey` 解出、真正喂给 `ed25519.Sign` 的私钥
    副本签名后清零（此前只清了命令行那份，签名用的那份没人管）；
  - `envelope.Encrypt`：明文的 `[]byte` 副本；`envelope.Decrypt`：GCM 明文与
    base64 解码出的 raw，**失败分支用 `defer` 一并清零**——有人在喂篡改密文时
    才是最需要清理的场景；
  - `tlscert.Generate`：自签私钥的 PEM 与 DER；`tlscert.ClientConfig`：出站
    mTLS 的客户端私钥 PEM 与 CA PEM。后者把 `tls.LoadX509KeyPair` 换成显式读取
    两个文件再 `tls.X509KeyPair`——库内读盘的缓冲调用方拿不到句柄，根本无从
    清零，这是本控制点最典型的漏点；
  - `config.Open` / `loadVersion`：配置文件正文与版本快照正文。未注入 KEK 时
    正文里是明文通道凭据；`loadVersion` 因此**不再把原始字节返回给调用方**
    （`Rollback` 原本只是 `_ = raw`，`VersionConfig` 直接丢弃）；
  - `mqtt.ConnectPacket` 的报文正文与 `Client.Connect` 写出的 CONNECT 报文：
    MQTT 3.1.1 的 Password 是明文字段，连接可能持续数小时，不清零等于让口令在
    整个连接生命周期里驻留。
  测试用包级 `var wipe = secret.Wipe` 接缝替换成 spy，做**白盒**断言：「清之前
  的快照确实含那段明文/私钥」（证明清的是真材料，不是等长无关缓冲）、「清之后
  同一块内存全零」，同时断言返回值没被误伤——`tlscert` 的两条用例真跑一次 TLS
  与双向 TLS 握手，`mqtt` 的用例真跑一次到 fake broker 的 CONNECT 并核对 broker
  收到的报文里确有口令。14 个变异体（各清零点逐个移除、失败分支不清、私钥 PEM
  只清一半、先清零后复制明文）均先编译通过再变红、还原复绿。
  **实现陷阱记录**：Go 规范不保证 `string(b)` 复制——编译器在能证明 b 之后不再
  被读时会复用其底层数组，因此「先转 string 再 wipe(b)」会把返回值抹成 NUL
  （开发期 `TestRoundTrip` 真实变红过）。需要「先清零、后使用」的地方一律显式
  复制再清。**仍如实登记的边界**：string 形态的密钥（命令行 hex、`os.Getenv`
  原值、`model.Channel.Password`、`tls.Certificate` 内已解析的私钥结构）无法原地
  清零，清零是纵深防御的尽力而为而非密码学保证，彻底消除依赖内存锁定 / 安全
  交换分区 / 禁用 core 等部署手段。
- 审计锚点升级为**双端锚定**（收窄等保 2.1.3 b「审计记录保护」里「删头本地不可
  检测」的缺口）：`audit.anchor.json` 升级到 v2 布局，除尾部最新 `seq+hash` 外，
  再记录「本存储合法保留的第一条」的 `seq+hash`（`headSeq`/`headHash`），两者
  一起纳入锚点 MAC。此前删掉最旧的记录/整段后，剩下的仍是一条自洽的链，
  `Verify` 无从判断「原本从哪条开始」而返回 OK。现在：
  - 删头（逐行删或删最旧整段）→ 现存首条 seq 大于锚点 `headSeq` → 报
    `head anchor mismatch`（`TestHeadAnchorDetectsHeadDeletion` /
    `TestHeadAnchorDetectsWholeSegmentDeletion`）；
  - 删头后再改写首条记录（如清空 `prev` 伪装成新链起点）→ hash 与 `headHash`
    不符，同样被抓；头部字段被 MAC 覆盖，裸改 `headSeq` 会先报 `anchor MAC
    mismatch`（`TestHeadAnchorMAC`）；
  - 合法保留淘汰会由 `dropLocked` 推进头部、`enforceLocked` 重写锚点，
    运行期与重启后仍通过（`TestHeadAnchorAdvancesOnRetentionEviction`）；
  - 发现删头后继续采集，头部字段**不会**被现存首条「自愈」——证据保留到运维
    介入（`TestHeadAnchorNotHealedByNewWrites`）；
  - 旧版 v1 锚点继续接受（MAC 按 v1 布局校验），下一次写入升级为 v2；无密钥
    配置下锚点本身可被改写，删头仍不可检测，如实保留为边界
    （`TestHeadAnchorUnkeyedStillBoundary`）。
  运维手工清空审计目录时须连同 `audit.anchor.json` 一起删除——保留锚点会让
  `Verify` 如实报「头部记录被删除」，这是设计意图而不是误报。7 个变异体（跳过
  头部校验、MAC 不覆盖头部字段、淘汰不推进头部、用现存首条自愈、淘汰不重写锚点、
  头部只比 seq 不比 hash、写入时无条件覆盖头部）均先编译通过再变红、还原复绿。
- 审计链支持带密钥（HMAC-SHA256）与尾部锚点（收窄等保 2.1.3 b「审计记录保护」的
  防伪造/防删尾缺口）：配置环境变量 `UIC_AUDIT_CHAIN_KEY`（hex，≥16 字节，建议 32，
  不进配置文件、不落盘）后，新记录改 HMAC-SHA256（`Record.Alg="hmac-sha256:v1"`），
  掌握审计目录写权限但没有密钥者**无法为篡改内容重算出合法链**；老记录按各自
  `alg`（空/`sha256`）继续用 SHA-256 校验，链按 `prev` 值相连，「先无密钥、后配
  密钥」的存量审计逐条可验。同时新增 `audit.anchor.json`（0o600，原子写，配密钥时
  带 MAC）记录最新一条的 `seq+hash`：删尾、整份删除、剥掉锚点 MAC、伪造 MAC 均被
  `Verify` 抓住（哈希链自身看不见删尾——剩下的仍是一条自洽链）。带 MAC 的记录在
  无密钥环境**不予校验并判失败**，绝不把「验不了」当「没问题」；非法/过短的
  `UIC_AUDIT_CHAIN_KEY` 让启动失败而非静默退回无密钥链。`/api/v1/audit/verify`
  新增 `keyed`/`unkeyed` 计数，如实披露有多少记录处在「有 MAC」与「仅无密钥哈希」
  两档。**仍如实登记的本地边界**：无密钥配置下的删头、以及「记录+锚点一起回滚到
  某历史真实状态」的截断攻击本地不可检测（`TestAnchorTruncationBoundary` 钉住），
  仍需站外集中审计（Seq 游标 + append-only/只读收集端）兜底。测试：`audit_keyed_test.go` 六个用例
  （HMAC 链校验与计数、降级重算伪造被拒、无密钥必失败、删尾/删锚点/无 MAC/错 MAC
  锚点全红、老链升级、锚点权限与无残留临时文件）+ `runtime/audit_chain_test.go`
  （env 解析四种形态、非法密钥拒绝启动、接线后 Verify 报 Keyed>0）。5 个变异体
  （重算时忽略链密钥、跳过锚点检查、不查「锚点超前」、不写 `alg`、MAC 比对恒过）
  均先编译通过再变红、还原复绿。
  - 审计中断可见性（等保 1.3 c)：`runtime.Audit` 记连续写失败次数，达 `auditFailThreshold`(3) 时
  `/healthz` 置 `status=degraded` 并挂 `problems[state=audit-write-failing]`（写明「这段时间的动作
  没有留痕」）+ `uic_audit_write_failing` 指标 + `audit_write_failing` 日志；单次瞬时失败不打红，写
  恢复后 streak/指标/问题自动清零。审计是进程内库而非独立受保护进程，防 `kill -9`/改目录权限的
  「进程级保护」如实仍归 OS/部署域（`TestAuditWriteFailureEscalatesToHealth`，3 变异体：不升级、
  不恢复清零、阈值 off-by-one，均先编译通过再变红、还原复绿）。
- 进程外驱动的日志与埋点跨进程回传（收口 G7 里「`Log/Metrics` 不跨进程」的缺口）：
  此前 guest 侧交给驱动的 `driver.OpenConfig` 只有 Channel/Device，`Log` 为 nil、
  `Metrics` 为 nil。内置驱动里有多处**直接** `cfg.Log.Warn(...)` / `cfg.Metrics.Observe(...)`
  而不判空（iec104/iec101/knx/secs/iec61850/dnp3/mtconnect），这类驱动一旦配成
  `ext` 通道，第一次打日志就是子进程 panic——表现为「这台设备莫名反复崩溃」。
  现在 guest 侧给驱动非 nil 的 `cfg.Log`（`slog.Handler` 写入有界缓冲，基础属性
  device/channel/protocol/origin 由 OpenArgs 派生）与 `cfg.Metrics`（counter 在
  guest 侧按 name+labels 聚合、observe 逐条保留），两者随每次 RPC 应答搭车回传
  （`wire.Telemetry`，`Host.call` 单点重放），宿主重放进自己的 `slog.Logger` 与
  注入的 `driver.Metrics`——进程外与进程内驱动在运维视图里没有区别。三条纪律：
  重放保留 guest 的**原始时刻**（不按收到时刻改写，等保 1.3 d「时间准确性」）、
  重放前先问宿主 `Enabled`（子进程日志不绕过日志级别）、缓冲溢出丢新并计数且
  宿主打 `driverproc_telemetry_dropped` 告警（各 256 条有界，绝不无限增长或撑爆
  应答）。如实保留的边界：子进程崩溃时最后一批未 drain 的记录会丢（排障日志不是
  审计）；`Lookup` 仍不跨进程（计算点驱动属同进程特例）。测试：
  `telemetry_test.go`（非 nil 契约、有界丢弃计数与 drain 复位、counter 聚合 vs
  observe 逐条、group 扁平化与级别名、重放保留时刻、尊重宿主级别过滤、无埋点
  落地时日志仍落地、丢弃告警）+ `telemetry_e2e_test.go`（真实编译并拉起
  `testdata/logguest` 子进程，断言日志与埋点经 UDS+gob 回到主进程、counter 聚合
  为 2）。6 个变异体（nil Log、nil Metrics、跳过级别过滤、改写时刻、Read 不搭车
  回传、去掉重放钩子）均先编译通过再变红、还原复绿。
- 进程外驱动（G7「扩展契约：语义化版本与能力声明」）：驱动可跑在独立子进程里，经 Unix
  域套接字上的标准库 `net/rpc` 与主进程通信（`internal/driverproc`）。`Channel.Ext`
  声明启动命令，主进程托管子进程（握手双向版本/驱动 ID 校验、经 JSON 回传能力元数据、
  指数退避监督重启、`context` 穿透到 RPC），`driverproc.Adapter` 实现标准
  `driver.Driver`/`Conn`，采集层零改动。子进程崩溃只影响走它的设备，主采集循环其余
  设备照常；传输层失败归类 `ErrDisconnected + Temporary` 以触发重连重拉。选择
  `net/rpc` 而非 gRPC 是为守住 ADR-0001 的单二进制/可交叉编译/零 CGO，详见 ADR-0006
  （含如实登记的缺口：无沙箱；TCP 回退与 `-check-ext` 见下）。
   执行前二进制校验（收口 G7「签名」缺口）：`ExtDriver.SHA256`（版本哈希）或
   `PubKey`+`SigFile`（ed25519 detached 验签）二选一，`verifyBinary` 在 `cmd.Start()`
   （fork/exec）之前对将运行的可执行文件核验，失败拒绝拉起、不产生半开监督状态；
   `Channel.Validate` 配置期拦「互斥/成对/hex 非法」，未配置即放行并告警
   （`driverproc_binary_unverified`）。复用 `internal/upgrade` 的标准库密码学原语但独立
   实现。单测 + e2e（`TestSpawnRejectsTamperedBinary` / `TestSpawnAcceptsMatchingDigest`）
   覆盖摘要匹配/不匹配、验签正负、篡改拒跑，两个变异体（比对恒过、验签恒过）先编译
   通过再变红、还原复绿。
   `-check` 可选的 ext 能力校验：默认 `-check` 不拉起子进程，显式 `-check -check-ext`
   时拉起 ext 子进程取回真实 Meta，由 `runtime.CheckExtDriverBindings`/`checkExtMeta`
   校验传输+TLS 能力，失败拒绝、结束回收子进程。`TestCheckExtMeta`（合成 Meta 覆盖
   传输不匹配/TLS 未声明）+ `TestCheckExtPassesWithSupportedTransport`/
   `TestCheckExtRejectsUnsupportedTransport`（真实 `uic -driverproc` 子进程）守护。
   崩溃循环的资源上界已收口（收口「无资源限制」缺口）：`Host` 重启退避从基数逐次翻倍、到
   `MaxRestartBackoff`（默认 5 分钟）封顶，崩溃循环最多约 12 次/小时（`backoffFor` +
   `TestBackoffForGrowsAndCaps`/`TestBackoffForMonotonic`，2 变异体：永不封顶、退避不增长，
   均先编译通过再变红、还原复绿）；真正的内存/CPU 配额与沙箱仍依赖外部 systemd/cgroup（属
   部署域）。
   TCP 回退传输（收口「Windows 无 UDS」缺口）：Windows 没有 UDS，进程外驱动原本起不来，
   与 G8 三平台交付冲突。`Options.Network` 为空时按平台自动（Windows→tcp、其余→unix），
   tcp 模式子进程只监听 127.0.0.1:0、经会合文件告知实际地址、host 回环 dial；回环 TCP 无
   UDS 的文件系统访问控制，故加连接级 32 字节随机共享令牌（`authConn` 常量时间比对，未
   鉴权不进 RPC，避免绕过 Handshake 直接调 Service.Open），令牌经环境注入不落盘不进配置；
   UDS 路径零改动。`TestEndToEndTCPTransport`（真实子进程走 TCP 全链路）+
   `TestServeTCPAuthGate`（错令牌进不了 RPC）+ `TestAuthConnReject`/`TestAuthConnAccept` +
   `TestResolveNetwork` + `TestWriteEndpointFile` 守护，3 变异体（移除 Serve 鉴权门、令牌比对
   恒过、host 不写令牌）先编译通过再变红、还原复绿。
  端到端测试用真实 `uic -driverproc` 子进程覆盖全链路、握手拒绝与崩溃隔离。热更新移除
  ext 通道/设备时，`Runtime.reconcileExtDrivers` 按「最终配置仍需哪些宿主」对账回收
  子进程（`Manager.KeepOnly`），与旧 collector 异步 `Close` 的时序解耦，避免「改点位→
  驱动进程误重启」。
- Outbox 落盘数据文件权限收紧（收口等保 2.0 对照表 1.6 c)「剩余信息保护」）：断网补发的
  WAL 缓冲段从 `0o644` 收紧到 `0o600`、目录从 `0o755` 收紧到 `0o700`（`internal/outbox`）。
  WAL 里是尚未投递到 MQTT/Sparkplug 的北向载荷（设备读数），目录 `0o755` 会让同机其它
  用户列出全部 WAL 文件名与游标元数据。与 `internal/audit` / `internal/history` 同姿势，
  `TestDirAndFileMode` 钉住目录与 WAL 段权限位（FS 不保留权限位时 skip），变异（目录
  `0o700→0o755`）先编译通过再变红、还原复绿。
- 应用日志文件权限收紧（收口等保 2.0 对照表 1.6 c)「剩余信息保护」）：运维配置的
  应用日志从 `0o644` 收紧到 `0o600`（`internal/runtime` `New`）。日志会带设备 ID/
  错误文本、极端情况夹带上报载荷片段，路径由运维任意配置，不该默认对同机其它用户
  可读——与 `internal/audit` / `internal/history` / `internal/outbox` 同姿势。
  `TestLogFileMode` 钉住日志权限位（FS 不保留权限位时 skip），变异（`0o600→0o644`）
  先编译通过再变红、还原复绿。
- 落盘数据文件权限收紧（收口等保 2.0 对照表 1.6 c)「剩余信息保护」）：历史采样段
  从 `0o644` 收紧到 `0o600`、目录从 `0o755` 收紧到 `0o700`（`internal/history`）。段里
  是带设备/点位标签的时序采样数据，目录 `0o755` 会让同机其它用户列出全部段文件名与
   `.bounds` 边车元数据（哪些设备/点位在何时有多少采样），对「剩余信息保护」是不必要的
  暴露；与 `internal/audit` 同姿势。`TestDirAndSegmentMode` 钉住目录与段文件权限位
  （FS 不保留权限位时 skip），变异（目录 `0o700→0o755`）先编译通过再变红、还原复绿。
- 诊断导出文档级粒度（收口等保 2.0 对照表 1.2 d)「客体到报表/文档级」）：新增
  `GET /api/v1/diagnostics/{artifact}` 端点，与整包 zip（`GET /api/v1/diagnostics/bundle`）
  同级权限（`PermDiagnostics`），但可单独拉取单个工件——`manifest` / `config.redacted` /
  `metrics` / `logs` / `health` / `devices` / `outbox` / `history` / `alarms` 九类。RBAC 客体
  粒度从「整包」收紧到单文档。可选子系统（outbox / history）未启用时返回
  `diagnostics.artifact_unavailable`（404）而非空文件，与整包在缺子系统时省略该条目一致；
  未知工件名返回 `diagnostics.unknown_artifact`（404）并列出全部合法名。
  `DiagnosticsBundle` 重构为复用同一组 per-artifact 方法（`diagnosticsManifest` / … /
  `diagnosticsAlarms`），bundle 回归仍含全部基础条目。
- 主动吊销会话（收口等保 2.0 对照表 2.4 b)「及时关闭不需要的会话」）：此前只有被动
  闲置超时（默认 30 分钟），新增即时吊销能力。`auth.Reloadable` 引入 `revoked` 映射
  （sha256→吊销时刻，热更新不丢失），新增 `RevokeUser(user)` 吊销指定用户全部会话、
  `RevokeAll(except)` 吊销全部 except 豁免调用方；HTTP 层新增 `POST /api/v1/auth/revoke`
  （body: `{"user":"..."}`，`PermConfigWrite`）与 `POST /api/v1/auth/revoke-all`
  （body: `{"except":"<token>"}`），Open 模式拒绝，`authenticate` 在 TokenFresh/
  SessionAlive 后新增 `Revoked` 检查，吊销立即生效。审计留痕（操作者 + 被吊销用户 /
  吊销条数）。
- 内嵌凭据串脱敏（收口等保 2.0 对照表 1.6 c)「剩余信息保护」的真实泄露面）：此前
  脱敏只按「字段名是否像凭据」判断，SL 651 与 DLT645 驱动把通信密码编进
  `labels.options`（如 `retries=2,password=1234`），字段名 `options` 不含凭据片段，
  导致 `GET /api/v1/config` 与诊断包的 `config.redacted` 整串明文回显设备口令。新增
  `hasInlineSecret`：按逗号/分号/空白切分字符串值，任一 `k=v` 的 `k` 命中
  `driver.LooksSecret` 时把**整串**替换为 `***`。不把 `***` 内嵌进串内，是为了让
  `resolvePlaceholders` 走「同路径整体 == ***」的既有回填路径，`GET → 改一个字段 →
  apply` 的运维路径不会把设备口令写坏；无凭据的 options 原样保留，不过度脱敏。
- 集群控制面凭据保密性（收口等保 2.0 对照表 1.5 a)/b) 的 raft 旁路）：
  集群模式下 `ApplyConfig` 会把 canonical 配置（含链路口令明文）作为 raft 命令
  提交，而 raft 日志与状态机快照会落在每个节点的磁盘上、并经节点间网络复制，
  绕过了配置文件已有的信封加密。现在注入 KEK 后：
  - 配置载荷经 `config.Manager.SealControlPayload` 封装为 `sealedConfig` 再提交，
    接收端 `OpenControlPayload` 用同一 KEK 解开；无 KEK/KEK 不匹配/篡改/域标签
    不符一律 fail-closed，绝不把密文当明文 apply。
  - 状态机快照整份封装（`sealedSnapshot`），raft FileSnapshotStore 落盘与复制
    给新副本时不再出现口令明文。
  - 未注入 KEK 时如实退回明文（`sealed=false` / 旧格式快照），与配置文件
    「无 KEK 即明文落盘」保持同一姿势，不假装加密。
- raft 节点间传输 mTLS（收口等保 2.0 对照表 1.5 a) 传输保密性）：此前 raft 用
  `raft.NewTCPTransport` 明文承载控制面流量，日志/快照/成员表可被链路窃听。
  新增 `cluster.tls`（`enabled`/`certFile`/`keyFile`/`caFile`），开启后
  `internal/consensus` 用 `tlsStreamLayer`（`tls.NewListener` + `tls.Client`）承载
  transport，协议下限钉 TLS 1.2、双向证书认证（服务端 `RequireAndVerifyClientCert`
  + 客户端验证服务端）。配置期 `config.validateClusterTLS` fail-fast（启用却缺
  cert/key/ca、半配证书、disabled 却残留证书字段一律拒绝），启动期
  `runtime.buildClusterTLS` 加载失败即拒绝，**绝不静默退回明文**。`cluster.tls`
  默认关闭（opt-in），未启用时保持原明文 TCP 行为以兼容存量集群，此边界已在
  对照表如实标注。
- 测试：`TestTLSStreamLayerMutualAuth`（合法 mTLS / 客户端不信服务端 CA / 服务端
  不信客户端 CA 三路）、`TestClusterTransportTLS`（真实 TCP + mTLS 三节点选主与
  日志复制）、`TestConsensusNewProductionBackendWithTLS`（生产 bbolt 路径端口确实说
  TLS）、`TestValidateClusterTLS`、`TestBuildClusterTLS`。变异验证：去掉 ClientAuth /
  去掉 RootCAs / MinVersion 降到 TLS1.0 / resolveBackend 忽略 opts.TLS 退明文 /
  Dial 不补 ServerName / 校验漏 caFile——六处均先编译通过再变红、还原复绿。
- 审计目录权限收紧 + 哈希链诚实修正（收口等保 2.0 对照表 1.4 b)「审计记录保护」）：
  - 审计目录从 `0o755` 收紧到 `0o700`（段文件本就 `0o600`）：目录若宽松会让同机
    其它用户列出全部审计文件名与元数据，对「审计记录保护」是不必要的暴露。
    `TestAuditDirMode` 钉住该权限位（FS 不保留权限位时 skip）。
  - 据代码复核修正对照表 1.4 b) 的虚标：此前误标 ✓，实测本地哈希链 `Verify` 对
    **删尾 / 删头 / 整份删除均返回 OK**（`chainHash` 是无密钥 SHA-256 且 `Verify` 只校验
    「已存在记录之间」的序号连续与前向哈希，本机无从得知「原本应有多少条」，掌握目录
    写权限的攻击者还可重算整条无密钥链）。`TestVerifyLocalBoundary` 钉住这一能力边界，
    把对照表该行从 ✓ 降为 ◐；「防删除/防伪造」的真正兜底是站外集中审计（`Forwarder`
    的 Seq 游标 + `uic_audit_forward_gap`，收集端须 append-only 且与主机隔离）。若将来
    给本地审计加外部锚点，`TestVerifyLocalBoundary` 会变红，届时须同步升格对照表。

### Tests
- 补强 `internal/sim/inovancelink`（汇川 Computer Link / FX-Links 内存从站）测试：
  覆盖率由 80.2% 提升到 **96.3%**（仅剩 3 条结构性不可达），并用 **28 个变异体**验证
  测试有效性（**23 个变红**，5 个如实记 NOT_CAUGHT，0 COMPILE）。新增
  `server_more_test.go`（10 个用例，360 行），不改既有 `server_test.go`。既有端到端
  回环只覆盖 D 区字读写与位设备拒绝；本轮补齐：
  - **建站/内存**：非法站号（-1/16/255，FX-Links 站号仅 00H..0FH）、监听失败、
    `Close` 真的关监听、`SetWord`/`Word` 与未预置读零。
  - **坏帧注入**：手工改帧 + 重算 SUM（`resum`）构造 Build* 发不出的请求——坏帧、
    非本站、位设备 M、未知命令 XX、读字计数 0/超 64、写字数与数据不符；后两者必须
    回**空数据**应答（断言 `Data==""`，而非仅「有应答」）。
  - **各区与多字**：D/R/T/C 字读、多字读/写地址逐字递增、字节序高在前。
  - **handle/readRequest**：stub `net.Conn` 注入非 EOF 读错误、应答写失败、非本站
    跳过后继续、双帧各自应答、超 512 字节不成帧；真实 TCP 空闲连接不堵 accept。
  - **3 条结构性不可达**：读字/写字 `BuildResponse` 失败（站号合法、数据偶数字节必
    成功）；`respond` 未知命令兜底（`ParseRequest` 已拒绝非 WR/WW）。
  - **5 个 NOT_CAUGHT 理由**：`handle-eof-log`（仅 debug 日志）、`handle-skip`（非本站
    写空切片 no-op）等价；`resp-parse`（ParseRequest 出错返回零值 req，Device=0 仍被
    设备守卫挡，冗余）；`resp-rw-builderr`/`resp-ww-builderr` 即上述不可达。
- 补强 `internal/sim/sl651`（SL 651—2014 水文内存遥测站）测试：覆盖率由 79.8%
  提升到 **98.5%**（仅剩 3 条结构性不可达），并用 **76 个变异体**验证测试有效性
  （**全部变红**，0 NOT_CAUGHT，0 COMPILE）。新增 `server_more_test.go`（17 个用例，
  420 行），不改既有 `server_test.go`。既有测试已覆盖 37H/3AH 查询、站号/密码/上行
  过滤、坏 CRC/坏功能码/截断/延迟/静默、SetValue/SetRaw、Trigger 链路维持报与驱动
  联调；本轮补齐：
  - **0% 的 Option 与访问器**：`WithStation`/`WithCenter`/`WithClass`/`WithFields`/
    `WithClock`、`SetMultiPacket`/`SetDropOnQuery`、`Clock`/`Now`、`isClosed`。
  - **M3 多包**：`SetMultiPacket` 应答以 SYN 起始、ETB 结束、正文前 3 字节包信息
    （直接字节断言）；`toMultiPacket` 坏帧报错。
  - **掉线/坏正文**：`SetDropOnQuery` 收查询即断链；3AH 正文去要素组静默（直接调
    `handle` 绕过收帧层）；未知功能码静默。
  - **建站/内存**：建站失败、无监听 `Addr` 为空、`SetValue` 非法/追加分支、`SetRaw`
    追加、`Value` 未命中。
  - **ServeStream/组帧**：stub `transport.Stream` 注入关闭/写失败/读错误/EOF；
    `retruncate` 坏帧；要素宽度与数据不符时 `reply`/`Trigger` 组帧报错；Trigger
    小时报/定时报；stub `net.Conn` 覆盖 tcpStream 写错误/Close 透传。
  - **3 条结构性不可达**：`acceptLoop` 的 Accept/Close 竞态防御；`reply` 里
    `retruncate`/`toMultiPacket` 的 `Parse` 失败（对刚组好的合法帧必然成功）。
- 修复 `internal/driver/sl651` 的 32 位可移植性：`maxStation = 9_999_999_999` 是无类型
  int 常量，作为 `%d` 实参在 32 位平台（linux/386）溢出 int 导致编译失败。显式定型
  `int64`（与 `n int64` 比较、`%d` 打印均兼容），六平台 `go test -c` 复绿。仅常量定型，
  不改行为，驱动既有测试全过。
- 补强 `internal/sim/s7`（西门子 S7comm 内存从站）测试：覆盖率由 80.0% 提升到
  **99.3%**（仅剩 `acceptLoop` 里「Accept 与 Close 竞态」一条防御分支不可确定性
  触发），并用 **96 个变异体**验证测试有效性（**全部变红**，0 NOT_CAUGHT，0 COMPILE）。
  新增 `server_more_test.go`（22 个用例，649 行），不改既有 `server_test.go`。既有测试
  已覆盖块目录/块上传分片/协商/越界读/只读区写/位写保邻/未知 PDU 断链；本轮补齐：
  - **访问器与内存守卫**：`PDULen`（含 ≤0 回落 480）、`RequestCount`（握手不计、读写计）、
    `SetBytes`/`Bytes`/`SetBit`/`Bit` 的负偏移/越界/非法位号、`Ensure` 扩容保留内容、
    `Close` 幂等、建站失败。
  - **纯函数**：`parseItem`（字节/位/坏规格）、`payloadBytes`（按位/按字节）、
    `userDataPayload`（数据头/长度）、`blockInfoPayload`（DB 标志、mc7 钳制）。
  - **readItem/writeItem 全错误码**：缺失区、负地址、越界、位号非法、零字节、长度不符、
    输入区只读，及位/字节的置位清位往返。
  - **handler 错误分支**：`handlePDU` 头/长度/参数/ROSCTR 校验（含「合法功能码但参数
    截断、留足 cap 暴露切片不 panic」）、`handleRead`/`handleWrite` 截断/坏 item/载荷
    越界、`handleUserData` 坏数据头与非数字块号、Setup 向下协商、极小 PDU 上传分片
    钳到 1 字节、Start/Upload/End 的参数与会话守卫。
  - **serve/readTPKT**：真实 TCP 注入坏 TPKT 版本/长度/未知 COTP 类型/短 DT/坏 S7 PDU
    断链；stub `net.Conn` 注入 CC/DT 应答写失败、readTPKT 身体读失败。
- 补强 `internal/sim/delta`（台达 Delta 薄封装从站）测试：覆盖率由 80.0% 提升到
  **100%**，用 **9 个变异体**验证测试有效性（**全部变红**，0 NOT_CAUGHT，0 COMPILE）。
  新增 `server_more_test.go`（3 个用例），不改既有 `server_test.go`。既有端到端回环
  已覆盖 SetHolding/SetCoil/SetDiscrete 的写入；本轮补齐读回接口 `Holding`（多值
  预置、未预置读零）、建站失败分支、`Close` 真的关掉监听（关闭后拨号必失败），以及
  **size=256 的双向边界**：界内最高字号 255 可写、256 越界预置必须被丢弃——size
  缩到 16 或扩到 65536 的两个变异体分别被高位读回与越界丢弃用例抓住。
- 补强 `internal/sim/vigor`（丰炜 Vigor VS 系列内存从站）测试：覆盖率由 77.6%
  提升到 **97.3%**（仅剩 3 条结构性不可达），并用 **53 个变异体**验证测试有效性
  （**49 个变红**，4 个如实记 NOT_CAUGHT，0 COMPILE）。新增 `server_more_test.go`
  （14 个用例，484 行），不改既有 `server_test.go`。既有端到端回环只覆盖 d/m 两区
  读写；本轮补齐：
  - **全元件译码**：字区 d/sd/r/t/c 与位区 x/y/m/s/sm 的元件码、D.b/R.b 的位号/字号
    译回（`decodeDevice`/`wordArea`/`bitArea`/`bcdAddr`/`bcd` 直接单测 + 真实帧往返）。
  - **坏帧注入**：手工组帧（`rawReq`）构造 Build* 因范围校验发不出的请求——非法站号、
    未知元件（0x31）、读字/读位超界计数（0x06）、写字数不符（0x04）、非本站静默。
  - **D.b 置位/清位**：原子写寄存器第 n 位后读字可见，清位后该位归零。
  - **handle/readRequest**：stub `net.Conn` 注入非 EOF 读错误、应答写失败、非本站
    跳过后继续、超 512 字节不成帧；真实 TCP 覆盖空闲连接不堵 accept、双帧各自应答。
  - **3 条结构性不可达**：读字/读位 `BuildResponse` 失败（`BuildResponseErr` 恒返回
    nil）；`respond` 未知命令兜底（`ParseRequest` 已拒绝未知命令）。
  - **4 个 NOT_CAUGHT 理由**：`handle-eof-log`（仅 debug 日志）、`handle-skip`（非本站
    写空切片是 no-op）等价；`resp-rw-builderr`/`resp-rb-builderr` 即上述不可达。
- 补强 `internal/sim/mbus`（M-Bus EN 13757 内存表计从站）测试：覆盖率由 77.8%
  提升到 **98.8%**（仅剩 `acceptLoop` 里「Accept 与 Close 竞态」一条防御分支不可
  确定性触发），并用 **80 个变异体**验证测试有效性（**79 个变红**，1 个如实记
  NOT_CAUGHT，0 COMPILE）。新增 `server_more_test.go`（24 个用例，450 行），不改
  既有 `server_test.go`。既有真实 TCP 回环已覆盖 SND_NKE/REQ_UD2/FCB 回放/访问号/
  坏校验和/坏 CI/静默/状态错误/更多记录主路径；本轮补齐：
  - **0% 的 Option 与访问器**：`WithHeader`（整数/文本身份、只改 Version/Medium 时
    保留默认身份）、`WithRecords`、`WithMoreRecordsThenAck`（第一段数据+后续标志、
    第二段只回 E5）、`WithAckOnly`（E5 及其 FCB 回放）、`AccessNo`/`Records`（副本
    语义）/`SetErrorResponse`（CI=70h+错误码、可恢复）/`Clock`。
  - **边界**：建站失败、无监听时 `Addr` 为空、`Value` 未命中、长帧 SND_UD 与从站
    帧（PRM=0）及单字符 E5 一律静默、REQ_UD1 走 handleREQ、记录表配置错误（组帧
    失败）时沉默而非回坏帧。
  - **ServeStream/tcpStream/isClosed**：用 stub `transport.Stream` 注入关闭/写失败/
    读错误/EOF 收尾；stub `net.Conn` 覆盖 tcpStream 写错误透传、短读报错、Close
    透传；`isClosed` 的 nil/ErrClosed/ErrClosedPipe/包装错误/超时各分支直接单测。
  - **1 个 NOT_CAUGHT 理由**：`nke-fcb`（SND_NKE 不清 FCB）——NKE 同时清空
    `lastReply`，回放条件 `len(lastReply)>0` 已单独把重传挡住，改 `fcbSeen` 被其
    掩盖，属冗余等价防御。
- 补强 `internal/sim/wecon`（维控高位 base 薄封装从站）测试：覆盖率由 72.7% 提升到
  **100%**，用 **9 个变异体**验证测试有效性（**全部变红**，0 NOT_CAUGHT，0 COMPILE）。
  新增 `server_more_test.go`（3 个用例，74 行），不改既有 `server_test.go`。既有端到端
  回环已覆盖 SetHolding/SetCoil/SetDiscrete 的**写入**；本轮补齐另一半契约：读回接口
  `Holding`/`Discrete`（高位 base、多值预置、未预置读零、置位/清位）、建站失败分支、
  以及 `Close` 真的关掉监听（关闭后向该地址拨号必失败）。size 固定 65536 以覆盖维控
  X base 57344 的高位段——把 size 缩到 1024 的变异体被高位读回用例抓住。
- 补强 `internal/sim/xinje`（信捷高位 base 薄封装从站）测试：覆盖率由 72.7% 提升到
  **100%**，用 **9 个变异体**验证测试有效性（**全部变红**，0 NOT_CAUGHT，0 COMPILE）。
  新增 `server_more_test.go`（3 个用例，78 行），不改既有 `server_test.go`。既有端到端
  回环（XD/XC 两套 base）已覆盖 SetHolding/SetCoil/SetDiscrete 的**写入**；本轮补齐
  另一半契约：读回接口 `Holding`/`Discrete`（高位 base、多值预置、未预置读零、置位/
  清位）、建站失败分支、以及 `Close` 真的关掉监听（关闭后向该地址拨号必失败）。size
  固定 65536 以覆盖信捷 XD X base 20480 的高位段——把 size 缩到 1024 的变异体被高位
  读回用例抓住。
- 补强 `internal/sim/coap`（内置 CoAP 服务端）测试：覆盖率由 72.6% 提升到
  **97.7%**（仅剩 7 条结构性不可达），并用 **108 个变异体**验证测试有效性
  （**99 个变红**，9 个如实记 NOT_CAUGHT 并给出理由，0 个 COMPILE）。新增
  `server_more_test.go`（21 个用例，513 行），不改既有 `server_test.go`。既有测试
  已覆盖 GET/PUT/POST、CON/NON、去重、Block2、发现、分离响应、RST 主路径；本轮
  补齐的是此前 **0% 的 Observe（RFC 7641）整块**与一批驱动不会主动触发的边界。
  测试走真实 UDP（复用既有 startServer/dial/send/readMsg），服务端单线程顺序收包，
  「先读掉上一条响应、再触发下一步」保证时序，不 sleep 赌时序。
  - **Observe 注册/通知**：GET+Observe:0 注册，首条响应带当前序号；`SetValue`
    推送 NON 通知（递增序号、Content-Format、Max-Age、原 token）；同 peer+token
    重注册不新增观察者；错误响应（非 2.05）不得注册。
  - **Observe 注销**：Observe:1 注销后不再收通知；两个不同 token（含等长不同字节、
    不同长度）观察者，注销其一保留另一个、再注销清空——覆盖 `bytesEqual` 的长度
    不等与逐字节不等两分支。
  - **CON 通知**：`SetNotifyConfirmable` 后通知用 CON，客户端空 ACK 被计入
    `NotifyAcks`；`pushNotify`/`takeMID` 的 MID 回绕（0xFFFF→1）。
  - **建站与夹具**：resolve/listen 失败均报错；`Close` 真的关 socket（二次 Close
    报已关闭）；`Value` 的 onGet 分支；PUT 更新 Content-Format 反映到后续 GET。
  - **Block2 边界**：noBlock2 老服务端降级（带 Block2 回 4.02、不带整包返回）；
    坏 Block2（SZX>6、长度>3）回 4.02；客户端点名小块被钳制；小载荷未点名分块
    不带 Block2 选项；「刚好越过末尾」的越界块回 4.02。
  - **handle/缓存**：非请求报文被忽略不计 requests；分离响应去重重发空 ACK+CON
    两条；去重缓存超过 1024 逐出最旧键。
  - **7 条结构性不可达**：`pushNotify`/`handle` 里 4 处 `Encode` 失败（token 经
    Decode 校验 ≤8、选项值合法，空 ACK 无载荷）；`build` 的 default 分支（methods
    只含 GET/PUT/POST）；`buildContent` 的 `size<=0` 与 `EncodeBlock` 失败（size
    恒为 16..1024 的 2 的幂）。
  - **9 个 NOT_CAUGHT 理由**：上述 7 条不可达，另加 `serve-copy`（单线程顺序处理，
    不拷贝收包缓冲等价）与 `serve-err`（收包循环仅在 Close 后出错，测试期内无
    可观察差异）。
- 修复 `internal/driver/dnp3` 测试夹具 `scriptConn.Write` 的竞态：`closed` 判定与
  向 `out` 通道发送原本分处两段临界区，`Close` 可在两者之间关闭通道，`-race` 下
  偶发 `send on closed channel` panic。改为同一把锁内完成判定与发送（`Close` 同锁
  串行），`-race -count=5` 复绿。仅测试夹具改动，不动驱动实现与既有断言。
- 补强 `internal/sim/facon`（永宏 FACON 内存从站）测试：覆盖率由 70.6% 提升到
  **97.4%**（仅剩 6 条结构性不可达），并用 **99 个变异体**验证测试有效性
  （**87 个变红**，12 个如实记 NOT_CAUGHT 并给出理由，0 个 COMPILE）。新增
  `server_more_test.go`（28 个用例，975 行），不改既有 `server_test.go`。测试分三层：
  真实 TCP 回环（自建 raw 客户端按 STX/ETX 切帧，含噪声前缀、粘包、超长帧断链）
  覆盖线上语义；进程内直接调用覆盖驱动永远发不出的坏帧/坏地址/坏计数；stub
  `net.Conn` 注入 `handle` 覆盖「应答写失败」「非 EOF 读错误」这两条真实 socket
  上不可确定性触发的路径。
  - **生命周期与站号**：非法站号（255 / 1000 / 负数）与监听地址不可用均在建站期
    报错；广播站号 0 合法；`Close` 之后端口不再接受连接；只有本机站号的请求被
    应答且响应回显本机站号（HEX）；一个空闲连接不会堵住 accept 循环。
  - **位区（44/45）**：按点号读写往返；计数 `00H`=256 点（读/写各一条，首尾置位
    中间全 0）；坏计数即便正文凑满 256 点也必须立即拒绝（不能被长度守卫兜底）。
  - **字区（46/47）**：`D`（1 字母+5 位）与 `RT`（2 字母+4 位）定长 6 字符地址往返，
    字高字节在前；位区加 `W` 前缀按字寻址（`WY0000`），一个字=16 个连续接点打包，
    第 n 位=点号 `addr*16+n`，字 2 从 M32 起而非 M16 起。
  - **状态与控制（40/41）**：概略状态回 `000000`；RUN/STOP 只收单个 `0`/`1`；
    未知命令回 `4` 且原样回显命令码。
  - **坏正文**：20 条坏帧/坏地址/坏计数分别回 `2`（格式）/`A`（地址）；坏 LRC
    本站回 `4`、外站静默；过短帧与非法站号文本静默。
  - **纯函数守卫**：`readBits`/`writeBits`/`wordAt`/`setWordAt`/`parseWordHead`/
    `decodeWords`/`parseStationOf`/`commandOf` 的越界、负地址、非十六进制、短帧
    入参直接构造并断言拒绝。
  - **6 条结构性不可达**：`respond` 里 `BuildErrorResponse`/`BuildResponse` 失败
    （站号已合法、读应答最长 257 字符 < 500 上限）；`execute` 里 `readBits`/
    `writeBits`/`wordAt`/`setWordAt` 失败（`execute` 已校验起点非负、计数在界内，
    这些防御分支从线上不可达）。
  - **12 个 NOT_CAUGHT 理由**：`sw-guard`/`w-guard`（未知区 Lookup 返回零值 Area，
    Kind=Bit，被下一个区种类守卫挡住，等价）；`handle-eof-log`（仅 debug 日志）；
    `handle-skip`（站号不符时写空切片是 no-op）；`resp-perr-guard`（取站号失败时
    st=0 仍不等于本机站号）；`pso-trim`（两位站号 TrimSpace 等价）；其余 6 条
    （`resp-berr-guard`/`resp-builderr-guard`/`exec-read-bits`/`exec-write-bits`/
    `exec-words-wordat`/`exec-writewords-set`）即上述结构性不可达。
- 补强 `internal/sim/mewtocol`（松下 Mewtocol 计算机链接内存从站）测试：覆盖率由
  70.0% 提升到 **98.5%**（仅剩 3 条结构性不可达），并用 **99 个变异体**验证测试
  有效性（**93 个变红**，6 个如实记 NOT_CAUGHT 并给出理由，0 个 COMPILE）。新增
  `server_more_test.go`（27 个用例，998 行），不改既有 `server_test.go`。测试分三层：
  真实 TCP 回环（自建 raw 客户端按 CR 切帧，含噪声前缀与粘包）覆盖线上语义；进程内
  直接调用覆盖驱动永远发不出的坏帧与坏宽度；stub `net.Conn` 注入 `handle` 覆盖
  「应答写失败」「非 EOF 读错误」这两条真实 socket 上不可确定性触发的路径。
  - **生命周期与站号**：非法站号（0 / 100 / 负数）、监听地址不可用均在建站期报错；
    `Close` 之后端口不再接受连接；只有本机站号的请求被应答且响应回显本机站号，
    广播 `FF` 静默；一个空闲连接不会堵住 accept 循环（串行处理会立刻挂起）。
  - **坏帧**：过短帧、站号字段非十进制、缺 CR（收帧层等 CR 而不是把它当坏帧）、
    BCC 错一律回 41H 格式错；坏帧若站号不是本机则**不回** 41H——替别的站报错
    会让总线上两个单元同时应答。
  - **数据区**：`RD/WD` 在 DT/LD/FL 上往返，验证「区码一位」与「线上低字节在前」；
    未预置地址读零；别名 `d` 落到规范键 DT。
  - **接点区**：`RCC/WCC` 一个字打包 16 个接点（写 `0500` 读回 `0500`，清位后读回
    `0100`）；`RCS/RCP/WCS/WCP` 单点与多点、跨区多点写入、T/C 十进制编号无位号。
  - **定时器/计数器值区**：`RS/WS/RK/WK` 没有区域码，SV 与 EV 两张表互不干扰。
  - **索引寄存器**：`RDIX/RDID/WDIX/WDID` 的宽度由区码固定（ID 两个字）；
    `WDID` 只带一个字、`WDIX` 带两个字都回 61H 数据错，且被拒绝的写不改内存
    （否则 I1 会留旧值而主站以为写成功）。
  - **越界与不支持命令**：一帧 26 字回 66H、恰好 24 字合法；索引区读越界与
    数据长度不符同样回 66H；未知命令回 42H。
  - **不可达（3 条，逐类理由）**：① 格式错应答的构造失败——`BuildErrorResponse`
    只可能因站号非法失败，而 `parseStationOf` 已保证站号合法；② 正常应答的构造
    失败——`BuildResponse` 只可能因站号非法或超 118 字符失败，而读应答最长
    105 字符、RCP 最多 8 个点；③ 读应答的编码失败——`readRange` 每字恒追加 2 字节。
  - **NOT_CAUGHT（6 条）**：`handle-eof-log`（只影响 debug 日志，无行为差异）、
    `ts-buf`（`mewcodec.Reader` 恒只请求 1 字节，改 `make([]byte,1)` 等价）、
    `resp-perr-guard`（取站号失败时 `st=0` 仍不等于任何合法站号，与提前返回等价）、
    `pso-trim`（2 字符站号字段上 `TrimSpace` 与不 trim 的成功/失败集合完全相同）、
    `resp-berr-guard` 与 `resp-builderr-guard`（同上面两条结构性不可达）。
- 补强 `internal/sim/keyence`（基恩士 KV 上位链路内存从站）测试：覆盖率由 68.3%
  提升到 **99.6%**（仅剩 1 条结构性不可达），并用 **104 个变异体**验证测试有效性
  （**103 个变红**，1 个如实记 NOT_CAUGHT 并给出理由，0 个 COMPILE）。新增
  `server_more_test.go`（17 个用例，794 行），不改既有 `server_test.go`。测试分三层：
  真实 TCP 回环（自建 raw 客户端按 CR/CR LF 切帧）覆盖线上语义；进程内直接调用覆盖
  驱动会提前拦掉或构造不出的分支（负地址、`Count=0`、非继电器强制）；stub `net.Conn`
  注入 `handle` 覆盖「应答写失败」这条真实 socket 上不可确定性触发的路径。
  - **生命周期**：`NewServer` 端口占用时监听错误透传、`Addr` 形如 `127.0.0.1:port`、
    `Close` 幂等（第二次返回 use-of-closed 且不 panic）。
  - **内存表**：未知区五个访问器均为 no-op/零值且**不建表**；字区 16/32 位存取
    （低字在前）；位区 `SetWord` 摊平成平面编号 `addr*16+b`、`Word` 反向组装；
    `SetBit`/`Bit` 单点；类型不匹配（32 位→继电器、位→字区、T/C→字区）一律拒绝
    且不留脏表；`SetTimerCounter` 的接点/当前值/设定值三处落盘。
  - **T/C 三值**：`RD T0` 返回 `接点,当前值,设定值`；当前值超过 16 位时高字要拼回；
    `Add .D` 只返回当前值；`RDS T0 2` 按两个 `.D` 值返回；`.` `L` 装不下
    `4294967295` 时回 E1（编码失败不当成截断值发出去）。
  - **字区读写全格式**：不带尾码按 `.U`（5 位定宽）、`.S` 带符号且正数带 `+`、
    `.H` 十六进制、`.D` 10 位、`.L` 11 位；写侧 `.S` 的 -1 落盘 FFFF、`.H` 的 `0x`
    前缀按十六进制/无前缀按十进制、`.L` 的 -1 落盘 FFFFFFFF；`RDS` 与别名 `RDE`
    （本实现只认单点）、`WRS` 逐值落盘。
  - **继电器与强制**：位格式读按「通道×100+位号」；带尾码读按「通道」取 16 位块
    （`R201.U` 与 `R200.U` 同属通道 2）；`ST`/`RS`/`STS`/`RSS` 只作用于平面编号；
    按字写继电器（一个值 = 16 个接点）与格式化读对称。
  - **错误码**：`.S` 值越界、编号越界、未知尾码、缺设备/缺值、点数上限、
    `WRS` 声明点数与值个数不符、位值非 0/1、强制目标非继电器、握手带参数、无法
    识别的区码均回 E1；`TS`/`CS` 写保护回 E4；能解析但本从站不执行的命令
    （`WRT`/`URD`/`RDC`/`BE`）回 E1；一长串错误帧后连接仍可用。
  - **收帧健壮性**：两条命令一次写入必须一问一答、一帧拆两次到达、帧首 CR/LF 噪声
    被丢弃；一直无 CR 的超长数据触发 `MaxFrame` 上限并断链，`serve` 继续接受新连接；
    两条并发连接各自独立应答（验证每条连接独立协程）。
  - **stub 注入**：`handle` 正常两帧按序写回并关连接、应答写失败立刻返回、读错误
    （非 EOF）记一条 debug 日志而正常 EOF 不记（换掉 slog 默认 handler 才能观察）；
    `tcpStream` 的写错误透传、短读报错、`Close` 关闭底层连接。
  - **1 条未覆盖语句**（不删实现、不强行凑覆盖）：`readTimerCounter` 里
    `EncodeTimerCounter` 的错误分支——当前值与设定值都是 `uint32`，格式化 `.D` 的
    合法区间恰好覆盖 `0..4294967295`，该错误在任何输入下都不会发生，属结构性不可达。
  变异体覆盖：监听错误透传、accept 循环、`Addr`/`Close`、五个访问器的区类型与越界
  守卫、位值取反、字/双字高低字与地址、平面编号步长（16 vs 100）、T/C 三处落盘与
  表初始化、`serve` 的出错处理与并发模型、`handle` 的 EOF 日志与写失败断链、
  `tcpStream` 各方法、`respond` 的各命令应答与错误码、`execute` 的分流与默认分支、
  `effectiveFormat` 三个默认值、`read` 的点数下限/位读条件/三值条件/宽窄分支/
  编码错误、`readBits` 的分隔符与平面公式、`readTimerCounter` 的取值、`wordValue`
  的负地址与位组装、`write` 的写保护与宽窄写入、`setWordValue`、`force`/`forceSeries`
  的条件/编号/循环、`ensureWord`/`ensureBit`——每个变体各自变红、还原复绿（103/104）。
  剩余 1 个 NOT_CAUGHT 即上述结构性不可达的 `rtc-encode-err`。
- 补强 `internal/sim/mqtt`（最小 MQTT 3.1.1 Broker）测试：覆盖率由 64.5% 提升到
  **97.5%**（仅剩 8 条语句：1 处 accept 竞态窗口 + 5 处写失败防御分支），并用
  **74 个变异体**验证测试有效性（**72 个变红**，2 个如实记 NOT_CAUGHT 并给出
  等价/竞态理由，0 个 COMPILE）。新增 `broker_more_test.go`（20 个用例，791 行），
  不改既有 `broker_test.go`：主路径走真实 `internal/mqtt` 客户端，错误分支用 raw
  TCP 直接组帧（复用 `mqttc` 编解码器，避免「编码错被解码错抵消」）。
  - **生命周期与运行期开关**：`New` 端口占用时监听错误透传、`Addr`/`URL`；
    `SetConnackCode` 运行中改拒绝码、`SetDropOnConnect` 接受后不发明 CONNACK 直接
    断开、`SetAckPublish(false)` 不回 PUBACK（恢复后 packet id 对上）、
    `SetRejectSubscribe` 运行中全回 0x80。
  - **retained**：`Broker.Publish` 增/改/删（同主题覆盖为一条、空载荷删除、删不存在
    主题为 no-op）、主题列表按字典序；客户端 retain 发布落账、新订阅方在 SUBACK 之后
    收到 QoS1+retain 位的补发、客户端空载荷删除清空 retained 表；raw 发一条 QoS2
    保留消息后 QoS0 保留消息，验证补发时 QoS2 被跳过、后面的仍送达。
  - **遗嘱**：异常断开（直接关 socket）代发遗嘱，进 `Wills`/`Messages`/`LastMessage`
    并投递给订阅者；正常 `DISCONNECT` 不发（`Disconnects` 计数）；retain 遗嘱留在
    `Retained` 供后续订阅方取到。
  - **CONNECT**：`ConnectInfos` 全字段（ClientID/CleanSession/KeepAlive/Username/
    HasPassword/Will）；坏 CONNECT（协议名非 MQTT）计入 `BadConnects` 且不污染
    `infos`；`Connects` 累计。
  - **raw 报文错误**：坏 SUBSCRIBE 五种（体过短/长度前缀不全/声称长度超出/缺 QoS
    字节/空过滤器）、坏 PUBLISH 三种（空主题/通配符主题/QoS1 无 packet id）、首包
    非 CONNECT；多过滤器订阅逐条授予、QoS2 降级授予 1；订阅表去重排序。
  - **投递**：多订阅者投递计数、无订阅的旁观者不计入（grantedQoS==255 哨兵）、
    QoS 钳制（QoS0 订阅者收到 QoS1 发布按 0 投递）、空主题构造不出 PUBLISH 时跳过
    该订阅者而不崩溃。
  - **TLS**：`tlscert.Generate` 自签证书 + `tls.NewListener`，TLS 客户端登录、
    发布落账、Broker 经 TLS 向订阅者投递。
  - **8 条未覆盖语句**（不删实现、不强行凑覆盖）：`acceptLoop` 在 `Accept` 返回后
    检查 `b.closed` 的窗口（与 `Close` 竞争，无法确定性复现）；`serve` 的 CONNACK/
    PUBACK/PINGRESP 写失败、`handleSubscribe` 的 SUBACK 与补发 PUBLISH 写失败共 5 处
    防御分支（对端在对应时刻已断开，真实 socket 上不可确定性触发）。
  变异体覆盖：默认 ACK 语义与 TLS 分支、Close 重入、连接登记、首包类型校验、各
  计数器、CONNECT 解析与遗嘱登记、drop/返回码/订阅 guard、坏 PUBLISH 判死、retain
  增删、ack 开关、OnMessage 回调、忽略 ping、graceful 判定、保留表覆盖/删除判据、
  遗嘱记账与 retain、订阅解析/reject/QoS2 降级/连接过滤器/订阅表/补发匹配/补发
  失败断链/SUBACK 类型、变长长度编码 0 值、订阅体各长度下限、TopicMatches 的
  #/+/精确/分段/末层长度、grantedQoS 哨兵与最小 QoS、Publish 的 retain/空载荷/返回
  值、deliverCount 的 255 哨兵/QoS 钳制/packet id/构造失败/写计数、订阅去重排序、
  保留消息排序、各 setter——每个变体各自变红、还原复绿（72/74）。剩余 2 个
  NOT_CAUGHT：`accept-closed`（`Accept` 返回到加锁之间的 `closed` 窗口，与并发
  `Close` 竞争，无法确定性构造）；`tm-exact`（`filter == topic` 快路径对合法 MQTT
  主题与分段比较等价——主题不允许含 `+`/`#`，故任何合法输入下两条路径结果相同）。
- 补强 `internal/sim/enip`（EtherNet/IP CIP 显式报文内存从站）测试：覆盖率由
  56.2% 提升到 **99.5%**（仅剩 2 条结构性不可达），并用 **96 个变异体**验证测试
  有效性（**93 个变红**，3 个如实记 NOT_CAUGHT 并给出等价理由，0 个 COMPILE）。
  新增 `server_more_test.go`（13 个用例，667 行），不改既有 `server_test.go`：
  - **配置与生命周期**：默认地址 `NewServer("")`、端口冲突时监听错误透传、
    `SetFragmentSize` 非法值钳到 1、`Tag` 未知标签、`SetString` 容量/越界报错、
    `Close` 幂等（通道关闭不 panic，底层监听第二次关闭返回 use-of-closed）、
    `SetTag` 拷贝入参与 `Tag` 返回副本（外部改写不穿透内部状态）。
  - **后台 tick**：counter 每秒自增；删点后 tick 不空指针。
  - **Write Tag（0x0C）错误分支**：非符号路径、头不足、零元素、未知标签、
    STRING 数据不足（0x13）。
  - **分片读（0x52）**：整段、恰好等于帧长不误判、调小帧后首片 0x06/末片 0x00、
    短数据、零元素、未知、超元素、STRING count≠1、偏移越界、非符号路径、零宽类型。
  - **分片写（0x53）**：一次写满、两片写（0x06→0x00）、STRING 写、短数据、
    零元素、空负载、未知、类型不符、STRING count≠1、超元素、偏移越界、非符号路径。
  - **Class 3 连接**：Forward Open（OT/TO=0 由从站分配、OT 非 0 保留、TO=0xFFFFFFFF
    分配、Large Forward Open）、已连接通道读标签、未知/已关闭连接回 CIP 0x07
    （含服务码不可解析时）、Forward Close 按序列号释放、短 Open/Close 回 0x03。
  - **封装层错误**：注册体不足 4 字节（0x69）、未注册会话发 UnitData（0x64）、
    坏 CPF 体（0x03，RRData/UnitData 各一）、CIP 请求截断（dispatch 0x03）、
    单条应答超过封装上限时 RRData/UnitData 都回 0x03、Multiple 的条目表校验
    （短/零条/超 32/表截断/偏移越 table/非单调）、`mustPacket`/`mustReply` 在
    超长/奇对齐时返回 nil。
  - **结构性不可达 2 条**：`handle` 的 `ParseHeader` 错误分支（`io.ReadFull`
    恰好读满 24 字节，`ParseHeader` 只在 <24 时报错，永不触发）；`multiple` 的
    `end < start || end > len`（偏移已校验落在 [tableEnd, len] 且非递减，
    `end` 只可能是下一个偏移或 len，恒满足 start ≤ end ≤ len）。
  变异体覆盖：默认地址/开关/帧长/默认标签、tick 条件与自增、SetTag 校验与名字
  归一化、Tag/SetString 拷贝与错误、handle 的 continue 与写、respond 的会话校验/
  版本/注册/注销/未知连接/错误码、dispatch 的服务映射与多服务开关、readTag/
  readFrag/writeFrag/writeTag 的路径/长度/元素数/类型/偏移/分片状态、ForwardOpen
  的 ID 分配与 links 落表、ForwardClose 的序列号与删除、Multiple 的条数/表/偏移/
  汇总偏移——每个变体各自变红、还原复绿（93/96）。剩余 3 个 NOT_CAUGHT 是等价
  变异：`st-size`/`rt-size`/`rf-size` 把 `size <= 0` 改成 `size < 0`，而
  `TypeSize` 对不支持类型返回 -1（从不为 0），两种条件在任何输入下结果相同。
- 补强 `internal/sim/dnp3`（IEEE 1815 内存从站）测试：覆盖率由 34.7% 提升到
  **96.0%**（453 语句仅剩 18 条结构性不可达），并用 **159 个变异体**验证测试
  有效性（**159 个全部变红**，0 个 NOT_CAUGHT、0 个 COMPILE）。新增
  `server_more_test.go`（24 个用例，1520 行），不改既有 `server_test.go`：
  - **内存从站纯函数**：生命周期与访问器（`Addr`/`Stats`/`BadFrames`/`SetIIN`/
    `SetAutoChange`）、`Close` 幂等并拆掉在连、`SetValue` 全区域值类型矩阵（未知区
    区分「未配置」与「不在 switch」两段错误）、`SetFlags`、`SetPoint` 建区、`Value`/
    `Points` 排序与拷贝、事件队列 8192 上限、`takeEvents` 的 inflight 重发与按类
    消费、`AppConfirm` 清空、数值转换（uint32/uint16/int/int64/float32/float64 的
    负数拒绝与越界）。
  - **静态编码** `encodeArea`：空区、中间空洞按 0 且不把后面值前挤、索引 300 切
    16 位限定词（stop 与 0..300 逐点）、索引 0x10000 超限整段丢弃、七类区域的组与
    变体逐一对齐（错一个变体后面的对象全读歪）、存储 flags 残留状态位必须按当前值
    重算（二进制状态位、双点位 6-7）。
  - **事件编码** `encodeEvents`：全区域分组、按 index 排序、255 截断、AO 组跳过、
    二进制与双点事件带 48 位时标而计数器与模拟量不带。
  - **链路层真实回环**（自建 `wireClient`：真实 `net.Dial` + 真实 codec 组帧、
    `Decoder`/`Reassembler` 收包、回 ACK）：复位/探活回二级 ACK 且地址反置、链路
    状态、未知帧、二级帧忽略、坏帧计数与恢复（坏帧与紧跟的好帧同一次写入，坏帧后
    仍继续消费同段好帧）、复位清传输层重组器（半条多帧报文不得跨复位拼合）。
  - **应用层真实回环**：类 0/1/2/3 读与 CON/IIN 注入/响应序号回带、Enable/Disable/
    Select/Operate/未知功能码、坏请求头 ParamError、空应用负载、传输乱序丢弃、
    多 transport 分片的大响应、DirectOperate（CROB 全控制码/NUL/缺索引/非法码，
    模拟量 4 变体/缺索引/非命令组/回显状态覆盖）、后台 tick 自动变化与停摆/删点、
    裸 `NewServer` 默认开着自动变化。
  - **结构性不可达 18 条**（不删实现、不强行凑覆盖，逐类记理由）：`encodeArea`
    位图变体 1 分支 770-788（12 条）——三个位量区恒用变体 2 并提前 return，v==1
    位图分支永不执行；`encodeEvents` 头编码错误 849-850（1 条）——列表截断到
    ≤255，`QualIndex8` 恒合法；`handleDirectOperate` 的 5 条防御分支
    （881-882/886-887/898-899/902-904/907-908）——`ParseObjects` 只会产出 CROB/
    float64/int64 且变体恒在 1..4。
  变异体覆盖：构造默认值、关闭与连接清理、统计字段串位、`SetValue` 变化判定与
  未知区文案、`pushEventLocked` 的类压制与状态位重算/双点位位移、事件上限差一、
  tick 条件取反与不翻转、链路握手功能码分流与 PRM/DIR、坏帧 `continue` 改 `break`、
  重组器复位清空、应用功能码分流与统计、`respond` 的 IIN/序号回带、`buildRead`
  类号偏移与直接组、`takeEvents` inflight 与队列消费、`encodeArea` 每区组/变体/
  限定词与值语义、`encodeEvents` 排序/截断/时标、DirectOperate 回显与状态、
  applyCROB/applyAnalog 控制码与事件、数值/浮点转换分支、`Value`/`Points`/缺省守卫
  ——每个变体各自变红、还原复绿（159/159）。
- 补强 `internal/driver/dnp3`（IEEE 1815 主站）测试：覆盖率由 75.9% 提升到
  **98.6%**（590 语句仅剩 8 条不可达/防御性语句），并用 **320 个变异体**验证测试
  有效性（**302 个变红** =「测试真的抓住」，18 个如实记 NOT_CAUGHT 并逐条给出
  等价/不可达理由，0 个 COMPILE）。新增 `driver_more_test.go`（70 个用例，2841 行）：
  - **脚本链路与脚本从站**：`scriptConn` 实现 `net.Conn`（读/写错误、关闭计次、字节
    按块推进，`Read` 逐块返回以便构造「同一段里先坏后好」），`station` 用真实
    `codec/dnp3` 收/组帧，可按脚本回 NACK / 不支持 / 静默 / 错应用序号 / 只回链路
    ACK / 不回用户数据 ACK / 复位 ACK 延迟，并记录「主站到底发了什么」：链路功能码
    序列、transport 序号、应用序号、确认序号、最近一次 DirectOperate 对象区。
  - **元数据与配置**：`Meta` 全字段（能力矩阵、枚举、必填、默认值、Scope），
    `AreaNames`/`normalizeArea`（大小写/空白/别名）、`checkLinkAddr` 边界、
    `durationLabel`（默认值、前后空白、不可解析与「非正值」分开报错、0s 拒绝）、
    `buildPlans`（非寄存器寻址、未知区域且点名允许取值、24 位上限，以及
    `0xFFFF/0x10000/0xFFFFFF` 全部接受、同一对象多类型共享 `byKey`）、`checkDataType`。
  - **Open**：地址缺端口补 20000、非 tcp、空地址、非法 unitId/masterAddress、
    主站与从站地址相同、默认 `masterAddress` 与 `" 7 "` 去空白、点表错误在拨号前
    以 `ErrAddress` 失败、`TimeoutOrDefault` 透传、`eventPoll/integrityPoll` 下限与
    相对大小、拨号失败（文案由本层写出目的地址，用 `*driver.OpError.Msg` 钉住）、
    握手矩阵（ACK / NACK / 不支持 / 静默 / 陈旧 ACK 必须被排空）、
    **复位 ACK 延迟 300ms 仍能建链**（握手预算是单步超时的数倍）、
    Enable Unsolicited 被拒/失败只告警、建链失败必须关掉本次拨出的套接字。
  - **Read / 点位表**：未配置点（`ErrAddress` + `not configured`）、从未收到
    （点名 `area[index]` + class 0 提示）、坏质量点、已关闭与链路错误两种降级
    （值保留、质量改 stale、错误可重试并说明「链路已断」）、取消的 context、
    `degradeSamples` 只覆盖无错误样本。
  - **值转换与品质**：`convertObject` 全矩阵（bool/uint64/int64/float64/CROB ×
    bool/数值/字符串，双点量「分/合/中间态」，双点**事件组** 4 与静态组 2 同规则，
    未知线上值类型判 bad）、`qualityOf`（无品质位为 good 的协议依据、ONLINE/
    COMM_LOST/RESTART/强置/Chatter/RefErr、二进制与双点量状态位不当品质）、
    `worse` 全序、`boolOf`/`numericOf`、`analogFitsWire` 四变体边界、`iinError`、
    `commandEchoError`（CROB 状态内嵌、组 41 的 CommandStatus、缺回显/畸形回显/
    拒绝且点名索引与状态码）。
  - **报文层不变量**：主站每条用户数据都是「确认用户数据」帧（不是无确认数据），
    transport 序号逐条递增并 6 位回绕，应用序号 1..12 逐条递增（16 进制回绕），
    CON 响应的确认必须回同一序号；一段字节里坏 CRC 帧之后的好帧必须被继续消费
    （且坏帧计数正好 1）；跨 transport 分片的正常响应不得留下坏帧计数；
    `Observed()` 保留线上真实组号/变体并排序，`Dropped()`/`IIN()` 初值与更新。
  - **Write**：只读区（点名可写区）、非寄存器寻址、未知区域、binary/analog 值类型
    错误、模拟量四个变体与线格式（用 `ParseObjects` 断言发出去的 variation 与点位
    类型一致）、成功落表（下一次 Read 不能读到旧值）与 `QualityGood`、越界值拒绝、
    CROB/模拟量被拒（点名索引与状态码）、request 失败（超时/断连/写失败/无链路）
    的分类与 `WriteResult{OK:false, Err}` 保留真实原因、`writeFailed` 的 quality 映射。
  - **链路层**：`waitAck` 的 ACK/LINK_STATUS/NACK/不支持/意外功能码/3s 预算/
    context/关闭，复位与探活必须点名操作（`reset-link`/`test-link`）并在等待前
    排空陈旧 ACK，`checkLink` 三态与可重试性，`setLink` 关闭旧链路并清 `linkErr`，
    `failOn` 只对当前链路生效，`readLoop` 的二级帧/主动帧/坏帧/panic 收敛，
    `request` 的序号配对与错误分类、`deliver` 的满通道丢弃、断链退避
    （首次 ~200ms、失败后翻倍）与恢复后重新建链、`Close` 幂等且关闭底层 socket、
    `Probe` 复用握手路径。
  变异体覆盖：配置解析与文案、24 位索引阈值与 `byKey` 追加、转换分支的 +/-1 与
  布尔取反、品质位掩码与态势位、模拟量变体映射与范围、CROB 控制码、序号掩码与
  transport/应用序号递增、坏帧计数与 `continue`、request 的 seq 过滤与错误类别、
  waitAck 的功能码分流与文案、复位/探活操作名与排空、退避基数与倍增、Read 的
  closed/linkErr 文案与可重试性、Write 的落表与结果字段、`Close` 的 socket 释放、
  握手预算 `3*timeout`——每个变体各自变红、还原复绿。
  剩余 18 个 NOT_CAUGHT 逐条理由：
  - **等价（常量同值）**：`open-eventpoll`（`defaultEventPoll` 就是 `time.Second`）、
    `open-integrity`（`defaultIntegrityPol` 就是 `5*time.Minute`）。
  - **等价（冗余守卫/双重过滤）**：`open-connect-close`（`connect` 的每条可达失败
    路径都已自行关 socket，Open 的 Close 幂等冗余）、`deliver-seq`（`request` 接收侧
    再按序号过滤，投递侧判据只决定「错误序号是否进通道」）、`failon-guard`
    （`Close` 已把 `link` 置 nil，`c.link == nc` 恒假）、`isClosed`（两个调用点后面
    的 `failOn` 另有 `link==nc && !closed` 双重守卫）、`drainacks`（通道容量为 1，
    「只排一次」与「排空」等价）、`poll-ctx`/`intpoll-ctx`（外层 ctx 只包一次
    `request`，其内部 `c.timeout` 定时器先到）、`quality-binary-mask`
    （`FlagState` 不在品质判据里，置位/清位对结果恒等）、`boolof-fail`
    （`ok=false` 时第一位被调用方丢弃）、`fits-v3-inf`/`fits-v3-nan`（±Inf/NaN 与
    `MaxFloat32` 比较恒 false，去掉显式判据结果不变）。
  - **不可达**：`apply-skip-area`（`areaOfGroup` 覆盖 `ParseObjects` 会产出的全部
    组；组 50/51/52 不产生对象，未知组在解析阶段已报错）、`intpoll-classes`
    （`ClassObjects(0)` 常量合法）、`writefailed-default-q`（`request` 只返回
    Timeout/Disconnected，default 分支是将来新增错误类别的兜底）。
  - **时序不可稳定构造**：`open-linkack-cap`（容量 1→0 的差别只在「二级帧恰好落在
    `writeCtrl` 返回与 `waitAck` select 之间」的微秒窗口；发送端是 `select/default`
    不会阻塞，需注入钩子才能稳定命中）。
  - **冗余存储**：`apply-cache-group`（`cachedValue.group/variation` 目前只写不读，
    没有访问器或诊断输出消费该字段；若将来诊断页读取它，应补一条真正的用例）。
  不可达语句 8 条：`connect` 两处 `ClassObjects` 错误返回（字面量 0/1/2/3 合法）、
  `request` 的错序号 `continue`（`deliver` 已按 `pendingSeq` 过滤）、
  `integrityPollNow` 的 `ClassObjects(0)` 错误、`writeOne` 的 `CROBObjects`/
  `AnalogOutputObjects` 错误（索引限定词与 count=1 恒合法）、`commandEchoError` 的
  CROB 类型断言 `!ok` 与组 41 `!HasCmdStatus`（`ParseObjects` 对这两组恒置对应字段，
  构造不出来）。如实记录、不强行凑覆盖。
- 补强 `internal/driver/iec101`（FT1.2 串行主站）测试：覆盖率由 73.0% 提升到
  **99.8%**（457 语句仅剩 1 条不可达语句），并用 **242 个变异体**验证测试有效性
  （**241 个变红** =「测试真的抓住」，1 个如实记 NOT_CAUGHT = 等价变异体，
  0 个 COMPILE）。新增 `driver_more_test.go`（77 个用例）：`scriptLink` 实现
  `link.Link`（可注入写/读/设截止时间失败，记录排空次数与每次截止时间，并在
  「写完一帧」的时刻回调注入应答），`fakeStation` 用真实 `codec/iec101` +
  `codec/iec60870` 组帧，按功能码分别回固定帧/可变帧，带 12 个故障开关
  （否定确认、静默、丢弃某一级、访问需求位常置、不补终止报文、只回链路确认、
  前 N 帧不确认等）；与真实从站的区别只在「谁决定回什么」。**并修复了一个真实
  缺陷**（链路状态请求漏认固定帧否定确认，见 `### Fixed`），由
  `TestRequestLinkStatusFixedNackIsBusy` 钉住。

  - **元数据与标签**：`Meta` 全字段（能力矩阵里订阅/浏览/发现/位访问/结构体全部
    `CapUnsupported`、`address.kind` 枚举**只有** `register`、`address.area` 与
    `iec60870.Areas()` 同源、`dataType` 九项、每个配置字段的 Scope/Default/
    Placeholder）；链路地址三种宽度（0/1/2 字节）与互斥规则（宽度 0 时地址必须为
    0、1 字节时上限 `0xFF`）、公共地址 1 字节上限、`ioaSize` 决定 IOA 上限；
    `interrogate` 的 duration 解析与负值、`class2` 的多种真假写法（大小写与前后
    空白）；`labelInt`/`parseBool` 的错误都点名到具体字段，且 `parseBool` 自己
    负责去空白与大小写（不依赖调用方）。
  - **建链与复位矩阵**：串口配置错判 `ErrUnsupported`（配置问题，不重试）、无启用
    点位、UDP 等不支持的传输被拒；复位成功 / 单字节 `A2` 否定 / 固定帧 `FC=1`
    否定 / 静默超时 / 外来帧耗尽上限；复位失败时 `Open` 必须关闭半成品链路（串口
    fd 不泄漏）；链路状态探活失败不挡建链，但要在 Debug 日志留痕；`Open` 期 FCB
    归零（第一帧用户数据才从 1 开始）。
  - **帧收发原语**：固定帧与用户帧的 PRM/FCV/FCB（每帧翻转、**重传复用同一份
    字节**——用「两次写出的帧完全相同」钉住「一条命令只执行一次」）；截止时间取
    ctx / 设备超时中更早者；写失败、读失败、ctx 先到期、超时、地址不符的错误分类
    与可重试性；外来帧上限 32（用字面量断言，避免「改小上限时断言跟着缩水」）；
    帧计数只统计成功写出的帧，且收发方向不许对调。
  - **总召唤与轮询**：三种终止形态（类型 100/101 的激活终止、类型 70 的初始化
    结束）都能收手，**激活确认不是结束**；总召唤后立刻把数据取回来，而不是只发一
    条命令；电能量召唤独立发起，同样受终止 / 空应答 / 上限约束；访问需求位常置时
    两段各停在上限 512（字面量）；`interrogate=0` 是「只召唤一次」，建链后第一次
    仍然必须召唤；总召唤命令发不出去时立刻失败，不被后续成功的电能量召唤掩盖；
    第 1 级空应答立刻收手（断言只请求两次，不靠上限兜底）。
  - **读/写语义**：`Read` 先排空再轮询，轮询失败仍返回已缓存样本；第 1 级超时
    不能被第 2 级的成功掩盖；未监控 IOA 与「只用于控制方向」的 IOA 给出不同提示；
    坏质量原样上送。`Write` 逐条串行：不可编码的命令在触网前失败（不排空、不发
    帧）、每条结果独立保留且只记第一个错误、链路复位失败归到 write、应用层否定
    确认按传送原因分成地址/协议/权限三类且拒绝的命令不写缓存、成功写只补「没有
    或更旧」的缓存、确认落在第 2 级也能配对、超时错误点名 IOA。
  - **缓存与诊断**：旁路表上限 4096（字面量）、已知 IOA 持续刷新不触发丢弃、
    点位 ID 排序稳定、`Dropped`/`BadFrames`/`Frames` 计数、`Observed` 按 IOA
    排序；不可解析 ASDU、公共地址不符、无关类型、类型不匹配（保留旧值）各走各的
    分支。
  - 1 个 NOT_CAUGHT 核实为等价变异体，不作「捕捉」记录：`istimeout-nil`
    （删掉 `err == nil` 早退后，`errors.As(nil, …)` 与 `errors.Is(nil, …)` 仍返回
    false，结果不变）。那条不可达语句是 `parseOptions` 里的 `profile.Validate()`：
    `labelInt` 已把 `orgSize`/`caSize`/`ioaSize` 限死在 0..1 / 1..2 / 1..3，四个
    字段不可能越界。

- 补强 `internal/driver/knx`（KNXnet/IP 隧道主站）测试：覆盖率由 70.8% 提升到
  **99.4%**（527 语句仅剩 3 条不可达语句），并用 **245 个变异体**验证测试有效性
  （235 个变红 =「测试真的抓住」，10 个如实记 NOT_CAUGHT = 等价/不可达/死存储，
  0 个 COMPILE）。新增 `driver_more_test.go`：`scriptLink` 实现
  `transport.Datagram`（可注入读/写/`SetDeadline` 失败，按调用序号生效，并支持在
  读空、读到帧、写完帧的时刻执行回调；`noLocalLink` 覆盖「链路报不出本端地址」的
  退回分支），`simpleGateway` 用真实 codec 回 CONNECT/ACK/GroupValueResponse/
  CONNECTIONSTATE/DISCONNECT，字节格式与真实网关没有差别，区别只在「谁决定回
  什么」；`tunnelConn` + `prime` 直接置成「隧道已建立」，免去每个用例重跑握手。

  - **配置与点表**：元数据全字段（能力矩阵里除读写外全部 `CapUnsupported`、
    `address.dpt` 必填、`dataType` 九项枚举、配置字段的 Scope/Default/
    Placeholder）；settings 默认值（60s / 1s / 2 次）与每个边界（心跳 1s..60s、
    ACK 100ms..10s、重传 0..5，端点含）；解析失败保留原始原因（`invalid
    duration` / `individual address`）；配置错在 Open 报 `ErrUnsupported`；
    Open 保留 `device.timeout`、点位计划与 `byID` 索引（Read 依赖它把只给 ID
    的引用落到组地址上）。`buildPlans` 跳过禁用点、保留全部启用点、拒绝重复 ID
    且错误里点名「先出现的那个地址」。
  - **建链矩阵**：CONNECT 写失败 / 设截止时间失败 / 无应答 / 坏响应 / 清截止时间
    失败；建链前收到隧道报文与别人的服务（只丢弃、不 ACK，断言链路层没有写出
    ACK）；route-back 与「分离数据端点」（后者只记日志、不换路由，并断言
    route-back 不会被误报成分离端点）；非重试状态码必须回 DISCONNECT 并释放
    通道号；可重试状态码（槽位满/地址耗尽）判成断链且可重试。
  - **心跳/断链**：CONNECTIONSTATE 未到期不发、成功后推进 `lastActivity`
    （否则每个事务都多发一轮心跳）；被拒（协议错、不重试）与通道回收（断链、
    重建）分流；心跳等待期间的四类入站帧（隧道报文要 ACK、网关发 DISCONNECT
    要应答并断链、网关反过来问状态要回响应、其余服务跳过）；DISCONNECT 在写
    失败/设截止时间失败时短路（不再设截止时间、不再读）、收到响应即停（按登记
    的读次数断言）；`dropTunnel` 复位 connected/channel/seq/inbox。
  - **事务原语**：`sendLast` 的截止时间取 ctx / 设备预算 / 重传窗口三者最小；
    写确认窗口取 `confirmWindow` 与 `ackTimeout` 的较小者——用「发送前一刻」与
    链路记录的 deadline 做差断言，避免「等待本身让剩余时间归零」造成的假绿；
    每个事务开始清空 inbox（上一轮残留的 GroupValueResponse 不能把这一轮读成
    成功）；inbox 上限 64（灌 65 条只收 64）。
  - **ACK 与等待**：重传同一序号、重传次数边界、非超时读错不重试且保留原始
    原因（`udp read failed`）、坏 ACK 丢弃后继续、通道号不符（即使序号相同）
    不算应答、序号错乱可重试且必须重建隧道；`awaitValue` 先消化 inbox、wait
    报错时保留此前已接受的帧、四类入站帧，以及入站 ACK 写失败在 checkState /
    disconnect / awaitACK / awaitValue 四处都必须把 `udp write failed` 传出去。
  - **Read/Write 语义**：事务间 ctx 取消用 `countingCtx`（第 N 次 `Err()` 返回
    取消）精确覆盖，不引入计时 flaky；ensure 失败把剩余点全部标坏并保持 `dial`
    操作名；链路级失败（ACK 报通道不符）短路剩余点，按链路层看到的
    TUNNELLING_REQUEST 数断言「只发了第一个点」；写超时/断链都短路；`Read` 只
    接受「本组地址 + GroupValueResponse」（别的组地址、物理寻址、同总线的读/写
    都不算，且用不同的值区分「被误接受」）；线宽不符（1 字节喂给 2 字节 DPT）
    与保留值 0x7FFF 都判地址错；读超时的错误必须指到组地址
    （`no GroupValueResponse`），协议层拒绝的样本质量是 `Bad`。
  - 10 个 NOT_CAUGHT 全部核实为等价/不可达，不作「捕捉」记录：
    `ensure-heartbeat`（`>=` 与 `>` 在真实时钟下取不到等值）、
    `ensure-heartbeat-force`（调用点已保证到期，`force` 参数冗余）、
    `connect-tunnel-case`（`case` 改到别的服务后两条分支都 `continue`）、
    `status-connected`（随后 `disconnect` 立刻复位，最终状态相同）、
    `disconnect-inbound-guard`（ACK 写失败时 `writeFrame` 已 `dropLink`，
    循环里的下一次 `readFrame` 在 nil 链路上提前返回，不会产生额外线路流量）、
    `read-firsterr`（该赋值是死存储，随后直接 `return out, err`）、
    `readone-build` / `writeone-build`（常量消息码 + ≤4 字节载荷恒不报错，
    即覆盖率里那 3 条不可达）、`istimeout-deadline` / `istimeout-as`
    （`os.ErrDeadlineExceeded` 自身实现 `net.Error`，四个判据在本调用点等价）。
（IEC 61850 MMS 主站）测试：覆盖率由 63.7% 提升到
  **97.5%**（436 语句仅剩 11 条不可达/防御性语句），并用 **175 个变异体**验证测试有效性
  （174 个变红 =「测试真的抓住」，1 个如实记 NOT_CAUGHT，0 个 COMPILE）。新增
  `driver_more_test.go`：一条同步脚本链路（`iedLink` 实现 `transport.Stream` +
  `DeadlineSetter`）+ 用真实 codec 分层组装 CC/AC/AARE/MMS 应答的 `fakeIED`，可注入
  噪声帧、DR、拒绝结果、丢弃应答与各类写/读/截止时间失败；与真实 TCP 的区别只在
  「谁产生字节」，帧格式、invokeID 配对与封套层级全部走真实 codec。**并修复了一个真实
  缺陷**（COTP DR 判据收到整帧恒假，见 `### Fixed`），由 `TestAssociateDisconnectFrames` /
  `TestRoundTripDisconnectFrame` 钉住。

  - **配置与点表**：`timeout`/`defaultFC`/`probeObject` 标签的每个拒绝出口（非功能约束、
    非法 duration、低于 200ms、高于 30s、超过 `device.timeout`）；`Open` 保留解析后的
    超时（`conn.timeout`）；禁用点位不进计划；重复 ID；`selector`/`index`/`length`/
    `dataType` 逐项拒绝，`Index` 用 `>0` 判定（缺省 0 合法）；FC 缺省补齐且引用里显式
    的 FC 优先；按配置点表读时直接用 Open 期解析好的 `byID` 计划（否则对象引用会退化成
    `"$"`）。
  - **四段握手的异常矩阵**：CC 之前的噪声帧、关联等待期的 CC（都必须计数后继续等）、
    坏 TPKT 头（只丢这一读）、COTP DR（握手两段各一次）、CR/CN 写失败、两段设截止时间
    失败、ctx 在 CC 前/AC 前取消、读失败丢链路、AARE 永久/临时拒绝（保留 codec 的
    `association response:` 前缀与「temporary/permanent rejection」原因）。
  - **`roundTrip` 配对规则**：请求无 invokeID、发送失败、设截止时间失败、ctx 取消、
    事务中收到 DR、迟到响应按 invokeID 丢弃（不能把上一次应答记到本次点上）、坏封套
    逐条丢弃（非 DT 帧、表示层不可解、confirmed PDU 首元素不是 INTEGER）、对端 release
    必须单独分类成断链并清 `associated`、读错误丢链路。
  - **`Read` 逐项语义**：非法引用只标坏自己（有成功点则 `Read` 返回 nil）、全部坏点时
    返回第一个错误、ctx 在上一事务完成后取消时剩余点位**显式标坏且不再触网**、链路级
    失败短路剩余点位（用「永不应答」链路断言只发一次请求）、9 种 MMS 数据访问错误码的
    分类与可重试性（地址/权限/临时协议错）、结构/数组整体读提示取叶子、空结果列表在
    codec 层即被拒（驱动的 `len(resp.Results)==0` 是兜底死代码）。
  - **`Write` 逐项语义**：非法点、关联失败、值不可编码、写超时必须提示「IED 可能未落盘」、
    链路失败、响应不可解析、空结果、可重试错误短路剩余请求并逐项显式标记、数据访问
    错误分类；数值写经 `toCodecValue` 折进 codec 的 `Num`（链路层断言对端存下 42 而不是 0）。
  - **模型浏览**：分页游标必须取上一页最后一项，`objectClass`/`domain`/`ContinueAfter`
    在链路层逐字段断言（sim 对 class 宽容、真实 IED 不宽容）；「还有下一页」却回空页
    时就地收尾；永远说「还有」且游标不前进的对端被 256 页上限拦住；解析失败归协议错；
    包级 `Browse` 独立建链、用完即关（读计数 0、关联次数 ≥1），Open 失败原样透传。
  - **关闭与辅助**：`Close` 幂等且释放关联（重复关闭不再碰链路）；关闭后 `Read`/`Write`/
    `Probe`/`Browse` 报断链并钉住 `Op` 标签（去掉入口守卫会退化成 `ensure` 的 `op=open`）；
    `deadline` 取 ctx 与设备超时的更早者、非 `DeadlineSetter` 链路静默跳过、`dropLink`
    幂等（清关联 + 关链路）、`isTimeout` 的 `errors.Is` 与 `Timeout()` 两条路径、`qualityFor`
    四类映射、`errSample`/`writeFail`、`toModelValue` 六类、`hostPort`（省略端口/IPv6/
    纯空白）。
  - **诚实边界**：11 条未覆盖语句均为不可达/防御性——包级 `Browse` 的 `!ok` 类型断言、
    驱动侧 `BuildConnectPDU`/`BuildReleasePDU`/`WrapData`/`BuildReadRequest`/
    `BuildWriteRequest` 的错误分支（codec 在这些入参下恒不返回错误）、`awaitAssociation`
    里 `aare.Result != Accepted` 的兜底（`ParseConnectResponse` 已先报错，仅当 codec 改为
    返回被拒但不报错时才走到）、`readObject` 的 `len(resp.Results)==0`（`ParseReadResponse`
    已判空）。唯一的变异体 NOT_CAUGHT 是 `defaultTimeout = 3s` 改成 4s：`parseSettings` 的
    `else if` 分支恒被 `device.TimeoutOrDefault()`（最小 3s）覆盖，常量对行为等价，故如实
    记为未捕捉而不是硬造一个依赖该常量的测试。
- 补强 `internal/driver/mewtocol`（松下 FP 系列 Mewtocol 计算机链接）测试：覆盖率由 60.7% 提升到
  **97.9%**（435 语句仅剩 9 条不可达），并用 **164 个变异体**验证测试有效性（150 个变红 =
  等价于「测试真的抓住」，14 个如实记 NOT_CAUGHT，0 个 COMPILE）。新增 `driver_more_test.go`：

  - **承载矩阵**：真 TCP 回环（内置 `internal/sim/mewtocol` 从站）覆盖 `RD` 读字区、`WD` 写字区、
    索引区 `IX/IY/ID` 宽度、`RCC/WCC` 接点区按字读写、`RS/WS/RK/WK` 定时器/计数器值与经过值；
    串口承载用 `net.Pipe` + 测试内以 codec 手搭的极简从站（sim 无 `ServeStream`），断言
    `NewWithSerial` 注入的 opener 被调用一次，且分帧/校验/BCC 与 TCP 路径完全一致。
  - **T/C 接点必须按点读**：`RCS` 单点、`RCP` 8 点分组；带位号的 T/C 点位报地址错且**不被塞进
    contacts**（`pointIdx` 映射），因此坏点不会把邻点的值挤位；整组全坏时一帧都不发。
  - **点位级失败不拖垮整轮**：一个点位解码失败（bool 缺位号、BCD 非法）只标坏它自己，同 span 其它
    点位仍上报好值且 `Read` 返回 `nil`；全员失败时 `Read` 必须返回**第一个**点位错误
    （`PartialReadError(0, first)`），否则采集层会把「点表全错」当成设备安静。
  - **`Read` 骨架**：空 spans/空 span/关闭/取消（剩余点位显式标坏且不触网）、区名未知、span 混区、
    负地址、`max<min`、多帧切分（24 字）后**先拼接再统一解码**、`attempted` 区分「没发」与「读失败」、
    链路级失败短路剩余帧与剩余 span（用「永不应答」链路断言线上只出现一帧）。
  - **`Write` 骨架**：关闭/取消（逐项显式失败）、字区 bool 写拒绝（`ErrUnsupported`，不做
    「读字改位再写回」的非原子写）、T/C 带位号拒绝、接点单点写（`WCS`）、索引区宽度必须正好
    1/2 字、越 MaxWords、字符串不支持、越界/带小数在**主站侧**拒绝且零帧上线、批量写逐项返回
    成功（不因同批另一条失败而回填错误）。
  - **`exchange` 全部异常出口**：`gap` 取消、ctx 截止时间优先于设备超时（`deadline()` 取设备
    超时、缺省 3s 兜底）、写失败、读超时 vs 断连、`ParseResponse` 坏符号（保留原文，不被后续
    站号校验覆盖）、`ChecksumError`（可重试且错误链保留）、站号不符（「另一台 PLC 同站号」）、
    广播收到应答、回显不符、异常应答分类；`checkEcho` 短帧/无回显码放行。
  - **错误分类与质量码**：`63H`（运行模式不允许）→ 权限且不可重试（由 `ErrorCode.Retryable()`
    派生）、`62H` → 协议不可重试、`65H` → 权限、`60/61/66/67H` → 地址；`qualityOf` 的
    `Timeout/Disconnected/Permission/Unsupported` 映射与 `isTimeout` 的 `Timeout()` 接口、
    措辞兜底两条路径分别钉住（用「自称超时但文案无 timeout」的自定义错误区分二者）。
  - **诚实边界（变异体 NOT_CAUGHT 的 14 个）**：其中 5 个正是未覆盖的不可达语句——`Probe` 的
    `Lookup("dt")` 失败、`countGood` 的「坏质量但无错误」合成分支、`readSpan` 的 `max<min`、
    `reqWords`/`pointWords` 的 `return 1` 兜底（`Registers()` 恒 ≥1）、`spanWordRange` 的
    `min<0` 兜底、`writeWords` 的 `words<=0`、`readTimerContacts` 的 `k>=len(vals)`；另外 9 个是
    **等价变异体**：空 spans 早返回与空循环返回同为 `(nil,nil)`、`goodSamples==0` 分支因
    `markFailed` 必设 `firstSampleErr` 而不可达、样本质量码与 `Err` 判定一致、`if !attempted[f]`
    的 body 与 `frameErr` 同源、`RCP` 单点与 `RCS` 对从站等价、空 contacts 被 codec 同样拒绝、
    `EchoCode(cmd)` 对已是 2 字符的 `cmd` 是恒等变换、`context.DeadlineExceeded` 自带
    `Timeout()` 让 `errors.Is` 分支与其后 `errors.As` 同结论。**不为凑数写多余测试，也不谎称捕捉。**
- 补强 `internal/driver/dlt645`（多功能电能表 DL/T 645-2007）测试：覆盖率由 75.1% 提升到 **96.3%**
  （430 语句仅剩 16 条不可达语句）。新增 `driver_more_test.go`，补齐此前只经 TCP 回环覆盖
  「读一个 DI」的空缺：

  - `Meta`：断言主站+从站角色、serial+tcp 双承载，且 `MultiRead` 必须为 unsupported——DI 型
    寻址一次只能要一个数据标识，声明可合批会让调度器拼出一帧只含首个 DI 的请求。
  - 串口承载：`NewWithSerial` 注入 `net.Pipe` 上的 `pipeStream`，把内置从站用 `ServeStream`
    接到对端，与真实串口/串口服务器透传走**同一套分帧**；断言 opener 被调用一次、`Probe`
    读到真实地址、`Read` 读到 220.0。另测未知承载（udp）在拨号前判不支持、opener 失败回传
    哨兵错误并归为可重试断链。
  - `parseOptions`/`truthy`/`parseInt`/`parseHexBytes`：nil 标签走默认（密码 0x02、gap 30ms、
    前导 4 字节）；每个开关的「无值=打开」与 `false/no/off` 关闭；越界/非法值保留默认；
    密码必须正好 3 字节；奇数长度/非十六进制输入报错。
  - `Close` 幂等；`Probe`/`Read`/`Write` 在关闭后必须报断链且**一帧都不发**（用计数链路断言，
    否则「发出去再读失败」也会得到同样的断链错，断言会假通过）；粘滞 `linkErr` 让后续点位
    直接标坏、不再逐点等超时。
  - 应答异常矩阵（脚本链路注入内置从站不会产生的应答）：异地址、短地址应答（可重试）、
    DI 回显缺失、空数据域、数据块用非 bytes 类型、宽度不符、后续帧失败/异常/异地址；后续帧
    上限按**帧数**（64）拦截「永远置后续位、每帧只回 1 字节」的坏表。
  - 写路径：未开 `allow-write` 拒绝、只读项拒绝、回执异地址、密码异常映射权限错、位域项走
    通用数值编码（断言线上 13 字节数据域与二进制参数，不是 BCD）、写通信地址时回执带**新**
    地址仍接受并回填连接地址、首条就断链时剩余条目显式标坏并经批级错误上抛。
  - `encodeWriteValue` 全分支（时间/日期/地址/位域/通用数值的成功与四类失败）、
    `fromCompact`/`fromDateCompact`（14/8 位、年份 1999/3000、13 月、2 月 30 日）、
    `reply.Frame`、`exchange` 的 gap 取消/ctx deadline/连接超时兜底/写失败/回显跳过、
    `deadline` 兜底 3s、`readError`（ctx 优先、`Timeout()==true/false`）、`classify` 各 kind、
    `resolve`/`resolveWrite` 的非法 DI/未收录/数据块宽度、`parseDI`、`isTimeout(nil)`、
    `withPreamble`、坏样本质量码派生。

  变异体验证 **104 个变体：90 CAUGHT + 14 诚实 NOT_CAUGHT**（每个变体各自变红、还原复绿；
  编译失败单独识别为 `COMPILE`，避免「删掉某个标识符的唯一使用处」被误算成抓住）：

  - `probe.build`/`read.build`/`readnext.build`/`write.build` 与对应的 `*.frame` 共 8 个：
    `ReadRequest`/`ReadNextRequest`/`WriteRequest` 只在 DI/地址恒合法或数据域超
    `MaxData`/`MaxWriteData` 时报错，而驱动传入前已由 `resolve`/`encodeWriteValue` 校验；
    `reply.Frame()` 只对 `Ctrl==0` 报错，而 `exchange` 只返回 `IsReply()` 的帧。保留这些分支是
    为了「协议层新增校验时不至于静默出错」。
  - `read.seqwrap`：`seq==0 → 1` 的回绕在 `maxFollow=64` 下永远到不了（先撞帧数上限）。
  - `read.datalimit`：累计数据 > `MaxData×maxFollow`（12.8KB）同样先被 64 帧上限拦住
    （64 帧 × 195B ≈ 12.4KB）。
  - `read.seqreset`：把首帧 `Seq` 清 0 只影响 `reply.Seq`，样本/数据/后续逻辑都不读它，等价。
  - `enc.date.encode`：`EncodeDate` 的月/日校验与 `fromDateCompact` 的 `checkDateParts`
    完全重叠，走到时恒为 nil。
  - `classify.checksum`：该分支与末尾兜底同为 `ErrProtocol + 可重试 + 原文错误`，等价。
  - `date.range` 的上界 `n > 12312359`：月/日非法时 `t.Month()/Day()` 的回读校验同样会拦下。
  - `istimeout.nil`：`errors.As(nil, &te)` 本就是 false，去掉判空结果不变。

  源文件零改动，gofmt/vet、`-race`（3 次）、四平台（linux/amd64、linux/arm64、windows/amd64、
  darwin/arm64）交叉编译与非 race 全量 `go test ./...` 通过。**边界**：只覆盖 2007 版主站；
  不支持批量读（一 DI 一事务）；`allow-control` 在 `Open` 直接拒绝（本驱动无拉合闸/清零入口）。

- **驱动包清单/完整性校验链补齐进程内分支覆盖（质量补强，无外部输入）**：ADR-0015 落地后
  `internal/driverpkg` 的部分安全相关函数留有未覆盖分支——它们只经 CLI/子进程被间接触发
  （逐包覆盖率因此统计不到），或错误路径缺进程内单测。补单测把它们补齐：
  - `TestDecodePublicKeyHex`：正例（含首尾空白修剪，配置手工粘贴常见）、非 hex、长度不符三类
    输入，`DecodePublicKeyHex` 在本包内从 0% 升到 **100%**。
  - `TestCheckExtManifestStaticValidation` 增两个子用例：`explicit manifest sig path`（`ext.manifestSig`
    非空，覆盖校验链按 `ext.dir` 解析显式签名而非写死 `<manifest>.sig`）与 `empty dir resolves
    relative names`（`ext.dir` 为空时相对清单/签名名回退当前目录），`checkExtManifest` 从 94.7%
    升到 **100%**。
  - `TestBindsToErrorPaths`：`BindsTo` 的 `os.SameFile` TOCTOU 防线是本包最关键的绑定校验，
    原测只覆盖正例 + 形态相似的副本；补齐 `dir` 传空回退 `pkg.Dir`、相对 dir 解析后 stat 声明
    文件失败、stat exec 文件失败、声明文件缺失四类错误分支，`BindsTo` 从 60% 升到 **90%**。
  - `TestVerifyFileErrorPaths` / `TestDigestRejectsMissingFile`：二进制完整性与摘要函数补 stat
    失败、非 regular 文件（目录）、大小不符三类错误分支，`VerifyFile` 77.8%→**88.9%**、
    `Digest` 76.9%→**84.6%**；`driverpkg` 包总覆盖率 86.3%→**90.9%**。目录分支断言钉在
    「not a regular file」错误文本上，确保删掉 `IsRegular` 判定的变异体立即变红（否则目录
    会改走大小分支报 `ErrDigest`，用例仍会误放行）。
  变异体验证：把 `checkExtManifest` 的显式签名路径改回写死、把空-dir 回退改成不存在目录、
  把 `DecodePublicKeyHex` 的 `TrimSpace` 去掉、把 `BindsTo` 的 stat 声明错误吞成 `nil`、
  把 `VerifyFile` 的 `IsRegular` 判定改成恒假、把 `Digest` 的 open 错误吞成返回 `nil`——
  六个变异体各自让对应新用例变红，还原复绿——新测试确实能捕获回归而非凑数。剩余未覆盖
  均为 `io.Copy`/open 后 `Stat`/`filepath.Abs` 失败等需 mock `os` 才能触发的 OS 错误注入路径，
  用真实文件无法构造，诚实地留空。`make check`（`build vet fmt race`）EXIT=0、160 包全绿、
  race 干净。零 CGO、零第三方依赖。
- **进程外驱动的跨进程契约/guest 纯函数补齐进程内覆盖（质量补强）**：`internal/driverproc`
  的 `wire.go` 契约转换与 `guest.go` 的若干 helper 平时只在子进程里被走到（逐包覆盖率
  统计不到），但它们决定「错误分类 / 读请求 / 返回值」能否无损穿越进程边界——一个字段
  漏映射就是线上静默丢点位或重试/熔断判断失真。补单测把它们从 0% 打到 100%：
  - `TestWireErrorToError` / `TestWireErrorFromErr` / `TestAsErr`：nil 投影、普通 error
    分类回落 `internal`、`*driver.OpError` 的 Kind/Temporary 即使被 `%w` 包裹也能提取，
    `wire.go` 错误投影全链路 100%。
  - `TestFromWireSpansRoundTrip` / `TestFromWireWriteReqsRoundTrip` / `TestMarshalValueIsIdentity`：
    与已覆盖的 `toWire*` 做往返，钉住 Address/DataType/ByteOrder/Length/Value 逐字段
    保真，`fromWireSpans`/`fromWireWriteReqs`/`MarshalValue` 均 0%→**100%**。
  - `TestSamplesToWire` / `TestResultsToWire`：单点位错误按 Kind/Temporary 投影（失败点
    分类必须穿越边界），0%→**100%**；`TestItoa`（含 `MaxUint64` 边界）、`TestNewConnID`
    （唯一性 + `c` 前缀）、`TestServiceLookup`（命中/未命中）。
  - `TestWireAttrFlattensGroupAndDropsEmpty`：`slog.Group` 值展平成 `k=v k2=v2`、Any 用
    fmt 呈现、空键属性丢弃，`appendWireAttr`/`wireAttr`/`valueString` 27–66%→**100%**。
  `driverproc` 包总覆盖率 71.3%→**78.7%**，`wire.go` 全部函数 100%。变异体验证：吞掉
  `wireErrorFromErr` 的 Temporary、`fromWireSpans` 丢 ByteOrder、`samplesToWire` 丢 Err
  投影、`appendWireAttr` 不丢空键、`valueString` 的 Any 加噪、`itoa` 取模写错——六个
  变异体各自让对应用例变红，还原复绿（其中一个最初因把 `fmt` 唯一用处删掉而编译失败，
  改成保留 fmt 的等价变异后正确变红）。`-race` 干净，零 CGO、零依赖。
- **`signature.go` 执行前校验的安全错误路径补强（质量补强）**：`verifyBySignature`/`verifyByManifest`/
  `decodePublicKey` 是「信任根落在执行前」的核心，但非法公钥、缺失二进制、相对清单/相对可执行
  路径的解析等分支只在运行期被走到，逐包覆盖率统计不到。补 `signature_paths_test.go`：
  - `TestDecodePublicKeyErrorPaths`：非 hex、长度不符、合法三类，`decodePublicKey` 66.7%→**100%**。
  - `TestVerifyBySignatureInvalidPubKey` / `TestVerifyBySignatureMissingBinary`：公钥非法时在读
    签名/二进制前就 fail-closed、签名文件在而可执行文件缺失时报「read binary for verify」，
    `verifyBySignature` 86.7%→**100%**。
  - `TestVerifyByManifestInvalidPubKey` / `TestVerifyByManifestRelativeManifestDefaultsDir` /
    `TestVerifyByManifestRelativeExecResolvedAndLogged`：清单模式非法公钥即拒、`ext.dir` 为空时
    相对清单回退 `.`、相对可执行路径用 `filepath.Abs` 还原并成功校验（覆盖成功审计日志），
    `verifyByManifest` 79.2%→**100%**（`...RelativeExecResolvedAndLogged` 用 `bytes.Buffer`
    捕获并断言 `driverproc_package_verified` 审计日志，不只查 err==nil）。
  变异体验证：禁用 hex 校验、禁用长度校验、跳过 verifyByManifest/verifyBySignature 的公钥错误
  早返、吞掉 read-binary 错误、删掉成功审计日志——六个变异体各自让对应用例变红、还原复绿。
  另一处 `filepath.Abs(exec)` 分支是**等价变异体**（`BindsTo` 自身也会对 execPath 做 `Abs`，
  `Dir==""` 时两者结果相同），如实记录、不谎称已捕获。`verifyByDigest` 剩 93.8% 的 `io.Copy`
  OS 错误注入路径用真实文件无法构造，诚实留空。注：包总覆盖率因 e2e 子进程崩溃/重启路径
  （`handleExit`/`requestRestart`/`errText` 等）的调度时序在 ~80% 附近波动，非本次改动引入。
- **`adapter.go` 进程边界错误归一路径补强（质量补强）**：`linkError` 把「RPC 失败」归一成
  链路级 `ErrDisconnected`+`Temporary`（采集层据此 Close 重连），ctx 取消/超时则原样透传
  （`KindOf` 映射到 `ErrTimeout`，走本轮回退而非整台熔断）。这段归类只在子进程崩溃/未启动
  时被走到，逐包覆盖率统计不到。补 `adapter_paths_test.go`：
  - `TestLinkErrorThreeStates`：`nil`→`nil`、`context.Canceled`/`DeadlineExceeded` 原样透传且
    `KindOf==ErrTimeout`、其余包成 `*driver.OpError`（`Kind==ErrDisconnected`、`Temporary`、
    `errors.Is` 能找到原始 err），`linkError` 60%→**100%**。
  - `TestLinkErrorNotUp`：用未拉起子进程的 `Host`（空 Command）驱动 `Open`（ensureUp 失败）、
    `Probe`/`Read`/`Write`/`Close`（call 返回 `errNotUp`），逐一断言被归一为
    `ErrDisconnected+Temporary`；`Probe` 75%→**100%**、`Close`→**100%**、`Open` 77.8%→88.9%、
    `Read`/`Write`→85.7%。
  - `TestCloseIsIdempotent`（第二次 Close 短路返回 nil）、`TestAdapterMetaPassthrough`
    （Meta 是配置即真相，透传声明而非子进程回报）。
  变异体验证：`linkError` 吞掉 nil / 不判 ctx 透传 / 归成 `ErrInternal` / 不标 `Temporary` /
  丢掉原始 err、`Close` 去掉 `closed` 短路、`Open` 直接返回原始 ensureUp 错误——七个变异体
  各自让对应用例变红、还原复绿（其中一个最初因 `if false` 删掉唯一的 `errors` 引用而编译失败，
  改成 `false && (errors.Is…)` 保留引用后正确变红）。`res.Err.toError()` 分支需子进程真实应答，
  属子进程侧、由端到端用例覆盖，这里不追。
- **`telemetry.go` 埋点有界与日志呈现边界补强（质量补强）**：`addCounter` 在缓冲满时的
  丢弃、无标签 counter 的聚合键、slog 记录零时间的呈现几处边界只在子进程侧被走到，逐包
  覆盖率统计不到，但分别对应「埋点无界增长吃内存 / 同名 counter 被错误合并 / 日志时间被
  伪造成负的 UnixNano 巨值」。补 `telemetry_paths_test.go`：
  - `TestAddCounterDropsWhenBufferFull`：用 observe 填满 `maxBufferedMetrics` 后再加一个
    新 key 的 counter，断言不追加、`MetricsDropped++`，`addCounter` 81.8%→**100%**。
  - `TestMetricKeyWithoutLabels`：无/空标签聚合成 name、有标签按排序拼接（键稳定），
    `metricKey` 92.9%→**100%**。
  - `TestHandleZeroTimeAndWarnLevel`：零时间 `slog.Record` 落 0、`LevelWarn` 呈现为 "warn"、
    `levelName` 四档逐一对齐，`Handle` 90.9%→**100%**、`levelName` 80%→**100%**。
  至此 `telemetry.go` 全部函数 **100%**。变异体验证：counter 满不计数、counter 满仍追加、
  去掉零时间 clamp、warn→info——四个变异体各自变红、还原复绿；`metricKey` 的空标签捷径是
  **等价变异体**（无标签时循环不追加任何东西，`WriteString(name)` 已产出同样结果，捷径只是
  省一次 map 长度判断），如实记录不谎称捕捉。
- **`codec/vigor` 主站↔从站对称性与分帧补强（质量补强，41.8%→100%）**：丰炜 VS 系列编解码此前
  只覆盖主站组帧/解应答的金帧，从站侧（`ParseRequest`/`BuildResponse`/`BuildResponseErr`）、
  读位/写位/寄存器位写的构造路径、以及流分帧 Reader 全部 0%——`frame.go` 把主站组帧与从站
  解帧放在同一处定义正是为防「两边字段布局漂移」，没有往返校验这层保护是空的。补两个测试文件：
  - `vigor_slave_test.go`：`Build{ReadBits,WriteWords,WriteBits,WriteBitOnReg}` → `ParseRequest`
    往返逐字段保真（含 D100.B 金帧元件码 95 0B 10 00）；`BuildResponse`/`BuildResponseErr` 手算
    BCC 金帧逐字节对照后经 `ParseResponse` 解出；`ParseRequest`/`ParseResponse` 的 fail-closed
    错误路径（头错、缺 DLE ETX、悬空 DLE、非 hex BCC、BCC 不符、命令区过短、写字数据长度不符、
    未知命令字）；`errFromCode` 全错误码映射 + 各 `ErrXxx.Error()` 文本；`BitData`（含拷贝语义）、
    `first`。
  - `vigor_io_device_test.go`：`wordDevice`/`bitDevice` 全部区（含 D≥9000→SD、C≥200→AD、
    M≥9000→SM、X15 元件码 90 15 00 00）、`bcd0` 越界兜底、`hexNibble`/`hexVal`/`parseBCC` 边界；
    `device.Lookup`（大小写/空白/未知）、`Keys`（排序+齐全）、`Kind.String`；`Reader` 用内存
    `transport.Stream` 覆盖「丢噪声取帧」「请求/应答两种 code 定界」「截断后 EOF」「超 maxFrame
    拒绝」「缓冲区前导噪声」「扫帧头阶段 EOF」。
  变异体验证：`ParseRequest` 数量高低字节互换、`bitDevice` M→SM 类型码写错、`bitOnRegDevice`
  丢位 nibble、`BuildResponseErr` 漏算错误码字节、`errFromCode` 0x06→ErrCount、`Reader` 丢弃计数
  多加一、`ParseResponse` 字步进 2→1——七个变异体各自让对应用例变红、还原复绿。至此
  `codec/vigor` 包总覆盖率 **41.8%→100%**，全部函数 100%。纯函数、零外部输入、零依赖。
- **`codec/inovancelink` 主站↔从站对称性与分帧补强（质量补强，53.6%→99.6%）**：汇川 FX-Links
  兼容编解码此前只覆盖主站组帧/解应答，从站侧（`ParseRequest`/`BuildResponse`/`BuildErrorResponse`）、
  应答分帧 Reader、十六进制/站号辅助、`DecodeWords`/`EncodeWords` 均有 0% 分支。补两个测试文件：
  - `inovancelink_slave_test.go`：`BuildReadWords`/`BuildWriteWords` → `ParseRequest` 往返逐字段
    保真（站号十六进制、软元件字母/十进制点序、写字数据区）；`BuildResponse`/`BuildErrorResponse`
    → `ParseResponse` 往返（含空数据应答）；两侧 fail-closed 错误路径（过短、头错、SUM 非 hex、
    SUM 不符、站号越界、PLC id 错、未知软元件、地址非法、数量非法、未实现命令 BR、写字数据
    非 4 倍数；应答侧过短/站号/PLC id/SUM 各错误）；`ChecksumError.Error()` 文本；构造侧错误
    （奇数字节、>MaxWords、非软元件字母、站号越界）。
  - `inovancelink_io_device_test.go`：`ParseStation`（大写/小写/短/非 hex/越界）、`parseHexByte`/
    `parseHex2`/`toUpper`/`isDeviceLetter`、`FrameLen`/`RequestLen` 边界（无 ETX、ETX 缺 SUM、
    超 maxFrame、非 ENQ、数量非 hex、BR、截断）、`DecodeWords`/`EncodeWords`（非 4 倍数、
    高低字节、奇数字节）、`Kind.String`/`Lookup`/`Keys`、`Reader`（丢噪声取帧、缓冲区前导噪声、
    截断 EOF、超 maxFrame、纯噪声 EOF，用内存 `transport.Stream`）。
  变异体验证：`ParseRequest` 软元件取错字节、地址切片偏一位、`BuildResponse` 漏 ETX、`FrameLen`
  帧长 +3→+2、`RequestLen` 数据长 ×4→×2、`DecodeWords` 高低字节互换、`toUpper` 失效、`ParseStation`
  上界 0x0F→0xFF——八个变异体各自变红、还原复绿。包总覆盖率 **53.6%→99.6%**；唯一剩余
  `BuildWriteWords` 里 `EncodeWords` 的错误返回是**不可达死代码**（其奇数字节已被入口守卫先行
  拒绝），如实记录、不强行凑覆盖。
- **`codec/keyence` 主站↔从站对称性、区表/格式表与值编解码补强（质量补强，59.7%→99.2%）**：
  基恩士 KV Nano 上位链路编解码此前只覆盖握手/读/写/位读几条金帧，主站各构造器
  （`BuildRead`/`BuildWrite`/`BuildReadSeries`/`BuildWriteSeries`/`BuildForce*`/`BuildMode`/
  `BuildQuery*`）、区表与格式表查询（`Keys`/`FormatKeys`/`DeviceText`/`words`）、值编解码
  （`BuildData`/`EncodeValues`/`DecodeValues`/`EncodeTimerCounter`/`DecodeTimerCounter`）以及
  `ParseRequest`/`ParseResponse`/`parseDevice`/`parseWriteValue` 的多条错误分支均有 0% 覆盖。
  补两个测试文件：
  - `keyence_slave_test.go`：主站 `Build*` → 内置从站 `ParseRequest` 往返逐字段保真（继电器
    「通道×100+位号」、十六进制区 B/W、`.S`/`.D`/`.U` 写值、连续读/写、强制置位/复位及连续
    形态、模式/查询/清错、握手）；`BuildData`/`BuildOK`/`BuildConnectOK`/`BuildError`（含未定义
    码回落 E1）/`EncodeValues`↔`DecodeValues`↔`ParseValue`/`EncodeTimerCounter`↔`DecodeTimerCounter`
    往返；`ParseRequest`/`ParseResponse`/`parseDevice`/`parseWriteValue`/`FormatValue`/`ParseValue`/
    `checkRange` 的全部 fail-closed 错误路径（空帧、形状错、编号越界/非十进制、计数非正/超限、
    非继电器强制、写值非 0/1、0x 前缀非法、未知格式尾码、越界值、错误码文本与 `Defined`）。
  - `keyence_io_device_test.go`：`Format.width`/`words`/`valid` 全区与未知格式回落、`Lookup`/`Keys`/
    `FormatKeys`、`DeviceText` 三分支（继电器/十六进制/十进制）、`relayNumber`、`Request.IsSeries`、
    `CommandName`；`Reader` 的 `Dropped` 计数与「帧首 CR/LF 才算噪声、非帧头字节属帧体」语义
    （含纯噪声 EOF，用内存 `transport.Stream`）。金帧 BCC/SUM 类数值由手算或手册原样给出，不靠
    被测代码自证；T/C 三值语义无真机帧可核，仅验证编解码自洽（代码注释已声明只能标 codec 自洽）。
  变异体验证：继电器 `start/bit` 拆分互换、十六进制编号 `base 16→10`、位号上界 15→99、强制设备
  串格式 `.None→.U`、`0x` 前缀 `base 16→10`、`.U` 宽度 `05→06`、T/C 接点 0/1 互换、`DecodeTimerCounter`
  段数 `!=3→!=2`、`maxPoints` 32 位 `128→256`、`DecodeValues` 用错格式——十个变异体各自让对应用例
  变红、还原复绿。包总覆盖率 **59.7%→99.2%**；唯一剩余 3 处是**不可达死代码**（`areaKeyByCode`
  的 `return ""` 只因 `codeSet` 由同一张 `areas` 表构成、命中即必找到；`len(tokens) < 1` 在 `tokens[0]`
  必存在时恒假；`unsupported command` 因 `isKnownCommand` 放行的命令在 `switch` 全被处理），
  如实记录、不强行凑覆盖。

- **`codec/facon` 主站↔从站对称性、地址文法与错误码补强（质量补强，64.9%→98.6%）**：
  永宏 FATEK FACON（全 ASCII 帧）此前只覆盖主站组帧/解应答的金帧，从站侧
  （`ParseRequest`/`BuildResponse`/`BuildErrorResponse`）、地址文法（`ParseBitAddress`/
  `ParseWordAddress`/`FormatBitAddress`/`FormatWordAddress`/`parseDecDigits`）、区表与键
  （`Areas`/`Keys`）、计数（`ParseCount`）、错误码（`ErrorCode.Error`/`Text`）与分帧
  `Buffered`/半帧 EOF 均为 0% 或半覆盖。补两个测试文件：
  - `facon_slave_test.go`：每条 `Build*` 请求（40 状态、41 RUN/STOP、44 读位、45 写位、
    46 读字、47 写字）→ `ParseRequest` 往返逐字段保真（站号十六进制、计数在地址前、字高
    字节在前）；`BuildResponse`/`BuildErrorResponse` → `ParseResponse` 往返（含 LRC 手算
    整帧对照）；两侧 fail-closed（过短、坏 STX、缺 ETX、LRC 不符、站号非十六进制、应答
    正文空无错误码）；`ParseBitAddress`/`ParseWordAddress` 全部文法分支（RT 最长前缀、
    `WX0008` 按字、缺数字、非十进制、区型不符、未知区码、超 int 溢出）；`FormatWordAddress`
    的防御分支（手工畸形 Area 的「区码过长」「位区不可按字」，正常 Area 不可达）；
    `ParseCount`（含 `00`→0 的调用方约定）、`Areas`/`Keys` 顺序与拷贝语义；`Build*` 参数
    越界、区型不符、站号 255、正文超 `MaxData` 的错误路径；`FrameLen` 超 `MaxFrame`；
    `ChecksumError.Error()`（含短帧兜底与携带值/计算值）、`DecodeWords` 高字节坏数据、
    `parseHexByte` 长度守卫。金帧 LRC 由厂商手册原样给出，不靠被测代码自证。
  - `io_test.go`（追加）：`Buffered()`（新 `Reader` 与取帧后均为 0）、半帧（有 STX 无 ETX）
    即流 EOF 时原样抛出底层错误。
  变异体验证：`wordAddress` 宽度守卫 `<1→<0`、`ParseWordAddress` 最长前缀排序 `>/<`、
  `DecodeWords` 高低字节互换、`ParseCount` 把 `00` 当 256、`parseHexByte` 长度守卫
  `!=2→>2`、`request` 正文上限 `>→>=`、`LRC` 漏算 STX——七个变异体各自变红、还原复绿。
  包总覆盖率 **64.9%→98.6%**；剩余 3 处是**不可达死代码**：`Lookup` 的
  `strings.EqualFold(a.Code, name)`（`lower(Code)==Key` 使 `a.Key==key` 必先命中）、
  `validateFrame` 的 body-too-short（`len(raw)≥MinFrame` 已蕴含 `len-3≥MinFrame-3`）、
  `Reader.Next` 的 `start > 0`（`ReadFull(1)` 每次至多 1 字节且无 STX 即清空缓冲，循环顶
  缓冲区要么空要么以 STX 起头，`start` 只能是 -1/0）。如实记录、不强行凑覆盖。

- **`codec/cjt188` 从站侧、坏帧拒绝与值/时间/状态边界补强（质量补强，65.3%→99.3%）**：
  CJ/T 188-2004 户用计量编解码此前只覆盖主站读请求/应答金帧与核心解码，`Parse` 的多类
  坏帧、`FrameLen`、`WriteRequest`、`ParseReply`/`ParseAddrReply`/`ParseErrorReply`/
  `ExceptionOf` 的拒绝分支、DI 家族/类型名/单位、字段 schema 辅助、BCD 与时间/状态编解码
  边界、以及分帧 `Reader`/`WriteFrame` 均为 0% 或半覆盖。补 `cjt188_extra_test.go`：
  - `ParseAddr` 边界（空、AA 通配段、空格/连字符）；`Build` 超 `MaxData`；`Parse` 的纯噪声、
    短头、L 超上限、正文未收齐、结束符错；`FrameLen` 无头/短头/L 超限/整帧；`WriteRequest`
    正常与超 `MaxWriteData`；`ParseReply`（非应答、数据域不足）、`Exception.Error`、
    `ParseErrorReply`（非异常、L=01 变体、无法解释长度）、`ExceptionOf`（非异常→nil）、
    `ParseAddrReply`（异常、非应答、数据域过短、仍回广播地址）；`ParseReadReply` 的 DI/SER
    不匹配与匹配路径。
  - `DIFromBytes` 短字节、`Family.String`/`FamilyOf` 四家族、`TypeName` 全类型+未定义、
    `Qty.Unit`、`Field.String`、`TotalWidth` 未收录 DI、`FieldList`（水表带单位/热量表温度
    无单位/未知 DI 空串）。
  - `DecodeField` 的坏时间/坏 BCD/未知单位代号/未实现字段类型；`FormatField` 的坏时间、
    短状态、正常状态、坏单位、工作时间 `h`、无单位纯数字；`DecodeBCD`/`EncodeBCD` 宽度与
    溢出；`EncodeScaled`（负值、带单位、`QtyNone`、溢出）；`ParseTime` 短/年份越界/日时分秒
    越界；`FromCompactTime` 两位年份补 2000、年份/月份越界、不存在日期；`CheckDateParts`
    各字段；`EncodeStatus` 往返、`StatusText` 全分支；`UnitTable`/`HexBytes`/`TrimFloat`。
  - `Reader` 整帧重组、前导噪声跳过、超 `maxFrame`、空流 EOF；`WriteFrame` 空帧拒绝与
    写满。金帧仍只取标准/现场抓包或独立手算，不用被测代码自证。
  变异体验证：`ParseTime` 年份下界 2000→1900、`DecodeBCD` 半字节顺序、`UnitFactor` 的 L
  系数 0.001→0.01、`StatusText` case0 文案、`FrameLen` 整帧长 +2→+1、`WriteRequest` 上限
  放宽、`EncodeBCD` 宽度 8→9——七个变异体各自变红、还原复绿。包总覆盖率
  **65.3%→99.3%**；剩余 3 处是**不可达死代码**：`ParseDI` 的 `ParseUint` 错误
  （已校验的 4 位十六进制最大 FFFF，恒能装进 uint16）、`TotalWidth` 的 `len(fields)==0`
  （`Fields` 从不返回空表且 ok=true）、`Reader.Next` 的 `consumed<=0` 兜底（`Parse` 的非
  incomplete 错误恒返回 `start+1≥1`）。如实记录、不强行凑覆盖。

- **`codec/dlt645` 错误类型、帧辅助、报文组装与值/分帧边界补强（质量补强，65.8%→99.2%）**：
  DL/T 645-2007 多功能电能表编解码此前只覆盖主站读请求金帧、核心解码与少数拒绝路径；
  `SyncError`/`ChecksumError`/`Exception` 文本、`Frame.Func`/`AddrString`/`Exception`、
  缩位/广播地址、读地址/拉合闸/冻结/广播校时组帧、DI 表辅助、`Decode`/`Format` 全分支、
  值编码边界、分帧 `Reader` 与应答解析的拒绝分支均为 0% 或半覆盖。补
  `dlt645_extra_test.go`：
  - `SyncError`（带/不带 `Why`）、`ChecksumError`、`Exception.Text`（0、多位、未定义位）
    与 `Kind` 兜底；`Frame` 的 `Func`/`AddrString`/`Exception`（正常、异常、空数据域）；
    `WildcardAddr`/`Broadcast`/`BroadcastAddr`；`ReadAddrRequest`、`RelayRequest`（未知
    控制类型拒绝 + 拉/合闸数据域布局）、`FreezeRequest`、`BroadcastTimeRequest`；
    `Build`/`WriteRequest` 的 `MaxData`/`MaxWriteData` 边界。
  - `IsCommAddress`、`Known`/`Width`（表内/数据块/未收录/能量家族）、`Lookup` 能量家族、
    `ParseDI` 非十六进制/位数错/空白大小写、`DIFromBytes` 短字节。
  - `Decode` 的空数据域与时间/日期/地址/需量各拒绝分支、显式 `KindBCD`、`Decimals<=0`；
    `Format` 的 `KindTime`/`KindDate`/`KindAddr`/`KindDemand`/`KindBits`/默认全分支；
    `EncodeValue` 的类型/宽度/负值守卫；`EncodeDate` 往返、`EncodeTime`/`EncodeAddr`
    （含通配 AA 拒绝）；`decodeBCD` 宽度与无符号最高位、`validBCDDate4`、`encodeScaled`
    的宽度/NaN/Inf/负值、`encodeBits` 宽度与越界、`ParseScaled`、`hexBytes`/`trimFloat`。
  - `Reader` 逐段重组、前导噪声跳过、坏校验后重新同步、超 `maxFrame`、空流 EOF、
    `Buffered`；`FrameLen` 未成帧判定；`WriteFrame` 空帧与写满；`Parse` 的非法地址字节与
    超长 L；`ParseReadReply`/`ParseReadNextReply` 的异常应答、短 DI、缺序号；
    `ParseAddrReply` 异常/短数据域/正常；`WriteAck` 的成功/错误功能码/异常应答；
    `ParseTime` 少于 6 字节。
  变异体验证：`Build` 的 +0x33、`MaxData` 边界 `>`→`>=`、结束符、`ParseTime` BCD 半字节
  序、`decodeBCD` 循环方向与符号位、`encodeScaled` 小数位、`encodeBits` 字节序、
  `EncodeDate` 月日交换、`RelayRequest` 控制类型守卫、`Frame.Exception` 数据域、
  `FrameLen` 长度字节——十二个变异体各自变红、还原复绿。包总覆盖率 **65.8%→99.2%**；
  剩余 4 处是**不可达死代码**：`ParseTime` 的 `yy>99`（BCD 字节最大 99，两位年恒 ≤99）、
  `ParseDI` 的 `ParseUint` 错误（已校验的 8 位十六进制最大 FFFFFFFF，恒装进 uint32）、
  `Reader.Next` 的 `consumed<=0` 兜底（`Parse` 的非 incomplete 错误恒返回 `start+1≥1`）、
  `EncodeDate` 的 `ValidDateParts` 错误（`time.Time` 的月/日/时/分恒已归一化到合法范围）。
  如实记录、不强行凑覆盖。

- **`codec/hostlink` 错误类型、组帧/解析拒绝分支与收帧补强（质量补强，73.1%→98.5%）**：
  Host Link FINS 编解码此前只覆盖手册金帧、FCS 范围、帧预算与 FINS 往返；错误类型的文本
  与分类、`BuildResponse`/`FromFINS` 上限、请求/应答解析的各类坏字面量、字面量辅助与
  `WordsFor`/`PeekUnit`、`ReadFrame` 的错误上抛均为 0% 或半覆盖。补
  `hostlink_extra_test.go`：
  - `FCSMismatch`（`Error`/`Comm`）、`EndCodeText` 全表与未知码、`EndCodeError`、
    `UnitMismatch`、`SIDMismatch` 的文本与通信错误分类；`BuildResponse` 的单元号/数据上限、
    `FromFINS` 短帧；`Build` 的单元号十进制与等待时间单字符十六进制。
  - `ParseRequest` 的短帧/非 `@`/坏等待字符/坏头字段/坏正文/非十进制单元号；`ParseResponse`
    的坏结束码/坏头/坏 FINS 结束码（高、低半字节）/坏数据域/非十进制单元号；`split` 的
    坏 FCS 字段；`parseBody` 的过短与六个头字段坏字面量及奇数正文；`hexVal` 大小写与非法
    字符、`parseHex1`/`parseHex2`/`parseDec2`/`decodeHexAll` 的宽度与进制拒绝；`WordsFor`
    四组合及字符预算一致性、`PeekUnit` 的短帧/非 `@`/非十进制/合法。
  - `Reader.Next` 空流 EOF、`ReadFrame` 的 `Next` 错误上抛与解析错误上抛；并补
    `FINS()` 在 MRC≠SRC 时的字段顺序用例（既有 `MRC==SRC` 样例区分不出交换）。
  变异体验证：FCS 范围少了 `@`、`appendHex` 半字节序、单元号十进制→十六进制、
  `parseHex2` 半字节序、`parseDec2` 进制 10→16、`parseUnit` 上限、`WordsFor` 位写上限、
  `EndCodeText` 文案、`FCSMismatch.Comm`、`split` 头偏移、FINS 的 MRC/SRC 顺序、`Reply`
  的 ICF 应答位、`FrameLen` 的 `*` 判据、`ReadFrame` 的 SID 校验——十四个变异体各自变红、
  还原复绿。包总覆盖率 **73.1%→98.5%**；剩余 3 处是**不可达死代码**：`ParseRequest`
  的 `wait > MaxWait`（`parseHex1` 只返回 0..15，`MaxWait` 也是 15）、`ParseResponse`
  的 `len(rest) < 4`（`split` 的 `MinResponse=27` 已保证 `rest ≥ 4`）、`Reader.Next` 的
  `start > 0`（`ReadFull(1)` 逐字节读且非 `@` 字节立即丢弃，非空缓冲区恒以 `@` 起头）。
  如实记录、不强行凑覆盖。

- **`codec/dnp3` 链路/传输/应用三层与对象解析补强（质量补强，73.8%→98.0%）**：
  DNP3（IEEE 1815）单文件编解码此前只覆盖 CRC 标准值、复位帧金帧、三层往返与已修复的
  对象布局错位；链路帧预算、`Decoder.Buffered` 与坏长度/坏头 CRC、传输空负载与重组序号、
  应用控制位、`DecodeApp` 截断、对象头/范围/索引解析、`bitLayout`/`parseBits`、
  `numericSpecOf` 变体表、`readNumeric`、`skipFixed`、`decodeTime48` 与构造辅助（含各限定词
  越界）均为 0% 或半覆盖。补 `dnp3_extra_test.go`：
  - 链路：`EncodeFrame` 超 `MaxUserData`、`Decoder.Buffered`、无成对起始符时保留末尾 0x05
    与清空、`LEN<5` 报错并跳两个起始字节、头 CRC（改控制字节）拒绝。
  - 传输/应用：`EncodeTransport` 空负载（仍产出 `FIR|FIN` 空片）与序号低 6 位掩码、
    `Reassembler` 未激活忽略/序号不连续/6 位回绕、`AppControl.Byte` 全位与
    `ParseAppControl` 逐位、`DecodeApp` 请求/响应截断、`UnsupportedError` 文本。
  - 对象头：`ParseObjects`/`ParseRequestHeaders` 头截断、坏前缀/坏范围码、时间组 All 计数、
    请求头 StartStop8/16/32 的 stop 计算与范围错误上抛。
  - 范围/索引：`consumeRange` 各限定词截断、stop<start、零数量、All、不支持码、16/32 位合法
    返回；`consumeIndex` 1/2/4 位与不支持宽度、截断。
  - 位对象：`bitLayout` 全支持组合与不支持组合、`bitValue` 双点/单点、`parseBits` 带前缀
    逐点（绝对/相对时标）、无前缀打包（单/双点位图）、事件无前缀拒绝、打包位与
    索引/值截断、`bitLayout` 报错与「带前缀但无品质位」拒绝。
  - 数值对象：`numericSpecOf` 遍历各组变体（20/21/22/23/30/32/40/41/12）断言 size/kind/
    time/cmdStatus 并覆盖不支持组合；`parseNumericKinds` 六种 kind、带时标、`CmdStatus`
    回显、Count/All 计数、零计数拒绝、前缀 `consumeIndex` 与值截断。
  - 时间/构造：`skipFixed` 组 50/51/52 与截断、`decodeTime48` 往返/短入/48 位小端、`EncodeTime48`；
    `EncodeHeader` 全限定词与各宽度越界、不支持限定词；`ClassObjects` 合法/类越界；
    `CROBObjects` 往返与 8/16/32 位索引、控制码常量金值；`AnalogOutputObjects` 变体 1..4
    往返、variation 0/5 拒绝。
  变异体验证：CRC 多项式/取反/移位方向、传输 FIR/FIN/序号掩码、应用控制 FIN/CON/UNS 位、
  IIN 字节序、前缀宽度映射、范围 stop<start 守卫、48 位时标移位序、双点量移位、带时标
  计数器尺寸 11→4、模拟量输出 CommandStatus、CROB 状态字节偏移、索引限定词边界、
  `EncodeHeader` 计数取 start、CROB 四个控制码——共二十余个变异体各自变红、还原复绿。
  包总覆盖率 **73.8%→98.0%**；剩余 10 处是**不可达死代码**：`parseBits`/`parseNumericGroup`
  的 `count<0 && pos>=len` 与 `count<0` 兜底（带前缀的限定词低半字节恒为 Count8/16 → 计数
  ≥1；不带前缀时 `-1` 只来自 `QualAllObjects` 且同时置 `all=true`）、`parseNumericGroup` 的
  `spec.size<=0`（受支持的 spec 尺寸恒 2..15）、`valueWidth` 的 `default`（仅对带时标/
  CommandStatus 的 kind 调用，均为 i/I/u/U/f/d）、`skipFixed` 的 `size==0`（`ParseObjects`
  只把组 50/51/52 路由进来，三者都设 size）与 `count<0` 兜底、`CROBObjects`/
  `AnalogOutputObjects` 的 `EncodeHeader` 错误返回（`indexQualifier` 恒产出合法限定词、
  count=1 不越界）。如实记录、不强行凑覆盖。
 - **`codec/mewtocol` 主站/从站两侧与错误类型补强（质量补强，78.4%→98.2%）**：
   Mewtocol（松下计算机链接方式）单文件编解码此前覆盖了金帧、站号、各 Build 正向组帧、
   接点编号、值编解码与应答解析，但**几乎所有错误/拒绝分支与几个纯函数**都没被测到：
   各 `Build*` 的非法站号、越界地址、非该区、超字数、奇数/空数据，`ParseRequest` 的
   每条命令正文分支，应答/请求的错误类型文本，以及 `Keys`/`Words`/`ErrorClass.String`/
   `Reader.Buffered` 等一直没被调用的函数。补 `mewtocol_extra_test.go`：
   - 纯函数与诊断：`Keys` 列全规范区、`ErrorClass.String` 五类文本、`Words` 按 4 字符
     计字、`Reader.Buffered` 反映缓冲区残余（含一次性交货留整帧的 `bulkStream`）。
   - 组帧拒绝面：12 个 `Build*`/`BuildResponse`/`BuildErrorResponse` 统一验非法站号；
     RCC/WCC 的 4 位地址越界与非字区/非接点区、SV/EV 的 `timerCommand` 四映射与非法区、
     奇数/空/超字数数据、写越界；`BuildWriteWords` 用在接点区上被拒。
   - 接点与编号：`ContactNumber` 负字地址、`ParseContactNumber` 的进制/长度拒绝、
     `EchoCode` 短输入。
   - 请求解析正文分支：`ParseRequest` 外层结构（过短/无 CR/坏头/坏站号/坏 BCC）、
     三字符命令回退、RD/WD 的结束字段错误、WD 索引寄存器写（IX/ID 宽度与截断数据）、
     RCC/WCC 结束字与数据长度、RCS/WCS 缺数据位与坏位、RCP/WCP 个数位越界与逐点错误、
     RS/WS/RK 结束地址与截断数据、`parseDec` 短字段。
   - 应答与错误类型：`Response.Err` 正常返回 nil、`ChecksumError.Error` 无 Note 文本、
     非法错误码十六进制、坏响应符号、正常 WCC 走通 `req.Data` 赋值。
   变异体验证：站号 `s<1` 守卫、`ErrorClass.String` 文本、`Words` 除数、`ContactNumber`
   末位进制、`BuildWriteWords` 接点区放行、WD 索引结束公式、RD 索引 ID 结束字、
   `timerCommand` 读写映射、`Reader` 噪声计数与 `Buffered` 偏移、响应符号分发——
   共十二个变异体各自变红、还原复绿。
   包总覆盖率 **78.4%→98.2%**；剩余 11 处是**不可达死代码/防御性守卫**：`Lookup` 的
   `EqualFold(a.Code,name)`（别名表已覆盖每个小写区码，键匹配恒先命中）、三处
   `EncodeWords` 错误返回（调用方已先校验偶数长度）、`MaxFramePct` 上限（受 `MaxWords`
   约束，最长帧 116<118，组帧前恒不触发）、两处 `body<7`（`MinFrame=9` 保证 body≥8）、
   `ParseRequest` 的 `rest<2`（同理 rest≥2）、SV/EV 的 `Lookup` 失败分支（表恒含 sv/ev）、
   `parseDec` 的 `Atoi` 错误返回（逐位十进制校验已排除非数字）。如实记录、不强行凑覆盖。

  - **`codec/iec61850` 全协议栈补强（质量补强，70.2%→94.5%）**：
    IEC 61850 / MMS（GOOSE 之外的站控 TCP 协议栈：TPKT/COTP/会话/表示/ACSE/MMS 六层）
    既有测试钉了金帧与各层正向组帧，但**大量错误/拒绝分支、枚举映射表、客户端侧
    读写循环与 0% 的纯函数**没被测到。分五批补 `iec61850_extra{,2,3,4,5}_test.go`：
    - 各层拒绝面：会话/表示/ACSE/MMS 四层 `ParseConnectResponse` 的拒绝（中止/拒绝/
      非 AC/表示 AB/ARP/无用户数据/ACSE 非 AARE/永久拒绝无诊断/无 Initiate/坏 MMS）；
      `UnwrapData` 的释放/中止/拒绝分支；COTP 断开、确认、短帧与 LI 不符；
      会话参数解析、扩展用户数据（>254 字节）往返与长 LI。
    - BER 边界：长度形式（短/长/不定长/越界）、整数/无符号/位串/浮点的编解码与最短补码、
      前导 0xFF 拒绝、3 字节长形式上限。
    - 枚举映射表逐项钉死：`DataErrorName`/`KindName`/`rejectReasonName`/`ServiceName`/
      `ACSEReason` 诊断/`parseServiceError` 13 类，让日志里的每个数字都映射回可读文本。
    - 客户端读写循环：Read/Write/GetNameList/VarAccess 的请求/响应往返、逐项成功/失败
      混排（单项失败不使整个响应失败）、各错误服务标签；TypeSpec 递归解出的
      structure/array/float 各分支与编解码；`ToValue`/`bitStringValue`/`utcTimeValue`
      数值范围。
    - 0% 纯函数：`IsValidFC`/`BuildAbortPDU`/`BuildReleaseResponse`/`COTPConnect`/
      `WriteResult.Err`/`BuildConclude`/`ParseVarAccessAttrs` 等。
    变异体验证：BER 最短补码位移、符号扩展、不定长标记、长度上限、截断边界；COTP LI
    边界；会话长 LI 判定与最小宽度、DT 头长度、扩展用户数据标识；ACSE 结果与永久拒绝
    文案；Initiate PDU 大小下限；AccessResult/布尔真值取反、无符号溢出阈值、位串填充
    位移方向、UTC 最小长度；FC 查找取反；关联表示层中止判定位；可见串文本、Initiate
    大小读取、结果拒绝首字节、rejectReason 读取、BER 长度累加、encodeInt 负号补零
    判定位——共三十个变异体各自变红、还原复绿（一个错误信息文案变异只改标签 hex、
    保留可读文本，属边界等价变异，如实记录）。
    包总覆盖率 **70.2%→94.5%**；剩余约百处是**防御性错误传播**（公开 API 传入非法参数、
    内部子构造器又恰好失败才触发）与少量不可达死代码（`SplitMMSName` 的空 `parts`，
    `strings.Split` 恒非空；`ber.go` 的 3 字节长度上限恰等 `maxBERLength` 等），
    如实记录、不强行凑覆盖。

  - **`codec/opcua` 编解码全链路补强（质量补强，71.1%→99.9%）**：
    OPC UA 二进制（IEC 62541）最小子集（连接握手/安全通道/会话/读/写/浏览/订阅）
    既有测试钉了金帧与数值/字符串 NodeId、Variant/DataValue、Hello/Ack/SecureMessage、
    Read/Write/Browse/CreateSession/ActivateSession/ServiceFault 等正向路径，但**大量
    服务的 Encode/Decode 完全没被调用（0%）、解码器错误分支、全内置类型编解码、
    解码诊断跳过循环**没被测到。分六批补 `buffer_test.go` / `nodeid_extra_test.go` /
    `types_extra_test.go` / `messages_extra_test.go` / `value_extra_test.go` /
    `opcua_extra2_test.go`：
    - 解码器边界：`take` 越界与错误后短路、`String`/`ByteString` 非法负长度与正文截断、
      `Time` 截断、`decodeArrayLen` 上界拒绝与恰好等于上界的接受、编码器 `Skip`/`Bool(false)`。
    - 连接/安全层：`ConnHeader`/`SecureHeader` 往返与非法尺寸（过短、<下限、>64MB）、
      `ErrorMessage` 组帧与解析、`DecodeSecureMessage` 的头/尺寸/未知类型/正文截断错误、
      `EncodedService` 服务体包装。
    - 服务编解码往返：OpenSecureChannel、CreateSession（含 ClientDescription/DiscoveryURLs）、
      ActivateSession（签名/软件证书/LocaleIDs/匿名令牌）、CloseSession、CloseSecureChannel、
      ReadResponse（值+状态+源时间混排）、WriteRequest/WriteResponse、Browse（View/
      BrowseDescription/ReferenceDescription/ExpandedNodeID）、GetEndpoints（端点/用户令牌）。
    - NodeID：`IsNull`、GUID/ByteString 的字符串形式、ByteString 编解码与线序、GUID 线序
      逐字节（Data1/2/3 小端、Data4 原样）、未知编码拒绝、`parseGUID` 错误、ParseNodeID
      非法 namespace/未知标识、`ExpandedNodeID` 的 URI/ServerIndex 标志与提前失败。
    - 类型层：`StatusCode` 全表 `Text()` 与 Good/Uncertain/Bad 分类、`LocalizedText` 语言位、
      `ExtensionObject` 的 XML/无体/超大正文/负长度、`diagnosticInfo` 全掩码与嵌套深度上限、
      `encodeBare`/`decodeBare` 各内置类型（含 DateTime/NodeID/ByteString/StatusCode/
      QualifiedName/LocalizedText/Extension/GUID/ExpandedNodeID/Dialog/DataValue/Variant）、
      `Variant` 空掩码与数组维度、`DataValue` 全掩码往返与皮秒字段跳过。
    - 订阅与服务响应：各响应「非空 diagnosticInfos」解码循环（手工注入一条空诊断）、
      `DecodeNotificationData` 的状态变化分派与数据/状态体畸形包装。
    - 平台值映射：`PlatformType` 未知类型、数值↔布尔/字符串转换、`variantNumber` 布尔、
      `checkRange` 的 int64/uint64 整数与严格上界、`EncodeValue` 布尔非数值与 BCD 拒绝、
      `QualityOf` 的 type-mismatch→address_error 与通用坏值兜底。
    变异体验证（14 个变异体各自变红、还原复绿）：GUID 线序大小端（编/解双侧）、DateTime
    纪元偏移（编/解双侧 +1）、`decodeArrayLen` 上界 `>`→`>=`、Variant 数组位 0x80→0x40、
    Status 的 Good/Bad 分类掩码、`checkRange` int64/uint64 严格上界 `>=`→`>`、QualifiedName
    命名空间位移 16→8、NodeID 数值紧凑宽度阈值、DataValue 值掩码、LocalizedText 文本位。
    包总覆盖率 **71.1%→99.9%**；剩余 1 处是 `EncodeValue` 末尾的 `default` 返回——`VariantType`
    已保证进入该函数的数据类型要么早返回、要么被后续数值 switch 全覆盖，**不可达死代码**，
    如实记录、不强行凑覆盖。

  - **`codec/iec60870` 点位语义层与 ASDU 边角补强（质量补强，76.6%→99.6%）**：
    IEC 60870-5-104 远动既有测试钉了金帧与全类型往返、时标、归一化稳定性、召唤/命令请求，
    但**「点位语义层」（point.go：规划校验/值折算/命令构造）几乎全 0%、`CauseName` 全表
    仅 42.1%、ASDU 的入口校验/标志位/上限/解码器错误分支**没被测到。补三个测试文件
    `point_extra_test.go` / `asdu_extra_test.go` / `names_extra_test.go`：
    - 点位语义层：`PlanPoint` 逐条拒绝路径（非寄存器寻址/未知 area/IOA 越界含 0/误用
      length-bit/不支持的 dataType）与成功路径（area 大小写归一、9 种数值/布尔类型全放行）；
      `Convert` 测量值族/步位置暂态位折 uncertain/位串与累计量/单点与双点（1=分、2=合、
      0/3 折 uncertain 不报 good）/类型标识与目标平台类型对不上时拒绝；`Worse` 质量排序；
      `Numeric`/`DoubleState`/`StepDirection` 的合法映射与 0/3/小数/越界拒绝；`CommandASDU`
      逐命令 area 构造 + 按平台类型推导（bool→单点、float→短浮点、其它→标度化）+ 回填值；
      `BuildCommand`/`BuildCommandProfile` 走 104 剖面完整往返、IOA 越界包装成内部错误。
    - ASDU 边角：`encodeQDS` 品质位逐位（OV bit0/IV bit7）；`encodeNormalized` 越界夹紧与
      32768 分母互逆；`ParseASDUProfile`/`BuildASDUProfile` 的剖面对外校验、无 IOA 类型多对象
      拒绝、ORG 无字节拒绝、零对象/尾随字节、SQ 连续 IOA 越界、阴/阳位与测试位写入、
      `MaxASDU` 超限拒绝、非 104 剖面（ORG0/CA1/IOA2）往返；`decodeElement` 未知类型与截断；
      `appendElement` 双点/双点命令/步命令越界拒绝、归一化/短浮点点位 select 位、未知类型。
    - 命名：`CauseName` 全表（含各召唤组组偏移 21..36 与未知兜底）；`TypeFromName` 十进制
      编号分支（已知编号命中、未知编号/负数/越界拒绝）。
    变异体验证（24 个变异体各自变红、还原复绿）：归一化分母 32768→32767、归一化上界夹紧、
    QDS 的 OV/IV 位映射、`Convert` 双点 0/3 由 uncertain 改 good、步位置暂态位忽略、`Worse`
    排序方向、`Numeric` 布尔 0/1、`DoubleState`/`StepDirection` 映射、`CommandASDU` 的
    bool/float 命令推导、`PlanPoint` IOA 下限与 dataType 白名单、`CauseName` 组召唤偏移与
    未知兜底、双点位串掩码、双点命令 select 位。包总覆盖率 **76.6%→99.6%**；剩余 4 处是
    `decodeElement` 末尾 `unsupported` 兜底（`ElementSize` 已保证进入 switch 的类型全覆盖）
    与 `encodeNormalized` 下界 int16 夹紧（`v` 已先夹到 -1..1，`n ≥ MinInt16` 不可再低），
    均为**不可达死代码**，如实记录、不强行凑覆盖。

  - **`codec/knx` 链路层/DPT/信封边角补强（质量补强，77.5%→98.3%）**：
    KNXnet/IP 纯函数编解码既有测试钉了组地址/物理地址、cEMI 金帧与往返、DPT 金帧（9.001/
    5.001/8.001/7.001/14.056）、1 位 DPT、Tunnelling/Connect/TunnellingACK/ConnectionState/
    Disconnect 各服务，但**cEMI 的 BuildLDataCon 确认位、ParseLData 截断/零对象、ConfirmationError
    对非 con 帧、DecodeGroupValue 的 1 位成功与未知 APCI 拒绝、DPT 的 Width/Accepts/Decode/
    Encode 各分支（含 1 位布尔的多种值形态、无量纲范围错误、float16 助手入参校验）、
    netip 的 ServiceName/StatusName 全表、HostPort 缺省端口与 IPv6 拒绝、NewHPAI 的
    IPv6/坏端口拒绝、AppendHPAI 非 IPv4 兜底、ConnectResponse 无 CRD/失败响应编码与解析、
    以及各服务解析的过短与 HPAI 错误分支**没被测到。补四个测试文件
    `cemi_extra_test.go` / `group_extra_test.go` / `dpt_extra_test.go` / `netip_extra_test.go`：

    - cEMI：`BuildLData` 的消息码/数据域超长拒绝（13 字节边界）、`BuildLDataCon` 的确认有错
      位与底层错误传播、`ParseLData` 过短拒绝、`ConfirmationError` 仅对 con 帧生效、
      `DecodeGroupValue` 的 1 位成功路径与未知 APCI 拒绝、con 帧往返。
    - 组地址/物理地址：原始数值写法的非数字/0/十六进制、两级/三级的非数字与越界、物理地址
      的越界/空部件/四级形式拒绝、`parseUint` 各进制与十六进制体错误。
    - DPT：`Width`/`Accepts` 的相容与越界判定、1 位解码、载荷长度错误、布尔编码的数值
      0/1 与 on/off/TRUE/FALSE 字符串（其余字符串与非 bool/数值/字符串类型一律拒绝）、
      非数值值兜底、无量纲单位范围错误（空后缀分支）、无符号/有符号成功路径、
      Accepts 前置拒绝、直接调用 `decodeFloat16`/`encodeFloat16` 的入参校验。
    - KNXnet/IP 信封：`ServiceName`/`StatusName` 全表（含未知兜底）、`HostPort` 缺省端口与
      裸 IPv6/方括号 IPv6 处理、`NewHPAI` 的 IPv6/坏端口拒绝、`AppendHPAI` 非 IPv4 兜底、
      `ConnectResponse` 无 CRD/失败响应编码与解析、TunnellingRequest/ConnectionState/Disconnect
      各服务的过短与 HPAI 错误分支。

    变异体验证（30 个变异体各自变红、还原复绿）：2 字节浮点解码的 0x7FFF 无效标记、符号位、
    除数 /100→/1000、编码零阈值、5.001 百分比系数 /255→/256、编码系数反向、组地址两级主组/
    三级子组/中间组越界、物理地址两级字段越界、DPT 的 Accepts 1 位布尔判定、7.001 解码
    取值、HostPort 默认端口、NewHPAI 只支持 IPv4 的拒绝、AppendHPAI 端口字节、BuildFrame
    总长度语义、ParseHPAI/ParseFrame 结构长度检查、ServiceName 服务名、StatusName 状态文案、
    BuildLData TPDU 长度语义、ConfirmationError 的 con 判定、DecodeGroupValue 未知 APCI
    拒绝与 1 位取反。1 个等价变异体（`parseUint` base-0 十六进制前缀判定 `len(s)>2`→
    `len(s)>1`）**NOT_CAUGHT**——不存在以 `0x` 开头的单字符串，两者对全部合法/非法输入
    行为一致，如实记录、非测试缺口。包总覆盖率 **77.5%→98.3%**；剩余 18 处均为
    **不可达死代码**，如实记录：cEMI 的 TPDU 长度越界检查（`data≤13` 已保证 `length∈1..14`）、
    DPT 无符号/有符号 Decode 的「越界」检查（各 DPT 的 Min/Max 已校准到线宽 2^Bits-1，按
    线宽读出的原始值必在范围内）、Decode/Encode 的 unsupported Kind（6 种 Kind 全覆盖）、
    Encode scaled 夹紧、`encodeFloat16` 的 error 路径（数值已校准到溢出阈值之下）、
    `beInt` 空切片防御。

  - **`codec/snmp` v1/v2c/v3 编解码边角补强（质量补强，79.7%→93.9%）**：
    SNMP 纯函数编解码既有测试钉了 v2c/v1 金帧（Get/Response）、整数/无符号/OID 编解码
    金帧、OID 字典序/首子标识符 uint64 边界/128 弧上限/GetBulk 负计数拒绝、Build/Parse
    拒绝表、varbind 数量上限、异常 varbind、Unsigned32 共用 0x42 标签、String 值、
    RFC 3414 的 MD5/SHA-1 密钥派生向量、三安全级别 v3 往返与篡改检测/时间窗口/Report 分类，
    但**类型枚举的每种取值与编码/解析分支、PDU 构造助手的入参校验与错误路径、OID/BER 辅助
    方法的边界、USM 的 SHA-2 与多算法协议名/加密往返/解密错误路径、v3 的 BuildV3 校验表与
    Parse/ParseV3 的畸形报文包裹分支**没有逐一走一遍——而这些正是「一条报文解成什么类型/
    过不过校验」的唯一裁决点。补六个测试文件 `value_extra_test.go` /
    `snmp_extra_test.go` / `oid_extra_test.go` / `ber_extra_test.go` / `usm_extra_test.go` /
    `v3_extra_test.go` 与手工拼接畸形报文的 `snmp_craft_test.go`：

    - 值层：`Type.String()` 全表（13 种 + 未知十六进制兜底）、`IsException`、`Value.String()`
      各类型（含 Opaque 可打印/二进制、未知类型十六进制兜底）、`encodeValue`/`parseValue`
      每种可编码类型的往返（tag 头校验）、各类型编码/解析错误（IpAddress 非 4 字节、32/64
      位越界、NULL/异常标记带内容、未分配标签 0x47）、`ErrorStatus.String()` 全表 + 未知兜底 +
      `Kind()`/`Temporary()` 边界、`ParseErrorStatus`/`IsZeroOID`、`ExceptionKind`。
    - PDU：`Version`/`PDUType`/`AuthProtocol`/`PrivProtocol`/`ReportKind` 的 String 全表 +
      未知兜底、`PDUType.IsRequest`、`NewRequestPDU`/`NewSetPDU` 的入参校验与拒绝、
      `GetRequest`/`GetNextRequest`/`SetRequest`/`GetBulkRequest` 空 OID/varbind 拒绝 +
      往返、`PeekVersion` 的顶层非 SEQUENCE/版本非 INTEGER 分支。
    - OID/BER：`MustParseOID` panic、`Validate` 各拒绝（弧数/弧数上限/首弧/次弧）+ 首弧 2
      无次弧上界 + 恰好 128 弧合法、`Compare` 相等/前缀/分歧弧、非 `nil` OID 的 `Clone`
      独立副本、空 OID String、BER `reader.tlv` 多字节标签拒绝 + 长度超缓冲（经完整路径）、
      `length` 的 indefinite/过长/非最短形式、`appendLength` 长短形式、`decodeInt`/`decodeUnsigned`
      的 1..8/9 字节边界与符号扩展/前导零。
    - USM：`AuthProtocol`/`PrivProtocol` String 全表、各认证算法 `authDigest` 长度与可复现
      （SHA-2 系列往返）、AES-192/AES-256 加密往返 + 密文不等明文、加密/解密错误入参
      （PrivNone/短密钥/DES salt·boots·8 倍数/AES salt）、`PrivKeyLen`/`saltLen`、
      `PasswordToKey`/`LocalizeKey` 的空口令/空密钥/空 engineID/AuthNone 拒绝、`ValidateSecret`
      8..64 边界。
    - v3：`BuildV3` 校验表（sec model/msgID=0/maxSize<484/空 engineID 带认证/engineID 5..32
      边界/priv 无 auth/auth 无 key/priv 无 key）、`MsgFlags` 三位读取器 + String "none" 兜底 +
      安全级别命名、`VerifyV3` 的 AuthNone 放行 + authParameters 长度不符、`ParseV3` 的
      encrypted/plaintext 双分支 + 解密往返 + 尾随字节/version tag/msgGlobalData tag/msgFlags
      长度/reserved bits/priv 无 auth 拒绝、`decodeHeaderData` 各校验分支。
    - 畸形报文（手工拼接，覆盖 `Parse`→`parsePDU`/`parseVarbind` 的错误包裹）：各字段非
      INTEGER、request-id 越界、error-status/index 负数、varbind 列表缺失/非 SEQUENCE、GetBulk
      非-repeaters 非 INTEGER、`parseVarbind` 的 name 非 OID/值带尾随字节、`ParseV3` 的
      truncated/version/header/msgData 错误。

    变异体验证（20 个变异体各自变红、还原复绿）：BER 最短补码去符号位、encodeUnsigned
    去高位补 0x00、appendLength 长形式长度标记 off-by-one、decodeInt 8→9 字节上限、
    OID 首子标识符 40→41（编码与解码两侧）与首弧>2 钳制、OID 128 弧上限（Validate 与解码）、
    parsePDU 的 error-status/index 负数与 request-id 32 位范围、varbind 数量上限 off-by-one、
    Parse 的 version-tag 与尾随字节、值层的 Counter32 32 位溢出与 IpAddress 4 字节校验、
    USM 的 MD5/SHA-1 与 SHA-256/SHA-512 摘要长度、SHA-1 的 Hash 构造、DES saltLen 4→8、
    空口令/空密钥/空 engineID 拒绝、ValidateSecret 8/64 边界、v3 的 secModel/msgMaxSize/
    reserved bits/msgFlags 长度/engineID 上界/priv 无 auth 校验。1 个**不可达死代码**如实记录：
    `authDigest` 的 `len(sum) < n`（HMAC 各算法输出长度恒 ≥ DigestLen，永不触发）。补测后
    版本标签与 engineID 上界两处变异体由 NOT_CAUGHT 转 CAUGHT（各补一条断言）。包总覆盖率
    **79.7%→93.9%**；剩余约 60 处均为**加密/解密错误包裹与 BuildV3 摘要双构造等防御分支**，
    经逐一甄别多为不可达或需构造成本极高的畸形输入，如实记录、不强行凑覆盖。

  - **`codec/mc` 三菱 MC 3E 帧边角补强（质量补强，82.2%→100.0%）**：
    MC 3E 二进制帧编解码既有测试钉了请求金帧（读/写/位打包）、BuildValidation 拒绝表、
    ParseResponse 正常/结束码/错误、PackBits/Uint24/DeviceTable 正反查，但**AreaKey 的两条
    来源与未知兜底、ByCode 反查、BuildWrite 的位/字单位长度校验、EndCodeError.Kind 的四类
    映射（address/unsupported/permission/protocol）+ 未知兜底、CodeText 的已知/未知文案、
    PutWord、BuildResponse 响应金帧副头部、跨字节边界（>8 点）的位打包/解包位序**没有逐
    一遍历。补 `mc_extra_test.go`：

    - AreaKey：经 Lookup 回填的 areaKey 直返、手工设备按码反查、未知码兜底空串。
    - ByCode：已知码反查区名、未知码返回 (零值, false)。
    - BuildWrite：位单位长度不符、字单位长度不符、正确长度通过。
    - EndCodeError.Kind：地址类（C052/C053/C054/C056/C058/C05B→address）、命令/子命令不支持
      （C050/C051→unsupported）、写保护（C06F→permission）、其余网络/PC/站号/定时器错与
      未收录码（→protocol）逐条钉住。CodeText 已知文案 + 未知兜底 "unknown end code" +
      Error() 同时带编号与文案。
    - BuildResponse 响应金帧（副头部 D0 00、数据长度字段）与往返、带数据区的结束码响应。
    - 跨字节边界的 PackBits/UnpackBits（10 点，钉住字节内 i%8 位序）与超数据长度补 false。

    变异体验证（12 个变异体各自变红、还原复绿）：build 的点数上限 off-by-one（>→>=，
    补「恰好 = 上限应接受」边界断言后转 CAUGHT）、head device 上界、位子命令翻转、AreaKey
    未知兜底、ParseResponse 副头部/结束码校验移除、EndCode.Kind 的 C052→permission 与
    C06F→protocol 错分类、ByCode 的 ==→>=、putUint24/Uint24 的 24 位高字节移位、BuildWrite
    位长度校验移除、PackBits/UnpackBits 的 i%8→i%7（补跨字节用例后转 CAUGHT）。包总覆盖率
    **82.2%→100.0%**。

  - **`codec/mtconnect` MTConnect XML 解析边角补强（质量补强，82.8%→98.4%）**：
    MTConnect 的 `/current`·`/sample`·`/probe`·`/error` 纯解析既有测试钉了正常解析、
    两层/平铺条件、合并语义、容错数值属性、字符集转码、命名空间忽略与时间戳，
    但**Index/Streams/ErrorDocument 的 nil 接收者与各集合方法、conditionRank 全表、
    isLevelName、normalizeCategory、mergeItems 的六条分支、BuildIndex 空 dataItemId
    跳过、charsetReader/latin1Reader 的直喂边界、convertItem 的平铺条件 type 属性分支、
    convertCondition 的内层属性继承、walkComponent 的命名回落与递归、ParseDevices/
    ParseError 的空/畸形/错根分支**没有逐一覆盖。补 `mtconnect_extra_test.go`：

    - nil 接收者：Streams.Items / Index.Len·IDs·Lookup / ErrorDocument.Error 的零值兜底。
    - Index 集合方法：Len/IDs 排序去重/Lookup 命中与不命中/IDs 返回副本、重复计数。
    - 直喂小函数：conditionRank 四级 + 未知级别 fail-closed（4）、isLevelName 正反、
      normalizeCategory 四态、zeroIfUnset 可解析/不可解析、Value/Unavailable/IsCondition/
      LevelKnown 的条件与级别缺失两条路径。
    - mergeItems 六分支：条件级别不同取严重、同级取序号大/小、条件胜过采样（双向）、
      非条件取序号大/同级取靠后。
    - charsetReader 直喂：utf-8/us-ascii 透传、latin-1 系列接受、不支持拒绝；
      latin1Reader 的 ASCII 直通、缓冲区放不下 UnreadByte、读到 é 的 UTF-8、EOF 已读
      若干字节返回 n>0、空输入返回 0,EOF。
    - 解析分支：平铺条件 `<System type="WARNING">`（元素名非级别、type 属性是级别）、
      两层条件内层 Fault 从外层继承 dataItemId/sequence/type/timestamp/text、
      walkComponent 无 name 回落 id 与嵌套子组件路径拼接、ParseDevices 的空/畸形/错根
      /MTConnectError、ParseError 的空/畸形。
    - 变异体验证（15 个变异体各自变红、还原复绿）：conditionRank 的 WARNING 与未知级别
      值、levelOf 的 FAULT→normal、normalizeCategory 的 EVENT→SAMPLE、BuildIndex 空 ID
      跳过、mergeItems 的级别比较方向/条件胜过采样/非条件序号比较、charsetReader 的
      latin-1 与不支持分支、Header.nextSequence 兜底、latin1Reader 的 ASCII 直通、
      ParseStreams/ParseDevices 的错根默认分支、walkComponent 递归、convertCondition
      内层 type 继承、convertItem 平铺级别分支。包总覆盖率 **82.8%→98.4%**；剩余
      6 处（ParseStreams/ParseDevices 的 MTConnectError 兜底与空根分支）为**不可达
      防御代码**——MTConnectError 根经 ParseError 必然 ok=true，成功解码的 XML 根局部名
      恒非空，如实记录、不强行凑覆盖。

  - **`codec/iec101` IEC 60870-5-101 链路层边角补强（质量补强，83.6%→97.9%）**：
    FT1.2 帧编解码既有测试钉了黄金字节（固定/可变帧请求与响应、SQ 多对象）、单字节
    确认、不完整与坏帧拒绝、噪声跳过、连续两帧、可变帧跨读组装，但**FuncName 两侧全部
    命名功能码与未知兜底、Frame.String 的单字节 ack/nack/其它、parseLinkAddr 各宽度与
    截断/非法宽度、BuildSingle、parseVariable 的坏结束符/坏校验和、收帧层 Reader 的
    Reset/缓冲溢出保护/读错误传播/WriteFrame**没有逐一覆盖。补 `iec101_extra_test.go`：

    - FuncName：主站 8 个功能码 + 未知「primary-%d」兜底、从站 5 个功能码 + 未知
      「secondary-%d」兜底，逐条钉住文案。
    - Frame.String：单字节 ack「single ack」、nack「single nack」、其它「single」。
    - parseLinkAddr（直喂）：0 字节恒 0、1 字节正路 + 截断、2 字节小端正路 + 截断、
      非法宽度 3 拒绝。
    - BuildSingle：true→E5、false→A2。
    - parseVariable：坏结束符（尾字节非 0x16）、坏校验和（其余结构合法）各自报错。
    - Reader：Reset 清空缓冲、缓冲超过 maxFrame 仍凑不出帧时报错并清空（用非默认
      小 maxFrame 触发这条防御上限）、底层流读满失败时原样返回 os.ErrDeadlineExceeded
      不吞错、WriteFrame 空帧拒绝（用 Write 恒成功的流，使「去掉空帧校验」可被观测到）
      与正常帧原样下发并校验内容。

    变异体验证（13 个变异体各自变红、还原复绿）：FuncName 的主站 reset-link 与未知
    兜底、从站 nack 文案、Frame.String 的单字节 ack 与 nack、parseLinkAddr 的 2 字节
    小端序、BuildSingle 的肯定/否定互换、parseVariable 的坏结束符与坏校验和接受、
    Reader.Reset 空操作、缓冲溢出保护移除、ReadFull 错误吞掉、WriteFrame 空帧校验移除。
    4 处**不可达死代码**经变异逐一确认为不可达并如实记录：`parseFixed`/`parseVariable`
    里 `parseLinkAddr` 的报错分支（ParseAt 按 addrSize 切出的 body 恰好吃满地址宽度，
    永不截断）、`Next` 的 ErrIncomplete 分支 `Consumed>0` 前进（ParseAt 返回
    ErrIncomplete 时恒 Consumed=0）与 default 分支 `Consumed<=0` 兜底（ParseAt 的
    非不完整错误恒 Consumed≥1）。包总覆盖率 **83.6%→97.9%**。

  - **`codec/ineasy` 汇川 EasyNet 私有协议边角补强（质量补强，83.9%→100.0%）**：
    EasyNet（B 档：逆向、未经真机验证）纯函数编解码既有测试钉了读请求黄金字节、
    读/写单/批写往返、坏 CRC 拒绝、FrameLen 定界、坏帧头与长度不足拒绝，
    但**BuildRead 的 count 下限、BuildWriteMulti 的空/奇数长度校验、三个错误类型
    ErrChecksum/ErrHeader/ErrLength 的 Error() 文案、ParseRequest 的帧头/长度/CRC
    三类错误、读请求解析分支、各功能码 body 过短的拒绝、不支持功能码的 default 分支**
    没有逐一覆盖。补 `ineasy_extra_test.go`：

    - 入参校验：BuildRead count=0 拒绝、BuildWriteMulti 空/奇数拒绝。
    - 错误文案：ErrChecksum.Error 断言整串「frame carries <Want>, computed <Got>」
      （钉住 Want/Got 方向，防止写反）、ErrHeader.Error 含帧头、ErrLength.Error
      含声明/实际长度。
    - ParseRequest：读请求 BuildRead→ParseRequest 往返（覆盖 FcRead 分支的
      Addr/Count）、帧头/长度/CRC 三类错误与 ParseResponse 同构、三个功能码各自
      body 短于 1+addrSize+2 时按各自文案报错、未知功能码走 default「unsupported
      function code」。
    - ParseResponse.Raw 指向收到的原始帧。

    变异体验证（9 个变异体各自变红、还原复绿）：BuildRead count 下限、BuildWriteMulti
    长度校验、wrap 的 len 域 off-by-one（漏算功能码字节）与 CRC 字节序交换、
    ParseRequest 的读/写单/写批过短守卫与不支持功能码 default、ParseResponse 的帧头
    校验移除与 CRC 比较反转、ErrChecksum.Error 的 Want/Got 写反（原断言只验「两个数
    都在」，写反测不出，改为断言整串后转 CAUGHT）。包总覆盖率 **83.9%→100.0%**。

  - **`codec/s7` 西门子 S7comm 编解码边角补强（质量补强，86.5%→99.8%）**：
    S7（TPKT→COTP→S7 PDU 三层）既有测试钉了 COTP 连接请求/确认、建立通信、
    读请求黄金帧与位地址、读写往返、ACK 错误字节、块目录与块属性、块上传
    Start/Upload/End 的黄金帧与主要拒绝，但**TPKT 的短帧/版本/长度上下界/截断、
    COTPConnectWith 的机架槽号钳制、Parse 的 CC/CR 拒绝与逐层长度校验、SetupParams
    钳制、ParseSetupAck 上界钳制、BuildRead/BuildWrite 的入参校验（0 项/超 20 项/
    字节地址越界/无效区/位写）、ItemError 的 Error/CodeText/Kind 全表、
    ParseReadAck 的 Rosctr/参数/项头截断拒绝、ItemOf 的未知区/bool 位越界/非 bool
    设位/显式长度，以及 USER_DATA 与块上传的 Rosctr/长度错误分支**没有逐一覆盖。
    补 `s7_extra_test.go`：

    - ParseTPKT：短帧、版本错、长度下界(<4)/上界(>8192)、声明超实际、成功剥离。
    - COTPConnectWith：rack 越界(负/超 7)与 slot 越界(负/超 31)钳到默认，
      上界 rack7/slot31 → TSAP 0x01FF。
    - Parse：CC/CR 显式拒绝（断言文案，避免被后续协议 ID 检查掩盖）、COTP DT
      过短、S7 头过短、协议 ID 错、Rosctr 头长不足（断言文案）、声明长度超实际。
    - SetupParams 钳制（0/负/超 960 回落到 480，合法值原样）；ParseSetupAck
      协商 1024 钳到 960、Rosctr/参数长度/功能码校验。
    - BuildRead：0 项/21 项拒绝、20 项上界通过；validateItem 字节地址越界；
      BuildWrite 无效区、位写的请求侧 TSBit 与数据区 RSBit/长度位=1/奇字节对齐。
    - ItemError：七个返回码 + 未知码的文案与 driver.ErrorKind 映射全表，
      Error() 整串断言。
    - ParseReadAck：Rosctr、参数过短、功能码错、项头不足 4 字节。
    - ItemOf：未知区、bool 位越界(8/-1)、非 bool 设 bit、string 显式长度。
    - block.go：ParseUserData 的 Rosctr/空数据/数据<4/声明超实际；BuildStartUpload
      的块类型/块号越界；ParseStartUpload/ParseUpload/ParseEndUpload 的 Rosctr 校验；
      ParseUpload 数据<4。

    变异体验证（30 个变异体各自变红、还原复绿）：TPKT 版本/长度范围/截断、机架槽号
    钳制、CC/CR 拒绝、协议 ID、头长守卫、PDU 截断、SetupParams 钳制、SetupAck 上界
    钳制与参数校验、读 0/超 20 项、字节地址范围、位写 want/传输尺寸、ItemError 文案/
    CodeText/Kind、读应答 Rosctr/项头截断、ItemOf 非 bool 位/bool 位范围/显式长度/未知
    区、USER_DATA Rosctr/空数据/短数据/超长声明、块类型/块号、上传三段 Rosctr 与数据
    长度。1 处**不可达死代码**经变异确认：`ParseStartUpload` 里 `strconv.Atoi` 的报错
    分支——5 位长度文本在前一循环已逐字符校验为 `'0'..'9'`，Atoi 恒不失败，如实记录、
    不强行凑覆盖。包总覆盖率 **86.5%→99.8%**。

  - **`codec/ads` 倍福 ADS/AMS 编解码边角补强（质量补强，87.2%→100.0%）**：
    ADS（AMS/TCP 三层、全线小端）既有测试钉了 NetId 解析、HandleByName 金帧、
    各类帧往返、Decode/FrameLen 的下界与长度一致性、ParseRead/Write/DeviceInfo/
    ReadState 的正路与主要错误码、Code 分类全表，但**State.String 的 20 个命名状态
    与未知兜底、Command.String 的 Invalid、MustParseNetID 的 panic、Decode 的 AMS
    长度上界、FrameLen 的 reserved 校验、ParseReadDeviceInfo 的过短与错误码分支、
    ParseReadState 的过短**没有逐一覆盖。补 `ads_extra_test.go`：

    - State.String：逐个钉住 Invalid…Exception 共 20 个状态名，外加未知 `State(99)`。
    - Command.String：命令 0 → "Invalid"（其余命名由既有循环覆盖）。
    - MustParseNetID：非法输入必须 panic（用 recover 断言）。
    - Decode：AMS 长度 > MaxDatagram 在分配前拒绝（断言 "exceeds" 文案，避免被
      后续「长度与实际不符」检查掩盖）。
    - FrameLen：reserved 非 0 拒绝（length 填成合法值，使去掉 reserved 校验会放行）。
    - ParseReadDeviceInfo：result 不足 4 字节报错、错误码非 0 时只有 4 字节的合法
      错误应答不判畸形、result 为 0 但不足 24 判畸形。
    - ParseReadState：result 不足 4 字节报错。
    - cString：无 NUL 全取、NUL 截断、尾部空格去除。

    变异体验证（8 个变异体各自变红、还原复绿）：State.String 的 Stop/Exception 文案
    与未知兜底、Command.String 的 Invalid、MustParseNetID 不 panic、Decode 的 AMS 上界、
    FrameLen 的 reserved 校验、ParseReadDeviceInfo 的过短与错误码分支、ParseReadState
    的过短。其中 Decode 上界与 FrameLen reserved 两处原断言只验「报错」、被后续检查
    掩盖，改为断言文案/填入合法长度后转 CAUGHT。包总覆盖率 **87.2%→100.0%**。

  - **`codec/modbus` 通用 Modbus 编解码边角补强（质量补强，87.6%→99.5%）**：Modbus
    （RTU/TCP/ASCII 三帧 + 主站组帧/从站解帧 + 值编解码）既有测试钉了 CRC16 标准
    向量、RTU 长度推导、TCP/RTU 往返、ASCII 金帧与 LRC、各类读写请求黄金帧与主要
    错误码，但**spanWindow 的非寄存器寻址/长度归零/最小起点/位区上限、DecodeRead 的
    位路径（有效位与越界位）与寄存器内整字布尔、kindOfQuality 全表、EncodeWrite 的
    线圈布尔写/保持寄存器位写两帧事务拒绝/只读区权限/非数值拒绝、EncodeReadRegisters/
    EncodeWriteRegister/EncodeMaskWriteRegister/EncodeWriteMultipleCoils 的越界、各
    Decode* 的过短/异常/错功能码/回显不符、ParseRequestPDU 的读/写/多写/掩码写短 PDU 与
    不支持功能码、PDUError.Error、exceptionError 的 05 可重试、RTUExpectedResponseLen
    的位读短 PDU 与数量越界、ASCII 的超长负载与响应长度错误传播**此前没有逐一覆盖。
    补 `modbus_extra_test.go`（+ `values_test.go` 既有辅助）：

    - spanWindow：非寄存器 kind、Length≤0 归零、窗口最小起点、位区超 MaxReadBits。
    - DecodeRead：位区有效位/越界位、寄存器内 bool 的整字非零即真与位访问、空 span。
    - kindOfQuality：timeout/comm_error+not_connected/address_error/disabled/bad 全表。
    - EncodeWrite：线圈 true→0xFF00/false→0x0000、bool 写保持寄存器（两帧事务，纯函数
      层拒绝）、bool 写只读区权限、非数值拒绝。
    - EncodeReadRegisters/EncodeWriteRegister/EncodeMaskWriteRegister/EncodeWriteMultiple
      Coils：offset/数量越界拒绝。
    - DecodeRegisters：缺字节数、byte count 与请求数量不符（数据完整、专门观测该校验）。
    - DecodeMaskWriteRegister：空/异常/错功能码/过短/OR 掩码不符。
    - DecodeWriteMultipleCoils：空/异常/错功能码/过短/回显地址与数量不符。
    - ParseRequestPDU：读/单写/多写/掩码写短 PDU、不支持功能码。
    - PDUError.Error 文案；exceptionError 05（Acknowledge）可重试。
    - RTUExpectedResponseLen：位读短 PDU、数量 0 越界、数量超 MaxReadBits。
    - ParseASCII：超长负载（>asciiMaxHex）拒绝；ASCIIExpectedResponseLen 错误传播。

    变异体验证（30+ 个变异体各自变红、还原复绿）：spanWindow 非寄存器 kind/长度归零、
    读/写/掩码写的 offset 与数量越界、各 Decode* 的过短/异常/错功能码/回显不符、
    ParseRequestPDU 各类短 PDU 与不支持功能码、PDUError 文案、exceptionError 05 可重试、
    kindOfQuality 全表、RTU 位读长度校验、ASCII 超长与错误传播。其中 EncodeReadRegisters
    数量越界与 DecodeRegisters byte count 不符两处原断言被后续「截断/offset」检查掩盖，
    改为显式判 nil（`KindOf(nil)` 会回落 `ErrInternal`，光比 kind 会误判放行）/
    数据完整后断言文案转 CAUGHT。3 处**不可达/等价死代码**经变异确认、如实记录：
    `ParseASCII` 的 `len(body)<4`（终止符最多截 2 字符，后续奇偶检查保证 body 恒为
    偶数，到不了 <4）、`spanWindow` 的 `qty<=0`（每点 l≥1、end>start 恒成立）、DecodeRead
    位路径的 `bit<0`（Go 整数除法向零截断，负 rel 仍得 bit/8==0，走正常路径）。

  - **`codec/iec104` IEC 60870-5-104 APCI 帧层补强（质量补强，88.2%→100.0%）**：
    iec104 只做 APCI 组帧/解帧与序号校验（ASDU 应用层已抽到 iec60870 单份实现），
    既有测试钉了 I/S/U 帧的黄金帧与往返、序号位布局、ASDU 空/超限拒绝、畸形帧
    拒绝与 S/U 帧判别，但 **UName 六个功能码的可读名与未知兜底格式**没有正向覆盖
    （只在错误信息里被间接调用）。补 `iec104_extra_test.go`：

    - UName：STARTDT/STOPDT/TESTFR 的 act/con 六个名称逐个钉住，外加未知功能码
      `U(0x03)` / `U(0xFF)` 的十六进制兜底。

    变异体验证（7 个变异体各自变红、还原复绿）：六个名称逐一改字、未知兜底的
    `%02X` 改 `%02x`（大小写）均被抓。包总覆盖率 **88.2%→100.0%**。

  - **`codec/xininternalnet` 信捷 InternalNet 私有协议边角补强（质量补强，88.6%→100.0%）**：
    本包是 **B 档逆向实现、未经真机验证**（DataCode 全表为 VIP 未公开），只保证
    MBAP 长度自洽、Build/Parse 互逆、私有功能码分派正确；回环只证 codec 契约自洽。
    既有测试钉了字读/字写/位读/位写的金帧（逆向自洽）、往返、应答侧 ErrLength、请求侧
    协议 id 与未知功能码、FrameLen 定界、Build 数量下界，但 **ErrLength/ErrHeader 两个
    错误类型的 Error 文案（0% 覆盖）、BuildReadBits/BuildWriteBits 的数量下界、
    ParseRequest 的头过短/长度不足/空 PDU/读请求过短/写请求过短、ParseResponse 的
    头过短/协议 id 非 0/PDU 过短**没有逐一覆盖。补 `xininternalnet_extra_test.go`：

    - ErrLength.Error：精确文案（含 declared/actual 两个数）；ErrHeader.Error 文案。
    - BuildReadBits/BuildWriteBits：count<1 拒绝。
    - ParseRequest：MBAP 不足 7 字节（*ErrHeader）、长度域超实际（*ErrLength 且
      Declared/Actual 值正确）、空 PDU、读请求 PDU 不足 pduHead、写请求 PDU 不足 pduHead。
    - ParseResponse：MBAP 过短（*ErrHeader）、协议 id 非 0（*ErrHeader）、PDU 不足 2 字节。

    变异体验证（12 个变异体各自变红、还原复绿）：两个错误类型文案、位读/位写数量下界、
    ParseRequest 五个拒绝分支、ParseResponse 三个拒绝分支均被抓。**注意**：本包 100%
    指代码行覆盖，**不表示与真机一致**——DataCode 字节值、地址字节序仍为逆向假设，
    需真机/官方全表核对后才能升 A 档。包总覆盖率 **88.6%→100.0%**。

  - **`codec/bacnet` BACnet/IP + MS/TP 编解码边角补强（质量补强，90.9%→98.0%）**：
    bacnet 包实现 BVLC/NPDU/APDU 的纯函数编解码与 MS/TP 帧层（tags、应用值、
    对象 ID、请求/应答构造、名字表）。既有测试钉了金帧、往返、对象 ID、应用值
    编码、多数错误码，但**网络层/路由跳过、标签扩展长度、应用值边角、应答/错误
    APDU 的截断、上下文参数解析、MS/TP IsData** 等防御分支此前未逐一覆盖。补
    `bacnet_extra_test.go`：

    - ErrProtocol.Error 文案。
    - ParseNPDU：网络层报文（bit7）的成功跳过与截断、目的路由（DADR/Hop）成功与
      两类截断、源路由（SLEN=0/SADR）成功与截断——每处截断断言具体错误文案
      （否则被末尾「consumed entire message」兜住、测不出差别）。
    - parseTagHeader：context lvtExt1 扩展长度截断 + 补齐成功。
    - EncodeApplicationValue：BitString 原样负载。
    - DecodeApplicationValue：REAL/DOUBLE 长度错、OctetString/BitString、Date/Time
      拒绝、未知应用标签兜底。
    - decodeInt(nil)=0（经 Signed 零长度路径确认）。
    - ReadPropertyRequest/WritePropertyRequest/BuildComplexACK 的 objType 越界。
    - APDUKind.String 全表（8 类 + unknown）。
    - ParseACK：分段 ComplexACK(0x38) 与 SegmentACK(0x40) 拒绝。
    - ParseError：class 标签头截断、code 标签头截断、code 为 context 非应用值、
      code 负载截断。
    - ReadPropertyACK：项头截断、空构造值（[3] opening 紧跟 closing）。
    - collectConstructed：标签头截断、嵌套构造截断。
    - ParseConfirmedRequest：非确认请求类型拒绝。
    - ReadProperty/WriteProperty 参数的 DecodeObjectID 错误。
    - parseContextParams：标签头截断、opening 内收集错误、opening 标签号越界
      (tag5,n=3)、opening 标签号重复。
    - MS/TP MSTPFrame.IsData：数据帧（5/6）为真、令牌帧(0)为假。

    变异体验证（20+ 个变异体各自变红、还原复绿）：ErrProtocol 文案、ParseNPDU
    网络层/目的/跳数截断、context 扩展长度、REAL 长度、Date 拒绝、未知标签、decodeInt
    空、APDUKind 兜底、SegmentACK、ReadPropertyACK 空构造、ParseConfirmedRequest
    类型、parseContextParams 越界/重复、IsData 均被抓。其中 ParseNPDU 网络层/跳数
    两处原断言只验「报错」、被末尾「consumed entire message」掩盖，改为断言具体文案后
    转 CAUGHT；collectConstructed 的解析错误守卫被移除后 h/n 归零、循环 `off+=0` 不前进
    ——以 `-timeout 20s` 捕获（非零退出）。**9 处 `contextTag` 的 error 返回分支为等价
    死代码**：对象 ID 恒 4 字节、`encodeUint(uint64(int))` 恒 ≤8 字节，均远低于 context
    标签 255 字节上限，`contextTag` 永不失败；逐处变异均 NOT_CAUGHT（ReadProperty tag0/tag2、
    WriteProperty tag0/tag1/tag2/tag4、BuildComplexACK tag0/tag1），如实记录、不强行凑
    「100%」。包总覆盖率 **90.9%→98.0%**（剩余 30 语句即上述 9 处死代码）。

  - **`codec/secs` SECS-II / HSMS 编解码边角补强（质量补强，91.8%→99.8%）**：
    secs 包实现 SEMI E5（SECS-II 数据项）与 E37（HSMS 帧）的纯函数编解码，以及网关
    采集用到的一小组 SxFy 消息体（S1F3/4、S1F11/12、S2F13-16、S5F1/2、S6F11/12、
    S1F1/2、S1F13/14）。既有测试钉了金帧、往返、ID 列表、状态/常数/名应答、事件与
    报警报告、帧层长度护栏，但 **S1F4 纯值列表（EncodeValueReply/DecodeValueReply
    此前 0% 覆盖）、各解码函数的畸形形状拒绝、itemUint 的 U8 溢出与有符号负值、
    EncodeItem 的 nil 与 L 子项失败、decodeLen 边角、Item.F4 格式不符、帧层控制
    消息带载荷与 ParseFrame 的错误传播** 未逐一覆盖。补 `secs_extra_test.go`：

    - S1F4：EncodeValueReply 的 nil 值/非法格式子项拒绝与正常往返；DecodeValueReply
      的空体/非 L 拒绝（函数此前 0%）。
    - S2F14/S1F12 解码：非 L 顶层、编号非整数的拒绝。
    - S1F14：DecodeCommAckCode 空体拒绝。
    - S6F11：空体、CEID/RPTID 非整数、报告取值非 L,2、VID 非整数逐层拒绝。
    - S5F1：空体、ALID 非整数拒绝。
    - itemUint：U8 超 32 位溢出、I1 负值/正值、I2 正值、I4 负值。
    - EncodeItem：nil 项、L 内未知格式子项（错误须指出第几个子项）。
    - decodeLen：1 字节长度但无内容、非法长度字节数（raw=4）。
    - Item.F4：对非 F4 格式项取值必须报格式不符。
    - 帧层：Encode 控制消息带载荷拒绝；Decode 过短帧；Decode 载荷超 MaxPayload；
      FrameDataLen/ParseFrame 长度字段小于 10 字节头；ParseFrame 载荷超上限；
      ParseFrame 把 Decode 的 PType 错误如实上抛。

    变异体验证（20+ 个变异体各自变红、还原复绿）：各解码拒绝、itemUint 溢出/负值、
    EncodeItem nil/子项失败、decodeLen 边角、F4 格式、帧层各护栏均被抓。其中
    Decode 过短帧、FrameDataLen/ParseFrame 长度字段、ParseFrame 载荷超限四处原断言只
    验「报错」，被后续「长度不一致」「uint32 下溢被上限兜住」「长度不够 ErrTruncated」
    掩盖，改为断言具体文案后转 CAUGHT。**1 处 32 位平台专属分支**经变异确认在 64 位
    不可达、如实记录：ParseFrame 的 `total < 4`（`4+int(uint32)` 在 int 为 64 位时不会
    小于 4；仅 32 位 int 对超大长度前缀溢出时才可能，本项目交叉编译目标均为 64 位）。
    包总覆盖率 **91.8%→99.8%**（剩余 3 语句即上述 32 位专属死分支）。

  - **`codec/sparkplug` Sparkplug B 载荷编解码边角补强（质量补强，92.2%→100.0%）**：
    sparkplug 包手写 Protobuf 线格式（varint/长度前缀/定长），把 Payload/Metric 编码成
    线上字节、把命令载荷解码回结构，未知字段按 Protobuf 规则跳过。既有测试钉了金帧、
    全类型往返、字节值与属性集、未知字段跳过、多数解码加严（多值字段/线类型/类型
    不符/非法布尔/缺值字段）与编码溢出拒绝，但 **DataType.String 的附加类型名、
    writer.str 的空串省略、Metric.validate 的几处类型不符与 default 分支、metric 的
    时间戳字段、parseFields 的定长/长度截断、decodeMetric 的别名/时间戳/属性错误/
    布尔类型不符、decodeProperties 的解析错误/键多于值/内层错误、valueForInt/
    valueForLong 的直调兜底** 未逐一覆盖。补 `sparkplug_extra_test.go`（复用既有
    手拼 protobuf 的 pbMetric/pbVarint/pbBytes 等辅助）：

    - DataType.String：20 个枚举值逐个钉住可读名（含 UInt64/Text/UUID/DataSet/File/
      Template）。
    - writer.str：空串不落字节、非空串落字节（对照组）。
    - Metric.validate：UInt 值非 uint64、Float 值非 float32 的拒绝；default 分支对
      合法标量（UUID + int64）放行。
    - metric 编码：Metric.Timestamp 非零时写出字段 3，往返一致。
    - parseFields：fixed64 负载不足 8 字节、bytes 长度 varint 截断。
    - decodeMetric：解析错误、alias/timestamp 字段解析、PropertySet 解码错误、
      boolean_value 与声明类型不符。
    - decodeProperties：解析错误、键多于值（忽略多余键）、内层 PropertyValue 畸形。
    - valueForInt：Int64/DateTime、UInt64、default 兜底；valueForLong：Int8/16/32、
      default 兜底（这些组合解码路径会先拒绝，直调覆盖分支）。

    变异体验证（20+ 个变异体各自变红、还原复绿）：DataType 附加名、str 空串守卫、
    validate 类型不符与 default、metric 时间戳、parseFields 截断、decodeMetric/
    decodeProperties 各拒绝、valueForInt/valueForLong 各分支均被抓。其中 parseFields
    的长度 varint 截断原断言只验「报错」，被残留 0x80 的「truncated field key」兜住，
    改为断言具体文案后转 CAUGHT。包总覆盖率 **92.2%→100.0%**。

  - **`codec/dlms` DLMS/COSEM 编解码边角补强（质量补强，92.8%→99.7%）**：
    dlms 包按 IEC 62056 的三层结构实现 HDLC 类型 3 帧、A-XDR 值编码与
    AARQ/AARE、Get-Request/Get-Response 等 APDU。既有测试钉住了两端金帧、
    OBIS 解析、常用标量往返与分帧主路径，但 **AARQ/AARE 的协商字段边界、
    Get-Response 的未知类型/分块/清单错误、A-XDR 的 date/date_time 边角、
    BCD 与宽整型/浮点解码、bit-string 与 compact-array、地址域与控制域兜底、
    Parse 的逐段结构错误、Reader 的噪声裁剪与缓冲上限、itoa/normalizeOBIS
    边角** 未逐一覆盖。补 `dlms_extra_test.go`（复用既有 `mustHex`/
    `sliceStream`/`InvokeID`/`appendFCS` 等辅助）：

    - APDU：conformance 标签错、响应缺 VAA、AARE 短体/字段长度越界/裸
      ENUMERATED 诊断、Get-Response 未知类型/with-datablock 空正文/
      with-list 缺个数与内层坏标签、Get-Data-Result 的 Data 解码失败、
      DataBlock 结果分支缺结果码、正常应答编码失败上抛。
    - A-XDR：未知标签的 Kind、date 的长度/未指定/越界、非日期值的 DateTime、
      BCD 保留原始字节、I64/U64/Float32/Float64 解码、bit-string 截断与成功、
      date_time 成功、compact-array 截断与成功、序列子项编码失败、bit-string/
      compact-array 编码。
    - HDLC：4 字节地址 Lower 越界、地址域 5 个继续字节、RR 的 P/F、未知控制域
      兜底、组帧 dest/src 地址错误、FrameLen 长度越界、ParseRaw 结束标志错位、
      Parse 的缺控制域/缺 HCS/无信息域长度非 7/缺 FCS/坏 FCS。
    - Reader：噪声前缀裁剪、缓冲上限、底层 `ReadFull` 错误上抛。
    - objects：`itoa` 的 0 与负数、`normalizeOBIS` 的非法输入。

    变异体验证（56 个变异体）：51 个各自变红、还原复绿，覆盖上列全部分支；
    其中两处因「跳过检查后会被后续同类错误/范围检查兜住」而先呈 NOT_CAUGHT，
    已把对应断言收紧到**具体错误文案/合法前 4 字节样本**后转 CAUGHT
    （conf-tag、date-len）。余下 5 个 NOT_CAUGHT 经逐一核对为**非测试缺口**：

    - 3 处结构性死代码：`axdr.go` `Value.String` 的 default（`Kind()` 只产出被
      switch 全数覆盖的 0..10）、`dlms.go` `DecodeAddress` 的 `len(b)<n`
      （循环出口必 `n<=len(b)`）、`io.go` `Reader.Next` 的 `consumed` 越界守卫
      （`ParseRaw` 的非 `ErrIncomplete` 错误 `consumed` 恒在 `[1,len]`）。
    - 2 处等价变异：`date` 的年/月/日 0xFF 未指定判断被紧随其后的范围检查完全
      兜住；`Parse` 里 dest 地址的错误守卫被 src 的同一守卫兜住（dest 失败时
      `dn=0`，src 从同位置重读同样的字节、报同样的错），去掉任一无可观测差异。

    无来源可佐证的行为一律未伪造；死代码与等价变异如实记录。包总覆盖率
    **92.8%→99.7%**，`-race` 与四平台交叉编译通过。

  - **`codec/mbus` M-Bus 编解码边角补强（质量补强，93.4%→98.8%）**：
    mbus 包按 EN 13757-2/3 实现四种链路帧（E5 ACK/10 短帧/68 长帧/68 控制帧）、
    校验和、自描述记录（DIF+DIFE…/VIF+VIFE…）与值解码。既有测试钉住了两端金帧、
    往返、固定结构、VIF 表与 Reader 主路径，但 **编码侧的 Raw/文本/整数/REAL 各
    宽度、VIFE 多扩展位、组数据域的头部/记录错误上抛与超长拒绝、BCDID 补零与
    超位；链路层的短帧结束符/校验和、长帧头第 4 字节与长度下界、FrameLen 未知
    起始符；Record 解析的 DIFE/VIF/VIFE 各种截断、自定义 VIF 缺长度/越界、变长
    记录缺 LVAR 与 C/E 段非法数字、厂商记录、固定结构 BCD 解码失败；应答分派的
    PRM/可变头/固定长度错误与固定结构状态字应用错误；decodeBCD/decodeBCDDigits
    长度守卫、厂商标识长度与字母表守卫；FindRecord 的 `r:` 非法序号/缺少物理量名、
    parseNonNeg 过大** 未逐一覆盖。补 `mbus_extra_test.go`（复用既有
    `mustHex`/`frameLong`/`fakeStream`/`encodeU16` 等辅助）：

    - encode：Raw 自动选变长与 LVAR 一致性校验、文本长度上限与写出、REAL 宽度、
      BCD 编码、整数自动选宽与非法宽度拒绝、多 VIFE 扩展位；BuildVariableData
      的表号越界/记录编码失败/数据域超 249 上抛；BCDID 补零与超 8 位拒绝。
    - 链路层：短帧结束符与校验和错误、长帧第 4 字节与长度 <3 错误、FrameLen
      未知起始符返回 `ok=false`。
    - Reader：缓冲上限（缓冲区超过上限）与底层 `ReadFull` 错误上抛。
    - record：头不足 12 字节、DIFE/VIF/VIFE 截断与超 10 个、自定义 VIF 缺长度/
      越界、变长记录缺 LVAR、可变结构厂商记录（VendorData）、date-time 成功、
      C 段坏 BCD 与 E 段宽二进制退回原始字节、固定结构坏 BCD 计数器、固定
      J 族功率单位；FindRecord 的 `r:x`/`@3`、parseNonNeg 超 1<<20。
    - response：CheckResponse 的 PRM 拒绝（用 PRM=1 且 Function=RSP_UD 的帧，
      避免被下游功能码检查兜住）、可变头太短、固定结构长度错、固定结构状态字
      应用错误。
    - values：`decodeBCD`/`decodeBCDDigits` 的长度守卫、`ManufacturerCode`
      的长度与字母表守卫。

    变异体验证（44 个变异体）：35 个各自变红、还原复绿；`mb/master-prm` 最初
    用真实 REQ_UD2 控制码（Function≠RSP_UD）时被下游功能码检查兜住而呈
    NOT_CAUGHT，改为 PRM=1 且 Function=RSP_UD 的帧后转 CAUGHT。余下 9 个
    NOT_CAUGHT 经逐一核对均为**结构性死代码**，与测试无关：

    - `encode.go` `EncodeRecord` 的 `len(r.Raw)<1`（进入该分支时 `Raw` 必非空）、
      `neededDIFEs` 的 `n>10`（storage uint32/tariff uint16/subunit byte 位宽使
      循环最迟在 n=8 返回）；
    - `io.go` `Reader.Next` 的 `consumed<=0` 守卫（`Parse` 的非 `ErrIncomplete`
      错误 `consumed` 恒 ≥1）与 `ErrIncomplete` 分支的 `consumed>0` 裁剪
      （`Parse` 的 `ErrIncomplete` 恒 `consumed=0`）；
    - `record.go` `parseRecord` 对 `difDataLen` 错误的转发与 `difDataLen` 的
      default（`DataField` 恒为 `b[0]&0x0F`，函数对 0..0x0F 全部有定义）；
    - `response.go` `trimFloat` 的 `s==""||s=="-"`（整数部分至少一位，去尾零后
      最小为 "0"/"-0"）；
    - `vif.go` `LookupVIF` 的 manufacturer/兜底返回与 `primaryVIF` 的 false 返回
      （`primaryVIF` 对 base∈0..0x7F 全部命中）。

    无来源可佐证的行为一律未伪造；死代码如实记录。包总覆盖率 **93.4%→98.8%**
    （剩余 24 语句即上述死代码），`-race` 与四平台交叉编译通过。

  - **`codec/enip` EtherNet/IP 封装层与 CIP 边角补强（质量补强，93.8%→99.2%）**：
    enip 包实现封装头（24 字节）、CPF 条目、CIP 请求/应答、EPATH、标签读写与
    Multiple Service，以及 Class 3 显式连接（Forward Open/Close、SendUnitData、
    分片读写）。既有测试钉住了两端金帧与往返、主路径错误，但**封装状态兜底文本、
    RRData/SendUnitData 对 CPF 错误的转发、BuildReadTag 的标签错误上抛、STRUCT
    应答结构句柄缺失、写分片应答的服务码归类、Multiple 偏移溢出/非单调、复合
    类型文本、无符号整型别名、Message Router 路径、Forward Open 的连接路径过长
    与尺寸为 0、Forward Open 应答服务码不符、Forward Close 应答校验、SendUnitData
    的多地址/地址长度/缺数据条目、分片读写的标签与元素数守卫** 未逐一覆盖。补
    `enip_extra_test.go`（复用既有 `BuildCPF`/`Reply` 等辅助，不引第三方）：

    - 封装/CPF：`EncapsulationStatusText` 未知码返回兜底文本（且已知码各归其位）；
      `ParseSendRRData` 把 CPF 结构错误（头不足 8 字节、条目长度越界）原样上抛。
    - EPATH/类型：`LogicalPath` 的 8/16 位编码与越界拒绝；`TypeText` 的 STRUCT/
      ARRAY；`ParseTypeName` 的 uint/uint16→UINT、udint/uint32→UDINT 别名。
    - 标签服务：`BuildReadTag` 对空标签/控制字符错误上抛；`parseTagData` 的
      STRUCT（0x02A0）正例与结构句柄缺失拒绝；`ParseWriteTagReply` 在服务为
      0x53 且状态非 0 时把 StatusError.Service 归为 ServiceWriteFrag。
    - Multiple：`BuildMultiple` 嵌入请求总长超过 16 位偏移能力时拒绝（偏移溢出）；
      `ParseMultipleReply` 起始偏移已越过偏移表但后一条向前倒退的「非单调」拒绝。
    - Class 3：`MessageRouterPath` 逻辑路径；`BuildForwardOpen` 连接路径 >255 字与
      连接尺寸为 0 的拒绝；`ParseForwardOpenReply` 服务码不符拒绝 + Large 服务接受；
      `ParseForwardCloseReply` 成功/失败两路；`ParseSendUnitData` 对 CPF 错误的
      转发、多个连接地址条目、地址长度非 4、缺数据条目；`BuildReadTagFrag` 空标签
      上抛；`BuildWriteTagFrag` 元素数为 0 与空标签两道守卫。

    变异体验证（27 个变异体）：23 个各自变红、还原复绿。余下 4 个 NOT_CAUGHT 经
    逐一核对均为**结构性死代码**，与测试无关：

    - `enip.go` `LogicalPath` 的 32 位 `default` 分支：入参已被 `0..0xFFFF` 的
      守卫限死，`v > 0xFFFF` 不可达；
    - `enip.go` `BuildMultiple` 对 `LogicalPath(0x02,0x01)` 错误的转发、以及
      `connected.go` `BuildForwardOpen`/`BuildForwardClose` 对
      `ConnectionManagerPath()` 错误的转发：`LogicalPath` 对固定常量永不返回错误。

    无来源可佐证的行为一律未伪造；死代码如实记录。包总覆盖率 **93.8%→99.2%**
    （剩余 4 语句即上述死代码），`-race` 与四平台交叉编译通过。

  - **`codec/sl651` 水文监测数据遥测站（SL 651）报文边角补强（质量补强，94.4%→99.0%）**：
    sl651 包实现 SL 651 的报文分帧（Reader）、结构解析（Parse）、报文体编解码
    （标准/链路维持/均匀时段报）、附录 C 的 131 项要素表与批量要素分段。既有
    测试钉住了金帧、编码器↔解析器往返、时间字段解码与典型错误，但**构造器边界
    （可变长引导符类无默认宽度、表外引导符）、批量要素的分段对齐与段越界、
    各报文中坏 BCD / 长度不足 / 尾部残缺 / 零宽要素、Reader 分帧截断、IsResponse
    的查询应答口径**未逐一覆盖。补 `sl651_more_extra_test.go`（复用既有
    `Builder`/`goldenFrames`/`mockStream`，不引第三方）：

    - 构造器：`NewField`/`NewFieldSeries` 对长度不可推导的引导符类（人工置数 F2H）
      报「无默认宽度」；`NewFieldRaw`/`NewFieldSeries` 对表外引导符报
      `ErrUnknownGuide`；`BuildEvenReport` 要素值宽度与声明不符时 `encodeField`
      报 `ErrWidth`。
    - 批量要素：`Slots` 的 value 下标越界、非整数倍段（DRZ1 3 字节）；`slot` 段下标
      越界；`SlotBytes` 段越界；`SlotNumber` 对非 HEX 要素的坏 BCD 报错。
    - 查找：`LookupGuide` 小写十六进制两位写法（"3A"）命中表内引导符。
    - 分帧：`Reader` 起始符后头部读失败的截断；`Parse` 的 SYN 起始但整帧不足。
    - 报文：标准报的发报/观测时间坏 BCD、尾部孤立字节落 `Rest`、零宽要素
      `ErrBadElement`；链路维持报正文过短、发报时间坏 BCD；均匀时段报的地址标识
      错、发报/观测时间坏 BCD、时间步长码/要素位置的非法引导符；
      `IsResponse` 的自报/查询应答/表外功能码三态。

    变异体验证（33 个变异体）：23 个各自变红、还原复绿。余下 10 个 NOT_CAUGHT
    经逐一核对，**6 个为结构性死代码**，**4 个为被后续守卫掩盖的等价变异体**，
    均与测试无关：

    - 死代码：`build.go` `BuildXxx` 的 `GuideInfo(GVT)` 失败（GVT 恒在表内）；
      `io.go` Reader 里 `Parse` 的 `ErrShort`（Reader 按长度恰好读满整帧，Parse
      不会短）；`report.go` `parseHead` 的长度检查（两处调用方都已先校验 headLen）；
      `report.go` 均匀时段报时间步长码宽度检查（GDR 是固定 3 字节，宽度恒为 3）；
      要素宽度检查（`ParseField` 已保证宽度 > 0）；循环后残留 `Rest`（长度已校验
      为宽度的整数倍，循环必然吃尽）。
    - 等价变异体：`elements.go` `SlotBytes` 的 nil 保护（`append([]byte, nil...)` 即
      nil，去掉守卫返回值不变）；`report.go` 标准报尾部孤立字节（长度 < 2 落入
      `ParseField` 的 `ErrShort` 守卫，同样把剩余字节放进 `Rest`，两条路径结果
      一致）；均匀时段报时间步长码/要素字段的错误转发（步长被随后 `Guide!=GDR`
      检查接住、要素被随后宽度检查接住，都回落到同一个 `ErrBadReport`）；
      `NewFieldSeries` 的宽度 0 检查（被逐值宽度检查接住，同样报 `ErrBadElement`，
      已用错误文案断言区分）。

    无来源可佐证的行为一律未伪造；死代码如实记录。包总覆盖率 **94.4%→99.0%**
    （剩余 6 语句即上述死代码），`-race` 与四平台交叉编译通过。

  - **`codec/snmp` SNMPv1/v2c/v3 编解码边角补强（质量补强，93.8%→99.3%）**：
    snmp 包实现 BER 基础类型、OID、社区制 v1/v2c 报文、USM（认证/加密）、
    v3 的 msgGlobalData/USMSecurityParameters/ScopedPDU 与 Report 分类。既有测试
    钉住了金帧、往返、篡改检测与典型错误，但**BER 长度字段截断、encodeOID 短弧、
    Build 的版本拒绝、varbind 上限、PeekVersion/Parse 的各类 TLV 截断与尾部多余
    字节、GetBulk 缺字段、varbind 名称/值错误、DES 解密的 privParameters 长度、
    v3 组帧/解帧与 USM 参数/摘要/零化/解密/ScopedPDU 的防御分支、负向时间漂移**
    未逐一覆盖。补 `snmp_more_extra_test.go`（复用既有 `appendTLV`/`encodeInt`/
    `testKeys` 等辅助，不引第三方）：

    - BER/OID：`length()` 长度字段声明超过剩余字节的拒绝；`encodeOID` 少于两弧
      直接返回 nil。
    - v1/v2c：`Build` 拒绝 v3；`encodePDU` 的 varbind 上限；`PeekVersion` 的内部
      TLV 截断、版本标签类型错误、空 INTEGER；`Parse` 的超长报文、版本/community/
      PDU 的 TLV 截断与类型错误、PDU 后多余字节；`parsePDU` 的 GetBulk 缺
      max-repetitions、varbind 列表后多余字节；`parseVarbind` 的名称截断、OID
      解码错误、值类型不支持；`encodeVarbind` 的 OID 校验失败。
    - USM：DES 解密要求 privParameters 恰 8 字节。
    - v3：`BuildV3` 的加密失败/USM 编码失败/头部编码失败/构建失败/摘要失败转发；
      `encodeHeaderData` 的 msgMaxSize 越界；`encodeUSMParams` 的负 engineBoots/time；
      `decodeUSMParams` 的字段截断、越界、尾部多余字节；`ParseV3` 的超长报文、
      版本/globalData/securityParameters 的 TLV 截断、msgData 后多余字节、加密标志
      与明文 SEQUENCE 不符；`decodeHeaderData` 的 msgSecurityModel 越界与尾部多余
      字节；`VerifyV3` 的零化失败/摘要失败转发；`zeroAuthField` 的空参数/找不到/
      重复出现；`indexOfBytes` 的空 needle 与超长 needle；`DecryptScopedBytes` 的
      错误与 DES 填充剥离；`DecryptScoped` 的明文直通与解密失败；`trimBERSequence`
      的 TLV 截断；`ParseScopedPDU` 的顶层/字段/PDU 截断；方法版 `ParseScopedPDU`
      错误转发；`BuildScopedPDU` 的 PDU 编码失败；`ReportKind.Hint` 的未识别兜底；
      `CheckTimeWindow` 的负向漂移取绝对值。

    变异体验证（67 个变异体）：59 个各自变红、还原复绿。余下 8 个 NOT_CAUGHT 经
    逐一核对均为**结构性死代码**，与测试无关：

    - `oid.go` `decodeOID` 的「少于两弧」收尾：非空输入每条完整子标识符至少产生
      两弧，`len(out) < 2` 不可达；
    - `usm.go` `authDigest` 的 `len(sum) < n`：各算法 DigestLen 都 ≤ 对应 hash 输出；
    - `usm.go` `encryptScoped`/`decryptScoped` 里 `des.NewCipher`/`aes.NewCipher` 的
      错误：密钥长度恒为 8/16/24/32 字节，永不返错；
    - `v3.go` `BuildV3` 第二次 `encodeUSMParams` 的错误：入参与第一次完全相同；
    - `v3.go` `trimBERSequence` 的 `r.off > len(b)`：`tlv` 成功即保证不越界。

    无来源可佐证的行为一律未伪造；死代码如实记录。包总覆盖率 **93.8%→99.3%**
    （剩余 8 语句即上述死代码），`-race` 与四平台交叉编译通过。

  - **`codec/iec61850` MMS/数据结构两层的畸形输入路径补强（质量补强，94.5%→99.3%）**：
    iec61850 包按 ISO 9506（MMS）/8823（表示）/8327（会话）/8650（ACSE）逐层封套
    读写读、写、模型浏览、变量属性、Initiate 与关联建立。既有测试钉住了金帧、
    组帧↔解帧往返与典型错误，但**大量「解析到一半发现帧坏了」的防御分支**——BER
    截断、长度越界、整数过宽、类型不符、结构体里塞了非预期标签、splitConfirmed 的
    invokeID/服务体解不开、EncodeTypeSpec 遇上无法编码的子类型、会话/表示/关联
    三层在畸形载荷下的就地报错——没有被走到。补 `iec61850_more_extra_test.go` 与
    `iec61850_more_extra2_test.go`（复用包内 `appendTLV`/`contextTag`/`encodeUnsigned`/
    `ConfirmedRequest` 等辅助，不引第三方，畸形帧全部手工拼字节、不复用被测代码）：

    - 数据结构：`DecodeData` 的 BER 截断/未知标签/数组子元素错误；`ToValue` 的
      unsigned 超 int64 上限、结构体/数组无标量、BCD 未知类型；`ValueFromData` 透传
      错误；`DecodeTypeSpec` 的 bit-string/integer/unsigned/octet/visible/mms-string
      宽度参数 9 字节过宽、floatingpoint(0xA7) 内容解不开/含非 INTEGER、数组元素与
      元素类型递归失败、结构体内容/组件列表截断、非组件标签跳过、未知类型标签。
    - MMS PDU：`DecodeObjectName` 的截断/未知标签/域内缺 part/域列表截断；
      `ParseInitiateResponse` 的截断与 calling/called 为空、detail 解析失败被静默忽略；
      Read/Write/GetNameList/VarAccessAttrs 各 parser 的 splitConfirmed 失败、外层循环
      截断、`!isContext continue`、listOfVariable/listOfData/名字列表内部截断、
      ObjectName 畸形、失败项缺错误码、TypeSpec 畸形；`BuildReadRequest` 无变量、
      `BuildVarAccessAttrsResponse` 编码 named 失败；`EncodeTypeSpec` 的 array 元素/
      structure 组件为 named 的递归失败；`ParseConfirmedError` 的截断与 invokeID 前导
      0xFF；`ParseReject` 的服务体截断、rejectedPDU 畸形回退、多字节 TLV 逐层剥离；
      `splitConfirmed`/`ConfirmedInvokeID`/`MMSServiceTag` 的外层截断、invokeID 越界、
      缺服务体（用 `errors.Is(ErrTruncated)` 锁死来源，避免被下游守卫掩盖）。
    - 会话/表示/关联：`BuildSessionConnect`/`BuildSessionAccept` 的 body 超 liLongMax、
      `BuildSessionAccept` 缺省选择子；`ParsePresentation` 的 CP/normal-mode-params/
      context-list/context 项/用户数据/AB 各层截断（context-list 截断按约定静默忽略、
      不判整条 CP 失败）；`UnwrapData` 的会话/表示层截断、表示层 AB、无用户数据；
      `ParseRelease` 的会话层截断；`ParseConnectResponse` 的表示层截断、ACSE 截断、
      AARE 被拒（断言错误文案含 "rejection"、用 `errors.Is` 区分截断来源）。

    变异体验证（25 个变异体，全部落在上面新增用例覆盖的守卫上）：**25 个各自变红、
    还原复绿**，无等价变异体、无可疑漏网。剩余未覆盖率均为结构性死代码，如实记录、
    未强行凑覆盖：

    - `address.go` `SplitMMSName` 的 `len(parts)==0`：`strings.Split` 至少返回 1 元素；
    - `association.go` `BuildConnectPDU` 三处 builder 错误转发（默认参数下
      `BuildAARQ`/`BuildPresentationConnect`/`BuildSessionConnect` 恒不返错）；
    - `association.go` `ParseConnectResponse` 的 `reason == ""`：`ACSEReason` 仅在
      Accepted 时返回空，而该分支只在 `Result != Accepted` 时进入，不可达；
    - `association.go` `WrapData`/`BuildReleasePDU`/`BuildAbortPDU`/`BuildReleaseResponse`
      的 builder 错误转发（`BuildPresentationUserData(ACSE)`/`BuildPresentationAbort`
      恒不返错）；
    - `ber.go` `parseLength` 的 `v > maxBERLength`：长形式宽度上限 3 字节，最大可表
      示值恰为 0xFFFFFF == 上限，永不超出；
    - `presentation.go` `BuildPresentationAbort` 的 `BuildPresentationUserDataACSE`
      错误转发（恒不返错）；
    - `session.go` `ParseSPDU` 的 DT `len(b) < 4`：`isDataSPDU` 返回真已蕴含
      `len(b) >= 4`。

    无来源可佐证的行为一律未伪造；死代码如实记录。包总覆盖率 **94.5%→99.3%**
    （剩余 12 语句即上述死代码），`-race` 与四平台交叉编译通过。

  - **`codec/toledo` 称重仪表 ASCII 连续输出的数值段边角补强（质量补强，94.9%→98.1%）**：
    toledo 包实现梅特勒-托利多（Toledo）ASCII 连续输出 `ST,GS,+00149.0kg` 的分帧
    （Reader）、三段式解析（Parse）与格式化。既有测试钉住了正常帧、掩码、双单位、
    连续帧与收帧诊断计数，但数值段还有三类少见输入没走到：**超出 float64 范围的
    超长数字、省略正号的无符号数值、掩码占位里没有任何符号字符**；收帧层的
    `Buffered` 诊断方法也没有调用点。补 `toledo_more_extra_test.go`（全部走公开
    的 `Parse`/`Reader` 接口，不直接改内部状态）：

    - `Parse` 的数值段超出 float64 范围：`parseValue` 里 `strconv.ParseFloat`
      返回 `ErrRange`，应判为错误而不是把 `+Inf` 当有效重量。
    - `signOf` 无显式符号时扫到第一个数字即按 +1（`149.0kg`）。
    - `signOf` 掩码占位里无符号/数字时落到末尾默认 +1（`MASK`）。
    - `Reader.Buffered` 在新建与取帧后均为 0。

    变异体验证（6 个变异体）：4 个按预期变红/不变。另外 2 个 NOT_CAUGHT 经核对为
    结构性死代码，与测试无关：

    - `io.go` Next 的 `if start > 0` 前缀跳过：`Next` 用 `ReadFull(1)` **逐字节**读，
      `buf` 里不可能出现「非帧起点前缀 + 后面某个帧起点」，`start` 恒为 0 或 <0；
    - `io.go` Next 的 CRLF 一并消费（`adv++`）：逐字节读时 CR 与 LF 不会同时处于
      `buf`，CR 到达即切帧、LF 留到下一次 `Next` 才读入，该条件永不成立。

    另有一个**可达但等价**的变异体：`signOf` 里「命中数字/小数点返回 +1」删掉后会
    落到末尾同样的 `return 1`，结果一致（该行仍被执行覆盖，只是行为不可区分）。

    无来源可佐证的行为一律未伪造；死代码/等价变异体如实记录。包总覆盖率
    **94.9%→98.1%**（剩余 7 语句即上述两处死代码），`-race` 与四平台交叉编译通过。

  - **`codec/fins` 欧姆龙 FINS 请求帧与错误文案边角补强（质量补强，96.1%→100%）**：
    fins 包实现欧姆龙 FINS 帧的组帧（BuildCommand/BuildResponse）、解析（Parse）、
    FINS/TCP 封装头（ParseTCPHeader）与结束码/封装层错误文案。既有测试钉住了节点号
    握手金帧、内存读写边界、响应帧与结束码分类表，但还有几处少见输入没走到：
    **Parse 的请求帧分支（ICF 无应答位）、EndCodeText 里仅出现在响应结束码的文案、
    TCPError.Comm、ParseTCPHeader 对错误 magic 的拒绝**。补
    `fins_more_extra2_test.go`（全部走公开的 Parse/EndCodeText/TCPError/ParseTCPHeader
    接口，不直接改内部状态）：

    - `Parse` 请求帧：`CommandHeader` 不带应答位时，`Data` 应原样保留第 12 字节起的
      全部负载（请求帧无 2 字节结束码），`EndCode` 保持 0。
    - `EndCodeText` 的 0x0000（normal completion）、0x0301（destination node not in
      network）、0x1001（command too long）、0x1002（command too short）文案。
    - `TCPError.Comm`：封装层错误码一律源于链路，恒返回 true（质量码归 comm_error
      而非 bad，避免运维去查点表）。
    - `ParseTCPHeader` 的坏 magic：长度字段合法时，前 4 字节非 "FINS" 仍应被拒绝。

    变异体验证（7 个变异体，逐一落在上面新增用例覆盖的代码块上）：**7 个各自变红、
    还原复绿**，无等价变异体、无漏网。本轮覆盖块全部可达，无死代码需要记录。包总
    覆盖率 **96.1%→100%**，`-race` 与四平台交叉编译通过。

  - **`codec/coap` 选项/URI/link-format 边角补强（质量补强，96.4%→99.7%）**：
    coap 包实现 CoAP 报文编解码（Encode/Decode）、选项扩展字节、Block 选项、
    URI 拆分（SplitURI）、主机端口归一（HostPort）与资源发现格式（ParseLinkFormat/
    parseQuoted）。既有测试钉住了金帧、选项扩展排序、Block、SplitURI/HostPort 的
    常见写法与 link-format 的引号转义。补 `coap_more_extra_test.go`（全部走公开
    接口，不改内部状态）：

    - `Encode` 的选项值超过编码上限（14 + 65535）时拒绝，而不是把长度截断成错的。
    - `Decode` 的选项扩展字节在 nibble==14（需 2 字节）但报文不足时截断报错。
    - `SplitURI` 对「带多个冒号却不是 IPv6 方括号字面量」的坏主机拒绝（`coap://::1/a`）。
    - `ParseLinkFormat` 的尾部空项（剥掉尾随逗号后 `s == ""` 即 break）、无值标志
      参数（`;obs` 的 `eq < 0`）、无分隔符的裸值（`;ct=40` 的 `cut < 0`）。
    - `parseQuoted` 的悬空转义（引号串以 `\` 结尾）。
    - `HostPort` 的「只有方括号、没有主机」（`[]`）拒绝，而不是拼出 `:5683`。

    变异体验证（8 个可达覆盖块）：**8 个各自变红、还原复绿**，无等价变异体、无漏网。
    剩余 1 处未覆盖为结构性死代码，如实记录、未凑覆盖：

    - `coap.go` `parseQuoted` 的 `!strings.HasPrefix(s, "\"")`：该函数唯一调用点在
      `ParseLinkFormat` 里，且被 `strings.HasPrefix(rest, "\"")` 守卫，进入时首字符
      必为引号，该分支不可达（变异后测试仍绿，确认等价）。

    无来源可佐证的行为一律未伪造；死代码如实记录。包总覆盖率 **96.4%→99.7%**
    （剩余 3 语句即上述死代码），`-race` 与四平台交叉编译通过。

  - **`codec/textval` 文本值选择与类型守卫边角补强（质量补强，96.7%→98.3%）**：
    textval 包实现 JSON 载荷的路径选择（Select/JSONValue/leafText/splitSelector）、
    文本到平台值的解码（Decode/Guess）、数值范围校验（CheckRange）与格式化/编码。
    既有测试钉住了常见选择路径、bool/数值/字符串解码、范围校验与不可表示值的拒绝。
    补 `textval_more_extra_test.go`：

    - `Select` 把下标 `[i]` 作用在「不是数组」的值上（`{"a":1}` 取 `a[0]`），应报
      「not an array」而非落到后面的「越界」错误（用错误文案锁死来源，避免被下游守卫掩盖）。
    - `Decode` 的未知类型守卫：能解析成数值却不在已知类型表里的 `dataType`（`nope`）
      报「unknown data type」，而不是悄悄按 float64 存下去。

    变异体验证（4 个变体，2 可达 + 2 死块）：2 个可达块各自变红、还原复绿；2 个
    NOT_CAUGHT 经核对为结构性死代码，如实记录、未凑覆盖：

    - `textval.go` `leafText` 的 `json.Marshal(x)` 错误分支：`x` 恒为已解码的 JSON
      值（`map[string]any`/`[]any`），`json.Marshal` 对其不会失败；
    - `textval.go` `splitSelector` 的 `name == "" && idx == nil`：`idx == nil` 时
      `name == part`，而 `part == ""` 已在上一步 `continue`；`name == ""` 只可能在
      方括号下标 `part[:i]`（i==0）时成立，那同时也会置 `idx`，故该组合不可达。

    无来源可佐证的行为一律未伪造；死代码如实记录。包总覆盖率 **96.7%→98.3%**
    （剩余 2 语句即上述死代码），`-race` 与四平台交叉编译通过。

  - **`codec/value` 数值解码守卫边角补强（质量补强，96.7%→98.9%）**：
    value 包是各协议共用的「字节 ↔ 模型值」收口：字序重排（Reorder）、按类型解码
    （Decode）、编码前范围校验（checkRange/Encode）与 BCD 编解码（decodeBCD/
    encodeBCD）。既有测试钉住了往返、短输入拒绝、字符串/字节、越界/带小数/NaN/Inf
    拒绝与边界值放行。补 `value_more_extra_test.go`：

    - `Decode` 的 unsupported dataType 守卫：零宽的 `TypeBool` 能通过长度检查落到
      末尾 switch，Decode 不处理 bool，应报错而不是返回空值。
    - `decodeBCD` 的非法半字节校验：既有 `TestInvalidBCDIsRejected` 用单字节 `0x1A`
      其实在「BCD16 需 2 字节」的长度检查处就失败了、根本没进 `decodeBCD`；这里用
      2 字节（`1A 00` 与 `A1 00`，分别高/低半字节非法）把非法半字节真正送到逐位校验。

    变异体验证（3 个变体，2 可达 + 1 死块）：2 个可达块各自变红、还原复绿；1 个
    NOT_CAUGHT 经核对为结构性死代码，如实记录、未凑覆盖：

    - `value.go` `Encode` 末尾的 `default: unsupported write type`：其前面
      `if n <= 0 { return unsupported write type }` 已挡掉所有宽度 ≤0 的类型，而
      `n > 0` 的类型集合（Int16..BCD32）与 switch 的 case 完全重合，default 不可达。

    无来源可佐证的行为一律未伪造；死代码如实记录。包总覆盖率 **96.7%→98.9%**
    （剩余 2 语句即上述死代码），`-race` 与四平台交叉编译通过。

  - **`sim/finsmem` FINS 从站内存模型补测（质量补强，0%→99.1%）**：
    finsmem 是 FINS 的内置从站侧实现：一块按内存区索引的字表，加上「收到一帧
    FINS 请求 → 返回一帧 FINS 应答」的处理逻辑，供 FINS/TCP 与 Host Link 两个
    从站复用。原包没有任何测试。新增 `finsmem_more_test.go`（外部测试包，仅用
    公开 API New/SetWord/GetWord/SetBit/GetBit/Respond，并用 finscodec.Parse 解析
    应答，不碰内部状态）：

    - 字表/位表的有效与非法参数：未知区、负地址、超 0xFFFF 地址、越界位（0..15）、
      别名 D 与大小写命中同一块表。
    - Respond 的错误码与真 PLC 一致：未定义命令 0x0401、短数据 0x1002、未知区码
      0x1101、零计数 0x1102、bit>15 与地址越界 0x1103。
    - 读：字读/位读成功、字/位计数超限与地址越界。位读用「从 bit14 起跨字读 4 位」
      覆盖 pos≥16 的跨字路径。
    - 写：字写/位写成功、位写清位、位/字长度不符 0x1002、字计数超限与字/位越界
      0x1102/0x1103、跨字位写（bit14 起 4 位 → word0 高两位、word1 低两位）。

    变异体验证（21 个变体，20 可达 + 1 死块）：20 个可达块各自变红、还原复绿，无
    等价变异体、无漏网。剩余 1 处未覆盖为结构性死代码，如实记录、未凑覆盖：

    - `finsmem.go` `handleWrite` 的 `len(req.Data) < 6` 守卫：`Respond` 在处理
      前已先判同一条件并返回 0x1002，再分发到 handleWrite，故该守卫不可达（变异后
      测试仍绿，确认等价）。

    无来源可佐证的行为一律未伪造；死代码如实记录。包总覆盖率 **0%→99.1%**
    （剩余 1 语句即上述死代码），`-race` 与四平台交叉编译通过。

  - **`driver/facon` 永宏 FACON 主站驱动补测（质量补强，0%→98.6%）**：
    该驱动把 FACON 的「位区按点号、字区按字号」两套地址空间接到统一点位模型上，
    含多帧/多段拆分、bool 取位、错误码与质量码映射。原包没有任何测试。新增
    `driver_test.go` 与 `driver_more_test.go`（包内测试，可直测私有函数），走
    「真 TCP + 内置 `sim/facon` 从站」回环，并用脚本化链路注入内置从站不会产生、
    但现场会出现的异常应答（字数/位串不符、LRC 错、错误码、站号错位、命令回显
    不符），另用一个可中途拔线的 TCP 代理模拟建链后断线：

    - 建链/探活：站号缺省 1 与越界拒绝、`gap` 选项解析、TCP 缺地址/udp 拒绝、
      D0 探活成功、站号不符表现为超时、关闭连接的探活报断链。
    - 读：字读/float32/位区按字（W 前缀）/字区 bool 取位、混区在本地拒绝、
      位区带 bit 后缀拒绝、负地址/未知区、多帧（100 字拆两帧）与多位段
      （300 点拆 256+44）、帧间静默、可取消上下文、空 span、逐点解码错误、
      链路失败整轮中止、多帧断链时未尝试帧的点位仍标失败。
    - 写：字写/float32 写/位写、字区 bool 写拒绝、位区 bit 后缀写拒绝、
      越界值、超 64 字、负地址、未知区、非定长类型（string）拒绝、链路断链
      与关闭连接。
    - 事务与分类：`exchange` 采用 ctx 截止时间（用记录链路断言）、静默期取
      消、`readError`/`checkStation`/`checkEcho`/`classify`/`qualityOf`/
      `isTimeout` 各分支，含错误码 '4'→不支持、'5'→权限、未知码→协议等。

    变异体验证（80 个变体，73 可达/有语义 + 7 死码/等价）：73 个各自变红、
    还原复绿；剩余 6 处未覆盖为结构性死代码或等价分支，如实记录、未凑覆盖：

    - `driver.go` `Probe` 的 `facon.Lookup("d")` 失败守卫：D 区在查找表里恒
      存在，不可达。
    - `Read.countGood` 中「质量非 good 但 err 为 nil」的兜底：样本只会是
      「成功 + good」或「err 非 nil」，无该来源，不可达。
    - `readWordSpan` 中「帧既未读也未失败」的内部错：未尝试帧只可能由链路
      失败 break 造成，此时 firstErr 已非 nil，不可达。
    - `writeWords` 的 `words <= 0` 归一：`reqWords` 恒返回 ≥1，不可达。
    - `reqWords`/`pointWords` 末尾 `return 1`：`DataType.Registers()` 恒 ≥1，
      永不落到此处，不可达。
    - `Read` 末尾 `firstSampleErr = firstErr` 在可触发输入下两边同为 nil，
      属等价分支。

    包总覆盖率 **0%→98.6%**（436 语句剩 6 语句即上述死码/等价），
    gofmt/vet、`-race`、四平台（linux/amd64、linux/arm64、windows/amd64、
    darwin/arm64）交叉编译通过。

  - **`driver/keyence` 基恩士 KV 系列主站驱动补测与缺陷修复（质量补强，0%→98.4%）**：
    该驱动把 KV 上位链路的继电器平面编号（通道×100+位号）、字区多档宽度
    （16 位 `.H`/32 位 `.D`/64 位 2×`.D` 低字在前）、错误码→错误分类接到统一
    点位模型上，含多帧/多段拆分、bool 取位、强制置位/复位、写闸门。原包没有任何
    测试。新增 `driver_test.go` 与 `driver_more_test.go`（包内测试，可直测私有
    函数），走「真 TCP + 内置 `sim/keyence` 从站」回环，并用可编程链路/可拔线
    TCP 代理注入内置从站不会产生、但现场会出现的异常应答（错误码、坏帧、字数
    不符、中途断线、写失败、读超时、静默期取消），覆盖建链/选项/握手、空 span/
    混区/未知区、三类错误码分类、`exchange` 的 deadline/断线、以及纯函数
    `widthClass`/`relayFlat`/`qualityOf`/`isTimeout`/`classify`。

    **修复真实缺陷**：`readWordSpan` 原用 `record(driver.RawSample{}, err)` 追加
    一个空样本（`Err=nil`、`Quality=""`）来携带错误，导致 `countGood` 把整轮
    失败误判为「有成功点」、`PartialReadError` 返回 nil，并向上泄漏一个
    `PointID` 为空的假样本。改为 `setErr(err)` 只记错误、`out=append(out,s...)`
    只收真实点位样本，并新增 `TestReadWordErrorLeaksNoPhantomSample` 钉住该回归。

    变异体验证（98 个变体，90 可达/有语义 + 8 死码/等价/冗余）：90 个各自变红、
    还原复绿；剩余 8 处未覆盖为结构性死代码或等价/冗余分支，如实记录、未凑
    覆盖：

    - `driver.go` `Probe` 的 `keyence.Lookup("dm")` 失败守卫：dm 区在查找表里
      恒存在，不可达。
    - `Read.countGood` 中「质量非 good 但 err 为 nil」的兜底：样本只会是
      「成功 + good」或「err 非 nil」，无该来源，不可达。
    - `readNumericChunk` 的 `value.Decode` 错误分支：帧宽度恒 ≥ 类型字节数，
      解码错不可达。
    - `writeWords` 的非 `ErrRange` 编码错误分支：该路径只会产出 `ErrRange`，
      不可达。
    - `exchange` 的 `ParseResponse` 空 body 错误分支：收帧层已剥离帧首 CR/LF，
      空 body 从 `exchange` 不可达。
    - `probe.dm_dead`/`num.decode_dead`/`ww.nonrange_dead`/`ex.parse_dead`：
      对应上述不可达守卫。
    - `read.fallback`/`read.firstsample_continue`：连续错误样本 `Err` 相同，
      去重赋值等价。
    - `word.neg`（`readWordSpan` 负字地址守卫）：`BuildReadSeries` 亦拒绝负
      地址，两层冗余。
    - `relay.bitrange`（继电器 `bit 0..15` 守卫）：`codec.parseDevice` 对
      relay 编号恒校验 `n%100>15`（`channel*100` 是 100 的倍数），驱动层守卫
      与之完全冗余，单点仍报地址错，测试无法区分——纵深防御，如实记 NOT_CAUGHT。
    - `bw.index`（布尔字 `off-start` 索引）：现有用例布尔字均从偏移 0 起，
      `off-start==off`，等价。
    - `relay.linkfail_return`（单段即时 return）：断链时单段末尾也返回
      `firstErr`，跳过即时 return 对单段等价。

    包总覆盖率 **0%→98.4%**（450 语句剩 7 语句即上述死码），gofmt/vet、
    `-race`、四平台（linux/amd64、linux/arm64、windows/amd64、darwin/arm64）
    交叉编译通过。

  - **`driver/ineasy` 汇川 EasyNet 主站驱动补测（质量补强，1%→97.5%）**：
    该驱动把汇川 EasyNet 私有以太网协议（B 档逆向、未经真机验证）接到统一
    点位模型上，含扁平地址小端字读写、16/32/64 位多字帧、CRC16-Modbus
    定界、帧头/帧长校验、事务前静默期。原包只有 `TestMeta`，所有驱动逻辑
    均未覆盖。新增 `driver_test.go`（改写）与 `driver_more_test.go`（新建），
    走「真 TCP + 内置 `sim/ineasy` 从站」回环，并用可编程链路/可拔线代理
    注入内置从站不会产生、但现场会出现的异常应答（坏 CRC、短帧、字数不符、
    帧体中断、ctx 取消），覆盖建链/关闭/探活、空 span/空点位 span、三类错误
    码分类（地址错/超时/断链）、写闸门与类型/范围错误、`exchange` 的
    deadline/静默期/帧体读错，以及纯函数 `orderFor`/`easyOrder`/`le16`/
    `pointWords`/`reqWords`/`qualityOf`/`isTimeout`/`classify`/`errSample`/
    `writeFail`/`deadline`。

    变异体验证（54 个变体，51 可达/有语义 + 3 死码/等价/冗余）：51 个各自变红、
    还原复绿；剩余 3 处未覆盖为结构性死代码或等价/冗余分支，如实记录、未凑
    覆盖：

    - `driver.go` `readSpan` 中 `count<1` 守卫：`count=maxEnd-base` 恒 ≥1，
      不可达。
    - `read.ctx`（Read 循环层 `ctx.Err()` 守卫）：与 `exchange` 的
      `case <-ctx.Done()` 冗余——两者都在任何 I/O 前短路、都产出 ErrTimeout、
      都让整轮 span 标失败，测试无法区分。
    - `exchange` 帧体读取错误分支（`ex.rest`）：ReadFull 在错时返回 nil
      字节，去掉守卫后 raw 为空，`ParseResponse` 帧长校验同样报错（ErrLength），
      守卫与解析层冗余。

    包总覆盖率 **1%→97.5%**（203 语句剩 5 语句即上述死码/等价），`driver.go`
    零改动，gofmt/vet、`-race`、四平台（linux/amd64、linux/arm64、
    windows/amd64、darwin/arm64）交叉编译、`make check` 全部通过。

  - **`driver/vigor` 丰炜 VS 系列主站驱动补测（质量补强，1.6%→97.3%）**：
    该驱动把丰炜 Vigor 的「字设备 D/SD/R/T/C 整字读写、位设备 X/Y/M/S/SM 整点
    读写、字设备布尔点位 D.b/R.b 原子位写」接到统一模型上，含多帧/多段拆分、
    位按 8 位/字节打包、D≥9000→SD 与 M≥9000→SM 的地址重映射、DLE 转义定界。
    原包只有 `TestMeta`/`TestStationOf`。新增/改写 `driver_test.go` 与
    `driver_more_test.go`（包内测试，可直测私有函数），走「真 TCP + 内置
    `sim/vigor` 从站」回环，并用可编程链路/可拔线代理注入内置从站不会产生、
    但现场会出现的异常应答（字数不符、错站号、坏 BCC、错误码、中途断线、写
    失败），覆盖建链/关闭/探活、空 span/混区/未知区、字/位/多字/字设备布尔
    读写、多帧拆分与断链即停、可取消上下文、写闸门与类型/范围错误、`exchange`
    的 deadline/静默期/断线/坏帧/错站号，以及纯函数 `spanWordRange`/
    `spanBitRange`/`decodeWordPoint`/`orderFor`/`pointWords`/`reqWords`/
    `qualityOf`/`isTimeout`/`classify`/`deviceOf`/`errSample`/`writeFail`。

    变异体验证（83 个变体，75 可达/有语义 + 8 死码/等价）：75 个各自变红、
    还原复绿；剩余 8 处未覆盖为结构性死代码或等价分支，如实记录、未凑覆盖：

    - `readWordSpan`/`readBitSpan` 的 `max < min` 守卫：`spanWordRange`/
      `spanBitRange` 对非空 span 恒有 `max ≥ min`，不可达。
    - `readBitSpan` 的 `byteIdx >= len(total)` 窗口越界守卫：`spanBitRange`
      保证 `byteIdx < nBytes`，不可达。
    - `writeOne` 的 `BuildWriteWords` 错误分支：`Encode` 对支持宽度恒产出非空
      偶数字节、字数已限 ≤64、区名有效，不可达。
    - `writeBits` 的 `BuildWriteBits` 错误分支：位区由 `deviceOf` 保证、count=1
      恒合法，不可达。
    - `pointWords` 的 `TypeBool → 1` 特判：`Registers()` 对 bool 恒为 1，与后续
      分支等价。
    - `pointWords`/`reqWords` 末尾 `return 1`：`Registers()` 恒 ≥1，不可达。

    包总覆盖率 **1.6%→97.3%**（370 语句剩 10 语句即上述死码/等价），`driver.go`
    零改动，gofmt/vet、`-race`、四平台（linux/amd64、linux/arm64、
    windows/amd64、darwin/arm64）交叉编译通过。

  - **`driver/inovancelink` 汇川 Computer Link（FX-Links）主站驱动补测（质量补强，2.1%→97.9%）**：
    该驱动把汇川 FX-Links 的「字设备 D/R/T/C 成批读（WR）/成批写（WW）、最多 64 字/帧」
    接到统一模型上，ASCII 帧定界、CRC/SUM 校验、按 MaxWords 切块拼接。本实现的边界是**收敛**
    的：位设备 X/Y/M/S 的 BR 读/BW 写帧未核实一手格式、且协议无「字设备第 n 位」原子写，
    故**一律明确拒绝**而非猜一个格式。原包只有 `TestMeta`/`TestStationOf`，所有驱动逻辑
    均未覆盖。新增/改写 `driver_test.go` 与 `driver_more_test.go`（包内测试，可直测私有
    函数），走「真 TCP + 内置 `sim/inovancelink` 从站」回环，并用可编程链路/可拔线代理注入
    内置从站不会产生、但现场会出现的异常应答（坏 SUM、空短应答、字数不符、错站号、中途断线、
    写失败），覆盖建链/关闭/探活、空 span/混区/未知区/位设备拒绝/负地址、多帧拆分与断链即停、
    可取消上下文、写闸门（字设备布尔写拒绝、位设备拒绝、字数超限、范围错、类型错）、`exchange`
    的 deadline/静默期/断线/坏 SUM/错站号，以及纯函数 `spanWordRange`/`decodePoint`/`orderFor`/
    `pointWords`/`reqWords`/`qualityOf`/`isTimeout`/`classify`/`deviceOf`/`kindLabel`/`errSample`/
    `writeFail`。

    变异体验证（76 个变体，68 可达/有语义 + 8 死码/等价）：68 个各自变红、还原复绿；剩余 8 处
    未覆盖为结构性死代码或等价分支，如实记录、未凑覆盖：

    - `readSpan` 首点 `deviceOf` 错误分支：紧随其后的逐点 `deviceOf` 循环会对同一点返回完全相
      同的错误，分支冗余。
    - `readWordSpan` 的 `max < min` 守卫：非空 span 经 `spanWordRange` 恒有 `max ≥ min`，不可达。
    - `readWords` 的 `DecodeWords` 错误分支：`resp.Data` 恒为 `ParseResponse` 校验过的合法 hex，
      不可达。
    - `writeOne` 的 `BuildWriteWords` 错误分支：`Encode` 对支持宽度恒产出非空偶数字节、字数已
      限 ≤64、区名有效，不可达。
    - `classify` 的 `ChecksumError` 分支：与 fallback 都产出可重试的 `ErrProtocol`、kind 一致，
      等价。
    - `pointWords` 的 `TypeBool → 1` 特判：bool 的 `Registers()` 恒为 1，与后续分支等价。
    - `pointWords`/`reqWords` 末尾 `return 1`：`Registers()` 恒 ≥1，不可达。

    包总覆盖率 **2.1%→97.9%**（282 语句剩 6 语句即上述死码/等价），`driver.go` 零改动，
    gofmt/vet、`-race`、四平台（linux/amd64、linux/arm64、windows/amd64、darwin/arm64）
    交叉编译通过。

- 补强 `internal/driver/xininternalnet` 测试：由 8.4% 提升到 **99.1%**（323 语句剩 3 语句），
  覆盖 MBAP 外壳（事务 2 + 协议 2 + 长度 2）与私有功能码 0x1E/0x1F 位读写、0x20/0x21 字读写的主站
  路径。新增/改写 `driver_test.go` 与 `driver_more_test.go`（包内测试，可直测私有函数），走「真 TCP +
  内置 `sim/xininternalnet` 从站」回环，并用可编程链路/可拔线代理注入内置从站不会产生、但现场会
  出现的异常应答（错功能码、字节数不符、错事务 id、中途断线、二段读断链、写失败）。覆盖建链/关闭/
  探活、空 span/关闭连接/可取消上下文、按 (是否位, DataCode) 分组读与字/位混区、多帧拆分与断链即停、
  乱序点位组窗口、非链路错后继续读下一组、解码失败上抛、写闸门（字数超限、范围错、类型错、位/字错
  功能码、读写断链），以及 `exchange` 的 deadline/静默期/事务 id 自增/首段与二段读错误/应答解析/
  DataCode 分组、`codeFor` 的映射与数字回落等纯函数。

  变异体验证（98 个变体，92 可达/有语义 + 6 死码/等价）：92 个各自变红、还原复绿；剩余 6 处未覆盖
  为结构性死代码或等价分支，如实记录、未凑覆盖：

  - `Read` 循环里 `else if firstSampleErr == nil { firstSampleErr = s.Err }`：当 `good==0` 时后续
    `firstSampleErr = firstErr` 兜底给出同一错误，当 `good>0` 时 `PartialReadError` 直接忽略，等价。
  - `readSpan` 的 `if count < 1 { count = 1 }`：组内每个点位宽度恒 ≥1 且 `lo=min offset`、
    `hi≥lo+1`，故 `count≥1` 恒成立，不可达。
  - `exchange` 二段读 `ReadFull(n)` 的错误分支：短帧落到 `ParseResponse` 同样报错并走同一 `classify`
    归类，等价。
  - `pointWords` 末尾 `return 1`：`DataType.Registers()` 恒 ≥1，不可达。
  - `reqWords` 末尾 `return 1`：同上，不可达。
  - `isTimeout` 的 `errors.Is(err, context.DeadlineExceeded)` 捷径：`DeadlineExceeded` 自身实现
    `Timeout() bool == true`，会被后续 `errors.As` 分支同样判真，等价。

  包总覆盖率 **8.4%→99.1%**（710 行、323 语句剩 3 语句即上述死码/等价），`driver.go` 零改动，
  gofmt/vet、`-race`、四平台（linux/amd64、linux/arm64、windows/amd64、darwin/arm64）
  交叉编译通过。

- 补强 `internal/driver/xinje` 测试：由 38.3% 提升到 **98.8%**（仅 1 条不可达语句未覆盖），
  覆盖信捷 XC/XD-XL Modbus profile 的传输选择与委托路径。新增 `driver_more_test.go`，用
  「真 TCP + 内置 `sim/xinje`（底层 Modbus TCP 从站）」回环验证建链/探活/读写往返，并用注入
  `Dialer`/串口 `Opener` 的哨兵错误确认注入链路被真正使用（而非仅构造非 nil），另以可注入
  `stubConn` 直测 `Probe`/`Close` 透传。覆盖 `openInner` 的 tcp/serial × rtu/ascii ×
  有无注入、未知编码/未知传输、`Open` 的三类错误与 series 归一（空/未知→xd、XC→xc）、
  `spanTranslate`/`reqTranslate` 的未知区与字段保留、`translateRef` 的区名与 base 累加，
  以及 `Lookup` 系列默认/区名归一、`Keys` 排序、`IsBits`、`OctalLabel` 八进制与负偏移。

  变异体验证（43 个变体，40 可达/有语义 + 3 死码/等价）：40 个各自变红、还原复绿；剩余 3 处
  未覆盖为结构性死代码或等价分支，如实记录、未凑覆盖：

  - `Lookup` 的 `if s != "xc" { s = "xd" }` 归一：空/未知系列即使不改写成 `xd`，也会被下一行
    `seriesTable[s]` 未命中后的 `seriesTable["xd"]` 兜底得到同一张表，等价。
  - `Lookup` 的 `if !ok { tbl = seriesTable["xd"] }`：`s` 经上一分支后恒为 `xc|xd`，该兜底不可达。
  - `Keys` 里字面量顺序：随后 `sort.Strings(out)` 会把任意顺序排成 `d,m,s,x,y`，改字面量等价
    （故另以「把排序改成逆序」的变体验证 `Keys` 排序本身被断言）。

  包总覆盖率 **38.3%→98.8%**（`area.go` 18 语句仅 1 条不可达、`driver.go` 全绿），
  源文件零改动，gofmt/vet、`-race`、四平台交叉编译通过。

- 补强 `internal/driver/megmeet`（麦格米特）与 `internal/driver/yaskawa`（安川 MEMOBUS）
  两个配置式 Modbus profile 薄封装：覆盖率各由 50% 提升到 **100%**（各 4 条语句全绿）。
  两者真正的翻译/校验/编解码都在已覆盖的共享包 `internal/driver/modbusprofile`，本包只剩
  `New`/`NewWithDialer`/`NewWithSerial` 三个构造入口与 `Meta`。新增用例用注入 `Dialer`/
  串口 `Opener` 的哨兵错误，验证 `NewWithDialer`/`NewWithSerial` 注入的链路**确实被用于建链**
  （而非仅构造非 nil 驱动）：TCP 拨号与 RTU 打开分别回传各自哨兵错误。变异体验证 6 变体
  （两包各 3：去掉 `Dial: d`、去掉 `Serial: o`、改 `Meta.ID`）全部变红、还原复绿。
  源文件零改动，gofmt/vet、`-race`（3 次）、四平台交叉编译通过。

- 补强 `internal/driver/delta`（台达 DVP/AS/AH）与 `internal/driver/wecon`（维控 LX）两个
  Modbus profile 驱动：覆盖率各由 67.1% / 67.6% 提升到 **100%**。两者都是「按传输挑内层
  Modbus 驱动 + 委托前翻译软元件区名」的薄封装，新增 `driver_more_test.go` 补齐此前只测了
  `Meta`/`openInner`/翻译纯函数的空缺：

  - 真 TCP + 内置 `sim/delta`（size 256）/ `sim/wecon`（size 65536，覆盖 M/D base 4096、
    X base 57344、Y base 61440 高位段）回环验证 `Open`→`Probe`→`Read`→`Write` 往返，
    含台达 X→discrete/Y→coil 与维控 base 叠加后的实际 Modbus 索引（写 D0 落 holding 4096、
    写 Y0 落 coil 61440 并写后读回）。
  - 注入 `Dialer`/串口 `Opener` 的哨兵错误，验证 `NewWithDialer`/`NewWithSerial` 注入链路
    **确实被用于建链**（TCP 拨号、ASCII/RTU 打开分别回传各自哨兵错误），而非仅构造非 nil。
  - 覆盖 `Open` 的传输/编码/链路三类错误、编码归一（台达含 `"  RTU "` 大小写空白、维控含
    `"  ASCII "`）、`spanTranslate`/`reqTranslate` 的空输入与未知区（断言命中「未知区名」且
    带点位 id）、`span.ID` 与写请求 `DataType/ByteOrder/Value` 字段保留，以及维控
    `translateRef` 的区名与 `base+offset`。
  - 以可注入 `stubConn` 直测 `Probe`/`Close` 透传（`Close` 真实调用内层并回传其错误）。
  - 补齐 `area.go` 展示层：`Lookup` 全表与大小写/空白归一、`Keys` 顺序、台达 `OctalLabel`
    八进制与负偏移、维控 `IsBits` 与 `tv`/`cv` 别名。

  变异体验证 **66 个变体全部 CAUGHT**（delta 33、wecon 33）：构造注入、传输分支（tcp/serial ×
  ascii/rtu × 有无注入）、错误分支、读/写翻译与委托、`Close`/`Probe` 透传、翻译错误文案、
  `Lookup` 归一、`Keys` 排序、`OctalLabel` 八进制/负偏移/大小写、维控 `IsBits`/`base` 叠加，
  每个变体各自变红、还原复绿，无等价/死码变体。两处源文件零改动，gofmt/vet、`-race`（3 次）、
  四平台交叉编译通过。覆盖率已达 100%，无未覆盖语句需说明。

- 补强 `internal/driver/hostlink`（欧姆龙上位链接 FINS）测试：覆盖率由 76.9% 提升到 **99.3%**
  （134 语句仅剩 1 条不可达语句）。新增 `driver_more_test.go` 补齐此前只测 `transactor`
  信封、`serialDefaults`、`unitOf`、`parseOptions` 的空缺：

  - `New`/`NewWithSerial`/`Meta`：声明 serial+tcp、主站、读写能力，并断言 Meta 里写明的
    串口出厂缺省 9600-7-E-2（与 Mewtocol 的 8-O-1 相反，抄错会「能发不能收」）。
  - `Open` 全路径：真 TCP + 内置 `sim/hostlink` 回环建链并用 `finscore` 连接读回 DM0；
    单元号越界、options 非法、不支持传输三类错误都在拨号前发生；注入串口 `Opener` 的
    哨兵错误验证注入链路**确实被用于建链**，且归类为可重试的断链。
  - `transactor` 边缘：请求短于最小 FINS 帧、正文超 `MaxTextChars` 时组信封报 `ErrInternal`；
    `gap>0` 静默期间取消立刻返回超时且**一帧都不发**、未取消时静默结束后正常收发；写失败
    归可重试断链并标注 `write failed`；`Drain`/`SetDeadline` 的发生与顺序可观测（截止时间
    取 ctx deadline 而非 now+timeout）。
  - `setDeadline` 三种兜底：有 ctx deadline 用 ctx；无 deadline 用 now+timeout；`timeout<=0`
    且无 deadline 用 `finscore.DefaultTimeout()`，且 `timeout=0` 时不得覆盖 ctx 的截止时间。
  - `classifyRead` 全分类与措辞兜底：ctx 取消优先、Host Link 结束码（含 0x23 权限）、FINS
    通信错误、超时（哨兵/`Timeout()`/措辞）、无帧、断链（`net.ErrClosed`/措辞）、其它兜底；
    直测 `isTimeout`/`isConnErr` 的大小写无关措辞与 `Timeout()==false` 不误判。
  - `hostLinkLimits` 的位读写上限同样来自帧字符预算（不是 FINS/TCP 的 999），且写上限小于读上限；
    `parseOptions` 的空项/空白容错与「缺值错误必须点名 gap/wait」；`Close` 幂等（只真正关链路一次）。

  变异体验证 **61 个变体：55 CAUGHT + 6 诚实 NOT_CAUGHT**（每处均还原复绿）：

  - `rt.parse.err`（`finscodec.Parse(resp.FINS())` 的错误分支）：`Response.FINS()` 恒返回
    `14+len(Data)` 字节，而 `fins.Parse` 只在 `len<12`（或响应 `<14`）时报错，此分支不可达。
  - `frame[0] = 0x00`：删掉整行测试仍全绿——信封的 ICF 由 `FromFINS` 的显式参数决定，
    不从 FINS 帧字节读，故该赋值冗余（已实测删除后全绿）。
  - `classifyRead` 的 `finscore.CommError` 分支：与末尾兜底同为 `ErrProtocol + 可重试 +
    原文错误`，行为等价。
  - `classifyRead` 的 `errNoFrame` 分支：同上，与兜底产出同一 kind/可重试/文案，等价。
  - `isTimeout` 的 `errors.Is(err, context.DeadlineExceeded)` 捷径：`DeadlineExceeded` 自身
    `Timeout()==true`，会被下一分支同样判真，等价。
  - `isConnErr` 的 `errors.Is(err, net.ErrClosed)`：`net.ErrClosed` 文案含 "closed"，措辞兜底
    已覆盖同一输入，等价。

  包总覆盖率 **76.9%→99.3%**，源文件零改动，gofmt/vet、`-race`（3 次）、四平台交叉编译通过。

- 补强 `internal/driver/mc`（三菱 MC 3E 二进制）测试：覆盖率由 72.2% 提升到 **98.6%**
  （352 语句仅剩 5 条不可达语句）。新增 `driver_more_test.go` 补齐此前只测部分读与
  结束码映射的空缺：

  - 真 TCP + 内置 `sim/mc` 回环：`Probe` 读 D0 探活；位区 M 写 true/false 后读回；
    字软元件 D5 的 bool 点位（`address.bit=3`）走「读整字 → 改位 → 写整字」，
    断言邻位 bit2 保留（`0x0004→0x000C→0x0004`）；`D7.5` 的位读取；字符串写 D100
    两字后读回 `0x4142/0x4344`，钉住补零与字内小端；`0x11223344` 的 32 位读回钉住
    「线内小端 + 低字在前」归一化（`normalizeWords` 的逐字对调与步长）。
  - `New` 的 dial 闭包拨到已关闭监听地址必须失败；`Open` 的空地址/非 tcp/拨号失败
    三类错误（非 tcp 在拨号前判 `ErrUnsupported`，拨号失败归可重试断链并带目标地址）。
  - `Read` 骨架：空 spans、ctx 取消（剩余 span 全部显式标超时且一帧不发）、零点位
    span、未知区、混区 span（`ErrInternal`）、首点非最小偏移时读窗口从真正的最小
    偏移开始（请求 11 点而非 1 点）、病态溢出范围退化为空操作、跨块分块读成功合并。
  - `decodeSpan` 边界：位区非 bool、位应答过短/正常解包、字应答过短、字区 bool
    缺 `bit`/按位提取、`value.Decode` 宽度不足逐点标坏；`read` 自身的区名校验与
    `BuildRead` 范围错误；`spanRange`/`registerWidth`/`reqWords`/`mcOrder`。
  - `Write` 骨架：ctx 取消（剩余条目显式标坏且不发帧）、位区写非 bool、字位写读整字
    失败（断链，不得继续写）/短读（协议错）/置位与清位 payload、未知数据类型拒绝、
    类型宽度超过地址声明字数时拒绝、组帧失败、结束码使写结果失败；`checkRange`
    全类型边界（含 NaN/±Inf、float32 上溢成 Inf 与下溢成 0、int64/uint64 边界）。
  - 错误→质量码：超时/地址/不支持/断链、结束码 C052/C060、普通错误；被不透明
    `OpError` 包装的 C052 仍沿 `Unwrap` 链认成地址错；`asEndCode` 的包装链/普通
    错误/nil；`writeFail` 带质量码。
  - 分帧：ctx 截止时间写入 `DeadlineSetter`、流不支持 setter 时不报错、写失败归可
    重试断链、头合法但体读不满报读体失败、坏副头部按 `dataLen` 排空（<0 与 >4096
    不尝试读、4096 合法上限仍尽力读）、`classifyNetErr(nil)`、`Timeout()==true/false`。

  变异体验证 **75 个变体：71 CAUGHT + 4 诚实 NOT_CAUGHT**（每个变体各自变红、
  还原复绿）：

  - `readChunked` 里 `decodeSpan` 的 err 分支：`decodeSpan` 恒返回 nil error（解码
    错误逐点记在样本上），该分支不可达。
  - `registerWidth` / `reqWords` 的 `return 1` 兜底：`DataType.Registers()` 对任何
    类型都至少返回 1，`n > 0` 恒真，兜底不可达；把条件改成 `n > 1` 行为完全等价。
  - `writeWords` 的 `words <= 0` 守卫：`reqWords` 恒 ≥1（显式 length 或类型宽度），
    分支不可达。

  包总覆盖率 **72.2%→98.6%**，源文件零改动，gofmt/vet、`-race`（3 次）、四平台
  交叉编译通过。

### Security
- **进程外驱动清单的 `driverId` 绑定在运行期被静默跳过（安全缺口）**：ADR-0015
  本应在 fork/exec 前把「这份清单签给哪个驱动」与「当前通道声明的是哪个协议」绑死——
  一份为 modbus 签名的清单配到 focas 通道上运行必须被拒。`verifyByManifest` 用
  `opt.ProtocolID` 作 `ExpectedDriverID`，但生产路径 `internal/runtime.extDriverOptions`
  从不填 `Options.ProtocolID`（只有测试填），于是 `driverpkg.Load` 的
  `if opt.ExpectedDriverID != ""` 把绑定整段跳过：`uic -check` 的静态校验
  （`checkExtManifest` 显式传 `ch.Protocol`）能拦，但**运行期与 `-check-ext` 拉起子进程
  的路径都漏了**，一份签给别的协议的清单会被放行运行。宿主本就持有权威的 `protocolID`
  （握手 DriverID 校验也用它），现在 `NewHost` 直接以它推导 `opt.ProtocolID`，让清单
  绑定与握手用同一个值。测试 `TestManifestDerivesProtocolIDFromHost` 复刻
  `extDriverOptions` 不填 `ProtocolID`、清单签给 `kuka` 而通道声明 `virtual`：修复后
  `EnsureUpForTest` 返回 `ErrBinding` 拒绝拉起；去掉推导的变异体会让子进程被真实拉起
  （静默放行）而变红。
- **升级包解压上限（防压缩炸弹）**：`upgrade.Open` 此前对 tar 条目直接
  `io.ReadAll(tr)`，既不限制单条大小也不限制总量/条目数——gzip 的压缩比可以做到上千倍，
  一个几十 KB 的包就能在 `uic pkg verify/apply` 时把内存吃光（甚至在被签名校验之前）。
  现在按**解压后**规模设上限：总字节 128 MiB、文件数 1024；读取用
  `io.LimitReader(remaining+1)`，多读 1 字节用来区分「刚好到上限」与「超限」，一旦超限
  立即失败并提示疑似压缩炸弹，绝不先读完整份。上限以包级变量暴露给测试，边界语义是
  「恰好等于上限通过、多 1 字节拒绝」。测试 `TestOpenEnforcesDecompressionLimits`
  （恰好上限通过、超 1 字节拒绝、条目数超限拒绝）；4 个变异体（去掉总量检查、
  `>` 改 `>=`、文件数 `>=` 改 `>`、去掉文件数检查）均先编译通过再变红、还原复绿。
- **审计外发拒绝跟随 HTTP 重定向（堵 https→明文降级）**：`ValidateForwardURL` 只校验
  **配置的初始 URL** 必须是 https，但 `http.Client` 默认会跟随最多 10 次重定向——
  收集端（或能伪造其响应者）回一个 `302 Location: http://…` 就足以把整批审计记录
  明文投递出去，或改投到非配置目标，绕过「记录离开站点必须加密」这条不变式。
  `NewForwarder` 现在为外发客户端钉死 `CheckRedirect`：任何重定向都显式失败（不跟随），
  失败不推进游标、按既有路径记指标与日志。收集端地址是固定配置项，重定向只可能是
  配置错误或中间人，失败比跟随更安全。注入的 `*http.Client` 只在副本上改策略，不
  修改调用方共享的实例。测试 `TestForwardRefusesRedirect`（真实 https 收集端 302 指向
  明文诱饵，断言诱饵零请求、游标不推进）、`TestForwardDefaultClientRefusesRedirect`
  （自建默认 client 分支）、`TestForwardDoesNotMutateInjectedClient`（不改调用方实例）；
  3 个变异体（完全不安检、就地改注入 client、只给注入分支装策略）均先编译通过再变红。

- **TLS 部署时下发 HSTS**：本进程自己以 TLS 提供服务时（`server.tls.enabled`），
  所有响应（含 401/404、CORS 预检）额外带
  `Strict-Transport-Security: max-age=31536000`，让浏览器后续访问强制升级到
  HTTPS，防「首次被降级到明文后一直明文」。刻意不加 `includeSubDomains`（API 可能
  与其它服务共享父域）；明文部署（`enabled=false` 或反代终止 TLS）不发送，避免把
  没有 TLS 的域钉死。`httpapi.Options.HSTS` 由 `server.tls.enabled` 接线
  （`internal/runtime`）。测试 `TestHSTSHeaderOnlyWhenTLS`、`internal/runtime/hsts_test.go`；
  5 个变异体（无条件发、从不发、条件取反、接线恒 false、接线取反）均先编译通过再变红。

- **北向 webhook 上报拒绝跟随 HTTP 重定向**：webhook 载荷是设备遥测，请求头还
  可能有运维配置的鉴权自定义头（如 `X-Api-Key`）；Go 的 `http.Client` 只在**跨域**
  重定向时剥离 `Authorization`，其它自定义头会原样转发——一个 `302` 就能把遥测与
  凭据投递到非配置目标。`newWebhookClient` 钉死 `CheckRedirect` 一律显式失败，
  outbox 保留记录（at-least-once）并告警，而不是静默改投。测试
  `TestWebhookSinkRefusesRedirect`（真实明文诱饵：跟随重定向就会泄漏 `X-Api-Key`）
  + 正对照 `TestWebhookClientDeliversWithoutRedirect`（不误杀正常上报）；2 个变异体
  （去掉策略、策略恒放行）均先编译通过再变红。

- **认证管理端点补请求体边界与错误处理**：`POST /api/v1/auth/revoke` 与
  `/api/v1/auth/revoke-all` 此前直接 `json.Decode(r.Body)` 而不加 `MaxBytesReader`
  （超大 body 无界读取），且 `revoke-all` 用 `_ = Decode` 吞掉错误——一个截断的
  `{"except":` 会被当成「无豁免」而吊销全部会话（含调用方自己）。现在两者都加
  `MaxBytesReader`，畸形/超大 body 回 400、空 body 仍合法（等价于无豁免）。
  测试 `TestAuthRevokeAllRejectsMalformedBody`、`TestAuthRevokeRejectsOversizedBody`；
  3 个变异体（吞错误、两处去掉上限）均先编译通过再变红。

- **journal.ndjson 落盘权限从 0o644 收紧到 0o600**：它是设备遥测的本地变化
  留痕，与 history 段、outbox WAL、应用日志同源——后三者此前已收紧到 0o600，
  journal 漏在 0o644，同机其它用户能读到「哪些设备/点位在何时变化」（等保
  1.6 c 剩余信息保护）。测试 `TestJournalFileMode`（FS 不保留权限位时 skip）；
  1 个变异体（0o600→0o644）先编译通过再变红。

### Fixed
- **DNP3 主站把链路层 ACK 组成了主帧（PRM=1），等于每次确认都重发一次「复位链路」**：
  `internal/driver/dnp3/driver.go` 的 `writeLink` 恒把 `ControlDir|ControlPrm` 拼进控制
  字节，而二级帧（ACK / LINK_STATUS）必须清 PRM。PRM=1、FC=0 在 IEEE 1815 里是「复位
  链路」：从站收到主站的确认时会当成又一次复位请求并回一条 ACK，主站这边既不认也
  不等，从站收不到对它那条确认用户数据帧的二级确认，于是反复重发同一批事件——现场
  表现为事件层周期性重复同一组数据，或事件队列被重传占满。单元测试用的内置从站
  （`internal/sim/dnp3`）忽略 PRM 位，所以自环回一直是绿的。新增
  `writeSecondary`（`ControlDir|fn`，无 PRM），`handleFrame` 的 ACK 与 LINK_STATUS
  两处改用它；测试用脚本从站按 PRM 分流主/二级帧，自环回之外的路径才验得出这一点。
- **IEC 101 链路状态探活把「从站说忙」当成链路正常**：`internal/driver/iec101/driver.go`
  的 `requestLinkStatus` 只把单字节 `A2` 当否定确认；FT1.2 的固定帧否定确认
  （`FC=1`，即 `FCNack`）落到末尾的 `return true, nil`，被当成「链路状态正常」。
  复位链路 `resetLink` 两种承载都认，两处判据不一致本身就是隐患：从站在状态请求
  上回「忙」时，自检（`Probe`）会把一条尚未就绪的链路报成正常，随后第一轮采集
  才失败，故障点被推迟到更难定位的地方。现补上固定帧判据，与复位一致。新增
  `TestRequestLinkStatusFixedNackIsBusy` 钉住（去掉该判据后探活不再返回错误，用例
  立刻变红）；`TestSendUserFixedNackIsBusy` 同时钉住用户数据帧的同类判据。
- **IEC 61850 驱动把整帧传给 COTP 断开判据，对端发 DR 时只能等超时**：
  `internal/driver/iec61850/driver.go` 的三处（`awaitCOTPConfirm`、`awaitAssociation`、
  `roundTrip`）都用 `ieccodec.IsCOTPDisconnect(frame)` 判断对端是否发来 COTP DR，但
  `readFrame` 返回的是**带 4 字节 TPKT 头的整帧**，而 codec 的判据吃的是剥掉 TPKT 的
  COTP 载荷（`payload[1] == COTPDR`）。整帧传进去时 `payload[1]` 恒为 TPKT 版本号
  `0x03`，判据永远为假：IED 在握手期或事务中发 DR 时，驱动会把这条断开报文当成
  「别人的残留坏帧」计数后继续等，直到 3s 超时才报超时——真实原因（对端已断开）
  被掩盖成一条慢超时。新增 `isCOTPDisconnectFrame`（先 `ParseTPKT` 再判），三处调用
  改为用它。测试 `TestAssociateDisconnectFrames`（COTP 握手期 / 会话 AC 期）、
  `TestRoundTripDisconnectFrame`、`TestIsCOTPDisconnectFrame` 钉住「DR 必须立刻判成
  断链而不是坏帧」；把 `isCOTPDisconnectFrame` 退回「整帧直接判」的变异体会立刻变红。

（`/api/v1/diagnostics/{artifact}`）**：`diagnosticsArtifact`
  照 `diagnosticsArtifactMime` 算好了带扩展名的 `filename`（`uic-diag-manifest.json`、
  `uic-diag-metrics.txt`、`uic-diag-config.redacted.json`），写响应头时却用回未带
  扩展名的 `"uic-diag-`+artifact+`"`——下载得到的是一批 `uic-diag-metrics` 这种无后缀
  文件，`Content-Disposition` 与 `Content-Type` 不自洽，调用方只能自己补后缀。现改为
  直接写计算好的 `filename`。`TestDiagnosticsArtifact` 收紧为断言每个工件的确切文件名
  （含 `.json` / `metrics` 的 `.txt`）；回调原实现三例全红。
- **`TestDriverPkgSignVerifyEndToEnd` 在非 linux/windows 平台必失败（测试不可移植）**：
  用例 `sign` 时把清单平台白名单写死成 `-os linux,windows`，`verify` 却用
  `runtime.GOOS` 表示主机，于是 macOS 上 `CheckCompat` **正确地**拒绝该包
  （`os "darwin" not in package whitelist`）、退出码 2——是测试把「主机平台」当成
  了固定常量，不是产品缺陷（也说明白名单校验确实生效）。改为 `-os runtime.GOOS`，
  仍保留「清单声明了 OS 白名单」的正向路径，跨平台可跑。`go test ./cmd/uic/ -run
  TestDriverPkg` 在 darwin 上由红转绿。
- **`TestConnLimitRejectsBeyondMax` 高负载假红（拒绝日志在 conn.Close 之后才落）**：
  `acceptLoop` 拒绝超限连接时先 `conn.Close()`、再 `s.log("opcua_conn_rejected", …)`；
  客户端 `isClosedByPeer` 一读到 EOF 就断言「拒绝已被记录」，正好落在「已关闭、尚未
  写日志」的窗口里——`make check` 满载时稳定报 `rejected connection not logged`，且
  该分支的 `t.Fatalf("%v", logs)` 会对并发写入的 `logBuf` 做 reflect 读，被 `-race`
  判成数据竞争。改为轮询等待日志落盘（判据不变：拒绝必须被记录），失败诊断用锁内
  `snapshot()` 快照，避免与 `logf` 竞争。`-race -count=50` 全绿；删掉生产侧
  `opcua_conn_rejected` 日志的变异体仍会让用例在 2s 超时后变红（防护未被削弱）。
- **`TestDrainDiscardsStaleBytes` 高负载假红（固定 sleep 赌服务端已写残留）**：用例在 `Open` 后 `Sleep(20ms)` 就假定服务端已写好 `STALE`，满载时服务端协程可能尚未被调度，`Drain` 的 1ms 窗口扑空，把 `STALE` 留到读应答，报 `response = "STAL"`。改为由服务端在 `Write` 返回后 `close(staleWritten)`，测试事件同步等待；不再依赖固定 sleep。`-race -count=200` 全绿；把 `Drain` 改成 no-op 的变异体仍能变红（用例语义未被削弱）。
- **`TestSubscribeCountsNotifications` 高负载假红（订阅计数与缓存更新之间的窗口）**：
  `subState.apply` 先持锁写本地表、解锁后才 `Counter("uic_driver_notifications_total")`，
  两步不在同一临界区。测试用 `waitForCache` 等到值可见后立刻断言计数 `>= 2`，正好可能落在
  「缓存已更新、计数尚未 +1」的窗口里——`make check` 满载时稳定报 `notifications = 1`，
  而单跑 `-count=20 -race` 全绿。改为 `waitForCounter` 轮询计数（2s 上限，命中即时返回），
  不假设异步计数与状态更新原子。断言强度不变（仍要求 ≥2），只是不再读旧值。
- **点表策略漏配 DNP3 / MC / CoAP / ENIP / weconprivate 与 IEC 101/104 的 `step-command`**：
  `PolicyFor` 只有各驱动**曾写过用例**的协议分支，新驱动落到「未知协议」的 `WidthExplicit`
  兜底，症状与 4a02d31 那次七个 profile 驱动完全同源——DNP3 的 `analog-input:0`、
  `binary-input:0` 因连字符区名不在 `splitRegisterPrefix` 全局并集里，被解析成**符号地址**
  （驱动只收 register，直到 Open 才报 address_error），`counter:0` 报
  `length is required for uint16`；MC 的 `d:0`/`m:0` 全部在导入期被拒（`zr`/`sw`/`sb`
  还会变成符号地址）；IEC 101/104 的 `step-command:1` 被 `iecAreas` 白名单漏掉，导入直接失败。
  修复：
  - `dnp3` 策略 = `WidthNone + RegisterAreas`（对象类别含 `bi/dbi/bo/ctr/fctr/ai/ao` 别名）：
    宽度由 ASDU 类型标识决定，地址里写 length/位号在导入期即拒（驱动也不读）。
  - `mc` 策略 = `WidthRegisters + RegisterAreas + BitlessAreas`：字区 `d:100` 按 16 位字推导
    （uint32=2），位区 `m:20` 的 bool 整点即一位，字区 bool 仍要求 `d:100.3`。
  - `iecAreas` 补 `step-command`（驱动 `PointFields` 与 spec §3.10.9.5 一直列着它）。
  - `coap` 显式「仅符号」；`weconprivate`（骨架）按寄存器占位（`WidthRegisters +
    AnyRegisterArea + AnyAreaBitless`，区语义待厂商文档）；`enip` 显式拒绝文本地址——
    CIP 标签名可含冒号（`Program:Main.Tag`），单行文本无法无歧义表达「标签名 + 元素偏移」，
    与其生成 Open 期才失败的符号地址，不如导入期明确报错（请用 JSON/配置 API，spec §3.10.7.3）。
  - 新增 `splitPolicyArea`：只按**本协议** `RegisterAreas` 识别全局并集之外的区名，因此
    BACnet 的 `analog-input:1.present-value` 仍走对象解析，不被 DNP3 的区名吞掉。
  新增守护测试 `internal/runtime/pointtable_test.go` 的 `TestPointFieldAreasParseAsRegister`：
  对每个「只声明 register」的驱动，逐个把 `PointFields.address.area` 枚举值按文本地址解析，
  必须得到 register——这类漂移不会被驱动回环测试发现（它们直接构造 `model.Address`，不走文本）。
  变异体验证：删掉 `step-command` 白名单或 DNP3 分支，测试立即变红（DNP3 七个区 + IEC 101/104
  两个区），还原复绿。`internal/pointtable` 另含 `TestParseAddressProtocolAreas`（正例）/
  `TestParseAddressProtocolAreasRejects`（length/位号/非 register 种类）/
  `TestParseAddressDNP3DoesNotStealObjectAreas`（BACnet 回归）。零 CGO、零依赖。
- **新增寄存器 profile 驱动漏配点表策略，`uic import` 拒收基本地址**：`delta`/`wecon`/`xinje`/
  `vigor`/`inovancelink`/`ineasy`/`xininternalnet` 这七个驱动在 4a02d31 之后落地，但
  `internal/pointtable.PolicyFor` 没有为它们加分支，于是落到「未知协议」的 `WidthExplicit`
  兜底：`d:100`（uint16）在导入期就报 `length is required for uint16 (protocol width is
  unknown)`，`m:10`（bool）报 `bool point needs a bit`；此外 `td`/`tn`/`cn`/`tv`/`cv`/`sd`/`sm`
  这些区名不在 `splitRegisterPrefix` 的全局并集里，会被当成**符号地址**（`kind=symbol`），再被
  配置期「驱动只收 register」拒掉。按各驱动实际区表补 `PolicyFor`：delta/wecon/xinje/vigor/
  inovancelink 用 `WidthRegisters` + `RegisterAreas` + `BitlessAreas`（位区 bool 整点一位、字区
  bool 需位号）；ineasy/xininternalnet 的区名由设备配置决定（扁平寻址 / `labels.dataCodes` 键），
  新增 `AddressPolicy.AnyRegisterArea` + `AnyAreaBitless` 接受任意 `[A-Za-z0-9_]+` 区名（含
  `0x0A` 十六进制字节），由驱动在 Open 时校验。`splitRegisterPrefix` 补齐七个区名，但每个协议仍由
  `RegisterAreas` 白名单裁决（别的协议写这些名字照样在导入期被拒）。
  `TestPolicyForDeltaWeconXinje`/`TestPolicyForVigorInovancelink`/`TestPolicyForFreeAreaDrivers`/
  `TestParseCSVRegisterProfileDrivers`（后者走完整 `ParseCSV` 路径，等价 `uic import`）。
- **审计外发 panic 收敛测试的时序假红**：`TestAuditForwardLoopContainsPanic` 只轮询指标
  `uic_audit_forward_panics_total`，而 recover 里是**先 Inc 指标、后写日志**。测试一旦在
  「指标已 +1、日志尚未落」的中间态读到指标为 1，就立刻断言日志内容，于是间歇性报
  `panic log missing evidence`（高负载、`-race`、`-count>1` 下稳定复现）。现改为同时轮询
  「指标 == 1 且日志含 `audit_forward_loop_panic` 与 panic 文本」再断言——日志最后写，等到
  它就一定等到指标。连续 100 次 `-race -count` 通过；回退到只等指标即复现假红。
- **basePath 不匹配的 404 也带统一安全响应头**：配了反向代理前缀（`BasePath`）时，
  路径不在前缀下的请求会被判 404。此前这条分支在设置安全响应头**之前**直接写原始
  `ResponseWriter` 并 `return`，绕过了 `X-Content-Type-Options: nosniff`、
  `X-Frame-Options: DENY`、`Referrer-Policy: no-referrer`、`Cache-Control: no-store`
  与 `X-Request-Id`，也跳过了指标统计——正好制造「404 路径不带安全头」的绕过面
  （`http.NotFound` 只补了 `Content-Type` 与 `nosniff`）。现把前缀归一移到安全头
  设置之后，这条 404 与其它响应同经 `ww` 写出并记账。
  `TestBasePathMismatchKeepsSecurityHeaders`；4 变异体（恢复原顺序、返回 200、去掉
  `X-Request-Id`、去掉 `X-Frame-Options`）均先编译通过再变红、还原复绿。

- **HTTP 管理端并发连接上限不再被双扣绕过（防远程 DoS 上限失效）**：`newHTTPConnLimiter`
  用 `http.Server.ConnState` 回调给北向管理 HTTP 服务端加并发连接硬上限
  （`server.maxConnections`，默认 1024）。此前 `StateNew` 超限分支在 `Close()` 之外又
  `open.Add(-1)`，而 net/http 的 `conn.serve` 在 defer 里对每条被拒（已 `Close`）的
  连接**必然**补发 `StateClosed` 再 `-1`——于是每拒一条连接计数就净减 1：扫描器每撞
  一次上限就把有效上限悄悄抬高一个，累计后 `open` 变负、`open > max` 永不成立，这道
  防 DoS 的连接上限被彻底解除且过程完全静默（日志只看到「拒绝」，看不到上限已失效）。
  现拒绝分支只关连接，回退交给随后的 `StateClosed`。
  `TestHTTPConnLimiterRejectsBeyondMax`/`TestHTTPConnLimiterMaxOne`/
  `TestHTTPConnLimiterNoDoubleDecrementOnReject`（占满名额→拒一条→补发 `StateClosed`→
  新连接仍被拒）；4 变异体（恢复双扣、删掉 `StateClosed` 回退、`>` 改 `>=`、彻底禁用
  上限）均先编译通过再变红、还原复绿。

- **审计查询游标加偏移上界（越界游标不再算出负数 `total`）**：`GET /api/v1/audit` 的
  `?cursor=` 是客户端可任意构造的输入（`?cursor=o<数字>`）。没有上界时，一个接近 `MaxInt`
  的偏移会让 `audit.Store.Query` 里的 `offset + limit + 1` **溢出成负数**：扫描循环立刻退出，
  而 `total` 被算成 `offset+limit`（负数）返回——审计复核工具会拿到「总数为负、页为空」的
  自相矛盾结果，且溢出绕过了「多取一条判断下一页」的不变量。存储的字节上限把真实记录数钉在
  几十万条，因此新增 `maxCursorOffset`（`1<<24`，约 1677 万）远超任何可达偏移：超出即判非法
  游标（`ErrInvalidQuery` → 400），恰好上限仍是合法偏移，真实分页不受影响。
  `TestQueryRejectsAbsurdCursor` 断言 `MaxInt` 与超限游标被拒、恰好上限放行且 `total` 非负、
  `o1` 正常分页；4 个变异体（去掉上界、`>` 改 `>=`、上界放大 1024 倍、上界归零）均先编译
  通过再变红、还原复绿。

- **拒绝类审计限速与计数聚合（防未授权者淹没/覆盖审计记录）**：`guard` 的三条拒绝路径
  （429 per-IP 锁定、401 未认证、403 越权）都经 `auditDenied` 写审计，其中 401/429 **不需要
  凭据**，换源地址即可无限重复。此前每条拒绝都落一条审计记录，等于把一次低成本 HTTP 请求
  放大成多次磁盘写入（`audit.Store.Append` 每条还会写锚点文件并逐条 `Flush`），并会在审计
  目录的字节上限内把真实操作记录整段淘汰掉（保留策略按字节淘汰最旧的段）。这正是等保
  「审计记录应受到保护，避免受到未预期的删除、修改或覆盖」要防的场景：一个扫描器就能在
  几分钟内用 `auth.unauthorized` 噪声覆盖掉全部有效的审计历史，同时打满磁盘 I/O。

  现按**错误码**限速（`denialAuditLimiter`，窗口 1s，状态 O(1)）：同一码每个窗口最多落一条，
  其余只累加 `suppressed`，下一条落盘时把它写进 `Detail`（既保住「有人在爆破」的信号，也
  不让日志被噪声淹没）。按码分桶而非全局限速，避免「用 401 洪水冲掉并发的 403 越权记录」。
  响应语义完全不变（仍 401/403/429）。`TestDeniedAuditRateLimited` 断言：5 次 401 只产生
  1 条审计且响应仍 401、同窗口的 403 不被抑制、过窗后补报 `suppressed=4`；4 个变异体
  （忽略限速判定、窗口条件取反、不累加抑制数、改为单一全局桶）均先编译通过再变红、还原复绿。

- **`alarm.ack` 命令按 `PermAlarmAck` 判权（消除报警确认的第二条宽松入口）**：报警确认有专用
  端点 `/api/v1/alarms/ack`，路由级权限是 `PermAlarmAck`；但同义的 `/api/v1/commands` 命令
  `alarm.ack` 在 `rbac.CommandPermission` 里落到 `default → PermCommand`，于是命令旁路只要求
  通用 `PermCommand`、绕开了专为「谁能确认报警」而设的 `PermAlarmAck`。当前内置角色里
  operator/admin 同时拥有两者，所以暂时不可利用；但权限判定依赖这一巧合本身就是缺陷——
  一旦引入只带 `PermCommand` 的角色，就能通过命令旁路确认报警。

  现在 `CommandPermission("alarm.ack")` 返回 `PermAlarmAck`，与专用端点一致；`command` 处理器
  本来就会对 `need != PermCommand` 的动作再判一次，因此命令旁路也会要求 `PermAlarmAck`。
  `TestCommandPermission` 断言该映射并验证 viewer 不可、operator 可；3 个变异体（删掉特例落回
  `PermCommand`、改判 `PermCommandDanger`、改判 `PermWrite`）均先编译通过再变红、还原复绿。

- **报警确认人 `by` 在运行期收敛长度上限（防内存放大与快照污染）**：`POST /api/v1/alarms/ack`
  在 httpapi 的 `doAck` 里把 `by` 限到 64 字节，但 `/api/v1/commands` 的 `alarm.ack` 动作走的是
  `Runtime.Command → command() → AckAlarms`，**绕过了**那个校验。`by` 会被逐条写进报警状态
  （`st.ackBy`），`all=true` 时复制到每一条被确认的报警上，还会进审计 detail、报警列表/SSE
  事件与共识复制载荷。一个 4MB 的 `by`（仅受请求体上限约束）乘以报警条数就是成倍的常驻内存，
  并长期污染后续每一次报警查询与集群快照。

  现把上限收敛到所有入口的公共汇合点 `Runtime.AckAlarms`（新增常量 `maxAckByLen`=64），超出
  直接 400 `request.invalid`（与 HTTP 路径一致）；同时补充中文译文模板
  `by must be <= %d bytes`。测试 `TestAckAlarmsByCap` 走真实的绕过路径
  （`Command → command() → AckAlarms`）断言超限被拒、恰好上限不误伤，并直连汇合点再验一次；
  3 个变异体（去掉校验、`>` 改成 `>=`、阈值放大 1024 倍）均先编译通过再变红、还原复绿。

- **写幂等表加硬上限（防内存无界增长与 O(n²) CPU）**：`Runtime.idemPutAt` 的旧逻辑只在
  `len(idem) > 512` 时扫一遍「已过期」条目，但**最近的**条目一条都不会过期——同一 5 分钟窗口
  内连续用不同 `X-Idempotency-Key` 写入时，表会无界增长（内存），且每次插入都 O(n) 扫全表
  （突发写入下退化成 O(n²) CPU）。写入目标点即使不存在、类型不匹配（快速失败、不打设备 I/O）
  也仍会走到这里，因此这条路径可被廉价请求廉价放大。

  现在加硬上限：插入**新** key 且已达 `maxIdemEntries`（4096）时，先清过期、再按 `at` 淘汰
  最旧的到低水位（3072）腾位；淘汰按批做，插入摊还 O(1)，不再每次全表扫。同 key 覆盖不增长
  表、不触发扫描。4096 对正常重试窗口（客户端自身超时通常几十秒）足够，只有异常高并发才会
  挤掉极旧键，此时「牺牲极旧键的幂等」好于「无界内存/CPU」。`idemTTL` 常量同时用于 `idemGet`
  过期判断。测试 `TestIdemMapBounded`（3 倍上限的不同 key 压测 → 表钉在上限内、最新 key 仍
  命中、最旧 key 被淘汰；每条用递增时刻让「最旧/最新」有明确定义）、`TestIdemMapKeepsAllBelowCap`
  （未达上限不淘汰任何条目）；3 个变异体（还原无硬上限、淘汰方向写反成「淘汰最新」、过早淘汰）
  均先编译通过再变红、还原复绿。

- **审计存储层兜底：单条记录有界（关闭「超大审计记录」整类问题）**：审计记录的各字段
  大多来自客户端——点位名、命令参数、确认人、请求 ID、远程地址、被吊销用户等——仅受请求体
  上限（默认 4MB）约束。此前只在个别调用方（写审计 point/value、命令参数）做了截断，但
  `authRevoke` 的 `user`、`alarm.ack` 的 `ids` 拼接，以及命令 `params` 的**条目数**（数万个键
  逐个成 Detail 条目）仍未封顶，一条请求即可把数 MB 记录塞进审计、挤占真实记录的保留窗口
  （等保「审计记录保护」的可用性面）并放大内存。

  现在在存储层唯一写入口 `audit.Store.Append` 统一兜底（`boundRecord`）：对 User/Role/
  Action/Target/Result/Code/Message/Remote/RequestID 逐字段按 rune 边界截到上界，把 Detail
  每条键值也截到上界、条目数封顶到 64（按键排序取前 N，确定性保证哈希稳定，超出部分用
  `detail_truncated` 计数标注）。截断落在 rune 边界，防止 `json.Marshal` 的 U+FFFD 替换造成
  存盘内容与 `chainDigest` 原文不一致、`Verify` 假断链。测试 `TestAppendBoundsRecordFields`
  （超大且第 N 字节劈开多字节字符的字段 → 截断到界内、合法 UTF-8、Detail 条目数封顶、丢弃
  计数正确、链校验仍 OK）；3 个变异体（跳过兜底、去掉 Detail 条目数上限、去掉 rune 边界回退）
  均先编译通过再变红、还原复绿。

- **命令审计参数截断改为 rune 安全（防假断链）**：`Runtime.Command` 把客户端 `params`
  里的字符串截到 128 字节写进审计，但用的是裸 `s[:128]`——第 128 字节落在多字节字符
  中间时会劈开 rune、留下非法 UTF-8。审计链的 `Hash` 用**原文**计算，而 `json.Marshal`
  会把非法 UTF-8 替换成 U+FFFD，于是存盘内容与哈希原文不一致，`Verify` 会误报
  `record hash mismatch`（假断链）。参数值来自请求 body，任何人都能构造出劈开的位置，
  故不能假设输入是 ASCII。

  现改用与写审计同一套 `truncateForAudit`（按 rune 边界回退再追加 `…(truncated)`），
  新增常量 `maxCommandParamLen`=128。测试 `TestCommandParamTruncationRuneSafe` 构造
  「127 个 ASCII + 一个 3 字节汉字」使第 128 字节正好劈开，断言存盘参数是合法 UTF-8、
  带截断标记、且 `AuditVerify()` 仍 `OK`；3 个变异体（还原裸 `s[:128]`、去掉截断、
  去掉 rune 边界回退）均先编译通过再变红、还原复绿。

- **写审计字段有界（防审计日志撑爆与内存放大）**：`POST /api/v1/points/{device}/write` 的
  写审计此前把客户端提供的 `point`（点位名）与 `value`（string/bytes 值）原样写入审计
  记录的 `Target` / `detail.point` / `detail.value`。这两个字段仅受 `MaxBodyBytes` 约束、
  可任意长（批量写逐项各记一条），一个客户端就能把数 MB 字符串塞进单条审计记录——几百条
  即可把真实审计记录挤出保留窗口（等保「审计记录保护」的可用性面），并放大内存。

  现在对写审计里的 `point`（`maxAuditPointLen`=128 字节）与 `value`（`maxAuditValueLen`=
  512 字节）按 rune 安全截断，超长时追加 `…(truncated)` 标记（`internal/runtime`
  `truncateForAudit`）。截断按 rune 边界回退，保证结果是合法 UTF-8——审计链的 Hash 用
  原文计算、而 `json.Marshal` 会把非法 UTF-8 替换成 U+FFFD，若截断劈开多字节字符会导致
  存盘内容与哈希原文不一致、`Verify` 误判断链。测试 `TestWriteAuditFieldsBounded`
  （超长 point/value 均被截断到界内且带标记）、`TestTruncateForAuditRuneSafe`（多字节
  截断仍合法 UTF-8）；3 个变异体（去 point 截断、去 value 截断、去掉 rune 边界回退改裸字节
  切片）均先编译通过再变红、还原复绿。

- **报警引擎定时协程的 panic 收敛**：`alarm.Engine.loop` 每 `sweep` 周期调 `Sweep`。
  per-rule recover（`evaluateLocked`）只覆盖单条规则的求值，`Sweep` 自身还持有 `e.mu`、
  调用 `e.now()`——这一层若 panic（例如一次异常的时间源实现），会从引擎定时协程冒到
  进程顶层、带走整个网关；即使协程只是带着 panic 退出，后果也是**报警引擎永久静默
  停摆**：到点延时不再生效、输入变坏也不再被看到，外部看到的是「报警永远停在旧值」，
  比崩溃更难发现。新增 `safeSweep` 把 panic 关在**这一轮**内（记 `alarm_loop_panic`
  含完整栈、不吞证据），下一 tick 照常重新求值。测试
  `TestEngineLoopContainsSweepPanic` 用「武装后第一次调用即 panic、之后正常」的时间源
  走真实 `loop`（`Start`），断言 panic 未冒到调用方、日志含栈、循环仍活着（后续 tick
  继续调用时间源）；4 个变异体（去掉 recover、`recover()` 换 `any(nil)`、不记日志、
  接线改回裸 `Sweep()`）均先编译通过再变红、还原复绿。
- **北向 OPC UA 服务端的并发连接上限（远程 DoS 防护）**：`opcuaserver.acceptLoop` 此前
  每接受一条 TCP 连接就起一个协程解析不可信字节，**没有上限**——任何能连上 4840 端口的
  人都能开成千上万条连接，把 goroutine/内存吃光。现新增 `northbound.opcua.maxClients`
  （默认 128，范围 1..1024，配置期拒绝越界值），`acceptLoop` 用容量为该值的信号量：
  拿不到槽位就**立刻关闭连接**并记 `opcua_conn_rejected` 日志，而不是排队（排队只会把
  「过载」伪装成「网络慢」，且排队本身也占内存）；服务一条连接的协程退出时归还槽位，
  释放后新连接照常被接受（不是永久拒绝）。该值进入北向 OPC UA 的配置指纹，热更新改动
  它会触发服务端重建。测试：`TestConnLimitRejectsBeyondMax`（`MaxClients=1`：第一条占住
  槽位、第二条被立刻关闭且记录、释放后新连接又被接受）、`TestOPCUAMaxClients`（默认/负值/
  上下界/夹取 + 配置期越界拒绝）；5 个变异体（去掉上限、不释放槽位、不记拒绝日志、
  默认值改 0、去掉越界校验）均先编译通过再变红、还原复绿。
- **主 HTTP API 服务端的并发连接上限（远程 DoS 防护，补齐最后一个无上限的生产监听器）**：
  `cmd/uic/main.go` 里 `&http.Server{...}` 此前只设了 `ReadHeaderTimeout`(10s)/
  `IdleTimeout`(120s)/`MaxHeaderBytes`(1MiB)，但 `net/http` 每接受一条连接就在一个
  goroutine 上跑、**没有数量上限**——能连上管理端口的人开成千上万条 TCP 连接即可把
  goroutine/内存吃光。超时挡的是「慢」和「挂死」，挡不住「数量」。现新增
  `server.maxConnections`（默认 1024、范围 1..16384，配置期拒绝越界值），通过
  `http.Server.ConnState` 计数：`StateNew` 时 +1，超过上限立即回退计数、关闭该连接并记
  `http_conn_rejected`（含对端地址），`StateClosed`/`StateHijacked` 时 -1 归还名额。
  只拒绝**超限的那部分新连接**、不影响已建连与正常突发，也不动监听器/TLS 三条启动分支
  （明文 / certFile / auto），逻辑抽成 `newHTTPConnLimiter` 便于直接单测回调语义。测试：
  `TestHTTPServerMaxConnections`（`EffectiveMaxConnections` 默认/负值/上下界/夹取 +
  配置期越界拒绝）、`TestHTTPConnLimiterRejectsBeyondMax`（上限内放行、超限关闭并记日志、
  `StateClosed`/`StateHijacked` 归还名额后可复用）、`TestHTTPConnLimiterMaxOne`（max=1
  时第二条即被拒）；6 个变异体（不拒绝、不记日志、关闭/劫持不归还名额、默认值改 512、
  上界改 99999、去掉配置期校验）均先编译通过再变红、还原复绿。
- **北向 OPC UA 服务端补「激活前读取超时」，防慢速连接白占 MaxClients 名额**：上一项
  给 OPC UA 服务端加了 `MaxClients` 数量上限，但一条连上后就再也不发（或发一半就停）的
  连接会一直占着一个名额——攻击者开满 `MaxClients` 条「连上不发」的连接就能让所有真
  客户端都连不进来，把数量上限变成「128 条死连接挡住所有人」。真实 OPC UA 客户端连上
  后立刻 HEL→建安全通道→建会话→激活，全程毫秒级；因此 `opcuaserver.handleConn` 在
  **会话激活前**给每次读取加超时（`Config.HandshakeTimeout`，默认 30s），**激活后清掉**
  （`SetReadDeadline(time.Time{})`）——订阅 Publish 长轮询的合法静默期由客户端 keepalive
  决定、可能很长，绝不能被误关。测试：`TestHandshakeTimeoutReapsIdleConnection`（连上不发
  被回收）、`TestHandshakeTimeoutReapsStalledAfterChannel`（建好通道但停在激活前也被回收）、
  `TestHandshakeTimeoutClearedAfterActivate`（激活后静默超过超时仍能正常请求）、
  `TestHandshakeTimeoutDefault`（默认 30s）；4 个变异体（去掉超时、激活后不清超时、
  `!activated` 条件取反、默认值改 1s）均先编译通过再变红、还原复绿。**仍如实的边界**：
  已激活但长期空闲的连接不设超时（合法场景），其数量由 `MaxClients` 兜住；彻底按空闲
  回收需要把「客户端可任意指定的 keepalive 周期」也纳入服务端修订，取舍后不做。
- **北向 OPC UA 服务端补「写超时」，防只连不读的客户端阻塞写回**：上面两项分别堵住了
  「连接太多」与「连上不发」，但还有一条对称的泄漏——客户端完成握手后若**停止读取**
  （只连不读），内核发送缓冲会被填满，随后服务端的每一次 `Write` 都会**永久阻塞**，
  一个协程和它占的 `MaxClients` 名额就此泄漏，开满同样让真客户端连不进。Modbus TCP
  从站早已对每次写设 `SetWriteDeadline(now+10s)`，OPC UA 服务端此前所有写（`respond`、
  OpenSecureChannel 响应、ACK、错误报文）都没有。现新增 `Config.WriteTimeout`（默认
  10s），所有写统一走 `session.write`，每次写前重设写截止时间（`SetWriteDeadline` 持久
  生效，必须每次重设，否则一次慢写后所有写都会被旧的过期截止时间打回）；`writeTimeout<=0`
  回退默认值，即使某处忘记注入也不会退化成「没有超时」。测试：
  `TestSessionWriteTimesOutWhenPeerStalls`（`net.Pipe` 对端不读，写必须在超时后返回
  超时错误而非永久阻塞）、`TestSessionWriteSucceeds`（正对照：对端正常读时写成功）、
  `TestWriteTimeoutDefault`（默认 10s）；3 个变异体（去掉超时、截止时间设成当前时刻、
  默认值改 1s）均先编译通过再变红、还原复绿。（`net.Pipe` 的同步语义让「对端不读」可
  确定性复现，不依赖真实 socket 缓冲大小。）
- **per-IP 登录失败锁定表加上界，堵住「防爆破变内存 DoS」**：`Policy.RecordFailure`
  按源地址建 per-IP 失败记录，此前**只有**「该 IP 再次访问且锁定已过期」（`Allow`）或
  「该 IP 成功认证」（`RecordSuccess`）时才删。于是「失败一次后再也不出现」的地址会永久
  占表——轮换源地址（IPv6 下一台机器就能用出海量地址）即可让这张表无界增长，把本来
  用来防暴力的机制变成一条内存 DoS（全局熔断每窗口会重置计数，拦不住长期低频轮换）。
  现加硬上限 `maxTrackedIPs`（默认 8192）并对陈旧记录定期清理（`prunePerIPLocked`，按
  `lockoutDuration` 限频，删除 `firstFail` 超过 `2*lockoutDuration` 的记录）：表满后不再为
  新地址建档（per-IP 精细锁定退化为不生效），但**全局熔断仍照常计数、照常触发**——
  分布式暴力破解的兜底不失效，换来内存上界。测试：`TestPerIPTableBounded`（轮换 100 个
  地址，表不超过 3）、`TestPerIPTableFullStillCountsGlobal`（表满时全局熔断仍触发）、
  `TestPrunePerIPReclaimsStale`（陈旧记录被清理后可再建档）、
  `TestRepeatFailureFromTrackedIPStillCounts`（表满不误伤已在表地址的累加与锁定）、
  `TestPerIPDefaultCap`（默认上限为正）；4 个变异体（去掉上限、不清理、清理不删、默认上限
  改小）均先编译通过再变红、还原复绿。
- **北向 OPC UA 服务端修复「反复 CreateSession 泄漏会话」**：`handleCreateSession` 每被
  调用一次就往 `s.sessions` 加一个新 id 并覆盖 `sess.sessionID`，但**之前的** sessionID
  从不清除——只有最后一条会在断连时被删。于是单条连接反复 `CreateSession`（无需关闭）即
  可让 `s.sessions` 无界增长，是一条远程触发的内存 DoS。现 `handleCreateSession` 在建新
  会话前先释放本连接上一个会话（`dropSessionSubscriptions` + 从 `s.sessions` 删除，并把
  `activated` 复位，新的必须重新激活），使一条连接最多保留一个会话——`s.sessions` 总量
  随之上界为 `MaxClients`。测试 `TestRepeatedCreateSessionDoesNotLeak`（同连接连续建 10 个
  会话，会话表始终为 1；断连后清零）；2 个变异体（去掉替换、替换时不删表）均先编译通过
  再变红、还原复绿。
- **北向 OPC UA 服务端补齐订阅 / 监视项数量上限**：即便在 `MaxClients` 之内，单个已激活
  客户端反复 `CreateSubscription` / `CreateMonitoredItems` 也能让 `s.subs` 与各 `sub.items`
  无界增长（远程内存 DoS）；此前两个处理器都没有任何数量约束。现加每会话订阅上限
  `maxSubscriptionsPerSession`（64）与每订阅监视项上限 `maxMonitoredItemsPerSubscription`
  （1024）：超订阅上限返回服务级故障 `BadTooManySubscriptions`，超监视项上限按 OPC UA 的
  per-item 语义逐项返回 `BadTooManyMonitoredItems`（已建成的项仍有效，不拖垮整条请求）。
  新增状态码 `StatusBadTooManySubscriptions`（0x80770000）/`StatusBadTooManyMonitoredItems`
  （0x80DB0000）及 `String()` 名称。测试 `TestSubscriptionLimitPerSession`（建满后再建被
  拒且不增长）、`TestMonitoredItemLimitPerSubscription`（建满后逐项报错且数量不超限）；
  3 个变异体（去掉订阅上限、订阅上限差一、去掉监视项上限）均先编译通过再变红、还原复绿。
- **北向 OPC UA 服务端补「消息正文读取超时」**：会话激活后头部读取刻意不设超时（让
  Publish 长轮询的合法静默期成立），但此前**正文读取也没有超时**——一个已激活客户端只要
  发一个「宣称有正文」的 8 字节头、随后永不发完 / 滴灌，就能无限期占住一条连接槽与至多
  8MB 正文缓冲，`MaxClients` 条连接即可放大成数 GB 内存占用（连接上限兜不住「单条连接
  永久占用」）。现正文读取独立设上限（复用 `HandshakeTimeout`）：头到之后正文必须在
  该窗口内到齐，超时即断开，与「头部不设超时」的意图不冲突（Publish 等的是头部，不是
  正文）。测试 `TestBodyReadTimeoutReapsActivatedStall`（激活后只发头不发正文，服务端在
  200ms 内主动断开，读到 EOF）；2 个变异体（去掉正文超时、超时置零）均先编译通过再变红、
  还原复绿。
- **北向 HTTP 指标路径归一化补齐「未命中路由」缺口，堵住标签基数爆炸 DoS**：`metricPath`
  的注释声称要把每类前缀下**任意**子路径（含 404）折叠到有限集合，但实现对未匹配已知前缀
  的路径直接 `return p`——于是请求 `/random-1`、`/random-2` …… 每条都成为
  `uic_http_requests_total{path=...}` 的新标签；Prometheus 式注册表从不回收标签组合，
  任意随机 URL 即可把 `/metrics` 的内存无界撑大（远程 DoS）。另外动态路由
  `/api/v1/diagnostics/{artifact}` 也未归一化。现改为：`routes()` 注册路由时自动登记
  **固定路由**集合（`staticPaths`，不含 `{}`），`metricPath` 命中固定路由原样返回、动态
  前缀（devices/points/versions/alarms/**diagnostics**）归一化为占位符、**其余一切**统一
  折叠成哨兵 `/:other`——保证标签集合有限且新增静态路由无需手改（漏登记只会退化成哨兵，
  仍是有界）。测试 `TestMetricPathNormalization`（新增 diagnostics 与任意路径 → 哨兵）、
  `TestMetricPathBoundedCardinality`（13 类模板含任意 `/random/%s`、`/anything/%s/...`
  × 6 个 id 折叠到 6 个标签）、`TestRecordsUnknownPathsCollapsed`（经 `ServeHTTP` 请求 5
  条随机路径，指标全部记为同一哨兵）；3 个变异体（恢复 raw 回退、去掉 diagnostics 归一化、
  不登记固定路由）均先编译通过再变红、还原复绿。
- **管理 HTTP 服务端补 `ReadTimeout`，堵住「慢速请求体」占满连接槽**：此前只设了
  `ReadHeaderTimeout`（只管请求头）与 `IdleTimeout`（只管两次请求之间的空闲），**没有**
  `ReadTimeout`。于是客户端发完头、声明 `Content-Length` 后慢速滴灌正文，处理协程就会
  阻塞在读 body 上且不受 `IdleTimeout` 约束（该超时在「请求进行中」不生效），一条连接可
  无限期占住一个槽位，`maxConnections` 条即可把管理端口拖成慢速耗尽（slowloris 变体）。
  现装配 `ReadTimeout`（默认 120s，覆盖「从连接开始读到请求体读完」的整段），并把它连同
  `ReadHeaderTimeout`/`IdleTimeout`/`MaxHeaderBytes` 收进 `newManagementServer` 便于测试。
  刻意仍**不设** `WriteTimeout`：SSE 是长连接；`ReadTimeout` 不影响 SSE（建立时读一次请求，
  之后只写不读，过期的读截止不切断写）。测试 `TestManagementServerConfig`（ReadTimeout
  为正、WriteTimeout 为 0）、`TestManagementServerReadTimeoutCutsSlowBody`（发头+1 字节
  后挂起，处理协程在 200ms 内被唤醒，证明不会泄漏）、
  `TestManagementServerLongWriteSurvivesReadTimeout`（超过 ReadTimeout 的两段式写全部
  送达，证明 SSE 不被误伤）；3 个变异体（去掉 ReadTimeout、常量改 0、误加 WriteTimeout）
  均先编译通过再变红、还原复绿。
- **raft 入站连接补「握手截止时间」，堵住「只连不握手」的半开连接耗尽**：raft 的
  inbound `handleConn` 全程不设任何 I/O 截止，而 `tls.Listener.Accept` 惰性返回
  连接（服务端握手推迟到首次 I/O 才发生）。于是对端只要 TCP 连上 consensus 端口
  却不发（或发不全）TLS ClientHello，handleConn 分配 256KB 读缓冲后的首读就
  永久阻塞——一条半开连接白占一个处理协程 + 256KB，`maxConn` 条即可把节点间
  传输拖成内存耗尽；mTLS 在此挡不住（握手尚未开始，对端无需出示证书）。Dial 侧
  早已用同一 timeout 约束握手，缺的是入站侧。现 `Accept` 返回的每条连接包一层
  `handshakeDeadlineConn`：首次读（触发服务端握手）前设 `serverHandshakeTimeout`
  （默认 10s）的读/写截止，首读返回即清成零值，恢复连接原有（无逐 I/O 截止）
  行为，不误伤正常长连接。测试 `TestHandshakeDeadlineConnClearsAfterFirstRead`
  （首读后清截止）、`TestHandshakeDeadlineConnTimesOutSilentPeer`（net.Pipe 对端
  不发数据，首读被截止唤醒）、`TestAcceptReapsSilentPeer`（端到端：只 TCP 连上
  不发 ClientHello，Accept 侧首读超时回收）；3 个变异体（不设截止、清截止改成
  未来时刻、Accept 退回裸连接）均先编译通过再变红、还原复绿。
- **OPC UA Read/Write 请求补应用层操作数上限，收窄单条请求的最坏工作量**：codec 层
  已用 `decodeArrayLen` 给数组设了硬上限（`BrowseRequest.Nodes` 256、
  `ReadRequest`/`WriteRequest.Nodes` 4096），所以「单条请求塞进十万个操作」并不成立。
  但 4096 对 **Write** 仍过于宽松：网关模式下每个可写节点的 `OnWrite` 会串行走到
  南向设备（单次可达秒级），一条 4096 节点的 Write 请求就能让这条连接占用数小时并
  反复捶打同一设备（可用性 DoS）。现加统一的 `maxOperationsPerRequest`（1000，比
  codec 的 4096 更紧）：超限即整条回 `BadTooManyOperations`、不进入逐操作处理，
  单条请求的最坏工作量被收窄；Read 侧同时限制一次性分配的结果切片大小，Browse 因
  codec 已限 256 而本就不会触发。测试 `TestReadOverLimitFaults`/
  `TestReadAtLimitSucceeds`（恰好等于上限仍正常处理，锁住「>」而非「>=」的边界）/
  `TestWriteOverLimitFaults`/`TestBrowseAlreadyBoundedByCodec`（锁住 codec 既有 256
  硬上限，诚实登记）；3 个变异体（去 Read 上限、去 Write 上限、边界写成 >=）均先
  编译通过再变红、还原复绿。
- **OPC UA Publish 并发上限 + 订阅参数修订封顶，堵住「单条连接内协程放大」与
  「长轮询挂数年」**：两处相互放大的远程资源缺口。①`handleConn` 为每条 Publish 请求
  各开一个长轮询协程（挂到订阅生命周期），而 `MaxClients` 封的是连接数、封不住单条
  连接内的协程数——一个已激活客户端在同一条连接上连发大量 Publish 即可堆出近乎无限
  的阻塞协程。现给 `session` 加 `publishInFlight` 在途计数：超过
  `maxConcurrentPublishesPerSession`（4）时同步回 `BadTooManyPublishRequests` 服务级
  故障、不开新协程，名额随 Publish 完成归还（不泄漏）。②`CreateSubscription` 只对
  发布周期/keepAlive/lifetime 计数设下限、无上限，客户端把它们报成 `uint32-max`
  （发布周期≈49 天）即可让每条在途 Publish 挂「数年」，把①的上限形同虚设。现把
  发布周期夹到 `maxPublishingInterval`（10s）、keepAlive 夹到 100、lifetime 夹到
  3600，修订值如实回给客户端，最坏单条阻塞封顶为 lifetime×interval（如 60×10s=10min）。
  测试 `TestPublishConcurrencyCapFaultsOverflow`（满额后溢出为同步故障）、
  `TestPublishInFlightDrainsToZero`（名额用完即还、不泄漏）、
  `TestCreateSubscriptionClampsPublishingInterval`/`TestCreateSubscriptionClampsKeepAliveAndLifetime`/
  `TestCreateSubscriptionClampedCapsWorstCaseBlock`；5 个变异体（去并发上限、名额不归还、
  去发布周期上限、去 keepAlive 上限、去 lifetime 上限）均先编译通过再变红、还原复绿。
- **非 SSE 响应补「单次写回截止时间」，堵住慢读者无限占住连接槽**：管理 HTTP 刻意
  不设全局 `WriteTimeout`（SSE 要能写数小时），普通请求/响应因此缺一道整体写时限：
  客户端打开响应后停止读取、又不主动断开时，写会随内核发送缓冲区填满而阻塞，处理
  协程与连接槽被无限期占住（慢速耗尽；`maxConnections` 只封住数量、不封住单条占用
  时长）。现新增 `writeWithDeadline`：写回前经 `http.ResponseController` 设
  `responseWriteTimeout`（默认 60s，取值偏大以给慢链路上合法的大响应下载留足时间）
  的写截止，写完（成败与否）立即清成零值，避免误伤同一条 keep-alive 连接上的后续
  请求。`writeJSON`（metrics/devices/audit/history 等大响应的公共出口）与四个直接写
  字节的端点（configGet/configVersion/bundle/diagnosticsArtifact）统一改走该 helper；
  SSE 不经过它（走 `sseFlushWrite` 自管每写截止），互不干扰。测试
  `TestWriteWithDeadlineSetsThenClears`（设未来截止后清零值）、
  `TestWriteWithDeadlinePropagatesError`、`TestNonSSESlowReaderReaped`（真实连接客户端
  零读取 8MB 响应，写截止触发后 handler 在 0.25s 内返回）、
  `TestResponseWriteClearsDeadlineKeepsConnectionUsable`（同一 keep-alive 连接跨过原
  截止后再发请求仍成功）、`TestWriteJSONAppliesWriteDeadline`、
  `TestConfigGetAppliesWriteDeadline`（经 `ServeHTTP` 断言截止时间经 `statusWriter.Unwrap`
  抵达底层 writer）；4 个变异体（不设截止、不清截止、writeJSON 绕过、configGet 绕过）
  均先编译通过再变红、还原复绿。
- **SSE 每次写入设写截止时间，让「只看不读」的客户端连接及时被回收**：管理 HTTP 刻意
  不设全局 `WriteTimeout`（SSE 要能持续写数小时），于是 SSE 写入没有「整体超时」保护。
  客户端打开流后停止读取、又不主动断开时，服务端写会随内核发送缓冲区填满而阻塞，
  handler 协程被永久占住——`maxConnections` 条这样的连接即可把服务拖成「慢速耗尽」。
  现新增 `sseFlushWrite`：每次 SSE 写入（含 flush）前经 `http.ResponseController`
  下发 `sseWriteTimeout`（默认 10s）的写截止时间，写失败即返回错误、handler 结束、
  连接被回收。为此给 `statusWriter` 补 `Unwrap()`，让截止时间能穿透到真实连接的
  `SetWriteDeadline`（不支持的底层会静默退化为无写截止，不影响正常 SSE）。测试
  `TestSSEFlushWritePropagatesError`/`TestSSEFlushWriteFlushesOnSuccess`（错误传播与
  flush）、`TestSSEWriteDeadlineReapsStalledClient`（真实连接客户端零读取，256KB/次写，
  0.5s 内 handler 返回）、`TestStatusWriterUnwrapReachesDeadline`（截止时间穿透
  `statusWriter` 抵达底层 writer）；3 个变异体（不设写截止、截止置零、去掉 Unwrap）
  均先编译通过再变红、还原复绿。
- **串口从站重开路径的 panic 收敛**：`serveSerial`（Modbus 串口从站主循环）在断线后
  会调用 `reopenSerial` 关旧句柄、按配置重开端口。帧处理 panic 已由 `serveSerialOnce`
  收口，但 `reopenSerial` 跑在 `serveSerial` 主循环里、在 `serveSerialOnce` 的 recover
  覆盖**之外**：`openSerial` 任何未预见的意外 panic 都会从这个裸协程冒到进程顶层、带走
  整个网关——而「串口断线」恰恰是现场最常见、最需要从站自愈的时刻。新增
  `reopenSerialSafely`，把重开 panic 转成 error（计 `uic_slave_panics_total{slave}`、
  记 `slave_serial_reopen_panic` 含栈），交回 `serveSerial` 照常记日志、退避、下一轮
  再试，而不是让一次重开意外把整个从站（进而整个网关）带走。测试
  `TestReopenSerialSafelyContainsPanic`（注入必 panic 的 `openSerial`）与
  `TestServeSerialWiresSafeReopen`（走真实 `serveSerial` 循环钉住接线）覆盖直接调用与
  真实循环两条路径；5 个变异体（去掉 recover、`recover()` 换 `any(nil)`、不计数、
  不记日志、接线改回裸 `reopenSerial`）均先编译通过再变红、还原复绿。
- **集群循环的 panic 收敛**：`clusterLoop` 跑在裸后台协程里，每 500ms 推进角色判定、
  灰度/采集启停、指标、ack 台账重放与成员对账，并调用共识层（raft 角色/任期/提交位）。
  任何一处对 raft 状态或配置的假设被打破，panic 都会从这个裸协程冒到进程顶层、带走
  整个网关——而集群路径恰恰是「多副本里任意一个坏状态」最容易触发异常的地方。新增
  `safeClusterStep(op, fn)`，把 `initial_role`/`role`/`metrics`/`ack_ledger`/`reconcile`
  各包一层 `recover`：panic 关在**这一步**内，记 `cluster_loop_panic` 日志（含 op 与
  完整栈，不吞证据）、计 `uic_cluster_panics_total{op}`，下一轮照常推进（不让集群循环
  带着 panic 静默停摆，否则角色切换/采集启停/ack 重放全失效且无外部迹象）。测试
  `TestClusterLoopContainsConsensusPanic` 注入一个「第 2 次 `Healthy()` 必 panic」的
  共识实现（第 1 次是 Start 同步初始化发布权，放行；第 2 次是 clusterLoop 的
  `initial_role`），走真实 `clusterLoop`，断言 panic 未冒到进程、计数 +1、日志含栈，
  且循环仍活着（后续 tick 继续把 raft 任期指标写出去）；5 个变异体（去掉 recover、
  `recover()` 换 `any(nil)`、不计数、不记日志、`initial_role` 改回裸调用）均先编译
  通过再变红、还原复绿。
- **看门狗循环的 panic 收敛**：`watchdog` 跑在裸后台协程里，每秒推进设备 stale
  降级、灰度健康判定、调度器活性、系统时钟采样四个子系统。任何一处 panic 都会从
  这个裸协程冒到进程顶层、带走整个网关——而看门狗恰恰是「进程还活着但采集卡死」的
  最后一道观测，它自己反而不该成为新的崩溃源。新增 `safeWatchdogStep(op, fn)`，把
  四步各自包一层 `recover`：panic 关在**这一步**内，记 `watchdog_panic` 日志（含 op
  与完整栈，不吞证据）、计 `uic_watchdog_panics_total{op}`，下一步与下一次 tick 照常
  推进（不让 watchdog 带着 panic 静默停摆，否则 stale 降级/卡死检测/时钟跳变全失效）。
  `Start` 里的时钟播种也走同一收敛（`clock_seed`）：播种只是让 health 不空窗的优化，
  失败不该让启动失败。测试 `TestWatchdogContainsClockPanic` 用 `Options.ClockSource`
  注入「前两次采样必 panic、之后正常」的时钟源，覆盖 seed 与 tick 两处接线，断言
  panic 未冒到进程、两个 op 各计数 +1、日志含栈，且循环仍活着（后续 tick 继续调用
  时钟源）；6 个变异体（去掉 recover、`recover()` 换 `any(nil)`、不计数、不记日志、
  两处接线各改回裸调用）均先编译通过再变红、还原复绿。
- **审计外发循环的 panic 收敛**：`auditForwardLoop` 是裸后台协程，`flushForward` →
  `Forwarder.Flush` 会做 HMAC 签名、HTTP 外发，并通过 `ForwardOptions.Observe` 回调写
  指标。任何一处未预见的 panic 都会从这个裸协程冒到进程顶层、带走整个网关——而审计
  外发是 best-effort，绝不该拖垮采集、北向 API 或其它连接。现在循环自带一层整体
  `recover`：panic 一旦触发就结束本轮并退出（不继续空转，以免静默停更），记
  `audit_forward_loop_panic` 日志（含完整栈，不吞证据）、计
  `uic_audit_forward_panics_total`，留给运维看到并重启。测试
  `TestAuditForwardLoopContainsPanic` 走真实 `auditForwardLoop`：用一个真实
  `audit.Forwarder`（收集端不可达、`Observe` 必 panic、store 里有一条待发记录）让
  首帧 `flushForward → Flush → post 失败 → notify → Observe` panic，断言 panic 未冒到
  进程、计数 +1、日志含栈；4 个变异体（去掉 recover、`recover()` 换 `any(nil)`、
  不计数、不记日志）均先编译通过再变红、还原复绿。
- **MQTT 保活协程的 panic 收敛**：`keepaliveLoop` 由 `Connect` 起在独立协程里，定期写
  PINGREQ 并等 PINGRESP。它持有底层 `net.Conn`（可能是 TLS/自定义包装），任何未预见
  的 panic 都会从这个裸协程冒到进程顶层、带走整个网关；即使协程带着 panic 退出，
  连接标志仍停在「已连接」，外部看到的是「一直显示在线但再也发不出数据」。现在保活
  协程自带 `recover`，把 panic 收敛成「连接协议异常」：记入 `Stats().LastError`、断链
  （`dropConn`，上层重连），与 `readLoop` 同口径。测试 `TestKeepaliveLoopContainsPanic`
  用写截止时间必 panic 的 conn 精确触发该路径，断言 panic 未冒到进程、`LastError`
  含 `keepalive panic`、连接被摘除；4 个变异体（去掉 recover、`recover()` 换
  `any(nil)`、不记错误、不断链）均先编译通过再变红、还原复绿。
- **Sparkplug 重连补出生的 panic 收敛**：`resync` 由 MQTT 客户端的 `OnConnect` 裸协程
  调用（每次 `CONNECT/CONNACK` 成功，含重连），负责编码 NBIRTH/DBIRTH 并写 Broker。
  它正好发生在「刚连上」的时刻，任何一处未预见的 panic 都会从这个裸协程冒到进程
  顶层、带走整个网关，并把重连变成崩溃循环。现在 `resync` 函数自身包一层 `recover`，
  把 panic 收敛成「这次补出生失败」：记 `sparkplug_resync_panic` 日志（含完整栈，不
  吞证据）、计 `uic_mqtt_publish_total{result="resync_panic"}`，下次重连仍会再试。
  测试 `TestResyncPanicIsContained` 用 `client=nil` 制造确定性 panic，断言被关住、
  计数 +1、日志含栈、sink 未被误标 closed；4 个变异体（去掉 recover、`recover()`
  换 `any(nil)`、不计数、不记日志）均先编译通过再变红、还原复绿。
- **报警事件循环的 panic 收敛**：`alarmEventLoop` 跑在裸后台协程里，输入是报警引擎
  根据设备采样（不可信字节解码而来）求值出的状态迁移，输出是日志、指标与北向发布。
  任何一处 panic 都会从这个裸协程冒到进程顶层、带走整个网关；即使协程带着 panic
  退出，后续报警事件也不再外发——外部看到的是「报警永远停在旧值」，比崩溃更难发现。
  新增 `safeAlarmStep`，把单条事件处理与 `refreshAlarmMetrics` 各自包一层 `recover`：
  panic 关在**这一条事件/这一次刷新**内，记 `alarm_event_panic` 日志（含 op、类型与
  完整栈，不吞证据）、计 `uic_alarm_event_panics_total{op,type}`，循环继续处理后续
  事件。测试 `TestAlarmEventLoopContainsSinkPanic` 走真实 `alarmEventLoop`：用一个
  第一条事件必 panic 的假 sink，断言 panic 未冒到进程、计数与日志都在、第二条事件
  仍被处理；5 个变异体（去掉 recover、`recover()` 换 `any(nil)`、不计数、不记日志、
  接线改回裸调用）均先编译通过再变红、还原复绿。
- **历史写盘循环的 panic 收敛**：`historyLoop` 跑在裸后台协程里，输入是缓存事件
  （设备上报的值/质量码，形态由驱动与设备决定），输出是历史段与内存水位。任何一处
  对异常样本或 `pending` 表形态的意外 panic 都会从这个协程冒到进程顶层、带走整个
  网关——而历史是实时采集的旁路，最不该有这种杀伤力。新增 `safeHistoryStep`，把
  `consider` / `tick` / `heartbeat` / `flush` / `refreshHistoryMetrics` 各自包一层
  `recover`：panic 关在**这一步**内，记 `history_panic` 日志（含 op 与完整栈，不吞
  证据）、计 `uic_history_panics_total{op}`，循环继续处理后续样本。测试
  `TestHistoryLoopContainsConsiderPanic` 走真实 `historyLoop`：注入「第一次取时间就
  panic」的时钟让第一条样本在 `consider` 内炸掉，断言 panic 未冒到进程、计数与日志
  都在、随后再送一条样本仍能落盘；5 个变异体（去掉 recover、`recover()` 换 `any(nil)`、
  不计数、不记日志、接线改回裸 `consider`）均先编译通过再变红、还原复绿。
- **OPC UA 服务端 Publish 协程的 panic 收敛**：服务端的 `Publish` 必须跑在独立协程里（它会一直
  等到有通知或保活周期到，同步处理会把同一连接上的 `DeleteSubscriptions` 永远排到后面），因此
  它脱离了 `serveConn` 的 `recover`。客户端（不可信）发来的畸形请求或订阅状态里的意外形态，
  任何一处 panic 都会从这个裸协程冒到进程顶层、带走整个网关——对任何能连上端口的人就是远程
  DoS。新增 `servePublish` 包一层 `recover`，把 panic 关在**这一条请求**内：记
  `opcua_publish_panic` 日志（含对端地址，不吞证据），不回应（客户端按超时/保活重试），连接与
  同一连接上的其它请求不受影响；recover 里对 `sess.conn` 做 nil 防护，避免在 panic 处理路径上
  再 panic。测试 `TestServePublishContainsPanic`（nil 连接：`handlePublish` 返回 fault 后
  `respond` 在 nil `net.Conn` 上写必炸，断言 panic 被关住且记了日志）；4 个变异体（去掉 recover、
  中和 recover、不记日志、recover 里不做 nil 防护）均先编译通过再变红、还原复绿。
- **设备状态派发回调的 panic 收敛**：`dispatchStates` 串行调用运行时装好的 `OnState`（JSON/Sparkplug
  发布、审计），事件内容来自设备状态迁移（错误摘要来自驱动读到的不可信字节）。panic 此前会从派发
  协程冒到进程顶层、带走整个网关；即使协程带着 panic 退出，设备状态变化也不再外发——外部看到的是
  「状态永远停在旧值」，比崩溃更难发现。新增 `safeOnState`，把 panic 关在**这一条事件**内：记
  `state_dispatch_panic` 日志（含设备、目标状态与完整栈）、计
  `uic_state_dispatch_panics_total{device}`，后续事件照常派发。测试 `TestDispatchStatesContainsPanic`
  走真实 `dispatchStates` 循环（第一条事件必 panic、第二条必须仍被派发），断言计数 +1、日志含栈；
  5 个变异体（接线改回裸 `OnState`、去掉 recover、中和 recover、不记日志、不计数）均先编译通过再
  变红、还原复绿。
- **MQTT json 北向补发快照的 panic 收敛**：`republish` 会序列化设备/报警快照并写 Broker，快照来自
  设备采样（不可信字节解码而来）。它有两个入口：MQTT 连接的 `OnConnect`（同步，跑在客户端连接
  路径上）与升主时的独立协程（`setActive`）——两处 panic 此前都会冒到进程顶层、带走整个网关。
  recover 放在 `republish` 函数自身（而不是依赖某个调用点），把 panic 收敛成「这次补发失败」：
  记 `mqtt_republish_panic` 日志（含完整栈）、计 `uic_mqtt_publish_total{result="republish_panic"}`；
  本地快照保留，下一次 `onState`/重连仍会重发，Broker 上的状态不会永久停在旧值。日志器由 runtime
  注入（`mqttSink.log`）。测试 `TestRepublishPanicIsContained` 走真实的 `setActive` 协程入口，用
  `client=nil` 制造确定性 panic（`m.client.Publish` 的 nil 接收者必炸），断言 panic 被关住、计数 +1、
  日志含栈、快照未被误清；4 个变异体（去掉 recover、中和 recover、不记日志、不计数）均先编译通过
  再变红、还原复绿。
- **Sparkplug B 重生命令的 panic 收敛**：`Rebirth` 由 Broker 上的 NCMD/DCMD 触发，内容来自网络、
  不可信；`handleCommand` 在 MQTT 读循环里只做解析，真正的发布放到独立协程。那个协程里的 panic
  此前会冒到进程顶层、带走整个网关——一条畸形命令就能停掉所有南向与北向。新增 `safeRebirth`，
  把 panic 关在**这条命令**内：记 `sparkplug_rebirth_panic` 日志（含设备与完整栈，不吞证据）、
  计 `uic_mqtt_publish_total{result="rebirth_panic"}`，其他命令与后续数据发布照常。panic 展开时
  `rebirth` 自带的 `defer s.pubMu.Unlock()` 先执行，故 recover 后锁状态干净（不会死锁）。日志器
  由 runtime 注入（`sparkplugSink.log`），不进裸 stderr。测试 `TestHandleCommandRebirthPanicIsContained`
  用 `client=nil` 制造确定性 panic（`ensureSession` 的 `c.state.Load()` 必炸），走真实
  `handleCommand`，断言 panic 被关住、计数 +1、日志含栈、sink 未被误标 closed；5 个变异体（接线
  改回裸 `rebirth`、去掉 recover、中和 recover、不记日志、不计数）均先编译通过再变红、还原复绿。
- **报警引擎求值的 panic 收敛**：`evaluateLocked` 的输入是设备采样（不可信字节解码而来）与用户
  配置的判据/窗口表达式。任何未预见的 panic 此前会沿 `OnSample` 冒到采集协程、或沿 `Sweep` 冒到
  引擎定时协程，最终从后台协程冒到进程顶层、带走整个网关——一条坏样本或一条配错的窗口规则就能
  做到。现在把 panic 关在**这一条规则**内：记 `alarm_evaluate_panic` 日志（含完整栈，不吞证据），
  其余规则与后续采样照常求值，不像「整循环 recover 后退出」那样让报警静默停更。panic 展开时先经
  这里的 recover、再回到调用方的 `defer e.mu.Unlock()` 解锁，故 recover 里不再取锁（不会自锁）。
  测试 `TestEvaluatePanicIsContained`（必 panic 的窗口解析器，Sweep 与 OnSample 两条路径都断言：
  不冒到调用方、排在 panic 规则后面的规则仍照常报警、日志含规则 ID 与栈）；4 个变异体（去掉
  recover、中和 recover、不记日志、Sweep/OnSample 绕过 wrapper 直接调内层）均先编译通过再变红、
  还原复绿。
- **OPC UA 南向订阅发布循环的 panic 收敛**：opcua 驱动的订阅 `run` 跑在后台协程里，处理服务端
  （不可信）发来的通知。任何未预见的 panic 此前会从发布协程冒到进程顶层、带走整个网关。新增
  `publishSafe` 包一层 `recover`，把 panic 收敛成一条错误交回 `run` 的既有逻辑：`markDown` + 退避
  + 重建订阅——与普通发布错误同路径，不会让这条订阅静默停更；`publishOnce` 持有 `c.mu` 时 panic，
  其 `defer` 会先解锁，recover 不再碰那把锁。测试 `TestPublishSafeContainsPanic`（`Write` 即 panic
  的 `transport.Stream`，断言收敛成错误、记了日志）与 `TestRunContainsPublishPanic`（走真实 `run`
  循环，锁住「调用 publishSafe 而非裸 publishUntilError」的接线）；4 个变异体（接线改回裸调用、
  去掉 recover、中和 recover、不记日志）均先编译通过再变红、还原复绿。
- **Toledo 秤驱动收帧泵的 panic 收敛**：toledo 的 `pump` 跑在后台协程里，读的是衡器（不可信）
  发来的字节并解析成读数。任何未预见的 panic 此前会从泵协程冒到进程顶层、带走整个网关。新增
  `recover`，把 panic 收敛成一次链路错误（`setLinkErr`），与正常非超时读错误同路径、由上层重连/
  观测。测试 `TestPumpContainsPanic`（`ReadFull` 即 panic 的 link，断言不冒到调用方、`linkErr`
  记录）；3 个变异体（去掉 recover、中和 recover、只吞掉不 setLinkErr）均先编译通过再变红、还原复绿。
- **CoAP 观察泵的 panic 收敛**：coap 驱动的 `pump` 跑在后台协程里，读的是设备（不可信）推来的
  CoAP 通知，再由 `handleMessage` 处理。任何未预见的 panic 此前会从泵协程冒到进程顶层、带走整个
  网关。新增 `safeHandleMessage` 把 panic 关在**这一条通知**内：计 `uic_coap_observe_panics_total`、
  丢掉当前链路（下一轮 `ensure` 重新注册观察；期间已沉淀的值仍会在新鲜期后过期退回真实 GET，不用
  陈旧值冒充实时），循环继续服务下一条。`handleMessage` 自身的 `defer o.mu.Unlock()` 在 panic 展开
  时先执行，故 recover 再拿锁不会自锁。测试 `TestSafeHandleMessageContainsPanic`（`Write` 即 panic
  的 link 触发通知处理里的写入路径，断言不冒到调用方、计数 +1、链路被丢且关闭）与
  `TestPumpContainsHandlePanic`（走真实 pump 循环，锁住「调用的是 safeHandleMessage 而非裸
  handleMessage」的接线）；5 个变异体（接线改回裸调用、去掉 recover、中和 recover、不计数、不丢
  链路）均先编译通过再变红、还原复绿。
- **DNP3 驱动读循环的 panic 收敛**：dnp3 的 `readLoop` 跑在后台协程里，解码从站（不可信）发来的
  字节并 `handleFrame`。任何未预见的 panic 此前会从读循环冒到进程顶层、带走整个网关——对任何能
  连上从站端口的人就是远程 DoS。新增 `recover`，把 panic 收敛成一次链路错误（`failOn` 记
  `linkErr`），与正常读错误同路径、由上层重连。测试 `TestReadLoopContainsPanic`（`Read` 即 panic
  的 `net.Conn`，断言不冒到调用方、`linkErr` 记录）；3 个变异体（去掉 recover、中和 recover、只
  吞掉不 failOn）均先编译通过再变红、还原复绿。
- **IEC 104 驱动读循环的 panic 收敛**：iec104 的 `readLoop` 跑在后台协程里，解析从站（不可信）
  发来的字节并 dispatch 成样本。任何未预见的 panic 此前会从读循环冒到进程顶层、带走整个网关
  （南向、北向、所有连接一起退出）——对任何能连上从站端口的人就是远程 DoS。新增 `recover`，
  把 panic 收敛成一次普通链路故障（`c.fail`：记 `linkErr`、关闭并摘除链路、唤醒等待者、关
  `dead`），由上层重连——与其它畸形帧的处理完全一致，不静默吞证据。测试 `TestReadLoopContainsPanic`
  （`Read` 即 panic 的 link，断言不冒到调用方、`linkErr` 记录、`dead` 关闭、链路被关）；3 个变异体
  （去掉 recover、中和 recover、只吞掉不 fail）均先编译通过再变红、还原复绿。
- **MQTT 客户端读循环的 panic 收敛**：`readLoop` 解析的是 Broker（半可信）发来的不可信字节，
  并同步调用调用方的 `OnMessage` 回调。任何未预见的 panic 此前会从读循环冒到进程顶层、带走整个
  网关（南向、北向、所有连接一起退出）——一个畸形的入站 PUBLISH 或一处回调 bug 就能做到。新增
  `recover`，把 panic 收敛成「这条连接协议异常」：记错误进 `Stats().LastError`（不静默吞证据）、
  关闭并摘除该连接、由上层重连，与既有「非法 PUBLISH → 断链」路径一致。测试
  `TestReadLoopContainsOnMessagePanic`（必 panic 的 `OnMessage` + 真实 `net.Pipe` 喂一条合法
  PUBLISH，断言不冒到调用方、`LastError` 记录 panic、连接被摘除且不再标记 connected；刻意不用
  「写失败」判断关闭，因为无缓冲管道写会阻塞到超时，超时也返回错误、会掩盖「实际没关」）；4 个
  变异体（去掉 recover、中和 recover、只关连接不记错、只记错不关连接）均先编译通过再变红、还原复绿。
- **Outbox 投递后台协程的 panic 收敛**：`dispatchLoop` 为每个 sink 跑一个后台投递协程，
  投递闭包做真实 I/O（journal 写盘、webhook HTTP）。投递里的 panic 此前没有 `recover`：
  冒到进程顶层会带走整个网关；即使只在协程内发生而未处理，该 sink 的投递协程也会静默
  死掉——之后它的记录只入队不送出，比崩溃更难发现。新增 `deliverSafe` 包一层 `recover`，
  把 panic 收敛成错误交回 `drain`：不推进确认位点、记日志与完整栈、计
  `uic_outbox_deliver_panics_total`，`dispatchLoop` 在下一拍（200ms）自然重试（等于稳定退避，
  不会在 for 循环里热转）。测试 `TestDrainContainsDeliverPanic`（真实 `outbox.Store`：必 panic
  的 deliver 跑一次 `drain`，断言不冒到调用方、计数 +1、记录仍待投递而未被错误确认；正对照用
  正常 deliver 断言记录被消费且不误计）；4 个变异体（drain 接线改回裸 deliver、去掉 recover、
  中和 recover、去掉计数）均先编译通过再变红、还原复绿。
- **北向 OPC UA 推送后台协程的 panic 收敛**：北向 OPC UA 服务端的 `pushLoop` 跑在后台协程里，
  每条样本都来自南向驱动采上来的设备字节；样本值形态没有穷尽时，编码或地址空间更新仍可能 panic。
  此前 `pushLoop` 无 `recover`，一条异常样本 panic 就会从后台协程冒到进程顶层、带走整个网关
  （所有连接、南向、北向一起退出）。现在把 panic 关在**这一条样本**内：`safePublish` 包一层
  `recover`，记日志、计 `uic_opcua_push_panics_total`，循环继续处理下一条——不像「整循环 recover
  后退出」那样让后续所有点静默停更（那比崩溃更难发现）。测试 `TestSafePublishContainsPanic`
  （`srv` 为 nil 制造确定性 panic，断言不冒到调用方、计数 +1、记了日志，并有一条「未知点位不
  计数」的正对照）；3 个变异体（去掉 recover、中和 recover、去掉计数）均先编译通过再变红、还原复绿。
- **配置版本号读前格式校验，杜绝路径穿越**：`GET /api/v1/config/versions/{id}`
  以及配置下发/回滚 body 里的版本号是外部输入，最终拼进快照文件路径
  （`snapshotPath` 的 `"v-"+id+".json"`）。`filepath.Join` 会 Clean 掉 `v-` 段与
  随后的 `..`，故 `sha256:x/../../sfx` 一类版本号可逃出 `snapDir` 去读任意
  `*.json`。此前只靠读入后的 `VersionOf(raw) != version` 哈希绑定兜底——内容哈希
  不可能等于一个路径串，能挡住内容泄漏，但那是「读完才发现不对」。现在
  `loadVersion` 在读任何文件之前先用 `validVersionID` 按严格格式拒绝
  （`sha256:` + 64 位小写十六进制），连文件都不碰。测试
  `TestVersionConfigRejectsTraversal`（构造真实可穿越到已存在文件的版本号：无校验
  时会读到它并报哈希不符、有校验时报 `ErrVersionNotFound`）与 `TestValidVersionID`
  （每条无效样例恰好只违反前缀/长度/十六进制中的一个条件）；4 个变异体（去掉校验、
  只查前缀、只查长度、丢掉十六进制检查）均先编译通过再变红、还原复绿。
- **驱动 panic 收敛在设备内，不再拖垮整个进程**：采集跑在每设备一个的独立协程里，
  驱动解析的是来自网络的不可信字节，一个畸形帧（越界切片、空指针、类型断言）完全
  可能在驱动里 panic。此前 panic 会从采集协程冒到进程顶层，**同时带走所有设备与
  北向 API**——一台坏设备让整个网关停摆。`internal/scheduler` 新增
  `safeCycleCall`（包裹 `Collect`/`Probe`）与 `safeClose`（包裹 `Close`，含 `Remove`
  与调度器 `Close()` 两处），把 panic 收敛成 `ErrInternal`：计入熔断、走退避，
  反复 panic 后进入慢速探活而非每周期崩一次；同时记 `uic_driver_panics_total` 与
  完整栈日志，不吞证据、不影响其它设备。**写路径同样收口**（`safeWrite` 包裹
  `SubmitWrite` 的 `fn`）：写的调用方不止 HTTP——从站主站（Modbus slave 的 writer、
  OPC UA server）经 `Runtime.Write → SubmitWrite` 触发下游写，跑在各自的 server
  协程里、没有 HTTP handler 的 `recover`，驱动在写里 panic 同样会崩进程，故 recover
  落在调度器这一层对所有调用方统一生效。测试 `TestCollectPanicIsContained`（端到端
  真跑调度 goroutine）、`TestSafeCycleCallRecoversPanic`、`TestSafeCloseRecoversPanic`、
  `TestRemoveClosePanicIsContained`、`TestSchedulerClosePanicIsContained`、
  `TestSubmitWritePanicIsContained`（含写 panic 后 slot/gate 未泄漏的正对照）；7 个
  变异体（吞掉 collect panic、panic 记成不计熔断的错误类、`safeClose` 吞掉、Remove/
  Close 接线回退成裸 `Close`、`safeWrite` 吞掉、写路径回退成裸 `fn`）均先编译通过再变红。
- **从站/OPC UA 网络服务端的连接级 panic 收敛**：Modbus TCP 从站（`internal/slave/modbus`）
  与北向 OPC UA 服务端（`internal/opcuaserver`）都在每条连接一个的协程里解析**外部
  客户端发来的不可信字节**，此前没有 `recover`——一个畸形 PDU/OPC UA 消息触发越界
  panic 就会崩掉整个网关（所有从站、南向、北向一起退出），对任何能连上端口的人
  都是远程 DoS。现在 TCP 连接与串口循环（`serveSerialOnce`，转成 error 走既有重开
  退避以避开确定性 panic 热转）各自加 `recover`：记日志、断连、`Stats.BadFrames`
  计数，服务器与其它连接继续服务。OPC UA 侧把连接处理抽成可测的 `serveConn`
  并加 `recover`（`handleConn` 自身的会话/订阅清理 defer 仍在 panic 时执行，两者
  职责不重叠）。测试 `TestConnPanicDoesNotKillServer`（真实 TCP：坏点位触发 panic
  后连接被关、新连接仍能读到好点位）、`TestSerialLoopPanicIsContained`（`ReadFull`
  即 panic 的假串口，断言转成 error 且计数）、`TestConnPanicIsContained`（OPC UA
  的 `Read` 即 panic 的 `net.Conn`）；4 个变异体（TCP/串口 recover 被中和、OPC UA
  去掉 recover 与中和 recover）均先编译通过再变红。
- **被吊销的 Token 不得刷新会话、不得重置 per-IP 失败计数（R-3 锁定被架空的修复）**：
  `authenticate` 此前把「Token 哈希已在吊销表」的拒绝判定放在 `Policy.SessionAlive`
  （登记/刷新会话）与 `Policy.RecordSuccess`（`delete(p.perIP, ip)`）**之后**。而吊销是
  独立集合、不从凭据库删除，被吊销的 Token 仍能通过 `Authenticate`——于是它每发一次请求，
  成功路径都先把该 IP 的失败计数清零一次，per-IP 计数永远攒不到 `maxAuthFailures`，
  brute-force 锁定被彻底架空（每换一次 Token 只清一次旧记录，但持有旧 Token 的攻击者可
  无限次触发清零）。现将 `Revoked(sum)` 判定**前置到一切「认证成功」副作用之前**：被吊销的
  Token 直接 401，既不登记/刷新会话，也不重置 per-IP 计数。测试
  `TestRevokedTokenDoesNotResetLockoutOrSession`（吊销后连发必须一路累积到 429 锁定，且
  `DumpState()` 的 sessions 必须为 0——证明吊销判定早于 `SessionAlive` 登记）；2 个变异体
  （吊销判定移回副作用之后 / 吊销前先 `SessionAlive`）均先编译通过再变红、还原复绿。
- **`server.users[]` 省略 role 不再静默提权成 admin**：`validateServer` 原先把角色校验
  直接委托给 `rbac.Parse(u.Role)`，而 `Parse("")` 为兼容「只有 `server.token` 一个凭据」
  的老部署返回 admin。但该历史单凭据路径并不经过 `Parse`（由 `NewStore` 的 `legacyToken`
  参数直接建 admin），`server.users[]` 则是引入 RBAC 时一起出现的多身份入口、从无「省略
  role 也合法」的历史。于是「忘了写 role」的一条 `users[]` 条目会静默拿到 admin——把一次
  配置笔误变成一次提权，且往往只在线上权限失控时才被发现。现在 `validateServer` 对
  `users[]` 显式拒绝空白 role（`role is required (viewer/operator/admin)`），配置期
  fail-closed（`Open` 启动加载与热更新 apply 都走 `Validate`）。测试
  `TestValidateUsersRoleRequired`（空串与纯空白都拒绝）、`TestValidateUsersRoleValid`
  （viewer/operator/admin/大小写均接受）、`TestValidateUsersRoleUnknown`（未知角色仍按
  未知报错而非误报缺失）；2 个变异体（去掉空校验、改用不 TrimSpace 的裸比较）均先编译
  通过再变红、还原复绿。
- **客户端 `X-Request-Id` 有界，堵住审计记录被超大字段放大后挤出保留窗口**：
  `ServeHTTP` 此前直接采用客户端提供的 `X-Request-Id`：原样回写响应头、并写进
  每条审计记录的 `RequestID` 字段。请求 ID 本应只是关联用的短标识，但这个入口
  让对方能把它塞到 `MaxHeaderBytes`（默认 1MiB）那么长——一条请求就能把一个
  字段放大成近 1MiB 的审计记录；配合审计保留策略，攻击者用少量超大 ID 请求即可
  把真实审计记录挤出保留窗口（等保「审计记录保护」的可用性面），也顺带把响应头
  撑大、并留下响应头注入/日志伪造的空间。现在 `ServeHTTP` 只采用通过
  `safeRequestID` 校验（长度 ≤128、仅字母/数字与 `- _ . : / = + @`）的客户端 ID，
  超长或含控制字符一律丢弃、改用服务端生成的 `req-...`，不因此让请求失败。测试
  `TestRequestIDRejectsOversized`（5KB ID 既不被回写也不进审计、审计里是服务端
  短 ID）、`TestRequestIDRejectsControlChars`（含 `\r\n` 的注入串被丢弃）、
  `TestRequestIDAcceptsValid`（合法 trace id 原样透传）、
  `TestSafeRequestIDBoundary`（恰好上限接受、超一字节拒绝）；3 个变异体（接受任意
  非空、去掉长度上限、放行控制字符）均先编译通过再变红、还原复绿。
- **同一凭据不得分给两个身份（按 Token 哈希去重）**：北向凭据有两种写法——
  明文 `token` 与其 SHA-256 十六进制 `tokenSha256`。此前去重只比明文字符串，
  抓不到「A 用户写 `token:X`、B 用户写 `tokenSha256:sha256(X)`」这类跨写法重复，
  也抓不到两个用户配同一个 `tokenSha256`。两种写法落到同一哈希时，
  `Authenticate` 只会命中排序后靠后的那条记录——两个不同角色的用户共用一个
  凭据，实际生效的角色随配置数组顺序漂移，等保「身份标识唯一」被破坏。

  现在 `NewStore`（`seenSum`）与配置期 `validateServer`（`seenHash`）都按 Token
  哈希去重；历史 `server.token` 与某用户凭据同哈希时保持兼容、跳过该用户而非
  报错（与 `NewStore` 的 `legacyToken` 语义一致，老配置不因重复凭据启动失败）。

  测试 `TestRejectDuplicateCredentialByHash`（明文+同哈希拒绝 / 两用户同哈希
  拒绝 / legacy 同哈希跳过且只留一条）、`TestValidateUsersDuplicateCredentialByHash`
  （配置期同样三态）；4 个变异体（去掉 `NewStore` 的 seenSum 检查、legacy 不再
  查 seenHash、去掉配置期哈希检查、去掉 legacy 跳过）均先编译通过再变红、还原复绿。
- **`POST /auth/revoke-all` 始终豁免调用方，堵住把所有 admin 锁死的脚枪**：
  `revoke-all` 的 `except` 是可选字段，旧实现把「空 except」当成「无豁免、全部
  吊销」——于是执行吊销的管理员自己也被一并下线。多副本部署里一次忘传 `except`
  就能把所有 admin 全部锁死，把一个「及时关闭会话」的处置动作变成可用性事故。
  现在 `authenticate` 把当前会话 Token 的 sha256 放进 `Actor.TokenHash`，
  `authRevokeAll` 把它作为**恒定豁免**再叠加请求里额外的 `except`（`RevokeAll`
  改为可变参、支持多豁免）：调用方自己永远保活，其余会话照常吊销。测试
  `TestAuthRevokeAllEmptyExceptKeepsCaller`（空 except：调用方存活、非调用方
  admin 被吊销）；3 个变异体（不豁免调用方、`authenticate` 不填 `TokenHash`、
  `RevokeAll` 忽略豁免集）均先编译通过再变红、还原复绿。
- **单次报警确认的 ID 数上限，收窄单条请求工作量与审计记录大小**：
  `POST /api/v1/alarms/ack` 的 `ids` 数组此前只受 `MaxBodyBytes`（默认 4MB）
  约束。数万个 ID 会逐个进 `AckMany` 校验，并最终被 `strings.Join` 成审计记录
  的 `Target` 字段——一个请求就能做无界工作，还写出一条近 4MB 的审计记录，
  配合保留策略可把真实记录挤出保留窗口（与 `X-Request-Id` 放大同类）。现在加
  `maxAckIDs`（1000）上限：超限整条 400、处理器根本不执行；需要「全部确认」
  用 `all=true`，不必列举每个 ID。测试 `TestAlarmsAckBatchIDCap`（恰好上限
  放行、超一即拒且 backend 不被调用）；2 个变异体（去掉上限、边界写成 `>=`）
  均先编译通过再变红、还原复绿。
- **报警确认 ID 上限在运行期 chokepoint 再挡一次（堵 `/command` 旁路）**：
  `/command` 的 `alarm.ack` 动作不经过 `/alarms/ack` 处理器，会把 `params.ids`
  直接交给 `Runtime.AckAlarms`——那里的 `strings.Join(ids, ",")` 同样进审计
  `Target`、逐项进 `AckMany`，上一提交在 HTTP 层加的上限被这条旁路绕过。现在
  `AckAlarms` 自身加同一上限（`maxAckIDs` 1000），所有入口共用。测试
  `TestAckAlarmsIDCap`（超限报 `at most`、恰好上限不命中上限错误）；2 个变异体
  （去掉运行期上限、边界写成 `>=`）均先编译通过再变红、还原复绿。
- **历史聚合查询加扫描上界，收窄单请求最坏工作量**：`internal/history` 的原始
  查询按 `Limit` 截断，但 `Step>0` 的聚合分支只受 `MaxBuckets`（桶数，5000）
  约束、不约束扫描量。一个高频点位的整保留窗口可达百万行，单条聚合请求就能把
  最坏工作量放大——审计查询早有 `maxScanRecords` 同类上限，历史聚合没有。
  
  现在加 `MaxScanRecords`（`1<<20`，与审计同量级）：扫描超限即停并置
  `Truncated=true`，客户端已消费该标志，不会把「部分聚合」误当全量。
  
  测试 `TestQueryAggregatesScanBounded`（超限置 Truncated 且扫描量止于上限、
  恰好上限不命中边界）；3 个变异体（去掉上限、边界写 `>=`、置停但不置
  `Truncated`）均先编译通过再变红、还原复绿。
- **`X-Idempotency-Key` 有界且仅含安全字符**：写请求的幂等键此前不校验，直接
  拼进 runtime 幂等表的 map key（512 条上限），集群模式下还随写请求进 raft 日志
  与快照复制到各副本。它来自客户端头、可达 `MaxHeaderBytes`（默认 1MiB），几百条
  即可撑出数百 MiB 内存、并把超大键复制进日志/快照（与 `X-Request-Id` 放大同类）。
  
  现在 `doWrite` 用 `isSafeHeaderToken`（长度 ≤128、仅 `[A-Za-z0-9-_.:/=+@]`）校验；
  与 `X-Request-Id` 不同，非法键不静默丢弃而是整条 400——静默忽略会让客户端以为
  「已去重」而实际没有、破坏重试语义。
  
  测试 `TestWriteRejectsBadIdempotencyKey`（正常键透传、超长拒且后端不被调用、
  含换行控制字符拒、恰好上限放行）；3 个变异体（去掉校验、边界写 `>=`、去掉
  字符集检查）均先编译通过再变红、还原复绿。
- **`Accept-Language` 解析有界**：`i18n.Negotiate` 在每条错误响应（含未认证
  404/401）上解析客户端 `Accept-Language`，此前无界地把该头（可达
  `MaxHeaderBytes` 默认 1MiB）`strings.Split` 成几十万片段再对几十万候选排序——
  一个塞满逗号的 1MiB 头就能做几十万次分配 + O(n log n) 排序（每请求 CPU/内存
  放大，资源滥用面）。
  
  现在 `preferredTags` 先把头截断到 `maxAcceptLanguageLen`（512 字节）再 split，
  并最多考虑 `maxAcceptLanguageTags`（16）个候选；真实浏览器头只有三五个标签，
  远超此限。测试 `TestPreferredTagsBounded`（超长逗号头候选封顶、头超长但中文在
  开头仍选中、中文落在 512 字节外被丢弃退回默认、正常头不受影响）；2 个变异体
  （去掉长度截断、去掉候选数上限）均先编译通过再变红、还原复绿。
  
  顺带补齐 9 条此前遗漏的 `Errf` 中文译文（`internal/i18n` 校验此前未纳入受影响
  包测试集而暴露）。
- **SSE 订阅 points 模式数有界**：`/api/v1/stream` 的 `parsePatterns` 此前无模式
  数上限，`patterns.match` 对 `p.list` 逐条匹配，而 `filter` 对 `cache.Set` 发布的
  每个采样都调用一次——`cache.Set` 在采集主链路上。一个带超大 `points` 列表的 SSE
  连接（`PermRead` 即可）会让每条样本都做 O(N) 匹配，拖慢所有节点的样本写入（跨
  连接放大，资源滥用面）。
  
  现在加 `maxStreamPatterns`（256）：超限 `parsePatterns` 返回 400；实时订阅点位
  数实际很小（或用通配符一条覆盖），256 已远超实际需要。测试 `TestStreamPatternCap`
  （恰好上限放行锁边界、超限 400 且错误串含 `at most`）；3 个变异体（去掉上限、
  边界写 `>`、check 移到 append 后并写 `>=`）均先编译通过再变红、还原复绿。

## [0.1.0] - 2026-11-29

### Added

- 30+ 协议驱动：Modbus（RTU/ASCII/TCP/从站/位写/FC15/FC22 掩码写）、S7（S7comm/ISO-on-TCP/块目录与上传/DB STRING）、OPC UA（二进制客户端/订阅推送/北向服务端）、MQTT（3.1.1 南向订阅 + 北向上报/Sparkplug B）、IEC 60870-5-104（总召唤+主动上送+命令）、IEC 101（串行远动）、DNP3（主站/内置从站/冻结计数器/模拟量输出）、BACnet-IP（对象属性读写/写 NULL  relinquish /优先级透传）、BACnet MS/TP（主站/从站/双 CRC 分帧）、KNXnet/IP（隧道主站/编解码）、IEC 61850（MMS 主站/内置 IED）、EtherNet/IP CIP（显式报文/大标签分片读写）、FINS/TCP（欧姆龙）、Host Link（上位链接 FINS）、M-Bus（EN 13757-2/3）、DLMS/COSEM（IEC 62056）、SL 651（水文监测）、MTConnect（主站/内置 Agent）、CoAP（主站/服务端/ Observe 订阅）、DLT645（多功能电能表）、CJ/T 188（户用计量仪表）、SNMP（v1/v2c/v3/USM）、ADS/AMS、SECS/GEM、三菱 MC 3E、Mewtocol、Toledo、virtual（故障注入）、computed（计算点驱动/零依赖表达式引擎）
- 安全基线：RBAC（三角色 viewer/operator/admin + 九权限 + 命令危险分级 + 未知角色拒绝）、审计哈希链（SHA-256 防篡改/防删除/重启续链 + 文件 0o600 权限）、TLS 1.2 下限钉死（防 `GODEBUG=tls10server=1` 降级）、API 统一安全响应头（`nosniff`/`DENY`/`no-referrer`/`no-store`，含 401/404/CORS 预检路径）、Token 最小复杂度（≥16 字符 + 禁弱口令占位符）
- 登录失败锁定 + 全局熔断 + 会话闲置超时 + 可信代理白名单：per-IP 失败计数（默认 5 次锁定 15 分钟）、全局熔断（默认 20 次/5 分钟）、Token 闲置超时（默认 30 分钟，`tokenIssuedAt`+`tokenMaxAge`）、XFF 真实 IP 提取防反代误锁
- 边缘自治：Outbox 断网补发（有界 NDJSON 段 + 保留策略）、配置版本快照 / 一键回滚 / diff 查看、灰度发布（staged rollout + 观察窗口 + 失败率超阈值自动回滚）、进程级看门狗（检测「进程活着但采集中枢卡死」）、心跳文件 stale 降级
- 数据契约双版本：`schemaVersion` / `contractVersion`，v2 双发过渡（两条独立 Outbox lane，运行期热切不重启采集），覆盖 MQTT/Webhook/Journal；Sparkplug B 自带契约、不参与 JSON v2 双发
- 时钟监测：单调钟跳变检测（`internal/clockmon`，阈值 1s，四态 unknown/ok/drifted/jumped），health / 指标（`uic_clock_jumps_total`/`uic_clock_offset_seconds`/`uic_clock_last_jump_seconds`）/ 日志三维度输出
- 跨平台构建：linux/amd64 · linux/arm64 · windows/amd64 三平台二进制，Makefile 统一入口 `make build/vet/fmt/test/race/check/release/sbom`，CycloneDX SBOM 内嵌
- 发布通道：SBOM 内嵌 + ed25519 清单签名 / 验签（`uic release sign|verify` + `make release-sign/release-verify`），清单覆盖 SBOM 与三平台二进制，默认拒绝未签名清单，公/私钥严格区分，路径只允许 base name 防目录遍历
- 离线升级包（`uic makepkg / uic upgrade`）：gzip+tar 包内含 manifest.json + 可选签名 + 二进制，校验分层（来源 ed25519 + 完整性 sha256 + 适配性 os/arch），安装走 tmp+rename 并先备份旧二进制到 `.bak`，需 `-yes` 确认人工闸
- 实例标识消歧：默认 clientId/nodeId 带稳定实例身份，同站点多实例部署可区分
- 网络探测端点：`GET /api/v1/diagnostics/probe` 只探测配置里已声明的通道，不接受任意主机（防 SSRF）
- 北向 API 错误消息中/英双语（code 不变、message 按语言渲染）
- 驱动能力声明机读事实源：`internal/driver/spec52_test.go` 对 17 驱动 × 7 能力维度逐行断言，暴露并修正两处文档漂移（opcua Discovery、virtual Subscribe/Browse）

### Changed

- 北向数据契约 v2 双发过渡：同一条采集数据经两条独立 Outbox lane（`<transport>` + `<transport>#v2`）同时发 v1 与 v2，运行期原子热切不重启采集
- 集群多实例 leader 选举：raft 全状态机复制纯包（`internal/consensus`），站点级 json MQTT 控制面只由 leader 发布，非 leader 不误发 `$birth/$state/$death`
- 配置链路凭据信封加密（AES-256-GCM）：写盘前加密、读盘后解密，KEK 来自环境变量 `UIC_CONFIG_KEK` 或派生自 `server.token`
- MQTT 南北向 TLS 显式开启：`transport.tls` / `northbound.mqtt.tls` 字段不再被静默忽略；协议下限钉死 TLS 1.2，握手失败不回退明文，配置期拒绝孤儿证书字段与未声明 TLS 能力的驱动配 `tls=true`
- 站点侧配置只读镜像端点：为中心配置下发铺路
- SNMP v3  Walk 接 GetBulk：大表遍历不再退化成 N 次往返

### Fixed

- 窗口引用纳入计算点环检测，拒绝纯窗口 / 混合依赖环
- 重启段边界取真实 min/max，修复非单调段查询漏样本
- CoAP Observe 对 CON 通知逐条回 ACK（RFC 7641 §4.5）
- TLS fail-closed：`enabled` 却无证书且无 `auto` 时配置期拒绝，不再静默降级明文；同时实现 `server.tls.auto` 自签证书
- 25+ 驱动双轴复核（Modbus/S7/OPC UA/EnIP/FINS/MC/HostLink/Mewtocol/BACnet/BACnet-MSTP/IEC 104/IEC 60870/DNP3/DLMS/DLT645/CJT188/M-Bus/SNMP/MTConnect/CoAP/virtual/computed）：部分失败契约、写路径范围校验、质量码派生、滞留帧排空、链路判死即时唤醒、解码宽度精确校验等
- 协议合规审计修复：7 处对外线格式偏差与轻项
- 历史段索引上下界取段内极值，避免非单调时间导致整段漏查
- Outbox Pending 遇中段损坏记录不再连带丢弃前面未确认的好记录
- TCP 不再用 5s 兜底静默截断协议层设置的 deadline
- 数值编码收口范围校验，堵住 Modbus/Mewtocol 写值静默越界
- 设备超时继承所属 channel，而非 `Channels[0]`
- CSV length 列上限跟着协议走，ADS 长变量不再被误拒
- MQTT 并发 Ping 在死链路上不再误报成功；dropConn 只对当前连接生效；订阅窗口自锁；QoS1 packet id 跳过在飞者消除回绕覆盖竞态
- Sparkplug：序号改为边缘节点级、序数 0 必须上线、NDEATH 不带序号、只扮演 Edge Node、QoS/retain 按消息类型定死、删除即清 retained
- SNMP：删除幻影标签 0x47、v3 摘要截断按标准表、重发真正生效且每轮换 salt、入站校验时间窗口、双轴复核 v1/v2c（OID 首弧回绕/写路径质量码/链路失败样本保留）
- IEC 61850：会话层 LI 的 255 走长形式；decodeUnsigned 拒绝前导 0xFF；Initiate servicesSupported 位图收窄到实际实现
- OPC UA：订阅重连先关闭旧连接避免泄漏 TCP fd；写路径分块结果不丢失；StatusChangeNotification diagnosticInfo 用 1 字节掩码
- DNP3：控制写 index 超过 0xFFFF 用 32 位前缀；连接后激活非请求响应 IIN 报重启/溢出；组 41 模拟量输出补 CommandStatus；transport 序号与分片发送串行化；写失败不洗白错误类别
- KNX：awaitValue 清理 deadline 时不得解引用已置空的 c.link（防 panic）
- DLMS：A-XDR 字符串长度按单字节 0..255 解析；null-data 应答按坏质量上报；date_time 年字段按整段 0xFFFF 判未指定；Register 取不到 scaler 时判坏
- DLT645：写通信地址成功后回填连接地址；从站回实际地址（非回显 AA）；广播读/写静默；结算日 2 月 30 日拒绝
- CJ/T 188：异常应答数据域按标准解析为 SER+ST(2)；数据标识按 2004 标准改为大端传输
- M-Bus：变长记录按 LVAR 形态解码；CI=70h/71h 错误应答作为协议错上抛；按 EN 13757-3:2018/2025 Table 5 修正 LVAR 表；transact 尊重 retryable 标记
- IEC 60870：测量值 QDS 品质位按标准位序解码；补步位置与位串；补调节步命令 C_RC_NA_1
- EnIP：STRING 声明长度超过实际数据时报错；Write Tag Fragmented 接受 0x06 partial transfer；bytes 重读元素数越 16 位上限时按地址错拦下；滞留帧排空
- FINS：跨块读保留好样本；写路径范围校验
- MC：结束码分类；滞留帧排空；读写短路；部分样本保留
- HostLink：读部分失败接线；写结果逐项化；labels.options 非法值显式报错
- Mewtocol：质量码从错误码派生；T/C 分组读不被坏点位顶偏；索引寄存器宽度；多帧 span 解码
- virtual：Subscribe/Browse 能力位改 `CapUnsupported`；disconnect 故障注入遵守 faultAt
- computed：计算点 int64/uint64 越界按开区间判坏
- Sparkplug reconnect 用例快照竞态；NBIRTH 重连用例时序修正
- 指标标签归一化补全报警路由与 404 子路径，杜绝基数泄漏
- 进程级看门狗 onJump 回调移到锁外，修复 Sample/Snapshot 自锁死锁
- 单节点 raft 测试等 bootstrap 配置 commit，消除启动竞态
- 条件缺级别时判坏而非放行（fail-closed）

### Security

- 配置链路凭据信封加密（AES-256-GCM），消除落盘明文（R-2）
- 登录失败锁定 + 全局熔断 + 会话闲置超时 + 可信代理白名单（R-3）
- Token 到期强制更换（`tokenIssuedAt` + `tokenMaxAge`）（R-4）
- AST 测试守护工具链 advisory 不可达前提，收口依赖面零 goroutine 缺口（R-5）
- 发布通道清单 ed25519 签名 / 逐产物 sha256+大小双重校验，默认拒绝未签名清单（R-6）
- TLS 改 fail-closed 并实现 `server.tls.auto` 自签证书，消除静默降级（R-1）
- MQTT 南北向 TLS 显式开启，协议下限钉死 TLS 1.2，握手失败不回退明文
- 敏感密钥用后清零：`internal/secret.Wipe([]byte)` 尽力清零原语，接进配置信封 KEK 与 release 签名私钥
- MQTT 现场集成验证（opt-in）：裸客户端 + 生产代码 mqtt_sink 对真 broker 的协议语义验证
