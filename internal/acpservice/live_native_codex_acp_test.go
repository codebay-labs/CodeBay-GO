package acpservice_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/contextengine"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/testfixture/channelcontext"
)

// Opt-in native Codex account smoke test. It defaults to setup-only, accepts
// an explicitly chosen low-effort Sol model, and never reuses user sessions.
func TestLiveNativeCodexACP(t *testing.T) {
	if os.Getenv("CODEBAY_LIVE_NATIVE_CODEX") != "1" {
		t.Skip("opt-in native Codex setup")
	}
	model := os.Getenv("CODEBAY_NATIVE_CODEX_MODEL")
	switch model {
	case "gpt-6.2-sol", "gpt-6.1-sol", "gpt-6-sol":
	default:
		t.Fatal("explicit low-consumption Sol model required")
	}
	authFile, catalogFile := os.Getenv("CODEBAY_NATIVE_CODEX_AUTH_FILE"), os.Getenv("CODEBAY_NATIVE_CODEX_CATALOG_FILE")
	adapter, mcpExe := os.Getenv("CODEBAY_CODEX_ACP_EXE"), os.Getenv("CODEBAY_NATIVE_MCP_EXE")
	for _, p := range []string{authFile, catalogFile, adapter, mcpExe} {
		if !filepath.IsAbs(p) {
			t.Fatal("missing isolated fixture source")
		}
	}
	home, err := os.MkdirTemp("", "codebay-native-codex-fixture-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for i := 0; i < 30; i++ {
			if os.RemoveAll(home) == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Error("isolated native Codex HOME cleanup failed")
	}()
	cHome := filepath.Join(home, ".codex")
	if err = os.Mkdir(cHome, 0700); err != nil {
		t.Fatal(err)
	}
	copyPrivate := func(src, name string, limit int64) {
		t.Helper()
		st, err := os.Stat(src)
		if err != nil || !st.Mode().IsRegular() || st.Size() > limit {
			t.Fatal("required native fixture input unavailable")
		}
		data, err := os.ReadFile(src)
		if err != nil || os.WriteFile(filepath.Join(cHome, name), data, 0600) != nil {
			t.Fatal("could not copy native fixture input")
		}
	}
	copyPrivate(authFile, "auth.json", 128<<10)
	copyPrivate(catalogFile, "models_cache.json", 8<<20)
	// Only the provider/model/effort required by this experiment are defined;
	// no user MCPs, skills, workspace instructions, external provider or API key.
	cfg := fmt.Sprintf("model = %q\nmodel_provider = \"openai\"\nmodel_reasoning_effort = \"low\"\napproval_policy = \"never\"\nsandbox_mode = \"read-only\"\n", model)
	if err := os.WriteFile(filepath.Join(cHome, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEBAY_DATA_DIR", filepath.Join(home, "codebay"))
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CODEX_HOME=" + cHome, "XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_DATA_HOME=" + filepath.Join(home, "data"), "XDG_CACHE_HOME=" + filepath.Join(home, "cache"), "MODEL_PROVIDER=openai", "INITIAL_AGENT_MODE=read-only", "NO_BROWSER=1", "TERM=dumb", "NPM_CONFIG_OFFLINE=true"}
	// Preserve the host's configured network routing; never inherit unrelated
	// credential-shaped environment or provider override variables.
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy", "SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	managed := os.Getenv("CODEBAY_NATIVE_CODEX_DIRECT") != "1"
	engineKind := ""
	if managed {
		engineKind = acpservice.ContextEngineBuiltin
	}
	fixture := channelcontext.New(t, "codex", managed)
	req := fixture.Cold
	cwd := req.EffectiveWorkDir
	if cwd == "" {
		cwd = req.Member.WorkDir
	}
	events := make(chan any, 1024)
	s := acpservice.New(func(_ string, payload any) {
		select {
		case events <- payload:
		default:
		}
	})
	s.MCP.Executable = mcpExe
	var capabilityCalls, toolCalls atomic.Int64
	s.MCP.SetDirectHandler(func(ticket channelmcp.Ticket, call channelmcp.Call) channelmcp.Result {
		if call.Name == "_capabilities" {
			capabilityCalls.Add(1)
		} else {
			toolCalls.Add(1)
		}
		return fixture.Tool(ticket, call)
	})
	e := contextengine.New(contextengine.Options{Dir: filepath.Join(home, "engine"), Exe: mcpExe})
	s.SetContextEngine(acpservice.NewBuiltinContextEngine(e))
	defer e.Close()
	defer s.CloseAll()
	start := time.Now()
	turnRules := channels.ReadOnlyTurnPolicies(req.Member.Remote)
	if err := s.StartOwnedChannel(acpservice.StartParams{ID: req.SessionKey, ProjectID: "ch:" + req.Channel.ID, ChannelAttempt: req.Attempt, ChannelTurn: req.MessageID, Agent: "codex", Cwd: cwd, Argv: []string{adapter}, Env: env, Model: model, ThoughtLevel: "low", BillionContext: managed, ContextEngine: engineKind, Policies: req.Channel.Policies, TurnPolicies: turnRules}); err != nil {
		t.Fatal("native ACP start refused")
	}
	t.Logf("native Codex production prompt bytes=%d estimated_tokens=%d readonly=%t", len(req.Prompt), contextengine.EstimateTokens(req.Prompt), req.ReadOnly)
	entries := map[int]acp.Entry{}
	sent, attached := false, false
	var ready, promptSent, markerFirst time.Time
	deadline := time.After(75 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatalf("native ACP deadline sent=%t; no retry", sent)
		case ev := <-events:
			switch item := ev.(type) {
			case acpservice.EntryEvent:
				entries[item.Index] = item.Entry
			case acpservice.AppendEvent:
				entry := entries[item.Index]
				entry.Text += item.Text
				entries[item.Index] = entry
			case acpservice.SnapshotEvent:
				entries = map[int]acp.Entry{}
				for i, e := range item.Entries {
					entries[i] = e
				}
			case acpservice.MetaEvent:
				if item.MCPAttached != nil {
					attached = *item.MCPAttached
				}
			}
			if sent && markerFirst.IsZero() {
				for _, ent := range entries {
					if ent.Kind == acp.EntryAgent && strings.Contains(ent.Text, channelcontext.ColdMarker) {
						markerFirst = time.Now()
						break
					}
				}
			}
			status, ok := ev.(acpservice.StatusEvent)
			if !ok {
				continue
			}
			if status.Status == acpservice.StatusFailed {
				text := strings.ToLower(status.Error)
				var categories []string
				for _, word := range []string{"quota", "rate limit", "limit reached", "auth", "login", "workspace", "initialize", "session", "mcp", "deadline", "connection", "network", "403", "401", "429", "404", "unsupported", "proxy", "certificate", "eof", "config", "provider", "model"} {
					if strings.Contains(text, word) {
						categories = append(categories, word)
					}
				}
				t.Fatalf("native ACP failed elapsed_ms=%d sent=%t categories=%v; no retry", time.Since(start).Milliseconds(), sent, categories)
			}
			if status.Status == acpservice.StatusReady && !sent {
				ready = time.Now()
				cfg, _, _, _ := s.SessionConfigOptions(req.SessionKey)
				option, ok := acp.FindConfig(cfg, "model")
				effort, eok := acp.FindConfig(cfg, "thought_level")
				normalize := func(v string) string {
					var decoded string
					if json.Unmarshal([]byte(v), &decoded) == nil {
						return decoded
					}
					return v
				}
				exact := ok && normalize(option.CurrentValue) == model
				low := eok && normalize(effort.CurrentValue) == "low"
				t.Logf("native Codex ready managed=%t ready_ms=%d exact_model=%t low_effort=%t channel_attached_so_far=%t", managed, ready.Sub(start).Milliseconds(), exact, low, attached)
				if !exact || !low {
					t.Fatal("native model/low effort unverified; no prompt sent")
				}
				if os.Getenv("CODEBAY_NATIVE_CODEX_PROMPT") != "1" {
					return
				}
				if err := fixture.Hub.OnSessionIDWithEngine(req.Channel.ID, req.Topic.ID, req.Member.ID, status.SessionID, engineKind); err != nil {
					t.Fatal(err)
				}
				sent = true
				promptSent = time.Now()
				if err := s.PromptOwnedChannel(acpservice.PromptParams{ID: req.SessionKey, ChannelAttempt: req.Attempt, ChannelTurn: req.MessageID, Text: req.Prompt, TurnPolicies: turnRules}); err != nil {
					t.Fatal("native prompt refused")
				}
				continue
			}
			if !sent || status.Reason != protocol.ReasonTurnComplete {
				continue
			}
			var reply string
			last := -1
			for i, ent := range entries {
				if i > last && ent.Kind == acp.EntryAgent && strings.Contains(ent.Text, channelcontext.ColdMarker) {
					reply = ent.Text
					last = i
				}
			}
			exact := channelcontext.VerifyReply(reply, channelcontext.ColdMarker)
			if !markerFirst.IsZero() {
				t.Logf("native first verified marker_ms=%d", markerFirst.Sub(promptSent).Milliseconds())
			}
			if status.Context == nil {
				t.Fatalf("native completion has no context snapshot, exact=%t", exact)
			}
			snap := status.Context
			t.Logf("native Codex completed managed=%t ready_ms=%d reply_ms=%d total_ms=%d exact=%t ACP used=%d window=%d proxy=%s input=%d output=%d health=%s reason=%s MCP attached=%t capabilities=%d tool_calls=%d", snap.Managed, ready.Sub(start).Milliseconds(), time.Since(promptSent).Milliseconds(), time.Since(start).Milliseconds(), exact, snap.Used, snap.Size, snap.ProxyUsage, snap.ProxyInput, snap.ProxyOutput, snap.BuiltinHealth, snap.BuiltinReason, attached, capabilityCalls.Load(), toolCalls.Load())
			if !exact {
				t.Fatal("native reply did not satisfy production prompt")
			}
			if managed && (!snap.Managed || snap.ProxyUsage != "measured" || snap.ProxyInput == 0) {
				t.Fatal("native managed inference not metered")
			}
			return
		}
	}
}
