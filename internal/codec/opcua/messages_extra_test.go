package opcua

import (
	"testing"
	"time"
)

// 本文件补齐 messages.go 里尚未覆盖的 Encode/Decode：连接层头、错误报文、
// 安全通道、会话、读、写、浏览、端点。既有测试已覆盖 Hello/Ack/SecureMessage/
// Read/Write/Browse/CreateSession 的解码，这里补编码与响应侧、以及两侧往返。
//
// 断言以「编出来再解回来字段一致」为主，关键的定长字段辅以逐字节/逐字段核对，
// 防止字段顺序写反后仍能自洽往返（这类错误只有布局断言能抓到）。

func testReqHeader() RequestHeader {
	return RequestHeader{
		AuthenticationToken: Numeric(1, 7),
		Timestamp:           time.Unix(1700000000, 0).UTC(),
		RequestHandle:       0x11223344,
		ReturnDiagnostics:   3,
		AuditEntryID:        "audit-1",
		TimeoutHint:         5000,
	}
}

func testRespHeader() ResponseHeader {
	return ResponseHeader{
		Timestamp:     time.Unix(1700000000, 0).UTC(),
		RequestHandle: 0x11223344,
		ServiceResult: StatusGood,
		StringTable:   []string{"a", "b"},
	}
}

func TestConnHeaderRoundTrip(t *testing.T) {
	h := ConnHeader{Type: MsgHello, Chunk: ChunkFinal, Size: 28}
	b := h.Encode()
	if len(b) != 8 {
		t.Fatalf("conn header len = %d", len(b))
	}
	got, err := DecodeConnHeader(b)
	if err != nil || got != h {
		t.Fatalf("conn header round trip = %+v err=%v", got, err)
	}
	// 过短的缓冲必须报错。
	if _, err := DecodeConnHeader(b[:7]); err == nil {
		t.Fatal("short conn header must error")
	}
	// 非法尺寸（<8 或 >64MB）必须报错。
	if _, err := DecodeConnHeader(append([]byte("HELF"), le32(4)...)); err == nil {
		t.Fatal("undersized conn header must error")
	}
	big := append([]byte("HELF"), le32(64<<20+1)...)
	if _, err := DecodeConnHeader(big); err == nil {
		t.Fatal("oversized conn header must error")
	}
}

func TestSecureHeaderRoundTrip(t *testing.T) {
	// 用一条真实的 MSG 报文（含 12 字节安全头）来校验 SecureHeader 的解码与边界。
	b := EncodeSecureMessage(MsgMessage, 9, 5, SequenceHeader{Number: 1, RequestID: 1},
		451, []byte{1, 2, 3})
	if len(b) < 12 {
		t.Fatalf("secure message too short")
	}
	got, err := DecodeSecureHeader(b)
	if err != nil {
		t.Fatalf("secure header: %v", err)
	}
	if got.Type != MsgMessage || got.Chunk != ChunkFinal || got.ChannelID != 9 || got.Size != uint32(len(b)) {
		t.Fatalf("secure header = %+v (len %d)", got, len(b))
	}
	// 过短与非法尺寸。
	if _, err := DecodeSecureHeader(b[:11]); err == nil {
		t.Fatal("short secure header must error")
	}
}

func TestErrorMessageRoundTrip(t *testing.T) {
	m := ErrorMessage{Code: StatusBadCommunicationError, Reason: "transport closed"}
	b := EncodeErrorMessage(m)
	if b[0] != 'E' || b[1] != 'R' || b[2] != 'R' {
		t.Fatalf("error message type = % x", b[:3])
	}
	body := b[8:]
	got, err := DecodeErrorMessage(body)
	if err != nil || got != m {
		t.Fatalf("error message round trip = %+v err=%v", got, err)
	}
}

func TestOpenSecureChannelRoundTrip(t *testing.T) {
	req := OpenSecureChannelRequest{
		Header:                testReqHeader(),
		ClientProtocolVersion: 0,
		RequestType:           TokenRequestIssue,
		SecurityMode:          3, // SignAndEncrypt；本 codec 只做 None，这里用不透明值验证往返
		ClientNonce:           []byte{1, 2, 3, 4},
		RequestedLifetime:     600000,
	}
	gotReq, err := DecodeOpenSecureChannelRequest(req.Encode())
	if err != nil {
		t.Fatalf("decode osch request: %v", err)
	}
	if gotReq.RequestType != TokenRequestIssue || gotReq.SecurityMode != 3 ||
		gotReq.RequestedLifetime != 600000 || len(gotReq.ClientNonce) != 4 {
		t.Fatalf("osch request = %+v", gotReq)
	}

	resp := OpenSecureChannelResponse{
		Header:                testRespHeader(),
		ServerProtocolVersion: 1,
		Token:                 ChannelSecurityToken{ChannelID: 5, TokenID: 6, CreatedAt: time.Unix(1700000000, 0).UTC(), RevisedLifetime: 300000},
		ServerNonce:           []byte{9, 8, 7},
	}
	gotResp, err := DecodeOpenSecureChannelResponse(resp.Encode())
	if err != nil {
		t.Fatalf("decode osch response: %v", err)
	}
	if gotResp.ServerProtocolVersion != 1 || gotResp.Token.ChannelID != 5 || gotResp.Token.TokenID != 6 ||
		gotResp.Token.RevisedLifetime != 300000 || len(gotResp.ServerNonce) != 3 {
		t.Fatalf("osch response = %+v", gotResp)
	}
	if !gotResp.Token.CreatedAt.Equal(resp.Token.CreatedAt) {
		t.Fatalf("created at = %v want %v", gotResp.Token.CreatedAt, resp.Token.CreatedAt)
	}
}

func TestCreateSessionRequestRoundTrip(t *testing.T) {
	req := CreateSessionRequest{
		Header:                  testReqHeader(),
		ServerURI:               "urn:server:plc",
		EndpointURL:             "opc.tcp://plc:4840",
		SessionName:             "gateway-1",
		ClientNonce:             []byte{1, 2, 3},
		ClientCertificate:       []byte{4, 5},
		RequestedSessionTimeout: 1200000,
		MaxResponseMessageSize:  0xFFFF,
		ClientDescription: ApplicationDescription{
			ApplicationURI:      "urn:client",
			ProductURI:          "urn:product",
			ApplicationName:     LocalizedText{Locale: "en", Text: "Client"},
			ApplicationType:     AppTypeClient,
			GatewayServerURI:    "",
			DiscoveryProfileURI: "",
			DiscoveryURLs:       []string{"opc.tcp://client:4840"},
		},
	}
	got, err := DecodeCreateSessionRequest(req.Encode())
	if err != nil {
		t.Fatalf("decode create session: %v", err)
	}
	if got.ServerURI != req.ServerURI || got.EndpointURL != req.EndpointURL ||
		got.SessionName != req.SessionName || got.RequestedSessionTimeout != 1200000 ||
		got.MaxResponseMessageSize != 0xFFFF {
		t.Fatalf("create session = %+v", got)
	}
	if got.ClientDescription.ApplicationURI != "urn:client" ||
		got.ClientDescription.ApplicationName.Text != "Client" ||
		len(got.ClientDescription.DiscoveryURLs) != 1 {
		t.Fatalf("client description = %+v", got.ClientDescription)
	}
}

func TestActivateSessionRoundTrip(t *testing.T) {
	req := ActivateSessionRequest{
		Header:          testReqHeader(),
		ClientSignature: SignatureData{Algorithm: PolicyNone, Signature: []byte{1, 2}},
		ClientSoftwareCertificates: []SignedSoftwareCertificate{
			{CertificateData: []byte{0xAA}, Signature: []byte{0xBB}},
		},
		LocaleIDs:          []string{"zh", "en"},
		UserIdentityToken:  AnonymousIdentityToken("open-policy"),
		UserTokenSignature: SignatureData{Algorithm: PolicyNone},
	}
	gotReq, err := DecodeActivateSessionRequest(req.Encode())
	if err != nil {
		t.Fatalf("decode activate request: %v", err)
	}
	if gotReq.ClientSignature.Algorithm != PolicyNone || len(gotReq.ClientSignature.Signature) != 2 {
		t.Fatalf("client signature = %+v", gotReq.ClientSignature)
	}
	if len(gotReq.ClientSoftwareCertificates) != 1 ||
		len(gotReq.ClientSoftwareCertificates[0].CertificateData) != 1 {
		t.Fatalf("software certs = %+v", gotReq.ClientSoftwareCertificates)
	}
	if len(gotReq.LocaleIDs) != 2 || gotReq.LocaleIDs[0] != "zh" {
		t.Fatalf("locale ids = %v", gotReq.LocaleIDs)
	}
	// 匿名身份令牌里的 PolicyID 必须原样可读。
	pid, err := DecodeAnonymousIdentityToken(gotReq.UserIdentityToken)
	if err != nil || pid != "open-policy" {
		t.Fatalf("identity token policy = %q err=%v", pid, err)
	}

	resp := ActivateSessionResponse{
		Header:      testRespHeader(),
		ServerNonce: []byte{7, 7, 7, 7},
		Results:     []StatusCode{StatusGood, StatusGood},
	}
	gotResp, err := DecodeActivateSessionResponse(resp.Encode())
	if err != nil {
		t.Fatalf("decode activate response: %v", err)
	}
	if len(gotResp.ServerNonce) != 4 || len(gotResp.Results) != 2 || gotResp.Results[1] != StatusGood {
		t.Fatalf("activate response = %+v", gotResp)
	}
}

func TestCloseSessionRoundTrip(t *testing.T) {
	req := CloseSessionRequest{Header: testReqHeader(), DeleteSubscriptions: true}
	gotReq, err := DecodeCloseSessionRequest(req.Encode())
	if err != nil || !gotReq.DeleteSubscriptions {
		t.Fatalf("close session request = %+v err=%v", gotReq, err)
	}
	resp := CloseSessionResponse{Header: testRespHeader()}
	gotResp, err := DecodeCloseSessionResponse(resp.Encode())
	if err != nil || gotResp.Header.ServiceResult != StatusGood {
		t.Fatalf("close session response = %+v err=%v", gotResp, err)
	}
}

func TestCloseSecureChannelRequestRoundTrip(t *testing.T) {
	req := CloseSecureChannelRequest{Header: testReqHeader()}
	got, err := DecodeCloseSecureChannelRequest(req.Encode())
	if err != nil || got.Header.RequestHandle != 0x11223344 {
		t.Fatalf("close secure channel = %+v err=%v", got, err)
	}
}

func TestReadResponseRoundTrip(t *testing.T) {
	dv := Variant{Type: TypeDouble, Float: 21.5}
	in := ReadResponse{
		Header: testRespHeader(),
		Values: []DataValue{
			{Value: &dv, Status: StatusGood, SourceTimestamp: time.Unix(1700000000, 0).UTC()},
			{Status: StatusBadNodeIDUnknown},
		},
	}
	got, err := DecodeReadResponse(in.Encode())
	if err != nil {
		t.Fatalf("decode read response: %v", err)
	}
	if len(got.Values) != 2 {
		t.Fatalf("values = %d", len(got.Values))
	}
	if got.Values[0].Value == nil || got.Values[0].Value.Float != 21.5 {
		t.Fatalf("first value = %+v", got.Values[0])
	}
	if got.Values[1].Status != StatusBadNodeIDUnknown {
		t.Fatalf("second value status = %v", got.Values[1].Status)
	}
}

func TestWriteRequestResponseRoundTrip(t *testing.T) {
	dv := Variant{Type: TypeInt32, Int: 100}
	in := WriteRequest{
		Header: testReqHeader(),
		Nodes: []WriteValue{
			{NodeID: Numeric(0, 2268), AttributeID: AttrValue, Value: DataValue{Value: &dv}},
		},
	}
	gotReq, err := DecodeWriteRequest(in.Encode())
	if err != nil {
		t.Fatalf("decode write request: %v", err)
	}
	if len(gotReq.Nodes) != 1 || gotReq.Nodes[0].NodeID != Numeric(0, 2268) ||
		gotReq.Nodes[0].AttributeID != AttrValue {
		t.Fatalf("write request = %+v", gotReq)
	}
	if gotReq.Nodes[0].Value.Value == nil || gotReq.Nodes[0].Value.Value.Int != 100 {
		t.Fatalf("write value = %+v", gotReq.Nodes[0].Value)
	}

	resp := WriteResponse{Header: testRespHeader(), Results: []StatusCode{StatusGood, StatusBadNotWritable}}
	gotResp, err := DecodeWriteResponse(resp.Encode())
	if err != nil {
		t.Fatalf("decode write response: %v", err)
	}
	if len(gotResp.Results) != 2 || gotResp.Results[0] != StatusGood || gotResp.Results[1] != StatusBadNotWritable {
		t.Fatalf("write response = %+v", gotResp)
	}
}

func TestBrowseRequestResponseRoundTrip(t *testing.T) {
	in := BrowseRequest{
		Header:         testReqHeader(),
		View:           ViewDescription{ViewID: NullNodeID, Timestamp: time.Unix(1700000000, 0).UTC(), ViewVersion: 1},
		MaxRefsPerNode: 20,
		Nodes: []BrowseDescription{
			{
				NodeID:          StringNode(2, "Objects"),
				Direction:       BrowseDirectionForward,
				ReferenceTypeID: Numeric(0, RefOrganizes),
				IncludeSubtypes: true,
				NodeClassMask:   0,
				ResultMask:      0x3F,
			},
		},
	}
	gotReq, err := DecodeBrowseRequest(in.Encode())
	if err != nil {
		t.Fatalf("decode browse request: %v", err)
	}
	if gotReq.MaxRefsPerNode != 20 || len(gotReq.Nodes) != 1 {
		t.Fatalf("browse request = %+v", gotReq)
	}
	nd := gotReq.Nodes[0]
	if nd.NodeID != StringNode(2, "Objects") || nd.Direction != BrowseDirectionForward ||
		nd.ReferenceTypeID != Numeric(0, RefOrganizes) || !nd.IncludeSubtypes {
		t.Fatalf("browse description = %+v", nd)
	}

	resp := BrowseResponse{
		Header: testRespHeader(),
		Results: []BrowseResult{
			{
				Status:            StatusGood,
				ContinuationPoint: []byte{1, 2},
				References: []ReferenceDescription{
					{
						ReferenceTypeID: Numeric(0, RefHasComponent),
						IsForward:       true,
						Target:          ExpandedNodeID{NodeID: Numeric(0, 3001)},
						BrowseName:      QualifiedName{Namespace: 2, Name: "Temp"},
						DisplayName:     LocalizedText{Locale: "en", Text: "Temperature"},
						NodeClass:       1,
						TypeDefinition:  ExpandedNodeID{NodeID: Numeric(0, 63)},
					},
				},
			},
		},
	}
	gotResp, err := DecodeBrowseResponse(resp.Encode())
	if err != nil {
		t.Fatalf("decode browse response: %v", err)
	}
	if len(gotResp.Results) != 1 || len(gotResp.Results[0].References) != 1 {
		t.Fatalf("browse response = %+v", gotResp)
	}
	ref := gotResp.Results[0].References[0]
	if ref.ReferenceTypeID != Numeric(0, RefHasComponent) || !ref.IsForward ||
		ref.Target.NodeID != Numeric(0, 3001) || ref.BrowseName.Name != "Temp" ||
		ref.DisplayName.Text != "Temperature" || ref.TypeDefinition.NodeID != Numeric(0, 63) {
		t.Fatalf("reference = %+v", ref)
	}
}

func TestGetEndpointsRequestResponseRoundTrip(t *testing.T) {
	req := GetEndpointsRequest{
		Header:      testReqHeader(),
		EndpointURL: "opc.tcp://plc:4840",
		LocaleIDs:   []string{"en", "zh"},
		ProfileURIs: []string{PolicyNone},
	}
	gotReq, err := DecodeGetEndpointsRequest(req.Encode())
	if err != nil {
		t.Fatalf("decode get endpoints request: %v", err)
	}
	if gotReq.EndpointURL != req.EndpointURL || len(gotReq.LocaleIDs) != 2 ||
		len(gotReq.ProfileURIs) != 1 || gotReq.ProfileURIs[0] != PolicyNone {
		t.Fatalf("get endpoints request = %+v", gotReq)
	}

	resp := GetEndpointsResponse{
		Header: testRespHeader(),
		Endpoints: []EndpointDescription{
			{
				EndpointURL: "opc.tcp://plc:4840",
				Server: ApplicationDescription{
					ApplicationURI:  "urn:server",
					ApplicationName: LocalizedText{Text: "Server"},
					ApplicationType: AppTypeServer,
				},
				ServerCertificate: []byte{0x01, 0x02},
				SecurityMode:      SecurityModeNone,
				SecurityPolicyURI: PolicyNone,
				UserIdentityTokens: []UserTokenPolicy{
					{PolicyID: "open-policy", TokenType: 1, IssuerEndpointURL: ""},
				},
				TransportProfileURI: TransportBinary,
				SecurityLevel:       2,
			},
		},
	}
	gotResp, err := DecodeGetEndpointsResponse(resp.Encode())
	if err != nil {
		t.Fatalf("decode get endpoints response: %v", err)
	}
	if len(gotResp.Endpoints) != 1 {
		t.Fatalf("endpoints = %d", len(gotResp.Endpoints))
	}
	ep := gotResp.Endpoints[0]
	if ep.EndpointURL != "opc.tcp://plc:4840" || ep.SecurityMode != SecurityModeNone ||
		ep.SecurityLevel != 2 || len(ep.ServerCertificate) != 2 {
		t.Fatalf("endpoint = %+v", ep)
	}
	if len(ep.UserIdentityTokens) != 1 || ep.UserIdentityTokens[0].PolicyID != "open-policy" {
		t.Fatalf("identity tokens = %+v", ep.UserIdentityTokens)
	}
}

func TestDecodeResponseHeaderExtractsServiceResult(t *testing.T) {
	// 从任意服务正文里取出响应头：服务体解析失败时仍能知道服务端返回了什么码。
	e := &encoder{}
	testRespHeader().encode(e)
	got := DecodeResponseHeader(e.Bytes())
	if got.RequestHandle != 0x11223344 || got.ServiceResult != StatusGood {
		t.Fatalf("response header = %+v", got)
	}
	if len(got.StringTable) != 2 || got.StringTable[1] != "b" {
		t.Fatalf("string table = %v", got.StringTable)
	}
}

func le32(v uint32) []byte {
	return []byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)}
}
