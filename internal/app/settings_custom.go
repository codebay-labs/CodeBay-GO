package app

import (
	"encoding/json"
	"strings"

	"github.com/egoist/mygo/ui"
)

// settingsCustomAgentSection lists user-defined agents and installs one from a
// pasted definition: a plugin is data, not code, so JSON is the whole format.
func (a *App) settingsCustomAgentSection(c *ui.Context) {
	p := a.palette
	definitions := a.customAgents()
	ui.Field(c, "自定义 Agent", func() {
		ui.Column(c).Gap(4).Children(func() {
			if len(definitions) == 0 {
				ui.Text(c, "还没有自定义 Agent。").FontSize(11).TextColor(p.Faint)
			}
			for _, definition := range definitions {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, definition.Name).FontSize(12).TextColor(p.Ink)
					ui.Text(c, customAgentKind(definition.ID)).FontSize(10).TextColor(p.Faint).Grow(1)
					if definition.ExecutableName != "" {
						ui.Text(c, definition.ExecutableName).FontSize(10).TextColor(p.Muted)
					}
					if ui.Button(c, "移除").FontSize(10).Clicked() {
						a.removeCustomAgent(definition.ID)
					}
				})
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if ui.Button(c, "＋ 从 JSON 添加").FontSize(11).Clicked() {
					a.customOpen = true
					a.customErr = ""
					a.customDraft = defaultCustomAgentTemplate()
				}
				if a.customInfo != "" {
					ui.Text(c, a.customInfo).FontSize(10).TextColor(p.Green)
				}
			})
		})
	}).Description("定义保存在 settings.json 的 customAgents；添加后会自动重新扫描当前项目")

	ui.Modal(c, &a.customOpen, func() {
		ui.Column(c).Width(520).Gap(10).Children(func() {
			ui.Text(c, "添加自定义 Agent").FontSize(15).Bold().TextColor(p.Ink)
			ui.TextArea(c, &a.customDraft).FontSize(12).Height(220).FillWidth()
			if a.customErr != "" {
				ui.Text(c, a.customErr).FontSize(11).TextColor(p.Red).MaxLines(3)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, "取消").Clicked() {
					a.customOpen = false
				}
				if ui.PrimaryButton(c, "校验并添加").Clicked() {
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
		a.customErr = "JSON 解析失败：" + err.Error()
		return
	}
	definition.ID = strings.TrimSpace(definition.ID)
	definition.Name = strings.TrimSpace(definition.Name)
	switch {
	case definition.ID == "":
		a.customErr = "缺少 id"
		return
	case definition.Name == "":
		a.customErr = "缺少 name"
		return
	case strings.ContainsAny(definition.ID, " :/"):
		a.customErr = "id 不能包含空格、冒号或斜杠"
		return
	case definition.ExecutableName == "" && definition.SessionsDirectory == "":
		a.customErr = "至少要有 executableName（用于启动）或 sessionsDirectory（用于扫描）"
		return
	}
	if err := a.saveCustomAgent(definition); err != nil {
		a.customErr = "保存失败：" + err.Error()
		return
	}
	a.customErr = ""
	a.customOpen = false
	a.customInfo = "已添加 " + definition.Name
	if project, ok := a.project(a.activeProject); ok {
		a.scanProject(project)
	}
}

// removeCustomAgent drops a definition; the sessions on disk stay where they are.
func (a *App) removeCustomAgent(id string) {
	keep := make([]any, 0)
	for _, definition := range a.customAgents() {
		if definition.ID == id {
			continue
		}
		raw, err := json.Marshal(definition)
		if err != nil {
			continue
		}
		var object map[string]any
		if err := json.Unmarshal(raw, &object); err == nil {
			keep = append(keep, object)
		}
	}
	if _, err := a.settingsStore.Patch(map[string]any{"customAgents": keep}); err != nil {
		a.customInfo = "移除失败：" + err.Error()
		return
	}
	if doc, err := a.settingsStore.Load(); err == nil {
		a.settingsValues = doc.Values
	}
	a.customInfo = "已移除 " + id
}

// defaultCustomAgentTemplate is what the dialog opens with: the fields that
// matter, in the order a definition reads.
func defaultCustomAgentTemplate() string {
	return "{\n" +
		"  \"id\": \"aider\",\n" +
		"  \"name\": \"Aider\",\n" +
		"  \"executableName\": \"aider\",\n" +
		"  \"newSessionArguments\": [\"--message\", \"{prompt}\"],\n" +
		"  \"resumeArguments\": [\"--restore\", \"{id}\"],\n" +
		"  \"sessionsDirectory\": \"~/.aider/sessions/{project-slug}\",\n" +
		"  \"scope\": \"perProject\",\n" +
		"  \"fileExtensions\": [\"json\", \"jsonl\"],\n" +
		"  \"idFields\": [\"conversation_id\"],\n" +
		"  \"titleFields\": [\"title\"]\n" +
		"}"
}
