package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// sampleAgentPermissionRequest is the approval the sample conversation shows so
// every frame that needs "needs_input" draws the same bar.
func sampleAgentPermissionRequest() *agentPendingRequest {
	return &agentPendingRequest{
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
}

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
	tab.agentBranch = "feat/login-retry"
	tab.agentBranchLoaded = true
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
	samplePatch := "@@ -42,6 +42,9 @@\n func (c *Client) Login(ctx context.Context) error {\n-\treturn c.doLogin(ctx)\n+\tfor attempt := 0; attempt < 3; attempt++ {\n+\t\tif err := c.doLogin(ctx); err == nil {\n+\t\t\treturn nil\n+\t\t}\n+\t\ttime.Sleep(time.Duration(1<<attempt) * 200 * time.Millisecond)\n+\t}\n+\treturn ErrLoginFailed\n }"
	tab.agentEntries = []acp.Entry{
		// A finished first turn, so the frame shows the turn footer: its rule,
		// copy/quote/retry/diff/revert actions, duration and consumption.
		{Kind: acp.EntryUser, Text: "先看看登录模块的结构。", StartedMs: 100, Checkpoint: "abc1234"},
		{Kind: acp.EntryAgent, Text: "登录模块在 `internal/login/login.go`，重试逻辑在 `internal/login/client.go:42` 的 `Login` 里。",
			StartedMs: 200, EndedMs: 900, Tokens: 2300, Cost: &acp.Cost{Amount: 0.0031, Currency: "USD"}},
		{Kind: acp.EntryUser, Text: "登录失败时看一下重试逻辑，顺手把测试补上。", Attachments: []string{"login.go"}, StartedMs: 1000, Checkpoint: "def5678"},
		{Kind: acp.EntryThought, Text: "用户想要修复登录重试。我先读 login.go 的重试路径，确认退避策略，再补一个失败两次后成功的测试。",
			StartedMs: 1000, EndedMs: 4200},
		{Kind: acp.EntryTool, Tool: &acp.Tool{
			ID: "t1", Title: "Read internal/login/login.go", Kind: "read", Status: "completed",
			Locations: []string{"/tmp/internal/login/login.go"},
			Output:    "func (c *Client) Login(...) { ... }", StartedMs: 1000, EndedMs: 1300,
		}},
		{Kind: acp.EntryTool, Tool: &acp.Tool{
			ID: "t2", Title: "Edit internal/login/login.go", Kind: "edit", Status: "completed",
			Diffs:     []acp.ToolDiff{{Path: "/tmp/internal/login/login.go", Added: 7, Removed: 1, Patch: samplePatch}},
			Locations: []string{"/tmp/internal/login/login.go"}, StartedMs: 2000, EndedMs: 2600,
		}},
		{Kind: acp.EntryTool, Tool: &acp.Tool{
			ID: "t3", Title: "Run go test ./internal/login", Kind: "execute", Status: "completed",
			Command: "go test ./internal/login", Output: "=== RUN   TestLoginRetries\n--- PASS: TestLoginRetries (0.01s)\nPASS", StartedMs: 3000, EndedMs: 3420,
		}},
		{Kind: acp.EntryAgent, Text: "重试逻辑已修复：退避改为指数退避，并在 `internal/login/login_test.go:18` 补了**失败两次后成功**的测试，全部通过。\n\n```go\nbackoff := time.Duration(1<<attempt) * 200 * time.Millisecond\n```",
			StartedMs: 3500, EndedMs: 4900, Tokens: 4100, Cost: &acp.Cost{Amount: 0.0082, Currency: "USD"}},
		{Kind: acp.EntryPlan, Plan: []acp.PlanItem{
			{Content: "读登录重试逻辑", Status: "completed"},
			{Content: "补失败两次后成功的测试", Status: "in_progress"},
			{Content: "跑全量测试", Status: "pending"},
		}},
	}
	// Keep the process block and the Edit tool drawer open so the frame checks
	// the vertical guide line and inline colour diff.
	*tab.processOpen(3) = true
	tab.agentProcessCollapsed[3] = true
	*tab.toolOpen(5) = true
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
	tab.agentRequestPending = 2
	tab.agentRequest = sampleAgentPermissionRequest()
	a.setActiveRun(tab.ID)
	a.activeProject = project.ID
}

// ConfigureAgentStateForRender puts the sample ACP conversation into one
// lifecycle status so a headless frame shows what that status alone changes:
// the live row, the approval bar, the failure banner or the dormant resume
// banner. It is the render command's hook, like ConfigureAgentQueueForRender.
func (a *App) ConfigureAgentStateForRender(status string) {
	var tab *Tab
	if active := a.runs.Get(a.activeTab); active != nil && active.IsAgent() {
		tab = active
	}
	if tab == nil {
		for _, candidate := range a.runs.List() {
			if candidate.IsAgent() && !candidate.cover {
				tab = candidate
				break
			}
		}
	}
	if tab == nil {
		return
	}
	a.SetModeForRender(0) // workspace.Agent
	a.setActiveRun(tab.ID)
	a.activeProject = tab.ProjectID
	tab.agentStatus = status
	tab.agentError = ""
	tab.agentExitCode = 0
	tab.agentRequest = nil
	tab.agentRequestPending = 0
	tab.agentElicit = nil
	tab.agentElicitPending = 0
	tab.agentQueue = nil
	tab.agentDraft = ""
	tab.agentTrayOpen = ""
	tab.agentTurnMs = 0
	switch status {
	case acpservice.StatusStarting:
		tab.agentTurnMs = time.Now().UnixMilli()
	case acpservice.StatusRunning:
		tab.agentTurnMs = time.Now().Add(-12 * time.Second).UnixMilli()
		// A tool still running gives the live row its "calling a tool" phase
		// instead of the generic fallback.
		if len(tab.agentEntries) == 0 || tab.agentEntries[len(tab.agentEntries)-1].Tool == nil ||
			tab.agentEntries[len(tab.agentEntries)-1].Tool.ID != "t-live" {
			tab.agentEntries = append(tab.agentEntries, acp.Entry{Kind: acp.EntryTool, Tool: &acp.Tool{
				ID: "t-live", Title: "Run go test ./...", Kind: "execute", Status: "in_progress",
				Command: "go test ./...", StartedMs: time.Now().UnixMilli(),
			}})
		}
	case acpservice.StatusNeedsInput:
		tab.agentRequestPending = 2
		tab.agentRequest = sampleAgentPermissionRequest()
	case acpservice.StatusFailed:
		tab.agentExitCode = 1
		tab.agentError = "authentication required: run `agy login` to sign in"
	}
}

// ConfigureAgentQueueForRender switches the sample ACP tab into a running
// state with queued follow-ups, a steer draft, and the expanded Plan tray.
func (a *App) ConfigureAgentQueueForRender() {
	tab := a.runs.Get(a.activeTab)
	if tab == nil || !tab.IsAgent() {
		return
	}
	tab.agentStatus = acpservice.StatusRunning
	tab.agentRequest = nil
	tab.agentRequestPending = 0
	tab.agentDraft = "把超时改成可配置参数"
	tab.agentQueue = []acpservice.QueuedPrompt{
		{ID: 1, Text: "顺便检查下 token 刷新是不是也有重试"},
		{ID: 2, Text: "跑一遍全量测试然后总结改动"},
	}
	tab.agentTrayOpen = "plan"
	tab.agentUsage = &acp.Usage{Used: 108000, Size: 131072, Cost: &acp.Cost{Amount: 0.142, Currency: "USD"}}
}

// ConfigureAgentSplitForRender opens the Orca-style side-by-side split diff
// with a sample line annotation beside the active ACP conversation.
func (a *App) ConfigureAgentSplitForRender() {
	tab := a.runs.Get(a.activeTab)
	if tab == nil || !tab.IsAgent() {
		return
	}
	tab.agentStatus = acpservice.StatusReady
	tab.agentRequest = nil
	tab.agentRequestPending = 0
	tab.agentQueue = nil
	tab.agentDraft = ""
	tab.agentTrayOpen = ""
	tab.agentSplitDiffPath = "internal/login/login.go"
	tab.agentSplitDiffArea = "unstaged"
	tab.agentSplitDiffWidth = 440
	tab.agentSplitDiffBusy = false
	tab.agentSplitDiffErr = ""
	a.dockCollapsed = false
	oldStart, newStart := 40, 40
	tab.agentSplitDiff = &protocol.GitDiffPatch{
		Path:         "internal/login/login.go",
		OriginalPath: "internal/login/login.go",
		Hunks: []protocol.GitDiffHunk{{
			OldStart: &oldStart,
			NewStart: &newStart,
			Section:  "func (c *Client) Login(ctx context.Context) error",
			Lines: []protocol.GitDiffLine{
				{Kind: protocol.GitDiffContext, Text: " func (c *Client) Login(ctx context.Context) error {"},
				{Kind: protocol.GitDiffRemoved, Text: "-\treturn c.doLogin(ctx)"},
				{Kind: protocol.GitDiffAdded, Text: "+\tfor attempt := 0; attempt < 3; attempt++ {"},
				{Kind: protocol.GitDiffAdded, Text: "+\t\tif err := c.doLogin(ctx); err == nil {"},
				{Kind: protocol.GitDiffAdded, Text: "+\t\t\treturn nil"},
				{Kind: protocol.GitDiffAdded, Text: "+\t\t}"},
				{Kind: protocol.GitDiffAdded, Text: "+\t\ttime.Sleep(time.Duration(1<<attempt) * 200 * time.Millisecond)"},
				{Kind: protocol.GitDiffAdded, Text: "+\t}"},
				{Kind: protocol.GitDiffAdded, Text: "+\treturn ErrLoginFailed"},
				{Kind: protocol.GitDiffContext, Text: " }"},
			},
		}},
	}
	tab.agentSplitDiffState = nil
	diffNotesMu.Lock()
	diffNotesLoaded = true
	diffNotesByPath["internal/login/login.go"] = []diffNote{{
		Path: "internal/login/login.go",
		Side: 1,
		Line: 5,
		Text: "这里建议用 select 监听 ctx.Done()，不要直接 time.Sleep 阻塞取消",
	}}
	diffNotesMu.Unlock()
}

// OpenCascaderForRender opens the session cascader over a provider-sized
// list: the frame its two columns and scroll are checked against.
func (a *App) OpenCascaderForRender(open bool) {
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
	a.cascaderOpen = open
}

// EditorComposerForRender supplies picker data without starting a provider.
func (a *App) EditorComposerForRender() func() {
	tab := a.editorSession()
	if tab == nil {
		return func() {}
	}
	old := a.activeTab
	a.restoreDockWidth()
	oldWidth := a.dockWidth
	a.dockWidth = 375
	sample := a.runs.AddBlank(tab.ProjectID, tab.WorkspacePath, tab.Title)
	a.runs.AttachCover(sample, "codex", "Codex")
	sample.agentStatus = acpservice.StatusReady
	for _, pair := range [][2]string{{"model", "6.3 Astra"}, {"thought_level", "Low"}, {"mode", "Auto review"}} {
		sample.agentConfig = append(sample.agentConfig, acp.ConfigOption{ID: pair[0], Category: pair[0], Type: "select", CurrentValue: pair[1], Options: []acp.ConfigValue{{Value: pair[1], Name: pair[1]}}})
	}
	a.setActiveRun(sample.ID)
	return func() { a.dockWidth = oldWidth; a.cascaderOpen = false; a.setActiveRun(old); a.runs.Close(sample.ID) }
}
