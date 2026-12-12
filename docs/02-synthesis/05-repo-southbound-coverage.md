# 外部仓库南向协议覆盖核查（2026-12）

> **文档性质**：一次性外部核查记录，按用户要求保留仓库名，与 `01`–`04` 的 PA 脱敏体例不同。
> **对象**：用户提供的 106 条 GitHub/Gitee URL。
> **口径**：只看南向（采集侧 master/client/网关入站），不看北向（OPC UA Server、MQTT Broker、数据库/WebSocket 上报等）。
> **证据**：目录/模块/驱动文件为主，关键词扫描仅作交叉印证，已剔除已知误报。
> **核查日期**：2026-12-11。

---

## 1. 结论

**不是“全部支持”。** 87 个实际可扫描仓库（去重后约 78 个独立代码库）中，本项目覆盖了绝大多数主流南向协议，但仍有 30 余类协议/方言/角色没有实现。

需要区分三种“没有实现”：

1. **已明确不做**：`docs/02-synthesis/04-protocol-catalog.md` §4.7 与 `docs/00-README.md` 已写入边界（PROFINET、PROFIBUS、EtherCAT、CANopen、CC-Link、DALI、LonWorks、HART、DeviceNet、DDS、GB/T 28181 等），或已改为 ADR-0014 的 `ext` 通道（OPC DA、FOCAS、Euromap）；其余需专用硬件的协议由 `ext`/合作方驱动承载，见 §6。
2. **文档未记录、本次新发现**：C-Bus、Firmata、UMAS、POWERLINK（仅 4diac 类型库）、OPC UA PubSub、CODESYS、ONVIF、Haas/Mazak/Heidenhain 等 CNC 厂商协议。
3. **同名但能力不足**：S7comm vs S7Plus、MC 3E/4E/ASCII vs 1E/串口、EtherNet/IP 显式 vs 隐式 I/O、IEC 61850 MMS vs GOOSE/SV、OPC UA None/None vs 安全策略。

## 2. 口径与数据

| 项 | 数值 |
|---|---|
| 原始 URL | 106（GitHub 76 / Gitee 30） |
| 实际扫描 | **87** |
| 未获取 | **19** |
| 去重后独立代码库 | 约 78（其余为同源 fork/镜像） |
| 项目南向驱动基线 | 43 个注册驱动（另有 `modbus-rtu`/`modbus-ascii` 同包变体） |
| 有缺口 / 部分覆盖的仓库 | **27** |
| 无缺口 / 已全覆盖的仓库 | **60** |

> **与上一轮口头汇报的差异**：上一轮说“91 可扫描 / 15 不可访问”，实际有 4 个预期克隆目录并不存在（`HslCommunication-Backup`、`souten/ProtoForge`、`600888/ems_simulate`、`xeden3/LECPServer`），所以正确数字是 **87 / 19**。本文以 87/19 为准。

## 3. 协议总表

### 3.1 已覆盖

| 协议 | 项目驱动 | 代表仓库（去重后） |
|---|---|---|
| Modbus TCP/RTU/ASCII（`tcp + udp` 传输；RTU/ASCII over UDP 为非标准现场形态） | `modbus-tcp / modbus-rtu / modbus-ascii` | 18354356258/NeoIndustrial、BAtoDA/-3E----PLC、BAtoDA/-Uppercomputer-20200727、LiSuiTech/go_ProFiBus、SmallRob/PLC-CommunTools、ThingsGateway/ThingsGateway |
| S7comm | `s7` | 18354356258/NeoIndustrial、ThingsGateway/ThingsGateway、Zero_0002/custom-communication-library、agentthink/recipe-flow、anviod/edgeCore、apache/plc4x |
| EtherNet/IP 显式 | `enip` | 18354356258/NeoIndustrial、EIPStackGroup/OpENer、FlyingEyeOrg/PlcGateway、Observatory-Sciences/omroneip、Zero_0002/custom-communication-library、anviod/edgeCore |
| OPC UA Client(None/None) | `opcua` | 18354356258/NeoIndustrial、LiSuiTech/go_ProFiBus、SmallRob/PLC-CommunTools、ThingsGateway/ThingsGateway、anviod/edgeCore、apache/plc4x |
| ADS/AMS | `ads` | 18354356258/NeoIndustrial、FlyingEyeOrg/PlcGateway、apache/plc4x、eclipse-4diac/4diac-ide、injoyai/protocol、wanliofficial/ipc.gateway |
| MC 3E/4E/ASCII | `mc` | 18354356258/NeoIndustrial、BAtoDA/-3E----PLC、Zero_0002/custom-communication-library、anviod/edgeCore、apache/plc4x、arslnakin/IIoT-Reciever-Tool |
| FINS | `fins` | 18354356258/NeoIndustrial、BAtoDA/-Uppercomputer-20200727、MrHKing/OmronFins、Observatory-Sciences/omroneip、Zero_0002/custom-communication-library、anviod/edgeCore |
| Host Link | `hostlink` | 18354356258/NeoIndustrial、injoyai/protocol |
| Mewtocol | `mewtocol` | 18354356258/NeoIndustrial、wanliofficial/ProtoForge、zgwit/go-plc |
| BACnet/IP | `bacnet` | 18354356258/NeoIndustrial、anviod/edgeCore、apache/plc4x、dc66668888/edge-lite-gateway、iburres/otforge、injoyai/protocol |
| KNXnet/IP | `knx` | 18354356258/NeoIndustrial、anviod/edgeCore、apache/plc4x、dc66668888/edge-lite-gateway、injoyai/protocol |
| IEC 101/104 | `iec101 / iec104` | 18354356258/NeoIndustrial、apache/plc4x、dc66668888/edge-lite-gateway、injoyai/protocol、wanliofficial/IEC104、wanliofficial/ProtoForge |
| IEC 61850 MMS | `iec61850` | 18354356258/NeoIndustrial、iburres/otforge、wanliofficial/ProtoForge、wanliofficial/data-collection-service、wanliofficial/industrial-iogateway、wanliofficial/ua-protocol-bridge |
| DNP3 | `dnp3` | 18354356258/NeoIndustrial、dc66668888/edge-lite-gateway、iburres/otforge、injoyai/protocol、wanliofficial/ipc.gateway、wanwuliandong/plc-data-collector |
| DL/T 645 | `dlt645` | ThingsGateway/ThingsGateway、anviod/edgeCore、dc66668888/edge-lite-gateway、injoyai/protocol、wanliofficial/ProtoForge、wanliofficial/ipc.gateway |
| CJ/T 188 | `cjt188` | wanliofficial/ProtoForge、wanliofficial/ipc.gateway |
| DLMS/COSEM | `dlms` | 18354356258/NeoIndustrial、skyshore2001/plcserver |
| M-Bus | `mbus` | 18354356258/NeoIndustrial |
| SL 651 | `sl651` | xingshuang/iot-communication |
| SECS/GEM | `secs` | 18354356258/NeoIndustrial、Zero_0002/custom-communication-library、agentthink/Industrial-control-framework |
| Toledo | `toledo` | dc66668888/edge-lite-gateway、wanliofficial/ProtoForge |
| MQTT | `mqtt` | JTiefnig/MiniAutomation、LiSuiTech/go_ProFiBus、SmallRob/PLC-CommunTools、ThingsGateway/ThingsGateway、Zero_0002/custom-communication-library、anviod/edgeCore |
| Sparkplug B | `sparkplug` | 18354356258/NeoIndustrial、anviod/edgeCore、dc66668888/edge-lite-gateway、wanliofficial/ipc.gateway |
| CoAP | `coap` | mes-system-lin/thing-gateway、wanliofficial/ProtoForge、wanliofficial/data-collection-service、wanliofficial/wlinker-driver、wanwuliandong/plc-data-collector |
| SNMP | `snmp` | anviod/edgeCore、wanliofficial/data-collection-service、wanliofficial/ipc.gateway |
| HTTP | `http` | wanliofficial/ProtoForge、wanliofficial/data-collection-service |
| custom | `custom` | wanliofficial/ProtoForge、wanliofficial/data-collection-service |
| Keyence | `keyence` | 18354356258/NeoIndustrial、chzhm159/IIoTDataGate、chzhm159/KeyenceUplinkEMU、zgwit/go-plc |
| Delta | `delta` | chzhm159/IIoTDataGate、wanliofficial/factoryforge、zgwit/go-plc |
| Inovance | `ineasy / inovancelink` | FlyingEyeOrg/PlcGateway |
| Facon/Fatek | `facon` | zgwit/go-plc |
| ABB RWS | `abb-rws` | arslnakin/IIoT-Reciever-Tool、dc66668888/edge-lite-gateway |
| KUKA | `kuka` | dc66668888/edge-lite-gateway |
| MTConnect | `mtconnect` | 18354356258/NeoIndustrial、dc66668888/edge-lite-gateway、wanliofficial/ProtoForge |

### 3.2 未覆盖 / 部分覆盖

> 标注「文档未记录」的条目，建议补入 `04-protocol-catalog.md` §4.7 的「暂不实现」表；本轮不改该文件，避免与在途改动混在一起。

| 协议/能力 | 状态 | 证据仓库 |
|---|---|---|
| OPC DA | 不做，走 ADR-0014 的 Windows 桥接进程（`ext`） | 18354356258/NeoIndustrial、ThingsGateway/ThingsGateway、dc66668888/edge-lite-gateway、wanliofficial/ProtoForge、wanliofficial/ipc.gateway、wanliofficial/ipc.winform、wanliofficial/ua-protocol-bridge |
| PROFINET IO | 不做（既有结论） | 18354356258/NeoIndustrial、anviod/edgeCore、apache/plc4x、dc66668888/edge-lite-gateway、iburres/otforge、wanliofficial/ProtoForge |
| PROFIBUS | 不做（既有结论） | 18354356258/NeoIndustrial、LiSuiTech/go_ProFiBus、injoyai/protocol |
| EtherCAT | 不做（既有结论） | anviod/edgeCore、dc66668888/edge-lite-gateway、eclipse-4diac/4diac-ide、iiot2020iiot/phyloop-editor、wanliofficial/ProtoForge |
| CANopen/CAN | 已明确不做 | apache/plc4x、injoyai/protocol、pkuyora/CanKit、wanliofficial/ipc.gateway |
| CC-Link | 已明确不做 | 18354356258/NeoIndustrial |
| DALI | 已明确不做 | 18354356258/NeoIndustrial |
| LonWorks | 已明确不做 | 18354356258/NeoIndustrial |
| HART/HART-IP | 已明确不做 | 18354356258/NeoIndustrial、LiSuiTech/go_ProFiBus |
| DeviceNet | 已明确不做 | 18354356258/NeoIndustrial、LiSuiTech/go_ProFiBus |
| DF1/PCCC | 已明确不做 | apache/plc4x |
| S7comm Plus(S7Plus) | 不做（同源 fork，需 TLS 1.3 + 私有校验，见 §4.7） | wanliofficial/ProtoForge、wanliofficial/s7-comm-plus-driver |
| MC 1E/串口 | 不做（两份实现互相矛盾，见 §4.7） | 18354356258/NeoIndustrial、wanliofficial/ipc.gateway |
| OPC UA PubSub | 文档未记录 | 18354356258/NeoIndustrial |
| IEC 61850 GOOSE/SV | 文档已说明不做 | wanliofficial/ua-protocol-bridge |
| EtherNet/IP 隐式 I/O（角色差异） | 角色差异 | EIPStackGroup/OpENer |
| C-Bus | 文档未记录 | apache/plc4x |
| Firmata | 文档未记录 | apache/plc4x |
| UMAS | 文档未记录 | apache/plc4x |
| POWERLINK | 文档未记录（仅类型库） | eclipse-4diac/4diac-ide |
| CODESYS | 文档未记录 | 18354356258/NeoIndustrial、agentthink/dsh-automation-inspector |
| FANUC FOCAS | ADR-0014 ext | 18354356258/NeoIndustrial、dc66668888/edge-lite-gateway、wanliofficial/ProtoForge |
| LSV2/840D | 暂缓（缺一手规范） | 18354356258/NeoIndustrial、arslnakin/IIoT-Reciever-Tool |
| Haas CNC | 文档未记录（厂商） | 18354356258/NeoIndustrial |
| Heidenhain | 文档未记录（厂商） | 18354356258/NeoIndustrial |
| Mazak | 文档未记录（厂商） | 18354356258/NeoIndustrial |
| ONVIF | 文档未记录（视频） | dc66668888/edge-lite-gateway |
| Euromap | ADR-0014 ext | arslnakin/IIoT-Reciever-Tool |
| GB/T 28181 | 已明确不做 | wanliofficial/ProtoForge |
| DDS | 已明确不做 | wanliofficial/ProtoForge |
| 汇川 HCP | 已明确不做 | wanwuliandong/plc-data-collector |

## 4. 逐仓库对照

> “已覆盖”表示该协议族在本项目有对应驱动；**不表示**该仓库用到的每一个方言都覆盖。方言/角色差异列在“未覆盖/部分”。

| 仓库 | 类型 | 已覆盖 | 未覆盖 / 部分 | 备注 |
|---|---|---|---|---|
| `18354356258/NeoIndustrial` | 网关/采集 | Modbus TCP/RTU/ASCII、ADS/AMS、BACnet/IP、DLMS/COSEM、DNP3、EtherNet/IP 显式、FINS、Host Link、IEC 101/104、IEC 61850 MMS、Keyence、KNXnet/IP、M-Bus、MC 3E/4E/ASCII、Mewtocol、MTConnect、OPC UA Client(None/None)、SECS/GEM、Sparkplug B、S7comm | MC 1E/串口、OPC UA PubSub、OPC DA、PROFINET IO、PROFIBUS、CC-Link、DALI、DeviceNet、HART/HART-IP、LonWorks、FANUC FOCAS、CODESYS、LSV2/840D、Haas CNC、Heidenhain、Mazak |  |
| `Adjoint-uk/plc-toolkit` | IDE/工具 | — | — | 工具集，无独立南向驱动 |
| `agentthink/dsh-automation-inspector` | IDE/工具 | — | CODESYS | CODESYS 工具链，非采集 |
| `agentthink/Industrial-control-framework` | IDE/工具 | SECS/GEM | — |  |
| `agentthink/plc-forge` | IDE/工具 | — | — | 空壳/文档，无驱动 |
| `agentthink/recipe-flow` | IDE/工具 | S7comm | — |  |
| `agentthink/sim-foundry` | 仿真/从站 | BACnet/IP、CJ/T 188、CoAP、DL/T 645、EtherNet/IP 显式、FINS、IEC 101/104、IEC 61850 MMS、MC 3E/4E/ASCII、Mewtocol、Modbus TCP/RTU/ASCII、MQTT、MTConnect、OPC UA Client(None/None)、S7comm、Toledo、HTTP、custom | EtherCAT、GB/T 28181、OPC DA、PROFINET IO、S7comm Plus(S7Plus)、DDS、FANUC FOCAS |  |
| `agentthink/simplant` | 仿真/从站 | OPC UA Client(None/None)、Modbus TCP/RTU/ASCII | — |  |
| `agentthink/twin-data-collector` | 网关/采集 | Modbus TCP/RTU/ASCII、ADS/AMS、BACnet/IP、DLMS/COSEM、DNP3、EtherNet/IP 显式、FINS、Host Link、IEC 101/104、IEC 61850 MMS、Keyence、KNXnet/IP、M-Bus、MC 3E/4E/ASCII、Mewtocol、MTConnect、OPC UA Client(None/None)、SECS/GEM、Sparkplug B、S7comm | MC 1E/串口、OPC UA PubSub、OPC DA、PROFINET IO、PROFIBUS、CC-Link、DALI、DeviceNet、HART/HART-IP、LonWorks、FANUC FOCAS、CODESYS、LSV2/840D、Haas CNC、Heidenhain、Mazak |  |
| `agentthink/ua-protocol-bridge` | 网关/采集 | OPC UA Client(None/None)、BACnet/IP、ADS/AMS、IEC 61850 MMS、MC 3E/4E/ASCII、Modbus TCP/RTU/ASCII、EtherNet/IP 显式、S7comm | IEC 61850 GOOSE/SV、OPC DA |  |
| `anviod/edgeCore` | 网关/采集 | DL/T 645、KNXnet/IP、EtherNet/IP 显式、FINS、SNMP、BACnet/IP、MC 3E/4E/ASCII、Modbus TCP/RTU/ASCII、OPC UA Client(None/None)、S7comm、MQTT、Sparkplug B | EtherCAT、PROFINET IO |  |
| `apache/plc4x` | 协议库 | Modbus TCP/RTU/ASCII、S7comm、EtherNet/IP 显式、OPC UA Client(None/None)、ADS/AMS、MC 3E/4E/ASCII、BACnet/IP、KNXnet/IP、IEC 101/104、MQTT | CANopen/CAN、PROFINET IO、DF1/PCCC、C-Bus、Firmata、UMAS |  |
| `ArduinoIoTDev/ArduinoPLC` | IDE/工具 | — | — | Arduino PLC IDE |
| `arslnakin/IIoT-Reciever-Tool` | 网关/采集 | Modbus TCP/RTU/ASCII、S7comm、EtherNet/IP 显式、FINS、MC 3E/4E/ASCII、OPC UA Client(None/None)、ABB RWS | Euromap、LSV2/840D |  |
| `Azure-Samples/iot-edge-opc-plc` | 仿真/从站 | — | — | OPC UA Server 示例（北向，已排除） |
| `BAtoDA/-3E----PLC` | 其他 | Modbus TCP/RTU/ASCII、MC 3E/4E/ASCII | — |  |
| `BAtoDA/-Uppercomputer-20200727` | 网关/采集 | FINS、Modbus TCP/RTU/ASCII | — |  |
| `bdring/FluidNC` | IDE/工具 | Modbus TCP/RTU/ASCII | — |  |
| `cangkui/AutoPLC` | IDE/工具 | — | — |  |
| `chichi_iot/iot-server` | IDE/工具 | — | — | IoT 平台，无独立南向驱动 |
| `chzhm159/IIoTDataGate` | 网关/采集 | Modbus TCP/RTU/ASCII、Keyence、Delta | — |  |
| `chzhm159/KeyenceUplinkEMU` | 仿真/从站 | Keyence | — | Keyence 仿真器 |
| `DABIN-HUB/data-collection-service` | 网关/采集 | Modbus TCP/RTU/ASCII、OPC UA Client(None/None)、IEC 101/104、IEC 61850 MMS、MQTT、CoAP、SNMP、S7comm、HTTP、custom | — |  |
| `dc66668888/edge-lite-gateway` | 网关/采集 | Modbus TCP/RTU/ASCII、S7comm、EtherNet/IP 显式、FINS、MC 3E/4E/ASCII、BACnet/IP、KNXnet/IP、DL/T 645、DNP3、IEC 101/104、OPC UA Client(None/None)、Sparkplug B、Toledo、MTConnect、ABB RWS、KUKA | OPC DA、EtherCAT、PROFINET IO、ONVIF、FANUC FOCAS |  |
| `dicagno/guacamole` | IDE/工具 | — | — | Web 网关，OPC UA 为误报 |
| `dragonxu/ArduinoPLC` | IDE/工具 | — | — | Arduino PLC IDE |
| `eclipse-4diac/4diac-ide` | IDE/工具 | ADS/AMS、OPC UA Client(None/None) | EtherCAT、POWERLINK |  |
| `EIPStackGroup/OpENer` | 协议库 | EtherNet/IP 显式 | EtherNet/IP 隐式 I/O（角色差异） | EtherNet/IP 从站/适配器栈（项目 enip 为显式主站） |
| `FlyingEyeOrg/PlcGateway` | 网关/采集 | EtherNet/IP 显式、ADS/AMS、Inovance | — | 网关（ADS/EIP/Inovance） |
| `gpuer/Industrial_Gateway` | 网关/采集 | Modbus TCP/RTU/ASCII、MQTT | — |  |
| `iburres/otforge` | 仿真/从站 | BACnet/IP、DNP3、EtherNet/IP 显式、IEC 61850 MMS、Modbus TCP/RTU/ASCII、OPC UA Client(None/None) | PROFINET IO |  |
| `iiot2020iiot/phyloop-editor` | IDE/工具 | Modbus TCP/RTU/ASCII、OPC UA Client(None/None)、S7comm | EtherCAT |  |
| `injoyai/protocol` | 协议库 | ADS/AMS、BACnet/IP、DL/T 645、DNP3、IEC 101/104、KNXnet/IP、MC 3E/4E/ASCII、Modbus TCP/RTU/ASCII、EtherNet/IP 显式、FINS、Host Link、S7comm | CANopen/CAN、PROFIBUS |  |
| `JadeHuang/RealPLC-Agent` | IDE/工具 | — | — |  |
| `JTiefnig/MiniAutomation` | IDE/工具 | MQTT | — |  |
| `lircy/Rockwell-AllenBradleyEipDriver` | 协议库 | EtherNet/IP 显式 | — | EtherNet/IP 库（对应项目 enip） |
| `LiSuiTech/go_ProFiBus` | 网关/采集 | Modbus TCP/RTU/ASCII、MQTT、OPC UA Client(None/None) | PROFIBUS、DeviceNet、HART/HART-IP |  |
| `LiuYGG/ipc.avalonia` | 网关/采集 | OPC UA Client(None/None)、EtherNet/IP 显式、MC 3E/4E/ASCII、Modbus TCP/RTU/ASCII、FINS、S7comm | — |  |
| `LiuYGG/ipc.gateway` | 网关/采集 | EtherNet/IP 显式、DNP3、SNMP、CJ/T 188、DL/T 645、Modbus TCP/RTU/ASCII、OPC UA Client(None/None)、ADS/AMS、BACnet/IP、MC 3E/4E/ASCII、MQTT、FINS、S7comm、Sparkplug B | CANopen/CAN、MC 1E/串口、OPC DA |  |
| `LiuYGG/ipc.winform` | 网关/采集 | OPC UA Client(None/None)、EtherNet/IP 显式、MC 3E/4E/ASCII、Modbus TCP/RTU/ASCII、FINS、S7comm | OPC DA |  |
| `loki-os/go-ethernet-ip` | 协议库 | EtherNet/IP 显式 | — | EtherNet/IP 库（对应项目 enip） |
| `lwbeyond/IIoT-Data-Monitor` | IDE/工具 | Modbus TCP/RTU/ASCII | — | 监控 UI，无独立驱动 |
| `mes-system-lin/thing-gateway` | 网关/采集 | MQTT、FINS、MC 3E/4E/ASCII、Modbus TCP/RTU/ASCII、S7comm、CoAP | — |  |
| `midea-ai/SemaPLC` | IDE/工具 | — | — | 软 PLC IDE/运行时，无采集主站 |
| `MrHKing/OmronFins` | 协议库 | FINS | — | Omron FINS 库（对应项目 fins） |
| `newbienewbie/S7SvrSim` | 仿真/从站 | S7comm | — | S7 从站仿真器 |
| `Observatory-Sciences/omroneip` | 协议库 | EtherNet/IP 显式、FINS | — | Omron EIP 库（对应项目 enip） |
| `OpenIIoT/OpenIIoT.Core` | 协议库 | — | — | 框架内核，驱动在插件仓 |
| `PatricioFlood/Flood-Ladder` | IDE/工具 | — | — | 梯形图 IDE，无独立南向驱动 |
| `ping9719/IoT` | 网关/采集 | Modbus TCP/RTU/ASCII、MQTT | — |  |
| `pkuyora/CanKit` | 协议库 | — | CANopen/CAN |  |
| `PLC-lang/rusty` | IDE/工具 | — | — |  |
| `ricnsmart/iot-protocol` | IDE/工具 | MQTT | — | MQTT 封装，仅北向语义 |
| `s7connector/s7connector` | 协议库 | S7comm | — | S7 库（对应项目 s7） |
| `shunnet/Daq` | 网关/采集 | OPC UA Client(None/None) | — |  |
| `skyshore2001/plcserver` | 仿真/从站 | Modbus TCP/RTU/ASCII、DLMS/COSEM、S7comm | — |  |
| `SmallRob/PLC-CommunTools` | 协议库 | Modbus TCP/RTU/ASCII、MQTT、OPC UA Client(None/None) | — | 协议库（Modbus/OPC UA/MQTT） |
| `st-one-io/node-red-contrib-s7` | 协议库 | S7comm | — | S7 Node-RED 节点 |
| `ted314/softPLC_IDE` | IDE/工具 | — | — | PLC IDE，无独立南向驱动 |
| `ThingsGateway/ThingsGateway` | 网关/采集 | OPC UA Client(None/None)、DL/T 645、Modbus TCP/RTU/ASCII、S7comm、MQTT | OPC DA |  |
| `thomas-v2/S7CommPlusDriver` | 协议库 | S7comm | S7comm Plus(S7Plus) |  |
| `ucsballen/omron-eip` | 协议库 | EtherNet/IP 显式 | — | Omron EIP 库（对应项目 enip） |
| `wanliofficial/CanKit` | 协议库 | — | CANopen/CAN |  |
| `wanliofficial/data-collection-service` | 网关/采集 | Modbus TCP/RTU/ASCII、OPC UA Client(None/None)、IEC 101/104、IEC 61850 MMS、MQTT、CoAP、SNMP、S7comm、HTTP、custom | — |  |
| `wanliofficial/factoryforge` | 仿真/从站 | OPC UA Client(None/None)、Delta、Modbus TCP/RTU/ASCII | — |  |
| `wanliofficial/IEC104` | 协议库 | IEC 101/104 | — |  |
| `wanliofficial/Indu-core-win-winforms` | 网关/采集 | Modbus TCP/RTU/ASCII、FINS、EtherNet/IP 显式、S7comm | — |  |
| `wanliofficial/industrial-iogateway` | 网关/采集 | BACnet/IP、Modbus TCP/RTU/ASCII、FINS、IEC 101/104、IEC 61850 MMS、MQTT、EtherNet/IP 显式、MC 3E/4E/ASCII、S7comm | — |  |
| `wanliofficial/Industrial_Gateway` | 网关/采集 | Modbus TCP/RTU/ASCII、MQTT | — |  |
| `wanliofficial/ipc.gateway` | 网关/采集 | EtherNet/IP 显式、DNP3、SNMP、CJ/T 188、DL/T 645、Modbus TCP/RTU/ASCII、OPC UA Client(None/None)、ADS/AMS、BACnet/IP、MC 3E/4E/ASCII、MQTT、FINS、S7comm、Sparkplug B | CANopen/CAN、MC 1E/串口、OPC DA |  |
| `wanliofficial/ProtoForge` | 仿真/从站 | BACnet/IP、CJ/T 188、CoAP、DL/T 645、EtherNet/IP 显式、FINS、IEC 101/104、IEC 61850 MMS、MC 3E/4E/ASCII、Mewtocol、Modbus TCP/RTU/ASCII、MQTT、MTConnect、OPC UA Client(None/None)、S7comm、Toledo、HTTP、custom | EtherCAT、GB/T 28181、OPC DA、PROFINET IO、S7comm Plus(S7Plus)、DDS、FANUC FOCAS |  |
| `wanliofficial/s7-comm-plus-driver` | 协议库 | S7comm | S7comm Plus(S7Plus) |  |
| `wanliofficial/s7connector` | 协议库 | S7comm | — | S7 库（对应项目 s7） |
| `wanliofficial/ua-protocol-bridge` | 网关/采集 | OPC UA Client(None/None)、BACnet/IP、ADS/AMS、IEC 61850 MMS、MC 3E/4E/ASCII、Modbus TCP/RTU/ASCII、EtherNet/IP 显式、S7comm | IEC 61850 GOOSE/SV、OPC DA |  |
| `wanliofficial/wlinker-driver` | 其他 | BACnet/IP、CoAP、Modbus TCP/RTU/ASCII、OPC UA Client(None/None) | — |  |
| `wanwuliandong/plc-data-collector` | 网关/采集 | Modbus TCP/RTU/ASCII、S7comm、EtherNet/IP 显式、FINS、MC 3E/4E/ASCII、BACnet/IP、CoAP、DNP3、IEC 101/104、MQTT、OPC UA Client(None/None) | 汇川 HCP |  |
| `wanwuliandong/plc-forge` | IDE/工具 | — | — | 空壳/文档，无驱动 |
| `xhubobo/S7PlcDataManager` | 协议库 | S7comm | — | S7 采集工具（对应项目 s7） |
| `xingshuang/iot-communication` | 协议库 | Modbus TCP/RTU/ASCII、MC 3E/4E/ASCII、S7comm、SL 651 | — |  |
| `xingshuangs/iot-communication` | 协议库 | Modbus TCP/RTU/ASCII、MC 3E/4E/ASCII、S7comm、SL 651 | — |  |
| `xuejiazhi/iotClient` | 协议库 | Modbus TCP/RTU/ASCII、BACnet/IP | — |  |
| `ywq909044315/S7CommPlusDriverNew` | 协议库 | S7comm | S7comm Plus(S7Plus) |  |
| `Zero_0002/custom-communication-library` | 协议库 | MC 3E/4E/ASCII、Modbus TCP/RTU/ASCII、MQTT、EtherNet/IP 显式、FINS、S7comm、SECS/GEM | — | 协议库（Modbus/FINS/MC/S7/SECS/MQTT） |
| `zgwit/go-plc` | 协议库 | Delta、Facon/Fatek、Keyence、MC 3E/4E/ASCII、Modbus TCP/RTU/ASCII、EtherNet/IP 显式、FINS、Mewtocol | — | 协议库（Modbus/MC/FINS/EIP/Fatek/Keyence/Mewtocol/Delta） |
| `zhaopeiym/IoTClient` | 协议库 | Modbus TCP/RTU/ASCII、BACnet/IP | — |  |
| `zhbdream/indugate-gateway` | 网关/采集 | BACnet/IP、Modbus TCP/RTU/ASCII、MQTT、OPC UA Client(None/None)、S7comm | — | 网关（Modbus/S7/OPC UA/BACnet/MQTT） |
| `zhnagww/run-plc` | 网关/采集 | Modbus TCP/RTU/ASCII | — |  |

> **方向说明**：MQTT、Sparkplug B、CoAP、HTTP、SNMP 在部分仓库里只作北向（上报/被调），本表仍列出，因为本项目有对应的南向入口；但它们不作为这些仓库“南向已覆盖”的强证据。`Azure-Samples/iot-edge-opc-plc` 是 OPC UA **Server** 示例，已按北向排除。

## 5. 重点判断

### 5.1 缺口最大的仓库

| 仓库 | 主要缺口 |
|---|---|
| `18354356258/NeoIndustrial`（与 `agentthink/twin-data-collector` 同源） | OPC DA、OPC UA PubSub、PROFINET、PROFIBUS、CC-Link、DALI、DeviceNet、HART-IP、LonWorks、FANUC FOCAS、CODESYS、Haas、Heidenhain、Mazak、Siemens 840D/LSV2、MC 1E/FX 串口 |
| `wanliofficial/ProtoForge`（与 `agentthink/sim-foundry` 同源） | OPC DA、PROFINET、EtherCAT、FANUC FOCAS、S7Plus、GB/T 28181、DDS |
| `dc66668888/edge-lite-gateway` | OPC DA、EtherCAT、PROFINET、ONVIF、FANUC FOCAS |
| `apache/plc4x` | CANopen/CAN、PROFINET、DF1、C-Bus、Firmata、UMAS |
| `anviod/edgeCore` | EtherCAT、PROFINET |
| `wanliofficial/ipc.gateway`（与 `LiuYGG/ipc.gateway` 同源） | OPC DA、CANopen、MC 1E/串口 |
| `injoyai/protocol` | CAN、PROFIBUS |
| `ThingsGateway/ThingsGateway` | OPC DA |
| `wanwuliandong/plc-data-collector` | 汇川 HCP |
| `arslnakin/IIoT-Reciever-Tool` | Euromap 63、LSV2 |

### 5.2 基本“全绿”的仓库

`wanliofficial/industrial-iogateway`、`wanliofficial/data-collection-service`、`xingshuang/iot-communication`、`anviod/edgeCore`（除 EtherCAT/PROFINET）、`ThingsGateway/ThingsGateway`（除 OPC DA）、`injoyai/protocol`（除 CAN/PROFIBUS）等，其用到的南向协议在本项目都有对应驱动。

### 5.3 方言/角色边界

| 边界 | 本项目现状 | 仓库证据 |
|---|---|---|
| S7comm Plus | 只做经典 S7comm | ProtoForge、s7-comm-plus-driver、S7CommPlusDriver、S7CommPlusDriverNew |
| MC 1E / 串口 | 只做 3E/4E/ASCII | ipc.gateway、NeoIndustrial |
| EtherNet/IP 隐式 I/O | 只做 CIP 显式报文 | OpENer（adapter 栈） |
| IEC 61850 GOOSE/SV | 只做 MMS 读写/浏览 | ua-protocol-bridge（GooseSubscriber / SampledValuesSubscriber） |
| OPC UA 安全策略 | 只做 None/None + 匿名 | 多数 OPC UA 仓库 |

## 6. 补齐优先级与落地方式

> 优先级只表示「现场存量 / 需求强度」，**不改变核心边界**：需要专用硬件或实时栈的协议不进核心，统一由 `ext` 通道或合作方驱动承载。

| 优先级 | 协议 | 落地方式 |
|---|---|---|
| **P1** | OPC DA、PROFINET、EtherCAT、CANopen/CAN、S7Plus | 现场存量最大。OPC DA 走 ADR-0014 的 Windows 桥接进程；PROFINET/EtherCAT/CANopen 走合作方驱动；S7Plus 需 TLS 1.3 + 厂商私有校验，补齐独立实现后再评估 |
| **P2** | PROFIBUS、CC-Link、DeviceNet、HART-IP、DALI、LonWorks | 行业刚需，但依赖专用硬件 / 厂商授权；以 `ext` 驱动或现场网关转 Modbus/OPC UA 承载 |
| **P3** | DF1、C-Bus、Firmata、UMAS、POWERLINK、OPC UA PubSub、CODESYS、FANUC FOCAS、CNC 厂商（Haas/Heidenhain/Mazak/840D）、ONVIF、DDS、GB/T 28181、Euromap | 低频或厂商绑定。先补齐文档与证据，确有项目时走 `ext`；OPC UA PubSub 可复用现有 OPC UA 栈，优先级可提前 |
| **不进核心** | PROFINET、EtherCAT、PROFIBUS、CANopen 等需专用硬件或实时栈的协议 | 保持「明确不做」，避免「读到合法但错误的值」；由 `ext` / 合作方驱动承载 |

### 6.1 三条硬边界

1. **核心只做「零 CGO、纯 Go、可交叉编译」的协议**。COM/DCOM（OPC DA）、厂商 SDK（FOCAS/Euromap/CNC）、实时以太网栈（PROFINET/EtherCAT/PROFIBUS/CANopen）一律不进核心。
2. **同名协议按方言/角色分级**。S7comm ≠ S7Plus，MC 3E/4E/ASCII ≠ 1E/串口，EtherNet/IP 显式报文 ≠ 隐式 I/O，IEC 61850 MMS ≠ GOOSE/SV；未覆盖的方言在文档里单列，不并入「已支持」。
3. **安全策略不静默降级**。OPC UA 只做 None/None + 匿名；需要签名/加密时显式失败或走 `ext`，不假装支持。

## 7. 未获取的 19 个仓库

| 仓库 | 是否有等价物已覆盖 |
|---|---|
| `FreePLC/FreePLC_IDE` | 无（IDE，协议价值低） |
| `wanliofficial/ipc.avalonia` | 有：LiuYGG/ipc.avalonia |
| `wanliofficial/ipc.winform` | 有：LiuYGG/ipc.winform |
| `agentthink/plc-mcp-hub` | 无 |
| `agentthink/industrial-iogateway` | 有：wanliofficial/industrial-iogateway |
| `agentthink/inducore-scada` | 无 |
| `malgaroshy-maker/Farm-PLC-smart-sys` | 无 |
| `agentthink/ipc-edge` | 无 |
| `wynn2025/csharp-industrial-hmi-s7` | 无 |
| `malgaroshy-maker/factoryforge` | 有：wanliofficial/factoryforge |
| `drusteeby/DruOPC` | 无（OPC 相关，建议补） |
| `agentthink/plc-data-collector` | 有：wanwuliandong/plc-data-collector |
| `Open-Industry-Project/Open-Industry-Project` | 无 |
| `HslCommunication-Community/HslCommunication-Community` | 无（协议库，建议补） |
| `bubaishaolong/webman_iot` | 无 |
| `HslCommunication-Community/HslCommunication-Backup` | 无（同上） |
| `souten/ProtoForge` | 有：wanliofficial/ProtoForge |
| `600888/ems_simulate` | 无（仿真器，价值低） |
| `xeden3/LECPServer` | 无（PLC 服务端，协议价值待核实） |

> 真正无法核实且可能与协议相关：**HslCommunication（两个镜像）、DruOPC、Open-Industry-Project、Farm-PLC-smart-sys、csharp-industrial-hmi-s7、ipc-edge、inducore-scada、plc-mcp-hub、webman_iot**。其中 HslCommunication 覆盖大量厂商方言，若要求“全量核实”，建议单独补。

## 8. 复核方法

1. URL 去重后逐个在 `/home/wanli/workspace` 与 `/media/wanli/WD_SSD1/toshiba/workbench/cloud` 查找；缺失的用 `git clone --depth 1` 克隆到 `scan-2026-12/<org>__<repo>`。
2. 先做**目录/模块扫描**（`dir_result.json`），再做**内容关键词扫描**（`scan_result.json`）交叉印证；关键词误报（`RabbitMQ→ABB`、`chart→HART`、`recipe→CIP`、`guarded→UA`）逐仓库剔除。
3. 对重点网关（ThingsGateway、edgeCore、ipc.gateway、ProtoForge、industrial-iogateway、NeoIndustrial、edge-lite、injoyai、plc4x）逐目录核对驱动文件/协议模块。
4. 以 `internal/driver/` 的 43 个注册驱动为基线判定“已支持/未支持”。

原始产物：`/tmp/opencode/dir_result.json`、`scan_result.json`、`scan_targets.txt`、`scan_missing.txt`、`repos.txt`。

> **补充视角（2026-12-12）**：商业网关 [ThingsGateway](https://runtime.thingsgateway.cn/docs/)「PLC 与控制器」章节的逐条对照见 `06-thingsgateway-plc-coverage.md`，及两份协议深研 `thingsgateway-plc-deepdive-rockwell.md` / `thingsgateway-plc-deepdive-lsge-yokogawa.md`。其中把 DF1/PCCC 标为「有公开一手规范、可重开评估」（见 `06` §4）。
