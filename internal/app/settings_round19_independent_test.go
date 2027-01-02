package app

import (
	"github.com/egoist/mygo/ui"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// Independent settings pages retain actual controls at smaller widths and both themes.
func TestSettingsIndependentSoft9Narrow(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		theme := "light"
		if dark {
			theme = "dark"
		}
		tst.Run(theme, func(tst *testing.T) {
			settingsTestHome(tst)
			a := New()
			a.palette = Light()
			a.appearance = "light"
			if dark {
				a.palette = Dark()
				a.appearance = "dark"
			}
			for _, tc := range []struct{ page, want string }{{"editor", "字体与排版"}, {"lsp", "Go"}} {
				a.OpenSettingsPageForRender(settingsPageIndex(tc.page))
				tt := ui.NewTester(a.SettingsViewForRender(), 760, 600)
				tt.SetDark(dark)
				tt.Frame()
				if !tt.HasText(tc.want) {
					tst.Fatalf("%s missing %s: %v", tc.page, tc.want, tt.Texts())
				}
				if tc.page == "lsp" && (!tt.HasText("自动") || !tt.HasText("可执行文件")) {
					tst.Fatal("language-server master-detail missing")
				}
				if dir := os.Getenv("CODEBAY_INDEPENDENT_SETTINGS_CAPTURE"); dir != "" {
					f, err := os.Create(filepath.Join(dir, tc.page+"-"+theme+".png"))
					if err != nil {
						tst.Fatal(err)
					}
					err = png.Encode(f, tt.Image())
					f.Close()
					if err != nil {
						tst.Fatal(err)
					}
				}
			}
		})
	}
}
