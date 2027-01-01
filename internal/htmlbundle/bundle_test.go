package htmlbundle

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func put(t *testing.T, root, name string, data []byte) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCaptureDeterministicRelativeDependenciesAndOriginOffline(t *testing.T) {
	root := t.TempDir()
	index := []byte(`<!doctype html><html><head><link rel="stylesheet" href="assets/style.css"><script type="module" src="assets/main.js"></script></head><body><img src="assets/picture.png"><img src="https://external.invalid/missing.png"></body></html>`)
	put(t, root, "demo/index.html", index)
	put(t, root, "demo/assets/style.css", []byte(`body{background:url("../assets/picture.png")}@import "other.css";`))
	put(t, root, "demo/assets/other.css", []byte("body{color:#123}"))
	put(t, root, "demo/assets/main.js", []byte(`import "./helper.js"; document.body.dataset.ready="yes";`))
	put(t, root, "demo/assets/helper.js", []byte("export const fixture = 7"))
	put(t, root, "demo/assets/picture.png", []byte{137, 80, 78, 71, 13, 10, 26, 10})
	put(t, root, "demo/unreferenced.json", []byte(`{"unreferenced":true}`))
	put(t, root, "demo/credentials.json", []byte(`{"private":true}`))
	put(t, root, "outside.html", []byte("<p>outside scope</p>"))
	a, warn, err := Capture(root, "demo/index.html")
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := Capture(root, "demo/index.html")
	if err != nil || !bytes.Equal(a, b) {
		t.Fatal("bundle not deterministic")
	}
	zr, err := zip.NewReader(bytes.NewReader(a), int64(len(a)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == manifestPath {
			r, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			manifest, _ := io.ReadAll(r)
			r.Close()
			if !bytes.Contains(manifest, []byte(`"path":"index.html"`)) || bytes.Contains(manifest, []byte(`"Path":`)) {
				t.Fatal("wire manifest requires lower-case path")
			}
		}
	}
	bundle, err := Open(a)
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Manifest.Files) != 6 || bundle.Manifest.Entry != "index.html" || len(warn) == 0 {
		t.Fatalf("bundle manifest count=%d entry=%q warnings=%v", len(bundle.Manifest.Files), bundle.Manifest.Entry, warn)
	}
	if _, ok := bundle.Assets["unreferenced.json"]; ok {
		t.Fatal("entrypoint captured unrelated file")
	}
	c, _, err := Capture(root, "demo")
	if err != nil {
		t.Fatal(err)
	}
	directory, err := Open(c)
	if err != nil || len(directory.Assets) != 7 {
		t.Fatalf("explicit directory assets=%d err=%v", len(directory.Assets), err)
	}
	if _, ok := directory.Assets["credentials.json"]; ok {
		t.Fatal("sensitive asset included")
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(a)
	if err != nil || !bytes.Equal(restored.Assets["index.html"], index) {
		t.Fatal("origin-offline byte restoration failed")
	}
	p, err := StartPreview(a, MIME)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	client := &http.Client{Timeout: 2 * time.Second}
	for path, want := range restored.Assets {
		resp, err := client.Get(p.URL + "asset/" + path)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !bytes.Equal(got, want) {
			t.Fatalf("offline preview bytes differ: %s", path)
		}
	}
}

func TestCaptureRejectsUnsafeOrMissingDependencies(t *testing.T) {
	for _, tc := range []struct {
		name, html string
		setup      func(*testing.T, string)
	}{
		{"escape", `<img src="../../outside.png">`, func(t *testing.T, root string) { put(t, root, "outside.png", []byte("outside")) }},
		{"encodedEscape", `<img src="%2e%2e/%2e%2e/outside.png">`, nil},
		{"literalPercent", `<script src="asset%25name.js"></script>`, func(t *testing.T, root string) { put(t, root, "demo/asset%name.js", []byte("fixture")) }},
		{"missing", `<script src="missing.js"></script>`, nil},
		{"secretPath", `<script src="credentials.json"></script>`, func(t *testing.T, root string) { put(t, root, "demo/credentials.json", []byte("{}")) }},
		{"secretContent", `<script>let x="-----BEGIN PRIVATE KEY-----"</script>`, nil},
		{"symlink", `<script src="linked.js"></script>`, func(t *testing.T, root string) {
			put(t, root, "other.js", []byte("fixture"))
			if err := os.Symlink(filepath.Join(root, "other.js"), filepath.Join(root, "demo", "linked.js")); err != nil {
				t.Fatal(err)
			}
		}},
		{"directorySymlink", `<script src="linked/app.js"></script>`, func(t *testing.T, root string) {
			put(t, root, "other/app.js", []byte("fixture"))
			if err := os.Symlink(filepath.Join(root, "other"), filepath.Join(root, "demo", "linked")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, "demo/index.html", []byte(tc.html))
			if tc.setup != nil {
				tc.setup(t, root)
			}
			if _, _, err := Capture(root, "demo/index.html"); err == nil {
				t.Fatal("unsafe capture accepted")
			}
		})
	}
	root := t.TempDir()
	put(t, root, "demo/index.html", []byte("<p>fixture</p>"))
	if _, _, err := Capture(root, "../demo"); err == nil {
		t.Fatal("traversal accepted")
	}
	if err := os.Symlink("demo", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Capture(root, "link/index.html"); err == nil {
		t.Fatal("symlink component accepted")
	}
	put(t, root, "demo/oversize.png", bytes.Repeat([]byte{1}, MaxAsset+1))
	if _, _, err := Capture(root, "demo"); err == nil {
		t.Fatal("oversize directory accepted")
	}
}

func archive(t *testing.T, entries map[string][]byte, method uint16) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, data := range entries {
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: method})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestOpenRejectsTamperingAndArchiveTraversal(t *testing.T) {
	raw := []byte("<p>fixture</p>")
	m, _ := json.Marshal(Manifest{Version: 1, Entry: "index.html", Files: []File{{Path: "index.html", Size: len(raw), SHA256: digest(raw), MIME: AssetMIME("index.html")}}})
	valid := map[string][]byte{"manifest.json": m, "index.html": raw}
	if err := Validate(archive(t, valid, zip.Store)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		entries map[string][]byte
		method  uint16
	}{
		{"changedHash", map[string][]byte{"manifest.json": m, "index.html": []byte("<p>changed</p>")}, zip.Store},
		{"traversal", map[string][]byte{"manifest.json": m, "index.html": raw, "../evil.js": []byte("evil")}, zip.Store},
		{"encodedPath", map[string][]byte{"manifest.json": m, "index.html": raw, "%2e%2e/evil.js": []byte("evil")}, zip.Store},
		{"unlisted", map[string][]byte{"manifest.json": m, "index.html": raw, "extra.js": []byte("evil")}, zip.Store},
		{"compressed", valid, zip.Deflate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := Validate(archive(t, tc.entries, tc.method)); err == nil {
				t.Fatal("invalid bundle accepted")
			}
		})
	}
}

func TestPreviewSandboxCapabilitiesAndExactLegacyBytes(t *testing.T) {
	legacy := []byte(`<!doctype html><script>document.body.dataset.active="yes"</script><img src="https://external.invalid/x">`)
	p, err := startPreview(legacy, "text/html", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	client := &http.Client{Timeout: time.Second}
	r, err := client.Get(p.URL)
	if err != nil {
		t.Fatal(err)
	}
	wrapper, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if !strings.Contains(string(wrapper), `sandbox="allow-scripts"`) || strings.Contains(string(wrapper), `allow-same-origin`) || !strings.Contains(r.Header.Get("Content-Security-Policy"), "frame-src 'self'") {
		t.Fatal("unsafe preview wrapper")
	}
	r, err = client.Get(p.URL + "asset/index.html")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if !bytes.Equal(body, legacy) {
		t.Fatal("legacy HTML changed")
	}
	for _, want := range []string{"sandbox allow-scripts", "default-src 'none'", "connect-src 'self'", "frame-src 'none'", "form-action 'none'", "base-uri 'none'"} {
		if !strings.Contains(r.Header.Get("Content-Security-Policy"), want) {
			t.Fatalf("missing sandbox policy %s", want)
		}
	}
	if r.Header.Get("Referrer-Policy") != "no-referrer" || r.Header.Get("Access-Control-Allow-Origin") != "null" || r.Header.Get("Access-Control-Allow-Credentials") != "" {
		t.Fatal("unsafe response headers")
	}
	makeRequest := func(method, url string) *http.Request {
		req, err := http.NewRequest(method, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	for _, req := range []*http.Request{
		makeRequest("POST", p.URL+"asset/index.html"),
		makeRequest("GET", p.URL+"asset/%2e%2e/secret"),
		makeRequest("GET", p.URL+"asset/unknown.css"),
	} {
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Fatal("unexpected preview request accepted")
		}
	}
	req, _ := http.NewRequest("GET", p.URL, nil)
	req.Host = "evil.invalid"
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == 200 {
		t.Fatal("DNS rebinding host accepted")
	}
	p.Close()
	if resp, err := client.Get(p.URL); err == nil {
		resp.Body.Close()
		t.Fatal("revoked preview remains reachable")
	}
}

func TestCaptureFileCount(t *testing.T) {
	root := t.TempDir()
	put(t, root, "demo/index.html", []byte("<p>fixture</p>"))
	for i := 0; i < MaxFiles; i++ {
		put(t, root, fmt.Sprintf("demo/a%d.js", i), []byte("const x=1"))
	}
	if _, _, err := Capture(root, "demo"); err == nil {
		t.Fatal("too many assets accepted")
	}
}
