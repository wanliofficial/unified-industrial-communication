# 子项目 2 · 任务 A：三菱 MC 3E（Qna-3E 二进制）驱动设计

> 状态：设计稿，待复核 → 转实现计划。
> 上位依据：`docs/2026-12-08` 之前的评估（`dotnet/docs/snet-integration-assessment.md` §3.2「真正的增量」）与子项目 1 收口（标签 `snet-1`）。
> 现状扫描：`dotnet/src/Uic.Codec.S7`、`dotnet/src/Uic.Driver.S7`、`dotnet/src/Uic.Sim.S7`（最接近的「多区 + 位/字 + 批量窗口」样板）、`dotnet/src/Uic.Driver/{AddressText,PointAddress,DriverCore,ValueCodec,DaqSession}.cs`、`dotnet/src/Uic.Snet.Core/Abstract/DaqAbstract.cs`、`dotnet/src/Uic.Host/Program.cs`。

## 0. 背景与目标

子项目 1 已把引擎、8 个既有驱动、配置与北向统一到自研 Snet 体系（`IDaq` / `DaqSession` / `addressName`），并打标签 `snet-1`。本任务是子项目 2「自研补缺失协议驱动」的第一个协议：**三菱 MC 协议（Qna-3E 二进制帧）**。

选它的理由已与用户确认：

- 与现有 Modbus 的寄存器寻址最像（`D100` / `M10` → `area:offset`），`addressName` 几乎无缝，能验证「不透明地址文本 + 驱动自解析」这条主线；
- TCP 定长头 + 命令字，帧级黄金帧与进程内从站回环都能逐字节做，符合仓库「黄金帧 + 回环 + 扰动」的测试纪律；
- 国内市场占比高，是工业网关的刚需协议。

目标：新增 `channel.protocol = "mitsubishi-mc-3e"` 的纯自研主站驱动，走既有 `IDaq` 体系；不引任何 Snet NuGet 包；不碰调度器、缓存、北向与 UI。

## 1. 范围

### 1.1 包含

- `Uic.Codec.Mitsubishi`：3E 二进制帧头、批量读/写命令、设备码表、地址解析、端码分类、16 位寄存器字节序归一。
- `Uic.Driver.Mitsubishi`：`MitsubishiBasics` / `MitsubishiFactory` / `MitsubishiDaq : DaqAbstract<O,D>`（连接、探活、读窗口、写、字设备位读写）。
- `Uic.Sim.Mitsubishi`：进程内从站（字/位内存模型 + TCP 服务），供回环测试。
- `Program.CreateDaqs` 注册新工厂。
- 测试：`Mitsubishi/McCodecTests.cs`（手算黄金帧 + 地址 + 端码）、`Mitsubishi/McLoopbackTests.cs`（主站↔从站）。
- 文档同步：`protocol-status.md`、`configuration.md`、`architecture.md`、`implementation-notes.md`、`testing.md`、`requirements-traceability.md`、`snet-integration-assessment.md` §3.2。

### 1.2 不包含（明确推迟）

- 3E 之外的 MC 帧（1E / 4E / QnA 兼容 2C/3C/4C、FX 串口编程口协议）。
- UDP 传输、多 CPU 号 / 多网络号路由之外的高级路由、ASCII 形态。
- 从站接入 `uic sim` 一键仿真与 `DemoConfig` 示例（库内从站先满足回环；`uic sim` 接线留后续）。
- 安全访问（remote password）、标签通信（SLMP 的 label 命令）。
- 64 位类型在「4 个字全小端」布局下的自动识别（见 §3.5，属于与 Modbus 同类的既有字节序表达上限）。

## 2. 协议口径（3E 二进制）

### 2.1 帧结构

请求（9 字节头 + 命令区）：

| 字段 | 长度 | 值 |
|---|---|---|
| 副头部 | 2 | `50 00` |
| 网络号 | 1 | 默认 `00` |
| PC 号 | 1 | 默认 `FF`（本机） |
| 请求目标模块 I/O 号 | 2 | 默认 `FF 03`（`0x03FF` 小端） |
| 请求目标模块站号 | 1 | 默认 `00` |
| 请求数据长度 | 2 | 小端；= 监视定时器起至帧尾的字节数 |
| 监视定时器 | 2 | 小端；默认 `0x0010`（4 s，单位 250 ms） |
| 命令 | 2 | 小端：`0x0401` 批量读 / `0x1401` 批量写 |
| 子命令 | 2 | 小端：`0x0000` 字单位 / `0x0001` 位单位 |
| 起始软元件号 | 3 | 小端 |
| 软元件代码 | 1 | 见 §2.2 |
| 软元件点数 | 2 | 小端 |
| 写入数据 | n | 仅写；字单位 2 字节/点，位单位 1 字节/2 点 |

响应（9 字节头 + 端码 + 数据）：

| 字段 | 长度 | 值 |
|---|---|---|
| 副头部 | 2 | `D0 00` |
| 网络号 / PC 号 / I/O 号 / 站号 | 5 | 回显请求 |
| 响应数据长度 | 2 | 小端；= 端码(2) + 数据 |
| 端码 | 2 | 小端；`0x0000` 正常 |
| 数据 | n | 读时返回；写时为 0 字节 |

整帧长度：请求 = 9 + 请求数据长度；响应 = 9 + 响应数据长度。驱动先读 9 字节头，再按长度读剩余。

### 2.2 软元件码（本版支持的集合）

| 字软元件 | 码 | | 位软元件 | 码 |
|---|---|---|---|---|
| D（数据寄存器） | `A8` | | M（内部继电器） | `90` |
| W（链接寄存器） | `B4` | | X（输入继电器） | `9C` |
| R（文件寄存器） | `AF` | | Y（输出继电器） | `9D` |
| ZR（文件寄存器） | `B0` | | L（锁存继电器） | `92` |
| Z（变址寄存器） | `CC` | | B（链接继电器） | `A0` |
| TN（定时器当前值） | `C2` | | F（报警器） | `93` |
| CN（计数器当前值） | `C5` | | V（边缘继电器） | `94` |
| SD（特殊寄存器） | `A9` | | S（步进继电器） | `98` |
| SW（特殊链接寄存器） | `B5` | | SM（特殊继电器） | `91` |
| | | | SB / DX / DY | `A1` / `A2` / `A3` |
| | | | TS（定时器触点）/ CS（计数器触点） | `C1` / `C4` |

未列出的软元件名在组帧前报 `address` 错，并列出支持的集合；不静默降级成某个字区。

### 2.3 位数据打包

位单位读写每字节 2 点：**先出现的点在高 4 位（bit4），后出现的点在低 4 位（bit0）**。奇数点末字节低 4 位补 0。
读 `M10,M11,M12` = 1,0,1 → 数据 `10 10`；写 `M10=ON` 单点 → 数据 `10`。

### 2.4 批量限制（本版保守值）

- 读：字 ≤ 480 点/帧，位 ≤ 3584 点/帧。
- 写：字 ≤ 480 点/帧，位 ≤ 3584 点/帧。

实际上限随 CPU 型号不同；先取安全子集，超限即切窗，不做「尽量塞满」的赌博。

### 2.5 端码 → 错误分类

`0x0000` 正常。其余按下表归类；**消息始终带原始端码十六进制**，分类只决定质量码：

| 端码 | 含义（现场口径） | 分类 |
|---|---|---|
| `0xC050`..`0xC052` | 点数超出范围 | Address |
| `0xC056` | 起始软元件号超范围 | Address |
| `0xC05B` / `0xC05C` | 软元件代码错误 | Address |
| `0xC059` | 命令/子命令不支持 | Unsupported |
| `0xC05F` / `0xC060` / `0xC061` | 请求数据长度/内容错误 | Protocol |
| 其它非零 | 设备侧其它错误 | Protocol |

这张表是本实现对现场常见码的**可解释映射**，不是对某个型号的完备承诺；未知码保守归 `Protocol`，宁可让链路按故障处理，也不把「设备拒绝」伪装成「点表写错」。

### 2.6 字节序（关键）

MC 二进制帧里每个 16 位寄存器**低字节在前**。为了让 `Uic.Driver/ValueCodec` 的四态字节序（`ABCD/CDAB/BADC/DCBA`）与数组语义与 Modbus 完全一致，codec 在解出字窗口后先把**每个 16 位寄存器的两个字节对调**，得到「大端寄存器序列」，再交给 `ValueCodec`：

- 16 位类型：默认 `byteOrder: abcd` 即正确。
- 32 位类型：三菱按「低字在前」存放（D100=低 16 位、D101=高 16 位），字对调后需 `byteOrder: cdab`。
- 64 位「4 个字全小端」：四态表达不了「只反转字序」这一种排列，属与 Modbus 同类的既有限制，文档写明；本版不新增第五种格式。
- `string` / `bytes`：字对调后按「每寄存器高字节在前」读出（多数三菱工具的顺序）；逐字节原样，不参与四态重排。

**不写第二份字节序实现**：字对调是「MC 线上布局」的协议属性，四态与数组仍在 `ValueCodec` 里。

## 3. 地址与驱动行为

### 3.1 `addressName` 语法

```
<device>:<number>[.bit]        # 例：D:100、M:10、D:100.3、X:31、X:0x1F、X:1Fh
```

- `device` 大小写不敏感，规范化为大写。
- `number` 默认十进制；`0x` 前缀或 `h`/`H` 后缀表示十六进制（`X1F` 裸写会被拒，并提示写成 `X0x1F` 或 `X1FH`）。
- `.bit` 仅对**字软元件**有意义（`D:100.3`），范围 0..15；位软元件带 `.bit` 报 `address` 错。
- bool 点：
  - 位软元件：`M:10` + `dataType bool` → 位读/位写；
  - 字软元件：必须写 `.bit`（`D:100.3`），否则报错（「整字是否为 0」的猜测必须拒绝）。
- 位软元件配非 bool 类型 → `address` 错；字软元件配非 bool 且无 `.bit` → 正常字读写。

> 共享解析器 `AddressText` 目前只认十进制偏移。本任务顺带让它接受 `0x`/`h`（`TryParseRegister`），因为十六进制是三菱 X/Y/B 的现场习惯；该改动对 Modbus/S7 的十进制行为不变，单独用例钉住。

### 3.2 连接与探活

- TCP 直连，无握手（3E 每帧独立）。`OnAsync` = 建流 + 读 1 个点（`D:0` 1 字）确认整条读路径通；`GetStatus` 反映最近一次会话状态。
- 断线/超时后主动拆流，下一次读自动重连（不依赖 `TcpClient.Connected`）。
- 默认端口 5000（配置未给端口时）。

### 3.3 读

1. 收集 `AddressExtendParam` 里的 `PointRef`，按软元件分组。
2. 字组（含 `.bit` 点）按 offset 排序、只合并**首尾相接**的点，单窗 ≤480 字；位组同理 ≤3584 位。
3. 每窗一帧批量读；回包按点位从窗口数据切片：
   - 字点：`2*registers` 字节 → 字对调 → `ValueCodec.Decode`；
   - `.bit` 点：切 1 字 → 字对调 → 取 bit；
   - 位点：按窗口起点算位索引 → 高/低 4 位。
4. 越界/未知软元件等逐点失败，不拖垮同窗其它点；整窗链路失败累计，全部失败时返回 `Status=false` 交上层重试。

### 3.4 写

- 字点：`ValueCodec.Encode` → 每个字对调 → 批量写（单帧，逐点一次请求，保持失败粒度）。
- 位点：1 点/帧，按 §2.3 打包。
- 字软元件 `.bit`：**读-改-写**（读 1 字 → 改位 → 写回）。这是非原子的，文档与注释写明；失败时按读/写各自的错误分类返回。
- 位软元件配非 bool、字软元件 bool 缺 `.bit` 等在建连前/组帧前拒绝。

### 3.5 错误 → 质量

与既有驱动一致：`ErrorKind.Address` → `QualityType.DataTypeError`（上层落 `address_error`，视为点表配置问题）；其余 → `Exception`（链路/设备故障）。端码原文进入 `AddressValue.Message`。

## 4. 组件落点

```
dotnet/src/Uic.Codec.Mitsubishi/
  Uic.Codec.Mitsubishi.csproj     # refs: Uic.Domain, Uic.Driver（禁止 Transport/Engine/Net）
  GlobalUsings.DataType.cs / GlobalUsings.Quality.cs
  McConstants.cs                  # 副头、命令、限制、软元件表
  McAddress.cs                    # 软元件名 → (code, isBit)
  McFrame.cs                      # 站参数 + 请求头装配 + 响应头解析
  McRead.cs / McWrite.cs          # 批量读/写帧
  McEndCode.cs                    # 端码分类
  McWords.cs                      # 16 位字字对调、取位
dotnet/src/Uic.Driver.Mitsubishi/
  MitsubishiBasics.cs             # 从 Device/Channel 解析 + label 校验 + ToChannel
  MitsubishiFactory.cs            # Protocol = "mitsubishi-mc-3e"
  MitsubishiDaq.cs                # DaqAbstract<MitsubishiDaq, MitsubishiBasics>
dotnet/src/Uic.Sim.Mitsubishi/
  McSlave.cs                      # 模型 + 请求处理 + TCP server
tests/Uic.Tests/Mitsubishi/
  McCodecTests.cs / McLoopbackTests.cs
```

注册：`Uic.Host/Program.cs` 的 `CreateDaqs` 加 `daqs.Register(new MitsubishiFactory());`。
测试装配：`tests/Uic.Tests/Program.cs` 注册两个 suite；`tests/Uic.Tests/Uic.Tests.csproj` 加三个项目引用。
分层守卫：`SdkTests` 的 codec 程序集名单加 `Uic.Codec.Mitsubishi`。
契约用例：`ContractTests.DriversExposeRegisteredProtocols` 的协议数 8→9，并加入 `mitsubishi-mc-3e`。

## 5. 验收

### 5.1 黄金帧（`McCodecTests`，手算十六进制逐字节）

1. 读 `D:100` ×2 请求 = `500000FFFF03000C00100001040000640000A80200`
2. 读响应 `D100=0x1234,D101=0x5678`（线上小端）= `D00000FFFF03000600000034127856`
3. 读 `M:10` ×3 请求 = `500000FFFF03000C001000010401000A0000900300`
4. 位响应 1,0,1 = `D00000FFFF0300040000001010`
5. 写 `D:100=0x1234` 请求 = `500000FFFF03000E00100014010000640000A801003412`
6. 写成功响应 = `D00000FFFF030002000000`
7. 写 `M:10=ON` 请求 = `500000FFFF03000D001000140101000A000090010010`
8. 端码错误响应 `0xC056` = `D00000FFFF0300020056C0`
9. 地址：`D:100`、`M:10`、`D:100.3`、`X:0x1F` 解析；`X:D`/`D:100.16`/`Q:1`/`M:1.2` 拒绝
10. 字对调：`3412` → `1234`；`0000803F` → `3F800000`（float32 1.0 的 CDAB 路径）
11. 端码分类表逐码（0x0000 / 0xC056 / 0xC059 / 0xC060 / 未知）

### 5.2 回环（`McLoopbackTests`，真 TCP）

探活建立会话；读 D 字；读混合字/位；读 `.bit`；写后回读；位写只翻一位；`.bit` 写是读-改-写且不动邻位；bool 字点缺 `.bit` 被拒；位点配非 bool 被拒；越界落 `address_error`；数组点；批量窗口切片（>480 字）；单点装不下点名失败；沉默从站超时；断线重连；label 越界拒绝（networkNo/pcNo/ioNo/stationNo）。

### 5.3 扰动

每条新增断言独立扰动：改坏实现一处 → 只跑相关用例确认 FAIL → 还原。至少覆盖：副头字节、请求长度字段、设备码表、位打包高/低半字节、字对调、窗口合并边界、端码分类、`.bit` RMW、bool 缺 bit 拒绝、label 范围。

### 5.4 基线

默认（不含 `--opcua`）与 `--opcua` 的通过/跳过数在实现完成后重算并写入 `testing.md`；不预设数字，以实现后的 `--list` 为准。

## 6. 风险与取舍

- **端码表不完备**：只映射可解释的常见码，未知归 `Protocol`；消息保留原始码，现场可据此补表。
- **字对调是全局假设**：若某型号按大端字序回包（少见），读值会错；用 `byteOrder` 覆盖不能修正「字内字节序」，文档写明这是 MC 线上布局。
- **`.bit` 写非原子**：读-改-写期间设备侧可能改同字其它位；单设备串行采集下风险可控，文档写明。
- **批量上限保守**：可能多打几帧；正确性优先于极限压缩。
- **从站未接入 `uic sim`**：本版只服务回环；`protocol-status.md` 如实标注。