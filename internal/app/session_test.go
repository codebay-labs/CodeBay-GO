package app

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/ipc"
)

// TestShellTabPrints walks a real shell through a tab: open it, type a command,
// and wait for its output.
func TestShellTabPrints(t *testing.T) {
	sessions := NewSessions(func(fn func()) { fn() }, func() terminal.Options { return terminal.Options{} })
	tab, err := sessions.OpenShell("/tmp")
	if err != nil {
		t.Fatalf("open shell: %v", err)
	}
	defer sessions.CloseAll()

	tester := ui.NewTester(func() {
		terminal.View(tab.Term()).Style(s.Width(s.Fill), s.Height(s.Fill))
	}, 640, 400)
	for i := 0; i < 5; i++ {
		tester.Frame()
	}

	tab.Term().Send([]byte("echo codebay-go-test\n"))
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		if strings.Contains(tab.Term().Text(), "codebay-go-test") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("shell never printed the marker: %q", tab.Term().Text())
}

// TestCloseTabDoesNotWaitForDaemon proves closing a session tab drops it at
// once: ending the session is the daemon's work, and one that is slow to answer
// must not hold the window on a close.
func TestCloseTabDoesNotWaitForDaemon(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() { serverConn.Close() })
	hold := make(chan struct{})
	go func() {
		for {
			frame, err := ipc.ReadFrame(serverConn)
			if err != nil {
				return
			}
			switch frame.Type {
			case ipc.TypeHello:
				_ = ipc.WriteFrame(serverConn, ipc.Frame{Type: ipc.TypeWelcome,
					Payload: fakeJSON(t, map[string]any{"version": ipc.ProtocolVersion, "epoch": 1})})
			case ipc.TypeKill:
				// A daemon busy with its sessions answers late.
				<-hold
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := newDaemonClient(ctx, clientConn)
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	defer client.Close()

	sessions := NewSessions(func(fn func()) { fn() }, nil)
	sessions.mu.Lock()
	sessions.tabs = append(sessions.tabs, &Tab{ID: "tab-1", daemon: newDaemonConn(client, "sess-1")})
	sessions.mu.Unlock()

	start := time.Now()
	sessions.Close("tab-1")
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("close waited %v for the daemon", elapsed)
	}
	if sessions.Get("tab-1") != nil {
		t.Fatal("the tab is still listed after its close")
	}
	close(hold)
}
