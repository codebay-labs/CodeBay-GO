package daemon

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ipc"
)

// The host owns a real PTY: output reaches the registry, and the child's exit
// does too.
func TestHostOwnsThePTY(t *testing.T) {
	host := NewHost()
	reg := NewRegistry(host)
	exited := make(chan struct{})
	host.OnOutput = reg.FeedAt
	host.OnExit = func(id string, code int32, signal int) {
		reg.Exit(id, code, signal)
		close(exited)
	}
	defer host.CloseAll()

	id, err := reg.Spawn(Spec{
		Argv: []string{"/bin/sh", "-c", "printf hi; sleep 0.2"},
		Cwd:  t.TempDir(), Cols: 80, Rows: 24,
	})
	if err != nil {
		t.Fatal(err)
	}
	if s := reg.Session(id); s == nil || s.Pid <= 0 {
		t.Fatalf("session %q has no pid", id)
	}
	snap, ch, err := reg.Attach(id, 80, 24)
	if err != nil {
		t.Fatal(err)
	}

	seen := strings.Contains(snap.VT, "hi")
	done := false
	for !done {
		select {
		case f, ok := <-ch:
			if !ok {
				done = true
				continue
			}
			switch f.Type {
			case ipc.TypeOutput:
				if _, _, raw, ok := DecodeOutput(f.Payload); ok && bytes.Contains(raw, []byte("hi")) {
					seen = true
				}
			case ipc.TypeExit:
				done = true
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no EXIT within 5s")
		}
	}
	if !seen {
		t.Fatal("the registry never received the PTY bytes")
	}
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("the host never reported the exit")
	}
	if reg.Session(id) != nil {
		t.Fatal("session kept after the exit")
	}
}
