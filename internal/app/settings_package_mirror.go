package app

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) settingsPackageMirrorCard(writeErr *string) {
	p := a.settingsPalette()
	values := a.editAgentValues()
	mode := strings.ToLower(strings.TrimSpace(settingsString(values, "packageMirror", "mode")))
	switch mode {
	case "cn", "official", "custom":
	default:
		mode = "auto"
	}

	a.settingsCard(func() {
		ui.Column().Style(s.Padding(12, 14), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(t("npm 镜像源", "npm Mirror")).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(p.Ink), s.NoShrink(true))
				ui.Spacer()
				a.settingsSegmented([]settingsChoice{
					{t("自动", "Auto"), "auto"},
					{t("国内镜像", "China (npmmirror)"), "cn"},
					{t("官方源", "Official"), "official"},
					{t("自定义", "Custom"), "custom"},
				}, mode, func(value string) {
					a.settingsWrite(settingsPatch([]string{"packageMirror", "mode"}, value), writeErr)
				})
			})
			if mode == "custom" {
				npmVal := settingsString(values, "packageMirror", "npmRegistry")
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text("npm Registry").Style(s.FontSize(11), s.TextColor(p.Muted), s.MinWidth(96))
					a.settingsInput(&npmVal, "https://registry.npmmirror.com", 0).Style(s.Grow(1), s.MinWidth(0)).OnChange(func() {
						a.persistSettings(settingsPatch([]string{"packageMirror", "npmRegistry"}, strings.TrimSpace(npmVal)), writeErr)
					})
				})
			}
			ui.Text(t("用于所选机器上通过 npx 启动的 Agent。", "Used for agents launched via npx on this machine.")).
				Style(s.FontSize(10.5), s.TextColor(p.Faint), s.MaxLines(2))
		})
	})
}
