package aiapi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/completion"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const (
	// inlineEditDefaultTimeout bounds one inline edit request.
	inlineEditDefaultTimeout = 30 * time.Second
	// inlineEditMaxTimeout clamps a client-supplied deadline.
	inlineEditMaxTimeout = 60 * time.Second
)

// inlineEditSystemPrompt instructs the model to return only the replacement
// block inside <edit></edit> tags.
const inlineEditSystemPrompt = `You are an expert code editor assistant performing an in-place edit requested by the developer.
Input:
- <file_context>: read-only surrounding code in the file.
- <diagnostics>: optional compiler/LSP errors near the target code.
- <selected_code>: the exact code block to modify.
- <instruction>: what the developer wants changed.

Rules:
1. Return ONLY the replacement for <selected_code> inside <edit></edit> tags.
2. Output no markdown fences, no commentary, no explanation outside <edit></edit>.
3. Preserve surrounding indentation and style byte-for-byte where unchanged.
4. Keep the change minimal and strictly focused on <instruction>.`

// InlineEditParams is the request body of ai.inlineEdit. The client sends the
// already-sliced context around the selection, the selection itself, the
// instruction and any diagnostics; the daemon builds the prompt and calls the
// upstream model with its own key.
type InlineEditParams struct {
	Path          string             `json:"path,omitempty"`
	Language      string             `json:"language,omitempty"`
	ContextBefore string             `json:"contextBefore,omitempty"`
	ContextAfter  string             `json:"contextAfter,omitempty"`
	Diagnostics   string             `json:"diagnostics,omitempty"`
	SelectedCode  string             `json:"selectedCode"`
	Instruction   string             `json:"instruction"`
	Model         string             `json:"model,omitempty"`
	ChatURL       string             `json:"chatURL,omitempty"`
	TimeoutMS     int                `json:"timeoutMs,omitempty"`
	Settings      *ai.Settings       `json:"settings,omitempty"`
	Completion    *completion.Config `json:"completion,omitempty"`
}

// InlineEditResult is the cleaned replacement text for the selected region.
type InlineEditResult struct {
	Text string `json:"text"`
}

// InlineEdit answers ai.inlineEdit.
func (s *Service) InlineEdit(ctx context.Context, raw json.RawMessage) (any, error) {
	var p InlineEditParams
	if len(raw) == 0 || string(raw) == "null" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	if strings.TrimSpace(p.Instruction) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "instruction is required")
	}
	model, chatURL := resolveInlineEditEndpoints(&p)
	if model == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "inline edit model is not configured")
	}
	if chatURL == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "inline edit chat endpoint is not configured")
	}
	key := strings.TrimSpace(s.keyStore.Load())
	if key == "" {
		return nil, protocol.Errorf(protocol.CodeUnauthorized, "no AI key on this machine")
	}
	timeout := timeoutFromMS(p.TimeoutMS, inlineEditDefaultTimeout, inlineEditMaxTimeout)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rawAnswer, err := s.completion().NES(ctx, completion.NESRequest{
		Endpoint:    chatURL,
		Model:       model,
		Key:         key,
		System:      inlineEditSystemPrompt,
		User:        inlineEditUserPrompt(&p),
		MaxTokens:   max(len(p.SelectedCode)/2+512, 1024),
		Temperature: 0.1,
	}, 0)
	if err != nil {
		return nil, clientError(err)
	}
	cleaned := completion.CleanNES(rawAnswer)
	if cleaned == "" && strings.TrimSpace(rawAnswer) != "" {
		cleaned = strings.TrimSpace(rawAnswer)
	}
	return InlineEditResult{Text: cleaned}, nil
}

// inlineEditUserPrompt assembles the user message from the client-supplied
// context pieces, matching the prompt shape the model was tuned on.
func inlineEditUserPrompt(p *InlineEditParams) string {
	var user strings.Builder
	fmt.Fprintf(&user, "<file path=%q language=%q>\n<file_context>\n%s\n[... selected_code ...]\n%s\n</file_context>\n</file>\n",
		p.Path, p.Language, p.ContextBefore, p.ContextAfter)
	if p.Diagnostics != "" {
		user.WriteString("\n<diagnostics>\n" + p.Diagnostics + "\n</diagnostics>\n")
	}
	user.WriteString("\n<selected_code>\n" + p.SelectedCode + "\n</selected_code>\n")
	user.WriteString("\n<instruction>\n" + strings.TrimSpace(p.Instruction) + "\n</instruction>")
	return user.String()
}

// resolveInlineEditEndpoints resolves the model and chat endpoint from explicit
// fields, then completion overrides, then the AI settings block; this matches
// the desktop's resolution order (completion model wins over the general one).
func resolveInlineEditEndpoints(p *InlineEditParams) (model, chatURL string) {
	model = strings.TrimSpace(p.Model)
	if model == "" && p.Completion != nil {
		model = strings.TrimSpace(p.Completion.Model)
	}
	if model == "" && p.Settings != nil {
		model = strings.TrimSpace(p.Settings.Model)
	}
	chatURL = strings.TrimSpace(p.ChatURL)
	if chatURL == "" && p.Completion != nil {
		chatURL = strings.TrimSpace(p.Completion.ChatURL)
	}
	if chatURL == "" && p.Settings != nil {
		if resolved, err := p.Settings.ChatCompletionsURL(); err == nil {
			chatURL = resolved
		}
	}
	return model, chatURL
}
