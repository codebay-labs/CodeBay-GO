package channels

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// callerFromContext returns a defensive snapshot of a restricted caller, or
// nil when the call is not bound to a paired device.
func callerFromContext(ctx context.Context) *protocol.CallerContext {
	caller, ok := protocol.CallerFromContext(ctx)
	if !ok || !caller.IsRestricted() {
		return nil
	}
	return caller.Clone()
}

// withCaller attaches caller to ctx, preserving nil as "unrestricted".
func withCaller(ctx context.Context, caller *protocol.CallerContext) context.Context {
	if caller == nil {
		return ctx
	}
	return protocol.WithCaller(ctx, caller)
}

func cloneCaller(caller *protocol.CallerContext) *protocol.CallerContext {
	if caller == nil {
		return nil
	}
	return caller.Clone()
}

// CallerNeedsApprovalGuard reports whether a restricted paired device lacks
// any execution scope that would otherwise allow AutoApprove to run unchecked.
func CallerNeedsApprovalGuard(caller *protocol.CallerContext) bool {
	if !caller.IsRestricted() {
		return false
	}
	for _, scope := range []string{
		protocol.ScopeRuntimeControl,
		protocol.ScopeFilesWrite,
		protocol.ScopeGitWrite,
		protocol.ScopeTerminalUse,
	} {
		if !caller.HasScope(scope) {
			return true
		}
	}
	return false
}

// gitWriteCommands lists git subcommands that mutate repository or remote
// state. They are matched as case-insensitive substrings of the tool call text.
var gitWriteCommands = []string{
	"git add",
	"git am",
	"git apply",
	"git branch -d",
	"git branch -D",
	"git branch -m",
	"git checkout",
	"git cherry-pick",
	"git clean",
	"git commit",
	"git config",
	"git init",
	"git merge",
	"git mv",
	"git pull",
	"git push",
	"git rebase",
	"git remote add",
	"git remote remove",
	"git remote set-url",
	"git reset",
	"git restore",
	"git revert",
	"git rm",
	"git stash",
	"git submodule",
	"git switch",
	"git tag -d",
	"git tag --delete",
	"git worktree add",
	"git worktree remove",
	"git worktree prune",
}

// CallerTurnPolicies derives hard turn prohibitions from a paired device's
// missing scopes. They are appended to turn policies so acpservice refuses the
// corresponding tool calls before AutoApprove is consulted.
func CallerTurnPolicies(remote string, caller *protocol.CallerContext) []policy.Rule {
	if !caller.IsRestricted() {
		return nil
	}
	var rules []policy.Rule
	if !caller.HasScope(protocol.ScopeFilesWrite) {
		rules = append(rules, policy.Rule{
			Remote: remote,
			Deny:   policy.CapWrite,
			Why:    "该调用方缺少 files:write 授权，禁止修改文件",
		})
	}
	if !caller.HasScope(protocol.ScopeTerminalUse) {
		rules = append(rules,
			policy.Rule{Remote: remote, Deny: policy.CapExec, Why: "该调用方缺少 terminal:use 授权，禁止执行命令"},
			policy.Rule{Remote: remote, Deny: policy.CapBuild, Why: "该调用方缺少 terminal:use 授权，禁止编译或测试"},
			policy.Rule{Remote: remote, Deny: policy.CapInstall, Why: "该调用方缺少 terminal:use 授权，禁止安装依赖"},
		)
	}
	if !caller.HasScope(protocol.ScopeGitWrite) {
		for _, cmd := range gitWriteCommands {
			rules = append(rules, policy.Rule{
				Remote: remote,
				Deny:   policy.CapExec,
				Match:  cmd,
				Why:    "该调用方缺少 git:write 授权，禁止执行 Git 写操作",
			})
		}
	}
	return rules
}

// AuthzAuditEvent is one structured record emitted when a restricted caller is
// denied by the chat-to-execution guard.
type AuthzAuditEvent struct {
	Time         string `json:"time"`
	Kind         string `json:"kind"`
	Tool         string `json:"tool,omitempty"`
	DeviceID     string `json:"device_id"`
	ScopeRev     uint64 `json:"scope_rev"`
	Action       string `json:"action"`
	MissingScope string `json:"missing_scope"`
	TopicID      string `json:"topic_id"`
}

// SetAuditSink installs an optional observer for structured authorization
// denials. Production always logs the event as JSON.
func (h *Hub) SetAuditSink(fn func(AuthzAuditEvent)) {
	h.auditMu.Lock()
	h.auditSink = fn
	h.auditMu.Unlock()
}

func (h *Hub) recordAuthzDenial(ev AuthzAuditEvent) {
	if ev.Time == "" {
		ev.Time = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if ev.Kind == "" {
		ev.Kind = "mcp_forbidden_scope"
	}
	raw, err := json.Marshal(ev)
	if err == nil {
		log.Printf("channel_authz_denied %s", raw)
	}
	h.auditMu.Lock()
	sink := h.auditSink
	h.auditMu.Unlock()
	if sink != nil {
		sink(ev)
	}
}

// activeTurnCaller returns the paired-device caller bound to the active turn
// identified by ticket t, or nil when the turn is inactive or unconstrained.
func (h *Hub) activeTurnCaller(t channelmcp.Ticket) *protocol.CallerContext {
	if t.Turn <= 0 {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	live := h.live[t.ID]
	if live == nil || (t.Attempt != "" && live.attempt != t.Attempt) || live.activeMsgID != t.Turn ||
		live.state != MemberRunning || live.finishing || live.interrupting {
		return nil
	}
	return cloneCaller(live.caller)
}

// cronActionRequiresControl reports whether a cron_manage action mutates
// scheduled tasks and therefore requires runtime:control for paired devices.
func cronActionRequiresControl(action string) bool {
	switch strings.TrimSpace(action) {
	case "list", "runs":
		return false
	}
	return true
}

// requireMCPCallerScope enforces a scope on a paired-device turn and records a
// structured denial when the scope is missing.
func (h *Hub) requireMCPCallerScope(caller *protocol.CallerContext, tool, action, scope, topicID string) error {
	if caller == nil || !caller.IsRestricted() || caller.HasScope(scope) {
		return nil
	}
	h.recordAuthzDenial(AuthzAuditEvent{
		Kind:         "mcp_forbidden_scope",
		Tool:         tool,
		DeviceID:     caller.DeviceID,
		ScopeRev:     caller.ScopeRev,
		Action:       action,
		MissingScope: scope,
		TopicID:      topicID,
	})
	return protocol.Errorf(protocol.CodeForbiddenScope, "missing scope %s for %s", scope, tool)
}
