package app

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/egoist/mygo/plugins/terminal"

	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/tabs"
)

// fakeDaemonDialer answers each dial with a fresh client over a net.Pipe whose
// far side runs the scripted fake daemon.
func fakeDaemonDialer(t *testing.T, fake *fakeDaemon) daemonDialer {
	return func(ctx context.Context) (*daemonClient, error) {
		clientConn, serverConn := net.Pipe()
		t.Cleanup(func() { serverConn.Close() })
		go func() {
			fake := newFakeDaemon(serverConn)
			// This test types and resizes after attaching, so the scripted exit
			// waits for both rather than racing them.
			fake.deferExit = true
			fake.run(t)
		}()
		return newDaemonClient(ctx, clientConn)
	}
}

// TestDaemonTransportSpawnsAndReads proves the display side: spawn, attach, the
// stream the terminal draws, input and resize back, and detach on close.
func TestDaemonTransportSpawnsAndReads(t *testing.T) {
	transport := newDaemonTransport(fakeDaemonDialer(t, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, id, err := transport.spawn(ctx, launch.Spec{Argv: []string{"claude"}, WorkspacePath: "/tmp/work"})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if id != "sess-1" {
		t.Fatalf("id = %q", id)
	}
	if _, err := conn.Write([]byte("ls\n")); err != nil {
		t.Fatalf("input: %v", err)
	}
	if err := conn.Resize(100, 40); err != nil {
		t.Fatalf("resize: %v", err)
	}

	conn.prepare(nil)
	stream, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(stream), "screen") || !strings.Contains(string(stream), "more") {
		t.Fatalf("stream = %q, want the snapshot and what followed", stream)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

// TestDaemonTransportListsLiveSessions covers the restore path: what the daemon
// still holds is listed over a connection that is closed afterwards.
func TestDaemonTransportListsLiveSessions(t *testing.T) {
	transport := newDaemonTransport(fakeDaemonDialer(t, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sessions, err := transport.live(ctx)
	if err != nil {
		t.Fatalf("live: %v", err)
	}
	if len(sessions) != 1 || sessions[0].ID != "sess-1" || sessions[0].Title != "demo" {
		t.Fatalf("sessions = %+v", sessions)
	}
}

// TestLiveDaemonSpawns runs against a real codebayd when one is up: it proves
// the spawn-and-attach path end to end, which no fake can.
func TestLiveDaemonSpawns(t *testing.T) {
	socket := paths.DaemonSocket()
	if _, err := os.Stat(socket); err != nil {
		t.Skip("no daemon running on this machine")
	}
	dial := func(ctx context.Context) (*daemonClient, error) { return dialDaemon(ctx, socket) }
	transport := newDaemonTransport(dial)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	conn, id, err := transport.spawn(ctx, launch.Spec{
		Argv: []string{"/bin/sh", "-c", "printf 'hello from the daemon'"},
	})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer conn.Close()
	conn.prepare(nil)
	stream, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(stream), "hello from the daemon") {
		t.Fatalf("stream = %q", stream)
	}
	_ = id
}

// TestLiveDaemonSurvivesDetach is the promise behind keeping sessions on quit:
// detaching leaves the program running, and attaching again replays its screen
// and then what it printed while nobody watched.
func TestLiveDaemonSurvivesDetach(t *testing.T) {
	socket := paths.DaemonSocket()
	if _, err := os.Stat(socket); err != nil {
		t.Skip("no daemon running on this machine")
	}
	dial := func(ctx context.Context) (*daemonClient, error) { return dialDaemon(ctx, socket) }
	transport := newDaemonTransport(dial)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn, id, err := transport.spawn(ctx, launch.Spec{
		Argv: []string{"/bin/sh", "-c", "printf start; sleep 1; printf late"},
	})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	conn.prepare(nil)
	var seen strings.Builder
	buffer := make([]byte, 256)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if strings.Contains(seen.String(), "start") {
			break
		}
		n, err := conn.Read(buffer)
		if n > 0 {
			seen.Write(buffer[:n])
		}
		if err != nil {
			break
		}
	}
	if !strings.Contains(seen.String(), "start") {
		t.Fatalf("first stream = %q", seen.String())
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("detach: %v", err)
	}

	reattached, err := transport.attach(ctx, id)
	if err != nil {
		t.Fatalf("attach again: %v", err)
	}
	defer reattached.Close()
	reattached.prepare(nil)
	stream, err := io.ReadAll(reattached)
	if err != nil {
		t.Fatalf("read again: %v", err)
	}
	if !strings.Contains(string(stream), "late") {
		t.Fatalf("stream after attach = %q, want what printed while detached", stream)
	}
}

// TestRestoreAttachesLiveSession proves the persistence half of keeping
// sessions: a tab saved with its daemon id comes back attached to the same
// program, not as a fresh run.
func TestRestoreAttachesLiveSession(t *testing.T) {
	socket := paths.DaemonSocket()
	if _, err := os.Stat(socket); err != nil {
		t.Skip("no daemon running on this machine")
	}
	dial := func(ctx context.Context) (*daemonClient, error) { return dialDaemon(ctx, socket) }
	transport := newDaemonTransport(dial)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	conn, daemonID, err := transport.spawn(ctx, launch.Spec{
		Argv: []string{"/bin/sh", "-c", "sleep 10"},
	})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("detach: %v", err)
	}

	project := projects.Project{ID: "11111111-1111-1111-1111-111111111111", Name: "demo", Path: "/tmp/demo"}
	store := tabs.Open(filepath.Join(t.TempDir(), "terminal-tabs.json"))
	if err := store.Replace("/tmp/demo", []tabs.Tab{{
		ID: "tab-1", ProjectID: project.ID, WorkspacePath: "/tmp/demo", Order: 0,
		DaemonSessionID: &daemonID,
	}}); err != nil {
		t.Fatalf("save tabs: %v", err)
	}

	state := &App{
		palette:        Light(),
		projectList:    []projects.Project{project},
		sessions:       map[string][]agentsession.AgentSession{},
		expanded:       map[string]bool{},
		loading:        map[string]bool{},
		panels:         map[string]*panelData{},
		railShown:      map[string]int{},
		tabsStore:      store,
		settingsValues: map[string]any{},
	}
	state.runs = NewSessions(state.post, state.terminalOptions)
	state.daemon = transport
	state.runs.UseDaemon(transport)
	state.restoreTabs()
	defer state.runs.CloseAll()

	restored := state.runs.List()
	if len(restored) != 1 {
		t.Fatalf("restored tabs = %d, want the saved one", len(restored))
	}
	if restored[0].DaemonID() != daemonID {
		t.Fatalf("restored tab attaches %q, want %q", restored[0].DaemonID(), daemonID)
	}
}

// fakeScreen records the sizes a connection imposes on its screen.
type fakeScreen struct{ sizes [][2]int }

func (f *fakeScreen) Resize(cols, rows int) { f.sizes = append(f.sizes, [2]int{cols, rows}) }

// TestDaemonConnWaitsForItsScreen proves the replay order: the screen takes the
// daemon's size before the snapshot bytes reach it, and nothing is readable
// until a screen exists.
func TestDaemonConnWaitsForItsScreen(t *testing.T) {
	conn := newDaemonConn(nil, "sess-1")
	conn.noteSize(120, 40)
	conn.push([]byte("first"))

	read := make(chan string, 1)
	go func() {
		buffer := make([]byte, 16)
		n, _ := conn.Read(buffer)
		read <- string(buffer[:n])
	}()
	select {
	case got := <-read:
		t.Fatalf("read %q before a screen was bound", got)
	case <-time.After(50 * time.Millisecond):
	}

	screen := &fakeScreen{}
	conn.prepare(screen)
	select {
	case got := <-read:
		if got != "first" {
			t.Fatalf("read %q, want the buffered snapshot", got)
		}
	case <-time.After(time.Second):
		t.Fatal("the buffered bytes did not arrive after prepare")
	}
	if len(screen.sizes) != 1 || screen.sizes[0] != [2]int{120, 40} {
		t.Fatalf("screen sizes = %v, want the daemon's 120x40 first", screen.sizes)
	}

	if err := conn.Resize(100, 30); err == nil {
		t.Fatal("Resize without an attachment should fail")
	}
	if got := screen.sizes[len(screen.sizes)-1]; got != [2]int{100, 30} {
		t.Fatalf("screen sizes = %v, want the resize to reach the screen", screen.sizes)
	}
}

// TestDaemonSessionScreenFollowsTheDaemonSize is the regression for a screen
// stuck at 80x24 while the daemon's PTY took the view's size: every line the
// program drew at the wider grid was wrapped here, which showed up in TUIs.
func TestDaemonSessionScreenFollowsTheDaemonSize(t *testing.T) {
	if os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("terminal library not configured")
	}
	socket := paths.DaemonSocket()
	if _, err := os.Stat(socket); err != nil {
		t.Skip("no daemon running on this machine")
	}
	dial := func(ctx context.Context) (*daemonClient, error) { return dialDaemon(ctx, socket) }
	transport := newDaemonTransport(dial)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	conn, _, err := transport.spawn(ctx, launch.Spec{Argv: []string{"/bin/sh", "-c", "sleep 30"}})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer func() {
		conn.kill()
		conn.Close()
	}()

	term, err := terminal.New(terminal.Options{Conn: conn, ResizeByConn: true})
	if err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	defer term.Close()
	conn.prepare(term)
	if cols, rows := term.Size(); cols != daemonDefaultCols || rows != daemonDefaultRows {
		t.Fatalf("screen %dx%d, want the daemon's %dx%d", cols, rows, daemonDefaultCols, daemonDefaultRows)
	}
	if err := conn.Resize(120, 40); err != nil {
		t.Fatalf("resize: %v", err)
	}
	if cols, rows := term.Size(); cols != 120 || rows != 40 {
		t.Fatalf("screen %dx%d after resize, want 120x40", cols, rows)
	}
}
