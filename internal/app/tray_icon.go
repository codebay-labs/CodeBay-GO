package app

import (
	_ "embed"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

//go:embed assets/menubaricon-outline@2x.png
var trayIconOutlinePNG []byte

//go:embed assets/menubaricon-wave@2x.png
var trayIconWavePNG []byte

//go:embed assets/menubaricon-bay@2x.png
var trayIconBayPNG []byte

type trayIconStyle struct {
	id, zh, en string
	uiIcon     string
}

var trayIconStyles = [...]trayIconStyle{
	{"outline", "线框三点", "Outline", "tray-outline"},
	{"wave", "双阶海浪", "Wave", "tray-wave"},
	{"bay", "浪尖海湾", "Bay", "tray-bay"},
}

func (a *App) trayIcon() *trayIconStyle {
	id := settingsString(a.settingsValues, "trayIcon")
	for i := range trayIconStyles {
		if trayIconStyles[i].id == id {
			return &trayIconStyles[i]
		}
	}
	return &trayIconStyles[0]
}

func (c trayIconStyle) pngBytes() []byte {
	switch c.id {
	case "wave":
		return trayIconWavePNG
	case "bay":
		return trayIconBayPNG
	default:
		return trayIconOutlinePNG
	}
}

func (c trayIconStyle) svg() *ui.SVG {
	return Chrome(c.uiIcon)
}

func (a *App) applyTrayIcon() {
	if platform.tray == nil {
		return
	}
	style := a.trayIcon()
	if style.id == platform.trayIconID {
		return
	}
	if err := platform.tray.SetIcon(style.pngBytes(), true); err == nil {
		platform.trayIconID = style.id
	}
}

func (a *App) settingsTrayIcons(writeErr *string) {
	p := a.settingsPalette()
	current := a.trayIcon()
	ui.Row().Style(s.Align(s.Center)).Children(func() {
		ui.Text(t("状态栏图标", "Menu bar icon")).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.Ink))
		ui.Spacer()
		ui.Text(t(current.zh, current.en)).Style(s.FontSize(11.5), s.TextColor(p.Muted))
	})
	ui.Row().Style(s.Gap(8)).Children(func() {
		for _, icon := range trayIconStyles {
			label := t(icon.zh, icon.en)
			btn := ui.ButtonBase().Style(s.Grow(1), s.Basis(0), s.Height(60), s.Radius(10), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1), s.BorderColor(p.Hairline)).Label(label).Tooltip(label)
			ink := p.Muted
			if current.id == icon.id {
				btn.Style(s.BorderColor(p.Accent), s.Background(hexaAlpha(p.Accent, 0.12)))
				ink = p.Ink
			} else {
				btn.Style(s.Hover(s.Background(p.Hover)))
			}
			btn.Children(func() {
				ui.Column().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
					if svg := icon.svg(); svg != nil {
						ui.Image(svg).Style(s.Width(22), s.Height(22), s.TextColor(ink))
					}
					ui.Text(label).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(ink))
				})
			})
			btn.OnClick(func() {
				if icon.id != current.id {
					a.settingsWrite(settingsPatch([]string{"trayIcon"}, icon.id), writeErr)
				}
			})
		}
	})
}
