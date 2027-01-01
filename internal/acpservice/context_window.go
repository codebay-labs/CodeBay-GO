package acpservice

import (
	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/contextlaunch"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

// syncCodexContextWindow binds the executor's catalog or real runtime usage
// to the currently advertised Codex model. ACP usage has no model field, so
// do not attach it to a different model after a mid-turn configuration switch.
func (s *Service) syncCodexContextWindow(sess *Session, reported int) {
	if launch.Kind(sess.agent) != launch.Codex {
		return
	}
	sess.contextModelMu.Lock()
	defer sess.contextModelMu.Unlock()
	sess.mu.Lock()
	if !sess.builtinContext || sess.closed || sess.retired {
		sess.mu.Unlock()
		return
	}
	model := sess.contextModel
	if option, ok := acp.FindConfig(sess.config, "model"); ok && option.CurrentValue != "" {
		model = contextlaunch.CodexWireModelName(option.CurrentValue)
		if model == "" {
			// Keep a provider-specific opaque selector unequal to every
			// official catalog slug. The route must not inherit its old window.
			model = option.CurrentValue
		}
	}
	changed := model != sess.contextModel
	catalog := sess.contextCatalog
	active := sess.status == StatusRunning || sess.status == StatusNeedsInput
	if active && (model == "" || model != sess.contextTurnModel) {
		reported = 0
	}
	sess.contextModel = model
	sess.mu.Unlock()
	if model == "" || (!changed && reported == 0) {
		return
	}
	upd := ContextRouteUpdate{Model: model}
	if changed {
		initial := catalog.Resolve(model)
		upd.Window = initial.Window
		upd.MaxOutput = initial.MaxOutput
	}
	// A composite selector does not identify one model in the wire protocol.
	// Never borrow a numeric budget from the provider's other model.
	if contextlaunch.CodexWireModelName(model) != model {
		reported = 0
	}
	if reported >= 1024 && reported <= 1<<30 {
		upd.Window = reported
	}
	if engine := s.getContextEngine(); engine != nil {
		_ = engine.UpdateRoute(sess.id, upd)
	}
}
