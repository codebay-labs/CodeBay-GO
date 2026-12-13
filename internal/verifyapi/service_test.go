package verifyapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func run(t *testing.T, p Params) (Result, error) {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	out, err := New().Run(context.Background(), raw)
	if err != nil {
		return Result{}, err
	}
	res, ok := out.(Result)
	if !ok {
		t.Fatalf("unexpected result type %T", out)
	}
	return res, nil
}

// The exit code is the verdict: a check that fails must report failure, not a
// successful call that happens to carry bad news.
func TestExitCodeIsTheVerdict(t *testing.T) {
	dir := t.TempDir()
	pass, err := run(t, Params{Command: "echo ok", Cwd: dir})
	if err != nil || pass.ExitCode != 0 || !strings.Contains(pass.Output, "ok") {
		t.Fatalf("pass = %+v (err %v)", pass, err)
	}
	fail, err := run(t, Params{Command: "echo broken >&2; exit 3", Cwd: dir})
	if err != nil {
		t.Fatalf("a failed check must still answer: %v", err)
	}
	if fail.ExitCode != 3 || !strings.Contains(fail.Output, "broken") {
		t.Fatalf("fail = %+v", fail)
	}
}

// A check runs where the files are, not wherever the daemon happens to sit.
func TestRunsInTheGivenDirectory(t *testing.T) {
	dir := t.TempDir()
	res, err := run(t, Params{Command: "pwd", Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Output, dir) {
		t.Fatalf("ran in %q, want %q", res.Output, dir)
	}
}

// A hanging check is cut off and says so, rather than holding the topic forever.
func TestTimeoutIsReported(t *testing.T) {
	res, err := run(t, Params{Command: "sleep 5", Cwd: t.TempDir(), TimeoutSec: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut {
		t.Fatalf("a hanging check must report a timeout: %+v", res)
	}
}

// A chatty check must not grow without bound, and must not block on a full pipe.
func TestOutputIsCapped(t *testing.T) {
	res, err := run(t, Params{Command: "yes codebay | head -c 300000", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Output) > maxOutput || !res.Truncated {
		t.Fatalf("output not capped: len=%d truncated=%t", len(res.Output), res.Truncated)
	}
}

// A directory that is not there is no verdict, not a failed acceptance.
func TestMissingDirectoryIsRefused(t *testing.T) {
	if _, err := run(t, Params{Command: "echo x", Cwd: "/no/such/place/here"}); err == nil {
		t.Fatal("a missing directory must be refused")
	}
	if _, err := run(t, Params{Command: "  ", Cwd: t.TempDir()}); err == nil {
		t.Fatal("an empty command must be refused")
	}
	_, err := run(t, Params{Command: "echo x", Cwd: "/no/such/place/here"})
	var rpcErr *protocol.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.CodeInvalidParams {
		t.Fatalf("wrong refusal: %v", err)
	}
}
