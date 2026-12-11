package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestRestartRemoteDaemonRetiresBusyDaemon pins the no-idle-wait contract: an
// updated bundle retires the running daemon even while a terminal and an agent
// session live in it. Waiting for idle let old daemons serve stale code for
// hours (the empty-history regression).
func TestRestartRemoteDaemonRetiresBusyDaemon(t *testing.T) {
	a := homeTestApp(t)
	dir, err := os.MkdirTemp("/tmp", "codebay-restart-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	logPath := filepath.Join(dir, "ssh.log")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> '" + logPath + "'\n" +
		"case \" $* \" in *pgrep*) echo RESTARTED: 4242;; *) echo STARTED;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	server := &startServer{
		started:       make(chan map[string]any, 1),
		listSessions:  []map[string]any{{"id": "tab-1", "status": "ready"}},
		listTerminals: []map[string]any{{"id": "t1", "title": "shell"}},
	}
	socket := filepath.Join(dir, "d.sock")
	listener, err := ipc.Listen(socket, server)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := dialAgentClient(socket, func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	b := &remoteBackend{host: "cc", agent: client, wsPort: 1, transport: newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
		return dialDaemon(ctx, socket)
	})}
	a.remotes = map[string]*remoteBackend{"cc": b}
	a.restartRemoteDaemon("cc")
	if a.remoteBackendFor("cc") != nil {
		t.Fatal("a busy daemon was not retired: the upgrade would wait for an idle that never comes")
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "pgrep") {
		t.Fatalf("stop script never ran: %q", raw)
	}
}
