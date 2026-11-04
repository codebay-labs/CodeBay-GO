package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/aiapi"
)

// aiResult is what ai.complete answers, read back through JSON because the
// service hands back its own type.
type aiResult struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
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

// aiComplete runs one AI request and decodes its answer.
func (a *App) aiComplete(params map[string]any, timeout time.Duration) (aiResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	raw, err := json.Marshal(params)
	if err != nil {
		return aiResult{}, err
	}
	reply, err := aiapi.New().Complete(ctx, raw)
	if err != nil {
		return aiResult{}, err
	}
	encoded, err := json.Marshal(reply)
	if err != nil {
		return aiResult{}, err
	}
	var result aiResult
	if err := json.Unmarshal(encoded, &result); err != nil {
		return aiResult{}, err
	}
	return result, nil
}
