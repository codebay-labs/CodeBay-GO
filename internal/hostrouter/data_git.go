package hostrouter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/gitx"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// ownedGitScript uses GNU timeout, which owns the command's process group.
// The stdin watchdog sends TERM on channel close while timeout is also a
// server-side deadline if a network failure delays EOF. No remote PID lookup.
func ownedGitScript(args []string, budget time.Duration) string {
	quoted := make([]string, len(args))
	for i, v := range args {
		quoted[i] = shellQuote(v)
	}
	seconds := int(math.Ceil(budget.Seconds()))
	if seconds < 1 {
		seconds = 1
	}
	guard := ""
	for i, arg := range args {
		if arg == "--no-index" && len(args) >= i+4 {
			// A lexical no-index path is insufficient: a symlink in an ancestor
			// may escape the repository. Git treats the final symlink as an object.
			root := ""
			for j, v := range args {
				if v == "-C" && j+1 < len(args) {
					root = args[j+1]
					break
				}
			}
			guard = fmt.Sprintf(`root=$(realpath -e -- %s) || exit 126
parent=$(realpath -e -- %s) || exit 126
case "$parent/" in "${root%%/}/"*) ;; *) exit 126 ;; esac
`, shellQuote(root), shellQuote(path.Dir(args[len(args)-1])))
		}
	}
	return guard + fmt.Sprintf(`case "$(timeout --version 2>/dev/null)" in *"GNU coreutils"*) ;; *) exit 125 ;; esac
exec 3<&0
GIT_TERMINAL_PROMPT=0 GIT_NO_LAZY_FETCH=1 GIT_OPTIONAL_LOCKS=0 GIT_PAGER=cat LC_ALL=C.UTF-8 timeout -k 2s %ds git %s </dev/null &
child=$!
trap 'kill -TERM "$child" 2>/dev/null || :' HUP INT TERM EXIT
( IFS= read -r ignored <&3; kill -TERM "$child" 2>/dev/null || : ) &
watcher=$!
wait "$child"; status=$?
kill "$watcher" 2>/dev/null || :
wait "$watcher" 2>/dev/null || :
trap - HUP INT TERM EXIT
exit "$status"`, seconds, strings.Join(quoted, " "))
}

type boundedGitOutput struct {
	bytes.Buffer
	limit  int
	cut    bool
	cancel context.CancelFunc
}

func (w *boundedGitOutput) Write(p []byte) (int, error) {
	room := w.limit - w.Len()
	if room > 0 {
		_, _ = w.Buffer.Write(p[:min(room, len(p))])
	}
	if len(p) > room && !w.cut {
		w.cut = true
		w.cancel()
	}
	return len(p), nil
}

func (r *Router) runDataGit(ctx context.Context, host string, d *dataHost, opts gitx.Options) (gitx.Output, error) {
	args, err := gitx.RemoteReadArguments(opts)
	if err != nil {
		return gitx.Output{}, err
	}
	if err := r.dataMaster(ctx, host, d); err != nil {
		return gitx.Output{}, err
	}
	budget := opts.Timeout
	if budget <= 0 {
		budget = opts.Tier.Timeout()
	}
	if due, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(due))
	}
	if budget <= 0 {
		return gitx.Output{}, context.DeadlineExceeded
	}
	runCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	// Keep stdin open for the remote watchdog. On cancellation, close stdin
	// before terminating our own ssh channel, never the master.
	cmd := r.dataSSH(runCtx, host, false, ownedGitScript(args, budget))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return gitx.Output{}, err
	}
	defer stdin.Close()
	// Closing stdin sends the watchdog EOF before the local mux process is
	// forcibly terminated. WaitDelay bounds a broken SSH channel.
	cmd.Cancel = func() error { _ = stdin.Close(); return nil }
	cmd.WaitDelay = 3 * time.Second
	stop := context.AfterFunc(runCtx, func() { _ = stdin.Close() })
	defer stop()
	cap := opts.Limit
	if cap <= 0 || cap > protocol.MaxResponseBytes/2 {
		cap = protocol.MaxResponseBytes / 2
	}
	stdout := &boundedGitOutput{limit: cap, cancel: cancel}
	stderr := &stderrTail{limit: 64 << 10}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err = cmd.Run()
	out := gitx.Output{Stdout: stdout.String(), Stderr: stderr.String(), Truncated: stdout.cut}
	if stdout.cut {
		return out, nil
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if runCtx.Err() != nil {
		return out, gitx.ErrTimeout
	}
	if err == nil {
		d.gitErr = nil
		d.succeeded()
		return out, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		out.Status = exit.ExitCode()
		switch out.Status {
		case 255:
			return out, d.failed(hostUnavailableError("ssh_transport_failed", "SSH execution channel unavailable"))
		case 125:
			return out, d.gitFailed(hostUnavailableError("git_exec_unavailable", "remote bounded Git execution requires GNU timeout"))
		case 126:
			return out, protocol.Errorf(protocol.CodeInvalidParams, "Git read path escapes repository or cannot be resolved")
		case 124, 137, 143:
			return out, gitx.ErrTimeout
		default:
			d.succeeded()
			return out, nil
		}
	}
	return out, d.failed(hostUnavailableError("ssh_transport_failed", fmt.Sprintf("SSH execution channel failed: %v", err)))
}
