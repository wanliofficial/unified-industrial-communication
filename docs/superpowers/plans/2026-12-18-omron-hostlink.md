# 欧姆龙 Host Link 实施计划

5 个任务，每任务独立扰动验证，build 退出 0，一任务一中文提交，不 push。

## 任务 1：codec 层 — ASCII 外壳 + FA + C-mode

文件：`src/Uic.Codec.HostLink/`（新建）
- `HostLinkConstants.cs`：`ProtocolName="omron-hostlink"`、起始符/终止符、`MaxUnit=31`、
  `MaxWait=15`、`MaxCommandChars=1114`、`MaxResponseChars=1115`、`MaxCModeWords=30`。
- `HostLinkFcs.cs`：从 `@` 起逐 ASCII 字符异或，两位大写十六进制；拒绝非 ASCII 字符。
- `HostLinkFrame.cs`：`Build(body)` 追加 FCS + `*CR`；`ParseResponse(frame)` 校验起始符、
  终止符、FCS 并拆出 unit/头代码/正文（最短合法响应 10 字符）。
- `HostLinkFins.cs`：`BuildRequest(unit, wait, finsFrame)`；`ParseResponseText(text)`
  按奇偶性去掉 1/2 位等待回显，解出裸 FINS 帧。
- `HostLinkCMode.cs`：CIO/DM 区表与范围；`BuildRead/BuildWrite`（4 位十进制地址与字数）；
  `ParseResponse`（结束码 + 高字节先的字）；`Classify/Describe` 结束码映射。

`src/Uic.Codec.Fins/FinsMessage.cs`：
- 抽出网络帧与直连帧共用的 `BuildBody` / `ValidateWritePayload`；
- 新增 `BuildDirectMemoryAreaRead/Write`（4 字节头 ICF/DA2/SA2/SID）与
  `ParseDirectResponse`（校验响应位、SID、命令码、结束码与数据长度）。

黄金帧：FA 读 `@00FA00000000101018200640000017F*`、FA 写 `...78*`、
RR `@00RR0000000242*`、WD `@00WD01001234ABCD52*`。

## 任务 2：驱动 — Basics/Daq/Planner/Factory

文件：`src/Uic.Driver.HostLink/`（新建）
- `HostLinkBasics.cs`：传输 serial/tcp、单元号 0..31、`mode=fins|cmode`、等待 0..15；
  摊平为单例键，含 `DeviceId`。非法配置构造期拒绝。
- `HostLinkReadPlanner.cs`：同区、严格相邻才合并；位点不合并；按 `WordLimit` 切窗。
- `HostLinkDaq.cs`：探活读 `CIO:0`；FA 走 FINS 命令、cmode 走 RR/RD/WR/WD；
  cmode 位点/越界在组帧前拒绝；读在 Connection 失败上重建重试一次。
- `HostLinkFactory.cs`：`Protocol="omron-hostlink"`。
- `src/Uic.Host/Program.cs`：注册 `HostLinkFactory`；`Uic.Host.csproj` 加引用。

单请求字上限：FA 250 字（受 Host Link 响应 1115 字符约束的保守值），cmode 30 字。

## 任务 3：内置从站

文件：`src/Uic.Sim.HostLink/`（新建）
- `HostLinkSlaveModel.cs`：按区名 + 字地址存 word，位读写同一字。
- `HostLinkSlaveHandler.cs`：纯函数，校验 FCS → 按 `FA` / C-mode 分别处理；
  与主站编码器**分开实现**（避免同一布局错误两端抵消）。
- `HostLinkTcpSlaveServer.cs`：读 CR 分帧、回 CR 结尾的 ASCII。

## 任务 4：用例

`tests/Uic.Tests/HostLink/`
- `HostLinkCodecTests.cs`：FCS、外壳、FA 黄金帧、响应等待回显、C-mode 黄金帧/结束码/范围、坏帧拒绝。
- `HostLinkBasicsTests.cs`：默认值、标签解析、非法 unit/mode/transport/port。
- `HostLinkSlaveTests.cs`：FA 读写字/位、C-mode 读写、坏 FCS 与错单元沉默。
- `HostLinkLoopbackTests.cs`：真 TCP + 从站——探活、FA 读写、位读写、相邻合并、cmode 读写、cmode 位点拒绝。
- `HostLinkSerialTests.cs`：伪终端（7 位 + 偶校验）FA 与 cmode 回环。
- `ContractTests.cs`：协议数 26 → 27，协议名集合加 `omron-hostlink`。
- `Program.cs`：注册 5 个测试类。`Uic.Tests.csproj` 加三个引用。

## 任务 5：文档同步

`protocol-status.md` / `configuration.md` / `plc-vendor-gap-assessment.md` / `testing.md` /
`requirements-traceability.md` / `snet-integration-assessment.md` / `implementation-notes.md`：
- 协议数 26 → 27。
- 欧姆龙 Host Link / Host Link C-Mode 两页 ❌ → ✅（欧姆龙 5/5）。
- A 档与总计口径同步；configuration 协议枚举加 `omron-hostlink`。
- 全量基线口径更新。

## 验收

- 无 `--opcua` / `--opcua` 全量据实填 `testing.md`。
- `contract/drivers_expose_registered_protocols` 协议数 27。
- 每处新增断言独立扰动验证，sha256 复原。
