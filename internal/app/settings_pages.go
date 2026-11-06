package app

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

func (a *App) settingsGeneralPage(c *ui.Context, writeErr *string) {
	p := a.palette
	a.settingsGroup(c, func() {
		modes := []settingsChoice{
			{t("跟随系统", "Follow System"), "system"},
			{t("浅色", "Light"), "light"},
			{t("深色", "Dark"), "dark"},
		}
		a.settingsSelectField(c, t("外观", "Appearance"), []string{"appearance"}, modes,
			settingsString(a.settingsValues, "appearance"), settingsKeepValue, writeErr)
		languages := []settingsChoice{
			{t("跟随系统", "Follow System"), ""},
			{t("简体中文", "Simplified Chinese"), "zh-Hans"},
			{"English", "en"},
		}
		a.settingsRow(c, t("语言", "Language"), "", func() {
			a.settingsValueMenu(c, settingsString(a.settingsValues, "language"), languages, func(value string) {
				var stored any = value
				if value == "" {
					stored = nil // an absent key follows the system; "" is not a language
				}
				a.settingsWrite(c, settingsPatch([]string{"language"}, stored), writeErr)
			})
		})

		behaviors := []settingsChoice{
			{t("恢复上次项目", "Restore Last Project"), "restoreLastProject"},
			{t("显示欢迎页", "Show Welcome Page"), "showWelcome"},
		}
		a.settingsSelectField(c, t("启动行为", "Launch Behavior"), []string{"launchBehavior"}, behaviors,
			settingsString(a.settingsValues, "launchBehavior"), settingsKeepValue, writeErr)

		var agents []settingsChoice
		for _, kind := range launch.BuiltinKinds() {
			name := string(kind)
			if agent, err := launch.Builtin(kind); err == nil {
				name = agent.Name
			}
			agents = append(agents, settingsChoice{name, string(kind)})
		}
		a.settingsSelectField(c, t("默认 Agent", "Default Agent"), []string{"defaultSessionAgent"}, agents,
			settingsString(a.settingsValues, "defaultSessionAgent"), settingsKeepValue, writeErr)

	})
	ui.Text(c, t("亮 / 暗色会同时切换窗口、三栏与终端配色。任何时候都能用 ⇧⌘D 一键切换。", "Light and dark switch the window, the three columns and the terminal palette together. ⇧⌘D switches at any time.")).FontSize(11).TextColor(p.Faint).MaxLines(2)
}

func (a *App) settingsTerminalPage(c *ui.Context, writeErr *string) {
	a.settingsGroup(c, func() {
		shells := []settingsChoice{{t("系统默认", "System Default"), ""}}
		for _, shell := range (launch.Catalog{Machine: launch.Machine{}}).Installed() {
			shells = append(shells, settingsChoice{shell.Name, shell.Path})
		}
		a.settingsSelectField(c, t("面板 Shell", "Panel Shell"), []string{"terminal", "shell"}, shells,
			settingsString(a.settingsValues, "terminal", "shell"), func(v string) any {
				if v == "" {
					return nil
				}
				return v
			}, writeErr)
	})
	a.settingsFooter(c, t("底部面板中的终端将运行此 Shell，并在所选项目目录中启动。", "The terminal panel along the bottom edge runs this shell. It starts in the selected project's directory."))
	a.settingsSectionTitle(c, t("终端主题", "Terminal Theme"))
	a.settingsGroup(c, func() {
		ui.Column(c).PaddingY(10).PaddingStart(14).PaddingEnd(14).Gap(16).Children(func() {
			a.settingsThemeCards(c, t("浅色", "Light"), false, []string{"terminal", "themes", "light"}, writeErr)
			a.settingsThemeCards(c, t("深色", "Dark"), true, []string{"terminal", "themes", "dark"}, writeErr)
		})
	})
	a.settingsFooter(c, t("终端默认跟随窗口外观，因此亮色窗口里不会出现黑底终端。", "The terminal follows the window's appearance by default, so a light window never opens a black terminal."))
	a.settingsGroup(c, func() {
		a.settingsTextField(c, t("字体族", "Font Family"), t("留空跟随系统等宽字体", "Empty follows the system monospace font"), t("系统默认", "System Default"),
			[]string{"terminal", "fontName"}, true, writeErr)
		a.settingsStepper(c, t("字号", "Font Size"), "", []string{"terminal", "fontSize"},
			13, 9, 24, 1, 1, "%g px", writeErr)
		cursors := []settingsChoice{
			{t("闪烁方块", "Blinking Block"), "blinkBlock"}, {t("方块", "Block"), "block"},
			{t("闪烁竖线", "Blinking Bar"), "blinkBar"}, {t("竖线", "Bar"), "bar"},
			{t("闪烁下划线", "Blinking Underline"), "blinkUnderline"}, {t("下划线", "Underline"), "underline"},
		}
		a.settingsSelectField(c, t("光标", "Cursor"), []string{"terminal", "cursorStyle"}, cursors,
			settingsString(a.settingsValues, "terminal", "cursorStyle"), settingsKeepValue, writeErr)
		a.settingsIntStepper(c, t("滚动回看", "Scrollback"), t("保留的历史行数", "History lines kept"), []string{"terminal", "scrollbackLines"},
			10000, 1000, 100000, 1000, t(" 行", " lines"), writeErr)
	})
	a.settingsFooter(c, t("支持字体族名（如 JetBrains Mono、SF Mono）或字体文件名；也可直接输入 PostScript 名。", "Accepts a family name (JetBrains Mono, SF Mono), a font file name, or a PostScript name."))
}

func (a *App) settingsNotificationsPage(c *ui.Context, writeErr *string) {
	a.settingsGroup(c, func() {
		a.settingsToggle(c, t("启用通知", "Enable Notifications"), t("会话停下且不是当前标签时提醒", "Alerts when a session stops and is not the active tab"), []string{"notifications", "isEnabled"}, true, writeErr)
		a.settingsStepper(c, t("安静阈值", "Quiet Threshold"), t("会话多久没有输出才算在等你", "How long a session must stay silent to count as waiting"), []string{"notifications", "quietThreshold"},
			8, 3, 60, 1, 1, t("%.0f 秒", "%.0f s"), writeErr)
		a.settingsToggle(c, t("等待标签着色", "Tint Waiting Tabs"), t("会话在等你时，标签上亮一个琥珀点", "Shows an amber dot on the tab when a session waits for you"), []string{"notifications", "showsBanner"}, true, writeErr)
	})
}

func (a *App) settingsAIPage(c *ui.Context, writeErr *string) {
	p := a.palette
	root := ui.Column(c).Gap(10)
	keyReady := ui.Local(root, "settings-ai-key", func() bool {
		return ai.NewKeyStore().Load() != ""
	})
	testNote := ui.Local(root, "settings-ai-test-note", func() string { return "" })
	testBusy := ui.Local(root, "settings-ai-test-busy", func() bool { return false })
	testOK := ui.Local(root, "settings-ai-test-ok", func() bool { return false })
	project, hasProject := a.project(a.activeProject)
	testDetail := t("用当前项目目录发一次 ping，验证服务器、模型与密钥", "Sends one ping from the current project to check the server, model and key")
	if !hasProject {
		testDetail = t("先添加并选中一个项目，测试会用它作为请求目录", "Add and select a project first; the test uses its directory")
	}
	root.Children(func() {
		a.settingsGroup(c, func() {
			a.settingsTextField(c, t("服务器", "Server"), t("只填 base URL，请求路径由 CodeBay 拼接", "Base URL only; CodeBay appends the request path"), ai.DefaultBaseURL,
				[]string{"ai", "baseURL"}, false, writeErr)
			a.settingsTextField(c, t("模型", "Model"), "", "gpt-4o-mini", []string{"ai", "model"}, false, writeErr)
			a.settingsStepper(c, t("温度", "Temperature"), "", []string{"ai", "temperature"},
				ai.DefaultTemperature, ai.MinTemperature, ai.MaxTemperature, 0.1, 1, "%.1f", writeErr)
			a.settingsIntStepper(c, t("回复上限", "Max Reply Tokens"), t("单次回复的 token 上限", "Token limit for one reply"), []string{"ai", "maxTokens"},
				ai.DefaultMaxTokens, ai.MinMaxTokens, ai.MaxMaxTokens, 256, " tokens", writeErr)
			keyLabel, keyColor := t("未配置", "Not Configured"), p.Faint
			if *keyReady {
				keyLabel, keyColor = t("已配置", "Configured"), p.Green
			}
			draft := ui.Local(root, "settings-ai-key-draft", func() string { return "" })
			ui.Field(c, t("API 密钥", "API Key"), func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Width(6).Height(6).Radius(3).Background(keyColor)
					ui.Text(c, keyLabel).FontSize(12).TextColor(keyColor)
					ui.TextInput(c, draft).Password().Placeholder("sk-…").Grow(1)
					if ui.Button(c, t("保存", "Save")).Clicked() {
						store := ai.NewKeyStore()
						if err := store.Save(*draft); err != nil {
							*writeErr = t("保存密钥失败：", "Could not save the key: ") + err.Error()
						} else {
							*draft = ""
							*keyReady = store.Load() != ""
						}
					}
					if *keyReady {
						if ui.Button(c, t("清除", "Clear")).Clicked() {
							if err := ai.NewKeyStore().Save(""); err == nil {
								*keyReady = false
							}
						}
					}
				})
			}).Description(t("密钥保存在数据目录的 ai-key 文件（0600），不写入 settings.json", "The key is stored in the data directory's ai-key file (0600), not in settings.json"))
		})
		ui.Field(c, t("连接", "Connection"), func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if ui.Button(c, t("测试连接", "Test Connection")).Disabled(!hasProject || *testBusy).Clicked() && hasProject && !*testBusy {
					*testBusy = true
					*testOK = false
					*testNote = t("正在连接…", "Connecting…")
					settings := a.aiSettings()
					directory := project.Path
					go func() {
						_, err := a.aiComplete(map[string]any{
							"mode":      "rewrite",
							"draft":     "ping",
							"directory": directory,
							"settings":  settings,
						}, 20*time.Second)
						a.post(func() {
							*testBusy = false
							*testOK = err == nil
							if err != nil {
								*testNote = t("连接失败：", "Connection failed: ") + err.Error()
								return
							}
							*testNote = t("连接正常", "Connection OK")
						})
					}()
				}
				if *testNote != "" {
					color := p.Red
					switch {
					case *testBusy:
						color = p.Muted
					case *testOK:
						color = p.Green
					}
					ui.Text(c, *testNote).FontSize(11).TextColor(color).MaxLines(2)
				}
			})
		}).Description(testDetail)
	})
}

func (a *App) settingsAgentsPage(c *ui.Context, writeErr *string) {
	root := ui.Column(c).Gap(10)
	installs := ui.Local(root, "settings-agent-installs", func() map[string]string {
		return settingsAgentInstalls(a.settingsValues)
	})
	root.Children(func() {
		a.settingsAgentsHeader(c, *installs)
		a.settingsGroup(c, func() {
			for _, kind := range launch.BuiltinKinds() {
				a.settingsAgentRow(c, kind, *installs, writeErr)
			}
		})
		a.settingsCustomAgentSection(c)
		a.settingsPluginSection(c)
	})
}

// settingsAgentsHeader is the Agents page's own head: what the page is for,
// then the controls over the list, as the Swift page draws them.
func (a *App) settingsAgentsHeader(c *ui.Context, installs map[string]string) {
	p := a.palette
	ui.Column(c).Gap(10).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, "Agents").FontSize(22).Bold().TextColor(p.Ink)
			ui.Text(c, t("管理和配置你使用的 AI 编程助手", "Manage and configure the AI coding agents you use.")).
				FontSize(12.5).TextColor(p.Muted)
		})
		ui.Row(c).Height(30).Gap(10).AlignItems(ui.Center).Children(func() {
			search := ui.Row(c).Height(28).PaddingStart(8).PaddingEnd(8).Gap(5).
				Radius(rowRadius).Background(p.Chip).AlignItems(ui.Center)
			search.Children(func() {
				if svg := Chrome("search"); svg != nil {
					ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
				}
				ui.TextInput(c, &a.agentQuery).Placeholder(t("搜索 Agent…", "Search agents…")).
					FontSize(12).Width(180).Border(1, p.Chip)
			})
			ui.Spacer(c)
			a.settingsValueMenu(c, a.agentFilter, []settingsChoice{
				{t("全部", "All"), ""},
				{t("已安装", "Installed"), "installed"},
				{t("未安装", "Missing"), "missing"},
			}, func(value string) { a.agentFilter = value })
			a.settingsChipButton2(c, t("添加 Agent", "Add Agent"), func() { a.customOpen = true })
		})
	})
}

// settingsChipButton2 is a chip button that reports its own click, for controls
// that live outside a settings row.
func (a *App) settingsChipButton2(c *ui.Context, label string, run func()) {
	p := a.palette
	chip := ui.Row(c).Height(28).PaddingStart(10).PaddingEnd(10).Gap(5).
		Radius(rowRadius).Background(p.Chip).AlignItems(ui.Center)
	if chip.Hovered() {
		chip.Background(p.ChipHover)
	}
	chip.Children(func() {
		if svg := Chrome("plus"); svg != nil {
			ui.Icon(c, svg).Size(11, 11).TextColor(p.Muted)
		}
		ui.Text(c, label).FontSize(12).TextColor(p.Ink)
	})
	if chip.Clicked() {
		run()
	}
}

// agentVisible reports whether the page's query and filter keep this agent.
func (a *App) agentVisible(kind launch.Kind, installs map[string]string) bool {
	name := string(kind)
	if agent, err := launch.Builtin(kind); err == nil {
		name = agent.Name
	}
	if query := strings.ToLower(strings.TrimSpace(a.agentQuery)); query != "" &&
		!strings.Contains(strings.ToLower(name), query) {
		return false
	}
	_, installed := installs[string(kind)]
	switch a.agentFilter {
	case "installed":
		return installed
	case "missing":
		return !installed
	}
	return true
}

func (a *App) settingsAgentRow(c *ui.Context, kind launch.Kind, installs map[string]string, writeErr *string) {
	if !a.agentVisible(kind, installs) {
		return
	}
	p := a.palette
	name, executable := string(kind), string(kind)
	if agent, err := launch.Builtin(kind); err == nil {
		name, executable = agent.Name, agent.Executable
	}
	on := a.agentEnabled(string(kind))
	command := a.agentSettings(string(kind)).ExecutablePath
	// One card holds every agent, divided by hairlines, as the Swift page lists them.
	if a.settingsRows > 0 {
		ui.Box(c).Height(0.5).Background(p.Separator)
	}
	a.settingsRows++
	ui.Column(c).Padding(10, 14).Gap(8).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, name).FontSize(12).Bold().TextColor(p.Ink)
			status, color := t("未安装", "Not Installed"), p.Faint
			path, installed := installs[string(kind)]
			if installed {
				status, color = t("已安装", "Installed"), p.Green
			}
			ui.Text(c, status).FontSize(10).TextColor(color)
			if installed {
				ui.Text(c, shorten(path)).FontSize(10).TextColor(p.Faint).MaxWidth(200).Ellipsis("…")
			}
			ui.Spacer(c)
			if ui.Switch(c, &on).Label(name).Changed() {
				a.settingsWrite(c, map[string]any{
					"agents": settingsWithAgentField(a.settingsValues, string(kind), "isEnabled", on),
				}, writeErr)
			}
		})
		if ui.TextInput(c, &command).Placeholder(t("默认：", "Default: ") + executable).Changed() {
			var stored any = command
			if command == "" {
				stored = nil
			}
			a.settingsWrite(c, map[string]any{
				"agents": settingsWithAgentField(a.settingsValues, string(kind), "executablePath", stored),
			}, writeErr)
		}
	})
}

// settingsAgentInstalls resolves each built-in's executable once per page
// mount; an executablePath override wins over the built-in name.
func settingsAgentInstalls(values map[string]any) map[string]string {
	resolver := launch.Machine{}.Resolver()
	installs := map[string]string{}
	for _, kind := range launch.BuiltinKinds() {
		agent, err := launch.Builtin(kind)
		if err != nil {
			continue
		}
		name := agent.Executable
		if override := settingsString(settingsAgentEntry(values, string(kind)), "executablePath"); override != "" {
			name = override
		}
		if path, err := resolver.Resolve(name); err == nil {
			installs[string(kind)] = path
		}
	}
	return installs
}

func (a *App) settingsFloatingPage(c *ui.Context, writeErr *string) {
	p := a.palette
	keyCode := settingsInt(a.settingsValues, floatingDefaultKeyCode, "floating", "hotkey", "keyCode")
	modifiers := settingsInt(a.settingsValues, floatingDefaultModifiers, "floating", "hotkey", "modifiers")
	hotkey := t("未设置", "Not Set")
	if keyCode > 0 {
		hotkey = floatingHotkeyLabel(keyCode, modifiers)
	}
	statusColor := p.Faint
	if floating.hotkey.problem != "" {
		statusColor = p.Red
	}
	a.settingsGroup(c, func() {
		enabled := settingsBool(a.settingsValues, true, "floating", "isEnabled")
		ui.Field(c, t("启用悬浮窗", "Enable Floating Window"), func() {
			if ui.Switch(c, &enabled).Changed() {
				a.settingsWrite(c, settingsPatch([]string{"floating", "isEnabled"}, enabled), writeErr)
				a.reregisterFloatingHotkey()
			}
		})
		ui.Field(c, t("热键", "Hotkey"), func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, hotkey).FontSize(12).TextColor(p.Ink).Selectable()
				ui.Text(c, a.floatingStatusText()).FontSize(10).TextColor(statusColor).Selectable()
				ui.Spacer(c)
				if ui.Button(c, t("恢复默认 ", "Reset to ")+floatingHotkeyLabel(floatingDefaultKeyCode, floatingDefaultModifiers)).FontSize(11).Clicked() {
					a.settingsWrite(c, settingsPatch([]string{"floating", "hotkey"}, map[string]any{
						"keyCode":   floatingDefaultKeyCode,
						"modifiers": floatingDefaultModifiers,
					}), writeErr)
					a.reregisterFloatingHotkey()
				}
			})
		}).Description(t("热键只读；要换组合改 settings.json 的 floating.hotkey（Carbon 键码与修饰位），重启后生效", "The hotkey is read-only; edit floating.hotkey (Carbon key code and modifiers) in settings.json and restart"))
		a.settingsStepper(c, t("窗口不透明度", "Window Opacity"), "", []string{"floating", "sheetOpacity"},
			floatingDefaultSheetOpacity, floatingMinSheetOpacity, floatingMaxSheetOpacity, 0.05, 100, "%.0f%%", writeErr)
		a.settingsStepper(c, t("终端不透明度", "Terminal Opacity"), "", []string{"floating", "glassOpacity"},
			floatingDefaultGlassOpacity, floatingMinGlassOpacity, floatingMaxGlassOpacity, 0.05, 100, "%.0f%%", writeErr)
		a.settingsToggle(c, t("玻璃效果", "Glass Effect"), t("需重建窗口，下次呼出生效", "Needs a window rebuild; applies on the next summon"), []string{"floating", "usesGlass"}, true, writeErr)
	})
	// Writes above land during this render, so the panel picks them up now.
	a.applyFloatingAppearance()
}

func (a *App) settingsProjectsPage(c *ui.Context, writeErr *string) {
	a.settingsGroup(c, func() {
		a.settingsToggle(c, t("自动扫描会话", "Scan Sessions Automatically"), "", []string{"autoScan"}, true, writeErr)
		a.settingsToggle(c, t("自动索引新项目", "Index New Projects Automatically"), "", []string{"autoScanDefaultDirectoryForNewProjects"}, true, writeErr)
		a.settingsTextField(c, t("默认项目目录", "Default Project Directory"), "", "", []string{"defaultProjectDirectory"}, true, writeErr)
		a.settingsIgnoreRulesField(c, writeErr)
	})
}

// settingsIgnoreRulesField edits the ignore list as one comma-separated line.
func (a *App) settingsIgnoreRulesField(c *ui.Context, writeErr *string) {
	value := strings.Join(settingsRuleList(a.settingsValues), ", ")
	a.settingsRow(c, t("忽略规则（逗号分隔）", "Ignore Rules (comma-separated)"), "", func() {
		if !ui.TextInput(c, &value).Width(240).Changed() {
			return
		}
		a.settingsWrite(c, settingsPatch([]string{"ignoreRules"}, settingsSplitRules(value)), writeErr)
	})
}

func settingsRuleList(values map[string]any) []string {
	raw, _ := settingsValue(values, "ignoreRules").([]any)
	rules := make([]string, 0, len(raw))
	for _, item := range raw {
		if rule, ok := item.(string); ok {
			rules = append(rules, rule)
		}
	}
	return rules
}

func settingsSplitRules(value string) []string {
	rules := []string{}
	for _, part := range strings.Split(value, ",") {
		if rule := strings.TrimSpace(part); rule != "" {
			rules = append(rules, rule)
		}
	}
	return rules
}

func (a *App) settingsAdvancedPage(c *ui.Context, writeErr *string) {
	a.settingsGroup(c, func() {
		levels := []settingsChoice{{"debug", "debug"}, {"info", "info"}, {"warning", "warning"}, {"error", "error"}}
		a.settingsSelectField(c, t("日志级别", "Log Level"), []string{"logLevel"}, levels,
			settingsString(a.settingsValues, "logLevel"), settingsKeepValue, writeErr)
		a.settingsTextField(c, t("数据目录覆盖", "Data Directory Override"), "", "", []string{"dataDirectoryOverride"}, true, writeErr)
		a.settingsRow(c, t("重建索引", "Rebuild Index"), "", func() {
			if a.settingsChipButton(c, t("重建", "Rebuild")) {
				a.rescan()
			}
		})
	})
	a.settingsGroup(c, func() {
		a.settingsRow(c, t("日志文件", "Log file"), settingsLogFileValue(), func() {})
		a.settingsRow(c, t("Agent 搜索路径", "Agent search paths"), settingsSearchPathsValue(), func() {})
	})
}

// settingsLogFileValue is the daemon's diagnostics file when one exists; the
// app itself writes no log file.
func settingsLogFileValue() string {
	dir, err := mygo.App.Path(mygo.PathLogs)
	if err != nil {
		return t("未启用", "Not enabled")
	}
	file := filepath.Join(dir, "daemon.log")
	if _, err := os.Stat(file); err != nil {
		return t("未启用", "Not enabled")
	}
	return file
}

// settingsSearchPathsValue lists the first agent lookup directories, as the Swift settings do.
func settingsSearchPathsValue() string {
	paths := launch.Machine{}.Resolver().SearchPaths()
	if len(paths) > 6 {
		paths = paths[:6]
	}
	return strings.Join(paths, " · ")
}

// settingsChipButton is the small grey button the Swift settings use for actions;
// it reports a click.
func (a *App) settingsChipButton(c *ui.Context, label string) bool {
	p := a.palette
	chip := ui.Row(c).PaddingY(4).PaddingStart(10).PaddingEnd(10).Radius(rowRadius).Background(p.Chip).AlignItems(ui.Center)
	if chip.Hovered() {
		chip.Background(p.ChipHover)
	}
	chip.Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(p.Ink)
	})
	return chip.Clicked()
}
