package channelsapi

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/gitapi"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/gitwriteapi"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/settings"
	"github.com/codebay-labs/codebay-go/internal/snapshot"
)

// RemoteBridge lets a daemon-hosted Hub delegate turns and worktree actions for
// SSH members to an attached remote transport (or window proxy) without
// importing GUI packages.
type RemoteBridge interface {
	SendTurn(ctx context.Context, req channels.TurnRequest) error
	CancelMember(remote, sessionKey string)
	CloseMember(remote, sessionKey string)
	EnsureWorktree(ctx context.Context, remote, repoDir, topicID, handle string) (repoRoot, wtPath, branch string, err error)
	RemoveWorktree(ctx context.Context, remote, repoRoot, wtPath string, force bool) error
}

// RemoteFileBridge extends RemoteBridge with bounded file previews read on the
// remote host without streaming the whole file across the wire.
type RemoteFileBridge interface {
	PreviewFile(ctx context.Context, remote string, req files.PreviewRequest) (files.Preview, error)
}

// RemoteInputBridge extends RemoteBridge with pending approval/elicitation
// tracking, forwarding, and shutdown cleanup for remote SSH sessions.
type RemoteInputBridge interface {
	PendingInputs(sessionKey string) []acpservice.PendingInput
	Approve(ctx context.Context, raw json.RawMessage) (handled bool, res any, err error)
	Elicit(ctx context.Context, raw json.RawMessage) (handled bool, res any, err error)
	Close()
}

// RemoteStatusProvider exposes daemon-managed remote host tunnel status and
// proactive prewarming hooks.
type RemoteStatusProvider interface {
	Status() any
	Prewarm(hosts []string)
}

// RemoteDisabledHostSyncer notifies a remote bridge when machines are disabled
// or re-enabled in settings so background reconnect loops stay in sync.
type RemoteDisabledHostSyncer interface {
	SyncDisabledHosts(hosts []string)
}

// RemoteSnapshotBridge forwards workspace snapshot RPCs to a remote SSH daemon.
type RemoteSnapshotBridge interface {
	CaptureSnapshot(ctx context.Context, remote, dir string) string
	RevertSnapshot(ctx context.Context, remote, dir, treeHash string) (string, error)
	DiffSnapshot(ctx context.Context, remote, dir, fromTree, toTree string) (string, error)
}

// RemotePolicyBridge forwards updated channel policies to daemon-managed
// remote member sessions.
type RemotePolicyBridge interface {
	SetPolicies(ctx context.Context, remote, sessionKey string, policies []policy.Rule, policyHost string) error
}

type combinedInputService struct {
	svc *Service
}

func (c combinedInputService) PendingInputs(id string) []acpservice.PendingInput {
	var out []acpservice.PendingInput
	if c.svc.agents != nil {
		out = append(out, c.svc.agents.PendingInputs(id)...)
	}
	if rb, ok := c.svc.driver.getRemote().(RemoteInputBridge); ok && rb != nil {
		out = append(out, rb.PendingInputs(id)...)
	}
	return out
}

func (c combinedInputService) Approve(ctx context.Context, raw json.RawMessage) (any, error) {
	if handled, res, err := c.svc.Approve(ctx, raw); handled {
		return res, err
	}
	if c.svc.agents == nil {
		return nil, fmt.Errorf("local agent service is unavailable")
	}
	return c.svc.agents.Approve(ctx, raw)
}

func (c combinedInputService) Elicit(ctx context.Context, raw json.RawMessage) (any, error) {
	if handled, res, err := c.svc.Elicit(ctx, raw); handled {
		return res, err
	}
	if c.svc.agents == nil {
		return nil, fmt.Errorf("local agent service is unavailable")
	}
	return c.svc.agents.Elicit(ctx, raw)
}

// LocalAgentRunner abstracts the in-process acpservice.Service calls used by
// daemonDriver so unit tests can run deterministic multi-turn relays without
// spawning external agent CLIs.
type LocalAgentRunner interface {
	Start(ctx context.Context, raw json.RawMessage) (any, error)
	Prompt(ctx context.Context, raw json.RawMessage) (any, error)
	Cancel(ctx context.Context, raw json.RawMessage) (any, error)
	Close(ctx context.Context, raw json.RawMessage) (any, error)
}

type daemonSession struct {
	remote         string
	cwd            string
	managedContext bool
	started        bool
	entries        []acp.Entry
	turnBase       int
	turnRunning    bool
	lastStatus     string
	attempt        string
}

type daemonDriver struct {
	svc        *Service
	mu         sync.Mutex
	sess       map[string]*daemonSession
	remote     RemoteBridge
	pushLocked chan struct{}
	auditor    *snapshot.Auditor
}

func newDaemonDriver(svc *Service) *daemonDriver {
	return &daemonDriver{
		svc:     svc,
		sess:    map[string]*daemonSession{},
		auditor: snapshot.DefaultAuditor,
	}
}

func (d *daemonDriver) setRemote(b RemoteBridge) {
	d.mu.Lock()
	d.remote = b
	d.mu.Unlock()
}

func (d *daemonDriver) getRemote() RemoteBridge {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.remote
}

func (d *daemonDriver) callJSON(ctx context.Context, fn func(context.Context, json.RawMessage) (any, error), v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fn(ctx, raw)
	return err
}

func (d *daemonDriver) SendTurn(ctx context.Context, req channels.TurnRequest) error {
	if req.Member.BillionContext && !req.ResetSession && req.ResumeSessionID != "" && req.ResumeContextEngine != acpservice.ContextEngineBuiltin {
		return fmt.Errorf("invalid context engine %q recorded for session %s", req.ResumeContextEngine, req.ResumeSessionID)
	}
	if strings.TrimSpace(req.Member.Remote) != "" {
		rb := d.getRemote()
		if rb == nil {
			return fmt.Errorf("remote host %s is offline; open CodeBay window to connect", req.Member.Remote)
		}
		effectiveCwd := strings.TrimSpace(req.EffectiveWorkDir)
		if effectiveCwd == "" {
			effectiveCwd = req.Member.WorkDir
		}
		d.mu.Lock()
		s := d.sess[req.SessionKey]
		if s == nil {
			s = &daemonSession{}
			d.sess[req.SessionKey] = s
		}
		cwdChanged := s.cwd != "" && strings.TrimRight(s.cwd, "/") != strings.TrimRight(effectiveCwd, "/")
		contextChanged := s.started && s.managedContext != req.Member.BillionContext
		s.remote = req.Member.Remote
		s.attempt = req.Attempt
		s.cwd = effectiveCwd
		s.started = true
		s.managedContext = req.Member.BillionContext
		s.turnRunning = false
		if req.ResetSession || cwdChanged || contextChanged {
			s.entries = nil
			s.turnBase = 0
			s.lastStatus = acpservice.StatusStarting
		} else {
			s.turnBase = len(s.entries)
		}
		d.mu.Unlock()
		return rb.SendTurn(ctx, req)
	}
	agents := d.svc.agents
	if agents == nil {
		return fmt.Errorf("local agent service is unavailable")
	}
	effectiveCwd := strings.TrimSpace(req.EffectiveWorkDir)
	if effectiveCwd == "" {
		effectiveCwd = req.Member.WorkDir
	}

	d.mu.Lock()
	s := d.sess[req.SessionKey]
	if s == nil {
		s = &daemonSession{}
		d.sess[req.SessionKey] = s
	}
	cwdChanged := s.cwd != "" && filepath.Clean(s.cwd) != filepath.Clean(effectiveCwd)
	contextChanged := s.started && s.managedContext != req.Member.BillionContext
	s.remote = ""
	s.attempt = req.Attempt
	d.mu.Unlock()

	resetSession := req.ResetSession || cwdChanged || contextChanged
	effectiveResume := req.ResumeSessionID
	if resetSession {
		effectiveResume = ""
	}
	var settingsValues map[string]any
	if d.svc.settings != nil {
		if doc, err := d.svc.settings.Load(); err == nil {
			settingsValues = doc.Values
		}
	}

	atts := make([]acpservice.Attachment, 0, len(req.Images))
	for _, img := range req.Images {
		atts = append(atts, acpservice.Attachment{MimeType: img.MimeType, Data: img.Data})
	}
	auto := req.Member.AutoApprove
	compactPercent := req.Member.CompactPercent
	if req.Member.BillionContext {
		compactPercent = 0
	}

	turnPolicies := req.ExecutionPolicies()
	auto, turnPolicies = effectiveCallerTurn(req, auto, turnPolicies)
	if !resetSession {
		d.mu.Lock()
		s.turnBase = len(s.entries)
		s.turnRunning = false
		d.mu.Unlock()
		err := agents.PromptOwnedChannel(acpservice.PromptParams{
			ID:                req.SessionKey,
			ChannelAttempt:    req.Attempt,
			ChannelTurn:       req.MessageID,
			Text:              req.Prompt,
			Attachments:       atts,
			MemberAutoApprove: &auto,
			TurnPolicies:      turnPolicies,
			CompactPercent:    compactPercent,
		})
		if e, ok := err.(*protocol.Error); ok && e.Code == protocol.CodeBusy {
			return err
		}
		if err == nil {
			d.mu.Lock()
			s.cwd = effectiveCwd
			s.started = true
			s.managedContext = req.Member.BillionContext
			d.mu.Unlock()
			return nil
		}
	}

	_ = d.callJSON(ctx, agents.Close, map[string]any{"id": req.SessionKey, "replacing": true})

	agent, err := launch.Builtin(launch.Kind(req.Member.AgentKind))
	if err != nil {
		return err
	}
	argv, err := agent.ACPCommand(agentSettingsFromValues(settingsValues, req.Member.AgentKind))
	if err != nil {
		return err
	}

	d.mu.Lock()
	s.entries = nil
	s.turnBase = 0
	s.turnRunning = false
	s.cwd = effectiveCwd
	s.started = true
	s.managedContext = req.Member.BillionContext
	s.lastStatus = acpservice.StatusStarting
	d.mu.Unlock()

	startParams := acpservice.StartParams{
		ChannelAttempt: req.Attempt,
		ChannelTurn:    req.MessageID,
		ID:             req.SessionKey,
		ProjectID:      "ch:" + req.Channel.ID,
		Agent:          string(agent.Kind),
		Cwd:            effectiveCwd,
		Argv:           argv,
		Title:          fmt.Sprintf("#%s / %s · %s", req.Channel.Name, req.Topic.Title, req.Member.Label()),
		// Older executors ignore ChannelInstructions and retain the inline fallback.
		Prompt:              req.SessionInstructions() + req.Prompt,
		ChannelInstructions: req.SessionInstructions(),
		Attachments:         atts,
		Resume:              effectiveResume,
		Restore:             false,
		AutoApprove:         auto,
		Model:               req.Member.Model,
		ThoughtLevel:        req.Member.ThoughtLevel,
		Policies:            channels.MemberConfiguredPolicies(req.Channel, req.Member),
		TurnPolicies:        turnPolicies,
		CompactPercent:      compactPercent,
		BillionContext:      req.Member.BillionContext,
		ContextEngine:       acpservice.ResolveChannelContextEngine(req.Member.BillionContext),
		PolicyHost:          req.Member.Remote,
		Version:             "1",
	}
	if req.Member.PermissionMode != "" {
		startParams.InitialPerm = &acpservice.PendingPermission{Kind: "mode", Value: req.Member.PermissionMode}
	}
	return agents.StartOwnedChannel(startParams)
}

// effectiveCallerTurn applies the chat-to-execution guard for paired devices:
// missing execution scopes suppress AutoApprove and append hard turn policies
// so acpservice refuses corresponding tool calls before AutoApprove applies.
func effectiveCallerTurn(req channels.TurnRequest, auto bool, turnPolicies []policy.Rule) (bool, []policy.Rule) {
	if !req.Caller.IsRestricted() {
		return auto, turnPolicies
	}
	if channels.CallerNeedsApprovalGuard(req.Caller) {
		auto = false
	}
	turnPolicies = append(turnPolicies, channels.CallerTurnPolicies(req.Member.Remote, req.Caller)...)
	return auto, turnPolicies
}

// A member can be moved or deleted while the previous host is still
// executing. Address the host that accepted this session.
func (d *daemonDriver) sessionHost(channelID, memberID, key string, closing bool) string {
	d.mu.Lock()
	sess := d.sess[key]
	if closing {
		delete(d.sess, key)
	}
	if sess != nil && sess.attempt != "" {
		remote := sess.remote
		d.mu.Unlock()
		return remote
	}
	d.mu.Unlock()
	if m, err := d.svc.store.GetMember(memberID); err == nil && m.ChannelID == channelID {
		return m.Remote
	}
	return ""
}

// PushMemberSettings pushes non-endpoint member updates (policies,
// auto-approve, model, thought level, permission mode) to every live local
// session for next across topics in ch.
func (d *daemonDriver) PushMemberSettings(ch channels.Channel, old, next channels.Member) {
	if d == nil || d.svc == nil || d.svc.agents == nil {
		return
	}
	agents := d.svc.agents
	autoChanged := old.AutoApprove != next.AutoApprove
	kindChanged := old.Kind != next.Kind
	modelChanged := next.Model != "" && next.Model != old.Model
	thoughtChanged := next.ThoughtLevel != "" && (next.ThoughtLevel != old.ThoughtLevel || modelChanged)
	modeChanged := next.PermissionMode != "" && next.PermissionMode != old.PermissionMode
	if !autoChanged && !kindChanged && !modelChanged && !thoughtChanged && !modeChanged {
		return
	}
	prefix := "chan:" + next.ChannelID + ":"
	suffix := ":" + next.ID
	var keys []string
	d.mu.Lock()
	for key, sess := range d.sess {
		if sess != nil && sess.started && sess.remote == "" && strings.HasPrefix(key, prefix) && strings.HasSuffix(key, suffix) {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		d.mu.Unlock()
		return
	}
	prev := d.pushLocked
	done := make(chan struct{})
	d.pushLocked = done
	d.mu.Unlock()

	policies := channels.MemberConfiguredPolicies(ch, next)
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		ctx := context.Background()
		for _, key := range keys {
			cfg, modes, _, ok := agents.SessionConfigOptions(key)
			if !ok {
				continue
			}
			if kindChanged {
				_ = d.callJSON(ctx, agents.SetPolicies, acpservice.SetPoliciesParams{
					ID:         key,
					Policies:   policies,
					PolicyHost: next.Remote,
				})
			}
			if autoChanged {
				_ = d.callJSON(ctx, agents.SetAutoApprove, acpservice.AutoApproveParams{
					ID:      key,
					Enabled: next.AutoApprove,
				})
			}
			var modelID, thoughtID, modeID string
			if modelChanged {
				if opt, found := acp.FindConfig(cfg, "model"); found {
					modelID = opt.ID
				}
			}
			if thoughtChanged {
				if opt, found := acp.FindConfig(cfg, "thought_level"); found && modelID == "" {
					thoughtID = opt.ID
				} else if modelID != "" {
					thoughtID = "thought_level"
				}
			}
			if modeChanged {
				for _, opt := range cfg {
					if (opt.Category == "mode" || opt.ID == "mode") && len(opt.Options) > 0 {
						for _, v := range opt.Options {
							if v.Value == next.PermissionMode {
								modeID = opt.ID
								break
							}
						}
						break
					}
				}
				if modeID == "" {
					for _, mo := range modes {
						if mo.ID == next.PermissionMode {
							modeID = "mode"
							break
						}
					}
				}
			}
			for _, opt := range []acpservice.SetConfigParams{
				{ID: key, ConfigID: modelID, Value: next.Model},
				{ID: key, ConfigID: thoughtID, Value: next.ThoughtLevel},
				{ID: key, ConfigID: modeID, Value: next.PermissionMode},
			} {
				if opt.ConfigID != "" {
					_ = d.callJSON(ctx, agents.SetConfig, opt)
				}
			}
		}
	}()
}

// PushChannelPolicies pushes the channel's updated policy set to every live
// daemon-managed session of its enabled members, covering both local agent
// sessions and remote sessions attached through RemotePolicyBridge. Pushes are
// serialized through pushLocked so an older policy set cannot overwrite a newer
// one that was issued while it was still in flight.
func (d *daemonDriver) PushChannelPolicies(ch channels.Channel) {
	if d == nil || d.svc == nil {
		return
	}
	type target struct {
		key    string
		remote string
		host   string
		rules  []policy.Rule
	}
	prefix := "chan:" + ch.ID + ":"
	var targets []target
	d.mu.Lock()
	for key, sess := range d.sess {
		if sess == nil || !sess.started || !strings.HasPrefix(key, prefix) {
			continue
		}
		_, _, memberID, ok := channels.ParseSessionKey(key)
		if !ok {
			continue
		}
		m, ok := ch.MemberByID(memberID)
		if !ok || !m.Enabled {
			continue
		}
		targets = append(targets, target{
			key:    key,
			remote: sess.remote,
			host:   m.Remote,
			rules:  channels.MemberConfiguredPolicies(ch, m),
		})
	}
	if len(targets) == 0 {
		d.mu.Unlock()
		return
	}
	prev := d.pushLocked
	done := make(chan struct{})
	d.pushLocked = done
	d.mu.Unlock()

	agents := d.svc.agents
	rb, _ := d.getRemote().(RemotePolicyBridge)
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		ctx := context.Background()
		for _, t := range targets {
			if t.remote != "" {
				if rb != nil {
					_ = rb.SetPolicies(ctx, t.remote, t.key, t.rules, t.host)
				}
				continue
			}
			if agents == nil {
				continue
			}
			if _, _, _, ok := agents.SessionConfigOptions(t.key); !ok {
				continue
			}
			_ = d.callJSON(ctx, agents.SetPolicies, acpservice.SetPoliciesParams{
				ID:         t.key,
				Policies:   t.rules,
				PolicyHost: t.host,
			})
		}
	}()
}

func (d *daemonDriver) CancelMember(channelID, topicID, memberID string) {
	key := channels.SessionKey(channelID, topicID, memberID)
	if remote := d.sessionHost(channelID, memberID, key, false); remote != "" {
		if rb := d.getRemote(); rb != nil {
			rb.CancelMember(remote, key)
		}
		return
	}
	if d.svc.agents != nil {
		_ = d.callJSON(context.Background(), d.svc.agents.Cancel, map[string]any{"id": key})
	}
}

func (d *daemonDriver) CloseMember(channelID, topicID, memberID string) {
	key := channels.SessionKey(channelID, topicID, memberID)
	if remote := d.sessionHost(channelID, memberID, key, true); remote != "" {
		if rb := d.getRemote(); rb != nil {
			rb.CloseMember(remote, key)
		}
		return
	}
	if d.svc.agents != nil {
		_ = d.callJSON(context.Background(), d.svc.agents.Close, map[string]any{"id": key})
	}
}

func (d *daemonDriver) NonGitDirectory(ctx context.Context, remote, dir string) bool {
	if strings.TrimSpace(remote) != "" {
		probe, ok := d.getRemote().(channels.WorkspaceProbe)
		return ok && probe.NonGitDirectory(ctx, remote, dir)
	}
	if d.svc.gitRead == nil {
		return false
	}
	raw, _ := json.Marshal(map[string]any{"directory": dir})
	_, err := d.svc.gitRead.Worktrees(ctx, raw)
	return channels.WorktreeListError(err) == channels.ErrNotGitRepo
}

func (d *daemonDriver) EnsureWorktree(ctx context.Context, remote, repoDir, topicID, handle string) (string, string, string, error) {
	if strings.TrimSpace(remote) != "" {
		rb := d.getRemote()
		if rb == nil {
			return "", "", "", fmt.Errorf("remote host %s is offline", remote)
		}
		return rb.EnsureWorktree(ctx, remote, repoDir, topicID, handle)
	}
	if d.svc.gitRead == nil || d.svc.gitWrite == nil {
		return "", "", "", fmt.Errorf("git service is unavailable")
	}
	raw, _ := json.Marshal(map[string]any{"directory": repoDir})
	out, err := d.svc.gitRead.Worktrees(ctx, raw)
	if err != nil {
		return "", "", "", channels.WorktreeListError(err)
	}
	b, _ := json.Marshal(out)
	var list struct {
		Worktrees []struct {
			Path   string `json:"path"`
			Branch string `json:"branch"`
		} `json:"worktrees"`
	}
	if json.Unmarshal(b, &list) != nil || len(list.Worktrees) == 0 {
		return "", "", "", fmt.Errorf("invalid worktree list")
	}
	repoRoot := list.Worktrees[0].Path
	if strings.TrimSpace(repoRoot) == "" {
		repoRoot = repoDir
	}
	shortTopic := channels.SanitizeWorktreeToken(topicID)
	token := channels.SanitizeWorktreeToken(handle)
	wtPath := filepath.Join(repoRoot, ".codebay-worktrees", shortTopic+"-"+token)
	branch := "cb/" + shortTopic + "/" + token
	for _, existing := range list.Worktrees {
		if filepath.Clean(existing.Path) == filepath.Clean(wtPath) {
			if existing.Branch != branch {
				return "", "", "", fmt.Errorf("%w: %s is checked out on %q, want %q", gitwrite.ErrPathExists, wtPath, existing.Branch, branch)
			}
			return repoRoot, wtPath, branch, nil
		}
	}
	createRaw, _ := json.Marshal(map[string]any{
		"repository_root": repoRoot,
		"path":            wtPath,
		"branch":          branch,
	})
	addedAny, err := d.svc.gitWrite.AddWorktree(ctx, createRaw)
	if err != nil {
		return "", "", "", err
	}
	addedBytes, _ := json.Marshal(addedAny)
	var added struct {
		RepositoryRoot string `json:"RepositoryRoot"`
		Path           string `json:"Path"`
		Branch         string `json:"Branch"`
	}
	_ = json.Unmarshal(addedBytes, &added)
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

func (d *daemonDriver) RemoveWorktree(ctx context.Context, remote, repoRoot, wtPath string, force bool) error {
	if strings.TrimSpace(remote) != "" {
		rb := d.getRemote()
		if rb == nil {
			return fmt.Errorf("remote host %s is offline", remote)
		}
		return rb.RemoveWorktree(ctx, remote, repoRoot, wtPath, force)
	}
	if d.svc.gitWrite == nil {
		return fmt.Errorf("git writes disabled")
	}
	planRaw, _ := json.Marshal(map[string]any{
		"repository_root": repoRoot,
		"path":            wtPath,
		"force":           force,
	})
	planAny, err := d.svc.gitWrite.PlanRemoveWorktree(ctx, planRaw)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(planAny)
	var plan struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(b, &plan); err != nil || plan.Token == "" {
		return fmt.Errorf("remove worktree plan returned empty token")
	}
	applyRaw, _ := json.Marshal(map[string]any{"token": plan.Token})
	_, err = d.svc.gitWrite.Apply(ctx, applyRaw)
	return err
}

// OnAgentEvent feeds local daemon ACP events for "chan:" sessions into the Hub.
func (d *daemonDriver) OnAgentEvent(kind string, payload any) {
	if kind == channelmcp.Event {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	var head struct {
		ID      string `json:"id"`
		Attempt string `json:"channel_attempt"`
	}
	if json.Unmarshal(raw, &head) != nil || !strings.HasPrefix(head.ID, "chan:") {
		return
	}
	chID, topicID, memID, ok := channels.ParseSessionKey(head.ID)
	if !ok {
		return
	}
	hub := d.svc.hub
	if head.Attempt != "" && !hub.IsActiveAttempt(head.ID, head.Attempt) {
		return
	}
	d.mu.Lock()
	s := d.sess[head.ID]
	if s == nil {
		s = &daemonSession{}
		d.sess[head.ID] = s
	}
	d.mu.Unlock()

	switch kind {
	case protocol.EventAgentSnapshot:
		var e acpservice.SnapshotEvent
		if json.Unmarshal(raw, &e) == nil {
			d.mu.Lock()
			s.entries = append([]acp.Entry(nil), e.Entries...)
			s.turnBase = len(s.entries)
			d.mu.Unlock()
		}
	case protocol.EventAgentEntry:
		var e acpservice.EntryEvent
		if json.Unmarshal(raw, &e) != nil {
			return
		}
		d.mu.Lock()
		for len(s.entries) <= e.Index {
			s.entries = append(s.entries, acp.Entry{})
		}
		s.entries[e.Index] = e.Entry
		if e.Entry.Kind == acp.EntryUser {
			s.turnBase = e.Index + 1
			s.turnRunning = true
		} else if e.Index >= s.turnBase && (e.Entry.Kind == acp.EntryAgent || e.Entry.Kind == acp.EntryTool) {
			s.turnRunning = true
		}
		text := channels.ExtractTurnText(s.entries, s.turnBase, false)
		var toolUpdate *channels.ToolSummary
		var planUpdate []acp.PlanItem
		var thoughtUpdate string
		if e.Entry.Kind == acp.EntryPlan && len(e.Entry.Plan) > 0 {
			planUpdate = append([]acp.PlanItem(nil), e.Entry.Plan...)
		} else if e.Index >= s.turnBase && e.Entry.Kind == acp.EntryThought {
			thoughtUpdate = strings.TrimSpace(e.Entry.Text)
		}
		if e.Index >= s.turnBase && e.Entry.Kind == acp.EntryTool && e.Entry.Tool != nil {
			tl := e.Entry.Tool
			name := strings.TrimSpace(tl.Title)
			if name == "" {
				name = tl.Kind
			}
			cmd := strings.TrimSpace(tl.Command)
			if cmd == "" && (tl.Kind == "execute" || strings.Contains(name, "\n")) {
				cmd = name
			}
			out := tl.Output
			if len(out) > 32*1024 {
				out = out[len(out)-32*1024:]
			}
			phaseIdx, phaseText, saved := channels.ExtractToolPhaseDetails(s.entries, s.turnBase, e.Index)
			toolUpdate = &channels.ToolSummary{
				CallID: tl.ID, Name: name, Kind: tl.Kind, Status: tl.Status,
				Detail: cmd, Command: cmd, Output: out,
				SavedTokens: saved, PhaseIdx: phaseIdx, Phase: phaseText,
				StartedMs: tl.StartedMs, EndedMs: tl.EndedMs,
			}
		}
		d.mu.Unlock()
		if len(planUpdate) > 0 {
			hub.OnPlanUpdate(chID, topicID, memID, planUpdate)
		}
		if thoughtUpdate != "" {
			hub.OnThoughtUpdate(chID, topicID, memID, thoughtUpdate)
		}
		if toolUpdate != nil {
			hub.OnToolUpdate(chID, topicID, memID, *toolUpdate)
			hub.OnStreamText(chID, topicID, memID, text, true)
		} else if e.Entry.Kind == acp.EntryAgent && text != "" {
			hub.OnStreamText(chID, topicID, memID, text, true)
		}
	case protocol.EventAgentAppend:
		var e acpservice.AppendEvent
		if json.Unmarshal(raw, &e) != nil {
			return
		}
		d.mu.Lock()
		if e.Index >= 0 && e.Index < len(s.entries) {
			s.entries[e.Index].Text += e.Text
		}
		isAgent := e.Index >= s.turnBase && e.Index < len(s.entries) && s.entries[e.Index].Kind == acp.EntryAgent
		isThought := e.Index >= s.turnBase && e.Index < len(s.entries) && s.entries[e.Index].Kind == acp.EntryThought
		var text, thought string
		if isAgent {
			text = channels.ExtractTurnText(s.entries, s.turnBase, false)
		}
		if isThought {
			thought = strings.TrimSpace(s.entries[e.Index].Text)
		}
		d.mu.Unlock()
		if isThought && thought != "" {
			hub.OnThoughtUpdate(chID, topicID, memID, thought)
		}
		if isAgent {
			hub.OnStreamText(chID, topicID, memID, text, true)
		}
	case protocol.EventAgentMeta:
		var e acpservice.MetaEvent
		if json.Unmarshal(raw, &e) == nil && e.MCPAttached != nil {
			hub.SetMemberMCPAttached(chID, topicID, memID, *e.MCPAttached)
		}
	case protocol.EventAgentPolicy:
		if d.svc.broadcast != nil {
			d.svc.broadcast(protocol.EventChannelPolicy, payload)
		}
	case protocol.EventAgentRequest, protocol.EventAgentElicit:
		if tool, valid := channelInputTool(kind, raw); valid {
			hub.OnInputUpdate(chID, topicID, memID, head.Attempt, tool, false)
		}
		hub.OnMemberNeedsInput(chID, topicID, memID, true)
		if d.svc.feishu != nil {
			d.svc.feishu.Notify(topicID)
		}
		if d.svc.broadcast != nil {
			d.svc.broadcast(protocol.EventChannelApproval, payload)
		}
	case protocol.EventChannelInputClosed:
		if tool, valid := channelInputTool(kind, raw); valid {
			hub.OnInputUpdate(chID, topicID, memID, head.Attempt, tool, true)
		}
		if d.svc.feishu != nil {
			d.svc.feishu.Notify(topicID)
		}
		if d.svc.broadcast != nil {
			d.svc.broadcast(protocol.EventChannelInputClosed, payload)
		}
	case protocol.EventAgentStatus:
		var e acpservice.StatusEvent
		if json.Unmarshal(raw, &e) != nil {
			return
		}
		if e.SessionID != "" {
			if err := hub.OnSessionIDWithEngine(chID, topicID, memID, e.SessionID, e.ContextEngine); err != nil {
				msg := fmt.Sprintf("persist session context engine: %v", err)
				d.mu.Lock()
				attempt := s.attempt
				d.mu.Unlock()
				hub.FailAttempt(chID, topicID, memID, attempt, msg)
				return
			}
		}
		switch e.Status {
		case acpservice.StatusRunning, acpservice.StatusNeedsInput:
			d.mu.Lock()
			wasNeeds := s.lastStatus == acpservice.StatusNeedsInput
			s.lastStatus = e.Status
			s.turnRunning = true
			d.mu.Unlock()
			if e.Status == acpservice.StatusRunning && wasNeeds {
				hub.OnMemberNeedsInput(chID, topicID, memID, false)
			}
		case acpservice.StatusReady:
			d.mu.Lock()
			prev := s.lastStatus
			s.lastStatus = e.Status
			wasRunning := s.turnRunning || prev == acpservice.StatusRunning || prev == acpservice.StatusNeedsInput
			if !wasRunning {
				d.mu.Unlock()
				return
			}
			s.turnRunning = false
			finalText := channels.ExtractTurnText(s.entries, s.turnBase, true)
			var tokens uint64
			var cost *acp.Cost
			for i := max(0, s.turnBase); i < len(s.entries); i++ {
				if en := s.entries[i]; en.Kind == acp.EntryAgent && (en.Tokens > 0 || en.Cost != nil) {
					tokens, cost = en.Tokens, en.Cost
				}
			}
			turnErr := strings.TrimSpace(e.Error)
			if turnErr == "" {
				for i := max(0, s.turnBase); i < len(s.entries); i++ {
					if entry := s.entries[i]; entry.Kind == acp.EntryError && strings.TrimSpace(entry.Text) != "" {
						turnErr = strings.TrimSpace(turnErr + "\n" + entry.Text)
					}
				}
			}
			d.mu.Unlock()
			hub.RecordTurnContext(head.ID, head.Attempt, e.Context)
			if turnErr != "" {
				hub.FailAttempt(chID, topicID, memID, head.Attempt, turnErr)
			} else {
				hub.CompleteAttempt(context.Background(), chID, topicID, memID, head.Attempt, finalText, tokens, cost)
			}
		case acpservice.StatusFailed:
			errMsg := e.Error
			if errMsg == "" {
				errMsg = "member session failed"
			}
			d.mu.Lock()
			s.lastStatus = e.Status
			s.turnRunning = false
			d.mu.Unlock()
			hub.FailAttempt(chID, topicID, memID, head.Attempt, errMsg)
		}
	case protocol.EventAgentExit:
		var e acpservice.ExitEvent
		if json.Unmarshal(raw, &e) != nil {
			return
		}
		errMsg := strings.TrimSpace(e.Error)
		if errMsg == "" {
			errMsg = fmt.Sprintf("process exited (%d)", e.Code)
		}
		d.mu.Lock()
		s.lastStatus = acpservice.StatusClosed
		s.turnRunning = false
		d.mu.Unlock()
		hub.FailAttempt(chID, topicID, memID, head.Attempt, errMsg)
	}
}

func agentSettingsFromValues(values map[string]any, kind string) launch.Settings {
	var out launch.Settings
	if values == nil {
		return out
	}
	agentsMap, _ := values["agents"].(map[string]any)
	if agentsMap == nil {
		return out
	}
	entry, _ := agentsMap[kind].(map[string]any)
	if entry == nil {
		return out
	}
	if v, ok := entry["executablePath"].(string); ok {
		out.ExecutablePath = v
	}
	if v, ok := entry["sessionsDirectoryOverride"].(string); ok {
		out.SessionsRoot = v
	}
	if raw, ok := entry["extraArguments"].([]any); ok {
		for _, item := range raw {
			if s, ok := item.(string); ok && s != "" {
				out.ExtraArguments = append(out.ExtraArguments, s)
			}
		}
	}
	return out
}

var (
	_ *gitapi.Service
	_ *gitwriteapi.Service
	_ *settings.Store
)

func (d *daemonDriver) Capture(ctx context.Context, remote, dir string) string {
	if strings.TrimSpace(remote) != "" {
		if rb, ok := d.getRemote().(RemoteSnapshotBridge); ok && rb != nil {
			return rb.CaptureSnapshot(ctx, remote, dir)
		}
		return ""
	}
	return snapshot.CaptureBestEffort(ctx, dir)
}

func (d *daemonDriver) Revert(ctx context.Context, remote, dir, treeHash string) (string, error) {
	if strings.TrimSpace(remote) != "" {
		rb, ok := d.getRemote().(RemoteSnapshotBridge)
		if !ok || rb == nil {
			return "", fmt.Errorf("remote host %s snapshot bridge is unavailable", remote)
		}
		return rb.RevertSnapshot(ctx, remote, dir, treeHash)
	}
	res, err := snapshot.Revert(ctx, dir, treeHash)
	if err != nil {
		return "", err
	}
	return res.UndoTree, nil
}

func (d *daemonDriver) Diff(ctx context.Context, remote, dir, fromTree, toTree string) (string, error) {
	if strings.TrimSpace(remote) != "" {
		rb, ok := d.getRemote().(RemoteSnapshotBridge)
		if !ok || rb == nil {
			return "", fmt.Errorf("remote host %s snapshot bridge is unavailable", remote)
		}
		return rb.DiffSnapshot(ctx, remote, dir, fromTree, toTree)
	}
	return snapshot.Diff(ctx, dir, fromTree, toTree)
}

// RemoteAuditBridge leaves baseline content on its execution host.
type RemoteAuditBridge interface {
	BeginWorkspaceAudit(context.Context, string, string, string) (string, error)
	FinishWorkspaceAudit(context.Context, string, string, string) (snapshot.AuditResult, error)
	DiscardWorkspaceAudit(context.Context, string, string)
}

func (d *daemonDriver) BeginWorkspaceAudit(ctx context.Context, remote, dir, tree string) (string, error) {
	if remote != "" {
		if rb, ok := d.getRemote().(RemoteAuditBridge); ok {
			return rb.BeginWorkspaceAudit(ctx, remote, dir, tree)
		}
		return "", fmt.Errorf("remote audit unavailable")
	}
	return d.auditor.BeginTree(ctx, dir, tree)
}
func (d *daemonDriver) FinishWorkspaceAudit(ctx context.Context, remote, id, tree string) (snapshot.AuditResult, error) {
	if remote != "" {
		if rb, ok := d.getRemote().(RemoteAuditBridge); ok {
			return rb.FinishWorkspaceAudit(ctx, remote, id, tree)
		}
		return snapshot.AuditResult{}, fmt.Errorf("remote audit unavailable")
	}
	return d.auditor.FinishTree(ctx, id, tree), nil
}
func (d *daemonDriver) DiscardWorkspaceAudit(ctx context.Context, remote, id string) {
	if remote != "" {
		if rb, ok := d.getRemote().(RemoteAuditBridge); ok {
			rb.DiscardWorkspaceAudit(ctx, remote, id)
		}
		return
	}
	d.auditor.Discard(id)
}
