package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/paths"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "chatbridge:", err)
		os.Exit(1)
	}
}

func defaultTokenFile() string {
	return filepath.Join(paths.DataDir(), "chatbridge.token")
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printUsage(stderr)
		return errors.New("missing command")
	}
	switch args[0] {
	case "serve":
		return runServe(args[1:], stderr, nil)
	case "token":
		return runToken(args[1:], stdout, stderr)
	case "-h", "--help", "help":
		printUsage(stdout)
		return nil
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  chatbridge token generate [--token-file PATH] [--force]")
	fmt.Fprintln(w, "  chatbridge token show [--token-file PATH]")
	fmt.Fprintln(w, "  chatbridge serve --listen TAILSCALE_IP:PORT [--socket PATH] [--token-file PATH] [--tailscale-bin PATH] [--upstream-timeout DURATION]")
}

func runToken(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printUsage(stderr)
		return errors.New("missing token subcommand")
	}
	switch args[0] {
	case "generate":
		fs := flag.NewFlagSet("token generate", flag.ContinueOnError)
		fs.SetOutput(stderr)
		tokenFile := fs.String("token-file", defaultTokenFile(), "token file path")
		force := fs.Bool("force", false, "replace an existing token file")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("token generate takes no positional arguments")
		}
		if err := chatbridge.WriteTokenFile(*tokenFile, *force); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "wrote %s (mode 0600)\n", *tokenFile)
		fmt.Fprintln(stdout, "read it with: chatbridge token show --token-file <PATH>")
		return nil
	case "show":
		fs := flag.NewFlagSet("token show", flag.ContinueOnError)
		fs.SetOutput(stderr)
		tokenFile := fs.String("token-file", defaultTokenFile(), "token file path")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("token show takes no positional arguments")
		}
		token, err := chatbridge.LoadTokenFile(*tokenFile)
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, token)
		return nil
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown token subcommand %q", args[0])
	}
}

func runServe(args []string, stderr io.Writer, ts chatbridge.TailscaleClient) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", "", "local Tailscale IPv4 address and port (required, 100.64.0.0/10)")
	socket := fs.String("socket", "", "desktop daemon IPC unix socket (default: daemon socket)")
	tokenFile := fs.String("token-file", defaultTokenFile(), "bearer token file path")
	tailscaleBin := fs.String("tailscale-bin", "tailscale", "local tailscale CLI path")
	upstreamTimeout := fs.Duration("upstream-timeout", chatbridge.DefaultUpstreamTimeout, "per-call desktop IPC timeout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("serve takes no positional arguments")
	}
	addr, err := chatbridge.ValidateListenAddr(*listen)
	if err != nil {
		return err
	}
	if *upstreamTimeout <= 0 {
		return errors.New("upstream-timeout must be positive")
	}
	if ts == nil && strings.TrimSpace(*tailscaleBin) == "" {
		return errors.New("tailscale-bin must not be empty")
	}
	token, err := chatbridge.LoadTokenFile(*tokenFile)
	if err != nil {
		return err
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
		return fmt.Errorf("verify local Tailscale node: %w", chatbridge.ErrTailscaleUnavailable)
	}
	if err := chatbridge.ValidateLocalTailscale(status, addr.Addr()); err != nil {
		return fmt.Errorf("listen address %s: %w", addr.Addr(), err)
	}
	socketPath := *socket
	if socketPath == "" {
		socketPath = paths.DaemonSocket()
	}
	backend := chatbridge.NewIPCBackend(socketPath, *upstreamTimeout)
	handler, err := chatbridge.NewServer(chatbridge.Config{
		Backend:          backend,
		Tailscale:        ts,
		Token:            token,
		UpstreamTimeout:  *upstreamTimeout,
		TailscaleTimeout: chatbridge.DefaultTailscaleTimeout,
	})
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp4", addr.String())
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr.String(), err)
	}
	defer ln.Close()

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      *upstreamTimeout + 10*time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	fmt.Fprintf(stderr, "chatbridge: listening on %s (upstream socket: %s)\n", addr.String(), socketPath)

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			_ = srv.Close()
			return fmt.Errorf("shutdown: %w", err)
		}
		return nil
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
