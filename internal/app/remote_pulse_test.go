package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestRemoteBackendAliveVouchesFresh pins the heartbeat contract: a fresh probe
// skips the round trip, a stale one pays it, and a dead dial reads as dead.
func TestRemoteBackendAliveVouchesFresh(t *testing.T) {
	b := &remoteBackend{host: "cc", transport: newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
		return nil, errors.New("tunnel dead")
	})}
	if b.alive() {
		t.Fatal("a never-probed backend with a dead dial must not read alive")
	}
	b.lastAlive.Store(time.Now().UnixNano())
	if !b.alive() {
		t.Fatal("a fresh heartbeat must vouch without a round trip")
	}
	b.lastAlive.Store(time.Now().Add(-2 * remoteHeartbeat).UnixNano())
	if b.alive() {
		t.Fatal("a stale vouch with a dead dial must probe and read dead")
	}
}

// TestEnsureRemoteBackendRebuildsDeadTunnel pins the wake path: a cached
// backend whose tunnel died is dropped and the finished bootstrap's replacement
// is returned, not the closed pipe.
func TestEnsureRemoteBackendRebuildsDeadTunnel(t *testing.T) {
	state := homeTestApp(t)
	dir, err := os.MkdirTemp("/tmp", "codebay-pulse-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := &startServer{started: make(chan map[string]any, 1)}
	listener, err := ipc.Listen(filepath.Join(dir, "d.sock"), server)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := dialAgentClient(filepath.Join(dir, "d.sock"), func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	fresh := &remoteBackend{host: "cc", agent: client, transport: newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
		return dialDaemon(ctx, filepath.Join(dir, "d.sock"))
	})}
	fresh.lastAlive.Store(time.Now().UnixNano())
	dead := &remoteBackend{host: "cc", transport: newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
		return nil, errors.New("tunnel dead")
	})}
	state.remotes = map[string]*remoteBackend{"cc": dead}
	boot := &remoteBoot{done: make(chan struct{}), b: fresh}
	close(boot.done)
	state.remoteBoots = map[string]*remoteBoot{"cc": boot}
	got, err := state.ensureRemoteBackend("cc")
	if err != nil || got != fresh {
		t.Fatalf("a dead tunnel must return the bootstrap replacement: %v", err)
	}
	if state.remoteBackendFor("cc") != nil {
		t.Fatal("the corpse must stay unregistered; the boot owner inserts its own")
	}
}
