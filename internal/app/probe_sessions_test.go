package app

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/codebay-labs/codebay-go/internal/agentsapi"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestProbeRemoteSessions answers "why is the remote history empty" against a
// live server: scan with the app exact params, then with bare params, and list
// after each. Env-gated like TestProbeRemoteServer; never restarts the daemon.
func TestProbeRemoteSessions(t *testing.T) {
	host := os.Getenv("CODEBAY_REMOTE_PROBE")
	if host == "" {
		t.Skip("set CODEBAY_REMOTE_PROBE=user@host:port")
	}
	path := os.Getenv("CODEBAY_PROBE_PATH")
	if path == "" {
		t.Skip("set CODEBAY_PROBE_PATH=/remote/project")
	}
	id := os.Getenv("CODEBAY_PROBE_ID")
	if id == "" {
		id = "probe-keban"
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
	t.Logf("settings: err=%v keys=%d", err, len(values))
	list := func(tag string) {
		var sess struct {
			Sessions []struct {
				ID      string  `json:"id"`
				Title   string  `json:"title"`
				FileURL *string `json:"fileURL"`
			} `json:"sessions"`
			Count int `json:"count"`
		}
		if err := b.transport.rpc(ctx, protocol.MethodSessionsList, map[string]any{"project_id": id, "limit": 10}, &sess); err != nil {
			t.Fatalf("%s sessions.list: %v", tag, err)
		}
		t.Logf("%s: count=%d", tag, sess.Count)
		for _, s := range sess.Sessions {
			t.Logf("  %s %q fileURL=%v", s.ID, s.Title, s.FileURL)
		}
	}
	if os.Getenv("CODEBAY_PROBE_LISTONLY") != "" {
		list("list-only")
		var found struct {
			Sessions []struct {
				ID        string `json:"id"`
				ProjectID string `json:"projectID"`
				Title     string `json:"title"`
			} `json:"sessions"`
		}
		if err := b.transport.rpc(ctx, protocol.MethodSessionsSearch, map[string]any{"query": "看看", "limit": 10}, &found); err != nil {
			t.Fatalf("sessions.search: %v", err)
		}
		for _, s := range found.Sessions {
			t.Logf("search hit: project=%s id=%s %q", s.ProjectID, s.ID, s.Title)
		}
		return
	}
	var out any
	params := agentsapi.ScanParams{
		ProjectID:   id,
		ProjectPath: path,
		Agents:      scanAgentSettings(values),
		Custom:      scanDefinitions(values),
	}
	t.Logf("app-style agents params: %+v", params.Agents)
	if err := b.transport.rpc(ctx, protocol.MethodAgentsScan, params, &out); err != nil {
		t.Fatalf("app-style agents.scan: %v", err)
	}
	t.Logf("app-style scan out: %+v", out)
	list("after app-style scan")
	if err := b.transport.rpc(ctx, protocol.MethodAgentsScan, map[string]any{"project_id": id, "project_path": path}, &out); err != nil {
		t.Fatalf("bare agents.scan: %v", err)
	}
	list("after bare scan")
	var status any
	if err := b.transport.rpc(ctx, "index.status", map[string]any{}, &status); err != nil {
		t.Logf("index.status: %v", err)
	} else {
		t.Logf("index.status: %+v", status)
	}
}
