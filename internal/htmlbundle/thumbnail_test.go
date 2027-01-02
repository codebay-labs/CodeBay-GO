package htmlbundle

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStaticThumbnailPreviewDisablesScripts(t *testing.T) {
	raw := []byte(`<!doctype html><h1>Exact visual</h1><script>alert("never")</script>`)
	p, err := StartThumbnailPreview(raw, "text/html")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	client := &http.Client{Timeout: time.Second}
	resp, err := client.Get(p.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || !strings.Contains(string(body), `sandbox=""`) || strings.Contains(string(body), "allow-scripts") {
		t.Fatalf("unsafe static wrapper: %s", body)
	}
	resp, err = client.Get(p.URL + "asset/index.html")
	if err != nil {
		t.Fatal(err)
	}
	body, err = io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || !bytes.Equal(raw, body) {
		t.Fatal("static preview changed the saved artifact")
	}
	policy := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{"sandbox;", "script-src 'none'", "connect-src 'none'", "default-src 'none'", "frame-src 'none'"} {
		if !strings.Contains(policy, want) {
			t.Fatalf("missing %s in %s", want, policy)
		}
	}
	p.Close()
	if resp, err := client.Get(p.URL); err == nil {
		resp.Body.Close()
		t.Fatal("closed thumbnail remains available")
	}
}

func TestRenderedThumbnailPreviewDoesNotForwardProxy(t *testing.T) {
	raw := []byte(`<!doctype html><div id="app"></div><script>document.querySelector("#app").textContent="local SPA"</script>`)
	p, err := StartRenderedThumbnailPreview(raw, "text/html")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	proxy, err := url.Parse(p.ProxyURL)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	resp, err := client.Get(p.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || !strings.Contains(string(body), `sandbox="allow-scripts"`) ||
		strings.Contains(string(body), "allow-same-origin") || !strings.Contains(string(body), "pointer-events:none") {
		t.Fatalf("unexpected rendered wrapper: %s", body)
	}
	resp, err = client.Get(p.URL + "asset/index.html")
	if err != nil {
		t.Fatal(err)
	}
	body, err = io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || !bytes.Equal(raw, body) {
		t.Fatal("changed local artifact")
	}
	policy := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{"sandbox allow-scripts", "script-src 'self' 'unsafe-inline'", "default-src 'none'", "connect-src 'none'", "worker-src 'none'", "frame-src 'none'", "form-action 'none'"} {
		if !strings.Contains(policy, want) {
			t.Fatalf("missing policy %s", want)
		}
	}
	if strings.Contains(policy, "unsafe-eval") || strings.Contains(policy, "allow-same-origin") || resp.Header.Get("X-DNS-Prefetch-Control") != "off" {
		t.Fatal("unexpected broad capability")
	}
	var hits atomic.Int64
	outside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer outside.Close()
	// The capability is not a general forward proxy, even when the browser
	// supplies absolute URI requests or asks to connect to another localhost.
	resp, err = client.Get(outside.URL)
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Fatal("proxy unexpectedly allowed another server")
		}
	}
	if hits.Load() != 0 {
		t.Fatal("external test endpoint was reached")
	}
	req, err := http.NewRequest("CONNECT", outside.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err = client.Do(req)
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Fatal("proxy accepted CONNECT")
		}
	}
	if hits.Load() != 0 {
		t.Fatal("CONNECT reached outside")
	}
	p.Close()
	if resp, err := client.Get(p.URL); err == nil {
		resp.Body.Close()
		t.Fatal("closed proxy still available")
	}
}
