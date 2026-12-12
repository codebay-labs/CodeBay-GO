package updateproxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func textResponse(req *http.Request, status int, contentType, body string) *http.Response {
	h := make(http.Header)
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func TestNormalizeProxyURL(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"", "", false},
		{"   ", "", false},
		{"https://ghfast.top", "https://ghfast.top/", false},
		{"https://ghfast.top/", "https://ghfast.top/", false},
		{"https://proxy.example.com/gh///", "https://proxy.example.com/gh/", false},
		{"HTTPS://GH-PROXY.ORG/prefix", "https://GH-PROXY.ORG/prefix/", false},
		{"http://ghfast.top/", "", true},
		{"https://", "", true},
		{"https://ghfast.top/?a=1", "", true},
		{"https://ghfast.top/#frag", "", true},
		{"not a url", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeProxyURL(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("NormalizeProxyURL(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeProxyURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCandidates(t *testing.T) {
	auto, err := Candidates(Config{Source: SourceAuto})
	if err != nil {
		t.Fatalf("auto: %v", err)
	}
	if len(auto) != len(BuiltinMirrors)+1 || auto[len(auto)-1] != "" {
		t.Fatalf("auto candidates = %q, want %d mirrors + direct", auto, len(BuiltinMirrors))
	}

	direct, err := Candidates(Config{Source: SourceDirect})
	if err != nil {
		t.Fatalf("direct: %v", err)
	}
	if len(direct) != 1 || direct[0] != "" {
		t.Fatalf("direct candidates = %q, want [\"\"]", direct)
	}

	single, err := Candidates(Config{Source: "gh-proxy"})
	if err != nil {
		t.Fatalf("gh-proxy: %v", err)
	}
	if len(single) != 1 || single[0] != "https://gh-proxy.org/" {
		t.Fatalf("gh-proxy candidates = %q", single)
	}

	custom, err := Candidates(Config{Source: SourceCustom, CustomProxy: "https://my.proxy.test/gh"})
	if err != nil {
		t.Fatalf("custom: %v", err)
	}
	if len(custom) != 1 || custom[0] != "https://my.proxy.test/gh/" {
		t.Fatalf("custom candidates = %q", custom)
	}

	if _, err := Candidates(Config{Source: SourceCustom, CustomProxy: "http://insecure.test"}); err == nil {
		t.Fatal("expected error for non-HTTPS custom proxy")
	}

	// Unknown source IDs degrade safely to auto rotation.
	unknown, err := Candidates(Config{Source: "removed-mirror"})
	if err != nil {
		t.Fatalf("unknown: %v", err)
	}
	if len(unknown) != len(auto) {
		t.Fatalf("unknown candidates = %q, want auto fallback", unknown)
	}
}

func TestNewClientDirectReturnsNil(t *testing.T) {
	client, err := NewClient(Config{Source: SourceDirect})
	if err != nil || client != nil {
		t.Fatalf("direct NewClient = (%v, %v), want (nil, nil)", client, err)
	}
	client, err = NewClient(Config{Source: SourceCustom, CustomProxy: ""})
	if err != nil || client != nil {
		t.Fatalf("empty custom NewClient = (%v, %v), want (nil, nil)", client, err)
	}
}

func TestTransportFallbackAndStickyPreference(t *testing.T) {
	var seen []string
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		seen = append(seen, req.URL.String())
		if req.Host != "" {
			t.Errorf("request Host was not cleared for rewritten URL: %q", req.Host)
		}
		switch req.URL.Host {
		case "m1.test":
			return nil, errors.New("connection reset")
		case "m2.test":
			return textResponse(req, http.StatusOK, "text/html; charset=utf-8", "<html>parked</html>"), nil
		case "m3.test":
			return textResponse(req, http.StatusBadGateway, "text/plain", "bad gateway"), nil
		case "m4.test":
			return textResponse(req, http.StatusOK, "application/json", `{"version":"2.0.3"}`), nil
		default:
			return textResponse(req, http.StatusOK, "application/json", `{"version":"direct"}`), nil
		}
	})

	tr := NewTransport(base, []string{
		"https://m1.test/",
		"https://m2.test/",
		"https://m3.test/",
		"https://m4.test/",
		"",
	})

	manifestURL := "https://github.com/codebay-labs/CodeBay-GO/releases/latest/download/update-darwin-arm64.json"
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, manifestURL, nil)
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("first RoundTrip: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != `{"version":"2.0.3"}` {
		t.Fatalf("unexpected body %q", body)
	}
	wantOrder := []string{
		"https://m1.test/" + manifestURL,
		"https://m2.test/" + manifestURL,
		"https://m3.test/" + manifestURL,
		"https://m4.test/" + manifestURL,
	}
	if strings.Join(seen, "\n") != strings.Join(wantOrder, "\n") {
		t.Fatalf("attempts:\ngot:\n%s\nwant:\n%s", strings.Join(seen, "\n"), strings.Join(wantOrder, "\n"))
	}

	// Second request (e.g. downloading the archive) tries the last working
	// mirror first instead of retrying the three broken ones.
	seen = nil
	assetURL := "https://objects.githubusercontent.com/codebay-go.tar.gz"
	req2, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, assetURL, nil)
	resp2, err := tr.RoundTrip(req2)
	if err != nil {
		t.Fatalf("second RoundTrip: %v", err)
	}
	resp2.Body.Close()
	if len(seen) != 1 || seen[0] != "https://m4.test/"+assetURL {
		t.Fatalf("sticky attempt = %q, want m4.test only", seen)
	}
}

func TestTransportFallsBackToDirectWhenAllMirrorsFail(t *testing.T) {
	var seen []string
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		seen = append(seen, req.URL.String())
		if req.URL.Host == "github.com" {
			return textResponse(req, http.StatusOK, "application/json", `{"version":"2.0.3"}`), nil
		}
		return textResponse(req, http.StatusServiceUnavailable, "text/plain", "down"), nil
	})

	tr := NewTransport(base, []string{"https://m1.test/", ""})
	u := "https://github.com/codebay-labs/CodeBay-GO/releases/latest/download/update-darwin-arm64.json"
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, u, nil)
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	resp.Body.Close()
	if len(seen) != 2 || seen[1] != u {
		t.Fatalf("attempts = %q, want mirror then direct", seen)
	}
}

func TestTransportPassesThroughNonGitHubURLs(t *testing.T) {
	var got string
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		got = req.URL.String()
		return textResponse(req, http.StatusOK, "application/octet-stream", "ok"), nil
	})
	tr := NewTransport(base, []string{"https://ghfast.top/"})
	cdnURL := "https://cdn.example.com/file.tar.gz"
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, cdnURL, nil)
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	resp.Body.Close()
	if got != cdnURL {
		t.Fatalf("non-GitHub URL rewritten to %q, want %q", got, cdnURL)
	}
}

func TestTransportRespectsCanceledContext(t *testing.T) {
	attempts := 0
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		attempts++
		return nil, req.Context().Err()
	})
	tr := NewTransport(base, []string{"https://m1.test/", "https://m2.test/", ""})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://github.com/org/repo/releases/latest/download/update.json", nil)
	if _, err := tr.RoundTrip(req); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1 on canceled context", attempts)
	}
}

func TestShouldFallbackOnInsecureRedirect(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://m1.test/https://github.com/a/b", nil)
	resp := textResponse(req, http.StatusFound, "", "")
	resp.Header.Set("Location", "http://evil.example.com/a.tar.gz")
	if !shouldFallback(resp) {
		t.Fatal("expected fallback on plain HTTP redirect")
	}
	resp.Header.Set("Location", "https://release-assets.githubusercontent.com/a.tar.gz")
	if shouldFallback(resp) {
		t.Fatal("unexpected fallback on HTTPS redirect")
	}
	u, _ := url.Parse("https://github.com/org/repo/releases/download/v1.0.0/a.tar.gz")
	rewritten, err := rewriteURL(u, "https://ghfast.top/")
	if err != nil || rewritten.String() != "https://ghfast.top/https://github.com/org/repo/releases/download/v1.0.0/a.tar.gz" {
		t.Fatalf("rewriteURL = (%v, %v)", rewritten, err)
	}
}

func TestTransportResolvesRelativeMirrorRedirect(t *testing.T) {
	const (
		latestURL  = "https://github.com/codebay-labs/CodeBay-GO/releases/latest/download/update-darwin-arm64.json"
		versionURL = "https://github.com/codebay-labs/CodeBay-GO/releases/download/v2.0.4/update-darwin-arm64.json"
	)
	var seen []string
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		seen = append(seen, req.URL.String())
		switch req.URL.String() {
		case "https://ghfast.top/" + latestURL:
			resp := textResponse(req, http.StatusFound, "text/html; charset=utf-8", "")
			resp.Header.Set("Location", "/"+versionURL)
			return resp, nil
		case "https://ghfast.top/" + versionURL:
			return textResponse(req, http.StatusOK, "application/octet-stream", `{"version":"2.0.4"}`), nil
		default:
			return textResponse(req, http.StatusNotFound, "text/plain", "not found"), nil
		}
	})

	client := &http.Client{Transport: NewTransport(base, []string{"https://ghfast.top/"})}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, latestURL, nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("client.Do: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != `{"version":"2.0.4"}` {
		t.Fatalf("got status=%d body=%q; seen=%q", resp.StatusCode, body, seen)
	}
	if len(seen) != 2 || seen[1] != "https://ghfast.top/"+versionURL {
		t.Fatalf("redirect hops = %q, want second hop to %q", seen, "https://ghfast.top/"+versionURL)
	}
}
