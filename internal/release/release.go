// Package release 为发布通道产物提供「清单 + ed25519 签名/验签」。
//
// 与 internal/upgrade 的分工必须分清，否则两套机制会互相冒充：
//
//   - upgrade 管「离线升级包」：一个自包含的 tar.gz，验签后安装到设备、
//     原子替换二进制。它的信任对象是「这个包能装」。
//   - release 管「发布通道」：一组散落的产物（三平台二进制 + SBOM），
//     签名清单把「这批文件就是发布方构建的那批」绑定在一起。它的信任
//     对象是「分发/部署前拿到的产物没有被掉包」。
//
// 两者都只用标准库 crypto/ed25519，不引入第三方签名库（ADR-0001 §10）。
//
// 设计要点：
//
//   - **签名覆盖清单原文，清单覆盖产物摘要**。签名字节就是落盘的
//     release-manifest.json 原文，不做「先解析再重排再签名」——重排会让
//     签名与文件脱钩，验签方重算的字节和签名方算的字节一旦不一致，排查
//     成本极高。产物本身不进清单原文之外的任何地方，SHA-256 + 大小双重
//     校验，避免「哈希对但大小被撑爆」这类只比哈希漏掉的替换。
//   - **未签名默认拒绝**。和 upgrade 一样，ErrUnsigned 是默认路径的错，
//     只有显式 AllowUnsigned 才放行，并留下警告。安全默认值比方便重要。
//   - **密钥严格区分公/私**。upgrade 的 decodeKey 允许公钥长度传给签名
//     路径（标准库会在 Sign 里 panic）；本包把 Sign/Verify 的解码分开，
//     长度不对直接报错，不给「把公钥当私钥用」留任何可能。
//   - **产物路径只允许文件名**。清单里的 Path 会被拼到待校验目录上，允许
//     "../" 或绝对路径等于让一份被篡改的清单读到目录外——即使签名能过，
//     也不该给这种输入任何机会。BuildManifest 只记录 base name，验签端
//     再次拒绝带分隔符/.. 的 Path（双端防御）。
package release

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"uic/internal/secret"
)

// wipe 是包内清零的接缝。真实实现是 secret.Wipe；测试里替换为 spyWipe，
// 用来断言「由 hex 解出的私钥副本在签名后被清零」。清零本身不可观察，只能
// 通过它留下的痕迹（被清空的缓冲内容）证明它发生过。
var wipe = secret.Wipe

// Schema 是发布清单的版本标识。不匹配即拒绝解析：把一个未来版本的清单
// 按当前语义解释，和升级包 manifest 是同一类事故。
const Schema = "uic-release/v1"

// 发布目录内的固定文件名。
const (
	ManifestName  = "release-manifest.json"
	SignatureName = "release-manifest.sig"
)

// 退出码，与 upgrade 的语义保持一致，便于脚本统一判定。
const (
	ExitOK     = 0 // 校验通过 / 签名成功
	ExitError  = 1 // 运行时错误（读文件、写文件、密钥格式…）
	ExitVerify = 2 // 校验失败（签名、完整性、路径越界）
)

// Artifact 是清单对单个发布产物的声明。
type Artifact struct {
	// Path 是相对发布目录的文件名（只允许 base name，不含目录分隔符）。
	Path string `json:"path"`
	// SHA256 是文件内容的十六进制小写摘要。
	SHA256 string `json:"sha256"`
	// Size 是文件字节数。和 SHA-256 一起校验：只比哈希会漏掉「哈希碰巧
	// 相同但内容长度异常」的极端构造，也比对大小更容易定位截断。
	Size int64 `json:"size"`
}

// Manifest 是发布通道的完整清单。
type Manifest struct {
	Schema    string     `json:"schema"`
	Version   string     `json:"version"`
	Commit    string     `json:"commit,omitempty"`
	CreatedAt string     `json:"createdAt"`
	Artifacts []Artifact `json:"artifacts"`
}

// Bundle 是「清单 + 可选签名」的内存表示。
type Bundle struct {
	Manifest Manifest
	// Raw 是清单文件原文，签名正是对这串字节的。改动一个字节都会使验签失败。
	Raw []byte
	// Signed 表示目录内是否存在 release-manifest.sig。
	Signed bool
	// Sig 是原始签名字节（Signed 时非空）。
	Sig []byte
	// Dir 是清单所在目录，验产物时以它为根。
	Dir string
}

// Report 是一次校验的结论。
type Report struct {
	OK        bool
	Signed    bool
	Version   string
	Commit    string
	Artifacts int
	Warnings  []string
	// Extra 是目录内存在但清单未声明的常规文件（仅诊断用，默认不判失败）。
	Extra []string
}

// ErrUnsigned 表示「清单未签名、而调用方要求签名（默认）」。
var ErrUnsigned = errors.New("release: 清单未签名（未提供 -pubkey 且未显式允许未签名）")

// ErrKeyMismatch 表示「给了公钥但清单未签名」。
var ErrKeyMismatch = errors.New("release: 提供了 -pubkey 但清单未签名：签名清单必须用对应公钥验证")

// ErrPubkeyRequired 表示「清单已签名但没给公钥」。做成哨兵错误是为了让调用方
// 和测试能区分「真的缺公钥」与「公钥解析/验签顺带报的别的错」——否则一个
// 跳过该分支的缺陷会被后续解码失败掩盖，测试仍然全绿。
var ErrPubkeyRequired = errors.New("release: 清单已签名但缺少 -pubkey：签名清单必须给出对应公钥")

// VerifyOptions 控制校验行为。
type VerifyOptions struct {
	// PublicKeyHex 是 ed25519 公钥的十六进制。非空表示要求签名并验签。
	PublicKeyHex string
	// AllowUnsigned 允许未签名清单（仅做完整性校验），并留下警告。
	AllowUnsigned bool
	// Strict 把「目录内有清单未声明的常规文件」也判为失败。默认只记警告：
	// 发布目录常混有构建中间物，硬失败会逼人删文件而不是看清单。
	Strict bool
}

// BuildManifest 计算给定文件的摘要与大小，生成清单及其规范化 JSON 字节。
//
// paths 是待纳入产物的文件路径；清单里只记录 base name（见包注释的路径
// 约束）。同名文件会直接报错——两张不同内容却同名的产物在验签端无法
// 区分，属于必须在构建期拦下的输入。
//
// now 由调用方传入，保证测试可复现；CLI 传 time.Now().UTC()。
func BuildManifest(version, commit string, paths []string, now time.Time) (*Manifest, []byte, error) {
	if strings.TrimSpace(version) == "" {
		return nil, nil, errors.New("release: version 不能为空")
	}
	if len(paths) == 0 {
		return nil, nil, errors.New("release: 至少需要一个产物文件")
	}

	m := &Manifest{
		Schema:    Schema,
		Version:   strings.TrimSpace(version),
		Commit:    strings.TrimSpace(commit),
		CreatedAt: now.UTC().Format(time.RFC3339),
	}
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		name := filepath.Base(p)
		if name == "." || name == string(filepath.Separator) || name == "" {
			return nil, nil, fmt.Errorf("release: 产物路径 %q 没有有效文件名", p)
		}
		if err := validateArtifactPath(name); err != nil {
			return nil, nil, fmt.Errorf("release: 产物 %q: %w", p, err)
		}
		if seen[name] {
			return nil, nil, fmt.Errorf("release: 产物文件名 %q 重复——不同目录的同名产物无法在清单里区分", name)
		}
		seen[name] = true

		size, sum, err := fileDigest(p)
		if err != nil {
			return nil, nil, err
		}
		m.Artifacts = append(m.Artifacts, Artifact{
			Path:   name,
			SHA256: sum,
			Size:   size,
		})
	}
	// 排序让同一组输入的清单字节稳定，便于把清单本身纳入构建产物比对。
	sort.Slice(m.Artifacts, func(i, j int) bool { return m.Artifacts[i].Path < m.Artifacts[j].Path })

	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, nil, fmt.Errorf("release: 序列化清单: %w", err)
	}
	raw = append(raw, '\n')
	return m, raw, nil
}

// DiscoverArtifacts 列出目录内的常规文件，跳过清单与签名文件本身。
//
// 只收常规文件：符号链接/目录/设备文件都不该进发布清单（符号链接会把
// 校验指向目录外，目录没有内容摘要）。返回按文件名排序的绝对/相对路径
// 由调用方决定，这里只拼接 dir。
func DiscoverArtifacts(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("release: 读取发布目录 %s: %w", dir, err)
	}
	var paths []string
	for _, e := range entries {
		name := e.Name()
		if name == ManifestName || name == SignatureName {
			continue
		}
		if !e.Type().IsRegular() {
			continue
		}
		paths = append(paths, filepath.Join(dir, name))
	}
	sort.Strings(paths)
	return paths, nil
}

// Open 从目录读取清单与可选签名。
func Open(dir string) (*Bundle, error) {
	rawPath := filepath.Join(dir, ManifestName)
	raw, err := os.ReadFile(rawPath)
	if err != nil {
		return nil, fmt.Errorf("release: 读取清单 %s: %w", rawPath, err)
	}

	b := &Bundle{Raw: raw, Dir: dir}
	if err := json.Unmarshal(raw, &b.Manifest); err != nil {
		return nil, fmt.Errorf("release: 解析清单 %s: %w", rawPath, err)
	}

	sig, err := os.ReadFile(filepath.Join(dir, SignatureName))
	switch {
	case err == nil:
		b.Signed = true
		b.Sig = sig
	case errors.Is(err, fs.ErrNotExist):
		// 未签名是合法状态，是否放行由 Verify 决定。
	default:
		return nil, fmt.Errorf("release: 读取签名 %s: %w", filepath.Join(dir, SignatureName), err)
	}
	return b, nil
}

// Sign 对清单原文做 ed25519 签名。privKeyHex 必须恰好是私钥长度。
//
// 私钥在签名返回后立即清零：ed25519.Sign 不保留对 priv 的引用，返回的是签名
// 字节，因此这份由 hex 解出的私钥副本没有理由在进程里继续驻留（等保剩余信息
// 保护：敏感信息用后清除）。命令行传入的 privKeyHex 是 string、不可原地清零
// （语言层固有限制），但这段 []byte 副本必须清。
func Sign(raw []byte, privKeyHex string) ([]byte, error) {
	priv, err := decodePrivateKey(privKeyHex)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(priv, raw)
	wipe(priv)
	return sig, nil
}

// VerifySignature 用公钥验证清单原文的签名。pubKeyHex 必须恰好是公钥长度。
func VerifySignature(raw, sig []byte, pubKeyHex string) error {
	pub, err := decodePublicKey(pubKeyHex)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, raw, sig) {
		return errors.New("release: 签名验证失败：清单被改动或密钥不匹配")
	}
	return nil
}

// Write 把清单与（可选）签名原子地写入目录。
//
// 先写临时文件再 rename：掉电时目录里要么是旧清单+旧签名，要么是新的
// 一对，不会出现「清单已新、签名还是旧」的半套状态——那种状态验签必失败，
// 却会被误判成「密钥不对」。
func Write(dir string, raw, sig []byte) error {
	if err := writeAtomic(filepath.Join(dir, ManifestName), raw, 0o644); err != nil {
		return err
	}
	if len(sig) == 0 {
		// 未签名：清掉可能残留的旧签名，避免「清单未签但目录里躺着上一版
		// 签名」被误当成本次签名。
		if err := os.Remove(filepath.Join(dir, SignatureName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("release: 清理旧签名: %w", err)
		}
		return nil
	}
	if err := writeAtomic(filepath.Join(dir, SignatureName), sig, 0o644); err != nil {
		return err
	}
	return nil
}

// Verify 做分层校验：清单 schema → 来源（签名）→ 每个产物的完整性。
//
// 顺序刻意是「先来源再完整性」：完整性校验会读目录里的文件，若清单本身
// 未经来源验证，等于按一份攻击者可控的清单去读文件。
func Verify(b *Bundle, opt VerifyOptions) (*Report, error) {
	if b == nil {
		return &Report{}, errors.New("release: nil bundle")
	}
	rep := &Report{
		Signed:    b.Signed,
		Version:   b.Manifest.Version,
		Commit:    b.Manifest.Commit,
		Artifacts: len(b.Manifest.Artifacts),
	}
	if b.Manifest.Schema != Schema {
		return rep, fmt.Errorf("release: 清单 schema 不匹配：got %q, want %q", b.Manifest.Schema, Schema)
	}

	// 1) 来源：签名。
	if b.Signed {
		if strings.TrimSpace(opt.PublicKeyHex) == "" {
			return rep, ErrPubkeyRequired
		}
		if err := VerifySignature(b.Raw, b.Sig, opt.PublicKeyHex); err != nil {
			return rep, err
		}
	} else {
		if strings.TrimSpace(opt.PublicKeyHex) != "" {
			return rep, ErrKeyMismatch
		}
		if !opt.AllowUnsigned {
			return rep, ErrUnsigned
		}
		rep.Warnings = append(rep.Warnings, "未签名清单：仅校验了产物 sha256/大小完整性，未做来源验证")
	}

	// 2) 完整性：逐产物重算 sha256 与大小。
	if len(b.Manifest.Artifacts) == 0 {
		return rep, errors.New("release: 清单未声明任何产物")
	}
	declared := make(map[string]bool, len(b.Manifest.Artifacts))
	for _, a := range b.Manifest.Artifacts {
		if err := validateArtifactPath(a.Path); err != nil {
			return rep, fmt.Errorf("release: 清单产物 %q: %w", a.Path, err)
		}
		declared[a.Path] = true
		gotSize, gotSum, err := fileDigest(filepath.Join(b.Dir, a.Path))
		if err != nil {
			return rep, err
		}
		if gotSize != a.Size {
			return rep, fmt.Errorf("release: 产物 %s 大小不符：声明 %d，实际 %d", a.Path, a.Size, gotSize)
		}
		if gotSum != a.SHA256 {
			return rep, fmt.Errorf("release: 产物 %s 完整性校验失败（sha256 不符）", a.Path)
		}
	}

	// 3) 未声明文件：默认只记警告，Strict 下判失败。
	extra, err := undeclaredFiles(b.Dir, declared)
	if err != nil {
		return rep, err
	}
	rep.Extra = extra
	if len(extra) > 0 {
		msg := fmt.Sprintf("发布目录内有清单未声明的文件：%s", strings.Join(extra, ", "))
		if opt.Strict {
			return rep, errors.New("release: " + msg)
		}
		rep.Warnings = append(rep.Warnings, msg)
	}

	rep.OK = true
	return rep, nil
}

// validateArtifactPath 只接受单层文件名。清单里的 Path 会被拼到目录上，
// 允许分隔符/.. 等于把目录遍历能力交给清单内容（双端防御之一）。
func validateArtifactPath(p string) error {
	if p == "" {
		return errors.New("路径为空")
	}
	if p == "." || p == ".." {
		return fmt.Errorf("路径 %q 非法", p)
	}
	if strings.ContainsAny(p, `/\`) {
		return fmt.Errorf("路径 %q 含目录分隔符：清单只接受 base name", p)
	}
	if filepath.Base(p) != p {
		return fmt.Errorf("路径 %q 不是文件名", p)
	}
	if p == ManifestName || p == SignatureName {
		return fmt.Errorf("路径 %q 与清单/签名文件同名", p)
	}
	return nil
}

// fileDigest 返回文件大小与 sha256 十六进制摘要。
func fileDigest(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", fmt.Errorf("release: 打开产物 %s: %w", path, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, "", fmt.Errorf("release: 读取产物状态 %s: %w", path, err)
	}
	if !st.Mode().IsRegular() {
		return 0, "", fmt.Errorf("release: 产物 %s 不是常规文件", path)
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", fmt.Errorf("release: 读取产物 %s: %w", path, err)
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// undeclaredFiles 列出目录内未声明的常规文件。
func undeclaredFiles(dir string, declared map[string]bool) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("release: 读取发布目录 %s: %w", dir, err)
	}
	var extra []string
	for _, e := range entries {
		name := e.Name()
		if name == ManifestName || name == SignatureName {
			continue
		}
		if !e.Type().IsRegular() {
			continue
		}
		if !declared[name] {
			extra = append(extra, name)
		}
	}
	sort.Strings(extra)
	return extra, nil
}

// decodePrivateKey 解析十六进制 ed25519 私钥，长度必须严格匹配。
func decodePrivateKey(hexStr string) (ed25519.PrivateKey, error) {
	b, err := hex.DecodeString(strings.TrimSpace(hexStr))
	if err != nil {
		return nil, fmt.Errorf("release: 私钥不是合法 hex: %w", err)
	}
	if len(b) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("release: 私钥长度 %d，应为 %d", len(b), ed25519.PrivateKeySize)
	}
	return ed25519.PrivateKey(b), nil
}

// decodePublicKey 解析十六进制 ed25519 公钥，长度必须严格匹配。
func decodePublicKey(hexStr string) (ed25519.PublicKey, error) {
	b, err := hex.DecodeString(strings.TrimSpace(hexStr))
	if err != nil {
		return nil, fmt.Errorf("release: 公钥不是合法 hex: %w", err)
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("release: 公钥长度 %d，应为 %d", len(b), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(b), nil
}

// writeAtomic 在目标同目录写临时文件后 rename，避免半写状态。
func writeAtomic(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".uic-release-*")
	if err != nil {
		return fmt.Errorf("release: 创建临时文件: %w", err)
	}
	tmpName := tmp.Name()
	// 失败路径清理临时文件；成功 rename 后该路径已不存在，Remove 返回
	// ErrNotExist 属正常。
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("release: 写入临时文件: %w", err)
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return fmt.Errorf("release: 设置权限: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("release: 落盘临时文件: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("release: 关闭临时文件: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("release: 就位 %s: %w", path, err)
	}
	return nil
}
