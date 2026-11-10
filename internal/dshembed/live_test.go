package dshembed

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// liveSessionIDPattern matches a session directory name: either a bare UUID or
// the "session-" prefixed form the CLI also writes.
var liveSessionIDPattern = regexp.MustCompile(`^(session-)?[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// assertEndpoint checks the invariants every endpoint must satisfy: a loopback
// origin whose port matches, and the dsh-auth cookie named after that origin.
func assertEndpoint(t *testing.T, ep Endpoint) {
	t.Helper()

	origin, err := url.Parse(ep.Origin)
	if err != nil {
		t.Fatalf("Origin %q is not a URL: %v", ep.Origin, err)
	}
	if origin.Scheme != "http" || origin.Hostname() != "127.0.0.1" || origin.Port() != strconv.Itoa(ep.Port) {
		t.Fatalf("Origin %q does not match port %d", ep.Origin, ep.Port)
	}
	if ep.Port <= 0 || ep.Port > 65535 {
		t.Fatalf("Port = %d", ep.Port)
	}
	if ep.PID <= 0 {
		t.Fatalf("PID = %d", ep.PID)
	}

	if ep.Cookie == nil {
		t.Fatal("no cookie")
	}
	if !strings.HasPrefix(ep.Cookie.Name, cookiePrefix) {
		t.Fatalf("cookie name = %q, want prefix %q", ep.Cookie.Name, cookiePrefix)
	}
	sum := sha256.Sum256([]byte(origin.Host))
	wantName := cookiePrefix + base64.RawURLEncoding.EncodeToString(sum[:])
	if ep.Cookie.Name != wantName {
		t.Fatalf("cookie name = %q, want %q", ep.Cookie.Name, wantName)
	}
	if ep.Cookie.Value == "" {
		t.Fatal("cookie value is empty")
	}
}

func TestLiveProvisioning(t *testing.T) {
	if os.Getenv("DSHEMBED_LIVE") == "" {
		t.Skip("set DSHEMBED_LIVE=1 to boot a real dsh host")
	}

	m := New(Options{Logf: t.Logf})
	defer func() {
		if err := m.Stop(); err != nil {
			t.Errorf("Stop(): %v", err)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	if !m.Available() {
		t.Fatal("Available() = false, the dsh executable cannot be resolved")
	}

	ep, err := m.Ensure(ctx)
	if err != nil {
		t.Fatalf("Ensure(): %v", err)
	}
	t.Logf("endpoint: origin=%s port=%d pid=%d cookie=%s", ep.Origin, ep.Port, ep.PID, ep.Cookie.Name)
	assertEndpoint(t, ep)

	if !fileExists(filepath.Join(m.ProfileDir(), markerFile)) {
		t.Fatalf("profile marker is missing under %s", m.ProfileDir())
	}
	if !pluginInstalled(m.ProfileDir()) {
		t.Fatalf("plugin is not materialized under %s", m.ProfileDir())
	}

	// Ensure is idempotent: a second call must reuse the running host.
	again, err := m.Ensure(ctx)
	if err != nil {
		t.Fatalf("second Ensure(): %v", err)
	}
	if again.Origin != ep.Origin || again.PID != ep.PID {
		t.Fatalf("second Ensure() = %+v, want the cached %+v", again, ep)
	}

	sessionID := liveSessionID(t, m.home())
	t.Logf("session: %s", sessionID)
	target := m.SessionURL(sessionID)
	t.Logf("url: %s", target)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(ep.Cookie)
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	t.Logf("GET %s -> %s, %d bytes", target, resp.Status, len(body))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if len(body) <= 20000 {
		t.Fatalf("body is %d bytes, want more than 20000", len(body))
	}
	page := string(body)
	for _, want := range []string{"plugins/??", "@codebay/dsh-embed/client.js"} {
		if !strings.Contains(page, want) {
			t.Fatalf("page body does not contain %q", want)
		}
	}

	// Refresh is a forced restart: same contract, new process and port.
	refreshed, err := m.Refresh(ctx)
	if err != nil {
		t.Fatalf("Refresh(): %v", err)
	}
	t.Logf("refreshed endpoint: origin=%s port=%d pid=%d", refreshed.Origin, refreshed.Port, refreshed.PID)
	assertEndpoint(t, refreshed)
	if refreshed.PID == ep.PID {
		t.Fatalf("Refresh() reused pid %d", ep.PID)
	}
	if got := m.SessionURL(sessionID); !strings.HasPrefix(got, refreshed.Origin+"/?embed=1&session=") {
		t.Fatalf("SessionURL() = %q, want it to point at %s", got, refreshed.Origin)
	}

	// Stop is idempotent and clears the cached endpoint.
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop(): %v", err)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("second Stop(): %v", err)
	}
	if got := m.SessionURL(sessionID); got != "" {
		t.Fatalf("SessionURL() after Stop() = %q, want empty", got)
	}
}

// liveSessionID finds an existing session directory under home/sessions. The
// sessions live one level down, under a project-encoded directory name.
func liveSessionID(t *testing.T, home string) string {
	t.Helper()
	entries, err := filepath.Glob(filepath.Join(home, "sessions", "*", "*"))
	if err != nil {
		t.Fatalf("glob sessions: %v", err)
	}
	for _, entry := range entries {
		info, err := os.Stat(entry)
		if err != nil || !info.IsDir() {
			continue
		}
		if liveSessionIDPattern.MatchString(filepath.Base(entry)) {
			return filepath.Base(entry)
		}
	}
	t.Skipf("no existing session under %s", filepath.Join(home, "sessions"))
	return ""
}

// A conversation started from a blank page must exist in the host's catalog and
// be addressable, which is what the embedded tab renders.
func TestLiveStartSession(t *testing.T) {
	if os.Getenv("DSHEMBED_LIVE") == "" {
		t.Skip("set DSHEMBED_LIVE=1 to boot a real dsh host")
	}

	m := New(Options{Logf: t.Logf})
	defer func() {
		if err := m.Stop(); err != nil {
			t.Errorf("Stop(): %v", err)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	id, err := m.StartSession(ctx, t.TempDir(), "Reply with the single word pong.")
	if err != nil {
		t.Fatalf("StartSession(): %v", err)
	}
	t.Logf("session: %s", id)
	if !liveSessionIDPattern.MatchString(id) {
		t.Fatalf("session id %q does not look like a session directory name", id)
	}

	ep, err := m.Ensure(ctx)
	if err != nil {
		t.Fatalf("Ensure(): %v", err)
	}

	var listed struct {
		Items []struct {
			SessionID string `json:"sessionId"`
		} `json:"items"`
	}
	if err := callSessionRPC(ctx, ep, "session/list", map[string]any{"_request": map[string]any{}}, &listed); err != nil {
		t.Fatalf("session/list: %v", err)
	}
	found := false
	for _, item := range listed.Items {
		if item.SessionID == id {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("session %s is not in the host's list of %d sessions", id, len(listed.Items))
	}

	target := m.SessionURL(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(ep.Cookie)
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s -> %s", target, resp.Status)
	}
}
