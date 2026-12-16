package daemoncmd

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/proxyconfig"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

func TestApplyDaemonProxyReadsSettings(t *testing.T) {
	t.Cleanup(func() { _ = proxyconfig.Configure(proxyconfig.Config{Mode: proxyconfig.ModeSystem}) })
	store := settings.Open(filepath.Join(t.TempDir(), "settings.json"))
	if _, err := store.Patch(map[string]any{
		"proxy": map[string]any{"mode": "custom", "url": "http://127.0.0.1:7890"},
	}); err != nil {
		t.Fatal(err)
	}
	applyDaemonProxy(store)
	req, _ := http.NewRequest(http.MethodGet, "https://api.openai.com/v1", nil)
	if got, err := proxyconfig.Proxy(req); err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
		t.Fatalf("daemon proxy = %v, %v", got, err)
	}
	if _, err := store.Patch(map[string]any{
		"proxy": map[string]any{"mode": "direct"},
	}); err != nil {
		t.Fatal(err)
	}
	applyDaemonProxy(store)
	if got, err := proxyconfig.Proxy(req); err != nil || got != nil {
		t.Fatalf("daemon proxy after direct = %v, %v", got, err)
	}
}
