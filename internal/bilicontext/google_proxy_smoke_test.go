package bilicontext

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Opt-in test with an isolated data directory, managed production launcher,
// and a fake local Google endpoint. Never use a real model or account.
func TestGoogleFoldProxySmoke(t *testing.T) {
	root := os.Getenv("CODEBAY_TEST_BILI_ROOT")
	if root == "" || runtime.GOOS == "windows" {
		t.Skip("requires a local 0.1.219 package and symlinks")
	}
	home := t.TempDir()
	mgr := NewManager(home)
	mgr.homeDirFn = func() (string, error) { return home, nil }
	packageDir, _ := managedBiliEntry(mgr.npmDir(), runtime.GOOS)
	if err := os.MkdirAll(filepath.Dir(packageDir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, packageDir); err != nil {
		t.Fatal(err)
	}
	const sig = "fixture-signature"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Request struct {
				Contents []struct {
					Role  string
					Parts []struct {
						ThoughtSignature string
						FunctionCall     *struct{ Name string }
					}
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		ok := false
		for _, c := range body.Request.Contents {
			if c.Role != "model" {
				continue
			}
			calls := 0
			for _, p := range c.Parts {
				if p.FunctionCall == nil {
					continue
				}
				if calls == 0 && p.ThoughtSignature != sig || calls > 0 && p.ThoughtSignature != "" {
					t.Error("changed signature placement")
				}
				calls++
			}
			if calls == 2 {
				ok = true
			}
		}
		if !ok {
			t.Error("missing parallel batch")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":250,"candidatesTokenCount":5,"totalTokenCount":255}}}`)
	}))
	defer upstream.Close()
	defer mgr.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CLOUD_CODE_URL=" + upstream.URL}
	prep, err := mgr.PrepareAgent(ctx, "demo", "antigravity", home, []string{"agy", "acp"}, env, nil)
	if err != nil {
		t.Fatal(err)
	}
	em, _ := envToMap(prep.Env)
	if !strings.HasPrefix(em["CLOUD_CODE_URL"], "http://127.0.0.1:") || !strings.HasSuffix(em["CLOUD_CODE_URL"], "/bili/"+upstream.URL) {
		t.Fatal("expected loopback route")
	}
	const body = `{"model":"gemini-pro-orchestrator-neon","request":{"contents":[{"role":"user","parts":[{"text":"inspect"}]},{"role":"model","parts":[{"functionCall":{"name":"read_file","args":{"path":"a"}},"thoughtSignature":"fixture-signature"},{"functionCall":{"name":"read_file","args":{"path":"b"}}}]},{"role":"user","parts":[{"functionResponse":{"name":"read_file","response":{"output":"a"}}},{"functionResponse":{"name":"read_file","response":{"output":"b"}}}]}]}}`
	req, err := http.NewRequestWithContext(ctx, "POST", em["CLOUD_CODE_URL"]+"/v1internal:generateContent", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := directLoopbackClient(10 * time.Second).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	if res.StatusCode != 200 {
		t.Fatalf("proxy response %d", res.StatusCode)
	}
}
