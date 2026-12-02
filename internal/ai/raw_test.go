package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestCompleteFIMSendsPromptAndSuffix(t *testing.T) {
	var body map[string]any
	server := chatServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"text": "return nil\n"}},
		})
	})
	got, err := NewClient().CompleteFIM(context.Background(), server.URL+"/beta/completions",
		"test-model", " sk-1 ", "func f() {\n\t", "\n}", 0, 64, []string{"\n"})
	if err != nil {
		t.Fatalf("fim: %v", err)
	}
	if got != "return nil\n" {
		t.Errorf("reply = %q, want it untrimmed", got)
	}
	if body["model"] != "test-model" || body["prompt"] != "func f() {\n\t" ||
		body["suffix"] != "\n}" || body["max_tokens"] != float64(64) || body["temperature"] != float64(0) {
		t.Errorf("body = %+v", body)
	}
	if stop, _ := body["stop"].([]any); len(stop) != 1 || stop[0] != "\n" {
		t.Errorf("stop = %v", body["stop"])
	}
	if _, ok := body["thinking"]; ok {
		t.Error("a FIM request carried a thinking field")
	}
}

func TestCompleteFIMAcceptsAnEmptyAnswer(t *testing.T) {
	server := chatServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"text": ""}},
		})
	})
	got, err := NewClient().CompleteFIM(context.Background(), server.URL+"/v1/completions", "m", "k", "p", "", 0, 8, nil)
	if err != nil || got != "" {
		t.Fatalf("empty answer = %q, %v", got, err)
	}
	// Some servers answer a completions request with a chat-shaped choice.
	chat := chatServer(t, replyWith("x := 1"))
	got, err = NewClient().CompleteFIM(context.Background(), chat.URL+"/v1/completions", "m", "k", "p", "", 0, 8, nil)
	if err != nil || got != "x := 1" {
		t.Fatalf("chat-shaped answer = %q, %v", got, err)
	}
}

func TestCompleteRawSendsStopAndNoThinking(t *testing.T) {
	var body map[string]any
	server := chatServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "  x  "}}},
		})
	})
	got, err := NewClient().CompleteRaw(context.Background(), server.URL+"/v1/chat/completions",
		"test-model", "sk-1", []Message{{Role: "user", Content: "hi"}}, 0, 128,
		RawOptions{Stop: []string{"</edit>"}, NoThinking: true})
	if err != nil {
		t.Fatalf("raw: %v", err)
	}
	if got != "  x  " {
		t.Errorf("reply = %q, want it untrimmed", got)
	}
	// The local server is not one that knows the thinking field, which a strict
	// server would reject: it stays out.
	if _, ok := body["thinking"]; ok {
		t.Errorf("a non-DeepSeek request carried thinking: %v", body["thinking"])
	}
	if stop, _ := body["stop"].([]any); len(stop) != 1 || stop[0] != "</edit>" {
		t.Errorf("stop = %v", body["stop"])
	}
}

// TestThinkingOffIsDeepSeekOnly keeps the reasoning switch off servers that do
// not know the field.
func TestThinkingOffIsDeepSeekOnly(t *testing.T) {
	for endpoint, want := range map[string]bool{
		"https://api.deepseek.com/v1/chat/completions":         true,
		"https://opencode.ai/inference/go/v1/chat/completions": true,
		"https://api.openai.com/v1/chat/completions":           false,
		"http://localhost:11434/v1/chat/completions":           false,
	} {
		if got := thinkingOffEndpoint(endpoint); got != want {
			t.Errorf("thinkingOffEndpoint(%q) = %v, want %v", endpoint, got, want)
		}
	}
}

// TestOpencodeGatewayGetsASession covers the header the gateway refuses a
// request without, and the reasoning switch it does take.
func TestOpencodeGatewayGetsASession(t *testing.T) {
	var session string
	var thinking any
	server := chatServer(t, func(w http.ResponseWriter, r *http.Request) {
		session = r.Header.Get("x-opencode-session")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		thinking = body["thinking"]
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "ok"}}},
		})
	})
	// The path names the gateway the host cannot, which is how a test finds one.
	endpoint := server.URL + "/opencode/v1/chat/completions"
	if _, err := NewClient().CompleteRaw(context.Background(), endpoint, "m", "k",
		[]Message{{Role: "user", Content: "hi"}}, 0, 8, RawOptions{NoThinking: true}); err != nil {
		t.Fatalf("request: %v", err)
	}
	if session == "" {
		t.Error("the gateway got no session header")
	}
	if thinking == nil {
		t.Error("the gateway got no thinking field")
	}
}

// TestModelRefusingThinkingIsAskedAgain covers the field a model may refuse:
// it is asked again without, and left out of its requests from then on.
func TestModelRefusingThinkingIsAskedAgain(t *testing.T) {
	withField, withoutField := 0, 0
	server := chatServer(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["thinking"]; ok {
			withField++
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Unrecognized request argument supplied: thinking"}}`))
			return
		}
		withoutField++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "ok"}}},
		})
	})
	endpoint := server.URL + "/opencode/v1/chat/completions"
	client := NewClient()
	for i := 0; i < 2; i++ {
		reply, err := client.CompleteRaw(context.Background(), endpoint, "refuser", "k",
			[]Message{{Role: "user", Content: "hi"}}, 0, 8, RawOptions{NoThinking: true})
		if err != nil || reply != "ok" {
			t.Fatalf("request %d = %q, %v", i, reply, err)
		}
	}
	if withField != 1 || withoutField != 2 {
		t.Fatalf("field sent %d times, answer taken %d times; want one refusal, then none", withField, withoutField)
	}

	// A 400 about something else is not the field: it is returned as it came.
	other := 0
	refusing := chatServer(t, func(w http.ResponseWriter, r *http.Request) {
		other++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"unsupported: stop"}}`))
	})
	_, err := client.CompleteRaw(context.Background(), refusing.URL+"/opencode/v1/chat/completions", "other", "k",
		[]Message{{Role: "user", Content: "hi"}}, 0, 8, RawOptions{NoThinking: true})
	assertKind(t, err, ErrorHTTPStatus)
	if other != 1 {
		t.Fatalf("a refusal about stop was asked again %d times", other)
	}
}

func TestPredictionFailuresAreNamed(t *testing.T) {
	server := chatServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "quota exceeded", http.StatusTooManyRequests)
	})
	_, err := NewClient().CompleteFIM(context.Background(), server.URL+"/v1/completions", "m", "k", "p", "", 0, 8, nil)
	assertKind(t, err, ErrorHTTPStatus)
	var refusal *Error
	if errors.As(err, &refusal) && (refusal.Status != http.StatusTooManyRequests || refusal.Body == "") {
		t.Errorf("refusal = %+v", refusal)
	}

	if _, err := NewClient().CompleteFIM(context.Background(), server.URL+"/v1/completions", "m", " ", "p", "", 0, 8, nil); err == nil {
		t.Fatal("a missing key was not an error")
	} else {
		assertKind(t, err, ErrorMissingKey)
	}
	if _, err := NewClient().CompleteFIM(context.Background(), server.URL+"/v1/completions", "", "k", "p", "", 0, 8, nil); err == nil {
		t.Fatal("a missing model was not an error")
	} else {
		assertKind(t, err, ErrorNotConfigured)
	}
}

func TestPredictionTimesOut(t *testing.T) {
	// The handler answers only once the test lets it: the client gives up at its
	// deadline, and nothing here waits on how long that took.
	release := make(chan struct{})
	server := chatServer(t, func(w http.ResponseWriter, r *http.Request) { <-release })
	t.Cleanup(func() { close(release) })
	client := NewClient()
	client.Timeout = 20 * time.Millisecond
	_, err := client.CompleteFIM(context.Background(), server.URL+"/v1/completions", "m", "k", "p", "", 0, 8, nil)
	assertKind(t, err, ErrorTimeout)
}
