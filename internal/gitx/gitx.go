// Package gitx locates a git executable and runs it. Every command here is a
// read: nothing in this package writes to a repository.
package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Errors a caller has to tell apart from git's own refusal.
var (
	// ErrNotFound reports that no git executable exists where it was looked for.
	ErrNotFound = errors.New("gitx: git executable not found")
	// ErrTimeout reports that a command ran past its budget and was killed.
	ErrTimeout = errors.New("gitx: git command timed out")
)

// Tier is a command's timeout budget.
type Tier int

const (
	// TierQuick is for commands answered from one file: rev-parse, symbolic-ref.
	TierQuick Tier = iota
	// TierRead is for working-tree reads: status, numstat, refs, worktrees.
	TierRead
	// TierPatch is for commands that print a patch.
	TierPatch
)

// The budgets are generous on purpose: killing a read that would have finished
// on a slow filesystem is worse than waiting for it.
const (
	quickTimeout = 5 * time.Second
	readTimeout  = 20 * time.Second
	patchTimeout = 60 * time.Second
	// stderrLimit bounds a stream that is diagnostic text, not an answer. Past it
	// the rest is dropped; git is left running, because stderr tripping the ceiling
	// says nothing about the answer on stdout.
	stderrLimit = 1 << 20
)

// Timeout is the budget this tier gets.
func (t Tier) Timeout() time.Duration {
	switch t {
	case TierQuick:
		return quickTimeout
	case TierPatch:
		return patchTimeout
	default:
		return readTimeout
	}
}

// Output is what one invocation answered with.
type Output struct {
	Status int
	Stdout string
	Stderr string
	// Truncated reports that stdout reached the caller's limit and git was killed.
	Truncated bool
}

// FailureText is git's own explanation, which beats any paraphrase: the first
// non-empty stream, else the status.
func (o Output) FailureText() string {
	if text := strings.TrimSpace(o.Stderr); text != "" {
		return text
	}
	if text := strings.TrimSpace(o.Stdout); text != "" {
		return text
	}
	return fmt.Sprintf("git exited with status %d", o.Status)
}

// Options is one invocation.
type Options struct {
	// Dir is the working directory, passed as -C so the child keeps ours.
	Dir  string
	Args []string
	Tier Tier
	// Timeout overrides the tier's budget; zero uses the tier's.
	Timeout time.Duration
	// Limit bounds stdout; zero means unbounded. A reached limit kills git and
	// sets Output.Truncated rather than failing the read.
	Limit int
	// ReadOnly adds --no-optional-locks, so a read never holds the index lock while
	// the user's own git is running.
	ReadOnly bool
	// Env entries for this invocation. They are merged over the runner's own by
	// key, so the caller's value wins; GIT_TERMINAL_PROMPT=0 is still forced.
	Env []string
}

// Runner binds one executable and the environment every command shares.
type Runner struct {
	Executable string
	Env        []string
	// Remote, when set, answers Run over a transport instead of execing git:
	// every parser above it stays identical for local and remote repositories.
	Remote func(ctx context.Context, opts Options) (Output, error)
}

// NewRunner locates git and binds it.
func NewRunner() (*Runner, error) {
	executable, err := Find()
	if err != nil {
		return nil, err
	}
	return &Runner{Executable: executable}, nil
}

// Query runs one read-only command. A non-zero exit is Output.Status rather than
// an error, because git refusing is an answer some callers have to read.
func (r Runner) Query(ctx context.Context, dir string, tier Tier, args ...string) (Output, error) {
	return r.QueryLimited(ctx, dir, tier, 0, args...)
}

// QueryLimited is Query with a stdout ceiling. Reaching it kills git: a patch
// nobody asked to finish reading is not worth the bytes.
func (r Runner) QueryLimited(
	ctx context.Context, dir string, tier Tier, limit int, args ...string,
) (Output, error) {
	return r.Run(ctx, Options{
		Dir: dir, Args: args, Tier: tier, Limit: limit, ReadOnly: true,
	})
}

// Run executes with the caller's options as given.
func (r Runner) Run(ctx context.Context, opts Options) (Output, error) {
	if r.Remote != nil {
		return r.Remote(ctx, opts)
	}
	if r.Executable == "" {
		return Output{}, ErrNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = opts.Tier.Timeout()
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.Command(r.Executable, arguments(opts)...)
	cmd.Env = gitEnv(r.Env, opts.Env)
	setProcessGroup(cmd)
	cmd.Stdin = nil // Closed stdin: no pager, no credential prompt waiting on us.

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Output{}, fmt.Errorf("gitx: stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return Output{}, fmt.Errorf("gitx: stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return Output{}, fmt.Errorf("gitx: start %s: %w", r.Executable, err)
	}

	kill := func() { killProcessGroup(cmd) }
	defer context.AfterFunc(runCtx, kill)()

	// Both streams are read concurrently: a command whose output filled a pipe
	// buffer would otherwise deadlock against Wait.
	outCh := make(chan readResult, 1)
	errCh := make(chan readResult, 1)
	go func() { outCh <- readLimited(stdout, opts.Limit, true, kill) }()
	go func() { errCh <- readLimited(stderr, stderrLimit, false, nil) }()
	out := <-outCh
	errOut := <-errCh
	_ = cmd.Wait()

	result := Output{
		Stdout: string(out.data), Stderr: string(errOut.data), Truncated: out.overflow,
	}
	if cmd.ProcessState != nil {
		result.Status = cmd.ProcessState.ExitCode()
	}

	if err := runCtx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return result, fmt.Errorf("gitx: %s: %w after %s",
				commandName(opts.Args), ErrTimeout, timeout)
		}
		return result, fmt.Errorf("gitx: %s: %w", commandName(opts.Args), err)
	}
	if out.err != nil {
		return result, fmt.Errorf("gitx: read stdout: %w", out.err)
	}
	if errOut.err != nil {
		return result, fmt.Errorf("gitx: read stderr: %w", errOut.err)
	}
	return result, nil
}

// arguments is -C, the read flags, then the caller's words: git reads options
// before the command name.
func arguments(opts Options) []string {
	args := make([]string, 0, len(opts.Args)+4)
	if opts.Dir != "" {
		args = append(args, "-C", opts.Dir)
	}
	if opts.ReadOnly {
		// core.quotePath=false keeps a non-ASCII path from arriving as "\\346\\226\\207".
		args = append(args, "-c", "core.quotePath=false", "--no-optional-locks")
	}
	return append(args, opts.Args...)
}

func commandName(args []string) string {
	if len(args) == 0 {
		return "git"
	}
	return args[0]
}

// gitEnv merges the layers left to right — a later entry wins on a repeated key
// and keeps its position — and forces terminal prompting off: this runs from
// background work, where a git that decided to ask for a password would park on
// an answer nobody can give. A nil first layer is this process's environment.
func gitEnv(layers ...[]string) []string {
	env := make([]string, 0, 64)
	position := make(map[string]int, 64)
	add := func(entries []string) {
		for _, entry := range entries {
			key, _, ok := strings.Cut(entry, "=")
			// Forced below, so an inherited or caller-supplied "=1" cannot win.
			if ok && key == "GIT_TERMINAL_PROMPT" {
				continue
			}
			if ok {
				if index, seen := position[key]; seen {
					env[index] = entry
					continue
				}
				position[key] = len(env)
			}
			env = append(env, entry)
		}
	}
	if len(layers) == 0 || layers[0] == nil {
		add(os.Environ())
	} else {
		add(layers[0])
	}
	for _, layer := range layers[1:] {
		add(layer)
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0")
	// git folds case for non-ASCII only in a UTF-8 locale, and a window launched
	// from the desktop inherits none: without this, --regexp-ignore-case never
	// matches "ünicode" against "ÜNICODE". An unknown locale falls back to C,
	// which is what the child would have had anyway.
	if !utf8Locale(env) {
		env = append(env, "LC_ALL=C.UTF-8")
	}
	return env
}

// utf8Locale reports whether the effective character locale is UTF-8. LC_ALL
// beats LC_CTYPE beats LANG, as setlocale does; an empty value is unset.
func utf8Locale(env []string) bool {
	value := ""
	for _, key := range []string{"LANG", "LC_CTYPE", "LC_ALL"} {
		for _, entry := range env {
			if k, v, ok := strings.Cut(entry, "="); ok && k == key && v != "" {
				value = v
			}
		}
	}
	lower := strings.ToLower(value)
	return strings.Contains(lower, "utf-8") || strings.Contains(lower, "utf8")
}

type readResult struct {
	data     []byte
	overflow bool
	err      error
}

// readLimited drains r up to limit and then keeps draining without appending:
// a reader that walked away would block git on a full pipe. Keeping the whole
// chunk past the ceiling would make the ceiling advisory, so the last chunk is
// cut to what is still allowed. kill asks for git to be stopped at the ceiling.
func readLimited(r io.Reader, limit int, kill bool, onLimit func()) readResult {
	var buf bytes.Buffer
	chunk := make([]byte, 32*1024)
	overflow := false
	for {
		n, err := r.Read(chunk)
		if n > 0 {
			if limit <= 0 || buf.Len() < limit {
				keep := n
				if limit > 0 && buf.Len()+keep > limit {
					keep = limit - buf.Len()
				}
				buf.Write(chunk[:keep])
			}
			// The ceiling is hit whether the last chunk was cut or landed exactly
			// on it; only the first crossing asks for git to stop.
			if limit > 0 && buf.Len() >= limit && !overflow {
				overflow = true
				if kill && onLimit != nil {
					onLimit()
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = nil
			}
			return readResult{data: buf.Bytes(), overflow: overflow, err: err}
		}
	}
}
