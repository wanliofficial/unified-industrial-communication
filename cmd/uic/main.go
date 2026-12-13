// Command uic 是单一可执行入口：run（默认）/ sim / mbread / mcread / customread / custominfer / httpread / finsread / hostlinkread / enipread / bacread / iec104read / iec101read / dnp3read / coapread / knxread / uaread / s7blocks / s7upload / instantiate / import / token / makepkg / upgrade / release / driverpkg / version。
//
//	uic -config config.json            # 前台运行
//	uic run -config config.json        # 同上
//	uic -check -config config.json     # 只校验配置
//	uic -check -check-ext -config config.json  # 同时拉起进程外驱动子进程校验其能力
//	uic sim -listen 127.0.0.1:15020    # 内置 Modbus TCP 从站
//	uic sim -protocol s7 -listen 127.0.0.1:15102   # 内置 S7 从站
//	uic sim -protocol opcua -listen 127.0.0.1:14840 # 内置 OPC UA 服务端
//	uic sim -protocol mqtt -listen 127.0.0.1:18830  # 内置 MQTT Broker（南向演示）
//	uic sim -protocol dlt645 -listen 127.0.0.1:14001 # 内置电能表从站（645-2007）
//	uic sim -protocol snmp -listen 127.0.0.1:16161   # 内置 SNMP v1/v2c 代理（UDP）
//	uic sim -protocol snmp -v3 -user monitor -auth sha256 -authPassword <pw> -priv aes -privPassword <pw>  # 同上 + USM
//	uic sim -protocol ads -listen 127.0.0.1:48898    # 内置 ADS/AMS 服务端（TCP）
//	uic mbread -addr 127.0.0.1:1502    # 不依赖第三方工具的从站读写自检（TCP）
//	uic mbread -transport rtu -port /dev/ttyUSB0 -unit 1   # 串口从站自检
//	uic mcread -addr 127.0.0.1:5000 -area d -offset 100 -qty 2   # MC 3E 自检
//	uic finsread -addr 127.0.0.1:9600 -area dm -offset 100 -qty 2 # 欧姆龙 FINS 自检
//	uic enipread -addr 127.0.0.1:44818 -tag DINT_TAG  # EtherNet/IP CIP 自检
//	uic bacread -addr 127.0.0.1:47808 -type analog-input -instance 1  # BACnet/IP 自检
//	uic iec104read -addr 127.0.0.1:2404 -ca 1   # IEC 60870-5-104 自检（总召唤 + 上送对象）
//	uic sim -protocol iec101 -listen 127.0.0.1:4001 # 内置串行远动从站（FT1.2 over TCP）
//	uic iec101read -addr 127.0.0.1:4001        # IEC 60870-5-101 自检（轮询 + 上送对象）
//	uic dnp3read -addr 127.0.0.1:20000 -probe   # DNP3 自检（链路复位 + 总召唤 + 对象清单）
//	uic coapread -addr 127.0.0.1:5683 -discover # CoAP 自检（资源发现 / 读写）
//	uic knxread -addr 127.0.0.1:3671 -group 2/1/1 -dpt 9.001  # KNXnet/IP 自检（隧道 + 组地址）
//	uic sim -protocol coap -listen 127.0.0.1:5683  # 内置 CoAP 服务端（UDP）
//	uic snmpread -addr 127.0.0.1:16161 -oid 1.3.6.1.2.1.1.1.0   # SNMP v1/v2c 自检
//	uic snmpread -addr 127.0.0.1:16161 -version 3 -user monitor -auth sha256 -authPassword <pw> -probe  # SNMP v3/USM 自检
//	uic adsread -addr 127.0.0.1:48898 -probe   # ADS/AMS 自检（设备信息握手）
//	uic secsread -addr 127.0.0.1:5000 -probe  # SECS/GEM 自检（HSMS Linktest）
//	uic sim -protocol secs -listen 127.0.0.1:5000  # 内置 HSMS 设备
//	uic sim -protocol dlms -listen 127.0.0.1:4051 # 内置 DLMS/COSEM 电表（HDLC over TCP）
//	uic dlmsread -addr 127.0.0.1:4051 -probe      # DLMS 自检（SNRM + AARQ 建链）
//	uic sim -protocol sl651 -listen 127.0.0.1:4001 # 内置 SL 651 遥测站（水文，中心站侧查询）
//	uic sl651read -addr 127.0.0.1:4001 -station 31234567 -probe  # SL 651 自检（37H 查询）
//	uic sim -protocol iec61850 -listen 127.0.0.1:10202 # 内置 IEC 61850（MMS）IED
//	uic sim -protocol knx -listen 127.0.0.1:13671  # 内置 KNXnet/IP 网关（UDP 3671）
//	uic uaread -addr 127.0.0.1:4840 -nodes ns=2;s=site/dev/point  # OPC UA 读写自检
//	uic s7blocks -addr 127.0.0.1:15102   # S7 块目录（-type db / -num 1 可细看）
//	uic s7upload -addr 127.0.0.1:15102 -type db -num 1 -out db1.bin  # 块上传备份
//	uic token -name ops -role operator   # 生成用户凭据（明文 + tokenSha256）
//	uic makepkg -out dist/uic.pkg -binary dist/uic-linux-amd64 -version 1.5.0 -privkey <hex>   # 构建离线升级包（含 ed25519 签名）
//	uic upgrade -pkg dist/uic.pkg -pubkey <hex> -yes   # 校验并原子安装升级包
//
// 关闭顺序遵循 docs/03-product/02-architecture.md §11.2：
// 停止接收流量 → 停调度 → 排空 Outbox → 关连接，总预算 10 秒。
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	mb "uic/internal/codec/mbus"
	ua "uic/internal/codec/opcua"
	snmpcodec "uic/internal/codec/snmp"
	"uic/internal/config"
	"uic/internal/config/envelope"
	"uic/internal/driver"
	"uic/internal/driverproc"
	"uic/internal/model"
	"uic/internal/opcuaserver"
	uicruntime "uic/internal/runtime"
	isecret "uic/internal/secret"
	abbsim "uic/internal/sim/abb"
	adssim "uic/internal/sim/ads"
	bacnetsim "uic/internal/sim/bacnet"
	bacnetmstpsim "uic/internal/sim/bacnetmstp"
	cjt188sim "uic/internal/sim/cjt188"
	coapsim "uic/internal/sim/coap"
	customsim "uic/internal/sim/custom"
	dlmssim "uic/internal/sim/dlms"
	dlt645sim "uic/internal/sim/dlt645"
	dnp3sim "uic/internal/sim/dnp3"
	enipsim "uic/internal/sim/enip"
	faconsim "uic/internal/sim/facon"
	finsim "uic/internal/sim/fins"
	hlsim "uic/internal/sim/hostlink"
	httpsim "uic/internal/sim/http"
	iec101sim "uic/internal/sim/iec101"
	iec104sim "uic/internal/sim/iec104"
	iecsim "uic/internal/sim/iec61850"
	keyencesim "uic/internal/sim/keyence"
	knxsim "uic/internal/sim/knx"
	mbussim "uic/internal/sim/mbus"
	mcsim "uic/internal/sim/mc"
	mewsim "uic/internal/sim/mewtocol"
	sim "uic/internal/sim/modbus"
	simmqtt "uic/internal/sim/mqtt"
	mtconnetsim "uic/internal/sim/mtconnect"
	sims7 "uic/internal/sim/s7"
	secssim "uic/internal/sim/secs"
	sl651sim "uic/internal/sim/sl651"
	snmpsim "uic/internal/sim/snmp"
	toledosim "uic/internal/sim/toledo"
	"uic/internal/tlscert"
)

// 构建期注入：-ldflags "-X main.version=... -X main.commit=..."
var (
	version   = "dev"
	commit    = "none"
	buildTime = "unknown"
)

// injectConfigKEK 注入配置信封加密密钥（R-2：南向链路凭据不再明文落盘）。
//
// 来源两条，优先级从高到低：
//  1. 环境变量 UIC_CONFIG_KEK：base64 编码的 32 字节密钥，运维经密钥管理
//     系统注入，不落盘、不进配置、不进日志。这是推荐路径（专用 KEK）。
//  2. 回退到 SHA-256(server.token) 派生：server.token 已是 admin 凭据，用它
//     派生 KEK 避免「为加密凭据先配一个 KEK」的鸡生蛋。安全性弱于专用 KEK
//     （token 泄露即 KEK 泄露），但好过明文；生产环境仍推荐专用 KEK。
//
// 都没配时静默跳过（KEK 为 nil，敏感字段明文落盘，向后兼容存量配置）。
// 解密失败（密文被篡改/KEK 不匹配）会打 ERROR 日志但不阻止启动——此时驱动
// 拿到的密码是空（decryptChannelSecrets fail-closed 返回 error，current 里的
// 密文字段保持原样但驱动连不上），运维看到 ERROR 日志应立刻检查 KEK。
func injectConfigKEK(mgr *config.Manager) {
	var kek []byte
	if env := os.Getenv("UIC_CONFIG_KEK"); env != "" {
		raw, err := base64.StdEncoding.DecodeString(env)
		if err != nil {
			// 环境变量格式错误：fail-closed，拒绝启动（避免静默用错密钥导致
			// 所有凭据解密失败）。
			fmt.Fprintf(os.Stderr, "UIC_CONFIG_KEK 不是合法 base64: %v\n", err)
			os.Exit(1)
		}
		if len(raw) != envelope.KEKSize {
			fmt.Fprintf(os.Stderr, "UIC_CONFIG_KEK 解码后必须是 %d 字节，得到 %d\n", envelope.KEKSize, len(raw))
			os.Exit(1)
		}
		kek = raw
	} else if cfg := mgr.Current(); cfg.Server.Token != "" {
		// 回退：从 server.token 派生 KEK。token 已是强口令（≥16 字符、禁弱口令），
		// SHA-256 派生出 32 字节密钥够用。
		kek = envelope.DeriveKEK(cfg.Server.Token)
	}
	if kek == nil {
		return // 都没配，明文落盘（向后兼容）
	}
	mgr.SetKEK(kek)
	// SetKEK 已把密钥拷进 Manager 自持的副本，本地的 kek（环境变量解出的 base64
	// 字节，或 token 派生的 SHA-256 结果）用完后立即清零：这份临时缓冲不该在
	// 进程剩余生命周期里继续以明文驻留（等保剩余信息保护：敏感信息用后清除）。
	isecret.Wipe(kek)
}

func main() {
	cmd := "run"
	args := os.Args[1:]
	if len(args) > 0 && (args[0][0] != '-') {
		cmd, args = args[0], args[1:]
	}
	// -driverproc 是「进程外驱动子进程」的独立入口，不是 run 的 flag。main 的
	// 通用规则是「首参不以 - 开头才是子命令」，所以带前导横线的它必须在这里
	// 显式拦下，否则会落进 run 的 flag 解析并报 "flag provided but not defined"。
	if len(args) > 0 && args[0] == "-driverproc" {
		driverprocCmd(args[1:])
		return
	}
	switch cmd {
	case "version", "-v", "--version":
		printVersion()
		return
	case "help", "-h", "--help":
		usage()
		return
	}
	// 子命令表是「实现了的子命令」的唯一事实源：新增一个 xxxread 时只需在
	// 这里登记一次，不必再同步维护一段 switch。此前 mbread 的实现与 usage
	// 都在、唯独 switch 漏了一个 case，`uic mbread` 直接报 unknown command
	// ——手写 switch 与实现函数两处维护，迟早会漏。TestCommandTableCovers
	// Usage 会保证 usage 里宣传的每个子命令都在表里。
	if fn, ok := commands[cmd]; ok {
		fn(args)
		return
	}
	fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
	usage()
	os.Exit(2)
}

// commands 把子命令名映射到它的入口函数。所有 handler 的签名都是
// func([]string)，因此可以直接放进同一张表。
var commands = map[string]func([]string){
	"run":                runCmd,
	"sim":                simCmd,
	"mbread":             mbreadCmd,
	"mcread":             mcreadCmd,
	"customread":         customreadCmd,
	"custominfer":        custominferCmd,
	"httpread":           httpreadCmd,
	"abbread":            abbreadCmd,
	"finsread":           finsreadCmd,
	"enipread":           enipreadCmd,
	"enip-acd":           enipacdCmd,
	"bacread":            bacreadCmd,
	"mstpread":           mstpreadCmd,
	"iec104read":         iec104readCmd,
	"iec101read":         iec101readCmd,
	"mewtocolread":       mewtocolreadCmd,
	"faconread":          faconreadCmd,
	"keyenceread":        keyencereadCmd,
	"deltaread":          deltareadCmd,
	"inovancelinkread":   inovancelinkreadCmd,
	"vigorread":          vigorreadCmd,
	"ineasyread":         ineasyreadCmd,
	"xininternalnetread": xininternalnetreadCmd,
	"weconread":          weconreadCmd,
	"xinjeread":          xinjereadCmd,
	"hostlinkread":       hostlinkreadCmd,
	"hostlinkcread":      hostlinkcreadCmd,
	"dnp3read":           dnp3readCmd,
	"coapread":           coapreadCmd,
	"knxread":            knxreadCmd,
	"iec61850read":       iec61850readCmd,
	"dlt645read":         dlt645readCmd,
	"dlt698read":         dlt698readCmd,
	"cjt188read":         cjt188readCmd,
	"mbusread":           mbusreadCmd,
	"dlmsread":           dlmsreadCmd,
	"sl651read":          sl651readCmd,
	"toledoread":         toledoreadCmd,
	"toyopucread":        toyopucreadCmd,
	"snmpread":           snmpreadCmd,
	"mtconnectread":      runMTConnectRead,
	"secsread":           secsreadCmd,
	"adsread":            adsreadCmd,
	"uaread":             uareadCmd,
	"s7blocks":           s7blocksCmd,
	"s7upload":           s7uploadCmd,
	"instantiate":        instantiateCmd,
	"import":             importCmd,
	"token":              tokenCmd,
	"makepkg":            pkgCmd,
	"upgrade":            upgradeCmd,
	"release":            releaseCmd,
	"driverpkg":          driverpkgCmd,
}

func usage() {
	fmt.Fprint(os.Stderr, usageText)
}

// usageText 是 usage() 打印的正文。抽成常量是为了让测试能直接解析它，
// 校验「usage 里宣传的每个子命令都在 commands 表里」——mbread 曾经就是
// usage 写了、实现也有、但 switch 漏了注册，`uic mbread` 报 unknown command。
const usageText = `uic — 统一工业通信网关

用法:
  uic [run] -config config.json [-listen :8080] [-token TOKEN] [-stall-after 15s] [-heartbeat-interval 5s]
  uic -check -config config.json
  uic sim [-listen 127.0.0.1:15020] [-protocol modbus|s7|opcua|mqtt|mc|fins|hostlink|enip|bacnet|bacnet-mstp|iec104|iec101|mewtocol|facon|keyence|dnp3|coap|knx|iec61850|mtconnect|dlt645|cjt188|mbus|dlms|sl651|snmp|ads|secs|toledo]
  uic mbread -addr 127.0.0.1:1502 -unit 1 -area holding -offset 0 -qty 2
  uic mbread -addr 127.0.0.1:1502 -area holding -offset 5 -write 777
  uic mcread -addr 127.0.0.1:5000 -area d -offset 100 -qty 2
  uic mcread -addr 127.0.0.1:5000 -area m -offset 0 -qty 16 -write on
  uic customread -addr 127.0.0.1:9000 -read '01 03 {addr} {count} {crc16}' -skip 3 -offset 0 -length 2
  uic customread -addr 127.0.0.1:9000 -read 'AA 01 {addr} {count} {crc16}' -raw
  uic custominfer -file captures.txt          # 从抓包推断 responseSkip/长度字段/尾部校验
  uic custominfer -frame 'aa 01 00 02 12 34 45 db' -frame 'aa 01 00 04 12 34 56 78 9a bc'
  uic customread -addr 127.0.0.1:9000 -read 'AA 01 {addr} {count} {crc16}' -skip 4 \
                  -len-at 2 -len-bias 2 -trailer 2 -offset 0 -length 2 -type int16
                    # 变长：应答头第 2 字节起是 2 字节长度，长度只数数据字节（bias=2）
  uic httpread -addr http://127.0.0.1:8080 -path /api/status -field data.temp,data.hum
  uic httpread -addr http://127.0.0.1:8080 -path /api/status -raw
  uic sim -protocol custom -listen 127.0.0.1:19000   # 内置「私有协议」演示从站（示例帧）
  uic sim -protocol custom -len-prefix -listen 127.0.0.1:19000  # 同上，应答带长度前缀
  uic sim -protocol http -listen 127.0.0.1:19001     # 内置 HTTP 演示接口（JSON + CGI 两种形状）
  uic abbread -addr 127.0.0.1:15023 [-probe|-points rw/panel/ctrlstate]   # ABB RWS 自检（配 uic sim -protocol abb-rws）
  uic finsread -addr 127.0.0.1:9600 -area dm -offset 100 -qty 2
  uic finsread -addr 127.0.0.1:9600 -area cio -offset 10 -bit 3 -write on
  uic enipread -addr 127.0.0.1:44818 -tag DINT_TAG [-type dint]
  uic enipread -addr 127.0.0.1:44818 -tag BOOL_TAG -type bool -write on
  uic enipread -addr 127.0.0.1:44818 -info            # Identity 设备信息（实验性、未经真机）
  uic enipread -addr 127.0.0.1:44818 -browse [-program Main]  # 在线符号表（实验性、未经真机）
  uic enip-acd -file project.acd [-list]              # 离线 .acd 解析（⚠️ 启发式、未经真机样本）
  uic bacread -addr 127.0.0.1:47808 -type analog-input -instance 1
  uic bacread -addr 127.0.0.1:47808 -type analog-value -instance 2 -write 55.5
  uic mstpread -addr 127.0.0.1:4001 -mac 128 -type analog-input -instance 1
  uic mstpread -transport serial -port /dev/ttyUSB0 -baud 38400 -mac 128 -probe
  uic mstpread -addr 127.0.0.1:4001 -mac 128 -type analog-value -instance 2 -write 55.5
  uic iec104read -addr 127.0.0.1:2404 -ca 1 [-ioa 1001,1002] [-json]
  uic iec104read -addr 127.0.0.1:2404 -area single-command -cmd-ioa 4001 -write on
  uic iec104read -addr 127.0.0.1:2404 -area step-command -cmd-ioa 4004 -write on
  uic iec101read -addr 127.0.0.1:4001 [-link-addr 1] [-ca 1] [-ioa-size 2] [-json] [-raw]
  uic iec101read -transport serial -port /dev/ttyUSB0 -baud 9600 -link-addr 1 -ca 1 -probe
  uic iec101read -addr 127.0.0.1:4001 -area double-command -cmd-ioa 2003 -write on
  uic iec101read -addr 127.0.0.1:4001 -area step-command -cmd-ioa 4004 -write off
  uic deltaread -addr 127.0.0.1:1502 -area d -offset 0 -qty 2
  uic inovancelinkread -addr 127.0.0.1:4001 -station 0 -area d -offset 0 -qty 3 [-json] [-raw]
  uic inovancelinkread -transport serial -port /dev/ttyUSB0 -baud 9600 -parity odd -probe
  uic vigorread -addr 127.0.0.1:4001 -station 0 -area d -offset 100 -qty 2 [-json]
  uic vigorread -transport serial -port /dev/ttyUSB0 -baud 19200 -area m -offset 0 -qty 8
  uic vigorread -addr 127.0.0.1:4001 -area d -offset 10 -bit 3 -write on
  uic ineasyread -addr 127.0.0.1:6000 -offset 0 -qty 2 [-type uint16] [-json]
  uic ineasyread -addr 127.0.0.1:6000 -offset 0x100 -type uint32 -write 0xDEADBEEF
  uic xininternalnetread -addr 127.0.0.1:502 -station 1 -dataCodes d=0x00 -area d -offset 0 -qty 2
  uic xininternalnetread -addr 127.0.0.1:502 -area 0x0A -offset 0 -type bool -write on
  uic weconread -addr 127.0.0.1:1502 -area m -offset 100 -qty 2
  uic xinjeread -addr 127.0.0.1:1502 -series xd -area x -offset 0 -qty 8
  uic mewtocolread -addr 127.0.0.1:2000 -station 1 -area dt -offset 0 -qty 3 [-json] [-raw]
  uic mewtocolread -transport serial -port /dev/ttyUSB0 -baud 9600 -parity odd -probe
  uic mewtocolread -addr 127.0.0.1:2000 -area x -offset 1 -bit 15 -write on
  uic faconread -addr 127.0.0.1:5000 -station 1 -area d -offset 12 -qty 3 [-json] [-raw]
  uic faconread -transport serial -port /dev/ttyUSB0 -baud 9600 -dataBits 7 -parity even -stopBits 2 -probe
  uic faconread -addr 127.0.0.1:5000 -area m -offset 100 -qty 8 -type bool
  uic faconread -addr 127.0.0.1:5000 -area m -offset 100 -write on
  uic keyenceread -addr 127.0.0.1:8501 -area dm -offset 200 -qty 3 [-json] [-raw]
  uic keyenceread -transport serial -port /dev/ttyUSB0 -baud 9600 -parity none -probe
  uic keyenceread -addr 127.0.0.1:8501 -area r -offset 1 -bit 0 -qty 4 -type bool
  uic keyenceread -addr 127.0.0.1:8501 -area dm -offset 200 -write 15025
  uic hostlinkread -addr 127.0.0.1:2000 -unit 0 -area dm -offset 0 -qty 2 [-json]
  uic hostlinkread -transport serial -port /dev/ttyUSB0 -baud 9600 -dataBits 7 -parity even -stopBits 2 -probe
  uic hostlinkread -addr 127.0.0.1:2000 -area cio -offset 0 -bit 3 -write on
  uic hostlinkread -limits
  uic dnp3read -addr 127.0.0.1:20000 [-index 0,1] [-json] [-raw]
  uic dnp3read -addr 127.0.0.1:20000 -binary 0=on -analog 0=12.5
  uic coapread -addr 127.0.0.1:5683 -path /sensors/temp [-type float64] [-json]
  uic coapread -addr 127.0.0.1:5683 -path /sensors/env -selector temperature
  uic coapread -addr 127.0.0.1:5683 -discover
  uic coapread -addr 127.0.0.1:5683 -path /actuator/setpoint -write 42
  uic coapread -addr 127.0.0.1:5683 -path /config -selector mode -write manual -content-format json
  uic knxread -addr 127.0.0.1:3671 -group 2/1/1 -dpt 9.001 [-json] [-raw]
  uic knxread -addr 127.0.0.1:3671 -group 1/1/1@1.001 -write on
  uic knxread -addr 127.0.0.1:3671 -probe
  uic knxread -list
  uic iec61850read -addr 127.0.0.1:102 -object simpleIO/GGIO1.ST.Ind1.stVal -type bool [-json] [-raw]
  uic iec61850read -addr 127.0.0.1:102 -object simpleIO/GGIO1.MX.PhV.mag.f -type float32
  uic iec61850read -addr 127.0.0.1:102 -object simpleIO/GGIO1.ST.Ind1.stVal -type bool -write true
  uic iec61850read -addr 127.0.0.1:102 -probe
  uic iec61850read -addr 127.0.0.1:102 -browse -domain simpleIO
  uic iec61850read -list
  uic dlt645read -addr 127.0.0.1:14001 -address 000000000042 -di 00000000,02010100
  uic dlt645read -transport serial -port /dev/ttyUSB0 -baud 2400 -address 0042 -probe
  uic dlt645read -addr 127.0.0.1:14001 -address 42 -di 04000101 -write 20261107120000
  uic cjt188read -addr 127.0.0.1:14001 -address 00000805000001 -type 10 -di 901F:0,901F:5,901F:10,901F:17
  uic cjt188read -transport serial -port /dev/ttyUSB0 -baud 2400 -address 00000805000001 -probe
  uic cjt188read -addr 127.0.0.1:14001 -address 00000805000001 -di A017 -write close -allow-control
  uic mbusread -addr 127.0.0.1:4001 -address 1 -probe
  uic mbusread -addr 127.0.0.1:4001 -address 1
  uic mbusread -addr 127.0.0.1:4001 -address 1 -records q:energy,q:volume,q:power-max
  uic mbusread -transport serial -port /dev/ttyUSB0 -baud 2400 -scan 1-20
  uic mbusread -transport serial -port /dev/ttyUSB0 -baud 2400 -address 5 -raw
  uic dlmsread -addr 127.0.0.1:4051 -probe
  uic dlmsread -addr 127.0.0.1:4051
  uic dlmsread -addr 127.0.0.1:4051 -obis 1.0.1.8.0.255,1.0.32.7.0.255:3:2
  uic dlmsread -addr 127.0.0.1:4051 -scan
  uic dlmsread -list
  uic sim -protocol sl651 -listen 127.0.0.1:4001  # 内置 SL 651 遥测站（水文）
  uic sl651read -addr 127.0.0.1:4001 -station 31234567 -probe
  uic sl651read -addr 127.0.0.1:4001 -station 31234567
  uic sl651read -addr 127.0.0.1:4001 -station 31234567 -points Z,PT,VT
  uic sl651read -list
  uic snmpread -addr 127.0.0.1:16161 -oid 1.3.6.1.2.1.1.1.0,1.3.6.1.2.1.1.5.0 [-raw|-json]
  uic snmpread -addr 127.0.0.1:16161 -walk 1.3.6.1.2.1.1 -max-walk 16
  uic snmpread -addr 127.0.0.1:16161 -oid 1.3.6.1.2.1.1.6.0 -set lab-2 -setType string
  uic adsread -addr 127.0.0.1:48898 -probe [-netid 192.168.1.10.1.1] [-port 851]
  uic adsread -addr 127.0.0.1:48898 -symbol MAIN.nCounter:int16,MAIN.sRecipe:string:81 [-json]
  uic adsread -addr 127.0.0.1:48898 -symbol MAIN.nSetpoint:int16 -set 750
  uic adsread -addr 127.0.0.1:48898 -state
  uic adsread -addr 127.0.0.1:48898 -control run -allow-control
  uic secsread -addr 127.0.0.1:5000 [-id 1,2,3] [-type uint32] [-json]
  uic secsread -addr 127.0.0.1:5000 -raw -id 1,2,3
  uic secsread -addr 127.0.0.1:5000 -describe -id 1,2,3
  uic secsread -addr 127.0.0.1:5000 -object ecid -id 10 -write 350
  uic secsread -addr 127.0.0.1:5000 -probe
  uic sim -protocol mtconnect -listen 127.0.0.1:15000  # 内置 MTConnect Agent（HTTP + XML）
  uic mtconnectread -addr 127.0.0.1:15000 -probe       # MTConnect 自检（设备模型）
  uic mtconnectread -addr 127.0.0.1:15000 -current      # MTConnect 自检（当前快照）
  uic mtconnectread -addr 127.0.0.1:15000 -id Xabs,exec # 指定数据项
  uic mtconnectread -addr 127.0.0.1:15000 -sample -from 1 -count 20  # 序号窗口
  uic mbread -transport rtu|ascii -port /dev/ttyUSB0 [-baud 19200] [-parity even]
  uic sim -protocol toledo -listen 127.0.0.1:4001          # 内置 METTLER TOLEDO 衡器（连续输出）
  uic toledoread -addr 127.0.0.1:4001 [-json]               # Toledo 连续输出只读自检
  uic uaread -addr 127.0.0.1:4840 -nodes ns=2;s=site/dev/point [-type float64]
  uic uaread -addr 127.0.0.1:4840 -nodes ns=2;s=site/dev/setpoint -write 42.5
  uic s7blocks -addr 127.0.0.1:15102 [-type db [-num 1]] [-json]
  uic s7upload -addr 127.0.0.1:15102 -type db -num 1 [-out db1.bin|-]
  uic instantiate -template meter.json -param index=1 -channel ch-meter [-out meter-1.json]
  uic import -csv points.csv -device press -channel ch-modbus -protocol modbus-tcp
  uic import -csv points.csv -device press -config config.json -out config.new.json [-dry-run]
  uic token [-name ops] [-role viewer|operator|admin] [-count N] [-json]
  uic release sign -dir dist -version 1.5.0 [-commit <sha>] -privkey <hex>
  uic release verify -dir dist -pubkey <hex> [-allow-unsigned] [-strict]
  uic driverpkg sign -dir pkg -binary guest -driver focas -version 1.0.0 -privkey <hex>
  uic driverpkg verify -dir pkg -pubkey <hex> [-driver focas] [-host-version 1.5.0]
  uic version

参数:
  -config     配置文件路径（默认 ./config.json）
  -listen     覆盖监听地址（例如 :8080）
  -token      覆盖 API Bearer Token
  -log-level  debug|info|warn|error
  -data       覆盖数据目录（默认取 config.storage.dir）
  -check      只校验配置并退出
  -check-ext  配合 -check：拉起进程外驱动子进程校验其能力（默认不拉起）
  -version    打印版本并退出

uic token 生成的凭据同时给出明文与 tokenSha256：
  明文交给客户端，配置里只放 tokenSha256。明文只打印一次。
`

func printVersion() {
	fmt.Printf("uic %s (commit %s, built %s, %s)\n", version, commit, buildTime, goruntime.Version())
}

// validateWatchdogFlags 校验 -stall-after 与 -heartbeat-interval 的组合。
//
// 返回第一个发现的配置错误（nil 表示合法）。规则：
//   - stallAfter < 0：非法（0 表示用默认，负值语义不明）；
//   - 0 < stallAfter < MinStallAfter：阈值小于若干 tick 周期，必然在噪声下误报；
//   - heartbeat < 0：显式禁用心跳（合法，表示不写心跳文件）；
//   - 0 < heartbeat < MinHeartbeatEvery：间隔过小，刷盘成本远超收益；
//   - 其余合法：heartbeat == 0 走默认，heartbeat >= MinHeartbeatEvery 按其原值。
//
// 上下界取自 uicruntime（与运行时同源）。拒绝比「静默回退到默认值」好：运维
// 以为自己配了 1 秒卡死阈值，实际跑的是 15 秒，这种偏差在事后排查时几乎不可见。
func validateWatchdogFlags(stallAfter, heartbeat time.Duration) error {
	switch {
	case stallAfter < 0:
		return fmt.Errorf("-stall-after 不能为负（0 表示用默认 %v）", uicruntime.DefaultStallAfter)
	case stallAfter > 0 && stallAfter < uicruntime.MinStallAfter:
		return fmt.Errorf("-stall-after 必须 ≥ %v（低于若干 tick 周期必然在噪声下误报）", uicruntime.MinStallAfter)
	}
	if heartbeat > 0 && heartbeat < uicruntime.MinHeartbeatEvery {
		return fmt.Errorf("-heartbeat-interval 必须 ≥ %v（0 用默认 %v，负值禁用）", uicruntime.MinHeartbeatEvery, uicruntime.DefaultHeartbeatInterval)
	}
	return nil
}

// newHTTPConnLimiter 返回 http.Server.ConnState 回调，用来给管理 HTTP 服务端
// 加并发连接硬上限（防远程 DoS）。
//
// 语义：
//   - StateNew：计数 +1；若超过 max，立刻关连接并记一条 http_conn_rejected
//     日志（不排队、不等待）。**这里不能顺手把计数 -1**：net/http 的
//     conn.serve 在 defer 里必然调用 setState(StateClosed)，连接被关掉后
//     计数会在那里回退。若在拒绝分支先 -1、StateClosed 再 -1，每拒一条连接
//     计数就净减 1——扫描器每撞一次上限就把有效上限悄悄抬高一个，累计下来
//     open 变为负数，`open > max` 永不成立，这道防 DoS 的连接上限就被彻底
//     解除（且过程完全静默：日志只看到「拒绝」，看不到上限已失效）。
//   - StateClosed / StateHijacked：计数 -1（连接生命周期结束，释放名额）。
//
// 计数用 atomic，回调在 net/http 的多个 goroutine 上被并发调用。max 由配置
// 期校验过、运行期恒 >= 1。
func newHTTPConnLimiter(max int, log *slog.Logger) func(net.Conn, http.ConnState) {
	var open atomic.Int64
	limit := int64(max)
	return func(c net.Conn, st http.ConnState) {
		switch st {
		case http.StateNew:
			if open.Add(1) > limit {
				// 只关连接，不回退计数：随后的 StateClosed 负责回退，避免双扣。
				log.Warn("http_conn_rejected", "reason", "max_connections",
					"limit", max, "remote", c.RemoteAddr())
				_ = c.Close()
			}
		case http.StateClosed, http.StateHijacked:
			open.Add(-1)
		}
	}
}

// 管理 HTTP 服务端的超时与上限。集中成常量，既便于测试断言，也避免装配处
// 与文档漂移。
const (
	httpReadHeaderTimeout = 10 * time.Second
	// httpReadTimeout 覆盖「从连接开始读到请求体读完」的整段——ReadHeaderTimeout
	// 只管头，IdleTimeout 只管两次请求之间的空闲。没有它，一个 POST 发完头、
	// 声明 Content-Length 后慢速滴灌正文，就能让处理协程无限期阻塞在读 body 上
	// （IdleTimeout 在「请求进行中」不生效），占住连接槽直到慢速耗尽全部名额。
	httpReadTimeout    = 120 * time.Second
	httpIdleTimeout    = 120 * time.Second
	httpMaxHeaderBytes = 1 << 20
)

// newManagementServer 构造管理 HTTP 服务端（不含 TLS/ConnState 装配，那两项由
// 调用方按启动分支补齐）。
//
// 刻意不设 WriteTimeout：SSE（/api/v1/stream、/api/v1/alarms/stream）是长连接，
// 服务端要能持续写数小时。ReadTimeout 不影响它——SSE 只在建立时读一次请求，
// 之后只写不读，过期的读截止时间不会切断写。抽出函数便于测试：慢速 drip 正文
// 会被 ReadTimeout 切断，而超过 ReadTimeout 的长时间写（模拟 SSE）必须照常完成。
func newManagementServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: httpReadHeaderTimeout,
		ReadTimeout:       httpReadTimeout,
		IdleTimeout:       httpIdleTimeout,
		MaxHeaderBytes:    httpMaxHeaderBytes,
	}
}

// runCmd 启动完整服务。
func runCmd(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	cfgPath := fs.String("config", "./config.json", "配置文件路径")
	listen := fs.String("listen", "", "覆盖监听地址")
	token := fs.String("token", "", "覆盖 API Token")
	logLevel := fs.String("log-level", "", "日志级别 debug|info|warn|error")
	dataDir := fs.String("data", "", "覆盖数据目录")
	stallAfter := fs.Duration("stall-after", 0, "采集调度卡死阈值（0 用默认 15s；≥500ms）")
	heartbeat := fs.Duration("heartbeat-interval", 0, "心跳文件写入间隔（0 用默认 5s；≥100ms；负值禁用）")
	check := fs.Bool("check", false, "只校验配置并退出")
	checkExt := fs.Bool("check-ext", false, "配合 -check：拉起进程外驱动子进程校验其能力（默认不拉起）")
	showVer := fs.Bool("version", false, "打印版本并退出")
	_ = fs.Parse(args)

	if *showVer {
		printVersion()
		return
	}
	// 看门狗阈值与心跳间隔：配错只会导致行为悄悄变化，因此这里显式校验，
	// 非法值直接拒绝启动（退出码 2）。
	if err := validateWatchdogFlags(*stallAfter, *heartbeat); err != nil {
		fmt.Fprintf(os.Stderr, "%s\n", err)
		os.Exit(2)
	}
	if *check {
		os.Exit(checkConfig(*cfgPath, *checkExt))
	}

	rt, err := uicruntime.New(uicruntime.Options{
		ConfigPath: *cfgPath,
		DataDir:    *dataDir,
		Listen:     *listen,
		Token:      *token,
		LogLevel:   *logLevel,
		Version:    version,
		Commit:     commit,
		BuildTime:  buildTime,

		StallAfter:        *stallAfter,
		HeartbeatInterval: *heartbeat,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动失败: %v\n", err)
		os.Exit(1)
	}

	// 注入配置信封加密密钥（R-2：南向链路凭据不再明文落盘）。来源两条：
	//   1. 环境变量 UIC_CONFIG_KEK（base64 编码的 32 字节密钥，运维经密钥管理
	//      系统注入，不落盘、不进配置、不进日志）。
	//   2. 回退到 SHA-256(server.token) 派生——server.token 已是 admin 凭据，
	//      用它派生 KEK 避免「为加密凭据先配一个 KEK」的鸡生蛋。安全性弱于专用
	//      KEK（token 泄露即 KEK 泄露），但好过明文。
	// 必须在 rt.Start 之前注入：Start 会打开采集，驱动从 Current() 拿密码时
	// 需要明文（SetKEK 注入后立即解密 current）。
	injectConfigKEK(rt.ConfigManager())

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	rt.Start(ctx)
	log := rt.Logger()

	cfg := rt.ConfigManager().Current()
	srv := newManagementServer(rt.ListenAddr(), rt.Handler())

	// TLS 配置显式钉死 MinVersion=TLS1.2（防 GODEBUG=tls10server=1 降级）。
	// certFile/keyFile 分支由 ServeTLS 在启动时装载证书，auto 分支在下面
	// 换成 tlscert.ServerConfig(pair)。
	srv.TLSConfig = tlscert.ServerConfig()

	// 并发连接上限：net/http 每接受一条连接就在一个 goroutine 上跑、没有上限，
	// 任何能连上管理端口的人开成千上万条 TCP 连接就能把 goroutine/内存吃光
	// （远程 DoS）。ReadHeaderTimeout/IdleTimeout 挡的是「慢」和「挂死」，挡不
	// 住「数量」。用 ConnState 在 StateNew 计数、StateClosed/StateHijacked 递减，
	// 超限的新连接直接关闭（不动监听器/TLS 装配，对明文与 TLS 三条启动分支一
	// 致生效）。逻辑抽成 newHTTPConnLimiter 以便直接单测回调语义。
	srv.ConnState = newHTTPConnLimiter(cfg.Server.EffectiveMaxConnections(), log)

	errCh := make(chan error, 1)
	go func() {
		// TLS 装配 fail-closed：配置校验（config.validateServerTLS）已保证
		// enabled=true 时要么有 certFile/keyFile、要么开了 auto，因此这里
		// 走到明文只可能是 enabled=false（明确的明文选择）。历史上 enabled
		// 却缺证书时会打 WARN 然后**回退明文继续服务**——那是最危险的静默
		// 降级（运维以为加密、实际明文，鉴权 Token 可被窃听），现已改为配置期
		// 拒绝，启动期不再有「enabled 但没证书」这个分支。
		switch {
		case cfg.Server.TLS.Enabled && cfg.Server.TLS.CertFile != "" && cfg.Server.TLS.KeyFile != "":
			log.Info("http_listening", "addr", srv.Addr, "tls", true, "source", "certFile")
			errCh <- srv.ListenAndServeTLS(cfg.Server.TLS.CertFile, cfg.Server.TLS.KeyFile)
		case cfg.Server.TLS.Enabled && cfg.Server.TLS.Auto:
			// 自动生成自签证书：免证书分发、开箱即用地拿到传输加密。它不提供
			// 来源可信（无 CA 链），生产环境要来源可信请改用 certFile/keyFile。
			host, _, _ := net.SplitHostPort(srv.Addr)
			if host == "" || host == "0.0.0.0" || host == "::" {
				host, _ = os.Hostname() // 通配地址无法写进证书 SAN，用主机名兜底
			}
			pair, err := tlscert.Generate(host, 0)
			if err != nil {
				errCh <- err
				return
			}
			srv.TLSConfig = tlscert.ServerConfig(pair)
			log.Info("http_listening", "addr", srv.Addr, "tls", true, "source", "auto",
				"fingerprint", tlscert.Fingerprint(pair))
			errCh <- srv.ListenAndServeTLS("", "")
		default:
			// enabled=false：明确的明文选择（纯内网联调）。配置校验已拦掉
			// 「enabled 但无证书无 auto」，所以这里一定是未启用 TLS。
			log.Info("http_listening", "addr", srv.Addr, "tls", false)
			errCh <- srv.ListenAndServe()
		}
	}()

	// 认证状态按「凭据表」报告，而不是按单个 Token 字段：多用户配置下
	// server.token 可能为空，但认证是开着的。反过来，删光所有用户之后
	// 必须明确喊出「open」，否则运维会以为还在鉴权。
	authLine := "open（未配置凭据，任何能连上端口的人都是 admin）"
	if st := rt.AuthStore(); st != nil && !st.Open() {
		authLine = fmt.Sprintf("bearer（%d 个用户）", st.Len())
	}
	auditLine := "关闭"
	if st, ok := rt.AuditStats(); ok {
		auditLine = fmt.Sprintf("开启（%d 条，seq=%d）", st.Records, st.LastSeq)
	}
	fmt.Printf("uic %s | site=%s | config=%s\n", version, cfg.Site, rt.ConfigManager().Version())
	fmt.Printf("  API   http://%s/api/v1\n", srv.Addr)
	fmt.Printf("  SSE   http://%s/api/v1/stream\n", srv.Addr)
	fmt.Printf("  认证  %s\n", authLine)
	fmt.Printf("  审计  %s\n", auditLine)
	fmt.Printf("  设备  %d 台 / 通道 %d 条\n", len(cfg.Devices), len(cfg.Channels))
	fmt.Println("  Ctrl+C 停止")

	select {
	case <-ctx.Done():
		log.Info("shutdown_signal")
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http_serve_failed", "error", err)
			_ = rt.Stop(5 * time.Second)
			os.Exit(1)
		}
	}

	// 1. 停止接收新请求。 2. 停调度并排空 Outbox。
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Warn("http_shutdown_incomplete", "error", err)
	}
	if err := rt.Stop(5 * time.Second); err != nil {
		log.Warn("runtime_stop_incomplete", "error", err)
	}
}

// hasExtChannels 判断配置里是否有声明为进程外驱动的通道（决定 -check-ext 是否
// 需要真的拉起子进程；没有 ext 通道时连 Manager 都不必构造）。
func hasExtChannels(channels []model.Channel) bool {
	for _, ch := range channels {
		if ch.Ext != nil {
			return true
		}
	}
	return false
}

// checkConfig 做纯校验（不写快照、不改状态文件），适合 CI 与部署前检查。
//
// checkExt 开启时，额外拉起配置里声明的进程外驱动子进程、取回其真实能力声明并校验
// 传输/TLS 能力；默认关闭（-check 的定位是不拉起任何子进程）。无论成败，check 退出
// 前都会回收这些子进程。
func checkConfig(path string, checkExt bool) int {
	if err := uicruntime.RegisterBuiltins(); err != nil {
		fmt.Fprintf(os.Stderr, "驱动注册失败: %v\n", err)
		return 1
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取配置失败: %v\n", err)
		return 1
	}
	var f config.File
	if err := decodeStrict(raw, &f); err != nil {
		fmt.Fprintf(os.Stderr, "配置解析失败: %v\n", err)
		return 1
	}
	if err := f.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "配置校验失败: %v\n", err)
		return 1
	}
	// 协议与传输的匹配是静态配置错误，必须和字段校验一样在 CI 里就被拦下。
	// 只做 f.Validate() 会漏掉「modbus-tcp 配到串口上」这类问题，等到
	// 部署后才发现。
	if err := uicruntime.CheckDriverBindings(f.Channels); err != nil {
		fmt.Fprintf(os.Stderr, "配置校验失败: %v\n", err)
		return 1
	}
	// 可选：拉起进程外驱动子进程，校验其声明的传输/TLS 能力。这是纯静态校验
	// 覆盖不到的缺口（ext 驱动的协议与能力只有子进程知道），仅在显式开启时执行，
	// 且无论成败都回收子进程，避免 check 留下常驻进程。
	if checkExt && hasExtChannels(f.Channels) {
		mgr := driverproc.NewManager(nil)
		cerr := uicruntime.CheckExtDriverBindings(context.Background(), f.Channels, mgr, version)
		_ = mgr.Close()
		if cerr != nil {
			fmt.Fprintf(os.Stderr, "配置校验失败（进程外驱动）: %v\n", cerr)
			return 1
		}
	}
	canonical, err := f.Canonical()
	if err != nil {
		fmt.Fprintf(os.Stderr, "配置序列化失败: %v\n", err)
		return 1
	}

	fmt.Printf("配置有效\n")
	fmt.Printf("  site        %s\n", f.Site)
	fmt.Printf("  version     %s\n", config.VersionOf(canonical))
	fmt.Printf("  schema      %d\n", f.SchemaVersion)
	fmt.Printf("  listen      %s\n", f.Server.Listen)
	fmt.Printf("  storage     %s\n", f.Storage.Dir)
	fmt.Printf("  channels    %d\n", len(f.Channels))
	fmt.Printf("  devices     %d\n", len(f.Devices))
	points := 0
	for _, d := range f.Devices {
		points += len(d.Points)
	}
	fmt.Printf("  points      %d\n", points)
	if len(f.Alarms) > 0 {
		enabled := 0
		for _, a := range f.Alarms {
			if !a.Disabled {
				enabled++
			}
		}
		fmt.Printf("  alarms      %d（启用 %d）\n", len(f.Alarms), enabled)
	}
	if h := f.Storage.History; h.Enabled {
		beat := "关闭"
		if h.Heartbeat != nil && h.Heartbeat.Duration() > 0 {
			beat = h.Heartbeat.String()
		}
		fmt.Printf("  history     %s（上限 %s，保留 %s，心跳 %s）\n",
			h.Dir, humanBytes(h.MaxBytes), h.MaxAge.String(), beat)
	}
	fmt.Printf("  drivers     %d（%s）\n", len(driver.List()), driverIDs())
	if subs := subscribedChannels(f.Channels); len(subs) > 0 {
		fmt.Printf("  subscribe   %v\n", subs)
	}
	sinks := []string{}
	if f.Northbound.Webhook.Enabled {
		sinks = append(sinks, "webhook")
	}
	if f.Northbound.MQTT.Enabled {
		sinks = append(sinks, "mqtt")
	}
	if f.Storage.Journal {
		sinks = append(sinks, "journal")
	}
	if len(sinks) == 0 {
		sinks = []string{"none（变化事件只进缓存/SSE）"}
	}
	fmt.Printf("  outbox      %v\n", sinks)
	if m := f.Northbound.MQTT; m.Enabled {
		if m.Format == config.MQTTFormatSparkplugB {
			// 不打印 qos：Sparkplug 的 QoS 由消息类型定死（数据/出生 0、
			// NDEATH 1、订阅 1），配置层已禁止写 qos。这里再显示一个
			// EffectiveQoS() 的默认值 1，会让运维以为它是可调项。
			fmt.Printf("  mqtt        %s（sparkplug-b %s/%s）\n",
				m.Broker, m.GroupID, m.NodeID)
		} else {
			fmt.Printf("  mqtt        %s（qos %d，json %s）\n", m.Broker, m.EffectiveQoS(), m.Topic)
		}
	}
	if o := f.Northbound.OPCUA; o.Enabled {
		exposed, writable := opcuaExposed(f)
		fmt.Printf("  opcua       %s（%d 点，可写 %d，匿名）\n", o.Listen, exposed, writable)
	}
	return 0
}

// opcuaExposed 统计北向地址空间里的变量数，与 runtime.OPCUASpecs 保持同一
// 口径：只看 enabled 的设备与点位。-check 的输出要和实际暴露的一致，否则
// 「配置说 12 个点、客户端看到 9 个」会成为现场排查的噪音。
func opcuaExposed(f config.File) (exposed, writable int) {
	for _, d := range f.Devices {
		if !d.Enabled {
			continue
		}
		for _, p := range d.Points {
			if !p.Enabled {
				continue
			}
			exposed++
			if p.Writable {
				writable++
			}
		}
	}
	return exposed, writable
}

// humanBytes 用二进制单位打印容量。配置里是字节数（精确），但人读的是 MB。
func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func decodeStrict(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// subscribedChannels 列出开启了服务端订阅的通道。订阅改变了取数路径
// （推送 vs 轮询），必须在校验阶段就让人看到——它不会体现在点位数、
// 采集周期这些更显眼的字段上。
func subscribedChannels(chs []model.Channel) []string {
	var out []string
	for _, ch := range chs {
		if !ch.Subscribe {
			continue
		}
		desc := ch.ID
		if d := ch.PublishingInterval.Duration(); d > 0 {
			desc += "@" + d.String()
		}
		out = append(out, desc)
	}
	sort.Strings(out)
	return out
}

func driverIDs() string {
	ms := driver.List()
	ids := make([]string, 0, len(ms))
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return "none"
	}
	out := ids[0]
	for _, id := range ids[1:] {
		out += ", " + id
	}
	return out
}

// simCmd 启动内置从站。-protocol 选择 Modbus TCP / S7 / OPC UA。
func simCmd(args []string) {
	fs := flag.NewFlagSet("sim", flag.ExitOnError)
	addr := fs.String("listen", "127.0.0.1:15020", "监听地址")
	size := fs.Int("size", 1024, "寄存器数量")
	proto := fs.String("protocol", "modbus", "从站协议：modbus | abb-rws | s7 | opcua | mqtt | mc | fxserial | ppi | fins | enip | ge-srtp | lsis-xgt | bacnet | bacnet-mstp | iec104 | iec101 | mewtocol | facon | keyence | hostlink | hostlink-cmode | dnp3 | coap | knx | dlt645 | dlt698 | cjt188 | mbus | dlms | sl651 | snmp | ads | secs | iec61850 | mtconnect | toledo | toyopuc | custom | http")
	pdu := fs.Int("pdu", 480, "S7 协商 PDU 长度（240/480/960）")
	// FINS 专用（只在 -protocol fins 时生效）
	finsUDP := fs.Bool("udp", false, "FINS：使用 UDP 承载（默认 TCP）")
	// custom 专用（只在 -protocol custom 时生效）
	customLenPrefix := fs.Bool("len-prefix", false, "custom：应答带 2 字节长度前缀（AA 01 {len} {data} {crc16}）")
	busAddr := fs.Int("busAddr", 1, "M-Bus：虚拟表计的主地址 0..250")
	// SECS 专用（只在 -protocol secs 时生效）
	secsRejectWrites := fs.Bool("reject-writes", false,
		"SECS：模拟写被 ACK 接受但值随后不变的设备（供 secsread 写后重读确认自检）")

	// SNMP v3/USM 专用（只在 -protocol snmp 时生效）
	v3 := fs.Bool("v3", false, "SNMP：启用 v3/USM（默认只开 community）")
	user := fs.String("user", "monitor", "SNMP v3 用户名")
	authProto := fs.String("auth", "sha256", "SNMP v3 认证算法：none|md5|sha1|sha224|sha256|sha384|sha512")
	authPass := fs.String("authPassword", "", "SNMP v3 认证口令（≥8 字节；也可用环境变量 UIC_SNMP_AUTH_PASSWORD）")
	privProto := fs.String("priv", "none", "SNMP v3 加密算法：none|des|aes|aes192|aes256")
	privPass := fs.String("privPassword", "", "SNMP v3 加密口令（≥8 字节；留空回退到认证口令）")
	// modbus 专用（只在 -protocol modbus 时生效）
	transport := fs.String("transport", "tcp", "modbus：tcp | udp")
	modbusFraming := fs.String("modbus-framing", "mbap", "modbus UDP 帧形态：mbap | rtu | ascii")
	fs.Parse(args)

	switch *proto {
	case "abb-rws":
		simABB(*addr)
		return
	case "s7":
		simS7(*addr, *pdu)
		return
	case "opcua":
		simOPCUA(*addr)
		return
	case "mqtt":
		simMQTT(*addr)
		return
	case "mc":
		simMC(*addr)
		return
	case "fxserial":
		simFXSerial(*addr)
		return
	case "ppi":
		simPPI(*addr)
		return
	case "fins":
		simFINS(*addr, *finsUDP)
		return
	case "ge-srtp":
		simSRTP(*addr)
		return
	case "lsis-xgt":
		simXGT(*addr)
		return
	case "enip":
		simENIP(*addr)
		return
	case "bacnet":
		simBACnet(*addr)
		return
	case "bacnet-mstp":
		simBACnetMSTP(*addr)
		return
	case "iec104":
		simIEC104(*addr)
		return
	case "iec101":
		simIEC101(*addr)
		return
	case "mewtocol":
		simMewtocol(*addr)
		return
	case "facon":
		simFacon(*addr)
		return
	case "keyence":
		simKeyence(*addr)
		return
	case "hostlink":
		simHostLink(*addr)
		return
	case "hostlink-cmode":
		simHostLinkC(*addr)
		return
	case "dnp3":
		simDNP3(*addr)
		return
	case "coap":
		simCoAP(*addr)
		return
	case "knx":
		simKNX(*addr)
		return
	case "dlt645":
		simDLT645(*addr)
		return
	case "dlt698":
		simDlt698(*addr)
		return
	case "cjt188":
		simCJT188(*addr)
		return
	case "mbus":
		simMBus(*addr, *busAddr)
		return
	case "dlms":
		simDLMS(*addr)
		return
	case "sl651":
		simSL651(*addr)
		return
	case "toledo":
		simToledo(*addr)
		return
	case "toyopuc":
		simToyopuc(*addr)
		return
	case "custom":
		simCustom(*addr, *customLenPrefix)
		return
	case "http":
		simHTTP(*addr)
		return
	case "snmp":
		simSNMP(*addr, snmpsim.Options{
			V3: simSNMPV3(*v3, *user, *authProto, *authPass, *privProto, *privPass),
		})
		return
	case "ads":
		simADS(*addr)
		return
	case "secs":
		simSECSWithOptions(*addr, secssim.Options{RejectWrites: *secsRejectWrites})
		return
	case "iec61850":
		simIEC61850(*addr)
		return
	case "mtconnect":
		simMTConnect(*addr)
		return
	case "modbus":
		simModbus(*addr, *size, *transport, *modbusFraming)
		return
	default:
		fmt.Fprintf(os.Stderr, "未知协议 %q（支持 modbus | abb-rws | s7 | opcua | mqtt | mc | fxserial | ppi | fins | enip | bacnet | bacnet-mstp | iec104 | iec101 | mewtocol | facon | keyence | hostlink | hostlink-cmode | dnp3 | coap | knx | dlt645 | dlt698 | cjt188 | mbus | dlms | sl651 | snmp | ads | secs | iec61850 | mtconnect | toledo）\n", *proto)
		os.Exit(2)
	}
}

func simModbus(addr string, size int, transport, framing string) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if transport == "udp" {
		srv, err := sim.NewUDPServer(addr, size, framing)
		if err != nil {
			fmt.Fprintf(os.Stderr, "启动 Modbus UDP 从站失败: %v\n", err)
			os.Exit(1)
		}
		srv.SetHolding(0, 1234, 5678, 42, 7)
		srv.SetHolding(5, 0)
		srv.SetCoil(0, true)

		fmt.Printf("modbus udp slave (%s) listening on %s\n", framing, srv.Addr())
		fmt.Println("  holding[0]=1234  [1]=5678  [2]=42  [3]=7  [5]=writable")
		fmt.Println("  自检: uic mbread -transport udp -addr", srv.Addr(), "-area holding -offset 0 -qty 1")
		fmt.Println("  Ctrl+C 停止")
		<-ctx.Done()
		_ = srv.Close()
		return
	}

	srv, err := sim.NewServer(addr, size)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动模拟从站失败: %v\n", err)
		os.Exit(1)
	}
	// 与 examples/modbus-loopback.json 对应的初始值。
	srv.SetHolding(0, 1234, 5678, 42, 7)
	srv.SetHolding(5, 0)
	srv.SetCoil(0, true)

	fmt.Printf("modbus tcp slave listening on %s\n", srv.Addr())
	fmt.Println("  holding[0]=1234  [1]=5678  [2]=42  [3]=7  [5]=writable")
	fmt.Println("  coil[0]=true")
	fmt.Println("  holding[10] 每秒自增，可用于观察 SSE")
	fmt.Println("  Ctrl+C 停止")

	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		var n uint16
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				n++
				srv.SetHolding(10, n)
			}
		}
	}()

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simMC 启动内置 MC 3E 从站。初始值与 examples/mc.json 对应，便于
// `./uic sim -protocol mc -listen 127.0.0.1:5000 &` 之后直接跑 `./uic -config
// examples/mc.json` 观察链路。
func simMC(addr string) {
	srv, err := mcsim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 MC 从站失败: %v\n", err)
		os.Exit(1)
	}
	srv.SetWord("d", 0, 1234)
	srv.SetWord("d", 1, 5678)
	// float32 48.0 的 IEEE 大端是 42 40 00 00；MC 按「低字在前」存储，
	// 因此低字 0x0000 放 d2、高字 0x4240 放 d3，网关按 CDAB 读回 48.0。
	srv.SetWord("d", 2, 0x0000)
	srv.SetWord("d", 3, 0x4240)
	srv.SetBit("m", 0, true)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("mc 3e slave listening on %s\n", srv.Addr())
	fmt.Println("  d[0]=1234  d[1]=5678  d[2..3]=float32(48.0, CDAB)  m[0]=true")
	fmt.Println("  Ctrl+C 停止")

	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		var n uint16
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				n++
				srv.SetWord("d", 10, n)
			}
		}
	}()

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simFINS 启动内置 FINS/TCP 从站。初始值与 examples/fins.json 对应，
// 便于 `./uic sim -protocol fins -listen 127.0.0.1:9600 &` 之后直接跑
// `./uic -config examples/fins.json` 观察链路。
// finsSlave 收窄 TCP/UDP 两种 FINS 从站的公共面：初始值与自增循环对
// 信封无感，只有监听方式不同。
type finsSlave interface {
	Addr() string
	SetWord(area string, index int, v uint16)
	SetBit(area string, word, bit int, v bool)
	Close() error
}

func simFINS(addr string, udp bool) {
	var srv finsSlave
	if udp {
		s, err := finsim.NewUDPServer(addr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "启动 FINS/UDP 从站失败: %v\n", err)
			os.Exit(1)
		}
		srv = s
	} else {
		s, err := finsim.NewServer(addr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "启动 FINS 从站失败: %v\n", err)
			os.Exit(1)
		}
		srv = s
	}
	srv.SetWord("dm", 0, 1234)
	srv.SetWord("dm", 1, 5678)
	// float32 48.0 = 0x42400000；FINS 低字在前：DM2=0x0000，DM3=0x4240。
	srv.SetWord("dm", 2, 0x0000)
	srv.SetWord("dm", 3, 0x4240)
	srv.SetBit("cio", 0, 0, true)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	kind := "fins/tcp"
	if udp {
		kind = "fins/udp"
	}
	fmt.Printf("%s slave listening on %s\n", kind, srv.Addr())
	fmt.Println("  DM0=1234  DM1=5678  DM2..3=float32(48.0, low word first)  CIO0.0=true")
	fmt.Println("  DM10 每秒自增，可用于观察 SSE")
	fmt.Println("  Ctrl+C 停止")

	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		var n uint16
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				n++
				srv.SetWord("dm", 10, n)
			}
		}
	}()

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simS7 启动内置 S7 从站。初始值刻意覆盖常见类型：REAL/INT/DINT/
// STRING/位/字，这样 examples/s7.json 一跑起来就能看到每一类都对。
func simS7(addr string, pduLen int) {
	srv, err := sims7.NewServer(addr, pduLen)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 S7 模拟从站失败: %v\n", err)
		os.Exit(1)
	}
	srv.SetBytes(0x84, 1, 0, float32Bytes(12.5))
	srv.SetBytes(0x84, 1, 4, []byte{0xFF, 0xFD})             // INT16 -3
	srv.SetBytes(0x84, 1, 6, []byte{0x00, 0x01, 0x86, 0xA0}) // DINT 100000
	srv.SetBytes(0x84, 1, 10, []byte("PUMP-01\x00"))
	srv.SetBytes(0x84, 2, 0, []byte{0xBE, 0xEF})
	srv.SetBytes(0x81, 0, 0, []byte{0x00, 0x2A})
	srv.SetBit(0x83, 0, 0, 3, true)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("s7 slave listening on %s (pdu=%d)\n", srv.Addr(), srv.PDULen())
	fmt.Println("  DB1.DBD0=12.5  DB1.DBW4=-3  DB1.DBD6=100000  DB1.DBB10=\"PUMP-01\"")
	fmt.Println("  DB2.DBW0=0xBEEF  IW0=42  M0.3=true")
	fmt.Println("  DB1.DBD0 每秒变化，可用于观察 SSE")
	fmt.Println("  Ctrl+C 停止")

	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		i := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				i++
				srv.SetBytes(0x84, 1, 0, float32Bytes(float32(12.5+float64(i%10)/10)))
			}
		}
	}()

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

func float32Bytes(v float32) []byte {
	bits := math.Float32bits(v)
	return []byte{byte(bits >> 24), byte(bits >> 16), byte(bits >> 8), byte(bits)}
}

// simOPCUA 启动内置 OPC UA 服务端。它实现的是「无安全策略 + 匿名」这一
// 最小可用面，正好覆盖现场最常见的一类服务端（老 PLC 网关、测试桩、
// 演示服务器），也是驱动侧当前支持的范围。
//
// 初始值刻意做成混合类型（double / int32 / bool / string），
// 这样 examples/opcua.json 一跑起来就能逐类核对类型映射是否正确。
func simOPCUA(addr string) {
	srv, err := opcuaserver.NewSimulator(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 OPC UA 模拟服务端失败: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("opc ua server listening on %s\n", srv.Addr())
	fmt.Println("  ns=2;s=Plant.Temperature=21.5 (double, 只读)")
	fmt.Println("  ns=2;s=Plant.Counter=0        (int32, 每秒自增)")
	fmt.Println("  ns=2;s=Plant.Running=true     (bool, 只读)")
	fmt.Println("  ns=2;s=Plant.Label=\"SIM-01\"   (string, 可写)")
	fmt.Println("  ns=2;s=Plant.Setpoint=60      (double, 可写)")
	fmt.Println("  ns=0;i=2258 CurrentTime 每秒刷新，可用于观察 SSE")
	fmt.Println("  Ctrl+C 停止")

	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		var n int32
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				n++
				srv.Set("ns=2;s=Plant.Counter", ua.Variant{Type: ua.TypeInt32, Int: int64(n)})
				srv.Set("ns=0;i=2258", ua.Variant{Type: ua.TypeDateTime, Time: time.Now()})
			}
		}
	}()

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simMQTT 启动内置 MQTT Broker 并周期性发布一组演示点位。
//
// 与 Modbus/S7/OPC UA 的内置从站同一个用途：让 examples/mqtt-southbound.json
// 不用先装 mosquitto 就能跑通「订阅 → 采集 → REST/SSE」整条链。
//
// 演示载荷刻意分两种形态，因为南向驱动必须同时支持：
//   - 纯文本标量（大量存量设备就是这么发的）；
//   - JSON 对象（新一点的边缘网关会一次发多个字段）。
//
// setpoint 模拟「可写点位」：Broker 收到网关发来的 PUBLISH 就更新本地状态，
// 下一次周期上报时把新值报回去。真实设备的闭环也是这样——写入只是发命令，
// 值是否生效要看设备下一次上报。没有这一步回显，示例里的写穿透永远只能停在
// uncertain，看的人会误以为写入坏了。
func simMQTT(addr string) {
	var (
		mu       sync.Mutex
		setpoint = 60.0
	)

	// echo 是「设备采纳写入后立刻上报」的回调。真实设备两种做法都有：
	// 等下一个上报周期（确认会晚一拍）、或变化即报（确认立刻成功）。这里
	// 用后者，好让示例里的写穿透能当场闭环。
	var echo func(string, float64)

	srv, err := simmqtt.New(addr, simmqtt.Options{
		OnMessage: func(m simmqtt.Message) {
			if m.Topic != "plant/line1/setpoint" {
				return
			}
			v, perr := strconv.ParseFloat(strings.TrimSpace(string(m.Payload)), 64)
			if perr != nil {
				return
			}
			mu.Lock()
			setpoint = v
			mu.Unlock()
			if echo != nil {
				echo(m.Topic, v)
			}
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 MQTT 模拟 Broker 失败: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	echo = func(topic string, v float64) {
		srv.Publish(topic, []byte(strconv.FormatFloat(v, 'g', -1, 64)), 1, false)
	}

	fmt.Printf("mqtt broker listening on %s (tcp://%s)\n", srv.Addr(), srv.Addr())
	fmt.Println("  周期发布（每秒一次）：")
	fmt.Println("    plant/line1/temp     \"21.0\"~\"21.9\"  纯文本标量")
	fmt.Println("    plant/line1/counter  \"N\"               每秒自增")
	fmt.Println("    plant/line1/state    {\"running\":true,\"mode\":\"auto\",\"cycle\":N}  JSON 对象")
	fmt.Println("    plant/line1/setpoint \"60\"              可写：向该主题发布即被采纳")
	fmt.Println("  Ctrl+C 停止")

	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		var n int
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				n++
				mu.Lock()
				sp := setpoint
				mu.Unlock()
				srv.Publish("plant/line1/temp",
					[]byte(fmt.Sprintf("%.1f", 21.0+float64(n%10)*0.1)), 1, false)
				srv.Publish("plant/line1/counter", []byte(strconv.Itoa(n)), 1, false)
				srv.Publish("plant/line1/state",
					[]byte(fmt.Sprintf(`{"running":true,"mode":"auto","cycle":%d}`, n)), 1, false)
				srv.Publish("plant/line1/setpoint",
					[]byte(strconv.FormatFloat(sp, 'g', -1, 64)), 1, false)
			}
		}
	}()

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simENIP 启动内置 EtherNet/IP（CIP 显式报文）从站。初始值与
// examples/enip.json 对应，便于 `./uic sim -protocol enip -listen
// 127.0.0.1:44818 &` 之后直接跑 `./uic -config examples/enip.json`。
func simENIP(addr string) {
	srv, err := enipsim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 EtherNet/IP 从站失败: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("ethernet/ip cip slave listening on %s\n", srv.Addr())
	fmt.Println("  DINT_TAG=1234  INT_TAG=5678  REAL_TAG=48.0  BOOL_TAG=true")
	fmt.Println("  STRING_TAG=\"PUMP-01\"  DINT_ARRAY=[10,20,30,40]")
	fmt.Println("  COUNTER 每秒自增，可用于观察 SSE")
	fmt.Println("  Ctrl+C 停止")

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simIEC104 启动内置 IEC 60870-5-104（TCP）从站。
//
// 默认对象表覆盖了监视方向的主要类型（短浮点、标度化、单点、双点、累计量、
// 带时标）与控制方向的三种命令（单点、短浮点、标度化），初始值与
// examples/iec104.json 一一对应，便于「起从站 → 跑网关 → 看点位」。
func simIEC104(addr string) {
	srv, err := iec104sim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 IEC 104 从站失败: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("iec 60870-5-104 slave listening on %s (CA=1)\n", srv.Addr())
	fmt.Println("  监视方向：1001=42.5  1002=7.25  1003=1234(标度化)  1004=0.5(取代)")
	fmt.Println("            1005=-3.5(带时标)  2001=on  2002=off  2003=double 2(可遥控)")
	fmt.Println("            2004=double 1  3001=1000(累计量，每秒自增)")
	fmt.Println("  控制方向：4001=单点  4002=短浮点设定值  4003=标度化设定值（可写）")
	fmt.Println("  Ctrl+C 停止")

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simIEC101 启动内置串行远动从站（FT1.2，经 TCP 透传承载）。
//
// 串口服务器把一条 RS-485 总线原样透传到以太网，因此用 TCP 承载内置从站
// 不是「另造一个协议」：分帧、校验、轮询语义与真实串口完全一致，现场
// 自检与自动化测试可以共用同一套代码。默认对象表与 examples/iec101.json
// 一一对应，覆盖监视方向（短浮点、标度化、单点、双点、带时标、累计量）
// 与控制方向的三种命令。
//
// 从站只会在被点名时说话——这正是主站驱动要复现的语义，也是「连上了但
// 没有数据」最常见的误解来源：没有 `iec101read` 去轮询，链路看起来是死的。
func simIEC101(addr string) {
	srv, err := iec101sim.NewServer(addr, iec101sim.WithAutoIncrement(true))
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 IEC 101 从站失败: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("iec 60870-5-101 slave listening on %s (link addr 1, CA 1)\n", srv.Addr())
	fmt.Println("  剖面：链路地址 1 字节 / 公共地址 1 字节 / IOA 2 字节 / 无源发地址")
	fmt.Println("  监视方向：1001=42.5  1002=7.25  1003=1234(标度化)  1004=0.5(取代)")
	fmt.Println("            1005=-3.5(带时标)  2001=on  2002=off  2003=double 2(可遥控)")
	fmt.Println("            2004=double 1  3001=1000(累计量，每秒自增)")
	fmt.Println("  控制方向：4001=单点  4002=短浮点设定值  4003=标度化设定值（可写）")
	fmt.Printf("  自检：   uic iec101read -addr %s\n", srv.Addr())
	fmt.Println("  注意：从站不会主动发送，必须由主站轮询（这条命令就是那个主站）")
	fmt.Println("  Ctrl+C 停止")

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simMewtocol 启动内置 Mewtocol 从站（计算机链接方式，经 TCP 透传承载）。
//
// 与其它内置从站同理由：现场把一条 RS-485 总线原样透传到以太网，因此用
// TCP 承载不是「另造一个协议」——分帧、BCC、站号过滤与真实串口完全一致。
// 默认值对应 examples/mewtocol.json：DT0..2 是 0063/3344/000A，X0.1 与 X0.5
// 为 on，Y0.0 为 off（可经 WCS 单点写）。
func simMewtocol(addr string) {
	srv, err := mewsim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 Mewtocol 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	// 与 examples/mewtocol.json 对应的初始值。字内是低字节在前，但这里
	// 用 SetWord 写的是「规范值」，从站内部按大端存储、线上自动换序。
	srv.SetWord("dt", 0, 0x0063)
	srv.SetWord("dt", 1, 0x3344)
	// DT2..DT3 是一个 32 位浮点：25.5 的位模式是 0x41CC0000，协议按
	// 「低字在前」存，所以字 2 是低半 0x0000、字 3 是高半 0x41CC。
	srv.SetWord("dt", 2, 0x0000)
	srv.SetWord("dt", 3, 0x41CC)
	srv.SetBit("x", 1, true)
	srv.SetBit("x", 5, true)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("mewtocol slave listening on %s (station 1)\n", srv.Addr())
	fmt.Println("  字区：DT0=0x0063  DT1=0x3344  DT2..DT3=25.5(float32)")
	fmt.Println("  接点：X0.1=on  X0.5=on  Y0.0=off（Y 可经 WCS 写）")
	fmt.Printf("  自检：   uic mewtocolread -addr %s -area dt -offset 0 -qty 3\n", srv.Addr())
	fmt.Println("  Ctrl+C 停止")

	<-ctx.Done()
	slog.Info("sim_stopped")
}

// simHostLink 启动内置 Host Link FINS 从站（经 TCP 透传承载）。
//
// 与 Mewtocol 从站同理由：现场把一条 RS-232/RS-485 线原样透传到以太网，因此
// 用 TCP 承载不是「另造一个协议」——分帧（`*`+CR）、FCS、单元号过滤、结束码
// 与真实串口完全一致。初始值对应 examples/hostlink.json：DM0..1 是
// 0x1234/0x5678，DM2 是 3.14 的低半字（DM2..3 组成一个 float32），
// CIO0.1 与 CIO0.5 为 on。
func simHostLink(addr string) {
	// 单元号固定 0：单机直连时出厂单元号就是 0。
	srv, err := hlsim.NewServer(addr, 0)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 Host Link 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	srv.SetWord("dm", 0, 0x1234)
	srv.SetWord("dm", 1, 0x5678)
	// 3.14 的 float32 位模式是 0x4048F5C3；FINS 内存区按「字内大端、低字
	// 在前」存放，所以 DM2 是低半 0xF5C3、DM3 是高半 0x4048。
	srv.SetWord("dm", 2, 0xF5C3)
	srv.SetWord("dm", 3, 0x4048)
	srv.SetBit("cio", 0, 1, true)
	srv.SetBit("cio", 0, 5, true)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("host link (FINS) slave listening on %s (unit 0)\n", srv.Addr())
	fmt.Println("  内存区：DM0=0x1234  DM1=0x5678  DM2..DM3=3.14(float32)  DM10=可写")
	fmt.Println("  位    ：CIO0.1=on  CIO0.5=on  CIO0.0=off（可写）")
	fmt.Printf("  自检：   uic hostlinkread -addr %s -unit 0 -area dm -offset 0 -qty 2\n", srv.Addr())
	fmt.Println("  注意：单元号不匹配时从站完全不回应（与真机一致），所以 -unit 必须是 0")
	fmt.Println("  Ctrl+C 停止")

	<-ctx.Done()
	slog.Info("sim_stopped")
}

// simFacon 启动内置永宏 FACON 从站（经 TCP 透传承载）。
//
// 与 Mewtocol 从站同理由：现场把一条 RS-232/RS-485 线原样透传到以太网，因此
// 用 TCP 承载不是「另造一个协议」——分帧、LRC、站号过滤与真实串口完全一致。
// 默认值对应 examples/facon.json：D0=0063H、D1=3344H、D2=000AH，M100/M102
// 为 on（位区按点号，命令 44/45 直接读写）。
func simFacon(addr string) {
	srv, err := faconsim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 FACON 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	srv.SetWord("d", 0, 0x0063)
	srv.SetWord("d", 1, 0x3344)
	srv.SetWord("d", 2, 0x000A)
	srv.SetBit("m", 100, true)
	srv.SetBit("m", 102, true)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("facon slave listening on %s (station 1)\n", srv.Addr())
	fmt.Println("  字区：D0=0x0063  D1=0x3344  D2=0x000A")
	fmt.Println("  位区：M100=on  M102=on（按点号寻址）")
	fmt.Printf("  自检：   uic faconread -addr %s -area d -offset 0 -qty 3\n", srv.Addr())
	fmt.Printf("           uic faconread -addr %s -area m -offset 100 -qty 8 -type bool\n", srv.Addr())
	fmt.Println("  Ctrl+C 停止")

	<-ctx.Done()
	slog.Info("sim_stopped")
}

// simKeyence 启动内置 KV 上位链路从站（TCP，默认由 -listen 指定）。
func simKeyence(addr string) {
	srv, err := keyencesim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 KV 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	// 与 examples/keyence.json 对应的初始值。字区按 16 位字预置；DM0..1 是
	// 一个 32 位值 0x12345678（低字在前），DM2..3 是 float32 25.5。
	srv.SetWord("dm", 0, 0x5678)
	srv.SetWord("dm", 1, 0x1234)
	srv.SetWord("dm", 2, 0x0000)
	srv.SetWord("dm", 3, 0x41CC)
	srv.SetBit("r", 100, true) // 通道 1 位 0
	srv.SetBit("r", 102, true) // 通道 1 位 2

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("keyence (KV host link) slave listening on %s\n", srv.Addr())
	fmt.Println("  字区：DM0..DM1=0x12345678（32 位）  DM2..DM3=25.5（float32）")
	fmt.Println("  位区：R100=on  R102=on（通道 1 位 0/位 2）")
	fmt.Printf("  自检：   uic keyenceread -addr %s -area dm -offset 0 -qty 4\n", srv.Addr())
	fmt.Printf("           uic keyenceread -addr %s -area r -offset 1 -bit 0 -qty 4 -type bool\n", srv.Addr())
	fmt.Println("  Ctrl+C 停止")
	<-ctx.Done()
	slog.Info("sim_stopped")
}

// simDNP3 启动内置 DNP3 从站（IEEE 1815，TCP 20000）。
//
// 初始值与 examples/dnp3.json 一一对应：先起这个从站，再跑
// `./uic -config examples/dnp3.json`，就能看到点位被正常采集；默认点表
// 每秒变化一次（二进制输入 0 翻转、计数器 0 自增），用来观察事件轮询、
// 应用层确认与 SSE。
func simDNP3(addr string) {
	srv, err := dnp3sim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 DNP3 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("dnp3 slave listening on %s (link address 1)\n", srv.Addr())
	fmt.Println("  binary-input:    [0]=on(类1) [1]=off(类1) [2]=on [3]=off")
	fmt.Println("  double-bit-input:[0]=1(分) [1]=2(合)")
	fmt.Println("  binary-output:   [0]=off [1]=off（可 CROB 直接控制）")
	fmt.Println("  counter:         [0]=1000(类3，每秒自增) [1]=42")
	fmt.Println("  frozen-counter:  [0]=900（组 21，结算周期冻结值，只读）")
	fmt.Println("  analog-input:    [0]=42.5 [1]=7.25 [2]=-3.5 [3]=1234（类2）")
	fmt.Println("  analog-output:   [0]=0（可组 41 直接控制）")
	fmt.Printf("  自检：   uic dnp3read -addr %s\n", srv.Addr())
	fmt.Println("  Ctrl+C 停止")

	<-ctx.Done()
	slog.Info("sim_stopped")
}

// simCoAP 启动内置 CoAP 服务端（明文 UDP 5683）。
//
// 初始值与 examples/coap.json 一一对应：先起这个服务端，再跑
// `./uic -config examples/coap.json`，就能看到 text/JSON/selector/bytes
// 与可写资源都被正常采集。`/large` 有 3000 字节，用来观察 Block2 续读；
// `/separate` 先回空 ACK 再发分离响应；`/reset` 用来观察 RST 分类。
func simCoAP(addr string) {
	srv, err := coapsim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 CoAP 服务端失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("coap server listening on %s\n", srv.Addr())
	fmt.Println("  /sensors/temp=21.5  /sensors/humidity=45.0（text/plain）")
	fmt.Println("  /sensors/env={\"temperature\":21.5,...}（application/json，可用 selector）")
	fmt.Println("  /actuator/valve=false  /actuator/setpoint=0（可 PUT）")
	fmt.Println("  /actuator/trigger=false（可 POST）  /config={...}（可 PUT，JSON）")
	fmt.Println("  /blob=0x000102ff（application/octet-stream）")
	fmt.Println("  /large=3000 字节（Block2，块大小 128）  /separate（空 ACK + 分离响应）")
	fmt.Println("  /reset（回 RST）  /.well-known/core（资源发现）")
	fmt.Printf("  自检：   uic coapread -addr %s -discover\n", srv.Addr())
	fmt.Printf("           uic coapread -addr %s -path /actuator/setpoint -write 42\n", srv.Addr())
	fmt.Println("  Ctrl+C 停止")

	<-ctx.Done()
	slog.Info("sim_stopped")
}

// simKNX 启动内置 KNXnet/IP 网关（TUNNELING over UDP 3671）。
//
// 它不模拟整条总线，只模拟「一台网关 + 若干组地址对象」：收到
// TUNNELLING_REQUEST 就回 TUNNELLING_ACK，再按组地址对象回 GroupValueResponse，
// 或者把写入落到对象上并广播一条 GroupValueWrite。
//
// 初始值与 examples/knx.json 一一对应。注意每个点位都带 `@DPT`：组地址在
// 总线上不携带类型，21.5 到底是 9.001（温度）还是 14.056（功率）只能由
// 点表声明，猜错不会报错，只会读出一个荒谬的数。
func simKNX(addr string) {
	srv, err := knxsim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 KNX 网关失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("knxnet/ip gateway listening on %s (tunnelling, 组地址读写)\n", srv.Addr())
	for _, o := range knxsim.DefaultObjects() {
		fmt.Printf("  %-7s @%-7s %s\n", o.Group, o.DPT, o.Label)
	}
	fmt.Println("  行为：GroupValueRead → GroupValueResponse；GroupValueWrite → 更新对象并广播；")
	fmt.Println("        未知组地址读静默（客户端超时），写被转发但不落地")
	fmt.Println("  序号：8 位严格校验；重传只重发 ACK，不重复执行")
	fmt.Printf("  自检：   uic knxread -addr %s -group 2/1/1 -dpt 9.001\n", srv.Addr())
	fmt.Printf("           uic knxread -addr %s -group 1/1/1@1.001 -write on\n", srv.Addr())
	fmt.Printf("           uic knxread -addr %s -probe\n", srv.Addr())
	fmt.Println("  Ctrl+C 停止")

	<-ctx.Done()
	slog.Info("sim_stopped")
}

// simDLT645 启动内置电能表从站（DL/T 645-2007）。
//
// 用 TCP 而不是串口，是因为自检的目的在于验证「主站的帧、DI、时序」是否
// 正确，而不是验证 USB 转 485 的驱动装没装。现场把串口服务器当透传用时
// 走的也是同一条字节流，因此这里的行为与真表一致：地址不匹配静默、数据
// 项只读、超长数据块分帧、广播命令执行但不应答。
//
// 初始值与 examples/dlt645.json 一一对应：先起这个从站，再跑
// `./uic -config examples/dlt645.json`，就能看到点位被正常采集。
func simDLT645(addr string) {
	srv, err := dlt645sim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 DL/T 645 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("dl/t 645-2007 meter slave listening on %s (表地址 %s)\n", srv.Addr(), srv.Address())
	fmt.Println("  电能量：00000000=123456.78 组合有功总电能  00010000=123456.78 正向有功总电能")
	fmt.Println("         00020000=0 反向有功总电能  00030000=43.21 组合无功1总电能")
	fmt.Println("  瞬时量：02010100=220.0V A 相  02020100=5.123A A 相  02030000=1.2345kW 总有功")
	fmt.Println("         02060000=0.985 功率因数  02800002=50.00Hz 频率")
	fmt.Println("  需量：  01010000=12.3456kW（11-07 12:00）")
	fmt.Println("  可写：  04000101 日期时间（密码 P0..P2 全 0）  04000401 通信地址  04000B01 第 1 结算日")
	fmt.Println("  注意：  只应答本表地址；广播校时应答静默但生效；地址不匹配时静默")
	fmt.Println("  Ctrl+C 停止")

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simCJT188 启动内置户用计量仪表从站（CJ/T 188-2004 水表）。
//
// 用 TCP 而不是串口：自检要验证的是「主站的帧、DI、字段偏移」是否正确，
// 而不是 USB 转 485 装没装。现场把串口服务器当透传用时走的也是同一条
// 字节流，因此从站行为与真表一致：地址不匹配静默、仪表类型决定 901F 的
// 字段布局、阀门与表地址可写、其余 DI 回异常应答。
//
// 初始值与 examples/cjt188.json 一一对应：先起这个从站，再跑
// `./uic -config examples/cjt188.json`，就能看到点位被正常采集。
func simCJT188(addr string) {
	srv, err := cjt188sim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 CJ/T 188 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("cjt/t 188-2004 meter slave listening on %s (表地址 %s, 类型 %02X)\n",
		srv.Addr(), srv.Address(), srv.Type())
	fmt.Println("  901F:0=1234.56 m³ 当前累积流量  901F:5=1200.00 m³ 结算日累积流量")
	fmt.Println("  901F:10=实时时间（随从站时钟）  901F:17=状态字（随阀门状态）")
	fmt.Println("  D120..D12B=上 1..12 月结算日量（1200-n*10 m³）")
	fmt.Println("  可写：A017 阀门（0x55 开 / 0x99 关）  A018 表地址（14 位）")
	fmt.Println("  注意：只应答本表地址；读地址用 T/地址全 AA；其余 DI 回异常应答")
	fmt.Println("  Ctrl+C 停止")

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simMBus 启动内置 M-Bus 虚拟表计。
//
// 初始值与 examples/mbus.json 对应：一台典型热表，8 条记录覆盖 Wh/m³/°C/W/s
// 五类单位与 1/2/4 字节整数 + 日期四种数据域。默认主地址 1，可用 -busAddr 改，
// 用于自检「地址配错」这条路径。
func simMBus(addr string, primary int) {
	if primary < 0 || primary > int(mb.MaxPrimaryAddr) {
		fmt.Fprintf(os.Stderr, "M-Bus 主地址 %d 越界（0..%d）\n", primary, mb.MaxPrimaryAddr)
		os.Exit(2)
	}
	srv, err := mbussim.NewServer(addr, mbussim.WithAddress(byte(primary)))
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 M-Bus 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("mbus meter slave listening on %s (主地址 %d)\n", srv.Addr(), srv.Address())
	fmt.Println("  能量 12345678 Wh   累计量 456.789 m³   供水 90.5 °C   回水 56.1 °C")
	fmt.Println("  瞬时流量 2.5 m³/h  瞬时功率 24.5 kW   运行时间 86400 s   结算日 2024-03-15")
	fmt.Println("  SND_NKE → E5（清零 FCB）；REQ_UD2 → CI=72h 整表；同 FCB 重传回放上一帧")
	fmt.Println("  Ctrl+C 停止")

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simDLMS 启动内置 DLMS/COSEM 虚拟电表（HDLC 三层承载 over TCP）。
//
// 初始值与 examples/dlms.json 对应：一台三相电表的常见对象——正向/反向
// 有功电能（uint32）、三相电压/电流（uint16 + scaler=-1/-2）、总有功功率
// （int32）、功率因数（int16）、电网频率（uint16 + scaler=-2）、表号与
// 固件版本（octet-string / visible-string）、时钟（date_time），外加
// 每个 Register 的 scaler_unit 与 logical_name。
//
// 监听 4051 而不是 4059：真实表的 TCP 端口由串口服务器/DTU 决定，驱动与
// 示例都不写死端口，这里只是给开发机一个不会与其它内置从站冲突的默认值。
//
// 打印的说明刻意写出「本从站不模拟什么」（HLS/GMAC、SET/ACTION、分块读），
// 因为自检最容易被误读成"协议全部实现了"。
func simDLMS(addr string) {
	srv, err := dlmssim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 DLMS 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("dlms meter slave listening on %s (逻辑设备 1，客户端 16，地址域 1 字节)\n", srv.Addr())
	fmt.Println("  电能 12345678 Wh   反向 234567 Wh   无功 987654 varh")
	fmt.Println("  电压 220.1/219.8/220.5 V   电流 5.12/4.98/5.07 A   功率 345.6 W")
	fmt.Println("  功率因数 0.985   频率 50.01 Hz   表号 12345678   固件 V1.0.4")
	fmt.Println("  SNRM → UA；AARQ → AARE（LN + 无安全）；Get-Request → Get-Response")
	fmt.Println("  不模拟：HLS/GMAC 认证、SET/ACTION、分块读")
	fmt.Println("  Ctrl+C 停止")

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simSL651 启动内置 SL 651 遥测站（水文监测数据通信规约）。
//
// 初始值与 examples/sl651.json 对应：一台河道站的定时报要素——瞬时水位
// （Z）、1h 时段降水量（P1）、降水量累计值（PT）、瞬时流量（Q）、状态字
// （ZT）、1h 内每 5min 时段雨量（DRP，批量 HEX）、取排水口水位 1（Z1，
// 整组缺测），外加电源电压（VT）。要素值刻意覆盖了 BCD / HEX / 状态字 /
// 缺测四种编码分支，自检一次就能验证编解码的主要路径。
//
// 默认监听 4001，与仓库里 M-Bus / IEC 101 的内置从站默认端口一致——都是
// 「串口服务器透传」的常见端口。真实站点的端口由 DTU 决定，驱动不写死。
//
// 打印的说明刻意写出「本从站不模拟什么」（配置表、控制命令、图片报、
// M3 多包），因为自检最容易被误读成"协议全部实现了"。
func simSL651(addr string) {
	srv, err := sl651sim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 SL 651 遥测站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st := srv.Station()
	fmt.Printf("sl651 station slave listening on %s (站号 %s，中心站地址 1，密码 1234)\n",
		srv.Addr(), bcdStation(st))
	fmt.Println("  水位 Z=0.127m  时段雨量 P1=0.5mm  累计雨量 PT=123.4mm  流量 Q=1234.567m³/s")
	fmt.Println("  状态字 ZT=0x00000001  5min 雨量 DRP=2.5/5.0/缺测…  取排水位 Z1=缺测  电压 VT=12.10V")
	fmt.Println("  37H 查询全部 → 同形应答；38H 查询时段 → 同形应答；3AH 查询指定要素 → 只回点名要素")
	fmt.Println("  不模拟：配置表（40~43H）、控制命令（4C~4FH）、图片报（36H）、M3 多包、ASCII 帧")
	fmt.Println("  Ctrl+C 停止")
	fmt.Printf("  自检：   uic sl651read -addr %s -station %s -probe\n", srv.Addr(), bcdStation(st))

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simToledo 启动一台内置称重仪表（连续输出推送方）。
//
// 衡器连上后按固定频率持续吐 ASCII 连续输出帧（ST,GS,+00149.0kg 之类），不发命令、
// 不应答。默认监听 4001，与仓库里 M-Bus / IEC 101 / SL 651 的内置从站默认端口一致
// ——都是「串口服务器透传」的常见端口。真实秤的端口由 DTU 决定，驱动不写死。
//
// 打印的说明刻意写出「本从站不模拟什么」（二进制 TOLEDO 格式、SICS 命令应答），
// 因为自检最容易被误读成「协议全部实现了」。
func simToledo(addr string) {
	srv, err := toledosim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动称重仪表失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("toledo scale slave listening on %s (连续输出 ~20 帧/秒，ST,GS,+00149.0kg)\n", srv.Addr())
	fmt.Println("  读数：重量 weight=149.0kg  状态 status=ST（稳定）  mode=GS（毛重）  unit=kg  decimals=1")
	fmt.Println("  只读推送：衡器不发命令、不应答；驱动被动收帧，取最新一帧")
	fmt.Println("  不模拟：二进制 TOLEDO 格式（STX 18 字节）、SICS 命令应答、去皮/清零等写操作")
	fmt.Println("  Ctrl+C 停止")
	fmt.Printf("  自检：   uic toledoread -addr %s -probe\n", srv.Addr())
	fmt.Printf("          uic toledoread -addr %s -points weight,status,stable\n", srv.Addr())

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simCustom 启动一台演示用的「私有协议」设备。
//
// 它实现的是 examples/custom.json 里那份示例帧，不是任何厂商规范——
// `custom` 驱动的意义就是「协议由用户用模板定义」，所以这里没有规范可循。
func simCustom(addr string, lenPrefix bool) {
	var srv *customsim.Server
	var err error
	if lenPrefix {
		srv, err = customsim.NewLengthPrefixedServer(addr)
	} else {
		srv, err = customsim.NewServer(addr)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动自定义从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()
	srv.Set(0, 0x00, 0x19) // 25（int16 温度）
	srv.Set(2, 0x00, 0x3C) // 60（uint16 湿度）

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("custom slave listening on %s\n", srv.Addr())
	fmt.Println("  请求：读 AA 01 {addr:2} {count:2} {crc16}   写 AA 02 {addr:2} {data:2} {crc16}")
	if lenPrefix {
		fmt.Println("  应答：AA 01 {len:2 BE} {data:len} {crc16}（长度只数数据字节，不含尾部 CRC）")
	} else {
		fmt.Println("  应答：AA 01 00 {count} {data} {crc16}（定长，长度由请求决定）")
	}
	fmt.Println("  写命令不应答")
	fmt.Println("  内存：offset 0 = 25（int16）  offset 2 = 60（uint16）  offset 4 = 可写")
	fmt.Println("  注意：这不是任何厂商规范，只是 examples/custom.json 的演示对端")
	fmt.Println("  Ctrl+C 停止")
	if lenPrefix {
		fmt.Printf("  自检：   uic customread -addr %s -read 'AA 01 {addr} {count} {crc16}' -skip 4 -len-at 2 -len-bias 2 -trailer 2 -offset 0 -length 2 -type int16\n", srv.Addr())
	} else {
		fmt.Printf("  自检：   uic customread -addr %s -read 'AA 01 {addr} {count} {crc16}' -skip 4 -trailer 2 -offset 0 -length 2 -type int16\n", srv.Addr())
	}

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simHTTP 启动一台演示用的 HTTP 接口（自研网关形状的 JSON + 老式 CGI 形状的
// key=value），对应 examples/http.json。
func simHTTP(addr string) {
	srv, err := httpsim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 HTTP 演示服务失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("http demo service listening on %s\n", srv.URL())
	fmt.Println(`  GET  /api/v1/status   → {"data":{"env":{...},"lines":[...],"running":true}}`)
	fmt.Println("  GET  /cgi-bin/read.cgi → U=220.0&Ep=12345.678&status=ok")
	fmt.Println(`  POST /api/v1/write    → {"value":N}`)
	fmt.Println("  Ctrl+C 停止")
	fmt.Printf("  自检：   uic httpread -addr %s -path /api/v1/status -field data.env.temp,data.env.hum\n", srv.URL())

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// bcdStation 把 5 字节 BCD 站号转成可打印的十进制数（A5 为高位字节）。
//
// 单独写一个是因为 cmd 包不该依赖驱动包内部的 bcdToInt：这条命令只是
// 打印提示，用 strconv 手工拼一次比引一个未导出函数更清楚。
func bcdStation(addr [5]byte) string {
	var n int64
	for _, b := range addr {
		n = n*100 + int64(b>>4)*10 + int64(b&0x0F)
	}
	return strconv.FormatInt(n, 10)
}

// simSNMP 启动内置 SNMP 代理（UDP）。
//
// 默认监听 16161 而不是 161：161 是特权端口，非 root 起不来；改成
// 16161 后，下面的自检命令与 examples/snmp.json 都能在开发机上直接跑。
// 真实设备的端口由 transport.address 决定，驱动不写死端口。
//
// 代理的初始值与 examples/snmp.json 对应：sysDescr/sysUpTime/sysName
// 只读，sysContact/sysLocation 可写，ifTable 里有两块网卡，ifAdminStatus
// 可写。community 不匹配时静默丢弃——这条语义与真实代理一致，也正是
// 「超时先查 community」这条排查建议的依据。
//
// 传了 v3 配置时同时开启 USM：真实代理通常两者都接受，只在需要验证
// 「v1/v2c 被拒绝」时才单独关掉其一。
func simSNMP(addr string, opt snmpsim.Options) {
	srv, err := snmpsim.NewServerWithOptions(addr, opt)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 SNMP 代理失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if opt.V3 == nil {
		fmt.Printf("snmp v1/v2c agent listening on %s (community %q)\n", srv.Addr(), snmpsim.DefaultCommunity)
	} else {
		fmt.Printf("snmp v1/v2c/v3 agent listening on %s (community %q, v3/USM on)\n", srv.Addr(), snmpsim.DefaultCommunity)
		fmt.Printf("  engineID：%x（boots=%d time=%d）\n", srv.EngineID(), 1, 100)
		for name, u := range opt.V3.Users {
			fmt.Printf("  USM 用户：%s（认证 %v，加密 %v）\n", name, u.Auth, u.Priv)
		}
	}
	fmt.Println("  system 组：1.3.6.1.2.1.1.1.0=sysDescr  1.3.6.1.2.1.1.3.0=sysUpTime(TimeTicks)")
	fmt.Println("            1.3.6.1.2.1.1.5.0=sysName  1.3.6.1.2.1.1.7.0=sysServices(INTEGER 72)")
	fmt.Println("  可写：    1.3.6.1.2.1.1.4.0=sysContact  1.3.6.1.2.1.1.6.0=sysLocation")
	fmt.Println("  ifTable： 1.3.6.1.2.1.2.2.1.{1,2,3,4,5,6,7,8,10,16}.{1,2}（两块网卡）")
	fmt.Println("            其中 .7.{1,2}=ifAdminStatus 可写，其余只读")
	fmt.Println("  v1 差异： 缺 OID 回 noSuchName（无 per-varbind 异常），SET 错误码映射到 v1 子集")
	fmt.Println("  Ctrl+C 停止")
	fmt.Println("  自检：   uic snmpread -addr " + srv.Addr() + " -probe")
	if opt.V3 != nil {
		fmt.Println("  v3 自检：uic snmpread -addr " + srv.Addr() + " -version 3 -user <用户> -auth <算法> -authPassword <口令> -probe")
	}

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simSNMPV3 把命令行参数折成 USM 配置；enable 为 false 时返回 nil
// （不开 v3）。
//
// 校验放在这里而不是交给 NewServerWithOptions：参数错时应当给出一条
// 「哪个参数写错了」的中文提示并退出，而不是让代理起不来、客户端
// 超时后再去猜。
func simSNMPV3(enable bool, user, authProto, authPass, privProto, privPass string) *snmpsim.USMConfig {
	if !enable {
		return nil
	}
	fatal := func(format string, a ...any) {
		fmt.Fprintf(os.Stderr, "SNMP v3 参数错误: "+format+"\n", a...)
		os.Exit(2)
	}
	user = strings.TrimSpace(user)
	if user == "" {
		fatal("-user 不能为空")
	}
	a, err := snmpcodec.ParseAuthProtocol(strings.TrimSpace(authProto))
	if err != nil {
		fatal("%v", err)
	}
	p, err := snmpcodec.ParsePrivProtocol(strings.TrimSpace(privProto))
	if err != nil {
		fatal("%v", err)
	}
	if p != snmpcodec.PrivNone && a == snmpcodec.AuthNone {
		fatal("USM 不允许只加密不认证；-priv %s 需要 -auth 是非 none 的算法", privProto)
	}
	ap := secret(strings.TrimSpace(authPass), "UIC_SNMP_AUTH_PASSWORD")
	pp := secret(strings.TrimSpace(privPass), "UIC_SNMP_PRIV_PASSWORD")
	if a != snmpcodec.AuthNone {
		if err := snmpcodec.ValidateSecret("authPassword", ap); err != nil {
			fatal("认证：%v（可用 -authPassword 或环境变量 UIC_SNMP_AUTH_PASSWORD）", err)
		}
	}
	if p != snmpcodec.PrivNone {
		if pp == "" {
			// 与驱动侧一致：加密口令留空时回退到认证口令。
			pp = ap
		}
		if err := snmpcodec.ValidateSecret("privPassword", pp); err != nil {
			fatal("加密：%v", err)
		}
		if need, have := p.KeyLen(), a.KeyLen(); need > have {
			fatal("加密算法 %v 需要 %d 字节密钥，但认证算法 %v 只能给出 %d 字节；请改用 sha256 及以上", p, need, a, have)
		}
	}
	return &snmpsim.USMConfig{Users: map[string]snmpsim.USMUser{
		user: {Name: user, Auth: a, AuthPassword: ap, Priv: p, PrivPassword: pp},
	}}
}

// simMTConnect 启动内置 MTConnect Agent（HTTP + XML，默认端口 5000）。
//
// 用一个定时器模拟「设备侧采样循环」：每秒推进一次主轴位置与温度，压入
// `/sample` 环形缓冲。这样 `mtconnectread -sample` 能看到真实的变化，
// 而不是每次读到的都是同一份快照。工具（Ctrl+C 停止前）通过 SIGINT 退出。
func simABB(addr string) {
	srv, err := abbsim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 ABB RWS 虚拟控制器失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("abb rws virtual controller listening on %s\n", srv.Addr())
	fmt.Printf("  资源：rw/panel/ctrlstate=motoron  rw/panel/speedratio=100  rw/panel/opmode=AUTO  rw/rapid/execution=stopped\n")
	fmt.Printf("  认证：HTTP Digest（MD5, qop=auth），默认凭据 %q / %q\n", abbsim.DefaultUser, abbsim.DefaultPass)
	fmt.Println("  只读：模拟 4 个状态资源；写动作 / IO 信号 / RAPID 变量不模拟")
	fmt.Println("  Ctrl+C 停止")
	fmt.Printf("  自检：   uic abbread -addr %s -probe      （Digest + HAL 链路自检）\n", srv.Addr())
	fmt.Printf("           uic abbread -addr %s              （读全部 4 资源）\n", srv.Addr())
	fmt.Printf("  整机：   uic -config examples/abb-rws-loopback.json（该示例指向 127.0.0.1:15023）\n")

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

func simMTConnect(addr string) {
	srv, err := mtconnetsim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 MTConnect Agent 失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("mtconnect agent listening on %s\n", srv.URL())
	fmt.Println("  设备：VMC-3AXIS (uuid VMC-3AXIS-001) — 三轴立式加工中心（模拟）")
	fmt.Println("  资源：/probe（模型）  /current（当前快照）  /sample（序号窗口）")
	fmt.Println("  数据项：avail exec program mode | alm(条件) | Xabs..Zload | Sspeed/Sload | temp | toolOffset")
	fmt.Println("  toolOffset 初始 UNAVAILABLE；主轴位置/温度由定时器每秒推进")
	fmt.Println("  Ctrl+C 停止")
	fmt.Printf("  自检：   uic mtconnectread -addr %s -probe\n", srv.Addr())
	fmt.Printf("           uic mtconnectread -addr %s -current\n", srv.Addr())

	// 模拟设备侧采样：让 /sample 的序号窗口与 /current 随时间变化。
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	go func() {
		pos := 12.3
		temp := 24.5
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pos += 0.05
				if pos > 20 {
					pos = 0
				}
				temp += 0.1
				if temp > 30 {
					temp = 20
				}
				_ = srv.SetValue("Xabs", strconv.FormatFloat(pos, 'f', 4, 64))
				_ = srv.SetValue("temp", strconv.FormatFloat(temp, 'f', 1, 64))
				srv.Tick()
			}
		}
	}()

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simADS 启动内置 ADS/AMS 服务端（TCP）。
//
// 默认监听 48898（AMS/TCP 的标准端口），NetId 用 127.0.0.1.1.1、AMS 端口
// 851——与 examples/ads.json、adsread 的默认值一致。变量表见
// internal/sim/ads.loadDefaults：INT16/REAL/LREAL/BOOL/STRING/数组各一份，
// 其中 nSetpoint / fSpeed / bRun / sName / arr[2] 可写。
//
// 仿真端不实现符号表上传与通知订阅（本驱动也不做），未知 IndexGroup 一律
// 回 invalid group；但句柄、只读标记、长度校验与错误码都与真实设备一致。
func simADS(addr string) {
	srv, err := adssim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 ADS 服务端失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("ads/ams server listening on %s (NetId %s, AMS port %d)\n", srv.Addr(), srv.NetID(), srv.Port())
	fmt.Println("  可读：MAIN.nCounter INT16=1234  MAIN.fTemperature REAL=23.5  MAIN.bEnable BOOL=1")
	fmt.Println("        MAIN.sRecipe STRING(80)=\"batch-42\"  MAIN.arr[0..3] INT16=10/20/30/40")
	fmt.Println("  可写：MAIN.nSetpoint INT16=500  MAIN.fSpeed LREAL=1450.75  MAIN.bRun BOOL=0")
	fmt.Println("        MAIN.sName STRING(80)=\"uic-sim\"  MAIN.arr[2]（其余数组元素只读）")
	fmt.Println("  句柄：按变量名分配，PLC 重启（本仿真里是 InvalidateHandles）后失效")
	fmt.Println("  Ctrl+C 停止")
	fmt.Println("  自检：   uic adsread -addr " + srv.Addr() + " -probe")
	fmt.Println("  读点位： uic adsread -addr " + srv.Addr() + " -symbol MAIN.nCounter:int16,MAIN.sRecipe:string:81")

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simSECS 启动内置 HSMS/SECS-II 设备（TCP 5000）。
//
// 初始值与 examples/secs.json 一一对应：先起这个从站，再跑
// `./uic -config examples/secs.json`，就能看到状态变量与设备常数被正常采集。
//
// 用 TCP 而不是真实设备的串口/网口无差别：HSMS 本来就是 TCP 之上的会话层，
// 这里验证的正是「帧头、系统字节配对、Select 前置、应答 W 位清零」这些线上
// 语义。设备主动推送（S6F11/S5F1）需要外部触发，仿真里没有定时器——它刻意
// 保持「只应答」，这样自检结果不会被异步消息干扰。
func simSECS(addr string) {
	simSECSWithOptions(addr, secssim.Options{})
}

func simSECSWithOptions(addr string, opt secssim.Options) {
	srv, err := secssim.NewServerWithOptions(addr, opt)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 SECS 服务端失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("hsms/secs-ii equipment listening on %s\n", srv.Addr())
	fmt.Println("  状态变量（S1F3/S1F4，只读）：1=温度 U4 25   2=运行状态 A \"RUN\"   3=读数 F4 21.5")
	fmt.Println("  设备常数（S2F13/S2F14 读，S2F15/S2F16 写）：10=温度上限 U4 300   11=模式 A \"AUTO\"")
	fmt.Println("  控制消息：Select / Deselect / Linktest / Separate；未选中时 DATA 回 Reject")
	fmt.Println("  Ctrl+C 停止")
	fmt.Printf("  自检：   uic secsread -addr %s -probe\n", srv.Addr())
	fmt.Printf("           uic secsread -addr %s -id 1,2,3\n", srv.Addr())
	fmt.Printf("           uic secsread -addr %s -object ecid -id 10,11 -write 350\n", srv.Addr())

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simBACnet 启动内置 BACnet/IP（UDP）从站。初始值与 examples/bacnet.json
// 对应，便于 `./uic sim -protocol bacnet -listen 127.0.0.1:47808 &` 之后
// 直接跑 `./uic -config examples/bacnet.json`。
func simBACnet(addr string) {
	srv, err := bacnetsim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 BACnet/IP 从站失败: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("bacnet/ip slave listening on %s\n", srv.Addr())
	fmt.Println("  analog-input:1.present-value=42.5  object-name=\"AI-1\"  units=62")
	fmt.Println("  analog-value:2.present-value=0（可写）  priority-array 16 级")
	fmt.Println("  binary-input:1.present-value=1（active）  character-string:1=\"PUMP-01\"（可写）")
	fmt.Println("  analog-value:3 每秒自增，可用于观察 SSE")
	fmt.Println("  Ctrl+C 停止")

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// simBACnetMSTP 启动内置 BACnet MS/TP 从站（TCP 透传）。
//
// 初始值与 examples/bacnet-mstp.json 对应：先起这个从站，再跑
// `./uic -config examples/bacnet-mstp.json`，就能看到点位被正常采集。
//
// 它模拟的是**从站**（MAC 128），不是主站：不产生令牌、不参与令牌环、
// 不应答 PollForMaster。这与驱动的「单主站轮询从站」定位配套——若这里
// 也开始维护令牌，两边就会在一条假总线上互相等令牌，自检反而更难。
func simBACnetMSTP(addr string) {
	srv, err := bacnetmstpsim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 BACnet MS/TP 从站失败: %v\n", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("bacnet mstp slave listening on %s\n", srv.Addr())
	for _, mac := range srv.MACs() {
		fmt.Printf("  从站 MAC %d（不应答 Token/PollForMaster，只应答发给本机的数据帧）\n", mac)
	}
	fmt.Println("  analog-input:1.present-value=42.5  object-name=\"AI-1\"  units=62")
	fmt.Println("  analog-value:2.present-value=0（可写）  priority-array 16 级")
	fmt.Println("  binary-input:1.present-value=1（active）  character-string:1=\"PUMP-01\"（可写）")
	fmt.Println("  analog-value:3 每秒自增，可用于观察 SSE")
	fmt.Println("  Ctrl+C 停止")
	fmt.Printf("  自检：   uic mstpread -addr %s -mac 128 -probe\n", srv.Addr())
	fmt.Printf("           uic mstpread -addr %s -mac 128 -type analog-input -instance 1\n", srv.Addr())

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}

// 初始值与 examples/iec61850.json 一一对应：先起这个从站，再跑
// `./uic -config examples/iec61850.json`，就能看到对象引用被正常采集。
//
// 它模拟的是一台「最小可用」的 IED：COTP/会话/表示/ACSE/MMS 五段握手、
// 读/写变量、getNameList 模型浏览、有序释放。不做 GOOSE/SV、报告控制块、
// 文件传输、定值组、数据集读写、TLS——这些是独立的子系统，不是「多写几个
// 分支」能覆盖的。
//
// 默认端口 10202 而不是标准的 102：102 是特权端口，普通用户起不了；同时
// 示例配置也用 10202，避免与真实 IED 端口打架。
func simIEC61850(addr string) {
	srv, err := iecsim.NewServer(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动 IEC 61850 从站失败: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = srv.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	fmt.Printf("iec 61850 (mms) ied listening on %s\n", srv.Addr())
	fmt.Println("  逻辑设备 simpleIO（MMS 域）")
	for _, name := range srv.Names() {
		domain, item, ok := strings.Cut(name, "$")
		if !ok {
			continue
		}
		parts := strings.Split(item, "$")
		obj := domain + "/" + parts[0]
		if len(parts) > 1 {
			obj += "." + parts[1]
		}
		if len(parts) > 2 {
			obj += "." + strings.Join(parts[2:], ".")
		}
		fmt.Printf("  %-42s %s\n", obj, name)
	}
	fmt.Println("  行为：读未知对象回 object-non-existent；写只落在已存在的对象上；")
	fmt.Println("        getNameList 每页 3 项，用最后一项做 continueAfter 续读")
	fmt.Println("  Ctrl+C 停止")
	fmt.Printf("  自检：   uic iec61850read -addr %s -probe\n", srv.Addr())
	fmt.Printf("  读点位： uic iec61850read -addr %s -object simpleIO/GGIO1.ST.Ind1.stVal -type bool\n", srv.Addr())
	fmt.Printf("  写点位： uic iec61850read -addr %s -object simpleIO/GGIO1.CO.SPCs.stVal -type bool -write true\n", srv.Addr())
	fmt.Printf("  浏览：   uic iec61850read -addr %s -browse -domain simpleIO\n", srv.Addr())

	<-ctx.Done()
	_ = srv.Close()
	slog.Info("sim_stopped")
}
