package chatbridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const (
	testToken      = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ_-"
	tailRemote     = "100.64.0.10:54321"
	testGroupID    = "g1"
	testTopicID    = "t1"
	testUpstreamID = 123
)

type createTopicCall struct {
	ChannelID string
	Title     string
}

type pageCall struct {
	TopicID string
	Before  int64
	Limit   int
}

type sendCall struct {
	ChannelID string
	TopicID   string
	Text      string
	Images    []Image
	ReplyTo   int64
}

type fakeBackend struct {
	mu          sync.Mutex
	list        []ChannelInfo
	listErr     error
	channels    map[string]ChannelInfo
	getErr      map[string]error
	createTopic TopicInfo
	createErr   error
	page        MessagePage
	pageErr     error
	sendErr     error
	hideErr     error
	statusErr   error
	gets        []string
	creates     []createTopicCall
	pages       []pageCall
	sends       []sendCall
	hides       []hideChannelRequest
	statuses    []topicStatusRequest
	preview     FilePreview
	previewErr  error
	previews    []FilePreviewRequest
}

func newFakeBackend() *fakeBackend {
	group := ChannelInfo{
		ID:      testGroupID,
		Kind:    "group",
		Name:    "Team",
		Members: []MemberInfo{{Handle: "dev", Name: "Dev"}},
		Topics:  []TopicInfo{{ID: testTopicID, Title: "Topic"}},
	}
	other := ChannelInfo{
		ID:      "g2",
		Kind:    "group",
		Name:    "Other",
		Members: []MemberInfo{},
		Topics:  []TopicInfo{{ID: "t2", Title: "Other topic"}},
	}
	dm := ChannelInfo{
		ID:      "d1",
		Kind:    "dm",
		Name:    "Private",
		Members: []MemberInfo{{Handle: "u1", Name: "User"}},
		Topics:  []TopicInfo{{ID: "td1", Title: "DM topic"}},
	}
	return &fakeBackend{
		list:        []ChannelInfo{group, dm, other},
		channels:    map[string]ChannelInfo{group.ID: group, other.ID: other, dm.ID: dm},
		getErr:      map[string]error{},
		createTopic: TopicInfo{ID: "t9", Title: "New topic"},
		page: MessagePage{
			Messages: []MessageInfo{
				{ID: 1, Sender: "你", Kind: "user", Text: "hello", Status: "done"},
				{ID: 2, Sender: "Dev", Kind: "member", Text: "working", Status: "running"},
			},
			HasMore: true,
		},
	}
}

func (f *fakeBackend) ListChannels(context.Context) ([]ChannelInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]ChannelInfo, len(f.list))
	copy(out, f.list)
	return out, nil
}

func (f *fakeBackend) GetChannel(_ context.Context, id string) (ChannelInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets = append(f.gets, id)
	if err := f.getErr[id]; err != nil {
		return ChannelInfo{}, err
	}
	ch, ok := f.channels[id]
	if !ok {
		return ChannelInfo{}, ErrNotFound
	}
	return ch, nil
}

func (f *fakeBackend) CreateTopic(_ context.Context, channelID, title string) (TopicInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creates = append(f.creates, createTopicCall{ChannelID: channelID, Title: title})
	if f.createErr != nil {
		return TopicInfo{}, f.createErr
	}
	return f.createTopic, nil
}

func (f *fakeBackend) PageMessages(_ context.Context, topicID string, before int64, limit int) (MessagePage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages = append(f.pages, pageCall{TopicID: topicID, Before: before, Limit: limit})
	if f.pageErr != nil {
		return MessagePage{}, f.pageErr
	}
	return f.page, nil
}

func (f *fakeBackend) SendMessage(_ context.Context, channelID, topicID, text string, images []Image, replyTo int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, sendCall{ChannelID: channelID, TopicID: topicID, Text: text, Images: images, ReplyTo: replyTo})
	return f.sendErr
}

func (f *fakeBackend) SetChannelHiddenInAll(_ context.Context, channelID string, hidden bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hides = append(f.hides, hideChannelRequest{GroupID: channelID, Hidden: &hidden})
	return f.hideErr
}

func (f *fakeBackend) SetTopicStatus(_ context.Context, topicID, status string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = append(f.statuses, topicStatusRequest{TopicID: topicID, Status: status})
	return f.statusErr
}

func (f *fakeBackend) FilePreview(_ context.Context, req FilePreviewRequest) (FilePreview, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.previews = append(f.previews, req)
	if f.previewErr != nil {
		return FilePreview{}, f.previewErr
	}
	return f.preview, nil
}

func (f *fakeBackend) counts() (gets, creates, pages, sends int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.gets), len(f.creates), len(f.pages), len(f.sends)
}

func newTestServer(t *testing.T, backend Backend) *Server {
	t.Helper()
	return newTestServerWithTailscale(t, backend, newFakeTailscale(), 0)
}

func newTestServerWithTailscale(t *testing.T, backend Backend, ts TailscaleClient, tailscaleTimeout time.Duration) *Server {
	t.Helper()
	s, err := NewServer(Config{
		Backend:          backend,
		Tailscale:        ts,
		Token:            testToken,
		UpstreamTimeout:  2 * time.Second,
		TailscaleTimeout: tailscaleTimeout,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return s
}

func newBridgeWithIPC(t *testing.T, respond func(method string, params json.RawMessage) (any, error)) (*Server, *fakeIPC) {
	t.Helper()
	fake := newFakeIPC(t, respond)
	backend := NewIPCBackend(fake.socket, 2*time.Second)
	server, err := NewServer(Config{
		Backend:         backend,
		Tailscale:       newFakeTailscale(),
		Token:           testToken,
		UpstreamTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return server, fake
}

func request(server *Server, method, target, body string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.RemoteAddr = tailRemote
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	if mutate != nil {
		mutate(req)
	}
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	return rec
}

func assertError(t *testing.T, rec *httptest.ResponseRecorder, status int) string {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, status, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type = %q", ct)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("error body not JSON: %v; body=%s", err, rec.Body.String())
	}
	if len(body) != 1 {
		t.Fatalf("error body keys = %v", body)
	}
	msg, ok := body["error"].(string)
	if !ok || strings.TrimSpace(msg) == "" {
		t.Fatalf("error body = %s", rec.Body.String())
	}
	return msg
}

func TestAuthorizationAndPeerChecks(t *testing.T) {
	backend := newFakeBackend()
	server := newTestServer(t, backend)

	if rec := request(server, http.MethodGet, "/v1/groups", "", nil); rec.Code != http.StatusOK {
		t.Fatalf("valid request status = %d; body=%s", rec.Code, rec.Body.String())
	}
	// Unauthorized requests must never reach the backend.
	beforeGets, _, _, _ := backend.counts()
	for _, tc := range []struct {
		name   string
		mutate func(*http.Request)
	}{
		{"missing", func(r *http.Request) { r.Header.Del("Authorization") }},
		{"wrong", func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer wrong-token-wrong-token-wrong-token-wrong-token")
		}},
		{"empty bearer", func(r *http.Request) { r.Header.Set("Authorization", "Bearer ") }},
		{"basic", func(r *http.Request) { r.Header.Set("Authorization", "Basic "+testToken) }},
		{"extra space", func(r *http.Request) { r.Header.Set("Authorization", "Bearer  "+testToken) }},
		{"two headers", func(r *http.Request) {
			r.Header.Add("Authorization", "Bearer "+testToken)
		}},
		{"query token", func(r *http.Request) { r.Header.Del("Authorization") }},
	} {
		target := "/v1/groups"
		if tc.name == "query token" {
			target += "?token=" + testToken
		}
		rec := request(server, http.MethodGet, target, "", tc.mutate)
		msg := assertError(t, rec, http.StatusUnauthorized)
		if strings.Contains(msg, testToken) || strings.Contains(rec.Body.String(), testToken) {
			t.Fatalf("%s leaked token in response", tc.name)
		}
	}
	afterGets, _, _, _ := backend.counts()
	if afterGets != beforeGets {
		t.Fatalf("unauthorized requests reached backend: %d -> %d", beforeGets, afterGets)
	}
	// Lowercase scheme is accepted; auth must not require a URL token.
	rec := request(server, http.MethodGet, "/v1/groups", "", func(r *http.Request) {
		r.Header.Set("Authorization", "bearer "+testToken)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("lowercase bearer status = %d", rec.Code)
	}
	// Unknown paths still require authentication.
	rec = request(server, http.MethodGet, "/v1/unknown", "", func(r *http.Request) {
		r.Header.Del("Authorization")
	})
	assertError(t, rec, http.StatusUnauthorized)
	rec = request(server, http.MethodGet, "/v1/unknown", "", nil)
	assertError(t, rec, http.StatusNotFound)

	// Non-Tailscale peers are rejected before auth.
	beforeGets, _, _, _ = backend.counts()
	for _, remote := range []string{
		"192.168.1.5:1000",
		"100.63.255.255:1",
		"100.128.0.1:1",
		"127.0.0.1:1",
		"[fd7a:115c:a1e0::1]:1234",
		"100.64.0.1",
		"",
	} {
		rec := request(server, http.MethodGet, "/v1/groups", "", func(r *http.Request) {
			r.RemoteAddr = remote
		})
		assertError(t, rec, http.StatusForbidden)
	}
	rec = request(server, http.MethodGet, "/v1/groups", "", func(r *http.Request) {
		r.RemoteAddr = "8.8.8.8:1234"
		r.Header.Set("X-Forwarded-For", "100.64.0.10")
		r.Header.Set("X-Real-IP", "100.64.0.10")
	})
	assertError(t, rec, http.StatusForbidden)
	afterGets, _, _, _ = backend.counts()
	if afterGets != beforeGets {
		t.Fatalf("rejected peers reached backend: %d -> %d", beforeGets, afterGets)
	}
	// Absolute-form (proxy style) requests are rejected.
	rec = request(server, http.MethodGet, "http://100.64.0.10/v1/groups", "", nil)
	assertError(t, rec, http.StatusBadRequest)
}

func TestListenAndRemoteValidation(t *testing.T) {
	for _, addr := range []string{"100.64.0.1:8787", "100.127.255.254:1", "100.100.100.100:8080"} {
		if _, err := ValidateListenAddr(addr); err != nil {
			t.Fatalf("ValidateListenAddr(%q): %v", addr, err)
		}
	}
	for _, addr := range []string{
		"0.0.0.0:8787",
		":8787",
		"localhost:8787",
		"127.0.0.1:8787",
		"192.168.1.1:8787",
		"100.63.255.255:1",
		"100.128.0.1:1",
		"[::]:8787",
		"[fd7a:115c:a1e0::1]:8787",
		"[::ffff:100.64.0.1]:8787",
		"100.64.0.1:0",
		"100.64.0.1:65536",
		"100.64.0.1",
		"",
	} {
		if got, err := ValidateListenAddr(addr); err == nil {
			t.Fatalf("ValidateListenAddr(%q) = %v, want error", addr, got)
		}
	}
	if !IsTailscaleRemote("100.64.0.10:1234") || !IsTailscaleRemote("[100.127.0.1]:1234") {
		t.Fatal("expected tailnet remotes to pass")
	}
	for _, remote := range []string{"100.63.0.1:1", "100.128.0.1:1", "127.0.0.1:1", "[fd7a::1]:1", "bad"} {
		if IsTailscaleRemote(remote) {
			t.Fatalf("IsTailscaleRemote(%q) = true", remote)
		}
	}
}

func TestGroupsThroughFakeIPC(t *testing.T) {
	server, fake := newBridgeWithIPC(t, func(method string, params json.RawMessage) (any, error) {
		if method != protocol.MethodChannelsList {
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "method %s", method)
		}
		if strings.TrimSpace(string(params)) != `{"mobile":true}` {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "unexpected params")
		}
		return []map[string]any{
			{
				"id":       "g1",
				"kind":     "group",
				"name":     "Group",
				"work_dir": "/secret/work",
				"persona":  "secret-persona",
				"policies": []string{"secret-policy"},
				"remote":   map[string]any{"host": "secret-host"},
				"lead_id":  "secret-lead",
				"members":  []map[string]any{{"handle": "dev", "name": "Dev", "display_name": "Dev", "work_dir": "/secret/dev", "session_id": "secret-session", "model": "secret-model"}},
				"topics":   []map[string]any{{"id": "t1", "title": "Topic", "verify": "secret-verify"}},
			},
			{"id": "d1", "kind": "dm", "name": "Private", "members": []map[string]any{{"handle": "u1", "name": "User"}}},
			{"id": "g2", "kind": "group", "name": "Empty"},
		}, nil
	})
	rec := request(server, http.MethodGet, "/v1/groups", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("content-type = %q", ct)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cache-control = %q", rec.Header().Get("Cache-Control"))
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &top); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(top) != 1 || top["groups"] == nil {
		t.Fatalf("top-level keys = %v", top)
	}
	var groups []map[string]any
	if err := json.Unmarshal(top["groups"], &groups); err != nil {
		t.Fatalf("decode groups: %v", err)
	}
	if len(groups) != 3 {
		t.Fatalf("groups = %d, want 3 (groups + DM): %s", len(groups), rec.Body.String())
	}
	first := groups[0]
	if first["id"] != "g1" || first["name"] != "Group" || first["kind"] != "group" {
		t.Fatalf("first group = %v", first)
	}
	if _, ok := first["topics"]; ok {
		t.Fatal("groups response must not include topics")
	}
	members, ok := first["members"].([]any)
	if !ok || len(members) != 1 {
		t.Fatalf("members = %#v", first["members"])
	}
	member := members[0].(map[string]any)
	if member["handle"] != "dev" || member["name"] != "Dev" {
		t.Fatalf("member = %#v", member)
	}
	if groups[1]["id"] != "d1" || groups[1]["kind"] != "dm" {
		t.Fatalf("second channel (DM) = %v", groups[1])
	}
	third := groups[2]
	emptyMembers, ok := third["members"].([]any)
	if !ok || len(emptyMembers) != 0 {
		t.Fatalf("empty members must encode as [], got %#v", third["members"])
	}
	body := rec.Body.String()
	for _, leaked := range []string{
		"/secret", "secret-persona", "secret-policy", "secret-host", "secret-lead", "secret-session", "secret-verify",
		"work_dir", "persona", "policies", "lead_id", "session_id", "verify", "topics",
	} {
		if strings.Contains(body, leaked) {
			t.Fatalf("groups response leaked %q: %s", leaked, body)
		}
	}
	if fake.Count(protocol.MethodChannelsList) != 1 {
		t.Fatalf("channels.list calls = %d", fake.Count(protocol.MethodChannelsList))
	}
}

func TestTopicsAndCreateThroughFakeIPC(t *testing.T) {
	respond := func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsGet:
			var p struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(params, &p)
			switch p.ID {
			case "g1":
				return map[string]any{
					"id":       "g1",
					"kind":     "group",
					"name":     "Group",
					"work_dir": "/secret/work",
					"topics": []map[string]any{
						{"id": "t1", "channel_id": "g1", "title": "Topic", "verify": "secret-verify", "work_dir_overrides": map[string]string{"dev": "/secret"}},
					},
				}, nil
			case "g2":
				return map[string]any{"id": "g2", "kind": "group", "name": "Other", "topics": []map[string]any{}}, nil
			case "d1":
				return map[string]any{"id": "d1", "kind": "dm", "name": "Private", "topics": []map[string]any{{"id": "td1", "title": "DM"}}}, nil
			default:
				return nil, protocol.Errorf(protocol.CodeNotFound, "missing at /secret/path")
			}
		case protocol.MethodChannelsTopicCreate:
			return map[string]any{
				"id":                 "t9",
				"channel_id":         "g1",
				"title":              "New topic",
				"verify":             "secret-verify",
				"work_dir_overrides": map[string]string{"dev": "/secret"},
			}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "method %s", method)
		}
	}
	server, fake := newBridgeWithIPC(t, respond)

	rec := request(server, http.MethodGet, "/v1/topics?group_id=g1", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("topics status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &top); err != nil {
		t.Fatal(err)
	}
	if len(top) != 1 || top["topics"] == nil {
		t.Fatalf("top-level keys = %v", top)
	}
	var topics []map[string]any
	if err := json.Unmarshal(top["topics"], &topics); err != nil {
		t.Fatal(err)
	}
	if len(topics) != 1 || len(topics[0]) != 2 || topics[0]["id"] != "t1" || topics[0]["title"] != "Topic" {
		t.Fatalf("topics = %#v", topics)
	}
	for _, leaked := range []string{"secret", "/secret", "verify", "work_dir", "channel_id"} {
		if strings.Contains(rec.Body.String(), leaked) {
			t.Fatalf("topics leaked %q: %s", leaked, rec.Body.String())
		}
	}

	if dmTopicsRec := request(server, http.MethodGet, "/v1/topics?group_id=d1", "", nil); dmTopicsRec.Code != http.StatusOK {
		t.Fatalf("dm topics status = %d; body=%s", dmTopicsRec.Code, dmTopicsRec.Body.String())
	}
	assertError(t, request(server, http.MethodGet, "/v1/topics", "", nil), http.StatusBadRequest)
	assertError(t, request(server, http.MethodGet, "/v1/topics?group_id=g1&extra=1", "", nil), http.StatusBadRequest)
	assertError(t, request(server, http.MethodGet, "/v1/topics?group_id=g1&group_id=g1", "", nil), http.StatusBadRequest)
	assertError(t, request(server, http.MethodGet, "/v1/topics?group_id=", "", nil), http.StatusBadRequest)
	rec = request(server, http.MethodGet, "/v1/topics?group_id=missing", "", nil)
	msg := assertError(t, rec, http.StatusNotFound)
	if strings.Contains(msg, "secret") {
		t.Fatalf("error leaked upstream detail: %q", msg)
	}

	rec = request(server, http.MethodPost, "/v1/topics", `{"group_id":"g1","title":"  New topic  "}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("create topic status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if len(created) != 2 || created["id"] != "t9" || created["title"] != "New topic" {
		t.Fatalf("created = %#v", created)
	}
	if strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("create response leaked sensitive fields: %s", rec.Body.String())
	}
	var createCalls []recordedIPCCall
	for _, c := range fake.Calls() {
		if c.Method == protocol.MethodChannelsTopicCreate {
			createCalls = append(createCalls, c)
		}
	}
	if len(createCalls) != 1 {
		t.Fatalf("topic.create calls = %d, want 1", len(createCalls))
	}
	call := createCalls[0]
	keys := paramKeys(call)
	if len(keys) != 2 || !keys["channel_id"] || !keys["title"] {
		t.Fatalf("topic.create params keys = %#v", keys)
	}
	var channelID, title string
	decodeParam(t, call, "channel_id", &channelID)
	decodeParam(t, call, "title", &title)
	if channelID != "g1" || title != "New topic" {
		t.Fatalf("topic.create params = %q %q", channelID, title)
	}

	// Rejected write attempts must not reach the upstream.
	before := fake.Count(protocol.MethodChannelsTopicCreate)
	for _, tc := range []struct {
		target string
		body   string
		want   int
	}{
		{"/v1/topics", `{"group_id":"g1","title":"T","verify":"yes"}`, http.StatusBadRequest},
		{"/v1/topics", `{"group_id":"g1","title":"T","members":["x"]}`, http.StatusBadRequest},
		{"/v1/topics", `{"group_id":"g1","title":"   "}`, http.StatusBadRequest},
		{"/v1/topics?extra=1", `{"group_id":"g1","title":"T"}`, http.StatusBadRequest},
		{"/v1/topics", `{"group_id":"d1","title":"T"}`, http.StatusForbidden},
		{"/v1/topics", `{"group_id":"missing","title":"T"}`, http.StatusNotFound},
		{"/v1/topics", `{"group_id":"g1","title":"` + strings.Repeat("a", 600) + `"}`, http.StatusBadRequest},
		{"/v1/topics", `{"group_id":"g1","title":"T"} trailing`, http.StatusBadRequest},
		{"/v1/topics", `{"group_id":"g1"}`, http.StatusBadRequest},
		{"/v1/topics", `{"group_id":"g1","title":"T"}`, http.StatusUnsupportedMediaType},
		{"/v1/topics", `{"group_id":"g1","title":"` + strings.Repeat("a", 70<<10) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		rec := request(server, http.MethodPost, tc.target, tc.body, func(r *http.Request) {
			if tc.want == http.StatusUnsupportedMediaType {
				r.Header.Set("Content-Type", "text/plain")
			}
		})
		assertError(t, rec, tc.want)
	}
	if after := fake.Count(protocol.MethodChannelsTopicCreate); after != before {
		t.Fatalf("rejected topic creates reached upstream: %d -> %d", before, after)
	}

	methodRec := request(server, http.MethodPut, "/v1/topics", "", nil)
	assertError(t, methodRec, http.StatusMethodNotAllowed)
	if methodRec.Header().Get("Allow") != "GET, POST" {
		t.Fatalf("Allow = %q", methodRec.Header().Get("Allow"))
	}
	groupsMethod := request(server, http.MethodPost, "/v1/groups", "{}", nil)
	assertError(t, groupsMethod, http.StatusMethodNotAllowed)
	if groupsMethod.Header().Get("Allow") != "GET" {
		t.Fatalf("groups Allow = %q", groupsMethod.Header().Get("Allow"))
	}
	assertError(t, request(server, http.MethodGet, "/v1/groups/", "", nil), http.StatusNotFound)
	assertError(t, request(server, http.MethodGet, "/v1/../v1/groups", "", nil), http.StatusNotFound)
}

func TestMessagesPaginationThroughFakeIPC(t *testing.T) {
	server, fake := newBridgeWithIPC(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsGet:
			var p struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(params, &p)
			switch p.ID {
			case "g1":
				return map[string]any{
					"id": "g1", "kind": "group", "name": "Group",
					"work_dir": "/secret/work",
					"topics":   []map[string]any{{"id": "t1", "title": "Topic"}, {"id": "t3", "title": "Second"}},
				}, nil
			case "g2":
				return map[string]any{"id": "g2", "kind": "group", "name": "Other", "topics": []map[string]any{{"id": "t2", "title": "Other"}}}, nil
			case "d1":
				return map[string]any{"id": "d1", "kind": "dm", "name": "Private", "topics": []map[string]any{{"id": "td1", "title": "DM"}}}, nil
			default:
				return nil, protocol.Errorf(protocol.CodeNotFound, "missing")
			}
		case protocol.MethodChannelsMessagesPage:
			var p struct {
				TopicID string `json:"topic_id"`
			}
			_ = json.Unmarshal(params, &p)
			if p.TopicID == "t3" {
				return map[string]any{"messages": nil, "older": false, "newer": false}, nil
			}
			return map[string]any{
				"messages": []map[string]any{
					{
						"id": 119, "sender_type": "member", "sender_name": "Dev", "sender_handle": "dev",
						"text": "first", "status": "streaming", "context": "secret-context",
						"tools": []string{"secret-tool"}, "images": []string{"secret-image"},
						"sender_remote": "secret-remote", "error": "secret-error",
					},
					{"id": 120, "sender_type": "user", "sender_name": "你", "sender_handle": "u1", "text": "second", "status": "done"},
					{"id": 121, "sender_type": "member", "sender_name": "Dev", "sender_handle": "dev", "text": "third", "status": "error"},
					{"id": 122, "sender_type": "system", "sender_name": "System", "sender_handle": "sys", "text": "fourth", "status": "cancelled"},
					{"id": 123, "sender_type": "external", "sender_handle": "ext", "text": "fifth", "status": "weird"},
				},
				"older": true,
				"newer": true,
			}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "method %s", method)
		}
	})

	rec := request(server, http.MethodGet, "/v1/messages?group_id=g1&topic_id=t1", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("messages status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &top); err != nil {
		t.Fatal(err)
	}
	if len(top) != 2 || top["messages"] == nil || top["has_more"] == nil {
		t.Fatalf("top-level keys = %v", top)
	}
	var hasMore bool
	if err := json.Unmarshal(top["has_more"], &hasMore); err != nil || !hasMore {
		t.Fatalf("has_more = %v err=%v", hasMore, err)
	}
	var msgs []map[string]any
	if err := json.Unmarshal(top["messages"], &msgs); err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 5 {
		t.Fatalf("messages = %d: %s", len(msgs), rec.Body.String())
	}
	ids := make([]float64, 0, len(msgs))
	for _, m := range msgs {
		ids = append(ids, m["id"].(float64))
		for _, key := range []string{"id", "sender", "kind", "text", "status"} {
			if _, ok := m[key]; !ok {
				t.Fatalf("message missing %q: %v", key, m)
			}
		}
	}
	if !sort.SliceIsSorted(ids, func(i, j int) bool { return ids[i] < ids[j] }) {
		t.Fatalf("message ids not ascending: %v", ids)
	}
	if msgs[0]["sender"] != "Dev" || msgs[0]["kind"] != "member" || msgs[0]["status"] != "running" {
		t.Fatalf("first message = %v", msgs[0])
	}
	if msgs[1]["kind"] != "user" || msgs[1]["status"] != "done" || msgs[1]["sender"] != "你" {
		t.Fatalf("second message = %v", msgs[1])
	}
	if msgs[2]["status"] != "failed" {
		t.Fatalf("third status = %v", msgs[2]["status"])
	}
	if msgs[3]["status"] != "canceled" || msgs[3]["kind"] != "system" {
		t.Fatalf("fourth message = %v", msgs[3])
	}
	if msgs[4]["sender"] != "ext" || msgs[4]["kind"] != "system" || msgs[4]["status"] != "done" {
		t.Fatalf("fifth message = %v", msgs[4])
	}
	for _, leaked := range []string{"secret-context", "secret-tool", "secret-image", "secret-error", "/secret", "context", "images", "error", "work_dir"} {
		if strings.Contains(rec.Body.String(), leaked) {
			t.Fatalf("messages leaked %q: %s", leaked, rec.Body.String())
		}
	}
	// Verify page params: no before -> MaxInt64 anchor, forward=false, limit=50.
	var pageCall recordedIPCCall
	for _, c := range fake.Calls() {
		if c.Method == protocol.MethodChannelsMessagesPage {
			pageCall = c
		}
	}
	var mobile bool
	decodeParam(t, pageCall, "mobile", &mobile)
	if !mobile || len(paramKeys(pageCall)) != 5 {
		t.Fatalf("page params keys = %#v", paramKeys(pageCall))
	}
	var gotTopic string
	var gotAnchor int64
	var gotLimit int
	var gotForward bool
	decodeParam(t, pageCall, "topic_id", &gotTopic)
	decodeParam(t, pageCall, "anchor", &gotAnchor)
	decodeParam(t, pageCall, "limit", &gotLimit)
	decodeParam(t, pageCall, "forward", &gotForward)
	if gotTopic != "t1" || gotAnchor != math.MaxInt64 || gotLimit != PageLimit || gotForward {
		t.Fatalf("default page params: %q %d %d %v", gotTopic, gotAnchor, gotLimit, gotForward)
	}

	for before, wantAnchor := range map[string]int64{"123": 122, "1": 0, "2": 1} {
		rec := request(server, http.MethodGet, "/v1/messages?group_id=g1&topic_id=t1&before="+before, "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("before=%s status = %d; body=%s", before, rec.Code, rec.Body.String())
		}
		var latest recordedIPCCall
		for _, c := range fake.Calls() {
			if c.Method == protocol.MethodChannelsMessagesPage {
				latest = c
			}
		}
		decodeParam(t, latest, "anchor", &gotAnchor)
		if gotAnchor != wantAnchor {
			t.Fatalf("before=%s anchor = %d, want %d", before, gotAnchor, wantAnchor)
		}
	}

	// Empty page encodes as an empty array, not null.
	rec = request(server, http.MethodGet, "/v1/messages?group_id=g1&topic_id=t3", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty page status = %d; body=%s", rec.Code, rec.Body.String())
	}
	empty := map[string]json.RawMessage{}
	if err := json.Unmarshal(rec.Body.Bytes(), &empty); err != nil {
		t.Fatal(err)
	}
	if string(empty["messages"]) != "[]" || string(empty["has_more"]) != "false" {
		t.Fatalf("empty page body = %s", rec.Body.String())
	}

	beforePages := fake.Count(protocol.MethodChannelsMessagesPage)
	for _, tc := range []struct {
		target string
		want   int
	}{
		{"/v1/messages?group_id=g1&topic_id=t1&before=0", http.StatusBadRequest},
		{"/v1/messages?group_id=g1&topic_id=t1&before=-1", http.StatusBadRequest},
		{"/v1/messages?group_id=g1&topic_id=t1&before=abc", http.StatusBadRequest},
		{"/v1/messages?group_id=g1&topic_id=t1&before=%2B5", http.StatusBadRequest},
		{"/v1/messages?group_id=g1&topic_id=t1&before=99999999999999999999", http.StatusBadRequest},
		{"/v1/messages?group_id=g1&topic_id=t1&before=1&before=2", http.StatusBadRequest},
		{"/v1/messages?group_id=g1&topic_id=t1&extra=1", http.StatusBadRequest},
		{"/v1/messages?group_id=g1", http.StatusBadRequest},
		{"/v1/messages?topic_id=t1", http.StatusBadRequest},
		{"/v1/messages?group_id=g1&topic_id=t2", http.StatusNotFound},  // cross-group topic
		{"/v1/messages?group_id=g1&topic_id=td1", http.StatusNotFound}, // DM topic via group
		{"/v1/messages?group_id=missing&topic_id=t1", http.StatusNotFound},
	} {
		rec := request(server, http.MethodGet, tc.target, "", nil)
		assertError(t, rec, tc.want)
	}
	if after := fake.Count(protocol.MethodChannelsMessagesPage); after != beforePages {
		t.Fatalf("rejected message reads reached upstream: %d -> %d", beforePages, after)
	}
}

func TestSendMessageThroughFakeIPC(t *testing.T) {
	respond := func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsGet:
			var p struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(params, &p)
			switch p.ID {
			case "g1":
				return map[string]any{"id": "g1", "kind": "group", "name": "Group", "work_dir": "/secret/work", "topics": []map[string]any{{"id": "t1", "title": "Topic"}}}, nil
			case "d1":
				return map[string]any{"id": "d1", "kind": "dm", "name": "Private", "topics": []map[string]any{{"id": "td1", "title": "DM"}}}, nil
			default:
				return nil, protocol.Errorf(protocol.CodeNotFound, "missing /secret/path")
			}
		case protocol.MethodChannelsSend:
			var p struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(params, &p)
			switch p.Text {
			case "fail-internal":
				return nil, protocol.Errorf(protocol.CodeInternal, "token=secret-token /secret/path")
			case "fail-busy":
				return nil, protocol.Errorf(protocol.CodeBusy, "busy")
			case "fail-notfound":
				return nil, protocol.Errorf(protocol.CodeNotFound, "missing")
			case "slow":
				time.Sleep(250 * time.Millisecond)
				return map[string]any{"id": 1}, nil
			default:
				return map[string]any{"id": 99, "text": "secret-echo"}, nil
			}
		default:
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "method %s", method)
		}
	}
	server, fake := newBridgeWithIPC(t, respond)

	rec := request(server, http.MethodPost, "/v1/messages", `{"group_id":"g1","topic_id":"t1","text":"@dev hello"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("send status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if strings.TrimSpace(rec.Body.String()) != `{"ok":true}` {
		t.Fatalf("send body = %s", rec.Body.String())
	}
	var sendCall recordedIPCCall
	for _, c := range fake.Calls() {
		if c.Method == protocol.MethodChannelsSend {
			sendCall = c
		}
	}
	if fake.Count(protocol.MethodChannelsSend) != 1 {
		t.Fatalf("send calls = %d", fake.Count(protocol.MethodChannelsSend))
	}
	keys := paramKeys(sendCall)
	if len(keys) != 3 || !keys["channel_id"] || !keys["topic_id"] || !keys["text"] {
		t.Fatalf("send params keys = %#v", keys)
	}
	var gotChannel, gotTopic, gotText string
	decodeParam(t, sendCall, "channel_id", &gotChannel)
	decodeParam(t, sendCall, "topic_id", &gotTopic)
	decodeParam(t, sendCall, "text", &gotText)
	if gotChannel != "g1" || gotTopic != "t1" || gotText != "@dev hello" {
		t.Fatalf("send params = %q %q %q", gotChannel, gotTopic, gotText)
	}

	beforeSends := fake.Count(protocol.MethodChannelsSend)
	for _, tc := range []struct {
		body string
		want int
		ct   string
	}{
		{`{"group_id":"g1","topic_id":"t1","text":"@dev hello","members":["dev"]}`, http.StatusBadRequest, ""},
		{`{"group_id":"g1","topic_id":"t1","text":"@dev hello","images":["x"]}`, http.StatusBadRequest, ""},
		{`{"group_id":"g1","topic_id":"t1","text":"@dev hello","immediate":true}`, http.StatusBadRequest, ""},
		{`{"group_id":"g1","topic_id":"t1","text":"@dev hello","channel_id":"g1"}`, http.StatusBadRequest, ""},
		{`{"group_id":"g1","topic_id":"t1","text":"@dev hello","reply_to":-1}`, http.StatusBadRequest, ""},
		{`{"group_id":"g1","topic_id":"t1","text":"@dev hello","images":[{"mime_type":"text/plain","data":"aGk="}]}`, http.StatusBadRequest, ""},
		{`{"group_id":"g1","topic_id":"t1","text":"@dev hello","images":[{"mime_type":"image/png","data":"not-base64"}]}`, http.StatusBadRequest, ""},
		{`{"group_id":"g1","topic_id":"t1","text":"   "}`, http.StatusBadRequest, ""},
		{`{"group_id":"g1","topic_id":"t1","text":""}`, http.StatusBadRequest, ""},
		{`{"group_id":"g1","topic_id":"t1","text":"` + strings.Repeat("a", DefaultMaxTextBytes+1) + `"}`, http.StatusBadRequest, ""},
		{`{"group_id":"g1","topic_id":"t1","text":"` + strings.Repeat("a", 70<<10) + `"}`, http.StatusBadRequest, ""},
		{`{"group_id":"g1","topic_id":"t1","text":"` + strings.Repeat("a", DefaultMaxSendBodyBytes+10) + `"}`, http.StatusRequestEntityTooLarge, ""},
		{`{"group_id":"g1","topic_id":"t1","text":"hi"}`, http.StatusUnsupportedMediaType, "text/plain"},
		{`{"group_id":"g1","topic_id":"t1"}`, http.StatusBadRequest, ""},
		{`not-json`, http.StatusBadRequest, ""},
		{`{"group_id":"g1","topic_id":"t1","text":"hi"} {}`, http.StatusBadRequest, ""},
		{"{\"group_id\":\"g1\",\"topic_id\":\"t1\",\"text\":\"\xff\"}", http.StatusBadRequest, ""},
		{`{"group_id":"g1","topic_id":"t2","text":"hi"}`, http.StatusNotFound, ""},
		{`{"group_id":"missing","topic_id":"t1","text":"hi"}`, http.StatusNotFound, ""},
	} {
		rec := request(server, http.MethodPost, "/v1/messages", tc.body, func(r *http.Request) {
			if tc.ct != "" {
				r.Header.Set("Content-Type", tc.ct)
			}
		})
		assertError(t, rec, tc.want)
	}
	if after := fake.Count(protocol.MethodChannelsSend); after != beforeSends {
		t.Fatalf("rejected sends reached upstream: %d -> %d", beforeSends, after)
	}
	if fake.Count(protocol.MethodChannelsSend) != 1 {
		t.Fatalf("send calls changed: %d", fake.Count(protocol.MethodChannelsSend))
	}

	// Quote replies and bounded images are forwarded to the desktop once.
	tiny := base64.StdEncoding.EncodeToString([]byte("png-bytes"))
	rec = request(server, http.MethodPost, "/v1/messages",
		`{"group_id":"g1","topic_id":"t1","text":"","reply_to":12,"images":[{"mime_type":"image/png","data":"`+tiny+`"}]}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("image send status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var extended recordedIPCCall
	for _, c := range fake.Calls() {
		if c.Method == protocol.MethodChannelsSend {
			extended = c
		}
	}
	var gotReply int64
	decodeParam(t, extended, "reply_to", &gotReply)
	var gotImages []struct {
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
	}
	decodeParam(t, extended, "images", &gotImages)
	if gotReply != 12 || len(gotImages) != 1 || gotImages[0].MimeType != "image/png" || gotImages[0].Data != tiny {
		t.Fatalf("extended send = reply=%d images=%+v", gotReply, gotImages)
	}

	// Write failures are not retried and never leak upstream details.
	beforeSends = fake.Count(protocol.MethodChannelsSend)
	rec = request(server, http.MethodPost, "/v1/messages", `{"group_id":"g1","topic_id":"t1","text":"fail-internal"}`, nil)
	msg := assertError(t, rec, http.StatusBadGateway)
	if strings.Contains(msg, "secret") || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("internal error leaked detail: %s", rec.Body.String())
	}
	if got := fake.Count(protocol.MethodChannelsSend) - beforeSends; got != 1 {
		t.Fatalf("failed write attempted %d times, want 1", got)
	}
	beforeSends = fake.Count(protocol.MethodChannelsSend)
	assertError(t, request(server, http.MethodPost, "/v1/messages", `{"group_id":"g1","topic_id":"t1","text":"fail-busy"}`, nil), http.StatusServiceUnavailable)
	if got := fake.Count(protocol.MethodChannelsSend) - beforeSends; got != 1 {
		t.Fatalf("busy write attempted %d times, want 1", got)
	}
	assertError(t, request(server, http.MethodPost, "/v1/messages", `{"group_id":"g1","topic_id":"t1","text":"fail-notfound"}`, nil), http.StatusNotFound)
	assertError(t, request(server, http.MethodDelete, "/v1/messages", "", nil), http.StatusMethodNotAllowed)
}

func TestUpstreamOfflineReturns503(t *testing.T) {
	fake := newFakeIPC(t, func(string, json.RawMessage) (any, error) {
		return nil, errors.New("unexpected call")
	})
	backend := NewIPCBackend(fake.socket, time.Second)
	server, err := NewServer(Config{Backend: backend, Tailscale: newFakeTailscale(), Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	fake.srv.Close()

	for _, tc := range []struct {
		method string
		target string
		body   string
	}{
		{http.MethodGet, "/v1/groups", ""},
		{http.MethodGet, "/v1/topics?group_id=g1", ""},
		{http.MethodGet, "/v1/messages?group_id=g1&topic_id=t1", ""},
		{http.MethodPost, "/v1/topics", `{"group_id":"g1","title":"T"}`},
		{http.MethodPost, "/v1/messages", `{"group_id":"g1","topic_id":"t1","text":"hi"}`},
	} {
		rec := request(server, tc.method, tc.target, tc.body, nil)
		msg := assertError(t, rec, http.StatusServiceUnavailable)
		if msg != "upstream unavailable" {
			t.Fatalf("%s %s message = %q", tc.method, tc.target, msg)
		}
	}
	if len(fake.Calls()) != 0 {
		t.Fatalf("offline fake recorded calls: %d", len(fake.Calls()))
	}
}

func TestUpstreamTimeoutReturns504Once(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	_, fake := newBridgeWithIPC(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsList:
			<-release
			return []any{}, nil
		case protocol.MethodChannelsGet:
			return map[string]any{"id": "g1", "kind": "group", "name": "Group", "topics": []map[string]any{{"id": "t1", "title": "Topic"}}}, nil
		case protocol.MethodChannelsSend:
			<-release
			return map[string]any{"id": 1}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unexpected %s", method)
		}
	})
	// Rebuild with a short upstream deadline while keeping the fake IPC socket.
	backend := NewIPCBackend(fake.socket, 30*time.Millisecond)
	short, err := NewServer(Config{
		Backend:         backend,
		Tailscale:       newFakeTailscale(),
		Token:           testToken,
		UpstreamTimeout: 30 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	rec := request(short, http.MethodGet, "/v1/groups", "", nil)
	assertError(t, rec, http.StatusGatewayTimeout)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("timeout response took %s", elapsed)
	}
	rec = request(short, http.MethodPost, "/v1/messages", `{"group_id":"g1","topic_id":"t1","text":"slow"}`, nil)
	assertError(t, rec, http.StatusGatewayTimeout)
	if got := fake.Count(protocol.MethodChannelsSend); got != 1 {
		t.Fatalf("timed out write calls = %d, want 1", got)
	}
}

type toolPageCall struct {
	TopicID   string
	MessageID int64
	Before    int
}

type toolsBackend struct {
	*fakeBackend
	toolsErr error
	tools    []toolPageCall
}

func (b *toolsBackend) PageMessageTools(_ context.Context, topicID string, messageID int64, before int) (MessageToolPage, error) {
	b.tools = append(b.tools, toolPageCall{TopicID: topicID, MessageID: messageID, Before: before})
	if b.toolsErr != nil {
		return MessageToolPage{}, b.toolsErr
	}
	total := 300
	end := total
	if before > 0 && before < total {
		end = before
	}
	start := max(0, end-20)
	tools := make([]Tool, 0, end-start)
	for i := start; i < end; i++ {
		tools = append(tools, Tool{Name: fmt.Sprintf("t%d", i), Status: "completed"})
	}
	return MessageToolPage{Tools: tools, Total: total, Start: start, HasMore: start > 0}, nil
}

func TestServerMessageToolsPagingAndScope(t *testing.T) {
	backend := &toolsBackend{fakeBackend: newFakeBackend()}
	server := newTestServer(t, backend)
	base := "/v1/tools?group_id=g1&topic_id=t1&message_id=42"

	rec := request(server, http.MethodGet, base, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var page struct {
		Tools   []Tool `json:"tools"`
		Total   int    `json:"total"`
		Start   int    `json:"start"`
		HasMore bool   `json:"has_more"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 300 || page.Start != 280 || !page.HasMore || len(page.Tools) != 20 || page.Tools[0].Name != "t280" || page.Tools[19].Name != "t299" {
		t.Fatalf("latest page = %+v", page)
	}
	if len(backend.tools) != 1 || backend.tools[0] != (toolPageCall{TopicID: "t1", MessageID: 42, Before: 0}) {
		t.Fatalf("calls = %+v", backend.tools)
	}

	rec = request(server, http.MethodGet, base+"&before=280", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("older status = %d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 300 || page.Start != 260 || !page.HasMore || len(page.Tools) != 20 || page.Tools[0].Name != "t260" {
		t.Fatalf("older page = %+v", page)
	}
	if backend.tools[1].Before != 280 || backend.tools[1].MessageID != 42 {
		t.Fatalf("older call = %+v", backend.tools[1])
	}

	// Unauthorized requests never reach the backend.
	callsBefore := len(backend.tools)
	rec = request(server, http.MethodGet, base, "", func(r *http.Request) { r.Header.Del("Authorization") })
	assertError(t, rec, http.StatusUnauthorized)
	if len(backend.tools) != callsBefore {
		t.Fatal("unauthorized request reached backend")
	}
	assertError(t, request(server, http.MethodPost, base, "{}", nil), http.StatusMethodNotAllowed)

	// Scope checks: the topic must belong to the requested channel.
	assertError(t, request(server, http.MethodGet, "/v1/tools?group_id=g1&topic_id=t2&message_id=42", "", nil), http.StatusNotFound)
	assertError(t, request(server, http.MethodGet, "/v1/tools?group_id=g2&topic_id=t1&message_id=42", "", nil), http.StatusNotFound)
	assertError(t, request(server, http.MethodGet, "/v1/tools?group_id=g1&topic_id=t1&message_id=42&extra=1", "", nil), http.StatusBadRequest)
	for _, query := range []string{
		"/v1/tools?topic_id=t1&message_id=42",
		"/v1/tools?group_id=g1&message_id=42",
		"/v1/tools?group_id=g1&topic_id=t1",
		"/v1/tools?group_id=g1&topic_id=t1&message_id=0",
		"/v1/tools?group_id=g1&topic_id=t1&message_id=abc",
		"/v1/tools?group_id=g1&topic_id=t1&message_id=42&before=0",
		"/v1/tools?group_id=g1&topic_id=t1&message_id=42&before=-1",
		"/v1/tools?group_id=g1&topic_id=t1&message_id=42&before=4294967296",
	} {
		assertError(t, request(server, http.MethodGet, query, "", nil), http.StatusBadRequest)
	}
	if len(backend.tools) != callsBefore {
		t.Fatalf("rejected requests reached backend: %d -> %d", callsBefore, len(backend.tools))
	}

	backend.toolsErr = ErrNotFound
	assertError(t, request(server, http.MethodGet, base, "", nil), http.StatusNotFound)

	// Backends without the optional paging method report unavailable.
	assertError(t, request(newTestServer(t, newFakeBackend()), http.MethodGet, base, "", nil), http.StatusServiceUnavailable)
}

func TestBridgeMessagesExposeToolCountAndToolsRoute(t *testing.T) {
	server, fake := newBridgeWithIPC(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsGet:
			return map[string]any{"id": "g1", "kind": "group", "name": "Group", "topics": []map[string]any{{"id": "t1", "title": "Topic"}}}, nil
		case protocol.MethodChannelsMessagesPage:
			rows := make([]map[string]any, 0, 20)
			for i := 280; i < 300; i++ {
				rows = append(rows, map[string]any{"name": fmt.Sprintf("t%d", i), "status": "completed", "call_id": "drop-me"})
			}
			return map[string]any{
				"messages": []map[string]any{{"id": 7, "sender_type": "member", "sender_name": "Dev", "text": "working", "status": "running", "tools": rows, "tool_count": 300}},
				"older":    false,
			}, nil
		case protocol.MethodChannelsMessageTools:
			rows := []map[string]any{{"name": "t260", "status": "completed"}, {"name": "t261", "status": "completed"}}
			return map[string]any{"tools": rows, "total": 300, "start": 260, "older": true}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unexpected %s", method)
		}
	})

	rec := request(server, http.MethodGet, "/v1/messages?group_id=g1&topic_id=t1", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("messages status = %d body=%s", rec.Code, rec.Body.String())
	}
	var messages struct {
		Messages []struct {
			ID        int64  `json:"id"`
			ToolCount int    `json:"tool_count"`
			Tools     []Tool `json:"tools"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &messages); err != nil {
		t.Fatal(err)
	}
	if len(messages.Messages) != 1 || messages.Messages[0].ToolCount != 300 || len(messages.Messages[0].Tools) != 20 {
		t.Fatalf("messages = %+v", messages.Messages)
	}
	if messages.Messages[0].Tools[0].Name != "t280" || messages.Messages[0].Tools[19].Name != "t299" {
		t.Fatalf("tools window = %+v", messages.Messages[0].Tools)
	}
	if strings.Contains(rec.Body.String(), "call_id") || strings.Contains(rec.Body.String(), "drop-me") {
		t.Fatalf("call_id leaked: %s", rec.Body.String())
	}

	rec = request(server, http.MethodGet, "/v1/tools?group_id=g1&topic_id=t1&message_id=7&before=280", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("tools status = %d body=%s", rec.Code, rec.Body.String())
	}
	var page struct {
		Tools   []Tool `json:"tools"`
		Total   int    `json:"total"`
		Start   int    `json:"start"`
		HasMore bool   `json:"has_more"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 300 || page.Start != 260 || !page.HasMore || len(page.Tools) != 2 || page.Tools[0].Name != "t260" {
		t.Fatalf("tools page = %+v", page)
	}
	calls := fake.Calls()
	last := calls[len(calls)-1]
	if last.Method != protocol.MethodChannelsMessageTools {
		t.Fatalf("last method = %s", last.Method)
	}
	var got struct {
		TopicID   string `json:"topic_id"`
		MessageID int64  `json:"message_id"`
		Before    int    `json:"before"`
		Limit     int    `json:"limit"`
	}
	for key, target := range map[string]any{"topic_id": &got.TopicID, "message_id": &got.MessageID, "before": &got.Before, "limit": &got.Limit} {
		decodeParam(t, last, key, target)
	}
	if got.TopicID != "t1" || got.MessageID != 7 || got.Before != 280 || got.Limit != maxMessageTools {
		t.Fatalf("upstream params = %+v", got)
	}
}
