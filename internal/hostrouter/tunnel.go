package hostrouter

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
)

// hostTunnel is the local unix socket that byte-forwards to the remote daemon
// over per-connection `--daemon-stdio` streams. It supports multiple
// concurrent local clients and is torn down with its host link.
type hostTunnel struct {
	host string
	path string
	ln   net.Listener

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
	wg     sync.WaitGroup
	once   sync.Once
}

// startTunnelLocked creates the local unix listener for host. r.mu must be
// held; the listener is registered on the returned hostTunnel and closed by
// tunnel.Close.
func (r *Router) startTunnelLocked(host string, _ *hostLink) (*hostTunnel, error) {
	path := r.tunnelPath(host)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(path)
		return nil, err
	}
	t := &hostTunnel{host: host, path: path, ln: ln, conns: map[net.Conn]struct{}{}}
	t.wg.Add(1)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer t.wg.Done()
		t.acceptLoop(r)
	}()
	return t, nil
}

func (t *hostTunnel) acceptLoop(r *Router) {
	for {
		local, err := t.ln.Accept()
		if err != nil {
			return
		}
		if !t.track(local) {
			_ = local.Close()
			continue
		}
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			t.serve(r, local)
		}()
	}
}

// track registers c for shutdown and accounts for the goroutine that owns it.
// It returns false once the tunnel is closing.
func (t *hostTunnel) track(c net.Conn) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.conns[c] = struct{}{}
	t.wg.Add(1)
	return true
}

func (t *hostTunnel) untrack(c net.Conn) {
	t.mu.Lock()
	delete(t.conns, c)
	t.mu.Unlock()
}

func (t *hostTunnel) serve(r *Router, local net.Conn) {
	defer t.wg.Done()
	defer t.untrack(local)
	defer local.Close()

	remote, err := r.openTunnelConn(r.ctx, t.host)
	if err != nil {
		r.appendLog(t.host, r.currentAttempt(t.host), "tunnel connection failed: %v", err)
		return
	}
	if !t.track(remote) {
		_ = remote.Close()
		return
	}
	defer func() {
		t.untrack(remote)
		_ = remote.Close()
		t.wg.Done()
	}()

	// Either direction ending closes both ends so the peer unblocks.
	var copies sync.WaitGroup
	copies.Add(2)
	go func() {
		defer copies.Done()
		_, _ = io.Copy(remote, local)
		_ = remote.Close()
		_ = local.Close()
	}()
	go func() {
		defer copies.Done()
		_, _ = io.Copy(local, remote)
		_ = remote.Close()
		_ = local.Close()
	}()
	copies.Wait()
}

func (r *Router) openTunnelConn(ctx context.Context, host string) (net.Conn, error) {
	if r.opts.OpenStdioConn != nil {
		return r.opts.OpenStdioConn(ctx, host)
	}
	cfg := readSSHConfig(r.opts.Settings)
	r.askpass.preload(host)
	if err := r.ensureSSHMaster(ctx, host, cfg); err != nil {
		return nil, err
	}
	return r.newRemoteStdioConn(host, cfg)
}

// Close stops accepting new clients, closes every active stream and removes
// the unix socket. It waits for all forwarding goroutines to exit.
func (t *hostTunnel) Close() {
	if t == nil {
		return
	}
	t.once.Do(func() {
		t.mu.Lock()
		t.closed = true
		conns := make([]net.Conn, 0, len(t.conns))
		for c := range t.conns {
			conns = append(conns, c)
		}
		t.mu.Unlock()
		_ = t.ln.Close()
		for _, c := range conns {
			_ = c.Close()
		}
		t.wg.Wait()
		_ = os.Remove(t.path)
	})
}
