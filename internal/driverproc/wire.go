package driverproc

// 本文件定义 host（主进程）与 guest（驱动子进程）之间的 RPC 契约。
//
// 设计原则：这是两侧唯一共享的「协议」。host 与 guest 各自独立编译，靠这里的
// 类型 + gob 编解码对齐。契约带版本号（ProtocolVersion），握手时双向校验，不匹配
// 即 fail-closed——对应 G7「契约可版本化」：核心升级后，旧驱动进程要么被版本闸拒掉
// （明确报错），要么继续工作，绝不会「静默半通」。
//
// 为什么用值类型 + 显式错误码而不是直接传 driver.OpError：driver.OpError 的 Err
// 字段是 error 接口，gob 无法编码接口背后的任意类型。这里把错误投影成可编码的
// {Kind, Msg, Temporary}，guest 侧再还原成 *driver.OpError——分类语义（决定重试/
// 熔断）完整穿越进程边界。

import (
	"errors"

	"uic/internal/driver"
	"uic/internal/model"
)

// ProtocolVersion 是本契约的版本。host 与 guest 握手时必须相等，否则拒绝。
//
// 递增规则：破坏性变更（删字段、改语义）必须递增；纯新增可选字段可保持。与
// driver.SDKVersion 是两个独立维度：SDKVersion 是驱动能力契约，ProtocolVersion 是
// 进程传输契约。
const ProtocolVersion = "1"

// Hello 是握手时交换的版本与身份声明。
type Hello struct {
	ProtocolVersion string // 必须等于 ProtocolVersion
	SDKVersion      string // guest 报告的 driver.SDKVersion
	DriverID        string // guest 实现的驱动 ID
}

// MetaArgs / MetaResult 用于从 guest 取回驱动元数据。Meta 以 JSON 传输，原因见
// Host.Meta（ConfigField.Default 是 any，gob 传输接口值需逐类型注册）。
type MetaArgs struct{}

type MetaResult struct {
	JSON string
}

// OpenArgs 是 host 调 guest 的 Open 入参。driver.OpenConfig 里的 Log/Metrics/Lookup
// 是进程内回调，无法（也不应）跨进程传递：Log 在 guest 侧用 slog.Default()，
// Metrics/Lookup 留 nil（计算点驱动是唯一的 Lookup 消费者，属同进程特例，不走子进程）。
type OpenArgs struct {
	Channel model.Channel
	Device  model.Device
}

// OpenResult 是 Open 的返回。ConnID 由 host 在后续 Read/Write/Close 里回传，
// 用于一个子进程托管多条连接时的复用。
type OpenResult struct {
	ConnID string
	Err    *WireError
}

// ReadSpan / WirePointRef 是 driver.ReadSpan 的可编码投影。
type WirePointRef struct {
	ID        string
	Address   model.Address
	DataType  model.DataType
	ByteOrder model.ByteOrder
	Length    int
}

type WireReadSpan struct {
	ID     string
	Points []WirePointRef
}

type WireWriteRequest struct {
	PointID   string
	Address   model.Address
	DataType  model.DataType
	ByteOrder model.ByteOrder
	Value     model.Value
}

// WireRawSample 是 driver.RawSample 的可编码投影（Err 走错误通道）。
//
// 单个点位的 Read 失败不整批报错（契约 PartialReadError：有成功点则 err==nil），
// 失败点用它自己的错误表达。但 driver.RawSample.Err 是 error 接口，gob 无法编码，
// 故这里把每个点位的错误也投影成 WireError——失败点的分类（address/timeout 等）
// 必须穿越进程边界，否则熔断/退避判断会失真。
type WireRawSample struct {
	PointID string
	Value   model.Value
	Quality model.Quality
	Err     *WireError
}

type WireWriteResult struct {
	PointID string
	OK      bool
	Quality model.Quality
	Err     *WireError
}

type ReadArgs struct {
	ConnID string
	Spans  []WireReadSpan
}

type ReadResult struct {
	Samples []WireRawSample
	Err     *WireError
}

type WriteArgs struct {
	ConnID string
	Reqs   []WireWriteRequest
}

type WriteResult struct {
	Results []WireWriteResult
	Err     *WireError
}

type ProbeArgs struct {
	ConnID string
}

type ProbeResult struct {
	Err *WireError
}

type CloseArgs struct {
	ConnID string
}

type CloseResult struct {
	Err *WireError
}

// WireError 是跨进程可编码的错误投影。
type WireError struct {
	Kind      driver.ErrorKind
	Msg       string
	Temporary bool
}

func (e *WireError) toError() error {
	if e == nil {
		return nil
	}
	return &driver.OpError{
		Kind: e.Kind, Op: "driverproc", Msg: e.Msg, Temporary: e.Temporary,
	}
}

// wireErrorFromErr 把任意 error 投影成 WireError（保留分类，丢弃原始 error 链——
// 跨进程无法编码接口，分类才是上层唯一消费的语义）。
func wireErrorFromErr(err error) *WireError {
	if err == nil {
		return nil
	}
	kind := driver.KindOf(err)
	var oe *driver.OpError
	tmp := false
	if asErr(err, &oe) {
		tmp = oe.Temporary
	}
	return &WireError{Kind: kind, Msg: err.Error(), Temporary: tmp}
}

// asErr 是 errors.As 的薄封装，集中一处便于测试替换。
func asErr(err error, target any) bool {
	return errors.As(err, target)
}

// ---------------------------------------------------------------------------
// driver 契约类型 <-> wire 投影
// ---------------------------------------------------------------------------

func toWireSpans(spans []driver.ReadSpan) []WireReadSpan {
	out := make([]WireReadSpan, len(spans))
	for i, s := range spans {
		pts := make([]WirePointRef, len(s.Points))
		for j, p := range s.Points {
			pts[j] = WirePointRef{
				ID: p.ID, Address: p.Address, DataType: p.DataType,
				ByteOrder: p.ByteOrder, Length: p.Length,
			}
		}
		out[i] = WireReadSpan{ID: s.ID, Points: pts}
	}
	return out
}

func fromWireSpans(spans []WireReadSpan) []driver.ReadSpan {
	out := make([]driver.ReadSpan, len(spans))
	for i, s := range spans {
		pts := make([]driver.PointRef, len(s.Points))
		for j, p := range s.Points {
			pts[j] = driver.PointRef{
				ID: p.ID, Address: p.Address, DataType: p.DataType,
				ByteOrder: p.ByteOrder, Length: p.Length,
			}
		}
		out[i] = driver.ReadSpan{ID: s.ID, Points: pts}
	}
	return out
}

func toWireWriteReqs(reqs []driver.WriteRequest) []WireWriteRequest {
	out := make([]WireWriteRequest, len(reqs))
	for i, r := range reqs {
		out[i] = WireWriteRequest{
			PointID: r.PointID, Address: r.Address, DataType: r.DataType,
			ByteOrder: r.ByteOrder, Value: r.Value,
		}
	}
	return out
}

func fromWireWriteReqs(reqs []WireWriteRequest) []driver.WriteRequest {
	out := make([]driver.WriteRequest, len(reqs))
	for i, r := range reqs {
		out[i] = driver.WriteRequest{
			PointID: r.PointID, Address: r.Address, DataType: r.DataType,
			ByteOrder: r.ByteOrder, Value: r.Value,
		}
	}
	return out
}

func fromWireSamples(samples []WireRawSample) []driver.RawSample {
	out := make([]driver.RawSample, len(samples))
	for i, s := range samples {
		out[i] = driver.RawSample{PointID: s.PointID, Value: s.Value, Quality: s.Quality, Err: s.Err.toError()}
	}
	return out
}

func fromWireWriteResults(results []WireWriteResult) []driver.WriteResult {
	out := make([]driver.WriteResult, len(results))
	for i, r := range results {
		out[i] = driver.WriteResult{PointID: r.PointID, OK: r.OK, Quality: r.Quality, Err: r.Err.toError()}
	}
	return out
}

// MarshalValue 暴露给 guest：把 driver 返回值里的 model.Value 交给 gob（已是结构体，
// 无需特殊处理）。这里仅留一个显式函数点，让「值跨进程」这件事在代码里可见。
func MarshalValue(v model.Value) model.Value { return v }
