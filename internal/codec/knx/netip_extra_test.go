package knx

// 本文件补齐 KNXnet/IP 信封此前没覆盖的分支：ServiceName/StatusName 全表、
// HostPort 的缺省端口与 IPv6 拒绝、NewHPAI 的 IPv6/坏端口拒绝、AppendHPAI 的
// 非 IPv4 兜底、ConnectResponse 的无 CRD/失败响应编码与解析、以及各服务解析
// 的过短与错误分支。

import (
	"encoding/hex"
	"net"
	"strings"
	"testing"
)

func TestServiceNameAll(t *testing.T) {
	cases := map[uint16]string{
		SvcSearchRequest:      "SEARCH_REQUEST",
		SvcSearchResponse:     "SEARCH_RESPONSE",
		SvcConnectRequest:     "CONNECT_REQUEST",
		SvcConnectResponse:    "CONNECT_RESPONSE",
		SvcConnectionStateReq: "CONNECTIONSTATE_REQUEST",
		SvcConnectionStateRes: "CONNECTIONSTATE_RESPONSE",
		SvcDisconnectRequest:  "DISCONNECT_REQUEST",
		SvcDisconnectResponse: "DISCONNECT_RESPONSE",
		SvcTunnellingRequest:  "TUNNELLING_REQUEST",
		SvcTunnellingACK:      "TUNNELLING_ACK",
		SvcRoutingIndication:  "ROUTING_INDICATION",
		SvcSecureWrapper:      "SECURE_WRAPPER",
	}
	for svc, want := range cases {
		if got := ServiceName(svc); got != want {
			t.Fatalf("ServiceName(0x%04X) = %q, want %q", svc, got, want)
		}
	}
	// 未知服务回落到十六进制形式。
	if got := ServiceName(0x1234); got != "0x1234" {
		t.Fatalf("unknown service name = %q", got)
	}
}

func TestStatusNameAll(t *testing.T) {
	cases := map[uint8]string{
		StatusNoError:                 "成功",
		StatusHostProtocolType:        "不支持的主机协议类型",
		StatusVersionNotSupported:     "不支持的协议版本",
		StatusSequenceNumber:          "序号错乱",
		StatusConnectionID:            "通道号不存在",
		StatusConnectionType:          "不支持的连接类型",
		StatusConnectionOption:        "不支持的连接选项",
		StatusNoMoreConnections:       "隧道连接数已满",
		StatusNoMoreUniqueConnections: "没有可分配的物理地址",
		StatusDataConnection:          "数据连接错误",
		StatusKNXConnection:           "KNX 总线连接错误",
		StatusTunnellingLayer:         "不支持的隧道层",
	}
	for s, want := range cases {
		if got := StatusName(s); !strings.Contains(got, want) {
			t.Fatalf("StatusName(0x%02X) = %q, want substring %q", s, got, want)
		}
	}
	if got := StatusName(0xEE); !strings.Contains(got, "0xEE") {
		t.Fatalf("unknown status = %q", got)
	}
}

func TestHostPort(t *testing.T) {
	// 已带端口：原样返回。
	if got, err := HostPort("192.168.1.10:50000"); err != nil || got != "192.168.1.10:50000" {
		t.Fatalf("host:port = %q %v", got, err)
	}
	// 缺端口：补默认端口。
	if got, err := HostPort("192.168.1.10"); err != nil || got != "192.168.1.10:3671" {
		t.Fatalf("host only = %q %v", got, err)
	}
	// 空地址报错。
	if _, err := HostPort("  "); err == nil {
		t.Fatal("empty address must fail")
	}
	// 裸 IPv6（无方括号）必须拒绝，否则会与「host + 端口」混淆。
	if _, err := HostPort("fe80::1"); err == nil || !strings.Contains(err.Error(), "IPv6") {
		t.Fatalf("bare IPv6: %v", err)
	}
	// 方括号 IPv6 补端口。
	if got, err := HostPort("[fe80::1]"); err != nil || got != "[fe80::1]:3671" {
		t.Fatalf("bracketed IPv6 = %q %v", got, err)
	}
}

func TestNewHPAIRejections(t *testing.T) {
	// IPv6 字面量只接受 IPv4。
	if _, err := NewHPAI("[fe80::1]:3671"); err == nil || !strings.Contains(err.Error(), "only IPv4") {
		t.Fatalf("IPv6 HPAI: %v", err)
	}
	// 端口非数字。
	if _, err := NewHPAI("192.168.1.1:abc"); err == nil {
		t.Fatal("non-numeric port must fail")
	}
	// 正常 IPv4。
	h, err := NewHPAI("10.0.0.5:3671")
	if err != nil || h.Port != 3671 || h.Protocol != ProtoUDP4 {
		t.Fatalf("valid HPAI = %+v %v", h, err)
	}
}

func TestAppendHPAIIPv6Fallback(t *testing.T) {
	// IP 为 IPv6 时 To4() 为 nil，AppendHPAI 退回全零 IPv4（不 panic）。
	h := HPAI{Protocol: ProtoUDP4, IP: net.ParseIP("::1"), Port: 0x1234}
	b := AppendHPAI(nil, h)
	if got := hex.EncodeToString(b); got != "0801000000001234" {
		t.Fatalf("AppendHPAI IPv6 fallback = %s", got)
	}
}

func TestConnectResponseEncodeWithoutCRD(t *testing.T) {
	// 成功但无 CRD：只有 通道 + 状态 + HPAI，不带连接响应数据块。
	resp := ConnectResponse{Channel: 4, Status: StatusNoError, HasCRD: false}
	b := resp.Encode()
	if len(b) != 2+HPALen {
		t.Fatalf("no-CRD body = %d bytes, want %d", len(b), 2+HPALen)
	}
	// 带 CRD：追加 4 字节数据块（含分配的物理地址）。
	resp.HasCRD = true
	resp.Assigned, _ = ParseIndividualAddress("1.1.0")
	b = resp.Encode()
	if len(b) != 2+HPALen+4 {
		t.Fatalf("CRD body = %d bytes, want %d", len(b), 2+HPALen+4)
	}
}

func TestParseConnectResponseBranches(t *testing.T) {
	h, _ := NewHPAI("192.168.1.10:3671")
	// 失败响应只有 2 字节：解析即返回，不读 HPAI。
	fail := ConnectResponse{Channel: 0, Status: StatusNoMoreConnections}.Encode()
	got, err := ParseConnectResponse(fail)
	if err != nil || got.Status != StatusNoMoreConnections || got.HasCRD {
		t.Fatalf("fail response = %+v %v", got, err)
	}
	// 成功但过短（不足 2 字节）。
	if _, err := ParseConnectResponse([]byte{StatusNoError}); err == nil {
		t.Fatal("1-byte connect response must fail")
	}
	// 成功带 HPAI 但无 CRD。
	ok := ConnectResponse{Channel: 2, Status: StatusNoError, Data: h, HasCRD: false}.Encode()
	got, err = ParseConnectResponse(ok)
	if err != nil || got.Channel != 2 || got.HasCRD {
		t.Fatalf("ok no-CRD = %+v %v", got, err)
	}
}

func TestTunnellingRequestRoundTrip(t *testing.T) {
	cemi := mustHex("2900bce010fa092d010080")
	raw := TunnellingRequest{Channel: 2, Seq: 0x51, CEMI: cemi}.Encode()
	got, err := ParseTunnellingRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Channel != 2 || got.Seq != 0x51 || len(got.CEMI) != len(cemi) {
		t.Fatalf("round trip = %+v", got)
	}
	// 过短与结构长度错误。
	if _, err := ParseTunnellingRequest([]byte{4, 2, 0x51}); err == nil {
		t.Fatal("short tunnelling request must fail")
	}
	if _, err := ParseTunnellingRequest([]byte{5, 2, 0x51, 0, 0}); err == nil {
		t.Fatal("wrong connection-header length must fail")
	}
}

func TestConnectionStateResponseParse(t *testing.T) {
	got, err := ParseConnectionStateResponse([]byte{3, StatusNoError})
	if err != nil || got.Channel != 3 || got.Status != StatusNoError {
		t.Fatalf("state response = %+v %v", got, err)
	}
	if _, err := ParseConnectionStateResponse([]byte{3}); err == nil {
		t.Fatal("1-byte state response must fail")
	}
	// 解析请求里的过短与 HPAI 错误分支。
	if _, err := ParseConnectionStateRequest([]byte{3}); err == nil {
		t.Fatal("1-byte state request must fail")
	}
	if _, err := ParseConnectionStateRequest([]byte{3, 0, 7, 1, 0, 0, 0, 0, 0, 0}); err == nil {
		t.Fatal("state request with bad HPAI must fail")
	}
}

func TestDisconnectResponseParse(t *testing.T) {
	got, err := ParseDisconnectResponse([]byte{3, StatusNoError})
	if err != nil || got.Channel != 3 || got.Status != StatusNoError {
		t.Fatalf("disconnect response = %+v %v", got, err)
	}
	if _, err := ParseDisconnectResponse([]byte{3}); err == nil {
		t.Fatal("1-byte disconnect response must fail")
	}
	if _, err := ParseDisconnectRequest([]byte{3}); err == nil {
		t.Fatal("1-byte disconnect request must fail")
	}
	if _, err := ParseDisconnectRequest([]byte{3, 0, 7, 1, 0, 0, 0, 0, 0, 0}); err == nil {
		t.Fatal("disconnect request with bad HPAI must fail")
	}
}

func TestParseHPAITruncated(t *testing.T) {
	if _, _, err := ParseHPAI([]byte{0x08, 0x01, 0x0a}); err == nil {
		t.Fatal("short HPAI must fail")
	}
}

func TestParseConnectRequestErrors(t *testing.T) {
	// 控制端点 HPAI 结构长度错误。
	if _, err := ParseConnectRequest([]byte{7, 1, 0, 0, 0, 0, 0, 0, 0, 0}); err == nil {
		t.Fatal("bad control HPAI must fail")
	}
	// 控制端点合法、数据端点 HPAI 结构长度错误。
	bad := append(mustHPAI(), 7, 1, 0, 0, 0, 0, 0, 0)
	if _, err := ParseConnectRequest(bad); err == nil {
		t.Fatal("bad data HPAI must fail")
	}
	// 两个 HPAI 之后缺 CRI。
	noCRI := append(mustHPAI(), mustHPAI()...)
	if _, err := ParseConnectRequest(noCRI); err == nil {
		t.Fatal("missing CRI must fail")
	}
	// CRI 长度字段非法（<2）。
	badCRI := append(mustHPAI(), mustHPAI()...)
	badCRI = append(badCRI, 1, ConnTypeTunnel, LayerLink, 0)
	if _, err := ParseConnectRequest(badCRI); err == nil {
		t.Fatal("invalid CRI length must fail")
	}
}

func TestParseConnectResponseHPAIError(t *testing.T) {
	// 状态成功、但数据端点 HPAI 结构长度错误。
	b := []byte{2, StatusNoError, 7, 1, 0, 0, 0, 0, 0, 0}
	if _, err := ParseConnectResponse(b); err == nil {
		t.Fatal("bad data HPAI in connect response must fail")
	}
}

func TestParseTunnellingACKShort(t *testing.T) {
	if _, err := ParseTunnellingACK([]byte{4, 2}); err == nil {
		t.Fatal("short tunnelling ACK must fail")
	}
}

// mustHPAI 返回一个结构长度正确、内容为 0 的 HPAI 字节序列（8 字节）。
func mustHPAI() []byte {
	return []byte{0x08, ProtoUDP4, 0, 0, 0, 0, 0, 0}
}
