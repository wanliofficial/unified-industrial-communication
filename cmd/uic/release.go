package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"uic/internal/release"
	isecret "uic/internal/secret"
)

// releaseCmd 是「发布通道签名/验签」的入口，含两个子命令：
//
//	uic release sign   ...  # 为 dist/ 产物生成 release-manifest.json + .sig
//	uic release verify ...  # 验签 + 逐产物完整性校验
//
// 它与 uic makepkg / uic upgrade 的区别见 internal/release 包注释：makepkg
// 产出的是「可安装到设备的离线升级包」，release 处理的是「分发通道里的散装
// 产物（三平台二进制 + SBOM）」。两者都基于 ed25519，但信任对象不同。
func releaseCmd(args []string) {
	if len(args) == 0 {
		releaseUsage()
		os.Exit(2)
	}
	switch args[0] {
	case "sign":
		releaseSignCmd(args[1:])
	case "verify":
		releaseVerifyCmd(args[1:])
	case "help", "-h", "--help":
		releaseUsage()
	default:
		fmt.Fprintf(os.Stderr, "release: 未知子命令 %q（支持 sign|verify）\n\n", args[0])
		releaseUsage()
		os.Exit(2)
	}
}

func releaseUsage() {
	fmt.Fprint(os.Stderr, `用法:
  uic release sign   -dir dist -version 1.5.0 [-commit <sha>] -privkey <hex> [-artifact <name>]...
  uic release verify -dir dist -pubkey <hex> [-allow-unsigned] [-strict] [-json]

子命令:
  sign    扫描发布目录里的产物，生成 release-manifest.json 并用 ed25519 私钥签名
  verify  用公钥验证清单签名，并逐产物重算 sha256/大小

参数（sign）:
  -dir       发布产物目录（默认 dist）
  -version   发布版本号（必填，写入清单）
  -commit    VCS 提交号（可选，写入清单）
  -privkey   ed25519 私钥（hex，必填；不落盘）
  -artifact  只纳入指定产物（可重复，路径相对 -dir 或绝对）；缺省扫描整个目录
  -json      以 JSON 输出摘要

参数（verify）:
  -dir             发布产物目录（默认 dist）
  -pubkey          ed25519 公钥（hex）；签名清单必须提供
  -allow-unsigned  允许未签名清单（仅完整性校验，会打印警告）
  -strict          目录内有清单未声明的常规文件时判失败（默认仅警告）
  -json            JSON 输出摘要
`)
}

// releaseSignCmd 生成并签名发布清单。
func releaseSignCmd(args []string) {
	fs := flag.NewFlagSet("release sign", flag.ExitOnError)
	dir := fs.String("dir", "dist", "发布产物目录")
	version := fs.String("version", "", "发布版本号（必填）")
	commit := fs.String("commit", "", "VCS 提交号（可选）")
	privkey := fs.String("privkey", "", "ed25519 私钥（hex，必填）")
	asJSON := fs.Bool("json", false, "以 JSON 输出摘要")
	artifacts := stringList{}
	fs.Var(&artifacts, "artifact", "只纳入指定产物（可重复，相对 -dir 或绝对路径）")
	fs.Parse(args)

	if strings.TrimSpace(*version) == "" {
		fmt.Fprintln(os.Stderr, "缺少 -version")
		os.Exit(release.ExitError)
	}
	if strings.TrimSpace(*privkey) == "" {
		// 没有私钥就「签名」等于产出未签名清单，只会误导下游——直接拒绝，
		// 需要未签名清单的场景请用 verify -allow-unsigned 的语义，而不是 sign。
		fmt.Fprintln(os.Stderr, "缺少 -privkey：sign 必须提供 ed25519 私钥（hex）")
		os.Exit(release.ExitError)
	}

	paths := []string(artifacts)
	if len(paths) == 0 {
		var err error
		paths, err = release.DiscoverArtifacts(*dir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "扫描发布目录失败: %v\n", err)
			os.Exit(release.ExitError)
		}
		if len(paths) == 0 {
			fmt.Fprintf(os.Stderr, "发布目录 %s 内没有可纳入的常规文件\n", *dir)
			os.Exit(release.ExitError)
		}
	} else {
		// -artifact 既接受相对 -dir 的文件名，也接受相对当前目录或绝对路径：
		// 存在即用原路径，否则折到 -dir 下。这样 Makefile 里写 dist/xxx 与
		// 手敲时写 xxx 都能工作，不会出现 dist/dist/xxx 的意外。
		for i, p := range paths {
			if filepath.IsAbs(p) {
				continue
			}
			if _, err := os.Stat(p); err == nil {
				continue
			}
			paths[i] = filepath.Join(*dir, p)
		}
	}

	m, raw, err := release.BuildManifest(*version, *commit, paths, time.Now())
	if err != nil {
		fmt.Fprintf(os.Stderr, "构建清单失败: %v\n", err)
		os.Exit(release.ExitError)
	}
	sig, err := release.Sign(raw, *privkey)
	if err != nil {
		fmt.Fprintf(os.Stderr, "签名失败: %v\n", err)
		os.Exit(release.ExitError)
	}
	if err := release.Write(*dir, raw, sig); err != nil {
		fmt.Fprintf(os.Stderr, "写入清单失败: %v\n", err)
		os.Exit(release.ExitError)
	}

	// 从私钥推导公钥并打印：分发/校验方必须拿到公钥才能验签，让签名方
	// 当场确认自己用的是哪把钥匙，比事后猜「是不是拿错了密钥」便宜。
	privBytes, _ := hex.DecodeString(strings.TrimSpace(*privkey))
	pubHex := ""
	if len(privBytes) == ed25519.PrivateKeySize {
		pubHex = hex.EncodeToString(ed25519.PrivateKey(privBytes).Public().(ed25519.PublicKey))
	}
	// 私钥已用完（签名 + 推导公钥都已结束）：立即清零解码后的明文私钥字节。
	// 命令行传入的 *privkey 是 string、不可原地清零（语言层固有限制），但这份
	// 由 hex 解码出的 []byte 私钥用后必须清零，否则会在进程剩余生命周期里以
	// 明文驻留（等保剩余信息保护：敏感信息用后清除）。
	isecret.Wipe(privBytes)

	if *asJSON {
		out := struct {
			Dir       string             `json:"dir"`
			Version   string             `json:"version"`
			Commit    string             `json:"commit,omitempty"`
			CreatedAt string             `json:"createdAt"`
			PublicKey string             `json:"publicKey"`
			Manifest  string             `json:"manifest"`
			Signature string             `json:"signature"`
			Artifacts []release.Artifact `json:"artifacts"`
		}{
			Dir:       *dir,
			Version:   m.Version,
			Commit:    m.Commit,
			CreatedAt: m.CreatedAt,
			PublicKey: pubHex,
			Manifest:  filepath.Join(*dir, release.ManifestName),
			Signature: filepath.Join(*dir, release.SignatureName),
			Artifacts: m.Artifacts,
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			fmt.Fprintf(os.Stderr, "输出 JSON 失败: %v\n", err)
			os.Exit(release.ExitError)
		}
		return
	}

	fmt.Printf("发布清单：%s\n", filepath.Join(*dir, release.ManifestName))
	fmt.Printf("签名：%s（ed25519）\n", filepath.Join(*dir, release.SignatureName))
	fmt.Printf("版本 %s", m.Version)
	if m.Commit != "" {
		fmt.Printf("  commit %s", m.Commit)
	}
	fmt.Printf("  生成于 %s\n", m.CreatedAt)
	fmt.Printf("产物 %d 个：\n", len(m.Artifacts))
	for _, a := range m.Artifacts {
		fmt.Printf("  %-24s %10d B  sha256 %s\n", a.Path, a.Size, shortHash(a.SHA256))
	}
	if pubHex != "" {
		fmt.Printf("\n公钥（交给分发/校验方，用于 verify）：\n  %s\n", pubHex)
	}
	fmt.Println("\n私钥未落盘。请妥善保管，不要随产物分发。")
}

// releaseVerifyCmd 验签并校验产物完整性。
func releaseVerifyCmd(args []string) {
	fs := flag.NewFlagSet("release verify", flag.ExitOnError)
	dir := fs.String("dir", "dist", "发布产物目录")
	pubkey := fs.String("pubkey", "", "ed25519 公钥（hex）")
	allowUnsigned := fs.Bool("allow-unsigned", false, "允许未签名清单（仅完整性校验）")
	strict := fs.Bool("strict", false, "目录内有未声明文件时判失败")
	asJSON := fs.Bool("json", false, "JSON 输出摘要")
	fs.Parse(args)

	b, err := release.Open(*dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取发布清单失败: %v\n", err)
		os.Exit(release.ExitError)
	}
	rep, err := release.Verify(b, release.VerifyOptions{
		PublicKeyHex:  *pubkey,
		AllowUnsigned: *allowUnsigned,
		Strict:        *strict,
	})
	if err != nil {
		if *asJSON {
			printReleaseJSON(rep, err)
		} else {
			fmt.Fprintf(os.Stderr, "校验失败: %v\n", err)
		}
		os.Exit(release.ExitVerify)
	}

	if *asJSON {
		printReleaseJSON(rep, nil)
		return
	}
	fmt.Printf("清单：%s\n", filepath.Join(*dir, release.ManifestName))
	fmt.Printf("版本 %s", rep.Version)
	if rep.Commit != "" {
		fmt.Printf("  commit %s", rep.Commit)
	}
	fmt.Println()
	if rep.Signed {
		fmt.Println("签名：通过（ed25519）")
	} else {
		fmt.Println("签名：未签名（-allow-unsigned）")
	}
	fmt.Printf("产物 %d 个：完整性通过（sha256 + 大小）\n", rep.Artifacts)
	for _, w := range rep.Warnings {
		fmt.Printf("警告：%s\n", w)
	}
}

// printReleaseJSON 统一 verify 的机器可读输出（失败时也输出，附 error）。
func printReleaseJSON(rep *release.Report, verifyErr error) {
	out := struct {
		OK        bool     `json:"ok"`
		Signed    bool     `json:"signed"`
		Version   string   `json:"version"`
		Commit    string   `json:"commit,omitempty"`
		Artifacts int      `json:"artifacts"`
		Warnings  []string `json:"warnings,omitempty"`
		Extra     []string `json:"extra,omitempty"`
		Error     string   `json:"error,omitempty"`
	}{
		OK:        rep.OK,
		Signed:    rep.Signed,
		Version:   rep.Version,
		Commit:    rep.Commit,
		Artifacts: rep.Artifacts,
		Warnings:  rep.Warnings,
		Extra:     rep.Extra,
	}
	if verifyErr != nil {
		out.Error = verifyErr.Error()
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}

// shortHash 把 64 位 sha256 截成前 12 位加省略号，便于人眼对比。
func shortHash(h string) string {
	if len(h) <= 16 {
		return h
	}
	return h[:12] + "…"
}
