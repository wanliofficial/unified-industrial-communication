# R3 子轮 3a 实现计划：A 档可验证 serial codec —— 汇川 Computer Link + 丰炜 Vigor

**Goal：** 为本仓库第一个「新写 codec」轮次的 R3 交付 **A 档两个可验证协议**：汇川 Computer Link（FX Links ASCII 帧）与丰炜 Vigor（二进制 / DLE 转义 / BCD 倒序 / BCC）。各含 codec 纯函数 + driver + 内置从站 + 自检 CLI + 金帧 + 回环 + 变异体，标「✅ 已验证」。B 档（信捷 InternalNet / 汇川 EasyNet，逆向）留 3b；C 档（维控 WECON 私有，缺一手来源）留 3c。

**Architecture：** 参照 `codec/mewtocol` + `driver/mewtocol` + `sim/mewtocol` 的 serial-codec 分层。codec 包是纯函数（`Build*`/`Parse*`/`FrameLen`/校验和），不建连接；driver 包负责事务（drain + 锁 + 超时 + 校验 + 错误分类 + span 切分），委托 codec 编解码，走 `internal/driver/link`（serial 或串口服务器 TCP 透传）；sim 包是内置从站，镜像 codec 帧格式；CLI 提供 `uic inovancelinkread` / `uic vigorread` 现场自检。

**技术栈：** Go，零 CGO，零第三方依赖。`-race` 用 `CGO_ENABLED=1`，build/vet 用 `CGO_ENABLED=0`。Go 工具链 `export PATH=/home/wanli/Development/go1.26.10/bin:$PATH`，race 用 `TMPDIR=/tmp/opencode`。

**依据：** ADR-0009（设计 + 帧事实，本次已查证一手来源）。参照已交付的 `internal/codec/mewtocol/*`、`internal/driver/mewtocol/*`、`internal/sim/mewtocol/*` 结构与 `docs/superpowers/plans/2026-12-05-*-modbus-driver.md`。

---

## 诚实边界（本子轮）

- 两个协议均为 **serial**（RS-232/485），汇川 CL 9600-8-N-1（或 7E）、丰炜 Vigor 19200-8-N-1。出厂参数写进 driver 默认值，可经配置覆盖。
- 金帧断言基于 ADR-0009 §3.1/§3.2 查证的帧格式；**SUM 累加范围（CL）、DLE/BCD/BCC（Vigor）的每一个坑都在 codec 注释里点明**，并有对应金帧/变异体守护。
- 回环是「主站读内置从站」，证 codec 编解码自洽 + driver 事务正确；不替代真机。README/CHANGELOG 标「✅ 已验证（金帧 + 回环）」。

---

## 文件地图

| 文件 | 职责 | 动作 |
|---|---|---|
| `internal/codec/inovancelink/inovancelink.go` | 汇川 CL 纯函数编解码（STX/CMD/ADDR/LEN/DATA/ETX/SUM） | 新建 |
| `internal/codec/inovancelink/inovancelink_test.go` | 金帧 + 变异体 + FrameLen | 新建 |
| `internal/driver/inovancelink/driver.go` | `Driver` + `Conn`（事务/错误分类/span 切分） | 新建 |
| `internal/driver/inovancelink/driver_test.go` | Meta / dispatch / 地址翻译 | 新建 |
| `internal/sim/inovancelink/server.go` (+test) | 汇川 CL 内置从站（镜像帧格式）+ 回环 | 新建 |
| `internal/codec/vigor/vigor.go` | 丰炜 Vigor 纯函数（DLE 转义 / BCD 倒序 / BCC / 命令区） | 新建 |
| `internal/codec/vigor/vigor_test.go` | 金帧（含 D10 叠转义、D100 倒序、错 BCC）+ 变异体 | 新建 |
| `internal/driver/vigor/driver.go` | `Driver` + `Conn` | 新建 |
| `internal/driver/vigor/driver_test.go` | Meta / dispatch / 地址翻译 | 新建 |
| `internal/sim/vigor/server.go` (+test) | 丰炜 Vigor 内置从站 + 回环 | 新建 |
| `cmd/uic/inovancelinkread.go` | 汇川 CL 自检 CLI | 新建 |
| `cmd/uic/vigorread.go` | 丰炜 Vigor 自检 CLI | 新建 |
| `internal/runtime/runtime.go` | `RegisterBuiltins` 注册两驱动 | 改 |
| `internal/runtime/inovancelink_register_test.go` + `vigor_register_test.go` | 注册冒烟 | 新建 |
| `README.md` | 品牌表汇川/丰炜行（新行或 ✅） | 改 |
| `CHANGELOG.md` | 记录（引用 ADR-0009） | 改 |

> 每个 Task 独立 TDD + 变异体 + 收尾小仪式，Conventional Commits 提交，**一个 Task 一次提交**。两条 codec 轨（CL / Vigor）相互独立，可交错。

---

## Task 1: 汇川 Computer Link codec（inovancelink.go）

纯函数编解码，参照 `codec/mewtocol`。帧形（ADR-0009 §3.1，FX-Links，逐字节算术可复算）：

```
请求: ENQ(0x05) 站号(2) FF(2) 命令(2字母) 延时(1) 首软元件(字母+数字) 数量(2hex) SUM(2hex)
应答: STX(0x02) 站号(2) FF(2) 数据(每字4hex) ETX(0x03) SUM(2hex)
```

- **常量**：`ENQ=0x05`、`STX=0x02`、`ETX=0x03`；命令字母 `BR`/`WR`/`BW`/`WW`（`BT` 单位读写留注释）。
- **SUM**：请求 = 站号…数量（ENQ 之后、含数量）累加 mod 256 → 2 位大写 hex；应答 = 站号…ETX（STX 之后、含 ETX）累加 mod 256 → 2 位大写 hex。**帧头控制码（ENQ/STX）与 SUM 自身不计入**——与 mewtocol「含头异或」相反，注释点明。金帧：请求 `…33 31`（0x331&0xFF=0x31）、应答 `…43 42`（0x1CB&0xFF=0xCB）。
- **函数**：
  - `BuildReadWords(station, device, addr, count) ([]byte, error)`：组 `WR` 请求（device 为区字母，addr 为零填充十进制数字串，count 帧内 2 位 hex）。
  - `BuildReadBits(...)`（`BR`）/`BuildWriteWords(...)`（`WW`）/`BuildWriteBits(...)`（`BW`）。
  - `ParseResponse(raw []byte) (Response, error)`：校验 STX/ETX/SUM，解析 站号/数据。
  - `FrameLen(buf []byte) (int, bool)`：请求以 ENQ…SUM 定界、应答以 STX…ETX+SUM 定界（扫描 SUM 偏移的 2 字节尾部）；注释说明定界策略。
  - `Response` 类型：`{Station, Data, Raw}`；`DecodeWords(data)` 每字 4 hex 高位在前解成字节。
- **坑注释**：① SUM 不含帧头控制码；② 首软元件是「字母+数字」文本；③ 应答每字 4 hex 高位在前；④ X/Y 八进制语义由用户负责。

**TDD（inovancelink_test.go）：**
- 金帧：请求 `WR D0106 01` 逐字节断言（`05 30 30 46 46 57 52 30 44 30 31 30 36 30 31 33 31`，手算 SUM=0x31）；应答 `STX 00 FF D431 ETX` 用 `ParseResponse` 断言（SUM=0xCB，数据=0xD431）。
- 变异体：错 SUM → `ParseResponse` 返回校验错；截断（无 ETX/SUM）→ `FrameLen` false 或 `ParseResponse` 报错。
- `DecodeWords`：每字 4 hex 高位在前（`D431` → 字节 0xD4,0x31）。

**收尾：** `gofmt -w` + `go vet ./internal/codec/inovancelink/`；变异自检（改 SUM 范围 → 金帧变红，还原）。

---

## Task 2: 汇川 CL driver + sim + 回环（inovancelink）

参照 `driver/mewtocol`（去掉其特有的 T/C/定时器逻辑，CL 只有字/位读写）。

- **driver.go**：
  - `Driver` 持 `serialport.Opener`；`New()`/`NewWithSerial()`。
  - `Meta()`：ID=`inovancelink`，Roles=master，Transports=`serial`+`tcp`（串口服务器透传），AddressKinds=register，Capabilities 按 CL 实际（Read/Write/MultiRead/BitAccess；订阅/浏览/发现 unsupported）。
  - `Open`：`link.Open`（Proto=`inovancelink`，默认端口若 TCP 透传）；校验站号。
  - `conn.Read/Write/Close`；`exchange`（drain + 锁 + 超时 + 写帧 + `NewReader` 收帧 + `ParseResponse` + SUM 校验 + 错误分类）；span 按区（字区/位区）切分。
  - `classify`/`qualityOf`：复用 mewtocol 结构（校验错→可重试协议错；地址越界→地址错）。
  - `ConfigFields`：transport.port/baud/dataBits/parity/stopBits + unitId（站号）。
- **sim/inovancelink/server.go**：内置从站，监听 TCP（供回环走 TCP 透传路径）或内存字节流；镜像 codec 帧：解析请求 → 按预置表回应答（SUM 自洽）。预置 API：`SetHolding(addr, v)`、`SetBit(addr, v)`。
- **server_test.go**：`inovancelink` master 读 sim，各软元件区读到预期值（回环）。

**TDD：** Meta 声明；回环读字 + 读位；错 SUM 应答 → 驱动报可重试协议错。

**收尾：** `gofmt` + `go vet`；回环 `go test -race`；变异自检（改 driver 某区映射 → 回环变红）。

---

## Task 3: 丰炜 Vigor codec（vigor.go）

纯函数编解码，最复杂。帧形（ADR-0009 §3.2）：

```
DLE(0x10) code 命令区(转义后) DLE ETX(0x03) BCC(2位大写hex)
读命令区(10字节定长): 站号 + 长度(恒 07 00) + 命令字 + 软元件码 + 地址(3,BCD 倒序) + 数量(2)
```

- **常量**：`DLE=0x10`、`ETX=0x03`；`code`：请求 `0x02`、应答 `0x06`；命令字 `0x20`读字/`0x21`读位/`0x28`写字/`0x29`写位；软元件码表（X/Y 0x90/0x91、M/S 0x92/0x93、SM 0x94、D/SD/R 0xA0/0xA1/0xA2、T/C 0xA8/0xAC）；错误码 2/6/49。
- **DLE 转义**：命令数据区任意 `0x10` 线上双写 `10 10`，收侧折叠；**帧头那一个 DLE 与帧尾 DLE+ETX 是结构字节不转义**。
- **BCD 倒序地址**：地址 → 6 位十进制串 → 3 字节 BCD → 低字节在前入帧。D100 → `00 01 00`；D10（含 0x10）叠 DLE 转义。
- **BCC**：命令区**转义前**字节和 mod 256 → 2 位大写 hex（帧头尾不计）。
- **函数**：
  - `BuildReadWords(station, elem, addr, count)` / `BuildReadBits(...)` / `BuildWriteWords(...)` / `BuildWriteBits(...)`：组请求帧（转义 + BCC + 定界）。
  - `escape(cmdArea []byte) []byte`：仅转义命令区（结构帧头尾不动）。
  - `bcdAddr(addr int) ([]byte, error)`：6 位补零 → BCD → 倒序。
  - `ParseResponse(raw []byte) (Response, error)`：找 DLE ETX 定界 → 折叠转义 → 校验 BCC → 解析 code/命令区。
  - `FrameLen(buf []byte) (int, bool)`：扫到 DLE+ETX 且其后恰 2 字节 BCC。
  - `unescape`/`fold`：收侧把 `10 10` 折叠回 `0x10`。
- **坑注释**：① DLE 双写只作用命令区；② BCD 倒序 + 6 位补零；③ BCC 在转义前；④ 定界靠 DLE ETX + 2 字节 BCC。

**TDD（vigor_test.go）：**
- 金帧：D100 读请求逐字节断言（含 BCD 倒序 `00 01 00` + DLE 转义 + BCC）；D10（叠转义）一条；应答 `ParseResponse` 断言。
- 变异体：错 BCC → 校验错；命令区 0x10 未转义 → 组帧/解析报错；截断（无 DLE ETX）→ `FrameLen` false。

**收尾：** `gofmt` + `go vet`；变异自检（改 BCC 计算范围 → 金帧变红）。

---

## Task 4: 丰炜 Vigor driver + sim + 回环（vigor）

结构同 Task 2，codec 换成 vigor。

- **driver.go**：Meta（ID=`vigor`）；`exchange` 用 `vigor.FrameLen`/`ParseResponse`；位/字读写；错误分类（BCC 错→可重试；地址超范围码 6→地址错；无此命令码 49→协议错）。
- **sim/vigor/server.go**：镜像 vigor 帧；预置 `SetHolding`/`SetBit`；回环。
- **server_test.go**：master 读 sim，字区/位区读到预期值；错 BCC 应答 → 驱动报可重试。

**收尾：** `gofmt` + `go vet`；回环 `-race`；变异自检。

---

## Task 5: 自检 CLI（inovancelinkread / vigorread）

参照 `cmd/uic/mewtocolread.go`（serial CLI：`-transport serial -port ... -baud ...` + TCP 透传；`-probe`；`-area`/`-offset`/`-qty`；`-json`/`-raw`）。

- `cmd/uic/inovancelinkread.go`：汇川 CL 自检 CLI。
- `cmd/uic/vigorread.go`：丰炜 Vigor 自检 CLI（含软元件码/错误码友好提示）。
- `internal/runtime/runtime.go`：注册两驱动 + import。
- `main.go`：`commands` map + usage 加两命令。

**TDD：** CLI 对内置从站输出预期值（冒烟）。

**收尾：** `go build ./cmd/uic/` + `go test ./cmd/uic/`。

---

## Task 6: 注册 + README/CHANGELOG 收尾

- `internal/runtime/inovancelink_register_test.go` + `vigor_register_test.go`：注册冒烟（`driver.Get` 命中 + Meta.ID）。
- `README.md`：品牌表汇川/丰炜行标「✅ Computer Link / Vigor（金帧 + 回环）」。
- `CHANGELOG.md`：`### Added` 记录 R3 子轮 3a（引用 ADR-0009）。

**收尾仪式（Task 6 末尾，全子轮统一）：**
- `CGO_ENABLED=0 go build ./... && go vet ./...`；`gofmt -l internal cmd tools` 空。
- `TMPDIR=/tmp/opencode CGO_ENABLED=1 go test -race -count=1`（受影响包）。
- `GOOS=windows/amd64`、`GOOS=linux/arm64` 交叉编译通过。
- `make check` 全绿；全量 `go test ./...` 无 FAIL/panic。
- 提交 `feat(inovancelink,vigor): ...` → `git fetch origin main` → rebase → push → 验 HEAD==origin/main、工作区干净。

---

## 自检节点

- 每个 codec Task 完成跑 `go test ./internal/codec/<name>/`（金帧 + 变异体）。
- 每个 driver/sim Task 完成跑 `go test -race ./internal/driver/<name>/ ./internal/sim/<name>/`。
- 收尾统一跑交叉编译 + `make check`。
- 每个提交前 `gofmt -w` + `go vet` 该包。
