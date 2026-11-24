package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// RawOptions are the extra fields a prediction request carries.
type RawOptions struct {
	// Stop ends a reply at the first text that begins it.
	Stop []string
	// NoThinking turns reasoning off on a server that would otherwise think
	// before answering: a prediction has no time for that.
	NoThinking bool
}

// CompleteRaw sends a chat request and returns the reply exactly as sent: not
// trimmed, and empty is not an error, because a prediction may be nothing.
func (c *Client) CompleteRaw(
	ctx context.Context, endpoint, model, key string, messages []Message,
	temperature float64, maxTokens int, options RawOptions,
) (string, error) {
	endpoint, model, key, err := resolvePrediction(endpoint, model, key)
	if err != nil {
		return "", err
	}
	payload := map[string]any{
		"model":       model,
		"messages":    messages,
		"temperature": temperature,
		"max_tokens":  maxTokens,
	}
	if len(options.Stop) > 0 {
		payload["stop"] = options.Stop
	}
	thinking := options.NoThinking && thinkingOffEndpoint(endpoint) && !thinkingRefused(endpoint, model)
	if thinking {
		// The field name is DeepSeek's own, and the opencode gateway passes it
		// through to the same models: a strict OpenAI-compatible server answers
		// a request that carries it with a 400.
		payload["thinking"] = map[string]string{"type": "disabled"}
	}
	data, err := c.post(ctx, endpoint, key, payload)
	if err != nil && thinking && refusesThinking(err) {
		// A gateway in front of many models serves some that do not take the
		// field: ask again without it, and stop sending it to this one.
		rememberThinkingRefused(endpoint, model)
		delete(payload, "thinking")
		data, err = c.post(ctx, endpoint, key, payload)
	}
	if err != nil {
		return "", err
	}
	return replyText(data)
}

// CompleteFIM fills the gap between a prompt and a suffix. It goes to a
// completions endpoint, which answers with the text itself rather than a chat
// message, and an empty answer is not an error.
func (c *Client) CompleteFIM(
	ctx context.Context, endpoint, model, key, prompt, suffix string,
	temperature float64, maxTokens int, stop []string,
) (string, error) {
	endpoint, model, key, err := resolvePrediction(endpoint, model, key)
	if err != nil {
		return "", err
	}
	payload := map[string]any{
		"model":       model,
		"prompt":      prompt,
		"suffix":      suffix,
		"max_tokens":  maxTokens,
		"temperature": temperature,
	}
	if len(stop) > 0 {
		payload["stop"] = stop
	}
	data, err := c.post(ctx, endpoint, key, payload)
	if err != nil {
		return "", err
	}
	var decoded struct {
		Choices []struct {
			Text    string `json:"text"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return "", &Error{Kind: ErrorMalformed, Err: err}
	}
	if len(decoded.Choices) == 0 {
		return "", &Error{Kind: ErrorMalformed}
	}
	choice := decoded.Choices[0]
	if choice.Text != "" {
		return choice.Text, nil
	}
	// Some servers answer a completions request with a chat-shaped choice.
	text, err := contentText(choice.Message.Content)
	if err != nil {
		return "", &Error{Kind: ErrorMalformed, Err: err}
	}
	return text, nil
}

// resolvePrediction checks the three things a prediction request needs before
// sending: a model, an http(s) endpoint, and a key.
func resolvePrediction(endpoint, model, key string) (string, string, string, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		return "", "", "", &Error{Kind: ErrorNotConfigured}
	}
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		if err == nil {
			err = ErrInvalidURL
		}
		return "", "", "", &Error{Kind: ErrorInvalidURL, Err: err}
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", "", "", &Error{Kind: ErrorMissingKey}
	}
	return parsed.String(), model, key, nil
}

// refusedThinking holds the endpoint and model pairs that answered the field
// with a 400: they are asked again for the rest of the run without it.
var refusedThinking sync.Map

// thinkingRefused reports whether a model on an endpoint already turned the
// field down.
func thinkingRefused(endpoint, model string) bool {
	_, refused := refusedThinking.Load(endpoint + "\x00" + model)
	return refused
}

// rememberThinkingRefused stops sending the field to that model.
func rememberThinkingRefused(endpoint, model string) {
	refusedThinking.Store(endpoint+"\x00"+model, struct{}{})
}

// refusesThinking reports a 400 that names the field: the model's server does
// not take it, which is the one failure asking again without it can fix.
func refusesThinking(err error) bool {
	var refusal *Error
	if !errors.As(err, &refusal) || refusal.Kind != ErrorHTTPStatus || refusal.Status != http.StatusBadRequest {
		return false
	}
	return strings.Contains(strings.ToLower(refusal.Body), "thinking")
}

// thinkingOffEndpoint reports whether a server takes the DeepSeek field that
// turns thinking off, which a prediction needs to arrive in time: DeepSeek
// itself, and the opencode gateway in front of the same models.
func thinkingOffEndpoint(endpoint string) bool {
	endpoint = strings.ToLower(endpoint)
	return strings.Contains(endpoint, "deepseek") || strings.Contains(endpoint, "opencode")
}

// replyText reads a chat answer without judging it: trimming, and whether an
// empty answer is acceptable, is the caller's decision.
func replyText(data []byte) (string, error) {
	var decoded chatResponse
	if err := json.Unmarshal(data, &decoded); err != nil {
		return "", &Error{Kind: ErrorMalformed, Err: err}
	}
	if len(decoded.Choices) == 0 {
		return "", &Error{Kind: ErrorMalformed}
	}
	text, err := contentText(decoded.Choices[0].Message.Content)
	if err != nil {
		return "", &Error{Kind: ErrorMalformed, Err: err}
	}
	return text, nil
}
