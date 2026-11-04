package app

import "github.com/egoist/mygo/ui"

// settingsOverlay draws the settings sheet over the window while settingsOpen.
//
// OWNER: settings workstream. Replace this file's body; keep the signature.
func (a *App) settingsOverlay(c *ui.Context) {
	if !a.settingsOpen {
		return
	}
	ui.Overlay(c, func() {
		ui.Column(c).Width(560).MaxHeight(560).Padding(20).Gap(12).Radius(12).
			Background(a.palette.Surface).Border(1, a.palette.Edge).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "设置").FontSize(16).Bold().TextColor(a.palette.Ink).Grow(1)
				if ui.Button(c, "关闭").Clicked() {
					a.settingsOpen = false
				}
			})
			ui.Text(c, "设置面板正在迁移。").FontSize(12).TextColor(a.palette.Muted)
		})
	})
}
