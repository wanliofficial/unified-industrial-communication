# 汇川 Computer Link 实施计划

5 个任务，每任务独立扰动验证，build 退出 0，一任务一中文提交，不 push。

## 任务 1：codec 层 — 同帧换表 + 八进制档 + 协议名

文件：`src/Uic.Codec.Mitsubishi/`
- `Mc1cProfiles.cs`
  - `McNumberBase` 加 `Octal = 2`（`X10` = 8，`X8/X9` 非法）。
  - `Mc1cNumber` 加 `Format(int)`（按基数补零到 `Digits`）与 `TryParse`（按基数解析）；
    `Describe()` 对八进制按 8 进制给区间（`0..0377`）。
  - 新增 `Mc1cDeviceTable`：`McProfile Profile`、`string Protocol`、`int MaxStation`、
    `Mc1cFormat DefaultFormat`、名字→`Mc1cNumber`、`TryResolve`、`SupportedDeviceNames`。
  - `Mc1cProfiles.Melsec` 改成 `Mc1cDeviceTable`（站号 `0x1F`、缺省格式 1，行为不变）；
    新增 `Mc1cProfiles.Inovance`（9 项：X/Y 八进制、M 0..7679+8000..8511、S 0..4095、
    T 0..511、C 0..255、D 0..8511、TN 0..511、CN 0..255；站号 `0x0F`、缺省格式 4）。
  - `For(McProfile)` 反查表。
- `Mc1cCodec.cs`：持有 `Mc1cDeviceTable`，`Protocol`/编号格式/站号上限从表取；
  `For(format)` 保持三菱两个单例，`For(format, table)` 换表。
- `Mc1cAddress.cs`：`Parse(addressName, table, protocol)`，八进制分流 + `0x`/`h` 拒绝。
- `McProtocols.cs`：`InovanceComputerLink = "inovance-computer-link"`，方言
  （Inovance 表 + `Binary` + `Mc1C`）。

黄金帧（格式 4，站号 05，等待 0）：`BR` 读 `X0040` 5 点 = `\ENQ05FFBRAX00400547\r\n`；
`BW` 写 `M0903` = `...BW0M090305011012B`；`WW` 写 `M0640` = `...WW0M0640022347AB960A`；
读响应 = `\STX05FF01101\ETXE7\r\n`。

## 任务 2：驱动 — 表化标签与注册

文件：`src/Uic.Driver.Mitsubishi/MitsubishiBasics.cs`
- 1C 分支的站号上限取 `table.MaxStation`（汇川 15，三菱 31）。
- `pcNo`：汇川只接受 `FF`（FX 固定），三菱保持 `FF/01..78/7D/7E`。
- `frameFormat` 缺省取 `table.DefaultFormat`（汇川 4，三菱 1）。
- `Codec()`/`ParseAddress()` 传表。
- `MitsubishiFactory.cs` 类注释：八个协议名 → 九个。

`src/Uic.Host/Program.cs`：注册 `new MitsubishiFactory(Mc1cProfiles.Inovance.Profile,
McEncoding.Binary, McFrameKind.Mc1C)`。

## 任务 3：内置从站接受表参数

文件：`src/Uic.Sim.Mitsubishi/Mc1cSlave.cs`
- `Mc1cSlaveHandler.Handle(model, request, format, table = null)`，默认三菱表。
- `TryReadDevice`/`TryNumber`/`TryTakeFrame` 按表解析软元件码与编号基数（八进制）。
- `Mc1cStreamSlave` 构造加 `table` 参数，转发给 Handler。

## 任务 4：用例

`tests/Uic.Tests/Mitsubishi/`
- `InovanceComputerLinkTests.cs`：协议解析（表/站号/缺省格式）、软元件表逐项、八进制
  （`X:10`→8、`X8` 拒绝、`X377` 边界）、手册黄金帧四条、坏帧拒绝、驱动标签
  （`pcNo` 非 FF、站号 16、`frameFormat` 缺省 4）。
- `InovanceComputerLinkLoopbackTests.cs`：pty 回环——读 D、读写回环、读 M 位、
  `X:10` 八进制落点。
- `ContractTests.cs`：协议数 27 → 28。
- `McProfileTests.cs`：`McProtocols.Names.Count` 9 → 10。
- `Program.cs`：注册两个测试类。

## 任务 5：文档同步

`protocol-status.md` / `configuration.md` / `plc-vendor-gap-assessment.md` / `testing.md` /
`requirements-traceability.md` / `snet-integration-assessment.md` / `implementation-notes.md`：
- 协议数 27 → 28；汇川 4 页里 Computer Link 一页 ❌ → ✅（汇川 2/4 → 3/4）。
- A/B 档与页级总计口径同步（51 页：✅ 25 / ❌ 24 → 26/23 按实际）。
- `configuration.md` 加 `inovance-computer-link` 节（串口必填、站号 0..15、`pcNo=FF`、
  `frameFormat` 缺省 4、D8120 b13 必须开校验）。
- 全量基线两组据实填。

## 验收

- 无 `--opcua` / `--opcua` 全量据实填 `testing.md` 与 `requirements-traceability.md`。
- `contract/drivers_expose_registered_protocols` 协议数 28。
- 每处新增断言独立扰动验证，sha256 复原；`dotnet build` 退出 0。
