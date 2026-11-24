package completion_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/completion"
	"github.com/codebay-labs/codebay-go/internal/paths"
)

// TestLiveServer is the one check that cannot be faked: it asks the server the
// app is configured with for both predictions, which keeps the request shapes
// honest and catches a gateway that answers differently from the spec.
//
//	CODEBAY_LIVE_COMPLETION=1 go test ./internal/completion/ -run Live -v
func TestLiveServer(t *testing.T) {
	if os.Getenv("CODEBAY_LIVE_COMPLETION") == "" {
		t.Skip("set CODEBAY_LIVE_COMPLETION=1 to ask the real server")
	}
	key := ai.NewKeyStore().Load()
	if key == "" {
		t.Skip("no ai-key file")
	}
	settings := liveSettings(t)
	chat, err := settings.ChatCompletionsURL()
	if err != nil {
		t.Fatalf("chat endpoint: %v", err)
	}
	fim := completion.FIMEndpointFor(settings.BaseURL)
	config := completion.DefaultConfig()
	client := completion.NewClient()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	t.Logf("server %s, model %s", settings.BaseURL, settings.Model)

	const text = "package demo\n\nfunc add(a, b int) int {\n\treturn a + "
	request := completion.FIMRequest{
		Model:     settings.Model,
		Key:       key,
		Prompt:    completion.FIMPrompt("//", "demo.go", text),
		Suffix:    "\n}\n",
		MaxTokens: 32,
		Stop:      []string{"\n"},
	}
	request.Endpoint = fim
	started := time.Now()
	continuation, err := client.FIM(ctx, request, 0)
	if err != nil {
		var refusal *ai.Error
		if !errors.As(err, &refusal) || refusal.Status != http.StatusNotFound {
			t.Fatalf("fill-in-the-middle: %v", err)
		}
		// A server that serves chat alone has no completions endpoint; the app
		// continues over chat there, so the test does too.
		t.Logf("no completions endpoint at %s: continuing over chat", fim)
		request.Endpoint = chat
		continuation, err = client.FIMChat(ctx, request, 0)
		if err != nil {
			t.Fatalf("chat continuation: %v", err)
		}
	}
	t.Logf("continuation in %s: %q", time.Since(started), continuation)
	if strings.TrimSpace(continuation) == "" {
		t.Fatal("the server continued with nothing")
	}

	// The scene users hit first: a comment line, then the start of a
	// declaration. A chat model may answer with the line's start again;
	// cleaning has to drop that echo or the editor shows "func func".
	const typed = `// 生成一个排序方法
func `
	prefixed := completion.FIMPrompt("//", "demo.go", typed)
	echo := completion.FIMRequest{
		Model:     settings.Model,
		Key:       key,
		Prompt:    completion.FIMChatUser(prefixed, ""),
		MaxTokens: 64,
		Stop:      []string{"\n"},
	}
	echo.Endpoint = chat
	declared := time.Now()
	raw, err := client.FIMChat(ctx, echo, 0)
	if err != nil {
		t.Fatalf("chat continuation of a declaration: %v", err)
	}
	cleaned := completion.CleanFIM(raw, prefixed, "", true)
	t.Logf("declaration in %s, raw: %q, cleaned: %q", time.Since(declared), raw, cleaned)
	if cleaned == "" {
		t.Error("the declaration got no continuation")
	}
	if strings.HasPrefix(cleaned, "func ") {
		t.Errorf("the cleaned answer repeats the typed line start: %q", cleaned)
	}
	cursor := len(text)
	region := completion.NextEditRegion(text, cursor, config.NES)
	answer, err := client.NES(ctx, completion.NESRequest{
		Endpoint:  chat,
		Model:     settings.Model,
		Key:       key,
		System:    completion.NESSystem,
		User:      completion.NESUser("demo.go", "go", region, ""),
		MaxTokens: completion.NESMaxTokens(region.Text),
	}, 0)
	if err != nil {
		t.Fatalf("next edit: %v", err)
	}
	t.Logf("next edit: %q", completion.CleanNES(answer))
	if strings.TrimSpace(answer) == "" {
		t.Fatal("the server answered the next-edit prompt with nothing")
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
