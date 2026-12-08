package snmp

// 本文件用手工拼接的畸形 v2c 报文，覆盖 Parse → parsePDU 的错误包裹分支：
// 各字段不是 INTEGER、request-id 越界、error-index 为负、GetBulk 的
// non-repeaters/max-repetitions 越界、varbind name 不是 OID、varbind 值带
// 尾随字节。既有测试用 Build 出来的合法报文测往返，没有逐条触发这些包裹路径。

import (
	"strings"
	"testing"
)

// cat 把若干 TLV 直接拼接成 content（不套外层 SEQUENCE）。
func cat(b ...[]byte) []byte {
	var out []byte
	for _, x := range b {
		out = append(out, x...)
	}
	return out
}

func craftGet(pduContent []byte) []byte {
	pdu := appendTLV(nil, byte(PDUGet), pduContent)
	msg := appendTLV(nil, tagInteger, encodeInt(int64(V2c)))
	msg = appendTLV(msg, tagOctetString, []byte("public"))
	msg = append(msg, pdu...)
	return appendTLV(nil, tagSequence, msg)
}

func TestParseCraftErrors(t *testing.T) {
	intTLV := func(v int) []byte { return appendTLV(nil, tagInteger, encodeInt(int64(v))) }
	emptyVBList := appendTLV(nil, tagSequence, nil)

	cases := []struct {
		name string
		pdu  []byte
		want string
	}{
		// 截断：只有 request-id，读 error-status 时撞上 errShort。
		{"truncated pdu", intTLV(1), "error-status"},
		// request-id 不是 INTEGER。
		{"request-id not int", cat(appendTLV(nil, tagOctetString, []byte("x")), intTLV(0)), "request-id tag"},
		// error-status 不是 INTEGER。
		{"error-status not int", cat(intTLV(1), appendTLV(nil, tagOctetString, []byte("x")), intTLV(0)), "error-status tag"},
		// error-index 不是 INTEGER。
		{"error-index not int", cat(intTLV(1), intTLV(0), appendTLV(nil, tagOctetString, []byte("x"))), "error-index tag"},
		// error-index 为负。
		{"error-index negative", cat(intTLV(1), intTLV(0), intTLV(-1), emptyVBList), "negative error-status/index"},
		// varbind 列表缺失（三个字段读完后直接结束）：撞上 errShort。
		{"missing varbind list", cat(intTLV(1), intTLV(0), intTLV(0)), "truncated BER element"},
	}
	for _, c := range cases {
		raw := craftGet(c.pdu)
		_, err := Parse(raw)
		if err == nil {
			t.Fatalf("%s: expected error", c.name)
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: err = %v, want substring %q", c.name, err, c.want)
		}
	}
}

func TestParseGetBulkCraftErrors(t *testing.T) {
	intTLV := func(v int) []byte { return appendTLV(nil, tagInteger, encodeInt(int64(v))) }
	emptyVBList := appendTLV(nil, tagSequence, nil)
	craft := func(pduContent []byte) []byte {
		pdu := appendTLV(nil, byte(PDUGetBulk), pduContent)
		msg := appendTLV(nil, tagInteger, encodeInt(int64(V2c)))
		msg = appendTLV(msg, tagOctetString, []byte("public"))
		msg = append(msg, pdu...)
		return appendTLV(nil, tagSequence, msg)
	}
	// non-repeaters 为负。
	if _, err := Parse(craft(cat(intTLV(1), intTLV(-1), intTLV(10), emptyVBList))); err == nil ||
		!strings.Contains(err.Error(), "negative non-repeaters") {
		t.Fatalf("negative non-repeaters err = %v", err)
	}
	// max-repetitions 为负。
	if _, err := Parse(craft(cat(intTLV(1), intTLV(0), intTLV(-5), emptyVBList))); err == nil ||
		!strings.Contains(err.Error(), "negative non-repeaters") {
		t.Fatalf("negative max-repetitions err = %v", err)
	}
	// non-repeaters 不是 INTEGER。
	if _, err := Parse(craft(cat(intTLV(1), appendTLV(nil, tagOctetString, []byte("x")), intTLV(0), emptyVBList))); err == nil ||
		!strings.Contains(err.Error(), "non-repeaters tag") {
		t.Fatalf("non-repeaters not int err = %v", err)
	}
}

func TestParseVarbindCraftErrors(t *testing.T) {
	intTLV := func(v int) []byte { return appendTLV(nil, tagInteger, encodeInt(int64(v))) }
	valNull := appendTLV(nil, tagNull, nil)
	craft := func(pduContent []byte) []byte {
		pdu := appendTLV(nil, byte(PDUResponse), pduContent)
		msg := appendTLV(nil, tagInteger, encodeInt(int64(V2c)))
		msg = appendTLV(msg, tagOctetString, []byte("public"))
		msg = append(msg, pdu...)
		return appendTLV(nil, tagSequence, msg)
	}
	// varbind 里 name 不是 OID（用 INTEGER 头）。
	badName := appendTLV(nil, tagInteger, encodeInt(1))
	vb := appendTLV(nil, tagSequence, cat(badName, valNull))
	vbList := appendTLV(nil, tagSequence, vb)
	if _, err := Parse(craft(cat(intTLV(1), intTLV(0), intTLV(0), vbList))); err == nil ||
		!strings.Contains(err.Error(), "want OID") {
		t.Fatalf("bad varbind name err = %v", err)
	}
	// varbind 里带尾随字节（值 TLV 之后还有内容）。
	goodName := appendTLV(nil, tagOID, encodeOID(MustParseOID("1.3.6.1")))
	vb2 := appendTLV(nil, tagSequence, cat(append(goodName, valNull...), []byte{0x00}))
	vbList2 := appendTLV(nil, tagSequence, vb2)
	if _, err := Parse(craft(cat(intTLV(1), intTLV(0), intTLV(0), vbList2))); err == nil ||
		!strings.Contains(err.Error(), "trailing bytes in varbind") {
		t.Fatalf("trailing varbind bytes err = %v", err)
	}
}

func TestParseTruncatedFields(t *testing.T) {
	intTLV := func(v int) []byte { return appendTLV(nil, tagInteger, encodeInt(int64(v))) }
	craft := func(pduContent []byte) []byte {
		pdu := appendTLV(nil, byte(PDUGet), pduContent)
		msg := appendTLV(nil, tagInteger, encodeInt(int64(V2c)))
		msg = appendTLV(msg, tagOctetString, []byte("public"))
		msg = append(msg, pdu...)
		return appendTLV(nil, tagSequence, msg)
	}
	// PDU 内容在读取过程中被截断（各字段读取都会撞上 errShort）。
	for name, pdu := range map[string][]byte{
		"cut in request-id": {0x02, 0x02, 0x01},      // INTEGER 头声明 2 字节只给 1
		"cut mid-pdu":       append(intTLV(1), 0x02), // error-status 头后无内容
	} {
		if _, err := Parse(craft(pdu)); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}
}

func TestParseV3TrailingAndShortMsgData(t *testing.T) {
	keys := testKeys(t, AuthSHA1, PrivNone, testEngine)
	pdu, _ := NewRequestPDU(PDUGet, 1, []OID{MustParseOID("1.3.6.1.2.1.1.1.0")})
	scoped, _ := BuildScopedPDU(testEngine, "", pdu)
	sec := USMSecurityParameters{EngineID: testEngine, UserName: "u"}
	raw, err := BuildV3(HeaderData{MsgID: 1, MaxSize: 1400, Flags: FlagAuth | FlagReportable, SecModel: SecurityModelUSM},
		sec, scoped, keys)
	if err != nil {
		t.Fatal(err)
	}
	// 追加尾随字节：ParseV3 在报文层即报「trailing bytes after message」。
	if _, err := ParseV3(append(append([]byte(nil), raw...), 0x00)); err == nil ||
		!strings.Contains(err.Error(), "trailing bytes after message") {
		t.Fatalf("v3 trailing msgData err = %v", err)
	}
}

func TestParseV3VersionAndHeaderErrors(t *testing.T) {
	// 版本号不是 INTEGER（用 OCTET STRING 头 0x04）。外层 SEQUENCE 长度必须
	// 与其内容一致（内容 = `04 01 01` 共 3 字节），否则先撞上长度检查。
	bad := []byte{0x30, 0x03, 0x04, 0x01, 0x01}
	if _, err := ParseV3(bad); err == nil ||
		!strings.Contains(err.Error(), "version tag") {
		t.Fatalf("v3 version tag err = %v", err)
	}
	// v2c 的 Parse 路径同样校验版本元素标签：版本是 OCTET STRING 而非 INTEGER。
	if _, err := Parse(bad); err == nil ||
		!strings.Contains(err.Error(), "version tag") {
		t.Fatalf("v2c version tag err = %v", err)
	}
	// msgGlobalData 不是 SEQUENCE（用 OCTET STRING 头）。
	notSeq := appendTLV(nil, tagInteger, encodeInt(int64(V3)))
	notSeq = appendTLV(notSeq, tagOctetString, nil)
	notSeq = appendTLV(notSeq, tagOctetString, []byte{0x04, 0x00})
	if _, err := ParseV3(appendTLV(nil, tagSequence, notSeq)); err == nil ||
		!strings.Contains(err.Error(), "msgGlobalData tag") {
		t.Fatalf("v3 globalData tag err = %v", err)
	}
}

func TestParseV3EncryptedMsgDataTag(t *testing.T) {
	keys := testKeys(t, AuthSHA1, PrivAES, testEngine)
	pdu, _ := NewRequestPDU(PDUGet, 1, []OID{MustParseOID("1.3.6.1.2.1.1.1.0")})
	scoped, _ := BuildScopedPDU(testEngine, "", pdu)
	// 正常加密报文走 encrypted 分支（msgData 是 OCTET STRING）。
	raw, err := BuildV3(HeaderData{MsgID: 1, MaxSize: 1400, Flags: FlagAuth | FlagPriv | FlagReportable, SecModel: SecurityModelUSM},
		USMSecurityParameters{EngineID: testEngine, EngineBoots: 1, EngineTime: 1, UserName: "u"}, scoped, keys)
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseV3(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Encrypted {
		t.Fatal("expected encrypted message")
	}
	// plaintext 报文走另一分支。
	plain, _ := BuildV3(HeaderData{MsgID: 2, MaxSize: 1400, Flags: FlagAuth | FlagReportable, SecModel: SecurityModelUSM},
		USMSecurityParameters{EngineID: testEngine, UserName: "u"}, scoped, keys)
	mp, err := ParseV3(plain)
	if err != nil {
		t.Fatalf("parse plaintext v3: %v", err)
	}
	if mp.Encrypted {
		t.Fatal("plaintext message must not be encrypted")
	}
	if mp.PDU.Type != PDUGet {
		t.Fatalf("plaintext pdu = %+v", mp.PDU)
	}
}
