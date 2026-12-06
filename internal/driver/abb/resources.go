// Package abb 实现 ABB Robot Web Services（RWS）的只读状态驱动。
//
// RWS 是 HTTP(S) REST 接口，默认返回 XHTML，加 `?json=1` 返回 HAL JSON；
// 认证走 HTTP Digest。本驱动只覆盖「机器人状态只读核心」这一小片：
// 面板状态、速度倍率、操作模式、RAPID 执行状态。
//
// 五个刻意的边界：
//
//  1. **只读。** RWS 能写（IO 信号的 `?action=set`、RAPID 变量写），但写语义
//     涉及权限、互锁与写后状态机，在没有真机核对前无法保证正确。Write 显式
//     返回 unsupported，而不是「发一个没人验证过的 POST」。
//  2. **不认任意 `rw/...` 路径。** HAL 响应把字段包在 `_embedded._state[0]`
//     里，驱动必须知道「哪个字段才是这个资源的值」。开放任意路径只会得到
//     「解析失败」而不是「不支持」。因此用一张封闭的资源表（resources.go），
//     表外路径在 Open 期即报错。
//  3. **单点问题不升级为链路错误。** 某个资源 404、字段缺失或类型不符，只记
//     在该点的 Err/质量位上，其余点位照常；只有拿不到 HTTP 响应（超时/断连）
//     才把整轮判为链路失败。
//  4. **时间戳不用控制器时钟。** 机器人控制器的时钟常不准（甚至没接 NTP），
//     用它的时间只会制造「采集时刻倒退」的假象；平台统一用本地采集时刻。
//  5. **诚实标注证据强度。** 接口事实来自 ABB 官方 RWS 文档，但尚无真机验证；
//     回环只证明「驱动与内置假控制器自洽」，不代表已在某台控制器上跑过。
package abb

import (
	"fmt"
	"sort"
	"strings"

	"uic/internal/model"
)

// valueKind 是资源字段在 HAL JSON 里的天然值类别。
type valueKind int

const (
	// kindText 表示字段是字符串（多为枚举，如 ctrlstate/opmode/ctrlexecstate）。
	kindText valueKind = iota
	// kindNumber 表示字段是数值（如 speedratio）。
	kindNumber
)

func (k valueKind) String() string {
	switch k {
	case kindText:
		return "text"
	case kindNumber:
		return "number"
	default:
		return "unknown"
	}
}

// dataTypeHint 返回该取值类别建议的点位类型，用于报错时给出现成写法。
func (k valueKind) dataTypeHint() string {
	if k == kindNumber {
		return "a numeric type (e.g. uint16/float64)"
	}
	return "string"
}

// resource 是一条受支持的 RWS 只读资源。
type resource struct {
	// Path 是 RWS 资源路径（不含前导 `/`，不含 `?json=1`）。
	Path string
	// Field 是 `_embedded._state[0]` 里承载该资源值的字段名。
	Field string
	// Kind 是该字段的天然值类别。
	Kind valueKind
	// Note 是给人看的说明（写入文档/报错）。
	Note string
}

// acceptsDataType 判断点位声明的平台类型是否与资源值类别相容。
//
// 文本枚举只接受 string：把 ctrlstate 声明成 bool 需要一套「哪个枚举算 true」
// 的语义映射，驱动不该猜；需要布尔的场景用 computed 点位派生。
func (r resource) acceptsDataType(dt model.DataType) bool {
	if r.Kind == kindText {
		return dt == model.TypeString
	}
	switch dt {
	case model.TypeInt16, model.TypeUint16, model.TypeInt32, model.TypeUint32,
		model.TypeInt64, model.TypeUint64, model.TypeFloat32, model.TypeFloat64:
		return true
	default:
		return false
	}
}

// resourceTable 是 5a 只读核心覆盖的资源。每一项都在 ADR-0011 §3.1 里标注了
// 出处与取值；表本身故意做小，宁缺毋滥。
var resourceTable = []resource{
	{
		Path: "rw/panel/ctrlstate", Field: "ctrlstate", Kind: kindText,
		Note: "控制器面板状态：init/motoron/motoroff/guardstop/emergencystop/emergencystopreset/sysfail",
	},
	{
		Path: "rw/panel/speedratio", Field: "speedratio", Kind: kindNumber,
		Note: "速度倍率（0..100）",
	},
	{
		Path: "rw/panel/opmode", Field: "opmode", Kind: kindText,
		Note: "操作模式（如 MANR/AUTO，具体取值随控制器配置）",
	},
	{
		Path: "rw/rapid/execution", Field: "ctrlexecstate", Kind: kindText,
		Note: "RAPID 执行状态：running/stopped",
	},
}

var resourcesByPath = func() map[string]resource {
	m := make(map[string]resource, len(resourceTable))
	for _, r := range resourceTable {
		m[r.Path] = r
	}
	return m
}()

// normalizePath 把用户写的资源路径归一化成 resourceTable 的键形态：去空白、
// 去前导 `/`、去末尾 `/`。`/rw/panel/ctrlstate` 与 `rw/panel/ctrlstate`
// 指向同一资源，不应因为多写一个斜杠就在导入期被拒。
func normalizePath(p string) string {
	p = strings.TrimSpace(p)
	p = strings.TrimPrefix(p, "/")
	p = strings.TrimSuffix(p, "/")
	return p
}

// LookupResource 按资源路径查表。path 会先经 normalizePath 归一化。
func LookupResource(path string) (resource, bool) {
	r, ok := resourcesByPath[normalizePath(path)]
	return r, ok
}

// ResourcePaths 返回受支持资源的排序列表，供报错与文档使用。
func ResourcePaths() []string {
	out := make([]string, 0, len(resourceTable))
	for _, r := range resourceTable {
		out = append(out, r.Path)
	}
	sort.Strings(out)
	return out
}

// resourcePathList 把受支持资源拼成一行，用于错误提示。
func resourcePathList() string {
	return strings.Join(ResourcePaths(), ", ")
}

// describeResource 生成「路径（字段，取值）」的可读描述。
func describeResource(r resource) string {
	return fmt.Sprintf("%s (field %q, %s)", r.Path, r.Field, r.Kind)
}
