package app

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/egoist/mygo/ui"
)

func TestArtifactThumbnailEligibilityAndCache(t *testing.T) {
	f := channels.Artifact{ID: 5, Message: 8, Version: 2, Digest: "abc", Name: "example.html", Mime: "text/html", Size: 40}
	if !artifactThumbnailEligible(f) {
		t.Fatal("replicated exact HTML not eligible")
	}
	f.SourceOnly = true
	if artifactThumbnailEligible(f) {
		t.Fatal("remote source-only content auto-fetched")
	}
	f.SourceOnly = false
	f.Version = 0
	if artifactThumbnailEligible(f) {
		t.Fatal("unversioned content auto-fetched")
	}
	f.Version = 2
	f.Size = channels.MaxReplicatedArtifact + 1
	if artifactThumbnailEligible(f) {
		t.Fatal("oversized content auto-fetched")
	}
	f.Size = 40
	f.Name, f.Mime = "example.zip", "application/zip"
	if artifactThumbnailEligible(f) {
		t.Fatal("nonvisual ZIP eligible")
	}

	var c artifactThumbnailCache
	first := c.acquire("exact")
	first.phase = "fetching"
	c.active = 1
	c.release("exact", first)
	if c.acquire("exact") != first || c.active != 1 {
		t.Fatal("row reconciliation repeated an outstanding fetch")
	}
	c.finish(first, nil)
	c.release("exact", first)
	if c.acquire("exact").phase != "unavailable" {
		t.Fatal("retry did not respect cooldown")
	}
	c.release("exact", first)
	first.retryAfter = time.Now().Add(-time.Second)
	if c.acquire("exact").phase != "queued" {
		t.Fatal("failed thumbnail never retried on revisit")
	}
	first.phase = "unavailable"
	c.release("exact", first)
	for i := range artifactThumbCacheLimit + 3 {
		key := fmt.Sprint(i)
		e := c.acquire(key)
		if e == nil {
			t.Fatal("failed to evict inactive cache")
		}
		e.phase = "ready"
		c.release(key, e)
	}
	if len(c.items) != artifactThumbCacheLimit || c.active != 0 {
		t.Fatal("cache limit or worker count incorrect")
	}
}

func TestArtifactThumbnailRealImage(t *testing.T) {
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 1000, 400))); err != nil {
		t.Fatal(err)
	}
	src := decodeArtifactThumbnail(raw.Bytes(), false)
	if src == nil {
		t.Fatal("real PNG preview failed")
	}
	w, h := ui.ImageSize(src)
	if w != 720 || h != 288 {
		t.Fatalf("unexpected scaled thumbnail %.0fx%.0f", w, h)
	}
	src = decodeArtifactThumbnail([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="64" height="32"><rect width="64" height="32" fill="#abcdef"/></svg>`), true)
	if src == nil {
		t.Fatal("real SVG preview failed")
	}
	if decodeArtifactThumbnail([]byte("not an image"), false) != nil {
		t.Fatal("invalid bytes previewed")
	}
}

func TestBlankArtifactCaptureDoesNotBecomeReady(t *testing.T) {
	im := image.NewRGBA(image.Rect(0, 0, 400, 170))
	draw.Draw(im, im.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	var raw bytes.Buffer
	if err := png.Encode(&raw, im); err != nil {
		t.Fatal(err)
	}
	if nonBlankArtifactCapture(raw.Bytes()) {
		t.Fatal("uniform white thumbnail cached as valid")
	}
	draw.Draw(im, image.Rect(20, 20, 360, 130), image.NewUniform(color.RGBA{R: 56, G: 140, B: 90, A: 255}), image.Point{}, draw.Src)
	raw.Reset()
	if err := png.Encode(&raw, im); err != nil {
		t.Fatal(err)
	}
	if !nonBlankArtifactCapture(raw.Bytes()) {
		t.Fatal("actual visual preview rejected")
	}
	if nonBlankArtifactCapture([]byte("invalid PNG")) {
		t.Fatal("invalid capture accepted")
	}
}
