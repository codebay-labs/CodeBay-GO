package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

// settingsCustomAgentSection lists user-defined agents and installs one from a
// pasted definition: a plugin is data, not code, so JSON is the whole format.
func (a *App) settingsCustomAgentSection(c *ui.Context) {
	p := a.palette
	definitions := a.customAgents()
	ui.Field(c, t("自定义 Agent", "Custom agents"), func() {
		ui.Column(c).Gap(4).Children(func() {
			if len(definitions) == 0 {
				ui.Text(c, t("还没有自定义 Agent。", "No custom agents yet.")).FontSize(11).TextColor(p.Faint)
			}
			for _, definition := range definitions {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, definition.Name).FontSize(12).TextColor(p.Ink)
					ui.Text(c, customAgentKind(definition.ID)).FontSize(10).TextColor(p.Faint).Grow(1)
					if definition.ExecutableName != "" {
						ui.Text(c, definition.ExecutableName).FontSize(10).TextColor(p.Muted)
					}
					if ui.Button(c, t("移除", "Remove")).FontSize(10).Clicked() {
						a.removeCustomAgent(definition.ID)
					}
				})
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if ui.Button(c, t("＋ 从 JSON 添加", "＋ Add from JSON")).FontSize(11).Clicked() {
					a.customOpen = true
					a.customErr = ""
					a.customDraft = defaultCustomAgentTemplate()
				}
				if a.customInfo != "" {
					ui.Text(c, a.customInfo).FontSize(10).TextColor(p.Green)
				}
			})
		})
	}).Description(t("定义保存在 settings.json 的 customAgents；添加后会自动重新扫描当前项目",
		"Definitions live in settings.json under customAgents; adding one rescans the current project."))

	ui.Modal(c, &a.customOpen, func() {
		ui.Column(c).Width(520).Gap(10).Children(func() {
			ui.Text(c, t("添加自定义 Agent", "Add a custom agent")).FontSize(15).Bold().TextColor(p.Ink)
			ui.TextArea(c, &a.customDraft).FontSize(12).Height(220).FillWidth()
			if a.customErr != "" {
				ui.Text(c, a.customErr).FontSize(11).TextColor(p.Red).MaxLines(3)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					a.customOpen = false
				}
				if ui.PrimaryButton(c, t("校验并添加", "Test and Add")).Clicked() {
					a.installCustomAgent()
				}
			})
		})
	})
}

// installCustomAgent validates the pasted definition and saves it.
func (a *App) installCustomAgent() {
	var definition customAgent
	if err := json.Unmarshal([]byte(a.customDraft), &definition); err != nil {
		a.customErr = t("JSON 解析失败：", "JSON could not be parsed: ") + err.Error()
		return
	}
	definition.ID = strings.TrimSpace(definition.ID)
	definition.Name = strings.TrimSpace(definition.Name)
	switch {
	case definition.ID == "":
		a.customErr = t("缺少 id", "The id is missing.")
		return
	case definition.Name == "":
		a.customErr = t("缺少 name", "The name is missing.")
		return
	case strings.ContainsAny(definition.ID, " :/"):
		a.customErr = t("id 不能包含空格、冒号或斜杠", "The id cannot contain a space, colon or slash.")
		return
	case definition.ExecutableName == "" && definition.SessionsDirectory == "":
		a.customErr = t("至少要有 executableName（用于启动）或 sessionsDirectory（用于扫描）",
			"Set executableName (to launch) or sessionsDirectory (to scan), or both.")
		return
	}
	if err := a.saveCustomAgent(definition); err != nil {
		a.customErr = t("保存失败：", "Could not save: ") + err.Error()
		return
	}
	a.customErr = ""
	a.customOpen = false
	a.customInfo = t("已添加 ", "Added ") + definition.Name
	if project, ok := a.project(a.activeProject); ok {
		a.scanProject(project)
	}
}

// removeCustomAgent drops a definition; the sessions on disk stay where they are.
func (a *App) removeCustomAgent(id string) {
	current, _ := a.settingsValues["customAgents"].([]any)
	keep := make([]any, 0, len(current))
	for _, item := range current {
		if object, ok := item.(map[string]any); ok {
			if name, _ := object["id"].(string); name == id {
				continue
			}
		}
		keep = append(keep, item)
	}
	if err := a.saveSetting([]string{"customAgents"}, keep); err != nil {
		a.customInfo = t("移除失败：", "Could not remove: ") + err.Error()
		return
	}
	a.customInfo = t("已移除 ", "Removed ") + id
}

// defaultCustomAgentTemplate is what the dialog opens with: the fields that
// matter, in the order a definition reads.
func defaultCustomAgentTemplate() string {
	return `{
  "id": "aider",
  "name": "Aider",
  "executableName": "aider",
  "newSessionArguments": ["--message", "{prompt}"],
  "resumeArguments": ["--restore", "{id}"],
  "sessionsDirectory": "~/.aider/sessions/{project-slug}",
  "scope": "perProject",
  "fileExtensions": ["json", "jsonl"],
  "idFields": ["conversation_id"],
  "titleFields": ["title"]
}`
}

// pluginPanelState is the import sheet's draft, report and last failure.
type pluginPanelState struct {
	jsonText string
	request  string
	aiBusy   bool
	aiNote   string
	// aiRound and aiAuto drive the repair loop: an AI-written plugin that fails
	// its checks is sent back with the failures, a bounded number of times.
	aiRound     int
	aiAuto      bool
	source      string
	address     string
	busy        bool
	err         string
	checks      []PluginCheck
	plugin      customAgent
	installable bool
	installed   string
}

// settingsPluginSection imports a .codebayagent from text, a file or an https
// URL, tests it against this machine, and installs it as a custom agent.
func (a *App) settingsPluginSection(c *ui.Context) {
	p := a.palette
	ui.Field(c, t("插件", "Plugins"), func() {
		root := ui.Column(c).Gap(8)
		state := ui.Local(root, "settings-plugin", func() pluginPanelState { return pluginPanelState{} })
		root.Children(func() {
			ui.Text(c, t("插件是数据不是代码：先校验，再安装为自定义 Agent。",
				"A plugin is data, not code: test it first, then install it as a custom agent.")).
				FontSize(11).TextColor(p.Faint)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.TextInput(c, &state.request).
					Placeholder(t("命令名或这个 Agent 做什么，例如 aider", "A command name or what the agent does, e.g. aider")).
					FontSize(12).Grow(1).MaxWidth(360)
				a.pluginAIButtons(c, state)
			})
			if state.aiNote != "" {
				ui.Text(c, state.aiNote).FontSize(10).TextColor(p.Faint).MaxLines(2)
			}
			if ui.TextArea(c, &state.jsonText).Placeholder(t("粘贴插件 JSON…", "Paste the plugin JSON…")).
				FontSize(12).Height(150).FillWidth().Changed() {
				state.checks, state.installable, state.installed = nil, false, ""
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if ui.Button(c, t("选择文件…", "Choose File…")).FontSize(11).Clicked() {
					a.choosePluginFile(state)
				}
				if state.source != "" {
					ui.Text(c, t("来源：", "Source: ")+state.source).FontSize(10).TextColor(p.Faint).
						MaxLines(1).Ellipsis("…")
				}
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.TextInput(c, &state.address).
					Placeholder("https://example.com/agent.codebayagent").FontSize(12).Width(320)
				if ui.Button(c, t("获取", "Fetch")).FontSize(11).Clicked() && !state.busy {
					a.fetchPluginDraft(state)
				}
				ui.Spacer(c)
				switch {
				case state.busy:
					ui.Text(c, t("正在检查…", "Testing…")).FontSize(11).TextColor(p.Muted)
				case state.installable:
					if ui.PrimaryButton(c, t("安装", "Install")).Clicked() {
						a.installPluginDraft(state)
					}
				default:
					if ui.PrimaryButton(c, t("校验并测试", "Test Plugin")).Clicked() {
						a.validatePluginDraft(state)
					}
				}
			})
			if state.err != "" {
				ui.Text(c, state.err).FontSize(11).TextColor(p.Red).MaxLines(3)
			}
			if state.installed != "" {
				ui.Text(c, fmt.Sprintf(t("已安装 %s", "Installed %s"), state.installed)).
					FontSize(11).TextColor(p.Green)
			}
			for _, check := range state.checks {
				mark, color := "✓", p.Green
				if !check.OK {
					mark, color = "✗", p.Red
				}
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, mark).FontSize(11).TextColor(color).Width(12)
					ui.Text(c, check.Name).FontSize(11).TextColor(p.Ink).Width(100)
					ui.Text(c, check.Detail).FontSize(10).TextColor(p.Muted).Grow(1).MaxLines(2)
				})
			}
			if failures := pluginFailureReport(state.checks); failures != "" {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if ai.NewKeyStore().Load() != "" {
						if ui.Button(c, t("让 AI 修复", "Fix with AI")).FontSize(11).Clicked() {
							a.writePluginWithAI(state, failures)
						}
						return
					}
					if ui.Button(c, t("复制失败原因", "Copy failure")).FontSize(11).Clicked() {
						c.Services().WriteClipboard(state.jsonText + "\n\nThis plugin failed these checks:\n" + failures)
						state.aiNote = t("已复制原始 JSON 与失败原因。",
							"The JSON and the failures are on the clipboard.")
					}
				})
			}
		})
	}).Description(t("通过的插件写入 settings.json 的 customAgents，并触发一次扫描",
		"A plugin that passes is written to settings.json under customAgents and a scan is started."))
}

// choosePluginFile reads a file off the view: the system dialog waits for an
// answer, and reading it is not the UI thread's work.
func (a *App) choosePluginFile(state *pluginPanelState) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      a.win,
			Title:       t("选择插件", "Choose a plugin"),
			ButtonLabel: t("打开", "Open"),
			Multiple:    false,
		})
		if err != nil {
			a.post(func() { state.err = err.Error() })
			return
		}
		if len(paths) == 0 {
			return
		}
		text, readErr := readPluginFile(paths[0])
		a.post(func() {
			if readErr != nil {
				state.err = readErr.Error()
				return
			}
			state.jsonText = text
			state.source = filepath.Base(paths[0])
			state.err = ""
			state.checks, state.installable, state.installed = nil, false, ""
		})
	}()
}

// fetchPluginDraft downloads an https plugin and leaves it in the paste box.
func (a *App) fetchPluginDraft(state *pluginPanelState) {
	address := strings.TrimSpace(state.address)
	if address == "" {
		state.err = t("先填一个 https 地址。", "Enter an https address first.")
		return
	}
	state.busy = true
	state.err = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*agentPluginFetchTimeout)
		defer cancel()
		text, source, err := fetchPluginURL(ctx, address)
		a.post(func() {
			state.busy = false
			if err != nil {
				state.err = err.Error()
				return
			}
			state.jsonText = text
			state.source = source
			state.err = ""
			state.checks, state.installable, state.installed = nil, false, ""
		})
	}()
}

// validatePluginDraft runs the checks off the view and keeps the report.
func (a *App) validatePluginDraft(state *pluginPanelState) {
	text := strings.TrimSpace(state.jsonText)
	if text == "" {
		state.err = t("先粘贴或导入插件 JSON。", "Paste or import the plugin JSON first.")
		return
	}
	projectPath := ""
	if project, ok := a.project(a.activeProject); ok {
		projectPath = project.Path
	}
	if state.source == "" {
		state.source = t("粘贴的 JSON", "Pasted JSON")
	}
	state.busy = true
	state.err = ""
	state.checks = nil
	state.installable = false
	state.installed = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		report := ValidatePlugin(ctx, text, projectPath)
		a.post(func() {
			state.busy = false
			state.checks = report.Checks
			state.plugin = report.Plugin
			state.installable = report.Installable
			a.repairPluginDraft(state)
		})
	}()
}

// installPluginDraft saves what passed the checks and rescans the project.
func (a *App) installPluginDraft(state *pluginPanelState) {
	if err := a.installAgentPlugin(state.plugin); err != nil {
		state.err = t("保存失败：", "Could not save: ") + err.Error()
		return
	}
	state.installed = state.plugin.Name
	state.installable = false
	state.err = ""
}

// pluginAIButtons writes a plugin with the configured model, or offers the
// prompt when no model is set: the Swift panel's two paths.
func (a *App) pluginAIButtons(c *ui.Context, state *pluginPanelState) {
	if state.aiBusy {
		ui.Text(c, t("正在写…", "Writing…")).FontSize(11).TextColor(a.palette.Muted)
		return
	}
	if ai.NewKeyStore().Load() != "" {
		if ui.Button(c, t("用内置 AI 写", "Write with AI")).FontSize(11).Clicked() {
			a.writePluginWithAI(state, "")
		}
		return
	}
	if ui.Button(c, t("复制提示词", "Copy prompt")).FontSize(11).Clicked() {
		c.Services().WriteClipboard(ai.PluginAuthorInstructions + "\n\n" +
			ai.PluginAuthorMessage(strings.TrimSpace(state.request), "zh-Hans", ai.Context{}))
		state.aiNote = t("提示词已复制，粘到任意外部 AI 即可。",
			"The prompt is on the clipboard; paste it into any AI.")
	}
}

// writePluginWithAI asks the model for a plugin file and tests what comes back.
// extra carries the previous failure so a second pass can repair it.
func (a *App) writePluginWithAI(state *pluginPanelState, extra string) {
	request := strings.TrimSpace(state.request)
	if request == "" {
		state.aiNote = t("先写上命令名或需求。", "Name the command or say what it should do.")
		return
	}
	if extra != "" {
		request += "\n\nThe previous attempt failed these checks:\n" + extra
	}
	projectPath := ""
	if project, ok := a.project(a.activeProject); ok {
		projectPath = project.Path
	}
	state.aiBusy, state.aiNote = true, ""
	if extra == "" {
		state.aiRound, state.aiAuto = 0, true
	}
	evidence := pluginEvidenceFor(state.request)
	go func() {
		result, err := a.aiComplete(map[string]any{
			"mode":      "plugin",
			"request":   request,
			"language":  "zh-Hans",
			"directory": projectPath,
			"settings":  a.aiSettings(),
			"evidence":  evidence,
		}, 90*time.Second)
		a.post(func() {
			state.aiBusy = false
			if err != nil {
				state.aiNote = t("AI 没有返回可用的插件：", "The AI returned no usable plugin: ") + err.Error()
				return
			}
			state.jsonText = stripCodeFence(result.Text)
			state.checks, state.installable, state.installed = nil, false, ""
			state.source = t("内置 AI 写的", "Written by the built-in AI")
			a.validatePluginDraft(state)
		})
	}()
}

// pluginFailureReport lists the checks that did not pass, for a repair pass.
func pluginFailureReport(checks []PluginCheck) string {
	var lines []string
	for _, check := range checks {
		if !check.OK {
			lines = append(lines, "- "+check.Name+": "+check.Detail)
		}
	}
	return strings.Join(lines, "\n")
}

// stripCodeFence removes a fenced wrapper a model likes to add around the JSON.
func stripCodeFence(text string) string {
	const fence = "\x60\x60\x60"
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, fence) {
		return trimmed
	}
	if index := strings.Index(trimmed, "\n"); index >= 0 {
		trimmed = trimmed[index+1:]
	}
	if index := strings.LastIndex(trimmed, fence); index >= 0 {
		trimmed = trimmed[:index]
	}
	return strings.TrimSpace(trimmed)
}

// pluginMaxRepairRounds bounds the repair loop: a model that cannot get it right
// in this many tries will not get it right in the next hundred.
const pluginMaxRepairRounds = 8

// repairPluginDraft sends a failed AI-written plugin back with what went wrong,
// which is the half of the Swift flow the manual button only did on request.
func (a *App) repairPluginDraft(state *pluginPanelState) {
	if !state.aiAuto || state.installable {
		return
	}
	failures := pluginFailureReport(state.checks)
	if failures == "" {
		return
	}
	if state.aiRound >= pluginMaxRepairRounds {
		state.aiNote = t("AI 连续 ", "The AI tried ") + fmt.Sprintf("%d", pluginMaxRepairRounds) +
			t(" 轮都没通过校验，停下来等你看看。", " times without passing the checks; stopping here.")
		state.aiAuto = false
		return
	}
	state.aiRound++
	state.aiNote = fmt.Sprintf(t("第 %d 轮重写中…", "Repairing, round %d…"), state.aiRound)
	a.writePluginWithAI(state, failures)
}

// pluginEvidenceFor collects what this machine can tell about the command: the
// executable, its own --help, and the session stores that already exist.
func pluginEvidenceFor(command string) ai.PluginEvidence {
	evidence := ai.PluginEvidence{Command: strings.TrimSpace(command)}
	name := evidence.Command
	if name == "" {
		return evidence
	}
	if path, err := (launch.Machine{}).Resolver().Resolve(name); err == nil {
		evidence.Path = path
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if help, helpErr := launch.Help(ctx, path); helpErr == nil {
			evidence.Help = help
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return evidence
	}
	// Only what exists is reported: a made-up path is worse than none.
	for _, candidate := range []string{
		filepath.Join(home, "."+name),
		filepath.Join(home, "Library", "Application Support", name),
		filepath.Join(home, ".config", name),
		filepath.Join(home, ".local", "share", name),
	} {
		if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
			evidence.SessionCandidates = append(evidence.SessionCandidates, shorten(candidate))
		}
	}
	return evidence
}
