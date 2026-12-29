package chatbridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

type runtimeFake struct {
	*fakeBackend
	view      RuntimeView
	viewErr   error
	actionErr error
	views     []string
	approves  []RuntimeApproveRequest
	elicits   []RuntimeElicitRequest
	cancels   []RuntimeCancelRequest
	pauses    []RuntimePauseRequest
	resets    []RuntimeResetRequest
	queues    []RuntimeQueueRequest
	resends   []RuntimeResendRequest
	edits     []RuntimeEditRequest
	deletes   []RuntimeDeleteRequest
	editID    int64
}

func newRuntimeFake() *runtimeFake {
	fb := newFakeBackend()
	fb.channels[testGroupID] = ChannelInfo{
		ID:      testGroupID,
		Kind:    "group",
		Name:    "Team",
		Members: []MemberInfo{{ID: "m1", Handle: "dev", Name: "Dev"}, {ID: "m2", Handle: "qa", Name: "QA"}},
		Topics:  []TopicInfo{{ID: testTopicID, Title: "Topic"}},
	}
	r := &runtimeFake{fakeBackend: fb, editID: 77}
	r.view = RuntimeView{
		RunningCount: 1,
		Topics: map[string]RuntimeTopic{
			testTopicID: {
				Paused: false,
				Members: map[string]RuntimeMember{
					"m1": {State: "running", ActiveMsgID: 9, Queued: 1, ActiveTool: "bash", Queue: []RuntimeQueueItem{{ID: "q1", Text: "next"}}},
				},
			},
		},
		Remote:  []RuntimeRemoteHost{{Host: "dev-box", Connected: false, Reconnecting: true, Error: "offline"}},
		Pending: []RuntimePending{{GroupID: testGroupID, TopicID: testTopicID, MemberID: "m1", Kind: "permission", RequestID: 3, Title: "Run shell", Options: []RuntimePendingOption{{ID: "allow_once", Name: "允许一次"}}}},
	}
	return r
}

func (f *runtimeFake) runtimeView(_ context.Context, groupID, topicID string) (RuntimeView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.views = append(f.views, groupID+"/"+topicID)
	if f.viewErr != nil {
		return RuntimeView{}, f.viewErr
	}
	return f.view, nil
}

func (f *runtimeFake) approveRuntime(_ context.Context, req RuntimeApproveRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.approves = append(f.approves, req)
	return f.actionErr
}

func (f *runtimeFake) elicitRuntime(_ context.Context, req RuntimeElicitRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.elicits = append(f.elicits, req)
	return f.actionErr
}

func (f *runtimeFake) cancelRuntime(_ context.Context, req RuntimeCancelRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, req)
	return f.actionErr
}

func (f *runtimeFake) pauseRuntime(_ context.Context, req RuntimePauseRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pauses = append(f.pauses, req)
	return f.actionErr
}

func (f *runtimeFake) resetRuntimeMember(_ context.Context, req RuntimeResetRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resets = append(f.resets, req)
	return f.actionErr
}

func (f *runtimeFake) queueRuntime(_ context.Context, req RuntimeQueueRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queues = append(f.queues, req)
	return f.actionErr
}

func (f *runtimeFake) resendRuntimeMessage(_ context.Context, req RuntimeResendRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resends = append(f.resends, req)
	return f.actionErr
}

func (f *runtimeFake) editRuntimeMessage(_ context.Context, req RuntimeEditRequest) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.edits = append(f.edits, req)
	if f.actionErr != nil {
		return 0, f.actionErr
	}
	return f.editID, nil
}

func (f *runtimeFake) deleteRuntimeMessage(_ context.Context, req RuntimeDeleteRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, req)
	return f.actionErr
}

func TestRuntimeSnapshotRoute(t *testing.T) {
	backend := newRuntimeFake()
	server := newTestServer(t, backend)
	rec := request(server, http.MethodGet, "/v1/runtime?group_id="+testGroupID+"&topic_id="+testTopicID, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var view RuntimeView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatalf("body: %v", err)
	}
	if view.RunningCount != 1 || view.Topics[testTopicID].Members["m1"].State != "running" {
		t.Fatalf("view = %+v", view)
	}
	if len(view.Remote) != 1 || view.Remote[0].Host != "dev-box" || !view.Remote[0].Reconnecting {
		t.Fatalf("remote = %+v", view.Remote)
	}
	if len(view.Pending) != 1 || view.Pending[0].Kind != "permission" || view.Pending[0].RequestID != 3 {
		t.Fatalf("pending = %+v", view.Pending)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cache-control = %q", rec.Header().Get("Cache-Control"))
	}

	assertError(t, request(server, http.MethodPost, "/v1/runtime", "{}", nil), http.StatusMethodNotAllowed)
	rec = request(server, http.MethodGet, "/v1/runtime", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if backend.views[len(backend.views)-1] != "/" {
		t.Fatalf("overview view key = %q, want /", backend.views[len(backend.views)-1])
	}
	assertError(t, request(server, http.MethodGet, "/v1/runtime?group_id=", "", nil), http.StatusBadRequest)
	assertError(t, request(server, http.MethodGet, "/v1/runtime?topic_id="+testTopicID, "", nil), http.StatusBadRequest)
	assertError(t, request(server, http.MethodGet, "/v1/runtime?group_id="+testGroupID+"&topic_id=missing", "", nil), http.StatusNotFound)
	assertError(t, request(server, http.MethodGet, "/v1/runtime?group_id=missing", "", nil), http.StatusNotFound)
	assertError(t, request(server, http.MethodGet, "/v1/runtime?group_id="+testGroupID+"&extra=1", "", nil), http.StatusBadRequest)

	backend.viewErr = ErrInvalid
	assertError(t, request(server, http.MethodGet, "/v1/runtime?group_id="+testGroupID, "", nil), http.StatusBadRequest)

	plain := newFakeBackend()
	plainServer := newTestServer(t, plain)
	assertError(t, request(plainServer, http.MethodGet, "/v1/runtime?group_id="+testGroupID, "", nil), http.StatusServiceUnavailable)
}

func TestRuntimeControlRoutes(t *testing.T) {
	backend := newRuntimeFake()
	server := newTestServer(t, backend)

	post := func(path, body string) *http.Request {
		return nil
	}
	_ = post

	rec := request(server, http.MethodPost, "/v1/runtime/approve", `{"group_id":"g1","topic_id":"t1","member_id":"m1","request_id":3,"option_id":"allow_always"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(backend.approves) != 1 || backend.approves[0].OptionID != "allow_always" || backend.approves[0].RequestID != 3 {
		t.Fatalf("approves = %+v", backend.approves)
	}
	assertError(t, request(server, http.MethodPost, "/v1/runtime/approve", `{"group_id":"g1","topic_id":"t1","member_id":"m1","request_id":0,"option_id":"allow_once"}`, nil), http.StatusBadRequest)
	assertError(t, request(server, http.MethodPost, "/v1/runtime/approve", `{"group_id":"g1","topic_id":"t1","member_id":"m9","request_id":1,"option_id":"allow_once"}`, nil), http.StatusForbidden)
	assertError(t, request(server, http.MethodGet, "/v1/runtime/approve", "", nil), http.StatusMethodNotAllowed)

	rec = request(server, http.MethodPost, "/v1/runtime/elicit", `{"group_id":"g1","topic_id":"t1","member_id":"m1","request_id":4,"action":"accept","content":{"answer":"yes"}}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("elicit status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(backend.elicits) != 1 || backend.elicits[0].Action != "accept" || backend.elicits[0].Content["answer"] != "yes" {
		t.Fatalf("elicits = %+v", backend.elicits)
	}
	assertError(t, request(server, http.MethodPost, "/v1/runtime/elicit", `{"group_id":"g1","topic_id":"t1","member_id":"m1","request_id":4,"action":"later"}`, nil), http.StatusBadRequest)

	rec = request(server, http.MethodPost, "/v1/runtime/cancel", `{"group_id":"g1","topic_id":"t1"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel topic status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = request(server, http.MethodPost, "/v1/runtime/cancel", `{"group_id":"g1","topic_id":"t1","member_id":"m2"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel member status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(backend.cancels) != 2 || backend.cancels[0].MemberID != "" || backend.cancels[1].MemberID != "m2" {
		t.Fatalf("cancels = %+v", backend.cancels)
	}

	rec = request(server, http.MethodPost, "/v1/runtime/pause", `{"group_id":"g1","topic_id":"t1","paused":true}`, nil)
	if rec.Code != http.StatusOK || len(backend.pauses) != 1 || !backend.pauses[0].Paused {
		t.Fatalf("pause status=%d pauses=%+v", rec.Code, backend.pauses)
	}
	rec = request(server, http.MethodPost, "/v1/runtime/reset", `{"group_id":"g1","topic_id":"t1","member_id":"m1"}`, nil)
	if rec.Code != http.StatusOK || len(backend.resets) != 1 {
		t.Fatalf("reset status=%d resets=%+v", rec.Code, backend.resets)
	}
	for _, tc := range []struct {
		body string
		op   string
		id   string
	}{
		{`{"group_id":"g1","topic_id":"t1","member_id":"m1","op":"promote","item_id":"q1"}`, "promote", "q1"},
		{`{"group_id":"g1","topic_id":"t1","member_id":"m1","op":"remove","item_id":"q1"}`, "remove", "q1"},
		{`{"group_id":"g1","topic_id":"t1","member_id":"m1","op":"clear"}`, "clear", ""},
	} {
		rec = request(server, http.MethodPost, "/v1/runtime/queue", tc.body, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("queue %s status=%d body=%s", tc.op, rec.Code, rec.Body.String())
		}
		last := backend.queues[len(backend.queues)-1]
		if last.Op != tc.op || last.ItemID != tc.id {
			t.Fatalf("queue %s = %+v", tc.op, last)
		}
	}
	assertError(t, request(server, http.MethodPost, "/v1/runtime/queue", `{"group_id":"g1","topic_id":"t1","member_id":"m1","op":"drop"}`, nil), http.StatusBadRequest)
	assertError(t, request(server, http.MethodPost, "/v1/runtime/queue", `{"group_id":"g1","topic_id":"t1","member_id":"m1","op":"promote"}`, nil), http.StatusBadRequest)
	assertError(t, request(server, http.MethodPost, "/v1/runtime/queue", `{"group_id":"g1","topic_id":"t1","member_id":"m1","op":"clear","item_id":"q1"}`, nil), http.StatusBadRequest)

	rec = request(server, http.MethodPost, "/v1/messages/resend", `{"group_id":"g1","topic_id":"t1","message_id":5}`, nil)
	if rec.Code != http.StatusOK || len(backend.resends) != 1 || backend.resends[0].MessageID != 5 {
		t.Fatalf("resend status=%d body=%s resends=%+v", rec.Code, rec.Body.String(), backend.resends)
	}
	assertError(t, request(server, http.MethodPost, "/v1/messages/resend", `{"group_id":"g1","topic_id":"t1","message_id":0}`, nil), http.StatusBadRequest)

	rec = request(server, http.MethodPost, "/v1/messages/edit", `{"group_id":"g1","topic_id":"t1","message_id":6,"original":"old","text":"new"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("edit status=%d body=%s", rec.Code, rec.Body.String())
	}
	var editResp runtimeEditResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &editResp); err != nil || !editResp.OK || editResp.MessageID != 77 {
		t.Fatalf("edit response = %+v err=%v", editResp, err)
	}
	if len(backend.edits) != 1 || backend.edits[0].Original != "old" || backend.edits[0].Text != "new" || backend.edits[0].GroupID != "g1" {
		t.Fatalf("edits = %+v", backend.edits)
	}
	imgData := base64.StdEncoding.EncodeToString([]byte("png"))
	rec = request(server, http.MethodPost, "/v1/messages/edit", `{"group_id":"g1","topic_id":"t1","message_id":6,"original":"","text":"x","images":[{"mime_type":"image/png","data":"`+imgData+`"}]}`, nil)
	if rec.Code != http.StatusOK || len(backend.edits) != 2 || len(backend.edits[1].Images) != 1 {
		t.Fatalf("edit with images status=%d edits=%+v", rec.Code, backend.edits)
	}
	assertError(t, request(server, http.MethodPost, "/v1/messages/edit", `{"group_id":"g1","topic_id":"t1","message_id":6,"original":"old","text":"new","images":[{"mime_type":"text/plain","data":"`+imgData+`"}]}`, nil), http.StatusBadRequest)
	assertError(t, request(server, http.MethodPost, "/v1/messages/edit", `{"group_id":"g1","topic_id":"t1","message_id":0,"original":"old","text":"new"}`, nil), http.StatusBadRequest)
	backend.actionErr = ErrInvalid
	assertError(t, request(server, http.MethodPost, "/v1/messages/edit", `{"group_id":"g1","topic_id":"t1","message_id":6,"original":"old","text":"new"}`, nil), http.StatusBadRequest)
	backend.actionErr = nil

	rec = request(server, http.MethodPost, "/v1/messages/delete", `{"group_id":"g1","topic_id":"t1","message_id":8}`, nil)
	if rec.Code != http.StatusOK || len(backend.deletes) != 1 || backend.deletes[0].MessageID != 8 {
		t.Fatalf("delete status=%d body=%s deletes=%+v", rec.Code, rec.Body.String(), backend.deletes)
	}

	assertError(t, request(server, http.MethodPost, "/v1/messages/resend", `{"group_id":"g1","topic_id":"t1","message_id":5}`, func(r *http.Request) {
		r.Header.Del("Authorization")
	}), http.StatusUnauthorized)
}

func TestRuntimeIPCMappingAndFiltering(t *testing.T) {
	calls := []recordedIPCCall{}
	server, fake := newBridgeWithIPC(t, func(method string, params json.RawMessage) (any, error) {
		var p map[string]any
		_ = json.Unmarshal(params, &p)
		switch method {
		case "channels.get":
			return map[string]any{
				"id": "g1", "kind": "group", "name": "Team",
				"members": []map[string]any{{"id": "m1", "handle": "dev", "remote": "dev-box"}, {"id": "m2", "handle": "qa"}},
				"topics":  []map[string]any{{"id": "t1", "title": "One"}, {"id": "t2", "title": "Two"}},
			}, nil
		case "channels.list":
			return []map[string]any{
				{
					"id": "g1", "kind": "group", "name": "Team",
					"members": []map[string]any{{"id": "m1", "handle": "dev", "remote": "dev-box"}, {"id": "m2", "handle": "qa"}},
					"topics":  []map[string]any{{"id": "t1", "title": "One"}, {"id": "t2", "title": "Two"}},
				},
				{
					"id": "g2", "kind": "dm", "name": "Review",
					"members": []map[string]any{{"id": "m3", "handle": "reviewer"}},
					"topics":  []map[string]any{{"id": "t3", "title": "DM"}},
				},
			}, nil
		case "channels.runtime.snapshot":
			return map[string]any{
				"running_count": 2,
				"topics": map[string]any{
					"t1": map[string]any{"paused": true, "members": map[string]any{
						"m1": map[string]any{
							"State": "running", "ActiveMsgID": 11, "Queued": 1, "LastError": strings.Repeat("e", 2000),
							"Queue":      []map[string]any{{"ID": "q1", "Text": strings.Repeat("x", 2000), "Images": 1}},
							"ActiveTool": "bash", "WorktreeBranch": "feat/x", "EffectiveWorkDir": "/secret/path",
							"StartedAt": time.Unix(1700000000, 0).UTC(),
						},
						"intruder": map[string]any{"State": "running"},
					}},
					"t2": map[string]any{"paused": false, "members": map[string]any{"m2": map[string]any{"State": "idle"}}},
					"t3": map[string]any{"paused": false, "members": map[string]any{"m3": map[string]any{"State": "running"}}},
					"tX": map[string]any{"paused": false, "members": map[string]any{"mX": map[string]any{"State": "running"}}},
				},
			}, nil
		case "channels.remote.status":
			return map[string]any{
				"dev-box":   map[string]any{"host": "dev-box", "connected": false, "reconnecting": true, "error": "down"},
				"other-box": map[string]any{"host": "other-box", "connected": false, "error": "unrelated"},
			}, nil
		case "channels.pendingInputs":
			return map[string]any{"inputs": []map[string]any{
				{"channel_id": "g1", "topic_id": "t1", "member_id": "m1", "kind": "permission", "request_id": 3, "title": "Run", "detail": strings.Repeat("d", 5000), "options": []map[string]any{{"id": "allow_once", "name": "允许一次", "kind": "allow_once"}}},
				{"channel_id": "g1", "topic_id": "t2", "member_id": "m2", "kind": "elicit", "request_id": 4, "title": "Q", "fields": []map[string]any{{"name": "a", "title": "A", "type": "string"}}},
				{"channel_id": "g2", "topic_id": "t3", "member_id": "m3", "kind": "permission", "request_id": 6, "title": "Approve DM"},
				{"channel_id": "g1", "topic_id": "t1", "member_id": "intruder", "kind": "permission", "request_id": 5, "title": "Nope"},
				{"channel_id": "gX", "topic_id": "tX", "member_id": "mX", "kind": "permission", "request_id": 7, "title": "Unauthorized"},
			}}, nil
		}
		return map[string]any{"ok": true, "message_id": 42}, nil
	})
	rec := request(server, http.MethodGet, "/v1/runtime?group_id=g1&topic_id=t1", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "/secret/path") || strings.Contains(rec.Body.String(), "intruder") || strings.Contains(rec.Body.String(), `"t2"`) || strings.Contains(rec.Body.String(), "other-box") {
		t.Fatalf("runtime leaked data: %s", rec.Body.String())
	}
	var view RuntimeView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatalf("body: %v", err)
	}
	if view.Topics["t1"].GroupID != "g1" {
		t.Fatalf("topic group_id = %q, want g1", view.Topics["t1"].GroupID)
	}
	m1 := view.Topics["t1"].Members["m1"]
	if m1.State != "running" || m1.ActiveMsgID != 11 || m1.StartedAt != 1700000000000 || len(m1.LastError) > maxRuntimeErrorBytes+4 {
		t.Fatalf("member = %+v", m1)
	}
	if len(m1.Queue) != 1 || len(m1.Queue[0].Text) > maxRuntimeQueueBytes+4 {
		t.Fatalf("queue = %+v", m1.Queue)
	}
	if len(view.Remote) != 1 || view.Remote[0].Host != "dev-box" || view.Remote[0].Connected || !view.Remote[0].Reconnecting {
		t.Fatalf("remote = %+v", view.Remote)
	}
	if len(view.Pending) != 1 || view.Pending[0].RequestID != 3 || len(view.Pending[0].Detail) > maxRuntimeDetailBytes+4 {
		t.Fatalf("pending = %+v", view.Pending)
	}
	// Overview mode spans authorized channels and drops unrelated hosts/topics.
	ovRec := request(server, http.MethodGet, "/v1/runtime", "", nil)
	if ovRec.Code != http.StatusOK {
		t.Fatalf("overview status=%d body=%s", ovRec.Code, ovRec.Body.String())
	}
	if strings.Contains(ovRec.Body.String(), "other-box") || strings.Contains(ovRec.Body.String(), "intruder") || strings.Contains(ovRec.Body.String(), `"tX"`) || strings.Contains(ovRec.Body.String(), `"gX"`) {
		t.Fatalf("overview leaked data: %s", ovRec.Body.String())
	}
	var overview RuntimeView
	if err := json.Unmarshal(ovRec.Body.Bytes(), &overview); err != nil {
		t.Fatalf("overview body: %v", err)
	}
	if overview.Topics["t1"].GroupID != "g1" || overview.Topics["t3"].GroupID != "g2" {
		t.Fatalf("overview topics = %+v", overview.Topics)
	}
	if len(overview.Remote) != 1 || overview.Remote[0].Host != "dev-box" {
		t.Fatalf("overview remote = %+v", overview.Remote)
	}
	if len(overview.Pending) != 3 || overview.Pending[0].GroupID != "g1" || overview.Pending[2].GroupID != "g2" {
		t.Fatalf("overview pending = %+v", overview.Pending)
	}
	calls = fake.Calls()
	if len(calls) < 4 {
		t.Fatalf("calls = %+v", calls)
	}

	// Action mapping: each mobile action reaches exactly one daemon RPC.
	actions := []struct {
		path string
		body string
		rpc  string
		want map[string]any
	}{
		{"/v1/runtime/approve", `{"group_id":"g1","topic_id":"t1","member_id":"m1","request_id":3,"option_id":"allow_once"}`, "agent.approve",
			map[string]any{"id": "chan:g1:t1:m1", "request_id": float64(3), "option_id": "allow_once"}},
		{"/v1/runtime/elicit", `{"group_id":"g1","topic_id":"t1","member_id":"m1","request_id":4,"action":"accept","content":{"answer":"ok"}}`, "agent.elicit",
			map[string]any{"id": "chan:g1:t1:m1", "request_id": float64(4), "action": "accept"}},
		{"/v1/runtime/cancel", `{"group_id":"g1","topic_id":"t1"}`, "channels.cancelTopic",
			map[string]any{"channel_id": "g1", "topic_id": "t1"}},
		{"/v1/runtime/cancel", `{"group_id":"g1","topic_id":"t1","member_id":"m2"}`, "channels.cancelMember",
			map[string]any{"channel_id": "g1", "topic_id": "t1", "member_id": "m2"}},
		{"/v1/runtime/pause", `{"group_id":"g1","topic_id":"t1","paused":true}`, "channels.pause",
			map[string]any{"channel_id": "g1", "topic_id": "t1", "paused": true}},
		{"/v1/runtime/reset", `{"group_id":"g1","topic_id":"t1","member_id":"m1"}`, "channels.resetMember",
			map[string]any{"channel_id": "g1", "topic_id": "t1", "member_id": "m1"}},
		{"/v1/runtime/queue", `{"group_id":"g1","topic_id":"t1","member_id":"m1","op":"promote","item_id":"q1"}`, "channels.queue.promote",
			map[string]any{"channel_id": "g1", "topic_id": "t1", "member_id": "m1", "item_id": "q1"}},
		{"/v1/runtime/queue", `{"group_id":"g1","topic_id":"t1","member_id":"m1","op":"remove","item_id":"q1"}`, "channels.queue.remove",
			map[string]any{"channel_id": "g1", "topic_id": "t1", "member_id": "m1", "item_id": "q1"}},
		{"/v1/runtime/queue", `{"group_id":"g1","topic_id":"t1","member_id":"m1","op":"clear"}`, "channels.queue.clear",
			map[string]any{"channel_id": "g1", "topic_id": "t1", "member_id": "m1"}},
		{"/v1/messages/resend", `{"group_id":"g1","topic_id":"t1","message_id":5}`, "channels.resend",
			map[string]any{"channel_id": "g1", "topic_id": "t1", "message_id": float64(5)}},
		{"/v1/messages/edit", `{"group_id":"g1","topic_id":"t1","message_id":6,"original":"old","text":"new"}`, "channels.editAndRerun",
			map[string]any{"channel_id": "g1", "topic_id": "t1", "message_id": float64(6), "original": "old", "text": "new"}},
		{"/v1/messages/delete", `{"group_id":"g1","topic_id":"t1","message_id":8}`, "channels.deleteMessage",
			map[string]any{"channel_id": "g1", "topic_id": "t1", "message_id": float64(8)}},
	}
	for _, tc := range actions {
		before := len(fake.Calls())
		var call recordedIPCCall
		rec := request(server, http.MethodPost, tc.path, tc.body, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", tc.path, rec.Code, rec.Body.String())
		}
		after := fake.Calls()
		if len(after) < before+1 {
			t.Fatalf("%s made no daemon call", tc.path)
		}
		actionCalls := 0
		for _, c := range after[before:] {
			if c.Method == tc.rpc {
				actionCalls++
				call = c
			} else if c.Method != "channels.get" {
				t.Fatalf("%s unexpected daemon call %s", tc.path, c.Method)
			}
		}
		if actionCalls != 1 {
			t.Fatalf("%s %s calls=%d want 1", tc.path, tc.rpc, actionCalls)
		}
		for k, want := range tc.want {
			var got any
			raw, ok := call.Params[k]
			if !ok {
				t.Fatalf("%s params missing %s: %+v", tc.path, k, call.Params)
			}
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("%s param %s: %v", tc.path, k, err)
			}
			if got != want {
				t.Fatalf("%s param %s = %v want %v", tc.path, k, got, want)
			}
		}
	}
}

func TestRuntimeMessageFlagsAndValidationClassification(t *testing.T) {
	cases := []struct {
		name                 string
		in                   wireMessage
		editable, retry, del bool
	}{
		{"editable user done", wireMessage{SenderType: "user", Source: "codebay_ui", Status: "done", Text: "hi"}, true, false, false},
		{"non ui user not editable", wireMessage{SenderType: "user", Source: "feishu", Status: "done", Text: "hi"}, false, false, false},
		{"empty user not editable", wireMessage{SenderType: "user", Source: "codebay_ui", Status: "done", Text: "  "}, false, false, false},
		{"member error retryable deletable", wireMessage{SenderType: "member", Status: "error", Text: "boom"}, false, true, true},
		{"member cancelled retryable", wireMessage{SenderType: "member", Status: "cancelled", Text: "stop"}, false, true, false},
		{"member done plain", wireMessage{SenderType: "member", Status: "done", Text: "ok"}, false, false, false},
	}
	for _, tc := range cases {
		got := sanitizeMessage(tc.in)
		if got.Editable != tc.editable || got.Retryable != tc.retry || got.Deletable != tc.del {
			t.Fatalf("%s flags = editable:%v retryable:%v deletable:%v", tc.name, got.Editable, got.Retryable, got.Deletable)
		}
	}

	// The public JSON omits false flags and exposes true ones.
	msg := Message{ID: 1, Editable: true, Retryable: true, Deletable: true}
	raw, _ := json.Marshal(msg)
	if !strings.Contains(string(raw), `"editable":true`) || !strings.Contains(string(raw), `"retryable":true`) || !strings.Contains(string(raw), `"deletable":true`) {
		t.Fatalf("message json = %s", raw)
	}
	msg = Message{ID: 2}
	raw, _ = json.Marshal(msg)
	if strings.Contains(string(raw), "editable") {
		t.Fatalf("false flags should be omitted: %s", raw)
	}

	validation := []string{
		"channels: message 1 is not retryable",
		"channels: message 2 is not a member message",
		"channels: message 3 has already been handed off",
		"channels: message 4 is not a deletable error",
		"channels: message 5 is still streaming",
		"request 7 is no longer pending",
		"原消息不可编辑或已变更，请重新打开",
		"请输入消息或添加图片",
		"旁路命令不能用于重新运行",
	}
	for _, text := range validation {
		if got := classifyRPCError(json.RawMessage(`"internal"`), text); !errors.Is(got, ErrInvalid) {
			t.Fatalf("classify(%q) = %v, want ErrInvalid", text, got)
		}
	}
	if got := classifyRPCError(json.RawMessage(`"internal"`), "channels: database is locked"); !errors.Is(got, ErrUpstream) {
		t.Fatalf("unknown internal error = %v", got)
	}
	if got := classifyRPCError(json.RawMessage(`"internal"`), "channels: not found"); !errors.Is(got, ErrNotFound) {
		t.Fatalf("not found = %v", got)
	}
}

func TestRuntimeViewShrink(t *testing.T) {
	view := RuntimeView{
		Topics: map[string]RuntimeTopic{
			"t1": {Members: map[string]RuntimeMember{
				"m1": {Queue: []RuntimeQueueItem{{ID: "q", Text: strings.Repeat("a", 400)}}, LastError: strings.Repeat("b", 2000)},
			}},
		},
		Pending: []RuntimePending{{Detail: strings.Repeat("c", 4000), Locations: []string{"/tmp/x"}}},
	}
	boundRuntimeView(&view)
	if len(view.Topics["t1"].Members["m1"].Queue[0].Text) > maxRuntimeQueueBytes+4 {
		t.Fatalf("bound queue text len = %d", len(view.Topics["t1"].Members["m1"].Queue[0].Text))
	}
	shrinkRuntimeView(&view)
	m := view.Topics["t1"].Members["m1"]
	if len(m.Queue) != 1 || len(m.Queue[0].Text) > 68 || len(m.LastError) > 260 {
		t.Fatalf("shrunk member = %+v", m)
	}
	if view.Pending[0].Detail != "" || view.Pending[0].Locations != nil {
		t.Fatalf("shrunk pending = %+v", view.Pending[0])
	}
}
