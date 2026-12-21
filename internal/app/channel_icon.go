package app

import (
	_ "embed"
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// All variants share the same silhouette, wave and dot geometry.
//
//go:embed assets/uiicons/channel-home.svg.tmpl
var channelIconTemplate string

type channelIconStyle struct {
	id, zh, en                             string
	start, middle, end, waveStart, waveEnd uint32
}

var channelIcons = [...]channelIconStyle{
	{"A1", "海湾蓝", "Bay Blue", 0x15B9FF, 0x087AFF, 0x0842EC, 0x95DEFF, 0x25D4FF},
	{"A2", "蓝紫", "Violet", 0xA64DFF, 0x6941FF, 0x1329F8, 0xACAAFF, 0x00EDFF},
	{"A3", "薄荷青", "Lagoon", 0x00DBAA, 0x00A9BC, 0x0064BC, 0xACF8FF, 0x1BF5E4},
	{"A4", "玫瑰紫", "Orchid", 0xFF52B2, 0xBE39BF, 0x5420DD, 0xFFB0F8, 0xBC76FF},
	{"A5", "日落橙", "Sunset", 0xFFB319, 0xFF743C, 0xFB215F, 0xFFE088, 0xFFA637},
	{"A6", "深海青", "Deep Sea", 0x15245F, 0x095592, 0x00B8AE, 0x78FFD3, 0x00EFBE},
}

func (a *App) channelIcon() *channelIconStyle {
	id := settingsString(a.settingsValues, "channelIcon")
	for i := range channelIcons {
		if channelIcons[i].id == id {
			return &channelIcons[i]
		}
	}
	return &channelIcons[0]
}

func (c channelIconStyle) svg() *ui.SVG {
	key := "channel:" + c.id
	if cached, ok := iconCache.Load(key); ok {
		return cached.(*ui.SVG)
	}
	data := fmt.Sprintf(channelIconTemplate, c.start, c.middle, c.end, c.waveStart, c.waveEnd)
	svg, err := ui.ParseSVG([]byte(data))
	if err != nil {
		return Chrome("channels")
	}
	iconCache.Store(key, svg)
	return svg
}

func (a *App) settingsChannelIcons(writeErr *string) {
	p := a.settingsPalette()
	current := a.channelIcon()
	ui.Row().Style(s.Align(s.Center)).Children(func() {
		ui.Text(t("频道图标", "Channel icon")).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.Ink))
		ui.Spacer()
		ui.Text(t(current.zh, current.en)).Style(s.FontSize(11.5), s.TextColor(p.Muted))
	})
	ui.Row().Style(s.Gap(6)).Children(func() {
		for _, icon := range channelIcons {
			label := icon.id + " · " + t(icon.zh, icon.en)
			btn := ui.ButtonBase().Style(s.Grow(1), s.Basis(0), s.Height(60), s.Radius(10), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1), s.BorderColor(p.Hairline)).Label(label).Tooltip(label)
			ink := p.Muted
			if current.id == icon.id {
				accent := hex(icon.middle)
				btn.Style(s.BorderColor(accent), s.Background(hexaAlpha(accent, 0.12)))
				ink = p.Ink
			} else {
				btn.Style(s.Hover(s.Background(p.Hover)))
			}
			btn.Children(func() {
				ui.Column().Style(s.Align(s.Center), s.Gap(3)).Children(func() {
					ui.Image(icon.svg()).Style(s.Width(26), s.Height(26))
					ui.Text(icon.id).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(ink))
				})
			})
			btn.OnClick(func() {
				if icon.id != current.id {
					a.settingsWrite(settingsPatch([]string{"channelIcon"}, icon.id), writeErr)
				}
			})
		}
	})
}
