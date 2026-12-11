# ADR-0016｜EtherNet/IP 结构体（UDT）与标签树能力的范围与来源分级

- **状态**：已接受（Accepted，2026-12-11）
- **决策日期**：2026-12-11
- **决策者**：架构组
- **影响范围**：`internal/codec/enip`（`identity.go`/`codes.go`/`symbols.go`/`template.go`）、`internal/driver/enip`、`internal/sim/enip`、`internal/enipacd`、`cmd/uic`（`enipread -info/-browse`、`enip-acd`）；`docs/03-product/04-driver-sdk-spec.md` §3.10.7.9/§3.10.7.10、`docs/todo.md`、`CHANGELOG.md`
- **相关文档**：ADR-0010（C 档诚实纪律：金帧只引用厂商手册，回环只证自洽）、`docs/03-product/04-driver-sdk-spec.md` §3.10.7.9（能力边界「刻意不做」）、`docs/todo.md` 第二节（五项差距）、`docs/02-synthesis/03-gap-analysis.md` G4（统一数据模型）

---

## 1. 决策摘要

1. 用户要求按公众号文章（Rockwell `AllenBradleyEipDriver`，C#）与 Gitee 仓库补齐 EtherNet/IP 的五项能力：① 结构体/UDT ② 在线/离线标签树 ③ 连接健壮性 ④ 设备信息友好化 ⑤ LargeForwardOpen 回退。
2. 文章/Gitee 是**作者的真机观察 + 自研实现（二手归纳）**，不是 ODVA 规范或 Rockwell 手册原样示例。按 ADR-0010 纪律，新增帧一律**分级标注**：A 档（厂商手册逐字节示例）可称金帧；B 档（文章完整 hex + 开源交叉印证）可写金帧但标「未经本环境真机」；C 档（仅字段描述）只写「codec 自洽」；D 档（无帧细节）不写 codec、不编造。
3. 本轮落地：③⑤ 是 A 档（复用既有金帧与调度器）；④ 与在线 Browse 是 C 档（codec 自洽、未经真机、不标 ✅）；`.acd` 离线解析是 D/C 档（启发式、合成夹具、不标 ✅）；UDT/Template Object 是 C 档**最小子集**（整块结构 bytes 读取，不展开成员）。
4. **不改 `driver.Conn` 接口**、`Browse`/`StructTypes` 能力位保持 `CapUnsupported`（与 IEC61850 包级 Browse 一致）。UDT 的**成员级寻址**（点位点 `.Member` → 改 `model.Address`/`Value`）不在本轮实现，列为后续增强。

一句话理由：

> 五项差距里，能复用现成设施且零契约风险的先做（回退/健壮性/设备信息）；需要解开「刻意不做」边界且缺一手规范的（UDT 成员级寻址、`.acd` 真机级解析）只做自洽子集并诚实标注，避免用「假验证」污染金帧纪律与 SDK 边界。

---

## 2. 背景与约束

| 约束 | 来源 | 对本决策的约束 |
|---|---|---|
| 金帧只引用厂商手册，回环只证自洽，不标 ✅ 除非真机 | ADR-0010、SDK 规范 `:1975` | 文章/Gitee 为二手来源；新增 Identity/Symbol/Template 帧一律 C 档自洽标注 |
| SDK 规范把「结构体/数组自动展开」「符号浏览」列为刻意不做 | SDK 规范 §3.10.7.9 `:1970-1977` | 本轮以**包级自检入口**形式提供 Browse，不改能力位；UDT 只做整块读取，不展开成员 |
| `driver.Conn` 只有 Probe/Read/Write/Close | `internal/driver/driver.go:168-173` | Browse/DeviceInfo 走包级函数 + CLI 局部接口，沿用 IEC61850/ADS 范式 |
| 模型 Address/Value 为扁平/标量 | `model.go:163-223`/`:438-449` | UDT 成员级寻址需改 model，牵一发动全身，列为后续 |
| 大规模重连/退避由调度器负责 | `scheduler.go:519`/`collector.go:295` | 驱动内只补序号校验、有界发前排空、LargeForwardOpen 回退，不自建保活线程 |
| 零 CGO / 零第三方依赖 | ADR-0001 | `.acd` 解析只用标准库 `compress/gzip`/`encoding/xml`/`encoding/binary` |

---

## 3. 决策

### 3.1 已落地（本轮）

| 能力 | 做法 | 来源级别 | 验收 |
|---|---|---|---|
| ⑤ LargeForwardOpen 回退 | `labels.forwardOpen=large` 先试 0x5B，0x08/0x14 被拒后 sticky 降级 0x54；默认 standard 零行为变化 | A 档（0x54/0x5B 金帧已存在） | `TestForwardOpenLargeFallbackToStandard` + 变异 V1 |
| ③ 连接健壮性 | SendUnitData 序号校验（gotSeq=0 放行，非零不符报点级 ErrProtocol）+ 仅 stale 时发前有界排空 | A 档（SendUnitData 金帧已有） | `TestSequenceMismatchMarksPointBad`/`TestStaleResponseDrainedBeforeWrite` + V2/V3 |
| ④ 设备信息 | Identity Object 属性解析 + CIP vendor/product code 表 + RSLinx 风格描述 + `enipread -info` | C 档 | identity 自洽用例 + V4/V5 |
| ② 在线标签树 | Symbol Object 0x6B/0x55 分包枚举 + 包级 `Browse` + `enipread -browse`；External Access=None 列出并标注 | C 档 | symbols 自洽用例 + Browse 全量/过滤/stall + V6/V7 |
| ② 离线 `.acd` | `internal/enipacd` 启发式解析尾部文件表 + TagInfo.XML；`uic enip-acd` | D/C 档（合成夹具） | 合成夹具解析 + 垃圾输入报错 |
| ① UDT 最小子集 | Template Object 0x6C 模板解析 + 句柄三级解析 + 对齐填充 + BOOL 打包 + STRING 特判；**整块 bytes 读取**，不展开成员 | C 档 | template 自洽用例 + 整块读写回环 |

### 3.2 明确不做（本轮）

- UDT **成员级寻址**（`Tag.Member` → `model.Address` 新字段 + `model.Value` 结构值）：牵动点表规划/conformance/示例/前端全链路，且缺真机验证，列为后续 ADR。
- `.acd` 的**真机级完整保真**（UDT 递归展开、预定义类型 100+、在线/离线逐符号 diff 785 项）：无一手样本，本轮只做符号清单级。
- 隐式 I/O（UDP 2222）、对象/属性寻址写路径：维持 SDK 规范 §3.10.7.9 边界。

---

## 4. 来源分级（强制）

| 级别 | 定义 | 本轮映射 |
|---|---|---|
| A | 厂商手册/ODVA 逐字节示例 | ⑤ 回退、③ 序号（复用既有金帧） |
| B | 文章完整真机 hex + 开源交叉印证 | 无（文章未给出可直接照搬的完整 hex） |
| C | 仅字段描述/通用约定 | ④ Identity、② 在线 Browse、① Template：只写 codec 自洽用例，标「未经真机、不标 ✅」 |
| D | 无帧细节 | `.acd`：启发式 + 合成夹具，标「不代表真实工程文件」 |

每条新金帧首行注释写明来源与等级；CHANGELOG 中 C/D 档统一「⚠️ 回环自洽、未经真机、不标 ✅」。

---

## 5. 后果与后续

- 五项能力以「最低诚实成本」补齐：生产采集路径（Read/Write）行为不变；新增的自检入口（`-info`/`-browse`/`enip-acd`）不改变能力位、不进 Conn。
- UDT 成员级寻址与 `.acd` 真机级保真需要一手规范或真机样本才能升级为「已验证」，届时需新开 ADR 并改 model。
- 文档：SDK 规范 §3.10.7.9 加脚注说明「包级 Browse / 整块结构读取为自检入口、非采集路径、实验性」；`docs/todo.md` 第二节差距表更新状态；CHANGELOG `[Unreleased]` 登记各项与变异体统计。
