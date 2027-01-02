package app

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/egoist/mygo/ui"
)

// noisePicture fills a picture with pseudo-random pixels so encode sizes are
// realistic: a solid colour would compress to nothing in any format.
func noisePicture(w, h int) *image.RGBA {
	p := image.NewRGBA(image.Rect(0, 0, w, h))
	seed := uint32(12345)
	for i := 0; i < len(p.Pix); i++ {
		seed = seed*1664525 + 1013904223
		p.Pix[i] = byte(seed >> 24)
	}
	return p
}

// TestCompressImageShrinksBigPictures pins the wire-size fix: an oversized
// screenshot is downscaled to maxImageSide and re-encoded JPEG, a small JPEG
// and an animation ride untouched.
func TestCompressImageShrinksBigPictures(t *testing.T) {
	var big bytes.Buffer
	if err := png.Encode(&big, noisePicture(2000, 100)); err != nil {
		t.Fatal(err)
	}
	data, mime := compressImage(big.Bytes(), "image/png")
	if mime != "image/jpeg" {
		t.Fatalf("big png kept mime %q", mime)
	}
	out, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if w, h := out.Bounds().Dx(), out.Bounds().Dy(); w != 1568 || h != 78 {
		t.Fatalf("shrunk to %dx%d, want 1568x78", w, h)
	}
	if len(data) >= big.Len() {
		t.Fatalf("compressed %d bytes vs original %d", len(data), big.Len())
	}

	var small bytes.Buffer
	if err := jpeg.Encode(&small, noisePicture(10, 10), nil); err != nil {
		t.Fatal(err)
	}
	if got, gm := compressImage(small.Bytes(), "image/jpeg"); gm != "image/jpeg" || !bytes.Equal(got, small.Bytes()) {
		t.Fatal("a small jpeg was re-encoded")
	}
	gif := []byte("GIF89a not really an animation")
	if got, gm := compressImage(gif, "image/gif"); gm != "image/gif" || !bytes.Equal(got, gif) {
		t.Fatal("an animation was re-encoded")
	}
}

// TestPreviewAttachmentDataOpensLightbox pins the popup preview: clicking a
// picture arms the modal with a decoded source, and the modal stays open
// across frames until dismissed.
func TestPreviewAttachmentDataOpensLightbox(t *testing.T) {
	a := &App{palette: Light()}
	a.previewAttachmentData("shot.png", png1x1, "image/png")
	if !a.imagePreviewOpen || a.imagePreviewSrc == nil {
		t.Fatal("clicking a picture did not arm the lightbox")
	}
	tt := ui.NewTester(func() { a.imagePreviewDialog() }, 800, 600)
	tt.Frame()
	if !a.imagePreviewOpen || a.imagePreviewSrc == nil {
		t.Fatal("the lightbox dismissed itself on its first frame")
	}
}

// TestImagePreviewFitsInsidePanelAndWindow verifies that a wide screenshot
// stays completely contained within its lightbox panel and window bounds,
// adapts to window resizes, and closes cleanly via its close button.
func TestImagePreviewFitsInsidePanelAndWindow(t *testing.T) {
	var raw bytes.Buffer
	if err := png.Encode(&raw, noisePicture(1400, 900)); err != nil {
		t.Fatal(err)
	}
	a := &App{palette: Light()}
	a.previewAttachmentData("粘贴的图片", base64.StdEncoding.EncodeToString(raw.Bytes()), "image/png")
	if !a.imagePreviewOpen || a.imagePreviewSrc == nil {
		t.Fatal("preview did not open")
	}
	tt := ui.NewTester(func() { a.imagePreviewDialog() }, 1000, 700)
	tt.Frame()

	assertContained := func(winW, winH float32) {
		t.Helper()
		panelRect, ok := tt.Find(tLabel("图片预览弹窗", "Image preview dialog"))
		if !ok {
			t.Fatalf("preview panel not found; texts=%v", tt.Texts())
		}
		imgRect, ok := tt.Find(tLabel("预览图片", "Preview image"))
		if !ok {
			t.Fatalf("preview image not found; texts=%v", tt.Texts())
		}
		if imgRect.W <= 0 || imgRect.H <= 0 {
			t.Fatalf("preview image has empty bounds: %+v", imgRect)
		}
		if imgRect.X < panelRect.X-0.5 || imgRect.Y < panelRect.Y-0.5 ||
			imgRect.X+imgRect.W > panelRect.X+panelRect.W+0.5 ||
			imgRect.Y+imgRect.H > panelRect.Y+panelRect.H+0.5 {
			t.Fatalf("image overflows panel: img=%+v panel=%+v", imgRect, panelRect)
		}
		if panelRect.X < -0.5 || panelRect.Y < -0.5 ||
			panelRect.X+panelRect.W > winW+0.5 ||
			panelRect.Y+panelRect.H > winH+0.5 {
			t.Fatalf("panel overflows window %.0fx%.0f: panel=%+v", winW, winH, panelRect)
		}
	}

	assertContained(1000, 700)
	tt.Resize(640, 460)
	tt.Frame()
	assertContained(640, 460)

	if err := tt.Click(tLabel("关闭", "Close")); err != nil {
		t.Fatalf("click close: %v", err)
	}
	tt.Frame()
	if a.imagePreviewOpen || a.imagePreviewSrc != nil {
		t.Fatalf("preview stayed open after close: open=%v src=%v", a.imagePreviewOpen, a.imagePreviewSrc)
	}
}

func tLabel(zh, en string) string { return t(zh, en) }

// The checkpoint viewer keeps its specialist diff content while using the
// same desktop title/close band as other dialogs, independently of window size.
func TestAgentTurnDiffDialogFamily(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		tst.Run(themeLabel(dark), func(tst *testing.T) {
			settingsTestHome(tst)
			a := New()
			a.palette = PaletteFor("", dark)
			tab := &Tab{ID: "fixture-turn", agentTurnDiffOpen: true, agentTurnDiffTitle: "Example change",
				agentTurnDiffPatch: "diff --git a/example.go b/example.go\n@@ -1 +1 @@\n-old\n+new"}
			tt := ui.NewTester(func() { a.agentTurnDiffModal(tab) }, 1120, 760)
			tt.SetDark(dark)
			check := func(w, h float32) {
				tst.Helper()
				tt.Frame()
				title, ok := tt.Find(tLabel("本轮快照 Diff", "Turn checkpoint diff"))
				closeR, closeOK := tt.Find(tLabel("关闭", "Close"))
				_, copyOK := tt.Find(tLabel("复制 Patch", "Copy patch"))
				if !ok || !closeOK || !copyOK || closeR.Y > title.Y+30 || closeR.X+closeR.W > w-10 || closeR.Y+closeR.H > h-10 ||
					!tt.HasText("+new") || !tt.HasText("-old") {
					tst.Fatalf("checkpoint viewer layout or data missing: %v / %v / %v", title, closeR, tt.Texts())
				}
			}
			check(1120, 760)
			tt.Resize(580, 460)
			check(580, 460)
			if err := tt.Click(tLabel("关闭", "Close")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if tab.agentTurnDiffOpen {
				tst.Fatal("close did not dismiss checkpoint viewer")
			}
		})
	}
}
