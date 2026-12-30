package app

import (
	"context"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// aiResult is what ai.complete answers, read back through JSON because the
// daemon hands back its own type.
type aiResult struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

// aiKeyStatusResult is what ai.key.status and ai.key.set answer. It carries no
// key material: the daemon owns the key and never returns it.
type aiKeyStatusResult struct {
	Configured bool `json:"configured"`
}

// aiSettings reads the AI block of settings.json: the server, the model and
// the two knobs the page offers, which the request would otherwise ignore.
func (a *App) aiSettings() ai.Settings {
	settings := ai.DefaultSettings()
	if obj, ok := a.settingsValues["ai"].(map[string]any); ok {
		if v, ok := obj["baseURL"].(string); ok && v != "" {
			settings.BaseURL = v
		}
		if v, ok := obj["model"].(string); ok && v != "" {
			settings.Model = v
		}
		if v, ok := obj["temperature"].(float64); ok {
			settings.Temperature = v
		}
		if v, ok := obj["maxTokens"].(float64); ok {
			settings.MaxTokens = int(v)
		}
	}
	return settings
}

// aiKeyConfigured reports whether the daemon holds an AI API key. It never sees
// the key itself; a missing daemon link fails closed to "not configured".
func (a *App) aiKeyConfigured() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var out aiKeyStatusResult
	if err := a.daemonCall(ctx, protocol.MethodAIKeyStatus, map[string]any{}, &out); err != nil {
		return false
	}
	return out.Configured
}

// setAIKey asks the daemon to store or remove (empty key) the AI API key and
// returns the resulting configured state.
func (a *App) setAIKey(key string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	defer cancel()
	var out aiKeyStatusResult
	if err := a.daemonCall(ctx, protocol.MethodAIKeySet, map[string]any{"key": key}, &out); err != nil {
		return false, err
	}
	return out.Configured, nil
}

// aiComplete runs one AI request through the daemon and decodes its answer.
func (a *App) aiComplete(params map[string]any, timeout time.Duration) (aiResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var result aiResult
	if err := a.daemonCall(ctx, protocol.MethodAIComplete, params, &result); err != nil {
		return aiResult{}, err
	}
	return result, nil
}
