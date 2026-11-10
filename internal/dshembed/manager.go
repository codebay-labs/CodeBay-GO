// Package dshembed runs a DeepSeek Harness web host that CodeBay owns: it boots
// a dedicated DSH profile, starts the host as a child process, authenticates
// against the one-shot token URL the host prints on stdout, and hands the caller
// an Endpoint the embedded webview can load.
//
// The host is not a general-purpose DSH instance: the profile is created from
// the shipped web template, carries a small client plugin that puts the page in
// embed mode, and copies the model-provider entries of an existing profile so
// that sessions started from CodeBay can answer with the user's own models.
package dshembed

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/launch"
)

const (
	// defaultExecutable is the CLI the resolver looks for on PATH.
	defaultExecutable = "dsh"
	// defaultProfile is the DSH profile CodeBay owns.
	defaultProfile = "codebay"
	// startupTimeout bounds the host boot and the token-to-cookie exchange.
	startupTimeout = 60 * time.Second
	// stopGrace is how long a host gets to exit on SIGTERM before SIGKILL.
	stopGrace = 5 * time.Second
	// killGrace bounds the wait after a SIGKILL or a failed start.
	killGrace = 2 * time.Second
	// authTimeout bounds the one HTTP request that trades the token for a cookie.
	authTimeout = 15 * time.Second
	// cookiePrefix is the name prefix of the session cookie the host issues.
	cookiePrefix = "dsh-auth-"
)

// Options configures a Manager. The zero value is usable: the executable is
// resolved from PATH, the home from $DSH_HOME, and the profile is "codebay".
type Options struct {
	// Executable is the dsh binary. Empty resolves "dsh" with the platform's
	// executable lookup.
	Executable string
	// Home is DSH_HOME. Empty falls back to the environment, then to ~/.dsh.
	Home string
	// Profile is the profile name under Home/profiles. Empty means "codebay".
	Profile string
	// Logf receives progress and diagnostics. Nil is a no-op.
	Logf func(format string, args ...any)
}

// Endpoint is a running host: the origin the webview loads, the port it
// listens on, the auth cookie to inject, and the host's process id.
type Endpoint struct {
	// Origin is http://127.0.0.1:<port>.
	Origin string
	// Port is the port the host chose for itself.
	Port int
	// Cookie is the dsh-auth-<base64url(sha256(authority))> session cookie.
	Cookie *http.Cookie
	// PID is the host process id.
	PID int
}

// Manager owns one DSH web host for the lifetime of a CodeBay window. Its
// methods are safe for concurrent use; a slow Ensure holds the lock so a second
// caller waits for the same start instead of spawning another host.
type Manager struct {
	opts Options

	mu       sync.Mutex
	endpoint *Endpoint
	cmd      *exec.Cmd
	done     chan struct{}
	exitErr  error
	cancel   context.CancelFunc
	stderr   *tailBuffer
}

// New returns a Manager. It does not resolve the executable or touch the
// profile: Ensure does that, so constructing a manager is always cheap.
func New(opts Options) *Manager {
	if opts.Profile == "" {
		opts.Profile = defaultProfile
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	return &Manager{opts: opts}
}

// Ensure returns a running endpoint, starting the profile and the host when
// needed. It is idempotent: a live host is returned as cached, a dead one is
// replaced and re-authenticated. The caller's context bounds only this call.
func (m *Manager) Ensure(ctx context.Context) (Endpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.endpoint != nil && m.aliveLocked() {
		return *m.endpoint, nil
	}
	if m.endpoint != nil {
		m.logf("dshembed: dsh host is no longer running; restarting")
	}
	if err := m.stopLocked(); err != nil {
		return Endpoint{}, err
	}
	return m.startLocked(ctx)
}

// Refresh stops the host if it is running and starts a fresh one, which is the
// only way to recover from a host that is up but wedged. The new endpoint has a
// new port, pid and cookie.
func (m *Manager) Refresh(ctx context.Context) (Endpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.stopLocked(); err != nil {
		return Endpoint{}, err
	}
	return m.startLocked(ctx)
}

// Stop shuts the host down: SIGTERM to its process group, SIGKILL after five
// seconds. It is safe to call when nothing is running and repeatedly.
func (m *Manager) Stop() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.stopLocked()
}

// SessionURL is the embed URL for one session. It returns "" before the first
// successful Ensure, because there is no origin to point at yet.
func (m *Manager) SessionURL(sessionID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.endpoint == nil {
		return ""
	}
	return m.endpoint.Origin + "/?embed=1&session=" + url.QueryEscape(sessionID)
}

// Available reports whether the dsh executable can be resolved. It does not
// start anything, so the app can grey out the embedded view without paying for a
// boot.
func (m *Manager) Available() bool {
	_, err := m.executable()
	return err == nil
}

// ProfileDir is the profile directory this manager owns, whether or not it
// exists yet.
func (m *Manager) ProfileDir() string {
	return filepath.Join(m.home(), "profiles", m.profile())
}

// startLocked boots the profile when needed and starts the host. The caller
// holds m.mu.
func (m *Manager) startLocked(ctx context.Context) (Endpoint, error) {
	exe, err := m.executable()
	if err != nil {
		return Endpoint{}, err
	}
	if err := m.ensureProfile(ctx, exe); err != nil {
		return Endpoint{}, err
	}

	// The process outlives the caller's context (a window keeps the host for its
	// whole life), so its lifetime is controlled by Stop, not by ctx.
	procCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(procCtx, exe, "--profile", m.profile(), "--port", "0", "--no-open")
	cmd.Env = m.environ()
	setProcessGroup(cmd)

	stdoutR, stdoutW := io.Pipe()
	stderrR, stderrW := io.Pipe()
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW

	tokens := make(chan tokenAnnouncement, 1)
	stderr := newTailBuffer(8 << 10)
	go scanTokenLines(stdoutR, tokens, m.logf)
	go func() { _, _ = io.Copy(stderr, stderrR) }()

	if err := cmd.Start(); err != nil {
		_ = stdoutW.Close()
		_ = stderrW.Close()
		cancel()
		return Endpoint{}, fmt.Errorf("dshembed: start %s: %w", exe, err)
	}

	done := make(chan struct{})
	go func() {
		err := cmd.Wait()
		// Closing the writers after the child is gone gives the scanners EOF and
		// lets the pipe copy goroutines, which Wait already joined, finish.
		_ = stdoutW.Close()
		_ = stderrW.Close()
		m.exitErr = err
		close(done)
	}()

	m.cmd, m.done, m.cancel, m.stderr = cmd, done, cancel, stderr

	timeout := time.NewTimer(startupTimeout)
	defer timeout.Stop()

	announcement, announced := tokenAnnouncement{}, false
	take := func(a tokenAnnouncement, ok bool) {
		if ok {
			announcement, announced = a, true
		}
	}

	select {
	case a, ok := <-tokens:
		take(a, ok)
	case <-done:
	case <-timeout.C:
		return Endpoint{}, m.startErrorLocked(fmt.Errorf("dshembed: timed out after %s waiting for the dsh web URL", startupTimeout))
	case <-ctx.Done():
		m.abortStartLocked()
		return Endpoint{}, ctx.Err()
	}
	if !announced {
		// The host may have announced the URL and exited right after: a queued
		// announcement is still usable, a missing one is a start failure.
		select {
		case a, ok := <-tokens:
			take(a, ok)
		default:
		}
	}
	if !announced {
		return Endpoint{}, m.startErrorLocked(fmt.Errorf("dshembed: dsh host did not print its web URL"))
	}

	origin := fmt.Sprintf("http://127.0.0.1:%d", announcement.Port)
	cookie, err := exchangeToken(announcement.URL, origin)
	if err != nil {
		return Endpoint{}, m.startErrorLocked(err)
	}

	ep := Endpoint{Origin: origin, Port: announcement.Port, Cookie: cookie, PID: cmd.Process.Pid}
	m.endpoint = &ep
	m.logf("dshembed: dsh web host ready at %s (pid %d)", origin, ep.PID)
	return ep, nil
}

// startErrorLocked turns a start failure into an error that carries the child's
// exit status and stderr tail, then stops the child. The caller holds m.mu.
func (m *Manager) startErrorLocked(base error) error {
	tail := m.stderrTail()
	var exitErr error
	if m.done != nil {
		select {
		case <-m.done:
			exitErr = m.exitErr
		default:
		}
	}
	m.abortStartLocked()
	if exitErr != nil {
		base = fmt.Errorf("%w: %v", base, exitErr)
	}
	if tail != "" {
		base = fmt.Errorf("%w; stderr: %s", base, tail)
	}
	return base
}

// stopLocked terminates the host and clears the cache. The caller holds m.mu.
func (m *Manager) stopLocked() error {
	cmd, done, cancel := m.cmd, m.done, m.cancel
	m.endpoint = nil
	if cmd == nil || cmd.Process == nil {
		m.clearProcessLocked()
		return nil
	}

	terminateHost(cmd)
	select {
	case <-done:
	case <-time.After(stopGrace):
		m.logf("dshembed: dsh host did not exit on SIGTERM; killing it")
		killHost(cmd)
		select {
		case <-done:
		case <-time.After(killGrace):
			if cancel != nil {
				cancel()
			}
			m.clearProcessLocked()
			return fmt.Errorf("dshembed: dsh host did not exit after SIGKILL")
		}
	}
	if cancel != nil {
		cancel()
	}
	if m.exitErr != nil {
		m.logf("dshembed: dsh host exited: %v", m.exitErr)
	}
	m.clearProcessLocked()
	return nil
}

// abortStartLocked kills a host that failed to become usable. The caller holds
// m.mu.
func (m *Manager) abortStartLocked() {
	if m.cmd != nil && m.cmd.Process != nil {
		killHost(m.cmd)
		select {
		case <-m.done:
		case <-time.After(killGrace):
		}
	}
	if m.cancel != nil {
		m.cancel()
	}
	m.clearProcessLocked()
}

// clearProcessLocked forgets the process state. The caller holds m.mu.
func (m *Manager) clearProcessLocked() {
	m.endpoint = nil
	m.cmd = nil
	m.done = nil
	m.cancel = nil
	m.exitErr = nil
	m.stderr = nil
}

// aliveLocked reports whether the host process is still running. The caller
// holds m.mu.
func (m *Manager) aliveLocked() bool {
	if m.cmd == nil || m.cmd.Process == nil || m.done == nil {
		return false
	}
	select {
	case <-m.done:
		return false
	default:
		return true
	}
}

// executable resolves the dsh binary, keeping the resolver (PATH order,
// platform executable bit) in one place.
func (m *Manager) executable() (string, error) {
	name := m.opts.Executable
	if name == "" {
		name = defaultExecutable
	}
	path, err := (launch.Machine{}).Resolver().Resolve(name)
	if err != nil {
		return "", fmt.Errorf("dshembed: %w", err)
	}
	return path, nil
}

// home is DSH_HOME: the option, then the environment, then ~/.dsh.
func (m *Manager) home() string {
	if m.opts.Home != "" {
		return m.opts.Home
	}
	if env := os.Getenv("DSH_HOME"); env != "" {
		return env
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".dsh")
}

// profile is the profile name, defaulted by New.
func (m *Manager) profile() string { return m.opts.Profile }

// environ is this process's environment with DSH_HOME pointing at the profile
// tree the manager owns.
func (m *Manager) environ() []string {
	env := launch.Environ().Clone()
	env["DSH_HOME"] = m.home()
	return env.List()
}

// stderrTail is the retained stderr of the current or last start, trimmed for an
// error message.
func (m *Manager) stderrTail() string {
	if m.stderr == nil {
		return ""
	}
	return m.stderr.String()
}

// logf writes through the caller's logger.
func (m *Manager) logf(format string, args ...any) {
	m.opts.Logf(format, args...)
}

// tailBuffer keeps the last size bytes written to it: a start failure needs the
// lines around the error, not the whole log.
type tailBuffer struct {
	mu   sync.Mutex
	buf  []byte
	size int
}

func newTailBuffer(size int) *tailBuffer { return &tailBuffer{size: size} }

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if over := len(b.buf) - b.size; over > 0 {
		b.buf = append(b.buf[:0], b.buf[over:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}

// scanTokenLines reads the host's stdout until EOF, forwarding the one line that
// announces the web URL. Every other line is diagnostic and goes to the logger;
// the token line itself is not logged, because its query string is a secret.
func scanTokenLines(r io.Reader, tokens chan<- tokenAnnouncement, logf func(string, ...any)) {
	defer close(tokens)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	announced := false
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if announcement, ok := parseTokenLine(line); ok {
			// The query string is a one-shot secret: it never reaches the log,
			// even if the host repeats the line.
			if !announced {
				announced = true
				tokens <- announcement
			}
			continue
		}
		if strings.TrimSpace(line) != "" {
			logf("dsh: %s", line)
		}
	}
}

// exchangeToken trades the one-shot token URL for the session cookie. The host
// answers the token URL with a 303 whose Set-Cookie carries the auth cookie, so
// a cookie jar both follows the redirect and collects the cookie.
func exchangeToken(tokenURL, origin string) (*http.Cookie, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("dshembed: create cookie jar: %w", err)
	}
	client := &http.Client{Jar: jar, Timeout: authTimeout}
	resp, err := client.Get(tokenURL)
	if err != nil {
		return nil, fmt.Errorf("dshembed: exchange %s token: %w", origin, err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	originURL, err := url.Parse(origin)
	if err != nil {
		return nil, fmt.Errorf("dshembed: parse origin %q: %w", origin, err)
	}
	for _, cookie := range jar.Cookies(originURL) {
		if strings.HasPrefix(cookie.Name, cookiePrefix) {
			return cookie, nil
		}
	}
	return nil, fmt.Errorf("dshembed: no %s* cookie after token exchange (status %s)", cookiePrefix, resp.Status)
}
