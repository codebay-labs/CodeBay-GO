package hostrouter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/gitapi"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitx"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/pkg/sftp"
)

// dataHost owns independent read-channel admission, not a remote daemon link.
// A single admitted operation per host shares failures with all queued callers.
type dataHost struct {
	ctx         context.Context
	cancel      context.CancelFunc
	slot        chan struct{}
	masterUntil time.Time
	retryAt     time.Time
	failures    int
	lastErr     error
	sftpRetryAt time.Time
	sftpErr     error
	gitRetryAt  time.Time
	gitErr      error
}

func (r *Router) dataAllowedLocked(h string) error {
	if r.closed {
		return hostUnavailableError("disconnected", "host router is closed")
	}
	if !r.isKnownLocked(h) {
		return hostUnavailableError("not_configured", fmt.Sprintf("host %q is not configured", h))
	}
	if r.disabledHosts[h] {
		return hostUnavailableError("disabled", fmt.Sprintf("remote host %s is disabled", h))
	}
	if st := r.hosts[h]; st != nil {
		if st.stopped {
			return hostUnavailableError("disconnected", "remote host is disconnected")
		}
		if st.declined {
			return hostUnavailableError("auth_cancelled", "ssh authentication was cancelled")
		}
		if st.auth.Pending {
			return hostUnavailableError("auth_required", "ssh password required")
		}
	}
	return nil
}

func (r *Router) revokeDataLocked(host string) {
	if d := r.dataHosts[host]; d != nil {
		d.cancel()
		delete(r.dataHosts, host)
	}
}

func (r *Router) dataLease(ctx context.Context, host, method string) (context.Context, *dataHost, func(), error) {
	r.mu.Lock()
	if err := r.dataAllowedLocked(host); err != nil {
		r.mu.Unlock()
		return nil, nil, nil, err
	}
	d := r.dataHosts[host]
	if d == nil {
		lifetime, cancel := context.WithCancel(r.ctx)
		d = &dataHost{ctx: lifetime, cancel: cancel, slot: make(chan struct{}, 1)}
		r.dataHosts[host] = d
	}
	r.wg.Add(1)
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	stop := context.AfterFunc(d.ctx, cancel)
	cleanup := func() { stop(); cancel(); r.wg.Done() }
	select {
	case d.slot <- struct{}{}:
	case <-ctx.Done():
		cleanup()
		return nil, nil, nil, ctx.Err()
	}
	releaseHost := func() { <-d.slot; cleanup() }
	select {
	case r.dataSlots <- struct{}{}:
	case <-ctx.Done():
		releaseHost()
		return nil, nil, nil, ctx.Err()
	}
	release := func() { <-r.dataSlots; releaseHost() }
	if err := ctx.Err(); err != nil {
		release()
		return nil, nil, nil, err
	}
	r.mu.Lock()
	err := r.dataAllowedLocked(host)
	r.mu.Unlock()
	if err != nil {
		release()
		return nil, nil, nil, err
	}
	if d.lastErr != nil && time.Now().Before(d.retryAt) {
		err := d.lastErr
		release()
		return nil, nil, nil, err
	}
	if (files.IsSFTPRead(method) || method == protocol.MethodGitRepos) && d.sftpErr != nil && time.Now().Before(d.sftpRetryAt) {
		err := d.sftpErr
		release()
		return nil, nil, nil, err
	}
	if protocol.IsSSHDataGitRead(method) && method != protocol.MethodGitRepos && d.gitErr != nil && time.Now().Before(d.gitRetryAt) {
		err := d.gitErr
		release()
		return nil, nil, nil, err
	}

	return ctx, d, release, nil
}

func (d *dataHost) failed(err error) error {
	d.masterUntil = time.Time{}
	d.failures++
	d.retryAt = time.Now().Add(time.Duration(5<<min(d.failures-1, 4)) * time.Second)
	d.lastErr = err
	return err
}
func (d *dataHost) sftpFailed(err error) error {
	d.sftpErr = err
	d.sftpRetryAt = time.Now().Add(30 * time.Second)
	return err
}
func (d *dataHost) gitFailed(err error) error {
	d.gitErr = err
	d.gitRetryAt = time.Now().Add(30 * time.Second)
	return err
}
func (d *dataHost) succeeded() { d.failures = 0; d.lastErr = nil; d.retryAt = time.Time{} }

func (r *Router) dataMaster(ctx context.Context, host string, d *dataHost) error {
	if time.Now().Before(d.masterUntil) {
		return nil
	}
	r.askpass.preload(host)
	if err := r.ensureSSHMaster(ctx, host, readSSHConfig(r.opts.Settings)); err != nil {
		if ctx.Err() != nil {
			// A timed-out transport attempt must not release every queued repository
			// into another immediate authentication/probe. The caller still sees its cancellation.
			d.failed(hostUnavailableError("ssh_transport_failed", "SSH transport attempt was interrupted"))
			return ctx.Err()
		}
		reason := "ssh_transport_failed"
		if sshNeedsPassword(err.Error()) {
			reason = "auth_required"
		}
		return d.failed(hostUnavailableError(reason, fmt.Sprintf("SSH transport unavailable: %v", err)))
	}
	d.masterUntil = time.Now().Add(15 * time.Second)
	return nil
}

// dataSSH never opens a direct connection if the master disappears. No data
// operation probes the remote architecture, installs, or starts a daemon.
func (r *Router) dataSSH(ctx context.Context, host string, subsystem bool, args ...string) *exec.Cmd {
	cfg := readSSHConfig(r.opts.Settings)
	base := r.sshArgs(host, cfg)
	opts := []string{"-o", "ProxyCommand=false", "-o", "BatchMode=yes", "-T"}
	if subsystem {
		opts = append(opts, "-s")
	}
	base = append(opts, base...)
	base = append(base, args...)
	cmd := exec.CommandContext(ctx, "ssh", base...)
	r.askpass.applyEnv(cmd, host)
	return cmd
}

// openDataSFTP opens a fresh subsystem channel. Cancellation closes only this
// subprocess and its pipes; the authenticated SSH master stays untouched.
func (r *Router) openDataSFTP(ctx context.Context, host string, d *dataHost) (*sftp.Client, func(), error) {
	if r.opts.OpenDataSFTP != nil {
		return r.opts.OpenDataSFTP(ctx, host)
	}
	if err := r.dataMaster(ctx, host, d); err != nil {
		return nil, nil, err
	}
	cmd := r.dataSSH(ctx, host, true, "sftp")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, nil, err
	}
	diag := &stderrTail{limit: 4096}
	cmd.Stderr = diag
	if err = cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return nil, nil, d.failed(hostUnavailableError("ssh_transport_failed", err.Error()))
	}
	closeProc := func() { _ = stdin.Close(); _ = stdout.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }
	client, err := sftp.NewClientPipe(stdout, stdin, sftp.MaxConcurrentRequestsPerFile(4))
	if err != nil {
		// On a rejected subsystem, OpenSSH reports the distinction on stderr
		// just after stdout closes. Give only this channel a short chance to
		// exit and flush its diagnostics before forcing cleanup.
		_ = stdin.Close()
		_ = stdout.Close()
		exited := make(chan struct{})
		go func() { _ = cmd.Wait(); close(exited) }()
		select {
		case <-exited:
		case <-time.After(300 * time.Millisecond):
			_ = cmd.Process.Kill()
			<-exited
		}
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		dest, _ := launch.SplitSSHPort(host)
		// Mux clients can report a rejected session only as EOF. A live
		// master proves transport admission is still possible, not SFTP.
		// Keep Git eligible; if its own channel fails it trips transport cooldown.
		if strings.Contains(strings.ToLower(diag.String()), "subsystem request failed") || sshMasterAlive(ctx, sshControlPath(host), dest) {
			return nil, nil, d.sftpFailed(hostUnavailableError("sftp_unavailable", "SSH server could not open the SFTP subsystem"))
		}
		return nil, nil, d.failed(hostUnavailableError("ssh_transport_failed", fmt.Sprintf("SFTP channel unavailable: %v", err)))
	}
	return client, func() { closeProc(); _ = client.Close() }, nil
}

// dataResult marshals the same response DTO as a remote daemon handler.
func dataResult(v any, err error) (json.RawMessage, error) {
	if err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

func isDataConnectionError(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, sftp.ErrSSHFxConnectionLost) || errors.Is(err, sftp.ErrSSHFxNoConnection)
}

// callDataRead is entered only after the RPC auth middleware has authorized
// the existing typed method. Unsupported methods keep the remote daemon path.
func (r *Router) callDataRead(ctx context.Context, host, method string, params json.RawMessage) (json.RawMessage, error) {
	ctx, d, release, err := r.dataLease(ctx, host, method)
	if err != nil {
		return nil, err
	}
	defer release()
	var remote *files.RemoteService
	if files.IsSFTPRead(method) || method == protocol.MethodGitRepos {
		c, closeChannel, openErr := r.openDataSFTP(ctx, host, d)
		if openErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var pe *protocol.Error
			if errors.As(openErr, &pe) && pe.Code == protocol.CodeHostUnavailable {
				return nil, openErr
			}
			return nil, d.sftpFailed(hostUnavailableError("sftp_unavailable", openErr.Error()))
		}
		defer closeChannel()
		d.sftpErr = nil
		remote = files.NewRemote(c)
	}
	var v any
	if files.IsSFTPRead(method) {
		v, err = remote.ReadRPC(ctx, method, params)
	} else {
		var remoteFS gitread.RemoteFS
		if remote != nil {
			remoteFS = dataRemoteFS{remote: remote, hostState: d}
		}
		svc := gitapi.NewRemote(func(callCtx context.Context, o gitx.Options) (gitx.Output, error) {
			return r.runDataGit(callCtx, host, d, o)
		}, remoteFS)
		var handled bool
		v, handled, err = svc.ReadRemote(ctx, method, params)
		if !handled {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "unsupported SSH data read")
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if isDataConnectionError(err) {
		return nil, d.failed(hostUnavailableError("ssh_transport_failed", "SSH data channel disconnected"))
	}
	var pe *protocol.Error
	if errors.As(err, &pe) && pe.Code == protocol.CodeHostUnavailable {
		return nil, err
	}
	d.succeeded()
	return dataResult(v, err)
}

// Preserve SFTP disconnect errors through Git's typed filesystem parser so a
// failed discovery opens the shared transport breaker rather than becoming
// an unclassified per-directory failure.
type dataRemoteFS struct {
	remote    *files.RemoteService
	hostState *dataHost
}

func (f dataRemoteFS) ReadDir(ctx context.Context, p string) ([]fs.DirEntry, error) {
	v, e := f.remote.ReadDir(ctx, p)
	if isDataConnectionError(e) {
		e = f.hostState.failed(hostUnavailableError("ssh_transport_failed", "SSH repository discovery disconnected"))
	}
	return v, e
}
func (f dataRemoteFS) Stat(ctx context.Context, p string) (fs.FileInfo, error) {
	v, e := f.remote.Stat(ctx, p)
	if isDataConnectionError(e) {
		e = f.hostState.failed(hostUnavailableError("ssh_transport_failed", "SSH repository discovery disconnected"))
	}
	return v, e
}
