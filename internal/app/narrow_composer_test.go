package app

import (
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestNarrowEditorComposer(tst *testing.T) {
	a := homeTestApp(tst)
	a.activeMode = workspace.Code
	a.draftAgent = "codex"
	tab := a.runs.OpenAgent(a.activeProject, "/tmp", "codex", "Codex", "Test")
	a.setActiveRun(tab.ID)
	for _, cat := range []string{"model", "thought_level", "mode"} {
		tab.agentConfig = append(tab.agentConfig, acp.ConfigOption{ID: cat, Category: cat, CurrentValue: "v", Options: []acp.ConfigValue{{Name: "Very long " + cat + " option for layout", Value: "v"}}})
	}
	for _, width := range []int{188, 220, 280, 354, 422, 526, 540} {
		for state := 0; state < 3; state++ {
			tab.cover = state == 0
			tab.agentStatus = acpservice.StatusReady
			tab.agentDraft = "draft"
			if state == 2 {
				tab.agentStatus = acpservice.StatusRunning
			}
			tt := ui.NewTester(func() {
				ui.Column().Style(s.Width(float32(width))).Children(func() { a.agentComposerView(tab) })
			}, float32(width), 480)
			tt.Frame()
			tt.Frame()
			labels := []string{t("权限", "Permissions"), t("添加文件或图片", "Add files or images")}
			agent, rewrite := tab.AgentName, t("让 AI 改写提示词", "Rewrite prompt with AI")
			if tab.cover {
				agent, rewrite = a.draftAgentName(), t("让 AI 把这段话改写成给 Agent 的提示", "Have AI rewrite this into an agent prompt")
			}
			labels = append(labels, agent)
			if width >= 448 && (state != 2 || width >= 516) {
				labels = append(labels, rewrite)
			} else if tt.HasText(rewrite) {
				tst.Fatalf("narrow toolbar did not collapse rewrite at %d", width)
			}
			if state == 2 {
				labels = append(labels, t("加入队列", "Queue"), t("停止", "Stop"))
			} else {
				labels = append(labels, t("发送", "Send"))
			}
			footerCount := len(labels)
			if state == 0 {
				labels = append(labels, t("新建工作树", "New worktree"), t("主工作区", "Main workspace"))
			}
			var boxes []ui.Rect
			for index, label := range labels {
				b, ok := tt.Find(label)
				if !ok || b.X < 0 || b.X+b.W > float32(width)+1 {
					tst.Errorf("%d state %d: %s bounds %v, found %v", width, state, label, b, ok)
				}
				if index > 0 && index < footerCount {
					d := (b.Y + b.H/2) - (boxes[0].Y + boxes[0].H/2)
					if d > 2 || d < -2 || b.W < 20 {
						tst.Errorf("%d state %d: %s off toolbar or too small: %v", width, state, label, b)
					}
				}
				for j, prev := range boxes {
					if b.X < prev.X+prev.W && prev.X < b.X+b.W && b.Y < prev.Y+prev.H && prev.Y < b.Y+b.H {
						tst.Errorf("%d state %d: %s %v overlaps %s %v", width, state, label, b, labels[j], prev)
					}
				}
				boxes = append(boxes, b)
			}
		}
	}
}
