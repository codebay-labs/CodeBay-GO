package hostrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/snapshot"
)

func (r *Router) handleRemoteEvent(host string, attempt uint64, kind string, raw json.RawMessage) {
	// Events from a replaced link or attempt must never mutate current state.
	r.mu.Lock()
	st := r.hosts[host]
	if r.closed || st == nil || st.attempt != attempt {
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	if isHostForwardedRemoteEvent(kind) {
		r.forwardRemoteScopedEvent(host, kind, raw)
		return
	}
	var head struct {
		ID      string `json:"id"`
		Attempt string `json:"channel_attempt"`
	}
	if json.Unmarshal(raw, &head) != nil || !strings.HasPrefix(head.ID, "chan:") {
		return
	}
	_, topicID, _, ok := channels.ParseSessionKey(head.ID)
	if !ok {
		return
	}
	notifyInput := false
	// A host subscription includes other clients' sessions and delayed events
	// from replaced turns. Check ownership before touching the input queues.
	r.mu.Lock()
	sess := r.sessions[head.ID]
	if sess == nil || sess.host != host || (head.Attempt != "" && head.Attempt != sess.attempt) {
		r.mu.Unlock()
		return
	}
	switch kind {
	case protocol.EventAgentRequest:
		var ev acpservice.RequestEvent
		if json.Unmarshal(raw, &ev) == nil {
			reqCopy := ev.Request
			pi := acpservice.PendingInput{
				ID:         ev.ID,
				Attempt:    ev.ChannelAttempt,
				RequestID:  ev.RequestID,
				Expires:    time.Now().Add(defaultRemoteInputTTL),
				Permission: &reqCopy,
			}
			sess.requests = upsertPendingInput(sess.requests, pi)
			notifyInput = true
		}
	case protocol.EventAgentElicit:
		var ev acpservice.ElicitEvent
		if json.Unmarshal(raw, &ev) == nil {
			qCopy := ev.Request
			pi := acpservice.PendingInput{
				ID:        ev.ID,
				Attempt:   ev.ChannelAttempt,
				RequestID: ev.RequestID,
				Expires:   time.Now().Add(defaultRemoteInputTTL),
				Question:  &qCopy,
			}
			sess.elicitations = upsertPendingInput(sess.elicitations, pi)
			notifyInput = true
		}
	case protocol.EventChannelInputClosed:
		var ev struct {
			RequestID int64 `json:"request_id"`
		}
		if json.Unmarshal(raw, &ev) == nil {
			sess.requests = removePendingInput(sess.requests, ev.RequestID)
			sess.elicitations = removePendingInput(sess.elicitations, ev.RequestID)
			notifyInput = true
		}
	case protocol.EventAgentStatus, protocol.EventAgentExit:
		var ev acpservice.StatusEvent
		if kind == protocol.EventAgentExit || (json.Unmarshal(raw, &ev) == nil &&
			(ev.Status == acpservice.StatusReady || ev.Status == acpservice.StatusFailed || ev.Status == acpservice.StatusClosed)) {
			notifyInput = len(sess.requests) > 0 || len(sess.elicitations) > 0
			sess.requests = nil
			sess.elicitations = nil
		}
	}
	r.mu.Unlock()

	if r.opts.OnEvent != nil {
		r.opts.OnEvent(kind, raw)
	}
	if notifyInput && r.opts.OnInputChanged != nil {
		r.opts.OnInputChanged(topicID)
	}
}

// isHostForwardedRemoteEvent reports whether a remote daemon event must be
// re-emitted on the local event bus with the originating host attached.
func isHostForwardedRemoteEvent(kind string) bool {
	switch kind {
	case protocol.EventLSPDiagnostics, protocol.EventLSPStatus, protocol.EventLSPInstall:
		return true
	}
	return false
}

// forwardRemoteScopedEvent re-emits a host-scoped remote event locally. Stale
// attempts have already been filtered by handleRemoteEvent.
func (r *Router) forwardRemoteScopedEvent(host, kind string, raw json.RawMessage) {
	if r.opts.OnHostEvent == nil {
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		return
	}
	payload["host"] = host
	r.opts.OnHostEvent(kind, payload)
}

func (r *Router) ensureSessionLocked(sessionKey, host, topicID string) *remoteSession {
	sess := r.sessions[sessionKey]
	if sess == nil {
		sess = &remoteSession{host: host, topicID: topicID}
		r.sessions[sessionKey] = sess
	} else {
		if host != "" {
			sess.host = host
		}
		if topicID != "" {
			sess.topicID = topicID
		}
	}
	return sess
}

func upsertPendingInput(list []acpservice.PendingInput, item acpservice.PendingInput) []acpservice.PendingInput {
	for i := range list {
		if list[i].RequestID == item.RequestID {
			list[i] = item
			return list
		}
	}
	return append(list, item)
}

func removePendingInput(list []acpservice.PendingInput, reqID int64) []acpservice.PendingInput {
	if reqID == 0 || len(list) == 0 {
		return list
	}
	out := list[:0]
	for _, it := range list {
		if it.RequestID != reqID {
			out = append(out, it)
		}
	}
	return out
}

// Only replace an absent or unusable session. A busy agent or a lost
// response may still have work in progress.
func missingRemoteSession(err error) bool {
	e, ok := err.(*protocol.Error)
	return ok && (e.Code == protocol.CodeNotFound ||
		(e.Code == protocol.CodeInvalidParams && strings.HasPrefix(e.Message, "no agent session ")) ||
		(e.Code == protocol.CodeInternal && e.Message == "the agent is not ready"))
}

// SendTurn dispatches a channel member turn over the remote daemon SSH link.
func (r *Router) SendTurn(ctx context.Context, req channels.TurnRequest) error {
	if req.Member.BillionContext && !req.ResetSession && req.ResumeSessionID != "" && req.ResumeContextEngine != acpservice.ContextEngineBuiltin {
		return fmt.Errorf("invalid context engine %q recorded for session %s", req.ResumeContextEngine, req.ResumeSessionID)
	}
	host := strings.TrimSpace(req.Member.Remote)
	link, err := r.ensureLink(ctx, host)
	if err != nil {
		return err
	}
	effectiveCwd := strings.TrimSpace(req.EffectiveWorkDir)
	if effectiveCwd == "" {
		effectiveCwd = req.Member.WorkDir
	}

	r.mu.Lock()
	if st := r.hosts[host]; st == nil || st.link != link || r.disabledHosts[host] || link.retiring.Load() {
		r.mu.Unlock()
		return hostUnavailableError("disconnected", "remote host retired")
	}
	if old := r.sessions[req.SessionKey]; old != nil && old.host != host {
		if router := r.routers[old.host]; router != nil {
			router.Bind(req.SessionKey, nil)
		}
		delete(r.sessions, req.SessionKey)
	}
	sess := r.ensureSessionLocked(req.SessionKey, host, req.Topic.ID)
	cwdChanged := sess.cwd != "" && path.Clean(sess.cwd) != path.Clean(effectiveCwd)
	contextChanged := sess.started && sess.billionContext != req.Member.BillionContext
	if sess.attempt != req.Attempt {
		sess.requests = nil
		sess.elicitations = nil
	}
	sess.attempt = req.Attempt
	r.bindSessionMCP(link, host, req.SessionKey)
	r.mu.Unlock()

	resetSession := req.ResetSession || cwdChanged || contextChanged
	effectiveResume := req.ResumeSessionID
	if resetSession {
		effectiveResume = ""
	}

	contextEngine := acpservice.ResolveChannelContextEngine(req.Member.BillionContext)
	atts := make([]acpservice.Attachment, 0, len(req.Images))
	for _, img := range req.Images {
		atts = append(atts, acpservice.Attachment{MimeType: img.MimeType, Data: img.Data})
	}
	auto := req.Member.AutoApprove
	compactPercent := req.Member.CompactPercent
	if req.Member.BillionContext {
		compactPercent = 0
	}
	var turnPolicies []policy.Rule
	if req.ReadOnly {
		turnPolicies = channels.ReadOnlyTurnPolicies(host)
	}

	if !resetSession {
		promptParams := acpservice.PromptParams{
			ID:                req.SessionKey,
			ChannelAttempt:    req.Attempt,
			ChannelTurn:       req.MessageID,
			Text:              req.Prompt,
			Attachments:       atts,
			MemberAutoApprove: &auto,
			TurnPolicies:      turnPolicies,
			CompactPercent:    compactPercent,
		}
		if err := link.callRPC(protocol.MethodAgentPrompt, promptParams, nil); err == nil {
			r.mu.Lock()
			sess.cwd = effectiveCwd
			sess.started = true
			sess.billionContext = req.Member.BillionContext
			r.mu.Unlock()
			return nil
		} else if !missingRemoteSession(err) {
			return err
		}
	}

	_ = link.callRPC(protocol.MethodAgentClose, map[string]any{"id": req.SessionKey, "replacing": true}, nil)

	agent, err := launch.Builtin(launch.Kind(req.Member.AgentKind))
	if err != nil {
		return err
	}
	resolveReq := map[string]any{
		"acp": true,
		"request": launch.Request{
			Agent:     agent,
			Project:   launch.Project{Name: req.Channel.ProjectKey, Path: effectiveCwd},
			Directory: effectiveCwd,
		},
	}
	var resolved struct {
		Argv []string `json:"argv"`
	}
	if err := link.callRPC(protocol.MethodAgentsResolve, resolveReq, &resolved); err != nil {
		return err
	}

	r.mu.Lock()
	sess.cwd = effectiveCwd
	sess.started = true
	sess.billionContext = req.Member.BillionContext
	sess.requests = nil
	sess.elicitations = nil
	r.mu.Unlock()

	if contextEngine == acpservice.ContextEngineBuiltin {
		var desc protocol.DescribeResult
		supported := link.callRPC("describe", nil, &desc) == nil
		if supported {
			supported = false
			for _, capability := range desc.Capabilities {
				if capability == "context.engine" {
					supported = true
					break
				}
			}
		}
		if !supported {
			return fmt.Errorf("remote daemon on %s is too old for the built-in context engine; upgrade it first", host)
		}
	}
	startParams := acpservice.StartParams{
		RemoteChannel:  true,
		ChannelAttempt: req.Attempt,
		ChannelTurn:    req.MessageID,
		ID:             req.SessionKey,
		ProjectID:      "ch:" + req.Channel.ID,
		Agent:          string(agent.Kind),
		Cwd:            effectiveCwd,
		Argv:           resolved.Argv,
		Title:          fmt.Sprintf("#%s / %s · %s", req.Channel.Name, req.Topic.Title, req.Member.Label()),
		// Older executors ignore ChannelInstructions and retain the inline fallback.
		Prompt:              req.SessionInstructions() + req.Prompt,
		ChannelInstructions: req.SessionInstructions(),
		Attachments:         atts,
		Resume:              effectiveResume,
		Restore:             false,
		AutoApprove:         req.Member.AutoApprove,
		Model:               req.Member.Model,
		ThoughtLevel:        req.Member.ThoughtLevel,
		Policies:            channels.MemberEffectivePolicies(req.Channel, req.Member),
		TurnPolicies:        turnPolicies,
		CompactPercent:      compactPercent,
		BillionContext:      req.Member.BillionContext,
		ContextEngine:       contextEngine,
		PolicyHost:          host,
		Version:             "1",
	}
	if req.Member.PermissionMode != "" {
		startParams.InitialPerm = &acpservice.PendingPermission{Kind: "mode", Value: req.Member.PermissionMode}
	}
	return link.callRPC(protocol.MethodAgentStart, startParams, nil)
}

// CancelMember cancels an active remote member turn and clears its pending inputs.
func (r *Router) CancelMember(remote, sessionKey string) {
	host := strings.TrimSpace(remote)
	var topicID string
	hadInputs := false
	r.mu.Lock()
	if sess := r.sessions[sessionKey]; sess != nil {
		topicID = sess.topicID
		hadInputs = len(sess.requests) > 0 || len(sess.elicitations) > 0
		sess.requests = nil
		sess.elicitations = nil
	}
	r.mu.Unlock()
	if link := r.getLink(host); link != nil {
		_ = link.callRPC(protocol.MethodAgentCancel, map[string]any{"id": sessionKey}, nil)
	}
	if hadInputs && topicID != "" && r.opts.OnInputChanged != nil {
		r.opts.OnInputChanged(topicID)
	}
}

// CloseMember closes a remote member session and removes its MCP binding.
func (r *Router) CloseMember(remote, sessionKey string) {
	host := strings.TrimSpace(remote)
	var topicID string
	hadInputs := false
	r.mu.Lock()
	if router := r.routers[host]; router != nil {
		router.Bind(sessionKey, nil)
	}
	if sess := r.sessions[sessionKey]; sess != nil && sess.host == host {
		topicID = sess.topicID
		hadInputs = len(sess.requests) > 0 || len(sess.elicitations) > 0
		delete(r.sessions, sessionKey)
	}
	r.mu.Unlock()
	if link := r.getLink(host); link != nil {
		_ = link.callRPC(protocol.MethodAgentClose, map[string]any{"id": sessionKey}, nil)
	}
	if hadInputs && topicID != "" && r.opts.OnInputChanged != nil {
		r.opts.OnInputChanged(topicID)
	}
}

func remoteWorktreePath(repoRoot, topicID, handle string) (wtPath, branch string) {
	shortTopic := channels.SanitizeWorktreeToken(topicID)
	token := channels.SanitizeWorktreeToken(handle)
	root := strings.TrimRight(repoRoot, "/")
	if root == "" {
		root = "/"
	}
	return root + "/.codebay-worktrees/" + shortTopic + "-" + token, "cb/" + shortTopic + "/" + token
}

func (r *Router) NonGitDirectory(ctx context.Context, remote, dir string) bool {
	client, err := r.ensureLink(ctx, remote)
	if err != nil || client == nil {
		return false
	}
	var result struct{}
	err = client.callRPC(protocol.MethodWorkspacesList, map[string]any{"directory": dir}, &result)
	return channels.WorktreeListError(err) == channels.ErrNotGitRepo
}

// EnsureWorktree creates or reuses an isolated git worktree on the remote host
// using POSIX path semantics.
func (r *Router) EnsureWorktree(ctx context.Context, remote, repoDir, topicID, handle string) (string, string, string, error) {
	link, err := r.ensureLink(ctx, remote)
	if err != nil {
		return "", "", "", err
	}
	var wtList struct {
		Worktrees []struct {
			Path   string `json:"path"`
			Branch string `json:"branch"`
		} `json:"worktrees"`
	}
	if err := link.callRPC(protocol.MethodWorkspacesList, map[string]any{"directory": repoDir}, &wtList); err != nil {
		return "", "", "", channels.WorktreeListError(err)
	}
	if len(wtList.Worktrees) == 0 {
		return "", "", "", fmt.Errorf("empty worktree list")
	}
	repoRoot := wtList.Worktrees[0].Path
	if strings.TrimSpace(repoRoot) == "" {
		repoRoot = repoDir
	}
	wtPath, branch := remoteWorktreePath(repoRoot, topicID, handle)
	for _, existing := range wtList.Worktrees {
		if path.Clean(existing.Path) == path.Clean(wtPath) {
			if existing.Branch != branch {
				return "", "", "", fmt.Errorf("%w: %s is checked out on %q, want %q", gitwrite.ErrPathExists, wtPath, existing.Branch, branch)
			}
			return repoRoot, wtPath, branch, nil
		}
	}
	managedRoot := path.Join(path.Clean(repoRoot), gitwrite.ManagedWorktreeDir)
	managedCount := 0
	for _, existing := range wtList.Worktrees {
		target := path.Clean(existing.Path)
		if target == path.Clean(repoRoot) {
			continue
		}
		if strings.HasPrefix(target, managedRoot+"/") {
			managedCount++
		}
	}
	if managedCount >= gitwrite.DefaultManagedWorktreeLimit {
		return "", "", "", fmt.Errorf("%w: remote repository %s has %d managed worktrees under %s (limit %d); reuse or remove one explicitly",
			gitwrite.ErrManagedWorktreeLimit, repoRoot, managedCount,
			gitwrite.ManagedWorktreeDir, gitwrite.DefaultManagedWorktreeLimit)
	}
	var added struct {
		RepositoryRoot string `json:"RepositoryRoot"`
		Path           string `json:"Path"`
		Branch         string `json:"Branch"`
	}
	if err := link.callRPC("workspaces.create", map[string]any{
		"repository_root": repoRoot,
		"path":            wtPath,
		"branch":          branch,
	}, &added); err != nil {
		return "", "", "", err
	}
	if added.RepositoryRoot != "" {
		repoRoot = added.RepositoryRoot
	}
	if added.Path != "" {
		wtPath = added.Path
	}
	if added.Branch != "" {
		branch = added.Branch
	}
	return repoRoot, wtPath, branch, nil
}

// RemoveWorktree plans and applies a worktree removal on the remote host.
func (r *Router) RemoveWorktree(ctx context.Context, remote, repoRoot, wtPath string, force bool) error {
	link, err := r.ensureLink(ctx, remote)
	if err != nil {
		return err
	}
	var plan struct {
		Token string `json:"token"`
	}
	if err := link.callRPC("workspaces.remove.plan", map[string]any{
		"repository_root": repoRoot,
		"path":            wtPath,
		"force":           force,
	}, &plan); err != nil {
		return err
	}
	if plan.Token == "" {
		return fmt.Errorf("remove worktree plan returned empty token")
	}
	return link.callRPC("git.plan.apply", map[string]any{"token": plan.Token}, nil)
}

// PendingInputs returns non-expired pending approval/elicitation heads for a
// remote channel session.
func (r *Router) PendingInputs(sessionKey string) []acpservice.PendingInput {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	sess := r.sessions[sessionKey]
	if sess == nil {
		return nil
	}
	var out []acpservice.PendingInput
	for _, p := range sess.requests {
		if now.Before(p.Expires) {
			out = append(out, p)
			break
		}
	}
	for _, p := range sess.elicitations {
		if now.Before(p.Expires) {
			out = append(out, p)
			break
		}
	}
	return out
}

// Approve forwards agent.approve to the remote daemon when raw targets a known
// remote channel session.
func (r *Router) Approve(ctx context.Context, raw json.RawMessage) (bool, any, error) {
	var p acpservice.ApproveParams
	if json.Unmarshal(raw, &p) != nil || p.ID == "" {
		return false, nil, nil
	}
	r.mu.Lock()
	sess := r.sessions[p.ID]
	if sess == nil || sess.host == "" {
		r.mu.Unlock()
		return false, nil, nil
	}
	host, topicID, attempt := sess.host, sess.topicID, sess.attempt
	r.mu.Unlock()

	link, err := r.ensureLink(ctx, host)
	if err != nil {
		return true, nil, err
	}
	var res any
	if err := link.callRPC(protocol.MethodAgentApprove, p, &res); err != nil {
		return true, nil, err
	}
	r.mu.Lock()
	if sess := r.sessions[p.ID]; sess != nil {
		sess.requests = removePendingInput(sess.requests, p.RequestID)
	}
	r.mu.Unlock()
	if r.opts.OnEvent != nil {
		closedPayload, _ := json.Marshal(map[string]any{
			"id":              p.ID,
			"request_id":      p.RequestID,
			"channel_attempt": attempt,
		})
		r.opts.OnEvent(protocol.EventChannelInputClosed, json.RawMessage(closedPayload))
	}
	if topicID != "" && r.opts.OnInputChanged != nil {
		r.opts.OnInputChanged(topicID)
	}
	if res == nil {
		res = map[string]bool{"ok": true}
	}
	return true, res, nil
}

// Elicit forwards agent.elicit to the remote daemon when raw targets a known
// remote channel session.
func (r *Router) Elicit(ctx context.Context, raw json.RawMessage) (bool, any, error) {
	var p acpservice.ElicitParams
	if json.Unmarshal(raw, &p) != nil || p.ID == "" {
		return false, nil, nil
	}
	r.mu.Lock()
	sess := r.sessions[p.ID]
	if sess == nil || sess.host == "" {
		r.mu.Unlock()
		return false, nil, nil
	}
	host, topicID, attempt := sess.host, sess.topicID, sess.attempt
	r.mu.Unlock()

	link, err := r.ensureLink(ctx, host)
	if err != nil {
		return true, nil, err
	}
	var res any
	if err := link.callRPC(protocol.MethodAgentElicit, p, &res); err != nil {
		return true, nil, err
	}
	r.mu.Lock()
	if sess := r.sessions[p.ID]; sess != nil {
		sess.elicitations = removePendingInput(sess.elicitations, p.RequestID)
	}
	r.mu.Unlock()
	if r.opts.OnEvent != nil {
		closedPayload, _ := json.Marshal(map[string]any{
			"id":              p.ID,
			"request_id":      p.RequestID,
			"channel_attempt": attempt,
		})
		r.opts.OnEvent(protocol.EventChannelInputClosed, json.RawMessage(closedPayload))
	}
	if topicID != "" && r.opts.OnInputChanged != nil {
		r.opts.OnInputChanged(topicID)
	}
	if res == nil {
		res = map[string]bool{"ok": true}
	}
	return true, res, nil
}

// CaptureSnapshot captures a git-tree checkpoint on the remote host.
func (r *Router) CaptureSnapshot(ctx context.Context, remote, dir string) string {
	link, err := r.ensureLink(ctx, remote)
	if err != nil || link == nil {
		return ""
	}
	var res struct {
		Tree string `json:"tree"`
	}
	if err := link.callRPC(protocol.MethodSnapshotCapture, map[string]any{"directory": dir}, &res); err != nil {
		return ""
	}
	return res.Tree
}

// RevertSnapshot restores a git-tree checkpoint on the remote host.
func (r *Router) RevertSnapshot(ctx context.Context, remote, dir, treeHash string) (string, error) {
	link, err := r.ensureLink(ctx, remote)
	if err != nil {
		return "", err
	}
	var res struct {
		UndoTree string `json:"undo_tree"`
	}
	if err := link.callRPC(protocol.MethodSnapshotRevert, map[string]any{"directory": dir, "tree": treeHash}, &res); err != nil {
		return "", err
	}
	return res.UndoTree, nil
}

// DiffSnapshot computes a unified diff between snapshots on the remote host.
func (r *Router) DiffSnapshot(ctx context.Context, remote, dir, fromTree, toTree string) (string, error) {
	link, err := r.ensureLink(ctx, remote)
	if err != nil {
		return "", err
	}
	var res struct {
		Patch string `json:"patch"`
	}
	if err := link.callRPC(protocol.MethodSnapshotDiff, map[string]any{"directory": dir, "from_tree": fromTree, "to_tree": toTree}, &res); err != nil {
		return "", err
	}
	return res.Patch, nil
}

// PreviewFile reads a bounded, root-confined file preview on the remote host.
func (r *Router) PreviewFile(ctx context.Context, remote string, req files.PreviewRequest) (files.Preview, error) {
	link, err := r.ensureLink(ctx, remote)
	if err != nil {
		return files.Preview{}, err
	}
	if link == nil {
		return files.Preview{}, fmt.Errorf("remote host %s is unavailable", remote)
	}
	var res files.Preview
	if err := link.callRPC(protocol.MethodFilesPreview, req, &res); err != nil {
		return files.Preview{}, err
	}
	return res, nil
}

// QuotaSnapshot queries built-in and custom quota snapshots on the remote host.
func (r *Router) QuotaSnapshot(ctx context.Context, remote string, custom []quota.CustomSource, force bool) (quota.SnapshotResult, error) {
	link, err := r.ensureLink(ctx, remote)
	if err != nil {
		return quota.SnapshotResult{}, err
	}
	if link == nil {
		return quota.SnapshotResult{}, fmt.Errorf("remote host %s is unavailable", remote)
	}
	fwd := make([]quota.CustomSource, len(custom))
	for i, src := range custom {
		src.RemoteHost = ""
		fwd[i] = src
	}
	var res quota.SnapshotResult
	if err := link.callRPC(protocol.MethodQuotaSnapshot, map[string]any{
		"custom": fwd,
		"force":  force,
		"direct": true,
	}, &res); err != nil {
		return quota.SnapshotResult{}, err
	}
	res.Host = remote
	return res, nil
}

// QuotaTest runs a live one-shot custom relay probe on the remote host.
func (r *Router) QuotaTest(ctx context.Context, remote string, src quota.CustomSource) (quota.ProviderSnapshot, error) {
	link, err := r.ensureLink(ctx, remote)
	if err != nil {
		return quota.ProviderSnapshot{}, err
	}
	if link == nil {
		return quota.ProviderSnapshot{}, fmt.Errorf("remote host %s is unavailable", remote)
	}
	src.RemoteHost = ""
	var res quota.ProviderSnapshot
	if err := link.callRPC(protocol.MethodQuotaTest, map[string]any{"source": src}, &res); err != nil {
		return quota.ProviderSnapshot{}, err
	}
	res.Host = remote
	return res, nil
}

func (r *Router) BeginWorkspaceAudit(ctx context.Context, remote, dir, tree string) (string, error) {
	raw, err := r.CallHost(ctx, remote, "snapshot.audit.begin", mustRawJSON(map[string]string{"directory": dir, "tree": tree}))
	if err != nil {
		return "", err
	}
	var out struct {
		ID string `json:"id"`
	}
	err = json.Unmarshal(raw, &out)
	return out.ID, err
}
func (r *Router) FinishWorkspaceAudit(ctx context.Context, remote, id, tree string) (snapshot.AuditResult, error) {
	var out snapshot.AuditResult
	raw, err := r.CallHost(ctx, remote, "snapshot.audit.finish", mustRawJSON(map[string]string{"id": id, "tree": tree}))
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}
func (r *Router) DiscardWorkspaceAudit(ctx context.Context, remote, id string) {
	_, _ = r.CallHost(ctx, remote, "snapshot.audit.discard", mustRawJSON(map[string]string{"id": id}))
}
