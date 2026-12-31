package contextengine

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Optional real Codex control-plane transport fixture. The child receives a
// synthetic account and an isolated home and cannot make non-loopback network
// connections. The engine itself maps every upstream dial to the mock.
func TestCodex0172WorkspaceTransport(t *testing.T) {
	binary := os.Getenv("CODEBAY_TEST_CODEX_0172")
	if binary == "" || runtime.GOOS != "darwin" {
		t.Skip("optional local Codex 0.172 binary and macOS network sandbox required")
	}
	for _, chunked := range []bool{false, true} {
		t.Run(fmt.Sprintf("chunked=%v", chunked), func(t *testing.T) {
			e := newTestEngine(t, "", 0)
			var count atomic.Int32
			var authorized atomic.Bool
			mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/backend-api/wham/accounts/check" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				count.Add(1)
				authorized.Store(strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "))
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				if chunked {
					w.(http.Flusher).Flush()
				}
				_, _ = io.WriteString(w, `{"accounts":[]}`)
			}))
			defer mock.Close()
			dialer := &net.Dialer{}
			e.publicClientOnce.Do(func() {
				e.publicClientVal = &http.Client{Transport: &http.Transport{
					// The mock uses an ephemeral self-signed server certificate.
					TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
					DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
						return dialer.DialContext(ctx, network, mock.Listener.Addr().String())
					},
				}}
			})
			rt, err := e.OpenRoute(context.Background(), RouteOptions{SessionID: "synthetic-workspace", Agent: "codex", Model: "gpt-6.3-astra", Tools: true})
			if err != nil {
				t.Fatal(err)
			}
			proxy, _, ca, ok := rt.MITMTarget()
			if !ok {
				t.Fatal("no CONNECT proxy")
			}
			h := t.TempDir()
			encode := func(value any) string {
				b, _ := json.Marshal(value)
				return base64.RawURLEncoding.EncodeToString(b)
			}
			account := "11111111-1111-1111-1111-111111111111"
			jwt := encode(map[string]any{"alg": "none", "typ": "JWT"}) + "." + encode(map[string]any{
				"sub": "fixture", "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(), "email": "fixture@example.invalid",
				"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": account, "chatgpt_plan_type": "plus", "chatgpt_user_id": "fixture", "user_id": "fixture"},
			}) + ".synthetic"
			data, _ := json.Marshal(map[string]any{
				"auth_mode": "chatgpt", "OPENAI_API_KEY": nil,
				"tokens":       map[string]string{"id_token": jwt, "access_token": jwt, "refresh_token": "fixture", "account_id": account},
				"last_refresh": time.Now().Format(time.RFC3339),
			})
			if err := os.WriteFile(filepath.Join(h, "auth.json"), data, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(h, "config.toml"), []byte("chatgpt_base_url = \"https://chatgpt.com/backend-api\"\nmodel = \"gpt-6.3-astra\"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-p", `(version 1)(allow default)(deny network-outbound)(allow network-outbound (remote ip "localhost:*"))`, binary, "app-server", "--listen", "stdio://")
			cmd.Dir = h
			cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + h, "CODEX_HOME=" + h, "CODEX_SQLITE_HOME=" + h, "XDG_CONFIG_HOME=" + h, "XDG_CACHE_HOME=" + h, "XDG_STATE_HOME=" + h, "SSL_CERT_FILE=" + ca, "HTTPS_PROXY=" + proxy, "https_proxy=" + proxy, "HTTP_PROXY=" + proxy, "http_proxy=" + proxy, "TERM=dumb"}
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { cancel(); _ = cmd.Wait() }()
			fmt.Fprintln(in, `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"fixture","version":"1.0"},"capabilities":{}}}`)
			var message string
			sc := bufio.NewScanner(out)
			sc.Buffer(make([]byte, 65536), 4<<20)
			for sc.Scan() {
				var response struct {
					ID    int `json:"id"`
					Error *struct {
						Message string `json:"message"`
					} `json:"error"`
				}
				if json.Unmarshal(sc.Bytes(), &response) != nil {
					continue
				}
				if response.ID == 1 {
					fmt.Fprintln(in, `{"method":"initialized"}`)
					fmt.Fprintln(in, `{"id":2,"method":"account/read","params":{"refreshToken":false}}`)
				}
				if response.ID == 2 {
					if response.Error != nil {
						message = response.Error.Message
					}
					break
				}
			}
			t.Logf("workspace mock requests=%d bearer present=%v, response=%s", count.Load(), authorized.Load(), message)
			if count.Load() == 0 || !authorized.Load() {
				t.Fatal("real control-plane client did not reach the synthetic upstream with its mock auth")
			}
			// An empty but valid accounts response must reach account selection,
			// not collapse into a generic network/discovery failure.
			if !strings.Contains(message, "selected workspace missing from routing discovery") {
				t.Fatalf("valid response was not parsed: %q", message)
			}
		})
	}
}
