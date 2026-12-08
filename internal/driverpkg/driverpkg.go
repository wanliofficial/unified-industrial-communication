// Package driverpkg 定义「驱动包清单」——离线驱动市场的最小接入面：
// 一个驱动二进制如何被声明、签名、按版本/平台/协议契约检查是否可加载。
//
// 它解决的问题与 internal/release、internal/upgrade、internal/driverproc
// 的验签层都不同，四者不可互相冒充：
//
//   - upgrade 管「离线升级包能装进设备」；
//   - release 管「发布通道里这批产物没被掉包」；
//   - driverproc 管「fork/exec 前这个可执行文件值得信任」；
//   - driverpkg 管「这个驱动包是谁、什么版本、和当前主机/协议契约兼不兼容」，
//     并把「可信发布者」与「被运行的具体文件」绑定成一条可审计的声明。
//
// 设计要点：
//
//   - **签名覆盖清单原文**。签名字节就是落盘的 driver-package.json 原文，
//     不做「解析→重排→签名」。清单原文再声明二进制的 SHA-256 与大小，
//     于是「发布者 → 清单 → 具体二进制」形成一条链，执行前可逐环核验。
//   - **未签名默认拒绝**。只有显式 AllowUnsigned 才放行，并留下告警；安全
//     默认值优先于方便。
//   - **兼容性显式声明**。清单写清 protocolVersion（driverproc wire 契约）、
//     可选 sdkVersion、minHost/maxHost（主机语义版本）、os/arch 白名单。
//     任一不匹配即拒绝加载，而不是让不兼容的进程在运行期以诡异方式失败。
//   - **路径只允许 base name**。清单的 binary.path 会被拼到包目录上；允许
//     "../" 或绝对路径等于让一份签名清单读到目录外。与 release 保持同一纪律。
//   - **零第三方依赖**。只用标准库 crypto/ed25519 + encoding/json。
package driverpkg

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Schema 是驱动包清单的版本标识。不匹配即拒绝解析：把未来版本的清单按
// 当前语义解释，和升级包/发布清单是同一类事故。
const Schema = "uic-driverpkg/v1"

// 驱动包目录内的固定文件名。ext 配置可用 manifest/manifestSig 指向别处，
// 这里的默认值只服务于「按目录分发」的常见形态与 CLI 缺省。签名文件的默认
// 名是「清单名 + .sig」（见 VerifyOptions.SignaturePath 与 checkExtManifest），
// 而非固定文件名——清单可改名，签名随清单走。
const ManifestName = "driver-package.json"

// 离线校验失败类别。调用方（driverproc/CLI）据此给出可操作的信息；测试
// 用 errors.Is 钉住「失败原因确实是这一类」，而不是只看错误文本。
var (
	ErrUnsigned = errors.New("driverpkg: manifest is not signed (refusing by default)")
	ErrSchema   = errors.New("driverpkg: unsupported manifest schema")
	ErrDigest   = errors.New("driverpkg: binary digest mismatch")
	ErrCompat   = errors.New("driverpkg: package is not compatible with this host")
	ErrBinding  = errors.New("driverpkg: package does not bind to this driver/executable")
	ErrManifest = errors.New("driverpkg: invalid manifest")
)

// 退出码，与 release/upgrade 的语义保持一致，便于脚本统一判定。
const (
	ExitOK     = 0 // 校验通过 / 签名成功
	ExitError  = 1 // 运行时错误（读文件、写文件、密钥格式…）
	ExitVerify = 2 // 校验失败（签名、摘要、兼容性、绑定）
)

// Artifact 是清单对单个文件的声明。当前只有 binary 一项，但保留结构是为
// 了未来扩展（如附带文档/许可证）时不破坏签名语义。
type Artifact struct {
	// Path 相对包目录，只允许 base name（不得含目录分隔符或 ..）。
	Path string `json:"path"`
	// SHA256 是文件内容的十六进制小写摘要。
	SHA256 string `json:"sha256"`
	// Size 是字节数；与摘要同时校验，避免「哈希对但被截断/撑爆」。
	Size int64 `json:"size"`
}

// Manifest 是驱动包的完整声明。
type Manifest struct {
	Schema string `json:"schema"`
	// Name 是人类可读的包名，可空。
	Name string `json:"name,omitempty"`
	// DriverID 必须等于 ext 通道的 protocol（也是 driverproc 握手里的驱动 ID）。
	DriverID string `json:"driverId"`
	// Version 是驱动包自身的语义版本（MAJOR.MINOR.PATCH）。
	Version string `json:"version"`
	// ProtocolVersion 是 driverproc wire 契约版本（当前为 "1"，与
	// driverproc.ProtocolVersion 同源）。
	ProtocolVersion string `json:"protocolVersion"`
	// SDKVersion 是驱动面向的 driver SDK 契约版本（可空，如 "1.5"）。
	SDKVersion string `json:"sdkVersion,omitempty"`
	// MinHost/MaxHost 是允许加载本包的主机版本区间（含端点，可空）。
	MinHost string `json:"minHost,omitempty"`
	MaxHost string `json:"maxHost,omitempty"`
	// OS/Arch 是允许加载的平台白名单（Go 命名，如 linux/windows、amd64/arm64）。
	// 空表示不限制。
	OS   []string `json:"os,omitempty"`
	Arch []string `json:"arch,omitempty"`
	// Binary 是被执行的驱动进程可执行文件声明。
	Binary Artifact `json:"binary"`
	// CreatedAt 是 RFC3339 时间戳（可空，仅审计用，不参与校验）。
	CreatedAt string `json:"createdAt,omitempty"`
}

// HostInfo 是校验兼容性时的本机事实。
type HostInfo struct {
	Version         string
	OS              string
	Arch            string
	ProtocolVersion string
}

// VerifyOptions 是离线校验一次驱动包所需的全部输入。
type VerifyOptions struct {
	// Dir 是包目录（清单与二进制所在目录）。空表示当前目录。
	Dir string
	// ManifestPath 是清单路径（相对 Dir 或绝对）。空用 ManifestName。
	ManifestPath string
	// SignaturePath 是 detached 签名路径（相对 Dir 或绝对）。空用
	// ManifestPath + ".sig"。
	SignaturePath string
	// PublicKey 是发布者公钥。nil 时：AllowUnsigned=false 返回 ErrUnsigned；
	// true 则跳过验签（仅用于私有部署的自建包，调用方应显式告知风险）。
	PublicKey ed25519.PublicKey
	// ExpectedDriverID 非空时要求清单的 driverId 与之相等。
	ExpectedDriverID string
	// Host 是主机事实；字段为空表示「未知」，对应的检查跳过并告警。
	Host HostInfo
	// AllowUnsigned 见 PublicKey。
	AllowUnsigned bool
	// SkipBinary 为 true 时只验清单与兼容性，不校验二进制摘要。用于
	// `uic driverpkg verify` 这类只审清单的场景；driverproc 启动前必须为 false。
	SkipBinary bool
}

// Package 是一次成功校验的结果。
type Package struct {
	Manifest *Manifest
	// Dir 是解析后的包目录（绝对路径）。
	Dir string
	// ManifestPath/SignaturePath 是实际读取的文件路径。
	ManifestPath  string
	SignaturePath string
	// Raw 是落盘的清单原文（签名覆盖的正是这些字节）。
	Raw []byte
}

// Encode 生成确定性清单原文：两空格缩进 + 末尾换行。签名必须覆盖
// Encode 的输出（或落盘原文），不得覆盖重新序列化后的另一种字节序。
func (m *Manifest) Encode() ([]byte, error) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("driverpkg: encode manifest: %w", err)
	}
	return append(b, '\n'), nil
}

// Parse 解析并做静态字段校验（不验签、不读二进制）。
func Parse(raw []byte) (*Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrManifest, err)
	}
	// 拒绝第二个 JSON 值/尾随垃圾：签名覆盖整段字节，但语义上清单必须是
	// 单个对象。否则同一段签名原文可以被解释出前后两个清单。
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("%w: trailing data after manifest", ErrManifest)
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// validate 是清单的静态不变量。任何一条不满足都 fail-closed。
func (m *Manifest) validate() error {
	if m.Schema != Schema {
		return fmt.Errorf("%w: want %q, got %q", ErrSchema, Schema, m.Schema)
	}
	if strings.TrimSpace(m.DriverID) == "" {
		return fmt.Errorf("%w: driverId required", ErrManifest)
	}
	if _, err := ParseVersion(m.Version); err != nil {
		return fmt.Errorf("%w: version: %v", ErrManifest, err)
	}
	if strings.TrimSpace(m.ProtocolVersion) == "" {
		return fmt.Errorf("%w: protocolVersion required", ErrManifest)
	}
	if m.MinHost != "" {
		if _, err := ParseVersion(m.MinHost); err != nil {
			return fmt.Errorf("%w: minHost: %v", ErrManifest, err)
		}
	}
	if m.MaxHost != "" {
		if _, err := ParseVersion(m.MaxHost); err != nil {
			return fmt.Errorf("%w: maxHost: %v", ErrManifest, err)
		}
	}
	if m.MinHost != "" && m.MaxHost != "" {
		lo, _ := ParseVersion(m.MinHost)
		hi, _ := ParseVersion(m.MaxHost)
		if compareVersion(lo, hi) > 0 {
			return fmt.Errorf("%w: minHost %q is greater than maxHost %q", ErrManifest, m.MinHost, m.MaxHost)
		}
	}
	if err := validateArtifact(m.Binary); err != nil {
		return err
	}
	return nil
}

func validateArtifact(a Artifact) error {
	p := strings.TrimSpace(a.Path)
	if p == "" || p == "." || p == ".." {
		return fmt.Errorf("%w: binary.path required", ErrManifest)
	}
	if p != filepath.Base(p) || strings.ContainsAny(p, `/\`) {
		return fmt.Errorf("%w: binary.path %q must be a bare file name (no directories)", ErrManifest, a.Path)
	}
	sum, err := hex.DecodeString(a.SHA256)
	if err != nil {
		return fmt.Errorf("%w: binary.sha256 must be hex: %v", ErrManifest, err)
	}
	if len(sum) != sha256.Size {
		return fmt.Errorf("%w: binary.sha256 must be %d bytes, got %d", ErrManifest, sha256.Size, len(sum))
	}
	if a.Size <= 0 {
		return fmt.Errorf("%w: binary.size must be positive", ErrManifest)
	}
	return nil
}

// Sign 用 ed25519 私钥对清单原文签名，返回 detached 签名。
func Sign(raw []byte, priv ed25519.PrivateKey) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("driverpkg: private key must be %d bytes, got %d", ed25519.PrivateKeySize, len(priv))
	}
	return ed25519.Sign(priv, raw), nil
}

// VerifySignature 只验「清单原文 + 签名 + 公钥」，不含字段/兼容性检查。
func VerifySignature(raw, sig []byte, pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("driverpkg: public key must be %d bytes, got %d", ed25519.PublicKeySize, len(pub))
	}
	if !ed25519.Verify(pub, raw, sig) {
		return fmt.Errorf("driverpkg: ed25519 signature verification failed")
	}
	return nil
}

// Load 完成离线校验：读清单 → 字段 → 验签 → 驱动 ID 绑定 → 兼容性 →
// 二进制摘要/大小。任何一步失败都返回对应哨兵错误（errors.Is 可判类）。
func Load(opt VerifyOptions) (*Package, error) {
	dir := opt.Dir
	if dir == "" {
		dir = "."
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("driverpkg: resolve dir: %w", err)
	}
	manifestPath := opt.ManifestPath
	if manifestPath == "" {
		manifestPath = ManifestName
	}
	if !filepath.IsAbs(manifestPath) {
		manifestPath = filepath.Join(absDir, manifestPath)
	}
	sigPath := opt.SignaturePath
	if sigPath == "" {
		sigPath = manifestPath + ".sig"
	} else if !filepath.IsAbs(sigPath) {
		sigPath = filepath.Join(absDir, sigPath)
	}

	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("driverpkg: read manifest %q: %w", manifestPath, err)
	}
	m, err := Parse(raw)
	if err != nil {
		return nil, err
	}
	if opt.PublicKey == nil {
		if !opt.AllowUnsigned {
			return nil, ErrUnsigned
		}
	} else {
		sig, err := os.ReadFile(sigPath)
		if err != nil {
			return nil, fmt.Errorf("driverpkg: read signature %q: %w", sigPath, err)
		}
		if err := VerifySignature(raw, sig, opt.PublicKey); err != nil {
			return nil, err
		}
	}
	if opt.ExpectedDriverID != "" && m.DriverID != opt.ExpectedDriverID {
		return nil, fmt.Errorf("%w: want driverId %q, got %q", ErrBinding, opt.ExpectedDriverID, m.DriverID)
	}
	if err := m.CheckCompat(opt.Host); err != nil {
		return nil, err
	}
	if !opt.SkipBinary {
		if err := m.VerifyFile(filepath.Join(absDir, m.Binary.Path)); err != nil {
			return nil, err
		}
	}
	return &Package{Manifest: m, Dir: absDir, ManifestPath: manifestPath, SignaturePath: sigPath, Raw: raw}, nil
}

// CheckCompat 校验协议契约版本、平台白名单与主机版本区间。
//
// HostInfo 中为空/无法解析的字段按「未知」处理并跳过对应检查：dev 构建的
// 版本号不是语义版本，若因此拒绝所有驱动包，部署前校验就永远过不了。
// 摘要与签名校验不受此影响，仍是强制项。
func (m *Manifest) CheckCompat(h HostInfo) error {
	if h.ProtocolVersion != "" && h.ProtocolVersion != m.ProtocolVersion {
		return fmt.Errorf("%w: protocolVersion want %q, host speaks %q",
			ErrCompat, m.ProtocolVersion, h.ProtocolVersion)
	}
	if len(m.OS) > 0 && h.OS != "" && !containsFold(m.OS, h.OS) {
		return fmt.Errorf("%w: os %q not in package whitelist %v", ErrCompat, h.OS, sortedCopy(m.OS))
	}
	if len(m.Arch) > 0 && h.Arch != "" && !containsFold(m.Arch, h.Arch) {
		return fmt.Errorf("%w: arch %q not in package whitelist %v", ErrCompat, h.Arch, sortedCopy(m.Arch))
	}
	if h.Version == "" {
		return nil
	}
	host, err := ParseVersion(h.Version)
	if err != nil {
		// 未知主机版本：跳过区间检查（见函数注释），不阻断签名与摘要校验。
		return nil
	}
	if m.MinHost != "" {
		lo, _ := ParseVersion(m.MinHost) // Parse 阶段已校验
		if compareVersion(host, lo) < 0 {
			return fmt.Errorf("%w: host %s is older than minHost %s", ErrCompat, h.Version, m.MinHost)
		}
	}
	if m.MaxHost != "" {
		hi, _ := ParseVersion(m.MaxHost)
		if compareVersion(host, hi) > 0 {
			return fmt.Errorf("%w: host %s is newer than maxHost %s", ErrCompat, h.Version, m.MaxHost)
		}
	}
	return nil
}

// VerifyFile 校验任意文件与清单声明的摘要/大小一致。
func (m *Manifest) VerifyFile(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("driverpkg: stat binary %q: %w", path, err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("driverpkg: binary %q is not a regular file", path)
	}
	if st.Size() != m.Binary.Size {
		return fmt.Errorf("%w: size want %d, got %d (%q)", ErrDigest, m.Binary.Size, st.Size(), path)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("driverpkg: open binary %q: %w", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("driverpkg: hash binary %q: %w", path, err)
	}
	want, _ := hex.DecodeString(m.Binary.SHA256) // Parse 阶段已校验
	if subtle.ConstantTimeCompare(h.Sum(nil), want) != 1 {
		return fmt.Errorf("%w: sha256 mismatch for %q", ErrDigest, path)
	}
	return nil
}

// BindsTo 断言「清单声明的二进制」与「实际将被 exec 的文件」是同一个文件。
//
// 只比摘要不够：两个内容相同的文件（副本）摘要也相同，但清单声称的发布
// 物与实际执行物未必是同一份。这里用 inode 身份（os.SameFile）把二者钉死，
// 避免「校验 A、运行 B」的 TOCTOU 错觉。
func (p *Package) BindsTo(execPath, dir string) error {
	if dir == "" {
		dir = p.Dir
	}
	if !filepath.IsAbs(dir) {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return fmt.Errorf("driverpkg: resolve dir: %w", err)
		}
		dir = abs
	}
	declared := filepath.Join(dir, p.Manifest.Binary.Path)
	execAbs, err := filepath.Abs(execPath)
	if err != nil {
		return fmt.Errorf("driverpkg: resolve exec path: %w", err)
	}
	a, err := os.Stat(declared)
	if err != nil {
		return fmt.Errorf("driverpkg: stat declared binary: %w", err)
	}
	b, err := os.Stat(execAbs)
	if err != nil {
		return fmt.Errorf("driverpkg: stat exec binary: %w", err)
	}
	if !os.SameFile(a, b) {
		return fmt.Errorf("%w: declared %q is not the executable %q", ErrBinding, declared, execAbs)
	}
	return nil
}

// Version 是清单语义版本的解析结果（仅 MAJOR.MINOR.PATCH，可选 v 前缀/
// 预发布后缀；后缀不参与排序）。
type Version struct {
	Major, Minor, Patch int
}

var versionRe = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)(?:[-+][0-9A-Za-z.-]+)?$`)

// DecodePublicKeyHex 解析十六进制 ed25519 公钥并校验长度。CLI 与
// 静态配置校验共用，避免多处各自解码出错。
func DecodePublicKeyHex(s string) (ed25519.PublicKey, error) {
	b, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf("driverpkg: public key is not valid hex: %w", err)
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("driverpkg: public key must be %d bytes, got %d",
			ed25519.PublicKeySize, len(b))
	}
	return ed25519.PublicKey(b), nil
}

// ParseVersion 解析严格三段语义版本。不满足即报错，不做「尽量猜」。
func ParseVersion(s string) (Version, error) {
	mt := versionRe.FindStringSubmatch(strings.TrimSpace(s))
	if mt == nil {
		return Version{}, fmt.Errorf("not a MAJOR.MINOR.PATCH version: %q", s)
	}
	nums := [3]int{}
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(mt[i+1])
		if err != nil {
			return Version{}, fmt.Errorf("not a MAJOR.MINOR.PATCH version: %q", s)
		}
		nums[i] = n
	}
	return Version{nums[0], nums[1], nums[2]}, nil
}

func compareVersion(a, b Version) int {
	switch {
	case a.Major != b.Major:
		return cmpInt(a.Major, b.Major)
	case a.Minor != b.Minor:
		return cmpInt(a.Minor, b.Minor)
	default:
		return cmpInt(a.Patch, b.Patch)
	}
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func containsFold(list []string, want string) bool {
	for _, v := range list {
		if strings.EqualFold(v, want) {
			return true
		}
	}
	return false
}

func sortedCopy(list []string) []string {
	out := append([]string(nil), list...)
	sort.Strings(out)
	return out
}

// Digest 计算文件的 sha256 与大小，供 CLI 构建清单使用。
func Digest(path string) (sha string, size int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if !st.Mode().IsRegular() {
		return "", 0, fmt.Errorf("driverpkg: %q is not a regular file", path)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), st.Size(), nil
}
