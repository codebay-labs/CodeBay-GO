package app

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/projects"
)

// TestImagePreviewLoads proves the reader decodes a picture off the main thread
// and stores it for the next frame.
func TestImagePreviewLoads(t *testing.T) {
	dir := t.TempDir()
	file, err := os.Create(filepath.Join(dir, "shot.png"))
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(file, img); err != nil {
		t.Fatal(err)
	}
	file.Close()

	a := &App{
		activeProject: "p1",
		projectList:   []projects.Project{{ID: "p1", Name: "p", Path: dir}},
		panels:        map[string]*panelData{},
	}
	a.openPreview("p1", "shot.png")

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if a.previewImage != nil {
			return
		}
		if a.previewErr != "" {
			t.Fatalf("preview error: %s", a.previewErr)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("image never decoded")
}
