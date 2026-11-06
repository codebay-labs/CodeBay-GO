package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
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
