package app

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestBrandSplashArtworkFitsWindow(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, size := range []image.Point{image.Pt(900, 600), image.Pt(1280, 820), image.Pt(1440, 840), image.Pt(2048, 1200), image.Pt(500, 350)} {
			p := Light()
			if dark {
				p = Dark()
			}
			tt := ui.NewTester(func() { brandSplashViewFor(p) }, float32(size.X), float32(size.Y))
			tt.SetReduceMotion(true)
			tt.Frame()
			if !tt.HasText("CodeBay") || !tt.HasText("You’re the captain. AI is your crew.") {
				tst.Fatal("native brand text missing")
			}
			img := tt.Image()
			px := img.RGBAAt(5, 5)
			if dark && px.R > 45 || !dark && px.R < 230 {
				tst.Fatalf("wrong theme: %v", px)
			}
			// Keep the central brand within a fixed-sized area across window sizes.
			var colored int
			for y := size.Y/2 - 120; y < size.Y/2+65; y++ {
				for x := size.X/2 - 85; x < size.X/2+85; x++ {
					c := img.RGBAAt(x, y)
					if int(c.R) > int(c.B)+45 && int(c.R) > int(c.G)+20 {
						colored++
					}
				}
			}
			if colored < 1000 || colored > 18000 {
				tst.Fatalf("captain missing or oversized: %d (%v)", colored, size)
			}
			if size.X == 1440 {
				if file := os.Getenv("CODEBAY_BRAND_SPLASH_CAPTURE"); file != "" {
					if dark {
						file += "-dark.png"
					}
					if err := os.WriteFile(file, pngBytes(img), 0o644); err != nil {
						tst.Fatal(err)
					}
				}
			}
		}
	}
}

func TestBrandSplashRendersApprovedArtwork(tst *testing.T) {
	src, err := png.Decode(bytes.NewReader(brandCaptainPNG))
	if err != nil {
		tst.Fatal(err)
	}
	if src.Bounds().Dx() != 1024 || src.Bounds().Dy() != 1024 || brandCaptainArt() == nil {
		tst.Fatal("captain source missing")
	}
	_, _, _, alpha := src.At(0, 0).RGBA()
	if alpha != 0 {
		tst.Fatal("captain background is not transparent")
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
	for _, dark := range []bool{false, true} {
		p := Light()
		if dark {
			p = Dark()
		}
		tt := ui.NewTester(func() { brandSplashViewFor(p) }, 1280, 820)
		tt.SetReduceMotion(true)
		tt.Frame()
		static := tt.Image()
		tt.Advance(300 * time.Millisecond)
		if !bytes.Equal(static.Pix, tt.Image().Pix) {
			tst.Fatal("reduced motion splash changed")
		}
		tt.SetReduceMotion(false)
		tt.Frame()
		first := tt.Image()
		tt.Advance(350 * time.Millisecond)
		if bytes.Equal(first.Pix, tt.Image().Pix) {
			tst.Fatal("animated dots did not breathe")
		}
	}
}
