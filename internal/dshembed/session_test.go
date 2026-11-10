package dshembed

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// rpcCall is one request the fake host received.
type rpcCall struct {
	method string
	args   map[string]any
}

// rpcFailure is a host answer with a result error, such as a refused prompt.
type rpcFailure struct {
	code    string
	message string
}

func (f rpcFailure) Error() string { return f.message }

// newFakeHost serves the host's RPC surface and records what it was asked.
// answer decides each method's value, or returns rpcFailure to refuse it.
func newFakeHost(t *testing.T, answer func(method string, args map[string]any) (map[string]any, error)) (*httptest.Server, *[]rpcCall) {
	t.Helper()
	var (
		mu    sync.Mutex
		calls []rpcCall
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("content type = %q, want application/json", got)
		}
		method := strings.TrimPrefix(r.URL.Path, "/api/")
		var envelope struct {
			Type    string `json:"type"`
			RPCID   string `json:"rpcId"`
			Method  string `json:"method"`
			Payload struct {
				Args map[string]any `json:"args"`
			} `json:"payload"`
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if err := json.Unmarshal(body, &envelope); err != nil {
			t.Fatalf("decode envelope: %v", err)
		}
		if envelope.Type != "client-request" {
			t.Errorf("type = %q, want client-request", envelope.Type)
		}
		if envelope.Method != method {
			t.Errorf("envelope method = %q, request path = %q", envelope.Method, method)
		}
		mu.Lock()
		calls = append(calls, rpcCall{method: method, args: envelope.Payload.Args})
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		value, err := answer(method, envelope.Payload.Args)
		if err != nil {
			failure, ok := err.(rpcFailure)
			if !ok {
				t.Fatalf("fake answer returned %T, want rpcFailure", err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"type":  "server-response",
				"rpcId": envelope.RPCID,
				"result": map[string]any{
					"ok":    false,
					"error": map[string]any{"code": failure.code, "message": failure.message},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "server-response",
			"rpcId":  envelope.RPCID,
			"result": map[string]any{"ok": true, "value": value},
		})
	}))
	t.Cleanup(server.Close)
	return server, &calls
}

func TestStartSessionCreatesAndPrompts(t *testing.T) {
	server, calls := newFakeHost(t, func(method string, args map[string]any) (map[string]any, error) {
		switch method {
		case "session/create":
			return map[string]any{"sessionId": "session-abc"}, nil
		case "session/prompt":
			return map[string]any{"accepted": true}, nil
		}
		t.Fatalf("unexpected method %q", method)
		return nil, nil
	})

	endpoint := Endpoint{Origin: server.URL, Cookie: &http.Cookie{Name: "dsh-auth-x", Value: "v1.y"}}
	id, err := startSession(context.Background(), endpoint, "/tmp/proj", "写个测试")
	if err != nil {
		t.Fatalf("startSession: %v", err)
	}
	if id != "session-abc" {
		t.Errorf("id = %q, want session-abc", id)
	}
	if len(*calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(*calls))
	}
	create := requestArg(t, (*calls)[0], "session/create")
	if got := create["cwd"]; got != "/tmp/proj" {
		t.Errorf("cwd = %v, want /tmp/proj", got)
	}
	prompt := requestArg(t, (*calls)[1], "session/prompt")
	if got := prompt["sessionId"]; got != "session-abc" {
		t.Errorf("sessionId = %v, want session-abc", got)
	}
	if got := prompt["mode"]; got != "queue" {
		t.Errorf("mode = %v, want queue", got)
	}
	if got := prompt["requestId"]; got == nil || got == "" {
		t.Error("requestId is empty")
	}
	content, ok := prompt["content"].([]any)
	if !ok || len(content) != 1 {
		t.Fatalf("content = %#v, want one text part", prompt["content"])
	}
	part, ok := content[0].(map[string]any)
	if !ok || part["type"] != "text" || part["text"] != "写个测试" {
		t.Errorf("content part = %#v", content[0])
	}
}

func TestStartSessionOmitsAnEmptyPrompt(t *testing.T) {
	server, calls := newFakeHost(t, func(method string, args map[string]any) (map[string]any, error) {
		if method != "session/create" {
			t.Fatalf("unexpected method %q", method)
		}
		return map[string]any{"sessionId": "session-blank"}, nil
	})

	id, err := startSession(context.Background(), Endpoint{Origin: server.URL}, "", "  ")
	if err != nil {
		t.Fatalf("startSession: %v", err)
	}
	if id != "session-blank" {
		t.Errorf("id = %q, want session-blank", id)
	}
	if len(*calls) != 1 {
		t.Errorf("calls = %d, want only session/create", len(*calls))
	}
	if _, ok := requestArg(t, (*calls)[0], "session/create")["cwd"]; ok {
		t.Errorf("cwd was sent for an empty directory: %#v", (*calls)[0].args)
	}
}

func TestStartSessionKeepsTheIDWhenThePromptFails(t *testing.T) {
	server, _ := newFakeHost(t, func(method string, args map[string]any) (map[string]any, error) {
		switch method {
		case "session/create":
			return map[string]any{"sessionId": "session-abc"}, nil
		case "session/prompt":
			return nil, rpcFailure{code: "session/agent-busy", message: "the agent is already running"}
		}
		t.Fatalf("unexpected method %q", method)
		return nil, nil
	})

	id, err := startSession(context.Background(), Endpoint{Origin: server.URL}, "", "hi")
	if err == nil {
		t.Fatal("startSession succeeded, want a prompt error")
	}
	if id != "session-abc" {
		t.Errorf("id = %q, want the created session", id)
	}
	if !strings.Contains(err.Error(), "session/agent-busy") {
		t.Errorf("error = %q, want the host code", err)
	}
}

func TestStartSessionReportsAFailedCreate(t *testing.T) {
	server, _ := newFakeHost(t, func(method string, args map[string]any) (map[string]any, error) {
		return nil, rpcFailure{code: "gateway/bad-request", message: "cwd is not absolute"}
	})

	id, err := startSession(context.Background(), Endpoint{Origin: server.URL}, "relative", "hi")
	if err == nil {
		t.Fatal("startSession succeeded, want a create error")
	}
	if id != "" {
		t.Errorf("id = %q, want empty", id)
	}
	if !strings.Contains(err.Error(), "gateway/bad-request") {
		t.Errorf("error = %q, want the host code", err)
	}
}

func TestStartSessionRejectsAnEmptySessionID(t *testing.T) {
	server, _ := newFakeHost(t, func(method string, args map[string]any) (map[string]any, error) {
		return map[string]any{}, nil
	})

	if _, err := startSession(context.Background(), Endpoint{Origin: server.URL}, "", ""); err == nil {
		t.Fatal("startSession succeeded, want a missing id error")
	}
}

func TestCallSessionRPCReportsAnHTTPStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "dsh web authentication required", http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)

	err := callSessionRPC(context.Background(), Endpoint{Origin: server.URL}, "session/create", nil, nil)
	if err == nil {
		t.Fatal("callSessionRPC succeeded, want an auth error")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Errorf("error = %q, want the status", err)
	}
}

// requestArg returns the single "request" argument of one recorded call. The
// typed gateway validates the envelope, so every method takes its named
// parameter rather than a bare object.
func requestArg(t *testing.T, call rpcCall, method string) map[string]any {
	t.Helper()
	if call.method != method {
		t.Fatalf("call = %q, want %q", call.method, method)
	}
	request, ok := call.args["request"].(map[string]any)
	if !ok {
		t.Fatalf("args = %#v, want a request object", call.args)
	}
	if len(call.args) != 1 {
		t.Errorf("args = %#v, want only the request parameter", call.args)
	}
	return request
}

func TestLocalTimeZoneIsAnIANAName(t *testing.T) {
	zone := localTimeZone()
	if zone != "UTC" && !strings.Contains(zone, "/") {
		t.Errorf("localTimeZone() = %q, want UTC or an Area/Location name", zone)
	}
}
