package app

import (
	"bytes"
	_ "embed"
	"image"
	"image/draw"
	"image/png"
	"math"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The same transparent captain illustration is used in the desktop icon.
// Wordmark, slogan and breathing dots are native UI, never scaled raster text.
//
//go:embed assets/brand-captain.png
var brandCaptainPNG []byte

var brandCaptainArt = sync.OnceValue(func() *ui.Bitmap {
	src, err := png.Decode(bytes.NewReader(brandCaptainPNG))
	if err != nil {
		return nil
	}
	// Trim transparent padding without changing the approved artwork.
	bounds := src.Bounds()
	minX, minY, maxX, maxY := bounds.Max.X, bounds.Max.Y, bounds.Min.X, bounds.Min.Y
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			_, _, _, a := src.At(x, y).RGBA()
			if a != 0 {
				minX = min(minX, x)
				minY = min(minY, y)
				maxX = max(maxX, x+1)
				maxY = max(maxY, y+1)
			}
		}
	}
	if maxX <= minX || maxY <= minY {
		return nil
	}
	clip := image.Rect(minX, minY, maxX, maxY)
	out := image.NewRGBA(image.Rect(0, 0, clip.Dx(), clip.Dy()))
	draw.Draw(out, out.Bounds(), src, clip.Min, draw.Src)
	return ui.NewBitmap(out)
})

const brandSplashMinDuration = 1200 * time.Millisecond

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
	brandSplashViewFor(a.palette)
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

func brandSplashView() { brandSplashViewFor(Light()) }

func brandSplashViewFor(p Palette) {
	bg, ink, muted := hex(0xF8F8F6), hex(0x30332F), hex(0x737A73)
	if p.Dark {
		bg, ink, muted = hex(0x191919), hex(0xE8E8E5), hex(0xA4A6A0)
	}
	ui.Column().Key("codebay-brand-splash").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(bg), s.Align(s.Center), s.Justify(s.Center)).
		Role(ui.RoleProgress).Label(t("正在启动本地 Daemon…", "Starting the local daemon…")).
		Draw(func(canvas *ui.Painter, r ui.Rect) {
			wave := hexaAlpha(hex(0x699682), .15)
			if p.Dark {
				wave = hexaAlpha(hex(0x779C8D), .16)
			}
			for i := 0; i < 3; i++ {
				y := r.Y + r.H - 48 + float32(i)*12
				path := new(ui.Path).MoveTo(r.X, y).CubeTo(r.X+r.W*.16, y-42, r.X+r.W*.29, y+2, r.X+r.W*.45, y+22).CubeTo(r.X+r.W*.62, y+42, r.X+r.W*.73, y-26, r.X+r.W*.88, y-12).CubeTo(r.X+r.W*.94, y-8, r.X+r.W*.98, y-4, r.X+r.W, y-2)
				canvas.StrokePath(path, 1, wave)
			}
		}).Children(func() {
		ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Height(topBarHeight)).DragWindow()
		ui.Column().Key("brand-splash-composition").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Margin(0, 0, 36, 0)).Children(func() {
			if art := brandCaptainArt(); art != nil {
				ui.Image(art).Key("brand-splash-captain").Style(s.Width(152), s.Height(146), s.Margin(0, 0, 12, 0), s.NoShrink(true))
			}
			ui.Text("CodeBay").Style(s.FontSize(30), s.FontWeight(650), s.LetterSpacing(-1.2), s.TextColor(ink))
			ui.Text("You’re the captain. AI is your crew.").Style(s.FontSize(13.5), s.TextColor(muted), s.TextAlign(s.Center))
			ui.Box().Style(s.Height(13))
			ui.Box().Key("brand-splash-dots").Style(s.Width(34), s.Height(12)).Draw(func(canvas *ui.Painter, r ui.Rect) { drawSplashDots(canvas, r, bg, p.Dark) })
		})
	})
}

func splashDotColors(dark bool) [3]s.Color {
	if dark {
		return [3]s.Color{hex(0xB4D6C5), hex(0x87A99A), hex(0x537064)}
	}
	return [3]s.Color{hex(0x598D79), hex(0x89AFA0), hex(0xC5D6CE)}
}

func drawSplashDots(p *ui.Painter, r ui.Rect, bg s.Color, dark bool) {
	phase := float64(p.Now().UnixMilli()%1200) / 1200
	for i, base := range splashDotColors(dark) {
		ink := base
		if !p.ReduceMotion() {
			fade := float32((1 - math.Cos(2*math.Pi*(phase-float64(i)/3))) * .065)
			ink = mixColor(base, bg, fade)
		}
		p.Fill(ui.Rect{X: r.X + 2 + float32(i)*12, Y: r.Y + 3, W: 6, H: 6}, ink, 3)
	}
	if !p.ReduceMotion() {
		p.RepaintAfter(time.Second / 30)
	}
}
