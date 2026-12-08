package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// The remote blank page has no cover tab: a clipboard picture must land in the
// draft as a thumbnail tile, and the hover badge must remove it again.
func TestHomePasteTakesClipboardPicture(t *testing.T) {
	a := &App{palette: Light()}
	pasted := false
	pic := image.NewRGBA(image.Rect(0, 0, 48, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 48; x++ {
			pic.Set(x, y, color.RGBA{R: uint8(40 + x*4), G: 90, B: 160, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, pic); err != nil {
		t.Fatal(err)
	}
	// The tester lays out twice per frame and the clipboard lands on the second
	// pass, so paste once and assert the settled draft afterwards.
	tt := ui.NewTester(func(c *ui.Context) {
		if !pasted {
			pasted = a.homePaste(c, "")
		}
		a.draftAttachmentsRow(c)
	}, 800, 600)
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, buf.Bytes()))))
	tt.Frame()
	// The picture is shrunk off the main thread: wait for it to land.
	for i := 0; i < 200 && len(a.draftImages) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()
	if len(a.draftImages) != 1 || !a.draftImages[0].IsImage || a.draftImages[0].MimeType != "image/png" {
		t.Fatalf("draft images = %+v", a.draftImages)
	}
	rect, ok := tt.Find(a.draftImages[0].Name)
	if !ok {
		t.Fatal("tile not found")
	}
	tt.Move(rect.X+rect.W/2, rect.Y+rect.H/2)
	tt.Frame()
	if err := os.WriteFile("/tmp/codebay-paste-tile.png", pngBytes(tt.Image()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(removeImageLabel()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.draftImages) != 0 {
		t.Fatalf("badge did not remove the image: %+v", a.draftImages)
	}
}

func removeImageLabel() string { return t("移除图片", "Remove image") }

func pngBytes(img *image.RGBA) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// A megabyte paste must not enter the editor buffer: mygo shapes a whole
// paragraph in one pass, so the block rides as a chip and joins the prompt.
func TestLongPasteBecomesSendBlock(t *testing.T) {
	a := &App{palette: Light()}
	a.runs = NewSessions(a.post, a.terminalOptions)
	long := strings.Repeat("x", 40<<10)
	taken := false
	tt := ui.NewTester(func(c *ui.Context) {
		if !taken {
			taken = a.homePaste(c, long)
		}
		a.draftAttachmentsRow(c)
	}, 800, 600)
	tt.Frame()
	if !taken || a.draft != "" || len(a.draftPasted) != 1 {
		t.Fatalf("taken=%v draft=%d pasted=%d", taken, len(a.draft), len(a.draftPasted))
	}
	if got := pastedPrompt("hi", a.draftPasted); got != "hi\n\n"+long {
		t.Fatalf("prompt join lost the paste: %d bytes", len(got))
	}
	if err := tt.Click("移除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.draftPasted) != 0 {
		t.Fatalf("chip remove left %d blocks", len(a.draftPasted))
	}
}

// Many short lines stay inline (each paragraph shapes small and caches); one
// long line chips even under the total cap, because typing re-shapes it.
func TestLongPasteParagraphRule(t *testing.T) {
	if longPaste(strings.Repeat("short line\n", 2500)) {
		t.Fatal("27KB of short lines should stay inline")
	}
	if !longPaste(strings.Repeat("x", 5<<10)) {
		t.Fatal("one 5KB paragraph should chip")
	}
	if longPaste(strings.Repeat("x", 3<<10)) {
		t.Fatal("one 3KB paragraph should stay inline")
	}
}
