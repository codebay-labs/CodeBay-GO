package contextengine

import (
	"bytes"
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

	"github.com/klauspost/compress/zstd"
)

// A real pinned Codex binary in a network-denied child with synthetic auth.
// All upstream TLS dials are mapped to a loopback mock; no user credentials,
// account, model request, or externally accessible network is involved.
func TestCodexNativeCompressedWireFixture(t *testing.T) {
	binary := os.Getenv("CODEBAY_TEST_CODEX_0172")
	if binary == "" || runtime.GOOS != "darwin" {
		t.Skip("optional local Codex 0.172 binary")
	}
	e := newTestEngine(t, "", 0)
	const account = "11111111-1111-1111-1111-111111111111"
	const marker = "CODEBAY-NATIVE-WIRE-SYNTHETIC"
	var reached, compressed, decoded, jsonContent atomic.Bool
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/accounts/check"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"accounts":[{"id":%q,"workspace_backend_origin":"https://chatgpt.com","account_routing_override":"NO_CONSTRAINT"}]}`, account)
		case strings.HasSuffix(r.URL.Path, "/responses"):
			if r.Method != http.MethodPost {
				w.WriteHeader(405)
				return
			}
			reached.Store(true)
			jsonContent.Store(strings.Contains(r.Header.Get("Content-Type"), "application/json"))
			raw, _ := io.ReadAll(io.LimitReader(r.Body, 64<<20))
			enc := strings.ToLower(r.Header.Get("Content-Encoding"))
			if enc == "zstd" {
				compressed.Store(true)
				decoder, err := zstd.NewReader(bytes.NewReader(raw), zstd.WithDecoderMaxMemory(64<<20))
				if err == nil {
					raw, _ = io.ReadAll(io.LimitReader(decoder, 64<<20))
					decoder.Close()
				}
			}
			decoded.Store(json.Valid(raw) && bytes.Contains(raw, []byte(marker)))
			w.Header().Set("Content-Type", "text/event-stream")
			for _, event := range []string{
				`{"type":"response.created","response":{"id":"resp_fixture","model":"gpt-6.2-sol","status":"in_progress","output":[]}}`,
				`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_fixture","type":"message","role":"assistant","status":"in_progress","content":[]}}`,
				`{"type":"response.content_part.added","item_id":"msg_fixture","output_index":0,"content_index":0,"part":{"type":"output_text","text":"","annotations":[]}}`,
				`{"type":"response.output_text.delta","item_id":"msg_fixture","output_index":0,"content_index":0,"delta":"OK"}`,
				`{"type":"response.output_text.done","item_id":"msg_fixture","output_index":0,"content_index":0,"text":"OK"}`,
				`{"type":"response.content_part.done","item_id":"msg_fixture","output_index":0,"content_index":0,"part":{"type":"output_text","text":"OK","annotations":[]}}`,
				`{"type":"response.output_item.done","output_index":0,"item":{"id":"msg_fixture","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"OK","annotations":[]}]}}`,
				`{"type":"response.completed","response":{"id":"resp_fixture","model":"gpt-6.2-sol","status":"completed","output":[{"id":"msg_fixture","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"OK","annotations":[]}]}],"usage":{"input_tokens":42,"output_tokens":1,"total_tokens":43,"input_tokens_details":{"cached_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}}}`,
			} {
				_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
				w.(http.Flusher).Flush()
			}
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"models":[]}`)
		}
	}))
	defer mock.Close()
	dialer := &net.Dialer{}
	e.publicClientOnce.Do(func() {
		e.publicClientVal = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, mock.Listener.Addr().String())
		}}}
	})
	rt, err := e.OpenRoute(context.Background(), RouteOptions{SessionID: "native-wire", Agent: "codex", Model: "gpt-6.2-sol", Window: 475000, Tools: true})
	if err != nil {
		t.Fatal(err)
	}
	proxy, _, ca, ok := rt.MITMTarget()
	if !ok {
		t.Fatal("no mock MITM route")
	}
	home := t.TempDir()
	encode := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	jwt := encode(map[string]any{"alg": "none", "typ": "JWT"}) + "." + encode(map[string]any{"sub": "fixture", "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(), "email": "fixture@example.invalid", "https://api.openai.com/auth": map[string]any{"chatgpt_account_id": account, "chatgpt_plan_type": "plus", "chatgpt_user_id": "fixture", "user_id": "fixture"}}) + ".synthetic"
	auth, _ := json.Marshal(map[string]any{"auth_mode": "chatgpt", "OPENAI_API_KEY": nil, "tokens": map[string]string{"id_token": jwt, "access_token": jwt, "refresh_token": "fixture", "account_id": account}, "last_refresh": time.Now().Format(time.RFC3339)})
	if err := os.WriteFile(filepath.Join(home, "auth.json"), auth, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("chatgpt_base_url = \"https://chatgpt.com/backend-api\"\nmodel = \"gpt-6.2-sol\"\nmodel_reasoning_effort = \"low\"\napproval_policy = \"never\"\nsandbox_mode = \"read-only\"\n[features]\nenable_request_compression = true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-p", `(version 1)(allow default)(deny network-outbound)(allow network-outbound (remote ip "localhost:*"))`, binary, "exec", "--json", "--skip-git-repo-check", "--ephemeral", marker)
	cmd.Dir = home
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "CODEX_HOME=" + home, "CODEX_SQLITE_HOME=" + home, "XDG_CONFIG_HOME=" + home, "XDG_CACHE_HOME=" + home, "XDG_STATE_HOME=" + home, "SSL_CERT_FILE=" + ca, "HTTPS_PROXY=" + proxy, "https_proxy=" + proxy, "HTTP_PROXY=" + proxy, "http_proxy=" + proxy, "TERM=dumb"}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	started := time.Now()
	runErr := cmd.Run()
	reading := e.Usage(context.Background(), UsageQuery{SessionID: "native-wire", Start: started.UnixMilli(), End: time.Now().Add(time.Second).UnixMilli()})
	t.Logf("native synthetic fixture inference_reached=%t zstd=%t json_content=%t decoded_marker=%t client_exit_ok=%t proxy=%s input=%d reason=%s", reached.Load(), compressed.Load(), jsonContent.Load(), decoded.Load(), runErr == nil, reading.ProxyUsage, reading.Input, reading.Reason)
	if !reached.Load() || !compressed.Load() || !jsonContent.Load() || !decoded.Load() || reading.ProxyUsage != "measured" || reading.Input != 42 || reading.Reason == "unparsable_request" { // Emit only known diagnostic categories, not arbitrary subprocess text.
		text := strings.ToLower(out.String())
		var categories []string
		for _, word := range []string{"routing", "workspace", "auth", "config", "feature", "model", "deadline", "network", "denied", "sandbox", "responses", "retry", "error"} {
			if strings.Contains(text, word) {
				categories = append(categories, word)
			}
		}
		t.Fatalf("native wire fixture did not reach compressed request categories=%v", categories)
	}
}
