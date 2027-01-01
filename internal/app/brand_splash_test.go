package app

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestBrandSplashArtworkFitsWindow(tst *testing.T) {
	for _, viewport := range []ui.Rect{
		{W: 900, H: 600},
		{W: 1280, H: 820},
		{X: 40, Y: 20, W: 2200, H: 740},
		{W: 2048, H: 1200},
		{W: 3840, H: 2160},
		{W: 500, H: 350},
	} {
		dst := splashArtworkRect(viewport)
		if math.Abs(float64(dst.W/dst.H)-float64(brandSplashWidth)/brandSplashHeight) > 0.001 {
			tst.Fatalf("artwork distorted: %+v", dst)
		}
		if dst.W > brandSplashWidth*0.50+0.01 || dst.W > viewport.W+0.01 || dst.H > viewport.H+0.01 ||
			math.Abs(float64(dst.X+dst.W/2-viewport.X-viewport.W/2)) > 0.01 ||
			math.Abs(float64(dst.Y+dst.H/2-viewport.Y-viewport.H/2)) > 0.01 {
			tst.Fatalf("artwork is cropped or not centered: %+v in %+v", dst, viewport)
		}
	}
}

func TestBrandSplashRendersApprovedArtwork(tst *testing.T) {
	src, err := png.Decode(bytes.NewReader(brandSplashPNG))
	if err != nil {
		tst.Fatal(err)
	}
	if src.Bounds().Dx() != brandSplashWidth || src.Bounds().Dy() != brandSplashHeight {
		tst.Fatalf("unexpected source dimensions: %v", src.Bounds())
	}
	// Exercise the actual view and use reduced motion to compare the original
	// artwork, including the static accessibility alternative for the dots.
	tt := ui.NewTester(brandSplashView, 1280, 820)
	tt.SetReduceMotion(true)
	tt.Frame()
	label := t("正在启动本地 Daemon…", "Starting the local daemon…")
	if _, ok := tt.Find(label); !ok {
		tst.Fatalf("missing accessible brand splash: %q", label)
	}
	got := tt.Image()
	dst := splashArtworkRect(ui.Rect{W: float32(got.Bounds().Dx()), H: float32(got.Bounds().Dy())})
	for _, pos := range []image.Point{
		image.Pt(794, 260), // hat
		image.Pt(794, 480), // otter
		image.Pt(750, 810), // first loading dot
		image.Pt(794, 810), // second loading dot
		image.Pt(838, 810), // third loading dot
	} {
		x := int(dst.X + float32(pos.X)*dst.W/brandSplashWidth)
		y := int(dst.Y + float32(pos.Y)*dst.H/brandSplashHeight)
		want, actual := color.RGBAModel.Convert(src.At(pos.X, pos.Y)).(color.RGBA), got.RGBAAt(x, y)
		// Different rasterizers sample source texels slightly differently.
		if math.Abs(float64(want.R)-float64(actual.R)) > 35 ||
			math.Abs(float64(want.G)-float64(actual.G)) > 35 ||
			math.Abs(float64(want.B)-float64(actual.B)) > 35 {
			tst.Fatalf("artwork pixel at %v: got %v, want near %v", pos, actual, want)
		}
	}
	// The waves remain anchored to the window bottom, independent of the logo size.
	for _, pos := range []image.Point{image.Pt(100, 960), image.Pt(1400, 940)} {
		x := pos.X * got.Bounds().Dx() / brandSplashWidth
		y := pos.Y * got.Bounds().Dy() / brandSplashHeight
		want := color.RGBAModel.Convert(src.At(pos.X, pos.Y)).(color.RGBA)
		actual := got.RGBAAt(x, y)
		if math.Abs(float64(want.R)-float64(actual.R)) > 8 || math.Abs(float64(want.B)-float64(actual.B)) > 8 {
			tst.Fatalf("wave displaced at %v: got %v, want %v", pos, actual, want)
		}
	}
	if capture := os.Getenv("CODEBAY_BRAND_SPLASH_CAPTURE"); capture != "" {
		if err := os.WriteFile(capture, pngBytes(got), 0o644); err != nil {
			tst.Fatal(err)
		}
	}
	large := ui.NewTester(brandSplashView, 2048, 1200)
	large.SetReduceMotion(true)
	large.Frame()
	largeImage := large.Image()
	largeRect := splashArtworkRect(ui.Rect{W: 2048, H: 1200})
	if math.Abs(float64(largeRect.W-dst.W)) > 0.01 {
		tst.Fatal("brand artwork grew on the large window")
	}
	// The hat's former full-window position must now contain only sky.
	if pixel := largeImage.RGBAAt(1025, 315); pixel.R < 235 || pixel.B < 235 {
		tst.Fatalf("original artwork remains in the background: %v", pixel)
	}
	if capture := os.Getenv("CODEBAY_BRAND_SPLASH_LARGE_CAPTURE"); capture != "" {
		if err := os.WriteFile(capture, pngBytes(largeImage), 0o644); err != nil {
			tst.Fatal(err)
		}
	}
}

// The daemon can be ready before the first view is painted (already-running
// daemon). It must not bypass the 1.2 second visual hold.
func TestBrandSplashMinimumHoldWithReadyDaemon(tst *testing.T) {
	settingsTestHome(tst)
	state := New()
	state.Attach(nil)
	if !state.started || !state.daemonAvailable() {
		tst.Fatal("fixture did not initialize before rendering")
	}
	tt := ui.NewTester(state.View, 1280, 820)
	tt.SetReduceMotion(true)
	tt.Frame()
	label := t("正在启动本地 Daemon…", "Starting the local daemon…")
	if _, ok := tt.Find(label); !ok {
		tst.Fatal("ready daemon skipped the brand splash")
	}
	tt.Advance(time.Second)
	if _, ok := tt.Find(label); !ok {
		tst.Fatal("splash ended before the minimum hold")
	}
	tt.Advance(300 * time.Millisecond)
	if _, ok := tt.Find(label); ok {
		tst.Fatal("splash did not end after minimum hold")
	}
}

func TestBrandSplashSlowStartupAndFailure(tst *testing.T) {
	settingsTestHome(tst)
	state := New()
	state.PrepareBrandStartup()
	state.daemonStarting = true
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	label := t("正在启动本地 Daemon…", "Starting the local daemon…")
	tt.Advance(brandSplashMinDuration + 200*time.Millisecond)
	if state.brandSplashPending {
		tst.Fatal("minimum hold did not expire")
	}
	if _, ok := tt.Find(label); !ok {
		tst.Fatal("slow initialization must still show splash")
	}
	state.daemonStarting = false
	state.finishReload()
	tt.Frame()
	if _, ok := tt.Find(label); ok {
		tst.Fatal("slow initialization added another hold")
	}
}

func TestBrandSplashFailureBypassesMinimumHold(tst *testing.T) {
	settingsTestHome(tst)
	state := New()
	state.PrepareBrandStartup()
	state.daemonStarting = true
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	state.daemonStarting = false
	state.markDaemonUnavailable(errors.New("diagnostic"))
	tt.Frame()
	if state.brandSplashPending {
		tst.Fatal("failure did not cancel hold")
	}
	if _, ok := tt.Find(t("无法连接本地 Daemon", "Local daemon unavailable")); !ok {
		tst.Fatal("failure diagnostics hidden behind splash")
	}
}

func TestBrandSplashAnimatedDotsKeepTheirOwnColorsAndPositions(tst *testing.T) {
	src, err := png.Decode(bytes.NewReader(brandSplashPNG))
	if err != nil {
		tst.Fatal(err)
	}
	clean := brandSplashWithoutDots(src)
	for _, cx := range []int{750, 794, 838} {
		if got := clean.RGBAAt(cx, 810); got.R < 230 {
			tst.Fatalf("baked dot was not erased at %d: %v", cx, got)
		}
	}
	for _, pos := range []image.Point{image.Pt(794, 260), image.Pt(794, 480), image.Pt(100, 960)} {
		if clean.At(pos.X, pos.Y) != color.RGBAModel.Convert(src.At(pos.X, pos.Y)) {
			tst.Fatalf("approved artwork changed at %v", pos)
		}
	}
	for _, size := range []image.Point{image.Pt(900, 600), image.Pt(1280, 820), image.Pt(1800, 700), image.Pt(2048, 1200)} {
		tt := ui.NewTester(brandSplashView, float32(size.X), float32(size.Y))
		tt.Frame()
		dst := splashArtworkRect(ui.Rect{W: float32(size.X), H: float32(size.Y)})
		scale := dst.W / brandSplashWidth
		var first [3]color.RGBA
		changed := false
		for frame := range 7 {
			got := tt.Image()
			var shades [3]color.RGBA
			for i := range shades {
				cx := int(dst.X + (750+float32(i)*44)*scale)
				cy := int(dst.Y + 810.5*scale)
				shades[i] = got.RGBAAt(cx, cy)
			}
			if !(shades[0].R < shades[1].R && shades[1].R < shades[2].R) {
				tst.Fatalf("%v frame %d: the original dark-to-light order changed: %v", size, frame, shades)
			}
			if frame == 0 {
				first = shades
			} else if first != shades {
				changed = true
			}
			// No colored pixels may escape the three fixed circles. In
			// particular, no residual outline of the original dots survives.
			for y := int(dst.Y + 790*scale); y < int(dst.Y+831*scale); y++ {
				for x := int(dst.X + 730*scale); x < int(dst.X+857*scale); x++ {
					if got.RGBAAt(x, y).R >= 225 {
						continue
					}
					inside := false
					for i := range shades {
						cx := dst.X + (750+float32(i)*44)*scale
						cy := dst.Y + 810.5*scale
						if math.Hypot(float64(float32(x)+0.5-cx), float64(float32(y)+0.5-cy)) <= float64(11*scale)+1.5 {
							inside = true
						}
					}
					if !inside {
						tst.Fatalf("%v frame %d: stray colored pixel at %d,%d", size, frame, x, y)
					}
				}
			}
			tt.Advance(200 * time.Millisecond)
		}
		if !changed {
			tst.Fatalf("%v: loading dots were not animated", size)
		}
	}
}
