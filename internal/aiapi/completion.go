package aiapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/completion"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const (
	// completionDefaultTimeout bounds one next-edit or continuation request.
	completionDefaultTimeout = 6 * time.Second
	// completionMaxTimeout clamps a client-supplied deadline so a disconnected
	// client cannot leave a slow upstream request running in the daemon.
	completionMaxTimeout = 30 * time.Second
)

// CompletionParams is the request body of ai.completion. The daemon resolves
// the API key from its own store; the client only supplies the request shape
// and, optionally, the settings it wants the endpoints resolved from.
type CompletionParams struct {
	// Mode is "nes" (next edit) or "fim" (fill in the middle).
	Mode string `json:"mode"`
	// Model overrides the settings model when non-empty.
	Model string `json:"model,omitempty"`
	// ChatURL is the chat-completions endpoint; NES and the FIM chat fallback
	// both post there.
	ChatURL string `json:"chatURL,omitempty"`
	// FIMURL is the native completions endpoint, when the server has one.
	FIMURL string `json:"fimURL,omitempty"`
	// Temperature is passed to the upstream request.
	Temperature float64 `json:"temperature,omitempty"`
	// NESUser is the assembled NES prompt (the daemon does not rebuild it from
	// editor state it cannot see).
	NESUser string `json:"nesUser,omitempty"`
	// RegionText is the source region the next edit may rewrite.
	RegionText string `json:"regionText,omitempty"`
	// MaxChangedLines bounds how many lines a next edit may rewrite; zero
	// falls back to the completion config or its default.
	MaxChangedLines int `json:"maxChangedLines,omitempty"`
	// AllowFIMFallback lets an unusable or failed NES answer fall back to a
	// continuation. The client decides from its router and caret position.
	AllowFIMFallback bool `json:"allowFIMFallback,omitempty"`
	// FIMPrompt and Suffix carry the continuation prompt the client built.
	FIMPrompt string `json:"fimPrompt,omitempty"`
	Suffix    string `json:"suffix,omitempty"`
	// MaxTokens and Stop bound the continuation answer.
	MaxTokens int      `json:"maxTokens,omitempty"`
	Stop      []string `json:"stop,omitempty"`
	// TimeoutMS is optional; the daemon clamps it to completionMaxTimeout.
	TimeoutMS int `json:"timeoutMs,omitempty"`
	// Settings and Config are optional fallbacks for resolving missing model
	// and endpoint fields.
	Settings *ai.Settings       `json:"settings,omitempty"`
	Config   *completion.Config `json:"config,omitempty"`
}

// CompletionResult is the answer of ai.completion. Mode reports which endpoint
// produced the text; FIMUnavailable reports whether this server is known to
// lack a native completions route (so the client can explain the latency).
type CompletionResult struct {
	Text           string          `json:"text"`
	Mode           completion.Mode `json:"mode"`
	FIMUnavailable bool            `json:"fimUnavailable,omitempty"`
}

// Completion answers ai.completion: a next-edit prediction with an optional
// continuation fallback, or a plain continuation. All upstream HTTP calls and
// the per-server FIM availability state stay in the daemon.
func (s *Service) Completion(ctx context.Context, raw json.RawMessage) (any, error) {
	var p CompletionParams
	if len(raw) == 0 || string(raw) == "null" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	mode := strings.ToLower(strings.TrimSpace(p.Mode))
	if mode == "" {
		mode = string(completion.ModeFIM)
	}
	if mode != string(completion.ModeNES) && mode != string(completion.ModeFIM) {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "unknown completion mode %q", p.Mode)
	}
	model, chatURL, fimURL := resolveCompletionEndpoints(&p)
	if model == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "completion model is not configured")
	}
	if mode == string(completion.ModeNES) && chatURL == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "completion chat endpoint is not configured")
	}
	if mode == string(completion.ModeFIM) && chatURL == "" && fimURL == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "completion endpoints are not configured")
	}
	key := strings.TrimSpace(s.keyStore.Load())
	if key == "" {
		return nil, protocol.Errorf(protocol.CodeUnauthorized, "no AI key on this machine")
	}
	maxChangedLines := p.MaxChangedLines
	if maxChangedLines <= 0 {
		maxChangedLines = completion.DefaultConfig().NES.MaxChangedLines
		if p.Config != nil && p.Config.NES.MaxChangedLines > 0 {
			maxChangedLines = p.Config.NES.MaxChangedLines
		}
	}
	temperature := p.Temperature
	if p.Config != nil && temperature == 0 {
		temperature = p.Config.Temperature
	}
	maxTokens := p.MaxTokens
	if maxTokens <= 0 {
		maxTokens = completion.DefaultConfig().FIM.MaxTokensMulti
	}
	timeout := timeoutFromMS(p.TimeoutMS, completionDefaultTimeout, completionMaxTimeout)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := s.completion()

	if mode == string(completion.ModeNES) {
		answer, err := client.NES(ctx, completion.NESRequest{
			Endpoint:    chatURL,
			Model:       model,
			Key:         key,
			System:      completion.NESSystem,
			User:        p.NESUser,
			MaxTokens:   completion.NESMaxTokens(p.RegionText),
			Temperature: temperature,
		}, 0)
		if err == nil && nesRegionUsable(p.RegionText, completion.CleanNES(answer), maxChangedLines) {
			return CompletionResult{
				Text:           answer,
				Mode:           completion.ModeNES,
				FIMUnavailable: s.fimIsUnavailable(fimURL),
			}, nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, clientError(ctxErr)
		}
		if !p.AllowFIMFallback {
			// A caller that ruled out a continuation (auto mode mid-line) gets
			// the NES error, or an empty answer when NES simply had no edit.
			if err != nil {
				return nil, clientError(err)
			}
			return CompletionResult{
				Text:           "",
				Mode:           completion.ModeNES,
				FIMUnavailable: s.fimIsUnavailable(fimURL),
			}, nil
		}
	}

	fimUnavailable := s.fimIsUnavailable(fimURL)
	if !fimUnavailable && fimURL != "" {
		answer, err := client.FIM(ctx, completion.FIMRequest{
			Endpoint:    fimURL,
			Model:       model,
			Key:         key,
			Prompt:      p.FIMPrompt,
			Suffix:      p.Suffix,
			MaxTokens:   maxTokens,
			Temperature: temperature,
			Stop:        p.Stop,
		}, 0)
		if err == nil {
			return CompletionResult{Text: answer, Mode: completion.ModeFIM, FIMUnavailable: false}, nil
		}
		if !missingFIMEndpoint(err) {
			return nil, clientError(err)
		}
		// A server without a completions endpoint (some gateways answer 404 or
		// 405 at that route) continues over chat from here on; the verdict is
		// remembered per endpoint URL.
		s.markFIMUnavailable(fimURL)
		fimUnavailable = true
	}
	if chatURL == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "no chat endpoint to continue from")
	}
	answer, err := client.FIMChat(ctx, completion.FIMRequest{
		Endpoint:    chatURL,
		Model:       model,
		Key:         key,
		Prompt:      p.FIMPrompt,
		Suffix:      p.Suffix,
		MaxTokens:   maxTokens,
		Temperature: temperature,
		Stop:        p.Stop,
	}, 0)
	if err != nil {
		return nil, clientError(err)
	}
	return CompletionResult{Text: answer, Mode: completion.ModeFIM, FIMUnavailable: fimUnavailable}, nil
}

// resolveCompletionEndpoints fills missing model and endpoint fields from the
// optional settings and completion config, matching the desktop's resolution
// order: explicit fields, then completion overrides, then the AI server base
// URL with the path each protocol needs.
func resolveCompletionEndpoints(p *CompletionParams) (model, chatURL, fimURL string) {
	model = strings.TrimSpace(p.Model)
	if model == "" && p.Config != nil {
		model = strings.TrimSpace(p.Config.Model)
	}
	if model == "" && p.Settings != nil {
		model = strings.TrimSpace(p.Settings.Model)
	}
	chatURL = strings.TrimSpace(p.ChatURL)
	if chatURL == "" && p.Config != nil {
		chatURL = strings.TrimSpace(p.Config.ChatURL)
	}
	if chatURL == "" && p.Settings != nil {
		if resolved, err := p.Settings.ChatCompletionsURL(); err == nil {
			chatURL = resolved
		}
	}
	fimURL = strings.TrimSpace(p.FIMURL)
	if fimURL == "" && p.Config != nil {
		fimURL = strings.TrimSpace(p.Config.FIMURL)
	}
	if fimURL == "" && p.Settings != nil {
		fimURL = completion.FIMEndpointFor(p.Settings.BaseURL)
	}
	return model, chatURL, fimURL
}

// nesRegionUsable reports whether a cleaned next-edit answer is a usable small
// edit of the region rather than an unchanged echo or a whole-region rewrite.
func nesRegionUsable(regionText, predicted string, maxChangedLines int) bool {
	if predicted == "" {
		return false
	}
	oldLines := completion.Lines(regionText)
	newLines := completion.Lines(predicted)
	if n := len(newLines); n > 0 && newLines[n-1] == "" {
		// A reply ending with a newline ends where the region does; the
		// phantom last line is not one.
		newLines = newLines[:n-1]
	}
	middle := completion.MiddleDiff(oldLines, newLines)
	return !middle.Unchanged() && !middle.Rewrite(maxChangedLines, len(oldLines))
}

// missingFIMEndpoint reports a server that cannot continue from a completions
// endpoint: 404, or 405 for a route it names but does not accept.
func missingFIMEndpoint(err error) bool {
	var failure *ai.Error
	if !errors.As(err, &failure) || failure.Kind != ai.ErrorHTTPStatus {
		return false
	}
	return failure.Status == http.StatusNotFound || failure.Status == http.StatusMethodNotAllowed
}

// fimIsUnavailable reports whether the daemon has already learned that the
// given FIM endpoint answers 404/405.
func (s *Service) fimIsUnavailable(fimURL string) bool {
	if fimURL == "" {
		return false
	}
	s.fimMu.Lock()
	defer s.fimMu.Unlock()
	return s.fimUnavailable[fimURL]
}

// markFIMUnavailable remembers a 404/405 verdict for that exact FIM URL only.
func (s *Service) markFIMUnavailable(fimURL string) {
	if fimURL == "" {
		return
	}
	s.fimMu.Lock()
	defer s.fimMu.Unlock()
	if s.fimUnavailable == nil {
		s.fimUnavailable = map[string]bool{}
	}
	s.fimUnavailable[fimURL] = true
}

// completion returns the completion client, or a fresh default one for tests
// that construct Service literals without New.
func (s *Service) completion() *completion.Client {
	if s.completionClient != nil {
		return s.completionClient
	}
	return completion.NewClient()
}

// timeoutFromMS converts an optional millisecond deadline into a duration,
// applying a default for zero and a hard ceiling for oversized values.
func timeoutFromMS(ms int, fallback, ceiling time.Duration) time.Duration {
	if ms <= 0 {
		return fallback
	}
	d := time.Duration(ms) * time.Millisecond
	if d > ceiling {
		return ceiling
	}
	return d
}
