package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"uic/internal/audit"
	"uic/internal/model"
	slavemb "uic/internal/slave/modbus"
)

// auditItems 读回审计日志（倒序）。
func auditItems(t *testing.T, rt *Runtime, limit int) []audit.Record {
	t.Helper()
	res, err := rt.AuditQuery(audit.Filter{Limit: limit})
	if err != nil {
		t.Fatalf("audit query: %v", err)
	}
	return res.Items
}

func findAction(items []audit.Record, action string) []audit.Record {
	var out []audit.Record
	for _, it := range items {
		if it.Action == action {
			out = append(out, it)
		}
	}
	return out
}

// TestAuditRecordsWrites 是审计最核心的一条：一次写入必须留下「谁、哪个点、
// 旧值、新值、结果、来源」。
func TestAuditRecordsWrites(t *testing.T) {
	h, toks := newAuthHarness(t, nil)
	h.waitPointGood("sim01", "reg0")

	h.actor = toks["operator"]
	code, body := h.do(http.MethodPost, "/api/v1/points/sim01/write",
		`{"writes":[{"point":"write_me","value":{"type":"uint16","num":4321}}]}`)
	if code != http.StatusOK {
		t.Fatalf("write = %d %s", code, body)
	}

	items := auditItems(t, h.rt, 50)
	writes := findAction(items, "point.write")
	if len(writes) == 0 {
		t.Fatal("write left no audit record")
	}
	rec := writes[0]
	if rec.User != "ops" || rec.Role != "operator" {
		t.Fatalf("audit user/role = %q/%q", rec.User, rec.Role)
	}
	if rec.Target != "sim01/write_me" {
		t.Fatalf("target = %q", rec.Target)
	}
	if rec.Result != audit.ResultOK {
		t.Fatalf("result = %q", rec.Result)
	}
	if rec.Detail["value"] == "" {
		t.Fatalf("no value in detail: %+v", rec.Detail)
	}
	if rec.Detail["via"] != "api" {
		t.Fatalf("via = %q, want api", rec.Detail["via"])
	}
	if rec.RequestID == "" {
		t.Fatal("audit record has no request id; correlating with access logs becomes impossible")
	}
}

// TestAuditRecordsFailedWrite 验证被拒绝的写入也留痕（失败才是要查的）。
func TestAuditRecordsFailedWrite(t *testing.T) {
	h, toks := newAuthHarness(t, nil)
	h.waitPointGood("sim01", "reg0")

	h.actor = toks["operator"]
	code, body := h.do(http.MethodPost, "/api/v1/points/sim01/write",
		`{"writes":[{"point":"nope","value":{"type":"uint16","num":1}}]}`)
	if code != http.StatusOK {
		t.Fatalf("write = %d %s", code, body)
	}

	writes := findAction(auditItems(t, h.rt, 50), "point.write")
	if len(writes) == 0 {
		t.Fatal("failed write left no audit record")
	}
	if writes[0].Result != audit.ResultError || writes[0].Code != "point.not_found" {
		t.Fatalf("record = %+v", writes[0])
	}
}

// TestAuditRecordsCommands 验证每条命令都留痕（含未知命令）。
func TestAuditRecordsCommands(t *testing.T) {
	h, toks := newAuthHarness(t, nil)
	h.actor = toks["admin"]

	if code, body := h.do(http.MethodPost, "/api/v1/commands", `{"action":"outbox.flush"}`); code != http.StatusOK {
		t.Fatalf("flush = %d %s", code, body)
	}
	if code, body := h.do(http.MethodPost, "/api/v1/commands", `{"action":"no.such.thing"}`); code != http.StatusBadRequest {
		t.Fatalf("unknown = %d %s", code, body)
	}

	items := auditItems(t, h.rt, 50)
	if len(findAction(items, "command.outbox.flush")) != 1 {
		t.Fatalf("flush command not audited: %+v", findAction(items, "command.outbox.flush"))
	}
	unknown := findAction(items, "command.no.such.thing")
	if len(unknown) != 1 {
		t.Fatal("unknown command not audited")
	}
	if unknown[0].Result != audit.ResultError || unknown[0].Code != "request.unknown_action" {
		t.Fatalf("unknown command record = %+v", unknown[0])
	}
}

// TestAuditRecordsAlarmAck 验证确认动作记录「谁按下了确认」。
func TestAuditRecordsAlarmAck(t *testing.T) {
	h, toks := newAuthHarness(t, func(cfg map[string]any) {
		cfg["alarms"] = []any{map[string]any{
			"id": "high-power", "name": "power high", "point": "sim01:reg0",
			"high": 100, "hysteresis": 5, "severity": "critical",
		}}
	})
	h.waitPointGood("sim01", "reg0")
	h.actor = toks["operator"]
	if code, body := h.do(http.MethodPost, "/api/v1/alarms/ack", `{"all":true,"by":"alice"}`); code != http.StatusOK {
		t.Fatalf("ack = %d %s", code, body)
	}

	acks := findAction(auditItems(t, h.rt, 50), "alarm.ack")
	if len(acks) == 0 {
		t.Fatal("ack left no audit record")
	}
	if acks[0].Detail["by"] != "alice" {
		t.Fatalf("by = %q", acks[0].Detail["by"])
	}
	if acks[0].Target != "*" {
		t.Fatalf("target = %q, want *", acks[0].Target)
	}
}

// TestAckAlarmsIDCap 守护运行期（chokepoint）的单次确认 ID 数上限：/command
// alarm.ack 入口不经过 httpapi 的 /alarms/ack 处理器，必须由 AckAlarms 自己再挡
// 一次，否则同一 4MB body 放大问题从另一个入口回来。
func TestAckAlarmsIDCap(t *testing.T) {
	h, _ := newAuthHarness(t, nil)
	ids := make([]string, maxAckIDs+1)
	for i := range ids {
		ids[i] = "dup"
	}
	if _, err := h.rt.AckAlarms(context.Background(), ids, false, "alice"); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("over-limit ack must be rejected by the cap (got: %v)", err)
	}
	// 恰好上限不得命中上限错误（锁住「>」而非「>=」；alarm 不存在只会报 not_found）。
	ids = ids[:maxAckIDs]
	if _, err := h.rt.AckAlarms(context.Background(), ids, false, "alice"); err != nil && strings.Contains(err.Error(), "at most") {
		t.Fatalf("at-limit must not hit the cap: %v", err)
	}
}

// TestAckAlarmsByCap 守护运行期的确认人（by）长度上限：/command alarm.ack 入口
// 走 Command → command() → AckAlarms，不经过 httpapi 的 /alarms/ack 处理器（那里
// 才把 by 限到 64 字节）。by 会被逐条写进报警状态（st.ackBy），all=true 时更是
// 复制到每一条被确认的报警上，还会进审计 detail、报警列表/SSE 事件与共识载荷——
// 一个 4MB 的 by（仅受请求体上限约束）乘以报警条数就是成倍的常驻内存，并长期
// 污染后续查询与快照。上限必须收敛到 AckAlarms 这个公共汇合点。
func TestAckAlarmsByCap(t *testing.T) {
	h, _ := newAuthHarness(t, nil)

	long := strings.Repeat("b", maxAckByLen+1)
	// 走真实的绕过路径：Command → command() → AckAlarms。
	if _, err := h.rt.Command(context.Background(), "alarm.ack",
		map[string]any{"all": true, "by": long}); err == nil || !strings.Contains(err.Error(), "by") {
		t.Fatalf("over-limit by via command must be rejected (got: %v)", err)
	}
	// 恰好上限不得命中上限错误（锁住「>」而非「>=」）。
	atCap := strings.Repeat("b", maxAckByLen)
	if _, err := h.rt.Command(context.Background(), "alarm.ack",
		map[string]any{"all": true, "by": atCap}); err != nil && strings.Contains(err.Error(), "by must be") {
		t.Fatalf("at-limit by must not hit the cap: %v", err)
	}
	// 直接调汇合点同样受约束（不依赖任何 HTTP 处理器）。
	if _, err := h.rt.AckAlarms(context.Background(), nil, true, long); err == nil || !strings.Contains(err.Error(), "by must be") {
		t.Fatalf("chokepoint must reject over-limit by (got: %v)", err)
	}
}

// TestAuditRecordsConfigApply 验证配置变更（成功与被拒绝）都留痕。
func TestAuditRecordsConfigApply(t *testing.T) {
	h, toks := newAuthHarness(t, nil)
	h.actor = toks["admin"]

	// 成功：改一个站点无关的字段（logging.level）。
	raw, err := os.ReadFile(filepath.Join(h.dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["logging"] = map[string]any{"level": "debug"}
	code, body := h.do(http.MethodPost, "/api/v1/config/apply", string(mustJSON(t, cfg)))
	if code != http.StatusOK {
		t.Fatalf("apply = %d %s", code, body)
	}

	// 失败：非法配置。
	cfg["schemaVersion"] = 999
	if code, body := h.do(http.MethodPost, "/api/v1/config/apply", string(mustJSON(t, cfg))); code != http.StatusUnprocessableEntity {
		t.Fatalf("bad apply = %d %s", code, body)
	}

	applies := findAction(auditItems(t, h.rt, 50), "config.apply")
	if len(applies) < 2 {
		t.Fatalf("config.apply audit records = %d, want at least 2", len(applies))
	}
	var sawOK, sawErr bool
	for _, a := range applies {
		if a.Result == audit.ResultOK {
			sawOK = true
			if !strings.HasPrefix(a.Target, "sha256:") {
				t.Fatalf("ok record target = %q, want the version hash", a.Target)
			}
		}
		if a.Result == audit.ResultError {
			sawErr = true
		}
	}
	if !sawOK || !sawErr {
		t.Fatalf("ok=%v err=%v, want both", sawOK, sawErr)
	}
}

// TestAuditChainVerifiesEndToEnd 验证真实运行产生的链可以校验通过。
func TestAuditChainVerifiesEndToEnd(t *testing.T) {
	h, toks := newAuthHarness(t, nil)
	h.actor = toks["operator"]
	for i := 0; i < 3; i++ {
		if code, body := h.do(http.MethodPost, "/api/v1/commands", `{"action":"outbox.flush"}`); code != http.StatusOK {
			t.Fatalf("command = %d %s", code, body)
		}
	}

	res, err := h.rt.AuditVerify()
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !res.OK {
		t.Fatalf("verify = %+v", res)
	}
	if res.Checked < 3 {
		t.Fatalf("checked = %d, want at least 3", res.Checked)
	}

	st, ok := h.rt.AuditStats()
	if !ok {
		t.Fatal("audit reported as disabled")
	}
	if st.LastSeq < 3 {
		t.Fatalf("lastSeq = %d", st.LastSeq)
	}
}

// TestAuditOnDiskSurvivesRestart 验证审计记录真的落盘（而不是只在内存里）。
func TestAuditOnDiskSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	cfg := map[string]any{
		"schemaVersion": 1, "site": "test-site",
		"server":  map[string]any{"listen": "127.0.0.1:0"},
		"storage": map[string]any{"dir": dir, "journal": true, "outboxMaxRecords": 1000},
		"logging": map[string]any{"level": "warn"},
		"channels": []any{map[string]any{
			"id": "ch-v", "protocol": "virtual",
			"transport": map[string]any{"kind": "memory"}, "concurrency": 1, "timeout": "1s",
		}},
		"devices": []any{map[string]any{
			"id": "v1", "name": "v", "channel": "ch-v",
			"interval": "200ms", "timeout": "1s", "enabled": true,
			"labels": map[string]any{"mode": "sine"},
			"points": []any{map[string]any{"id": "sine", "dataType": "float32", "enabled": true,
				"address": map[string]any{"kind": "register", "area": "holding", "offset": 0, "length": 2, "bit": -1}}},
		}},
	}
	path := writeConfig(t, dir, cfg)

	rt, err := New(Options{ConfigPath: path, DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	rt.Start(ctx)
	if _, err := rt.Command(context.Background(), "outbox.flush", nil); err != nil {
		t.Fatalf("command: %v", err)
	}
	before, _ := rt.AuditStats()
	if err := rt.Stop(5 * time.Second); err != nil {
		t.Fatalf("stop: %v", err)
	}
	cancel()

	// 审计目录必须真的有段文件。
	ents, err := os.ReadDir(filepath.Join(dir, "audit"))
	if err != nil {
		t.Fatalf("audit dir: %v", err)
	}
	segs := 0
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".ndjson") {
			segs++
		}
	}
	if segs == 0 {
		t.Fatal("no audit segment on disk after stop")
	}

	// 重启后链必须接上：序号继续，而不是从 1 重来。
	rt2, err := New(Options{ConfigPath: path, DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	defer func() { _ = rt2.Stop(5 * time.Second) }()
	if _, err := rt2.Command(context.Background(), "outbox.flush", nil); err != nil {
		t.Fatalf("command after restart: %v", err)
	}
	after, _ := rt2.AuditStats()
	if after.LastSeq <= before.LastSeq {
		t.Fatalf("lastSeq after restart = %d, previous = %d (chain restarted)", after.LastSeq, before.LastSeq)
	}
	res, err := rt2.AuditVerify()
	if err != nil {
		t.Fatalf("verify after restart: %v", err)
	}
	if !res.OK {
		t.Fatalf("chain broken across restart: %+v", res)
	}
}

// TestAuditDisabledIsHonored 验证显式关闭后端点给出 409 而不是假装成功。
func TestAuditDisabledIsHonored(t *testing.T) {
	dir := t.TempDir()
	cfg := map[string]any{
		"schemaVersion": 1, "site": "test-site",
		"server": map[string]any{"listen": "127.0.0.1:0"},
		"storage": map[string]any{
			"dir": dir, "journal": true, "outboxMaxRecords": 1000,
			"audit": map[string]any{"enabled": false},
		},
		"logging": map[string]any{"level": "warn"},
		"channels": []any{map[string]any{
			"id": "ch-v", "protocol": "virtual",
			"transport": map[string]any{"kind": "memory"}, "concurrency": 1, "timeout": "1s",
		}},
		"devices": []any{map[string]any{
			"id": "v1", "name": "v", "channel": "ch-v",
			"interval": "200ms", "timeout": "1s", "enabled": true,
			"labels": map[string]any{"mode": "sine"},
			"points": []any{map[string]any{"id": "sine", "dataType": "float32", "enabled": true,
				"address": map[string]any{"kind": "register", "area": "holding", "offset": 0, "length": 2, "bit": -1}}},
		}},
	}
	path := writeConfig(t, dir, cfg)

	rt, err := New(Options{ConfigPath: path, DataDir: dir, Version: "test"})
	if err != nil {
		t.Fatalf("runtime: %v", err)
	}
	defer func() { _ = rt.Stop(5 * time.Second) }()

	if _, ok := rt.AuditStats(); ok {
		t.Fatal("audit reported enabled after being explicitly disabled")
	}
	if _, err := rt.AuditQuery(audit.Filter{}); err == nil {
		t.Fatal("AuditQuery succeeded with audit disabled")
	}
	// 写审计不能导致业务失败：Command 仍要正常工作。
	if _, err := rt.Command(context.Background(), "outbox.flush", nil); err != nil {
		t.Fatalf("command with audit disabled: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "audit")); err == nil {
		t.Fatal("audit directory was created even though audit is disabled")
	}
}

// TestSlaveWriteIsAuditedAsSlave 验证从站写入的来源可区分。
func TestSlaveWriteIsAuditedAsSlave(t *testing.T) {
	h, _ := newAuthHarness(t, nil)
	h.waitPointGood("sim01", "reg0")

	// 直接走从站适配器的写入路径（等价于外部主站写入）。
	w := slaveWriter{rt: h.rt}
	out := w.Write(context.Background(), []slavemb.WriteRequest{{Device: "sim01", Point: "write_me", Value: model.NumValue(model.TypeUint16, 4321)}})
	if len(out) != 1 || out[0].Err != nil {
		t.Fatalf("slave write = %+v", out)
	}

	writes := findAction(auditItems(t, h.rt, 50), "point.write")
	if len(writes) == 0 {
		t.Fatal("slave write left no audit record")
	}
	if writes[0].Detail["via"] != "modbus-slave" {
		t.Fatalf("via = %q, want modbus-slave", writes[0].Detail["via"])
	}
	if writes[0].User != "system" {
		t.Fatalf("user = %q, want system for internal writes", writes[0].User)
	}
}

// TestWriteAuditFieldsBounded 守护写审计的字段上界：写入的 point 与 value 都来自
// 客户端 body（value 为 string/bytes 时可任意长，仅受 MaxBodyBytes 约束）。审计
// 原样落这两个字段，会让一条写请求把近 4MB 的字符串塞进审计记录（批量时逐项各
// 一条），几百条即可把真实审计记录挤出保留窗口（等保「审计记录保护」的可用性面），
// 并放大内存。这里走两条路径：超长 point 名（必得 point.not_found，但仍留审计）
// 与超长 string value（写入 write_me 时类型不匹配，但审计仍记录其值）。断言审计
// 字段被截断到上界内且带截断标记。
func TestWriteAuditFieldsBounded(t *testing.T) {
	h, toks := newAuthHarness(t, nil)
	h.waitPointGood("sim01", "reg0")
	h.actor = toks["operator"]

	hugePoint := strings.Repeat("p", 5000)
	hugeValue := strings.Repeat("v", 5000)
	body := `{"writes":[{"point":"` + hugePoint + `","value":{"type":"string","text":"` + hugeValue + `"}}]}`
	code, resp := h.do(http.MethodPost, "/api/v1/points/sim01/write", body)
	if code != http.StatusOK {
		t.Fatalf("write = %d %s", code, resp)
	}

	writes := findAction(auditItems(t, h.rt, 50), "point.write")
	if len(writes) == 0 {
		t.Fatal("oversized write left no audit record")
	}
	rec := writes[0]
	// marker 是 "…(truncated)"（14 字节），留 64 字节余量足够。
	if len(rec.Target) > len("sim01/")+maxAuditPointLen+64 {
		t.Fatalf("audit target not bounded: %d bytes", len(rec.Target))
	}
	if len(rec.Detail["point"]) > maxAuditPointLen+64 {
		t.Fatalf("audit detail.point not bounded: %d bytes", len(rec.Detail["point"]))
	}
	if len(rec.Detail["value"]) > maxAuditValueLen+64 {
		t.Fatalf("audit detail.value not bounded: %d bytes", len(rec.Detail["value"]))
	}
	// 截断要留下可辨认的标记，而不是静默丢数据。
	if !strings.Contains(rec.Detail["value"], "truncated") {
		t.Fatalf("value truncation not marked: %q", rec.Detail["value"])
	}
}

// TestCommandParamTruncationRuneSafe 守护命令审计参数截断的 UTF-8 安全：Command
// 把客户端 params 里的字符串截到 128 字节写进审计。裸 s[:128] 会把多字节字符劈开、
// 留下非法 UTF-8；审计链的 Hash 用原文计算，而 json.Marshal 会把非法 UTF-8 替换成
// U+FFFD，存盘内容与哈希原文不一致，Verify 会误报「record hash mismatch」（假断链）。
// 这里构造一个「第 128 字节正好劈开多字节字符」的参数，断言审计链仍能通过校验、
// 存盘参数是合法 UTF-8 且带截断标记。
func TestCommandParamTruncationRuneSafe(t *testing.T) {
	h, toks := newAuthHarness(t, nil)
	h.actor = toks["admin"]

	// 127 个 ASCII 字节 + 一个 3 字节汉字：第 128 字节正好落在汉字中间。
	blob := strings.Repeat("a", 127) + "中" + strings.Repeat("b", 50)
	body := `{"action":"no.such.thing","params":{"blob":"` + blob + `"}}`
	if code, resp := h.do(http.MethodPost, "/api/v1/commands", body); code != http.StatusBadRequest {
		t.Fatalf("command = %d %s", code, resp)
	}

	recs := findAction(auditItems(t, h.rt, 50), "command.no.such.thing")
	if len(recs) == 0 {
		t.Fatal("command left no audit record")
	}
	got := recs[0].Detail["param.blob"]
	if !utf8.ValidString(got) {
		t.Fatalf("param not valid UTF-8 (split rune): %q", got)
	}
	if !strings.Contains(got, "truncated") {
		t.Fatalf("param truncation not marked: %q", got)
	}

	// 最关键：截断劈开 rune 会让整条审计链校验失败（假断链）。
	res, err := h.rt.AuditVerify()
	if err != nil {
		t.Fatalf("audit verify: %v", err)
	}
	if !res.OK {
		t.Fatalf("audit chain broken by rune-split truncation: %s (brokenAt=%d)", res.Reason, res.BrokenAt)
	}
}

// TestTruncateForAuditRuneSafe 守护截断的 UTF-8 安全：审计链的 Hash 用原文计算，
// 而 json.Marshal 会把非法 UTF-8 替换成 U+FFFD，若截断劈开多字节字符，存盘内容
// 与哈希原文不一致，Verify 会误判断链。截断必须落在 rune 边界上。
func TestTruncateForAuditRuneSafe(t *testing.T) {
	s := strings.Repeat("中", 100)  // 每个 3 字节，共 300 字节
	got := truncateForAudit(s, 10) // 10 不是 3 的倍数 → 必须回退到 9 字节
	if !utf8.ValidString(got) {
		t.Fatalf("truncated result is not valid UTF-8: %q", got)
	}
	if n := len(got); n > 10+len("…(truncated)") {
		t.Fatalf("truncated length %d exceeds bound", n)
	}
	if !strings.Contains(got, "truncated") {
		t.Fatalf("no truncation marker: %q", got)
	}
	// 未超界：原样返回，不加标记。
	if got := truncateForAudit("short", 10); got != "short" {
		t.Fatalf("under-limit changed: %q", got)
	}
}
