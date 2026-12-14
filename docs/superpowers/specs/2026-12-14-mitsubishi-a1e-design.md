# P0 · Part B-1：三菱 A 兼容 1E 帧（`mitsubishi-a1e`）设计

> 状态：设计稿 → 待转实现计划。
> 上位依据：`docs/superpowers/specs/2026-12-13-protocol-variants-p0-design.md` §2.1。
> **一手事实来源**：三菱电机《MELSEC Communication Protocol Reference Manual》
> SH-080008-AB（2022-05，500 页），**第 18 章「COMMUNICATING USING 1E FRAMES」**
> （p.391–431）与**附录 5「Number of Processing per One Communication」1E 表**（p.470）。
> 二手页（ThingsGateway `mc1-e-binary` / `mc1-e-ascii`）只用于交叉核对，冲突时以手册为准。

## 0. 背景与目标

现状只做 QnA 兼容 3E：`mitsubishi-mc-3e` / `-ascii`、`keyence-mc-3e*`、`panasonic-mc-3e`。
A 兼容 **1E** 是 3E 之前的帧代际，现场仍在用：Q/L + QJ71E71/LJ71E71 的 A 兼容 1E 服务、
FX5U/FX5UC（固件 ≥1.210）/FX5UJ（≥1.030）/FX5S 的 SLMP 1E、FX3U-ENET-ADP/L。
这些端口**只认 1E**，用 3E 打过去是「连上了但永远无响应」——最容易被误判成网络故障的一类。

目标：新增协议 `mitsubishi-a1e`（A 兼容 1E **二进制**，TCP），
复用既有 `MitsubishiDaq` 的窗口切分、逐点解码、读改写、会话重连；
只把「帧代际」差异收进一个 codec + 一张软元件码表。

**协议数 20 → 21**（Modbus 厂商映射没有新增 id，这一项才是新增）。

## 1. 范围

### 1.1 包含

- `Uic.Codec.Mitsubishi`：
  - `McDeviceInfo.Code` 由 `byte` 放宽到 `ushort`：3E 的软元件码是 1 字节，1E 是
    **2 字节 ASCII**（`D` = `4420H` → 线上 `20 44`）。3E 组帧处显式 `(byte)` 并拒绝
    `> 0xFF` 的码，避免把 1E 的表误接进 3E 帧。
  - 新增 `McFrameKind { Qna3E, A1E }`、`Mc1eConstants`、`Mc1eProfiles`、`Mc1eCodec`。
  - `IMcCodec` 增 `MaxReadWords/MaxReadBits/MaxWriteWords/MaxWriteBits`（1E 是 256/256，
    3E 是 480/3584）与 `ResponseBodyLength(header, expectedDataBytes)`：
    3E 从长度字段算，1E 没有长度字段、按请求推。
- `Uic.Driver.Mitsubishi`：`MitsubishiBasics` 增 `Frame`；`Codec()` 按帧代际选 codec；
  `MitsubishiDaq` 的上限与回包长度改为问 codec，不再硬编码 `McConstants`。
- `Uic.Sim.Mitsubishi`：`McSlaveHandler.Handle1e` + 从站 1E 模式（回环测试用）。
- `Uic.Host/Program.cs`：注册 `new MitsubishiFactory(Mc1eProfiles.Melsec, McEncoding.Binary, McFrameKind.A1E)`。
- 测试：`tests/Uic.Tests/Mitsubishi/Mc1eCodecTests.cs`（黄金帧直接取自手册 p.398/404/406/408/409）、
  `Mc1eLoopbackTests.cs`（内置从站回环）、`ContractTests` 协议数 20 → 21。

### 1.2 不包含（明确拒绝，不猜）

- **1E ASCII**：手册同一章给了 ASCII 形态，但现场 1E 端口几乎都配 Binary；
  先做二进制，ASCII 等有需求再加（届时是第二个 codec，不是改这一个）。
- **UDP**：1E 也支持 UDP，本版只走 TCP（通道 `transport: tcp`）。
- **1E 的其它命令**：随机写 `04H`/`05H`、登录监视 `06H`/`07H`/`08H`/`09H`、
  扩展文件寄存器 `17H`–`1BH`/`3BH`/`3CH`、特殊功能模块缓冲 `0EH`/`0FH`。
  本版只有批量读 `00H`/`01H` 与批量写 `02H`/`03H`——与 3E 驱动的能力面一一对应。
- **位软元件的「字单位」读写**（1E 要求起始号 16 的倍数，一次 128 字读 / 40 字写）：
  驱动的位区一律走位命令，不做这条分支。
- **L / S 的独立寻址**：手册明确「L100 请按 M100 指定」，故表里 `L`/`S` 直接指向 `M` 的
  软元件码 `4D20H`，不发明第三、第四种码。
- **软元件容量上限**：与 3E 驱动一致，不按型号做区间校验（型号差异交给端码回答）。
- **远程密码 / 标签通信 / 4E 路由**：不属于 1E。

## 2. 帧口径（逐字节，出自手册第 18 章）

### 2.1 请求

| 字段 | 长度（二进制） | 值 | 手册出处 |
|---|---|---|---|
| 副头部 Subheader | 1 | `00H` 位读 / `01H` 字读 / `02H` 位写 / `03H` 字写 | p.392 |
| PC 号 PC No. | 1 | 本站 `FFH`；其它站 `01H`–`40H` | p.393 |
| ACPU 监视定时器 | 2（小端） | `0000H` 无限等待；`0001H`–`FFFFH` × 250 ms | p.394 |
| 起始软元件号 Head device | 4（小端） | 软元件号，不是字节偏移 | p.397 |
| 软元件代码 Device code | 2（小端） | 见 §2.3 | p.397 |
| 点数 Number of points | 1 | `01H`–`FFH`；`00H` 表示 **256** | p.402 |
| 固定值 Fixed value | 1 | 恒 `00H` | p.403/405 |
| 写数据 Write data | 位 `⌈n/2⌉` / 字 `2n` | 位 2 点/字节（首点在高 4 位）；字每点小端 2 字节 | p.407/409 |

**没有请求数据长度字段**：整帧长度 = 4 + 8 + 写数据长度。这是 1E 与 3E 最本质的差别
（3E 头里有一个「从监视定时器起算」的 2 字节长度）。

### 2.2 响应

| 情形 | 布局 |
|---|---|
| 正常（有数据） | 副头部（请求 + `80H`）1 字节 + 结束码 1 字节 + 读数据 |
| 正常（无数据，写命令） | 副头部 1 字节 + 结束码 1 字节 |
| 异常 | 副头部 1 字节 + 结束码 1 字节（结束码为 `5BH` 时再跟 1 字节异常码） |

**也没有响应数据长度字段**，所以驱动必须**按请求推算**要读多少字节：

```
endCode != 0        → body = (endCode == 0x5B ? 1 : 0)
endCode == 0        → body = 读：位 ⌈n/2⌉、字 2n；写：0
```

先读 2 字节（副头 + 结束码）再按上式读剩余，是 1E 唯一安全的收帧方式。
若按「先读长度字段」的老路走，会把结束码当成长度低字节。

### 2.3 软元件码（1E 二进制，2 字节小端）

手册 p.398 表原值（`H` 后缀为手册写法，括号内是线上字节）：

| 软元件 | 码 | 线上字节 | 类型 | 编号进制 |
|---|---|---|---|---|
| `X` 输入 | `5820H` | `20 58`（`" X"`） | 位 | 十六进制 |
| `Y` 输出 | `5920H` | `20 59`（`" Y"`） | 位 | 十六进制 |
| `M` 内部继电器（含 L/S） | `4D20H` | `20 4D`（`" M"`） | 位 | 十进制 |
| `F` 报警器 | `4620H` | `20 46`（`" F"`） | 位 | 十进制 |
| `B` 链接继电器 | `4220H` | `20 42`（`" B"`） | 位 | 十六进制 |
| `TN` 定时器当前值 | `544EH` | `4E 54` | 字 | 十进制 |
| `TS` 定时器触点 | `5453H` | `53 54` | 位 | 十进制 |
| `TC` 定时器线圈 | `5443H` | `43 54` | 位 | 十进制 |
| `CN` 计数器当前值 | `434EH` | `4E 43` | 字 | 十进制 |
| `CS` 计数器触点 | `4353H` | `53 43` | 位 | 十进制 |
| `CC` 计数器线圈 | `4343H` | `43 43` | 位 | 十进制 |
| `D` 数据寄存器 | `4420H` | `20 44`（`" D"`） | 字 | 十进制 |
| `W` 链接寄存器 | `5720H` | `20 57`（`" W"`） | 字 | 十六进制 |
| `R` 文件寄存器 | `5220H` | `20 52`（`" R"`） | 字 | 十进制 |

**没有** `ZR`/`SD`/`SM`/`SW`/`Z`/`V`/`DX`/`DY`/`SB`：1E 是 A 系列世代，这些区不存在。
`SM1000–SM1255` 按 `M9000–M9255` 访问、`SD1000–SD1255` 按 `D9000–D9255` 访问（p.397），
所以**不**额外加 `SM`/`SD` 名字——写 `M:9000` / `D:9000` 就是手册的说法。

### 2.4 每帧点数上限（手册附录 5，p.470）

| 命令 | 上限 |
|---|---|
| `00H` 位批量读 | 256 点 |
| `01H` 字批量读（字软元件） | 256 点 |
| `02H` 位批量写 | 256 点 |
| `03H` 字批量写（字软元件） | 256 点 |

点数占 1 字节，所以「256」必须编码成 `00H`——这是 1E 唯一一个「0 不是 0」的字段。

## 3. 设计

### 3.1 帧代际进入方言

```csharp
public enum McFrameKind { Qna3E = 0, A1E = 1 }

public readonly record struct McDialect(McProfile Profile, McEncoding Encoding, McFrameKind Frame)
{
    public string Protocol => McProtocols.ToProtocol(this);
}
```

`McProtocols.Table` 多一行：

```csharp
(MitsubishiA1e, new McDialect(Mc1eProfiles.Melsec, McEncoding.Binary, McFrameKind.A1E)),
```

`ToProtocol(McProfile, McEncoding)` 保留（只匹配 `Frame == Qna3E`），新增
`ToProtocol(McDialect)`；`MitsubishiFactory` 增一个 `(McProfile, McEncoding, McFrameKind)` 构造，
`Protocol` 走 `ToProtocol(dialect)`。

为什么把帧代际放在**方言**而不是驱动：`MitsubishiBasics` 的单例键已经按「厂商 + 编码」摊平，
再加一维「帧代际」是同一类连接属性；放进单例键，1E 与 3E 两条通道才不会共用一条会话。

### 3.2 codec 接口扩展

```csharp
public interface IMcCodec
{
    // 既有
    McEncoding Encoding { get; }
    string Protocol { get; }
    int HeaderLength { get; }
    byte[] BuildRead(...);
    byte[] BuildWrite(...);
    byte[] ParseRead(...);
    McEndResult ParseWrite(...);

    // 新增
    int MaxReadWords { get; }   // 3E 480 / 1E 256
    int MaxReadBits { get; }    // 3E 3584 / 1E 256
    int MaxWriteWords { get; }
    int MaxWriteBits { get; }
    int ResponseBodyLength(ReadOnlySpan<byte> header, int expectedDataBytes, string? protocol = null);
}
```

`HeaderLength`：3E 二进制 9、3E ASCII 18、**1E 二进制 2**（副头 + 结束码）。
`ResponseBodyLength` 对 3E 二进制/ASCII 直接返回原来的长度字段值（行为不变），
对 1E 按 §2.2 的公式算。

驱动侧 `RoundTripAsync` 增加一个 `expectedDataBytes` 参数（读窗口知道自己要多少），
窗口上限从 `McConstants` 改成 `_codec.MaxReadWords/MaxReadBits`。

### 3.3 1E codec

```csharp
public sealed class Mc1eCodec : IMcCodec
{
    public static Mc1eCodec Instance { get; } = new();
    public McEncoding Encoding => McEncoding.Binary;   // 1E 只有二进制
    public string Protocol => McProtocols.MitsubishiA1e;
    public int HeaderLength => 2;
    ...
}
```

- `BuildRead/BuildWrite`：4 字节站头（副头、PC 号、监视定时器）+ 8 字节软元件区 + 写数据。
  `count == 256` 编码成 `00H`；`count > 256` 在组帧前按 `address` 错拒绝（点名 256）。
- `ParseRead`：校验副头（位读 `80H`、字读 `81H`）、结束码、数据长度。
- `ParseWrite`：校验副头（位写 `82H`、字写 `83H`）、结束码，**不接受任何数据**。
- 结束码是 1 字节的 A 系列码，不能直接塞进 3E 的 `ushort` 表：
  `Mc1eEndCode.Classify(byte)` 给出一张**只收录手册/现场确认过的码**的表，
  未知码一律 `Protocol` 且保留原值（`0x10` 就报 `0x10`，不伪装成 `0x0010`）。

### 3.4 驱动

`MitsubishiDaq` 只改三处：

1. `_codec` 由 `MitsubishiBasics.Codec()` 选（`Frame == A1E` → `Mc1eCodec.Instance`）。
2. 窗口上限与单点上限改问 codec；错误消息里的 `MC 3E` 改成 `{Protocol}`。
3. `RoundTripAsync` 传 `expectedDataBytes`。

读窗口、逐点解码、字内位读改写、重连、逐点失败粒度**一行不改**：1E 的位打包
（2 点/字节、首点高 4 位）与字打包（每字小端）与 3E 完全一致，`McWords` 直接复用。

### 3.5 设备标签

| 标签 | 3E | 1E | 说明 |
|---|---|---|---|
| `pcNo` | 默认 `FF` | 默认 `FF` | 1E 里就是「网络模块站号」 |
| `monitorTimer` | 默认 `0010H` | 默认 `0010H` | 1E 手册建议本站 `1H`–`28H`（0.25–10 s） |
| `networkNo` | 默认 `00` | **拒绝** | 1E 没有网络号字段（p.393 只有 PC 号） |
| `ioNo` | 默认 `03FF` | **拒绝** | 1E 没有 I/O 号字段 |
| `stationNo` | 默认 `00` | **拒绝** | 1E 没有目标站号字段 |

「拒绝」而不是「忽略」：现场从 3E 配置抄过来时，`networkNo: 1` 被静默丢掉会让人以为
跨网访问生效了，实际打的是本站——这正是最难查的一类错。消息里点名「1E 只有 PC 号」。

## 4. 测试

| 层 | 用例 | 断言要点 |
|---|---|---|
| 黄金帧 | `a1e/read_word_request_frame` | `01 FF 10 00 64 00 00 00 20 44 03 00`（手册 p.409 的 D100 三字） |
| 黄金帧 | `a1e/read_bit_request_frame` | `00 FF 10 00 64 00 00 00 20 4D 0C 00`（p.404 的 M100 十二点） |
| 黄金帧 | `a1e/read_bit_response_packs` | `80 00 10 10 10 10 10 10` → M100=1、M101=0… |
| 黄金帧 | `a1e/read_word_response_decodes` | `81 00 9D 82 3E 55`（p.406 的 Y40 两字） |
| 黄金帧 | `a1e/write_word_request_frame` | `03 FF 10 00 64 00 00 00 20 44 03 00 34 12 76 98 09 01`（p.409） |
| 黄金帧 | `a1e/write_bit_request_frame` | `02 FF 10 00 32 00 00 00 20 4D 0C 00 01 11 01 00 00 01`（p.408） |
| 黄金帧 | `a1e/points_256_encodes_zero` | 256 点 → 点数域 `00`，位数据 128 字节 |
| 黄金帧 | `a1e/error_end_code_5b` | `81 5B 10`：结束码 `5B` + 异常码，按 `Protocol` 报且保留两位十六进制 |
| 黄金帧 | `a1e/response_length_has_no_length_field` | `ResponseBodyLength` 只由结束码与请求点数决定 |
| 表 | `a1e/device_table` | 14 个名字 → 码/位字/是否在表内；`ZR`/`SD`/`SM` 明确拒绝 |
| 回环 | `a1e/read_write_round_trip` | D/M/X 读写、字内位读改写、断线重连 |
| 回环 | `a1e/window_splits_at_256` | 300 个字切两窗（256 + 44） |
| 回环 | `a1e/over_limit_point_is_rejected` | 单点 257 字 → `DataTypeError`，消息点名 256 |
| 回环 | `a1e/label_network_rejected` | `networkNo` → `Unsupported`，消息点名 1E 只有 PC 号 |
| 契约 | `contract/drivers_expose_registered_protocols` | 21 个协议，含 `mitsubishi-a1e` |

## 5. 交付顺序

1. spec（本文）→ 2. plan → 3. codec + 表 + 接口扩展 → 4. 驱动接线 + 标签校验 →
5. 内置从站 1E → 6. 黄金帧/回环/契约用例 → 7. 文档统计同步。
每个 Task 独立扰动（改坏 → 只跑相关用例确认 FAIL → 还原），build 退出码必须为 0，一任务一中文提交。
