package daemoncmd

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/relay"
)

type bridgeE2E struct {
	t             *testing.T
	h             *handler
	srv           *chatbridge.Server
	backend       *chatbridge.IPCBackend
	token         string
	deviceID      string
	channelID     string
	topicID       string
	verifyTopicID string
	previewMsgID  int64
}

func newBridgeE2E(t *testing.T) *bridgeE2E {
	t.Helper()
	// Keep quota provider probes isolated from the developer machine so the
	// in-process bridge tests stay deterministic and fast.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("PATH", "/usr/bin:/bin")
	h := newMetaTestHandler(t)

	ch, err := h.channels.Store().CreateChannel(channels.Channel{
		Kind:       channels.ChannelGroup,
		Name:       "e2e-group",
		ProjectKey: "my-app",
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	topics, err := h.channels.Store().ListTopics(ch.ID)
	if err != nil || len(topics) == 0 {
		t.Fatalf("list topics: %v (n=%d)", err, len(topics))
	}
	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "README.md"), []byte("# my-app\n"), 0o600); err != nil {
		t.Fatalf("write preview fixture: %v", err)
	}
	if _, err := h.channels.Store().AddMember(channels.Member{
		ChannelID: ch.ID,
		Handle:    "dev",
		AgentKind: "codex",
		WorkDir:   workDir,
		Enabled:   true,
	}); err != nil {
		t.Fatalf("add member: %v", err)
	}
	vt, err := h.channels.Store().CreateTopic(channels.Topic{
		ChannelID:     ch.ID,
		Title:         "verify-topic",
		VerifyCommand: "true",
		VerifyWorkDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("create verify topic: %v", err)
	}

	sessionFile := filepath.Join(t.TempDir(), "phone-pairing.json")
	boot, err := chatbridge.NewPairing(chatbridge.PairingConfig{
		SessionFile: sessionFile,
		Endpoint:    "100.64.0.1:8787",
		MaxSessions: 4,
	})
	if err != nil {
		t.Fatalf("new pairing: %v", err)
	}
	token, err := boot.IssueSession("e2e-phone")
	if err != nil {
		t.Fatalf("issue session: %v", err)
	}
	device, ok, err := boot.AuthenticateDevice(token)
	if err != nil || !ok {
		t.Fatalf("authenticate device: ok=%v err=%v", ok, err)
	}

	h.pairing = &pairingController{sessionFile: sessionFile, enabled: true, now: time.Now}
	h.pairing.installScopeRevokedHandler(h.handleScopeRevoked)
	if err := h.pairing.loadLocked(); err != nil {
		t.Fatalf("load pairing: %v", err)
	}
	pairing := h.pairing.pairing
	if pairing == nil {
		t.Fatal("pairing controller did not restore pairing")
	}

	backend := chatbridge.NewInProcessBackend(h.dispatchBridgeRPC, chatbridge.DefaultUpstreamTimeout)
	backend.CachePath = filepath.Join(t.TempDir(), "remote-cache.sqlite")
	if backend.Socket != "" {
		t.Fatalf("in-process backend must not set a socket, got %q", backend.Socket)
	}
	srv, err := chatbridge.NewServer(chatbridge.Config{
		Backend:          backend,
		Pairing:          pairing,
		AllowNoTailscale: true,
	})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	return &bridgeE2E{
		t:             t,
		h:             h,
		srv:           srv,
		backend:       backend,
		token:         token,
		deviceID:      device.ID,
		channelID:     ch.ID,
		topicID:       topics[0].ID,
		verifyTopicID: vt.ID,
	}
}

func (e *bridgeE2E) do(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+e.token)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req = req.WithContext(relay.WithTrustedPeer(req.Context(), "203.0.113.5"))
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, req)
	return w
}

func (e *bridgeE2E) expect(method, path, body string, headers map[string]string, wantStatus int, wantError string) *httptest.ResponseRecorder {
	e.t.Helper()
	w := e.do(method, path, body, headers)
	if w.Code != wantStatus {
		e.t.Fatalf("%s %s: status=%d want=%d body=%s", method, path, w.Code, wantStatus, strings.TrimSpace(w.Body.String()))
	}
	if wantError != "" {
		var payload struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			e.t.Fatalf("%s %s: decode error body: %v (%s)", method, path, err, w.Body.String())
		}
		if payload.Error != wantError {
			e.t.Fatalf("%s %s: error=%q want=%q body=%s", method, path, payload.Error, wantError, w.Body.String())
		}
	}
	return w
}

func (e *bridgeE2E) setScopes(scopes []string) {
	e.t.Helper()
	params, err := json.Marshal(map[string]any{"device_id": e.deviceID, "scopes": scopes})
	if err != nil {
		e.t.Fatal(err)
	}
	frame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "scope-set",
		"method":  protocol.MethodChatPairScopesSet,
		"params":  json.RawMessage(params),
	})
	if err != nil {
		e.t.Fatal(err)
	}
	ctx := protocol.WithCaller(e.t.Context(), &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
	resp := e.h.rpc.Handle(ctx, frame)
	var result struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(resp, &result); err != nil {
		e.t.Fatalf("decode scopes.set response: %v (%s)", err, string(resp))
	}
	if result.Error != nil {
		e.t.Fatalf("scopes.set failed: %s", result.Error.Message)
	}
}

func (e *bridgeE2E) defaultScopes() []string {
	e.t.Helper()
	device, ok := e.h.pairing.deviceByID(e.deviceID)
	if !ok {
		e.t.Fatal("device not found")
	}
	return append([]string(nil), device.Scopes...)
}

func withoutScope(scopes []string, remove string) []string {
	out := make([]string, 0, len(scopes))
	for _, s := range scopes {
		if s != remove {
			out = append(out, s)
		}
	}
	return out
}

func appendScopes(scopes []string, add ...string) []string {
	out := append([]string(nil), scopes...)
	return append(out, add...)
}

func TestInProcessBridgeDefaultMobilePermissions(t *testing.T) {
	e := newBridgeE2E(t)

	// Default mobile read and chat permissions must pass through the real
	// middleware chain without any Unix socket.
	e.expect(http.MethodGet, "/v1/groups", "", nil, http.StatusOK, "")
	e.expect(http.MethodGet, "/v1/inbox", "", nil, http.StatusOK, "")
	e.expect(http.MethodGet, "/v1/messages?group_id="+e.channelID+"&topic_id="+e.topicID, "", nil, http.StatusOK, "")
	e.expect(http.MethodPost, "/v1/messages", `{"group_id":"`+e.channelID+`","topic_id":"`+e.topicID+`","text":"hello e2e"}`, nil, http.StatusOK, "")
	msgs, err := e.h.channels.Store().ListTopicMessages(e.topicID, 20)
	if err != nil {
		t.Fatalf("list messages after send: %v", err)
	}
	for _, m := range msgs {
		if m.Text == "hello e2e" {
			e.previewMsgID = m.ID
			break
		}
	}
	if e.previewMsgID <= 0 {
		t.Fatalf("sent message not found in store: %+v", msgs)
	}
	e.expect(http.MethodPost, "/v1/topics", `{"group_id":"`+e.channelID+`","title":"mobile topic"}`, nil, http.StatusOK, "")
	e.expect(http.MethodGet, "/v1/runtime", "", nil, http.StatusOK, "")
	e.expect(http.MethodGet, "/v1/members", "", nil, http.StatusOK, "")
	e.expect(http.MethodGet, "/v1/profiles", "", nil, http.StatusOK, "")
	e.expect(http.MethodGet, "/v1/quota", "", nil, http.StatusOK, "")
	e.expect(http.MethodGet, "/v1/member-options?refresh=false", "", nil, http.StatusOK, "")
	refreshW := e.expect(http.MethodGet, "/v1/member-options?refresh=1&agent_kind=codex&work_dir="+url.QueryEscape(t.TempDir()), "", nil, http.StatusOK, "")
	var refreshResp struct {
		RefreshError string `json:"refresh_error"`
		Refreshed    bool   `json:"refreshed"`
	}
	if err := json.Unmarshal(refreshW.Body.Bytes(), &refreshResp); err != nil {
		t.Fatalf("decode member-options refresh response: %v", err)
	}
	if refreshResp.Refreshed || refreshResp.RefreshError == "" {
		t.Fatalf("in-process refresh should report a controlled error: %s", refreshW.Body.String())
	}

	// Default scopes never grant control, member/profile writes, file reads,
	// execution checks, or local-only credential management.
	verifyBody := `{"group_id":"` + e.channelID + `","topic_id":"` + e.verifyTopicID + `"}`
	e.expect(http.MethodPost, "/v1/runtime/pause", `{"group_id":"`+e.channelID+`","topic_id":"`+e.topicID+`","paused":true}`, nil, http.StatusForbidden, "forbidden_scope")
	e.expect(http.MethodPost, "/v1/members/add", `{"group_id":"`+e.channelID+`","agent_kind":"codex","work_dir":"/tmp/my-app"}`, nil, http.StatusForbidden, "forbidden_scope")
	e.expect(http.MethodPost, "/v1/profiles/save", `{"name":"mobile-profile","agent_kind":"codex"}`, nil, http.StatusForbidden, "forbidden_scope")
	e.expect(http.MethodGet, "/v1/file/preview?channel_id="+e.channelID+"&message_id=1&path=README.md", "", nil, http.StatusForbidden, "forbidden_scope")
	e.expect(http.MethodPost, "/v1/topics/verify", verifyBody, nil, http.StatusForbidden, "forbidden_scope")
	e.expect(http.MethodPost, "/v1/quota/sources/save", `{"name":"Saved Relay","protocol":"api_key","base_url":"https://relay.example.com","currency":"$","secret":"redacted-secret"}`, nil, http.StatusForbidden, "local_only")
	e.expect(http.MethodPost, "/v1/quota/sources/delete", `{"id":"src-1"}`, nil, http.StatusForbidden, "local_only")
	e.expect(http.MethodPost, "/v1/quota/sources/test", `{"id":"src-1","name":"Team Relay","protocol":"newapi_user","base_url":"https://api.example.com","currency":"$","use_stored_secret":true}`, nil, http.StatusForbidden, "local_only")

	// Explicitly granted scopes take effect immediately.
	grants := appendScopes(e.defaultScopes(), protocol.ScopeRuntimeControl, protocol.ScopeMembersWrite, protocol.ScopeProfilesWrite, protocol.ScopeFilesRead, protocol.ScopeTerminalUse)
	e.setScopes(grants)
	e.expect(http.MethodPost, "/v1/runtime/pause", `{"group_id":"`+e.channelID+`","topic_id":"`+e.topicID+`","paused":true}`, nil, http.StatusOK, "")
	e.expect(http.MethodPost, "/v1/members/add", `{"group_id":"`+e.channelID+`","agent_kind":"codex","work_dir":"/tmp/my-app"}`, nil, http.StatusOK, "")
	e.expect(http.MethodPost, "/v1/profiles/save", `{"name":"mobile-profile","agent_kind":"codex"}`, nil, http.StatusOK, "")
	e.expect(http.MethodPost, "/v1/topics/verify", verifyBody, nil, http.StatusOK, "")
	e.expect(http.MethodGet, "/v1/file/preview?channel_id="+e.channelID+"&message_id="+strconv.FormatInt(e.previewMsgID, 10)+"&path=README.md", "", nil, http.StatusOK, "")

	// Revoking chat:send blocks new messages immediately while chat:read stays.
	revokedSend := withoutScope(grants, protocol.ScopeChatSend)
	e.setScopes(revokedSend)
	e.expect(http.MethodGet, "/v1/messages?group_id="+e.channelID+"&topic_id="+e.topicID, "", nil, http.StatusOK, "")
	e.expect(http.MethodPost, "/v1/messages", `{"group_id":"`+e.channelID+`","topic_id":"`+e.topicID+`","text":"blocked"}`, nil, http.StatusForbidden, "forbidden_scope")

	// Revoking quota:read must not fall back to a warmed non-empty cache.
	seedQuotaCache(e.t, e.backend.CachePath)
	warm := e.expect(http.MethodGet, "/v1/quota?cached_only=1", "", nil, http.StatusOK, "")
	var warmResp struct {
		Cached    bool                     `json:"cached"`
		Providers []quota.ProviderSnapshot `json:"providers"`
	}
	if err := json.Unmarshal(warm.Body.Bytes(), &warmResp); err != nil {
		t.Fatalf("decode warmed quota response: %v (%s)", err, warm.Body.String())
	}
	if !warmResp.Cached || len(warmResp.Providers) == 0 || warmResp.Providers[0].ID != "e2e-relay" {
		t.Fatalf("warmed quota cache not served: %s", warm.Body.String())
	}
	e.setScopes(appendScopes(withoutScope(revokedSend, protocol.ScopeQuotaRead), protocol.ScopeRuntimeControl, protocol.ScopeMembersWrite))
	e.expect(http.MethodGet, "/v1/quota", "", nil, http.StatusForbidden, "forbidden_scope")
	e.expect(http.MethodGet, "/v1/quota?cached_only=1", "", nil, http.StatusForbidden, "forbidden_scope")

	// Unpairing the device invalidates every route with unauthorized.
	if ok, err := e.h.pairing.pairing.UnpairDevice(e.deviceID); err != nil || !ok {
		t.Fatalf("unpair device: ok=%v err=%v", ok, err)
	}
	e.expect(http.MethodGet, "/v1/groups", "", nil, http.StatusUnauthorized, "unauthorized")
	e.expect(http.MethodPost, "/v1/messages", `{"group_id":"`+e.channelID+`","topic_id":"`+e.topicID+`","text":"after unpair"}`, nil, http.StatusUnauthorized, "unauthorized")
}

func TestInProcessBridgeHTTPIdempotencyKey(t *testing.T) {
	e := newBridgeE2E(t)
	body := `{"group_id":"` + e.channelID + `","topic_id":"` + e.topicID + `","text":"idempotent-msg"}`
	headers := map[string]string{"Idempotency-Key": "  msg-key-1  "}

	e.expect(http.MethodPost, "/v1/messages", body, headers, http.StatusOK, "")
	e.expect(http.MethodPost, "/v1/messages", body, headers, http.StatusOK, "")

	msgs, err := e.h.channels.Store().ListTopicMessages(e.topicID, 100)
	if err != nil {
		t.Fatalf("list topic messages: %v", err)
	}
	count := 0
	for _, m := range msgs {
		if m.Text == "idempotent-msg" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("idempotent send persisted %d messages, want 1", count)
	}

	// Same key with different params must conflict instead of replaying.
	other := `{"group_id":"` + e.channelID + `","topic_id":"` + e.topicID + `","text":"different-msg"}`
	e.expect(http.MethodPost, "/v1/messages", other, headers, http.StatusConflict, "conflict")

	// Invalid header values are rejected before dispatch.
	e.expect(http.MethodPost, "/v1/messages", body, map[string]string{"Idempotency-Key": strings.Repeat("x", 257)}, http.StatusBadRequest, "")
	e.expect(http.MethodPost, "/v1/messages", body, map[string]string{"Idempotency-Key": "bad\x7fkey"}, http.StatusBadRequest, "")
}

func TestInProcessBridgeIdempotencyKeyMultiCallEndpoints(t *testing.T) {
	e := newBridgeE2E(t)
	e.setScopes(appendScopes(e.defaultScopes(), protocol.ScopeMembersWrite))

	sourceMembers, err := e.h.channels.Store().ListMembers(e.channelID)
	if err != nil || len(sourceMembers) == 0 {
		t.Fatalf("list source members: %v (n=%d)", err, len(sourceMembers))
	}
	sourceMemberID := sourceMembers[0].ID

	// Copying a member reads two channels (source and target) before the
	// mutating add. A transport-level idempotency key must not make the two
	// distinct read calls conflict on the first request.
	target, err := e.h.channels.Store().CreateChannel(channels.Channel{
		Kind:       channels.ChannelGroup,
		Name:       "e2e-copy-target",
		ProjectKey: "my-app",
	})
	if err != nil {
		t.Fatalf("create target channel: %v", err)
	}
	body := `{"source_group_id":"` + e.channelID + `","source_member_id":"` + sourceMemberID +
		`","target_group_id":"` + target.ID + `"}`
	headers := map[string]string{"Idempotency-Key": "copy-key-1"}
	e.expect(http.MethodPost, "/v1/members/copy", body, headers, http.StatusOK, "")
	e.expect(http.MethodPost, "/v1/members/copy", body, headers, http.StatusOK, "")

	// The retry must replay the add, leaving exactly one copied member.
	targetMembers, err := e.h.channels.Store().ListMembers(target.ID)
	if err != nil {
		t.Fatalf("list target members: %v", err)
	}
	if len(targetMembers) != 1 {
		t.Fatalf("idempotent copy persisted %d members, want 1", len(targetMembers))
	}

	// Same key with different parameters must still conflict.
	otherTarget, err := e.h.channels.Store().CreateChannel(channels.Channel{
		Kind:       channels.ChannelGroup,
		Name:       "e2e-copy-target-2",
		ProjectKey: "my-app",
	})
	if err != nil {
		t.Fatalf("create second target channel: %v", err)
	}
	otherBody := `{"source_group_id":"` + e.channelID + `","source_member_id":"` + sourceMemberID +
		`","target_group_id":"` + otherTarget.ID + `"}`
	e.expect(http.MethodPost, "/v1/members/copy", otherBody, headers, http.StatusConflict, "conflict")

	// Reading message context issues two paged reads (backward and forward);
	// a transport-level key must not conflict or pollute the write ledger.
	sendBody := `{"group_id":"` + e.channelID + `","topic_id":"` + e.topicID + `","text":"context-key-msg"}`
	e.expect(http.MethodPost, "/v1/messages", sendBody, nil, http.StatusOK, "")
	msgs, err := e.h.channels.Store().ListTopicMessages(e.topicID, 100)
	if err != nil {
		t.Fatalf("list topic messages: %v", err)
	}
	var contextMsgID int64
	for _, m := range msgs {
		if m.Text == "context-key-msg" {
			contextMsgID = m.ID
			break
		}
	}
	if contextMsgID <= 0 {
		t.Fatalf("sent message not found in store: %+v", msgs)
	}
	ctxW := e.expect(http.MethodGet, "/v1/messages/context?group_id="+e.channelID+"&topic_id="+e.topicID+
		"&message_id="+strconv.FormatInt(contextMsgID, 10), "", headers, http.StatusOK, "")
	var ctxResp struct {
		TargetID    int64 `json:"target_id"`
		TargetFound bool  `json:"target_found"`
	}
	if err := json.Unmarshal(ctxW.Body.Bytes(), &ctxResp); err != nil {
		t.Fatalf("decode message context: %v (%s)", err, ctxW.Body.String())
	}
	if !ctxResp.TargetFound || ctxResp.TargetID != contextMsgID {
		t.Fatalf("message context missed target: %s", ctxW.Body.String())
	}
}

// seedQuotaCache writes a non-empty provider snapshot into the remote cache so
// revocation tests exercise the real cached-data path instead of an empty map.
func seedQuotaCache(t *testing.T, cachePath string) {
	t.Helper()
	if strings.TrimSpace(cachePath) == "" {
		t.Fatal("quota cache path is empty")
	}
	u := url.URL{Scheme: "file", Path: cachePath}
	q := u.Query()
	q.Add("_pragma", "busy_timeout(2000)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatalf("open quota cache: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS kv (
		tbl TEXT NOT NULL, k TEXT NOT NULL, v TEXT NOT NULL, at INTEGER NOT NULL,
		PRIMARY KEY (tbl, k))`); err != nil {
		t.Fatalf("create quota cache table: %v", err)
	}
	now := time.Now()
	snap := quota.SnapshotResult{
		UpdatedAt: now.Unix(),
		Providers: []quota.ProviderSnapshot{{
			ID:        "e2e-relay",
			Kind:      quota.KindNewAPI,
			Name:      "E2E Relay",
			Status:    quota.StatusOK,
			UpdatedAt: now.Unix(),
		}},
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("encode quota cache: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO kv(tbl,k,v,at) VALUES(?,?,?,?)
		ON CONFLICT(tbl,k) DO UPDATE SET v=excluded.v, at=excluded.at`,
		"quota_snap_v4", "", string(raw), now.UnixMilli()); err != nil {
		t.Fatalf("seed quota cache: %v", err)
	}
}

func TestDispatchBridgeRPCAntiEscalation(t *testing.T) {
	e := newBridgeE2E(t)
	frame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "1",
		"method":  protocol.MethodChannelsList,
		"params":  map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}

	for name, ctx := range map[string]context.Context{
		"missing":    t.Context(),
		"local-ipc":  protocol.WithCaller(t.Context(), &protocol.CallerContext{Kind: protocol.CallerLocalIPC}),
		"nil-caller": protocol.WithCaller(t.Context(), nil),
	} {
		out, err := e.h.dispatchBridgeRPC(ctx, frame)
		if err != nil {
			t.Fatalf("%s: dispatch returned transport error: %v", name, err)
		}
		var resp struct {
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(out, &resp); err != nil {
			t.Fatalf("%s: decode response: %v (%s)", name, err, string(out))
		}
		if resp.Error == nil || resp.Error.Code != protocol.CodeUnauthorized {
			t.Fatalf("%s: got %s, want unauthorized error frame", name, string(out))
		}
	}
}
