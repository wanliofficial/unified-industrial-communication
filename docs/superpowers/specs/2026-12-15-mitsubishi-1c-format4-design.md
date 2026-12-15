# 三菱 1C 帧格式 4（`mitsubishi-1c` 的 `frameFormat`）设计

- 日期：2026-12-15
- 分支：`net10-beta`
- 前置：[计算机链接 1C 帧（格式 1）设计](2026-12-15-mitsubishi-1c-design.md)、
  [P0 协议变体设计](2026-12-13-protocol-variants-p0-design.md) Part B
- 状态：设计定稿（实现前）

## 0. 背景与目标

1C 帧（计算机链接）已按格式 1 落地：`mitsubishi-1c`、串行 ASCII、`ENQ/ACK/NAK/STX/ETX`
划界、两位和校验、无长度字段。格式 1 覆盖了 FX3U-232/485、QJ71C24 的默认配置。

但手册 `SH-080008-AB` §4.2 把 1C 帧的**消息封装**分成 Format 1–4，且格式是**模块侧
设置**（Engineering 工具设「格式 1 / 格式 4」与是否带和校验，p.36）。现场若把模块设成
格式 4，主站按格式 1 发帧会直接收不到应答。本设计补上**格式 4**，让同一驱动能跟随模块的
格式设置。

**目标**：给 `mitsubishi-1c` 增加一个设备标签 `frameFormat`（`1` | `4`，默认 `1`），实现
格式 4 的组帧与收帧。**协议数不变（22）**，不新增协议名。

**非目标**（见 §6）：格式 2/3/5、2C/3C/4C 帧代际、Frame ID No.、和校验可关闭。

## 1. 事实来源

一手手册：**`SH-080008-AB` MELSEC Communication Protocol Reference Manual**。本地抽取文本
`/tmp/opencode/sh080008.txt`，PDF `/tmp/opencode/sh080008.pdf`。

| 事实 | 手册位置 |
|---|---|
| Format 1/2/3/4/5 的消息封装定义（含 Format 4 = 尾部 `CR LF`） | §4.2 p.29–33（Format 4 在 p.32，行 1458–1506） |
| Frame ID No. 表：4C=`F8`、3C=`F9`、2C=`FB`、**1C = Not required** | §4.3 p.36（行 1719–1745） |
| 格式 4 的和校验范围图（`CR LF` 在和校验之后，不在范围内） | §4.3 p.37（行 1769–1799） |
| 1C 帧的报文体（访问路径 = 站号 + PC 号；请求 = 命令 + 消息等待 + 字符区） | §17 p.344–345 |
| 控制码表（`STX/ETX/ENQ/ACK/LF/CR/NAK`） | §4.3 p.34（行 1594–1606） |
| 格式 4 下 `EOT`/`CL` 也带 `CR LF`（复位序列） | §4.3 p.34（行 1619–1628） |

**三点已钉死**（对照格式 1 的差异只有一处）：

1. **格式 4 的 1C 帧不加 Frame ID No.**。Frame ID 表的 `F8/F9/FB` 属 4C/3C/2C 帧代际，
   「1C frame = Not required」（p.36）。§17 的访问路径只有站号 + PC 号。
2. **和校验范围不变**：站号起至最后一个数据字符（`STX` 含 `ETX`），**不含 `ENQ`/`STX`、
   不含 `CR LF`**；`CR LF` 永远出现在和校验**之后**（p.37 格式 4 范围图）。
3. **三种回包各 `+2` 字节**：`ACK` 5 → 7、`NAK` 7 → 9、`STX` 按请求点数 `+2`。

## 2. 帧布局

格式 4 = 格式 1 的报文体 + 尾部 `CR LF`（`0DH 0AH`）。报文体（站号/PC/命令/消息等待/
软元件/点数/写数据）、软元件表、编号基数、位/字打包、和校验算法**完全不变**。

| 报文 | 格式 1（已实现） | 格式 4（本设计） |
|---|---|---|
| 请求 | `ENQ` + 站号2 + PC2 + 命令2 + 等待1 + 软元件 + 编号 + 点数2 + [数据] + 和校验2 | 同左 + `CR LF` |
| 读成功 `STX` | `STX` + 站号2 + PC2 + 数据 + `ETX` + 和校验2 | 同左 + `CR LF` |
| 写成功 `ACK` | `ACK` + 站号2 + PC2（定长 5） | 同左 + `CR LF`（定长 7） |
| 异常 `NAK` | `NAK` + 站号2 + PC2 + 错误码2（定长 7） | 同左 + `CR LF`（定长 9） |

### 2.1 黄金帧（由格式 1 黄金帧 + `0D 0A` 推导）

站参数固定：站号 `00`、PC 号 `FF`、消息等待 `0`。每串都在格式 1 黄金帧后追加 `0D0A`，
和校验值**不变**（`CR LF` 不在和校验范围内）。

| 报文 | 格式 4 hex |
|---|---|
| 读 D100×3（`WR`） | `0530304646575230443031303030333244` + `0D0A` |
| 读 M100×12（`BR`） | `05303046464252304D3031303030433331` + `0D0A` |
| 写 D100×2（`WW`，数据 1234 ABCD） | `05303046465757304430313030303231323334414243443035` + `0D0A` |
| 写 M50×12（`BW`） | `05303046464257304D3030353030433031313130313030303030313746` + `0D0A` |
| 读 TN10×2（`WR`，`TN010` 三位编号） | `0530304646575230544E30313030323541` + `0D0A` |
| D100..102 响应（1234 5678 9ABC） | `0230304646313233343536373839414243033932` + `0D0A` |
| M100..111 响应（101010101010） | `0230304646313031303130313031303130033335` + `0D0A` |
| 写成功 `ACK` | `0630304646` + `0D0A` |
| 异常 `NAK`+`02` | `15303046463032` + `0D0A` |

## 3. 配置

在 `mitsubishi-1c` 设备的 `labels` 上增加 `frameFormat`：

```json
{
  "id": "fx-1c-1",
  "protocol": "mitsubishi-1c",
  "transport": "serial",
  "serial": { "port": "/dev/ttyUSB0", "baud": 9600, "dataBits": 7, "parity": "even", "stopBits": "one" },
  "labels": { "frameFormat": "4" }
}
```

| 项 | 规则 |
|---|---|
| `labels.frameFormat` | `1` 或 `4`，默认 `1`；其余值 `Unsupported` 并点名合法集 |
| 出现在 3E/1E 设备上 | 创建期 `Unsupported`（与 `networkNo`/`monitorTimer` 同一哲学，点名该删的标签） |
| 同一物理口 | 格式是**模块侧设置**（一个模块一种格式），同口设备必须用同一个 `frameFormat`；文档写明，不静默改写 |

`frameFormat` 进 `MitsubishiBasics.FrameFormat` 属性。单例键由 `StructuralEqualityComparer`
反射公共属性，**自动纳入**，格式 1 与格式 4 不会共用一条会话。

## 4. 架构

### 4.1 codec 层（`Uic.Codec.Mitsubishi`）

- `Mc1cConstants` 增：`enum Mc1cFormat { Format1 = 1, Format4 = 4 }`；`Cr = 0x0D`、`Lf = 0x0A`；
  `TrailerLength(Mc1cFormat)`（格式 1 为 0、格式 4 为 2）。
- `Mc1cCodec` 携带 `Format` 字段（默认格式 1）。`Mc1cCodec.For(Mc1cFormat)` 返回按格式缓存的
  单例；`Instance` 保留为格式 1（从站默认 / 向后兼容）。**`IMcCodec` 接口零改动。**
- `Build`：和校验之后按格式追加 `CR LF`。
- `ResponseBodyLength`：格式 4 在 `ACK`/`NAK`/`STX` 三型各 `+2`。
- `GuardFrame`：按格式算 trailer（0 或 2），据此定位 `ETX`/和校验/错误码；`CR LF` 缺失或
  内容不对即 `ProtocolError`。和校验范围仍到最后一个数据字符（`frame[1..^（sum+trailer）]`）。
- `GuardEcho`、地址解析、窗口、上限：不变（`GuardEcho` 只看 `frame[1..5]`，与格式无关）。

### 4.2 驱动层（`Uic.Driver.Mitsubishi`）

- `MitsubishiBasics` 增 `Mc1cFormat FrameFormat { get; init; } = Mc1cFormat.Format1;`。
- `MitsubishiBasics.From`：`Frame == Mc1C` 时读 `labels.frameFormat`（默认 1，只收 1/4）；
  非 1C 时若出现该标签则拒绝（并入 `Guard1eLabels` / 3E 的标签校验）。
- `Codec()`：1C 返回 `Mc1cCodec.For(FrameFormat)`；其余代际不变。
- 读/写/窗口/`.bit` 读-改-写/探活/串口总线：一行语义不改（格式只在 codec 内部生效）。

### 4.3 内置从站（`Uic.Sim.Mitsubishi`）

- `Mc1cSlaveHandler.Handle`、`Mc1cStreamSlave` 增 `Mc1cFormat format = Mc1cFormat.Format1` 参数。
- 组响应 `ACK`/`NAK`/`STX` 时按格式追加 `CR LF`；解析请求时先剥/校验尾部 `CR LF`
  （和校验范围仍到最后一个数据字符），`TryTakeFrame` 的长度公式 `+ trailer`。
- 仍**不接进 `uic sim`**（模拟器没有串口监听）；格式 4 只在测试的 pty 回环上用。

### 4.4 注册

不新增协议名、不改 `CreateDaqs`；`ContractTests` 协议数保持 **22**。`frameFormat` 只是设备标签。

## 5. 测试与验收

新增用例放 `1c-f4/*`（与既有 `1c/*` 区分，便于 `--filter 1c-f4` 单跑）：

1. **黄金帧 5 条**：§2.1 的 5 个请求逐字节比对（等于格式 1 黄金帧 + `0D0A`）。
2. **回包三型 3 条**：`ACK` 定长 7、`NAK` 定长 9（错误码位置正确）、`STX` 按点数 `+2` 且和校验
   不含 `CR LF`。
3. **边界 3 条**：缺 `CR LF` 报 `ProtocolError`；`CR LF` 落在和校验之前被拒；和校验值仍与格式 1
   相同（证 `CR LF` 不计入）。
4. **配置 2 条**：默认 `frameFormat=1`（无标签时组帧仍是格式 1）；`frameFormat=4` 出现在 3E 设备上
   被拒；两种格式进单例键不共用会话。
5. **pty 回环 2 条**：格式 4 读字、写后读回（真串口 + 格式 4 从站）。
6. **回归**：`1c/`（格式 1）、`mc/`、`serial/` 全绿；全量两轮基线。

每条新断言独立扰动（改坏 → 只跑相关用例确认 FAIL → 还原，文件逐字节回到原样）。

## 6. 明确不做

- 格式 2（`Block No.` 分片）、格式 3（`STX` 驱动请求）、格式 5（二进制 `DLE/STX…DLE/ETX`）：
  每种都要独立的收帧状态机与黄金帧。
- 2C/3C/4C 帧代际与 Frame ID No.（`F8/F9/FB`）：那是另一代帧，不是 1C 的格式变体。
- 和校验「可关闭」（模块设 sum check = None）：第三维配置，本设计只表达「格式 1 vs 4」，
  且始终带和校验。
- 1C over TCP/UDP、FX 编程口私有协议：与格式 1 设计一致的边界。

## 7. 取舍与风险

| 取舍 | 理由 | 代价 |
|---|---|---|
| 用设备标签而非新协议名 | 格式是模块侧设置，同一帧同一命令空间，只是尾部不同 | 协议名不变，但多一个标签维度 |
| 黄金帧由格式 1 推导 | 手册附录**没有格式 4 的现成示例**（只有 Format 1/3C、Format 5/4C、3E） | 证据是「规则推导」而非「手册范例」，与当初格式 1 同源 |
| 不做格式 2/3/5 | YAGNI；现场最常用格式 1/4 | 需要格式 2/3/5 的现场暂不支持 |
| 同口必须同格式 | 一个模块一种格式，符合手册模型 | 不静默改写；配错表现为链路失败 |

## 8. 证据链说明

手册附录 7（p.479 起）只给了 Format 1/3C、Format 5/4C、3E 的示例帧，**没有格式 4 的现成
黄金帧**，也没有格式 1 的 1C 帧示例。格式 1 的黄金帧当初即按 §17 规则构造；格式 4 沿用同一
标准：报文体照抄格式 1，仅按 p.32 模板追加 `CR LF`、按 p.37 范围图保持和校验不含 `CR LF`。
证据链在 spec 与测试注释里写明，现场可据手册 p.32/p.37 复核。
