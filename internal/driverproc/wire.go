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
// 是进程内回调，无法（也不应）跨进程传递：Lookup 留 nil（计算点驱动是唯一的
// Lookup 消费者，属同进程特例，不走子进程）；**Log 与 Metrics 由 guest 侧用「缓冲 +
// 搭车回传」实现**（见 Telemetry），绝不把 nil 交给第三方驱动——内置驱动里
// 有多处直接 `cfg.Log.Warn(...)` 而不判空，nil 会在子进程里变成 panic。
type OpenArgs struct {
	Channel model.Channel
	Device  model.Device
}

// WireAttr 是一条日志属性（键 → 字符串）。跨进程只承诺「可读」，不承诺类型保真：
// slog 的任意值在 guest 侧就被展平成字符串（结构体/切片/地图用 fmt 呈现），
// 回传到 host 时以 slog.String 重新组装。类型保真需要逐类型注册 gob，收益远小于
// 代价，且日志本就是给人看的事实而不是给程序算的输入。
type WireAttr struct {
	Key string
	Val string
}

// WireLogRecord 是 guest 侧一条结构化日志。
type WireLogRecord struct {
	// Time 是 UnixNano。保留 guest 侧原始时刻而不是 host 收到时刻：日志的价值
	// 一半在「什么时候发生」，回传延迟不该改写它（等保 1.3 d「时间准确性」）。
	Time  int64
	Level string // debug|info|warn|error
	Msg   string
	Attrs []WireAttr
}

// WireMetric 是 guest 侧一次埋点。
//
// Counter 的累加在 guest 侧完成：driver.Metrics.Counter 返回的是闭包，闭包无法
// 跨进程，所以 guest 用同签名的本地实现把 delta 累加进缓冲，drain 时只传「本批次
// 累计增量」；Observe 每次观测各占一条（直方图/分位数需要样本本身，不能求和）。
type WireMetric struct {
	Kind   string // counter|observe
	Name   string
	Labels map[string]string
	Value  float64
}

// Telemetry 是每次 RPC 应答顺带回传的日志与埋点批次（piggyback drain）。
//
// 为什么搭车而不是单开一条日志 RPC：guest 没有监听端口（host 才是客户端），单开
// 需要反向连接或轮询；搭车则让「这条日志」紧挨着「它所属的那次 Open/Read/Write」
// 到达宿主，零额外往返、零额外协程。代价是子进程崩溃时最后一批尚未 drain 的日志
// 会丢——这是如实的边界：需要不丢的审计走 audit（本地落盘），这里服务的是驱动
// 排障日志与埋点。
//
// 有界：guest 侧缓冲满了就丢弃并计数（LogsDropped/MetricsDropped），宿主收到后
// 打一条告警，绝不因为「驱动日志太多」把子进程内存吃光或让 RPC 应答无限膨胀。
type Telemetry struct {
	Logs           []WireLogRecord
	Metrics        []WireMetric
	LogsDropped    uint64
	MetricsDropped uint64
}

// telemetryCarrier 让 host 的 call() 在一个收敛点取回所有应答里的遥测批次，
// 不必在 Adapter 的每个 RPC 方法里各调一次（漏一处就静默丢一批日志）。
type telemetryCarrier interface {
	telemetry() *Telemetry
}

func (r *OpenResult) telemetry() *Telemetry  { return &r.Telemetry }
func (r *ReadResult) telemetry() *Telemetry  { return &r.Telemetry }
func (r *WriteResult) telemetry() *Telemetry { return &r.Telemetry }
func (r *ProbeResult) telemetry() *Telemetry { return &r.Telemetry }
func (r *CloseResult) telemetry() *Telemetry { return &r.Telemetry }

// OpenResult 是 Open 的返回。ConnID 由 host 在后续 Read/Write/Close 里回传，
// 用于一个子进程托管多条连接时的复用。
type OpenResult struct {
	ConnID    string
	Err       *WireError
	Telemetry Telemetry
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
	Samples   []WireRawSample
	Err       *WireError
	Telemetry Telemetry
}

type WriteArgs struct {
	ConnID string
	Reqs   []WireWriteRequest
}

type WriteResult struct {
	Results   []WireWriteResult
	Err       *WireError
	Telemetry Telemetry
}

type ProbeArgs struct {
	ConnID string
}

type ProbeResult struct {
	Err       *WireError
	Telemetry Telemetry
}

type CloseArgs struct {
	ConnID string
}

type CloseResult struct {
	Err       *WireError
	Telemetry Telemetry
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
