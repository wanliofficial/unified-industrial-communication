// Package http 实现通用 HTTP 轮询驱动：请求一个 URL，按 JSON 路径 / 表单
// 键名 / 纯文本从应答里取出点位值。
//
// # 为什么需要它
//
// 现场大量「设备」其实是别人的系统：能源管理平台的 REST 接口、老 SCADA
// 的 `/cgi-bin/read.cgi?a=1`、自研网关的 `/api/status`。它们没有工业协议，
// 但确实是数据源。这类接口的共同形状是「发一个 GET，回一段 JSON 或
// key=value 文本」——本驱动就是把这个形状配置化。
//
// # 边界（比多支持一点更重要）
//
//   - **不做 POST 之外的方法**，不做重定向之外的认证协商（Basic/Bearer 走
//     请求头配置）。OAuth 刷新令牌那类流程属于「另一个系统」，不是驱动该干的事。
//   - **不猜数值类型**：JSON 里是字符串 `"12.5"` 而点位配 uint16 时按数值
//     解析；解析不出来就是该点位的坏值，不会退回 0。把 `"ERR"` 变成 0 会让
//     上层以为温度真的到了 0 度。
//   - **一个设备一次读只发一次请求**：同一 URL 上的所有点位共用一次应答。
//     逐点请求会把对端打挂——这正是现场「接了自己的系统，对方平台报警」的
//     常见原因。
package http

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/tlscert"
)

// DefaultTimeout 是单次 HTTP 请求的默认超时。
const DefaultTimeout = 5 * time.Second

// maxBody 是应答体上限。现场设备的 JSON 不会超过几百 KB；给 8MB 是为了
// 让「对方返回了一个 HTML 错误页」这种事能读到足够的内容做诊断，同时避免
// 被一个畸形端点拖爆内存。
const maxBody = 8 << 20

// Driver 是 HTTP 轮询驱动。
type Driver struct {
	// newClient 允许测试注入 Transport（自签证书、固定响应）。
	newClient func(st settings) *http.Client
}

// New 返回使用真实网络的驱动。
func New() *Driver {
	return &Driver{newClient: defaultClient}
}

// NewWithClient 返回注入 HTTP 客户端的驱动（测试用）。
func NewWithClient(c *http.Client) *Driver {
	return &Driver{newClient: func(settings) *http.Client { return c }}
}

func defaultClient(st settings) *http.Client {
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   st.timeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          4,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   st.timeout,
		ExpectContinueTimeout: 1 * time.Second,
		// 只在通道显式开启 transport.tls 时替换 TLS 配置（私有 CA / 双向证书 /
		// 覆盖 SNI）。为 nil 时走系统根证书，这是 `https://` 地址的默认行为，
		// 不需要额外配置。
		TLSClientConfig: st.tls,
	}
	return &http.Client{Transport: tr, Timeout: st.timeout}
}

// Meta 声明能力。
func (d *Driver) Meta() driver.Meta {
	return driver.Meta{
		ID:         "http",
		Name:       "HTTP 轮询（JSON / 表单 / 文本）",
		Version:    "0.1.0",
		SDKVersion: driver.SDKVersion,
		Roles:      []driver.Role{driver.RoleMaster},
		Transports: []string{"tcp"},
		// HTTP 的 TLS 由 URL 的 scheme 决定，但「信任哪张证书」只能由通道配置
		// 给出：现场对端多是自签证书的内网系统。声明 TLSTransports 之后，
		// transport.tls=true 才会被配置层接受，并在这里转成 tls.Config。
		TLSTransports: []string{"tcp"},
		AddressKinds:  []model.AddressKind{model.AddressSymbol},
		Capabilities: driver.Capabilities{
			Read:        driver.CapSupported,
			Write:       driver.CapSupported,
			Subscribe:   driver.CapUnsupported,
			Browse:      driver.CapUnsupported,
			Discovery:   driver.CapUnsupported,
			MultiRead:   driver.CapSupported,
			BitAccess:   driver.CapUnsupported,
			StructTypes: driver.CapUnsupported,
		},
		ConfigFields: []driver.ConfigField{
			{Name: "transport.address", Label: "基地址", Type: "string", Required: true, Scope: "channel",
				Placeholder: "http://192.168.1.20:8080",
				Help:        "对端系统的基地址；可写 host:port 或 http(s)://host:port，地址里可带子路径"},
			{Name: "labels.path", Label: "请求路径", Type: "string", Scope: "device",
				Placeholder: "/api/v1/status",
				Help:        "相对基地址的路径；留空表示直接请求基地址。需要不同 URL 的点位请拆成多个设备（同通道即可）"},
			{Name: "labels.method", Label: "请求方法", Type: "enum", Default: "GET", Scope: "device",
				Enum: []string{"GET", "POST"}},
			{Name: "labels.format", Label: "应答格式", Type: "enum", Default: "json", Scope: "device",
				Enum: []string{"json", "form", "text"},
				Help: "json=按点路径取值；form=application/x-www-form-urlencoded 按 key 取值；text=整段应答即一个值"},
			{Name: "labels.body", Label: "请求体", Type: "string", Scope: "device",
				Help: "POST 时发送的正文；format=form 时按 a=1&b=2 书写，format=json 时写 JSON 文本"},
			{Name: "labels.headers", Label: "请求头", Type: "string", Scope: "device",
				Placeholder: "Authorization: Bearer xxx\nAccept: application/json",
				Help:        "每行一个 `名字: 值`；用于 Bearer/Basic 认证与自定义头"},
			{Name: "labels.writePath", Label: "写请求路径", Type: "string", Scope: "device",
				Help: "写操作的路径模板，可含 {value}；留空则本设备不可写"},
			{Name: "labels.writeMethod", Label: "写请求方法", Type: "enum", Default: "POST", Scope: "device",
				Enum: []string{"GET", "POST"}},
			{Name: "labels.writeBody", Label: "写请求体", Type: "string", Scope: "device",
				Placeholder: "value={value}",
				Help:        "写操作正文模板；{value} 会被替换成写入值，{point} 替换成点位地址"},
			{Name: "labels.timeout", Label: "请求超时", Type: "string", Scope: "device",
				Help: "如 3s；留空用通道超时（再不行 5s）"},
		},
		PointFields: []driver.ConfigField{
			{Name: "address.symbol", Label: "取值路径", Type: "string", Required: true, Scope: "point",
				Placeholder: "data.items.0.value",
				Help:        "format=json 时是点路径（可带 $ 前缀与数组下标）；format=form 时是键名；format=text 时留空表示整段"},
		},
		Description: "轮询 HTTP 接口取数：JSON 按点路径、表单按 key、纯文本整段。适合对接自研网关、能源平台、" +
			"设备自带的 Web 接口；需要 OAuth 刷新令牌等流程的接口请走 ext 通道。",
	}
}

// settings 是解析后的设备级配置。
type settings struct {
	path      string
	method    string
	format    string
	body      string
	headers   map[string]string
	writePath string
	writeMeth string
	writeBody string
	timeout   time.Duration
	writeOK   bool
	base      *url.URL
	tls       *tls.Config
}

func parseSettings(cfg driver.OpenConfig) (settings, error) {
	st := settings{
		method:    "GET",
		format:    "json",
		writeMeth: "POST",
		timeout:   DefaultTimeout,
	}
	base, err := parseBaseURL(cfg.Channel.Transport.Address, cfg.Channel.Transport.TLS)
	if err != nil {
		return st, err
	}
	st.base = base
	if cfg.Channel.Transport.TLS {
		if base.Scheme != "https" {
			// TLS 是硬开关：配了却连明文，等于让人以为链路已加密。
			return st, fmt.Errorf("transport.tls=true 但地址是 %s://（TLS 只能配 https 地址）", base.Scheme)
		}
		tc, err := tlscert.ClientConfig(tlscert.ClientOptions{
			CAFile:     cfg.Channel.Transport.TLSCA,
			CertFile:   cfg.Channel.Transport.TLSCert,
			KeyFile:    cfg.Channel.Transport.TLSKey,
			ServerName: cfg.Channel.Transport.TLSServerName,
		})
		if err != nil {
			return st, err
		}
		st.tls = tc
	}

	labels := cfg.Device.Labels
	st.path = strings.TrimSpace(labels["path"])
	if st.path != "" && !strings.HasPrefix(st.path, "/") {
		st.path = "/" + st.path
	}
	if v := strings.ToUpper(strings.TrimSpace(labels["method"])); v != "" {
		if v != "GET" && v != "POST" {
			return st, fmt.Errorf("labels.method 只能是 GET 或 POST，得到 %q", v)
		}
		st.method = v
	}
	switch f := strings.ToLower(strings.TrimSpace(labels["format"])); f {
	case "", "json":
		st.format = "json"
	case "form", "urlencoded":
		st.format = "form"
	case "text", "raw":
		st.format = "text"
	default:
		return st, fmt.Errorf("labels.format 只能是 json / form / text，得到 %q", f)
	}
	st.body = labels["body"]
	if raw := strings.TrimSpace(labels["headers"]); raw != "" {
		hs, err := parseHeaders(raw)
		if err != nil {
			return st, err
		}
		st.headers = hs
	}
	if v := strings.TrimSpace(labels["timeout"]); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return st, fmt.Errorf("labels.timeout %q: %w", v, err)
		}
		if d <= 0 {
			return st, fmt.Errorf("labels.timeout 必须为正")
		}
		st.timeout = d
	} else if to := cfg.Channel.EffectiveTimeout(); to > 0 {
		st.timeout = to
	}
	if v := strings.TrimSpace(labels["writePath"]); v != "" {
		st.writePath = v
		st.writeOK = true
	}
	if v := strings.ToUpper(strings.TrimSpace(labels["writeMethod"])); v != "" {
		if v != "GET" && v != "POST" {
			return st, fmt.Errorf("labels.writeMethod 只能是 GET 或 POST，得到 %q", v)
		}
		st.writeMeth = v
	}
	st.writeBody = labels["writeBody"]
	return st, nil
}

// parseBaseURL 规范化基地址：允许 `host:port`、`http://…`、`https://…`。
//
// 省略端口时按 scheme 取默认端口（80/443），而不是像 MTConnect 那样固定
// 5000——对端是通用 Web 服务，按 scheme 推端口才是它自己的语义。
func parseBaseURL(raw string, tlsOn bool) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("transport.address 必填（对端系统基地址）")
	}
	if !strings.Contains(raw, "://") {
		// 开了 TLS 却只写 host:port 时按 https 补全：否则用户会得到一个
		// 「tls 配了但连的是明文」的配置，而它看起来完全正常。
		if tlsOn {
			raw = "https://" + raw
		} else {
			raw = "http://" + raw
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("解析地址 %q: %w", raw, err)
	}
	switch u.Scheme {
	case "http", "https":
	default:
		return nil, fmt.Errorf("不支持的 scheme %q（只支持 http/https）", u.Scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("地址 %q 缺少主机名", raw)
	}
	if u.User != nil {
		// URL 里的凭据会进日志与错误文案；认证请用 labels.headers。
		return nil, errors.New("地址里不要写用户名密码，认证请配 labels.headers")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("基地址不能带查询串或片段（查询串请写进 labels.path）")
	}
	if _, _, err := net.SplitHostPort(u.Host); err != nil {
		host := u.Hostname()
		port := "80"
		if u.Scheme == "https" {
			port = "443"
		}
		if strings.Contains(host, ":") {
			u.Host = "[" + host + "]:" + port
		} else {
			u.Host = host + ":" + port
		}
	}
	return u, nil
}

func parseHeaders(raw string) (map[string]string, error) {
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("请求头 %q 缺少冒号（应为 `名字: 值`）", line)
		}
		k = strings.TrimSpace(k)
		if k == "" {
			return nil, fmt.Errorf("请求头 %q 的名字为空", line)
		}
		out[k] = strings.TrimSpace(v)
	}
	return out, nil
}

// pointPlan 是一个点位的取值方式。
type pointPlan struct {
	id     string
	path   []string
	dt     model.DataType
	whole  bool // format=text 且路径为空：整段应答即值
	rawKey string
}

// conn 是一条 HTTP 轮询连接。
type conn struct {
	devID  string
	st     settings
	client *http.Client

	mu     sync.Mutex
	plans  []pointPlan
	byID   map[string]pointPlan
	closed bool
}

// Open 解析配置与点位表。不发请求：对端可能很慢，连通性交给 Probe。
func (d *Driver) Open(ctx context.Context, cfg driver.OpenConfig) (driver.Conn, error) {
	t := cfg.Channel.Transport
	if t.Kind != "tcp" {
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID,
			fmt.Sprintf("http requires tcp transport (HTTP), got %q", t.Kind), false, nil)
	}
	st, err := parseSettings(cfg)
	if err != nil {
		return nil, driver.E(driver.ErrUnsupported, "open", cfg.Device.ID, err.Error(), false, nil)
	}
	plans, err := buildPlans(cfg.Device, st)
	if err != nil {
		return nil, driver.E(driver.ErrAddress, "open", cfg.Device.ID, err.Error(), false, nil)
	}
	c := &conn{devID: cfg.Device.ID, st: st, plans: plans, byID: map[string]pointPlan{}}
	for _, p := range plans {
		c.byID[p.id] = p
	}
	if d.newClient != nil {
		c.client = d.newClient(st)
	} else {
		c.client = defaultClient(st)
	}
	return c, nil
}

func buildPlans(dev model.Device, st settings) ([]pointPlan, error) {
	out := make([]pointPlan, 0, len(dev.Points))
	for _, p := range dev.Points {
		if !p.Enabled {
			continue
		}
		if p.Address.Kind != model.AddressSymbol {
			return nil, fmt.Errorf("point %q: http 需要符号地址（取值路径），得到 %s", p.ID, p.Address.Kind)
		}
		// 符号地址的 Path 就是取值路径：format=json 时是 JSON 点路径，
		// form 时是键名，text 时留空。URL 在设备级，因此 Path 不表达「读哪个
		// 地址」而表达「从应答里取哪一段」——与 MQTT 南向用 Path 表示主题、
		// Selector 表示字段的约定不同，是因为这里的主题只有一个。
		sym := strings.TrimSpace(p.Address.Path)
		plan := pointPlan{id: p.ID, dt: p.DataType, rawKey: sym}
		switch st.format {
		case "text":
			if sym != "" {
				return nil, fmt.Errorf("point %q: format=text 时地址必须留空（整段应答即值），得到 %q", p.ID, sym)
			}
			plan.whole = true
		case "form":
			if sym == "" {
				return nil, fmt.Errorf("point %q: format=form 时地址是键名，不能为空", p.ID)
			}
		case "json":
			path, err := parseJSONPath(sym)
			if err != nil {
				return nil, fmt.Errorf("point %q: %w", p.ID, err)
			}
			plan.path = path
		}
		out = append(out, plan)
	}
	if len(out) == 0 {
		return nil, errors.New("device has no enabled points")
	}
	return out, nil
}

// parseJSONPath 把 `$.data.items.0.value` / `data.items[0].value` 拆成段。
//
// 同时支持点号与方括号两种下标写法，因为两种在真实接口文档里都很常见；
// 数字段一律当下标处理——JSON 的键名不允许以纯数字开头时用方括号写引号
// 形式 `["0"]`，这里也支持。
func parseJSONPath(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("取值路径不能为空")
	}
	s = strings.TrimPrefix(s, "$")
	s = strings.TrimPrefix(s, ".")
	var out []string
	for i := 0; i < len(s); {
		switch s[i] {
		case '.':
			i++
		case '[':
			end := strings.IndexByte(s[i:], ']')
			if end < 0 {
				return nil, fmt.Errorf("路径 %q 里的 [ 没有闭合", s)
			}
			seg := strings.TrimSpace(s[i+1 : i+end])
			seg = strings.Trim(seg, `"'`)
			if seg == "" {
				return nil, fmt.Errorf("路径 %q 里有空的 []", s)
			}
			out = append(out, seg)
			i += end + 1
		default:
			j := i
			for j < len(s) && s[j] != '.' && s[j] != '[' {
				j++
			}
			out = append(out, s[i:j])
			i = j
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("路径 %q 没有可用的段", s)
	}
	return out, nil
}

// Probe 请求一次并检查应答可解析。
func (c *conn) Probe(ctx context.Context) error {
	body, err := c.fetch(ctx)
	if err != nil {
		return err
	}
	switch c.st.format {
	case "json":
		var v any
		if err := json.Unmarshal(body, &v); err != nil {
			return driver.E(driver.ErrProtocol, "probe", c.devID,
				fmt.Sprintf("应答不是合法 JSON（%d 字节）", len(body)), false, err)
		}
	case "form":
		if _, err := url.ParseQuery(string(body)); err != nil {
			return driver.E(driver.ErrProtocol, "probe", c.devID, "应答不是合法表单编码", false, err)
		}
	}
	return nil
}

// Close 关闭连接。HTTP 无长连接状态，只需标记并关空闲连接。
func (c *conn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	if c.client != nil {
		c.client.CloseIdleConnections()
	}
	return nil
}

// fetch 发一次请求并返回应答体。
//
// 只读一次：Read 里的所有点位共用这份应答。逐点请求会把对端打挂，
// 而现场这类接口往往就是别人生产系统的一部分。
func (c *conn) fetch(ctx context.Context) ([]byte, error) {
	u := *c.st.base
	if c.st.path != "" {
		// 路径里允许带查询串（`/cgi-bin/read.cgi?dev=1`）：老式 CGI 接口把
		// 参数放在 URL 上，把整串当 Path 会让对端收到一个转义过的 404。
		p, q, _ := strings.Cut(c.st.path, "?")
		u.Path = strings.TrimSuffix(u.Path, "/") + p
		u.RawQuery = q
	} else {
		u.Path = strings.TrimSuffix(u.Path, "/")
	}
	var body io.Reader
	if c.st.body != "" && c.st.method == "POST" {
		body = strings.NewReader(c.st.body)
	}
	req, err := http.NewRequestWithContext(ctx, c.st.method, u.String(), body)
	if err != nil {
		return nil, driver.E(driver.ErrAddress, "request", c.devID, "构造请求失败", false, err)
	}
	for k, v := range c.st.headers {
		req.Header.Set(k, v)
	}
	if body != nil {
		if c.st.format == "json" {
			req.Header.Set("Content-Type", "application/json")
		} else if c.st.format == "form" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	resp, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, driver.E(driver.ErrTimeout, "request", c.devID,
				fmt.Sprintf("请求 %s 超时", u.String()), true, err)
		}
		return nil, driver.E(driver.ErrDisconnected, "request", c.devID,
			fmt.Sprintf("请求 %s 失败", u.String()), true, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, driver.E(driver.ErrDisconnected, "read", c.devID, "读取应答失败", true, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		// 状态码非 2xx 时把应答体前 200 字节带出来：对端常把原因写在正文里
		// （"invalid token"、"device offline"），只报 500 等于让运维去猜。
		return nil, driver.E(driver.ErrProtocol, "request", c.devID,
			fmt.Sprintf("HTTP %d: %s", resp.StatusCode, snippet(data)), false, nil)
	}
	return data, nil
}

func snippet(b []byte) string {
	const max = 200
	s := strings.TrimSpace(string(b))
	if len(s) > max {
		s = s[:max] + "…"
	}
	return s
}

// Read 一次请求覆盖本次全部点位。
func (c *conn) Read(ctx context.Context, spans []driver.ReadSpan) ([]driver.RawSample, error) {
	total := 0
	for _, s := range spans {
		total += len(s.Points)
	}
	if total == 0 {
		return nil, nil
	}
	body, err := c.fetch(ctx)
	if err != nil {
		out := make([]driver.RawSample, 0, total)
		for _, s := range spans {
			for _, ref := range s.Points {
				out = append(out, driver.RawSample{PointID: ref.ID, Quality: model.QualityBad, Err: err})
			}
		}
		return out, err
	}
	var values map[string]model.Value
	var decodeErr error
	switch c.st.format {
	case "json":
		values, decodeErr = decodeJSON(body, spans, c.byID, c.devID)
	case "form":
		values, decodeErr = decodeForm(body, spans, c.byID, c.devID)
	case "text":
		values, decodeErr = decodeText(body, spans, c.byID, c.devID)
	}
	if decodeErr != nil {
		out := make([]driver.RawSample, 0, total)
		for _, s := range spans {
			for _, ref := range s.Points {
				out = append(out, driver.RawSample{PointID: ref.ID, Quality: model.QualityBad, Err: decodeErr})
			}
		}
		return out, decodeErr
	}
	out := make([]driver.RawSample, 0, total)
	good := 0
	var firstErr error
	for _, s := range spans {
		for _, ref := range s.Points {
			v, ok := values[ref.ID]
			if !ok {
				// 报出路径而不是只报点位 ID：现场排查时「哪个点位」通常一眼
				// 就能看到，缺的是「它配的路径长什么样」。
				what := ref.ID
				if p, ok := c.byID[ref.ID]; ok && p.rawKey != "" {
					what = fmt.Sprintf("%s（路径 %q）", ref.ID, p.rawKey)
				}
				e := driver.E(driver.ErrAddress, "decode", c.devID,
					fmt.Sprintf("point %s: 应答里没有这个路径", what), false, nil)
				if firstErr == nil {
					firstErr = e
				}
				out = append(out, driver.RawSample{PointID: ref.ID, Quality: model.QualityBad, Err: e})
				continue
			}
			good++
			out = append(out, driver.RawSample{PointID: ref.ID, Value: v, Quality: model.QualityGood})
		}
	}
	return out, driver.PartialReadError(good, firstErr)
}

// decodeJSON 把 JSON 应答按每个点位的路径取值。
//
// 整段应答只 Unmarshal 一次：同一份 JSON 里常有几十个点位，逐点解析
// 会让一个采集周期里的 CPU 全花在重复解析上。
func decodeJSON(body []byte, spans []driver.ReadSpan, byID map[string]pointPlan, devID string) (map[string]model.Value, error) {
	var root any
	dec := json.NewDecoder(strings.NewReader(string(body)))
	// 用 UseNumber 保留原始数字文本：JSON 的 float64 在 2^53 以上会丢精度，
	// 而电表读数（总有功电能）经常就是这个量级。
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return nil, driver.E(driver.ErrProtocol, "decode", devID,
			fmt.Sprintf("应答不是合法 JSON（%d 字节）: %s", len(body), snippet(body)), false, err)
	}
	out := make(map[string]model.Value, len(byID))
	for _, span := range spans {
		for _, ref := range span.Points {
			p, ok := byID[ref.ID]
			if !ok {
				continue
			}
			node, ok := lookup(root, p.path)
			if !ok {
				continue
			}
			v, err := toValue(node, p.dt)
			if err != nil {
				continue
			}
			out[ref.ID] = v
		}
	}
	return out, nil
}

func lookup(root any, path []string) (any, bool) {
	cur := root
	for _, seg := range path {
		switch n := cur.(type) {
		case map[string]any:
			v, ok := n[seg]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(n) {
				return nil, false
			}
			cur = n[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

// toValue 把 JSON 节点转成点位值。
//
// 字符串按数值解析：大量设备的接口把数值写成 `"12.5"`（老系统常见），
// 解析不出来就是该点位坏值——绝不退回 0。
func toValue(node any, dt model.DataType) (model.Value, error) {
	switch dt {
	case model.TypeBool:
		switch v := node.(type) {
		case bool:
			return model.BoolValue(v), nil
		case json.Number:
			f, err := v.Float64()
			if err != nil {
				return model.Value{}, err
			}
			return model.BoolValue(f != 0), nil
		case string:
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "true", "on", "1", "yes":
				return model.BoolValue(true), nil
			case "false", "off", "0", "no", "":
				return model.BoolValue(false), nil
			}
			return model.Value{}, fmt.Errorf("bool 无法解析 %q", v)
		}
		return model.Value{}, fmt.Errorf("bool 无法从 %T 解析", node)
	case model.TypeString:
		switch v := node.(type) {
		case string:
			return model.TextValue(model.TypeString, v), nil
		case json.Number:
			return model.TextValue(model.TypeString, v.String()), nil
		case bool:
			return model.TextValue(model.TypeString, strconv.FormatBool(v)), nil
		}
		return model.Value{}, fmt.Errorf("string 无法从 %T 解析", node)
	}
	f, err := toFloat(node)
	if err != nil {
		return model.Value{}, err
	}
	return model.NumValue(dt, f), nil
}

func toFloat(node any) (float64, error) {
	switch v := node.(type) {
	case json.Number:
		return v.Float64()
	case float64:
		return v, nil
	case bool:
		if v {
			return 1, nil
		}
		return 0, nil
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return 0, errors.New("空字符串不是数值")
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, fmt.Errorf("%q 不是数值", s)
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, fmt.Errorf("%q 不是有限数值", s)
		}
		return f, nil
	}
	return 0, fmt.Errorf("无法从 %T 解析数值", node)
}

// decodeForm 解析 `a=1&b=2` 形式的应答。
func decodeForm(body []byte, spans []driver.ReadSpan, byID map[string]pointPlan, devID string) (map[string]model.Value, error) {
	vals, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, driver.E(driver.ErrProtocol, "decode", devID,
			fmt.Sprintf("应答不是合法表单编码: %s", snippet(body)), false, err)
	}
	out := make(map[string]model.Value, len(byID))
	for _, span := range spans {
		for _, ref := range span.Points {
			p, ok := byID[ref.ID]
			if !ok {
				continue
			}
			raw, ok := vals[p.rawKey]
			if !ok || len(raw) == 0 {
				continue
			}
			v, err := toValue(raw[0], p.dt)
			if err != nil {
				continue
			}
			out[ref.ID] = v
		}
	}
	return out, nil
}

// decodeText 把整段应答当作单值。多个点位时只有第一个能拿到值，
// 因为 text 格式下「哪一段属于谁」没有任何可靠依据——这一点在配置期
// 就限制成「一个设备一个点位」更诚实。
func decodeText(body []byte, spans []driver.ReadSpan, byID map[string]pointPlan, devID string) (map[string]model.Value, error) {
	out := make(map[string]model.Value, 1)
	text := strings.TrimSpace(string(body))
	for _, span := range spans {
		for _, ref := range span.Points {
			p, ok := byID[ref.ID]
			if !ok || !p.whole {
				continue
			}
			if len(out) > 0 {
				return nil, driver.E(driver.ErrUnsupported, "decode", devID,
					"format=text 时一个设备只能有一个点位（整段应答无法拆分给多个点位）", false, nil)
			}
			v, err := toValue(text, p.dt)
			if err != nil {
				return nil, driver.E(driver.ErrProtocol, "decode", devID,
					fmt.Sprintf("应答 %q 无法解析为 %s", snippet(body), p.dt), false, err)
			}
			out[ref.ID] = v
		}
	}
	return out, nil
}

// Write 通过配置的写接口下发一个值。
func (c *conn) Write(ctx context.Context, reqs []driver.WriteRequest) ([]driver.WriteResult, error) {
	if !c.st.writeOK {
		err := driver.E(driver.ErrUnsupported, "write", c.devID,
			"未配置 labels.writePath，本设备不可写", false, nil)
		out := make([]driver.WriteResult, 0, len(reqs))
		for _, r := range reqs {
			out = append(out, driver.WriteResult{PointID: r.PointID, Quality: model.QualityBad, Err: err})
		}
		return out, err
	}
	out := make([]driver.WriteResult, 0, len(reqs))
	var firstErr error
	for _, r := range reqs {
		res, err := c.writeOne(ctx, r)
		out = append(out, res)
		if err != nil {
			if driver.IsLinkFailure(err) {
				return out, err
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return out, firstErr
}

func (c *conn) writeOne(ctx context.Context, r driver.WriteRequest) (driver.WriteResult, error) {
	val := r.Value.String()
	path := strings.ReplaceAll(c.st.writePath, "{value}", url.QueryEscape(val))
	path = strings.ReplaceAll(path, "{point}", url.QueryEscape(r.PointID))
	if !strings.HasPrefix(path, "/") && !strings.Contains(path, "://") {
		path = "/" + path
	}
	u, err := url.Parse(path)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.devID, "写路径无法解析", false, err)
		return driver.WriteResult{PointID: r.PointID, Quality: model.QualityBad, Err: e}, e
	}
	if !u.IsAbs() {
		merged := *c.st.base
		merged.Path = strings.TrimSuffix(merged.Path, "/") + u.Path
		merged.RawQuery = u.RawQuery
		u = &merged
	}
	var body io.Reader
	contentType := ""
	if c.st.writeMeth == "POST" {
		bodyText := c.st.writeBody
		bodyText = strings.ReplaceAll(bodyText, "{value}", val)
		bodyText = strings.ReplaceAll(bodyText, "{point}", r.PointID)
		body = strings.NewReader(bodyText)
		switch c.st.format {
		case "json":
			contentType = "application/json"
		case "form":
			contentType = "application/x-www-form-urlencoded"
		}
	}
	req, err := http.NewRequestWithContext(ctx, c.st.writeMeth, u.String(), body)
	if err != nil {
		e := driver.E(driver.ErrAddress, "write", c.devID, "构造写请求失败", false, err)
		return driver.WriteResult{PointID: r.PointID, Quality: model.QualityBad, Err: e}, e
	}
	for k, v := range c.st.headers {
		req.Header.Set(k, v)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			e := driver.E(driver.ErrTimeout, "write", c.devID, "写请求超时", true, err)
			return driver.WriteResult{PointID: r.PointID, Quality: model.QualityBad, Err: e}, e
		}
		e := driver.E(driver.ErrDisconnected, "write", c.devID, "写请求失败", true, err)
		return driver.WriteResult{PointID: r.PointID, Quality: model.QualityBad, Err: e}, e
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		e := driver.E(driver.ErrProtocol, "write", c.devID,
			fmt.Sprintf("HTTP %d: %s", resp.StatusCode, snippet(data)), false, nil)
		return driver.WriteResult{PointID: r.PointID, Quality: model.QualityBad, Err: e}, e
	}
	return driver.WriteResult{PointID: r.PointID, OK: true, Quality: model.QualityGood}, nil
}
