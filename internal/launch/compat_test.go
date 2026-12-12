package launch

import (
	"testing"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

// The launch package names agents by the same raw values settings and the
// session index store; a divergence would send a resume command to the wrong
// CLI without any compile-time warning.
func TestBuiltinKindsMatchSessionContract(t *testing.T) {
	pairs := []struct {
		launch  Kind
		session agentsession.AgentKind
	}{
		{Claude, agentsession.ClaudeCode},
		{Codex, agentsession.Codex},
		{OpenCode, agentsession.OpenCode},
		{DeepSeek, agentsession.DeepSeek},
		{Antigravity, agentsession.Antigravity},
		{OMP, agentsession.OMP},
		{Pi, agentsession.Pi},
	}
	for _, pair := range pairs {
		if string(pair.launch) != pair.session.Raw() {
			t.Errorf("launch kind %q != agentsession kind %q", pair.launch, pair.session.Raw())
		}
	}
}
