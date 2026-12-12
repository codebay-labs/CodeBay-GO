package app

import "testing"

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
