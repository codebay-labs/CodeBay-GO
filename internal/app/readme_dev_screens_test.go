package app

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/lspapi"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/settings"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

// TestREADMEDevScreens renders the actual desktop app with a disposable Harbor
// repository and the in-process daemon. It is opt-in; never reads real sessions.
func TestREADMEDevScreens(t *testing.T) {
	output := os.Getenv("CODEBAY_README_DEV_CAPTURE")
	if output == "" {
		t.Skip("set CODEBAY_README_DEV_CAPTURE")
	}
	settingsTestHome(t)
	daemon := isolateDaemonData(t)
	scratch, err := os.MkdirTemp("/tmp", "codebay-harbor-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(scratch) })
	root := filepath.Join(scratch, "Harbor")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string { t.Helper(); return dockGit(t, root, args...) }
	git("init", "-b", "main")
	git("config", "user.name", "Harbor Studio")
	git("config", "user.email", "studio@harbor.example")
	write("go.mod", "module example.com/harbor\n\ngo 1.23\n")
	write("README.md", "# Harbor Gateway\n\nA fictional order-event gateway for interface demonstration.\n")
	write(".gitignore", ".env\n/bin/\n")
	write("cmd/harbor/main.go", `package main
import ("log"; "net/http")
func main() { log.Fatal(http.ListenAndServe(":8080", nil)) }
`)
	write("internal/login/login.go", `package login

import "context"

func (c *Client) Login(ctx context.Context) error {
    return c.doLogin(ctx)
}
`)
	write("internal/login/client.go", `package login

import ("context"; "errors")

type Client struct { endpoint string }
var ErrLoginFailed = errors.New("login failed")
func (c *Client) doLogin(ctx context.Context) error { return ctx.Err() }
`)
	write("internal/orders/retry.go", `package orders

import (
    "context"
    "errors"
    "time"
)

const maxBackoff = 30 * time.Second

// Delivery tracks one reliable order callback.
type Delivery struct {
    OrderID string
    Attempt int
}

// NextBackoff returns a bounded exponential delay for a failed callback.
func NextBackoff(attempt int) time.Duration {
    if attempt < 1 {
        attempt = 1
    }
    delay := time.Second << (attempt - 1)
    if delay > maxBackoff {
        return maxBackoff
    }
    return delay
}

// Retry waits for the next delivery attempt without blocking cancellation.
func Retry(ctx context.Context, delivery *Delivery) error {
    if delivery == nil {
        return errors.New("missing delivery")
    }
    delivery.Attempt++
    timer := time.NewTimer(NextBackoff(delivery.Attempt))
    defer timer.Stop()
    select {
    case <-ctx.Done():
        return ctx.Err()
    case <-timer.C:
        return nil
    }
}
`)
	write("internal/orders/callback.go", "package orders\n\ntype Callback struct { EventID string; OrderID string }\n")
	write("internal/api/handler.go", "package api\n\nimport \"net/http\"\n\nfunc Handler(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusAccepted) }\n")
	write("docs/architecture.md", "# Harbor architecture\n\nHTTP ingress → idempotent callback → retry queue.\n")
	write("config/harbor.yaml", "server:\n  port: 8080\nretry:\n  max_attempts: 3\n")
	git("add", ".")
	git("commit", "-m", "chore: bootstrap Harbor gateway")
	stages := []struct{ author, subject, file, body string }{
		{"Mia Chen", "feat(api): propagate request IDs", "internal/api/request_id.go", "package api\n\nconst RequestIDHeader = \"X-Request-ID\"\n"},
		{"Evan Lin", "feat(orders): add retry queue and delayed delivery", "internal/orders/queue.go", "package orders\n\ntype RetryQueue struct { Pending []Delivery }\n"},
		{"Nora Wu", "docs: describe gateway architecture and callbacks", "docs/callbacks.md", "# Callback contract\n\nEvery callback includes an event identifier.\n"},
		{"Evan Lin", "feat(auth): add session lifetime policy", "internal/login/session.go", "package login\n\nimport \"time\"\n\nconst sessionTTL = 15*time.Minute\n"},
		{"Mia Chen", "test(orders): cover exponential backoff limits", "internal/orders/retry_test.go", "package orders\n\nimport \"testing\"\n\nfunc TestBackoff(t *testing.T) { if NextBackoff(1) <= 0 { t.Fatal(\"invalid backoff\") } }\n"},
		{"Nora Wu", "chore(ci): document build and smoke checks", "docs/development.md", "# Development\n\nRun go test ./... before opening a review.\n"},
		{"Evan Lin", "feat(api): validate callback idempotency keys", "internal/api/idempotency.go", "package api\n\nconst IdempotencyHeader = \"Idempotency-Key\"\n"},
		{"Mia Chen", "fix(orders): preserve delivery ID on retry", "internal/orders/delivery.go", "package orders\n\nfunc deliveryID(id string) string { return \"event-\"+id }\n"},
		{"Nora Wu", "docs: clarify callback retry policy", "docs/order-retry.md", "# Order retries\n\nExponential backoff starts at one second, capped at 30 seconds.\n"},
		{"Mia Chen", "feat(observability): add delivery outcome counters", "internal/api/metrics.go", "package api\n\ntype DeliveryCounters struct { Success, Retried, Failed uint64 }\n"},
	}
	for i, s := range stages {
		date := time.Now().AddDate(0, 0, -(len(stages) - i)).Format(time.RFC3339)
		t.Setenv("GIT_AUTHOR_DATE", date)
		t.Setenv("GIT_COMMITTER_DATE", date)
		write(s.file, s.body)
		git("add", s.file)
		git("commit", "--author", s.author+" <dev@harbor.example>", "-m", s.subject)
		if i == 3 {
			git("tag", "v0.4.0")
			git("branch", "release/0.4")
		}
		if i == 6 {
			git("branch", "feat/order-retry")
		}
		if i == 8 {
			git("tag", "v0.5.0")
		}
	}
	t.Setenv("GIT_AUTHOR_DATE", time.Now().Add(-4*time.Hour).Format(time.RFC3339))
	t.Setenv("GIT_COMMITTER_DATE", time.Now().Add(-4*time.Hour).Format(time.RFC3339))
	git("switch", "-c", "feat/callback-observability", "HEAD~2")
	write("internal/api/trace.go", "package api\n\nconst TraceHeader = \"X-Trace-ID\"\n")
	git("add", "internal/api/trace.go")
	git("commit", "--author", "Nora Wu <dev@harbor.example>", "-m", "feat(api): attach callback trace headers")
	git("switch", "main")
	git("merge", "--no-ff", "feat/callback-observability", "-m", "Merge feature: callback observability")
	git("switch", "-c", "feat/login-retry")
	write("internal/login/retry_policy.go", "package login\n\nimport \"time\"\n\nconst maxAttempts = 3\nconst retryDelay = 200*time.Millisecond\n")
	git("add", ".")
	git("commit", "--author", "Evan Lin <dev@harbor.example>", "-m", "feat(login): introduce bounded retry policy")
	write("internal/login/login.go", `package login

import (
    "context"
    "time"
)

func (c *Client) Login(ctx context.Context) error {
    for attempt := 0; attempt < 3; attempt++ {
        if err := c.doLogin(ctx); err == nil { return nil }
        time.Sleep(time.Duration(1<<attempt) * 200 * time.Millisecond)
    }
    return ErrLoginFailed
}
`)
	write("internal/api/handler.go", "package api\n\nimport \"net/http\"\n\nfunc Handler(w http.ResponseWriter, r *http.Request) {\n    if r.Header.Get(IdempotencyHeader)==\"\" { w.WriteHeader(http.StatusBadRequest); return }\n    w.WriteHeader(http.StatusAccepted)\n}\n")
	write("internal/login/login_test.go", "package login\n\nimport \"testing\"\n\nfunc TestRetryPolicy(t *testing.T) { if maxAttempts!=3 { t.Fatal(\"unexpected attempts\") } }\n")
	git("add", "internal/api/handler.go", "internal/login/login_test.go")
	write("docs/order-retry.md", "# Order retries\n\nExponential backoff starts at one second, capped at 30 seconds.\nRetry cancellation follows the request context.\n")
	write("docs/release-notes.md", "# Next release\n\n- Login retry policy\n- Idempotent callbacks\n- Better request tracing\n")
	// All project and Git access now flows through the same registered daemon services as tests.
	manager := lspapi.New(lspapi.Options{ProjectRoots: func() []string { return []string{root} }})
	t.Cleanup(manager.Close)
	ls := lspapi.NewService(manager)
	daemon.reg.RegisterWithMeta(protocol.MethodLSPDocumentOpen, rpc.ScopedMeta(true, true, protocol.ScopeWorkspaceRead).HostRouted(), ls.DocumentOpen)
	daemon.reg.RegisterWithMeta(protocol.MethodLSPDocumentClose, rpc.ScopedMeta(true, true, protocol.ScopeWorkspaceRead).HostRouted(), ls.DocumentClose)
	daemon.reg.RegisterWithMeta(protocol.MethodLSPDocumentChange, rpc.ScopedMeta(true, true, protocol.ScopeWorkspaceRead).HostRouted(), ls.DocumentChange)
	daemon.reg.RegisterWithMeta(protocol.MethodLSPDocumentSync, rpc.ScopedMeta(true, true, protocol.ScopeWorkspaceRead).HostRouted(), ls.DocumentSync)
	daemon.reg.RegisterWithMeta(protocol.MethodLSPStatus, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead).HostRouted(), ls.Status)
	daemon.reg.RegisterWithMeta(protocol.MethodLSPDiagnosticsGet, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead).HostRouted(), ls.DiagnosticsGet)
	daemon.reg.RegisterWithMeta(protocol.MethodLSPWorkspaceList, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead).HostRouted(), ls.WorkspaceList)
	daemon.reg.RegisterWithMeta(protocol.MethodLSPDocumentSymbols, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead).HostRouted(), ls.DocumentSymbols)
	daemon.reg.RegisterWithMeta(protocol.MethodLSPInlayHints, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead).HostRouted(), ls.InlayHints)
	p := projects.Project{ID: "harbor", Name: "Harbor", Path: root}
	addTestProject(t, p)
	agents := []any{}
	for _, kind := range []string{"claudeCode", "codex", "openCode", "deepSeek", "antigravity"} {
		agents = append(agents, kind, map[string]any{"kind": kind, "isEnabled": true})
	}
	if _, err := settings.Open(paths.SettingsFile()).Patch(map[string]any{"autoScan": false, "language": "zh-Hans", "appearance": "light", "lastProjectID": "harbor", "agentSetupOffered": true, "agents": agents}); err != nil {
		t.Fatal(err)
	}
	a := New()
	t.Cleanup(a.closeChannels)
	wireTestRPC(t, a)
	a.Reload()
	a.ForceLightForRender()
	a.ForceLanguageForRender("zh-Hans")
	a.projectList = []projects.Project{p}
	a.activeProject = p.ID
	a.railCollapsed = false
	a.dockCollapsed = false
	a.ExpandForRender("Harbor")
	tt := ui.NewTester(a.View, 1600, 980)
	wait := func(label string, ready func() bool) {
		t.Helper()
		dockWait(t, label, func() bool { tt.Frame(); return ready() })
	}
	wait("initial project scan", func() bool { return !a.loading[p.ID] })
	now := time.Now()
	sessions := []agentsession.AgentSession{}
	for i, s := range []struct {
		title string
		kind  agentsession.AgentKind
	}{{"登录失败重试与测试覆盖", agentsession.DeepSeek}, {"订单回调重复消费排查", agentsession.Codex}, {"网关鉴权中间件重构", agentsession.ClaudeCode}, {"补充 OpenAPI 字段说明", agentsession.OpenCode}, {"缓存过期与观测指标", agentsession.Antigravity}} {
		n := 8 + i*2
		fp := filepath.Join(scratch, fmt.Sprintf("session-%d.json", i))
		if e := os.WriteFile(fp, []byte(fmt.Sprintf(`{"id":%q,"title":%q}`, fmt.Sprintf("harbor-demo-%d", i), s.title)), 0644); e != nil {
			t.Fatal(e)
		}
		url := agentsession.FileURLForPath(fp)
		sessions = append(sessions, agentsession.AgentSession{ID: fmt.Sprintf("harbor-demo-%d", i), Agent: s.kind, ProjectID: p.ID, Title: s.title, LastActiveAt: now.Add(-time.Duration(i+1) * time.Hour), MessageCount: &n, FileURL: &url})
	}
	a.SeedSessionsForRender(p.ID, sessions)
	save := func(name string) {
		t.Helper()
		tt.Frame()
		for _, v := range tt.Texts() {
			if strings.Contains(v, "method_not_found") || strings.Contains(v, "connection refused") {
				t.Fatalf("invalid frame %s: %v", name, tt.Texts())
			}
		}
		if err := os.MkdirAll(output, 0755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(output, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err = png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s", name)
	}
	a.SetModeForRender(int(workspace.Agent))
	a.OpenAgentForRender(root)
	a.ConfigureAgentSplitForRender()
	wait("ACP review and diff", func() bool {
		return tt.HasText("登录失败时看一下重试逻辑，顺手把测试补上。") || tt.HasText("login.go")
	})
	save("agent-workbench.png")
	a.SetModeForRender(int(workspace.Code))
	for _, dir := range []string{"internal", "internal/login", "internal/orders", "internal/api", "cmd", "cmd/harbor", "docs", "config"} {
		a.ExpandTreeFolderForRender(dir)
	}
	a.OpenFileForRender("internal/orders/retry.go")
	wait("editor source and explorer", func() bool { return tt.HasText("retry.go") && tt.HasText("internal") })
	dockWait(t, "real editor language service", func() bool {
		tt.Frame()
		if a.readerActive != nil && a.readerActive.lspHint != "" {
			t.Fatalf("LSP fixture: %s", a.readerActive.lspHint)
		}
		return a.readerActive != nil && a.readerActive.lspOpen
	})
	tt.Frame()
	save("editor-lsp.png")
	a.OpenWorkbenchForRender()
	wait("Git repositories, working tree, commits and selected file detail", func() bool {
		st := a.workbench
		return st != nil && st.loaded && st.log != nil && st.log.loaded && len(st.log.entries) >= 10 && st.log.detail != nil && !st.log.detail.loading && !st.log.detail.inlineLoading && st.log.detail.inlinePatch != nil && st.log.detail.inlineErr == ""
	})
	a.workbench.draft = "fix(login): respect context cancellation during retries"
	tt.Frame()
	save("git-workbench.png")
}
