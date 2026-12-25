# 测试

## 怎么跑

测试是一个自包含控制台程序，不引 xUnit、不引 Test SDK —— 离网构建机上 `dotnet run` 就能跑，
不需要还原任何测试框架。

```bash
dotnet run --project tests/Uic.Tests                        # 全部用例
dotnet run --project tests/Uic.Tests -- --list              # 列出用例名
dotnet run --project tests/Uic.Tests -- --filter codec      # 子串过滤
dotnet run --project tests/Uic.Tests -- --opcua             # 额外跑 OPC UA 端到端验收
dotnet run --project tests/Uic.Tests -- --stop-on-fail      # 首个失败即停
```

正常输出（带 `--opcua` 全量）：

```
N passed, 0 failed, 0 skipped · <耗时>
```

## 当前全量基线（2026-12-25，西门子 PPI 收口）

本提交的完整实测（工作区干净，load average ≈4–6、多轮复核一致）：

```
无 --opcua  1190 passed, 0 failed, 5 skipped · 188.4 s
--opcua     1195 passed, 0 failed, 0 skipped · 202.8 s
```

两组全量都是 0 failed。本轮（+33 条）是**纯增量**：注册第 30 个协议 `siemens-ppi`
（西门子 S7-200 的 PPI 编程口，RS-485 / 串口服务器），**协议数 29 → 30**
（`contract/*` 的断言随之改）。

PPI 是新协议名、新链路层 codec（`Uic.Codec.Ppi`）+ 新驱动（`Uic.Driver.Ppi`）+ 新内置从站
（`Uic.Sim.Ppi`），但**应用层复用 `Uic.Codec.S7`**（`S7Read`/`S7Write` 组帧解析），PPI 只加
链路层与地址入口。链路层 `68 LE LER 68 DA SA FC [S7 作业] FCS 16`：`LE = LER = 整帧 − 6`，
`FCS` 是 `DA…末数据字节` 的**累加和 mod 256**（不是异或），`DA` = 从站 PPI 地址、`SA` = 主站地址，
外层 `FC` 读 `6C` / 写 `7C` / 从站数据 `08` / 主站确认 `5C`，短帧 `10 DA SA 5C FCS 16` 只做确认，
从站另有单字节 `E5`/`F9`。两段式事务（作业 → `E5` → 确认 → 数据帧 / `E5`），也兼容直接回数据帧的
一阶段从站（按首字节分流）。地址：V = area `0x84` + **DB1**、I/Q/M = `0x81/0x82/0x83`（DB0）、
AI/AQ = `0x06/0x07`（只字）。数据区大端、尊重点位 `byteOrder`（VD 的 float 常配 `CDAB`）。

用例分布：codec 21 条（读 VB100 / VW100 / M10.0 黄金帧 + 读响应 + 写帧 + 确认帧 + FCS 是累加和而非
异或 + `LE` 覆盖 + 坏 FCS/ED/长度拒绝 + `E5`/`F9` 单字节 + 地址映射 V→DB1/M/I/Q/AI/AQ + 表外区与
bit 8–15 拒绝 + 与 `Uic.Codec.S7` 项编码逐字节一致 + 两段式步骤顺序 + 常量）；回环 12 条（pty 读
VW100、写 VB100 读回、VD100 float、M10.0 只清目标位、I0.0 读 / Q0.0 写 + 写输入被拒、AIW0、208 字节
边界且 210 拒绝不发帧、两段式/一阶段从站首字节 `E5` vs `68`、一阶段端到端、TCP 串口服务器形态、
探活）。内置从站不进 `uic sim`（没有串口监听），只在 pty / TCP 回环里跑。

golden 帧（独立 Python 复算逐字节对齐）：读 VB100 =
`68 1B 1B 68 02 00 6C 32 01 00 00 00 00 00 0E 00 00 04 01 12 0A 10 02 00 01 00 01 84 00 03 20 8B 16`、
确认帧 `10 02 00 5C 5E 16`、读响应 VW0 = `68 17 17 68 00 02 08 …04 01 FF 04 00 10 FF FF 5D 16`、
写 VB100 = `12` 的作业帧 `68 20 20 68 02 00 7C … 04 00 08 12 BF 16`。

### 本轮扰动验证（3 项）

逐项独立验过：改坏 → 只跑相关用例确认 FAIL → 还原，改动文件 sha256 逐字节回到原样。

| 改坏点 | 命中用例 | 现象 |
|---|---|---|
| 确认帧 `DA`/`SA` 写反（从站现在校验确认帧的 DA 与 FCS） | `ppi/pty_read_vw` | 从站丢弃确认帧、不回数据帧，读超时 |
| 读上限 `>` 改 `>=` | `ppi/read_limit_boundary` | 208 字节被判超限、`DataTypeError` |
| 从站强制两段式（忽略 `twoPhase:false`） | `ppi/slave_one_phase_starts_with_data` | 期望首字节 `68`、得 `E5`（229） |

（另有一次开发中真实抓到的 bug：`PpiFrame.Encode` 的 `LE` 曾多算 2 字节、`PpiStreamSlave` 的写
确认曾回数据帧而不是 `E5`——都是先 FAIL 后修，已计入上面的 codec 与回环用例。）

## 上一轮基线（2026-12-25，AB DF1 收口）

本提交的完整实测（工作区干净，load average ≈ 高值、多轮复核一致）：

```
无 --opcua  1157 passed, 0 failed, 5 skipped · 180.9 s
--opcua     1162 passed, 0 failed, 0 skipped · 195.2 s
```

两组全量都是 0 failed。本轮（+21 条）是**纯增量**：注册第 29 个协议 `ab-df1`
（Allen-Bradley DF1 全双工，SLC 5/03/5/04 / MicroLogix），**协议数 28 → 29**
（`contract/*` 的断言随之改）。

DF1 是新协议名、新 codec（`Uic.Codec.Df1`）+ 新驱动（`Uic.Driver.Df1`）+ 新内置从站
（`Uic.Sim.Df1`）。链路层全双工：`DLE STX … DLE ETX` + BCC/CRC，`Df1Frame` 负责组帧与
DLE 转义（数据区 `0x10` 线上加倍、BCC 只算一个，`BCC` 恰为 `10` 时不加倍），`Df1LinkParser`
负责收帧/控制符/噪声；应用层只做 `0F/A2`（protected typed logical read）与 `0F/AA`（write），
响应无 FNC、TNS 原样回显。数据区全小端，驱动固定按 `DataFormat.DCBA` 整段反转（忽略 `byteOrder`）。

用例分布：codec 15 条（BCC/CRC 黄金帧 + DLE 转义 + 解析器控制符/噪声/非法转义 + 0F/A2 读帧 +
0F/AA 写帧 + 回包 TNS 回显且无 FNC + EXT STS + `N/B/F/T/C` 地址 + `FF` 展开 + 表外类型/后缀拒绝 +
STS/EXT STS 映射 + 常量与手册一致）；回环 6 条（pty 读两字、写后读回、`F8:0` float 整段反转、
`B3:0/5` 读改写保留邻位、`T4:0.PRE`、`127.0.0.1` TCP 串口服务器形态）。内置从站不进 `uic sim`
（没有串口监听），只在 pty / TCP 回环里跑。

手册黄金帧（Publication 1770-6.5.16）用独立 Python 复算逐字节对齐：`10 02 08 09 06 00 02 04 03 10 03 E0`、
`10 02 08 09 06 00 10 10 04 03 10 03 D2`（数据区 `10` 加倍、BCC 只算一个）、
`10 02 07 11 41 00 53 B9 … 10 03 6B 4C`（payload 18 字节、CRC `0x4C6B` 低字节先）。

### 本轮扰动验证（3 项）

逐项独立验过：改坏 → 只跑相关用例确认 FAIL → 还原，改动文件 sha256 逐字节回到原样。

| 改坏点 | 命中用例 | 现象 |
|---|---|---|
| `WireOrder` 由 `DCBA` 改 `ABCD` | `df1/pty_read_words`、`df1/pty_read_float`、`df1/pty_read_timer_preset` | 读成 `0x3412`(13330)、float 成垃圾、`.PRE` 成 57616 |
| 位清掩码写错（清位也置位） | `df1/pty_bit_read_modify_write` | 期望 1、得 33（`0x0021`，bit5 没清） |
| （开发中真实抓到）主站发裸载荷、没套 `DLE STX…DLE ETX` | 全部 `df1/pty_*` | 从站收不到帧、读超时——套上 `Df1Frame.Encode` 后转绿 |

## 上一轮基线（2026-12-18，汇川 Computer Link 收口）

本提交的完整实测（工作区干净，load average ≈4–6）：

```
无 --opcua  1136 passed, 0 failed, 5 skipped · 184.0 s
--opcua     1141 passed, 0 failed, 0 skipped · 197.2 s
```

两组全量都是 0 failed（此前几轮记录的 `contract/*` 偶发 FAIL 本轮未出现）。

本轮（+17 条）是**纯增量**：注册第 28 个协议 `inovance-computer-link`（汇川 H1U/H2U/H3U 的
计算机链接），**协议数 27 → 28**（`contract/*` 与 `mc/profile_resolves_registered_protocols`
的断言随之改）。它和三菱 1C 是**同一套帧体**（控制码、和校验范围、每帧上限 256/160/64/64
逐项相同），改动收在「表」这一层：`McNumberBase.Octal` + `Mc1cNumber`（基数/位数/区间）+
`Mc1cDeviceTable`（软元件码 + 编号口径 + 站号上限 + 缺省消息封装 + 协议名）。`Mc1cCodec`
从「按消息封装格式缓存」扩成「按格式 + 表」，`Mc1cAddress.Parse` 按表分流基数，
`MitsubishiBasics` 的站号上限 / `pcNo` / `frameFormat` 缺省值改为从表取，内置从站
`Mc1cSlaveHandler`/`Mc1cStreamSlave` 接受表参数并按同一份口径解析头元件编号。三菱的行为
逐条不变（十六进制 `X/Y`、站号 31、缺省格式 1），`1c/*` 35 条与 `1c-f4/*` 18 条原样通过。

用例分布：报文级 13 条（`protocol_dialect`、`device_table`、`table_must_cover_both_sides`、
`octal_addressing`、`device_ranges`、4 条手册黄金帧、`station_ceiling`、
`basics_defaults_to_format_4`、`basics_label_guards`、`mitsubishi_devices_are_not_inovance`）；
pty 回环 4 条（读 D 两字、写后读回、`X:10` 八进制点、`TN100` 定时器值；链路按现场常见的
9600 / 7 位 / 偶校验 / 2 停止位）。`uic sim` 仍不提供 1C 从站（没有串口监听），内置从站只跑在
测试的伪终端上。

手册黄金帧只取帧体形态相同的 4 条（`\ENQ05FFBRAX00400547\r\n`、`\ENQ05FFBW0M090305011012B\r\n`、
`\STX05FF01101\ETXE7\r\n`，以及按 §5.6 字段顺序自组并独立复算和校验的 WR/WW/TN/CN 帧）；
手册里 `WR0X004002` 与 WT 例子是「位区按 16 点为单元」的第二形态，本实现不做，不拿来断言。

### 本轮扰动验证（7 项）

逐项独立验过：改坏 → 只跑相关用例确认 FAIL → 还原，两个改动文件 sha256 逐字节回到原样。

| 改坏点 | 命中用例 |
|---|---|
| 八进制解析改成十进制 | `inovance-cl/octal_addressing` |
| 汇川表站号上限 `0F` → `1F` | `inovance-cl/station_ceiling` |
| 汇川缺省格式 `4` → `1` | `inovance-cl/basics_defaults_to_format_4` |
| 去掉 `pcNo` 的固定值 | `inovance-cl/basics_label_guards` |
| `T` 的软元件码 `54` → `53` | `inovance-cl/device_table` |
| 从站忽略表参数（恒用三菱表） | `inovance-cl/pty_read_octal_bits` |
| 八进制编号按十进制回写 | `inovance-cl/golden_word_and_octal_frames` |

## 上一轮基线（2026-12-18，欧姆龙 Host Link 收口）

本提交的完整实测（工作区干净，load average ≈4–6）：

```
无 --opcua  1119 passed, 0 failed, 5 skipped · 192.4 s
--opcua     1124 passed, 0 failed, 0 skipped · 200.7 s
```

本轮没有出现此前几轮记录的 `contract/*` 偶发 FAIL（两组全量都是 0 failed）。

本轮（+27 条）同样是**纯增量**：新增第 27 个协议 `omron-hostlink`（欧姆龙 Host Link，
一套 ASCII 外壳下两种负载），**协议数 26 → 27**（`contract/*` 的断言随之改）。既有协议
一行未动；`FinsMessage` 只抽出与直连帧共用的 `BuildBody`/`ValidateWritePayload`，网络帧
（FINS/TCP、FINS/UDP）的字节布局与用例全部原样。

分层照 S7 的三段走：`Uic.Codec.HostLink`（外壳 FCS、FA、C-Mode 纯函数）+
`Uic.Driver.HostLink`（双模式会话、窗口、断线重建）+ `Uic.Sim.HostLink`（进程内从站）。
外壳是唯一一份事实（`HostLinkFrame` + `HostLinkFcs`），负载分 `HostLinkFins` 与
`HostLinkCMode` 两支，`mode` 只进设备标签，不进协议名。

用例分布：外壳与负载编解码 10 条（`fcs_xors_ascii_and_pads_to_two_digits`、
`frame_wraps_body_with_fcs_and_cr`、`frame_parse_rejects_bad_fcs_and_terminator`、
`fa_read_request_golden`、`fa_write_request_golden`、`fa_response_text_strips_wait_echo`、
`cmode_read_request_golden`、`cmode_write_request_golden`、`cmode_parse_maps_end_codes`、
`cmode_rejects_bits_and_out_of_range`）；配置 2 条（`basics_defaults_and_labels`、
`basics_rejects_invalid_transport_unit_and_mode`）；从站 5 条（`slave_fa_reads_words`、
`slave_fa_writes_words`、`slave_fa_reads_and_writes_bits`、`slave_cmode_reads_and_writes`、
`slave_is_silent_on_bad_fcs_or_wrong_unit`）；真 TCP + 真驱动回环 8 条
（`factory_is_registered_in_host`、`driver_probe_reads_cio_zero`、
`driver_fa_reads_and_writes_words`、`driver_fa_reads_and_writes_bits`、
`driver_fa_merges_adjacent_words`、`driver_fa_does_not_merge_across_gap_or_area`、
`driver_cmode_reads_and_writes`、`driver_cmode_rejects_bit_points`）；伪终端串口
（7 位数据位 + 偶校验）2 条（`pty_fa_reads_words`、`pty_cmode_reads_words`）。

### 该轮抓到的三个问题（欧姆龙 Host Link）

1. **C-mode 写回执被当成残帧**（写用例时对不上才发现，实现 bug）：`HostLinkFrame.ParseResponse`
   的最短长度一开始写成 11，而一条写回执是 `@` + 单元号(2) + `WD` + 结束码(2) + FCS(2) + `*`
   = **10 字符**。下界改为 10，并用 `@00` 残帧钉住「更短的仍然拒绝」。
2. **首轮 hostlink 的两条 FAIL 都是断言写错**，不是实现错：`frame_wraps_body_with_fcs_and_cr`
   的期望少写了起始字 4 位（写成 `0002`，实际正文是 `00000002`）；`basics_defaults_and_labels`
   把 `wait` 写成十进制的 `F`（解析只接受十进制、`0x` 前缀或 `h` 后缀，一位十六进制要写
   `0xF`）。改断言后 26 条全绿——断言与实现是分开写的，这一点正好证明它们没有互相迁就。
3. **两处断言抓不到扰动**（扰动脚本第一轮暴露）：`cmode_rejects_bits_and_out_of_range`
   用 `MaxCModeWords + 1` 断言上限，常量与断言一起漂，把 30 改成 31 依旧绿——改成字面量
   30 + 单独断言常量值；`driver_cmode_rejects_bit_points` 的位点同时命中 bool 分支，
   把 `Bit >= 0` 放宽成 `Bit >= 16` 仍绿——补一条「带 `.bit` 却声明 `uint16`」的点，
   让「位地址」这条分支被单独钉住（否则它会退化成整字读，看着成功、语义错一个量级）。
   两处补完后重跑对应扰动，7 项全部命中。

扰动 7 项逐项独立验过（改坏 → 只跑相关用例确认 FAIL → 还原，sha256 校验逐字节回到原样）：

| 改坏点 | 命中用例 |
|---|---|
| FCS 不把 `@` 算进异或（`text[1..]`） | `hostlink/fcs_xors_ascii_and_pads_to_two_digits` |
| FA 的响应等待时间写成两位十六进制 | `hostlink/fa_read_request_golden` |
| C-mode 起始字截成 3 位十进制 | `hostlink/cmode_read_request_golden` |
| 直连 FINS 头的 ICF 用网关形态 `0x80` | `hostlink/fa_read_request_golden` |
| C-mode 单帧上限 30 → 31（断言改为字面量后重跑） | `hostlink/cmode_rejects_bits_and_out_of_range` |
| 窗口规划把空洞也并进同一窗 | `hostlink/driver_fa_does_not_merge_across_gap_or_area` |
| C-mode 位点检查放宽成 `Bit >= 16`（补字面位点后重跑） | `hostlink/driver_cmode_rejects_bit_points` |

明细见 `protocol-status.md` §2.8.1 与 `implementation-notes.md`。

## 更早基线（2026-12-18，欧姆龙 CIP 收口）

本提交的完整实测（工作区干净，load average ≈4–6）：

```
无 --opcua  1092 passed, 0 failed, 5 skipped · 196.0 s
--opcua     1097 passed, 0 failed, 0 skipped · 212.9 s
```

本轮没有出现此前几轮记录的 `contract/*` 偶发 FAIL（两组全量都是 0 failed）。

本轮（+21 条）的改动是**纯增量**：新增第 26 个协议 `omron-cip`（欧姆龙 NJ/NX，作为
`ethernet-ip-cip` 的**方言 + 画像**复用整套 CIP 栈），**协议数 25 → 26**（`contract/*` 的断言随之改）。
帧层（24B 封装 / 会话 / ReadTag / WriteTag / 分片 / ForwardOpen）、驱动主体、内置从站一行不改；
新增的只有 `OmronCipAddress`（标签解析）、`OmronCipConstants`（协议名 + 单标签读 1000B / 写 1444B）、
`OmronCipFactory`，以及 `EipCipBasics` 的画像字段（`ProtocolName`/`MaxReadBytes`/`MaxWriteBytes`/
`SupportsStructTemplates`）与 `EipCipDaq` 里三处「读画像而不是写死常量」的改动。明细见
`protocol-status.md` §2.7 与 `implementation-notes.md`。

用例分布：地址 6 条（`omron/address_global_variable`、`address_gvl_and_program_paths`、
`address_array_and_member`、`address_bit_segment`（位段留在标签路径里，交给 `CipPath` 编码）、
`address_dialect_dispatch`（`dialect=omron` 派发到欧姆龙解析器）、`address_rejects_multidim_and_garbage`
（多维数组必须点名 multi-dimensional，另有 8 类语法错逐个拒绝））；黄金帧 4 条（`read_tag_golden_gvl`、
`read_tag_golden_global`、`write_tag_golden`，以及 `frames_match_ethernet_ip_cip` 把同一份点位分别
按 `omron` 与 `symbolic` 解析后组帧、逐字节比对，钉住「帧层零差异」）；真 TCP + 真驱动回环 11 条
（`probe_establishes_session`、`read_gvl_and_pou_tags`、`read_array_and_bit`、`write_tag_round_trips`、
`write_bit_uses_masked_write`、`read_over_limit_rejected`、`write_over_limit_fragments`、
`udt_read_rejected`、`udt_write_rejected`、`connected_transport_round_trips`、
`sessions_are_not_shared_with_ethernet_ip_cip`）。

这一轮**用例当场抓到一个真 bug**：`write_over_limit_fragments` 最初断言「1600B 的数组写应切成 2 片」，
实测 `model.RequestCount = 400`——`WriteFragmentedAsync` 在**首次建会话之前**就用 `_packetBytes`
（此时还是 0）算分片粒度，`perFragment` 退化成 1，一次数组写被拆成 400 帧逐元素写。
修法是分片写入口先 `EnsureSessionAsync`（与 `ReadAsync` 一致），断言随后变成 2 帧。

扰动 13 项逐项独立验过（改坏 → 只跑相关用例确认 FAIL → 还原，sha256 校验逐字节回到原样）：

| 改坏点 | 命中用例 |
|---|---|
| 多维数组不再拒绝（`inner.Contains(',')` 短路） | `omron/address_rejects_multidim_and_garbage` |
| 数组下标允许 0（`index < 1` → `< 0`） | `omron/address_rejects_multidim_and_garbage` |
| 位段纯数字段不再接受 | `omron/address_bit_segment` |
| `dialect=omron` 派发回符号解析器 | `omron/address_rejects_multidim_and_garbage`（错误文案不再是 multi-dimensional） |
| 标签路径里剥掉 `GVL.` 前缀 | `omron/read_tag_golden_gvl` |
| 读上限 1000B → 4000B | `omron/read_over_limit_rejected` |
| 写上限 1444B → 4000B | `omron/write_over_limit_fragments`（只剩 1 帧） |
| 分片写入口去掉 `EnsureSessionAsync` | `omron/write_over_limit_fragments`（退回 400 帧） |
| UDT 读不再拒绝 | `omron/udt_read_rejected` |
| UDT 写不再拒绝 | `omron/udt_write_rejected` |
| 工厂不再传协议名（单例键与 eip 重合） | `omron/sessions_are_not_shared_with_ethernet_ip_cip` |
| 画像恒为「非欧姆龙」 | `omron/read_over_limit_rejected` |
| `transport=connected` 被当成 unconnected | `omron/connected_transport_round_trips` |

### 前一轮（+27 条）：三菱 iQ-R 4E

本轮的改动是**纯增量**：新增第 25 个协议 `mitsubishi-mc-4e`（iQ-R 的 4E 帧，与
`mitsubishi-mc-3e` 同为帧代际命名），**协议数 24 → 25**（`contract/*` 的断言随之改）。3E 的软元件表、
窗口合并、逐点解码、`.bit` 读-改-写一行不改，差异收在帧层（新写 `Mc4eCodec`，不复用 `McFrame`）：
4E 请求是 **15 字节头**（副头 6 `54 00` + 序号 2 + 保留 2、路径 5、长度 2、定时器 2）+ 12 字节请求数据
（命令 2 + 子命令 2 + 设备号 4 + 设备码 2 + 点数 2），响应是 **13 字节头**（副头 6 `D4 00` + 回显序号 +
保留、路径 5、长度 2）+ 端码 2 + 数据；**序号固定 `0x0001`**，设备号 **4 字节**、设备码 **2 字节**
（3E 码零扩展），子命令 **`0002` 字 / `0003` 位**（iQ-R 方言），每帧字 ≤**960** / 位 ≤**7168**。
两处长度字段都在偏移 11，但**请求从监视定时器算起、响应从端码算起**——这是最容易写错的一处。
端码线上是小端（`0xC05C` → `5C C0`），与 3E 同一张 `0xC0xx` 表。明细见 `protocol-status.md` §2.5
与 `implementation-notes.md`。

用例分布：报文级 17 条（`4e/read_word_request_frame` 黄金帧读 D100×3 =
`54000100000000FFFF03000E0010000104020064000000A8000300`、`read_bit_request_frame`、
`write_word_request_frame`、`write_bit_request_frame`、`read_word_response_decodes`、`read_bit_response_packs`
（M100..M111 数据 `101010101010`）、`write_response_carries_no_data`、`response_length_field_is_from_end_code`
（响应长度从端码算、偏移 11）、`subheader_must_be_d400`、`end_code_error_is_classified`、
`over_960_words_is_rejected`、`over_7168_bits_is_rejected`、`device_table_matches_3e_zero_extended`
（iQ-R 码 = 3E 码零扩展）、`word_unit_bit_device_is_rejected`、`serial_number_is_fixed`、
`device_number_is_four_bytes`、`protocol_round_trips`）；真 TCP 回环 9 条（`4e/probe_establishes_full_session`、
`read_word_registers`、`read_bit_devices`、`read_word_bit`、`write_word_then_read_back`、
`write_bit_toggles_only_that_bit`、`window_splits_at_960`（1000 点切 960+40 两窗）、`over_limit_point_names_960`
（961 字的单点切不动、报配置错）、`frame_generation_separates_sessions`（帧代际进单例键：4E 与 3E 不共用会话））；
从站直对字节 1 条（`4e/slave_handler_round_trip`）。`4e/` 整组 27 条。
扰动 18 项逐项独立验过（改坏 → 只跑相关用例确认 FAIL → 还原，sha256 校验逐字节回到原样）：

| 改坏点 | 命中用例 |
|---|---|
| 序号不固定为 `0x0001` | `4e/serial_number_is_fixed` + `4e/read_word_request_frame` |
| 子命令 `0002/0003` 写成 `0000/0001` | `4e/read_word_request_frame` / `4e/read_bit_request_frame` |
| 设备号截成 3 字节（或偏移错 1） | `4e/device_number_is_four_bytes` |
| 请求长度字段从错误起点算（不从监视定时器） | `4e/read_word_request_frame`（帧头长度字节不符） |
| 响应长度字段从端码之前算（偏移不是 11） | `4e/response_length_field_is_from_end_code` |
| 响应端码偏移错（不是 13） | `4e/response_length_field_is_from_end_code` + `4e/end_code_error_is_classified` |
| 字读上限 960 放宽 | `4e/over_960_words_is_rejected` + `4e/window_splits_at_960`（切窗数变 1） |
| 位读上限 7168 放宽 | `4e/over_7168_bits_is_rejected` |
| 从站按 3 字节读设备号（偏移错） | `4e/slave_handler_round_trip` + `4e/read_word_registers` |
| 从站收帧按 9 字节头（3E 口径） | `4e/slave_handler_round_trip` + `4e/probe_establishes_full_session` |
| 从站响应不回显序号 | `4e/slave_handler_round_trip` |
| 写命令写成 `0x0402`（读） | `4e/write_word_request_frame` / `4e/write_bit_request_frame` |
| 响应副头写成 `D0 00`（3E） | `4e/subheader_must_be_d400` |
| 设备码字节序写反（`A8 00` → `00 A8`） | `4e/device_table_matches_3e_zero_extended` + `4e/read_word_request_frame` |
| 写请求不校验数据长度 | `4e/write_word_request_frame` |
| 驱动 `Codec()` 的 R4E 分派退回 3E | `4e/frame_generation_separates_sessions` + `4e/read_word_registers` |
| 从站子命令不归一化（`0002/0003` 当未知） | `4e/slave_handler_round_trip` + 回环全部 |
| 从站响应长度字段写错（不从端码算） | `4e/slave_handler_round_trip` + `4e/read_word_registers` |

写用例时发现并修掉一处**真实方向错误**：端码在线上是小端，第一次写测试时把 `0xC05C` 按大端
写成 `C0 5C`，两处 FAIL 后改为 `5C C0`（与 3E 一致，`McCodecTests` 用 `56 C0` 表 `0xC056`）。

### 前一轮（+28 条）：三菱 1E ASCII

前一轮（+28 条）的改动是**纯增量**：新增第 24 个协议 `mitsubishi-a1e-ascii`（A 兼容 1E 帧的
文本形态，与 `mitsubishi-a1e` 的二进制并存为两个协议名），**协议数 23 → 24**（`contract/*`
的断言随之改）。3E 的位/字打包、窗口合并、逐点解码、`.bit` 读-改-写一行不改，差异收在帧层：
1E ASCII **没有 STX/ETX、没有校验和、没有长度字段**，请求头 24 字符（副头 2 + PC 号 2 +
定时器 4 + 软元件码 4 + 软元件号 8 + 点数 2 + 固定值 2）、响应头 4 字符（副头 2 + 结束码 2，
异常时再跟 2 字符异常码）；软元件码写成 4 位大写 hex 且**在号之前**（`D` = `4420` + 号 8 位，
与二进制「号 4 + 码 2」顺序相反）；点数 2 字符、`00` = 256；数据表示（字每字 4 hex 大端、
位每点 1 字符）复用 3E ASCII；奇数点位位读响应补 1 个 dummy `0`（`30H`），位写请求不补齐。
明细见 `protocol-status.md` §2.5 与 `implementation-notes.md`。

用例分布：报文级 16 条（`a1e-ascii/read_word_request_frame` 等黄金帧对到 SH-080008-AB 第 18 章
p.404/406/408/410/411、`read_bit_response_packs`、`read_bit_odd_count_pads`、`read_word_response_decodes`、
`write_response_carries_no_data`、`points_256_encodes_zero`、`over_256_points_is_rejected`、
`response_length_has_no_length_field`、`abnormal_end_code_5b`、`subheader_must_match_the_command`、
`device_table_matches_binary`、`protocol_round_trips`、`wrong_bit_unit_for_word_device_is_rejected`），
真 TCP 回环 11 条（`a1e-ascii/probe_establishes_full_session`、`read_word_registers`、`read_bit_devices`、
`read_bit_odd_count`、`write_word_then_read_back`、`write_bit_toggles_only_that_bit`、
`read_exactly_256_points_fits_one_frame`、`window_splits_at_256`、`over_limit_point_names_256`、
`pc_number_error_is_address_error`、`encoding_separates_sessions`），从站直对字节 1 条
（`a1e-ascii/slave_handler_round_trip`）。`a1e-ascii/` 整组 28 条。
扰动 5 项逐项独立验过（改坏 → 只跑相关用例确认 FAIL → 还原，sha256 校验逐字节回到原样）：

| 改坏点 | 命中用例 |
|---|---|
| 软元件码/号顺序对调（号在前） | `a1e-ascii/read_word_request_frame` / `read_bit_request_frame` / `device_table_matches_binary` |
| 奇数位读响应不补 dummy `0` | `a1e-ascii/read_bit_odd_count_pads` + `a1e-ascii/read_bit_odd_count` |
| 从站位写响应也补 dummy（写响应多回一个 `0`） | `a1e-ascii/slave_handler_round_trip` + `a1e-ascii/write_bit_toggles_only_that_bit` |
| 结束码 `5B` 后不读 2 字符异常码（`ResponseBodyLength` 返回 0） | `a1e-ascii/abnormal_end_code_5b` + `a1e-ascii/response_length_has_no_length_field` |
| 编码选择恒返回二进制 codec | `a1e-ascii/protocol_round_trips` + `a1e-ascii/encoding_separates_sessions` |

写用例时发现并修掉一个真实缺陷（在本轮提交里）：从站「奇数点位补 1 个 dummy `'0'`」只适用于
**读响应**，写响应不补——此前位写奇数点会多回一个 `'0'`，由 `a1e-ascii/slave_handler_round_trip`
当场发现，改为 `if (bits && !write && count % 2 == 1)`。

### 前一轮（+50 条）：Siemens Fetch/Write

本轮（+50 条）的改动是**纯增量**：新增第 23 个协议 `siemens-fetch-write`（西门子的 16 字节定长头
老取数协议，与 `s7` 的两代帧并存为两个协议名），**协议数 22 → 23**（`contract/*` 的断言随之改）。
`s7`（ISO-on-TCP 上的 S7comm）一行不改。明细见 `protocol-status.md` §2.11。

用例分布：报文级 23 条（`fetchwrite/fetch_db_frame` 等黄金帧对到 NCM S7 手册
`C79000-G8976-C129-06` Appendix C p.212–214、`fetch_response_decodes_data`、
`response_free_bytes_are_ignored`、`error_response_has_no_data`、`error_codes_describe`、
`db_offset_is_bytes_not_words`、`db_length_is_words`、`expected_data_bytes_follows_area`、
地址拒绝 5 条、响应拒绝 3 条），从站/回环/窗口 27 条（`Uic.Sim.S7/FetchWriteSlave.cs` 纯函数
handler 6 条 + 真 TCP 回环 16 条 + 窗口合并 5 条）。`fetchwrite/` 整组 50 条。
扰动 14 项逐项独立验过（改坏 → 只跑相关用例确认 FAIL → 还原，文件逐字节回到原样）：

| 改坏点 | 命中用例 |
|---|---|
| M/I/Q 的 bool 读 2 字节（丢掉长度特判） | `fetchwrite/m_bool_at_area_end_reads_one_byte`（`expected <Normal>, got <Exception>`，错误码 3） |
| DB 位读固定取 `index 0`（丢掉 `offset%2`） | `fetchwrite/db_bool_read_odd_byte`（`DB1:3.2 ... expected <True>, got <False>`） |
| 去掉 DB 偶数偏移校验 | `fetchwrite/db_odd_offset_is_address_error` |
| 去掉 DB 偶数长度校验 | `fetchwrite/db_odd_length_is_address_error`（`expected <DataTypeError>, got <Exception>`） |
| T/C 拒绝退回 `Unsupported`（质量码变设备异常） | `fetchwrite/address_rejects_timers_and_counters` + `fetchwrite/tc_area_is_rejected` |
| 去掉 M/I/Q 写越界的断链提示 | `fetchwrite/write_boundary_closes_connection` |
| 默认端口不兜 102 | `fetchwrite/basics_maps_channel` |
| 从站 M 写越界改回错误码（不再断链） | `fetchwrite/slave_m_write_out_of_range_drops_connection` + `fetchwrite/write_boundary_closes_connection` |
| 完全不合并窗口 | `fetchwrite/consecutive_points_share_one_frame` / `db_merge_keeps_even_length` / `merge_respects_max_data_bytes` |
| 合并忽略地址连续 | `fetchwrite/non_consecutive_points_use_separate_frames`（`expected <2>, got <1>`） |
| 合并忽略 `MaxDataBytes` | `fetchwrite/merge_respects_max_data_bytes`（`expected <2>, got <1>`） |
| 位点参与合并 | `fetchwrite/bool_points_do_not_join_windows` |
| DB 合并后长度字段按字节写 | `fetchwrite/db_merge_keeps_even_length`（`expected <3>, got <6>`） |
| 切片偏移恒取 0 | `fetchwrite/consecutive_points_share_one_frame`（`M:2` 读到 `M:0` 的值） |

写用例时发现并修掉两个真实缺陷（都在本轮提交里）：T/C 与未知区的拒绝原来抛 `Unsupported`，
按 `QualityMap` 会变成设备异常参与熔断，把「改一行点表就能修」的问题报成「PLC 有问题」，
改为 `DriverException.Address`；`Channel.Port == 0`（配置没写端口）时直接拿去连，现象是
「连不上」而不是「配置缺字段」，补 `ResolvePort`（0 兜 102、越界挡在连接之前）并同步
`ConfigDraft` 的默认端口与承载。

### 前一轮（+18 条）：三菱计算机链接 1C 格式 4

本轮（+18 条）的改动是**纯增量**：给已落地的 `mitsubishi-1c` 增加格式 4（尾部 `CR LF`，设备标签
`frameFormat`，默认格式 1）。格式 4 = 格式 1 的报文体 + `0DH 0AH`（SH-080008-AB §4.2 p.32），
报文体/软元件表/编号基数/位字打包/和校验范围**全部不变**，和校验值也与格式 1 相同（`CR LF` 在和校验
之后、不在范围内，p.37）。codec 层把 `Mc1cCodec` 改成携带 `Format` 的按格式缓存实例（`For()`，
`Instance` 保留格式 1，`IMcCodec` 接口零改动）；驱动把 `frameFormat` 落进 `MitsubishiBasics.FrameFormat`
（`StructuralEqualityComparer` 反射进单例键）；内置从站 `Mc1cSlaveHandler.Handle`/`Mc1cStreamSlave`
增 `Mc1cFormat` 参数。**协议数仍 22**（格式是模块侧设置，不新增协议名）。
`1c-f4/` 整组 18 条。扰动 10 项逐项独立验过（改坏 → 只跑相关用例确认 FAIL → 还原，文件逐字节回到原样）：

| 改坏点 | 命中用例 |
|---|---|
| `Build` 不追加 `CR LF` | `1c-f4/golden_*`（5 条） |
| `Build` 把 `CR LF` 计入和校验 | `1c-f4/golden_*`（5 条） |
| `ResponseBodyLength` 三型都不加 trailer | `1c-f4/ack_length_is_7` / `nak_length_is_9` / `stx_length_plus_two` + 3 条 pty |
| `GuardFrame` 数据区不剥 trailer | `1c-f4/read_words_response_decodes` |
| `GuardTrailer` 置空 | `1c-f4/missing_cr_lf_is_protocol_error` / `wrong_trailer_is_protocol_error` |
| 默认 `frameFormat` 改成 4 | `1c-f4/default_format_is_one` |
| 删 3E 上的 `frameFormat` 拒收 | `1c-f4/frame_format_four_in_3e_rejected` |
| `Codec()` 恒返回格式 1 | `1c-f4/two_formats_distinct_sessions` |
| 从站忽略格式（按格式 1 解析带 `CR LF` 的请求） | `1c-f4/pty_*`（3 条） |
| `Sum` 漏掉最后一个字节 | `1c-f4/sum_check_excludes_cr_lf` |

### 前一轮（+35 条）：三菱计算机链接 1C（格式 1）

本轮（+35 条）的改动是**纯增量**：按 SH-080008-AB 第 17 章补计算机链接 1C 帧（串行 ASCII 格式 1），
注册第 7 个 MC 协议名 `mitsubishi-1c`，**协议数 21 → 22**（`contract/*` 的断言随之改）。
3E 的位/字打包、窗口合并、逐点解码、`.bit` 读-改-写一行不改，差异收在帧层：
1C 用 `ENQ/ACK/NAK/STX/ETX` 划界、两位和校验（不含 `ENQ`/`STX`、含 `ETX`）、没有长度字段
（`ACK` 定长 5、`NAK` 定长 7、`STX` 按请求点数算）、`X/Y/B/W` 编号十六进制、每帧上限 256/160/64/64。
用例分布：报文级 25 条（`1c/golden_read_words_d100_x3` 等黄金帧、`point_count_00_means_256`、
`sum_excludes_enq_and_includes_etx`、`hex_device_numbers_are_hexadecimal`、`timer_numbers_are_three_digits`、
`ack_is_write_success`、`nak_preserves_the_error_code`、四项窗口）、pty 回环 10 条（真串口 + 内置 1C 从站：
读/写/`.bit` 读改写、`X:10` 十六进制点、130 字切三窗、静默总线超时、站号回显不符被驱动拒绝）。
`1c/` 整组 35 条。扰动 12 项逐项独立验过（改坏 → 只跑相关用例确认 FAIL → 还原，文件逐字节回到原样）：

| 改坏点 | 命中用例 |
|---|---|
| 请求和校验含 `ENQ` | `1c/golden_read_words_d100_x3` |
| 响应和校验排除 `ETX` | `1c/read_words_response_decodes` |
| `X` 编号基数改十进制 | `1c/hex_device_numbers_are_hexadecimal` |
| `TN` 编号改 4 位 | `1c/timer_numbers_are_three_digits` |
| `EncodePointCount` 不做 256 → `00` | `1c/point_count_00_means_256` |
| `NAK` 回包长度少了错误码 | `1c/nak_preserves_the_error_code` |
| `GuardEcho` 只比站号（不比 PC 号） | `1c/station_echo_must_match` |
| 位打包 nibble 反转 | `1c/golden_write_bits_m50_x12` |
| 读写上限互换（`BW`/`BR`） | `1c/write_bit_window_is_160` |
| `MaxReadWords` ×2 | `1c/window_splits_at_64_words` |
| `Classify` 改走 `AddressText`（十进制） | `1c/hex_input_address_reads_the_hex_point` |
| 删驱动侧 `GuardEcho` 调用 | `1c/mismatched_station_echo_is_rejected` |

### 再前一轮（+23 条）：Modbus 厂商地址映射

本轮（+23 条）的改动是**纯增量**：给 Modbus 主站加「厂商地址映射」——设备标签 `profile`
（8 档：`delta-dvp`/`delta-as300`/`xinje-xc`/`xinje-xd`/`inovance-h3u`/`inovance-h5u`/
`inovance-am`/`megmeet-mc`）+ 驱动内偏移表，`addressName` 可直接写 `D100`/`X10`/`MW100`。
**帧层、功能码、窗口合并、异常码分类一行不改，协议数仍 20**（`contract/*` 不动）。
用例分布：表级/文法/拒绝 15 条（`modbus-profile/profile_names`、各厂商 `*_table`、
`delta_dvp_word_bit`、`delta_as300_word_bit_requires_type`、`*_rejects`、`octal_and_unknown_area`）、
设备标签与单例键 2 条（`device_label_selects_profile`、`unknown_profile_fails_fast`）、
内置从站回环 6 条（`delta_dvp_round_trip`、`delta_dvp_bit_read`、`delta_dvp_bit_write_rejected`、
`as300_x_y_words`、`bad_address_is_point_quality`、`am_md_mx_read`）。`modbus-profile/` 整组 23 条。
扰动逐项独立验过（改坏 → 只跑相关用例确认 FAIL → 还原）：

| 改坏点 | 命中用例与报错 |
|---|---|
| DVP `M` 基址 `0x0800` → `0x0000` | `delta_dvp_table` 的 `M0 offset: expected <2048>, got <0>` |
| DVP `D` 去掉 `D≥4096` 分段 | `delta_dvp_table` 的 `D4096 offset: expected <36864>, got <8192>` |
| `X`/`Y` 八进制改成十进制 | `delta_dvp_table` + `octal_and_unknown_area` 两条 FAIL |
| `T0` 不按 `DataType` 分叉（数值也走 coil） | `delta_dvp_table` 的 `T0 area: expected <"coil">, got <"holding">` |
| AS300 `WordBit` 去掉 `×16` | `delta_as300_table` 的 `X1.3 offset: expected <24595>, got <24580>` |
| AM `MD` 去掉 `×2` | `inovance_am_table` 的 `MD100 offset: expected <200>, got <100>` |
| 麦格米特 `M` 去掉 `+2000` | `megmeet_table` 的 `M0 offset: expected <2000>, got <0>` |
| 未知区静默按 `holding:0` | 5 条拒绝用例 FAIL（`xinje_xd_rejects`/`inovance_h5u_table`/`inovance_am_rejects`/`megmeet_rejects`/`octal_and_unknown_area`） |
| `Profile` 写死 `None` | `device_label_selects_profile` 的 `expected <DeltaDvp>, got <None>` |
| `Parse` 对未知值返回 `None` | `unknown_profile_fails_fast` 的 `expected DriverException, nothing was thrown` |
| `CollectPoints` 坏点改成 `throw` | `bad_address_is_point_quality` 抛 `DriverException ... unknown device 'Z'` |
| 归一化结果不回填 `AddressName` | 5 条回环 FAIL（`delta_dvp_round_trip`/`delta_dvp_bit_read`/`as300_x_y_words`/`bad_address_is_point_quality`/`am_md_mx_read`） |
| `WriteAsync` 不做归一化 | `delta_dvp_round_trip`/`delta_dvp_bit_write_rejected`/`as300_x_y_words` 3 条 FAIL |

**字内位（`D100.3`）本版只读**：Modbus 没有「位写保持寄存器」功能码，写会在编码阶段被拒绝
（`delta_dvp_bit_write_rejected` 钉住「写被拒 + 从站寄存器不变」），不做读改写。

前一轮（+13 条）的改动是**纯增量**：把 MC 3E 的「软元件表」从写死的三菱表拆成按厂商选的
`McProfile`（+ `McBitAddressing` 两种位寻址口径），帧层不动，一次注册三个新协议
（`keyence-mc-3e`、`keyence-mc-3e-ascii`、`panasonic-mc-3e`，17 → 20）。用例分布：
`address/hex_bit_variants` + `address/hex_bit_rejects_bad` 2 条（位号复用偏移的 `0x`/`h` 规则，
裸 `A` 仍拒）、`mc/profile_*` / `mc/*_device_table` / `mc/keyence_frames_are_identical_to_mitsubishi` /
`mc/panasonic_word_bit_maps_to_absolute` / `mc/panasonic_bit_request_frame` 6 条（纯函数与黄金帧）、
基恩士/松下主站↔从站回环 5 条（`mc/keyence_binary_read_write`、`mc/keyence_ascii_read_write`、
`mc/panasonic_reads_dt_and_r_bits`、`mc/panasonic_writes_relay_bit`、`mc/panasonic_bit_region_word_rejected`）。
`mc/` 整组 65 条。扰动逐项独立验过（改坏 → 只跑相关用例确认 FAIL → 还原）：

| 改坏点 | 命中用例与报错 |
|---|---|
| 位号改回只认十进制（`int.TryParse`） | `address/hex_bit_variants` 的 `R:10.0xA` 解析失败 |
| 松下 `BitIndex` 去掉 `×16`（字号 + 位号） | `mc/panasonic_word_bit_maps_to_absolute` 的 `expected <170>, got <20>`；`mc/panasonic_reads_dt_and_r_bits` 把 10 当 170 读，`R10.10 ... expected <False>, got <True>`；黄金帧起点从 `0000AD` 变 `0000 17` |
| 松下 `R` 改成三菱的 `0xAF`（文件寄存器） | `mc/panasonic_device_table` 的 `R code: expected <144>, got <175>`；`mc/panasonic_bit_request_frame` 帧尾 `AF`；回环读直接抛空引用 |
| 位写用 `point.Address.Offset` 而非折后的绝对位 | `mc/panasonic_writes_relay_bit` 的 `absolute bit 170 was set: expected <True>, got <False>` |
| 放行位区的非 bool 请求（按位发） | `mc/panasonic_bit_region_word_rejected` 的 `expected <DataTypeError>, got <Normal>` |
| Keyence 表混入三菱的 `Z` | `mc/keyence_device_table` 的 `Z is not a Keyence device` 断言失败 |
| `keyence-mc-3e` 映射成 Melsec 表 | `mc/profile_resolves_five_protocols` 的 `keyence-mc-3e` 断言（表对象不符；该用例现已改名为 `mc/profile_resolves_registered_protocols`） |
| 注册表只留 5 个 MC 工厂中的 4 个 | `contract/drivers_expose_registered_protocols` 的 `expected <20>, got <19>`；重复注册三菱则当场报 `duplicate daq factory` |

探活点随 profile 的 wiring（三菱/基恩士 `D:0`、松下 `DT:0`）没有可独立观察的差异——`DT` 与 `D`
的设备码同为 `0xA8`，所以这条只在表级断言（`McProfileTests` 校验 `ProbeDevice` 必须是字设备），
不假装有一条回环证据。明细见 `protocol-status.md` §2.5。

前一轮（+15 条）的改动是**纯增量**：把三菱 MC 3E 的 ASCII 编码做成第 17 个协议
（`mitsubishi-mc-3e-ascii`）。新增 `IMcCodec` 抽象（`McBinaryCodec` 包既有二进制实现、
`McAsciiCodec` 做「文本 ↔ 二进制规范字节」转换），驱动/窗口/逐点解码零改动。
用例分布：`mc/ascii_*` 黄金帧 9 条、主站↔ASCII 从站回环 4 条、`uic sim` 两个端口共用一份
内存 1 条、`mc/basics_resolves_encoding_from_protocol` 1 条。`contract/drivers_expose_registered_protocols`
的协议数断言随注册第二个 MC 协议从 16 改为 17。四条独立扰动（请求数据长度基数 24→20、
字回包改大端、位打包高低四位互换、sim 忽略 encoding 一律走二进制 handler）都只让相关用例
失败，还原后全绿。明细见 `protocol-status.md` §2.5。

前一轮（+6 条）的改动是**纯增量**：Modbus 传输 × 分帧两维解耦，新增 `modbus-udp` /
`modbus-rtu-over-tcp` / `modbus-ascii-over-tcp` 三个变体（`modbus-*/*` 共 6 条）。
`RtuFraming`/`AsciiFraming` 从「绑死串口」改为依赖 `IFramingChannel`
（`SerialFramingChannel` 带总线互斥 + 3.5 字符静默、`StreamFramingChannel` 走 TCP 无静默），
UDP 另起 `UdpFraming`（一条数据报即一整帧）。既有 TCP/RTU/ASCII 语义不变：
`loopback/*` 20、`serial/*` 10（真实伪终端）仍全绿；`contract/drivers_expose_registered_protocols`
的协议数断言随注册三个新 id 从 13 走到 16（每个变体单独一次提交、只递增一格）。
各用例的独立扰动见下方「子项目 6：Modbus 传输矩阵」。

`iec104/*` 当前 45 条；子项目增量拆分与各项扰动验证见下方「子项目 5：IEC 60870-5-104 主站」。
本轮（45 条）的改动是**纯增量**：新增 IEC 60870-5-104 主站与仿真从站。编解码/地址 21 条
（`Uic.Codec.Iec104`：APDU 起始字节+长度自定界、APCI I/S/U 帧与 15 位序号、ASDU 头与
VSQ/COT、type 1/9/13/45/50/100/103 黄金帧、CP56Time2a、质量位映射、`ca:ioa` 地址）、
主站回环/读/写 24 条（`Uic.Driver.Iec104` + `Uic.Sim.Iec104`：STARTDT/STOPDT/TESTFR、总召唤
快照、逐点位类型映射与质量聚合、断线重连、单点/设定命令与否定确认、从站纯函数 handler）、
`uic sim` 端到端 1 条。另外 `contract/drivers_expose_registered_protocols` 的协议数断言随
注册了 `iec104` 从 12 改为 13。

前一轮（35 条）的改动是**纯增量**：新增 Beckhoff TwinCAT ADS/AMS 主站与仿真从站。编解码 19 条
（`Uic.Codec.Ads`：NetId 文本↔6 字节、32 字节 AMS 头黄金帧与响应位、Read/Write/ReadWrite/
ReadState/ReadDeviceInfo/GET_SYMHANDLE 请求黄金帧、错误码→`ErrorKind`、`0x711` 可重建、
`AdsBasics` 通道标签）、主站假流 7 条（`Uic.Driver.Ads`：符号读/写/ReadWrite、InvokeId
错配丢弃、`0x711` 重建句柄、ReadState 探活）、真 TCP 回环 5 条（`Uic.Sim.Ads`：小端
Int32 解码 + 句柄缓存、写入回读、`0x711` 自愈、未知符号坏点、丢响应超时）、`uic sim`
端到端 1 条。另外 `contract/drivers_expose_registered_protocols` 的协议数断言随注册了
`ads` 从 11 改为 12。

前一轮（56 条）的改动是**纯增量**：把 EtherNet/IP + CIP 从「unconnected + UCMM」补到连接传输、
批量与位寻址、UDT 结构体、在线变量树与 `.acd` 离线解析——`eip/*` 从 37 增至 83（+46），
另新增 `acd/*` 5 条与 `value_struct/*` 5 条。明细见下方「子项目 3」；4 条关键扰动均独立
改坏、只跑相关用例确认 FAIL 后还原。

再前一轮（36 条）的改动同样是**纯增量**：新增 FINS（欧姆龙）主站与仿真从站。编解码 14 条
（`Uic.Codec.Fins`：区名↔区代码字/位两套、地址越界拒绝、0101/0102 黄金帧、
响应 SID/命令/长度校验、结束码→错误类别、FINS/TCP 外层帧长度与命令字、
节点握手请求与「响应即分配节点」）、从站 6 条（`Uic.Sim.Fins`：字/位读写回环、
结束码映射、UDP 单数据报、TCP 握手分配节点、TCP 半包读）、主站回环 15 条
（`Uic.Driver.Fins`：工厂注册、探活读 CIO:0、TCP/UDP 字读、TCP 半包、写字与位、
UDP 超时作用域、TCP 断线重连、错 SID 拒绝、远端结束码映射、读窗口 5 条）、
`uic sim` 端到端 1 条。另外 `contract/drivers_expose_registered_protocols` 的协议数
断言随注册了 `fins` 从 10 改为 11。

`bacnet/*` 当前 70 条；子项目增量拆分与各项扰动验证见下方「子项目 2：BACnet/IP 剩余能力」。

本轮（434 条）的改动是**纯增量**：补齐北向 `/api/v1/commands` 两条此前无断言的错误分类——
`contract/command_rejects_missing_parameter`（命令缺必填参数，如 `driver.restart` 不带 `device`：400 +
`request.missing_parameter`、消息点名缺失的参数名；用静态 Admin Token 发命令，正是要把「权限」这条岔路排除掉，
确认落到的是参数校验本身，与 403 auth.forbidden、`request.unknown_action` 是三件不同的事）与
`contract/command_requires_confirm_for_destructive_actions`（`config.rollback`/`outbox.drop` 这类会切整份配置、
丢待投递数据的破坏性命令忘带 `confirm:true` 时被 400 + `request.confirm_required` 拦在执行之前，用例同时钉住配置
版本未被改动）。这两条都是 northbound-api.md 错误表里明列的 400 码，但全测试套件此前只有
`AuthRolesAreEnforced` 测过 viewer 越权被 403 拦，Admin 级走到命令执行器的请求校验这条路从未被断言。
本轮已直接复跑验证：两条各 1 条全绿（恢复后 3.9 s），非空验证见提交说明（把错误码改成 `request.invalid` 后
两条用例均在「code 命名」断言上精确 FAIL）。整组 `--filter contract/` 全绿（见提交说明）。由于这两条不改动
任何既有用例的判定，全量通过/失败结论不受影响，故全量汇总数字留待下一次腾空复跑时如实量取填入上方
（前一轮全量在 NTFS 高负载下于 `contract/*` 组后被截断、未跑到汇总，故不写「全绿」假数字）。

1c 任务 14（`dataType` 14 值 → Snet 40 值）的用例增减**净为零**：

- 删除 3 条随 BCD 退出的用例：`codec/bcd_roundtrip`、`loopback/bcd_round_trip`、
  `golden/read_holding_bcd16`（连 `testdata/golden/read_holding_bcd16.json` 一起删——
  Snet 没有 BCD 类型，旧线名 `bcd16`/`bcd32` 只在读历史时折成 `uint16`/`uint32`）；
- 新增 3 条把「40 值的线契约」钉住：`codec/alias_types_share_bytes_and_keep_identity`
  （六组别名字节相同、解码后类型不合并）、`csv/accepts_wire_names_and_rejects_unknown_type`、
  `config/accepts_wire_names_and_rejects_unknown_type`（配置写出→读回、数组线名的寄存器宽度
  走 `ElementType`、拼错必须报错而不是静默变 `uint16`）。

1c 任务 15（`Address` → `AddressName`）用例**净减 8 条**：删除了整个 `PlannerTests`
（8 条）——读规划器随 `ReadPlanner` 一起下线：`ReadPlanner` 是结构化地址时代「按寄存器
窗口规划一次读」的产物，地址收口为不透明文本后不再存在。其余用例改写而非删除：结构化
地址断言改走驱动层 `PointAddress`/`Addr()`（`AddressText.Parse(point.AddressName)`），
`daq/session_maps_points_to_address` 的 `AddressExtendParam` 仍钉住 area/offset/kind
的无损承载；MqttDaq / LegacyDaq 的回包改为按 `AddressName` 键。

全量实测（同一份代码、`load average` ~2）：

```
--opcua    542 passed, 0 failed, 0 skipped · 196.0 s
无 --opcua  537 passed, 0 failed, 5 skipped · 196.6 s
```

### 子项目 2：三菱 MC 3E

补第一个 Wave 2 缺失协议，并把 MC 从站接进 `uic sim` 与示例配置后，全量实测（同一份代码）：

```
--opcua    584 passed, 0 failed, 0 skipped · 314.8 s
无 --opcua  579 passed, 0 failed, 5 skipped · 284.1 s
```

增量 = 42 条：地址文本十六进制 3 条（`address/hex_offset_variants` 等）、MC 编解码 16 条（`mc/read_word_request_frame`
等纯函数黄金帧）、驱动基础 4 条（`mc/basics_*`）、从站 smoke 1 条（`mc/slave_round_trips_one_frame`）、
主站↔从站回环 17 条（`mc/probe_*` … `mc/devices_do_not_share_a_session`）、`uic sim` 端到端 1 条
（`mc/sim_mode_demo_config_reads_every_point`）。`mc/` 整组 39 条。

回环 17 条的逐条扰动（每项**独立**改坏 → 只跑相关用例确认 FAIL → 还原，16 项全部验过）：

| 改坏点 | 命中用例与报错 |
|---|---|
| 窗口合并条件改成「只比对起点」（`Offset != startOffset`） | `mc/read_word_registers` 的 `contiguous words share one request: expected <1>, got <2>`；`mc/many_words_split_into_windows` 的 `expected <2>, got <500>` |
| 位点也按字窗口切（`AppendWindows(bitPoints, bits:false)`） | `mc/read_mixed_word_and_bit_devices` 抛 `NullReferenceException`（位回包被当字解码） |
| `.bit` 提取读相邻位（`Bit(word, bit+1)`） | `mc/read_word_bit` 的 `D20.3 is set: expected <True>, got <False>` |
| 读回包不做每字字节对调 | `mc/read_word_registers` 的 `D100 = 0x1234: expected <4660>, got <13330>` |
| 写请求不把寄存器对调成线上小端 | `mc/write_then_read_back` 的 `D50 holds the low word: expected <22136>, got <30806>` |
| `.bit` 写整字覆盖而不是读-改-写 | `mc/write_word_bit_preserves_neighbours` 的 `only bit 2 was cleared: expected <251>, got <0>` |
| 字软元件 `bool` 缺 `.bit` 不拒绝 | `mc/bool_without_bit_is_rejected` 的 `expected <DataTypeError>, got <Normal>` |
| 位软元件不要求 `bool` | `mc/wrong_type_for_device_is_rejected` 的 `expected <DataTypeError>, got <Normal>` |
| 端码类异常落进泛 catch（`Address` → `Exception`） | `mc/out_of_range_is_address_error` 的 `expected <DataTypeError>, got <Exception>` |
| 单点超 480 字的质量改成 `Exception` | `mc/oversized_single_point_names_limit` 的 `expected <DataTypeError>, got <Exception>` |
| 读窗口上限从 480 改成 1000 | `mc/many_words_split_into_windows` 的 `p0: quality (… 500 point(s) exceed the 480-unit request limit)` |
| 断线后既不拆流也不重开（`CloseStreamAsync` 空转 + `_stream is not null` 直接返回） | `mc/reconnect_after_peer_closes` 的 `last error: tcp/write Connection: … Broken pipe` |
| `pcNo` 上限放宽到 0xFFFF | `mc/label_out_of_range_is_rejected` 的 `labels.pcNo=300 越界被拒: expected DriverException, nothing was thrown` |
| `DeviceId` 置空（所有设备同一池键） | `mc/devices_do_not_share_a_session` 的 `distinct devices never share an IDaq instance` |
| 单 bit 写恒打包成 ON（`PackSingleBit` 恒 0x10） | `mc/write_bit_toggles_only_that_bit` 的 `M1 was cleared: expected <False>, got <True>` |
| 数组点解码长度固定 2 字节 | `mc/array_point_reads_all_elements` 抛 `NullReferenceException`（数组退化成标量） |

断线重连这一项要**同时**关掉「拆流」与「重开」才会 FAIL：只关其中一个，另一条机制仍然
能把会话救回来——这正是它值得单列的原因。沉默超时没有单独扰动：超时来自传输层
（`TcpByteStream` 读超时取 `channel.ConnectTimeout`），不是 MC 自己的分支。

任务 15 的逐条扰动（改坏 → 只跑相关用例确认 FAIL → 还原，已全部还原并复跑）：

| 改坏点 | 命中用例与报错 |
|---|---|
| 去掉 `Point.AddressName` 非空校验（`Validation.cs`） | `config/rejects_twenty_invalid_shapes` 的 `point without an address name` 与 `config/four_address_kinds_validate` 的 `a point without an address was accepted` 双双 FAIL |
| 迁移寄存器地址时丢掉区名（`TryFormatLegacyAddress` 用固定串替 `area`） | `config/four_address_kinds_validate` 的 `register address migrates to text: expected <"holding:4">, got <"PERTURB:4">` |
| 给 `DriverDto` 加回 `capabilities` 字段 | `contract/drivers_expose_registered_protocols` 的 `expected <"id,name">, got <"capabilities,id,name">`（任务 16 引入的精确键集） |

逐条扰动（每项改坏 → 只跑相关用例确认 FAIL → 还原，已全部还原并复跑）：

| 改坏点 | 命中用例与报错 |
|---|---|
| `ToWire(Double)`→`double`、`ParseDataType("float64")`→`Float` | `json/enums_are_lowercase_wire_names`；`config/..._unknown_type` 的 `legacy float64 still loads: expected <Double>, got <Float>` |
| `ToWire(ByteArray)`→`bytearray` | `ByteArray still writes as bytes: expected <"bytes">, got <"bytearray">`（原先只做自往返的断言**拦不住**，已补字面量断言） |
| `TryParseDataType` 未知名字返回 `true`（静默降级 `uint16`） | `csv/...` 的 `a misspelled type is rejected instead of becoming uint16`、`json/...` 的 `unknown wire names are a parse failure` |
| `ElementType(UInt16Array)`→`Float` | `uint16array x 3 occupies 3 registers: expected <3>, got <6>`（原有用例只覆盖 `dataType:"uint16"` + `count`，已补数组线名断言） |
| `ValueCodec` 只认 `Float`、不认 `Single` 别名 | `NotSupportedException: type Single is not decodable`（别名在编解码侧此前零断言） |

### 子项目 2：EtherNet/IP + CIP（该轮结束时基线）

补第二个 Wave 2 缺失协议（罗克韦尔/AB，Class 3 unconnected + UCMM）后，全量实测（同一份代码）：

```
--opcua    621 passed, 0 failed, 0 skipped · 199.1 s
无 --opcua  616 passed, 0 failed, 5 skipped · 172.3 s
```

增量 = 37 条，全部落在 `eip/` 组内：地址方言与封装/CIP 报文/类型的纯函数黄金帧 19 条
（`eip/address_*`、`eip/encap_*`、`eip/register_session_*`、`eip/unregister_session_golden`、
`eip/read_tag_golden`、`eip/write_tag_golden`、`eip/get_attributes_golden`、`eip/ucmm_read_golden`、
`eip/type_marker_maps`、`eip/sint_is_rejected`、`eip/status_maps_to_quality`、
`eip/read_response_parses_scalar_and_array`、`eip/basics_*`）、进程内从站 3 条
（`eip/slave_round_trips_one_frame`、`eip/slave_write_and_unknown_tag`、`eip/slave_udp_round_trips`）、
主站↔从站回环 15 条（`eip/probe_establishes_full_session` … `eip/devices_do_not_share_a_session`）。

回环 15 条走的是**真链路**：`EipCipFactory` → `EipCipDaq` → `DaqSession` → 真 TCP/UDP 从站，
不是替身字节流；会话句柄生命周期、SendRRData 封装、CIP 路径与类型码、逐点失败粒度、断线重连
全部在生产路径上跑。逐条扰动（每项**独立**改坏 → 只跑相关用例确认 FAIL → 还原，10 项全部验过）：

| 改坏点 | 命中用例与报错 |
|---|---|
| 通道端口错位（`Port + 1`） | `eip/probe_establishes_full_session`：注册会话/探活连不上 |
| 重连时丢弃新句柄（`_ = RegisterSessionAsync(...)`） | `eip/reconnect_after_peer_closes`：重连后沿用旧句柄被拒 |
| 类型校验写死 `CipTypes.DInt` | `eip/read_real_tag`、`eip/write_bit_tag`：REAL/BOOL 回包被判类型不符 |
| CIP `0x05` 归为 `Protocol` 而非 `Address` | `eip/unknown_tag_is_address_error` 的 `expected <DataTypeError>, got <Exception>` |
| 文件设备标成 `dialect: symbolic` | `eip/read_mixed_dialects`：`N7:0` 被当符号标签解析失败 |
| seed 名与点位地址大小写不一致（`Motor1.run`） | `eip/read_scalar_tag`：`path destination unknown` |
| 从站接受任意会话句柄（删掉 `_sessions.ContainsKey`） | `eip/slave_round_trips_one_frame`：注销后的旧句柄仍被服务（应为 `0x0064`） |
| 对象读改走 ReadTag（不进 `GetAttributesSingle`） | `eip/read_object_identity`：属性路径被当标签路径 |
| 放过「地址 `[n]` 与点位 `count` 不一致」 | `eip/bad_targets_never_reach_the_wire`：矛盾配置发了帧 |
| 回包宽度检查弱化成「只挡太短」（`!=` → `<`） | `eip/object_attribute_width_must_match`：32 字节 `product_name` 被截成 2 字节「正常数字」 |

其中两条值得单列：**从站句柄校验**与**宽度恰好相等**。前者若从站迁就旧句柄，「主站重连忘了
重新注册」会一直读到好值，回环永远发现不了；后者是属性回包（不带类型码）唯一的交叉校验，
弱化成「只挡太短」就会把定长字符串域静默截断成任意数字。

`eip/` 组不接 `uic sim`（`Uic.Sim.EipCip` 只在进程内），因此没有 MC 那样的 `sim_mode_*`
端到端用例；示例 `examples/eip-cip-loopback.json` 由 `config/repository_examples_validate`
保证能过 `check`。

### 子项目 3：EtherNet/IP + CIP 补齐（6 Wave，当前基线）

在原有「unconnected + UCMM」之上按 6 个 Wave 补齐 EtherNet/IP + CIP，增量 56 条：
`eip/*` 从 37 增至 **83**（+46），另新增 `acd/*` 5 条、`value_struct/*` 5 条。全量实测见本文开头：
默认 748 passed / 5 skipped，`--opcua` 753 passed。仍未做 Class 1 I/O（RPI 周期采样）、
CIP Security、多维数组与写对象属性。

| Wave | 数量 | 内容与代表用例 |
|---|---:|---|
| 1 · 连接传输 | 11 | ForwardOpen/LargeForwardOpen 请求与响应黄金帧、SendUnitData 从站帧、序号递增回环：`eip/forward_open_golden`、`eip/forward_open_parses_response`、`eip/forward_open_rejects_oversized_size`、`eip/large_forward_open_golden`、`eip/send_unit_data_golden`、`eip/unit_data_sequence_roundtrip`、`eip/slave_forward_open_and_unit_data`、`eip/connected_transport_round_trips`、`eip/connected_large_packet_falls_back`（大包被拒 0x08 回退 500B）、`eip/connected_sequence_resync_after_reconnect`、`eip/basics_reads_transport_slot_large_packet` |
| 2 · 批量与位寻址 | 16 | MultipleService 组帧/逐项状态/截断拒绝、MaskedWrite(0x4E) 黄金帧、EPATH 端口段与 Slot 路由、符号位段、分片读写黄金帧：`eip/multiple_service_golden`、`eip/multiple_service_parses_each_status`、`eip/multiple_service_rejects_truncated`、`eip/masked_write_golden`、`eip/port_segment_golden`、`eip/slot_port_segment_golden`、`eip/symbolic_bit_segment`、`eip/symbolic_mnemonic_bit_stays_symbol`、`eip/read_tag_fragmented_golden`、`eip/write_tag_fragmented_golden`、`eip/batch_read_splits_and_merges`、`eip/bit_write_uses_masked_write`、`eip/slave_multiple_service_reads_each_item`、`eip/slave_multiple_service_reports_item_status`、`eip/slave_fragmented_read_and_write`、`eip/slave_masked_write_bit` |
| 3 · 值模型 + UDT 结构体 | 15 | 结构模板解析（成员/BOOL 别名/STRING 0x0FCE）、按偏移解码标量与 BOOL/数组、编码往返与未知成员拒绝、句柄三级解析、真 TCP 结构体回环；`ValueStruct` 值模型：`eip/struct_template_parses_members`、`eip/struct_template_bool_alias_bit`、`eip/struct_template_string_0fce`、`eip/struct_decode_scalars_by_offset`、`eip/struct_decode_bool_bit_and_array`、`eip/struct_encode_roundtrip_is_byte_exact`、`eip/struct_encode_rejects_unknown_member`、`eip/struct_handle_resolve_three_levels`、`eip/struct_handle_resolve_fails_loudly`、`eip/struct_round_trips_over_tcp`，以及 `value_struct/*` 5 条 |
| 4 · 在线变量树 | 9 | Symbol Object(0x6B) 0x55 属性列表、ExternalAccess 映射、父子树与惰性 children、CRC 反查、身份短名回退、真 TCP 在线枚举：`eip/symbol_attribute_list_parses`、`eip/symbol_external_access_maps`、`eip/symbol_tree_builds_parents`、`eip/symbol_tree_lazy_children`、`eip/symbol_crc_reverse_lookup`、`eip/get_instance_attribute_list_golden`、`eip/identity_short_description_fallback`、`eip/browse_online_tree_and_describe`、`eip/slave_template_and_symbol_list` |
| 5 · `.acd` 离线解析 | 5 | Studio 5000 `.acd`（zip）里的 tag XML 树、ExternalAccess 组件、旧版 v20 访问字段、gzip 成员、截断归档拒绝：`acd/reads_tag_xml_tree`、`acd/reads_external_access_comps`、`acd/reads_legacy_v20_access`、`acd/reads_gzip_member`、`acd/rejects_truncated_archive` |
| 6 · 集成 / 仿真 / 文档 | 0 | 驱动接入真实 TCP 从站、从站故障注入（LargeForwardOpen 拒绝、序号错位、CipRequestFrames 计数）、文档与追溯表同步；本 Wave 不新增用例编号，回环与注入落在 Wave 1/2/3 的用例里 |

关键扰动（每项独立改坏、只跑相关用例确认 FAIL，再还原）：

| 改坏点 | 命中用例与报错 |
|---|---|
| SendUnitData 序号不自增（`_sequence` 固定为 1） | `eip/connected_sequence_resync_after_reconnect`：`each unit-data frame increments the sequence: expected <2>, got <1>` |
| 批量读不分片（包预算改成 `int.MaxValue`） | `eip/batch_read_splits_and_merges`：`50 tags split into exactly two MultipleService frames: expected <2>, got <1>` |
| 位写整字覆盖（`andMask` 置 0） | `eip/bit_write_uses_masked_write`：`masked write sets bit0 while preserving bits 1 and 3: expected <11>, got <1>` |
| LargeForwardOpen 被拒后不回退（catch 只认 `Timeout`） | `eip/connected_large_packet_falls_back`：`fallback read (... forward_open Unsupported: service not supported (status 0x08))` |

新增的 8 条真 TCP 回环（`connected_transport_round_trips`、`connected_large_packet_falls_back`、
`batch_read_splits_and_merges`、`struct_round_trips_over_tcp`、`bit_write_uses_masked_write`、
`browse_online_tree_and_describe`、`connected_sequence_resync_after_reconnect`、
`basics_reads_transport_slot_large_packet`）都走真实 `EipCipFactory`/`EipCipDaq`、`DaqSession`
与进程内 `EipTcpSlaveServer`（端口取 0 由系统分配）。`eip/` 组仍不接 `uic sim`
（`Uic.Sim.EipCip` 只在进程内）；示例 `examples/eip-cip-loopback.json` 由
`config/repository_examples_validate` 保证能过 `check`。

### 子项目 2：BACnet/IP 剩余能力（该轮结束时基线）

补齐 BACnet/IP 的协议口径、数组索引/写优先级、RPM、响应分段与 COV 后，`bacnet/*` 共 70 条：

| 阶段 | 数量 | 内容 |
|---|---:|---|
| 原核心闭环基线 | 30 | 16 条 codec/地址、13 条主站↔从站回环、1 条 `uic sim` 端到端 |
| 任务 1–5：codec 与地址 | +22 | I-Am / ReadProperty-ACK 协议修正、对象地址索引/优先级、RPM、分段与 COV 黄金帧 |
| 任务 7：数组索引/优先级回环 | +4 | `read_array_element`、`write_array_element_and_priority`、`read_with_priority_is_rejected`、`array_point_with_index_is_rejected` |
| 任务 8：RPM 回环 | +7 | 批量单请求、逐属性部分失败、auto 回退、require 不回退、off 逐点读、大组分片、坏地址逐点错误 |
| 任务 9：分段响应回环 | +2 | 长字符串完整重组/SegmentACK、只发首段时有界超时 |
| 任务 10：COV 回环 | +5 | 初始值与更新、迟到通知/退订、过滤其他 pid、拒绝重复订阅、部分失败回滚 |
| **当前合计** | **70** | 38 条 codec/地址 + 31 条主站↔从站回环 + 1 条 `uic sim` 端到端 |

任务 6 只把请求内收包改成常驻接收泵，没有新增用例。任务 7–10 的新增回环都通过真实 UDP、
`BacnetFactory`/`BacnetDaq`、`DaqSession` 与内置从站运行；COV 用例走 `ISubscriptionSession`
回调路径。该轮结束时全量实测：默认 656 passed / 5 skipped，`--opcua` 661 passed。

关键扰动（每项独立改坏、只跑相关用例确认 FAIL，再还原）：

| 改坏点 | 命中用例 |
|---|---|
| ReadProperty-ACK 值标签从 `[3]` 偏移；或地址格式化丢索引 | `bacnet/read_property_ack_value_tag_is_three`、`bacnet/object_address_round_trips` |
| ACK 数组索引一致性校验移除；WriteProperty 漏 `[2]` 索引 | `bacnet/read_property_ack_checks_array_index`、`bacnet/write_array_element_and_priority` |
| RPM 不按 `(property,index)` 匹配；auto 删除回退；require 也回退；分片条件反转 | `bacnet/rpm_partial_failure_marks_only_that_point`、`bacnet/rpm_falls_back_when_device_rejects`、`bacnet/rpm_require_does_not_fall_back`、`bacnet/rpm_chunks_large_request` |
| 末段仍置 more-follows；不回 SegmentACK；重组保留 5 字节段头；请求超时预算越过断言上限 | `bacnet/segmented_response_reassembles`、`bacnet/segmented_response_timeout_does_not_hang` |
| COV 值按 `[3]` 解析；不校验 subscriber id；退订不清 `_cov`；部分失败不回滚 | `bacnet/cov_subscription_delivers_initial_and_update`、`bacnet/cov_notification_ignores_other_subscriber`、`bacnet/cov_unsubscribe_stops_notifications`、`bacnet/cov_subscribe_failure_rolls_back_partial` |

### 子项目 2：FINS 主站（该轮结束时基线）

按「纯自研」补齐欧姆龙 FINS 后，`fins/*` 共 36 条：

| 层 | 数量 | 内容 |
|---|---:|---|
| codec / 地址 / 配置（`Uic.Codec.Fins`、`FinsBasics`） | 14 | 区名↔区代码（CIO/WR/HR/AR/DM + EM0..12 的 word 与 bit 两套）、地址往返与未知区/越界 bank/越界位拒绝、0101/0102 UDP 黄金帧、响应 SID + MRC/SRC + 长度校验、请求 count 与 data 长度守卫、结束码→`ErrorKind`、FINS/TCP 外层帧长度与命令字、节点握手请求与「响应即分配节点」、节点/传输配置校验 |
| 从站（`Uic.Sim.Fins`） | 6 | 字/位读写回环、结束码映射、UDP 单数据报一帧、TCP 握手分配 client node、TCP 半包读 |
| 主站回环（`Uic.Driver.Fins` + 内置从站） | 15 | 工厂注册、探活读 `CIO:0`、TCP/UDP 字读、TCP 半包、字写与位写、UDP 超时作用域、TCP 断线重连、错 SID 拒绝、远端结束码映射、读窗口 5 条（相邻字/位合帧、空洞与跨区不合并、500 字切窗、数组按寄存器占窗） |
| `uic sim` 端到端 | 1 | 示例配置的 `fins-tcp-1` / `fins-udp-1` 两台设备经真实从站各读全部点位 |
| **合计** | **36** | |

回环用例都通过真实 `FinsFactory`/`FinsDaq`、`DaqSession` 与 `FinsSlaveServer`
（TCP 或 UDP，端口取 0 由系统分配）运行。该轮结束时全量实测：默认 692 passed / 5 skipped，
`--opcua` 697 passed。`contract/drivers_expose_registered_protocols` 的协议数断言随
`fins` 注册从 10 改为 11。

关键扰动（每项独立改坏、只跑相关用例确认 FAIL，再还原）：

| 改坏点 | 命中用例 |
|---|---|
| 区表把 word/bit 区代码对调（`CIO` 用 `0x30` 建字请求） | `fins/area_codes_match_w342`、`fins/read_word_request_frame_udp` |
| 响应不再比 SID（`expectedSid` 忽略） | `fins/response_checks_sid_command_and_length`、`fins/driver_rejects_wrong_sid` |
| FINS/TCP 外层 length 按「含 magic 之后全部字节」而不是「magic+length 之后的字节」 | `fins/tcp_frame_validates_length_and_command` |
| 结束码 0x1101..0x1104 折成 `Protocol` 而非 `Address` | `fins/end_codes_map_to_error_kinds`、`fins/driver_maps_remote_end_codes` |
| driver 读只按 `Connection` 之外也重试（写也重试） | `fins/driver_writes_word_and_bit`（写变成两次动作） |
| 读窗口把空洞也并进同一窗（`Start == end` → `Start < end`） | `fins/read_does_not_merge_across_gap_or_area`（`DM:105` 读到空洞里的 0） |
| 点位 span 按元素个数而不是 `ValueCodec.ElementBytes × 元素数 / 2` | `fins/reads_numeric_array_with_value_codec`（窗口 4 字节、需 8 字节） |
| `DemoConfig` 的 TCP 通道端口错一位；再单独去掉端口断言 | `fins/sim_mode_demo_config_reads_tcp_and_udp_points`（端口断言 FAIL / 探活 `Connection refused` FAIL） |

**bit 与 word 的分窗**和**写不合并**是本轮的两处结构性取舍，各有一条用例把「合错」变成
可观测的错误值：混窗时从站只会按先出现的 area code 解释整段数据，而写合并会把一次
「ON 再 ON」变成两次真实动作。前者由 `read_adjacent_bits_in_one_request` 与
`read_does_not_merge_across_gap_or_area` 钉住，后者在 `WriteAsync` 里逐点发帧、由
`driver_writes_word_and_bit` 的请求计数钉住。

### 子项目 4：ADS/AMS 主站（该轮结束时基线）

按「纯自研」补齐 Beckhoff TwinCAT ADS/AMS 主站与仿真从站后，`ads/*` 共 **35** 条：

| 层 | 数量 | 内容 |
|---|---:|---|
| codec / 地址 / 配置（`Uic.Codec.Ads`、`AdsBasics`） | 19 | NetId 文本 `a.b.c.d.e.f` ⇄ 6 字节（往返 + 坏八位组拒绝）；32 字节 AMS 头黄金帧、响应位置位与字段解析、短帧拒绝；Read/Write/ReadWrite 请求黄金帧；Read 响应解析与错误码抛 `DriverException`；ReadState/ReadDeviceInfo 响应黄金帧；GET_SYMHANDLE_BYNAME（ReadWrite）/SYMVAL_BY_HANDLE/RELEASE 请求黄金帧；句柄响应解析；AMS 错误码→`ErrorKind`；`0x711` 可重建；`AdsBasics` 通道标签、默认源端口/NetId、缺 targetNetId 拒绝 |
| 主站（`Uic.Driver.Ads`，假字节流） | 7 | 工厂注册、符号读（两次读只取一次句柄）、符号写、ReadWrite 命令、InvokeId 错配帧丢弃、`0x711` 重建句柄并重读、ReadState 探活 |
| 主站↔从站真 TCP 回环（`Uic.Sim.Ads`） | 5 | 小端 Int32 经 DCBA 解码 + 句柄缓存、写入回读、`0x711` 自愈后恢复、未知符号坏点、丢响应超时 |
| `uic sim` 端到端 | 1 | 示例配置的 `ads-1` 设备经真实从站 `Probe` + 读全部点位（温度合理区间、Bool/UInt32 类型正确） |
| **合计** | **35** | |

回环用例都通过真实 `AdsFactory`/`AdsDaq`、`DaqSession` 与 `AdsSlaveServer`
（AMS/TCP，端口取 0 由系统分配）运行。该轮结束时全量实测：默认 783 passed / 5 skipped，
`--opcua` 788 passed / 0 skipped。`contract/drivers_expose_registered_protocols` 的协议数
断言随 `ads` 注册从 11 改为 12。

关键扰动（每项独立改坏、只跑相关用例确认 FAIL，再还原）：

| 改坏点 | 命中用例 |
|---|---|
| AMS 头 TargetPort 改大端 | `ads/ams_header_golden`、`ads/ams_header_parse_fields` |
| Read 响应的 Length 改大端；ReadDeviceInfo 的 Build 改大端 | `ads/read_response_parses_data`、`ads/device_info_response_golden` |
| 索引组写错（GET_SYMHANDLE 用 `0xF005`）；KindOf 的 `0x6` 写错 | `ads/symhandle_byname_request_golden`、`ads/error_code_maps_kind` |
| `AdsBasics` 默认源端口写死成 851 | `ads/basics_defaults_source_port_and_netid` |
| 去掉 InvokeId 比对（取首条响应） | `ads/driver_ignores_wrong_invoke_id`（`expected <8>, got <7>`） |
| 句柄缓存改为不命中 | `ads/driver_reads_symbol_with_fake_stream`（第二次读缺响应） |
| `0x711` 自愈分支短路为 false | `ads/driver_rebuilds_handle_on_711`（直接抛 `0x711`） |
| 从站 `SeedInt32` 改大端 | `ads/loopback_reads_symbol_over_tcp`（`1234` ≠ `-771489792`） |
| 从站未知符号守卫改放行 | `ads/loopback_missing_symbol_is_bad_quality`（`Normal` ≠ `Exception`） |
| `DemoConfig` 的 ADS 通道端口写死 48898 | `ads/sim_mode_demo_config_reads_points`（实际端口≠48898） |

**GET_SYMHANDLE 走 ReadWrite 而不是 Write** 是本轮的结构性修正：它要写符号名 + NUL、
再读回 4 字节句柄，Write 服务没有响应数据。`ads/symhandle_byname_request_golden` 与从站
回环一起把它钉死，Task 3 的黄金帧测试也随这次修正同步更新。

**值点位必须 `DCBA`** 与**只做整段反转**是本轮另一处取舍：ADS 线上是 PLC 原生小端，
驱动只做「整段字节翻转」，数组逐元素重排交给 `Uic.Driver.ValueCodec`，不写第二份数组
字节序实现。

### 子项目 5：IEC 60870-5-104 主站（当前基线）

按「纯自研」补齐 IEC 60870-5-104 主站与仿真从站后，`iec104/*` 共 **45** 条：

| 层 | 数量 | 内容 |
|---|---:|---|
| codec / 地址（`Uic.Codec.Iec104`） | 21 | APDU 起始字节+长度自定界（无 TPKT/COTP）；APCI I/S/U 帧、15 位序号编解与回绕；ASDU 头 VSQ/COT/CA；type 1/9/13/45/50/100/103 编解码黄金帧；CP56Time2a 七字节；SIQ/QDS 质量位→`QualityType`；`ca:ioa` 地址与 `ca`/`ioa` 越界拒绝 |
| 从站纯函数（`Uic.Sim.Iec104.Iec104SlaveHandler`） | 5 | 总召唤→激活确认+COT=20 快照+S 帧结束标记；单点命令应用+激活确认；设定命令应用+确认；时钟同步确认；未命中 IOA→COT=47 否定确认 |
| 主站连接/回环（`Uic.Driver.Iec104` + `Uic.Sim.Iec104`） | 21 | STARTDT/STOPDT/TESTFR、总召唤探活、断线重连；总召唤快照→逐点位类型映射（Bool/16 位/32 位与浮点）；数组按连续 IOA + `ValueCodec` DCBA；缺失 IOA 坏点；IV/NT 质量映射；读重连；单点/设定命令与否定确认、命令不自动重发（共 24 条主站侧用例） |
| `uic sim` 端到端 | 1 | 示例配置的 `iec104-1` 设备经真实从站 `Probe` + 读全部点位（温度/压力合理区间、计数 UInt32、运行状态 Bool） |
| **合计** | **45** | |

回环/读/写用例都通过真实 `Iec104Factory`/`Iec104Daq`、`DaqSession` 与
`Iec104SlaveServer`（APDU 直载 TCP，端口取 0 由系统分配）运行。该轮结束时全量实测：
默认 828 passed / 5 skipped，`--opcua` 833 passed / 0 skipped。
`contract/drivers_expose_registered_protocols` 的协议数断言随 `iec104` 注册从 12 改为 13。

关键扰动（每项独立改坏、只跑相关用例确认 FAIL，再还原）：

| 改坏点 | 命中用例 |
|---|---|
| 快照 key 用 CA 而非 IOA | `iec104/driver_reads_single_and_measured_points` |
| 数组元素丢 `+i`（都读同一 IOA） | `iec104/driver_reads_numeric_array_with_value_codec` |
| 质量恒为 Normal（抹掉 QDS 位） | `iec104/driver_read_quality_maps_bad_and_uncertain` |
| 去掉 Connection 重连分支 | `iec104/driver_read_reconnects_on_link_failure` |
| 缺失 IOA 不记坏点 | `iec104/driver_marks_missing_ioa_as_bad` |
| 漏判 P/N（否定确认当成功） | `iec104/driver_write_rejects_negative_confirm` |
| 单点命令值取反 | `iec104/driver_writes_single_command` |
| 设定值编码错值 | `iec104/driver_writes_setpoint_float` |
| 命令自动重发一次 | `iec104/driver_write_does_not_autoretry` |
| 从站快照漏发 S 帧结束标记 | `iec104/slave_interrogation_returns_snapshot_and_end_marker` |
| 从站命令不回确认 | `iec104/slave_single_command_applies_and_confirms` |
| 从站否定确认不带 P/N 位 | `iec104/slave_unknown_ioa_rejects_with_cot_47` |
| 从站不应用设定值 | `iec104/slave_setpoint_applies_and_confirms` |
| 从站时钟同步不回确认 | `iec104/slave_clock_sync_confirms` |
| `DemoConfig` 温度点指向不存在的 IOA | `iec104/sim_mode_demo_config_reads_iec104_points` |
| 驱动不把 `UInt32` 映射到 type 13 | `iec104/sim_mode_demo_config_reads_iec104_points`（计数点坏质量） |

**APDU 直载 TCP**（`0x68`+长度自定界）是本轮的结构性修正：IEC 104 **没有 TPKT、没有 COTP、
没有 CR/CC 握手**——那些属于 S7comm 的 ISO-on-TCP 封装。这一点在 spec/plan 早期曾写错，已在
`b482138` 一并改正，并由 `Iec104Apdu`/`Iec104Apci` 的分帧黄金帧钉死。

**每次读都重发总召唤**是本轮读模型的取舍：网关是轮询模型，跨调用缓存快照会返回陈旧值；
每轮按 CA 重发一次、从整站快照逐点位取值，才能保证「同一时刻的一致性」。`iec104/*` 的读用例
全部对着从站实际发出的线上字节断言，不靠内部状态对拍。

### 子项目 6：Modbus 传输矩阵（当前基线）

把「怎么收发一帧」从帧格式里抽出来（`IFramingChannel`），再补三个链路变体后，
`modbus-rtu-over-tcp/*`、`modbus-ascii-over-tcp/*`、`modbus-udp/*` 各 2 条：

| 分组 | 数量 | 内容 |
|---|---:|---|
| `modbus-rtu-over-tcp/*` | 2 | `rtu_frame_round_trip_over_stream`：`LoopbackStream` 注入 `StreamFramingChannel`，从站按 `ModbusRtuFrame` 回包，断言写出首字节是站号（不是 MBAP 事务号）、长度 = unit+pdu+crc16、返回 PDU 正确；`basics_maps_transport_to_tcp`：transport=tcp、协议 id、无 serial 选项、分帧层是 `StreamFramingChannel` |
| `modbus-ascii-over-tcp/*` | 2 | `ascii_frame_round_trip_over_stream`：写出以 `:` 起、CRLF 收、PDU 正确；`basics_maps_transport_to_tcp` 同上 |
| `modbus-udp/*` | 2 | `mbap_over_datagram_round_trip`：进程内 `UdpClient` 从站复用 `ModbusTcpFrame`，断言协议 id 0、单元号、PDU 与单条数据报装整帧；`basics_maps_transport_to_udp`：transport=udp、`UdpFraming` |

关键扰动（每项独立改坏、只跑相关用例确认 FAIL，再还原）：

| 改坏点 | 命中用例 |
|---|---|
| `ProtocolOf(RtuOverTcp)` 返回 `modbus-rtu` | `modbus-rtu-over-tcp/basics_maps_transport_to_tcp` |
| `CreateFraming(RtuOverTcp)` 换成 `TcpFraming`（MBAP） | `modbus-rtu-over-tcp/basics_maps_transport_to_tcp` |
| `RtuFraming` 改写出 MBAP 帧 | `modbus-rtu-over-tcp/rtu_frame_round_trip_over_stream` |
| `ProtocolOf(AsciiOverTcp)` 返回 `modbus-ascii` | `modbus-ascii-over-tcp/basics_maps_transport_to_tcp` |
| `CreateFraming(AsciiOverTcp)` 换成 `SerialFramingChannel` | `modbus-ascii-over-tcp/basics_maps_transport_to_tcp` |
| ASCII 帧带错单元号 | `modbus-ascii-over-tcp/ascii_frame_round_trip_over_stream` |
| `CreateFraming(RtuOverTcp)` 换成 `SerialFramingChannel` | `modbus-rtu-over-tcp/basics_maps_transport_to_tcp` |
| `ProtocolOf(Udp)` 返回 `modbus-tcp` | `modbus-udp/basics_maps_transport_to_udp` |
| `ToChannel()` 不再把 Udp 映射成 `udp` | `modbus-udp/basics_maps_transport_to_udp` |
| `UdpFraming` 按 TCP 式「先读头再读 body」 | `modbus-udp/mbap_over_datagram_round_trip`（10 s 守卫判负） |

前两条 ascii/rtu 的 basics 用例最初只断言「分帧类是 RtuFraming/AsciiFraming」，
错接 `SerialFramingChannel` 仍能通过——那正是变体最容易接错的地方，故给两个分帧类加了
`internal Channel` 访问器，断言改成查通道类型；上表「换成 SerialFramingChannel」两行即由此捕获。

### 子项目 7：Modbus 厂商地址映射（`modbus-profile/*` 23 条）

`profile` 是**设备标签**，不是新协议：`addressName` 写 `D100` / `X10` / `MW100`，驱动在
「收集点位」与「写点位」两处把名字归一化成 `area:offset[.bit]`，帧层零改动。测试分三层：

| 层 | 数量 | 内容 |
|---|---:|---|
| 表级 / 文法 | 15 | 8 档 profile 的 `*_table`（基址、分段、八进制、位/字分叉）、`*_rejects`（未确认区 / 越界 / 位号语义）、`octal_and_unknown_area`（`X8` 拒绝、未知区消息带支持集合） |
| 标签 / 单例键 | 2 | `device_label_selects_profile`（`labels.profile` → 档位；缺省/空白 → None）、`unknown_profile_fails_fast`（拼错 → `Unsupported` 且列 8 个合法值） |
| 内置从站回环 | 6 | `delta_dvp_round_trip`（D100/X10/Y10）、`delta_dvp_bit_read`（字内位按位取）、`delta_dvp_bit_write_rejected`（无位写功能码，明确拒绝）、`as300_x_y_words`（X1 输入字 vs X1.3 离散位、Y1 写保持寄存器）、`bad_address_is_point_quality`（坏点 DataTypeError、不拖垮整轮）、`am_md_mx_read`（MD 双字、MX 字节内位） |

扰动 13 项（每项独立改坏 → 只跑相关用例确认 FAIL → 还原）见本文顶部基线的表格；
其中「未知区静默按 `holding:0`」「坏点改成抛异常」「归一化不回填 `AddressName`」三项验证的是
**错误处理形状**，不只是数值对不对——这三处错了会出现「值看着对、读的是别的软元件」或
「一个错地址触发整轮熔断」。

### 子项目 8：三菱 A 兼容 1E 帧（`a1e/*` 28 条）

按 SH-080008-AB 第 18 章落地 A 兼容 1E 二进制帧后，`a1e/*` 共 **28** 条：

| 层 | 数量 | 内容 |
|---|---:|---|
| 报文级（`Uic.Codec.Mitsubishi.Mc1eCodec`） | 16 | 字读 D100×3 / 位读 M100×12 / 字写 D100×3 / 位写 M50×12 黄金帧逐字节；响应解码（字小端、位 2 点/字节且首点在高 4 位）；`00H` = 256 点与 >256 拒绝；`ResponseBodyLength`（结束码 + 期望字节数，没有长度字段）；`5BH`+`10H` → `address_error`、未知端码保留两位十六进制；副头与命令不匹配拒绝；2 字节软元件表 16 项与老世代缺失区全拒；位/字单位错配拒绝 |
| 主站回环（`Uic.Driver.Mitsubishi` + `Uic.Sim.Mitsubishi`） | 12 | 真 TCP + 真 1E 从站：探活、字读、位读、`.bit` 读、写后读回、只翻目标位；正好 256 点一帧（两侧都把 `00H` 读成 256）、300 点切 256+44 两窗、257 点单点失败；3E 标签（`networkNo`/`ioNo`/`stationNo`）在 1E 通道上被拒；PC 号错误落 `DataTypeError`；帧代际进单例键（1E 与 3E 不共用会话） |
| **合计** | **28** | |

用例走真实 `MitsubishiFactory(dialect.Profile, dialect.Encoding, dialect.Frame)`、
`MitsubishiDaq`、`DaqSession` 与 `McTcpSlaveServer(..., McFrameKind.A1E)`（端口取 0 由系统分配）。
1E 没有长度字段，收帧只能按「结束码 + 请求点数」推算——读多一字节，下一帧就整体错位，
所以回环是这条链路唯一能钉住的形态。该轮结束时全量实测：
默认 913 passed / 5 skipped，`--opcua` 918 passed / 0 skipped；
`contract/drivers_expose_registered_protocols` 的协议数断言从 20 改为 21。

关键扰动见本文顶部基线表格（8 项，每项独立改坏 → 只跑相关用例确认 FAIL → 还原）。

### 子项目 9：三菱 A 兼容 1E ASCII 帧（`a1e-ascii/*` 28 条）

按 SH-080008-AB 第 18 章落地 A 兼容 1E **ASCII** 帧后，`a1e-ascii/*` 共 **28** 条：

| 层 | 数量 | 内容 |
|---|---:|---|
| 报文级（`Uic.Codec.Mitsubishi.Mc1eAsciiCodec`） | 16 | 字读 D100×3 / 位读 M100×12 / 字写 D100×3 / 位写 M50×12 黄金帧逐字符（p.404/406/408/410/411）；请求头 24 字符、响应头 4 字符；**没有长度字段、没有 STX/ETX、没有校验和**；软元件码 4 位 hex 在号之前（`D` = `4420` + 号 8 位）；`00` = 256 点与 >256 拒绝；奇数位读响应补 dummy `0`（`30H`）；`5B`+2 字符异常码、未知端码保留原值；副头与命令不匹配拒绝；软元件表与 1E 二进制一致；方言三元组往返（`Mc1eProfiles.Melsec` × `McEncoding.Ascii` × `McFrameKind.A1E`） |
| 主站回环（`Uic.Driver.Mitsubishi` + `Uic.Sim.Mitsubishi`） | 11 | 真 TCP + 真 1E ASCII 从站：探活、字读、位读、奇数位、写后读回、位写只翻目标位；正好 256 点一帧、300 点切 256+44 两窗、257 点单点失败；PC 号错误落 `DataTypeError`；编码进单例键（1E ASCII 与 1E 二进制不共用会话） |
| 从站直对字节（`Uic.Sim.Mitsubishi.McSlaveHandler`） | 1 | `a1e-ascii/slave_handler_round_trip`：handler 直接吃请求字节、回响应字节，钉住「奇数位读补 dummy、写不补」 |
| **合计** | **28** | |

用例走真实 `MitsubishiFactory(dialect.Profile, dialect.Encoding, dialect.Frame)`、
`MitsubishiDaq`、`DaqSession` 与 `McTcpSlaveServer(..., McFrameKind.A1E, McEncoding.Ascii)`（端口取 0
由系统分配）。1E ASCII 同样没有长度字段，收帧只能按「结束码 + 请求点数」推算字符数——读多一个
字符，下一帧就整体错位，所以回环是这条链路唯一能钉住的形态。该轮结束时全量实测：
默认 1044 passed / 5 skipped，`--opcua` 1049 passed / 0 skipped；
`contract/drivers_expose_registered_protocols` 的协议数断言从 23 改为 24。

关键扰动见本文顶部基线表格（5 项，每项独立改坏 → 只跑相关用例确认 FAIL → 还原，sha256 校验）。

### 子项目 10：三菱 iQ-R 4E 帧（`4e/*` 27 条）

按 SH-080008-AB 第 20 章落地 iQ-R **4E** 帧后，`4e/*` 共 **27** 条：

| 层 | 数量 | 内容 |
|---|---|---|
| 报文级（`Uic.Codec.Mitsubishi.Mc4eCodec`） | 17 | 字读 D100×3 / 位读 M100×12 / 字写 D100×3 / 位写 M50×12 黄金帧；请求 15 字节头（副头 6 `54 00`+序号 2+保留 2、路径 5、长度 2、定时器 2）+ 12 字节请求数据；响应 13 字节头 + 端码 2 + 数据；序号固定 `0x0001`、设备号 4 字节、设备码 2 字节（3E 码零扩展）、子命令 `0002`/`0003`；响应长度从端码算（偏移 11）；`D4 00` 副头校验；端码 `0xC0xx` 分类；960/7168 上限；字软元件位读拒绝；方言三元组往返 |
| 主站回环（`Uic.Driver.Mitsubishi` + `Uic.Sim.Mitsubishi`） | 9 | 真 TCP + 真 4E 从站：探活、字读、位读、字内位、写后读回、位写只翻目标位；1000 点切 960+40 两窗、961 字单点切不动报配置错；帧代际进单例键（4E 与 3E 不共用会话） |
| 从站直对字节（`Uic.Sim.Mitsubishi.McSlaveHandler`） | 1 | `4e/slave_handler_round_trip`：handler 直接吃请求字节、回响应字节，钉住「序号/路径回显、子命令 `0002/0003` 归一化、响应长度从端码算」 |
| **合计** | **27** | |

用例走真实 `MitsubishiFactory(dialect.Profile, dialect.Encoding, dialect.Frame)`、
`MitsubishiDaq`、`DaqSession` 与 `McTcpSlaveServer(..., McFrameKind.R4E, McEncoding.Binary)`（端口取 0
由系统分配）。4E 最容易坏的是「收帧长度字段的偏移」——请求在偏移 11、响应也在偏移 11，但请求从
监视定时器算起、响应从端码算起；读多一个字节，下一帧就整体错位，只有真回环能钉住。该轮结束时全量实测：
默认 1071 passed / 5 skipped，`--opcua` 1076 passed / 0 skipped；
`contract/drivers_expose_registered_protocols` 的协议数断言从 24 改为 25。

关键扰动见本文顶部基线表格（18 项，每项独立改坏 → 只跑相关用例确认 FAIL → 还原，sha256 校验）。

### 历史增长日志（1c 之前）

以下逐轮记录保留原貌。1c 收口把质量码 9→6、`DataType` 14→40、地址从结构化对象改成
`addressName` 文本，并把驱动抽象从 `IDriver`/`IConn` 换成 Snet 的 `IDaq`/`DaqSession`，
删除了 `PlannerTests`（8 条）。因此下文出现的 `planner/*`、`virtual/*`、
`sdk/register_rejects_sdk_version_mismatch`、`metadata_declares_capabilities`、
「address_error 返回批不重试/不降级」、`stale` 质量档等，都是**当轮的真实记录**，
不代表当前代码；当前口径以本文顶部基线、§分组表与 [requirements-traceability.md](requirements-traceability.md) 为准。

前序基线（422 条，`--opcua`）：`421 passed, 1 failed, 0 skipped · 1041.9 s`——那 1 条 failed 是
`contract/points_csv_import_previews_and_applies` 触到 180 s 硬超时的**高负载 flake**
（`load average` 8.3、仓库所在 NTFS 挂载被常驻服务拖慢），单独复跑 13.7 s 全过。判红口径照旧：
先腾空再复跑，只有复现的失败才算真失败。
`--opcua --filter opcua/` 单独跑 `opcua/*` 19 条全绿（4 条端到端占 7.1 / 3.1 / 2.4 / 8.0 s，其余 15 条纯函数
都 ≤ 66 ms）。

耗时随机器负载波动较大：219 条时在同一台机器上空载量到 65.5 s，233 条在同时跑着
发布/容器时量到 114.2 s；239 条时空载量到 112.7 s，而机器有 20+ 后台负载时量到 1471 s；
269 条时空载量到 106.4 s；280 条时空载量到 92.0 s（加 `--opcua` 的 283 条是 112.5 s）；
同一份代码连跑四次落在 88.7–110.0 s 之间。310/313 条量到 113.5 s / 131.2 s，
其中较长的那次 `load average` 9–15（本机后台负载波动，不是用例本身变慢）。
313/316 条在 `load average` 5–6 的机器上量到 1552.3 s / 1070.2 s：单条
`contract/write_values_are_engineering_units` 在同一负载下单独跑只要 16.3 s，
同一批 `contract/*` 拆开跑也都在 20 s 以内——差别是磁盘与 CPU 排队，不是用例退化。
机器腾空后 314/317 条回到 187.0 s / 176.7 s；315/318 条在 `load average` 6–7 时
量到 1006.2 s / 341.0 s；316/319 条在 `load average` 4.5–6 时量到 573.3 s / 395.7 s；
323/326 条在 `load average` 8–9 时量到 168.2 s / 791.5 s、324/327 条在 `load average` 6–7 时
量到 705.0 s / 181.3 s；328/331 条在 `load average` 4.8 时量到 160.8 s / 303.3 s；330/333 条在
`load average` 3.9 时量到 163.9 s / 191.3 s，同一批在 `load average` 6.0 时量到 1654.7 s / 1981.1 s；
331/334 条在 `load average` 5.7–8.3 时量到 429.1 s / 428.5 s；332/335 条在 `load average` 5.7–13.8 时量到
3023.4 s / 759.3 s（那次机器另有别的负载，单条契约用例仍在 90 s 以内——差别是排队）；
334/337 条在 `load average` 5.5–16 时量到 2206.7 s / 1540.9 s；357/360 条在 `load average` 6 时量到 156.5 s / 170.3 s；361/364 条（补了 4 份文件记录黄金帧）在 `load average` 20–26 时量到 220.6 s / 289.1 s。
362/365 条（补了 `csv/rejects_non_register_addressing`）在 `load average` 5 时量到 159.1 s / 197.6 s。
389/392 条（补了 BACnet/IP 核心闭环的 27 条）在 `load average` 7–8 时量到 2545.3 s：
这一轮 `contract/*` 单个就要 70–140 s，是 CPU/磁盘排队，不是 BACnet 用例慢——同一次里
27 条 `bacnet/*` 合计 1.7 s。
390/393 条（再补一条 `uic sim` 端到端，把示例配置、真实从站与真实主站串起来）在
`load average` 5–6 时量到 1622.1 s，同样以 `contract/*` 排队为主。
400/403 条（补了指标抓取端点、8 条 `virtual/*` 故障注入与 1 条分层边界用例）在
`load average` 4.8–5.5 时量到 2610.5 s；这一轮新增的 10 条里，9 条合计不到 4 s，
`contract/metrics_export_runtime_series` 单条 92 s——它要起真实 Kestrel 并等设备进入 collecting。
404 条（补了 `loopback/connection_refused_is_a_comm_error`）在 `load average` 6.6–7.7 时
量到 2878.4 s，`401 passed, 0 failed, 3 skipped`：新增的那条 3.0 s，`loopback/*` 整组
16 条 7.7 s。这一轮 `contract/*` 单条普遍 60–127 s（最慢
`contract/idempotency_ledger_is_per_runtime` 127.3 s），仍是宿主启动与磁盘排队，不是用例退化。
405 条（补了 `config/atomic_write_never_leaves_a_half_written_state`）在 `load average` 8–13
时量到 **218.5 s**，`402 passed, 0 failed, 3 skipped`：同一份 `contract/*` 这一轮单条只要
2–11 s（最慢 `contract/tls_rest_serves_https` 11.3 s）。**同一个代码在两轮之间差 13 倍**
（2878.4 s vs 218.5 s），差别全在机器上还有没有别的负载——所以别拿某一次的绝对秒数
当回归基线，看的是「有没有单条触到 180 s 硬超时」和「失败数是否为零」。
416 条（熔断阈值、跨设备并行、退避算术、诊断包各一条，重复 id 三类并入 `config/rejects_twenty_invalid_shapes`，
并从 `StartAndSettleAsync` 的死等 200 ms 改为等真实状态判据，消掉两条重负载 flaky）在
`load average` 5.2–7.9 时量到 **1106.1 s**，`413 passed, 0 failed, 3 skipped`，
单条最慢 `contract/tls_rest_serves_https` 45.9 s，全部离 180 s 硬超时很远。`StartAndSettleAsync` 改成轮询判据后，
`engine/transient_failure_is_retried` 从 481 ms 降到 23 ms、`engine/bad_quality_batch_is_retried`
从 481 ms 降到 14 ms——不再为「等一轮采集走完」而付死等的时间。新增的四条都便宜（见上）。
420 条 = 418 条 + 后补的两条（`fault/state_changes_are_counted_only_on_transitions`、
`contract/opcua_restart_failure_is_counted`）；另给两条已有用例补了指标断言
（`opcua/anonymous_session_read_write_subscribe` 加服务端写计数、
`contract/resource_pressure_degrades_health` 加降级计数器），不增条数。
422 条 = 420 条 + 后补的两条驱动元数据用例（`s7/metadata_declares_capabilities`、
`opcua/metadata_declares_capabilities`），纯函数、各 ≤ 6 ms。
423 条 = 422 条 + 设备标签越界拒绝一条（`s7/label_out_of_range_is_rejected`，
rack/slot/pduSize 越界明确报错、纯构造不连服务器、≤ 0.6 s）。
424 条 = 423 条 + 南向标签越界与非布尔拒绝一条（`mqtt/options_reject_out_of_range_labels`，
qos/keepAlive/reconnect/staleAfter 越界与非布尔 tlsEnabled 明确报错、纯构造不连 Broker、≤ 0.1 s）。
425 条 = 424 条 + BACnet 标签越界拒绝一条（`bacnet/device_instance_out_of_range_is_rejected`，
deviceInstance 22 位实例号越界与非数字明确报错、纯构造不启 UDP、≤ 0.1 s）。
426 条 = 425 条 + BACnet 数组写拒绝一条（`bacnet/write_array_point_is_rejected`，
数组点位写逐点失败映射 Disabled、消息点名不支持、检查在建连前、纯构造不启 UDP、≤ 0.1 s）。
427 条 = 426 条 + 错误→质量映射整表一条（`pipeline/error_kind_maps_to_quality`，
`QualityMap.From` 全 8 档逐档点名 + 反向守卫、纯函数不连设备、≤ 0.1 s）。
428 条 = 427 条 + comm_error 返回批重试一条（`engine/comm_error_batch_is_retried`，
驱动「调用成功但整批返回 comm_error」时按临时性失败重试、与抛异常路径走不同判定分支、≤ 0.2 s）。
429 条 = 428 条 + address_error 返回批不降级一条（`engine/address_error_batch_does_not_retire_the_device`，
驱动「调用成功但整批返回 address_error」时不重试、坏值原样发布、计入失败读数但**不参与熔断**、≤ 0.2 s）。
430 条 = 429 条 + 回读失败不谎报写失败一条（`engine/write_readback_failure_is_not_a_write_failure`，
写后确认的回读抛异常时按「不确定」处理、质量折成回读异常的 comm_error、错误打 `verify.readback_failed`
前缀、与 `verify.mismatch`/`verify.quality` 区分、≤ 2.8 s）。
432 条 = 430 条 + 回读裁决最后两支（`engine/write_readback_bad_quality_is_unconfirmed`：值对但质量坏时
只能算没确认、质量原样透出、错误打 `verify.quality` 且**不得**误报成 `verify.mismatch`；
`engine/write_readback_no_value_is_unconfirmed`：回读一个值都没返回时质量固定 `Uncertain`、
错误打 `verify.no_value`。至此 `VerifyWriteAsync` 五个裁决分支全部被点名，两条都 ≤ 3 s、纯进程内）。
434 条 = 432 条 + 北向命令请求校验两支（`contract/command_rejects_missing_parameter`：缺参 400 + `request.missing_parameter`；`contract/command_requires_confirm_for_destructive_actions`：破坏性命令缺 confirm 400 + `request.confirm_required`、拦在执行前。两条都是 northbound-api.md 错误表明列的 400 码，此前无断言，≤ 4 s）。
419 条那一轮（只跑过 `fault/*` 组，未记耗时的中间态）跳过；以 420 条这一轮为准（见下一段）。
418 条那一轮（补了 OPC UA 服务端能力边界两条：`opcua/server_options_are_anonymous_and_none_only`、
`opcua/server_endpoint_advertises_only_none_and_anonymous`；配置校验矩阵补 `allowAnonymousRead=false`
一类）在 `load average` 4.5–6.6、仓库所在 NTFS 挂载被常驻服务拖慢时量到 **4108.1 s**，
`411 passed, 4 failed, 3 skipped`：4 条失败全是 `contract/*` 触到 180 s 硬超时（最慢的同组
`contract/api_requires_bearer_token` 175.6 s），单独复跑 23.1 / 7.1 / 13.2 / 6.4 s 全过。
`--opcua --filter opcua/` 单独跑 17 条全绿 · 18.6 s。这一轮再次印证「别拿单次绝对秒数当基线」。
406 条（补了 `engine/channel_gate_lets_queued_writes_go_first`）在 `load average` 10–14
时量到 1280.4 s，`403 passed, 0 failed, 3 skipped`：同一份 `contract/*` 这一轮单条
3–39 s（最慢 `contract/idempotency_key_rejects_a_different_body` 39.1 s），又回到「有别的
负载就整体排队」的节奏。这三轮每轮只多一条用例，耗时却是 218.5 / 1280.4 / 2878.4 s
——差别只在机器，不在代码。
408 条（补了 SSE 50 路上限与串口帧间静默取值规则各一条）在 `load average` 5.3–6.4
时量到 **725.7 s**，`405 passed, 0 failed, 3 skipped`。新增的两条差别极大：
`serial/frame_gap_scales_then_floors_at_19200` 是纯函数，**2 ms**；`contract/sse_refuses_the_connection_past_the_cap`
要真开满 50 条流，38.7 s。后者最初写成串行建流，读到 35.5 s、在重负载下甚至被 180 s
硬超时截断——改成 50 条**并发**建流（`ResponseHeadersRead` 在服务端 flush 首个 hello 后才
返回，而 `hub.Subscribe` 在写 hello 之前，所以「拿到响应头」即「已订阅」）之后，总耗时
约等于最慢的那一条，才稳定下来。这也是本文档反复强调「别拿单次绝对秒数当基线」的又一个实例。
411 条（补了审计按 UTC 日界换文件、审计写不进去只降级、OPC UA 单次服务批量兜底各一条，
并给导出/导入/点表导入/模板实例化四条已有用例补上「审计留痕」断言）在 `load average`
5.6–6.8 时量到 **1000.5 s**（同一份代码此前一轮 5.0–5.8 时是 1244.0 s，两轮都是
`408 passed, 0 failed, 3 skipped`）。
同一份代码在 410 条、`load average` 5.2–7.7 时曾量到 **3727.5 s**（`407 passed`）：同一批
`contract/*` 单条从 53–116 s 回落到这轮的十几秒，最慢的单条也从 115.7 s 降下来，离 180 s
硬超时重新有了余量。**这两轮只差在机器，不在代码**——又一次印证「别拿单次绝对秒数当基线」，
只看「有无单条触到 180 s」与「失败数是否为零」。三条新用例都便宜：
`audit/new_file_at_utc_midnight` 8 ms（另一次单独跑 432–698 ms）、
`audit/failed_writes_degrade_instead_of_throwing` 337 ms、
`opcua/batch_size_never_zero_and_follows_operation_limit` 1 ms。
这两轮都没跑 `--opcua` 变体（那 3 条 `skip` 就是它），所以 `--opcua` 的端到端结论
仍以更早那几轮为准。
更早的那轮 `--opcua` 变体是 401 passed / 2 failed / 2972.4 s：两条失败都是
180 s 硬超时（`contract/rate_limit_returns_429_with_the_shared_code`、
`contract/metrics_report_live_sse_connections`），机器当时 `load average` 4.9–6.5；
单独复跑分别是 119.0 s 与 109.6 s，都通过——是排队，不是用例退化。
347/350 条在 `load average` 5–7.5（另有数天未退的高 CPU 后台进程）时，全量 5729.1 s、
其中 15 条 `contract/*` 触到 180 s 硬超时；单独复跑这 43 条契约用例全部通过（790.1 s，
最慢的 `contract/tls_rest_serves_https` 单条 110 s，是宿主启动 + TLS 握手在排队，不是用例退化），
`--opcua` 变体在同一份代码上 350 passed / 0 failed。
（同一份代码，差别只在排队）。
负载高时单条用例可能触到 180 s 的硬超时，先把机器腾空再判红。
NFR 的门槛是 120 s，压测用例、PBKDF2 派生与 TLS 握手是主要开销——**这个门槛只在空载机器上有意义**，
比对数字前先看 `uptime`。TLS 用例全部用进程内生成的自签证书跑真实握手，不依赖系统信任库，也不联网。

默认跳过的四条都是 OPC UA 验收（要绑端口、生成证书）：北向服务端 1 条，
南向客户端 3 条。
串口用例会自己开伪终端，Linux 上默认执行；其它平台报 `skip`，不算通过也不算失败。

用例与 PRD 需求的逐条对应见 [requirements-traceability.md](requirements-traceability.md)：
那里写明每条 FR 是「已实现 / 部分实现 / 刻意没做」，以及对应的用例名。

运行器的行为：

| 行为 | 说明 |
|---|---|
| 单个用例硬超时 180 s | 挂死的用例不会拖住整轮，失败信息里会写 `timed out after 180s` |
| 每个用例独立临时目录 | `TestContext.TempDir`，跑完不清理，失败时可以进去看现场 |
| `UIC_TESTDATA` | 覆盖黄金帧目录；不设时从输出目录向上找 `testdata/golden` |
| 环境不具备时跳过 | 用例抛 `SkipException`（例如非 Linux 没有 pty），输出 `skip` 与原因，不计入通过 |
| 退出码 | 0 = 全过，1 = 有失败，2 = 语料加载失败 |

## 用例分布

| 分组 | 数量 | 覆盖 |
|---|---|---|
| `golden/*` | 23 | 字节级：请求与响应完全匹配（T14），含 4 份数组黄金帧（float32 数组、uint16 数组、批量写数组、逐元素字节序）与 4 份文件记录帧（FC20 TCP/RTU/ASCII、FC21 TCP） |
| `codec/*` | 24 | 校验和、字节序（含「字符串/字节流不参与重排」）、**六组别名类型（Single/Float、Short/Int16…）字节相同但类型不合并**、时间值、窗口、异常码、分帧容错、数组逐元素字节序与元素个数校验、**写入值越界/超长文本直接拒绝**（不静默取模或截断）、写响应回显逐字节校验 |
| `pipeline/*` | 14 | 缩放/偏移、整数取整、质量传播、三种死区模式、数组逐元素缩放与「取最大变化」死区、**变化率死区的 Δt 用单调时钟**（校时跳变不伪造也不抹平尖峰）、**驱动异常 → 质量码的整张映射**（`QualityMap.From` 全 8 档逐档点名，外加反向守卫：任何 `ErrorKind` 只能折成 `Exception`/`DataTypeError`，且只有 `Address` 能成 `DataTypeError`） |
| `cache/*` | 5 | 序号单调、只在变化时通知、按点位死区判定、移除设备、订阅者故障隔离 |
| `daq/*` | 24 | Snet `IDaq` 适配层：工厂按协议造 `IDaq`（同设备实例复用、不同设备 id 各自实例）、`DaqRegistry` 注册/取回/重复拒绝/未注册抛错/大小写不敏感/协议名排序、`DaqSession` 把 `PointRef` 映射成 Snet `Address`（`AddressExtendParam` 无承载 area/offset/kind）、回包类型与 6 态质量转换、读/写缺键与全坏兜底、`Probe` 走 `On` + `Status`、`Dispose` 调 `Off`、订阅路径把推送转成样本 |
| `history/*` | 10 | journal 历史：时间/身份过滤、每桶降采样、重放去重、**序号重启后不吞掉新样本**（序号是内存计数器，重启/热更新后从 1 重来，只按序号去重会把真实数据当重放）、缺失文件、坏行跳过、跨读取缓冲区行、跨缓冲区胜出行回读、转义名回退、非法日历日期跳过 |
| `outbox/*` | 15 | 位点推进、重启重放、批次、分区隔离、**一份变化样本同时扇出到每个已配置目标**（`one_sample_fans_out_to_every_target`：FR-NOR-07 标题是「北向多目标并行」、PRD 写「同时 MQTT + UA + REST」，但此前唯一点名的 `partitions_are_independent` 只证「一个分区失败不拖住另一个」——它手工往两个分区各塞一条**不同**记录，从没让同一个样本经过扇出，于是 `SampleFanout.Publish` 里的 `foreach (target)` 退化成「只投第一个」时所有用例照常全绿，现场表现为「配了 MQTT 之后历史库不再进数」；新用例让一份变化样本经过真实 `SampleFanout`（目标故意重复一次 `mqtt`）→ 断言重复目标合并成 1、样本落进每个目标各自的独立分区（`Pending`=2、`Partitions`=2）、冲刷后两个 sink 收到逐字相同的载荷，再热更新 `SetTargets` 移除 journal → 新样本只进 mqtt、被移除目标不再收到、已排队记录不回滚；非空验证把 `foreach (var target in targets)` 改成 `targets.Take(1)` → FAIL `expected <2>, got <1>`，恢复后 155 ms PASS）、三重上限（**条数上限 `drops_oldest_when_full`、字节上限 `drops_oldest_when_byte_cap_reached`、TTL `drops_expired_records` 各有独立用例**——字节上限那条把条数放到默认 10 万、只压 `MaxBytes`，证明裁剪走的是字节支路 `EstimateBytesLocked > MaxBytes` 而不是条数支路，删掉字节分支它就 FAIL）、TTL 单独另开一条钉「单调时钟而非墙钟」（`ttl_ignores_wall_clock_jump_but_drops_on_monotonic_expiry`）：`drops_expired_records` 用真实 `Task.Delay` 等过期，证明的是「TTL 会过期」，实现把 TTL 改成**墙钟**算年龄那条照样通过；新用例用 `FakeClock` 先把**墙钟**前跳 10 小时、单调时钟不动，断言积压安然无恙——NTP 校时往前跳不能让「在盘上放了 10 分钟」的记录被当成 10 小时过期而清空；之后只拨**单调时钟**到过期，记录才被丢；顺带钉生产代码 `CreatedAt` 必须走注入的 `TimeProvider.GetUtcNow()`（否则 FakeClock 的墙钟根本不参与比较）；非空验证：把 TTL 检查改成 `DateTimeOffset.UtcNow - CreatedAt` → FAIL `expected <1>, got <2>`（墙钟在测试里根本不走，记录永不过期）；**`droppedLastHour` 是单调时钟的一小时滑动窗口**（累计值只会变大，冒充窗口后看板永远显示「正在丢弃」）、半行容错、**压缩后发号不回退**、**磁盘满（`/dev/full` 注入 ENOSPC）时不推进位点且恢复后补投**、**逐条投递的 sink 发到一半失败时，已送达的记录不被整批重发**（`PartialDeliveryException` 携带送达点） |
| `fault/*` | 7 | 环境级故障注入：**进程假死**（驱动卡在不可取消的 Task 上，看门狗报停滞并做 5 分钟去重）、**时钟跳变**不误判停滞、**停滞阈值跟着最慢点位周期放宽**（10 s 点位 ⇒ 阈值 100 s，60 s 不报、110 s 报——另外两条把 `MinimumStaleAge` 设成 1 s 跑得快，恰好绕开了「10 × 周期」那支）、**时钟跳变**不清空 Outbox 积压（TTL 按单调时长）、数据目录不可写时样本被计数丢弃而不是静默消失、**无法编码成 JSON 的样本（NaN/±Infinity）被计数丢弃**（`sample_encode_error_is_counted_and_dropped`：float32 的 `0x7FC00000` 是 NaN、`0x7F800000` 是 +Inf，很多设备用它们表示读数无效/溢出，经解码就是 `double.NaN` 流到 `SampleFanout`；JSON 没有 NaN/Inf 字面量，序列化必抛——这不是「编码缺陷」而是现场真会出现的样本，此前 FR-OPS-05 错记「没有诚实的注入点」；断言 NaN 样本让 `uic_sample_encode_errors_total` +1、且不进 Outbox（不把坏载荷塞进队列），随后正常样本照常入队且计数不再增长；非空验证把计数器名字改掉 → `expected <1>, got <0>`）、**状态变化计数只在真迁移时 +1**（首次观测只建基线、同状态重复观测不加、collecting↔degraded↔faulted 每次迁移各加一——每轮都加会让看板曲线退化成斜线，永远不加则像「设备一直很稳」） |
| `lifecycle/*` | 9 | 设备下线后的状态清理：**被删设备的观测状态一并遗忘**（含停滞去重窗口，删了又加回来能重新报警）、重新加回时重推 `$state`、**读挂死时下线不被阻塞**（`StopAsync` 有等待上限，否则配置应用与关机一起挂住）、**引用未注册驱动的配置整份被拒**（先预检再卸 actor，不留「旧设备已拆、新的建不出」的半应用状态）、**版本写不下盘时把设备退回旧配置**（`config/versions` 只读时 apply 失败必须等于什么都没变）、**MQTT 的 CA 读不出来时在副作用之前失败**（不能先摘掉旧连接、提交版本，再报 422）、**通道并发上限随热更新生效**（`GetOrAdd` 会把旧闸门原样留下，配置写着 1、实际仍按 4 路并发打同一条链路）、**MQTT 命令通道默认关、显式开**（`mqtt_commands_stay_closed_until_enabled`：`commands` 默认 false 时，经真实 runtime + 配置 apply，Broker 只看到连接与 `$birth`、命令主题零订阅；显式打开后才订阅——整套 `mqtt/command_*` 用例都直接 `new MqttCommandSink` 绕开了 `GatewayRuntime` 那道 `if (mqtt.Commands)` 的门，删门或默认改 true 它们照样全绿，而线上会多出一条匿名写通道；非空验证实测删门后 FAIL，报出泄露的 `uic/lifecycle-site/$command` 订阅）、**热更新只重启受影响设备**（`hot_update_only_restarts_affected_devices`：两台设备改其中一台的周期，断言 `ApplyResult.Restarted` 只含被改的那台、`Unchanged` 只含另一台，且用 actor 实例身份钉死——未改动那台的 `Find` 必须返回同一对象（真没被拆过），改动那台换成新实例；此前 `Restarted`/`Unchanged` 与 `/api/v1/config/apply` 的 `restartedDevices` 从没被断言过，「任何 apply 都拆掉重建所有设备」这种退化会让所有用例全绿而现场每次改配置都抖动整串设备） |
| `shutdown/*` | 2 | 优雅退出的顺序与副作用（真实进程内 runtime + 可脚本化 sink）：**停机时队列里的待投记录被 flush 干净**（flush 在 `$death` 之前，否则订阅者会以为数据到此为止）、**flush 有 3 秒上限**（sink 一直失败时停机仍有界返回，未投完的记录留在盘上重放） |
| `config/*` | 24 | 内容寻址、回滚、启动优先级、非法文档、**dataType 线名可读且拼错报错（旧线名 float32/float64/bytes 与 40 值别名、数组线名的寄存器宽度）**、diff（**含数组元素级路径：`devices[1].name`、嵌套 `devices[0].points[0].dataType`、末尾新增 `devices[0].points[4]` 各精确定位 + DiffText 的 `+`/`~` 前缀** `diff_reports_element_level_changes_inside_arrays`）、旧配置迁移（`northbound.webhook` 这类未知段落原样保留、删光即红；`northbound.mqtt.broker` `tcp://host:port` → `host`/`port` 三处操作分别钉住）、复合时长、死区/量程规则、数组维度规则（类型/125 寄存器上限）、仓库示例可校验、**30 类非法配置逐条定位（含通道/设备/点位三类重复 id、非 None 的 OPC UA 策略、`allowAnonymousRead=false`、MQTT 主题模板缺 `{device}`/`{point}`、命令主题带 `{device}`/`{point}`、命令结果主题与命令主题相同、密码没用户名）**、脱敏占位符还原、控制台草稿拼装出的配置能被真的解析器接受、四类寻址各自必填/禁止字段与混填拒绝、**原子写机制本身（连写 20 份后目录里不残留 `.tmp`、指针切过去的版本文件是完整可解析 JSON、`current` 指向最新提交）** |
| `json/*` | 11 | 时长、枚举、值形状、数组值形状、`count` 往返、UTC、往返稳定、前向兼容 |
| `logs/*` | 7 | JSON 行字段、轮转不丢行、归档裁剪、默认关闭、热更新开关、非法配置拒绝、环形缓冲顺序与过滤 |
| `resources/*` | 5 | 磁盘/内存进入与恢复回差、探针不可读不误报、降级时文件日志暂停、非法水位配置拒绝 |
| `engine/*` | 23 | 同连接永不并发、**跨设备并行（屏障驱动证明两台设备的读同时在飞；串行调度会明确失败）**、状态机与代次、**熔断阈值（逐轮放行驱动：1/2 次失败为 `Degraded`，第 3 次转 `Faulted`、换代次、之后仍靠重连探活）**、临时失败重试、坏质量整批重试（含 **comm_error 返回批**）、deadline 超时重试、**address 抛异常也按 `retries` 重试**（`address_failure_is_retried`）、**address_error 返回批计入熔断**（`address_error_batch_counts_toward_breaker`）、重试次数有限、**写后回读裁决五分支全覆盖**（一致 / 不一致 / 不开启 / **回读质量坏不得误报成不一致** / **回读无值固定 Uncertain** / **回读抛异常不谎报写失败**）、**到期的多桶合并成一次读取（`due_buckets_merge_into_one_read`：抓启动后第一轮这个确定时机——所有桶共用启动相位，首轮两个桶同时到期；让驱动首轮读到达即交出「本轮读到的点位集合」并阻塞，断言是**同一次** `ReadAsync` 同时带了 fast 与 slow。为什么 `point_interval_overrides_device_period` 不够：它数的是每个点位被读几次，而合并坏成「每桶各发一次」时每个点位仍各读一次、照样通过；要钉合并必须断言单次调用里的点位集）**、**通道闸门写优先（排队中的写占住槽位，写结束后才来的读不得抢第二个空槽位——删掉自旋等待即失效）**、**采集侧三时标逐字段真实填对**（`engine/sample_carries_three_timestamps`：起真实 `DeviceActor` + 驱动，每轮返回固定对端时标，轮询缓存收集两轮样本，断言驱动给的 `DeviceTime` 原样落进样本、`CollectedAt` 落在真实采集窗口内且逐轮不回退、`MonoAt` 非空且两轮单调 Δt 与墙钟 Δt 一致（<0.1 s）——`pipeline/*` 全是手工构造样本只验加工逻辑、驱动层用例只验 `RawSample` 带对端时标，此前没有一条走过「真实 actor 采集 → `Pipeline.Process` 填三时标 → 落缓存」的链路；非空验证把 `monoNow` 传成 null → FAIL `the monotonic stamp is filled by the collection path`） |
| `virtualdaq/*` | 10 | Snet 形态虚拟驱动（`VirtualDaq`）：常量读基线、正弦在区间内、数组元素相位错开、常量写后回读、开关点翻转状态、string/bool/datetime 形状；故障注入：`fault_timeout_at_nth_read`（第 N 次注入一次超时、前后正常）、`fault_disconnect_is_persistent`（持续断连）、`fault_bad_marks_point_exception`（坏值不整批失败、点级 `Exception`、值为空 + 注入原因）、`fault_address_marks_data_type_error`（地址错点级 `DataTypeError`、不整批失败） |
| `schedule/*` | 6 | 启动相位均匀铺开、单调时间换算与到期边界、调度器实际分配相位、相位按设备内最快点位周期、**uptime 用单调时钟**（校时跳变不会让它凭空多出一小时）、**失败退避算术**（2^n 增长、2^6 被 `recoverInterval` 截住、抖动只加不减且不超 10%、基数大于上限不被缩短） |
| `sdk/*` | 5 | 驱动注册契约：**重复协议名拒绝且不覆盖先注册的工厂**（`sdk/register_rejects_duplicate_id` 用 `ReferenceEquals` 钉住重复注册被拒后取回的仍是**第一个**工厂实例——若 `Register` 先写表再抛留下半残状态、或返回后注册的，那条会静默通过——名字里的 `id` 是旧驱动模型的遗留说法，现指协议名）、正常注册与按协议名取回（`sdk/register_accepts_matching_version`，名字里的 `version` 同样是 1b 遗留，1c 已无版本校验）；`check` 与启动共用同一份引用检查：**协议没注册时 `uic check` 退出码 2 并指出 `channels[x].protocol`**（同一份配置换成已注册协议则通过），同一条通道只报一次（`sdk/check_references_flags_unregistered_protocol`、`sdk/check_command_rejects_unregistered_protocol`）；**分层边界由程序集实际引用表钉住**（Modbus/S7/BACnet 三个 codec 的实际引用里不得出现 `Uic.Transport`/`Engine`/`Runtime` 等 I/O 层、不得出现 `System.Net`，且必须依赖 `Uic.Domain`/`Uic.Driver` 作为反向对照） |
| `host/*` | 1 | host 入口装配：`host/web_root_precedence` 钉前端静态目录的三级优先级（`--web` > `staticRoot` 配置 > 宿主目录下 `wwwroot`）与「目录里必须有 `index.html` 才启用静态服务」的门槛。这段选择只在 `Program.RunAsync` 里发生，进程内契约用例构造的是 `RestApi`、走不到它，所以抽成 `Program.ResolveWebRoot` 纯函数用宿主真实调用的同一份逻辑断言——删掉配置层（`staticRoot` 失效退回 `wwwroot`）、删掉 `index.html` 门槛（空目录把 SPA 首页整页 404）都有用例 FAIL；非空验证删配置层后实测 FAIL，`expected <.../configured>, got <.../wwwroot>` |
| `loopback/*` | 20 | Modbus 主站 ↔ 内置从站的真实链路；含**指向未监听端口的真实连接拒绝**（`SocketException` → `comm_error`、可重试、消息带出端点、且立即返回而不是等到 `connectTimeout`）；**写超时折成逐条 `timeout` 质量而不是抛异常**（`write_to_silent_slave_times_out`：向只 accept、永不回包的从站写入 → `ok=false`、`Quality.Timeout`——写入三态 `ok`/`disabled`/`timeout` 里前两态已有用例（写后回读、写只读区），但超时这态此前零断言，`silent_slave_times_out` 只测了读；驱动若把传输层的 `DriverException.Timeout` 直接往上抛，调用方拿到的是异常而不是带 `timeout` 质量的结果，前端无法逐点显示「这台从站慢了」；非空验证把 Modbus 驱动 `catch (DriverException)` 里的 `QualityMap.From(ex.Kind)` 改成 `Quality.Bad` → FAIL `expected <Timeout>, got <Bad>`，恢复后 2.6 s PASS）；**TCP 事务号校验**（`wrong_transaction_is_rejected`：`protocol-status.md` 承诺「事务号不匹配直接丢弃（防止把上一次超时的迟到响应当成新结果）」，但分片用例只主动回显事务号、从没让事务号不匹配过——用原始 `TcpListener` 回一个**值完全合法、只有事务号不对**的响应（探活读保持寄存器 0、数量 1，回单寄存器值 10 本可完美解码成 Good），断言 `ProbeAsync` 抛 `DriverException` 且 `Kind=Protocol`、消息点名 `transaction mismatch`；这正是「只看值不看事务号」的实现在线上最危险的后果——一次超时后的迟到响应被下一次读吞掉、值看起来对其实张冠李戴；非空验证把 `TcpFraming.RoundTripAsync` 的 `if (gotTx != tx)` 改成 `if (false && gotTx != tx)` → 该响应被当成 10 读成功、用例 FAIL `must not be accepted`，恢复后 215 ms PASS）；**FC21 超出定型长度被拒**（`file_record_write_past_length_is_rejected`：`protocol-status.md` §2.2 明写「FC21 首次写入定型记录长度，之后只允许写前一段，超出长度回 02」，从站 `TryWriteFileRecord` 也是这么实现的，但唯一那条文件记录回环 `file_record_read_and_write_round_trip` 只写记录**内部**的前两段、长度足够，从不越过定型长度——「超出 → 02」这半条分支此前零断言，把 `values.Length > existing.Length` 那道判断删掉、写入会被静默接受用例照常全绿；允许「写多长就长多长」的后果是同一记录在不同时刻长度不一、回读按点位声明的长度取到错位的一段（值看着是合法数字、实为静默错位），比直接失败难查。用一条定型为 2 寄存器、却声明 4 寄存器的点位写过去，断言逐点 `ok=false` + `Quality.AddressError`（02 是地址类错误、落 `address_error`，与 03 非法值走协议类要区分开；1c 起地址错同样按 `retries` 重试并计入熔断）+ 记录长度仍为 2 + 已有寄存器值未被改动。四条断言**各做扰动**：接受增长 → FAIL `not ok`；只增长记录但仍回 02 → FAIL `expected <2>, got <4>`；先污染再拒 → FAIL `expected <100>, got <7>`；把 02 改 03 → FAIL `expected <AddressError>, got <Bad>`，各自独立、恢复后 152 ms PASS） |
| `s7/*` | 33 | S7comm：17 条手算黄金帧与地址解析（TPKT/COTP 握手、PDU 协商、读/写/位读写、长度字段按传输尺寸解释（0x03–0x07 位 / 0x09 字节）、错误分类、地址字段上限、**项数字段只有一字节（256 项当场失败而不是静默截断）**），15 条主站 ↔ 内置从站回环（探活、DB/I/Q/M 读、位读写、写输入区被拒、越界落 `address_error`、bool 缺 bit 被拒、数组、按 PDU 切片、单点装不下点名失败、沉默 PLC 超时、断线重连），设备标签越界拒绝（`s7/label_out_of_range_is_rejected`：rack 0..7、slot 0..31、pduSize 240..960 越界时明确报 Unsupported、不静默截断；边界值被接受），以及**返回码 → 质量码的四条映射逐码钉住**（`s7/return_code_maps_to_quality`：`S7Write.QualityFor` 的 switch 0xFF→Good、0x05/0x0A→`address_error`、0x03→`disabled`、兜底→`Bad`；此前全库只有 `read_response_error_code_keeps_other_items` 顺带断言了 0x05→`address_error` 一处，0x0A/0x03/兜底三个分支从没被断言过——三处分野是上层「要不要熔断」的依据（address_error 是点表写错、disabled 是 CPU 保护、bad 才是链路故障），塌成一条也无人红；四条断言逐条扰动验证：挪走 0x0A → `expected <AddressError>, got <Bad>`，删 0x03 分支 → `expected <Disabled>, got <Bad>`，兜底改落 address_error → `expected <Bad>, got <AddressError>`，恢复后 4 ms PASS） |
| `fetchwrite/*` | 50 | Siemens Fetch/Write（16 字节定长头、普通 TCP、无握手）：23 条报文级（DB/M/I/Q 读写黄金帧对到 NCM S7 手册 `C79000-G8976-C129-06` Appendix C p.212–214、应答数据从偏移 16 起、11–15 的 free 字节不校验、错误码 2/3/6 与未知码文案、DB 起始地址按 DW 字号而长度按字、M/I/Q 按字节、地址拒绝 5 条（T/C、DB0、DB256、位号 8、未知区一律 `Address` 错）、响应拒绝 3 条（错 op、短数据、错 `S5` 头）），6 条从站纯函数 handler（FETCH 取数、WRITE 落盘、错误码 2/3/6、M/I/Q 写越界返回 null 即断链），16 条真 TCP 回环（探活、DB/M/I/Q 混合读、位读、写后读回、位写读-改-写、越界逐点坏值、断链提示、重连、沉默 PLC 超时、默认端口 102 与越界端口挡在连接前），5 条窗口合并（连续合一帧且长度字段按字节、间隔各自成帧、DB 合并按字、位点不参与合并、超 8192 切帧） |
| `ppi/*` | 33 | 西门子 S7-200 PPI（RS-485 / 串口服务器）：21 条 codec（读 VB100/VW100/M10.0 黄金帧、读响应 Ack_Data、写帧、确认帧 `10 02 00 5C 5E 16`、FCS 是累加和而非异或、`LE = 整帧 − 6`、坏 FCS/ED/长度拒绝、`E5`/`F9` 单字节、地址映射 V→DB1 与 M/I/Q、AI/AQ 只字、表外区与 bit 8–15 拒绝、与 `Uic.Codec.S7` 项编码逐字节一致、两段式步骤顺序、常量）+ 12 条回环（pty 读 VW100、写 VB100 读回、VD100 float、M10.0 只清目标位、I0.0 读 / Q0.0 写 + 写输入被拒、AIW0、208 字节边界且 210 拒绝不发帧、两段式/一阶段从站首字节 `E5` vs `68`、一阶段端到端、TCP 串口服务器形态、探活）。内置从站不进 `uic sim`（没有串口监听），只在 pty / TCP 回环里跑 |
| `modbus-rtu-over-tcp/*` | 2 | RTU 帧过 TCP 流：写出是站号+PDU+CRC16、**没有 MBAP 7 字节头**，`basics` 断言 transport=tcp、协议 id、分帧层拿到 `StreamFramingChannel`（错接串口通道会被抓住） |
| `modbus-ascii-over-tcp/*` | 2 | ASCII 帧过 TCP 流：写出以 `:` 起、CRLF 收，`basics` 同上（查通道类型而非只查分帧类） |
| `modbus-udp/*` | 2 | MBAP over 数据报：进程内 UDP 从站复用 `ModbusTcpFrame` 解/组报文，断言协议 id 0、单元号、PDU、**一条数据报装整帧**；用例自带 10 s 守卫，分帧若退化成 TCP 式先读头再读 body 会快速判负而不是拖满 180 s |
| `modbus-profile/*` | 23 | Modbus 厂商地址映射（设备标签 `profile`，8 档）：表级/文法/拒绝 15 条（各厂商基址、分段区、八进制、位/字按 `DataType` 分叉、未确认区拒绝、未知区消息列出支持集合）、标签与单例键 2 条（`labels.profile` → 档位；拼错 → `Unsupported` 且列合法值）、内置从站回环 6 条（`D100`/`X10`/`Y10` 读写、字内位按位读、字内位写被拒、AS300 `X1` 输入字 vs `X1.3` 离散位、坏地址落 `DataTypeError` 不拖垮整轮、AM `MD` 双字与 `MX` 字节内位）；帧层零改动、协议数仍 20 |
| `a1e/*` | 28 | 三菱 A 兼容 1E 二进制：16 条报文级（字读/位读/字写/位写黄金帧对到 SH-080008-AB 第 18 章、`00H` = 256 点、无长度字段的收帧计划、`5BH`+异常码与未知端码保留原值、2 字节软元件表与老世代缺失区、位/字单位错配拒绝）、12 条主站↔内置 1E 从站回环（探活、字/位读、`.bit`、写后读回、正好 256 点一帧、300 点切窗、257 点单点失败、3E 标签被拒、PC 号错误、帧代际进单例键）；协议数 20 → 21 |
| `a1e-ascii/*` | 28 | 三菱 A 兼容 1E ASCII（同一代 1E 帧的文本形态）：16 条报文级（字读/位读/字写/位写黄金帧逐字符对到 SH-080008-AB 第 18 章 p.404/406/408/410/411、请求头 24 字符/响应头 4 字符、无长度字段/无 STX/ETX/无校验和、软元件码 4 位 hex 在号之前、`00` = 256 点、奇数位读补 dummy `0`、`5B`+2 字符异常码、副头错配、软元件表与二进制一致、方言三元组往返）、11 条主站↔内置 1E ASCII 从站真 TCP 回环（探活、字/位读、奇数位、写后读回、位写只翻目标位、正好 256 点一帧、300 点切窗、257 点单点失败、PC 号错误、编码进单例键不共用会话）、1 条从站 handler 直对字节；协议数 23 → 24 |
| `1c/*` | 35 | 三菱计算机链接 1C（串行 ASCII 格式 1）：25 条报文级（字读/位读/字写/位写/定时器读黄金帧对到 SH-080008-AB 第 17 章、`00` = 256 点、三型回包定长 `ACK`5/`NAK`7/`STX` 按点数、和校验不含 `ENQ`/`STX` 含 `ETX`、`X/Y/B/W` 十六进制编号、`TN010` 三位编号、特殊区、窗口 256/160/64/64）、10 条主站↔内置 1C 从站 pty 回环（探活、字/位读、`X:10` 十六进制点、写后读回、写位、`D:100.3` 读-改-写两帧、130 字切三窗、静默总线超时、站号回显不符被驱动拒绝）；协议数 21 → 22 |
| `1c-f4/*` | 18 | 三菱计算机链接 1C 的格式 4（尾部 `CR LF`，设备标签 `frameFormat`）：5 条黄金帧（格式 1 黄金帧 + `0D0A`，和校验值不变）、回包三型 `ACK`7/`NAK`9/`STX` 按点数 `+2`、边界（缺/错 `CR LF` 报协议错、和校验不含 `CR LF`）、配置（默认格式 1、3E 上拒收 `frameFormat`、格式进单例键不共用会话）、3 条格式 4 pty 回环（字读、写后读回、`.bit` 读改写）；协议数仍 22 |
| `inovance-cl/*` | 17 | 汇川计算机链接（同一套 1C 帧换表）：13 条报文级（表 9 项逐项/站号上限 `0F`/缺省格式 4、表两侧键必须在构造期对齐、八进制解析与 `X8`/`X9`/`X:0x10` 拒绝、各档区间边界（`D:1024` 三菱拒/汇川收）、4 条手册黄金帧（BR 读位/BW 写位/STX 读响应/WR·WW·TN·CN 自组帧）、站号 16 越界、`pcNo` 固定 `FF`、三菱专有区名被拒）+ 4 条 pty 回环（9600/7E2 读字、写后读回、`X:10` 落在第 8 点、`TN100` 三字编号） |
| `serial/*` | 10 | 真实伪终端上的 RTU / ASCII、半双工、帧间静默、deadline、关闭打断读；帧间静默的取值规则（低速按 3.5 字符时间缩放、>19200 bps 固定 1.75 ms）用纯函数断言，不需要 pty；帧间隔计时的「重新计时」状态机（`SerialBus.MarkFrameEnd` 后 `WaitFrameGapAsync` 等满静默、连续两次各自重新计时——protocol-status.md 承诺的「超时后同样重新计时」的底层机制；超时路径在真实 tty 上无法稳定断言，3.5 字符时间约 128 ms 的信号被内核伪终端调度噪声淹没，故直接钉状态机，见 `serial/bus_rearms_frame_gap_on_mark`） |
| `bacnet/*` | 70 | BACnet/IP：38 条 codec/地址用例（BVLC/NPDU、RP/WP、地址索引/优先级、RPM、SegmentACK/重组、SubscribeCOV/通知）；31 条真实 UDP 主站↔从站回环（invoke-id、读写、数组元素、RPM 回退、分段与超时、COV 初始/更新/过滤/退订/回滚）；1 条 `uic sim` 示例配置端到端。当前完整增量与扰动记录见上方「子项目 2：BACnet/IP 剩余能力」。|
| `fins/*` | 36 | 欧姆龙 FINS：14 条 codec/地址纯函数（区名↔区代码字/位两套、地址越界拒绝、
0101/0102 黄金帧、响应 SID/命令/长度校验、请求参数与数据守卫、结束码→错误类别、FINS/TCP
外层帧长度与命令字、节点握手请求与「响应即分配节点」）；6 条从站（字/位读写回环、结束码映射、
UDP 单数据报、TCP 握手分配节点、TCP 半包读）；15 条主站回环（工厂注册、探活读 CIO:0、TCP/UDP 字读、
TCP 半包、写字与位、UDP 超时作用域、TCP 断线重连、错 SID 拒绝、远端结束码映射、读窗口的
合帧/空洞/切窗/数组占窗）；1 条 `uic sim` 示例配置 TCP+UDP 端到端。当前完整增量与扰动记录见
上方「子项目 2：FINS 主站」。|
| `ads/*` | 35 | Beckhoff ADS/AMS：19 条 codec/地址/配置纯函数（NetId 文本↔6 字节与坏八位组拒绝、32 字节 AMS 头黄金帧与响应位/字段/短帧、Read/Write/ReadWrite 请求黄金帧、Read 响应与错误码、ReadState/ReadDeviceInfo 响应黄金帧、GET_SYMHANDLE/SYMVAL/RELEASE 请求黄金帧、句柄响应解析、错误码→`ErrorKind`、0x711 可重建、`AdsBasics` 通道标签与默认源端口/NetId）；7 条主站假流（工厂注册、符号读/写/ReadWrite、InvokeId 错配丢弃、0x711 重建句柄、ReadState 探活）；5 条主站↔从站真 TCP 回环（小端 Int32 解码 + 句柄缓存、写入回读、0x711 自愈、未知符号坏点、丢响应超时）；1 条 `uic sim` 示例配置端到端。当前完整增量与扰动记录见上方「子项目 4：ADS/AMS 主站」。|
| `iec104/*` | 45 | IEC 60870-5-104：21 条 codec/地址（`0x68`+长度自定界、APCI I/S/U 帧与 15 位序号、ASDU 头 VSQ/COT/CA、type 1/9/13/45/50/100/103 黄金帧、CP56Time2a、SIQ/QDS 质量位→`QualityType`、`ca:ioa` 地址与越界拒绝）；24 条主站回环/读/写（STARTDT/STOPDT/TESTFR、总召唤快照逐点位类型映射与质量聚合、断线重连、单点/设定命令与否定确认、命令不自动重发）；5 条从站纯函数 handler（总召唤快照+S 帧标记、单点/设定/时钟同步、COT=47）；1 条 `uic sim` 示例配置端到端。当前完整增量与扰动记录见上方「子项目 5：IEC 60870-5-104 主站」。|
| `mqtt/*` | 42 | 测试内 broker：CONNECT/SUBSCRIBE 字段、QoS0/1、主题渲染、重连补发、**重连退避的算术（`reconnect_backoff_doubles_then_caps`：`MqttClient.NextReconnectDelay` 纯函数，逐次翻倍、16s×2 截到 30s——此前这段 `Math.Min(30_000, delay*2)` 零断言，把上限改小会让 Broker 重启时被整批网关瞬间打崩、去掉翻倍则失去错峰，两条断言各做过扰动验证：去掉 `*2` → `expected <00:00:01>, got <00:00:00.5>`，上限改 60s → `expected <00:00:30>, got <00:00:32>`）**、`publishedSnapshotOnStart` 真正控制已知状态回放（`snapshot_replay_can_be_disabled` 用同一套测试 broker 钉住——关掉开关后重连仍补发 `$birth`（retained 会被 Broker 清掉，在线标记必须重发），但已知 `$state` 不再回放，用 2.5 s 稳定窗口确认「确实没发生」而不是恰好没取样）、**下线设备清 retained `$state`**、**命令去重窗口用单调时钟（校时跳变不会重复执行命令）**、**过期判定用单调「多久没收到报文」（校时跳变不伪造也不放过过期）**、TLS 发布与不可信 CA 拒绝、**证书链可信但主机名不符仍拒绝**（`mqtt/tls_rejects_hostname_mismatch`：用 SAN 只含 `broker.local`、不含 `127.0.0.1` 的证书当信任根，客户端连 `127.0.0.1`——链能建起来，但主机名必须让握手失败；这是防中间人的关键，§3.2 明写「校验证书链与主机名」，此前只测了「链不可信」这一半。非空验证把重建链后的 `errors &= ~RemoteCertificateChainErrors` 改成 `errors = None`，主机名不符的 broker 立刻被连上、用例 FAIL）；南向驱动：主题通配匹配、JSON 字段/类型/信封取值、首次读数前报 `Bad`（旧 `stale`）、QoS0/1 取数、点位字段覆盖、坏载荷与恢复、断线重订阅、标签越界与非布尔拒绝（`mqtt/options_reject_out_of_range_labels`：qos 0..1、keepAlive 5..600、reconnect 500..300000、staleAfter 0..86400 越界明确报错、tlsEnabled 非布尔报错，纯构造不连 Broker）、南向凭据与「CA 无 TLS」拒绝、订阅被 ACL 拒绝、**`config.rollback` 与 `outbox.drop` 在匿名 MQTT 通道上都固定被拒 `command.forbidden`**（文档明列这两个是「必须留在可挂 Bearer Token 的 REST 上的破坏性动作」；`command_privileged_action_is_forbidden` 与 `command_destructive_drop_is_forbidden` 各钉一条——尤其 `outbox.drop`：删掉 `CommandExecutor` 里那道 `Require(scope, OutboxDrop)` 守卫，匿名通道就能清空待投递数据，而带 confirm:true 发送时它退化成「not implemented」无 error 字段，实测 FAIL `expected <command.forbidden>, got <null>`，证明这道门真的在、且先于 confirm 检查触发） |
| `template/*` | 4 | 50 实例批量生成、参数类型/缺失/未知参数拒绝、未声明占位符拒绝；**同一模板产出 Modbus 与 S7 两台设备并同时通过校验**（FR-CFG-01 验收口径） |
| `csv/*` | 7 | 地址表达式（参考号/区域偏移/分列）、按 id 合并与冲突行号、死区模式与量程列、点位周期列、数组元素个数列、**dataType 接受线名/40 值别名并拒绝拼错的类型（不静默降级成 uint16）** |
| `contract/*` | 111 | 进程内真实 Kestrel 的 REST 契约（含 `drivers` 端点精确键集 `id`/`name`、**Prometheus 抓取端点的真实运行期序列**（HELP/TYPE、设备数与采集中设备数、无 sink 时仍导出 0、逐值可解析）、模板、CSV、导入导出、单点幂等、**幂等窗口用单调时钟**（校时跳变既不重复执行写命令、也不会永不失效）、**同一幂等键配另一份请求体返回 409**、**幂等台账随运行时实例走**（进程级静态字典会让新实例把重投当成重放、返回另一台网关的结果）、资源降级联动、脱敏配置往返、明文凭据被拒、journal 历史查询、审计写入/导出/拒绝留痕、点位有效周期、数组元素个数与值形态、**写入值按 scale/offset 反算成原始值**、**向不可写点位写入是逐条结果 ok=false/disabled/point.not_writable 而不是 4xx**（`point_write_to_readonly_is_rejected`：批量写把每个点位各自判一遍，不可写点位不抛异常、在自己的结果里标 disabled；错误表把 `point.not_writable` 列在端点专属段但此前零断言——既有写用例写的都是可写点位，从没有配置 writable=false 的点位来过这条路径）、**每个凭据字段（含 certificatePassword）在读写两侧都脱敏**、**驱动没注册时 apply 返回 422 并指出通道**（不是 500，也不会把在跑的设备拆掉）、**分页游标不合法时 400 而不是静默重来**、**超配额返回 429 且与登录锁定同 code**、**`uic_sse_connections` 反映真实连接数**（写死成 0 时看板永远显示没人订阅）、**SSE 按 `device/point` 过滤**（分隔符写错只是静默不出样本，所以质量码写错改为 400；未知 `quality` 不再建一条永远空的流）、**SSE 50 路并发上限**（真开满 50 条流 → 第 51 条 429 `request.rate_limited`，全部释放后名额可复用；删掉上限判断则第 51 条会挂死等 hello，用例用 10 s 保护判 FAIL）、**写请求体语法错误归 400 `request.invalid_json` 而不是冒成 500**（`JsonException` 不是 `ApiException`，不就地翻译就会被最外层兜底 catch 当成网关故障返回 500，污染告警与错误看板——配置导入早就归 422/400，写接口必须一致）、**配置类端点收到「JSON 合法但不是对象」的请求体（如 `[]`）不许冒成 500**（`config_non_object_body_is_client_error`：`ReadConfigTextAsync` 用 `root.TryGetProperty("config"/"json")` 认信封，而 `JsonElement.TryGetProperty` 在非对象根上会抛裸 `InvalidOperationException`，一路到最外层兜底 catch 就是 500 `internal.error`——把「请求体形状写错」误报成网关故障，与同一段代码「请求体不是 JSON 归 422」自相矛盾；三个调用点各自钉住：`validate` 200 + `valid:false`、`import` 422 `config.invalid`、`apply` 422 `config.invalid`，并复核运行中的配置没被坏请求动过。修复前实测就是 500 + `error.code == internal.error`（探针用例断言过），修后不再可达；这条也顺带说明 500 兜底只剩真正未预期异常、无确定性可达路径，不为其编造用例）、**v0 旧字段写成非字符串归 422/`valid:false` 而不是冒成 500**（迁移链 `GetValue<string>()` 遇数字/对象会抛裸 `InvalidOperationException`，REST 只按 `ConfigException` 分类「配置非法」，裸异常会冒成网关故障——和写请求体语法错误同类）、**`outbox.droppedLastHour` 是一小时窗口而不是累计值**、**停用设备仍在列表里但两个 state 分开表达**、HTTPS 监听、控制台新建设备的完整链路、**诊断包六部分齐全且配置脱敏**（manifest 带 gateway/apiVersion/site、脱敏后的配置不含明文 token、metrics 是真 Prometheus 序列、日志段不含明文、health 带聚合状态、devices.json 列出设备）；**北向命令的请求校验错误分类**（缺参 400 `request.missing_parameter`、破坏性命令缺 `confirm:true` 400 `request.confirm_required` 且拦在执行前——两条都是错误表明列的码，此前只有越权 403 被测）；**南向驱动能力声明逐一钉住**（`drivers_expose_capability_states` 现把 8 个内置驱动的 `Capabilities` 四态——Read/Write/Subscribe/Browse/Discovery/MultiRead/BitAccess/StructTypes 与 `Roles`/`Transports`/`AddressKinds`——全部点名；此前只有 modbus-tcp 的能力、virtual 的订阅/浏览/发现、mqtt 的读/写/订阅被测，**modbus-rtu/ascii 串口变体的能力四态**（注释声称与 tcp「能力一致」却从未断言）与 **virtual 的读/写/批量/位访问**是空白；能力是纯声明元数据（经 `/api/v1/drivers` 透给控制台驱动页渲染，运行期不据此 gate），声明漂移无人发现）；**MQTT 点位字段声明逐一钉住**（`address.path` 必填 + `address.property` 可选且 `scope:point`；此前只有 `address.path` 的 required 被测，`address.property` 的「声明存在且可选」无人钉——它和 path 一样由前端按元数据生成表单输入项，声明漂移无人发现；行为侧 `DriverUsesPointFieldOverride` 已证它生效，声明侧本轮补齐）、**北向单点位读不存在的点位返回 404 `point.not_found`**（与「设备本身不存在」`device.not_found` 是两件事，运维要从 code 一眼分清是点ID 写错还是整台设备没注册；错误表 northbound-api.md 明列此码，但此前只有 device 级 404 被测，point 级的 `FindPoint` 抛点无人断言）、**改不存在的账号返回 404 `user.not_found`**（表里明列此码，但用户端点此前只测过创建/更新/删除「存在」的账号，`Find(id)` 返回 null 的抛点无人断言；它与「密码错」401、「权限不足」403 是三件不同的事，管理员要看 code 直接知道账号不存在）、**加载不存在的配置版本返回 404 `config.version_not_found`**（错误表「端点专属」段落明列此码，但既有用例只拿真实版本 id 走 diff/回滚；未知 id 的抛点无人断言——回滚前必须能分清「版本号打错」404 还是「配置非法」422，`versions/{id}` 与 `diff?from=` 两条 LoadVersion 路径都钉住）、**取/删不存在的模板返回 404 `template.not_found`**（错误表「端点专属」段落明列此码，但既有模板用例只测过创建 + 用真实 id 实例化；未知 id 的两条抛点无人断言——`store.Get` 返回 null 的 GET 路径与 `DeleteAsync` 返回 false 的 DELETE 路径各自独立，缺模板时要能分清「模板名打错」404 与「模板内容非法」422）、**未翻译的 `KeyNotFoundException` 兜底归 404 `resource.not_found` 而不是 500**（错误表 404 行的 `resource.not_found` 不是某端点显式抛的，而是 REST 中间件对 `KeyNotFoundException` 的兜底翻译；驱动层/调度器/outbox 都直接抛裸 `KeyNotFoundException`，不该为每个调用点手写 `ApiException`——用真可达路径钉住：`driver.restart` 带不存在的 device 时 `GatewayRuntime._engine.Find` 抛裸异常，兜底必须归 404；删掉这道 catch 就会冒成 500 internal.error，把「设备名写错」误报成网关故障、淹没真正的 5xx）、**诊断端点 `/api/v1/diagnostics/network` 首次被覆盖**（文档在诊断表里列了它但此前零测试：缺 `device` 参数 400 `request.missing_parameter`、未知设备 404 `device.not_found`、正常路径解析出设备所属通道并报 protocol/transport；用默认 v1 的 virtual-bus（virtual/none）避开 serial 文件探测与 tcp 的 DNS/连接探测这类不稳定分支。附带确认：该端点里的 `channel.not_found` 是防御性死码——配置校验（`Validation.cs` 的 orphan-channel 检查，已由 `ConfigStoreTests` 与 `config_validate_reports_problems` 钉住）保证运行中配置的每台设备通道都可解析，故该 404 不可达、也未写进错误表，不为其编造用例）；**最后一个启用管理员被保护**（错误表 409 行的 `user.last_admin` 此前零断言：`auth_users_require_manage` 只测了创建/更新/删除「存在且不是最后管理员」的账号；`UserStore` 三条抛点各自钉住——`PUT {enabled:false}` 停用、`PUT {role:operator}` 降级、`DELETE` 删除最后管理员，都必须是 409 + `user.last_admin`，且事后 admin 仍启用、仍是管理员，证明约束不是「拒绝后又偷偷移除」。用静态 API Token（身份 `api-token`，不是任何用户）去删 `admin`，才能绕过 `user.cannot_delete_self` 直达 last_admin 这条；这条约束不能指望 UI 隐藏按钮，API 直连一样要被挡住，否则下一次改配置就没人有权限、只能停机改文件）；**不能删除自己的账号**（错误表 409 行的 `user.cannot_delete_self` 此前零断言：它判的是**身份**（`principal.Id == id`）而非角色，静态 API Token 身份是 `api-token`，上一轮的 last_admin 用例恰好绕开了它；必须**以 admin 本人登录**、改掉首次开机临时口令拿到干净会话，再拿自己的会话删自己 → 409 + `user.cannot_delete_self`（先于 last_admin 命中）；同时删一个**别人**的账号必须是 204，证明守卫只针对「删自己」、不是把所有删除都拦死；事后 admin 仍在、仍启用、仍是管理员）；**建账号时的两种拒绝此前零断言**：`contract/user_create_rejects_duplicate_and_unknown_role` 钉住错误表 400 行 `user.invalid_role`（`UserStore` 的 `Create` 与 `Update` **两条独立抛点**都钉，只钉一条则另一条校验被删也没人发现）与 409 行 `user.exists`（重名创建）；另两条原子性复核——被拒的创建不留半拉账号、被拒的更新不改原角色（角色校验在写入之前）。用「先建后重名」「PUT 一个存在的账号给不存在的角色」构造，code 一眼分清「名字占了」（换名即可）还是「角色根本不存在」（改参数）；另加强了 `auth_users_require_manage`：停用账号登录被拒此前只断言了 403 状态码、没点名 code，本轮补上 `error.code == auth.user_disabled`（403 也能是别的码——越权、未改临时口令；停用是管理员主动做的决定，与口令错、越权的处置方向完全不同，运维要从 code 一眼分清）；**改密时当前口令不对返回 400 `auth.invalid_password`**（错误表 400 行明列此码，此前零断言）：`contract/auth_change_password_rejects_wrong_current` 拿一个干净会话，用错误的当前口令 + 一个合法的强新口令改密 → 400 + `error.code == auth.invalid_password`，并核对被拒后原子性（真实口令仍能登录、错误尝试里那个新口令永远登不进）——当前口令校验在写入/吊销会话之前，被拒的改密不留任何副作用；用「合法的新口令」而非弱口令，把拒绝原因唯一钉在「当前口令错」上，不与 `auth.weak_password`（口令太弱）/`request.invalid`（坏请求）混淆；**新建账号时 id 非法返回 400 `user.invalid_id`**（错误表 400 行此前**漏列这个码**，本轮补上，代码里两条独立抛点也零断言）：`contract/user_create_rejects_invalid_id` 钉三种非法 id——空白（REST 层先拦，"'id' is required"）、含非法字符（空格/斜杠，`UserStore.ValidateId` 的字符集检查）、超过 64 字符（`ValidateId` 的长度检查），都必须是 400 + `error.code == user.invalid_id`；不传口令（服务端生成合法临时口令），把拒绝原因唯一钉在 id 上，不让 `auth.weak_password` 抢在前面；另核对三次被拒都没留下半拉账号、admin 仍在；**登录凭据错误返回 401 `auth.invalid_credentials`，且「口令错」与「用户不存在」给出同一个 code 与 message**（错误表 401 行明列此码，但此前只测了「错口令 = 401」状态码、没点名 code；更关键的是「不能区分是哪一个错」这条安全约束零断言——若两种失败给出不同 code/message，错误信息本身就成了一个账号枚举接口）：`contract/auth_invalid_credentials_does_not_distinguish` 用「已知 admin 配错口令」与「不存在的用户名」各打一次登录，断言 401 + `error.code == auth.invalid_credentials` 两次相同、message 也逐字相同；两次失败远低于每分钟 5 次的锁定阈值，不会触发 429；`AuthService` 的 switch 里 `Disabled → 403 auth.user_disabled`、`Ok → 成功`、`default（含 NoSuchUser 与 BadPassword）→ 401 auth.invalid_credentials`，本轮把这条「同一个 default 兜住两种失败」用真实运行期钉住；**静态 API Token 改密返回 400 `auth.not_a_user`**（错误表 400 行明列此码，此前零断言）：`contract/auth_change_password_rejects_api_token` 用静态 API Token（身份 `api-token`，带 `Roles.Admin` + `Permissions.All`，能过所有权限门）打 `POST /api/v1/auth/password` → 400 + `error.code == auth.not_a_user`；这个守卫在读取请求体之前，若被删，改密会一路走到「当前口令错」的 400 `auth.invalid_password`，管理员会误以为是自己口令记错、而实际是这个身份根本没有口令可改；**403 越权/权限拒绝点名 `auth.forbidden`**（`auth_roles_are_enforced` 此前只断言 4 处 403 状态码、从没点名 code；本轮补上 `error.code == auth.forbidden`，覆盖两个独立抛点——通用权限中间件（`RestApi.cs`，viewer 写点位、apply 配置、读审计都走它）与命令按动作查表（`RestApi.Config.cs`，viewer 跑 `driver.restart` 走它），两处都是同一种 403 但各自可能被删，故分别点名）；**口令策略拒绝 400 `auth.weak_password`**（错误表 400 行明列此码，此前零断言——既有用例要么不传口令、要么用合法强口令，刻意绕开）：`contract/weak_password_is_rejected` 钉住 `UserStore.ValidatePassword` 的三条独立分支、分别由三个 REST 调用点到达——太短（< 8，新建账号显式给弱口令）、太长（> 128，重置已有账号口令）、与当前口令相同（改密时新口令设成当前口令），都必须是 400 + `error.code == auth.weak_password`；另复核被拒的创建没留下半拉账号。认证的 8 条见 `contract/auth_*`）、**写入值的类型与点位 dataType 不符时，逐条结果 ok=false / quality=bad / error 以 `value.type_mismatch` 开头**（`write_value_type_mismatch_is_rejected`：给 float64 的 temp 发一个 uint16 值 → 在写提交到驱动之前就被网关拦下，和 `point.not_writable` 同属 per-item 结果、HTTP 仍 200；此前零断言——既有写用例写的都是类型匹配的値，删掉那段 `item.Value.Type != point.DataType` 校验会把类型不符的值一路送到引擎/驱动，被更含糊的方式失败或静默塞进寄存器，现场看不出是「值类型写错」；同批再放一个类型正确的 flag 写入，证明拒绝是逐点、不株连同批其它写入）、**驱动整体断连时写端点把 pending 点位标成 `comm_error` 而不是让驱动异常冒成 500**（`write_driver_disconnect_is_comm_error`：给设备加 `fault:disconnect` 标签后 REST 写入 → 引擎 `WriteAsync` 整体抛 `DriverException.Connection`，REST 层 catch 块把每个 pending 点位转成逐条结果 ok=false / quality=comm_error / error 带连接失败信息（HTTP 仍是 200）；引擎层对驱动 `DriverException` 是吞成逐点 outcome（`CommErrorBatchIsRetried` 钉住「返回坏质量批」路径），不整体抛——只有驱动写**整体抛异常**时（如 VirtualDriver fault=disconnect）才走 REST catch 块；删掉 catch 块后驱动异常冒到最外层变成 500 internal.error，而非逐点 comm_error）、**写后确认（confirm:true）回读值与写入值不一致时逐条结果 ok=false / quality=uncertain / error 以 verify.mismatch 开头**（`write_confirm_mismatch_is_reported`：写入已经下发到设备，「不一致」不是「被拒绝」——现场处置是查设备是否保持该值，而不是查配置；用 sine 波形写入一个固定大值 9999，回读拿到持续变化的正弦值，必然不匹配；DataValue.Matches 的 1e-6 容差对这种量级差异不起作用；删掉 VerifyWriteAsync 里的 mismatch 检查后，不匹配的值会被标成 ok=true / verified=true，用例 FAIL `expected <False>, got <True>`；恢复后 PASS。注：verify.readback_failed（回读本身抛异常）已由引擎层 EngineTests.WriteReadbackFailureIsNotAWriteFailure 用 ScriptedDriver ThrowOnRead 钉住，REST 层 outcome.Error 是纯透传，不新增重复 REST 用例）、**SSE 响应头必须带 Cache-Control: no-cache, no-transform 与 X-Accel-Buffering: no**（`sse_response_headers_are_set`：这两项是反向代理的契约——no-transform 阻止中间件对响应体做压缩/改写，否则 SSE 事件流被 gzip 后客户端会等到整块缓冲才吐出第一批事件，表现为「数据不动」；X-Accel-Buffering: no 明确告诉 nginx 不要缓冲；删掉 RestApi.Stream.cs 里这两行后用例 FAIL `Cache-Control carries no-cache, was <>`；这两项在开发机直连 Kestrel 看不出问题，只有上反向代理才暴露，所以必须在直连时就钉住）、**SSE 每条样本事件必须带 id: device:point:seq**（`sse_events_carry_id`：id 是 SSE 客户端去重的关键——断线重连时客户端用 Last-Event-ID 头回投，id 缺失或格式漂移会让客户端的乱序/重放处理静默失效，而事件流本身看起来正常；既有 SSE 辅助方法 ReadSamplesAsync 只解析 event:/data:，从没看过 id: 行；新用例读原始行断言 id 行以 v1:temp: 开头且 seq 分量是正整数；删掉 WriteEventAsync 里 id 行写入后用例 FAIL `the first sample event carries an id line`；恢复后 PASS）、**SSE heartbeat 参数必须落在 1..300 秒**（`sse_heartbeat_range_is_enforced`：文档参数表明列「心跳间隔秒数，1..300，默认 15」，但既有 SSE 用例都只用合法值（30 或上界 300），从没发过越界值；下界（0）与上界（301）两个分支各自独立——只测一端时另一端的范围判断被删也不会被发现；heartbeat 是客户端控流与判活的旋钮，设 0/负数会让服务端按 0 秒间隔狂发心跳把连接打满、日志刷爆，设 300 以上则客户端要等 5 分钟才知道连接已死、掉线感知失灵，两个方向都必须是硬拒绝而不是静默夹取到边界；另钉住 1 与 300 本身放行，否则「夹取」实现会把合法值也拒了；删掉 RestApi.Stream.cs 里 heartbeat 范围校验后 `heartbeat=0` 从 400 变成 200，用例 FAIL `heartbeat=0 is rejected (below the lower bound): expected <BadRequest>, got <OK>`；恢复后 PASS）、**SSE hello 握手事件必须回显订阅信息**（`sse_hello_echoes_subscription`：建流后第一个 hello 事件的 data 载荷四个字段此前零断言——既有 SSE 用例只断言「流以 event: hello 开头」，从没读过载荷；文档参数表明确承诺客户端要拿 hello 里的 filters 回显核对订阅表达式是否被原样接受（写错分隔符不报错，流照样建立、只是永远没样本，回显是发现拼写错误的唯一线索），heartbeatSeconds 是客户端判活节奏的唯一依据；新用例读原始行解析 hello 载荷，断言 server=uic、apiVersion 一致、heartbeatSeconds 回显请求的非默认值 42（而非默认 15）、filters 原样回显订阅串 v1/temp；删掉 hello 载荷里 filters 回显后用例 FAIL `hello carries the filters array`；恢复后 PASS）、**SSE 空闲时必须按 heartbeat 间隔真的发出心跳事件**（`sse_heartbeat_is_sent_when_idle`：文档事件表列 `heartbeat` 事件「空闲到间隔」发 `{ts}`，但所有既有 SSE 用例都用 `heartbeat=30` 且 10 秒内有样本，`Task.WhenAny(waitRead, waitHeartbeat)` 的 heartbeat 一侧从未被触发过；心跳是 SSE 判活的唯一机制，缺失会让客户端一直等下去、掉线感知失灵，而现象是「数据流莫名卡住」而非「连接已断」，排障时极难联想到是心跳没发。用 const 波形（值不变、死区不产生新样本）构造空闲场景 + `heartbeat=1`，断言收到载荷带 `ts` 的 heartbeat 事件；不断言「先有样本」——订阅时机相对采集是任意的，baseline 样本不一定落在订阅之后。删除 `RestApi.Stream.cs` 里的心跳发送块后用例 FAIL `a heartbeat event is sent once the link is idle`；恢复后 PASS。注意：读取必须用带超时的 linked token，否则心跳被删时一条数据都不来、`ReadLineAsync` 永久阻塞，只能拖到 harness 超时而不是干净报错——本轮首次扰动正是踩到这个坑（FAIL 文案为 `timed out after 180s` 而非断言命中），修行后用例 12.5s 就如实判负）、**一键回滚 `config.rollback` 的审计 detail 三字段（`requested`/`durationMs`/`restartedDevices`）此前零断言**（`rollback_audit_carries_requested_duration_restarted`：FR-CFG-10/FR-OPS-04 把回滚作为一次独立操作留痕在审计里、带切回的 version id/耗时/被重启的设备，但 `config.rollback` 的 detail 此前只在 `audit/survives_restart` 里作为 action 字符串出现、没断言带这三项——`audit/*` 只覆盖查询/seq 单调/轮转/损坏尾/分页；新用例改一处设备名 apply 成 v2 后 REST 回滚到 v1（`POST /api/v1/config/rollback`，`confirm:true`），查 `GET /api/v1/audit?action=config.rollback` 断言 `detail.requested` 正是回滚到的版本 id、`detail.durationMs` 非负整数、`detail.restartedDevices` 是数组且只含被重启的设备 id；断言走真实 HTTP：审计在端点里经 `AuditedAsync` 组装 detail，只测底层 `AuditLog` 会漏掉「端点拼错字段名」；非空验证把 `requested` 写死成常量 / 把 `restartedDevices` 从 detail 去掉 / 把 `durationMs` 写成 `-1`，三次都 FAIL，恢复后 2.2s PASS）、**响应头 `X-Request-Id` 回显客户端传入的值**（`request_id_echoes_the_client_value`：northbound-api.md 中间件一节明写「响应头 X-Request-Id 会回显客户端传入的值（没传就生成一个），日志里也用同一个 id」，但既有 `audit_records_write_and_config` 只在**响应**里读服务端生成的 id、从没在**请求**里带过 `X-Request-Id`，所以这条文档承诺的「回显」半边此前零断言——把 RestApi 里读请求头那行删掉、改成永远自己生成，那套审计用例照样全绿。新用例带一个固定的客户端关联 id 打到公开端点 `/api/v1/version`，断言响应头逐字回显；再不带打两次，断言服务端生成 `req-` 前缀且每次各不相同（不是写死常量）。删除回显后第一条断言 FAIL `expected <"client-trace-abc123">, got <"req-…">`；改前缀后第二条断言 FAIL `an absent id is generated with the req- prefix`；恢复后 0.4 s PASS）、**审计里一条 `auth.forbidden` 记录的 `detail` 带 `role`/`permission`/`code`**（`forbidden_audit_record_carries_role_and_permission`：northbound-api.md 审计一节明列 `auth.forbidden` 的 `details` 带 `permission` 与 `role`，其中 `role` 是「角色配错了」还是「有人在点不该点的按钮」的**唯一线索**；但既有 `auth_roles_are_enforced` 查 `?action=auth.forbidden` 时只断言了 `actor` 与 `result`，它对 `details.permission` 的断言读的全是**HTTP 错误响应体**的 details，不是这条审计记录的 detail——`AuditDenied` 拼审计 detail 时把 `role` 漏掉、或写成账号 id，审计仍会留下「谁被拒、结果 denied」，运维却再也无法从一条拒绝里分辨角色配错与误点按钮。用真可达路径（viewer 写点位，走通用权限中间件这条抛点，与命令的逐动作查表是两条独立抛点）钉住：查审计断言 `detail.role=="viewer"`、`detail.permission=="point.write"`、`detail.code=="auth.forbidden"`、`result=="denied"`；四条断言**逐条扰动**验证会 FAIL——把 `role` 写成 `principal.Id` → `expected <"viewer">, got <"viewer3">`；审计 detail 的 `permission` 参数改成别的 → `expected <"point.write">, got <"wrong.permission">`；`code` 参数改成别的 → `expected <"auth.forbidden">, got <"auth.wrong">`；审计写 `"denied"` 改成 `"ok"` → `expected <"denied">, got <"ok"`；恢复后 1.5 s PASS。`DenialSeen` 是按「身份+路径」30 秒去重的静态表，用例先 `ResetDenialThrottleForTests()` 保证这条拒绝一定落新记录，不退化成「查不到记录」）、**改密成功后删除初始口令文件**（`auth_login_forces_password_change` 本轮加固：configuration.md「账号与初始口令」第 4 条与 northbound-api.md 都写「改密成功后删除初始口令文件——它继续留在磁盘上等于口令从未改过」。端点 `RestApi.Auth.cs` 的 `ClearInitialPasswordFile()` 才是真正的触发器，但既有隔离单元用例 `auth/password_change_clears_must_change` 是**自己手动调** `Clear` 方法再断言文件没了——证明的是「方法能删」，不是「端点会调」。本轮在这条真走 REST 改密的用例里补断言「改密后 `!File.Exists(InitialPasswordPath)`」（上面已成功读过该文件，故是「已删」而非「从未存在」）；注释掉端点的 `ClearInitialPasswordFile()` 后断言 FAIL `the initial password file is deleted once the password is changed`，恢复后 3.7 s PASS）；**`outbox.flush` 指定不存在的 sink 返回 404 而不是 200**（`outbox_flush_unknown_sink_is_an_error`：northbound-api.md 命令一节明确「指定不存在的 sink 返回错误而不是静默成功——操作员会据此判断积压是否真的清空了」，但既有 outbox.flush 用例只传合法 sink `mqtt`、从不传未知 sink；把 `Outbox.FlushAsync` 里「未注册就抛 `KeyNotFoundException`」改成静默返回，命令会回 200 `outbox flushed for 'ghsot'`、运维以为积压清空实际一条没推。用例打 REST 命令 `outbox.flush` + `sink=ghost` → 404 `resource.not_found` 且消息点名 `ghost`；两条断言分别扰动：删掉 throw 退化成静默 → `expected <NotFound>, got <OK>`；消息去掉 sink 名 → 消息断言 FAIL）；**「配置了但从没采到」的点位如实报 `not_connected` + 按点位 `dataType` 的 0 占位值**（`uncollected_point_reports_not_connected_placeholder`：northbound-api.md §设备与点位 最后一句明写「`quality: "not_connected"` 与 0 占位值，不会编一个看起来正常的读数」，但既有 `disabled_device_shows_both_states` 只断言停用设备点位「quality != good」——把 `not_connected` 改成 `disabled`/`bad`、或把占位值编成 1，那条弱断言都照常通过，现场表现为「停用设备报了个像模像样的 42℃」、运维去查设备而不是查配置。用例用停用设备（不采集）读 `temp`（float64）与 `flag`（bool），断言 `quality="not_connected"`、`temp.value={"type":"float64","num":0}`、`flag.value.type="bool"`；三条断言分别扰动：质量码改 `disabled` → `expected <"not_connected">, got <"disabled"`；占位类型写死 float64 → `expected <"bool">, got <"float64">`；占位值改 1 → `expected <0>, got <1>`，恢复后 2.6 s PASS）、**CSV 点表导入「合并而不是整表替换」**（`points_csv_import_overlays_by_id_without_full_replace`：文档示例里 `updated: ["temp"]` 点名了同 id 覆盖，但既有 CSV 用例的导入行全是新增（extra/temp2），`PointCsv.Import` 的 `updated.Add` 分支与 `PointCsv.Merge` 的「用导入值覆盖既有值」分支此前零断言——把同 id 行误算成 added、把覆盖写成保留原值、或把合并写成整表替换，那条用例都照常通过，而现场依赖的正是「导入一张点表后只有那几个点变了、其余不动」。用例用一条同 id `temp` 行（换单位 Pa/量程 -50..150）导入并 apply，断言 `added` 为空、`updated` 报 `temp`、读到的 `temp` 已换成 CSV 的单位与量程、未提及的 `flag` 原样保留；三条断言各自扰动：同 id 行误算 added → FAIL `the only row reuses an existing id`；覆盖写成保留原值 → FAIL `expected <"Pa">, got <"°C">`；合并写成整表替换 → FAIL（`flag` 找不到），恢复后 1.9 s PASS）、**`diag.bundle` 命令把 zip 真落到 `{dataDir}/diagnostics/` 并返回可打开的路径**（`diag_bundle_command_writes_a_real_zip_under_data_dir`：文档 §命令明写「容器随时被替换，操作员需要在下一次重启前把文件拷走」，但既有 `mqtt/command_diag_bundle_is_whitelisted` 用 stub control 只回 `ok=true`+假路径、`diagnostics_bundle_carries_the_four_parts` 打的是 GET 端点拿字节流，都不经过 `GenerateDiagnosticsAsync` 的落盘分支——写临时目录、返回不存在路径、落空 zip，两条既有用例都不失败。本用例打真实命令、从 `detail` 取回路径，断言文件存在、落在 `dataDir/diagnostics` 下、是含 `manifest.json`/`metrics.txt` 的有效 zip；三条断言各自扰动：写到 `path+".missing"` → FAIL `the returned path points at a file that actually exists`；写到临时目录 → FAIL `the bundle is written under dataDir/diagnostics`；落空 zip → FAIL `the written zip carries manifest.json`，恢复后 3.2 s PASS）、**`auth.forbidden` 按「账号+路径」30 秒去重**（`forbidden_audit_dedupes_by_actor_and_path`：文档 §审计明写这条去重，但 `audit_denies_are_recorded` 钉的是另一本字典 auth.failed 的去重、`forbidden_audit_record_carries_role_and_permission` 只发一次拒绝验 detail 字段——`DenialSeen` 的按路径去重此前零断言。用同一 viewer 对同一路径连发两次、另一路径发一次，断言只落 2 条：删掉去重 → FAIL `expected <2>, got <3>`（脚本点不该点的按钮会刷满磁盘）；key 退化成只按账号 → FAIL `expected <2>, got <1>`（换路径的拒绝被吞），恢复后 3.2 s PASS）、**`outbox.drop` 带 `confirm:true` 时返回 200 + `ok:false` + 「not implemented」而不是静默成功**（`outbox_drop_reports_not_implemented_instead_of_silent_success`：northbound-api.md §命令明写 outbox.drop「需要 confirm: true；本版本明确返回未实现」，但 `command_requires_confirm_for_destructive_actions` 只打了 `confirm:false` 被 400 拦下那一半，`confirm:true` 走到 `return new CommandResponseDto(action, false, ...)` 这条分支此前零断言。三条断言各自扰动：把 `ok` 改 `true` → FAIL `expected <False>, got <True>`（运维清积压时看到「成功」以为数据已丢、停止排查）；detail 换成「outbox dropped」→ FAIL `'not implemented' not found`（同一类假成功）；改成抛 400 → FAIL `expected <OK>, got <BadRequest>`，恢复后 1.9 s PASS）、**列表的 `q` / `device` 过滤参数逐个钉住**（`list_filters_narrow_by_q_and_device`：§设备与点位明写「设备列表另支持 `q`（按 id / 名称过滤）；点位列表支持 `device`、`quality`、`q`」，但 `quality` 之外全是零断言——`q` 从没被任何用例发过；点位的 `device` 只出现在分页用例里而那套配置**只有一台设备**，所以「排除别的设备」从没被证明过；点位 `q` 与 `/devices/{id}/points?q=` 也各是一行独立代码。用两台名称/点位都不同、但都含同名 `temp` 的设备，五条断言对应五处独立表达式：设备 `q` id 分支（删 → `<1>, got <0>`）、名称分支（删 → `<1>, got <0>`）、点位 `device` 过滤（改成恒真 → `<2>, got <4>`）、点位 `q`（恒真 → `<1>, got <4>`）、单设备点位 `q`（恒真 → `<1>, got <2>`），五条分别扰动、恢复后 1.8 s PASS）、**`GET /api/v1/logs` 的 `level`/`device`/`limit` 过滤首次被覆盖**（`logs_endpoint_filters_by_level_and_device`：§诊断 :993 明写该端点「按 `level` / `device` / `limit` 过滤」，但此前该端点**零 HTTP 覆盖**，provider 级 `RingBufferReturnsNewestFirst` 只测了 limit / 最新在前 / capacity，从没测过 `level` 这一维。往运行时共用的环形缓冲播种两台设备（`logdev-a` Information+Warning、`logdev-b` Warning+Error）后经真实 HTTP 查询，六条断言对应六处独立分支、逐条扰动：设备过滤（删 → `<2>, got <4>`）、按时间倒序（改最旧在前 → 首条从 `alpha-warn` 变 `alpha-info`）、`level` 字段透传（错取 category → `expected <"Warning">, got <"uic.test">`）、`level` 最低级别过滤（删 → `<1>, got <2>`）、`level` 是下界而非精确匹配（改 `!=` → `<2>, got <1>`）、`limit` 截断（忽略 → `<1>, got <2>`），六处分别扰动、恢复后 PASS）、**历史查询 `interval` 写坏时 400 而不是 500**（`history_rejects_invalid_interval`：§历史查询 :731 把 `interval` 列为时间桶参数、错误表 :173 把坏参数归 400 `request.invalid_parameter`，但既有历史用例只发过合法 interval，两条独立分支此前零断言。① 非 duration 格式（`abc`）：端点把 `DurationConverter.Parse` 的 `FormatException` 翻译成 400，删掉这道 catch 会冒成 500 `internal.error`（实测 `got <InternalServerError>`）；② 时长为零（`0s`）：`ParseInterval` 的 `<= 0` 守卫必须拒，删掉守卫后 `intervalTicks=0`、降采样里 `ticks / 0` 除零 → 500（同样实测 `got <InternalServerError>`）。两条断言各自对应一处独立分支，恢复后 1.8 s PASS）、**配置版本列表的 `current` 标记**（`version_list_marks_the_current_one`：§配置 :867 把 `GET /api/v1/config/versions` 列为「版本列表」，每项带一个 `current` 标记，控制台据此给当前生效版本打「当前」芯片、并只对非当前版本显示「回滚」按钮（`ConfigPage.BuildVersionRow`）——但此前零断言（既有用例只打过 `versions/nope` 的 404）。写死成 `true` → 所有版本都显示「当前」、回滚入口全消失（`expected <1>, got <2>`）；写死成 `false` → 当前版本也显示「回滚」，可能回滚到正在跑的那一版、白白触发一次热更新（`expected <"v24…">, got <"v03…">`）；改标成旧版本（`!= current`）同样命中第二条断言。两条分别扰动，恢复后 1.9 s PASS）、**`uic_outbox_pending` 反映真实积压而不是常数 0**（`outbox_pending_gauge_reflects_a_real_backlog`：architecture.md :208 把 `uic_outbox_pending` 列为「队列积压」的 gauge，但既有 `metrics_export_runtime_series` 只在**没有 sink** 时断言它导出 0——「永远是 0」恰好也能通过那条断言。积压口径写死成 0 时，盘上/内存里堆着几十万条没投出去的记录，看板却显示队列已空，运维会以为下游只是慢、不会去查 broker/磁盘。开 journal（它就是 outbox 的一个 sink）并把 flush 间隔调到 1 小时——outbox 循环启动时冲一次空队后就长时间挂起，此后的正弦样本只入队不投递、积压稳步上升；轮询 metrics 到 `uic_outbox_pending >= 1`。把 gauge 写死成 `() => 0` → FAIL「uic_outbox_pending reports a real backlog instead of a hardcoded zero」（15 s 轮询超时判负），恢复后 1.8 s PASS）、**配置差异的 `from` 必填与 `to` 缺省**（`config_diff_requires_from_and_defaults_to_current`：§配置 :869 把 `GET /api/v1/config/diff?from=&to=` 列为「两个版本的语义差异」，端点里 `from` 必填、省 `to` 时默认取当前生效版本（`RestApi.Config.cs` :109-111）——此前都零断言（既有用例要么给全 `from`，要么拿不存在的 `from` 打 404）。缺 `from` 若不拦会走到 `LoadVersion(null)` 变 404「版本不存在」，运维会以为版本号记错、实际只是忘了带参数；省 `to` 若不默认到当前版本（如默认成 `from`），diff 永远返回空，「刚改了什么」永远看不到。三条断言各自可扰动：① 删 `from` 守卫 → 400 变 404「expected `<BadRequest>`, got `<NotFound>`」；② 把码改成 `request.invalid` → 状态仍 400、码断言失败「expected `<request.missing_parameter>`, got `<request.invalid>`」；③ `to` 默认改成 `from` → 响应 `to` 落到旧版本「expected `<"v2ef…">`, got `<"v038…">`」。各自恢复后 PASS）、**`uic_audit_write_failures` 在审计降级时非零**（`audit_write_failures_metric_reports_degradation`：northbound-api.md :852 与 configuration.md :821 都把「审计写失败」承诺成可观测——指标非零、审计进入降级；但既有 `audit/failed_writes_degrade_instead_of_throwing` 只断言了 `AuditLog.WriteFailures` 这个数据源，没证明它真的被导出成指标，而告警/看板正是盯这条序列。把审计目录指到一个已存在的普通文件（`CreateDirectory` 必然失败，与单元用例同一注入手法），走一次会留痕的 REST 写入（审计失败不阻断业务，仍返回 200），再抓 metrics 断言 `uic_audit_write_failures >= 1`；非空验证把 gauge 写死成 `() => 0` → FAIL「...（write=200, got 0）」，恢复后 2.5 s PASS）；同轮还给 `contract/resource_pressure_degrades_health` 补了 `uic_disk_free_bytes` 的导出断言（不增条数）——FR-OPS-05 把「资源水位都有序列」承诺成看得到，但该 gauge 此前只有注册没有取值断言：它与 `/health` 的 `freeBytes` 读同一个 `ResourceMonitor` 字段，抓取端只看得到这条序列，退化成 -1（未知）或写死 0（看板永远显示磁盘满/空）都无人发现；在既有资源告急用例里加一条断言 `uic_disk_free_bytes` 与 `/health` 的 `freeBytes` 同源（写死 `() => 0` → FAIL `health=36756090880, gauge=0`，恢复后 2.7 s PASS），基线仍 500 不变）；`contract/samples_published_counter_is_exported` 给「样本发布」计数器补了导出断言（**新增 1 条** `contract/*` 91、基线 501）——architecture.md :208 与 FR-OPS-05 都把「样本发布」列为一条序列，但 `uic_samples_published_total` 此前只在 `SampleFanout` 里自增、零断言，序列缺失/标签写错/计数不走时看板「每秒样本数 / 坏质量占比」是空的或错的而采集照常跑。关键点是 `SampleFanout.Publish` 在**没有 sink 时直接 return**（「样本没发出去」的正确语义），所以无 sink 的 `metrics_export_runtime_series` 里这条序列根本不出现——本用例开 journal 让它成为真实 sink。三条断言各自可扰动：device 标签写死 → FAIL `is exported per device`；自增量 1→0 → FAIL `reflects published samples (got 0)`；quality 标签写死 → FAIL `expected <"good">, got <"bad">`）；`contract/device_stats_report_success_rate_and_p95` 给设备列表的「成功率 / P95」补了断言（**新增 1 条** `contract/*` 92、基线 502）——§设备与点位 :471 明写设备列表「含运行态、成功率、P95」，但 `devices_and_points_are_listed` 只断言 id/protocol/points，`stats.successRate`/`stats.p95DurationMs` 零断言；构造 `fault=address`+`faultAt=1` 的虚拟设备（地址错只体现在点位质量上、`faultAt=1` 只注入一次所以链路随后恢复）使 `readsFailed=1`、`readsTotal` 增长，三条断言各自扰动：失败未计数 → `failed=0`、成功率写死 1.0 → `expected 0.8571, got 1`、P95 恒 0 → `got 0`）；`contract/point_view_exposes_config_fields` 给单点响应的 `writable`/`deadband`/`deadbandMode` 补了断言（**新增 1 条** `contract/*` 93、基线 503）——§设备与点位 :516-534 的单点示例点名这三个「原样来自点位配置」的字段，但既有用例只断言 value/quality/unit/seq/interval/effectiveInterval/rangeMin/rangeMax/count，这三个字段零断言；用 `writable=false`+`deadband=5`+`deadbandMode=percent`（配 0..100 量程）的点位 GET 单点，三条断言对应 `ToPointView` 采集分支 :534/:535/:536，逐条扰动：writable 写死 true → `expected <False>, got <True>`、deadband 写死 0 → `expected <5>, got <0>`、deadbandMode 写死 "absolute" → `expected <"percent">, got <"absolute">`）；`contract/health_state_buckets_split_by_runtime_state` 给 `/api/v1/health` 的设备状态分桶补了断言（**新增 1 条** `contract/*` 94、基线 504）——§健康 :233 的示例把设备拆成 `devices.collecting`/`degraded`/`faulted`，但既有健康用例只断言 status/resources/outbox/problems，三个桶零断言；用三台虚拟设备造三种共存运行态（正常→collecting、`fault=bad`+`failureThreshold=1000`→degraded、`fault=bad`+`failureThreshold=1`→faulted），四条断言对应 `Scheduler.Health` 四处独立表达式，逐条扰动：total 写死 2 → `expected <3>, got <2>`、collecting/degraded/faulted 谓词各改 Connecting → `expected <1>, got <0>`）；`contract/audit_query_filters_by_result_and_target` 给审计查询的 `result`/`target` 两个过滤维度补了断言（**新增 1 条** `contract/*` 95、基线 505）——§审计 :785-795 的查询参数表列了 `result`/`target`，`AuditLog.Matches` 各一行，但既有审计用例只用过 `action`（偶尔 `actor`），这两个零 HTTP 断言；一次批量写播种 `temp`=ok/`v1/temp` 与只读 `ro`=failed/`v1/ro`，`?action=point.write&result=failed` 只应剩 ro、`?action=point.write&target=v1/temp` 只应剩 temp，删 result 或 target 过滤 → 对应查询变 2 条 `got 2: v1/temp=ok, v1/ro=failed`）；`contract/audit_query_filters_by_time_window` 给审计查询的 `from`/`to` 时间窗补了断言（**新增 1 条** `contract/*` 96、基线 506）——§审计 :789 的时间窗参数此前零断言（全测试套件从不传），`AuditLog.Matches` 的 `entry.At < From || entry.At > To` 一行落实；写一条真实 `point.write` 后，覆盖现在的窗口返回该条、`to` 早于写入的过去窗口为空（钉 `At>To`）、`from` 晚于写入的未来窗口为空（钉 `At<From`）；三条分别扰动：上界永假 → 过去窗口 `got 1`、下界永假 → 未来窗口 `got 1`、整行恒 false（过度过滤）→ 覆盖窗口 `got 0`）；`contract/audit_query_filters_by_actor` 给审计查询的 `actor` 过滤补了有效断言（**新增 1 条** `contract/*` 97、基线 507）——§审计 :791 的 `actor` 参数此前零有效断言（唯一发过 `actor=` 的 forbidden 去重用例只播种 `viewer4` 一个账号，删掉过滤照样返回 2 条）；用静态 API Token（`api-token`）与真实 operator 账号各写一次同一 `temp`，`?action=point.write&actor=<operator-id>` 只应剩 operator 那一条，删 actor 过滤 → 变成 2 条 `got 2: operator-audit, api-token`）；`contract/diagnostics_network_checks_serial_port_existence` 给 `/api/v1/diagnostics/network` 的 serial 连通性检查补了断言（**新增 1 条** `contract/*` 98、基线 508）——此前 `diagnostics_network_reports_channel` 只覆盖设备/通道解析、注释里主动把 serial 分支当成「依赖网络不稳定」绕开，但 serial 的判据是 `File.Exists(port)`、完全确定；配两条 serial 通道（真实临时文件 vs 从不创建的路径），① `port` 回显配置路径（`result["port"]` 置 null → `got <null>`）、② 真实文件 `exists=true`（恒设 false → `got <False>`）、③ 不存在路径 `exists=false`（恒设 true → `got <True>`），三处分别扰动分别 FAIL）；`contract/health_points_split_good_bad` 给 `/api/v1/health` 的 `points.good/bad` 两向聚合补了断言——6 态收口后 `stale` 桶已退役，三种真实数据源（虚拟正常读回→good、`fault=bad` 虚拟设备→bad、订阅成功但从未收到报文的 MQTT 南向设备→bad）各造一台单点设备，断言 `good=1`、`bad=2`，并显式断言响应里不再出现 `stale` 键；`contract/diagnostics_network_checks_tcp_dns_and_connect` 给同一诊断端点的 **tcp 分支**补了断言（**新增 1 条** `contract/*` 100、基线 510）——上一轮把 tcp 写成「依赖真实网络、未做自动断言」，但 DNS/TCP 都能用回环 + 真实监听器 + 必然解析失败的主机名确定造出：`tcp-live`（127.0.0.1 + 真实监听端口）→ `dnsOk=true`、`tcpOk=true`，`tcp-dead`（先绑定再释放的端口）→ `tcpOk=false`，`tcp-nodns`（超长标签非法主机名）→ `dnsOk=false`；四条断言各绑一条独立表达式，分别扰动分别 FAIL（`dnsOk` 写死 false、`tcpOk` 写死 false、TCP catch 改 true、DNS catch 改 true）；`contract/version_content_loads_the_requested_historical_config` 给 `GET /api/v1/config/versions/{id}` 的**成功路径**补了断言（**新增 1 条** `contract/*` 101、基线 511）——此前只打过 `versions/nope` 的 404，取真实版本零 HTTP 断言（把 `LoadVersion(id)` 换成当前配置或固定某版都 200 通过）。造两版后按 id 取回：`version` 回显请求 id（写死 `"wrong"` → 红）、旧版得旧内容（换成 `CurrentConfig` → 只坏这条）、新版得新内容（换成 `Versions().Last()` → 只坏这条），三处分别扰动分别 FAIL）、`contract/login_audit_event_records_who_logged_in` 给**登录成功也留痕**补了审计断言（**新增 1 条** `contract/*` 102、基线 512）——FR-OPS-04 与 northbound-api.md §认证 :835 都把「登录成功也写一条 `auth.login`/`ok`/`actor=账号id`」列为契约，与失败登录（`auth.login`/`denied`/`actor=anonymous`，由 `contract/audit_denies_are_recorded` 钉住）成对，构成「谁成功登录了」的追责证据；但成功分支此前零断言（删掉端点里那行 `ctx.Audit?.Write("auth.login","ok",…)`，登录照样返回 token、失败审计用例照样绿）。用真实 operator 账号（`SignInAsAsync` 建号并登录）造一条成功登录后查 `?action=auth.login&result=ok&actor=账号id` 只应剩一条；删掉成功登录那行审计 → 查询 0 条（实测 `got 0`），恢复后 3.2s PASS）、`contract/account_changes_are_audited` 给**账号变更留痕**补了审计断言（**新增 1 条** `contract/*` 103、基线 513）——northbound-api.md §审计 :842 明写「`user.create` / `user.update` / `user.reset_password` / `user.delete`：账号变更本身必须留痕」，这是账号目录唯一的问责线；但 `auth_users_require_manage` 只测操作成功与副作用、从不查审计，删掉端点里任一条 `WriteAudit(ctx, http, "user.*", …)`，操作照样成功而对应变更在审计里彻底消失。用真实管理员账号（`SignInAsAsync` 建 admin，actor 才是真实账号 id）对被操作账号依次建号/改名/重置口令/删号，四条断言各查一条 `action+target` 恰好一行且 actor 是真实账号 id，逐条扰动分别 FAIL（四条 WriteAudit 各删一条 → 对应查询 `got 0`）；改名的 before/after 明细还对调显示名验证`expected <"Target One">, got <"Renamed Target">`，证明审计记下了「改成了什么」而不只是「有人点了」）、`contract/password_change_audit_event_records_who_changed_it` 给**改密成功留痕**补了审计断言（**新增 1 条** `contract/*` 104、基线 514）——northbound-api.md §审计 :835 把「`auth.login`（成功与失败）、`auth.logout`、`auth.password_changed`」三者并列点名，但 `auth.password_changed` 此前零断言：改密成功路径无错误码无异常，删掉端点里那行`WriteAudit(ctx, http, "auth.password_changed", "ok")`，端点照样 200、会话照常吊销、初始口令文件照常删除，`auth_login_forces_password_change` 全程绿而这条问责证据静默消失。用真实 operator 账号（`SignInAsAsync`，actor 才是真实账号 id）再改一次口令后查`?action=auth.password_changed`（显式宽窗 from=2000&to=2100），最新一条 actor 是改密者、result=ok；删那行 → `got 0`，actor 写成 `anonymous` → `expected <"passworduser">, got <"anonymous">`，两向各 FAIL。恢复后 3.8s PASS；**重置口令（不带新口令）生成一次性临时口令并作废旧会话**（`contract/reset_password_without_password_generates_and_revokes`：northbound-api.md :92 把 `POST /api/v1/users/{id}/reset-password` 描述为「重置为一次性临时口令」、:110 写「新建**或重置**口令时 `temporaryPassword` 只返回这一次，账号同时被标记为必须改密，该用户的所有旧会话立即作废」，但此前只有「新建」半边有断言，重置那半边既有用例都带显式口令。建一个带有效会话的账号，管理员用 `{}` 重置，三条断言各绑一条独立分支：① 响应 `temporaryPassword` 非空、② 旧会话 `/auth/me` 变 401、③ 临时口令登得进去且 `mustChangePassword=true`；置空 → 第一条 FAIL、删 `RevokeUser` → `expected <Unauthorized>, got <OK>`、`mustChange:false` → `expected <True>, got <False>`，三条分别扰动、恢复后约 4.3s PASS）；**改角色立即吊销旧会话**（`contract/role_change_revokes_existing_sessions`：northbound-api.md :110-112 写「`PUT` 停用账号或改角色同样会撤销其会话」——停用靠 `Resolve` 见到 `!Enabled` 吊销，但改角色是独立分支：`Resolve` 每次请求按 `user.Role` 重算权限，改角色**不**靠它吊销，只有 `PUT` 里 `user.Role != before.Role` 才删旧 token；建一个带有效会话的账号、管理员只改角色后旧 token `/auth/me` 变 401，删掉该分支 → `expected <Unauthorized>, got <OK>`，恢复后约 3.9s PASS）；**列表分页 `limit` 的上限与缺省值**（`contract/list_limit_is_capped_and_defaults`：northbound-api.md :493 写「列表查询支持 `limit`（1..1000，默认 100）」，这是防一次拉爆整表的护栏；此前只传过 `limit=1/2/100` 验证「截断生效」，从没探过上限/缺省/落回。造 1001 个点位（设备停用以免采集），三条断言各绑一处不同代码：`limit=99999` 夹到 1000 且 `total=1001`（删 `Math.Min` → `expected <1000>, got <1001>`）、不传取 100（把缺省改 7 → `expected <100>, got <7>`）、`limit=0` 落回 100（`limit <= 0` 改 `limit < 0` → `expected <100>, got <0>`），分别扰动、恢复后约 2.2s PASS）；**写请求体三道客户端错误护栏**（`contract/write_body_guards_are_client_errors`：§写入 只点名 `request.invalid_json`，同一个 `ReadWriteBodyAsync` 还有三处「客户端送错东西 = 400、网关不背锅」的判据，此前 doc 不提、用例不测。① 空请求体 → `request.empty_body`（去守卫 → code 退化成 `request.invalid_json`）；② 单点 `value` 为 JSON `null` → `request.invalid_value`（去 null 守卫 → `expected <BadRequest>, got <InternalServerError>`，即客户端错冒成 500 网关故障）；③ 一次批量 > 100 条 → `request.too_many_writes`（资源护栏，上限放宽到 1000 → `expected <BadRequest>, got <OK>`）。三处不同分支分别扰动、恢复后约 1.9s PASS）；**模板实例化设备 id 撞车拒成 `template.invalid_instance`**（`contract/template_rejects_device_id_collisions`：northbound-api.md :727 写「apply:true 时实例化出的设备 id 与现有设备冲突会被拒（422），不会静默覆盖」。既有用例只校验了 422 状态码，而 422 同样匹配泛化的 `config.invalid`——撞车护栏若被删、候选配置落到 `ModelValidator` 的「duplicate device id」分支，返回的仍是 422，状态码断言照常通过，但错误退化成配置校验的泛泛重复。把 code + path 都钉死：① 同一次请求两实例渲染出同一 id（`apply:false` 预览也拒）→ 422 `template.invalid_instance` + `device.id`（删重复检测块 → `expected <UnprocessableEntity>, got <OK>`）；② `apply:true` 撞现有设备 v1 → 同 code + path（删撞现有设备块 → `expected <"template.invalid_instance">, got <"config.invalid">`）。两条不同分支分别扰动、各自独立 FAIL，恢复后约 2.1s PASS）；**登录缺字段报 400 而非 401**（`contract/auth_login_missing_credentials_is_a_client_error`：northbound-api.md :181 只列了 401 `auth.invalid_credentials`，但 `AuthService.Login` 还有一条兄弟判据——用户名或口令为空 → 400 `auth.missing_credentials`，此前文档不提、零断言。缺字段是请求不成立，在 `CheckPassword` 之前挡住、不记失败登录、不占锁定计数；护栏若被删，空字段落到 `CheckPassword` → 401，一次「忘了填用户名」的手滑被当成一次撞库失败。缺用户名、缺口令各一条：共用同一 `||` 分支但分别只校验一个字段的收窄会各让一条 FAIL（只查用户名 → 空口令 `expected <BadRequest>, got <Unauthorized>`，只查口令则相反），分别扰动、恢复后约 1.8s PASS）；**顶层健康状态「故障优先」**（`contract/health_faulted_outranks_degraded`：northbound-api.md :256-259 明写「资源告急不会把已经 faulted 的设备状态掩盖成 degraded——故障优先」，`Scheduler.Health` 里就是一行 `status = faulted > 0 ? "faulted" : degraded > 0 ? "degraded" : "ok"`。既有健康用例只测过「纯资源告急 → degraded」（`contract/resource_pressure_degrades_health`，无 faulted 设备参与）与「健康 → ok」，分桶用例只看 devices 四个桶、从没看顶层 status——把三元对调，一台彻底挂掉的设备会被报成「只是降级」，告警级别差一档。关键坑：顶层 `degraded`/`faulted` 数的是 `DeviceViews()` 里的设备运行态（`Degraded`/`Connecting` 与 `Faulted`），与 `$resources` 独立，单靠资源告急进不了这两个计数（对调三元不改变结果）。本用例照健康分桶布局造两台**真实**设备——`fault=bad`+`failureThreshold=1000` 稳定停在 degraded、`fault=bad`+`failureThreshold=1`（`RecoverInterval` 取 30s 让它停在故障态）首次失败即 faulted；轮询到 health 里 faulted 计数 >= 1，同一采样里断言 degraded 也 >= 1（排除「只有 faulted」的平凡情形）且顶层 status=faulted。把三元对调（degraded 优先）→ 该采样 status 变 degraded，`expected <"faulted">, got <"degraded">`，恢复后 PASS）；**配置迁移的 `northbound.mqtt.broker` → `host`/`port`**（`config/migrates_mqtt_broker_to_host_and_port`：configuration.md §旧配置迁移 的映射表明列 `northbound.mqtt.broker`（`tcp://host:port`）→ `host`+`port`，`ConfigMigrations.SplitBroker` 去 scheme、拆端口、再由迁移块删旧键；但 `config/migrates_v0_legacy_shapes` 覆盖其余六条映射、唯独没带 mqtt.broker，追溯表 :1365 却把这条也写成「逐项断言」，三处此前零断言。迁移一份 `broker: "tcp://mqtt.example.com:8883"` 的 v0 配置，三条断言各绑一处操作——host 是裸主机名（删去 scheme → `expected <"mqtt.example.com">, got <"tcp:">`）、port 是非默认的 8883（写死成默认 1883 → `expected <8883>, got <1883>`，host 仍正确故端口断言独立）、旧 broker 键被删（删 `mqtt.Remove("broker")` → 旧键残留），三处分别扰动、各自独立 FAIL，恢复后 PASS） |
| `sse/*` | 3 | **扇出队列的背压语义**（直接驱动真实 `SseHub`，不经 Kestrel：触发「队列满」要上千条事件，走真实采样得等上百秒，而断言的正是 hub 自身的入队语义）：`queue_drops_oldest_when_full` 钉住**每条连接有界（容量 1000）且满了丢最旧**——预热一条排掉首样本附带的质量事件后灌 1500 条，断言读完正好 1000 条、第一条 seq 是 502（最旧的被丢）、最后一条是 1501（最新的一定留下）；改成无界则 FAIL `expected <1000>, got <1500>`（内存随采集线性增长→OOM），只去掉 `FullMode.DropOldest`（退回默认 Wait，`TryWrite` 失败）则 FAIL `expected <502>, got <2>`——客户端恢复读取后拿到的是**陈旧**数据却以为是当前状态；`publish_never_blocks_on_a_slow_subscriber` 钉住**一个不读的订阅者不会拖住发布端、也不会无限占内存**：灌 5000 条后队列仍只剩 1000 且末条是最新的；改成无界 FAIL `expected <1000>, got <5000>`，只去掉 DropOldest FAIL `expected <5000>, got <1000>`（最新样本被丢，慢客户端永远停在 1000）；`finished_subscription_releases_its_slot` 钉住**关闭连接归还名额**（名额就是 50 路并发上限的判据，不归还则反复重连把名额耗光、看板显示满员）；去掉 `_hub.Remove` 后 FAIL `expected <1>, got <2>`。三条都在 0.5 s 内判负/通过，不受负载影响 |
| `secret/*` | 9 | 凭据引用：环境变量 / 密钥文件解析、缺失变量硬失败（不能静默变成空令牌）、明文被拒、空值合法、`enc:v1` 封解与篡改拒绝、未知方案与版本、摘要不泄露明文 |
| `tls/*` | 4 | 证书必填且可读、PFX 口令必须是引用、`insecureSkipVerify` 依赖 `tls.enabled`；证书/CA 不接受凭据引用；**CA 文件内容不是 PEM 时拒绝**（`ImportFromPemFile` 对非 PEM 内容不抛异常、只导入 0 张证书，等于静默退回系统信任库），空文件仍是「显式不配 CA」 |
| `audit/*` | 9 | 审计落盘：按动作/结果/身份查询、重启后序号单调且旧记录可查、按大小轮转与保留只删旧文件、**跨 UTC 日界换新文件**（注入可拨时钟）、**写不进去只降级不抛异常**（目录指向普通文件）、禁用时不写盘、断电半行跳过、按文件名日期跳过无关归档、分页最新在前 |
| `auth/*` | 10 | 本地账号：PBKDF2 加盐且文件无明文、首次启动只建一次 admin、改密清除强制标记并删初始口令文件、会话 12 小时过期、5 次失败/分钟锁定与按 IP 隔离、锁定窗口不受系统校时跳变影响、角色权限矩阵、停用账号立即失效、最后一个管理员不可停用/降级、口令策略 |
| `limits/*` | 6 | 令牌桶限流：突发上限与连续补充、**墙钟跳变不回满配额**、**空闲桶按时间清扫**（按 IP 建桶不能无上限增长）、清扫不误杀活跃桶、空闲窗口不得短于「空桶回满」（否则等于替对方刷新配额）、429 只有一个线上 code |
| `opcua/*` | 19 | 北向服务端：标准 OPC UA 客户端浏览/读/写/订阅（`--opcua`）；服务端能力边界：`FromConfig` 只接受匿名读 + None、拒绝非 None 策略/禁匿名读/坏端点，且协议栈配置只声明一条 None 与一个匿名令牌（2 条纯函数，`OpcUaServerOptionsTests`）；南向客户端：NodeId 解析与拒绝形态、StatusCode→质量表、Variant 标量/数组/形状与范围校验、写入编码（越界拒绝、数组→标量点/标量→数组点/元素个数不符都在**发到线上之前**以 `address_error` 拒绝：`opcua/encode_writes_values` 对数组→标量点断言抛 `DriverException` 且 `Kind=Address`，此前这条反向分支零断言——删掉那道 `value.Array` 判断会退化成 `AsNumber()` 取 0 静默写进去）、时标、端点/策略/PKI 参数推导、端点精确匹配不降级、单次服务的节点批量（12 条纯函数），以及客户端↔内置服务端回环：批量读（坏地址单独失败）、写与回读、越界拒绝、订阅推送、要求 Basic256Sha256 而服务端只有 None 时显式失败、**服务端公布 `MaxNodesPerRead=2` 时一轮 5 点真的拆成 2/2/1 三次 Read**（`client_splits_reads_by_server_operation_limit`：在真正 Read 调用点记账每次携带的节点数并断言 `2,2,1`，因为协议栈服务端只公布上限不拒绝超限请求，「读到值」区分不了拆批与打包；非空验证把 `MaxNodes` 改恒返回默认批量 → `expected <"2,2,1">, got <"5">`，见 `FR-COL-05`）、**配了用户名/口令仍走匿名**（`client_ignores_configured_credentials_and_stays_anonymous`：§3.4 :251 明确写「用户名/口令链路没有接进驱动，配置了也不会试图登录」，此前零断言；用设备标签配一组故意写错的 `username`/`password`，仍能连上只提供 Anonymous 令牌的内置服务端并读到 Good 值——若真去登录，客户端栈会因服务端没有 UserName 档位直接报 `BadIdentityTokenInvalid`；非空验证把 `new UserIdentity()` 改成 `new UserIdentity("operator", <错口令>)` → FAIL `opcua/connect Permission: BadIdentityTokenInvalid: Endpoint does not support the user identity type provided.`，恢复后 5.4 s PASS）（4 条 `--opcua`）；北向服务端本身由 `opcua/anonymous_session_read_write_subscribe` 端到端覆盖（1 条 `--opcua`，见 `FR-NOR-05`；本轮在该用例内**不新增用例**、加了「可写性闸门」断言：配置里加一个 `Writable=false` 的只读点 `ro`，用标准客户端读两点的 `UserAccessLevel`——可写点 `temp` 必须含 `CurrentWrite`、只读点 `ro` 必须不含；这是 OPC UA 写路径真正的闸门（node manager 的 `Write` 只在 `UserAccessLevel & CurrentWrite` 时放行、否则回 `BadNotWritable`），而它由 `point.Writable && AllowAnonymousWrite` 决定，此前零断言：把三元表达式写死成恒「读写」，写只读点会真的被写进去。正反两条各做扰动：`UserAccessLevel` 恒 `CurrentRead|CurrentWrite` → 只读点报 `0x03`、FAIL；恒 `CurrentRead` → 可写点报 `0x01`、FAIL，恢复后 PASS（隔离单跑约 11.8 s、全量 `--opcua` 里约 8.0 s）。本轮再补「地址空间类型定义」断言：设备节点 `TypeDefinition` 必须是网关自定义的 `DeviceType`（`FolderType` 的子类型，不是裸 `FolderType`）、`DeviceType` 本身必须注册在 `ObjectTypes` 下（`HasSubtype` 链，能被客户端按类型反查），点位 `TypeDefinition` 必须逐个是 `BaseDataVariableType`——`§3.3`「设备节点带类型定义，点位是 `BaseDataVariableState`」此前零断言，browse 只看 DisplayName/node id。三条各做扰动：设备改回裸 `FolderType` → FAIL `the device node carries the custom DeviceType ... got <i=61>`；去掉 `DeviceType` 的 `HasSubtype` 注册 → FAIL `the custom DeviceType is registered under ObjectTypes`；点位改成 `BaseObjectType` → FAIL `point ... is a BaseDataVariableState: expected <i=63>, got <i=58>`）。**写计数器的 Prometheus 导出**：两次写之后渲染真实注册表（`runtime.Metrics.RenderPrometheus()`），断言 `uic_opcua_writes_total`=2、`uic_opcua_write_failures_total`=0 两条 gauge 各以自身真值出现在抓取输出里——此前用例只断言了 node manager 内部的 `Writes`/`WriteFailures`，没验证它们经 `RegisterGauges` 的 `() => _opcUa?.NodeManager.Writes ?? 0` 接线导出（看板「有人在写」靠的是导出值）；两条断言各绑独立 gauge 注册分别扰动（writes 硬编码 0 → FAIL `expected <2>, got <0>`；failures 误绑 `Writes` → FAIL `expected <0>, got <2>`），各自独立 FAIL |

## 故障注入矩阵 12 类

前 9 类靠协议级用例覆盖（真实回环、真实 broker、真实伪终端，或虚拟驱动的故障模式）；
后 3 类是环境级故障，各自有一个**真实**注入点，而不是用一个假实现把断言凑出来。

| # | 故障 | 注入方式 | 用例 |
|---|---|---|---|
| 1 | 连接拒绝 | 指向一个刚释放、无人监听的端口（真实 `SocketException`） | `loopback/connection_refused_is_a_comm_error`、`mqtt/refused_connack_keeps_retrying_without_connecting` |
| 2 | 连接中断 | 从站在会话中途主动断链，客户端重建会话 | `s7/reconnect_after_peer_closes`、`mqtt/driver_resubscribes_after_broker_drop` |
| 3 | 读超时 | 从站 accept 但不回包 / 仿真器沉默 | `loopback/probe_times_out`、`loopback/silent_slave_times_out`、`s7/silent_plc_times_out`、`bacnet/silent_device_times_out`、`serial/silent_slave_times_out` |
| 4 | 半包 | 响应分片到达 | `loopback/fragmented_response_is_reassembled` |
| 5 | 错 CRC | 篡改校验和 | `codec/framing_rejects_corruption` |
| 6 | 异常码 | 从站返回 01/02/03/04/06/11 | `codec/exception_codes_map_to_kinds` |
| 7 | 部分响应 | 少于请求的寄存器数 | `codec/decode_rejects_inconsistent_frames` |
| 8 | 慢响应 | 从站延迟应答 | `engine/deadline_is_retried_as_timeout`、`serial/read_returns_near_deadline` |
| 9 | Broker 断线 | 测试内 broker 主动断开 | `mqtt/driver_resubscribes_after_broker_drop` |
| 10 | 磁盘满 | 目标文件软链到 `/dev/full`，内核写时返回 ENOSPC | `outbox/disk_full_keeps_records_pending` |
| 11 | 时钟跳变 | 注入可拨的 `TimeProvider`，墙钟与单调时钟分开推进 | `fault/clock_jump_does_not_fake_a_stall`、`fault/outbox_ttl_ignores_a_clock_jump` |
| 12 | 进程假死 | 驱动卡在一个不响应取消的 `Task` 上，actor 真的不再产出样本 | `fault/collection_stall_is_reported` |

两条与平台相关的跳过写在这里，免得看到 `skip` 时以为用例坏了：
第 10 类需要 `/dev/full`（非 Linux 没有），`fault/outbox_permission_error_is_counted`
需要 POSIX 文件权限（Windows 上跳过）。**跳过不计入通过数**。

## 规范用例 T1–T18 的对应关系

| # | 规范用例 | 本仓库用例 | 备注 |
|---|---|---|---|
| T1 | `Probe` 成功 | `loopback/probe_succeeds` | |
| T2 | `Probe` 超时 | `loopback/probe_times_out` | 断言 `ErrorKind.Timeout` 且 `Temporary=true` |
| T3 | 单点读 | `loopback/read_returns_values_in_order` + `codec/read_limits` | |
| T4 | 批量读 | `loopback/read_returns_values_in_order`、`loopback/planner_windows_round_trip` | 结果数量与顺序都断言 |
| T5 | 空批量读 | `loopback/empty_batch_is_a_no_op` | 读与写都返回空，且不发帧 |
| T6 | 地址越界 | `loopback/read_maps_exception_to_quality`、`engine/address_failure_is_retried` | 越界在编码阶段就被拦，质量码 `address_error`；1c 起上层不再按错误类型分叉，同样按 `retries` 重试并计入 `failureThreshold` |
| T7 | 写入回读 | `loopback/write_then_read_back` | |
| T8 | 写入只读点 | `loopback/write_to_missing_register_is_rejected`、`codec/write_rejects_readonly_and_bit_mismatch` | |
| T9 | 取消上下文 | `loopback/cancellation_returns_promptly` | 断言 500 ms 内返回 |
| T10 | `Close` 幂等 | `loopback/close_is_idempotent` | 连续 3 次 |
| T11 | 并发保护 | `engine/conn_is_never_called_concurrently` | 用会计数的假驱动，读写都不许重叠 |
| T12 | 半包响应 | `loopback/fragmented_response_is_reassembled`、`codec/framing_rejects_corruption` | 响应分三片、带间隔到达 |
| T13 | 异常码映射 | `codec/exception_codes_map_to_kinds` | 01/02/03/04/06/11 全覆盖 |
| T14 | 金报文 | `golden/*`（23 份） | TCP / RTU / ASCII 三种封装 |
| T15 | 半双工并发 | `serial/half_duplex_does_not_cross_responses` | 两台从站共用一条 pty：值不许串，响应未发出前总线上不许出现新请求 |
| T16 | 沉默从站 | `loopback/silent_slave_times_out`、`serial/silent_slave_times_out` | TCP 与串口各一条，都是 300 ms 超时且不挂死 |
| T17 | 串口 deadline | `serial/read_returns_near_deadline` | 返回时间落在 deadline 附近，既不是瞬间返回也不是 N 倍 |
| T18 | 关闭打断读 | `serial/close_interrupts_blocked_read` | 阻塞中的读在关闭后 2 s 内返回 |

T1–T18 只约束驱动本身。重试次数、重试只针对临时性失败、重试耗尽后的降级
这些属于调度层的决定，由 `DeviceActor` 的用例覆盖（见上表 `engine/*`）。

> **探活错误的归一（1c）**：`loopback/probe_times_out` 仍断言链路层的 `ErrorKind.Timeout`，
> 因为它直接驱动传输层。但南向统一走 `DaqSession` 后，`DaqSession.ProbeAsync` 对「沉默从站」
> 的底层超时会折成 `ErrorKind.Connection`——探活在语义上回答的是「连不连得上」，不是
> 「这一次读有没有超时」。`serial/silent_slave_times_out` 因此断言 `Connection` 而非 `Timeout`；
> `serial/rtu_golden_frame_over_pty`、`serial/read_returns_near_deadline`、`serial/close_interrupts_blocked_read`
> 也都**不先 probe**（旧驱动抽象同样不发帧），避免探活的空读污染总线上的金报文。

### 串口用例怎么跑

T15–T18 是串口链路专属：termios、内核 tty 的 deadline、半双工总线上的响应交错。
这些行为不在内存流里 —— 内存流没有 tty 层，也没有真实的 poller，用内存流伪造出来的
「通过」只会掩盖缺陷。所以 `serial/*` 跑在**真实伪终端**上：

```
posix_openpt → grantpt → unlockpt → ptsname
主站：System.IO.Ports 打开 pts 从设备路径
测试端：用同一个 master fd 扮演总线上的一台或多台从站
```

只用 libc 的四个函数，不引第三方包，也不依赖 `socat` 之类的外部进程；
非 Linux 上 `posix_openpt` 不存在，用例报 `skip` 并打印原因。

从站这一端不是「照着期望字节回包」：它跑的是仓库里的 `ModbusSlaveHandler`
（与内置 TCP 从站同一份 PDU 逻辑），所以主站发出的帧必须真的能被解析、CRC 必须对。
`serial/rtu_golden_frame_over_pty` 与 `serial/ascii_golden_frame_over_pty` 还会把
总线上抓到的请求字节与 `testdata/golden/` 里的黄金帧逐字节比对 —— 这样「黄金帧」
和「真实 tty」之间不再是两套互不相干的验证。

## 黄金帧格式

```json
{
  "name": "read_holding_2_regs",
  "request": "0001 0000 0006 01 03 0064 0002",
  "response": "0001 0000 0007 01 03 04 000A 000B",
  "expect": [
    { "point": "p1", "type": "uint16", "num": 10 },
    { "point": "p2", "type": "uint16", "num": 11 }
  ]
}
```

文件记录（FC20/21）用 `fileId` + `recordId` 代替「区名 + 偏移」，加载器据此把 `expect`
建成 file 寻址点位：

```json
{
  "name": "file_record_read_2_regs",
  "fileId": 1,
  "recordId": 0,
  "request": "0001 0000 000A 01 14 07 06 0001 0000 0002",
  "response": "0001 0000 0009 01 14 06 06 04 000A 000B",
  "expect": [
    { "point": "recipe", "type": "uint16", "array": [10, 11] }
  ]
}
```

请求里的 `0002` 是**寄存器数**，响应里的 `04` 是**字节数**——这对字段是 FC20 最容易写错的地方，
所以黄金帧里把它钉死。

| 字段 | 必需 | 说明 |
|---|---|---|
| `name` | 是 | 用例名，也是文件名 |
| `request` / `response` | 是 | 十六进制字节，空格仅为可读性 |
| `expect[]` | 是 | 解码后的期望值 |
| `kind` | 否 | `read`（默认）/ `write` |
| `frame` | 否 | `tcp`（默认）/ `rtu` / `ascii` |
| `area` | 否 | 写入用例的寄存器区 |
| `byteOrder` | 否 | 默认 `abcd` |
| `fileId` / `recordId` | 否 | 文件记录寻址（FC20/21）；给了这两个字段就把 `expect` 里的点位建成 file 寻址 |
| `error` | 否 | 期望抛出的错误分类：`timeout`/`connection`/`protocol`/`address`/`permission`/`unsupported` |
| `expect[].offset` | 否 | 绝对地址偏移；缺省按前一个点位的宽度顺延 |
| `expect[].length` | 否 | `string`/`bytes` 的寄存器数 |
| `expect[].array` | 否 | 数组期望值；写了它就是数组点位，寄存器数按 `元素数 × 类型宽度` 推导 |
| `expect[].quality` | 否 | 期望质量码，默认 `good` |

`request` 与 `response` 是**整帧**：TCP 含 MBAP 头，RTU 含 CRC，ASCII 含 `:` 前缀与 `\r\n` 后缀。
测试会做三件事：编码出请求字节并与 `request` 逐字节比较、解码 `response` 并与 `expect` 比较、
再验证解码结果的类型与质量码。

### 现有 23 份

| 文件 | 覆盖 |
|---|---|
| `read_holding_2_regs` | 基础读，两寄存器 |
| `read_holding_with_gap` | 点位间有空隙（100 与 102），窗口不能跨空隙 |
| `read_input_int16_negative` | 输入寄存器 + 有符号负数（`0xFFFE` = -2） |
| `read_coils_10` | 线圈按位打包（`05 02` 一个字节装 8 位） |
| `read_discrete_inputs_3` | 离散输入，起始地址非 0 |
| `read_holding_float32_abcd` | 32 位大端 |
| `read_holding_float32_cdab` | 32 位字交换（现场最常见的非标准排布） |
| `read_holding_float32_array` | 2 元素 `float32` 数组，4 个寄存器 |
| `read_holding_float32_array_cdab` | 同一数组按 `cdab`：**逐元素**字交换，元素顺序不变 |
| `read_holding_uint16_array` | 3 元素 `uint16` 数组 |
| `read_holding_uint32` | 32 位无符号整数 |
| `read_exception_illegal_address` | 异常响应 `0x83 0x02` → `address_error` |
| `write_single_register` | FC06 |
| `write_single_coil_on` | FC05，`0xFF00` |
| `write_multiple_regs_float32` | FC16，写两个寄存器 |
| `write_multiple_regs_uint16_array` | FC16，一次写 3 个元素的 `uint16` 数组 |
| `write_exception_illegal_value` | 写异常 `0x86 0x03` → `protocol` |
| `rtu_read_holding_2_regs` | RTU 封装 + CRC |
| `ascii_read_holding_2_regs` | ASCII 封装 + LRC |
| `file_record_read_2_regs` | FC20 读文件记录：请求里的「记录长度」是寄存器数，响应里的「数据长度」是字节数 |
| `file_record_write_2_regs` | FC21 写文件记录：响应整段回显请求（含数据），逐字节比对 |
| `rtu_file_record_read_2_regs` | FC20 走 RTU：分帧按响应里的字节数推长度，不落「固定 6 字节」 |
| `ascii_file_record_read_2_regs` | FC20 走 ASCII：LRC 覆盖整个 PDU |

## 契约测试怎么起服务

`contract/*` 在进程内起一个真实的 Kestrel（不是 `TestServer`）：

```
WebApplication.CreateBuilder → UseUrls("http://127.0.0.1:0")
  → app.UseNorthbound(runtime.CreateNorthboundContext()) → StartAsync
  → 地址从 IServer + IServerAddressesFeature 取
```

这样走的是真实的中间件顺序、真实的 HTTP 解析、真实的错误信封 ——
用 `TestServer` 或直接调 handler 都会漏掉中间件顺序这类问题。

配置里的 `northbound.rest.listen` 填一个合法假值（`127.0.0.1:18080`），
因为校验器不接受 0 号端口，而真实绑定地址由 `UseUrls` 决定。

### 单例池与用例隔离

协议驱动的实例由 `CoreUnify<O,D>.objList` 这个**进程级单例池**按配置值（深比较）复用——
运行时这是正确的（一份配置一条会话、实例常驻）。但测试进程里会起多个 `Host`，
而池键 `VirtualBasics` 只含设备标识、模式、故障、波形参数，**不含点位布局与写入态**：
一个 Host 对 `const` 模式虚拟点写入的值（例如 `temp` = 77.5）会留在池里的实例上，
漏进下一个读同一 `DeviceId` 的 Host，表现为「单独跑通过、全量跑得到 7.75」这类串味。

因此测试运行器在**每条用例开始前**调用 `Snet.Core.extend.DaqPool.ResetAll()`，
清空本进程里所有已登记封闭泛型的实例池，让每条用例拿到全新实例。挂在运行器上而不是某个
`Host` 上，是因为有的用例自建 `GatewayRuntime`（例如 `--opcua` 的会话用例）根本不经 `Host`。
`ResetAll` 是 `internal`，经 `Uic.Snet.Core` 的 `InternalsVisibleTo("Uic.Tests")` 暴露；
生产路径**从不**清池。
这条由扰动验证钉住：把 `ResetAll()` 注释掉、`--filter write_` 按注册顺序跑，
`contract/write_values_are_engineering_units` 立即复现 `expected 4.2, got 7.75`；
`--opcua` 全量跑时 `opcua/anonymous_session_read_write_subscribe` 复现
`expected 55, got 66`（前一条用例写进同一虚拟点的值）。

## MQTT 用例怎么跑

`mqtt/*` 连的是测试进程内的最小 broker（`tests/Uic.Tests/Mqtt/FakeMqttBroker.cs`），
它按 3.1.1 规范独立拆包、拼包，**不复用客户端任何代码** —— 否则「客户端拼错了」
和「测试也照着错」会互相掩护，跑通了也说明不了什么。覆盖：

- CONNECT：协议名与级别 4、clean session、遗嘱（主题/载荷/QoS/retain）、用户名口令；
- PUBLISH：QoS1 必须等到 PUBACK（broker 故意延迟 150 ms，断言发布确实被阻塞）、
  QoS0 不带 packet id、retain 跟随配置；
- 主题与载荷：`{site}/{device}/{point}` 渲染与斜杠清洗、`schemaVersion` 注入、
  载荷原样透传；
- 重连：broker 主动断链后客户端自行重连，并补发 `$birth` 与全部已知 `$state`；
- 心跳：空闲连接在 keepalive 的一半内发 PINGREQ（不发就会被 broker 按 1.5×keepalive 踢掉）；
- 订阅：SUBSCRIBE 带 packet id 与 QoS，SUBACK 被消费；入站 QoS1 要回 PUBACK
  （漏了这条 broker 会一直重投同一条命令）；
- 反例：CONNACK 非 0 时不报「已连接」但继续重试；入站 PUBLISH 不会被当成 PUBACK。

南向驱动（`MqttClientDriver`）的 9 条用例跑在这个 broker 上（另有 5 条主题匹配 / 载荷解析 /
配置解析是纯函数）：先 `ProbeAsync` 确认订阅被接受，再用 `PublishToClientAsync` 往客户端推报文，
断言 `ReadAsync` 从缓存里读到的值、质量与过期行为。它证明的是「订阅登记 → 收到 → 解析 → 缓存」这条链路，
不代替真实 Broker 的 ACL/保留消息语义。

命令通道（`MqttCommandSink`）另有 12 条端到端用例，用 stub `IGatewayControl` 计数
来证明「执行了/没执行」而不是只看结果 JSON：

| 用例 | 断言 |
|---|---|
| `command_executes_and_publishes_result` | 请求参数透传、结果回到约定主题、`schemaVersion`/`replayed` 正确 |
| `command_unknown_action_returns_error` | `request.unknown_action`，错误信息包含被拒动作 |
| `command_duplicate_id_executes_once` | 同一 id 两次只调用一次控制面，第二次 `replayed:true` |
| `command_privileged_action_is_forbidden` | `config.rollback` 返回 `command.forbidden`，控制面零调用 |
| `command_missing_id_is_rejected` | 无 id 返回 `request.invalid`，一次也不执行 |
| `command_resubscribes_after_reconnect` | broker 断链后重新订阅，命令在新会话上仍可执行 |
| `command_outbox_flush_forwards_sink` | `outbox.flush` 的 `sink` 参数透传到控制面，而不是被静默忽略 |
| `command_diag_bundle_is_whitelisted` | `diag.bundle` 在白名单内，且返回落盘路径 |
| `command_dedup_ignores_clock_jump` | 去重窗口按单调时钟：拨墙钟后同一个 id 重投仍判为 `replayed:true`，不重复执行 |
| `command_destructive_drop_is_forbidden` | `outbox.drop` 即使带 `confirm:true` 仍返回 `ok:false` + `command.forbidden`（不是 `confirm_required` 或别的码） |
| `command_log_level_is_whitelisted` | 放行的五个动作里 `log.level` 此前端到端零断言：level 参数逐字透传到控制面、且它在匿名通道上仍被放行（不是被误加提权守卫挡成 `command.forbidden`） |
| `command_selftest_reports_the_result` | `device.selftest` 此前只当去重用例的 filler：`SelfTestAsync` 返回 true → `ok:true`/detail `passed`、false → `ok:false`/detail `failed`；失败必须如实回 false，不能凭空写成成功把值班的人骗过去 |

这套用例抓到过三个真实缺陷，都属于「代码评审看不出来、上线才出问题」的类型：
`ReadPacketAsync` 把剩余长度字节当成报文头（所有应答都被丢弃）、
`PublishAsync` 在写完才登记等待者（PUBACK 抢跑即丢）、
读循环在 `OnConnected` 之后才启动（`$birth`/`$state` 每次重连都要等满 3 s 超时）。
另外补上了原先根本没实现的心跳：CONNECT 声明了 keepalive 却从不发 PINGREQ。

### 与真实 broker 的互操作

测试内 broker 证明「客户端拼的字节自洽」，但证明不了「别的实现也认」。`scripts/mqtt-interop.sh`
起一个官方 mosquitto 容器跑真链路，覆盖四件事：

1. 上线：`$birth` 与设备 `$state` 被 retained，点位值按 QoS1 持续发布；
   新起的订阅者一条命令就能拿到 retained 状态；
2. 重连：`docker rm -f` broker 再用同一端口起回来（retained 随进程消失），
   客户端在 `reconnectDelayMs` 后自己回去并补发 `$birth`/`$state`，数据继续流动；
3. 命令：用 `mosquitto_pub` 往 `$command` 发 `driver.restart`，结果回到
   `$command/result`；同一个 id 重投只重放结果（`replayed:true`）；
   `config.rollback` 被拒绝（`command.forbidden`）；
4. 遗嘱：`kill -9` 网关，broker 检测到没有 DISCONNECT，代发 retained 的 `$death`。

脚本需要 docker（镜像不存在时自动拉取 `eclipse-mosquitto:2`），不在 `tests/Uic.Tests`
里跑是因为它依赖外部容器，而那个运行器要保证离网可跑。`--keep` 保留配置、日志与抓包。

## OPC UA 验收

`--opcua` 会：

1. 取一个空闲端口起网关（含 OPC UA 服务端，自签证书建在临时目录）；
2. 用标准客户端（`OPCFoundation.NetStandard.Opc.Ua.Client`）匿名连接；
3. 浏览 `Objects/UIC/{site}/{device}`，断言命名空间索引为 2、节点 NodeId 为 `site.device`；
4. 读点位并校验值，写入 77.5 后回读；
5. 建订阅、等一次 DataChange 通知。

用第三方栈而不是自己拼二进制，是为了证明「真的兼容 OPC UA」而不是「看起来像」。
握手（Hello/Ack、OpenSecureChannel、CreateSession、CreateSubscription）一步都不能省。

## WASM 控制台验收

`scripts/wasm-smoke.sh` 分两层：

1. **静态层**（curl）：`/` 返回启动页、引导脚本可下载、`/api/v1/health` 同源可用、
   深链接回退到 `index.html`、缺失的框架资源返回 404（不能被 SPA 回退吞成 HTML）；
2. **运行层**（Playwright）：真开页面，用首次启动生成的初始口令登录，走完「强制改密」，
   等设备列表从 REST 渲染出来；再在设备页点「新建设备」，填一张表（新建通道 + 一台设备 +
   首个点位）并提交，等页面报「已创建设备」且列表里出现它；同时断言没有未捕获异常、
   失败请求、4xx/5xx，启动遮罩在挂载后移除，顶栏显示当前账号。

第二项是「读得到」与「写得进」的分界：它真的跨过登录 → 会话 Token → 强制改密 →
`config/validate` → `config/apply` → 配置版本 → 设备启动 → 列表刷新，是整条首开流程里
唯一无法用 curl 代替的部分。初始口令由脚本从 `data/security/initial-admin-password.txt`
读出，只通过环境变量传给 Playwright，不打印。新建的设备指向 `127.0.0.1:502`
（本机没有从站），所以它会停在 `faulted`；验收的是提交链路，不是连通性。

运行层是重点：裁剪后的 WASM 最容易坏在运行时（源生成序列化漏类型、启动脚本与
`index.html` 的结构约定、同源地址解析写死端口），这些 curl 全看不出来。本机实测
首次启动（含登录与强制改密）Chromium 约 12 s、Firefox 约 38 s。

浏览器用 `--browser` 换（默认 `chromium`，也可 `firefox`；装了 webkit 同理）。
Uno WASM 的坑有一半是引擎相关的——同一份产物在 Gecko 上可能因为启动脚本或渲染层
差异而失败，只验一个引擎等于只验一种命：

```bash
scripts/wasm-smoke.sh --browser firefox
```

没装 playwright（或没装对应浏览器）时运行层报 `skip`，静态层仍会执行并给出结论；
`--no-browser` 可以显式只跑静态层，`--web <dir>` 复用已有发布目录，
`--keep` 保留发布产物、日志与截图。

## TLS 外部验收

自包含用例里的 HTTPS 是进程内 Kestrel + 钉死证书的客户端，证明不了「真实的
`curl` 也认」。`scripts/tls-smoke.sh` 换成真进程与真工具：

1. `openssl` 现生成自签证书（`CA:TRUE` + SAN），导出 PFX，口令只放环境变量；
2. `uic check` 只看配置就报出 `rest(https://...)`、`mqtts(...)` 与口令来源；
3. 真宿主起 HTTPS：`curl --cacert` 通过校验、错误 CA 被拒、同端口明文 HTTP 连不上、
   `openssl s_client` 看到 `CN=localhost`；
4. 失败路径逐个确认退出码 2 且端口没被占用：证书路径为空、文件不存在、
   PFX 口令不对；明文口令在 `uic check` 阶段就被拒；
5. 全流程不联网、不依赖 docker，装了 `openssl` + `curl` 就能跑。

```bash
scripts/tls-smoke.sh          # 跑一遍并清理
scripts/tls-smoke.sh --keep   # 保留证书与 host.log 便于排查
```

MQTT 的 TLS 客户端只有进程内用例（`mqtt/tls_publishes_over_custom_ca`、
`mqtt/tls_rejects_untrusted_broker`），与真实 Broker 的 TLS 互操作仍未覆盖，
接入现场时用目标 Broker 的 CA 再验一次（见「已知未覆盖」）。

## 历史查询性能基准

`scripts/history-bench.sh` 生成指定行数的 journal 并对四类查询各取 3 次最快值：

```bash
scripts/history-bench.sh                 # 100 万行 / 约 152 MB
scripts/history-bench.sh --lines 200000  # 换数据量
```

默认输出形如（本机 16 核 / 14 GB，Release）：

```
  全范围 + 5m 降采样            返回   66800 条  最快  1267 ms
  单设备 + 1m 降采样            返回    6668 条  最快   447 ms
  最近 30 分钟 + 1m 降采样      返回    6200 条  最快   333 ms
  全范围不降采样                返回 1000000 条  最快  7625 ms
```

这是耗时验收而不是单元测试：数字依赖机器与磁盘，放进自包含运行器会让
「通过/失败」随硬件漂移。同一台机器上不同轮次也会有一两成波动，看数量级即可。
PRD 的目标是「100 万点降采样后 < 2 s」，第一行就是它。

## 容量与写延迟基准

`scripts/capacity-bench.sh` 起一个真的宿主进程，按 PRD 的容量档生成配置
（默认 200 台设备 × 50 点 = 10,000 点，周期 1s），等全部点位转 `good` 后取
15 s 稳态窗口，再在持续读负载下按 5 次/秒发 100 次单点写：

```bash
scripts/capacity-bench.sh                  # 200 设备 × 50 点 / 1s
scripts/capacity-bench.sh --devices 50 --points 20   # 小规模先看一眼
scripts/capacity-bench.sh --confirm        # 写后回读（设备改用常量波形）
scripts/capacity-bench.sh --keep           # 保留配置、数据目录与 host.log
```

默认输出形如（本机 16 核 / 14 GB，Debug 宿主，另有两个开发容器在跑）：

```
  全部点位转 good 用时 1.5 s（200 台设备，10000 个点位）

  读请求               203.3 /s（200 台设备，每台每周期一个合并窗口：约    10163 点/秒）
  点位                 10000 / 10000 good（bad 0）
  设备                   200 / 200 collecting（faulted 0）
  CPU                    114 %（单核 = 100 %，15 s 窗口平均）
  RSS                  260.6 MB（工作集，含运行时）
  健康                    ok

  写命令  100 次（5 次/秒，confirm=false，只测写入路径；预热 3 次不计入）
    P50     2.1 ms   P95     5.8 ms   P99    12.1 ms   最大    18.3 ms
```

`--confirm`（写后回读）在同一负载下是 P50 2.0 ms / P95 2.4 ms / P99 3.2 ms：
回读由驱动当场给出结论，不需要等下一轮采集。它要求「写进去的值下一轮读还在」，
而虚拟设备默认是正弦波形、每轮重新生成读数，所以这个模式会把设备切成常量波形——
此时值不再变化，缓存与扇出的成本随之下降，两种模式的数字不要混着比较。

两个说明：

- **写速率是 5 次/秒**，不是压到极限：REST 的写配额是每 IP 10 次/秒（`RateLimiter`），
  再快会拿到 429。那是限流而不是延迟，混在一起会让 P95 失去意义；脚本遇到 429
  会单独计数并在结果里提示。
- **预热 3 次不计入**：第一次写会撞上 JIT 与首次连接的冷路径（本机量到约 70 ms），
  算进 P95 只会掩盖稳态表现。

还有一点要说清楚：这套数字只覆盖**引擎与 REST 的成本**。虚拟设备没有链路 I/O，
journal、outbox、MQTT 都按默认关闭——它们各自的成本由 `history-bench.sh` 与
`mqtt-interop.sh` 分别衡量。现场接入前应当用真实链路、打开实际会用的 sink 再跑一遍。

与历史基准一样，这是耗时验收而不是用例：真的起 200 台设备跑十几秒，数字随机器漂，
通过/失败由人对着 PRD 判断。PRD 的两条目标是「200 设备 / 10,000 点」与
「写命令 P95 ≤ 300 ms（读满载下）」，上面的输出就是这两条的现场证据。

## 已知缺口

| 缺口 | 影响 | 建议 |
|---|---|---|
| MQTT 只与 mosquitto 互操作过 | 用户认证、ACL 与其它 broker 的差异未覆盖（TLS 只有自签证书的进程内用例，没有与真实 Broker 的 TLS 互操作）；命令通道同样依赖 Broker 侧隔离 | 接入现场时用目标 broker 重跑 `scripts/mqtt-interop.sh`，用现场 CA 再跑一次 TLS 连接，并验命令主题的 ACL |
| MQTT 南向只与测试内 broker 对过 | 订阅被 ACL 拒绝、保留消息、Broker 重启后的 `$SYS` 主题等真实差异没有端到端；驱动不实现持久会话，Broker 停机期间的消息会丢 | 现场接入前用目标 Broker 的 ACL 验证一次 `ProbeAsync`（被拒应报 `permission`），并用真实发布方确认断线窗口内可接受丢数 |
| MQTT 命令去重只在进程内 | 幂等窗口 5 分钟、重启即清空；命令本身已落审计，但幂等状态不跨重启 | 需要跨重启幂等时用 REST 的 `X-Idempotency-Key`，或把幂等台账落到外部存储 |
| WASM 控制台只验过 Chromium 与 Firefox | Safari / WebKit、移动端与真实触屏未覆盖；冒烟脚本已覆盖「登录 → 强制改密 → 首屏 → 新建设备」，但只验证 admin 一个角色 | 上线前在目标浏览器各跑一次同一套检查：`scripts/wasm-smoke.sh --browser <name>`（装了 webkit 后可直接跑） |
| 真实硬件 | 全部用例都跑在内置从站 / 虚拟设备 / 伪终端上 | 现场接入时先用 `uic check` 与 `/api/v1/commands` 的 `device.selftest` |
| S7 只在 S7-1200/1500 的通用语义上验过 | 符号寻址（0xB2）、S7Plus、TPDU 分片、多连接并发都明确不支持（配置或运行期直接报错，不静默降级）；S7-300/400 的机架/槽位换算与老型号的 PUT/GET 差异没有实机对照 | 现场先用 `uic sim` 的内置从站验通链路，再用真实 CPU 跑一次 `device.selftest`；机架/槽位按型号手册填 `labels.rack` / `labels.slot` |
| Fetch/Write 只在自研从站上验过 | 全部用例跑在 `Uic.Sim.S7/FetchWriteSlave.cs` 上；真实 CP343-1/CP443-1 的「M/I/Q 写越界直接断链」这条官方例外、以及不同 CP 固件对 free 字节（偏移 11–15）的处理没有实机对照；T/C 的 ORG ID 未在官方 16 字节头文档中定义，明确拒绝 | 现场先用内置从站验通链路，再用真实 CP 跑一次 `device.selftest`；若某型号 CP 对 free 字节有要求，按抓包补校验（当前**不校验**，与手册「free」一致） |
| 模板只支持 string/int/bool 三种参数 | 「按站点切换整段点位」这类复杂参数化做不到 | 这是刻意的：更强的模板等于一门配置语言，先把三种类型用透 |
| CSV 导入一次只写一台设备 | 上千台设备的批量开通需要逐台调用 | 调用方循环；若需要「一个 CSV 覆盖多设备」，在文件里加 `device` 列再扩展 `PointCsv` |
| CSV 导入无法表达 file/symbol/object 寻址 | 配方、符号、对象类点位的批量开通要走 JSON 配置而非 CSV | 这是刻意的：CSV 的列只覆盖寄存器寻址，新增一套列语义等于一门配置语言。已在 `csv/rejects_non_register_addressing` 与 `docs/configuration.md` 明确：带 fileId/recordId/path/objectType 列的 CSV 会被拒绝并提示改用 JSON 配置 |

串口用例虽然跑在伪终端上，走的是与真串口完全相同的内核 tty 路径（termios、
行规程、poller），所以 T15–T18 在 pty 上通过是有意义的；但它仍然不是
「某型号 USB 转 485 适配器」的验收——那一步只能在现场做。

这些缺口是**明确留白**而不是遗漏：每一条都写清了「为什么现在不做」与「上线前怎么补」。
