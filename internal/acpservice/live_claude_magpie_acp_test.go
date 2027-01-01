package acpservice_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/contextengine"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/testfixture/channelcontext"
)

const claudeSmokeFact = "CODEBAY-CLAUDE-ALPHA"

type claudeSmokeEvent struct {
	kind    string
	payload any
}

func containsClaudePrompt(v any, expected string) bool {
	switch x := v.(type) {
	case string:
		return strings.Contains(x, expected)
	case []any:
		for _, i := range x {
			if containsClaudePrompt(i, expected) {
				return true
			}
		}
	case map[string]any:
		for _, i := range x {
			if containsClaudePrompt(i, expected) {
				return true
			}
		}
	}
	return false
}

// Claude SDK can split a single prompt across ordered text/cache blocks.
// Verify the original production prompt in the logical user message, not one
// JSON field. Treat a lost/reordered span as a failure.
func exactClaudeOriginal(raw json.RawMessage, expected string) (matched, joined, boundaryTrimmed bool, blocks int) {
	if expected == "" {
		return true, false, false, 0
	}
	var messages []struct {
		Role    string
		Content json.RawMessage
	}
	if json.Unmarshal(raw, &messages) != nil {
		return false, false, false, 0
	}
	for _, m := range messages {
		if m.Role != "user" {
			continue
		}
		var single string
		if json.Unmarshal(m.Content, &single) == nil {
			if strings.Contains(single, expected) {
				return true, false, false, 1
			}
			if trimmed := strings.TrimSpace(expected); trimmed != "" && strings.Contains(single, trimmed) {
				return true, false, true, 1
			}
			continue
		}
		var textBlocks []struct{ Type, Text string }
		if json.Unmarshal(m.Content, &textBlocks) != nil {
			continue
		}
		var pieces []string
		for _, block := range textBlocks {
			if block.Type == "text" {
				pieces = append(pieces, block.Text)
			}
		}
		blocks = max(blocks, len(pieces))
		for _, piece := range pieces {
			if strings.Contains(piece, expected) {
				return true, false, false, len(pieces)
			}
		}
		full := strings.Join(pieces, "")
		if strings.Contains(full, expected) {
			return true, true, false, len(pieces)
		}
		// Claude's warm SDK turn removes outer whitespace. Require the entire
		// unchanged interior, in order; never normalize internal whitespace.
		if trimmed := strings.TrimSpace(expected); trimmed != "" {
			for _, piece := range pieces {
				if strings.Contains(piece, trimmed) {
					return true, false, true, len(pieces)
				}
			}
			if strings.Contains(full, trimmed) {
				return true, true, true, len(pieces)
			}
		}
	}
	return false, false, false, blocks
}

func TestClaudeOriginalPromptMatchesOrderedBlocks(t *testing.T) {
	const expected = "  alpha\nbeta  "
	for _, tc := range []struct {
		body                   string
		match, joined, trimmed bool
	}{
		{`[{"role":"user","content":"prefix  alpha\nbeta  suffix"}]`, true, false, false},
		{`[{"role":"user","content":[{"type":"text","text":"  alpha\n"},{"type":"text","text":"beta  "}] }]`, true, true, false},
		{`[{"role":"user","content":[{"type":"text","text":"alpha\nbeta"}]}]`, true, false, true},
		{`[{"role":"user","content":[{"type":"text","text":"alpha beta"}]}]`, false, false, false},
		{`[{"role":"user","content":[{"type":"text","text":"beta"},{"type":"text","text":"alpha"}]}]`, false, false, false},
		{`[{"role":"assistant","content":"  alpha\nbeta  "}]`, false, false, false},
	} {
		match, joined, trimmed, _ := exactClaudeOriginal(json.RawMessage(tc.body), expected)
		if match != tc.match || joined != tc.joined || trimmed != tc.trimmed {
			t.Fatalf("ordered prompt matcher: got %t/%t/%t want %t/%t/%t", match, joined, trimmed, tc.match, tc.joined, tc.trimmed)
		}
	}
}

func claudeSmokeMockResponse(w http.ResponseWriter, model, marker string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(200)
	emit := func(event string, v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
	}
	emit("message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_synthetic", "type": "message", "role": "assistant", "model": model, "content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]int{"input_tokens": 23, "output_tokens": 1}}})
	emit("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]string{"type": "text", "text": ""}})
	emit("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]string{"type": "text_delta", "text": marker}})
	emit("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
	emit("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": map[string]int{"output_tokens": 10}})
	emit("message_stop", map[string]string{"type": "message_stop"})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

type claudeSmokeGateway struct {
	mu                                       sync.Mutex
	requests, refused, input, output, status int
	channel, recovery                        bool
	model                                    string
	marker, originalPrompt                   string
}

// The fixture only forwards the expected synthetic Anthropic Messages request
// to the already configured loopback gateway. No fallback or auxiliary title
// model requests can escape; no request bodies, identifiers, or keys are logged.
func newClaudeSmokeGateway(t *testing.T, model, key, marker, originalPrompt string, setupOnly, mock bool) (*httptest.Server, *claudeSmokeGateway) {
	t.Helper()
	g := &claudeSmokeGateway{marker: marker, originalPrompt: originalPrompt}
	upstream, _ := url.Parse("http://127.0.0.1:3425")
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	proxy.Transport = &http.Transport{DisableCompression: true}
	proxy.FlushInterval = -1
	oldDirector := proxy.Director
	proxy.Director = func(r *http.Request) {
		oldDirector(r)
		r.Host = upstream.Host
		r.Header.Set("Accept-Encoding", "identity")
		// The test-only guard must not add a forwarding header absent from the direct client.
		r.Header["X-Forwarded-For"] = nil
	}
	proxy.ErrorLog = nil
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "isolated gateway connection failed", http.StatusBadGateway)
	}
	proxy.ModifyResponse = func(r *http.Response) error {
		if r.Request.URL.Path != "/v1/messages" {
			return nil
		}
		g.mu.Lock()
		g.status = r.StatusCode
		g.mu.Unlock()
		r.Body = &claudeSmokeCapture{ReadCloser: r.Body, g: g, status: r.StatusCode, t: t}
		return nil
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reject := func(reason string) {
			g.mu.Lock()
			g.refused++
			g.mu.Unlock()
			http.Error(w, reason, http.StatusForbidden)
		}
		if r.URL.IsAbs() || r.Method == http.MethodConnect {
			reject("external traffic blocked")
			return
		}
		if r.Method == http.MethodGet && (r.URL.Path == "/v1/models" || strings.HasPrefix(r.URL.Path, "/v1/models/")) {
			if mock {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": model, "type": "model", "display_name": "Synthetic DeepSeek", "created_at": "2026-01-01T00:00:00Z"}}, "has_more": false})
				return
			}
			proxy.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
			t.Logf("CLAUDE GUARD blocked non-Messages: count_tokens=%t method=%s", r.URL.Path == "/v1/messages/count_tokens", r.Method)
			reject("unexpected gateway path blocked")
			return
		}
		g.mu.Lock()
		marker, originalPrompt := g.marker, g.originalPrompt
		g.mu.Unlock()
		raw, err := io.ReadAll(io.LimitReader(r.Body, 512<<10))
		r.Body.Close()
		var body struct {
			Model     string `json:"model"`
			MaxTokens int    `json:"max_tokens"`
			Tools     []struct {
				Name string `json:"name"`
			} `json:"tools"`
			System   json.RawMessage `json:"system"`
			Messages json.RawMessage `json:"messages"`
		}
		parseErr := json.Unmarshal(raw, &body)
		var messages any
		_ = json.Unmarshal(body.Messages, &messages)
		originalOK, joinedOriginal, boundaryTrimmed, originalBlocks := exactClaudeOriginal(body.Messages, originalPrompt)
		t.Logf("CLAUDE GUARD auth bearer_present=%t bearer_matches=%t x_api_key_present=%t x_api_key_matches=%t anthropic_version_present=%t wire_suffix_1m=%t", r.Header.Get("Authorization") != "", r.Header.Get("Authorization") == "Bearer "+key, r.Header.Get("x-api-key") != "", r.Header.Get("x-api-key") == key, r.Header.Get("anthropic-version") != "", strings.HasSuffix(body.Model, "[1m]"))
		t.Logf("CLAUDE GUARD parsed=%t model_ok=%t max_tokens=%d fact_in_messages=%t tools=%d bytes=%d original_preserved=%t joined=%t boundary_trimmed=%t user_text_blocks=%d", parseErr == nil, strings.TrimSuffix(body.Model, "[1m]") == model, body.MaxTokens, containsClaudePrompt(messages, marker), len(body.Tools), len(raw), originalOK, joinedOriginal, boundaryTrimmed, originalBlocks)
		if err != nil || parseErr != nil ||
			strings.TrimSuffix(body.Model, "[1m]") != model ||
			body.MaxTokens <= 0 || body.MaxTokens > 1024 ||
			!containsClaudePrompt(messages, marker) || !originalOK {
			reject("unexpected model, prompt, or output limit")
			return
		}
		channel, recovery := false, false
		for _, tool := range body.Tools {
			channel = channel || strings.Contains(tool.Name, "codebay-channel") || strings.Contains(tool.Name, "codebay_channel")
			recovery = recovery || strings.Contains(tool.Name, "context_read")
		}
		system := strings.ToLower(string(body.System))
		t.Logf("CLAUDE GUARD channel=%t recovery=%t setup_only=%t original_preserved=%t system_mentions_title=%t", channel, recovery, setupOnly, originalOK, strings.Contains(system, "title"))
		g.mu.Lock()
		if setupOnly || g.requests != 0 || !channel {
			g.refused++
			g.mu.Unlock()
			http.Error(w, "extra, setup, or unbound generation blocked", http.StatusForbidden)
			return
		}
		g.requests++
		g.channel, g.recovery, g.model = channel, recovery, body.Model
		g.mu.Unlock()
		if mock {
			g.mu.Lock()
			g.status, g.input, g.output = 200, 23, 10
			g.mu.Unlock()
			claudeSmokeMockResponse(w, model, marker)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		r.ContentLength = int64(len(raw))
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server, g
}

type claudeSmokeCapture struct {
	io.ReadCloser
	buf    bytes.Buffer
	g      *claudeSmokeGateway
	once   sync.Once
	status int
	t      *testing.T
}

func (c *claudeSmokeCapture) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	if n > 0 && c.buf.Len() < 2<<20 {
		c.buf.Write(p[:n])
	}
	if err != nil {
		c.finish()
	}
	return n, err
}

func (c *claudeSmokeCapture) Close() error {
	c.finish()
	return c.ReadCloser.Close()
}

func (c *claudeSmokeCapture) finish() {
	c.once.Do(func() {
		if c.status >= 400 {
			var categories []string
			text := strings.ToLower(c.buf.String())
			for _, word := range []string{"authentication", "authorization", "api key", "bearer", "forbidden", "permission", "denied", "blocked", "agent", "allowed", "unsupported", "model", "account", "provider", "upstream", "budget", "quota", "loopback", "origin", "header", "route", "invalid", "not configured", "not enabled", "not found"} {
				if strings.Contains(text, word) {
					categories = append(categories, word)
				}
			}
			c.t.Logf("CLAUDE MAGPIE RESPONSE http=%d error_categories=%v body_bytes=%d", c.status, categories, c.buf.Len())
		}
		type usage struct {
			Input       int `json:"input_tokens"`
			CacheCreate int `json:"cache_creation_input_tokens"`
			CacheRead   int `json:"cache_read_input_tokens"`
			Output      int `json:"output_tokens"`
		}
		var input, output int
		for _, line := range bytes.Split(c.buf.Bytes(), []byte("\n")) {
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				continue
			}
			line = bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
			var e struct {
				Message struct {
					Usage usage `json:"usage"`
				} `json:"message"`
				Usage usage `json:"usage"`
			}
			if json.Unmarshal(line, &e) != nil {
				continue
			}
			for _, u := range []usage{e.Message.Usage, e.Usage} {
				input = max(input, u.Input+u.CacheCreate+u.CacheRead)
				output = max(output, u.Output)
			}
		}
		c.g.mu.Lock()
		c.g.input, c.g.output = input, output
		c.g.mu.Unlock()
	})
}

// Opt-in actual Claude ACP adapter, Claude SDK, real headless MCP helper,
// isolated HOME/profile/project/store, and the authorized local DeepSeek route.
// A setup-only run cannot generate a model response.
func TestLiveClaudeMagpieACP(t *testing.T) {
	if os.Getenv("CODEBAY_LIVE_CLAUDE_MAGPIE_ACP") != "1" {
		t.Skip("opt-in live Claude ACP test")
	}
	key, model := os.Getenv("CODEBAY_MAGPIE_KEY"), os.Getenv("CODEBAY_MAGPIE_MODEL")
	mock := os.Getenv("CODEBAY_CLAUDE_MAGPIE_LOCAL_MOCK") == "1"
	if mock {
		key = "synthetic-key"
		if model == "" {
			model = "provider-a/deepseek-fixture"
		}
	}
	adapter, helper := os.Getenv("CODEBAY_CLAUDE_ACP_ENTRY"), os.Getenv("CODEBAY_MAGPIE_MCP_EXE")
	provider, slug, qualified := strings.Cut(model, "/")
	if key == "" || !qualified || provider == "" || !strings.HasPrefix(slug, "deepseek-") || strings.ContainsAny(model, "\r\n\"[]") || adapter == "" || helper == "" {
		t.Fatal("missing isolated authorized DeepSeek configuration")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("node unavailable")
	}
	home := t.TempDir()
	data := filepath.Join(home, "codebay")
	claude := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claude, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEBAY_DATA_DIR", data)
	t.Setenv("CODEBAY_CONTEXT_MODEL_WINDOWS", "")
	setupOnly := os.Getenv("CODEBAY_CLAUDE_MAGPIE_SETUP_ONLY") == "1"
	managed := os.Getenv("CODEBAY_CLAUDE_MAGPIE_DIRECT") != "1"
	wireOnly := os.Getenv("CODEBAY_CLAUDE_MAGPIE_WIRE_ONLY") == "1"
	original := os.Getenv("CODEBAY_CLAUDE_MAGPIE_ORIGINAL") == "1"
	warmMock := os.Getenv("CODEBAY_CLAUDE_MAGPIE_WARM_MOCK") == "1"
	if warmMock && (!mock || !original || setupOnly || wireOnly) {
		t.Fatal("warm regression requires original-context local mock only")
	}
	marker, prompt := claudeSmokeFact, "Do not use tools. Reply exactly "+claudeSmokeFact+"."
	cwd, id, project, attempt := t.TempDir(), "chan:fixture:claude:member", "ch:fixture", "fixture"
	turn := int64(1)
	var fixture *channelcontext.Fixture
	var policies []policy.Rule
	if original {
		fixture = channelcontext.New(t, "claudeCode", managed)
		req := fixture.Cold
		marker, prompt = channelcontext.ColdMarker, req.Prompt
		cwd, id, project, attempt = req.EffectiveWorkDir, req.SessionKey, "ch:"+req.Channel.ID, req.Attempt
		turn = req.MessageID
		policies = channels.ReadOnlyTurnPolicies(req.Member.Remote)
	}
	originalPrompt := ""
	if original {
		originalPrompt = prompt
	}
	server, g := newClaudeSmokeGateway(t, model, key, marker, originalPrompt, setupOnly || wireOnly, mock)
	selected := model + "[1m]"
	settings, _ := json.Marshal(map[string]any{
		"model":           selected,
		"effortLevel":     "low",
		"availableModels": []string{selected},
		"modelPicker":     map[string]any{"options": []map[string]string{{"model": selected, "label": "Synthetic DeepSeek"}}},
	})
	if err := os.WriteFile(filepath.Join(claude, "settings.json"), settings, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"hasCompletedOnboarding":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CLAUDE_CONFIG_DIR=" + claude,
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_DATA_HOME=" + filepath.Join(home, "data"),
		"XDG_CACHE_HOME=" + filepath.Join(home, "cache"), "CODEBAY_DATA_DIR=" + data,
		"ANTHROPIC_BASE_URL=" + server.URL, "ANTHROPIC_AUTH_TOKEN=" + key, "ANTHROPIC_MODEL=" + selected,
		"ANTHROPIC_DEFAULT_HAIKU_MODEL=" + selected, "ANTHROPIC_DEFAULT_SONNET_MODEL=" + selected,
		"ANTHROPIC_DEFAULT_OPUS_MODEL=" + selected, "ANTHROPIC_SMALL_FAST_MODEL=" + selected,
		"CLAUDE_CODE_MODEL_CAPABILITIES=" + model + "=effort,xhigh_effort,max_effort",
		"CLAUDE_CODE_MAX_OUTPUT_TOKENS=512", "MAX_THINKING_TOKENS=0", "ENABLE_TOOL_SEARCH=false",
		"CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
		"DISABLE_AUTOUPDATER=1", "DISABLE_TELEMETRY=1", "DISABLE_ERROR_REPORTING=1",
		"HTTP_PROXY=" + server.URL, "HTTPS_PROXY=" + server.URL, "http_proxy=" + server.URL, "https_proxy=" + server.URL,
		"NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost", "TERM=dumb",
	}
	events := make(chan claudeSmokeEvent, 1024)
	s := acpservice.New(func(kind string, payload any) {
		select {
		case events <- claudeSmokeEvent{kind, payload}:
		default:
		}
	})
	s.MCP.Executable = helper
	var capabilityCalls atomic.Int64
	s.MCP.SetDirectHandler(func(ticket channelmcp.Ticket, c channelmcp.Call) channelmcp.Result {
		if c.Name == "_capabilities" {
			capabilityCalls.Add(1)
			if fixture != nil {
				return fixture.Tool(ticket, c)
			}
			return channelmcp.Result{Text: `{"shared_chat":true,"shared_workspace":true,"shared_files":false,"relay":false,"cron":false}`}
		}
		if fixture != nil {
			return fixture.Tool(ticket, c)
		}
		return channelmcp.Result{Error: "synthetic channel exposes no data"}
	})
	e := contextengine.New(contextengine.Options{Dir: filepath.Join(home, "engine"), Exe: helper})
	s.SetContextEngine(acpservice.NewBuiltinContextEngine(e))
	defer e.Close()
	defer func() { s.CloseAll(); time.Sleep(300 * time.Millisecond) }()
	engineKind := ""
	if managed {
		engineKind = acpservice.ContextEngineBuiltin
	}
	started := time.Now()
	if err := s.StartOwnedChannel(acpservice.StartParams{ID: id, ProjectID: project, ChannelAttempt: attempt, ChannelTurn: turn, Agent: "claudeCode", Cwd: cwd, Argv: []string{node, adapter}, Env: env, Model: selected, ThoughtLevel: "low", BillionContext: managed, ContextEngine: engineKind, TurnPolicies: policies}); err != nil {
		t.Fatal("isolated Claude start failed")
	}
	var ready, promptStarted, markerAt time.Time
	sent, attached := false, false
	var providerID, readyEngine string
	round := 1
	entries := map[int]acp.Entry{}
	replyText := func() string {
		var b strings.Builder
		var indices []int
		for i := range entries {
			indices = append(indices, i)
		}
		sort.Ints(indices)
		for _, i := range indices {
			if e := entries[i]; e.Kind == acp.EntryAgent {
				b.WriteString(e.Text)
			}
		}
		return b.String()
	}
	deadline := time.After(75 * time.Second)
	for {
		select {
		case ev := <-events:
			switch v := ev.payload.(type) {
			case acpservice.MetaEvent:
				if v.MCPAttached != nil {
					attached = *v.MCPAttached
				}
			case acpservice.EntryEvent:
				if sent {
					entries[v.Index] = v.Entry
				}
			case acpservice.AppendEvent:
				if sent {
					x := entries[v.Index]
					x.Text += v.Text
					entries[v.Index] = x
				}
			}
			if sent && markerAt.IsZero() && strings.Contains(replyText(), marker) {
				markerAt = time.Now()
			}
			status, ok := ev.payload.(acpservice.StatusEvent)
			if !ok && !sent && !ready.IsZero() && attached && ev.kind == protocol.EventAgentMeta {
				status = acpservice.StatusEvent{Status: acpservice.StatusReady, SessionID: providerID}
				ok = true
			}
			if !ok {
				continue
			}
			if status.Status == acpservice.StatusFailed || status.Reason == protocol.ReasonTurnFailed {
				diagnostic := strings.ToLower(status.Error)
				var categories []string
				for _, k := range []string{"initialize", "new session", "mcp", "model", "timeout", "deadline", "permission", "unauthorized", "forbidden", "unsupported", "invalid", "eof", "closed", "connect", "configuration", "internal error", "context-engine", "token", "authentication", "not found", "not available", "failed"} {
					if strings.Contains(diagnostic, k) {
						categories = append(categories, k)
					}
				}
				g.mu.Lock()
				requests, refused, code := g.requests, g.refused, g.status
				g.mu.Unlock()
				if wireOnly && sent && requests == 0 && refused > 0 {
					t.Log("CLAUDE WIRE ONLY: generation blocked before gateway")
					if managed {
						reading := e.Usage(context.Background(), contextengine.UsageQuery{SessionID: id, Start: promptStarted.UnixMilli(), End: time.Now().UnixMilli()})
						t.Logf("CLAUDE WIRE ENGINE window=%d health=%s reason=%s usage=%s", reading.Window, reading.Health, reading.Reason, reading.ProxyUsage)
						if reading.Window != 1_000_000 {
							t.Fatal("explicit Claude first wire budget not honored")
						}
					}
					return
				}
				t.Fatalf("Claude ACP failed after %dms; categories=%v forwarded=%d refused=%d http=%d", time.Since(started).Milliseconds(), categories, requests, refused, code)
			}
			if status.Status == acpservice.StatusReady && !sent {
				if ready.IsZero() {
					ready = time.Now()
					providerID = status.SessionID
					readyEngine = status.ContextEngine
				}
				if !attached {
					continue
				}
				config, _, _, present := s.SessionConfigOptions(id)
				if !present {
					t.Fatal("Claude ACP config absent")
				}
				modelOpt, hasModel := acp.FindConfig(config, "model")
				current := strings.Trim(modelOpt.CurrentValue, "\"")
				effort, hasEffort := acp.FindConfig(config, "thought_level")
				effortLow := hasEffort && strings.Trim(effort.CurrentValue, "\"") == "low"
				builtin := readyEngine == acpservice.ContextEngineBuiltin
				modelOK := hasModel && strings.TrimSuffix(current, "[1m]") == model
				t.Logf("CLAUDE ACP READY managed=%t startup_ms=%d model_verified=%t model_current=%q effort_low=%t mcp_attached=%t capability_calls=%d builtin=%t", managed, ready.Sub(started).Milliseconds(), modelOK, current, effortLow, attached, capabilityCalls.Load(), builtin)
				if !modelOK || !attached || builtin != managed {
					t.Fatal("Claude setup failed selected model or MCP/route verification")
				}
				if setupOnly {
					g.mu.Lock()
					defer g.mu.Unlock()
					if g.requests != 0 {
						t.Fatal("setup attempted model generation")
					}
					return
				}
				if !effortLow {
					t.Fatal("could not verify identical low effort; no prompt sent")
				}
				sent = true
				promptStarted = time.Now()
				if err := s.PromptOwnedChannel(acpservice.PromptParams{ID: id, ChannelAttempt: attempt, ChannelTurn: turn, Text: prompt, TurnPolicies: policies}); err != nil {
					t.Fatal("short prompt rejected")
				}
				continue
			}
			if !sent || status.Reason != protocol.ReasonTurnComplete {
				continue
			}
			reply := replyText()
			visible := channelcontext.VerifyReply(reply, marker)
			markerMs := int64(-1)
			if !markerAt.IsZero() {
				markerMs = markerAt.Sub(promptStarted).Milliseconds()
			}
			t.Logf("CLAUDE ACP MARKER round=%d matched=%t prompt_start_to_marker_ms=%d original=%t mock=%t", round, visible, markerMs, original, mock)
			snap := status.Context
			g.mu.Lock()
			requests, refused, code, input, output, channel, recovery, wireModel := g.requests, g.refused, g.status, g.input, g.output, g.channel, g.recovery, g.model
			g.mu.Unlock()
			t.Logf("CLAUDE ACP GATEWAY round=%d main=%d refused=%d http=%d wire_model=%q input=%d output=%d channel=%t recovery=%t fact=%t reply_ms=%d total_ms=%d", round, requests, refused, code, wireModel, input, output, channel, recovery, visible, time.Since(promptStarted).Milliseconds(), time.Since(started).Milliseconds())
			if snap != nil {
				t.Logf("CLAUDE ACP CONTEXT managed=%t used=%d window=%d proxy=%s input=%d output=%d health=%s reason=%s folds=%d", snap.Managed, snap.Used, snap.Size, snap.ProxyUsage, snap.ProxyInput, snap.ProxyOutput, snap.BuiltinHealth, snap.BuiltinReason, snap.FoldedItems)
			} else {
				t.Log("CLAUDE ACP CONTEXT absent")
			}
			if managed {
				r := e.Usage(context.Background(), contextengine.UsageQuery{SessionID: id, ProviderID: providerID, Start: promptStarted.UnixMilli(), End: time.Now().UnixMilli()})
				t.Logf("CLAUDE ENGINE window=%d health=%s reason=%s measured=%s input=%d output=%d", r.Window, r.Health, r.Reason, r.ProxyUsage, r.Input, r.Output)
				if r.Window != 1_000_000 {
					t.Fatal("explicit Claude first wire budget not honored")
				}
			}
			if !visible || requests != 1 || code != 200 || !channel || recovery != managed || input <= 0 || (managed && (snap == nil || !snap.Managed || snap.ProxyUsage != "measured" || snap.ProxyInput == 0)) {
				t.Fatal("actual Claude ACP fact, route, MCP, or metering check failed")
			}
			if warmMock && round == 1 {
				next := fixture.CompleteColdAndNextWithReply(t, reply)
				if next.SessionKey != id {
					t.Fatal("warm production request changed ACP session")
				}
				marker, prompt, attempt, turn = channelcontext.WarmMarker, next.Prompt, next.Attempt, next.MessageID
				round++
				entries = map[int]acp.Entry{}
				markerAt = time.Time{}
				g.mu.Lock()
				g.marker, g.originalPrompt = marker, prompt
				g.requests, g.refused, g.input, g.output, g.status = 0, 0, 0, 0, 0
				g.channel, g.recovery, g.model = false, false, ""
				g.mu.Unlock()
				promptStarted = time.Now()
				if err := s.PromptOwnedChannel(acpservice.PromptParams{ID: id, ChannelAttempt: attempt, ChannelTurn: turn, Text: prompt, TurnPolicies: policies}); err != nil {
					t.Fatal("production warm prompt rejected")
				}
				continue
			}
			return
		case <-deadline:
			g.mu.Lock()
			requests, refused, code := g.requests, g.refused, g.status
			g.mu.Unlock()
			t.Fatalf("Claude ACP timeout forwarded=%d refused=%d http=%d", requests, refused, code)
		}
	}
}
