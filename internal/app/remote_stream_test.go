package app

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// TestStdioConnRoundTrip proves the long-lived exec channel carries bytes both
// ways; the helper process stands in for ssh + the remote stdio proxy.
func TestStdioConnRoundTrip(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=TestStdioConnHelper")
	cmd.Env = append(os.Environ(), "CODEBAY_STDIO_HELPER=1")
	conn, err := startStdioConn(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 4)
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(conn, got)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stdio connection timed out")
	}
	if string(got) != "ping" {
		t.Fatalf("got %q", got)
	}
}

func TestStdioConnHelper(t *testing.T) {
	if os.Getenv("CODEBAY_STDIO_HELPER") != "1" {
		return
	}
	_, _ = io.Copy(os.Stdout, os.Stdin)
	os.Exit(0)
}

// TestRemoteLSPCommandQuotesScript checks the remote server runs in the right
// directory with the configured command and environment, even with spaces.
func TestRemoteLSPCommandQuotesScript(t *testing.T) {
	spec := &lsp.ServerSpec{ID: "gopls", Command: "gopls", LanguageID: "go"}
	executable := lsp.Executable{
		Spec:    spec,
		Command: "gopls",
		Args:    []string{"-remote=auto"},
		Env:     []string{"GOFLAGS=-mod=mod"},
	}
	cmd := remoteLSPCommand("server", executable, "/srv/my project")
	script := cmd.Args[len(cmd.Args)-1]
	for _, want := range []string{
		"cd '/srv/my project'",
		"GOFLAGS='-mod=mod'",
		"exec 'gopls' '-remote=auto'",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("script %q lacks %q", script, want)
		}
	}
}
