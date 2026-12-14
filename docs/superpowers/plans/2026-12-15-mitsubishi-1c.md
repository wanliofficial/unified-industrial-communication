# P0 · Part B-2 实施计划：三菱 1C 帧（计算机链接，`mitsubishi-1c`）

> **For agentic workers:** REQUIRED SUB-SKILL: 用 superpowers:subagent-driven-development（推荐）或 superpowers:executing-plans 逐任务执行。步骤用 `- [ ]` 复选框跟踪。

**Goal:** 新增 `mitsubishi-1c`（1C 帧 format 1、ASCII、串口），复用 `MitsubishiDaq` 的窗口切分与逐点解码，把「1C 的组帧/收帧/软元件编号」收进一个新 codec + 一张软元件表；协议数 21 → 22。

**Architecture:** 1C 的 `HeaderLength` 取 **1 字节**（控制码），回包剩余长度由 `ResponseBodyLength` 按「`ACK`/`NAK`/`STX`+请求点数」推出——现有 `RoundTripAsync` 的「读头 → 按长度读剩余」模型**完全够用**，不需要 `IMcWire`/`IStreamMcCodec` 这类新抽象（设计文档 §7 已按此收敛）。串口总线（按端口复用 + 事务互斥 + 帧间隔）与地址编号基数（`X/Y/B/W` 十六进制）是驱动层两处独立改动。

**Tech Stack:** .NET 10（`net10.0`）、C# latest；不引第三方协议库；复用 `Uic.Driver`/`ValueCodec`/`McWords`/内置从站（`Uic.Sim.Mitsubishi`）/`SerialByteStream`。

**Spec:** `docs/superpowers/specs/2026-12-15-mitsubishi-1c-design.md`（帧口径出自 SH-080008-AB 第 17 章 p.344–369 与附录 5 p.469）。

---

## 0. 环境与命令（每次前置）

```bash
export DOTNET_ROOT="$HOME/.dotnet"
export PATH="$HOME/.dotnet:$PATH"
export TMPDIR=/tmp/opencode
cd /home/wanli/workspace/uic-net10/dotnet
```

- 构建（增量 ~40–60 s）：`dotnet build tests/Uic.Tests/Uic.Tests.csproj -c Release /m:1 -nodeReuse:false --disable-build-servers -p:UseSharedCompilation=false -v q`，**必须看退出码**。
  全量构建 2.5–3.5 min，前台 120 s 会超时 → 重定向到 `/tmp/opencode/*.log` 并给大 timeout。
- 测试：`./tests/Uic.Tests/bin/Release/net10.0/Uic.Tests [--filter <子串>] [--opcua] [--list]`（先导出 `DOTNET_ROOT`）。
- 每任务结束：构建退出 0 + 相关用例绿 + 新增断言做过扰动 + 一次 commit（中文 message，`git commit -F <文件>`）。
- **不 push**；不改引擎/缓存/北向/UI。

**当前基线（HEAD `d899429`，A 兼容 1E 收口后）：** 无 `--opcua` **913 passed / 0 failed / 5 skipped**；`--opcua` **918 / 0 / 0**。本计划新增约 25 条用例，完成后按实际重算并改写 `testing.md`。

**已知偶发**：`contract/*`（Kestrel 端口争用）、`iec104/driver_probe_reads_snapshot` 偶发 FAIL，单跑即绿；不要为此回滚。

**写断言注意**：十六进制字面量加 `0x`；`0x1234d` 是 74573，十进制常量一律加 `d` 后缀。

---

## 1. 文件结构（先锁边界）

```
dotnet/src/Uic.Codec.Mitsubishi/
  McFrame.cs          # 改：McFrameKind 增 Mc1C = 2
  McProtocols.cs      # 改：Mitsubishi1c 常量 + 表项（Mc1cProfiles.Melsec / Binary / Mc1C）
  IMcCodec.cs         # 改：增 WireDataLength(count, bits)（1C 的线上数据字符数）
  McBinaryCodec.cs    # 改：WireDataLength → McWords.DataBytes
  McAsciiCodec.cs     # 改：WireDataLength → McWords.DataBytes（ASCII 3E 也是 2 字符/字节）
  Mc1eCodec.cs        # 改：WireDataLength → McWords.DataBytes
  Mc1cConstants.cs    # 新：控制码、命令、点数上限、编号位数
  Mc1cProfiles.cs     # 新：16 个软元件 → 1/2 字符码 + 编号基数 + 范围 + 位数
  Mc1cAddress.cs      # 新：addressName 解析（十六进制软元件按十六进制读数）
  Mc1cCodec.cs        # 新：组帧 + 和校验 + ACK/NAK/STX 三型收帧/解析
dotnet/src/Uic.Driver.Mitsubishi/
  MitsubishiBasics.cs # 改：串口字段 + ParseAddress + 1C 标签校验 + Codec() 选 1C
  MitsubishiDaq.cs    # 改：Classify 用 ParseAddress；收帧长度问 WireDataLength；串口事务
  McSerialBus.cs      # 新：按端口引用计数复用 + 事务互斥 + 帧间隔
dotnet/src/Uic.Sim.Mitsubishi/
  Mc1cSlave.cs        # 新：Mc1cSlaveHandler（纯函数）+ Mc1cStreamSlave（跑 Stream 上）
dotnet/src/Uic.Host/Program.cs   # 改：注册 mitsubishi-1c（22 个）
dotnet/tests/Uic.Tests/
  ContractTests.cs                # 改：协议数 21 → 22、名单加 mitsubishi-1c
  Mitsubishi/Mc1cCodecTests.cs    # 新：黄金帧 + 软元件表 + 编号基数 + 回包三型 + 窗口
  Mitsubishi/Mc1cLoopbackTests.cs # 新：pty 主从回环
  Program.cs                      # 改：注册两个新测试类
```

**不改**：`McWords`（1C 的位/字打包与 3E 一致）、`McProfile`/`McDeviceInfo`（1C 另建编号表）、`AddressText`（1C 自带解析）、`SerialByteStream`、Modbus 的 `SerialPortTable`（各自独立）、调度器/缓存/北向/UI。

---

## 2. 依赖顺序

```
任务1 codec 层（常量 + 软元件表 + 地址解析 + 1C codec + 接口加 WireDataLength）
  └─ 任务2 驱动接线（串口字段 + codec 选择 + 串口总线 + 注册 22）
        └─ 任务3 内置从站（Mc1cSlaveHandler / Mc1cStreamSlave）
              └─ 任务4 用例（黄金帧 + 解析 + 回包 + 窗口 + pty 回环 + 契约）
                    └─ 任务5 文档同步 + 全量基线
```

任务 1 结束即可编译（1C codec 还没有调用方）；任务 2 让协议能注册并能连串口；任务 3 才有回环；任务 4 收测试；任务 5 收文档。

---

## 任务 1：codec 层（常量 + 软元件表 + 地址解析 + 1C codec）

**Files:**
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McFrame.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McProtocols.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/IMcCodec.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McBinaryCodec.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/McAsciiCodec.cs`
- Modify: `dotnet/src/Uic.Codec.Mitsubishi/Mc1eCodec.cs`
- Add: `dotnet/src/Uic.Codec.Mitsubishi/Mc1cConstants.cs`
- Add: `dotnet/src/Uic.Codec.Mitsubishi/Mc1cProfiles.cs`
- Add: `dotnet/src/Uic.Codec.Mitsubishi/Mc1cAddress.cs`
- Add: `dotnet/src/Uic.Codec.Mitsubishi/Mc1cCodec.cs`

- [ ] **Step 1** `McFrameKind` 增 `Mc1C = 2`（注释写清「1C 是串行模块的计算机链接帧，有 `ENQ/ACK/NAK/STX/ETX` 控制码、没有长度字段也没有副头」）。

- [ ] **Step 2** `McProtocols` 增 `public const string Mitsubishi1c = "mitsubishi-1c";`（注释点名「1C 只有格式 1、只有串口」），并在 `Table` 追加 `(Mitsubishi1c, new McDialect(Mc1cProfiles.Melsec, McEncoding.Binary, McFrameKind.Mc1C))`。`ToProtocol(dialect)` 靠 `Frame` 区分，不需要改。

- [ ] **Step 3** `IMcCodec` 增一个成员：

  ```csharp
  /// <summary>
  /// 一次读/写请求在**线上**占多少数据字符（不是二进制规范字节）。
  /// 3E/1E 是 2 字符/字节（十六进制表示），1C 位 1 字符/点、字 4 字符/点。
  /// 1C 的回包没有长度字段，只能按它算剩余字节数；3E/1E 只用于校验。
  /// </summary>
  int WireDataLength(int count, bool bits);
  ```

  `McBinaryCodec`/`McAsciiCodec`/`Mc1eCodec` 各加一行 `=> McWords.DataBytes(count, bits) * 2;`（3E ASCII 每字节 2 字符；二进制 3E/1E 回包是字节流，调用方只用于校验，乘 2 会与 `ParseRead` 的 `GuardLength` 冲突——**注意**：二进制 3E/1E 必须返回 `McWords.DataBytes(count, bits)`，只有 1C 才是字符数。所以在三个既有 codec 里直接 `=> McWords.DataBytes(count, bits);`，1C 返回字符数）。

- [ ] **Step 4** `Mc1cConstants`：

  ```csharp
  public const byte Enq = 0x05, Stx = 0x02, Etx = 0x03, Ack = 0x06, Nak = 0x15;
  public const string CommandReadBits = "BR";
  public const string CommandReadWords = "WR";
  public const string CommandWriteBits = "BW";
  public const string CommandWriteWords = "WW";
  public const int MaxReadBits = 256;    // 附录 5 p.469
  public const int MaxWriteBits = 160;
  public const int MaxReadWords = 64;
  public const int MaxWriteWords = 64;
  public const int StationLength = 2;    // 站号 2 字符
  public const int PcLength = 2;         // PC 号 2 字符
  public const int CommandLength = 2;
  public const int MessageWaitLength = 1;
  public const int PointCountLength = 2; // 点数 2 字符，00 = 256
  public const int SumLength = 2;
  public const int MaxMessageWait = 15;
  public static string EncodePointCount(int count) => count == 256 ? "00" : count.ToString("X2", ...);
  public static int DecodePointCount(string text);
  ```

- [ ] **Step 5** `Mc1cProfiles`：`McProfile` 按设计 §3 建表（`McDeviceInfo` 的 `Code` 存**软元件码的 ASCII 值**：`X` = `0x58`、`TS` = `0x5453`；`IsBit` 照 §3 的类型列）；另建一张 `Mc1cNumberFormatTable`（`record struct Mc1cNumber(McNumberBase Base, int Digits, int Min, int Max)`，`McNumberBase { Decimal, Hexadecimal }`），逐条对照 p.352 填：`X/Y` 十六进制 0–0x7FF 4 位，`M/L/S` 十进制 0–2047，`F` 0–255，`B` 十六进制 0–0x3FF，`TS/TC/CS/CC` 0–255 **3 位**，`TN/CN` 0–255 3 位，`D` 十进制 0–1023，`W` 十六进制 0–0x3FF，`R` 十进制 0–8191。特殊区不新建软元件名：`M:9000..9255`、`D:9000..9255` 由 `Mc1cNumber` 的**第二段区间**表达（`record` 里加 `SpecialMin/SpecialMax`，默认 `-1`）。

- [ ] **Step 6** `Mc1cAddress.Parse(string addressName)`：解析 `<device>:<number>[.bit]`；
  - 未知软元件名 → `DriverException.Address`，消息带 `Mc1cProfiles` 的支持名单；
  - 编号按 `Mc1cNumber.Base` 解析（十六进制软元件**裸写即十六进制**：`X:10` = `X0010H` = 16；也接受 `0x`/`h` 前缀，同样按十六进制），十进制软元件裸写即十进制；
  - 编号超范围（含特殊区间）→ `Address`，消息给出该软元件的合法区间与位数；
  - `.bit` 只允许 0–15；
  - 返回 `PointAddress.Register(area, canonicalOffset, bit)`（**canonicalOffset 是十进制绝对编号**，后续窗口切分/组帧只面对数字）。

- [ ] **Step 7** `Mc1cCodec : IMcCodec`：

  | 成员 | 值/行为 |
  |---|---|
  | `Encoding` | `McEncoding.Binary`（1C 没有二进制/ASCII 之分，选 Binary 只为了让 `McDialect` 有值；`Frame` 才是判别依据） |
  | `Protocol` | `McProtocols.Mitsubishi1c` |
  | `HeaderLength` | **1**（控制码） |
  | `MaxReadBits` / `MaxWriteBits` | 256 / 160 |
  | `MaxReadWords` / `MaxWriteWords` | 64 / 64 |
  | `WireDataLength` | `bits ? count : count * 4`（ASCII 字符数） |

  - `BuildRead/BuildWrite`：`ENQ` + 站号 2 + PC 号 2 + 命令 2 + 消息等待 1 + 软元件码（1–2 字符）+ 编号（4 或 3 字符，补零）+ 点数 2 + [写数据] + 和校验 2。和校验 = `站号..最后一个数据字符` 的字节和低 8 位，**两位大写十六进制**；不含 `ENQ`、不含自身。
  - 写数据转换（**二进制规范字节 → ASCII**）：位 → 每点 1 字符 `1`/`0`（按 `McWords.UnpackBit` 取高/低 4 位）；字 → 每 2 字节（线上小端）合成 `ushort` 后 `X4` 大写，高位在前。
  - `GuardRange` 复用 `McGuards`，`maxUnits` 按 `bits ? MaxReadBits/MaxWriteBits : MaxReadWords/MaxWriteWords` 分读写传（**四个上限不同，不能共用一个**）。
  - `ResponseBodyLength(header, expectedDataBytes)`：`header.Length < 1` → `Protocol`；`header[0]` 为 `ACK` → 4；`NAK` → 6；`STX` → `4 + expectedDataBytes + 3`（站号 2 + PC 号 2 + 数据 + `ETX` 1 + 和校验 2）；其它 → `Protocol`（消息点名「不是 1C 控制码，端口是不是配了别的协议」）。
  - `ParseRead`：控制码必须 `STX`；和校验覆盖 `frame[1..^2]`（站号起、含 `ETX`）并与末 2 字符比对；站号/PC 号回显必须等于请求（`ParseRead` 拿不到请求站参数 → 由 `BuildRead` 的 `McStation` 无法回传，**改为由驱动把期望站头传进来**：见 Step 8 的签名调整）；数据字符数必须等于 `WireDataLength(count, bits)`；字符集必须 `0-9A-F`；转成二进制规范字节返回。
  - `ParseWrite`：控制码 `ACK` → 成功；`NAK` → 取末 2 字符码值抛 `Protocol`（消息原样给码 + 「见所用通信模块手册」）；`STX` → `Protocol`（写请求不该有数据）。
  - 站号回显校验的实现方式：**在 codec 实例上不存状态**，改给 `IMcCodec.ParseRead/ParseWrite` 加一个 `McStation station` 参数？——不行，3E 不需要。**采用**：`Mc1cCodec` 不在解析层校验站号回显，而在 `MitsubishiDaq` 里一条 `Mc1cCodec.GuardEcho(response, station)`（`internal static`）——驱动已经持有 `McStation`，一行调用即可，且 3E/1E 路径零改动。

- [ ] **Step 8** 构建退出 0（`dotnet build` 退出码必须为 0）。

## 任务 2：驱动接线（串口字段 + codec 选择 + 串口总线 + 注册）

**Files:**
- Modify: `dotnet/src/Uic.Driver.Mitsubishi/MitsubishiBasics.cs`
- Modify: `dotnet/src/Uic.Driver.Mitsubishi/MitsubishiDaq.cs`
- Add: `dotnet/src/Uic.Driver.Mitsubishi/McSerialBus.cs`
- Modify: `dotnet/src/Uic.Host/Program.cs`

- [ ] **Step 1** `MitsubishiBasics` 增串口字段（`SerialPort`/`Baud`/`DataBits`/`Parity`/`StopBits`/`ReadTimeoutMs`），`From` 里按 `channel.Transport` 填；`ToChannel()` 的 `Transport` 改为 `SerialPort is null ? "tcp" : "serial"` 并带上 `Serial`。**校验**：`Frame == Mc1C` 且没有 `channel.Serial` → `Unsupported`（「1C 是串行帧，必须配 transport=serial」）；非 1C 且给了 `channel.Serial` → `Unsupported`（「只有 1C 走串口，3E/1E 走 TCP」）。

- [ ] **Step 2** `MitsubishiBasics.Codec()`：`Frame switch { Mc1C => Mc1cCodec.Instance, A1E => Mc1eCodec.Instance, _ => McCodecs.For(Encoding) }`。

- [ ] **Step 3** 1C 标签校验 `Guard1cLabels`：`stationNo` 0–31（`FF` 明确拒绝，消息点名「FFH 是全局信号，设备读写用不到」）；`pcNo` 只允许 `0xFF`/`0x01–0x78`/`0x7D`/`0x7E`；`messageWait` 0–15；`networkNo`/`ioNo`/`monitorTimer` 出现即 `Unsupported`（p.52：1C 没有网络号）。`messageWait` 需要新字段 `MessageWait`（默认 0），1C 之外不参与组帧。

- [ ] **Step 4** `MitsubishiBasics.ParseAddress(string addressName)`：`Frame == Mc1C ? Mc1cAddress.Parse(addressName) : AddressText.Parse(addressName, Protocol)`；`MitsubishiDaq.Classify` 改用它（不再用 `point.Address`），`WriteWordBitAsync` 改吃 `Classify` 已折好的 `access.Offset`（**不要在写路径二次解析**，否则十六进制软元件的 `.bit` 写会按十进制寻址）。

- [ ] **Step 5** `MitsubishiDaq.ReadWindowAsync` 的收帧长度改问 `_codec.WireDataLength(count, window.Bits)`（写路径传 0 不变）；`RoundTripAsync` 里加一行 `Mc1cCodec.GuardEcho(frame, station)` 之类的回显校验——**实现上**把 `RoundTripAsync` 增一个 `McStation? expectEcho = null` 参数，1C 的四个调用点传 `station`，3E/1E 不传。

- [ ] **Step 6** `McSerialBus.cs`：`internal static class McSerialBusTable`（`AcquireAsync(Channel)` / `ReleaseAsync(lease)`，按 `serial.port` 引用计数、`SemaphoreSlim` 互斥、`MarkFrameEnd`/`WaitFrameGapAsync` 以 3.5 字符为间隔）+ `internal sealed class McSerialBusLease`。**注释写明**：与 Modbus 的 `SerialPortTable` 各自独立（不动已验证路径），所以同一物理口不能同时挂 Modbus RTU 与 1C，配置上按口独占。

- [ ] **Step 7** `MitsubishiDaq` 持有 `McSerialBusLease? _bus`：`EnsureSessionAsync` 在 1C 下先 `AcquireAsync` 再取 `lease.Stream`；`CloseStreamAsync` 里 `ReleaseAsync`（幂等，先交换出字段再关）；`RoundTripAsync` 在 `_bus is not null` 时 `await Mutex.WaitAsync` → `WaitFrameGapAsync` → 收发 → `MarkFrameEnd` → `Release`。

- [ ] **Step 8** `Program.cs` 的 `CreateDaqs` 注册第 7 个 MC 工厂：`new MitsubishiFactory(Mc1cProfiles.Melsec, McEncoding.Binary, McFrameKind.Mc1C)`；`ContractTests` 协议数 21 → **22**、名单加 `mitsubishi-1c`。

- [ ] **Step 9** 构建退出 0。

## 任务 3：内置从站（1C 帧）

**Files:**
- Add: `dotnet/src/Uic.Sim.Mitsubishi/Mc1cSlave.cs`

- [ ] **Step 1** `Mc1cSlaveHandler.Handle(McSlaveModel model, ReadOnlySpan<byte> request)`：返回 `byte[]?`（`null` = 这条请求不能服务，断开）。步骤：
  1. 长度 < `ENQ`+站 2+PC 2+命令 2+等待 1 → `null`；首字节非 `ENQ` → `null`；
  2. 解析站号/PC/命令/消息等待；命令必须是 `BR/WR/BW/WW` 之一，否则回 `NAK` + 错误码；
  3. 按命令定「软元件码宽度 + 编号位数」反查 `Mc1cProfiles`（**码是 ASCII 字符串**，`TryFindByCode` 的 `ushort` 键放不下 2 字符码 → 用 `string` 比较）；
  4. 解析点数（`00` = 256）、写数据（位 `count` 字符、字 `count*4` 字符），长度必须与命令一致，否则 `NAK`；
  5. 和校验必须等于请求末 2 字符，否则 `NAK`；
  6. 调 `McSlaveHandler` 的语义核心（`Execute` 是 `private` → 改为 `internal`，签名不变），拿 `Result`；
  7. 组回包：`ACK` + 站号 + PC 号（写成功）；`STX` + 站号 + PC 号 + 数据 + `ETX` + 和校验（读成功）；`NAK` + 站号 + PC 号 + 错误码 2。
- [ ] **Step 2** `Mc1cStreamSlave`：`Task RunAsync(CancellationToken)`，循环「等到 `ENQ` → 按控制码/命令算整帧长度 → 读满 → `Handle` → 写回」；**不接进 `uic sim`**（模拟器没有串口监听），只在 pty 回环里跑。
- [ ] **Step 3** 构建退出 0。

## 任务 4：用例（黄金帧 + 解析 + 回包 + 窗口 + pty 回环 + 契约）

**Files:**
- Add: `dotnet/tests/Uic.Tests/Mitsubishi/Mc1cCodecTests.cs`
- Add: `dotnet/tests/Uic.Tests/Mitsubishi/Mc1cLoopbackTests.cs`
- Modify: `dotnet/tests/Uic.Tests/Program.cs`

- [ ] **Step 1（红）** 黄金帧 9 条（字节全部取自设计 §2.3，站号 `00`、PC `FF`、等待 `0`）：
  - 读 `D:100` ×3 → `05 30 30 46 46 57 52 30 44 30 31 30 30 30 33 32 44`
  - 读 `M:100` ×12 → `05 30 30 46 46 42 52 30 4D 30 31 30 30 30 43 33 31`
  - 写 `D:100` ×2（`1234`/`ABCD`）→ `05 30 30 46 46 57 57 30 44 30 31 30 30 30 32 31 32 33 34 41 42 43 44 30 35`
  - 写 `M:50` ×12（`1 0 1 1 0 1 0 0 0 0 0 1`）→ `05 30 30 46 46 42 57 30 4D 30 30 35 30 30 43 30 31 31 31 30 31 30 30 30 30 30 31 37 46`
  - 读 `TN:10` ×2 → `05 30 30 46 46 57 52 30 54 4E 30 31 30 30 32 35 41`
  - `D100..102 = 1234 5678 9ABC` 响应 → `02 30 30 46 46 31 32 33 34 35 36 37 38 39 41 42 43 03 39 32`
  - `M100..111 = 101010101010` 响应 → `02 30 30 46 46 31 30 31 30 31 30 31 30 31 30 31 30 03 33 35`
  - `ACK` → `06 30 30 46 46`；`NAK` + `02` → `15 30 30 46 46 30 32`
- [ ] **Step 2（红）** 和校验 4 条：改一个字符 → `Protocol`；`ENQ` 不计入；`ETX` 计入；点数 `00` = 256 且和校验随之变化。
- [ ] **Step 3（红）** 软元件/编号 6 条：`X:10` = `X0010H`（0x10 = 16，**不是** 10）；`TN:10` 三位编号；`M:9000`/`D:9255` 特殊区放行；`D:1024` 越界拒绝；`W:3FF` 放行、`W:400` 拒绝；`M:FF`（十六进制软元件名）按十进制 255 放行。
- [ ] **Step 4（红）** 回包 5 条：`ACK` 成功；`NAK` 原样保留码；控制码错（如 `0x50`）→ `Protocol`；站号回显不符 → `Protocol`；`STX` 帧缺 `ETX`/长度不符 → `Protocol`。
- [ ] **Step 5（红）** 窗口 4 条：`BR` 256/300 点切窗（256 + 44）；`BW` 160 点切窗；`WR` 64 字切窗；`WW` 64 字。
- [ ] **Step 6** pty 回环 8 条（`PtyPair` + `Mc1cStreamSlave`）：`On` 探活、字读、位读、写字、写位、`D:100.3` 读-改-写、多窗读、超时断链。
- [ ] **Step 7** 逐条扰动：改坏一个字节/一个上限/一处基数/一处回显校验 → 只跑该 filter 确认 FAIL → 还原。
- [ ] **Step 8** `--filter 1c/` 全绿；`--filter mc/` 全绿（既有 3E/1E 行为不变）；`--filter serial/` 全绿（Modbus 串口不受 `McSerialBusTable` 影响）。

## 任务 5：文档同步 + 全量基线

**Files:**
- Modify: `dotnet/docs/protocol-status.md`（协议数 22、1C 行 + FX 编程口一行改「由 1C 替代」）
- Modify: `dotnet/docs/configuration.md`（`mitsubishi-1c` 通道/标签/地址基数示例）
- Modify: `dotnet/docs/plc-vendor-gap-assessment.md`（页级/厂商级计数重算）
- Modify: `dotnet/docs/snet-integration-assessment.md`
- Modify: `dotnet/docs/requirements-traceability.md`（FR-COL-01/02 补 1C 用例）
- Modify: `dotnet/docs/testing.md`（新基线 + 扰动记录 + 子项目计数）
- Modify: `dotnet/docs/implementation-notes.md`（1C 的「没有长度字段」「十六进制编号」「和校验范围」三个坑；串口总线各自独立的代价）

- [ ] **Step 1** 按实测重算所有统计口径，不手填。
- [ ] **Step 2** 全量：无 `--opcua` 与 `--opcua` 各跑一次，记录 passed/failed/skipped 与耗时。
- [ ] **Step 3** 构建退出 0、工作区干净、一次中文提交。

---

## 3. 验收清单

| 项 | 判据 |
|---|---|
| 构建 | `dotnet build` 退出码 0 |
| 新用例 | `--filter 1c/` 全绿，且每条新断言都做过扰动 |
| 回归 | `mc/`、`serial/`、全量两轮基线 |
| 协议数 | `ContractTests` 22、名单含 `mitsubishi-1c` |
| 文档 | 7 份统计口径一致，无手填数字 |
| 提交 | 每任务一个中文 commit，spec/plan 各一个，未 push |
