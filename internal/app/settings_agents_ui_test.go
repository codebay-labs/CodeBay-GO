package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

func settingsAgentsTester(t *testing.T, values map[string]any) (*App, *ui.Tester) {
	t.Helper()
	settingsTestHome(t)
	state := New()
	state.settingsValues = values
	state.OpenSettingsPageForRender(settingsPageIndex("agents"))
	tt := ui.NewTester(state.SettingsViewForRender(), 1060, 720)
	tt.Frame()
	return state, tt
}

func TestAgentSettingsSearchAndFiltersRespond(t *testing.T) {
	kinds := launch.BuiltinKinds()
	missingPath := filepath.Join(t.TempDir(), "missing-agent")
	entries := make([]any, 0, len(kinds)*2)
	installed := map[string]bool{}
	names := map[string]string{}
	for i, kind := range kinds {
		path := "/bin/sh"
		if i%2 == 1 {
			path = missingPath
		} else {
			installed[string(kind)] = true
		}
		entries = append(entries, string(kind), map[string]any{"executablePath": path})
		if agent, err := launch.Builtin(kind); err == nil {
			names[string(kind)] = agent.Name
		} else {
			names[string(kind)] = string(kind)
		}
	}
	values := map[string]any{"agents": entries}
	state, tt := settingsAgentsTester(t, values)
	var search *ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && strings.Contains(info.Placeholder, "搜索 Agent") {
			item := info
			search = &item
			break
		}
	}
	if search == nil {
		t.Fatalf("agent search field missing: %+v", tt.AccessAll())
	}
	if search.Bounds.W < 200 {
		t.Fatalf("agent search field width = %.1f, want >= 200", search.Bounds.W)
	}
	tt.ClickAt(ui.Point{X: search.Bounds.X + search.Bounds.W/2, Y: search.Bounds.Y + search.Bounds.H/2})
	tt.Type("codex")
	tt.Frame()
	tt.Frame()
	if !strings.EqualFold(state.agentQuery, "codex") {
		t.Fatalf("agentQuery = %q, want codex", state.agentQuery)
	}
	for kind, name := range names {
		visible := tt.HasText(name)
		want := strings.Contains(strings.ToLower(name), "codex")
		if visible != want {
			t.Errorf("search codex: %s visible=%v, want %v (texts=%v)", name, visible, want, tt.Texts())
		}
		_ = kind
	}

	for _, filter := range []string{"missing", "installed", "all"} {
		_, tt := settingsAgentsTester(t, values)
		label := map[string]string{"missing": "未安装", "installed": "已安装", "all": "全部"}[filter]
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %s: %v", label, err)
		}
		tt.Frame()
		tt.Frame()
		for kind, name := range names {
			visible := tt.HasText(name)
			want := filter == "all" || (filter == "installed") == installed[kind]
			if visible != want {
				t.Errorf("filter %s: %s visible=%v, want %v", filter, name, visible, want)
			}
		}
	}
}

func TestAISettingsSendButtonShowsResultWithoutProject(t *testing.T) {
	settingsTestHome(t)
	keyPath := ai.NewKeyStore().Path()
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte("sk-test"), 0o600); err != nil {
		t.Fatal(err)
	}
	requests := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case requests <- struct{}{}:
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"pong"}}]}`))
	}))
	defer srv.Close()

	state := New()
	state.settingsValues = map[string]any{"ai": map[string]any{"baseURL": srv.URL, "model": "test-model"}}
	state.activeProject = ""
	state.OpenSettingsPageForRender(settingsPageIndex("ai"))
	tt := ui.NewTester(state.SettingsViewForRender(), 1060, 720)
	tt.Frame()
	if err := tt.Click("发一次"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if tt.HasText("连接正常") {
			select {
			case <-requests:
			default:
				t.Fatal("connection OK shown without reaching the AI server")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("AI send produced no result; texts=%v", tt.Texts())
}
func TestAgentVersionProbeRepaintsSettings(t *testing.T) {
	kind := string(launch.BuiltinKinds()[0])
	oldVal, hadVal := agentVersionCache.Load(kind)
	oldPending, hadPending := agentVersionPending.Load(kind)
	agentVersionCache.Delete(kind)
	agentVersionPending.Store(kind, true)
	t.Cleanup(func() {
		if hadVal {
			agentVersionCache.Store(kind, oldVal)
		} else {
			agentVersionCache.Delete(kind)
		}
		if hadPending {
			agentVersionPending.Store(kind, oldPending)
		} else {
			agentVersionPending.Delete(kind)
		}
	})
	values := map[string]any{"agents": []any{kind, map[string]any{"executablePath": "/bin/sh"}}}
	_, tt := settingsAgentsTester(t, values)
	if tt.HasText("9.9.9-probe") {
		t.Fatal("version present before the probe returned")
	}
	agentVersionCache.Store(kind, "9.9.9-probe")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("9.9.9-probe") {
		t.Fatalf("probed version did not repaint the agents page; texts=%v", tt.Texts())
	}
}
