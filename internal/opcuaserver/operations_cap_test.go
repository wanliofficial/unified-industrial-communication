package opcuaserver

// operations_cap_test.go 守护「单条 Read/Write 请求的操作数应用层上限」。
//
// 事实核对（诚实登记）：codec 层已用 decodeArrayLen 给各数组设了硬上限——
// BrowseRequest.Nodes 为 256、ReadRequest/WriteRequest.Nodes 为 4096。所以「单条
// 请求塞进 10^5 个操作」并不成立。但 4096 对 **Write** 仍过于宽松：网关模式下每个
// 可写节点的 OnWrite 会串行走到南向设备（单次可达秒级），一条 4096 节点的 Write
// 请求就能让这条连接占用数小时并反复捶打同一设备（可用性 DoS）。这里在应用层再加
// 一道更紧的统一上限 maxOperationsPerRequest，把单条请求的最坏工作量收窄。
// Read 侧则主要限制一次性分配的结果切片大小。

import (
	"testing"

	ua "uic/internal/codec/opcua"
)

// buildReadRequest 造一条带 n 个节点的 Read 请求。
func buildReadRequest(token ua.NodeID, n int) []byte {
	nodes := make([]ua.ReadValueID, n)
	for i := range nodes {
		nodes[i] = ua.ReadValueID{NodeID: ua.StringNode(2, "Plant.Temperature"), AttributeID: ua.AttrValue}
	}
	return ua.ReadRequest{
		Header: ua.RequestHeader{RequestHandle: 40, AuthenticationToken: token},
		Nodes:  nodes,
	}.Encode()
}

// TestReadOverLimitFaults：操作数超过上限的 Read 必须整条回 BadTooManyOperations，
// 而不是逐个处理（那样会分配超大的 results 切片）。
func TestReadOverLimitFaults(t *testing.T) {
	srv := newSim(t)
	c := dial(t, srv)
	c.hello(srv)
	c.open()
	token := c.createSession()

	id, body := c.call(ua.SvcReadRequest, buildReadRequest(token, maxOperationsPerRequest+1))
	if id != ua.SvcServiceFaultResponse {
		t.Fatalf("over-limit read service id = %d, want ServiceFault", id)
	}
	if f := decodeFault(t, body); f.Header.ServiceResult != ua.StatusBadTooManyOperations {
		t.Fatalf("over-limit read fault = %#x, want BadTooManyOperations %#x",
			f.Header.ServiceResult, ua.StatusBadTooManyOperations)
	}
}

// TestReadAtLimitSucceeds：恰好等于上限的请求仍须正常处理（上限是「拒绝更大」，
// 不是「拒绝到上限」）。
func TestReadAtLimitSucceeds(t *testing.T) {
	srv := newSim(t)
	c := dial(t, srv)
	c.hello(srv)
	c.open()
	token := c.createSession()

	id, body := c.call(ua.SvcReadRequest, buildReadRequest(token, maxOperationsPerRequest))
	if id != ua.SvcReadResponse {
		t.Fatalf("at-limit read service id = %d, want ReadResponse (%v)", id, decodeFault(t, body))
	}
	resp, err := ua.DecodeReadResponse(body)
	if err != nil {
		t.Fatalf("decode read: %v", err)
	}
	if len(resp.Values) != maxOperationsPerRequest {
		t.Fatalf("values = %d, want %d", len(resp.Values), maxOperationsPerRequest)
	}
}

// TestBrowseAlreadyBoundedByCodec：BrowseRequest.Nodes 在 codec 层已被 decodeArrayLen
// 限到 256，超过即解码失败（服务端回服务级故障）。本用例把这个「既有硬上限」锁住，
// 说明 Browse 的 O(操作数×地址空间) 工作量本就有界，应用层 1000 的上限对它不会触发。
func TestBrowseAlreadyBoundedByCodec(t *testing.T) {
	srv := newSim(t)
	c := dial(t, srv)
	c.hello(srv)
	c.open()
	token := c.createSession()

	nodes := make([]ua.BrowseDescription, 257) // 超过 codec 的 256
	for i := range nodes {
		nodes[i] = ua.BrowseDescription{NodeID: ua.Numeric(0, ua.NodeObjectsFolder), Direction: ua.BrowseDirectionForward}
	}
	id, _ := c.call(ua.SvcBrowseRequest, ua.BrowseRequest{
		Header: ua.RequestHeader{RequestHandle: 41, AuthenticationToken: token},
		Nodes:  nodes,
	}.Encode())
	if id != ua.SvcServiceFaultResponse {
		t.Fatalf("257-node browse service id = %d, want ServiceFault (codec must reject >256)", id)
	}
}

// TestWriteOverLimitFaults：Write 的超大批量同样在入口被挡住（否则会驱动最多
// 10^5 次外部设备写，每次以秒计）。
func TestWriteOverLimitFaults(t *testing.T) {
	srv := newSim(t)
	c := dial(t, srv)
	c.hello(srv)
	c.open()
	token := c.createSession()

	nodes := make([]ua.WriteValue, maxOperationsPerRequest+1)
	for i := range nodes {
		v := ua.Variant{Type: ua.TypeFloat, Float: 1}
		nodes[i] = ua.WriteValue{NodeID: ua.StringNode(2, "Plant.Temperature"), AttributeID: ua.AttrValue, Value: ua.DataValue{Value: &v}}
	}
	id, body := c.call(ua.SvcWriteRequest, ua.WriteRequest{
		Header: ua.RequestHeader{RequestHandle: 42, AuthenticationToken: token},
		Nodes:  nodes,
	}.Encode())
	if id != ua.SvcServiceFaultResponse {
		t.Fatalf("over-limit write service id = %d, want ServiceFault", id)
	}
	if f := decodeFault(t, body); f.Header.ServiceResult != ua.StatusBadTooManyOperations {
		t.Fatalf("over-limit write fault = %#x, want BadTooManyOperations %#x",
			f.Header.ServiceResult, ua.StatusBadTooManyOperations)
	}
}
