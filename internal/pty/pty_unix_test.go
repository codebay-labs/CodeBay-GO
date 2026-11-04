//go:build !windows

package pty

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStartReportsOutputAndExit(t *testing.T) {
	sess, err := Start(Spec{
		Argv: []string{"/bin/sh", "-c", "printf hello; exit 4"},
		Cwd:  "/tmp", Rows: 24, Cols: 80,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	outc := make(chan string, 1)
	go func() { outc <- drain(sess) }()

	code, signal := waitExit(t, sess, 5*time.Second)
	if code != 4 || signal != 0 {
		t.Fatalf("exit = %d/%d, want 4/0", code, signal)
	}
	select {
	case out := <-outc:
		if !strings.Contains(out, "hello") {
			t.Fatalf("output = %q, want hello", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("read loop never ended after the child exited")
	}
}

func TestWriteResizeAndRead(t *testing.T) {
	sess, err := Start(Spec{
		Argv: []string{"/bin/sh", "-c", `read x; printf '%s' "$x"; sleep 5`},
		Cwd:  "/tmp", Rows: 24, Cols: 80,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if err := sess.Resize(40, 120); err != nil {
		t.Fatalf("resize: %v", err)
	}
	if err := sess.Write([]byte("ping\n")); err != nil {
		t.Fatalf("write: %v", err)
	}

	var mu sync.Mutex
	var out []byte
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := sess.Read(buf)
			if n > 0 {
				mu.Lock()
				out = append(out, buf[:n]...)
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		got := string(out)
		mu.Unlock()
		if strings.Contains(got, "ping") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	got := string(out)
	mu.Unlock()
	t.Fatalf("output %q never contained the written line", got)
}

func TestKillSignalsTheProcessGroup(t *testing.T) {
	sess, err := Start(Spec{
		Argv: []string{"/bin/sh", "-c", "trap '' TERM; sleep 30"},
		Cwd:  "/tmp", Rows: 24, Cols: 80,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	time.Sleep(200 * time.Millisecond)
	sess.Kill()
	code, signal := waitExit(t, sess, 5*time.Second)
	if code != -1 || signal == 0 {
		t.Fatalf("exit = %d/%d, want -1/<signal>", code, signal)
	}
}

func TestStartRejectsEmptyArgv(t *testing.T) {
	if _, err := Start(Spec{}); err == nil {
		t.Fatal("Start accepted an empty argv")
	}
}

func TestPidIsPositive(t *testing.T) {
	sess, err := Start(Spec{Argv: []string{"/bin/sh", "-c", "sleep 1"}, Cwd: "/tmp", Rows: 24, Cols: 80})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if sess.Pid() <= 0 {
		t.Fatalf("pid = %d, want > 0", sess.Pid())
	}
}

func drain(sess Session) string {
	var out []byte
	buf := make([]byte, 4096)
	for {
		n, err := sess.Read(buf)
		out = append(out, buf[:n]...)
		if err != nil {
			return string(out)
		}
	}
}

func waitExit(t *testing.T, sess Session, d time.Duration) (int32, int) {
	t.Helper()
	type exit struct {
		code   int32
		signal int
	}
	ch := make(chan exit, 1)
	go func() {
		code, signal := sess.Wait()
		ch <- exit{code, signal}
	}()
	select {
	case e := <-ch:
		return e.code, e.signal
	case <-time.After(d):
		t.Fatal("child did not exit in time")
		return 0, 0
	}
}
