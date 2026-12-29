package chatbridge

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestWorkspaceSearchAndMessageContext(t *testing.T) {
	now := time.Unix(1700000000, 0)
	group := channels.Channel{
		ID:         "g1",
		Kind:       channels.ChannelGroup,
		Name:       "Team Alpha",
		ProjectKey: "my-app",
		Members: []channels.Member{
			{ID: "m1", ChannelID: "g1", Handle: "bot-dev", DisplayName: "Senior Dev", AgentKind: "claudeCode", Enabled: true},
		},
		Topics: []channels.Topic{
			{ID: "t1", ChannelID: "g1", Title: "API review", Status: channels.TopicOpen, UpdatedAt: now.Add(time.Minute)},
			{ID: "t2", ChannelID: "g1", Title: "Bug triage", Status: channels.TopicOpen, UpdatedAt: now},
		},
	}

	server, _ := newBridgeWithIPC(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsGet:
			return group, nil
		case protocol.MethodChannelsSearch:
			var p struct {
				TopicID string `json:"topic_id"`
				Query   string `json:"query"`
			}
			_ = json.Unmarshal(params, &p)
			if p.Query == "#42" && p.TopicID == "t1" {
				return map[string]string{"text": "#42 Senior Dev line one\nline two\nline three\n"}, nil
			}
			if p.TopicID == "t1" {
				return map[string]string{"text": "#42 Senior Dev found target keyword\n"}, nil
			}
			return map[string]string{"text": "#50 bot-dev another match\n"}, nil
		case protocol.MethodChannelsMessagesPage:
			var p struct {
				TopicID string `json:"topic_id"`
				Anchor  int64  `json:"anchor"`
				Forward bool   `json:"forward"`
				Limit   int    `json:"limit"`
			}
			_ = json.Unmarshal(params, &p)
			if !p.Forward {
				return map[string]any{
					"older": true,
					"messages": []map[string]any{
						{"id": 40, "sender_type": "user", "sender_name": "You", "text": strings.Repeat("a", 450<<10), "status": "done", "created_at": now},
						{"id": 42, "sender_type": "member", "sender_name": "Senior Dev", "text": "target", "status": "done", "created_at": now},
					},
				}, nil
			}
			msgs := make([]map[string]any, 0, p.Limit)
			for i := 0; i < 2; i++ {
				id := int64(43 + i)
				text := "after"
				if i == 1 {
					text = strings.Repeat("b", 480<<10)
				}
				msgs = append(msgs, map[string]any{"id": id, "sender_type": "user", "sender_name": "You", "text": text, "status": "done", "created_at": now})
			}
			return map[string]any{"messages": msgs}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeInternal, "unexpected %s", method)
		}
	})

	// Multi-topic group search sorts descending and matches multi-word display names.
	recGroup := request(server, http.MethodGet, "/v1/workspace/search?group_id=g1&q=keyword", "", workspaceAuth)
	if recGroup.Code != http.StatusOK {
		t.Fatalf("group search status=%d body=%s", recGroup.Code, recGroup.Body.String())
	}
	var searchRes WorkspaceSearchResponse
	_ = json.Unmarshal(recGroup.Body.Bytes(), &searchRes)
	if len(searchRes.Hits) != 2 || searchRes.Hits[0].MessageID != 50 || searchRes.Hits[1].Sender != "Senior Dev" {
		t.Fatalf("unexpected search hits: %+v", searchRes.Hits)
	}

	// Multiline #id search folds into one hit cleanly.
	recID := request(server, http.MethodGet, "/v1/workspace/search?group_id=g1&topic_id=t1&q=%2342", "", workspaceAuth)
	var idRes WorkspaceSearchResponse
	_ = json.Unmarshal(recID.Body.Bytes(), &idRes)
	if len(idRes.Hits) != 1 || idRes.Hits[0].MessageID != 42 || !strings.Contains(idRes.Hits[0].Snippet, "line two") {
		t.Fatalf("unexpected #id hit: %+v", idRes.Hits)
	}

	// Context budget trims farthest messages and keeps target message intact.
	recCtx := request(server, http.MethodGet, "/v1/messages/context?group_id=g1&topic_id=t1&message_id=42", "", workspaceAuth)
	if recCtx.Code != http.StatusOK {
		t.Fatalf("context status=%d body=%s", recCtx.Code, recCtx.Body.String())
	}
	if len(recCtx.Body.Bytes()) > maxWorkspaceResponseBytes {
		t.Fatalf("context response exceeded budget: %d bytes", len(recCtx.Body.Bytes()))
	}
	var ctxRes MessageContextResponse
	_ = json.Unmarshal(recCtx.Body.Bytes(), &ctxRes)
	if !ctxRes.TargetFound || !ctxRes.HasMore || !ctxRes.HasNewer {
		t.Fatalf("expected target kept and trimmed flags set, got target=%v more=%v newer=%v count=%d", ctxRes.TargetFound, ctxRes.HasMore, ctxRes.HasNewer, len(ctxRes.Messages))
	}

	// Disabled shared chat returns disabled:true instead of error.
	group.Collaboration.DisableSharedChat = true
	recDisabled := request(server, http.MethodGet, "/v1/workspace/search?group_id=g1&q=keyword", "", workspaceAuth)
	var disabledRes WorkspaceSearchResponse
	_ = json.Unmarshal(recDisabled.Body.Bytes(), &disabledRes)
	if !disabledRes.Disabled || len(disabledRes.Hits) != 0 {
		t.Fatalf("expected disabled response, got %+v", disabledRes)
	}
}

func TestWorkspaceArtifactsAndUpload(t *testing.T) {
	now := time.Unix(1700000000, 0)
	group := channels.Channel{
		ID:         "g1",
		Kind:       channels.ChannelGroup,
		Name:       "Team Alpha",
		ProjectKey: "my-app",
		Topics: []channels.Topic{
			{ID: "t1", ChannelID: "g1", Title: "API review", Status: channels.TopicOpen, UpdatedAt: now},
			{ID: "t-done", ChannelID: "g1", Title: "Closed", Status: channels.TopicResolved, UpdatedAt: now},
		},
	}
	var uploadedName string
	var uploadedLen int

	var lines []string
	for i := 1; i <= 250; i++ {
		lines = append(lines, fmt.Sprintf("line %d content", i))
	}
	longText := []byte(strings.Join(lines, "\n"))
	smallPNG := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3}
	largePNG := bytes.Repeat([]byte{1, 2, 3, 4}, (660<<10)/4)

	server, _ := newBridgeWithIPC(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsGet:
			return group, nil
		case protocol.MethodChannelsWorkspaceGet:
			return map[string]any{
				"workspace": map[string]any{
					"Goal":    "Ship feature",
					"Mode":    "normal",
					"Running": 1,
					"Tools":   7,
					"Tokens":  1234,
					"Millis":  5000,
					"Notes": []map[string]string{
						{"Kind": "待决"},
						{"Kind": "阻塞"},
						{"Kind": "已处理"},
					},
				},
			}, nil
		case protocol.MethodChannelsArtifacts:
			return []channels.Artifact{
				{ID: 10, Message: 101, Version: 2, Size: len(longText), Author: "Builder", Name: "report.md", Kind: "file", Mime: "text/plain; charset=utf-8", Description: "Summary"},
			}, nil
		case protocol.MethodChannelsReadArtifact:
			var p struct {
				ID int64 `json:"id"`
			}
			_ = json.Unmarshal(params, &p)
			switch p.ID {
			case 10:
				return map[string]any{
					"artifact": channels.Artifact{ID: 10, Name: "report.md", Size: len(longText), Mime: "text/plain; charset=utf-8"},
					"data":     longText,
				}, nil
			case 11:
				return map[string]any{
					"artifact": channels.Artifact{ID: 11, Name: "shot.png", Size: len(smallPNG), Mime: "image/png"},
					"data":     smallPNG,
				}, nil
			case 12:
				return map[string]any{
					"artifact": channels.Artifact{ID: 12, Name: "huge.png", Size: len(largePNG), Mime: "image/png"},
					"data":     largePNG,
				}, nil
			default:
				return map[string]any{
					"artifact": channels.Artifact{ID: 13, Name: "blob.bin", Size: 4, Mime: "application/octet-stream"},
					"data":     []byte{0, 1, 2, 3},
				}, nil
			}
		case protocol.MethodChannelsPublishFile:
			var p struct {
				Name string `json:"name"`
				Data []byte `json:"data"`
			}
			_ = json.Unmarshal(params, &p)
			uploadedName = p.Name
			uploadedLen = len(p.Data)
			return map[string]bool{"ok": true}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeInternal, "unexpected %s", method)
		}
	})

	// List decodes PascalCase Artifact fields & workspace stats.
	recList := request(server, http.MethodGet, "/v1/workspace/artifacts?group_id=g1&topic_id=t1", "", workspaceAuth)
	if recList.Code != http.StatusOK {
		t.Fatalf("artifacts status=%d body=%s", recList.Code, recList.Body.String())
	}
	var listRes WorkspaceArtifactsResponse
	_ = json.Unmarshal(recList.Body.Bytes(), &listRes)
	if len(listRes.Artifacts) != 1 || listRes.Artifacts[0].ID != 10 || listRes.Artifacts[0].Version != 2 || listRes.Stats.PendingNotes != 2 {
		t.Fatalf("unexpected artifacts response: %+v", listRes)
	}

	// Read text artifact paginates at 200 lines.
	recText := request(server, http.MethodGet, "/v1/workspace/artifact/read?group_id=g1&topic_id=t1&id=10&version=2&offset=1", "", workspaceAuth)
	if recText.Code != http.StatusOK {
		t.Fatalf("read text status=%d body=%s", recText.Code, recText.Body.String())
	}
	var textPreview FilePreview
	_ = json.Unmarshal(recText.Body.Bytes(), &textPreview)
	if textPreview.Kind != "text" || textPreview.StartLine != 1 || textPreview.EndLine != 200 || textPreview.NextOffset != 201 || !textPreview.HasMore {
		t.Fatalf("unexpected text preview: %+v", textPreview)
	}

	// Small image inline; large image falls back to binary.
	recImg := request(server, http.MethodGet, "/v1/workspace/artifact/read?group_id=g1&topic_id=t1&id=11", "", workspaceAuth)
	var imgPreview FilePreview
	_ = json.Unmarshal(recImg.Body.Bytes(), &imgPreview)
	if imgPreview.Kind != "image" || imgPreview.Data == "" {
		t.Fatalf("expected inline image preview, got %+v", imgPreview)
	}
	recLargeImg := request(server, http.MethodGet, "/v1/workspace/artifact/read?group_id=g1&topic_id=t1&id=12", "", workspaceAuth)
	var largePreview FilePreview
	_ = json.Unmarshal(recLargeImg.Body.Bytes(), &largePreview)
	if largePreview.Kind != "binary" || !largePreview.Truncated {
		t.Fatalf("expected large image binary fallback, got %+v", largePreview)
	}

	// Upload valid file, reject bad name, >700 KiB, resolved topic, and disabled shared files.
	goodPayload := base64.StdEncoding.EncodeToString([]byte("hello artifact"))
	recUp := request(server, http.MethodPost, "/v1/workspace/artifact/upload", `{"group_id":"g1","topic_id":"t1","name":"notes.txt","data":"`+goodPayload+`"}`, workspaceAuth)
	if recUp.Code != http.StatusOK || uploadedName != "notes.txt" || uploadedLen != 14 {
		t.Fatalf("upload failed: code=%d name=%q len=%d body=%s", recUp.Code, uploadedName, uploadedLen, recUp.Body.String())
	}
	if rec := request(server, http.MethodPost, "/v1/workspace/artifact/upload", `{"group_id":"g1","topic_id":"t1","name":"../escape.txt","data":"`+goodPayload+`"}`, workspaceAuth); rec.Code != http.StatusBadRequest {
		t.Fatalf("path traversal name expected 400, got %d", rec.Code)
	}
	tooBig := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("z"), maxArtifactUploadBytes+1))
	if rec := request(server, http.MethodPost, "/v1/workspace/artifact/upload", `{"group_id":"g1","topic_id":"t1","name":"big.bin","data":"`+tooBig+`"}`, workspaceAuth); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized upload expected 413, got %d", rec.Code)
	}
	if rec := request(server, http.MethodPost, "/v1/workspace/artifact/upload", `{"group_id":"g1","topic_id":"t-done","name":"notes.txt","data":"`+goodPayload+`"}`, workspaceAuth); rec.Code != http.StatusBadRequest {
		t.Fatalf("resolved topic upload expected 400, got %d", rec.Code)
	}
	group.Collaboration.DisableSharedFiles = true
	if rec := request(server, http.MethodPost, "/v1/workspace/artifact/upload", `{"group_id":"g1","topic_id":"t1","name":"notes.txt","data":"`+goodPayload+`"}`, workspaceAuth); rec.Code != http.StatusForbidden {
		t.Fatalf("disabled shared files upload expected 403, got %d", rec.Code)
	}
}

func TestWorkspaceSnapshotsAndReadOnlyDiff(t *testing.T) {
	now := time.Unix(1700000000, 0)
	group := channels.Channel{
		ID:         "g1",
		Kind:       channels.ChannelGroup,
		Name:       "Team Alpha",
		ProjectKey: "my-app",
		Members: []channels.Member{
			{ID: "m1", ChannelID: "g1", Handle: "bot-dev", DisplayName: "Builder", Enabled: true},
		},
		Topics: []channels.Topic{
			{ID: "t1", ChannelID: "g1", Title: "API review", Status: channels.TopicOpen, UpdatedAt: now},
		},
	}
	patch := "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1,2 +1,3 @@\n package main\n-old\n+new\n+extra\n"
	bigPatch := "diff --git a/big.txt b/big.txt\n--- a/big.txt\n+++ b/big.txt\n@@ -1,1 +1,1 @@\n" + strings.Repeat("+abcdef0123456789\n", 50000)

	server, _ := newBridgeWithIPC(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsGet:
			return group, nil
		case protocol.MethodChannelsSnapshotList:
			return map[string]any{
				"snapshots": []channels.TurnSnapshot{
					{MessageID: 10, ChannelID: "g1", TopicID: "t1", MemberID: "m1", WorkDir: "/workspace/my-app", BeforeTree: "111122223333", AfterTree: "aaaabbbbcccc", CreatedAt: now},
					{MessageID: 20, ChannelID: "g1", TopicID: "t1", MemberID: "m1", WorkDir: "/workspace/my-app", BeforeTree: "ddddeeeeffff", AfterTree: "999988887777", CreatedAt: now},
				},
			}, nil
		case protocol.MethodChannelsSnapshotDiff:
			var p struct {
				MessageID int64 `json:"message_id"`
			}
			_ = json.Unmarshal(params, &p)
			if p.MessageID == 20 {
				return map[string]any{"message_id": 20, "patch": bigPatch}, nil
			}
			return map[string]any{"message_id": 10, "patch": patch}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeInternal, "unexpected %s", method)
		}
	})

	// List sorted descending with member labels and short hashes.
	recList := request(server, http.MethodGet, "/v1/workspace/snapshots?group_id=g1&topic_id=t1", "", workspaceAuth)
	if recList.Code != http.StatusOK {
		t.Fatalf("snapshots status=%d body=%s", recList.Code, recList.Body.String())
	}
	var listRes SnapshotListResponse
	_ = json.Unmarshal(recList.Body.Bytes(), &listRes)
	if len(listRes.Snapshots) != 2 || listRes.Snapshots[0].MessageID != 20 || listRes.Snapshots[0].MemberName != "Builder" || listRes.Snapshots[0].BeforeShort != "ddddeeee" {
		t.Fatalf("unexpected snapshots: %+v", listRes.Snapshots)
	}

	// Cross-topic message_id rejected with 404.
	recCross := request(server, http.MethodGet, "/v1/workspace/snapshot/diff?group_id=g1&topic_id=t1&message_id=999", "", workspaceAuth)
	if recCross.Code != http.StatusNotFound {
		t.Fatalf("cross-topic diff expected 404, got %d", recCross.Code)
	}

	// Stats computed accurately.
	recDiff := request(server, http.MethodGet, "/v1/workspace/snapshot/diff?group_id=g1&topic_id=t1&message_id=10", "", workspaceAuth)
	if recDiff.Code != http.StatusOK {
		t.Fatalf("diff status=%d body=%s", recDiff.Code, recDiff.Body.String())
	}
	var diffRes SnapshotDiffResponse
	_ = json.Unmarshal(recDiff.Body.Bytes(), &diffRes)
	if diffRes.FilesChanged != 1 || diffRes.Additions != 2 || diffRes.Deletions != 1 || diffRes.Truncated {
		t.Fatalf("unexpected diff stats: %+v", diffRes)
	}

	// Large diff truncated cleanly under 1 MiB.
	recBig := request(server, http.MethodGet, "/v1/workspace/snapshot/diff?group_id=g1&topic_id=t1&message_id=20&to_current=1", "", workspaceAuth)
	if recBig.Code != http.StatusOK {
		t.Fatalf("big diff status=%d body=%s", recBig.Code, recBig.Body.String())
	}
	if len(recBig.Body.Bytes()) > maxWorkspaceResponseBytes {
		t.Fatalf("big diff exceeded limit: %d bytes", len(recBig.Body.Bytes()))
	}
	var bigRes SnapshotDiffResponse
	_ = json.Unmarshal(recBig.Body.Bytes(), &bigRes)
	if !bigRes.Truncated || !bigRes.ToCurrent || bigRes.Additions != 50000 || bigRes.TotalBytes != len(bigPatch) {
		t.Fatalf("unexpected big diff response: trunc=%v toCur=%v add=%d total=%d", bigRes.Truncated, bigRes.ToCurrent, bigRes.Additions, bigRes.TotalBytes)
	}

	// Revert route MUST NOT be exposed.
	recRev := request(server, http.MethodPost, "/v1/workspace/snapshot/revert", `{"group_id":"g1","topic_id":"t1","message_id":10}`, workspaceAuth)
	if recRev.Code != http.StatusNotFound {
		t.Fatalf("revert route must remain 404, got %d", recRev.Code)
	}
}
