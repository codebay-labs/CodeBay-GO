package aiapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/completion"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// ---------------------------------------------------------------------------
// Shared test seams and helpers
// ---------------------------------------------------------------------------

// newFeatureService builds a Service backed by an isolated key file and the
// real completion client. Every upstream request in these tests goes to an
// httptest server, so neither the network nor machine state is touched.
func newFeatureService(t *testing.T, key string) *Service {
	t.Helper()
	store := ai.KeyStoreIn(t.TempDir())
	if key != "" {
		if err := store.Save(key); err != nil {
			t.Fatalf("save test key: %v", err)
		}
	}
	svc := &Service{}
	svc.KeyStoreFor(store)
	svc.ClientFor(ai.NewClient())
	svc.CompletionClientFor(completion.NewClient())
	return svc
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	return data
}

func requireErrorCode(t *testing.T, err error, want string) *protocol.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %q, got nil", want)
	}
	var coded *protocol.Error
	if !errors.As(err, &coded) {
		t.Fatalf("error %v is %T, want *protocol.Error", err, err)
	}
	if coded.Code != want {
		t.Fatalf("error code = %q, want %q (message: %s)", coded.Code, want, coded.Message)
	}
	return coded
}

// recordedRequest is one upstream HTTP request captured by requestLog.
type recordedRequest struct {
	Path  string
	Auth  string
	Model string
	Body  map[string]any
}

// requestLog records upstream requests under a mutex so tests can inspect them
// safely even when a handler outlives the client call.
type requestLog struct {
	mu   sync.Mutex
	reqs []recordedRequest
}

func (l *requestLog) record(r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	req := recordedRequest{
		Path: r.URL.Path,
		Auth: r.Header.Get("Authorization"),
		Body: body,
	}
	if model, ok := body["model"].(string); ok {
		req.Model = model
	}
	l.reqs = append(l.reqs, req)
}

func (l *requestLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.reqs)
}

func (l *requestLog) snapshot() []recordedRequest {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]recordedRequest, len(l.reqs))
	copy(out, l.reqs)
	return out
}

func bodyNumber(t *testing.T, body map[string]any, key string) float64 {
	t.Helper()
	raw, ok := body[key]
	if !ok {
		t.Fatalf("request body missing %q: %v", key, body)
	}
	value, ok := raw.(float64)
	if !ok {
		t.Fatalf("request body[%q] = %v (%T), want number", key, raw, raw)
	}
	return value
}

func bodyString(t *testing.T, body map[string]any, key string) string {
	t.Helper()
	raw, ok := body[key]
	if !ok {
		t.Fatalf("request body missing %q: %v", key, body)
	}
	value, ok := raw.(string)
	if !ok {
		t.Fatalf("request body[%q] = %v (%T), want string", key, raw, raw)
	}
	return value
}

func bodyStrings(t *testing.T, body map[string]any, key string) []string {
	t.Helper()
	raw, ok := body[key]
	if !ok {
		t.Fatalf("request body missing %q: %v", key, body)
	}
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal body[%q]: %v", key, err)
	}
	var out []string
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("request body[%q] = %v, want string array: %v", key, raw, err)
	}
	return out
}

func chatMessages(t *testing.T, body map[string]any) []ai.Message {
	t.Helper()
	raw, ok := body["messages"]
	if !ok {
		t.Fatalf("request body missing messages: %v", body)
	}
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal messages: %v", err)
	}
	var messages []ai.Message
	if err := json.Unmarshal(data, &messages); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	return messages
}

// writeChatContent answers like an OpenAI-compatible /chat/completions route.
func writeChatContent(w http.ResponseWriter, content string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []map[string]any{{"message": map[string]any{"content": content}}},
	})
}

// writeCompletionChoice answers like an OpenAI-compatible /completions route.
func writeCompletionChoice(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []map[string]any{{"text": text}},
	})
}

// delayedServer serves one slow response. The handler records the request,
// closes started, then waits out delay or the request being canceled so a
// timed-out client never leaves a goroutine or cleanup blocked for long.
func delayedServer(
	t *testing.T, delay time.Duration, respond func(http.ResponseWriter),
) (*httptest.Server, *requestLog, <-chan struct{}) {
	t.Helper()
	log := &requestLog{}
	started := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		once.Do(func() { close(started) })
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-r.Context().Done():
			return
		}
		respond(w)
	}))
	t.Cleanup(server.Close)
	return server, log, started
}

func waitForUpstream(t *testing.T, started <-chan struct{}) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream request never arrived")
	}
}

// ---------------------------------------------------------------------------
// ai.key.status / ai.key.set
// ---------------------------------------------------------------------------

func TestKeyStatusAndSetLifecycle(t *testing.T) {
	ctx := context.Background()
	svc := newFeatureService(t, "")
	keyPath := svc.keyStore.Path()

	status := func() KeyStatusResult {
		t.Helper()
		got, err := svc.KeyStatus(ctx, nil)
		if err != nil {
			t.Fatalf("KeyStatus: %v", err)
		}
		result, ok := got.(KeyStatusResult)
		if !ok {
			t.Fatalf("KeyStatus result type %T, want KeyStatusResult", got)
		}
		return result
	}
	set := func(raw json.RawMessage) KeyStatusResult {
		t.Helper()
		got, err := svc.KeySet(ctx, raw)
		if err != nil {
			t.Fatalf("KeySet: %v", err)
		}
		result, ok := got.(KeyStatusResult)
		if !ok {
			t.Fatalf("KeySet result type %T, want KeyStatusResult", got)
		}
		return result
	}

	if got := status(); got.Configured {
		t.Fatalf("initial KeyStatus = %+v, want configured=false", got)
	}

	const secret = "sk-key-lifecycle-secret-123456"
	got := set(mustJSON(t, KeySetParams{Key: secret}))
	if !got.Configured {
		t.Fatal("KeySet with a key returned configured=false, want true")
	}
	// The serialized RPC response must never carry the plaintext key.
	for name, result := range map[string]any{
		"ai.key.set":    got,
		"ai.key.status": status(),
	} {
		wire := protocol.EncodeResponse(json.RawMessage("1"), result, nil)
		if strings.Contains(string(wire), secret) {
			t.Fatalf("%s response leaks the plaintext key: %s", name, wire)
		}
	}
	if data, err := os.ReadFile(keyPath); err != nil || strings.TrimSpace(string(data)) != secret {
		t.Fatalf("stored key file = %q (err %v), want %q", data, err, secret)
	}

	if got := set(mustJSON(t, KeySetParams{Key: ""})); got.Configured {
		t.Fatal("KeySet with an empty key returned configured=true, want false")
	}
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatalf("key file still exists after empty KeySet: %v", err)
	}

	// A whitespace-only key also deletes the stored key.
	if got := set(mustJSON(t, KeySetParams{Key: secret})); !got.Configured {
		t.Fatal("KeySet with a key returned configured=false, want true")
	}
	if got := set(mustJSON(t, KeySetParams{Key: "  \t\n "})); got.Configured {
		t.Fatal("KeySet with a whitespace-only key returned configured=true, want false")
	}
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatalf("key file still exists after whitespace-only KeySet: %v", err)
	}

	// Missing or null params delete as well.
	if got := set(mustJSON(t, KeySetParams{Key: secret})); !got.Configured {
		t.Fatal("KeySet with a key returned configured=false, want true")
	}
	if got := set(nil); got.Configured {
		t.Fatal("KeySet with nil params returned configured=true, want false")
	}
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatalf("key file still exists after nil KeySet: %v", err)
	}
}

func TestKeySetRejectsMalformedParams(t *testing.T) {
	svc := newFeatureService(t, "")
	_, err := svc.KeySet(context.Background(), json.RawMessage(`{"key":`))
	requireErrorCode(t, err, protocol.CodeInvalidParams)
}

// ---------------------------------------------------------------------------
// ai.completion
// ---------------------------------------------------------------------------

func TestCompletionNESReturnsRawAnswer(t *testing.T) {
	const (
		key        = "sk-nes-test"
		model      = "nes-model"
		regionText = "func add(a, b int) int {\n\treturn a + b\n}"
		nesUser    = "<editable_region>\nfunc add(a, b int) int {\n\treturn a + b<|cursor|>\n}\n</editable_region>"
		rawAnswer  = "<edit>\nfunc add(a, b int) int {\n\treturn a + b + 1\n}\n</edit>"
	)

	chatLog := &requestLog{}
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		chatLog.record(r)
		writeChatContent(w, rawAnswer)
	}))
	t.Cleanup(chat.Close)

	fimLog := &requestLog{}
	fim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fimLog.record(r)
		writeCompletionChoice(w, "fim should not run")
	}))
	t.Cleanup(fim.Close)

	svc := newFeatureService(t, key)
	got, err := svc.Completion(context.Background(), mustJSON(t, CompletionParams{
		Mode:             "nes",
		Model:            model,
		ChatURL:          chat.URL + "/v1/chat/completions",
		FIMURL:           fim.URL + "/v1/completions",
		Temperature:      0.25,
		NESUser:          nesUser,
		RegionText:       regionText,
		MaxChangedLines:  5,
		AllowFIMFallback: true,
	}))
	if err != nil {
		t.Fatalf("Completion: %v", err)
	}
	result, ok := got.(CompletionResult)
	if !ok {
		t.Fatalf("result type %T, want CompletionResult", got)
	}
	if result.Mode != completion.ModeNES {
		t.Fatalf("mode = %q, want %q", result.Mode, completion.ModeNES)
	}
	if result.Text != rawAnswer {
		t.Fatalf("text = %q, want raw answer %q", result.Text, rawAnswer)
	}
	if result.FIMUnavailable {
		t.Fatal("fimUnavailable = true, want false")
	}
	if chatLog.count() != 1 || fimLog.count() != 0 {
		t.Fatalf("calls: chat=%d fim=%d, want chat=1 fim=0", chatLog.count(), fimLog.count())
	}

	req := chatLog.snapshot()[0]
	if req.Path != "/v1/chat/completions" {
		t.Fatalf("chat path = %q, want /v1/chat/completions", req.Path)
	}
	if req.Auth != "Bearer "+key {
		t.Fatalf("authorization = %q, want Bearer %s", req.Auth, key)
	}
	if req.Model != model {
		t.Fatalf("model = %q, want %q", req.Model, model)
	}
	if temp := bodyNumber(t, req.Body, "temperature"); temp != 0.25 {
		t.Fatalf("temperature = %v, want 0.25", temp)
	}
	if tokens := bodyNumber(t, req.Body, "max_tokens"); tokens != float64(completion.NESMaxTokens(regionText)) {
		t.Fatalf("max_tokens = %v, want %d", tokens, completion.NESMaxTokens(regionText))
	}
	if stops := bodyStrings(t, req.Body, "stop"); len(stops) != 1 || stops[0] != "</edit>" {
		t.Fatalf("stop = %v, want [</edit>]", stops)
	}
	msgs := chatMessages(t, req.Body)
	if len(msgs) != 2 {
		t.Fatalf("messages = %+v, want system+user", msgs)
	}
	if msgs[0].Role != "system" || !strings.Contains(msgs[0].Content, "next-edit prediction") {
		t.Fatalf("system message = %+v, want NES system prompt", msgs[0])
	}
	if msgs[1].Role != "user" || msgs[1].Content != nesUser {
		t.Fatalf("user message = %+v, want %q", msgs[1], nesUser)
	}
}

func TestCompletionNESFallbackToFIM(t *testing.T) {
	const (
		key          = "sk-fallback"
		model        = "nes-model"
		validRegion  = "func add(a, b int) int {\n\treturn a + b\n}"
		fimPrompt    = "func answer() int {\n"
		fimSuffix    = "}\n"
		fimAnswer    = "continued text"
		fimMaxTokens = 77
	)

	cases := []struct {
		name      string
		region    string
		nesStatus int
		nesBody   string
		nesReply  string
	}{
		{
			name:     "unchanged echo",
			region:   validRegion,
			nesReply: "<edit>\n" + validRegion + "\n</edit>",
		},
		{
			name:     "whole region rewrite",
			region:   "a := 1\nb := 2\nc := 3",
			nesReply: "<edit>\nx := 10\ny := 20\nz := 30\n</edit>",
		},
		{
			name:      "nes upstream error",
			region:    validRegion,
			nesStatus: http.StatusInternalServerError,
			nesBody:   "nes upstream exploded",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chatLog := &requestLog{}
			chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				chatLog.record(r)
				if tc.nesStatus != 0 {
					w.WriteHeader(tc.nesStatus)
					_, _ = w.Write([]byte(tc.nesBody))
					return
				}
				writeChatContent(w, tc.nesReply)
			}))
			t.Cleanup(chat.Close)

			fimLog := &requestLog{}
			fim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fimLog.record(r)
				writeCompletionChoice(w, fimAnswer)
			}))
			t.Cleanup(fim.Close)

			svc := newFeatureService(t, key)
			got, err := svc.Completion(context.Background(), mustJSON(t, CompletionParams{
				Mode:             "nes",
				Model:            model,
				ChatURL:          chat.URL + "/v1/chat/completions",
				FIMURL:           fim.URL + "/v1/completions",
				Temperature:      0.2,
				NESUser:          "nes user prompt",
				RegionText:       tc.region,
				AllowFIMFallback: true,
				FIMPrompt:        fimPrompt,
				Suffix:           fimSuffix,
				MaxTokens:        fimMaxTokens,
				Stop:             []string{"\n\n"},
			}))
			if err != nil {
				t.Fatalf("Completion: %v", err)
			}
			result, ok := got.(CompletionResult)
			if !ok {
				t.Fatalf("result type %T, want CompletionResult", got)
			}
			if result.Mode != completion.ModeFIM {
				t.Fatalf("mode = %q, want %q", result.Mode, completion.ModeFIM)
			}
			if result.Text != fimAnswer {
				t.Fatalf("text = %q, want %q", result.Text, fimAnswer)
			}
			if result.FIMUnavailable {
				t.Fatal("fimUnavailable = true, want false")
			}
			if chatLog.count() != 1 || fimLog.count() != 1 {
				t.Fatalf("calls: chat=%d fim=%d, want chat=1 fim=1", chatLog.count(), fimLog.count())
			}

			nesReq := chatLog.snapshot()[0]
			if nesReq.Path != "/v1/chat/completions" || nesReq.Auth != "Bearer "+key || nesReq.Model != model {
				t.Fatalf("nes request = %+v", nesReq)
			}

			fimReq := fimLog.snapshot()[0]
			if fimReq.Path != "/v1/completions" {
				t.Fatalf("fim path = %q, want /v1/completions", fimReq.Path)
			}
			if fimReq.Auth != "Bearer "+key {
				t.Fatalf("fim authorization = %q, want Bearer %s", fimReq.Auth, key)
			}
			if fimReq.Model != model {
				t.Fatalf("fim model = %q, want %q", fimReq.Model, model)
			}
			if got := bodyNumber(t, fimReq.Body, "max_tokens"); got != fimMaxTokens {
				t.Fatalf("fim max_tokens = %v, want %d", got, fimMaxTokens)
			}
			if got := bodyNumber(t, fimReq.Body, "temperature"); got != 0.2 {
				t.Fatalf("fim temperature = %v, want 0.2", got)
			}
			if got := bodyString(t, fimReq.Body, "prompt"); got != fimPrompt {
				t.Fatalf("fim prompt = %q, want %q", got, fimPrompt)
			}
			if got := bodyString(t, fimReq.Body, "suffix"); got != fimSuffix {
				t.Fatalf("fim suffix = %q, want %q", got, fimSuffix)
			}
			if stops := bodyStrings(t, fimReq.Body, "stop"); len(stops) != 1 || stops[0] != "\n\n" {
				t.Fatalf("fim stop = %v, want [\\n\\n]", stops)
			}
		})
	}
}

func TestCompletionNESWithoutFallback(t *testing.T) {
	const (
		key        = "sk-no-fallback"
		model      = "nes-model"
		regionText = "func add(a, b int) int {\n\treturn a + b\n}"
	)

	t.Run("nes upstream error", func(t *testing.T) {
		chatLog := &requestLog{}
		chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			chatLog.record(r)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("nes upstream exploded"))
		}))
		t.Cleanup(chat.Close)

		fimLog := &requestLog{}
		fim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fimLog.record(r)
			writeCompletionChoice(w, "fim should not run")
		}))
		t.Cleanup(fim.Close)

		svc := newFeatureService(t, key)
		_, err := svc.Completion(context.Background(), mustJSON(t, CompletionParams{
			Mode:             "nes",
			Model:            model,
			ChatURL:          chat.URL + "/v1/chat/completions",
			FIMURL:           fim.URL + "/v1/completions",
			NESUser:          "nes user prompt",
			RegionText:       regionText,
			AllowFIMFallback: false,
		}))
		coded := requireErrorCode(t, err, protocol.CodeInternal)
		if !strings.Contains(coded.Message, "nes upstream exploded") {
			t.Fatalf("error message %q does not carry the upstream body", coded.Message)
		}
		if chatLog.count() != 1 {
			t.Fatalf("nes calls = %d, want 1", chatLog.count())
		}
		if fimLog.count() != 0 {
			t.Fatalf("fim calls = %d, want 0", fimLog.count())
		}
	})

	t.Run("nes unchanged returns empty text", func(t *testing.T) {
		chatLog := &requestLog{}
		chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			chatLog.record(r)
			writeChatContent(w, "<edit>\n"+regionText+"\n</edit>")
		}))
		t.Cleanup(chat.Close)

		fimLog := &requestLog{}
		fim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fimLog.record(r)
			writeCompletionChoice(w, "fim should not run")
		}))
		t.Cleanup(fim.Close)

		svc := newFeatureService(t, key)
		got, err := svc.Completion(context.Background(), mustJSON(t, CompletionParams{
			Mode:             "nes",
			Model:            model,
			ChatURL:          chat.URL + "/v1/chat/completions",
			FIMURL:           fim.URL + "/v1/completions",
			NESUser:          "nes user prompt",
			RegionText:       regionText,
			AllowFIMFallback: false,
		}))
		if err != nil {
			t.Fatalf("Completion: %v", err)
		}
		result, ok := got.(CompletionResult)
		if !ok {
			t.Fatalf("result type %T, want CompletionResult", got)
		}
		if result.Text != "" {
			t.Fatalf("text = %q, want empty", result.Text)
		}
		if result.Mode != completion.ModeNES {
			t.Fatalf("mode = %q, want %q", result.Mode, completion.ModeNES)
		}
		if result.FIMUnavailable {
			t.Fatal("fimUnavailable = true, want false")
		}
		if chatLog.count() != 1 {
			t.Fatalf("nes calls = %d, want 1", chatLog.count())
		}
		if fimLog.count() != 0 {
			t.Fatalf("fim calls = %d, want 0 (no fallback allowed)", fimLog.count())
		}
	})
}

func TestCompletionFIMRememberedPerEndpoint(t *testing.T) {
	const key = "sk-fim-memory"

	chatLog := &requestLog{}
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		chatLog.record(r)
		writeChatContent(w, "chat continuation")
	}))
	t.Cleanup(chat.Close)

	fimLog := &requestLog{}
	fim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fimLog.record(r)
		switch r.URL.Path {
		case "/v1/completions":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("no completions route"))
		case "/v2/completions":
			writeCompletionChoice(w, "native v2 continuation")
		case "/v3/completions":
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte("method not allowed"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fim.Close)

	svc := newFeatureService(t, key)
	call := func(fimURL string) CompletionResult {
		t.Helper()
		got, err := svc.Completion(context.Background(), mustJSON(t, CompletionParams{
			Mode:        "fim",
			Model:       "fim-model",
			ChatURL:     chat.URL + "/v1/chat/completions",
			FIMURL:      fimURL,
			Temperature: 0.3,
			FIMPrompt:   "func a() {\n",
			Suffix:      "\n}",
		}))
		if err != nil {
			t.Fatalf("Completion(%s): %v", fimURL, err)
		}
		result, ok := got.(CompletionResult)
		if !ok {
			t.Fatalf("result type %T, want CompletionResult", got)
		}
		return result
	}

	// 1. First request: /v1/completions answers 404, so it falls back to chat
	// and remembers the verdict for that exact URL.
	first := call(fim.URL + "/v1/completions")
	if first.Mode != completion.ModeFIM || first.Text != "chat continuation" || !first.FIMUnavailable {
		t.Fatalf("first result = %+v, want FIM chat fallback with fimUnavailable=true", first)
	}
	if fimLog.count() != 1 || chatLog.count() != 1 {
		t.Fatalf("after first: fim=%d chat=%d, want fim=1 chat=1", fimLog.count(), chatLog.count())
	}
	fimReq := fimLog.snapshot()[0]
	if fimReq.Path != "/v1/completions" || fimReq.Model != "fim-model" || fimReq.Auth != "Bearer "+key {
		t.Fatalf("first fim request = %+v", fimReq)
	}
	if got := bodyNumber(t, fimReq.Body, "max_tokens"); got != 256 {
		t.Fatalf("fim max_tokens = %v, want default 256", got)
	}
	if got := bodyNumber(t, fimReq.Body, "temperature"); got != 0.3 {
		t.Fatalf("fim temperature = %v, want 0.3", got)
	}
	if got := bodyString(t, fimReq.Body, "prompt"); got != "func a() {\n" {
		t.Fatalf("fim prompt = %q", got)
	}
	if got := bodyString(t, fimReq.Body, "suffix"); got != "\n}" {
		t.Fatalf("fim suffix = %q", got)
	}

	chatReq := chatLog.snapshot()[0]
	if chatReq.Path != "/v1/chat/completions" || chatReq.Model != "fim-model" || chatReq.Auth != "Bearer "+key {
		t.Fatalf("first chat request = %+v", chatReq)
	}
	msgs := chatMessages(t, chatReq.Body)
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[1].Role != "user" {
		t.Fatalf("fimchat messages = %+v, want system+user", msgs)
	}
	if msgs[0].Content != completion.FIMChatSystem {
		t.Fatalf("fimchat system = %q, want FIMChatSystem", msgs[0].Content)
	}
	if msgs[1].Content != "func a() {\n<|cursor|>\n}" {
		t.Fatalf("fimchat user = %q, want prompt+cursor+suffix", msgs[1].Content)
	}

	// 2. Same FIM URL: the remembered 404 skips the FIM call and goes straight to chat.
	second := call(fim.URL + "/v1/completions")
	if second.Mode != completion.ModeFIM || second.Text != "chat continuation" || !second.FIMUnavailable {
		t.Fatalf("second result = %+v, want cached FIM chat fallback", second)
	}
	if fimLog.count() != 1 || chatLog.count() != 2 {
		t.Fatalf("after second: fim=%d chat=%d, want fim=1 chat=2", fimLog.count(), chatLog.count())
	}

	// 3. A different FIM URL (v2) must be tried even though v1 was remembered.
	third := call(fim.URL + "/v2/completions")
	if third.Mode != completion.ModeFIM || third.Text != "native v2 continuation" || third.FIMUnavailable {
		t.Fatalf("third result = %+v, want native FIM success", third)
	}
	if fimLog.count() != 2 || chatLog.count() != 2 {
		t.Fatalf("after third: fim=%d chat=%d, want fim=2 chat=2", fimLog.count(), chatLog.count())
	}
	if got := fimLog.snapshot()[1].Path; got != "/v2/completions" {
		t.Fatalf("third fim path = %q, want /v2/completions", got)
	}

	// 4. 405 is remembered the same way, per URL (v3), without affecting v1/v2.
	fourth := call(fim.URL + "/v3/completions")
	if fourth.Mode != completion.ModeFIM || fourth.Text != "chat continuation" || !fourth.FIMUnavailable {
		t.Fatalf("fourth result = %+v, want 405 fallback with fimUnavailable=true", fourth)
	}
	if fimLog.count() != 3 || chatLog.count() != 3 {
		t.Fatalf("after fourth: fim=%d chat=%d, want fim=3 chat=3", fimLog.count(), chatLog.count())
	}
	fifth := call(fim.URL + "/v3/completions")
	if fifth.Mode != completion.ModeFIM || fifth.Text != "chat continuation" || !fifth.FIMUnavailable {
		t.Fatalf("fifth result = %+v, want cached 405 fallback", fifth)
	}
	if fimLog.count() != 3 || chatLog.count() != 4 {
		t.Fatalf("after fifth: fim=%d chat=%d, want fim=3 chat=4", fimLog.count(), chatLog.count())
	}
}

func TestCompletionFIMOtherErrorsMapToProtocolError(t *testing.T) {
	for _, status := range []int{
		http.StatusBadRequest,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
	} {
		t.Run(fmt.Sprintf("status_%d", status), func(t *testing.T) {
			refusal := fmt.Sprintf("upstream refused with %d", status)
			fimLog := &requestLog{}
			fim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fimLog.record(r)
				w.WriteHeader(status)
				_, _ = w.Write([]byte(refusal))
			}))
			t.Cleanup(fim.Close)

			chatLog := &requestLog{}
			chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				chatLog.record(r)
				writeChatContent(w, "chat should not run")
			}))
			t.Cleanup(chat.Close)

			svc := newFeatureService(t, "sk-fim-errors")
			_, err := svc.Completion(context.Background(), mustJSON(t, CompletionParams{
				Mode:      "fim",
				Model:     "fim-model",
				ChatURL:   chat.URL + "/v1/chat/completions",
				FIMURL:    fim.URL + "/v1/completions",
				FIMPrompt: "x",
			}))
			coded := requireErrorCode(t, err, protocol.CodeInternal)
			if !strings.Contains(coded.Message, refusal) {
				t.Fatalf("error message %q does not carry the upstream body %q", coded.Message, refusal)
			}
			if fimLog.count() != 1 {
				t.Fatalf("fim calls = %d, want 1", fimLog.count())
			}
			if chatLog.count() != 0 {
				t.Fatalf("chat calls = %d, want 0 (only 404/405 may fall back)", chatLog.count())
			}
		})
	}
}

func TestCompletionFIMErrorDoesNotPoisonAvailability(t *testing.T) {
	fimLog := &requestLog{}
	fim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fimLog.record(r)
		if fimLog.count() == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("transient failure"))
			return
		}
		writeCompletionChoice(w, "recovered")
	}))
	t.Cleanup(fim.Close)

	svc := newFeatureService(t, "sk-fim-recover")
	params := CompletionParams{
		Mode:      "fim",
		Model:     "fim-model",
		FIMURL:    fim.URL + "/v1/completions",
		FIMPrompt: "x",
	}

	_, err := svc.Completion(context.Background(), mustJSON(t, params))
	coded := requireErrorCode(t, err, protocol.CodeInternal)
	if !strings.Contains(coded.Message, "transient failure") {
		t.Fatalf("error message %q does not carry the upstream body", coded.Message)
	}
	if fimLog.count() != 1 {
		t.Fatalf("fim calls after error = %d, want 1", fimLog.count())
	}

	got, err := svc.Completion(context.Background(), mustJSON(t, params))
	if err != nil {
		t.Fatalf("second Completion: %v", err)
	}
	result := got.(CompletionResult)
	if result.Mode != completion.ModeFIM || result.Text != "recovered" || result.FIMUnavailable {
		t.Fatalf("second result = %+v, want native FIM success", result)
	}
	if fimLog.count() != 2 {
		t.Fatalf("fim calls after recovery = %d, want 2 (a 500 must not mark FIM unavailable)", fimLog.count())
	}
}

func TestCompletionRequiresKey(t *testing.T) {
	svc := newFeatureService(t, "")
	ctx := context.Background()
	cases := []CompletionParams{
		{
			Mode:    "nes",
			Model:   "m",
			ChatURL: "http://127.0.0.1:1/v1/chat/completions",
		},
		{
			Mode:    "fim",
			Model:   "m",
			ChatURL: "http://127.0.0.1:1/v1/chat/completions",
			FIMURL:  "http://127.0.0.1:1/v1/completions",
		},
	}
	for _, params := range cases {
		_, err := svc.Completion(ctx, mustJSON(t, params))
		requireErrorCode(t, err, protocol.CodeUnauthorized)
	}
}

func TestCompletionParamValidation(t *testing.T) {
	svc := newFeatureService(t, "sk-validation")
	const (
		chatURL = "http://127.0.0.1:1/v1/chat/completions"
		fimURL  = "http://127.0.0.1:1/v1/completions"
	)

	cases := []struct {
		name    string
		raw     json.RawMessage
		wantMsg string
	}{
		{
			name:    "missing params",
			raw:     nil,
			wantMsg: "params are required",
		},
		{
			name:    "null params",
			raw:     json.RawMessage("null"),
			wantMsg: "params are required",
		},
		{
			name:    "malformed json",
			raw:     json.RawMessage(`{"mode":`),
			wantMsg: "malformed params",
		},
		{
			name:    "unknown mode",
			raw:     mustJSON(t, CompletionParams{Mode: "bogus", Model: "m", ChatURL: chatURL, FIMURL: fimURL}),
			wantMsg: `unknown completion mode "bogus"`,
		},
		{
			name:    "missing model",
			raw:     mustJSON(t, CompletionParams{Mode: "fim", ChatURL: chatURL, FIMURL: fimURL}),
			wantMsg: "model is not configured",
		},
		{
			name:    "nes missing chat endpoint",
			raw:     mustJSON(t, CompletionParams{Mode: "nes", Model: "m", FIMURL: fimURL}),
			wantMsg: "chat endpoint is not configured",
		},
		{
			name:    "fim missing endpoints",
			raw:     mustJSON(t, CompletionParams{Mode: "fim", Model: "m"}),
			wantMsg: "endpoints are not configured",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Completion(context.Background(), tc.raw)
			coded := requireErrorCode(t, err, protocol.CodeInvalidParams)
			if !strings.Contains(coded.Message, tc.wantMsg) {
				t.Fatalf("message %q does not contain %q", coded.Message, tc.wantMsg)
			}
		})
	}
}

// TestCompletionEmptyModeDefaultsToFIM pins the daemon's current default: an
// absent or empty mode is treated as FIM, while an unknown non-empty mode is
// rejected by TestCompletionParamValidation.
func TestCompletionEmptyModeDefaultsToFIM(t *testing.T) {
	log := &requestLog{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		writeCompletionChoice(w, "default fim")
	}))
	t.Cleanup(server.Close)

	svc := newFeatureService(t, "sk-default-mode")
	got, err := svc.Completion(context.Background(), mustJSON(t, map[string]any{
		"model":     "m",
		"fimURL":    server.URL + "/v1/completions",
		"fimPrompt": "x",
	}))
	if err != nil {
		t.Fatalf("Completion: %v", err)
	}
	result := got.(CompletionResult)
	if result.Mode != completion.ModeFIM || result.Text != "default fim" {
		t.Fatalf("result = %+v, want FIM result", result)
	}
	if log.count() != 1 || log.snapshot()[0].Path != "/v1/completions" {
		t.Fatalf("requests = %+v, want one /v1/completions call", log.snapshot())
	}
}

func TestCompletionFIMMissingEndpointWithoutChatURL(t *testing.T) {
	fimLog := &requestLog{}
	fim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fimLog.record(r)
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("no completions route"))
	}))
	t.Cleanup(fim.Close)

	svc := newFeatureService(t, "sk-no-chat")
	_, err := svc.Completion(context.Background(), mustJSON(t, CompletionParams{
		Mode:      "fim",
		Model:     "m",
		FIMURL:    fim.URL + "/v1/completions",
		FIMPrompt: "x",
	}))
	coded := requireErrorCode(t, err, protocol.CodeInvalidParams)
	if !strings.Contains(coded.Message, "no chat endpoint") {
		t.Fatalf("message %q does not mention the missing chat endpoint", coded.Message)
	}
	if fimLog.count() != 1 {
		t.Fatalf("fim calls = %d, want 1", fimLog.count())
	}
}

func TestCompletionTimeout(t *testing.T) {
	t.Run("nes timeoutMs", func(t *testing.T) {
		chat, chatLog, started := delayedServer(t, 300*time.Millisecond, func(w http.ResponseWriter) {
			writeChatContent(w, "<edit>x</edit>")
		})
		fim, fimLog, _ := delayedServer(t, 300*time.Millisecond, func(w http.ResponseWriter) {
			writeCompletionChoice(w, "fim should not run")
		})
		svc := newFeatureService(t, "sk-timeout")
		_, err := svc.Completion(context.Background(), mustJSON(t, CompletionParams{
			Mode:             "nes",
			Model:            "m",
			ChatURL:          chat.URL + "/v1/chat/completions",
			FIMURL:           fim.URL + "/v1/completions",
			AllowFIMFallback: true,
			TimeoutMS:        50,
		}))
		requireErrorCode(t, err, protocol.CodeTimeout)
		waitForUpstream(t, started)
		if chatLog.count() != 1 {
			t.Fatalf("nes calls = %d, want 1", chatLog.count())
		}
		if fimLog.count() != 0 {
			t.Fatalf("fim calls = %d, want 0 (a timeout must not fall back)", fimLog.count())
		}
	})

	t.Run("fim timeoutMs", func(t *testing.T) {
		chat, chatLog, _ := delayedServer(t, 300*time.Millisecond, func(w http.ResponseWriter) {
			writeChatContent(w, "chat should not run")
		})
		fim, fimLog, started := delayedServer(t, 300*time.Millisecond, func(w http.ResponseWriter) {
			writeCompletionChoice(w, "fim")
		})
		svc := newFeatureService(t, "sk-timeout")
		_, err := svc.Completion(context.Background(), mustJSON(t, CompletionParams{
			Mode:      "fim",
			Model:     "m",
			ChatURL:   chat.URL + "/v1/chat/completions",
			FIMURL:    fim.URL + "/v1/completions",
			TimeoutMS: 50,
		}))
		requireErrorCode(t, err, protocol.CodeTimeout)
		waitForUpstream(t, started)
		if fimLog.count() != 1 {
			t.Fatalf("fim calls = %d, want 1", fimLog.count())
		}
		if chatLog.count() != 0 {
			t.Fatalf("chat calls = %d, want 0", chatLog.count())
		}
	})

	t.Run("fimchat timeoutMs", func(t *testing.T) {
		chat, chatLog, started := delayedServer(t, 300*time.Millisecond, func(w http.ResponseWriter) {
			writeChatContent(w, "chat continuation")
		})
		fimLog := &requestLog{}
		fim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fimLog.record(r)
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("no completions route"))
		}))
		t.Cleanup(fim.Close)
		svc := newFeatureService(t, "sk-timeout")
		_, err := svc.Completion(context.Background(), mustJSON(t, CompletionParams{
			Mode:      "fim",
			Model:     "m",
			ChatURL:   chat.URL + "/v1/chat/completions",
			FIMURL:    fim.URL + "/v1/completions",
			FIMPrompt: "x",
			TimeoutMS: 50,
		}))
		requireErrorCode(t, err, protocol.CodeTimeout)
		waitForUpstream(t, started)
		if fimLog.count() != 1 {
			t.Fatalf("fim calls = %d, want 1", fimLog.count())
		}
		if chatLog.count() != 1 {
			t.Fatalf("chat calls = %d, want 1", chatLog.count())
		}
	})

	t.Run("parent context deadline", func(t *testing.T) {
		chat, chatLog, started := delayedServer(t, 300*time.Millisecond, func(w http.ResponseWriter) {
			writeChatContent(w, "<edit>x</edit>")
		})
		svc := newFeatureService(t, "sk-timeout")
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, err := svc.Completion(ctx, mustJSON(t, CompletionParams{
			Mode:      "nes",
			Model:     "m",
			ChatURL:   chat.URL + "/v1/chat/completions",
			TimeoutMS: 5000,
		}))
		requireErrorCode(t, err, protocol.CodeTimeout)
		waitForUpstream(t, started)
		if chatLog.count() != 1 {
			t.Fatalf("nes calls = %d, want 1", chatLog.count())
		}
	})
}

func TestTimeoutFromMSDefaultsAndClamps(t *testing.T) {
	cases := []struct {
		name     string
		ms       int
		fallback time.Duration
		ceiling  time.Duration
		want     time.Duration
	}{
		{"zero uses fallback", 0, completionDefaultTimeout, completionMaxTimeout, completionDefaultTimeout},
		{"negative uses fallback", -10, completionDefaultTimeout, completionMaxTimeout, completionDefaultTimeout},
		{"explicit wins", 50, completionDefaultTimeout, completionMaxTimeout, 50 * time.Millisecond},
		{"at ceiling", 30000, completionDefaultTimeout, completionMaxTimeout, completionMaxTimeout},
		{"completion clamp", 99000, completionDefaultTimeout, completionMaxTimeout, completionMaxTimeout},
		{"inline clamp", 99000, inlineEditDefaultTimeout, inlineEditMaxTimeout, inlineEditMaxTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := timeoutFromMS(tc.ms, tc.fallback, tc.ceiling); got != tc.want {
				t.Fatalf("timeoutFromMS(%d) = %v, want %v", tc.ms, got, tc.want)
			}
		})
	}
}

func TestCompletionResolvesEndpointsFromSettingsAndConfig(t *testing.T) {
	t.Run("settings", func(t *testing.T) {
		log := &requestLog{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			log.record(r)
			switch r.URL.Path {
			case "/v1/completions":
				writeCompletionChoice(w, "from native fim")
			case "/v1/chat/completions":
				writeChatContent(w, "from chat fim")
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(server.Close)

		svc := newFeatureService(t, "sk-resolve")
		got, err := svc.Completion(context.Background(), mustJSON(t, CompletionParams{
			Mode:      "fim",
			Settings:  &ai.Settings{BaseURL: server.URL, Model: "settings-model"},
			FIMPrompt: "func a() {",
			Suffix:    "\n}",
		}))
		if err != nil {
			t.Fatalf("Completion: %v", err)
		}
		result := got.(CompletionResult)
		if result.Mode != completion.ModeFIM || result.Text != "from native fim" || result.FIMUnavailable {
			t.Fatalf("result = %+v, want native FIM from settings-derived endpoint", result)
		}
		if log.count() != 1 {
			t.Fatalf("calls = %d, want 1", log.count())
		}
		req := log.snapshot()[0]
		if req.Path != "/v1/completions" {
			t.Fatalf("path = %q, want /v1/completions", req.Path)
		}
		if req.Model != "settings-model" || req.Auth != "Bearer sk-resolve" {
			t.Fatalf("request = %+v, want settings model and key", req)
		}
	})

	t.Run("config", func(t *testing.T) {
		log := &requestLog{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			log.record(r)
			switch r.URL.Path {
			case "/custom/fim":
				writeCompletionChoice(w, "from config fim")
			case "/custom/chat":
				writeChatContent(w, "from config chat")
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(server.Close)

		svc := newFeatureService(t, "sk-resolve")
		got, err := svc.Completion(context.Background(), mustJSON(t, CompletionParams{
			Mode: "fim",
			Config: &completion.Config{
				Model:   "config-model",
				ChatURL: server.URL + "/custom/chat",
				FIMURL:  server.URL + "/custom/fim",
			},
			FIMPrompt: "func a() {",
		}))
		if err != nil {
			t.Fatalf("Completion: %v", err)
		}
		result := got.(CompletionResult)
		if result.Mode != completion.ModeFIM || result.Text != "from config fim" || result.FIMUnavailable {
			t.Fatalf("result = %+v, want native FIM from config endpoint", result)
		}
		if log.count() != 1 {
			t.Fatalf("calls = %d, want 1", log.count())
		}
		req := log.snapshot()[0]
		if req.Path != "/custom/fim" {
			t.Fatalf("path = %q, want /custom/fim", req.Path)
		}
		if req.Model != "config-model" || req.Auth != "Bearer sk-resolve" {
			t.Fatalf("request = %+v, want config model and key", req)
		}
	})
}

// ---------------------------------------------------------------------------
// ai.inlineEdit
// ---------------------------------------------------------------------------

func TestInlineEditCleansEditAndAssemblesPrompt(t *testing.T) {
	const (
		key       = "sk-inline-test"
		model     = "edit-model"
		rawReply  = "```\n<edit>newCode()</edit>\n```"
		before    = "func handle(w http.ResponseWriter) {\n\t// before\n"
		after     = "\t// after\n}\n"
		diagnosis = "undefined: newCode"
		selected  = "oldCode()"
		wantText  = "newCode()"
	)

	log := &requestLog{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		log.record(r)
		writeChatContent(w, rawReply)
	}))
	t.Cleanup(server.Close)

	svc := newFeatureService(t, key)
	got, err := svc.InlineEdit(context.Background(), mustJSON(t, InlineEditParams{
		Path:          "backend/api/handler.go",
		Language:      "go",
		ContextBefore: before,
		ContextAfter:  after,
		Diagnostics:   diagnosis,
		SelectedCode:  selected,
		Instruction:   "  replace oldCode with newCode  ",
		Model:         model,
		ChatURL:       server.URL + "/v1/chat/completions",
		TimeoutMS:     2000,
	}))
	if err != nil {
		t.Fatalf("InlineEdit: %v", err)
	}
	result, ok := got.(InlineEditResult)
	if !ok {
		t.Fatalf("result type %T, want InlineEditResult", got)
	}
	if result.Text != wantText {
		t.Fatalf("text = %q, want %q", result.Text, wantText)
	}
	if log.count() != 1 {
		t.Fatalf("calls = %d, want 1", log.count())
	}

	req := log.snapshot()[0]
	if req.Path != "/v1/chat/completions" {
		t.Fatalf("path = %q, want /v1/chat/completions", req.Path)
	}
	if req.Auth != "Bearer "+key {
		t.Fatalf("authorization = %q, want Bearer %s", req.Auth, key)
	}
	if req.Model != model {
		t.Fatalf("model = %q, want %q", req.Model, model)
	}
	if temp := bodyNumber(t, req.Body, "temperature"); temp != 0.1 {
		t.Fatalf("temperature = %v, want 0.1", temp)
	}
	if tokens := bodyNumber(t, req.Body, "max_tokens"); tokens != 1024 {
		t.Fatalf("max_tokens = %v, want 1024", tokens)
	}
	if stops := bodyStrings(t, req.Body, "stop"); len(stops) != 1 || stops[0] != "</edit>" {
		t.Fatalf("stop = %v, want [</edit>]", stops)
	}

	msgs := chatMessages(t, req.Body)
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[1].Role != "user" {
		t.Fatalf("messages = %+v, want system+user", msgs)
	}
	if msgs[0].Content != inlineEditSystemPrompt {
		t.Fatalf("system prompt = %q, want inlineEditSystemPrompt", msgs[0].Content)
	}
	user := msgs[1].Content
	for _, want := range []string{
		`<file path="backend/api/handler.go" language="go">`,
		"<file_context>",
		before,
		after,
		"<diagnostics>",
		diagnosis,
		"<selected_code>",
		selected,
		"<instruction>",
	} {
		if !strings.Contains(user, want) {
			t.Errorf("user prompt missing %q:\n%s", want, user)
		}
	}
	if !strings.Contains(user, "<instruction>\nreplace oldCode with newCode\n</instruction>") {
		t.Errorf("instruction block not trimmed or malformed:\n%s", user)
	}
}

func TestInlineEditWithoutDiagnosticsOmitsBlock(t *testing.T) {
	log := &requestLog{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		log.record(r)
		writeChatContent(w, "<edit>fixed</edit>")
	}))
	t.Cleanup(server.Close)

	svc := newFeatureService(t, "sk-inline-nodiag")
	got, err := svc.InlineEdit(context.Background(), mustJSON(t, InlineEditParams{
		Path:          "backend/api/handler.go",
		Language:      "go",
		ContextBefore: "func handle() {\n",
		ContextAfter:  "\n}",
		SelectedCode:  "old()",
		Instruction:   "fix it",
		Model:         "edit-model",
		ChatURL:       server.URL + "/v1/chat/completions",
	}))
	if err != nil {
		t.Fatalf("InlineEdit: %v", err)
	}
	result := got.(InlineEditResult)
	if result.Text != "fixed" {
		t.Fatalf("text = %q, want %q", result.Text, "fixed")
	}
	msgs := chatMessages(t, log.snapshot()[0].Body)
	if len(msgs) != 2 {
		t.Fatalf("messages = %+v, want system+user", msgs)
	}
	user := msgs[1].Content
	if strings.Contains(user, "<diagnostics>") {
		t.Fatalf("user prompt carries a diagnostics block with no diagnostics:\n%s", user)
	}
	for _, want := range []string{
		"<file_context>", "func handle() {", "\n}",
		"<selected_code>", "old()",
		"<instruction>", "fix it",
	} {
		if !strings.Contains(user, want) {
			t.Errorf("user prompt missing %q:\n%s", want, user)
		}
	}
}

func TestInlineEditFallsBackToTrimmedRaw(t *testing.T) {
	const rawReply = "  \n<edit></edit>\n  "

	log := &requestLog{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		writeChatContent(w, rawReply)
	}))
	t.Cleanup(server.Close)

	svc := newFeatureService(t, "sk-inline-raw")
	got, err := svc.InlineEdit(context.Background(), mustJSON(t, InlineEditParams{
		SelectedCode: "old()",
		Instruction:  "do something",
		Model:        "edit-model",
		ChatURL:      server.URL + "/v1/chat/completions",
	}))
	if err != nil {
		t.Fatalf("InlineEdit: %v", err)
	}
	result := got.(InlineEditResult)
	if want := strings.TrimSpace(rawReply); result.Text != want {
		t.Fatalf("text = %q, want trimmed raw %q", result.Text, want)
	}
}

func TestInlineEditRequiresKey(t *testing.T) {
	svc := newFeatureService(t, "")
	_, err := svc.InlineEdit(context.Background(), mustJSON(t, InlineEditParams{
		SelectedCode: "old()",
		Instruction:  "rename old to new",
		Model:        "edit-model",
		ChatURL:      "http://127.0.0.1:1/v1/chat/completions",
	}))
	requireErrorCode(t, err, protocol.CodeUnauthorized)
}

func TestInlineEditParamValidation(t *testing.T) {
	svc := newFeatureService(t, "sk-inline-validation")
	base := InlineEditParams{
		SelectedCode: "old()",
		Instruction:  "rename old to new",
		Model:        "edit-model",
		ChatURL:      "http://127.0.0.1:1/v1/chat/completions",
	}

	cases := []struct {
		name    string
		raw     json.RawMessage
		mutate  func(*InlineEditParams)
		wantMsg string
	}{
		{
			name:    "missing params",
			raw:     nil,
			wantMsg: "params are required",
		},
		{
			name:    "null params",
			raw:     json.RawMessage("null"),
			wantMsg: "params are required",
		},
		{
			name:    "malformed json",
			raw:     json.RawMessage(`{"instruction":`),
			wantMsg: "malformed params",
		},
		{
			name:    "blank instruction",
			mutate:  func(p *InlineEditParams) { p.Instruction = " \t\n " },
			wantMsg: "instruction is required",
		},
		{
			name:    "missing model",
			mutate:  func(p *InlineEditParams) { p.Model = "" },
			wantMsg: "model is not configured",
		},
		{
			name:    "missing chat endpoint",
			mutate:  func(p *InlineEditParams) { p.ChatURL = "" },
			wantMsg: "chat endpoint is not configured",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := tc.raw
			if raw == nil && tc.mutate != nil {
				params := base
				tc.mutate(&params)
				raw = mustJSON(t, params)
			}
			_, err := svc.InlineEdit(context.Background(), raw)
			coded := requireErrorCode(t, err, protocol.CodeInvalidParams)
			if !strings.Contains(coded.Message, tc.wantMsg) {
				t.Fatalf("message %q does not contain %q", coded.Message, tc.wantMsg)
			}
		})
	}
}

func TestInlineEditResolvesEndpointsFromSettings(t *testing.T) {
	log := &requestLog{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		log.record(r)
		writeChatContent(w, "<edit>renamed()</edit>")
	}))
	t.Cleanup(server.Close)

	svc := newFeatureService(t, "sk-inline-settings")
	got, err := svc.InlineEdit(context.Background(), mustJSON(t, InlineEditParams{
		SelectedCode: "old()",
		Instruction:  "rename old to renamed",
		Settings:     &ai.Settings{BaseURL: server.URL, Model: "settings-model"},
	}))
	if err != nil {
		t.Fatalf("InlineEdit: %v", err)
	}
	result := got.(InlineEditResult)
	if result.Text != "renamed()" {
		t.Fatalf("text = %q, want %q", result.Text, "renamed()")
	}
	if log.count() != 1 {
		t.Fatalf("calls = %d, want 1", log.count())
	}
	req := log.snapshot()[0]
	if req.Path != "/v1/chat/completions" {
		t.Fatalf("path = %q, want /v1/chat/completions", req.Path)
	}
	if req.Model != "settings-model" || req.Auth != "Bearer sk-inline-settings" {
		t.Fatalf("request = %+v, want settings model and key", req)
	}
}

func TestInlineEditTimeout(t *testing.T) {
	t.Run("timeoutMs", func(t *testing.T) {
		server, log, started := delayedServer(t, 300*time.Millisecond, func(w http.ResponseWriter) {
			writeChatContent(w, "<edit>x</edit>")
		})
		svc := newFeatureService(t, "sk-inline-timeout")
		_, err := svc.InlineEdit(context.Background(), mustJSON(t, InlineEditParams{
			SelectedCode: "old()",
			Instruction:  "rename old to new",
			Model:        "edit-model",
			ChatURL:      server.URL + "/v1/chat/completions",
			TimeoutMS:    50,
		}))
		requireErrorCode(t, err, protocol.CodeTimeout)
		waitForUpstream(t, started)
		if log.count() != 1 {
			t.Fatalf("calls = %d, want 1", log.count())
		}
	})

	t.Run("parent context deadline", func(t *testing.T) {
		server, log, started := delayedServer(t, 300*time.Millisecond, func(w http.ResponseWriter) {
			writeChatContent(w, "<edit>x</edit>")
		})
		svc := newFeatureService(t, "sk-inline-timeout")
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, err := svc.InlineEdit(ctx, mustJSON(t, InlineEditParams{
			SelectedCode: "old()",
			Instruction:  "rename old to new",
			Model:        "edit-model",
			ChatURL:      server.URL + "/v1/chat/completions",
			TimeoutMS:    5000,
		}))
		requireErrorCode(t, err, protocol.CodeTimeout)
		waitForUpstream(t, started)
		if log.count() != 1 {
			t.Fatalf("calls = %d, want 1", log.count())
		}
	})
}
