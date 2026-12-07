package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ipc"
)

// sshForward is one long-lived `ssh -N -L` from this machine to the daemon's
// loopback WebSocket listener. The tunnel outlives the bootstrap that opened it
// and is closed when the app quits or the daemon is restarted.
type sshForward struct {
	host   string
	wsPort int
	addr   string
	token  string
	cmd    *exec.Cmd
	diag   *stderrTail
	done   chan struct{}

	mu      sync.Mutex
	waitErr error
}

// dial opens one WebSocket through the tunnel. The upgrade carries the token;
// the frames inside are the daemon protocol unchanged.
func (f *sshForward) dial() (net.Conn, error) {
	return ipc.DialWebSocket(f.addr, f.token)
}

// Close ends the ssh client; the server-side forward disappears with it.
func (f *sshForward) Close() error {
	if f == nil || f.cmd == nil || f.cmd.Process == nil {
		return nil
	}
	return f.cmd.Process.Kill()
}

// failure explains why the ssh client exited. It is nil while the process is
// still alive, so a readiness loop can distinguish "not yet" from "gone".
func (f *sshForward) failure() error {
	select {
	case <-f.done:
		f.mu.Lock()
		err := f.waitErr
		f.mu.Unlock()
		detail := strings.TrimSpace(f.diag.String())
		if err != nil && detail != "" {
			return fmt.Errorf("%w: %s", err, detail)
		}
		if err != nil {
			return err
		}
		if detail != "" {
			return fmt.Errorf("ssh forward exited: %s", detail)
		}
		return fmt.Errorf("ssh forward exited")
	default:
		return nil
	}
}

// startRemoteForward picks a free local port, starts the tunnel and waits until
// the daemon answers a WebSocket handshake through it. Readiness is a real
// handshake, not just a local listener: ssh accepts the local port before the
// remote side is necessarily serving.
func startRemoteForward(ctx context.Context, host string, wsPort int, token string) (*sshForward, error) {
	localPort, err := freeLocalPort()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("ssh", sshForwardArgs(host, localPort, wsPort)...)
	sshAskpassEnv(cmd, host)
	diag := &stderrTail{limit: 8 << 10}
	cmd.Stderr = diag
	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer devnull.Close()
	cmd.Stdin, cmd.Stdout = devnull, devnull
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ssh forward: %w", err)
	}
	f := &sshForward{
		host:   host,
		wsPort: wsPort,
		addr:   fmt.Sprintf("127.0.0.1:%d", localPort),
		token:  token,
		cmd:    cmd,
		diag:   diag,
		done:   make(chan struct{}),
	}
	go func() {
		err := cmd.Wait()
		f.mu.Lock()
		f.waitErr = err
		f.mu.Unlock()
		close(f.done)
	}()
	if err := f.waitReady(ctx); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// waitReady polls the tunnel until a WebSocket handshake succeeds.
func (f *sshForward) waitReady(ctx context.Context) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var last error
	for {
		select {
		case <-f.done:
			return f.failure()
		case <-ctx.Done():
			if last != nil {
				return fmt.Errorf("%w (%v)", ctx.Err(), last)
			}
			return ctx.Err()
		case <-ticker.C:
			conn, err := f.dial()
			if err == nil {
				_ = conn.Close()
				return nil
			}
			last = err
		}
	}
}

// sshForwardArgs inserts the local forward before the destination. ssh treats
// every option after the destination as a remote command, so order matters.
func sshForwardArgs(host string, localPort, wsPort int) []string {
	args := sshForwardArgsBase(host)
	dest := args[len(args)-1]
	out := append([]string{}, args[:len(args)-1]...)
	out = append(out,
		"-o", "ExitOnForwardFailure=yes",
		// A mux client hands -L to the master and exits 255 at once, so the
		// tunnel outlives the process we kill on close. Give the forward its
		// own connection: it owns the listener and dies with it.
		"-o", "ControlPath=none",
		"-N",
		"-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", localPort, wsPort),
	)
	return append(out, dest)
}

// sshForwardArgsBase is sshArgs without its control socket: ssh keeps the
// first ControlPath it is given, so appending none after it would not help.
func sshForwardArgsBase(host string) []string {
	args := sshArgs(host)
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "-o" && i+1 < len(args) && strings.HasPrefix(args[i+1], "ControlPath=") {
			i++
			continue
		}
		out = append(out, args[i])
	}
	return out
}

// freeLocalPort reserves an ephemeral loopback port, then releases it for ssh.
func freeLocalPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// remoteWSPort derives a stable per-user port. A shared server has many users;
// a fixed port would collide between them.
func remoteWSPort(uid int) int {
	if uid < 0 {
		uid = -uid
	}
	return 30000 + uid%20000
}

// remoteUserID reads the server account whose port and token we use.
func remoteUserID(ctx context.Context, host string) (int, error) {
	out, err := sshOutputRetry(ctx, host, "id -u")
	if err != nil {
		return 0, err
	}
	uid, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || uid < 0 {
		return 0, fmt.Errorf("unexpected id -u output %q", strings.TrimSpace(out))
	}
	return uid, nil
}

// remoteRPCToken reads the WebSocket credential the daemon creates on first
// use. The daemon starts in the background, so a missing file is retried for a
// short window instead of failing the whole bootstrap immediately.
func remoteRPCToken(ctx context.Context, host string) (string, error) {
	deadline := time.Now().Add(8 * time.Second)
	for {
		attemptCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		out, err := sshOutput(attemptCtx, host, `cat "$HOME/.codebay/data/codebay-go/rpc-token" 2>/dev/null`)
		cancel()
		if token := strings.TrimSpace(out); err == nil && token != "" {
			return token, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			if err != nil {
				return "", err
			}
			return "", fmt.Errorf("the server token file is empty")
		}
		select {
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// remoteDaemonRestartScript stops a daemon that does not serve this user's
// WebSocket port. A daemon from before the tunnel transport has no listener,
// and the lock it holds makes the new one exit; a daemon already on our port
// is left alone.
func remoteDaemonRestartScript(wsPort int) string {
	return remoteDaemonScript(wsPort, true)
}

// remoteDaemonStopScript stops every daemon this app started on the server,
// regardless of the port it serves. It is used when a fresh binary has to
// replace one that is already listening on the right port.
func remoteDaemonStopScript() string {
	return remoteDaemonScript(0, false)
}

// remoteDaemonScript kills the daemons that share this app's isolated data
// home. keepCurrent leaves a daemon already serving wsPort alone, so a normal
// connect does not disturb a working tunnel.
func remoteDaemonScript(wsPort int, keepCurrent bool) string {
	port := "-"
	if keepCurrent {
		port = fmt.Sprintf("CODEBAY_WS_ADDR=127.0.0.1:%d", wsPort)
	}
	// ponytail: one exec kept under ~600B — the SSH bridge stalls or drops exec
	// payloads above ~700B; lift the ceiling once the bridge is fixed.
	return fmt.Sprintf(`k=""; for p in $(pgrep -u "$(id -u)" -f '[c]odebay-go --daemon($| )'); do e=$(tr '\0' '\n' </proc/$p/environ); printf '%%s\n' "$e" | grep -qE "(XDG_DATA_HOME|CODEBAY_DATA_DIR)=$HOME/.codebay/data" || continue; printf '%%s\n' "$e" | grep -qx '%s' && continue; k="$k $p"; kill $p 2>/dev/null; done; a=""; for i in $(seq 50); do a=""; for p in $k; do kill -0 $p 2>/dev/null && a="$a $p"; done; [ -z "$a" ] && break; sleep .1; done; [ -n "$a" ] && kill -9 $a 2>/dev/null; if [ -n "$k" ]; then echo "RESTARTED:$k"; else echo CURRENT; fi`, port)
}

// stopLegacyRemoteDaemon returns "RESTARTED:<pids>" when it had to stop one.
func stopLegacyRemoteDaemon(ctx context.Context, host string, wsPort int) (string, error) {
	out, err := sshOutputRetry(ctx, host, remoteDaemonRestartScript(wsPort))
	return strings.TrimSpace(out), err
}
