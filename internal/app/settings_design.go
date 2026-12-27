package app

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// settingsPalette overlays the settings design tokens on the live palette:
// the settings window uses its own neutral ground, card and blue emphasis
// rather than the editor chrome's palette.
func (a *App) settingsPalette() Palette {
	p := a.palette
	// Settings follows the group chat split: navigation uses the drawer ground
	// and content inherits the group chat message ground.
	p.SettingsGround, p.SettingsSide = workspaceContentGround(p), p.Drawer
	if p.Dark {
		p.Surface = hex(0x1C1E22)
		p.Raised = hex(0x2A2D34)
		p.PopoverGround = hex(0x141518)
		p.Chip = hex(0x25272D)
		p.ChipHover = hex(0x2F323A)
		p.Ink = hex(0xF3F4F6)
		p.Muted = hex(0x9CA3AF)
		p.Label = hex(0x9CA3AF)
		p.Faint = hex(0x6B7280)
		p.Hairline = hexa(0xFFFFFF, 0.075)
		p.Separator = hexa(0xFFFFFF, 0.075)
		p.Edge = hexa(0xFFFFFF, 0.125)
		p.Ring = hexa(0x3B82F6, 0.5)
		p.Hover = hexa(0xFFFFFF, 0.055)
		p.Selection = hexa(0xFFFFFF, 0.09)
		p.Accent = hex(0x3B82F6)
		p.Brand = hex(0x3B82F6)
		p.Green = hex(0x22C55E)
		p.Amber = hex(0xF59E0B)
		p.Red = hex(0xEF4444)
		p.OnInk = hex(0xFFFFFF)
		return p
	}
	p.Surface = hex(0xFFFFFF)
	p.Raised = hex(0xFFFFFF)
	p.PopoverGround = hex(0xFFFFFF)
	p.Chip = hex(0xEFEFF2)
	p.ChipHover = hex(0xE7E8EC)
	p.Ink = hex(0x18181B)
	p.Muted = hex(0x6B7280)
	p.Label = hex(0x6B7280)
	p.Faint = hex(0x9CA3AF)
	p.Hairline = hexa(0x000000, 0.075)
	p.Separator = hexa(0x000000, 0.075)
	p.Edge = hexa(0x000000, 0.125)
	p.Ring = hexa(0x2563EB, 0.45)
	p.Hover = hexa(0x000000, 0.035)
	p.Selection = hexa(0x000000, 0.065)
	p.Accent = hex(0x2563EB)
	p.Brand = hex(0x2563EB)
	p.Green = hex(0x16A34A)
	p.Amber = hex(0xD97706)
	p.Red = hex(0xDC2626)
	p.OnInk = hex(0xFFFFFF)
	return p
}

// settingsSwitch is a Switch painted with the settings accent.
func (a *App) settingsSwitch(on *bool) ui.Element {
	th := *a.palette.Theme()
	th.Background = s.Transparent
	th.Accent = a.settingsPalette().Brand
	var sw ui.Element
	ui.Themed(&th).Style(s.NoShrink(true)).Children(func() {
		v := bindUI(on)
		sw = ui.Switch(v, "").OnChange(func() { *on = v.Peek() })
	})
	return sw
}

// settingsPageHeader is the title block every settings page opens with.
func (a *App) settingsPageHeader(title, subtitle string, trailing func()) {
	p := a.settingsPalette()
	ui.Row().Style(s.Align(s.Center), s.Gap(12)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Text(title).Style(s.FontSize(20), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.SingleLine(true), s.Ellipsis("…"))
			if subtitle != "" {
				ui.Text(subtitle).Style(s.FontSize(12.5), s.TextColor(p.Muted), s.MaxLines(2))
			}
		})
		if trailing != nil {
			trailing()
		}
	})
}

// settingsSectionHead is a section title with an optional trailing control.
func (a *App) settingsSectionHead(title string, trailing func()) {
	p := a.settingsPalette()
	ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Padding(0, 2)).Children(func() {
		ui.Text(title).Style(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(p.Muted), s.Grow(1))
		if trailing != nil {
			trailing()
		}
	})
}

// settingsCard is a rounded bordered card; rows inside share the top rule.
func (a *App) settingsCard(children func()) {
	p := a.settingsPalette()
	a.settingsRows = 0
	ui.Column().Style(s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Radius(12), s.Overflow(s.Clip)).Children(children)
}

// settingsSection pairs a section title, a card and an optional footnote.
func (a *App) settingsSection(title, note string, children func()) {
	p := a.settingsPalette()
	ui.Column().Style(s.Gap(8)).Children(func() {
		a.settingsSectionHead(title, nil)
		a.settingsCard(children)
		if note != "" {
			ui.Text(note).Style(s.FontSize(11.5), s.TextColor(p.Faint), s.MaxLines(3), s.Padding(0, 2))
		}
	})
}

func (a *App) settingsPill(label, tone string) {
	p := a.settingsPalette()
	bg, fg := p.Chip, p.Muted
	switch tone {
	case "accent":
		bg, fg = hexaAlpha(p.Brand, 0.12), p.Brand
	case "green":
		bg, fg = hexaAlpha(p.Green, 0.13), p.Green
	case "amber":
		bg, fg = hexaAlpha(p.Amber, 0.15), p.Amber
	case "red":
		bg, fg = hexaAlpha(p.Red, 0.13), p.Red
	}
	ui.Row().Style(s.NoShrink(true), s.Height(20), s.Padding(0, 8, 0, 8), s.Radius(99), s.Background(bg), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(s.FontSize(10.5), s.TextColor(fg), s.SingleLine(true))
	})
}

// settingsButtonImpl draws a button in the design's plain, primary, ghost or
// danger style; it reports whether it was clicked.
func (a *App) settingsButtonImpl(icon, label, kind string, small bool) ui.Element {
	p := a.settingsPalette()
	bg, fg, border := p.Surface, p.Ink, p.Edge
	switch kind {
	case "primary":
		bg, fg, border = p.Brand, p.OnInk, s.Transparent
	case "ghost":
		bg, fg, border = s.Transparent, p.Muted, s.Transparent
	case "danger":
		bg, fg, border = s.Transparent, p.Red, s.Transparent
	}
	h := float32(30)
	if small {
		h = 26
	}
	btn := ui.Row().Style(s.Height(h), s.Padding(0, 12, 0, 12), s.Radius(7), s.Gap(5), s.Align(s.Center), s.Background(bg), s.BorderWidth(1), s.BorderColor(border)).Label(label).Children(func() {
		if icon != "" {
			for _, svg := range uiIconPair(icon) {
				if svg != nil {
					ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(fg))
				}
			}
		}
		if label != "" {
			ui.Text(label).Style(s.FontSize(12), s.TextColor(fg), s.SingleLine(true))
		}
	})
	hoverBg := bg
	switch kind {
	case "primary":
		hoverBg = mixColor(p.Brand, p.OnInk, 0.12)
	case "ghost":
		hoverBg = p.Hover
	case "danger":
		hoverBg = hexaAlpha(p.Red, 0.12)
	default:
		hoverBg = p.Chip
	}
	btn.Style(s.Hover(s.Background(hoverBg)))
	return btn
}

func (a *App) settingsButton(label, kind string) ui.Element {
	return a.settingsButtonImpl("", label, kind, false)
}

func (a *App) settingsSmallButton(label, kind string) ui.Element {
	return a.settingsButtonImpl("", label, kind, true)
}

func (a *App) settingsIconButton(icon, label, kind string) ui.Element {
	return a.settingsButtonImpl(icon, label, kind, true)
}

// uiIconPair resolves a chrome icon name into its one SVG so button builders
// can draw an icon without repeating the nil check.
func uiIconPair(name string) []*ui.SVG {
	if svg := Chrome(name); svg != nil {
		return []*ui.SVG{svg}
	}
	return nil
}

// settingsInput styles a mygo text input to the design's field look.
func (a *App) settingsInput(value *string, placeholder string, width float32) *ui.TextInputElement {
	p := a.settingsPalette()
	v := bindUI(value)
	in := ui.TextInput(v).OnChange(func() { *value = v.Peek() })
	in.Placeholder(placeholder).Style(s.FontSize(12.5), s.Background(p.PopoverGround), s.BorderWidth(1), s.BorderColor(p.Edge), s.Radius(7), s.Padding(5, 10), s.TextColor(p.Ink))
	if width > 0 {
		in.Style(s.Width(width))
	}
	return in
}

// settingsSegmented is the design's segmented control; pick receives the value.
func (a *App) settingsSegmented(choices []settingsChoice, current string, pick func(string)) {
	p := a.settingsPalette()
	ui.Row().Style(s.Background(p.Chip), s.Radius(8), s.Padding(2), s.Gap(2), s.Align(s.Center)).Children(func() {
		for _, choice := range choices {
			active := choice.value == current
			fg := p.Muted
			if active {
				fg = p.Ink
			}
			item := ui.Row().Style(s.Height(26), s.Padding(0, 10, 0, 10), s.Radius(6), s.Align(s.Center)).Label(choice.label).Children(func() {
				ui.Text(choice.label).Style(s.FontSize(12), s.TextColor(fg), s.SingleLine(true))
			})
			if active {
				item.Style(s.Background(p.Raised))
			} else {
				item.Style(s.Hover(s.Background(p.Hover)))
			}
			item.OnClick(func() {
				pick(choice.value)
			})
		}
	})
}

// settingsKbd draws a keycap.
func (a *App) settingsKbd(label string) {
	p := a.settingsPalette()
	ui.Row().Style(s.Height(20), s.Padding(0, 6, 0, 6), s.Radius(5), s.Background(p.Chip), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(s.FontSize(10.5), s.TextColor(p.Muted))
	})
}

// settingsAppearanceCard is one of the three appearance previews on the General page.
func (a *App) settingsAppearanceCard(label, mode, current string, writeErr *string) {
	p := a.settingsPalette()
	selected := mode == current
	border := p.Hairline
	width := float32(1)
	if selected {
		border, width = p.Brand, 1.5
	}
	card := ui.Column().Style(s.Grow(1), s.Basis(0), s.Padding(8), s.Gap(8), s.Radius(10), s.Background(p.Surface), s.BorderWidth(width), s.BorderColor(border)).Label(label).Children(func() {
		ui.Row().Style(s.Height(52), s.Radius(7), s.Overflow(s.Clip), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
			preview := func(dark bool) {
				ground, side, cardBg := hex(0xFFFFFF), hex(0xF0F1F4), hex(0xFFFFFF)
				line := hexa(0x000000, 0.08)
				if dark {
					ground, side, cardBg = hex(0x1C1E22), hex(0x15161A), hex(0x24272D)
					line = hexa(0xFFFFFF, 0.08)
				}
				ui.Column().Style(s.Grow(1), s.Basis(0), s.Background(ground), s.Padding(5), s.Gap(4)).Children(func() {
					ui.Row().Style(s.Gap(4)).Children(func() {
						ui.Column().Style(s.Width(s.Percent(30)), s.Gap(3)).Children(func() {
							for i := 0; i < 3; i++ {
								ui.Box().Style(s.Height(4), s.Width(s.Fill), s.Radius(2), s.Background(side))
							}
						})
						ui.Column().Style(s.Grow(1), s.Gap(3)).Children(func() {
							ui.Box().Style(s.Height(10), s.Width(s.Fill), s.Radius(3), s.Background(cardBg), s.BorderWidth(1), s.BorderColor(line))
							ui.Box().Style(s.Height(10), s.Width(s.Fill), s.Radius(3), s.Background(cardBg), s.BorderWidth(1), s.BorderColor(line))
							ui.Box().Style(s.Height(4), s.Width(s.Fill), s.Radius(2), s.Background(line))
						})
					})
				})
			}
			if mode == "system" {
				preview(false)
				preview(true)
			} else {
				preview(mode == "dark")
			}
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(label).Style(s.FontSize(12.5), s.TextColor(p.Ink), s.Grow(1))
			ui.Box().Style(s.Width(16), s.Height(16), s.Radius(8), s.BorderWidth(1), s.BorderColor(p.Edge), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				if selected {
					ui.Box().Style(s.Width(16), s.Height(16), s.Radius(8), s.Background(p.Brand), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						if svg := Chrome("check"); svg != nil {
							ui.Icon(svg).Style(s.Width(10), s.Height(10), s.TextColor(p.OnInk))
						}
					})
				}
			})
		})
	})
	card.OnClick(func() {
		if !selected {
			a.settingsWrite(settingsPatch([]string{"appearance"}, mode), writeErr)
		}
	})
}

// settingsSearchEntry is one hit in the settings search dropdown.
type settingsSearchEntry struct {
	page  int
	title string
	desc  string
}

// settingsSearchEntries is the searchable index of settings pages and fields.
// ponytail: flat keyword list, move to per-page metadata if settings grow much.
func settingsSearchEntries() []settingsSearchEntry {
	return []settingsSearchEntry{
		{0, t("外观", "Appearance"), t("浅色、深色或跟随系统", "Light, dark or system")},
		{0, t("群聊图标", "Group icon"), t("选择群聊图标配色", "Choose group icon colors")},
		{0, t("状态栏图标", "Menu bar icon"), t("选择状态栏图标样式", "Choose menu bar icon style")},
		{0, t("语言", "Language"), t("界面语言", "Interface language")},
		{0, t("启动行为", "Startup"), t("默认 Agent、退出确认", "Default agent and quit confirmation")},
		{0, t("软件更新", "Software Update"), t("更新源、检查更新", "Update source and check now")},
		{1, "Agents", t("启用、路径与默认项", "Enable, path and defaults")},
		{2, t("终端主题", "Terminal Theme"), t("Shell、字体、光标、滚动回看", "Shell, font, cursor, scrollback")},
		{3, t("编辑器", "Editor"), t("字体、行号、保存行为", "Font, line numbers, save behavior")},
		{4, t("语言服务", "Language Servers"), t("LSP、格式化器、手动安装", "LSP, formatters, manual install")},
		{5, t("通知", "Notifications"), t("横幅、提示音、测试通知", "Banner, sound, test notification")},
		{settingsPageIndex("im"), t("IM 设置", "IM Settings"), t("飞书 Feishu、机器人配置、扫码登录、连接状态", "Feishu, bot credentials, QR login and status")},
		{7, "AI", t("模型、API 密钥、补全", "Model, API key, completion")},
		{8, t("项目", "Projects"), t("扫描、忽略规则、远程 SSH", "Scan, ignore rules, remote SSH")},
		{9, t("高级", "Advanced"), t("日志级别、数据目录、搜索路径", "Log level, data dir, search paths")},
	}
}

// settingsSearchResults filters the search index by query.
func settingsSearchResults(query string) []settingsSearchEntry {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil
	}
	var out []settingsSearchEntry
	for _, entry := range settingsSearchEntries() {
		hay := strings.ToLower(entry.title + " " + entry.desc + " " + settingsPages[entry.page].title())
		if strings.Contains(hay, needle) {
			out = append(out, entry)
		}
	}
	return out
}

// settingsSearchOverlay is the floating result list under the sidebar search box.
func (a *App) settingsSearchOverlay(query string) {
	p := a.settingsPalette()
	results := settingsSearchResults(query)
	if len(results) == 0 && strings.TrimSpace(query) == "" {
		return
	}
	ui.Overlay(func() {
		panel := ui.Column().Style(s.Position(s.Absolute), s.Left(10), s.Top(88), s.Width(200), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Edge), s.Radius(10), s.Shadow(s.BoxShadow{X: 0, Y: 8, Blur: 24, Spread: 0, Color: hexa(0x000000, 0.18)}), s.Overflow(s.Clip), s.Padding(4), s.Gap(1))
		panel.Children(func() {
			if len(results) == 0 {
				ui.Text(t("没有匹配的设置", "No matching settings")).Style(s.FontSize(11.5), s.TextColor(p.Faint), s.Padding(6, 8))
				return
			}
			for _, entry := range results {
				row := ui.Column().Style(s.Padding(6, 8), s.Radius(7), s.Gap(1)).Label(entry.title).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(entry.title).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
						ui.Text(settingsPages[entry.page].title()).Style(s.FontSize(10), s.TextColor(p.Faint))
					})
					ui.Text(entry.desc).Style(s.FontSize(10.5), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
				})
				row.Style(s.Hover(s.Background(p.Hover)))
				row.OnClick(func() {
					a.navigateSettingsPage(entry.page)
				})
			}
		})
	})
}

// settingsJSONDrawer is the settings.json side panel.
func (a *App) settingsJSONDrawer(writeErr *string) {
	c := ui.Current()
	if !a.settingsJSONOpen {
		return
	}
	p := a.settingsPalette()
	data, err := json.MarshalIndent(a.settingsValues, "", "  ")
	if err != nil {
		data = []byte(fmt.Sprintf("// %v", err))
	}
	body := string(data)
	ui.Overlay(func() {
		backdrop := ui.Column().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(hexa(0x000000, 0.22))).Label(t("关闭设置 JSON", "Close settings JSON"))
		backdrop.OnClick(func() {
			a.settingsJSONOpen = false
		})
		panel := ui.Column().Style(s.Position(s.Absolute), s.Right(0), s.Top(0), s.Bottom(0), s.Width(400), s.MaxWidth(s.Percent(90)), s.Background(p.SettingsSide), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Shadow(s.BoxShadow{X: -8, Y: 0, Blur: 28, Spread: 0, Color: hexa(0x000000, 0.22)}))
		panel.Children(func() {
			ui.Row().Style(s.Height(46), s.Padding(0, 14, 0, 14), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text("settings.json").Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(p.Ink))
				a.settingsPill(t("实时配置", "Live"), "accent")
				ui.Spacer().Style(s.Grow(1))
				a.settingsIconButton("copy", t("复制", "Copy"), "ghost").OnClick(func() {
					c.WriteClipboard(body)
				})
				a.settingsIconButton("x", t("关闭", "Close"), "ghost").OnClick(func() {
					a.settingsJSONOpen = false
				})
			})
			ui.Box().Style(s.Height(1), s.Background(p.Hairline))
			ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Padding(12, 14)).Children(func() {
				ui.Text(body).Style(s.FontSize(11.5), s.TextColor(p.Ink)).PreserveSpaces()
			})
		})
	})
}

// chooseSettingsDirectory picks a directory for a settings path and stores it.
func (a *App) chooseSettingsDirectory(path []string, writeErr *string) {
	a.chooseSettingsDirectoryInto(path, "", writeErr)
}

// chooseSettingsDirectoryInto picks a directory and writes it to path, or
// through apply when the value is not a plain setting key.
func (a *App) chooseSettingsDirectoryInto(path []string, title string, writeErr *string) {
	if title == "" {
		title = t("选择目录", "Choose Directory")
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:            a.settingsDialogWindow(),
		Title:             title,
		Directory:         true,
		CreateDirectories: true,
	})
	a.afterSettingsDialog()
	if err != nil || len(paths) == 0 {
		return
	}
	a.settingsWrite(settingsPatch(path, paths[0]), writeErr)
}
