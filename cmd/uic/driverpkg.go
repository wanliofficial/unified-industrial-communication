package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"uic/internal/driverpkg"
	"uic/internal/driverproc"
	isecret "uic/internal/secret"
)

// driverpkgCmd 是「驱动包清单」的签名/校验入口：
//
//	uic driverpkg sign   ...  # 为驱动目录生成 driver-package.json + .sig
//	uic driverpkg verify ...  # 验签 + 驱动 ID/兼容性/二进制摘要校验
//
// 它面向离线分发（U 盘、内网制品库、合作方交付），不包含在线市场/发现/
// 托管。与 `uic release` 的区别：release 签的是「一批发布产物」，
// driverpkg 签的是「一个驱动进程的身份 + 兼容性声明」，并把清单与具体
// 可执行文件绑定（ext 启动前据此拒绝拉起不匹配的二进制）。
func driverpkgCmd(args []string) {
	if len(args) == 0 {
		driverpkgUsage()
		os.Exit(driverpkg.ExitError)
	}
	switch args[0] {
	case "sign":
		driverpkgSignCmd(args[1:])
	case "verify":
		driverpkgVerifyCmd(args[1:])
	case "help", "-h", "--help":
		driverpkgUsage()
	default:
		fmt.Fprintf(os.Stderr, "driverpkg: 未知子命令 %q（支持 sign|verify）\n\n", args[0])
		driverpkgUsage()
		os.Exit(driverpkg.ExitError)
	}
}

func driverpkgUsage() {
	fmt.Fprint(os.Stderr, `用法:
  uic driverpkg sign   -dir <pkg> -binary <file> -driver <id> -version <semver> [-protocol-version 1] -privkey <hex>
  uic driverpkg verify -dir <pkg> [-manifest <name>] [-pubkey <hex>] [-driver <id>] [-host-version <semver>]

子命令:
  sign    为驱动二进制生成 driver-package.json，并用 ed25519 私钥签名
  verify  验清单签名，并校验驱动 ID、协议/平台/主机版本兼容性与二进制摘要

参数（sign）:
  -dir               驱动包目录（默认 .）；二进制必须位于该目录内
  -binary            驱动可执行文件（相对 -dir 或绝对路径，必填）
  -driver            驱动 ID（必须等于 ext 通道的 protocol，必填）
  -version           驱动包语义版本 MAJOR.MINOR.PATCH（必填）
  -protocol-version  driverproc wire 契约版本（默认 1）
  -sdk-version       面向的驱动 SDK 契约版本（可选）
  -min-host         最低主机版本（可选，含端点）
  -max-host         最高主机版本（可选，含端点）
  -os                平台白名单（逗号分隔，如 linux,windows；空=不限）
  -arch              架构白名单（逗号分隔，如 amd64,arm64；空=不限）
  -name              人类可读包名（可选）
  -created-at        RFC3339 时间戳（可选，默认当前时间）
  -privkey           ed25519 私钥（hex，必填；不落盘）
  -out               清单文件名（默认 driver-package.json，相对 -dir）
  -json              JSON 输出摘要

参数（verify）:
  -dir              驱动包目录（默认 .）
  -manifest         清单文件名（默认 driver-package.json）
  -sig              签名文件名（默认 <manifest>.sig）
  -pubkey           ed25519 公钥（hex）；与 -allow-unsigned 二选一
  -allow-unsigned   允许未签名清单（仅做字段/摘要校验，会打印警告）
  -driver           期望的驱动 ID（可选；给出则必须与清单一致）
  -host-version     主机语义版本（可选；给出则校验 minHost/maxHost）
  -os               主机平台（默认当前 runtime.GOOS）
  -arch             主机架构（默认当前 runtime.GOARCH）
  -protocol-version 主机 wire 契约版本（默认 1）
  -skip-binary      只审清单，不校验二进制摘要
  -json             JSON 输出摘要
`)
}

func driverpkgSignCmd(args []string) {
	fs := flag.NewFlagSet("driverpkg sign", flag.ExitOnError)
	dir := fs.String("dir", ".", "驱动包目录")
	binary := fs.String("binary", "", "驱动可执行文件（相对 -dir 或绝对，必填）")
	driverID := fs.String("driver", "", "驱动 ID（必填）")
	version := fs.String("version", "", "驱动包语义版本（必填）")
	protocolVersion := fs.String("protocol-version", driverproc.ProtocolVersion, "driverproc wire 契约版本")
	sdkVersion := fs.String("sdk-version", "", "驱动 SDK 契约版本（可选）")
	minHost := fs.String("min-host", "", "最低主机版本（可选）")
	maxHost := fs.String("max-host", "", "最高主机版本（可选）")
	oses := fs.String("os", "", "平台白名单（逗号分隔）")
	arches := fs.String("arch", "", "架构白名单（逗号分隔）")
	name := fs.String("name", "", "人类可读包名")
	createdAt := fs.String("created-at", "", "RFC3339 时间戳（默认当前时间）")
	privkey := fs.String("privkey", "", "ed25519 私钥（hex，必填）")
	out := fs.String("out", driverpkg.ManifestName, "清单文件名（相对 -dir）")
	asJSON := fs.Bool("json", false, "JSON 输出摘要")
	fs.Parse(args)

	if strings.TrimSpace(*binary) == "" || strings.TrimSpace(*driverID) == "" || strings.TrimSpace(*version) == "" {
		fmt.Fprintln(os.Stderr, "缺少必填参数：-binary / -driver / -version")
		os.Exit(driverpkg.ExitError)
	}
	if strings.TrimSpace(*privkey) == "" {
		fmt.Fprintln(os.Stderr, "缺少 -privkey：sign 必须提供 ed25519 私钥（hex）")
		os.Exit(driverpkg.ExitError)
	}
	binPath := *binary
	if !filepath.IsAbs(binPath) {
		if _, err := os.Stat(binPath); err != nil {
			binPath = filepath.Join(*dir, binPath)
		}
	}
	absDir, err := filepath.Abs(*dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "解析 -dir 失败: %v\n", err)
		os.Exit(driverpkg.ExitError)
	}
	absBin, err := filepath.Abs(binPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "解析 -binary 失败: %v\n", err)
		os.Exit(driverpkg.ExitError)
	}
	// 清单的 binary.path 只允许 base name，因此二进制必须就在包目录里——
	// 否则清单无法无歧义地描述它，宁可当场拒绝也不做「相对路径猜谜」。
	if filepath.Dir(absBin) != absDir {
		fmt.Fprintf(os.Stderr, "二进制 %s 不在包目录 %s 内：清单的 binary.path 只允许同目录文件名\n",
			absBin, absDir)
		os.Exit(driverpkg.ExitError)
	}
	sha, size, err := driverpkg.Digest(absBin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "计算二进制摘要失败: %v\n", err)
		os.Exit(driverpkg.ExitError)
	}

	m := &driverpkg.Manifest{
		Schema:          driverpkg.Schema,
		Name:            *name,
		DriverID:        *driverID,
		Version:         *version,
		ProtocolVersion: *protocolVersion,
		SDKVersion:      *sdkVersion,
		MinHost:         *minHost,
		MaxHost:         *maxHost,
		OS:              splitList(*oses),
		Arch:            splitList(*arches),
		Binary:          driverpkg.Artifact{Path: filepath.Base(absBin), SHA256: sha, Size: size},
		CreatedAt:       *createdAt,
	}
	raw, err := m.Encode()
	if err != nil {
		fmt.Fprintf(os.Stderr, "编码清单失败: %v\n", err)
		os.Exit(driverpkg.ExitError)
	}
	// Parse 一遍：把 schema/字段/路径约束的错误挡在写盘之前，避免产出一份
	// 自己都验不过的清单。
	if _, err := driverpkg.Parse(raw); err != nil {
		fmt.Fprintf(os.Stderr, "清单字段不合法: %v\n", err)
		os.Exit(driverpkg.ExitError)
	}

	privBytes, err := hex.DecodeString(strings.TrimSpace(*privkey))
	if err != nil || len(privBytes) != ed25519.PrivateKeySize {
		if err == nil {
			err = fmt.Errorf("私钥长度必须为 %d 字节", ed25519.PrivateKeySize)
		}
		fmt.Fprintf(os.Stderr, "私钥不合法: %v\n", err)
		os.Exit(driverpkg.ExitError)
	}
	sig, serr := driverpkg.Sign(raw, ed25519.PrivateKey(privBytes))
	pubHex := hex.EncodeToString(ed25519.PrivateKey(privBytes).Public().(ed25519.PublicKey))
	isecret.Wipe(privBytes)
	if serr != nil {
		fmt.Fprintf(os.Stderr, "签名失败: %v\n", serr)
		os.Exit(driverpkg.ExitError)
	}

	manifestPath := *out
	if !filepath.IsAbs(manifestPath) {
		manifestPath = filepath.Join(absDir, manifestPath)
	}
	sigPath := manifestPath + ".sig"
	if err := os.WriteFile(manifestPath, raw, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "写入清单失败: %v\n", err)
		os.Exit(driverpkg.ExitError)
	}
	if err := os.WriteFile(sigPath, sig, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "写入签名失败: %v\n", err)
		os.Exit(driverpkg.ExitError)
	}

	if *asJSON {
		writeJSON(struct {
			Manifest  string `json:"manifest"`
			Signature string `json:"signature"`
			PublicKey string `json:"publicKey"`
			DriverID  string `json:"driverId"`
			Version   string `json:"version"`
			Binary    string `json:"binary"`
			SHA256    string `json:"sha256"`
			Size      int64  `json:"size"`
		}{manifestPath, sigPath, pubHex, m.DriverID, m.Version, m.Binary.Path, m.Binary.SHA256, m.Binary.Size})
		return
	}
	fmt.Printf("驱动包清单：%s\n", manifestPath)
	fmt.Printf("签名：%s（ed25519）\n", sigPath)
	fmt.Printf("驱动 %s  版本 %s  protocolVersion %s\n", m.DriverID, m.Version, m.ProtocolVersion)
	fmt.Printf("二进制 %s（%d B）sha256 %s\n", m.Binary.Path, m.Binary.Size, m.Binary.SHA256)
	if m.MinHost != "" || m.MaxHost != "" {
		fmt.Printf("兼容主机版本：%s .. %s\n", orAny(m.MinHost), orAny(m.MaxHost))
	}
	if len(m.OS) > 0 || len(m.Arch) > 0 {
		fmt.Printf("平台：os=%v arch=%v\n", m.OS, m.Arch)
	}
	fmt.Printf("\n公钥（交给部署/校验方，用于 verify 与 ext.pubkey）：\n  %s\n", pubHex)
	fmt.Println("\n私钥未落盘。请妥善保管，不要随驱动包分发。")
}

func driverpkgVerifyCmd(args []string) {
	fs := flag.NewFlagSet("driverpkg verify", flag.ExitOnError)
	dir := fs.String("dir", ".", "驱动包目录")
	manifest := fs.String("manifest", driverpkg.ManifestName, "清单文件名")
	sig := fs.String("sig", "", "签名文件名（默认 <manifest>.sig）")
	pubkey := fs.String("pubkey", "", "ed25519 公钥（hex）")
	allowUnsigned := fs.Bool("allow-unsigned", false, "允许未签名清单")
	expected := fs.String("driver", "", "期望的驱动 ID（可选）")
	hostVersion := fs.String("host-version", "", "主机语义版本（可选）")
	goos := fs.String("os", runtime.GOOS, "主机平台")
	goarch := fs.String("arch", runtime.GOARCH, "主机架构")
	protocolVersion := fs.String("protocol-version", driverproc.ProtocolVersion, "主机 wire 契约版本")
	skipBinary := fs.Bool("skip-binary", false, "只审清单，不校验二进制")
	asJSON := fs.Bool("json", false, "JSON 输出摘要")
	fs.Parse(args)

	var pub ed25519.PublicKey
	if strings.TrimSpace(*pubkey) != "" {
		b, err := hex.DecodeString(strings.TrimSpace(*pubkey))
		if err != nil || len(b) != ed25519.PublicKeySize {
			fmt.Fprintf(os.Stderr, "公钥不合法（需 %d 字节 hex）\n", ed25519.PublicKeySize)
			os.Exit(driverpkg.ExitError)
		}
		pub = ed25519.PublicKey(b)
	} else if !*allowUnsigned {
		fmt.Fprintln(os.Stderr, "缺少 -pubkey；若确为未签名清单，请显式加 -allow-unsigned")
		os.Exit(driverpkg.ExitError)
	}

	pkg, err := driverpkg.Load(driverpkg.VerifyOptions{
		Dir:              *dir,
		ManifestPath:     *manifest,
		SignaturePath:    *sig,
		PublicKey:        pub,
		ExpectedDriverID: *expected,
		Host: driverpkg.HostInfo{
			Version:         *hostVersion,
			OS:              *goos,
			Arch:            *goarch,
			ProtocolVersion: *protocolVersion,
		},
		AllowUnsigned: *allowUnsigned,
		SkipBinary:    *skipBinary,
	})
	if err != nil {
		if *asJSON {
			writeJSON(struct {
				OK    bool   `json:"ok"`
				Error string `json:"error"`
			}{false, err.Error()})
		} else {
			fmt.Fprintf(os.Stderr, "校验失败: %v\n", err)
		}
		os.Exit(driverpkg.ExitVerify)
	}
	if *asJSON {
		writeJSON(struct {
			OK       bool                `json:"ok"`
			Signed   bool                `json:"signed"`
			Manifest *driverpkg.Manifest `json:"manifest"`
			Dir      string              `json:"dir"`
		}{true, pub != nil, pkg.Manifest, pkg.Dir})
		return
	}
	fmt.Printf("清单：%s\n", pkg.ManifestPath)
	if pub != nil {
		fmt.Println("签名：通过（ed25519）")
	} else {
		fmt.Println("签名：未签名（-allow-unsigned）")
	}
	fmt.Printf("驱动 %s  版本 %s  protocolVersion %s\n",
		pkg.Manifest.DriverID, pkg.Manifest.Version, pkg.Manifest.ProtocolVersion)
	if *skipBinary {
		fmt.Println("二进制：跳过摘要校验（-skip-binary）")
	} else {
		fmt.Printf("二进制：%s 摘要与大小通过\n", pkg.Manifest.Binary.Path)
	}
}

// splitList 解析逗号分隔名单，去空白与空项。
func splitList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func orAny(s string) string {
	if s == "" {
		return "*"
	}
	return s
}

func writeJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "输出 JSON 失败: %v\n", err)
		os.Exit(driverpkg.ExitError)
	}
}
