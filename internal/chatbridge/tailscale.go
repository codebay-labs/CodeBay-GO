package chatbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os/exec"
	"strings"
	"time"
)

const (
	// DefaultTailscaleTimeout bounds every local Tailscale state query.
	DefaultTailscaleTimeout = 3 * time.Second
	maxTailscaleStatusBytes = 8 << 20
)

var (
	// ErrTailscaleUnavailable reports that local Tailscale state could not be
	// read (CLI missing, daemon stopped, timeout, or malformed output).
	ErrTailscaleUnavailable = errors.New("tailscale state unavailable")
	// ErrNotTailscaleNode reports an address that is not an active local or
	// online peer Tailscale node.
	ErrNotTailscaleNode = errors.New("address is not a running tailnet node")
)

// TailscalePeer is the minimal peer data needed for authorization. Names,
// hostnames, and identities are intentionally not modeled or retained.
type TailscalePeer struct {
	IPs    []netip.Addr
	Online bool
}

// TailscaleStatus is the minimal snapshot parsed from local tailscale status.
type TailscaleStatus struct {
	Running bool
	SelfIPs []netip.Addr
	Peers   []TailscalePeer
}

// TailscaleClient provides a trusted snapshot of the local Tailscale node.
type TailscaleClient interface {
	Status(context.Context) (TailscaleStatus, error)
}

// CLITailscale reads `tailscale status --json` with bounded time and output.
type CLITailscale struct {
	Bin     string
	Timeout time.Duration
	run     func(context.Context, string) ([]byte, error)
}

// NewCLITailscale returns a client that uses the tailscale CLI on PATH.
func NewCLITailscale() *CLITailscale {
	return &CLITailscale{Bin: "tailscale", Timeout: DefaultTailscaleTimeout}
}

// Status implements TailscaleClient. Failures never include command output.
func (c *CLITailscale) Status(ctx context.Context) (TailscaleStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTailscaleTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	data, err := c.statusJSON(callCtx)
	if err != nil {
		return TailscaleStatus{}, fmt.Errorf("%w", ErrTailscaleUnavailable)
	}
	return parseTailscaleStatus(data)
}

func (c *CLITailscale) statusJSON(ctx context.Context) ([]byte, error) {
	if c.run != nil {
		return c.run(ctx, c.Bin)
	}
	bin := strings.TrimSpace(c.Bin)
	if bin == "" {
		bin = "tailscale"
	}
	cmd := exec.CommandContext(ctx, bin, "status", "--json")
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	out := &limitedBuffer{limit: maxTailscaleStatusBytes}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		return 0, errors.New("tailscale status output too large")
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) Bytes() []byte { return b.buf.Bytes() }

func parseTailscaleStatus(data []byte) (TailscaleStatus, error) {
	var wire struct {
		BackendState string `json:"BackendState"`
		Self         *struct {
			TailscaleIPs []string `json:"TailscaleIPs"`
		} `json:"Self"`
		Peer map[string]struct {
			TailscaleIPs []string `json:"TailscaleIPs"`
			Online       bool     `json:"Online"`
		} `json:"Peer"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return TailscaleStatus{}, fmt.Errorf("%w: malformed status", ErrTailscaleUnavailable)
	}
	if wire.BackendState != "Running" {
		return TailscaleStatus{}, fmt.Errorf("%w: tailscale is not running", ErrTailscaleUnavailable)
	}
	if wire.Self == nil {
		return TailscaleStatus{}, fmt.Errorf("%w: missing local node", ErrTailscaleUnavailable)
	}
	selfIPs, err := parseTailscaleIPv4s(wire.Self.TailscaleIPs)
	if err != nil || len(selfIPs) == 0 {
		return TailscaleStatus{}, fmt.Errorf("%w: missing local IPv4 address", ErrTailscaleUnavailable)
	}
	peers := make([]TailscalePeer, 0, len(wire.Peer))
	for _, p := range wire.Peer {
		ips, err := parseTailscaleIPv4s(p.TailscaleIPs)
		if err != nil {
			return TailscaleStatus{}, fmt.Errorf("%w: malformed peer address", ErrTailscaleUnavailable)
		}
		if len(ips) == 0 {
			continue
		}
		peers = append(peers, TailscalePeer{IPs: ips, Online: p.Online})
	}
	return TailscaleStatus{Running: true, SelfIPs: selfIPs, Peers: peers}, nil
}

func parseTailscaleIPv4s(raw []string) ([]netip.Addr, error) {
	out := make([]netip.Addr, 0, len(raw))
	for _, s := range raw {
		ip, err := netip.ParseAddr(s)
		if err != nil {
			return nil, err
		}
		if ip.Is4() {
			out = append(out, ip)
		}
	}
	return out, nil
}

// ValidateLocalTailscale requires Tailscale to be running and addr to be one
// of this local node's Tailscale IPv4 addresses.
func ValidateLocalTailscale(status TailscaleStatus, addr netip.Addr) error {
	if !status.Running || !IsTailscaleIPv4(addr) || !containsAddr(status.SelfIPs, addr) {
		return ErrNotTailscaleNode
	}
	return nil
}

// LocalTailscaleIPv4 returns the first local Tailscale IPv4 address from a
// running status snapshot.
func LocalTailscaleIPv4(status TailscaleStatus) (netip.Addr, error) {
	if !status.Running {
		return netip.Addr{}, ErrNotTailscaleNode
	}
	for _, addr := range status.SelfIPs {
		if IsTailscaleIPv4(addr) {
			return addr, nil
		}
	}
	return netip.Addr{}, ErrNotTailscaleNode
}

func containsAddr(addrs []netip.Addr, want netip.Addr) bool {
	for _, addr := range addrs {
		if addr == want {
			return true
		}
	}
	return false
}

func tailscaleAllowsPeer(status TailscaleStatus, addr netip.Addr) bool {
	if !status.Running || !IsTailscaleIPv4(addr) {
		return false
	}
	if containsAddr(status.SelfIPs, addr) {
		return true
	}
	for _, peer := range status.Peers {
		if peer.Online && containsAddr(peer.IPs, addr) {
			return true
		}
	}
	return false
}
