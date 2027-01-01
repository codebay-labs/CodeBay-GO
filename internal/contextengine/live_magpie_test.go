package contextengine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// Opt-in integration test. Default go test never contacts a model or requires
// credentials. Supply the key privately via CODEBAY_MAGPIE_KEY, a model from
// the local gateway, and an explicit scenario; no secrets are logged.
func TestLiveMagpieContext(t *testing.T) {
	if os.Getenv("CODEBAY_LIVE_MAGPIE") != "1" {
		t.Skip("opt-in live gateway test")
	}
	endpoint := os.Getenv("CODEBAY_MAGPIE_URL")
	if endpoint == "" {
		endpoint = "http://127.0.0.1:3425/v1"
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") || u.User != nil {
		t.Fatal("expected authorized local HTTP gateway")
	}
	key := os.Getenv("CODEBAY_MAGPIE_KEY")
	model := os.Getenv("CODEBAY_MAGPIE_MODEL")
	if key == "" || model == "" {
		t.Fatal("missing opt-in gateway credentials/model")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	client := &http.Client{Timeout: 45 * time.Second}
	e := New(Options{Dir: t.TempDir(), MaxBytes: 32 << 20})
	defer e.Close()
	compositeJSON, _ := json.Marshal([]string{"magpie", model})
	low := marshalJSON(map[string]any{"model": model, "max_tokens": 512, "thinking": map[string]any{"type": "disabled"}, "messages": []any{map[string]any{"role": "system", "content": "Answer the test instruction in plain text with no explanation."}, map[string]any{"role": "user", "content": "Return exactly CODEBAY-ALPHA."}}})
	var highRoot map[string]any
	_ = json.Unmarshal(chatBody("Synthetic QA fixture. Follow the final question.", model, []string{"A", "B", "C", "D"}, 80), &highRoot)
	msgs := highRoot["messages"].([]any)
	msgs[len(msgs)-1] = map[string]any{"role": "user", "content": "From the earlier tool results, report the literal error marker for batch A and the tail marker for batch D. Answer only the two markers."}
	highRoot["max_tokens"] = 512
	highRoot["thinking"] = map[string]any{"type": "disabled"}
	// These are synthetic prior tool results, not real requests to run tools.
	highRoot["tools"] = []any{map[string]any{"type": "function", "function": map[string]any{"name": "run", "description": "Synthetic fixture only", "parameters": map[string]any{"type": "object", "properties": map[string]any{}}}}}
	highRoot["tool_choice"] = "none"
	high := marshalJSON(highRoot)
	run := func(name string, body []byte, managed bool, routeModel string, window int) {
		t.Helper()
		target := strings.TrimSuffix(endpoint, "/") + "/chat/completions"
		var rt *Route
		if managed {
			var err error
			rt, err = e.OpenRoute(ctx, RouteOptions{SessionID: name, ProviderID: "fixture-provider", Agent: "deepSeek", Protocol: "openai", Model: routeModel, Window: window, MaxOutput: 512, Tools: true})
			if err != nil {
				t.Fatal("fixture setup failed")
			}
			base, err := rt.BindURL(endpoint, "openai")
			if err != nil {
				t.Fatal("fixture binding failed")
			}
			target = strings.TrimSuffix(base, "/") + "/chat/completions"
		}
		start := time.Now()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			t.Fatal("fixture request creation failed")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s transport failed (%T)", name, err)
		}
		headerMS := time.Since(start).Milliseconds()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("%s gateway status=%d response_bytes=%d", name, resp.StatusCode, len(raw))
		}
		var got struct {
			Choices []struct {
				Message struct {
					Content   string `json:"content"`
					Reasoning string `json:"reasoning_content"`
				}
				Finish string `json:"finish_reason"`
			} `json:"choices"`
			Usage struct {
				Prompt     int `json:"prompt_tokens"`
				Completion int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(raw, &got) != nil || len(got.Choices) == 0 {
			t.Fatalf("%s invalid gateway response", name)
		}
		output := got.Choices[0].Message.Content
		factOK := strings.Contains(output, "CODEBAY-ALPHA")
		if bytes.Equal(body, high) {
			factOK = strings.Contains(output, "failed-A") && strings.Contains(output, "TAIL-D")
		}
		done := time.Now()
		t.Logf("LIVE %s body_bytes=%d est_input=%d provider_input=%d provider_output=%d headers_ms=%d elapsed_ms=%d fact_ok=%t finish=%s content_chars=%d reasoning_chars=%d", name, len(body), EstimateTokens(string(body)), got.Usage.Prompt, got.Usage.Completion, headerMS, done.Sub(start).Milliseconds(), factOK, got.Choices[0].Finish, len(output), len(got.Choices[0].Message.Reasoning))
		if rt != nil {
			reading := e.Usage(ctx, UsageQuery{SessionID: name, ProviderID: "fixture-provider", Start: start.UnixMilli(), End: done.UnixMilli()})
			st := rt.statusSnapshot()
			t.Logf("ENGINE %s health=%s reason=%s proxy=%s input=%d output=%d window=%d budget=%d last_input_est=%d folds=%d saved_est=%d", name, reading.Health, reading.Reason, reading.ProxyUsage, reading.Input, reading.Output, st.Window, st.InputBudget, st.LastInputTokens, reading.Folds, reading.Compression)
			for _, ref := range st.ActiveRefs {
				row, ok, _ := e.store.getContent(ref, name)
				if !ok {
					t.Fatalf("%s lost original content", name)
				}
				if strings.Contains(row.Raw, "failed-A") {
					got, bad := rt.toolRead(marshalJSON(map[string]any{"ref": ref, "offset": 1, "limit": 4}))
					if bad || !strings.Contains(got, "failed-A") {
						t.Fatal("retained marker not recoverable")
					}
					t.Logf("RECOVERY %s recovered_expected_fact=true", name)
				}
			}
		}
		if got.Usage.Prompt > 20000 || got.Usage.Completion > 1000 {
			t.Fatal("test token limit exceeded; stopping further calls")
		}
	}
	switch os.Getenv("CODEBAY_MAGPIE_SCENARIO") {
	case "baseline":
		run("low-direct", low, false, "", 0)
		run("low-managed-picker", low, true, string(compositeJSON), 1000000)
		run("high-direct", high, false, "", 0)
		run("high-managed-picker", high, true, string(compositeJSON), 4000)
	case "fold":
		run("high-managed-exact", high, true, model, 4000)
	case "recheck":
		run("low-managed-picker", low, true, string(compositeJSON), 1000000)
		run("high-direct", high, false, "", 0)
		run("high-managed-picker", high, true, string(compositeJSON), 4000)
	default:
		t.Fatal("choose baseline, fold or recheck scenario explicitly")
	}
}
