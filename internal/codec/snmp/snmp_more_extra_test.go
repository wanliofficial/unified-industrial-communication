package snmp

// 本文件补齐 snmp 包剩余的可达边角（覆盖率从 93.8% 往 100% 推）。分三块：
//
//   - BER/OID：长度字段声明超过实际剩余字节的拒绝、encodeOID 少于两弧直接返回 nil。
//   - snmp.go：v1/v2c 组帧与解析的各类结构错误（版本/community/PDU 的 TLV 截断、
//     尾部多余字节、varbind 上限、GetBulk 缺字段、varbind 名称/值错误）。
//   - v3.go/usm.go：v3 组帧/解帧、USM 参数、摘要校验、零化 auth 字段、解密与
//     ScopedPDU 解析的防御分支；DES 解密的 privParameters 长度校验。
//
// 无法通过任何输入触发的结构性死代码不在本文件强行覆盖，另有清单：
//   - oid.go decodeOID 的「少于两弧」收尾（非空输入每条完整子标识符至少产生两弧）；
//   - usm.go authDigest 的 len(sum)<n（各摘要长度都 ≤ 对应 hash 输出）；
//   - usm.go encrypt/decryptScoped 里 des/aes.NewCipher 的错误（密钥长度恒定合法）；
//   - v3.go BuildV3 第二次 encodeUSMParams 的错误（入参与第一次完全相同）；
//   - v3.go trimBERSequence 的 r.off > len(b)（tlv 成功即保证不越界）。

import (
	"bytes"
	"strings"
	"testing"
)

// ---------------------------------------------------------
// ber.go / oid.go
// ---------------------------------------------------------

// TestBERLengthShortField 覆盖长度字段声明 n 字节、但缓冲区不足 n 字节的分支。
// 必须用 n<=4 的值，否则会先被「长度字段过长」挡在前面。
func TestBERLengthShortField(t *testing.T) {
	// 0x84 表示后续 4 字节长度，但只跟了 2 字节。
	if _, err := newReader([]byte{0x84, 0x00, 0x00}).length(); err == nil ||
		!strings.Contains(err.Error(), errShort.Error()) {
		t.Fatalf("short length field err = %v, want wrap of errShort", err)
	}
}

// TestEncodeOIDTooFewArcs encodeOID 对不足两弧的 OID 直接返回 nil。
func TestEncodeOIDTooFewArcs(t *testing.T) {
	if got := encodeOID(OID{}); got != nil {
		t.Fatalf("encodeOID(empty) = % x, want nil", got)
	}
	if got := encodeOID(OID{1}); got != nil {
		t.Fatalf("encodeOID(one arc) = % x, want nil", got)
	}
}

// ---------------------------------------------------------
// snmp.go
// ---------------------------------------------------------

// TestBuildRejectsV3Community Build 只接受 v1/v2c；v3 必须走 BuildV3。
func TestBuildRejectsV3Community(t *testing.T) {
	if _, err := Build(Message{Version: V3, Community: "public"}); err == nil ||
		!strings.Contains(err.Error(), "community-based") {
		t.Fatalf("Build(v3) err = %v", err)
	}
}

// TestEncodePDUVarbindLimit encodePDU 在 varbind 数超过上限时拒绝。
func TestEncodePDUVarbindLimit(t *testing.T) {
	p := PDU{Type: PDUGet, Varbinds: make([]Varbind, MaxVarbinds+1)}
	if _, err := encodePDU(p); err == nil ||
		!strings.Contains(err.Error(), "exceeds the 2048 limit") {
		t.Fatalf("encodePDU over-limit err = %v", err)
	}
}

// TestPeekVersionMalformed 覆盖 PeekVersion 的内部 TLV 截断、版本标签类型错误、
// 版本 INTEGER 内容为空三条分支。
func TestPeekVersionMalformed(t *testing.T) {
	// inner.tlv 失败：SEQUENCE 只包了一个无法成形的字节。必须报「截断」而不是
	// 被后面的「版本标签」检查掩盖。
	if _, err := PeekVersion(appendTLV(nil, tagSequence, []byte{0x00})); err == nil ||
		!strings.Contains(err.Error(), errShort.Error()) {
		t.Fatalf("truncated inner element err = %v, want wrap of errShort", err)
	}
	// 版本元素不是 INTEGER（OCTET STRING）。
	if _, err := PeekVersion(appendTLV(nil, tagSequence, appendTLV(nil, tagOctetString, []byte{1}))); err == nil ||
		!strings.Contains(err.Error(), "want INTEGER") {
		t.Fatal("non-INTEGER version element must fail")
	}
	// 版本 INTEGER 的内容为空 → decodeInt 报空整数。
	if _, err := PeekVersion(appendTLV(nil, tagSequence, appendTLV(nil, tagInteger, nil))); err == nil ||
		!strings.Contains(err.Error(), "empty INTEGER") {
		t.Fatalf("empty version INTEGER err = %v", err)
	}
}

// TestParseDatagramTooLarge Parse 拒绝超过 MaxDatagram 的报文。
func TestParseDatagramTooLarge(t *testing.T) {
	if _, err := Parse(make([]byte, MaxDatagram+1)); err == nil ||
		!strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized datagram err = %v", err)
	}
}

// communityMessage 用给定的内层字段拼一条「顶层 SEQUENCE + 指定内容」的报文。
func communityMessage(inner []byte) []byte {
	return appendTLV(nil, tagSequence, inner)
}

// TestParseMalformedHeader 覆盖 Parse 里版本/community 的 TLV 与类型错误。
func TestParseMalformedHeader(t *testing.T) {
	// 版本 TLV 就读不出来：SEQUENCE 内容为空。必须报「截断」。
	if _, err := Parse(communityMessage(nil)); err == nil ||
		!strings.Contains(err.Error(), errShort.Error()) {
		t.Fatalf("empty message content err = %v, want wrap of errShort", err)
	}
	// 版本 INTEGER 内容为空。
	if _, err := Parse(communityMessage(appendTLV(nil, tagInteger, nil))); err == nil ||
		!strings.Contains(err.Error(), "version") {
		t.Fatalf("empty version err = %v", err)
	}
	// community TLV 截断：版本之后只剩一个 OCTET STRING 标签、没有长度。必须报
	// 「截断」，不能被后面的「community 标签」检查掩盖。
	truncated := appendTLV(nil, tagInteger, encodeInt(int64(V2c)))
	truncated = append(truncated, 0x04)
	if _, err := Parse(communityMessage(truncated)); err == nil ||
		!strings.Contains(err.Error(), errShort.Error()) {
		t.Fatalf("truncated community err = %v, want wrap of errShort", err)
	}
	// community 标签不是 OCTET STRING。
	wrongTag := appendTLV(nil, tagInteger, encodeInt(int64(V2c)))
	wrongTag = append(wrongTag, appendTLV(nil, tagInteger, []byte{1})...)
	if _, err := Parse(communityMessage(wrongTag)); err == nil ||
		!strings.Contains(err.Error(), "community tag") {
		t.Fatalf("wrong community tag err = %v", err)
	}
}

// TestParseMalformedPDU 覆盖 Parse 里 PDU 的 TLV 截断与「PDU 后还有字节」。
func TestParseMalformedPDU(t *testing.T) {
	base := appendTLV(nil, tagInteger, encodeInt(int64(V2c)))
	base = append(base, appendTLV(nil, tagOctetString, []byte("public"))...)
	// PDU TLV 截断：只剩 INTEGER 标签、没有长度。必须报「截断」。
	if _, err := Parse(communityMessage(append(append([]byte(nil), base...), 0x02))); err == nil ||
		!strings.Contains(err.Error(), errShort.Error()) {
		t.Fatalf("truncated PDU err = %v, want wrap of errShort", err)
	}
	// PDU 之后还有多余字节。
	pdu, err := encodePDU(PDU{Type: PDUGet, RequestID: 1})
	if err != nil {
		t.Fatal(err)
	}
	body := append(append([]byte(nil), base...), pdu...)
	body = append(body, 0x00)
	if _, err := Parse(communityMessage(body)); err == nil ||
		!strings.Contains(err.Error(), "trailing bytes after PDU") {
		t.Fatalf("trailing after PDU err = %v", err)
	}
}

// TestParsePDUGetBulkMissingRepetitions GetBulk 缺少 max-repetitions 字段。
func TestParsePDUGetBulkMissingRepetitions(t *testing.T) {
	content := appendTLV(nil, tagInteger, encodeInt(1)) // request-id
	content = append(content, appendTLV(nil, tagInteger, encodeInt(0))...)
	if _, err := parsePDU(PDUGetBulk, content); err == nil ||
		!strings.Contains(err.Error(), "max-repetitions") {
		t.Fatalf("missing max-repetitions err = %v", err)
	}
}

// TestParsePDUTrailingAfterList varbind 列表之后还有多余字节。
func TestParsePDUTrailingAfterList(t *testing.T) {
	content := appendTLV(nil, tagInteger, encodeInt(1)) // request-id
	content = append(content, appendTLV(nil, tagInteger, encodeInt(0))...)
	content = append(content, appendTLV(nil, tagInteger, encodeInt(0))...)
	content = append(content, appendTLV(nil, tagSequence, nil)...)
	content = append(content, 0x00)
	if _, err := parsePDU(PDUGet, content); err == nil ||
		!strings.Contains(err.Error(), "trailing bytes after varbind list") {
		t.Fatalf("trailing after varbind list err = %v", err)
	}
}

// TestParseVarbindErrors 覆盖 varbind 名称 TLV 截断、OID 解码错误、值类型不支持。
func TestParseVarbindErrors(t *testing.T) {
	// 名称 TLV 为空，必须报「截断」。
	if _, err := parseVarbind(nil); err == nil ||
		!strings.Contains(err.Error(), errShort.Error()) {
		t.Fatalf("empty varbind err = %v, want wrap of errShort", err)
	}
	// 名称是 OID 但内容以 continuation 结尾 → decodeOID 报错。
	if _, err := parseVarbind(appendTLV(nil, tagOID, []byte{0x80})); err == nil ||
		!strings.Contains(err.Error(), "varbind name") {
		t.Fatalf("bad varbind OID err = %v", err)
	}
	// 名称合法、值类型未知。
	name := appendTLV(nil, tagOID, encodeOID(MustParseOID("1.3.6.1.2.1.1.1.0")))
	name = append(name, appendTLV(nil, 0xEE, []byte{0})...)
	if _, err := parseVarbind(name); err == nil ||
		!strings.Contains(err.Error(), "unsupported value type") {
		t.Fatalf("unknown value type err = %v", err)
	}
}

// TestEncodeVarbindInvalidOID encodeVarbind 在 OID 非法时拒绝。
func TestEncodeVarbindInvalidOID(t *testing.T) {
	if _, err := encodeVarbind(Varbind{OID: OID{3, 1}, Value: Null()}); err == nil ||
		!strings.Contains(err.Error(), "first arc") {
		t.Fatalf("invalid varbind OID err = %v", err)
	}
}

// ---------------------------------------------------------
// usm.go
// ---------------------------------------------------------

// TestDecryptScopedDESPrivParamsLen DES 解密要求 privParameters 恰好 8 字节。
func TestDecryptScopedDESPrivParamsLen(t *testing.T) {
	key := make([]byte, 16)
	if _, err := decryptScoped(PrivDES, key, 1, 1, make([]byte, 4), make([]byte, 8)); err == nil ||
		!strings.Contains(err.Error(), "DES privParameters must be 8 bytes") {
		t.Fatalf("DES short privParams err = %v", err)
	}
}

// ---------------------------------------------------------
// v3.go
// ---------------------------------------------------------

// v3Raw 用给定的 flags 与 msgData 拼一条 v3 外层报文。securityParameters 用
// 合法的 USM 编码，便于把测试聚焦到目标分支。
func v3Raw(t *testing.T, flags MsgFlags, msgData []byte) []byte {
	t.Helper()
	hdr, err := encodeHeaderData(HeaderData{MsgID: 1, MaxSize: 1400, Flags: flags, SecModel: SecurityModelUSM})
	if err != nil {
		t.Fatal(err)
	}
	sec, err := encodeUSMParams(USMSecurityParameters{
		EngineID: testEngine, EngineBoots: 1, EngineTime: 1, UserName: "u",
		AuthParameters: make([]byte, AuthSHA1.DigestLen()), PrivParameters: make([]byte, 8),
	})
	if err != nil {
		t.Fatal(err)
	}
	body := appendTLV(nil, tagInteger, encodeInt(int64(V3)))
	body = append(body, hdr...)
	body = appendTLV(body, tagOctetString, sec)
	body = append(body, msgData...)
	return appendTLV(nil, tagSequence, body)
}

// TestBuildV3EncryptAndUSMErrors 覆盖 BuildV3 里加密失败与 USM 编码失败两条转发。
func TestBuildV3EncryptAndUSMErrors(t *testing.T) {
	scoped := BuildScopedPudgetest()
	// 加密密钥太短 → encryptScoped 报错，BuildV3 原样上抛（194-196）。
	keys := &V3Keys{Auth: AuthSHA1, AuthKey: make([]byte, AuthSHA1.DigestLen()), Priv: PrivDES, PrivKey: []byte{1}}
	hdr := HeaderData{MsgID: 1, MaxSize: 1400, Flags: FlagAuth | FlagPriv | FlagReportable, SecModel: SecurityModelUSM}
	sec := USMSecurityParameters{EngineID: testEngine, EngineBoots: 1, EngineTime: 1, UserName: "u"}
	if _, err := BuildV3(hdr, sec, scoped, keys); err == nil ||
		!strings.Contains(err.Error(), "needs a") {
		t.Fatalf("short privacy key err = %v", err)
	}
	// 负的 engineBoots → encodeUSMParams 报错（215-217 / 300-302）。
	neg := USMSecurityParameters{EngineID: testEngine, EngineBoots: -1, EngineTime: 1}
	h2 := HeaderData{MsgID: 1, MaxSize: 1400, Flags: FlagReportable, SecModel: SecurityModelUSM}
	if _, err := BuildV3(h2, neg, scoped, nil); err == nil ||
		!strings.Contains(err.Error(), "negative engineBoots") {
		t.Fatalf("negative boots err = %v", err)
	}
}

// TestBuildV3HeaderEncodeError 覆盖 build 闭包里 encodeHeaderData 失败，
// 以及外层对 build 错误的转发（223-225 / 234-236 / 288-290）。
// MaxSize 超过 0x7FFFFFFF 能通过 BuildV3 的「>=484」下限检查，落到编码器才被拒。
func TestBuildV3HeaderEncodeError(t *testing.T) {
	scoped := BuildScopedPudgetest()
	hdr := HeaderData{MsgID: 1, MaxSize: 0x80000000, Flags: FlagReportable, SecModel: SecurityModelUSM}
	sec := USMSecurityParameters{EngineID: testEngine, UserName: "u"}
	if _, err := BuildV3(hdr, sec, scoped, nil); err == nil ||
		!strings.Contains(err.Error(), "msgMaxSize") {
		t.Fatalf("oversized MaxSize err = %v", err)
	}
	// 直接调用编码器，钉住 288-290 本身。
	if _, err := encodeHeaderData(HeaderData{MaxSize: -1}); err == nil ||
		!strings.Contains(err.Error(), "out of range") {
		t.Fatalf("encodeHeaderData negative err = %v", err)
	}
}

// TestBuildV3AuthDigestError 覆盖 authFlag 已置位、但认证协议没有摘要实现时的
// 摘要失败转发（245-247）。AuthKey 非空可绕过构造期校验，但 AuthNone 无 HMAC。
func TestBuildV3AuthDigestError(t *testing.T) {
	scoped := BuildScopedPudgetest()
	keys := &V3Keys{Auth: AuthNone, AuthKey: []byte{1}}
	hdr := HeaderData{MsgID: 1, MaxSize: 1400, Flags: FlagAuth | FlagReportable, SecModel: SecurityModelUSM}
	sec := USMSecurityParameters{EngineID: testEngine, EngineBoots: 1, EngineTime: 1, UserName: "u"}
	if _, err := BuildV3(hdr, sec, scoped, keys); err == nil ||
		!strings.Contains(err.Error(), "no digest") {
		t.Fatalf("auth digest err = %v", err)
	}
}

// TestEncodeUSMParamsNegative 直接覆盖 encodeUSMParams 的负数 engineTime 拒绝。
func TestEncodeUSMParamsNegative(t *testing.T) {
	if _, err := encodeUSMParams(USMSecurityParameters{EngineID: testEngine, EngineTime: -1}); err == nil ||
		!strings.Contains(err.Error(), "negative engineBoots/time") {
		t.Fatalf("negative engineTime err = %v", err)
	}
}

// TestDecodeUSMParamsErrors 覆盖 USM 参数解析的截断、越界与尾部多余字节。
func TestDecodeUSMParamsErrors(t *testing.T) {
	// integer 字段 TLV 截断：engineID 之后只剩 INTEGER 标签。必须报「截断」。
	trunc := appendTLV(nil, tagOctetString, testEngine)
	trunc = append(trunc, 0x02)
	if _, err := decodeUSMParams(appendTLV(nil, tagSequence, trunc)); err == nil ||
		!strings.Contains(err.Error(), errShort.Error()) {
		t.Fatalf("truncated usm int err = %v, want wrap of errShort", err)
	}
	// engineBoots 越界（负数）。
	rng := appendTLV(nil, tagOctetString, testEngine)
	rng = append(rng, appendTLV(nil, tagInteger, encodeInt(-1))...)
	if _, err := decodeUSMParams(appendTLV(nil, tagSequence, rng)); err == nil ||
		!strings.Contains(err.Error(), "engineBoots -1 out of range") {
		t.Fatalf("usm boots out of range err = %v", err)
	}
	// 六个字段之后还有多余字节。
	full := appendTLV(nil, tagOctetString, testEngine)
	full = append(full, appendTLV(nil, tagInteger, encodeInt(1))...)
	full = append(full, appendTLV(nil, tagInteger, encodeInt(2))...)
	full = append(full, appendTLV(nil, tagOctetString, []byte("u"))...)
	full = append(full, appendTLV(nil, tagOctetString, nil)...)
	full = append(full, appendTLV(nil, tagOctetString, nil)...)
	full = append(full, appendTLV(nil, tagNull, nil)...)
	if _, err := decodeUSMParams(appendTLV(nil, tagSequence, full)); err == nil ||
		!strings.Contains(err.Error(), "trailing bytes in usm parameters") {
		t.Fatalf("usm trailing err = %v", err)
	}
}

// TestParseV3StructuralErrors 覆盖 ParseV3 的各处结构错误分支。
func TestParseV3StructuralErrors(t *testing.T) {
	// 超过 MaxDatagram。
	if _, err := ParseV3(make([]byte, MaxDatagram+1)); err == nil ||
		!strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized v3 err = %v", err)
	}
	// msgVersion TLV 读不出：SEQUENCE 内容为空。必须报「截断」。
	if _, err := ParseV3(appendTLV(nil, tagSequence, nil)); err == nil ||
		!strings.Contains(err.Error(), errShort.Error()) {
		t.Fatalf("empty v3 content err = %v, want wrap of errShort", err)
	}
	// msgGlobalData TLV 截断：只有版本元素。必须报「截断」。
	onlyVer := appendTLV(nil, tagSequence, appendTLV(nil, tagInteger, encodeInt(int64(V3))))
	if _, err := ParseV3(onlyVer); err == nil ||
		!strings.Contains(err.Error(), errShort.Error()) {
		t.Fatalf("missing msgGlobalData err = %v, want wrap of errShort", err)
	}
	// msgSecurityParameters TLV 截断：版本 + 合法 globalData + 残字节。
	hdr, err := encodeHeaderData(HeaderData{MsgID: 1, MaxSize: 1400, SecModel: SecurityModelUSM})
	if err != nil {
		t.Fatal(err)
	}
	truncSec := appendTLV(nil, tagInteger, encodeInt(int64(V3)))
	truncSec = append(truncSec, hdr...)
	truncSec = append(truncSec, 0x04)
	if _, err := ParseV3(appendTLV(nil, tagSequence, truncSec)); err == nil ||
		!strings.Contains(err.Error(), errShort.Error()) {
		t.Fatalf("truncated security parameters err = %v, want wrap of errShort", err)
	}
	// msgData 之后还有多余字节。
	scoped := BuildScopedPudgetest()
	if _, err := ParseV3(v3Raw(t, FlagReportable, append(append([]byte(nil), scoped...), 0x00))); err == nil ||
		!strings.Contains(err.Error(), "trailing bytes after msgData") {
		t.Fatalf("trailing after msgData err = %v", err)
	}
	// 标志说加密，但 msgData 是明文 SEQUENCE。
	if _, err := ParseV3(v3Raw(t, FlagAuth|FlagPriv, scoped)); err == nil ||
		!strings.Contains(err.Error(), "encrypted msgData tag") {
		t.Fatalf("encrypted-flag with SEQUENCE err = %v", err)
	}
}

// TestDecodeHeaderDataErrors 覆盖 msgSecurityModel 越界与 globalData 尾部多余字节。
func TestDecodeHeaderDataErrors(t *testing.T) {
	body := func(model int, extra []byte) []byte {
		b := appendTLV(nil, tagInteger, encodeInt(1))                 // msgID
		b = append(b, appendTLV(nil, tagInteger, encodeInt(1400))...) // msgMaxSize
		b = append(b, appendTLV(nil, tagOctetString, []byte{0})...)   // msgFlags
		b = append(b, appendTLV(nil, tagInteger, encodeInt(int64(model)))...)
		return append(b, extra...)
	}
	// msgSecurityModel = 0，低于合法下界 1。
	if _, err := decodeHeaderData(body(0, nil)); err == nil ||
		!strings.Contains(err.Error(), "msgSecurityModel 0 out of range") {
		t.Fatalf("model 0 err = %v", err)
	}
	// 四个字段之后还有多余字节。
	if _, err := decodeHeaderData(body(SecurityModelUSM, []byte{0x00})); err == nil ||
		!strings.Contains(err.Error(), "trailing bytes in msgGlobalData") {
		t.Fatalf("globalData trailing err = %v", err)
	}
}

// TestVerifyV3InternalErrors 覆盖零化 auth 字段失败与摘要计算失败两条转发。
func TestVerifyV3InternalErrors(t *testing.T) {
	// authParameters 在原始报文里找不到。
	missing := bytes.Repeat([]byte{0xAA}, AuthSHA1.DigestLen())
	if err := VerifyV3([]byte{0x30, 0x00}, USMSecurityParameters{AuthParameters: missing}, AuthSHA1, make([]byte, AuthSHA1.DigestLen())); err == nil ||
		!strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing auth params err = %v", err)
	}
	// 未知认证协议：DigestLen 为 0，长度校验通过，但 authDigest 无摘要实现。
	if err := VerifyV3([]byte{0x30, 0x00}, USMSecurityParameters{AuthParameters: nil}, AuthProtocol(99), nil); err == nil ||
		!strings.Contains(err.Error(), "no digest") {
		t.Fatalf("unknown auth protocol err = %v", err)
	}
}

// TestZeroAuthFieldErrors 覆盖 zeroAuthField 的空参数、找不到、重复出现。
func TestZeroAuthFieldErrors(t *testing.T) {
	// 空 authParameters 直接原样返回。
	if out, err := zeroAuthField([]byte{1, 2}, nil); err != nil || !bytes.Equal(out, []byte{1, 2}) {
		t.Fatalf("empty auth field = % x, %v", out, err)
	}
	// 找不到。
	if _, err := zeroAuthField([]byte{1, 2, 3}, []byte{9, 9}); err == nil ||
		!strings.Contains(err.Error(), "not found") {
		t.Fatalf("not-found auth field err = %v", err)
	}
	// 同一串出现两次。
	if _, err := zeroAuthField([]byte{1, 2, 1, 2}, []byte{1, 2}); err == nil ||
		!strings.Contains(err.Error(), "more than once") {
		t.Fatalf("duplicate auth field err = %v", err)
	}
}

// TestIndexOfBytesEdges indexOfBytes 的空 needle 与超长 needle。
func TestIndexOfBytesEdges(t *testing.T) {
	if got := indexOfBytes([]byte{1, 2}, nil); got != -1 {
		t.Fatalf("empty needle = %d", got)
	}
	if got := indexOfBytes([]byte{1}, []byte{1, 2}); got != -1 {
		t.Fatalf("needle longer than haystack = %d", got)
	}
}

// TestDecryptScopedBytesPaths 覆盖 DecryptScopedBytes 的错误与成功（含 DES 填充剥离）。
func TestDecryptScopedBytesPaths(t *testing.T) {
	// 错误路径：PrivNone 直接拒绝。
	if _, err := DecryptScopedBytes(PrivNone, nil, 0, 0, nil, nil); err == nil {
		t.Fatal("PrivNone must fail")
	}
	// 成功路径：DES 需要补到 8 字节整数倍，解密后 trimBERSequence 应剥掉填充。
	// 用一个长度不是 8 的倍数的 ScopedPDU，确保「不剥填充」能被断言发现。
	key := make([]byte, 16)
	scoped := []byte{0x30, 0x03, 0x02, 0x01, 0x01}
	ct, privParams, err := encryptScoped(PrivDES, key, 1, 1, make([]byte, 4), scoped)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := DecryptScopedBytes(PrivDES, key, 1, 1, privParams, ct)
	if err != nil {
		t.Fatalf("decrypt bytes: %v", err)
	}
	if !bytes.Equal(plain, scoped) {
		t.Fatalf("decrypted bytes = % x, want the original (padding must be trimmed)", plain)
	}
}

// TestDecryptScopedMethodPaths 覆盖方法版解密：明文直通与解密失败。
func TestDecryptScopedMethodPaths(t *testing.T) {
	// 非加密报文：直接解析 ScopedPDU。
	scoped := BuildScopedPudgetest()
	m := V3Message{ScopedPDU: scoped}
	if err := m.DecryptScoped(PrivNone, nil); err != nil {
		t.Fatalf("plaintext DecryptScoped: %v", err)
	}
	// 加密报文但密文/参数非法：decryptScoped 报错（AES 的 salt 必须 8 字节）。
	bad := V3Message{
		Encrypted: true,
		RawScoped: []byte{1, 2},
		Security:  USMSecurityParameters{PrivParameters: []byte{1}},
	}
	if err := bad.DecryptScoped(PrivAES, make([]byte, 16)); err == nil ||
		!strings.Contains(err.Error(), "AES salt must be 8 bytes") {
		t.Fatalf("invalid ciphertext err = %v", err)
	}
}

// TestTrimBERSequenceError 覆盖 trimBERSequence 的 TLV 截断分支。
func TestTrimBERSequenceError(t *testing.T) {
	if _, ok := trimBERSequence([]byte{0x30, 0x05}); ok {
		t.Fatal("truncated SEQUENCE must not trim")
	}
}

// TestParseScopedPDUErrors 覆盖 ScopedPDU 解析的顶层与字段错误。
func TestParseScopedPDUErrors(t *testing.T) {
	// 顶层 TLV 截断。必须报「截断」。
	if _, err := ParseScopedPDU([]byte{0x30, 0x05}); err == nil ||
		!strings.Contains(err.Error(), errShort.Error()) {
		t.Fatalf("truncated scoped PDU err = %v, want wrap of errShort", err)
	}
	// 顶层不是 SEQUENCE。
	if _, err := ParseScopedPDU(appendTLV(nil, tagOctetString, nil)); err == nil ||
		!strings.Contains(err.Error(), "want SEQUENCE") {
		t.Fatalf("non-SEQUENCE scoped PDU err = %v", err)
	}
	// contextEngineID/contextName 的 TLV 截断。必须报「截断」。
	if _, err := ParseScopedPDU(appendTLV(nil, tagSequence, []byte{0x04})); err == nil ||
		!strings.Contains(err.Error(), errShort.Error()) {
		t.Fatalf("truncated context field err = %v, want wrap of errShort", err)
	}
	// PDU 的 TLV 截断：两个上下文 OCTET STRING 之后只剩一个标签。必须报「截断」。
	noPDU := appendTLV(nil, tagOctetString, nil)
	noPDU = append(noPDU, appendTLV(nil, tagOctetString, nil)...)
	noPDU = append(noPDU, 0x02)
	if _, err := ParseScopedPDU(appendTLV(nil, tagSequence, noPDU)); err == nil ||
		!strings.Contains(err.Error(), errShort.Error()) {
		t.Fatalf("truncated PDU in scoped PDU err = %v, want wrap of errShort", err)
	}
}

// TestV3MessageParseScopedPDUError 覆盖方法版 ScopedPDU 解析的错误转发。
func TestV3MessageParseScopedPDUError(t *testing.T) {
	m := V3Message{ScopedPDU: []byte{0x30, 0x05}}
	if err := m.ParseScopedPDU(); err == nil {
		t.Fatal("invalid ScopedPDU must fail")
	}
}

// TestBuildScopedPDUEncodeError BuildScopedPDU 在 PDU 编码失败时原样上抛。
func TestBuildScopedPDUEncodeError(t *testing.T) {
	bad := PDU{Type: PDUGet, Varbinds: []Varbind{{OID: OID{3, 1}, Value: Null()}}}
	if _, err := BuildScopedPDU(testEngine, "", bad); err == nil ||
		!strings.Contains(err.Error(), "first arc") {
		t.Fatalf("BuildScopedPDU invalid OID err = %v", err)
	}
}

// TestReportKindHintUnknown 覆盖 Hint 的未识别兜底文案。
func TestReportKindHintUnknown(t *testing.T) {
	if got := ReportKind(999).Hint(); got != "未识别的 USM Report" {
		t.Fatalf("unknown ReportKind.Hint = %q", got)
	}
}

// TestCheckTimeWindowNegativeDiff 覆盖 diff 为负时的取绝对值分支：漂移必须
// 先取绝对值再与窗口比较，否则「负向超窗」会被误判为可接受。
func TestCheckTimeWindowNegativeDiff(t *testing.T) {
	if _, ok := CheckTimeWindow(5, 0, 5, 200); ok {
		t.Fatal("large negative drift beyond the window was accepted")
	}
	// 窗口内的负向漂移仍应放行。
	if reason, ok := CheckTimeWindow(5, 50, 5, 100); !ok {
		t.Fatalf("negative drift within window rejected: %s", reason)
	}
}

// TestNowUnixDefault 调用默认 nowUnix，确认它返回一个合理的 Unix 秒。
func TestNowUnixDefault(t *testing.T) {
	if nowUnix() <= 0 {
		t.Fatal("nowUnix must return a positive timestamp")
	}
}
