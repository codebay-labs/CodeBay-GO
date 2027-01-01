package contextengine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

const testModel = "test-model"

func newTestEngine(t *testing.T, dir string, maxBytes int64) *Engine {
	t.Helper()
	if dir == "" {
		dir = filepath.Join(t.TempDir(), "context")
	}
	e := New(Options{
		Dir:      dir,
		Exe:      "/bin/true",
		MaxBytes: maxBytes,
		Models:   map[string]int{testModel: 4000},
	})
	// Offline fixtures must not inherit the workstation's real proxy or
	// contact official hosts when they inject a fake public dialer.
	e.officialProxy = nil
	t.Cleanup(func() { _ = e.Close() })
	return e
}

type upstream struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []upstreamReq
}

type upstreamReq struct {
	Method string
	Path   string
	Header http.Header
	Body   []byte
}

func newUpstream(t *testing.T, h func(w http.ResponseWriter, r *http.Request, body []byte)) *upstream {
	t.Helper()
	u := &upstream{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		u.reqs = append(u.reqs, upstreamReq{Method: r.Method, Path: r.URL.RequestURI(), Header: r.Header.Clone(), Body: body})
		u.mu.Unlock()
		h(w, r, body)
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *upstream) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.reqs)
}

func (u *upstream) last() upstreamReq {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.reqs) == 0 {
		return upstreamReq{}
	}
	return u.reqs[len(u.reqs)-1]
}

func (u *upstream) all() []upstreamReq {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]upstreamReq, len(u.reqs))
	copy(out, u.reqs)
	return out
}

func anthropicResponse(contentType string, usage string) []byte {
	return []byte(fmt.Sprintf(`{"id":"msg_1","type":"message","role":"assistant","model":"%s","content":[{"type":"text","text":"ok"}],"usage":%s}`, testModel, usage))
}

func writeAnthropicOK(w http.ResponseWriter, _ *http.Request, _ []byte) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(anthropicResponse("application/json", `{"input_tokens":900,"cache_read_input_tokens":100,"cache_creation_input_tokens":50,"output_tokens":40}`))
}

func doRequest(t *testing.T, client *http.Client, method, url string, body []byte, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp, out
}

// longToolText builds deterministic tool output with markers in the head,
// middle, error and tail regions.
func longToolText(tag string, lines int) string {
	var b strings.Builder
	for i := 0; i < lines; i++ {
		switch {
		case i == 0:
			fmt.Fprintf(&b, "HEAD-%s line %03d %s\n", tag, i, strings.Repeat("h", 40))
		case i == 2:
			fmt.Fprintf(&b, "ERROR: failed-%s step=%d %s\n", tag, i, strings.Repeat("e", 30))
		case i == lines/2:
			fmt.Fprintf(&b, "MIDDLE-MARKER-%s line %03d\n", tag, i)
		case i == lines-1:
			fmt.Fprintf(&b, "TAIL-%s line %03d %s\n", tag, i, strings.Repeat("t", 40))
		default:
			fmt.Fprintf(&b, "row %s %03d %s\n", tag, i, strings.Repeat("d", 40))
		}
	}
	return b.String()
}

type anthBatch struct {
	id         string // call id prefix; call ids are id+"-1", id+"-2", ...
	texts      []string
	extraPart  bool // append a non-tool_result system-reminder text block
	missing    bool // omit the tool_result for the last call
	outOfOrder bool
	isError    bool
}

// anthropicBody renders a full Anthropic Messages request with the given tool
// batches followed by a final continue message. firstUser identifies the
// conversation branch.
func anthropicBody(firstUser string, model string, batches []anthBatch) []byte {
	msgs := []any{
		map[string]any{"role": "user", "content": firstUser},
	}
	for _, b := range batches {
		uses := []any{}
		results := []any{}
		for i, text := range b.texts {
			callID := fmt.Sprintf("%s-%d", b.id, i+1)
			uses = append(uses, map[string]any{"type": "tool_use", "id": callID, "name": "run", "input": map[string]any{"cmd": "x"}})
			if b.missing && i == len(b.texts)-1 {
				continue
			}
			res := map[string]any{"type": "tool_result", "tool_use_id": callID, "content": text}
			if b.isError {
				res["is_error"] = true
			}
			results = append(results, res)
		}
		msgs = append(msgs, map[string]any{"role": "assistant", "content": uses})
		content := results
		if b.extraPart {
			content = append([]any{map[string]any{"type": "text", "text": "system-reminder: keep going"}}, content...)
		}
		if b.outOfOrder && len(content) > 1 {
			content[0], content[len(content)-1] = content[len(content)-1], content[0]
		}
		msgs = append(msgs, map[string]any{"role": "user", "content": content})
	}
	msgs = append(msgs, map[string]any{"role": "user", "content": "please continue"})
	body := map[string]any{
		"model":      model,
		"max_tokens": 100,
		"system":     "You are a test assistant.",
		"messages":   msgs,
	}
	raw, _ := json.Marshal(body)
	return raw
}

func fourLargeBatches() []anthBatch {
	return []anthBatch{
		{id: "call_a", texts: []string{longToolText("A", 50)}},
		{id: "call_b", texts: []string{longToolText("B", 50)}},
		{id: "call_c", texts: []string{longToolText("C", 50)}},
		{id: "call_d", texts: []string{longToolText("D", 50)}},
	}
}

var refPattern = regexp.MustCompile(`ref="?(ctx-[0-9a-f]+)"?`)

func refsIn(body []byte) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range refPattern.FindAllSubmatch(body, -1) {
		ref := string(m[1])
		if !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}
	return out
}

func openMCPClient(t *testing.T, rt *Route) *mcpClient {
	t.Helper()
	srv := rt.MCPServer()
	if srv == nil {
		t.Fatal("MCPServer returned nil")
	}
	args, _ := srv["args"].([]string)
	if len(args) != 2 || args[0] != "--context-mcp" {
		t.Fatalf("unexpected MCP args: %#v", srv["args"])
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go ServeMCP(args[1], inR, outW)
	c := &mcpClient{w: bufio.NewWriter(inW), r: bufio.NewReader(outR)}
	t.Cleanup(func() {
		_ = inW.Close()
		_ = inR.Close()
		_ = outR.Close()
		_ = outW.Close()
	})
	return c
}

type mcpClient struct {
	w *bufio.Writer
	r *bufio.Reader
}

func (c *mcpClient) rawCall(t *testing.T, payload any) (map[string]any, error) {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal mcp: %v", err)
	}
	type result struct {
		resp map[string]any
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		if _, err := c.w.Write(append(b, '\n')); err != nil {
			ch <- result{err: err}
			return
		}
		if err := c.w.Flush(); err != nil {
			ch <- result{err: err}
			return
		}
		line, err := c.r.ReadBytes('\n')
		if err != nil {
			ch <- result{err: err}
			return
		}
		var resp map[string]any
		if err := json.Unmarshal(line, &resp); err != nil {
			ch <- result{err: err}
			return
		}
		ch <- result{resp: resp}
	}()
	select {
	case r := <-ch:
		return r.resp, r.err
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for MCP response")
		return nil, nil
	}
}

func (c *mcpClient) call(t *testing.T, id int, method string, params any) map[string]any {
	t.Helper()
	payload := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		payload["params"] = params
	}
	resp, err := c.rawCall(t, payload)
	if err != nil {
		t.Fatalf("mcp %s: %v", method, err)
	}
	if e, ok := resp["error"]; ok {
		t.Fatalf("mcp %s error: %v", method, e)
	}
	res, _ := resp["result"].(map[string]any)
	return res
}

func (c *mcpClient) tool(t *testing.T, id int, name string, args map[string]any) (string, bool) {
	t.Helper()
	res := c.call(t, id, "tools/call", map[string]any{"name": name, "arguments": args})
	if res == nil {
		t.Fatalf("tool %s returned nil result", name)
	}
	isErr, _ := res["isError"].(bool)
	content, _ := res["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("tool %s returned no content", name)
	}
	first, _ := content[0].(map[string]any)
	text, _ := first["text"].(string)
	return text, isErr
}

func parseAnthropicBody(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("parse forwarded body: %v", err)
	}
	return m
}

func toolResultContent(t *testing.T, body []byte, callID string) string {
	t.Helper()
	m := parseAnthropicBody(t, body)
	msgs, _ := m["messages"].([]any)
	for _, mm := range msgs {
		msg, _ := mm.(map[string]any)
		content, _ := msg["content"].([]any)
		for _, cb := range content {
			blk, _ := cb.(map[string]any)
			if blk["type"] == "tool_result" && blk["tool_use_id"] == callID {
				s, _ := blk["content"].(string)
				return s
			}
		}
	}
	t.Fatalf("tool_result %s not found", callID)
	return ""
}

func proxyConnect(t *testing.T, addr string, hostport string, authUser, authPass string) (net.Conn, *bufio.Reader, string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial mitm: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	target := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n", hostport, hostport)
	if authUser != "" || authPass != "" {
		token := base64.StdEncoding.EncodeToString([]byte(authUser + ":" + authPass))
		target += "Proxy-Authorization: Basic " + token + "\r\n"
	}
	target += "\r\n"
	if _, err := io.WriteString(conn, target); err != nil {
		conn.Close()
		t.Fatalf("write CONNECT: %v", err)
	}
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	if err != nil {
		conn.Close()
		t.Fatalf("read CONNECT status: %v", err)
	}
	for {
		h, err := br.ReadString('\n')
		if err != nil {
			conn.Close()
			t.Fatalf("read CONNECT headers: %v", err)
		}
		if strings.TrimSpace(h) == "" {
			break
		}
	}
	return conn, br, strings.TrimSpace(line)
}

func usageQueryFor(session, provider string, start, end time.Time) UsageQuery {
	return UsageQuery{SessionID: session, ProviderID: provider, Start: start.UnixMilli(), End: end.UnixMilli()}
}

func contextWithTimeout(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// waitUsage polls until the async usage write after a streamed response lands.
func waitUsage(t *testing.T, e *Engine, q UsageQuery, wantIn, wantOut uint64) Reading {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var last Reading
	for {
		last = e.Usage(context.Background(), q)
		if last.Input == wantIn && last.Output == wantOut {
			return last
		}
		if time.Now().After(deadline) {
			t.Fatalf("usage=%+v want input=%d output=%d", last, wantIn, wantOut)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitUsageRowMain polls for an async usage insert and returns its main flag.
func waitUsageRowMain(t *testing.T, e *Engine, requestID string) int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var mainFlag int
		err := e.store.db.QueryRow(`SELECT main FROM usage WHERE request_id=?`, requestID).Scan(&mainFlag)
		if err == nil {
			return mainFlag
		}
		if time.Now().After(deadline) {
			t.Fatalf("usage row for %s missing: %v", requestID, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
