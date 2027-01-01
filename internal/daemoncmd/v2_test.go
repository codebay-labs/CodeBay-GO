package daemoncmd

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/relay"
	"github.com/gorilla/websocket"
)

func TestV2Stream(t *testing.T) {
	e := newBridgeE2E(t)
	e.backend.Mesh = func(group string) (chatbridge.MeshStatus, error) {
		if group != e.channelID {
			return chatbridge.MeshStatus{}, channels.ErrNotFound
		}
		return chatbridge.MeshStatus{Workspace: "space", Node: 2, Owner: 1, Online: 2, Copies: 1, Progress: map[string]int64{"1": 9}}, nil
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.srv.ServeHTTP(w, r.WithContext(relay.WithTrustedPeer(r.Context(), "phone")))
	}))
	defer srv.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/v2/rpc", http.Header{"Authorization": {"Bearer " + e.token}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(4 * time.Second))
	read := func(want string) {
		t.Helper()
		_, b, err := c.ReadMessage()
		if err != nil || !strings.Contains(string(b), want) {
			t.Fatalf("want %s got %s %v", want, b, err)
		}
	}
	c.WriteJSON(map[string]any{"id": 1, "method": protocol.MethodChatPairScopesGet})
	read("local_only")
	c.WriteJSON(map[string]any{"id": 3, "method": "mobile.inbox", "params": map[string]any{}})
	read("e2e-group")
	c.WriteJSON(map[string]any{"id": 8, "method": "mobile.mesh", "params": map[string]string{"group_id": e.channelID}})
	read(`"workspace":"space"`)
	c.WriteJSON(map[string]any{"id": 5, "method": protocol.MethodChannelsMessagesPage, "params": map[string]any{"topic_id": e.topicID, "limit": 10, "view": "compact", "max_bytes": 32768}})
	read("messages")
	for range 2 {
		c.WriteJSON(map[string]any{"id": 4, "method": "mobile.topics.create", "idempotency_key": "topic-e2e-123", "params": map[string]any{"group_id": e.channelID, "title": "sample"}})
		read("sample")
	}
	topics, _ := e.h.channels.Store().ListTopics(e.channelID)
	if len(topics) != 3 {
		t.Fatalf("duplicate topic: %d", len(topics))
	}
	c.WriteJSON(map[string]any{"id": 2, "method": "events.subscribe", "params": map[string]any{"instance_id": "old", "since_seq": 0}})
	read("instance_changed")
	e.h.broadcast("channel.changed", map[string]string{"id": "test"})
	read("channel.changed")
	if _, err := e.h.pairing.setDeviceScopes(e.deviceID, []string{protocol.ScopeChatRead}); err != nil {
		t.Fatal(err)
	}
	read("auth.scope_revoked")
	if _, _, err := c.ReadMessage(); err == nil {
		t.Fatal("revoked socket remains open")
	}
}

// TestV2IndependentScopeSubscription covers devices authorized with a single
// scope (for example quota:read only). Android waits for events.subscribe to
// succeed before sending any business call, so subscription must not require
// chat:read or runtime:read; per-event visibility still limits what is pushed.
func TestV2IndependentScopeSubscription(t *testing.T) {
	e := newBridgeE2E(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.srv.ServeHTTP(w, r.WithContext(relay.WithTrustedPeer(r.Context(), "phone")))
	}))
	defer srv.Close()
	dial := func() *websocket.Conn {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/v2/rpc", http.Header{"Authorization": {"Bearer " + e.token}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(8 * time.Second))
		return c
	}
	type replyEnvelope struct {
		ID     json.RawMessage `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	decode := func(raw []byte) replyEnvelope {
		var env replyEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("decode frame: %v (%s)", err, raw)
		}
		return env
	}
	// readReply waits for the reply matching wantID while tolerating push
	// events (for example quota.changed triggered by mobile.quota); any push
	// whose type is not listed in allowed fails the test.
	readReply := func(c *websocket.Conn, wantID string, allowed ...string) replyEnvelope {
		t.Helper()
		for {
			_, raw, err := c.ReadMessage()
			if err != nil {
				t.Fatalf("read reply %s: %v", wantID, err)
			}
			env := decode(raw)
			if len(env.ID) > 0 {
				if string(env.ID) != wantID {
					t.Fatalf("reply id = %s, want %s (%s)", env.ID, wantID, raw)
				}
				return env
			}
			var ev protocol.Event
			if err := json.Unmarshal(raw, &ev); err != nil || ev.Type == "" {
				t.Fatalf("unexpected frame: %s", raw)
			}
			ok := false
			for _, typ := range allowed {
				if ev.Type == typ {
					ok = true
				}
			}
			if !ok {
				t.Fatalf("unexpected push %q before reply %s", ev.Type, wantID)
			}
		}
	}
	subscribeResult := func(env replyEnvelope) *protocol.SubscribeResult {
		t.Helper()
		if env.Error != nil {
			t.Fatalf("subscribe failed: %+v", env.Error)
		}
		if len(env.Result) == 0 || string(env.Result) == "null" {
			t.Fatalf("subscribe has no result: %s", env.Result)
		}
		var out protocol.SubscribeResult
		if err := json.Unmarshal(env.Result, &out); err != nil {
			t.Fatalf("decode subscribe result: %v (%s)", err, env.Result)
		}
		return &out
	}
	subscribe := func(c *websocket.Conn, params map[string]any) *protocol.SubscribeResult {
		t.Helper()
		if err := c.WriteJSON(map[string]any{"id": 1, "method": "events.subscribe", "params": params}); err != nil {
			t.Fatal(err)
		}
		return subscribeResult(readReply(c, "1"))
	}
	call := func(c *websocket.Conn, id int, method string) replyEnvelope {
		t.Helper()
		if err := c.WriteJSON(map[string]any{"id": id, "method": method}); err != nil {
			t.Fatal(err)
		}
		return readReply(c, strconv.Itoa(id), protocol.EventQuotaChanged)
	}
	readEvent := func(c *websocket.Conn, want string, forbidden ...string) protocol.Event {
		t.Helper()
		for {
			_, raw, err := c.ReadMessage()
			if err != nil {
				t.Fatalf("read event %q: %v", want, err)
			}
			var ev protocol.Event
			if err := json.Unmarshal(raw, &ev); err != nil || ev.Type == "" {
				continue
			}
			if ev.Type == want {
				return ev
			}
			for _, bad := range forbidden {
				if ev.Type == bad {
					t.Fatalf("unexpected event %q while waiting for %q", ev.Type, want)
				}
			}
		}
	}

	// quota:read alone: subscribe succeeds, mobile.quota succeeds, and only
	// quota events are pushed (channel/agent events stay invisible).
	e.setScopes([]string{protocol.ScopeQuotaRead})
	c := dial()
	if out := subscribe(c, map[string]any{}); out.InstanceID != e.h.instanceID {
		t.Fatalf("quota:read subscribe instance = %q, want %q", out.InstanceID, e.h.instanceID)
	}
	quota := call(c, 2, "mobile.quota")
	if quota.Error != nil {
		t.Fatalf("quota:read mobile.quota failed: %+v", quota.Error)
	}
	if len(quota.Result) == 0 || string(quota.Result) == "null" {
		t.Fatalf("quota:read mobile.quota reply has no result: %s", quota.Result)
	}
	e.h.broadcast(protocol.EventChannelEvent, map[string]string{"id": "hidden"})
	e.h.broadcast(protocol.EventAgentAppend, map[string]string{"text": "hidden"})
	e.h.broadcast(protocol.EventQuotaChanged, map[string]any{"source": "e2e"})
	readEvent(c, protocol.EventQuotaChanged, protocol.EventChannelEvent, protocol.EventAgentAppend)
	// A scope revision change still terminates the socket immediately.
	e.setScopes([]string{protocol.ScopeQuotaRead, protocol.ScopeChatRead})
	readEvent(c, protocol.EventAuthScopeRevoked, protocol.EventChannelEvent, protocol.EventAgentAppend)
	if _, _, err := c.ReadMessage(); err == nil {
		t.Fatal("quota:read socket remained open after scope revision change")
	}

	// files:read alone: replay subscription succeeds but leaks no channel,
	// agent or quota events, and scoped business methods still fail closed.
	e.setScopes([]string{protocol.ScopeFilesRead})
	e.h.broadcast(protocol.EventChannelEvent, map[string]string{"id": "hidden"})
	e.h.broadcast(protocol.EventAgentAppend, map[string]string{"text": "hidden"})
	e.h.broadcast(protocol.EventQuotaChanged, map[string]any{"source": "hidden"})
	c = dial()
	replay := subscribe(c, map[string]any{"instance_id": e.h.instanceID, "since_seq": 0})
	if replay.InstanceID != e.h.instanceID {
		t.Fatalf("files:read replay instance = %q, want %q", replay.InstanceID, e.h.instanceID)
	}
	for _, raw := range replay.Events {
		var ev protocol.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatalf("decode replayed event: %v", err)
		}
		switch ev.Type {
		case protocol.EventChannelEvent, protocol.EventAgentAppend, protocol.EventQuotaChanged:
			t.Fatalf("files:read replay leaked %q", ev.Type)
		case protocol.EventAuthScopeRevoked:
			var payload struct {
				DeviceID string `json:"device_id"`
			}
			_ = json.Unmarshal(ev.Payload, &payload)
			if payload.DeviceID != "" && payload.DeviceID != e.deviceID {
				t.Fatalf("files:read replay leaked revocation for device %q", payload.DeviceID)
			}
		}
	}
	if denied := call(c, 2, "mobile.quota"); denied.Error == nil || denied.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("files:read mobile.quota error = %+v, want forbidden_scope", denied.Error)
	}

	// Zero scopes: the subscription still succeeds (no business access), which
	// keeps subscription usable after a device is downgraded to no capabilities.
	e.setScopes(nil)
	c = dial()
	if out := subscribe(c, map[string]any{}); out.InstanceID != e.h.instanceID {
		t.Fatalf("zero-scope subscribe instance = %q, want %q", out.InstanceID, e.h.instanceID)
	}
	if denied := call(c, 2, "mobile.quota"); denied.Error == nil || denied.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("zero-scope mobile.quota error = %+v, want forbidden_scope", denied.Error)
	}
}

func TestV2Blob(t *testing.T) {
	e := newBridgeE2E(t)
	path := "/v2/blob?topic_id=" + e.topicID + "&name=sample.bin"
	body := strings.Repeat("a", 5<<20)
	headers := map[string]string{"Content-Type": "application/octet-stream", "Idempotency-Key": "upload-sample-1234"}
	if w := e.do("POST", path, body, headers); w.Code != 403 {
		t.Fatalf("ungranted: %d", w.Code)
	}
	if _, err := e.h.pairing.setDeviceScopes(e.deviceID, []string{protocol.ScopeFilesWrite, protocol.ScopeFilesRead, protocol.ScopeWorkspaceRead}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if w := e.do("POST", path, body, headers); w.Code != 200 {
			t.Fatalf("upload: %d %s", w.Code, w.Body)
		}
	}
	if w := e.do("POST", path, "different", headers); w.Code != 409 {
		t.Fatalf("digest mismatch: %d", w.Code)
	}
	files, err := e.h.channels.Store().Artifacts(e.topicID, false)
	if err != nil || len(files) != 1 {
		t.Fatalf("artifacts: %v %v", files, err)
	}
	w := e.do("GET", path+"&id="+strconv.FormatInt(files[0].ID, 10), "", nil)
	preview := e.do("GET", path+"&preview=1&id="+strconv.FormatInt(files[0].ID, 10), "", nil)
	if preview.Code != 200 || !strings.Contains(preview.Body.String(), "sample.bin") {
		t.Fatalf("preview: %d", preview.Code)
	}
	if w.Code != 200 || w.Body.String() != body {
		t.Fatalf("download: %d %d", w.Code, w.Body.Len())
	}
}

func TestV2RouteSwitchAndOverflow(t *testing.T) {
	e := newBridgeE2E(t)
	dial := func(peer string) *websocket.Conn {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			e.srv.ServeHTTP(w, r.WithContext(relay.WithTrustedPeer(r.Context(), peer)))
		}))
		t.Cleanup(srv.Close)
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/v2/rpc", http.Header{"Authorization": {"Bearer " + e.token}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(8 * time.Second))
		return c
	}
	call := func(c *websocket.Conn, req any, want string) {
		t.Helper()
		if err := c.WriteJSON(req); err != nil {
			t.Fatal(err)
		}
		_, data, err := c.ReadMessage()
		if err != nil || !strings.Contains(string(data), want) {
			t.Fatalf("want %s got %.200s %v", want, data, err)
		}
	}
	req := map[string]any{"id": 1, "method": "mobile.messages.send", "params": map[string]any{"group_id": e.channelID, "topic_id": e.topicID, "text": "route replay"}, "idempotency_key": "message-retry-1"}
	c := dial("phone-a")
	call(c, req, `"ok":true`)
	c.Close()
	for range statusRingCapacity + 1 {
		e.h.broadcast("channel.changed", map[string]string{"id": "sample"})
	}
	c = dial("phone-b")
	call(c, req, `"ok":true`)
	msgs, err := e.h.channels.Store().ListTopicMessages(e.topicID, 100)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range msgs {
		if m.Text == "route replay" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("persisted %d times", n)
	}
	call(c, map[string]any{"id": 2, "method": "events.subscribe", "params": map[string]any{"instance_id": e.h.instanceID, "since_seq": 0}}, "buffer_overflow")
	call(c, map[string]any{"id": 3, "method": "mobile.messages", "params": map[string]string{"group_id": e.channelID, "topic_id": e.topicID}}, "route replay")
}

func TestV2ConcurrentRPC(t *testing.T) {
	e := newBridgeE2E(t)
	started := make(chan time.Duration, 1)
	stopped := make(chan struct{})
	dispatch := e.backend.V2
	e.backend.V2 = func(ctx context.Context, raw []byte) ([]byte, error) {
		req, _ := protocol.DecodeRequest(raw)
		if req.Method == "mobile.quota" {
			deadline, _ := ctx.Deadline()
			started <- time.Until(deadline)
			<-ctx.Done()
			close(stopped)
			return nil, ctx.Err()
		}
		if req.Method == "mobile.oversize" {
			return make([]byte, 5<<20), nil
		}
		return dispatch(ctx, raw)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.srv.ServeHTTP(w, r.WithContext(relay.WithTrustedPeer(r.Context(), "phone")))
	}))
	defer srv.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/v2/rpc", http.Header{"Authorization": {"Bearer " + e.token}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(15 * time.Second))
	send := func(id int, method string) {
		t.Helper()
		if err := c.WriteJSON(map[string]any{"id": id, "method": method}); err != nil {
			t.Fatal(err)
		}
	}
	e.h.broadcast("channel.changed", map[string]string{"id": "history"})
	send(20, "events.subscribe")
	var cold struct{ Result protocol.SubscribeResult }
	if err := c.ReadJSON(&cold); err != nil || len(cold.Result.Events) != 0 || cold.Result.HeadSeq == 0 {
		t.Fatalf("cold replay: %+v %v", cold, err)
	}
	send(1, "mobile.quota")
	select {
	case d := <-started:
		if d < 18*time.Second {
			t.Errorf("quota deadline %v", d)
		}
	case <-time.After(time.Second):
		t.Fatal("quota did not start")
	}
	e.h.broadcast("channel.changed", map[string]string{"id": "during-quota"})
	if _, out, err := c.ReadMessage(); err != nil || !strings.Contains(string(out), "during-quota") {
		t.Fatalf("push: %v %.100s", err, out)
	}
	for i := 2; i <= 14; i++ {
		send(i, "ping")
	}
	seen := map[int]bool{}
	for range 13 {
		var r struct {
			ID     int
			Result struct{ Pong bool }
		}
		if err := c.ReadJSON(&r); err != nil || !r.Result.Pong || seen[r.ID] {
			t.Fatalf("ping %+v %v", r, err)
		}
		seen[r.ID] = true
	}
	send(15, "mobile.oversize")
	if _, out, err := c.ReadMessage(); err != nil || !strings.Contains(string(out), "payload_too_large") {
		t.Fatalf("oversize %v %.100s", err, out)
	}
	e.h.broadcast("channel.changed", map[string]string{"value": strings.Repeat("x", 4<<20)})
	var gap protocol.Event
	if err := c.ReadJSON(&gap); err != nil || gap.Event != protocol.EventResyncRequired || gap.Seq != 0 || !strings.Contains(string(gap.Payload), "buffer_overflow") {
		t.Fatalf("gap: %.200s %v", gap.Payload, err)
	}
	e.setScopes([]string{protocol.ScopeChatRead})
	if _, out, err := c.ReadMessage(); err != nil || !strings.Contains(string(out), "auth.scope_revoked") {
		t.Fatalf("revoke %v %.100s", err, out)
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("worker not canceled")
	}
}

type revokeReader struct{ revoke func() }

func (r revokeReader) Read([]byte) (int, error) { r.revoke(); return 0, io.ErrUnexpectedEOF }

func TestV2BlobFailures(t *testing.T) {
	e := newBridgeE2E(t)
	e.setScopes(appendScopes(e.defaultScopes(), protocol.ScopeFilesWrite, protocol.ScopeFilesRead))
	url := "/v2/blob?name=sample.bin&topic_id="
	path := url + e.topicID
	headers := map[string]string{"Content-Type": "application/octet-stream", "Idempotency-Key": "blob-test"}
	check := func(target string, want int) {
		t.Helper()
		if w := e.do("POST", target, "sample", headers); w.Code != want {
			t.Errorf("%s: %d %s", target, w.Code, w.Body)
		}
	}
	check(url+"%20", 400)
	check(path+"&group_id=wrong", 404)
	if w := e.do("POST", path, strings.Repeat("a", (16<<20)+1), headers); w.Code != 413 {
		t.Errorf("oversize: %d", w.Code)
	}
	store := e.h.channels.Store()
	if err := store.SetTopicStatus(e.topicID, channels.TopicResolved); err != nil {
		t.Fatal(err)
	}
	headers["Idempotency-Key"] = "resolved"
	check(path, 409)
	ch, err := store.GetChannel(e.channelID)
	if err != nil {
		t.Fatal(err)
	}
	ch.Collaboration.DisableSharedFiles = true
	if _, err := store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	headers["Idempotency-Key"] = "disabled"
	check(path, 403)
	r := httptest.NewRequest("POST", path, revokeReader{func() { e.setScopes([]string{protocol.ScopeChatRead}) }})
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	r.Header.Set("Authorization", "Bearer "+e.token)
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, r.WithContext(relay.WithTrustedPeer(r.Context(), "phone")))
	if w.Code != 401 && w.Code != 403 {
		t.Fatalf("revoked: %d", w.Code)
	}
}

func TestV2NegotiatedGzipMessagesAndLegacyFallback(t *testing.T) {
	e := newBridgeE2E(t)
	body := strings.Repeat("sample log line with repeatable content\n", 4000)
	if _, err := e.h.channels.Store().AppendMessage(channels.Message{
		ChannelID: e.channelID, TopicID: e.topicID, SenderType: channels.SenderMember,
		SenderID: "fixture", Text: body, Status: channels.MessageDone,
	}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.srv.ServeHTTP(w, r.WithContext(relay.WithTrustedPeer(r.Context(), "phone")))
	}))
	defer srv.Close()
	for _, compressed := range []bool{false, true} {
		t.Run(strconv.FormatBool(compressed), func(t *testing.T) {
			header := http.Header{"Authorization": {"Bearer " + e.token}}
			if compressed {
				header.Set("X-CodeBay-RPC-Encoding", "gzip")
			}
			c, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/v2/rpc", header)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.SetReadDeadline(time.Now().Add(4 * time.Second))
			if (response.Header.Get("X-CodeBay-RPC-Encoding") == "gzip") != compressed {
				t.Fatal("response did not negotiate compression")
			}
			if err = c.WriteJSON(map[string]any{"id": 1, "method": "mobile.messages", "params": map[string]string{"group_id": e.channelID, "topic_id": e.topicID}}); err != nil {
				t.Fatal(err)
			}
			kind, raw, err := c.ReadMessage()
			if err != nil {
				t.Fatal(err)
			}
			if compressed {
				if kind != websocket.BinaryMessage {
					t.Fatal("expected compressed binary response")
				}
				if len(raw) > 4096 {
					t.Fatalf("compressed response too large: %d", len(raw))
				}
				z, err := gzip.NewReader(bytes.NewReader(raw))
				if err != nil {
					t.Fatal(err)
				}
				raw, err = io.ReadAll(z)
				z.Close()
				if err != nil {
					t.Fatal(err)
				}
			} else if kind != websocket.TextMessage {
				t.Fatal("legacy route was sent binary")
			}
			var envelope struct {
				Result struct {
					Messages []struct {
						Text string `json:"text"`
					} `json:"messages"`
				} `json:"result"`
			}
			if err := json.Unmarshal(raw, &envelope); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, m := range envelope.Result.Messages {
				if m.Text == body {
					found = true
				}
			}
			if !found {
				t.Fatal("message content changed")
			}
		})
	}
}
