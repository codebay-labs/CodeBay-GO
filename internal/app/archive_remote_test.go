package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestArchiveRemoteSessionRoutesToDaemon pins the empty-rail regression: a
// remote archive must go to the daemon's index and reload the rail from the
// daemon, not from the local index (which holds no remote rows and would
// replace the rail with an empty list).
func TestArchiveRemoteSessionRoutesToDaemon(t *testing.T) {
	a := homeTestApp(t)
	a.projectList = []projects.Project{{ID: "p1", Name: "Harbor", Path: "/remote/keban", Remote: "cc"}}
	dir, err := os.MkdirTemp("/tmp", "codebay-archive-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := &startServer{
		started:      make(chan map[string]any, 1),
		archived:     make(chan map[string]any, 1),
		listed:       make(chan struct{}, 1),
		sessionsList: []map[string]any{{"id": "keep", "projectID": "p1", "title": "留下的"}},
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
	b.lastAlive.Store(time.Now().UnixNano())
	b.staleChecked = true
	a.remotes = map[string]*remoteBackend{"cc": b}
	a.index = nil
	a.archiveSession(a.projectList[0], agentsession.AgentSession{ID: "gone", ProjectID: "p1", Agent: agentsession.OpenCode})
	select {
	case p := <-server.archived:
		if p["id"] != "gone" || p["project_id"] != "p1" {
			t.Fatalf("archive params = %v", p)
		}
		if s, _ := p["stable_identity"].(string); s == "" {
			t.Fatal("archive without stable identity would not stick in the daemon index")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("remote archive never reached the daemon")
	}
	select {
	case <-server.listed:
	case <-time.After(5 * time.Second):
		t.Fatal("rail was not reloaded from the daemon after archiving")
	}
}
