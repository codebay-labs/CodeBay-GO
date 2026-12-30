package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// waitInlineEdit waits until the daemon round trip settles and returns the
// final inline edit state.
func waitInlineEdit(t *testing.T, app *App) inlineEditState {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		app.stateMu.Lock()
		ie := *app.inlineEdit
		app.stateMu.Unlock()
		if !ie.busy {
			return ie
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("inline edit request did not settle")
	return inlineEditState{}
}

func newInlineEditTestApp(t *testing.T, serverURL string, key string) (*App, *editor.State) {
	t.Helper()
	daemon := isolateDaemonData(t)
	app := &App{}
	wireTestRPC(t, app)
	if key != "" {
		if err := daemon.call(context.Background(), protocol.MethodAIKeySet, map[string]any{"key": key}, nil); err != nil {
			t.Fatalf("seed AI key: %v", err)
		}
	}
	app.settingsValues = map[string]any{
		"ai": map[string]any{"baseURL": serverURL, "model": "test-model"},
	}
	text := "func f() { return 1 }"
	state := &editor.State{Buffer: editor.NewBuffer(text)}
	tab := &readerTab{state: state, path: "main.go"}
	app.readerActive = tab
	app.inlineEdit = &inlineEditState{
		open:     true,
		tab:      tab,
		state:    state,
		version:  state.Buffer.Version(),
		start:    0,
		end:      len(text),
		original: text,
		prompt:   "return 2 instead",
	}
	return app, state
}

func newNESServer(t *testing.T, status int, content string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != http.StatusOK {
			http.Error(w, "upstream failed", status)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message": map[string]any{"content": content},
			}},
		})
	}))
	t.Cleanup(server.Close)
	return server
}

// TestInlineEditUsesDaemonRPC drives Inline Edit end to end: the app posts the
// selection and context to ai.inlineEdit and shows the cleaned replacement the
// daemon returns.
func TestInlineEditUsesDaemonRPC(t *testing.T) {
	server := newNESServer(t, http.StatusOK, "<edit>\nreturn 2\n</edit>")
	app, _ := newInlineEditTestApp(t, server.URL, "sk-test")

	app.submitInlineEdit()
	ie := waitInlineEdit(t, app)
	if ie.err != "" {
		t.Fatalf("inline edit failed: %s", ie.err)
	}
	if strings.TrimSpace(ie.result) != "return 2" || !ie.hasDiff {
		t.Fatalf("result = %q, hasDiff = %v; want the cleaned edit", ie.result, ie.hasDiff)
	}
}

// TestInlineEditMapsMissingKeyToSettingsHint keeps the configuration prompt for
// callers without a key instead of leaking the daemon's wire error.
func TestInlineEditMapsMissingKeyToSettingsHint(t *testing.T) {
	server := newNESServer(t, http.StatusOK, "<edit>return 2</edit>")
	app, _ := newInlineEditTestApp(t, server.URL, "")

	app.submitInlineEdit()
	ie := waitInlineEdit(t, app)
	want := tr("请先在设置 → AI 里配置服务器、模型与密钥。", "Configure server, model, and API key in Settings → AI first.")
	if ie.err != want {
		t.Fatalf("error = %q, want the settings hint %q", ie.err, want)
	}
}

// TestInlineEditShowsUpstreamError keeps other failures visible instead of
// rewriting them into the configuration prompt.
func TestInlineEditShowsUpstreamError(t *testing.T) {
	server := newNESServer(t, http.StatusInternalServerError, "")
	app, _ := newInlineEditTestApp(t, server.URL, "sk-test")

	app.submitInlineEdit()
	ie := waitInlineEdit(t, app)
	if ie.err == "" {
		t.Fatal("upstream failure produced no error")
	}
	if strings.Contains(ie.err, "请先在设置") || strings.Contains(ie.err, "Settings → AI") {
		t.Fatalf("upstream failure was reported as missing configuration: %q", ie.err)
	}
}
