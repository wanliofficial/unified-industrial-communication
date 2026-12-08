package snmp

// 本文件补齐 usm.go 的认证/加密协议名表、各认证算法的 HMAC 路径（SHA-2 系列）、
// AES-192/AES-256 的加密往返，以及加密/解密的错误入参分支。既有测试用
// RFC 3414 的 MD5/SHA-1 向量钉住了密钥派生，但 SHA-2 与长密钥 AES 的分支
// 此前没有走。

import (
	"bytes"
	"strings"
	"testing"
)

func TestAuthProtocolString(t *testing.T) {
	cases := map[AuthProtocol]string{
		AuthNone: "none", AuthMD5: "MD5", AuthSHA1: "SHA",
		AuthSHA224: "SHA-224", AuthSHA256: "SHA-256",
		AuthSHA384: "SHA-384", AuthSHA512: "SHA-512",
	}
	for a, want := range cases {
		if got := a.String(); got != want {
			t.Fatalf("%d.String() = %q, want %q", int(a), got, want)
		}
	}
	if got := AuthProtocol(99).String(); !strings.Contains(got, "99") {
		t.Fatalf("unknown auth = %q", got)
	}
}

func TestPrivProtocolString(t *testing.T) {
	cases := map[PrivProtocol]string{
		PrivNone: "none", PrivDES: "DES", PrivAES: "AES",
		PrivAES192: "AES-192", PrivAES256: "AES-256",
	}
	for p, want := range cases {
		if got := p.String(); got != want {
			t.Fatalf("%d.String() = %q, want %q", int(p), got, want)
		}
	}
	if got := PrivProtocol(99).String(); !strings.Contains(got, "99") {
		t.Fatalf("unknown priv = %q", got)
	}
}

// TestAuthDigestAllAlgorithms 对每一种认证算法做一次 authDigest，覆盖 SHA-2
// 系列的 HMAC 路径（RFC 3414 只给了 MD5/SHA-1 的向量，SHA-2 用往返验证长度与
// 自洽性）。
func TestAuthDigestAllAlgorithms(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	msg := []byte("the quick brown fox")
	for _, a := range []AuthProtocol{AuthMD5, AuthSHA1, AuthSHA224, AuthSHA256, AuthSHA384, AuthSHA512} {
		sum, err := authDigest(a, key, msg)
		if err != nil {
			t.Fatalf("%v authDigest: %v", a, err)
		}
		if len(sum) != a.DigestLen() {
			t.Fatalf("%v digest = %d bytes, want %d", a, len(sum), a.DigestLen())
		}
		sum2, _ := authDigest(a, key, msg)
		if !bytes.Equal(sum, sum2) {
			t.Fatalf("%v digest not reproducible", a)
		}
	}
}

// TestEncryptDecryptAllPrivAlgorithms 覆盖 AES-192/AES-256 的往返（既有测试
// 只覆盖了 DES/AES-128）。
func TestEncryptDecryptAllPrivAlgorithms(t *testing.T) {
	plain := []byte("scoped-pdu-payload")
	cases := []struct {
		priv PrivProtocol
		auth AuthProtocol
	}{
		{PrivAES192, AuthSHA256},
		{PrivAES256, AuthSHA256},
	}
	for _, c := range cases {
		ku, err := PasswordToKey(c.auth, "privpass123")
		if err != nil {
			t.Fatal(err)
		}
		key, err := LocalizeKey(c.auth, ku, testEngine)
		if err != nil {
			t.Fatal(err)
		}
		if len(key) < c.priv.KeyLen() {
			t.Fatalf("%v needs %d-byte key, have %d", c.priv, c.priv.KeyLen(), len(key))
		}
		ct, privParams, err := encryptScoped(c.priv, key, 3, 7, make([]byte, c.priv.saltLen()), plain)
		if err != nil {
			t.Fatalf("%v encrypt: %v", c.priv, err)
		}
		if bytes.Equal(ct, plain) {
			t.Fatalf("%v ciphertext equals plaintext", c.priv)
		}
		if len(privParams) != c.priv.saltLen() {
			t.Fatalf("%v privParams = %d, want %d", c.priv, len(privParams), c.priv.saltLen())
		}
		got, err := decryptScoped(c.priv, key, 3, 7, privParams, ct)
		if err != nil {
			t.Fatalf("%v decrypt: %v", c.priv, err)
		}
		if !bytes.Equal(got, plain) {
			t.Fatalf("%v round trip = %q, want %q", c.priv, got, plain)
		}
	}
}

func TestEncryptDecryptErrorPaths(t *testing.T) {
	key := make([]byte, 16)
	// PrivNone 加密/解密都拒绝。
	if _, _, err := encryptScoped(PrivNone, key, 1, 1, nil, []byte("x")); err == nil {
		t.Fatal("PrivNone encrypt must fail")
	}
	if _, err := decryptScoped(PrivNone, key, 1, 1, nil, []byte("x")); err == nil {
		t.Fatal("PrivNone decrypt must fail")
	}
	// 密钥太短。
	if _, _, err := encryptScoped(PrivAES, make([]byte, 8), 1, 1, make([]byte, 8), []byte("x")); err == nil {
		t.Fatal("short key encrypt must fail")
	}
	if _, err := decryptScoped(PrivAES, make([]byte, 8), 1, 1, make([]byte, 8), []byte("x")); err == nil {
		t.Fatal("short key decrypt must fail")
	}
	// DES：salt 必须 4 字节、engineBoots 范围、ciphertext 必须 8 的倍数。
	if _, _, err := encryptScoped(PrivDES, key, 1, 1, make([]byte, 8), []byte("x")); err == nil {
		t.Fatal("DES with 8-byte salt must fail")
	}
	if _, _, err := encryptScoped(PrivDES, key, -1, 1, make([]byte, 4), []byte("x")); err == nil {
		t.Fatal("DES negative engineBoots must fail")
	}
	if _, err := decryptScoped(PrivDES, key, 1, 1, make([]byte, 8), []byte("short")); err == nil {
		t.Fatal("DES ciphertext not multiple of 8 must fail")
	}
	// AES：salt / privParams 必须 8 字节。
	if _, _, err := encryptScoped(PrivAES, key, 1, 1, make([]byte, 4), []byte("x")); err == nil {
		t.Fatal("AES with 4-byte salt must fail")
	}
	if _, err := decryptScoped(PrivAES, key, 1, 1, make([]byte, 4), []byte("x")); err == nil {
		t.Fatal("AES with 4-byte privParams must fail")
	}
}
