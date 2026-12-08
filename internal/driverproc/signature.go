package driverproc

// signature.go 是进程外驱动的「执行前二进制校验」层。
//
// 它复用 internal/upgrade 同样的标准库密码学原语（crypto/sha256 摘要核验 +
// crypto/ed25519 detached 验签），但面向一个不同的问题：upgrade 面向的是「安装
// 前对一个 .pkg 整包做分层校验」，而这里面向的是「fork/exec 之前，对将要运行的那个
// 可执行文件本身做一次信任根落点」。两者共享原理、不共享代码路径，独立实现以避免
// 让进程外驱动子系统依赖升级子系统的包布局。
//
// 两种校验方式二选一（model.ExtDriver 在配置期已保证互斥）：
//   - SHA256：只锁定版本哈希，不关心发布者。算出可执行文件摘要，与期望值常量时间
//     逐字节比对。适用于自己构建、自己分发、只防「传输/落盘被篡改或替换」的场景。
//   - PubKey + SigFile：验签。用 ed25519 公钥对 detached 签名文件验签，能同时证明
//     「来源可信（持私钥者发布）」与「未被篡改」。适用于第三方驱动二进制。
//
// 二者都为空：不校验，仅记录一条告警——把「没配校验」这件事显式化，而不是静默
// 当作通过。这是有意的：校验是可选加固，不应让未配置的合法部署报错，但要让它可见。

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"uic/internal/driverpkg"
)

// verifyBinary 在 fork/exec 之前校验将运行的可执行文件。opt 携带期望摘要或验签材料。
//
// 传入的是 exec.Command 解析后的绝对路径（cmd.Path），与真正会被 exec 的是同一个
// 文件——校验对象即运行对象，杜绝「校验 A、运行 B」的 TOCTOU 错觉（在 exec 解析到
// 实际执行的这一步，路径已定）。
func verifyBinary(path string, opt Options) error {
	// 清单模式优先：它同时覆盖验签、驱动 ID 绑定、兼容性与二进制摘要。
	if opt.Manifest != "" {
		return verifyByManifest(path, opt)
	}
	// 二者都空：不校验。显式告警而非静默通过。
	if opt.SHA256 == "" && opt.PubKey == "" {
		if opt.Log != nil {
			opt.Log.Warn("driverproc_binary_unverified", "path", path,
				"hint", "ext.sha256 or ext.pubkey not configured; subprocess runs unverified")
		}
		return nil
	}

	if opt.SHA256 != "" {
		return verifyByDigest(path, opt.SHA256)
	}
	return verifyBySignature(path, opt.PubKey, opt.SigFile, opt.Dir)
}

// verifyByDigest 重算文件 sha256 并与期望 hex 摘要常量时间比对。
func verifyByDigest(path, wantHex string) error {
	want, err := hex.DecodeString(wantHex)
	if err != nil {
		return fmt.Errorf("driverproc: ext.sha256 is not valid hex: %w", err)
	}
	if len(want) != sha256.Size {
		return fmt.Errorf("driverproc: ext.sha256 must be %d bytes, got %d", sha256.Size, len(want))
	}

	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("driverproc: open binary for digest: %w", err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("driverproc: hash binary: %w", err)
	}
	got := h.Sum(nil)
	// 常量时间比对：摘要比较本身不是秘密，但沿用 subtle 避免任何时序侧信道，
	// 也与 upgrade 的完整性比对保持一致的纪律。
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return fmt.Errorf("driverproc: binary sha256 mismatch for %q (refusing to run)", path)
	}
	return nil
}

// verifyBySignature 用 ed25519 公钥对 detached 签名文件验签。
//
// sigPath 相对 dir（子进程工作目录）解析，也接受绝对路径——与配置里 Dir 的语义对齐。
func verifyBySignature(path, pubHex, sigFile, dir string) error {
	pub, err := decodePublicKey(pubHex, "ext.pubkey")
	if err != nil {
		return err
	}

	sigPath := sigFile
	if !filepath.IsAbs(sigPath) {
		sigPath = filepath.Join(dir, sigPath)
	}
	sig, err := os.ReadFile(sigPath)
	if err != nil {
		return fmt.Errorf("driverproc: read signature file %q: %w", sigPath, err)
	}

	binary, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("driverproc: read binary for verify: %w", err)
	}

	if !ed25519.Verify(pub, binary, sig) {
		return fmt.Errorf("driverproc: ed25519 signature verification failed for %q (refusing to run)", path)
	}
	return nil
}

// verifyByManifest 按驱动包清单校验将运行的可执行文件：清单验签（信任根 =
// ext.pubkey）→ 驱动 ID 绑定 → 协议/平台/主机版本兼容性 → 二进制摘要 →
// 「清单声明的文件 == 实际 exec 的文件」。任一步失败都拒绝拉起。
//
// DriverID 绑定是这里独有的价值：SHA256/裸验签只能证明「这个文件可信」，
// 不能证明「它确实是当前通道声明的那个协议驱动」。一个签过名的 modbus 驱动
// 被配到 focas 通道上，裸验签会放行，清单模式不会。
func verifyByManifest(path string, opt Options) error {
	if opt.PubKey == "" {
		return errors.New("driverproc: ext.manifest requires ext.pubkey as verification trust anchor")
	}
	pub, err := decodePublicKey(opt.PubKey, "ext.pubkey")
	if err != nil {
		return err
	}
	dir := opt.Dir
	if dir == "" {
		// ext.dir 未配置时：绝对清单路径隐含了包目录（清单与二进制同目录）；
		// 相对清单则按当前目录解析，与 exec 的相对路径规则一致。
		if filepath.IsAbs(opt.Manifest) {
			dir = filepath.Dir(opt.Manifest)
		} else {
			dir = "."
		}
	}
	pkg, err := driverpkg.Load(driverpkg.VerifyOptions{
		Dir:              dir,
		ManifestPath:     opt.Manifest,
		SignaturePath:    opt.ManifestSig,
		PublicKey:        pub,
		ExpectedDriverID: opt.ProtocolID,
		Host: driverpkg.HostInfo{
			Version:         opt.HostVersion,
			OS:              runtime.GOOS,
			Arch:            runtime.GOARCH,
			ProtocolVersion: ProtocolVersion,
		},
	})
	if err != nil {
		return fmt.Errorf("driverproc: driver package check: %w", err)
	}
	// exec.Cmd.Path 若为相对路径，是相对 Dir 解析的（见 os/exec 文档）；这里
	// 用同一规则还原，确保 BindsTo 比较的正是子进程将执行的那个文件。
	execPath := path
	if !filepath.IsAbs(execPath) {
		if opt.Dir != "" {
			execPath = filepath.Join(opt.Dir, execPath)
		} else if abs, aerr := filepath.Abs(execPath); aerr == nil {
			execPath = abs
		}
	}
	if err := pkg.BindsTo(execPath, dir); err != nil {
		return fmt.Errorf("driverproc: %w", err)
	}
	if opt.Log != nil {
		opt.Log.Info("driverproc_package_verified",
			"driver", pkg.Manifest.DriverID, "version", pkg.Manifest.Version,
			"protocolVersion", pkg.Manifest.ProtocolVersion, "manifest", pkg.ManifestPath)
	}
	return nil
}

// decodePublicKey 解析十六进制 ed25519 公钥并校验长度。
func decodePublicKey(pubHex, field string) (ed25519.PublicKey, error) {
	pubBytes, err := hex.DecodeString(pubHex)
	if err != nil {
		return nil, fmt.Errorf("driverproc: %s is not valid hex: %w", field, err)
	}
	if len(pubBytes) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("driverproc: %s must be %d bytes, got %d",
			field, ed25519.PublicKeySize, len(pubBytes))
	}
	return ed25519.PublicKey(pubBytes), nil
}
