# 子项目 · 欧姆龙 Host Link 驱动设计

## 0. 背景与目标

`plc-vendor-gap-assessment.md` 把「欧姆龙 Host Link」与「Host Link C-Mode」两页列为缺口。
两页共用同一套 **ASCII 外壳**（`@` + 单元号 + 头代码 + 正文 + FCS + `*CR`），差别只在「头代码 + 正文」：

- **FA 帧**：`FA` + 响应等待时间(1) + ASCII 化的 FINS 帧。走 FINS 命令，支持全部内存区与位访问。
- **C-mode**：`RR/RD/WR/WD` 等经典命令。地址与字数都是 4 位十进制，**没有位命令**。

本仓库已有 `fins`（FINS/TCP、FINS/UDP）的完整命令体与地址表（`Uic.Codec.Fins`），
也有串口传输层（`ByteStreams` 的 `serial`）。Host Link 只差最外一层的 ASCII 封装、
FCS，以及 FINS 直连时更短的四字节头。

**目标**：新增协议名 `omron-hostlink`，设备标签 `mode: fins|cmode`（缺省 `fins`）。
一条会话按 `mode` 选择负载；两种负载共用会话、超时、拆链与质量映射。

**非目标**：跨网络路由（直连 ICF=`00`，`DNA`/`DA1` 一律 `00`，配置里出现路由意图明确拒绝）；
C-mode 的位命令（手册无此命令，位点只能走 `mode=fins`）；C-mode 多帧响应拼接
（把单帧读窗口卡在 30 字，把复杂度挡在协议边界之外）。

## 1. 协议口径（依据 W342-E1-14）

### 1.1 ASCII 外壳

```
请求/响应： @ + 单元号(2, BCD) + 头代码(2) + 正文 + FCS(2) + '*' + CR
```

- **单元号**：0..31。32..99 不是合法单元号，配错会让 PLC 直接不回帧。
- **FCS**：从 `@` 到正文最后一个字符，逐 **ASCII 字符** 异或，输出两位大写十六进制。
  异或的是字符本身（`'4'`=0x34），不是字符解码出的十六进制字节（0x40）；小于 0x10 必须补前导零。
- **命令上限 1114 字符、响应上限 1115 字符**（W342 §3-5-3 Note）。

### 1.2 FA 帧（FINS over Host Link）

请求：

```
@ + 单元号(2) + 'FA' + 等待(1) + FINS帧(ASCII hex) + FCS + '*CR'
```

- `等待` 是响应等待时间 0..F，单位 10 ms，**一位**十六进制。
- FINS 头是 **直连四字节**：`ICF`(=00，不使用网关) + `DA2` + `SA2` + `SID`，
  之后是与其他 FINS 传输完全相同的命令体（`MRC/SRC` + 6 字节寻址参数 + 数据）。
- 响应正文多两位等待时间回显（`00`），即 `@ + 单元号 + 'FA' + '00' + FINS响应(hex)`。
  解析时按**奇偶性**判定回显长度（FINS hex 长度必为偶数）：去掉 2 位后仍为偶数 → 两位回显，
  否则一位。猜错时长度必为奇数，解析直接失败，是自校验的。

### 1.3 C-mode

| 读 | 写 | 区 | 地址范围 |
|---|---|---|---|
| `RR` | `WR` | CIO | 0000..6143 |
| `RD` | `WD` | DM | 0000..9999 |

- 读请求：`@ + 单元号 + 命令 + 起始字(4, 十进制) + 字数(4) + FCS + '*CR'`。
- 读响应：`@ + 单元号 + 命令 + 结束码(2 hex) + 数据(每字 4 hex，高字节先) + FCS + '*CR'`。
- 写请求：`@ + 单元号 + 命令 + 起始字(4) + 数据 + FCS + '*CR'`；写响应只带结束码。
- **单帧读最多 30 字**（首帧正文上限），因此 cmode 读窗口上限设为 30 字，主动避免多帧。
- **无位命令**：位点与 bool 点在 cmode 下必须在组帧前拒绝，消息点名改用 `mode=fins`。

结束码：`00` 正常、`13` FCS 错误、`14` 格式错误、`15` 条目数错误、`18` 帧长错误、
`21` CPU 错误、`A3/A4/A5/A8` 发送数据异常。

### 1.4 地址语法

- `mode=fins`：直接复用 `FinsAddress` 的区域名称与位后缀（`CIO:100`、`DM:100.3`、`EM7:100`），
  区代码表与 FINS/TCP 是同一份事实来源。
- `mode=cmode`：只接受 `CIO`（0..6143）与 `DM`（0..9999）；其他区名明确拒绝并提示用 FA。

## 2. 驱动行为

- `OnAsync`：探活读 `CIO:0` 一个字。只探读不探写——写探活会改动产线设备状态。
- `ReadAsync`：逐点解析 → 同区严格相邻的字合并成一个窗口 → 一次请求。
  `mode=fins` 的单请求上限由响应长度反算：一条响应最多 1115 字符，一个字占 4 字符，
  扣掉外壳与 FINS 头后取 250 字（不是 FINS 的 499 字）；`mode=cmode` 上限 30 字。
- `WriteAsync`：FA 走 FINS 写；cmode 走 `WR/WD`。写失败不自动重试（Host Link 写没有幂等标记）。
- 读在 `Connection` 级失败上重建链路重试一次；超时不重试。
- 单例键摊平为 `HostLinkBasics`（含 `DeviceId`、`Unit`、`Mode`、传输与串口参数），
  避免两台只单元号相同的 PLC 被判定为同一实例。

## 3. 进程内从站（回环用）

- `Uic.Sim.HostLink` 提供 `HostLinkSlaveModel`（按区名 + 字地址存 word）、
  `HostLinkSlaveHandler`（纯函数，解析请求行 → 响应行）与 `HostLinkTcpSlaveServer`（串口服务器形态）。
- 从站解析与主站组帧**分开实现**：若复用主站编码器反解请求，同一处布局错误会在两端抵消，
  回环测试就抓不到。共用只有 FCS 这个纯函数与头代码常量——FCS 的定义由黄金值在 codec 用例里
  单独钉住（手算 ASCII 异或值 + 两位补零），所以它不是「两端互相印证」的那类事实。
- PTY 回环用真 tty 层（7 位数据位 + 偶校验），钉住 ASCII 帧在 7 位链路上的行为。

## 4. 错误处理与边界

| 场景 | 处理 |
|---|---|
| `unit` > 31 / `wait` > 15 | Unsupported，构造期拒绝 |
| `mode` 非法 | Unsupported，不静默退回 FA |
| `transport` 非 serial/tcp | Unsupported |
| cmode 下的位点 / bool 点 | Address，消息点名「use mode=fins」 |
| cmode 下越界地址或 >30 字 | Address，组帧前拒绝 |
| FA 下 bool 点缺 `.bit` | Address（与 `fins` 一致） |
| 坏 FCS / 缺 `*` / 错起始符 | Protocol |
| 非零结束码 | 按结束码映射为 Address/Protocol |

## 5. 测试纪律

- 每处新增断言做独立扰动验证（改坏 → 只跑相关用例确认 FAIL → 还原，sha256 校验）。
- build 退出码 0。
- 用例只增不删；`ContractTests` 协议数 26 → 27。
- 帧布局对照 W342-E1-14 逐字节确认；未确认区域明确拒绝。

## 6. 交付物清单

1. `Uic.Codec.HostLink`：`HostLinkConstants`、`HostLinkFcs`、`HostLinkFrame`、`HostLinkFins`、
   `HostLinkCMode`。
2. `Uic.Codec.Fins`：`FinsMessage.BuildDirectMemoryAreaRead/Write` 与 `ParseDirectResponse`
   （直连四字节头），命令体与网络帧共用一份 `BuildBody`/`ValidateWritePayload`。
3. `Uic.Driver.HostLink`：`HostLinkBasics`、`HostLinkDaq`、`HostLinkReadPlanner`、`HostLinkFactory`；
   `Program.cs` 注册。
4. `Uic.Sim.HostLink`：`HostLinkSlaveModel`、`HostLinkSlaveHandler`、`HostLinkTcpSlaveServer`。
5. 测试：`HostLinkCodecTests`、`HostLinkBasicsTests`、`HostLinkSlaveTests`、
   `HostLinkLoopbackTests`、`HostLinkSerialTests`；`ContractTests` 27。
6. 文档：同步协议数、两页 ❌→✅ 与 B 档计数。
