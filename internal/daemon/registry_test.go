package daemon

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/attention"
	"github.com/codebay-labs/codebay-go/internal/ipc"
)

// fakeGuardian stands in for the PTY host: it serves the bytes a script produced
// and records the sessions it was asked to stop.
type fakeGuardian struct {
	mu       sync.Mutex
	buf      []byte
	dead     []string
	answered []string
	seq      int
}

func (f *fakeGuardian) Spawn(_ SpawnRequest) (string, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	return fmt.Sprintf("s%d", f.seq), 1000 + f.seq, nil
}

func (f *fakeGuardian) Range(_ string, from, to int64) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	if to > int64(len(f.buf)) {
		to = int64(len(f.buf))
	}
	if from < 0 || from > to {
		return nil
	}
	return append([]byte(nil), f.buf[from:to]...)
}

// Input records what the grid answered, which is how a terminal reply reaches the
// child in the real rig.
func (f *fakeGuardian) Input(session string, p []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answered = append(f.answered, string(p))
	return nil
}

func (f *fakeGuardian) Kill(session string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dead = append(f.dead, session)
	return nil
}

func (f *fakeGuardian) feed(p []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buf = append(f.buf, p...)
}

func (f *fakeGuardian) killed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.dead...)
}

func newFakeGuardian(t *testing.T, script string) *fakeGuardian {
	t.Helper()
	f := &fakeGuardian{}
	out, err := exec.Command("/bin/sh", "-c", script).Output()
	if err != nil {
		t.Fatal(err)
	}
	f.feed(out)
	return f
}

func spawnForTest(t *testing.T, reg *Registry, script string) string {
	t.Helper()
	id, err := reg.Spawn(Spec{
		Argv: []string{"/bin/sh", "-c", script},
		Cwd:  t.TempDir(), Cols: 100, Rows: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAttachGivesSnapshotThenLiveBytes(t *testing.T) {
	fake := newFakeGuardian(t, `printf "one\r\ntwo\r\n"`)
	reg := NewRegistry(fake)
	id := spawnForTest(t, reg, `printf "one\r\ntwo\r\n"; sleep 5`)
	defer reg.Kill(id)

	first, ch, err := reg.Attach(id, 100, 30)
	if err != nil {
		t.Fatal(err)
	}
	if first.Epoch == 0 || first.Offset == 0 || first.VT == "" {
		t.Fatalf("snapshot not filled: %+v", first)
	}
	if !strings.Contains(first.VT, "two") {
		t.Fatalf("snapshot missing screen text: %q", first.VT)
	}

	fake.feed([]byte("three"))
	reg.Feed(id, []byte("three"))
	select {
	case f := <-ch:
		epoch, offset, body, ok := DecodeOutput(f.Payload)
		if !ok || epoch != first.Epoch || offset != first.Offset || string(body) != "three" {
			t.Fatalf("live frame %+v (epoch %d offset %d)", f, epoch, offset)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no live frame after snapshot")
	}
}

func TestGridIsReleasedOnLastDetach(t *testing.T) {
	reg := NewRegistry(newFakeGuardian(t, `printf "hi\r\n"`))
	id := spawnForTest(t, reg, "sleep 5")
	defer reg.Kill(id)

	_, ch, client, err := reg.AttachClient(AttachRequest{ID: id, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatal(err)
	}
	reg.Detach(id, client)
	s := reg.Session(id)
	if s.Grid != nil {
		t.Fatal("grid kept after the last client left")
	}
	if s.Checkpoint.VT == "" {
		t.Fatal("no checkpoint left for the next attach")
	}
	for range ch {
	}
}

func TestCheckpointPlusTailRebuildsScreen(t *testing.T) {
	fake := newFakeGuardian(t, `printf "old\r\n"`)
	reg := NewRegistry(fake)
	id := spawnForTest(t, reg, "sleep 5")
	defer reg.Kill(id)

	_, _, client, err := reg.AttachClient(AttachRequest{ID: id, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatal(err)
	}
	reg.Detach(id, client)

	fake.feed([]byte("new\r\n"))
	reg.Feed(id, []byte("new\r\n"))
	snap, _, err := reg.Attach(id, 100, 30)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap.VT, "old") || !strings.Contains(snap.VT, "new") {
		t.Fatalf("snapshot lost text across the checkpoint: %q", snap.VT)
	}
	if want := int64(len("old\r\nnew\r\n")); snap.Offset != want {
		t.Fatalf("offset = %d, want %d", snap.Offset, want)
	}
}

func TestKillStopsTheSessionThroughTheGuardian(t *testing.T) {
	fake := newFakeGuardian(t, ``)
	reg := NewRegistry(fake)
	id := spawnForTest(t, reg, "sleep 5")

	_, ch, err := reg.Attach(id, 100, 30)
	if err != nil {
		t.Fatal(err)
	}
	reg.Kill(id)
	for open := true; open; {
		select {
		case f, ok := <-ch:
			open = ok
			if open && f.Type != ipc.TypeExit {
				t.Fatalf("frame %d before the EXIT", f.Type)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("attachment still open after kill")
		}
	}
	if reg.Session(id) != nil {
		t.Fatal("session kept after kill")
	}
	if got := fake.killed(); len(got) != 1 || got[0] != id {
		t.Fatalf("guardian kills = %v", got)
	}
}

func TestTitleChangeIsBroadcastWithoutWaitingForATick(t *testing.T) {
	reg := NewRegistry(newFakeGuardian(t, ``))
	id, err := reg.Spawn(Spec{
		Argv: []string{"/bin/sh", "-c", "sleep 5"}, Agent: "claude",
		Cwd: t.TempDir(), Cols: 100, Rows: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Kill(id)

	_, ch, err := reg.Attach(id, 100, 30)
	if err != nil {
		t.Fatal(err)
	}
	reg.Feed(id, []byte("\x1b]0;\u2733 Claude Code\x07"))

	var title string
	var activity attention.Activity
	for seen := 0; seen < 1; {
		select {
		case f := <-ch:
			if f.Type != ipc.TypeTitle {
				continue
			}
			var p struct {
				ID       string             `json:"id"`
				Title    string             `json:"title"`
				Activity attention.Activity `json:"activity"`
			}
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				t.Fatal(err)
			}
			title, activity = p.Title, p.Activity
			seen++
		case <-time.After(2 * time.Second):
			t.Fatal("no TITLE frame after the OSC title changed")
		}
	}
	if title != "Claude Code" {
		t.Fatalf("title = %q, want the glyph stripped", title)
	}
	if activity != attention.ActivityIdle {
		t.Fatalf("activity = %q, want idle", activity)
	}
}

func TestTitleTextIsNotDrawnOnTheGrid(t *testing.T) {
	fake := newFakeGuardian(t, ``)
	reg := NewRegistry(fake)
	id, err := reg.Spawn(Spec{
		Argv: []string{"/bin/sh", "-c", "sleep 5"}, Agent: "claude",
		Cwd: t.TempDir(), Cols: 40, Rows: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Kill(id)

	bytes := []byte("\x1b]0;\u2733 Claude Code\x07hi")
	fake.feed(bytes)
	reg.FeedAt(id, 0, bytes)
	snap, _, err := reg.Attach(id, 40, 10)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(snap.VT, "Claude Code") {
		t.Fatalf("title leaked onto the screen: %q", snap.VT)
	}
	if !strings.Contains(snap.VT, "hi") {
		t.Fatalf("screen lost its text: %q", snap.VT)
	}
	if got := reg.Session(id).Title; got != "Claude Code" {
		t.Fatalf("title = %q", got)
	}
}

// frames reads n frames or fails: every assertion below waits on a live stream.
func frames(t *testing.T, ch <-chan ipc.Frame, n int) []ipc.Frame {
	t.Helper()
	out := make([]ipc.Frame, 0, n)
	for len(out) < n {
		select {
		case f, ok := <-ch:
			if !ok {
				t.Fatal("channel closed while waiting for frames")
			}
			out = append(out, f)
		case <-time.After(2 * time.Second):
			t.Fatalf("got %d frames, want %d", len(out), n)
		}
	}
	return out
}

func TestReaderAttachBuildsNoGrid(t *testing.T) {
	reg := NewRegistry(newFakeGuardian(t, `printf "hello\r\n"`))
	id := spawnForTest(t, reg, "sleep 5")
	defer reg.Kill(id)

	snap, _, client, err := reg.AttachClient(AttachRequest{ID: id, Role: RoleReader})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Detach(id, client)
	if s := reg.Session(id); s.Grid != nil {
		t.Fatal("reader attach built a grid")
	}
	if snap.Epoch == 0 || snap.Offset == 0 {
		t.Fatalf("reader snapshot lacks its place in the stream: %+v", snap)
	}
	if snap.VT != "" {
		t.Fatalf("reader snapshot carries a screen: %q", snap.VT)
	}
}

func TestReaderLeavingKeepsTheWritersGrid(t *testing.T) {
	reg := NewRegistry(newFakeGuardian(t, `printf "hi\r\n"`))
	id := spawnForTest(t, reg, "sleep 5")
	defer reg.Kill(id)

	if _, _, _, err := reg.AttachClient(AttachRequest{ID: id, Cols: 100, Rows: 30}); err != nil {
		t.Fatal(err)
	}
	_, _, reader, err := reg.AttachClient(AttachRequest{ID: id, Role: RoleReader})
	if err != nil {
		t.Fatal(err)
	}
	reg.Detach(id, reader)
	s := reg.Session(id)
	if s.Grid == nil {
		t.Fatal("the reader's detach released the writer's grid")
	}
	if s.Checkpoint.VT != "" {
		t.Fatal("the reader's detach wrote a checkpoint")
	}
}

func TestReadersOnlyLeaveNoGridBehind(t *testing.T) {
	reg := NewRegistry(newFakeGuardian(t, `printf "hi\r\n"`))
	id := spawnForTest(t, reg, "sleep 5")
	defer reg.Kill(id)

	_, _, a, err := reg.AttachClient(AttachRequest{ID: id, Role: RoleReader})
	if err != nil {
		t.Fatal(err)
	}
	_, _, b, err := reg.AttachClient(AttachRequest{ID: id, Role: RoleReader})
	if err != nil {
		t.Fatal(err)
	}
	reg.Detach(id, a)
	reg.Detach(id, b)
	s := reg.Session(id)
	if s.Grid != nil {
		t.Fatal("grid exists although no writer ever attached")
	}
	if s.Checkpoint.VT != "" {
		t.Fatal("readers wrote a checkpoint")
	}
}

func TestWriterAndReaderBothSeeTitleAndAttention(t *testing.T) {
	reg := NewRegistry(newFakeGuardian(t, ``))
	id, err := reg.Spawn(Spec{
		Argv: []string{"/bin/sh", "-c", "sleep 5"}, Agent: "claude",
		Cwd: t.TempDir(), Cols: 100, Rows: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Kill(id)

	_, writerCh, _, err := reg.AttachClient(AttachRequest{ID: id, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatal(err)
	}
	_, readerCh, _, err := reg.AttachClient(AttachRequest{ID: id, Role: RoleReader})
	if err != nil {
		t.Fatal(err)
	}

	reg.Feed(id, []byte("\x1b]0;\u2733 Claude Code\x07"))
	wrote := frames(t, writerCh, 2)
	if wrote[0].Type != ipc.TypeOutput || wrote[1].Type != ipc.TypeTitle {
		t.Fatalf("writer got frame %d then %d", wrote[0].Type, wrote[1].Type)
	}
	if got := frames(t, readerCh, 1); got[0].Type != ipc.TypeTitle {
		t.Fatalf("reader got frame %d, want TITLE", got[0].Type)
	}
	select {
	case f := <-readerCh:
		t.Fatalf("reader got frame %d, want no screen bytes", f.Type)
	case <-time.After(100 * time.Millisecond):
	}

	reg.Session(id).Raise(attention.Signal{
		Kind: attention.SignalNeedsAttention, Reason: attention.ReasonFinished,
	})
	for name, ch := range map[string]<-chan ipc.Frame{"writer": writerCh, "reader": readerCh} {
		if got := frames(t, ch, 1); got[0].Type != ipc.TypeAttention {
			t.Fatalf("%s got frame %d, want ATTENTION", name, got[0].Type)
		}
	}
}

func TestCheckpointRebuildsAfterEveryoneLeaves(t *testing.T) {
	fake := newFakeGuardian(t, ``)
	reg := NewRegistry(fake)
	id := spawnForTest(t, reg, "sleep 5")
	defer reg.Kill(id)

	banked := []byte("remember me\r\n")
	fake.feed(banked)
	reg.FeedAt(id, 0, banked)

	_, _, writer, err := reg.AttachClient(AttachRequest{ID: id, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatal(err)
	}
	_, _, reader, err := reg.AttachClient(AttachRequest{ID: id, Role: RoleReader})
	if err != nil {
		t.Fatal(err)
	}
	reg.Detach(id, reader)
	reg.Detach(id, writer)

	s := reg.Session(id)
	if s.Grid != nil {
		t.Fatal("grid kept after every client left")
	}
	if !strings.Contains(s.Checkpoint.VT, "remember me") {
		t.Fatalf("checkpoint %q", s.Checkpoint.VT)
	}
	snap, _, err := reg.Attach(id, 100, 30)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap.VT, "remember me") {
		t.Fatalf("rebuilt screen %q", snap.VT)
	}
}

func TestAttachRequestValidation(t *testing.T) {
	for _, req := range []AttachRequest{
		{ID: "s", Role: "boss", Cols: 80, Rows: 24},
		{ID: "s", Cols: 0, Rows: 24},
	} {
		if err := req.Validate(); err == nil {
			t.Fatalf("%+v accepted", req)
		}
	}
	if err := (AttachRequest{ID: "s", Role: RoleReader}).Validate(); err != nil {
		t.Fatalf("reader rejected: %v", err)
	}
}

func TestReaderDoesNotAffectTheWritersSize(t *testing.T) {
	reg := NewRegistry(newFakeGuardian(t, `printf "hi\r\n"`))
	id := spawnForTest(t, reg, "sleep 5")
	defer reg.Kill(id)

	_, _, writer, err := reg.AttachClient(AttachRequest{ID: id, Cols: 120, Rows: 40})
	if err != nil {
		t.Fatal(err)
	}
	_, _, reader, err := reg.AttachClient(AttachRequest{ID: id, Cols: 80, Rows: 24, Role: RoleReader})
	if err != nil {
		t.Fatal(err)
	}
	if s := reg.Session(id); s.Cols != 120 || s.Rows != 40 {
		t.Fatalf("reader resized the session to %dx%d", s.Cols, s.Rows)
	}
	reg.Detach(id, reader)
	reg.Detach(id, writer)
}

// A query from the program makes the grid answer on its own pipe. Nobody read that
// pipe, so the answer blocked the write that produced it — inside the session lock —
// and one `ESC[6n` froze LIST for every client.
func TestTerminalAnswerDoesNotWedgeTheSession(t *testing.T) {
	g := &fakeGuardian{}
	reg := NewRegistry(g)
	id, err := reg.Spawn(Spec{Argv: []string{"/bin/true"}, Rows: 24, Cols: 80})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Kill(id)
	if _, _, _, err := reg.AttachClient(AttachRequest{ID: id, Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		reg.Feed(id, []byte("\x1b[6n"))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("feeding a cursor-position query blocked the session")
	}

	listed := make(chan []Info, 1)
	go func() { listed <- reg.Infos() }()
	select {
	case infos := <-listed:
		if len(infos) != 1 {
			t.Fatalf("got %d sessions, want 1", len(infos))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("LIST blocked after a terminal query")
	}

	// The answer travels pump -> host.Input on the reader's own goroutine, so the
	// assertion waits for it instead of sampling a queue that may still be empty.
	deadline := time.Now().Add(2 * time.Second)
	for {
		g.mu.Lock()
		answered := append([]string(nil), g.answered...)
		g.mu.Unlock()
		if len(answered) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the grid's answer never reached the child")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
