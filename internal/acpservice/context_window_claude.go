package acpservice

import (
	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/contextlaunch"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

// syncClaudeContextWindow preserves the actual ACP selection signature.
// Claude Code removes [1m] on the wire; the route matches only that declared
// exact model, and switching [1m] off or switching providers clears its budget.
func (s *Service) syncClaudeContextWindow(sess *Session, reported int) {
	if launch.Kind(sess.agent) != launch.Claude {
		return
	}
	sess.contextModelMu.Lock()
	defer sess.contextModelMu.Unlock()
	sess.mu.Lock()
	if !sess.builtinContext || sess.closed || sess.retired {
		sess.mu.Unlock()
		return
	}
	opt, ok := acp.FindConfig(sess.config, "model")
	if !ok || opt.CurrentValue == "" {
		sess.mu.Unlock()
		return
	}
	model := contextlaunch.ClaudeModelSelector(opt.CurrentValue)
	changed := model != sess.contextModel
	// The usage_update does not name the model. It is only attributable
	// when the actual selection has not changed since this turn began.
	if model == "" || model != sess.contextTurnModel {
		reported = 0
	}
	sess.contextModel = model
	sess.mu.Unlock()
	if model == "" || (!changed && reported == 0) {
		return
	}
	upd := ContextRouteUpdate{Model: model}
	if changed {
		_, upd.Window = contextlaunch.ClaudeDeclaredModelWindow(model)
	}
	if reported >= 1024 && reported <= 1<<30 {
		upd.Window = reported
	}
	if engine := s.getContextEngine(); engine != nil {
		_ = engine.UpdateRoute(sess.id, upd)
	}
}
