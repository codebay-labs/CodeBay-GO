package app

import (
	"image"
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/launch"
)

// TestRenderAccentProbe writes the composer with its field focused, the
// notifications page, a drawn menu and a Tab focus ring, for a look at the
// accent colours.
func TestRenderAccentProbe(t *testing.T) {
	out := os.Getenv("ACCENT_PROBE_OUT")
	if out == "" {
		t.Skip("no ACCENT_PROBE_OUT")
	}
	settingsTestHome(t)
	state := New()
	state.reload()
	state.enableAgents([]string{string(launch.Claude), string(launch.Codex)})
	state.ForceLightForRender()

	tt := ui.NewTester(state.View, 1280, 820)
	tt.SetScale(2)
	tt.Frame()
	if plus, ok := tt.Find("添加附件"); ok {
		tt.ClickAt(plus.X+300, plus.Y-90)
		tt.Frame()
	}
	saveProbePNG(t, out+"-composer.png", tt.Image())

	state.OpenSettingsPageForRender(settingsPageIndex("notifications"))
	st := ui.NewTester(state.settingsWindowView, 720, 640)
	st.SetScale(2)
	st.Frame()
	saveProbePNG(t, out+"-notifications.png", st.Image())

	// A Tab, for the keyboard focus ring.
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	saveProbePNG(t, out+"-tab.png", tt.Image())

	for _, tc := range []struct {
		name string
		pal  Palette
	}{{"light", Light()}, {"dark", Dark()}} {
		pal := tc.pal
		view := func(c *ui.Context) {
			c.SetTheme(pal.Theme())
			ui.Row(c).Fill().Background(pal.Canvas).Padding(20).Children(func() {
				btn := ui.Button(c, "More")
				btn.PopoverMenuButton(func(m *ui.Menu) {
					m.Item("Sort by name")
					m.Item("Sort by date")
					m.Item("Sort by recent")
				})
			})
		}
		mt := ui.NewTester(view, 400, 300)
		mt.SetScale(2)
		mt.Frame()
		if err := mt.Click("More"); err != nil {
			t.Fatal(err)
		}
		mt.Frame()
		if r, ok := mt.Find("Sort by date"); ok {
			mt.Move(r.X+r.W/2, r.Y+r.H/2)
			mt.Frame()
		}
		saveProbePNG(t, out+"-menu-"+tc.name+".png", mt.Image())
	}
}

func saveProbePNG(t *testing.T, path string, img *image.RGBA) {
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
