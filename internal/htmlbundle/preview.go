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
	"sync/atomic"
	"time"
)

const PreviewLifetime = 10 * time.Minute

var previewSlots = make(chan struct{}, 8)

const sandboxPolicy = "sandbox allow-scripts; default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; media-src 'self'; connect-src 'self'; object-src 'none'; frame-src 'none'; worker-src 'none'; form-action 'none'; base-uri 'none'; navigate-to 'none'"
const thumbnailPolicy = "sandbox; default-src 'none'; script-src 'none'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'none'; object-src 'none'; frame-src 'none'; worker-src 'none'; form-action 'none'; base-uri 'none'; navigate-to 'none'"

// Automatic script rendering uses a much narrower policy than an opened
// interactive demo: scripts can only consume the immutable local bundle,
// and none of the browser's network transports or child documents are needed.
const renderedThumbnailPolicy = "sandbox allow-scripts; default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'none'; media-src 'none'; object-src 'none'; frame-src 'none'; child-src 'none'; worker-src 'none'; form-action 'none'; base-uri 'none'; navigate-to 'none'; prefetch-src 'none'"
const wrapperPolicy = "default-src 'none'; frame-src 'self'; style-src 'unsafe-inline'; form-action 'none'; base-uri 'none'; object-src 'none'"

var wrapper = template.Must(template.New("preview").Parse(`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>CodeBay Preview</title><style>html,body,iframe{margin:0;width:100%;height:100%;border:0;display:block;background:#fff}</style></head><body><iframe title="HTML demo" sandbox="{{.Sandbox}}" {{if .Thumbnail}}tabindex="-1" style="pointer-events:none"{{end}} referrerpolicy="no-referrer" src="{{.URL}}"></iframe></body></html>`))

type Preview struct {
	URL string
	// ProxyURL is the same capability server, used as a non-forwarding HTTP
	// proxy by the isolated automatic rendering session.
	ProxyURL string
	close    func()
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

// StartThumbnailPreview exposes only static content; unlike an intentional
// interactive preview, automatic chat previews cannot run artifact scripts.
func StartThumbnailPreview(data []byte, mime string) (*Preview, error) {
	return startPreviewMode(data, mime, 30*time.Second, "static")
}

// StartRenderedThumbnailPreview prepares an automatic visual render, including
// inline/local JavaScript needed by single-file applications. Callers must
// pair this capability with an untrusted ephemeral non-forwarding-proxy
// browser session and deny other navigation. Unlike interactive previews,
// the HTTP handler cannot send anything to an external destination.
func StartRenderedThumbnailPreview(data []byte, mime string) (*Preview, error) {
	return startPreviewMode(data, mime, 25*time.Second, "rendered")
}

func (p *Preview) Close() {
	if p != nil && p.close != nil {
		p.close()
	}
}
func startPreview(data []byte, mime string, lifetime time.Duration) (*Preview, error) {
	return startPreviewMode(data, mime, lifetime, "")
}
func startPreviewMode(data []byte, mime string, lifetime time.Duration, mode string) (*Preview, error) {
	policy, sandbox := sandboxPolicy, "allow-scripts"
	switch mode {
	case "static":
		policy, sandbox = thumbnailPolicy, ""
	case "rendered":
		policy = renderedThumbnailPolicy
	}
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
	var requests atomic.Int64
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
		w.Header().Set("X-DNS-Prefetch-Control", "off")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), serial=(), clipboard-read=(), clipboard-write=()")
		// Proxied absolute-URI requests are served only when they point
		// to this local random capability, never redirected/forwarded.
		if r.Host != host || (r.URL.IsAbs() && (r.URL.Scheme != "http" || r.URL.Host != host)) || !strings.HasPrefix(r.URL.Path, prefix) {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if mode != "" && requests.Add(1) > 512 {
			http.Error(w, "thumbnail request limit", http.StatusTooManyRequests)
			return
		}
		rel := strings.TrimPrefix(r.URL.Path, prefix)
		if rel == "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", wrapperPolicy)
			w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
			w.Header().Set("X-Frame-Options", "DENY")
			if r.Method == http.MethodGet {
				_ = wrapper.Execute(w, struct {
					URL, Sandbox string
					Thumbnail    bool
				}{prefix + "asset/" + escapedAsset(b.Manifest.Entry), sandbox, mode != ""})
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
		w.Header().Set("Content-Security-Policy", policy)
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
	return &Preview{URL: "http://" + host + prefix, ProxyURL: "http://" + host, close: closePreview}, nil
}
func escapedAsset(name string) string {
	parts := strings.Split(name, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}
