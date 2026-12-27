package mobilechat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const testToken = "unit-test-token-fixture-not-a-credential-abcdefghij"

// rewriteTransport sends requests addressed to the Tailscale endpoint to a
// local httptest server, recording each request before it is sent.
type rewriteTransport struct {
	base *url.URL
	mu   sync.Mutex
	reqs []recordedRequest
	rt   http.RoundTripper
}

type recordedRequest struct {
	Method string
	Host   string
	Path   string
	Query  string
	Header http.Header
	Body   string
}

func newRewriteTransport(t *testing.T, srv *httptest.Server) *rewriteTransport {
	t.Helper()
	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &rewriteTransport{base: base, rt: http.DefaultTransport}
}

func (rt *rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body string
	if req.Body != nil {
		data, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		req.Body.Close()
		body = string(data)
		req.Body = io.NopCloser(strings.NewReader(body))
	}
	rt.mu.Lock()
	rt.reqs = append(rt.reqs, recordedRequest{
		Method: req.Method,
		Host:   req.URL.Host,
		Path:   req.URL.Path,
		Query:  req.URL.RawQuery,
		Header: req.Header.Clone(),
		Body:   body,
	})
	rt.mu.Unlock()
	clone := req.Clone(req.Context())
	clone.URL.Scheme = rt.base.Scheme
	clone.URL.Host = rt.base.Host
	return rt.rt.RoundTrip(clone)
}

func (rt *rewriteTransport) requests() []recordedRequest {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return append([]recordedRequest(nil), rt.reqs...)
}

func testClient(t *testing.T, h http.HandlerFunc) (*Client, *rewriteTransport) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	rt := newRewriteTransport(t, srv)
	ep, err := ParseEndpoint("100.64.0.10:8080")
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(ep, testToken, WithTransport(rt), WithTimeout(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	return c, rt
}

func TestNewClientValidatesInputs(t *testing.T) {
	ep, _ := ParseEndpoint("100.64.0.10:8080")
	if _, err := NewClient(ep, "weak"); err == nil {
		t.Fatal("NewClient accepted a weak token")
	}
	if _, err := NewClient(Endpoint{}, testToken); err == nil {
		t.Fatal("NewClient accepted an invalid endpoint")
	}
	c, err := NewClient(ep, testToken)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	tr, ok := c.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("default transport type = %T", c.http.Transport)
	}
	if tr.Proxy != nil {
		t.Fatal("default transport must not use proxies")
	}
	if c.http.CheckRedirect == nil {
		t.Fatal("default client must install a redirect policy")
	}
	if c.http.Timeout <= 0 {
		t.Fatal("default client must have a timeout")
	}
}

func TestGroupsRequestAndDecode(t *testing.T) {
	c, rt := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/groups" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testToken {
			t.Errorf("Authorization = %q", got)
		}
		io.WriteString(w, `{"groups":[{"id":"g1","name":"Group One","members":[{"handle":"dev","name":"Dev"},{"handle":"","name":"skip"}]}]}`)
	})
	groups, err := c.Groups(context.Background())
	if err != nil {
		t.Fatalf("Groups() error = %v", err)
	}
	if len(groups) != 1 || groups[0].ID != "g1" || groups[0].Name != "Group One" {
		t.Fatalf("Groups() = %+v", groups)
	}
	if len(groups[0].Members) != 1 || groups[0].Members[0].Handle != "dev" {
		t.Fatalf("Members = %+v", groups[0].Members)
	}
	reqs := rt.requests()
	if len(reqs) != 1 || reqs[0].Host != "100.64.0.10:8080" {
		t.Fatalf("requests = %+v", reqs)
	}
	if strings.Contains(reqs[0].Path+"?"+reqs[0].Query, testToken) {
		t.Fatal("token must never appear in URL")
	}
}

func TestTopicsQueryEncoding(t *testing.T) {
	c, rt := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/topics" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if got := r.URL.Query().Get("group_id"); got != "g/1 &x" {
			t.Errorf("group_id = %q", got)
		}
		io.WriteString(w, `{"topics":[{"id":"t1","title":"Topic"}]}`)
	})
	topics, err := c.Topics(context.Background(), "g/1 &x")
	if err != nil {
		t.Fatalf("Topics() error = %v", err)
	}
	if len(topics) != 1 || topics[0].ID != "t1" || topics[0].Title != "Topic" {
		t.Fatalf("Topics() = %+v", topics)
	}
	reqs := rt.requests()
	if len(reqs) != 1 || !strings.Contains(reqs[0].Query, "group_id=g%2F1+%26x") {
		t.Fatalf("query = %q", reqs[0].Query)
	}
}

func TestCreateTopic(t *testing.T) {
	c, rt := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/topics" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("Content-Type = %q", ct)
		}
		var body CreateTopicRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if body.GroupID != "g1" || body.Title != "New topic" {
			t.Errorf("body = %+v", body)
		}
		io.WriteString(w, `{"id":"t9","title":"New topic"}`)
	})
	topic, err := c.CreateTopic(context.Background(), "g1", "  New topic  ")
	if err != nil {
		t.Fatalf("CreateTopic() error = %v", err)
	}
	if topic.ID != "t9" || topic.Title != "New topic" {
		t.Fatalf("CreateTopic() = %+v", topic)
	}
	if len(rt.requests()) != 1 {
		t.Fatalf("expected one request, got %d", len(rt.requests()))
	}
}

func TestMessagesPagingAndValidation(t *testing.T) {
	c, rt := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("group_id") != "g1" || q.Get("topic_id") != "t1" {
			t.Errorf("query = %v", q)
		}
		if q.Get("before") == "" {
			io.WriteString(w, `{"messages":[{"id":50,"sender":"Dev","kind":"member","text":"hello","status":"done"}],"has_more":true}`)
			return
		}
		if q.Get("before") != "50" {
			t.Errorf("before = %q", q.Get("before"))
		}
		io.WriteString(w, `{"messages":[{"id":49,"sender":"You","kind":"user","text":"hi","status":"running"}],"has_more":false}`)
	})
	latest, err := c.Messages(context.Background(), "g1", "t1", 0)
	if err != nil {
		t.Fatalf("Messages(latest) error = %v", err)
	}
	if len(latest.Messages) != 1 || latest.Messages[0].ID != 50 || !latest.HasMore {
		t.Fatalf("latest = %+v", latest)
	}
	if strings.Contains(rt.requests()[0].Query, "before=") {
		t.Fatalf("before must be omitted for latest: %q", rt.requests()[0].Query)
	}
	older, err := c.Messages(context.Background(), "g1", "t1", 50)
	if err != nil {
		t.Fatalf("Messages(before) error = %v", err)
	}
	if len(older.Messages) != 1 || older.Messages[0].ID != 49 || older.HasMore {
		t.Fatalf("older = %+v", older)
	}
}

func TestMessagesRejectsUnknownEnums(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"messages":[{"id":1,"sender":"Dev","kind":"bot","text":"x","status":"done"}],"has_more":false}`)
	})
	if _, err := c.Messages(context.Background(), "g1", "t1", 0); err == nil {
		t.Fatal("expected unknown kind to fail")
	}
	c2, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"messages":[{"id":1,"sender":"Dev","kind":"member","text":"x","status":"weird"}],"has_more":false}`)
	})
	if _, err := c2.Messages(context.Background(), "g1", "t1", 0); err == nil {
		t.Fatal("expected unknown status to fail")
	}
}

func TestSendMessage(t *testing.T) {
	calls := 0
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var body SendMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if body.GroupID != "g1" || body.TopicID != "t1" || body.Text != "@dev hello" {
			t.Errorf("body = %+v", body)
		}
		io.WriteString(w, `{"ok":true}`)
	})
	if err := c.SendMessage(context.Background(), "g1", "t1", "  @dev hello  "); err != nil {
		t.Fatalf("SendMessage() error = %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestSendMessageRejectsFalseOK(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"ok":false}`)
	})
	if err := c.SendMessage(context.Background(), "g1", "t1", "hello"); err == nil {
		t.Fatal("expected ok=false to fail")
	}
}

func TestWriteIsNotRetried(t *testing.T) {
	calls := 0
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, `{"error":"temporary upstream failure"}`, http.StatusBadGateway)
	})
	if err := c.SendMessage(context.Background(), "g1", "t1", "hello"); err == nil {
		t.Fatal("expected send to fail")
	}
	if calls != 1 {
		t.Fatalf("SendMessage must not retry, calls = %d", calls)
	}
	if _, err := c.CreateTopic(context.Background(), "g1", "topic"); err == nil {
		t.Fatal("expected create topic to fail")
	}
	if calls != 2 {
		t.Fatalf("CreateTopic must not retry, calls = %d", calls)
	}
}

func TestErrorSanitization(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":"bad token `+testToken+`\nline2"}`)
	})
	err := c.SendMessage(context.Background(), "g1", "t1", "hi")
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error type = %T (%v), want *APIError", err, err)
	}
	if apiErr.StatusCode != http.StatusUnauthorized || !apiErr.Unauthorized() {
		t.Fatalf("APIError = %+v", apiErr)
	}
	if strings.Contains(apiErr.Message, testToken) || strings.Contains(err.Error(), testToken) {
		t.Fatalf("token leaked in error: %q", err.Error())
	}
	if strings.ContainsAny(apiErr.Message, "\n\r") {
		t.Fatalf("error message is not single-line: %q", apiErr.Message)
	}
	if !strings.Contains(apiErr.Message, "***") {
		t.Fatalf("redaction marker missing: %q", apiErr.Message)
	}
}

func TestErrorFallbacks(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, `not json`)
	})
	_, err := c.Groups(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Message == "" || strings.Contains(apiErr.Message, "not json") {
		t.Fatalf("unexpected fallback error: %v", err)
	}
}

func TestRedirectRejected(t *testing.T) {
	calls := 0
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Redirect(w, r, "http://100.64.0.99:9999/v1/groups", http.StatusFound)
	})
	_, err := c.Groups(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusFound {
		t.Fatalf("redirect error = %v", err)
	}
	if calls != 1 {
		t.Fatalf("redirect must not be followed, calls = %d", calls)
	}
}

func TestOversizedResponseRejected(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, strings.Repeat("a", int(MaxResponseBytes)+10))
	})
	if _, err := c.Groups(context.Background()); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("expected too large error, got %v", err)
	}
}

func TestInvalidJSONRejected(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"groups":`)
	})
	if _, err := c.Groups(context.Background()); err == nil {
		t.Fatal("expected invalid JSON error")
	}
}

func TestValidationStopsBeforeNetwork(t *testing.T) {
	c, rt := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler should not be called")
	})
	ctx := context.Background()
	if _, err := c.Topics(ctx, ""); !errors.Is(err, ErrEmptyGroupID) {
		t.Fatalf("Topics(empty) error = %v", err)
	}
	if _, err := c.CreateTopic(ctx, "g1", "  "); !errors.Is(err, ErrEmptyTopicTitle) {
		t.Fatalf("CreateTopic(empty title) error = %v", err)
	}
	if _, err := c.CreateTopic(ctx, "g1", strings.Repeat("x", MaxTopicTitleRunes+1)); !errors.Is(err, ErrTopicTitleTooLong) {
		t.Fatalf("CreateTopic(long title) error = %v", err)
	}
	if _, err := c.Messages(ctx, "g1", "", 0); !errors.Is(err, ErrEmptyTopicID) {
		t.Fatalf("Messages(empty topic) error = %v", err)
	}
	if err := c.SendMessage(ctx, "g1", "t1", " \n "); !errors.Is(err, ErrEmptyMessage) {
		t.Fatalf("SendMessage(empty) error = %v", err)
	}
	if err := c.SendMessage(ctx, "g1", "t1", strings.Repeat("x", MaxMessageRunes+1)); !errors.Is(err, ErrMessageTooLong) {
		t.Fatalf("SendMessage(long) error = %v", err)
	}
	if len(rt.requests()) != 0 {
		t.Fatalf("invalid input reached network: %d requests", len(rt.requests()))
	}
}

func TestContextCancellation(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Groups(ctx); err == nil {
		t.Fatal("expected canceled request to fail")
	}
}

func TestForbiddenIsRecoverableNotUnauthorized(t *testing.T) {
	calls := 0
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"error":"peer node temporarily offline"}`)
			return
		}
		io.WriteString(w, `{"groups":[]}`)
	})
	_, err := c.Groups(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error type = %T (%v), want *APIError", err, err)
	}
	if apiErr.StatusCode != http.StatusForbidden || apiErr.Unauthorized() || !apiErr.Forbidden() {
		t.Fatalf("403 must be forbidden but not unauthorized: %+v", apiErr)
	}
	if apiErr.Message != "peer node temporarily offline" {
		t.Fatalf("message = %q", apiErr.Message)
	}
	// The same bridge request succeeds once the peer is reachable again.
	groups, err := c.Groups(context.Background())
	if err != nil || len(groups) != 0 || calls != 2 {
		t.Fatalf("after 403->200: groups=%v err=%v calls=%d", groups, err, calls)
	}
}

func TestTopicsAndMessagesDecodeMetadata(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/topics":
			io.WriteString(w, `{"topics":[{"id":"t1","title":"Topic","status":"resolved","is_main":true,"parent_msg_id":7,"done_means":"done when green","verify":{"state":"pass","command":"go test ./...","at":"2026-01-02T03:04:05Z"}}]}`)
		case "/v1/messages":
			io.WriteString(w, `{"messages":[{"id":1,"sender":"Dev","sender_handle":"dev","kind":"member","text":"hi","status":"done","created_at":"2026-01-02T03:04:05Z","duration_ms":1500,"tools":[{"name":"run_tests","kind":"shell","status":"done","duration_ms":500}]}],"has_more":false}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	topics, err := c.Topics(context.Background(), "g1")
	if err != nil {
		t.Fatalf("Topics() error = %v", err)
	}
	if len(topics) != 1 || topics[0].Status != "resolved" || !topics[0].IsMain || topics[0].ParentMsgID != 7 ||
		topics[0].DoneMeans != "done when green" || topics[0].Verify.State != "pass" ||
		topics[0].Verify.Command != "go test ./..." || topics[0].Verify.At != "2026-01-02T03:04:05Z" {
		t.Fatalf("Topics() = %+v", topics)
	}
	page, err := c.Messages(context.Background(), "g1", "t1", 0)
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	m := page.Messages[0]
	if m.SenderHandle != "dev" || m.CreatedAt != "2026-01-02T03:04:05Z" || m.DurationMs != 1500 ||
		len(m.Tools) != 1 || m.Tools[0] != (Tool{Name: "run_tests", Kind: "shell", Status: "done", DurationMs: 500}) {
		t.Fatalf("message = %+v", m)
	}
}

func TestEqualMessagesIncludesMetadata(t *testing.T) {
	base := Message{ID: 1, Sender: "Dev", Kind: KindMember, Text: "hi", Status: StatusDone,
		Tools: []Tool{{Name: "run_tests", Kind: "shell", Status: "done", DurationMs: 500}}}
	if !EqualMessages([]Message{base}, []Message{base}) {
		t.Fatal("identical messages should be equal")
	}
	changed := base
	changed.SenderHandle = "dev"
	if EqualMessages([]Message{base}, []Message{changed}) {
		t.Fatal("sender handle change must trigger a UI update")
	}
	changed = base
	changed.CreatedAt = "2026-01-02T03:04:05Z"
	if EqualMessages([]Message{base}, []Message{changed}) {
		t.Fatal("created_at change must trigger a UI update")
	}
	changed = base
	changed.Tools = []Tool{{Name: "run_tests", Kind: "shell", Status: "running", DurationMs: 500}}
	if EqualMessages([]Message{base}, []Message{changed}) {
		t.Fatal("tool status change must trigger a UI update")
	}
}
