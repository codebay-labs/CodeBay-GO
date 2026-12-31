package acpservice

import (
	"context"
	"errors"

	"github.com/codebay-labs/codebay-go/internal/contextengine"
)

type builtinContextEngine struct {
	engine *contextengine.Engine
}

// NewBuiltinContextEngine adapts the in-daemon context engine to the ACP
// service interface. The daemon owns the engine lifetime and Close call.
func NewBuiltinContextEngine(engine *contextengine.Engine) ContextEngine {
	return &builtinContextEngine{engine: engine}
}

func (b *builtinContextEngine) OpenRoute(ctx context.Context, opts ContextRouteOptions) (ContextRoute, error) {
	if b == nil || b.engine == nil {
		return nil, errors.New("context-engine: engine not configured")
	}
	rt, err := b.engine.OpenRoute(ctx, contextengine.RouteOptions{
		SessionID:  opts.SessionID,
		ProviderID: opts.ProviderID,
		Agent:      opts.Agent,
		Protocol:   opts.Protocol,
		WorkDir:    opts.WorkDir,
		Model:      opts.Model,
		Window:     opts.Window,
		MaxOutput:  opts.MaxOutput,
		Tools:      opts.Tools,
	})
	if err != nil {
		return nil, err
	}
	return rt, nil
}

func (b *builtinContextEngine) UpdateRoute(sessionID string, opts ContextRouteUpdate) error {
	if b == nil || b.engine == nil {
		return errors.New("context-engine: engine not configured")
	}
	return b.engine.UpdateRoute(sessionID, contextengine.RouteUpdate{
		ProviderID: opts.ProviderID,
		Model:      opts.Model,
		Window:     opts.Window,
		MaxOutput:  opts.MaxOutput,
		Tools:      opts.Tools,
	})
}

func (b *builtinContextEngine) CloseRoute(sessionID string) {
	if b == nil || b.engine == nil {
		return
	}
	b.engine.CloseRoute(sessionID)
}

func (b *builtinContextEngine) Usage(ctx context.Context, q ContextUsageQuery) ContextReading {
	if b == nil || b.engine == nil {
		return ContextReading{}
	}
	r := b.engine.Usage(ctx, contextengine.UsageQuery{
		SessionID:  q.SessionID,
		ProviderID: q.ProviderID,
		Start:      q.Start,
		End:        q.End,
	})
	return ContextReading{
		Folds: r.Folds, StorageBytes: r.StorageBytes, Health: r.Health, Reason: r.Reason, ProxyUsage: r.ProxyUsage, Window: r.Window, Input: r.Input,
		Output:      r.Output,
		Compression: r.Compression,
		Recovery:    r.Recovery,
	}
}

func (b *builtinContextEngine) Close() error {
	if b == nil || b.engine == nil {
		return nil
	}
	return b.engine.Close()
}
