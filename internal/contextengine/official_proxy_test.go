package contextengine

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOfficialProxyPinsPublicIPAndOriginalTLSName(t *testing.T) {
	ca, err := newCertAuthority(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := ca.leafFor("chatgpt.com")
	if err != nil {
		t.Fatal(err)
	}
	rootPath, _ := ca.paths()
	pem, err := os.ReadFile(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		t.Fatal("fixture CA invalid")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	const pinned = "1.1.1.1:443"
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("fixture:secret"))
	type result struct {
		connect, targetAuth, sni, innerHost, innerProxyAuth string
		err                                                 error
	}
	done := make(chan result, 1)
	go func() {
		var out result
		defer func() { done <- out }()
		conn, err := ln.Accept()
		if err != nil {
			out.err = err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		req, err := http.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			out.err = err
			return
		}
		out.connect = req.Host
		out.targetAuth = req.Header.Get("Proxy-Authorization")
		if req.Method != http.MethodConnect {
			out.err = io.ErrUnexpectedEOF
			return
		}
		_, err = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		if err != nil {
			out.err = err
			return
		}
		tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{*leaf}, MinVersion: tls.VersionTLS12, GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) { out.sni = hello.ServerName; return nil, nil }})
		defer tlsConn.Close()
		if err = tlsConn.Handshake(); err != nil {
			out.err = err
			return
		}
		inner, err := http.ReadRequest(bufio.NewReader(tlsConn))
		if err != nil {
			out.err = err
			return
		}
		out.innerHost = inner.Host
		out.innerProxyAuth = inner.Header.Get("Proxy-Authorization")
		_, out.err = io.WriteString(tlsConn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
	}()
	lookup := func(_ context.Context, network, host string) ([]netip.Addr, error) {
		if host != "chatgpt.com" {
			t.Fatalf("unexpected DNS target %s", host)
		}
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}
	dialer := &net.Dialer{}
	client := newContextHTTPClient(func(ctx context.Context, n, a string) (net.Conn, error) {
		return dialPublicThroughLoopbackProxy(ctx, n, a, ln.Addr().String(), auth, lookup, dialer.DialContext)
	})
	client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	resp, err := client.Get("https://chatgpt.com/fixture")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || string(body) != "ok" {
		t.Fatal("fixture reply missing")
	}
	out := <-done
	if out.err != nil || out.connect != pinned || out.targetAuth != auth || out.sni != "chatgpt.com" || out.innerHost != "chatgpt.com" || out.innerProxyAuth != "" {
		t.Fatalf("CONNECT pin, TLS name or credential boundary failed (err=%v)", out.err)
	}
}

func TestOfficialProxyRejectsUntrustedTargetsAndMixedDNS(t *testing.T) {
	for _, raw := range []string{"http://192.168.1.1:8080", "http://example.test:8080", "https://127.0.0.1:8080", "http://127.0.0.1:8080/path", "http://127.0.0.1:8080?secret=fixture", "http://127.0.0.1:0"} {
		u, _ := url.Parse(raw)
		if _, _, err := loopbackHTTPProxy(u); err == nil {
			t.Fatalf("untrusted proxy accepted: %s", raw)
		}
	}
	if u, _ := url.Parse("http://localhost:7890"); u != nil {
		a, _, err := loopbackHTTPProxy(u)
		if err != nil || a != "127.0.0.1:7890" {
			t.Fatal("localhost not pinned")
		}
	}
	var dials atomic.Int32
	dial := func(context.Context, string, string) (net.Conn, error) { dials.Add(1); return nil, io.ErrUnexpectedEOF }
	mixed := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("192.168.1.1")}, nil
	}
	for _, tc := range []struct{ address, proxy string }{{"chatgpt.com:443", "127.0.0.1:7890"}, {"chatgpt.com:8443", "127.0.0.1:7890"}, {"malicious.example:443", "127.0.0.1:7890"}, {"chatgpt.com:443", "192.168.1.1:7890"}} {
		if _, err := dialPublicThroughLoopbackProxy(context.Background(), "tcp", tc.address, tc.proxy, "", mixed, dial); err == nil {
			t.Fatal("unsafe target accepted")
		}
	}
	if dials.Load() != 0 {
		t.Fatal("unsafe request reached proxy")
	}
}

func TestOfficialProxySelfCycleAndNoProxy(t *testing.T) {
	e := newTestEngine(t, "", 0)
	ln, err := e.ensureHTTP()
	if err != nil {
		t.Fatal(err)
	}
	e.officialProxy = func(*url.URL) (*url.URL, error) { return url.Parse("http://" + ln.Addr().String()) }
	if _, err := e.dialCodexOfficial(context.Background(), "tcp", "chatgpt.com:443"); err == nil || !strings.Contains(err.Error(), "this engine") {
		t.Fatal("self proxy cycle not rejected")
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:12345")
	t.Setenv("https_proxy", "")
	t.Setenv("NO_PROXY", "chatgpt.com")
	t.Setenv("no_proxy", "")
	e.officialProxy = officialProxyFromEnvironment()
	var calls atomic.Int32
	e.publicDial = func(_ context.Context, _, address string) (net.Conn, error) {
		if address != "chatgpt.com:443" {
			t.Fatal("unexpected bypass")
		}
		calls.Add(1)
		return nil, io.EOF
	}
	if _, err := e.dialCodexOfficial(context.Background(), "tcp", "chatgpt.com:443"); err != io.EOF || calls.Load() != 1 {
		t.Fatal("NO_PROXY did not preserve existing direct path")
	}
}

func TestOfficialCONNECTHeaderBoundAndTunnelBytes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		wire   string
		wantOK bool
	}{
		{"bounded-headers-buffered-tunnel", "HTTP/1.1 200 Connection Established\r\nX-Fixture: y\r\n\r\nTUNNEL", true},
		{"oversized-single-header", "HTTP/1.1 200 Connection Established\r\nX-Fixture: " + strings.Repeat("a", maxOfficialCONNECTHeader) + "\r\n\r\n", false},
		{"oversized-many-headers", "HTTP/1.1 200 Connection Established\r\n" + strings.Repeat("X-Fixture: "+strings.Repeat("a", 128)+"\r\n", 600) + "\r\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
				if _, err := http.ReadRequest(bufio.NewReader(conn)); err != nil {
					return
				}
				_, _ = io.WriteString(conn, tc.wire)
			}()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second*3)
			defer cancel()
			lookup := func(context.Context, string, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
			}
			dialer := &net.Dialer{}
			conn, err := dialPublicThroughLoopbackProxy(ctx, "tcp", "chatgpt.com:443", ln.Addr().String(), "", lookup, dialer.DialContext)
			if tc.wantOK {
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				b := make([]byte, 6)
				if _, err := io.ReadFull(conn, b); err != nil || string(b) != "TUNNEL" {
					t.Fatalf("buffered tunnel bytes lost: %v", err)
				}
			} else if err == nil {
				conn.Close()
				t.Fatal("oversized CONNECT headers accepted")
			}
			<-done
		})
	}
}

func TestOfficialProxyAllProxyFallbackStillHonorsNoProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:12345")
	t.Setenv("all_proxy", "")
	t.Setenv("NO_PROXY", "chatgpt.com")
	t.Setenv("no_proxy", "")
	f := officialProxyFromEnvironment()
	u, err := f(&url.URL{Scheme: "https", Host: "api.openai.com:443"})
	if err != nil || u == nil || u.Host != "127.0.0.1:12345" {
		t.Fatal("ALL_PROXY fallback lost")
	}
	u, err = f(&url.URL{Scheme: "https", Host: "chatgpt.com:443"})
	if err != nil || u != nil {
		t.Fatal("ALL_PROXY did not honor no_proxy")
	}
}
