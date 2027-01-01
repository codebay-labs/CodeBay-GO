package contextengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

type liveRoundTripper func(*http.Request) (*http.Response, error)

func (f liveRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Unlike the direct recovery assertion in TestLiveMagpieContext, this test
// requires an actual model tool call, then feeds the retrieved result to the
// model. The gateway receives at most three bounded, synthetic requests.
func TestLiveMagpieRecoveryLoop(t *testing.T) {
	if os.Getenv("CODEBAY_LIVE_MAGPIE") != "1" || os.Getenv("CODEBAY_MAGPIE_SCENARIO") != "recovery" {
		t.Skip("opt-in recovery loop")
	}
	key, model := os.Getenv("CODEBAY_MAGPIE_KEY"), os.Getenv("CODEBAY_MAGPIE_MODEL")
	endpoint := os.Getenv("CODEBAY_MAGPIE_URL")
	if endpoint == "" {
		endpoint = "http://127.0.0.1:3425/v1"
	}
	u, err := url.Parse(endpoint)
	if key == "" || model == "" || err != nil || u.Scheme != "http" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") || u.User != nil {
		t.Fatal("invalid local gateway setup")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	client := &http.Client{Timeout: 40 * time.Second}
	e := New(Options{Dir: t.TempDir(), MaxBytes: 32 << 20})
	defer e.Close()
	rt, err := e.OpenRoute(ctx, RouteOptions{SessionID: "recovery", ProviderID: "fixture", Agent: "deepSeek", Protocol: "openai", Model: model, Window: 4000, MaxOutput: 512, Tools: true})
	if err != nil {
		t.Fatal(err)
	}
	base, err := rt.BindURL(endpoint, "openai")
	if err != nil {
		t.Fatal("gateway bind failed")
	}
	secretFact := "AMBER-7429-Q7"
	// Synthetic old tool output carries one fact inside a line omitted by the
	// preview. Do not pass it to the model unless a real context_read requests it.
	var fixture map[string]any
	_ = json.Unmarshal(chatBody("Synthetic fixture; follow the final question.", model, []string{"A", "B", "C", "D"}, 80), &fixture)
	msgs := fixture["messages"].([]any)
	outA := msgs[2].(map[string]any)
	lines := strings.Split(outA["content"].(string), "\n")
	lines[36] = "row A 036 " + secretFact
	outA["content"] = strings.Join(lines, "\n")
	msgs[len(msgs)-1] = map[string]any{"role": "user", "content": "Find the exact short identifier at line 37 of batch A's old tool output (row A 036). It may be folded. If it is absent from the excerpt, call context_read with the ref, offset 37 and limit 1; do not guess. Return only the exact identifier after reading."}
	fixture["max_tokens"] = 512
	fixture["thinking"] = map[string]any{"type": "disabled"}
	fixture["tools"] = []any{
		map[string]any{"type": "function", "function": map[string]any{"name": "run", "description": "Historical fixture only. Do not call.", "parameters": map[string]any{"type": "object"}}},
		map[string]any{"type": "function", "function": map[string]any{"name": "context_read", "description": "Read missing original folded text by its visible ref and 1-based line offset.", "parameters": map[string]any{"type": "object", "properties": map[string]any{"ref": map[string]any{"type": "string"}, "offset": map[string]any{"type": "integer"}, "limit": map[string]any{"type": "integer"}}, "required": []string{"ref", "offset", "limit"}}}},
	}
	fixture["tool_choice"] = "auto"
	upstream := e.httpClient()
	transport := upstream.Transport
	var sent int
	upstream.Transport = liveRoundTripper(func(r *http.Request) (*http.Response, error) {
		b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			return nil, err
		}
		r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(b))
		if sent == 0 && (bytes.Contains(b, []byte(secretFact)) || len(refsIn(b)) == 0) {
			return nil, errors.New("first forwarded request did not hide the old fact behind a ref")
		}
		sent++
		return transport.RoundTrip(r)
	})
	recovered := false
	totalIn, totalOut := 0, 0
	for round := 1; round <= 3; round++ {
		fixture["messages"] = msgs
		body := marshalJSON(fixture)
		started := time.Now()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(base, "/")+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("recovery request failed (%T)", err)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("recovery response status=%d forwarded=%d", resp.StatusCode, sent)
		}
		var reply struct {
			Choices []struct {
				Message json.RawMessage
				Finish  string `json:"finish_reason"`
			} `json:"choices"`
			Usage struct {
				Prompt     int `json:"prompt_tokens"`
				Completion int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(raw, &reply) != nil || len(reply.Choices) != 1 {
			t.Fatal("unexpected recovery response")
		}
		var msg struct {
			Content   string
			ToolCalls []struct {
				ID       string
				Function struct{ Name, Arguments string }
			} `json:"tool_calls"`
		}
		if json.Unmarshal(reply.Choices[0].Message, &msg) != nil {
			t.Fatal("unexpected recovery message")
		}
		totalIn += reply.Usage.Prompt
		totalOut += reply.Usage.Completion
		st := rt.statusSnapshot()
		t.Logf("RECOVERY LOOP round=%d provider_input=%d provider_output=%d elapsed_ms=%d model_tool_calls=%d folds=%d finish=%s", round, reply.Usage.Prompt, reply.Usage.Completion, time.Since(started).Milliseconds(), len(msg.ToolCalls), st.LastApplied, reply.Choices[0].Finish)
		if totalIn > 25000 || totalOut > 1500 {
			t.Fatal("recovery test token limit exceeded")
		}
		if len(msg.ToolCalls) == 0 {
			ok := recovered && strings.Contains(msg.Content, secretFact)
			t.Logf("RECOVERY LOOP final fact_ok=%t actual_model_tool_recovered=%t total_input=%d total_output=%d calls=%d", ok, recovered, totalIn, totalOut, sent)
			if !ok {
				t.Fatal("model did not independently recover and answer the hidden fact")
			}
			return
		}
		// Only execute the in-process context_read tool. No other user/system
		// tool is allowed in this test.
		msgs = append(msgs, json.RawMessage(reply.Choices[0].Message))
		for _, call := range msg.ToolCalls {
			if call.Function.Name != "context_read" {
				t.Fatal("unexpected tool request")
			}
			result, bad := rt.toolRead(json.RawMessage(call.Function.Arguments))
			if bad {
				t.Fatal("model requested a missing/unauthorized reference")
			}
			recovered = recovered || strings.Contains(result, secretFact)
			msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": call.ID, "content": result})
		}
	}
	t.Fatal("model did not finish within three calls")
}
