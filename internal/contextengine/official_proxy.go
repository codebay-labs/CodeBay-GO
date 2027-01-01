package contextengine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/http/httpproxy"
)

// officialProxyFromEnvironment snapshots the executor's own network policy
// before ACP launch rewrites the agent's HTTP_PROXY. A route cannot supply or
// choose this upstream proxy using its token, request headers or session env.
func officialProxyFromEnvironment() func(*url.URL) (*url.URL, error) {
	config := httpproxy.FromEnvironment()
	if config.HTTPSProxy == "" {
		// Reqwest also honors ALL_PROXY when HTTPS_PROXY is absent.
		// The selected URL still undergoes strict loopback HTTP validation.
		for _, key := range []string{"ALL_PROXY", "all_proxy"} {
			if value := os.Getenv(key); value != "" {
				config.HTTPSProxy = value
				break
			}
		}
	}
	return config.ProxyFunc()
}

func codexOfficialAuthority(address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return false
	}
	switch strings.ToLower(host) {
	case "chatgpt.com", "api.openai.com", "auth.openai.com":
		return true
	default:
		return false
	}
}

// loopbackHTTPProxy returns a pinned local authority; no DNS lookup of a
// configurable proxy hostname is performed. Credentials, if explicitly in
// the user's URI, are used only on the local CONNECT handshake.
func loopbackHTTPProxy(u *url.URL) (address, auth string, err error) {
	fail := errors.New("context-engine: configured official upstream proxy is not a trusted loopback HTTP proxy")
	if u == nil || u.Scheme != "http" || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") {
		return "", "", fail
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	ip, e := netip.ParseAddr(host)
	if e != nil || !ip.IsLoopback() || ip.Zone() != "" {
		return "", "", fail
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	n, e := strconv.Atoi(port)
	if e != nil || n < 1 || n > 65535 {
		return "", "", fail
	}
	address = net.JoinHostPort(ip.Unmap().String(), strconv.Itoa(n))
	if u.User != nil {
		password, _ := u.User.Password()
		auth = "Basic " + base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+password))
	}
	return address, auth, nil
}

func (e *Engine) officialProxySelf(address string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	// Listeners are loopback only. Compare loopback port irrespective of the
	// spelling of the loopback address, so IPv4/IPv6 aliases cannot recurse.
	_, p, err := net.SplitHostPort(address)
	if err != nil {
		return true
	}
	for _, ln := range []net.Listener{e.mitmLn, e.httpLn} {
		if ln != nil {
			_, q, err := net.SplitHostPort(ln.Addr().String())
			if err == nil && p == q {
				return true
			}
		}
	}
	return false
}

func (e *Engine) dialCodexOfficial(ctx context.Context, network, address string) (net.Conn, error) {
	if !codexOfficialAuthority(address) || e.officialProxy == nil {
		return e.publicDial(ctx, network, address)
	}
	proxy, err := e.officialProxy(&url.URL{Scheme: "https", Host: address})
	if err != nil {
		return nil, errors.New("context-engine: invalid configured official upstream proxy")
	}
	if proxy == nil {
		return e.publicDial(ctx, network, address)
	}
	upstream, auth, err := loopbackHTTPProxy(proxy)
	if err != nil {
		return nil, err
	}
	if e.officialProxySelf(upstream) {
		return nil, errors.New("context-engine: configured official upstream proxy points to this engine")
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	return dialPublicThroughLoopbackProxy(ctx, network, address, upstream, auth, net.DefaultResolver.LookupNetIP, dialer.DialContext)
}

// Resolve the official hostname locally, reject every non-public address,
// then tunnel to a checked IP rather than asking the proxy to resolve the
// hostname again. The upper TLS transport still verifies the official
// hostname, preserving both the DNS pin and normal certificate validation.
func dialPublicThroughLoopbackProxy(ctx context.Context, network, address, proxy, auth string, lookup lookupPublicIPs, dial dialIPContext) (net.Conn, error) {
	if !codexOfficialAuthority(address) {
		return nil, errors.New("context-engine: non-official upstream proxy target")
	}
	proxyHost, proxyPort, splitErr := net.SplitHostPort(proxy)
	proxyIP, ipErr := netip.ParseAddr(proxyHost)
	port, portErr := strconv.Atoi(proxyPort)
	if splitErr != nil || ipErr != nil || !proxyIP.IsLoopback() || proxyIP.Zone() != "" || portErr != nil || port < 1 || port > 65535 || strings.ContainsAny(auth, "\r\n") {
		return nil, errors.New("context-engine: untrusted official upstream proxy")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return dialCheckedPublic(ctx, network, address, lookup, func(ctx context.Context, network, pinned string) (net.Conn, error) {
		conn, err := dial(ctx, network, proxy)
		if err != nil {
			return nil, err
		}
		success := false
		defer func() {
			if !success {
				_ = conn.Close()
			}
		}()
		stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
		defer stop()
		if deadline, ok := ctx.Deadline(); ok {
			_ = conn.SetDeadline(deadline)
		}
		req := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n", pinned, pinned)
		if auth != "" {
			req += "Proxy-Authorization: " + auth + "\r\n"
		}
		req += "\r\n"
		if _, err = io.WriteString(conn, req); err != nil {
			return nil, err
		}
		reader := bufio.NewReader(conn)
		res, err := readOfficialCONNECTResponse(reader)
		if err != nil {
			return nil, errors.New("context-engine: invalid local upstream CONNECT response")
		}
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("context-engine: local upstream CONNECT rejected (%d)", res.StatusCode)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !stop() {
			return nil, context.Canceled
		}
		_ = conn.SetDeadline(time.Time{})
		success = true
		return &proxyBufferedConn{Conn: conn, reader: reader}, nil
	})
}

// Read only the bounded CONNECT response headers. Keep the original buffered
// reader alive so any bytes received after the blank line belong to the
// tunnel, not the header limit or the temporary HTTP parser.
const maxOfficialCONNECTHeader = 64 << 10

func readOfficialCONNECTResponse(reader *bufio.Reader) (*http.Response, error) {
	var header bytes.Buffer
	linePrefix := false
	for {
		chunk, err := reader.ReadSlice('\n')
		if header.Len()+len(chunk) > maxOfficialCONNECTHeader {
			return nil, errors.New("context-engine: local upstream CONNECT header too large")
		}
		header.Write(chunk)
		if err == bufio.ErrBufferFull {
			linePrefix = true
			continue
		}
		if err != nil {
			return nil, err
		}
		blank := !linePrefix && (bytes.Equal(chunk, []byte("\r\n")) || bytes.Equal(chunk, []byte("\n")))
		linePrefix = false
		if blank {
			break
		}
	}
	return http.ReadResponse(bufio.NewReader(bytes.NewReader(header.Bytes())), &http.Request{Method: http.MethodConnect})
}

type proxyBufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *proxyBufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
