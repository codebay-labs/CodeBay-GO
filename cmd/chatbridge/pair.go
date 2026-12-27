package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/paths"
)

const defaultPairPort = 8787

type pairRuntime struct {
	addr            netip.AddrPort
	socketPath      string
	upstreamTimeout time.Duration
	pairing         *chatbridge.Pairing
	handler         *chatbridge.Server
}

type pairWindow struct {
	pairing *chatbridge.Pairing
}

func (w *pairWindow) Snapshot() chatbridge.PairingSnapshot {
	return w.pairing.Snapshot()
}

func (w *pairWindow) Refresh() error {
	_, err := w.pairing.Refresh()
	return err
}

type pairDeps struct {
	listen     func(network, address string) (net.Listener, error)
	showWindow func(*pairWindow) error
}

func defaultPairDeps() pairDeps {
	return pairDeps{
		listen:     net.Listen,
		showWindow: runMyGoPairWindow,
	}
}

func newHTTPServer(handler http.Handler, upstreamTimeout time.Duration) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      upstreamTimeout + 10*time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}

func preparePair(args []string, stderr io.Writer, ts chatbridge.TailscaleClient) (*pairRuntime, error) {
	fs := flag.NewFlagSet("pair", flag.ContinueOnError)
	fs.SetOutput(stderr)
	port := fs.Int("port", defaultPairPort, "local Tailscale port (default 8787)")
	listen := fs.String("listen", "", "optional explicit local Tailscale IPv4:port")
	socket := fs.String("socket", "", "desktop daemon IPC unix socket (default: daemon socket)")
	tailscaleBin := fs.String("tailscale-bin", "tailscale", "local tailscale CLI path")
	upstreamTimeout := fs.Duration("upstream-timeout", chatbridge.DefaultUpstreamTimeout, "per-call desktop IPC timeout")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() != 0 {
		return nil, errors.New("pair takes no positional arguments")
	}
	if *port < 1 || *port > 65535 {
		return nil, errors.New("port must be between 1 and 65535")
	}
	if *upstreamTimeout <= 0 {
		return nil, errors.New("upstream-timeout must be positive")
	}
	if strings.TrimSpace(*tailscaleBin) == "" {
		return nil, errors.New("tailscale-bin must not be empty")
	}
	if ts == nil {
		cli := chatbridge.NewCLITailscale()
		cli.Bin = strings.TrimSpace(*tailscaleBin)
		ts = cli
	}
	verifyCtx, cancelVerify := context.WithTimeout(context.Background(), chatbridge.DefaultTailscaleTimeout)
	status, err := ts.Status(verifyCtx)
	cancelVerify()
	if err != nil {
		return nil, fmt.Errorf("verify local Tailscale node: %w", chatbridge.ErrTailscaleUnavailable)
	}

	var addr netip.AddrPort
	if strings.TrimSpace(*listen) != "" {
		addr, err = chatbridge.ValidateListenAddr(*listen)
		if err != nil {
			return nil, err
		}
		if err := chatbridge.ValidateLocalTailscale(status, addr.Addr()); err != nil {
			return nil, fmt.Errorf("listen address %s: %w", addr.Addr(), err)
		}
	} else {
		ip, err := chatbridge.LocalTailscaleIPv4(status)
		if err != nil {
			return nil, fmt.Errorf("discover local Tailscale IPv4: %w", err)
		}
		addr = netip.AddrPortFrom(ip, uint16(*port))
	}

	pairing, err := chatbridge.NewPairing(chatbridge.PairingConfig{Endpoint: addr.String()})
	if err != nil {
		return nil, err
	}
	if _, err := pairing.Refresh(); err != nil {
		return nil, errors.New("prepare pairing code")
	}
	socketPath := *socket
	if socketPath == "" {
		socketPath = paths.DaemonSocket()
	}
	backend := chatbridge.NewIPCBackend(socketPath, *upstreamTimeout)
	handler, err := chatbridge.NewServer(chatbridge.Config{
		Backend:          backend,
		Tailscale:        ts,
		Pairing:          pairing,
		UpstreamTimeout:  *upstreamTimeout,
		TailscaleTimeout: chatbridge.DefaultTailscaleTimeout,
	})
	if err != nil {
		pairing.Revoke()
		return nil, err
	}
	return &pairRuntime{
		addr:            addr,
		socketPath:      socketPath,
		upstreamTimeout: *upstreamTimeout,
		pairing:         pairing,
		handler:         handler,
	}, nil
}

func runPair(args []string, stderr io.Writer, ts chatbridge.TailscaleClient) error {
	return runPairWith(args, stderr, ts, defaultPairDeps())
}

func runPairWith(args []string, stderr io.Writer, ts chatbridge.TailscaleClient, deps pairDeps) error {
	if deps.listen == nil || deps.showWindow == nil {
		return errors.New("pair dependencies are not configured")
	}
	rt, err := preparePair(args, stderr, ts)
	if err != nil {
		return err
	}
	ln, err := deps.listen("tcp4", rt.addr.String())
	if err != nil {
		rt.pairing.Revoke()
		return fmt.Errorf("listen on %s: %w", rt.addr.String(), err)
	}
	defer func() {
		rt.pairing.Revoke()
		_ = ln.Close()
	}()

	srv := newHTTPServer(rt.handler, rt.upstreamTimeout)
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	fmt.Fprintf(stderr, "chatbridge: pairing service listening on %s (upstream socket: %s)\n", rt.addr.String(), rt.socketPath)

	window := &pairWindow{pairing: rt.pairing}
	uiErr := deps.showWindow(window)
	rt.pairing.Revoke()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
	}
	if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) && uiErr == nil {
		return err
	}
	return uiErr
}
