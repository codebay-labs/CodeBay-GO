package app

import (
	"bytes"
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
	tt := ui.NewTester(func(c *ui.Context) { a.imagePreviewDialog(c) }, 800, 600)
	tt.Frame()
	if !a.imagePreviewOpen || a.imagePreviewSrc == nil {
		t.Fatal("the lightbox dismissed itself on its first frame")
	}
}
