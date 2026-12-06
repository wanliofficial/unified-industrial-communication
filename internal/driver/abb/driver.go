package abb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
)

// 内置默认值与上限。
const (
	minTimeout = 200 * time.Millisecond
	maxTimeout = 30 * time.Second

	// maxDocumentBytes 是一份 HAL JSON 的读取上限。状态资源都很小（几 KB），
	// 4 MiB 足以覆盖真实控制器，同时把「地址指到了日志/文件资源」挡在内存外。
	maxDocumentBytes = 4 << 20
)

// Driver 是 ABB RWS 只读状态驱动。
type Driver struct{}

// New 返回驱动。
func New() *Driver { return &Driver{} }

// Meta 声明 ABB RWS 能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:           "abb-rws",
		Name:         "ABB Robot Web Services",
		Version:      "0.1.0",
		SDKVersion:   driver.SDKVersion,
		Roles:        []driver.Role{driver.RoleMaster},
		Transports:   []string{"tcp"},
		AddressKinds: []model.AddressKind{model.AddressSymbol},
		Capabilities: driver.Capabilities{
			Read: driver.CapSupported,
			// 写语义（action=set、互锁、写后状态机）尚无真机核对，诚实标不支持。
			Write:       driver.CapUnsupported,
			Subscribe:   driver.CapUnsupported,
			Browse:      driver.CapUnsupported,
			Discovery:   driver.CapUnsupported,
			MultiRead:   driver.CapUnsupported, // 每个资源一次 GET，点位越多请求越多
			BitAccess:   driver.CapUnsupported,
			StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "控制器地址", Type: "string", Required: true,
				Placeholder: "192.168.1.10", Scope: "channel",
				Help: "RWS 控制器地址；可写 host、http://host[:port]、https://host[:port]。http 省略端口按 80、https 按 443。资源路径统一为 /rw/..."},
			{Name: "labels.username", Label: "Digest 用户名", Type: "string", Scope: "device",
				Placeholder: "Default User",
				Help:        "HTTP Digest 用户名；实际值由现场控制器配置决定（文档示例默认用户为 Default User）"},
			{Name: "labels.password", Label: "Digest 口令", Type: "string", Secret: true, Scope: "device",
				Help: "HTTP Digest 口令；界面按凭据掩码。不要把凭据写进 transport.address"},
			{Name: "labels.timeout", Label: "请求超时", Type: "duration", Scope: "device",
				Default: "3s",
				Help:    "单次 HTTP 请求（含读完响应体）的超时；必须 ≤ device.timeout"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.kind", Label: "寻址方式", Type: "enum", Required: true,
				Enum: []string{"symbol"}, Scope: "point"},
			{Name: "address.path", Label: "RWS 资源路径", Type: "string", Required: true,
				Scope: "point", Placeholder: "rw/panel/ctrlstate",
				Help: "受支持的只读资源路径：rw/panel/ctrlstate、rw/panel/speedratio、rw/panel/opmode、rw/rapid/execution"},
			{Name: "dataType", Label: "数据类型", Type: "enum", Required: true,
				Enum: []string{"string", "int16", "uint16", "int32", "uint32",
					"int64", "uint64", "float32", "float64"},
				Scope: "point",
				Help:  "字符串枚举（ctrlstate/opmode/ctrlexecstate）用 string；speedratio 用数值类型"},
		},
		Description: "ABB Robot Web Services 只读状态驱动（HTTP + Digest + HAL JSON；依据官方文档实现，未经真机验证）",
	}
}

// settings 是设备级可调参数。
type settings struct {
	username string
	password string
	timeout  time.Duration
}

func parseSettings(cfg driver.OpenConfig) (settings, error) {
	st := settings{
		username: strings.TrimSpace(cfg.Device.Labels["username"]),
		password: cfg.Device.Labels["password"],
		timeout:  cfg.Device.TimeoutOrDefault(),
	}
	if st.username == "" && st.password != "" {
		return st, fmt.Errorf("labels.password is set but labels.username is empty")
	}
	if v := strings.TrimSpace(cfg.Device.Labels["timeout"]); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return st, fmt.Errorf("labels.timeout %q: %w", v, err)
		}
		if d < minTimeout || d > maxTimeout {
			return st, fmt.Errorf("labels.timeout %s must be within %s..%s", v, minTimeout, maxTimeout)
		}
		if d > cfg.Device.TimeoutOrDefault() {
			return st, fmt.Errorf("labels.timeout %s exceeds device.timeout %s; "+
				"raise device.timeout or lower timeout", d, cfg.Device.TimeoutOrDefault())
		}
		st.timeout = d
	}
	return st, nil
}

// pointPlan 是一个点位解析后的资源寻址。
type pointPlan struct {
	ref driver.PointRef
	res resource
}

func buildPlans(d model.Device) (map[string]pointPlan, error) {
	plans := make(map[string]pointPlan, len(d.Points))
	for _, p := range d.Points {
		if !p.Enabled {
			continue
		}
		plan, err := planPoint(driver.PointRefOf(d, p))
		if err != nil {
			return nil, err
		}
		if prev, dup := plans[plan.ref.ID]; dup {
			return nil, fmt.Errorf("point %q: duplicate id (also used by resource %q)", plan.ref.ID, prev.res.Path)
		}
		plans[plan.ref.ID] = plan
	}
	return plans, nil
}

func planPoint(ref driver.PointRef) (pointPlan, error) {
	if ref.Address.Kind != model.AddressSymbol {
		return pointPlan{}, fmt.Errorf("point %q: abb-rws requires symbol addressing (the RWS resource path), got %q",
			ref.ID, ref.Address.Kind)
	}
	path := normalizePath(ref.Address.Path)
	if path == "" {
		return pointPlan{}, fmt.Errorf("point %q: address.path required (e.g. rw/panel/ctrlstate)", ref.ID)
	}
	if ref.Address.Selector != "" {
		return pointPlan{}, fmt.Errorf("point %q: address.selector %q has no meaning in abb-rws "+
			"(the value is a field of the resource)", ref.ID, ref.Address.Selector)
	}
	if ref.Address.Index > 0 {
		return pointPlan{}, fmt.Errorf("point %q: address.index %d has no meaning in abb-rws", ref.ID, ref.Address.Index)
	}
	if ref.Address.Length > 0 {
		return pointPlan{}, fmt.Errorf("point %q: address.length %d: the value width comes from the resource and dataType",
			ref.ID, ref.Address.Length)
	}
	if ref.DataType == "" || !ref.DataType.Valid() {
		return pointPlan{}, fmt.Errorf("point %q: invalid dataType %q", ref.ID, ref.DataType)
	}
	res, ok := LookupResource(path)
	if !ok {
		return pointPlan{}, fmt.Errorf("point %q: resource %q is not in the abb-rws read core (supported: %s)",
			ref.ID, path, resourcePathList())
	}
	if !res.acceptsDataType(ref.DataType) {
		return pointPlan{}, fmt.Errorf("point %q: resource %q carries a %s value; declare dataType %s",
			ref.ID, res.Path, res.Kind, res.Kind.dataTypeHint())
	}
	return pointPlan{ref: ref, res: res}, nil
}

// ---------------------------------------------------------------------------
// 连接
// ---------------------------------------------------------------------------

type conn struct {
	devID  string
	base   *url.URL
	client *http.Client
	auth   *digestAuth // nil 表示不做认证（控制器允许匿名访问）
	st     settings
	log    *slog.Logger

	mu     sync.Mutex
	closed bool

	plans map[string]pointPlan
}

// Open 解析点位与基地址，建立 HTTP 客户端。
//
// 不在 Open 里发请求：控制器可能很慢，而 Open 只有一次机会。连通性与认证
// 由 Probe/Read 验证。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	t := cfg.Channel.Transport
	if t.Kind != "tcp" {
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			fmt.Sprintf("abb-rws requires tcp transport (HTTP), got %q", t.Kind), false, nil)
	}
	base, err := ParseBaseURL(t.Address)
	if err != nil {
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID, "invalid transport address", false, err)
	}
	st, err := parseSettings(cfg)
	if err != nil {
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID, "invalid device settings", false, err)
	}
	plans, err := buildPlans(cfg.Device)
	if err != nil {
		return nil, driver.E(driver.ErrAddress, "open", cfg.Device.ID, "invalid point table", false, err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, driver.E(driver.ErrInternal, "open", cfg.Device.ID, "create cookie jar failed", false, err)
	}
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   st.timeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   st.timeout,
		ExpectContinueTimeout: 1 * time.Second,
	}
	c := &conn{
		devID:  cfg.Device.ID,
		base:   base,
		client: &http.Client{Transport: tr, Jar: jar, Timeout: st.timeout},
		st:     st,
		log:    cfg.Log,
		plans:  plans,
	}
	if st.username != "" {
		c.auth = newDigestAuth(st.username, st.password)
	}
	return c, nil
}

// ParseBaseURL 规范化控制器基地址。
//
// 接受 `host`、`host:port`、`http://host[:port]`、`https://host[:port]`。
// 省略端口时按 scheme 推 80/443（RWS 是设备侧常驻的 HTTP 服务，没有像
// MTConnect 5000 那样的非标准注册端口）。允许带子路径（反向代理），但不能再
// 带查询串或片段——那会与驱动自己拼的 `?json=1` 冲突。
func ParseBaseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("address is required")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("parse %q: %w", raw, err)
	}
	switch u.Scheme {
	case "http", "https":
	default:
		return nil, fmt.Errorf("unsupported scheme %q (want http or https)", u.Scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("missing host in %q", raw)
	}
	if u.User != nil {
		// URL 里的凭据会进日志与错误文案；RWS 的凭据应走 labels.username/password。
		return nil, errors.New("credentials in the URL are not supported; use labels.username/labels.password")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("address must not contain a query or fragment")
	}
	if _, _, err := net.SplitHostPort(u.Host); err != nil {
		port := "80"
		if u.Scheme == "https" {
			port = "443"
		}
		host := u.Hostname()
		if strings.Contains(host, ":") {
			u.Host = "[" + host + "]:" + port
		} else {
			u.Host = host + ":" + port
		}
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	return u, nil
}

func (c *conn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	c.client.CloseIdleConnections()
	return nil
}

// resourceURL 拼接基地址、资源路径与 `?json=1`。
func (c *conn) resourceURL(res resource) string {
	u := *c.base
	u.Path = strings.TrimSuffix(c.base.Path, "/") + "/" + res.Path
	q := url.Values{}
	q.Set("json", "1")
	u.RawQuery = q.Encode()
	return u.String()
}

// ---------------------------------------------------------------------------
// HTTP
// ---------------------------------------------------------------------------

// httpResult 是一次 HTTP 往返的原始结果。非 2xx 不在这里判错，交由
// statusError 分类。
type httpResult struct {
	status int
	header http.Header
	body   []byte
	// note 承载「Digest 质询无法应答」这类附加诊断。
	note string
}

// get 发一次 GET，必要时用 HTTP Digest 完成一次质询→应答。
func (c *conn) get(ctx context.Context, res resource, op string) (*httpResult, error) {
	target := c.resourceURL(res)

	do := func(authz string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/hal+json;v=2.0")
		req.Header.Set("User-Agent", "uic-abb-rws/"+driver.SDKVersion)
		if authz != "" {
			req.Header.Set("Authorization", authz)
		}
		return c.client.Do(req)
	}

	var authz string
	if c.auth != nil && c.auth.nonce != "" {
		authz = c.auth.header(http.MethodGet, requestURI(target))
	}
	resp, err := do(authz)
	if err != nil {
		return nil, c.transportError(ctx, op, target, err)
	}

	note := ""
	if resp.StatusCode == http.StatusUnauthorized && c.auth != nil {
		if perr := c.auth.parseChallenge(resp.Header); perr != nil {
			note = "cannot answer the Digest challenge: " + perr.Error()
			drain(resp)
			return &httpResult{status: resp.StatusCode, header: resp.Header, note: note}, nil
		}
		drain(resp)
		resp, err = do(c.auth.header(http.MethodGet, requestURI(target)))
		if err != nil {
			return nil, c.transportError(ctx, op, target, err)
		}
		if resp.StatusCode == http.StatusUnauthorized {
			note = "Digest authentication failed after one retry"
		}
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := readBody(resp, maxDocumentBytes)
	if err != nil {
		if errors.Is(err, errBodyTooLarge) {
			return nil, driver.E(driver.ErrProtocol, op, c.devID,
				fmt.Sprintf("response exceeds %d bytes; is transport.address pointing at a file or log resource?", maxDocumentBytes),
				false, nil)
		}
		if ctx.Err() != nil {
			return nil, driver.E(driver.ErrTimeout, op, c.devID, "context done", true, ctx.Err())
		}
		if isTimeout(err) {
			return nil, driver.E(driver.ErrTimeout, op, c.devID, "timeout while reading the response body", true, err)
		}
		return nil, driver.E(driver.ErrDisconnected, op, c.devID, "read of the response body failed", true, err)
	}
	return &httpResult{status: resp.StatusCode, header: resp.Header, body: body, note: note}, nil
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
}

// requestURI 返回请求行的 Request-URI（path + query），Digest 的 uri 参数
// 必须与它逐字节一致。
func requestURI(target string) string {
	u, err := url.Parse(target)
	if err != nil {
		return target
	}
	return u.RequestURI()
}

var errBodyTooLarge = errors.New("response body too large")

func readBody(resp *http.Response, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errBodyTooLarge
	}
	return body, nil
}

func (c *conn) transportError(ctx context.Context, op, target string, err error) error {
	if ctx.Err() != nil {
		return driver.E(driver.ErrTimeout, op, c.devID, "context done", true, ctx.Err())
	}
	if isTimeout(err) {
		return driver.E(driver.ErrTimeout, op, c.devID,
			fmt.Sprintf("no response from %s within %s", c.base.Host, c.st.timeout), true, err)
	}
	return driver.E(driver.ErrDisconnected, op, c.devID,
		fmt.Sprintf("request to %s failed", target), true, err)
}

func (c *conn) statusError(op string, r *httpResult) error {
	kind := driver.ErrProtocol
	temporary := false
	switch {
	case r.status == http.StatusUnauthorized, r.status == http.StatusForbidden:
		kind = driver.ErrPermission
	case r.status == http.StatusNotFound, r.status == http.StatusGone:
		kind = driver.ErrAddress
	case r.status == http.StatusMethodNotAllowed, r.status == http.StatusNotAcceptable:
		kind = driver.ErrUnsupported
	case r.status == http.StatusRequestTimeout, r.status == http.StatusGatewayTimeout:
		kind, temporary = driver.ErrTimeout, true
	case r.status == http.StatusTooManyRequests:
		kind, temporary = driver.ErrProtocol, true
	case r.status >= 500:
		kind, temporary = driver.ErrProtocol, true
	}
	msg := fmt.Sprintf("controller answered HTTP %d %s", r.status, http.StatusText(r.status))
	if r.note != "" {
		msg += ": " + r.note
	}
	if r.status == http.StatusUnauthorized {
		msg += " (check labels.username / labels.password; RWS requires HTTP Digest)"
	}
	if r.status == http.StatusNotFound {
		msg += " (resource not found; check the RWS path, e.g. /rw/panel/ctrlstate)"
	}
	return driver.E(kind, op, c.devID, msg, temporary, nil)
}

// ---------------------------------------------------------------------------
// HAL JSON 解码
// ---------------------------------------------------------------------------

// decodeState 把 HAL 响应解析成「字段名 → 值」的对象。
//
// RWS 的 `?json=1` 形如：
//
//	{"_links": {...}, "_embedded": {"_state": [{"ctrlstate": "motoron"}]}}
//
// `_state` 在多数资源里是数组，但不同固件也可能给单个对象。这里对两种形态
// 都容错；`_embedded` 若没有 `_state` 但只有一个对象值，也接受（防止某个
// 资源用了别的键名）。完全找不到状态对象时报错，而不是把 `_links` 当字段表。
func decodeState(body []byte) (map[string]any, error) {
	var root map[string]any
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	if emb, ok := asObject(root["_embedded"]); ok {
		if obj := firstObject(emb["_state"]); obj != nil {
			return obj, nil
		}
		if obj := soleObject(emb); obj != nil {
			return obj, nil
		}
	}
	// 非 HAL（已扁平）响应：根对象本身就是字段表。要求它不是空对象。
	if len(root) > 0 {
		return root, nil
	}
	return nil, errors.New("response has no JSON object")
}

// asObject 把 JSON 值折成 map（仅接受对象）。
func asObject(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

// firstObject 从「对象或对象数组」里取第一个对象。
func firstObject(v any) map[string]any {
	switch t := v.(type) {
	case map[string]any:
		return t
	case []any:
		for _, e := range t {
			if m, ok := e.(map[string]any); ok {
				return m
			}
		}
	}
	return nil
}

// soleObject 在 map 只有一个值、且该值是对象/对象数组时返回它。
func soleObject(m map[string]any) map[string]any {
	if len(m) != 1 {
		return nil
	}
	for _, v := range m {
		return firstObject(v)
	}
	return nil
}

// keyList 返回对象的键（排序后），用于「字段缺失」诊断。
func keyList(m map[string]any) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sortStrings(keys)
	return strings.Join(keys, ", ")
}

// sortStrings 是 sort.Strings 的本地包装，避免为一行排序引入额外 import 名。
func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// ---------------------------------------------------------------------------
// 值的类型解释
// ---------------------------------------------------------------------------

// coerce 把 HAL JSON 的原始值按点位声明的 dataType 解释成平台值。
func coerce(v any, dt model.DataType) (model.Value, error) {
	if dt == model.TypeString {
		s, ok := v.(string)
		if !ok {
			return model.Value{}, fmt.Errorf("JSON value is %T, not a string", v)
		}
		return model.TextValue(dt, s), nil
	}
	f, ok := toFloat(v)
	if !ok {
		return model.Value{}, fmt.Errorf("JSON value is %T, not a number", v)
	}
	if !dt.Valid() {
		return model.Value{}, fmt.Errorf("invalid dataType %q", dt)
	}
	if err := checkNumberRange(f, dt); err != nil {
		return model.Value{}, err
	}
	return model.NumValue(dt, f), nil
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case float64:
		return n, true
	default:
		return 0, false
	}
}

func checkNumberRange(f float64, dt model.DataType) error {
	// 整型要求值是整数；JSON 数字在 Go 里是 float64，越界或不整都在这里暴露，
	// 而不是写进一个被截断的值。
	switch dt {
	case model.TypeInt16:
		return intRange(f, -1<<15, 1<<15-1, dt)
	case model.TypeUint16:
		return intRange(f, 0, 1<<16-1, dt)
	case model.TypeInt32:
		return intRange(f, -1<<31, 1<<31-1, dt)
	case model.TypeUint32:
		return intRange(f, 0, 1<<32-1, dt)
	case model.TypeInt64, model.TypeUint64:
		if f != float64(int64(f)) {
			return fmt.Errorf("value %v is not an integer", f)
		}
		return nil
	case model.TypeFloat32, model.TypeFloat64:
		return nil
	default:
		return fmt.Errorf("dataType %q is not numeric", dt)
	}
}

func intRange(f, lo, hi float64, dt model.DataType) error {
	if f != math.Trunc(f) {
		return fmt.Errorf("value %v is not an integer for %s", f, dt)
	}
	if f < lo || f > hi {
		return fmt.Errorf("value %v is out of range for %s", f, dt)
	}
	return nil
}

// ---------------------------------------------------------------------------
// 探测与读
// ---------------------------------------------------------------------------

// Probe 读取核心资源 `rw/panel/ctrlstate`，确认「HTTP 通、Digest 过、HAL
// JSON 解得出来」，从而把「端口上其实是别的服务/登录页」区分开。
func (c *conn) Probe(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return driver.E(driver.ErrDisconnected, "probe", c.devID, "connection closed", true, nil)
	}
	res := resourcesByPath["rw/panel/ctrlstate"]
	r, err := c.get(ctx, res, "probe")
	if err != nil {
		return err
	}
	if r.status < 200 || r.status >= 300 {
		return c.statusError("probe", r)
	}
	if _, err := decodeState(r.body); err != nil {
		return driver.E(driver.ErrProtocol, "probe", c.devID,
			fmt.Sprintf("resource %q did not return a HAL JSON state object: %s", res.Path, err), false, nil)
	}
	return nil
}

// fetchState 取一个资源的状态对象。
func (c *conn) fetchState(ctx context.Context, res resource) (map[string]any, error) {
	r, err := c.get(ctx, res, "read")
	if err != nil {
		return nil, err
	}
	if r.status < 200 || r.status >= 300 {
		return nil, c.statusError("read", r)
	}
	obj, err := decodeState(r.body)
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "read", c.devID,
			fmt.Sprintf("resource %q: %s", res.Path, err), false, nil)
	}
	return obj, nil
}

func (c *conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return nil, driver.E(driver.ErrDisconnected, "read", c.devID, "connection closed", true, nil)
	}
	refs := flattenRefs(spans)
	if len(refs) == 0 {
		return nil, nil
	}

	// 先规划每个点位，再把「同一资源路径」的点位归到一组：一次 Read 内同一
	// 资源只发一次请求，多个点位按各自 dataType 解释同一份字段值。
	plans := make(map[string]pointPlan, len(refs))
	samples := make(map[string]driver.RawSample, len(refs))
	groups := make(map[string][]string, 4)
	order := make([]string, 0, 4)

	for _, ref := range refs {
		plan, ok := c.plans[ref.ID]
		if !ok {
			p, err := planPoint(ref)
			if err != nil {
				samples[ref.ID] = errSample(ref.ID, driver.E(driver.ErrAddress, "read", c.devID,
					fmt.Sprintf("point %q: %s", ref.ID, err), false, err))
				continue
			}
			plan = p
		}
		plans[ref.ID] = plan
		if _, seen := groups[plan.res.Path]; !seen {
			order = append(order, plan.res.Path)
		}
		groups[plan.res.Path] = append(groups[plan.res.Path], ref.ID)
	}

	var linkErr error
	for _, path := range order {
		res := resourcesByPath[path]
		obj, err := c.fetchState(ctx, res)
		if err != nil {
			if driver.IsLinkFailure(err) {
				// 链路级失败：整轮判失败（与 mtconnect 单次抓取失败同语义），
				// 让调度器进入故障/退避，而不是把半轮结果当成功。
				linkErr = err
				break
			}
			for _, id := range groups[path] {
				samples[id] = errSample(id, err)
			}
			continue
		}
		for _, id := range groups[path] {
			plan := plans[id]
			raw, found := obj[plan.res.Field]
			if !found {
				samples[id] = errSample(id, driver.E(driver.ErrAddress, "read", c.devID,
					fmt.Sprintf("point %q: resource %q carries no field %q (present: %s)",
						id, res.Path, plan.res.Field, keyList(obj)),
					false, nil))
				continue
			}
			val, err := coerce(raw, plan.ref.DataType)
			if err != nil {
				samples[id] = errSample(id, driver.E(driver.ErrAddress, "read", c.devID,
					fmt.Sprintf("point %q: resource %q field %q cannot be read as %s: %s",
						id, res.Path, plan.res.Field, plan.ref.DataType, err),
					false, err))
				continue
			}
			samples[id] = driver.RawSample{PointID: id, Value: val, Quality: model.QualityGood}
		}
	}

	if linkErr != nil {
		return allFailed(refs, linkErr), linkErr
	}

	out := make([]driver.RawSample, 0, len(refs))
	good := 0
	var firstErr error
	for _, ref := range refs {
		s, ok := samples[ref.ID]
		if !ok {
			s = driver.RawSample{PointID: ref.ID, Quality: model.QualityBad,
				Err: driver.E(driver.ErrInternal, "read", c.devID,
					fmt.Sprintf("point %q: no sample produced", ref.ID), false, nil)}
		}
		if s.Quality == model.QualityGood {
			good++
		}
		if s.Err != nil && firstErr == nil {
			firstErr = s.Err
		}
		out = append(out, s)
	}
	return out, driver.PartialReadError(good, firstErr)
}

// Write 显式不支持：RWS 的写语义尚无真机核对（见包注释第 1 条）。
func (c *conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	results := make([]driver.WriteResult, 0, len(reqs))
	var firstErr error
	for _, req := range reqs {
		e := driver.E(driver.ErrUnsupported, "write", c.devID,
			fmt.Sprintf("point %q: abb-rws is a read-only status driver "+
				"(RWS write semantics are not verified against a real controller)", req.PointID), false, nil)
		results = append(results, driver.WriteResult{
			PointID: req.PointID, Quality: model.QualityBad, Err: e,
		})
		if firstErr == nil {
			firstErr = e
		}
	}
	return results, firstErr
}

// ---------------------------------------------------------------------------
// 辅助
// ---------------------------------------------------------------------------

func flattenRefs(spans []driver.ReadSpan) []driver.PointRef {
	n := 0
	for _, s := range spans {
		n += len(s.Points)
	}
	out := make([]driver.PointRef, 0, n)
	seen := make(map[string]bool, n)
	for _, s := range spans {
		for _, r := range s.Points {
			if seen[r.ID] {
				continue
			}
			seen[r.ID] = true
			out = append(out, r)
		}
	}
	return out
}

func allFailed(refs []driver.PointRef, err error) []driver.RawSample {
	out := make([]driver.RawSample, 0, len(refs))
	for _, r := range refs {
		out = append(out, errSample(r.ID, err))
	}
	return out
}

func errSample(id string, err error) driver.RawSample {
	return driver.RawSample{PointID: id, Quality: qualityFor(driver.KindOf(err)), Err: err}
}

func qualityFor(kind driver.ErrorKind) model.Quality {
	switch kind {
	case driver.ErrTimeout:
		return model.QualityTimeout
	case driver.ErrDisconnected:
		return model.QualityCommError
	case driver.ErrAddress:
		return model.QualityAddressError
	default:
		return model.QualityBad
	}
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
