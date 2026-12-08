package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
)

// fixtureImages gives the sample user turn two pictures, one PNG and one JPEG,
// so a headless frame shows the image row's alignment and both decoders.
func fixtureImages() []acp.Image {
	pic := image.NewRGBA(image.Rect(0, 0, 400, 300))
	for i := 0; i < len(pic.Pix); i++ {
		pic.Pix[i] = byte(i * 7)
	}
	var pngBuf, jpgBuf bytes.Buffer
	_ = png.Encode(&pngBuf, pic)
	_ = jpeg.Encode(&jpgBuf, pic, nil)
	return []acp.Image{
		{MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(pngBuf.Bytes())},
		{MimeType: "image/jpeg", Data: base64.StdEncoding.EncodeToString(jpgBuf.Bytes())},
	}
}

// ShowMentionForRender seeds (on) or clears (off) the empty page's cover draft
// so a headless frame shows the file menu floating over the composer.
func (a *App) ShowMentionForRender(on bool) {
	tab := a.coverTab()
	if tab == nil {
		a.ensureBlankTab()
		tab = a.runs.Get(a.activeTab)
	}
	if tab == nil {
		return
	}
	if on {
		a.runs.AttachCover(tab, "openCode", "OpenCode")
		tab.agentDraft = "@"
	} else {
		tab.agentDraft = ""
	}
}

// OpenAgentForRender opens a sample ACP conversation so a headless frame shows
// the toolbar, the timeline cards, the approval and the change summary without
// running an agent. It is the render command's hook, like OpenShellForRender.
func (a *App) OpenAgentForRender(projectPath string) {
	project, ok := a.project(a.activeProject)
	if !ok {
		return
	}
	tab := a.runs.OpenAgent(project.ID, projectPath, "deepSeek", "DeepSeek", "修复登录重试")
	tab.agentStatus = acpservice.StatusNeedsInput
	tab.agentSession = "session-59bff9ce-demo"
	tab.agentImagePrompt = true
	tab.agentConfig = []acp.ConfigOption{
		{ID: "model", Name: t("模型", "Model"), Category: "model", Type: "select", CurrentValue: "deepseek-chat",
			Options: []acp.ConfigValue{
				{Value: "deepseek-chat", Name: "DeepSeek Chat"},
				{Value: "deepseek-reasoner", Name: "DeepSeek Reasoner"},
			}},
		{ID: "effort", Name: t("思考强度", "Effort"), Category: "thought_level", Type: "select", CurrentValue: "high",
			Options: []acp.ConfigValue{
				{Value: "low", Name: t("低", "Low")},
				{Value: "medium", Name: t("中", "Medium")},
				{Value: "high", Name: t("高", "High")},
			}},
	}
	tab.agentUsage = &acp.Usage{Used: 18432, Size: 131072, Cost: &acp.Cost{Amount: 0.0421, Currency: "USD"}}
	tab.agentCommands = []acp.Command{
		{Name: "compact", Description: t("压缩上下文", "Compact the context")},
		{Name: "review", Description: t("审查改动", "Review the changes")},
	}
	tab.agentEntries = []acp.Entry{
		// A finished first turn, so the frame shows the turn footer: its rule,
		// copy button, duration and consumption.
		{Kind: acp.EntryUser, Text: "先看看登录模块的结构。", StartedMs: 100},
		{Kind: acp.EntryAgent, Text: "登录模块在 internal/login，重试逻辑在 client.go 的 Login 里。",
			StartedMs: 200, EndedMs: 900, Tokens: 2300, Cost: &acp.Cost{Amount: 0.0031, Currency: "USD"}},
		{Kind: acp.EntryUser, Text: "登录失败时看一下重试逻辑，顺手把测试补上。", Attachments: []string{"login.go"}},
		{Kind: acp.EntryThought, Text: "用户想要修复登录重试。我先读 login.go 的重试路径，确认退避策略，再补一个失败两次后成功的测试。",
			StartedMs: 1000, EndedMs: 4200},
		{Kind: acp.EntryTool, Tool: &acp.Tool{
			ID: "t1", Title: "Read internal/login/login.go", Kind: "read", Status: "completed",
			Locations: []string{"/tmp/internal/login/login.go"},
			Output:    "func (c *Client) Login(...) { ... }", StartedMs: 1000, EndedMs: 1300,
		}},
		{Kind: acp.EntryTool, Tool: &acp.Tool{
			ID: "t2", Title: "Edit internal/login/login.go", Kind: "edit", Status: "completed",
			Diffs:     []acp.ToolDiff{{Path: "/tmp/internal/login/login.go", Added: 12, Removed: 3}},
			Locations: []string{"/tmp/internal/login/login.go"}, StartedMs: 2000, EndedMs: 2600,
		}},
		{Kind: acp.EntryTool, Tool: &acp.Tool{
			ID: "t3", Title: "Run go test ./internal/login", Kind: "execute", Status: "running",
			Command: "go test ./internal/login", Output: "=== RUN   TestLoginRetries\n--- PASS", StartedMs: 3000,
		}},
		{Kind: acp.EntryAgent, Text: "重试逻辑已修复：退避改为指数退避，并补了**失败两次后成功**的测试，全部通过。改动见下方文件。"},
		{Kind: acp.EntryPlan, Plan: []acp.PlanItem{
			{Content: "读登录重试逻辑", Status: "completed"},
			{Content: "补失败两次后成功的测试", Status: "in_progress"},
			{Content: "跑全量测试", Status: "pending"},
		}},
		{Kind: acp.EntryUser, Text: "两张截图都看一下。", Images: fixtureImages()},
	}
	// Keep one process block and one tool drawer open so the frame checks the
	// single-line steps and the light drawer, not just the collapsed master.
	*tab.processOpen(3) = true
	tab.agentProcessCollapsed[3] = true
	*tab.toolOpen(6) = true
	tab.agentChanges = []acpservice.FileStat{
		{Path: "internal/login/login.go", Kind: "modified", Area: "unstaged", Added: 12, Removed: 3},
		{Path: "internal/login/login_test.go", Kind: "added", Area: "untracked", Added: 48, Removed: 0},
	}
	tab.agentChangesAdded = 60
	tab.agentChangesRemoved = 3
	tab.agentJobs = []acpservice.Activity{
		{ID: "job-1", Label: t("跑全量测试", "Run the full test suite"), Status: "running"},
		{ID: "job-2", Label: t("构建 Windows 包", "Build the Windows package"), Status: "completed"},
	}
	tab.agentAgents = []acpservice.Activity{
		{ID: "reviewer", Label: t("审查登录改动", "Review the login changes"), Status: "running"},
	}
	tab.agentRequest = &agentPendingRequest{
		ID: 1,
		Request: acp.PermissionRequest{
			ToolCall: acp.ToolCall{Title: "Run go test ./...", Kind: "execute",
				RawInput: json.RawMessage(`{"command":"go test ./..."}`)},
			Options: []acp.PermissionOption{
				{OptionID: "allow", Name: t("允许一次", "Allow once"), Kind: "allow_once"},
				{OptionID: "always", Name: t("总是允许", "Always allow"), Kind: "allow_always"},
			},
		},
	}
	a.setActiveRun(tab.ID)
	a.activeProject = project.ID
}

// OpenModelPickerForRender shows the model popover over a provider-sized list:
// the frame its capped height, search field and provider groups are checked
// against.
func (a *App) OpenModelPickerForRender(open bool) {
	tab := a.runs.Get(a.activeTab)
	if tab == nil || !tab.IsAgent() {
		return
	}
	if open {
		opt := acp.ConfigOption{ID: "model", Name: t("模型", "Model"), Category: "model",
			Type: "select", CurrentValue: "opencode-go/GLM-5.4"}
		for _, v := range []string{
			"opencode/Big Pickle", "opencode/DeepSeek V4.1 Flash Free", "opencode/Flint 40B Free",
			"opencode/Hy4 flash Free", "opencode/Iceman Free", "opencode/MiMo-V2.6-Flash Free",
			"opencode/Nemotron 3.5 Lightning Free", "opencode/Seaglass Alpha Free",
			"opencode-go/Beam Contributor", "opencode-go/Claude Haiku 5.5", "opencode-go/DeepSeek V4 Pro",
			"opencode-go/GLM-5.3", "opencode-go/GLM-5.4", "opencode-go/GPT-5.6 Luna",
			"opencode-go/Grok 4.7", "opencode-go/Hy3", "opencode-go/Hy4",
		} {
			opt.Options = append(opt.Options, acp.ConfigValue{Value: v})
		}
		tab.agentConfig = []acp.ConfigOption{opt}
	}
	tab.modelPickerOpen = open
}
