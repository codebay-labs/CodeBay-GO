package chatbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestServerChannelVisibilityAndTopicStatusEndpoints(t *testing.T) {
	backend := newFakeBackend()
	group := backend.channels[testGroupID]
	group.HiddenInAll = true
	group.CreatedAt = 1700000000000
	group.UpdatedAt = 1700000001000
	group.Topics = []TopicInfo{
		{ID: testTopicID, Title: "Open topic", CreatedAt: 1700000002000, UpdatedAt: 1700000003000},
		{ID: "tmain", Title: "Main topic", IsMain: true},
	}
	backend.channels[testGroupID] = group
	backend.list = []ChannelInfo{group}
	server := newTestServer(t, backend)

	groupRec := request(server, http.MethodGet, "/v1/groups", "", nil)
	if groupRec.Code != http.StatusOK {
		t.Fatalf("groups status = %d body=%s", groupRec.Code, groupRec.Body.String())
	}
	var groups struct {
		Groups []map[string]any `json:"groups"`
	}
	if err := json.Unmarshal(groupRec.Body.Bytes(), &groups); err != nil || len(groups.Groups) != 1 {
		t.Fatalf("groups = %s err=%v", groupRec.Body.String(), err)
	}
	g := groups.Groups[0]
	if g["hidden_in_all"] != true || g["created_at"] != float64(1700000000000) || g["updated_at"] != float64(1700000001000) {
		t.Fatalf("group visibility fields = %#v", g)
	}
	topicsRec := request(server, http.MethodGet, "/v1/topics?group_id="+testGroupID, "", nil)
	if topicsRec.Code != http.StatusOK {
		t.Fatalf("topics status = %d body=%s", topicsRec.Code, topicsRec.Body.String())
	}
	var topicResp struct {
		Topics []map[string]any `json:"topics"`
	}
	if err := json.Unmarshal(topicsRec.Body.Bytes(), &topicResp); err != nil || len(topicResp.Topics) != 2 {
		t.Fatalf("topics = %s err=%v", topicsRec.Body.String(), err)
	}
	tp := topicResp.Topics[0]
	if tp["created_at"] != float64(1700000002000) || tp["updated_at"] != float64(1700000003000) {
		t.Fatalf("topic timestamps = %#v", tp)
	}

	// Hide a group.
	rec := request(server, http.MethodPost, "/v1/channel/hide", `{"group_id":"`+testGroupID+`","hidden":true}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("hide status = %d body=%s", rec.Code, rec.Body.String())
	}
	backend.mu.Lock()
	if len(backend.hides) != 1 || backend.hides[0].GroupID != testGroupID || backend.hides[0].Hidden == nil || !*backend.hides[0].Hidden {
		t.Fatalf("hides = %+v", backend.hides)
	}
	backend.mu.Unlock()
	// Validity and error cases.
	for _, tc := range []struct {
		name   string
		method string
		target string
		body   string
		status int
	}{
		{"hide get", http.MethodGet, "/v1/channel/hide", "", http.StatusMethodNotAllowed},
		{"hide query", http.MethodPost, "/v1/channel/hide?x=1", `{"group_id":"g1","hidden":true}`, http.StatusBadRequest},
		{"hide bad json", http.MethodPost, "/v1/channel/hide", `{`, http.StatusBadRequest},
		{"hide extra field", http.MethodPost, "/v1/channel/hide", `{"group_id":"g1","hidden":true,"extra":1}`, http.StatusBadRequest},
		{"hide missing group", http.MethodPost, "/v1/channel/hide", `{"hidden":true}`, http.StatusBadRequest},
		{"hide padded group", http.MethodPost, "/v1/channel/hide", `{"group_id":" g1","hidden":true}`, http.StatusBadRequest},
		{"hide missing hidden", http.MethodPost, "/v1/channel/hide", `{"group_id":"g1"}`, http.StatusBadRequest},
		{"hide wrong hidden type", http.MethodPost, "/v1/channel/hide", `{"group_id":"g1","hidden":"yes"}`, http.StatusBadRequest},
		{"hide unknown group", http.MethodPost, "/v1/channel/hide", `{"group_id":"missing","hidden":true}`, http.StatusNotFound},
		{"status get", http.MethodGet, "/v1/topics/status", "", http.StatusMethodNotAllowed},
		{"status query", http.MethodPost, "/v1/topics/status?x=1", `{"group_id":"g1","topic_id":"t1","status":"open"}`, http.StatusBadRequest},
		{"status missing group", http.MethodPost, "/v1/topics/status", `{"topic_id":"t1","status":"resolved"}`, http.StatusBadRequest},
		{"status missing topic", http.MethodPost, "/v1/topics/status", `{"group_id":"g1","status":"resolved"}`, http.StatusBadRequest},
		{"status invalid", http.MethodPost, "/v1/topics/status", `{"group_id":"g1","topic_id":"t1","status":"closed"}`, http.StatusBadRequest},
		{"status unknown group", http.MethodPost, "/v1/topics/status", `{"group_id":"missing","topic_id":"t1","status":"open"}`, http.StatusNotFound},
		{"status unknown topic", http.MethodPost, "/v1/topics/status", `{"group_id":"g1","topic_id":"tmissing","status":"open"}`, http.StatusNotFound},
		{"status main topic", http.MethodPost, "/v1/topics/status", `{"group_id":"g1","topic_id":"tmain","status":"resolved"}`, http.StatusBadRequest},
	} {
		rec := request(server, tc.method, tc.target, tc.body, nil)
		assertError(t, rec, tc.status)
	}

	// Resolve then reopen a standalone topic.
	for _, status := range []string{"resolved", "open"} {
		rec := request(server, http.MethodPost, "/v1/topics/status", `{"group_id":"`+testGroupID+`","topic_id":"`+testTopicID+`","status":"`+status+`"}`, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %s code = %d body=%s", status, rec.Code, rec.Body.String())
		}
	}
	backend.mu.Lock()
	if len(backend.statuses) != 2 || backend.statuses[0].TopicID != testTopicID || backend.statuses[0].Status != "resolved" || backend.statuses[1].Status != "open" {
		t.Fatalf("statuses = %+v", backend.statuses)
	}
	backend.mu.Unlock()

	// Backend errors map onto HTTP status codes.
	backend.mu.Lock()
	backend.hideErr = ErrUnavailable
	backend.statusErr = ErrTimeout
	backend.mu.Unlock()
	assertError(t, request(server, http.MethodPost, "/v1/channel/hide", `{"group_id":"g1","hidden":false}`, nil), http.StatusServiceUnavailable)
	assertError(t, request(server, http.MethodPost, "/v1/topics/status", `{"group_id":"g1","topic_id":"t1","status":"resolved"}`, nil), http.StatusGatewayTimeout)
}

func TestIPCBackendVisibilityCallsAndTimestampParsing(t *testing.T) {
	fake := newFakeIPC(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsList:
			return []map[string]any{{
				"id":            "g1",
				"kind":          "group",
				"name":          "Team",
				"hidden_in_all": true,
				"created_at":    "2024-01-02T03:04:05Z",
				"updated_at":    1704164645000,
				"topics": []map[string]any{{
					"id":         "t1",
					"title":      "Topic",
					"created_at": "",
					"updated_at": nil,
				}},
				"members": []map[string]any{},
			}}, nil
		case protocol.MethodChannelsSetHiddenInAll, protocol.MethodChannelsTopicSetStatus:
			return map[string]bool{"ok": true}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unknown method %s", method)
		}
	})
	backend := NewIPCBackend(fake.socket, 2*time.Second)
	ctx := context.Background()

	list, err := backend.ListChannels(ctx)
	if err != nil {
		t.Fatalf("ListChannels: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("channels = %d", len(list))
	}
	ch := list[0]
	wantCreated := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC).UnixMilli()
	if !ch.HiddenInAll || ch.CreatedAt != wantCreated || ch.UpdatedAt != 1704164645000 {
		t.Fatalf("channel fields = %+v", ch)
	}
	if ch.Topics[0].CreatedAt != 0 || ch.Topics[0].UpdatedAt != 0 {
		t.Fatalf("empty topic timestamps = %+v", ch.Topics[0])
	}

	if err := backend.SetChannelHiddenInAll(ctx, "g1", true); err != nil {
		t.Fatalf("SetChannelHiddenInAll: %v", err)
	}
	if err := backend.SetTopicStatus(ctx, "t1", "resolved"); err != nil {
		t.Fatalf("SetTopicStatus: %v", err)
	}
	calls := fake.Calls()
	if len(calls) != 3 || calls[1].Method != protocol.MethodChannelsSetHiddenInAll || calls[2].Method != protocol.MethodChannelsTopicSetStatus {
		t.Fatalf("calls = %+v", calls)
	}
	var id string
	var hidden bool
	decodeParam(t, calls[1], "id", &id)
	decodeParam(t, calls[1], "hidden", &hidden)
	if id != "g1" || !hidden || len(paramKeys(calls[1])) != 2 {
		t.Fatalf("hide params = %+v id=%q hidden=%v", calls[1].Params, id, hidden)
	}
	var topicID, status string
	decodeParam(t, calls[2], "topic_id", &topicID)
	decodeParam(t, calls[2], "status", &status)
	if topicID != "t1" || status != "resolved" || len(paramKeys(calls[2])) != 2 {
		t.Fatalf("status params = %+v topic=%q status=%q", calls[2].Params, topicID, status)
	}
}
