package app

import (
	"bytes"
	"embed"
	"image"
	"image/jpeg"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The new-session page keeps its own colours: it is the app's cover, a sheet of
// paper rather than a piece of chrome, so its palette is not the window's. The
// two sets are the only place its colours live.
type homeTokens struct {
	// Window is the desk the panels float on; Text and Muted the type;
	// Border the rules.
	Window, Text, Muted, Border s.Color
	// Chip and Hover are the composer's quiet fills.
	Chip, Hover s.Color
	// Card is the composer's own sheet, its rule, and the two shadows: one
	// under the sheet's edge, one softly spread below it.
	Card, CardBorder, CardShadowNear, CardShadowFar s.Color
	// Mark is the plate the logo sits on; MarkGlyph the logo's colour.
	Mark, MarkGlyph s.Color
	// Path is the workspace line under the project picker, kept darker than
	// the muted type so the path stays legible over the ink wash.
	Path, Placeholder s.Color
	// ProjectBorder is the rule around the selected project in the rail;
	// FooterRule the line over the column's status bar.
	ProjectBorder, FooterRule s.Color
	// Send is the round button: idle when nothing is typed, inked when the
	// draft is ready to start.
	SendIdleFill, SendIdleGlyph, SendFill, SendGlyph s.Color
	// SessionDot marks a conversation in "Continue".
	SessionDot s.Color
}

// homeTokensFor resolves the page's colours for an appearance.
func homeTokensFor(dark bool) homeTokens {
	if dark {
		return homeTokens{
			Window:     hex(0x0F0F0F),
			Text:       hex(0xECECEC),
			Muted:      hex(0x9A9A9A),
			Border:     hex(0x2A2A2A),
			Chip:       hex(0x232323),
			Hover:      hex(0x1E1E1E),
			Card:       s.RGBA(30, 30, 30, 0.7),
			CardBorder: hex(0x2A2A2A),
			// On a dark sheet a shadow can only be deeper darkness; kept
			// faint so it reads as air, not as a second rule.
			CardShadowNear: hexa(0x000000, 0.30),
			CardShadowFar:  hexa(0x000000, 0.24),
			Mark:           hex(0x1A1A1A),
			MarkGlyph:      hex(0xFFFFFF),
			Path:           hex(0xA8A8A8),
			Placeholder:    hex(0x8A8A8A),
			ProjectBorder:  hexa(0xFFFFFF, 0.08),
			FooterRule:     hex(0x232323),
			SendIdleFill:   hex(0x2A2A2A),
			SendIdleGlyph:  hex(0x8A8A8A),
			SendFill:       hex(0xECECEC),
			SendGlyph:      hex(0x161616),
			SessionDot:     hex(0x4F6BED),
		}
	}
	return homeTokens{
		Window:         hex(0xEFEFEF),
		Text:           hex(0x1A1A1A),
		Muted:          hex(0x6B6B6B),
		Border:         hex(0xE6E6E6),
		Chip:           hex(0xF2F2F2),
		Hover:          hex(0xF4F4F4),
		Card:           s.RGBA(255, 255, 255, 0.82),
		CardBorder:     hex(0xE6E6E6),
		CardShadowNear: hexa(0x000000, 0.04),
		CardShadowFar:  hexa(0x000000, 0.04),
		Mark:           hex(0x1A1A1A),
		MarkGlyph:      hex(0xFFFFFF),
		Path:           hex(0x555555),
		Placeholder:    hex(0x6B6B6B),
		ProjectBorder:  hex(0xE2E2E2),
		FooterRule:     hex(0xF0F0F0),
		SendIdleFill:   hex(0xE5E5E5),
		SendIdleGlyph:  hex(0x595959),
		SendFill:       hex(0x1A1A1A),
		SendGlyph:      hex(0xFFFFFF),
		SessionDot:     hex(0x4F6BED),
	}
}

// The new-session page's sizes, in DIPs.
const (
	homeColumnGap   float32 = 8
	homeSideInset   float32 = 32
	homeTopInset    float32 = 56
	homeColumnWidth float32 = 680

	homeMarkSize      float32 = 56
	homeMarkRadius    float32 = 16
	homeMarkGlyphSize float32 = 16
	homeTitleSize     float32 = 30
	homeTitleSpacing  float32 = -0.4
	homeTitleGap      float32 = 18
	homePickerSize    float32 = 16
	homePathSize      float32 = 12
	homePickerGap     float32 = 6

	homeCardGap    float32 = 28
	homeCardRadius float32 = 18
	homeCardPadY   float32 = 14
	homeCardPadR   float32 = 14
	homeCardPadB   float32 = 12
	homeCardPadL   float32 = 16

	homeChipHeight float32 = 28
	homeChipRadius float32 = 8
	homeChipFont   float32 = 13
	homeChipGap    float32 = 6

	homeInputFont       float32 = 15
	homeInputLineHeight float32 = 1.6
	homeInputGap        float32 = 8

	homeSendSize    float32 = 36
	homeSendGlyph   float32 = 16
	homeControlSize float32 = 28

	homeRecentTop      float32 = 28
	homeRecentHeadSize float32 = 12
	homeRecentRow      float32 = 44
	homeRecentRadius   float32 = 10
	homeRecentDot      float32 = 8
	homeRecentTitle    float32 = 14
	homeRecentTime     float32 = 12
)

// homeMonoFont names the coded face the page's ids and path use: the ui
// package resolves the generic family to the system's monospaced face.
const homeMonoFont = "monospace"

// The rest of the cover's sizes, grouped as its parts.
const (
	// The project picker above the path, and the path's own padding.
	homePickerPadY    float32 = 2
	homePickerPadX    float32 = 6
	homePickerRadius  float32 = 6
	homePickerIconGap float32 = 4
	homePickerChevron float32 = 13
	homePathPadY      float32 = 2

	// The composer card's rule and the two shadows under it.
	homeCardBorder         float32 = 1
	homeCardShadowNearY    float32 = 1
	homeCardShadowNearBlur float32 = 2
	homeCardShadowFarY     float32 = 3
	homeCardShadowFarBlur  float32 = 10

	// The prompt field: three lines to start, at most twelve before it scrolls.
	homeInputMinLines int = 3
	homeInputMaxLines int = 12

	// The chips and small buttons on the composer's rows.
	homeChipPadX       float32 = 10
	homeChipPadCompact float32 = 8
	homeChipChevron    float32 = 11
	homeChipIcon       float32 = 13
	homeControlRadius  float32 = 6
	homeControlGlyph   float32 = 14
	homeNoteFont       float32 = 11
	homeAgentMarkSize  float32 = 14

	// "Continue": the list, its header and its rows.
	homeRecentLimit   int     = 5
	homeRecentListGap float32 = 2
	homeRecentHeadPad float32 = 2
	homeRecentRowPad  float32 = 10
	homeRecentRowGap  float32 = 10

	// The status bar under the middle column.
	homeFooterRule float32 = 1
	homeFooterPadX float32 = 16
	homeFooterGap  float32 = 8
	homeFooterFont float32 = 11
)

// homeInkFadeDuration is how long the wash takes to leave once the page has
// something to say.
const homeInkFadeDuration = 200 * time.Millisecond

// The wash is scaled to the card's width, so on a narrow card its peaks crowd
// the headline. Below homeInkVeilWidth a panel-coloured mist fades them back,
// reaching homeInkVeilLight or homeInkVeilDark once the card is
// homeInkVeilRange narrower still.
const (
	homeInkVeilWidth float32 = 900
	homeInkVeilRange float32 = 240
	homeInkVeilLight float32 = 0.55
	homeInkVeilDark  float32 = 0.34
)

// The clear margin each painting carries around its paint, as fractions of the
// painting, cut away as the art loads: the sides and the empty tail below the
// fade, while the sky above is only trimmed enough to keep the cut 2:1. The
// feather then takes the cut edge back into the ground, below the paint.
const (
	homeInkCropSide   float32 = 0.22
	homeInkCropTop    float32 = 0.10
	homeInkCropBottom float32 = 0.34
	homeInkFeather    float32 = 0.22
)

// homeInkFeatherSteps is how many bands the feather is drawn in.
const homeInkFeatherSteps int = 24

// Ink wash art, embedded with the app: two grayscale paintings whose lower and
// outer edges have already faded into their own paper. That paper is dropped as
// the art loads, so the wash draws on whatever ground the card fills with — a
// white panel or a warm theme's cream — instead of carrying one of its own.
//
// Each painting fades out well before its own edges, which left a clear frame
// of paper around the wash on every card. The crop cuts that frame, keeping the
// sky above and the fade below, so what shows carries ink right up to the card's
// sides; the cut keeps a 2:1 region so the wash keeps its proportions.
//
//go:embed assets/home/ink-light.jpg assets/home/ink-dark.jpg
var homeArtFS embed.FS

// homeInkPaperDark is the dark painting's own paper, read off the file: the
// ink is measured from it so the paper itself stays clear.
const homeInkPaperDark uint8 = 0x15

var (
	homeArtOnce  sync.Once
	homeArtLight *ui.Bitmap
	homeArtDark  *ui.Bitmap
)

// homeArt is the ink wash for an appearance, nil when the art cannot be read:
// the page then simply keeps its ground.
func homeArt(dark bool) *ui.Bitmap {
	homeArtOnce.Do(func() {
		homeArtLight = homeInkArt("assets/home/ink-light.jpg", false)
		homeArtDark = homeInkArt("assets/home/ink-dark.jpg", true)
	})
	if dark {
		return homeArtDark
	}
	return homeArtLight
}

// homeInkArt turns a painting into ink on transparent paper: each pixel keeps
// the ink it carries, its alpha the distance it stands from the paper it was
// painted on. The light painting is black ink on white, the dark one white ink
// on black, so either composites onto the panel without a seam.
func homeInkArt(path string, dark bool) *ui.Bitmap {
	data, err := homeArtFS.ReadFile(path)
	if err != nil {
		return nil
	}
	src, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	b := src.Bounds()
	// The frame of clear paper around each painting goes before the wash is
	// scaled to the card, so its ink reaches the card's sides instead of
	// leaving a white margin there.
	left := int(float32(b.Dx()) * homeInkCropSide)
	top := int(float32(b.Dy()) * homeInkCropTop)
	w := b.Dx() - 2*left
	h := b.Dy() - top - int(float32(b.Dy())*homeInkCropBottom)
	if w <= 0 || h <= 0 {
		return nil
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	paper := uint8(0xFF)
	if dark {
		paper = homeInkPaperDark
	}
	ycc, isYCC := src.(*image.YCbCr)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			sx, sy := b.Min.X+left+x, b.Min.Y+top+y
			lum := uint8(0xFF)
			if isYCC {
				lum = ycc.Y[ycc.YOffset(sx, sy)]
			} else {
				r, g, bl, _ := src.At(sx, sy).RGBA()
				lum = uint8((299*(r>>8) + 587*(g>>8) + 114*(bl>>8)) / 1000)
			}
			i := out.PixOffset(x, y)
			if dark {
				out.Pix[i], out.Pix[i+1], out.Pix[i+2] = 0xFF, 0xFF, 0xFF
			}
			out.Pix[i+3] = homeInkAlpha(lum, paper, dark)
		}
	}
	return ui.NewBitmap(out)
}

// homeInkAlpha is how far a pixel's brightness stands from its paper, scaled so
// the paper itself is clear and the paint at its strongest is solid.
func homeInkAlpha(lum, paper uint8, dark bool) uint8 {
	d := int(paper) - int(lum)
	if dark {
		d = int(lum) - int(paper)
	}
	if d <= 0 {
		return 0
	}
	if dark {
		return uint8(d * 0xFF / (0xFF - int(paper)))
	}
	return uint8(d * 0xFF / int(paper))
}
