package contextengine

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"
)

// A route token authorizes an explicit destination, not arbitrary access to
// host-local services. Public upstream names must resolve to public IPs;
// dial the checked IP directly to prevent a second unchecked DNS lookup.
var nonPublicSpecial = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("64:ff9b::/96"),
}

func isPublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	for _, p := range nonPublicSpecial {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

type lookupPublicIPs func(context.Context, string, string) ([]netip.Addr, error)
type dialIPContext func(context.Context, string, string) (net.Conn, error)

func dialCheckedPublic(ctx context.Context, network, address string, lookup lookupPublicIPs, dial dialIPContext) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		ips, err = lookup(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
	}
	if len(ips) == 0 {
		return nil, errors.New("context-engine: no public upstream address")
	}
	for _, ip := range ips {
		if !isPublicIP(ip) {
			return nil, errors.New("context-engine: public upstream resolved to non-public address")
		}
	}
	var last error
	for _, ip := range ips {
		conn, err := dial(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, last
}

func dialPublicContext(ctx context.Context, network, address string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return dialCheckedPublic(ctx, network, address, net.DefaultResolver.LookupNetIP, dialer.DialContext)
}

// Explicit trusted local-IP bindings retain existing local provider support.
// A hostname supplied to the Codex/OMP CONNECT proxy is never allowed to
// resolve to an internal IP simply because it appeared in a config file.
func (rt *Route) mitmPublicOnly(hostport string) bool {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !(ip.IsPrivate() || ip.IsLoopback()) {
		return true
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, b := range rt.bindingList {
		h, p, err := splitHostPort(b.auth, b.scheme)
		if err == nil && h == strings.ToLower(host) && p == port {
			return false
		}
	}
	return true
}

// OAuth control endpoint is a deliberately narrow exception: the client
// already knows this authority, and no context processing or credential
// inspection is needed. Unknown CONNECT hosts remain forbidden.
func (rt *Route) blindControlTarget(hostport string) bool {
	return strings.EqualFold(rt.agent, "codex") && strings.EqualFold(hostport, "auth.openai.com:443")
}

func (e *Engine) blindControlTunnel(routeCtx context.Context, client net.Conn, buffered *bufio.Reader, address string) {
	ctx, cancel := context.WithTimeout(routeCtx, 20*time.Second)
	defer cancel()
	upstream, err := e.dialCodexOfficial(ctx, "tcp", address)
	if err != nil {
		logContextProxyFailure("control-connect", 502, err)
		_, _ = io.WriteString(client, "HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
		return
	}
	defer upstream.Close()
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	_ = client.SetDeadline(time.Time{})
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(upstream, buffered)
		// Closing both sides on any termination bounds the route lifetime.
		_ = upstream.Close()
		_ = client.Close()
		close(done)
	}()
	_, _ = io.Copy(client, upstream)
	_ = client.Close()
	_ = upstream.Close()
	<-done
}
