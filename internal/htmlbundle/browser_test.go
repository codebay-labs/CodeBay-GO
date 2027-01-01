package htmlbundle

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"
)

// Optional actual Chromium integration, default offline unit tests do not
// launch a browser. Both the demo and blocked target are localhost fixtures.
func TestPreviewChromiumSandbox(t *testing.T) {
	browser := os.Getenv("CODEBAY_PREVIEW_BROWSER")
	if browser == "" {
		t.Skip("opt-in actual Chromium preview")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("node unavailable")
	}
	var hits atomic.Int64
	outside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.Write([]byte("blocked")) }))
	defer outside.Close()
	root := t.TempDir()
	put(t, root, "demo/index.html", []byte(`<!doctype html><html><head><link rel="stylesheet" href="style.css"></head><body><script type="module" src="app.js"></script><img src="`+outside.URL+`/image.png"></body></html>`))
	put(t, root, "demo/style.css", []byte("body{background:rgb(18,52,86)}"))
	put(t, root, "demo/app.js", []byte(`import { flag } from "./helper.js"; document.body.dataset.module=flag; fetch("./data.json").then(r=>r.json()).then(x=>document.body.dataset.local=x.value); fetch("`+outside.URL+`/api").then(()=>document.body.dataset.blocked="no").catch(()=>document.body.dataset.blocked="yes");`))
	put(t, root, "demo/helper.js", []byte(`export const flag = "yes";`))
	put(t, root, "demo/data.json", []byte(`{"value":"fixture"}`))
	raw, _, err := Capture(root, "demo/index.html")
	if err != nil {
		t.Fatal(err)
	}
	p, err := StartPreview(raw, MIME)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "testdata/preview_browser.mjs", browser, p.URL, outside.URL)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Chromium preview failed: %v %s", err, out)
	}
	if hits.Load() != 0 {
		t.Fatal("sandbox let external resource request escape")
	}
	t.Log(string(out))
}
