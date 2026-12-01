// Package envelope 实现配置内敏感字段的信封加密（AES-256-GCM）。
//
// 存在的理由：R-2（等保 2.0 数据保密性/剩余信息保护）——南向链路凭据（MQTT
// CONNECT、OPC UA 用户名密码）若明文落在配置文件，一旦配置文件被备份、贴进
// 工单、误提交 git，等于凭据泄露。本包提供「写盘加密、读盘解密」的收口，
// 让配置文件里的 Password 字段不再是明文。
//
// 信封密钥（KEK）来源两条路径，都不引入第三方依赖（ADR-0001 §10 零第三方）：
//   - 环境变量 UIC_CONFIG_KEK：base64 编码的 32 字节密钥，运维通过密钥管理
//     系统注入，不落盘、不进配置、不进日志。
//   - 回退到 SHA-256(server.token)：server.token 已是 admin 凭据，用它派生
//     一个 KEK，避免「为了加密凭据必须先配一个 KEK」的鸡生蛋。安全性弱于
//     专用 KEK（token 泄露即 KEK 泄露），但好过明文。
//
// 存储格式：enc:v1:<base64(nonce ‖ ciphertext+tag)>。前缀 enc:v1: 让解密端
// 一眼识别；不带前缀的 Password 视为明文（向后兼容存量配置，首次 Apply 时
// 自动加密迁移）。
package envelope

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"uic/internal/secret"
)

// Prefix 标识密文字段。Decrypt 只认带这个前缀的输入；不带前缀的视为明文。
const Prefix = "enc:v1:"

// KEKSize 是 AES-256 要求的密钥长度（32 字节）。
const KEKSize = 32

// ErrDecrypt 是解密失败的哨兵（密文被篡改、KEK 不匹配、格式错误）。
// 调用方应 fail-closed：解不开就不返回任何明文，绝不放行「当作明文继续用」。
var ErrDecrypt = errors.New("config/envelope: decrypt failed")

// wipe 是包内清零的接缝。真实实现是 secret.Wipe；测试里替换为 spyWipe，
// 用来断言「敏感缓冲在不再被需要之后确实被清零了」——清零本身不可观察，
// 只能通过它留下的痕迹（被清空的缓冲内容）证明它发生过。
var wipe = secret.Wipe

// IsCiphertext 报告 s 是否是密文（带 enc:v1: 前缀）。
func IsCiphertext(s string) bool {
	return strings.HasPrefix(s, Prefix)
}

// DeriveKEK 从任意口令派生 32 字节 KEK。用 SHA-256 而非 PBKDF2：这里 KEK
// 本身已是高熵密钥（环境变量注入的随机 32 字节，或 server.token 这种 ≥16 字符
// 的强口令），不需要慢哈希；慢哈希只在「用户输入低熵口令」时才必要。
func DeriveKEK(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// Encrypt 用 KEK 加密明文，返回带 enc:v1: 前缀的字符串。空串原样返回
// （空密码不是敏感字段，无需加密）。
func Encrypt(kek []byte, plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	if len(kek) != KEKSize {
		return "", fmt.Errorf("config/envelope: KEK must be %d bytes, got %d", KEKSize, len(kek))
	}

	block, err := aes.NewCipher([]byte(kek))
	if err != nil {
		return "", fmt.Errorf("config/envelope: new cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("config/envelope: new GCM: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("config/envelope: nonce: %w", err)
	}
	// 明文的 []byte 副本自己持有，Seal 之后再清零：Seal 把明文加密写进
	// dst（nonce 缓冲），不保留对 pt 的引用，因此清零是安全的。
	pt := []byte(plaintext)
	// Seal 把密文+认证标签接在 nonce 后，一次性打包便于存储。
	sealed := gcm.Seal(nonce, nonce, pt, nil)
	// 敏感材料用后清零（等保剩余信息保护：敏感信息用后清除）。Go 的 string
	// 不可原地清零——调用方手里的 plaintext string 仍不可控，但把这条路径上
	// 我们自建的临时 []byte 清掉是零成本的纵深防御。
	wipe(pt)
	return Prefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt 解密带 enc:v1: 前缀的字符串。不带前缀的输入视为明文原样返回
// （向后兼容存量配置）；带前缀但解密失败（篡改/KEK 不匹配）返回 ErrDecrypt，
// 调用方必须 fail-closed，绝不放行「当作空密码继续用」。
func Decrypt(kek []byte, stored string) (string, error) {
	if !IsCiphertext(stored) {
		return stored, nil // 明文，原样返回
	}
	if len(kek) != KEKSize {
		return "", fmt.Errorf("%w: KEK must be %d bytes", ErrDecrypt, KEKSize)
	}

	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, Prefix))
	if err != nil {
		return "", fmt.Errorf("%w: base64: %v", ErrDecrypt, err)
	}
	// 用 defer 而不是在成功路径末尾清零：解密失败（GCM 认证不过）时提前 return，
	// 若只在成功路径清，raw 会在失败分支上留在堆里——失败的正是最需要清理的
	// 场景（有人在喂篡改过的密文）。raw 是 nonce+ciphertext+tag，与明文同等
	// 敏感度处理。
	defer wipe(raw)

	block, err := aes.NewCipher([]byte(kek))
	if err != nil {
		return "", fmt.Errorf("%w: new cipher: %v", ErrDecrypt, err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("%w: new GCM: %v", ErrDecrypt, err)
	}
	if len(raw) < gcm.NonceSize() {
		return "", fmt.Errorf("%w: ciphertext too short", ErrDecrypt)
	}

	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrDecrypt, err)
	}
	// gcm.Open 生成的明文缓冲用完即清（等保剩余信息保护：敏感信息用后清除）。
	//
	// 必须先把明文复制进一份「不会被清零」的缓冲再转成 string：Go 规范不保证
	// `string(b)` 一定复制——编译器在能证明 b 之后不再被读取时会直接复用其底层
	// 数组。那意味着「先转 string 再 wipe(b)」会把返回值一起抹成 NUL。本实现
	// 在开发期真实踩到过（TestRoundTrip 变红），所以这里显式复制：out 只被读、
	// 永不写入，清零只作用于 plaintext。
	out := make([]byte, len(plaintext))
	copy(out, plaintext)
	wipe(plaintext)
	// 返回值是 string（不可原地清零，语言层固有限制）；调用方拿到后应尽快用掉，
	// 不要长期留存。
	return string(out), nil
}
