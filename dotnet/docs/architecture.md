# 架构

## 一句话

一条单向的数据流水线：**协议字节 ↔ 驱动 → 采集调度 → 点位缓存 → 上报队列 → 北向通道**，
每一段都可以单独替换、单独测试，装配只发生在一个地方（`Uic.Runtime`）。

## 分层

```
                      ┌──────────────────────────────┐
                      │  Uic.Host（进程 / 命令行）    │
                      └───────────────┬──────────────┘
                                      │
                      ┌───────────────▼──────────────┐
                      │  Uic.Runtime（唯一装配点）    │
                      └───┬───────────┬───────────┬──┘
                          │           │           │
        ┌─────────────────▼──┐   ┌────▼─────┐  ┌──▼──────────────┐
        │ Uic.Northbound     │   │ Uic.Outbox│  │ Uic.OpcUa       │
        │ REST/SSE/MQTT      │   │ 分区队列  │  │ 地址空间/订阅   │
        └─────────┬──────────┘   └────▲─────┘  └──▲──────────────┘
                  │                   │           │
        ┌─────────▼───────────────────┴───────────┴──┐
        │  Uic.Engine（调度器 / 设备 actor / 缓存）   │
        └─────────┬──────────────────────────────────┘
                  │
        ┌─────────▼─────────────┐   ┌─────────────────────┐
        │ Uic.Driver            │◄──│ Uic.Codec.Modbus    │
        │ 驱动 SDK + 注册表     │   │ Uic.Codec.S7        │
        └─────────┬─────────────┘   │ Uic.Codec.Bacnet    │
                  │                 │ Uic.Codec.Mitsubishi│
        ┌─────────▼─────────────┐   │ Uic.Codec.EipCip    │
        │ Uic.Driver.Modbus     │   │ Uic.Transport       │
        │ Uic.Driver.S7         │   └─────────────────────┘
        │ Uic.Driver.Bacnet     │
        │ Uic.Driver.Mitsubishi │   ┌───────────────────┐
        │ Uic.Driver.EipCip     │   │ Uic.Domain        │
        │ Uic.Driver.OpcUa      │   │ 模型 + 线上契约   │
        │ Uic.Driver.Virtual    │   └───────────────────┘
        │ Uic.Sim.Modbus        │   ← 南向驱动（取数）
        │ Uic.Sim.S7            │
        │ Uic.Sim.Bacnet        │
        │ Uic.Sim.Mitsubishi    │
        │ Uic.Sim.EipCip        │
        └───────────────────────┘
```

`Uic.Driver.OpcUa` 与 `Uic.OpcUa` 是两条相反的边：前者是南向**客户端**（网关去读别人的
地址空间），位于驱动层、只引用 `Uic.Domain` + `Uic.Driver`；后者是北向**服务端**
（网关把自己的点位暴露出去），位于北向侧、认识 `PointCache` 与调度器。
两者不互相引用——共享的只有同名的协议栈依赖。

`Uic.Codec.Mqtt` 同时服务两侧：北向 MQTT sink 用它发布，南向 `Uic.Driver.Mqtt`
用它订阅。报文实现只有一份，但各自持有独立的客户端实例与生命周期——一个 Broker
抖动不该同时打穿上报和采集。

依赖只向下：下层不认识上层。`Uic.Domain` 不引用任何框架包，
所以同一份模型既能在服务端序列化，也能编译进 WASM 前端。

## 各层的职责边界

| 项目 | 负责 | 明确不负责 |
|---|---|---|
| `Uic.Domain` | 配置模型、`addressName` 地址文本、数据类型、质量码、序列化契约 | 任何 I/O |
| `Uic.Driver` | `IDaq` 会话适配（`DaqSession`）、`DaqRegistry` 工厂表、错误分类、`AddressText`/`PointAddress` 地址解析、协议无关的 `ValueCodec`（字节序 / 数组 / 40 值数据类型编解码） | 具体协议字节 |
| `Uic.Codec.Modbus` | PDU 编解码、CRC/LRC、批量窗口计算 | socket、重试 |
| `Uic.Codec.S7` | TPKT/COTP 分帧、S7 PDU 编解码、区名与字节偏移解析 | socket、会话状态 |
| `Uic.Codec.Bacnet` | BVLC/NPDU/APDU、应用标签、ReadProperty/WriteProperty/RPM/COV 编解码、SegmentACK 与响应分段重组、对象标识符 | UDP socket、重试 |
| `Uic.Codec.Mitsubishi` | MC 3E 副头/站参数/命令帧编解码、软元件名↔代码表、端码分类、16 位寄存器字节对调 | TCP socket、会话状态 |
| `Uic.Codec.EipCip` | EtherNet/IP 24B 封装头与 Register Session、CIP 路径段/类型码/读写报文、status 分类、方言地址解析（符号标签 / 文件地址 / 对象属性 / 欧姆龙 GVL·POU 标签与位段）、欧姆龙画像常量（单标签 1000B 读 / 1444B 写） | TCP/UDP socket、会话状态 |
| `Uic.Codec.Fins` | FINS 帧编解码（ICF..SID 头、0101/0102 参数字段、FINS/TCP 16B 外层头与节点地址握手）、内存区名↔区代码（word/bit 两套）、结束码分类 | TCP/UDP socket、会话状态、值字节序 |
| `Uic.Codec.Mqtt` | MQTT 3.1.1 报文编解码、订阅登记与重发、主题匹配、TLS 装载 | 采集节奏、点位映射 |
| `Uic.Transport` | 字节流（TCP / 串口 / 内存）、超时、分帧 | 业务语义 |
| `Uic.Driver.Modbus` | 主站：连接、探活、读写、异常码映射 | 采集节奏 |
| `Uic.Driver.S7` | 主站：COTP 会话、PDU 协商、按 PDU 切片、位读写 | 采集节奏 |
| `Uic.Driver.Bacnet` | 主站：常驻接收泵、invoke-id 路由、RP/RPM、响应分段重组、数组索引/写优先级、COV 订阅与通知分发 | 采集节奏、把 COV 接入 `DeviceActor` |
| `Uic.Driver.Mitsubishi` | 主站：按软元件/字位拆帧、窗口合并与 480/3584 切分、`.bit` 读-改-写、端码→质量、断线重连 | 采集节奏、订阅（MC 无推送） |
| `Uic.Driver.EipCip` | 主站：Register Session、SendRRData 显式信息、逐点规划（地址/类型码/元素数）、GetAttributesSingle 对象读、UCMM 裸 CIP、status→质量、断线重连；同一套栈按画像服务 `ethernet-ip-cip` 与 `omron-cip`（后者 UDT 拒绝 + 字节上限 + 超限写分片） | 采集节奏、Class 1 I/O、分片读写 |
| `Uic.Driver.Fins` | 主站：同一 `fins` 协议按 `transport` 走 TCP（握手 + 16B 分帧）或 UDP（datagram），0101/0102 字/位读写、连续地址合并成窗（word ≤499 / bit ≤998）、SID 配对、结束码→质量、读遇断线整窗重试一次（写不重试） | 采集节奏、跨网络层路由、订阅（FINS 无推送） |
| `Uic.Driver.OpcUa` | 主站（客户端）：NodeId 寻址、批量读、写、订阅、证书/PKI | 采集节奏、地址空间暴露 |
| `Uic.Driver.Mqtt` | 订阅方：主题寻址、JSON 字段取值、订阅缓存、质量/过期判定 | 采集节奏、南向命令通道、写点位 |
| `Uic.Sim.Modbus` | 从站：寄存器模型、异常注入 | 北向 |
| `Uic.Sim.S7` | 从站：DB/I/Q/M 内存模型、返回码 |
| `Uic.Sim.Bacnet` | 从站：对象/属性与数组元素模型、RPM、COV 订阅/通知、分段响应注入、错误与拒绝响应 | 北向 |
| `Uic.Sim.Mitsubishi` | 从站：软元件内存模型（默认每区 8192）、端码错误响应、TCP 帧服务 | 北向、`uic sim` 接入 |
| `Uic.Sim.EipCip` | 从站：标签字典 + 标准 47 字节 Identity、ReadTag/WriteTag/GetAttributes、会话句柄校验、TCP + UDP 双路 | 北向、`uic sim` 接入 |
| `Uic.Sim.Fins` | 从站：内存区字/位模型、0101/0102 响应与结束码注入、TCP 节点握手 + 分帧、UDP datagram | 北向、`uic sim` 接入 |
| `Uic.Driver.Virtual` | 波形生成、故障注入 | 网络 |
| `Uic.Engine` | 每设备 actor、读规划、加工、死区、缓存 | 序列化、网络出口 |
| `Uic.Outbox` | 落盘队列、分区确认、三重上限、重放 | 认识 MQTT |
| `Uic.Config` | 内容寻址版本库、校验、diff、回滚 | 运行态 |
| `Uic.Obs` | 指标、环形日志、JSON 行文件日志 | 输出格式 |
| `Uic.Northbound` | HTTP 路由、鉴权、限流、SSE、MQTT 客户端 | 采集 |
| `Uic.OpcUa` | 地址空间、订阅推送、写回调度器 | 采集 |
| `Uic.Runtime` | 装配、热更新、优雅停止 | 具体业务逻辑 |

## 数据流

### 南向：一次采集

1. `DeviceActor` 按点位有效周期分桶（点位 `interval` 覆盖设备周期）后唤醒：每轮只读到期的桶，到期的多桶合并成一次读取（调度 tick 50 ms；启动相位按设备内最快点位周期把设备均匀铺开；到期时间用单调时钟，NTP 校时不会打乱节奏）；
2. `DaqSession` 把一个周期桶内的点位交给拥有它的驱动。驱动把每个点位的 `addressName` 文本解析成结构
   地址（`PointAddress`/`AddressText`），寄存器类点位再合并成若干「寄存器窗口」——连续地址合并、按区分离、
   按协议上限切分；符号寻址（OPC UA、MQTT）没有窗口概念，一个点一次调用，由驱动在一轮里合并成一次
   Read 服务调用；
3. 驱动的读方法一次往返拿回整窗（回包键统一为 `addressName`）；
4. `ModbusCodec` / S7 编解码 / OPC UA `Variant` / MQTT JSON 字段按点位类型与字节序解出 `RawSample`；
   MQTT 没有请求/应答，`ReadAsync` 返回的是驱动内订阅缓存的最近一条报文；
5. `Pipeline.Process` 做缩放/偏移、质量传播、整数类型的取整；
6. `PointCache.PublishConfigured` 按点位的死区模式（绝对值 / 量程百分比 / 变化率）判断是否越过阈值，只有「确实变化」才通知订阅者；
7. `SampleFanout` 把变化序列化成一行 JSON，追加到每个 sink 的分区。

失败路径同样是数据：驱动异常被折成质量码（`bad` / `address_error` …），
整轮采集不中断；连续失败达到 `failureThreshold` 后设备转 `degraded`，再失败转 `faulted`
并断开连接、停止采集，之后按退避重连继续探活（间隔「最快点位周期 × 2^n」，上限
`recoverInterval`），恢复后自动回到 `collecting`。

### 北向：一次上报

队列里存的已经是序列化好的 JSON 行，投递时不再碰模型对象：

```
PointCache ──变化──► SampleFanout ──Enqueue──► Outbox[mqtt]  ──► MqttSink
                                             └─► Outbox[journal] ──► JournalSink（可选）
```

- **整批成功才推进位点**，部分成功不推进：宁可重复，不可丢；
- 每个 sink 独立分区，一个通道挂掉不拖住别的通道；
- 三重上限（条数 / 字节 / TTL）超限时丢最旧的并计数，磁盘不会无限增长；
- TTL 用单调时钟度量「在盘上放了多久」，不用墙钟：一次校时往前跳不会把积压判成过期；
- 掉电只可能丢最后半行，加载时跳过即可；
- 落盘失败（磁盘满 / 目录不可写）只丢这一条并计数，位点不推进，磁盘恢复后补投。

OPC UA 不走队列：它是「读当前值 + 订阅变化」的拉模型，
节点值直接读 `PointCache`，变化由缓存订阅推送。

## 关键设计决策

### 1. 每设备一个 actor，永不并发采集

协议会话有状态：Modbus 事务号、串口半双工、PDU 协商。并发采集是「偶发错乱」的最常见来源。
同一设备的所有请求串行；同一通道的并发上限由 `channel.maxConcurrency` 在 `ChannelGate` 里统一控制。
写请求插队到读之前——现场按「立即执行」比按「先来后到」更符合直觉。

### 2. 配置即制品

配置是内容寻址的（`v<12 位摘要>`），每次提交落成新版本，历史只增不改：

- 改坏了 → 回滚到旧版本，回滚本身也是一次提交；
- 审阅改动 → `diff` 只比较语义内容，不比较格式；
- 重启 → `current` 指针优先于命令行传入的文件，避免「运维回滚过之后又捡回旧文件」；
- 热更新 → 按设备粒度 diff，只重启受影响的设备；
  被删设备的观测状态（上一状态、停滞去重窗口、broker 上的 retained `$state`）一并清理，
  否则「删了又加回来」的设备既不重推状态、也会吞掉第一轮停滞告警；
  动 actor 之前先把「设备 → 通道 → 驱动」全量解析一遍：卸载之后才发现驱动没注册，
  就会留下「旧设备已拆、新设备建不出、配置还没换」的半应用状态；
  同一份判定（`Scheduler.CheckReferences`）也被 `uic check` 复用，静态检查不会放过
  一份启动必然失败的配置。

### 3. 质量码贯穿全链路

质量统一用 Snet 的 6 态 `QualityType`（线上名）：`good`（Normal）、`uncertain`（None）、
`bad`（Exception）、`address_error`（DataTypeError）、`parse_unknown`、`parse_error`。
`bad` 是**临时性**的（连不上、对端不回话、载荷解不出：下一轮可能就好了），
`address_error` 表示点表配错（地址不存在/越界/类型不符）。质量码区分两者，是为了让运维
一眼分清「链路问题」与「点表问题」。但**1c 起重试与熔断不再按质量码分叉**：Snet 的
`OperateResult` 只给 `Status`，驱动不再提供可靠的重试分类，网关若按质量码去猜「这个错要不要试」，
猜错就会把「抖动一下就好」的临时问题永久化。现在任何失败都按 `retries` 重试、并计入
`failureThreshold`，上限由配置兜底。
旧模型的 `stale` / `timeout` / `comm_error` / `not_connected` / `disabled` 在 9→6 收口时
分别折到 `bad` 或 `uncertain`（原因由样本的 `message` / 写结果的 `error` 携带，不再占用质量码）。
「配置了但从没采到」返回 `uncertain`（None=尚未处理）并附 0 占位值，而不是编一个看起来正常的 0。
死区比较只在两侧都是 `good` 时按数值判断；质量跳变本身永远上报。
阈值可以是绝对值、量程百分比或变化率（单位/秒），由点位配置决定，语义见
[configuration.md](configuration.md#死区)。

### 4. 线上契约只有一份

`Uic.Domain.JsonDefaults` 是唯一权威：

- 时长写成 `"500ms"` / `"2m"` / `"1h30m"`，也接受纯数字（毫秒）与 `01:00:00`；
- 枚举一律小写线上名（`uint16` / `address_error`），数值枚举被明确拒绝；
- 时间统一 UTC + 毫秒 + `Z`；
- 未知字段忽略（前向兼容），未知数据类型名降级为 `uint16`（旧客户端不该被新类型炸掉）。

前端复用同一份模型与选项，所以两端不会出现「各自自测通过、互相读不懂」。

### 5. 驱动 SDK 收窄到能测

自建 Snet 体系后，驱动就是 Snet 的 `IDaq` 工厂：`Create(config)` 造出一个协议会话，`Protocols`
登记已注册的协议名。引擎不直接调 `IDaq`，而是经由 `DaqSession`——它把一批 `PointRef`（含
`addressName`）合成一个 Snet `Address` 交给 `IDaq.ReadAsync`，再把回包按 `addressName` 归位成
`RawSample`（读/订阅/写都走这一条，`PointRef.Address` 保留 area/offset/bit/fileId/ByteOrder/寄存器数
供驱动组帧）。没有旧的 `IDriver.Meta`/`IConn` 能力四态、配置字段、SDK 版本自述——协议参数口径以
协议文档为准。错误用 `DriverException(Kind, Temporary, …)` 表达，但**1c 起引擎不再按
`Temporary`/`Address` 分叉重试**：Snet 的 `OperateResult` 只给 `Status`，驱动不再提供可靠的
重试分类，任何失败都按 `devices[].retries` 重试、并按 `failureThreshold` 计入熔断，上限由配置兜底。
新增协议只需实现 `IDaq` 并在 `DaqRegistry` 注册，不需要改调度、北向或 UI。

### 6. 一个进程，两种形态

`uic run` 是生产形态；`uic sim` 在同一进程里额外起 Modbus 从站、S7 从站、
BACnet/IP 从站、MC 3E 从站与 FINS 从站（TCP 与 UDP 共用端口与内存），于是「主站 → 网络 → 从站」的完整链路可以无硬件跑通——这条路径同时被测试套件复用。
五种从站各有一套内存模型：Modbus 是寄存器数组、S7 是字节数组 + 位地址、BACnet 是
「对象标识符 → 属性」的表（`analogInput:1` 的 present-value 是一个真实的值，而不是某个字节偏移）、
MC 3E 是「软元件代码 → 字区/位区」的两套数组（`D:0` 与 `M:0` 不是同一块内存）、
FINS 是「内存区代码 → 16 位字数组」（`DM:100` 与 `CIO:0` 是不同的区代码，位访问再落到字的某一位）。
合成一个会让各协议的点位互相迁就：Modbus 的点位没有「对象」概念，BACnet 的点位也不该被压成
寄存器窗口，MC 的字/位软元件各有编址。

### 7. 自建 Snet 体系的语义损失（显式记录）

换成 Snet 形状的 `IDaq`/`DaqSession` 不是无损迁移。三处收口是既定代价，**记录在此**，避免以后
把「变粗了」误当成「坏了」：

1. **质量分桶变粗**：旧模型的 9 个线上质量码（`stale` / `timeout` / `comm_error` /
   `not_connected` / `disabled` 等折算进来）收口到 Snet 的 6 态（`good` / `bad` / `uncertain` /
   `address_error` / `parse_unknown` / `parse_error`）。健康页的点位分桶只剩 `good`/`bad` 两向
   （`stale` 桶退役），「从没收到报文」「链路超时」「连接断开」都显示为 `bad`，区别退到样本的
   `message` / 写结果的 `error`。
2. **重试不再按错误类型分叉**：旧路径靠 `DriverException.Temporary`/`ErrorKind` 区分「临时错重试、
   地址错不重试」。Snet 的 `OperateResult` 只给 `Status`，驱动拿不到可靠的重试分类，网关统一
   「本轮全坏且有剩余次数就重试」，`address_error` 也会重试并计入 `failureThreshold`。
   代价是配错点位会让设备在有限次后进入降级，好处是不会再把「抖动一下就好」的临时问题永久化。
3. **能力四态消失**：`Capabilities`（`supported` / `unsupported` / `runtimeDependent` /
   `experimental`）、`configFields` / `pointFields` / `addressKinds`、`DriverMeta` 版本自述全部删除。
   `/api/v1/drivers` 只列网关注册的协议名（`id`/`name`）；驱动「支持什么」改由协议文档与测试证据说明，
   不再有机器可读的能力声明，控制台的驱动页也不再渲染能力徽标。

这是「真删」的既定代价，而不是待修的缺陷；需要更细的质量/能力语义时，应在 Snet 形状上补新概念，
而不是把旧抽象悄悄复活。

## 运行时状态机

```
Configured ──start──► Connecting ──probe ok──► Collecting
                          │  ▲                    │
                    probe fail│             连续失败
                          ▼  │                    ▼
                       Faulted ◄────────────── Degraded
```

- `Configured` / `Disabled`：配置态与运行态分离，「配置了但没采」能被看见；
- `Faulted` 只探活不采集，恢复后自动回到 `Collecting`；探活就是「按退避重连」——
  连续失败 n 次后间隔为「最快点位周期 × 2^n」，上限 `recoverInterval`，
  没有独立的探活定时器（现场也不需要两个旋钮去调同一件事）；
- 进 `Degraded` 的门槛是「连续失败」；1c 起**不再区分错误类型**，`address` 类错误（点表地址不存在）
  同样计入这个计数——Snet 的 `OperateResult` 只给 `Status`，网关不再去猜「这个错算不算链路问题」，
  上限由 `failureThreshold` 兜底；错误依旧逐点体现在质量码上；
- 每次重启设备 actor 递增 `generation`，旧 actor 的迟到回调按代次丢弃，
  避免「旧连接的超时把新连接的状态改坏」。

## 观测

- `/api/v1/metrics` 输出 Prometheus 文本：采集次数、失败按错误分类、样本发布（`uic_samples_published_total`，按 `device`/`quality` 分组的采样速率与质量分布——`contract/samples_published_counter_is_exported` 钉住它按设备分出序列、计数随样本走动、quality 标签是样本自身的线上质量码；注意它只在有 sink 时自增）、队列积压（`uic_outbox_pending` 是**当前等待投递的记录数**，反映真实积压而不是常数 0——`contract/outbox_pending_gauge_reflects_a_real_backlog` 构造一段只入队不投递的积压来钉住）；
- `/api/v1/logs` 读环形缓冲（默认 2000 条），支持按级别（最低级别）、设备过滤，`limit` 截断（`contract/logs_endpoint_filters_by_level_and_device` 钉住）；
- `/api/v1/diagnostics/bundle` 打包配置、日志、指标与环境信息，便于贴工单；
- 启动顺序固定：**先读配置（失败就别启动）→ 起采集 → 起北向**，
  「配置说 enabled 却没监听」比直接退出更难排查。
