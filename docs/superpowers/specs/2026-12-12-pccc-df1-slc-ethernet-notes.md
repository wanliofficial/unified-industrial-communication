# PCCC / DF1 / SLC Ethernet 实现备注

本文是 `2026-12-12-pccc-df1-slc-ethernet-design.md` 的落地补充，记录实现过程中
核对过的协议细节，以及哪些「待金帧确认」项已闭环、哪些仍是显式假设。维护者
改这两个驱动前应先读本文。

协议来源锚定 **1770-6.5.16（DF1 协议与命令集）**，SLC Ethernet 复用
EtherNet/IP 封装（`codec/enip`）。所有硬事实以该一手规范为准。

---

## 1. BCC 校验

- **BCC = 数据字节 8 位和的二进制补码**（two's complement of the 8-bit sum），
  **不是 XOR**。构建时对「STX 之后、ETX 之前」的数据字节求和取反加一。
- 收端校验等式：`(sum(数据) + BCC) & 0xFF == 0`。
- 半双工帧的 `STN`（站号）计入 BCC；全双工帧的 `STX` 前导 `DLE` 不计入。
- 金帧（1770-6.5.16 示例）已锁定在 `codec/pccc/frame_test.go`：
  - 全双工 `N7:0` 读：BCC = `0xE0`
  - 全双工带数据：BCC = `0xD2`
  - 半双工：BCC = `0xB2`

实现：`codec/pccc.BCCFor`。

## 2. CRC-16（`checksum=crc16` 选项）

- 部分 PLC-5 / 老设备用双字节 CRC-16 代替 BCC。
- **多项式/初值/字节序未经金帧验证**。当前实现取 **CRC-16/IBM：poly `0xA001`，
  初值 `0x0000`，低字节在前**（`frame.go` 的 `crc16`）。
- 这是 spec §11 风险点 2 的显式假设，**不是已核实事实**。现场设备若 CRC 校验
  失败，第一嫌疑就是多项式/初值/字节序，需用该设备的公开抓包核对后改 `crc16()`
  并补一条 `TestCRC16GoldenFrame`。
- 默认校验是 `bcc`；只有显式配置 `checksum=crc16` 才走 CRC 路径。

## 3. SLC Ethernet / ENIP 封装

- 端口 **TCP 44818**，复用 `codec/enip` 的封装原语，不依赖 enip 驱动本体。
- ENIP 封装头 **固定 24 字节**（`enipcodec.HeaderLen`）。
- **长度字段在封装头 offset 2–4**（`uint16` 小端），表示「头之后 body 的字节数」。
  读一整帧 = 先读 24 字节头 → 按 `binary.LittleEndian.Uint16(hdr[2:4])` 读 body。
  这是 `pccctcp.readEnipFrame` 与 `pcccsim.handleTCP` 的共同依据。
- **`CmdSendRRData = 0x006F`**（不是 0x0065）。PCCC 数据区作为 SendRRData 的
  「未连接数据」CPF 条目（`ItemUnconnectedData`）承载，前置一个空地址条目。
- **`ParseSendRRData` 只吃「24 字节封装头之后」的 CPF 负载**，不是含头的整帧。
  这是实现时踩过的坑：把整帧喂进去会得到「no data item」错误。构造侧对称：
  `BuildSendRRData(cip)` 产出 CPF 负载，再 `BuildPacket(cmd, …, payload)` 加头。

## 4. PDU 组装口径

- **DF1（pccc-serial）**：`pcccData = FNC || 操作数`，FNC 在 DF1 数据区首字节。
- **SLC Ethernet（pccc-tcp）**：CIP 负载 = `CMD(0x0F) || FNC || 操作数`。
  `CMD=0x0F` 是 PCCC「受保护逻辑读写」命令字节，FNC 在其后区分读（0xA2）/写（0xAA）。
- 两者应答统一为 `status(2 字节) || data`：`status==0x0000` 成功，`status==0xF0`
  非法请求。
- `BuildTypedRead/BuildTypedWrite` **只返回操作数体**（不含 CMD/FNC 前缀），
  由各驱动自行加前缀。

## 5. 文件号与地址

- 逻辑地址经 `codec/pccc.LogicalAddrFromModel` 从 `model.Address` 映射：
  `Area` 存「文件字母+文件号」（如 `N7` / `T4` / `T4.ACC`），`Offset`=元素号，
  `Address.Bit>=0` 表示读该字第 n 位。
- **文件号 ≥ 10 显式报错**：`ParseFileAddr` 拒绝 `N10:` 及以上的 PCCC 经典寻址
  （SLC 经典文件号只到 9；更高文件号需整族扩展寻址，未实现）。
- Timer/Counter/Control 结构子元素（`.ACC` / `.PRE` / `.DN` 等）映射到
  `SubElement`，按 1770-6.5.16 的子元素编号解析。

## 6. 半双工 / 全双工

- 全双工帧：`DLE STX DST SRC CMD STS TNS data DLE ETX BCC`，发完即等应答。
- 半双工帧：`DLE SOH STN DLE STX data DLE ETX BCC`，从站回 `DLE ACK` 后
  应答帧**挂起**，主站发 `DLE ENQ STN BCC` 轮询取走；从站无数据回 `DLE EOT`。
- **半双工读的 ETX 探测**：`framer.poll` 遇 `DLE EOT` 继续轮询，遇 `DLE SOH`
  把 `DLE SOH` 经 `pushBackSymbol` 塞回 `pending` 缓冲，`read1` 优先消费——
  这样「轮询应答帧」与「下一帧起始」不会错位。此路径已用脚本化 `byteLink`
  在 `framing_test.go` 覆盖（ACK→EOT→轮询→SOH→应答）。
- 控制符：`DLE=0x10 STX=0x02 ETX=0x03 SOH=0x01 EOT=0x04 ENQ=0x05 ACK=0x06 NAK=0x0F`。
- 方向控制（RTS）走 `transport.RTSController`：`rtscts` 由 framer 翻转 RTS，
  `adapter` 由外置转换器自动处理，`none` 不控。无 modem 控制线的串口（如 pty）
  在 `rtscts` 下 `SetRTS` 返回 `ErrNoModemControl` 显式失败，不静默降级。

## 7. 未闭环 / 显式假设清单

| 项 | 状态 | 影响 |
| --- | --- | --- |
| CRC-16 多项式/初值/字节序 | **未经金帧验证**，默认 CRC-16/IBM `0xA001` | 仅 `checksum=crc16` 设备受影响 |
| 位写 | 显式 `ErrUnsupported`（需读-改-写） | 位点只能读，写位需改整字地址 |
| 文件号 ≥ 10 | 显式报错 | 扩展寻址未实现 |
| 设备族差异 | 只做受保护逻辑读 0xA2 / 写 0xAA | MicroLogix 1000 等只支持 PLC2/CIF 非保护读的设备不在范围内，会整帧 0xF0 报错 |
| 半双工真实串口时序 | 用 `byteLink` 脚本替身覆盖，未接真实 PTY 半双工 | 现场需实测 RTS 翻转时序 |
| 非 Linux 平台 | `serial_other.go` 让 `OpenSerial` 显式返回 `ErrSerialUnsupported`；darwin/windows 已验证可交叉编译 | 串口采集当前仅 Linux；Windows 走辅助进程桥接（ADR 0001） |

以上假设均在代码注释中以「待金帧确认」「未经金帧验证」显式标注，不静默降级。
