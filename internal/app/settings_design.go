package app

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Settings use the inspector's surfaces and the navigation drawer's states.
// Its content ground matches the group chat message area and its navigation
// sidebar matches the group chat list drawer.
func (a *App) settingsPalette() Palette {
	p := a.palette
	p.SettingsGround, p.SettingsSide = workspaceContentGround(p), p.Drawer
	p.PopoverGround, p.Chip = p.Surface, p.Raised
	p.Label, p.Faint = p.Muted, p.DrawerFaint
	p.Edge, p.Separator = p.Hairline, p.Hairline
	p.Hover, p.Selection = p.DrawerHover, p.SelectedRow
	p.Ring, p.Accent = hexaAlpha(p.Brand, 0.5), p.Brand
	return p
}

// settingsSwitch is a Switch painted with the settings accent.
func (a *App) settingsSwitch(on *bool) ui.Element {
	return a.switchControl(on)
}

// settingsPageHeader is the title block every settings page opens with.
func (a *App) settingsPageHeader(title, subtitle string, trailing func()) {
	// The page title is owned by the fixed settings window header. Keep real
	// explanatory text and feature-specific actions, without duplicating titles.
	if subtitle == "" && trailing == nil {
		return
	}
	p := a.settingsPalette()
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
		if subtitle != "" {
			ui.Text(subtitle).Style(s.Grow(1), s.MinWidth(100), s.FontSize(12), s.LineHeight(1.55), s.TextColor(p.Muted), s.MaxLines(3))
		} else {
			ui.Spacer()
		}
		if trailing != nil {
			trailing()
		}
	})
}

// settingsSectionHead is a section title with an optional trailing control.
func (a *App) settingsSectionHead(title string, trailing func()) {
	p := a.settingsPalette()
	ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Padding(0, 2)).Children(func() {
		ui.Text(title).Style(s.FontSize(12), s.FontWeight(550), s.TextColor(p.Muted), s.Grow(1))
		if trailing != nil {
			trailing()
		}
	})
}

// settingsCard is a rounded bordered card; rows inside share the top rule.
func (a *App) settingsCard(children func()) {
	p := a.settingsPalette()
	a.settingsRows = 0
	panelCard(ui.Column(), p).Style(s.Width(s.Fill), s.Radius(9), s.Overflow(s.Clip)).Children(children)
}

// settingsSection pairs a section title, a card and an optional footnote.
func (a *App) settingsSection(title, note string, children func()) {
	p := a.settingsPalette()
	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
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
	look, fg := panelPlainStyle(p), p.Ink
	switch kind {
	case "primary":
		look, fg = panelPrimaryStyle(p), p.primaryInk()
	case "ghost":
		look, fg = s.Of(s.Radius(panelControlRadius), s.Hover(s.Background(p.DrawerHover))), p.Muted
	case "danger":
		look, fg = panelDangerStyle(p), p.dangerInk()
	}
	h := float32(panelControlHeight)
	if small {
		h = 26
	}
	btn := ui.Row().Style(s.Height(h), s.Padding(0, 12, 0, 12), look, s.Gap(5), s.Align(s.Center)).Label(label).Children(func() {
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
	in := panelTextInput(p, v).OnChange(func() { *value = v.Peek() })
	in.Placeholder(placeholder).Style(s.FontSize(12.5), modalFieldStyle(p), s.Padding(5, 10))
	if width > 0 {
		in.Style(s.Width(width))
	}
	return in
}

// settingsSegmented is the design's segmented control; pick receives the value.
func (a *App) settingsSegmented(choices []settingsChoice, current string, pick func(string)) {
	p := a.settingsPalette()
	panelSegmentGroup(p).Children(func() {
		for _, choice := range choices {
			item := panelChoice(p, choice.label, choice.value == current, regularChoice)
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
		ui.Row().Style(s.Height(56), s.Radius(7), s.Overflow(s.Clip), s.BorderWidth(1), s.BorderColor(p.Hairline)).Children(func() {
			preview := func(dark bool) {
				look := Light()
				if dark {
					look = Dark()
				}
				ui.Row().Style(s.Grow(1), s.Basis(0), s.Background(workspaceContentGround(look)), s.MinWidth(0)).Children(func() {
					ui.Column().Style(s.Width(s.Percent(34)), s.Background(look.Drawer), s.Padding(6, 4), s.Gap(4)).Children(func() {
						for i := 0; i < 3; i++ {
							bg := look.SelectedRow
							if i > 0 {
								bg = hexaAlpha(look.Muted, .14)
							}
							ui.Box().Style(s.Width(s.Fill), s.Height(5), s.Radius(2), s.Background(bg))
						}
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(6, 7), s.Gap(4)).Children(func() {
						ui.Box().Style(s.Width(s.Percent(60)), s.Height(5), s.Radius(2), s.Background(look.Brand))
						ui.Box().Style(s.Width(s.Percent(78)), s.Height(5), s.Radius(2), s.Background(look.Hairline))
						ui.Box().Style(s.Width(s.Percent(65)), s.Height(5), s.Radius(2), s.Background(look.Hairline))
						ui.Spacer()
						ui.Box().Style(s.Width(s.Fill), s.Height(11), s.Radius(3), s.Background(look.Surface), s.BorderWidth(1), s.BorderColor(look.Hairline))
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
			icon := "monitor"
			if mode == "light" {
				icon = "sun"
			}
			if mode == "dark" {
				icon = "moon"
			}
			if svg := Chrome(icon); svg != nil {
				ui.Icon(svg).Style(s.Width(14), s.Height(14), s.TextColor(p.Muted))
			}
			ui.Text(label).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1))
			if selected {
				if svg := Chrome("check"); svg != nil {
					ui.Icon(svg).Style(s.Width(14), s.Height(14), s.TextColor(p.Brand))
				}
			}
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
		{settingsPageIndex("general"), t("外观", "Appearance"), t("主题 浅色 深色 我的头像 启动行为 启动页 语言 软件更新 网络代理", "Theme light dark my avatar startup language update proxy")},
		{settingsPageIndex("agents"), "Agents", t("Agent CLI 引擎 启用 安装 路径 参数 镜像 默认 Agent 默认项 Claude Codex OpenCode DeepSeek Antigravity", "Enable path default Agent installs and engines")},
		{settingsPageIndex("terminal"), t("终端主题", "Terminal theme"), t("Shell 字体 光标 滚动回看", "Shell font cursor scrollback")},
		{settingsPageIndex("editor"), t("编辑器", "Editor"), t("字号 字体 行号 缩进 保存", "Font line numbers indent save")},
		{settingsPageIndex("lsp"), t("语言服务", "Language Servers"), t("LSP 格式化器 手动安装", "LSP formatters manual install")},
		{settingsPageIndex("notifications"), t("通知与提醒", "Notifications & reminders"), t("免打扰 横幅 提示音 审批 测试通知 额度阈值", "Do not disturb banner sound approvals quota threshold test notification")},
		{settingsPageIndex("im"), t("IM 设置", "IM Settings"), t("飞书 Feishu 机器人配置 扫码登录 连接状态 绑定 授权 同步", "Feishu bot credentials QR login connection status")},
		{settingsPageIndex("chat"), t("聊天与协作", "Chat & Collaboration"), t("群聊 消息呈现 消息字号 头像 时间 执行记录 快捷发送 协作摘要 列表密度 预览", "Chat message style message text size avatar time execution send collaboration list density preview")},
		{settingsPageIndex("ai"), "AI", t("模型 API 密钥 推理 补全", "Model API key completion inference")},
		{settingsPageIndex("projects"), t("项目与 Git", "Projects & Git"), t("扫描 忽略规则 远程 SSH", "Scan ignore rules remote SSH")},
		{settingsPageIndex("advanced"), t("高级", "Advanced"), t("日志级别 数据目录 搜索路径 诊断 重建索引", "Log level data dir search paths diagnostics index")},
		{settingsPageIndex("daemon"), t("后台服务", "Background service"), t("启动 重启 Daemon 运行状态", "Start restart Daemon status")},
		{settingsPageIndex("mesh"), t("工作空间 Mesh", "Workspace Mesh"), t("节点 组网 SSH 同步 服务器", "Node SSH sync server")},
		{settingsPageIndex("pairing"), t("手机配对", "Phone pairing"), t("设备 权限 扫码 中继", "Device permission QR relay")},
		{settingsPageIndex("quota"), t("订阅与额度", "Subscriptions & quota"), t("用量 余额 Token", "Usage credit token")},
		{settingsPageIndex("tasks"), t("后台任务与日志", "Tasks & logs"), t("错误 任务 进度", "Error task progress")},
		{settingsPageIndex("inbox"), t("通知中心", "Notification center"), t("告警 审批 追问", "Alert approval question")},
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
		page := settingsPages[entry.page]
		hay := strings.ToLower(entry.title + " " + entry.desc + " " + page.zh + " " + page.en + " " + settingsDisplayTitle(page))
		// IM's brand is recognizable in either language regardless of UI locale.
		if page.key == "im" {
			hay += " 飞书 feishu 机器人 bot 扫码 qr"
		}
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
		panel := ui.Column().Style(s.Position(s.Absolute), s.Left(10), s.Top(88), s.Width(200), floatingPanel(p), s.Overflow(s.Clip), s.Padding(4), s.Gap(1))
		panel.Children(func() {
			if len(results) == 0 {
				ui.Text(t("没有匹配的设置", "No matching settings")).Style(s.FontSize(11.5), s.TextColor(p.Faint), s.Padding(6, 8))
				return
			}
			ui.ScrollView().TrackScroll(a.scrollState("settings-search-overlay")).Style(s.Width(s.Fill), s.MaxHeight(320)).Children(func() {
				for _, entry := range results {
					row := ui.Column().Style(s.Padding(6, 8), s.Radius(panelControlRadius), s.Gap(1)).Label(entry.title).Children(func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Text(entry.title).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
							ui.Text(settingsPages[entry.page].title()).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
						})
						ui.Text(entry.desc).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
					})
					row.Style(s.Hover(s.Background(p.Hover)))
					row.OnClick(func() {
						a.navigateSettingsPage(entry.page)
					})
				}
			})
		})
	})
}

// settingsJSONDialog shows the current configuration in a scrollable dialog.
func (a *App) settingsJSONDialog() {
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
	panelDialog(bindUI(&a.settingsJSONOpen), func(panel ui.Element) {
		panel.Style(s.Width(dialogWidth(560, dialogFrame)), s.MaxWidth(s.Percent(100)), s.Height(dialogHeight(680, dialogFrame)), s.Padding(0), s.Gap(0), s.Overflow(s.Clip))
		panel.Children(func() {
			ui.Row().Style(s.Height(46), s.Padding(0, 14, 0, 14), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text("settings.json").Style(desktopDialogTitle(p))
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
			ui.ScrollView().TrackScroll(a.scrollState("settings-json-dialog")).Style(s.Grow(1), s.MinHeight(0), s.Padding(12, 14)).Children(func() {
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
