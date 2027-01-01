package htmlbundle

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const PreviewLifetime = 10 * time.Minute

var previewSlots = make(chan struct{}, 8)

const sandboxPolicy = "sandbox allow-scripts; default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; media-src 'self'; connect-src 'self'; object-src 'none'; frame-src 'none'; worker-src 'none'; form-action 'none'; base-uri 'none'; navigate-to 'none'"
const wrapperPolicy = "default-src 'none'; frame-src 'self'; style-src 'unsafe-inline'; form-action 'none'; base-uri 'none'; object-src 'none'"

var wrapper = template.Must(template.New("preview").Parse(`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>CodeBay Preview</title><style>html,body,iframe{margin:0;width:100%;height:100%;border:0;display:block;background:#fff}</style></head><body><iframe title="HTML demo" sandbox="allow-scripts" referrerpolicy="no-referrer" src="{{.}}"></iframe></body></html>`))

type Preview struct {
	URL   string
	close func()
}

// PreviewURL serves a validated artifact by capability URL on its own
// ephemeral loopback origin. No filesystem, app API, authentication state or
// external service is reachable from the sandbox. The capability expires.
// Legacy single HTML files are served from the exact uploaded bytes.
func PreviewURL(data []byte, mime string) (string, error) {
	p, err := StartPreview(data, mime)
	if err != nil {
		return "", err
	}
	return p.URL, nil
}

// StartPreview returns an independent preview handle. Close revokes the
// capability immediately; the lifetime is an additional safety bound.
func StartPreview(data []byte, mime string) (*Preview, error) {
	return startPreview(data, mime, PreviewLifetime)
}
func (p *Preview) Close() {
	if p != nil && p.close != nil {
		p.close()
	}
}
func startPreview(data []byte, mime string, lifetime time.Duration) (*Preview, error) {
	var b *Bundle
	var err error
	switch {
	case mime == MIME:
		b, err = Open(data)
	case strings.EqualFold(strings.TrimSpace(strings.Split(mime, ";")[0]), "text/html"):
		b, err = single(data)
	default:
		return nil, errors.New("artifact is not an HTML demo")
	}
	if err != nil {
		return nil, err
	}
	select {
	case previewSlots <- struct{}{}:
	default:
		return nil, errors.New("too many active HTML previews")
	}
	release := func() { <-previewSlots }
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		release()
		return nil, err
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		listener.Close()
		release()
		return nil, err
	}
	token := hex.EncodeToString(secret[:])
	prefix := "/preview/" + token + "/"
	host := listener.Addr().String()
	var once sync.Once
	done := make(chan struct{})
	server := &http.Server{ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 6 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 20 * time.Second, MaxHeaderBytes: 16 << 10}
	closePreview := func() {
		once.Do(func() {
			close(done)
			_ = server.Close()
			_ = listener.Close()
			release()
		})
	}
	// Refuse other Host values (including DNS rebinding) and all non-read
	// methods. Never read or trust cookies, request headers or body.
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), serial=(), clipboard-read=(), clipboard-write=()")
		if r.Host != host || !strings.HasPrefix(r.URL.Path, prefix) {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		rel := strings.TrimPrefix(r.URL.Path, prefix)
		if rel == "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", wrapperPolicy)
			w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
			w.Header().Set("X-Frame-Options", "DENY")
			if r.Method == http.MethodGet {
				_ = wrapper.Execute(w, prefix+"asset/"+escapedAsset(b.Manifest.Entry))
			}
			return
		}
		if !strings.HasPrefix(rel, "asset/") {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(rel, "asset/")
		if !validAsset(name) {
			http.NotFound(w, r)
			return
		}
		data, ok := b.Assets[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", AssetMIME(name))
		w.Header().Set("Content-Security-Policy", sandboxPolicy)
		// Scripts/modules and local fetches from the opaque sandbox origin may
		// read only this random capability's validated, inert bytes.
		w.Header().Set("Access-Control-Allow-Origin", "null")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(data)
		}
	})
	if lifetime <= 0 {
		lifetime = PreviewLifetime
	}
	go func() {
		timer := time.NewTimer(lifetime)
		defer timer.Stop()
		select {
		case <-timer.C:
			closePreview()
		case <-done:
		}
	}()
	go func() { _ = server.Serve(listener); closePreview() }()
	return &Preview{URL: "http://" + host + prefix, close: closePreview}, nil
}
func escapedAsset(name string) string {
	parts := strings.Split(name, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}
