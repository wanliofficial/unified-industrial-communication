package release

// release_wipe_test.go 覆盖等保 2.1.6 c)「剩余信息保护」在发布签名路径上的落地：
// Sign 由私钥 hex 解出的 ed25519 私钥副本，在签名返回后必须清零。
//
// 为什么这里值得单独收口：`cmd/uic release sign` 之前只清了自己那一份 privBytes
// （为了推导公钥而解码的副本），但真正用于签名的副本在 release.Sign 内部由
// decodePrivateKey 解出，签名完就随作用域交给 GC——GC 不写零，私钥仍会以明文
// 留在堆页里（可能被换出到交换分区、进 core dump、或被同主机进程读 /proc）。
//
// 清零本身不可观察，用包内 wipe 接缝做白盒断言：记录「清之前」的快照（证明清的
// 是那把真私钥），并检查同一块内存在 Sign 返回后已全零。

import (
	"bytes"
	"encoding/hex"
	"testing"

	"uic/internal/secret"
)

// spyWipe 替换包级 wipe，记录调用后再真正清零。
func spyWipe(t *testing.T) *[][2][]byte {
	t.Helper()
	var calls [][2][]byte
	orig := wipe
	wipe = func(b []byte) {
		calls = append(calls, [2][]byte{append([]byte(nil), b...), b})
		secret.Wipe(b)
	}
	t.Cleanup(func() { wipe = orig })
	return &calls
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// TestSignWipesPrivateKey 断言 Sign 清零了解出的私钥副本，且签名仍然有效。
func TestSignWipesPrivateKey(t *testing.T) {
	keys := newTestKeys(t)
	raw := []byte(`{"schema":"uic-release/v1"}`)
	wantPriv, err := hex.DecodeString(keys.priv)
	if err != nil {
		t.Fatal(err)
	}

	calls := spyWipe(t)
	sig, err := Sign(raw, keys.priv)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if len(*calls) == 0 {
		t.Fatal("Sign 未调用 wipe：私钥副本仍然驻留在堆上")
	}

	found := false
	for _, c := range *calls {
		if !allZero(c[1]) {
			t.Fatalf("被清的缓冲清后仍非零: %x", c[1])
		}
		if bytes.Equal(c[0], wantPriv) {
			found = true
		}
	}
	if !found {
		t.Fatalf("被清的缓冲里没有一份是私钥本身: %x", (*calls)[0][0])
	}

	// 清零不能伤到签名：用公钥验签必须通过。
	if err := VerifySignature(raw, sig, keys.pub); err != nil {
		t.Fatalf("签名在清零后失效: %v", err)
	}
	// 签名字节必须真的是那把私钥算出来的：换成另一对密钥验签必须失败，
	// 否则「签名有效」这条断言太弱（例如实现返回了固定字节也会过）。
	other := newTestKeys(t)
	if err := VerifySignature(raw, sig, other.pub); err == nil {
		t.Fatal("用另一把公钥验签竟然通过：签名与密钥没有绑定")
	}
}

// TestSignInvalidKeyDoesNotLeak 钉住「解码失败路径不留半成品」：非法 hex 或
// 长度不符时，Sign 必须报错且不产生签名；此时没有成功的私钥副本需要清，但
// 也不能悄悄返回零签名。
func TestSignInvalidKeyDoesNotLeak(t *testing.T) {
	for _, priv := range []string{"", "zz", "00"} {
		sig, err := Sign([]byte("d"), priv)
		if err == nil {
			t.Fatalf("priv=%q: want error", priv)
		}
		if sig != nil {
			t.Fatalf("priv=%q: 失败路径不应返回签名", priv)
		}
	}
}
