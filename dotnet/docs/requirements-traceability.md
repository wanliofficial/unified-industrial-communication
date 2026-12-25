# 需求追溯

这份表回答一个问题：**`docs/03-product/01-prd.md` 里的每条 FR/NFR，在本仓库里到底落地到了哪一步？**

- 「已实现」= 有代码，且有能自动跑的用例或脚本作为证据；证据名就是 `dotnet run --project tests/Uic.Tests -- --filter <名>` 能跑到的用例名；
- 「部分实现」= 主干能用，但验收标准里有明确没做到的部分，写在备注里；
- 「刻意没做」= 有意识不做，给出原因与补法（与 [implementation-notes.md](implementation-notes.md) 的「刻意没做」一致）。

首版的目标范围是 PRD §6.1 的 Wave 1 子集：**Modbus 三封装 + S7 主站 + OPC UA 客户端 + MQTT 南向订阅 + 虚拟设备 + 四北向通道 + 配置治理 + Outbox + 可观测**。
PRD 中 M 级的采集协议已全部落地，FR-CFG-01 的四类寻址模型也按验收口径闭环
（register/symbol/file/object 都有驱动消费；object 由 BACnet/IP 核心闭环实现，
COV/分段/多属性读仍不做，见 [protocol-status.md](protocol-status.md) §4.1）。非 M 级验收里的 12 类故障注入同样全部有了
可自动跑的用例（见 §7）。
子项目 2 起再往前走一步：在 PRD 范围之外补了 **MC 3E 族主站**（FR-COL-13，先落三菱，后按
「编码 × 软元件表」拆层扩到基恩士 / 松下）、
**EtherNet/IP + CIP 主站**（FR-COL-14）、**欧姆龙 FINS 主站**（FR-COL-15）、
**Beckhoff ADS/AMS 主站**（FR-COL-16）与 **IEC 60870-5-104 主站**（FR-COL-17），是 Wave 2
里前五个真正落地的协议；它们不改变 PRD
的验收口径，只把「加一个协议要做什么」这条扩展点走了五遍——CIP、MC、FINS、ADS 与 IEC 104 的帧形态、
寻址形态、会话模型都不同，同一条扩展点能承载五者才说明它是扩展点而不是巧合。FINS 还多走了
一步：同一个协议名覆盖 TCP 与 UDP 两种承载，承载差异收在传输层（TCP 多一层外层头与节点握手），
命令体、内存区语义与值编解码只有一份；ADS 则把「符号名 → 句柄 → 值」这条 TwinCAT 原生路径
收进同一套 `IDaq` 形态；IEC 104 把「总召唤快照 + 逐点位映射」这条电力远动原生路径也收进同一形态。

> **1c 收口（自建 Snet 体系）**：本仓库把驱动抽象从旧 `IDriver`/`IConn` 整体换成 Snet 的
> `IDaq`/`DaqSession`，并伴随三处收口——质量码 9→6（`stale`/`timeout`/`comm_error`/`not_connected`/
> `disabled` 折成 `bad`/`uncertain`）、`DataType` 14→40（统一 `Snet.Model.DataType`，BCD 退出）、
> 点位地址从结构化 `address` 对象改为协议私有文本 `addressName`（`ReadPlanner`/`ReadSpan` 删除）。
> 能力四态、配置字段、`addressKinds` 等驱动自述元数据随之删除，`/api/v1/drivers` 收敛为 `id`/`name`。
> **重试/熔断不再按错误类型分叉**（Snet `OperateResult` 只给 `Status`）：任何失败都按 `retries`
> 重试、并计入 `failureThreshold`。本文下方「本轮/上一轮」小节是历史记录，其中引用的
> `IDriver`/`address.*`/`planner/*`/`metadata_declares_*`/`drivers_expose_capability_states` 等
> 均已随 1c 删除；以 §1–§8 的表格（已同步到收口后的口径）为准。

当前测试基线：**1195 条**（带 `--opcua` 全量；不带 `--opcua` 为 1190 passed + 5 skipped，差值 5 条是需 `--opcua` 的回环验收）。1c 收口时是 542/537；子项目 2 补 MC 3E 后为 583/578，再把 MC 从站接进 `uic sim` 与示例配置后为 584/579，补 EtherNet/IP + CIP（codec/驱动/从站/回环/示例）后为 621/616，补 BACnet/IP 剩余能力后为 656/661，补 FINS（codec/驱动/从站/回环/示例）后为 697/692，补齐 EtherNet/IP + CIP 6 Wave（连接传输/批量/UDT/变量树/.acd/集成）后为 753/748，补 ADS/FINS/IEC104/Modbus 传输矩阵后为 867/862，Modbus 厂商地址映射（`profile` 8 档）后为 890/885，补三菱 A 兼容 1E 帧后为 918/913，补三菱计算机链接 1C 帧（格式 1）后为 953/948，补三菱 1C 帧格式 4（`frameFormat`）后为 971/966，补西门子 Fetch/Write（`siemens-fetch-write`）后为 1021/1016，补三菱 A 兼容 1E ASCII 后为 1049/1044，补三菱 iQ-R 4E（`mitsubishi-mc-4e`）后为 1076/1071，补欧姆龙 CIP（`omron-cip`）后为 1097/1092，补欧姆龙 Host Link（`omron-hostlink`）后为 1124/1119，补汇川计算机链接（`inovance-computer-link`）后为 1141/1136，补 AB DF1 全双工（`ab-df1`）后为 1162/1157，补西门子 PPI（`siemens-ppi`）后为 1195/1190，见 [testing.md](testing.md)。

  本轮（子项目 2）新增 33 条西门子 PPI 用例（`ppi/*`：codec 21 条 + 伪终端/TCP 回环 12 条），全绿；同一轮注册第 30 个协议 `siemens-ppi`——S7-200 的 PPI 编程口（RS-485 / 串口服务器），协议数 29 → 30，`contract/drivers_expose_registered_protocols` 的断言随之改。链路层 `68 LE LER 68 DA SA FC … FCS 16`（累加和 FCS、两段式事务 `E5` → 确认 → 数据帧），应用层复用 `Uic.Codec.S7`，V = area `0x84` + DB1、I/Q/M = `0x81/0x82/0x83`、AI/AQ = `0x06/0x07`（只字）。明细见 [testing.md](testing.md) 的「西门子 PPI 收口」小节与 [protocol-status.md](protocol-status.md) §2.13。

  本轮（子项目 2）新增 21 条 AB DF1 用例（`df1/*`：codec 15 条 + 伪终端/TCP 回环 6 条），全绿；同一轮注册第 29 个协议 `ab-df1`——AB 在 `ethernet-ip-cip` 之外的第二条路（SLC 5/03/5/04、MicroLogix 的 DF1 全双工通道），协议数 28 → 29，`contract/drivers_expose_registered_protocols` 的断言随之改。链路层 `DLE STX … DLE ETX` + BCC/CRC，应用层 `0F/A2` 读 / `0F/AA` 写、`N/B/F/T/C` 文件表寻址，数据区 `DCBA` 整段反转。明细见 [testing.md](testing.md) 的「AB DF1 收口」小节与 [protocol-status.md](protocol-status.md) §2.12。

  本轮（子项目 2）新增 17 条汇川 Computer Link 用例（`inovance-cl/*`：表/八进制/区间/黄金帧/驱动标签 13 条 + 伪终端串口回环 4 条），全绿；同一轮注册第 28 个协议 `inovance-computer-link`——同一套 1C 帧体换表（`X/Y` 八进制、位 `T`/`C` 裸字母、站号 `00`–`0F`、`pcNo` 固定 `FF`、缺省格式 4），协议数 27 → 28，`contract/drivers_expose_registered_protocols` 与 `mc/profile_resolves_registered_protocols` 的断言随之改。明细见 [testing.md](testing.md) 的「子项目 2：汇川 Computer Link」小节与 [protocol-status.md](protocol-status.md) §2.5。
  本轮（子项目 2）新增 27 条欧姆龙 Host Link 用例（`hostlink/*`：外壳/FA/C-Mode 编解码 10 条 + 配置 2 条 + 从站 5 条 + 主站↔从站真 TCP 回环 8 条 + 伪终端串口回环 2 条），全绿；同一轮注册第 27 个协议 `omron-hostlink`——同一套 ASCII 外壳两种负载（`mode=fins` 的 `FA` 帧走直连四字节头 FINS，`mode=cmode` 的 `RR/RD/WR/WD` 只有 CIO/DM 字访问），协议数 26 → 27，`contract/drivers_expose_registered_protocols` 的断言随之改。明细见 [testing.md](testing.md) 的「子项目 2：欧姆龙 Host Link」小节与 [protocol-status.md](protocol-status.md) §2.8.1。
  本轮（子项目 2）新增 36 条 FINS 用例（`fins/*`：codec/地址/配置 14 条 + 从站 6 条 + 主站↔从站回环 15 条 + `uic sim` 端到端 1 条），全绿；同一轮把 `fins` 从站接进 `uic sim` 与示例配置（TCP/UDP 两条通道各一台设备），并把 `/api/v1/drivers` 的协议数断言从 10 改为 11。明细见 [testing.md](testing.md) 的「子项目 2：FINS 主站」小节。
  本轮（子项目 2）新增 37 条 EtherNet/IP + CIP 用例（`eip/*`：纯函数黄金帧 19 条 + 从站 3 条 + 主站↔从站回环 15 条），全绿；同时给从站补了会话句柄校验（注销后旧句柄回 `0x0064` InvalidSessionHandle），并新增 `examples/eip-cip-loopback.json`。明细见 [testing.md](testing.md) 的「子项目 2」小节。
  本轮（子项目 3）新增 56 条 EtherNet/IP + CIP 补齐用例：`eip/*` 从 37 增至 83（+46，连接传输黄金帧、批量/位寻址、UDT 模板与结构体、在线变量树与身份、从站批量分片/掩码/变量树、驱动真 TCP 回环），新增 `acd/*` 5 条（`.acd` 离线工程解析）与 `value_struct/*` 5 条（结构体值模型）；全绿。明细与 4 条扰动见 [testing.md](testing.md) 的「子项目 3」小节。
  上一轮（子项目 2）新增 42 条 MC 3E 与地址十六进制用例并全部通过（含 `uic sim` 端到端 `mc/sim_mode_demo_config_reads_every_point`），明细见 [testing.md](testing.md) 的「子项目 2」小节。
  上一轮补的是 **OPC UA 写计数器的 Prometheus 导出**一处
  **文档点名、此前零断言**的缺口：FR-OPS-05 明列 `uic_opcua_writes_total` / `uic_opcua_write_failures_total`
  「OPC UA...有序列」，`GatewayRuntime` 也特意把 `OpcUaServer` 暴露出来注释「能被断言」——但两条 gauge 的
  **导出值**此前零断言：`opcua/anonymous_session_read_write_subscribe` 只断言了 node manager 内部的
  `Writes`/`WriteFailures`（没经过 `/api/v1/metrics`），`contract/metrics_export_runtime_series` 用的默认宿主
  根本没起 OPC UA 服务端、那两条序列压根不出现。`RegisterGauges` 里 `() => _opcUa?.NodeManager.Writes ?? 0`
  的接线写错（系列名打错、绑到别的字段、硬编码、或整个没注册），抓取端照样拿得到旧名、用例全绿，而看板
  「有人在写」永远是 0。在既有端到端用例里写两次之后渲染真实注册表、断言两条 gauge 各以自身计数器的真值
  出现在文本里（`uic_opcua_writes_total`=2、`uic_opcua_write_failures_total`=0）。两条断言各绑一条独立的
  gauge 注册（`Writes` / `WriteFailures`），分别扰动：writes 的 gauge 硬编码成 0 → FAIL
  `expected <2>, got <0>`；failures 的 gauge 误绑到 `Writes` → FAIL `expected <0>, got <2>`；各自独立 FAIL，
  恢复后单跑约 12 s PASS。基线仍 524（带 `--opcua` 全量：524 passed；不带 `--opcua`：520 passed + 4 skipped）。

  上一轮（524 条、**新增 1 条** `config/diff_reports_element_level_changes_inside_arrays`）。
  全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是**配置差异对比的数组元素级路径**一处
  **文档点名、此前零断言**的缺口：FR-CFG-09 承诺 diff 是「字段级路径：点号连字段、数组用 `[i]`」，但
  `diff_finds_changed_added_removed` 只在顶层验证（整个 devices 数组、某个渠道名字段），
  `diff_text_is_readable` 只看得到 `~` 一处——两处都没碰过「数组**内部某个元素的某个字段**变了」这条最常见的审阅
  路径（改一台设备的一个点位地址、通道改个 host），也没验证过 `+`/`-` 两个前缀。把 `Walk` 的数组分支改成
  集合语义（整段重排成一个 `changed`），配置审阅照样「能跑」，但 diff 退化成「整个 devices 数组变了」，看不出
  具体哪台设备哪个字段。新增 `config/diff_reports_element_level_changes_inside_arrays`：造三处改动——
  设备元素标量字段（`devices[1].name` changed）、嵌套数组元素字段（`devices[0].points[0].dataType` changed）、
  数组末尾新增整点位（`devices[0].points[4]` added），断言 diff 精确到这三条元素级路径，且 DiffText 里新增行
  以 `+ ` 开头、修改行以 `~ …: … -> …` 开头。四处各绑一条独立表达式分别扰动——把数组分支整段化 →
  `devices[1].name` 那条红（退化成整个数组）；added 的 `+ ` 前缀写成 `~ ` → DiffText 的
  `+ devices[0].points[4] = ` 那条红；changed 的 `~ …:` 分隔写成 `~ …=` → DiffText 的
  `~ devices[1].name: … -> …` 那条红；恢复后 336 ms PASS。分组 `config/*` 23、总基线 524
  （带 `--opcua` 全量：524 passed；不带 `--opcua`：520 passed + 4 skipped）。

 上一轮（523 条、**不新增用例、加固既有矩阵** `config/rejects_twenty_invalid_shapes`，追加 5 条 MQTT 主题/命令主题的静态校验规则）。
  **文档点名、此前零断言**的规则：configuration.md §mqtt :631-643、:750 明列——数据通道主题必须含 `{device}` 与 `{point}`、
  且以 `topicPrefix` 开头或含 `{site}`；命令主题不得含 `{device}`/`{point}`（命令是逐站点的）；命令结果主题必须与命令主题不同；
  另设「设了密码却没有用户名时无意义」。但 `ModelValidator` 里这一批 `northbound.mqtt.*` 规则此前只测了 `qos` 一条，
  主题模板写错会让不同设备的点位渲染到同一条主题上互相串数据、命令主题写错会让每条设备订阅到同一条命令流把别的设备的命令也执行了——
  全是评审阶段就该拒、且能精确定位到字段路径的判据。把五条各加进 `config/rejects_twenty_invalid_shapes` 矩阵（只测「缺 `{point}`」与
  「既不在前缀又无 `{site}`」两个方向、省略「缺 `{device}`」这个对称的 OR 另一侧），逐条各自扰动、各自独立 FAIL，恢复后 225 ms PASS。
  分组 `config/*` 22（不新增用例）、总基线 523（带 `--opcua` 全量：523 passed；不带 `--opcua`：519 passed + 4 skipped）。
 
 本轮新增 `config/diff_reports_element_level_changes_inside_arrays`（524 条）。
 全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是**配置差异对比的数组元素级路径**一处
 **文档点名、此前零断言**的缺口：FR-CFG-09 承诺 diff 是「字段级路径：点号连字段、数组用 `[i]`」，
 但 `diff_finds_changed_added_removed` 只在顶层验证（整个 devices 数组、某个渠道名字段），
 `diff_text_is_readable` 只看得到 `~` 一处——两处都没碰过「数组**内部某个元素的某个字段**变了」这条最常见的审阅
 路径（改一台设备的一个点位地址、通道改个 host），也没验证过 `+`/`-` 两个前缀。把 `Walk` 的数组分支改成
 集合语义（整段重排成一个 `changed`），配置审阅照样「能跑」，但 diff 退化成「整个 devices 数组变了」，看不出
 具体哪台设备哪个字段。新增 `config/diff_reports_element_level_changes_inside_arrays`：造三处改动——
 设备元素标量字段（`devices[1].name` changed）、嵌套数组元素字段（`devices[0].points[0].dataType` changed）、
 数组末尾新增整点位（`devices[0].points[4]` added），断言 diff 精确到这三条元素级路径，且 DiffText 里新增行
 以 `+ ` 开头、修改行以 `~ …: … -> …` 开头。四处各绑一条独立表达式分别扰动——把数组分支整段化 →
 `devices[1].name` 那条红（退化成整个数组）；added 的 `+ ` 前缀写成 `~ ` → DiffText 的
 `+ devices[0].points[4] = ` 那条红；changed 的 `~ …:` 分隔写成 `~ …=` → DiffText 的
 `~ devices[1].name: … -> …` 那条红；恢复后 336 ms PASS。分组 `config/*` 23、总基线 524
 （带 `--opcua` 全量：524 passed；不带 `--opcua`：520 passed + 4 skipped）。

 上一轮（523 条、**新增 1 条** `config/migrates_mqtt_broker_to_host_and_port`）。
 全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是配置迁移里 `northbound.mqtt.broker`（`tcp://host:port`）
 → `host`/`port` 这一条**文档点名、零断言**的映射：configuration.md §旧配置迁移 的映射表明列它，`ConfigMigrations.SplitBroker`
 干三件事——去掉 `scheme://` 前缀、把 `:port` 拆成端口、再由迁移块删掉旧的 `broker` 键。但 `config/migrates_v0_legacy_shapes`
 覆盖了其余六条映射、唯独没带 mqtt.broker（追溯表 :1365 却写成「逐项断言迁移结果」，把这条没测的也说成了已测），这三处此前零断言。
 拆错任何一处都静默：前缀没去掉 → host 变成 `tcp:`；端口没从 host 里分开或写死成默认 → 连接打错 broker；旧键没删 →
 迁移后再序列化同时带 `broker` 与 `host`，下游解析歧义。新增 `config/migrates_mqtt_broker_to_host_and_port`：迁移一份带
 `northbound.mqtt.broker: "tcp://mqtt.example.com:8883"` 的 v0 配置，三条断言各绑一处操作——① host 是裸主机名（去 scheme +
 拆端口；删去 scheme → `expected <"mqtt.example.com">, got <"tcp:">`）；② port 是非默认的 8883（把端口写死成默认 1883 →
 `expected <8883>, got <1883>`，此时 host 仍正确，故这条独立于 host 断言）；③ 旧 broker 键被删（删掉 `mqtt.Remove("broker")` →
 旧键残留）。三处分别扰动、各自独立 FAIL，恢复后 PASS。分组 `contract/*` 111、`config/*` 22、总基线 523（带 `--opcua` 全量：
 523 passed；不带 `--opcua`：519 passed + 4 skipped）。

 上一轮（522 条、**新增 1 条** `contract/health_faulted_outranks_degraded`）。
 全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是**顶层健康状态「故障优先」**这条聚合规则的一处**零断言**的缺口：
 northbound-api.md :256-259 明写「资源告急不会把已经 faulted 的设备状态掩盖成 degraded——故障优先」，
 `Scheduler.Health` 里就是一行 `status = faulted > 0 ? "faulted" : degraded > 0 ? "degraded" : "ok"`（:354）。既有健康用例
 只测过「纯资源告急 → degraded」（`contract/resource_pressure_degrades_health`，无 faulted 设备参与）与「健康 → ok」；
 `contract/health_state_buckets_split_by_runtime_state` 只断言了 devices 四个桶、从没看顶层 status。把三元的两个分支对调，
 一台彻底挂掉的设备会被报成「只是降级」，告警级别差一档——「有一台坏了」与「有一台不太顺」是两回事，而这条优先级此前**零断言**。
 关键坑：顶层 `degraded`/`faulted` 数的是 `DeviceViews()` 里处于 `Degraded`/`Connecting` 与 `Faulted` 的设备，与 `$resources`
 那块独立；单靠资源告急进不了这两个计数（对调三元不会改变结果，测不到「故障优先」）。新增 `contract/health_faulted_outranks_degraded`：
 照 `contract/health_state_buckets_split_by_runtime_state` 的布局造真实运行态——`fault=bad` + `failureThreshold=1000` 让一台稳定停在
 degraded、`fault=bad` + `failureThreshold=1`（`RecoverInterval` 取 30s，让故障态稳定停住而非默认短间隔下高频进 Connecting 抖动）
 让一台首次失败即 faulted，两个**设备来源**同时到场；轮询直到 health 里 faulted 计数 >= 1，同一采样里断言 degraded 也 >= 1
 （排除「只有 faulted」的平凡情形）且顶层 status 为 faulted。把三元对调（degraded 优先）→ 该采样里 status 变 degraded，实测
 `expected <"faulted">, got <"degraded">`；恢复后 PASS。分组 `contract/*` 111、总基线 522（带 `--opcua` 全量：522 passed；不带 `--opcua`：518 passed + 4 skipped）。

 上一轮（521 条、**新增 1 条** `contract/auth_login_missing_credentials_is_a_client_error`）。
 全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是**登录缺字段**这条契约的一处**文档遗漏 + 零断言**的缺口：
 northbound-api.md :181 只列了 401 `auth.invalid_credentials`（用户名或口令不对），但登录端点在 `AuthService.Login` 里还有一条
 兄弟判据——用户名或口令**为空**时返回 400 `auth.missing_credentials`，此前既没写进文档也没有任何用例断言。两者语义与后果都不同：
 缺字段是「请求本身不成立」，该在 `CheckPassword` 之前就挡下，不记失败登录、不占失败计数（撞锁那条 429 链路）；一旦护栏被删，
 空字段会落到 `CheckPassword` → default 分支 → 401，于是一次「忘了填用户名」的手滑被当成一次撞库失败，白占一条失败计数、帮着把账号锁了。
 新增 `contract/auth_login_missing_credentials_is_a_client_error`：缺用户名、缺口令各断言一次 400 + `auth.missing_credentials`。
 两条共用同一个 `||` 分支、但各自能抓不同的「只校验一个字段」回归——只查用户名 → 空口令漏过去变 401（`expected <BadRequest>, got <Unauthorized>`），
 只查口令则相反。分别扰动、各自独立 FAIL，恢复后 1.8s PASS。分组 `contract/*` 110、总基线 521（带 `--opcua` 全量：521 passed；不带 `--opcua`：517 passed + 4 skipped）。

 上一轮（520 条、**新增 1 条** `contract/template_rejects_device_id_collisions`）。
 全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是**模板实例化设备 id 撞车**这条契约的一处**部分断言**的缺口：
 northbound-api.md :727 明写「`apply: true` 时，实例化出的设备 id 与现有设备冲突会被拒（422），不会静默覆盖」。
 但既有 `contract/template_instantiates_and_applies_devices` 只校验了「再 apply 一次返回 422」这个**状态码**——
 而 422 同样匹配泛化的 `config.invalid`：把撞车护栏整段删掉、让候选配置落到 `ModelValidator` 的「duplicate device id」分支，
 返回的仍是 422，状态码断言照常通过，但错误从「模板实例化的专属诊断」退化成「配置校验的泛泛重复」，
 调用方再也无法按 code 区分是哪类问题、更拿不到 `device.id` 这个精确定位。另一条撞车路径——同一次请求里两个实例渲染出同一个
 id——此前**零断言**（连预览都会带着重复 id 混过去）。新增 `contract/template_rejects_device_id_collisions`：
 两条路径都钉死 code = `template.invalid_instance` + 问题点 `device.id`——① 两实例同 id（`apply:false` 预览）→ 422；
 ② `apply:true` 撞现有设备 v1 → 422。分支①删掉重复检测块 → `expected <UnprocessableEntity>, got <OK>`；
 分支②删掉撞现有设备块 → `expected <"template.invalid_instance">, got <"config.invalid">`。两条分别扰动、各自独立 FAIL，
 恢复后 2.1s PASS。分组 `contract/*` 109、总基线 520（带 `--opcua` 全量：520 passed；不带 `--opcua`：516 passed + 4 skipped）。

 上一轮（519 条、**新增 1 条** `contract/write_body_guards_are_client_errors`）。
 全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是**写请求体三道客户端错误护栏**的一处**文档遗漏 + 零断言**的缺口：
§写入 只点名了 `request.invalid_json`（坏语法，`contract/malformed_write_body_is_a_client_error` 已钉住），但同一个 `ReadWriteBodyAsync`
还有三处「客户端送错东西 = 400，网关不背锅」的判据，此前 doc 不提、用例不测——它们各自对应一条会把客户端错误报成网关故障（或放行）的风险：
① 空请求体：去掉 `string.IsNullOrWhiteSpace(body)` 守卫，空串会落到 `JsonDocument.Parse("")` 抛 `JsonException`，code 退化成
`request.invalid_json`（同一件事换个名字，客户端无法区分「我发了空体」还是「我语法写坏了」）；② 单点 `value` 解不出（JSON `null`）：
去掉 `?? throw request.invalid_value`，`null` 会作为 `DataValue` 带进执行路径，最终 NRE 冒到兜底 catch → **500**，正是 500 专指
「网关自身故障」最不该出现的地方；③ 一次批量超过 100 条：这是防止一个请求把整台设备的点表一次性塞满的资源护栏（与 `limit` 1..1000、
SSE 50 路同类），此前既没写进 doc 也没有用例，把 `> 100` 放宽到 `> 1000` 就等于拆掉护栏。新增 `contract/write_body_guards_are_client_errors`：
空体 → 400 `request.empty_body`、null 值 → 400 `request.invalid_value`、101 条批量 → 400 `request.too_many_writes`，三处不同分支分别扰动：
去掉空体守卫 → `expected <"request.empty_body">, got <"request.invalid_json">`；去掉 null 守卫 → `expected <BadRequest>, got <InternalServerError>`；
上限放宽到 1000 → `expected <BadRequest>, got <OK>`。三条独立 FAIL、恢复后 1.9s PASS。
分组 `contract/*` 108、总基线 519（带 `--opcua` 全量：519 passed；不带 `--opcua`：515 passed + 4 skipped）。

 上一轮（518 条、**新增 1 条** `contract/list_limit_is_capped_and_defaults`）。
 全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是**列表分页 `limit` 的上限与缺省值**这条 API 契约的一处**零断言**的缺口：
northbound-api.md :493 明写「列表查询支持 `limit`（1..1000，默认 100）」。这是防止一次拉爆整表的护栏：去掉上限，一个
`limit=99999999` 就能把整张点表 / 整本审计塞进单个响应（内存 + 传输双爆）；改错缺省值，客户端不传 `limit` 时拿到的页大小会悄悄漂。
但既有分页用例只传 `limit=1/2/100` 验证「截断生效」与游标，从没探过「超过 1000 会被夹到 1000」「不传是 100」「传 0/负数落回 100」。
三个行为来自三处不同代码——`ParseInt(http.Request.Query["limit"], 100)` 的缺省、`ClampLimit` 里的 `limit <= 0 ? fallback`、以及
`Math.Min(limit, max)`——可分别扰动。新增 `contract/list_limit_is_capped_and_defaults`：造 1001 个点位（多到足以把「夹到 1000」
「缺省 100」与「返回全部 1001」区分开，设备停用以免采集），三条断言各绑一处：① `limit=99999` 只返回 1000 条且 `total=1001`
（去掉 `Math.Min` → `expected <1000>, got <1001>`）；② 不传 `limit` 返回 100 条（把缺省改成 7 → `expected <100>, got <7>`）；
③ `limit=0` 返回 100 条（把 `limit <= 0` 改成 `limit < 0` → `expected <100>, got <0>`）。三条分别扰动、恢复后 2.2s PASS。
分组 `contract/*` 107、总基线 518（带 `--opcua` 全量：518 passed；不带 `--opcua`：514 passed + 4 skipped）。

 上一轮（517 条、**新增 1 条** `contract/role_change_revokes_existing_sessions`）。
 全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是**改角色立刻踢掉旧会话**这条账号契约的一处**零断言**的缺口：
northbound-api.md :110-112 明写「`PUT` 停用账号或改角色同样会撤销其会话——权限变更不能等 12 小时自然过期」。停用那半边由
`auth/disabled_user_loses_sessions` 在服务层钉住（`Resolve` 见到 `!Enabled` 就吊销），但「改角色」是**独立**的一条分支：
`Resolve` 每次请求都按 `user.Role` 重算权限，所以改角色**不**靠 `Resolve` 吊销——只有 `PUT` 里那句 `user.Role != before.Role`
才会删掉旧 token。删掉它，被改角色（尤其是降级）的账号旧会话仍是一条有效登录、能继续用 12 小时；配合前端缓存，现场表现为
「权限已经改了、那个人还能点」。新增 `contract/role_change_revokes_existing_sessions`：建一个带有效会话的账号，管理员只改角色
（保持启用）后同一 token `/auth/me` 变 401；把条件里的 `|| user.Role != before.Role` 删掉 → `expected <Unauthorized>, got <OK>`，
恢复后 PASS。分组 `contract/*` 106、总基线 517（带 `--opcua` 全量：517 passed；不带 `--opcua`：513 passed + 4 skipped）。

 上一轮（516 条、**新增 1 条** `contract/reset_password_without_password_generates_and_revokes`）。
 全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是**重置口令（不带新口令）生成一次性口令 + 旧会话作废**这条账号契约的一处
**部分断言**的缺口：northbound-api.md :92 把 `POST /api/v1/users/{id}/reset-password` 描述为「重置为一次性临时口令」，:110 又写
「新建**或重置**口令时，`temporaryPassword` 只返回这一次，账号同时被标记为必须改密，该用户的所有旧会话立即作废」。但此前只断言了
「新建」那半边：`contract/auth_users_require_manage` 用 `{}` 建号并检查 `temporaryPassword`；重置那半边两个用例都带显式口令
（`contract/user_create_rejects_invalid_id` 的弱口令分支、`contract/account_changes_are_audited`），于是「重置不带口令 → 生成临时口令 /
旧会话作废」零断言。若把重置的 `generated ? password : null` 改成恒 `null`，管理员既拿不到口令、用户又不知道新口令，重置等于把账号锁死；
若删掉 `auth.Sessions.RevokeUser(id)`，被重置（可能因口令泄露）的用户旧会话仍能继续用——正是重置最该防的场景。新增
`contract/reset_password_without_password_generates_and_revokes`：建一个带有效会话的账号，管理员用 `{}` 重置，三条断言各绑一条独立分支
（① 响应 `temporaryPassword` 非空；② 重置后旧会话 `/auth/me` 变 401；③ 用临时口令登得进去且 `mustChangePassword=true`），逐条扰动分别
FAIL（置空 → 第一条；删 `RevokeUser` → `expected <Unauthorized>, got <OK>`；`mustChange:false` → `expected <True>, got <False>`）。分组
`contract/*` 105、总基线 516（带 `--opcua` 全量：516 passed；不带 `--opcua`：512 passed + 4 skipped）。

 上一轮（515 条、**新增 1 条** `config/migration_preserves_unknown_sections`）。
 全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是**升级迁移保留未知段落**这条配置契约的一处
**文档点名、零断言**的缺口：configuration.md §旧配置迁移 :990 明写「迁移不删字段以外的东西：`northbound.webhook`
这类当前版本还不支持的段落原样保留、只是被忽略，等它们变成正式功能时再读，避免『升级即丢数据』」。既有迁移用例
（`config/migrates_v0_legacy_shapes`、`config/migration_is_explicit_and_versioned`）只查被搬走的旧字段与被删的旧键，
从不验证「不认识的段落还在不在」。这条最容易被「顺手清理」：只要有人把 `ConfigMigrations.Upgrade` 改成经强类型
`ConfigDocument` 往返（与 `ConfigStore.Parse→Save` 同一套），`ConfigDocument` 不认识 `webhook`，往返即静默丢弃——
用户为将来版本写的段落一次迁移就没了，正是文档要防的「升级即丢数据」。新增 `config/migration_preserves_unknown_sections`：
输入含旧字段 `server.listen` 与未知段落 `northbound.webhook{url,retries}`，断言迁移后 `webhook` 连同内容整份还在
（被删、或只剩空壳都算回归）。扰动实测——迁移末尾只保留认得的 `northbound` 键（`rest`/`mqtt`/`opcUa`）时 webhook
被删，断言立刻红（`an unknown section survives migration with its content intact`）。分组 `config/*` 21、总基线 515
（带 `--opcua` 全量：515 passed；不带 `--opcua`：511 passed + 4 skipped）。

 上一轮（514 条、**新增 1 条** `contract/password_change_audit_event_records_who_changed_it`）。
 全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是**改密成功也留痕**这条审计契约的一处
**文档点名、零断言**的缺口：northbound-api.md §审计 :835 把「`auth.login`（成功与失败）、`auth.logout`、
`auth.password_changed`」三者并列点名，`auth.failed` 与 `auth.logout` 已各有断言（`contract/audit_denies_are_recorded`、
`contract/auth_logout_revokes_session`），唯独 `auth.password_changed` 挂在这个点名句上却**零断言**——这是挂错地方：
改密是最敏感的自服务动作，它吊销该账号所有会话、删掉磁盘初始口令文件，成功路径既无错误码也无异常，删掉端点里
那行 `WriteAudit(ctx, http, "auth.password_changed", "ok")`，端点照样返回 200、会话照常吊销、文件照常删除，
`contract/auth_login_forces_password_change` 全程绿，而「谁改了自己的口令」这条问责证据会静默消失。
新增 `contract/password_change_audit_event_records_who_changed_it`：用真实 operator 账号（`SignInAsAsync` 建号并
首次改密，actor 才是真实账号 id）再显式改一次口令，然后查 `?action=auth.password_changed`（显式宽窗 from=2000
&to=2100），最新一条必是这次改密、actor 是改密者、result=ok。删掉那行审计 → 查询 `got 0`；把 actor 写成
`anonymous` → `expected <"passworduser">, got <"anonymous">`，两向各 FAIL。分组 `contract/*` 104、总基线 514
（带 `--opcua` 全量：514 passed；不带 `--opcua`：510 passed + 4 skipped）。

 上一轮（513 条、**新增 1 条** `contract/account_changes_are_audited`）。
 全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是**账号变更留痕**这条审计契约的一处
**文档点名、零断言**的缺口：northbound-api.md §审计 :842 明写「`user.create` / `user.update` /
`user.reset_password` / `user.delete`：账号变更本身必须留痕」，FR-OPS-02 与可观测段也把「账号变更都落
NDJSON」列为契约——这是账号目录唯一的问责线（谁开的号、谁改的、谁重置的口令、谁删的）。但四条此前零断言：
`contract/auth_users_require_manage` 把增删改都走了一遍，却只断言操作成功与副作用，从不查审计。删掉端点里
任一条 `WriteAudit(ctx, http, "user.*", …)`，账号操作照样成功、那条用例照样绿，而对应变更在审计里彻底消失。
新增 `contract/account_changes_are_audited`：用真实管理员账号（`SignInAsAsync` 建 admin，actor 才是真实
账号 id）对被操作账号依次建号 / 改名 / 重置口令 / 删号，四条断言各查一条 `action+target`，逐条扰动分别 FAIL
（删 user.create / user.update / user.reset_password / user.delete 各自的 WriteAudit → 对应查询 0 条）；改名的
before/after 明细还额外钉住「审计记下了改成了什么」，把 before/after 显示名对调 → `expected <"Target One">,
got <"Renamed Target">`。分组 `contract/*` 103、总基线 513（带 `--opcua` 全量：513 passed；不带 `--opcua`：509 passed + 4 skipped）。

 上一轮（512 条、**新增 1 条** `contract/login_audit_event_records_who_logged_in`）。
 全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是**登录成功也留痕**这条审计契约的一处
**文档点名、成功路径零 HTTP 断言**的分支：FR-OPS-04 与 northbound-api.md §认证 :835 都把「登录成功也写一条
`auth.login`/`ok`/`actor=账号id`」列为契约，与失败登录（`auth.login`/`denied`/`actor=anonymous`，由
`contract/audit_denies_are_recorded` 钉住）成对构成「谁成功登录了」这个最基础的追责证据。但成功分支此前
零断言：删掉端点里那行 `ctx.Audit?.Write("auth.login","ok",…)`，登录照样返回 token、`audit_denies_are_recorded`
照样绿，而「审计里能看到某账号成功登录」会静默失效。新增 `contract/login_audit_event_records_who_logged_in`：
用真实 operator 账号（`SignInAsAsync` 建号并登录）造一条成功登录，再查 `?action=auth.login&result=ok&actor=账号id`
只应剩这一条。删掉成功登录那行审计 → 查询 0 条，断言红（实测 `got 0`）。分组 `contract/*` 102、总基线 512
（带 `--opcua` 全量：512 passed；不带 `--opcua`：508 passed + 4 skipped）。

 上一轮（511 条、**新增 1 条** `contract/version_content_loads_the_requested_historical_config`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是 `GET /api/v1/config/versions/{id}` 一处**文档点名、
成功路径零 HTTP 断言**的端点：northbound-api.md §配置 :871 把它列为「某个版本的完整内容」，但既有用例只打过
`versions/nope` 的 404（`contract/unknown_config_version_returns_not_found`），从没取过真实存在的版本。把处理器里的
`LoadVersion(id)` 换成「总是返回当前版本」，或让响应永远回某一固定版，都能 200 通过；控制台配置页「查看/对比历史版本」
正是靠它，一旦静默返回当前配置，运维以为在看旧版、实际看到的是正在跑的那版，回滚决策就建立在错误前提上。新增
`contract/version_content_loads_the_requested_historical_config`：造两版（只改 `description`、不碰设备避免热更新），
分别按 id 取回。三条断言各绑一条独立表达式，分别扰动分别 FAIL：① 响应里的 `version` 回显请求的 id（写死 `"wrong"` →
`expected <"v0388…">, got <"wrong">`）；② 取**旧**版拿到旧描述、不是当前（`LoadVersion(id)` 换成 `CurrentConfig` →
只有这条红，`got <"contract tests v2 marker">`）；③ 取**新**版拿到新描述、不是固定旧版（换成 `Versions().Last()` →
只有这条红，`got <"contract tests">`）。分组 `contract/*` 101、总基线 511（带 `--opcua` 全量：511 passed；不带 `--opcua`：507 passed + 4 skipped）。

上一轮（510 条、**新增 1 条** `contract/diagnostics_network_checks_tcp_dns_and_connect`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是诊断端点 `/api/v1/diagnostics/network` 的 **tcp 分支**
（`dnsOk` / `tcpOk`）一处**文档点名、此前被主动绕开**的分支：上一轮给 serial 分支补了断言，却把 tcp 分支写成「依赖真实网络、
未做自动断言」。这个判断可以绕开——DNS 与 TCP 探测都能用**回环 + 真实监听器 + 必然解析失败的主机名**完全确定地造出，不依赖
外网。两个字段各有「成功 / 失败」两侧，任何一侧写成常量都会被另一侧抓出来，而既有用例只覆盖设备/通道解析，tcp 分支此前零断言。
新增 `contract/diagnostics_network_checks_tcp_dns_and_connect`：三条 tcp 通道各钉一个分支（设备设 `Enabled=false`，只让端点的
探测去连，调度器不掺和）——`tcp-live`（host=127.0.0.1 + 真实监听端口 → `dnsOk=true`、`tcpOk=true`）、`tcp-dead`（127.0.0.1 +
先绑定再释放的端口 → `tcpOk=false`，连接被拒）、`tcp-nodns`（单个超长标签的非法主机名 → `dnsOk=false`）。四条断言各绑一条
独立表达式，分别扰动分别 FAIL：`dnsOk` 写死 false → `expected <True>, got <False>`；`tcpOk` 写死 false →
`expected <True>, got <False>`；TCP catch 的 false 改 true → `expected <False>, got <True>`；DNS catch 的 false 改 true →
`expected <False>, got <True>`。分组 `contract/*` 100、总基线 510（带 `--opcua` 全量：510 passed；不带 `--opcua`：506 passed + 4 skipped）。

上一轮（509 条、**新增 1 条** `contract/health_points_split_good_stale_bad`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是健康检查 `/api/v1/health` 的 **点位质量三向聚合**
一处**文档点名、零断言**的维度：northbound-api.md §健康 :236 的示例把点位拆成 `points.total/good/stale/bad`，
`Scheduler.Health` 里是三条独立表达式——good = `Quality == Good`、stale = `Quality == Stale`、bad = `Quality is not (Good or Stale)`。
但既有健康用例只断言设备分桶，`points` 这三个质量桶**全测试套件零断言**：把 stale 那行写成 `== Good`、或把 bad 的
`is not (Good or Stale)` 放宽成 `is not Good`（把 stale 也算进 bad），现有用例照样全绿，而看板从此分不清「确实坏」和「只是
没收到报文」。新增 `contract/health_points_split_good_stale_bad`：三种质量都用**真实数据源**造，不靠 seed——Good 用虚拟设备
（正常读回）；Bad 用 `fault=bad` 的虚拟设备（每次读都回 Bad）；Stale 只能来自「订阅了但从未收到报文」的南向设备，MQTT 驱动
在首条报文前报 Stale（虚拟驱动不产生 Stale）。三台设备各一个点位，先轮询缓存直到三种质量都出现过，再抓 `/health`。三条断言
各绑一条聚合表达式，分别扰动分别 FAIL：good 谓词改成 Uncertain → `expected <1>, got <0>`；stale 谓词改成 Uncertain →
`expected <1>, got <2>`。
（1c 质量 9→6 收口后，该用例改名为 `contract/health_points_split_good_bad`：`points` 只剩 good/bad 两桶，
MQTT 沉默点归 bad，并新增「响应中不再有 `stale` 键」断言——把 `stale` 桶加回去即 FAIL。）
分组 `contract/*` 99、总基线 509（带 `--opcua` 全量：509 passed；不带 `--opcua`：505 passed + 4 skipped）。

上一轮（508 条、**新增 1 条** `contract/diagnostics_network_checks_serial_port_existence`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是诊断端点 `/api/v1/diagnostics/network` 的 **serial 连通性检查**
一处**文档点名、此前被主动绕开**的分支：northbound-api.md §诊断 :1018 把该端点定义为「通道连通性检查」，但上一轮加入的
`contract/diagnostics_network_reports_channel` 只覆盖设备/通道解析，且注释里主动避开 serial 分支——理由写成「serial 的文件探测
依赖网络、不稳定」。这个判断对 tcp 的 DNS/连接成立，对 serial 不成立：串口的连通性判据就是「这个端口路径在不在」
（`exists = !string.IsNullOrEmpty(port) && File.Exists(port)`），用真实临时文件即可完全确定地钉住。也就是说端点唯一能在本机稳定
验证的「连通性检查」此前零断言：把 `File.Exists` 删掉或改成常量，端点会把不存在的串口报成「在」，运维照着去接一台根本不存在的
设备，而响应仍是 200。新增 `contract/diagnostics_network_checks_serial_port_existence`：配两条 serial 通道，一条指向真实创建的
临时文件（在）、一条指向从不创建的路径（不在）。三条断言各绑一处可独立扰动的表达式，分别扰动分别 FAIL：① `port` 字段回显配置
路径（把 `result["port"]` 置 null → `expected <…/present.tty>, got <null>`）；② 真实文件那条 `exists=true`（把 exists 恒设
false → `expected <True>, got <False>`）；③ 不存在路径 `exists=false`（把 exists 恒设 true → `expected <False>, got <True>`）。
分组 `contract/*` 98、总基线 508（带 `--opcua` 全量：508 passed；不带 `--opcua`：504 passed + 4 skipped）。

上一轮（507 条、**新增 1 条** `contract/audit_query_filters_by_actor`）。
northbound-api.md §审计 :791 明写查询参数 `actor`（账号 id、`api-token`（静态令牌）或 `anonymous`（认证失败））只返回该
执行者的记录，`AuditLog.Matches` 用一行 `OrdinalIgnoreCase` 比较落实它（:285）。但这个维度**全测试套件从未真正绑定**：
唯一发过 `actor=` 的 `contract/forbidden_audit_dedupes_by_actor_and_path` 只播种 `viewer4` 一个账号，删掉这行过滤它照样
返回 2 条——库里本来就只有 `viewer4` 的记录。删掉这行，端点会无视 `actor=`、把所有人都倒出来，而响应仍是 200，
「只看某个账号干过什么」这个最常用的追责视角静默失效。新增 `contract/audit_query_filters_by_actor`：用两个**不同**执行者
各写一次同一个点位，留下两条 `action=point.write`——静态 API Token（`Post` 默认带 `contract-token`）→ `api-token`；真实
operator 账号（`SignInAsAsync` 建号并登录，operator 角色含 `point.write`）→ 该账号 id。按账号过滤查询只应剩它那一条，既证明
**排除**了 api-token 的另一条、也证明**包含**了自己的记录；删掉 actor 过滤这一行 → 查询变成 2 条 FAIL
`got 2: operator-audit, api-token`。分组 `contract/*` 97、总基线 507（带 `--opcua` 全量：507 passed；不带 `--opcua`：503 passed + 4 skipped）。

上一轮（506 条、**新增 1 条** `contract/audit_query_filters_by_time_window`）。
northbound-api.md §审计 :789 明写查询参数 `from` / `to`（默认 `to-24h` / 现在，ISO-8601，带偏移自动转 UTC）划定时间窗，
`AuditLog.Matches` 里用一行闭区间比较 `entry.At < query.From || entry.At > query.To`（:283）落实它，但全测试套件从不传
`from`/`to`——把这一行删掉，端点会无视时间窗、把归档里的记录全倒出来，「查过去一小时谁改的」这种最常见用法静默失效、
响应仍是 200。新增 `contract/audit_query_filters_by_time_window`：先写一条真实 `point.write` 留痕（`At`≈现在），再用三个
窗口钉住两端——覆盖现在的窗口应返回这一条（防止把有效区间也筛掉）；落在写入之后的过去窗口（`to` 早于写入）应为空
（钉 `At>To` 上界）；落在写入之前的未来窗口（`from` 晚于写入）应为空（钉 `At<From` 下界）。三条断言各对应一处可独立扰动的
表达式，分别扰动分别 FAIL：让上界永假 → 只坏「过去窗口」`got 1`；让下界永假 → 只坏「未来窗口」`got 1`；让整行恒返回 false
（过度过滤）→ 只坏「覆盖窗口」`got 0`。时间窗都在同一天内，`MayContain` 的按日跳读不会掩盖结果。分组 `contract/*`
96、总基线 506（带 `--opcua` 全量：506 passed；不带 `--opcua`：502 passed + 4 skipped）。

上一轮（505 条、**新增 1 条** `contract/audit_query_filters_by_result_and_target`）。
northbound-api.md §审计 :785-795 的查询参数表列了 `result`（`ok` / `failed` / `denied`）与 `target`（`device/point`、
版本、被拒路径等），`AuditLog.Matches` 里各是一行独立的 `OrdinalIgnoreCase` 比较（:287 / :289）。但既有审计用例只
用过 `action`（偶尔一个 `actor`），`result` 与 `target` 全测试套件零 HTTP 断言——把这两行删掉，端点会静默返回全部记录，
「只看被拒/失败的动作」与「只看这台设备这台点位」两个合规视角就都失效，而响应仍是 200。新增
`contract/audit_query_filters_by_result_and_target`：一次批量写播种两条可区分记录——可写的 `temp`（result=ok、
target=`v1/temp`）与只读的 `ro`（result=failed、target=`v1/ro`）。两条查询各自只带一个过滤参数、互不牵连：
`?action=point.write&result=failed` 只应剩 ro，`?action=point.write&target=v1/temp` 只应剩 temp。删掉 result 过滤 →
第一条变 2 条 FAIL `got 2: v1/temp=ok, v1/ro=failed`；删掉 target 过滤 → 第二条变 2 条 FAIL（同上）。分组 `contract/*`
95、总基线 505（带 `--opcua` 全量：505 passed；不带 `--opcua`：501 passed + 4 skipped）。

上一轮（504 条、**新增 1 条** `contract/health_state_buckets_split_by_runtime_state`）。
northbound-api.md §健康 :233 的示例把设备按运行态拆成 `devices.collecting` / `degraded` / `faulted` 三个数，这是监控告警
「有几台在采、几台降级、几台整个挂了」的唯一来源；但既有健康用例只断言了外层 `status`、`resources`、`outbox` 与 `problems`，
`devices` 三个桶全测试套件零断言（Prometheus 的 `uic_devices_collecting` 只覆盖「全是采集中」这一种情形）。
把 `Scheduler.Health` 里三个 Count 的谓词写错——例如把 degraded 也数进 collecting、或把 faulted 恒置 0——现有用例都照常通过；
现场则表现为「三台设备全挂了，看板说零故障」。新增 `contract/health_state_buckets_split_by_runtime_state`：用三台虚拟设备造出三种
共存的确定运行态——正常设备 → collecting；`fault=bad` + `failureThreshold=1000`（每次读全坏但远未到阈值）→ 一直 degraded；
`fault=bad` + `failureThreshold=1` → 首次失败即 faulted。先轮询设备列表确认三台进入目标态，再抓 `/health`。四条断言对应
`Scheduler.Health` 四处独立汇总表达式（total/collecting/degraded/faulted），逐条扰动分别 FAIL：total 写死 2 → `expected <3>, got <2>`；
collecting 谓词改成 Connecting → `expected <1>, got <0>`；degraded 谓词改成 Connecting → `expected <1>, got <0>`；
faulted 谓词改成 Connecting → `expected <1>, got <0>`。分组 `contract/*`
94、总基线 504（带 `--opcua` 全量：504 passed；不带 `--opcua`：500 passed + 4 skipped）。

上一轮（503 条、**新增 1 条** `contract/point_view_exposes_config_fields`）。
northbound-api.md §设备与点位 :516-534 的单点示例点名了 `writable` / `deadband` / `deadbandMode` 三个「原样来自点位配置」的字段，
但既有 `contract/devices_and_points_are_listed` / `contract/point_write_to_readonly_is_rejected` 只断言了
value / quality / unit / seq / interval / effectiveInterval / rangeMin / rangeMax / count，这三个字段全测试套件零断言。它们是
「上位机按同一套死区规则自行过滤」与「只读点位必须画成不可写」的唯一数据源：`deadbandMode` 写死成 absolute，两端过滤窗口不一致，
网关没发的样本上位机以为还会来；`writable` 写死成 true，只读点位被画成可写、点下去才报 `point.not_writable`。
新增 `contract/point_view_exposes_config_fields`：用 `writable=false` + `deadband=5` + `deadbandMode=percent`（配 0..100 量程）的点位，
GET 单点后逐条断言。三条断言各自对应 `ToPointView` 采集分支一处独立表达式（:534/:535/:536），逐条扰动分别 FAIL：
`writable` 写死 true → `expected <False>, got <True>`；`deadband` 写死 0 → `expected <5>, got <0>`；
`deadbandMode` 写死 "absolute" → `expected <"percent">, got <"absolute">`。分组 `contract/*`
93、总基线 503（带 `--opcua` 全量：503 passed；不带 `--opcua`：499 passed + 4 skipped）。

上一轮（502 条、**新增 1 条** `contract/device_stats_report_success_rate_and_p95`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是设备列表一处**字段文档点名、零断言**的漂移：
northbound-api.md §设备与点位 :471 明写设备列表「含运行态、成功率、P95」，但既有 `contract/devices_and_points_are_listed` 只断言了
id / protocol / points 几项，`stats.successRate` 与 `stats.p95DurationMs` 全测试套件零断言。它们是控制台设备卡片上「健康度」与
「响应耗时」的唯一数据源：成功率写死成 1.0，一台一直在读失败的设备也会被画成满绿；P95 写死成 0，则「这台是不是变慢了」永远看不出。
新增 `contract/device_stats_report_success_rate_and_p95`：构造一台会失败一次的虚拟设备（`labels.fault=address` + `faultAt=1`，
地址错**不计入熔断**——见 `DeviceActor.Fail`，状态回到 collecting、链路继续读），于是 `readsFailed=1`、`readsTotal` 持续增长、
`successRate=(total-failed)/total<1`。三条断言各自可扰动：失败未被计数 → FAIL `the injected read failure is counted (total=79, failed=0)`；
成功率写死成 1.0 → FAIL `expected 0.8571, got 1`；P95 恒返回 0 → FAIL `p95DurationMs measures real read durations (got 0)`。
分组 `contract/*` 92、总基线 502（带 `--opcua` 全量：502 passed；不带 `--opcua`：498 passed + 4 skipped）。

上一轮（501 条、**新增 1 条** `contract/samples_published_counter_is_exported`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是「样本发布」指标一处**文档点名、零导出断言**的漂移：
architecture.md :208 与 FR-OPS-05 都把「样本发布」列为 `/api/v1/metrics` 的一条序列，但 `uic_samples_published_total` 此前
只在 `SampleFanout` 里自增、全测试套件零断言。它是「原始采样速率」与「按质量分布」的唯一数据源：序列缺失、`device`/`quality`
标签写错、或计数不走时，看板上的「每秒样本数 / 坏质量占比」要么是空的、要么是错的，而采集照常跑，没人会发现监控塌了。
关键点是 `SampleFanout.Publish` 在**没有 sink 时直接 return**（那是「样本没发出去」的正确语义），所以既有的无 sink 最小配置
用例 `contract/metrics_export_runtime_series` 里这条序列根本不出现——本轮必须开 journal 让它成为一个真实 outbox sink 才谈得上
断言。新增 `contract/samples_published_counter_is_exported`：三条断言各自可扰动——device 标签写死 → FAIL `is exported per device`；
自增量 1→0 → FAIL `reflects published samples (got 0)`；quality 标签写死 → FAIL `expected <"good">, got <"bad">`。分组 `contract/*`
91、总基线 501（带 `--opcua` 全量：501 passed；不带 `--opcua`：497 passed + 4 skipped）。

上一轮（500 条、**新增 1 条** `contract/audit_write_failures_metric_reports_degradation`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是审计降级指标一处**数据源有断言、指标导出零断言**的漂移：
northbound-api.md :852 与 configuration.md :821 都把「审计写失败」承诺成可观测——`uic_audit_write_failures` 变为非零、审计进入
降级直到进程重启；但既有 `audit/failed_writes_degrade_instead_of_throwing` 只断言了 `AuditLog.WriteFailures` 这个**数据源**，
没有证明它真的被导出成指标。指标名写错、漏注册、口径写死成 0，磁盘满了审计早已写不进去，看板却一直显示健康，等到要查
「谁改过配置」时才发现没有留痕。本轮新增 `contract/audit_write_failures_metric_reports_degradation`：把审计目录指到一个已存在的
普通文件（`CreateDirectory` 必然失败，与单元用例同一注入手法），走一次会留痕的 REST 写入（审计失败不阻断业务，仍返回 200），
再抓 `/api/v1/metrics` 断言 `uic_audit_write_failures >= 1`。非空验证把 gauge 写死成 `() => 0` → FAIL
「...（write=200, got 0）」，恢复后 2.5 s PASS。分组 `contract/*` 90、总基线 500（带 `--opcua` 全量：500 passed；不带 `--opcua`：
496 passed + 4 skipped）。

上一轮（499 条、**新增 1 条** `opcua/client_ignores_configured_credentials_and_stays_anonymous`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是 OPC UA 客户端身份一处**文档写死、零断言**的声明：
protocol-status.md §3.4 :251 明确写「身份：匿名（`UserIdentity` 空实例）。用户名/口令链路没有接进驱动，配置了也不会试图登录」，
但此前回环用例都以匿名身份连，没人证明过「即使配了用户名/口令，仍然走匿名」。本轮新增
`opcua/client_ignores_configured_credentials_and_stays_anonymous`：用设备标签配一组故意写错的 `username`/`password`，连上只提供
Anonymous 用户令牌的内置服务端，探活并读一个点，断言质量为 Good。为什么这能证明「没有试图登录」：内置服务端只公布 Anonymous
令牌档位，客户端一旦真的带用户名/口令登录，协议栈会报 `BadIdentityTokenInvalid: Endpoint does not support the user identity type
provided.`。非空验证把 `new UserIdentity()` 改成 `new UserIdentity("operator", <错口令>)` → FAIL 同一条错误，恢复后 5.4 s PASS。
分组 `opcua/*` 20、总基线 499（带 `--opcua` 全量：499 passed；不带 `--opcua`：495 passed + 4 skipped）。

上一轮（498 条、**新增 1 条** `contract/config_diff_requires_from_and_defaults_to_current`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是配置差异端点一处**参数语义零断言**的漂移：
northbound-api.md §配置 :869 把 `GET /api/v1/config/diff?from=&to=` 列为「两个版本的语义差异」，端点里 `from` 必填、
省 `to` 时默认取当前生效版本（`RestApi.Config.cs` :109-111）。此前两条都零断言：既有用例要么给全 `from`（脱敏那条省了
`to`，但从没看响应里的 `to`），要么拿一个不存在的 `from` 打 404。缺 `from` 若不拦，会一路走到 `LoadVersion(null)` 变成
404「版本不存在」——运维会以为自己版本号记错了，实际只是忘了带参数；省 `to` 若不默认到当前版本（比如默认成 `from`），
diff 永远返回空（版本和自己比当然没差异），「刚改了什么」就永远看不到。本轮新增
`contract/config_diff_requires_from_and_defaults_to_current`：先改一处 description apply 成新版本，再三条断言各自扰动——
① 删 `from` 守卫 → 400 变 404（`expected <BadRequest>, got <NotFound>`）；② 把码改成 `request.invalid` → 状态仍 400、
码断言失败（`expected <request.missing_parameter>, got <request.invalid>`）；③ `to` 默认改成 `from` → 响应 `to` 落到旧版本
（`expected <"v2ef…">, got <"v038…">`）。分组 `contract/*` 89、总基线 498（带 `--opcua` 全量：498 passed；不带 `--opcua`：
494 passed + 4 skipped）。

上一轮（497 条、**新增 1 条** `contract/outbox_pending_gauge_reflects_a_real_backlog`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是观测指标一处**文档点名、取值只钉了一半**的漂移：
architecture.md :208 把 `uic_outbox_pending` 列为「队列积压」的 gauge，但既有 `metrics_export_runtime_series` 只在**没有 sink**
时断言它导出 0——「永远是 0」恰好也能通过那条断言。积压口径写死成 0 时，盘上/内存里堆着几十万条没投出去的记录，看板却显示
队列已空，运维会以为下游只是慢、不会去查 broker/磁盘。本轮新增 `contract/outbox_pending_gauge_reflects_a_real_backlog`：
开 journal（它就是 outbox 的一个 sink）并把 flush 间隔调到 1 小时，让 outbox 循环启动时冲一次空队后长时间挂起，此后的正弦样本
只入队不投递、积压稳步上升；轮询 metrics 到 `uic_outbox_pending >= 1`。非空验证把 gauge 写死成 `() => 0` → FAIL
「uic_outbox_pending reports a real backlog instead of a hardcoded zero」（15 s 轮询超时判负），恢复后 1.8 s PASS。
分组 `contract/*` 88、总基线 497（带 `--opcua` 全量：497 passed；不带 `--opcua`：493 passed + 4 skipped）。
顺带修正 architecture.md 里 `/api/v1/logs` 一处**文档夸大的能力**：原文写「按级别、分类、设备过滤」，但端点把 `category`
硬编码为 null、HTTP 上并没有分类过滤，按实际改为「级别（最低级别）、设备、`limit`」。

上一轮（496 条、**新增 1 条** `contract/version_list_marks_the_current_one`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是配置版本列表一处**端点有点名、内容零断言**的漂移：
northbound-api.md §配置 :867 把 `GET /api/v1/config/versions` 列为「版本列表」，每项带一个 `current` 标记，控制台配置页
据此给当前生效版本打「当前」芯片、并只对非当前版本显示「回滚」按钮（`ConfigPage.BuildVersionRow`）。但既有用例只打过
`versions/nope` 的 404，从没看过真实列表。把 `current` 写死成 `true`，所有版本都显示「当前」、回滚入口全部消失（没人能
回滚）；写死成 `false`，当前版本也显示「回滚」，运营员可能把配置「回滚」到正在跑的那一版、白白触发一次热更新。本轮新增
`contract/version_list_marks_the_current_one`：启动后读当前版本、改一处 description apply 成新版本，再查列表；两条断言
各自对应一处独立分支——① 恰好一版被标 current（写死 true → `<1>, got <2>`）；② 被标的那版就是刚 apply 生效的版本号
（写死 false 或改成 `!= current` → `expected <"v24…">, got <"v03…">`）。分组 `contract/*` 87、总基线 496
（带 `--opcua` 全量：496 passed；不带 `--opcua`：492 passed + 4 skipped）。

上一轮（495 条、**新增 1 条** `contract/history_rejects_invalid_interval`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是历史查询 `interval` 参数一处**错误表说了、用例没真的断言**
的漂移：northbound-api.md §历史查询 :731 把 `interval` 列为时间桶参数、错误表 :173 把坏参数归 400 `request.invalid_parameter`，
但既有历史用例只发过合法 interval（或根本不传），两条独立分支此前零断言。① 非 duration 格式（`interval=abc`）：端点把
`DurationConverter.Parse` 抛的 `FormatException` 翻译成 400，删掉这道 catch 会冒成最外层兜底的 500 `internal.error`——把
「参数写错」误报成网关故障、污染 5xx 告警；② 时长为零（`interval=0s`）：`ParseInterval` 的 `interval <= TimeSpan.Zero`
守卫必须拒，删掉守卫后 `intervalTicks` 变成 0、降采样里 `ticks / intervalTicks` 直接 `DivideByZeroException`，同样冒成 500。
两条都实测扰动出 `expected <BadRequest>, got <InternalServerError>`；静默放过坏 interval 也一样糟（客户端以为拿到降采样数据，
实际是全量或空页）。本轮新增 `contract/history_rejects_invalid_interval`，用 journal 里真有样本的 host 保证降采样路径会被走到，
两条断言各自对应一处独立分支。分组 `contract/*` 86、总基线 495（带 `--opcua` 全量：495 passed；不带 `--opcua`：491 passed + 4 skipped）。

上一轮（494 条、**新增 1 条** `contract/logs_endpoint_filters_by_level_and_device`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是日志端点一处**文档说到了、端点上零覆盖**的漂移：
northbound-api.md §诊断 :993 明写 `GET /api/v1/logs`「按 `level` / `device` / `limit` 过滤」，但该端点此前**没有任何
HTTP 用例发过**；provider 级的 `RingBufferReturnsNewestFirst` 只测了 limit / 最新在前 / capacity，从没测过 `level`
这一维。三个参数各自对应一处独立分支（端点取 `level`/`device`/`limit`、provider 里 `Severity < Severity(min)` 的
「最低级别」语义、迭代方向决定倒序、DTO 投影决定 `level` 字段来源），逐条扰动互不牵连。边缘设备上「翻日志」是最
常见的排障动作，过滤失效会返回一堆别的设备或更低级别的噪声，把一条本该一眼定位的报错埋进几百行里。本轮新增
`contract/logs_endpoint_filters_by_level_and_device`：往运行时共用的环形缓冲播种两台设备（`logdev-a` Information+Warning、
`logdev-b` Warning+Error），经真实 HTTP 查询，六条断言对应六处独立分支。**六处分别扰动**（各自独立可证）：设备过滤
删掉 → `<2>, got <4>`；迭代改最旧在前 → 首条从 `alpha-warn` 变 `alpha-info`；DTO 的 `level` 错取 category →
`expected <"Warning">, got <"uic.test">`；`level` 最低级别过滤删掉 → `<1>, got <2>`；`level` 改成精确匹配 →
`<2>, got <1>`；`limit` 被忽略 → `<1>, got <2>`；恢复后 PASS。分组 `contract/*` 85、总基线 494
（带 `--opcua` 全量：494 passed；不带 `--opcua`：490 passed + 4 skipped）。

上一轮（493 条、**新增 1 条** `contract/list_filters_narrow_by_q_and_device`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是列表查询过滤参数一处**文档说到了、用例没真的断言**
的漂移：northbound-api.md §设备与点位 :492 明写「设备列表另支持 `q`（按 id / 名称过滤）；点位列表支持 `device`、
`quality`、`q`」。`quality` 已由 `contract/devices_and_points_are_listed` 钉住（含未知值 400），但其余过滤参数此前
零断言：`q` 从没被任何用例发过；点位的 `device` 只出现在 `contract/pagination_cursor_is_validated` 里，而那套配置
**只有一台设备**（`device=v1`），所以「过滤掉别的设备」这件事从没被证明过——把 device 过滤整段删掉，分页用例照样全绿；
点位 `q` 与 `/devices/{id}/points?q=` 也各是一行独立代码。这些参数是控制台搜索框与上位机「只看某台设备/某个点位」的
直接实现，过滤写成恒真时界面会把别的设备/点位混进来，表现为「搜索结果变多」，很难联想到过滤坏了。本轮新增
`contract/list_filters_narrow_by_q_and_device`：用两台名称/点位都不同、但都含同名 `temp` 的设备，五条断言对应五处
独立表达式——设备 `q` id 分支、名称分支、点位 `device` 过滤、点位 `q`、单设备点位 `q`。**五条分别扰动**（各自独立可证）：
设备 `q` 删 id 分支 → `<1>, got <0>`；删名称分支 → `<1>, got <0>`；点位 `device` 改恒真 → `<2>, got <4>`；
点位 `q` 改恒真 → `<1>, got <4>`；单设备点位 `q` 改恒真 → `<1>, got <2>`；恢复后 1.8 s PASS。分组 `contract/*` 84、
总基线 493（带 `--opcua` 全量：493 passed；不带 `--opcua`：489 passed + 4 skipped）。

上一轮（492 条、**新增 1 条** `contract/outbox_drop_reports_not_implemented_instead_of_silent_success`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是 `outbox.drop` 一处**文档说到了、用例没真的断言**
的漂移：northbound-api.md §命令 明写 `outbox.drop`「需要 `confirm: true`；本版本明确返回未实现」——带确认后它返回
200 + `ok:false` + 一句解释，而不是 404/500、也不是 `ok:true`。`CommandExecutor` 里这条 `return new CommandResponseDto(action, false, ...)`
确实如此。但此前零断言：`command_requires_confirm_for_destructive_actions` 只打了 `confirm:false` 被 400 拦下那一半，
`confirm:true` 走到 `false` 分支这条路从没被验证过。若把 `ok` 改成 `true`（或把 detail 换成「dropped」这类成功口吻），
运维清积压时会看到一个「成功」，以为待投递数据已经丢掉、停止排查，实际一条都没动——这与 `outbox.flush` 未知 sink 的
「假成功」是同一类陷阱。本轮新增 `contract/outbox_drop_reports_not_implemented_instead_of_silent_success`：带
`confirm:true` 打真实命令，断言 200、`ok=false`、detail 含 `not implemented`。三条断言**分别扰动**：把 `ok` 改 `true` →
FAIL `expected <False>, got <True>`；detail 换成 `outbox dropped` → FAIL `'not implemented' not found`；改成抛 400 →
FAIL `expected <OK>, got <BadRequest>`；恢复后 1.9 s PASS。分组 `contract/*` 83、总基线 492
（带 `--opcua` 全量：492 passed；不带 `--opcua`：488 passed + 4 skipped）。

上一轮（491 条、**新增 1 条** `contract/forbidden_audit_dedupes_by_actor_and_path`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是审计 `auth.forbidden` 一处**文档说到了、用例没真的断言**
的漂移：northbound-api.md §审计 明写「`auth.forbidden` … 按『账号 + 路径』30 秒去重」——授权失败通常是有人反复点
不属于他的按钮、或脚本用错角色，都不需要把每次点击写成磁盘记录。`RestApi.Audit.cs` 的 `DenialSeen`（key = 账号 + "\n" + path，
30 秒）确实是这条去重。但此前零断言：`audit_denies_are_recorded` 钉的是 **auth.failed** 的去重（另一本字典
`AuthFailureThrottle`），`forbidden_audit_record_carries_role_and_permission` 只发一次拒绝、验的是 detail 字段。
删掉 `DenialSeen` 的去重，脚本反复点一个不属于自己的按钮就会把审计磁盘刷满；把 key 退化成只按账号，换个路径的拒绝又会被吞。
本轮新增 `contract/forbidden_audit_dedupes_by_actor_and_path`：同一 viewer 对同一路径连发两次、对另一条路径发一次，
断言 `action=auth.forbidden&actor=viewer4` 只落 2 条。**两个方向分别扰动**：删掉去重 → FAIL `expected <2>, got <3>`；
key 退化成只按账号 → FAIL `expected <2>, got <1>`；恢复后 3.2 s PASS。分组 `contract/*` 82、总基线 491
（带 `--opcua` 全量：491 passed；不带 `--opcua`：487 passed + 4 skipped）。

上一轮（490 条、**新增 1 条** `contract/diag_bundle_command_writes_a_real_zip_under_data_dir`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是 `diag.bundle` 命令一处**文档说到了、用例没真的断言**
的漂移：northbound-api.md §命令 明写「与 GET /api/v1/diagnostics/bundle 共用同一份构建逻辑，区别只是前者把 zip 写到
`{dataDir}/diagnostics/` 并返回路径——现场排障时容器可能随时被替换，操作员需要能在下一次重启前把文件拷走」。
`GatewayRuntime.GenerateDiagnosticsAsync` 确实写盘并返回路径。但此前零断言：`mqtt/command_diag_bundle_is_whitelisted`
用 stub control（只回 `ok=true` 与写死的假路径 `/tmp/uic-diagnostics-test.zip`），`contract/diagnostics_bundle_carries_the_four_parts`
打的是 GET 端点拿字节流——两条都不经过 `GenerateDiagnosticsAsync` 的落盘分支。把它改成写临时目录、返回不存在的路径、
落一个空 zip，两条既有用例都不会失败；而现场恰恰靠这个磁盘文件在容器被替换前拷走。本轮新增
`contract/diag_bundle_command_writes_a_real_zip_under_data_dir`：打真实命令 `POST /api/v1/commands {action:diag.bundle}`，
从 `detail` 取回路径，断言文件存在、落在 `dataDir/diagnostics` 下、是含 `manifest.json`/`metrics.txt` 的有效 zip。
三条断言**分别扰动**：写到 `path+".missing"` → FAIL `the returned path points at a file that actually exists`；
写到临时目录 → FAIL `the bundle is written under dataDir/diagnostics`；落空 zip → FAIL `the written zip carries manifest.json`；
恢复后 3.2 s PASS。分组 `contract/*` 81、总基线 490（带 `--opcua` 全量：490 passed；不带 `--opcua`：486 passed + 4 skipped）。

上一轮（489 条、**新增 1 条** `contract/points_csv_import_overlays_by_id_without_full_replace`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是 CSV 点表导入一处**文档说到了、用例没真的断言**
的漂移：northbound-api.md §点表导入 明写「合并而不是整表替换——CSV 没提到的点位原样保留，同 `id` 的点位被覆盖」，响应示例里
`updated: ["temp"]` 也点名了覆盖。`PointCsv.Import` 的 `updated.Add` 与 `PointCsv.Merge` 的覆盖分支确实都在。
但此前零断言：既有 `contract/points_csv_import_previews_and_applies` 的导入行全是新增（extra/temp2），从不含同 id 行——
把同 id 行误算成 added、把覆盖写成保留原值、或把合并写成整表替换，那条用例都照常通过；而现场依赖的正是「导入一张点表后
只有那几个点变了、其余不动」。本轮新增 `contract/points_csv_import_overlays_by_id_without_full_replace`：用一条同 id `temp` 行
（换单位 Pa、量程 -50..150）导入并 apply，断言 `added` 为空、`updated` 报 `temp`、读到的 `temp` 已换成 CSV 的单位与量程、
未提及的 `flag` 原样保留。三条断言**分别扰动**：同 id 行误算 added → FAIL `the only row reuses an existing id`；
覆盖写成保留原值 → FAIL `expected <"Pa">, got <"°C">`；合并写成整表替换 → FAIL（`flag` 找不到）；恢复后 1.9 s PASS。
分组 `contract/*` 80、总基线 489（带 `--opcua` 全量：489 passed；不带 `--opcua`：485 passed + 4 skipped）。

上一轮（488 条、**新增 1 条** `contract/uncollected_point_reports_not_connected_placeholder`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是北向「点位当前值」一处**文档说到了、用例只断言了一半**
的漂移：northbound-api.md §设备与点位 最后一句明写「配置了但从没采到」的点位返回 `quality: "uncertain"`（6 态的 None）与按点位
`dataType` 的 0 占位值，不会编一个看起来正常的读数。`RestApi.Devices.cs` 的 `ToPointView` 在缓存为空时确实走这条分支。
但此前零断言：既有 `contract/disabled_device_shows_both_states` 只断言停用设备点位「quality != good」——把
`uncertain` 改成 `bad`、把占位类型写死成 float64、或把占位值编成 1，那条弱断言都照常通过；现场表现为
「停用设备报了个像模像样的 42℃」，运维去查设备而不是查配置。本轮新增 `contract/uncollected_point_reports_not_connected_placeholder`：
用停用设备（不采集）读 float64 的 `temp` 与 bool 的 `flag`，断言 `quality="uncertain"`、`temp.value={"type":"float64","num":0}`、
`flag.value.type="bool"`。三条断言**分别扰动**：质量码改 `bad` → `expected <"uncertain">, got <"bad">`；
占位类型写死 float64 → `expected <"bool">, got <"float64">`；占位值改 1 → `expected <0>, got <1>`；恢复后 2.6 s PASS。
分组 `contract/*` 79、总基线 488（带 `--opcua` 全量：488 passed；不带 `--opcua`：484 passed + 4 skipped）。

上一轮（487 条、**新增 1 条** `contract/outbox_flush_unknown_sink_is_an_error`，`outbox.flush` 未知 sink 返回 404）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是北向命令 `outbox.flush` 一处**文档说到了、用例没真的断言**
的漂移：northbound-api.md 命令一节明写「指定不存在的 sink 返回错误而不是静默成功——操作员会据此判断积压是否真的清空了」。
`Outbox.FlushAsync(sink)` 对未注册的 sink 抛 `KeyNotFoundException`，REST 中间件把它兜底成 404 `resource.not_found`。
但此前零断言：既有 outbox.flush 用例（`mqtt/command_outbox_flush_forwards_sink`）只传合法 sink `mqtt`，
**从不传未知 sink**。把「未注册就抛」改成静默返回，命令会回 200 `outbox flushed for 'ghsot'`——运维敲错一个字母
就以为积压清了、实际一条都没推走，这种「假成功」比报错更难查。本轮新增 `contract/outbox_flush_unknown_sink_is_an_error`：
打 REST 命令 `outbox.flush` + `sink=ghost`，断言 404 且错误消息点名 `ghost`。两条断言**分别扰动**：
删掉 `Outbox.FlushAsync` 里那道 throw（改成静默返回）→ FAIL `expected <NotFound>, got <OK>`；
把异常消息里的 sink 名去掉 → FAIL `'ghost' not found in <outbox sink is not registered>`；恢复后 1.8 s PASS。
分组 `contract/*` 78、总基线 487（带 `--opcua` 全量：487 passed；不带 `--opcua`：483 passed + 4 skipped）。

上一轮（486 条、**新增 1 条** `mqtt/tls_rejects_hostname_mismatch`，MQTT TLS 主机名校验）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是 MQTT TLS 传输一处**文档说到了、用例没真的断言**
的漂移：protocol-status.md §3.2「传输」行明写 TLS「校验服务端证书链**与主机名**」。`MqttClient.ValidateServerCertificate` 在
自定义 CA 下重建信任链后，只清 `RemoteCertificateChainErrors`、**故意不清 `RemoteCertificateNameMismatch`**
（注释「链对了但连错了机器」），`SslStream` 用 `TargetHost=_options.Host` 计算主机名——这正是「与主机名」这半句的实现。
但此前零断言：既有 `mqtt/tls_publishes_over_custom_ca` / `mqtt/tls_rejects_untrusted_broker` 只测了「链不可信」，
从没测过「链可信但主机名不符」。把它放开（`errors = None`）不会报错，反而让同一 CA 签出的、SAN 不是目标机器的
合法证书通过校验——加密就只剩防窃听、不防冒充。本轮新增 `mqtt/tls_rejects_hostname_mismatch`：用 SAN 只含
`broker.local`（不含 `127.0.0.1`）的证书当信任根、客户端连 `127.0.0.1`，链可信但主机名不符必须握手失败。
非空验证把重建链后的 `errors &= ~RemoteCertificateChainErrors` 改成 `errors = None` → 主机名不符的 broker 立刻被连上、
用例 FAIL `a trusted cert whose SAN does not match the connected host is still rejected`，恢复后 2330 ms PASS。
分组 `mqtt/*` 41、总基线 486（带 `--opcua` 全量：486 passed；不带 `--opcua`：482 passed + 4 skipped）。

上一轮（485 条、**不新增用例**，`opcua/encode_writes_values` 纯函数「数组→标量点被拒」）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是 OPC UA 客户端「写」一处**文档说到了、用例没真的断言**
的漂移：protocol-status.md §3.4「写」行明写「越界/类型不符在**发到线上之前**就被拒绝」。`Uic.Driver.OpcUa` 的
`OpcUaValues.Encode` 在发 `session.WriteAsync` 之前就按点位声明校验形状：标量点收到数组（`value.Array is not null`）
抛 `DriverException.Address`「is a scalar point, got N element(s)」、数组点收到标量或元素个数不符也各抛——这是
「类型不符」这半句的实现。但此前零断言：既有 `opcua/encode_writes_values` 只覆盖了**标量→数组点**与**短数组**两个
方向，**数组→标量点**这条反向分支从没被触发。把它删掉不会报错，反而退化成 `value.AsNumber()` 对数组取
`Num ?? (Bool==true?1:0)` 得 0、把 0 静默写进标量节点（客户端还以为写成功、读不到传入的数组），比直接失败更难查。
本轮在 `opcua/encode_writes_values` 里补上：数组值写标量点必须抛 `DriverException` 且 `Kind=Address`。两条**各做扰动**：
禁用那道 `value.Array` 判断 → FAIL
`an array cannot be written into a scalar point before it reaches the wire: expected DriverException, nothing was thrown`；
把 `DriverException.Address` 改成 `.Unsupported` → FAIL
`writing an array into a scalar point is an address error: expected <Address>, got <Unsupported>`，各自独立、恢复后 74 ms PASS。
分组 `opcua/*` 维持 19、总基线维持 485（带 `--opcua` 全量：485 passed；不带 `--opcua`：481 passed + 4 skipped）。

上一轮（485 条、**不新增用例**，`opcua/anonymous_session_read_write_subscribe`「地址空间类型定义」）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是 OPC UA 服务端「地址空间」一处**文档说到了、用例没真的断言**
的漂移：protocol-status.md §3.3「地址空间」行明写「设备节点带类型定义，点位是 `BaseDataVariableState`」。`UicNodeManager`
把设备节点 `TypeDefinitionId` 设成网关自定义的 `_deviceType`（`DeviceType`，是 `FolderType` 的子类型，经 `HasSubtype` 链进
`ObjectTypesFolder`），点位节点 `TypeDefinitionId` 设成 `VariableTypeIds.BaseDataVariableType`。但此前**零断言**：端到端只查
设备/点位的 DisplayName 与 node id，从没读过任何节点的 `TypeDefinition`。把设备的类型改回裸 `FolderType`、把点位的类型换成
`BaseObjectType`、或把 `DeviceType` 的 `HasSubtype` 注册去掉，既有 browse 用例全都照常全绿——而客户端按类型反查设备/点位
（`TranslateBrowsePathsToNodeIds`、按 `TypeDefinition` 过滤）就会扑空。本轮给该端到端用例加三组断言：设备节点 `TypeDefinition`
必须等于自定义 `DeviceType`（而非裸 `FolderType`）、`DeviceType` 本身必须能经 `Browse(ObjectTypesFolder, HasSubtype)` 反查到、
点位 `TypeDefinition` 逐个必须是 `BaseDataVariableType`。三条**各做扰动**：设备改回裸 `FolderType` → FAIL
`the device node carries the custom DeviceType ... expected <ns=2;s=DeviceType>, got <i=61>`；去掉 `DeviceType` 的 `HasSubtype`
注册 → FAIL `the custom DeviceType is registered under ObjectTypes`；点位改成 `BaseObjectType` → FAIL
`point ... is a BaseDataVariableState: expected <i=63>, got <i=58>`，各自独立、恢复后 12.0 s PASS。分组 `opcua/*` 维持 19、
总基线维持 485（带 `--opcua` 全量：485 passed；不带 `--opcua`：481 passed + 4 skipped）。

上一轮（485 条、**不新增用例**，`opcua/anonymous_session_read_write_subscribe`「可写性闸门」）。
本轮补的是 OPC UA 服务端「点位可写时开放 CurrentWrite」
一处**文档说到了、用例没真的断言**的漂移：protocol-status.md §3.3「写」行明写「点位可写时开放 `CurrentWrite`」，
`UicNodeManager` 建点位节点时正是按 `point.Writable && _allowWrite` 在 `AccessLevel`/`UserAccessLevel` 上开关
`CurrentWrite`（恒含 `CurrentRead`）；而 node manager 的 `Write` 只用 `UserAccessLevel & CurrentWrite` 这一道闸
决定放行与否（不含就回 `BadNotWritable`）——也就是说这条属性就是 OPC UA 写路径的**安全边界**。但此前零断言：
`opcua/anonymous_session_read_write_subscribe` 只断言「写可写点成功、读回一致、计数 +1」，从没读过任何点位的
`AccessLevel`/`UserAccessLevel`；把三元表达式写死成恒「读写」、或恒「只读」，既有用例照常全绿（写只读点会真的
被写进去，或可写点莫名写不了）。本轮给这条端到端用例的配置加一个 `Writable=false` 的只读点 `ro`，用标准客户端
读两点的 `UserAccessLevel`：可写点 `temp` 必须含 `CurrentWrite`、只读点 `ro` 必须不含。两条**各做扰动**：把
`UserAccessLevel` 恒改成 `CurrentRead|CurrentWrite` → 只读点报 `0x03`、FAIL
`a read-only point must NOT advertise CurrentWrite ... (got 0x03)`；恒改成 `CurrentRead` → 可写点报 `0x01`、FAIL
`a writable point advertises CurrentWrite (got 0x01)`，各自独立、恢复后 PASS（隔离单跑约 11.8 s、全量 `--opcua` 里约 8.0 s）。分组 `opcua/*` 维持 19、
总基线维持 485（带 `--opcua` 全量：485 passed；不带 `--opcua`：481 passed + 4 skipped）。

上一轮（485 条、**新增 1 条** `loopback/file_record_write_past_length_is_rejected`）。
的漂移：protocol-status.md §2.2「文件记录」行明写「FC21 首次写入定型记录长度，之后只允许写前一段，超出长度回 02」，从站
`ModbusSlaveModel.TryWriteFileRecord` 正是这么实现的（`values.Length > existing.Length` 就返回 false → 从站回异常码 02）。
但唯一那条文件记录回环 `loopback/file_record_read_and_write_round_trip` 只写记录**内部**的前两段（长度足够），从不越过定型
长度——「超出 → 02」这半条分支此前**零断言**：把 `TryWriteFileRecord` 里那道长度判断删掉、写入被静默接受，用例照常全绿。
允许「写多长就长多长」的后果是同一个文件号/记录号在不同时刻长度不一，回读时按点位声明的长度取到的是错位的一段——值看起来是
合法数字，实际是「上一次写短、这一次写长」造成的静默错位，比直接失败难查得多。本轮新增
`loopback/file_record_write_past_length_is_rejected`：用一条定型为 2 寄存器、却声明 4 寄存器的点位写过去，断言逐点 `ok=false`
+ `Quality.AddressError`（02 是永久地址类错误、不参与熔断，与 03 非法值走协议类要分开）+ 记录长度仍为 2 + 已有寄存器未被改动。
三条判据**各做扰动**：接受增长 → FAIL `a write past the record length is not ok`；只增长记录但仍回 02 → FAIL
`the record length is frozen at its first write: expected <2>, got <4>`；先污染再拒 → FAIL
`a rejected over-length write leaves the record untouched: expected <100>, got <7>`；把 02 改 03 → FAIL
`writing past the record length is an address error: expected <AddressError>, got <Bad>`，各自独立、恢复后 152 ms PASS。
分组 `loopback/*` 18→19，总基线 484→485（不带 `--opcua`：481 passed + 4 skipped）。

上一轮（484 条、**新增 1 条** `mqtt/reconnect_backoff_doubles_then_caps`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是 MQTT 重连退避算术一处**文档说到了、用例没真的断言**
的漂移：protocol-status.md §3.5「重连」行与驱动字段帮助都写「指数退避上限 30 秒」（而 §3.2 北向那行此前误写成「固定退避」，
与本行和代码都矛盾，一并修正）。这段 `Math.Min(30_000, delay * 2)` 此前**零断言**：既有的重连用例（`driver_resubscribes_after_broker_drop`、
`reconnect_republishes_birth_and_state` 等）只关心「重连后补发了什么」，把上限改小、或去掉翻倍，它们全都照常通过。退避坏了
不会立刻可见——上限太小，Broker 重启时会被一整批网关在同一秒打崩；上限太大（或不封顶），断网恢复后要白等很久。为能在不退避
里等真实时钟的前提下断言，本轮把这段算术抽成纯函数 `MqttClient.NextReconnectDelay`（同 `ScheduleMath.Backoff` 的做法），
零语义变化。新增 `mqtt/reconnect_backoff_doubles_then_caps` 钉两件事：翻倍（500 ms→1000 ms）与 30 s 封顶（16s×2 截到 30s）。
两条断言**逐条扰动**验证：把 `*2` 改成 `*1`（去掉翻倍）→ FAIL `the backoff doubles the current wait: expected <00:00:01>,
got <00:00:00.5>`；把上限 `30_000` 改成 `60_000` → 第一条仍过、第二条 FAIL `expected <00:00:30>, got <00:00:32>`（证明两条
各自独立、不是一条顶两条），恢复后 3 ms PASS。分组 `mqtt/*` 39→40，总基线 483→484（不带 `--opcua`：480 passed + 4 skipped）。

上一轮（483 条、**不新增用例**，只**加固并重命名** `bacnet/error_class_maps_to_kind`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是 BACnet 错误类映射一处**文档说到了、用例没真的断言**
的漂移：protocol-status.md §2.4「错误映射」行明写 `object`/`unknown-object`、`property`/`unknown-property`、`resources` →
`address_error`（点表写错，不参与熔断）、`security` → `disabled`、其余 → `bad`。这是 `BacnetApdu.KindFor` 里一处四处分支的
switch；但此前只有 error-class 1（object）与 4（security）被断言过（后者还只断言到 `ErrorKind.Permission`，靠另一条 `pipeline/*`
用例间接证明 `Permission`→`Disabled`），class 3（resources）与兜底（其余→`Protocol`）两条**零断言**——把 `resources` 误判成 bad，
一次点表越界就会触发整条链路熔断（该改配置却去等重连）；把兜底误判成 address_error，真正的链路/设备故障就永不熔断。本轮把
既有 `bacnet/error_response_maps_to_address_error` 加固并重命名为 `bacnet/error_class_maps_to_kind`，补上 `resources`→`Address`
与兜底→`Protocol` 两条断言（class 1/4 的既有断言保留）。两条新断言**逐条扰动**验证：把 `3 => ErrorKind.Address` 改成
`ErrorKind.Protocol` → FAIL `resources (out-of-range allocation) is an address problem…: expected <3>, got <2>`；把兜底
`_ => ErrorKind.Protocol` 改成 `ErrorKind.Address` → FAIL `an unlisted error class is a protocol problem…: expected <2>, got <3>`，
恢复后 5 ms PASS。本条为**重命名 + 加固**（非新增），分组 `bacnet/*` 维持 30，总基线维持 483（不带 `--opcua`：479 passed +
4 skipped）。

上一轮（483 条、**新增 1 条** `s7/return_code_maps_to_quality`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是 S7 返回码映射一处**文档说到了、用例没真的断言**
的漂移：protocol-status.md §2.3「返回码」行明写 `0x05`/`0x0A`→`address_error`、`0x03`→`disabled`、其余→`bad`，这是一处
四处分支的 switch（`S7Write.QualityFor`），三处分野是上层「要不要熔断」的依据（address_error 是点表写错、不熔断；disabled 是
CPU 保护；bad 才是链路故障）。但此前全库只有一条断言碰到这个 switch——`s7/read_response_error_code_keeps_other_items`
顺带断言了 `0x05`→`AddressError` 一处；`0x0A`（对象不存在）、`0x03`（禁止访问）、以及兜底 `bad` 三个分支**从未被断言过**，
把它们塌成一条也无人红。新增 `s7/return_code_maps_to_quality` 直接逐码调 `QualityFor` 断言四条分支。四条断言**逐条扰动**
验证：把 `0x0A` 从 `AddressError` 分支挪出 → FAIL `0x0A object does not exist is address_error…: expected <AddressError>,
got <Bad>`；删掉 `0x03`→`Disabled` 分支 → FAIL `expected <Disabled>, got <Bad>`；把兜底 `bad` 改成落到
`AddressError` → FAIL `an unlisted return code falls back to bad…: expected <Bad>, got <AddressError>`，恢复后 4 ms PASS。
分组 `s7/*` 32→33，总基线 482→483（不带 `--opcua`：479 passed + 4 skipped）。

上一轮（482 条、**不新增用例**，只**加固既有断言** `contract/auth_login_forces_password_change`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是「账号与初始口令」里一处**文档说到了、用例没真的断言**
的漂移：configuration.md「账号与初始口令」第 4 条与 northbound-api.md 都写「改密成功后删除初始口令文件——它继续留在
磁盘上等于口令从未改过」。端点 `RestApi.Auth.cs` 的 `auth.Users.ClearInitialPasswordFile()` 才是真正的触发器；但既有隔离
单元用例 `auth/password_change_clears_must_change` 是**自己手动调** `ClearInitialPasswordFile()` 再断言文件没了——它证明的
是「这个方法能删文件」，不是「端点会调它」。端点若漏掉那一行，明文口令文件就一直躺在磁盘上，而整套测试照样全绿。本轮
在 `contract/auth_login_forces_password_change` 这条**真走 REST 改密**的用例里补一条断言：改密成功后
`!File.Exists(InitialPasswordPath)`（上面已用 `AdminInitialPassword(host)` 成功读过该文件，故断言的是「已删」而非「从未
存在」）。非空验证：注释掉端点里的 `ClearInitialPasswordFile()` → FAIL `the initial password file is deleted once the
password is changed`，恢复后 3.7 s PASS。本轮不新增用例，故分组计数与总基线维持 482（不带 `--opcua`：478 passed +
4 skipped）。

上一轮（482 条、**新增 1 条** `contract/forbidden_audit_record_carries_role_and_permission`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是审计里一处**文档说到了、用例没真的断言**的漂移：
northbound-api.md 审计一节明列 `auth.forbidden` 的 `details` 带 `permission` 与 `role`，并点明 `role` 是「角色配错了」
还是「有人在点不该点的按钮」的**唯一线索**。但既有 `contract/auth_roles_are_enforced` 查 `?action=auth.forbidden` 时只
断言了 `actor` 与 `result`；它对 `details.permission` 的断言读的全是**HTTP 错误响应体**的 details，不是这条审计记录的
`detail`。也就是说，`AuditDenied` 写审计时携带的 `role`（以及同一处的 `permission`/`code`）此前零断言——把 `role`
从 detail 里删掉、或写成账号 id（而不是角色名），审计照样留下「谁被拒、结果 denied」，运维却再也无法从一条拒绝里
分辨「这个账号的角色本就不该有这权限」还是「角色配错了」。新增 `contract/forbidden_audit_record_carries_role_and_permission`：
用真可达路径（viewer 写点位，走通用权限中间件这条抛点，与命令的逐动作查表是两条独立抛点）造一条拒绝，再查
`?action=auth.forbidden` 断言 `detail.role=="viewer"`、`detail.permission=="point.write"`、`detail.code=="auth.forbidden"`、
`result=="denied"`。四条断言**逐条扰动**验证：`role` 写成 `principal.Id` → FAIL `expected <"viewer">, got <"viewer3">`；
审计 detail 的 `permission` 参数改词 → FAIL `expected <"point.write">, got <"wrong.permission">`；`code` 参数改词 →
FAIL `expected <"auth.forbidden">, got <"auth.wrong">`；审计写 `"denied"` 改成 `"ok"` → FAIL `expected <"denied">, got
<"ok">`，恢复后 1.5 s PASS。`DenialSeen` 是按「身份+路径」30 秒去重的静态表，用例先 `ResetDenialThrottleForTests()`
保证这条拒绝一定落新记录。contract 组 76 → 77，总基线 481 → 482（不带 `--opcua`：478 passed + 4 skipped）。

上一轮（481 条、**新增 1 条** `contract/request_id_echoes_the_client_value`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是一处**文档说到了、用例没真的断言**的漂移：
northbound-api.md 中间件一节明写「响应头 `X-Request-Id` 会回显客户端传入的值（没传就生成一个），日志里也用同一个 id」，
但既有 `contract/audit_records_write_and_config` 只在**响应**里读服务端生成的 id、从没在**请求**里带过 `X-Request-Id`——
于是这条承诺的「回显」半边此前零断言：把 RestApi 里读请求头那行删掉、改成永远自己生成，那套审计用例照样全绿，客户端
带来的关联 id 与日志里的 id 就此对不上、排障链断掉。新增 `contract/request_id_echoes_the_client_value`：带一个固定的
客户端关联 id（`client-trace-abc123`）打到公开端点 `/api/v1/version`，断言响应头逐字回显；再不带打两次，断言服务端生成
`req-` 前缀且每次各不相同（不是写死常量）。两条断言**逐条扰动**验证：删掉读请求头那行 → 回显断言 FAIL
`expected <"client-trace-abc123">, got <"req-…">`；把生成前缀从 `req-` 改成别的 → 前缀断言 FAIL
`an absent id is generated with the req- prefix`，恢复后 0.4 s PASS。contract 组 75 → 76，总基线 480 → 481
（不带 `--opcua`：477 passed + 4 skipped）。

上一轮（480 条，**不新增用例**，只**加固一处既有断言**：`codec/write_echo_must_match_request`）。
全量实测数字以 [testing.md](testing.md) 最新一轮为准）。本轮补的是一处**文档说到了、用例没真的断言**的漂移：FR-COL-01 与
`protocol-status.md` §2.1 都写「写响应回显（地址/值/数量/整段）逐字节比对」，但 `codec/write_echo_must_match_request` 此前
只让值（FC06）、线圈态（FC05）、数量（FC16）对不上——**「地址」这一分量从没被单独测过**。回显比较是一段共享的
「重新编码请求再逐字节比对」，把地址那两字节悄悄改坏（比如「写 100 却回显 101 的值」）不会被任何用例发现。补一条
「值完全一致、只有地址差一个」的响应（请求写寄存器 0x0064、回显回 0x0065），并把回显比较临时改成「跳过地址字节」验证它
会 FAIL `FC06 address echo differs: expected DriverException, nothing was thrown`，恢复后 31 ms PASS。本轮不新增用例，
故分组计数与总基线维持 480（`--filter codec/` 24 passed 全绿）。

上一轮（480 条、新增 1 条）继续补 MQTT 命令白名单里的**点名机制 vs 零断言**漂移：放行的五个动作中
`device.selftest` 此前只被当成去重用例里的 filler，`SelfTestAsync` 的返回值从不被断言——而 `CommandExecutor` 里它的
语义正是 `ok = await control.SelfTestAsync(device)`、`detail = ok ? "passed" : "failed"`。一旦这条映射坏掉，一台自检
不过的设备会在结果主题上显示「通过」，值班的人就被骗过去了。新增 `mqtt/command_selftest_reports_the_result`：先后对
`d1`（返回 true）和 `broken`（返回 false）各发一条，断言成功路径 `ok:true` + 设备 id 透传、失败路径 `ok:false` + detail
说 failed。四条断言**逐条扰动**验证：把 stub 的 true/false 反过来 → FAIL `expected <True>, got <False>`；把 `device`
写死成 `"x"` → FAIL `expected <"d1">, got <"x">`；忽略返回值强制 `ok=true` → FAIL `expected <False>, got <True>`；失败
detail 换成不含 failed 的文本 → FAIL `'failed' not found in <self test error>`，恢复后 320 ms PASS。

上一轮（479 条、新增 1 条）补 MQTT 命令白名单里最后一处**点名机制 vs 零断言**的漂移：`protocol-status.md`
§3.2 明列匿名 MQTT 通道放行五个动作（`driver.restart`/`device.selftest`/`outbox.flush`/`log.level`/`diag.bundle`），其中
`log.level` 端到端零断言——测试 stub 的 `SetLogLevel` 甚至直接抛「not used by this test」。而真正执行这条命令的
`CommandExecutor` 只做了 `Param("level")` + `control.SetLogLevel(level)`，一旦有人误给它加一道提权守卫，远程改日志级别
就会悄悄失效、运维只能去现场，却没有任何用例会红。新增 `mqtt/command_log_level_is_whitelisted`：发布
`{level:"Debug"}`，断言返回 `ok:true`、level 参数逐字透传到控制面（`LastLogLevel == "Debug"`，证明真的调了控制面而不是
凭空回 ok）、detail 点名级别。三条断言**逐条扰动**验证：给 `log.level` 加 `Require` 守卫 → FAIL `expected <True>, got
<False>`；注释掉 `control.SetLogLevel` → FAIL `expected <"Debug">, got <null>`；detail 去掉级别 → FAIL `'Debug' not found
in <log level set>`，恢复后 269 ms PASS。顺带删掉 `MqttCommandSink.AllowedActions` 这个**从未被任何代码读取**的死字段
（注释还谎称「集合外的动作会得到 command.forbidden」，而真正未知动作得到的是 `request.unknown_action`）——白名单其实由
`CommandScope.Standard` + 两个特权动作的 `Require` 守卫强制执行，删掉死字段不再让人误以为改它就能改行为。

上一轮（478 条、新增 1 条）补一处**点名机制 vs 零断言**的漂移：`protocol-status.md` 与 FR-COL-01
都承诺 Modbus TCP「事务号不匹配直接丢弃（防止把上一次超时的迟到响应当成新结果）」，代码也真有这道检查
（`TcpFraming.RoundTripAsync` 里 `if (gotTx != tx) throw ProtocolError`），但此前**没有任何用例让事务号
不匹配过**——分片用例 `fragmented_response_is_reassembled` 反而主动回显事务号，从没踩到这条分支。用原始
`TcpListener` 回一个**值完全合法、只有事务号不对**的响应（探活读保持寄存器 0、数量 1，回单寄存器值 10
本可完美解码成 Good）钉住它：`ProbeAsync` 必须抛 `DriverException` 且 `Kind=Protocol`、消息点名
`transaction mismatch`。这正是「只看值不看事务号」的实现在线上最危险的后果——一次超时后的迟到响应被
下一次读吞掉、值看起来对其实张冠李戴。非空验证把 `if (gotTx != tx)` 改成 `if (false && gotTx != tx)`
重建后该响应被当成 10 读成功、用例 FAIL `must not be accepted`，恢复后 215 ms PASS。

上一轮（477 条、不新增用例，只核对文档计数与源码注册数）是计数漂移收口：历轮新增用例时改了分组表却漏改正文里的散计数，读者会因此
低估或误判覆盖——实测核对出六处：①分组表把 `mqtt/*` 写成 36（源码注册 37，`--filter mqtt/` 实跑 37 条全绿）；②正文说
「南向驱动的 12 条用例同样跑在这个 broker 上」（实际跑 broker 的是 9 条 `driver_*`，另有 5 条主题匹配/载荷解析/配置解析是
纯函数）；③命令通道「另有 8 条端到端用例」（实际 10 条，`command_dedup_ignores_clock_jump` 与
`command_destructive_drop_is_forbidden` 漏在表外）；④`--opcua` 段仍写「18 条全绿、3 条端到端」——上一轮加了
`opcua/client_splits_reads_by_server_operation_limit`，实为 19 条、4 条端到端；⑤「默认跳过的三条都是 OPC UA 验收……南向客户端 2 条」——新增后实为 4 条（北向 1、南向 3）；⑥FR-SDK-04 写「三组的完整清单（16 / 31 / 28 条）」，而 `testing.md` 现在实为 loopback 17 / s7 33 / bacnet 30。六处都按实测改：`--filter mqtt/` 37 passed；
`--opcua --filter opcua/` 19 passed（端到端 7.1/3.1/2.4/8.0 s，纯函数 ≤66 ms）；分组计数用源码注册表逐组核对（`golden`
动态注册 24 条并入总基线，453 + 24 = 477；本轮 +1 → 478）。

上一轮（477 条、不新增用例、加固 FR-COL-08 的 API 侧）已把三个纯函数 metadata 用例补齐到各断言 8 项；那一轮补 API 侧：
`contract/drivers_expose_capability_states` 此前对 modbus-tcp/virtual/mqtt 也只断言了部分能力——mqtt 只钉
read/write/subscribe 三项，modbus-tcp 缺 discovery/structTypes，virtual 缺 structTypes。而矩阵写的是「经 API 投影逐项断言
三个驱动的读写/批量/位访问/订阅/浏览/发现」——这句话把 mqtt 说成钉了 7 项，实际只钉了 3 项；尤其 mqtt 的
`multiRead=supported` 此前零断言，把它改成 unsupported（等于宣称「MQTT 南向不批量读」）不会被任何用例发现。现已对三个驱动
各断言全部 8 项。非空验证逐条做：一次只翻一个字段重建跑用例，TUnit 首断言即停，因此 8 条新断言各自 FAIL 且报错点名该字段
（modbus `discovery`/`structTypes`、virtual `structTypes`、mqtt `multiRead`/`bitAccess`/`browse`/`discovery`/`structTypes`），
恢复后 1.9 s PASS。

上一轮（477 条、不新增用例、加固 FR-COL-08 的纯函数 metadata 用例）矩阵声称「八个内置驱动的能力声明现在都有用例
守着」，但那三个纯函数 metadata 用例此前只钉住部分字段——BACnet 只断言了 Read/Write/MultiRead（8 项里的 3 项）、
OPC UA 缺 Discovery/StructTypes、S7 缺 Discovery。最危险的是 BACnet 的 `Subscribe`：FR-COL-12 明确「COV 没做、声明为
unsupported、驱动不会假装订阅成功」，这条边界此前**没有任何断言**，把它悄悄翻成 Supported 会让前端以为能接收推送。
现补齐：`bacnet/metadata_declares_object_addressing` 断言全部 8 项（含 Subscribe/Browse/Discovery/BitAccess/StructTypes
全为 Unsupported），`s7/metadata_declares_capabilities` 补 Discovery、`opcua/metadata_declares_capabilities` 补
Discovery/StructTypes——三者的八项能力声明现在逐字段都有断言。非空验证：把 BACnet `Subscribe` 改成 Supported、S7 与
OPC UA 的 `Discovery` 改成 Supported → 三个 metadata 用例全 FAIL（`expected <1>, got <0>`）；恢复后 3 条连过（0.0 s）。

上一轮（477 条、新增 1 条、钉住 `uic_sample_encode_errors_total` 这个「无诚实注入点」其实有注入点）补样本编码错误计数：FR-OPS-05 一直**如实标注** `uic_sample_encode_errors_total`
「无自动化断言」，理由是「只有 `SampleDto` 序列化抛异常时自增，那属于编码缺陷（`DateTimeOffset`/`decimal` 不会让
`JsonSerializer` 失败），没有诚实的注入点」。这个判断错了：float32 寄存器里的 `0x7FC00000` 是 NaN、`0x7F800000` 是 +Inf，
很多设备用它们表示「读数无效 / 溢出」，经解码就是 `double.NaN`/`double.PositiveInfinity` 一路流到 `SampleFanout.Publish`；
JSON 没有 NaN/Inf 字面量（本仓未开启 `AllowNamedFloatingPointLiterals`），序列化必抛——这不是编码缺陷，是现场真会发生的一类
样本。不计数就等于「北向整条静默」，运维看不到任何痕迹。新开 `fault/sample_encode_error_is_counted_and_dropped`：NaN 样本
→ 断言计数器 +1、且**不进 Outbox**（不把解析不了的坏载荷塞进队列），随后一条正常样本照常入队、计数不再增长（证明计数只
落失败路径，没把成功路径也算进去）。非空验证：把计数器名字改掉（模拟「指标没接上，永远是 0」）→ FAIL `expected <1>, got <0>`；
恢复后 14 ms PASS（fault 组 7 条连跑通过）。文档同步：`testing.md` fault 组 6→7 并追加该条；FR-OPS-05 把「无断言」改为
「已补断言」并写清真实注入点。

上一轮（476 条、新增 1 条、钉住「按服务端 MaxNodesPerRead 真的拆批」此前零断言）补 OPC UA 批量读分片：FR-COL-05 承诺「一轮合并成一次 Read + 按
`MaxNodesPerRead` 分片」，但一直**如实标注**「服务端声明小上限 → 真的拆成多次 Read 调用」无端到端断言——内置服务端
不声明上限，回环里只有一批；`MaxNodes` 纯函数用例只能证明「批量算得对」，证明不了 `ReadAsync` 真的按它循环。新开
`opcua/client_splits_reads_by_server_operation_limit`：测试专用注入点让服务端公布 `MaxNodesPerRead=2`（生产默认不声明），
真实客户端读 5 个点位，在真正的 Read 调用点记账**每次携带的节点数**并断言 `2,2,1`，同时断言 5 个结果按请求顺序返回、
各带自己的值与 Good 质量。为什么必须数调用：这套协议栈的服务端只**公布**上限、**不拒绝**超限请求（把 `MaxNodes` 强制
成 500，5 个点位一次打包仍读成功），「读到值」区分不了「拆了」和「打包」。非空验证：把 `MaxNodes` 改成恒返回默认批量
500 → FAIL `expected <"2,2,1">, got <"5">`；恢复后 5.6 s PASS。文档同步：`testing.md` opcua 组 18→19 并追加该条；
FR-COL-05 的「没有端到端断言」改为「已端到端断言」并写清计数理由。

上一轮（475 条、新增 1 条、钉住「一份样本扇出到每个北向目标」此前零断言）补北向扇出：FR-NOR-07 的标题是「北向多目标并行」、PRD 写「同时 MQTT + UA + REST」，
但此前唯一点名的 `outbox/partitions_are_independent` 只证「一个分区失败不拖住另一个」——它手工往两个分区各塞一条
**不同**记录，从没让同一个样本经过扇出。于是 `SampleFanout.Publish` 里的 `foreach (target in targets)` 整个退化成
「只投第一个目标」或「目标集合被去重成 1」时，所有用例照样全绿，而现场表现为「配了 MQTT 之后历史库不再进数」——
一个目标悄悄饿死、没有任何报错。新开 `outbox/one_sample_fans_out_to_every_target`：让一份变化样本经过真实
`SampleFanout`（目标故意重复一次 `mqtt`）→ 断言 ① 重复目标合并成一个分区；② 样本落进每个目标各自的独立分区
（`Pending`=2、`Partitions`=2）；③ 冲刷后两个 sink 收到**逐字相同**的序列化载荷；④ `SetTargets` 把目标集合缩小后，
新样本只进剩余目标、被移除的目标不再收到，已排队的记录不回滚。非空验证：把 `foreach (var target in targets)` 改成
`foreach (var target in targets.Take(1))`（模拟只投第一个目标）→ FAIL `expected <2>, got <1>`；恢复后 155 ms PASS。
文档同步：`testing.md` outbox 组 14→15 并追加该条；FR-NOR-07 改写为「同时供所有已配置目标」，并如实写明
MQTT/journal 走 Outbox 分区（串行入队、逐分区串行冲刷）而 OPC UA 与 REST/SSE 直接订阅 `PointCache`，不夸大「并行」。

上一轮（474 条、新增 1 条、钉住采集侧三时标此前零断言）补采集侧三时标：FR-RUN-07 一直**如实标注**
`Sample.DeviceTime`/`CollectedAt`/`MonoAt` 由生产采集路径（`DeviceActor` → `Pipeline.Process`）逐字段
真实填对「无自动化断言」，但这也意味着谁把 `MonoAt` 漏填、把 `DeviceTime` 用采集时刻覆盖、或把
`CollectedAt` 填成常量，都没人发现（`pipeline/*` 全是手工构造样本只验加工逻辑，驱动层用例只验
`RawSample` 带对端时标，没有一条走过完整链路）。新开 `engine/sample_carries_three_timestamps`：起一个
真实 `DeviceActor` + 驱动（每轮返回固定对端时标 `DeviceStamp`），轮询缓存收集两轮样本，断言 ① 驱动给的
`DeviceTime` 原样落进样本（不能被采集时刻顶替）；② `CollectedAt` 落在真实采集窗口 `[before, after]` 内、
逐轮不回退；③ `MonoAt` 非空，且两轮之间的单调 Δt 与墙钟 Δt 一致（<0.1 s）——这是「它真的是归一化的
单调时间，而不是 0/常量/乱填」的最强证据。非空验证：把 `Pipeline.Process(..., now, monoNow)` 的 `monoNow`
传成 `null`（模拟漏填）→ FAIL `the monotonic stamp is filled by the collection path`；恢复后 436 ms PASS。
文档同步：`testing.md` engine 组 22→23 并追加该条；FR-RUN-07 的「未断言」改为「已断言」并写实机制。

上一轮（473 条、新增 1 条、钉住写入三态里的 `timeout` 此前零断言）补。本轮补写入三态：FR-COL-11 声称写入有 `ok`/`disabled`/`timeout`
三态，并把它归到 `contract/write_returns_per_point_results`——但那个用例只断言「有一条结果、带 ok/quality
字段、未知设备 404」，三态一个都没碰（又一次「点名用例 ≠ 真断言」）。核对后：`ok` 由它本身钉住，
`disabled` 实际由 `contract/point_write_to_readonly_is_rejected` 钉住，而 `timeout` 此前**零断言**——
既没有 API 用例也没有驱动级用例（`loopback/silent_slave_times_out` 只测了读）。若驱动把传输层的
`DriverException.Timeout` 直接抛给调用方，REST 拿到的是异常而不是带 `timeout` 质量的逐条结果，前端
无法逐点显示「这台从站慢了」。新开 `loopback/write_to_silent_slave_times_out`：向只 accept、永不回包的
从站写入 → 断言逐条 `ok=false`、`QualityType.Exception`（线上 `bad`），且返回耗时接近配置超时而不是抛异常。非空验证：把
Modbus 驱动 `catch (DriverException)` 里的 `QualityMap.From(ex.Kind)` 改成 `Quality.Bad`（模拟「超时被
折成坏值、丢掉可重试语义」）→ FAIL `expected <Timeout>, got <Bad>`；恢复后 2.6 s PASS。文档同步：
`testing.md` loopback 组 16→17 并追加该条；FR-COL-11 纠正错误归属，把三态各自点名到真正断言它的用例。

上一轮（472 条、新增 1 条、钉住「热更新只重启受影响设备」此前零断言）补。FR-CFG-12 的标题就是「只重启受影响设备」，
但 `ApplyResult.Restarted`/`Unchanged` 与 `/api/v1/config/apply` 的 `restartedDevices` 从未被断言——既有
lifecycle 用例只查 `Removed`（下线）、设备数、配置应用成功，若 `ApplyAsync` 退化成「任何 apply 都拆掉重建
所有设备」它们照样全绿，而现场每次改配置都会抖动整串设备。FR-CFG-12 原文还错称
`contract/template_instantiates_and_applies_devices` 断言了 `restartedDevices`（实际那个用例从没看过它），
本轮一并纠正。新开 `lifecycle/hot_update_only_restarts_affected_devices`：两台设备只把 d1 周期从 50ms 改到
250ms（设备周期 + 点位周期都改），apply 后断言 `Restarted` 只含 d1、`Unchanged` 只含 d2、`Added`/`Removed`
为空；再用 actor 实例身份作最强证据——未改动的 d2 `Find` 必须返回**同一对象**（真没被拆过），改动的 d1 换成
新实例。非空验证：把 `Scheduler.ApplyAsync` 里的 `if (!changed && !channelChanged)` 改成 `if (false && ...)`
（模拟「任何 apply 都重启所有设备」）→ FAIL `exactly one device is restarted: expected <1>, got <2>`；
恢复后 6 ms PASS（9 条 lifecycle 连续通过，12.3 s）。文档同步：`testing.md` lifecycle 组 8→9 并追加该条；
FR-CFG-12 纠正错误声称 + 补新用例。

上一轮（471 条、无新增用例、加固 `sdk/register_rejects_duplicate_id` 一条软断言）补。FR-SDK-03 与 testing.md
的 sdk 组都声称「重复 `meta.id` 拒绝**且不覆盖先注册的驱动**」，但 `RegisterRejectsDuplicateId` 原来只做了
`registry.Get("dup"); t.Ok(true, "Get 取回的是第一个驱动，没有抛出")`——`Get` 找不到 id 才抛
`KeyNotFoundException`，「不抛」只证明 id 还在表里，没证明表里是第一个实例。若 `Register` 改成
「先写表再抛」留下半残状态、或 `Get` 返回后注册的对象，这条 `t.Ok(true)` 照样过，「不覆盖」实际
没被证明。改为断言 `ReferenceEquals(registry.Get("dup"), first)`——取回的引用必须就是先注册的那个
实例；first/second 赋不同 `Name` 让失败消息能分辨取到的是哪一个。非空验证：把 `Register` 的
`TryAdd` 失败分支改成先 `_drivers[id] = driver` 覆盖再抛（模拟半残状态）→ FAIL
`重复注册被拒后取回的仍是第一个驱动（第一个），实际取到的是（第二个）`；恢复后 10 ms PASS。
用例数不变（仍 6 条 `sdk/*`），基线仍 471。文档同步：`testing.md` sdk 组与 FR-SDK-03 把「不覆盖」
的具体机制（`ReferenceEquals`）写实。

上一轮（471 条、新增 1 条、钉住一键回滚 `config.rollback` 审计记录的 `requested`/`durationMs`/`restartedDevices` 三个 detail 字段此前零断言）补。本轮补回滚审计 detail：FR-CFG-10/FR-OPS-04 都把回滚
作为一次独立操作留痕在审计里（带切回的 version id、耗时、被重启的设备），但 `config/rollback`
的 detail 字段此前**零断言**——`audit/*` 只覆盖查询/seq 单调/轮转/损坏尾/分页，`config.rollback`
仅作为 action 字符串出现在 `audit/survives_restart` 里。新开 `contract/rollback_audit_carries_requested_duration_restarted`：
改一处设备名 apply 成 v2 后 REST 回滚到 v1（`POST /api/v1/config/rollback`，`confirm:true`），查
`GET /api/v1/audit?action=config.rollback` 断言 `detail.requested` 正是回滚到的版本 id、`detail.durationMs`
是非负整数、`detail.restartedDevices` 是数组且只含被重启的设备 id。非空验证：把 `requested` 写死成常量
→ FAIL；把 `restartedDevices` 从 detail 去掉 → FAIL（字段缺失）；把 `durationMs` 写成 `-1` → FAIL。
恢复后该条 1 条通过（2.2 s）。文档同步：`testing.md` contract 组 74→75 并追加该条；FR-CFG-10、FR-OPS-04
两处「无自动化断言」改为已钉。

上一轮（470 条、新增 1 条、钉住串口帧间隔计时的「超时后重新计时」此前零断言）补。
`protocol-status.md` 承诺帧间静默
「超时后同样重新计时，避免迟到响应撞进下一次事务」。`serial/rtu_waits_between_frames` 只在**成功路径**
量过两次请求间隔；超时路径同样重新计时这条没有断言——RTU/ASCII 两条 `RoundTripAsync` 的 `finally`
都调 `MarkFrameEnd`，但「超时→重发」时是否真的重置了计时起点，端到端没人钉过。
曾尝试在真实伪终端上复现（从站第一次沉默触发超时、第二次正常回复，量两次请求间隔），
但 3.5 字符时间在 300 bps 下约 128 ms 的信号被内核伪终端的调度噪声（约 50-100 ms）淹没，
退化与否的两次请求间隔分不开（退化 gap 实测 85-200 ms、正常约 200 ms，区间重叠），
且从站回复延迟在 20 ms 读超时下又会引入新的不稳定——这条端到端路径**无法稳定断言**。
改为直接钉底层状态机 `serial/bus_rearms_frame_gap_on_mark`：`SerialBus.MarkFrameEnd` 之后
`WaitFrameGapAsync` 必须等满静默，连续两次 `MarkFrameEnd` 之间各自从新时刻重新计时
（RTU/ASCII 的 `finally` 调用在源码可见，超时路径自然覆盖）。
非空验证：把 `MarkFrameEnd` 退化成「只第一次设值」（模拟超时路径不重新计时）→ FAIL
`a second mark re-arms the gap from now (took 0 ms, gap 120 ms)`（第二次 `WaitFrameGapAsync`
在旧时刻上看到 elapsed 已超 gap，直接返回不等待）。10 条 serial 用例连续 3 次全部通过
（4.9 s，新用例 241-242 ms）。文档同步：`testing.md` serial 组 9→10 并追加该条。

上一轮（469 条、新增 1 条、钉住 Outbox TTL 用单调时钟而非墙钟此前零断言，并附带修复生产代码 `CreatedAt` 必须走注入的 TimeProvider）补。
Outbox TTL：`architecture.md` 承诺「TTL 用单调时钟度量在盘上放了多久，不用墙钟：一次校时往前跳不会把积压判成过期」，但
`outbox/drops_expired_records` 用真实 `Task.Delay` 等过期——实现把 TTL 改成墙钟算年龄那条照样通过。
新开 `outbox/ttl_ignores_wall_clock_jump_but_drops_on_monotonic_expiry`：`FakeClock` 先把墙钟前跳 10 小时单调不动，
断言积压安然无恙；之后只拨单调时钟到过期才丢。非空验证：把 TTL 检查改成 `DateTimeOffset.UtcNow - CreatedAt` → FAIL
`expected <1>, got <2>`（墙钟在测试里不走，记录永不过期）。恢复后源码与 HEAD 的差异仅一行：
`DateTimeOffset.UtcNow` → `_time.GetUtcNow()`（CreatedAt 走注入 TimeProvider，与 `_enqueuedAt` 同源）。
14 条 outbox 用例连续 3 次全部通过（0.6-0.9 s，新用例 8-14 ms）。文档同步：`testing.md` outbox 组 13→14 并追加该条。

上一轮（468 条、新增 1 条、钉住引擎调度「到期的多桶合并成一次读取」此前零断言）补。
引擎分桶合并：`architecture.md` 与 `DeviceActor` 注释都承诺
「同一轮里到期的桶合并成一次读取，分两次调用只会多一轮往返」，但
`engine/point_interval_overrides_device_period` 数的是**每个点位**被读几次——合并坏成「每桶各发一次」时，
每个点位仍各读一次，那条照样通过。新开 `engine/due_buckets_merge_into_one_read`：抓启动后**第一轮**
（所有桶共用启动相位、首轮两个桶同时到期），让驱动首轮读到达即交出「本轮读到的点位集合」并阻塞，
断言**同一次** `ReadAsync` 同时带了 fast 与 slow。非空验证：把合并逻辑改成逐桶各发一次读 → FAIL
`the merged first round carries the slow point in the SAME call`（0.2 s，非超时）。恢复后 22 条 engine 用例
连续 3 次全部通过（4.1-4.7 s，新用例 29-117 ms）。文档同步：`testing.md` engine 组 21→22 并追加该条；
`architecture.md` 已有该承诺，无需新增。

上一轮（467 条、新增 3 条、钉住 SSE 扇出队列的背压语义此前零断言）补。`SseHub` 的注释承诺「每个连接一个有界队列、慢了就丢最旧、
绝不因为一个慢客户端把采集主链路堵住」，但既有 SSE 用例走的都是 REST 端到端路径、客户端一直在读，
队列永远填不满，**丢最旧那条分支从未被执行过**。直接驱动真实 `SseHub` 写三条（触发队列满要上千条事件，
走真实采样得等上百秒；这里断言的正是 hub 自身的入队语义）：`sse/queue_drops_oldest_when_full`（容量 1000、
丢最旧留最新）、`sse/publish_never_blocks_on_a_slow_subscriber`（不读的订阅者不拖住发布端、内存有界）、
`sse/finished_subscription_releases_its_slot`（关闭连接归还名额——名额就是 50 路并发上限的判据）。
非空验证分两组互不遮蔽的扰动，全部干净判负（0.1–0.4 s，非超时）：队列改无界 → FAIL
`expected <1000>, got <1500>` 与 `expected <1000>, got <5000>`（内存随采集线性增长）；只去掉
`FullMode = DropOldest`（退回默认 Wait、`TryWrite` 失败）→ FAIL `expected <502>, got <2>` 与
`expected <5000>, got <1000>`（丢的是**最新**，客户端恢复后拿到陈旧数据却以为是当前状态）；
去掉 `_hub.Remove(_subscriber)` → FAIL `expected <1>, got <2>`。恢复后源码与 HEAD 一致，
三条连续 3 次稳定通过（0.3–0.4 s）。顺带把这条此前只写在代码注释里的承诺补进
`northbound-api.md` 的 SSE 一节（含「被丢掉的事件不补发、要历史请查 journal」）。
文档同步：`testing.md` 新增 `sse/* | 3` 一行；requirements-traceability.md 基线 464→467。

上一轮（464 条、新增 1 条、钉住 SSE 空闲心跳真实发送此前零断言）补。`northbound-api.md` 事件表列 `heartbeat`
事件「空闲到间隔」发 `{ts}`，但所有既有 SSE 用例都用 `heartbeat=30` 且 10 秒内有样本，
`Task.WhenAny(waitRead, waitHeartbeat)` 的 heartbeat 一侧从未被触发过——文档承诺的「真的按间隔发」
零断言。心跳是 SSE 判活的唯一机制：缺失会让客户端一直等下去、掉线感知失灵，而现象是「数据流莫名
卡住」而非「连接已断」。新增 contract/sse_heartbeat_is_sent_when_idle：const 波形（值不变、死区不产生
新样本）构造空闲场景 + `heartbeat=1`，断言收到载荷带 `ts` 的 heartbeat 事件。非空验证：删除
`RestApi.Stream.cs` 里的心跳发送块 → rebuild → 实测 FAIL，文案
`a heartbeat event is sent once the link is idle`；恢复后源码与 HEAD 一致、用例 PASS（连续 3 次
8.6s/13.2s/9.2s 稳定通过，非 flaky）。过程中发现并修掉用例自身缺陷：读取必须用带超时的 linked token，
否则心跳被删时一条数据都不来、`ReadLineAsync` 永久阻塞，只能拖到 harness 超时（首次扰动 FAIL 文案为
`timed out after 180s`，不算有效证据），修行后 12.5s 干净判负。
文档同步：`testing.md` contract 组 73→74 并追加该条；requirements-traceability.md 基线 463→464。

上一轮（463 条、新增 1 条、钉住 SSE hello 握手事件回显此前零断言）补。本轮补 SSE hello 回显：`northbound-api.md` SSE 参数表
明确承诺客户端要拿 hello 里的 `filters` 回显核对订阅表达式是否被原样接受——写错分隔符不会
报错，流照样建立、hello 照样来，只是永远没有样本，回显是发现拼写错误的唯一线索；而
`heartbeatSeconds` 是客户端判活节奏的唯一依据。但既有 SSE 用例只断言了「流以 event: hello
开头」，从没读过 hello 的 data 载荷，四个字段（server/apiVersion/heartbeatSeconds/filters）
全部零断言。新增 contract/sse_hello_echoes_subscription：读 SSE 原始行解析 hello 载荷，
断言 server=uic、apiVersion 一致、heartbeatSeconds 回显请求的非默认值 42（而非默认 15）、
filters 原样回显订阅串 v1/temp。非空验证：删掉 hello 载荷里 filters 回显 → rebuild →
实测 FAIL，文案 `hello carries the filters array`；恢复后源码与 HEAD 一致、用例 PASS。
文档同步：`testing.md` contract 组 72→73 并追加该条；requirements-traceability.md 基线 462→463。

上一轮（462 条、新增 1 条、钉住 SSE heartbeat 范围校验 1..300 此前零断言）补。本轮补 SSE heartbeat 范围校验：`northbound-api.md` SSE 参数表
明列 `heartbeat` 取 1..300 秒（默认 15），但既有 SSE 用例都只用合法值（30 或上界 300），从
没发过越界值，范围判断零断言。新增 contract/sse_heartbeat_range_is_enforced：下界（0）与上界（301）
两个分支各自独立，都必须是 400 `request.invalid_parameter`；并钉住 1 与 300 本身放行，否则「夹取」
实现会把合法值也拒了。非空验证：删掉 `RestApi.Stream.cs` 里 heartbeat 范围校验 → rebuild →
实测 FAIL，文案 `heartbeat=0 is rejected (below the lower bound): expected <BadRequest>, got <OK>`
（越界值反而被接受）；恢复后源码与 HEAD 一致、用例 PASS。
文档同步：`testing.md` contract 组 71→72 并追加该条；requirements-traceability.md 基线 461→462。

上一轮（461 条、新增 1 条、钉住 SSE 事件 id device:point:seq 此前零断言）补。本轮补 SSE 事件 id：`northbound-api.md` SSE 一节明列每条事件带
`id: device:point:seq` 用于客户端去重/重连对齐，但既有 SSE 用例只解析了 event:/data:，id 行零断言。
新增 contract/sse_events_carry_id：读 SSE 原始行，断言 id 行以 `v1:temp:` 开头且 seq 分量是正整数。
非空验证：删掉 `RestApi.Stream.cs` 里 id 行写入 → rebuild → 实测 FAIL，文案
`the first sample event carries an id line`（id 缺失时为 null）；恢复后源码与 HEAD 一致、用例 PASS。
文档同步：`testing.md` contract 组 70→71 并追加该条；requirements-traceability.md 基线 460→461。

上一轮（460 条、新增 1 条、钉住 SSE 反向代理响应头 Cache-Control/X-Accel-Buffering 此前零断言）补。本轮补 SSE 反向代理响应头：`northbound-api.md` SSE 一节明列
响应头必须带 `Cache-Control: no-cache, no-transform` 与 `X-Accel-Buffering: no`——前者阻止中间件对
SSE 事件流做压缩/改写（否则 gzip 缓冲导致「数据不动」），后者明确告诉 nginx 不要缓冲；但既有 SSE
用例只断言了事件内容（hello/过滤/并发上限），响应头零断言。新增 contract/sse_response_headers_are_set：
建一条 SSE 流，断言 Cache-Control 同时含 no-cache 与 no-transform、X-Accel-Buffering 为 no。非空验证：
删掉 RestApi.Stream.cs 里这两行 → rebuild → 实测 FAIL，文案 `Cache-Control carries no-cache, was <>`
（响应头缺失时为空字符串）；恢复后源码与 HEAD 一致、用例 PASS。
文档同步：`testing.md` contract 组 69→70 并追加该条；requirements-traceability.md 基线 459→460。

上一轮（459 条、新增 1 条、钉住写后确认 confirm:true 回读不一致此前零断言的 verify.mismatch 结果码）补。本轮补写后确认 `verify.mismatch`：`northbound-api.md` 写一节明列 confirm:true 会立即回读并比较，不一致时逐条结果 ok=false / quality=uncertain / error 以 verify.mismatch 开头；但 ContractTests 里这条路径零断言——既有 confirm 相关用例要么不传 confirm、要么值完全一致隐式通过，从未触发「不一致」。用 sine 波形写入一个大值 9999，回读拿到持续变化的正弦值必然不匹配；DataValue.Matches 的 1e-6 容差对这种量级差异不起作用。新增 contract/write_confirm_mismatch_is_reported：断言 ok=false / quality=uncertain / error.StartsWith("verify.mismatch") / error 包含写入值 9999。非空验证：删掉 VerifyWriteAsync 里的 mismatch 检查 → rebuild → 实测 FAIL，文案 `a verify mismatch is not ok: expected <False>, got <True>`（不匹配的值反而标成 ok）；恢复后源码与 HEAD 一致、用例 PASS。另：verify.readback_failed（回读本身抛异常）已由引擎层 EngineTests.WriteReadbackFailureIsNotAWriteFailure 用 ScriptedDriver ThrowOnRead 钉住，REST 层 outcome.Error 是纯透传（DeviceActor.cs:840），不编造重复 REST 用例。
文档同步：`testing.md` contract 组 68→69 并追加该条；requirements-traceability.md 基线 458→459。

上一轮（458 条、新增 1 条、钉住写端点 REST 层 comm_error 逐点结果码此前零断言）补
[testing.md](testing.md) 最新一轮为准）。本轮补写端点 `comm_error` 逐点结果：`northbound-api.md` 错误表与写一节明列 `comm_error` 是合法质量码，但写端点 REST 层 catch 块（`RestApi.Devices.cs:372-378`）把引擎 `WriteAsync` 整体抛异常转成逐点 `comm_error` 这条路径**零断言**——引擎层有 `CommErrorBatchIsRetried` 钉住「返回坏质量批」路径，但 REST 逐点结果码的「整体抛异常」路径是另一条代码线。`VirtualDriver fault=disconnect` 时写路径整体抛 `DriverException.Connection`，直接冒到 REST catch 块；`DeviceActor.WriteAsync` 没有 offline 前置检查，确保请求到达驱动。新增 `contract/write_driver_disconnect_is_comm_error`：配置设备加 `fault:disconnect` 标签 → REST 写入 → 断言逐点结果 ok=false / quality=comm_error / error 带连接失败信息；`temp` 照常写入的对照已隐含在单点写入的 ok=false 里。非空验证：删掉 catch 块 → rebuild → 实测 FAIL，文案 `a driver disconnect becomes per-item comm_error, not a 4xx/5xx: expected <OK>, got <InternalServerError>`（500 而非 200）；恢复后源码与 HEAD 一致、用例 PASS。
文档同步：`testing.md` contract 组 67→68 并追加该条；requirements-traceability.md 基线 457→458。

上一轮（457 条、新增 1 条、钉住写端点逐点「未知点位」拒绝此前零断言的 `point.not_found` 结果码）钉住写端点 `point.not_found` 逐条结果：`northbound-api.md` 写一节明列
三个逐点结果码，其中「点位不存在」的格式是 `point.not_found: '<id>' is not configured`（HTTP 仍 200、
quality=bad）。但既有写端点逐点结果码测试只覆盖了 `point.not_writable`（只读）与 `value.type_mismatch`
（类型不符），「未知点位」这条**零断言**——读端点的 404 只钉了错误信封，写端点的 per-item 结果码是独立路径；
删掉 `RestApi.Devices.cs` 里 `point is null` 的分支，对应的写入会走到 `matched.Point` 抛 NullReferenceException
冒成 500 `internal.error`，而非优雅地返回逐条结果。新增 `contract/write_unknown_point_is_rejected_per_item`：
批量写一个不存在的 `nosuch` + 一个存在的 `temp` → 断言 `nosuch` 的逐条结果 ok=false / quality=bad /
error 精确匹配文档格式；`temp` 照常成功，证明拒绝逐点、不株连同批。非空验证：删掉 `point is null`
分支 → rebuild → 实测 FAIL，文案 `an unknown point fails inside the per-item result, not as a 4xx:
expected <OK>, got <InternalServerError>`（500 而非 200）；恢复后源码与 HEAD 一致、用例 PASS。
文档同步：`testing.md` contract 组 66→67 并追加该条；requirements-traceability.md 基线 456→457。
上一轮（456 条、新增 1 条、钉住写端点逐点类型校验此前零断言的 `value.type_mismatch` 结果码）补
写入值必须按点位工程量/类型提交，代码 `RestApi.Devices.cs` 在写提交到驱动之前用 `item.Value.Type != point.DataType`
逐点校验，类型不符就把它标成 per-item 结果 `ok:false`、`quality:bad`、error 以 `value.type_mismatch` 开头（HTTP 仍 200，
与 `point.not_writable` 同属批量写入的逐点结果）。但既有写用例写的都是类型匹配的値，这条此前**零断言**——删掉那段
校验，类型不符的值会被一路送到引擎/驱动，要么在更深处以更含糊的方式失败，要么被静默塞进寄存器，现场看不出是
「值类型写错」。新增 `contract/write_value_type_mismatch_is_rejected`：给 float64 的 temp 发一个 uint16 值 →
断言逐点结果 ok=false / quality=bad / error 以 `value.type_mismatch` 开头；同批再放一个类型正确的 flag 写入，证明拒绝
是逐点、不株连同批其它写入。非空验证：删掉那段类型校验 → rebuild → 实测 FAIL，文案
`a value whose type does not match the point dataType is not ok: expected <False>, got <True>`（uint16 写 float64 反而成功）；
恢复后源码与 HEAD 一致、用例 PASS。文档同步：`testing.md` contract 组 65→66。
上一轮（455 条、新增 1 条、钉住文档点名但 MQTT 通道零断言的破坏性命令拒绝）补 `outbox.drop` 的 MQTT 拒绝：`northbound-api.md` 下行命令一节明列
「`config.rollback` 与 `outbox.drop` 固定返回 `command.forbidden`：这一版 MQTT 命令没有用户身份……丢弃队列必须
留在可挂 Bearer Token 的 REST 上」。但既有 `command_privileged_action_is_forbidden` 只发了 `config.rollback` 一条，
`outbox.drop` 从未被 MQTT 用例点过名——删掉 `CommandExecutor` 里那道 `Require(scope, CommandScope.OutboxDrop, ...)`
守卫（它先于 confirm 检查触发），匿名通道就能清空待投递数据，而整套命令测试照样全绿。新增
`mqtt/command_destructive_drop_is_forbidden`：带 confirm:true 发 `outbox.drop` → 断言 `ok:false` 且
`error.code == command.forbidden`（用 null 安全访问，让删门后的退化路径得到干净 FAIL 文案）。非空验证：
删掉那道 Require → rebuild → 实测 FAIL，文案 `expected <command.forbidden>, got <null>`（删门后变成 not-implemented、
无 error 字段）；恢复后源码与 HEAD 一致、用例 PASS。文档同步：`testing.md` mqtt 组 36→37。
上一轮（454 条、不新增用例、把既有契约断言补到文档声称的字段粒度）补 `auth.forbidden` 的 `details.permission`：`northbound-api.md`
错误表 line 138 写明「`details` 里带 `permission`」，但两处抛点（`RestApi.cs:79` 中间件门、
`RestApi.Config.cs:167` 命令查表）此前都不传 `details`——`JsonDefaults` 又设了 `WhenWritingNull`，
所以信封实际**根本没有 details 字段**，权限只藏在 message 文本里。让 `ApiException.Forbidden`
接受可选 `details` 参数、两处抛点各传 `new { permission = ... }`，并把 `contract/auth_roles_are_enforced`
的 4 处 forbidden 断言各补一行 `error.details.permission`（`point.write`/`config.write`/
`device.control`/`audit.read`）。非空验证：把中间件门的 `details` 去掉 → rebuild → 实测 FAIL，
`GetProperty("details")` 抛 `KeyNotFoundException`；恢复后源码与 HEAD 一致、用例 PASS。
文档同步：`northbound-api.md` 错误信封段补一句 `details` 只在 `auth.forbidden` / `config.invalid`
出现，其余错误不写该字段。
上一轮（454 条、新增 1 条、把 host 入口一处只写在文档里的配置消费抽出来断言）补 `rest.staticRoot`：`northbound-api.md`
用 `cli.WebRoot ?? staticRoot ?? <base>/wwwroot` 选目录、并「目录含 index.html 才启用静态服务」。
但这段选择只发生在 host 入口——进程内契约用例构造的是 `RestApi`，根本不经过 `Program`，测试套件里
此前对它**零断言**（`SdkTests` 那几条是 `uic check` 与程序集边界，够不到这里）。为了有真实落点，
本轮把那 6 行选择逻辑抽成 `Program.ResolveWebRoot` 纯函数（行为不变，`RunAsync` 改为调用它），
新增 `host/web_root_precedence`：用宿主真实调用的同一份逻辑断言三级优先级（`--web` 覆盖
`staticRoot` 覆盖默认 `wwwroot`）与 index.html 门槛（配了目录但缺 index.html 不得启用静态服务）。
非空验证：把 `?? configuredStaticRoot` 配置层去掉（等价于 staticRoot 失效）→ rebuild → 实测 FAIL，
文案 `staticRoot overrides the default wwwroot: expected <.../configured>, got <.../wwwroot>`；
恢复后源码与 HEAD 一致、用例 PASS。文档同步：`testing.md` 新增 `host/*` 组（1 条）。
上一轮（453 条、新增 1 条、给一处安全相关的配置门补上断言）补 `northbound.mqtt.commands` 的「默认关」断言：`configuration.md`
写得很清楚——`commands` 默认 `false`，而这一版 MQTT 命令没有用户身份（TLS 只保护链路、不认证发布者），
所以「默认关」就是唯一的防线；代码里 `GatewayRuntime.ConfigureSinks` 也确实用 `if (mqtt.Commands)`
决定要不要 `new MqttCommandSink`（构造时登记订阅）。但整套 `mqtt/command_*` 用例都是直接
`new MqttCommandSink`（测试内的 `Options` 写死 `Commands = true`），**绕开了那道门**——把
`if (mqtt.Commands)` 删掉、或把默认值改成 `true`，那些用例照样全绿，而线上会悄悄多出一条
任何人可写的匿名命令通道。新增 `lifecycle/mqtt_commands_stay_closed_until_enabled`：走真实
`GatewayRuntime.CreateAsync` + `ApplyConfigAsync`，MQTT 指向测试内 Broker——`commands=false` 时
先等到 sink 连上并补发 `uic/lifecycle-site/$birth`（证明它确实活着、在发布），再断言 Broker
上命令主题 `uic/lifecycle-site/$command` 零订阅；随后 apply 一份 `commands=true` 的配置，等到
命令主题被订阅，证明门确实由配置控制、不是死码。非空验证：把 `if (mqtt.Commands)` 改成 `if (true)`
→ rebuild → 实测 FAIL，文案 `commands=false must not subscribe to the command topic (subscribed:
uic/lifecycle-site/$command)`；恢复后源码与 HEAD 一致、用例 PASS。文档同步：`testing.md`
lifecycle 组 7→8。
上一轮（452 条、新增 1 条、给一处只写在文档里的配置上限补上断言）补 `storage.outboxMaxBytes` 的断言：`configuration.md`
把它写成「队列字节上限（256 MiB）」，`OutboxQueue.Enqueue` 的裁剪条件确实是
`Count > MaxRecords || EstimateBytesLocked > MaxBytes`（两条 OR 支路），但 outbox 既有用例只压过
条数上限（`drops_oldest_when_full` 用 `maxRecords:3`）和 TTL（`drops_expired_records` 用 `ttl:50ms`），
**字节上限这条 OR 支路此前零断言**——把 `|| EstimateBytesLocked() > options.MaxBytes` 整段删掉，
队列会无上限涨、所有 outbox 用例照样全绿，文档承诺的「字节上限」其实没人守。新增
`outbox/drops_oldest_when_byte_cap_reached`：把条数上限保持默认 10 万、只把 `MaxBytes` 压到 100
（每条记录 `payload.Length+48`、2 字符载荷每条 50 字节，上限容得下 2 条），连发 4 条 → 断言
`Pending==2`、`Bytes==100`（正好卡在上限）、`DroppedTotal==2`，且存活的是最新的 `r3`/`r4`
（丢最旧）。条数放到默认 10 万是为把触发唯一钉在字节支路上：删掉字节分支后实测 FAIL，
文案 `the queue is capped by bytes, not by the record count: expected <2>, got <4>`；恢复后源码与
HEAD 一致、用例 PASS。文档同步：`testing.md` outbox 组 12→13，并把「三重上限」展开成
「条数/字节/TTL 各有独立用例、字节那条专压字节支路」。
再上一轮（451 条、新增 1 条、让一处死配置真正生效）补 `northbound.mqtt.publishedSnapshotOnStart`：`configuration.md`
把这个开关写成「启动时补发一次当前快照」（默认 `true`），但全仓只有定义和文档、**没有任何代码读它**——
`MqttSink.OnConnectedAsync` 每次连上 Broker 都无条件回放全部已知 `$state`，所以「关掉回放」这件事
根本不存在，文档承诺的是个空开关。该轮让开关真正生效：`$birth` 仍每次连上补发（Broker 重启会清
retained，网关在线标记不能丢），已知 `$state` 的回放由该开关控制。新增 `mqtt/snapshot_replay_can_be_disabled`：
用测试内 broker 连上 → 发一条状态 → 断线重连 → 断言 `$birth` 仍补发、`$state` 计数在 2.5 s 稳定窗口后
仍是 1（确认回放确实没发生，而不是取样太早）。非空验证：把守卫改成恒真（即恢复无条件回放）→ 实测
FAIL，文案 `the disabled snapshot replay leaves the last known state alone (waited 2500 ms): expected <1>, got <2>`；
恢复后源码与 HEAD 一致、用例 PASS。文档同步：`configuration.md` 把字段说明改成实际语义（每次连上都生效、
只影响状态回放），并说明 `OnStart` 属历史命名、关掉后订阅者应自己拉快照。
上一轮（450 条、新增 1 条、修一处缺陷）钉住「配置类端点收到 JSON 合法但不是对象的请求体」不许冒成
500 `internal.error`：错误表 `northbound-api.md` 的 500 行明列这个码，但此前**零断言**；更要紧的是它对
「请求体形状写错」也可达——`ReadConfigTextAsync` 用 `root.TryGetProperty("config"/"json")` 判断是不是
`{ "config": ... }` 信封，而 `JsonElement.TryGetProperty` 在根节点不是对象（数组、数字、字符串）时会抛裸
`InvalidOperationException`，一路冒到最外层兜底 catch 就是 500 `internal.error`，把客户端格式错误误报成网关
故障，与同一段代码里「请求体不是 JSON 就归 422，这明显是调用方的问题」自相矛盾。本轮先用量例拿到 RED 证据
（`POST /api/v1/config/validate` 传 `[]` → 实测 500），再用探针断言确认那个 500 的 `error.code` 就是
`internal.error`，然后修 `ReadConfigTextAsync`：根节点非对象时原样交给 `ConfigStore` 解析，由它按
「配置必须是 JSON 对象」给出问题清单。新增 `contract/config_non_object_body_is_client_error` 钉住三个调用点：
`validate` → 200 + `valid:false` + 非空 `problems[]`；`import` → 422 `config.invalid`（它连迁移都做不了时
直接拒绝，与 `schemaVersion` 高于本版本一致）；`apply` → 422 `config.invalid`；并复核 `/api/v1/devices`
仍正常，坏请求没动过运行中的配置。非空验证：把守卫条件改成恒假（等价于回退修复）→ 实测 FAIL
（`a JSON array body is a client problem, not a gateway fault: expected <OK>, got <InternalServerError>`），
恢复后源码与 HEAD 一致、用例 PASS（4.4 s）。顺带记录：修复后 500 兜底只剩真正未预期异常，
**不存在**确定性的 API 输入路径，按口径不为它编造用例，只保留这处已修掉的真实可达证据。
验证受工作站他人进程占满影响（load 常 4-12、`mount.ntfs` 持续高占用），靠低负载窗口跑成。
本轮同批还把错误表最后一处零断言 `service.not_ready` 按口径**标注为不可达的防御性分支**，不加用例：
宿主在起 HTTP 之前先 bootstrap 配置（配置非法直接退出，退出码 2/3），`CreateNorthboundContext`
传进来的 config/auth/audit 在运行时构造时就都非空，各处的 `?? throw NotReady(...)` 只防将来
构造顺序被改坏；没有确定性的外部输入能触发它，强行构造只能改内部状态，那种用例证明的是测试自己。
文档 `northbound-api.md` 的 503 行与 `ApiException.NotReady` 的注释都已按此写清。
上一轮（449 条、新增 1 条）钉住「向不可写点位写入」的逐条结果码 `point.not_writable`：错误表
`northbound-api.md` 的端点专属段明列这个码，但此前**零断言**——既有写用例（`write_returns_per_point_results`、
`write_values_are_engineering_units`）写的都是可写点位，从没有配置 `writable: false` 的点位来走过这条路径。
它**不是 4xx**：写端点把批量里每个点位各自判一遍，不可写的点位不抛异常，而是在自己的结果里标
`ok: false` / `quality: "bad"` / `error: "point.not_writable"`，整批仍是 HTTP 200，其余点位照常写入
（`RestApi.Devices.cs` 的 `ExecuteWritesCoreAsync`，`if (!point.Writable)` 分支）。新增
`contract/point_write_to_readonly_is_rejected` 用「序列化配置 → 加一个 `writable: false` 的点位 → 解析」
（与 `write_values_are_engineering_units` 改配置同一套路）把它配置进来，写它并断言 HTTP 200 + `results[0]`
的 `point == "ro"`、`ok == false`、`quality == "disabled"`、`error == "point.not_writable"`。非空验证（同一 DTO 字面量里的三处字段各自独立扰动、逐个运行期实测；TUnit 首断言即停，每次只留一个扰动）：
（1）把抛点的 `"point.not_writable"` 改成 `"point.not_writable_x"` → 实测 FAIL（`error` 断言命中，`got <point.not_writable_x>`）；
（2）把 `"disabled"` 改成 `"disabled_x"`（error 不动）→ 前面的 `ok == false` 断言仍过、`quality` 断言 FAIL（`got <disabled_x>`）；
（3）把 `ok` 的 `false` 改成 `true`（另两处不动）→ `ok` 断言 FIRST 命中 FAIL（`expected <False>, got <True>`），
证明三处都不是「凑数断言」。三处各自恢复后源码与 HEAD 字节一致、用例 PASS。验证受工作站他人进程占满影响（load 常 6-12、
`mount.ntfs` 持续高占用），靠后台监视器等低负载窗口跑成。
上一轮（448 条、新增 1 条）钉住口令策略拒绝 400 `auth.weak_password`：错误表
`northbound-api.md` 的 400 行明列这个码，但此前**零断言**——既有用例要么不传口令（服务端生成合法临时口令，
见 `user_create_rejects_invalid_id`）、要么用合法的强新口令（见 `auth_change_password_rejects_wrong_current`），
刻意绕开了口令校验。`UserStore.ValidatePassword` 有**三条独立分支**，分别由三个 REST 调用点到达，上轮
新增 `contract/weak_password_is_rejected` 三条都钉住：（1）太短（&lt; 8 字符）→ 新建账号时显式给弱口令
（`RestApi.Users` 的 create）；（2）太长（&gt; 128 字符）→ 重置一个已有账号的口令（`RestApi.Users` 的
reset-password）；（3）与当前口令相同 → 改密时把新口令设成当前口令（`RestApi.Auth` 的 change-password）。
三条都必须是 400 + `error.code == auth.weak_password`；另复核被拒的创建没留下半拉账号（`/api/v1/users`
里没有 `weak-short`）。用「合法强口令」作对照、把弱口令三条分支分别触发，code 一眼分清是「口令太弱」
而不是「id 写错」或「当前口令错」。非空验证（三条分支各自独立扰动，全部运行期实测；TUnit 首断言即停，
每次只留一个扰动、单独跑）：（1）`ValidatePassword` 长度下限分支 code 改成 `auth.weak_password_short` →
实测 FAIL（太短断言）；（2）长度上限分支改成 `auth.weak_password_long`（下限不动）→ 太短断言仍过、太长安言
FAIL；（3）「与当前相同」分支改成 `auth.weak_password_same`（前两条不动）→ 太短/太长安言仍过、相同断言 FAIL，
证明是第三条独立分支。三处各自恢复后源码与 HEAD 字节一致、用例 PASS。验证受工作站他人进程占满影响
（load 常 7-12、`mount.ntfs` 持续高占用），靠后台监视器等低负载窗口跑成。
再上一轮（447 条、不新增用例）加强既有 `contract/auth_roles_are_enforced` 的断言，钉住越权/权限拒绝的 `auth.forbidden`：
错误表 `northbound-api.md` 的 403 行明列这个码，但 `auth_roles_are_enforced` 此前只断言了 4 处 403 的
**状态码**、从没点名 `error.code`——403 也可能是 `auth.password_change_required`（未改临时口令）或别的码，
运维要看 code 分清「权限不够」还是「得先改密」。本轮在既有 4 条 403 上各补一句 `error.code == auth.forbidden`，
覆盖两个**独立抛点**：通用权限中间件（`RestApi.cs`——端点用 `RequirePermissionAttribute` 声明权限，viewer 写点位、
apply 配置、读审计都走这里，缺权限或端点没声明权限都抛 `auth.forbidden`）与命令按动作查表（`RestApi.Config.cs`——
`/api/v1/commands` 的权限取决于 action，路由层只能标 `system.read` 下限，`driver.restart` 需要更高权限，由这张表抛
同一种 403）。两处各自可能被删，故分别点名。非空验证（两处独立扰动，全部运行期实测）：（1）把中间件 `RestApi.cs`
的 code 改成 `auth.forbidden_mw` → 实测 FAIL（第一条 code 断言「a point-write denial names auth.forbidden」命中）；
（2）把命令表 `RestApi.Config.cs` 的 code 改成 `auth.forbidden_cmd`（中间件不动）→ 前三条断言仍过、只有命令那条
「a command denial names auth.forbidden」FAIL，证明是**另一个**抛点。两处各自恢复后源码与 HEAD 字节一致、用例 PASS。
上一轮（447 条、新增 1 条）钉住静态 API Token 改密被拒的 `auth.not_a_user`：
错误表 `northbound-api.md` 的 400 行明列这个码，但此前**零断言**——`RestApi.Auth.cs` 的
`POST /api/v1/auth/password` 在读完鉴权、读请求体**之前**就判 `principal.IsApiToken`，直接返回
400 `auth.not_a_user`（「静态 API Token 不是账号，没有口令可改」）。这个守卫不能删：静态 API Token
带 `Roles.Admin` + `Permissions.All`，能过所有权限门，若守卫被删，改密会一路走到
`CheckPassword(principal.Id, ...)` 的「当前口令错」400 `auth.invalid_password`——管理员会以为是自己
口令记错了，实际是这个身份根本没有口令可改，处置方向完全不同。新增
`contract/auth_change_password_rejects_api_token`：用静态令牌（`contract-token`，身份 `api-token`）
打 `POST /api/v1/auth/password`（带一份合法请求体，因为守卫在解析请求体之前）→ 400 +
`error.code == auth.not_a_user`，明确点名「这个身份不是账号」而不是「凭据错」。非空验证：把抛点 code
由 `auth.not_a_user` 改成 `auth.not_a_user_x` → 实测 FAIL `the code says this identity is not a user
account, not a password mistake: expected <auth.not_a_user>, got <auth.not_a_user_x>`；恢复后源码与 HEAD
字节一致、用例 PASS（10.0 s 与 4.8 s）。验证受工作站他人进程占满影响（load 常 6-8、`mount.ntfs`
持续高占用），靠后台监视器等低负载窗口跑成。
上一轮（446 条、新增 1 条）钉住登录凭据错误 `auth.invalid_credentials` 的「不做账号枚举」不变量：
错误表 `northbound-api.md` 的 401 行明列这个码，但既有 `contract/auth_login_is_rate_limited` 只断言「错口令 = 401」这个
**状态码**、从没点名 `error.code`；更要紧的是，「口令错」与「用户不存在」必须给出**完全相同**的 code 与 message——否则
错误信息本身就变成了一个账号枚举接口（攻击者拿一个用户名试一次，凭返回 code 就能判断账号是否存在），这条安全约束
此前**零断言**。`AuthService` 的 switch 里 `Disabled → 403 auth.user_disabled`、`Ok → 成功`、`default`（同时兜住
`NoSuchUser` 与 `BadPassword`）→ 401 `auth.invalid_credentials`。新增 `contract/auth_invalid_credentials_does_not_distinguish`：
用「已知 admin 配错口令」与「不存在的用户名」各打一次登录，断言两次都是 401 + `error.code == auth.invalid_credentials`
（逐字相同），且 message 也逐字相同；两次失败远低于每分钟 5 次的锁定阈值（`MaxFailures = 5` / `FailureWindow = 1 min`），
不会触发 429。非空验证（两条断言各自独立扰动，全部运行期实测）：（1）把 default 分支的 code 改成 `auth.invalid_credentials_x`
→ 实测 FAIL `a wrong password names auth.invalid_credentials: expected <auth.invalid_credentials>, got <auth.invalid_credentials_x>`
（错口令断言）；（2）为 `LoginCheck.NoSuchUser` 加一个独立 case 抛 `auth.no_such_user`（**模拟枚举泄露**：错口令仍走 default
的 `auth.invalid_credentials`，未知用户走新 code）→ 实测 FAIL `an unknown user names the same code — otherwise login enumerates
accounts: expected <auth.invalid_credentials>, got <auth.no_such_user>`（同 code 断言；错口令断言此时仍过，证明两条失败被
分别覆盖）。两处各自恢复后源码与 HEAD 字节一致、用例 PASS（5.2 s 与 4.9 s）。验证受工作站他人进程占满影响（load 常 7-10、
`mount.ntfs` 持续高占用），靠后台监视器等低负载窗口跑成。
上一轮（445 条、新增 1 条）补上一个**错误表漏列**的码——`user.invalid_id`：`northbound-api.md`
的 400 行此前只列了 `auth.weak_password` / `auth.invalid_password` / `user.invalid_role`，代码里 `UserStore.ValidateId`
与 REST 层明明会抛 `user.invalid_id`，却从没写进错误表、也没有任何用例断言——调用方按错误表写判断会漏掉这条。本轮两件事一起做：
（1）把 `user.invalid_id` 补进错误表 400 行（id 为空、超过 64 字符、或含字母/数字/`.`/`_`/`-` 之外的字符）；
（2）新增 `contract/user_create_rejects_invalid_id` 钉三种非法 id——空白（REST 层先拦，"'id' is required"）、含非法字符
（`ValidateId` 字符集检查）、超过 64 字符（`ValidateId` 长度检查），都必须是 400 + `error.code == user.invalid_id`；不传口令
（服务端生成合法临时口令），把拒绝原因唯一钉在 id 上，不让 `auth.weak_password` 抢在前面；另核对三次被拒都没留下半拉账号、
admin 仍在。非空验证（三处抛点各自独立扰动，全部运行期实测）：（1）REST 层空白抛点 code 改成 `user.invalid_id_rest` →
实测 FAIL `expected <user.invalid_id>, got <user.invalid_id_rest>`（空白断言）；（2）`ValidateId` 字符集抛点改成
`user.invalid_id_chars` → 实测 FAIL `got <user.invalid_id_chars>`（非法字符断言，空白断言仍过）；（3）`ValidateId` 长度抛点
改成 `user.invalid_id_len` → 实测 FAIL `got <user.invalid_id_len>`（超长断言）。三处各自恢复后源码与 HEAD 字节一致、用例
PASS（31.1 s 与 4.6 s）。验证全程受工作站他人进程占满影响（load 常 10-36），靠后台监视器等低负载窗口才逐个跑成。
上一轮（444 条、新增 1 条）补上错误表 400 行 `auth.invalid_password` 的覆盖——这个码此前**零断言**：
`contract/auth_change_password_rejects_wrong_current` 拿一个干净会话（建账号→首次改密后 mustChangePassword=false 的会话），
用**错误的当前口令** + 一个**合法的强新口令**改密 → 400 + `error.code == auth.invalid_password`；并核对被拒后的原子性——
真实口令仍能登录（`SignInAsAsync` 会把初始口令改成 `<初始>-changed`，这里用那个真值）、错误尝试里的新口令永远登不进。
当前口令校验在 `ValidatePassword`/`SetPassword`/会话吊销之前，所以被拒的改密不留任何副作用；用「合法的新口令」而不是弱口令，
把拒绝原因唯一钉在「当前口令错」上，不与 `auth.weak_password`（口令太弱）、`request.invalid`（坏请求）混淆——运维改密时
输错当前口令，要能一眼看到是「口令不对」而不是别的 400。非空验证：把 `RestApi.Auth.cs` 的抛点 code 由 `auth.invalid_password`
改成 `auth.invalid_password_perturbed` → 实测 FAIL `expected <auth.invalid_password>, got <auth.invalid_password_perturbed>`；
恢复后源码与 HEAD 字节一致、用例 PASS（13.4 s）。验证期间工作站长期被他人进程占满（`mount.ntfs` 60% CPU、多个 java/beam），
一度连 `health_and_version_are_public` 都超 runner 的 180 s 硬超时；后来用后台监视器等真正的低负载窗口才跑成。第一版用例
误把初始口令当成「真实口令」导致原子性断言假失败（`SignInAsAsync` 其实会把口令改成 `<初始>-changed`），已修正为用真值。
上一轮（443 条、加强既有用例不增条）给停用账号登录的拒绝补上 code 断言——`auth.user_disabled` 此前**零断言**：`auth_users_require_manage`
早已测到「停用账号登录返回 403」，但只断言了 HTTP 状态码、没点名 `error.code`。403 也能是别的码（越权、未改临时口令），状态码对了 code
却漂移也没人发现；而「停用」是管理员主动做的决定，与「口令错」（用户自己输错）、「越权」（权限不足）的处置方向完全不同，运维要从
code 一眼分清。加强后断言 `error.code == auth.user_disabled`。非空验证：把 `AuthService` 的停用抛点 code 由 `auth.user_disabled` 改成
`auth.account_disabled` → 实测 FAIL `expected <auth.user_disabled>, got <auth.account_disabled>`；恢复后源码与 HEAD 字节一致、用例 PASS
（49.8 s）。
上一轮（443 条、新增 1 条）补上错误表 400 行 `user.invalid_role` 与 409 行 `user.exists` 的覆盖——这两个码此前**零断言**：
`contract/user_create_rejects_duplicate_and_unknown_role` 钉住四件事——
（1）建账号给不存在的角色 → 400 `user.invalid_role`（`UserStore.Create` 抛点）；
（2）重名创建 → 409 `user.exists`；
（3）PUT 给不存在的角色 → 400 `user.invalid_role`（`UserStore.Update` 抛点，**与 Create 是两条独立
抛点**，只钉一条则另一条校验被删也没人发现）；
（4）两条原子性复核——被拒的创建不留半拉账号、被拒的更新不改原角色（角色校验在写入之前）。
两条 code 让调用方一眼分清「名字占了」（换名即可）与「角色根本不存在」（改参数），不会混成一个
通用 400/500。非空验证（TUnit 首断言即停，故三轮独立扰动各自精确命中，全部运行期实测）：
（1）`Create` 角色码 `user.invalid_role` 改成 `user.invalid_role_create` → 实测 FAIL
`expected <user.invalid_role>, got <user.invalid_role_create>`；
（2）`user.exists` 改成 `user.exists_conflict` → 实测 FAIL
`expected <user.exists>, got <user.exists_conflict>`；
（3）`Update` 角色码改成 `user.invalid_role_update` → 直接调用 `UserStore.Update` 的独立白盒探针
实测：扰动态抛 `status=400 code=user.invalid_role_update`（断言 `user.invalid_role` 即 FAIL）、
恢复态抛 `status=400 code=user.invalid_role`（PASS）——用探针是因为那段时间工作站内存/swap 抖动
（load 20–60、swap 打满）导致测试宿主启动超 180s 硬超时，而探针只启一次 runtime、不经 Kestrel。
三轮各自恢复后源码与 HEAD 字节一致，干净态用例 PASS（38.4 s）。
上一轮（442 条、新增 1 条）补上错误表 409 行里此前零断言的 `user.cannot_delete_self` ——
不能删除自己的账号。它和上一轮的 `user.last_admin` 不同：判的是**身份**（`principal.Id == id`），
不是角色。静态 API Token 的身份是 `api-token`（不是任何用户），所以上一轮恰好绕开了它；要真正落到这条，
`contract/user_cannot_delete_self_is_protected` 必须**以 admin 本人登录**（首次开机口令带
`MustChangePassword=true`，除改密/me/logout 外的路径都被 `auth.password_change_required` 挡住，
故先按现场流程改一次密拿到干净会话），再拿自己的会话删自己 → 409 + `user.cannot_delete_self`
（该检查在 `Delete`/`last_admin` 之前命中）。光断言「自删被拒」不够——那可能只是「管理员不能删任何账号」，
所以再删一个**别人**的账号（operator2）必须是 204，证明守卫只针对「删自己」；事后 admin 仍在、仍启用、
仍是管理员。非空验证（TUnit 首断言即停，两轮独立扰动）：（1）把 `string.Equals(principal.Id, id, ...)`
改成运行时恒假 →「the code names the self-delete rule, not the last-admin rule: expected
<user.cannot_delete_self>, got <user.last_admin>」FAIL（证明自删检查生效且先于 last_admin）；
（2）改成恒真（拦所有删除）→ 自删断言通过、正向对照「deleting a different account still works;
the guard is identity-specific: expected <NoContent>, got <Conflict>」FAIL（证明身份特定性）。
两轮各自恢复后源码与 HEAD 字节一致，用例 PASS（59.8 s）。
上一轮（441 条、新增 1 条）补上错误表 409 行里此前零断言的 `user.last_admin` ——
不允许把**最后一个启用的管理员**降级、停用或删除：`contract/user_last_admin_is_protected` 钉住
`UserStore` 的三条抛点（`PUT {enabled:false}` 停用、`PUT {role:operator}` 降级、`DELETE` 删除），
必须是 409 + `user.last_admin`，并断言事后 admin 仍启用、仍是管理员（证明约束不是「拒绝后又偷偷移除」）。
默认种子只有 admin 一个启用管理员；静态 API Token 的身份是 `api-token`（不是任何用户），故拿它删
admin 不会撞上 `user.cannot_delete_self`，正好落到 last_admin 这条。这条约束必须在服务端强制——
不能指望 UI 记得隐藏按钮，API 直连一样要被挡住，否则下一次改配置就没人有权限、只能停机改文件。
非空验证（TUnit 首断言即停，故三条断言分三轮独立扰动，各自精确命中）：（1）`Update` 守卫
`CountEnabledAdmins() <= 1` 改 `<= 0` →「disabling the last enabled admin is a 409, not a silent
success: expected <Conflict>, got <OK>」FAIL；（2）恢复后把 `Delete` 守卫同样改 `<= 0` →
「deleting the last enabled admin is a 409 too: expected <Conflict>, got <NoContent>」FAIL；
（3）恢复后只把 `losingAdmin` 的降级条件 `role != Roles.Admin` 改成恒假 →「demoting the last enabled
admin is rejected the same way: expected <Conflict>, got <OK>」FAIL。三轮各自恢复后源码与 HEAD
字节一致，用例 PASS（14.5 s）。
上一轮（440 条、新增 1 条）补上诊断端点 `GET /api/v1/diagnostics/network` 的覆盖——
它在 northbound-api.md 诊断表里列了、但此前**零测试**：`contract/diagnostics_network_reports_channel`
钉住三件事——（1）缺 `device` 参数归 400 `request.missing_parameter`（不能把「参数没给」当成「设备不存在」
的 404，否则调用方会去翻配置查设备名）；（2）未知设备归 404 `device.not_found`；（3）正常路径把设备
所属通道解析出来并报 protocol/transport（用默认 v1 的 virtual-bus，protocol=virtual、transport=none，
避开 serial 的文件探测与 tcp 的 DNS/连接探测这类依赖网络、不稳定的分支）。非空验证（TUnit 首断言即停，
两轮独立扰动各自验证）：（1）把缺参抛点的 code 由 `request.missing_parameter` 改成 `request.invalid`
→ 用例在「the code names the missing parameter, not a generic bad request: expected
<request.missing_parameter>, got <request.invalid>」精确 FAIL；（2）恢复该码、把 `result["channel"]`
改成字符串 `"wrong"` → 用例在「the channel is resolved from the device: expected <virtual-bus>,
got <wrong>」精确 FAIL。恢复后源码与 HEAD 字节一致、用例 PASS（17.1 s）。**附带结论**：该端点里的
`channel.not_found` 是防御性死码——配置校验（`Validation.cs` 的 orphan-channel 检查）保证运行中配置的
每台设备通道都可解析，且该校验已被 `ConfigStoreTests`（`devices[virtual-1].channelId`）与
`config_validate_reports_problems`（orphan channel → invalid）钉住；该 404 不可达、也未写进错误表，
故不为其编造用例，只在此如实标注。
上一轮（439 条、新增 1 条）补上北向最基础的一层 404——中间件对未翻译 `KeyNotFoundException` 的兜底翻译：`contract/uncaught_key_not_found_is_a_404`。错误表的 404 行把
`resource.not_found` 与 `device.not_found` / `point.not_found` 并列，但它并不是某个端点显式抛的，
而是 REST 中间件 catch 链里 `ApiException` 之后那条 `catch (KeyNotFoundException)`（`RestApi.cs`）。
驱动层、调度器、outbox 都直接抛裸 `KeyNotFoundException`（例如 `driver.restart` 的 device 不存在时
`GatewayRuntime.RestartDeviceAsync` 走 `_engine.Find` 抛裸异常），它们没有、也不该为每个调用点手写
`ApiException`。这道兜底若被删或排在通用 catch 之后，一个「设备名写错」就会变成 500 internal.error，
告警误报成网关故障、把真正的 5xx 淹没。用例用真可达路径钉住：`driver.restart` 带一个不存在的 device
（Admin 静态令牌具备 DeviceControl），期望 404 + `resource.not_found`、message 仍点名设备。非空验证：
把中间件里 `catch (KeyNotFoundException ...)` 整块删掉 → 重建后该用例在「an untranslated
KeyNotFoundException is a 404, not a 500 server fault: expected <NotFound>, got <InternalServerError>」
精确 FAIL；恢复后源码与 HEAD 字节一致、用例 PASS（43.0 s）。
上一轮（438 条、新增 1 条）补上北向「取/删不存在的模板」的 404 错误分类：
`contract/unknown_template_returns_not_found`——`GET /api/v1/templates/{id}`（`store.Get` 返回 null）
与 `DELETE /api/v1/templates/{id}`（`DeleteAsync` 返回 false）在模板不存在时返回 404 + `template.not_found`。
这个码在错误表（northbound-api.md「端点专属」段落）明列，但既有模板用例只测过创建 + 用**真实** id
实例化（`template_instantiates_and_applies`），未知 id 的两条抛点无人断言。缺模板时要能一眼分清
「模板名打错」404 与「模板内容非法」422，否则运维会去改一个根本不存在的模板。用例同时钉住两条独立
路径（GET 的 Get-null、DELETE 的 DeleteAsync-false），删掉任一处抛点或改码都会露出来。非空验证：
（1）把 GET 路径的 `template.not_found` 改成 `resource.not_found` → 用例在「stable error code:
expected <template.not_found>, got <resource.not_found>」精确 FAIL；（2）恢复 GET、只把 DELETE 路径
改成 `resource.not_found` → 用例在「delete surfaces the same code: expected <template.not_found>,
got <resource.not_found>」精确 FAIL。TUnit 首断言即停，故两轮独立扰动各自验证；恢复后源码与 HEAD
字节一致、用例 PASS（7.4 s）。
上一轮（437 条、新增 1 条）补上北向「加载不存在的配置版本」的 404 错误分类：
`contract/unknown_config_version_returns_not_found`——`GET /api/v1/config/versions/{id}` 与
`GET /api/v1/config/diff?from=` 在版本不存在时返回 404 + `config.version_not_found`。这个码在错误表
（northbound-api.md「端点专属」段落）明列，但既有用例只拿**真实**版本 id 走 diff/回滚
（version 来自 `/api/v1/config`），未知 id 的抛点无人断言。配置版本是回滚的锚点——回滚前必须能一眼
分清「这个版本号打错了」（404 `config.version_not_found`）还是「配置非法」（422 `config.invalid`），
否则运维会去查一个根本不存在的版本。用例同时钉住两条 LoadVersion 路径（`versions/{id}` 单版加载、
`diff` 的 from 加载），删掉任一处抛点或改码都会露出来。非空验证：把 `versions/{id}` 里
`config.version_not_found` 的抛点临时改成 `config.invalid` → 重建后该用例在「stable error code:
expected <config.version_not_found>, got <config.invalid>」精确 FAIL；恢复后源码与 HEAD 字节一致、
用例 PASS（35.6 s）。
上一轮（436 条、新增 1 条）补上北向「改不存在的账号」的 404 错误分类：
`contract/unknown_user_returns_error_envelope`——`PUT /api/v1/users/{id}` 在账号不存在时返回
404 + `user.not_found`。这个码在错误表（northbound-api.md 404 行）明列，但用户端点此前只测过
创建/更新/删除「存在」的账号（`auth_users_require_manage`），`Find(id)` 返回 null 的抛点无人断言。
它和「密码错」401、「权限不足」403 是三件不同的事——管理员看到的 code 要能直接告诉他「这个账号
根本不存在」，而不是去查权限或重试口令。非空验证：把 `PUT` 里 `user.not_found` 的抛点临时改成
`resource.not_found` → 重建后该用例在「stable error code: expected <user.not_found>, got
<resource.not_found>」精确 FAIL；恢复后源码与 HEAD 字节一致、用例 PASS（148.6 s）。
上一轮（435 条、新增 1 条）补上北向「单点位读不存在的点位」的 404 错误分类：
`contract/unknown_point_returns_error_envelope`——`GET /api/v1/points/{device}/{point}` 在设备存在、
点位不存在时返回 404 + `point.not_found`。错误表（northbound-api.md）明列此码，但此前只有设备级的
`device.not_found` 被测，点位级的 `FindPoint` 抛点分支无人断言。它和「设备本身不存在」是运维必须分清的
两件事——前者是点ID 写错，后者是整台设备没注册；删掉这个抛点或挪成 500，没有用例会发现。非空验证：把
`FindPoint` 里 `point.not_found` 的抛点临时改成 `device.not_found` → 重建后该用例在「stable error code:
expected <point.not_found>, got <device.not_found>」精确 FAIL；恢复后源码与 HEAD 字节一致、用例 PASS（13.5 s）。
上一轮（434 条、加强既有用例不增条）把南向驱动点位字段（`PointFields`）声明的覆盖补全：
`drivers_expose_capability_states` 此前只钉住 MQTT 的 `address.path`（required），而 `address.property`
（取值字段）的**声明本身**从未被断言——它的**行为**由 `mqtt/DriverUsesPointFieldOverride` 证明（点级覆盖
设备级 `payloadField` 生效），但「声明存在、且标成可选」没人钉。这条声明与 `address.path` 一样由前端按
元数据生成表单输入项，一旦它被删或误标成 required，控制台表单就少填/多填一个框，没有用例会发现。本轮把它
钉成三点：`address.property` 必须存在、必须保持 optional（留空时回退到设备级 `payloadField`，强制必填会把
合法的「用默认字段」写法挡掉）、`scope` 必须是 `point`。非空验证：把 `MqttClientDriver.Meta` 里的
`address.property` 声明整条删掉 → 重建后该用例在「the value-field point is declared so the form renders an
input for it」断言精确 FAIL；恢复后源码与 HEAD 字节一致、用例 PASS（55.0 s）。条数仍为 434 条。
上一轮把南向驱动能力声明的覆盖补全：`drivers_expose_capability_states` 此前
只点名了 modbus-tcp 的能力四态、virtual 的订阅/浏览/发现、mqtt 的读/写/订阅，而 **modbus-rtu/ascii 两个串口变体的
能力四态**（该用例自己的注释声称与 tcp「能力一致」，却只断言了名称/传输/寻址/配置字段、没断言能力）与 **virtual 的
读/写/批量/位访问**从未被任何用例钉住。能力是纯声明元数据——经 `/api/v1/drivers` 透给控制台「驱动」页渲染、
运行期不据此 gate（实际行为如 MQTT 只读、S7 拒绝符号寻址各由行为用例覆盖），所以声明一旦漂移（如误把位访问标成
Unsupported、误把 virtual 写能力去掉）没有任何用例会发现。本轮把 8 个内置驱动的 `Capabilities` 四态
（Read/Write/Subscribe/Browse/Discovery/MultiRead/BitAccess/StructTypes）连同 Roles/Transports/AddressKinds 全部点名。
非空验证：把 modbus-rtu 的 BitAccess 改成 Unsupported → 重建后该用例在「modbus-rtu supports bit access」断言精确
FAIL；把 virtual 的 Write 改成 Unsupported → 在「the virtual device accepts writes」断言精确 FAIL（TUnit 首断言即停，
两条扰动各自独立验证）；恢复后源码与 HEAD 字节一致、用例 PASS（10.0 s）。条数仍为 434 条。
上一轮补齐北向 `/api/v1/commands` 的两条此前无断言的错误分类——
它们都是 northbound-api.md 错误表里明列的 400 码，但全测试套件只有 `AuthRolesAreEnforced` 测过
「viewer 越权被 403 拦」，Admin 级（静态 API Token，全权限）走到命令执行器的请求校验这条路从未被断言：
`contract/command_rejects_missing_parameter`——命令缺必填参数（如 `driver.restart` 不带 `device`）
返回 400 + `request.missing_parameter`、消息点名缺失的参数名（与「没权限」403 auth.forbidden、「命令不存在」
`request.unknown_action` 是三件不同的事，运维要从 code 一眼分清该去补请求、申请权限还是改配置）；
`contract/command_requires_confirm_for_destructive_actions`——`config.rollback`/`outbox.drop` 这类会切整份
配置、丢待投递数据的破坏性命令忘带 `confirm:true` 时，被 400 + `request.confirm_required` 拦在执行之前
（用例同时钉住配置版本未被改动），确认这道闸门若被删或挪到执行之后，回滚就会在没确认的情况下直接生效。
两条都用静态 Admin Token 发命令，正是要把「权限」这条岔路排除掉、确认落到的是请求校验本身。
此前几轮新增 `engine/write_readback_failure_is_not_a_write_failure`（回读失败不谎报写失败）、
`engine/write_readback_bad_quality_is_unconfirmed`、`engine/write_readback_no_value_is_unconfirmed`
（写后确认回读裁决的 quality/no_value 两支，`VerifyWriteAsync` 五个分支至此全部点名）、
`engine/address_error_batch_does_not_retire_the_device`、`engine/comm_error_batch_is_retried`、
`pipeline/error_kind_maps_to_quality`（`QualityMap.From` 全 8 档映射逐档点名 + 反向守卫）、
`bacnet/write_array_point_is_rejected`（数组点位写逐点失败映射 Disabled）、
`bacnet/device_instance_out_of_range_is_rejected`（deviceInstance 22 位实例号越界）、
`mqtt/options_reject_out_of_range_labels`（南向标签数值范围与非布尔拒绝）、
`s7/label_out_of_range_is_rejected`（S7 标签 rack/slot/pduSize 越界）、
`s7/metadata_declares_capabilities`、`opcua/metadata_declares_capabilities`
（S7 与 OPC UA 客户端两个驱动此前无用例断言的 `DriverMeta` 能力声明钉住）。
本轮改动纯增量（新增两条契约用例），不改动既有用例判定，故直接复跑受影响用例确认：两条各 1 条全绿、
源码与 HEAD 字节一致（非空验证：把错误码从 `request.missing_parameter`/`request.confirm_required` 改成
`request.invalid` 后重建，两条用例均在「code 命名」断言上精确 FAIL，恢复后 PASS）；全量汇总数字以
[testing.md](testing.md) 下一次腾空复跑所量取者为准。

## 1. 采集（FR-COL）

| 编号 | 需求 | 状态 | 证据 / 说明 |
|---|---|---|---|
| FR-COL-01 | Modbus TCP 主站，FC1/2/3/4/5/6/15/16/20/21 | 已实现 | `golden/read_coils_10`、`golden/write_multiple_regs_float32`、`golden/file_record_read_2_regs`、`golden/file_record_write_2_regs`、`golden/rtu_file_record_read_2_regs`、`golden/ascii_file_record_read_2_regs`；全链路集成由 `loopback/probe_succeeds`、`loopback/read_returns_values_in_order`、`loopback/read_maps_exception_to_quality`、`loopback/write_then_read_back`、`loopback/planner_windows_round_trip`、`loopback/fragmented_response_is_reassembled`、`loopback/cancellation_returns_promptly`、`loopback/wrong_transaction_is_rejected`（TCP 事务号校验：`protocol-status.md` 承诺「事务号不匹配直接丢弃，防止把上一次超时的迟到响应当成新结果」，但分片用例只主动回显事务号、从不让事务号不匹配——这条用值完全合法、只有事务号不对的响应证明驱动拒绝它而不是读成功；非空验证把 `TcpFraming.RoundTripAsync` 的 `if (gotTx != tx)` 关掉 → 迟到响应被当成新结果读成功、用例 FAIL，恢复后 PASS）覆盖；编解码覆盖 0x01–0x06/0x0F/0x10/0x14/0x15；写响应回显（地址/值/数量/整段）逐字节比对，不一致报协议错：`codec/write_echo_must_match_request`（「地址」这一分量此前只有文档和代码注释在说、用例只让值/数量/线圈态不匹配，从没让地址单独对不上；本轮补一条「值一致、地址差一个」的响应——地址 0x0064 的请求收到回显 0x0065——并把回显比较临时改成「跳过地址字节」验证它会 FAIL `expected DriverException, nothing was thrown`，恢复后 31 ms PASS；回显比较是 FC05/06/16 共用的一段「重新编码请求再逐字节比对」，一处钉住即覆盖三者）。文件记录（FC20 读/FC21 写）由 `codec/file_record_read_frame_shape`、`codec/file_record_write_frame_shape`、`codec/file_record_decode_rejects_bad_frames`、`loopback/file_record_read_and_write_round_trip`、`loopback/file_record_write_past_length_is_rejected`、`loopback/missing_file_record_maps_to_address_error`、`loopback/file_offset_is_rejected`、`serial/rtu_file_record_round_trip` 覆盖。UDP 变体（`modbus-udp`）：MBAP 走数据报，一条数据报即一整帧——`modbus-udp/mbap_over_datagram_round_trip` 用进程内 UDP 从站复用 `ModbusTcpFrame` 解/组报文，断言协议 id 0、单元号、PDU 与「单条数据报装整帧」，非空验证把读改成 TCP 式「先读 7 字节头再按长度读 body」→ 第二条定长读永远等不到新数据报（10 s 守卫判负）；`modbus-udp/basics_maps_transport_to_udp` 钉住 transport=udp 与 `UdpFraming` 分帧类型。厂商地址映射（设备标签 `profile`，8 档，帧层零改动、协议数仍 20）：表级/文法由 `modbus-profile/profile_names`、`modbus-profile/delta_dvp_table`、`modbus-profile/delta_dvp_word_bit`、`modbus-profile/delta_as300_table`、`modbus-profile/delta_as300_word_bit_requires_type`、`modbus-profile/xinje_xc_table`、`modbus-profile/xinje_xd_table`、`modbus-profile/xinje_xd_rejects`、`modbus-profile/inovance_h3u_table`、`modbus-profile/inovance_h5u_table`、`modbus-profile/inovance_am_table`、`modbus-profile/inovance_am_rejects`、`modbus-profile/megmeet_table`、`modbus-profile/megmeet_rejects`、`modbus-profile/octal_and_unknown_area` 覆盖（含八进制、分段区、位/字按 `DataType` 分叉、未确认区拒绝）；设备标签与单例键由 `modbus-profile/device_label_selects_profile`、`modbus-profile/unknown_profile_fails_fast` 覆盖；名字→帧→回包整条链由 `modbus-profile/delta_dvp_round_trip`、`modbus-profile/delta_dvp_bit_read`、`modbus-profile/delta_dvp_bit_write_rejected`（字内位只读：无「位写保持寄存器」功能码）、`modbus-profile/as300_x_y_words`、`modbus-profile/bad_address_is_point_quality`（坏地址落 `DataTypeError`、不拖垮整轮）、`modbus-profile/am_md_mx_read` 覆盖 |
| FR-COL-02 | Modbus RTU/ASCII 主站，含串口参数与帧间延时 | 已实现 | `serial/rtu_golden_frame_over_pty`、`serial/ascii_golden_frame_over_pty`、`serial/half_duplex_does_not_cross_responses`；波特率 300–921600 可配，半双工由通道闸门 + 发送前清空输入缓冲保证。帧间静默按 3.5 字符时间（>19200 bps 固定 1.75 ms），计时挂在物理串口上，多从站共享：`serial/rtu_waits_between_frames`（300 bps 下量到真实间隔 ≥100 ms）；取值规则本身由纯函数用例 `serial/frame_gap_scales_then_floors_at_19200` 钉住（300 bps ≈128.3 ms、19200 bps 仍按波特率缩放、38400/921600 bps 固定 1.75 ms）。变体（RTU/ASCII over TCP）**不是复制一份帧逻辑**，而是把分帧通道从串口抽成 `IFramingChannel`：`SerialFramingChannel`（总线互斥 + 3.5 字符静默）/ `StreamFramingChannel`（TCP 流、无静默），`RtuFraming`/`AsciiFraming` 只依赖该接口。证据：`modbus-rtu-over-tcp/rtu_frame_round_trip_over_stream`（写出是站号+PDU+CRC16、无 MBAP 头）、`modbus-ascii-over-tcp/ascii_frame_round_trip_over_stream`（写出以 `:` 起、CRLF 收）；两条 basics 用例除 transport/protocol 外还断言分帧层拿到的是 `StreamFramingChannel`——只查「分帧类是 RtuFraming/AsciiFraming」看不出链路，错接串口通道也能过（扰动 P2 即此，已 FAIL）。厂商 `profile` 在 RTU/ASCII 链路上同样生效（归一化在驱动收集点位处、与链路无关）：`profile` 缺省时 `serial/*` 全绿即回归闸门 |
| FR-COL-03 | Modbus TCP 从站 | 已实现 | 内置从站被真实主站经 TCP 回环驱动（不是 mock 传输，真的绑端口收发 MBAP 帧）：探活 `loopback/probe_succeeds`、按序取值 `loopback/read_returns_values_in_order`、异常码折成质量 `loopback/read_maps_exception_to_quality`、写后回读 `loopback/write_then_read_back`、写不存在的寄存器被拒 `loopback/write_to_missing_register_is_rejected`、从站静默超时 `loopback/silent_slave_times_out`、FC20/21 文件记录往返与记录缺失/偏移非法/超出定型长度被拒（`protocol-status.md` §2.2 明写「FC21 首次写入定型记录长度，之后只允许写前一段，超出长度回 02」，`loopback/file_record_write_past_length_is_rejected` 用声明 4 寄存器写向定型 2 寄存器的记录，断言逐点 `ok=false`+`AddressError`+记录长度仍 2+原值未改；接受增长/只增长/先污染/改 02→03 四种扰动各自 FAIL，恢复后 PASS）`loopback/file_record_read_and_write_round_trip`、`loopback/missing_file_record_maps_to_address_error`、`loopback/file_offset_is_rejected` |
| FR-COL-04 | S7comm 主站 | 已实现 | `Uic.Codec.S7`（TPKT/COTP/S7 PDU 纯函数）+ `Uic.Driver.S7`（会话与驱动）+ `Uic.Sim.S7`（进程内从站）。DB/IB/QB/MB 区、位地址、PDU 自动协商（240/480/960 以 PLC 回应为准）与按 PDU 自动切片；`addressName` 里的偏移是字节偏移。证据：`s7/connect_request_frame`、`s7/setup_response_takes_plc_pdu`、`s7/read_response_length_is_in_bits`（0x03–0x07 按位、0x09 按字节）、`s7/address_parses_areas`、`s7/address_rejects_bad_input`（17 条黄金帧与地址解析；偏移超过 3 字节位偏移字段直接报 `address_error`，不静默截断；请求项数字段只有一字节，256 项当场报 `protocol` 而不是截断成 0，见 `s7/item_count_fits_in_one_byte`）、`s7/probe_establishes_full_session`、`s7/read_mixed_areas_and_types`、`s7/write_bit_toggles_only_that_bit`、`s7/read_beyond_block_is_address_error`、`s7/negotiated_pdu_limits_the_window`、`s7/silent_plc_times_out`、`s7/reconnect_after_peer_closes`（14 条主站↔从站回环）。明确不支持并明确报错：符号寻址（0xB2）、S7Plus、TPDU 分片重组、多连接并发 |
| FR-COL-04（同厂商老帧） | Siemens Fetch/Write 主站 | 已实现 | `Uic.Codec.S7/FetchWriteFrames.cs`（16 字节定长头纯函数）+ `Uic.Driver.S7/FetchWrite*`（会话、驱动、窗口合并）+ `Uic.Sim.S7/FetchWriteSlave.cs`（进程内从站，仅回环用）。普通 TCP（无 TPKT/COTP、无握手、无帧序号），ORG 01–04（DB/M/I/Q）；**长度字段随区而变**（DB 按字、M/I/Q 按字节），`addressName` 的偏移是字节偏移（驱动内部 ÷2 转 DW 字号）。证据：`fetchwrite/fetch_db_frame`、`fetchwrite/fetch_m_frame`、`fetchwrite/fetch_i_frame`、`fetchwrite/fetch_q_frame`、`fetchwrite/write_db_frame`、`fetchwrite/write_m_frame`（黄金帧对到 NCM S7 手册 `C79000-G8976-C129-06` Appendix C p.212–214）、`fetchwrite/fetch_response_decodes_data`、`fetchwrite/response_free_bytes_are_ignored`（偏移 11–15 是 free，不校验）、`fetchwrite/error_response_has_no_data`、`fetchwrite/error_codes_describe`（0/2/3/6，其余原样进消息）、`fetchwrite/db_offset_is_bytes_not_words`、`fetchwrite/db_length_is_words`、`fetchwrite/expected_data_bytes_follows_area`、`fetchwrite/address_rejects_timers_and_counters`（T/C 的 ORG ID 未在官方 16 字节头文档中定义，明确拒绝且归 `Address` 错）、`fetchwrite/address_rejects_db0`、`fetchwrite/address_rejects_bit_above_7`、`fetchwrite/address_rejects_unknown_area`、`fetchwrite/response_rejects_wrong_op_code`、`fetchwrite/response_rejects_short_data`、`fetchwrite/response_rejects_bad_system_id`、`fetchwrite/slave_fetch_returns_data`、`fetchwrite/slave_write_stores_data`、`fetchwrite/slave_missing_db_returns_error_2`、`fetchwrite/slave_out_of_range_returns_error_3`、`fetchwrite/slave_invalid_org_returns_error_6`、`fetchwrite/slave_m_write_out_of_range_drops_connection`（官方明示例外：M/I/Q 写越界不回错误码、直接断链）、`fetchwrite/probe_establishes_session`、`fetchwrite/read_db_bytes`、`fetchwrite/read_mixed_areas`、`fetchwrite/read_bit_address`、`fetchwrite/db_bool_read_odd_byte`（DB 位读所在字，取 `offset%2`）、`fetchwrite/m_bool_at_area_end_reads_one_byte`（M/I/Q 位只读 1 字节，区末字节不越界）、`fetchwrite/write_then_read_back`、`fetchwrite/write_bit_toggles_only_that_bit`、`fetchwrite/read_beyond_block_is_address_error`、`fetchwrite/db_odd_offset_is_address_error`、`fetchwrite/db_odd_length_is_address_error`（DB 按字寻址，奇数偏移/长度不自动对齐）、`fetchwrite/tc_area_is_rejected`、`fetchwrite/write_boundary_closes_connection`、`fetchwrite/reconnect_after_peer_closes`、`fetchwrite/silent_plc_times_out`、`fetchwrite/basics_maps_channel`（默认端口 102、越界端口挡在连接前）、`fetchwrite/consecutive_points_share_one_frame`、`fetchwrite/non_consecutive_points_use_separate_frames`、`fetchwrite/db_merge_keeps_even_length`、`fetchwrite/bool_points_do_not_join_windows`、`fetchwrite/merge_respects_max_data_bytes`（窗口合并：同区 + 连续 + ≤8192，位点不参与）。明确不支持并明确报错：T/C（ORG ID 未定义）、ISO/ISO-on-TCP 承载、位写原子化（读-改-写） |
| FR-COL-05 | OPC UA 客户端 | 已实现 | `Uic.Driver.OpcUa`，基于官方协议栈（`Opc.Ua.Client`），不手写二进制层。寻址用符号寻址（`addressName` 写成 `symbol:NodeId` 文本）；读是「一轮合并成一次 Read 服务调用 + 按 `MaxNodesPerRead` 分片」；写走 Write 服务并逐点裁决（越界/类型不符在**发到线上之前**由 `OpcUaValues.Encode` 拒绝并归 `address_error`；此前的纯函数用例只断言了标量→数组点与短数组，**数组→标量点**这条反向分支零断言——删掉 `value.Array` 判断会退化成 `AsNumber()` 取 0 静默写进标量节点，`opcua/encode_writes_values` 本轮补上：数组值写标量点必抛 `DriverException` 且 `Kind=Address`，两条断言各自扰动——禁用分支→`expected DriverException, nothing was thrown`、把 `Address` 改成 `Unsupported`→`expected <Address>, got <Unsupported>`）；订阅用 MonitoredItem 暴露为 `ISubscriptionSession`。SecurityPolicy **None / Basic256Sha256**（模式 None / Sign / SignAndEncrypt），端点按配置精确匹配，找不到就报错并列出服务端实际档位，**不静默降级**。证据：`opcua/address_parses_node_ids`、`opcua/address_rejects_bad_input`、`opcua/status_maps_to_quality`、`opcua/variant_decodes_scalars`、`opcua/variant_decodes_arrays`、`opcua/variant_rejects_shape_mismatch`、`opcua/encode_writes_values`、`opcua/sample_keeps_device_timestamp`、`opcua/options_from_channel_and_labels`、`opcua/options_reject_bad_config`、`opcua/endpoint_selection_never_downgrades`、`opcua/batch_size_never_zero_and_follows_operation_limit`（纯函数），`opcua/client_read_write_subscribe`、`opcua/client_secure_policy_fails_without_match`、`opcua/client_splits_reads_by_server_operation_limit`、`opcua/client_ignores_configured_credentials_and_stays_anonymous`（`--opcua` 回环）。批量读的节点上限由 `MaxNodes` 决定并被用例钉住（缺失/0/超大输入都回落到正的默认批量；返回 0 会让分片循环原地打转）；**「服务端声明小上限 → 真的拆成多次 Read 调用」已端到端断言**：`opcua/client_splits_reads_by_server_operation_limit` 用测试专用注入点（`OpcUaServerOptions.MaxNodesPerReadForTests`，生产默认不声明）让服务端公布 `MaxNodesPerRead=2`，真实客户端读 5 个点位，直接记账**每次 Read 实际携带的节点数**并断言 `2,2,1`，同时断言 5 个结果按请求顺序返回、每个都保持自己的值与 Good 质量。为什么必须数调用而不是只看「读成功」：这套协议栈的服务端只**公布**上限、**不拒绝**超限请求（把 `MaxNodes` 强制成 500 后 5 个点位一次打包仍然读成功），所以「读到值」无法区分「拆了」与「打包」；非空验证正是把 `MaxNodes` 改成恒返回默认批量 500 → FAIL `expected <"2,2,1">, got <"5">`。真实风险在严格的第三方服务端：一次超限请求会被整批拒绝，现场表现为「所有点位一起读失败」。明确不支持并显式报错：用户名/口令身份、Basic256Sha256 之外的安全策略、`nsu=`/`svr=` 命名空间、结构体/ExtensionObject。身份固定匿名——设备标签里配了 `username`/`password` 也不会试图登录，`opcua/client_ignores_configured_credentials_and_stays_anonymous` 配一组故意写错的口令连只提供 Anonymous 令牌的内置服务端仍读到 Good 值（若真去登录，客户端栈会报 `BadIdentityTokenInvalid: Endpoint does not support the user identity type provided.`）。**订阅没有接入采集主路径**：调度器仍按周期轮询，与 Modbus/S7 一致；Basic256Sha256 没有仓内端到端（内置服务端只提供 None），见 [protocol-status.md](protocol-status.md) |
| FR-COL-06 | MQTT 南向订阅取数 | 已实现 | `Uic.Codec.Mqtt`（与北向共用的 3.1.1 客户端）+ `Uic.Driver.Mqtt`。`addressName` 是 `symbol:主题过滤器#字段路径`（主题可含 `+`/`#`；`#` 后接 JSON 字段路径，留空时用设备标签 `payloadField`），支持北向 `{"type","num"}` 值信封、网关可级联；驱动内部维持订阅并缓存最近值，`ReadAsync` 返回缓存，从未收到或超过 `labels.staleAfterSeconds` 报 `bad`（6 态无独立 `stale`），非 JSON 报 `bad`，字段缺失/类型不符报 `address_error`；断线自动重连并重发 SUBSCRIBE；QoS0/1、TLS（`labels.tlsEnabled`/`tlsCaFile`/`tlsInsecureSkipVerify`）。证据：`mqtt/topic_matcher_follows_wildcard_rules`、`mqtt/payload_decodes_fields_and_types`、`mqtt/options_from_channel_and_labels`、`mqtt/options_reject_credentials`、`mqtt/driver_is_stale_before_first_message`、`mqtt/driver_reads_qos1_message_into_cache`、`mqtt/driver_reads_qos0_message_into_cache`、`mqtt/driver_uses_point_field_override`、`mqtt/driver_reports_bad_payload_and_recovers`、`mqtt/driver_resubscribes_after_broker_drop`、`mqtt/driver_marks_value_stale_after_window`、`mqtt/driver_stale_ignores_a_clock_jump`、`mqtt/driver_probe_fails_when_subscription_rejected`、`contract/drivers_expose_registered_protocols`。明确不支持并显式报错：QoS2、持久会话、客户端证书、用户名/口令（匿名 only，需要认证时用 TLS + Broker ACL）、写点位。**采集主路径仍是轮询**：驱动本身是订阅型（内部维持订阅并缓存最近值），但 `DeviceActor` 没有改成推送驱动 |
| FR-COL-07 | 虚拟设备（正弦/斜坡/随机/常量/故障注入） | 已实现 | `Uic.Driver.Virtual`（Snet `VirtualDaq`）。波形与写后回读：`virtualdaq/const_reads_baseline`（常量取 baseline）、`virtualdaq/sine_within_range`、`virtualdaq/array_elements_are_phase_shifted`、`virtualdaq/const_write_reads_back`、`virtualdaq/on_off_toggles_status`、`virtualdaq/string_bool_datetime_shapes`。故障注入：`virtualdaq/fault_timeout_at_nth_read`（第 N 次注入一次超时、前后正常）、`virtualdaq/fault_disconnect_is_persistent`（持续断连）、`virtualdaq/fault_bad_marks_point_exception`（坏值不整批失败、点级 Exception、值为空 + 注入原因）、`virtualdaq/fault_address_marks_data_type_error`（地址错点级 `DataTypeError`、不整批失败）。全链路另有 `loopback/probe_succeeds`、`loopback/read_returns_values_in_order`、`loopback/write_then_read_back`、`contract/devices_and_points_are_listed`、`contract/write_returns_per_point_results` |
| FR-COL-08 | 驱动能力四态声明 | 1c 移除 | 自建 Snet 体系后驱动不再自述能力元数据：`DriverDto` 收敛为 `id`/`name`，`Capabilities`/`configFields`/`pointFields`/`addressKinds`/`roles` 全部删除，`GET /api/v1/drivers` 只列网关注册的协议。原 `contract/drivers_expose_capability_states`、`s7/metadata_declares_capabilities`、`opcua/metadata_declares_capabilities`、`bacnet/metadata_declares_object_addressing` 随之下线；现由 `contract/drivers_expose_registered_protocols` 以精确键集 `id,name` 守住端点不再复活这些字段。协议参数口径以协议文档为准 |
| FR-COL-09 | 批量读合并（寄存器窗口） | 1c 迁移到驱动层 | 1c 删除了 `ReadPlanner`/`ReadSpan` 与 `planner/*` 八条用例（`merges_adjacent_registers`/`merges_across_a_gap_when_allowed`/`does_not_merge_across_a_gap`/`splits_at_register_limit`/`splits_at_bit_limit`/`separates_areas`/`keeps_non_register_addresses_separate`/`covers_every_point_exactly_once`）：地址收口为不透明文本后，寄存器窗口合并改由驱动在解析 `addressName` 后自行完成，`DaqSession` 只负责把点位交给驱动并按 `addressName` 归位。链路上的批量往返仍由 `loopback/planner_windows_round_trip`、`loopback/read_returns_values_in_order` 覆盖 |
| FR-COL-10 | 每点位独立采集周期 | 已实现 | `Point.interval` 覆盖设备周期（空/0 表示继承，非 0 时 100ms..24h）；`DeviceActor` 按有效周期分桶，每轮只读到期的桶并合并成一次串行读取，快慢变量互不拖累。证据 `engine/point_interval_overrides_device_period`（1s 设备 + 100ms 点位）、`engine/point_interval_failure_is_scoped_to_due_bucket`、`csv/imports_point_interval`、`schedule/phase_follows_fastest_point`、`contract/points_expose_effective_interval`；看门狗阈值取设备内最慢周期，启动相位取最快周期，点位 DTO 暴露 `interval` 与 `effectiveInterval` |
| FR-COL-11 | 写入（单点/多点），写后校验与超时 | 已实现 | 单点/多点、逐点裁决已实现；写入结果分为成功 `ok` 与失败（失败质量落到 6 态），各类失败各自点名到**真正断言它**的用例（此前 FR 错称三态都由 `contract/write_returns_per_point_results` 钉住——那个用例只断言「有一条结果、带 ok/quality 字段、未知设备 404」，三态一个都没碰）：`ok` 由 `contract/write_returns_per_point_results`（成功写入后 `ok` 字段存在、`appliedAt` 带 Z）；只读点由 `contract/point_write_to_readonly_is_rejected`（向 `writable=false` 的点位写入 → 逐条 `ok=false` / `quality="bad"` / `error="point.not_writable"`，HTTP 仍 200）；超时由 `loopback/write_to_silent_slave_times_out`（向只 accept、永不回包的从站写入 → 逐条 `ok=false` / `QualityType.Exception`，而不是把传输层 `DriverException` 抛给调用方）。`confirm: true` 在同一个通道租约内立即回读并比较，结果带 `verified`；不一致返回 `ok=false` + `uncertain` + `verify.mismatch`：`engine/write_confirmation_reads_back`、`engine/write_confirmation_detects_mismatch`、`engine/write_without_confirmation_skips_readback`。回读这一步本身抛异常时**绝不谎报成「写入失败」**——写已下发、回读读不出只能是「不确定」，质量折成回读异常的 comm_error、错误打 `verify.readback_failed` 前缀（区别于 `verify.mismatch`/`verify.quality`），现场据此查回读链路而非写命令：`engine/write_readback_failure_is_not_a_write_failure`。回读读回来了但**质量坏**（值对、质量不是 Good）只能算没确认、质量原样透出、**不得误报成**值不一致（两者排查方向相反），错误打 `verify.quality`：`engine/write_readback_bad_quality_is_unconfirmed`；回读**一个值都没返回**时质量固定 `Uncertain`、错误打 `verify.no_value`（连值都没有、谈不上比对）：`engine/write_readback_no_value_is_unconfirmed`——至此 `VerifyWriteAsync` 五个回读裁决分支全部有用例点名。数组点位的元素个数在**建链前**校验，不符直接拒绝而不是交给驱动：`engine/array_write_shape_is_validated_before_the_device`。值越界（如 70000 写 uint16）与超长文本直接逐点拒绝，不静默取模/截断：`codec/encode_rejects_out_of_range`、`codec/encode_rejects_overlong_text` |
| FR-COL-12 | 订阅型协议（COV/事件/通知） | 部分实现（BACnet COV / OPC UA 可选订阅；事件未做） | BACnet 通过 `ISubscriptionSession` 实现对象级 SubscribeCOV/UnsubscribeCOV、初始与更新通知、subscriber/object/device 过滤、失败回滚与断线恢复；OPC UA 客户端也提供订阅会话。**采集主路径仍是轮询**，没有把推送接入 `DeviceActor`；UnconfirmedEventNotification 等事件通知不在本版范围。证据：`bacnet/cov_subscription_delivers_initial_and_update`、`bacnet/cov_unsubscribe_stops_notifications`、`bacnet/cov_notification_ignores_other_subscriber`、`bacnet/cov_subscribe_twice_is_rejected`、`bacnet/cov_subscribe_failure_rolls_back_partial`、`opcua/client_read_write_subscribe` |
| FR-COL-13 | MC 3E 族主站（三菱 / 基恩士 / 松下，二进制 + ASCII，PRD 之外，Wave 2 首个补齐协议） | 已实现 | `Uic.Codec.Mitsubishi`（3E 帧/端码纯函数 + `IMcCodec` 二进制/ASCII 两种表示 + `McProfile` 三张软元件表） + `Uic.Driver.Mitsubishi`（会话、窗口、`.bit` 读-改-写、位区折位）+ `Uic.Sim.Mitsubishi`（进程内从站，已接进 `uic sim`）。**帧层同源，差异是两个正交维度**：编码走 `IMcCodec`（二进制头 9 字节/长度按字节，ASCII 头 18 字符/长度按字符、字数据每字 4 字符高位在前、位数据每点 1 字符），软元件表走 `McProfile`（名字 → 设备码 + 位/字，表外名字组帧前拒）。**5 个 3E 注册协议**：`mitsubishi-mc-3e` / `mitsubishi-mc-3e-ascii`（Melsec 表 25 项：字 D/W/R/ZR/Z/TN/CN/SD/SW，位 M/X/Y/L/B/F/V/S/SM/SB/DX/DY/TS/TC/CS/CC）、`keyence-mc-3e` / `keyence-mc-3e-ascii`（Keyence 表 17 项，KV 手册承诺子集：字 D/SD/R/TN/CN/ZR/W，位 X/Y/B/M/L/SM/TS/TC/CS/CC；Z/F/V/S/SB/DX/DY 明确拒绝）、`panasonic-mc-3e`（Panasonic 表 12 项：字 DT/LD/TN/CN/SD，位 X/Y/L/R/TS/CS/SM；`R` 为内部继电器 `0x90` 而非三菱 `0xAF`；松下无 ASCII 形态，组合不成立时注册表直接拒绝）。**位寻址两种口径**：三菱/基恩士是绝对位号（`M:10`），松下是「字号.位号」（`R:10.0xA` → 线上 `10*16+10 = 170`），折位发生在分类阶段，窗口/组帧/解码只面对线上数字。`addressName` 形如 `D:100` / `D:100.3` / `R:10.0xA`，数字与位号默认十进制、`0x` 前缀或 `h` 后缀为十六进制；读/写字 ≤480、位 ≤3584 自动切窗；站参数走设备标签 `networkNo`/`pcNo`/`ioNo`/`stationNo`/`monitorTimer`；探活点随 profile（三菱/基恩士 `D`、松下 `DT`）。证据：表与协议解析 `mc/profile_resolves_registered_protocols`、`mc/melsec_device_table`、`mc/keyence_device_table`、`mc/panasonic_device_table`、`mc/keyence_frames_are_identical_to_mitsubishi`、`mc/panasonic_word_bit_maps_to_absolute`、`mc/panasonic_bit_request_frame`、`mc/address_accepts_hex_bit_number`；三菱黄金帧 `mc/read_word_request_frame`、`mc/read_bit_request_frame`、`mc/write_word_request_frame`、`mc/write_bit_request_frame`、`mc/error_end_code_frame`、`mc/request_data_length_counts_from_timer`、`mc/address_resolves_devices`、`mc/address_rejects_unknown_device`、`mc/words_swap_and_float32`、`mc/end_code_table`；ASCII 黄金帧与解析 `mc/ascii_read_word_request_frame`、`mc/ascii_read_bit_request_frame`、`mc/ascii_write_request_frames`、`mc/ascii_read_word_response_decodes`、`mc/ascii_read_bit_response_packs_nibbles`、`mc/ascii_write_ok_response`、`mc/ascii_rejects_malformed_response`、`mc/ascii_codec_registry`、`mc/ascii_matches_binary_canonical_bytes`；驱动基础 `mc/basics_carries_device_id`、`mc/basics_defaults_port_and_station`、`mc/basics_reads_hex_labels`、`mc/basics_rejects_out_of_range_labels`、`mc/basics_resolves_encoding_from_protocol`；从站 `mc/slave_round_trips_one_frame`；三菱主站↔从站回环 `mc/probe_establishes_full_session`、`mc/read_word_registers`、`mc/read_mixed_word_and_bit_devices`、`mc/read_word_bit`、`mc/write_then_read_back`、`mc/write_bit_toggles_only_that_bit`、`mc/write_word_bit_preserves_neighbours`、`mc/bool_without_bit_is_rejected`、`mc/wrong_type_for_device_is_rejected`、`mc/out_of_range_is_address_error`、`mc/array_point_reads_all_elements`、`mc/many_words_split_into_windows`、`mc/oversized_single_point_names_limit`、`mc/silent_slave_times_out`、`mc/reconnect_after_peer_closes`、`mc/label_out_of_range_is_rejected`、`mc/devices_do_not_share_a_session`、`mc/ascii_read_word_and_bit`、`mc/ascii_write_then_read_back`、`mc/ascii_out_of_range_is_address_error`、`mc/ascii_driver_rejects_binary_port`（编码配错必须表现为链路失败）；基恩士/松下回环 `mc/keyence_binary_read_write`、`mc/keyence_ascii_read_write`（表 × 编码两维独立）、`mc/panasonic_reads_dt_and_r_bits`（DT100 字 + R0.10/R10.10 位，把 170 错算成 10 或 20 都会露馅）、`mc/panasonic_writes_relay_bit`（只翻绝对位 170、相邻位不变）、`mc/panasonic_bit_region_word_rejected`（位区非 bool 不发帧）；`uic sim` 端到端 `mc/sim_mode_demo_config_reads_every_point` 与`mc/sim_mode_ascii_port_shares_the_same_memory`（从站按设备码存，三厂商共用同一个 MC 口与一份内存）。明确不支持并报错：UDP、4E 帧、FX 串行/A1E/A3C/A4C、松下 MEWTOCOL、基恩士 Upper Link/Nano/旧 KV/DL-EN1/SR-2000、远程控制命令与其它子命令、订阅。`.bit` 写是读-改-写，非原子，见 [protocol-status.md](protocol-status.md) §2.5。**同一驱动内另有 A 兼容 1E 帧**（`mitsubishi-a1e`，A 系列世代老端口：请求/响应都没有长度字段、软元件码 2 字节 ASCII、点数字段 1 字节且 `00H` = 256 点、只有 `pcNo`/`monitorTimer` 两个站标签），位/字打包与逐点解码复用 3E、帧代际作为单例键的一维；协议数 20 → 21。证据：报文级 `a1e/read_word_request_frame`、`a1e/read_bit_request_frame`、`a1e/write_word_request_frame`、`a1e/write_bit_request_frame`、`a1e/read_word_response_decodes`、`a1e/read_bit_response_packs`、`a1e/points_256_encodes_zero`、`a1e/over_256_points_is_rejected`、`a1e/response_length_has_no_length_field`、`a1e/abnormal_end_code_5bh`、`a1e/unknown_end_code_keeps_raw_byte`、`a1e/read_subheader_must_match_the_command`、`a1e/device_table`、`a1e/word_unit_bit_device_is_rejected`、`a1e/wrong_bit_unit_for_word_device_is_rejected`；回环 `a1e/probe_establishes_full_session`、`a1e/read_word_registers`、`a1e/read_bit_devices`、`a1e/read_word_bit`、`a1e/write_word_then_read_back`、`a1e/write_bit_toggles_only_that_bit`、`a1e/read_exactly_256_points_fits_one_frame`、`a1e/window_splits_at_256`、`a1e/over_limit_point_names_256`、`a1e/label_network_no_is_rejected`、`a1e/pc_number_error_is_address_error`、`a1e/frame_generation_separates_sessions`。**同一驱动内另有计算机链接 1C 帧**（`mitsubishi-1c`，A/Q/FX 串行模块的 ASCII 格式 1/4（设备标签 `frameFormat`，格式 4 = 格式 1 + 尾部 `CR LF` `0DH 0AH`，报文体/和校验范围不变）：`ENQ/ACK/NAK/STX/ETX` 划界、两位和校验（不含 `ENQ`/`STX`、含 `ETX`、不含 `CR LF`）、**没有长度字段**（`ACK` 定长 5/格式 4 为 7、`NAK` 定长 7/格式 4 为 9、`STX` 按请求点数算/格式 4 各 `+2`）、`X/Y/B/W` 编号是十六进制、定时器/计数器编号 3 位、每帧上限 256/160/64/64、站号/PC 号回显校验在驱动侧），位/字打包与逐点解码复用 3E、帧代际与格式作为单例键的维度；串口总线与 Modbus 各自独立（同一物理口不能混挂）；协议数 21 → 22（格式 4 不新增协议名）。证据：报文级 `1c/golden_read_words_d100_x3`、`1c/golden_read_bits_m100_x12`、`1c/golden_write_words_d100_x2`、`1c/golden_write_bits_m50_x12`、`1c/golden_read_timer_tn10_x2`、`1c/read_words_response_decodes`、`1c/read_bits_response_decodes`、`1c/sum_excludes_enq_and_includes_etx`、`1c/sum_mismatch_is_protocol_error`、`1c/point_count_00_means_256`、`1c/hex_device_numbers_are_hexadecimal`、`1c/decimal_device_numbers_are_decimal`、`1c/timer_numbers_are_three_digits`、`1c/special_relay_areas_are_allowed`、`1c/device_range_limits_are_enforced`、`1c/unknown_device_is_address_error`、`1c/ack_is_write_success`、`1c/nak_preserves_the_error_code`、`1c/unexpected_control_code_is_protocol_error`、`1c/station_echo_must_match`、`1c/stx_without_etx_is_protocol_error`、`1c/read_bit_window_is_256`、`1c/write_bit_window_is_160`、`1c/read_word_window_is_64`、`1c/write_word_window_is_64`；pty 回环 `1c/probe_establishes_full_session`、`1c/read_word_registers`、`1c/read_bit_devices`、`1c/hex_input_address_reads_the_hex_point`、`1c/write_word_then_read_back`、`1c/write_bit_toggles_only_that_bit`、`1c/write_word_bit_is_read_modify_write`、`1c/window_splits_at_64_words`、`1c/silent_slave_times_out_and_recovers`、`1c/mismatched_station_echo_is_rejected`；格式 4 `1c-f4/golden_read_words_d100_x3`、`1c-f4/golden_read_bits_m100_x12`、`1c-f4/golden_write_words_d100_x2`、`1c-f4/golden_write_bits_m50_x12`、`1c-f4/golden_read_timer_tn10_x2`、`1c-f4/read_words_response_decodes`、`1c-f4/ack_length_is_7`、`1c-f4/nak_length_is_9`、`1c-f4/stx_length_plus_two`、`1c-f4/missing_cr_lf_is_protocol_error`、`1c-f4/wrong_trailer_is_protocol_error`、`1c-f4/sum_check_excludes_cr_lf`、`1c-f4/default_format_is_one`、`1c-f4/frame_format_four_in_3e_rejected`、`1c-f4/two_formats_distinct_sessions`、`1c-f4/pty_read_words`、`1c-f4/pty_write_read_back`、`1c-f4/pty_write_word_bit_is_read_modify_write`。**同一驱动内另有 A 兼容 1E ASCII 帧**（`mitsubishi-a1e-ascii`，同一代 1E 帧的文本形态：请求头 24 字符（副头 2 + PC 号 2 + 定时器 4 + 软元件码 4 + 软元件号 8 + 点数 2 + 固定值 2）、响应头 4 字符（副头 2 + 结束码 2，异常时再跟 2 字符异常码），**没有长度字段、没有 STX/ETX、没有校验和**；软元件码写成 4 位大写 hex 且**在号之前**（`D` = `4420` + 号 8 位，与二进制「号 4 + 码 2」顺序相反）；点数 2 字符大写 hex、`00` = 256；数据表示（字每字 4 hex 大端、位每点 1 字符 `0`/`1`）复用 3E ASCII；奇数点位位读响应补 1 个 dummy `0`（`30H`），位写请求不补齐；编码与帧代际正交，不新增 `McEncoding` 枚举值；协议数 23 → 24。证据：报文级 `a1e-ascii/read_word_request_frame`、`a1e-ascii/read_bit_request_frame`、`a1e-ascii/write_word_request_frame`、`a1e-ascii/write_bit_request_frame`、`a1e-ascii/read_word_response_decodes`、`a1e-ascii/read_bit_response_packs`、`a1e-ascii/read_bit_odd_count_pads`、`a1e-ascii/write_response_carries_no_data`、`a1e-ascii/points_256_encodes_zero`、`a1e-ascii/over_256_points_is_rejected`、`a1e-ascii/response_length_has_no_length_field`、`a1e-ascii/abnormal_end_code_5b`、`a1e-ascii/subheader_must_match_the_command`、`a1e-ascii/device_table_matches_binary`、`a1e-ascii/protocol_round_trips`、`a1e-ascii/wrong_bit_unit_for_word_device_is_rejected`；回环 `a1e-ascii/probe_establishes_full_session`、`a1e-ascii/read_word_registers`、`a1e-ascii/read_bit_devices`、`a1e-ascii/read_bit_odd_count`、`a1e-ascii/write_word_then_read_back`、`a1e-ascii/write_bit_toggles_only_that_bit`、`a1e-ascii/read_exactly_256_points_fits_one_frame`、`a1e-ascii/window_splits_at_256`、`a1e-ascii/over_limit_point_names_256`、`a1e-ascii/pc_number_error_is_address_error`、`a1e-ascii/encoding_separates_sessions`；从站直对字节 `a1e-ascii/slave_handler_round_trip`；**iQ-R 4E（`mitsubishi-mc-4e`）**：iQ-R 方言（副头 `54 00`/`D4 00` + 序号、设备号 4 字节、设备码 2 字节 = 3E 码零扩展、子命令 `0002`/`0003`、每帧字 ≤960 / 位 ≤7168、端码同一张 `0xC0xx` 表），新写 `Mc4eCodec`、驱动/窗口/`.bit` 读改写/回环全部复用。证据：`4e/read_word_request_frame`、`4e/read_bit_request_frame`、`4e/write_word_request_frame`、`4e/write_bit_request_frame`、`4e/read_word_response_decodes`、`4e/read_bit_response_packs`、`4e/write_response_carries_no_data`、`4e/response_length_field_is_from_end_code`、`4e/subheader_must_be_d400`、`4e/end_code_error_is_classified`、`4e/over_960_words_is_rejected`、`4e/over_7168_bits_is_rejected`、`4e/device_table_matches_3e_zero_extended`、`4e/word_unit_bit_device_is_rejected`、`4e/serial_number_is_fixed`、`4e/device_number_is_four_bytes`、`4e/protocol_round_trips`；回环 `4e/probe_establishes_full_session`、`4e/read_word_registers`、`4e/read_bit_devices`、`4e/read_word_bit`、`4e/write_word_then_read_back`、`4e/write_bit_toggles_only_that_bit`、`4e/window_splits_at_960`、`4e/over_limit_point_names_960`、`4e/frame_generation_separates_sessions`；从站直对字节 `4e/slave_handler_round_trip` |
| FR-COL-14 | EtherNet/IP + CIP 主站（PRD 之外，Wave 2 第二个补齐协议） | 已实现 | `Uic.Codec.EipCip`（24B 封装 / Register Session / CIP 路径与类型码与 status 分类 / MultipleService 与分片 / MaskedWrite / EPATH 端口段 / UDT 模板与结构体编解码 / `.acd` 离线解析，纯函数）+ `Uic.Driver.EipCip`（会话、连接传输、逐点规划、批量、结构体、在线变量浏览、UCMM）+ `Uic.Sim.EipCip`（进程内 TCP + UDP 从站，**未接进 `uic sim`**）。支持 Class 3 unconnected（SendRRData）与 connected（ForwardOpen/LargeForwardOpen + SendUnitData），以及 UCMM（UDP 裸 CIP）；不做 Class 1 I/O 与 RPI 周期采样。连接传输在大包被拒时回退标准 500B，序号按协商起始值自增并在断线重连后重同步。`addressName` 两方言：符号标签 `Motor1.Run`/`Speed[3]`、文件地址 `N7:0`/`F8:1`/`T4:2.ACC`、以及对象属性 `object:<class>:<instance>:<attribute>`；方言由设备标签 `dialect`（`symbolic`/`file`/`auto`）决定或按形态猜测。设备标签 `transport`（`unconnected`/`connected`）、`slot`、`largePacket`、`udpPort` 控制连接/背板/大包。批量读把多标签打进 MultipleService 并按协商包预算切批、同标签重复点位合并；超过 500 元素走分片读/写；`Tag.0`/`Tag.7` 位写走 ReadModifyWrite(0x4E) 只置目标位；UDT 以 `DataType.None` 声明，回包 `0x02A0` 句柄解析模板后读写 `ValueStruct`；`EipCipBrowser` 在线枚举 Symbol Object `0x6B` 成树并解析 `.acd` 离线工程。类型校验按**回包 CIP 类型码**比而不是 `DataType` 成员比（`Int32`/`Int`、`UInt16`/`Ushort` 是同一 CIP 类型的别名），回包宽度还必须恰好等于 `元素数 × 宽度`——属性回包不带类型码，宽度是唯一交叉校验（`eip/object_attribute_width_must_match`：32 字节的 `product_name` 被写成 `UInt16` 必须报错而不是截前 2 字节；把宽度检查弱化成「只挡太短」→ FAIL）。证据：`eip/address_symbolic_parses`、`eip/address_file_parses`、`eip/address_detect_dialect`、`eip/address_rejects_garbage`、`eip/encap_header_golden`、`eip/register_session_golden`、`eip/register_session_parses_handle`、`eip/encap_rejects_length_mismatch`、`eip/unregister_session_golden`、`eip/read_tag_golden`、`eip/write_tag_golden`、`eip/get_attributes_golden`、`eip/ucmm_read_golden`、`eip/type_marker_maps`、`eip/sint_is_rejected`、`eip/status_maps_to_quality`、`eip/read_response_parses_scalar_and_array`、`eip/basics_defaults`、`eip/basics_dialect_label`（纯函数黄金帧）；`eip/slave_round_trips_one_frame`、`eip/slave_write_and_unknown_tag`、`eip/slave_udp_round_trips`（从站）；主站↔从站回环 `eip/probe_establishes_full_session`、`eip/read_scalar_tag`、`eip/read_real_tag`、`eip/read_array_tag`、`eip/read_object_identity`、`eip/object_attribute_width_must_match`、`eip/read_mixed_dialects`、`eip/write_then_read_back`、`eip/write_bit_tag`、`eip/unknown_tag_is_address_error`、`eip/bad_targets_never_reach_the_wire`、`eip/ucmm_read_path`、`eip/silent_slave_times_out`、`eip/reconnect_after_peer_closes`、`eip/devices_do_not_share_a_session`；补齐轮关键用例 `eip/connected_transport_round_trips`、`eip/connected_large_packet_falls_back`、`eip/batch_read_splits_and_merges`、`eip/struct_round_trips_over_tcp`、`eip/bit_write_uses_masked_write`、`eip/browse_online_tree_and_describe`、`eip/connected_sequence_resync_after_reconnect`、`eip/slave_*`，另有 `acd/*` 5 条与 `value_struct/*` 5 条。明确不支持并显式报错：Class 1 I/O 与 RPI 周期采样、CIP STRING 的标量解码（结构体内 STRING 成员除外）、多维数组、事件订阅、写对象属性、8 位有符号 SINT（无对应标量，`byte` 走 USINT）。见 [protocol-status.md](protocol-status.md) §2.6 |
| FR-COL-15 | 欧姆龙 FINS 主站（PRD 之外，Wave 2 第三个补齐协议） | 已实现 | `Uic.Codec.Fins`（ICF..SID 头、0101/0102 参数、FINS/TCP 16 字节外层帧与节点地址握手、内存区名↔区代码、结束码分类，纯函数）+ `Uic.Driver.Fins`（会话、窗口合并、探活、断线重连）+ `Uic.Sim.Fins`（进程内 TCP + UDP 从站，已接进 `uic sim`）。**同一个 `fins` 协议名按 `channel.transport` 走 FINS/TCP 或 FINS/UDP**：两者只差最外层封装（TCP 多 16 字节头与 W421 节点地址握手，command 0 → 1 取服务端分配的 client node 作 SA1），命令体、内存区语义、结束码与值编解码共用一份。命令只做 0101 内存区读 / 0102 内存区写；区覆盖 CIO/WR/HR/AR/DM + EM0..EM12，word 区代码与 bit 区代码是两个不同字节（CIO `0xB0`/`0x30`、DM `0x82`/`0x02`、EM* `0xA0..AC`/`0x20..2C`）。`addressName` 形如 `<区>:<字>[.<位>]`（`DM:100`、`CIO:0.0`、`EM7:100`），数字默认十进制、`0x` 前缀与 `h` 后缀为十六进制。读窗口只合并同区、同 word/bit 模式、首尾**严格相接**的点位（word ≤ 499 字、bit ≤ 998 位，按 1016 字节报文上限折算），跨空洞/跨区/超上限各自切窗；写一律逐点发 0102（FINS 写没有幂等标记，合并后失败无法判断哪一点落地）。值编解码复用 `Uic.Driver.ValueCodec`（四态字节序、数组逐元素重排），bit 每点一个字节且只接受 `00`/`01`。每帧递增 SID，响应校验 SID + MRC/SRC + data 长度，SID 不符一律按协议错误处理（UDP 迟到的响应长得完全像正常回包）。结束码 `0x1101..0x1104` → `address_error`、`0x2002` → `bad`、其余（含 `0x0401`）→ `protocol`，原始码始终进消息。设备标签 `targetNode` 必填 1..254（DA1），UDP 必填 `sourceNode` 1..254（SA1），TCP `sourceNode=0` 表示请服务端自动分配。证据：`fins/address_resolves_word_bit_and_em_bank`、`fins/area_codes_match_w342`、`fins/address_rejects_unknown_area_and_range`、`fins/read_word_request_frame_udp`、`fins/read_bit_request_frame_udp`、`fins/write_word_request_frame_udp`、`fins/response_checks_sid_command_and_length`、`fins/request_guards_reject_bad_count_and_data`、`fins/end_codes_map_to_error_kinds`、`fins/tcp_node_address_send_frame`、`fins/tcp_node_address_send_response_allocates_nodes`、`fins/tcp_frame_validates_length_and_command`、`fins/basics_defaults_and_node_labels`、`fins/basics_rejects_invalid_transport_or_nodes`（纯函数）；`fins/slave_round_trips_word_read_write`、`fins/slave_round_trips_bit_read_write`、`fins/slave_maps_end_codes`、`fins/slave_udp_serves_one_datagram`、`fins/slave_tcp_allocates_node_and_serves_frames`、`fins/slave_tcp_handles_partial_reads`（从站）；主站↔从站回环 `fins/factory_is_registered_in_host`、`fins/driver_probe_reads_cio_zero`、`fins/driver_reads_words_over_udp`、`fins/driver_reads_words_over_tcp`、`fins/driver_reads_tcp_partial_frames`、`fins/driver_writes_word_and_bit`、`fins/driver_udp_timeout_is_scoped`、`fins/driver_reconnects_tcp_session`、`fins/driver_rejects_wrong_sid`、`fins/driver_maps_remote_end_codes`、`fins/read_adjacent_words_in_one_request`、`fins/read_does_not_merge_across_gap_or_area`、`fins/read_splits_at_word_limit`、`fins/read_adjacent_bits_in_one_request`、`fins/reads_numeric_array_with_value_codec`；`uic sim` 端到端 `fins/sim_mode_demo_config_reads_tcp_and_udp_points`（示例配置 → 真实从站 → 真实主站，TCP 与 UDP 各一遍）。明确不支持并显式报错：跨网络层路由（DNA/DA2、SNA/SA2 固定 0，只做本地网络 CPU）、CMND 与 0101/0102 之外的命令族、串行/HostLink、订阅（纯轮询）。见 [protocol-status.md](protocol-status.md) §2.8 |
| FR-COL-16 | Beckhoff ADS/AMS 主站（PRD 之外，Wave 2 第四个补齐协议） | 已实现 | `Uic.Codec.Ads`（NetId 文本⇄6 字节、32 字节 AMS 头、Read/Write/ReadWrite/ReadState/ReadDeviceInfo 请求与响应、索引组常量、错误码分类，纯函数）+ `Uic.Driver.Ads`（会话、句柄缓存、0x711 自愈、探活、请求串行闸）+ `Uic.Sim.Ads`（进程内 AMS/TCP 从站，已接进 `uic sim`）。走 **AMS over TCP**（默认端口 48898）：6 字节外层头（reserved=0 + length）+ 32 字节 AMS 头（Target/Source NetId+Port、CommandId、StateFlags、DataLength、ErrorCode、InvokeId，多字节小端）+ ADS 数据。`addressName` 就是 PLC **符号名**（`MAIN.Temp`），不做索引组 + 偏移直读。首次读/写符号时发 `GET_SYMHANDLE_BYNAME`（**ReadWrite 0x0009** 服务：写符号名 + NUL、读 4 字节句柄），句柄按符号名缓存复用；TwinCAT 在线重编译让旧句柄失效（`0x711`）时驱动释放 → 重取 → 重读一次。值编解码复用 `Uic.Driver.ValueCodec`：线上是 PLC 原生小端，值点位声明 `byteOrder: "DCBA"`（整段反转），数组逐元素重排交给 codec，不写第二份数组字节序实现。每请求递增 InvokeId，响应按 InvokeId 配对，**错配帧丢弃继续读**。错误码 `0x6`/`0x7`/`0x712` → `comm_error`（触发重建）、`0x711` → 自愈、其余 → `protocol`，原始码始终进消息。设备标签 `targetNetId` 必填、`targetPort`（默认 851）、`sourceNetId`（缺省由 IPv4 host 推成 `host.1.1`）、`sourcePort`（默认 65534，拒绝 851/852）。证据：`ads/netid_roundtrip`、`ads/netid_rejects_bad_octets`、`ads/ams_header_golden`、`ads/ams_header_parse_sets_response_bit`、`ads/ams_header_parse_fields`、`ads/ams_header_rejects_short`、`ads/read_request_golden`、`ads/write_request_golden`、`ads/readwrite_request_golden`、`ads/read_response_parses_data`、`ads/read_response_error_throws`、`ads/read_state_response_golden`、`ads/device_info_response_golden`、`ads/symhandle_byname_request_golden`、`ads/symval_byhandle_request_golden`、`ads/release_handle_request_golden`、`ads/symhandle_response_parses_handle`、`ads/error_code_maps_kind`、`ads/symbol_version_invalid_is_rebuildable`、`ads/basics_parses_channel_labels`、`ads/basics_defaults_source_port_and_netid`、`ads/basics_requires_target_netid`（纯函数）；主站 `ads/factory_is_registered_in_host`、`ads/driver_reads_symbol_with_fake_stream`、`ads/driver_writes_symbol_with_fake_stream`、`ads/driver_readwrite_command_with_fake_stream`、`ads/driver_ignores_wrong_invoke_id`、`ads/driver_rebuilds_handle_on_711`、`ads/driver_probe_read_state`；主站↔从站真 TCP 回环 `ads/loopback_reads_symbol_over_tcp`、`ads/loopback_writes_symbol_over_tcp`、`ads/loopback_heals_after_symbol_version_invalid`、`ads/loopback_missing_symbol_is_bad_quality`、`ads/loopback_times_out_when_server_drops`；`uic sim` 端到端 `ads/sim_mode_demo_config_reads_points`（示例配置 → 真实从站 → 真实主站）。明确不支持并显式报错：订阅/通知（AddNotification）、UDP 承载、AMS 路由（跨路由器 NetId 转发）、符号浏览（`0xF009` 仅常量保留未接驱动）、事件/日志/文件等其它命令族。见 [protocol-status.md](protocol-status.md) §2.9 |
| FR-COL-17 | IEC 60870-5-104 主站（PRD 之外，Wave 2 第五个补齐协议） | 已实现 | `Uic.Codec.Iec104`（APDU 起始字节+长度自定界、APCI I/S/U 帧与 15 位序号、ASDU 头 VSQ/COT/CA、type 1/9/13/45/50/100/103 编解码、CP56Time2a、SIQ/QDS 质量位、`ca:ioa` 地址，纯函数）+ `Uic.Driver.Iec104`（连接生命周期、总召唤读、单点/设定命令写、断线重连）+ `Uic.Sim.Iec104`（进程内 TCP 从站 + 纯函数 handler，已接进 `uic sim`）。**APDU 直接承载于 TCP 字节流**（`0x68`+长度自定界，默认端口 2404），**没有 TPKT/COTP、没有 CR/CC 握手**——那些是 S7comm 的 ISO-on-TCP 封装。建链后先发 STARTDT act 等 con 才认为传输启动，`CloseAfterNextResponse` 注入断开、驱动重连并重做 STARTDT（序号归零）。读模型是「发一次总召唤（C_IC_NA_1）收整站快照，再逐点位取值」——网关是轮询模型，每次读都重发总召唤、不跨调用缓存陈旧快照；逐点位按 `DataType` 选 TypeID（Bool→1 / 16 位→9 / 32 位与浮点→13），数组按连续 IOA 各取一个元素、`ValueCodec`（`DataFormat.DCBA`）逐元素归一；收 S 帧（结束标记）或读空闲超时收齐；快照缺失的 IOA 记 `DataTypeError`（Address），不猜。质量位 IV→`Exception`、NT/SB/BL→`None`、全 0→`Normal`，数组取最差。写：Bool→单点命令 C_SC_NA_1(45)、32 位/浮点→短浮点设定 C_SE_NC_1(50)，等激活确认（COT=7 且 P/N=0 成功；P/N=1 或错误原因失败）；**命令不自动重发**（合闸/分闸有副作用）。时钟同步 C_CS_NA_1(103) 只确认、不校正。证据：`iec104/apdu_wraps_control_and_asdu`、`iec104/apdu_rejects_bad_start_and_length`、`iec104/apci_*`、`iec104/asdu_*`、`iec104/cp56time2a_*`、`iec104/quality_*`、`iec104/address_*`（纯函数）；从站纯函数 `iec104/slave_interrogation_returns_snapshot_and_end_marker`、`iec104/slave_single_command_applies_and_confirms`、`iec104/slave_setpoint_applies_and_confirms`、`iec104/slave_clock_sync_confirms`、`iec104/slave_unknown_ioa_rejects_with_cot_47`；主站连接/读/写 `iec104/driver_connects_and_starts_transfer`、`iec104/driver_probe_reads_snapshot`、`iec104/driver_reconnects_after_close`、`iec104/driver_reads_single_and_measured_points`、`iec104/driver_reads_numeric_array_with_value_codec`、`iec104/driver_marks_missing_ioa_as_bad`、`iec104/driver_read_quality_maps_bad_and_uncertain`、`iec104/driver_read_reconnects_on_link_failure`、`iec104/driver_writes_single_command`、`iec104/driver_writes_setpoint_float`、`iec104/driver_write_rejects_negative_confirm`、`iec104/driver_write_does_not_autoretry`；`uic sim` 端到端 `iec104/sim_mode_demo_config_reads_iec104_points`。明确不支持：TPKT/COTP 封装、FT1.2 文件传输、带时标类型（CP56Time2a 只解码不发送）、累积量/步位置/双点等类型。边界见 [protocol-status.md](protocol-status.md) §2.10 |
| FR-COL-18 | 欧姆龙 CIP 主站（NJ/NX，PRD 之外，CIP 栈的 dialect 补齐） | 已实现 | 复用 FR-COL-14 的整套 CIP 栈（24B 封装 / 会话 / ReadTag / WriteTag / 分片 / ForwardOpen），**新增的只有地址方言与欧姆龙画像**：`OmronCipAddress`（`GVL.Var` / 无前缀 `Var` / `Program.POU.Var` / `Var[n]` / `Var.Member` / `Var.0` 位段，多维数组 `Var[0,1]` 与非法文法在解析期拒绝）、`OmronCipConstants`（协议名 + 单标签读 1000B / 写 1444B）、`EipCipBasics` 画像字段（`ProtocolName` / `MaxReadBytes` / `MaxWriteBytes` / `SupportsStructTemplates`）、`OmronCipFactory`。超限**读**在发帧前逐点标坏（配置错，不连累同轮好点），超限**写**走 `WriteTagFragmented`(0x53) 按字节切块；UDT（`DataType.None`）读写与 STRING 明确拒绝；`transport=connected` 走 LargeForwardOpen + SendUnitData；`omron-cip` 与 `ethernet-ip-cip` 单例键隔离（`ProtocolName` 不同），绝不共用会话。协议数 25 → 26。证据：地址 `omron/address_global_variable`、`omron/address_gvl_and_program_paths`、`omron/address_array_and_member`、`omron/address_bit_segment`、`omron/address_dialect_dispatch`、`omron/address_rejects_multidim_and_garbage`；黄金帧 `omron/read_tag_golden_gvl`、`omron/read_tag_golden_global`、`omron/write_tag_golden`、`omron/frames_match_ethernet_ip_cip`；主站↔内置从站真 TCP 回环 `omron/probe_establishes_session`、`omron/read_gvl_and_pou_tags`、`omron/read_array_and_bit`、`omron/write_tag_round_trips`、`omron/write_bit_uses_masked_write`、`omron/read_over_limit_rejected`、`omron/write_over_limit_fragments`、`omron/udt_read_rejected`、`omron/udt_write_rejected`、`omron/connected_transport_round_trips`、`omron/sessions_are_not_shared_with_ethernet_ip_cip`。明确不支持：多维数组、UDT 结构体读写、STRING、Class 1 I/O、CIP Security。见 [protocol-status.md](protocol-status.md) §2.7 |
| FR-COL-19 | 欧姆龙 Host Link 主站（FA / C-Mode 两种负载，PRD 之外，补齐厂商矩阵里欧姆龙的两页） | 已实现 | `Uic.Codec.HostLink`（ASCII 外壳 + FCS + FA + C-Mode 纯函数）+ `Uic.Driver.HostLink`（会话、窗口、双模式）+ `Uic.Sim.HostLink`（进程内从站，TCP 与 pty 两条回环都用它）。**一套外壳两种负载**：`@` + 单元号(2 BCD) + 头代码 + 正文 + FCS(2) + `*CR`；FCS 从 `@` 到正文末尾逐 **ASCII 字符**异或（异或的是字符本身 `0x34`，不是解码出的半字节 `0x4`），两位大写十六进制。`mode=fins`（缺省）走 `FA` 帧：ASCII hex 化的 FINS 帧，FINS 头是**直连四字节**（ICF=`00`/DA2/SA2/SID，与 FINS/TCP 的网络帧共用同一份 `BuildBody`/`ValidateWritePayload`），支持全部 FINS 内存区与位访问；响应比请求多两位等待时间回显，按**奇偶性**判定（FINS hex 长度必为偶数，猜错长度变奇数、解析直接失败，自校验）。`mode=cmode` 走 `RR/RD/WR/WD`：地址与字数都是 4 位十进制，只有 CIO（0..6143）与 DM（0..9999）的字访问，**没有位命令**——`.bit` 地址与 bool 点在组帧前报 `address_error` 并点名 `mode=fins`（退化成「读整字再取位」的写会覆盖同字另外 15 位）；结束码 `00` 正常；`13`/`14`/`18`/`A3`/`A4`/`A8`（FCS、格式、帧长与「发送数据被中止」四类）→ `protocol`；`15`/`A5`（条目数/条目数据错）与 `01`（RUN 模式不可执行）→ `address_error`；`21`（CPU 单元故障）与未知码 → `protocol`；原始码进消息。读窗口：FA 单帧 250 字（一条响应上限 1115 字符，不是 FINS 的 499）、C-mode 单帧 30 字（不做多帧拼接）；读只合并同区、严格相邻的字，跨空洞/跨区各自起窗，写逐点。配置走设备标签 `unit`（0..31，缺省 0）、`mode`（`fins`/`cmode`）、`wait`（0..15，FA 的响应等待，单位 10 ms）；越界与未知值在构造期拒绝（32..99 不是合法单元号，现象是链路上完全没回帧）。传输 `serial`（现场 7 位数据位 + 偶校验 + 9600）或 `tcp`（串口服务器，一个连接一台上位机）。协议数 26 → 27。证据：外壳 `hostlink/fcs_xors_ascii_and_pads_to_two_digits`、`hostlink/frame_wraps_body_with_fcs_and_cr`、`hostlink/frame_parse_rejects_bad_fcs_and_terminator`；FA 黄金帧与解析 `hostlink/fa_read_request_golden`、`hostlink/fa_write_request_golden`、`hostlink/fa_response_text_strips_wait_echo`；C-mode `hostlink/cmode_read_request_golden`、`hostlink/cmode_write_request_golden`、`hostlink/cmode_parse_maps_end_codes`、`hostlink/cmode_rejects_bits_and_out_of_range`；配置 `hostlink/basics_defaults_and_labels`、`hostlink/basics_rejects_invalid_transport_unit_and_mode`；从站 `hostlink/slave_fa_reads_words`、`hostlink/slave_fa_reads_and_writes_bits`、`hostlink/slave_fa_writes_words`、`hostlink/slave_cmode_reads_and_writes`、`hostlink/slave_is_silent_on_bad_fcs_or_wrong_unit`；真 TCP 回环 `hostlink/factory_is_registered_in_host`、`hostlink/driver_probe_reads_cio_zero`、`hostlink/driver_fa_reads_and_writes_words`、`hostlink/driver_fa_reads_and_writes_bits`、`hostlink/driver_fa_merges_adjacent_words`、`hostlink/driver_fa_does_not_merge_across_gap_or_area`、`hostlink/driver_cmode_reads_and_writes`、`hostlink/driver_cmode_rejects_bit_points`；伪终端（7 位 + 偶校验）`hostlink/pty_fa_reads_words`、`hostlink/pty_cmode_reads_words`。共 27 条。明确不支持：跨网络路由（直连 ICF=`00`，`DNA`/`DA1` 固定 0）、C-mode 的位命令与 RC/RG 时钟命令、多帧响应拼接、订阅。见 [protocol-status.md](protocol-status.md) §2.8.1 |
| FR-COL-20 | 汇川计算机链接主站（H1U/H2U/H3U，PRD 之外，补齐厂商矩阵里汇川的 Computer Link 页） | 已实现 | 复用 FR-COL-13 的 1C 帧层（控制码、和校验、包长三型、上限 256/160/64/64、站号回显校验），新增的是「表」这一维：`Mc1cDeviceTable`（软元件码 + `Mc1cNumber`〔基数/位数/区间〕+ 站号上限 + 缺省消息封装 + 协议名）、`McNumberBase.Octal`（`X/Y` 八进制，线上原样回写；`X8`/`X9`/`X:0x10` 拒绝）、`Mc1cProfiles.Inovance`（9 项：位 X/Y/M/S/T/C、字 D/TN/CN；区间取 H3U 各档最大：X/Y 0–0377、M 0–7679 + 8000–8511、S 0–4095、T 0–511、C 0–255、D 0–8511、TN 0–511、CN 0–255）。站号 `00`–`0F`（D8121）、`pcNo` 固定 `FF`、缺省格式 4 都由表驱动，三菱侧（十六进制 X/Y、站号 31、缺省格式 1）逐条不变；codec 与地址解析按 profile 选表，内置从站也接受表参数（`Mc1cSlaveHandler.Handle(..., table)`），八进制解析两边共用一份口径。和校验必须开启（D8120 b13=1，手册五条示例帧逐条复算）；不做 SM/SD/R/V/Z、BT/WT/RR/RS/PC/GW/TT、位区 16 点一单元的字访问、无校验和模式。证据：报文级 `inovance-cl/protocol_dialect`、`inovance-cl/device_table`、`inovance-cl/table_must_cover_both_sides`、`inovance-cl/octal_addressing`、`inovance-cl/device_ranges`、`inovance-cl/golden_read_bits_from_manual`、`inovance-cl/golden_write_bits_from_manual`、`inovance-cl/golden_read_response_from_manual`、`inovance-cl/golden_word_and_octal_frames`、`inovance-cl/station_ceiling`、`inovance-cl/basics_defaults_to_format_4`、`inovance-cl/basics_label_guards`、`inovance-cl/mitsubishi_devices_are_not_inovance`；pty 回环 `inovance-cl/pty_read_words`、`inovance-cl/pty_write_read_back`、`inovance-cl/pty_read_octal_bits`、`inovance-cl/pty_read_timer_value` |
| FR-COL-21 | 西门子 PPI 主站（S7-200，PRD 之外，补齐西门子第 3 页） | 已实现 | `Uic.Codec.Ppi`（链路层纯函数：`PpiFrame` 组/解 `68 LE LER 68 DA SA FC [S7 作业] FCS 16`、`PpiFcs` 累加和、`PpiAddress` 区码入口、`PpiTransaction` 两段式步骤）+ `Uic.Driver.Ppi`（会话、串口复用、两段式/一阶段分流）+ `Uic.Sim.Ppi`（任意 Stream 上的从站，pty 与 TCP 回环共用）+ `Uic.Sim.S7` 的 `S7SlaveModel` 增补 AI/AQ 区。**链路层与 S7comm 完全不同**：`LE = LER = 整帧 − 6`，`FCS = DA…末数据字节的累加和 mod 256`（不是异或），`DA` = 从站 PPI 地址、`SA` = 主站地址（均 0–126），外层 `FC` 读 `6C` / 写 `7C` / 从站数据 `08` / 主站确认 `5C`，短帧 `10 DA SA 5C FCS 16` 只做确认，从站另有单字节 `E5`/`F9`。**两段式事务**：作业 → `E5` → 确认 → 数据帧（读）/ `E5`（写），也兼容直接回数据帧的一阶段从站（按首字节分流）。**应用层复用 `Uic.Codec.S7`**（`S7Read`/`S7Write` 组帧解析），PPI 只加链路层与地址入口；V 内存 = area `0x84` + **DB1**、I/Q/M = `0x81/0x82/0x83`（DB0）、AI/AQ = `0x06/0x07`（只字、位访问报错）。`addressName` 形如 `v:100`/`m:10.0`/`i:0.0`/`aiw:0`，表外区（`SM`/`S`/`T`/`C`/`HC`）与 bit 8–15 组帧前拒绝；单帧读写各 208 数据字节（按数据字节计，不含请求项/响应头开销），超限逐点标坏并点名上限、不发帧。配置走设备标签 `stationNo`（缺省 2）、`masterNo`（缺省 0）、`retries`、`timeoutMs`、`maxReadBytes`/`maxWriteBytes`、`probeAddress`（缺省 `v:0`）；串口侧按物理口引用计数复用，也可串口服务器转 TCP。协议数 29 → 30。证据：codec `ppi/read_vb100_golden_frame`、`ppi/read_vw100_golden_frame`、`ppi/read_m10_bit_golden_frame`、`ppi/write_vb100_golden_frame`、`ppi/confirm_frame_golden`、`ppi/fcs_is_additive_not_xor`、`ppi/length_equals_frame_minus_six`、`ppi/decode_data_frame_strips_s7_job`、`ppi/decode_read_response_frame`、`ppi/decode_rejects_bad_fcs`、`ppi/decode_rejects_bad_ed`、`ppi/decode_rejects_length_mismatch`、`ppi/decode_ack_single_bytes`、`ppi/address_maps_v_to_db1`、`ppi/address_maps_m_i_q`、`ppi/address_maps_ai_aq_word_only`、`ppi/address_rejects_sm_and_tc`、`ppi/address_rejects_bit_8_to_15`、`ppi/inner_read_item_matches_s7codec`、`ppi/transaction_steps_are_read_then_confirm`、`ppi/constants_match_the_spec`；回环 `ppi/probe_reads_vw0`、`ppi/pty_read_vw`、`ppi/pty_write_read_back`、`ppi/pty_read_vd_float`、`ppi/pty_bit_toggles_only_that_bit`、`ppi/pty_input_and_output`、`ppi/pty_analog_word`、`ppi/read_limit_boundary`、`ppi/slave_two_phase_starts_with_e5`、`ppi/slave_one_phase_starts_with_data`、`ppi/one_phase_slave`、`ppi/tcp_loopback`。明确不支持并报错：多主令牌环、STOP/RUN、密码读取、固件下载、自由口、`SM`/`S`/`T`/`C`/`HC`、AI/AQ 位访问、SD1 短帧寻呼、PPI Over Ethernet（走 `s7`）。见 [protocol-status.md](protocol-status.md) §2.13 |

## 2. 数据模型与配置（FR-CFG）

| 编号 | 需求 | 状态 | 证据 / 说明 |
|---|---|---|---|
| FR-CFG-01 | 四类寻址统一模型 | 1c 文本化 | 配置层使用协议私有 `addressName`，BACnet object 语法扩展为 `object:<type>:<instance>:<property>[:<index>[:<writePriority>]]`；索引 0 合法，优先级仅用于写。旧结构化 `propIndex=0` 仍迁移为无索引，`>0` 映射数组元素索引。其余 register/symbol/file/object 形态仍由驱动解析（FINS 把 register 形态细化为 `<区>:<字>[.<位>]`，区名与字/位代码的映射在 `Uic.Codec.Fins` 里，仍走 `addressName` 文本）。证据：`bacnet/object_address_parses_index_and_priority`、`bacnet/object_address_rejects_bad_priority`、`bacnet/object_address_round_trips`、`bacnet/read_property_with_array_index_frame`、`bacnet/write_property_index_and_priority_frame`、`config/four_address_kinds_validate`、`template/one_template_targets_modbus_and_s7` |
| FR-CFG-02 | 数据类型系统（≥8 类，含数组） | 已实现 | 1c 起统一到 Snet 的 40 值集合（标量 23 + 数组 17）：bool/byte、int/uint 16/32/64 及六组别名（`Float`/`Single`、`Short`/`Int16`…）、float32/float64、string、bytes=ByteArray、datetime/date/time；BCD 已退出（旧线名 `bcd16`/`bcd32` 读入时折成 `uint16`/`uint32`）。线名与历史/北向共用 `JsonEnum`，旧线名 `float32`/`float64`/`bytes` 保持字面不变：`json/enums_are_lowercase_wire_names`（含「`bytes` 仍写作 `bytes`」「别名不合并」与未知名字解析失败）、`config/accepts_wire_names_and_rejects_unknown_type`（配置写出→读回、数组线名的寄存器宽度按 `ElementType`、拼错必须报错）、`csv/accepts_wire_names_and_rejects_unknown_type`、`codec/alias_types_share_bytes_and_keep_identity`。datetime 固定 4 寄存器 int64 Unix 毫秒 UTC，北向用 ISO-8601 UTC 文本：`codec/datetime_is_unix_milliseconds`、`json/datavalue_wire_shape_is_stable`、`opcua/anonymous_session_read_write_subscribe`。数组用「元素类型 + 元素个数」正交表达（`dataType` + `count`），只允许定宽数值类型，逐元素套字节序、逐元素缩放、死区取最大变化：`codec/array_roundtrip_per_element_byte_order`、`codec/array_encode_rejects_wrong_element_count`、`codec/array_rejects_non_numeric_element_types`、`json/datavalue_array_shape`、`json/config_point_count_roundtrip`、`pipeline/array_scales_element_wise`、`pipeline/deadband_array_uses_largest_change`、`config/array_count_rules`、`csv/imports_array_count`、`contract/points_expose_array_count_and_values`，另 4 份数组黄金帧 |
| FR-CFG-03 | 字节序 ABCD/CDAB/BADC/DCBA | 已实现 | 四种排列见 `codec/byte_order_encodes_as_expected`、`codec/byte_order_roundtrip`、`json/enums_are_lowercase_wire_names`；字序只作用于 32/64 位数值，`string`/`bytes` 按原样字节流读写（否则设备级 `byteOrder` 为 `float32` 设成 `cdab` 会把该设备所有文本点位读成乱码）：`codec/byte_order_does_not_scramble_text` |
| FR-CFG-04 | 设备模板 + 参数化实例化（≥50 实例） | 已实现 | `template/instantiate_fifty_devices`（50 个实例逐个断言）、`contract/template_instantiates_and_applies_devices`、`template/rejects_bad_parameters`、`template/store_rejects_unknown_placeholder`。设备 id 撞车拒成 `422 template.invalid_instance`（问题点 `device.id`，不静默覆盖）：两条撞车路径分别钉住——同一次请求两实例渲染出同一 id（连预览都拒）、`apply:true` 撞上现有设备；**code + path 都钉死而非只钉 422 状态码**（422 同样匹配泛化的 `config.invalid`，撞车护栏若被删会退化成配置校验的泛泛重复）：`contract/template_rejects_device_id_collisions` |
| FR-CFG-05 | 点表 CSV 导入（地址表达式 + 命名规则） | 已实现 | `csv/address_expressions`、`csv/import_merges_and_reports_conflicts`、`csv/rejects_non_register_addressing`、`contract/points_csv_import_previews_and_applies`、`contract/points_csv_import_overlays_by_id_without_full_replace`；支持 `40001` / `holding:100` / 分列三种写法；**只表达寄存器寻址**——file/symbol/object 的专属列（fileId/recordId/path/objectType）与非 register 的 `kind` 值会被明确拒绝并提示改用 JSON 配置，不当成寄存器地址静默忽略。**同 id 覆盖、其余保留**（合并而非整表替换）此前只在 `csv/*` 与「预览+新增」用例里间接经过、`contract/*` 从不发同 id 行，覆盖分支零断言；`points_csv_import_overlays_by_id_without_full_replace` 用一条同 id 行钉住 `updated` 分类、覆盖生效、未提及点位保留三件事 |
| FR-CFG-06 | 命名唯一性与非法字符校验 | 已实现 | 通道/设备/点位各自的重复 id 与命名规则都在 `ModelValidator` 里一次列全，且**每条都定位到出问题的字段路径**（`channels[BAD].id` 这类）。语法合法但语义不可用（空 site、指向不存在的通道、无点位）一次报出全部问题而不是只报第一条：`config/rejects_invalid_documents`。逐类非法形态覆盖 29 类，其中三类是重复 id —— 重复通道 id、重复设备 id、同一设备内重复点位 id：`config/rejects_twenty_invalid_shapes`。**北向 MQTT 的主题模板与命令主题静态校验此前只测了 `qos`，其余规则零断言**（configuration.md §mqtt 明列数据通道主题必须含 `{device}` 与 `{point}`、且以 `topicPrefix` 开头或含 `{site}`，命令主题不得含 `{device}`/`{point}`、命令结果主题必须与命令主题不同，另设了密码没用户名时无意义这条）——主题模板写错会让不同设备的点位渲染到同一条主题上互相串数据，命令主题写错会让每条设备订阅到同一条命令流、把别的设备的命令也执行了。本轮把五条规则各加进 `config/rejects_twenty_invalid_shapes` 矩阵（只测「缺 `{point}`」与「既不在前缀又无 `{site}`」两个方向、省略「缺 `{device}`」这个对称的 OR 另一侧），逐条各自扰动、恢复后 225 ms PASS |
| FR-CFG-07 | 配置 Schema 校验（启动即校验） | 已实现 | `config/rejects_invalid_documents`、`contract/config_validate_reports_problems`；非法配置退出码 2。`uic check` 与启动共用同一份引用检查（`Scheduler.CheckReferences`）与同一组驱动注册表：协议没注册时同样退出码 2 并指出 `channels[x].protocol`，不会「check 通过、启动失败」：`sdk/check_command_rejects_unregistered_protocol`、`sdk/check_references_flags_unregistered_protocol` |
| FR-CFG-08 | 配置版本化（内容哈希）+ 历史列表 | 已实现 | `config/id_is_content_addressed`、`config/recommit_of_identical_content_keeps_one_version`、`config/bootstrap_prefers_current_pointer`；REST 版本列表每项带 `current` 标记指出当前生效的那一版（控制台据此打「当前」芯片、只对非当前版本显示回滚），此前零断言，`contract/version_list_marks_the_current_one` 钉住「恰好一版为真 + 指向 apply 后生效的版本号」，两处分别扰动（写死 true → `<1>, got <2>`；写死 false / `!= current` → 标记落到旧版本）。`GET /api/v1/config/versions/{id}`「某个版本的完整内容」此前只有 404 覆盖、成功路径零 HTTP 断言，`contract/version_content_loads_the_requested_historical_config` 造两版后按 id 取回：响应回显请求的 id、取旧版得旧描述（不是当前）、取新版得新描述（不是固定某版），三处分别扰动——`version` 写死 `"wrong"`、`LoadVersion(id)` 换成 `CurrentConfig`（只坏旧版那半）、换成 `Versions().Last()`（只坏新版那半） |
| FR-CFG-09 | 配置差异对比 | 已实现 | `config/diff_finds_changed_added_removed`、`config/diff_text_is_human_readable`；字段级路径（点号连字段、数组用 `[i]`，如 `channels[0].name`、`devices[1]`；**不是** RFC 6901 JSON Pointer，`Diff` 直接产出这种可读路径）；凭据字段的前后值在 REST 响应里脱敏（`contract/config_is_redacted`）；REST 参数语义：`from` 必填（缺 → 400 `request.missing_parameter`，不是 404「版本不存在」）、省 `to` 时默认与当前生效版本比（响应 `to` 指向刚 apply 的新版本），由 `contract/config_diff_requires_from_and_defaults_to_current` 钉住，两处分别扰动。**diff 的数组「按索引逐项比较」此前只在顶层验证**（`diff_finds_changed_added_removed` 改的是整个 `devices` 数组、某个渠道名字段；从没碰到过「数组**内部某个元素的某个字段**变了」这条最常见的审阅路径），`diff_text_is_readable` 又只看得到 `~` 一处、没验证过 `+`/`-` 两个前缀。运维改一台设备的一个点位地址、通道改个 host，靠的就是 diff 精确到 `devices[0].points[0].dataType` 这种元素级路径；把 `Walk` 的数组分支改成集合语义（整段重排成一个 `changed`），配置审阅照样「能跑」，但 diff 退化成「整个 devices 数组变了」，看不出具体哪台设备哪个字段。新增 `config/diff_reports_element_level_changes_inside_arrays`：造三处改动——设备元素标量字段（`devices[1].name` changed）、嵌套数组元素字段（`devices[0].points[0].dataType` changed）、数组末尾新增整点位（`devices[0].points[4]` added），断言 diff 精确到这三条元素级路径、且 `DiffText` 里新增行以 `+ ` 开头、修改行以 `~ …: … -> …` 开头。四处各绑一条独立表达式，分别扰动：把数组分支改成整段 `changed` → `devices[1].name` 那条红（退化成整个数组）；把 added 的 `+ ` 前缀写成 `~ ` → DiffText 的 `+ devices[0].points[4] = ` 那条红；把 changed 的 `~ …:` 分隔写成 `~ …=` → DiffText 的 `~ devices[1].name: … -> …` 那条红；恢复后 336 ms PASS |
| FR-CFG-10 | 一键回滚（回滚也产生新版本） | 已实现 | 需求要的是「历史只增不改，回滚不是把指针往回拨」；实现上 `Rollback` 走 `Commit`，而版本 id 是内容寻址的——回滚到某个旧内容时该版本文件已存在，**不会**多出一个重复版本文件，改动的是 `current` 指针。`config/rollback_adds_a_version` 断言的正是这个精确语义：`Rollback(firstId)` 返回 `firstId`、版本数仍为 2、被越过的那份仍在盘上、`current` 指回原版本。回滚作为**一次独立操作**留痕在审计里（`config.rollback`，带 `requested`/`durationMs`/`restartedDevices`）。这三个 detail 字段此前的空白由 `contract/rollback_audit_carries_requested_duration_restarted` 钉住：改一处设备名 apply 成 v2 后回滚到 v1，查 `GET /api/v1/audit?action=config.rollback` 断言 `detail.requested` 正是回滚到的版本 id、`detail.durationMs` 是非负整数、`detail.restartedDevices` 是数组（只含被重启的设备 id）。非空验证：把 `requested` 写死成常量 → FAIL `the audit names the version the rollback requested`；把 `restartedDevices` 从 detail 去掉 → FAIL（字段缺失）；把 `durationMs` 写成 `-1` → FAIL `the recorded duration is non-negative, got -1`。所以「产生新版本」在内容寻址模型下应读作「产生一次可追溯的新提交」，而不是磁盘上多一份同内容文件 |
| FR-CFG-11 | 配置原子写（临时文件 + fsync + rename） | 已实现 | 原子写机制本身由 `config/atomic_write_never_leaves_a_half_written_state` 钉住：连写 20 份后目录里不残留 `.tmp`、指针切过去的那份版本文件是完整可解析 JSON、`current` 指向最新提交（`reload_after_restart` 只证「重启捡得到」，证不了「不残留临时文件 + 指针指向的文件完整」） |
| FR-CFG-12 | 热更新：只重启受影响设备 | 已实现 | 「**只**重启受影响设备」由 `lifecycle/hot_update_only_restarts_affected_devices` 钉住：两台设备只改其中一台的周期，`ApplyResult.Restarted` 只含被改的那台、`Unchanged` 只含另一台，并用 actor 实例身份作最强证据——未改动那台的 `Find` 返回同一对象（真没被拆过），改动那台换成新实例。此前 `Restarted`/`Unchanged` 与 apply 响应里的 `restartedDevices` 从未被断言（既有用例只查 `Removed`/设备数/配置应用成功），若 `ApplyAsync` 退化成「任何 apply 都拆掉重建所有设备」它们照样全绿。diff 按设备/点位粒度（`SameDevice` 走 JSON 全量比较、`ChannelChangedForDevice` 单独判通道）。下线设备的观测状态一并清理（否则删了又加回来不重推 `$state`、且吞掉第一轮停滞告警）：`lifecycle/removed_device_is_forgotten`、`lifecycle/readded_device_republishes_its_state`；读挂死时下线不被阻塞，否则配置应用与关机一起挂住：`lifecycle/hung_read_does_not_block_shutdown`。apply 是原子的：动 actor 之前先做 `Preflight`（设备 → 通道 → 驱动全量解析），驱动没注册整份拒绝（422 + `channels[x].protocol`），不会留下「旧设备已拆、新设备建不出、配置没换」的半应用状态：`lifecycle/failed_apply_leaves_running_devices_alone`、`contract/apply_refuses_unregistered_driver`。版本写不下盘（磁盘满/只读挂载）时把设备退回上一份配置再报错，「apply 失败 = 什么都没变」：`lifecycle/unpersisted_apply_rolls_the_devices_back`；北向 sink 的装配（MQTT 自签 CA）也前移到无副作用阶段，不会先断旧连接、提交版本再报 422：`lifecycle/bad_mqtt_ca_fails_before_anything_changes` |
| FR-CFG-13 | 配置导入/导出（跨版本迁移） | 已实现 | `config/migration_is_explicit_and_versioned`、`config/migrates_v0_legacy_shapes`、`config/migration_preserves_unknown_sections`（未知段落 `northbound.webhook` 迁移后连同内容原样保留，删光即红）、`config/repository_examples_validate`（仓库 `examples/` 三个示例都能直接 `check` 通过）、`contract/config_export_import_round_trip`、`contract/config_import_migrates_legacy_shape`、`config/redacted_secrets_are_restored`、`contract/apply_keeps_redacted_secrets`（默认导出的 `***` 在 apply/import 时按同路径还原）。迁移覆盖 `server.*`、`storage.dir`、`concurrency`、`devices[].channel`、transport 对象、数字 stopBits、`northbound.mqtt.broker`（`tcp://host:port` → `host`/`port`，此前零断言，`config/migrates_mqtt_broker_to_host_and_port` 用非默认端口 8883 分别钉住去 scheme、拆端口值、删旧键三处）；时长接受 Go 复合写法。v0 旧字段写成非字符串（`server.listen` 为数字、`token`/`transport.kind` 为对象/布尔）时迁移链归 `ConfigException` 而不是抛裸 `InvalidOperationException` 冒成 500——客户端配置错误不能误报成网关故障：`config/migration_rejects_non_string_legacy_fields`（单元层钉异常类型）、`contract/malformed_legacy_field_is_not_a_server_fault`（HTTP 层钉 validate 200/`valid:false`、apply 422） |

## 3. 调度与运行时（FR-RUN）

| 编号 | 需求 | 状态 | 证据 / 说明 |
|---|---|---|---|
| FR-RUN-01 | 时间片调度，避免同周期设备同时打满 | 已实现 | 每设备独立 `nextDue` + 50 ms tick；启动时按「设备序号 / 设备总数」把设备自己的 interval 均分（100 台 1s 设备即每 10 ms 一台），失败退避再叠加抖动：`schedule/phase_spreads_devices`、`schedule/scheduler_assigns_phases` |
| FR-RUN-02 | 每设备串行、跨设备并行 | 已实现 | **每设备串行**：同一连接上的读/写永不并发，`engine/conn_is_never_called_concurrently`（计数驱动统计重叠次数）。**跨设备并行**：每台设备一个独立采集循环、通道闸门按通道划分，两台设备不会互相等待——`engine/devices_collect_in_parallel`（屏障驱动：两个读必须同时在飞才能放行，串行调度会以「没有并发」明确失败，不靠时序猜）。真实链路上事务按序完成由 `loopback/read_returns_values_in_order`、`loopback/planner_windows_round_trip`、`loopback/fragmented_response_is_reassembled`、`loopback/cancellation_returns_promptly` 覆盖 |
| FR-RUN-03 | 通道并发上限与写优先 | 已实现 | `ChannelGate`：写等待计数让新读让路；上限支持热更新：`SemaphoreSlim` 容量改不了，上限变化必须换新闸门——原来的 `GetOrAdd` 会让「配置写 1、实际按 4 路并发」一直持续到进程重启：`lifecycle/channel_concurrency_follows_hot_update`。写优先本身此前无断言，补 `engine/channel_gate_lets_queued_writes_go_first`（容量 2 被两个读占满 → 写排队 → 写结束后才来的读仍不得占用第二个空槽位）；「不重叠」由 `engine/conn_is_never_called_concurrently` 验证 |
| FR-RUN-04 | 指数退避 + 抖动重连 | 已实现 | `DeviceActor.BackoffDelay()` → `ScheduleMath.Backoff`：`interval × 2^n`（n 截断在 6 档）上限为 `RecoverInterval`（基数大于上限时取基数，避免「退避」反而变短），叠加 `[0, 10%)` 正向抖动——只加不减，防止整批同时失败的设备在同一毫秒齐刷刷重连。**退避算术本身有直接断言**：`schedule/backoff_grows_then_caps`（抖动取 0 时逐档核对 1×/2×/4×、2^6 被 `recoverInterval` 截住、抖动上限 10%、基数大于上限不被缩短）。重试语义：1c 起 `devices[].retries` 不再按错误类型区分——本轮全坏且有剩余次数就重试，重试前先断开避免迟到帧——`engine/transient_failure_is_retried`、`engine/bad_quality_batch_is_retried`（timeout 返回批）、`engine/comm_error_batch_is_retried`（**comm_error 返回批**：`IsTemporary` 与抛异常路径走不同判定分支，单列一条守住）、`engine/deadline_is_retried_as_timeout`、`engine/address_failure_is_retried`（抛异常路径地址错也按次数重试）、`engine/retries_are_finite` |
| FR-RUN-05 | 熔断（连续失败降级 + 定期探活） | 已实现 | `DeviceActor` 状态机：连续失败累计到 `devices[].failureThreshold`（默认 3）之前是 `Degraded`，达到即转 `Faulted` 并关掉当前连接（换代次，迟到的结果作废）。**没有独立的探活定时器**：熔断后靠 `BackoffDelay()` 的退避重连继续尝试，间隔从最快周期按 2^n 增长、上限 `recoverInterval`，重连成功才回到 `Collecting`——原先 `SchedulerOptions.ProbeInterval` 只是个从未被读取的旋钮，已删除。`address` 类错误在 1c 起同样计入熔断。证据：`engine/failure_threshold_trips_the_breaker`（逐轮放行驱动，断言 1/2 次失败为 `Degraded`、第 3 次转 `Faulted`、换代次、失败计数、熔断后仍重连）、`engine/retries_are_finite`（一轮用完重试后降级）、`engine/address_failure_is_retried`（抛异常路径地址错也按 `retries` 重试，Retries=3 时第 2 次成功即恢复）、`engine/address_error_batch_counts_toward_breaker`（**返回批路径**地址错：坏值原样发布、**计入**熔断，threshold=1 即触发 `faulted`） |
| FR-RUN-06 | 代次隔离（旧结果丢弃） | 已实现 | 代次在重连/重启/熔断关连接时递增，`CollectOnceAsync` 逐样本比对代次，不一致就整批丢弃。**断言到的是「代次递增」**：`engine/actor_reports_state_and_generation`（重启换代次）、`engine/failure_threshold_trips_the_breaker`（熔断关连接同样换代次）。「比对代次后真的丢了在途结果」这一动作**无自动化断言**——要构造它得让连接在读取返回的瞬间被替换，现有驱动接口没有可控的插入点，不做假证 |
| FR-RUN-07 | 质量码 6 态 + 时间戳三分离 | 已实现 | 6 态 `QualityType`（`Normal`/`Exception`/`None`/`DataTypeError`/`ParseUnknown`/`ParseError`，线上名 `good`/`bad`/`uncertain`/`address_error`/`parse_unknown`/`parse_error`），驱动异常统一折成质量码见 `QualityMap.From`；旧 9 态在 1c 收口时删除，`stale`/`timeout`/`comm_error`/`not_connected`/`disabled` 分别折到 `bad` 或 `uncertain`（原因由样本 `message` / 写结果 `error` 携带）。**时间戳「三分离」**指 `Sample` 同时带三类时标：`DeviceTime`（对端/设备给的时刻，可空）、`CollectedAt`（采集发生的墙钟时刻）、`MonoAt`（同一采集的单调时刻）。用途有断言：变化率死区的 Δt 取单调而非墙钟，校时跳变既不凭空造尖峰也不抹平真实变化——`pipeline/deadband_rate_ignores_a_clock_jump`。质量码传播（坏值不参与缩放、保留原因、质量跳变必定上报）：`pipeline/bad_quality_skips_scaling`、`pipeline/bad_quality_preserves_reason`、`pipeline/deadband_reports_quality_transitions`。**错误 → 质量码整张映射**逐档钉住：`pipeline/error_kind_maps_to_quality` 把 `QualityMap.From` 全 8 档（Timeout/Connection/Address/Unsupported/Permission/Canceled/Protocol/Internal）逐档点名并加反向守卫（只有 Address 能成 `DataTypeError`，其余一律 `Exception`，绝不折成 `Normal`/`None`）——这是所有驱动 catch 块共用的唯一映射，漂移会让整网设备的断链在告警里看起来像「值坏」而非「连不上」。健康分桶与线名也随 6 态收敛：`contract/health_points_split_good_bad` 钉住 `points` 只剩 good/bad 两桶、`stale` 键退役；`json/enums_are_lowercase_wire_names` 钉住 6 态双向映射（含 `parse_unknown`/`parse_error`）与「整数枚举被拒绝」（把 `ToWire(None)` 改成 `bad` 时该用例与 `contract/uncollected_point_reports_not_connected_placeholder` 各自 FAIL）。**已断言**：`Sample.DeviceTime`/`CollectedAt`/`MonoAt` 由生产采集路径（`DeviceActor` → `Pipeline.Process`）逐字段真实填对——`engine/sample_carries_three_timestamps` 起一个真实 `DeviceActor` + 驱动（每轮返回固定对端时标 `DeviceStamp`），轮询缓存收集两轮样本，断言：① 驱动给的 `DeviceTime` 原样落进样本（不能被采集时刻顶替）；② `CollectedAt` 落在真实采集窗口 `[before, after]` 内、逐轮不回退；③ `MonoAt` 非空，且两轮之间的单调 Δt 与墙钟 Δt 一致（<0.1 s）——把 `monoNow` 漏传给 `Pipeline.Process`（`MonoAt=null`）时用例 FAIL `the monotonic stamp is filled by the collection path`。此前 `pipeline/*` 全是手工构造样本、只验证加工逻辑，驱动层用例（opcua/mqtt/bacnet）只验证 `RawSample` 带对端时标，没有一条走过「真实 actor 采集 → Pipeline 填三时标 → 落缓存」的完整链路。`json/datavalue_wire_shape_is_stable` 只钉 `DataValue` 的 JSON 线格式 |
| FR-RUN-08 | 单调时钟用于调度与超时 | 已实现 | `nextDue` 与等待都基于 `Stopwatch.GetTimestamp()` + `ScheduleMath`；NTP 校时/手工改钟不会推迟或提前采集。样本时间戳仍用墙上时钟：`schedule/monotonic_arithmetic`。同一原则贯彻到「走了多久」的度量：`/health` 的 uptime 用单调时钟，校时跳变不会让它凭空多出一小时：`schedule/uptime_ignores_a_clock_jump`；**写命令的去重窗口**也用单调时钟，否则一次校时前跳会让同一条命令再执行一遍（对一个写点位的命令就是重复物理动作）：`mqtt/command_dedup_ignores_clock_jump`。限流桶的配额恢复与空闲清扫同样按单调时钟（前跳会让攻击者瞬间拿回全额配额，后跳会让正常客户端被永久 429）：`limits/wall_clock_jump_does_not_refill`、`limits/prune_drops_idle_buckets` |
| FR-RUN-09 | 运行态与配置态分离 | 已实现 | `ConfiguredState` / `RuntimeState` 两套枚举，`GET /api/v1/devices` 同时返回 `configuredState` 与 `runtimeState`。验收用两台设备对照：停用的仍出现在列表里（配置与点表都在）、两个字段都是 `disabled` 且不产生样本；启用的那台 `configuredState` 恒为 `enabled` 而 `runtimeState` 走「configured → collecting」这套词汇表——把任一边抄成另一边会立刻露出来：`contract/disabled_device_shows_both_states` |
| FR-RUN-10 | 看门狗（采集心跳 + 资源水位降级） | 已实现 | 采集心跳：`DeviceStateWatcher` 检测「超过 max(10 × 设备最慢点位周期, 30 s) 无新样本」并记 `uic_watchdog_stale_total`，阈值按**最慢**周期放宽——只挂慢变量的设备本来两次样本之间就有大空档，按最快周期算会把正常采集误报成停滞；同一条告警 5 分钟内去重；恢复由 `DeviceActor` 的读超时与重连完成，进程级僵死交给外部 supervisor（NFR 故障矩阵）。证据 `fault/collection_stall_is_reported`（假死仍报「采集中」但样本不动 → 记账，去重窗口过后再报一次）、`fault/clock_jump_does_not_fake_a_stall`（只拨墙钟不拨单调时钟 → 不报）、`fault/stall_threshold_follows_the_slowest_point`（10 s 点位周期 ⇒ 阈值 100 s：60 s 不报、110 s 报）。资源水位：`ResourceMonitor` 按 `storage.minFreeBytes/resumeFreeBytes/maxMemoryBytes` 判定，磁盘告急时暂停文件日志与 journal、健康转 `degraded`、`problems` 标 `$resources`，恢复后自动重启；证据 `resources/disk_pressure_has_hysteresis`、`resources/memory_pressure_has_hysteresis`、`resources/unreadable_probe_is_not_pressure`、`resources/file_log_pauses_during_pressure`、`contract/resource_pressure_degrades_health` |
| FR-RUN-11 | 优雅退出（停调度、flush 队列、关连接） | 已实现 | `GatewayRuntime.DisposeAsync` 先 flush（3 s）再发 `$death`；SIGTERM 由 Kestrel 的 `RunAsync` 触发生命周期。验收进程内真实 runtime：停机时队列里三条待投记录全部送达且队列清空（flush 在 `$death` 之前），以及 sink 一直失败时停机仍有界返回、未投完的记录留在盘上重放：`shutdown/flush_runs_before_death_and_clears_the_queue`、`shutdown/flush_gives_up_after_the_deadline` |

## 4. 数据处理（FR-PROC）

| 编号 | 需求 | 状态 | 证据 / 说明 |
|---|---|---|---|
| FR-PROC-01 | 线性缩放与偏移 | 已实现 | 读方向 `raw × scale + offset`，整型四舍五入：`pipeline/scale_and_offset`、`pipeline/rounding_for_integer_types`。写方向按同一组参数**反算**回寄存器原始值（否则「写 10、读回 1」，且 confirm 回读在原始值域里比较会把错误写入报成 `verified: true`）：`contract/write_values_are_engineering_units` |
| FR-PROC-02 | 死区（绝对值/百分比/变化率） | 已实现 | `pipeline/deadband_percent_uses_range_span`、`pipeline/deadband_rate_uses_elapsed_time`、`cache/publish_configured_applies_point_rule`、`csv/imports_deadband_mode_and_range`；`Point.DeadbandMode` 与 `Pipeline.ExceedsDeadband` 三种模式，语义见 [configuration.md](configuration.md#死区) |
| FR-PROC-03 | 质量传播（坏值不参与数值计算；质量跳变永远上报） | 已实现 | 坏值不参与缩放：`pipeline/bad_quality_skips_scaling`（`raw.Value is null || Quality != Good` 时原样透出，不乘 scale/加 offset）；坏值保留原因：`pipeline/bad_quality_preserves_reason`（`error` 字符串原样带上）；质量跳变是事件：`pipeline/deadband_reports_quality_transitions`——good↔timeout 即使值没变也必须上报，但**同坏质量**下换了个不同的坏值不再反复上报（那不是新信息）。死区按数值比较只在两侧都是 good 时进行 |
| FR-PROC-04 | 单位与量程元数据 | 已实现 | `unit` 贯穿配置与北向；`rangeMin`/`rangeMax` 进入 `Point`、配置校验、CSV 导入与点位 JSON，证据 `config/deadband_and_range_rules`、`csv/imports_deadband_mode_and_range` |
| FR-PROC-05 | 计算点（表达式） | 刻意没做（C） | Wave 2；`Pipeline` 已留出质量传播点 |
| FR-PROC-06 | 报警判定 | 刻意没做（C） | Wave 2；需要独立的报警状态机、确认与抑制 |

## 5. 北向输出（FR-NOR）

| 编号 | 需求 | 状态 | 证据 / 说明 |
|---|---|---|---|
| FR-NOR-01 | REST：当前值、历史、配置、状态 | 已实现 | 当前值/配置/状态：`contract/devices_and_points_are_listed`（含 `quality` 未知值 400 而不是静默过滤成空列表）；历史：`GET /api/v1/history`，证据 `contract/history_query_reads_journal`（去重键带采集时间，`seq` 重启后回绕不得吞掉新样本）。列表分页的 `cursor` 是不透明串，只接受服务端发出的形式；解不出非负整数或被改写一律 `400 request.invalid_cursor`，不会静默回到第一页（否则客户端只看到「整页重复」而状态码是 200）：`contract/pagination_cursor_is_validated`。分页的 `limit`（1..1000，默认 100）也逐条钉住上限、缺省与落回：超上限夹到 1000（`total` 仍如实统计全部 1001 个点位）、不传取 100、`limit<=0` 落回 100——造 1001 个点位把「夹到 1000」「缺省 100」与「返回全部」区分开，三处不同代码（`ParseInt(..., 100)` 缺省 / `limit <= 0 ? fallback` 分支 / `Math.Min(limit, max)` 上限）分别扰动、各自独立 FAIL：`contract/list_limit_is_capped_and_defaults`。鉴权与限流的路径前缀判定与路由一样**忽略大小写**：路由不区分大小写，按大小写敏感判前缀会让 `/API/v1/devices` 被当成静态资源直接放行（一次大小写改写即鉴权绕过），限流同理会免费发放配额——未认证/已认证两个方向各钉一条：`contract/api_requires_bearer_token`、`contract/rate_limit_returns_429_with_the_shared_code`。**「配置了但从没采到」的点位如实报 `uncertain`（6 态 None）+ 按点位 `dataType` 的 0 占位值**（`contract/uncollected_point_reports_not_connected_placeholder`：northbound-api.md §设备与点位 最后一句明写这句，但既有 `disabled_device_shows_both_states` 只断言「quality != good」——把质量码改成 `bad`、把占位类型写死 float64、或把占位值编成 1，弱断言都照常通过，现场就是「停用设备报了个像模像样的 42℃」、运维去查设备而不是查配置。用停用设备读 float64 的 `temp` 与 bool 的 `flag`，三条断言分别扰动：`expected <"uncertain">, got <"bad">` / `expected <"bool">, got <"float64">` / `expected <0>, got <1>`，恢复后 2.6 s PASS）。**列表的 `q` / `device` 过滤逐个钉住**（`contract/list_filters_narrow_by_q_and_device`：§设备与点位明写「设备列表另支持 `q`（按 id / 名称过滤）；点位列表支持 `device`、`quality`、`q`」，但 `quality` 之外全是零断言——`q` 从没被发过；点位的 `device` 只出现在分页用例里而那套配置只有一台设备，所以「排除别的设备」从没被证明过；点位 `q` 与 `/devices/{id}/points?q=` 也各是独立一行。用两台名称/点位都不同、但都含同名 `temp` 的设备，五条断言对应五处独立表达式：设备 `q` id 分支（删 → `<1>, got <0>`）、名称分支（删 → `<1>, got <0>`）、点位 `device` 过滤（恒真 → `<2>, got <4>`）、点位 `q`（恒真 → `<1>, got <4>`）、单设备点位 `q`（恒真 → `<1>, got <2>`），五条分别扰动、恢复后 1.8 s PASS）；**设备列表的「成功率 / P95」逐个钉住**（`contract/device_stats_report_success_rate_and_p95`：§设备与点位 :471 明写设备列表「含运行态、成功率、P95」，但 `devices_and_points_are_listed` 只断言了 id/protocol/points，`stats.successRate` 与 `stats.p95DurationMs` 零断言。构造一台 `fault=address` + `faultAt=1` 的虚拟设备——地址错不计入熔断、状态回到 collecting 继续读——于是 `readsFailed=1`、`readsTotal` 增长、`successRate=(total-failed)/total<1`；三条断言各自扰动：失败未计数 → `failed=0`、成功率写死 1.0 → `expected 0.8571, got 1`、P95 恒 0 → `got 0`）；**单点响应的 `writable` / `deadband` / `deadbandMode` 逐个钉住**（`contract/point_view_exposes_config_fields`：§设备与点位 :516-534 的单点示例点名这三个「原样来自点位配置」的字段，但既有用例只断言了 value/quality/unit/seq/interval/effectiveInterval/rangeMin/rangeMax/count，这三个字段零断言。用 `writable=false` + `deadband=5` + `deadbandMode=percent`（配 0..100 量程）的点位 GET 单点，三条断言对应 `ToPointView` 采集分支 :534/:535/:536 三处独立表达式，逐条扰动：writable 写死 true → `expected <False>, got <True>`、deadband 写死 0 → `expected <5>, got <0>`、deadbandMode 写死 "absolute" → `expected <"percent">, got <"absolute">`） |
| FR-NOR-02 | REST：写入点位（需权限，三态结果） | 已实现 | 三态结果与逐点裁决：`contract/write_returns_per_point_results`；写端点要求 `point.write`，只读角色与审计员被拒并记 `auth.forbidden`：`contract/auth_roles_are_enforced`。单点与批量都支持 `X-Idempotency-Key`：`contract/single_point_write_is_idempotent`，窗口按**单调时钟**算，校时跳变既不把重投当成新写入重复执行、也不会让缓存永不失效：`contract/idempotency_window_ignores_a_clock_jump`。幂等键绑定请求体，同一个 key 配另一份请求体返回 `409 request.idempotency_conflict`（重放会把从未执行的写入报成 `ok: true`）：`contract/idempotency_key_rejects_a_different_body`。台账随运行时实例走（`NorthboundContext.Writes`）而不是进程级静态字典：条目里的单调时刻只能与产出它的时钟相减，跨实例相减是负数、`elapsed < window` 恒成立，重投会被当成重放、返回另一台网关的结果，而设备一次都没被写过：`contract/idempotency_ledger_is_per_runtime`。请求体语法错误（截断、多逗号、少引号）返回 `400 request.invalid_json` 而不是冒成 500：`JsonDocument.Parse` 抛的 `JsonException` 不是 `ApiException`，不就地翻译就会被最外层兜底 catch 当成网关故障返回 500、污染告警与错误看板——配置导入早归客户端错误，写接口必须一致：`contract/malformed_write_body_is_a_client_error`。写请求体另外三道「客户端送错东西 = 400」的护栏同样逐条钉住：空请求体 → `request.empty_body`、单点 `value` 解不出（JSON `null`）→ `request.invalid_value`（不把 null 带进执行路径 NRE 成 500）、一次批量超过 100 条 → `request.too_many_writes`（资源护栏，防一个请求塞满整台设备的点表）——三处不同分支分别扰动（去空体守卫 → code 退化成 `request.invalid_json`；去 null 守卫 → `expected <BadRequest>, got <InternalServerError>`；上限放宽到 1000 → `expected <BadRequest>, got <OK>`）：`contract/write_body_guards_are_client_errors` |
| FR-NOR-03 | SSE 实时推送（按订阅表达式） | 已实现 | `contract/stream_filters_by_point_pattern`、`contract/metrics_report_live_sse_connections` 起真实 Kestrel 并持住真流；按 `device/point` / 通配过滤、质量过滤、心跳、50 路并发上限（真开满 50 条流 → 第 51 条必须 429 `request.rate_limited`，全部释放后名额可重新使用——挡住「只增不减」的计数：`contract/sse_refuses_the_connection_past_the_cap`）。分隔符是 `/`：设备与点位 id 都允许含点，用点分隔无法区分「设备名里的点」和「设备/点位边界」（`contract/stream_filters_by_point_pattern` 钉住这条）；未知质量码返回 400 而不是建一条永远空的流。连接数由 `uic_sse_connections` 反映真实值。已知边界：`_lastQuality` 记的是「历史上出现过的质量」，设备下线后不回收；因为只影响「质量是否变化」的判定，而删了又加回来时旧值恰巧就是正确的前值，不构成语义错误 |
| FR-NOR-04 | MQTT 上报（Topic 模板、QoS、保留） | 已实现 | `mqtt/sink_renders_topic_and_injects_schema_version`、`mqtt/publish_qos1_waits_for_puback`、`mqtt/reconnect_republishes_birth_and_state`；设备下线时清 retained `$state` 且重连不再补发：`mqtt/forgets_removed_device_state`；`scripts/mqtt-interop.sh` 用真实 broker 验一遍 |
| FR-NOR-05 | OPC UA 服务端 | 已实现 | 端到端只有一条：`opcua/anonymous_session_read_write_subscribe`——起真实 `GatewayRuntime` + OPC UA 北向端点，用标准 OPC UA 客户端连上匿名会话、浏览/读/写/订阅。它带 `--opcua` 标记，普通全量会 `skip`（绑端口做真实握手，CI 上慢），`--opcua` 下全绿。**地址空间类型定义**：设备节点 `TypeDefinition` 必须是网关自定义的 `DeviceType`（`FolderType` 的子类型，经 `HasSubtype` 链进 `ObjectTypesFolder`，而非裸 `FolderType`）、点位 `TypeDefinition` 逐个必须是 `BaseDataVariableType`——`§3.3`「设备节点带类型定义，点位是 `BaseDataVariableState`」，此前端到端只查 DisplayName/node id、从没读过 `TypeDefinition`（把设备改成裸 `FolderType`、点位改成 `BaseObjectType`、或去掉 `DeviceType` 的 `HasSubtype` 注册，browse 用例全都照常全绿，而客户端按类型反查会扑空）；三组断言各自扰动均 FAIL，见 testing.md。**写路径的可写性闸门**：`UicNodeManager` 按 `point.Writable && _allowWrite` 在 `UserAccessLevel` 上开关 `CurrentWrite`，而 node manager 的 `Write` 只认 `UserAccessLevel & CurrentWrite`、不含就回 `BadNotWritable`——这条属性就是 OPC UA 写路径的安全边界。该端到端用例的配置里放一个 `Writable=false` 的只读点 `ro`，用标准客户端读 `temp` 与 `ro` 的 `UserAccessLevel`，断言可写点含 `CurrentWrite`、只读点不含（此前零断言：把三元表达式写死成恒「读写」写只读点会真的写进去；二值扰动各 FAIL，见 testing.md）。**写计数器的 Prometheus 导出**：该用例在两次写之后渲染真实注册表（`runtime.Metrics.RenderPrometheus()`），断言 `uic_opcua_writes_total`=2、`uic_opcua_write_failures_total`=0 两条 gauge 各以自身计数器的真值出现在抓取输出里——此前用例只断言了 node manager 内部的 `Writes`/`WriteFailures`，没验证它们经 `RegisterGauges` 的 `() => _opcUa?.NodeManager.Writes ?? 0` 接线导出到 `/api/v1/metrics`（看板「有人在写」靠的是导出值）；两条断言各绑独立 gauge 注册分别扰动（writes 硬编码 0 → FAIL `expected <2>, got <0>`；failures 误绑 `Writes` → FAIL `expected <0>, got <2>`），各自独立 FAIL。**安全姿态单独钉住**：`opcua/server_options_are_anonymous_and_none_only` 断言 `FromConfig` 拒绝非 None 策略、拒绝 `allowAnonymousRead=false`、拒绝非 `opc.tcp` 与缺端口的端点，并核对 PKI 目录/命名空间缺省；`opcua/server_endpoint_advertises_only_none_and_anonymous` 断言协议栈配置只声明一条 `SecurityPolicy.None` 与一个匿名令牌（往端点集合里加 Basic256Sha256 会立刻红）。其余 16 条 `opcua/*` 支撑的是服务端选项、编解码与南向客户端（14 条纯函数 + 2 条客户端↔内置服务端回环）（Variant/NodeId/StatusCode/端点策略），**不是**服务端端到端行为，不计入这条的端到端证据 |
| FR-NOR-06 | Outbox 持久补发（至少一次） | 已实现 | `outbox/advances_only_on_success`、`outbox/replays_after_restart`、`outbox/tolerates_a_torn_last_line`、`outbox/a_failed_delivery_does_not_redeliver_earlier_records`（逐条 sink 发到一半失败时，已送达的记录不被整批重发）；`outbox/compaction_does_not_reuse_ids` 钉住「压缩清空数据文件后发号器不得回退」；`mqtt/command_*` 验证重连后的位点 |
| FR-NOR-07 | 北向多目标并行 | 已实现 | 三类北向**并存**，但走不同路径，口径必须写清：「同时」指**一次变化同时供所有已配置目标**，不是多线程并行投递。MQTT 与 journal（历史）走 `Outbox`：`SampleFanout.Publish` 把同一份序列化载荷 `foreach` 进每个目标**各自的**分区（入队串行、分区之间位点独立、失败互不拖住）；OPC UA 服务端与 REST/SSE 直接订阅 `PointCache`，不占 outbox 分区。**扇出本身有断言**：`outbox/one_sample_fans_out_to_every_target`（一份变化样本经真实 `SampleFanout`，目标故意重复一次 `mqtt` → 断言重复目标合并、样本落进每个目标各自的独立分区（`Pending`=2、`Partitions`=2）、冲刷后两个 sink 收到**逐字相同**的载荷；再 `SetTargets` 移除 journal → 新样本只进剩余目标、被移除的目标不再收到、已排队记录不回滚；把 `foreach (var target in targets)` 改成 `targets.Take(1)` → FAIL `expected <2>, got <1>`）。**失败隔离**：`outbox/partitions_are_independent`（一个 sink 抛异常不推进自己的位点、也不阻止另一个 sink 送达，失败如实上报而不是静默）。**如实说明**：`Outbox.FlushAsync` 是逐分区**串行**冲刷（`_flushLock` + `foreach`），慢 sink 会拖慢同一轮里其后分区的投递——换来的是「一个分区永久失败也不会让其他分区被无休止重试拖住」；没有实现多线程并行投递，文档不夸大成「真并行」 |
| FR-NOR-08 | 历史查询（时间范围/降采样/分页） | 已实现 | `GET /api/v1/history` 从 journal NDJSON 两段式扫描：先按字节取「时间 + 设备 + 点位 + 序号」做过滤、去重与选桶，扫描结束后按文件偏移回读胜出行才做完整 JSON 解析。`from`/`to` 时间范围、`interval` 每点位每桶保留最后一条、`limit`+`cursor` 分页；按 `(device, point, collectedAt, seq)` 去重并跳过坏行 —— 键里必须带采集时间：序号是 `PointCache` 的内存计数器（`cache/publish_sequence_is_monotonic` 钉住逐点递增、`cache/remove_device_clears_state` 钉住设备重建后从 1 重来），journal 却跨重启追加，只按序号去重会把重启后的真实样本当重放吞掉（`history/keeps_samples_after_seq_restarts`）。证据 `history/filters_by_time_and_identity`、`history/downsamples_each_point_per_bucket`、`history/downsamples_across_read_buffer_boundary`、`history/dedupes_redelivered_lines`、`history/keeps_samples_after_seq_restarts`、`history/skips_malformed_lines`、`history/handles_lines_across_read_buffer`、`history/falls_back_on_escaped_names`、`history/skips_impossible_calendar_dates`、`contract/history_query_reads_journal`。**性能达标**：本机 100 万行 / 152 MB 单文件，全范围 + `5m` 降采样约 1.0–1.3 s（PRD 目标 < 2 s），单设备 + `1m` 约 0.4 s，最近 30 分钟约 0.3 s；不降采样返回 100 万行约 5–8 s（受输出规模限制）。仍是全文扫描，没有时间索引；再上一个量级应换时序库，接口形状不变。**`interval` 写坏的两种拒绝**：非 duration 格式（`abc`）由端点把 `DurationConverter.Parse` 的 `FormatException` 翻成 400，零时长（`0s`）由 `interval <= TimeSpan.Zero` 守卫拒掉——两条分支此前零断言，删掉任一都会让「参数写错」冒成 500 `internal.error`（零时长还会在降采样里 `ticks / 0` 除零），`contract/history_rejects_invalid_interval` 分别扰动到 `expected <BadRequest>, got <InternalServerError>` 后恢复 PASS |
| FR-NOR-09 | Sparkplug B | 刻意没做（C） | Wave 2；可作为新的 MQTT sink 接入 |
| FR-NOR-10 | 数据契约版本（`schemaVersion`） | 已实现 | 版本在四个位置各自表达，**不逐条复制**：①配置文档顶层 `schemaVersion`（只接受 `1`；`config.import` 见到更小版本自动升级、更大版本直接拒绝：`contract/config_import_migrates_legacy_shape`）；②HTTP 用路径 `/api/v1` 标契约版本，`GET /api/v1/version` 同时给出 `schemaVersion` 与 `apiVersion`（`contract/health_and_version_are_public` 两项都断言）；③MQTT 值载荷注入 `schemaVersion:1`（`mqtt/sink_renders_topic_and_injects_schema_version`），`$state`/`$birth`/`$death` 的遗嘱与下行命令结果自带（`mqtt/command_executes_and_publishes_result`）；④前向兼容：旧网关读到带未知字段的配置不会拒绝启动（`json/unknown_fields_are_tolerated`）。REST/SSE 的 `SampleDto` **不**逐条带 `schemaVersion`：同一份载荷挂在 `/api/v1` 下，版本由路径与 `/version` 表达，逐条复制只会把同一个数字写进每一行；OPC UA 也不额外加字段，版本由 NodeId 命名空间与 UA 类型系统承载；journal 行就是 `SampleDto` 原样（内部兜底 sink，不是北向契约）。破坏性变更的双发过渡期是发布流程约束，不是代码开关 |

## 6. 运维与安全（FR-OPS）

| 编号 | 需求 | 状态 | 证据 / 说明 |
|---|---|---|---|
| FR-OPS-01 | Web 控制台（登录、设备、点位、监视、日志、配置） | 已实现 | 八个页面（Uno WASM）：设备、驱动、点位、监视、日志、审计、配置、账号；登录页 + 强制改密界面，按权限隐藏导航与写操作。**自动化覆盖边界**：`scripts/wasm-smoke.sh` 在 Playwright 里真跑「登录 → 强制改密 → 首屏数据 → 新建设备」，其余七个页面的渲染与「按权限隐藏导航/写操作」**无自动化断言**（只有人工验证）。设备页内置「新建设备」表单（可同时新建通道：tcp 填 host/port，serial 填 port/baud，virtual 无传输参数），提交走「读脱敏配置 → 追加通道/设备 → `config/validate` → `config/apply`」，与配置页同一条版本链，`config/console_draft_builds_a_valid_document` 与 `contract/console_device_creation_flow` 覆盖拼装与端到端提交。表单只建**首个**点位，继续加点位仍走 CSV 导入或配置页 |
| FR-OPS-02 | 认证（本地账号 + 会话 Token，首次强制改密） | 已实现 | 账号存 `data/security/users.json`（PBKDF2-SHA256、210k 迭代、每账号随机盐、原子替换写盘，无明文）；首次启动生成随机 `admin` 口令到 `data/security/initial-admin-password.txt`，改密前除 `auth/me`、`auth/password`、`auth/logout` 外全部 403 `auth.password_change_required`，改密成功后删除该文件。会话 Token 内存保存 12 小时，进程重启即失效；登录失败 5 次/分钟/IP 锁定 60 秒，锁定窗口按单调时钟计时，系统校时跳变既不能提前解锁也不能把账号锁死。静态 `northbound.rest.token` 保留为全权限 API Token（审计记 `api-token`）。证据逐条点名：`auth/bootstrap_creates_admin_once`、`auth/passwords_are_salted_and_never_stored`、`auth/weak_password_is_rejected`、`auth/password_change_clears_must_change`、`auth/session_expires_after_12h`、`auth/lockout_after_five_failures`、`auth/lockout_survives_a_clock_jump`、`auth/disabled_user_loses_sessions`、`contract/auth_login_forces_password_change`、`contract/auth_login_is_rate_limited`、`contract/auth_logout_revokes_session`、`contract/reset_password_without_password_generates_and_revokes`（重置不带口令：服务端生成一次性临时口令并只在此次响应返回、账号标记为必须改密、该用户旧会话立即作废——`temporaryPassword` 置空 / 删 `RevokeUser` / `mustChange:false` 三处分别 FAIL`）`、`contract/role_change_revokes_existing_sessions`（改角色立即吊销该用户旧会话——删掉 `user.Role != before.Role` 分支 → `expected <Unauthorized>, got <OK>`）；缺用户名 / 缺口令 → 400 `auth.missing_credentials` 而非 401 `auth.invalid_credentials`（缺字段是请求不成立，在 `CheckPassword` 之前挡下、不记失败登录、不占锁定计数）：`contract/auth_login_missing_credentials_is_a_client_error`，两字段各一条分别抓「只校验一个字段」的收窄——只查用户名 → 空口令漏过去变 401（`expected <BadRequest>, got <Unauthorized>`），只查口令则相反 |
| FR-OPS-03 | RBAC（页面级 + 操作级，≥3 角色） | 已实现 | 四个内置角色 `admin` / `operator` / `viewer` / `auditor`，九项权限（`system.read`、`system.control`、`device.control`、`point.write`、`config.read`、`config.write`、`config.rollback`、`audit.read`、`user.manage`）。**操作级**（服务端强制、有自动化断言）：每个端点 `.RequirePermission(...)` + 中间件默认拒绝（漏标即 403），命令按 action 二次查表——角色矩阵本身由 `auth/role_matrix` 逐项断言（未知角色不继承任何权限），端点裁决由 `contract/auth_roles_are_enforced`（viewer 写点位/重启驱动被 403 并记 `auth.forbidden`）与 `contract/auth_users_require_manage` 钉住。**页面级**（按权限隐藏导航与写操作）在 WASM 前端 `src/Uic.Ui/MainPage.xaml.cs` 的 `ApplyPermissions` 里实现：`PermissionFor` 把 `users`/`audit`/`config` 分别映射到 `user.manage`/`audit.read`/`config.read`，其余页面要求 `system.read`；前端只照抄 `/auth/me` 返回的有效权限集合，不自行推断角色，隐藏按钮从不作为授权边界（真正的边界在服务端）。这一段**没有自动化断言**：UI 工程只面向 `net10.0-browserwasm`，测试工程无法引用；`scripts/wasm-smoke.cjs` 仅以 admin 登录，未按角色验证导航可见性 |
| FR-OPS-04 | 审计日志（可查询、可导出） | 已实现 | 追加写 NDJSON（`storage.audit`，默认 `data/audit/audit-yyyyMMdd-HHmmss-fff.ndjson`），按天 + 按大小切分（跨 UTC 日界换新文件由 `audit/new_file_at_utc_midnight` 钉住；为让日界可被拨动，`AuditLog` 接受注入的 `TimeProvider`，且切分按条目自身的 `At` 判定，避免「文件按新一天命名、条目却记旧一天」），按份数保留，逐条 `Flush(flushToDisk: true)`；重启后从文件末尾恢复序号，`seq` 单调。记录 `config.apply` / `config.rollback` / `config.import` / `config.points_import` / `config.template_instantiate` / `config.export`（仅 `redact=false`；脱敏导出不写）/ `point.write`（逐条，含旧值与新值）/ REST 与 MQTT 命令 / `auth.failed`（按来源 IP 30 秒去重）/ `audit.export`。其中「哪些动作会留痕、留痕时带什么」逐条点名：`config.export` 只记未脱敏的那次、`target` 是 `config`（`contract/config_export_import_round_trip`）；`config.import` 恰好一条（同上）；`config.points_import` 的 `target` 是设备 id、`detail.total` 是导入后的点表条数，预览与坏行不留痕（`contract/points_csv_import_previews_and_applies`）；`config.template_instantiate` 的 `detail.template` 是模板 id、`detail.devices` 是它建出的每个设备，预览与 422 拒绝都不留痕（`contract/template_instantiates_and_applies_devices`）；`auth.failed` 按 IP 去重且不落凭据（`contract/audit_denies_are_recorded`）；`auth.forbidden` 按「账号+路径」30 秒去重（`contract/forbidden_audit_dedupes_by_actor_and_path`：删掉去重会留 3 条刷满磁盘、key 只按账号会把换路径的拒绝吞成 1 条，两方向各 FAIL）、detail 的 `role`/`permission` 由 `contract/forbidden_audit_record_carries_role_and_permission` 钉住；`config.apply` / `point.write` 的落盘与查询（`contract/audit_records_write_and_config`）。`config.rollback` 的 detail 三字段（`requested`/`durationMs`/`restartedDevices`）此前只在 `audit/survives_restart` 里作为 action 字符串出现、没断言带这三项，现由 `contract/rollback_audit_carries_requested_duration_restarted` 钉住（同 FR-CFG-10）。`GET /api/v1/audit` 按时间、动作、身份、结果、目标过滤并分页（最新在前），`GET /api/v1/audit/export` 导出同条件的 NDJSON 附件。**`result` 与 `target` 两个查询过滤维度此前零 HTTP 断言**（既有用例只用过 `action`、偶尔一个 `actor`）：`AuditLog.Matches` 里各是一行独立的 `OrdinalIgnoreCase` 比较，删掉会静默返回全部记录、响应仍 200——「只看被拒/失败」与「只看某台设备某点位」两个合规视角就失效了。`contract/audit_query_filters_by_result_and_target` 一次批量写播种两条可区分记录（`temp`=ok/`v1/temp`、只读 `ro`=failed/`v1/ro`），`?action=point.write&result=failed` 只应剩 ro、`?action=point.write&target=v1/temp` 只应剩 temp；两条查询各只带一个过滤参数、互不牵连，删 result 过滤 → 第一条变 2 条 `got 2: v1/temp=ok, v1/ro=failed`、删 target 过滤 → 第二条同样变 2 条，分别扰动分别 FAIL。**时间窗 `from`/`to` 此前也零断言**（全测试套件从不传这两参）：§审计 :789 明写它们划定查询区间，`AuditLog.Matches` 用 `entry.At < query.From || entry.At > query.To` 一行落实。`contract/audit_query_filters_by_time_window` 写一条真实 `point.write` 留痕后用三个窗口钉住——覆盖现在的窗口返回这一条、`to` 早于写入的过去窗口为空、`from` 晚于写入的未来窗口为空；三条分别扰动：上界永假 → 过去窗口 `got 1`、下界永假 → 未来窗口 `got 1`、整行恒 false（过度过滤）→ 覆盖窗口 `got 0`。**`actor` 过滤此前也零有效断言**：唯一发过 `actor=` 的 `contract/forbidden_audit_dedupes_by_actor_and_path` 只播种 `viewer4` 一个账号，删掉 `Matches` 的 actor 行它照样返回 2 条（库里本来就只有 `viewer4`）。`contract/audit_query_filters_by_actor` 用两个不同执行者——静态 API Token（`api-token`）与真实 operator 账号（`SignInAsAsync` 建号，operator 含 `point.write`）——各写一次同一 `temp` 点位，`?action=point.write&actor=<operator-id>` 只应剩 operator 那一条（既证明排除了 `api-token`、也证明包含了自己）；删掉 actor 过滤 → 变成 2 条 `got 2: operator-audit, api-token`。写失败只告警 + `uic_audit_write_failures`，不阻断业务（`Write` 仍返回条目、不抛异常，失败只累计到 `WriteFailures`；`audit/failed_writes_degrade_instead_of_throwing` 把目录指向一个普通文件制造真实的 `CreateDirectory` 失败来钉住这一点）；指标导出这一端到端链路由 `contract/audit_write_failures_metric_reports_degradation` 钉住——审计目录指向普通文件后走一次 REST 写入（仍 200），`/api/v1/metrics` 的 `uic_audit_write_failures` 必须 `>= 1`（此前只断言了 `AuditLog.WriteFailures` 数据源，把 gauge 写死成 0 看板仍显示健康）。证据逐条点名：`audit/entries_are_queryable`、`audit/paging_walks_newest_first`、`audit/file_date_skips_unrelated_archives`、`audit/rotates_and_prunes`、`audit/new_file_at_utc_midnight`、`audit/survives_restart`、`audit/corrupt_tail_is_ignored`、`audit/failed_writes_degrade_instead_of_throwing`、`audit/disabled_writes_nothing`、`contract/audit_records_write_and_config`、`contract/audit_export_is_ndjson`、`contract/audit_denies_are_recorded`、**登录成功也留痕**（此前只有失败登录被审计断言过，成功分支零断言：删掉端点里那行 `ctx.Audit?.Write("auth.login","ok",…)`，登录照样返回 token、`audit_denies_are_recorded` 照样绿；`contract/login_audit_event_records_who_logged_in` 造一次真实 operator 成功登录后查 `?action=auth.login&result=ok&actor=<账号id>` 只应剩一条，删掉那行 → 查询 0 条）、**账号变更留痕**（`user.create` / `user.update` / `user.reset_password` / `user.delete` 此前零断言，`contract/auth_users_require_manage` 只测操作成功与副作用、从不查审计；删掉任一条 `WriteAudit(ctx, http, "user.*", …)`，操作照样成功而审计静默消失。`contract/account_changes_are_audited` 用真实管理员账号对被操作账号依次建号/改名/重置口令/删号，四条断言各查一条 `action+target` 恰好一行且 actor 是真实账号 id，逐条扰动分别 FAIL——四条 `WriteAudit` 各删一条对应查询 `got 0`；改名的 before/after 明细还对调显示名验证 `expected <"Target One">, got <"Renamed Target">`）、**改密成功留痕**（§审计 :835 把 `auth.login`/`auth.logout`/`auth.password_changed` 三者并列点名，唯独 `auth.password_changed` 零断言：改密成功路径无错误码无异常，删掉 `WriteAudit(ctx, http, "auth.password_changed", "ok")` 端点照样 200、会话照常吊销、初始口令文件照常删除。`contract/password_change_audit_event_records_who_changed_it` 用真实 operator 账号再改一次口令后查 `?action=auth.password_changed`（宽窗），最新一条 actor 是改密者、result=ok；删那行 → `got 0`，actor 写成 `anonymous` → `expected <"passworduser">, got <"anonymous">`） |
| FR-OPS-05 | 指标（Prometheus 文本格式） | 已实现 | `GET /api/v1/metrics`，`text/plain; version=0.0.4`；设备状态、样本发布、Outbox 积压（`uic_outbox_pending`）、看门狗、OPC UA、资源水位都有序列；`/api/v1/health` 汇总。端点本身由 `contract/metrics_export_runtime_series` 钉住：HELP/TYPE 元数据、`uic_devices_total` / `uic_devices_collecting` 反映真实运行态（不是写死的 0）、无 sink 时 `uic_outbox_pending` 仍导出 0 而不是缺失、每个值都能按 Prometheus 浮点解析（本地化小数逗号会被抓到）；`uic_outbox_pending` 在**真有积压**时反映非零值（`contract/outbox_pending_gauge_reflects_a_real_backlog`：开 journal + flush 间隔 1h 造一段只入队不投递的积压，轮询到 `>= 1`；把它写死成 `() => 0` 则 FAIL——「永远是 0」恰好能通过「无 sink 时导出 0」那条断言，而运营看到队列为空就不会去查 broker/磁盘）；`contract/metrics_report_live_sse_connections` 覆盖 `uic_sse_connections`；`uic_watchdog_stale_total` 的去重与复报由 `fault/collection_stall_is_reported` 断言；`uic_outbox_enqueue_errors_total` 由 `fault/outbox_permission_error_is_counted` 断言（只捕获 `IOException` 会漏掉权限错误，计数器一直是 0）；`uic_device_state_changes_total` 由 `fault/state_changes_are_counted_only_on_transitions` 断言（首次观测只建基线不计数、同状态重复观测不加、collecting↔degraded↔faulted 每次迁移各加一）；`uic_resource_pressure_total` 由 `contract/resource_pressure_degrades_health` 断言（磁盘水位降级后计数器按 `kind="disk"` 记一次——gauge 恢复时会归零，只有计数器留得下事故痕迹）；`uic_disk_free_bytes` 导出的是真实剩余空间——它与 `/health` 的 `freeBytes` 读同一个 `ResourceMonitor` 字段，抓取端只看得到这条序列，它若退化成 -1（未知）或 0（写死），看板上的磁盘余量就永远是错的（把 gauge 写死成 `() => 0` → FAIL `health=36756090880, gauge=0`）；`uic_samples_published_total`（按 `device`/`quality` 分组的样本发布计数器）此前**只在 `SampleFanout` 里自增、零导出断言**——文档（architecture.md :208、本行）都把「样本发布」列为一条序列，但序列缺失、`device`/`quality` 标签写错、或计数不走时，看板上的「每秒样本数 / 坏质量占比」要么是空的、要么是错的，而采集照常跑，没人会发现监控塌了。注意 `SampleFanout.Publish` 在**没有 sink 时直接 return**（那是「样本没发出去」的正确语义），所以 `contract/metrics_export_runtime_series` 用的无 sink 最小配置里这条序列根本不出现——`contract/samples_published_counter_is_exported` 因此开 journal 让它成为一个真实 sink 来钉住：三条断言各自扰动（device 标签写死 → FAIL `is exported per device`；自增量 1→0 → FAIL `reflects published samples (got 0)`；quality 标签写死 → FAIL `expected <"good">, got <"bad">`）。**`uic_sample_encode_errors_total` 已补断言**：此前如实记为「无断言」，理由是「只有 `SampleDto` 序列化抛异常时自增，那属于编码缺陷」——但这个判断错了：float32 寄存器里的 `0x7FC00000` 是 NaN、`0x7F800000` 是 +Inf，很多设备用它们表示「读数无效 / 溢出」，经解码就是 `double.NaN`/`double.PositiveInfinity` 流到 `SampleFanout.Publish`；JSON 没有 NaN/Inf 字面量（本仓也没开启 `AllowNamedFloatingPointLiterals`），序列化必抛——这不是编码缺陷，是现场真会发生的一类样本。`fault/sample_encode_error_is_counted_and_dropped` 钉住：NaN 样本让计数器 +1、且**不进 Outbox**（不把解析不了的坏载荷塞进队列），随后正常样本照常入队且计数不再增长（证明计数只落失败路径）；非空验证把计数器名字改掉 → `expected <1>, got <0>`。**其余两条已补断言**：`uic_opcua_start_failures_total` 由 `contract/opcua_restart_failure_is_counted`（热更新把端点指到已占用端口：apply 仍成功、设备照常采集，但计数 +1 且服务端确实没起来）；`uic_opcua_writes_total` / `uic_opcua_write_failures_total` 此前**只有 node manager 内部的自增点、没断言导出到 `/api/v1/metrics`**——`opcua/anonymous_session_read_write_subscribe` 在两次写之后既断言服务端内部计数（`Writes`=2/`WriteFailures`=0）、又渲染真实注册表断言这两条 gauge 各以自身真值出现在抓取输出里（看板「有人在写」靠的是导出值，不是内部计数）。RegisterGauges 里 `() => _opcUa?.NodeManager.Writes ?? 0` 的接线写错（系列名打错、绑到别的字段、硬编码、或整个没注册）会让抓取端拿旧名而用例全绿；两条断言各绑独立 gauge 注册分别扰动（writes 硬编码成 0 → `expected <2>, got <0>`；failures 误绑 `Writes` → `expected <0>, got <2>`），各自独立 FAIL |
| FR-OPS-06 | 健康检查三级（live/ready/business） | 已实现 | `/healthz`、`/readyz`、`/api/v1/health`。business 级（`status` 降级 + `problems` 标 `$resources` + journal 停投 + 阈值撤回后自动恢复）由 `contract/resource_pressure_degrades_health` 钉住；`contract/health_reports_drops_in_the_last_hour` 验业务指标的口径（`outbox.droppedLastHour` 是单调时钟的一小时滑动窗口，不是只增不减的累计值）；`contract/health_and_version_are_public` 验存活/就绪不需鉴权；**设备状态分桶 `devices.collecting/degraded/faulted`** 此前零断言（各项 Summed 只断言了 `status`/`resources`/`outbox`/`problems`），`contract/health_state_buckets_split_by_runtime_state` 用三台虚拟设备造出三种共存运行态（正常→collecting；`fault=bad`+`failureThreshold=1000`→degraded；`fault=bad`+`failureThreshold=1`→faulted），四条断言对应 `Scheduler.Health` 四处独立汇总表达式，逐条扰动：total 写死 2 → `expected <3>, got <2>`、collecting 谓词改 Connecting → `expected <1>, got <0>`、degraded 谓词改 Connecting → `expected <1>, got <0>`、faulted 谓词改 Connecting → `expected <1>, got <0>`；**点位质量两向分桶 `points.good/bad`**（6 态收口后 `stale` 桶已退役）此前同样零断言（既有用例只看设备分桶），`contract/health_points_split_good_bad` 用三种**真实数据源**各造一台单点设备——虚拟正常读回→good、`fault=bad` 虚拟设备→bad、订阅成功但从未收到报文的 MQTT 南向设备→bad（6 态无独立 `stale`），断言 `points.good=1`、`points.bad=2`，并显式断言 `stale` 键不再出现；**顶层 `status` 的「故障优先」**（`faulted > 0 ? "faulted" : degraded > 0 ? "degraded" : "ok"`，§健康 :256-259 明写「资源告急不会把已经 faulted 的设备状态掩盖成 degraded——故障优先」）此前零断言：既有用例只测过「纯资源告急 → degraded」（无 faulted 设备参与）与「健康 → ok」，分桶用例只看 devices 四个桶、从不看顶层 status。`contract/health_faulted_outranks_degraded` 造一台稳定 degraded（`fault=bad`+`failureThreshold=1000`）+ 一台稳定 faulted（`fault=bad`+`failureThreshold=1`，`RecoverInterval` 取 30s 让它停在故障态）同时到场，断言 faulted 计数 >= 1 的同一采样里 degraded 也 >= 1（排除「只有 faulted」的平凡情形）且顶层 status=faulted；把三元对调（degraded 优先）→ 该采样 status 变 degraded，`expected <"faulted">, got <"degraded">` |
| FR-OPS-07 | 诊断包（脱敏配置 + 日志 + 指标 + 版本） | 已实现 | `GET /api/v1/diagnostics/bundle` 与命令 `diag.bundle` 共用 `DiagnosticsBundle.Build`（一份实现，避免网页下载的包与远程命令生成的包内容不一致）。**包内六部分逐项有断言**：`contract/diagnostics_bundle_carries_the_four_parts`——manifest 带 `gateway`/`apiVersion`/`site`（排障第一问「跑的是哪个版本」）、`config.redacted.json` 里凭据是 `***` 且不含明文 token（投屏/贴工单场景）、`metrics.txt` 是真 Prometheus 序列（含 `# TYPE` 与 `uic_devices_total` 数据行，不是空壳）、`logs/uic.log` 不含明文 token、`health.json` 带聚合 `status`、`devices.json` 是非空数组。命令通道白名单另由 `mqtt/command_diag_bundle_is_whitelisted` 覆盖。**命令的「落盘到 `{dataDir}/diagnostics/` 并返回可打开路径」**此前零断言（MQTT 那条用 stub control 只回 `ok=true`+假路径，GET 那条拿字节流，都不经 `GenerateDiagnosticsAsync` 的落盘分支）：`contract/diag_bundle_command_writes_a_real_zip_under_data_dir` 打真实命令、从 `detail` 取回路径，断言文件存在、落在 `dataDir/diagnostics` 下、是含 `manifest.json`/`metrics.txt` 的有效 zip；三条各自扰动（写 `path+".missing"` / 写临时目录 / 落空 zip）分别 FAIL。**日志查询端点 `GET /api/v1/logs` 的 `level`/`device`/`limit` 过滤**（§诊断 :993）此前端点零 HTTP 覆盖、provider 级用例也从未测过 `level`；`contract/logs_endpoint_filters_by_level_and_device` 播种两台设备经真实 HTTP 查询，六条断言对应六处独立分支（设备过滤删掉 → `<2>, got <4>`；迭代改最旧在前 → 首条变 `alpha-info`；DTO 的 `level` 错取 category → `expected <"Warning">, got <"uic.test">`；`level` 最低级别过滤删掉 → `<1>, got <2>`；`level` 改精确匹配 → `<2>, got <1>`；`limit` 被忽略 → `<1>, got <2>`），六处分别扰动 |
| FR-OPS-08 | 远程命令白名单 | 已实现 | `contract/auth_roles_are_enforced`（viewer 调 `driver.restart` 被 403，路由只要求登录、动作在处理器里查表）、`mqtt/command_unknown_action_returns_error`、`mqtt/command_privileged_action_is_forbidden`、`mqtt/command_destructive_drop_is_forbidden`、`mqtt/command_diag_bundle_is_whitelisted`、`mqtt/command_outbox_flush_forwards_sink`、`mqtt/command_log_level_is_whitelisted`（放行的五个动作里 `log.level` 此前端到端零断言——stub 的 `SetLogLevel` 甚至直接抛「not used by this test」；这条钉住 level 参数逐字透传控制面、且它仍被放行而不是被挡成 `command.forbidden`：有人误给它加一道提权守卫，远程改日志级别就会悄悄失效、运维只能去现场，用例会立刻发现。非空验证逐条做：把 `log.level` 加 `Require` 守卫 → FAIL `expected <True>, got <False>`；注释掉 `control.SetLogLevel` → FAIL `expected <"Debug">, got <null>`；detail 去掉 level → FAIL `'Debug' not found in <log level set>`）、`mqtt/command_selftest_reports_the_result`（`device.selftest` 此前只当去重用例的 filler、`SelfTestAsync` 的返回值从不被断言；这条钉住 `ok = SelfTestAsync(device)` 的真语义：true → `ok:true`/detail `passed`、false → `ok:false`/detail `failed`，失败不得被写成成功。四条断言逐条扰动：把 stub 的 true/false 反过来 → FAIL `expected <True>, got <False>`；把 `device` 写死成 `"x"` → FAIL `expected <"d1">, got <"x">`；忽略返回值强制 `ok=true` → FAIL `expected <False>, got <True>`；失败 detail 换成不含 failed 的文本 → FAIL `'failed' not found`）；`outbox.flush` 指定不存在的 sink 返回 404 而不是 200（`contract/outbox_flush_unknown_sink_is_an_error`：命令一节明确「指定不存在的 sink 返回错误而不是静默成功——操作员据此判断积压是否真的清空了」，但既有 outbox.flush 用例只传合法 sink `mqtt`、从不传未知 sink；`Outbox.FlushAsync` 对未注册的 sink 抛 `KeyNotFoundException`、REST 中间件兜底成 404，把该 throw 改成静默返回会让命令回 200 `outbox flushed for 'ghsot'`、运维以为积压清了实际一条都没推；两条断言分别扰动——删 throw → `expected <NotFound>, got <OK>`、消息去掉 sink 名 → 消息断言 FAIL）；**`outbox.drop` 带 `confirm:true` 返回 200 + `ok:false` + 「not implemented」而不是静默成功**（`contract/outbox_drop_reports_not_implemented_instead_of_silent_success`：命令一节明写「本版本明确返回未实现」，但 `command_requires_confirm_for_destructive_actions` 只覆盖 `confirm:false` 被 400 拦下那一半，`confirm:true` 走到 `return new CommandResponseDto(action, false, ...)` 这条路此前零断言；把 `ok` 改 `true` 或 detail 换成成功口吻，运维清积压时会看到「成功」以为数据已丢、停止排查——与 outbox.flush 未知 sink 同一类假成功。三条断言各自扰动：`ok` 改 `true` → FAIL `expected <False>, got <True>`；detail 换成 `outbox dropped` → FAIL `'not implemented' not found`；改成抛 400 → FAIL `expected <OK>, got <BadRequest>`）；REST/MQTT 共用 `CommandExecutor`，动作表与权限映射只有一份 |
| FR-OPS-09 | 凭据加密存储 | 已实现 | 凭据字段（`northbound.rest.token` / `northbound.mqtt.password` / `northbound.rest.tls.certificatePassword`）只接受引用：`${env:NAME}`、`${file:PATH}`、`enc:v1:...`（AES-256-GCM，密钥来自 `UIC_SECRET_KEY` / `UIC_SECRET_KEY_FILE`）。明文在 `uic check`、启动、`config/validate`、`config/apply` 四处被拒并指出字段路径；落盘版本、diff、导出、诊断包与 `GET /api/v1/config` 只有引用或 `***`。`uic secret keygen` 与 `uic secret seal` 提供密钥与密封；证据逐条点名：`secret/describe_never_prints_the_secret`、`secret/empty_secret_is_allowed`、`secret/env_reference_is_resolved`、`secret/file_reference_trims_line_ending`、`secret/missing_env_fails_loudly`、`secret/plaintext_is_rejected`、`secret/sealed_round_trip`、`secret/tampered_sealed_value_is_rejected`、`secret/unknown_scheme_is_rejected`、`contract/plaintext_credentials_are_rejected` 覆盖解析失败硬失败、篡改拒绝与明文拒绝；`contract/every_credential_field_is_redacted` 断言三个凭据字段在 `GET /api/v1/config` 里**全部**变成 `***`（读侧脱敏与写侧还原共用同一份清单，`certificatePassword` 曾两侧同时漏掉） |
| FR-OPS-10 | TLS（API 与北向） | 已实现 | REST：`northbound.rest.tls` 打开后 Kestrel 按 HTTPS 监听，证书支持 PFX（`certificateFile` + `certificatePassword`）与 PEM（`certificateFile` + `keyFile`），口令仍是凭据引用；装载失败按配置非法退出（码 2）。MQTT：`northbound.mqtt.tls` 用 `SslStream` 包裹连接，校验服务端证书链与主机名，自签 Broker 通过 `caFile` 走 `CustomRootTrust`，`insecureSkipVerify` 只能联调且启动告警。REST 的证书/监听变更需重启（热更新只告警），MQTT 的 TLS/CA 变更在 `config/apply` 重建客户端后生效。证据逐条点名：`tls/certificate_password_must_be_a_reference`、`tls/rest_certificate_is_required_and_readable`、`tls/mqtt_ca_file_without_pem_is_rejected`（`ImportFromPemFile` 对非 PEM 内容静默返回 0 张证书，等于退回系统信任库）、`tls/mqtt_insecure_skip_verify_requires_enabled`、`contract/tls_rest_serves_https`、`mqtt/tls_publishes_over_custom_ca`、`mqtt/tls_rejects_untrusted_broker`、`mqtt/tls_rejects_hostname_mismatch`（**主机名这半此前零断言**：既有两条只测「链不可信」，把自定义根重建链后的 `errors &= ~RemoteCertificateChainErrors` 改成 `errors = None`，主机名不符也能连上、加密只剩防窃听不防冒充；新用例用 SAN 只含 `broker.local` 的证书当信任根、连 `127.0.0.1`，链可信但主机名不符必须握手失败，扰动该行即 FAIL） |
| FR-OPS-11 | 日志（结构化、分级、轮转） | 已实现 | 控制台 + 内存环形缓冲 + 可选 JSON 行文件日志：字段 `ts/level/category/msg/device/exception`，按 `logging.file.maxBytes` 轮转、保留 `retain` 份；支持热更新开关：`logs/json_line_fields_are_complete`、`logs/file_rotates_without_losing_lines`、`logs/retention_prunes_old_archives`、`logs/reconfigure_stops_writing` |

## 7. 驱动开发与测试（FR-SDK）

| 编号 | 需求 | 状态 | 证据 / 说明 |
|---|---|---|---|
| FR-SDK-01 | 驱动三层：Codec / Transport / Driver | 已实现 | 项目切分即边界：`Uic.Codec.Modbus` / `Uic.Codec.S7` / `Uic.Codec.Bacnet` 只做纯编解码，`Uic.Transport` 只管字节流，`Uic.Driver.*` 组装。边界由 `sdk/codec_assemblies_do_not_reference_io_layers` 读程序集引用表钉住：三个 codec 的实际引用里不得出现 `Uic.Transport`/`Uic.Engine`/`Uic.Runtime`/`System.Net` 等 I/O 层，同时必须依赖 `Uic.Domain` 作为反向对照。注意口径是「实际引用」——csproj 里加一条没人用的 `ProjectReference` 编译器不会写进元数据，所以这条用例挡的是「codec 真的开始自己开连接」 |
| FR-SDK-02 | 能力与地址类型声明 | 1c 移除 | 自建 Snet 体系后 `IDriver.Meta`（`DriverMeta.Capabilities`/`ConfigFields`/`PointFields`）随旧抽象删除，驱动只剩 Snet `IDaq`（`Create` + `Protocols`）。原 `contract/drivers_expose_capability_states`（含逐项 `configFields` 的 `key`/`label`/`type`/`required`/`default`/`scope`、`enum` 与「没声明即整体省略」等断言）已下线，`GET /api/v1/drivers` 改为只列注册协议；地址类型改由配置文本 `addressName` + 驱动解析体现，不再由驱动声明。注册流程仍由 `sdk/register_accepts_matching_version` 覆盖 |
| FR-SDK-03 | 驱动注册表语义 | 已实现 | `DaqRegistry.Register` 拒绝重复协议名：重复 `Protocol` 抛 `InvalidOperationException`、错误消息点名冲突协议，且**不覆盖**既有条目（`ReferenceEquals` 钉住「拒绝时不破坏既有条目」，防止「先写表再抛」留下半残状态，取回后注册的会让该断言 FAIL）。驱动工厂 `IDaqFactory` 按 `Protocol` 注册/取回、协议名原样透出：`sdk/register_rejects_duplicate_id`、`sdk/register_accepts_matching_version`。1c 删除了旧 `IDriver` 契约的 `DriverMeta.SdkVersion` 版本校验，驱动只剩 Snet `IDaqFactory.Create(device, channel)` 造会话；协议引用校验见 `sdk/check_references_flags_unregistered_protocol`、`sdk/check_command_rejects_unregistered_protocol` |
| FR-SDK-04 | 虚拟设备（按协议实现从站） | 已实现 | `Uic.Host/Simulator.cs` 起 Modbus TCP、S7、BACnet/IP、MC 3E 与 FINS（TCP+UDP 同端口）从站。BACnet 从站模型支持数组元素、写优先级、RPM、分段注入与 COV 初始/主动通知；端到端用例由真实主站与 UDP 从站完成。证据：`bacnet/probe_gets_i_am`、`bacnet/read_array_element`、`bacnet/write_array_element_and_priority`、`bacnet/rpm_reads_multiple_properties_in_one_request`、`bacnet/segmented_response_reassembles`、`bacnet/cov_subscription_delivers_initial_and_update`、`bacnet/sim_mode_demo_config_reads_every_point`；FINS 从站由 `fins/slave_round_trips_word_read_write`、`fins/slave_round_trips_bit_read_write`、`fins/slave_tcp_handles_partial_reads`、`fins/sim_mode_demo_config_reads_tcp_and_udp_points` 覆盖；BACnet 组共 70 条、FINS 组共 36 条，分布见 [testing.md](testing.md) |
| FR-SDK-05 | 故障注入（丢包/延迟/错帧/异常码/连接重置） | 已实现 | `Uic.Driver.Virtual`（Snet `VirtualDaq`）的故障注入由下列用例逐条钉住：`virtualdaq/fault_timeout_at_nth_read`（超时按 `faultAt` 注入一次）、`virtualdaq/fault_disconnect_is_persistent`（持续断连）、`virtualdaq/fault_address_marks_data_type_error`（地址错落 `DataTypeError`）、`virtualdaq/fault_bad_marks_point_exception`（坏值点级 `Exception` + 注入原因）；真实链路上的超时见 `loopback/probe_times_out`、`loopback/silent_slave_times_out` |
| FR-SDK-06 | 金报文测试套件 | 已实现 | `testdata/golden/*.json` 23 份，23 条用例逐字节比对（TCP/RTU/ASCII）：`golden/read_coils_10`、`golden/read_discrete_inputs_3`、`golden/read_holding_2_regs`、`golden/read_holding_uint32`、`golden/read_holding_with_gap`、`golden/read_input_int16_negative`、`golden/read_holding_float32_abcd`、`golden/read_holding_float32_cdab`、`golden/read_holding_float32_array`、`golden/read_holding_float32_array_cdab`、`golden/read_holding_uint16_array`、`golden/write_single_coil_on`、`golden/write_single_register`、`golden/write_multiple_regs_float32`、`golden/write_multiple_regs_uint16_array`、`golden/read_exception_illegal_address`、`golden/write_exception_illegal_value`、`golden/rtu_read_holding_2_regs`、`golden/ascii_read_holding_2_regs`、`golden/file_record_read_2_regs`、`golden/rtu_file_record_read_2_regs`、`golden/ascii_file_record_read_2_regs`、`golden/file_record_write_2_regs`。含 4 份数组帧（读、写、逐元素字节序）与 4 份文件记录帧（FC20 的 TCP/RTU/ASCII 与 FC21 的 TCP；覆盖「记录长度是寄存器数、响应数据长度是字节数」这对容易看混的字段） |
| FR-SDK-07 | 一致性测试套件（连接/超时/重连/并发/取消） | 已实现 | T1–T18 全部有对应用例，映射表见 [testing.md](testing.md)；注册期契约另有 5 条用例：`sdk/register_accepts_matching_version`、`sdk/register_rejects_duplicate_id`、`sdk/check_references_flags_unregistered_protocol`、`sdk/check_command_rejects_unregistered_protocol`、`sdk/codec_assemblies_do_not_reference_io_layers`。1c 删除了旧 `DriverMeta.SdkVersion` 版本校验与能力/配置字段声明，注册只按 `Protocol` 去重、由 `IDaqFactory.Create(device, channel)` 造会话 |
| FR-SDK-08 | 进程外驱动（gRPC） | 刻意没做（C） | Wave 3；需要先有稳定的 IPC 契约与进程生命周期管理 |

## 8. 非功能需求（NFR）

只列与首版代码直接相关的项；「未测量」不等于「不满足」，但也不能算通过。

| 类别 | 目标 | 状态 | 说明 |
|---|---|---|---|
| 容量 | 200 设备 / 10,000 点 | 已实现 | `scripts/capacity-bench.sh` 起真宿主：200 设备 × 50 点（周期 1s）全部转 `good` 用时 1.5 s，200/200 collecting，稳态读 ~203 次/s（≈ 10,160 点/s），CPU ≈ 1 核，RSS ≈ 261 MB。数字来自虚拟设备（无链路 I/O、sink 默认关闭），现场需按实际链路重跑 |
| 采集周期下限 | 100 ms | 已实现 | 点位 `interval` 只接受 `0`（继承）或 `100ms..24h`，低于 100 ms 直接拒绝；设备级 `interval` 下限仍是 10 ms（命令行/自测需要更快轮询），见 `config/rejects_twenty_invalid_shapes`、`csv/imports_point_interval` |
| 写命令 P95 ≤ 300 ms | 读满载下 | 已实现 | 同一负载下按 5 次/秒发 100 次单点写：P50 2.1 / P95 5.8 / P99 12.1 ms；`--confirm`（写后回读）P95 2.4 ms。写优先由 `ChannelGate` 保证，见 `scripts/capacity-bench.sh`（REST 写配额 10 次/秒的上限另计） |
| 配置应用 ≤ 2 s | 改 1 台设备 | 已实现 | `contract/template_instantiates_and_applies_devices` 每次 apply 约 100–300 ms（含真实 Kestrel） |
| 配置回滚 ≤ 30 s | 全量 | 已实现 | `config/rollback_adds_a_version` 亚秒级 |
| 断网补发 24h 无空洞 | — | 已实现（机制） | `outbox/replays_after_restart` 验证位点与重放；24h 时长需要浸泡测试 |
| 配置回滚成功率 100% | 注入 20 类非法配置 | 已实现 | `config/rejects_twenty_invalid_shapes` 逐条注入 29 类非法配置（含通道/设备/点位三类重复 id、非 None 的 OPC UA 策略、`allowAnonymousRead=false`）并断言拒绝理由的字段路径；`config/rejects_invalid_documents` 验证一次报全所有问题、提交路径同样拦截 |
| 单设备故障隔离 | 不影响其他设备 | 已实现 | 每设备 actor + 通道闸门；`outbox/partitions_are_independent` 同样思路 |
| 采集假死检测 ≤ 60 s | — | 已实现 | `DeviceStateWatcher`：max(10 × 设备内最慢点位周期, 30 s) |
| 优雅退出 ≤ 10 s | SIGTERM | 已实现 | flush 3 s + `$death` 2 s 的预算，留有余量 |
| 掉电配置完整性 | 100% | 已实现（机制） | 临时文件 + `Flush(flushToDisk: true)` + `File.Move(overwrite)` |
| 故障注入矩阵 12 类 | 全通过 | 已实现 | 连接拒绝/中断/超时/半包/错 CRC/异常码/部分响应/慢响应/Broker 断线沿用各自的协议用例；环境级三类用真实注入点补齐：**磁盘满** `outbox/disk_full_keeps_records_pending`（软链 `/dev/full`，内核返回 ENOSPC，位点不推进、磁盘恢复后补投）、**时钟跳变** `fault/clock_jump_does_not_fake_a_stall` + `fault/outbox_ttl_ignores_a_clock_jump`（可拨 `TimeProvider`，墙钟跳一小时不误判停滞、TTL 按单调时长算）、**进程假死** `fault/collection_stall_is_reported`（驱动卡在不可取消的 Task 上，看门狗按双时钟判定并做 5 分钟去重）。磁盘满用例需要 `/dev/full`、权限用例需要 POSIX 文件系统，不具备时显式跳过而不是假装通过 |
| 安全：认证默认开启 | — | 满足 | 本地账号库始终存在，未认证请求一律 401；首次启动生成随机 `admin` 口令并强制改密，没有「不配令牌就放行」的路径。`contract/api_requires_bearer_token`、`contract/auth_login_forces_password_change` |
| 安全：配置文件无明文口令 | 红线 | 满足 | 凭据字段只接受 `${env:}` / `${file:}` / `enc:v1:`，`check`、启动、`config/validate`、`config/apply` 四处拒绝明文；`secret/describe_never_prints_the_secret`、`secret/empty_secret_is_allowed`、`secret/env_reference_is_resolved`、`secret/file_reference_trims_line_ending`、`secret/missing_env_fails_loudly`、`secret/plaintext_is_rejected`、`secret/sealed_round_trip`、`secret/tampered_sealed_value_is_rejected`、`secret/unknown_scheme_is_rejected` 与 `contract/plaintext_credentials_are_rejected` |
| 安全：未认证即可写点位 | 红线 | 满足 | 写端点除鉴权外还要求 `point.write`；未认证 401、角色不足 403 并记审计。`contract/auth_roles_are_enforced` |
| 安全：诊断包含凭据 | 红线 | 满足 | `Redact` 把 `token`/`password`/`secret` 替换为 `***`，`contract/config_is_redacted` 验证 |
| 安全：脱敏配置回写不降级凭据 | — | 满足 | `apply`/`import` 把同路径的 `***` 还原成**当前引用**（不是明文），显式空串仍表示清空；`config/redacted_secrets_are_restored`、`contract/apply_keeps_redacted_secrets` |
| 可观测：日志字段 | `ts/level/msg/device/...` | 已实现 | 环形缓冲与 JSON 行文件共用同一套字段：`ts/level/category/msg/device/exception`；`logs/json_line_fields_are_complete` |
| 可观测：审计可追溯 | 查询 + 导出 | 已实现 | 配置变更、写入、命令、登录/登出/改密、越权与账号变更都落 NDJSON，重启不清空；`actor` 是真实账号 id；`audit/entries_are_queryable`、`audit/paging_walks_newest_first`、`audit/file_date_skips_unrelated_archives`、`audit/rotates_and_prunes`、`audit/survives_restart`、`audit/corrupt_tail_is_ignored`、`audit/disabled_writes_nothing`、`contract/audit_records_write_and_config`、`contract/audit_export_is_ndjson`、`contract/audit_denies_are_recorded`、`contract/auth_login_forces_password_change`、`contract/auth_login_is_rate_limited`、`contract/auth_logout_revokes_session`、`contract/auth_roles_are_enforced`、`contract/auth_users_require_manage`、`contract/login_audit_event_records_who_logged_in`、`contract/account_changes_are_audited`（账号变更四条 user.* 各留一行、actor 是真实账号 id）、`contract/password_change_audit_event_records_who_changed_it`（改密成功留一行、actor 是改密者） |
| 兼容：配置向后兼容 ≥2 大版本 | 自动迁移 | 已实现（现有 v0 形状） | `ConfigMigrations` 覆盖 7 条 v0 规则（server.listen/token、storage.dir、mqtt.broker、channels[].concurrency、channels[].transport 对象、serial.stopBits、devices[].channel）；`config/migrates_v0_legacy_shapes` 逐项断言其中六条，`config/migrates_mqtt_broker_to_host_and_port` 补上第七条 `northbound.mqtt.broker`（`tcp://host:port` → `host`/`port`）——这一条此前零断言，`SplitBroker` 去 scheme、拆端口、删旧键三处都无人钉，拆错哪处都静默（前缀没去 → host 变 `tcp:`；端口写死成默认 → 连接打错 broker；旧键没删 → 迁移后同时带 broker 与 host）。用 `tcp://mqtt.example.com:8883` 三处分别扰动：删去 scheme → `expected <"mqtt.example.com">, got <"tcp:">`、端口写死成默认 1883 → `expected <8883>, got <1883>`（host 仍正确，故端口断言独立于 host 断言）、删掉 `mqtt.Remove("broker")` → 旧键残留。`config/migration_is_explicit_and_versioned` 验证升级项回显与「更新版本拒绝启动」。仓库只有 v1，尚不存在第二个历史主版本可测 |
| 兼容：浏览器最近 2 个版本 | Chrome/Edge/Firefox | 已实现 | `scripts/wasm-smoke.sh` 在 Playwright 里各跑一遍：Chromium（同一引擎覆盖 Chrome/Edge，首屏约 12 s）与 Firefox（Gecko，约 38 s），两条都走完「登录 → 强制改密 → 首屏 + 新建一台设备」并被断言；Safari/WebKit 未装，用 `--browser webkit` 可补跑 |
| 可维护：单文件 ≤600 行 | — | 已实现 | 新增端点都拆成 `RestApi.*.cs` partial |
| 可维护：依赖数量 ≤10 | 直接依赖 | 已实现 | 生产 4 个（日志抽象、串口、OPC UA Server/Configuration）+ ASP.NET Core 框架引用；测试 1 个 |
| 构建/测试时间 | ≤60 s / ≤120 s | 已实现 | 全量增量构建约 20 s（改 UI 后的首次全量约 5 min）；用例数随时间增长：219 条 65.5 s、233 条 114.2 s、239 条 112.7 s、269 条 106.4 s，仍在 120 s 门槛内（机器有 20+ 后台负载时会量到 1471 s，那不是这份代码的耗时） |

## 9. 与 PRD 安全红线的差距

PRD `06-nfr.md` §4 列了五条红线，本版全部满足。TLS（FR-OPS-10）不在五条红线里，
但作为「网关直接对外」的部署前提也一并补齐：

| 红线 | 首版 | 说明 |
|---|---|---|
| 存在默认口令 | **满足**：首次启动生成 16 位随机口令，只写进 `data/security/initial-admin-password.txt`，登录后强制改密，改密成功即删除文件 | 没有 `admin/admin` 这类固定默认口令 |
| 配置文件含明文口令 | **满足**：`token`/`password` 只接受引用，明文在检查、启动与两条配置写入路径上都被拒 | — |
| 未认证即可写点位 | **满足**：账号库始终存在，未认证 401；写点位还要 `point.write` | 不再存在「不配 token = 公开」 |
| 依赖含 GPL/AGPL | 满足 | — |
| 诊断包含凭据 | 满足 | — |

安全面上没有刻意留白的项：认证（FR-OPS-02/03）、审计（FR-OPS-04）、凭据落盘
（FR-OPS-09）与 TLS（FR-OPS-10）都已在本版实现。剩下的差距是**PRD §6.1 之外的
协议范围**（Wave 2/3，见 [protocol-status.md](protocol-status.md)）与 object/file
寻址的实际驱动（模型与校验已就绪），都不是安全红线。

## 10. 怎么用这份表

- 评审时按行看「状态」列，不要按「需求优先级」看：`M` 里的 TLS 已在本版补齐，`S`/`C` 里也有已实现的；
- 要复现某条证据：`dotnet run --project tests/Uic.Tests -- --filter <用例名>`；
- 要补某条：先看「补法」，再看 [implementation-notes.md](implementation-notes.md) 的扩展点章节；
- 新增 FR 或改变状态时，**同一提交里**更新这份表与 `testing.md` 的用例计数。
