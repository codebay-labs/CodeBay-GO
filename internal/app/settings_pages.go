package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/completion"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/proxyconfig"
	"github.com/codebay-labs/codebay-go/internal/updateproxy"
)

func (a *App) settingsGeneralPage(c *ui.Context, writeErr *string) {
	p := a.settingsPalette()
	a.settingsPageHeader(c, t("通用", "General"),
		t("外观、语言、启动行为、网络代理与软件更新", "Appearance, language, startup behavior, network proxy and software updates"), nil)

	a.settingsSectionHead(c, t("外观", "Appearance"), nil)
	a.settingsCard(c, func() {
		current := settingsString(a.settingsValues, "appearance")
		if current == "" {
			current = "system"
		}
		ui.Column(c).Padding(12).Gap(10).Children(func() {
			ui.Row(c).Gap(10).Children(func() {
				a.settingsAppearanceCard(c, t("跟随系统", "System"), "system", current, writeErr)
				a.settingsAppearanceCard(c, t("浅色", "Light"), "light", current, writeErr)
				a.settingsAppearanceCard(c, t("深色", "Dark"), "dark", current, writeErr)
			})
			ui.Box(c).Height(1).Background(p.Hairline)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("亮 / 暗色会同时切换窗口、三栏与终端配色。任何时候都能用",
					"Light and dark switch the window, the three columns and the terminal palette together. At any time press")).
					FontSize(11.5).TextColor(p.Muted).Grow(1).MaxLines(2)
				a.settingsKbd(c, "⇧")
				a.settingsKbd(c, "⌘")
				a.settingsKbd(c, "D")
				ui.Text(c, t("一键切换", "to switch")).FontSize(11.5).TextColor(p.Muted)
			})
		})
	})

	a.settingsSection(c, t("基础行为", "Basics"), "", func() {
		languages := []settingsChoice{
			{t("跟随系统", "Follow System"), ""},
			{t("简体中文", "Simplified Chinese"), "zh-Hans"},
			{"English", "en"},
		}
		a.settingsRow(c, t("语言", "Language"), t("界面显示语言，默认跟随系统", "Interface language; follows the system by default"), func() {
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

		// Only the agents the Agents page enables can be the default; a stored
		// choice that was since disabled stays visible via settingsKeepValue.
		var agents []settingsChoice
		for _, kind := range a.enabledBuiltinKinds() {
			name := kind
			if agent, err := launch.Builtin(launch.Kind(kind)); err == nil {
				name = agent.Name
			}
			agents = append(agents, settingsChoice{name, kind})
		}
		a.settingsSelectField(c, t("默认 Agent", "Default Agent"), []string{"defaultSessionAgent"}, agents,
			settingsString(a.settingsValues, "defaultSessionAgent"), settingsKeepValue, writeErr)
		a.settingsToggle(c, t("退出前确认", "Confirm Before Quitting"),
			t("有会话在运行时，退出前说明会怎样并询问一次", "While sessions are running, say what quitting does before leaving"),
			[]string{"quit", "asks"}, true, writeErr)
	})

	a.settingsSection(c, t("软件更新", "Software Updates"), "", func() {
		source := settingsString(a.settingsValues, "updates", "source")
		if source == "" {
			source = updateproxy.SourceAuto
		}
		a.settingsRow(c, t("更新源", "Update Source"),
			t("国内访问 GitHub 受限时自动轮询镜像并兜底直连", "Rotates China mirrors with direct fallback when GitHub is slow"),
			func() {
				a.settingsValueMenu(c, source, updateSourceChoices(), func(value string) {
					a.settingsWrite(c, settingsPatch([]string{"updates", "source"}, value), writeErr)
				})
			})
		if source == updateproxy.SourceCustom {
			customURL := settingsString(a.settingsValues, "updates", "customProxy")
			a.settingsRow(c, t("代理地址", "Proxy URL"),
				t("填写 HTTPS 代理前缀，更新链接会拼接在后面", "HTTPS proxy prefix prepended to GitHub release URLs"),
				func() {
					value := customURL
					if a.settingsInput(c, &value, "https://ghfast.top/", 240).Changed() {
						a.settingsWrite(c, settingsPatch([]string{"updates", "customProxy"}, value), writeErr)
					}
				})
			if customURL != "" {
				if _, err := updateproxy.NormalizeProxyURL(customURL); err != nil {
					ui.Text(c, t("请输入有效的 https:// 代理地址（例如 https://ghfast.top/）",
						"Enter a valid https:// proxy URL (e.g. https://ghfast.top/)")).
						FontSize(11).TextColor(p.Red).Padding(0, 14, 8, 14)
				}
			}
		}
		a.settingsRow(c, t("检查更新", "Check for Updates"),
			t("所有更新包均经过 Ed25519 签名校验", "All updates are verified with an Ed25519 signature"),
			func() {
				if a.settingsSmallButton(c, t("立即检查", "Check Now"), "plain") {
					a.checkForUpdates()
				}
			})
	})

	a.settingsSection(c, t("网络代理", "Network Proxy"), "", func() {
		mode := settingsString(a.settingsValues, "proxy", "mode")
		if mode == "" {
			mode = proxyconfig.ModeSystem
		}
		modes := []settingsChoice{
			{t("跟随系统", "Follow System"), proxyconfig.ModeSystem},
			{t("不使用代理", "Direct"), proxyconfig.ModeDirect},
			{t("自定义代理", "Custom"), proxyconfig.ModeCustom},
		}
		a.settingsRow(c, t("代理模式", "Proxy Mode"),
			t("AI 请求、额度查询与本地 Agent 子进程使用的网络出口", "Network route for AI requests, quota lookups and local agent processes"),
			func() {
				a.settingsSegmented(c, modes, mode, func(value string) {
					a.settingsWrite(c, settingsPatch([]string{"proxy", "mode"}, value), writeErr)
				})
			})
		if mode == proxyconfig.ModeCustom {
			proxyURL := settingsString(a.settingsValues, "proxy", "url")
			a.settingsRow(c, t("代理地址", "Proxy URL"),
				t("支持 http://、https:// 与 socks5://，本机地址自动直连", "Supports http://, https:// and socks5://; loopback addresses bypass the proxy"),
				func() {
					value := proxyURL
					if a.settingsInput(c, &value, "http://127.0.0.1:7890", 240).Changed() {
						a.settingsWrite(c, settingsPatch([]string{"proxy", "url"}, value), writeErr)
					}
				})
			if proxyURL != "" {
				if err := proxyconfig.Validate(proxyconfig.Config{Mode: proxyconfig.ModeCustom, URL: proxyURL}); err != nil {
					ui.Text(c, t("请输入有效的代理地址（例如 http://127.0.0.1:7890 或 socks5://127.0.0.1:1080）",
						"Enter a valid proxy URL (e.g. http://127.0.0.1:7890 or socks5://127.0.0.1:1080)")).
						FontSize(11).TextColor(p.Red).Padding(0, 14, 8, 14)
				}
			}
		}
	})
}

func (a *App) settingsTerminalPage(c *ui.Context, writeErr *string) {
	p := a.settingsPalette()
	a.settingsPageHeader(c, t("终端", "Terminal"),
		t("终端面板的 Shell、主题、字体与滚动选项", "Shell, theme, font and scrollback for the terminal panel"), nil)
	a.settingsTerminalPreview(c)

	a.settingsSection(c, t("Shell", "Shell"), "", func() {
		shells := []settingsChoice{{t("系统默认", "System Default"), ""}}
		for _, shell := range (launch.Catalog{Machine: launch.Machine{}}).Installed() {
			shells = append(shells, settingsChoice{shell.Name, shell.Path})
		}
		a.settingsRow(c, t("面板 Shell", "Panel Shell"),
			t("底部面板中的终端将运行此 Shell，并在所选项目目录中启动。", "The terminal panel along the bottom edge runs this shell. It starts in the selected project's directory."),
			func() {
				a.settingsValueMenu(c, settingsString(a.settingsValues, "terminal", "shell"), shells, func(value string) {
					var stored any = value
					if value == "" {
						stored = nil
					}
					a.settingsWrite(c, settingsPatch([]string{"terminal", "shell"}, stored), writeErr)
				})
			})
	})

	a.settingsSectionHead(c, t("终端主题", "Terminal Theme"), nil)
	a.settingsCard(c, func() {
		ui.Column(c).Padding(12).Gap(12).Children(func() {
			a.settingsThemeCards(c, t("浅色", "Light"), false, []string{"terminal", "themes", "light"}, writeErr)
			a.settingsThemeCards(c, t("深色", "Dark"), true, []string{"terminal", "themes", "dark"}, writeErr)
			ui.Box(c).Height(1).Background(p.Hairline)
			ui.Text(c, t("终端默认跟随窗口外观，因此亮色窗口里不会出现黑底终端。",
				"The terminal follows the window's appearance by default, so a light window never opens a black terminal.")).
				FontSize(11.5).TextColor(p.Muted)
		})
	})

	a.settingsSection(c, t("字体与滚动", "Font & Scroll"), "", func() {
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
	a.settingsFooter(c, t("支持字体族名（如 JetBrains Mono、SF Mono）或字体文件名；也可直接输入 PostScript 名。",
		"Accepts a family name (JetBrains Mono, SF Mono), a font file name, or a PostScript name."))
}

// settingsTerminalPreview shows the selected theme on a sample session.
func (a *App) settingsTerminalPreview(c *ui.Context) {
	p := a.settingsPalette()
	id := "light"
	if p.Dark {
		id = "dark"
	}
	themeID := settingsString(a.settingsValues, "terminal", "themes", id)
	pal, ok := terminalPalettes[themeID]
	if themeID == "" || !ok {
		pal = terminalPalettes[id]
	}
	if pal.name == "" {
		return
	}
	fg, bg := hex(pal.foreground), hex(pal.background)
	dim := mixColor(bg, fg, 0.55)
	ansi := func(i int) ui.Color {
		if i >= 0 && i < len(pal.ansi) {
			return hex(pal.ansi[i])
		}
		return fg
	}
	a.settingsCard(c, func() {
		ui.Column(c).Children(func() {
			ui.Row(c).Height(32).PaddingX(12).Gap(6).AlignItems(ui.Center).Background(mixColor(bg, fg, 0.06)).Children(func() {
				for _, dot := range []ui.Color{hex(0xFF5F57), hex(0xFEBC2E), hex(0x28C840)} {
					ui.Box(c).Size(9, 9).Radius(4.5).Background(dot)
				}
				ui.Box(c).Width(8)
				ui.Text(c, "CodeBay-GO — shell").FontSize(11).TextColor(dim).Grow(1)
				ui.Text(c, pal.name).FontSize(10.5).TextColor(dim)
			})
			ui.Column(c).Padding(12).Gap(5).Background(bg).Children(func() {
				ui.Row(c).Gap(6).Children(func() {
					ui.Text(c, "$").FontSize(11.5).TextColor(ansi(2))
					ui.Text(c, "go test ./...").FontSize(11.5).TextColor(fg)
				})
				ui.Row(c).Gap(6).Children(func() {
					ui.Text(c, "$").FontSize(11.5).TextColor(ansi(2))
					ui.Text(c, "git status").FontSize(11.5).TextColor(fg)
				})
				ui.Row(c).Gap(6).Children(func() {
					ui.Text(c, "✓").FontSize(11.5).TextColor(ansi(2))
					ui.Text(c, t("全部通过", "all tests passed")).FontSize(11.5).TextColor(dim)
				})
			})
		})
	})
}

func (a *App) settingsNotificationsPage(c *ui.Context, writeErr *string) {
	p := a.settingsPalette()
	root := ui.Column(c).Gap(20)
	testNote := ui.Local(root, "settings-notify-test", func() string { return "" })
	root.Children(func() {
		a.settingsPageHeader(c, t("通知", "Notifications"),
			t("会话需要你审批、提问、完成或出错时如何提醒", "How sessions alert you when they need approval, ask, finish or fail"), nil)
		a.settingsCard(c, func() {
			a.settingsToggle(c, t("启用通知", "Enable Notifications"),
				t("会话在后台需要审批、提问、完成或出错时提醒", "Alerts when a background session needs approval, asks a question, finishes, or fails"),
				[]string{"notifications", "isEnabled"}, true, writeErr)
			a.settingsToggle(c, t("等待标签着色", "Tint Waiting Tabs"),
				t("会话在等你审批或回答时，标签与侧栏亮起琥珀提示", "Shows an amber badge on tabs and the rail while a session waits for you"),
				[]string{"notifications", "showsBanner"}, true, writeErr)
			a.settingsToggle(c, t("播放提示音", "Play a Sound"),
				t("通知到达时播放系统提示音", "Plays a system alert sound when notifications fire"),
				[]string{"notifications", "playsSound"}, true, writeErr)
			a.settingsToggle(c, t("系统通知", "System Notification"), a.notificationHint(),
				[]string{"notifications", "usesNotificationCenter"}, true, writeErr)
			a.settingsRow(c, t("测试通知", "Test Notification"),
				t("立即发送一条系统通知，确认系统权限是否生效", "Send a sample notification to verify OS permissions"), func() {
					if a.settingsSmallButton(c, t("发送测试通知", "Send Test"), "plain") {
						*testNote = a.sendTestNotification()
					}
				})
		})
		if *testNote != "" {
			ui.Text(c, *testNote).FontSize(11.5).TextColor(p.Muted)
		}
	})
}

func (a *App) settingsAIPage(c *ui.Context, writeErr *string) {
	p := a.settingsPalette()
	root := ui.Column(c).Gap(20)
	keyReady := ui.Local(root, "settings-ai-key", func() bool {
		return ai.NewKeyStore().Load() != ""
	})
	draft := ui.Local(root, "settings-ai-key-draft", func() string { return "" })
	testNote := ui.Local(root, "settings-ai-test-note", func() string { return "" })
	testBusy := ui.Local(root, "settings-ai-test-busy", func() bool { return false })
	testOK := ui.Local(root, "settings-ai-test-ok", func() bool { return false })
	project, hasProject := a.project(a.activeProject)
	root.Children(func() {
		a.settingsPageHeader(c, "AI",
			t("兼容 OpenAI 的服务端、代码补全与内置 AI 功能", "OpenAI-compatible server, code completion and built-in AI features"), nil)

		a.settingsSectionHead(c, t("服务端配置", "Server"), nil)
		a.settingsCard(c, func() {
			a.settingsTextField(c, t("服务器", "Server"), t("只填 base URL，请求路径由 CodeBay 拼接", "Base URL only; CodeBay appends the request path"), ai.DefaultBaseURL,
				[]string{"ai", "baseURL"}, false, writeErr)
			a.settingsTextField(c, t("模型", "Model"), "", "gpt-4o-mini", []string{"ai", "model"}, false, writeErr)
			a.settingsRow(c, t("API 密钥", "API Key"), "", func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if *keyReady {
						a.settingsPill(c, "sk-••••••••", "green")
						if a.settingsSmallButton(c, t("移除", "Remove"), "danger") {
							if err := ai.NewKeyStore().Save(""); err == nil {
								*keyReady = false
							}
						}
						return
					}
					a.settingsInput(c, draft, "sk-…", 220).Password()
					if a.settingsSmallButton(c, t("保存", "Save"), "primary") {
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

			ui.Box(c).Height(1).Background(p.Hairline)
			ui.Row(c).Padding(10, 16).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, t("测试连接", "Test Connection")).FontSize(13).TextColor(p.Ink)
					if *testNote != "" {
						color := p.Red
						switch {
						case *testBusy:
							color = p.Muted
						case *testOK:
							color = p.Green
						}
						ui.Text(c, *testNote).FontSize(11).TextColor(color).MaxLines(2)
					} else {
						ui.Text(c, t("发一个短请求确认地址、模型和密钥能配合工作", "Send a short request to prove the address, model and key work together")).
							FontSize(11.5).TextColor(p.Muted).MaxLines(2)
					}
				})
				if a.settingsSmallButton(c, t("发一次", "Send One"), "plain") && hasProject && !*testBusy {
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
		a.settingsFooter(c, t("兼容 OpenAI 的服务端。CodeBay 向它发 chat completions：模型厂商、本地推理程序和中间的网关说的都是这一套。这里填的是 base URL——https://api.openai.com/v1、http://localhost:11434/v1——请求路径会拼在它后面。",
			"An OpenAI-compatible server. CodeBay sends chat completions to it: model vendors, local runners and the gateways in between all speak it. The address is a base URL — https://api.openai.com/v1, http://localhost:11434/v1 — and the request path is appended to it."))

		a.settingsSectionHead(c, t("代码补全", "Code Completion"), nil)
		a.settingsCard(c, func() {
			a.settingsToggle(c, t("代码补全", "Code Completion"),
				t("停顿后在光标处给建议：Tab 接受，Esc 忽略；Ctrl+反斜杠随时请求",
					"Suggests at the cursor once typing rests: Tab accepts, Esc dismisses; Ctrl+backslash asks any time"),
				[]string{"completion", "enabled"}, true, writeErr)
			modes := []settingsChoice{
				{t("自动", "Auto"), string(completion.ModeAuto)},
				{t("FIM 单行/多行补全", "Fill in the Middle"), string(completion.ModeFIM)},
				{t("Next-Edit 改写当前区域", "Next Edit"), string(completion.ModeNES)},
			}
			a.settingsRow(c, t("补全方式", "Completion Mode"), "", func() {
				a.settingsSegmented(c, modes, settingsString(a.settingsValues, "completion", "mode"), func(value string) {
					a.settingsWrite(c, settingsPatch([]string{"completion", "mode"}, settingsKeepValue(value)), writeErr)
				})
			})
			a.settingsTextField(c, t("补全模型", "Completion Model"), t("留空就用上面的模型；只用某个 FIM 模型时填这里", "Empty follows the model above; name a FIM-only model here"),
				"", []string{"completion", "model"}, true, writeErr)
		})
		a.settingsFooter(c, t("补全与 Next-Edit 都用这台服务器和这个密钥：FIM 先发服务器的补全端点，它没有就改走 chat 接口，Next-Edit 一直走 chat。防抖、上下文行数、隐私排除等细节在 settings.json 的 completion 组里。",
			"Completion and next-edit both use this server and key: FIM posts to the completion endpoint and, when the server has none, continues over chat; next-edit always uses chat. Debounce, context sizes and privacy excludes live in the completion group of settings.json."))

		a.settingsSectionHead(c, t("内置功能入口", "Built-in Features"), nil)
		a.settingsCard(c, func() {
			a.settingsRow(c, t("改写提示词", "Rewrite Prompt"), t("空页面里，把你写的内容拿过去换个更清楚的说法", "On the blank page, takes what you wrote and comes back with it said more clearly"), func() {
				a.settingsPill(c, t("附件旁", "Beside the attachments"), "neutral")
			})
			a.settingsRow(c, t("生成提交信息", "Generate Commit Message"), t("在 Git 面板里，描述已暂存的内容", "In the git panel, describes what is staged"), func() {
				a.settingsPill(c, "Git", "neutral")
			})
		})
		a.settingsFooter(c, t("两者都要先配好上面三样才会运行。",
			"Neither runs until a server, a model and a key are set above."))
	})
}

func (a *App) settingsAgentsPage(c *ui.Context, writeErr *string) {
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
	root := ui.Column(c).Gap(14)
	installs := ui.Local(root, "settings-agent-installs-"+strconv.Itoa(a.agentInstallGen), func() map[string]string {
		return settingsAgentInstalls(a.agentSettingsValues())
	})
	root.Children(func() {
		a.settingsAgentsHeader(c, *installs)
		ui.Column(c).Gap(8).Children(func() {
			a.settingsCard(c, func() {
				for _, kind := range launch.BuiltinKinds() {
					a.settingsAgentRow(c, kind, *installs, writeErr)
				}
			})
			ui.Text(c, t("点击任意 Agent 进入二级详情页，配置路径、参数与版本兼容性。",
				"Click any agent to open its detail page and configure path, arguments and compatibility.")).
				FontSize(11.5).TextColor(a.settingsPalette().Faint).PaddingStart(2)
		})
	})
}

// settingsAgentScopeBanner names the scope the Agent page is editing. A remote
// project edits the server's settings.json, not this Mac's.
func (a *App) settingsAgentScopeBanner(c *ui.Context, host, errText string, ready, pending bool) {
	p := a.settingsPalette()
	ui.Column(c).Gap(4).Children(func() {
		ui.Row(c).Height(30).PaddingStart(10).PaddingEnd(6).Gap(7).Radius(rowRadius).
			Background(p.Chip).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("远端作用域", "Remote scope")).FontSize(11).Bold().TextColor(p.Ink)
			ui.Text(c, host).FontSize(11.5).TextColor(p.Muted)
			ui.Spacer(c)
			if !ready {
				if a.settingsSmallButton(c, t("重试", "Retry"), "plain") {
					a.reloadRemoteSettings(host)
				}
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

// settingsAgentsHeader is the Agents page's own head: what the page is for,
// then the controls over the list, as the Swift page draws them.
func (a *App) settingsAgentsHeader(c *ui.Context, installs map[string]string) {
	p := a.settingsPalette()
	enabled := 0
	for _, kind := range launch.BuiltinKinds() {
		if a.agentEnabled(string(kind)) {
			enabled++
		}
	}
	a.settingsPageHeader(c, "Agents", t("管理和配置你使用的 AI 编程助手", "Manage and configure the AI coding agents you use."), func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			a.settingsPill(c, fmt.Sprintf("%d / %d %s", enabled, len(launch.BuiltinKinds()), t("已启用", "enabled")), "accent")
			if a.settingsSmallButton(c, t("重新检测", "Rescan"), "plain") {
				agentVersionCache.Range(func(key, _ any) bool {
					agentVersionCache.Delete(key)
					return true
				})
				a.agentInstallGen++
				c.Invalidate()
			}
		})
	})
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		search := ui.Row(c).Height(30).PaddingX(8).Radius(8).Gap(6).AlignItems(ui.Center).
			Background(p.PopoverGround).Border(1, p.Edge)
		search.Children(func() {
			if svg := Chrome("search"); svg != nil {
				ui.Icon(c, svg).Size(12, 12).TextColor(p.Faint)
			}
			ui.TextInputBase(c, &a.agentQuery).Placeholder(t("搜索 Agent…", "Search agents…")).FontSize(12).TextColor(p.Ink).Grow(1).MinWidth(0)
		})
		ui.Spacer(c)
		a.settingsSegmented(c, []settingsChoice{
			{t("全部", "All"), ""},
			{t("已安装", "Installed"), "installed"},
			{t("未安装", "Missing"), "missing"},
		}, a.agentFilter, func(value string) { a.agentFilter = value })
	})
}

// settingsChipButton2 is a chip button that reports its own click, for controls
// that live outside a settings row.
func (a *App) settingsChipButton2(c *ui.Context, label string, run func()) {
	if a.settingsSmallButton(c, label, "plain") {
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
	p := a.settingsPalette()
	name, executable := string(kind), string(kind)
	if agent, err := launch.Builtin(kind); err == nil {
		name, executable = agent.Name, agent.Executable
	}
	on := a.agentEnabled(string(kind))
	command := a.agentSettings(string(kind)).ExecutablePath
	// One card holds every agent, divided by hairlines, as the Swift page lists them.
	if a.settingsRows > 0 {
		ui.Box(c).Height(1).Background(p.Hairline)
	}
	a.settingsRows++
	ui.Column(c).Padding(10, 14).Gap(0).Children(func() {
		path, installed := installs[string(kind)]
		if installed {
			a.probeAgentVersion(string(kind), path)
		}
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			a.agentMarkChip(c, string(kind), 26)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, name).FontSize(12.5).Bold().TextColor(p.Ink).SingleLine()
					if settingsString(a.settingsValues, "defaultSessionAgent") == string(kind) {
						a.settingsPill(c, t("默认", "Default"), "accent")
					}
				})
				if installed {
					detail := shorten(path)
					if version := agentVersion(string(kind)); version != "" {
						detail = version + " · " + detail
					}
					ui.Text(c, detail).FontSize(10.5).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
				} else {
					ui.Text(c, t("未找到该命令", "Command not found")).FontSize(10.5).TextColor(p.Amber)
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
			if a.switchControl(c, &on).Label(name).Changed() {
				a.settingsWrite(c, map[string]any{
					"agents": settingsWithAgentField(a.agentSettingsValues(), string(kind), "isEnabled", on),
				}, writeErr)
				if on {
					if pr, ok := a.project(a.activeProject); ok {
						a.scanProject(pr)
					}
				}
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
	return installs
}

func (a *App) settingsProjectsPage(c *ui.Context, writeErr *string) {
	p := a.settingsPalette()
	a.settingsPageHeader(c, t("项目", "Projects"),
		t("工作区扫描、忽略规则与远程 SSH 连接", "Workspace scanning, ignore rules and remote SSH"), nil)

	a.settingsSection(c, t("工作区扫描", "Workspace Scanning"), "", func() {
		a.settingsToggle(c, t("自动扫描会话", "Scan Sessions Automatically"), "", []string{"autoScan"}, true, writeErr)
		a.settingsToggle(c, t("自动索引新项目", "Index New Projects Automatically"), "", []string{"autoScanDefaultDirectoryForNewProjects"}, true, writeErr)
		value := settingsString(a.settingsValues, "defaultProjectDirectory")
		a.settingsRow(c, t("默认项目目录", "Default Project Directory"),
			t("新建项目默认使用的根目录", "Root directory new projects start in"), func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if a.settingsInput(c, &value, "", 200).Changed() {
						var stored any = value
						if value == "" {
							stored = nil
						}
						a.settingsWrite(c, settingsPatch([]string{"defaultProjectDirectory"}, stored), writeErr)
					}
					if a.settingsSmallButton(c, t("选择…", "Choose…"), "plain") {
						a.chooseSettingsDirectory(c, []string{"defaultProjectDirectory"}, writeErr)
					}
				})
			})
		a.settingsIgnoreRulesField(c, writeErr)
	})

	a.settingsSection(c, t("远程 SSH", "Remote SSH"), "", func() {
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
	ui.Text(c, t("主机名可用 ~/.ssh/config 里的 Host 别名。", "Host names may be aliases from ~/.ssh/config.")).
		FontSize(11.5).TextColor(p.Faint).PaddingStart(2)
}

// settingsIgnoreRulesField edits the ignore list as one comma-separated line.
func (a *App) settingsIgnoreRulesField(c *ui.Context, writeErr *string) {
	value := strings.Join(settingsRuleList(a.settingsValues), ", ")
	a.settingsRow(c, t("忽略规则（逗号分隔）", "Ignore Rules (comma-separated)"),
		t("扫描工作区时跳过匹配的目录", "Directories skipped while scanning workspaces"), func() {
			if !a.settingsInput(c, &value, "", 240).Changed() {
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
	p := a.settingsPalette()
	a.settingsPageHeader(c, t("高级", "Advanced"),
		t("诊断与维护、路径与环境信息", "Diagnostics, maintenance, paths and environment"), nil)

	a.settingsSection(c, t("诊断与维护", "Diagnostics & Maintenance"), "", func() {
		levels := []settingsChoice{{"debug", "debug"}, {"info", "info"}, {"warning", "warning"}, {"error", "error"}}
		a.settingsRow(c, t("日志级别", "Log Level"), "", func() {
			a.settingsSegmented(c, levels, settingsString(a.settingsValues, "logLevel"), func(value string) {
				a.settingsWrite(c, settingsPatch([]string{"logLevel"}, value), writeErr)
			})
		})
		value := settingsString(a.settingsValues, "dataDirectoryOverride")
		a.settingsRow(c, t("数据目录覆盖", "Data Directory Override"),
			t("留空使用默认数据目录", "Empty uses the default data directory"), func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if a.settingsInput(c, &value, "", 180).Changed() {
						var stored any = value
						if value == "" {
							stored = nil
						}
						a.settingsWrite(c, settingsPatch([]string{"dataDirectoryOverride"}, stored), writeErr)
					}
					if a.settingsSmallButton(c, t("选择…", "Choose…"), "plain") {
						a.chooseSettingsDirectory(c, []string{"dataDirectoryOverride"}, writeErr)
					}
				})
			})
		a.settingsRow(c, t("重建索引", "Rebuild Index"), t("重新扫描所有项目并索引会话", "Rescan every project and index sessions"), func() {
			if a.settingsSmallButton(c, t("重建", "Rebuild"), "plain") {
				a.rescan()
			}
		})
	})

	logFile := settingsLogFileValue()
	a.settingsSection(c, t("路径与环境信息", "Paths & Environment"), "", func() {
		a.settingsRow(c, t("日志文件", "Log file"), logFile, func() {
			if a.settingsSmallButton(c, t("复制", "Copy"), "plain") && logFile != "" {
				c.WriteClipboard(logFile)
			}
		})
	})
	ui.Text(c, t("Agent 搜索路径 (PATH)", "Agent Search Paths (PATH)")).FontSize(12).Bold().TextColor(p.Muted).Padding(0, 2)
	paths := launch.Machine{}.Resolver().SearchPaths()
	a.settingsCard(c, func() {
		ui.Column(c).Padding(8, 12).Gap(4).Children(func() {
			if len(paths) == 0 {
				ui.Text(c, t("未找到搜索路径", "No search paths found")).FontSize(11.5).TextColor(p.Faint)
				return
			}
			for i, path := range paths {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, strconv.Itoa(i+1)).FontSize(10.5).TextColor(p.Faint).MinWidth(14)
					ui.Text(c, path).FontSize(11.5).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
				})
			}
		})
	})
	ui.Row(c).Children(func() {
		if a.settingsSmallButton(c, t("复制全部 PATH", "Copy All PATH"), "ghost") {
			c.WriteClipboard(strings.Join(paths, "\n"))
		}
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
	return a.settingsSmallButton(c, label, "plain")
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
	p := a.settingsPalette()
	kind := launch.Kind(a.agentDetail)
	name, executable := string(kind), string(kind)
	if agent, err := launch.Builtin(kind); err == nil {
		name, executable = agent.Name, agent.Executable
	}
	installs := settingsAgentInstalls(a.agentSettingsValues())
	path, installed := installs[string(kind)]
	ui.Column(c).Gap(14).Children(func() {
		ui.Row(c).Height(26).Gap(6).AlignItems(ui.Center).Children(func() {
			a.settingsBackButton(c, "Agents", func() { a.agentDetail = "" })
			ui.Text(c, "/").FontSize(12).TextColor(p.Faint)
			ui.Text(c, name).FontSize(12).TextColor(p.Muted)
		})

		a.settingsCard(c, func() {
			ui.Column(c).Padding(14).Gap(12).Children(func() {
				ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
					a.agentMarkChip(c, string(kind), 36)
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, name).FontSize(18).Bold().TextColor(p.Ink)
							if installed {
								a.settingsPill(c, t("已安装", "Installed"), "green")
							} else {
								a.settingsPill(c, t("未找到", "Missing"), "amber")
							}
							if settingsString(a.settingsValues, "defaultSessionAgent") == string(kind) {
								a.settingsPill(c, t("默认", "Default"), "accent")
							}
						})
						if guide, ok := agentGuideFor(string(kind)); ok && guide.Summary != "" {
							ui.Text(c, guide.Summary).FontSize(11.5).TextColor(p.Muted).MaxLines(2)
						}
						if installed {
							detail := path
							if version := agentVersion(string(kind)); version != "" {
								detail = version + " · " + detail
							}
							ui.Text(c, shorten(detail)).FontSize(11.5).TextColor(p.Muted).MaxLines(1).Ellipsis("…")
						} else {
							ui.Text(c, t("未找到该命令，装好后再扫描一次。", "Not on this machine; install it and scan again.")).
								FontSize(11.5).TextColor(p.Amber)
						}
					})
				})
				ui.Box(c).Height(1).Background(p.Hairline)
				enabled := a.agentEnabled(string(kind))
				ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, t("启用", "Enabled")).FontSize(13).TextColor(p.Ink)
						ui.Text(c, t("关闭的 Agent 不进入 composer", "A disabled agent stays out of the composer")).
							FontSize(11.5).TextColor(p.Muted)
					})
					if a.settingsSwitch(c, &enabled).Changed() {
						a.settingsWrite(c, map[string]any{
							"agents": settingsWithAgentField(a.agentSettingsValues(), string(kind), "isEnabled", enabled),
						}, writeErr)
					}
				})
			})
		})

		a.settingsSectionHead(c, t("运行覆盖配置", "Overrides"), func() {
			if a.settingsSmallButton(c, t("重置配置", "Reset Configuration"), "ghost") {
				a.resetAgentSettings(c, string(kind), writeErr)
			}
		})
		a.settingsCard(c, func() {
			command := a.agentSettings(string(kind)).ExecutablePath
			a.settingsRow(c, t("可执行文件", "Executable"), t("留空用默认的 ", "Empty uses ")+executable, func() {
				if a.settingsInput(c, &command, executable, 200).Changed() {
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
				if a.settingsInput(c, &extra, "--flag value", 200).Changed() {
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
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if a.settingsSmallButton(c, t("选择…", "Choose…"), "plain") {
						a.chooseAgentDirectory(c, string(kind), writeErr)
					}
					if a.settingsInput(c, &sessions, t("默认位置", "Default"), 160).Changed() {
						var stored any = sessions
						if sessions == "" {
							stored = nil
						}
						a.settingsWrite(c, map[string]any{
							"agents": settingsWithAgentField(a.agentSettingsValues(), string(kind), "sessionsDirectoryOverride", stored),
						}, writeErr)
					}
				})
			})
		})
		ui.Text(c, t("这些覆盖项只影响当前作用域里的这个 Agent；留空即恢复默认。",
			"These overrides apply to this agent in the current scope; empty restores the default.")).
			FontSize(11.5).TextColor(p.Faint).PaddingStart(2)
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
			if a.settingsInput(c, &value, fallback, 200).Changed() {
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
	p := a.settingsPalette()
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
	p := a.settingsPalette()
	ui.Box(c).Width(size).Height(size).Radius(size * 0.28).Shrink(0).
		Background(a.agentSoft(kind)).Center().Children(func() {
		AgentMark(c, kind, size*0.62, agentColor(p, agentsession.AgentKind(kind)))
	})
}

// rowChevron is the disclosure arrow at a row's end: a hit area and a hover
// wash, with no frame of its own.
func (a *App) rowChevron(c *ui.Context, label string, run func()) {
	p := a.settingsPalette()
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
