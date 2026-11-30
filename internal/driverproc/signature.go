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
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// verifyBinary 在 fork/exec 之前校验将运行的可执行文件。opt 携带期望摘要或验签材料。
//
// 传入的是 exec.Command 解析后的绝对路径（cmd.Path），与真正会被 exec 的是同一个
// 文件——校验对象即运行对象，杜绝「校验 A、运行 B」的 TOCTOU 错觉（在 exec 解析到
// 实际执行的这一步，路径已定）。
func verifyBinary(path string, opt Options) error {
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
	pubBytes, err := hex.DecodeString(pubHex)
	if err != nil {
		return fmt.Errorf("driverproc: ext.pubkey is not valid hex: %w", err)
	}
	if len(pubBytes) != ed25519.PublicKeySize {
		return fmt.Errorf("driverproc: ext.pubkey must be %d bytes, got %d",
			ed25519.PublicKeySize, len(pubBytes))
	}
	pub := ed25519.PublicKey(pubBytes)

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
