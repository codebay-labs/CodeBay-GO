package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/proxyconfig"
)

// RequestTimeout bounds one request. Generous because a slow server is not a
// broken one, finite because a server that never answers must not hang a feature.
const RequestTimeout = 120 * time.Second

// ErrorKind names what went wrong, so a caller can pick the message to show.
type ErrorKind string

// The failures a caller can tell apart.
const (
	// ErrorNotConfigured: no usable server or model.
	ErrorNotConfigured ErrorKind = "notConfigured"
	// ErrorMissingKey: no API key.
	ErrorMissingKey ErrorKind = "missingAPIKey"
	// ErrorInvalidURL: the base URL cannot carry a request.
	ErrorInvalidURL ErrorKind = "invalidURL"
	// ErrorHTTPStatus: a non-2xx answer, whose body Error carries.
	ErrorHTTPStatus ErrorKind = "httpStatus"
	// ErrorMalformed: the reply was not the expected shape, or was empty.
	ErrorMalformed ErrorKind = "malformedResponse"
	// ErrorNetwork: no answer arrived.
	ErrorNetwork ErrorKind = "network"
	// ErrorTimeout: the request ran past its deadline.
	ErrorTimeout ErrorKind = "timeout"
)

// kindText is what a kind says when the server gave no words of its own.
var kindText = map[ErrorKind]string{
	ErrorNotConfigured: "ai: server and model are not configured",
	ErrorMissingKey:    "ai: no API key",
	ErrorInvalidURL:    "ai: base URL is not a usable http(s) URL",
	ErrorMalformed:     "ai: server answered with something this build cannot read",
	ErrorNetwork:       "ai: request failed before the server answered",
	ErrorTimeout:       "ai: request timed out",
}

// Error is one failed request. Status and Body are set only for an HTTP refusal.
type Error struct {
	Kind   ErrorKind
	Status int
	// Body is the beginning of the refusal: a quota, an unknown model and an
	// expired key are explained there.
	Body string
	Err  error
}

// Error describes the failure, with the server's own words when it refused.
func (e *Error) Error() string {
	if e.Kind != ErrorHTTPStatus {
		if text, ok := kindText[e.Kind]; ok {
			return text
		}
		if e.Err != nil {
			return "ai: " + e.Err.Error()
		}
		return "ai: request failed"
	}
	if e.Body == "" {
		return fmt.Sprintf("ai: server refused the request (%d)", e.Status)
	}
	return fmt.Sprintf("ai: server refused the request (%d): %s",
		e.Status, truncateForError(e.Body))
}

// Unwrap exposes the transport error, so callers can inspect it.
func (e *Error) Unwrap() error { return e.Err }

// Message is one turn of a chat request.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Client sends non-streaming chat completions to an OpenAI-compatible server.
// The zero value uses RequestTimeout.
type Client struct {
	// Timeout overrides RequestTimeout when positive.
	Timeout time.Duration
}

// httpClient is shared so requests reuse connections; the deadline lives on the
// request's context, which also bounds reading the body.
var httpClient = &http.Client{Transport: proxyconfig.Transport()}

// NewClient returns a client with the default timeout.
func NewClient() *Client { return &Client{} }

// Complete sends a system instruction and a user prompt and returns the trimmed
// reply.
func (c *Client) Complete(
	ctx context.Context, settings Settings, system, prompt, key string,
) (string, error) {
	return c.CompleteMessages(ctx, settings, []Message{
		{Role: "system", Content: system},
		{Role: "user", Content: prompt},
	}, key)
}

// CompleteMessages sends a whole conversation. An empty reply is an error: every
// caller puts the answer into a field the user is about to commit.
func (c *Client) CompleteMessages(
	ctx context.Context, settings Settings, messages []Message, key string,
) (string, error) {
	model := strings.TrimSpace(settings.Model)
	if model == "" {
		return "", &Error{Kind: ErrorNotConfigured}
	}
	endpoint, err := settings.ChatCompletionsURL()
	if err != nil {
		if errors.Is(err, ErrInvalidURL) {
			return "", &Error{Kind: ErrorInvalidURL, Err: err}
		}
		return "", &Error{Kind: ErrorNotConfigured, Err: err}
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", &Error{Kind: ErrorMissingKey}
	}
	data, err := c.post(ctx, endpoint, key, chatRequest{
		Model:       model,
		Messages:    messages,
		Temperature: settings.ResolvedTemperature(),
		MaxTokens:   settings.ResolvedMaxTokens(),
	})
	if err != nil {
		return "", err
	}
	return parseReply(data)
}

// post sends one JSON payload and returns the answer's bytes, after mapping
// every failure to an Error the caller can tell apart.
func (c *Client) post(ctx context.Context, endpoint, key string, payload any) ([]byte, error) {
	// The deadline is on the context rather than the client, so it holds while the
	// body is read; an earlier deadline the caller set still wins.
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = RequestTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, &Error{Kind: ErrorMalformed, Err: err}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, &Error{Kind: ErrorInvalidURL, Err: err}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+key)
	if opencodeEndpoint(endpoint) {
		// The opencode gateway routes a request by session and refuses one that
		// carries none, so every request this run sends names the same session.
		request.Header.Set("x-opencode-session", opencodeSession)
	}

	response, err := httpClient.Do(request)
	if err != nil {
		return nil, transportError(err)
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		data, err := io.ReadAll(io.LimitReader(response.Body, errorBodyLimit))
		if err != nil {
			return nil, transportError(err)
		}
		return nil, &Error{
			Kind:   ErrorHTTPStatus,
			Status: response.StatusCode,
			Body:   strings.TrimSpace(string(data)),
		}
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if err != nil {
		return nil, transportError(err)
	}
	return data, nil
}

// opencodeSession names this run to the opencode gateway: it keeps a run's
// requests routed alike, and is what the gateway asks for by that name.
var opencodeSession = "codebay-go-" + strconv.FormatInt(time.Now().UnixNano(), 36)

// opencodeEndpoint reports whether a request goes to the opencode gateway, which
// wants a session header and takes the field that turns thinking off.
func opencodeEndpoint(endpoint string) bool {
	return strings.Contains(strings.ToLower(endpoint), "opencode")
}

const (
	// maxResponseBytes bounds a reply read: a completion is small and a runaway
	// response must not become the memory of the process.
	maxResponseBytes int64 = 4 << 20
	// errorBodyLimit keeps a refusal to what says what to do; the rest is
	// routinely the request echoed back.
	errorBodyLimit int64 = 4096
)

func transportError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &Error{Kind: ErrorTimeout, Err: err}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &Error{Kind: ErrorTimeout, Err: err}
	}
	return &Error{Kind: ErrorNetwork, Err: err}
}

type chatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float64   `json:"temperature"`
	// stream is left out: absent is the default on every server this talks to.
	MaxTokens int `json:"max_tokens"`
}

// chatResponse reads only the first choice: the caller asked for one reply.
type chatResponse struct {
	Choices []struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

func parseReply(data []byte) (string, error) {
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
	text = strings.TrimSpace(text)
	if text == "" {
		return "", &Error{Kind: ErrorMalformed}
	}
	return text, nil
}

// contentText accepts both shapes servers use: a plain string, and an array of
// parts, which is where a model that can see an image puts its answer.
func contentText(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text, nil
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return "", err
	}
	var builder strings.Builder
	for _, part := range parts {
		builder.WriteString(part.Text)
	}
	return builder.String(), nil
}

// truncateForError keeps an alert the size of a sentence rather than the size of
// the request the server echoed back.
func truncateForError(body string) string {
	runes := []rune(strings.TrimSpace(body))
	if len(runes) <= 300 {
		return string(runes)
	}
	return string(runes[:300]) + "…"
}
