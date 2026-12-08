package app

import (
	"context"
	"path/filepath"
	"time"

	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// resolveRemoteLaunch asks the server's daemon to turn a launch request into a
// command line. Resolving locally would check the wrong PATH and directories.
func (a *App) resolveRemoteLaunch(b *remoteBackend, req launch.Request, session *launch.Session, prompt string) (launch.Spec, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// Flush the project's mirror so the server sees the latest Mac edits before
	// the agent's command runs (research doc §8.4).
	for _, p := range a.projectList {
		if p.Remote == b.host && p.SyncSession != "" && filepath.Clean(p.Path) == filepath.Clean(req.Project.Path) {
			_ = flushProjectSync(ctx, p.SyncSession)
			break
		}
	}
	params := map[string]any{"request": req, "prompt": prompt}
	if session != nil {
		params["session"] = session
	}
	var out struct {
		Spec launch.Spec `json:"spec"`
	}
	if err := b.transport.rpc(ctx, protocol.MethodAgentsResolve, params, &out); err != nil {
		return launch.Spec{}, err
	}
	return out.Spec, nil
}

// resolveRemoteACP asks the server for the ACP argv of one agent.
func (a *App) resolveRemoteACP(b *remoteBackend, req launch.Request) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out struct {
		Argv []string `json:"argv"`
	}
	params := map[string]any{"request": req, "acp": true}
	if err := b.transport.rpc(ctx, protocol.MethodAgentsResolve, params, &out); err != nil {
		return nil, err
	}
	return out.Argv, nil
}
