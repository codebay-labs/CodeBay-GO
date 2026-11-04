package app

import (
	"runtime/debug"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

func (a *App) settingsGeneralPage(c *ui.Context, writeErr *string) {
	p := a.palette
	settingsTitle(c, p, "通用", "语言、启动行为与默认 Agent")
	ui.Form(c, func() {
		languages := []settingsChoice{
			{"跟随系统", ""},
			{"简体中文", "zh-Hans"},
			{"English", "en"},
		}
		a.settingsSelectField(c, "语言", []string{"language"}, languages,
			settingsString(a.settingsValues, "language"), func(value string) any {
				if value == "" {
					return nil // absent follows the system; "" is not a language
				}
				return value
			}, writeErr)

		behaviors := []settingsChoice{
			{"恢复上次项目", "restoreLastProject"},
			{"显示欢迎页", "showWelcome"},
		}
		a.settingsSelectField(c, "启动行为", []string{"launchBehavior"}, behaviors,
			settingsString(a.settingsValues, "launchBehavior"), settingsKeepValue, writeErr)

		var agents []settingsChoice
		for _, kind := range launch.BuiltinKinds() {
			name := string(kind)
			if agent, err := launch.Builtin(kind); err == nil {
				name = agent.Name
			}
			agents = append(agents, settingsChoice{name, string(kind)})
		}
		a.settingsSelectField(c, "默认 Agent", []string{"defaultSessionAgent"}, agents,
			settingsString(a.settingsValues, "defaultSessionAgent"), settingsKeepValue, writeErr)

		a.settingsToggle(c, "自动扫描会话", "启动时扫描各项目的会话目录", []string{"autoScan"}, true, writeErr)
	})
}

func (a *App) settingsAppearancePage(c *ui.Context, writeErr *string) {
	p := a.palette
	settingsTitle(c, p, "外观", "切换立即生效；系统模式跟随桌面的深浅色")
	ui.Form(c, func() {
		modes := []settingsChoice{
			{"跟随系统", "system"},
			{"浅色", "light"},
			{"深色", "dark"},
		}
		a.settingsSelectField(c, "模式", []string{"appearance"}, modes,
			settingsString(a.settingsValues, "appearance"), settingsKeepValue, writeErr)
	})
}

func (a *App) settingsTerminalPage(c *ui.Context, writeErr *string) {
	p := a.palette
	settingsTitle(c, p, "终端", "字体、光标与回看；主题与 Swift 版共用")
	ui.Form(c, func() {
		a.settingsTextField(c, "字体族", "留空跟随系统等宽字体", "系统默认",
			[]string{"terminal", "fontName"}, true, writeErr)
		a.settingsStepper(c, "字号", "", []string{"terminal", "fontSize"},
			13, 9, 24, 1, 1, "%g px", writeErr)
		cursors := []settingsChoice{
			{"闪烁方块", "blinkBlock"}, {"方块", "block"},
			{"闪烁竖线", "blinkBar"}, {"竖线", "bar"},
			{"闪烁下划线", "blinkUnderline"}, {"下划线", "underline"},
		}
		a.settingsSelectField(c, "光标", []string{"terminal", "cursorStyle"}, cursors,
			settingsString(a.settingsValues, "terminal", "cursorStyle"), settingsKeepValue, writeErr)
		a.settingsIntStepper(c, "滚动回看", "保留的历史行数", []string{"terminal", "scrollbackLines"},
			10000, 1000, 100000, 1000, " 行", writeErr)
		a.settingsSelectField(c, "浅色主题", []string{"terminal", "themes", "light"}, settingsTerminalThemes,
			settingsString(a.settingsValues, "terminal", "themes", "light"), settingsKeepValue, writeErr)
		a.settingsSelectField(c, "深色主题", []string{"terminal", "themes", "dark"}, settingsTerminalThemes,
			settingsString(a.settingsValues, "terminal", "themes", "dark"), settingsKeepValue, writeErr)
	})
}

func (a *App) settingsNotificationsPage(c *ui.Context, writeErr *string) {
	p := a.palette
	settingsTitle(c, p, "通知", "会话停止输出时提醒")
	ui.Form(c, func() {
		a.settingsToggle(c, "启用通知", "", []string{"notifications", "isEnabled"}, true, writeErr)
		a.settingsStepper(c, "安静阈值", "会话多久没有输出才算停止", []string{"notifications", "quietThreshold"},
			8, 3, 60, 1, 1, "%.0f 秒", writeErr)
		a.settingsToggle(c, "播放声音", "", []string{"notifications", "playsSound"}, true, writeErr)
		a.settingsToggle(c, "等待标签着色", "", []string{"notifications", "showsBanner"}, true, writeErr)
	})
}

func (a *App) settingsAIPage(c *ui.Context, writeErr *string) {
	p := a.palette
	root := ui.Column(c).Gap(10)
	keyReady := ui.Local(root, "settings-ai-key", func() bool {
		return ai.NewKeyStore().Load() != ""
	})
	root.Children(func() {
		settingsTitle(c, p, "AI", "OpenAI 兼容服务器，供改写提示与生成提交信息使用")
		ui.Form(c, func() {
			a.settingsTextField(c, "服务器", "只填 base URL，请求路径由 CodeBay 拼接", ai.DefaultBaseURL,
				[]string{"ai", "baseURL"}, false, writeErr)
			a.settingsTextField(c, "模型", "", "gpt-4o-mini", []string{"ai", "model"}, false, writeErr)
			a.settingsStepper(c, "温度", "", []string{"ai", "temperature"},
				ai.DefaultTemperature, ai.MinTemperature, ai.MaxTemperature, 0.1, 1, "%.1f", writeErr)
			a.settingsIntStepper(c, "回复上限", "单次回复的 token 上限", []string{"ai", "maxTokens"},
				ai.DefaultMaxTokens, ai.MinMaxTokens, ai.MaxMaxTokens, 256, " tokens", writeErr)
			keyLabel, keyColor := "未配置", p.Faint
			if *keyReady {
				keyLabel, keyColor = "已配置", p.Green
			}
			draft := ui.Local(root, "settings-ai-key-draft", func() string { return "" })
			ui.Field(c, "API 密钥", func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Width(6).Height(6).Radius(3).Background(keyColor)
					ui.Text(c, keyLabel).FontSize(12).TextColor(keyColor)
					ui.TextInput(c, draft).Password().Placeholder("sk-…").Grow(1)
					if ui.Button(c, "保存").Clicked() {
						store := ai.NewKeyStore()
						if err := store.Save(*draft); err != nil {
							*writeErr = "保存密钥失败：" + err.Error()
						} else {
							*draft = ""
							*keyReady = store.Load() != ""
						}
					}
					if *keyReady {
						if ui.Button(c, "清除").Clicked() {
							if err := ai.NewKeyStore().Save(""); err == nil {
								*keyReady = false
							}
						}
					}
				})
			}).Description("密钥保存在数据目录的 ai-key 文件（0600），不写入 settings.json")
		})
	})
}

func (a *App) settingsAgentsPage(c *ui.Context, writeErr *string) {
	p := a.palette
	root := ui.Column(c).Gap(10)
	installs := ui.Local(root, "settings-agent-installs", func() map[string]string {
		return settingsAgentInstalls(a.settingsValues)
	})
	root.Children(func() {
		settingsTitle(c, p, "Agents", "内置 Agent 的安装状态、启用开关与可执行文件覆盖")
		for _, kind := range launch.BuiltinKinds() {
			a.settingsAgentRow(c, kind, *installs, writeErr)
		}
		a.settingsCustomAgentSection(c)
	})
}

func (a *App) settingsAgentRow(c *ui.Context, kind launch.Kind, installs map[string]string, writeErr *string) {
	p := a.palette
	name, executable := string(kind), string(kind)
	if agent, err := launch.Builtin(kind); err == nil {
		name, executable = agent.Name, agent.Executable
	}
	entry := settingsAgentEntry(a.settingsValues, string(kind))
	on, _ := entry["isEnabled"].(bool)
	command := settingsString(entry, "executablePath")
	ui.Column(c).Padding(10, 12).Gap(8).Radius(rowRadius).Background(p.Raised).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, name).FontSize(12).Bold().TextColor(p.Ink)
			status, color := "未安装", p.Faint
			path, installed := installs[string(kind)]
			if installed {
				status, color = "已安装", p.Green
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
		if ui.TextInput(c, &command).Placeholder("默认：" + executable).Changed() {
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
	settingsTitle(c, p, "悬浮窗", "全局热键呼出的置顶会话窗口")
	keyCode := settingsInt(a.settingsValues, floatingDefaultKeyCode, "floating", "hotkey", "keyCode")
	modifiers := settingsInt(a.settingsValues, floatingDefaultModifiers, "floating", "hotkey", "modifiers")
	hotkey := "未设置"
	if keyCode > 0 {
		hotkey = floatingHotkeyLabel(keyCode, modifiers)
	}
	statusColor := p.Faint
	if floating.hotkey.problem != "" {
		statusColor = p.Red
	}
	ui.Form(c, func() {
		enabled := settingsBool(a.settingsValues, true, "floating", "isEnabled")
		ui.Field(c, "启用悬浮窗", func() {
			if ui.Switch(c, &enabled).Changed() {
				a.settingsWrite(c, settingsPatch([]string{"floating", "isEnabled"}, enabled), writeErr)
				a.reregisterFloatingHotkey()
			}
		})
		ui.Field(c, "热键", func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, hotkey).FontSize(12).TextColor(p.Ink).Selectable()
				ui.Text(c, a.floatingStatusText()).FontSize(10).TextColor(statusColor).Selectable()
			})
		}).Description("在 settings.json 的 floating.hotkey 中修改（Carbon 键码与修饰位），重启后生效")
		a.settingsStepper(c, "窗口不透明度", "", []string{"floating", "sheetOpacity"},
			0.4, 0.1, 1, 0.05, 100, "%.0f%%", writeErr)
		a.settingsStepper(c, "终端不透明度", "", []string{"floating", "glassOpacity"},
			0.6, 0.1, 1, 0.05, 100, "%.0f%%", writeErr)
		a.settingsToggle(c, "玻璃效果", "", []string{"floating", "usesGlass"}, true, writeErr)
	})
}

func (a *App) settingsAboutPage(c *ui.Context) {
	p := a.palette
	settingsTitle(c, p, "关于", "CodeBay — AI 编程助手会话中枢")
	ui.Form(c, func() {
		ui.Field(c, "版本", func() {
			ui.Text(c, settingsVersion()).FontSize(12).TextColor(p.Ink).Selectable()
		})
		ui.Field(c, "数据目录", func() {
			ui.Text(c, dataDir()).FontSize(11).TextColor(p.Muted).Selectable().MaxWidth(360).SingleLine()
		})
		ui.Field(c, "设置文件", func() {
			ui.Text(c, a.settingsStore.Path()).FontSize(11).TextColor(p.Muted).Selectable().MaxWidth(360).SingleLine()
		})
	})
}

func settingsVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "开发版"
}
