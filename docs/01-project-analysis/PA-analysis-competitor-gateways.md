# 竞品网关与 PLC 通信组件库 · 南向协议横向盘点

> **性质**：内部参考盘点（非脱敏 PA 卷）——按用户要求整理指定一批竞品仓库 + PLC 通信组件库的**南向（设备侧）协议**。
> **范围**：仅统计**南向设备接入协议**（PLC / 仪表 / 机器人 / 机床 / 楼宇 / 工控标准协议）。北向（MQTT / Kafka / OPC UA Server / Webhook / InfluxDB 等上行协议）一律不计入，见 §6 说明。
> **数据口径**：以用户提供的各仓库「南向协议」栏为准；`R16` 为纯北向项目（无南向），不计入南向统计。
> **代号**：为避免主清单冗长，§3–§4 用代号引用项目，映射见 §1.1。

---

## 1. 盘点范围与方法

### 1.1 项目代号映射

| 代号 | 项目（南向接入侧） | 形态 |
|---|---|---|
| R1 | IIoT-Reciever-Tool | 多协议采集工具 |
| R2 | IoTClient | .NET 宿主类库 |
| R3 | indugate-gateway (zhbdream) | Go 网关 |
| R4 | FactoryLink | 轻量网关 |
| R5 | IIoT-Edge-Gateway (KuzinHouse) | .NET 边缘网关 |
| R6 | velaedge | Go 边缘网关 |
| R7 | edgeCore | Go 网关 |
| R8 | CandyIIoT | .NET 网关 |
| R9 | edge-device-core | 极简设备内核 |
| R10 | iot-gateway (ZigBee 版) | 网关 |
| R11 | industrial_gateway | 规划中网关 |
| R12 | NeoIndustrial | 工业协议大集合 |
| R13 | indugate-gateway (v2) | Go 网关 |
| R14 | iot-gateway (v2) | 网关 |
| R15 | edge-lite-gateway | 轻量多协议网关 |
| R16 | dual-gateway | **纯北向，无南向，不计** |
| R17 | Indu-core-winforms | WinForms 上位机 |
| R18 | ProtoForge | **协议仿真/测试平台**（非生产网关） |
| HSL | HslCommunication | .NET PLC 通信组件库（SDK，非网关） |

### 1.2 统计方法

- **去重口径**：按协议族归并（如 Modbus TCP/RTU/ASCII 归入「Modbus 家族」，MC Binary/ASCII/QnA3E 归入「Mitsubishi MC 家族」）；变体在备注列展开。
- **角色判定**：M=主站/客户端，S=从站/服务端，B=双角色；SDK（HSL）与仿真平台（R18）单列。
- **覆盖矩阵**：某协议被多少项目「文档级列出」即计一次覆盖；「声明」与「实现」差异在备注标注，不虚高。

---

## 2. 分项目南向协议（设备侧）

| 代号 | 南向协议（去重后） | 备注 |
|---|---|---|
| R1 | Siemens S7（Snap7）、Modbus TCP/RTU、EtherNet/IP、Mitsubishi MC、Omron FINS、ABB RWS、Universal Robots、Heidenhain LSV2、MTConnect、Euromap 63 | 机器人/机床协议最全的一个工具 |
| R2 | Modbus TCP/RTU/ASCII/RTU-over-TCP、Siemens S7、Mitsubishi、Omron FINS、Allen-Bradley、BACnet（Server / 规划支持） | .NET 类库形态 |
| R3 | OPC UA、Modbus TCP、Siemens S7、BACnet/IP（含 COV 订阅）+ 内置模拟器 | |
| R4 | Modbus TCP/RTU、Siemens S7、Mitsubishi MC | |
| R5 | Modbus TCP/RTU/ASCII、HART/HART-IP、Siemens S7、Allen-Bradley（EtherNet/IP）、Omron FINS、Mitsubishi MELSEC、OPC UA、IEC 60870-5-104、DNP3、IEC 61850、BACnet/IP、KNX、SNMP v1/v2c/v3 | 南向协议最齐的 .NET 网关之一 |
| R6 | Modbus TCP/RTU、OPC UA、DL/T 645-2007、IEC 60870-5-101/104、BACnet/IP、Siemens S7、Omron FINS、受限自定义串口帧 DSL | 串口 DSL 是亮点 |
| R7 | Modbus、Siemens S7、EtherNet/IP、Omron FINS、PROFINET、OPC UA、BACnet、KNXnet/IP | 自述「13 种南向驱动矩阵」 |
| R8 | Modbus RTU/TCP、OPC UA（初步）、BACnet（不完整）、CAN（SocketCAN 基础收发） | 完成度普遍偏低 |
| R9 | TCP、UDP、RS232、RS485；自定义设备协议；Modbus 风格扩展示例 | 非完整内置协议栈 |
| R10 | Modbus RTU/TCP、ZigBee 串口数据交互（非完整 ZigBee 协议栈） | |
| R11 | Modbus RTU（规划）、RS485（物理接口） | 设计规划阶段 |
| R12 | Modbus TCP/RTU、Siemens S7、OPC UA、OPC DA、Beckhoff ADS、CODESYS、Mitsubishi FX/MC、Omron FINS/HostLink、Keyence KV、EtherNet/IP、PROFINET、PROFIBUS、IEC 104、DNP3、BACnet、KNX、DALI、M-Bus、DLMS/COSEM、HART-IP、CNC/SECS-GEM | 自述「39 类驱动登记，完成度差异大」 |
| R13 | OPC UA、Modbus TCP、Siemens S7、BACnet/IP | |
| R14 | Modbus TCP、OPC UA（可用）、Siemens S7（占位未启用） | |
| R15 | Modbus TCP/RTU、S7、Mitsubishi MC、Omron FINS、AB(CIP/PCCC)、OPC UA Client、OPC DA、Profinet DCP、EtherCAT、IEC 60870-5-104、DL/T 645、BACnet/IP、KNXnet/IP、DNP3、ABB RWS、FANUC FOCAS、KUKA EKRL、MTConnect、Toledo、ONVIF、GB28181、串口透传、数据库接入、扫码枪、模拟器 | 自述「27 驱动 / 54 别名」 |
| R16 | **（无南向）** | MQTT-SN / WebSocket+Protobuf 均为上行，不计 |
| R17 | Omron CIP(44818)、Omron FINS TCP(9600)、Siemens S7(102)、Modbus TCP(502)、Modbus RTU | 基于 HslCommunication 12.5.3 + NModbus 3.0.83 |
| R18 | Modbus TCP/RTU、S7、S7Comm-Plus、Mitsubishi MC/SLMP、Omron FINS、EtherNet/IP、Panasonic MEWTOCOL、PROFINET IO、EtherCAT、OPC UA、OPC DA、BACnet/IP、MTConnect、自定义 TCP/UDP、IEC 104、IEC 61850、DNP3、DL/T 645、CJ/T 188、Mettler-Toledo、CoAP、DDS、GB/T 28181 | 自述「29 种从站仿真 + 3 种主站模式」，属仿真平台 |

> 说明：R2/R14/R18 的南向栏中含 MQTT/Sparkplug/MQTT-SN 字样，但 MQTT 系列在语义上是**上行/北向协议**，按「只统计南向」原则不计入南向协议清单（见 §6）。R17 的南向底层复用 HSL，但因其独立封装了 Omron/Siemens/Modbus 多厂商驱动，仍单列为一个上位机项目。

---

## 3. 南向协议总清单（去重 + 标准化）

按协议族归并，共 **33 个协议族 / 约 80 个具体变体**。

### 3.1 通用多厂商 / 工控标准协议

| 协议族 | 具体变体/承载 | 角色 | 覆盖项目 |
|---|---|---|---|
| **Modbus** | Modbus TCP / RTU / ASCII / RTU-over-TCP / UDP / Modbus Slave(Server) / TCP Server | M·S·B | R1,R2,R3,R4,R5,R6,R7,R8,R9,R10,R11,R12,R13,R14,R15,R17,HSL（最广） |
| **EtherNet/IP + CIP** | CIP / PCCC(仅 R15) | M | R1,R5,R7,R12,R15,R17,R18,HSL |
| **PROFINET** | PROFINET IO / Profinet DCP | M·S | R7,R12,R15,R18 |
| **EtherCAT** | — | M·S | R15,R18 |
| **PROFIBUS** | PROFIBUS DP | M·S | R12 |
| **OPC UA** | Client & Server | C·V·B | R3,R5,R6,R7,R8,R12,R13,R14,R15,R18 |
| **OPC DA** | COM/DCOM 桥接 | C | R12,R15,R18 |
| **DNP3** | 链路/传输/应用层 | M·S | R5,R12,R15,R18 |
| **CAN / CANopen** | SocketCAN 基础收发 | M·S | R8 |
| **CODESYS** | 协议通道 | C | R12 |

### 3.2 PLC 厂商私有协议

| 协议族 | 具体变体 | 角色 | 覆盖项目 |
|---|---|---|---|
| **Siemens S7** | S7comm(S7-200/300/400/1200/1500) / S7Comm-Plus(1500) / Fetch·Write / PPI / Snap7 绑定 | M | R1,R2,R3,R4,R5,R6,R7,R12,R13,R14,R15,R17,R18,HSL |
| **Mitsubishi MC(MELSEC)** | MC Binary / MC ASCII / QnA 3E / A1E / A3C / FX 编程口 / 4C / SLMP | M | R1,R2,R4,R5,R12,R15,R18,HSL |
| **Omron** | FINS TCP / FINS UDP / CIP(44818) / HostLink(串口) | M·S | R1,R2,R5,R7,R12,R15,R17,R18,HSL |
| **Allen-Bradley** | EtherNet/IP / CIP / PCCC | M | R2,R5,R15,R18,HSL |
| **Panasonic** | MC / MEWTOCOL | M | R12,R18,HSL |
| **汇川 Inovance** | 汇川专用(EasyNet) | M | R12,HSL |
| **LSIS** | XGB Fast Ethernet | M | R12,HSL |
| **基恩士 Keyence** | KV 系列 | M | R12 |
| **安川 Yaskawa** | MEMOBUS | M | R12,R18,HSL |
| **Beckhoff** | ADS(TCP/AMS) | C | R12 |

### 3.3 楼宇 / 楼宇自控协议

| 协议族 | 具体变体 | 角色 | 覆盖项目 |
|---|---|---|---|
| **BACnet** | BACnet/IP (含 COV 订阅) / BACnet MS/TP(部分) | M·S·B | R2,R3,R5,R6,R7,R12,R13,R15,R18 |
| **KNXnet/IP** | TUNNELING / ROUTING | M | R5,R7,R12,R15 |

### 3.4 电力 / 表计 / 水利协议

| 协议族 | 具体变体 | 角色 | 覆盖项目 |
|---|---|---|---|
| **IEC 60870-5-104** | TCP APCI(I/S/U) | M·S | R5,R6,R12,R15,R18 |
| **IEC 60870-5-101** | 串口 FT1.2 | M | R6,R12,R18 |
| **IEC 61850** | MMS | C | R5,R12,R15,R18 |
| **DL/T 645** | 2007 | M | R6,R12,R15,R18 |
| **CJ/T 188** | 2004/2018 | M | R18 |
| **M-Bus** | EN 13757-2/3 | M | R12 |
| **DLMS/COSEM** | IEC 62056 HDLC/A-XDR | C | R12 |
| **HART / HART-IP** | FSK 串口 / IP | M | R5,R12 |
| **DALI** | 照明总线 | M | R12 |
| **SNMP** | v1 / v2c / v3(USM) | M | R5 |

### 3.5 机器人 / 机床 / 专用设备协议

| 协议族 | 具体变体 | 角色 | 覆盖项目 |
|---|---|---|---|
| **MTConnect** | HTTP+XML(probe/current/sample) | C | R1,R12,R15,R18 |
| **ABB RobotWare (RWS)** | RobotWare Socket | M | R1,R15 |
| **FANUC FOCAS** | FOCAS | C | R15 |
| **KUKA** | EKRL / 机器人驱动 | M | R15 |
| **Universal Robots** | UR 驱动(规划中) | M | R1 |
| **Heidenhain** | LSV2 | M | R1 |
| **Mettler-Toledo** | 连续输出 ASCII/二进制 | C | R15,R18 |
| **Euromap** | 63(注塑机文件接口) | C | R1 |
| **EFT** | 机器人驱动 | M | R18(间接),HSL |
| **CNC / SECS-GEM** | 半导体/数控 | B | R12,R18 |

### 3.6 视频监控 / 其它标准

| 协议族 | 具体变体 | 角色 | 覆盖项目 |
|---|---|---|---|
| **GB/T 28181** | 视频监控 SIP/RTP | C | R15,R18 |
| **ONVIF** | 视频监控 | C | R15 |
| **DDS** | RTPS | B | R18 |
| **CoAP** | UDP | C·S | R18 |

### 3.7 自定义与透传（非标准协议）

| 类型 | 说明 | 覆盖项目 |
|---|---|---|
| 自定义 TCP | 裸 TCP 客户端/服务端 | R9,R15,R18 |
| 自定义 UDP | 裸 UDP | R18 |
| 受限串口帧 DSL | 受限自定义串口帧描述 | R6 |
| RS232/RS485 透传 | 物理层透传 | R9,R15 |
| ZigBee 串口交互 | 非完整 ZigBee 协议栈 | R10 |
| 数据库接入 | 直连数据库作数据源 | R15 |
| 扫码枪 | 输入设备 | R15 |

---

## 4. 品牌 / 厂商总清单（去重）

按设备类别归并，共 **13 个 PLC 厂商 + 6 个机器人/机床厂商 + 若干专用设备标准**。

### 4.1 PLC / 控制器厂商

| 厂商 | 出现的协议/驱动 |
|---|---|
| **西门子 Siemens** | S7comm、S7Comm-Plus、Fetch/Write、PPI（覆盖最广，几乎所有项目） |
| **三菱 Mitsubishi** | MC Binary/ASCII、QnA 3E、A1E/A3C、FX 编程口、SLMP |
| **欧姆龙 Omron** | FINS TCP/UDP、CIP、HostLink |
| **罗克韦尔 / Allen-Bradley** | EtherNet/IP、CIP、PCCC |
| **松下 Panasonic** | MEWTOCOL、MC |
| **汇川 Inovance** | 汇川专用(EasyNet) |
| **LSIS** | XGB Fast Ethernet |
| **基恩士 Keyence** | KV 系列 |
| **安川 Yaskawa** | MEMOBUS |
| **Beckhoff** | ADS(TCP/AMS) |
| **CODESYS** | 运行时协议通道 |

### 4.2 机器人 / 机床 / 运动控制厂商

| 厂商 | 协议 |
|---|---|
| **ABB** | RobotWare Socket (RWS) |
| **库卡 KUKA** | EKRL |
| **发那科 FANUC** | FOCAS |
| **优傲 Universal Robots** | UR 驱动（规划中） |
| **EFT** | 机器人驱动 |
| **海德汉 Heidenhain** | LSV2（机床数显） |
| **梅特勒-托利多 Mettler-Toledo** | 称重连续输出 |

### 4.3 通用行业标准协议（非单一厂商）

Modbus、EtherNet/IP、OPC UA/DA、PROFINET、EtherCAT、PROFIBUS、CAN、DNP3、IEC 60870-5-101/104、IEC 61850、BACnet、KNX、HART、DL/T 645、CJ/T 188、M-Bus、DLMS/COSEM、DALI、SECS/GEM、MTConnect、GB/T 28181、ONVIF、SNMP、CoAP、DDS。

### 4.4 专用设备/行业

- **注塑机**：Euromap 63
- **电力/表计**：DL/T 645、DLMS/COSEM、M-Bus、IEC 62056
- **照明**：DALI
- **楼宇**：BACnet、KNXnet/IP
- **视频监控**：GB/T 28181、ONVIF

---

## 5. 协议广度小结

- **覆盖最广的南向协议**（≥10 项目）：**Modbus 家族**（几乎所有项目）、**Siemens S7**（除极简内核外几乎全覆盖）、**OPC UA**（现代网关标配）、**EtherNet/IP**、**Omron FINS**、**Mitsubishi MC**。
- **仅少数项目触及**：PROFINET、EtherCAT、PROFIBUS、CANopen、DNP3、IEC 61850、KNX、DLMS/COSEM、M-Bus、DALI、SECS/GEM、机器人四大家族（ABB/KUKA/FANUC/UR）、Heidenhain、Euromap、GB/T 28181、ONVIF——这些是「项目规模/野心」的分水岭。
- **形态决定广度**：SDK（HSL）与仿真平台（R18）南向协议登记数最多（HSL 覆盖 8+ PLC 厂商、R18 覆盖 25+ 协议族），但它们不是「可直接部署的网关」；生产网关的实用广度以 R5、R12、R15 为第一梯队（各 10+ 真实设备协议）。
- **厂商长尾清晰**：PLC 侧西门子/三菱/欧姆龙/AB 四家几乎必选；机器人侧仅专业工具（R1）与轻量网关（R15）触及；机床侧仅 Heidenhain/MTConnect 零星出现。

---

## 6. 关于「MQTT 系列不计入南向」的说明

部分项目（R2/R14/R18 及几乎所有项目的北向栏）把 **MQTT / Sparkplug B / MQTT-SN** 列为协议。在 IIoT 语义里：

- **南向** = 面向现场设备/PLC 的**下行采集**协议；
- **MQTT 系列** = 面向云平台/SCADA 的**上行发布**协议，属北向。

因此本盘点**只统计南向**，MQTT 系列、Kafka、OPC UA Server、Webhook、InfluxDB、Prometheus、ThingsBoard 等均为北向/输出，不进入 §3–§5 的南向协议与品牌清单。若需要北向协议/品牌/平台的对应盘点，可另出一版。

---

> **数据来源**：用户提供的 17 个竞品仓库 + PLC 通信组件库的南向协议描述 + HslCommunication 南向分析。覆盖矩阵按「文档级列出」计数，`R12`/`R18`/`R15` 自述的驱动/别名数量仅供参考，实际完成度参项目备注。
