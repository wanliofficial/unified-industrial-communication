package opcua

import (
	"testing"
)

// 本文件补 NodeID/ExpandedNodeID 的分支：IsNull、GUID/ByteString 的字符串
// 形式、parseGUID 的错误路径、Encode 的 GUID 线序、解码失败与 ExpandedNodeID
// 的标志位。既有测试已覆盖数值/字符串 NodeId 的往返与逐字节布局，这里只补
// 缺口，不重复。

func TestNodeIDIsNull(t *testing.T) {
	if !NullNodeID.IsNull() {
		t.Fatal("NullNodeID must be null")
	}
	// 非空：数值型（Kind!=0）无论编号是否为 0 都不是 null。
	if Numeric(0, 0).IsNull() {
		t.Fatal("numeric node must not be null")
	}
	if StringNode(0, "").IsNull() {
		t.Fatal("string node must not be null")
	}
}

func TestNodeIDStringGUIDAndByteString(t *testing.T) {
	// GUID 形式必须输出 `ns=N;g=...` 且 Data1 为大端十六进制文本序。
	var g NodeID
	g.Kind = NodeIDGUID
	g.Namespace = 2
	// 文本序字节：Data1=0x11223344, Data2=0x5566, Data3=0x7788, Data4=0x99..0xA0
	g.GUID = [16]byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88,
		0x99, 0x9A, 0x9B, 0x9C, 0x9D, 0x9E, 0x9F, 0xA0}
	if got := g.String(); got != "ns=2;g=11223344-5566-7788-999a-9b9c9d9e9fa0" {
		t.Fatalf("guid string = %q", got)
	}

	// ByteString 形式输出 `ns=N;b=<base64>`。
	var b NodeID
	b.Kind = NodeIDByteString
	b.Namespace = 3
	b.Text = "AAEC" // base64 of {0,1,2}
	if got := b.String(); got != "ns=3;b=AAEC" {
		t.Fatalf("bytestring string = %q", got)
	}
}

func TestParseNodeIDByteStringAndGUID(t *testing.T) {
	// 合法的 base64 ByteString NodeId。
	n, err := ParseNodeID("ns=2;b=AAEC")
	if err != nil {
		t.Fatalf("parse bytestring: %v", err)
	}
	if n.Kind != NodeIDByteString || n.Namespace != 2 || n.Text != "AAEC" {
		t.Fatalf("bytestring node = %+v", n)
	}

	// 非法 base64 必须报错。
	if _, err := ParseNodeID("ns=2;b=!!!notbase64!!!"); err == nil {
		t.Fatal("invalid base64 must error")
	}

	// 合法 GUID。
	gn, err := ParseNodeID("ns=5;g=11223344-5566-7788-999a-9b9c9d9e9fa0")
	if err != nil {
		t.Fatalf("parse guid: %v", err)
	}
	if gn.Kind != NodeIDGUID || gn.Namespace != 5 {
		t.Fatalf("guid node = %+v", gn)
	}
	want := NodeID{Kind: NodeIDGUID, Namespace: 5, GUID: [16]byte{
		0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88,
		0x99, 0x9A, 0x9B, 0x9C, 0x9D, 0x9E, 0x9F, 0xA0}}
	if gn != want {
		t.Fatalf("guid bytes = %+v want %+v", gn, want)
	}
}

func TestParseNodeIDInvalidNamespace(t *testing.T) {
	// ns= 存在但命名空间不是数字。
	if _, err := ParseNodeID("ns=x;s=foo"); err == nil {
		t.Fatal("non-numeric namespace must error")
	}
}

func TestParseNodeIDUnknownIdentifier(t *testing.T) {
	// `x=1` 这种像标识符但受不支持的写法必须报错，而不是当裸字符串。
	if _, err := ParseNodeID("x=1"); err == nil {
		t.Fatal("unknown identifier must error")
	}
}

func TestParseGUIDErrors(t *testing.T) {
	cases := []string{
		"11223344-5566-7788-999a",            // 只有 4 段
		"1122334455667788999a9b9c9d9e9fa0",   // 没有分段
		"11223344-5566-7788-999a-9b9c9d9e9f", // hex 长度不足 32
		"zzzzzzzz-5566-7788-999a-9b9c9d9e9fa0",
	}
	for _, s := range cases {
		if _, err := parseGUID(s); err == nil {
			t.Fatalf("parseGUID(%q) must error", s)
		}
	}
}

func TestNodeIDEncodeGUIDWireOrder(t *testing.T) {
	// GUID 线序：Data1/Data2/Data3 小端，Data4 原样。逐字节钉死。
	n := NodeID{Kind: NodeIDGUID, Namespace: 1, GUID: [16]byte{
		0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88,
		0x99, 0x9A, 0x9B, 0x9C, 0x9D, 0x9E, 0x9F, 0xA0}}
	e := &encoder{}
	n.Encode(e)
	want := []byte{
		0x04, 0x01, 0x00, // kind=GUID, ns=1
		0x44, 0x33, 0x22, 0x11, // Data1 小端
		0x66, 0x55, // Data2 小端
		0x88, 0x77, // Data3 小端
		0x99, 0x9A, 0x9B, 0x9C, 0x9D, 0x9E, 0x9F, 0xA0, // Data4 原样
	}
	if got := e.Bytes(); !equalBytes(got, want) {
		t.Fatalf("guid encode = % x, want % x", got, want)
	}

	// 往返：编出来的字节解回来必须等于原值。
	d := newDecoder(e.Bytes())
	back := d.NodeID()
	if back != n {
		t.Fatalf("guid round trip = %+v want %+v", back, n)
	}
	if d.Err() != nil {
		t.Fatalf("decode err: %v", d.Err())
	}
}

func TestNodeIDDecodeUnknownEncodingFails(t *testing.T) {
	// 编码字节 0x06（未定义）必须报错，而不是静默返回空节点。
	d := newDecoder([]byte{0x06, 0x00, 0x00})
	got := d.NodeID()
	if got.Kind != NodeIDNull {
		t.Fatalf("got %+v, want null node", got)
	}
	if d.Err() == nil {
		t.Fatal("unknown node id encoding must error")
	}
}

func TestExpandedNodeIDRoundTrip(t *testing.T) {
	// 只带 NamespaceURI。
	in := ExpandedNodeID{
		NodeID:       Numeric(0, 2268),
		NamespaceURI: "http://opcfoundation.org/UA/",
	}
	e := &encoder{}
	in.Encode(e)
	d := newDecoder(e.Bytes())
	out := d.ExpandedNodeID()
	if out.NamespaceURI != in.NamespaceURI || out.NodeID != in.NodeID || out.ServerIndex != 0 {
		t.Fatalf("uri-only round trip = %+v", out)
	}

	// 只带 ServerIndex。
	in2 := ExpandedNodeID{NodeID: StringNode(0, "x"), ServerIndex: 7}
	e2 := &encoder{}
	in2.Encode(e2)
	d2 := newDecoder(e2.Bytes())
	out2 := d2.ExpandedNodeID()
	if out2.ServerIndex != 7 || out2.NodeID != in2.NodeID {
		t.Fatalf("index round trip = %+v", out2)
	}

	// 两者都带。
	in3 := ExpandedNodeID{NodeID: Numeric(0, 2268), NamespaceURI: "urn:x", ServerIndex: 3}
	e3 := &encoder{}
	in3.Encode(e3)
	d3 := newDecoder(e3.Bytes())
	out3 := d3.ExpandedNodeID()
	if out3 != in3 {
		t.Fatalf("both round trip = %+v want %+v", out3, in3)
	}
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
