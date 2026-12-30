package channelsapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func restrictedCaller(extra ...string) *protocol.CallerContext {
	scopes := append(protocol.DefaultMobileScopes(), extra...)
	return &protocol.CallerContext{
		Kind:     protocol.CallerPairedDevice,
		DeviceID: "dev-driver",
		Scopes:   protocol.NormalizeScopes(scopes),
		ScopeRev: 2,
	}
}

func TestEditAndRerunRevertWorkspaceRequiresFilesWrite(t *testing.T) {
	svc := &Service{}
	raw := json.RawMessage(`{"channel_id":"ch-1","topic_id":"tp-1","message_id":42,"original":"old","text":"new","revert_workspace":true}`)

	ctx := protocol.WithCaller(context.Background(), restrictedCaller(protocol.ScopeChatSend))
	_, err := svc.editAndRerun(ctx, raw)
	if err == nil {
		t.Fatal("paired caller without files:write was allowed to revert workspace")
	}
	pe, ok := err.(*protocol.Error)
	if !ok || pe.Code != protocol.CodeForbiddenScope {
		t.Fatalf("editAndRerun error = %v, want forbidden_scope", err)
	}

	// A caller granted files:write passes the guard and reaches the hub/driver
	// layer (the nil driver error is returned, not forbidden_scope).
	store, err := channels.Open(filepath.Join(t.TempDir(), "channels.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc = &Service{store: store, hub: channels.NewHub(store, nil, nil)}
	granted := protocol.WithCaller(context.Background(), restrictedCaller(protocol.ScopeChatSend, protocol.ScopeFilesWrite))
	_, err = svc.editAndRerun(granted, raw)
	if err == nil {
		t.Fatal("expected editAndRerun to reach hub layer and fail without a driver")
	}
	if pe, ok := err.(*protocol.Error); ok && pe.Code == protocol.CodeForbiddenScope {
		t.Fatalf("caller with files:write was rejected by the guard: %v", err)
	}

	// Local callers are not subject to the paired-device guard.
	_, err = svc.editAndRerun(context.Background(), raw)
	if err == nil || (func() bool {
		pe, ok := err.(*protocol.Error)
		return ok && pe.Code == protocol.CodeForbiddenScope
	})() {
		t.Fatalf("local caller editAndRerun: %v", err)
	}
}

func TestEffectiveCallerTurnSuppressesAutoApproveAndAddsPolicies(t *testing.T) {
	req := channels.TurnRequest{
		Caller: restrictedCaller(),
		Member: channels.Member{Remote: "", AutoApprove: true},
	}
	auto, rules := effectiveCallerTurn(req, true, nil)
	if auto {
		t.Fatal("restricted caller missing execution scopes must suppress AutoApprove")
	}
	denies := map[policy.Capability]bool{}
	for _, r := range rules {
		denies[r.Deny] = true
	}
	for _, cap := range []policy.Capability{policy.CapWrite, policy.CapExec, policy.CapBuild, policy.CapInstall} {
		if !denies[cap] {
			t.Fatalf("missing deny rule for %s: %+v", cap, rules)
		}
	}

	// Read-only topics still keep their existing policies alongside caller rules.
	readRules := channels.ReadOnlyTurnPolicies("")
	auto, combined := effectiveCallerTurn(req, true, readRules)
	if auto {
		t.Fatal("restricted caller must suppress AutoApprove even with read-only policies")
	}
	if len(combined) <= len(readRules) {
		t.Fatalf("caller rules were not appended to read-only policies: %+v", combined)
	}

	// A caller granted every execution scope keeps AutoApprove and adds no rules.
	full := channels.TurnRequest{
		Caller: restrictedCaller(
			protocol.ScopeRuntimeControl,
			protocol.ScopeFilesWrite,
			protocol.ScopeGitWrite,
			protocol.ScopeTerminalUse,
		),
		Member: channels.Member{AutoApprove: true},
	}
	auto, rules = effectiveCallerTurn(full, true, nil)
	if !auto || len(rules) != 0 {
		t.Fatalf("fully scoped caller changed: auto=%v rules=%+v", auto, rules)
	}

	// Missing git:write only leaves git write commands blocked.
	noGit := channels.TurnRequest{
		Caller: restrictedCaller(protocol.ScopeRuntimeControl, protocol.ScopeFilesWrite, protocol.ScopeTerminalUse),
		Member: channels.Member{AutoApprove: true},
	}
	auto, rules = effectiveCallerTurn(noGit, true, nil)
	if auto {
		t.Fatal("caller missing git:write must suppress AutoApprove")
	}
	commitCaps, commitText := policy.ClassifyTool("git push origin main", "execute", []byte(`{"command":"git push origin main"}`), nil)
	if rule := policy.Check(rules, "", commitCaps, commitText); rule == nil {
		t.Fatalf("git push must be denied without git:write: %+v", rules)
	}
	statusCaps, statusText := policy.ClassifyTool("git status", "execute", []byte(`{"command":"git status"}`), nil)
	if rule := policy.Check(rules, "", statusCaps, statusText); rule != nil {
		t.Fatalf("git status must remain allowed with terminal:use: %+v", rule)
	}

	// Local callers are untouched.
	local := channels.TurnRequest{Member: channels.Member{AutoApprove: true}}
	auto, rules = effectiveCallerTurn(local, true, nil)
	if !auto || len(rules) != 0 {
		t.Fatalf("local caller must keep AutoApprove and no extra rules: auto=%v rules=%+v", auto, rules)
	}
}
