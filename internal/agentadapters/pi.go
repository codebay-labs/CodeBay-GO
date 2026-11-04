package agentadapters

import (
	"context"
	"path/filepath"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

// Pi indexes <agent dir>/sessions/<cwd-slug>/<timestamp>_<uuid>.jsonl; the slug
// itself comes from internal/launch, so a scan and a launch agree.
type Pi struct{}

// NewPi returns the pi adapter.
func NewPi() *Pi { return &Pi{} }

// Kind is the agent this adapter indexes.
func (*Pi) Kind() agentsession.AgentKind { return agentsession.Pi }

// Scan lists the project's transcripts by their header cwd, never by slug.
func (p *Pi) Scan(ctx context.Context, project Project, settings Settings) ([]agentsession.AgentSession, error) {
	return scanPerCWDStore(ctx, settings.root(piDefaultRoot(settings)), project, settings, agentsession.Pi, piSessionHeader)
}

// WatchPaths is the sessions root, whose slugs change as projects come and go.
func (p *Pi) WatchPaths(settings Settings) []string {
	return watchList(settings.root(piDefaultRoot(settings)))
}

// piDefaultRoot checks CodeBay's own override first, then pi's variables.
func piDefaultRoot(settings Settings) string {
	if dir := settings.Env["PI_SESSION_DIR"]; dir != "" {
		return dir
	}
	if dir := settings.Env["PI_CODING_AGENT_SESSION_DIR"]; dir != "" {
		return dir
	}
	if agentDir := settings.Env["PI_CODING_AGENT_DIR"]; agentDir != "" {
		return filepath.Join(agentDir, "sessions")
	}
	return "~/.pi/agent/sessions"
}
