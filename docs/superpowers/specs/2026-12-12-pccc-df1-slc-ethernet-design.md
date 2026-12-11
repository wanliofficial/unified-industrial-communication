# PCCC / DF1 / SLC Ethernet 采集支持设计（2026-12-12）

> **状态**：设计已定稿，待写实施计划。
> **上游**：`docs/02-synthesis/thingsgateway-plc-deepdive-rockwell.md`（帧级可行性深研）。
> **范围来源**：用户确认「整族一次交付 + 含 Timer/Counter/Control + 两个驱动 ID + BCC/CRC-16 可配置 + 含多站 modem 半双工 + 方向控制可配置」。

---

## 1. 目标与边界

为罗克韦尔 SLC 500 / MicroLogix / PLC-5 家族增加采集支持，整族交付三种形态：

- **DF1 半双工主站**（串口，多站 modem 轮询）
- **DF1 全双工**（串口点对点，作为半双工 framing 的副产物，不强做独立形态）
- **PCCC 应用层**（DF1 DATA 区内的命令集）
- **SLC Ethernet**（PCCC over EtherNet/IP CIP，TCP 44818）

**两个驱动 ID**：`pccc-serial`（DF1 半双工主站）、`pccc-tcp`（SLC Ethernet）。共享一份 `codec/pccc` 编解码。

**设备范围**：SLC 500、MicroLogix 1000/1100/1200/1400/1500、PLC-5（逻辑二进制寻址）。覆盖整数/浮点/输入/输出/状态/位文件，含 Timer/Counter/Control 结构的子元素读写。

**不做**（YAGNI）：
- DH+ / DH-485 同轴/双绞线网络（需 KF2/KF3 网关，本批不涉及）。
- DF1 Radio Modem 变体（电台链路，独立协议）。
- Logix 标签模型（那是 `enip` 的范围）。
- 程序上传/下载（CMD 0x03/0x04），只读采集数据路径。

---

## 2. 架构与分层

沿用本项目 `enip` 的分层范式（Meta → conn → codec → transport）：

```
internal/codec/pccc/          # 纯函数编解码，无 I/O，可独立单测
  frame.go                    #   DF1 帧：DLE 填充/去填充、BCC/CRC-16、STX/ETX 封帧
  frame_test.go               #   金帧（来自 1770-RM516 示例）
  command.go                  #   PCCC 命令：FNC 0xA2/0xAA 读写、Word Range、RMW
  command_test.go             #   金帧
  address.go                  #   文件类型码 + 地址解析（N7:0 / B3:100/7 / T4:0.ACC）

internal/transport/           # 扩 SerialConfig + serialStream（modem 控制线）
  serial.go                   #   SerialConfig 加 FlowControl 字段（none/rtscts/adapter）
  serial_linux.go             #   serialStream 加 modemLines()/setRTS()（TIOCMGET/SET）

internal/driver/pccctcp/       # 驱动 ID: pccc-tcp（SLC Ethernet = PCCC over TCP）
  driver.go                   #   Meta(transports=[tcp])、conn、Open、readSpan/Write
  framing.go                  #   TCP 封装：复用 codec/enip 的 SendRRData(0x006F)
  driver_test.go

internal/driver/pcccserial/    # 驱动 ID: pccc-serial（DF1 半双工主站）
  driver.go                   #   Meta(transports=[serial])、Open、readSpan/Write
  framing.go                  #   DF1 半双工 framing：总线锁 + RTS 方向控制 + ENQ/ACK/NAK
  driver_test.go

internal/sim/pccc/            # 内置从站（回环测试，仿 sim/modbus）
```

**关键设计点**：
- `codec/pccc` 不 import 任何 transport/driver，纯字节进纯字节出，金帧可逐字节断言。
- 两个驱动共享 codec，只在 framing 层分叉。
- transport 的 modem 控制线扩展对现有串口驱动**向后兼容**（默认 `none`，行为与现状逐字节一致）。

---

## 3. transport 层：modem 控制线能力

`SerialConfig` 新增 `FlowControl string`（`none`/`rtscts`/`adapter`，默认 `none`）。`serialStream`（Linux）新增：

- `modemLines() (rts, cts, dtr, dsr, dcd bool, err error)`：TIOCMGET（0x5415）读当前线位。
- `setRTS(on bool) error`：TIOCMSET（0x5418）只改 RTS 位，其余保持。

行为：
- **`none`（默认）**：不碰 modem 线，`CLOCAL` 维持（忽略输入 modem 线）。现有 rtu/ascii 行为不变。
- **`rtscts`**：`apply()` 清掉 `CLOCAL` 让 RTS/CTS 生效；发帧前置 RTS，Write 内 tcdrain 后拉低 RTS 切回收听。
- **`adapter`**：驱动不碰 modem 线（依赖 USB-RS485 适配器自动方向），仅做 DF1 协议层 ENQ/ACK。

常量：TIOCMGET=0x5415、TIOCMSET=0x5418、TIOCM_RTS/CTS/DTR/DSR/DCD 为 Linux termbits 常量。

独立可测：用 pty/伪串口（参照 `serial_test.go` fakeStream 模式），断言 rtscts 翻转与 cts/dcd 读取。

---

## 4. DF1 半双工帧（frame.go，纯函数）

### 4.1 帧结构（半双工多站，来自 1770-6.5.16）

```
请求：DLE STX | DLE DST | DLE SRC | CMD | STS | TNS(2) | PCCC-DATA | DLE ETX | BCC/CRC-16
0x10 02 | 0x10 dst | 0x10 src |     |     |          |           | 0x10 03 |
```

全双工点对点：去掉 DLE 前缀的地址，直接 `DLE STX | DST | SRC | CMD | STS | TNS | DATA | DLE ETX | BCC`。

### 4.2 字节填充（byte-stuffing）

载荷内任何 `0x10(DLE)` → `0x10 0x10`；收端去填充。**高频 bug 点**：含 0x10 的载荷若不去填充，BCC 必失败。专项金帧测试。

### 4.3 校验

- **BCC**：`DLE STX` 与 `DLE ETX` 之间所有字节（含填充后的）的 XOR，1 字节。
- **CRC-16**：2 字节，多项式/初值按 1770-6.5.16（实现时以金帧确认具体多项式）。
- 由设备配置 `device.checksum` 选择，默认 `bcc`。**不做静默默认**：配置缺失或非法时报错。

### 4.4 控制字符

DLE=0x10、STX=0x02、ETX=0x03、ETB=0x17、ENQ=0x05、ACK=0x06、NAK=0x15、EOT=0x04、CR=0x0D。

---

## 5. DF1 半双工主从状态机（pcccserial/framing.go）

复用 `serialport.Ref` 总线锁（同 `rtuPortFraming` 模式）。

```
RoundTrip(ctx, pcccData):
  ref.Lock(); defer ref.Unlock()
  frame := pccc.BuildHalfDuplex(dst, src, cmd, pcccData, checksum)  # codec 完成填充+校验
  if flowControl == rtscts: setRTS(true)
  drain()                                    # 清接收缓冲，防迟到帧污染
  write(frame)                               # 帧由 codec 封好
  if flowControl == rtscts: tcdrain; setRTS(false)

  retries := 0
  for {
    setDeadline(ctx)
    switch readControl():                   # 半双工无天然帧隔离，靠控制字符
    case ACK(0x06):                          # 正向从站收妥
      resp := readPCCCResponse()             # 读 PCCC 应答 + 校验 BCC/CRC
      return resp
    case NAK(0x15):
      if retries >= maxRetry: return ErrProtocol
      resend(frame); retries++
    case ENQ(0x05):                          # 从站要求重发上一应答
      resend(frame)                          # 主站重发数据帧
    case timeout:
      if retries >= maxRetry: return ErrTimeout
      write(ENQ); retries++                  # 主站发 ENQ 请求从站重发
  }
```

- **超时纪律**对齐 `modbus`：每轮 SetDeadline(ctx)，ctx 取消能唤醒阻塞 Read。
- **maxRetry** 常量（建议 3），超限报 `ErrProtocol`/`ErrTimeout`，temporary 标记对齐 modbus。
- 全双工模式：无控制字符交换，直接一问一答（帧内嵌 ACK），framing 简化。

---

## 6. PCCC 命令编解码（command.go，纯函数）

### 6.1 核心命令

| CMD(hex) | FNC(hex) | 用途 |
|---|---|---|
| `0x0F` | `0xA2` | Protected Typed Logical Read（3 地址字段），**SLC/MicroLogix 默认读** |
| `0x0F` | `0xAA` | Protected Typed Logical Write（3 地址字段），含单 bit（sub-element=bit） |
| `0x0F` | `0xA9` | 旧 2 地址字段读变体（PLC-5） |
| `0x0F` | `0x26` | Read-Modify-Write（原子 bit/word 改） |
| `0x01`/`0x00` | — | Word Range Write/Read（PLC-5 逻辑二进制主路径） |
| `0x68` | `0x00` | PLC-3 Typed Read |

### 6.2 FNC 0xA2 请求体

```
[byte count][file#][file type][element#][sub-element#][N=传输字数]
```
- file#/element# ≥10 时前置 `0x0F` 变 2 字节。
- 应答：`[status word(2)][data]`，`0x0000` 成功 / `0xF0` 非法请求。
- **关键语义**：任一元素失败 → 整帧 `STS=0xF0`、丢弃全部，**无部分成功**。

### 6.3 地址解析（address.go）

- 文件类型码：`0x82` Output、`0x83` Input、`0x84` Status、`0x85` Binary bit、`0x86` Timer、`0x87` Counter、`0x88` Control、`0x89` Integer、`0x8A` Float、`0x8E` ASCII、`0x8D` String、扩展 `0x91` Long 等。
- 地址语法：`N7:0`（文件 7 整数第 0 元素）、`B3:100/7`（B 文件第 100 字第 7 bit）、`T4:0.ACC`（定时器第 0 个累计值）。
- 结构子元素：Timer（PRE/ACC/EN/TT/DN）、Counter（PRE/ACC/CU/CD/DN）、Control（LEN/POS/EN/DN/ER/UL）映射为 sub-element 索引，映射表以 1770-RM516 为准。

---

## 7. pccc-tcp：SLC Ethernet（pccctcp/framing.go）

SLC 500/MicroLogix 经 EtherNet/IP SendRRData(0x006F) 封装 PCCC，走 TCP 44818。**PCCC payload 不带 DF1 链路层**（无 DLE/STX/ETX/BCC），只有 CMD/FNC/数据部分被 CIP 封装。

复用策略——**不重写 CIP 栈**，复用 `codec/enip` 的 `BuildPacket`/`ParseSendRRData`：
```
framing.RoundTrip(ctx, pcccPayload):
  pkt := enipcodec.BuildPacket(CmdSendRRData, session, 0, ctx, enipcodec.BuildSendRRData(pcccPayload))
  _, body := enip roundTrip(pkt)               # 复用 enip 的 RegisterSession/roundTrip
  return enipcodec.ParseSendRRData(body)       # 取出 PCCC 应答字节
```

- **依赖**：`pccctcp` import `codec/enip`（`enipcodec`），**不 import `enip` 驱动本体**（避免驱动间耦合），只共享 codec 包。
- **连接管理**：RegisterSession 会话，与 enip 相同的封装头，仅消息体语义不同。

---

## 8. conn 读写语义（两驱动共用）

沿用 `modbus` conn 范式：
- **readSpan**：`EncodeRead(span)` → 一轮事务 → `DecodeRead(span, resp)`。多点位用 FNC 0xA2 块读。
- **Write**：寄存器写 FNC 0xAA；单 bit 写 FNC 0xAA sub-element=bit 或 RMW 0x26。
- **错误映射**：
  - PCCC 整帧 `0xF0` → 逐点 `QualityBad` + Err（**无部分成功**，不走 `PartialReadError`）。
  - 链路错（NAK 超限/超时）→ `ErrProtocol`/`ErrTimeout`，temporary 标记对齐 modbus。
  - 字节解码错 → `ErrProtocol`。
- **Meta**：`Capabilities{Read,Write,BitAccess:Supported,MultiRead:Supported,Subscribe/Browse/Discovery:Unsupported}`。
- **ConfigFields**：
  - pccc-tcp：`address`（默认 44818）、`device.checksum`（不适用，CIP 封装）。
  - pccc-serial：`transport.port/baud/dataBits/parity/stopBits`、`device.checksum`(bcc/crc16)、`device.flowControl`(rtscts/adapter/none)、`device.dst`/`device.src`（站号）。

---

## 9. 仿真从站（sim/pccc）

仿 `internal/sim/modbus`：
- **TCP**：监听 44818，收 SendRRData 解出 PCCC，按内置寄存器/线圈表返回 FNC 0xA2/0xAA 应答。
- **串口**（可选，pty）：DF1 半双工从站，校验 BCC、回 ACK/NAK。
- 回环测试可复现（固定地址表）。

---

## 10. 测试策略（TDD，金帧来源）

| 层 | 测试 | 金帧来源 |
|---|---|---|
| codec/pccc/frame | DLE 填充往返、BCC、CRC-16、STX/ETX 封帧 | 1770-RM516 / RACOM 公开抓包 `1002 0E0D AAAA 1003 91` |
| codec/pccc/command | FNC 0xA2 请求/应答、0xF0 错误、地址解析 | 1770-RM516 示例 + Chipkin/plc4x |
| transport modem | rtscts 翻转、cts/dcd 读取（pty） | TIOCMGET/SET 行为 |
| pccc-serial framing | 半双工状态机（ACK/NAK/ENQ 用注入 Stream 替身） | 状态机序列断言 |
| pccc-tcp framing | SendRRData 封装/解封装 | enip 已有金帧 + PCCC payload |
| 驱动 readSpan/Write | sim/pccc 回环 | — |

金帧一律引一手规范（Rockwell 1770-RM516/1770-6.5.16），不引二手转述。

---

## 11. 风险 / 不确定点

1. **PCCC 无部分成功语义**：FNC 0xA2 任一元素失败即整帧 0xF0。驱动须把整帧失败翻译成逐点错误，不依赖 codec 部分成功。
2. **CRC-16 具体多项式**：1770-6.5.16 的 CRC-16 参数（多项式/初值/异或）实现时以金帧确认，不猜。
3. **modem 控制线跨平台**：TIOCMGET/SET 是 Linux ioctl；非 Linux 平台需 build tag 分文件（与现有 serial_linux.go 一致）。当前仅实现 Linux。
4. **设备族差异**：MicroLogix 1000 不支持 FNC 0xA2（只支持 PLC2/CIF 非保护读）；SLC 500 与 Logix file-type 兼容子集不同。驱动按设备族选命令集（参照 enip「子集」思路）。
5. **半双工 modem 依赖**：多站 rtscts 现场需 modem 支持 RTS/CTS/DCD/DSR/DTR，且若 modem 不支持 DCD/DSR 需跳线到 DTR（现场部署事项，文档提示）。
6. **字节填充收端去填充**：高频 bug 点，必须专项金帧测试。
7. **校验方式协商**：BCC vs CRC-16 须与设备一致，否则静默无应答——配置项显式，不静默默认。

---

## 12. 交付顺序（建议）

1. **transport modem 控制线**（前置，独立可测，向后兼容）。
2. **codec/pccc/frame**（DF1 帧 + 填充 + BCC/CRC-16，纯函数金帧）。
3. **codec/pccc/command + address**（PCCC 命令 + 地址解析）。
4. **pccc-serial framing**（半双工状态机）+ driver + sim 回环。
5. **pccc-tcp framing**（SLC Ethernet 复用 enip codec）+ driver + sim 回环。
6. **集成测试 + 文档**（Meta 注册、配置字段说明）。

每步 TDD，金帧先于实现。
