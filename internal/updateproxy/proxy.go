package updateproxy

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/netproxy"
)

const (
	// SourceAuto tries the built-in China mirrors in order and falls back to
	// direct GitHub access.
	SourceAuto = "auto"
	// SourceDirect talks to GitHub directly through the system proxy.
	SourceDirect = "direct"
	// SourceCustom prefixes GitHub URLs with the user's own proxy base URL.
	SourceCustom = "custom"
)

// defaultAttemptTimeout bounds dial, TLS and response headers for one mirror
// attempt during auto-fallback, so three mirrors plus direct still fit inside
// mygo's 30s header deadline without cutting off a slow body download.
const defaultAttemptTimeout = 8 * time.Second

// Mirror describes a built-in GitHub release proxy.
type Mirror struct {
	ID    string
	Label string
	Base  string
}

// BuiltinMirrors lists the China GitHub release proxies offered in Settings
// and rotated by SourceAuto. Every download is still Ed25519-verified by mygo.
var BuiltinMirrors = []Mirror{
	{ID: "gh-proxy", Label: "gh-proxy.org", Base: "https://gh-proxy.org/"},
	{ID: "hk-gh-proxy", Label: "hk.gh-proxy.org", Base: "https://hk.gh-proxy.org/"},
	{ID: "edgeone-gh-proxy", Label: "edgeone.gh-proxy.org", Base: "https://edgeone.gh-proxy.org/"},
	{ID: "ghfast", Label: "ghfast.top", Base: "https://ghfast.top/"},
}

// Config selects how updater requests reach GitHub releases.
type Config struct {
	Source      string
	CustomProxy string
}

// NormalizeProxyURL validates and normalizes a user-supplied proxy prefix.
// An empty input returns ("", nil). Non-empty inputs must be HTTPS URLs without
// query or fragment and end with a single slash.
func NormalizeProxyURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid proxy URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", errors.New("proxy URL must use https://")
	}
	if u.Host == "" {
		return "", errors.New("proxy URL must include a host")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("proxy URL must not include query or fragment")
	}
	u.Scheme = "https"
	u.Path = strings.TrimRight(u.Path, "/") + "/"
	return u.String(), nil
}

// Candidates expands cfg into the ordered list of proxy prefixes to try; an
// empty string entry denotes a direct GitHub request.
func Candidates(cfg Config) ([]string, error) {
	source := strings.TrimSpace(cfg.Source)
	switch source {
	case SourceDirect:
		return []string{""}, nil
	case SourceCustom:
		base, err := NormalizeProxyURL(cfg.CustomProxy)
		if err != nil {
			return nil, err
		}
		if base == "" {
			return []string{""}, nil
		}
		return []string{base}, nil
	case "", SourceAuto:
		out := make([]string, 0, len(BuiltinMirrors)+1)
		for _, m := range BuiltinMirrors {
			out = append(out, m.Base)
		}
		out = append(out, "")
		return out, nil
	default:
		for _, m := range BuiltinMirrors {
			if m.ID == source {
				return []string{m.Base}, nil
			}
		}
		// Unknown mirror ID (e.g. from an older or newer settings file): fall
		// back to auto rotation rather than leaving updates broken.
		return Candidates(Config{Source: SourceAuto})
	}
}

// NewClient builds an http.Client suitable for mygo.Updater.SetHTTPClient.
// It returns nil when direct GitHub access should be used (including when
// SourceCustom has an empty or invalid URL, so mygo's default client applies).
func NewClient(cfg Config) (*http.Client, error) {
	return NewClientWithBase(cfg, nil)
}

// NewClientWithBase is NewClient with an optional underlying transport. When
// base is nil, system proxy behavior and the legacy direct nil-client contract
// are preserved. When base is set (the app-wide proxy custom/direct choice),
// direct update sources still install a client on that base instead of
// falling back to mygo's system-proxy default.
func NewClientWithBase(cfg Config, base *http.Transport) (*http.Client, error) {
	candidates, err := Candidates(cfg)
	if err != nil {
		return nil, err
	}
	direct := len(candidates) == 1 && candidates[0] == ""
	if direct && base == nil {
		return nil, nil
	}
	if base == nil {
		base = netproxy.Transport()
	}
	base = base.Clone()
	if direct {
		return &http.Client{Transport: base}, nil
	}
	if len(candidates) > 1 {
		applyAttemptTimeout(base, defaultAttemptTimeout)
	}
	return &http.Client{
		Transport: NewTransport(base, candidates),
	}, nil
}

// applyAttemptTimeout bounds connection setup and header wait on t without
// setting a total request deadline that would abort large archive downloads.
func applyAttemptTimeout(t *http.Transport, d time.Duration) {
	if t == nil || d <= 0 {
		return
	}
	dialer := &net.Dialer{Timeout: d, KeepAlive: 30 * time.Second}
	t.DialContext = dialer.DialContext
	t.TLSHandshakeTimeout = d
	t.ResponseHeaderTimeout = d
}

// Transport routes GitHub HTTPS requests through one or more proxy prefixes,
// remembering the last working candidate so subsequent asset downloads skip
// failing mirrors.
type Transport struct {
	base       http.RoundTripper
	candidates []string

	mu           sync.Mutex
	hasPreferred bool
	preferred    string
}

// NewTransport wraps base to rewrite GitHub requests through candidates in
// order. Each candidate is a normalized proxy prefix ending in "/" or "" for
// direct access.
func NewTransport(base http.RoundTripper, candidates []string) *Transport {
	if base == nil {
		base = http.DefaultTransport
	}
	copied := make([]string, len(candidates))
	copy(copied, candidates)
	return &Transport{base: base, candidates: copied}
}

// RoundTrip sends req through the configured proxy candidates for GitHub URLs,
// passing non-GitHub URLs directly to the underlying transport.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil || !isGitHubURL(req.URL) || len(t.candidates) == 0 {
		return t.base.RoundTrip(req)
	}
	order := t.orderedCandidates()
	var lastErr error
	for i, candidate := range order {
		attemptReq, err := cloneForCandidate(req, candidate)
		if err != nil {
			lastErr = err
			continue
		}
		resp, err := t.base.RoundTrip(attemptReq)
		lastAttempt := i == len(order)-1
		if err != nil {
			lastErr = err
			if req.Context().Err() != nil || lastAttempt {
				return nil, err
			}
			continue
		}
		if candidate != "" {
			resolveRedirectLocation(resp, attemptReq.URL)
		}
		if !lastAttempt && shouldFallback(resp) {
			drainAndClose(resp.Body)
			continue
		}
		if !shouldFallback(resp) {
			t.remember(candidate)
		}
		return resp, nil
	}
	return nil, lastErr
}

func (t *Transport) orderedCandidates() []string {
	t.mu.Lock()
	hasPref := t.hasPreferred
	pref := t.preferred
	t.mu.Unlock()

	if !hasPref || len(t.candidates) <= 1 {
		return t.candidates
	}
	out := make([]string, 0, len(t.candidates))
	out = append(out, pref)
	for _, c := range t.candidates {
		if c != pref {
			out = append(out, c)
		}
	}
	return out
}

func (t *Transport) remember(candidate string) {
	t.mu.Lock()
	t.hasPreferred = true
	t.preferred = candidate
	t.mu.Unlock()
}

// isGitHubURL reports whether u targets GitHub release or asset hosts that
// GitHub download proxies serve.
func isGitHubURL(u *url.URL) bool {
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "github.com" || strings.HasSuffix(host, ".githubusercontent.com")
}

// rewriteURL prefixes orig with proxyBase unless proxyBase is empty or orig is
// not a GitHub URL.
func rewriteURL(orig *url.URL, proxyBase string) (*url.URL, error) {
	if proxyBase == "" || !isGitHubURL(orig) {
		u := *orig
		return &u, nil
	}
	// Guard against double-wrapping if a caller passes an already-prefixed URL.
	if strings.HasPrefix(orig.String(), proxyBase) {
		u := *orig
		return &u, nil
	}
	return url.Parse(proxyBase + orig.String())
}

func cloneForCandidate(req *http.Request, candidate string) (*http.Request, error) {
	target, err := rewriteURL(req.URL, candidate)
	if err != nil {
		return nil, err
	}
	cloned := req.Clone(req.Context())
	cloned.URL = target
	// Clear Host so net/http derives it from cloned.URL.Host instead of sending
	// github.com to the mirror server.
	cloned.Host = ""
	return cloned, nil
}

// resolveRedirectLocation turns a relative Location header on a mirror's 3xx
// response into an absolute URL against the mirror URL that served it. Go's
// http.Client otherwise resolves relative Location headers against the
// caller's original request URL (github.com), turning "/https://github.com/..."
// from proxies like ghfast.top into "https://github.com/https://github.com/...".
func resolveRedirectLocation(resp *http.Response, base *url.URL) {
	if resp == nil || base == nil || resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return
	}
	loc := strings.TrimSpace(resp.Header.Get("Location"))
	if loc == "" {
		return
	}
	parsed, err := url.Parse(loc)
	if err != nil || parsed.IsAbs() {
		return
	}
	resolved := base.ResolveReference(parsed)
	resp.Header.Set("Location", resolved.String())
}

// shouldFallback flags mirror responses that clearly did not serve the update
// manifest or archive: HTTP error statuses, HTML error/parking pages returned
// as 200 OK, or redirects to insecure plain HTTP.
func shouldFallback(resp *http.Response) bool {
	if resp == nil {
		return true
	}
	if resp.StatusCode >= 400 {
		return true
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		loc := strings.TrimSpace(resp.Header.Get("Location"))
		if loc != "" {
			if u, err := url.Parse(loc); err == nil && strings.EqualFold(u.Scheme, "http") && !isLoopbackHost(u.Hostname()) {
				return true
			}
		}
		return false
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		ct := resp.Header.Get("Content-Type")
		if ct != "" {
			if media, _, err := mime.ParseMediaType(ct); err == nil {
				if media == "text/html" || media == "application/xhtml+xml" {
					return true
				}
			}
		}
	}
	return false
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func drainAndClose(body io.ReadCloser) {
	if body == nil {
		return
	}
	_, _ = io.CopyN(io.Discard, body, 8<<10)
	_ = body.Close()
}
