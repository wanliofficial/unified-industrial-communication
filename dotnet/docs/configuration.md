# 配置

## 文件形态

一份 JSON。启动时先读配置、再起服务：配置非法就退出（退出码 2），绝不「尽力而为」地跑。

绝大多数字段都有默认值，人只需要写想改的部分。网关自己序列化出来的是**补全默认值之后**的形态，
两者语义等价 —— 往返一次是稳定的，否则每次启动都会「产生一个新版本」。

```json
{
  "schemaVersion": 1,
  "site": "shanghai-plant-1",
  "description": "一号车间采集",
  "channels": [
    {
      "id": "modbus-tcp-1",
      "name": "本机 Modbus TCP",
      "protocol": "modbus-tcp",
      "transport": "tcp",
      "host": "127.0.0.1",
      "port": 15020,
      "maxConcurrency": 2,
      "timeout": "2s"
    }
  ],
  "devices": [
    {
      "id": "meter-1",
      "name": "电表 1",
      "channelId": "modbus-tcp-1",
      "interval": "1s",
      "unitId": 1,
      "byteOrder": "abcd",
      "points": [
        {
          "id": "voltage",
          "name": "电压",
          "addressName": "holding:0",
          "dataType": "uint16",
          "scale": 0.1,
          "unit": "V",
          "deadband": 0.2
        },
        {
          "id": "energy",
          "name": "累计电量",
          "addressName": "holding:10",
          "dataType": "float32",
          "byteOrder": "cdab",
          "unit": "kWh"
        }
      ]
    }
  ],
  "northbound": {
    "rest": { "enabled": true, "listen": "0.0.0.0:8080", "token": "${env:UIC_REST_TOKEN}" },
    "mqtt": {
      "enabled": true,
      "host": "127.0.0.1",
      "port": 1883,
      "topic": "uic/{site}/{device}/{point}/value",
      "qos": 1
    },
    "opcUa": { "enabled": true, "endpoint": "opc.tcp://0.0.0.0:4840" }
  },
  "logging": {
    "file": { "enabled": true, "directory": "logs", "maxBytes": 10485760, "retain": 5 }
  }
}
```

## 顶层

| 字段 | 类型 | 默认 | 说明 |
|---|---|---|---|
| `schemaVersion` | int | `1` | 只接受 `1`；升级格式时递增 |
| `site` | string | `default` | `^[a-z][a-z0-9-]{1,31}$`，出现在 MQTT 主题与 OPC UA 命名空间里 |
| `description` | string? | — | 给人看的备注，参与版本摘要 |
| `channels` | array | `[]` | 链路 |
| `devices` | array | `[]` | 设备 |
| `northbound` | object | 见下 | 北向通道 |
| `storage` | object | 见下 | 数据目录与队列上限 |
| `logging` | object | 见下 | 日志输出（默认只有内存环形缓冲） |

## 通道 `channels[]`

| 字段 | 默认 | 说明 |
|---|---|---|
| `id` | 必填 | `^[a-z0-9][a-z0-9-]{0,31}$`，设备靠它引用 |
| `name` | — | 显示名 |
| `protocol` | 必填 | `modbus-tcp` / `modbus-udp` / `modbus-rtu` / `modbus-ascii` / `modbus-rtu-over-tcp` / `modbus-ascii-over-tcp` / `s7` / `siemens-fetch-write` / `mitsubishi-mc-3e` / `mitsubishi-mc-3e-ascii` / `mitsubishi-mc-4e` / `mitsubishi-a1e` / `mitsubishi-a1e-ascii` / `mitsubishi-1c` / `inovance-computer-link` / `ab-df1` / `siemens-ppi` / `ethernet-ip-cip` / `omron-cip` / `bacnet` / `fins` / `omron-hostlink` / `ads` / `iec104` / `opcua` / `mqtt` / `virtual`；必须是本进程已注册的驱动，否则 `config/apply` 整份被拒并指向这一行 |
| `enabled` | `true` | 关闭后该通道上的设备不采集 |
| `transport` | `tcp` | `tcp` / `serial` / `udp` / `none`；Modbus 的链路对应关系：`modbus-tcp`/`modbus-rtu-over-tcp`/`modbus-ascii-over-tcp` → `tcp`、`modbus-udp` → `udp`、`modbus-rtu`/`modbus-ascii` → `serial`（驱动按 `protocol` 决定分帧，`transport` 只决定字节来源） |
| `host` / `port` | — / `0` | `tcp`/`udp` 必填；端口 1..65535 |
| `serial` | — | `transport=serial` 时必填，见下 |
| `maxConcurrency` | `4` | 通道级并发上限（`>= 1`），支持热更新 |
| `timeout` | `3s` | 单次请求超时 |
| `connectTimeout` | `5s` | 建链超时 |
| `idleTimeout` | `30s` | 空闲多久断开 |

串口参数 `serial`：

```json
{ "port": "/dev/ttyUSB0", "baud": 9600, "dataBits": 8,
  "parity": "none", "stopBits": "one", "readTimeoutMs": 1000 }
```

`parity` 取 `none|odd|even|mark|space`，`stopBits` 取 `one|onePointFive|two`，
`baud` 300..921600，`readTimeoutMs` 10..60000。

RTU/ASCII 主站按 3.5 个字符时间做帧间静默（9600 bps 约 4 ms；>19200 bps 按规范
固定 1.75 ms）。静默挂在物理串口上，同一根 RS-485 上多台从站交替发请求时也成立。

**一个物理串口只挂一种驱动**：Modbus RTU/ASCII 与三菱 1C 的串口总线是两份独立实现
（各自的引用计数、事务互斥与帧间隔），同一 `serial.port` 不能同时被 Modbus 与 1C 使用；
需要两种就在配置里分两个口。

### S7 通道

`protocol: "s7"` 只走 ISO-on-TCP，`transport` 必须是 `tcp`，端口默认 **102**（不是 502）。
建链时驱动会完成 COTP 连接与 PDU 协商，协商值以 PLC 回应为准（240/480/960），
之后读请求按它自动切片——点位多的设备不需要人工拆窗口。

```json
{
  "id": "s7-1",
  "name": "1 号 PLC",
  "protocol": "s7",
  "transport": "tcp",
  "host": "192.168.1.10",
  "port": 102,
  "timeout": "2s"
}
```

S7 的会话参数放在**设备**的 `labels` 里（它们是 COTP 建链参数，不是通道参数）：

| 键 | 默认 | 说明 |
|---|---|---|
| `rack` | `0` | 机架号 0..7；S7-1200/1500 通常是 0 |
| `slot` | `1` | 槽位号 0..31；S7-1200/1500 通常是 1，S7-300 常见 2 |
| `pduSize` | `480` | 请求的 PDU 长度 240..960；**实际以 PLC 回应为准**，只有抓包联调才需要改 |

### Fetch/Write 通道

`protocol: "siemens-fetch-write"` 是西门子的 **16 字节定长头**协议，走**普通 TCP**
（`transport` 必须是 `tcp`），端口默认 **102**。它**没有握手**，连上就能发读写帧，
所以**没有** `rack`/`slot`/`pduSize` 这些设备标签。

选它的判据是**设备型号**，不是「哪个更好」：

- 老 S7-300/400 配 CP343-1 / CP443-1：CP 上的 S7comm 是被动连接（只做 server），
  `s7` 连不上 → 用 `siemens-fetch-write`；
- S7-1200/1500、多数 S7-300/400 集成网口：只认 S7comm → 用 `s7`。

```json
{
  "id": "s7-legacy-1",
  "name": "老 300 站",
  "protocol": "siemens-fetch-write",
  "transport": "tcp",
  "host": "192.168.1.11",
  "port": 102,
  "timeout": "2s"
}
```

| 通道字段 | 默认 | 说明 |
|---|---|---|
| `port` | `102` | 协议不约束端口（现场有把 CP 配到别的端口的）；`0` 表示「没写」，按 102 处理 |
| `timeout` | — | 单帧读写超时；超时按链路故障处理，下一轮自动重连 |

「TCP 连上了」不等于「CP 启用了 Fetch/Write」：驱动用一次 `M:0` 的读来探活，
**首帧无响应**正是这个配置项没开的典型现象，错误消息会指向它。

### OPC UA 通道

`protocol: "opcua"` 走 `opc.tcp://`，`transport` 必须是 `tcp`，端口默认 **4840**。
通道只描述「连到哪里」；安全策略、证书目录这些属于设备侧参数，放在 `labels` 里。

```json
{
  "id": "ua-1",
  "name": "1 号线 SCADA",
  "protocol": "opcua",
  "transport": "tcp",
  "host": "192.168.1.20",
  "port": 4840,
  "timeout": "5s"
}
```

OPC UA 的建链参数在**设备**的 `labels` 里：

| 键 | 默认 | 说明 |
|---|---|---|
| `endpointPath` | 空 | 服务端 URL 带路径时填（`opc.tcp://host:4840<path>`），一般留空 |
| `securityPolicy` | `None` | `None` 或 `Basic256Sha256`；其它值直接拒绝（不降级） |
| `securityMode` | 随策略 | `None` 策略只允许 `None`；`Basic256Sha256` 默认 `SignAndEncrypt`，也可 `Sign` |
| `acceptUntrustedCertificates` | `true` | 打开时自动接受自签服务端证书；关闭后必须把对端证书放进 `<pkiDir>/trusted` |
| `pkiDir` | `<dataDir>/opcua-client-pki` | 客户端证书与信任列表目录；相对路径按数据目录解析 |
| `sessionTimeout` | `60000` | 会话超时（毫秒），5000..3600000 |
| `operationTimeout` | `5000` | 单次服务调用超时（毫秒），100..600000 |
| `publishingInterval` | `1000` | 订阅发布周期（毫秒），只影响 OPC UA/MQTT 的推送订阅；采集轮询按设备/点位周期走 |

**为什么端点要精确匹配**：服务端通常会同时公布 `None`、`Basic256Sha256/Sign`、
`Basic256Sha256/SignAndEncrypt` 等多个端点。客户端先取全部端点，再按配置的
策略 + 模式**精确**挑一个；挑不到就报错并列出服务端实际提供的档位。
「有安全的就用安全的」或者「配置要加密但退回明文」都是错的——前者会让
配置形同虚设，后者更糟：看起来在加密，实际在明文跑。

**身份固定匿名**：本版本的凭据链路只覆盖北向（`Secrets.*`），没有把用户名/口令
接进南向驱动。需要用户身份的部署应在服务端侧放行匿名只读会话，或等后续版本。

配置成 `Basic256Sha256` 时，首次连接会在 `pkiDir` 生成客户端自签证书。
换机器/换数据目录会得到一张新证书，服务端侧需要重新信任——这一点与现场
「证书绑定」的预期一致，不是缺陷。

### MQTT 通道（南向订阅）

`protocol: "mqtt"` 表示网关作为**订阅方**从 Broker 取数，`transport` 必须是 `tcp`，
端口默认 **1883**。与北向 MQTT 发布无关：两者各持一个客户端实例，互不影响。

```json
{
  "id": "mqtt-edge",
  "name": "边缘 Broker",
  "protocol": "mqtt",
  "transport": "tcp",
  "host": "192.168.1.30",
  "port": 1883
}
```

建链参数放在**设备**的 `labels` 里：

| 键 | 默认 | 说明 |
|---|---|---|
| `payloadField` | `value` | 默认 JSON 字段路径（如 `data.temp`）；填 `.` 表示整个载荷就是值 |
| `clientId` | `uic-<设备 id>` | 同一 Broker 上不能与其它客户端重复 |
| `qos` | `1` | 订阅 QoS，0 或 1；QoS2 不支持 |
| `keepAliveSeconds` | `30` | 心跳周期，5..600 |
| `reconnectDelayMs` | `2000` | 重连起始间隔（毫秒），500..300000；之后指数退避，上限 30 秒 |
| `staleAfterSeconds` | `0` | 超过这么久没有新报文就把值判为 `bad`（6 态无独立 `stale`）；0 表示不按时间过期 |
| `tlsEnabled` | `false` | 打开后整条连接走 TLS |
| `tlsCaFile` | 空 | 自签 Broker 的 CA（PEM）；相对路径按数据目录解析 |
| `tlsInsecureSkipVerify` | `false` | 只用于联调；跳过证书链与主机名校验，启动日志会告警 |
| `username` / `password` | — | **不支持**：配了会显式报 `unsupported`。需要认证时用 TLS + Broker ACL |

**为什么南向不支持用户名/口令**：本版本的凭据链路只覆盖北向，设备 `labels` 是明文
落盘的；把 Broker 口令写进 `labels` 等于把凭据抄进配置文件。需要认证的部署应在
Broker 侧用 TLS + 网络 ACL 把订阅方限定到固定网段，与 OPC UA 的匿名身份策略一致。

`ProbeAsync` 只验证「连上 Broker + 订阅未被 ACL 拒绝（SUBACK 不是 `0x80`）」，
不等数据：发布方可能本来就没上线，那属于数据面而不是链路故障。

### BACnet/IP 通道（主站）

`protocol: "bacnet"` 表示网关作为**主站**读 BACnet 设备，`transport` 必须是 `udp`，
端口默认 **47808**（0xBAC0）。BACnet/IP 没有「连接」：每条报文就是一个独立数据报，
驱动每次读/写直接发请求，用 invoke-id 把响应配对回请求。

```json
{
  "id": "bacnet-ahu",
  "name": "楼控 AHU",
  "protocol": "bacnet",
  "transport": "udp",
  "host": "192.168.1.40",
  "port": 47808
}
```

设备 `labels` 里放建链/探活参数：

| 键 | 默认 | 说明 |
|---|---|---|
| `deviceInstance` | `-1`（不核对） | 期望的 device 对象实例号（0..4194303）。配了 `ProbeAsync` 会核对回来的 I-Am 实例号，避免同网段回错设备 |
| `rpm` | `auto` | ReadPropertyMultiple 策略：同对象至少两个点时 `auto` 批量，设备明确拒绝后逐点回退并记住；`off` 始终逐点读；`require` 失败不回退 |

点位用 `object` 寻址，文本形如 `object:<类型>:<实例>:<属性>[:<数组索引>[:<写优先级>]]`。
类型、实例、属性都是**整数**；属性标识符缺省 85=present-value。数组索引与写优先级是可选的：

| 片段 | 说明 |
|---|---|
| 类型 | 对象类型号（0..1023）：0=analog-input，1=analog-output，2=analog-value，3=binary-input，8=device |
| 实例 | 对象实例号（0..4194303） |
| 属性 | 属性标识符（缺省 85=present-value）：77=object-name，111=status-flags |
| 数组索引 | 可选，非负整数；0 是合法索引，表示数组长度。无索引时省略第 5 段 |
| 写优先级 | 可选，1..16，仅对写有效；无索引但有优先级时留空第 5 段，如 `object:1:2:85::8` |

示例：`object:0:1:85:2` 访问属性 85 的元素 2；`object:1:2:85:2:8` 以优先级 8 写元素 2。
读地址不能带写优先级；声明为数组（`count > 1`）的点读时不能同时带元素索引，
读单个元素请用标量点并在地址中给索引。写数组点必须给元素索引；不带索引的整数组写会被拒绝。

```json
{
  "id": "supply-temp",
  "name": "送风温度",
  "channelId": "bacnet-ahu",
  "addressName": "object:0:1:85",
  "dataType": "float32"
}
```

**为什么响应必须按 invoke-id 配对**：UDP 上「上一条请求超时、它的响应晚到」是常态。
配对错了，会把上一条（甚至别的点位的）响应当成这个点位的值——而质量仍是 `good`，
现场极难发现。本驱动每条请求递增 invoke-id，只取匹配的那条，其余丢弃重读。

**COV 订阅**：驱动通过 `ISubscriptionSession` 提供对象级 SubscribeCOV/UnsubscribeCOV，
按对象、属性与可选数组索引匹配通知；同一驱动实例同时只允许一个活动订阅。
这条接口用于显式订阅方，**采集主路径仍由调度器轮询**，不把 COV 接入 `DeviceActor`。

**`uic sim` 也能跑通这条链路**：`sim` 模式会额外在 `127.0.0.1:47810/UDP` 起一个
BACnet/IP 从站（端口用 `--bacnet-port` 改；默认不取 47808 是为了不挡住现场或本机
真实设备），并把示例配置里的 `bacnet-1` 设备启用。从站里种了 `analog-input:1`
（温度）、`analog-input:2`（压力）、`analog-input:3`（计数）、`binary-input:1`
（运行状态），值与 Modbus/S7 侧同一条正弦脉搏。`bacnet/sim_mode_demo_config_reads_every_point`
把「示例配置 → 真实从站 → 真实主站」串起来跑一遍。

**本版本明确不支持**：WritePropertyMultiple、RPM 数组范围读、SubscribeCOVProperty、
ConfirmedCOVNotification、事件通知、请求侧分段、数组整体值编解码、跨 BACnet 路由器的多跳
（NPDU 控制字节固定为 0）。对象级 COV、响应侧分段、RPM、数组元素索引与写优先级已实现；
边界见 [protocol-status.md](protocol-status.md) §2.4。

### 三菱 MC 3E 通道（主站）

`protocol: "mitsubishi-mc-3e"` 表示网关作为主站，走三菱 MC 协议的 **3E 帧（二进制）**，
`transport` 取 `tcp`（3E 只跑在以太网上），端口默认 **5000**（三菱 MC 的通行端口，不是
Modbus 的 502）。3E 帧没有握手：每条请求自带站参数与监视定时器，建链就是一次普通 TCP 连接。

```json
{
  "id": "mc-1",
  "name": "三菱 Q 系列",
  "protocol": "mitsubishi-mc-3e",
  "transport": "tcp",
  "host": "192.168.1.50",
  "port": 5000
}
```

同一台 PLC 若配置成 **3E ASCII**（三菱手册里的「3E 帧（ASCII）」），把 `protocol` 换成
`mitsubishi-mc-3e-ascii`，端口与设备标签不变：

```json
{
  "id": "mc-ascii-1",
  "name": "三菱 Q 系列（ASCII）",
  "protocol": "mitsubishi-mc-3e-ascii",
  "transport": "tcp",
  "host": "192.168.1.50",
  "port": 5000
}
```

两种编码是**同一个驱动的两种说法**：命令、软元件表、`addressName` 形状、批量窗口、端码
映射全部一致，只有线上「字节 ↔ 十六进制文本」不同（请求头 9 字节 vs 18 字符，长度字段
分别以字节/字符计，字数据分别小端两字节/4 字符高位在前）。点位表可以原样复用。一个端口
只说一种编码：驱动**不做自动识别**，ASCII 插件接到二进制口会表现为链路失败而不是「读到 0」。

设备 `labels` 里放站参数（都可省略，省略即用默认值；支持十进制、`0x`、`h` 三种写法，
越界会让驱动创建失败并点名是哪个标签、合法范围是多少）：

| 键 | 默认 | 说明 |
|---|---|---|
| `networkNo` | `0` | 网络号（0..255） |
| `pcNo` | `0xFF` | PC 号 / 对方站号（0..255），默认即「本站直连」 |
| `ioNo` | `0x03FF` | 模块 I/O 号（0..65535），默认 0x03FF 表示 CPU |
| `stationNo` | `0` | 站号（0..255） |
| `monitorTimer` | `0x0010` | 监视定时器，单位 250 ms（0..65535）；默认 4 s |

点位用 register 寻址，`addressName` 形如 `<软元件>:<编号>[.<位>]`：

| 写法 | 含义 |
|---|---|
| `D:100` | 数据寄存器 D100，按 `dataType` 解一个或多个字 |
| `D:100.3` | D100 的第 3 位（`dataType` 必须是 `bool`；位号 0..15） |
| `M:0` | 内部继电器 M0（位软元件，`dataType` 必须是 `bool`） |
| `D:0x64` / `D:64h` | 十六进制编号，等价于 `D:100` |

软元件名不区分大小写。上表是三菱的表（`mitsubishi-mc-3e` / `-ascii`）：字软元件
D/W/R/ZR/Z/TN/CN/SD/SW，位软元件 M/X/Y/L/B/F/V/S/SM/SB/DX/DY/TS/TC/CS/CC。名字不在表里会在
组帧前被拒（`address_error`），不会「当成某个字区读回一堆 0」。基恩士与松下的表不同，见下文
「基恩士 MC 通道」「松下 MC 通道」。

```json
{
  "id": "tank-level",
  "name": "罐位",
  "channelId": "mc-1",
  "addressName": "D:100",
  "dataType": "float32",
  "byteOrder": "cdab"
}
```

**字节序**：MC 线上每个 16 位寄存器是小端，驱动先把字节对调成大端寄存器序列，再交给
通用 `ValueCodec`。因此 16 位类型用默认 `abcd` 即可；32 位类型在三菱里是**低字在前**，
对应 `byteOrder: "cdab"`。64 位值跨 4 个字时「4 字整体小端」这一形态现有四态表达不了，
请拆成两个 32 位点读（四态语义见下文「字节序」小节）。

**`.bit` 写是读-改-写，不是原子操作**：写 D100.3 会先读 D100、改第 3 位、再整字写回；
两次往返之间 PLC 若改了同字其它位，会被这次回写覆盖。需要严格原子性的场景请整字读写。

**批量窗口**：读/写字 ≤480 字、位 ≤3584 位；同软元件、同访问形态、首尾相接的点才合并进
一帧，跨空洞另起一帧。单个字点自身超过 480 字（如声明 481 个寄存器的数组）无法切窗，
发帧前就把该点标成 `address_error` 并点名上限，同批其它点照常读。

**`uic sim` 里 MC 从站**：`uic sim` 除了 Modbus/S7/BACnet 从站，还会默认起两个 MC 3E
从站：二进制在 `127.0.0.1:15000`（`--mc-port` 改）、ASCII 在 `127.0.0.1:15001`
（`--mc-ascii-port` 改；不占被占的 5000，理由同 S7 避开 102）。两个监听口**共用同一份
软元件内存**——ASCII 不是另一台 PLC，只是同一台 CPU 的另一种说法，所以从 ASCII 通道写进去
的值能从二进制通道读出来。示例配置（`DemoConfig.Build(enableLocalMc: true)`，即 `uic sim`
用的那套）里的 `mc-1` 设备直连二进制口，放 D0/D1 温度、D2/D3 压力、D4/D5 计数、M0
运行状态——和 Modbus/S7/BACnet 从站共用同一份脉搏，但软元件内存与它们不同源。
端码与不支持项的完整清单见 [protocol-status.md](protocol-status.md) §2.5。

### 三菱 MC 4E 通道（iQ-R，主站）

`protocol: "mitsubishi-mc-4e"` 表示走 **iQ-R 的 4E 帧（二进制）**——iQ-R 系列内置以太网口、
RJ71EN71，以及把 QJ71E71 配成 4E 时用它，`transport` 仍是 `tcp`，端口同样默认 **5000**。
4E 与 3E 的软元件表、站参数、`addressName` 形状、`byteOrder`、`.bit` 读-改-写语义**全部相同**，
只是帧层换了一代：请求副头带 2 字节序号（固定 `0x0001`，响应原样回显）、设备号 **4 字节**、
设备码 **2 字节**（3E 码零扩展）、子命令 `0002` 字 / `0003` 位。一个端口只说一种帧代际：
3E 端口配 4E（或反之）会表现为「连上了但永远无响应」或端码报软元件代码错误，驱动不做自动识别。

```json
{
  "id": "mc-4e-1",
  "name": "三菱 iQ-R",
  "protocol": "mitsubishi-mc-4e",
  "transport": "tcp",
  "host": "192.168.1.51",
  "port": 5000
}
```

设备 `labels` 与 3E 完全一致（`networkNo` / `pcNo` / `ioNo` / `stationNo` / `monitorTimer`，
默认 `0` / `0xFF` / `0x03FF` / `0` / `0x0010`），见上文「三菱 MC 3E 通道」的标签表。软元件表也是
三菱那张 25 项（字 D/W/R/ZR/Z/TN/CN/SD/SW，位 M/X/Y/L/B/F/V/S/SM/SB/DX/DY/TS/TC/CS/CC），
`addressName` 形状（`D:100`、`D:100.3`、`M:0`）、`byteOrder`、`.bit` 语义都照搬上一节。

**批量窗口是 4E 自己的上限**：读/写字 ≤**960** 字、位 ≤**7168** 位（iQ-R + E71 二进制上限）；
同软元件、同访问形态、首尾相接的点才合并进一帧，跨空洞另起一帧。单个字点自身超过 960 字
无法切窗，发帧前就标 `address_error` 并点名上限，同批其它点照常读。**端码与 3E 共用同一张
`0xC0xx` 表**（`0xC050..0xC052` / `0xC056` / `0xC05B` / `0xC05C` → `address_error`，`0xC059` →
`unsupported`，其余非零 → `protocol`，原始端码始终进消息）。本版只做 **iQ-R 方言**，不做 Q/L 的
4E（`0000/0001`、3 字节号 + 1 字节码）。边界与不支持项的完整清单见
[protocol-status.md](protocol-status.md) §2.5。

**内置从站也认 4E**：`Uic.Sim.Mitsubishi` 的 `McTcpSlaveServer` 以 `McFrameKind.R4E` 起一个
13 字节响应头、序号/路径原样回显的 4E 从站（`4e/*` 回环用例用的就是它）；但 `uic sim` 的默认
示例配置只把 3E 二进制/ASCII 两个口接进 DemoConfig，4E 目前用于主站↔从站回环自测。

### 三菱 A 兼容 1E 通道（主站）

`protocol: "mitsubishi-a1e"` 表示走 **A 兼容 1E 帧（二进制）**——QJ71E71-100、FX3U-ENET 这类
只认 1E 的老端口用它，`transport` 仍是 `tcp`，端口同样默认 **5000**。

```json
{
  "id": "mc-a1e-1",
  "name": "三菱 A 兼容 1E",
  "protocol": "mitsubishi-a1e",
  "transport": "tcp",
  "host": "192.168.1.60",
  "port": 5000
}
```

**1E 也有 ASCII 形态**：`protocol: "mitsubishi-a1e-ascii"` 是同一代帧的文本表示（工程工具
把 1E 端口配成 ASCII 时用），端口、站标签、软元件表、每帧上限都与二进制完全相同，只有
「字节 ↔ hex 文本」这一层不同——请求头 24 字符、响应头 4 字符、**没有长度字段、没有 STX/ETX**，
软元件码写成 4 位 hex 且**在号之前**（`D` = `4420` + 号 8 位）。二进制口打 ASCII（或反之）会
表现为「连上了但永远无响应」，所以协议名必须与实际配置一致，驱动不做自动识别。示例：

```json
{
  "id": "mc-a1e-ascii-1",
  "name": "三菱 A 兼容 1E ASCII",
  "protocol": "mitsubishi-a1e-ascii",
  "transport": "tcp",
  "host": "192.168.1.61",
  "port": 5000
}
```

1E 的帧头里**没有网络号、I/O 号、目标站号**，所以设备 `labels` 只认两个键，且都必须是
十进制、`0x` 前缀或 `h` 后缀（裸写 `FF` 会被拒）：

| 键 | 默认 | 说明 |
|---|---|---|
| `pcNo` | `0xFF` | PC 号 / 访问目标站：`0xFF` 本站，`01–40` 其它站（0 与 >`0x40` 会收到 PC 号错误） |
| `monitorTimer` | `0x0010` | 监视定时器，单位 250 ms（默认 4 s） |

从 3E 配置抄过来的 `networkNo` / `ioNo` / `stationNo` 会让驱动**创建失败**并点名该删哪个标签——
静默丢掉会让现场以为跨网访问生效了，实际一直打的是本站。

软元件表是 A 系列世代的子集（码是 2 字节 ASCII）：

| 类别 | 软元件 |
|---|---|
| 字 | `D` / `W` / `R` / `TN` / `CN` |
| 位 | `X` / `Y` / `M` / `L` / `S` / `F` / `B` / `TS` / `TC` / `CS` / `CC` |

`L` / `S` 与 `M` 同码（手册要求「L100 按 M100 指定」）。`ZR` / `SD` / `SM` / `SW` / `Z` / `V` /
`DX` / `DY` / `SB` 在 1E 里不存在，配置了会在组帧前报 `address_error`；特殊继电器/寄存器
按手册写 `M:9000` / `D:9000`。`addressName` 形状与 3E 相同（`D:100`、`D:100.3`、`M:0`）。

**每帧上限是 256 点**（二进制点数字段只有 1 字节、ASCII 2 字符，`00H`/`00` 表示 256），读/写、字/位都是这个数：
超过 256 字的数组点无法切窗，会在发帧前标 `address_error` 并点名上限。位/字打包与 3E
完全一致（位 2 点/字节、首点在高 4 位；字每点线上小端），所以 `byteOrder` 与 `.bit` 语义
照搬上一节。

**端码**：`00H` 正常；`5BH` 后跟 1 字节异常码，手册写明的 `10H` 是 PC 号错误（落
`address_error`）；其余非零码 → `protocol` 并保留两位十六进制原值——1E 章不列完整码表，
现场据此查所用模块的手册。边界与不支持项见 [protocol-status.md](protocol-status.md) §2.5。

### 三菱计算机链接 1C 通道（主站，串口）

`protocol: "mitsubishi-1c"` 表示走**计算机链接 1C 帧（格式 1 / 格式 4，ASCII）**——FX3U-232-BD /
FX3U-485-BD / FX3U-232ADP、QJ71C24 这类串行通信模块的「计算机链接」口用它。`transport`
**只接受 `serial`**；写 `tcp`/`udp` 会在创建期报 `Unsupported`（1C 是串行模块的帧格式，
以太网模块说的是 3E/4E）。规格见 SH-080008-AB 第 17 章。

```json
{
  "id": "fx-1c-1",
  "name": "FX3U 计算机链接",
  "protocol": "mitsubishi-1c",
  "transport": "serial",
  "serial": {
    "port": "/dev/ttyUSB0",
    "baud": 9600,
    "dataBits": 7,
    "parity": "even",
    "stopBits": "one",
    "readTimeoutMs": 500
  },
  "labels": { "frameFormat": "4" }
}
```

串口参数**不强制、不改写**：配置里写什么就用什么。手册常见组合是 **9600 7E1**，但模块侧
可另设，网关只按配置打开端口。

1C 的站参数与 3E 不同，`labels` 只认四个键（都必须是十进制、`0x` 前缀或 `h` 后缀）：

| 键 | 默认 | 说明 |
|---|---|---|
| `stationNo` | `0` | 本站站号 `00H`–`1FH`（0–31）；全局 `FFH` 不支持（设备读写用不到） |
| `pcNo` | `0xFF` | PC 号：`0xFF` 本站、`0x01`–`0x78` 其它站、`0x7D` 指定控制站、`0x7E` 当前控制站 |
| `messageWait` | `0` | 消息等待，`0`–`15`，单位 10 ms |
| `frameFormat` | `1` | 消息封装格式：`1`（报文体直接以和校验收尾）或 `4`（报文体 + 尾部 `CR LF`） |

`frameFormat` 是**模块侧设置**（Engineering 工具里选「格式 1 / 格式 4」），网关必须跟随；只接受
`1` 与 `4`，其余值创建失败并点名合法集。格式 4 相对格式 1 只多尾部 `0DH 0AH`，报文体、软元件表、
编号基数、位/字打包、和校验范围全部不变（`CR LF` 不在和校验范围内）。**同一物理口上的设备必须
用同一个 `frameFormat`**（一个模块一种格式），网关不静默改写。`frameFormat` 出现在 3E/1E 设备上
同样创建失败（那两代只有一种消息封装）。

`networkNo` / `ioNo` / `monitorTimer` 在 1C 上**不存在**，出现即创建失败并点名该删的标签——
和 1E 同一条理由：静默丢掉会让现场以为跨网/定时器生效了。

软元件表（ACPU 通用命令，码 1–2 字符 + 编号）：

| 类别 | 软元件 | 编号基数 |
|---|---|---|
| 字 | `TN` / `CN` / `D` / `W` / `R`（`D` 另有 `9000`–`9255` 特殊寄存器） | `W` 十六进制，其余十进制 |
| 位 | `X` / `Y` / `M` / `L` / `S` / `F` / `B` / `TS` / `TC` / `CS` / `CC`（`M` 另有 `9000`–`9255` 特殊继电器） | `X/Y/B` 十六进制，其余十进制 |

**编号基数按软元件分流**：`X/Y/B/W` 的编号是十六进制，裸写即十六进制（`X:10` 是
`X0010H` = 第 16 点，不是第 10 点）；其余是十进制，写成 `M:1F` 会被拒（不静默当别的数）。
定时器/计数器（`TN/CN/TS/TC/CS/CC`）编号只有 **3 位**（`0`–`255`），其余 4 位。`addressName`
形状 `<device>:<number>[.bit]` 与 3E 一致（`D:100`、`D:100.3`、`X:10`）。字软元件的 `.bit`
写仍是读-改-写（`WR` 1 字 → 改位 → `WW` 1 字），非原子。

**每帧上限**（附录 5）：位读 `BR` 256 点、位写 `BW` 160 点、字读 `WR` 64 字、字写 `WW` 64 字
——读与写的位上限不同（与 3E 的 480/3584 也不同），窗口按这四个数自动切。点数写 2 位
十六进制，`00` 表示 256。位软元件的字单位访问（把 M 区当 16 点一字批量读）本版不做，配置
成位区非 bool 会在分类阶段报 `address_error`。

**帧与校验**：请求 `ENQ` + 站号 + PC 号 + 命令 + 消息等待 + 软元件 + 点数 + [写数据] + 和校验；
响应 `ACK`（写成功，定长 5）、`NAK`（定长 7，带 2 位错误码）、`STX … ETX`（读成功，带数据）。
和校验从站号算起，**不含 `ENQ`/`STX`、含 `ETX`、不含自身**。格式 4 在每种报文的和校验之后追加
`CR LF`：`ACK` 7、`NAK` 9、`STX` 按点数 `+2`，和校验范围与值都不变（`CR LF` 不计入）。`NAK` 的错误码
**原样保留在消息里**（码表在所用通信模块的手册，网关不猜语义）。

**串口按口独占**：1C 的串口总线（引用计数 + 事务互斥 + 3.5 字符帧间隔）与 Modbus RTU 的总线
是两份独立实现，**同一物理口不能同时挂 Modbus RTU 与 1C**。需要两种协议就分两个口。

`uic sim` **不提供 1C 从站**（模拟器没有串口监听，Modbus RTU 也没有）；仓内 1C 回环用例跑在
测试的伪终端上。完整边界与不支持项见 [protocol-status.md](protocol-status.md) §2.5。

### 汇川计算机链接通道（主站，串口）

`protocol: "inovance-computer-link"` 表示走汇川 H1U / H2U / H3U 的**计算机链接**口（格式 1 /
格式 4，ASCII）——它与三菱 1C 是**同一套帧体**（`ENQ/ACK/NAK/STX/ETX` 划界、两位和校验、
无长度字段、每帧上限 256/160/64/64），换的是**软元件表与站参数**。规格见《H1U/H2U-XP 系列
可编程逻辑控制器 指令及编程手册》资料编码 19010209 C08 §5.6（p.223–228）与 §3.10（p.35）。
`transport` 只接受 `serial`。

```json
{
  "id": "inovance-1",
  "name": "H3U 计算机链接",
  "protocol": "inovance-computer-link",
  "transport": "serial",
  "serial": {
    "port": "/dev/ttyUSB0",
    "baud": 9600,
    "dataBits": 7,
    "parity": "even",
    "stopBits": "two",
    "readTimeoutMs": 500
  },
  "labels": { "stationNo": "1" }
}
```

串口参数照模块的 **D8120** 抄，网关不设默认也不改写。汇川现场常见 **9600 / 7 数据位 /
偶校验 / 2 停止位**（注意停止位与三菱 1C 常见的 1 位不同）。D8120 里与本协议相关的两位：

- **b13 和校验必须开启**：驱动始终收发两位和校验，关掉会全帧不匹配（表现为超时/NAK）；
- **b15 选消息封装格式**：`0` = 格式 1、`1` = 格式 4。本协议缺省 **4**（现场 HMI 常用），
  与模块设置不一致时用 `frameFormat` 显式覆盖。

| 键 | 默认 | 说明 |
|---|---|---|
| `stationNo` | `0` | 站号 `00`–`0F`（D8121；汇川出厂常为 1），超出即创建失败 |
| `pcNo` | `0xFF` | **固定 `FF`**：该字段在 FX/汇川系是字面量、不是目标站地址，写别的值创建失败 |
| `messageWait` | `0` | 消息等待 `0`–`15`，单位 10 ms |
| `frameFormat` | `4` | 消息封装格式：`1` 或 `4`（格式 4 = 报文体 + 尾部 `CR LF`） |

`networkNo` / `ioNo` / `monitorTimer` 在 1C 帧上**不存在**，出现即创建失败并点名该删的标签。

软元件表（码 1–2 字符 + 编号）：

| 类别 | 软元件 | 编号 |
|---|---|---|
| 字 | `D` / `TN` / `CN` | 十进制；`TN` 0–511、`CN` 0–255（3 位编号），`D` 0–8511（4 位） |
| 位 | `X` / `Y` / `M` / `S` / `T` / `C` | `X`/`Y` **八进制** 0–0377；`M` 0–7679（另有 8000–8511 特殊继电器）；`S` 0–4095；`T` 0–511；`C` 0–255 |

**`X`/`Y` 的编号是八进制，不是十六进制**：`X:10` 是第 **8** 个输入点（线上就是 `X0010`，
与现场在编程软件里看到的写法一致）；`X:8`/`X:9` 不存在（八进制没有 8/9，报 `address_error`），
`X:0x10` 也被拒（十六进制写法在这里会指向另一个点）。位 `T`/`C` 是 4 位编号（`T:100` → `T0100`），
字 `TN`/`CN` 是 3 位（`TN:100` → `TN100`）——同一个定时器的触点与当前值是两个软元件名。
区间取 H3U 各档最大，H1U/H2U 更小的点由 PLC 侧 `NAK` 兜底（错误码原样进消息）。

`SM` / `SD` / `R` / `V` / `Z` 不在 §5.6 的软元件清单里，配置了会在组帧前报 `address_error`
并列出本协议的软元件名；位区「16 点为一单元当字读」的模式本版不做，位区非 `bool` 同样在
分类阶段报 `address_error`。完整边界与证据见 [protocol-status.md](protocol-status.md) §2.5。

### DF1 通道（AB，主站，串口 / TCP）

`protocol: "ab-df1"` 表示网关作为 Allen-Bradley **DF1 全双工**主站，面向 SLC 5/03、5/04 与
MicroLogix 的通道 0。规格见 Publication 1770-6.5.16。`transport` 用 `serial`（直连）或 `tcp`
（串口服务器透传同一串字节流）。

```json
{
  "id": "df1-1",
  "name": "SLC 5/04 通道 0",
  "protocol": "ab-df1",
  "transport": "serial",
  "serial": {
    "port": "/dev/ttyS0",
    "baud": 9600,
    "dataBits": 8,
    "parity": "none",
    "stopBits": "one",
    "readTimeoutMs": 300
  },
  "labels": { "stationNo": "1", "checksum": "bcc", "retries": "3", "timeoutMs": "1000" }
}
```

串口参数照 SLC 通道 0（Channel Configuration）抄，网关不设默认也不改写；现场最常见
**9600 / 8 数据位 / 无校验 / 1 停止位**。

| 键 | 默认 | 说明 |
|---|---|---|
| `stationNo` | `1` | 目标节点号 0–254（`0` 是「由接口模块回填本节点号」，不能当缺省） |
| `srcNo` | `0` | 本机源节点号 0–254；`0` 表示由模块回填 |
| `checksum` | `bcc` | `bcc` 或 `crc`，必须与通道 0 的校验设置一致，否则每帧都失败（表现为连上但一直 NAK/校验错） |
| `retries` | `3` | NAK / 等 ACK / 等回包超时的重发上限，1–10 |
| `timeoutMs` | `1000` | 单步超时（等 ACK、等回包），50–60000 |
| `maxReadBytes` | `236` | 单帧读字节上限（SLC 500/5/01/5/02 是 82，带 IP 是 225） |
| `maxWriteBytes` | `234` | 单帧写字节上限（SLC 500/5/01/5/02 是 82，带 IP 是 223） |
| `probeAddress` | `N7:0` | 探活地址 |

地址语法（`N/B/F/T/C` 文件表）：

| 类别 | 地址 | 说明 |
|---|---|---|
| 字 | `N7:0` / `F8:0` | `N`=integer、`F`=float（float 占 2 字，整段反转） |
| 位（字内） | `N7:0/3` / `B3:0/5` | 读整字后本地取位；写走读-改-写（非原子） |
| 定时器/计数器子元素 | `T4:0.PRE` / `T4:0.ACC` / `C5:0.PRE` | `.PRE`=预置值（子元素 1）、`.ACC`=当前值（子元素 2） |

**数据区一律小端**：驱动固定按 `DataFormat.DCBA` 整段反转，**忽略**点位/设备的 `byteOrder`——
SLC 只有一种线上口径，改 `byteOrder` 不会改变行为。

**明确不支持**（配置了在组帧前报 `address_error` 并点名）：`S`/`R`/`ST`/`A`/`BCD` 文件、`I:`/`O:`
槽位、`T`/`C` 的 `.EN/.DN/.TT` 位号、PLC-5 的 word range 与逻辑/ASCII 地址。半双工轮询
（PLC-5、SLC 5/01/5/02）、CSP Ethernet（TCP 2222）与 CIP `Execute PCCC` 不在本协议内。
完整边界与证据见 [protocol-status.md](protocol-status.md) §2.12。

### PPI 通道（西门子 S7-200，主站，串口 / TCP）

`protocol: "siemens-ppi"` 表示网关作为 **西门子 S7-200 的 PPI 主站**，站在 PPI 编程口 /
PPI 电缆那一侧。PPI 与 S7-300/400 的 `s7` 是两条不同的链路：编程口只能走 PPI。`transport`
用 `serial`（直连 RS-485）或 `tcp`（串口服务器透传同一串字节流）。

```json
{
  "id": "ppi-1",
  "name": "S7-200 CPU226",
  "protocol": "siemens-ppi",
  "transport": "serial",
  "serial": {
    "port": "/dev/ttyS0",
    "baud": 9600,
    "dataBits": 8,
    "parity": "even",
    "stopBits": "one",
    "readTimeoutMs": 300
  },
  "labels": { "stationNo": "2", "masterNo": "0", "retries": "3", "timeoutMs": "1000" }
}
```

串口参数照 S7-200 的 PPI 端口设置抄，网关不设默认也不改写；现场最常见 **9600 / 8 数据位 /
偶校验 / 1 停止位**（出厂 PPI 端口是 187.5 kbaud / 8 / E / 1，标签里改 `baud` 跟上）。

| 键 | 默认 | 说明 |
|---|---|---|
| `stationNo` | `2` | 从站（PLC）PPI 地址 = 链路帧 `DA`，0–126（S7-200 出厂缺省 2） |
| `masterNo` | `0` | 主站（PC / PPI 电缆）地址 = 链路帧 `SA`，0–126 |
| `retries` | `3` | 超时与协议错的重发次数 |
| `timeoutMs` | `1000` | 单次事务超时 |
| `maxReadBytes` | `208` | 单帧读**数据字节**上限 |
| `maxWriteBytes` | `208` | 单帧写**数据字节**上限 |
| `probeAddress` | `v:0` | 探活地址（缺省读 VW0，即 `v:0` + `uint16`） |

地址语法 = `区:字节偏移[.位号]`（与其它协议共用的 `addressName` 文本口径；区名大小写不敏感）：

| 类别 | 地址示例 | 说明 |
|---|---|---|
| V 内存 | `v:100` | area `0x84` + **DB1**（VW100 就写 `v:100` 配 `uint16`，VD100 写 `v:100` 配 `float`/`uint32`） |
| M / I / Q | `m:10.0` / `i:0.0` / `q:0.0` | 区码 `0x83` / `0x81` / `0x82`（DB0）；`.位号` 0–7 |
| 模拟量 | `aiw:0` / `aqw:0` | S7-200 特有，区码 `0x06` / `0x07`，**只字读写、位访问报错** |

读几字节由点位 `dataType`（`byte`/`uint16`/`float`/`bool`…）决定，**不在地址文本里写 B/W/D**；
`.位号`（0–7）只对 I/Q/M 的 `bool` 位访问有效，AI/AQ 除外。`bit` 8–15 与表外区（`sm`/`s`/`t`/`c`/`hc`）
一律在组帧前报 `address_error` 并点名。

**数据区大端**，尊重点位/设备的 `byteOrder`（VD 里的 float 常配 `CDAB`——与 AB DF1 忽略
`byteOrder` 不同，因为 S7 家族的大端布局是确定的，只有字序可调）。

**明确不支持**：多主令牌环、STOP/RUN、密码读取、固件下载、自由口模式、`SM`/`S`/`T`/`C`/`HC`
区、AI/AQ 位访问、SD1 短帧寻呼主动发、PPI Over Ethernet（走 `s7`）。完整边界与证据见
[protocol-status.md](protocol-status.md) §2.13。

### 基恩士 MC 通道（主站）

`protocol: "keyence-mc-3e"`（二进制）/ `"keyence-mc-3e-ascii"`（ASCII）：基恩士 KV 系列启用
**MC 协议 QnA 兼容 3E** 服务后接进来。帧、命令、站参数、批量窗口与三菱完全一致（一个工厂
只差协议名与软元件表），默认端口同样 **5000**。上位条件属现场事实：KV-7500/5500 内置以太网
直接开 MC 服务；带 KV-EP21V / KV-NC1EP 的机型需要 CPU 功能版本 V2 及以上；KV STUDIO 的
8500 端口与 Upper Link 的 8501 是两个别的服务，不能只改网关端口。

```json
{
  "id": "kv-1",
  "name": "基恩士 KV-7500",
  "protocol": "keyence-mc-3e",
  "transport": "tcp",
  "host": "192.168.1.30",
  "port": 5000
}
```

点位必须用 **MC 名**，不能填 KV 工程名（`EM100` → `D:100100`、`FM100` → `R:100`、
`DM100` → `D:100`；`T10`/`C10` 的触点用 `TS:10`/`CS:10`，当前值用 `TN:10`/`CN:10`）：

| 类别 | 软元件 |
|---|---|
| 字（十进制编号） | `D` `SD` `R` `TN` `CN` |
| 字（十六进制编号） | `ZR` `W` |
| 位（十六进制编号） | `X` `Y` `B` |
| 位（十进制编号） | `M` `L` `SM` `TS` `TC` `CS` `CC` |

这张表是 KV 手册「设备区域」明确给出的子集：三菱表里有的 `Z`/`F`/`V`/`S`/`SB`/`DX`/`DY`
在基恩士通道上**直接报 `address_error`**（消息列出本表支持的名字），不猜、不等端码
`C05C`。现场某型号确认支持后加一行即可。

### 松下 MC 通道（主站）

`protocol: "panasonic-mc-3e"`：松下 FP7 内置 LAN 的 **MC 协议（QnA 兼容 3E 二进制）**，
仅 TCP 客户端，默认端口 **5000**（以 FPWIN GR7 里实际的 `Home port number` 为准）。
FP7 的 MC 服务要在 `Options → FP7 Configuration → Built-in ET-LAN → User connection information`
里显式设成 `MC protocol (QnA compatible 3E frame, binary)` + `TCP/IP` + `Server connection`。
**松下没有 ASCII 形态**：它的 ASCII 是 MEWTOCOL，属于另一个插件；配 `panasonic-mc-3e-ascii`
在注册表层面就不存在（`config/apply` 整份被拒）。

| 类别 | 软元件 |
|---|---|
| 字 | `DT`（数据寄存器，码 `0xA8`）`LD` `TN` `CN` `SD` |
| 位 | `X` `Y` `L` `R`（内部继电器，码 `0x90`）`TS` `CS` `SM` |

**位区按「字号.位号」书写**，线上是绝对位号 `字号 × 16 + 位号`：

| 现场写法 | 配置写法 | 线上绝对位 |
|---|---|---|
| `R10.A` | `R:10.0xA`（或 `R:10.Ah`、`R:10.10`） | `10*16+10 = 170` |
| `R0.0` | `R:0.0` | `0` |
| `X1.8` | `X:1.0x8` | `1*16+8 = 24` |

位区只做 `bool` 单点：不带 `.bit`（`R:10`）或配非 `bool`（`R:10.3` + `uint16`）都报
`address_error`——本版不做「16 点当 1 字」的位区字访问。三菱/基恩士的位区则相反：位号就是
绝对位号，且不接受 `.bit` 后缀。注意松下的 `R` 是**内部继电器**（`0x90`），不是三菱的文件
寄存器（`0xAF`），点表跨厂商抄写要用本表的名字。

### EtherNet/IP + CIP 通道（主站）

`protocol: "ethernet-ip-cip"` 表示网关作为主站，走 EtherNet/IP 封装 + CIP 显式报文。
**通道**的 `transport` 取 `tcp`，`port` 填 **44818**（EtherNet/IP 显式信息端口）；`udpPort`
只用于 UCMM 裸 CIP 报文（本项目约定，见下文）。**设备标签**里的 `transport` 是另一件事：
它在 `unconnected`（默认，SendRRData）与 `connected`（ForwardOpen + SendUnitData）之间选
CIP 显式信息的承载方式——两者都仍是轮询，不是 Class 1 I/O 订阅。

```json
{
  "id": "ch-eip",
  "name": "EtherNet/IP 显式信息",
  "protocol": "ethernet-ip-cip",
  "transport": "tcp",
  "host": "192.168.1.60",
  "port": 44818,
  "maxConcurrency": 1,
  "timeout": "1s",
  "connectTimeout": "3s"
}
```

`maxConcurrency` 建议 1：一台 PLC 的显式信息会话是共享的，多条并发连接没有收益，
反而更容易撞上 PLC 的会话数上限。

设备 `labels` 里放协议私有开关（都可省略）：

| 键 | 默认 | 说明 |
|---|---|---|
| `dialect` | `auto` | `symbolic` / `file` / `auto`；决定 `addressName` 交给哪个解析器 |
| `transport` | `unconnected` | `unconnected`（SendRRData）或 `connected`（ForwardOpen/LargeForwardOpen + SendUnitData）；非法值按 `address` 拒绝 |
| `slot` | `0` | 背板槽号 0..255；`connected` 时用 Port Segment 经背板到该槽，0 = 本地控制器 |
| `largePacket` | `false` | `connected` 时先协商 LargeForwardOpen（4000B）；设备拒绝（status `0x08`）自动回退标准 500B；`unconnected` 下不生效 |
| `udpPort` | `2222` | UCMM（裸 CIP 报文）目标端口；只影响驱动暴露的 `SendUcmmAsync` 路径，不影响周期采集 |

点位地址 `addressName` 分三类，**具体用哪一类由设备方言与写法决定**：

| 写法 | 方言 | 含义 |
|---|---|---|
| `Motor1.Run` | symbolic | 控制器标签；点号分段，支持数组下标 `Motor1.Temps[3]` |
| `N7:0` | file | PLC-5/SLC 500 文件地址：`<文件号>:<元素>[.<成员>]`，如 `F8:1`、`T4:2.ACC` |
| `object:1:1:3` | 任意 | 对象属性：`object:<class>:<instance>:<attribute>`（十进制的正整数） |
| `Motor1.Run.0` | symbolic | 位地址：末尾纯数字段是位号（0..255），编码成 BitSegment；`Motor1.Run.DN` 这类助记位名仍是普通符号段 |

`dialect: "auto"`（默认）按形态猜：**有冒号**判文件方言，其余判符号方言。文件数组
（`N7[3]`）剥掉下标后只剩文件号、与符号标签形态无法可靠区分，因此**必须显式写
`dialect: "file"`**。

```json
{
  "id": "motor-speed",
  "name": "电机转速",
  "channelId": "ch-eip",
  "addressName": "Motor1.Speed",
  "dataType": "float32"
}
```

**类型必须与设备上的真实类型一致**：驱动拿回包里的 CIP 类型码与 `dataType` 比对，
不一致当场报 `address_error`（不会拿 4 字节按另一种类型硬解出一个「看起来正常」的值）。
`int32`/`int`、`uint16`/`ushort` 这类同义写法都行——比的是 CIP 类型码，不是枚举成员。

**数组**：元素数可以写在地址里（`Motor1.Temps[3]`），也可以写在点位 `count`（`count: 3`），
两者等价；**两处都写且不相等**即自相矛盾，驱动在发帧前报 `address_error` 并点名 `count`。
超过 500 个元素自动走分片读/写（ReadTagFragmented/WriteTagFragmented），不再拒绝。

**批量读**：一次 `ReadAsync` 里的多个标签会打进一条 MultipleService（按协商包预算切批、
同一标签的重复点位只读一次），逐项状态各自落质量；从站回 `0x06` partial transfer 时降级
单读、仍不足再分片。

**位写**：`Motor1.Run.0` 这类位地址的写走 ReadModifyWrite（只置目标位、保留其余位，
不是整字覆盖）。

**UDT 结构体**：结构体点位把 `dataType` 写成 `none`，驱动按回包 `0x02A0` 句柄取模板后
解码成结构值。结构值直接经 `EipCipDaq.ReadAsync`/`WriteAsync` 取 `ValueStruct`，
`DaqSession` 不承载结构体（按成员名取值）。

**变量浏览**：`EipCipBrowser` 提供在线 Symbol Object 枚举（`.OnlineTree`）与离线 `.acd`
解析（`.OfflineTree`），并给身份短名；它是低频诊断动作，不进逐轮采集接口。

**对象属性只读**：`GetAttributesSingle` 的回包不带类型码，类型只能由 `dataType` 声明；
因此驱动要求回包字节数**恰好等于** `元素数 × 宽度`（`object:1:1:7` 是 32 字节的
`product_name`，配 `uint16` 会被宽度挡下）。写对象属性（`SetAttributeSingle`）不支持。

**明确不支持**：Class 1 I/O 与 RPI 周期采样、CIP Security、多维数组、写对象属性，以及
标量 CIP STRING 解码；8 位有符号 `SINT` 没有对应的 `dataType`（8 位无符号用 `byte`，
CIP 上是 USINT）。协议细节见 [protocol-status.md](protocol-status.md) §2.6。

**从站只在进程内**：`Uic.Sim.EipCip` 是回环自测用的 TCP + UDP 从站（MultipleService、
分片、掩码写、模板与符号列表、ForwardOpen + SendUnitData），**没有接进 `uic sim`**
（与 MC 3E 不同）。`examples/eip-cip-loopback.json` 是按本节写法给出的完整示例，能过
`check`；要真跑起来需要自备 CIP 从站，或在测试里按该示例起进程内从站
（见 `tests/Uic.Tests/EipCip/EipCipLoopbackTests.cs`）。

### 欧姆龙 CIP 通道（主站）

`protocol: "omron-cip"` 面向欧姆龙 NJ/NX，是 `ethernet-ip-cip` 的**方言 + 画像**：通道/封装/
会话/ReadTag/WriteTag/分片全部与上一节相同（`transport: "tcp"`、`port` 填 **44818**），差别只在
地址文法、单标签字节上限与两处明确拒绝。点表按 NJ/NX 的变量名写，**不需要** `GVL.` 前缀。

```json
{
  "id": "ch-omron",
  "name": "欧姆龙 NJ/NX CIP",
  "protocol": "omron-cip",
  "transport": "tcp",
  "host": "192.168.1.30",
  "port": 44818,
  "maxConcurrency": 1,
  "timeout": "1s",
  "connectTimeout": "3s"
}
```

设备 `labels`（都可省略）：

| 键 | 默认 | 说明 |
|---|---|---|
| `dialect` | `omron` | 缺省即 `omron`（欧姆龙标签解析器：拒绝多维数组、数组下标必须 ≥1）；显式写 `symbolic`/`auto` 会退回 ControlLogix 的宽松解析器，只有确实要用那套文法时才写 |
| `transport` | `unconnected` | `connected` 时走 LargeForwardOpen + SendUnitData |
| `slot` | `0` | 背板槽号（`connected` 时用 Port Segment） |
| `maxReadBytes` | `1000` | 单标签读字节上限；按元素宽度换算元素数，超出在发帧前逐点标坏 |
| `maxWriteBytes` | `1444` | 单标签写字节上限；超出自动走 `WriteTagFragmented`(0x53) 分片 |

点位地址 `addressName`：

| 写法 | 含义 |
|---|---|
| `GVL.Velocity` | 全局变量表里的变量 |
| `Velocity` | 无前缀全局变量（点号分段仍生效） |
| `Program.Main.Count` | POU 局部变量（`Program.<POU>.<变量>`） |
| `GVL.Values[3]` | 数组元素（元素数也可写点位 `count`，两处都写必须相等） |
| `GVL.Motor.Speed` | 结构体成员（成员本身必须是标量） |
| `GVL.Word.1` | 位段：末尾纯数字段是位号，编码成 BitSegment |

**明确拒绝**（发帧前报错、逐点标坏，不假装解码）：多维数组 `GVL.Matrix[0,1]`（不静默按
单维解析）、UDT 结构体（`dataType: "none"`）的读与写、CIP STRING，以及空段/数字开头/非法
下标这类语法错。**超限读**是配置错（`DataTypeError`），不会拖垮同轮其它好点；**超限写**按
字节切块，从站侧看到的是多条 `0x53` 而不是一条超长 `0x4D`。

`omron-cip` 与 `ethernet-ip-cip` 是**两个单例**：即使通道/设备配置相同也各持一条会话，
因为两者的设备画像不同（字节上限、UDT 支持、方言）。边界见
[protocol-status.md](protocol-status.md) §2.7。

### FINS 通道（主站）

`protocol: "fins"` 表示网关作为主站，走欧姆龙 FINS 命令（W342/W421）。同一个协议名支持
两种承载，由 `transport` 选择：

| `transport` | 封装 | 建链 |
|---|---|---|
| `tcp` | FINS/TCP：FINS 帧外再套 16 字节头（`FINS` + length + command + error），普通请求/响应用 command `0x00000002` | 先做一次 W421 节点地址握手（command 0 → 1），把握手分配的 client node 作为后续 SA1 |
| `udp` | FINS/UDP：一条 datagram 一帧，没有外层头 | 无握手，`sourceNode` 必须显式配 |

端口默认 **9600**（`channel.port` 可改）。`maxConcurrency` 建议 1：一台 PLC 的 FINS 会话
是共享的，多连接没有收益。

```json
{
  "id": "fins-1",
  "name": "欧姆龙 CJ2",
  "protocol": "fins",
  "transport": "tcp",
  "host": "192.168.1.20",
  "port": 9600,
  "timeout": "1s",
  "connectTimeout": "3s",
  "maxConcurrency": 1
}
```

设备 `labels` 放两个节点号（FINS 头里的 DA1/SA1）：

| 键 | 默认 | 说明 |
|---|---|---|
| `targetNode` | 必填 | PLC 的 FINS 节点地址 1..254，写入 DA1 |
| `sourceNode` | TCP 为 `0`；UDP 必填 | 本机节点，写入 SA1。TCP 的 `0` 表示请服务端分配；UDP 必须 1..254，因为没有握手可分配 |

三个数都接受十进制、`0x` 前缀与 `h` 后缀；越界（0、255 及以上）在配置校验阶段拒绝——
被静默截断的节点号会去连一个不存在的节点，现象是「握手成功但每个点位都超时」。

点位地址 `addressName` 是 `<区>:<字地址>[.<位>]`：

| 区 | 说明 |
|---|---|
| `CIO` / `WR` / `HR` / `AR` | 字区；word 区代码与 bit 区代码是两个不同字节（如 CIO 字 `0xB0`、位 `0x30`） |
| `DM` | 数据存储区 |
| `EM0`..`EM12` | 扩展内存 bank，编号必须显式写（`EM` 单独出现不是 bank 0） |

示例：`DM:100`（一个字）、`CIO:0.0`（CIO 第 0 字的第 0 位）、`EM7:100`。

```json
{
  "id": "temperature",
  "name": "温度",
  "channelId": "fins-1",
  "addressName": "DM:100",
  "dataType": "uint16"
}
```

**位与字不能混用**：`.bit` 结尾的位地址只接受 `dataType: "bool"` 的标量；word 区上的
`bool` 点位**必须**带 `.bit`，否则驱动报 `address_error`（否则只能猜「整字是否为 0」，
读回来恒为「非 0 即真」）。`.bit` 也不支持数组。

**读合并、写逐点**：读时同区、同 word/bit 模式、首尾严格相接的点位合并成一条 0101
（word ≤ 499 字、bit ≤ 998 位，按 1016 字节报文上限折算），跨空洞/跨区/超上限各自切窗；
写一律逐点发 0102——FINS 写没有幂等标记，合并后失败无法判断哪一点落地。

**结束码映射**：`0x1101`/`0x1102`/`0x1103`/`0x1104`（区代码无效、访问大小错、首地址越界、
范围越界）→ `address_error`；`0x2002`（数据被保护）→ `bad`；其余（含 `0x0401`
undefined command）→ `protocol`。原始码始终进错误消息，现场据此查手册补表。

**`uic sim` 也能跑通这条链路**：`sim` 模式会在 `127.0.0.1:9601` 上同时起 FINS/TCP 与
FINS/UDP 从站（`--fins-port` 可改；默认不取 9600 是为了不挡住现场或本机真实设备），
两条通道共用一份内存模型。示例配置的 `fins-tcp-1`（`sourceNode: "0"`，走握手指派）与
`fins-udp-1`（`sourceNode: "2"`）各带 `DM:100`（温度，0.1 °C）、`CIO:0.0`（运行状态）与
`DM:200`（两元素 `uint16` 数组）三个点位。`fins/sim_mode_demo_config_reads_tcp_and_udp_points`
把「示例配置 → 真实从站 → 真实主站」在两种承载上各跑一遍。

**本版本明确不支持**：跨网络层路由（DNA/DA2 与 SNA/SA2 固定 0，只做本地网络 CPU）、
CMND 与 0101/0102 之外的命令族、订阅（纯轮询）。串口上的欧姆龙走另一个协议名
`omron-hostlink`（见下节）。边界见 [protocol-status.md](protocol-status.md) §2.8。

### Host Link 通道（欧姆龙，主站）

`protocol: "omron-hostlink"` 表示网关作为欧姆龙 **Host Link** 主站——PLC 的 RS-232C/RS-422
口上的 ASCII 协议（也可经 MOXA 一类的串口服务器转成 TCP 单个连接）。跟 `fins` 是两条独立
链路：`fins` 是二进制 FINS 帧直载 TCP/UDP，Host Link 是 ASCII 外壳里装负载。

一套外壳按设备标签 `mode` 选负载：

| `mode` | 头代码 | 负载 | 能力 |
|---|---|---|---|
| `fins`（缺省） | `FA` | ASCII hex 化的 FINS 帧，FINS 头是**直连四字节**（ICF/DA2/SA2/SID） | 全部 FINS 内存区与位访问，与 `fins` 同一份区代码表 |
| `cmode` | `RR` / `RD` / `WR` / `WD` | 经典 C-mode 命令 | 只有 CIO（0..6143）与 DM（0..9999）的**字**访问 |

```json
{
  "id": "hostlink-1",
  "name": "欧姆龙 CP1H（RS-232C）",
  "protocol": "omron-hostlink",
  "transport": "serial",
  "serial": {
    "port": "/dev/ttyUSB0",
    "baud": 9600,
    "dataBits": 7,
    "parity": "even",
    "stopBits": "one"
  },
  "timeout": "1s",
  "maxConcurrency": 1
}
```

串口服务器形态把 `transport` 换成 `"tcp"` 并配 `host`/`port`（常见 4001），其余不变——
一台上位机也要占一个 TCP 连接，不能多个 TCP 连接同时说话。

设备 `labels`：

| 键 | 默认 | 说明 |
|---|---|---|
| `unit` | `0` | Host Link 单元号 0..31，写入每帧第二个字段（`@00` 的 `00`） |
| `mode` | `fins` | `fins` 走 FA 帧，`cmode` 走 RR/RD/WR/WD；其它值报 `unsupported`，不静默退回 FA |
| `wait` | `0` | FA 帧的响应等待时间 0..15，单位 10 ms |

`unit` 与 `wait` 接受十进制、`0x` 前缀与 `h` 后缀；越界（`unit` > 31、`wait` > 15）在配置
校验阶段拒绝——32..99 不是合法单元号，配错的现象是「链路上完全没回帧」，比报错难查得多。

点位 `addressName` 随 `mode` 而定：

- `mode=fins`：`<区>:<字地址>[.<位>]`，与 `fins` 完全一致（`DM:100`、`CIO:0.0`、`EM7:100`）。
- `mode=cmode`：只有 `CIO:<0..6143>` 与 `DM:<0..9999>`，**没有位命令**——`.bit` 地址与
  `bool` 点在此模式下组帧前直接报 `address_error`，消息点名改用 `mode=fins`。用「读整字
  再取位」凑出来的写会覆盖同字另外 15 位。

**帧与校验**：`@` + 单元号(2, BCD) + 头代码 + 正文 + FCS(2) + `*CR`。FCS 从 `@` 到正文末尾逐
**ASCII 字符**异或（异或的是字符本身 `0x34`，不是它解码出的半字节 `0x4`），两位大写十六进制。
响应比请求多两位等待时间回显，解析按奇偶性判定（FINS hex 长度必为偶数）。

**读窗口**：FA 单帧最多 250 字（一条响应上限 1115 字符，不是 FINS 的 499 字），C-mode
单帧 30 字——超了就切窗，不做多帧响应拼接。读只合并同区、严格相邻的字，跨空洞与跨区各自
起窗；写一律逐点。

**结束码映射（C-mode）**：`00` 正常；`13`/`14`/`18`/`A3`/`A4`/`A8`（FCS、格式、帧长，
含「发送数据被中止」四类）→ `protocol`；`15`/`A5`（条目数/条目数据错）与 `01`（RUN 模式下
不可执行）→ `address_error`；`21`（CPU 单元故障）与未知码 → `protocol`。原始码始终进错误消息。
FA 的结束码沿用 FINS 的映射。

**本版本明确不支持**：跨网络路由（直连 ICF=`00`，`DNA`/`DA1` 固定 0）、C-mode 的位命令与
RC/RG 时钟命令、多帧响应拼接、订阅。边界见 [protocol-status.md](protocol-status.md) §2.8.1。

### ADS 通道（主站）

`protocol: "ads"` 表示网关作为 Beckhoff TwinCAT ADS 主站，走 AMS over TCP
（`transport: "tcp"`）。地址直接用 PLC **符号名**（如 `MAIN.Temp`），不需要写索引组 + 偏移。

```json
{
  "id": "ads-1",
  "name": "TwinCAT PLC",
  "protocol": "ads",
  "transport": "tcp",
  "host": "192.168.1.30",
  "port": 48898,
  "timeout": "2s",
  "connectTimeout": "3s",
  "maxConcurrency": 1
}
```

端口默认 **48898**（AMS 标准端口，`channel.port` 可改）。`maxConcurrency` 建议 1：
一条 AMS/TCP 连接上不允许两问交叉，驱动内部已用请求闸串行化。

设备 `labels` 放 AMS 两侧的 NetId 与端口（32 字节 AMS 头的 Target/Source 部分）：

| 键 | 默认 | 说明 |
|---|---|---|
| `targetNetId` | 必填 | 目标（PLC）NetId，形如 `a.b.c.d.e.f`（六个 0..255 十进制八位组） |
| `targetPort` | `851` | 目标 AMS 端口；TwinCAT 3 默认 runtime 是 851 |
| `sourceNetId` | 本机回环 | 源（网关）NetId，缺省取本机回环地址派生 |
| `sourcePort` | 随机高位 | 源 AMS 端口；演示配置用 65534 避开 TC3 的 851/852 |

NetId 的六个八位组越界（>255）或个数不对在配置校验阶段拒绝——被静默截断的 NetId
会去连一个不存在的目标，现象是「能建链但每个点位都超时」。

点位 `addressName` 就是符号名：

```json
{
  "id": "temperature",
  "name": "温度",
  "channelId": "ads-1",
  "addressName": "MAIN.Temp",
  "dataType": "float",
  "byteOrder": "dcba"
}
```

**值点位必须声明 `byteOrder: "dcba"`**：ADS 线上是 PLC 原生小端，`ValueCodec` 的默认
`abcd` 按大端连续字节解释。声明 `dcba` 让驱动把整段反转回大端再交给 codec，数组逐元素
反转由 codec 负责——驱动只做「整段翻转」这一件事。字符串/字节流不受影响，无需声明。

**句柄是驱动内部细节**：首次读/写某符号时驱动发 `GET_SYMHANDLE_BYNAME`（ReadWrite 服务）
取 4 字节句柄并按符号名缓存，之后复用。TwinCAT 在线重编译会让旧句柄失效（AMS 错误
`0x711`），驱动自动释放 → 重取 → 重读一次，不把点静默记成坏值。

**错误码映射**：`0x6` / `0x7` / `0x712` → `comm_error`（触发重建）；`0x711` → 自愈；
其余 → `protocol`。原始码始终进错误消息。

**`uic sim` 也能跑通这条链路**：`sim` 模式会在 `127.0.0.1:48898` 上起 AMS/TCP 从站
（`--ads-port` 可改），与其它从站共用一份脉搏。示例配置的 `ads-1` 设备点位覆盖
`MAIN.Temp`（float）、`MAIN.Pressure`（float）、`MAIN.Counter`（uint32）与
`MAIN.Running`（bool）。`ads/sim_mode_demo_config_reads_points` 把「示例配置 → 真实从站 →
真实主站」串起来跑一遍。

**本版本明确不支持**：订阅/通知（AddNotification）、UDP 承载、AMS 路由（跨路由器的 NetId
转发）、符号浏览（`0xF009` SYM_INFO 仅常量保留未接驱动）、事件/日志/文件等其它命令族。
边界见 [protocol-status.md](protocol-status.md) §2.9。

### `protocol: "iec104"`（IEC 60870-5-104 主站）

网关作为主站（控制站），走 IEC 60870-5-104 遥测/遥控。APDU 直接承载于 TCP 字节流
（起始字节 `0x68` + 1 字节长度自定界，**没有 TPKT、COTP 或 CR/CC 握手**——那些是 S7comm
的 ISO-on-TCP 封装，不是 104）。端口默认 **2404**（IANA 注册）。

```json
{
  "id": "temperature",
  "name": "温度",
  "channelId": "iec104-1",
  "addressName": "1:2",
  "dataType": "float",
  "byteOrder": "dcba"
}
```

| 字段 | 说明 |
|---|---|
| `addressName` | `ca:ioa`——公共地址 CA（十进制 1..65534）+ 信息对象地址 IOA（0..0xFFFFFF，3 字节小端）。一个 IOA 就是一个点，**没有 word.bit 位寻址**（写 `.位号` 会被驱动拒绝） |
| `byteOrder` | 值点位用 `dcba`：104 是 Mode 1（小端在前），`ValueCodec` 按 DCBA 还原；`string`/`bytes` 不受影响 |
| 读 | 每次按 CA 发一次总召唤（C_IC_NA_1）收整站快照，逐点位按 `DataType` 选 TypeID（Bool→1 / 16 位→9 / 32 位与浮点→13）；快照里没有的 IOA 记坏点（DataTypeError），不猜 |
| 写 | Bool→单点命令 C_SC_NA_1(45)、32 位/浮点→短浮点设定 C_SE_NC_1(50)，等激活确认（COT=7 且 P/N=0）；否定确认记失败。**命令不自动重发**（合闸/分闸有副作用） |

`uic sim` 也能跑通这条链路：`sim` 模式会在 `127.0.0.1:2404` 上起一个 104 从站
（`--iec104-port` 可改），与其它从站共用一份脉搏。示例配置的 `iec104-1` 设备点位覆盖
IOA 1（bool 单点）、IOA 2/4（float 短浮点）、IOA 3（uint32 计数）。`iec104/sim_mode_demo_config_reads_iec104_points`
把「示例配置 → 真实从站 → 真实主站」串起来跑一遍。边界见 [protocol-status.md](protocol-status.md) §2.10。

## 设备 `devices[]`

| 字段 | 默认 | 说明 |
|---|---|---|
| `id` | 必填 | `^[a-z0-9][a-z0-9._-]{0,63}$` |
| `name` | — | 显示名（同时是 OPC UA 设备节点的 DisplayName） |
| `channelId` | 必填 | 必须指向已存在的通道 |
| `enabled` | `true` | |
| `interval` | `1s` | 采集周期，`>= 10ms` |
| `timeout` | 通道超时 | 本设备的单次请求超时 |
| `retries` | `0` | 0..10，仅对**临时性失败**（超时、链路断开）重试；地址错、协议错不重试 |
| `unitId` | `1` | Modbus 从站地址 1..255 |
| `byteOrder` | `abcd` | `abcd` / `cdab` / `badc` / `dcba`，点位可覆盖；只影响 32/64 位数值，`string`/`bytes` 不重排 |
| `failureThreshold` | `3` | 连续失败多少次进入降级；到阈值转熔断态并断开连接 |
| `recoverInterval` | `30s` | 退避重连的上限。没有单独的探活定时器：熔断后仍靠退避重连去试，间隔从最快点位周期按 2^n 增长，涨到这里封顶 |
| `labels` | `{}` | 驱动私有参数 |
| `points` | 必填 | 至少一个 |

`retries` 是「一个采集周期内的重试」，不是「无限重连」：次数用完后本轮按失败上报，
下一轮仍按 `interval`/退避节奏开始。重试前会先断开连接，避免超时后迟到的响应
被当成新请求的回复。**1c 起重试不再按错误类型区分**：Snet 的 `OperateResult` 只给
`Status`，驱动不再提供可靠的重试分类，网关若按质量码去猜「这个错要不要试」，猜错的
代价是把「抖动一下就好」的临时问题永久化。因此包括 `address_error` 在内的任何失败
都按 `retries` 重试、也都计入 `failureThreshold`；上限由 `retries` 与 `failureThreshold`
兜底（配错的点会连同临时故障一起在有限次后进入降级/熔断）。

`labels` 的键由驱动声明，虚拟设备用到的几个：

| 键 | 取值 | 说明 |
|---|---|---|
| `mode` | `sine` / `ramp` / `random` / `const` | 波形 |
| `periodSeconds` | 秒 | 周期 |
| `amplitude` / `baseline` | 数值 | 幅度与基线 |
| `fault` | `none` / `drop` / `timeout` / `bad` / `address` / `disconnect` | 故障注入类型 |
| `faultAt` | 第几次请求 | 只在这一次注入（缺省 `0` = 从不注入） |

故障类型与上层看到的效果（`virtual/*` 逐条钉住）：

| `fault` | 上层看到什么 | 归为 |
|---|---|---|
| `timeout` / `drop` | 读抛超时。两者在主站这一侧是同一件事——「没收到响应」 | 临时性失败 |
| `address` | 读抛地址错，点位质量 `address_error`；1c 起与其它失败一视同仁（按 `retries` 重试、计入熔断） | 地址错（`DataTypeError`） |
| `bad` | **不抛异常**：采样照常返回，质量为 `bad`、值为空、带 `injected bad value` | — |
| `disconnect` | 探活与读全部报连接错，且**持续**失败（不是抖一次） | 临时性，允许重连 |

`bad` 刻意不走异常：一批里只有一个点坏的时候，抛异常会让整批重试，好点跟着遭殃。
`faultAt` 只影响注入的那一次请求，前后两次请求都是正常的。

> 故障注入是刻意做到配置里的：验收「坏值怎么显示」「断连怎么恢复」不应该需要拔网线。

## 点位 `points[]`

| 字段 | 默认 | 说明 |
|---|---|---|
| `id` | 必填 | `^[a-z0-9][a-z0-9._-]{0,63}$`，设备内唯一 |
| `name` | — | 显示名 |
| `addressName` | 必填 | 协议私有的文本地址，见下。只校验非空，语法由驱动解释 |
| `dataType` | `uint16` | 见下 |
| `byteOrder` | 继承设备 | 32/64 位值的排列；`string`/`bytes` 是原样字节流，不参与重排 |
| `scale` / `offset` | `1` / `0` | 线性变换 `值 × scale + offset`；读写双向都用这组参数（写入时反算成原始值） |
| `deadband` | 不启用 | 死区阈值；含义由 `deadbandMode` 决定，`>= 0` |
| `deadbandMode` | `absolute` | `absolute` / `percent` / `rate`，见下 |
| `rangeMin` / `rangeMax` | — | 量程下限 / 上限；必须成对出现且 `rangeMin < rangeMax` |
| `interval` | 继承设备 | 点位自己的采集周期：空或 `0` 表示继承设备，非 0 时 `100ms..24h` |
| `unit` | — | 单位，原样带到北向 |
| `writable` | `true` | 只读点位在驱动层就被拒，不会发到线上 |
| `enabled` | `true` | |
| `length` | `0` | `string`/`bytes` 的字节长度（1..1024；CSV 列名 `byteLength`） |
| `count` | `0` | 数组元素个数：`0`/`1` 表示标量，`> 1` 表示定长数组，见下 |

### 点位周期

同一个 `device.interval` 不一定适合所有点位：流量、位置这类快变量要 100ms，
液位、温度这类慢变量 10s 就够。`interval` 允许点位覆盖设备周期：

```json
"points": [
  { "id": "flow",  "interval": "100ms", "addressName": "holding:10", "dataType": "float32" },
  { "id": "level", "interval": "10s",   "addressName": "holding:12", "dataType": "float32" }
]
```

- 每个点位按自己的有效周期读取，同一设备上的请求仍然**串行**：按周期分组后，
  每轮只读到期的组，到期的多组合并成一次往返；
- 设备仍然只有一个连接与一个采集循环，不存在「快慢两条链路互相抢串口」；
- 读窗口按组分别规划：快慢点位即使地址相邻也不会被合成一个请求，这是周期的代价；
- 某一组失败只把该组的点位标成坏质量，不会牵连还没到期的慢变量；
- 看门狗按设备内最慢的点位周期判断「采集停滞」，只挂慢变量的设备不会误报；
  阈值同时用墙钟与单调时钟校验，NTP 校时跳变不会造成假警（见
  [implementation-notes.md](implementation-notes.md) 的「两种时钟」）；
- 低于 `100ms` 属于「该用订阅型协议」的区间，校验会直接拒绝；
- CSV 导入用 `interval` 列，写法与 JSON 一致（`100ms` / `1s` / `2m`，纯数字按毫秒）。

### 死区

`deadband` 不是「有变化就报」，而是「变化超过阈值才报」。三种模式对应三种现场噪声：

| `deadbandMode` | 判定 | 适用 |
|---|---|---|
| `absolute`（默认） | `\|Δ\| > deadband` | 噪声幅度稳定，阈值就是工程量 |
| `percent` | `\|Δ\| > deadband% × (rangeMax - rangeMin)` | 同一套点表跨不同量程复用；要求量程，`deadband` 取 `(0, 100]` |
| `rate` | `\|Δ\| / Δt(秒) > deadband` | 抑制慢漂移、保留突跳；`deadband` 是「单位/秒」，必须 `> 0` |

- `Δ` 是**相邻两次采集**的差，不是「上次上报」的差；`Δt` 取两条样本的**单调采集时刻**
  （`Sample.MonoAt`），不是 `collectedAt`——墙钟会被 NTP 校时拨动，用它算速率会让一次前跳
  把 1 秒的尖峰压成 1 小时、把该报的变化吞掉，后跳则凭空造峰。只有在没有单调时刻的
  构造样本上（内部调用/自测）才回退到 `collectedAt`。
- 阈值相等不报（严格大于）。
- `Δt <= 0`（同一时刻的两条样本）时按「上报」处理——宁可多一条，也不把变化吞掉。
- 质量变化永远上报，即使数值没变；坏质量之间的反复跳变不重复上报。
- 百分比模式必须配量程，否则阈值无法解释；这些组合在启动前由配置校验拦下。

```json
{
  "id": "temperature",
  "dataType": "float32",
  "unit": "℃",
  "deadband": 2,
  "deadbandMode": "percent",
  "rangeMin": -20,
  "rangeMax": 120
}
```

上面这个点位在 -20..120 的量程上，变化超过 `2% × 140 = 2.8 ℃` 才上报。

### 地址 `addressName`

`addressName` 是**协议私有的文本地址**：配置模型和引擎只保证它非空，具体语法由拥有该协议的
驱动解释。这样加一个协议不必改动公共模型，各协议也能用自己最自然的寻址写法。已支持的形态：

```json
"addressName": "holding:100"                        // Modbus 寄存器：区名:偏移[.位号]
"addressName": "db1:0"                              // S7：区名:字节偏移[.位号]
"addressName": "db1:16"                             // Fetch/Write：同一套写法（字节偏移，DB 号 1..255）
"addressName": "symbol:ns=2;s=Demo.Temp"            // OPC UA：symbol: + NodeId 文本
"addressName": "symbol:plant/line1/temp#data.temp"  // MQTT：symbol: + 主题#字段路径
"addressName": "object:0:1:85:2:8"                  // BACnet：对象属性 + 数组索引 + 写优先级
"addressName": "object:1:2:85::8"                   // BACnet：不带数组索引、写优先级 8
"addressName": "D:100"                              // 三菱 MC 3E：软元件:编号[.位号]
"addressName": "Motor1.Temps[3]"                    // EtherNet/IP：符号标签（数组带 [n]）
"addressName": "N7:0"                               // EtherNet/IP：文件地址（SLC/PLC-5）
"addressName": "object:1:1:3"                       // EtherNet/IP：Class:Instance:Attribute
"addressName": "file:1:0"                           // 文件记录：file:文件号:记录号[:记录内偏移]
"addressName": "1:2"                                // IEC 104：ca:ioa（公共地址:信息对象地址）
```

`byteOrder` 仍在设备/点位级控制 32/64 位重排，与 `addressName` 的语法无关。旧配置里的结构化
`address` 对象（`{kind,area,offset,…}`）在加载时自动迁移成上述文本（见「旧配置迁移」）。
**配置层只校验 `addressName` 非空**，区名/偏移是否合法由驱动在解析、首读/首写时报错。

### 文件记录寻址

`file:...` 由 Modbus 主站（TCP/RTU/ASCII）消费，走 FC20 读文件记录与 FC21 写文件记录。
它按「文件号 + 记录号」组织数据——配方、参数块、事件缓冲这类按「记录」而非「连续寄存器」
组织的现场数据，用寄存器寻址表达不了。

- 文本形如 `file:<文件号>:<记录号>[:<记录内偏移>]`（如 `file:1:0`）。文件号、记录号映射到
  帧里 0..65535 的对应字段；「记录长度」由点位的寄存器数推出（`count` × 数据类型的寄存器
  宽度；`string`/`bytes` 用点位级 `length`，按字节计）。越界在驱动解析/编码阶段报错
  （配置层只校验非空，不看语法）。
- **Modbus 的文件记录没有「记录内偏移」语义。** 要移动位置，用记录号指向另一条记录，而不是
  文本第三段；第三段只对有此语义的驱动有意义，Modbus 上非 0 会在编码阶段被拒——否则读到的
  是「从记录头开始的一段」，值像是对的、位置却全错。
- FC21 允许只写记录的前一段：记录长度由设备固定，一次只更新前面几个寄存器是常态。写请求不能
  超过已有记录长度（首写时按本次写入定型），超出回非法地址。
- 文件点位不参与批量合并：非寄存器寻址按「一点一帧」处理。一条记录里的多个值要么用一个数组
  点位（`count`）一次读回，要么拆成多个点位各发一帧——前者往返更少。

```json
{ "id": "recipes", "addressName": "file:1:0", "dataType": "float32", "count": 3 }
```

这个点位读回的是一条 6 个寄存器（24 字节）的连续记录，`array` 里是 3 个 float。

> **CSV 导入不支持 file（以及 symbol / object）寻址。** 点表 CSV 的地址列只有寄存器寻址的
> 三种写法（`area:offset`、Modbus 参考号、分列）；`fileId`/`recordId`/`path`/`objectType`
> 没有对应的列。带这些列的 CSV 会在导入时被明确拒绝（提示改用 JSON 配置），而不是被当成
> 寄存器地址静默忽略。文件点位需要在 JSON 文档里配（`config/validate` → `config/apply`）。

### 寄存器寻址

Modbus 寄存器地址写成 `area:offset[.bit]`，`area` 取值：

| `area` | 读功能码 | 写功能码 | 说明 |
|---|---|---|---|
| `holding` | 03 | 06 / 16 | 保持寄存器 |
| `input` | 04 | — | 输入寄存器（只读） |
| `coil` | 01 | 05 / 15 | 线圈（按位） |
| `discrete` | 02 | — | 离散输入（按位，只读） |

- 位号用 `.n` 后缀（`holding:0.3` 取第 0 个寄存器第 3 位）；只在字区（`holding`/`input`）
  上有意义。
- 「窗口宽度」由数据类型与 `count` 推导；`string`/`bytes` 用点位级 `length`。没有单独的宽度
  字段——旧 `address.length` 迁移后不再出现。
- **Modbus 参考号只在点表 CSV 的地址列支持**（`40001` 等，1 基）；导入时转成 `area:offset`
  文本。`addressName` 本身只认 `area:offset` 写法。
- 偏移默认十进制；`0x` 前缀或 `h` 后缀表示十六进制（`holding:0x64`、`holding:64h` 都等于
  `holding:100`）。裸写 `1F` 这种不带前缀的十六进制会被拒绝——不能靠「看起来像」去猜进制。

#### S7 的区名与偏移

`protocol: "s7"` 的通道用同一套 `register` 结构，但 `area` 是 **S7 的区名**，
`offset` 是**字节**偏移而不是寄存器序号，上限 2 097 151（线上地址字段是 3 字节的位偏移，
再大就会在写帧时被截断成另一个地址，读到的却是「质量 good 的别的变量」）：

| `area` | 含义 | 可写 | 例子 |
|---|---|---|---|
| `db<N>` | 数据块 N（1..65535） | 是 | `db1` + `offset: 16` = `DB1.DBB16` |
| `i`（别名 `e`） | 输入区 | 否 | `i` + `offset: 2` |
| `q`（别名 `a`） | 输出区 | 是 | `q` + `offset: 0` |
| `m`（别名 `merker`） | 标志区 | 是 | `m` + `offset: 6` |
| `l` | 局部数据 | 视 CPU 而定 | |
| `p`（别名 `pe`） | 外设区 | 视 CPU 而定 | |
| `c` / `t` | 计数器 / 定时器 | 视 CPU 而定 | |

```json
{ "id": "temperature", "dataType": "float64",
  "addressName": "db1:0" }
{ "id": "running", "dataType": "bool",
  "addressName": "m:0.3" }
```

- **为什么是字节偏移**：S7 的地址本来就是 `DB1.DBW4` 这种「字节 + 位」，
  而 `DBW3` 这类奇数字节偏移在现场很常见。按寄存器组织地址会在每个奇地址上
  做二次换算，那正是把 Modbus 思维搬过来最容易错的地方。
- **`bit` 限 0..7**：S7 的一个字节只有 8 位。`addressName` 里写 `db1:0.8` 这类会被驱动解析拒绝。
- **`bool` 点位必须带位号**：整字节非零不等于「ON」，猜出来的值比读不出更危险。
- 数值类型没有宽度字段：窗口宽度由数据类型推导；`length` 只对 `string`/`bytes` 表示字节数。
- 读请求会按协商出的 PDU 自动切片（请求项 12 字节 + 响应项都计入预算）。
  单个点位本身就装不下时**只让那个点位失败**并说明 PDU 上限，不拖垮整窗。
- S7 只走寄存器式 `area:offset[.bit]`；符号/对象寻址在 S7 上未实现，配成那样会在运行期明确报错。

#### Fetch/Write 的区名与偏移

`protocol: "siemens-fetch-write"` 也用 `register` 结构，写法与 S7 **完全一致**，
`offset` 同样是**字节**偏移：

| `area` | 含义 | 可写 | 例子 |
|---|---|---|---|
| `db<N>` | 数据块 N（**1..255**） | 是 | `db1` + `offset: 16` = DB1 的字节 16 |
| `m`（别名 `mb`/`flag`/`marker`/`merker`） | 标志区 | 是 | `m` + `offset: 6` |
| `i`（别名 `ib`/`input`/`e`） | 输入过程映像 | 是（协议允许；PLC 侧通常会被下一次输入扫描覆盖） | `i` + `offset: 2` |
| `q`（别名 `qb`/`output`/`a`） | 输出过程映像 | 是 | `q` + `offset: 0` |

```json
{ "id": "temperature", "dataType": "float64", "addressName": "db1:0" }
{ "id": "running", "dataType": "bool", "addressName": "m:0.3" }
```

与 S7 的四点须知（都是协议本身的约束）：

- **DB 偏移是字节偏移**（与 `s7` 一致），驱动内部再 `÷2` 换成线上的 DW 字号。
  同一份点表在两个西门子协议之间迁移不必换算；若按 DW 字号写点表，`DB20:100`
  会变成字节 200，读到的值「质量 good 但位置全错」。
- **DB 的长度与偏移必须是偶数（非 bool）**：DB 区按**字**寻址，线上的长度字段是字数。
  奇数偏移/奇数长度在**组帧前**就报地址错，**不自动对齐**（补 0 凑偶会让接收侧多拿一个
  字节，是静默错值）。要碰单个字节请用 `.bit` 写 bool。
- **`bit` 限 0..7**，`bool` 点位必须带位号；DB 的位读的是**所在字**、M/I/Q 的位读的是**所在字节**。
  位写是**读-改-写，非原子**：同一字节上并发的位写会互相覆盖，临界场景请把整字节规划成一个点位。
- **`t` / `c`（定时器/计数器）明确拒绝**：它们的 ORG ID 未在西门子官方 16 字节头文档中定义，
  驱动不猜编码，配置期直接报地址错并说明原因。

**M/I/Q 写越界会让 PLC 直接断链**：官方明示，M/I/Q 的 WRITE 越过区边界时 PLC
不回错误码而是断掉 TCP。驱动在客户端侧先做范围校验；真的撞上时错误消息会点名这条，
避免现场把「点表写大了」当成「网络不稳」。

#### Modbus 厂商 `profile`

四家 PLC（台达 / 汇川 / 信捷 / 麦格米特）的现场点表写的是软元件名（`D100`、`M100`、
`X10`、`T0`、`MW100`），但线上一份 Modbus 报文与 `area:offset` 写法完全一致，只是「名字 →
区域 + 偏移」的换算表不同。把这张表做成设备标签 `profile`，`addressName` 就能直接写软元件名：

```json
{
  "id": "dev-plc",
  "channelId": "ch-plc",
  "labels": { "profile": "delta-dvp" },
  "points": [
    { "id": "d100", "addressName": "D100", "dataType": "uint16" },
    { "id": "x10",  "addressName": "X10",  "dataType": "bool" },
    { "id": "t0c",  "addressName": "T0",   "dataType": "bool" }
  ]
}
```

- **缺省（不配 `profile`）走既有 `area:offset` 文法**，行为逐字节不变。profile 只在本驱动内部把
  软元件名归一化成 `area:offset[.bit]` 再组帧，**帧层 / 功能码 / 窗口合并一行不改**。
- 八个档位：`delta-dvp`、`delta-as300`、`xinje-xc`、`xinje-xd`（XD/XL 共用）、
  `inovance-h3u`、`inovance-h5u`、`inovance-am`、`megmeet-mc`。未知值在**设备创建时**报错并列出
  合法集合（拼错一个字母不会静默读错区）。
- 每家的软元件表、进制（`X`/`Y` 八进制）、基址、分段、位/字分叉见
  `docs/superpowers/specs/2026-12-14-modbus-vendor-profiles-design.md` §3.3（逐字节对照厂商手册）。
- **位/字按 `DataType` 分叉**：同名 `T0` 的 `bool` 走触点（FC1/FC2），数值走当前值（FC3/FC4）。
- **未确认区一律拒绝**：麦格米特的 `X`/`Y`/`SM`/`S`/`T`/`C`/`Z`/`SD`、信捷 XD 的
  `TD`/`CD`/`HD`/`SD`/`ID`/`QD`/`FD`、汇川 H5U 的 `M`/`SM`/`TB`/`TW`/`CB`/`CW`、汇川 AM 的
  `SM`/`SD`、信捷 XC 的 `F`/`E`——拒绝消息会列出该 profile 的支持集合，现场可 5 分钟改对。
- **字内位（`D100.3`）只读**：Modbus 没有「位写保持寄存器」功能码，写会在编码阶段被拒绝。
- **逐点站号覆盖（`s=2;D100`）与 `data=`/`len=`/`bcd=` 等地址段不支持**，出现即报错（站号是设备级
  `unitId`；逐点覆盖会破坏「一设备一会话」模型）。

#### 三菱 MC 3E 的软元件名

`protocol: "mitsubishi-mc-3e"` 同样用 `area:offset[.bit]` 的文本形状，但 `area` 是**三菱的
软元件名**（`D`/`W`/`M`/`X`…），`offset` 是该软元件的编号。软元件表、字/位规则、位号范围
（0..15）与 `.bit` 读-改-写语义见前文「三菱 MC 3E 通道」；字软元件的 `bool` 点位必须带
`.bit`，位软元件只能按 `bool` 读，两者配错都在组帧前报 `address_error`。
`protocol: "mitsubishi-mc-4e"` 的 `area` 表与形状跟 3E **完全一样**（同一张三菱 25 项表），
只是帧层换成 iQ-R 4E、单帧上限 960 字 / 7168 位，见前文「三菱 MC 4E 通道」。
`protocol: "mitsubishi-a1e"` 的形状完全相同，只是 `area` 取 A 系列世代的表
（字 `D`/`W`/`R`/`TN`/`CN`，位 `X`/`Y`/`M`/`L`/`S`/`F`/`B`/`TS`/`TC`/`CS`/`CC`），
单帧上限 256 点，见前文「三菱 A 兼容 1E 通道」；`mitsubishi-a1e-ascii` 是同一代帧的 ASCII
形态，软元件表与地址形状完全一样，只有线上表示不同。`protocol: "mitsubishi-1c"` 也复用同一
`area:offset[.bit]` 形状，但编号基数按软元件分流（`X/Y/B/W` 十六进制，其余十进制），
软元件表、串口参数与单帧上限见前文「三菱计算机链接 1C 通道」。
`protocol: "inovance-computer-link"` 是同一套 1C 帧的另一张表：`X/Y` 是**八进制**（其余十进制）、
位 `T`/`C` 与字 `TN`/`CN` 分开、站号 `00`–`0F`、`pcNo` 固定 `FF`、缺省格式 4，见前文
「汇川计算机链接通道」。

#### OPC UA 的 NodeId

`protocol: "opcua"` 的通道只能用**符号寻址**：`addressName` 写成 `symbol:` 前缀加 NodeId 文本。
寄存器式 `area:offset` 在 UA 上没有对应物，配了也读不到东西。

```json
{ "id": "temperature", "dataType": "float64",
  "addressName": "symbol:ns=2;s=Demo.Temp" }
{ "id": "alarm_count", "dataType": "uint16",
  "addressName": "symbol:ns=2;i=85" }
{ "id": "level", "dataType": "float32",
  "addressName": "symbol:Demo.Level" }
```

支持的形式（`symbol:` 之后的部分就是 NodeId 文本）：

| 写法 | 含义 |
|---|---|
| `ns=2;s=Demo.Temp` | 命名空间 2 的字符串标识符 |
| `ns=2;i=85` | 命名空间 2 的数字标识符 |
| `ns=2;g=<guid>` / `ns=2;b=<base64>` | GUID / ByteString 标识符 |
| `i=85`、`s=Demo.Temp` | 省略 `ns=`，命名空间取 0 |
| `Demo.Temp` | 纯文本按字符串标识符处理，命名空间取 0 |

- **为什么用文本**：这串文本是 UA 规范的一部分，也是运维在客户端软件里看到的原样。
- **`nsu=` / `svr=` 显式拒绝**：它们依赖服务端的命名空间表，而「表里第几项」
  在不同服务端之间会变。要求写死数字索引，配置里看到的就是抓包里看到的。
- **`dataType` 必须与服务端一致**：读回的值装不下声明的类型（例如服务端给 `70000`、
  点位声明 `uint16`）会被判为 `address_error`，而不是静默截断成 4464；
  数组点位的元素个数不符同理。写入时的类型转换只做「不需要丢精度」的那部分：
  `3` → `3.0` 可以，`3.7` → `3` 不行。
- **数组点位**（`count > 1`）要求服务端返回同长度的数组；`string`/`bytes`/`datetime`
  不支持数组，配了会在读的时候明确报错。

#### MQTT 的主题与取值

`protocol: "mqtt"` 的设备只能用**符号寻址**：`addressName` 写成 `symbol:` 前缀加主题过滤器，
主题里用 `#`/`+` 做通配，字段路径接在 `#` 后面。`#` 只在后面还有内容时才当「主题#字段」的
分隔，主题结尾的 `#`（多级通配）原样保留。

```json
{ "id": "temp", "dataType": "float64",
  "addressName": "symbol:plant/line1/temp" }
{ "id": "temp_override", "dataType": "float64",
  "addressName": "symbol:plant/+/temp#data.temp" }
{ "id": "raw", "dataType": "float64",
  "addressName": "symbol:plant/line1/raw#." }
```

| 载荷 | 字段 | 结果 |
|---|---|---|
| `{"value":21.5}` | `value`（默认） | `21.5` |
| `{"data":{"temp":3}}` | `data.temp` | `3` |
| `21.5` | `.` | `21.5`（整个载荷就是值） |
| `{"value":{"type":"float64","num":21.5}}` | `value` | `21.5`（北向值信封自动解包） |
| `not json` | 任意 | `bad`：发布方或 Broker 的问题，重连/重试有意义 |
| `{"other":1}` | `value` | `address_error`：点表与发布方的契约问题，不触发链路重试 |

- **同一主题可以拆成多个点位**：例如 `{"temp":1,"hum":2}` 用 `symbol:plant/l1#temp` 与
  `symbol:plant/l1#hum` 两个点位，驱动只订阅一次主题，收到一条报文时分发给两个点位。
- **类型以本地点表为准**：信封里的 `type` 只用于取值，最终按点位声明的 `dataType`
  转换；装不下（例如 `"abc"` 转 `float64`）落 `address_error`，不静默截断。
- **数组**：`count > 1` 时要求载荷里是等长 JSON 数组，元素类型与点位一致。
- **质量语义**：从未收到报文、或超过 `staleAfterSeconds` 没有新报文 → `Exception`
  折成线上 `bad`（6 态里没有独立的 `stale`）；值保留最后一条读数，便于界面显示，
  原因写在样本的 `message`。连续多轮坏值会计入设备熔断——一台「连着但永远没数据」
  的设备应当进入降级，而不是看起来正常。
- **只读**：MQTT 驱动只做南向订阅，不支持写点位。需要下行控制时，应发布到设备的
  命令主题，而不是指望驱动写点位。

### 数据类型

自建 Snet 体系后，`dataType` 采用 Snet 的 40 值集合（标量 23 + 数组 17）。常用标量：

| 线名 | Snet 值 | 说明 |
|---|---|---|
| `bool` | `Bool` | 按位寻址，占 1 位 |
| `byte` | `Byte` | 单字节无符号 |
| `int16` / `short` | `Int16` / `Short` | 别名：读写相同、枚举不等 |
| `uint16` / `ushort` | `UInt16` / `Ushort` | 别名同上；`uint16` 是默认类型 |
| `int32` / `int` | `Int32` / `Int` | 别名同上 |
| `uint32` / `uint` | `UInt32` / `Uint` | 别名同上 |
| `int64` / `long` | `Int64` / `Long` | 别名同上 |
| `uint64` / `ulong` | `UInt64` / `Ulong` | 别名同上 |
| `float32` / `float` | `Float` | 别名同上；线名沿用历史的 `float32` |
| `float64` / `double` | `Double` | 别名同上；线名沿用历史的 `float64` |
| `single` | `Single` | `Float` 的别名，但**不合并**（见下） |
| `string` | `String` | 需配 `length`，按 ASCII 原样收发 |
| `bytes` | `ByteArray` | 需配 `length`；线名沿用历史的 `bytes`，不是 `bytearray` |
| `datetime` / `date` / `time` | `DateTime` / `Date` / `Time` | 线上是 int64 Unix 毫秒 |
| `char` | `Char` | 单 UTF-16 码元 |

数组类型用「元素名 + `array`」书写：`boolarray`、`uint16array`、`floatarray`、
`singlearray`、`int32array`……共 16 种（布尔到无符号 64 位各一组，含别名）。数组点位仍需
`count` 表达元素个数，`dataType` 只决定元素类型与宽度。

**别名不合并**：Snet 里 `Float` 与 `Single`、`Int16` 与 `Short` 等六组是**不同的枚举值**，
读写行为相同但不相等。网关两边都认，且解码后保留声明的那一边（写回设备的类型字段一致）。
不要因为「看起来等价」就把点位声明的 `single` 改成 `float`——数值一样，契约不一样。

**BCD 已退出**：`bcd16`/`bcd32` 不再支持（Snet 无 BCD 类型）。读旧历史/旧配置时，
这两个名字分别折成 `uint16`/`uint32`（历史样本存的是已解码的整数），不会让一段查询失败；
但新配置写它们没有意义，请改用整数类型 + 设备侧换算。

写法和北向值里的 `type` 完全一样（小写）。旧版本配置文件里的 `uInt16` 之类的拼写、
以及旧线名 `float32`/`float64`/`bytes` 都能读入；未知名字会直接报错，不会静默降级成 `uint16`。

`datetime` 固定占 4 个寄存器，线上编码是有符号 64 位 Unix 毫秒（UTC），字节序同样受
`byteOrder` 影响；北向值用 ISO-8601 UTC 文本（`2026-11-05T12:47:46.123Z`）表示，
消费方不必猜时区或单位。写入非法时间会直接报错，不会退化成 1970-01-01。

### 数组点位

`count` 表达「这个点位是几个同类型元素」，与 `dataType` 正交：

```json
{ "id": "profile", "count": 4, "dataType": "float32",
  "addressName": "holding:100", "name": "四段曲线" }
```

- 用**元素个数**而不是「占用寄存器数」：后者随类型变化（`uint16` 是 1 个寄存器、
  `float64` 是 4 个），写点表的人得自己乘一遍，乘错就整段读偏。
  实际窗口由类型推导：上面这个点位占 `4 × 2 = 8` 个寄存器。
- 只有**定宽数值类型**能成数组。`bool` 按位寻址、
  `string`/`bytes` 靠 `length`、`datetime`/`date`/`time` 的线上值不是数字，`count > 1` 会被校验拒绝。
- 单个点位最多 125 个寄存器（Modbus 单次读的硬限制），超了必须拆成多个点位。
- 编解码**逐元素**套 `byteOrder`，不做整段反转：`cdab` 的 2 元素 `float32`
  是「每个元素各自字交换」，不是把 4 个字整体反转。
- 死区按「逐元素比、取最大变化」判定：任一元素越过阈值即上报。
  取最大而不是平均，是为了不让「一个通道跳变、其余不变」被平均掉。
- `scale`/`offset` 同样逐元素应用。
- CSV 导入用 `count` 列，写法与 JSON 一致。

### 字节序

32/64 位值跨多个 16 位寄存器时，现场有四种常见排列：

| 值 | 寄存器里看到的顺序 |
|---|---|
| `abcd` | 高字在前，字内高字节在前（Modbus 标准） |
| `cdab` | 字交换 |
| `badc` | 字节交换 |
| `dcba` | 完全反转 |

字序只在「多个 16 位寄存器拼成一个 32/64 位数值」时才有意义。`string`、`bytes` 是
**原样字节流**，任何字序下都按字节顺序读写：设备级 `byteOrder` 常常只是为某个
`float32` 设成 `cdab`，如果连字符串也跟着重排，该设备上所有文本点位都会逐字符错位
（`ABCD` 读成 `CDAB`）——读回来仍然「像是有值」，比直接报错更难发现；写方向的
错位字节还会真的下发给设备。因此重排只对 32/64 位数值类型生效。

## 北向 `northbound`

### `rest`

| 字段 | 默认 | 说明 |
|---|---|---|
| `enabled` | `true` | |
| `listen` | `0.0.0.0:8080` | `host:port`，端口 1..65535 |
| `token` | 空 | 静态 API Token（给运维脚本用，全权限、不过期）；只能是凭据引用，见 [凭据](#凭据)。为空只表示「不提供静态令牌」——本地账号始终必需，不存在匿名访问 |
| `staticRoot` | 空 | 前端静态目录；为空时用宿主目录下的 `wwwroot` |
| `tls` | `{ "enabled": false }` | 内置 HTTPS，见 [`rest.tls`](#resttls) |

### `mqtt`

| 字段 | 默认 | 说明 |
|---|---|---|
| `enabled` | `false` | |
| `host` / `port` | `127.0.0.1` / `1883` | |
| `username` / `password` | 空 | 设了密码就必须有用户名 |
| `clientId` | `uic-gateway` | |
| `topic` | `uic/{site}/{device}/{point}/value` | 必须含 `{device}` 与 `{point}` |
| `qos` | `1` | 只支持 0 与 1（QoS2 不实现） |
| `retain` | `false` | |
| `keepAliveSeconds` | `30` | 5..600 |
| `reconnectDelayMs` | `2000` | 重连退避 |
| `publishedSnapshotOnStart` | `true` | 连上 Broker（含重连）时回放一次已知 `$state`；`false` 只补发 `$birth`，状态等下一次采集 |
| `commands` | `false` | 打开下行命令通道（订阅 `commandTopic`） |
| `commandTopic` | `{prefix}/{site}/$command` | 不能含 `{device}` / `{point}` |
| `commandResultTopic` | `{prefix}/{site}/$command/result` | 必须与 `commandTopic` 不同 |
| `tls` | `{ "enabled": false }` | 客户端 TLS，见 [`mqtt.tls`](#mqtttls) |

主题模板必须含 `{device}` 与 `{point}`，且以 `topicPrefix` 开头或含 `{site}` ——
否则同一套主题可能把两个站点的数据混在一起。

> 数据通道主题的这两条「占位符 + 前缀」规则与命令通道的「逐站点」规则，此前只写在文档里、零断言：
> 主题模板缺 `{device}`/`{point}` 会让不同设备的点位渲染到同一条主题上、订阅互相串数据；
> 命令主题带 `{device}`/`{point}` 会让每条设备订阅到同一条命令流、把别的设备的命令也执行了。
> 现已由 `config/rejects_twenty_invalid_shapes` 逐条钉住（数据通道主题缺 `{point}`、既不在前缀又无 `{site}`、
> 命令主题带 `{device}`、命令结果主题与命令主题相同、密码没用户名，五条各做扰动各自独立 FAIL）。

`publishedSnapshotOnStart` 只控制**已知状态的回放**，不控制 `$birth`：Broker 重启会清空
retained，`$birth`（网关在线标记）每次连上都必须补发。点位多的站点，重连时一次性回放全部
`$state` 会在 Broker 上形成一波突发；关掉回放后，订阅者应自己拉一次快照
（`GET /api/v1/points`）或等下一次采集。字段名里的 `OnStart` 属历史命名，实际每次重连都生效。

### `rest.tls`

| 字段 | 默认 | 说明 |
|---|---|---|
| `enabled` | `false` | 打开后 Kestrel 按 HTTPS 监听；端口仍取 `rest.listen` |
| `certificateFile` | 空 | **必填**。PFX/P12，或含证书（与可选私钥）的 PEM |
| `certificatePassword` | 空 | PFX 口令；只能是凭据引用，见 [凭据](#凭据) |
| `keyFile` | 空 | PEM 私钥文件；证书自带私钥（PFX、或证书与私钥在同一个 PEM）时留空 |

- 路径是**文件路径**，不是凭据：写成 `${env:...}` / `enc:v1:` 会被校验拒绝。
  相对路径按 `storage.dataDir` 解析，与账号、审计、outbox 的基准一致；
- 证书在启动时装载，读不出来按「配置非法」退出（退出码 2），不会带着明文端口继续跑；
- 证书与监听地址的变更需要**重启**：它们属于 Kestrel 的启动参数，`config/apply` 只会
  在日志里明确告警「REST 的 TLS 设置没有生效」；
- 只做服务端证书，不做 mTLS（不校验客户端证书）。需要双向认证时在前置代理上做。

```json
{
  "rest": {
    "enabled": true,
    "listen": "0.0.0.0:8443",
    "tls": {
      "enabled": true,
      "certificateFile": "security/gateway.pfx",
      "certificatePassword": "${env:UIC_TLS_PFX_PASSWORD}"
    }
  }
}
```

### `mqtt.tls`

| 字段 | 默认 | 说明 |
|---|---|---|
| `enabled` | `false` | 打开后整条连接走 TLS（通常接 Broker 的 8883） |
| `caFile` | 空 | 自定义信任根（PEM）；为空时用系统信任库。自签 Broker 必须在这里给出 CA |
| `insecureSkipVerify` | `false` | 跳过证书链与主机名校验；**只能联调**，且要求 `enabled: true` |

- 校验服务端证书链与主机名；`caFile` 通过自定义信任根（`CustomRootTrust`）参与链构建，
  不会因为「用了自签证书」就顺手关掉主机名校验；
- `caFile` 指向空文件等于「显式不配 CA」（用系统信任库）；文件非空却一张证书都解析不出来
  按配置错误拒绝——`ImportFromPemFile` 对非 PEM 内容不报错、只导入 0 张证书，
  放任下去就是静默退回系统信任库，报错被推到握手时的「证书链不受信任」；
- CA 读不出来时 `config/apply` 在**任何副作用之前**失败（不会先摘掉旧连接、提交新版本再报错）；
- `insecureSkipVerify: true` 启动时在日志里明确告警一次：流量加密了，但对端没有被认证；
- CA 与开关的变更在 `config/apply` 时重建客户端并重连后生效（不需要重启进程）；
- 只做服务端认证，不做客户端证书；MQTT 命令这一版没有用户身份，TLS 只保护链路。

## 凭据

凭据字段有三个：`northbound.rest.token`、`northbound.mqtt.password` 与
`northbound.rest.tls.certificatePassword`。配置文件里**不允许出现明文**：
启动、`uic check`、`config/validate` 与 `config/apply` 都会拒绝，并指出具体字段路径。

证书文件与 CA 文件**不是**凭据，它们是文件路径：不要写成 `${env:...}`，否则校验会
以「must be a file path」拒绝。路径可以相对 `storage.dataDir`。

### 三种写法

| 写法 | 例 | 取值来源 | 适用 |
|---|---|---|---|
| 环境变量 | `${env:UIC_REST_TOKEN}` | 进程环境 | compose / systemd `EnvironmentFile` / K8s `env` |
| 文件 | `${file:/run/secrets/rest_token}` | 文件内容（去掉行尾换行） | Docker secret、K8s `secret` 挂载 |
| 密文 | `enc:v1:AQID...` | AES-256-GCM，密钥见下 | 配置要能整体拷走、但不想让凭据以明文躺在文件里 |

```bash
export UIC_REST_TOKEN='...'          # 方式一
uic check --config gateway.json      # 会打印每项引用的来源，确认都解析得出来

uic secret keygen --out /etc/uic/secret.key   # 方式三：32 字节密钥，尽力设为 0600
export UIC_SECRET_KEY_FILE=/etc/uic/secret.key
printf '%s' '...' | uic secret seal  # 输出 enc:v1:...，把它填进配置
```

`uic secret keygen` 不带 `--out` 时打印到 stdout，便于
`uic secret keygen > key.b64`。密钥也可以直接放在 `UIC_SECRET_KEY` 里
（base64 或 hex，32 字节）。文件系统不记录权限位时（exFAT、部分 NTFS/FUSE
挂载）keygen 会明确告警，而不是假装设成了 0600。

### 解析失败必须硬失败

环境变量拼错、密钥文件没挂上、密文被改动，都直接失败并说明原因。
**不要**退回空串：空的静态令牌并不会关闭鉴权（账号始终必需），它只会让依赖静态令牌的
运维脚本在第一次请求时收到 401——那是最坏的一种「看起来正常」。

### 明文只在内存里

落盘的配置版本、`config/diff`、`config/export`、诊断包与 `GET /api/v1/config`
里只有引用（读接口统一显示 `***`）；解析出的明文只存在进程内存中，`GET /api/v1/config`
返回的 `***` 在提交时会被还原成原来的引用，而不是明文。

「凭据」是一份**唯一清单**（`RedactedSecrets` 里的 `token` / `password` / `secret` /
`certificatePassword`），读侧脱敏与写侧还原共用它。不要按「key 名里有没有 `password`」
去猜：PFX 口令的 key 是组合词 `certificatePassword`，按字面匹配会两侧同时漏掉——
明文既被读出去、又被原样写回来，全程没有一处报错。新增凭据字段时两处一起改，
`contract/every_credential_field_is_redacted` 会盯着读侧。

旧配置里的明文令牌仍能被**读**（为了迁移），但任何一条生效路径都会拒绝它。
迁移方式：改成 `${env:...}` / `${file:...}`，或用 `uic secret seal` 加密。

命令主题与结果主题同样以 `topicPrefix` 开头或含 `{site}`。`commands` 默认关闭：
这一版 MQTT 命令没有用户身份（TLS 只保护链路，不认证发布者），开启前请确认
Broker 侧已经做了网络隔离或 ACL。即便打开，`config.rollback` 与 `outbox.drop`
也会被拒绝，只能走 REST。
契约见 [northbound-api.md](northbound-api.md#下行命令可选)。

### `opcUa`

| 字段 | 默认 | 说明 |
|---|---|---|
| `enabled` | `false` | |
| `endpoint` | `opc.tcp://0.0.0.0:4840` | 必须以 `opc.tcp://` 开头 |
| `applicationName` | `UIC Gateway` | |
| `namespaceUri` | `urn:uic:gateway` | 地址空间命名空间 |
| `namespaceIndex` | `2` | 期望值，实际以服务端分配为准 |
| `allowAnonymousRead` | `true` | 本版本必须为 `true` |
| `allowAnonymousWrite` | `false` | 默认只读 |
| `securityPolicy` | `None` | 本版本只支持 `None` |

> 这两条不是「暂时没做」，而是**显式的能力边界**：配成签名/加密或关闭匿名读会在校验阶段被拒绝，
> 而不是等到客户端握手失败。证书生命周期是独立的运维负担，不该被悄悄降级成明文。
> 证据：`config/rejects_twenty_invalid_shapes`（非 None 策略、`allowAnonymousRead=false` 各一条）、
> `opcua/server_options_are_anonymous_and_none_only`、`opcua/server_endpoint_advertises_only_none_and_anonymous`。

## `storage`

| 字段 | 默认 | 说明 |
|---|---|---|
| `dataDir` | `./data` | 配置版本、队列、证书都在它下面 |
| `journal` | `false` | 额外的本地 NDJSON 兜底通道，同时作为 `/api/v1/history` 的数据源 |
| `outboxMaxRecords` | `100000` | 队列条数上限 |
| `outboxMaxBytes` | `268435456` | 队列字节上限（256 MiB） |
| `outboxTtl` | `24h` | 超过这个时长的记录直接丢弃 |
| `outboxBatchSize` | `64` | 一次投递的最大条数 |
| `outboxFlushInterval` | `1s` | 后台冲刷间隔 |
| `minFreeBytes` | `0` | 数据目录剩余空间低于该值进入降级；`0` = 不检查 |
| `resumeFreeBytes` | `0` | 恢复到该值以上才解除降级；`0` = 取 `minFreeBytes` 的两倍 |
| `maxMemoryBytes` | `0` | 进程工作集超过该值进入降级；`0` = 不检查 |
| `resourceCheckInterval` | `10s` | 资源水位检查间隔，`1s .. 1h` |
| `audit.enabled` | `true` | 审计落盘开关。默认开启：审计是「谁改了什么」的唯一答案，默认关闭等于没有 |
| `audit.maxBytes` | `8388608` | 单个审计文件的上限（≥1024）；写满后开新文件 |
| `audit.retain` | `6` | 最多保留几份（含当前文件），范围 `1..1000` |
| `audit.directory` | `audit` | 相对 `dataDir` 的子目录；也接受绝对路径 |

超限时丢最旧的：`/api/v1/health` 的 `outbox.droppedLastHour` 是最近一小时的丢弃数，
滑出窗口就归零。累计值不进健康接口——只增不减的数无法回答「现在还在丢吗」。

### 审计

审计与文件日志是两件事：日志会按级别过滤、会轮转、会丢；审计是事后追责的落盘记录，
默认开启且每条写入后立即 flush。文件按天与按大小切分（一天内写满就换新文件），
按 `retain` 只保留最近几份，最旧的文件先删——保留策略只删旧文件，绝不会删正在写的那个。

```json
{
  "storage": {
    "dataDir": "/var/lib/uic",
    "audit": {
      "enabled": true,
      "maxBytes": 8388608,
      "retain": 6,
      "directory": "audit"
    }
  }
}
```

- 目录随 `dataDir` 走，相对路径按 `dataDir` 解析；`enabled: false` 时只保留内存里的序号，
  不写盘、不创建目录，已有文件不会被删除。
- 配置可以热更新：改目录 / 上限 / 开关后立即生效，不必重启进程。改动审计设置的那一次
  `config.apply` 本身会记在新的目录里。
- 写失败（磁盘满、权限错）只告警一次并把指标 `uic_audit_write_failures` 置为非零，
  业务继续：用观测问题制造一次写入失败或配置回滚失败，代价更大。指标导出这一端到端链路由
  `contract/audit_write_failures_metric_reports_degradation` 钉住（审计目录指向普通文件 →
  `CreateDirectory` 失败 → 写入仍 200，指标 `uic_audit_write_failures >= 1`）。
- 查询与导出见 [northbound-api.md](northbound-api.md#审计)。

### 资源水位降级

磁盘与内存的水位都必须显式配置：1 GB 的盒子和机房虚拟机对「多少算少」的答案不同，
给一个默认值只会在某类现场变成误报。进入降级后：

- **磁盘低于 `minFreeBytes`**：文件日志立即停写（`Suspend`），journal 通道摘掉，
  新样本不再往历史里追加；已排队的记录不删除，恢复后继续投递。区域空间留给 Outbox 落盘。
  `/api/v1/health` 的 `status` 转 `degraded`，`problems` 里出现 `device: "$resources"`，
  并记 `uic_resource_pressure_total{kind="disk"}`。
- **工作集超过 `maxMemoryBytes`**：只把健康状态转 `degraded` 并告警，不主动释放内存
  （强停采集或清缓存会让数据缺口比内存压力更糟）。

恢复到 `resumeFreeBytes`（内存为上限的 90%）以上自动解除：文件日志重新打开，
journal 重新挂载。进入线与恢复线之间的回差是刻意的——单阈值会在边界反复停/开，
产生的日志比要防的问题还多。

```json
{
  "storage": {
    "dataDir": "/var/lib/uic",
    "minFreeBytes": 268435456,
    "resumeFreeBytes": 536870912,
    "maxMemoryBytes": 134217728,
    "resourceCheckInterval": "10s"
  }
}
```

阈值支持热更新：改完配置立即按新线判定一次，不必重启进程。

## `logging`

控制台与 `/api/v1/logs` 的环形缓冲始终开启；这里只决定**要不要额外写文件**。

| 字段 | 默认 | 说明 |
|---|---|---|
| `file.enabled` | `false` | 默认关闭：边缘设备磁盘小，未显式配置时不应悄悄落盘 |
| `file.directory` | `logs` | 相对 `storage.dataDir`；绝对路径原样使用 |
| `file.fileName` | `uic.log` | 当前活动文件名，必须是纯文件名（不能带路径） |
| `file.maxBytes` | `10485760` | 单文件上限，4 KiB .. 1 GiB |
| `file.retain` | `5` | 保留的归档份数（不含当前文件），1..100 |
| `file.minimumLevel` | — | `trace` / `debug` / `information` / `warning` / `error` / `critical`；为空则沿用全局级别 |

格式是一行一个 JSON 对象，异常堆栈被转义进同一个字段，不会把一条日志拆成多行：

```json
{"ts":"2026-11-06T02:31:12.482+00:00","level":"Information","category":"uic.device.meter-1","msg":"collection recovered","device":"meter-1"}
{"ts":"2026-11-06T02:31:13.004+00:00","level":"Error","category":"uic.device.meter-1","msg":"read failed","device":"meter-1","exception":"System.TimeoutException: ..."}
```

轮转只在新行会超过 `maxBytes` 时发生：当前文件改名为 `uic-20261106-023112-482.log`，
再按修改时间删掉超出 `retain` 的旧归档；当前文件永不参与裁剪。日志目录里因此
最多有 `retain + 1` 个文件。逐行 flush，便于 `tail -f`；写失败只在 stderr 提醒一次，
不会因为磁盘满把采集进程拖垮。

`logging` 支持热更新：应用新配置后立即切换目录/上限/开关，不需要重启进程。
目录切换只影响之后写入的行，旧目录里的文件原样保留。

## 时长写法

`"500ms"`、`"2s"`、`"5m"`、`"1h"`、`"1d"`，也接受：

- 纯数字 —— 按毫秒（`250` 等于 `250ms`），旧配置与手写脚本都这么写；
- `TimeSpan` 标准写法 —— `"01:00:00"`，从别处拷来的值能直接读。

写错单位会直接报错，不会静默当成毫秒：把「3 秒」读成 3 毫秒是采集侧最难发现的错误之一。

## 版本管理

数据目录结构：

```
data/
  security/
    users.json                  # 本地账号（PBKDF2 派生值，无机密文）
    initial-admin-password.txt  # 仅首次启动生成；admin 改密成功后自动删除
  config/
    current              # 当前版本 id（内容寻址，形如 v6d22485a2e6d）
    versions/
      v6d22485a2e6d.json
      v6d22485a2e6d.meta.json   # 创建时间、注释、大小
  templates/
    modbus-meter.json    # 设备模板，与配置版本分开
  diagnostics/
    uic-diagnostics-20261105-091402.zip
  logs/
    uic.log                     # 当前 JSON 行日志（logging.file.enabled=true 时）
    uic-20261105-091402-118.log # 轮转归档，最多 retain 份
  outbox/
    <sink>/records.ndjson
    <sink>/ack
```

模板单独存放是有意的：模板是「怎么生成设备」的规则，配置是「现在有哪些设备」的事实。
混在一起会让回滚把模板也带回去，也会让「改一个默认值」变成「现场 50 台设备一起变」。

`security/` 同样独立于配置版本：账号是运行期状态，回滚配置不应把口令也一起回滚。

- **内容寻址**：`id = "v" + sha256(canonical json)[..12]`，同样的内容永远得到同一个 id；
- **只增不改**：提交新版本不会动历史；回滚是把旧内容作为一次新提交，因此也能再回滚；
- **启动优先级**：`current` 指针 > `--config` 指定的文件 > 内置兜底配置。
  运维回滚过之后重启，不会把旧文件重新捡回来；
- **热更新**：按设备粒度 diff，只重启受影响的设备，其余采集不中断。
  应用是原子的：动任何设备之前先把「设备 → 通道 → 驱动」全量解析一遍，
  驱动没注册就整份拒绝（`422 config.invalid` + `channels[x].protocol`），
  不会留下「旧设备已拆、新的建不出、配置还没换」的半应用状态；
  凭据与 MQTT 自签 CA 也在同一阶段解析，读不出来同样不产生任何副作用。
  新版本写不下盘（磁盘满、只读挂载）时，设备会被退回上一份配置再报错，
  「apply 失败 = 什么都没变」这条契约对磁盘故障同样成立。

改配置有三条等效入口：直接编辑文件后启动/`config/apply`、控制台的配置页（编辑 JSON）、
控制台设备页的「新建设备」。三者最后都落到同一个提交函数上（解析 → 校验 → 内容寻址 →
按设备 diff 重启），因此版本号、回滚与 `/config/versions` 历史完全一致；设备页只是把
「追加一条通道 + 一台设备 + 首个点位」这一小段拼装做成了表单。

### 账号与初始口令

首次启动（`data/security/users.json` 不存在）时会：

1. 创建 `admin`（角色 `admin`），口令是 16 位随机串；
2. 把口令写进 `data/security/initial-admin-password.txt`（尝试 `0600`，文件系统不支持
   Unix 权限位时启动日志会告警）；
3. 给 `admin` 打上「必须改密」标记：改密之前除 `auth/me`、`auth/password`、`auth/logout`
   之外的请求都返回 `403 auth.password_change_required`；
4. 改密成功后删除初始口令文件——它继续留在磁盘上等于口令从未改过。

会话 Token 只保存在进程内存（12 小时），进程重启即失效；账号与口令派生值落盘，
口令本身从不落盘。账号库损坏时启动直接失败，不会悄悄重建覆盖现场账号。

忘记管理员口令时，在网关本机执行：

```bash
uic user list                          # 列出账号、角色、启用状态、最近登录
uic user reset-password --user admin   # 重置为一次性口令，口令走 stdout，提示走 stderr
```

重置后的口令同样带强制改密标记；`uic user reset-password` 与 REST 的管理员重置走同一份
存储与派生实现，不会出现「命令行能登录、REST 不认」的分叉。

## 旧配置迁移

加载与导入都会先过一遍迁移链（`ConfigMigrations`）：

| 旧写法 | 新写法 |
|---|---|
| `server.listen` | `northbound.rest.listen` |
| `server.token` | `northbound.rest.token` |
| `northbound.mqtt.broker`（`tcp://host:port`） | `northbound.mqtt.host` + `port` |
| `storage.dir` | `storage.dataDir` |
| `channels[].concurrency` | `channels[].maxConcurrency` |
| `devices[].channel` | `devices[].channelId` |
| `channels[].transport`（`{kind,address}` / `{kind,port,baud,…}` 对象） | 扁平化：`transport` 变字符串，`address` 拆成 `host`/`port`，串口参数落到 `channels[].serial` |
| `serial.stopBits`（数字 `1` / `1.5` / `2`） | 字符串 `one` / `onePointFive` / `two` |
| 点位 `address`（结构化 `{kind,area,offset,length,bit,…}` 对象） | `addressName` 文本（`area:offset[.bit]` / `db1:0` / `file:1:0` / `object:Type:Inst:Prop[:index[:priority]]` / `symbol:…`）；缺 `kind` 默认 `register` |

时长也接受 Go 风格的复合写法（`1h0m0s`、`1h30m`、`2m30s`），
因为早期示例配置就是这么写的。

旧结构化 BACnet 地址中的 `propIndex=0` 仍迁移为「无数组索引」；`propIndex>0` 才迁移为
文本地址的元素索引。新文本地址中 `:0` 是合法数组索引（表示数组长度），与旧字段迁移口径不同。

规则：

1. `schemaVersion` 等于当前版本 → 原样使用；
2. 小于当前版本 → 执行迁移，升级项在导入响应里逐条回显（静默改写比拒绝更难排查）；
3. 大于当前版本 → 拒绝启动：不能「猜」新字段的语义，猜错会静默丢配置。

迁移**不删字段以外的东西**：`northbound.webhook` 这类当前版本还不支持的段落
原样保留、只是被忽略，等它们变成正式功能时再读，避免「升级即丢数据」。
（`logging` 已是正式段落，不再属于这一类。）这一点由 `config/migration_preserves_unknown_sections`
钉住：迁移末尾若只保留认得的 `northbound` 键，`webhook` 连同内容被删，断言立刻红。

`server.token` 迁移成引用之前的明文令牌仍能读进来（迁移不能凭空造一个环境变量），
但 `check`、启动与 apply 都会拒绝它，见 [凭据](#凭据)。

## 校验

`uic check` 与 `POST /api/v1/config/validate` 走的是同一份校验器（`ModelValidator`），
所以「控制台能存、重启起不来」不会发生。凭据引用由 `Secrets.Validate` 另外检查
（环境变量是否存在、文件是否可读、密文能否解开），同样是两边一致。

有一条检查不在 `ModelValidator` 里：**驱动引用**。校验器不认识驱动注册表（那会让
领域校验反向依赖运行时装配），所以 `channels[].protocol` 只校验「非空」。真正是否注册
由 `Scheduler.CheckReferences` 判定，`uic check` 与启动都用它、也都用同一组驱动：
协议名拼错时 `check` 退出码 2 并指出 `channels[x].protocol`，启动同样以配置非法退出，
`config/apply` 则整份拒绝（422）。这条放错位置的后果最严重——放晚了就是「旧设备已拆、
新的建不出」，见 [implementation-notes.md](implementation-notes.md#几个为什么这么做)。

```bash
dotnet run --project src/Uic.Host -- check --config ./gateway.json
```

```
invalid: ./gateway.json
  - site: must match ^[a-z][a-z0-9-]{1,31}$
  - devices[meter-1].channelId: channel 'modbus-tcp-2' not found
  - devices[meter-1].points[energy].addressName: required
```

一次列全所有问题，而不是遇到第一条就退出。

成功时会额外打印每个凭据字段的来源（`environment variable X` / `file Y` /
`sealed (enc:v1)` / `not set`），便于确认「配置里写的是哪个变量、它到底有没有注入」：

```
ok: ./gateway.json
  site: demo-site
  channels: 1, devices: 1, points: 2
  secret northbound.rest.token: environment variable UIC_REST_TOKEN
  secret northbound.mqtt.password: not set
  secret northbound.rest.tls.certificatePassword: not set
  northbound: rest(https://0.0.0.0:8443), mqtts(broker.local:8883)
```

最后一行把**实际监听方案**写出来：`rest(...)` 带 `http://` 或 `https://`，
`mqtt(...)` 与 `mqtts(...)` 区分是否走 TLS。部署评审看的是这一行，
而不是「配了 8443 端口」这种猜测。
