package envelope

// envelope_wipe_test.go 覆盖等保 2.1.6 c)「剩余信息保护」在信封加解密路径上的
// 落地：明文与同路径的解码缓冲在不再被需要时必须被清零，而不是留在堆上等 GC
// 回收（GC 不写零；内存页可能被换出到交换分区、进程 core dump、或被同主机其他
// 进程读 /proc/<pid>/mem）。
//
// 清零本身不可观察，所以用包内的 `wipe` 接缝做白盒断言：
//   - 记录 wipe 收到的每个缓冲「被清之前」的快照，证明它是真正含明文的那个
//     缓冲（不是长度相同的无关拷贝）；
//   - 记录切片头，wipe 返回后检查同一块内存已全零，证明清零真的发生了；
//   - 同时钉住「清零不伤返回值」——Go 在能证明切片不再被读取时会把 []byte 零
//     拷贝转成 string，若直接 `return string(plaintext)` 再清零，返回值会变成
//     NUL。这个陷阱在实现过程中真实触发过（TestRoundTrip 变红），必须留在
//     回归里。
//
// 诚实边界（与本包与 secret 包注释一致）：返回的 string 不可原地清零；调用方
// 传进来的 plaintext/密文字符串也不受本包控制。这里证明的是「本包自建的临时
// 缓冲用后清零」。

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"uic/internal/secret"
)

// wipeCall 是一次 wipe 调用的观察记录。
type wipeCall struct {
	buf    []byte // 同一个底层数组（wipe 之后应全零）
	before []byte // wipe 之前的快照（应含明文/密文材料）
}

// spyWipe 替换包级 wipe，记录调用后再真正清零。
func spyWipe(t *testing.T) *[]wipeCall {
	t.Helper()
	var calls []wipeCall
	orig := wipe
	wipe = func(b []byte) {
		calls = append(calls, wipeCall{buf: b, before: append([]byte(nil), b...)})
		secret.Wipe(b)
	}
	t.Cleanup(func() { wipe = orig })
	return &calls
}

// allZero 报告 b 是否全零（含 nil/空）。
func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// TestEncryptWipesPlaintextBuffer 断言 Encrypt 在把明文交给 Seal 之后清掉了
// 自己持有的明文副本，且不影响返回的密文。
func TestEncryptWipesPlaintextBuffer(t *testing.T) {
	calls := spyWipe(t)
	kek := validKEK()
	const plaintext = "P@ssw0rd!复杂密码"

	enc, err := Encrypt(kek, plaintext)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if len(*calls) == 0 {
		t.Fatal("Encrypt 未调用 wipe：明文缓冲没有被清零")
	}
	// 必须有一个被清的缓冲「清之前」恰好等于明文——否则清掉的可能不是真正的
	// 敏感材料（例如某个无关的等长缓冲）。
	found := false
	for _, c := range *calls {
		if bytes.Equal(c.before, []byte(plaintext)) {
			found = true
			if !allZero(c.buf) {
				t.Fatalf("明文缓冲清后仍非零: %q", c.buf)
			}
		}
	}
	if !found {
		t.Fatalf("被清的缓冲里没有一份是明文本身: %+v", *calls)
	}
	// 清零不能伤到返回值：密文仍可解回明文。
	got, err := Decrypt(kek, enc)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if got != plaintext {
		t.Fatalf("round-trip after wipe = %q, want %q", got, plaintext)
	}
}

// TestDecryptWipesPlaintextAndRaw 断言 Decrypt 清掉 gcm.Open 产出的明文缓冲
// 与 base64 解码出的 raw，且返回的明文完整（不被清零误伤）。
func TestDecryptWipesPlaintextAndRaw(t *testing.T) {
	kek := validKEK()
	const plaintext = "hunter2-with-中文"
	enc, err := Encrypt(kek, plaintext)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	calls := spyWipe(t)
	got, err := Decrypt(kek, enc)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	// 这是零拷贝别名陷阱的回归：先复制再清零，返回值必须完好。
	if got != plaintext {
		t.Fatalf("decrypt result = %q, want %q（清零误伤了别名缓冲？）", got, plaintext)
	}

	sawPlain, sawRaw := false, false
	for _, c := range *calls {
		if !allZero(c.buf) {
			t.Fatalf("被清的缓冲清后仍非零: %q", c.buf)
		}
		switch {
		case bytes.Equal(c.before, []byte(plaintext)):
			sawPlain = true
		case len(c.before) >= 12 && len(c.before) == len(plaintext)+12+16:
			// nonce(12) + 明文 + GCM tag(16)，即 raw 的长度与形态。
			sawRaw = true
		}
	}
	if !sawPlain {
		t.Fatalf("明文缓冲没有被清零: %+v", *calls)
	}
	if !sawRaw {
		t.Fatalf("base64 解码出的 raw 缓冲没有被清零: %+v", *calls)
	}
}

// TestDecryptFailureStillWipesRaw 钉住失败路径：GCM 认证失败（密文被篡改）时
// 提前 return，raw 仍然要被清零——否则「解不开」的分支反而把材料留在堆上。
func TestDecryptFailureStillWipesRaw(t *testing.T) {
	kek := validKEK()

	// 构造一个「格式合法但认证标签错误」的密文：解码 → 翻转 tag 最后一个 bit →
	// 重新编码。这样走的是 gcm.Open 失败分支，而不是 base64 解析失败分支。
	//
	// 注意 spyWipe 必须装在构造之后：Encrypt 自己也会调 wipe，若先装 spy，
	// 它留下的记录会让「失败路径也清了 raw」这条断言假阳性（曾经就是这样漏掉的）。
	good, err := Encrypt(kek, "secret-value")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(good, Prefix))
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0x01
	tampered := Prefix + base64.StdEncoding.EncodeToString(raw)

	calls := spyWipe(t)
	if _, err := Decrypt(kek, tampered); err == nil {
		t.Fatal("篡改的密文必须解密失败")
	}
	if len(*calls) == 0 {
		t.Fatal("解密失败路径没有清零 raw")
	}
	for _, c := range *calls {
		if !allZero(c.buf) {
			t.Fatalf("失败路径上被清的缓冲清后仍非零: %q", c.buf)
		}
	}
}

// TestWipeDoesNotTouchCallerString 如实钉住边界：调用方持有的 plaintext string
// 不可原地清零（Go string 不可变）。本包只能清自己的副本——把这条边界写成
// 断言，避免将来有人误以为「传进来的串也被清了」。
func TestWipeDoesNotTouchCallerString(t *testing.T) {
	kek := validKEK()
	plaintext := "caller-owned-" + strings.Repeat("z", 16)
	if _, err := Encrypt(kek, plaintext); err != nil {
		t.Fatal(err)
	}
	if plaintext != "caller-owned-"+strings.Repeat("z", 16) {
		t.Fatalf("调用方的 string 不变量被破坏: %q", plaintext)
	}
}
