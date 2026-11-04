package aiapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type fakeAI struct {
	reply string
	code  int
	body  string
	seen  *http.Request
}

func newServiceWithAI(t *testing.T, fake *fakeAI) (*Service, *ai.Settings) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.seen = r
		w.Header().Set("Content-Type", "application/json")
		if fake.code != 0 && fake.code != http.StatusOK {
			w.WriteHeader(fake.code)
			if fake.body != "" {
				_, _ = w.Write([]byte(fake.body))
			}
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": fake.reply}}},
		})
	}))
	t.Cleanup(server.Close)

	keyPath := filepath.Join(t.TempDir(), "ai-key")
	if err := os.WriteFile(keyPath, []byte("sk-test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := New()
	svc.KeyStoreFor(ai.KeyStoreIn(filepath.Dir(keyPath)))
	svc.ClientFor(ai.NewClient())
	return svc, &ai.Settings{BaseURL: server.URL, Model: "test-model"}
}

func completeParamsFor(t *testing.T, settings ai.Settings, mode string) json.RawMessage {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"mode": mode, "settings": settings,
		"language": "English", "request": "aider",
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestCompleteRejectsUnconfigured(t *testing.T) {
	svc, _ := newServiceWithAI(t, &fakeAI{reply: "ok"})
	body, _ := json.Marshal(map[string]any{"mode": "plugin", "settings": map[string]any{}})
	_, err := svc.Complete(context.Background(), body)
	if err == nil {
		t.Fatal("expected invalid params")
	}
	var coded *protocol.Error
	if !errorsAs(err, &coded) || coded.Code != protocol.CodeInvalidParams {
		t.Fatalf("err %v", err)
	}
}

func TestCompleteRequiresKey(t *testing.T) {
	svc := &Service{keyStore: ai.KeyStoreIn(t.TempDir()), client: ai.NewClient()}
	settings := ai.Settings{BaseURL: "http://127.0.0.1:1", Model: "m"}
	_, err := svc.Complete(context.Background(), completeParamsFor(t, settings, "plugin"))
	if err == nil {
		t.Fatal("expected unauthorized")
	}
	var coded *protocol.Error
	if !errorsAs(err, &coded) || coded.Code != protocol.CodeUnauthorized {
		t.Fatalf("err %v", err)
	}
}

func TestPluginModeReturnsText(t *testing.T) {
	svc, settings := newServiceWithAI(t, &fakeAI{reply: "{\"id\":\"aider\"}"})
	got, err := svc.Complete(context.Background(), completeParamsFor(t, *settings, "plugin"))
	if err != nil {
		t.Fatal(err)
	}
	result := got.(completeResult)
	if !strings.Contains(result.Text, "aider") {
		t.Fatalf("text %q", result.Text)
	}
}

func TestUnknownModeIsInvalid(t *testing.T) {
	svc, settings := newServiceWithAI(t, &fakeAI{reply: "x"})
	_, err := svc.Complete(context.Background(), completeParamsFor(t, *settings, "nope"))
	if err == nil {
		t.Fatal("expected invalid params")
	}
}

func TestHTTPStatusBecomesInternal(t *testing.T) {
	svc, settings := newServiceWithAI(t, &fakeAI{code: 429, body: "slow down"})
	_, err := svc.Complete(context.Background(), completeParamsFor(t, *settings, "plugin"))
	if err == nil {
		t.Fatal("expected an error")
	}
	var coded *protocol.Error
	if !errorsAs(err, &coded) || coded.Code != protocol.CodeInternal {
		t.Fatalf("err %v", err)
	}
	if !strings.Contains(coded.Message, "slow down") {
		t.Fatalf("message %q", coded.Message)
	}
}

// commitRepo stages one file, which is the smallest commit-message input.
func commitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-q", "-m", "init")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	return dir
}

func TestCommitMessageDescribesStagedChanges(t *testing.T) {
	dir := commitRepo(t)
	fake := &fakeAI{reply: "feat(a): add a line"}
	svc, settings := newServiceWithAI(t, fake)
	body, _ := json.Marshal(map[string]any{
		"mode": "commit_message", "directory": dir, "settings": settings,
	})
	got, err := svc.Complete(context.Background(), body)
	if err != nil {
		t.Fatal(err)
	}
	result := got.(completeResult)
	if result.Files != 1 || !strings.Contains(result.Text, "feat(a)") {
		t.Fatalf("result %+v", result)
	}
	if fake.seen == nil || !strings.Contains(fake.seen.Header.Get("Authorization"), "sk-test") {
		t.Fatalf("request headers %v", fake.seen)
	}
}

func TestCommitMessageRequiresStagedChanges(t *testing.T) {
	dir := commitRepo(t)
	if _, err := exec.Command("git", "-C", dir, "reset", "-q", "HEAD").CombinedOutput(); err != nil {
		t.Fatal(err)
	}
	svc, settings := newServiceWithAI(t, &fakeAI{reply: "x"})
	body, _ := json.Marshal(map[string]any{
		"mode": "commit_message", "directory": dir, "settings": settings,
	})
	_, err := svc.Complete(context.Background(), body)
	if err == nil {
		t.Fatal("expected invalid params")
	}
	var coded *protocol.Error
	if !errorsAs(err, &coded) || coded.Code != protocol.CodeInvalidParams {
		t.Fatalf("err %v", err)
	}
}

func TestSplitPatchByFile(t *testing.T) {
	patch := "diff --git a/one.txt b/one.txt\n--- a/one.txt\n+++ b/one.txt\n@@ -1 +1 @@\n-a\n+b\n" +
		"diff --git a/two.txt b/two.txt\n--- a/two.txt\n+++ b/two.txt\n@@ -1 +1 @@\n-c\n+d\n"
	sections := splitPatchByFile(patch)
	if len(sections) != 2 {
		t.Fatalf("sections %v", sections)
	}
	if !strings.Contains(sections["one.txt"], "+b") || !strings.Contains(sections["two.txt"], "+d") {
		t.Fatalf("sections %v", sections)
	}
}

func errorsAs(err error, target **protocol.Error) bool {
	for err != nil {
		if e, ok := err.(*protocol.Error); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func TestRewriteModeReturnsText(t *testing.T) {
	svc, settings := newServiceWithAI(t, &fakeAI{reply: "Rewrite the login form to validate email."})
	body, err := json.Marshal(map[string]any{
		"mode": "rewrite", "settings": settings,
		"draft": "fix login", "attachments": []string{"Sources/Login.swift"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.Complete(context.Background(), body)
	if err != nil {
		t.Fatal(err)
	}
	result := got.(completeResult)
	if result.Text != "Rewrite the login form to validate email." {
		t.Fatalf("text %q", result.Text)
	}
}

func TestRewriteModeRequiresADraft(t *testing.T) {
	svc, settings := newServiceWithAI(t, &fakeAI{reply: "x"})
	body, _ := json.Marshal(map[string]any{
		"mode": "rewrite", "settings": settings, "draft": "   ",
	})
	if _, err := svc.Complete(context.Background(), body); err == nil {
		t.Fatal("an empty draft was accepted")
	}
}

func TestRewriteMessagePutsTheDraftLast(t *testing.T) {
	message := ai.RewriteMessage("fix login", []string{"a.swift"}, ai.Context{ProjectPath: "/tmp/app"})
	if !strings.HasSuffix(message, "fix login") {
		t.Fatalf("message does not end with the draft: %q", message)
	}
	if !strings.Contains(message, "a.swift") {
		t.Fatalf("attachments missing: %q", message)
	}
	if strings.Index(message, "/tmp/app") > strings.Index(message, "fix login") {
		t.Fatal("the project came after the draft")
	}
}

func TestTrimDraftCutsAndSaysSo(t *testing.T) {
	long := strings.Repeat("line\n", ai.RewriteBudget)
	cut, truncated := ai.TrimDraft(long)
	if !truncated {
		t.Fatal("a draft past the budget was not reported as cut")
	}
	if len(cut) > ai.RewriteBudget+len(ai.TruncationMarker)+1 {
		t.Fatalf("cut is %d bytes", len(cut))
	}
}
