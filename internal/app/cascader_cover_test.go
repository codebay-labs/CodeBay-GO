package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestCatalogCoverAllowsPickingModelAndThought(t *testing.T) {
	state := homeTestApp(t)
	wireTestRPC(t, state)
	state.settingsValues = map[string]any{"agents": []any{
		"deepSeek", map[string]any{"kind": "deepSeek", "isEnabled": true, "acpMode": true},
	}}
	state.toggleAgent("deepSeek")

	state.saveCatalog(&Tab{remote: "", AgentKind: "deepSeek", WorkspacePath: state.projectList[0].Path}, acpservice.MetaEvent{
		Config: []acp.ConfigOption{
			{
				ID:           "model",
				Category:     "model",
				CurrentValue: "m1",
				Options: []acp.ConfigValue{
					{Value: "m1", Name: "DeepSeek-V4-Pro", GroupName: "DeepSeek Account"},
					{Value: "m2", Name: "Qwen4 Max", GroupName: "Xiaoduo"},
				},
			},
			{
				ID:           "thought_level",
				Category:     "thought_level",
				CurrentValue: "low",
				Options: []acp.ConfigValue{
					{Value: "low", Name: "Low"},
					{Value: "high", Name: "High"},
				},
			},
		},
	})

	dir, err := os.MkdirTemp("", "codebay-catstart-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := &startServer{started: make(chan map[string]any, 1)}
	sock := filepath.Join(dir, "d.sock")
	listener, err := ipc.Listen(sock, server)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := dialAgentClient(sock, func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	state.agentRPC = client

	state.ensureBlankTab()
	state.ensureCoverSession()
	tab := state.coverTab()
	if tab == nil {
		t.Fatal("catalog-backed cover must attach so coverTab() is non-nil")
	}
	select {
	case <-server.started:
		t.Fatal("fresh catalog must skip cover pre-start")
	case <-time.After(50 * time.Millisecond):
	}
	if tab.AgentKind != "deepSeek" || tab.AgentName != "DeepSeek" {
		t.Fatalf("unexpected cover agent: kind=%q name=%q", tab.AgentKind, tab.AgentName)
	}

	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	if !tt.HasText("DeepSeek-V4-Pro · Low") {
		t.Fatalf("capsule should reflect catalog model and thought; texts = %v", tt.Texts())
	}

	// Open the cascader and pick another model.
	capBtn, ok := tt.AccessByRole(ui.RoleButton, "DeepSeek")
	if !ok {
		t.Fatalf("identity capsule button missing; texts = %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: capBtn.Bounds.X + capBtn.Bounds.W/2, Y: capBtn.Bounds.Y + capBtn.Bounds.H/2})
	tt.Frame()

	row, ok := tt.AccessByRole(ui.RoleButton, "Qwen4 Max")
	if !ok {
		t.Fatalf("model row button missing; texts = %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: row.Bounds.X + row.Bounds.W/2, Y: row.Bounds.Y + row.Bounds.H/2})
	tt.Frame()
	if state.cascaderOpen {
		t.Fatal("picking a model must close the cascader")
	}
	if got := tab.agentConfig[0].CurrentValue; got != "m2" {
		t.Fatalf("model CurrentValue = %q, want m2", got)
	}
	if got := tab.pendingConfig["model"]; got != "m2" {
		t.Fatalf("pendingConfig[model] = %q, want m2", got)
	}
	if !tt.HasText("Qwen4 Max · Low") {
		t.Fatalf("capsule did not update after model pick; texts = %v", tt.Texts())
	}

	// Re-open the cascader and pick another thinking level.
	capBtn, ok = tt.AccessByRole(ui.RoleButton, "DeepSeek")
	if !ok {
		t.Fatal("identity capsule missing on reopen")
	}
	tt.ClickAt(ui.Point{X: capBtn.Bounds.X + capBtn.Bounds.W/2, Y: capBtn.Bounds.Y + capBtn.Bounds.H/2})
	tt.Frame()

	highBtn, ok := tt.AccessByRole(ui.RoleButton, "High")
	if !ok {
		t.Fatalf("thought_level High button missing; texts = %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: highBtn.Bounds.X + highBtn.Bounds.W/2, Y: highBtn.Bounds.Y + highBtn.Bounds.H/2})
	tt.Frame()
	if state.cascaderOpen {
		t.Fatal("picking a thought level must close the cascader")
	}
	if got := tab.agentConfig[1].CurrentValue; got != "high" {
		t.Fatalf("thought_level CurrentValue = %q, want high", got)
	}
	if got := tab.pendingConfig["thought_level"]; got != "high" {
		t.Fatalf("pendingConfig[thought_level] = %q, want high", got)
	}
	if !tt.HasText("Qwen4 Max · High") {
		t.Fatalf("capsule did not update after thought pick; texts = %v", tt.Texts())
	}

	// Verify first send forwards model and thought_level in agent.start.
	tab.agentDraft = "hello"
	state.sendCover(tab)
	select {
	case params := <-server.started:
		if got, _ := params["model"].(string); got != "m2" {
			t.Fatalf("agent.start model = %q, want m2", got)
		}
		if got, _ := params["thought_level"].(string); got != "high" {
			t.Fatalf("agent.start thought_level = %q, want high", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for agent.start")
	}
}

func TestCascaderShowsSetupPromptInsteadOfSpinning(t *testing.T) {
	t.Run("failed cover", func(t *testing.T) {
		state := homeTestApp(t)
		// Resolve the isolated daemon before any render-triggered worker can
		// race TempDir cleanup or observe a subsequent test HOME.
		wireTestRPC(t, state)
		state.toggleAgent("codex")
		state.coverFails = 3
		state.coverError = "authentication required (-32000)"
		state.cascaderOpen = true
		tt := ui.NewTester(state.View, 1280, 820)
		tt.Frame()
		if tt.HasText("正在加载 Codex 的模型…") {
			t.Fatal("failed cover must stop spinning")
		}
		if !tt.HasText("无法加载 Codex 的模型") {
			t.Fatalf("missing failure heading; texts = %v", tt.Texts())
		}
		if !tt.HasText("codex login") {
			t.Fatalf("missing codex login hint; texts = %v", tt.Texts())
		}
		if !tt.HasText("配置后可选") {
			t.Fatalf("missing thinking setup hint; texts = %v", tt.Texts())
		}
		cfgBtn, ok := tt.AccessByRole(ui.RoleButton, "去配置")
		if !ok {
			t.Fatalf("missing 去配置 button; texts = %v", tt.Texts())
		}
		tt.ClickAt(ui.Point{X: cfgBtn.Bounds.X + cfgBtn.Bounds.W/2, Y: cfgBtn.Bounds.Y + cfgBtn.Bounds.H/2})
		tt.Frame()
		if state.cascaderOpen {
			t.Fatal("去配置 must close the cascader")
		}
		if !state.settingsOpen || state.settingsPage != settingsPageIndex("agents") {
			t.Fatalf("去配置 must open agent settings: open=%v page=%d", state.settingsOpen, state.settingsPage)
		}
	})

	t.Run("ready without models", func(t *testing.T) {
		state := homeTestApp(t)
		// Resolve the isolated daemon before any render-triggered worker can
		// race TempDir cleanup or observe a subsequent test HOME.
		wireTestRPC(t, state)
		state.toggleAgent("codex")
		state.ensureBlankTab()
		tab := state.runs.Get(state.activeTab)
		state.runs.AttachCover(tab, "codex", "Codex")
		tab.agentStatus = acpservice.StatusReady
		state.cascaderOpen = true
		tt := ui.NewTester(state.View, 1280, 820)
		tt.Frame()
		if tt.HasText("正在加载 Codex 的模型…") {
			t.Fatal("ready cover with no models must stop spinning")
		}
		if !tt.HasText("未检测到 Codex 的可用模型") {
			t.Fatalf("missing no-models heading; texts = %v", tt.Texts())
		}
		if !tt.HasText("codex login") {
			t.Fatalf("missing codex login hint; texts = %v", tt.Texts())
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, "重试"); !ok {
			t.Fatalf("missing 重试 button; texts = %v", tt.Texts())
		}
	})

	t.Run("load timeout", func(t *testing.T) {
		oldTimeout := coverModelLoadTimeout
		coverModelLoadTimeout = 50 * time.Millisecond
		t.Cleanup(func() { coverModelLoadTimeout = oldTimeout })

		state := homeTestApp(t)
		// Resolve the isolated daemon before any render-triggered worker can
		// race TempDir cleanup or observe a subsequent test HOME.
		wireTestRPC(t, state)
		state.toggleAgent("codex")
		state.coverStartedAt = time.Now().Add(-200 * time.Millisecond)
		state.cascaderOpen = true
		tt := ui.NewTester(state.View, 1280, 820)
		tt.Frame()
		if tt.HasText("正在加载 Codex 的模型…") {
			t.Fatal("timed out cover must stop spinning")
		}
		if !tt.HasText("加载 Codex 模型超时") {
			t.Fatalf("missing timeout heading; texts = %v", tt.Texts())
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, "去配置"); !ok {
			t.Fatalf("missing 去配置 button; texts = %v", tt.Texts())
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, "重试"); !ok {
			t.Fatalf("missing 重试 button; texts = %v", tt.Texts())
		}
	})
}
