package app

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// settingsPalette overlays the settings design tokens on the live palette:
// the settings window uses its own neutral ground, card and blue emphasis
// rather than the editor chrome's palette.
func (a *App) settingsPalette() Palette {
	p := a.palette
	if p.Dark {
		p.SettingsGround = hex(0x141518)
		p.SettingsSide = hex(0x18191D)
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
	p.SettingsGround = hex(0xFAFAFB)
	p.SettingsSide = hex(0xF3F4F6)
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
func (a *App) settingsSwitch(c *ui.Context, on *bool) ui.Element {
	th := *c.Theme()
	th.Background = ui.Transparent
	th.Accent = a.settingsPalette().Brand
	var sw ui.Element
	ui.Themed(c, &th).Shrink(0).Children(func() { sw = ui.Switch(c, on) })
	return sw
}

// settingsPageHeader is the title block every settings page opens with.
func (a *App) settingsPageHeader(c *ui.Context, title, subtitle string, trailing func()) {
	p := a.settingsPalette()
	ui.Row(c).AlignItems(ui.Center).Gap(12).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, title).FontSize(20).Bold().TextColor(p.Ink).SingleLine().Ellipsis("…")
			if subtitle != "" {
				ui.Text(c, subtitle).FontSize(12.5).TextColor(p.Muted).MaxLines(2)
			}
		})
		if trailing != nil {
			trailing()
		}
	})
}

// settingsSectionHead is a section title with an optional trailing control.
func (a *App) settingsSectionHead(c *ui.Context, title string, trailing func()) {
	p := a.settingsPalette()
	ui.Row(c).AlignItems(ui.Center).Gap(8).Padding(0, 2).Children(func() {
		ui.Text(c, title).FontSize(12).Bold().TextColor(p.Muted).Grow(1)
		if trailing != nil {
			trailing()
		}
	})
}

// settingsCard is a rounded bordered card; rows inside share the top rule.
func (a *App) settingsCard(c *ui.Context, children func()) {
	p := a.settingsPalette()
	a.settingsRows = 0
	ui.Column(c).Background(p.Surface).Border(1, p.Hairline).Radius(12).Clip().Children(children)
}

// settingsSection pairs a section title, a card and an optional footnote.
func (a *App) settingsSection(c *ui.Context, title, note string, children func()) {
	p := a.settingsPalette()
	ui.Column(c).Gap(8).Children(func() {
		a.settingsSectionHead(c, title, nil)
		a.settingsCard(c, children)
		if note != "" {
			ui.Text(c, note).FontSize(11.5).TextColor(p.Faint).MaxLines(3).Padding(0, 2)
		}
	})
}

func (a *App) settingsPill(c *ui.Context, label, tone string) {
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
	ui.Row(c).Shrink(0).Height(20).PaddingX(8).Radius(99).Background(bg).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(10.5).TextColor(fg).SingleLine()
	})
}

// settingsButtonImpl draws a button in the design's plain, primary, ghost or
// danger style; it reports whether it was clicked.
func (a *App) settingsButtonImpl(c *ui.Context, icon, label, kind string, small bool) bool {
	p := a.settingsPalette()
	bg, fg, border := p.Surface, p.Ink, p.Edge
	switch kind {
	case "primary":
		bg, fg, border = p.Brand, p.OnInk, ui.Transparent
	case "ghost":
		bg, fg, border = ui.Transparent, p.Muted, ui.Transparent
	case "danger":
		bg, fg, border = ui.Transparent, p.Red, ui.Transparent
	}
	h := float32(30)
	if small {
		h = 26
	}
	btn := ui.Row(c).Height(h).PaddingX(12).Radius(7).Gap(5).AlignItems(ui.Center).Background(bg).Border(1, border).Label(label).Children(func() {
		if icon != "" {
			for _, svg := range uiIconPair(icon) {
				if svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(fg)
				}
			}
		}
		if label != "" {
			ui.Text(c, label).FontSize(12).TextColor(fg).SingleLine()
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
	if btn.Hovered() {
		btn.Background(hoverBg)
	}
	return btn.Clicked()
}

func (a *App) settingsButton(c *ui.Context, label, kind string) bool {
	return a.settingsButtonImpl(c, "", label, kind, false)
}

func (a *App) settingsSmallButton(c *ui.Context, label, kind string) bool {
	return a.settingsButtonImpl(c, "", label, kind, true)
}

func (a *App) settingsIconButton(c *ui.Context, icon, label, kind string) bool {
	return a.settingsButtonImpl(c, icon, label, kind, true)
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
func (a *App) settingsInput(c *ui.Context, value *string, placeholder string, width float32) ui.Element {
	p := a.settingsPalette()
	in := ui.TextInput(c, value).Placeholder(placeholder).FontSize(12.5).Background(p.PopoverGround).Border(1, p.Edge).Radius(7).Padding(5, 10).TextColor(p.Ink)
	if width > 0 {
		in.Width(width)
	}
	return in
}

// settingsSegmented is the design's segmented control; pick receives the value.
func (a *App) settingsSegmented(c *ui.Context, choices []settingsChoice, current string, pick func(string)) {
	p := a.settingsPalette()
	ui.Row(c).Background(p.Chip).Radius(8).Padding(2).Gap(2).AlignItems(ui.Center).Children(func() {
		for _, choice := range choices {
			active := choice.value == current
			fg := p.Muted
			if active {
				fg = p.Ink
			}
			item := ui.Row(c).Height(26).PaddingX(10).Radius(6).AlignItems(ui.Center).Label(choice.label).Children(func() {
				ui.Text(c, choice.label).FontSize(12).TextColor(fg).SingleLine()
			})
			if active {
				item.Background(p.Raised)
			} else if item.Hovered() {
				item.Background(p.Hover)
			}
			if item.Clicked() {
				pick(choice.value)
			}
		}
	})
}

// settingsKbd draws a keycap.
func (a *App) settingsKbd(c *ui.Context, label string) {
	p := a.settingsPalette()
	ui.Row(c).Height(20).PaddingX(6).Radius(5).Background(p.Chip).Border(1, p.Hairline).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(10.5).TextColor(p.Muted)
	})
}

// settingsAppearanceCard is one of the three appearance previews on the General page.
func (a *App) settingsAppearanceCard(c *ui.Context, label, mode, current string, writeErr *string) {
	p := a.settingsPalette()
	selected := mode == current
	border := p.Hairline
	width := float32(1)
	if selected {
		border, width = p.Brand, 1.5
	}
	card := ui.Column(c).Grow(1).Basis(0).Padding(8).Gap(8).Radius(10).Background(p.Surface).Border(width, border).Label(label).Children(func() {
		ui.Row(c).Height(52).Radius(7).Clip().Border(1, p.Hairline).Children(func() {
			preview := func(dark bool) {
				ground, side, cardBg := hex(0xFFFFFF), hex(0xF0F1F4), hex(0xFFFFFF)
				line := hexa(0x000000, 0.08)
				if dark {
					ground, side, cardBg = hex(0x1C1E22), hex(0x15161A), hex(0x24272D)
					line = hexa(0xFFFFFF, 0.08)
				}
				ui.Column(c).Grow(1).Basis(0).Background(ground).Padding(5).Gap(4).Children(func() {
					ui.Row(c).Gap(4).Children(func() {
						ui.Column(c).WidthPercent(30).Gap(3).Children(func() {
							for i := 0; i < 3; i++ {
								ui.Box(c).Height(4).FillWidth().Radius(2).Background(side)
							}
						})
						ui.Column(c).Grow(1).Gap(3).Children(func() {
							ui.Box(c).Height(10).FillWidth().Radius(3).Background(cardBg).Border(1, line)
							ui.Box(c).Height(10).FillWidth().Radius(3).Background(cardBg).Border(1, line)
							ui.Box(c).Height(4).FillWidth().Radius(2).Background(line)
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
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, label).FontSize(12.5).TextColor(p.Ink).Grow(1)
			ui.Box(c).Size(16, 16).Radius(8).Border(1, p.Edge).Center().Children(func() {
				if selected {
					ui.Box(c).Size(16, 16).Radius(8).Background(p.Brand).Center().Children(func() {
						if svg := Chrome("check"); svg != nil {
							ui.Icon(c, svg).Size(10, 10).TextColor(p.OnInk)
						}
					})
				}
			})
		})
	})
	if card.Clicked() && !selected {
		a.settingsWrite(c, settingsPatch([]string{"appearance"}, mode), writeErr)
	}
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
		{0, t("语言", "Language"), t("界面语言", "Interface language")},
		{0, t("启动行为", "Startup"), t("默认 Agent、退出确认", "Default agent and quit confirmation")},
		{0, t("软件更新", "Software Update"), t("更新源、检查更新", "Update source and check now")},
		{1, "Agents", t("启用、路径与默认项", "Enable, path and defaults")},
		{2, t("终端主题", "Terminal Theme"), t("Shell、字体、光标、滚动回看", "Shell, font, cursor, scrollback")},
		{3, t("编辑器", "Editor"), t("字体、行号、保存行为", "Font, line numbers, save behavior")},
		{4, t("语言服务", "Language Servers"), t("LSP、格式化器、手动安装", "LSP, formatters, manual install")},
		{5, t("通知", "Notifications"), t("横幅、提示音、测试通知", "Banner, sound, test notification")},
		{6, "AI", t("模型、API 密钥、补全", "Model, API key, completion")},
		{7, t("项目", "Projects"), t("扫描、忽略规则、远程 SSH", "Scan, ignore rules, remote SSH")},
		{8, t("高级", "Advanced"), t("日志级别、数据目录、搜索路径", "Log level, data dir, search paths")},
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
func (a *App) settingsSearchOverlay(c *ui.Context) {
	p := a.settingsPalette()
	results := settingsSearchResults(a.settingsSearch)
	if len(results) == 0 && strings.TrimSpace(a.settingsSearch) == "" {
		return
	}
	ui.Overlay(c, func() {
		panel := ui.Column(c).Absolute().Left(10).Top(88).Width(200).Background(p.Surface).Border(1, p.Edge).Radius(10).Shadow(0, 8, 24, 0, hexa(0x000000, 0.18)).Clip().Padding(4).Gap(1)
		panel.Children(func() {
			if len(results) == 0 {
				ui.Text(c, t("没有匹配的设置", "No matching settings")).FontSize(11.5).TextColor(p.Faint).Padding(6, 8)
				return
			}
			for _, entry := range results {
				row := ui.Column(c).Padding(6, 8).Radius(7).Gap(1).Label(entry.title).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, entry.title).FontSize(12).TextColor(p.Ink).Grow(1).SingleLine().Ellipsis("…")
						ui.Text(c, settingsPages[entry.page].title()).FontSize(10).TextColor(p.Faint)
					})
					ui.Text(c, entry.desc).FontSize(10.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
				})
				if row.Hovered() {
					row.Background(p.Hover)
				}
				if row.Clicked() {
					a.settingsPage = entry.page
					a.settingsSearch = ""
					c.Invalidate()
				}
			}
		})
	})
}

// settingsJSONDrawer is the settings.json side panel.
func (a *App) settingsJSONDrawer(c *ui.Context, writeErr *string) {
	if !a.settingsJSONOpen {
		return
	}
	p := a.settingsPalette()
	data, err := json.MarshalIndent(a.settingsValues, "", "  ")
	if err != nil {
		data = []byte(fmt.Sprintf("// %v", err))
	}
	body := string(data)
	ui.Overlay(c, func() {
		backdrop := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(hexa(0x000000, 0.22)).Label(t("关闭设置 JSON", "Close settings JSON"))
		if backdrop.Clicked() {
			a.settingsJSONOpen = false
		}
		panel := ui.Column(c).Absolute().Right(0).Top(0).Bottom(0).Width(400).MaxWidthPercent(90).Background(p.SettingsSide).Border(1, p.Hairline).Shadow(-8, 0, 28, 0, hexa(0x000000, 0.22))
		panel.Children(func() {
			ui.Row(c).Height(46).PaddingX(14).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "settings.json").FontSize(13).Bold().TextColor(p.Ink)
				a.settingsPill(c, t("实时配置", "Live"), "accent")
				ui.Spacer(c).Grow(1)
				if a.settingsIconButton(c, "copy", t("复制", "Copy"), "ghost") {
					c.WriteClipboard(body)
				}
				if a.settingsIconButton(c, "x", t("关闭", "Close"), "ghost") {
					a.settingsJSONOpen = false
				}
			})
			ui.Box(c).Height(1).Background(p.Hairline)
			ui.Scroll(c).Grow(1).MinHeight(0).Padding(12, 14).Children(func() {
				ui.Text(c, body).FontSize(11.5).TextColor(p.Ink).PreserveSpaces()
			})
		})
	})
}

// chooseSettingsDirectory picks a directory for a settings path and stores it.
func (a *App) chooseSettingsDirectory(c *ui.Context, path []string, writeErr *string) {
	a.chooseSettingsDirectoryInto(c, path, "", writeErr)
}

// chooseSettingsDirectoryInto picks a directory and writes it to path, or
// through apply when the value is not a plain setting key.
func (a *App) chooseSettingsDirectoryInto(c *ui.Context, path []string, title string, writeErr *string) {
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
	a.settingsWrite(c, settingsPatch(path, paths[0]), writeErr)
}
