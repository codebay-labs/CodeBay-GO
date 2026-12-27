package chatbridge

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testSelfTailscaleIP = "100.64.0.1"
	testPeerTailscaleIP = "100.64.0.10"
)

type fakeTailscale struct {
	mu     sync.Mutex
	status TailscaleStatus
	err    error
	delay  time.Duration
	calls  int
}

func newFakeTailscale() *fakeTailscale {
	return &fakeTailscale{status: TailscaleStatus{
		Running: true,
		SelfIPs: []netip.Addr{netip.MustParseAddr(testSelfTailscaleIP)},
		Peers: []TailscalePeer{
			{IPs: []netip.Addr{netip.MustParseAddr(testPeerTailscaleIP)}, Online: true},
		},
	}}
}

func (f *fakeTailscale) Status(ctx context.Context) (TailscaleStatus, error) {
	f.mu.Lock()
	f.calls++
	status, err, delay := f.status, f.err, f.delay
	f.mu.Unlock()
	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return TailscaleStatus{}, ctx.Err()
		}
	}
	if err != nil {
		return TailscaleStatus{}, err
	}
	return status, nil
}

func (f *fakeTailscale) setStatus(status TailscaleStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status = status
}

func (f *fakeTailscale) setError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeTailscale) setDelay(delay time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delay = delay
}

func (f *fakeTailscale) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestCLITailscaleStatusParsingAndErrors(t *testing.T) {
	if got := NewCLITailscale(); got.Bin != "tailscale" || got.Timeout != DefaultTailscaleTimeout {
		t.Fatalf("NewCLITailscale defaults = bin %q timeout %v", got.Bin, got.Timeout)
	}

	validJSON := []byte(`{
		"BackendState":"Running",
		"Self":{"TailscaleIPs":["100.64.0.1","fd7a:115c:a1e0::1"],"HostName":"secret-self"},
		"Peer":{
			"nodekey:online":{"TailscaleIPs":["100.64.0.10","fd7a::10"],"Online":true,"HostName":"secret-peer","DNSName":"secret-peer.tailnet.ts.net"},
			"nodekey:offline":{"TailscaleIPs":["100.64.0.11"],"Online":false,"HostName":"secret-offline"}
		}
	}`)
	cli := &CLITailscale{
		Bin:     "custom-tailscale",
		Timeout: 50 * time.Millisecond,
		run: func(ctx context.Context, bin string) ([]byte, error) {
			if bin != "custom-tailscale" {
				t.Fatalf("bin = %q", bin)
			}
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("status call missing deadline")
			}
			return validJSON, nil
		},
	}
	status, err := cli.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !status.Running || len(status.SelfIPs) != 1 || status.SelfIPs[0] != netip.MustParseAddr(testSelfTailscaleIP) {
		t.Fatalf("self = %+v", status.SelfIPs)
	}
	if len(status.Peers) != 2 {
		t.Fatalf("peers = %+v", status.Peers)
	}
	var onlineFound, offlineFound bool
	for _, peer := range status.Peers {
		if len(peer.IPs) != 1 {
			t.Fatalf("peer kept non-IPv4 address: %+v", peer)
		}
		if peer.IPs[0] == netip.MustParseAddr(testPeerTailscaleIP) {
			onlineFound = peer.Online
		}
		if peer.IPs[0] == netip.MustParseAddr("100.64.0.11") {
			offlineFound = !peer.Online
		}
	}
	if !onlineFound || !offlineFound {
		t.Fatalf("parsed peer state mismatch: %+v", status.Peers)
	}

	for name, raw := range map[string]string{
		"malformed":        `{`,
		"stopped":          `{"BackendState":"Stopped","Self":{"TailscaleIPs":["100.64.0.1"]}}`,
		"missing self":     `{"BackendState":"Running","Peer":{}}`,
		"no self ipv4":     `{"BackendState":"Running","Self":{"TailscaleIPs":["fd7a::1"]}}`,
		"bad self address": `{"BackendState":"Running","Self":{"TailscaleIPs":["not-an-ip"]}}`,
		"bad peer address": `{"BackendState":"Running","Self":{"TailscaleIPs":["100.64.0.1"]},"Peer":{"n":{"TailscaleIPs":["bad"],"Online":true}}}`,
	} {
		cli := &CLITailscale{run: func(context.Context, string) ([]byte, error) { return []byte(raw), nil }}
		if _, err := cli.Status(context.Background()); !errors.Is(err, ErrTailscaleUnavailable) {
			t.Fatalf("%s: err = %v, want ErrTailscaleUnavailable", name, err)
		}
	}

	secretErr := &CLITailscale{run: func(context.Context, string) ([]byte, error) {
		return nil, errors.New("tailscale status failed for secret-node-name")
	}}
	if _, err := secretErr.Status(context.Background()); !errors.Is(err, ErrTailscaleUnavailable) {
		t.Fatalf("command error = %v", err)
	} else if strings.Contains(err.Error(), "secret-node-name") {
		t.Fatalf("status error leaked node identity: %v", err)
	}

	slow := &CLITailscale{Timeout: 30 * time.Millisecond, run: func(ctx context.Context, _ string) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	start := time.Now()
	if _, err := slow.Status(context.Background()); !errors.Is(err, ErrTailscaleUnavailable) {
		t.Fatalf("timeout error = %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("tailscale status timeout took %v", elapsed)
	}
}

func TestValidateLocalTailscale(t *testing.T) {
	status := TailscaleStatus{
		Running: true,
		SelfIPs: []netip.Addr{netip.MustParseAddr(testSelfTailscaleIP)},
	}
	if err := ValidateLocalTailscale(status, netip.MustParseAddr(testSelfTailscaleIP)); err != nil {
		t.Fatalf("valid local node rejected: %v", err)
	}
	if err := ValidateLocalTailscale(status, netip.MustParseAddr("100.64.0.99")); !errors.Is(err, ErrNotTailscaleNode) {
		t.Fatalf("non-local address err = %v", err)
	}
	stopped := status
	stopped.Running = false
	if err := ValidateLocalTailscale(stopped, netip.MustParseAddr(testSelfTailscaleIP)); !errors.Is(err, ErrNotTailscaleNode) {
		t.Fatalf("stopped node err = %v", err)
	}
	for _, raw := range []string{"192.168.1.5", "127.0.0.1", "fd7a:115c:a1e0::1"} {
		if err := ValidateLocalTailscale(status, netip.MustParseAddr(raw)); !errors.Is(err, ErrNotTailscaleNode) {
			t.Fatalf("address %s err = %v", raw, err)
		}
	}
}

func TestNewServerRequiresTailscaleClient(t *testing.T) {
	if _, err := NewServer(Config{Backend: newFakeBackend(), Token: testToken}); err == nil {
		t.Fatal("NewServer accepted missing Tailscale client")
	}
}

func TestTailscalePeerVerification(t *testing.T) {
	t.Run("online peer accepted", func(t *testing.T) {
		backend := newFakeBackend()
		fake := newFakeTailscale()
		server := newTestServerWithTailscale(t, backend, fake, 0)
		rec := request(server, http.MethodGet, "/v1/groups", "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
		}
		if fake.callCount() != 1 {
			t.Fatalf("tailscale calls = %d, want 1", fake.callCount())
		}
	})

	t.Run("local self address accepted", func(t *testing.T) {
		backend := newFakeBackend()
		fake := newFakeTailscale()
		server := newTestServerWithTailscale(t, backend, fake, 0)
		rec := request(server, http.MethodGet, "/v1/groups", "", func(r *http.Request) {
			r.RemoteAddr = testSelfTailscaleIP + ":55555"
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("same range non-node rejected", func(t *testing.T) {
		backend := newFakeBackend()
		fake := newFakeTailscale()
		server := newTestServerWithTailscale(t, backend, fake, 0)
		rec := request(server, http.MethodGet, "/v1/groups", "", func(r *http.Request) {
			r.RemoteAddr = "100.64.0.77:44444"
		})
		msg := assertError(t, rec, http.StatusForbidden)
		if msg != "forbidden" {
			t.Fatalf("message = %q", msg)
		}
		if gets, creates, pages, sends := backend.counts(); gets+creates+pages+sends != 0 {
			t.Fatalf("backend reached: gets=%d creates=%d pages=%d sends=%d", gets, creates, pages, sends)
		}
		if fake.callCount() != 1 {
			t.Fatalf("tailscale calls = %d, want 1", fake.callCount())
		}
	})

	t.Run("offline peer rejected", func(t *testing.T) {
		backend := newFakeBackend()
		fake := newFakeTailscale()
		fake.setStatus(TailscaleStatus{
			Running: true,
			SelfIPs: []netip.Addr{netip.MustParseAddr(testSelfTailscaleIP)},
			Peers: []TailscalePeer{{
				IPs:    []netip.Addr{netip.MustParseAddr(testPeerTailscaleIP)},
				Online: false,
			}},
		})
		server := newTestServerWithTailscale(t, backend, fake, 0)
		rec := request(server, http.MethodGet, "/v1/groups", "", nil)
		assertError(t, rec, http.StatusForbidden)
		if gets, creates, pages, sends := backend.counts(); gets+creates+pages+sends != 0 {
			t.Fatalf("backend reached: gets=%d creates=%d pages=%d sends=%d", gets, creates, pages, sends)
		}
	})

	t.Run("tailscale not running rejected", func(t *testing.T) {
		backend := newFakeBackend()
		fake := newFakeTailscale()
		fake.setStatus(TailscaleStatus{
			Running: false,
			SelfIPs: []netip.Addr{netip.MustParseAddr(testSelfTailscaleIP)},
			Peers:   newFakeTailscale().status.Peers,
		})
		server := newTestServerWithTailscale(t, backend, fake, 0)
		rec := request(server, http.MethodGet, "/v1/groups", "", nil)
		assertError(t, rec, http.StatusForbidden)
		if gets, creates, pages, sends := backend.counts(); gets+creates+pages+sends != 0 {
			t.Fatalf("backend reached: gets=%d creates=%d pages=%d sends=%d", gets, creates, pages, sends)
		}
	})

	t.Run("status unavailable fails closed without leaking", func(t *testing.T) {
		backend := newFakeBackend()
		fake := newFakeTailscale()
		fake.setError(errors.New("tailscale status failed for secret-node-name 100.64.0.10"))
		server := newTestServerWithTailscale(t, backend, fake, 0)
		rec := request(server, http.MethodGet, "/v1/groups", "", nil)
		msg := assertError(t, rec, http.StatusServiceUnavailable)
		if msg != "tailscale unavailable" {
			t.Fatalf("message = %q", msg)
		}
		body := rec.Body.String()
		for _, secret := range []string{"secret-node-name", testPeerTailscaleIP, testToken} {
			if strings.Contains(body, secret) {
				t.Fatalf("error body leaked %q: %s", secret, body)
			}
		}
		if gets, creates, pages, sends := backend.counts(); gets+creates+pages+sends != 0 {
			t.Fatalf("backend reached: gets=%d creates=%d pages=%d sends=%d", gets, creates, pages, sends)
		}
	})

	t.Run("status timeout fails closed", func(t *testing.T) {
		backend := newFakeBackend()
		fake := newFakeTailscale()
		fake.setDelay(2 * time.Second)
		server := newTestServerWithTailscale(t, backend, fake, 40*time.Millisecond)
		start := time.Now()
		rec := request(server, http.MethodGet, "/v1/groups", "", nil)
		elapsed := time.Since(start)
		assertError(t, rec, http.StatusServiceUnavailable)
		if elapsed >= time.Second {
			t.Fatalf("tailscale timeout not enforced: %v", elapsed)
		}
		if gets, creates, pages, sends := backend.counts(); gets+creates+pages+sends != 0 {
			t.Fatalf("backend reached: gets=%d creates=%d pages=%d sends=%d", gets, creates, pages, sends)
		}
	})
}
