# Snet 框架集成可行性评估

> 评估对象：`docs.snet.cn`（Snet 工业通信框架，MIT，47+ NuGet 包 / 35+ 协议 / 目标 .NET 10）。
> 结论先行：**「直接集成」不可行，必须写适配器；只有在「需要 Snet 独有协议」时才划算。**
>
> **落地状态（1c）**：本评估促成的路线是「不复用 Snet NuGet，而是自建一套等价的 `IDaq` 体系」。
> 子项目 1c 已删除 `Uic.Driver` 的旧抽象（`IDriver`/`IConn`/`ISubscriptionConn`/`OpenContext`/
> `DriverRegistry`/`Capabilities`/`ConfigField` 等），引擎改为经 `IDaqFactory` 工厂表拿到 `IDaq`，
> 由 `DaqSession` 适配到调度器。下文第 1 节描述的是**迁移前**的两套模型差异，保留作决策依据；
> 当前形态见 `architecture.md` 与 `implementation-notes.md`。

## 1. 两套驱动模型对不上的地方

当前网关的驱动抽象（`Uic.Driver`）与 Snet 的 `DaqAbstract`/`IDaq` 是两套并行世界：

| 维度 | 当前 `Uic.Driver` | Snet |
|---|---|---|
| 接口 | `IDriver`/`IConn`：`Open→Probe/Read/Write`，另 `ISubscriptionConn` 推送 | `DaqAbstract<O,D>`/`IDaq`：`On/Off/Read/Write/Subscribe` + 8 个抽象方法 |
| 生命周期 | 每设备一个 actor，调度器保证串行调用 | 全局 `InstanceAsync(config)` 单例 + `AssemblyLoadContext` 热重载 |
| 地址模型 | `Address`（register/symbol/object/file 四类 + `ByteOrder`+`Length`+`Count`） | `Address(AddressDetails)`：addressName + `DataType` + length + `EncodingType` |
| 能力声明 | `Capabilities` 八项四态（前端渲染徽标 + 测试断言） | 无，扁平的 `OperateResult` |
| 数据形态 | `RawSample`（值+质量+设备时标）、`WriteCommand`（原始寄存器值，scale/offset 在调度器） | `OperateResult` + `(object, EncodingType?)` 字典 |
| 错误分类 | `ErrorKind` 八态 → `QualityMap` → 质量码 | Snet 自己的 `OperateResult` |

要接进来必须写**适配器**：把 `IDriver`/`IConn` 实现成壳，内部委托 Snet 的 `IDaq`，再翻译地址、能力、错误、数据形态。这不是「引入库」，是「为每个要用的协议写一个桥接驱动」。

## 2. 现有能力基线（9 个驱动）

| 驱动 Id | 角色 | 传输 | `addressName` 形态 | 说明 |
|---|---|---|---|---|
| `modbus-tcp` | Master | tcp | register, file | 自研，黄金帧 + 内置从站回环验证 |
| `modbus-rtu` | Master | serial | register, file | 同上 |
| `modbus-ascii` | Master | serial | register, file | 同上 |
| `s7` | Master | tcp | register（symbol 部分） | 自研，符号寻址 0xB2 / S7Plus / TPDU 切片，明确不支持 S7-300/400 |
| `mitsubishi-mc-3e` | Master | tcp | register（软元件名） | 自研，3E 二进制帧；字/位软元件批量读写 + `D:n.bit`，黄金帧 + 内置从站回环 |
| `bacnet` | Master | udp | object | 自研，16 黄金帧 + 主站↔内置从站回环 |
| `opcua` | Master + Server | tcp | symbol | 南向客户端用官方栈；北向服务端暴露为北向通道 |
| `mqtt` | Master（南向） | tcp | symbol | 主题过滤器 + JSON 字段提取 |
| `virtual` | Both | none | register, symbol | 波形模拟 |

**关键**：Modbus / S7 / MC 3E / BACnet 是自研、逐字节黄金帧验证过的。这四块和 Snet **直接重叠**，没有理由换——Snet 不会比你的验证更可信。

## 3. Snet 全协议清单 vs 你的缺口

### 3.1 与现有实现重叠（不建议换）

| Snet 包 | 与你现有 | 结论 |
|---|---|---|
| `Snet.Modbus` | modbus-tcp/rtu/ascii | 重叠，保留自研 |
| `Snet.Siemens` | s7 | 重叠，保留自研（且你已明确不做 S7-300/400） |
| `Snet.Opc` | opcua | 重叠，你南向已用官方栈 |

### 3.2 真正的增量（值得桥接的部分）

| Snet 包 | 协议 | 你当前 | 桥接难度 |
|---|---|---|---|
| `Snet.Mitsubishi` | 三菱 MC/FX/A1E/A3C/A4C/CIP（16 变体） | 已自研 3E（Q/L 字/位批量读写） | 低：只剩 UDP/4E、FX 串行与 A1E/A3C/A4C 等老变体，按需再补 |
| `Snet.Omron` | 欧姆龙 FINS/CIP/HostLink/CMode（8 变体） | 无 | 中 |
| `Snet.AllenBradley` | AB CIP/PCCC/SLC/DF1/Micro800 | 无 | 中 |
| `Snet.Keyence` | 基恩士 MC/KV Nano | 无 | 中 |
| `Snet.Inovance` | 汇川 | 无 | 中 |
| `Snet.Delta` | 台达 | 无 | 中 |
| `Snet.XinJE` | 信捷 | 无 | 中 |
| `Snet.Fatek` | 永宏 | 无 | 中 |
| `Snet.Beckhoff` | 倍福 ADS | 无 | 中 |
| `Snet.GE` | GE SRTP | 无 | 中 |
| `Snet.Fuji` | 富士 | 无 | 中 |
| 其余日系/国产（Yaskawa/Yokogawa/Panasonic/Fatek/Vigor/WeCon/MegMeet 等） | 各异 | 无 | 中 |
| `Snet.Driver` 内仪表：DLT645/698、CJT188、IEC104、DTSU6606 | 电表/水表/电力远动 | 无 | 中-高（与 PLC 模型差异大） |
| `Snet.Fanuc` | 发那科机器人 FOCAS2 | 无 | 中 |
| `Snet.Turck` | 图尔克 I/O | 无 | 中 |
| `Snet.PQDIF` | 电力规约取证 | 无 | 高 |

表中 `Snet.Mitsubishi` 一行已不再是增量：3E 变体已自研落地（见 §2、§3.3），保留该行只为
说明它还剩哪些变体没做。

### 3.3 你已有、Snet 没有或弱的

- **BACnet/IP**：Snet 清单里没有 BACnet 驱动。你有，且黄金帧验证过。
- **三菱 MC 3E**：Snet 有 16 个三菱变体，但你的 3E 是自研、黄金帧 + 主站↔从站回环验证过的，
  且只有一条干净路径（不做 FX 串行/A1E 老变体）。要换等于把一个验证过的实现退回黑盒。
- **MQTT 南向**（主题过滤 + JSON 字段提取）：Snet 的 `Snet.Mqtt` 是完整 broker，模型完全不同。
- **内置从站 / 模拟器**：你有 `virtual` 驱动 + Modbus/S7/MC 3E/BACnet 内置从站用于回环测试。Snet 有 `Sim` 虚拟地址，但形态不同。

## 4. 三条集成路径对比

| | 方案 A：适配器桥接 | 方案 B：进程/ALC 隔离 | 方案 C：不引入 |
|---|---|---|---|
| 做法 | 为需要的每个 Snet 协议写 `IDaqFactory` 壳，内部委托 Snet 的 `IDaq` | Snet 驱动跑独立进程，IPC 对接 | 维持现状 / 按需自研 |
| 改动面 | 引擎/北向/outbox/配置**全不动** | 加一层 IPC 服务，改动面最大 | 零 |
| 运行时污染 | ⚠️ 引入 `Snet.Core`（自带 WebAPI 宿主/Serilog/事件总线/缓存/插件系统），与现有 outbox/metrics/日志/调度器**重叠** | ✅ 隔离干净 | ✅ 无 |
| 丢失的验证 | 现有黄金帧验证保留（自研协议不动），但 Snet 侧只能靠它的 `Sim` 冒烟，拿不到逐字节黄金帧 | 同左 | ✅ 全保留 |
| 工作量/协议 | 中：`addressName` → Snet `Address` 翻译 + `OperateResult` → 质量码 + 生命周期适配（1c 已删能力四态，无需再映射） | 一次性 IPC 框架 + 每协议适配 | 每协议自研，高 |
| 热重载 | Snet 的 `AssemblyLoadContext` 热重载你用不上（你已有配置热更新 + actor 重启） | 同左 | — |

## 5. 关键判断点

1. **协议清单重叠度**：缺的仍主要是 Snet 独有的日系-国产 PLC（FINS/EtherNet-IP 等）+ 仪表规约 → 桥接有意义；MC 3E 已自研补齐，剩下的重叠协议再桥接就没意义了。
2. **`Snet.Core` 运行时成本**：它自带 WebAPI 宿主，而你自己就是 WebAPI，这是最刺眼的重叠点。方案 B 能规避但工作量翻倍。版本强约束（所有包同主版本，混用 `MissingMethodException`），升级节奏由它定。
3. **验证哲学倒退**：Snet 是黑盒第三方，只能靠它自己的 `Sim` 冒烟，拿不到你习惯的逐字节黄金帧。

## 6. 倾向（未动手，供决策）

- **缺几个特定 PLC 厂商协议** → 走**方案 A 适配器**，只桥接缺的那几个；`Snet.Core` 的 WebAPI 宿主副作用要先做 PoC 验证它会不会抢占端口/抢日志。
- **缺的是仪表规约（电表/水表/IEC104）** → 这些和现有 PLC 模型差异最大，更适合**独立微服务**对接，而不是塞进主网关驱动层。
- **缺 1–3 个协议** → 自研可能比引入 47 包框架 + 写适配器 + 收拾运行时冲突更省。MC 3E 就是
  现成证据：一个变体从编解码、驱动到内置从站与 17 条回环，全程可逐字节验证，没有引入任何外部运行时。
- **只是想要「统一驱动框架」理念** → 1c 之后你的 `IDaq`/`DaqSession`/`addressName` **已经是**一套统一抽象（而且就是 Snet 形状的），Snet 的 `DaqAbstract` 不会让你更统一，只会是第二套。

## 7. 建议的下一步（二选一，都还不动代码）

1. **PoC 骨架**：挑一个你确实缺的协议（如 `Snet.Omron` 的 FINS，或 `Snet.Driver` 里的电表规约 DLT645/CJT188），写一个适配器骨架，落实地址/能力/错误三处翻译点 + `Snet.Core` 副作用实测，直观看到工作量。**不要再用 `Snet.Mitsubishi` 当例子**——MC 3E 已自研落地并有用例覆盖，它恰好证明了「自研一个变体」比桥接一个 47 包框架更可控；剩余缺口是 FINS、EtherNet/IP、仪表规约这些。
2. **先定清单**：先明确你到底缺哪几个协议，用第 3 节的增量表对齐，再决定 A/B/C。
