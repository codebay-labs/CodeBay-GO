package contextengine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBudgetFoldRecoveryMCPCompressAndMetering(t *testing.T) {
	ctx := contextWithTimeout(t)
	dir := filepath.Join(t.TempDir(), "context")
	e := newTestEngine(t, dir, 0)
	up := newUpstream(t, writeAnthropicOK)
	rt, err := e.OpenRoute(ctx, RouteOptions{
		SessionID:  "s1",
		ProviderID: "prov1",
		Agent:      "claude",
		Protocol:   "anthropic",
		Model:      testModel,
		Tools:      true,
	})
	if err != nil {
		t.Fatalf("OpenRoute: %v", err)
	}
	base, err := rt.BindURL(up.srv.URL, "anthropic")
	if err != nil {
		t.Fatalf("BindURL: %v", err)
	}
	if !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Fatalf("BindURL returned non-loopback URL: %s", base)
	}
	msgURL := base + "/v1/messages"
	body := anthropicBody("first prompt", testModel, fourLargeBatches())

	// ---- Request 1: budget triggers folding of the two oldest batches.
	start1 := time.Now().Add(-time.Second)
	resp, _ := doRequest(t, nil, http.MethodPost, msgURL, body, map[string]string{"x-request-id": "req-1"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first request status=%d", resp.StatusCode)
	}
	if up.count() != 1 {
		t.Fatalf("upstream count=%d want 1", up.count())
	}
	sent := up.last().Body
	refs := refsIn(sent)
	if len(refs) != 2 {
		t.Fatalf("expected 2 folded refs, got %d: %s", len(refs), sent)
	}
	summaryA := toolResultContent(t, sent, "call_a-1")
	summaryB := toolResultContent(t, sent, "call_b-1")
	if !strings.HasPrefix(summaryA, "[context-engine] Older tool output folded into ref="+refs[0]) {
		t.Fatalf("call_a-1 not folded with ref %s: %q", refs[0], summaryA[:min(len(summaryA), 120)])
	}
	if !strings.HasPrefix(summaryB, "[context-engine] Older tool output folded into ref="+refs[1]) {
		t.Fatalf("call_b-1 not folded with ref %s: %q", refs[1], summaryB[:min(len(summaryB), 120)])
	}
	if !strings.Contains(summaryA, "HEAD-A line 000") || !strings.Contains(summaryA, "ERROR: failed-A") {
		t.Fatalf("summary missing head/error lines: %s", summaryA)
	}
	if strings.Contains(string(sent), "MIDDLE-MARKER-A") || strings.Contains(string(sent), "MIDDLE-MARKER-B") {
		t.Fatalf("folded bodies still contain middle markers")
	}
	if got := toolResultContent(t, sent, "call_c-1"); got != longToolText("C", 50) {
		t.Fatalf("recent batch C was modified")
	}
	if got := toolResultContent(t, sent, "call_d-1"); got != longToolText("D", 50) {
		t.Fatalf("recent batch D was modified")
	}
	// All tool_use ids stay in order and untouched.
	parsed := parseAnthropicBody(t, sent)
	msgs, _ := parsed["messages"].([]any)
	var ids []string
	for _, mm := range msgs {
		msg, _ := mm.(map[string]any)
		content, _ := msg["content"].([]any)
		for _, cb := range content {
			blk, _ := cb.(map[string]any)
			if blk["type"] == "tool_result" {
				ids = append(ids, blk["tool_use_id"].(string))
			}
		}
	}
	if strings.Join(ids, ",") != "call_a-1,call_b-1,call_c-1,call_d-1" {
		t.Fatalf("tool_result order changed: %v", ids)
	}

	// Originals persisted verbatim, scoped to the session.
	rowA, ok, err := e.store.getContent(refs[0], "s1")
	if err != nil || !ok {
		t.Fatalf("getContent %s: ok=%v err=%v", refs[0], ok, err)
	}
	if rowA.Raw != longToolText("A", 50) {
		t.Fatalf("stored original A mismatch (len=%d)", len(rowA.Raw))
	}
	if _, ok, _ := e.store.getContent(refs[0], "s2"); ok {
		t.Fatalf("cross-session getContent returned a row")
	}
	if c := e.store.countContents("s1"); c != 2 {
		t.Fatalf("content count=%d want 2", c)
	}
	// Account-only permissions on the data directory and SQLite files.
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("data dir perms=%v err=%v", st.Mode().Perm(), err)
	}
	if st, err := os.Stat(filepath.Join(dir, "context.sqlite")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("sqlite perms=%v err=%v", st.Mode().Perm(), err)
	}

	// Metering: last main usage; cached tokens counted once in input.
	reading := waitUsage(t, e, usageQueryFor("s1", "prov1", start1, time.Now().Add(time.Second)), 1050, 40)
	if reading.Input != 1050 || reading.Output != 40 {
		t.Fatalf("usage input=%d output=%d want 1050/40", reading.Input, reading.Output)
	}
	if reading.Compression <= 0 {
		t.Fatalf("compression estimate=%d want >0", reading.Compression)
	}
	if reading.Recovery != 0 {
		t.Fatalf("recovery=%d want 0 on first request", reading.Recovery)
	}

	// ---- MCP tools over the per-route socket bridge.
	mcp := openMCPClient(t, rt)
	initRes := mcp.call(t, 1, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "test", "version": "1"}})
	if initRes["protocolVersion"] != "2025-06-18" {
		t.Fatalf("init protocolVersion=%v", initRes["protocolVersion"])
	}
	info, _ := initRes["serverInfo"].(map[string]any)
	if info["name"] != "codebay-context" {
		t.Fatalf("serverInfo=%v", info)
	}
	if fb := mcp.call(t, 2, "initialize", map[string]any{"protocolVersion": "1999-01-01"}); fb["protocolVersion"] != "2025-06-18" {
		t.Fatalf("unsupported protocol did not fall back: %v", fb["protocolVersion"])
	}
	if pong := mcp.call(t, 3, "ping", nil); pong == nil {
		t.Fatal("ping returned nil result")
	}
	listRes := mcp.call(t, 4, "tools/list", nil)
	tools, _ := listRes["tools"].([]any)
	names := map[string]bool{}
	for _, tt := range tools {
		tm, _ := tt.(map[string]any)
		n, _ := tm["name"].(string)
		names[n] = true
	}
	for _, want := range []string{"context_read", "context_search", "context_status", "context_compress"} {
		if !names[want] {
			t.Fatalf("tools/list missing %s: %v", want, names)
		}
	}
	// Unknown method returns a JSON-RPC error through the raw channel.
	respErr, err := mcp.rawCall(t, map[string]any{"jsonrpc": "2.0", "id": 99, "method": "no/such"})
	if err != nil || respErr["error"] == nil {
		t.Fatalf("unknown method: resp=%v err=%v", respErr, err)
	}

	statusText, isErr := mcp.tool(t, 5, "context_status", map[string]any{})
	if isErr {
		t.Fatalf("context_status error: %s", statusText)
	}
	status := parseStatusText(t, statusText)
	wantStatus(t, status, map[string]any{
		"session": "s1", "model": testModel, "protocol": "anthropic", "tools": true, "storage": "ok",
		"window": float64(4000), "max_output": float64(100), "input_budget": float64(3388),
		"trigger_tokens": float64(2710), "target_tokens": float64(2202),
		"folded_results": float64(2), "active_ranges": float64(0), "plan_version": float64(1),
		"last_applied_folds": float64(2), "over_input_budget": false,
	})

	readText, isErr := mcp.tool(t, 6, "context_read", map[string]any{"ref": refs[0], "offset": 1, "limit": 10})
	if isErr {
		t.Fatalf("context_read error: %s", readText)
	}
	for _, want := range []string{
		"context_read ref=" + refs[0], "lines=1-10 of 50",
		"HEAD-A line 000", "ERROR: failed-A step=2", "row A 005",
		"more lines available: next offset=11 (total=50)",
	} {
		if !strings.Contains(readText, want) {
			t.Fatalf("context_read missing %q in:\n%s", want, readText)
		}
	}
	readMid, isErr := mcp.tool(t, 7, "context_read", map[string]any{"ref": refs[0], "offset": 26, "limit": 4})
	if isErr || !strings.Contains(readMid, "lines=26-29 of 50") || !strings.Contains(readMid, "26: MIDDLE-MARKER-A line 025") {
		t.Fatalf("context_read mid: err=%v text=%s", isErr, readMid)
	}
	readPast, isErr := mcp.tool(t, 8, "context_read", map[string]any{"ref": refs[0], "offset": 100, "limit": 5})
	if isErr || !strings.Contains(readPast, "no lines at offset 100") || !strings.Contains(readPast, "total lines=50") {
		t.Fatalf("context_read past end: err=%v text=%s", isErr, readPast)
	}
	readMissing, isErr := mcp.tool(t, 9, "context_read", map[string]any{"ref": "ctx-0000000000000000"})
	if !isErr || !strings.Contains(readMissing, "not found in this session") {
		t.Fatalf("context_read missing ref: err=%v text=%s", isErr, readMissing)
	}

	searchText, isErr := mcp.tool(t, 10, "context_search", map[string]any{"query": "MIDDLE-MARKER-A"})
	if isErr || !strings.Contains(searchText, "hits=1") || !strings.Contains(searchText, refs[0]) || !strings.Contains(searchText, "line=26") {
		t.Fatalf("context_search hit: err=%v text=%s", isErr, searchText)
	}
	searchByRef, isErr := mcp.tool(t, 11, "context_search", map[string]any{"query": "failed-B", "ref": refs[0]})
	if isErr || !strings.Contains(searchByRef, "hits=0") || !strings.Contains(searchByRef, "No matches") {
		t.Fatalf("context_search scoped by ref: err=%v text=%s", isErr, searchByRef)
	}
	searchMiss, isErr := mcp.tool(t, 12, "context_search", map[string]any{"query": "never-present-token"})
	if isErr || !strings.Contains(searchMiss, "hits=0") {
		t.Fatalf("context_search miss: err=%v text=%s", isErr, searchMiss)
	}
	if text, isErr := mcp.tool(t, 13, "context_search", map[string]any{"query": ""}); !isErr || !strings.Contains(text, "requires a non-empty query") {
		t.Fatalf("context_search empty query: err=%v text=%s", isErr, text)
	}
	if text, isErr := mcp.tool(t, 14, "context_read", map[string]any{"ref": refs[1], "offset": 26, "limit": 1}); isErr || !strings.Contains(text, "26: MIDDLE-MARKER-B line 025") {
		t.Fatalf("context_read B: err=%v text=%s", isErr, text)
	}

	// Recovery tokens accumulate after MCP reads and are metered on the next
	// main request.
	statusAfterRead := parseStatusText(t, func() string { s, _ := mcp.tool(t, 15, "context_status", map[string]any{}); return s }())
	if pending := statusAfterRead["recovery_tokens_pending"].(float64); pending <= 0 {
		t.Fatalf("recovery_tokens_pending=%v want >0", pending)
	}

	// ---- Request 2: same original history, reused plan (no new folds), recovery metered.
	start2 := time.Now()
	time.Sleep(5 * time.Millisecond)
	resp, _ = doRequest(t, nil, http.MethodPost, msgURL, body, map[string]string{"x-request-id": "req-2"})
	if resp.StatusCode != http.StatusOK || up.count() != 2 {
		t.Fatalf("second request status=%d count=%d", resp.StatusCode, up.count())
	}
	end2 := time.Now().Add(time.Second)
	refs2 := refsIn(up.last().Body)
	if strings.Join(refs2, ",") != strings.Join(refs, ",") {
		t.Fatalf("reused refs changed: %v vs %v", refs2, refs)
	}
	if c := e.store.countContents("s1"); c != 2 {
		t.Fatalf("content count after second request=%d want 2", c)
	}
	pl, err := e.store.loadPlan("s1", rt.planKey, rt.planKey)
	if err != nil || pl.Version != 1 || len(pl.Entries) != 2 {
		t.Fatalf("plan after second request: version=%d entries=%d err=%v", pl.Version, len(pl.Entries), err)
	}
	reading2 := waitUsage(t, e, usageQueryFor("s1", "prov1", start2, end2), 1050, 40)
	if reading2.Recovery <= 0 {
		t.Fatalf("recovery=%d want >0 after MCP reads", reading2.Recovery)
	}
	if reading2.Input != 1050 || reading2.Output != 40 {
		t.Fatalf("usage2 input=%d output=%d", reading2.Input, reading2.Output)
	}
	if n := usageRowCount(t, e, "s1"); n != 2 {
		t.Fatalf("usage rows=%d want 2", n)
	}
	// Duplicate request id is metered once (idempotent retry).
	resp, _ = doRequest(t, nil, http.MethodPost, msgURL, body, map[string]string{"x-request-id": "req-2"})
	if resp.StatusCode != http.StatusOK || up.count() != 3 {
		t.Fatalf("third request status=%d count=%d", resp.StatusCode, up.count())
	}
	if n := usageRowCount(t, e, "s1"); n != 2 {
		t.Fatalf("duplicate request id created extra usage row: %d", n)
	}
	if refs3 := refsIn(up.last().Body); strings.Join(refs3, ",") != strings.Join(refs, ",") {
		t.Fatalf("third request refs changed: %v", refs3)
	}

	// ---- Active range summary via context_compress.
	compressText, isErr := mcp.tool(t, 16, "context_compress", map[string]any{
		"refs":    []string{refs[0], refs[1]},
		"summary": "SUMMARY-MARKER: outputs A and B were combined; keep decision X.",
	})
	if isErr || !strings.Contains(compressText, "context_compress ok") || !strings.Contains(compressText, "range=rng-") {
		t.Fatalf("context_compress: err=%v text=%s", isErr, compressText)
	}
	statusAfterCompress := parseStatusText(t, func() string { s, _ := mcp.tool(t, 17, "context_status", map[string]any{}); return s }())
	wantStatus(t, statusAfterCompress, map[string]any{"plan_version": float64(2), "active_ranges": float64(1)})
	pl, err = e.store.loadPlan("s1", rt.planKey, rt.planKey)
	if err != nil || pl.Version != 2 || len(pl.Ranges) != 1 || strings.Join(pl.Ranges[0].Refs, ",") != strings.Join(refs, ",") {
		t.Fatalf("plan after compress: %+v err=%v", pl, err)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"overlap", map[string]any{"refs": []string{refs[1], refs[0]}, "summary": "again"}, "overlaps active range"},
		{"too few", map[string]any{"start_ref": refs[0], "end_ref": refs[0], "summary": "one"}, "at least two"},
		{"empty summary", map[string]any{"refs": []string{refs[0], refs[1]}}, "non-empty summary"},
		{"unknown ref", map[string]any{"refs": []string{refs[0], "ctx-1111"}, "summary": "x"}, "not found in current folded history"},
		{"only start", map[string]any{"start_ref": refs[0], "summary": "x"}, "both start_ref and end_ref"},
	} {
		text, isErr := mcp.tool(t, 18, "context_compress", tc.args)
		if !isErr || !strings.Contains(text, tc.want) {
			t.Fatalf("context_compress %s: err=%v text=%s", tc.name, isErr, text)
		}
	}
	if text, isErr := mcp.tool(t, 19, "no_such_tool", map[string]any{}); !isErr || !strings.Contains(text, "unknown context tool") {
		t.Fatalf("unknown tool: err=%v text=%s", isErr, text)
	}

	// ---- Request 4: range summary applies; originals stay readable by ref.
	doRequest(t, nil, http.MethodPost, msgURL, body, map[string]string{"x-request-id": "req-4"})
	if up.count() != 4 {
		t.Fatalf("upstream count=%d want 4", up.count())
	}
	sent4 := up.last().Body
	if !strings.Contains(string(sent4), "SUMMARY-MARKER: outputs A and B") || !strings.Contains(string(sent4), "Historical summary compiled by the agent") {
		t.Fatalf("range summary not applied: %s", sent4)
	}
	if strings.Contains(string(sent4), "Older tool output folded into ref="+refs[0]) || strings.Contains(string(sent4), "Older tool output folded into ref="+refs[1]) {
		t.Fatalf("pre-range summaries still present")
	}
	if got := toolResultContent(t, sent4, "call_b-1"); !strings.Contains(got, "Historical data folded into range summary id=rng-") {
		t.Fatalf("second range entry not pointer: %s", got)
	}
	if got := toolResultContent(t, sent4, "call_c-1"); got != longToolText("C", 50) {
		t.Fatalf("recent batch C modified after range compress")
	}
	readAfterRange, isErr := mcp.tool(t, 20, "context_read", map[string]any{"ref": refs[0], "offset": 26, "limit": 2})
	if isErr || !strings.Contains(readAfterRange, "MIDDLE-MARKER-A line 025") {
		t.Fatalf("originals unreadable after range compress: err=%v text=%s", isErr, readAfterRange)
	}
	// Over-budget status remains false because two old batches stay folded.
	status4 := parseStatusText(t, func() string { s, _ := mcp.tool(t, 21, "context_status", map[string]any{}); return s }())
	wantStatus(t, status4, map[string]any{"over_input_budget": false, "active_ranges": float64(1), "plan_version": float64(2)})
}

func parseStatusText(t *testing.T, text string) map[string]any {
	t.Helper()
	idx := strings.Index(text, "{")
	if idx < 0 {
		t.Fatalf("context_status has no JSON: %s", text)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(text[idx:])), &m); err != nil {
		t.Fatalf("parse context_status JSON: %v\n%s", err, text)
	}
	return m
}

func wantStatus(t *testing.T, got map[string]any, want map[string]any) {
	t.Helper()
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("status[%s]=%v want %v (all=%v)", k, got[k], v, got)
		}
	}
}

func usageRowCount(t *testing.T, e *Engine, session string) int {
	t.Helper()
	var n int
	if err := e.store.db.QueryRow(`SELECT COUNT(*) FROM usage WHERE session_id=?`, session).Scan(&n); err != nil {
		t.Fatalf("count usage: %v", err)
	}
	return n
}

func TestSessionIsolationAndRouteRevocation(t *testing.T) {
	ctx := contextWithTimeout(t)
	e := newTestEngine(t, "", 0)
	up := newUpstream(t, writeAnthropicOK)
	open := func(session string) (*Route, string) {
		rt, err := e.OpenRoute(ctx, RouteOptions{SessionID: session, ProviderID: "prov-" + session, Agent: "claude", Protocol: "anthropic", Model: testModel, Tools: true})
		if err != nil {
			t.Fatalf("OpenRoute %s: %v", session, err)
		}
		base, err := rt.BindURL(up.srv.URL, "anthropic")
		if err != nil {
			t.Fatalf("BindURL %s: %v", session, err)
		}
		return rt, base
	}
	rt1, base1 := open("s1")
	rt2, base2 := open("s2")
	body := anthropicBody("first prompt", testModel, fourLargeBatches())
	doRequest(t, nil, http.MethodPost, base1+"/v1/messages", body, map[string]string{"x-request-id": "iso-1"})
	refs := refsIn(up.last().Body)
	if len(refs) != 2 {
		t.Fatalf("refs=%d", len(refs))
	}
	// Give session 2 its own folded history so compress ref checks are exercised.
	s2Body := anthropicBody("second session prompt", testModel, []anthBatch{
		{id: "call_x", texts: []string{longToolText("X", 50)}},
		{id: "call_y", texts: []string{longToolText("Y", 50)}},
		{id: "call_z", texts: []string{longToolText("Z", 50)}},
		{id: "call_w", texts: []string{longToolText("W", 50)}},
	})
	doRequest(t, nil, http.MethodPost, base2+"/v1/messages", s2Body, map[string]string{"x-request-id": "iso-s2"})
	s2Refs := refsIn(up.last().Body)
	if len(s2Refs) != 2 {
		t.Fatalf("s2 refs=%d", len(s2Refs))
	}
	if s2Refs[0] == refs[0] {
		t.Fatalf("ref ids collided across sessions: %s", s2Refs[0])
	}
	mcp1 := openMCPClient(t, rt1)
	mcp2 := openMCPClient(t, rt2)
	// Session 2 cannot read or search session 1 data.
	text, isErr := mcp2.tool(t, 1, "context_read", map[string]any{"ref": refs[0]})
	if !isErr || !strings.Contains(text, "not found in this session") {
		t.Fatalf("cross-session read: err=%v text=%s", isErr, text)
	}
	text, isErr = mcp2.tool(t, 2, "context_search", map[string]any{"query": "MIDDLE-MARKER-A"})
	if isErr || !strings.Contains(text, "hits=0") {
		t.Fatalf("cross-session search: err=%v text=%s", isErr, text)
	}
	text, isErr = mcp2.tool(t, 3, "context_compress", map[string]any{"refs": refs, "summary": "steal"})
	if !isErr || !strings.Contains(text, "not found in current folded history") {
		t.Fatalf("cross-session compress: err=%v text=%s", isErr, text)
	}
	// Session 1 can still read.
	if text, isErr := mcp1.tool(t, 1, "context_read", map[string]any{"ref": refs[0], "offset": 26, "limit": 1}); isErr || !strings.Contains(text, "MIDDLE-MARKER-A line 025") {
		t.Fatalf("session1 read: err=%v text=%s", isErr, text)
	}

	// Token/protocol/authority/path enforcement on the loopback listener.
	u, _ := url.Parse(base1)
	upHost := strings.TrimPrefix(up.srv.URL, "http://")
	badToken := strings.Replace(u.Path, "/ctx/"+rt1.token+"/", "/ctx/"+strings.Repeat("ab", 32)+"/", 1)
	resp, _ := doRequest(t, nil, http.MethodPost, u.Scheme+"://"+u.Host+badToken+"/v1/messages", body, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unknown token status=%d", resp.StatusCode)
	}
	badProto := strings.Replace(u.Path, "/anthropic/", "/google/", 1)
	resp, _ = doRequest(t, nil, http.MethodPost, u.Scheme+"://"+u.Host+badProto+"/v1/messages", body, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("protocol mismatch status=%d", resp.StatusCode)
	}
	badAuth := strings.Replace(u.Path, "/http/"+upHost, "/http/127.0.0.1:1", 1)
	resp, _ = doRequest(t, nil, http.MethodPost, u.Scheme+"://"+u.Host+badAuth+"/v1/messages", body, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("authority mismatch status=%d", resp.StatusCode)
	}
	rec := httptest.NewRecorder()
	trav := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/ctx/"+rt1.token+"/anthropic/http/"+upHost+"/../secret", strings.NewReader("{}"))
	e.serveHTTP(rec, trav)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("path traversal status=%d body=%s", rec.Code, rec.Body.String())
	}
	if up.count() != 2 {
		t.Fatalf("rejected requests reached upstream: count=%d", up.count())
	}

	// Closing a route revokes its token and MCP socket; the other route stays.
	e.CloseRoute("s1")
	resp, _ = doRequest(t, nil, http.MethodPost, base1+"/v1/messages", body, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("revoked token status=%d", resp.StatusCode)
	}
	if rt1.MCPServer() != nil {
		t.Fatalf("closed route returned an MCP server")
	}
	// Session 2 unaffected by closing session 1.
	doRequest(t, nil, http.MethodPost, base2+"/v1/messages", s2Body, map[string]string{"x-request-id": "iso-2"})
	if refs2 := refsIn(up.last().Body); strings.Join(refs2, ",") != strings.Join(s2Refs, ",") {
		t.Fatalf("session2 refs changed after session1 close: %v vs %v", refs2, s2Refs)
	}
}

func TestPersistenceRestartEditAndBranch(t *testing.T) {
	ctx := contextWithTimeout(t)
	dir := filepath.Join(t.TempDir(), "context")
	e1 := newTestEngine(t, dir, 0)
	up1 := newUpstream(t, writeAnthropicOK)
	open := func(e *Engine, up *upstream) (*Route, string) {
		rt, err := e.OpenRoute(ctx, RouteOptions{SessionID: "s1", ProviderID: "prov1", Agent: "claude", Protocol: "anthropic", Model: testModel, Tools: true})
		if err != nil {
			t.Fatalf("OpenRoute: %v", err)
		}
		base, err := rt.BindURL(up.srv.URL, "anthropic")
		if err != nil {
			t.Fatalf("BindURL: %v", err)
		}
		return rt, base
	}
	rt1, base1 := open(e1, up1)
	body := anthropicBody("first prompt", testModel, fourLargeBatches())
	doRequest(t, nil, http.MethodPost, base1+"/v1/messages", body, map[string]string{"x-request-id": "p-1"})
	refsBefore := refsIn(up1.last().Body)
	if len(refsBefore) != 2 {
		t.Fatalf("refs before restart=%d", len(refsBefore))
	}
	planKey := rt1.planKey
	if err := e1.Close(); err != nil {
		t.Fatalf("close e1: %v", err)
	}

	// Restart: same session reuses stored originals and plan after prefix check.
	e2 := newTestEngine(t, dir, 0)
	up2 := newUpstream(t, writeAnthropicOK)
	rt2, base2 := open(e2, up2)
	doRequest(t, nil, http.MethodPost, base2+"/v1/messages", body, map[string]string{"x-request-id": "p-2"})
	refsAfter := refsIn(up2.last().Body)
	if strings.Join(refsAfter, ",") != strings.Join(refsBefore, ",") {
		t.Fatalf("refs changed after restart: %v vs %v", refsAfter, refsBefore)
	}
	pl, err := e2.store.loadPlan("s1", planKey, planKey)
	if err != nil || pl.Version != 1 || len(pl.Entries) != 2 {
		t.Fatalf("plan after restart: v=%d entries=%d err=%v", pl.Version, len(pl.Entries), err)
	}
	if c := e2.store.countContents("s1"); c != 2 {
		t.Fatalf("contents after restart=%d want 2", c)
	}
	mcp := openMCPClient(t, rt2)
	if text, isErr := mcp.tool(t, 1, "context_read", map[string]any{"ref": refsAfter[0], "offset": 26, "limit": 1}); isErr || !strings.Contains(text, "MIDDLE-MARKER-A line 025") {
		t.Fatalf("read after restart: err=%v text=%s", isErr, text)
	}

	// Edit a folded tool output: matched prefix entry stays, edited entry gets a
	// fresh fold and the plan advances.
	editedBatches := fourLargeBatches()
	editedBatches[1].texts[0] = longToolText("B-EDITED", 100)
	editedBody := anthropicBody("first prompt", testModel, editedBatches)
	doRequest(t, nil, http.MethodPost, base2+"/v1/messages", editedBody, map[string]string{"x-request-id": "p-3"})
	sentEdit := up2.last().Body
	refsEdit := refsIn(sentEdit)
	if len(refsEdit) != 2 {
		t.Fatalf("edited refs=%d", len(refsEdit))
	}
	if refsEdit[0] != refsAfter[0] {
		t.Fatalf("matched entry A not reused: %s vs %s", refsEdit[0], refsAfter[0])
	}
	if refsEdit[1] == refsAfter[1] {
		t.Fatalf("edited entry B reused old ref %s", refsAfter[1])
	}
	if got := toolResultContent(t, sentEdit, "call_b-1"); !strings.Contains(got, "failed-B-EDITED") && !strings.Contains(got, "HEAD-B-EDITED") {
		t.Fatalf("edited B summary unexpected: %s", got)
	}
	if strings.Contains(string(sentEdit), "MIDDLE-MARKER-B-EDITED") {
		t.Fatalf("edited B not folded")
	}
	pl, err = e2.store.loadPlan("s1", planKey, planKey)
	if err != nil || pl.Version != 2 || len(pl.Entries) != 2 {
		t.Fatalf("plan after edit: v=%d entries=%d err=%v", pl.Version, len(pl.Entries), err)
	}
	if c := e2.store.countContents("s1"); c != 3 {
		t.Fatalf("contents after edit=%d want 3", c)
	}
	// Old B original remains recoverable.
	if text, isErr := mcp.tool(t, 2, "context_read", map[string]any{"ref": refsAfter[1], "offset": 26, "limit": 1}); isErr || !strings.Contains(text, "MIDDLE-MARKER-B line 025") {
		t.Fatalf("old B ref unreadable: err=%v text=%s", isErr, text)
	}

	// Fork (changed first user turn) is a different conversation branch with
	// its own plan; the original branch plan is untouched.
	forkBody := anthropicBody("a different task prompt", testModel, fourLargeBatches())
	doRequest(t, nil, http.MethodPost, base2+"/v1/messages", forkBody, map[string]string{"x-request-id": "p-fork"})
	refsFork := refsIn(up2.last().Body)
	if len(refsFork) != 2 {
		t.Fatalf("fork refs=%d", len(refsFork))
	}
	// Same session/call/hash => same content refs, but a separate plan row.
	if refsFork[0] != refsBefore[0] {
		t.Fatalf("expected deterministic ref reuse for identical call content")
	}
	plOrig, err := e2.store.loadPlan("s1", planKey, planKey)
	if err != nil || plOrig.Version != 2 {
		t.Fatalf("original branch plan changed by fork: v=%d err=%v", plOrig.Version, err)
	}
	var planRows int
	if err := e2.store.db.QueryRow(`SELECT COUNT(*) FROM plans WHERE session_id=?`, "s1").Scan(&planRows); err != nil || planRows != 2 {
		t.Fatalf("plan rows=%d err=%v want 2", planRows, err)
	}
}

func TestQuotaExhaustionStopsFolding(t *testing.T) {
	ctx := contextWithTimeout(t)
	e := newTestEngine(t, "", 1024)
	up := newUpstream(t, writeAnthropicOK)
	rt, err := e.OpenRoute(ctx, RouteOptions{SessionID: "s1", ProviderID: "prov1", Agent: "claude", Protocol: "anthropic", Model: testModel, Tools: true})
	if err != nil {
		t.Fatal(err)
	}
	base, err := rt.BindURL(up.srv.URL, "anthropic")
	if err != nil {
		t.Fatal(err)
	}
	body := anthropicBody("first prompt", testModel, fourLargeBatches())
	resp, _ := doRequest(t, nil, http.MethodPost, base+"/v1/messages", body, map[string]string{"x-request-id": "q-1"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if rt.statusSnapshot().Storage != "paused" {
		t.Fatalf("route not paused after quota failure")
	}
	if len(refsIn(up.last().Body)) != 0 {
		t.Fatalf("folded despite quota failure")
	}
	if got := toolResultContent(t, up.last().Body, "call_a-1"); got != longToolText("A", 50) {
		t.Fatalf("original not forwarded on quota failure")
	}
	if c := e.store.countContents("s1"); c != 0 {
		t.Fatalf("contents stored despite quota: %d", c)
	}
	st := rt.statusSnapshot()
	if st.Storage != "paused" || !strings.Contains(st.LastReason, "storage unavailable") {
		t.Fatalf("status after quota: %+v", st)
	}
	// Subsequent requests keep forwarding originals (no partial/half folds).
	doRequest(t, nil, http.MethodPost, base+"/v1/messages", body, map[string]string{"x-request-id": "q-2"})
	if len(refsIn(up.last().Body)) != 0 {
		t.Fatalf("folded on request after quota failure")
	}
	if got := toolResultContent(t, up.last().Body, "call_a-1"); got != longToolText("A", 50) {
		t.Fatalf("original changed after quota failure")
	}
}

func TestUnknownModelObservesOnly(t *testing.T) {
	ctx := contextWithTimeout(t)
	e := New(Options{Dir: filepath.Join(t.TempDir(), "context"), Exe: "/bin/true", Models: map[string]int{}})
	t.Cleanup(func() { _ = e.Close() })
	up := newUpstream(t, writeAnthropicOK)
	rt, err := e.OpenRoute(ctx, RouteOptions{SessionID: "s1", ProviderID: "prov1", Agent: "claude", Protocol: "anthropic", Tools: true})
	if err != nil {
		t.Fatal(err)
	}
	base, err := rt.BindURL(up.srv.URL, "anthropic")
	if err != nil {
		t.Fatal(err)
	}
	body := anthropicBody("first prompt", "mystery-model-x", fourLargeBatches())
	resp, _ := doRequest(t, nil, http.MethodPost, base+"/v1/messages", body, map[string]string{"x-request-id": "u-1"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if got := up.last().Body; string(got) != string(body) {
		t.Fatalf("unknown model body was rewritten")
	}
	st := rt.statusSnapshot()
	if st.LastReason != "unknown model window; observe only" || st.Window != 0 || st.FoldedResults != 0 {
		t.Fatalf("status=%+v", st)
	}
	if c := e.store.countContents("s1"); c != 0 {
		t.Fatalf("contents stored for unknown model: %d", c)
	}
	reading := waitUsage(t, e, usageQueryFor("s1", "prov1", time.Now().Add(-time.Minute), time.Now().Add(time.Second)), 1050, 40)
	if reading.Input != 1050 || reading.Output != 40 {
		t.Fatalf("observe-only request not metered: %+v", reading)
	}
}

func TestAuxiliaryRequestBypassesFoldingState(t *testing.T) {
	ctx := contextWithTimeout(t)
	e := newTestEngine(t, "", 0)
	up := newUpstream(t, writeAnthropicOK)
	rt, err := e.OpenRoute(ctx, RouteOptions{SessionID: "s1", ProviderID: "prov1", Agent: "claude", Protocol: "anthropic", Model: testModel, Tools: true})
	if err != nil {
		t.Fatal(err)
	}
	base, err := rt.BindURL(up.srv.URL, "anthropic")
	if err != nil {
		t.Fatal(err)
	}
	body := anthropicBody("first prompt", testModel, fourLargeBatches())
	doRequest(t, nil, http.MethodPost, base+"/v1/messages", body, map[string]string{"x-request-id": "m-1"})
	refs := refsIn(up.last().Body)
	if len(refs) != 2 {
		t.Fatalf("main request refs=%d", len(refs))
	}
	turnsBefore := rt.turn

	// Worker model request is auxiliary: forwarded byte-identical, no state change.
	workerBody := anthropicBody("worker prompt", "gpt-worker", fourLargeBatches())
	resp, _ := doRequest(t, nil, http.MethodPost, base+"/v1/messages", workerBody, map[string]string{"x-request-id": "w-1"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("worker status=%d", resp.StatusCode)
	}
	if got := up.last().Body; string(got) != string(workerBody) {
		t.Fatalf("worker request body was rewritten")
	}
	if rt.turn != turnsBefore {
		t.Fatalf("worker request changed turn %d -> %d", turnsBefore, rt.turn)
	}
	if c := e.store.countContents("s1"); c != 2 {
		t.Fatalf("worker request stored contents: %d", c)
	}
	if reading := waitUsage(t, e, usageQueryFor("s1", "prov1", time.Now().Add(-time.Minute), time.Now().Add(time.Second)), 1050, 40); reading.Input != 1050 {
		t.Fatalf("usage=%+v", reading)
	}
	// Worker usage row exists with main=0 but is excluded from Usage().
	if mainFlag := waitUsageRowMain(t, e, "w-1"); mainFlag != 0 {
		t.Fatalf("worker usage row main=%d", mainFlag)
	}
	// Next main request still reuses the same plan and refs.
	doRequest(t, nil, http.MethodPost, base+"/v1/messages", body, map[string]string{"x-request-id": "m-2"})
	if refs2 := refsIn(up.last().Body); strings.Join(refs2, ",") != strings.Join(refs, ",") {
		t.Fatalf("main refs changed after worker request: %v", refs2)
	}
}

func TestNonPOSTPassthroughAndRedirectNotFollowed(t *testing.T) {
	ctx := contextWithTimeout(t)
	e := newTestEngine(t, "", 0)
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if r.Method == http.MethodGet {
			w.Header().Set("X-Upstream-Test", "yes")
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"m1"}]}`)
			return
		}
		http.Redirect(w, r, "http://127.0.0.1:1/must-not-follow", http.StatusFound)
	})
	rt, err := e.OpenRoute(ctx, RouteOptions{SessionID: "s1", ProviderID: "prov1", Agent: "claude", Protocol: "anthropic", Model: testModel, Tools: true})
	if err != nil {
		t.Fatal(err)
	}
	base, err := rt.BindURL(up.srv.URL, "anthropic")
	if err != nil {
		t.Fatal(err)
	}
	resp, out := doRequest(t, nil, http.MethodGet, base+"/v1/models", nil, nil)
	if resp.StatusCode != 200 || string(out) != `{"data":[{"id":"m1"}]}` || resp.Header.Get("X-Upstream-Test") != "yes" {
		t.Fatalf("raw GET status=%d body=%s hdr=%s", resp.StatusCode, out, resp.Header.Get("X-Upstream-Test"))
	}
	if n := usageRowCount(t, e, "s1"); n != 0 {
		t.Fatalf("raw GET created usage rows: %d", n)
	}

	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	body := anthropicBody("first prompt", testModel, fourLargeBatches())
	resp, _ = doRequest(t, client, http.MethodPost, base+"/v1/messages", body, nil)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("redirect followed: status=%d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "http://127.0.0.1:1/must-not-follow" {
		t.Fatalf("location=%q", loc)
	}
	if up.count() != 2 {
		t.Fatalf("upstream count=%d want 2", up.count())
	}

	// Unparsable JSON is forwarded unchanged and never folded.
	bad := []byte(`{"model":"test-model","max_tokens":100`)
	resp, _ = doRequest(t, client, http.MethodPost, base+"/v1/messages", bad, map[string]string{"x-request-id": "bad-1"})
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("bad body status=%d", resp.StatusCode)
	}
	if got := up.last().Body; string(got) != string(bad) {
		t.Fatalf("unparsable body modified")
	}
	if st := rt.statusSnapshot(); st.LastReason != "unparsable request" {
		t.Fatalf("unparsable status reason=%q", st.LastReason)
	}
}

func TestBindURLProtocolsAndBasePath(t *testing.T) {
	ctx := contextWithTimeout(t)
	e := newTestEngine(t, "", 0)
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ok":true,"path":%q}`, r.URL.Path)
	})
	rt, err := e.OpenRoute(ctx, RouteOptions{SessionID: "s1", ProviderID: "prov1", Agent: "claude", Protocol: "anthropic", Model: testModel, Tools: true})
	if err != nil {
		t.Fatal(err)
	}
	// Upstream with a base path restricts the proxy to that prefix.
	base, err := rt.BindURL(up.srv.URL+"/api", "anthropic")
	if err != nil {
		t.Fatal(err)
	}
	resp, out := doRequest(t, nil, http.MethodGet, base+"/v1/models", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(out), `"/api/v1/models"`) {
		t.Fatalf("base path GET status=%d body=%s", resp.StatusCode, out)
	}
	u, _ := url.Parse(base)
	upHost := strings.TrimPrefix(up.srv.URL, "http://")
	wrongPrefix := strings.Replace(u.Path, "/http/"+upHost+"/api", "/http/"+upHost+"/other", 1)
	resp, _ = doRequest(t, nil, http.MethodGet, u.Scheme+"://"+u.Host+wrongPrefix+"/v1/models", nil, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("path outside base path status=%d", resp.StatusCode)
	}
	// Invalid targets are rejected.
	if _, err := rt.BindURL("ftp://example.com", "anthropic"); err == nil {
		t.Fatal("expected BindURL to reject ftp scheme")
	}
	if _, err := rt.BindURL("http://example.com", "bogus"); err == nil {
		t.Fatal("expected BindURL to reject unknown protocol")
	}
	// Auto protocol marker routes per request.
	baseAuto, err := rt.BindURL(up.srv.URL, "")
	if err != nil {
		t.Fatalf("BindURL auto: %v", err)
	}
	resp, out = doRequest(t, nil, http.MethodGet, baseAuto+"/v1/models", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(out), `"/v1/models"`) {
		t.Fatalf("auto GET status=%d body=%s", resp.StatusCode, out)
	}
}
