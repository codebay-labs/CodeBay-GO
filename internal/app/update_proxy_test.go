package app

import (
	"net/http"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/settings"
	"github.com/codebay-labs/codebay-go/internal/updateproxy"
)

func TestApplyUpdateProxyTracksSettingChanges(t *testing.T) {
	settingsTestHome(t)
	var applied []*http.Client
	oldSet := setUpdaterHTTPClient
	setUpdaterHTTPClient = func(c *http.Client) { applied = append(applied, c) }
	t.Cleanup(func() { setUpdaterHTTPClient = oldSet })

	state := New()
	state.reload()
	if len(applied) != 1 || applied[0] == nil {
		t.Fatalf("default auto source did not install proxy client: %v", applied)
	}
	if _, ok := applied[0].Transport.(*updateproxy.Transport); !ok {
		t.Fatalf("transport = %T, want *updateproxy.Transport", applied[0].Transport)
	}

	// Unrelated applyUpdateProxy calls keep the existing transport and its
	// remembered working mirror.
	state.applyUpdateProxy()
	if len(applied) != 1 {
		t.Fatalf("unchanged config re-installed client: calls=%d", len(applied))
	}

	// Switching to direct restores mygo's default client (nil).
	doc, err := state.settingsStore.Patch(map[string]any{
		"updates": map[string]any{"source": updateproxy.SourceDirect},
	})
	if err != nil {
		t.Fatal(err)
	}
	state.settingsValues = doc.Values
	state.applyUpdateProxy()
	if len(applied) != 2 || applied[1] != nil {
		t.Fatalf("direct source = %v, want nil client", applied)
	}

	// Invalid custom URL falls back to nil client cleanly.
	doc, err = state.settingsStore.Patch(map[string]any{
		"updates": map[string]any{
			"source":      updateproxy.SourceCustom,
			"customProxy": "http://not-https.example.com",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	state.settingsValues = doc.Values
	state.applyUpdateProxy()
	if len(applied) != 3 || applied[2] != nil {
		t.Fatalf("invalid custom URL = %v, want nil fallback", applied)
	}

	// Valid custom URL installs a custom transport.
	doc, err = state.settingsStore.Patch(map[string]any{
		"updates": map[string]any{
			"source":      updateproxy.SourceCustom,
			"customProxy": "https://mirror.example.com/gh",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	state.settingsValues = doc.Values
	state.applyUpdateProxy()
	if len(applied) != 4 || applied[3] == nil {
		t.Fatalf("valid custom URL did not install client: %v", applied)
	}
}

func TestSettingsGeneralUpdatesSection(t *testing.T) {
	settingsTestHome(t)
	checked := 0
	oldCheck := checkForUpdatesFunc
	oldSet := setUpdaterHTTPClient
	checkForUpdatesFunc = func() { checked++ }
	setUpdaterHTTPClient = func(*http.Client) {}
	t.Cleanup(func() {
		checkForUpdatesFunc = oldCheck
		setUpdaterHTTPClient = oldSet
	})

	state := New()
	state.settingsPage = settingsPageIndex("general")
	st := ui.NewTester(state.settingsWindowView, 720, 640)
	st.Frame()

	for _, want := range []string{"软件更新", "更新源", "自动（国内镜像优先）", "立即检查"} {
		if !st.HasText(want) {
			t.Fatalf("General page missing %q; texts = %v", want, st.Texts())
		}
	}

	st.Scroll(ui.Point{X: 500, Y: 450}, 0, 480)
	st.Frame()
	if err := st.Click("立即检查"); err != nil {
		t.Fatal(err)
	}
	st.Frame()
	if checked != 1 {
		t.Fatalf("checkForUpdates called %d times, want 1", checked)
	}

	// Switching to custom with an invalid URL renders the proxy input and error hint.
	doc, err := settings.Open(paths.SettingsFile()).Patch(map[string]any{
		"updates": map[string]any{
			"source":      updateproxy.SourceCustom,
			"customProxy": "http://bad.example.com",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	state.settingsValues = doc.Values
	state.refreshSettings()
	st.Frame()
	if !st.HasText("代理地址") {
		t.Fatalf("custom mode missing Proxy URL row; texts = %v", st.Texts())
	}
	if !st.HasText("请输入有效的 https:// 代理地址（例如 https://ghfast.top/）") {
		t.Fatalf("invalid custom URL missing validation note; texts = %v", st.Texts())
	}
}
