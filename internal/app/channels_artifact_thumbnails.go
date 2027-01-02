package app

import (
	"bytes"
	"image"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/htmlbundle"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	artifactThumbCacheLimit = 32
	artifactThumbWorkers    = 2
	artifactThumbMaxPixels  = 12_000_000
)

type artifactThumbnailCache struct {
	items  map[string]*artifactThumbnail
	active int
	clock  uint64
}

type artifactThumbnail struct {
	refs        int
	last        uint64
	rev         uint64
	phase       string // queued, fetching, rendering, ready, unavailable
	src         ui.ImageSource
	web         *mygo.WebView
	preview     *htmlbundle.Preview
	loadStarted bool
	retryAfter  time.Time
}

func (c *artifactThumbnailCache) acquire(key string) *artifactThumbnail {
	if c.items == nil {
		c.items = map[string]*artifactThumbnail{}
	}
	c.clock++
	e := c.items[key]
	if e == nil {
		if len(c.items) >= artifactThumbCacheLimit {
			var oldest string
			for k, v := range c.items {
				if v.refs == 0 && (v.phase == "ready" || v.phase == "unavailable") &&
					(oldest == "" || v.last < c.items[oldest].last) {
					oldest = k
				}
			}
			if oldest == "" {
				return nil
			}
			delete(c.items, oldest)
		}
		e = &artifactThumbnail{phase: "queued"}
		c.items[key] = e
	}
	// A failed read or capture must not poison an immutable artifact for
	// the entire session. Retry only when its row is revisited after a
	// cooldown, rather than looping on a permanently unsupported page.
	if e.refs == 0 && e.phase == "unavailable" && !time.Now().Before(e.retryAfter) {
		e.phase, e.loadStarted = "queued", false
		e.rev++
	}
	e.refs++
	e.last = c.clock
	return e
}

func (e *artifactThumbnail) closeWeb() {
	if e.web != nil {
		e.web.Destroy()
		e.web = nil
	}
	if e.preview != nil {
		e.preview.Close()
		e.preview = nil
	}
}

func (c *artifactThumbnailCache) release(key string, e *artifactThumbnail) {
	e.refs--
	if e.refs != 0 || c.items[key] != e {
		return
	}
	switch e.phase {
	case "queued":
		delete(c.items, key)
	case "fetching":
		// Keep the outstanding request addressable if the row reconciles
		// before the RPC finishes; do not issue one request per render.
		return
	case "rendering":
		e.closeWeb()
		c.active--
		delete(c.items, key)
	}
}

func (c *artifactThumbnailCache) finish(e *artifactThumbnail, src ui.ImageSource) {
	e.closeWeb()
	c.active--
	e.src = src
	e.phase = "unavailable"
	e.retryAfter = time.Now().Add(30 * time.Second)
	if src != nil {
		e.phase = "ready"
	}
	e.rev++
}

// Never decode an unbounded raster allocation. SVG parsing uses MyGo's
// inert native vector parser, not a document or browser execution context.
func decodeArtifactThumbnail(data []byte, svg bool) ui.ImageSource {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err == nil {
		if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > artifactThumbMaxPixels {
			return nil
		}
		b, err := ui.DecodeBitmapScaled(data, 720)
		if err == nil {
			return b
		}
		return nil
	}
	if svg {
		if src, err := ui.ParseSVG(data); err == nil {
			w, h := ui.ImageSize(src)
			if w > 0 && h > 0 && w <= 8192 && h <= 8192 {
				return src
			}
		}
	}
	return nil
}

// The HTTP proxy blocks web networking outside the exact local preview
// capability. WebRTC UDP is not proxied by all browser engines; disable it at
// document start in every frame too. CSP/opaque iframe sandbox independently
// prohibits connections, nested documents, worker scripts and form submission.
// The transient renderer also cannot open windows or call any app bridge.
const artifactThumbnailPreload = `(() => {
  const lock = (obj, name, value) => {
    try { Object.defineProperty(obj, name, {value, configurable:false, writable:false}); } catch (_) {}
  };
  for (const name of ['RTCPeerConnection','webkitRTCPeerConnection','mozRTCPeerConnection',
      'RTCDataChannel','WebSocket','WebTransport','EventSource','XMLHttpRequest',
      'Worker','SharedWorker','BroadcastChannel','open','print','alert','confirm','prompt']) {
    lock(window, name, undefined);
  }
  lock(window, 'fetch', () => Promise.reject(new Error('Offline artifact preview')));
  lock(navigator, 'sendBeacon', () => false);
  lock(navigator, 'serviceWorker', undefined);
  lock(navigator, 'mediaDevices', undefined);
})();`

func newThumbnailWebView(win *mygo.Window, preview *htmlbundle.Preview) (*mygo.WebView, error) {
	// Never fall back to an ordinary network-enabled session when the platform
	// doesn't expose the proxy facility.
	session, err := mygo.NewSessionWithOptions(mygo.SessionOptions{Ephemeral: true, Proxy: &mygo.SessionProxyConfig{HTTPProxy: preview.ProxyURL}})
	if err != nil {
		return nil, err
	}
	web, err := win.NewWebView(mygo.WebViewOptions{Page: mygo.PageOptions{
		Untrusted: true, DevTools: mygo.DevToolsDisabled, Session: session,
		PreloadScript: artifactThumbnailPreload, PreloadAllFrames: true,
		ZoomFactor: 0.46,
	}})
	if err != nil {
		return nil, err
	}
	web.Page().OnWillNavigate(func(ev *mygo.NavigateEvent) {
		if !strings.HasPrefix(ev.URL, preview.URL) {
			ev.PreventDefault()
		}
	})
	web.Page().OnWillDownload(func(ev *mygo.DownloadEvent) { ev.PreventDefault() })
	web.Page().SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
	web.Page().SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
	return web, nil
}

// A wrapper can finish navigation before the document's app renders. Never
// cache a uniformly blank native capture as a successful visual preview.
func nonBlankArtifactCapture(data []byte) bool {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > artifactThumbMaxPixels {
		return false
	}
	im, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return false
	}
	b := im.Bounds()
	r0, g0, b0, _ := im.At(b.Min.X, b.Min.Y).RGBA()
	different := 0
	for row := 0; row < 24; row++ {
		for col := 0; col < 32; col++ {
			r, g, bl, _ := im.At(b.Min.X+col*(b.Dx()-1)/31, b.Min.Y+row*(b.Dy()-1)/23).RGBA()
			if absChannelDifference(r, r0) > 12 || absChannelDifference(g, g0) > 12 || absChannelDifference(bl, b0) > 12 {
				different++
				if different >= 4 {
					return true
				}
			}
		}
	}
	return false
}
func absChannelDifference(a, b uint32) uint32 {
	if a < b {
		a, b = b, a
	}
	return (a - b) >> 8
}
