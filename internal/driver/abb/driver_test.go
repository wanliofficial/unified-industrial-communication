package abb

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"uic/internal/driver"
	"uic/internal/model"
)

const (
	testRealm = "RWS"
	testNonce = "n0nce-abc"
	testUser  = "Default User"
	testPass  = "robotics"
)

// fakeReply 是假控制器对某资源的一次应答。
type fakeReply struct {
	status int
	body   []byte
}

// fakeController 是一个只实现 Digest + HAL JSON 的 RWS 假控制器。
//
// 它不枚举协议的全部细节，只把驱动会走到的几条路径做真：质询→应答、
// `_embedded._state[0]` 取字段、按路径返回状态。这样 driver 测试走的是
// 真实的 HTTP + 认证代码，而不是把 digest 也 mock 掉。
type fakeController struct {
	t       *testing.T
	realm   string
	nonce   string
	user    string
	pass    string
	mu      sync.Mutex
	replies map[string]fakeReply
	served  map[string]int
	server  *httptest.Server
}

func newFake(t *testing.T) *fakeController {
	t.Helper()
	f := &fakeController{
		t: t, realm: testRealm, nonce: testNonce, user: testUser, pass: testPass,
		replies: make(map[string]fakeReply),
		served:  make(map[string]int),
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

// set 让某资源返回一条 HAL 状态，字段值取自资源表。
func (f *fakeController) set(path string, value any) {
	res, ok := LookupResource(path)
	if !ok {
		f.t.Fatalf("set: unknown resource %q", path)
	}
	body, err := json.Marshal(map[string]any{
		"_embedded": map[string]any{"_state": []any{map[string]any{res.Field: value}}},
	})
	if err != nil {
		f.t.Fatalf("marshal: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies[normalizePath(path)] = fakeReply{status: 200, body: body}
}

// setRaw 让某资源返回任意状态码/原始响应体（用于畸形、缺字段、类型不符）。
func (f *fakeController) setRaw(path string, status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies[normalizePath(path)] = fakeReply{status: status, body: []byte(body)}
}

func (f *fakeController) hits(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.served[normalizePath(path)]
}

func (f *fakeController) challenge(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate",
		`Digest realm="`+f.realm+`", nonce="`+f.nonce+`", qop="auth", algorithm=MD5, opaque="op"`)
	w.WriteHeader(http.StatusUnauthorized)
}

func (f *fakeController) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("json") != "1" {
		f.t.Errorf("request %s is missing ?json=1", r.URL)
	}
	auth := r.Header.Get("Authorization")
	if auth == "" {
		f.challenge(w)
		return
	}
	p := parseAuthParams(auth)
	want := computeResponse(f.user, f.realm, f.pass, r.Method,
		p["uri"], f.nonce, p["nc"], p["cnonce"], p["qop"])
	if p["username"] != f.user || p["nonce"] != f.nonce || p["response"] != want {
		f.challenge(w)
		return
	}
	path := normalizePath(r.URL.Path)
	f.mu.Lock()
	reply, ok := f.replies[path]
	if ok && reply.status == 200 {
		f.served[path]++
	}
	f.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if reply.status != 0 {
		w.WriteHeader(reply.status)
	}
	_, _ = w.Write(reply.body)
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func deviceWithPoints(points ...model.Point) model.Device {
	return model.Device{
		ID: "dev", ChannelID: "ch", Enabled: true,
		Timeout: model.Duration(3 * time.Second),
		Points:  points,
	}
}

func withCreds(d model.Device) model.Device {
	d.Labels = map[string]string{"username": testUser, "password": testPass}
	return d
}

func openABB(t *testing.T, addr string, dev model.Device) driver.Conn {
	t.Helper()
	ch := model.Channel{ID: "ch", Protocol: "abb-rws",
		Transport: model.Transport{Kind: "tcp", Address: addr}}
	c, err := New().Open(context.Background(), driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return c
}

func pt(id, path, dt string) model.Point {
	return model.Point{ID: id, Enabled: true, DataType: model.DataType(dt),
		Address: model.Address{Kind: model.AddressSymbol, Path: path, Index: -1}}
}

func span(pts ...model.Point) []driver.ReadSpan {
	dev := deviceWithPoints(pts...)
	refs := make([]driver.PointRef, 0, len(pts))
	for _, p := range pts {
		refs = append(refs, driver.PointRefOf(dev, p))
	}
	return []driver.ReadSpan{{ID: "s", Points: refs}}
}

func byID(out []driver.RawSample) map[string]driver.RawSample {
	m := make(map[string]driver.RawSample, len(out))
	for _, s := range out {
		m[s.PointID] = s
	}
	return m
}

// ---------------------------------------------------------------------------
// 读
// ---------------------------------------------------------------------------

func TestReadCoreResources(t *testing.T) {
	f := newFake(t)
	f.set("rw/panel/ctrlstate", "motoron")
	f.set("rw/panel/speedratio", 75)
	f.set("rw/panel/opmode", "MANR")
	f.set("rw/rapid/execution", "running")

	points := []model.Point{
		pt("ctrl", "rw/panel/ctrlstate", "string"),
		pt("speed", "rw/panel/speedratio", "uint16"),
		pt("mode", "/rw/panel/opmode", "string"), // 前导斜杠应被归一化
		pt("exec", "rw/rapid/execution", "string"),
	}
	c := openABB(t, f.server.URL, withCreds(deviceWithPoints(points...)))
	defer c.Close()

	out, err := c.Read(context.Background(), span(points...))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	m := byID(out)
	if v := m["ctrl"]; v.Quality != model.QualityGood || v.Value.Type != model.TypeString || v.Value.Text != "motoron" {
		t.Fatalf("ctrl = %+v", v)
	}
	if v := m["speed"]; v.Quality != model.QualityGood || v.Value.Type != model.TypeUint16 || v.Value.Num != 75 {
		t.Fatalf("speed = %+v", v)
	}
	if v := m["mode"]; v.Value.Text != "MANR" || v.Quality != model.QualityGood {
		t.Fatalf("mode = %+v", v)
	}
	if v := m["exec"]; v.Value.Text != "running" || v.Quality != model.QualityGood {
		t.Fatalf("exec = %+v", v)
	}
}

func TestReadDedupByResourcePath(t *testing.T) {
	f := newFake(t)
	f.set("rw/panel/speedratio", 42)

	points := []model.Point{
		pt("a", "rw/panel/speedratio", "uint16"),
		pt("b", "rw/panel/speedratio", "float64"),
	}
	c := openABB(t, f.server.URL, withCreds(deviceWithPoints(points...)))
	defer c.Close()

	out, err := c.Read(context.Background(), span(points...))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	m := byID(out)
	if m["a"].Value.Num != 42 || m["b"].Value.Num != 42 {
		t.Fatalf("values = %+v / %+v", m["a"], m["b"])
	}
	if m["a"].Value.Type != model.TypeUint16 || m["b"].Value.Type != model.TypeFloat64 {
		t.Fatalf("types = %q / %q", m["a"].Value.Type, m["b"].Value.Type)
	}
	if n := f.hits("rw/panel/speedratio"); n != 1 {
		t.Fatalf("same resource fetched %d times, want 1 (dedup)", n)
	}
}

func TestReadUnauthorizedWithoutCredentials(t *testing.T) {
	f := newFake(t)
	f.set("rw/panel/ctrlstate", "motoron")
	points := []model.Point{pt("ctrl", "rw/panel/ctrlstate", "string")}
	// 不带 labels.username：驱动不发认证，控制器回 401。
	c := openABB(t, f.server.URL, deviceWithPoints(points...))
	defer c.Close()
	_, err := c.Read(context.Background(), span(points...))
	if driver.KindOf(err) != driver.ErrPermission {
		t.Fatalf("401 without creds -> kind = %v, want ErrPermission", driver.KindOf(err))
	}
}

func TestReadMissingField(t *testing.T) {
	f := newFake(t)
	f.setRaw("rw/panel/ctrlstate", 200, `{"_embedded":{"_state":[{"other":"x"}]}}`)
	points := []model.Point{pt("ctrl", "rw/panel/ctrlstate", "string")}
	c := openABB(t, f.server.URL, withCreds(deviceWithPoints(points...)))
	defer c.Close()
	out, err := c.Read(context.Background(), span(points...))
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("missing field -> kind = %v, want ErrAddress", driver.KindOf(err))
	}
	if len(out) != 1 || out[0].Quality != model.QualityAddressError {
		t.Fatalf("sample = %+v", out)
	}
	if !strings.Contains(err.Error(), "no field") {
		t.Fatalf("error should name the missing field: %v", err)
	}
}

func TestReadTypeMismatch(t *testing.T) {
	f := newFake(t)
	// ctrlstate 声明为 string，控制器给了数字。
	f.set("rw/panel/ctrlstate", 123)
	points := []model.Point{pt("ctrl", "rw/panel/ctrlstate", "string")}
	c := openABB(t, f.server.URL, withCreds(deviceWithPoints(points...)))
	defer c.Close()
	out, err := c.Read(context.Background(), span(points...))
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("type mismatch -> kind = %v, want ErrAddress", driver.KindOf(err))
	}
	if out[0].Quality != model.QualityAddressError {
		t.Fatalf("sample = %+v", out[0])
	}
}

func TestReadNonJSON(t *testing.T) {
	f := newFake(t)
	f.setRaw("rw/panel/ctrlstate", 200, "<html><body>controller login</body></html>")
	points := []model.Point{pt("ctrl", "rw/panel/ctrlstate", "string")}
	c := openABB(t, f.server.URL, withCreds(deviceWithPoints(points...)))
	defer c.Close()
	_, err := c.Read(context.Background(), span(points...))
	if driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("non-JSON -> kind = %v, want ErrProtocol", driver.KindOf(err))
	}
}

func TestReadNotFoundIsAddressError(t *testing.T) {
	f := newFake(t) // 不设置任何资源 → 404
	points := []model.Point{pt("ctrl", "rw/panel/ctrlstate", "string")}
	c := openABB(t, f.server.URL, withCreds(deviceWithPoints(points...)))
	defer c.Close()
	_, err := c.Read(context.Background(), span(points...))
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("404 -> kind = %v, want ErrAddress", driver.KindOf(err))
	}
}

func TestReadPartialSuccessKeepsGoodSamples(t *testing.T) {
	f := newFake(t)
	f.set("rw/panel/ctrlstate", "motoron")
	f.setRaw("rw/panel/opmode", 200, `{"_embedded":{"_state":[{"other":"x"}]}}`)
	points := []model.Point{
		pt("ctrl", "rw/panel/ctrlstate", "string"),
		pt("mode", "rw/panel/opmode", "string"),
	}
	c := openABB(t, f.server.URL, withCreds(deviceWithPoints(points...)))
	defer c.Close()
	out, err := c.Read(context.Background(), span(points...))
	if err != nil {
		t.Fatalf("partial read should not return an error when one point succeeds: %v", err)
	}
	m := byID(out)
	if m["ctrl"].Quality != model.QualityGood {
		t.Fatalf("ctrl = %+v", m["ctrl"])
	}
	if m["mode"].Quality != model.QualityAddressError {
		t.Fatalf("mode = %+v", m["mode"])
	}
}

func TestReadTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("WWW-Authenticate",
			`Digest realm="RWS", nonce="n", qop="auth", algorithm=MD5`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	dev := withCreds(deviceWithPoints(pt("ctrl", "rw/panel/ctrlstate", "string")))
	dev.Timeout = model.Duration(50 * time.Millisecond)
	c := openABB(t, srv.URL, dev)
	defer c.Close()
	_, err := c.Read(context.Background(), span(pt("ctrl", "rw/panel/ctrlstate", "string")))
	if driver.KindOf(err) != driver.ErrTimeout {
		t.Fatalf("slow controller -> kind = %v, want ErrTimeout", driver.KindOf(err))
	}
}

func TestReadConnectionRefused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	dev := withCreds(deviceWithPoints(pt("ctrl", "rw/panel/ctrlstate", "string")))
	c := openABB(t, addr, dev)
	defer c.Close()
	_, err = c.Read(context.Background(), span(pt("ctrl", "rw/panel/ctrlstate", "string")))
	if driver.KindOf(err) != driver.ErrDisconnected {
		t.Fatalf("connection refused -> kind = %v, want ErrDisconnected", driver.KindOf(err))
	}
}

func TestReadEmptySpans(t *testing.T) {
	f := newFake(t)
	c := openABB(t, f.server.URL, withCreds(deviceWithPoints()))
	defer c.Close()
	out, err := c.Read(context.Background(), nil)
	if err != nil || len(out) != 0 {
		t.Fatalf("empty spans = (%d, %v)", len(out), err)
	}
}

// ---------------------------------------------------------------------------
// 探测 / 打开 / 写
// ---------------------------------------------------------------------------

func TestProbe(t *testing.T) {
	f := newFake(t)
	f.set("rw/panel/ctrlstate", "motoron")
	c := openABB(t, f.server.URL, withCreds(deviceWithPoints()))
	defer c.Close()
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("Probe: %v", err)
	}
}

func TestProbeRejectsNonJSON(t *testing.T) {
	f := newFake(t)
	f.setRaw("rw/panel/ctrlstate", 200, "<html>login</html>")
	c := openABB(t, f.server.URL, withCreds(deviceWithPoints()))
	defer c.Close()
	if err := c.Probe(context.Background()); driver.KindOf(err) != driver.ErrProtocol {
		t.Fatalf("Probe non-JSON -> kind = %v, want ErrProtocol", driver.KindOf(err))
	}
}

func TestWriteUnsupported(t *testing.T) {
	f := newFake(t)
	c := openABB(t, f.server.URL, withCreds(deviceWithPoints()))
	defer c.Close()
	res, err := c.Write(context.Background(), []driver.WriteRequest{{
		PointID:  "ctrl",
		Address:  model.Address{Kind: model.AddressSymbol, Path: "rw/panel/ctrlstate", Index: -1},
		DataType: model.TypeString, Value: model.TextValue(model.TypeString, "motoron"),
	}})
	if err == nil || driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("Write err = %v, want ErrUnsupported", err)
	}
	if res[0].Quality != model.QualityBad || driver.KindOf(res[0].Err) != driver.ErrUnsupported {
		t.Fatalf("write result = %+v", res[0])
	}
}

func TestOpenRejectsNonTCP(t *testing.T) {
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "abb-rws",
			Transport: model.Transport{Kind: "serial", Address: "/dev/x"}},
		Device: deviceWithPoints(),
	})
	if driver.KindOf(err) != driver.ErrUnsupported {
		t.Fatalf("non-tcp -> kind = %v, want ErrUnsupported", driver.KindOf(err))
	}
}

func TestOpenRejectsUnsupportedResource(t *testing.T) {
	dev := deviceWithPoints(pt("sys", "rw/system", "string"))
	_, err := New().Open(context.Background(), driver.OpenConfig{
		Channel: model.Channel{ID: "ch", Protocol: "abb-rws",
			Transport: model.Transport{Kind: "tcp", Address: "127.0.0.1:1"}},
		Device: dev,
	})
	if driver.KindOf(err) != driver.ErrAddress {
		t.Fatalf("unsupported resource at Open -> kind = %v, want ErrAddress", driver.KindOf(err))
	}
	if !strings.Contains(err.Error(), "not in the abb-rws read core") {
		t.Fatalf("error = %v", err)
	}
}

func TestParseSettings(t *testing.T) {
	dev := deviceWithPoints()
	dev.Timeout = model.Duration(2 * time.Second)
	dev.Labels = map[string]string{"timeout": "1s"}
	if _, err := parseSettings(driver.OpenConfig{Device: dev}); err != nil {
		t.Fatalf("valid settings: %v", err)
	}
	dev.Labels = map[string]string{"timeout": "10s"}
	if _, err := parseSettings(driver.OpenConfig{Device: dev}); err == nil {
		t.Fatal("timeout > device.timeout should error")
	}
	dev.Labels = map[string]string{"timeout": "abc"}
	if _, err := parseSettings(driver.OpenConfig{Device: dev}); err == nil {
		t.Fatal("bad duration should error")
	}
	dev.Labels = map[string]string{"password": "x"}
	if _, err := parseSettings(driver.OpenConfig{Device: dev}); err == nil {
		t.Fatal("password without username should error")
	}
}

// ---------------------------------------------------------------------------
// 地址 / 基址 / 解析
// ---------------------------------------------------------------------------

func TestParseBaseURL(t *testing.T) {
	cases := []struct{ in, scheme, host, path string }{
		{"192.168.1.10", "http", "192.168.1.10:80", ""},
		{"http://host:8080", "http", "host:8080", ""},
		{"https://h", "https", "h:443", ""},
		{"https://h:443/rws", "https", "h:443", "/rws"},
		{"http://[::1]", "http", "[::1]:80", ""},
	}
	for _, tc := range cases {
		u, err := ParseBaseURL(tc.in)
		if err != nil {
			t.Fatalf("ParseBaseURL(%q): %v", tc.in, err)
		}
		if u.Scheme != tc.scheme || u.Host != tc.host || u.Path != tc.path {
			t.Fatalf("ParseBaseURL(%q) = %+v, want scheme=%s host=%s path=%s",
				tc.in, u, tc.scheme, tc.host, tc.path)
		}
	}
	for _, bad := range []string{
		"", "ftp://host", "http://u:p@host", "http://host?x=1", "http://host#f",
	} {
		if _, err := ParseBaseURL(bad); err == nil {
			t.Fatalf("ParseBaseURL(%q) should fail", bad)
		}
	}
}

func TestPlanPointRejects(t *testing.T) {
	cases := []struct {
		name string
		ref  driver.PointRef
		want string
	}{
		{"register", driver.PointRef{ID: "p", DataType: model.TypeString,
			Address: model.Address{Kind: model.AddressRegister}}, "symbol"},
		{"empty path", driver.PointRef{ID: "p", DataType: model.TypeString,
			Address: model.Address{Kind: model.AddressSymbol, Path: "  "}}, "required"},
		{"selector", driver.PointRef{ID: "p", DataType: model.TypeString,
			Address: model.Address{Kind: model.AddressSymbol, Path: "rw/panel/ctrlstate", Selector: "s"}}, "selector"},
		{"index", driver.PointRef{ID: "p", DataType: model.TypeString,
			Address: model.Address{Kind: model.AddressSymbol, Path: "rw/panel/ctrlstate", Index: 2}}, "index"},
		{"length", driver.PointRef{ID: "p", DataType: model.TypeString,
			Address: model.Address{Kind: model.AddressSymbol, Path: "rw/panel/ctrlstate", Length: 4}}, "length"},
		{"unknown resource", driver.PointRef{ID: "p", DataType: model.TypeString,
			Address: model.Address{Kind: model.AddressSymbol, Path: "rw/system"}}, "read core"},
		{"bad datatype", driver.PointRef{ID: "p", DataType: model.DataType("nope"),
			Address: model.Address{Kind: model.AddressSymbol, Path: "rw/panel/ctrlstate"}}, "dataType"},
		{"incompatible datatype", driver.PointRef{ID: "p", DataType: model.TypeUint16,
			Address: model.Address{Kind: model.AddressSymbol, Path: "rw/panel/ctrlstate"}}, "text value"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := planPoint(tc.ref)
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestBuildPlansDuplicate(t *testing.T) {
	dev := deviceWithPoints(
		pt("dup", "rw/panel/ctrlstate", "string"),
		pt("dup", "rw/panel/opmode", "string"),
	)
	if _, err := buildPlans(dev); err == nil {
		t.Fatal("duplicate point id should error")
	}
}

func TestDecodeStateShapes(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"array", `{"_embedded":{"_state":[{"ctrlstate":"motoron"}]}}`, "motoron"},
		{"object", `{"_embedded":{"_state":{"ctrlstate":"motoron"}}}`, "motoron"},
		{"sole embedded", `{"_embedded":{"anything":[{"ctrlstate":"motoron"}]}}`, "motoron"},
		{"flat root", `{"ctrlstate":"motoron"}`, "motoron"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obj, err := decodeState([]byte(tc.body))
			if err != nil {
				t.Fatalf("decodeState: %v", err)
			}
			if obj["ctrlstate"] != tc.want {
				t.Fatalf("ctrlstate = %v, want %q", obj["ctrlstate"], tc.want)
			}
		})
	}
	for _, bad := range []string{`not json`, `{}`} {
		if _, err := decodeState([]byte(bad)); err == nil {
			t.Fatalf("decodeState(%q) should fail", bad)
		}
	}
}

func TestCoerce(t *testing.T) {
	if v, err := coerce("motoron", model.TypeString); err != nil || v.Text != "motoron" {
		t.Fatalf("string coerce = %+v, %v", v, err)
	}
	if v, err := coerce(json.Number("75"), model.TypeUint16); err != nil || v.Num != 75 {
		t.Fatalf("number coerce = %+v, %v", v, err)
	}
	if _, err := coerce("x", model.TypeUint16); err == nil {
		t.Fatal("string as number should fail")
	}
	if _, err := coerce(json.Number("1.5"), model.TypeUint16); err == nil {
		t.Fatal("non-integer as uint16 should fail")
	}
	if _, err := coerce(json.Number("70000"), model.TypeUint16); err == nil {
		t.Fatal("out-of-range uint16 should fail")
	}
}

func TestMeta(t *testing.T) {
	m := New().Meta()
	if m.ID != "abb-rws" {
		t.Fatalf("id = %q", m.ID)
	}
	c := m.Capabilities
	if c.Read != driver.CapSupported || c.Write != driver.CapUnsupported {
		t.Fatalf("read/write caps = %v/%v", c.Read, c.Write)
	}
	if c.MultiRead != driver.CapUnsupported {
		t.Fatalf("MultiRead = %v, want unsupported", c.MultiRead)
	}
	if !m.Accepts(model.AddressSymbol) || m.Accepts(model.AddressRegister) {
		t.Fatalf("address kinds = %v, want symbol only", m.AddressKinds)
	}
}
