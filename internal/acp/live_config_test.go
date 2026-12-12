package acp

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestLiveConfigDump opens a real agent session and prints the settings and
// modes it advertises, to confirm what the pickers can offer. Skipped unless
// CODEBAY_ACP_LIVE names an installed agent.
func TestLiveConfigDump(t *testing.T) {
	name := os.Getenv("CODEBAY_ACP_LIVE")
	if name == "" {
		t.Skip("set CODEBAY_ACP_LIVE=dsh|omp|agy")
	}
	argv := map[string][]string{"dsh": {"dsh", "--profile", "acp"}, "omp": {"omp", "acp"}, "agy": {"agy", "acp"}}[name]
	if argv == nil {
		t.Fatalf("unknown %q", name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	client, err := Start(ctx, Config{Argv: argv, Dir: os.TempDir(),
		OnUpdate: func(u Update) {
			if u.SessionUpdate == "config_option_update" {
				for _, o := range ParseConfigOptions(u.ConfigOptions) {
					t.Logf("update config id=%s cat=%s cur=%s opts=%d", o.ID, o.Category, o.CurrentValue, len(o.Options))
					for _, v := range o.Options {
						t.Logf("    value=%s name=%s", v.Value, v.Name)
					}
				}
			}
			if u.SessionUpdate == "current_mode_update" {
				t.Logf("mode update: %s", u.CurrentModeID)
			}
		},
		OnPermission: func(PermissionRequest) (string, bool) { return "", false }})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Initialize(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	info, err := client.NewSession(ctx, os.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range info.Config {
		t.Logf("config id=%s name=%s cat=%s type=%s cur=%s", o.ID, o.Name, o.Category, o.Type, o.CurrentValue)
		for _, v := range o.Options {
			t.Logf("    value=%s name=%s", v.Value, v.Name)
		}
	}
	t.Logf("currentMode=%s modes=%d", info.CurrentMode, len(info.Modes))
	for _, m := range info.Modes {
		t.Logf("    mode id=%s name=%s", m.ID, m.Name)
	}
	if os.Getenv("CODEBAY_ACP_PROMPT") == "1" {
		_, _ = client.Prompt(ctx, info.SessionID, []ContentBlock{{Type: "text", Text: "Reply ok."}})
	}
}

// TestLiveModelSwitch checks that a DeepSeek Harness model value (a JSON array)
// is sent back in the shape the agent advertised and accepted.
func TestLiveModelSwitch(t *testing.T) {
	if os.Getenv("CODEBAY_ACP_LIVE") != "dsh" {
		t.Skip("set CODEBAY_ACP_LIVE=dsh")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	client, err := Start(ctx, Config{Argv: []string{"dsh", "--profile", "acp"}, Dir: os.TempDir(),
		OnUpdate:     func(Update) {},
		OnPermission: func(PermissionRequest) (string, bool) { return "", false }})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Initialize(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	info, err := client.NewSession(ctx, os.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	model, ok := FindConfig(info.Config, "model")
	if !ok || len(model.Options) < 2 {
		t.Skip("agent offers no model choice")
	}
	next := model.Options[0].Value
	if next == model.CurrentValue {
		next = model.Options[1].Value
	}
	t.Logf("switching model %s -> %s", model.CurrentValue, next)
	if _, err := client.SetConfigOption(ctx, info.SessionID, model.ID, next, false); err != nil {
		t.Fatalf("set model: %v", err)
	}
	t.Log("model switch accepted")
}

// TestLiveAntigravity verifies CodeBay's ACP client against the local agy CLI:
// initialize, session/new, configOptions (model/thought_level/mode), and
// session/set_config_option returning updated configOptions.
func TestLiveAntigravity(t *testing.T) {
	if os.Getenv("CODEBAY_ACP_LIVE") != "agy" {
		t.Skip("set CODEBAY_ACP_LIVE=agy")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := Start(ctx, Config{
		Argv:         []string{"agy", "acp"},
		Dir:          os.TempDir(),
		OnUpdate:     func(Update) {},
		OnPermission: func(PermissionRequest) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	initRes, err := client.Initialize(ctx, "test")
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	t.Logf("agent=%v version=%v loadSession=%v image=%v",
		initRes.AgentInfo["name"], initRes.AgentInfo["version"],
		initRes.AgentCapabilities.LoadSession, initRes.AgentCapabilities.PromptCapabilities.Image)
	info, err := client.NewSession(ctx, os.TempDir(), nil)
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	if _, ok := FindConfig(info.Config, "model"); !ok {
		t.Fatalf("expected model configOption, got %+v", info.Config)
	}
	tl, ok := FindConfig(info.Config, "thought_level")
	if !ok || len(tl.Options) == 0 {
		t.Fatalf("expected thought_level configOption, got %+v", info.Config)
	}
	next := tl.Options[0].Value
	if next == tl.CurrentValue && len(tl.Options) > 1 {
		next = tl.Options[1].Value
	}
	updated, err := client.SetConfigOption(ctx, info.SessionID, tl.ID, next, false)
	if err != nil {
		t.Fatalf("SetConfigOption: %v", err)
	}
	if len(updated) == 0 {
		t.Fatalf("expected updated configOptions from SetConfigOption")
	}
	after, ok := FindConfig(updated, "thought_level")
	if !ok || after.CurrentValue != next {
		t.Fatalf("thought_level after SetConfigOption = %+v, want %s", after, next)
	}
	t.Logf("agy ACP verified: %d configOptions, thought_level %s -> %s", len(updated), tl.CurrentValue, after.CurrentValue)
}

// TestLiveClaude starts the Claude ACP adapter through the same command the app
// launches and checks it answers initialize. Skipped unless CODEBAY_ACP_LIVE=claude.
func TestLiveClaude(t *testing.T) {
	if os.Getenv("CODEBAY_ACP_LIVE") != "claude" {
		t.Skip("set CODEBAY_ACP_LIVE=claude")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	client, err := Start(ctx, Config{
		Argv:         []string{"npx", "-y", "@agentclientprotocol/claude-agent-acp@0.113.0"},
		Dir:          os.TempDir(),
		OnUpdate:     func(Update) {},
		OnPermission: func(PermissionRequest) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	init, err := client.Initialize(ctx, "test")
	if err != nil {
		t.Fatalf("initialize: %v (stderr: %s)", err, client.Stderr())
	}
	t.Logf("claude agent: %v", init.AgentInfo)
	info, err := client.NewSession(ctx, os.TempDir(), nil)
	if err != nil {
		t.Fatalf("new session: %v (stderr: %s)", err, client.Stderr())
	}
	t.Logf("session %s config=%d", info.SessionID, len(info.Config))
}

// TestLiveCodex starts the Codex ACP adapter and checks it answers initialize.
func TestLiveCodex(t *testing.T) {
	if os.Getenv("CODEBAY_ACP_LIVE") != "codex" {
		t.Skip("set CODEBAY_ACP_LIVE=codex")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	client, err := Start(ctx, Config{
		Argv:         []string{"npx", "-y", "@agentclientprotocol/codex-acp@2.12.1"},
		Dir:          os.TempDir(),
		OnUpdate:     func(Update) {},
		OnPermission: func(PermissionRequest) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	init, err := client.Initialize(ctx, "test")
	if err != nil {
		t.Fatalf("initialize: %v (stderr: %s)", err, client.Stderr())
	}
	t.Logf("codex agent: %v", init.AgentInfo)
	if _, err := client.NewSession(ctx, os.TempDir(), nil); err != nil {
		t.Logf("new session (may need login): %v", err)
	}
}

// TestLiveClaudeLoad reopens a real historical Claude session by its scanned id.
func TestLiveClaudeLoad(t *testing.T) {
	id := os.Getenv("CODEBAY_CLAUDE_SESSION")
	cwd := os.Getenv("CODEBAY_CLAUDE_CWD")
	if id == "" || cwd == "" {
		t.Skip("set CODEBAY_CLAUDE_SESSION and CODEBAY_CLAUDE_CWD")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	var replayed int
	client, err := Start(ctx, Config{
		Argv: []string{"npx", "-y", "@agentclientprotocol/claude-agent-acp@0.113.0"},
		Dir:  cwd,
		OnUpdate: func(u Update) {
			if u.SessionUpdate == "user_message_chunk" || u.SessionUpdate == "agent_message_chunk" {
				replayed++
			}
		},
		OnPermission: func(PermissionRequest) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	init, err := client.Initialize(ctx, "test")
	if err != nil {
		t.Fatalf("initialize: %v (stderr %s)", err, client.Stderr())
	}
	t.Logf("loadSession capability: %v", init.AgentCapabilities.CanLoadSession())
	info, err := client.LoadSession(ctx, id, cwd, nil, init.AgentCapabilities)
	if err != nil {
		t.Fatalf("load: %v (stderr %s)", err, client.Stderr())
	}
	t.Logf("loaded session %s, replayed chunks=%d", info.SessionID, replayed)
}

// TestLivePermissionModes dumps the permission-related config/modes an agent
// advertises, to show that ACP permission presets are agent-specific.
func TestLivePermissionModes(t *testing.T) {
	name := os.Getenv("CODEBAY_ACP_LIVE")
	argv := map[string][]string{
		"claude":   {"npx", "-y", "@agentclientprotocol/claude-agent-acp@0.113.0"},
		"opencode": {"opencode", "acp"},
		"codex":    {"npx", "-y", "@agentclientprotocol/codex-acp@2.12.1"},
	}[name]
	if argv == nil {
		t.Skip("set CODEBAY_ACP_LIVE=claude|opencode|codex")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	client, err := Start(ctx, Config{Argv: argv, Dir: os.TempDir(), OnUpdate: func(u Update) {
		if u.SessionUpdate == "config_option_update" {
			for _, o := range ParseConfigOptions(u.ConfigOptions) {
				if o.Category == "mode" || o.Category == "approval" {
					t.Logf("[%s] update mode config id=%s cur=%s", name, o.ID, o.CurrentValue)
					for _, v := range o.Options {
						t.Logf("    %s = %s", v.Value, v.Name)
					}
				}
			}
		}
	}, OnPermission: func(PermissionRequest) (string, bool) { return "", false }})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Initialize(ctx, "t"); err != nil {
		t.Fatal(err)
	}
	info, err := client.NewSession(ctx, os.TempDir(), nil)
	if err != nil {
		t.Logf("session err (may need login): %v", err)
		return
	}
	for _, o := range info.Config {
		if o.Category == "mode" || o.Category == "approval" {
			t.Logf("[%s] mode config id=%s cur=%s", name, o.ID, o.CurrentValue)
			for _, v := range o.Options {
				t.Logf("    %s = %s", v.Value, v.Name)
			}
		}
	}
	t.Logf("[%s] session modes=%d current=%s", name, len(info.Modes), info.CurrentMode)
	for _, m := range info.Modes {
		t.Logf("    mode %s = %s", m.ID, m.Name)
	}
}

// TestLiveDSHModes dumps everything DSH advertises (modes + all config) at
// session start and during a turn, to see how its presets are exposed.
func TestLiveDSHModes(t *testing.T) {
	if os.Getenv("CODEBAY_ACP_LIVE") != "dsh" {
		t.Skip("set CODEBAY_ACP_LIVE=dsh")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	client, err := Start(ctx, Config{Argv: []string{"dsh", "--profile", "acp"}, Dir: os.TempDir(),
		OnUpdate: func(u Update) {
			switch u.SessionUpdate {
			case "current_mode_update":
				t.Logf("MODE UPDATE: %s", u.CurrentModeID)
			case "config_option_update":
				for _, o := range ParseConfigOptions(u.ConfigOptions) {
					t.Logf("CONFIG UPDATE id=%s cat=%s cur=%s opts=%d", o.ID, o.Category, o.CurrentValue, len(o.Options))
					for _, v := range o.Options {
						t.Logf("    %s = %s", v.Value, v.Name)
					}
				}
			}
		},
		OnPermission: func(PermissionRequest) (string, bool) { return "", false }})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Initialize(ctx, "t"); err != nil {
		t.Fatal(err)
	}
	info, err := client.NewSession(ctx, os.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("AT START modes=%d current=%q", len(info.Modes), info.CurrentMode)
	for _, m := range info.Modes {
		t.Logf("  mode %s = %s", m.ID, m.Name)
	}
	for _, o := range info.Config {
		t.Logf("  config id=%s cat=%s opts=%d", o.ID, o.Category, len(o.Options))
	}
	_, _ = client.Prompt(ctx, info.SessionID, []ContentBlock{{Type: "text", Text: "reply ok"}})
}
