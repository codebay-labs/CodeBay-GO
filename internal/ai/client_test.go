package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testSettings(serverURL string) Settings {
	return Settings{BaseURL: serverURL + "/v1", Model: "test-model", Temperature: 0.2, MaxTokens: 512}
}

func chatServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

// replyWith answers a request with one reply in the shape a server uses.
func replyWith(content string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": content}}},
		})
	}
}

func TestCompleteSendsTheConfiguredRequest(t *testing.T) {
	var path, auth, contentType string
	var body struct {
		Model       string    `json:"model"`
		Messages    []Message `json:"messages"`
		Temperature float64   `json:"temperature"`
		MaxTokens   int       `json:"max_tokens"`
		Stream      *bool     `json:"stream"`
	}
	server := chatServer(t, func(w http.ResponseWriter, r *http.Request) {
		path, auth, contentType = r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		replyWith("  feat(cli): add a flag  ")(w, r)
	})

	got, err := NewClient().Complete(
		context.Background(), testSettings(server.URL), "system words", "user words", " sk-1 ")
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if got != "feat(cli): add a flag" {
		t.Errorf("reply = %q, want it trimmed", got)
	}
	if path != "/v1/chat/completions" || auth != "Bearer sk-1" || contentType != "application/json" {
		t.Errorf("path/auth/content type = %q/%q/%q", path, auth, contentType)
	}
	if body.Model != "test-model" || body.Temperature != 0.2 || body.MaxTokens != 512 || body.Stream != nil {
		t.Errorf("body = %+v", body)
	}
	if len(body.Messages) != 2 || body.Messages[0] != (Message{"system", "system words"}) ||
		body.Messages[1] != (Message{"user", "user words"}) {
		t.Errorf("messages = %+v", body.Messages)
	}
}

func TestCompleteReadsAWholeConversationAndContentParts(t *testing.T) {
	var messages []Message
	server := chatServer(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []Message `json:"messages"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		messages = body.Messages
		io.WriteString(w, `{"choices":[{"message":{"content":[{"text":"one "},{"text":"two"}]}}]}`)
	})

	conversation := []Message{{"system", "s"}, {"user", "u"}, {"assistant", "a"}, {"user", "u2"}}
	got, err := NewClient().CompleteMessages(
		context.Background(), testSettings(server.URL), conversation, "k")
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if got != "one two" {
		t.Errorf("content parts answered %q", got)
	}
	if len(messages) != 4 || messages[2] != (Message{"assistant", "a"}) {
		t.Errorf("messages sent = %+v", messages)
	}
}

func TestCompleteRejectsAnUnusableReply(t *testing.T) {
	for _, body := range []string{
		`{"choices":[{"message":{"content":"   \n\t "}}]}`,
		`{"choices":[{"message":{"content":null}}]}`,
		`{"choices":[]}`,
		`{}`,
		"<html>not json</html>",
	} {
		server := chatServer(t, func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, body)
		})
		_, err := NewClient().Complete(context.Background(), testSettings(server.URL), "s", "p", "k")
		assertKind(t, err, ErrorMalformed)
	}
}

func TestCompleteCarriesTheRefusalBody(t *testing.T) {
	server := chatServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"message":"invalid api key"}}`)
	})
	_, err := NewClient().Complete(context.Background(), testSettings(server.URL), "s", "p", "k")
	assertKind(t, err, ErrorHTTPStatus)

	var failure *Error
	if !errors.As(err, &failure) {
		t.Fatalf("error = %T", err)
	}
	if failure.Status != http.StatusUnauthorized || !strings.Contains(failure.Body, "invalid api key") {
		t.Errorf("failure = %+v", failure)
	}
	if !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "invalid api key") {
		t.Errorf("message = %q", err.Error())
	}
	// The alert is a sentence, not the request the server echoed back.
	if got := truncateForError("  short refusal  "); got != "short refusal" {
		t.Errorf("short body = %q", got)
	}
	if runes := []rune(truncateForError(strings.Repeat("x", 400))); len(runes) != 301 {
		t.Errorf("long body kept %d runes", len(runes))
	}
}

func TestCompleteClassifiesTimeouts(t *testing.T) {
	release := make(chan struct{})
	server := chatServer(t, func(w http.ResponseWriter, r *http.Request) {
		<-release
		replyWith("late")(w, r)
	})
	defer close(release)

	_, err := (&Client{Timeout: 40 * time.Millisecond}).Complete(
		context.Background(), testSettings(server.URL), "s", "p", "k")
	assertKind(t, err, ErrorTimeout)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, err = NewClient().Complete(ctx, testSettings(server.URL), "s", "p", "k")
	assertKind(t, err, ErrorTimeout)
}

func TestCompleteClassifiesAnUnreachableServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	address := server.URL
	server.Close()

	_, err := NewClient().Complete(context.Background(), testSettings(address), "s", "p", "k")
	assertKind(t, err, ErrorNetwork)
}

func TestCompleteRefusesBeforeSending(t *testing.T) {
	var requests int
	server := chatServer(t, func(w http.ResponseWriter, r *http.Request) { requests++ })

	_, err := NewClient().Complete(context.Background(), Settings{BaseURL: server.URL}, "s", "p", "k")
	assertKind(t, err, ErrorNotConfigured)
	_, err = NewClient().Complete(context.Background(), testSettings(server.URL), "s", "p", "  ")
	assertKind(t, err, ErrorMissingKey)
	_, err = NewClient().Complete(context.Background(),
		Settings{BaseURL: "api.openai.com", Model: "m"}, "s", "p", "k")
	assertKind(t, err, ErrorInvalidURL)

	if requests != 0 {
		t.Errorf("%d requests were sent", requests)
	}
}

func assertKind(t *testing.T, err error, want ErrorKind) {
	t.Helper()
	var failure *Error
	if !errors.As(err, &failure) {
		t.Fatalf("error = %T (%v), want %s", err, err, want)
	}
	if failure.Kind != want {
		t.Fatalf("kind = %s, want %s (%v)", failure.Kind, want, err)
	}
}
