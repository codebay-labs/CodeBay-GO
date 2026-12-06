package app

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestAgentSessionHoldsProcess checks which listed sessions may block an idle
// daemon restart: corpses must not, or a failed tab freezes upgrades forever.
func TestAgentSessionHoldsProcess(t *testing.T) {
	for _, status := range []string{acpservice.StatusStarting, acpservice.StatusRunning, acpservice.StatusNeedsInput, acpservice.StatusReady} {
		if !agentSessionHoldsProcess(status) {
			t.Fatalf("%s must block a restart", status)
		}
	}
	for _, status := range []string{acpservice.StatusFailed, acpservice.StatusClosed} {
		if agentSessionHoldsProcess(status) {
			t.Fatalf("%s must not block a restart", status)
		}
	}
}

// TestProbeRemoteServer drives the real bootstrap against the user's server:
// tunnel, WebSocket, remote files and a remote terminal.
func TestProbeRemoteServer(t *testing.T) {
	host := os.Getenv("CODEBAY_REMOTE_PROBE")
	if host == "" {
		t.Skip("set CODEBAY_REMOTE_PROBE=user@host:port")
	}
	a := &App{runs: NewSessions(func(f func()) { f() }, func() terminal.Options { return terminal.Options{} })}
	b, err := a.ensureRemoteBackend(host)
	if err != nil {
		t.Fatal(err)
	}
	defer a.closeRemotes()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	values, err := b.cachedSettings()
	if err != nil || values == nil {
		t.Fatalf("remote settings: err=%v values=%v", err, values != nil)
	}
	t.Logf("remote settings keys: %d", len(values))
	req := launch.Request{
		Agent: launch.CustomAgent("custom:probe", "Probe", launch.Template{
			Executable:   "sh",
			NewArguments: []string{"-c", "echo {prompt}"},
		}),
		Project:   launch.Project{Name: "probe", Path: "/home/wujianhua"},
		Directory: "/home/wujianhua",
	}
	spec, err := a.resolveRemoteLaunch(b, req, nil, "resolved-on-server")
	if err != nil {
		t.Fatalf("remote launch resolve: %v", err)
	}
	t.Logf("resolved argv: %q cwd: %s", spec.Argv, spec.Cwd)
	if spec.Cwd != "/home/wujianhua" || !strings.HasPrefix(spec.Executable(), "/") {
		t.Fatalf("remote launch did not resolve on the server: %#v", spec)
	}
	var tree files.Tree
	if err := b.transport.rpc(ctx, protocol.MethodFilesList, map[string]any{"directory": "/home/wujianhua"}, &tree); err != nil {
		t.Fatalf("remote files.list: %v", err)
	}
	t.Logf("remote files: %d paths", len(tree.Paths))
	var text files.Text
	if err := b.transport.rpc(ctx, protocol.MethodFilesRead, map[string]any{"directory": "/home/wujianhua", "path": ".bashrc"}, &text); err != nil {
		t.Logf("remote files.read .bashrc: %v", err)
	} else {
		t.Logf("remote .bashrc: %d bytes", text.Bytes)
	}
	a.remoteRoots.rebuild([]projects.Project{{ID: "probe", Path: "/home/wujianhua/xiaoduo", Remote: host}})
	repos, err := a.wbDiscoverRepos(ctx, projects.Project{ID: "probe", Path: "/home/wujianhua/xiaoduo", Remote: host})
	if err != nil {
		t.Fatalf("remote git.repos: %v", err)
	}
	t.Logf("remote repos under xiaoduo: %d", len(repos))
	if len(repos) > 0 {
		reader, rerr := a.gitReader()
		if rerr != nil {
			t.Fatal(rerr)
		}
		status, serr := reader.ReadStatus(ctx, repos[0].Path)
		if serr != nil {
			t.Fatalf("remote git status on %s: %v", repos[0].Path, serr)
		}
		t.Logf("remote repo %s branch %s changes %d", repos[0].Name, status.Branch, len(status.Changes))
	}
	a.restartRemoteIfIdle(host)
	// The restart retires the backend that was just exercised; reconnect to
	// prove the replacement daemon and tunnel come up on the same port.
	b, err = a.ensureRemoteBackend(host)
	if err != nil {
		t.Fatalf("reconnect after restart: %v", err)
	}
	var scanOut any
	if err := b.transport.rpc(ctx, protocol.MethodAgentsScan, map[string]any{"project_id": "probe", "project_path": "/home/wujianhua/xiaoduo"}, &scanOut); err != nil {
		t.Fatalf("remote agents.scan: %v", err)
	}
	var sess struct {
		Sessions []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"sessions"`
	}
	if err := b.transport.rpc(ctx, protocol.MethodSessionsList, map[string]any{"project_id": "probe", "limit": 10}, &sess); err != nil {
		t.Fatalf("remote sessions.list: %v", err)
	}
	t.Logf("remote history: %d sessions", len(sess.Sessions))
	if len(sess.Sessions) == 0 {
		t.Fatal("remote history empty after scan")
	}
	conn, id, err := b.transport.spawn(ctx, launch.Spec{Argv: []string{"sh", "-c", "echo hello-from-server; pwd; uname -s; sleep 3"}, WorkspacePath: "/home/wujianhua"})
	if err != nil {
		t.Fatalf("remote spawn: %v", err)
	}
	t.Logf("spawned %s", id)
	conn.prepare(nil)
	var out []byte
	buf := make([]byte, 4096)
	for {
		n, err := conn.Read(buf)
		out = append(out, buf[:n]...)
		if err != nil {
			break
		}
	}
	t.Logf("remote output: %q", string(out))
	if !strings.Contains(string(out), "hello-from-server") || !strings.Contains(string(out), "Linux") {
		t.Fatal("the remote terminal did not run on the server")
	}
}
