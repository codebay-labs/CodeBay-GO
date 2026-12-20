package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) settingsIMPage() {
	tabs := []struct {
		choice           settingsChoice
		actions, content func()
	}{
		{settingsChoice{t("飞书", "Feishu"), "feishu"}, a.feishuSettingsActions, a.settingsFeishuPage},
	}
	choices := make([]settingsChoice, len(tabs))
	for i, tab := range tabs {
		choices[i] = tab.choice
	}
	selected := ui.NewSignal(choices[0].value)
	ui.DynamicOn(selected.Get, func(key string) {
		for _, tab := range tabs {
			if tab.choice.value != key {
				continue
			}
			ui.Column().Style(s.Gap(16)).Children(func() {
				a.settingsPageHeader(t("IM 设置", "IM Settings"), "", nil)
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					a.settingsSegmented(choices, key, func(next string) {
						if next != key {
							selected.Set(next)
						}
					})
					ui.Box().Style(s.Grow(1))
					if tab.actions != nil {
						tab.actions()
					}
				})
				tab.content()
			})
			return
		}
	})
}

func (a *App) feishuSettingsActions() {
	sig := a.feishuEnsureSignal()
	ui.DynamicOn(sig.Get, func(uint64) {
		label, tone := a.feishuConnStatus()
		a.settingsPill(label, tone)
	})
	a.settingsSmallButton(t("刷新", "Refresh"), "plain").OnClick(a.feishuRefresh)
}
