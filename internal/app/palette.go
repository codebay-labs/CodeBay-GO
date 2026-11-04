package app

import "github.com/egoist/mygo/ui"

// paletteOverlay draws the command palette while paletteOpen.
//
// OWNER: palette workstream. Replace this file's body; keep the signature.
func (a *App) paletteOverlay(c *ui.Context) {
	if !a.paletteOpen {
		return
	}
	ui.Overlay(c, func() {
		ui.Column(c).Width(560).Padding(16).Gap(8).Radius(12).
			Background(a.palette.Surface).Border(1, a.palette.Edge).Children(func() {
			ui.TextInput(c, &a.paletteQuery).Placeholder("搜索会话、项目或命令").AutoFocus().FillWidth()
			ui.Text(c, "命令面板正在迁移。").FontSize(12).TextColor(a.palette.Muted)
		})
	})
}
