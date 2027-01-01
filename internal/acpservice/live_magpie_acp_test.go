package acpservice

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/contextengine"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestLiveMagpieACP is opt-in; it builds a brand-new isolated DSH profile and
// project, never reads/writes the user's sessions or CodeBay data, and sends
// one short synthetic prompt on the authorized local gateway.
func TestLiveMagpieACP(t *testing.T) {
	if os.Getenv("CODEBAY_LIVE_MAGPIE_ACP") != "1" {
		t.Skip("opt-in live DSH ACP test")
	}
	key := os.Getenv("CODEBAY_MAGPIE_KEY")
	model := os.Getenv("CODEBAY_MAGPIE_MODEL")
	if key == "" || model == "" || strings.ContainsAny(model, "\r\n\"") {
		t.Fatal("missing or invalid live gateway setup")
	}
	dsh, err := exec.LookPath("dsh")
	if err != nil {
		t.Fatal("DSH executable unavailable")
	}
	home := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", filepath.Join(home, "codebay"))
	root := filepath.Join(home, ".dsh")
	profile := filepath.Join(root, "profiles", "acp")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(profile, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("package.json", `{"name":"dsh-profile-acp","private":true,"dsh":{"profile":{"bundles":["@deepseek-ai/dsh-base","@deepseek-ai/dsh-acp-app"]}}}`)
	write("cordis.yml", "[]\n")
	write("cordis.patch.yml", fmt.Sprintf(`- id: llm-pi-ai
  name: "@deepseek-ai/dsh-llm-pi-ai"
  config:
    providers:
      magpie:
        displayName: Magpie
        apiKeyEnv: MAGPIE_GATEWAY_KEY
        api: openai-completions
        baseURL: http://127.0.0.1:3425/v1
        models:
          - id: "%s"
            name: Synthetic smoke model
            contextWindow: 1000000
            input: [text, image]
            reasoningEfforts:
              "off": none
              low: low
              high: high
              max: max
        defaultMaxTokens: 512
        streamIdleTimeoutMs: 30000
- id: agent-default-model
  config:
    provider: magpie
    model: "%s"
- id: acp
  config:
    provider: magpie
    model: "%s"
`, model, model, model))
	write("pnpm-workspace.yaml", "packages: []\n")
	events := make(chan emitted, 1024)
	s := newFakeService(events)
	managed := os.Getenv("CODEBAY_MAGPIE_ACP_DIRECT") != "1"
	mcpExe := os.Getenv("CODEBAY_MAGPIE_MCP_EXE")
	if managed && mcpExe == "" && os.Getenv("CODEBAY_MAGPIE_ACP_MINIMAL") != "1" {
		t.Fatal("provide an isolated real CodeBay headless executable for context MCP")
	}
	s.MCP.Executable = mcpExe
	var capabilityCalls atomic.Int64
	// Production binds Broker to its in-process Hub. The fixture answers the
	// same tool-discovery call without ever touching an actual channel or files.
	s.MCP.SetDirectHandler(func(_ channelmcp.Ticket, call channelmcp.Call) channelmcp.Result {
		if call.Name == "_capabilities" {
			capabilityCalls.Add(1)
			return channelmcp.Result{Text: `{"shared_chat":true,"shared_workspace":true,"shared_files":false,"relay":false,"cron":false}`}
		}
		return channelmcp.Result{Error: "synthetic fixture does not expose channel data"}
	})
	e := contextengine.New(contextengine.Options{Dir: filepath.Join(home, "engine"), Exe: mcpExe})
	s.SetContextEngine(NewBuiltinContextEngine(e))
	defer e.Close()
	defer s.CloseAll()
	picker, _ := json.Marshal([]string{"magpie", model})
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "DSH_HOME=" + root, "XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_DATA_HOME=" + filepath.Join(home, "data"), "XDG_CACHE_HOME=" + filepath.Join(home, "cache"), "CODEBAY_DATA_DIR=" + filepath.Join(home, "codebay"), "MAGPIE_GATEWAY_KEY=" + key, "npm_config_offline=true", "NPM_CONFIG_OFFLINE=true", "TERM=dumb"}
	turn := int64(1)
	if os.Getenv("CODEBAY_MAGPIE_ACP_MINIMAL") == "1" {
		turn = 0
	}
	setupOnly := os.Getenv("CODEBAY_MAGPIE_ACP_SETUP_ONLY") == "1"
	prompt := "Do not use tools. Reply exactly CODEBAY-ACP-ALPHA."
	engineKind := ""
	if managed {
		engineKind = ContextEngineBuiltin
	}
	rounds := 1
	if os.Getenv("CODEBAY_MAGPIE_ACP_WARM") == "1" {
		rounds = 2
	}
	completed := 0
	var promptStarted, timeReady time.Time
	var entryStart int
	sent := false
	id := "chan:fixture:topic:member"
	started := time.Now()
	if err := s.StartOwnedChannel(StartParams{ID: id, ProjectID: "ch:fixture", ChannelAttempt: "fixture", ChannelTurn: turn, Agent: "deepSeek", Cwd: t.TempDir(), Argv: []string{dsh, "--profile", "acp"}, Env: env, Model: string(picker), ThoughtLevel: "off", BillionContext: managed, ContextEngine: engineKind}); err != nil {
		t.Fatal("could not start isolated ACP session")
	}
	deadline := time.After(70 * time.Second)
	for {
		select {
		case ev := <-events:
			status, ok := ev.payload.(StatusEvent)
			if !ok {
				continue
			}
			if status.Status == StatusFailed {
				diagnostic := strings.ToLower(status.Error)
				stage := "unknown"
				switch {
				case strings.Contains(diagnostic, "context-engine:"):
					stage = "context_setup"
				case strings.Contains(diagnostic, "did not answer initialize"):
					stage = "initialize"
				case strings.Contains(diagnostic, "did not open a session"):
					stage = "session_new"
				case strings.Contains(diagnostic, "could not start") || strings.Contains(diagnostic, "failed to start"):
					stage = "process_start"
				}
				var kinds []string
				for _, word := range []string{"deadline", "timeout", "mcp", "module", "bundle", "profile", "permission", "missing", "not found", "connect", "invalid", "eof", "closed", "runtime", "configuration", "access denied", "internal error", "invalid params", "cannot read", "undefined", "not a function", "not initialized", "not registered", "not available", "not configured", "service unavailable", "provider", "model", "plugin", "dependency", "package", "schema", "workspace", "directory", "database", "storage", "failed", "assert", "typeerror", "referenceerror", "unhandled", "unsupported", "session id", "has no configured model", "does not own provider", "needs an api", "needs a baseurl", "contextwindow must", "maxtokens must", "reasoning", "adapter", "unknown model", "provider route", "registered", "required", "does not support", "cannot infer"} {
					if strings.Contains(diagnostic, word) {
						kinds = append(kinds, word)
					}
				}
				code := "none"
				if match := regexp.MustCompile(`\((-3[0-9]{4})\)`).FindStringSubmatch(diagnostic); len(match) == 2 {
					code = match[1]
				}
				t.Fatalf("ACP setup failed after %d ms stage=%s rpc_code=%s categories=%v; no raw error logged", time.Since(started).Milliseconds(), stage, code, kinds)
			}
			if status.Status == StatusReady && !sent {
				timeReady = time.Now()
				sess := s.session(id)
				sess.mu.Lock()
				var pair []string
				if modelOpt, ok := acp.FindConfig(sess.config, "model"); ok {
					value := modelOpt.CurrentValue
					var unquoted string
					if json.Unmarshal([]byte(value), &unquoted) == nil {
						value = unquoted
					}
					_ = json.Unmarshal([]byte(value), &pair)
				}
				effortOff := false
				if effort, ok := acp.FindConfig(sess.config, "thought_level"); ok {
					val := strings.Trim(effort.CurrentValue, "\"")
					effortOff = val == "off" || val == "none"
				}
				attached := sess.mcpAttached
				entryStart = len(sess.timeline.Entries)
				sess.mu.Unlock()
				selected := len(pair) == 2 && pair[0] == "magpie" && pair[1] == model
				t.Logf("ACP READY managed=%t startup_ms=%d model_verified=%t effort_off=%t mcp_attached=%t channel_capability_calls=%d", managed, timeReady.Sub(started).Milliseconds(), selected, effortOff, attached, capabilityCalls.Load())
				if turn > 0 && (!attached || capabilityCalls.Load() == 0) {
					t.Fatal("full channel MCP did not complete tool discovery")
				}
				if !selected {
					t.Fatal("selected model does not match isolated authorized Magpie model")
				}
				if setupOnly {
					return
				}
				if !effortOff {
					t.Fatal("cannot confirm identical disabled reasoning; no model request sent")
				}
				sent = true
				promptStarted = time.Now()
				if err := s.PromptOwnedChannel(PromptParams{ID: id, ChannelAttempt: "fixture", ChannelTurn: turn, Text: prompt}); err != nil {
					t.Fatal("short prompt rejected")
				}
				continue
			}
			if status.Reason != protocol.ReasonTurnComplete || !sent {
				continue
			}
			completed++
			snap := status.Context
			sess := s.session(id)
			sess.mu.Lock()
			visible := false
			for _, entry := range sess.timeline.Entries[min(entryStart, len(sess.timeline.Entries)):] {
				if entry.Kind == acp.EntryAgent && strings.Contains(entry.Text, "CODEBAY-ACP-ALPHA") {
					visible = true
				}
			}
			entryStart = len(sess.timeline.Entries)
			providerID := sess.provider
			sess.mu.Unlock()
			if snap == nil {
				t.Fatalf("ACP completed but no context snapshot; fact=%t", visible)
			}
			t.Logf("ACP LIVE round=%d managed=%t startup_ms=%d reply_ms=%d total_ms=%d fact_ok=%t used=%d window=%d proxy=%s input=%d output=%d health=%s reason=%s folds=%d", completed, snap.Managed, timeReady.Sub(started).Milliseconds(), time.Since(promptStarted).Milliseconds(), time.Since(started).Milliseconds(), visible, snap.Used, snap.Size, snap.ProxyUsage, snap.ProxyInput, snap.ProxyOutput, snap.BuiltinHealth, snap.BuiltinReason, snap.FoldedItems)
			if managed {
				reading := e.Usage(context.Background(), contextengine.UsageQuery{SessionID: id, ProviderID: providerID, Start: promptStarted.UnixMilli(), End: time.Now().UnixMilli()})
				t.Logf("ACP FIRST ROUTE round=%d effective_engine_window=%d measured=%s", completed, reading.Window, reading.ProxyUsage)
				if reading.Window != 1000000 {
					t.Fatal("first configured model window not honored by engine")
				}
			}
			if !visible || snap.Managed != managed || (managed && (snap.ProxyUsage != "measured" || snap.ProxyInput == 0)) {
				t.Fatal("ACP live smoke fact or metering did not pass")
			}
			if completed >= rounds {
				return
			}
			promptStarted = time.Now()
			if err := s.PromptOwnedChannel(PromptParams{ID: id, ChannelAttempt: "fixture-warm", ChannelTurn: turn + int64(completed), Text: prompt}); err != nil {
				t.Fatal("warm prompt rejected")
			}
		case <-deadline:
			t.Fatal("isolated ACP startup/prompt timeout")
		}
	}
}
