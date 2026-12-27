package mobilechat

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// Token length bounds. The bridge is expected to hand out bearer tokens with
// at least 256 bits of entropy (32 random bytes, 43 base64url characters);
// the client accepts any opaque printable token of sufficient length.
const (
	MinTokenBytes = 32
	MaxTokenBytes = 512
)

// Endpoint is a bridge address restricted to the Tailscale IPv4 range
// 100.64.0.0/10. The scheme is always http inside the encrypted Tailscale
// tunnel; the address is never a hostname and never carries a path.
type Endpoint struct {
	ip   net.IP
	port int
	addr string // canonical ip:port, also used as the URL host
}

// IsTailscaleIPv4 reports whether ip is a unicast Tailscale/CGNAT address
// inside 100.64.0.0/10.
func IsTailscaleIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	return v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127
}

// ParseEndpoint parses an "ip:port" address and rejects everything outside
// the Tailscale IPv4 range, IPv6, hostnames, schemes, paths and userinfo.
func ParseEndpoint(raw string) (Endpoint, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Endpoint{}, errors.New("mobilechat: endpoint is empty")
	}
	if strings.Contains(s, "://") {
		return Endpoint{}, errors.New("mobilechat: endpoint must be ip:port without a scheme")
	}
	if strings.ContainsAny(s, "/?#@% \t\r\n") {
		return Endpoint{}, errors.New("mobilechat: endpoint must be ip:port only")
	}
	host, portText, err := net.SplitHostPort(s)
	if err != nil {
		return Endpoint{}, errors.New("mobilechat: endpoint must be ip:port")
	}
	// Only dotted IPv4 literals are accepted; IPv6 and IPv4-mapped IPv6
	// (::ffff:100.64.0.1) would otherwise slip past net.ParseIP.
	if strings.Contains(host, ":") || !strings.Contains(host, ".") {
		return Endpoint{}, errors.New("mobilechat: endpoint must be an IPv4 Tailscale address")
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil || !IsTailscaleIPv4(ip) {
		return Endpoint{}, errors.New("mobilechat: endpoint must be a Tailscale IPv4 address in 100.64.0.0/10")
	}
	if portText == "" {
		return Endpoint{}, errors.New("mobilechat: endpoint port is missing")
	}
	if strings.HasPrefix(portText, "+") || strings.HasPrefix(portText, "-") {
		return Endpoint{}, errors.New("mobilechat: endpoint port is invalid")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return Endpoint{}, errors.New("mobilechat: endpoint port must be 1-65535")
	}
	v4 := ip.To4()
	canonical := net.JoinHostPort(v4.String(), strconv.Itoa(port))
	return Endpoint{ip: v4, port: port, addr: canonical}, nil
}

// Validate checks that the endpoint was created through ParseEndpoint.
func (e Endpoint) Validate() error {
	if e.ip == nil || e.port < 1 || e.port > 65535 || e.addr == "" {
		return errors.New("mobilechat: endpoint is not initialized")
	}
	if !IsTailscaleIPv4(e.ip) {
		return errors.New("mobilechat: endpoint is outside the Tailscale IPv4 range")
	}
	return nil
}

// String returns the canonical "ip:port" form.
func (e Endpoint) String() string { return e.addr }

// Host returns the canonical ip:port used as the HTTP host.
func (e Endpoint) Host() string { return e.addr }

// ValidateToken checks a bearer token. Tokens stay in memory only and must
// never be logged, placed in URLs or echoed into error text.
func ValidateToken(token string) error {
	if len(token) < MinTokenBytes {
		return fmt.Errorf("mobilechat: token must be at least %d bytes", MinTokenBytes)
	}
	if len(token) > MaxTokenBytes {
		return fmt.Errorf("mobilechat: token must be at most %d bytes", MaxTokenBytes)
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if c < 0x21 || c > 0x7e {
			return errors.New("mobilechat: token must be printable ASCII without spaces")
		}
	}
	return nil
}

// GenerateToken creates a high-entropy bearer token (32 random bytes,
// base64url without padding). It exists for local tooling and tests; the
// phone keeps tokens in memory and never persists them.
func GenerateToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("mobilechat: generate token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
