package relay

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func kotlinRelayProbeClasspath(t *testing.T) string {
	t.Helper()
	classes := os.Getenv("CODEBAY_KOTLIN_CLASSES")
	if classes == "" {
		classes = filepath.Join("..", "..", "android", "build", "tmp", "kotlin-classes", "debug")
	}
	if _, err := os.Stat(filepath.Join(classes, "com", "codebay", "chat", "RelayE2ee.class")); err != nil {
		t.Skip("Android debug Kotlin classes not built; run ./gradlew testDebugUnitTest assembleDebug")
	}
	stdlib := os.Getenv("CODEBAY_KOTLIN_STDLIB")
	if stdlib == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatal(err)
		}
		matches, err := filepath.Glob(filepath.Join(home, ".gradle", "caches", "modules-2", "files-2.1",
			"org.jetbrains.kotlin", "kotlin-stdlib", "*", "*", "kotlin-stdlib-*.jar"))
		if err != nil {
			t.Fatal(err)
		}
		sort.Strings(matches)
		if len(matches) > 0 {
			stdlib = matches[len(matches)-1]
		}
	}
	if stdlib == "" {
		t.Skip("kotlin-stdlib jar not found; set CODEBAY_KOTLIN_STDLIB")
	}
	absClasses, err := filepath.Abs(classes)
	if err != nil {
		t.Fatal(err)
	}
	return absClasses + string(os.PathListSeparator) + stdlib
}

func TestKotlinAndroidClientInterop(t *testing.T) {
	java := os.Getenv("JAVA")
	if java == "" {
		found, err := exec.LookPath("java")
		if err != nil {
			t.Skip("java runtime not installed")
		}
		java = found
	}
	classpath := kotlinRelayProbeClasspath(t)
	probeSource, err := filepath.Abs(filepath.Join("testdata", "KotlinRelayProbe.java"))
	if err != nil {
		t.Fatal(err)
	}

	server := httptest.NewTLSServer(NewServer("shared-key"))
	defer server.Close()
	cert, fingerprint := testDesktopCert(t)
	var gotProbe, gotPair, gotDenied int
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, readErr := io.ReadAll(r.Body)
		if readErr != nil {
			t.Errorf("read inner request body: %v", readErr)
		}
		if r.Header.Get("Authorization") != "Bearer testtoken" {
			t.Errorf("unexpected Authorization header %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/v1/probe":
			gotProbe++
			if r.Method != http.MethodPost || len(body) < 140000 {
				t.Errorf("unexpected probe request: %s len=%d", r.Method, len(body))
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(strings.Repeat("y", 140000)))
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
		case "/v1/pair":
			gotPair++
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v1/denied":
			gotDenied++
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"denied"}`))
		default:
			t.Errorf("unexpected inner request path %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	tunnel, err := NewTunnel(TunnelConfig{
		URL: server.URL, Key: "shared-key", Target: "desktop-1234", Handler: handler,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13},
		Dialer:    &websocket.Dialer{HandshakeTimeout: 5 * time.Second, TLSClientConfig: &tls.Config{RootCAs: certPool(t, server)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	go tunnel.Run(ctx)
	for !tunnel.Connected() && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	if !tunnel.Connected() {
		t.Fatal("tunnel did not connect")
	}

	cmd := exec.CommandContext(ctx, java, "-cp", classpath, probeSource, server.URL+"/r/desktop-1234", fingerprint)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Kotlin relay probe failed: %v\n%s", err, out)
	}
	if gotProbe == 0 || gotPair < 2 || gotDenied < 2 {
		t.Fatalf("probe did not exercise all endpoints: probe=%d pair=%d denied=%d", gotProbe, gotPair, gotDenied)
	}
}
