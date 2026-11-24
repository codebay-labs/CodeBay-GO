package ai_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/paths"
)

// TestLiveComplete asks the configured server what the AI page's test button
// asks it, so a gateway that wants a header, or refuses a field, shows up here
// before it shows up in the window.
//
//	CODEBAY_LIVE_COMPLETION=1 go test ./internal/ai/ -run Live -v
func TestLiveComplete(t *testing.T) {
	if os.Getenv("CODEBAY_LIVE_COMPLETION") == "" {
		t.Skip("set CODEBAY_LIVE_COMPLETION=1 to ask the real server")
	}
	key := ai.NewKeyStore().Load()
	if key == "" {
		t.Skip("no ai-key file")
	}
	settings := liveSettings(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	reply, err := ai.NewClient().Complete(ctx, settings, "Reply with exactly: ok", "", key)
	if err != nil {
		t.Fatalf("%s: %v", settings.BaseURL, err)
	}
	t.Logf("reply: %q", reply)
	if strings.TrimSpace(reply) == "" {
		t.Fatal("the server answered nothing")
	}
}

// liveSettings reads the ai block of the app's settings file, the way the app
// does, so the test asks the server the user configured.
func liveSettings(t *testing.T) ai.Settings {
	t.Helper()
	settings := ai.DefaultSettings()
	data, err := os.ReadFile(paths.SettingsFile())
	if err != nil {
		t.Logf("no settings file at %s: %v", paths.SettingsFile(), err)
		return settings
	}
	var document struct {
		AI json.RawMessage `json:"ai"`
	}
	if err := json.Unmarshal(data, &document); err != nil || len(document.AI) == 0 {
		t.Logf("settings file has no ai block: %v", err)
		return settings
	}
	if err := json.Unmarshal(document.AI, &settings); err != nil {
		t.Fatalf("ai block: %v", err)
	}
	return settings
}
