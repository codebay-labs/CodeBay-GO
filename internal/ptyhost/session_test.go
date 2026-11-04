package ptyhost

import (
	"strings"
	"testing"
	"time"
)

func TestSessionReportsOutputAndExit(t *testing.T) {
	s, err := Start(Spec{
		Argv: []string{"/bin/sh", "-c", "echo hello; exit 3"},
		Cwd:  "/tmp", Rows: 24, Cols: 80,
	}, 1<<16)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor(t, 3*time.Second, func() bool { return strings.Contains(s.TailString(), "hello") })
	code, signal := s.WaitExit(3 * time.Second)
	if code != 3 || signal != 0 {
		t.Fatalf("exit = %d/%d, want 3/0", code, signal)
	}
}

func TestSessionReportsSignal(t *testing.T) {
	s, err := Start(Spec{
		Argv: []string{"/bin/sh", "-c", "trap '' TERM; sleep 30"},
		Cwd:  "/tmp", Rows: 24, Cols: 80,
	}, 1<<16)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	time.Sleep(200 * time.Millisecond)
	s.Kill()
	code, signal := s.WaitExit(3 * time.Second)
	if code != -1 || signal == 0 {
		t.Fatalf("exit = %d/%d, want -1/<signal>", code, signal)
	}
}

func waitFor(t *testing.T, d time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}
