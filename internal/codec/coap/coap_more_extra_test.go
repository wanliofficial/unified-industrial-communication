package coap

import (
	"testing"
)

// 本文件给 coap 包补「选项/URI/link-format」三处的边角输入。
//
// 既有测试钉住了金帧、选项扩展排序、Block、SplitURI/HostPort 的常见写法与
// link-format 的引号转义；这里补的是同样会出现在现场、但没有被逐一走到的分支：
//   - Encode 的选项值长度超过编码上限（14 + 65535）；
//   - Decode 的选项扩展字节在 nibble==14 时被截断；
//   - SplitURI 对「带冒号却不是 IPv6 字面量」的坏主机拒绝；
//   - ParseLinkFormat 的尾部空项、无值参数、无分隔符的裸值；
//   - parseQuoted 的悬空转义（`\` 落在引号串末尾）；
//   - HostPort 的「只有方括号、没有主机」。
//
// 全部走公开接口（Encode/Decode/SplitURI/HostPort/ParseLinkFormat），不改内部状态。

// TestEncodeOptionValueTooLong 覆盖 Encode 的选项长度上限：编码只能表达
// 14 + 65535 字节，再长就必须拒绝，而不是把长度截断成错的。
func TestEncodeOptionValueTooLong(t *testing.T) {
	_, err := Encode(Message{
		Type: TypeConfirmable,
		Code: CodeGET,
		Options: []Option{{
			Number: 1,
			Value:  make([]byte, maxOptionValue+1),
		}},
	})
	if err == nil {
		t.Fatal("超过编码上限的选项值应被拒绝")
	}
}

// TestDecodeExtTwoByteTruncated 覆盖 decodeExt 的 nibble==14 扩展字节截断：
// 选项头的 delta 位为 14（需要 2 个扩展字节），但报文只剩 0 个，应报错而不是
// 越界读取。
func TestDecodeExtTwoByteTruncated(t *testing.T) {
	// 4 字节头 + 1 字节选项头（0xE0：delta=14, length=0），没有扩展字节。
	b := []byte{0x40, 0x01, 0x00, 0x01, 0xE0}
	if _, err := Decode(b); err == nil {
		t.Fatal("nibble==14 的扩展字节截断应报错")
	}
}

// TestSplitURIBadBracketlessHost 覆盖 SplitURI 对「带冒号但不是 IPv6 字面量」
// 的坏主机拒绝：`::1` 既不是合法的 host:port，也没有方括号，不能默默补默认端口。
func TestSplitURIBadBracketlessHost(t *testing.T) {
	if _, _, _, err := SplitURI("coap://::1/a"); err == nil {
		t.Fatal("带多个冒号却不带方括号的主机应被拒绝")
	}
}

// TestParseLinkFormatTrailingSeparator 覆盖 ParseLinkFormat 在剥掉尾部逗号后
// 剩余串为空的分支（`s == "" → break`）。
func TestParseLinkFormatTrailingSeparator(t *testing.T) {
	links, err := ParseLinkFormat([]byte("</a>,"))
	if err != nil {
		t.Fatalf("尾随逗号不应报错: %v", err)
	}
	if len(links) != 1 || links[0].Path != "/a" {
		t.Fatalf("links = %+v, 应只得到一条 /a", links)
	}
}

// TestParseLinkFormatBareFlagParam 覆盖 link-format 里「无值参数且已到串尾」的
// 分支（`eq < 0`）：`obs` 这种标志参数没有 `=`，值记为空串。
func TestParseLinkFormatBareFlagParam(t *testing.T) {
	links, err := ParseLinkFormat([]byte("</a>;obs"))
	if err != nil {
		t.Fatalf("裸标志参数不应报错: %v", err)
	}
	if len(links) != 1 {
		t.Fatalf("links = %d", len(links))
	}
	if v, ok := links[0].Params["obs"]; !ok || v != "" {
		t.Fatalf("obs 参数 = %q (存在=%v), 应为空串", v, ok)
	}
}

// TestParseLinkFormatUnquotedValueNoSeparator 覆盖「无引号值且后面没有分隔符」
// 的分支（`cut < 0`）：`ct=40` 直接取到串尾。
func TestParseLinkFormatUnquotedValueNoSeparator(t *testing.T) {
	links, err := ParseLinkFormat([]byte("</a>;ct=40"))
	if err != nil {
		t.Fatalf("无分隔符的裸值不应报错: %v", err)
	}
	if len(links) != 1 || links[0].Params["ct"] != "40" {
		t.Fatalf("links = %+v, ct 应为 40", links)
	}
}

// TestParseLinkFormatDanglingEscape 覆盖 parseQuoted 的悬空转义：
// 引号串以 `\` 结尾（后面没有可转义的字符），应报错而不是吞掉。
func TestParseLinkFormatDanglingEscape(t *testing.T) {
	if _, err := ParseLinkFormat([]byte(`</a>;x="abc\`)); err == nil {
		t.Fatal("以反斜杠结尾的引号串应报错")
	}
}

// TestHostPortEmptyBrackets 覆盖 HostPort 的「只有方括号、没有主机」：
// `[]` 剥掉方括号后为空，应报错而不是拼出 `:5683`。
func TestHostPortEmptyBrackets(t *testing.T) {
	if _, err := HostPort("[]"); err == nil {
		t.Fatal("空方括号主机应被拒绝")
	}
}
