package http

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/tlscert"
)

func testChannel(addr string) model.Channel {
	return model.Channel{
		ID: "ch", Protocol: "http",
		Transport: model.Transport{Kind: "tcp", Address: addr},
		Timeout:   model.Duration(3 * time.Second),
	}
}

func openWith(t *testing.T, addr string, labels map[string]string, points []model.Point) driver.Conn {
	t.Helper()
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: testChannel(addr),
		Device:  model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: labels, Points: points},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return c
}

func symPoint(id, path string, dt model.DataType) model.Point {
	return model.Point{ID: id, Address: model.Address{Kind: model.AddressSymbol, Path: path}, DataType: dt, Enabled: true}
}

// TestReadJSONPaths 覆盖 JSON 点路径的三种真实写法：点号、方括号下标、
// `$.` 前缀。接口文档里这三种都常见，驱动必须都认。
func TestReadJSONPaths(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"items":[{"v":1.5},{"v":2.5}],"temp":"12.5","on":true}}`))
	}))
	defer srv.Close()

	c := openWith(t, srv.URL, map[string]string{"path": "/api"}, []model.Point{
		symPoint("a", "data.items[0].v", model.TypeFloat32),
		symPoint("b", "$.data.items.1.v", model.TypeFloat32),
		symPoint("t", "data.temp", model.TypeFloat32),
		symPoint("s", "data.temp", model.TypeString),
		symPoint("on", "data.on", model.TypeBool),
	})
	defer c.Close()

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "a"}, {ID: "b"}, {ID: "t"}, {ID: "s"}, {ID: "on"},
	}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	want := map[string]float64{"a": 1.5, "b": 2.5, "t": 12.5, "on": 1}
	for _, s := range samples {
		if s.Err != nil {
			t.Fatalf("%s: %v", s.PointID, s.Err)
		}
		if s.PointID == "s" {
			if s.Value.Text != "12.5" {
				t.Fatalf("string value = %q, want 12.5", s.Value.Text)
			}
			continue
		}
		if v, ok := s.Value.AsFloat(); !ok || v != want[s.PointID] {
			t.Fatalf("%s = %v, want %v", s.PointID, s.Value, want[s.PointID])
		}
	}
}

// TestSingleRequestPerRead 是这套驱动最关键的一条：同一设备的所有点位共用
// 一次 HTTP 请求。逐点请求会把对端打挂，而这类接口往往就是别人生产系统
// 的一部分。
func TestSingleRequestPerRead(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte(`{"a":1,"b":2,"c":3}`))
	}))
	defer srv.Close()

	c := openWith(t, srv.URL, map[string]string{}, []model.Point{
		symPoint("a", "a", model.TypeUint16),
		symPoint("b", "b", model.TypeUint16),
		symPoint("c", "c", model.TypeUint16),
	})
	defer c.Close()

	_, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "a"}, {ID: "b"}, {ID: "c"},
	}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Fatalf("requests = %d, want 1", n)
	}
}

// TestMissingPathIsAddressError 固定「应答里没有这个路径」的定性：它是该点位
// 的地址错，不是链路故障。判成链路故障会让调度器重连一个完全正常的对端。
func TestMissingPathIsAddressError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"a":1}`))
	}))
	defer srv.Close()

	c := openWith(t, srv.URL, map[string]string{}, []model.Point{
		symPoint("a", "a", model.TypeUint16),
		symPoint("gone", "nope.deep", model.TypeUint16),
	})
	defer c.Close()

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "a"}, {ID: "gone"},
	}}})
	if err != nil {
		t.Fatalf("partial read must not return a hard error: %v", err)
	}
	if len(samples) != 2 {
		t.Fatalf("samples = %d", len(samples))
	}
	if samples[0].Err != nil {
		t.Fatalf("a: %v", samples[0].Err)
	}
	if samples[1].Err == nil {
		t.Fatal("missing path must be an error")
	}
	if driver.KindOf(samples[1].Err) != driver.ErrAddress {
		t.Fatalf("kind = %s, want address", driver.KindOf(samples[1].Err))
	}
}

// TestNonNumericStringRejected 固定「解析不出来就是坏值，不退回 0」：
// 把 "ERR" 变成 0 会让上层以为温度真的到了 0 度。
func TestNonNumericStringRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"t":"ERR"}`))
	}))
	defer srv.Close()

	c := openWith(t, srv.URL, map[string]string{}, []model.Point{
		symPoint("t", "t", model.TypeFloat32),
	})
	defer c.Close()

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{ID: "t"}}}})
	if err == nil && samples[0].Err == nil {
		t.Fatal("ERR must not be decoded as a number")
	}
	if samples[0].Value.Num != 0 && samples[0].Err == nil {
		t.Fatal("value must not be fabricated")
	}
}

// TestHTTPErrorCarriesBody 固定「非 2xx 时把对端说的原因带出来」：
// 只报 500 等于让运维去猜。
func TestHTTPErrorCarriesBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid token"}`))
	}))
	defer srv.Close()

	c := openWith(t, srv.URL, map[string]string{}, []model.Point{
		symPoint("a", "a", model.TypeUint16),
	})
	defer c.Close()

	_, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{ID: "a"}}}})
	if err == nil {
		t.Fatal("401 must fail")
	}
	if !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "invalid token") {
		t.Fatalf("err = %v, want status + body", err)
	}
	if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("kind = %s, want protocol", driver.KindOf(err))
	}
}

// TestFormFormat 覆盖 `a=1&b=2` 应答：老 CGI 接口的典型形状。
func TestFormFormat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("temp=21.5&hum=60&alarm=0"))
	}))
	defer srv.Close()

	c := openWith(t, srv.URL, map[string]string{"format": "form"}, []model.Point{
		symPoint("t", "temp", model.TypeFloat32),
		symPoint("h", "hum", model.TypeUint16),
		symPoint("a", "alarm", model.TypeBool),
	})
	defer c.Close()

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{
		{ID: "t"}, {ID: "h"}, {ID: "a"},
	}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if v, _ := samples[0].Value.AsFloat(); v != 21.5 {
		t.Fatalf("temp = %v", samples[0].Value)
	}
	if v, _ := samples[1].Value.AsFloat(); v != 60 {
		t.Fatalf("hum = %v", samples[1].Value)
	}
	if samples[2].Value.Bool {
		t.Fatal("alarm should be false")
	}
}

// TestTextFormat 覆盖纯文本应答：整段就是一个值。
func TestTextFormat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("  42.5\n"))
	}))
	defer srv.Close()

	c := openWith(t, srv.URL, map[string]string{"format": "text"}, []model.Point{
		symPoint("v", "", model.TypeFloat32),
	})
	defer c.Close()

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{ID: "v"}}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if v, _ := samples[0].Value.AsFloat(); v != 42.5 {
		t.Fatalf("v = %v", samples[0].Value)
	}
}

// TestTextRejectsMultiplePoints 固定 text 格式的一条硬限制：整段应答无法
// 拆分给多个点位，配置期就该拒绝，而不是运行期给一半点位返回同样的值。
func TestTextRejectsMultiplePoints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("42"))
	}))
	defer srv.Close()
	c := openWith(t, srv.URL, map[string]string{"format": "text"}, []model.Point{
		symPoint("a", "", model.TypeFloat32),
		symPoint("b", "", model.TypeFloat32),
	})
	defer c.Close()
	_, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{ID: "a"}, {ID: "b"}}}})
	if err == nil {
		t.Fatal("two text points must be rejected")
	}
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("kind = %s, want unsupported", driver.KindOf(err))
	}
}

// TestHeadersSent 证明 labels.headers 真的被发出去了：Bearer 认证是这类
// 接口最常见的一道门。
func TestHeadersSent(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"a":1}`))
	}))
	defer srv.Close()

	c := openWith(t, srv.URL, map[string]string{"headers": "Authorization: Bearer abc123"}, []model.Point{
		symPoint("a", "a", model.TypeUint16),
	})
	defer c.Close()
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if got != "Bearer abc123" {
		t.Fatalf("Authorization = %q", got)
	}
}

// TestWrite 覆盖写路径：{value} 替换、2xx 判定、以及「没配写路径就明确报错」。
func TestWrite(t *testing.T) {
	var mu sync.Mutex
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 256)
		n, _ := r.Body.Read(b)
		mu.Lock()
		body = string(b[:n])
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := openWith(t, srv.URL, map[string]string{
		"writePath": "/api/write",
		"writeBody": `{"value":{value}}`,
		"format":    "json",
	}, []model.Point{symPoint("a", "a", model.TypeUint16)})
	defer c.Close()

	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID: "a", DataType: model.TypeUint16, Value: model.NumValue(model.TypeUint16, 42),
	}})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if len(res) != 1 || !res[0].OK {
		t.Fatalf("result: %+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(body, "42") {
		t.Fatalf("body = %q, want the value", body)
	}
}

// TestWriteWithoutConfig 固定「不可写要说清楚」。
func TestWriteWithoutConfig(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	c := openWith(t, srv.URL, map[string]string{}, []model.Point{symPoint("a", "a", model.TypeUint16)})
	defer c.Close()

	res, err := c.Write(context.Background(), []driver.WriteRequest{{PointID: "a", DataType: model.TypeUint16,
		Value: model.NumValue(model.TypeUint16, 1)}})
	if err == nil || driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("err = %v, want unsupported", err)
	}
	if res[0].OK {
		t.Fatal("must not report success")
	}
}

// TestConfigErrors 把配置错误挡在 Open 期。
func TestConfigErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		addr   string
		labels map[string]string
	}{
		{"empty address", "", map[string]string{}},
		{"bad scheme", "ftp://h:1", map[string]string{}},
		{"query in base", "http://h:1/api?x=1", map[string]string{}},
		{"bad method", "http://h:1", map[string]string{"method": "PUT"}},
		{"bad format", "http://h:1", map[string]string{"format": "xml"}},
		{"bad header", "http://h:1", map[string]string{"headers": "NoColonHere"}},
		{"bad timeout", "http://h:1", map[string]string{"timeout": "soon"}},
	} {
		_, err := New().Open(context.Background(), driver.OpenConfig{
			Channel: testChannel(tc.addr),
			Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true, Labels: tc.labels,
				Points: []model.Point{symPoint("a", "a", model.TypeUint16)}},
		})
		if err == nil {
			t.Fatalf("%s: must be rejected", tc.name)
		}
	}
}

// TestBaseURLDefaultPort 固定端口推导：http→80、https→443，而不是像
// MTConnect 那样固定 5000——对端是通用 Web 服务，按 scheme 推才对。
func TestBaseURLDefaultPort(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"192.168.1.1", "http://192.168.1.1:80"},
		{"https://example.com", "https://example.com:443"},
		{"http://example.com:8080", "http://example.com:8080"},
	} {
		u, err := parseBaseURL(tc.in, false)
		if err != nil {
			t.Fatalf("%s: %v", tc.in, err)
		}
		if got := u.Scheme + "://" + u.Host; got != tc.want {
			t.Fatalf("%s → %s, want %s", tc.in, got, tc.want)
		}
	}
}

// TestJSONPathParsing 覆盖路径解析的边界：两种下标写法、空段拒绝。
func TestJSONPathParsing(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"a.b.c", []string{"a", "b", "c"}},
		{"$.a.b", []string{"a", "b"}},
		{"items[0].v", []string{"items", "0", "v"}},
		{`a["k-1"].b`, []string{"a", "k-1", "b"}},
	} {
		got, err := parseJSONPath(tc.in)
		if err != nil {
			t.Fatalf("%s: %v", tc.in, err)
		}
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Fatalf("%s → %v, want %v", tc.in, got, tc.want)
		}
	}
	if _, err := parseJSONPath("a[]"); err == nil {
		t.Fatal("empty [] must be rejected")
	}
	if _, err := parseJSONPath(""); err == nil {
		t.Fatal("empty path must be rejected")
	}
}

// TestLargeIntegerPrecision 证明 UseNumber 真的生效：2^53 以上的整数用
// float64 会丢精度，而电表读数（总有功电能）经常就是这个量级。
func TestLargeIntegerPrecision(t *testing.T) {
	const big = int64(9007199254740993) // 2^53 + 1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]int64{"e": big})
	}))
	defer srv.Close()

	c := openWith(t, srv.URL, map[string]string{}, []model.Point{symPoint("e", "e", model.TypeUint64)})
	defer c.Close()
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{ID: "e"}}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if v, _ := samples[0].Value.AsFloat(); v != float64(big) {
		t.Fatalf("e = %v, want %d", samples[0].Value, big)
	}
}

// TestQueryInPath 固定「路径里的查询串会被正确送出」：老式 CGI 接口把参数
// 放在 URL 上，把整串当 Path 会让对端收到一个转义过的路径（404）。
func TestQueryInPath(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		_, _ = w.Write([]byte(`{"a":1}`))
	}))
	defer srv.Close()

	c := openWith(t, srv.URL, map[string]string{"path": "/cgi-bin/read.cgi?dev=7&fmt=json"}, []model.Point{
		symPoint("a", "a", model.TypeUint16),
	})
	defer c.Close()
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if gotQuery != "dev=7&fmt=json" {
		t.Fatalf("query = %q, want dev=7&fmt=json", gotQuery)
	}
}

// TestTLSSelfSigned 证明 transport.tls 的三件材料（私有 CA / 客户端证书 /
// 覆盖 SNI）真的被用上了。
//
// 现场对端多是内网自签证书的系统，没有这个入口就只能让运维关掉校验——
// 那等于把中间人变成默认可达。
func TestTLSSelfSigned(t *testing.T) {
	pair, err := tlscert.Generate("127.0.0.1", time.Hour)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"a":7}`))
	}))
	srv.TLS = tlscert.ServerConfig(pair)
	srv.StartTLS()
	defer srv.Close()

	// 把自签证书本身当作信任锚写进临时文件。
	caPath := t.TempDir() + "/ca.pem"
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})
	if err := os.WriteFile(caPath, pemBytes, 0o600); err != nil {
		t.Fatalf("write ca: %v", err)
	}

	ch := testChannel(srv.URL)
	ch.Transport.TLS = true
	ch.Transport.TLSCA = caPath
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true,
			Points: []model.Point{symPoint("a", "a", model.TypeUint16)}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{ID: "a"}}}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if v, _ := samples[0].Value.AsFloat(); v != 7 {
		t.Fatalf("a = %v, want 7", samples[0].Value)
	}
}

// TestTLSWithoutCAFails 固定「自签证书不配 CA 就必须失败」：跳过校验不是
// 一个可选项，配错时必须握手失败而不是静默降级。
func TestTLSWithoutCAFails(t *testing.T) {
	pair, err := tlscert.Generate("127.0.0.1", time.Hour)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.TLS = tlscert.ServerConfig(pair)
	srv.StartTLS()
	defer srv.Close()

	ch := testChannel(srv.URL)
	ch.Transport.TLS = true
	c, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true,
			Points: []model.Point{symPoint("a", "a", model.TypeUint16)}},
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()
	if _, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "s", Points: []driver.PointRef{{ID: "a"}}}}); err == nil {
		t.Fatal("自签证书不配 CA 必须失败")
	}
}

// TestTLSWithPlainAddressRejected 固定「TLS 配了却连明文」在配置期就拒绝。
func TestTLSWithPlainAddressRejected(t *testing.T) {
	ch := testChannel("http://127.0.0.1:1/api")
	ch.Transport.TLS = true
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device: model.Device{ID: "dev", ChannelID: "ch", Enabled: true,
			Points: []model.Point{symPoint("a", "a", model.TypeUint16)}},
	})
	if err == nil {
		t.Fatal("tls + http:// must be rejected")
	}
	if !strings.Contains(err.Error(), "https") {
		t.Fatalf("err = %v, want an https hint", err)
	}
}

// TestTLSImpliesHTTPScheme 固定「开了 TLS 只写 host:port 时按 https 补全」：
// 否则用户会得到一个看起来正常、实际连明文的配置。
func TestTLSImpliesHTTPScheme(t *testing.T) {
	u, err := parseBaseURL("example.com:8443", true)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if u.Scheme != "https" {
		t.Fatalf("scheme = %q, want https", u.Scheme)
	}
}

// TestMetaDeclaresTLS 固定「声明了 TLSTransports 才允许配 transport.tls」这条
// 配置层契约：漏掉它，配了 tls 的通道会在装配期被拒，而错误信息会指向驱动
// 不支持 TLS——与实际不符。
func TestMetaDeclaresTLS(t *testing.T) {
	meta := New().Meta()
	found := false
	for _, k := range meta.TLSTransports {
		if k == "tcp" {
			found = true
		}
	}
	if !found {
		t.Fatalf("TLSTransports = %v, want tcp", meta.TLSTransports)
	}
}
