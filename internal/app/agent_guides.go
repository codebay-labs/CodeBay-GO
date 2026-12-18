package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// agentInstallCommand is one way to put an agent's CLI on this machine.
type agentInstallCommand struct {
	Method  string
	Command string
	Note    string
}

// agentInstallGuide is what the settings page says about an agent before the
// user has it: the version this build drives and the commands that get there.
type agentInstallGuide struct {
	Minimum     string
	Verified    string
	Commands    []agentInstallCommand
	Upgrade     string
	Note        string
	Summary     string
	DocsURL     string
	Requirement string
}

// agentGuides are the Swift app's AgentInstallGuide entries, kept as data so the
// window can answer "what do I type" without a network round trip.
var agentGuides = map[string]agentInstallGuide{
	"claudecode": {
		Summary:  "Anthropic 的编程 Agent，读现有代码库、做重构最稳。",
		Minimum:  "2.0.0",
		Verified: "2.1.292",
		Commands: []agentInstallCommand{
			{"homebrew", "brew install --cask claude-code", ""},
			{"node", "npm install -g @anthropic-ai/claude-code", "The vendor marks the npm install deprecated; Homebrew is preferred."},
			{"official", "curl -fsSL https://claude.ai/install.sh | bash", ""},
		},
		Upgrade: "brew upgrade --cask claude-code",
		Note:    "CodeBay drives the 2.x CLI: --resume, and sessions under ~/.claude.",
		DocsURL: "https://code.claude.com/docs/en/setup",
	},
	"codex": {
		Summary:  "OpenAI 的编程 Agent，日常改动的语言覆盖很广。",
		Minimum:  "0.120.0",
		Verified: "0.162.1",
		Commands: []agentInstallCommand{
			{"homebrew", "brew install --cask codex", ""},
			{"node", "npm install -g @openai/codex", ""},
			{"official", "curl -fsSL https://chatgpt.com/codex/install.sh | sh", ""},
		},
		Upgrade: "brew upgrade --cask codex",
		Note:    "Adapted to Codex 0.162.1; older 0.x releases moved the session files.",
		DocsURL: "https://github.com/openai/codex#readme",
	},
	"opencode": {
		Summary:  "开源、本地优先，模型、供应商与工作流都自己带。",
		Minimum:  "1.0.0",
		Verified: "2.0.32",
		Commands: []agentInstallCommand{
			{"homebrew", "brew install opencode", "Installs the 2.x line."},
			{"homebrew", "brew install anomalyco/tap/opencode", "Installs the 1.x line."},
			{"node", "npm install -g @opencode/cli", "Installs the 2.x line."},
			{"node", "npm install -g opencode-ai", "Installs the 1.x line."},
			{"official", "curl -fsSL https://opencode.ai/v2/install | bash", "Installs the 2.x line."},
			{"official", "curl -fsSL https://opencode.ai/install | bash", "Installs the 1.x line."},
		},
		Upgrade: "brew upgrade opencode",
		Note:    "CodeBay drives both OpenCode lines; 2.x keeps the same session database.",
		DocsURL: "https://opencode.ai/v2/docs/",
	},
	"deepseek": {
		Summary:     "DeepSeek Harness（dsh）：终端走 dsh-tui，ACP 对话视图走 dsh acp profile。",
		Minimum:     "0.2.0-rc.2",
		Verified:    "0.2.0-rc.2",
		Commands:    []agentInstallCommand{{"node", "npm install -g @deepseek-ai/dsh @deepseek-harness-tui/dsh-tui", "Needs Node.js and pnpm."}},
		Upgrade:     "npm install -g @deepseek-ai/dsh@latest @deepseek-harness-tui/dsh-tui@latest",
		Note:        "Adapted to dsh 0.2.0-rc.2 with the dsh-tui 0.14.0 profile.",
		DocsURL:     "https://github.com/ccch1mneyyy/dsh-TUI#readme",
		Requirement: "dsh plugin --profile dsh-tui add @deepseek-harness-tui/dsh-tui",
	},
	"antigravity": {
		Summary:  "Google Antigravity（agy）：原生支持 ACP 对话视图、模型/思考强度/权限模式切换与历史会话索引。",
		Minimum:  "1.5.0",
		Verified: "1.5.29",
		Commands: []agentInstallCommand{
			{"official", "agy install", "Install Antigravity CLI from antigravity.google/docs and run agy login."},
		},
		Upgrade: "agy update",
		Note:    "Adapted to agy 1.5.29: agy acp stdio server, --conversation resume, and ~/.gemini/antigravity-cli/conversation_summaries.db.",
		DocsURL: "https://antigravity.google/docs/cli/reference",
	},
	"omp": {
		Summary:  "Oh My Pi，轻量终端 harness，支持会话恢复。",
		Minimum:  "18.1.20",
		Verified: "18.11.1",
		Commands: []agentInstallCommand{
			{"homebrew", "brew install can1357/tap/omp", ""},
			{"node", "bun install -g @oh-my-pi/pi-coding-agent", "Uses Bun, not Node.js."},
			{"official", "curl -fsSL https://omp.sh/install | sh", ""},
		},
		Upgrade: "brew upgrade omp",
		Note:    "Adapted to omp 18.1.20's session-directory slug rule.",
		DocsURL: "https://github.com/can1357/oh-my-pi#install",
	},
}

// agentGuideFor reads the guide of a built-in kind, by its settings key.
func agentGuideFor(kind string) (agentInstallGuide, bool) {
	guide, ok := agentGuides[strings.ToLower(kind)]
	return guide, ok
}

// parseVersionParts splits a version into its numbers and its pre-release tail.
func parseVersionParts(text string) ([]int, string) {
	cleaned := strings.TrimPrefix(strings.TrimSpace(text), "v")
	core := cleaned
	pre := ""
	if index := strings.IndexAny(cleaned, "-+"); index >= 0 {
		core, pre = cleaned[:index], cleaned[index+1:]
	}
	var parts []int
	for _, field := range strings.Split(core, ".") {
		value, err := strconv.Atoi(field)
		if err != nil {
			break
		}
		parts = append(parts, value)
	}
	return parts, pre
}

// compareVersions orders two versions: negative when a is older than b.
func compareVersions(a, b string) int {
	left, leftPre := parseVersionParts(a)
	right, rightPre := parseVersionParts(b)
	for i := 0; i < len(left) || i < len(right); i++ {
		var l, r int
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		if l != r {
			if l < r {
				return -1
			}
			return 1
		}
	}
	switch {
	case leftPre == rightPre:
		return 0
	case leftPre == "":
		return 1
	case rightPre == "":
		return -1
	}
	return strings.Compare(leftPre, rightPre)
}

// agentCompatibility says whether the installed version is one this build drives.
func agentCompatibility(kind, installed string) (verdict, required string) {
	guide, ok := agentGuideFor(kind)
	if !ok {
		return "unknown", ""
	}
	if installed == "" {
		return "missing", guide.Minimum
	}
	if compareVersions(installed, guide.Minimum) < 0 {
		return "below", guide.Minimum
	}
	return "supported", guide.Minimum
}

// settingsAgentInstallPanel is the block under a built-in agent: what this
// machine has, the version the build drives, and the commands that close the gap.
func (a *App) settingsAgentInstallPanel(kind, path string) {
	p := a.settingsPalette()
	guide, ok := agentGuideFor(kind)
	if !ok {
		return
	}
	// A path on disk but no version yet is "installed, still asking": only a
	// command that does not resolve is missing.
	if path != "" {
		a.probeAgentVersion(kind, path)
	}
	installed := agentVersion(kind)
	verdict, required := agentCompatibility(kind, installed)
	if path == "" {
		verdict = "missing"
	} else if installed == "" {
		verdict = "installed"
	}
	status := t("未找到该命令", "Command not found")
	colour := p.Amber
	switch verdict {
	case "supported":
		status = t("已安装 ", "Installed ") + installed
		colour = p.Green
	case "installed":
		status = t("已安装，版本待确认", "Installed, version pending")
		colour = p.Muted
	case "below":
		status = installed + t("，低于需要的 ", ", older than ") + "v" + required
	}
	installedText := installed
	if installedText == "" {
		if path == "" {
			installedText = t("未安装", "Not installed")
		} else {
			installedText = t("待确认", "Pending")
		}
	}
	a.settingsSectionHead(t("版本与驱动兼容性", "Version & Compatibility"), nil)
	a.settingsCard(func() {
		ui.Column().Style(s.Padding(12, 14), s.Gap(10)).Children(func() {
			ui.Text(status).Style(s.FontSize(12), s.TextColor(colour))
			cols := []struct{ label, value string }{
				{t("已安装版本", "Installed"), installedText},
				{t("需要版本", "Required"), "≥ " + required},
				{t("已适配基准", "Verified"), guide.Verified},
			}
			ui.Row().Style(s.Gap(8)).Children(func() {
				for _, col := range cols {
					ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Padding(8, 10), s.Radius(8), s.Background(p.Chip), s.Gap(2)).Children(func() {
						ui.Text(col.label).Style(s.FontSize(10), s.TextColor(p.Faint))
						ui.Text(col.value).Style(s.FontSize(11.5), s.TextColor(p.Ink), s.MaxLines(1), s.Ellipsis("…"))
					})
				}
			})
			if guide.Note != "" {
				ui.Text(guide.Note).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(2))
			}
			switch verdict {
			case "missing":
				a.agentCommandBlock(t("安装方式", "Install with:"), guide.Commands)
			case "below":
				a.agentCommandBlock(t("升级方式", "Upgrade with:"), []agentInstallCommand{{Method: "homebrew", Command: guide.Upgrade}})
			}
			if guide.Requirement != "" && verdict != "supported" {
				a.agentCommandBlock(t("再补一个 dsh-tui profile：", "Add the dsh-tui profile with:"),
					[]agentInstallCommand{{Command: guide.Requirement}})
			}
			if guide.DocsURL != "" {
				ui.Row().Children(func() {
					a.settingsSmallButton(t("打开文档", "Open Docs"), "plain").OnClick(func() {
						a.openExternal(guide.DocsURL)
					})
				})
			}
		})
	})
}

// agentCommandBlock is a set of copyable install commands on the chip colour.
func (a *App) agentCommandBlock(title string, commands []agentInstallCommand) {
	c := ui.Current()
	p := a.settingsPalette()
	ui.Column().Style(s.Gap(6), s.Padding(9, 10), s.Radius(rowRadius), s.Background(p.Chip)).Children(func() {
		ui.Text(title).Style(s.FontSize(10.5), s.FontWeight(s.Bold), s.TextColor(p.Muted))
		for _, command := range commands {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				if command.Method != "" {
					ui.Text(agentMethodTitle(command.Method)).Style(s.FontSize(10), s.TextColor(p.Faint))
				}
				ui.Text(command.Command).Style(s.FontSize(10.5), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
				a.settingsSmallButton(t("复制", "Copy"), "ghost").OnClick(func() {
					c.WriteClipboard(command.Command)
				})
			})
			if command.Note != "" {
				ui.Text(command.Note).Style(s.FontSize(9.5), s.TextColor(p.Faint))
			}
		}
	})
}

// agentMethodTitle names an install method, as the Swift panel does.
func agentMethodTitle(method string) string {
	switch method {
	case "homebrew":
		return t("Homebrew", "Homebrew")
	case "node":
		return t("Node.js / Bun", "Node.js / Bun")
	case "official":
		return t("官方安装脚本", "Official installer")
	}
	return method
}

// agentHomepages are the agents' own sites, as the Swift app opens them.
var agentHomepages = map[string]string{
	"claudecode":  "https://www.anthropic.com/claude-code",
	"codex":       "https://openai.com/codex/",
	"opencode":    "https://opencode.ai/",
	"deepseek":    "https://github.com/ccch1mneyyy/dsh-TUI#readme",
	"antigravity": "https://antigravity.google/docs",
	"omp":         "https://github.com/can1357/oh-my-pi#install",
}

// settingsAgentActions is the line under an agent's overrides: where its site is,
// and the reset that puts an agent back to the defaults.
func (a *App) settingsAgentActions(kind string, writeErr *string) {
	p := a.settingsPalette()
	ui.Row().Style(s.Gap(8), s.Padding(0, agentPageInset)).Children(func() {
		if url, ok := agentHomepages[strings.ToLower(kind)]; ok {
			a.settingsSmallButton(t("打开官网", "Open Website"), "plain").OnClick(func() {
				a.openExternal(url)
			})
		}
		a.settingsSmallButton(t("重置配置", "Reset Configuration"), "ghost").OnClick(func() {
			a.resetAgentSettings(kind, writeErr)
		})
		_ = p
	})
}

// resetAgentSettings drops a built-in agent's overrides, leaving it as shipped.
func (a *App) resetAgentSettings(kind string, writeErr *string) {
	values := a.agentSettingsValues()
	for _, field := range []string{"executablePath", "extraArguments", "sessionsDirectoryOverride"} {
		values = map[string]any{"agents": settingsWithAgentField(values, kind, field, nil)}
	}
	a.settingsWrite(map[string]any{"agents": values["agents"]}, writeErr)
}

// chooseAgentDirectory picks the sessions directory with the system's folder
// dialog and stores it, as the Swift editor's Choose… does.
func (a *App) chooseAgentDirectory(kind string, writeErr *string) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:            a.settingsDialogWindow(),
		Title:             t("选择会话目录", "Choose the sessions directory"),
		Directory:         true,
		CreateDirectories: true,
	})
	a.afterSettingsDialog()
	if err != nil || len(paths) == 0 {
		return
	}
	a.settingsWrite(map[string]any{
		"agents": settingsWithAgentField(a.agentSettingsValues(), kind, "sessionsDirectoryOverride", paths[0]),
	}, writeErr)
}

// agentPageInset is the inset every block under an agent's card uses, so the
// panel lines up with the card's own rows.
const agentPageInset float32 = 14
