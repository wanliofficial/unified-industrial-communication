# UDP 传输与 EtherNet/IP 隐式 I/O 设计

状态：待评审
日期：2026-12-11
上游文档：`docs/02-synthesis/05-repo-southbound-coverage.md`
后续计划：评审通过后由 `writing-plans` 生成，本文不含可执行任务清单

> 本文件是实现前的设计契约。评审通过前不写实现代码。文中的「必须 / 禁止」
> 是实现阶段要守住的语义，不是建议。

---

## 1. 背景与目标

仓库现有南向驱动绝大多数只支持 TCP 或串口；原生 UDP 的只有 BACnet/IP、
KNXnet/IP、CoAP、SNMP，FINS 与 `custom` 已支持 tcp+udp。用户要求「补齐协议
的 UDP 版本」。

工业协议并不都存在 UDP 形态。把 S7、IEC 60870-5-104、OPC UA TCP、MQTT、
HTTP、SECS/GEM、IEC 61850 MMS 这类「规范里没有 UDP」的协议硬加上
`transport.kind=udp`，只会得到「配置校验通过、设备不认」的静默失败，违背
仓库「显式失败、不静默降级」的纪律。

因此本轮范围收窄为**四种协议族**（Modbus 同时覆盖 MBAP 与 RTU/ASCII 两种
帧形态）：

1. Modbus：MBAP over UDP；RTU / ASCII over UDP（现场 DTU、串口服务器常见
   转发形态，非标准）；
2. 三菱 MC：3E/4E 二进制与 3E ASCII over UDP；
3. DNP3 over UDP；
4. EtherNet/IP 隐式 I/O（Class 1，UDP 2222 数据面）。

目标：

- 让上述协议能用 `transport.kind=udp` 直接接入，复用现有 codec、错误分类、
  点位模型与运行时，不产生第二套读写语义。
- 每个新传输都有**内置 UDP 仿真从站 + 回环测试**，无真机可验收。
- 对「UDP 下什么算成功、什么算失败」给出可执行的判据，特别是迟到/重复/
  错配报文，绝不把上一轮的响应当成本轮的值。
- EtherNet/IP 隐式 I/O 独立成 `enip-io` 驱动，与现有显式 `enip`（标签寻址）
  职责分离；读写双向，但明确「隐式 I/O 没有应用层写确认」。

交付分两批（用户已确认）：

1. **第一批**：Modbus（MBAP/RTU/ASCII over UDP）、DNP3 over UDP、
   `enip-io`（Class 1 隐式 I/O）。
2. **第二批**：MC UDP。MC 相关文件当前有他人未提交 WIP（3E/4E/ASCII 帧
   类型等），等 WIP 落地后基于其基线实现，避免把半成品混进本轮提交。

非目标（本轮明确不做）：

- 给没有 UDP 形态的协议硬加 UDP；
- UDP 层重传、分片重组、可靠有序交付（可靠性由协议自身的序列号/重试负责）；
- Modbus UDP 广播/多播；
- EtherNet/IP 多播、Class 0/2、冗余、QuickConnect、Listen-Only、Run/Idle
  实时头；
- MQTT-SN、CoAP-DTLS、OPC UA PubSub；
- 为 `enip-io` 做多连接聚合（一个通道 = 一台设备 = 一条 Class 1 连接）。

---

## 2. 术语与硬边界

- **字节流帧（stream framing）**：现有 TCP/串口逻辑，允许 `ReadFull(n)` 跨
  多次系统调用拼一帧。
- **报文帧（datagram framing）**：一次 `Write` 发一个完整请求，一次 `Read`
  收一个完整应答；**禁止跨报文 `ReadFull`**。UDP 的报文边界就是协议边界。
- **UDP dial 成功 ≠ 设备在线**。`net.Dial("udp", ...)` 只创建本地套接字，
  不产生任何网络往返。链路是否可用必须由一次真实协议请求判定。
- **无静默降级**：任何「收到但不匹配」的报文只能丢弃并继续等，或在超过
  上限后报协议错；不得把它当作当前请求的应答返回。

---

## 3. 总体架构

### 3.1 承载方式：同驱动扩展 `Meta.Transports`

不新增 `modbus-udp` / `mc-udp` / `dnp3-udp` 驱动 ID。保持现有驱动 ID，
把 `Meta.Transports` 扩为包含 `udp`，驱动内部按 `transport.kind` 选择
stream framing 或 datagram framing。

理由：

- 配置最直观：`protocol` 不变，只改 `transport.kind`；
- 现有 FINS 已是 `Transports: ["tcp","udp"]` 的先例；
- codec、错误分类、点位模型、运行时全部复用，不产生第二套语义；
- 新增驱动 ID 会让驱动清单、文档、`uic -check` 的能力矩阵同时膨胀。

### 3.2 传输声明矩阵

| 驱动 ID | 现有 `Transports` | 本轮 `Transports` | UDP 默认端口 | UDP 帧形态 |
|---|---|---|---|---|
| `modbus-tcp` | `tcp` | `tcp`, `udp` | 502 | MBAP |
| `modbus-rtu` | `serial` | `serial`, `udp` | 502 | RTU（非标准） |
| `modbus-ascii` | `serial` | `serial`, `udp` | 502 | ASCII（非标准） |
| `mc` | `tcp` | `tcp`, `udp` | 5000 | 3E/4E 二进制、3E ASCII |
| `dnp3` | `tcp` | `tcp`, `udp` | 20000 | DNP3 链路帧 |
| `enip-io` | 新驱动 | `tcp`, `udp` | 2222（数据面）/ 44818（控制面） | Class 1 隐式 I/O |

> **已确认的取舍**：`enip-io` 的 `Transports` 声明 `tcp`, `udp`，两种
> `transport.kind` 都接受。配置里只有一个 `transport` 块，所以用「主入口 +
> 另一面用默认端口」表达：`kind=tcp` 时地址是控制面 `host:44818`，UDP 走
> `labels.ioPort`；`kind=udp` 时地址是数据面 `host:2222`，TCP 走
> `labels.controlPort`。两种配置驱动内部都会同时建立 TCP 控制面与 UDP
> 数据面，不存在「声明 udp 就不用 TCP」的误解。

### 3.3 代码落点

```
internal/transport/udp.go                     复用 Datagram 接口（已存在）
internal/driver/modbus/framing.go             新增 MBAP/RTU/ASCII datagram framing
internal/driver/modbus/driver.go              Open 接受 udp
internal/driver/modbus/rtu.go                 Open 接受 udp
internal/driver/modbus/ascii.go               Open 接受 udp
internal/driver/mc/driver.go                  Open 接受 udp；新增 datagram framing（第二批）
internal/driver/dnp3/driver.go                dial 支持 udp；readLoop 按报文边界解析
internal/codec/enip/implicit.go               新增 Class 1 ForwardOpen/隐式 CPF/sockaddr
internal/codec/enip/connected.go              扩展 ForwardOpen/ForwardClose 参数
internal/driver/enipio/                       新驱动：session / io / driver
internal/sim/modbus/                          UDP 从站
internal/sim/mc/                              UDP 从站（第二批）
internal/sim/dnp3/                            UDP 从站（含 unsolicited）
internal/sim/enip/                            UDP 2222 隐式 I/O 从站
cmd/uic/main.go                               sim 的 -transport / -io-listen
cmd/uic/mbread.go / mcread.go / dnp3read.go   自检命令支持 udp
cmd/uic/enipioread.go                        enip-io 自检命令（新增）
```

### 3.4 通用 datagram 读循环

Modbus/MC 的 datagram framing 共用一个纪律，但各自实现校验：

```go
// 伪代码：只在 ctx deadline 内丢弃不匹配报文，绝不跨报文拼接。
func readMatching(ctx context.Context, d transport.Datagram,
    validate func([]byte) error, maxDiscard int) ([]byte, error) {
    if dl, ok := ctx.Deadline(); ok {
        _ = d.SetDeadline(dl)
    }
    discarded := 0
    for {
        pkt, err := d.Read()
        if err != nil {
            return nil, classifyNetErr("read", err) // 超时 / 断链
        }
        if err := validate(pkt); err != nil {
            discarded++
            if discarded > maxDiscard {
                return nil, driver.E(driver.ErrProtocol, "read", "",
                    fmt.Sprintf("discarded %d non-matching datagrams: %v", discarded, err),
                    false, err)
            }
            continue
        }
        return pkt, nil
    }
}
```

`maxDiscard` 默认 64，可由驱动常量覆盖；它防的是「网段里另一台设备持续
发垃圾报文」导致读循环永不返回。正常现场偶尔一两个迟到报文不会触发。

所有 datagram framing 在 `RoundTrip` 外面再加一把互斥锁，保证同一通道
**同时只有一个在途请求**。UDP 没有连接级顺序，MBAP 事务号 / MC 4E 串行号
虽然能做多路复用，但本轮优先正确性与可诊断性，不开放并发。

---

## 4. Modbus over UDP

### 4.1 驱动声明与配置

- `modbus-tcp`：`Meta.Transports = []string{"tcp","udp"}`；`transport.address`
  为 `host:502`；`transport.kind=udp` 时走 MBAP datagram framing。驱动的
  `Name`/`Description` 同步从「Modbus TCP」改为「Modbus（TCP/UDP）」，避免
  能力矩阵里出现「名字叫 TCP、实际能跑 UDP」的自相矛盾。
- `modbus-rtu`：`Meta.Transports = []string{"serial","udp"}`；`udp` 时
  `transport.address` 必填，串口字段（port/baud/parity…）不参与。
- `modbus-ascii`：同上。
- 现有 `transport.kind` 校验（`model.Channel.Validate`）已允许 `udp`，无需
  改 model；`uic -check` 会通过 `Meta.Transports` 自动拒绝未声明的组合。

### 4.2 MBAP datagram framing

```
一次 Write：MBAP(7) + PDU
一次 Read ：一整条 MBAP 应答

校验：
- 长度 >= 8（MBAP 7 + 至少 1 字节 PDU）
- protocol id == 0
- MBAP length == len(pkt) - 6（length 覆盖 unit + PDU）
- transaction id == 本次请求的事务号
- unit id == 配置的 unit（0 表示广播；UDP 不接受广播应答，按不匹配丢弃）
```

- 事务号用现有 `nextTx()` 自增；每个请求记住本次 tx，读循环只接受相等者。
- 迟到/重复的上一轮应答 tx 不匹配 → 丢弃，继续等到 deadline。
- 若同一 tx 收到重复应答：第一条返回后，后续应答留在套接字里，下一次请求
  的 tx 不同而丢弃。不得清空内核缓冲（UDP 没有 `Drain` 语义）。
- 长度字段非法（<2 或 >260）→ `ErrProtocol`，不尝试猜测。

### 4.3 RTU over UDP（非标准，现场事实标准）

```
一次 Write：unit + PDU + CRC16
一次 Read ：一整条 RTU 应答（正常帧或 5 字节异常帧）

校验：
- 长度 >= 5
- CRC16 正确
- unit == 配置的 unit
- 功能码 == 请求功能码，或 == 请求功能码 | 0x80（异常应答）
- 正常帧长度由 RTUExpectedResponseLen(reqPDU) 推导，必须完全相等
```

- 不发送、不等待帧间静默（`gap`）；UDP 报文边界已经隔离。
- 不使用 `Flusher`；UDP 套接字没有「清空接收缓冲」的可靠语义。
- 同一 unit 上超时/CRC 错的报文按不匹配丢弃；超过 `maxDiscard` 报协议错。
- 文档与 `Meta.Description` 必须标注「RTU-over-UDP 非 Modbus 标准，仅用于
  现场 DTU/串口服务器转发；设备是否接受由现场确认」。

### 4.4 ASCII over UDP（非标准）

```
一次 Write：':' + hex(unit+PDU+LRC) + CRLF
一次 Read ：一整条以 CRLF 结尾的 ASCII 帧

校验：
- 以 ':' 开头、以 CRLF 结尾
- 十六进制解码成功
- LRC 正确
- unit == 配置的 unit
- 功能码匹配（含异常位）
- ASCIIExpectedResponseLen(reqPDU) 推导的长度一致
```

- 现有 `ParseASCII` 已做 LRC/格式校验，直接复用。
- 文档标注「ASCII-over-UDP 非标准」。

### 4.5 Probe 语义

- `Open` 对 UDP 只创建套接字，不宣称链路可用。
- `conn.Probe` 发一次「读 1 个保持寄存器」（现有逻辑），收到合法应答才算
  在线；异常码也算链路可达（现有语义保留）。
- `Open` 成功但设备不存在时，运行时的首次 `Probe`/`Read` 会得到
  `ErrTimeout` 或 `ErrDisconnected`，由运行时标记设备离线并重连。

### 4.6 错误分类

- `net.Error.Timeout()` / `os.ErrDeadlineExceeded` → `ErrTimeout`（可重试）。
- UDP 已连接套接字收到 ICMP port unreachable 时，Linux 上后续 `Read`/`Write`
  可能返回 `ECONNREFUSED`；必须归类为 `ErrDisconnected`（可重试），不能
  当成协议错。
- 套接字已关闭 → `ErrDisconnected`。
- 连续不匹配超过上限 → `ErrProtocol`（不可重试；重连不会修好坏报文）。
- `EMSGSIZE`（请求超过 UDP 载荷）→ `ErrProtocol`（不可重试），并在错误
  文本里给出实际长度。

---

## 5. 三菱 MC over UDP

### 5.1 驱动声明与配置

- `Meta.Transports = []string{"tcp","udp"}`。
- `labels.frame` 继续决定 3E / 4E / ASCII；UDP 不改帧编码。
- `transport.address` 为 `host:5000`。
- `concurrency` 在 UDP 下被 framing 互斥锁覆盖为 1；配置值不报错，但文档
  写明「UDP 通道串行事务」。

### 5.2 三种帧的 datagram 校验

| 帧 | 头长 | 长度字段 | 匹配键 |
|---|---|---|---|
| 3E 二进制 | 9 | `[7:9]`，单位字节 | 副头部 `D0 00`、网络号、站号、目标模块/IO、请求目标 |
| 4E 二进制 | 13 | `[11:13]`，单位字节 | 副头部 `D4 00`、**串行号 `[2:4]` 必须等于本次请求**、长度 |
| 3E ASCII | 18 字符 | `[14:18]`，单位字符 | 副头部、站号、长度（字符数） |

- 4E 的串行号是唯一可靠的多路复用键；不匹配即丢弃。
- 3E/ASCII 没有串行号，只能靠「副头部 + 站号 + 长度 + 结束码」判断；因此
  必须串行事务，不能把上一轮迟到的应答当本轮。
- 长度字段与 datagram 实际长度不一致 → 丢弃（不截断、不补齐）。
- 结束码非 0 但仍结构合法 → 按现有 `EndCodeError` 上抛，质量码映射不变。

### 5.3 代码结构

- 现有 `framing`（stream）保留；新增 `datagramFraming`，实现同一个
  `RoundTrip(ctx, req []byte) ([]byte, error)` 契约。
- `Open` 按 `t.Kind` 选择：
  - `tcp` → `transport.DialTCP` + `framing`；
  - `udp` → `transport.DialUDP` + `datagramFraming`；
  - 其他 → `ErrUnsupported`。
- `datagramFraming` 内部复用 `mccodec.ParseResponseFrame` 之前的结构校验，
  但必须先把「一条 datagram」切成恰好一帧；禁止把多条报文拼起来再解析。

---

## 6. DNP3 over UDP

### 6.1 驱动声明与配置

- `Meta.Transports = []string{"tcp","udp"}`。
- `transport.address` 为 `host[:port]`，省略端口按 20000。
- `device.unitId`、`labels.masterAddress`、`labels.eventPoll`、
  `labels.integrityPoll` 语义不变。

### 6.2 连接与读循环

- `dial` 按 `transport.kind` 选择网络：
  - `tcp` → 现有 `net.Dialer.DialContext(ctx, "tcp", addr)`；
  - `udp` → `net.Dialer.DialContext(ctx, "udp", addr)`。
- 仍复用 `connect` / `linkReset` / `request` / `handleFrame` / `handleApp`。
- **唯一必须改的是读循环**：TCP 用流式帧读取器，允许一帧跨多次 `Read`；
  UDP 必须一次 `Read` 取一条 datagram，然后在该 datagram 内解析**完整**
  的 DNP3 链路帧。
  - datagram 内的完整帧：逐帧交给 `handleFrame`。
  - datagram 尾部的半帧：丢弃并计数（UDP 不会在后续 datagram 里续传同一
    帧；把半帧留到下一次会把两条无关报文拼成一帧）。
  - 一个 datagram 内多帧：允许（部分网关会聚合），逐帧处理。
- 读缓冲区 65535 字节，覆盖 UDP 最大载荷。

### 6.3 链路确认与非请求响应

- 链路确认（FC 0x00 / 0x01 / 0x0B 等）继续由现有链路层处理；UDP 不改变
  确认语义。
- 非请求响应（unsolicited）保留：从站主动发到主站 UDP 端点的报文，按
  `handleApp` 的现有路径处理；不因为 UDP 退化成纯轮询。
- 重复链路帧：由现有链路序号/应用序号判断；重复帧不得重复投递样本。
- 乱序：DNP3 应用层分片由现有 `Reassembler` 处理；跨 datagram 的半帧不
  参与重组。

### 6.4 错误分类

- UDP 超时 → `ErrTimeout`（可重试）。
- `ECONNREFUSED` → `ErrDisconnected`（可重试）。
- 非法链路帧（CRC/长度/起始字节）→ 丢弃并计数；持续非法超过上限 →
  `ErrProtocol`。
- 链路复位失败/无响应 → 现有 `connect` 的错误分类不变。

---

## 7. EtherNet/IP 隐式 I/O（`enip-io`）

### 7.1 角色与连接模型

`enip-io` 是 **Class 1 隐式 I/O 扫描器（Originator）**，与现有 `enip`
（Class 3 显式报文、标签名寻址）是两种角色：

- 控制面：TCP 44818，RegisterSession + ForwardOpen(Class 1) + ForwardClose；
- 数据面：UDP 2222（目标端口，可配），周期交换 T→O 输入与 O→T 输出；
- 一条通道 = 一台设备 = 一条 Class 1 连接；不做多连接聚合、不做多播。

**`Transports` 声明 `tcp`, `udp`**：两种 `transport.kind` 都接受，但驱动内部
始终同时建立 TCP 控制面与 UDP 数据面，用户只需要选一个作为「主入口」：

- `transport.kind=tcp`：`transport.address` 是控制面 `host:44818`；UDP 目标
  端口用 `labels.ioPort`（默认 2222），同一主机；
- `transport.kind=udp`：`transport.address` 是数据面 `host:2222`；TCP 控制面
  用 `labels.controlPort`（默认 44818），同一主机。

`uic -check` 因此接受两种配置；UDP 本地端口由驱动绑定（默认临时端口，见
§7.4）。

### 7.2 配置模型

设备级 `labels`：

| 键 | 必填 | 默认 | 说明 |
|---|---|---|---|
| `inputBytes` | 是 | — | T→O 程序集字节数（设备→本端） |
| `outputBytes` | 是 | — | O→T 程序集字节数（本端→设备） |
| `rpi` | 否 | `100ms` | Requested Packet Interval；生产/消费周期 |
| `inputAssembly` | 条件 | — | T→O 程序集实例号；未给 `connectionPath` 时必填 |
| `outputAssembly` | 条件 | — | O→T 程序集实例号；未给 `connectionPath` 时必填 |
| `configAssembly` | 否 | 省略 | 配置程序集实例号；部分设备要求 |
| `connectionPath` | 否 | — | 原始 EPATH 十六进制；给出时忽略上面三个实例号 |
| `ioPort` | 否 | `2222` | 目标 UDP 端口（`kind=tcp` 时生效） |
| `controlPort` | 否 | `44818` | 控制面 TCP 端口（`kind=udp` 时生效） |
| `localPort` | 否 | `0` | 本地 UDP 绑定端口；0=内核分配，部分设备要求 2222 |
| `timeoutTicks` | 否 | 按 RPI 推导 | 连接看门狗 ticks（1..255 ms），与 multiplier 相乘得超时毫秒数 |
| `timeoutMultiplier` | 否 | `3` | 看门狗乘数（2..7） |
| `staleAfter` | 否 | `max(3*rpi, 500ms)` | 超过此时长没收到 T→O 帧，Read 返回 stale |

`connectionPath` 的构造（未显式给出时）：

```
20 04                          Class 0x04 = Assembly
[24 <configAssembly>]          可选：配置程序集实例（8 位实例段）
2C <outputAssembly>            O→T（设备消费）连接点
2C <inputAssembly>             T→O（设备生产）连接点
```

- 顺序按 CIP 惯例：Class → 配置程序集 → 输出（O→T）→ 输入（T→O）。
  该顺序与 OpENer `ParseConnectionPath` 的解析一致，也与 EIPScanner /
  Hilscher 文档的示例一致。
- `connectionPath` 必须是偶数长度、≤255 个 16 位字；否则 `Open` 期拒绝。
- 原始 EPATH 允许带电子钥匙段（electronic key）等设备特定内容；驱动只做
  长度/对齐校验，不解释未知段。

点位级 `address`：

| 字段 | 必填 | 说明 |
|---|---|---|
| `address.area` | 是 | `input`（T→O，只读）或 `output`（O→T，可写） |
| `address.offset` | 是 | 程序集内字节偏移 |
| `address.length` | 否 | 字节长度；数值类型由 `dataType` 推导，给了必须一致 |
| `address.bit` | 否 | 位号 0..7；仅 `bool` 使用 |

- `offset + width` 必须 ≤ 对应程序集大小；否则 `Open` 期 `ErrAddress`。
- 本轮只做双向连接：`inputBytes` 与 `outputBytes` 都必须 > 0。只读/只写
  设备请用显式 `enip` 驱动，或等后续 listen-only 扩展。
- `area=input` + `Write` → `ErrAddress`；`area=output` + `Read` 允许，但
  返回的是**本端最近一次下发的值**，质量码 `uncertain`（不是设备回读）。
  设备若要回读，应把回显值映射到 `input` 程序集。
- `Read` 的点可以跨多个 `input` 偏移；一次 `Read` 从同一份快照解码，保证
  同一次采样内一致性。

### 7.3 帧格式（Class 1）

UDP 数据面没有 24 字节封装头，直接是 CPF：

```
Item Count = 2

Item 1: type 0x8002 (Sequenced Address)
        length 8
        data: connection ID (u32 LE) + sequence (u32 LE)

Item 2: type 0x00B1 (Connected Data)
        length 2 + N
        data: sequence count (u16 LE) + application data (N bytes)
```

- `0x8002` 的 u32 sequence 是 EIP 级生产序号，每次发送自增；接收端用它做
  「旧帧/重复帧」判断。比较用模 2^32 的序列号算术（`int32(new-old) > 0`
  视为新帧），不能用裸 `>`，否则 0xFFFFFFFF → 0 的回绕会被当成旧帧丢掉。
- `0x00B1` 的 u16 是应用级序号；对 cyclic 连接不保证每帧自增（数据未变时
  可能保持不变）。**不要**用 u16 判断重复。
- 本驱动不实现 Run/Idle 实时头；`0x00B1` 的 N 必须恰好等于程序集大小。
  N 不等于 `inputBytes`/`outputBytes` → 丢弃并计数，不截断、不补齐。
- 发送 O→T 时：`0x8002` 用 ForwardOpen 应答里的 **O→T connection ID**；
  u32 sequence 每帧自增；`0x00B1` 的 u16 在输出缓冲变化时自增。
- 接收 T→O 时：只接受 `0x8002` 的 connection ID 等于 ForwardOpen 应答里的
  **T→O connection ID** 的帧；其余丢弃。

### 7.4 ForwardOpen / ForwardClose

在现有 `internal/codec/enip` 上扩展，不复制一套：

- `ForwardOpen` 增加：
  - `TransportClass byte`：0 表示沿用 Class 3 的 `0xA3`；隐式填 `0x01`
    （Class 1 + cyclic + client 方向）。
  - `OTConnectionSize uint16` / `TOConnectionSize uint16`：两个方向可不同；
    为 0 时回退到现有 `ConnectionSize`，保证现有 `enip` 调用不受影响。
- `BuildForwardOpen`：
  - 分别用 `OTConnectionSize` / `TOConnectionSize` 写两个网络连接参数；
  - 非 Large 格式下每个尺寸 ≤511；
  - `TransportClass` 原样写入连接路径前的传输类别字节。
- `BuildForwardClose` 增加可选 `ConnectionPath []byte`：非空时按 CIP
  ForwardClose 字段顺序写入 `path size + path + reserved`；为空时保持现有
  10 字节行为，避免破坏现有 Class 3 调用。
- 隐式 I/O 的 ForwardOpen 走 SendRRData（和现有 Class 3 一样），CPF 为：
  - `0x0000` 空地址条目；
  - `0x00B2` 未连接数据条目（CIP ForwardOpen 请求）；
  - `0x8000` Socket Address Info（O→T，本端 UDP 端点）；
  - `0x8001` Socket Address Info（T→O，本端 UDP 端点）。

  在 `internal/codec/enip/implicit.go` 提供
  `BuildForwardOpenCPF(cip []byte, localIP [4]byte, localPort uint16) ([]byte, error)`，
  由 codec 负责条目顺序与 sockaddr 编码；driver 不手拼 CPF，也不把
  `net.UDPAddr` 带进 codec 包。sockaddr 条目长度 16：`family=htons(AF_INET)`、`port` 大端、`addr` 4 字节
  （0 表示由目标按源 IP 回包）、8 字节零。`0x8000`/`0x8001` 两个常量本轮
  补进 `internal/codec/enip`。应答可能带回额外的 sockaddr 条目；
  `ParseSendRRData` 已按「恰好一个数据条目」解析，额外条目会被忽略，保持
  现状即可。
- 连接尺寸：
  - O→T connection size = 2 + `outputBytes`（2 字节应用级序号）；
  - T→O connection size = 2 + `inputBytes`。
- 看门狗：`timeoutTicks * timeoutMultiplier` 毫秒。默认
  `timeoutMultiplier=3`，`timeoutTicks = clamp(ceil(rpi_ms), 1, 255)`。
  `Open` 期校验乘积 ≥ RPI；不满足时要求用户显式调大 multiplier（最大 7），
  仍不满足则拒绝。`TimeoutTicks` 是 8 位、multiplier 最大 7，意味着
  RPI > 1785ms 的配置本轮不支持，必须显式报错。
- ForwardClose 必须带与 ForwardOpen 相同的 connection path 和
  serial/vendor/originator serial；关闭失败要上报，不能吞掉。

### 7.5 后台 I/O 循环与快照

`Open` 成功后启动两个 goroutine：

1. **reader**：循环 `udp.Read`，解析 CPF，校验源 IP / connection ID /
   长度 / 序号；把 T→O 应用数据复制到 `input` 快照，记录 `inputAt` 与序号。
   - 源 IP 必须等于目标设备 IP；源端口默认不强制（部分设备从非 2222 端口
     回包），connection ID 才是主过滤键。
   - 旧帧（u32 序号不新于已见）丢弃并计数；
   - 重复帧丢弃；
   - 长度错/条目缺失/connection ID 不匹配丢弃并计数；
   - 连续非法超过上限（默认 64，与 §3.4 一致）→ 记录协议错，`Read` 上抛
     `ErrProtocol`。
2. **writer**：按 `rpi` ticker 发送 O→T：
   - 持有输出互斥锁复制 `output` 缓冲；
   - `0x8002` u32 序号自增；
   - `0x00B1` u16 在输出变化时自增；
   - 一次 `udp.Write` 一条 datagram；
   - 写失败：记录错误，下一次 `Read` 上抛 `ErrDisconnected`（可重试），
     不静默停发。

`Read`：

- 没有收到过任何 T→O 帧 → `ErrTimeout`（可重试）；运行时据此判离线。
- 最新帧年龄 > `staleAfter` → 返回样本，质量码 `stale`，不整轮失败。
- 正常 → `QualityGood`，值按 `dataType` 从 `input` 快照解码。
- `output` 点位 → 返回 `output` 缓冲当前值，质量码 `uncertain`。

`Write`：

- 只接受 `area=output`；整批写入在输出互斥锁内一次应用，避免半批数据被
  下一帧发出去。
- 应用后立即返回成功（`OK=true`）。**这不是设备确认**：隐式 I/O 没有应用
  层 ACK，真正的确认只能靠设备把回显放进 input 程序集。`Meta.Description`、
  README、CHANGELOG 和错误文案都必须写清这一点。
- 写输入点位 → `ErrAddress`。

`Probe`：

- 确认 ForwardOpen 已成功且至少收到一帧 T→O；等待上限取
  `max(staleAfter, channel timeout)`，超时则 `ErrTimeout`。
- 不把「TCP 会话建立成功」当作 Probe 成功。

`Close`：

- 停止 goroutine → 发 ForwardClose → 关闭 UDP/TCP。
- ForwardClose 失败要返回错误（但仍关闭本地资源，避免泄漏）。
- `Close` 必须幂等；重复调用返回 nil。

### 7.6 并发与锁

- `input` 快照、`output` 缓冲、序号、错误状态各有互斥保护；不在持锁时做
  网络 I/O。
- `Read`/`Write` 可并发；`Write` 的整批应用是原子的。
- writer ticker 的周期漂移不影响正确性；`rpi` 只决定发送频率。
- 所有 goroutine 必须能通过 `Close` 退出；用 `context.CancelFunc` +
  `sync.WaitGroup`，禁止裸 `go func` 泄漏。

### 7.7 错误分类

| 情况 | 错误 | 可重试 |
|---|---|---|
| ForwardOpen 被拒（CIP 状态非 0） | `ErrProtocol` + CIP 状态 | 否（配置/路径错） |
| 目标 UDP 无响应 / 从未收到 T→O | `ErrTimeout` | 是 |
| UDP `ECONNREFUSED` | `ErrDisconnected` | 是 |
| 帧长度 != 程序集大小 | 丢弃并计数；连续超上限 → `ErrProtocol` | 否 |
| connection ID 不匹配 | 丢弃并计数；连续超上限 → `ErrProtocol` | 否 |
| 输出 `Write` 系统调用失败 | `ErrDisconnected` | 是 |
| ForwardClose 失败 | `ErrProtocol`/`ErrDisconnected` | 视底层错误 |

---

## 8. 仿真从站

所有仿真从站保持「镜像 codec、只实现主站用到的服务」的既有纪律，不引入
真实设备猜测。

### 8.1 Modbus UDP

- `internal/sim/modbus` 新增 `NewUDPServer(addr string, size int, framing string)`。
  `framing` 取 `mbap|rtu|ascii`，默认 `mbap`。
- 单 goroutine `ReadFromUDP` → 按 framing 解析 → 处理 → `WriteToUDP` 回源地址。
- 寄存器/线圈数据与 TCP 从站共用同一套内存模型；`SetHolding`/`SetCoil` 等
  方法复用。
- 测试可注入「延迟 N 毫秒回包」「先回一条错事务号再回正确包」「回两条重复
  包」，用于验证主站丢弃逻辑。

### 8.2 MC UDP

- `internal/sim/mc` 新增 `NewUDPServer(addr string)`；支持 3E/4E/ASCII，
  4E 原样回显串行号。
- 与 TCP 从站共用软元件内存与 `SetWord`/`SetBit`。

### 8.3 DNP3 UDP

- `internal/sim/dnp3` 新增 `NewUDPServer(addr string)`；
- 维护「最近一次对端地址」用于主动发 unsolicited；
- 支持链路复位、总召唤、类轮询、直接控制；
- 测试可触发一次 unsolicited，验证主站保留非请求响应路径；
- 测试可注入「一个 datagram 两帧」「半帧尾」「重复帧」。

### 8.4 EtherNet/IP 隐式 I/O

- `internal/sim/enip` 在现有 TCP 显式从站之外，新增可选 UDP 监听：
  - `NewServer(addr)` 保持现状（只 TCP）；
  - `NewServerWithIO(tcpAddr, udpAddr string)` 同时起 TCP 与 UDP；
  - `udpAddr` 为空时绑定 `127.0.0.1:0`，`IOAddr()` 返回实际地址。
- UDP 侧：
  - 解析 ForwardOpen 的 Class 1 参数，记录 connection path、O→T/T→O
    connection ID、RPI、程序集大小；
  - 按 RPI 向 originator 发送 T→O 帧（`0x8002` + `0x00B1`）；
  - 接收 O→T 帧，按 connection ID 过滤，把应用数据写入 output 程序集；
  - 支持 `SetInput([]byte)` / `GetOutput() []byte` 供测试断言；
  - ForwardClose 后停止发送；
  - 可注入「序号重复/跳变」「长度错」「connection ID 错」验证主站。
- 仿真器必须拒绝未知/不一致的 connection path（返回 CIP 路径错误），避免
  主站把「仿真器什么都接受」当成真机行为。

### 8.5 CLI

- `uic sim` 新增通用 `-transport tcp|udp`（默认 `tcp`），适用于
  modbus/mc/dnp3；保留现有 FINS 的 `-udp` 兼容。`-transport` 与 `-udp`
  同时出现时，`-udp` 只作用于 FINS，`-transport` 只作用于 modbus/mc/dnp3，
  两者不互相覆盖。
- `uic sim -protocol modbus -transport udp -modbus-framing rtu|ascii|mbap`。
- `uic sim -protocol enip -io-listen 127.0.0.1:2222` 同时起 TCP 显式与 UDP
  隐式从站；不传 `-io-listen` 时保持只起 TCP（向后兼容）。
- 启动日志必须打印实际监听地址（UDP 端口 0 时尤其重要），并打印一行可直接
  复制的自检命令。

---

## 9. 配置示例

### 9.1 Modbus MBAP over UDP

```json
{
  "channels": [{
    "id": "ch-mb-udp",
    "protocol": "modbus-tcp",
    "transport": { "kind": "udp", "address": "192.168.1.10:502" },
    "timeout": "500ms"
  }],
  "devices": [{
    "id": "plc-1",
    "channel": "ch-mb-udp",
    "unitId": 1,
    "interval": "1s",
    "points": [
      { "id": "temp", "address": { "kind": "register", "area": "holding", "offset": 0 }, "dataType": "uint16" }
    ]
  }]
}
```

### 9.2 Modbus RTU over UDP

```json
{
  "channels": [{
    "id": "ch-rtu-udp",
    "protocol": "modbus-rtu",
    "transport": { "kind": "udp", "address": "192.168.1.20:502" },
    "timeout": "800ms"
  }],
  "devices": [{
    "id": "meter-1",
    "channel": "ch-rtu-udp",
    "unitId": 1,
    "interval": "1s",
    "points": [
      { "id": "voltage", "address": { "kind": "register", "area": "holding", "offset": 0 }, "dataType": "uint16" }
    ]
  }]
}
```

### 9.3 MC over UDP

```json
{
  "channels": [{
    "id": "ch-mc-udp",
    "protocol": "mc",
    "transport": { "kind": "udp", "address": "192.168.1.30:5000" },
    "timeout": "500ms"
  }],
  "devices": [{
    "id": "plc-mc",
    "channel": "ch-mc-udp",
    "labels": { "frame": "4e" },
    "interval": "500ms",
    "points": [
      { "id": "d0", "address": { "kind": "register", "area": "d", "offset": 0 }, "dataType": "uint16" }
    ]
  }]
}
```

### 9.4 DNP3 over UDP

```json
{
  "channels": [{
    "id": "ch-dnp3-udp",
    "protocol": "dnp3",
    "transport": { "kind": "udp", "address": "192.168.1.40:20000" },
    "timeout": "2s"
  }],
  "devices": [{
    "id": "rtu-1",
    "channel": "ch-dnp3-udp",
    "unitId": 1,
    "interval": "1s",
    "labels": { "masterAddress": "1024", "eventPoll": "1s", "integrityPoll": "5m" }
  }]
}
```

### 9.5 EtherNet/IP 隐式 I/O

```json
{
  "channels": [{
    "id": "ch-eip-io",
    "protocol": "enip-io",
    "transport": { "kind": "tcp", "address": "192.168.1.50:44818" },
    "timeout": "1s"
  }],
  "devices": [{
    "id": "io-block-1",
    "channel": "ch-eip-io",
    "interval": "100ms",
    "labels": {
      "inputBytes": "32",
      "outputBytes": "16",
      "inputAssembly": "101",
      "outputAssembly": "100",
      "configAssembly": "102",
      "rpi": "100ms"
    },
    "points": [
      { "id": "in_word_0", "address": { "kind": "register", "area": "input", "offset": 0 }, "dataType": "uint16" },
      { "id": "out_word_0", "address": { "kind": "register", "area": "output", "offset": 0 }, "dataType": "uint16" }
    ]
  }]
}
```

> 程序集实例号因设备而异，必须从 EDS/设备手册取得；示例中的 100/101/102
> 只是常见排布，不是通用默认值。设备要求特殊 EPATH 时用
> `labels.connectionPath` 显式给出。
>
> 若更愿意把 UDP 作为主入口，可写
> `"transport": {"kind": "udp", "address": "192.168.1.50:2222"}`，并用
> `labels.controlPort`（默认 `44818`）指定控制面端口；驱动内部仍会建立
> TCP 控制面 + UDP 数据面。

---

## 10. 测试矩阵

### 10.1 通用

- `uic -check`：接受新 UDP 配置；接受 `enip-io` 的 `tcp` 与 `udp` 两种
  配置；拒绝未声明 udp 的驱动配 udp。
- 驱动一致性套件：`Meta.Transports` 合法、`Meta` 必填项齐全。
- 竞态：`go test -race ./internal/driver/... ./internal/sim/...`。

### 10.2 Modbus

| 用例 | 期望 |
|---|---|
| MBAP UDP 正常读写 | 值正确，质量 good |
| MBAP 事务号不匹配（先错后对） | 丢弃错包，返回对包 |
| MBAP 迟到应答（上一轮事务号） | 丢弃，等到本轮或超时 |
| MBAP unit 不匹配 | 丢弃，超时 |
| MBAP 长度字段非法 | `ErrProtocol` |
| RTU UDP CRC 错 | 丢弃，超时 |
| RTU UDP 功能码错位 | 丢弃，超时 |
| ASCII UDP LRC 错 | 丢弃，超时 |
| 连续 65 条垃圾 | `ErrProtocol`，错误文本含丢弃数 |
| UDP 端口无监听（ICMP refused） | `ErrDisconnected`（可重试） |
| Close 后 Read | `ErrDisconnected` |

### 10.3 MC

| 用例 | 期望 |
|---|---|
| 3E UDP 正常字读/位读/写 | 值正确 |
| 4E UDP 串行号回显 | 正常 |
| 4E UDP 串行号不匹配 | 丢弃，超时 |
| 3E UDP 长度字段错 | 丢弃，超时 |
| ASCII UDP 正常 | 正常 |
| ASCII UDP LRC 错 | 丢弃，超时 |
| 两条请求并发（3E） | framing 串行，无交叉应答 |

### 10.4 DNP3

| 用例 | 期望 |
|---|---|
| UDP 链路复位 + 总召唤 | 读到类 0 值 |
| UDP 事件轮询 | 读到类 1/2/3 事件 |
| UDP unsolicited | 主动样本进入本地表 |
| 一个 datagram 两帧 | 两帧都处理 |
| datagram 尾部半帧 | 丢弃半帧，不污染下一帧 |
| 重复链路帧 | 不重复投递 |
| UDP 无监听 | `ErrDisconnected`/`ErrTimeout` 可重试 |
| 非法 CRC 洪水 | 超上限 `ErrProtocol` |

### 10.5 EtherNet/IP 隐式 I/O

| 用例 | 期望 |
|---|---|
| ForwardOpen 成功 + 首帧 T→O | Probe 通过，Read 质量 good |
| 无 T→O 帧 | Probe/Read `ErrTimeout` |
| 帧年龄 > staleAfter | Read 质量 stale，不整轮失败 |
| connection ID 不匹配 | 丢弃，不更新快照 |
| 旧序号/重复序号 | 丢弃，快照不变 |
| 长度 != inputBytes | 丢弃并计数 |
| 序号 0xFFFFFFFF → 0 回绕 | 正常接受 |
| Write output | 下一 RPI 帧携带新值；sim `GetOutput` 断言 |
| Write 后立即 Read output | 返回 staged 值，质量 uncertain |
| 并发多写 | 整批原子应用，无半批 |
| ForwardOpen 被拒 | `ErrProtocol` + CIP 状态 |
| ForwardClose | sim 停止发送；重复 Close 幂等 |
| `localPort=0` | sockaddr 条目带实际临时端口，sim 能回包 |
| `connectionPath` 原始 EPATH | 原样发送；非法长度 Open 期拒绝 |
| RPI 计时（容差） | 发送间隔约为 RPI，不因 ticker 漂移丢帧 |

### 10.6 回环测试

每个协议至少一条「真实驱动 ↔ 内置 UDP 从站」的回环测试：
`Open` → `Probe` → `Read` → `Write` → `Read` 验证 → `Close`。
测试名与注释明确写「回环自洽，不代表真机」。

---

## 11. 文档与兼容性

必须同步：

- `README.md` 驱动表：Modbus/MC/DNP3 标 `tcp + udp`；新增 `enip-io`；
  RTU/ASCII over UDP 标注「非标准、现场事实标准」。
- `docs/00-README.md` 驱动清单与传输列。
- `docs/02-synthesis/04-protocol-catalog.md` 传输列（注意该文件有他人未提交
  WIP：只提交本轮的 hunk，禁止整文件 `git add`）。
- `docs/02-synthesis/05-repo-southbound-coverage.md`：把四种协议从「仅
  TCP/串口」更新为「tcp+udp」，补 `enip-io` 一行。
- `docs/03-product/04-driver-sdk-spec.md`：传输矩阵与「UDP dial ≠ 在线」的
  契约。
- `CHANGELOG.md`：Added 段落，写明范围、非目标、仿真/回环边界。
- 新增 ADR：`docs/04-decisions/0017-udp-transports-and-enip-implicit-io.md`
  （远端已有 0016，本地基线没有；编号用 0017）。
- 每个驱动的 `Meta.Description` 与 `ConfigField.Help`。
- `examples/`：至少 5 个 UDP/隐式示例，且能被 `TestExamplesAreValid` 通过。

兼容性：

- 现有 TCP/串口配置行为不变；`Meta.Transports` 只增不减。
- `ForwardOpen` / `ForwardClose` 的新字段为零值时保持旧行为，现有 `enip`
  测试必须全部通过。
- 不修改 `internal/model` 的传输枚举；`udp` 已存在。

---

## 12. 验收标准

实现完成后必须全部满足：

1. `make check` 通过（build + vet + gofmt + race）。
2. `go test ./...` 通过；新增回环测试覆盖 §10 的矩阵。
3. 零 CGO、零新增第三方依赖。
4. `uic -check` 对 5 个示例配置返回 0；对 `enip-io` 的 `tcp` 与 `udp`
   两种配置都返回 0。
5. 第一批（Modbus/DNP3/ENIP）：`uic sim -protocol modbus -transport udp` +
   `uic mbread -transport udp` 能完成读写；DNP3 同理；
   `uic sim -protocol enip -io-listen ...` + `uic enipioread` 能完成双向
   I/O。MC 的自检在第二批验收，不阻塞第一批。
6. 所有「不匹配报文」路径都有测试证明「丢弃并继续等」，没有一条路径把
   迟到/错配报文当成本轮应答。
7. 文档清单（§11）全部更新；RTU/ASCII over UDP 与隐式 I/O 写语义的诚实
   边界在 README、CHANGELOG、`Meta.Description` 三处都能看到。
8. 不提交 `custom`/`http`/`mc`/`fins` 相关未完成 WIP；不整文件提交含他人
   WIP 的文档。

---

## 13. 风险与开放问题

1. **ENIP 程序集实例号因设备而异**：示例的 100/101/102 不是通用默认值。
   驱动要求显式配置或原始 `connectionPath`；错误实例号在 ForwardOpen 阶段
   显式失败，不猜测。
2. **ENIP Run/Idle 实时头**：本轮不支持。部分设备要求 4 字节实时头；这类
   设备会因长度不匹配被显式拒绝，需要后续扩展或走显式报文。
3. **ENIP 本地 UDP 端口**：默认临时端口 + sockaddr 条目；少数设备只认
   2222，可用 `labels.localPort=2222`。同一主机多通道绑 2222 会冲突，文档
   要写明。
4. **MC 3E/ASCII 无串行号**：UDP 下只能串行事务；高并发场景吞吐会低于 TCP。
   这是正确性优先的取舍。
5. **DNP3 UDP 的半帧**：按「丢弃、不跨 datagram 重组」处理；若现场网关
   真的把一帧拆到多个 datagram，本轮不支持，会显式超时/协议错。
6. **RTU/ASCII over UDP 非标准**：只做现场事实标准，文档不得宣称符合
   Modbus 规范；不保证所有 DTU 都接受。
7. **ICMP port unreachable 的平台差异**：Linux 已连接 UDP 套接字会收到
   `ECONNREFUSED`；其它平台可能只表现为超时。错误分类要同时覆盖两种情况。
8. **`enip-io` 的 `Transports` 同时声明 tcp/udp**：两种 kind 都接受，配置
   里只有一个 `transport` 块。`kind=tcp` 时 UDP 目标端口取 `labels.ioPort`；
   `kind=udp` 时 TCP 控制端口取 `labels.controlPort`。两面端口不一致的现场
   要显式配置，不能靠猜。
9. **MC 代码与在途 WIP 重叠**：`internal/driver/mc/driver.go`、
   `internal/codec/mc/frame.go`、`internal/sim/mc/server.go` 当前有他人
   未提交的 WIP（3E/4E/ASCII 帧类型等）。已确认本轮先交付
   Modbus/DNP3/ENIP，MC 单独一批：等 WIP 落地后基于其基线实现，commit
   只包含 UDP hunk，禁止把 WIP 一起提交。

---

## 14. 实施阶段（供计划生成，不是任务清单）

1. 公共基础：datagram 读循环纪律、UDP 错误分类、`Meta.Transports` 扩展。
2. Modbus UDP（MBAP/RTU/ASCII）+ sim + 测试。
3. DNP3 UDP + sim（含 unsolicited）+ 测试。
4. ENIP codec 扩展（Class 1 ForwardOpen、隐式 CPF、sockaddr、ForwardClose
   path）+ 单测。
5. `enip-io` 驱动（session / reader / writer / snapshot）+ sim 隐式从站 +
   回环测试。
6. CLI（sim / mbread / mcread / dnp3read / enipioread）+ 示例。
7. 文档、ADR、CHANGELOG；`make check` 全量验收第一批（Modbus/DNP3/ENIP）。
8. MC UDP（3E/4E/ASCII）+ sim + 测试：**阻塞项**，等 MC WIP 落地后单独一批，
   不放进第一批 commit。

每阶段结束都要能独立通过 `go test ./internal/...`，不允许「最后一起修」。
