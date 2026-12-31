package app

import (
	"context"
	"fmt"
	"time"

	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// scanProject re-reads every agent's session store for one project and writes
// the index. The index is the only writer, so the scan is safe to repeat.
func (a *App) scanProject(project projects.Project) {
	a.scanProjectAsync(project, nil)
}

func (a *App) scanProjectAsync(project projects.Project, onDone func()) {
	finish := func() {
		if onDone != nil {
			onDone()
		}
	}
	if a.machineUnavailable(project.Remote) {
		finish()
		return
	}
	replace := a.replaceScan[project.ID]
	if project.Remote != "" {
		// A background rescan must not cold-boot a remote server for a project
		// the user is not on: the bootstrap ships the component over scp and
		// raises a global error when the host is unreachable, all while they
		// work in a local project. Only the project being opened, or a host
		// whose backend is already live, may scan here.
		if !mayScanRemote(project.ID, a.activeProject, a.remoteBackendFor(project.Remote) != nil) {
			finish()
			return
		}
		delete(a.replaceScan, project.ID)
		a.loading[project.ID] = true
		// The server owns its agent stores: scan there, then read the history
		// back over the control plane. A local scan would read nothing.
		go func() {
			defer finish()
			b, err := a.ensureRemoteBackend(project.Remote)
			if err != nil {
				a.post(func() {
					a.loading[project.ID] = false
					if replace {
						if a.replaceScan == nil {
							a.replaceScan = map[string]bool{}
						}
						a.replaceScan[project.ID] = true
						delete(a.scanned, project.ID)
					}
					if hostOperationReason(err) != "" {
						a.logRemote(project.Remote, "session scan diagnostic: %s", hostFailureFromError(err).diagnostic)
					}
					a.err = fmt.Sprintf(t("扫描会话失败（SSH %s）：%s", "Session scan failed (SSH %s): %s"), project.Remote, hostOperationErrorText(err))
				})
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			values := a.settingsValuesForHost(project.Remote)
			params := protocol.ScanParams{
				ProjectID:         project.ID,
				ProjectPath:       project.Path,
				Worktrees:         a.scanWorktrees(project),
				Agents:            scanAgentSettings(values),
				Replace:           replace,
				ExcludeSessionIDs: a.channelKnownSessionIDList(),
			}
			var out any
			if err := b.transport.rpc(ctx, protocol.MethodAgentsScan, params, &out); err != nil {
				a.post(func() {
					a.loading[project.ID] = false
					if replace {
						if a.replaceScan == nil {
							a.replaceScan = map[string]bool{}
						}
						a.replaceScan[project.ID] = true
						delete(a.scanned, project.ID)
					}
					if hostOperationReason(err) != "" {
						a.logRemote(project.Remote, "session scan diagnostic: %s", hostFailureFromError(err).diagnostic)
					}
					a.err = fmt.Sprintf(t("扫描会话失败（SSH %s）：%s", "Session scan failed (SSH %s): %s"), project.Remote, hostOperationErrorText(err))
				})
				return
			}
			a.post(func() { a.loadSessions(project.ID) })
		}()
		return
	}
	if !a.daemonAvailable() {
		finish()
		return
	}
	delete(a.replaceScan, project.ID)
	if project.ID == a.activeProject {
		a.ensurePanels(project)
	}
	params := protocol.ScanParams{
		ProjectID:         project.ID,
		ProjectPath:       project.Path,
		Worktrees:         a.scanWorktrees(project),
		Agents:            scanAgentSettings(a.settingsValuesForHost(project.Remote)),
		Replace:           replace,
		ExcludeSessionIDs: a.channelKnownSessionIDList(),
	}
	a.loading[project.ID] = true
	go func() {
		defer finish()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if err := a.daemonCall(ctx, protocol.MethodAgentsScan, params, nil); err != nil {
			a.post(func() {
				a.loading[project.ID] = false
				a.err = t("扫描会话失败：", "Session scan failed: ") + err.Error()
			})
			return
		}
		list, err := a.listSessionsRPC(ctx, project.ID)
		a.post(func() {
			a.loading[project.ID] = false
			if err != nil {
				a.err = t("扫描会话失败：", "Session scan failed: ") + err.Error()
				return
			}
			a.sessions[project.ID] = list
		})
	}()
}

// scanWorktrees is the linked worktrees a scan reads besides the project root.
func (a *App) scanWorktrees(project projects.Project) []string {
	cached := a.panelsFor(project.ID)
	out := make([]string, 0, len(cached.worktrees))
	for _, worktree := range cached.worktrees {
		if worktree.Path == "" || worktree.Path == project.Path || worktree.Prunable {
			continue
		}
		out = append(out, worktree.Path)
	}
	return out
}

// scanAgentSettings maps one settings tree onto the scan's per-agent overrides.
// Every built-in agent receives an explicit Enabled flag when settings are
// loaded so disabled or un-enabled agents are skipped during scans.
func scanAgentSettings(values map[string]any) map[string]protocol.AgentSettings {
	out := make(map[string]protocol.AgentSettings)
	if values != nil {
		for _, kind := range launch.BuiltinKinds() {
			enabled := agentEnabledIn(values, string(kind))
			out[string(kind)] = protocol.AgentSettings{Enabled: &enabled}
		}
	}
	list, _ := values["agents"].([]any)
	for i := 0; i+1 < len(list); i += 2 {
		kind, _ := list[i].(string)
		if kind == "" {
			continue
		}
		entry, _ := list[i+1].(map[string]any)
		enabled := agentEnabledIn(values, kind)
		settings := protocol.AgentSettings{Enabled: &enabled}
		if path := settingsString(entry, "executablePath"); path != "" {
			settings.ExecutablePath = &path
		}
		if root := settingsString(entry, "sessionsDirectoryOverride"); root != "" {
			settings.SessionsRoot = &root
		}
		out[kind] = settings
	}
	return out
}

// mayScanRemote reports whether a scan may contact a remote project's server:
// the project the user is opening, or a host whose backend is already live.
// Any other remote would be cold-booted by a background rescan, shipping the
// component over scp and failing noisily while the user works in a local one.
func mayScanRemote(projectID, activeID string, connected bool) bool {
	return projectID == activeID || connected
}

// rescan refreshes every project in the background: the active project first,
// then remaining local projects sequentially to avoid a startup CPU/subprocess spike.
func (a *App) rescan() {
	done := make(chan []projects.Project, 1)
	a.post(func() {
		rest := make([]projects.Project, 0, len(a.projectList))
		for _, project := range a.activeProjects() {
			if project.ID == a.activeProject || project.Remote != "" {
				a.scanProject(project)
				continue
			}
			rest = append(rest, project)
		}
		done <- rest
	})
	rest := <-done
	for _, project := range rest {
		finished := make(chan struct{})
		a.post(func() {
			a.scanProjectAsync(project, func() { close(finished) })
		})
		<-finished
	}
}
