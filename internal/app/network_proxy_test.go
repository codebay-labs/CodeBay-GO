package app

import (
	"net/http"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/proxyconfig"
	"github.com/codebay-labs/codebay-go/internal/settings"
	"github.com/codebay-labs/codebay-go/internal/updateproxy"
)

func TestSettingsGeneralNetworkProxySection(t *testing.T) {
	settingsTestHome(t)
	state := New()
	state.settingsPage = settingsPageIndex("general")
	st := ui.NewTester(state.settingsWindowView, 720, 640)
	st.Frame()

	for _, want := range []string{"网络代理", "代理模式", "跟随系统", "不使用代理", "自定义代理"} {
		if !st.HasText(want) {
			t.Fatalf("General page missing %q; texts = %v", want, st.Texts())
		}
	}

	// Custom mode reveals the URL field; an invalid URL renders the hint.
	doc, err := settings.Open(paths.SettingsFile()).Patch(map[string]any{
		"proxy": map[string]any{"mode": "custom", "url": "127.0.0.1:7890"},
	})
	if err != nil {
		t.Fatal(err)
	}
	state.settingsValues = doc.Values
	state.refreshSettings()
	st.Frame()
	if !st.HasText("代理地址") {
		t.Fatalf("custom proxy mode missing URL row; texts = %v", st.Texts())
	}
	if !st.HasText("请输入有效的代理地址（例如 http://127.0.0.1:7890 或 socks5://127.0.0.1:1080）") {
		t.Fatalf("invalid proxy URL missing validation note; texts = %v", st.Texts())
	}

	doc, err = settings.Open(paths.SettingsFile()).Patch(map[string]any{
		"proxy": map[string]any{"mode": "custom", "url": "socks5://127.0.0.1:1080"},
	})
	if err != nil {
		t.Fatal(err)
	}
	state.settingsValues = doc.Values
	state.refreshSettings()
	st.Frame()
	if st.HasText("请输入有效的代理地址（例如 http://127.0.0.1:7890 或 socks5://127.0.0.1:1080）") {
		t.Fatal("valid socks5 proxy URL still shows the validation note")
	}
}

func TestApplyUpdateProxyFollowsNetworkProxy(t *testing.T) {
	settingsTestHome(t)
	oldSet := setUpdaterHTTPClient
	var applied []*http.Client
	setUpdaterHTTPClient = func(c *http.Client) { applied = append(applied, c) }
	t.Cleanup(func() {
		setUpdaterHTTPClient = oldSet
		_ = proxyconfig.Configure(proxyconfig.Config{Mode: proxyconfig.ModeSystem})
	})

	state := New()
	state.reload()
	if len(applied) != 1 {
		t.Fatalf("reload installed %d updater clients, want 1", len(applied))
	}

	// Direct update source under the system proxy still uses mygo's default.
	doc, err := state.settingsStore.Patch(map[string]any{
		"updates": map[string]any{"source": updateproxy.SourceDirect},
	})
	if err != nil {
		t.Fatal(err)
	}
	state.settingsValues = doc.Values
	state.applyUpdateProxy()
	if len(applied) != 2 || applied[1] != nil {
		t.Fatalf("system proxy direct source = %v, want nil client", applied)
	}

	// Switching the global proxy to direct installs a direct updater client,
	// and the shared transport used by AI/quota follows the same choice.
	doc, err = state.settingsStore.Patch(map[string]any{
		"proxy": map[string]any{"mode": proxyconfig.ModeDirect},
	})
	if err != nil {
		t.Fatal(err)
	}
	state.settingsValues = doc.Values
	state.applyUpdateProxy()
	if len(applied) != 3 || applied[2] == nil {
		t.Fatalf("direct network proxy did not install updater client: %v", applied)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://api.openai.com/v1", nil)
	if got, err := applied[2].Transport.(*http.Transport).Proxy(req); err != nil || got != nil {
		t.Fatalf("updater proxy in direct mode = %v, %v", got, err)
	}
	if got, err := proxyconfig.Proxy(req); err != nil || got != nil {
		t.Fatalf("shared proxy in direct mode = %v, %v", got, err)
	}

	// A custom URL routes remote requests through it.
	doc, err = state.settingsStore.Patch(map[string]any{
		"proxy": map[string]any{"mode": proxyconfig.ModeCustom, "url": "http://127.0.0.1:7890"},
	})
	if err != nil {
		t.Fatal(err)
	}
	state.settingsValues = doc.Values
	state.applyUpdateProxy()
	if len(applied) != 4 || applied[3] == nil {
		t.Fatalf("custom network proxy installed %d clients, want 4", len(applied))
	}
	if got, err := proxyconfig.Proxy(req); err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
		t.Fatalf("shared proxy in custom mode = %v, %v", got, err)
	}
	reqLocal, _ := http.NewRequest(http.MethodGet, "http://localhost:8080/health", nil)
	if got, err := proxyconfig.Proxy(reqLocal); err != nil || got != nil {
		t.Fatalf("local request bypass = %v, %v", got, err)
	}
}
