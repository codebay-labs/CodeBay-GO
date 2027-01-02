package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) settingsIMPage() {
	// Feishu is the only available integration; avoid a redundant one-item tab.
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(t("飞书", "Feishu")).Style(s.FontSize(14), s.FontWeight(550), s.TextColor(a.settingsPalette().Ink), s.Grow(1))
		a.feishuSettingsActions()
	})
	a.settingsFeishuPage()
}

func (a *App) feishuSettingsActions() {
	sig := a.feishuEnsureSignal()
	ui.DynamicOn(sig.Get, func(uint64) {
		label, tone := a.feishuConnStatus()
		a.settingsPill(label, tone)
	})
	a.settingsIconButton("refresh", t("刷新", "Refresh"), "plain").OnClick(a.feishuRefresh)
}
