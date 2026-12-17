# 子项目 · 欧姆龙 CIP（NJ/NX）驱动设计

## 0. 背景与目标

`plc-vendor-gap-assessment.md` 把「欧姆龙 CIP」与「欧姆龙 Connected CIP」两页列为 A 档缺口
（同帧换表/换编码，成本最低）。两页对应的是**同一份 EtherNet/IP + CIP 栈**的两种传输：

- **非连接式 CIP 标签（NJ/NX）**：走 SendRRData（unconnected）的 ReadTag/WriteTag。
- **Connected CIP（Class 3）**：走 ForwardOpen/LargeForwardOpen + SendUnitData。

本仓库 `ethernet-ip-cip` 已实现完整 CIP 栈：封装（24B 头）、RegisterSession、SendRRData/
SendUnitData、ForwardOpen/LargeForwardOpen、ReadTag/WriteTag/分片/MultipleService、路径段编码
（`0x91` 符号段）、类型码表、状态分类、内置从站。欧姆龙 NJ/NX **复用同一栈**——它用的就是
标准 CIP 符号标签（Sysmac Studio 的变量名，与 ControlLogix 同走 Tag Server 的 `0x91` 段）。

**目标**：新增协议名 `omron-cip`（设备标签 `dialect: omron`），复用 `Uic.Codec.EipCip` 全部帧层，
只补欧姆龙差异：标签模式、单标签字节上限、UDT 拒绝、Connected 传输。

**非目标**：欧姆龙 FINS（已有 `fins`，独立协议）；NJ/NX 的用户自定义结构体（UDT）读写；
欧姆龙专用数组类型码（0xD1 BOOL 数组等）——v1 一律按「N 个标量」读，不依赖厂商数组类型码；
跨网络层路由。

## 1. 协议口径

### 1.1 复用（零改动）

| 层 | 复用对象 |
|---|---|
| 封装 | `EipEncap`（24B 头、SendRRData/SendUnitData、ForwardOpen/LargeForwardOpen） |
| 会话 | `EipSession`（RegisterSession/UnRegisterSession） |
| 报文 | `CipMessage`（ReadTag/WriteTag/分片/MultipleService/MaskedWrite）、`CipPath`（符号段/逻辑段/位段） |
| 类型 | `CipTypes`（标准 CIP elementary 类型码 0xC1..0xCB）、`CipStatus`（状态分类） |
| 驱动 | `EipCipDaq` 的会话管理、收发、批量打包、分片、`.bit` 读改写、探活 |
| 从站 | `EipSlaveHandler`（标签字典，与方言无关——`0x91` 段还原成点号标签名，欧姆龙标签照常命中） |

### 1.2 欧姆龙差异（本设计新增）

1. **标签模式**（NJ/NX Sysmac 变量，全部走 `0x91` 符号段，与 ControlLogix 同形）：
   - GVL 全局变量：`GVL.VariableName`（点号分隔，与 ControlLogix 结构成员同形）。
   - 无前缀全局变量（任务私有/全局）：`VariableName`（单段标识符）。
   - POU 变量：`Program.POUName.VariableName`（多段点号）。
   - 数组：`VariableName[n]`（单维，从元素 0 起读 n 个）。
   - 结构体成员：`VariableName.Member`（点号段）。
   - **拒绝**：多维数组 `VariableName[0,1]`（v1 不支持，明确报错而不是静默按单维解析）。

2. **单标签字节上限**（与 `ethernet-ip-cip` 的元素上限 500 不同）：
   - 读 ≤ **1000 字节**、写 ≤ **1444 字节**（按项目缺口评估的保守口径，可由设备标签覆盖）。
   - 换算成元素上限：`maxElements = maxBytes / CipTypes.SizeOf(元素类型)`。发帧前按点位元素类型
     校验，超限在组帧前拦下、逐点标坏，不连累同名好点。

3. **UDT（结构体）拒绝**：NJ/NX 的用户自定义结构体不走 Logix 的模板对象（Class 0x6C）。
   `DataType.None`（结构体）读/写在组帧前拒绝并点名「Omron UDT struct read/write is not supported
   in v1」，不假装能读。

4. **STRING 拒绝**：与 `ethernet-ip-cip` v1 一致，STRING 是结构体，明确拒绝。

5. **Connected 传输**：设备标签 `transport: connected` 走 LargeForwardOpen(5B) + SendUnitData，
   覆盖「Connected CIP」页；缺省 `unconnected` 走 SendRRData，覆盖「非连接式」页。两条路径
   驱动已支持，无需新帧。

### 1.3 地址语法

```
omron-cip 的 addressName（dialect=omron）：
  Variable              单段标识符（无前缀全局变量 / GVL 名省略时）
  GVL.Variable          GVL 全局变量
  Program.POU.Member    POU 变量
  Var[n]                单维数组，从元素 0 起 n 个
  Var.Member            结构体成员（点号段，末段纯数字按位段）
```

`PointRef.DataType` 决定 CIP 类型码（与 `ethernet-ip-cip` 一致，`addressName` 不带类型）；
类型与 tag 不匹配在组帧前报 `address` 错。bool 点走 CIP BOOL 直接读写（不需 `.bit` 后缀，
但 `Var.0` 位段也支持，与 ControlLogix 同形）。

## 2. 驱动行为

- `OnAsync`：建 TCP、RegisterSession、探活走 Identity 的 GetAttributesAll（标准 CIP 对象，
  欧姆龙同样响应）；`Connected` 时先 LargeForwardOpen。
- `ReadAsync`：逐点解析 → 按字节上限校验 → 同标签合并 → MultipleService 批量/单读 → 分片
  （超协商包）。逐点失败粒度沿用 `ethernet-ip-cip`。
- `WriteAsync`：WriteTag；位写走 0x4E MaskedWrite；超字节上限走 WriteTagFragmented。
- 断线重连、`GetStatus`、单例键（`EipCipBasics` 摊平 + `DeviceId`）全部沿用。

## 3. 进程内从站（回环用）

- `uic sim` 的 `ethernet-ip-cip` 从站（TCP 44818）同时承载 `omron-cip` 回环：从站是标签字典，
  `0x91` 段还原成点号标签名，欧姆龙标签（`GVL.Velocity` 等）照常命中。
- 回环测试用真 TCP + 真驱动，不用 mock 传输（与 MC/EIP 回环同纪律）。

## 4. 错误处理与边界

| 场景 | 处理 |
|---|---|
| 多维数组 `Var[0,1]` | Address 错，消息点名「multi-dimensional array not supported in v1」 |
| UDT 结构体读/写（`DataType.None`） | Unsupported，点名「Omron UDT struct … not supported in v1」 |
| STRING | Unsupported（沿用 v1） |
| 读/写超字节上限 | Address 错，消息带「exceeds Omron single-tag limit (read 1000B / write 1444B)」 |
| 未知标签 | 从站回 0x05 → Address（沿用 `CipStatus`） |
| 子命令/服务不支持 | 0x08 → Unsupported |

## 5. 测试纪律

- 每处新增断言做独立扰动验证（改坏 → 只跑相关用例确认 FAIL → 还原，sha256 校验）。
- build 退出码 0。
- 用例只增不删；`ContractTests` 协议数 25 → 26。
- 帧布局/类型码对照 CIP Vol 1 与欧姆龙 NJ 手册逐字节确认；未确认区域明确拒绝。

## 6. 交付物清单

1. `Uic.Codec.EipCip`：`omron` 方言解析（`OmronCipAddress`）、`OmronCipConstants`（字节上限）、
   `EipDialect.Omron`（如需）。
2. `Uic.Driver.EipCip`：`EipCipBasics` 补 `ProtocolName`/`MaxReadBytes`/`MaxWriteBytes`/
   `SupportsStructTemplates` 与 `omron` 方言解析；`EipCipDaq` 协议名走实例、字节上限校验、
   UDT 拒绝；`OmronCipFactory`；`Program.cs` 注册。
3. 测试：`OmronCipAddressTests`（标签模式 + 多维拒绝）、`OmronCipCodecTests`（黄金帧）、
   `OmronCipLoopbackTests`（真 TCP + 从站，含 Connected）、`ContractTests`（26）。
4. 文档：7 份同步（协议数 25→26、两页 ❌→✅、A 档计数）。
