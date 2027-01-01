package app

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The approved landscape artwork includes the exact wordmark, slogan, otter
// and waves. Keep the master intact and replace the baked dots at render time.
//
//go:embed assets/brand-splash.png
var brandSplashPNG []byte

type splashLayers struct {
	backdrop, foreground *ui.Bitmap
}

var brandSplashArt = sync.OnceValue(func() splashLayers {
	src, err := png.Decode(bytes.NewReader(brandSplashPNG))
	if err != nil {
		return splashLayers{}
	}
	backdrop, foreground := splitBrandSplash(brandSplashWithoutDots(src))
	return splashLayers{ui.NewBitmap(backdrop), ui.NewBitmap(foreground)}
})

// Clear the baked-in progress dots only. Interpolate the empty sky from
// immediately above and below their bounding box, preserving every other
// pixel of the original approved artwork. The UI draws all three dots once.
func brandSplashWithoutDots(src image.Image) *image.RGBA {
	clean := image.NewRGBA(src.Bounds())
	draw.Draw(clean, clean.Bounds(), src, src.Bounds().Min, draw.Src)
	for x := 730; x < 857; x++ {
		top, bottom := clean.RGBAAt(x, 789), clean.RGBAAt(x, 831)
		for y := 790; y < 831; y++ {
			fraction := float64(y-789) / 42
			lerp := func(a, b uint8) uint8 {
				return uint8(math.Round(float64(a)*(1-fraction) + float64(b)*fraction))
			}
			clean.SetRGBA(x, y, color.RGBA{R: lerp(top.R, bottom.R), G: lerp(top.G, bottom.G), B: lerp(top.B, bottom.B), A: 255})
		}
	}
	return clean
}

// The original full-window artwork bakes the mascot and lettering into the
// sky. Separate the central design from the background once, preserving its
// soft shadow and the original bottom waves. A color-difference matte avoids
// a visible rectangular patch when the foreground is scaled independently.
func splitBrandSplash(src *image.RGBA) (*image.RGBA, *image.RGBA) {
	backdrop := image.NewRGBA(src.Bounds())
	draw.Draw(backdrop, backdrop.Bounds(), src, src.Bounds().Min, draw.Src)
	foreground := image.NewRGBA(src.Bounds())
	// All brand elements lie within this region; the surrounding sky is
	// sampled at each row. Keep the original wave area untouched.
	const left, right, top, bottom = 390, 1200, 120, 840
	for y := top; y < bottom; y++ {
		l, r := src.RGBAAt(left, y), src.RGBAAt(right, y)
		for x := left + 1; x < right; x++ {
			f := float64(x-left) / (right - left)
			lerp := func(a, b uint8) uint8 {
				return uint8(math.Round(float64(a)*(1-f) + float64(b)*f))
			}
			bg := color.RGBA{R: lerp(l.R, r.R), G: lerp(l.G, r.G), B: lerp(l.B, r.B), A: 255}
			backdrop.SetRGBA(x, y, bg)
			c := src.RGBAAt(x, y)
			delta := max(math.Abs(float64(c.R)-float64(bg.R)), math.Abs(float64(c.G)-float64(bg.G)), math.Abs(float64(c.B)-float64(bg.B)))
			// Ignore tiny sky variations and retain the shadow's soft edges.
			alpha := min(1.0, max(0.0, (delta-2)/18))
			if alpha == 0 {
				continue
			}
			// RGBA channels are premultiplied: remove the estimated original
			// sky contribution so translucent shadow pixels composite cleanly.
			channel := func(v, b uint8) uint8 {
				return uint8(math.Round(min(255*alpha, max(0, float64(v)-float64(b)*(1-alpha)))))
			}
			foreground.SetRGBA(x, y, color.RGBA{R: channel(c.R, bg.R), G: channel(c.G, bg.G), B: channel(c.B, bg.B), A: uint8(math.Round(255 * alpha))})
		}
	}
	return backdrop, foreground
}

const (
	brandSplashWidth       = 1586
	brandSplashHeight      = 992
	brandSplashMinDuration = 1200 * time.Millisecond
	brandSplashMaxScale    = 0.50
)

// PrepareBrandStartup is called before the desktop window is created and
// by Attach for other entry points. Even an already-running daemon gets one
// branded launch frame; ordinary reconnects and workspace mounts do not.
func (a *App) PrepareBrandStartup() {
	if !a.started && !a.daemonUnavailable && a.brandSplashDeadline.IsZero() {
		a.brandSplashPending = true
	}
}

func (a *App) showBrandSplash() bool {
	return !a.daemonUnavailable && (a.brandSplashPending || (a.daemonStarting && !a.started))
}

func (a *App) startupSplashView() {
	brandSplashView()
	if !a.brandSplashPending {
		return
	}
	// Keep the actual initialization path untouched. The first frame starts
	// a UI-only hold; the deadline survives any theme/workspace remount.
	// Slow initialization keeps showing the splash until ready, without
	// imposing a second delay. Failure diagnostics take priority.
	ui.OnFrame(func(f ui.Frame) bool {
		if !a.brandSplashPending || a.daemonUnavailable {
			return false
		}
		if a.brandSplashDeadline.IsZero() {
			a.brandSplashDeadline = f.Now.Add(brandSplashMinDuration)
		}
		if f.Now.Before(a.brandSplashDeadline) {
			return true
		}
		a.brandSplashPending = false
		a.refreshModel()
		return false
	})
}

func brandSplashView() {
	ui.Column().Key("codebay-brand-splash").
		Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(hex(0xF8F6F6))).
		Role(ui.RoleProgress).Label(t("正在启动本地 Daemon…", "Starting the local daemon…")).
		Draw(drawBrandSplash).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(topBarHeight), s.NoShrink(true)).DragWindow()
	})
}

// splashArtworkRect maps the approved foreground artwork to logical pixels.
// The composition shrinks for small windows but stops growing at desktop size.
func splashArtworkRect(r ui.Rect) ui.Rect {
	scale := min(brandSplashMaxScale, r.W/brandSplashWidth*0.78, r.H/brandSplashHeight*0.78)
	w, h := brandSplashWidth*scale, brandSplashHeight*scale
	return ui.Rect{X: r.X + (r.W-w)/2, Y: r.Y + (r.H-h)/2, W: w, H: h}
}

func drawBrandSplash(p *ui.Painter, r ui.Rect) {
	layers := brandSplashArt()
	if layers.backdrop == nil || r.W <= 0 || r.H <= 0 {
		return
	}
	// The sky and waves fill the window, while the mascot, wordmark, slogan
	// and the three loading dots use the same capped, aspect-preserving scale.
	p.Image(layers.backdrop, r, ui.FillBox)
	dst := splashArtworkRect(r)
	p.Image(layers.foreground, dst, ui.FillBox)
	// The three approved blue shades never exchange places. Each dot
	// breathes slightly toward the sky color with a smooth phase offset.
	// Draw only one layer, at the source artwork's exact centers and radius.
	colors := [...]s.Color{hex(0x0E2B63), hex(0x6C9ED5), hex(0xCADFFC)}
	phase := float64(p.Now().UnixMilli()%1200) / 1200
	scale := dst.W / brandSplashWidth
	radius := 11 * scale
	for i, base := range colors {
		cx := dst.X + (750+float32(i)*44)*scale
		cy := dst.Y + 810.5*scale
		ink := base
		if !p.ReduceMotion() {
			fade := float32((1 - math.Cos(2*math.Pi*(phase-float64(i)/3))) * 0.09)
			ink = mixColor(base, hex(0xF1F5FB), fade)
		}
		p.Fill(ui.Rect{X: cx - radius, Y: cy - radius, W: 2 * radius, H: 2 * radius}, ink, radius)
	}
	if !p.ReduceMotion() {
		p.RepaintAfter(time.Second / 30)
	}
}
