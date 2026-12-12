package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/launch"
)

// TestAgentDetailPageShowsTheOverrides proves the row's chevron lands on a page
// that carries the fields the settings actually store: enabled, executable,
// extra arguments and the session directory.
func TestAgentDetailPageShowsTheOverrides(t *testing.T) {
	settingsTestHome(t)
	state := New()
	state.OpenSettingsPageForRender(settingsPageIndex("agents"))
	state.OpenAgentDetailForRender("claudeCode")
	tt := ui.NewTester(state.SettingsViewForRender(), 720, 640)
	tt.Frame()

	texts := tt.Texts()
	for _, want := range []string{"Claude Code", "启用", "可执行文件", "额外参数", "会话目录"} {
		found := false
		for _, text := range texts {
			if text == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("the agent page lacks %q; texts = %v", want, texts)
		}
	}

	state.CloseAgentDetailForRender()
	if state.agentDetail != "" {
		t.Fatalf("agentDetail = %q, want the list", state.agentDetail)
	}
}

// Every agent runs in ACP mode now, so neither DSH nor other agents show the
// legacy embedded-view or ACP-mode toggle rows.
func TestAgentDetailPageOmitsLegacyModeSwitches(t *testing.T) {
	settingsTestHome(t)
	state := New()
	state.OpenSettingsPageForRender(settingsPageIndex("agents"))

	hasText := func(view func(*ui.Context), needle string) bool {
		tt := ui.NewTester(view, 720, 640)
		tt.Frame()
		for _, text := range tt.Texts() {
			if text == needle {
				return true
			}
		}
		return false
	}

	if hasText(state.SettingsViewForRender(), "ACP 对话视图") {
		t.Error("Agents page still shows the removed ACP mode switch")
	}
	state.OpenAgentDetailForRender(string(launch.DeepSeek))
	if hasText(state.SettingsViewForRender(), "会话嵌入视图") {
		t.Error("the DSH agent's page still shows the removed embedded-view row")
	}
	state.OpenAgentDetailForRender("claudeCode")
	if hasText(state.SettingsViewForRender(), "会话嵌入视图") {
		t.Error("another agent's page shows the removed embedded-view row")
	}
}
