package completion

import (
	"context"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ai"
)

// Client asks a server for one prediction. It is the thin end of internal/ai:
// the prediction endpoints take the same auth and report the same error kinds.
type Client struct {
	ai *ai.Client
}

// NewClient returns a prediction client.
func NewClient() *Client { return &Client{ai: ai.NewClient()} }

// FIMRequest is one continuation request.
type FIMRequest struct {
	Endpoint    string
	Model       string
	Key         string
	Prompt      string
	Suffix      string
	MaxTokens   int
	Temperature float64
	Stop        []string
}

// FIM returns the text that fills the gap between prompt and suffix, "" when the
// server had nothing to add.
func (c *Client) FIM(ctx context.Context, request FIMRequest, timeout time.Duration) (string, error) {
	client := *c.ai
	client.Timeout = timeout
	return client.CompleteFIM(ctx, request.Endpoint, request.Model, request.Key,
		request.Prompt, request.Suffix, request.Temperature, request.MaxTokens, request.Stop)
}

// FIMChat asks a chat endpoint for the continuation a completions endpoint
// would give, and is what a server without one answers: its prompt carries the
// suffix after the cursor marker, and the reply is only the text to insert.
func (c *Client) FIMChat(ctx context.Context, request FIMRequest, timeout time.Duration) (string, error) {
	client := *c.ai
	client.Timeout = timeout
	return client.CompleteRaw(ctx, request.Endpoint, request.Model, request.Key,
		[]ai.Message{
			{Role: "system", Content: FIMChatSystem},
			{Role: "user", Content: FIMChatUser(request.Prompt, request.Suffix)},
		}, request.Temperature, request.MaxTokens, ai.RawOptions{Stop: request.Stop, NoThinking: true})
}

// NESRequest is one next-edit request.
type NESRequest struct {
	Endpoint    string
	Model       string
	Key         string
	System      string
	User        string
	MaxTokens   int
	Temperature float64
}

// NES returns the region a next-edit prediction rewrote, exactly as sent.
func (c *Client) NES(ctx context.Context, request NESRequest, timeout time.Duration) (string, error) {
	client := *c.ai
	client.Timeout = timeout
	return client.CompleteRaw(ctx, request.Endpoint, request.Model, request.Key,
		[]ai.Message{
			{Role: "system", Content: request.System},
			{Role: "user", Content: request.User},
		}, request.Temperature, request.MaxTokens, ai.RawOptions{Stop: []string{"</edit>"}, NoThinking: true})
}

// NESMaxTokens is the answer budget of a region: it may rewrite a little more
// than it was given, but not much, and never the ceiling.
func NESMaxTokens(region string) int {
	tokens := int(float64(len(region))/3.5*1.3) + 16
	return min(max(tokens, 64), 1024)
}
