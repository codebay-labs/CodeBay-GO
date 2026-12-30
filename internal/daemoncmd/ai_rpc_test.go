package daemoncmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/aiapi"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/proxyconfig"
)

const (
	placeholderAIKey      = "placeholder-ai-key-0000"
	placeholderAIModel    = "placeholder-model"
	placeholderUpstream   = "ai-upstream.invalid"
	placeholderCompletion = "proxy-answer"
)

func aiMethodNames() []string {
	return []string{
		protocol.MethodAIComplete,
		protocol.MethodAIKeyStatus,
		protocol.MethodAIKeySet,
		protocol.MethodAICompletion,
		protocol.MethodAIInlineEdit,
	}
}

// TestAIMethodMetadataLocalOnly pins the control-plane contract for the AI
// surface: every entry point is local-only with fixed mutating/idempotent
// flags, and paired devices are rejected with local_only.
func TestAIMethodMetadataLocalOnly(t *testing.T) {
	h := newMetaTestHandler(t)

	want := map[string]struct{ mutating, idempotent bool }{
		protocol.MethodAIComplete:   {true, false},
		protocol.MethodAIKeyStatus:  {false, true},
		protocol.MethodAIKeySet:     {true, true},
		protocol.MethodAICompletion: {true, false},
		protocol.MethodAIInlineEdit: {true, false},
	}
	for method, flags := range want {
		meta, ok := h.rpc.MethodMeta(method)
		if !ok {
			t.Fatalf("method %q is not registered", method)
		}
		if !meta.LocalOnly || meta.Public ||
			meta.Mutating != flags.mutating || meta.Idempotent != flags.idempotent {
			t.Fatalf("method %q metadata = %+v, want LocalOnly mutating=%v idempotent=%v",
				method, meta, flags.mutating, flags.idempotent)
		}
	}

	pairedCtx := pairedRPCContext("device-ai", 1, protocol.DefaultMobileScopes()...)
	for _, method := range aiMethodNames() {
		res := callTestRPC(t, h, pairedCtx, method, map[string]any{})
		wantProtocolError(t, res, protocol.CodeLocalOnly)
	}
}

// TestAIKeyStoreRPCs exercises ai.key.set / ai.key.status end to end and checks
// that no response ever echoes the plaintext key.
func TestAIKeyStoreRPCs(t *testing.T) {
	h := newMetaTestHandler(t)
	ctx := localRPCContext()

	var status aiapi.KeyStatusResult
	mustCallTestRPC(t, h, ctx, protocol.MethodAIKeyStatus, nil, &status)
	if status.Configured {
		t.Fatal("fresh data dir reports an AI key as configured")
	}

	keyRes := callTestRPC(t, h, ctx, protocol.MethodAIKeySet, map[string]any{"key": placeholderAIKey})
	if keyRes.Error != nil {
		t.Fatalf("ai.key.set failed: %+v", keyRes.Error)
	}
	if strings.Contains(string(keyRes.Result), placeholderAIKey) {
		t.Fatalf("ai.key.set response leaked the key: %s", keyRes.Result)
	}
	if err := json.Unmarshal(keyRes.Result, &status); err != nil || !status.Configured {
		t.Fatalf("ai.key.set result = %s (err=%v), want configured=true", keyRes.Result, err)
	}

	keyPath := ai.NewKeyStore().Path()
	stored, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("read stored key file %q: %v", keyPath, err)
	}
	if strings.TrimSpace(string(stored)) != placeholderAIKey {
		t.Fatalf("stored key content = %q, want placeholder key", strings.TrimSpace(string(stored)))
	}

	statusRes := callTestRPC(t, h, ctx, protocol.MethodAIKeyStatus, nil)
	if statusRes.Error != nil {
		t.Fatalf("ai.key.status failed: %+v", statusRes.Error)
	}
	if strings.Contains(string(statusRes.Result), placeholderAIKey) {
		t.Fatalf("ai.key.status response leaked the key: %s", statusRes.Result)
	}
	if err := json.Unmarshal(statusRes.Result, &status); err != nil || !status.Configured {
		t.Fatalf("ai.key.status result = %s (err=%v), want configured=true", statusRes.Result, err)
	}

	clearRes := callTestRPC(t, h, ctx, protocol.MethodAIKeySet, map[string]any{"key": "   "})
	if clearRes.Error != nil {
		t.Fatalf("ai.key.set clear failed: %+v", clearRes.Error)
	}
	if strings.Contains(string(clearRes.Result), placeholderAIKey) {
		t.Fatalf("ai.key.set clear response leaked the key: %s", clearRes.Result)
	}
	if err := json.Unmarshal(clearRes.Result, &status); err != nil || status.Configured {
		t.Fatalf("ai.key.set clear result = %s (err=%v), want configured=false", clearRes.Result, err)
	}
	if _, err := os.Stat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("key file still present after clearing: %v", err)
	}

	mustCallTestRPC(t, h, ctx, protocol.MethodAIKeyStatus, nil, &status)
	if status.Configured {
		t.Fatal("ai.key.status reports configured after the key was cleared")
	}
}

type seenAIRequest struct {
	host string
	path string
	auth string
}

// newFakeAIProxy starts a local HTTP proxy that records every request and
// answers with a plain chat-completion payload.
func newFakeAIProxy(t *testing.T) (*httptest.Server, func() []seenAIRequest) {
	t.Helper()
	var mu sync.Mutex
	var seen []seenAIRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		seen = append(seen, seenAIRequest{
			host: r.URL.Host,
			path: r.URL.Path,
			auth: r.Header.Get("Authorization"),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"` + placeholderCompletion + `"}}]}`))
	}))
	t.Cleanup(server.Close)
	return server, func() []seenAIRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]seenAIRequest(nil), seen...)
	}
}

func resetDaemonProxy(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		_ = proxyconfig.Configure(proxyconfig.Config{Mode: proxyconfig.ModeSystem})
	})
}

func forceDirectProxy(t *testing.T) {
	t.Helper()
	if err := proxyconfig.Configure(proxyconfig.Config{Mode: proxyconfig.ModeDirect}); err != nil {
		t.Fatalf("force direct proxy: %v", err)
	}
}

func assertProxySaw(t *testing.T, seen []seenAIRequest, want int) {
	t.Helper()
	if len(seen) != want {
		t.Fatalf("proxy saw %d requests, want %d", len(seen), want)
	}
	last := seen[want-1]
	if last.host != placeholderUpstream || last.path != "/v1/chat/completions" {
		t.Fatalf("proxy request %d = %+v, want host %q path /v1/chat/completions",
			want, last, placeholderUpstream)
	}
	if last.auth != "Bearer "+placeholderAIKey {
		t.Fatalf("proxy request %d Authorization = %q, want bearer placeholder key", want, last.auth)
	}
}

// TestAIProxyRoutingForOutboundRPCs proves each outbound AI handler refreshes
// the shared transport from settings before calling upstream: the global proxy
// is forced direct before every call, so only a handler-side applyDaemonProxy
// can route the request to the custom proxy.
func TestAIProxyRoutingForOutboundRPCs(t *testing.T) {
	h := newMetaTestHandler(t)
	ctx := localRPCContext()
	resetDaemonProxy(t)

	proxyServer, seen := newFakeAIProxy(t)
	mustCallTestRPC(t, h, ctx, protocol.MethodSettingsPatch, map[string]any{
		"patch": map[string]any{
			"proxy": map[string]any{"mode": "custom", "url": proxyServer.URL},
		},
	}, nil)
	mustCallTestRPC(t, h, ctx, protocol.MethodAIKeySet, map[string]any{"key": placeholderAIKey}, nil)

	// ai.completion
	forceDirectProxy(t)
	var completion aiapi.CompletionResult
	mustCallTestRPC(t, h, ctx, protocol.MethodAICompletion, map[string]any{
		"mode":      "fim",
		"model":     placeholderAIModel,
		"chatURL":   "http://" + placeholderUpstream + "/v1/chat/completions",
		"fimPrompt": "func add(a, b int) int {",
		"suffix":    "\n}",
		"maxTokens": 32,
		"timeoutMs": 5000,
	}, &completion)
	if completion.Text != placeholderCompletion || string(completion.Mode) != "fim" {
		t.Fatalf("ai.completion = %+v, want text %q mode fim", completion, placeholderCompletion)
	}
	assertProxySaw(t, seen(), 1)

	// ai.inlineEdit
	forceDirectProxy(t)
	var inlineEdit aiapi.InlineEditResult
	mustCallTestRPC(t, h, ctx, protocol.MethodAIInlineEdit, map[string]any{
		"path":         "service/handler.go",
		"language":     "go",
		"selectedCode": "count := 0",
		"instruction":  "rename count to total",
		"model":        placeholderAIModel,
		"chatURL":      "http://" + placeholderUpstream + "/v1/chat/completions",
		"timeoutMs":    5000,
	}, &inlineEdit)
	if inlineEdit.Text != placeholderCompletion {
		t.Fatalf("ai.inlineEdit text = %q, want %q", inlineEdit.Text, placeholderCompletion)
	}
	assertProxySaw(t, seen(), 2)

	// ai.complete (rewrite mode)
	forceDirectProxy(t)
	var complete struct {
		Text string `json:"text"`
	}
	mustCallTestRPC(t, h, ctx, protocol.MethodAIComplete, map[string]any{
		"mode":  "rewrite",
		"draft": "please tidy this change",
		"settings": map[string]any{
			"baseURL": "http://" + placeholderUpstream + "/v1",
			"model":   placeholderAIModel,
		},
	}, &complete)
	if complete.Text != placeholderCompletion {
		t.Fatalf("ai.complete text = %q, want %q", complete.Text, placeholderCompletion)
	}
	assertProxySaw(t, seen(), 3)
}

// TestInProcessAIRPCs checks that the in-process control plane registers the
// same five AI methods and can round-trip key storage and an outbound completion
// through a fake upstream proxy.
func TestInProcessAIRPCs(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("PATH", t.TempDir())
	resetDaemonProxy(t)

	p, err := NewInProcess()
	if err != nil {
		t.Fatalf("NewInProcess: %v", err)
	}
	t.Cleanup(p.Close)
	ctx := context.Background()

	wantMeta := map[string]struct{ mutating, idempotent bool }{
		protocol.MethodAIComplete:   {true, false},
		protocol.MethodAIKeyStatus:  {false, true},
		protocol.MethodAIKeySet:     {true, true},
		protocol.MethodAICompletion: {true, false},
		protocol.MethodAIInlineEdit: {true, false},
	}
	for method, flags := range wantMeta {
		meta, ok := p.reg.MethodMeta(method)
		if !ok || !meta.Declared {
			t.Fatalf("in-process method %q missing declared metadata", method)
		}
		if !meta.LocalOnly || meta.Public ||
			meta.Mutating != flags.mutating || meta.Idempotent != flags.idempotent {
			t.Fatalf("in-process method %q metadata = %+v, want LocalOnly mutating=%v idempotent=%v",
				method, meta, flags.mutating, flags.idempotent)
		}
	}

	var status aiapi.KeyStatusResult
	if err := p.Call(ctx, protocol.MethodAIKeyStatus, nil, &status); err != nil || status.Configured {
		t.Fatalf("in-process ai.key.status initial = %+v err=%v, want configured=false", status, err)
	}

	completionParams := map[string]any{
		"mode":      "fim",
		"model":     placeholderAIModel,
		"chatURL":   "http://" + placeholderUpstream + "/v1/chat/completions",
		"fimPrompt": "func add(a, b int) int {",
		"suffix":    "\n}",
		"maxTokens": 32,
		"timeoutMs": 5000,
	}
	var completion aiapi.CompletionResult
	err = p.Call(ctx, protocol.MethodAICompletion, completionParams, &completion)
	var protocolErr *protocol.Error
	if !errors.As(err, &protocolErr) || protocolErr.Code != protocol.CodeUnauthorized {
		t.Fatalf("in-process ai.completion without key err = %v, want unauthorized", err)
	}

	key := "placeholder-inprocess-key-0000"
	if err := p.Call(ctx, protocol.MethodAIKeySet, map[string]any{"key": key}, &status); err != nil || !status.Configured {
		t.Fatalf("in-process ai.key.set = %+v err=%v, want configured=true", status, err)
	}
	if err := p.Call(ctx, protocol.MethodAIKeyStatus, nil, &status); err != nil || !status.Configured {
		t.Fatalf("in-process ai.key.status after set = %+v err=%v, want configured=true", status, err)
	}

	proxyServer, seen := newFakeAIProxy(t)
	if err := p.Call(ctx, protocol.MethodSettingsPatch, map[string]any{
		"patch": map[string]any{
			"proxy": map[string]any{"mode": "custom", "url": proxyServer.URL},
		},
	}, nil); err != nil {
		t.Fatalf("in-process settings.patch proxy: %v", err)
	}

	forceDirectProxy(t)
	if err := p.Call(ctx, protocol.MethodAICompletion, completionParams, &completion); err != nil {
		t.Fatalf("in-process ai.completion with key: %v", err)
	}
	if completion.Text != placeholderCompletion || string(completion.Mode) != "fim" {
		t.Fatalf("in-process ai.completion = %+v, want text %q mode fim", completion, placeholderCompletion)
	}
	forceDirectProxy(t)
	var inlineEdit aiapi.InlineEditResult
	if err := p.Call(ctx, protocol.MethodAIInlineEdit, map[string]any{
		"path":         "service/handler.go",
		"language":     "go",
		"selectedCode": "count := 0",
		"instruction":  "rename count to total",
		"model":        placeholderAIModel,
		"chatURL":      "http://" + placeholderUpstream + "/v1/chat/completions",
		"timeoutMs":    5000,
	}, &inlineEdit); err != nil {
		t.Fatalf("in-process ai.inlineEdit with key: %v", err)
	}
	if inlineEdit.Text != placeholderCompletion {
		t.Fatalf("in-process ai.inlineEdit text = %q, want %q", inlineEdit.Text, placeholderCompletion)
	}

	got := seen()
	if len(got) != 2 {
		t.Fatalf("in-process proxy saw %d requests, want 2", len(got))
	}
	for i, req := range got {
		if req.host != placeholderUpstream || req.path != "/v1/chat/completions" {
			t.Fatalf("in-process proxy request %d = %+v, want host %q path /v1/chat/completions",
				i, req, placeholderUpstream)
		}
		if req.auth != "Bearer "+key {
			t.Fatalf("in-process proxy request %d Authorization = %q, want bearer in-process key", i, req.auth)
		}
	}
}
