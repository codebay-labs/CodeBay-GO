package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"strings"
)

func (a *App) settingsPackageMirrorCard(writeErr *string) {
	values := a.editAgentValues()
	mode := strings.ToLower(strings.TrimSpace(settingsString(values, "packageMirror", "mode")))
	switch mode {
	case "cn", "official", "custom":
	default:
		mode = "auto"
	}

	a.settingsSection(t("软件包来源", "Package source"), "", func() {
		a.settingsRow(t("npm 镜像源", "npm Mirror"), t("用于所选机器上通过 npx 启动的 Agent。", "Used for agents launched via npx on this machine."), func() {
			choices := []settingsChoice{{t("自动", "Auto"), "auto"}, {t("国内镜像", "China (npmmirror)"), "cn"}, {t("官方源", "Official"), "official"}, {t("自定义", "Custom"), "custom"}}
			p := a.settingsPalette()
			selector := ui.Row().Label(t("选择 npm 镜像源", "Choose npm mirror")).Style(s.Height(panelControlHeight), s.Width(170), s.Padding(0, 9), s.Gap(6), s.Align(s.Center), modalFieldStyle(p))
			selector.Children(func() {
				ui.Text(settingsChoiceLabel(choices, mode)).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1))
				ui.Icon(Chrome("chevron-down")).Style(s.Width(10), s.Height(10), s.TextColor(p.Muted))
			})
			selector.PopoverMenuButton(func(m *ui.Menu) {
				for _, choice := range choices {
					m.Item(choice.label).Checked(choice.value == mode).OnClick(func() { a.settingsWrite(settingsPatch([]string{"packageMirror", "mode"}, choice.value), writeErr) })
				}
			}, ui.PopoverMenuButtonOptions{Panel: s.Of(s.Width(170), s.Background(p.PopoverGround), s.Radius(8))})

		})
		if mode == "custom" {
			npmVal := settingsString(values, "packageMirror", "npmRegistry")
			a.settingsRow("npm Registry", "", func() {
				a.settingsInput(&npmVal, "https://registry.npmmirror.com", 230).OnChange(func() {
					a.persistSettings(settingsPatch([]string{"packageMirror", "npmRegistry"}, strings.TrimSpace(npmVal)), writeErr)
				})
			})
		}
	})
}
