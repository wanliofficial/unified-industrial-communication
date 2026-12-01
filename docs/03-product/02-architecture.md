# 总体架构

> **版本**：v0.1
> **上游**：`01-prd.md`
> **下游**：`03-domain-model.md`、`04-driver-sdk-spec.md`、`05-northbound-api-spec.md`
> **代码对应**：仓库根目录的 Go module `uic`（骨架实现）

---

## 1. 架构目标

| 目标 | 架构手段 | 验证方式 |
|---|---|---|
| 单二进制、可交叉编译 | 零 CGO、纯 Go 依赖、`go:embed` 前端 | CI 四平台构建 |
| 无头运行 | 运行时库 + `cmd/uic` 入口；UI 只是 HTTP 客户端 | 容器内启动测试 |
| 数百设备可控 | 时间片 + 设备 actor + 通道信号量 | 1000 设备压测 |
| 故障不扩散 | 每设备熔断 + 有界队列 + 降级 | 故障注入测试 |
| 配置可回滚 | 配置版本 + 快照 + 状态文件 | 注入非法配置 |
| 可诊断 | 指标 + 日志 + 健康 + 诊断包 | 故障演练 |
| 驱动可测试 | Codec 纯函数 + 虚拟设备 + 金报文 | `go test` |

---

## 2. 进程与部署视图

```
┌─────────────────────────────────────────────────────────────┐
│                        单进程 uic                            │
│                                                             │
│  ┌──────────┐  ┌──────────┐  ┌──────────┐  ┌────────────┐  │
│  │  HTTP    │  │  SSE     │  │  MQTT    │  │  OPC UA    │  │
│  │  API     │  │  Hub     │  │  Sink    │  │  Server    │  │
│  └────┬─────┘  └────┬─────┘  └────┬─────┘  └─────┬──────┘  │
│       │             │             │              │          │
│  ┌────┴─────────────┴─────────────┴──────────────┴──────┐   │
│  │                    cache（唯一快照来源）              │   │
│  └──────────────────────────┬───────────────────────────┘   │
│                             │                               │
│  ┌──────────────────────────┴───────────────────────────┐   │
│  │              runtime（编排 / supervisor）             │   │
│  │   scheduler ── pipeline ── outbox ── watchdog        │   │
│  └──────────────────────────┬───────────────────────────┘   │
│                             │                               │
│  ┌──────────────────────────┴───────────────────────────┐   │
│  │                 driver registry                      │   │
│  │   modbus-tcp │ modbus-rtu │ s7 │ opcua │ mqtt │ virtual│
│  └──────────────────────────┬───────────────────────────┘   │
│                             │                               │
│  ┌──────────────────────────┴───────────────────────────┐   │
│  │   transport（tcp / serial / tls / loopback）          │   │
│  └──────────────────────────────────────────────────────┘   │
└─────────────────────────────────────────────────────────────┘
        │                    │                    │
     PLC/仪表            MQTT Broker          SCADA/UA 客户端
```

**部署形态**：

| 形态 | 产物 | 启动方式 |
|---|---|---|
| Linux 裸机 | `uic` 单文件 + `/etc/uic/config.json` + `/var/lib/uic` | systemd unit |
| Windows | `uic.exe` + `config.json` + `data\` | Windows 服务（`uic -install-service`） |
| 容器 | distroless 镜像 | `docker run -v ...` |
| 开发 | `go run ./cmd/uic -config dev.json` | 前台 |

---

## 3. 模块与依赖方向

```
cmd/uic
  └→ internal/runtime
       ├→ internal/config      （配置加载/校验/版本/回滚）
       ├→ internal/scheduler   （时间片 + actor + 通道闸门）
       │    ├→ internal/planner（批读规划）
       │    ├→ internal/driver （接口 + 注册表）
       │    └→ internal/pipeline（缩放/死区/质量传播）
       ├→ internal/cache       （快照 + 订阅）
       ├→ internal/outbox      （持久队列）
       ├→ internal/northbound  （http / sse / mqtt / opcua）
       │    └→ internal/i18n  （错误消息中/英渲染，纯函数）
       ├→ internal/clockmon    （墙钟/单调钟跳变判定，纯函数）
       └→ internal/obs         （指标 + 日志）

internal/driver/modbus  ──→ internal/codec/modbus（纯函数）
                        ──→ internal/transport
internal/driver/s7      ──→ internal/codec/s7（纯函数）
internal/driver/opcua   ──→ internal/codec/opcua（纯函数）
internal/driver/mqtt    ──→ internal/mqtt（报文编解码 + 连接管理）
                        ──→ internal/model
internal/driver/virtual ──→ internal/model
internal/sim/modbus     ──→ internal/codec/modbus（复用同一编解码）
internal/sim/mqtt       ──→ internal/mqtt（两侧共用同一份报文实现）
internal/opcuaserver    ──→ internal/codec/opcua（服务端内核，演示与北向共用）
internal/northbound/opcua ──→ internal/opcuaserver + internal/cache
internal/slave/modbus   ──→ internal/codec/modbus + internal/cache
```

**硬性规则**：

| 规则 | 原因 |
|---|---|
| `model` 不依赖任何其他内部包 | 领域模型是共同语言 |
| `codec` 只依赖 `model`，不依赖 `transport` | 纯函数，可单测、可被从站复用 |
| `driver` 不依赖 `scheduler` | 驱动不知道谁在调它，便于测试与复用 |
| `northbound` 只读 `cache`，不直接读驱动 | 单一事实来源 |
| `runtime` 是唯一知道全部模块的地方 | 依赖注入集中在一处 |

---

## 4. 核心数据流

### 4.1 采集路径

```
ticker(50ms)
  └→ scheduler 取到期设备（最小堆 by nextDue）
       └→ device actor（每设备一个容量 1 的 mailbox，已有任务则跳过）
            └→ channel gate（信号量，写优先）
                 └→ planner.Plan(device.Points) → []ReadSpan
                      └→ driver.Read(ctx, span)
                           ├→ codec.EncodeRead → transport.RoundTrip → codec.DecodeRead
                           └→ error → classify（超时/断连/异常码/地址错）
                 └→ pipeline.Apply(point, raw) → Sample
                      ├→ cache.Set(sample)          → SSE/MQTT/UA 订阅者
                      ├→ outbox.Enqueue(sample)     → 持久化后投递
                      └→ obs.Record(...)            → 指标
```

### 4.2 写入路径（写优先）

```
HTTP POST /points/{d}/{p}/write
  └→ auth 校验 + 权限
       └→ scheduler.SubmitWrite（进入设备 actor 的高优先级队列）
            └→ channel gate.AcquireWrite（等待写标记，读请求让行）
                 └→ driver.Write
                      └→ cache.Set（乐观更新为 Uncertain）
                           └→ 下一次采集确认（Good/Bad）
```

**为什么写要单独排队**：读请求是「数量多、可延迟」，写请求是「数量少、延迟敏感」。共用一个 FIFO 会让写排在 200 个读后面。

### 4.3 北向路径

```
cache 变更事件
  ├→ SSE Hub：按订阅过滤 → 每客户端有界缓冲 → 慢客户端丢弃最旧
  ├→ Outbox：写入 WAL → 投递 worker → 成功后删除
  │     └→ 契约双发期：每条传输注册两条 lane（`<t>` v1 / `<t>#v2`），
  │        独立确认位点；publish 读原子 contractVersion 决定是否喂 v2 lane
  ├→ OPC UA：更新节点值 + 触发 DataChange 通知（直接订阅 cache，不经过 Outbox）
  └→ 指标：计数/延迟
```

**数据契约版本化（`internal/northbound/contract`）**：一条变化事件在进入 Outbox
前先编成 v1 载荷；若当时 `contractVersion=2`，再编一份 v2 载荷。两份载荷分别
入 v1 lane 与 v2 lane——这是两条 **独立的持久分区**，各有自己的确认位点与重试，
所以 v2 的消费方坏掉不会把 v1 的位点卡住。`contractVersion` 是运行期的原子值：
`reload` 只翻转它，不重建 sink、不重启采集，从而满足「同一份数据能以两种 Topic
结构并发出队、切换不需重启采集」的验收标准。完整的载荷/主题示例见
`05-northbound-api-spec.md` §3.4 与 §6。

---

## 5. 并发模型

### 5.1 三类并发单元

| 单元 | 数量级 | 职责 | 生命周期 |
|---|---|---|---|
| 调度协程 | 1 | tick 推进、到期判定、投递 | 进程级 |
| 设备任务 | 每设备 ≤ 1 个在飞 | 一次采集（含批量读） | 采集级 |
| 投递 worker | 每 sink 1–4 个 | Outbox 投递 | 进程级 |
| HTTP handler | 每请求 1 个 | API | 请求级 |

**关键约束**：同一设备的采集任务永不并发。实现方式是「每设备一个容量为 1 的 channel」，投递失败即跳过本轮（记录 `uic_scheduler_skipped_total`）。

### 5.2 通道闸门

```go
type Gate struct {
    sem     chan struct{} // 容量 = channel.Concurrency
    writeCh chan struct{} // 写优先：写请求先占位
}
```

规则：

1. 读请求：`select { case sem <- struct{}{}: ... case <-ctx.Done(): }`；
2. 写请求：先递增 `waitingWrites`，读请求在 `waitingWrites > 0` 时让行；
3. 串口通道：额外一把「端口锁」（同端口跨通道共享）。

### 5.3 代次隔离

每次设备启动/重连 `generation++`。采集任务携带启动时的代次；结果写回前比对，不匹配则丢弃并计数。

### 5.4 时间与超时

| 用途 | 时钟 | 原因 |
|---|---|---|
| 调度 tick | `time.Ticker`（单调） | 不受系统时间跳变影响 |
| 单次采集超时 | `context.WithTimeout` | 可取消 |
| 业务时间戳 | `time.Now().UTC()` | 可展示 |
| 设备时间 | 协议解析结果（可空） | 设备侧时标 |

---

## 6. 状态机

### 6.1 设备状态

```
        ┌────────────┐
        │ configured │  ← 配置已加载，未启动
        └─────┬──────┘
              │ start
        ┌─────▼──────┐   fail   ┌──────────┐
        │ connecting ├─────────→│ degraded │
        └─────┬──────┘          └────┬─────┘
              │ ok                    │ 探活成功
        ┌─────▼──────┐               │
        │ collecting │◄──────────────┘
        └─────┬──────┘
              │ 连续失败 ≥ N
        ┌─────▼──────┐
        │  faulted   │  ← 熔断，定期探活
        └─────┬──────┘
              │ stop
        ┌─────▼──────┐
        │  disabled  │
        └────────────┘
```

**API 必须同时返回 `configuredState` 与 `runtimeState`**，否则「配置了但没采」会被误判为正常。

### 6.2 质量码

| 码 | 含义 | 产生条件 |
|---|---|---|
| `good` | 可信 | 读成功且校验通过 |
| `uncertain` | 可疑 | 写入后未确认、值跳变超限 |
| `stale` | 过期 | 超过 3 个采集周期未更新 |
| `bad` | 不可信 | 解析失败、越界、类型不符 |
| `timeout` | 超时 | 请求超时 |
| `comm_error` | 通信错误 | 连接断开、CRC 错、异常响应 |
| `address_error` | 地址错误 | 异常码 02、符号不存在 |
| `not_connected` | 未连接 | 初始状态 |
| `disabled` | 已禁用 | 点位被禁用 |

---

## 7. 存储布局

```
/var/lib/uic/
  ├── config.json           当前生效配置（原子写）
  ├── config.state.json     版本状态（current/desired/backup/rollbackCount）
  ├── instance.id           本实例稳定身份（首次启动生成，重启复用）
  ├── snapshots/
  │     ├── v-<hash>.json   历史配置快照（保留 N 份）
  │     └── ...
  ├── outbox/
  │     ├── wal.log         追加写日志（记录/确认）
  │     └── cursor.json     各 sink 的确认位点
  ├── journal.ndjson        本地归档 sink（storage.journal=true 时）
  ├── history.db            SQLite：历史数据（Wave 2）
  └── uic.log               结构化日志（轮转）
```

`instance.id` 是运行实例的**稳定身份**（形如 `inst-a1b2c3d4e5f6`），与配置无关：
它是「部署事实」而不是「业务配置」，因此不进 `config.json`——否则会进入配置的
规范化内容哈希（`Canonical` 序列化整个 `File`），换机器/换数据目录都会产生一个
新配置版本，污染版本列表与回滚历史。它的用途见 `05-northbound-api-spec.md` §4.1
（`/version` 的 `instanceId`）：同站点多实例部署时区分实例，并派生 MQTT `clientId` /
Sparkplug `nodeId` 的默认值，使同站点多实例默认不会互相顶掉 Broker 会话。

**四个写者分离的理由**：

| 库 | 写频率 | 失败影响 | 策略 |
|---|---|---|---|
| 配置 | 极低 | 致命 | 原子写 + 备份 |
| Outbox | 高 | 数据丢失 | 追加写 + 定期压缩 |
| journal | 高 | 可丢 | 追加写 + 批量 flush，不逐条 fsync |
| 历史 | 高 | 可丢 | 有界 + 降采样 |

`journal.ndjson` 与 `outbox/` 的区别在于**职责**：Outbox 是「还没送出去的东西」，会被确认、删除、压缩；journal 是「已经发生的事实」，只追加、不删除，由外部轮转或运维清理。因此 journal 不参与 Outbox 的三重上限判定，它的增长由磁盘容量与日志轮转策略兜底。开启方式见 `03-domain-model.md` §12.0.1。

---

## 8. 关键接口（Go 签名）

> 完整规范见 `04-driver-sdk-spec.md`；此处只列骨架，确保架构可落地。

```go
// model
type AddressKind string // register | symbol | object | file

// driver
type Driver interface {
    Meta() Meta
    Open(ctx context.Context, cfg DeviceConfig) (Conn, error)
}

type Conn interface {
    Probe(ctx context.Context) error
    Read(ctx context.Context, spans []ReadSpan) ([]RawSample, error)
    Write(ctx context.Context, reqs []WriteRequest) ([]WriteResult, error)
    Close() error
}

// codec（纯函数，无 I/O、无状态）
type Codec interface {
    EncodeRead(ReadSpan) ([]byte, error)
    DecodeRead(req ReadSpan, resp []byte) ([]RawSample, error)
    EncodeWrite(WriteRequest) ([]byte, error)
    DecodeWrite(WriteRequest, []byte) (WriteResult, error)
}

// transport
type Transport interface {
    RoundTrip(ctx context.Context, req []byte) ([]byte, error)
    Close() error
}
```

**三条设计约束**：

1. `Codec` 必须是纯函数——同一份代码被主站、从站、仿真器、测试四处复用；
2. `Conn.Read` 接收 `[]ReadSpan` 而不是单点——批量优化在驱动外完成，但驱动可以选择进一步合并；
3. 所有 I/O 方法都带 `context.Context`——超时与取消是默认能力，不是可选项。

---

## 9. 可观测性设计

### 9.1 指标命名

```
uic_<subsystem>_<name>{<labels>}
```

| 指标 | 类型 | 标签 | 含义 |
|---|---|---|---|
| `uic_collect_total` | counter | `device,protocol,status` | 采集次数与结果 |
| `uic_collect_duration_seconds` | histogram | `device,protocol` | 采集耗时 |
| `uic_device_state` | gauge | `device,state` | 状态（1 表示当前态） |
| `uic_point_quality` | gauge | `device,quality` | 各质量码点位数 |
| `uic_scheduler_skipped_total` | counter | `device,reason` | 跳过轮次 |
| `uic_channel_inflight` | gauge | `channel` | 通道在飞请求数 |
| `uic_outbox_pending` | gauge | `sink` | 待投递条数 |
| `uic_outbox_dropped_total` | counter | `sink,reason` | 丢弃（ttl/size/count） |
| `uic_http_requests_total` | counter | `path,code` | API 请求 |
| `uic_sse_clients` | gauge | — | SSE 连接数 |
| `uic_audit_records_total` | counter | — | 审计记录写入数 |
| `uic_audit_write_errors_total` | counter | — | 审计写入失败（不阻断业务，需告警） |
| `uic_audit_last_seq` | gauge | — | 审计链最后一条记录的序号 |
| `uic_audit_query_total` | counter | — | 审计查询次数 |

### 9.2 日志字段（最小集）

```json
{"ts":"...","level":"info","msg":"read_failed","device":"plc-01","channel":"ch1",
 "protocol":"modbus-tcp","op":"read","err":"timeout","duration_ms":3000,"generation":7}
```

约束：

- 必须有 `device` / `channel` / `protocol`（能按设备过滤）；
- 不允许打印凭据与完整帧（帧只打印前 32 字节 + 长度）；
- 高频错误做采样（同一设备同一错误每分钟最多 N 条）。

### 9.3 健康检查

| 端点 | 语义 | 失败含义 |
|---|---|---|
| `/healthz` | 进程存活（无条件 200，不检查依赖） | 进程应被重启 |
| `/readyz` | 依赖就绪（配置已加载、存储可写、至少一个驱动可用） | 不应接收流量 |
| `/api/v1/health` | 业务聚合（每设备状态、成功率、队列水位、采集中枢活性、时钟可信度） | 需要人看 |

**采集中枢活性与进程级看门狗**。上面三个端点回答的都是「进程/依赖/设备」层面的
状态，缺一条：**进程活着、端口通、设备态还显示 collecting，但调度器 tick 已经
停摆**——此时一帧数据都不会再产生，而所有被动查询看起来都正常。这是最典型的
静默失效，必须主动检测：

- `internal/scheduler` 每次 tick 记录时间戳，`LastTick()` 暴露给运行时；
- `internal/watchdog` 是**纯判定**（无协程、无 I/O）：给定「最近一次 tick」与阈值，
  返回 `healthy` / `stalled` / `unknown`（尚未 tick）。默认阈值 15s（约 300 个 tick）。
- 运行时看门狗每秒主动判定一次（不是等别人来查），卡死时置 `status="stalled"`、
  追加 `state="stalled"` problem、记 `uic_scheduler_stalled_total`（边沿触发，一次
  故障只记一次）与 `uic_scheduler_tick_age_seconds`，并写日志。
- 进程还周期性原子写 `<dataDir>/heartbeat.json`（`internal/heartbeat`），让不能访问
  HTTP 的 supervisor（裸机 cron、断网现场、老式脚本）凭「`tsMs` 是否前进」与
  「`scheduler.verdict` 是否为 `stalled`」区分「进程死了」与「活着但卡死」。
- `/healthz` 与 `/readyz` 的契约刻意**不变**：存活探针不应因业务卡死而重启进程
  （重启会丢缓存与在飞写），就绪探针也不该把「卡死」当「未就绪」——否则 k8s 会把
  Pod 摘出流量，外部就再也看不到卡死信号。

**系统时钟跳变**。与采集中枢活性并列的另一类静默失效：进程照常采集、照常投递，
但 `time.Now()` 的墙钟分量被 NTP 步进/人工改时/快照恢复拨动，而单调分量照常前进。
两者的分叉不会让任何一行代码报错，只会让 Outbox 的 TTL、历史保留窗口、样本时间戳
**安静地算错**（向前跳让 TTL 提前到期丢数据，向后跳让时间戳倒流）。因此：

- `internal/clockmon` 是**纯判定**（无协程、无 I/O）：比较「墙钟流逝」与「单调流逝」
  的差，超过阈值（默认 1s）判为跳变；`Snapshot().Verdict()` 四态 `unknown/ok/
  drifted/jumped`，`jumped` 累计粘滞、不自行恢复（事件发生过就是发生过）。
- 运行时**不另起协程**：采样挂在已有的 1s watchdog tick 上，`Start` 时先播种一次。
- 跳变写 `clock` 健康块（`verdict/offsetSeconds/jumps/lastJump/ageMs/stepThresholdMs`）
  与指标 `uic_clock_jumps_total{dir}`/`uic_clock_offset_seconds`/`uic_clock_last_jump_seconds`。
- **不参与 `status` 判定，不进 `problems`**：时钟被拨过是事实不是故障，判它坏的是
  下游告警，不是网关自己。`clock.ageMs` 顺带暴露「采样协程是否还活着」。

---

## 10. 安全边界

| 边界 | 控制 |
|---|---|
| 浏览器 → API | TLS + Bearer Token + CORS 白名单 |
| 身份 | 一个 Token 一个具名用户；Token 先 SHA-256 再定长比较；配置可只存哈希 |
| 授权 | 三角色九权限按动作划分，`viewer ⊆ operator ⊆ admin`；未知角色/权限一律拒绝；高危命令在 handler 内二次判定 |
| 凭据热更新 | 凭据表整体替换（`atomic.Pointer`），配置 apply 后下一条请求即生效——删掉的用户立刻失效 |
| 审计 | 写/命令/配置/确认/越权全部落盘；NDJSON 分段 + SHA-256 哈希链；查询与完整性校验需 `audit.read` |
| API → 设备 | 只允许配置中的地址（禁止 SSRF 式任意地址） |
| 驱动 → 主进程 | 第一版同进程（可信）；第二版进程外（隔离）。进程外驱动经 `net/rpc over UDS/TCP-loopback`（ADR-0006）：日志与埋点搭 RPC 应答回传并由宿主重放（保留原始时刻、尊重宿主级别过滤、溢出告警），`Lookup` 仍限同进程 |
| 配置 → 执行 | 远程动作白名单 + Schema 校验 + 版本单调 |
| 日志/诊断包 | 凭据脱敏 + 帧截断；`***` 占位符在 apply 时还原为当前值 |
| 依赖 | 白名单 + SBOM |

**取舍**：审计写入失败只计数、不阻断业务。反过来（因为审计盘满而拒绝写点位）
会让产线停摆——可用性与可追溯性冲突时，先保可用性，用指标与告警让问题可见。

---

## 11. 启动与关闭顺序

### 11.1 启动

```
1. 解析参数（-config / -listen / -log-level）
2. 加载配置 → Schema 校验 → 失败则进入安全模式（仅 /healthz + /api/v1/config/validate）
3. 初始化存储（目录、权限、磁盘水位检查）
4. 初始化指标与日志
5. 启动 cache 与 outbox（重放未确认）
6. 启动驱动注册表（内置驱动）
7. 启动 scheduler（设备按通道分组）
8. 构建凭据表（无凭据则进入 open 模式并打 WARN）→ 打开审计存储
9. 启动北向（HTTP → SSE → MQTT → OPC UA）
10. 标记 ready

任何一步失败都按**逆序**释放已获取的资源（`abortStartup`）：逐个 case 手写
Close 会漏——每加一个子系统就多一条 return 路径，而「进程启动失败但审计段
还开着」在生产里表现为重启后段文件被锁。
```

### 11.2 关闭（`SIGTERM`）

```
1. 标记 not ready（停止接收新请求）
2. 关闭北向 OPC UA（它接受外部写入，必须先于调度收缩）
3. 停止 scheduler（取消所有采集 context）
4. 等待在飞采集结束（≤ 5s）
5. flush outbox（≤ 3s，未完成则保留）
6. 关闭驱动连接
7. 关闭 HTTP 服务（优雅）
8. 退出
```

**总预算 10 秒**，超时则强制退出并记录。

---

## 12. 技术选型摘要

| 领域 | 选择 | 备选与否决理由 |
|---|---|---|
| 语言 | Go 1.22+ | 见 ADR-0001 |
| HTTP | 标准库 `net/http`（1.22 路由增强） | 不引入框架，减少依赖 |
| 日志 | `log/slog` | 结构化、标准库 |
| 配置 | JSON + 手写校验 | 不引入 YAML 依赖；JSON 可被机器生成 |
| 存储 | 文件（配置/Outbox）+ 自建有界采样日志（历史）+ 审计日志 | 单文件、可备份；SQLite 留作需要 join/索引时的替换点（见 ADR-0002） |
| 认证/授权/审计 | 静态 Token + 三角色九权限 + 哈希链审计（见 ADR-0003） | 不引入会话、IdP 与第三方依赖 |
| MQTT | 自研 MQTT 3.1.1 客户端（已实现，零依赖；北向发布 + 南向订阅共用） | 需要的报文不到 10 种，规范正文不足 80 页；引入依赖的供应链与交叉编译成本更高。QoS2/WS 未实现且配置即报错；TLS 经显式开关（南向 `transport.tls`、北向 `northbound.mqtt.tls`）启用，握手失败即连接失败、绝不回退明文；QoS2 在编解码层直接拒绝，因为客户端等的是 PUBACK |
| OPC UA | 自研封装（生产用 gopcua） | 见 ADR-0001；主站含订阅（独立第二条连接上的 Publish 长轮询） |
| 前端 | 单文件 HTML + 原生 JS（骨架）/ 轻量 SPA（生产） | `go:embed` 进二进制 |
| 测试 | 标准 `testing` + 自研 drivertest | 不引入断言库 |

---

## 13. 与参考方案的差异（一句话对照）

| 维度 | 参考方案常见做法 | UIC 的做法 |
|---|---|---|
| 进程形态 | 桌面壳 + 采集同进程 | 无头服务 + 浏览器客户端 |
| 驱动扩展 | 枚举 + switch | 注册表 + 能力四态 + 契约版本 |
| 调度 | 每设备一线程 | 时间片 + actor + 通道闸门 |
| 配置 | 单文件，改后重启 | 版本 + 差异 + 回滚 + 热更新 |
| 断网 | 内存队列 | 持久 Outbox + TTL + 限速重放 |
| 测试 | 依赖真机 | 虚拟设备 + 故障注入 + 金报文 |
| 部署 | 安装包 / 容器 | 单二进制 + 可选容器 + 离线升级包校验 |

---

## 14. 部署与离线升级

发布物是 `make release` 交叉编译出的单二进制（linux/darwin/windows × amd64/arm64，`CGO_ENABLED=0`、`-trimpath -ldflags="-s -w"`，见 `ADR-0001` 依赖面为零）。升级走**离线升级包**：现场把二进制与一份清单打成自包含包，在目标机上校验后原子替换。之所以离线而非 OTA 拉取：工控现场通常不能任意出站，升级供应链上的关键动作必须可控、可审计。

升级包形态是标准库即可处理的 gzip+tar（`archive/tar` + `compress/gzip`，不引入 zip 这类外部生态依赖）：

- `manifest.json`（`schema="uic-upgrade/v1"`）：版本号、目标 `os`/`arch`、入口二进制名、以及 `files[]`（每个文件的包内路径 + sha256 + 权限位）。
- `manifest.sig`（可选）：`manifest.json` 原文的 ed25519 签名（`crypto/ed25519`）。
- 被升级的二进制本体与可选附加文件。

`internal/upgrade` 是这段供应链的核心，校验**默认开启、分层**，任一层不过即拒绝：

| 层 | 检查 | 失败处置 |
|---|---|---|
| 来源 | ed25519 验签 | 未签名包默认拒（`ErrUnsigned`）；包已签名却缺公钥 → `ErrPubkeyRequired`；给了公钥但包未签名 → `ErrKeyMismatch`。两种「半验证」都显式拒绝 |
| 适配性 | `manifest.os`/`arch` 匹配运行时 | 拒绝（避免把 arm64 装到 amd64 上） |
| 完整性 | 逐文件重算 sha256 比对声明值 | 任何缺文件/字节改动即拒 |

校验通过后，`Apply` 走 tmp + rename 原子安装：先把旧二进制备份到 `<path>.bak`（只保留最近一份回退点），再就位新二进制；任一步失败尽力回滚，保证当前二进制要么是旧的、要么是新写的，绝不存在写了一半的文件。

**安装刻意不自动重启**：替换二进制与「拉起新进程」之间留一道人工闸（`-yes`），`-dry-run` 只校验打印计划不改任何文件。误传的包不能直接把网关重启掉——重启会丢缓存、在飞写，还会让外部 supervisor 再也看不到信号。这与 §9.3「卡死时重启 Pod 反而有害」是同一立场。CLI 退出码：`0` 通过/预览、`1` 运行时错误、`2` 校验失败，便于脚本判定。

`uic makepkg` 构建时，`manifest.files` 的 sha256 由实际文件内容**重算**生成（而非手填），杜绝「清单哈希与实际内容对不上」的人为失误。

---

## 15. 架构决策记录（索引）

| ADR 文件 | 主题 | 状态 |
|---|---|---|
| `0001-language-selection.md` | 语言选型（Go + C# 辅助） | Accepted |
| `0002-history-storage.md` | 历史存储（自建有界采样日志） | Accepted |
| `0003-auth-rbac-audit.md` | 认证 / 授权 / 审计 | Accepted |
| `0004-toolchain-dependency-security.md` | 工具链与依赖安全（零第三方依赖 + 暂不升级堵不可达 advisory） | Accepted |
| `0005-leader-election.md` | 多实例 leader 选举（第三方 raft 全状态机复制，推翻 ADR-0004 零依赖） | Proposed |
| —（本文档承担） | 四类寻址统一模型 | 见 `03-domain-model.md` |
| —（本文档承担） | 驱动三层分离 | 见 `04-driver-sdk-spec.md` |
| —（本文档承担） | 北向四通道 | 见 `05-northbound-api-spec.md` |
| —（本文档承担） | Outbox 语义（at-least-once） | 见本文 §4.3 与 `06-nfr.md` |
