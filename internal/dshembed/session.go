package dshembed

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// sessionRequestTimeout bounds each session RPC. Creating a Session boots an
	// agent behind it, so it gets more room than the token exchange.
	sessionRequestTimeout = 60 * time.Second
	// sessionBodyLimit caps how much of an RPC answer the manager reads.
	sessionBodyLimit = 4 << 20
)

// StartSession creates a Session for a new conversation and, when prompt is not
// empty, admits it as the first user message. The conversation then runs in this
// host, so the embedded view can render it and no terminal is needed.
func (m *Manager) StartSession(ctx context.Context, cwd, prompt string) (string, error) {
	endpoint, err := m.Ensure(ctx)
	if err != nil {
		return "", err
	}
	return startSession(ctx, endpoint, cwd, prompt)
}

// startSession is StartSession against an endpoint the caller already holds.
func startSession(ctx context.Context, endpoint Endpoint, cwd, prompt string) (string, error) {
	create := map[string]any{}
	if dir := strings.TrimSpace(cwd); dir != "" {
		create["cwd"] = dir
	}
	var created struct {
		SessionID string `json:"sessionId"`
	}
	if err := callSessionRPC(ctx, endpoint, "session/create", map[string]any{"request": create}, &created); err != nil {
		return "", err
	}
	if created.SessionID == "" {
		return "", fmt.Errorf("dshembed: session/create returned no session id")
	}
	if strings.TrimSpace(prompt) == "" {
		return created.SessionID, nil
	}
	admit := map[string]any{
		"requestId":      newRequestID(),
		"sessionId":      created.SessionID,
		"mode":           "queue",
		"content":        []any{map[string]any{"type": "text", "text": prompt}},
		"clientTimeZone": localTimeZone(),
	}
	var accepted struct {
		Accepted bool `json:"accepted"`
	}
	if err := callSessionRPC(ctx, endpoint, "session/prompt", map[string]any{"request": admit}, &accepted); err != nil {
		// The Session exists even though its first message did not land: hand the
		// id back so the caller can still show the conversation.
		return created.SessionID, fmt.Errorf("dshembed: send first prompt: %w", err)
	}
	return created.SessionID, nil
}

// callSessionRPC posts one client request to the host's JSON API and decodes the
// value of a successful answer. The envelope is the host's own RPC shape: a
// client-request in, a server-response out.
func callSessionRPC(ctx context.Context, endpoint Endpoint, method string, args map[string]any, out any) error {
	body, err := json.Marshal(map[string]any{
		"type":    "client-request",
		"rpcId":   newRequestID(),
		"method":  method,
		"payload": map[string]any{"args": args},
	})
	if err != nil {
		return fmt.Errorf("dshembed: encode %s: %w", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.Origin+"/api/"+method, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("dshembed: %s: %w", method, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if endpoint.Cookie != nil {
		req.AddCookie(endpoint.Cookie)
	}
	client := &http.Client{Timeout: sessionRequestTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("dshembed: %s: %w", method, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, sessionBodyLimit))
	if err != nil {
		return fmt.Errorf("dshembed: %s: %w", method, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("dshembed: %s: host answered %s: %s", method, resp.Status, firstLine(data))
	}
	var reply struct {
		Result struct {
			OK    bool            `json:"ok"`
			Value json.RawMessage `json:"value"`
			Error *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return fmt.Errorf("dshembed: %s: decode answer: %w", method, err)
	}
	if reply.Result.Error != nil {
		return fmt.Errorf("dshembed: %s: %s: %s", method, reply.Result.Error.Code, reply.Result.Error.Message)
	}
	if !reply.Result.OK {
		return fmt.Errorf("dshembed: %s: host declined the request", method)
	}
	if out == nil || len(reply.Result.Value) == 0 {
		return nil
	}
	if err := json.Unmarshal(reply.Result.Value, out); err != nil {
		return fmt.Errorf("dshembed: %s: decode value: %w", method, err)
	}
	return nil
}

// localTimeZone is the IANA name the host accepts for prompt timestamps. Go
// names an unset zone "Local", so ask the operating system instead.
func localTimeZone() string {
	if name := time.Now().Location().String(); name == "UTC" || strings.Contains(name, "/") {
		return name
	}
	if tz := strings.TrimSpace(os.Getenv("TZ")); strings.Contains(tz, "/") {
		return tz
	}
	if resolved, err := filepath.EvalSymlinks("/etc/localtime"); err == nil {
		if i := strings.Index(resolved, "zoneinfo/"); i >= 0 {
			if zone := resolved[i+len("zoneinfo/"):]; strings.Contains(zone, "/") {
				return zone
			}
		}
	}
	return "UTC"
}

// firstLine trims a host error body to one line for a card or a log.
func firstLine(data []byte) string {
	text := strings.TrimSpace(string(data))
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[:i]
	}
	if text == "" {
		return "(empty body)"
	}
	return text
}

// newRequestID mints the client-side id each request carries; the host uses it
// to keep a retried request from being handled twice.
func newRequestID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("codebay-%d", time.Now().UnixNano())
	}
	return "codebay-" + hex.EncodeToString(raw[:])
}
