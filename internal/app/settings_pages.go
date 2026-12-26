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
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/completion"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/proxyconfig"
	"github.com/codebay-labs/codebay-go/internal/updateproxy"
)

func (a *App) settingsGeneralPage(writeErr *string) {
	p := a.settingsPalette()
	a.settingsPageHeader(t("通用", "General"),
		t("外观、语言、启动行为、网络代理与软件更新", "Appearance, language, startup behavior, network proxy and software updates"), nil)

	a.settingsSectionHead(t("外观", "Appearance"), nil)
	a.settingsCard(func() {
		current := settingsString(a.settingsValues, "appearance")
		if current == "" {
			current = "system"
		}
		ui.Column().Style(s.Padding(12), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Gap(10)).Children(func() {
				a.settingsAppearanceCard(t("跟随系统", "System"), "system", current, writeErr)
				a.settingsAppearanceCard(t("浅色", "Light"), "light", current, writeErr)
				a.settingsAppearanceCard(t("深色", "Dark"), "dark", current, writeErr)
			})
			ui.Box().Style(s.Height(1), s.Background(p.Hairline))
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(t("亮 / 暗色会同时切换窗口、三栏与终端配色。任何时候都能用",
					"Light and dark switch the window, the three columns and the terminal palette together. At any time press")).
					Style(s.FontSize(11.5), s.TextColor(p.Muted), s.Grow(1), s.MaxLines(2))
				a.settingsKbd("⇧")
				a.settingsKbd("⌘")
				a.settingsKbd("D")
				ui.Text(t("一键切换", "to switch")).Style(s.FontSize(11.5), s.TextColor(p.Muted))
			})
			ui.Box().Style(s.Height(1), s.Background(p.Hairline))
			a.settingsChannelIcons(writeErr)
			ui.Box().Style(s.Height(1), s.Background(p.Hairline))
			a.settingsTrayIcons(writeErr)
			ui.Box().Style(s.Height(1), s.Background(p.Hairline))
			a.settingsChannelFooterStyle(writeErr)
		})
	})

	a.settingsSection(t("基础行为", "Basics"), "", func() {
		a.settingsRow(t("我的头像", "My avatar"), t("显示在所有群聊中自己发送的消息旁。", "Shown next to your messages in all group chats."), func() { a.personalAvatar(true) })
		languages := []settingsChoice{
			{t("跟随系统", "Follow System"), ""},
			{t("简体中文", "Simplified Chinese"), "zh-Hans"},
			{"English", "en"},
		}
		a.settingsRow(t("语言", "Language"), t("界面显示语言，默认跟随系统", "Interface language; follows the system by default"), func() {
			a.settingsValueMenu(settingsString(a.settingsValues, "language"), languages, func(value string) {
				var stored any = value
				if value == "" {
					stored = nil // an absent key follows the system; "" is not a language
				}
				a.settingsWrite(settingsPatch([]string{"language"}, stored), writeErr)
			})
		})
		behaviors := []settingsChoice{
			{t("恢复上次项目", "Restore Last Project"), "restoreLastProject"},
			{t("显示欢迎页", "Show Welcome Page"), "showWelcome"},
		}
		a.settingsSelectField(t("启动行为", "Launch Behavior"), []string{"launchBehavior"}, behaviors,
			settingsString(a.settingsValues, "launchBehavior"), settingsKeepValue, writeErr)

		// Only the agents the Agents page enables can be the default; a stored
		// choice that was since disabled stays visible via settingsKeepValue.
		agents := agentDefaultChoices(a.settingsValues)
		a.settingsSelectField(t("默认 Agent", "Default Agent"), []string{"defaultSessionAgent"}, agents,
			settingsString(a.settingsValues, "defaultSessionAgent"), settingsKeepValue, writeErr)
		a.settingsToggle(t("退出前确认", "Confirm Before Quitting"),
			t("有会话在运行时，退出前说明会怎样并询问一次", "While sessions are running, say what quitting does before leaving"),
			[]string{"quit", "asks"}, true, writeErr)
	})

	a.settingsSection(t("软件更新", "Software Updates"), "", func() {
		source := settingsString(a.settingsValues, "updates", "source")
		if source == "" {
			source = updateproxy.SourceAuto
		}
		a.settingsRow(t("更新源", "Update Source"),
			t("国内访问 GitHub 受限时自动轮询镜像并兜底直连", "Rotates China mirrors with direct fallback when GitHub is slow"),
			func() {
				a.settingsValueMenu(source, updateSourceChoices(), func(value string) {
					a.settingsWrite(settingsPatch([]string{"updates", "source"}, value), writeErr)
				})
			})
		if source == updateproxy.SourceCustom {
			customURL := settingsString(a.settingsValues, "updates", "customProxy")
			current := ui.NewSignal(customURL)
			a.settingsRow(t("代理地址", "Proxy URL"),
				t("填写 HTTPS 代理前缀，更新链接会拼接在后面", "HTTPS proxy prefix prepended to GitHub release URLs"),
				func() {
					value := customURL
					a.settingsInput(&value, "https://ghfast.top/", 240).OnChange(func() {
						current.Set(value)
						a.persistSettings(settingsPatch([]string{"updates", "customProxy"}, value), writeErr)
					})
				})
			ui.DynamicOn(current.Get, func(customURL string) {
				if customURL != "" {
					if _, err := updateproxy.NormalizeProxyURL(customURL); err != nil {
						ui.Text(t("请输入有效的 https:// 代理地址（例如 https://ghfast.top/）",
							"Enter a valid https:// proxy URL (e.g. https://ghfast.top/)")).
							Style(s.FontSize(11), s.TextColor(p.Red), s.Padding(0, 14, 8, 14))
					}
				}
			})
		}
		a.settingsRow(t("检查更新", "Check for Updates"),
			t("所有更新包均经过 Ed25519 签名校验", "All updates are verified with an Ed25519 signature"),
			func() {
				a.settingsSmallButton(t("立即检查", "Check Now"), "plain").OnClick(func() {
					a.checkForUpdates()
				})
			})
	})

	a.settingsSection(t("网络代理", "Network Proxy"), "", func() {
		mode := settingsString(a.settingsValues, "proxy", "mode")
		if mode == "" {
			mode = proxyconfig.ModeSystem
		}
		modes := []settingsChoice{
			{t("跟随系统", "Follow System"), proxyconfig.ModeSystem},
			{t("不使用代理", "Direct"), proxyconfig.ModeDirect},
			{t("自定义代理", "Custom"), proxyconfig.ModeCustom},
		}
		a.settingsRow(t("代理模式", "Proxy Mode"),
			t("AI 请求、额度查询与本地 Agent 子进程使用的网络出口", "Network route for AI requests, quota lookups and local agent processes"),
			func() {
				a.settingsSegmented(modes, mode, func(value string) {
					a.settingsWrite(settingsPatch([]string{"proxy", "mode"}, value), writeErr)
				})
			})
		if mode == proxyconfig.ModeCustom {
			proxyURL := settingsString(a.settingsValues, "proxy", "url")
			current := ui.NewSignal(proxyURL)
			a.settingsRow(t("代理地址", "Proxy URL"),
				t("支持 http://、https:// 与 socks5://，本机地址自动直连", "Supports http://, https:// and socks5://; loopback addresses bypass the proxy"),
				func() {
					value := proxyURL
					a.settingsInput(&value, "http://127.0.0.1:7890", 240).OnChange(func() {
						current.Set(value)
						a.persistSettings(settingsPatch([]string{"proxy", "url"}, value), writeErr)
					})
				})
			ui.DynamicOn(current.Get, func(proxyURL string) {
				if proxyURL != "" {
					if err := proxyconfig.Validate(proxyconfig.Config{Mode: proxyconfig.ModeCustom, URL: proxyURL}); err != nil {
						ui.Text(t("请输入有效的代理地址（例如 http://127.0.0.1:7890 或 socks5://127.0.0.1:1080）",
							"Enter a valid proxy URL (e.g. http://127.0.0.1:7890 or socks5://127.0.0.1:1080)")).
							Style(s.FontSize(11), s.TextColor(p.Red), s.Padding(0, 14, 8, 14))
					}
				}
			})
		}
	})

	a.settingsSection(t("关于与致谢", "About & Acknowledgements"), "", func() {
		a.settingsRow("billion-context",
			t("CodeBay Go 使用了开源项目 billion-context 提供超长上下文增量折叠能力（MIT + 产品出处署名条款）",
				"CodeBay Go uses billion-context for incremental long-context folding (MIT + Attribution)"),
			func() {
				a.settingsSmallButton(t("访问仓库 ↗", "Repository ↗"), "plain").Tooltip(biliRepoURL).OnClick(func() {
					a.openExternal(biliRepoURL)
				})
			})
	})
}

func (a *App) settingsTerminalPage(writeErr *string) {
	p := a.settingsPalette()
	a.settingsPageHeader(t("终端", "Terminal"),
		t("终端面板的 Shell、主题、字体与滚动选项", "Shell, theme, font and scrollback for the terminal panel"), nil)
	a.settingsTerminalPreview()

	a.settingsSection(t("Shell", "Shell"), "", func() {
		shells := []settingsChoice{{t("系统默认", "System Default"), ""}}
		for _, shell := range (launch.Catalog{Machine: launch.Machine{}}).Installed() {
			shells = append(shells, settingsChoice{shell.Name, shell.Path})
		}
		a.settingsRow(t("面板 Shell", "Panel Shell"),
			t("底部面板中的终端将运行此 Shell，并在所选项目目录中启动。", "The terminal panel along the bottom edge runs this shell. It starts in the selected project's directory."),
			func() {
				a.settingsValueMenu(settingsString(a.settingsValues, "terminal", "shell"), shells, func(value string) {
					var stored any = value
					if value == "" {
						stored = nil
					}
					a.settingsWrite(settingsPatch([]string{"terminal", "shell"}, stored), writeErr)
				})
			})
	})

	a.settingsSectionHead(t("终端主题", "Terminal Theme"), nil)
	a.settingsCard(func() {
		ui.Column().Style(s.Padding(12), s.Gap(12)).Children(func() {
			a.settingsThemeCards(t("浅色", "Light"), false, []string{"terminal", "themes", "light"}, writeErr)
			a.settingsThemeCards(t("深色", "Dark"), true, []string{"terminal", "themes", "dark"}, writeErr)
			ui.Box().Style(s.Height(1), s.Background(p.Hairline))
			ui.Text(t("终端默认跟随窗口外观，因此亮色窗口里不会出现黑底终端。",
				"The terminal follows the window's appearance by default, so a light window never opens a black terminal.")).
				Style(s.FontSize(11.5), s.TextColor(p.Muted))
		})
	})

	a.settingsSection(t("字体与滚动", "Font & Scroll"), "", func() {
		a.settingsFontRow([]string{"terminal", "fontName"}, writeErr)
		a.settingsStepper(t("字号", "Font Size"), "", []string{"terminal", "fontSize"},
			13, 9, 24, 1, 1, "%g px", writeErr)
		cursors := []settingsChoice{
			{t("闪烁方块", "Blinking Block"), "blinkBlock"}, {t("方块", "Block"), "block"},
			{t("闪烁竖线", "Blinking Bar"), "blinkBar"}, {t("竖线", "Bar"), "bar"},
			{t("闪烁下划线", "Blinking Underline"), "blinkUnderline"}, {t("下划线", "Underline"), "underline"},
		}
		a.settingsSelectField(t("光标", "Cursor"), []string{"terminal", "cursorStyle"}, cursors,
			settingsString(a.settingsValues, "terminal", "cursorStyle"), settingsKeepValue, writeErr)
		a.settingsIntStepper(t("滚动回看", "Scrollback"), t("保留的历史行数", "History lines kept"), []string{"terminal", "scrollbackLines"},
			10000, 1000, 100000, 1000, t(" 行", " lines"), writeErr)
	})
	a.settingsFooter(t("支持字体族名（如 JetBrains Mono、SF Mono）或字体文件名；也可直接输入 PostScript 名。",
		"Accepts a family name (JetBrains Mono, SF Mono), a font file name, or a PostScript name."))
}

// settingsTerminalPreview shows the selected theme on a sample session.
func (a *App) settingsTerminalPreview() {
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
	ansi := func(i int) s.Color {
		if i >= 0 && i < len(pal.ansi) {
			return hex(pal.ansi[i])
		}
		return fg
	}
	a.settingsCard(func() {
		ui.Column().Children(func() {
			ui.Row().Style(s.Height(32), s.Padding(0, 12, 0, 12), s.Gap(6), s.Align(s.Center), s.Background(mixColor(bg, fg, 0.06))).Children(func() {
				for _, dot := range []s.Color{hex(0xFF5F57), hex(0xFEBC2E), hex(0x28C840)} {
					ui.Box().Style(s.Width(9), s.Height(9), s.Radius(4.5), s.Background(dot))
				}
				ui.Box().Style(s.Width(8))
				ui.Text("CodeBay-GO — shell").Style(s.FontSize(11), s.TextColor(dim), s.Grow(1))
				ui.Text(pal.name).Style(s.FontSize(10.5), s.TextColor(dim))
			})
			ui.Column().Style(s.Padding(12), s.Gap(5), s.Background(bg)).Children(func() {
				ui.Row().Style(s.Gap(6)).Children(func() {
					ui.Text("$").Style(s.FontSize(11.5), s.TextColor(ansi(2)))
					ui.Text("go test ./...").Style(s.FontSize(11.5), s.TextColor(fg))
				})
				ui.Row().Style(s.Gap(6)).Children(func() {
					ui.Text("$").Style(s.FontSize(11.5), s.TextColor(ansi(2)))
					ui.Text("git status").Style(s.FontSize(11.5), s.TextColor(fg))
				})
				ui.Row().Style(s.Gap(6)).Children(func() {
					ui.Text("✓").Style(s.FontSize(11.5), s.TextColor(ansi(2)))
					ui.Text(t("全部通过", "all tests passed")).Style(s.FontSize(11.5), s.TextColor(dim))
				})
			})
		})
	})
}

func (a *App) settingsNotificationsPage(writeErr *string) {
	p := a.settingsPalette()
	root := ui.Column().Style(s.Gap(20))
	testNote := settingsLocal(a, "settings-notify-test", func() string { return "" })
	root.Children(func() {
		a.settingsPageHeader(t("通知", "Notifications"),
			t("会话需要你审批、提问、完成或出错时如何提醒", "How sessions alert you when they need approval, ask, finish or fail"), nil)
		a.settingsCard(func() {
			a.settingsRow(t("IM 设置", "IM Settings"), t("在飞书中接收通知、处理审批和追问", "Receive notifications and respond to approvals and questions in Feishu"), func() {
				a.settingsSmallButton(t("前往设置", "Open IM settings"), "plain").OnClick(func() { a.navigateSettingsPage(settingsPageIndex("im")) })
			})
			a.settingsToggle(t("启用通知", "Enable Notifications"),
				t("会话在后台需要审批、提问、完成或出错时提醒", "Alerts when a background session needs approval, asks a question, finishes, or fails"),
				[]string{"notifications", "isEnabled"}, true, writeErr)
			a.settingsToggle(t("等待标签着色", "Tint Waiting Tabs"),
				t("会话在等你审批或回答时，标签与侧栏亮起琥珀提示", "Shows an amber badge on tabs and the rail while a session waits for you"),
				[]string{"notifications", "showsBanner"}, true, writeErr)
			a.settingsToggle(t("播放提示音", "Play a Sound"),
				t("通知到达时播放系统提示音", "Plays a system alert sound when notifications fire"),
				[]string{"notifications", "playsSound"}, true, writeErr)
			a.settingsToggle(t("系统通知", "System Notification"), a.notificationHint(),
				[]string{"notifications", "usesNotificationCenter"}, true, writeErr)
			a.settingsRow(t("测试通知", "Test Notification"),
				t("立即发送一条系统通知，确认系统权限是否生效", "Send a sample notification to verify OS permissions"), func() {
					a.settingsSmallButton(t("发送测试通知", "Send Test"), "plain").OnClick(func() {
						*testNote = a.sendTestNotification()
						a.refreshSettings()
					})
				})
		})
		watchUI(func() string { return *testNote }, func(string) {
			if *testNote != "" {
				ui.Text(*testNote).Style(s.FontSize(11.5), s.TextColor(p.Muted))
			}
		})
	})
}

func (a *App) settingsAIPage(writeErr *string) {
	p := a.settingsPalette()
	root := ui.Column().Style(s.Gap(20))
	keyReady := settingsLocal(a, "settings-ai-key", func() bool {
		return ai.NewKeyStore().Load() != ""
	})
	draft := settingsLocal(a, "settings-ai-key-draft", func() string { return "" })
	testNote := settingsLocal(a, "settings-ai-test-note", func() string { return "" })
	testBusy := settingsLocal(a, "settings-ai-test-busy", func() bool { return false })
	testOK := settingsLocal(a, "settings-ai-test-ok", func() bool { return false })
	root.Children(func() {
		a.settingsPageHeader("AI",
			t("兼容 OpenAI 的服务端、代码补全与内置 AI 功能", "OpenAI-compatible server, code completion and built-in AI features"), nil)

		a.settingsSectionHead(t("服务端配置", "Server"), nil)
		a.settingsCard(func() {
			a.settingsTextField(t("服务器", "Server"), t("只填 base URL，请求路径由 CodeBay 拼接", "Base URL only; CodeBay appends the request path"), ai.DefaultBaseURL,
				[]string{"ai", "baseURL"}, false, writeErr)
			a.settingsTextField(t("模型", "Model"), "", "gpt-4o-mini", []string{"ai", "model"}, false, writeErr)
			a.settingsRow(t("API 密钥", "API Key"), "", func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					if *keyReady {
						a.settingsPill("sk-••••••••", "green")
						a.settingsSmallButton(t("移除", "Remove"), "danger").OnClick(func() {
							if err := ai.NewKeyStore().Save(""); err == nil {
								*keyReady = false
								a.refreshSettings()
							}
						})
						return
					}
					a.settingsInput(draft, "sk-…", 220).Password(true)
					a.settingsSmallButton(t("保存", "Save"), "primary").OnClick(func() {
						store := ai.NewKeyStore()
						if err := store.Save(*draft); err != nil {
							*writeErr = t("保存密钥失败：", "Could not save the key: ") + err.Error()
						} else {
							*draft = ""
							*keyReady = store.Load() != ""
							a.refreshSettings()
						}
					})
				})
			})
			a.settingsStepper(t("温度", "Temperature"), "", []string{"ai", "temperature"},
				ai.DefaultTemperature, ai.MinTemperature, ai.MaxTemperature, 0.1, 1, "%.1f", writeErr)
			a.settingsIntStepper(t("回复上限", "Max Reply Tokens"), t("单次回复的 token 上限", "Token limit for one reply"), []string{"ai", "maxTokens"},
				ai.DefaultMaxTokens, ai.MinMaxTokens, ai.MaxMaxTokens, 256, " tokens", writeErr)

			ui.Box().Style(s.Height(1), s.Background(p.Hairline))
			watchUI(func() string {
				return fmt.Sprintf("%t|%t|%s", *testBusy, *testOK, *testNote)
			}, func(string) {
				ui.Row().Style(s.Padding(10, 16), s.Gap(10), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(t("测试连接", "Test Connection")).Style(s.FontSize(13), s.TextColor(p.Ink))
						if *testNote != "" {
							color := p.Red
							switch {
							case *testBusy:
								color = p.Muted
							case *testOK:
								color = p.Green
							}
							ui.Text(*testNote).Style(s.FontSize(11), s.TextColor(color), s.MaxLines(2))
						} else {
							ui.Text(t("发一个短请求确认地址、模型和密钥能配合工作", "Send a short request to prove the address, model and key work together")).
								Style(s.FontSize(11.5), s.TextColor(p.Muted), s.MaxLines(2))
						}
					})
					a.settingsSmallButton(t("发一次", "Send One"), "plain").OnClick(func() {
						if *testBusy {
							return
						}
						*testBusy = true
						*testOK = false
						*testNote = t("正在连接…", "Connecting…")
						settings := a.aiSettings()
						directory := ""
						if project, ok := a.project(a.activeProject); ok {
							directory = project.Path
						}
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
					})
				})
			})
		})
		a.settingsFooter(t("兼容 OpenAI 的服务端。CodeBay 向它发 chat completions：模型厂商、本地推理程序和中间的网关说的都是这一套。这里填的是 base URL——https://api.openai.com/v1、http://localhost:11434/v1——请求路径会拼在它后面。",
			"An OpenAI-compatible server. CodeBay sends chat completions to it: model vendors, local runners and the gateways in between all speak it. The address is a base URL — https://api.openai.com/v1, http://localhost:11434/v1 — and the request path is appended to it."))

		a.settingsSectionHead(t("旁路提问", "Side questions"), nil)
		a.settingsCard(func() {
			a.settingsToggle(t("允许旁路问答使用 AI", "Allow AI side questions"),
				t("向上方配置的服务器和模型发送脱敏后的问题及少量可见任务记录。群内问答还需单独授权。进度查询无需 AI。", "Send sanitized questions and limited visible task evidence to the server and model above. Group questions require separate approval. Progress needs no AI."),
				[]string{"ai", "sideQueryEnabled"}, false, writeErr)
		})
		a.settingsSectionHead(t("代码补全", "Code Completion"), nil)
		a.settingsCard(func() {
			a.settingsToggle(t("代码补全", "Code Completion"),
				t("停顿后在光标处给建议：Tab 接受，Esc 忽略；Ctrl+反斜杠随时请求",
					"Suggests at the cursor once typing rests: Tab accepts, Esc dismisses; Ctrl+backslash asks any time"),
				[]string{"completion", "enabled"}, true, writeErr)
			modes := []settingsChoice{
				{t("自动", "Auto"), string(completion.ModeAuto)},
				{t("FIM 单行/多行补全", "Fill in the Middle"), string(completion.ModeFIM)},
				{t("Next-Edit 改写当前区域", "Next Edit"), string(completion.ModeNES)},
			}
			a.settingsRow(t("补全方式", "Completion Mode"), "", func() {
				a.settingsSegmented(modes, settingsString(a.settingsValues, "completion", "mode"), func(value string) {
					a.settingsWrite(settingsPatch([]string{"completion", "mode"}, settingsKeepValue(value)), writeErr)
				})
			})
			a.settingsTextField(t("补全模型", "Completion Model"), t("留空就用上面的模型；只用某个 FIM 模型时填这里", "Empty follows the model above; name a FIM-only model here"),
				"", []string{"completion", "model"}, true, writeErr)
		})
		a.settingsFooter(t("补全与 Next-Edit 都用这台服务器和这个密钥：FIM 先发服务器的补全端点，它没有就改走 chat 接口，Next-Edit 一直走 chat。防抖、上下文行数、隐私排除等细节在 settings.json 的 completion 组里。",
			"Completion and next-edit both use this server and key: FIM posts to the completion endpoint and, when the server has none, continues over chat; next-edit always uses chat. Debounce, context sizes and privacy excludes live in the completion group of settings.json."))

		a.settingsSectionHead(t("内置功能入口", "Built-in Features"), nil)
		a.settingsCard(func() {
			a.settingsRow(t("改写提示词", "Rewrite Prompt"), t("空页面里，把你写的内容拿过去换个更清楚的说法", "On the blank page, takes what you wrote and comes back with it said more clearly"), func() {
				a.settingsPill(t("附件旁", "Beside the attachments"), "neutral")
			})
			a.settingsRow(t("生成提交信息", "Generate Commit Message"), t("在 Git 面板里，描述已暂存的内容", "In the git panel, describes what is staged"), func() {
				a.settingsPill("Git", "neutral")
			})
		})
		a.settingsFooter(t("两者都要先配好上面三样才会运行。",
			"Neither runs until a server, a model and a key are set above."))
	})
}

func (a *App) settingsAgentsPage(writeErr *string) {
	ready := false
	ui.Column().Style(s.Gap(12)).Children(func() {
		if a.agentDetail == "" {
			a.settingsAgentsHeader()
		}
		ready = a.agentMachineSelector(writeErr)
	})
	if !ready {
		return
	}
	if a.agentDetail != "" {
		a.settingsAgentDetailPage(writeErr)
		return
	}
	root := ui.Column().Style(s.Gap(14))
	installs := settingsLocal(a, "settings-agent-installs-"+strconv.Itoa(a.agentInstallGen), func() map[string]string {
		return a.editorInstalls()
	})
	root.Children(func() {
		a.settingsBiliCard(writeErr)
		a.settingsAgentFilters()
		watchUI(func() string {
			var b strings.Builder
			b.WriteString(a.agentQuery)
			b.WriteByte(0)
			b.WriteString(a.agentFilter)
			for _, kind := range launch.BuiltinKinds() {
				b.WriteByte(0)
				b.WriteString((*installs)[string(kind)])
			}
			return b.String()
		}, func(string) {
			ui.Column().Style(s.Gap(8)).Children(func() {
				a.settingsCard(func() {
					for _, kind := range launch.BuiltinKinds() {
						a.settingsAgentRow(kind, *installs, writeErr)
					}
				})
				ui.Text(t("点击任意 Agent 进入二级详情页，配置路径、参数与版本兼容性。",
					"Click any agent to open its detail page and configure path, arguments and compatibility.")).
					Style(s.FontSize(11.5), s.TextColor(a.settingsPalette().Faint), s.PaddingStart(2))
			})
		})
	})
}

func (a *App) settingsAgentsHeader() {
	e := a.agentEditor
	a.settingsPageHeader("Agents", "", func() {
		if e.loading || !a.settingsScopeReady(e.host) {
			return
		}
		enabled := len(enabledKindsIn(a.editAgentValues()))
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			a.settingsPill(fmt.Sprintf("%d / %d %s", enabled, len(launch.BuiltinKinds()), t("已启用", "enabled")), "accent")
			a.settingsSmallButton(t("重新检测", "Rescan"), "plain").OnClick(func() {
				if a.agentEditor.host != "" {
					a.ensureBiliStatus(a.agentEditor.host, true)
					a.selectAgentMachine(a.agentEditor.host)
					return
				}
				agentVersionCache.Range(func(key, _ any) bool {
					agentVersionCache.Delete(key)
					return true
				})
				a.ensureBiliStatus("", true)
				a.agentInstallGen++
				if a.settingsWin != nil {
					a.settingsWin.Invalidate()
				}
			})
		})
	})
}

func (a *App) settingsAgentFilters() {
	p := a.settingsPalette()
	ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		search := ui.Row().Style(s.Height(30), s.Width(300), s.Padding(0, 8, 0, 8), s.Radius(8), s.Gap(6), s.Align(s.Center), s.Background(p.PopoverGround), s.BorderWidth(1), s.BorderColor(p.Edge))
		search.Children(func() {
			if svg := Chrome("search"); svg != nil {
				ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Faint))
			}
			ui.TextInputBase(bindUI(&a.agentQuery)).Placeholder(t("搜索 Agent…", "Search agents…")).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0))
		})
		ui.Spacer()
		watchUI(func() string { return a.agentFilter }, func(string) {
			a.settingsSegmented([]settingsChoice{
				{t("全部", "All"), ""},
				{t("已安装", "Installed"), "installed"},
				{t("未安装", "Missing"), "missing"},
			}, a.agentFilter, func(value string) { a.agentFilter = value })
		})
	})
}

// settingsChipButton2 is a chip button that reports its own click, for controls
// that live outside a settings row.
func (a *App) settingsChipButton2(label string, run func()) {
	a.settingsSmallButton(label, "plain").OnClick(func() {
		run()
	})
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

func (a *App) settingsAgentRow(kind launch.Kind, installs map[string]string, writeErr *string) {
	if !a.agentVisible(kind, installs) {
		return
	}
	p := a.settingsPalette()
	name := string(kind)
	if agent, err := launch.Builtin(kind); err == nil {
		name = agent.Name
	}
	on := agentEnabledIn(a.editAgentValues(), string(kind))
	// One card holds every agent, divided by hairlines, as the Swift page lists them.
	if a.settingsRows > 0 {
		ui.Box().Style(s.Height(1), s.Background(p.Hairline))
	}
	a.settingsRows++
	ui.Column().Style(s.Padding(10, 14), s.Gap(0)).Children(func() {
		path, installed := installs[string(kind)]
		if installed && a.agentEditor.host == "" {
			a.probeAgentVersion(string(kind), path)
		}
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			a.agentMarkChip(string(kind), 26)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Text(name).Style(s.FontSize(12.5), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.SingleLine(true))
					if settingsString(a.editAgentValues(), "defaultSessionAgent") == string(kind) {
						a.settingsPill(t("默认", "Default"), "accent")
					}
				})
				if installed {
					detail := shorten(path)
					if version := a.editorVersion(string(kind)); version != "" {
						detail = version + " · " + detail
					}
					ui.Text(detail).Style(s.FontSize(10.5), s.TextColor(p.Faint), s.MaxLines(1), s.Ellipsis("…"))
				} else {
					ui.Text(a.commandMissingLabel()).Style(s.FontSize(10.5), s.TextColor(p.Amber))
				}
			})
			// Warn only about a version that is known and too old: an answer still
			// in flight is not a fault, and marking it would flash on every open.
			if installed {
				if version := a.editorVersion(string(kind)); version != "" {
					if verdict, _ := agentCompatibility(string(kind), version); verdict == "below" {
						if svg := Chrome("alert"); svg != nil {
							ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Amber))
						}
					}
				}
			}
			a.switchControl(&on).Label(name).OnChange(func() {
				a.settingsWrite(map[string]any{
					"agents": settingsWithAgentField(a.editAgentValues(), string(kind), "isEnabled", on),
				}, writeErr)
				if on {
					if pr, ok := a.project(a.activeProject); ok && pr.Remote == a.agentEditor.host && *writeErr == "" {
						a.scanProject(pr)
					}
				}
			})
			a.rowChevron(t("打开 Agent 设置", "Open agent settings"), func() {
				a.agentDetail = string(kind)
			})
		})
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

func (a *App) settingsProjectsPage(writeErr *string) {
	p := a.settingsPalette()
	a.settingsPageHeader(t("项目", "Projects"),
		t("工作区扫描、忽略规则与远程 SSH 连接", "Workspace scanning, ignore rules and remote SSH"), nil)

	a.settingsSection(t("工作区扫描", "Workspace Scanning"), "", func() {
		a.settingsToggle(t("自动扫描会话", "Scan Sessions Automatically"), "", []string{"autoScan"}, true, writeErr)
		a.settingsToggle(t("自动索引新项目", "Index New Projects Automatically"), "", []string{"autoScanDefaultDirectoryForNewProjects"}, true, writeErr)
		value := settingsString(a.settingsValues, "defaultProjectDirectory")
		a.settingsRow(t("默认项目目录", "Default Project Directory"),
			t("新建项目默认使用的根目录", "Root directory new projects start in"), func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					a.settingsInput(&value, "", 200).OnChange(func() {
						var stored any = value
						if value == "" {
							stored = nil
						}
						a.persistSettings(settingsPatch([]string{"defaultProjectDirectory"}, stored), writeErr)
					})
					a.settingsSmallButton(t("选择…", "Choose…"), "plain").OnClick(func() {
						a.chooseSettingsDirectory([]string{"defaultProjectDirectory"}, writeErr)
					})
				})
			})
		a.settingsIgnoreRulesField(writeErr)
		a.settingsIntStepper(t("Git 仓库扫描深度", "Git Repo Scan Depth"),
			t("自动发现子仓库时的最大目录层级（默认 2 层）", "Max folder depth when auto-discovering Git repositories (default 2)"),
			[]string{"git", "scanMaxDepth"}, gitread.DefaultRepoScanDepth,
			gitread.MinRepoScanDepth, gitread.MaxRepoScanDepth, 1, t(" 层", " levels"), writeErr)
	})

	a.settingsSection(t("远程 SSH", "Remote SSH"), "", func() {
		a.settingsIntStepper(t("连接超时", "Connect Timeout"), "",
			[]string{"remote", "connectTimeoutSeconds"}, defaultRemoteConnectSeconds,
			remoteConnectMin, remoteConnectMax, 15, t(" 秒", "s"), writeErr)
		hostKeys := []settingsChoice{
			{label: t("新主机自动信任，变更则拒绝", "Trust new hosts, refuse changed keys"), value: "accept-new"},
			{label: t("信任任何主机密钥", "Trust any host key"), value: "yes"},
			{label: t("交由 ssh 决定", "Leave it to ssh"), value: "ask"},
		}
		a.settingsSelectField(t("主机密钥", "Host Key"), []string{"remote", "hostKeyPolicy"}, hostKeys,
			sshHostKeyPolicy(), settingsKeepValue, writeErr)
	})
	ui.Text(t("主机名可用 ~/.ssh/config 里的 Host 别名。", "Host names may be aliases from ~/.ssh/config.")).
		Style(s.FontSize(11.5), s.TextColor(p.Faint), s.PaddingStart(2))
}

// settingsIgnoreRulesField edits the ignore list as one comma-separated line.
func (a *App) settingsIgnoreRulesField(writeErr *string) {
	value := strings.Join(settingsRuleList(a.settingsValues), ", ")
	a.settingsRow(t("忽略规则（逗号分隔）", "Ignore Rules (comma-separated)"),
		t("扫描工作区时跳过匹配的目录", "Directories skipped while scanning workspaces"), func() {
			a.settingsInput(&value, "", 240).OnChange(func() {
				a.persistSettings(settingsPatch([]string{"ignoreRules"}, settingsSplitRules(value)), writeErr)
			})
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

func (a *App) settingsAdvancedPage(writeErr *string) {
	c := ui.Current()
	p := a.settingsPalette()
	a.settingsPageHeader(t("高级", "Advanced"),
		t("诊断与维护、路径与环境信息", "Diagnostics, maintenance, paths and environment"), nil)

	a.settingsSection(t("诊断与维护", "Diagnostics & Maintenance"), "", func() {
		levels := []settingsChoice{{"debug", "debug"}, {"info", "info"}, {"warning", "warning"}, {"error", "error"}}
		a.settingsRow(t("日志级别", "Log Level"), "", func() {
			a.settingsSegmented(levels, settingsString(a.settingsValues, "logLevel"), func(value string) {
				a.settingsWrite(settingsPatch([]string{"logLevel"}, value), writeErr)
			})
		})
		value := settingsString(a.settingsValues, "dataDirectoryOverride")
		a.settingsRow(t("数据目录覆盖", "Data Directory Override"),
			t("留空使用默认数据目录", "Empty uses the default data directory"), func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					a.settingsInput(&value, "", 180).OnChange(func() {
						var stored any = value
						if value == "" {
							stored = nil
						}
						a.persistSettings(settingsPatch([]string{"dataDirectoryOverride"}, stored), writeErr)
					})
					a.settingsSmallButton(t("选择…", "Choose…"), "plain").OnClick(func() {
						a.chooseSettingsDirectory([]string{"dataDirectoryOverride"}, writeErr)
					})
				})
			})
		a.settingsRow(t("重建索引", "Rebuild Index"), t("重新扫描所有项目并索引会话", "Rescan every project and index sessions"), func() {
			a.settingsSmallButton(t("重建", "Rebuild"), "plain").OnClick(func() {
				a.rescan()
			})
		})
	})

	logFile := settingsLogFileValue()
	a.settingsSection(t("路径与环境信息", "Paths & Environment"), "", func() {
		a.settingsRow(t("日志文件", "Log file"), logFile, func() {
			a.settingsSmallButton(t("复制", "Copy"), "plain").OnClick(func() {
				if !(logFile != "") {
					return
				}
				c.WriteClipboard(logFile)
			})
		})
	})
	ui.Text(t("Agent 搜索路径 (PATH)", "Agent Search Paths (PATH)")).Style(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(p.Muted), s.Padding(0, 2))
	paths := launch.Machine{}.Resolver().SearchPaths()
	a.settingsCard(func() {
		ui.Column().Style(s.Padding(8, 12), s.Gap(4)).Children(func() {
			if len(paths) == 0 {
				ui.Text(t("未找到搜索路径", "No search paths found")).Style(s.FontSize(11.5), s.TextColor(p.Faint))
				return
			}
			for i, path := range paths {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(strconv.Itoa(i+1)).Style(s.FontSize(10.5), s.TextColor(p.Faint), s.MinWidth(14))
					ui.Text(path).Style(s.FontSize(11.5), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
				})
			}
		})
	})
	ui.Row().Children(func() {
		a.settingsSmallButton(t("复制全部 PATH", "Copy All PATH"), "ghost").OnClick(func() {
			c.WriteClipboard(strings.Join(paths, "\n"))
		})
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
func (a *App) settingsChipButton(label string) ui.Element {
	return a.settingsSmallButton(label, "plain")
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

// agentVersionsKey publishes probe completion to the settings layout.
func (a *App) agentVersionsKey() string {
	var b strings.Builder
	for _, kind := range launch.BuiltinKinds() {
		b.WriteString(string(kind))
		b.WriteByte('=')
		b.WriteString(a.editorVersion(string(kind)))
		b.WriteByte(0)
	}
	return b.String()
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
func (a *App) settingsAgentDetailPage(writeErr *string) {
	p := a.settingsPalette()
	kind := launch.Kind(a.agentDetail)
	name, executable := string(kind), string(kind)
	if agent, err := launch.Builtin(kind); err == nil {
		name, executable = agent.Name, agent.Executable
	}
	installs := a.editorInstalls()
	path, installed := installs[string(kind)]
	ui.Column().Style(s.Gap(14)).Children(func() {
		ui.Row().Style(s.Height(26), s.Gap(6), s.Align(s.Center)).Children(func() {
			a.settingsBackButton("Agents", func() { a.agentDetail = "" })
			ui.Text("/").Style(s.FontSize(12), s.TextColor(p.Faint))
			ui.Text(name).Style(s.FontSize(12), s.TextColor(p.Muted))
			values := a.editAgentValues()
			if agentEnabledIn(values, string(kind)) && settingsString(values, "defaultSessionAgent") != string(kind) {
				ui.Spacer()
				a.settingsSmallButton(t("设为默认", "Set as default"), "plain").OnClick(func() { a.settingsWrite(map[string]any{"defaultSessionAgent": string(kind)}, writeErr) })
			}
		})

		a.settingsCard(func() {
			ui.Column().Style(s.Padding(14), s.Gap(12)).Children(func() {
				ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
					a.agentMarkChip(string(kind), 36)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Text(name).Style(s.FontSize(18), s.FontWeight(s.Bold), s.TextColor(p.Ink))
							if installed {
								a.settingsPill(t("已安装", "Installed"), "green")
							} else {
								a.settingsPill(a.commandMissingLabel(), "amber")
							}
							if settingsString(a.editAgentValues(), "defaultSessionAgent") == string(kind) {
								a.settingsPill(t("默认", "Default"), "accent")
							}
						})
						if guide, ok := agentGuideFor(string(kind)); ok && guide.Summary != "" {
							ui.Text(guide.Summary).Style(s.FontSize(11.5), s.TextColor(p.Muted), s.MaxLines(2))
						}
						if installed {
							detail := path
							if version := a.editorVersion(string(kind)); version != "" {
								detail = version + " · " + detail
							}
							ui.Text(shorten(detail)).Style(s.FontSize(11.5), s.TextColor(p.Muted), s.MaxLines(1), s.Ellipsis("…"))
						} else {
							ui.Text(a.commandMissingLabel()).
								Style(s.FontSize(11.5), s.TextColor(p.Amber))
						}
					})
				})
				ui.Box().Style(s.Height(1), s.Background(p.Hairline))
				enabled := agentEnabledIn(a.editAgentValues(), string(kind))
				ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(t("启用", "Enabled")).Style(s.FontSize(13), s.TextColor(p.Ink))
						ui.Text(t("关闭的 Agent 不进入 composer", "A disabled agent stays out of the composer")).
							Style(s.FontSize(11.5), s.TextColor(p.Muted))
					})
					a.settingsSwitch(&enabled).OnChange(func() {
						a.settingsWrite(map[string]any{
							"agents": settingsWithAgentField(a.editAgentValues(), string(kind), "isEnabled", enabled),
						}, writeErr)
					})
				})
			})
		})

		a.settingsSectionHead(t("运行覆盖配置", "Overrides"), func() {
			a.settingsSmallButton(t("重置配置", "Reset Configuration"), "ghost").OnClick(func() {
				a.resetAgentSettings(string(kind), writeErr)
			})
		})
		a.settingsCard(func() {
			command := agentSettingsFrom(a.editAgentValues(), string(kind)).ExecutablePath
			a.settingsRow(t("可执行文件", "Executable"), t("留空用默认的 ", "Empty uses ")+executable, func() {
				a.settingsInput(&command, executable, 200).OnChange(func() {
					var stored any = command
					if command == "" {
						stored = nil
					}
					a.persistSettings(map[string]any{
						"agents": settingsWithAgentField(a.editAgentValues(), string(kind), "executablePath", stored),
					}, writeErr)
				})
			})
			extra := strings.Join(agentSettingsFrom(a.editAgentValues(), string(kind)).ExtraArguments, " ")
			a.settingsRow(t("额外参数", "Extra Arguments"), t("启动这个 Agent 时追加，空格分隔", "Appended when this agent starts, space separated"), func() {
				a.settingsInput(&extra, "--flag value", 200).OnChange(func() {
					fields := strings.Fields(extra)
					stored := make([]any, 0, len(fields))
					for _, field := range fields {
						stored = append(stored, field)
					}
					a.persistSettings(map[string]any{
						"agents": settingsWithAgentField(a.editAgentValues(), string(kind), "extraArguments", stored),
					}, writeErr)
				})
			})
			sessions := agentSettingsFrom(a.editAgentValues(), string(kind)).SessionsRoot
			a.settingsRow(t("会话目录", "Session Directory"), t("留空用这个 Agent 自己的默认位置", "Empty uses the agent's own default"), func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					if a.agentEditor.host == "" {
						a.settingsSmallButton(t("选择…", "Choose…"), "plain").OnClick(func() { a.chooseAgentDirectory(string(kind), writeErr) })
					}
					a.settingsInput(&sessions, t("默认位置", "Default"), 160).OnChange(func() {
						var stored any = sessions
						if sessions == "" {
							stored = nil
						}
						a.persistSettings(map[string]any{
							"agents": settingsWithAgentField(a.editAgentValues(), string(kind), "sessionsDirectoryOverride", stored),
						}, writeErr)
					})
				})
			})
		})
		ui.Text(t("这些覆盖项只影响当前作用域里的这个 Agent；留空即恢复默认。",
			"These overrides apply to this agent in the current scope; empty restores the default.")).
			Style(s.FontSize(11.5), s.TextColor(p.Faint), s.PaddingStart(2))
		a.settingsAgentActions(string(kind), writeErr)
		if a.agentEditor.failure == "" {
			a.settingsAgentInstallPanel(string(kind), path)
		}
	})
}

// settingsFontRow picks the font family stored at path: the field filters the
// installed monospaced families, and a chip picks one. Empty is the design
// stack, so a machine with JetBrains Mono installed opens on it.
func (a *App) settingsFontRow(path []string, writeErr *string) {
	current := settingsString(a.settingsValues, path...)
	fallback := defaultMonoFamily()
	value := current
	a.settingsRow(t("字体族", "Font Family"),
		t("留空用 ", "Empty uses ")+fallback+t("；输入可筛选，点一下即选中", "; type to filter, click to pick"), func() {
			a.settingsInput(&value, fallback, 200).OnChange(func() {
				var stored any = strings.TrimSpace(value)
				if strings.TrimSpace(value) == "" {
					stored = nil
				}
				a.persistSettings(settingsPatch(path, stored), writeErr)
			})
		})
	// The chips follow the field while it is being typed, not only after a save.
	watchUI(func() string { return value }, func(query string) {
		choices := append([]string{""}, matchingMonoFamilies(query)...)
		// The chips sit under the row, so they carry their own air: against the next
		// row's hairline they would otherwise touch it.
		for start := 0; start < len(choices); start += 3 {
			ui.Row().Style(s.Gap(6), s.Padding(0, 14)).Children(func() {
				for i := start; i < start+3 && i < len(choices); i++ {
					a.settingsFontChip(path, current, fallback, choices[i], writeErr)
				}
			})
		}
	})
	ui.Box().Style(s.Height(10))
}

// settingsFontChip is one family in that list: the design stack when name is
// empty, and checked when it is the one in use.
func (a *App) settingsFontChip(path []string, current, fallback, name string, writeErr *string) {
	p := a.settingsPalette()
	label := name
	if label == "" {
		label = t("系统默认（", "System (") + fallback + t("）", ")")
	}
	selected := strings.EqualFold(current, name) || (current == "" && name == "")
	chip := ui.Row().Style(s.Height(24), s.Padding(0, 8), s.Radius(rowRadius), s.Gap(4), s.Align(s.Center))
	switch {
	case selected:
		chip.Style(s.Background(p.Selection), s.BorderWidth(1), s.BorderColor(p.Edge))
	default:
		chip.Style(s.Background(p.Chip))
		chip.Style(s.Hover(s.Background(p.Hover)))
	}
	chip.Children(func() {
		ui.Text(label).Style(s.FontSize(11), s.TextColor(p.Ink), s.MaxLines(1))
	})
	chip.OnClick(func() {
		if !selected {
			var stored any = name
			if name == "" {
				stored = nil
			}
			a.settingsWrite(settingsPatch(path, stored), writeErr)
		}
	})
}

// agentMarkChip is an agent's mark on its accent's soft tint, as the Swift list
// draws each row's icon.
func (a *App) agentMarkChip(kind string, size float32) {
	p := a.settingsPalette()
	ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size*0.28), s.NoShrink(true), s.Background(a.agentSoft(kind)), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		AgentMark(kind, size*0.62, agentColor(p, agentsession.AgentKind(kind)))
	})
}

// rowChevron is the disclosure arrow at a row's end: a hit area and a hover
// wash, with no frame of its own.
func (a *App) rowChevron(label string, run func()) {
	p := a.settingsPalette()
	arrow := ui.Row().Style(s.Width(16), s.Height(22), s.Radius(5), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Label(label)
	arrow.Style(s.Hover(s.Background(p.Hover)))
	arrow.Children(func() {
		if svg := Chrome("chevron-right"); svg != nil {
			ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Faint))
		}
	})
	arrow.OnClick(func() {
		run()
	})
}
