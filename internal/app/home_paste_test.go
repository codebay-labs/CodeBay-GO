package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"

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
