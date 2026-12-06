package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/completion"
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

		a.settingsToggle(c, t("退出前确认", "Confirm Before Quitting"),
			t("有会话在运行时，退出前说明会怎样并询问一次", "While sessions are running, say what quitting does before leaving"),
			[]string{"quit", "asks"}, true, writeErr)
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
		a.settingsFontRow(c, []string{"terminal", "fontName"}, writeErr)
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
		a.settingsToggle(c, t("播放提示音", "Play a Sound"), t("另外两条是安静的，这一条不一定", "The other two are quiet; this one is not"), []string{"notifications", "playsSound"}, true, writeErr)
		a.settingsToggle(c, t("系统通知", "System Notification"), a.notificationHint(), []string{"notifications", "usesNotificationCenter"}, true, writeErr)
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
	root.Children(func() {
		a.settingsGroup(c, func() {
			a.settingsTextField(c, t("服务器", "Server"), t("只填 base URL，请求路径由 CodeBay 拼接", "Base URL only; CodeBay appends the request path"), ai.DefaultBaseURL,
				[]string{"ai", "baseURL"}, false, writeErr)
			a.settingsTextField(c, t("模型", "Model"), "", "gpt-4o-mini", []string{"ai", "model"}, false, writeErr)
			draft := ui.Local(root, "settings-ai-key-draft", func() string { return "" })
			a.settingsRow(c, t("API 密钥", "API Key"), "", func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if *keyReady {
						if ui.Button(c, t("移除", "Remove")).FontSize(11).Clicked() {
							if err := ai.NewKeyStore().Save(""); err == nil {
								*keyReady = false
							}
						}
						return
					}
					ui.TextInput(c, draft).Password().Placeholder("sk-…").Width(220)
					if ui.Button(c, t("保存", "Save")).FontSize(11).Clicked() {
						store := ai.NewKeyStore()
						if err := store.Save(*draft); err != nil {
							*writeErr = t("保存密钥失败：", "Could not save the key: ") + err.Error()
						} else {
							*draft = ""
							*keyReady = store.Load() != ""
						}
					}
				})
			})
			a.settingsStepper(c, t("温度", "Temperature"), "", []string{"ai", "temperature"},
				ai.DefaultTemperature, ai.MinTemperature, ai.MaxTemperature, 0.1, 1, "%.1f", writeErr)
			a.settingsIntStepper(c, t("回复上限", "Max Reply Tokens"), t("单次回复的 token 上限", "Token limit for one reply"), []string{"ai", "maxTokens"},
				ai.DefaultMaxTokens, ai.MinMaxTokens, ai.MaxMaxTokens, 256, " tokens", writeErr)
		})
		a.settingsFooter(c, t("兼容 OpenAI 的服务端。CodeBay 向它发 chat completions：模型厂商、本地推理程序和中间的网关说的都是这一套。这里填的是 base URL——https://api.openai.com/v1、http://localhost:11434/v1——请求路径会拼在它后面。",
			"An OpenAI-compatible server. CodeBay sends chat completions to it: model vendors, local runners and the gateways in between all speak it. The address is a base URL — https://api.openai.com/v1, http://localhost:11434/v1 — and the request path is appended to it."))
		modes := []settingsChoice{
			{t("自动", "Auto"), string(completion.ModeAuto)},
			{t("FIM 单行/多行补全", "Fill in the Middle"), string(completion.ModeFIM)},
			{t("Next-Edit 改写当前区域", "Next Edit"), string(completion.ModeNES)},
		}
		a.settingsGroup(c, func() {
			a.settingsToggle(c, t("代码补全", "Code Completion"),
				t("停顿后在光标处给建议：Tab 接受，Esc 忽略；Ctrl+反斜杠随时请求",
					"Suggests at the cursor once typing rests: Tab accepts, Esc dismisses; Ctrl+backslash asks any time"),
				[]string{"completion", "enabled"}, true, writeErr)
			a.settingsSelectField(c, t("补全方式", "Completion Mode"), []string{"completion", "mode"}, modes,
				settingsString(a.settingsValues, "completion", "mode"), settingsKeepValue, writeErr)
			a.settingsTextField(c, t("补全模型", "Completion Model"), t("留空就用上面的模型；只用某个 FIM 模型时填这里", "Empty follows the model above; name a FIM-only model here"),
				"", []string{"completion", "model"}, true, writeErr)
		})
		a.settingsFooter(c, t("补全与 Next-Edit 都用这台服务器和这个密钥：FIM 先发服务器的补全端点，它没有就改走 chat 接口，Next-Edit 一直走 chat。防抖、上下文行数、隐私排除等细节在 settings.json 的 completion 组里。",
			"Completion and next-edit both use this server and key: FIM posts to the completion endpoint and, when the server has none, continues over chat; next-edit always uses chat. Debounce, context sizes and privacy excludes live in the completion group of settings.json."))
		a.settingsGroup(c, func() {
			a.settingsRow(c, t("测试连接", "Test Connection"), "", func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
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
					if ui.Button(c, t("发一次", "Send One")).FontSize(11).Disabled(!hasProject || *testBusy).Clicked() && hasProject && !*testBusy {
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
				})
			})
		})
		a.settingsFooter(c, t("向配置好的服务端发一个短请求，把它的回答显示出来。在真正用那两个功能之前，用这一步确认地址、模型和密钥能配合工作。",
			"Send a short request to the configured server and show what it answers. Before either feature runs for real, this is the step that proves the address, the model and the key work together."))
		a.settingsGroup(c, func() {
			a.settingsRow(c, t("改写提示词", "Rewrite Prompt"), t("空页面里，把你写的内容拿过去换个更清楚的说法", "On the blank page, takes what you wrote and comes back with it said more clearly"), func() {
				ui.Text(c, t("附件旁", "Beside the attachments")).FontSize(11).TextColor(p.Faint)
			})
			a.settingsRow(c, t("生成提交信息", "Generate Commit Message"), t("在 Git 面板里，描述已暂存的内容", "In the git panel, describes what is staged"), func() {
				ui.Text(c, "Git").FontSize(11).TextColor(p.Faint)
			})
		})
		a.settingsFooter(c, t("两者都要先配好上面三样才会运行。",
			"Neither runs until a server, a model and a key are set above."))
	})
}

func (a *App) settingsAgentsPage(c *ui.Context, writeErr *string) {
	if a.customEdit != nil {
		a.settingsCustomAgentEditor(c, writeErr)
		return
	}
	if a.addAgentOpen {
		a.settingsAddAgentPage(c, writeErr)
		return
	}
	if a.agentDetail != "" {
		a.settingsAgentDetailPage(c, writeErr)
		return
	}
	host, _, scopeErr, scopeReady, scopePending := a.agentSettingsScope()
	if host != "" {
		a.settingsAgentScopeBanner(c, host, scopeErr, scopeReady, scopePending)
		if !scopeReady {
			return
		}
	}
	root := ui.Column(c).Gap(10)
	installs := ui.Local(root, "settings-agent-installs", func() map[string]string {
		return settingsAgentInstalls(a.agentSettingsValues())
	})
	root.Children(func() {
		a.settingsAgentsHeader(c, *installs)
		a.settingsAgentModeSwitch(c, writeErr)
		a.settingsGroup(c, func() {
			for _, kind := range launch.BuiltinKinds() {
				a.settingsAgentRow(c, kind, *installs, writeErr)
			}
			for _, definition := range a.customAgents() {
				a.settingsCustomAgentRow(c, definition, *installs, writeErr)
			}
		})
		a.settingsCustomAgentSection(c)
		a.settingsPluginSection(c)
	})
}

// settingsAgentScopeBanner names the scope the Agent page is editing. A remote
// project edits the server's settings.json, not this Mac's.
func (a *App) settingsAgentScopeBanner(c *ui.Context, host, errText string, ready, pending bool) {
	p := a.palette
	ui.Column(c).Gap(4).Children(func() {
		ui.Row(c).Height(30).PaddingStart(10).PaddingEnd(6).Gap(7).Radius(rowRadius).
			Background(p.Chip).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("远端作用域", "Remote scope")).FontSize(11).Bold().TextColor(p.Ink)
			ui.Text(c, host).FontSize(11.5).TextColor(p.Muted)
			ui.Spacer(c)
			if !ready {
				a.settingsChipButton2(c, t("重试", "Retry"), func() { a.reloadRemoteSettings(host) })
			}
		})
		if pending {
			ui.Text(c, t("正在连接远端，连上后读取这台服务器的 Agent 设置。",
				"Connecting; the server's agent settings load once the connection is ready.")).
				FontSize(11.5).TextColor(p.Muted)
			return
		}
		if errText != "" {
			ui.Text(c, t("读取远端设置失败：", "Could not read remote settings: ")+errText).
				FontSize(11.5).TextColor(p.Red)
			return
		}
		ui.Text(c, t("启用状态、可执行路径和参数保存在远端服务器。",
			"Enablement, executable paths and arguments live on the server.")).
			FontSize(11.5).TextColor(p.Muted)
	})
}

// settingsAgentModeSwitch is the single top-level ACP/terminal toggle: one
// switch on the Agents page that every agent follows.
func (a *App) settingsAgentModeSwitch(c *ui.Context, writeErr *string) {
	on := a.acpModeGlobal()
	a.settingsGroup(c, func() {
		a.settingsRow(c, t("ACP 对话视图", "ACP Conversation View"),
			t("对所有 Agent 生效：开启后在 CodeBay 对话时间线里运行（回答、工具、审批）；关闭则用终端模式",
				"Applies to every agent: on runs them in CodeBay's conversation timeline (replies, tools, approvals); off uses the terminal"),
			func() {
				if ui.Switch(c, &on).Changed() {
					a.settingsWrite(c, map[string]any{"acpMode": on}, writeErr)
				}
			})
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
			a.settingsChipButton2(c, t("添加 Agent", "Add Agent"), func() {
				a.addAgentOpen = true
				a.addAgentTab = 1
			})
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
	ui.Column(c).Padding(10, 14).Children(func() {
		path, installed := installs[string(kind)]
		if installed {
			a.probeAgentVersion(string(kind), path)
		}
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			a.agentMarkChip(c, string(kind), 26)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, name).FontSize(12).Bold().TextColor(p.Ink)
				if installed {
					detail := shorten(path)
					if version := agentVersion(string(kind)); version != "" {
						detail = version + " · " + detail
					}
					ui.Text(c, detail).FontSize(10).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
				} else {
					ui.Text(c, t("未找到该命令", "Command not found")).FontSize(10).TextColor(p.Amber)
				}
			})
			// Warn only about a version that is known and too old: an answer still
			// in flight is not a fault, and marking it would flash on every open.
			if installed {
				if version := agentVersion(string(kind)); version != "" {
					if verdict, _ := agentCompatibility(string(kind), version); verdict == "below" {
						if svg := Chrome("alert"); svg != nil {
							ui.Icon(c, svg).Size(12, 12).TextColor(p.Amber)
						}
					}
				}
			}
			if ui.Switch(c, &on).Label(name).Changed() {
				a.settingsWrite(c, map[string]any{
					"agents": settingsWithAgentField(a.agentSettingsValues(), string(kind), "isEnabled", on),
				}, writeErr)
			}
			a.rowChevron(c, t("打开 Agent 设置", "Open agent settings"), func() {
				a.agentDetail = string(kind)
			})
		})
		_ = command
		_ = executable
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
	for _, definition := range customAgentDefs(values) {
		if definition.ExecutableName == "" {
			continue
		}
		if path, err := resolver.Resolve(definition.ExecutableName); err == nil {
			installs[customAgentKind(definition.ID)] = path
		}
	}
	return installs
}

func (a *App) settingsProjectsPage(c *ui.Context, writeErr *string) {
	a.settingsGroup(c, func() {
		a.settingsToggle(c, t("自动扫描会话", "Scan Sessions Automatically"), "", []string{"autoScan"}, true, writeErr)
		a.settingsToggle(c, t("自动索引新项目", "Index New Projects Automatically"), "", []string{"autoScanDefaultDirectoryForNewProjects"}, true, writeErr)
		a.settingsTextField(c, t("默认项目目录", "Default Project Directory"), "", "", []string{"defaultProjectDirectory"}, true, writeErr)
		a.settingsIgnoreRulesField(c, writeErr)
	})
	a.settingsSectionTitle(c, t("远程", "Remote"))
	a.settingsGroup(c, func() {
		a.settingsIntStepper(c, t("连接超时", "Connect Timeout"), "",
			[]string{"remote", "connectTimeoutSeconds"}, defaultRemoteConnectSeconds,
			remoteConnectMin, remoteConnectMax, 15, t(" 秒", "s"), writeErr)
		hostKeys := []settingsChoice{
			{label: t("新主机自动信任，变更则拒绝", "Trust new hosts, refuse changed keys"), value: "accept-new"},
			{label: t("信任任何主机密钥", "Trust any host key"), value: "yes"},
			{label: t("交由 ssh 决定", "Leave it to ssh"), value: "ask"},
		}
		a.settingsSelectField(c, t("主机密钥", "Host Key"), []string{"remote", "hostKeyPolicy"}, hostKeys,
			sshHostKeyPolicy(), settingsKeepValue, writeErr)
	})
	a.settingsFooter(c, t("主机名可用 ~/.ssh/config 里的 Host 别名。", "Host names may be aliases from ~/.ssh/config."))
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

// agentVersionCache holds what each CLI answered for --version, keyed by kind:
// the probe costs a process, so one answer serves every later mount.
var agentVersionCache sync.Map
var agentVersionPending sync.Map

func agentVersion(kind string) string {
	if value, ok := agentVersionCache.Load(kind); ok {
		version, _ := value.(string)
		return version
	}
	return ""
}

// probeAgentVersion asks once per kind, off the UI thread, and repaints when an
// answer lands.
func (a *App) probeAgentVersion(kind, path string) {
	if agentVersion(kind) != "" {
		return
	}
	if _, busy := agentVersionPending.LoadOrStore(kind, true); busy {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		version, err := launch.Version(ctx, path)
		agentVersionPending.Delete(kind)
		if err != nil || version == "" {
			return
		}
		agentVersionCache.Store(kind, version)
		a.post(func() {})
	}()
}

// notificationHint says whether this build can post at all: macOS refuses an
// unsigned app's notification requests, and a silent switch is worse than a note.
func (a *App) notificationHint() string {
	if !platform.notifyOK {
		return t("这个构建用不了：以这种方式签名的应用，macOS 会拒绝授予通知权限。",
			"This build cannot: macOS refuses notification permission to an app signed this way.")
	}
	return t("会话停下时由系统通知提醒，点通知可直接跳回会话。",
		"A system notification says the session stopped; clicking it brings the session back.")
}

// settingsAgentDetailPage is one agent's own page: the toggle, the executable
// override, extra arguments and the session directory, as the Swift editor
// carries them behind the row's chevron.
func (a *App) settingsAgentDetailPage(c *ui.Context, writeErr *string) {
	p := a.palette
	kind := launch.Kind(a.agentDetail)
	name, executable := string(kind), string(kind)
	if agent, err := launch.Builtin(kind); err == nil {
		name, executable = agent.Name, agent.Executable
	}
	installs := settingsAgentInstalls(a.agentSettingsValues())
	path, installed := installs[string(kind)]
	ui.Column(c).Gap(10).Children(func() {
		ui.Row(c).Height(30).Gap(8).AlignItems(ui.Center).Children(func() {
			a.settingsBackButton(c, t("Agent", "Agents"), func() { a.agentDetail = "" })
			ui.Spacer(c)
		})
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, name).FontSize(22).Bold().TextColor(p.Ink)
			if guide, ok := agentGuideFor(string(kind)); ok && guide.Summary != "" {
				ui.Text(c, guide.Summary).FontSize(12.5).TextColor(p.Muted)
			}
			if installed {
				detail := path
				if version := agentVersion(string(kind)); version != "" {
					detail = version + " · " + detail
				}
				ui.Text(c, shorten(detail)).FontSize(12.5).TextColor(p.Muted).MaxLines(1).Ellipsis("…")
			} else {
				ui.Text(c, t("未找到该命令，装好后再扫描一次。", "Not on this machine; install it and scan again.")).
					FontSize(12.5).TextColor(p.Amber)
			}
		})
		a.settingsGroup(c, func() {
			enabled := a.agentEnabled(string(kind))
			a.settingsRow(c, t("启用", "Enabled"), t("关闭的 Agent 不进入 composer", "A disabled agent stays out of the composer"), func() {
				if ui.Switch(c, &enabled).Changed() {
					a.settingsWrite(c, map[string]any{
						"agents": settingsWithAgentField(a.agentSettingsValues(), string(kind), "isEnabled", enabled),
					}, writeErr)
				}
			})
			command := a.agentSettings(string(kind)).ExecutablePath
			a.settingsRow(c, t("可执行文件", "Executable"), t("留空用默认的 ", "Empty uses ")+executable, func() {
				if ui.TextInput(c, &command).Placeholder(executable).Width(220).Changed() {
					var stored any = command
					if command == "" {
						stored = nil
					}
					a.settingsWrite(c, map[string]any{
						"agents": settingsWithAgentField(a.agentSettingsValues(), string(kind), "executablePath", stored),
					}, writeErr)
				}
			})
			extra := strings.Join(a.agentSettings(string(kind)).ExtraArguments, " ")
			a.settingsRow(c, t("额外参数", "Extra Arguments"), t("启动这个 Agent 时追加，空格分隔", "Appended when this agent starts, space separated"), func() {
				if ui.TextInput(c, &extra).Placeholder("--flag value").Width(220).Changed() {
					fields := strings.Fields(extra)
					stored := make([]any, 0, len(fields))
					for _, field := range fields {
						stored = append(stored, field)
					}
					a.settingsWrite(c, map[string]any{
						"agents": settingsWithAgentField(a.agentSettingsValues(), string(kind), "extraArguments", stored),
					}, writeErr)
				}
			})
			sessions := a.agentSettings(string(kind)).SessionsRoot
			a.settingsRow(c, t("会话目录", "Session Directory"), t("留空用这个 Agent 自己的默认位置", "Empty uses the agent's own default"), func() {
				if ui.Button(c, t("选择…", "Choose…")).FontSize(10.5).Clicked() {
					a.chooseAgentDirectory(c, string(kind), writeErr)
				}
				if ui.TextInput(c, &sessions).Placeholder(t("默认位置", "Default")).Width(180).Changed() {
					var stored any = sessions
					if sessions == "" {
						stored = nil
					}
					a.settingsWrite(c, map[string]any{
						"agents": settingsWithAgentField(a.agentSettingsValues(), string(kind), "sessionsDirectoryOverride", stored),
					}, writeErr)
				}
			})
			// ACP mode is offered only for agents that ship an ACP server:
			// the switch means nothing where there is nothing to speak to.
			if launch.SupportsACP(kind) {

				remoteHost := settingsString(settingsAgentEntry(a.agentSettingsValues(), string(kind)), "remoteHost")
				a.settingsRow(c, t("远程 SSH", "Remote SSH"),
					t("填 user@host 后，这个 Agent 改在服务器上运行（需 SSH 免密登录，服务器装好该 Agent）",
						"user@host runs this agent on a server instead (needs key-based SSH and the agent installed there)"),
					func() {
						if ui.TextInput(c, &remoteHost).Placeholder("user@host").Width(220).Changed() {
							var stored any = remoteHost
							if remoteHost == "" {
								stored = nil
							}
							a.settingsWrite(c, map[string]any{
								"agents": settingsWithAgentField(a.agentSettingsValues(), string(kind), "remoteHost", stored),
							}, writeErr)
						}
					})
				remoteCwd := settingsString(settingsAgentEntry(a.agentSettingsValues(), string(kind)), "remoteCwd")
				a.settingsRow(c, t("远程工作目录", "Remote Directory"),
					t("服务器上的项目路径；留空用本地项目路径", "Project path on the server; empty uses the local project path"),
					func() {
						if ui.TextInput(c, &remoteCwd).Placeholder("/path/on/server").Width(220).Changed() {
							var stored any = remoteCwd
							if remoteCwd == "" {
								stored = nil
							}
							a.settingsWrite(c, map[string]any{
								"agents": settingsWithAgentField(a.agentSettingsValues(), string(kind), "remoteCwd", stored),
							}, writeErr)
						}
					})
			}
			// Only the DSH agent has a web UI to embed; the other agents are
			// terminal programs and the switch would mean nothing.
			if kind == launch.DeepSeek {
				embedded := settingsBool(settingsAgentEntry(a.agentSettingsValues(), string(kind)), false, "embeddedView")
				a.settingsRow(c, t("会话嵌入视图", "Embedded Session View"),
					t("在 CodeBay 内嵌窗口里打开这个 Agent 的会话，而不是终端界面", "Opens this agent's sessions in an embedded view inside CodeBay instead of the terminal"),
					func() {
						if ui.Switch(c, &embedded).Changed() {
							a.settingsWrite(c, map[string]any{
								"agents": settingsWithAgentField(a.agentSettingsValues(), string(kind), "embeddedView", embedded),
							}, writeErr)
						}
					})
			}
		})
		a.settingsFooter(c, t("这些覆盖项只影响当前作用域里的这个 Agent；留空即恢复默认。",
			"These overrides apply to this agent in the current scope; empty restores the default."))
		a.settingsAgentActions(c, string(kind), writeErr)
		a.settingsAgentInstallPanel(c, string(kind), settingsAgentInstalls(a.agentSettingsValues())[string(kind)])
	})
}

// settingsFontRow picks the font family stored at path: the field filters the
// installed monospaced families, and a chip picks one. Empty is the design
// stack, so a machine with JetBrains Mono installed opens on it.
func (a *App) settingsFontRow(c *ui.Context, path []string, writeErr *string) {
	current := settingsString(a.settingsValues, path...)
	fallback := defaultMonoFamily()
	a.settingsRow(c, t("字体族", "Font Family"),
		t("留空用 ", "Empty uses ")+fallback+t("；输入可筛选，点一下即选中", "; type to filter, click to pick"), func() {
			value := current
			if ui.TextInput(c, &value).Placeholder(fallback).Width(200).Changed() {
				var stored any = strings.TrimSpace(value)
				if strings.TrimSpace(value) == "" {
					stored = nil
				}
				a.settingsWrite(c, settingsPatch(path, stored), writeErr)
			}
		})
	choices := append([]string{""}, matchingMonoFamilies(current)...)
	// The chips sit under the row, so they carry their own air: against the next
	// row's hairline they would otherwise touch it.
	for start := 0; start < len(choices); start += 3 {
		ui.Row(c).Gap(6).Padding(0, 14).Children(func() {
			for i := start; i < start+3 && i < len(choices); i++ {
				a.settingsFontChip(c, path, current, fallback, choices[i], writeErr)
			}
		})
	}
	ui.Box(c).Height(10)
}

// settingsFontChip is one family in that list: the design stack when name is
// empty, and checked when it is the one in use.
func (a *App) settingsFontChip(c *ui.Context, path []string, current, fallback, name string, writeErr *string) {
	p := a.palette
	label := name
	if label == "" {
		label = t("系统默认（", "System (") + fallback + t("）", ")")
	}
	selected := strings.EqualFold(current, name) || (current == "" && name == "")
	chip := ui.Row(c).Height(24).Padding(0, 8).Radius(rowRadius).Gap(4).AlignItems(ui.Center)
	switch {
	case selected:
		chip.Background(p.Selection).Border(1, p.Edge)
	case chip.Hovered():
		chip.Background(p.Hover)
	default:
		chip.Background(p.Chip)
	}
	chip.Children(func() {
		ui.Text(c, label).FontSize(11).TextColor(p.Ink).MaxLines(1)
	})
	if chip.Clicked() && !selected {
		var stored any = name
		if name == "" {
			stored = nil
		}
		a.settingsWrite(c, settingsPatch(path, stored), writeErr)
	}
}

// agentMarkChip is an agent's mark on its accent's soft tint, as the Swift list
// draws each row's icon.
func (a *App) agentMarkChip(c *ui.Context, kind string, size float32) {
	p := a.palette
	ui.Box(c).Width(size).Height(size).Radius(size * 0.28).Shrink(0).
		Background(a.agentSoft(kind)).Center().Children(func() {
		if id, ok := strings.CutPrefix(kind, "custom:"); ok {
			tint := agentColor(p, agentsession.AgentKind(kind))
			if definition, found := a.customAgentFor(id); found {
				tint = definition.accentOf()
				// A definition wears the glyph its editor chose, and its initial
				// otherwise.
				if svg := Chrome(definition.SymbolName); svg != nil {
					ui.Icon(c, svg).Size(size*0.58, size*0.58).TextColor(tint)
					return
				}
			}
			ui.Text(c, firstRuneName(kind, a, id)).FontSize(size * 0.46).Bold().TextColor(tint)
			return
		}
		AgentMark(c, kind, size*0.62, agentColor(p, agentsession.AgentKind(kind)))
	})
}

// firstRuneName is a definition's leading letter, or the agent's when it has none.
func firstRuneName(kind string, a *App, id string) string {
	if definition, ok := a.customAgentFor(id); ok && definition.Name != "" {
		return firstRune(definition.Name)
	}
	return firstRune(kind)
}

// rowChevron is the disclosure arrow at a row's end: a hit area and a hover
// wash, with no frame of its own.
func (a *App) rowChevron(c *ui.Context, label string, run func()) {
	p := a.palette
	arrow := ui.Row(c).Width(16).Height(22).Radius(5).Shrink(0).
		AlignItems(ui.Center).Justify(ui.Center).Label(label)
	if arrow.Hovered() {
		arrow.Background(p.Hover)
	}
	arrow.Children(func() {
		if svg := Chrome("chevron-right"); svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(p.Faint)
		}
	})
	if arrow.Clicked() {
		run()
	}
}

// settingsCustomAgentRow lists a user-defined agent in the same card as the
// built-in ones: same mark, same switch, same arrow.
func (a *App) settingsCustomAgentRow(c *ui.Context, definition customAgent, installs map[string]string, writeErr *string) {
	p := a.palette
	if a.agentFilter == "installed" && !haveAgentCommand(definition) {
		return
	}
	if a.agentFilter == "missing" && haveAgentCommand(definition) {
		return
	}
	kind := customAgentKind(definition.ID)
	if a.agentQuery != "" && !strings.Contains(strings.ToLower(definition.Name), strings.ToLower(a.agentQuery)) {
		return
	}
	if a.settingsRows > 0 {
		ui.Box(c).Height(0.5).Background(p.Separator)
	}
	a.settingsRows++
	on := a.agentEnabled(kind)
	ui.Column(c).Padding(10, 14).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			a.agentMarkChip(c, kind, 26)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, definition.Name).FontSize(12).Bold().TextColor(p.Ink)
				if path, ok := installs[kind]; ok {
					ui.Text(c, shorten(path)).FontSize(10).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
				} else if definition.ExecutableName != "" {
					ui.Text(c, t("未找到该命令", "Command not found")).FontSize(10).TextColor(p.Amber)
				} else {
					ui.Text(c, t("未设置可执行文件", "No executable set")).FontSize(10).TextColor(p.Amber)
				}
			})
			if a.agentFilter == "" && !haveAgentCommand(definition) && definition.ExecutableName != "" {
				if svg := Chrome("alert"); svg != nil {
					ui.Icon(c, svg).Size(12, 12).TextColor(p.Amber)
				}
			}
			if ui.Switch(c, &on).Label(definition.Name).Changed() {
				a.settingsWrite(c, map[string]any{
					"agents": settingsWithAgentField(a.agentSettingsValues(), kind, "isEnabled", on),
				}, writeErr)
			}
			a.rowChevron(c, t("编辑自定义 Agent", "Edit custom agent"), func() {
				definition := definition
				a.customEdit = &definition
				a.newCustom = false
			})
		})
	})
}

// haveAgentCommand reports whether a definition's executable resolves here.
func haveAgentCommand(definition customAgent) bool {
	name := definition.ExecutableName
	if name == "" {
		return false
	}
	_, err := launch.Machine{}.Resolver().Resolve(name)
	return err == nil
}
