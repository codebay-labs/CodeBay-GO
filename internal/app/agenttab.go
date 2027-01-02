package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// agentAttachment is one file or image the composer will send with a message.
type agentAttachment struct {
	Path     string
	Name     string
	MimeType string
	Data     string // base64 payload of an image
	IsImage  bool
}

// agentPendingRequest is one approval the agent waits for.
type agentPendingRequest struct {
	ID      int64
	Request acp.PermissionRequest
}

// agentPendingElicitation is one interactive question the agent waits for.
type agentPendingElicitation struct {
	ID      int64
	Request acp.ElicitationRequest
}

// startACPSession opens a tab and asks the daemon to run the agent as an ACP
// server. prompt may be empty, for a session that starts at its composer.
func (a *App) startACPSession(p projects.Project, kind launch.Kind, directory, prompt, resume string, restore bool, atts ...agentAttachment) {
	a.startACPSessionOn(nil, p, kind, directory, prompt, resume, restore, atts...)
}

// startACPSessionOn starts a session into tab, or into a new tab when nil:
// the cover pre-starts into the blank page's own tab so sending turns that
// tab into the conversation instead of opening a second one.
func (a *App) startACPSessionOn(tab *Tab, p projects.Project, kind launch.Kind, directory, prompt, resume string, restore bool, atts ...agentAttachment) {
	coverPreStart := tab != nil && prompt == "" && resume == "" && !restore
	setCoverErr := func(msg string) {
		if coverPreStart {
			a.coverError = msg
			a.coverFails = 3
			a.coverStartedAt = time.Time{}
		}
		a.err = msg
	}
	if a.machineUnavailable(p.Remote) {
		setCoverErr(t("机器已停用或移除。", "Machine is disabled or removed."))
		return
	}
	var client *agentClient
	var backend *remoteBackend
	if p.Remote != "" {
		b := a.remoteBackendFor(p.Remote)
		if b == nil {
			// First connect takes ssh round trips; bootstrap off the view and
			// retry once the tunnel is up.
			go func() {
				if _, err := a.ensureRemoteBackend(p.Remote); err != nil {
					a.post(func() { setCoverErr(err.Error()) })
					return
				}
				a.post(func() { a.startACPSessionOn(tab, p, kind, directory, prompt, resume, restore, atts...) })
			}()
			return
		}
		client = b.agent
		backend = b
	} else {
		client = a.agentRPC
	}
	if client == nil {
		a.err = t("ACP 模式需要后台服务，当前没有连上。", "ACP mode needs the background service, which is not running.")
		return
	}
	agent, err := launch.Builtin(kind)
	if err != nil {
		setCoverErr(err.Error())
		return
	}
	if !a.agentEnabledFor(p, string(kind)) {
		setCoverErr(agent.Name + t(" 没有启用，去设置里打开它。", " is not enabled; turn it on in Settings."))
		return
	}
	settings := a.agentSettingsFor(p, string(kind))
	if directory == "" {
		directory = p.Path
	}
	req := a.launchRequest(agent, p, directory)
	// A remote ACP command is assembled by the server, on its own PATH.
	var argv []string
	var localEnv []string
	if p.Remote == "" {
		argv, err = agent.ACPCommand(settings)
		if err != nil {
			setCoverErr(err.Error())
			return
		}
		localEnv = a.proxyEnvironment()
	}
	adapterCwd := directory
	title := fallback(resume, prompt, agent.Name)
	// A reopened session matches the rail row the user clicked, not agent·id.
	if name := scannedTitle(a.sessionsOf(p.ID), resume); name != "" {
		title = name
	}
	if resume != "" && !restore {
		a.forgetClosedResume(resume)
	}
	if tab == nil {
		tab = a.runs.OpenAgent(p.ID, directory, string(kind), agent.Name, title)
		a.setActiveRun(tab.ID)
		a.activeProject = p.ID
	} else {
		// Keep input composed while the daemon was becoming ready.
		if !tab.IsAgent() && tab.ID == a.activeTab {
			tab.agentDraft += a.draft
			tab.agentAttachments = append(tab.agentAttachments, a.draftImages...)
			tab.agentPasted = append(tab.agentPasted, a.draftPasted...)
			a.agentAddFiles(tab, a.draftAttachments)
			a.draft, a.draftAttachments, a.draftImages, a.draftPasted = "", nil, nil, nil
		}
		a.runs.AttachCover(tab, string(kind), agent.Name)
		tab.WorkspacePath = directory
		if coverPreStart {
			a.coverStartedAt = time.Now()
			a.coverError = ""
		}
	}
	tab.remote = p.Remote
	tab.agentSession = resume
	if resume != "" {
		tab.SessionID = resume
	}
	tab.restore = restore
	a.err = ""

	// Resolve the initial permission mode to apply before the first prompt:
	// explicit cover picks take precedence over the persisted agent preference.
	initialPerm := a.resolveInitialPermission(tab, p.Remote, string(kind))
	if initialPerm != nil && initialPerm.Kind == "auto_approve" {
		tab.agentAutoApprove = initialPerm.Enabled
	}
	initialModel, initialThought := resolveInitialModelAndThought(tab)

	id := tab.ID
	go func() {
		if p.Remote != "" {
			resolved, err := a.resolveRemoteACP(backend, req)
			if err != nil {
				a.post(func() { a.failAgentTab(tab, err.Error()) })
				return
			}
			argv = resolved
		}
		var out map[string]any
		params := map[string]any{
			"id":           id,
			"project_id":   p.ID,
			"agent":        string(kind),
			"cwd":          adapterCwd,
			"argv":         argv,
			"title":        title,
			"prompt":       prompt,
			"attachments":  agentAttachmentMaps(atts),
			"resume":       resume,
			"restore":      restore,
			"auto_approve": tab.agentAutoApprove,
			"version":      "1",
		}
		if initialPerm != nil {
			params["initial_permission"] = initialPerm
		}
		if initialModel != "" {
			params["model"] = initialModel
		}
		if initialThought != "" {
			params["thought_level"] = initialThought
		}
		if p.Remote == "" {
			params["env"] = localEnv
		}
		err := client.callRPC(protocol.MethodAgentStart, params, &out)
		if err != nil {
			a.post(func() { a.failAgentTab(tab, err.Error()) })
		}
	}()
}

// resolveInitialPermission extracts any cover-selected permission mode (clearing
// it from pendingConfig so StatusReady will not re-send it), falling back to
// the persisted permission preference for (remote, kind).
func (a *App) resolveInitialPermission(tab *Tab, remote, kind string) *acpservice.PendingPermission {
	if tab != nil && len(tab.pendingConfig) > 0 {
		for id, val := range tab.pendingConfig {
			if perm, ok := permissionFromConfig(tab, id, val); ok {
				delete(tab.pendingConfig, id)
				return &perm
			}
		}
	}
	if pref, ok := a.loadPermissionPref(remote, kind); ok {
		return pref
	}
	return nil
}

func permissionFromConfig(tab *Tab, configID, value string) (acpservice.PendingPermission, bool) {
	if tab != nil {
		for _, opt := range tab.agentConfig {
			if opt.ID == configID {
				if opt.Category == "mode" || opt.ID == "mode" {
					return acpservice.PendingPermission{Kind: "config", ConfigID: configID, Value: value}, true
				}
				return acpservice.PendingPermission{}, false
			}
		}
		if configID == "mode" && len(tab.agentModes) > 0 {
			return acpservice.PendingPermission{Kind: "mode", Value: value}, true
		}
	}
	if configID == "mode" {
		return acpservice.PendingPermission{Kind: "config", ConfigID: "mode", Value: value}, true
	}
	return acpservice.PendingPermission{}, false
}

// resolveInitialModelAndThought extracts cover-selected model and thinking
// level picks from pendingConfig so agent.start applies them directly.
func resolveInitialModelAndThought(tab *Tab) (model, thought string) {
	if tab == nil || len(tab.pendingConfig) == 0 {
		return "", ""
	}
	for id, val := range tab.pendingConfig {
		if val == "" {
			continue
		}
		cat := ""
		for _, opt := range tab.agentConfig {
			if opt.ID == id {
				cat = opt.Category
				break
			}
		}
		switch {
		case cat == "model" || id == "model":
			model = val
			delete(tab.pendingConfig, id)
		case cat == "thought_level" || id == "thought_level" || id == "effort":
			thought = val
			delete(tab.pendingConfig, id)
		}
	}
	return model, thought
}

// isCoverConfigError reports whether a cover startup error is clearly a
// configuration, auth, or installation problem that should not be silently
// retried three times.
func isCoverConfigError(msg string) bool {
	lower := strings.ToLower(msg)
	for _, kw := range []string{
		"authentication required",
		"(-32000)",
		"not logged in",
		"unauthorized",
		"api key",
		"api_key",
		"executable file not found",
		"command not found",
		"not enabled",
		"没有启用",
		"no such file",
		"not configured",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// failAgentTab marks a session failed; a launch-time restore that cannot
// reopen closes its tab instead of leaving an empty shell behind.
func (a *App) failAgentTab(tab *Tab, message string) {
	if tab.cover && !tab.restore {
		// A refused pre-start leaves the blank page blank, not an error card,
		// but says why and leaves room for a retry instead of sticking forever.
		// The daemon may still hold the session (a pipe died mid-handshake, or
		// sleep killed the tunnel): close it or the retry answers busy. The
		// retry waits for the ack, not just the send.
		a.closeCoverSession(tab)
		a.coverStartedAt = time.Time{}
		if isCoverConfigError(message) {
			a.coverFails = 3
		} else {
			a.coverFails++
		}
		if a.coverFails >= 3 {
			a.err = message // transient refusals heal silently; say why only when stuck
			a.coverError = message
		}
		a.runs.RevertBlank(tab)
		return
	}
	tab.agentStatus = acpservice.StatusFailed
	tab.agentError = message
	if tab.restore {
		a.closeTab(tab.ID)
	}
}

// rememberClosedResume keeps a tombstone for a conversation the user closed, so
// a restore (here or in a later launch) cannot bring it back unasked. Opening
// it again from the rail forgets the tombstone.
func (a *App) rememberClosedResume(id string) {
	if id == "" || slices.Contains(a.closedResumes, id) {
		return
	}
	a.closedResumes = append(a.closedResumes, id)
	if len(a.closedResumes) > 200 {
		a.closedResumes = a.closedResumes[len(a.closedResumes)-200:]
	}
}

func (a *App) forgetClosedResume(id string) {
	for i, old := range a.closedResumes {
		if old == id {
			a.closedResumes = append(a.closedResumes[:i], a.closedResumes[i+1:]...)
			return
		}
	}
}

// agentSend sends the composer's text and attachments as one turn.
// agentAttachmentMaps is the wire form of composer attachments, shared by a
// launch's first prompt and every later send.
func agentAttachmentMaps(atts []agentAttachment) []map[string]any {
	out := make([]map[string]any, 0, len(atts))
	for _, att := range atts {
		m := map[string]any{"name": att.Name}
		if att.IsImage {
			m["mime_type"] = att.MimeType
			m["data"] = att.Data
		} else {
			m["path"] = att.Path
		}
		out = append(out, m)
	}
	return out
}

// agentSetNote flashes a short feedback pill under the active conversation's
// composer so copy/queue/revert confirmations are always visible on screen.
func (a *App) agentSetNote(tab *Tab, msg string) {
	a.status = msg
	if tab != nil {
		tab.agentStatusNote = msg
		tab.agentStatusNoteAt = time.Now()
	}
}

func (a *App) takeComposerMessage(tab *Tab) (string, []agentAttachment, bool) {
	text := strings.TrimSpace(tab.agentDraft)
	if tab.agentSlashCmd != "" {
		text = strings.TrimSpace("/" + tab.agentSlashCmd + " " + text)
	}
	text = pastedPrompt(text, tab.agentPasted)
	if text == "" && len(tab.agentAttachments) == 0 {
		return "", nil, false
	}
	if text != "" {
		if n := len(tab.agentPromptHistory); n == 0 || tab.agentPromptHistory[n-1] != text {
			tab.agentPromptHistory = append(tab.agentPromptHistory, text)
			if len(tab.agentPromptHistory) > 50 {
				tab.agentPromptHistory = tab.agentPromptHistory[len(tab.agentPromptHistory)-50:]
			}
		}
		tab.agentHistoryIdx = len(tab.agentPromptHistory)
	}
	atts := append([]agentAttachment(nil), tab.agentAttachments...)
	tab.agentDraft = ""
	tab.agentAttachments = nil
	tab.agentPasted = nil
	tab.agentSlashCmd = ""
	tab.agentNextHint = ""
	tab.agentDismissedNextHint = ""
	return text, atts, true
}

func (a *App) agentSend(tab *Tab) {
	if tab == nil || a.agentClientFor(tab) == nil {
		return
	}
	if tab.agentStatus == acpservice.StatusDormant {
		text, atts, ok := a.takeComposerMessage(tab)
		if !ok {
			return
		}
		a.agentWakeDormant(tab, text, atts)
		return
	}
	if tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusNeedsInput {
		a.agentQueueAdd(tab)
		return
	}
	text, atts, ok := a.takeComposerMessage(tab)
	if !ok {
		return
	}
	attachments := agentAttachmentMaps(atts)
	client := a.agentClientFor(tab)
	id := tab.ID
	go func() {
		var out map[string]any
		if err := client.callRPC(protocol.MethodAgentPrompt, map[string]any{
			"id": id, "text": text, "attachments": attachments,
		}, &out); err != nil {
			a.post(func() { a.err = err.Error() })
		}
	}()
}

type agentQueueResult struct {
	ID      string                    `json:"id"`
	Started bool                      `json:"started"`
	Items   []acpservice.QueuedPrompt `json:"items"`
}

// agentQueueAdd appends the composer's message to the session's follow-up queue
// so it runs automatically once the current turn finishes.
func (a *App) agentQueueAdd(tab *Tab) {
	if tab == nil || a.agentClientFor(tab) == nil {
		return
	}
	text, atts, ok := a.takeComposerMessage(tab)
	if !ok {
		return
	}
	attachments := agentAttachmentMaps(atts)
	client := a.agentClientFor(tab)
	id := tab.ID
	go func() {
		var out agentQueueResult
		if err := client.callRPC(protocol.MethodAgentQueue, map[string]any{
			"id": id, "action": "add", "text": text, "attachments": attachments,
		}, &out); err != nil {
			a.post(func() { a.err = err.Error() })
			return
		}
		if !out.Started {
			items := out.Items
			a.post(func() {
				if t := a.runs.Get(id); t != nil {
					t.agentQueue = items
				}
			})
		}
	}()
}

// agentSteer interrupts the active turn and immediately sends the composer's
// message, keeping whatever the agent already produced.
func (a *App) agentSteer(tab *Tab) {
	if tab == nil || a.agentClientFor(tab) == nil {
		return
	}
	if tab.agentStatus != acpservice.StatusRunning && tab.agentStatus != acpservice.StatusNeedsInput {
		a.agentSend(tab)
		return
	}
	text, atts, ok := a.takeComposerMessage(tab)
	if !ok {
		return
	}
	attachments := agentAttachmentMaps(atts)
	client := a.agentClientFor(tab)
	id := tab.ID
	a.agentSetNote(tab, t("正在打断当前轮次并发送…", "Interrupting current turn to steer…"))
	go func() {
		var out map[string]any
		if err := client.callRPC(protocol.MethodAgentSteer, map[string]any{
			"id": id, "text": text, "attachments": attachments,
		}, &out); err != nil {
			a.post(func() { a.err = err.Error() })
		}
	}()
}

func (a *App) agentQueueRemove(tab *Tab, itemID int64) {
	if tab == nil {
		return
	}
	// Optimistically drop the row so the queue tray responds immediately.
	for i, it := range tab.agentQueue {
		if it.ID == itemID {
			tab.agentQueue = append(append([]acpservice.QueuedPrompt(nil), tab.agentQueue[:i]...), tab.agentQueue[i+1:]...)
			break
		}
	}
	client := a.agentClientFor(tab)
	if client == nil {
		return
	}
	id := tab.ID
	go func() {
		var out agentQueueResult
		if err := client.callRPC(protocol.MethodAgentQueue, map[string]any{
			"id": id, "action": "remove", "item_id": itemID,
		}, &out); err == nil {
			items := out.Items
			a.post(func() {
				if t := a.runs.Get(id); t != nil {
					t.agentQueue = items
				}
			})
		}
	}()
}

// agentQueueClear removes every pending follow-up from the session's queue.
func (a *App) agentQueueClear(tab *Tab) {
	if tab == nil {
		return
	}
	tab.agentQueue = nil
	client := a.agentClientFor(tab)
	if client == nil {
		return
	}
	id := tab.ID
	go func() {
		var out agentQueueResult
		if err := client.callRPC(protocol.MethodAgentQueue, map[string]any{
			"id": id, "action": "clear",
		}, &out); err == nil {
			items := out.Items
			a.post(func() {
				if t := a.runs.Get(id); t != nil {
					t.agentQueue = items
				}
			})
		}
	}()
}

func (a *App) agentQueuePromote(tab *Tab, itemID int64) {
	if tab == nil || a.agentClientFor(tab) == nil {
		return
	}
	for i, it := range tab.agentQueue {
		if it.ID == itemID {
			tab.agentQueue = append(append([]acpservice.QueuedPrompt(nil), tab.agentQueue[:i]...), tab.agentQueue[i+1:]...)
			break
		}
	}
	client := a.agentClientFor(tab)
	id := tab.ID
	go func() {
		if err := client.callRPC(protocol.MethodAgentQueue, map[string]any{
			"id": id, "action": "promote", "item_id": itemID,
		}, nil); err != nil {
			a.post(func() { a.err = err.Error() })
		}
	}()
}

// agentQueueEdit pulls a queued item (text and attachments) back into the
// composer for editing and removes it from the queue.
func (a *App) agentQueueEdit(tab *Tab, item acpservice.QueuedPrompt) {
	if tab == nil {
		return
	}
	if strings.TrimSpace(tab.agentDraft) != "" {
		tab.agentDraft = item.Text + "\n" + tab.agentDraft
	} else {
		tab.agentDraft = item.Text
	}
	for _, att := range item.Attachments {
		tab.agentAttachments = append(tab.agentAttachments, agentAttachment{
			Path:     att.Path,
			Name:     att.Name,
			MimeType: att.MimeType,
			Data:     att.Data,
			IsImage:  att.Data != "",
		})
	}
	tab.agentRefocus = true
	a.agentQueueRemove(tab, item.ID)
}

// agentElicitAnswer answers or declines the pending elicitation request.
func (a *App) agentElicitAnswer(tab *Tab, action string, content map[string]any) {
	if tab == nil || tab.agentElicit == nil || a.agentClientFor(tab) == nil {
		return
	}
	elicit := tab.agentElicit
	tab.agentElicit = nil
	tab.agentElicitDraft = nil
	client := a.agentClientFor(tab)
	id := tab.ID
	go func() {
		err := client.callRPC(protocol.MethodAgentElicit, map[string]any{
			"id": id, "request_id": elicit.ID, "action": action, "content": content,
		}, nil)
		receipt := acpservice.ElicitationInputClosed(id, "", elicit.ID, elicit.Request, acp.ElicitationAnswer{Action: action, Content: content})
		a.post(func() {
			if err != nil {
				a.err = err.Error()
			} else {
				a.finishInputNotice(noticeTarget{kind: noticeInput, tab: id, request: elicit.ID, question: true}, receipt)
			}
			a.refreshModel()
		})
	}()
}

// agentRetryPrompt resends a specific user prompt (or the last user turn).
func (a *App) agentRetryPrompt(tab *Tab, prompt string) {
	if tab == nil || strings.TrimSpace(prompt) == "" {
		return
	}
	if tab.agentStatus == acpservice.StatusFailed || tab.agentStatus == acpservice.StatusClosed || tab.agentStatus == acpservice.StatusDormant {
		a.agentRestartWithPrompt(tab, prompt)
		return
	}
	tab.agentDraft = prompt
	a.agentSend(tab)
}

// agentLastUserPrompt finds the most recent user prompt in the tab's timeline.
func agentLastUserPrompt(tab *Tab) string {
	if tab == nil {
		return ""
	}
	for i := len(tab.agentEntries) - 1; i >= 0; i-- {
		if tab.agentEntries[i].Kind == acp.EntryUser && strings.TrimSpace(tab.agentEntries[i].Text) != "" {
			return tab.agentEntries[i].Text
		}
	}
	return ""
}

// agentWakeDormant spawns the ACP child process on demand for a restored
// snapshot tab, resuming its provider session and optionally sending a prompt.
func (a *App) agentWakeDormant(tab *Tab, prompt string, atts []agentAttachment) {
	if tab == nil {
		return
	}
	project, ok := a.project(tab.ProjectID)
	if !ok {
		return
	}
	dir := tab.WorkspacePath
	if dir == "" {
		dir = project.Path
	}
	tab.agentStatus = acpservice.StatusStarting
	tab.agentError = ""
	a.startACPSessionOn(tab, project, launch.Kind(tab.AgentKind), dir, prompt, tab.agentSession, false, atts...)
	tab.cover = false
}

// agentRestartSession restarts a failed or exited ACP session in place,
// resuming its provider session id when available.
func (a *App) agentRestartSession(tab *Tab) {
	a.agentRestartWithPrompt(tab, "")
}

func (a *App) agentRestartWithPrompt(tab *Tab, prompt string) {
	if tab == nil {
		return
	}
	project, ok := a.project(tab.ProjectID)
	if !ok {
		return
	}
	dir := tab.WorkspacePath
	if dir == "" {
		dir = project.Path
	}
	client := a.agentClientFor(tab)
	id := tab.ID
	resume := tab.agentSession
	tab.agentStatus = acpservice.StatusStarting
	tab.agentError = ""
	tab.agentRequest = nil
	tab.agentElicit = nil
	go func() {
		if client != nil {
			_ = client.callRPC(protocol.MethodAgentClose, map[string]any{"id": id}, nil)
		}
		a.post(func() {
			a.startACPSessionOn(tab, project, launch.Kind(tab.AgentKind), dir, prompt, resume, false)
			tab.cover = false
		})
	}()
}

// agentRevertCheckpoint rolls the workspace back to the snapshot taken before a
// turn began.
func (a *App) agentRevertCheckpoint(tab *Tab, checkpoint string) {
	if tab == nil || checkpoint == "" || a.agentClientFor(tab) == nil {
		return
	}
	client := a.agentClientFor(tab)
	id := tab.ID
	a.agentSetNote(tab, t("正在回滚到此轮之前…", "Reverting to checkpoint…"))
	go func() {
		var out map[string]any
		err := client.callRPC(protocol.MethodAgentRevert, map[string]any{
			"id": id, "checkpoint": checkpoint,
		}, &out)
		a.post(func() {
			if err != nil {
				a.err = err.Error()
				return
			}
			a.agentSetNote(tab, t("工作区已回滚到此轮之前", "Worktree reverted to checkpoint"))
			if p, ok := a.project(tab.ProjectID); ok {
				a.refreshPanels(p)
			}
		})
	}()
}

// agentOpenTurnDiff loads the unified diff since a turn's checkpoint into a
// modal preview so the user can inspect any past turn's exact delta.
func (a *App) agentOpenTurnDiff(tab *Tab, checkpoint, title string) {
	if tab == nil || checkpoint == "" || a.agentClientFor(tab) == nil {
		return
	}
	client := a.agentClientFor(tab)
	id := tab.ID
	tab.agentTurnDiffTitle = title
	tab.agentTurnDiffPatch = t("正在计算本轮差异…", "Computing turn diff…")
	tab.agentTurnDiffOpen = true
	go func() {
		var out struct {
			Patch string `json:"patch"`
		}
		err := client.callRPC(protocol.MethodAgentTurnDiff, map[string]any{
			"id": id, "checkpoint": checkpoint,
		}, &out)
		a.post(func() {
			if err != nil {
				tab.agentTurnDiffPatch = t("读取差异失败：", "Failed to compute diff: ") + err.Error()
				return
			}
			if strings.TrimSpace(out.Patch) == "" {
				tab.agentTurnDiffPatch = t("自此轮快照以来工作区无改动。", "No changes since this checkpoint.")
				return
			}
			tab.agentTurnDiffPatch = out.Patch
		})
	}()
}

// agentOpenSplitDiff opens one changed file side-by-side beside the active ACP
// conversation so the user can review code and steer the agent simultaneously.
func (a *App) agentOpenSplitDiff(tab *Tab, path, area string) {
	a.agentOpenSplitDiffWithPatch(tab, path, area, "")
}

// agentOpenSplitDiffWithPatch opens a file in the split diff dock face, falling
// back to the ACP tool diff patch (from patchText or the tab's timeline) when
// the file lives outside the Git repository or git diff has no patch for it.
func (a *App) agentOpenSplitDiffWithPatch(tab *Tab, path, area, patchText string) {
	if tab == nil {
		return
	}
	project, ok := a.project(tab.ProjectID)
	if !ok {
		return
	}
	path = strings.TrimPrefix(path, "file://")
	if a.mode() == workspace.Code {
		a.jumpToMode(workspace.Git, "")
		a.agentOpenGitDiffTab(tab, path, area)
		return
	}
	fallback := protocol.GitFileChange{Path: path, Kind: protocol.GitChangeModified, Area: protocol.GitAreaUnstaged}
	switch area {
	case "staged":
		fallback.Area = protocol.GitAreaStaged
	case "untracked":
		fallback.Area = protocol.GitAreaUntracked
		fallback.Kind = protocol.GitChangeAdded
	case "conflicted":
		fallback.Area = protocol.GitAreaConflicted
	}
	// The inspector renders inside the right dock; expand the dock whenever it
	// is collapsed (including after the user manually collapsed it while a diff
	// or file was already selected) and remember to collapse it on close.
	if a.dockCollapsed {
		tab.agentSplitHadDock = true
		a.dockCollapsed = false
	}
	tab.agentInspectorMode = agentInspectorDiff
	tab.agentSplitDiffPath = path
	tab.agentSplitDiffArea = area
	tab.agentSplitDiff = nil
	tab.agentSplitDiffState = nil
	tab.agentSplitDiffErr = ""
	tab.agentSplitDiffBusy = true
	if tab.agentSplitDiffWidth <= 0 {
		tab.agentSplitDiffWidth = 460
	}
	toolPatch := parseToolDiffPatch(path, patchText)
	if toolPatch == nil {
		toolPatch = agentToolPatchFor(tab, path)
	}
	dir := tab.WorkspacePath
	if dir == "" {
		dir = project.Path
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		gateway := a.gitForProject(project)
		root, rootErr := gateway.RepositoryRoot(ctx, dir)
		repoOK := rootErr == nil && root != ""
		if !repoOK {
			root = dir
		}
		rel, external := agentRepoRelPath(root, path)
		if !repoOK || external {
			a.post(func() {
				if tab.agentSplitDiffPath != path {
					return
				}
				tab.agentSplitDiffBusy = false
				if toolPatch != nil {
					tab.agentSplitDiff = toolPatch
					tab.agentSplitDiffState = nil
					return
				}
				tab.agentSplitDiffErr = t("该文件位于当前 Git 仓库外，没有可用的仓库 Diff。", "This file is outside the current Git repository and has no Git diff.")
			})
			return
		}
		change := protocol.GitFileChange{Path: rel, Kind: fallback.Kind, Area: fallback.Area}
		if status, e := gateway.ReadStatus(ctx, dir); e == nil {
			for _, c := range status.Changes {
				if c.Path == rel {
					change = c
					break
				}
			}
		}
		patch, err := gateway.FilePatchWith(ctx, dir, change, protocol.GitFilePatchOptions{
			IgnoreWhitespace: a.wbIgnoreWhitespace(),
		})
		a.post(func() {
			if tab.agentSplitDiffPath != path {
				return
			}
			tab.agentSplitDiffBusy = false
			if err != nil || patch.HasNoTextualChanges() {
				if toolPatch != nil {
					tab.agentSplitDiff = toolPatch
					tab.agentSplitDiffState = nil
					return
				}
				if err != nil {
					tab.agentSplitDiffErr = err.Error()
					return
				}
			}
			tab.agentSplitDiffPath = rel
			tab.agentSplitDiff = &patch
			tab.agentSplitDiffState = nil
		})
	}()
}

// agentRepoRelPath checks whether path lies inside root, resolving symlinks
// when needed (e.g. macOS /var -> /private/var).
func agentRepoRelPath(root, path string) (string, bool) {
	rel, external := agentRelPath(root, path)
	if !external || !filepath.IsAbs(path) {
		return rel, external
	}
	realRoot, err1 := filepath.EvalSymlinks(root)
	realDir, err2 := filepath.EvalSymlinks(filepath.Dir(path))
	if err1 == nil && err2 == nil {
		return agentRelPath(realRoot, filepath.Join(realDir, filepath.Base(path)))
	}
	return rel, true
}

// agentToolPatchFor looks up the most recent ACP inline diff patch recorded on
// tab for path.
func agentToolPatchFor(tab *Tab, path string) *protocol.GitDiffPatch {
	if tab == nil || path == "" {
		return nil
	}
	cleanTarget := filepath.Clean(strings.TrimPrefix(path, "file://"))
	for i := len(tab.agentEntries) - 1; i >= 0; i-- {
		t := tab.agentEntries[i].Tool
		if t == nil {
			continue
		}
		for j := len(t.Diffs) - 1; j >= 0; j-- {
			d := t.Diffs[j]
			if d.Patch == "" {
				continue
			}
			dp := filepath.Clean(strings.TrimPrefix(d.Path, "file://"))
			if dp == cleanTarget || strings.HasSuffix(dp, "/"+cleanTarget) || strings.HasSuffix(cleanTarget, "/"+dp) {
				if p := parseToolDiffPatch(path, d.Patch); p != nil {
					return p
				}
			}
		}
	}
	return nil
}

// parseToolDiffPatch turns a unified diff string emitted by ACP tool folding
// into a protocol.GitDiffPatch, repairing truncated hunk counts so 200+ line inline
// diffs still render in the diff viewer.
func parseToolDiffPatch(path, patchText string) *protocol.GitDiffPatch {
	patchText = strings.TrimSpace(patchText)
	if patchText == "" {
		return nil
	}
	p := protocol.ParseGitUnified(path, patchText)
	if !p.HasNoTextualChanges() {
		return &p
	}
	if !p.Truncated {
		return nil
	}
	// Strip the truncation sentinel and recompute hunk line counts so
	// ParseUnified accepts the partial hunk instead of dropping it.
	rows := strings.Split(patchText, "\n")
	var header string
	var body []string
	oldN, newN := 0, 0
	for _, line := range rows {
		if strings.HasPrefix(line, "@@") && header == "" {
			header = line
			continue
		}
		if header == "" || line == "" || strings.HasPrefix(line, "…") {
			continue
		}
		switch line[0] {
		case ' ':
			oldN++
			newN++
			body = append(body, line)
		case '-':
			oldN++
			body = append(body, line)
		case '+':
			newN++
			body = append(body, line)
		}
	}
	if len(body) == 0 {
		return nil
	}
	oldStart, newStart := 1, 1
	if _, err := fmt.Sscanf(header, "@@ -%d", &oldStart); err != nil {
		oldStart = 1
	}
	if idx := strings.Index(header, "+"); idx >= 0 {
		if _, err := fmt.Sscanf(header[idx:], "+%d", &newStart); err != nil {
			newStart = oldStart
		}
	}
	rebuilt := fmt.Sprintf("@@ -%d,%d +%d,%d @@\n%s", oldStart, oldN, newStart, newN, strings.Join(body, "\n"))
	p = protocol.ParseGitUnified(path, rebuilt)
	if p.HasNoTextualChanges() {
		return nil
	}
	p.Truncated = true
	return &p
}

func (a *App) agentCloseSplitDiff(tab *Tab) {
	if tab == nil {
		return
	}
	if tab.agentSplitHadDock {
		a.dockCollapsed = true
		tab.agentSplitHadDock = false
	}
	tab.agentInspectorMode = agentInspectorOverview
	tab.agentInspectorExpanded = false
	tab.agentSplitDiffPath = ""
	tab.agentSplitDiffArea = ""
	tab.agentSplitDiff = nil
	tab.agentSplitDiffState = nil
	tab.agentSplitDiffErr = ""
	tab.agentSplitDiffBusy = false
}

// agentRefreshBranch reads the current git branch of tab's workspace once.
func (a *App) agentRefreshBranch(tab *Tab) {
	if tab == nil || tab.agentBranchLoaded || tab.WorkspacePath == "" {
		return
	}
	tab.agentBranchLoaded = true
	dir := tab.WorkspacePath
	project, ok := a.project(tab.ProjectID)
	if !ok {
		project = projects.Project{Path: dir}
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		status, err := a.gitForProject(project).ReadStatus(ctx, dir)
		if err != nil || status.Branch == "" {
			return
		}
		a.post(func() { tab.agentBranch = status.Branch })
	}()
}

// activeAgentTabForProject returns the most relevant ACP tab for projectID
// (preferring the currently active tab if it belongs to the project).
func (a *App) activeAgentTabForProject(projectID string) *Tab {
	if tab := a.runs.Get(a.activeTab); tab != nil && tab.IsAgent() && !tab.cover && (projectID == "" || tab.ProjectID == projectID) {
		return tab
	}
	for _, tab := range a.mainTabs() {
		if tab.IsAgent() && !tab.cover && (projectID == "" || tab.ProjectID == projectID) {
			return tab
		}
	}
	return nil
}

// agentSendReviewNotes formats line-level diff annotations into a structured
// review prompt and dispatches (or queues) it straight to the project's ACP
// agent, then clears the sent annotations.
func (a *App) agentSendReviewNotes(projectID string, pathsFilter []string) bool {
	tab := a.activeAgentTabForProject(projectID)
	if tab == nil {
		a.err = t("当前项目没有活跃的 ACP 会话，请先打开一个对话。", "No active ACP session in this project; open a conversation first.")
		return false
	}
	notesByFile := diffNotesSnapshot(pathsFilter)
	if len(notesByFile) == 0 {
		return false
	}
	var b strings.Builder
	b.WriteString(t("请根据以下 Diff 审阅批注修改代码：\n\n", "Please address the following diff review comments:\n\n"))
	count := 0
	var cleared []string
	for path, notes := range notesByFile {
		cleared = append(cleared, path)
		for _, n := range notes {
			sideLabel := t("新代码", "new")
			if n.Side == 0 {
				sideLabel = t("旧代码", "old")
			}
			b.WriteString("- `")
			b.WriteString(path)
			b.WriteString("` (")
			b.WriteString(sideLabel)
			b.WriteString(" L")
			b.WriteString(itoa(n.Line + 1))
			b.WriteString("): ")
			b.WriteString(strings.TrimSpace(n.Text))
			b.WriteByte('\n')
			count++
		}
	}
	prompt := strings.TrimSpace(b.String())
	if prompt == "" {
		return false
	}
	if strings.TrimSpace(tab.agentDraft) != "" {
		tab.agentDraft = tab.agentDraft + "\n\n" + prompt
	} else {
		tab.agentDraft = prompt
	}
	a.agentSend(tab)
	for _, p := range cleared {
		_ = a.clearDiffNotes(p)
	}
	a.setActiveRun(tab.ID)
	a.agentSetNote(tab, t("已将 ", "Sent ")+itoa(count)+t(" 条批注发送给 Agent", " review notes to agent"))
	return true
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// agentPendingTabs returns other tabs (excluding excludeID) waiting for approval
// or elicitation so the user can jump straight to them.
func (a *App) agentPendingTabs(excludeID string) []*Tab {
	var out []*Tab
	for _, tab := range a.mainTabs() {
		if tab.ID == excludeID || !tab.IsAgent() {
			continue
		}
		if tab.agentRequest != nil || tab.agentElicit != nil || tab.agentStatus == acpservice.StatusNeedsInput {
			out = append(out, tab)
		}
	}
	return out
}

// agentStop cancels the turn the agent is running.
func (a *App) agentStop(tab *Tab) {
	if tab == nil || a.agentClientFor(tab) == nil {
		return
	}
	client := a.agentClientFor(tab)
	go func() { _ = client.callRPC(protocol.MethodAgentCancel, map[string]any{"id": tab.ID}, nil) }()
}

// agentApprove answers the pending approval; an empty option cancels it.
func (a *App) agentApprove(tab *Tab, option string) {
	if tab == nil || tab.agentRequest == nil || a.agentClientFor(tab) == nil {
		return
	}
	request := tab.agentRequest
	tab.agentRequest = nil
	if tab.agentRequestPending > 0 {
		tab.agentRequestPending--
	}
	client := a.agentClientFor(tab)
	go func() {
		err := client.callRPC(protocol.MethodAgentApprove, map[string]any{
			"id": tab.ID, "request_id": request.ID, "option_id": option,
		}, nil)
		receipt := acpservice.PermissionInputClosed(tab.ID, "", request.ID, request.Request, option)
		a.post(func() {
			if err != nil {
				a.err = err.Error()
			} else {
				a.finishInputNotice(noticeTarget{kind: noticeInput, tab: tab.ID, request: request.ID}, receipt)
			}
			a.refreshModel()
		})
	}()
}

// agentSetConfig changes one session setting (model, effort, mode).
// Permission mode changes are persisted per (remote, agentKind) so future
// sessions start with the same choice, and while a turn is running they queue
// to take effect atomically at the next turn boundary (or on steer).
func (a *App) agentSetConfig(tab *Tab, configID, value string) {
	if tab == nil {
		return
	}
	perm, isPerm := permissionFromConfig(tab, configID, value)
	if isPerm {
		a.savePermissionPref(tab.remote, tab.AgentKind, perm)
	}
	if (tab.cover || tab.agentStatus == acpservice.StatusStarting) && tab.agentSession == "" {
		// Catalog-only or starting cover: no session to set yet; keep the pick
		// local and apply it when the session becomes ready or starts.
		if configID == "mode" && len(tab.agentModes) > 0 {
			tab.agentCurrentMode = value
		}
		for i := range tab.agentConfig {
			if tab.agentConfig[i].ID == configID {
				tab.agentConfig[i].CurrentValue = value
			}
		}
		if tab.pendingConfig == nil {
			tab.pendingConfig = map[string]string{}
		}
		tab.pendingConfig[configID] = value
		return
	}
	client := a.agentClientFor(tab)
	if client == nil {
		return
	}
	running := tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusNeedsInput
	if isPerm && running {
		if isCurrentPermission(tab, perm) {
			tab.agentPendingPerm = nil
		} else {
			cp := perm
			tab.agentPendingPerm = &cp
		}
	}
	go func() {
		var out map[string]any
		if err := client.callRPC(protocol.MethodAgentSetConfig, map[string]any{
			"id": tab.ID, "config_id": configID, "value": value,
		}, &out); err != nil {
			a.post(func() { a.err = err.Error() })
			return
		}
		if queued, _ := out["queued"].(bool); queued {
			return
		}
		// Adapters are not required to re-emit configOptions after a set, so
		// settle the value here; a later meta event still wins.
		a.post(func() {
			if configID == "mode" && len(tab.agentModes) > 0 {
				tab.agentCurrentMode = value
			}
			for i := range tab.agentConfig {
				if tab.agentConfig[i].ID == configID {
					tab.agentConfig[i].CurrentValue = value
				}
			}
			if isPerm {
				tab.agentPendingPerm = nil
			}
		})
	}()
}

// agentPendingPermAction applies immediately ("apply_now") or cancels ("cancel")
// a queued permission mode change on a running ACP session.
func (a *App) agentPendingPermAction(tab *Tab, action string) {
	if tab == nil {
		return
	}
	if action == "cancel" {
		tab.agentPendingPerm = nil
	}
	client := a.agentClientFor(tab)
	if client == nil {
		return
	}
	go func() {
		var out map[string]any
		if err := client.callRPC(protocol.MethodAgentPendingPerm, map[string]any{
			"id": tab.ID, "action": action,
		}, &out); err != nil {
			a.post(func() { a.err = err.Error() })
		}
	}()
}

func isCurrentPermission(tab *Tab, perm acpservice.PendingPermission) bool {
	if tab == nil {
		return false
	}
	switch perm.Kind {
	case "auto_approve":
		return tab.agentAutoApprove == perm.Enabled
	case "mode":
		return tab.agentCurrentMode == perm.Value
	case "config":
		for _, opt := range tab.agentConfig {
			if opt.ID == perm.ConfigID {
				return opt.CurrentValue == perm.Value
			}
		}
	}
	return false
}

// agentClose ends the session behind a tab.
func (a *App) agentClose(tab *Tab) {
	if tab == nil || a.agentClientFor(tab) == nil {
		return
	}
	client := a.agentClientFor(tab)
	go func() { _ = client.callRPC(protocol.MethodAgentClose, map[string]any{"id": tab.ID}, nil) }()
}

// closeCoverSession ends the daemon session behind a cover tab and holds the
// next start until the ack lands, so a retry cannot race the close into busy.
func (a *App) closeCoverSession(tab *Tab) {
	client := a.agentClientFor(tab)
	if client == nil {
		return
	}
	a.coverClosing = true
	go func() {
		_ = client.callRPC(protocol.MethodAgentClose, map[string]any{"id": tab.ID}, nil)
		a.post(func() { a.coverClosing = false })
	}()
}

// sweepStaleAgentSessions closes daemon sessions started before this app
// process. The daemon outlives the app, so a previous run's sessions (and
// their agent processes) keep holding the provider session; reopening the
// same conversation would resume it twice and stall the turn. Sessions of
// this run are newer than processStart and stay untouched.
func (a *App) sweepStaleAgentSessions(client *agentClient) {
	if client == nil {
		return
	}
	var out struct {
		Sessions []struct {
			ID        string `json:"id"`
			StartedAt int64  `json:"started_at"`
		} `json:"sessions"`
	}
	if client.callRPC(protocol.MethodAgentList, map[string]any{}, &out) != nil {
		return
	}
	for _, sess := range out.Sessions {
		if sess.StartedAt > 0 && sess.StartedAt < a.processStart.UnixMilli() {
			_ = client.callRPC(protocol.MethodAgentClose, map[string]any{"id": sess.ID}, nil)
		}
	}
}

// agentAddFiles adds chosen files to the composer; an image is read into memory
// so it can ride along as an image block, anything else as a file link.
func (a *App) agentAddFiles(tab *Tab, paths []string) {
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		att := agentAttachment{Path: path, Name: filepath.Base(path)}
		_, statErr := a.localInfo(path)
		localExists := statErr == nil
		project, hasProject := a.project(tab.ProjectID)
		remote := hasProject && project.Remote != ""
		if mime, ok := imageMime(path); ok {
			if remote && !localExists {
				// The picture lives on the remote host: fetch its bytes over the
				// daemon so it rides as an ACP image block, not a bare link.
				a.fetchRemoteImage(tab, project, path, mime)
				continue
			}
			// Reading and shrinking a screenshot costs hundreds of ms: off the
			// main thread, or attaching a picture janks the whole window. A Mac
			// picture on a remote tab rides inline too -- base64 crosses SSH.
			go func(path, mime string, att agentAttachment) {
				if data, err := a.readBytes(context.Background(), "", path, 64<<20); err == nil {
					data, mime = compressImage(data, mime)
					if len(data) <= files.MaxAttachmentBytes {
						att.IsImage = true
						att.MimeType = mime
						att.Data = base64.StdEncoding.EncodeToString(data)
					}
				}
				a.post(func() { a.agentAttach(tab, att) })
			}(path, mime, att)
			continue
		}
		if remote && localExists {
			// A Mac file the remote agent must read: upload it and attach the
			// server-side path, never a file:// link to this machine.
			go func(path string, att agentAttachment) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				defer cancel()
				remotePath, err := a.uploadAttachment(ctx, project, path)
				a.post(func() {
					if err != nil {
						a.status = t("附件上传失败：", "Could not upload the attachment: ") + err.Error()
						return
					}
					att.Path = remotePath
					a.agentAttach(tab, att)
				})
			}(path, att)
			continue
		}
		a.agentAttach(tab, att)
	}
}

// agentAttach appends one attachment unless the composer already carries that
// path; pasted pictures have no path and always append.
func (a *App) agentAttach(tab *Tab, att agentAttachment) {
	if att.Path != "" {
		for _, existing := range tab.agentAttachments {
			if existing.Path == att.Path {
				return
			}
		}
	}
	tab.agentAttachments = append(tab.agentAttachments, att)
}

// fetchRemoteImage reads a picture on its own host and posts it back as an
// image attachment; any failure leaves it a file link the agent can still open.
func (a *App) fetchRemoteImage(tab *Tab, project projects.Project, path, mime string) {
	go func() {
		att := agentAttachment{Path: path, Name: filepath.Base(path)}
		if rel, ok := projectFileTarget(project.Path, path); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			b64, err := a.filesForProject(project).ReadBase64(ctx, project.Path, rel)
			if err == nil {
				if raw, derr := base64.StdEncoding.DecodeString(b64); derr == nil {
					raw, compressedMime := compressImage(raw, mime)
					att.IsImage, att.MimeType, att.Data = true, compressedMime, base64.StdEncoding.EncodeToString(raw)
				}
			}
		}
		a.post(func() { a.agentAttach(tab, att) })
	}()
}

// agentAddImageBytes adds a pasted picture the clipboard carried.
func (a *App) agentAddImageBytes(tab *Tab, data []byte) {
	if len(data) == 0 || len(data) > 8<<20 {
		return
	}
	go func() {
		data, mime := compressImage(data, "image/png")
		a.post(func() {
			a.agentAttach(tab, agentAttachment{
				Name: t("粘贴的图片", "Pasted image"), IsImage: true,
				MimeType: mime, Data: base64.StdEncoding.EncodeToString(data),
			})
		})
	}()
}

// maxImageSide caps the longest side of a picture sent to the agent: enough
// to read a code screenshot, a fraction of the bytes of a full retina grab.
const maxImageSide = 1568

// compressImage shrinks an oversized picture and re-encodes it as JPEG so the
// wire carries hundreds of KB instead of megabytes. Animations and formats the
// stdlib cannot decode ride untouched.
// ponytail: nearest-neighbour shrink; switch to golang.org/x/image/draw
// (CatmullRom) if downscaled text ever reads poorly.
func compressImage(data []byte, mime string) ([]byte, string) {
	if mime == "image/gif" {
		return data, mime
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, mime
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	oversize := w > maxImageSide || h > maxImageSide
	if !oversize && (mime != "image/png" || len(data) <= 256<<10) {
		return data, mime
	}
	scale := 1.0
	if side := max(w, h); side > maxImageSide {
		scale = float64(maxImageSide) / float64(side)
	}
	dst := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))))
	for y := 0; y < dst.Bounds().Dy(); y++ {
		for x := 0; x < dst.Bounds().Dx(); x++ {
			dst.Set(x, y, src.At(b.Min.X+int(float64(x)/scale), b.Min.Y+int(float64(y)/scale)))
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 85}); err != nil {
		return data, mime
	}
	return buf.Bytes(), "image/jpeg"
}

// previewAttachmentData opens a composer or timeline picture in the lightbox,
// straight from its bytes: no temp file, and no touch of the project path,
// which for a remote project is not local.
func (a *App) previewAttachmentData(name, data, mime string) {
	raw, err := decodeBase64(data)
	if err != nil {
		return
	}
	src, err := ui.DecodeImage(raw)
	if err != nil {
		return
	}
	a.imagePreviewName = name
	a.imagePreviewSrc = src
	a.imagePreviewRaw = raw
	a.imagePreviewOpen = true
}

// The composer consumes PNG clipboard data. Use the stored attachment
// instead of capturing the scaled preview or reading a remote file.
func (a *App) copyPreviewImage(c *ui.Context, raw []byte) {
	a.imageCopySeq++
	seq := a.imageCopySeq
	write := func(data []byte, err error) {
		if seq != a.imageCopySeq {
			return
		}
		if err == nil {
			clip := c.Clipboard()
			clip.SetData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, data))))
			if slices.Contains(clip.Formats(), transfer.PNG) {
				c.AddToast(ui.Toast{ID: "preview-copy", Title: t("图片已复制", "Image copied"), Type: "success"})
				return
			}
		}
		c.AddToast(ui.Toast{ID: "preview-copy", Title: t("复制图片失败", "Could not copy image"), Type: "error"})
	}
	if bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) {
		write(raw, nil)
		return
	}
	go func() {
		img, _, err := image.Decode(bytes.NewReader(raw))
		var buf bytes.Buffer
		if err == nil {
			// Avoid encoding 8-bit JPEG/WebP samples as a 16-bit PNG.
			switch img.(type) {
			case *image.YCbCr, *image.NYCbCrA:
				dst := image.NewNRGBA(img.Bounds())
				draw.Draw(dst, dst.Bounds(), img, img.Bounds().Min, draw.Src)
				img = dst
			}
			encoder := png.Encoder{CompressionLevel: png.BestSpeed}
			err = encoder.Encode(&buf, img)
		}
		a.post(func() { write(buf.Bytes(), err) })
	}()
}

// imagePreviewSize computes the image box dimensions that fit comfortably
// inside the current window without clipping or upscaling past 1:1.
func imagePreviewSize(imgW, imgH, winW, winH float32) (float32, float32) {
	if imgW < 1 {
		imgW = 1
	}
	if imgH < 1 {
		imgH = 1
	}
	maxW := float32(1040)
	if winW > 0 {
		maxW = min(maxW, max(float32(160), winW-88))
	}
	maxH := float32(760)
	if winH > 0 {
		maxH = min(maxH, max(float32(120), winH-136))
	}
	scale := min(float32(1), maxW/imgW, maxH/imgH)
	return max(float32(1), imgW*scale), max(float32(1), imgH*scale)
}

// imagePreviewDialog shows the clicked picture near full size over a dimmed
// window; clicking outside, clicking Close, or Escape closes it.
func (a *App) imagePreviewDialog() {
	watchUI(func() string {
		return fmt.Sprintf("%p|%s|%t", a.imagePreviewSrc, a.imagePreviewName, a.imagePreviewOpen)
	}, func(string) { a.imagePreviewDialogView() })
}

func (a *App) imagePreviewDialogView() {
	if !a.imagePreviewOpen || a.imagePreviewSrc == nil {
		if !a.imagePreviewOpen {
			a.imagePreviewSrc = nil
			a.imagePreviewRaw = nil
		}
		return
	}
	c := ui.Current()
	p := a.palette
	size := c.Size()
	origW, origH := ui.ImageSize(a.imagePreviewSrc)
	imgW, imgH := max(float32(1), origW), max(float32(1), origH)
	maxW := dialogWidth(1040, 88)
	maxH := dialogHeight(760, 136)
	scale := func() float32 {
		limitW := max(float32(160), min(float32(1040), maxW()))
		limitH := max(float32(120), min(float32(760), maxH()))
		return min(float32(1), limitW/imgW, limitH/imgH)
	}
	drawW := func() float32 { return max(float32(1), imgW*scale()) }
	drawH := func() float32 { return max(float32(1), imgH*scale()) }
	panelContentW := func() float32 {
		minW := min(max(float32(160), size.Get().Width-88), float32(260))
		return max(drawW(), minW)
	}
	title := strings.TrimSpace(a.imagePreviewName)
	if title == "" {
		title = t("图片预览", "Image preview")
	}
	dims := ""
	if origW >= 1 && origH >= 1 {
		dims = fmt.Sprintf("%d × %d", int(origW), int(origH))
	}
	open := ui.NewSignal(true)
	copyLabel := t("复制图片", "Copy image")
	copyImage := func() {
		if a.imagePreviewOpen {
			a.copyPreviewImage(c, a.imagePreviewRaw)
		}
	}
	closePreview := func() {
		a.imagePreviewOpen = false
		a.imagePreviewSrc = nil
		a.imagePreviewRaw = nil
		open.Set(false)
	}
	panelDialog(open, func(panel ui.Element) {
		panel.OverlayShortcut(ui.Cmd, ui.KeyC, copyImage)
		panel.Label(t("图片预览弹窗", "Image preview dialog")).Style(
			style.Padding(12),
			style.MaxWidth(style.Percent(100)),
			style.Overflow(style.Clip),
		)
		panel.Children(func() {
			ui.Column().Style(style.Width(panelContentW), style.Gap(10)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Height(30), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					ui.Text(title).Style(desktopDialogTitle(p), style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(title)
					if dims != "" {
						ui.Text(dims).Style(style.Font(homeMonoFont), style.FontSize(10.5), style.TextColor(p.Muted), style.NoShrink(true))
					}
					a.desktopTopButton("copy", copyLabel, false, copyImage)
					a.desktopTopButton("x", t("关闭", "Close"), false, closePreview)
				})
				ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center), style.Align(style.Center)).Children(func() {
					ui.Box().ContextMenu(func(m *ui.Menu) { m.Item(copyLabel).OnClick(copyImage) }).Style(
						style.Width(drawW),
						style.Height(drawH),
						style.Radius(8),
						style.BorderWidth(1),
						style.BorderColor(p.Hairline),
						style.Background(p.Raised),
						style.Overflow(style.Clip),
					).Children(func() {
						ui.Image(func() ui.ImageSource { return a.imagePreviewSrc }).
							Fit(ui.Contain).
							Label(t("预览图片", "Preview image")).
							Style(style.Width(style.Fill), style.Height(style.Fill))
					})
				})
			})
		})
	})
	ui.Watch(open.Get, func(shown, _ bool) {
		if shown {
			return
		}
		a.imagePreviewOpen = false
		a.imagePreviewSrc = nil
		a.imagePreviewRaw = nil
	})
}

// imageMime reports the MIME type of a picture by its extension.
func imageMime(path string) (string, bool) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".gif":
		return "image/gif", true
	case ".webp":
		return "image/webp", true
	}
	return "", false
}

// restoreAgentTabs reopens the ACP sessions the daemon kept while the window was
// away: quitting with sessions kept leaves them running, and this is where
// they come back to the same tabs.
func (a *App) restoreAgentTabs() {
	a.restoreAgentTabsFrom(a.agentRPC, "")
	// Queued behind the adoption above: a fresh daemon adopts nothing, and the
	// file is what brings last run's conversations back.
	a.post(a.restorePersistedAgentTabs)
	// Remote daemons keep their sessions too; bring each remote project's
	// tunnel up and adopt what its daemon still holds.
	var hosts []string
	seen := map[string]bool{}
	a.remotesMu.Lock()
	a.remoteMaps()
	for _, p := range a.activeProjects() {
		host := p.Remote
		if host == "" || seen[host] {
			continue
		}
		seen[host] = true
		hosts = append(hosts, host)
		if a.remotes[host] == nil && a.remoteStates[host] == nil {
			a.remoteStates[host] = &remoteConnState{queued: true}
		}
	}
	a.remotesMu.Unlock()
	go func() {
		for _, host := range hosts {
			b, err := a.ensureRemoteBackend(host)
			if err != nil {
				continue
			}
			a.restoreAgentTabsFrom(b.agent, host)
		}
	}()
}

func (a *App) restoreAgentTabsFrom(client *agentClient, host string) {
	a.syncAgentTabsFrom(client, host)
}

// syncAgentTabsFrom adopts live daemon sessions and reconciles existing tabs
// after a daemon reconnect.
func (a *App) syncAgentTabsFrom(client *agentClient, host string) {
	if client == nil {
		return
	}
	var out struct {
		Sessions []struct {
			ID              string                        `json:"id"`
			ProjectID       string                        `json:"project_id"`
			Agent           string                        `json:"agent"`
			Title           string                        `json:"title"`
			Status          string                        `json:"status"`
			Error           string                        `json:"error"`
			Cwd             string                        `json:"cwd"`
			SessionID       string                        `json:"session_id"`
			Entries         []acp.Entry                   `json:"entries"`
			RequestID       int64                         `json:"request_id"`
			Request         *acp.PermissionRequest        `json:"request"`
			PendingRequests int                           `json:"pending_requests"`
			ElicitID        int64                         `json:"elicit_id"`
			Elicit          *acp.ElicitationRequest       `json:"elicit"`
			PendingElicits  int                           `json:"pending_elicits"`
			Queue           []acpservice.QueuedPrompt     `json:"queue"`
			Stderr          []string                      `json:"stderr"`
			Config          []acp.ConfigOption            `json:"config"`
			Modes           []acp.ModeOption              `json:"modes"`
			CurrentMode     string                        `json:"current_mode"`
			Usage           *acp.Usage                    `json:"usage"`
			Commands        []acp.Command                 `json:"commands"`
			ImagePrompt     bool                          `json:"image_prompt"`
			AutoApprove     bool                          `json:"auto_approve"`
			NextHint        string                        `json:"next_hint"`
			PendingPerm     *acpservice.PendingPermission `json:"pending_permission"`
			Changes         []acpservice.FileStat         `json:"changes"`
			ChangesAdded    int                           `json:"changes_added"`
			ChangesRemoved  int                           `json:"changes_removed"`
			Jobs            []acpservice.Activity         `json:"jobs"`
			Agents          []acpservice.Activity         `json:"agents"`
		} `json:"sessions"`
	}
	if err := client.callRPC(protocol.MethodAgentList, map[string]any{}, &out); err != nil {
		return
	}
	if len(out.Sessions) == 0 {
		return
	}
	a.post(func() {
		for _, s := range out.Sessions {
			if s.Status == acpservice.StatusClosed {
				continue
			}
			// Channel member sessions live in the Channels hub, not as Agent tabs.
			if strings.HasPrefix(s.ID, "chan:") || strings.HasPrefix(s.ProjectID, "ch:") {
				if chID, topicID, memberID, ok := channels.ParseSessionKey(s.ID); ok && a.channels != nil && s.Status != acpservice.StatusFailed {
					sess := a.channelSession(chID, topicID, memberID, host)
					a.channels.sessMu.Lock()
					sess.started = true
					sess.config, sess.modes, sess.currentMode = s.Config, s.Modes, s.CurrentMode
					sess.autoApprove, sess.pendingPerm = s.AutoApprove, s.PendingPerm
					a.channels.sessMu.Unlock()
				}
				if s.SessionID != "" {
					a.recordChannelSessionID(s.SessionID)
				}
				continue
			}
			if a.isChannelSessionID(s.SessionID) {
				continue
			}
			tab := a.runs.Get(s.ID)
			if tab == nil {
				if s.Status == acpservice.StatusFailed {
					continue
				}
				if len(s.Entries) == 0 && s.Status != acpservice.StatusRunning && s.Status != acpservice.StatusNeedsInput {
					continue // an unsent pre-start is not a conversation to adopt
				}
				project, ok := a.project(s.ProjectID)
				if !ok {
					project, ok = a.projectForDirectory(s.Cwd)
				}
				if !ok {
					continue
				}
				name := s.Agent
				if agent, err := launch.Builtin(launch.Kind(s.Agent)); err == nil {
					name = agent.Name
				}
				tab = a.runs.AdoptAgent(s.ID, project.ID, s.Cwd, s.Agent, name, s.Title)
				tab.remote = host
				if a.activeTab == "" {
					a.setActiveRun(tab.ID)
					a.activeProject = project.ID
				}
			}
			tab.agentStatus = s.Status
			tab.agentError = s.Error
			tab.stampTurn(s.Status)
			tab.agentSession = s.SessionID
			if len(s.Entries) > 0 {
				tab.agentEntries = s.Entries
				tab.agentImages = nil
			}
			tab.agentConfig = s.Config
			tab.agentModes = s.Modes
			tab.agentCurrentMode = s.CurrentMode
			tab.agentUsage = s.Usage
			tab.agentCommands = s.Commands
			tab.agentImagePrompt = s.ImagePrompt
			tab.agentAutoApprove = s.AutoApprove
			tab.agentNextHint = s.NextHint
			tab.agentPendingPerm = s.PendingPerm
			tab.agentChanges = s.Changes
			tab.agentChangesAdded = s.ChangesAdded
			tab.agentChangesRemoved = s.ChangesRemoved
			tab.agentJobs = s.Jobs
			tab.agentAgents = s.Agents
			tab.agentQueue = s.Queue
			if len(s.Stderr) > 0 {
				tab.agentStderr = s.Stderr
			}
			if s.Request != nil {
				tab.agentRequest = &agentPendingRequest{ID: s.RequestID, Request: *s.Request}
				tab.agentRequestPending = max(1, s.PendingRequests)
			} else {
				tab.agentRequest = nil
				tab.agentRequestPending = 0
			}
			if s.Elicit != nil {
				tab.agentElicit = &agentPendingElicitation{ID: s.ElicitID, Request: *s.Elicit}
				tab.agentElicitPending = max(1, s.PendingElicits)
			} else {
				tab.agentElicit = nil
				tab.agentElicitPending = 0
			}
		}
	})
}

// agentTabRecord is what survives an app restart: enough to reopen the same
// provider conversation immediately from its lightweight snapshot and lazily
// spawn the ACP process on demand.
type agentTabRecord struct {
	ProjectID     string      `json:"project_id"`
	AgentKind     string      `json:"agent_kind"`
	WorkspacePath string      `json:"workspace_path"`
	Resume        string      `json:"resume"`
	Title         string      `json:"title"`
	Entries       []acp.Entry `json:"entries,omitempty"`
	// Closed marks a tombstone: the user closed this conversation, and no
	// later launch may bring it back until they open it themselves.
	Closed bool `json:"closed,omitempty"`
}

var agentTabsFile = func() string { return filepath.Join(paths.DataDir(), "agent-tabs.json") }

// trimSnapshotEntries keeps the last 60 entries without large base64 images so
// restored tabs render immediately without bloating agent-tabs.json.
func trimSnapshotEntries(entries []acp.Entry) []acp.Entry {
	if len(entries) == 0 {
		return nil
	}
	if len(entries) > 60 {
		entries = entries[len(entries)-60:]
	}
	out := make([]acp.Entry, 0, len(entries))
	for _, e := range entries {
		cp := e
		cp.Images = nil
		if cp.Tool != nil {
			t := *cp.Tool
			t.Images = nil
			if len(t.Output) > 8<<10 {
				t.Output = t.Output[len(t.Output)-(8<<10):]
			}
			cp.Tool = &t
		}
		out = append(out, cp)
	}
	return out
}

// agentTabRecords keeps only local ACP tabs with a provider session to resume;
// remote ones come back through their own daemon's live list.
func agentTabRecords(list []*Tab) []agentTabRecord {
	var out []agentTabRecord
	for _, tab := range list {
		if !tab.IsAgent() || tab.cover || tab.agentSession == "" || tab.remote != "" {
			continue
		}
		out = append(out, agentTabRecord{
			ProjectID: tab.ProjectID, AgentKind: tab.AgentKind,
			WorkspacePath: tab.WorkspacePath, Resume: tab.agentSession,
			Title: tab.Title, Entries: trimSnapshotEntries(tab.agentEntries),
		})
	}
	return out
}

// persistAgentTabs writes the resumable conversations beside terminal-tabs.json,
// which the Swift app reads and must not carry agent sessions.
func (a *App) persistAgentTabs() {
	records := agentTabRecords(a.allMainTabs())
	for _, id := range a.closedResumes {
		records = append(records, agentTabRecord{Resume: id, Closed: true})
	}
	data, err := json.Marshal(records)
	if err != nil {
		return
	}
	if err := a.writeBytes(context.Background(), "", agentTabsFile(), data); err != nil {
		a.err = err.Error()
	}
}

// restorePersistedAgentTabs reopens what the last run left on screen when the
// daemon restarted and holds nothing to adopt. Tabs with saved snapshots open
// immediately in dormant mode (lazy spawn) so startup does not launch a fleet
// of background agent processes simultaneously.
func (a *App) restorePersistedAgentTabs() {
	data, err := a.readBytes(context.Background(), "", agentTabsFile(), 64<<20)
	if err != nil {
		return
	}
	var list []agentTabRecord
	if json.Unmarshal(data, &list) != nil {
		return
	}
	// Carry the tombstones into this run, or the first persist would drop
	// them and the next launch would restore what the user closed.
	for _, rec := range list {
		if rec.Closed {
			a.rememberClosedResume(rec.Resume)
		}
	}
	for _, rec := range list {
		if rec.Resume == "" || rec.Closed || slices.Contains(a.closedResumes, rec.Resume) || a.agentTabForResume(rec.Resume) != nil {
			continue
		}
		if a.isChannelSessionID(rec.Resume) || channels.IsChannelSessionTitle(rec.Title) {
			continue
		}
		project, ok := a.project(rec.ProjectID)
		if !ok {
			continue
		}
		if len(rec.Entries) > 0 {
			name := rec.AgentKind
			if agent, err := launch.Builtin(launch.Kind(rec.AgentKind)); err == nil {
				name = agent.Name
			}
			title := rec.Title
			if title == "" {
				title = fallback(rec.Resume, "", name)
			}
			dir := rec.WorkspacePath
			if dir == "" {
				dir = project.Path
			}
			tab := a.runs.OpenAgent(project.ID, dir, rec.AgentKind, name, title)
			tab.agentSession = rec.Resume
			tab.agentStatus = acpservice.StatusDormant
			tab.agentEntries = rec.Entries
			tab.cover = false
			if a.activeTab == "" {
				a.setActiveRun(tab.ID)
				a.activeProject = project.ID
			}
			continue
		}
		a.startACPSession(project, launch.Kind(rec.AgentKind), rec.WorkspacePath, "", rec.Resume, true)
		if tab := a.agentTabForResume(rec.Resume); tab != nil && rec.Title != "" {
			tab.Title = rec.Title
		}
	}
}

func (a *App) agentTabForResume(resume string) *Tab {
	for _, tab := range a.mainTabs() {
		if tab.IsAgent() && tab.remote == "" && tab.agentSession == resume {
			return tab
		}
	}
	return nil
}

// projectForDirectory is the project holding dir, the innermost one when a
// project sits inside another.
func (a *App) projectForDirectory(dir string) (projects.Project, bool) {
	clean := filepath.Clean(dir)
	var best projects.Project
	bestLen := -1
	for _, project := range a.activeProjects() {
		root := filepath.Clean(project.Path)
		if clean != root && !strings.HasPrefix(clean, root+string(filepath.Separator)) {
			continue
		}
		if len(root) > bestLen {
			best, bestLen = project, len(root)
		}
	}
	return best, bestLen >= 0
}

// closeAllAgentSessions ends every ACP session when the user chooses not to
// keep sessions on quit.
func (a *App) closeAllAgentSessions() {
	for _, tab := range a.runs.List() {
		if !tab.IsAgent() {
			continue
		}
		client := a.agentClientFor(tab)
		if client == nil {
			continue
		}
		var out map[string]any
		_ = client.callRPC(protocol.MethodAgentClose, map[string]any{"id": tab.ID}, &out)
	}
}

// applyAgentEvent folds one daemon event into the tab it names.
func (a *App) applyAgentEvent(ev protocol.Event) {
	if a.applyChannelAgentEvent(ev) {
		return
	}
	if a.applyHostEvent(ev) {
		return
	}
	if a.applyLSPEvent(ev) {
		return
	}
	var id string
	switch ev.Type {
	case protocol.EventAgentSnapshot:
		var e acpservice.SnapshotEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return
		}
		id = e.ID
		tab := a.runs.Get(id)
		if tab == nil {
			return
		}
		tab.agentEntries = e.Entries
		tab.cover = false // the conversation began: the tab draws its timeline
	case protocol.EventAgentEntry:
		var e acpservice.EntryEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return
		}
		id = e.ID
		tab := a.runs.Get(id)
		if tab == nil {
			return
		}
		for len(tab.agentEntries) <= e.Index {
			tab.agentEntries = append(tab.agentEntries, acp.Entry{})
		}
		tab.agentEntries[e.Index] = e.Entry
		tab.cover = false // the conversation began: the tab draws its timeline
	case protocol.EventAgentAppend:
		var e acpservice.AppendEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return
		}
		id = e.ID
		tab := a.runs.Get(id)
		if tab == nil || e.Index < 0 || e.Index >= len(tab.agentEntries) {
			return
		}
		tab.agentEntries[e.Index].Text += e.Text
	case protocol.EventAgentStatus:
		var e acpservice.StatusEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return
		}
		id = e.ID
		tab := a.runs.Get(id)
		if tab == nil {
			return
		}
		if e.Status == acpservice.StatusFailed && tab.cover && !tab.restore {
			// A cover whose session died (sleep kills the tunnel) reverts to the
			// blank page and retries, instead of sticking at default pickers.
			a.failAgentTab(tab, e.Error)
			return
		}
		prevStatus := tab.agentStatus
		tab.agentStatus = e.Status
		tab.stampTurn(e.Status)
		tab.agentError = e.Error
		if e.Title != "" && !tab.cover {
			tab.Title = e.Title
		}
		if e.SessionID != "" {
			tab.agentSession = e.SessionID
		}
		if e.Status != acpservice.StatusNeedsInput && e.Status != acpservice.StatusRunning {
			tab.agentRequest = nil
			tab.agentRequestPending = 0
			tab.agentElicit = nil
			tab.agentElicitPending = 0
		}
		if e.Status == acpservice.StatusReady && len(tab.pendingConfig) > 0 {
			picks := tab.pendingConfig
			tab.pendingConfig = nil
			for id, value := range picks {
				a.agentSetConfig(tab, id, value)
			}
		}
		// Fire system notifications when the user is not currently looking at
		// this session (window blurred/hidden, another tab, or Code/Git mode).
		if !tab.cover {
			if e.Status == acpservice.StatusReady && (prevStatus == acpservice.StatusRunning || prevStatus == acpservice.StatusNeedsInput) {
				tab.agentUnreadDone = !a.isTabVisibleToUser(tab)
				a.notifyAgentFinished(tab)
			} else if e.Status == acpservice.StatusFailed && prevStatus != acpservice.StatusFailed && !tab.restore {
				a.notifyAgentFailed(tab, e.Error)
			}
		}
	case protocol.EventAgentRequest:
		var e acpservice.RequestEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return
		}
		id = e.ID
		tab := a.runs.Get(id)
		if tab == nil {
			return
		}
		tab.agentRequest = &agentPendingRequest{ID: e.RequestID, Request: e.Request}
		tab.agentRequestPending = max(1, e.Pending)
		tab.attention = true
		a.notifyAgentApproval(tab, e.RequestID, e.Request)
	case protocol.EventAgentElicit:
		var e acpservice.ElicitEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return
		}
		id = e.ID
		tab := a.runs.Get(id)
		if tab == nil {
			return
		}
		tab.agentElicit = &agentPendingElicitation{ID: e.RequestID, Request: e.Request}
		tab.agentElicitPending = max(1, e.Pending)
		tab.agentElicitDraft = map[string]string{}
		tab.attention = true
		a.notifyAgentElicit(tab, e.RequestID, e.Request)
	case protocol.EventAgentQueue:
		var e acpservice.QueueEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return
		}
		id = e.ID
		tab := a.runs.Get(id)
		if tab == nil {
			return
		}
		tab.agentQueue = e.Items
	case protocol.EventAgentStderr:
		var e acpservice.StderrEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return
		}
		id = e.ID
		tab := a.runs.Get(id)
		if tab == nil {
			return
		}
		tab.agentStderr = append(tab.agentStderr, e.Line)
		if len(tab.agentStderr) > 200 {
			tab.agentStderr = tab.agentStderr[len(tab.agentStderr)-200:]
		}
	case protocol.EventAgentMeta:
		var e acpservice.MetaEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return
		}
		id = e.ID
		tab := a.runs.Get(id)
		if tab == nil {
			return
		}
		if len(e.Config) > 0 {
			tab.agentConfig = e.Config
		}
		if len(e.Modes) > 0 {
			tab.agentModes = e.Modes
		}
		if e.CurrentMode != "" {
			tab.agentCurrentMode = e.CurrentMode
		}
		if e.Usage != nil {
			tab.agentUsage = e.Usage
		}
		if e.Commands != nil {
			tab.agentCommands = e.Commands
		}
		tab.agentImagePrompt = e.ImagePrompt
		tab.agentAutoApprove = e.AutoApprove
		if tab.agentNextHint != e.NextHint {
			tab.agentNextHint = e.NextHint
			if e.NextHint == "" || tab.agentDismissedNextHint != e.NextHint {
				tab.agentDismissedNextHint = ""
			}
		}
		tab.agentPendingPerm = e.PendingPermission
		tab.agentJobs = e.Jobs
		tab.agentAgents = e.Agents
		if tab.cover {
			if opt, ok := acp.FindConfig(e.Config, "model"); ok && len(opt.Options) > 0 {
				a.coverError = ""
				a.coverStartedAt = time.Time{}
			}
			a.saveCatalog(tab, e)
		}
	case protocol.EventAgentChanges:
		var e acpservice.ChangesEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return
		}
		id = e.ID
		tab := a.runs.Get(id)
		if tab == nil {
			return
		}
		tab.agentChanges = e.Files
		tab.agentChangesAdded = e.Added
		tab.agentChangesRemoved = e.Removed
		// The agent just wrote: drop the cached tree and file text of that
		// project and re-read what is open, so the cache cannot serve content
		// the agent already changed. Local turns count too. A dirty buffer is
		// never clobbered: checkReaderDisk banners the change instead.
		if p, ok := a.project(tab.ProjectID); ok {
			if p.Remote != "" {
				a.remoteCache.DeletePrefix("file", p.ID+":")
				a.remoteCache.DeletePrefix("panels", p.ID)
				a.remoteCache.DeletePrefix("dir", p.ID+":")
				a.remoteCache.Delete("files_list", p.ID)
			}
			a.refreshPanels(p)
			for _, rt := range a.readerTabs {
				if rt.projectID == p.ID {
					a.checkReaderDisk(rt, false)
				}
			}
		}
	case protocol.EventAgentExit:
		var e acpservice.ExitEvent
		if json.Unmarshal(ev.Payload, &e) != nil {
			return
		}
		id = e.ID
		tab := a.runs.Get(id)
		if tab == nil {
			return
		}
		tab.agentExitCode = e.Code
		tab.agentRequest = nil
		tab.agentRequestPending = 0
		tab.agentElicit = nil
		tab.agentElicitPending = 0
		if tab.cover && !tab.restore {
			if opt, ok := acp.FindConfig(tab.agentConfig, "model"); e.Error != "" || !ok || len(opt.Options) == 0 {
				a.failAgentTab(tab, fallback(e.Error, fmt.Sprintf("agent exited (%d)", e.Code), "agent exited"))
				return
			}
		}
		if e.Error != "" {
			prevStatus := tab.agentStatus
			tab.agentStatus = acpservice.StatusFailed
			tab.agentError = e.Error
			if prevStatus != acpservice.StatusFailed && !tab.cover {
				a.notifyAgentFailed(tab, e.Error)
			}
		}
	default:
		return
	}
	// Scroll anchoring: follow while the reader is pinned to the bottom; once
	// they scroll up, stop and count what arrived for the back-to-latest pill.
	if ev.Type == protocol.EventAgentEntry || ev.Type == protocol.EventAgentAppend || ev.Type == protocol.EventAgentSnapshot {
		if tab := a.runs.Get(id); tab != nil && tab.agentList != nil {
			if tab.agentList.AtEnd() {
				tab.agentUnread = 0
			} else {
				tab.agentUnread++
			}
		}
	}
	if tab := a.runs.Get(id); tab != nil {
		tab.attention = tab.agentRequest != nil || tab.agentElicit != nil || tab.agentStatus == acpservice.StatusNeedsInput
		if tab.restore && tab.agentStatus == acpservice.StatusFailed {
			a.closeTab(tab.ID)
		}
	}
	a.syncAttentionIndicators()
}

// agentNotifySubtitle returns "Agent · Project" for a notification subtitle.
func (a *App) agentNotifySubtitle(tab *Tab) string {
	if tab == nil {
		return ""
	}
	agent := strings.TrimSpace(tab.AgentName)
	proj := ""
	if p, ok := a.project(tab.ProjectID); ok {
		proj = strings.TrimSpace(p.Name)
	}
	if agent != "" && proj != "" {
		return agent + " · " + proj
	}
	if agent != "" {
		return agent
	}
	return proj
}

func agentSessionDisplayTitle(tab *Tab) string {
	if tab == nil {
		return ""
	}
	if s := strings.TrimSpace(tab.Title); s != "" {
		return truncateRunes(s, 36)
	}
	if s := strings.TrimSpace(tab.AgentName); s != "" {
		return s
	}
	return t("新会话", "New Session")
}

// agentApprovalSummary formats a concise description of what tool/command needs
// approval for desktop notifications and the global approval bar.
func agentApprovalSummary(req acp.PermissionRequest) string {
	if cmd := strings.TrimSpace(requestCommand(req)); cmd != "" {
		return truncateRunes("$ "+cmd, 110)
	}
	title := strings.TrimSpace(req.ToolCall.Title)
	if len(req.ToolCall.Locations) > 0 && req.ToolCall.Locations[0].Path != "" {
		loc := shortPath(req.ToolCall.Locations[0].Path)
		if title != "" && !strings.Contains(title, loc) {
			return truncateRunes(title+" · "+loc, 110)
		}
		if title == "" {
			return truncateRunes(loc, 110)
		}
	}
	if title != "" {
		return truncateRunes(title, 110)
	}
	if req.ToolCall.Kind != "" {
		return toolKindLabel(req.ToolCall.Kind)
	}
	return t("等待你的操作确认", "Waiting for your approval")
}

func agentElicitSummary(req acp.ElicitationRequest) string {
	if msg := strings.TrimSpace(req.Message); msg != "" {
		return truncateRunes(strings.ReplaceAll(msg, "\n", " "), 110)
	}
	return t("需要你补充信息", "Agent needs your input")
}

func (a *App) markNotifiedOnce(key string) bool {
	if a.notifiedKeys == nil {
		a.notifiedKeys = map[string]bool{}
	}
	if a.notifiedKeys[key] {
		return false
	}
	if len(a.notifiedKeys) > 512 {
		a.notifiedKeys = map[string]bool{}
	}
	a.notifiedKeys[key] = true
	return true
}

func (a *App) notifyAgentApproval(tab *Tab, reqID int64, req acp.PermissionRequest) {
	if tab == nil || tab.cover {
		return
	}
	title := t("需要审批：", "Approval needed: ") + agentSessionDisplayTitle(tab)
	a.rememberInputNotice(noticeTarget{kind: noticeInput, tab: tab.ID, request: reqID}, title, a.agentNotifySubtitle(tab), agentApprovalSummary(req), a.isTabVisibleToUser(tab))
}
func (a *App) notifyAgentElicit(tab *Tab, reqID int64, req acp.ElicitationRequest) {
	if tab == nil || tab.cover {
		return
	}
	title := t("需要你回答：", "Input needed: ") + agentSessionDisplayTitle(tab)
	a.rememberInputNotice(noticeTarget{kind: noticeInput, tab: tab.ID, request: reqID, question: true}, title, a.agentNotifySubtitle(tab), agentElicitSummary(req), a.isTabVisibleToUser(tab))
}
func (a *App) notifyAgentFinished(tab *Tab) {
	if tab == nil || tab.cover {
		return
	}
	title := t("已完成：", "Finished: ") + agentSessionDisplayTitle(tab)
	body := t("本轮任务已结束，点击查看结果", "Turn finished — click to review")
	target := noticeTarget{kind: noticeDone, tab: tab.ID}
	a.bgTaskState().pushNotice(target, title, body, false)
	if !a.isTabVisibleToUser(tab) {
		a.sendReminder(target, title, a.agentNotifySubtitle(tab), body, false)
	}
}

func (a *App) notifyAgentFailed(tab *Tab, errMsg string) {
	if tab == nil || tab.cover {
		return
	}
	title := t("会话出错：", "Session error: ") + agentSessionDisplayTitle(tab)
	body := strings.TrimSpace(errMsg)
	if body == "" {
		body = t("会话意外中止，请查看日志", "Session failed — check logs")
	}
	target := noticeTarget{kind: noticeFailure, tab: tab.ID}
	a.bgTaskState().pushNotice(target, title, truncateRunes(body, 110), true)
	if !a.isTabVisibleToUser(tab) {
		a.sendReminder(target, title, a.agentNotifySubtitle(tab), truncateRunes(body, 110), true)
	}
}

// pendingApprovalSummary returns all ACP tabs currently waiting on user
// approval or elicitation input, along with the total queued request count.
func (a *App) pendingApprovalSummary() ([]*Tab, int) {
	if a.runs == nil {
		return nil, 0
	}
	var tabs []*Tab
	total := 0
	for _, tab := range a.runs.List() {
		if !tab.IsAgent() || tab.cover {
			continue
		}
		n := 0
		if tab.agentRequest != nil {
			n += max(1, tab.agentRequestPending)
		}
		if tab.agentElicit != nil {
			n += max(1, tab.agentElicitPending)
		}
		if n == 0 && tab.agentStatus == acpservice.StatusNeedsInput {
			n = 1
		}
		if n > 0 {
			tabs = append(tabs, tab)
			total += n
		}
	}
	return tabs, total
}

// jumpToAgentTab switches project, mode, and active tab straight to tabID.
func (a *App) jumpToAgentTab(tabID string) {
	if a.runs == nil || tabID == "" {
		return
	}
	tab := a.runs.Get(tabID)
	if tab == nil {
		return
	}
	if tab.ProjectID != "" && tab.ProjectID != a.activeProject {
		a.switchProject(tab.ProjectID)
	}
	if a.mode() != workspace.Agent {
		a.switchMode(workspace.Agent)
	}
	a.setActiveRun(tab.ID)
	tab.agentUnreadDone = false
	a.syncAttentionIndicators()
}

// jumpToPendingApproval cycles through all tabs awaiting approval/input,
// setting a return anchor when jumping from Code or Git so ⌘[ returns cleanly.
func (a *App) jumpToPendingApproval(delta int) {
	tabs, _ := a.pendingApprovalSummary()
	if len(tabs) == 0 {
		return
	}
	prevMode := a.mode()
	prevProject := a.activeProject
	if prevMode != workspace.Agent {
		a.jumpToAgentTab(tabs[0].ID)
		a.recordReturnAnchor(prevMode, prevProject)
		return
	}
	idx := -1
	for i, tab := range tabs {
		if tab.ID == a.activeTab {
			idx = i
			break
		}
	}
	if idx < 0 {
		a.jumpToAgentTab(tabs[0].ID)
		return
	}
	next := (idx + delta) % len(tabs)
	if next < 0 {
		next += len(tabs)
	}
	a.jumpToAgentTab(tabs[next].ID)
}

func (a *App) recordReturnAnchor(from workspace.Mode, fromProject string) {
	label := t("返回代码", "Back to Code")
	if from == workspace.Git {
		label = t("返回 Git", "Back to Git")
	}
	a.returnTo = returnAnchor{active: true, mode: from, projectID: fromProject, label: label}
}

// stampTurn remembers when the current turn began so the live row can count
// seconds; leaving the running states clears it for the next turn.
func (tab *Tab) stampTurn(status string) {
	if status == acpservice.StatusRunning || status == acpservice.StatusStarting {
		if tab.agentTurnMs == 0 {
			tab.agentTurnMs = time.Now().UnixMilli()
		}
		return
	}
	tab.agentTurnMs = 0
}

// agentStatusText is the status bar's label for a session.
func agentStatusText(status string) string {
	switch status {
	case acpservice.StatusStarting:
		return t("正在启动…", "Starting…")
	case acpservice.StatusRunning:
		return t("正在工作…", "Working…")
	case acpservice.StatusNeedsInput:
		return t("等待你的确认", "Waiting for your approval")
	case acpservice.StatusReady:
		return t("就绪", "Ready")
	case acpservice.StatusFailed:
		return t("失败", "Failed")
	case acpservice.StatusClosed:
		return t("已关闭", "Closed")
	case acpservice.StatusDormant:
		return t("历史快照（发消息自动继续）", "Snapshot (send to resume)")
	}
	return status
}

// agentErrorText adds the sign-in command when the failure is an agent that
// is not signed in, which is the one failure a user can fix on the spot.
func (a *App) agentErrorText(tab *Tab) string {
	message := tab.agentError
	lower := strings.ToLower(message)
	if strings.Contains(lower, "authentication required") || strings.Contains(lower, "(-32000)") {
		if hint := launch.ACPLoginHint(launch.Kind(tab.AgentKind)); hint != "" {
			message += " · " + t("先运行 ", "Run ") + hint + t(" 登录", " to sign in")
		}
	}
	return message
}

// stopMachineTabs ends only concrete tabs this window already controls.
// Never resolve/dial a missing backend, inspect other remote sessions or stop
// the shared remote daemon. The settings RPC enforces further use centrally.
func (a *App) stopMachineTabs(host string) {
	if a.runs == nil || host == "" {
		return
	}
	b := a.remoteBackendFor(host)
	if b == nil || b.transport == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	type stopResult struct {
		tab *Tab
		err error
	}
	tabs := a.runs.List()
	done := make(chan stopResult, len(tabs))
	n := 0
	for _, tab := range tabs {
		if tab.remote != host || tab.exited {
			continue
		}
		if tab.IsAgent() && tab.ID != "" && tab.agentStatus != "" && tab.agentStatus != acpservice.StatusClosed {
			n++
			go func(tab *Tab) {
				err := b.transport.rpc(ctx, protocol.MethodAgentClose, map[string]any{"id": tab.ID}, nil)
				done <- stopResult{tab, err}
			}(tab)
		} else if tab.daemon != nil && tab.daemon.id != "" && tab.daemon.client != nil {
			n++
			go func(tab *Tab) { err := tab.daemon.client.Kill(ctx, tab.daemon.id); done <- stopResult{tab, err} }(tab)
		}
	}
	for i := 0; i < n; i++ {
		select {
		case result := <-done:
			if result.err == nil {
				if result.tab.IsAgent() {
					result.tab.agentStatus = acpservice.StatusClosed
				} else {
					result.tab.exited = true
				}
			}
		case <-ctx.Done():
			return
		}
	}
}
