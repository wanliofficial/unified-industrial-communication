# 北向契约

四个通道共享同一份数据模型：REST 返回的单条样本、SSE 的 `sample` 事件、MQTT 的主题载荷
都是同一个 `Sample` 结构。任何一个通道新增字段，其余三个同步可见。

## 公共约定

### 认证

除下列公开路径外，所有 `/api/` 端点都需要：

```
Authorization: Bearer <token>
```

公开路径（探针、抓取器与登录本身）：

```
/healthz   /readyz   /api/v1/version   /api/v1/metrics   /api/v1/health
/api/v1/auth/login
```

以及所有非 `/api/` 的静态资源（否则 WASM 首屏拉不到程序集）。

上面这些前缀判定**一律忽略大小写**，与 ASP.NET Core 的路由匹配保持一致。
这一条不是多余的谨慎：路由本身不区分大小写，`/API/v1/devices` 会命中同一个端点；
如果鉴权按大小写敏感判前缀，大写变体就会被当成「静态资源」直接放行——
一次大小写改写就是完整的鉴权绕过，而这正是扫描器最先试探的路径。
限流同理：按大小写敏感判前缀，改个大小写就等于免费拿到无限配额。
用例 `contract/api_requires_bearer_token`（未认证 + 已认证两个方向）与
`contract/rate_limit_returns_429_with_the_shared_code` 各钉一条。

系统始终存在本地账号库（`data/security/users.json`），**没有「不配令牌就不鉴权」这条路径**：

- 会话 Token：`POST /api/v1/auth/login` 用账号口令换取，12 小时有效，进程重启即失效；
- 静态 API Token：配置项 `northbound.rest.token`，给运维脚本用，不过期、不参与强制改密，
  审计里记为 `api-token`；
- 令牌比较是定长的，避免用耗时差反推；
- 静态令牌本身**不接受明文**：配置里只能是 `${env:NAME}`、`${file:PATH}` 或 `enc:v1:...`，
  启动与 `config/apply` 遇到明文直接失败（见 [configuration.md](configuration.md#凭据)）；
- 401 响应带 `WWW-Authenticate: Bearer`。

首次启动会生成随机口令的 `admin`，写入 `data/security/initial-admin-password.txt`。
该口令带「必须修改」标记：改密之前，除 `auth/me`、`auth/password`、`auth/logout` 之外的
请求一律 `403 auth.password_change_required`。改密成功后文件会被删除。

口令派生用 PBKDF2-SHA256（210,000 次迭代、每账号独立随机盐），账号文件里没有明文。
登录失败按来源 IP 计 **5 次/分钟**，超限锁定 60 秒并返回 `429 request.rate_limited`；
锁定按 IP 而不是按账号，避免有人用错误口令把管理员锁在门外。

### 传输与 TLS

默认监听明文 HTTP。配置 `northbound.rest.tls.enabled = true` 后，同一个
`rest.listen` 端口改成 HTTPS（`https://` 由宿主自动补上），证书来自
`certificateFile` / `certificatePassword` / `keyFile`：

```json
{
  "rest": {
    "listen": "0.0.0.0:8443",
    "tls": {
      "enabled": true,
      "certificateFile": "security/gateway.pfx",
      "certificatePassword": "${env:UIC_TLS_PFX_PASSWORD}"
    }
  }
}
```

- 证书是**服务端证书**，不校验客户端证书（没有 mTLS）；
- 只能填文件路径，不接受凭据引用；相对路径按 `storage.dataDir` 解析；
- 证书缺失、读不出来或口令不对，启动按「配置非法」退出（退出码 2）；
- REST 的证书与监听地址变更需要重启：它们属于 Kestrel 的启动参数，`config/apply`
  只会在日志里告警，不会悄悄换证；
- 继续由反向代理 / stunnel 终结 TLS 也支持：保持 `tls.enabled = false` 即可。

控制台与 REST/SSE 同源，因此打开内置 HTTPS 后不需要改前端地址，也不会出现混合内容。
MQTT 的 TLS 是独立开关（`northbound.mqtt.tls`），语义见
[configuration.md](configuration.md#mqtttls)。

### 账号与权限

| 方法 | 路径 | 所需权限 | 说明 |
|---|---|---|---|
| POST | `/api/v1/auth/login` | 公开 | 口令换会话；返回 `token`、`expiresAt`、`user` |
| POST | `/api/v1/auth/logout` | 已登录 | 撤销当前会话，返回 204 |
| GET | `/api/v1/auth/me` | 已登录 | 当前身份、角色与**有效权限集合** |
| POST | `/api/v1/auth/password` | 已登录 | 改自己的口令（需当前口令），换发新 Token |
| GET | `/api/v1/users` | `user.manage` | 账号列表（不含口令派生值） |
| POST | `/api/v1/users` | `user.manage` | 新建账号；不传口令时生成一次性临时口令 |
| PUT | `/api/v1/users/{id}` | `user.manage` | 改显示名、角色、启用/停用 |
| POST | `/api/v1/users/{id}/reset-password` | `user.manage` | 重置为一次性临时口令 |
| DELETE | `/api/v1/users/{id}` | `user.manage` | 删除账号 |

登录响应：

```json
{
  "token": "3n1...base64url...",
  "expiresAt": "2026-11-09T22:14:03.512Z",
  "user": {
    "id": "admin", "displayName": "管理员", "role": "admin",
    "permissions": ["audit.read", "config.read", "..."],
    "enabled": true, "mustChangePassword": false,
    "createdAt": "2026-11-09T10:12:55.104Z", "lastLoginAt": "2026-11-09T10:14:03.512Z"
  }
}
```

新建或重置口令时，`temporaryPassword` **只返回这一次**，账号同时被标记为必须改密，
该用户的所有旧会话立即作废。`PUT` 停用账号或改角色同样会撤销其会话——权限变更不能
等 12 小时自然过期。这两条在重置路径上由 `contract/reset_password_without_password_generates_and_revokes`
钉住：不带新口令重置会生成一次性口令（响应里 `temporaryPassword` 非空）、账号标记必须改密、
重置前的旧会话随即 401。改角色那一半由 `contract/role_change_revokes_existing_sessions` 钉住：
只改角色（保持启用）后该用户旧 token 立即 401。

内置角色（`admin` / `operator` / `viewer` / `auditor`）：

| 权限 | admin | operator | viewer | auditor |
|---|---|---|---|---|
| `system.read`（设备/点位/日志/历史/诊断） | ✓ | ✓ | ✓ | ✓ |
| `system.control`（outbox、日志级别） | ✓ | ✓ | | |
| `device.control`（重启驱动、自检） | ✓ | ✓ | | |
| `point.write` | ✓ | ✓ | | |
| `config.read` | ✓ | ✓ | ✓ | ✓ |
| `config.write` | ✓ | ✓ | | |
| `config.rollback` | ✓ | | | |
| `audit.read` | ✓ | | | ✓ |
| `user.manage` | ✓ | | | |

端点用 `.RequirePermission(...)` 声明所需能力，中间件**默认拒绝**：漏标的端点返回 403，
而不是「忘了标 = 谁都能进」。`POST /api/v1/commands` 是例外：路由本身只要求已登录，
具体动作在处理器里查表（`driver.restart`/`device.selftest` → `device.control`，
`outbox.*`/`log.level` → `system.control`，`config.rollback` → `config.rollback`，
`diag.bundle` → `system.read`）。

`403` 有两种 code：

| `code` | 含义 |
|---|---|
| `auth.forbidden` | 身份有效，但缺少所需权限（`details` 里带 `permission`） |
| `auth.password_change_required` | 仍在用一次性口令，先调 `auth/password` |

### 限流

按来源 IP 计数，只统计 `/api/` 请求（静态资源不计入，否则首屏会把自己打成 429）：

| 类别 | 速率 |
|---|---|
| 读（GET / HEAD） | 100 次/秒，突发 100 |
| 写（POST / PUT / PATCH / DELETE） | 10 次/秒，突发 10 |

超过返回 `429` + `request.rate_limited`（与登录锁定的 code 相同：调用方只写一套
「我被限流了」的分支就够，不需要为两个 429 来源各判一次）。

### 错误信封

所有错误都是同一个形状，`code` 稳定、`message` 可读、`requestId` 可追踪：

```json
{
  "error": {
    "code": "device.not_found",
    "message": "device 'meter-9' is not configured",
    "requestId": "req-3f7c1d0a9b2e4c58"
  }
}
```

`details` 只在两种场景出现：`auth.forbidden` 时是 `{ "permission": "point.write" }` 等单条权限名；
`config.invalid` 时是逐条问题数组（`{path, message}`）。其余错误没有 `details` 字段——不是空对象，
是根本不写，客户端不要用 `details != null` 判断有没有问题，要按 `code` 分支处理。

| HTTP | `code` | 场景 |
|---|---|---|
| 400 | `request.invalid` / `request.invalid_parameter` / `request.missing_parameter` | 请求体或参数不合法 |
| 400 | `request.confirm_required` | 破坏性操作缺少 `confirm: true` |
| 400 | `auth.weak_password` / `auth.invalid_password` / `user.invalid_role` | 新口令不合规、当前口令不对、角色名未知 |
| 400 | `user.invalid_id` | 新建账号时 `id` 为空、超过 64 字符、或含字母/数字/`.`/`_`/`-` 之外的字符 |
| 401 | `auth.unauthorized` | 缺少、错误或已过期的令牌 |
| 400 | `auth.missing_credentials` | 登录时用户名或口令**为空**（缺字段 = 请求不成立，不记失败登录、不占锁定计数） |
| 401 | `auth.invalid_credentials` | 登录时用户名或口令不对（不区分是哪一个错；缺字段走上面的 400，不到这里） |
| 403 | `auth.forbidden` / `auth.password_change_required` | 权限不足 / 尚未改掉一次性口令 |
| 403 | `auth.user_disabled` | 账号已停用 |
| 404 | `device.not_found` / `point.not_found` / `resource.not_found` / `user.not_found` | 找不到对象 |
| 409 | `user.exists` / `user.last_admin` / `user.cannot_delete_self` | 账号重名、要停用或降级最后一个管理员、删除自己 |
| 422 | `config.invalid` | 配置语法或语义非法，`details` 里是逐条问题 |
| 429 | `request.rate_limited` | 限流、SSE 连接数超限、登录失败锁定（三者同一个 code） |
| 500 | `internal.error` | 未预期异常 |
| 503 | `service.not_ready` | 运行时未就绪的**防御性**兜底（正常部署不会命中，见下） |

上表是跨端点共用的 code。端点专属的（`request.invalid_cursor`、`request.invalid_json`、
`request.empty_body`、`request.invalid_value`、`request.too_many_writes`、
`request.idempotency_conflict`、`point.not_writable`、`config.version_not_found`、
`template.not_found`、`template.invalid_instance`、`command.*`）在对应章节就地说明——把它们全塞进一张表反而看不出
「这个错误是哪个接口才会返回」。

`service.not_ready` 值得单独说一句：它是**防御性**的，正常运行接不到。宿主在起 HTTP 监听之前
先 bootstrap 配置（配置非法就直接退出进程，退出码 2/3，根本不会对外服务），
`CreateNorthboundContext` 传进来的 `config`/`auth`/`audit` 在运行时构造时就都非空；各处
`?? throw ApiException.NotReady(...)` 只是防止将来有人改坏构造顺序时不至于空引用崩溃。
因此没有用例、也不该有：没有确定性的外部输入能触发它，强行构造只能靠改内部状态，
那种用例证明的是测试自己，不是产品行为。

响应头 `X-Request-Id` 会回显客户端传入的值（没传就生成一个），日志里也用同一个 id。

### 序列化

- 枚举一律小写线上名：`uint16`、`comm_error`、`abcd`；
- 时间统一 UTC + 毫秒 + `Z`；
- 时长写成 `"1s"` / `"500ms"`；
- 值为 `null` 的字段不输出；
- 契约版本用路径 `/api/v1` 表达，权威值在 `GET /api/v1/version` 的 `schemaVersion` /
  `apiVersion`。REST 与 SSE 的样本**不**逐条带 `schemaVersion`——同一份载荷只有一种形状，
  逐条复制同一个数字没有信息量；MQTT 的载荷按需注入（见下文），OPC UA 交给 UA 类型系统。

## REST

### 系统

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/healthz` | 存活探针，返回 `ok` |
| GET | `/readyz` | 就绪探针，逐项列出依赖状态 |
| GET | `/api/v1/version` | 产品名、版本、API 版本、站点、运行时、启动时间、配置版本 |
| GET | `/api/v1/health` | 设备/点位/队列汇总与问题清单 |
| GET | `/api/v1/metrics` | Prometheus 文本格式 |

`uptimeSeconds` 用单调时钟度量，不受 NTP 校时影响：系统时钟被拨动时它不会凭空多出一小时，
也不会变成负数——排障时它要能如实回答「是不是刚重启过」。

`/api/v1/health` 的形状：

```json
{
  "status": "degraded",
  "uptimeSeconds": 3821,
  "devices": { "total": 12, "collecting": 10, "degraded": 1, "faulted": 1 },
  "points":  { "total": 486, "good": 470, "stale": 8, "bad": 8 },
  "outbox":  { "pending": 0, "droppedLastHour": 0 },
  "resources": {
    "status": "degraded",
    "diskLow": true,
    "memoryHigh": false,
    "freeBytes": 104857600,
    "diskTotalBytes": 4294967296,
    "workingSetBytes": 83886080,
    "since": "2026-11-05T09:10:02.119Z"
  },
  "problems": [
    { "device": "meter-3", "state": "faulted", "reason": "connect timed out", "since": "2026-11-05T09:12:31.882Z" },
    { "device": "$resources", "state": "degraded", "reason": "free disk space is below the watermark; history and file logging are paused", "since": "2026-11-05T09:10:02.119Z" }
  ]
}
```

`resources` 只在运行时装配了资源看门狗时出现；`freeBytes` / `diskTotalBytes` /
`workingSetBytes` 为 `null` 表示平台读不到该项，不是 0。资源告急不会把已经
`faulted` 的设备状态掩盖成 `degraded`——故障优先：顶层 `status` 取最坏，
`faulted > 0` 就先报 `faulted`，再谈 `degraded`。这条优先级由
`contract/health_faulted_outranks_degraded` 钉住（一台稳定 degraded 与一台稳定 faulted 设备同时在场时，
顶层必须报 `faulted`；把三元对调成 degraded 优先 → `expected <"faulted">, got <"degraded">`）。
注意顶层 `degraded`/`faulted` 数的是**设备运行态**（`degraded`/`connecting` 与 `faulted`），与
`resources` 那块独立——资源告急本身走的是 `resources.status` 与 `problems` 里的 `$resources`。

`outbox.droppedLastHour` 是**最近一小时**的丢弃数（按分钟分桶的滑动窗口，单调时钟），
不是进程启动以来的累计值：累计值只会变大，一次磁盘打满之后接口会永久报同一个数，
运维无法回答「现在还在丢吗」。窗口只在内存里，进程重启后从 0 重新累计——
判断「当前是否仍在丢」看 `pending` 与这个窗口就够了。

### 驱动

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/drivers` | 已注册驱动的能力、角色与寻址声明 |

能力是四态而不是布尔——「某协议支持符号寻址」在不同型号上含义不同，
用 `true` / `false` 只会撒谎：

| 值 | 含义 |
|---|---|
| `supported` | 确定支持 |
| `unsupported` | 确定不支持 |
| `runtimeDependent` | 视设备型号 / 固件而定，不能当成保证 |
| `experimental` | 有实现，但还没有经过现场验证 |

下面是节选：除 `modbus-tcp` 外，其余驱动只列了部分参数。接口返回每个驱动声明的
**全部** `configFields` / `pointFields`；驱动没声明的那一项整体省略，不返回空数组
——「没有参数」与「字段缺失」在契约里是同一件事，没必要让调用方分两种情况处理。

```json
{
  "items": [
    {
      "id": "modbus-tcp",
      "name": "Modbus TCP",
      "version": "1.0.0",
      "sdkVersion": "1.0",
      "roles": ["master"],
      "transports": ["tcp"],
      "addressKinds": ["register", "file"],
      "capabilities": {
        "read": "supported",
        "write": "supported",
        "subscribe": "unsupported",
        "browse": "unsupported",
        "discovery": "unsupported",
        "multiRead": "supported",
        "bitAccess": "supported",
        "structTypes": "unsupported"
      },
      "configFields": [
        { "key": "transport.host", "label": "主机", "type": "string", "required": true,
          "placeholder": "192.168.1.10", "scope": "channel" },
        { "key": "transport.port", "label": "端口", "type": "int", "required": true,
          "default": 502, "scope": "channel" }
      ],
      "description": "Modbus TCP 主站：FC1/2/3/4/5/6/15/16/20/21，位访问、文件记录与四种字序。"
    },
    {
      "id": "s7",
      "name": "S7comm 主站",
      "version": "1.0.0",
      "sdkVersion": "1.0",
      "roles": ["master"],
      "transports": ["tcp"],
      "addressKinds": ["register"],
      "capabilities": {
        "read": "supported",
        "write": "supported",
        "subscribe": "unsupported",
        "browse": "unsupported",
        "discovery": "unsupported",
        "multiRead": "supported",
        "bitAccess": "supported",
        "structTypes": "unsupported"
      },
      "configFields": [
        { "key": "transport.port", "label": "端口", "type": "int", "required": true, "default": 102, "scope": "channel" },
        { "key": "labels.rack", "label": "机架号", "type": "int", "default": 0, "scope": "device" },
        { "key": "labels.slot", "label": "槽位号", "type": "int", "default": 1, "scope": "device" },
        { "key": "labels.pduSize", "label": "请求的 PDU 长度", "type": "int", "default": 480, "scope": "device" }
      ],
      "pointFields": [
        { "key": "address.area", "label": "区域", "type": "string", "required": true, "scope": "point",
          "help": "db<N> 表示数据块，i/q/m 表示输入/输出/标志区" },
        { "key": "address.offset", "label": "字节偏移", "type": "int", "required": true, "scope": "point" }
      ],
      "description": "S7comm 主站：DB/IB/QB/MB 区、位访问、PDU 自动协商（240/480/960）。"
    },
    {
      "id": "bacnet",
      "name": "BACnet/IP 主站",
      "version": "1.0.0",
      "sdkVersion": "1.0",
      "roles": ["master"],
      "transports": ["udp"],
      "addressKinds": ["object"],
      "capabilities": {
        "read": "supported",
        "write": "supported",
        "subscribe": "unsupported",
        "browse": "unsupported",
        "discovery": "unsupported",
        "multiRead": "unsupported",
        "bitAccess": "unsupported",
        "structTypes": "unsupported"
      },
      "configFields": [
        { "key": "transport.host", "label": "主机", "type": "string", "required": true, "scope": "channel",
          "placeholder": "192.168.1.20" },
        { "key": "transport.port", "label": "端口", "type": "int", "required": true, "default": 47808, "scope": "channel",
          "help": "BACnet/IP 的标准端口是 47808（0xBAC0）" }
      ],
      "pointFields": [
        { "key": "address.objectType", "label": "对象类型", "type": "int", "required": true, "scope": "point",
          "placeholder": "0",
          "help": "BACnet 对象类型号：0=analog-input，1=analog-output，2=analog-value，3=binary-input，8=device" },
        { "key": "address.instance", "label": "实例号", "type": "int", "required": true, "scope": "point",
          "help": "对象实例号（0..4194303）" },
        { "key": "address.property", "label": "属性", "type": "string", "required": true, "scope": "point",
          "placeholder": "85",
          "help": "属性标识符：85=present-value，77=object-name，111=status-flags" }
      ],
      "description": "BACnet/IP 主站：按对象类型 + 实例 + 属性读单个属性（ReadProperty），支持写（WriteProperty）。"
    },
    {
      "id": "opcua",
      "name": "OPC UA 客户端",
      "version": "1.0.0",
      "sdkVersion": "1.0",
      "roles": ["master"],
      "transports": ["tcp"],
      "addressKinds": ["symbol"],
      "capabilities": {
        "read": "supported",
        "write": "supported",
        "subscribe": "supported",
        "browse": "unsupported",
        "discovery": "unsupported",
        "multiRead": "supported",
        "bitAccess": "unsupported",
        "structTypes": "unsupported"
      },
      "configFields": [
        { "key": "labels.securityPolicy", "label": "安全策略", "type": "string", "default": "None", "scope": "device",
          "enum": ["None", "Basic256Sha256"] },
        { "key": "labels.securityMode", "label": "安全模式", "type": "string", "scope": "device",
          "enum": ["None", "Sign", "SignAndEncrypt"] },
        { "key": "labels.pkiDir", "label": "证书目录", "type": "string", "scope": "device" }
      ],
      "pointFields": [
        { "key": "address.path", "label": "NodeId", "type": "string", "required": true, "scope": "point",
          "help": "ns=<n>;s=<文本> 或 ns=<n>;i=<数字>；省略 ns= 时用 address.index" },
        { "key": "address.index", "label": "命名空间索引", "type": "int", "default": 0, "scope": "point" }
      ],
      "description": "OPC UA 客户端：NodeId 符号寻址、批量读、写、监控项订阅；None / Basic256Sha256。"
    },
    {
      "id": "mqtt",
      "name": "MQTT 订阅",
      "version": "1.0.0",
      "sdkVersion": "1.0",
      "roles": ["master"],
      "transports": ["tcp"],
      "addressKinds": ["symbol"],
      "capabilities": {
        "read": "supported",
        "write": "unsupported",
        "subscribe": "supported",
        "browse": "unsupported",
        "discovery": "unsupported",
        "multiRead": "supported",
        "bitAccess": "unsupported",
        "structTypes": "unsupported"
      },
      "configFields": [
        { "key": "transport.host", "label": "主机", "type": "string", "required": true, "scope": "channel" },
        { "key": "transport.port", "label": "端口", "type": "int", "required": true, "default": 1883, "scope": "channel" },
        { "key": "labels.payloadField", "label": "默认取值字段", "type": "string", "default": "value", "scope": "device" },
        { "key": "labels.qos", "label": "订阅 QoS", "type": "int", "default": 1, "scope": "device" },
        { "key": "labels.staleAfterSeconds", "label": "过期秒数", "type": "int", "default": 0, "scope": "device" },
        { "key": "labels.tlsEnabled", "label": "启用 TLS", "type": "bool", "default": false, "scope": "device" }
      ],
      "pointFields": [
        { "key": "address.path", "label": "主题", "type": "string", "required": true, "scope": "point",
          "help": "要订阅的主题或主题过滤器，可含 + 与 #" },
        { "key": "address.property", "label": "取值字段", "type": "string", "scope": "point",
          "help": "留空时用设备标签 payloadField；填 . 表示整个载荷就是值" }
      ],
      "description": "MQTT 3.1.1 订阅方：主题寻址、JSON 字段取值、QoS0/1、TLS；只读。"
    }
  ]
}
```

`subscribe: supported` 只表示**驱动能提供订阅**，不代表采集走订阅：调度器当前仍按周期
轮询，与 Modbus / S7 一致。OPC UA 的订阅通过 `ISubscriptionConn` 提供；MQTT 的订阅由
驱动内部维持，`ReadAsync` 读的是最近一条报文的缓存。`addressKinds: ["symbol"]` 说明
两者只接受符号寻址——寄存器地址（`area` / `offset`）在 UA 与 MQTT 上没有对应物。

`addressKinds: ["object"]` 的 BACnet 也一样：点位只有「对象类型 + 实例 + 属性」三件套，
`multiRead` 是 `unsupported`（一次 ReadProperty 只读一个属性），`subscribe` 是
`unsupported`（COV 订阅本轮不做，绝不会谎报成功）。

`configFields` / `pointFields` 是驱动自己声明的表单元数据：接入方拿 `key` 直接写配置
（`transport.host`、`labels.rack`、`address.offset`），按 `required` / `default` / `enum`
生成表单，不必各自抄一份协议手册再等它分叉。控制台本版只在「驱动」页渲染能力四态；
「新建设备」表单用的是另一条更窄的路子（`ConfigDraft` 里固定了通道级的 host/port/
串口/波特率），**不会**按这里的 `configFields` 动态长表单——所以新增协议参数时，
两边要一起改，不要以为改了驱动声明界面就会自动跟上。
S7 的 `address.offset` 是**字节**偏移（Modbus 是寄存器序号），
`labels.rack` / `labels.slot` 是 COTP 建链参数（S7-1200/1500 通常 0/1）。
BACnet 的 `address.property` 是**属性标识符**（85=present-value），不是属性名——
对象模型里属性名是给人看的，线上只有编号。

### 设备与点位

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/devices` | 设备列表（含运行态、成功率、P95） |
| GET | `/api/v1/devices/{device}` | 单台设备 |
| GET | `/api/v1/devices/{device}/points` | 该设备的点位（分页） |
| GET | `/api/v1/points` | 全部点位（可按 `device` 过滤） |
| GET | `/api/v1/points/{device}/{point}` | 单个点位当前值 |
| POST | `/api/v1/points/{device}/{point}/write` | 写单个点位，支持 `X-Idempotency-Key` |
| POST | `/api/v1/points/{device}/write` | 批量写，支持 `X-Idempotency-Key` |
| POST | `/api/v1/devices/{device}/points/import` | 点表 CSV 导入（默认 dry-run） |

分页响应统一为：

```json
{ "items": [ ... ], "nextCursor": "MTAw", "total": 486 }
```

游标是不透明字符串（内部就是一个偏移量），客户端不要解析它，把它原样传回即可：
服务端只接受自己发出的那个形式。`cursor` 解不出非负整数、或被改写（补零、夹空白、
自行重编）时一律 `400 request.invalid_cursor`，**不会**「当成从头开始」——那样会把第一页
重复发一遍，而状态码仍是 200，调用方只能看到「数据重复」或「数据少了」。
列表查询支持 `limit`（1..1000，默认 100）与 `cursor`。超过 1000 一律夹到 1000，
不传取 100，传 0 或负数也落回 100（都不是「取全部」或「取 0 条」）——`limit` 是防
一次拉爆整表的护栏，由 `contract/list_limit_is_capped_and_defaults` 钉住（造 1001 个点位
把「夹到 1000」「缺省 100」「落回 100」区分开）。

设备列表另支持 `q`（按 id / 名称过滤）；点位列表支持 `device`、`quality`、`q`。
`quality` 必须是契约里的九个质量码之一，未知值返回 `400 request.invalid_parameter`——
静默返回空列表的话，`items: []` 与「这台设备确实没有点位」无法区分。
这几个过滤参数由 `contract/list_filters_narrow_by_q_and_device` 逐条钉住（两台名称/点位都不同的设备，
且都含同名 `temp` 才能把「按设备过滤」真正证出来）：设备列表 `q` 的 **id 分支**、**名称分支**是两行独立代码；
点位的 `device` 过滤必须真的排除别的设备（删除后本用例从 2 变 4，而不是「只有一台设备时看起来对」——
既有的分页用例配置只有一台设备、`device=v1` 从没证明过排除）；点位 `q` 与 `/devices/{id}/points` 上的 `q`
也各是一行。五条断言各自对应一处独立表达式，逐条扰动分别 FAIL（`<1>, got <0>` / `<1>, got <0>` /
`<2>, got <4>` / `<1>, got <4>` / `<1>, got <2>`）。过滤写成恒真时控制台与上位机会把别的设备/点位混进来，
表现为「搜索结果变多」，很难联想到过滤坏了。

设备摘要里 `configuredState` 与 `runtimeState` 是**两件事**，必须分开看：

| 字段 | 取值 | 含义 |
|---|---|---|
| `configuredState` | `enabled` / `disabled` | 配置里的 `enabled`。运维主动停采就是 `disabled` |
| `runtimeState` | `configured` / `connecting` / `collecting` / `degraded` / `faulted` / `disabled` | 采集循环的实际状态 |

只报一个 `state` 的话，「我把它关了」和「它坏了」在界面上长得一样：运维会把主动停用
当成故障去查链路，或者更糟——把真故障当成人为停用而不去处理。停用的设备**仍然出现**
在列表里、点表也仍然可读（配置还在，只是不采），但不会产生新样本。

点位当前值：

```json
{
  "device": "meter-1",
  "point": "voltage",
  "name": "电压",
  "value": { "type": "uint16", "num": 2201 },
  "quality": "good",
  "unit": "V",
  "collectedAt": "2026-11-05T09:14:02.113Z",
  "seq": 812,
  "writable": true,
  "deadband": 5,
  "deadbandMode": "percent",
  "rangeMin": 0,
  "rangeMax": 100,
  "interval": "500ms",
  "effectiveInterval": "500ms",
  "count": 0
}
```

`deadband` / `deadbandMode` / `rangeMin` / `rangeMax` 原样来自点位配置：上位机既能显示量程，
也能用同一套规则自行过滤，不必猜网关用的阈值。取值范围见
[configuration.md](configuration.md#死区)。

`count` 是数组点位的元素个数，`0` 表示标量。它与 `value` 里的 `type` 正交：
`type` 说明「元素是什么类型」，`count` 说明「有几个元素」。
标量点位的 `value` 形态完全不变（`{"type":"uint16","num":2201}`），
数组点位的值放在 `array` 里：

```json
{
  "device": "line-a",
  "point": "profile",
  "value": { "type": "float32", "array": [1.5, -2.25, 0.125, 8.75] },
  "quality": "good",
  "count": 4,
  "collectedAt": "2026-11-05T09:14:02.113Z",
  "seq": 813,
  "writable": true
}
```

数组值只写 `array`，不写 `num`：两个值字段同时出现会让消费方要自己决定「以谁为准」，
两侧实现一旦不同就是静默错值。数组元素个数由数组长度表达，
`count` 与 `array` 长度在正常采集下始终一致；写入请按 `count` 给足元素
（见 [configuration.md](configuration.md#数组点位)）。

`interval` 是点位自己的周期；继承设备周期时该字段**省略**（不返回 `null`）。
`effectiveInterval` 是解析后的实际周期，始终存在。上位机用它决定「多久没更新算过期」，
不必假设全设备同一个节奏。见 [configuration.md](configuration.md#点位周期)。

「配置了但从没采到」返回 `quality: "not_connected"` 与按点位 `dataType` 的 0 占位值，不会编一个看起来正常的读数
（由 `contract/uncollected_point_reports_not_connected_placeholder` 钉住：停用设备不采集，读到的 `temp` 是
`quality="not_connected"` + `{"type":"float64","num":0}`、`flag` 是 `{"type":"bool",…}`——把质量码改成
`disabled`、把类型写死成 float64、或把占位值编成 1，三条断言各自 FAIL。此前只有「quality != good」这一条
弱断言，现场看到的「停用设备报了个像模像样的 42℃」拦不住）。

### 写入

单点写法（`{device}/{point}/write`）：

```json
{ "value": { "type": "float64", "num": 77.5 }, "confirm": true }
```

数组点位按 `count` 给足元素，元素个数不符直接拒绝而不是静默补齐：

```json
{ "value": { "type": "float32", "array": [1.5, -2.25, 0.125, 8.75] }, "confirm": true }
```

批量写法（`{device}/write`）：

```json
{
  "writes": [
    { "point": "setpoint", "value": { "type": "float64", "num": 60 } },
    { "point": "enable",   "value": { "type": "bool", "bool": true } }
  ]
}
```

响应是**逐点裁决**，一个点位失败不会让整批 500：

```json
{
  "results": [
    { "point": "setpoint", "ok": true,  "quality": "good",      "appliedAt": "2026-11-05T09:15:20.004Z", "verified": true },
    { "point": "enable",   "ok": false, "quality": "disabled",  "appliedAt": "2026-11-05T09:15:20.004Z", "error": "point.not_writable" }
  ]
}
```

- 只读点位、类型不匹配、越界在网关层就被拒，不会发到设备上；`error` 是机器可读的码而不是散文：
  - 点位在配置里写成 `writable: false`（或单点写选了只读点）→ `ok: false`、`quality: "disabled"`、
    `error: "point.not_writable"`；
  - 点位不存在 → `ok: false`、`quality: "bad"`、`error: "point.not_found: '<id>' is not configured"`；
  - 写入值的类型与点位 `dataType` 不符 → `ok: false`、`quality: "bad"`、
    `error: "value.type_mismatch: configured <期望类型>, got <实际类型>"`；
  上面三个码都是**逐条结果**，HTTP 仍是 200，其余可写点位照常写入（见 `contract/point_write_to_readonly_is_rejected`）；
- 请求体语法错误（多一个逗号、少一个引号、被截断的报文）返回 `400 request.invalid_json`，
  而不是 500。`JsonDocument.Parse` 抛出的 `JsonException` 不是 `ApiException`，若不在写接口
  就地翻译，它会冒到最外层兜底 catch 被当成「未处理异常」返回 500——而 500 在运维那里专指
  「网关自身故障」，会触发告警、进错误看板，把一次客户端格式错误误报成发布事故。配置导入早就
  把语法错误归成客户端错误，写接口保持一致；
- 另外三种「客户端送错东西」的请求体同样归 400、各自点名，而不是笼统 `request.invalid` 或冒成 500：
  空请求体 → `request.empty_body`；单点 `value` 解不出（如 JSON `null`）→ `request.invalid_value`
  （不把 null 带进执行路径再 NRE 成 500）；一次批量超过 **100 条** → `request.too_many_writes`
  （防止一个请求把整台设备的点表一次性塞满，是资源护栏）。三者由
  `contract/write_body_guards_are_client_errors` 钉住：空体 / null 值 / 101 条批量三处分支分别扰动。
- `value` 是**工程量**，与读方向共用点位上的 `scale`/`offset`：写入时网关按
  `(工程量 - offset) / scale` 反算成寄存器原始值，整型点位四舍五入。
  所以「写 10 再读回」得到的是 10，而不是 1；写后确认也在同一口径下比较；
- 写请求在通道内插队到读之前（现场按「立即执行」比「先来后到」更符合直觉）；
- `confirm: true` 会在同一个通道租约内**立即回读**受影响点位并比较：
  - 读回一致 → `ok: true`、`verified: true`；
  - 读回不一致 → `ok: false`、`quality: "uncertain"`、`error` 以 `verify.mismatch` 开头；
  - 回读本身失败 → `ok: false`，质量码沿用超时/通信错误，`error` 以 `verify.readback_failed` 开头。
  写入已经下发，所以「不一致」不是「被拒绝」，现场处置是查设备是否保持该值，而不是查配置；
- 未传 `confirm`（或显式 `false`）不回读：命令寄存器常常「写一下就复位」，强制回读只会制造假故障；
- 单点与批量都接受 `X-Idempotency-Key`：5 分钟内的相同 key 直接返回首次结果并带
  `X-Idempotent-Replay: true`，客户端超时重试不会写两次。首次响应带
  `X-Idempotent-Replay: false`，两种状态都明确给出，避免调用方靠猜。这 5 分钟按**单调时长**算，
  不受 NTP 校时/手工改钟影响——否则前跳一小时会把重投当成新写入、对设备重复执行同一动作，
  后跳则让缓存永不失效、一次真正的新写入被当成重放而不执行；
- 幂等键绑定**那一份请求体**：同一个 key 配上另一份请求体返回
  `409 request.idempotency_conflict`，不会把首次结果当成新请求的答复。
  把首次结果重放出来，调用方会拿到 `ok: true` / `verified: true`，
  以为新值已经写进设备，而那次写入从未发生。键被复用到别的请求上通常是调用方
  拼接 id 的 bug，必须让它立刻暴露，所以这里选择报错而不是「最后一次为准」；
- 幂等作用域是 `设备 + 单点/批量 + key`，同一个 key 用在另一个点位上不会被误判为重放。
  台账随运行时实例走（不是进程级静态表）：条目里的单调时刻只能与产出它的时钟相减，
  拿两个运行时的读数相减是负数，会让新实例把重投当成重放、返回另一台网关的结果。
  台账在内存里，进程重启即清空——需要跨重启幂等时把键换成业务幂等键。

### 点表导入（CSV）

`POST /api/v1/devices/{device}/points/import`，默认 **dry-run**：先看会新增/覆盖什么，
确认后才落盘。现场最常见的操作失误是「一次手滑覆盖整张点表」，默认写库会把这种失误放大。

请求体两种形态都接受：

```json
{ "csv": "id,name,address,dataType,unit\n...", "dryRun": false, "comment": "从 Excel 导入" }
```

或直接把裸 CSV 当请求体（`curl --data-binary @points.csv`）。
查询串 `?dryRun=false` 优先于请求体，便于脚本显式表达「我确认要写」。

列名大小写不敏感，接受 `id`、`name`、`address`/`area`+`offset`、`bit`、`length`、
`dataType`、`byteOrder`、`unit`、`scale`、`bias`、`deadband`、`deadbandMode`、
`rangeMin`、`rangeMax`、`interval`、`writable`、`enabled`、`byteLength`。

| 地址写法 | 示例 | 说明 |
|---|---|---|
| 区域:偏移 | `holding:100`、`coil:5.2` | `.` 后是位号 0..15 |
| Modbus 参考号 | `40001`、`30010`、`00001.3` | 一基参考号，转为零基偏移 |
| 分列填写 | `area=holding` + `offset=100` | 从 Excel 分列导入时更自然 |

```json
{
  "device": "meter-1",
  "valid": true,
  "applied": false,
  "added": ["extra"],
  "updated": ["temp"],
  "points": [ ... ],
  "problems": []
}
```

- 合并而不是整表替换：CSV 没提到的点位原样保留，同 `id` 的点位被 CSV 覆盖
（`updated` 字段列出被覆盖的 id、`added` 列出新增 id）——由 `contract/points_csv_import_overlays_by_id_without_full_replace` 用一条同 id 行钉住：`updated` 报被覆盖的 id、点位值确实换成 CSV 里的单位/量程、未提及的点位原样保留；把同 id 行误算成 added、把覆盖写成保留原值、或把合并写成整表替换，三条断言各自 FAIL；
- 同一文件内 `id` 重复、地址无法解析、类型不认识都会在 dry-run 阶段按行号报出，
  不会先写一半再失败；
- 应用时走与 `config/apply` 相同的路径，只重启这一台设备。

### 设备模板

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/templates` | 模板列表 |
| GET | `/api/v1/templates/{id}` | 模板定义 |
| POST | `/api/v1/templates` | 保存模板（同 id 覆盖） |
| DELETE | `/api/v1/templates/{id}` | 删除模板 |
| POST | `/api/v1/templates/{id}/instantiate` | 实例化（默认只预览） |

模板保存在 `{dataDir}/templates`，与配置版本目录分开：模板是「怎么生成设备」的规则，
配置是「现在有哪些设备」的事实。改模板不会重写已经应用的设备。

模板参数只有 `string` / `int` / `bool` 三种类型，替换只发生在字符串字面量里的
`{name}`，不执行任何表达式。整串就是一个占位符时按参数类型产出原生 JSON 类型
（`int` 变数字、`bool` 变布尔），不会全部退化成字符串。

```json
{
  "instances": [ { "base": "10" }, { "base": "20" } ],
  "apply": true,
  "comment": "批量开通 2 台表计"
}
```

- 批量实例化未显式给 `index` 时自动注入 `1..N`，50 台设备不需要手写 50 个 `index`；
- 设备 id 撞车一律拒成 `422 template.invalid_instance`、问题点落在 `device.id`（精确到是哪台设备、是哪种冲突），
  **不会**静默覆盖：两种撞车路径都覆盖——① 同一次请求里两个实例渲染出同一个 id（连预览都拒）；
  ② `apply: true` 时实例化出的 id 撞上现有设备。特意把 code + path 钉死（而不是只钉 422 状态码）：
  422 同样匹配泛化的 `config.invalid`（撞车护栏若被删、候选配置落到 `ModelValidator` 的「duplicate device id」
  分支，返回的仍是 422），按 code 才能区分「模板实例化的专属诊断」与「配置校验的泛泛重复」。
  由 `contract/template_rejects_device_id_collisions` 钉住，两条路径分别扰动各自独立 FAIL；
- 保存模板时会静态检查「设备骨架里用了但参数表里没声明的占位符」，把错误挡在写入前。

### 历史查询

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/history` | 从本地 journal 查询历史样本 |

查询参数：

| 参数 | 默认 | 说明 |
|---|---|---|
| `device` | 全部 | 设备 id，精确匹配 |
| `point` | 全部 | 点位 id，精确匹配 |
| `from` / `to` | `to - 1h` / 现在 | ISO-8601 时间范围；带偏移时自动转 UTC，不带偏移按 UTC 解释 |
| `interval` | 不降采样 | 时间桶（`5s` / `1m` / `1h`）；每个设备+点位每桶保留最后一条，桶边界按 UTC 纪元对齐 |
| `limit` | 100 | 1..1000 |
| `cursor` | — | 上一页响应里的 `nextCursor` |

`interval` 写坏时一律 400 `request.invalid_parameter`，不静默当成「不降采样」：格式不是
duration（如 `abc`）由端点把 `FormatException` 翻译成 400；时长为零或负（如 `0s`）由
「必须大于零」的守卫拒掉——放行的话降采样里 `ticks / intervalTicks` 会除零，冒成 500
`internal.error`。两种误报都会让「参数写错」看起来像网关自己出故障（见
`contract/history_rejects_invalid_interval`）。

响应与列表端点一致：

```json
{
  "items": [
    {
      "device": "plc-01", "point": "temp",
      "value": { "type": "float64", "num": 77.5 },
      "quality": "good", "unit": "°C",
      "collectedAt": "2026-11-05T09:15:20.004Z", "seq": 1024
    }
  ],
  "nextCursor": "Mg==",
  "total": 42
}
```

- 数据源是 `storage.journal` 的 NDJSON；没开 journal 时返回空页而不是 404。
- 顺序固定为 `collectedAt` 升序，再按设备/点位/序号排序；journal 只追加，
  因此分页游标在查询期间是稳定的。
- 同一 `(device, point, collectedAt, seq)` 只返回一次：Outbox 是至少一次投递，重放会写出重复行。
  键里带采集时间而不能只用序号：序号是 `PointCache` 的内存计数器，进程重启或设备被热更新
  重建后从 1 重新开始，而 journal 跨重启追加 —— 只按序号去重会把重启后的真实样本当成重放吞掉，
  表现为「设备重启一次，之后的历史再也查不出来」。重放写出的是同一行，连时间也相同，
  因此带上时间既能去重也不会误杀。
- 掉电留下的半行会跳过，不影响同文件里其它样本。
- 读取分两段：先用字节扫描只取「时间 + 设备 + 点位 + 序号」，做过滤、去重与选桶；
  扫描结束后按文件偏移回读胜出行，才做完整 JSON 解析。所以 `interval` 降采样时
  只解析最终返回的那几万条，而不是全部百万行。
- 性能（本机 16 核 / 14 GB，Release，100 万行 / 152 MB 单文件）：
  全范围 + `5m` 降采样约 1.0–1.3 s，单设备 + `1m` 降采样约 0.4 s，最近 30 分钟约 0.3 s；
  不降采样返回 100 万行原始样本约 5–8 s（受限于输出规模本身）。
  仍建议用 `from`/`to` 收窄窗口。
- 首版没有时间索引：每次查询都从头扫文件。`total` 是过滤并降采样后的总数；
  保留策略跟随 journal 文件生命周期，暂不自动清理。数据量再上一个量级应换时序库，
  接口形状不需要变。

### 审计

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/audit` | 按条件查询审计记录，最新在前 |
| GET | `/api/v1/audit/export` | 同样条件导出 NDJSON 附件 |

查询参数（两个端点一致）：

| 参数 | 默认 | 说明 |
|---|---|---|
| `from` / `to` | `to - 24h` / 现在 | ISO-8601；带偏移自动转 UTC，不带偏移按 UTC 解释 |
| `action` | 全部 | 动作名，精确匹配（如 `config.apply`、`point.write`） |
| `actor` | 全部 | 执行者：账号 id、`api-token`（静态令牌）或 `anonymous`（认证失败） |
| `result` | 全部 | `ok` / `failed` / `denied` |
| `target` | 全部 | 目标：`device/point`、配置版本、被拒的路径等 |
| `limit` | 查询 100 / 导出 5000 | 查询上限 1000，导出上限 100000 |
| `cursor` | — | 上一页响应里的 `nextCursor` |

响应与列表端点一致：

```json
{
  "items": [
    {
      "seq": 42,
      "at": "2026-11-08T14:38:16.123Z",
      "action": "point.write",
      "result": "failed",
      "actor": "zhangsan",
      "source": "rest",
      "remote": "127.0.0.1",
      "requestId": "req-e2e28d3f4f30444e",
      "target": "plc-01/temp",
      "detail": {
        "device": "plc-01", "point": "temp",
        "value": { "type": "float64", "num": 77.5 },
        "oldValue": { "type": "float64", "num": 76.9 },
        "confirm": true, "quality": "uncertain",
        "error": "verify.mismatch: wrote 77.5, read 76.9", "verified": false
      }
    }
  ],
  "nextCursor": "MQ==",
  "total": 128
}
```

记录的内容：

- `config.apply` / `config.rollback` / `config.import` / `config.points_import` /
  `config.template_instantiate`（成功与失败都记，`target` 是提交后的版本）；
- `config.export` 只在 `?redact=false` 时记：导出未脱敏配置会把凭据引用带出机器；
- `point.write` 逐条记录（批量写产生多条），带 `oldValue`、`newValue`、质量与失败原因；
- REST 命令与 MQTT 下行命令各自记录（`source` 分别是 `rest` / `mqtt`）；
- `auth.failed`：401 也会留痕，`actor` 固定为 `anonymous`，同一来源 IP 30 秒内去重
  ——审计回答「谁在被拒绝」，不是把扫描器的每个请求都写成一条磁盘记录；
- `auth.login`（成功与失败）、`auth.logout`、`auth.password_changed`：登录失败记用户名
  与失败原因，**不记口令**；
- `auth.forbidden`：已认证但缺少权限，按「账号 + 路径」30 秒去重，`details` 带
  `permission` 与 `role`——它是「角色配错了」还是「有人在点不该点的按钮」的唯一线索
  （去重本身由 `contract/forbidden_audit_dedupes_by_actor_and_path` 钉住：同一账号同一路径连发两次只留一条、
  另一条路径各自留一条——删掉去重会留下 3 条刷满磁盘，key 退化成只按账号会把换路径的拒绝吞成 1 条；
  `role`/`permission` 字段由 `contract/forbidden_audit_record_carries_role_and_permission` 钉住）；
- `user.create` / `user.update` / `user.reset_password` / `user.delete`：账号变更本身必须留痕；
- `audit.export`：导出动作本身也记一条，谁在什么时候把审计拿走和内容同等重要。

行为约定：

- 存储是 `storage.audit.directory` 下的 NDJSON（默认 `data/audit/`），一行一条，可直接
  `jq` / `grep`；按天与按大小（`maxBytes`）切分，最多保留 `retain` 份。
- 每条写入后立即 flush 到磁盘；进程被 `kill -9` 时最后半行会在查询时跳过，不影响其它记录。
- 重启后 `seq` 从最新文件的最后一条继续，不会回退；旧记录仍可查询。
- 审计写失败（磁盘满、权限错）**不阻断**业务：口头告警一次，指标
  `uic_audit_write_failures` 非零，审计进入降级直到进程重启。这条指标由
  `contract/audit_write_failures_metric_reports_degradation` 端到端钉住：把审计目录指到一个
  已存在的普通文件（`CreateDirectory` 必然失败）后走一次会留痕的 REST 写入，业务仍返回 200，
  而 `/api/v1/metrics` 的 `uic_audit_write_failures` 必须 `>= 1`（写死成 0 则看板永远显示健康）。
- `actor` 是真实的账号 id；静态 API Token 记为 `api-token`，认证失败记为 `anonymous`。
  `source` 区分 `rest` / `mqtt`，MQTT 命令当前没有身份，同为 `anonymous`。
- 查询是全量扫描文件后过滤（按文件名日期先做一次粗筛），适合「最近几天」的量级；
  需要长期归档时应把文件转到外部存储。
- 审计是「最新在前」，游标是一个偏移量。偏移量分页在**写入并发时并不稳定**：翻页期间
  每落一条新记录，整列就向后移一位，用 `nextCursor` 连续翻会重复看到边界那条、漏掉中间那条。
  这与历史查询不同（历史按 `collectedAt` 升序、journal 只追加，游标天然稳定）。
  需要「不重不漏」地导全量审计时走 `export` 一次性导出，而不是翻页。

### 配置

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/config` | 当前配置（口令类字段脱敏为 `***`） |
| GET | `/api/v1/config/versions` | 版本列表 |
| GET | `/api/v1/config/versions/{id}` | 某个版本的完整内容 |
| GET | `/api/v1/config/diff?from=&to=` | 两个版本的语义差异（凭据字段的值同样脱敏为 `***`） |
| POST | `/api/v1/config/validate` | 校验，返回 `valid` + `problems[]` |
| POST | `/api/v1/config/apply` | 提交并热更新 |
| POST | `/api/v1/config/rollback` | 回滚到指定版本 |
| GET | `/api/v1/config/export?redact=false` | 导出当前配置（默认脱敏） |
| POST | `/api/v1/config/import?apply=true` | 导入配置（默认只校验与预览） |

`GET /api/v1/config/diff` 的 `from` 必填、`to` 可省。缺 `from` 时返回 400
`request.missing_parameter`（**不是** 404「版本不存在」——不拦下来会一路走到
`LoadVersion(null)`，运维会误以为自己版本号记错了，实际只是忘了带参数）；省略 `to` 时
默认取**当前生效版本**，所以「刚 apply 改了什么」无需先查一次当前版本号。这两条语义由
`contract/config_diff_requires_from_and_defaults_to_current` 钉住（缺 `from` → 400 + 码；
省 `to` → 响应里的 `to` 指向刚 apply 生效的新版本）。

`GET /api/v1/config/versions` 返回版本列表，每项含 `id`、`createdAt`、`comment`、`size`（字节数）
与 `current`——`current` 标出**当前生效**的那一版（只有一个为 `true`）。控制台配置页据此给当前版本
打「当前」芯片、并只对非当前版本显示「回滚」按钮：标记写死成 `true` 会让回滚入口全部消失，写死成
`false` 会让运营员把配置「回滚」到正在跑的那一版、白白触发一次热更新。这条标记由
`contract/version_list_marks_the_current_one` 钉住（恰好一版为真 + 指向 apply 后生效的版本号，
两处分别扰动）。

`GET /api/v1/config/versions/{id}` 返回该版本的**完整内容**（`{ version, config }`，`config` 与
其它配置端点一样脱敏）。它必须按 id 取回那个历史版本，而不是顺手返回当前生效配置——控制台
「查看/对比历史版本」靠它，静默返回当前配置会让运维以为在看旧版、实际看到正在跑的那版。
这条成功路径由 `contract/version_content_loads_the_requested_historical_config` 钉住：造两版后
分别按 id 取回，旧版得旧内容、新版得新内容、`version` 回显请求 id，三处分别扰动。

`validate` 的语义刻意是「永远返回 200 + 问题清单」：

```json
{ "valid": false, "problems": ["site: must match ^[a-z][a-z0-9-]{1,31}$"] }
```

只有**请求体整体不是 JSON** 时才返回 422（那已经不是「配置写得不对」而是「调用方式不对」）。

请求体是 JSON 但根节点不是对象（例如 `[]`、`123`、`"x"`）时，按「配置必须是一个 JSON 对象」处理：
`validate` 仍是 200 + `valid:false` + 一条 `$: expected an object` 的问题；
`import` 与 `apply` 则是 422 `config.invalid`（它们对「连迁移都做不了」的请求体直接拒绝，
与 `schemaVersion` 高于本版本时的处置一致）——**都不是** 500。识别 `{ "config": ... }`
信封要先看根节点类型，`JsonElement.TryGetProperty` 在非对象上会抛裸异常，冒到最外层兜底 catch
就成了 500 `internal.error`，把「请求体形状写错」误报成网关故障（见
`contract/config_non_object_body_is_client_error`）。

配置内容里的任何非法——包括 v0 旧字段被写成非字符串（`server.listen` 为数字、
`token` 为对象）——都走「问题清单」语义：`validate` 返回 200 + `valid:false`，
`apply` 抛 422 `config.invalid`。迁移链遇到形状不符会归为配置错误，
绝不冒成 500（500 专指网关自身故障，把客户端配置错误渲染成网关崩溃会误触发告警）。

`validate` 与 `apply` 走同一条还原路径：提交值里的 `"***"` 先换回当前引用，再校验。
凭据字段另外检查「引用是否真的可解析」（环境变量存在、文件可读、密文能解开），
所以「validate 通过、apply 失败」不会出现。

`apply` 与 `rollback` 则相反：任何问题都抛 422，`details` 里是逐条 `{path, message}`。
凭据是明文时同样 422，`code` 为 `config.invalid`，`path` 指向 `northbound.rest.token`
或 `northbound.mqtt.password`。

驱动引用也在这一层被拒：`channel.protocol` 必须对应一个**已注册**的驱动，
否则整份配置不生效，`details` 指向 `channels[x].protocol`。校验器拿不到驱动注册表，
所以这条在应用前由调度器预检；它发生在任何设备被卸载之前，因此被拒的 apply
不会留下「旧设备已拆、新设备建不出」的半应用状态——运行态与配置版本仍然一致，
在跑的设备继续采集。

```json
{
  "version": "v6d22485a2e6d",
  "applied": true,
  "changed": { "devicesAdded": 0, "devicesModified": 1, "devicesRemoved": 0,
               "pointsAdded": 2, "pointsModified": 0, "pointsRemoved": 0 },
  "restartedDevices": ["meter-1"],
  "durationMs": 143
}
```

`apply` 只重启受影响的设备 —— 这是热更新能用在产线上的前提。

**脱敏占位符的往返语义**：`apply` 与 `import` 接受「读回来、改一处、再提交」的配置。
提交值里位于凭据字段的 `"***"` 会被还原成当前配置中
**同路径的引用**（`${env:...}` / `enc:v1:...`，而不是明文）。凭据字段是一份唯一清单：
`token` / `password` / `secret` / `certificatePassword`——读侧脱敏与这里共用它，
不要按「key 名里有没有 `password`」去猜（PFX 口令的 key 是组合词，按字面匹配会两侧同时漏掉），
因此改设备名或加点位不会把凭据覆盖成字面量 `***`，也不会把明文写回文件。
若当前配置里没有对应值，占位符保持原样交给校验；显式提交空串仍表示清空该凭据。
配置差异（`/config/diff`）只保留「哪个字段变了」，凭据字段的前后值同样显示为 `***`。

### 导出与导入

`GET /api/v1/config/export` 默认脱敏（凭据字段 → `***`，清单见上）；
`?redact=false` 导出的是配置文件里的**原值**——也就是引用本身，明文从来不在磁盘上。

`POST /api/v1/config/import` 默认只做「迁移 + 校验 + 预览」，加 `?apply=true` 才落盘。
响应里的 `migrations` 列出实际执行的升级项，例如：

```json
{ "valid": true, "applied": false,
  "migrations": ["v0.server.listen -> northbound.rest.listen",
                 "v0.northbound.mqtt.broker -> host/port"],
  "config": { ... }, "problems": [] }
```

- `schemaVersion` 小于当前版本时自动升级；
- 大于当前版本时直接拒绝：不能「猜」新字段的语义，猜错会静默丢配置；
- 升级项必须回显：静默改写比拒绝更难排查。

### 命令

`POST /api/v1/commands`：

```json
{ "action": "driver.restart", "params": { "device": "meter-1" }, "confirm": true }
```

| `action` | 参数 | 说明 |
|---|---|---|
| `driver.restart` | `device` | 重启单台设备的 actor（重新建链） |
| `device.selftest` | `device` | 探活 + 读一个点，返回是否通过 |
| `outbox.flush` | `sink?` | 立即冲刷一轮队列；给 `sink` 时只推那一条通道 |
| `outbox.drop` | `sink`, `before` | 需要 `confirm: true`；本版本明确返回未实现 |
| `config.rollback` | `version` | 等价于配置回滚端点 |
| `log.level` | `level` | 动态调整日志级别 |
| `diag.bundle` | — | 生成诊断包，返回落盘路径 |

`outbox.flush` 带 `sink` 是为了「只补 MQTT 不补 journal」：不同 sink 有独立的位点，
全量冲刷会把本来不需要重投的分区也推一遍。指定不存在的 sink 返回错误而不是静默成功 ——
操作员会据此判断积压是否真的清空了。`Outbox.FlushAsync` 对未注册的 sink 抛
`KeyNotFoundException`，REST 中间件兜底成 404；由 `contract/outbox_flush_unknown_sink_is_an_error`
钉住（此前 outbox.flush 用例只传合法 sink `mqtt`，从不传未知 sink：把「未注册就抛」改成静默
返回，运维敲错一个字母会看到 200 `outbox flushed for 'ghsot'`、以为积压清了，实际一条都没推走）。

`outbox.drop` 是命令表里**唯一「本版本明确返回未实现」**的动作：它需要 `confirm: true`，
带确认后返回 **200 + `ok:false` + 一句解释**，而不是 404/500，也不是 `ok:true`。这三点由
`contract/outbox_drop_reports_not_implemented_instead_of_silent_success` 钉住——为什么必须钉：
若把 `ok` 改成 `true`（或把 detail 换成「dropped」这类成功口吻），运维清积压时会看到一个「成功」，
以为待投递数据已经丢掉、停止排查，实际一条都没动；这与 `outbox.flush` 未知 sink 的「假成功」是
同一类陷阱。`command_requires_confirm_for_destructive_actions` 只覆盖了 `confirm:false` 被 400 拦下
那一半，`confirm:true` 走到 `false` 分支这条路此前零断言。

`diag.bundle` 与 `GET /api/v1/diagnostics/bundle` 共用同一份构建逻辑，
区别只是前者把 zip 写到 `{dataDir}/diagnostics/` 并返回路径：
现场排障时容器可能随时被替换，操作员需要能在下一次重启前把文件拷走。
这条「真的落盘到 `dataDir/diagnostics`、返回的路径可打开且含 `manifest.json`」由
`contract/diag_bundle_command_writes_a_real_zip_under_data_dir` 打真实命令钉住——既有
`mqtt/command_diag_bundle_is_whitelisted` 用的是 stub control（只回 `ok=true` 与一个写死的假路径），
`contract/diagnostics_bundle_carries_the_four_parts` 打的是 GET 端点拿字节流，都不经过
`GenerateDiagnosticsAsync` 的落盘分支：把它改成写临时目录、返回不存在的路径、或落一个空 zip，
两条既有用例都不会失败，而现场恰恰靠这个磁盘文件在容器被替换前拷走。

### 诊断

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/logs` | 环形缓冲日志，按 `level` / `device` / `limit` 过滤 |
| GET | `/api/v1/diagnostics/bundle` | 打包配置、日志、指标、环境信息（zip） |
| GET | `/api/v1/diagnostics/network` | 通道连通性检查 |

日志默认是内存里的环形缓冲（默认 2000 条），进程重启即清空 —— 边缘设备上「翻日志」
是最常见的排障动作，但没人愿意为此部署一套日志系统。需要留档时在配置里打开
`logging.file.enabled`，即可额外得到按大小轮转的 JSON 行文件（见
[configuration.md](configuration.md#logging)）。

`/api/v1/logs` 的三个过滤参数由 `contract/logs_endpoint_filters_by_level_and_device` 逐条钉住
（此前该端点零 HTTP 覆盖，provider 级用例也从未测过 `level`）：`level` 是**最低级别**而非精确
匹配（`warning` 放行 Warning 与更高的 Error，排除更低的 Information）；`device` 精确匹配、排除
别的设备；`limit` 截断且默认 200。用两台设备播种可区分的级别/消息，六条断言各对应一处独立
分支——设备过滤（删后 `<2>, got <4>`）、按时间倒序（改最旧在前 → 首条变成 `alpha-info`）、
`level` 字段透传（错误地取自 category → `expected <"Warning">, got <"uic.test">`）、`level` 最低
级别过滤（删后 `<1>, got <2>`）、`level` 是下界而非精确匹配（改成精确匹配 → `<2>, got <1>`）、
`limit` 截断（忽略后 `<1>, got <2>`），六处分别扰动、恢复后 PASS。过滤失效会返回一堆别的设备
或更低级别的噪声，把一条本该一眼定位的报错埋进几百行里。

`/api/v1/diagnostics/network?device=<id>` 对指定设备检查其**通道**的连通性，按传输分两支：
`tcp` 走 DNS 解析 + 一次 TCP 连接（响应里是 `dnsOk` / `tcpOk`，失败时附带 `dnsError` /
`tcpError`）；`serial` 则检查配置里的端口路径是否存在（响应里是 `port` 路径 + `exists`
布尔）。serial 这一支是**纯文件系统判断**（`exists = !string.IsNullOrEmpty(port) && File.Exists(port)`），
不依赖网络、可在本机稳定断言，由 `contract/diagnostics_network_checks_serial_port_existence`
钉住——真实临时文件报 `exists=true`、从未创建的路径报 `exists=false`，把 `File.Exists` 删掉
或改成常量都会 FAIL。tcp 这一支同样能在本机确定地钉住，不依赖外网：`dnsOk` 与 `tcpOk`
各有「成功 / 失败」两侧，由 `contract/diagnostics_network_checks_tcp_dns_and_connect` 用
**回环 + 真实监听器 + 必然解析失败的主机名**造出——`127.0.0.1`（IP 字面量，解析不查 DNS）
对上真实监听的端口 → `dnsOk=true`、`tcpOk=true`；先绑定再释放的端口 → `tcpOk=false`
（连接被拒）；单个超长标签的非法主机名 → `dnsOk=false`（解析器当场判 `label too long`）。
四条断言各绑一处独立表达式，把任一侧写成常量都会被另一侧抓出来。

## SSE

`GET /api/v1/stream?points=meter-1/voltage,meter-2/*&quality=good&heartbeat=15`

| 参数 | 说明 |
|---|---|
| `points` | 逗号分隔的 `device/point` 模式；两段都支持 `*`（`meter-2/*`、`*/voltage`）；省略表示全部 |
| `quality` | 只推送指定质量（`good` / `timeout` …）。未知值返回 400，见下 |
| `heartbeat` | 心跳间隔秒数，1..300，默认 15 |

分隔符是 `/` 而不是 `.`：设备与点位 id 都允许包含点（`^[a-z0-9][a-z0-9._-]{0,63}$`），
用点分隔时 `meter-1.v2` 这种设备名和「设备 + 点位」无法区分，只能整串当成设备名去比，
永远匹配不上。写错分隔符不会报错——流照样建立、`hello` 照样来，只是永远没有样本，
所以客户端要拿 `hello` 里的 `filters` 回显核对订阅表达式是否被原样接受。

`quality` 写错则相反：未知质量码在建流之前就返回 400 `request.invalid_parameter`，
响应里列出全部合法值（`good` / `uncertain` / `stale` / `bad` / `timeout` / `comm_error` /
`address_error` / `not_connected` / `disabled`）。允许它建流的话，得到的是一条
hello 正常、心跳正常、永不出一帧的空流——客户端无法区分「过滤写错了」与「设备没数据」。

事件类型：

| `event` | 何时发 | 载荷 |
|---|---|---|
| `hello` | 连接建立后立刻 | `{server, apiVersion, heartbeatSeconds, filters}` |
| `sample` | 有越过死区的变化 | `SampleDto` |
| `quality` | 质量码发生变化 | `{device, point, from, to, at}` |
| `heartbeat` | 空闲到间隔 | `{ts}` |

- 每条事件都有 `id`（`device:point:seq`），可用于客户端去重；
  断线重连从当前时刻开始，服务端不重放历史——重连后先拉一次
  `/api/v1/points` 补齐快照，再看增量；
- 每条连接一个**有界队列**（容量 1000 条事件）：客户端读得慢时**丢最旧、留最新**，
  绝不会因为某一个慢客户端把采集主链路堵住，也不会让它占的内存随采集速率增长。
  因此恢复读取的客户端看到的是**当前状态附近**的事件而不是一段积压的旧数据；
  队列满时被丢掉的事件不会补发——要完整历史请查 journal，不要指望事件流；
- 最多 50 条并发流，超了返回 429；
- 响应头带 `Cache-Control: no-transform` 与 `X-Accel-Buffering: no`，
  否则反向代理会缓冲住事件，表现为「数据不动」。

## MQTT

实现 3.1.1 的发布与订阅（QoS 0/1，无 QoS2）。

| 主题 | 载荷 | 保留 |
|---|---|---|
| `{prefix}/{site}/{device}/{point}/value` | `SampleDto` JSON，额外注入 `schemaVersion: 1` | 按 `retain` |
| `{prefix}/{site}/{device}/$state` | `{schemaVersion, state, previous, at, error}` | 是 |
| `{prefix}/{site}/$birth` | `{schemaVersion, online: true, startedAt}` | 是 |
| `{prefix}/{site}/$death` | `{schemaVersion, online: false}` | 是 |

- 值主题由 `northbound.mqtt.topic` 模板决定，必须含 `{device}` 与 `{point}`；
- `$state` 在设备运行态变化时发一次，`$birth` 在每次连上（含重连）后补发，
  因为 broker 重启会清空 retained；
- 设备被热更新删掉时，往它的 `$state` 主题发一个**空载荷 + retained**把保留消息清掉，
  并在后续重连中不再补发：retained 是 broker 上的副本，只删内存里的记录，
  新订阅者仍会读到一台配置里已经不存在的设备的「最后状态」；
- 停机时发 `$death` 并把遗嘱（LWT）也指向它，这样「进程被 kill」与「正常退出」
  在订阅端看起来一致；
- 投递失败直接抛给 `Outbox` 保留位点重试 —— 这一层只负责「发出去并拿到 PUBACK」，不负责「不丢」；
  逐条发布、把「本批实际送达到哪一条」报回队列（正常返回末条 id，中途断连抛 `PartialDeliveryException`），
  这样发到一半 broker 掉线时，已发到对端的记录不会被整批重发；
- QoS1 的发布只有收到 PUBACK 才返回，3 s 内等不到就抛 `TimeoutException`；
  QoS0 发完即返回（丢一条不会卡住位点），因此对可靠性有要求的现场必须用 QoS1；
- 连接空闲时按 keepalive 的一半发 PINGREQ：只声明 keepalive 而不发心跳，
  broker 会在 1.5×keepalive 后单方面断开，表现为「没有数据时定时重连」；
- TLS 是独立开关（`northbound.mqtt.tls`）：打开后校验 Broker 证书链与主机名，
  自签 Broker 用 `caFile` 指定信任根；`insecureSkipVerify` 只用于联调，启动会告警。
  不内置 WebSocket，也不校验客户端证书；配置校验阶段会拒绝 `qos=2`，
  避免「以为支持其实没有」。

### 下行命令（可选）

`northbound.mqtt.commands` 打开后，客户端订阅 `commandTopic`
（默认 `{prefix}/{site}/$command`）。订阅在建立连接时登记，**每次重连都会重新订阅**：
Broker 重启或 ACL 变更后不需要人工重启网关。订阅被 Broker 拒绝时只记录错误，
数据通道继续工作——命令通道失效不应该把整条链路拖进重连循环。

请求：

```json
{"id": "9f1c", "action": "driver.restart", "params": {"device": "d1"}, "confirm": false}
```

| 字段 | 必填 | 说明 |
|---|---|---|
| `id` | 是 | 幂等键；也接受 `idempotencyKey` |
| `action` | 是 | 见下方允许列表 |
| `params` | 否 | 字符串键值对，与 REST 的 `params` 同义 |
| `confirm` | 否 | 与 REST 相同的确认语义（本通道上不会用到需要确认的动作） |

结果发到 `commandResultTopic`（默认 `{prefix}/{site}/$command/result`），
**成功和失败都发**——只回成功的通道会让操作员分不清「没执行」和「结果丢了」：

```json
{"schemaVersion":1,"id":"9f1c","action":"driver.restart","ok":true,
 "detail":"device 'd1' restarted","replayed":false,"at":"2026-11-05T...","site":"plant-a"}
```

失败时多一个 `error` 对象，`code` 与 REST 错误信封同源：

```json
{"schemaVersion":1,"id":"9f1c","action":"config.rollback","ok":false,
 "replayed":false,"at":"...","site":"plant-a",
 "error":{"code":"command.forbidden","message":"command 'config.rollback' is not allowed on this channel"}}
```

- 允许的动作：`driver.restart`、`device.selftest`、`outbox.flush`、`log.level`、`diag.bundle`；
- `config.rollback` 与 `outbox.drop` 固定返回 `command.forbidden`：这一版 MQTT
  命令没有用户身份（TLS 只保护链路），切换整份配置与丢弃队列必须留在可挂
  Bearer Token 的 REST 上；
- 同一 `id` 在 **5 分钟窗口**内重复到达时不再执行，直接重放首次结果并标
  `replayed:true`。重连与人工重投都可能造成重复；
- 入站 QoS1 在入队后立即回 PUBACK，执行在独立 worker 上串行进行，不会堵住
  读循环与心跳。进程在「已确认、未执行完」之间崩溃仍会丢命令——这一版没有持久会话，
  需要严格语义时请用 REST 的幂等键 + 结果查询。

## OPC UA

```
Objects
 └── UIC                        Folder
      └── {site}                Folder
           └── {device}         Object（DeviceType，DisplayName 取设备名）
                ├── _state      String：运行态（collecting / degraded / faulted …）
                ├── _quality    String：设备整体质量
                └── {point}     Variable：类型按点位映射
```

- NodeId 是**字符串**：`ns=2;s={site}.{device}.{point}`。配置迭代、服务重启后保持稳定，
  SCADA 侧的绑定不会因为标识漂移集体失效；
- 值来自点位缓存，与 REST/MQTT 看到的是同一份最后已知值，客户端订阅不会触发额外采集；
- 读取时同时返回 `StatusCode`（质量映射到 OPC UA 状态码）与源时间戳；
- 写入走调度器，与 REST 写入是同一条路径，串行化与超时语义完全一致；
- 匿名只读默认开启、匿名写默认关闭；本版本只支持 `SecurityPolicy.None`。

订阅：点位节点按缓存变化推送 DataChange 通知，发布间隔由客户端决定（推荐 100–1000 ms）。
