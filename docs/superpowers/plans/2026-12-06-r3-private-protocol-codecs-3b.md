# R3 子轮 3b 实现计划：信捷 InternalNet + 汇川 EasyNet（B 档逆向 TCP）

状态：待实现
ADR：`docs/04-decisions/0009-r3-private-protocol-codecs.md` §3.3 / §3.4
上游：R3-3a（A 档汇川 Computer Link + 丰炜 Vigor）已交付推送（`50c530e`）。

## 0. 本档定位与诚实底线（不可退让）

B 档 = **逆向实现、未经真机验证**。两个协议的帧格式都来自单一二手来源
（信捷：采集框架 VIP 文档 + 官方手册帧级描述；EasyNet：单一逆向博客 + HSL 类名，
该来源自述抓包两日、代码自带 bug、HSL 闭源无字节）。**没有任何一条金帧能对照
厂商一手手册逐字节复算**——这与 A 档（汇川/丰炜有一手手册）本质不同。

因此本轮的纪律：

1. **codec 必须自洽**：Build/Parse 互逆、FrameLen 定界正确、校验和（MBAP 长度 /
   CRC16-Modbus / len 域）算对，并有金帧（自洽构造）+ 回环 + 变异体守护。
2. **全程标注「逆向、未经真机验证」**：包注释、`Meta.Description`、测试名与
   注释、README/CHANGELOG/ADR 都显式写明。`✅` 一律不加——本档**不标 `✅`**，
   在 README 品牌表里与 A 档并列但明确「逆向、未经真机验证」。
3. **回环仅证 codec 契约自洽**（sim 镜像 codec），**不证明与真机一致**。测试名与
   注释显式写「逆向、未经真机验证」。
4. DataCode 完整 27 项表（信捷）拿不到——用一小张「已知名 + 未知留空」的表，
   未知名一律拒绝、不猜。

## 1. 信捷 InternalNet（TCP 502）

### 1.1 帧（逆向假设，落到代码注释）

```
MBAP(7) | PDU
MBAP = 事务id(2) 协议id(2,=0) 长度(2,含站号+PDU) 站号(1)
PDU  = 功能码(1) 数据...
```

- 私有功能码：`0x1E` 位读 / `0x1F` 位写 / `0x20` 字读 / `0x21` 字写。
- **地址域 3 字节**（比标准 Modbus 2 字节大），字节序按 CDAB 惯例假设低字节在前。
- **DataCode 1 字节**直达软元件区（取代 Modbus 功能码隐含区）。
- 逆向假设：PDU 布局 = `功能码(1) DataCode(1) 地址(3) 数量(2)`；应答字读 =
  `功能码(1) 字节数(1) 数据...`；位读应答位按 8 位/字节打包。地址 3 字节低字节在前。
- 站号默认 1（MBAP 站号）、端口 502。

### 1.2 DataCode 表（已知名，逆向；完整 27 项未公开）

- 字（示例，未核对全表）：D=0x00?（**留占位注释：未确认**）、M、C、T…
- **诚实做法**：本 codec 只实现「DataCode 透传 + 读写分派」，DataCode 表由
  driver 的 `address.area` 经一张**可配置映射**给出；映射表只收已确认项，
  未知项返回 `ErrUnsupported`。**不在 codec 里硬编未核实的字节值**。

> 修正 ADR §3.3「DataCode 完整 27 项表为 VIP 未公开」——既然拿不到，就不假装
> 有；codec 把 DataCode 当不透明字节，区映射放 driver 层、只收已确认项。

### 1.3 交付物

- `internal/codec/xinternalnet/`：BuildReadWords/ParseReadWords/BuildWriteWords/
  ParseRequest/FrameLen（按 MBAP 长度域定界）/CRC 无（MBAP 无 CRC，靠 TCP）。
- `internal/driver/xinternalnet/`：Meta（master、tcp、register、Read/Write/
  MultiRead/BitAccess）、conn 事务（MBAP 事务 id 自增、Drain、按 MBAP 长度读全帧）、
  错误分类。
- `internal/sim/xinternalnet/`：镜像 codec 的从站 + 回环。
- `cmd/uic/xinternalnetread` CLI。
- 测试：金帧（自洽）+ 回环 + 变异体，全部标「逆向」。

## 2. 汇川 EasyNet（TCP）

### 2.1 帧（逆向假设，落到代码注释）

```
0xAA 0xBB len(2 小端) fc data CRC16-Modbus(低字节在前)
```

- `fc`：`0x01` 读 / `0x02` 写单 / `0x03` 批写。
- `len` = 功能 + 数据域长度（示例 `06 00` = 6）。**逆向假设**：len 含 fc 字节
  （= 1 + 数据域）；CRC 覆盖 `fc..data`（不含帧头、不含 len、不含 CRC）。
- 读示例：`AA BB 06 00 01 00 00 0A 00 XX XX`（读 fc=01，地址 `00 00 0A`，数量 `00`）。
- 逆向假设：读 PDU = `fc(1) 地址(3) 数量(2)`；写单 PDU = `fc(1) 地址(3) 值(2)`；
  批写 PDU = `fc(1) 地址(3) 数量(2) 数据...`。地址字节序按博客示例假设低字节在前。

### 2.2 交付物

- `internal/codec/ineasy/`：BuildRead/ParseRead/BuildWriteSingle/BuildWriteMulti/
  ParseRequest/FrameLen（按 len 域定界，读全帧后校验 CRC）。
- `internal/driver/ineasy/`：Meta、conn 事务。
- `internal/sim/ineasy/`：镜像 codec 从站 + 回环。
- `cmd/uic/ineasyread` CLI。
- 测试：金帧（自洽）+ 回环 + 变异体，全部标「逆向」。

## 3. 收尾仪式（每子轮独立可交付）

build/vet/gofmt → 受影响包 `-race` → windows/amd64 + linux/arm64 交叉编译 →
`make check`（既有 flaky `TestClusterLoopContainsConsensusPanic` 与本轮无关）→
全量非 race 测试 → 提交 → fetch/rebase/push → 验 HEAD==origin/main、工作区干净。

## 4. 验证状态记录（诚实）

- InternalNet：MBAP 外壳 + 私有功能码 + 3 字节地址 + DataCode 布局**逆向、未经真机
  验证**；回环仅证自洽。
- EasyNet：帧头/len/fc/CRC 布局**逆向、未经真机验证**（单一弱来源）；回环仅证自洽。
- 两者在 README 品牌表**不标 `✅`**，标「⚠️ 逆向、未经真机验证」。
