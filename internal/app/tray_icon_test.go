package app

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image/png"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/egoist/mygo/ui"
)

// TestTrayAgentIconRenders proves the tray can draw an agent's mark into the
// 16pt box a menu item shows, which the menu needs before it opens.
func TestTrayAgentIconRenders(t *testing.T) {
	for _, kind := range []string{"claudeCode", "codex", "openCode", "deepSeek", "antigravity", "omp"} {
		if icon := trayAgentIcon(kind); icon == nil {
			t.Fatalf("no tray icon for %s", kind)
		}
	}
	if trayAgentIcon("") != nil {
		t.Fatal("an empty kind should have no icon")
	}
}

// TestTrayIconIsTransparent proves the mark carries an alpha channel: a menu
// draws it over its own background, so an opaque plate would show as a box.
func TestTrayIconIsTransparent(t *testing.T) {
	mark := AgentIcon("claudeCode")
	if mark == nil {
		t.Fatal("no mark to render")
	}
	img := renderMarkWithAlpha(mark, 16, 2)
	bounds := img.Bounds()
	corner := img.PixOffset(bounds.Min.X, bounds.Min.Y)
	if img.Pix[corner+3] != 0 {
		t.Fatalf("corner alpha = %d, want 0", img.Pix[corner+3])
	}
	opaque := 0
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i+3] > 0 {
			opaque++
		}
	}
	if opaque == 0 {
		t.Fatal("the mark rendered nothing")
	}
	if opaque == len(img.Pix)/4 {
		t.Fatal("the mark covers every pixel: no transparency anywhere")
	}
}

// The retired choices must not alter the fixed line-art channel mark or the
// macOS menu bar template, even with historical settings still present.
func TestRetiredIconPreferencesUseFixedArtwork(t *testing.T) {
	settingsTestHome(t)
	a := New()
	a.palette = Light()
	a.setSettingsValues(map[string]any{})
	render := func() []byte {
		t.Helper()
		tt := ui.NewTester(func() { a.modeGlyph(protocol.WorkspaceChannels, a.palette.Ink, 24) }, 80, 80)
		tt.Frame()
		var image bytes.Buffer
		if err := png.Encode(&image, tt.Image()); err != nil {
			t.Fatal(err)
		}
		return image.Bytes()
	}
	want := render()
	if Chrome("channels") == nil {
		t.Fatal("fixed channel line-art missing")
	}
	// The retained canonical asset was byte-identical to the former Outline choice.
	const outlineSHA256 = "78f063e5835be1cff3d06c93211047124607d69e76a15aa97741000646a5942d"
	for _, group := range []string{"A1", "A3", "A4", "A5", "unknown"} {
		a.setSettingsValues(map[string]any{"channelIcon": group, "trayIcon": "wave"})
		if got := render(); !bytes.Equal(got, want) {
			t.Fatalf("legacy group theme %q still affected artwork", group)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(trayIconPNG())); got != outlineSHA256 {
			t.Fatalf("menu bar template changed: %s", got)
		}
	}
	if _, err := png.Decode(bytes.NewReader(trayIconPNG())); err != nil {
		t.Fatal(err)
	}
}
