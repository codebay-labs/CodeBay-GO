package chatbridge

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/verifyapi"
)

func workspaceAuth(r *http.Request) {
	r.Header.Set("Authorization", "Bearer "+testToken)
}

func TestGroupManagementLifecycleAndPreservation(t *testing.T) {
	validPhoto := makeValidAvatarPhoto(t)
	var updatedChannel channels.Channel
	var createdChannel channels.Channel
	var deletedID string

	now := time.Unix(1700000000, 0)
	group := channels.Channel{
		ID:            "g1",
		Kind:          channels.ChannelGroup,
		Name:          "Team Alpha",
		Avatar:        "group:3",
		ProjectKey:    "my-app",
		Pinned:        false,
		HiddenInAll:   false,
		LeadMemberID:  "m1",
		MaxAutoHops:   6,
		IsolationMode: channels.IsolationAuto,
		Description:   "Legacy instructions",
		Collaboration: channels.Collaboration{
			Mode:                  "normal",
			Developer:             "m1",
			Builder:               "m2",
			Investigator:          "m1",
			RoutesCustomized:      true,
			Routes:                []channels.TaskRoute{{Key: "dev", Name: "Dev Task", MemberID: "m1"}},
			DisableSharedFiles:    true,
			DisableQuotaFailover:  true,
			QuotaFallbackMemberID: "m2",
		},
		Members: []channels.Member{
			{ID: "m1", ChannelID: "g1", Handle: "bot-aaa111", DisplayName: "Builder", AgentKind: "claudeCode", Model: "sonnet", WorkDir: "/workspace/my-app", Enabled: true},
			{ID: "m2", ChannelID: "g1", Handle: "bot-bbb222", DisplayName: "Verifier", AgentKind: "claudeCode", Model: "sonnet", WorkDir: "/workspace/my-app", Enabled: true},
		},
		Topics: []channels.Topic{
			{ID: "t-main", ChannelID: "g1", Title: "Main", Kind: channels.TopicGeneral, Status: channels.TopicOpen, IsMain: true, CreatedAt: now, UpdatedAt: now},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	dm := channels.Channel{
		ID:          "dm1",
		Kind:        channels.ChannelDM,
		DMProfileID: "prof-1",
		Name:        "Bot One",
		Pinned:      false,
		Collaboration: channels.Collaboration{
			Mode: "direct",
		},
		Members: []channels.Member{
			{ID: "dm-m1", ChannelID: "dm1", Handle: "bot-ccc333", DisplayName: "Bot One", AgentKind: "claudeCode", WorkDir: "/workspace/my-app", Enabled: true},
		},
		Topics: []channels.Topic{
			{ID: "dm-t1", ChannelID: "dm1", Title: "Main", IsMain: true, Status: channels.TopicOpen},
		},
	}

	server, _ := newBridgeWithIPC(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsGet:
			var p struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(params, &p)
			switch p.ID {
			case "g1":
				return group, nil
			case "dm1":
				return dm, nil
			default:
				return nil, protocol.Errorf(protocol.CodeNotFound, "not found")
			}
		case protocol.MethodChannelsList:
			return []map[string]any{
				{"id": "g1", "kind": "group", "name": "Team Alpha", "members": []map[string]any{{"id": "m1", "avatar": "portrait:2"}}},
			}, nil
		case protocol.MethodProjectsList:
			return map[string]any{
				"projects": []map[string]any{
					{"id": "p1", "name": "my-app", "path": "/workspace/my-app"},
					{"id": "p2", "name": "backend/api", "path": "/workspace/api"},
					{"id": "p3", "name": "my-app", "path": "/workspace/my-app-2"},
				},
			}, nil
		case protocol.MethodChannelsCreate:
			if err := json.Unmarshal(params, &createdChannel); err != nil {
				return nil, err
			}
			createdChannel.ID = "g-new"
			return createdChannel, nil
		case protocol.MethodChannelsUpdate:
			if err := json.Unmarshal(params, &updatedChannel); err != nil {
				return nil, err
			}
			if updatedChannel.ID == "g1" {
				group = updatedChannel
			} else if updatedChannel.ID == "dm1" {
				dm = updatedChannel
			}
			return updatedChannel, nil
		case protocol.MethodChannelsDelete:
			var p struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(params, &p)
			deletedID = p.ID
			return map[string]bool{"ok": true}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeInternal, "unexpected method %s", method)
		}
	})

	// Detail returns effective instructions, projects (deduped), and member avatars.
	rec := request(server, http.MethodGet, "/v1/groups/detail?group_id=g1", "", workspaceAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/groups/detail status=%d body=%s", rec.Code, rec.Body.String())
	}
	var detail GroupDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.Instructions != "Legacy instructions" || len(detail.Projects) != 2 || detail.MaxAutoHops != 6 || detail.IsolationMode != "auto" {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	if len(detail.Members) != 2 || detail.Members[0].Avatar != "portrait:2" {
		t.Fatalf("expected member avatar from mobile list, got %+v", detail.Members)
	}

	// Create validates avatar, hops, and 1 MiB body limit.
	badAvatar := request(server, http.MethodPost, "/v1/groups/create", `{"name":"G2","project_key":"my-app","avatar":"`+makeOversizedAvatarPhoto(t)+`"}`, workspaceAuth)
	if badAvatar.Code != http.StatusBadRequest {
		t.Fatalf("oversized avatar expected 400, got %d body=%s", badAvatar.Code, badAvatar.Body.String())
	}
	badHops := request(server, http.MethodPost, "/v1/groups/create", `{"name":"G2","project_key":"my-app","max_auto_hops":21}`, workspaceAuth)
	if badHops.Code != http.StatusBadRequest {
		t.Fatalf("invalid hops expected 400, got %d", badHops.Code)
	}
	tooLargeBody := `{"name":"G2","project_key":"my-app","instructions":"` + strings.Repeat("x", (1<<20)+64) + `"}`
	recLarge := request(server, http.MethodPost, "/v1/groups/create", tooLargeBody, workspaceAuth)
	if recLarge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body expected 413, got %d", recLarge.Code)
	}

	createBody, _ := json.Marshal(map[string]any{
		"name":           "Backend Team",
		"project_key":    "backend/api",
		"avatar":         validPhoto,
		"pinned":         true,
		"max_auto_hops":  8,
		"isolation_mode": "worktree",
		"collab_mode":    "once",
		"instructions":   "Run targeted tests first.",
	})
	recCreate := request(server, http.MethodPost, "/v1/groups/create", string(createBody), workspaceAuth)
	if recCreate.Code != http.StatusOK {
		t.Fatalf("POST /v1/groups/create status=%d body=%s", recCreate.Code, recCreate.Body.String())
	}
	if createdChannel.Kind != channels.ChannelGroup || createdChannel.MaxAutoHops != 8 || createdChannel.IsolationMode != channels.IsolationWorktree || createdChannel.Collaboration.Mode != "once" {
		t.Fatalf("unexpected createdChannel: %+v", createdChannel)
	}

	// Update preserves routes, capability flags, quota fields, and rejects invalid lead.
	recBadLead := request(server, http.MethodPost, "/v1/groups/update", `{"group_id":"g1","lead_member_id":"missing"}`, workspaceAuth)
	if recBadLead.Code != http.StatusBadRequest {
		t.Fatalf("invalid lead expected 400, got %d", recBadLead.Code)
	}
	recUpd := request(server, http.MethodPost, "/v1/groups/update", `{"group_id":"g1","name":"Team Alpha Renamed","pinned":true,"instructions":""}`, workspaceAuth)
	if recUpd.Code != http.StatusOK {
		t.Fatalf("POST /v1/groups/update status=%d body=%s", recUpd.Code, recUpd.Body.String())
	}
	if !updatedChannel.Collaboration.DisableSharedFiles || !updatedChannel.Collaboration.DisableQuotaFailover ||
		!updatedChannel.Collaboration.RoutesCustomized || len(updatedChannel.Collaboration.Routes) != 1 ||
		updatedChannel.Collaboration.QuotaFallbackMemberID != "m2" || updatedChannel.LeadMemberID != "m1" {
		t.Fatalf("update wiped existing channel fields: %+v", updatedChannel)
	}
	if updatedChannel.Description != "" || updatedChannel.Collaboration.Instructions != "" {
		t.Fatalf("clearing instructions should clear legacy description too: desc=%q inst=%q", updatedChannel.Description, updatedChannel.Collaboration.Instructions)
	}

	// DM update allows ONLY pinned and preserves dm_profile_id.
	recDmBad := request(server, http.MethodPost, "/v1/groups/update", `{"group_id":"dm1","name":"Renamed"}`, workspaceAuth)
	if recDmBad.Code != http.StatusBadRequest {
		t.Fatalf("DM rename expected 400, got %d", recDmBad.Code)
	}
	recDmPin := request(server, http.MethodPost, "/v1/groups/update", `{"group_id":"dm1","pinned":true}`, workspaceAuth)
	if recDmPin.Code != http.StatusOK {
		t.Fatalf("DM pin expected 200, got %d body=%s", recDmPin.Code, recDmPin.Body.String())
	}
	if !updatedChannel.Pinned || updatedChannel.DMProfileID != "prof-1" {
		t.Fatalf("DM pin did not preserve dm_profile_id: %+v", updatedChannel)
	}

	// Delete group & DM.
	recDel := request(server, http.MethodPost, "/v1/groups/delete", `{"group_id":"dm1"}`, workspaceAuth)
	if recDel.Code != http.StatusOK || deletedID != "dm1" {
		t.Fatalf("delete dm failed: code=%d deleted=%q body=%s", recDel.Code, deletedID, recDel.Body.String())
	}
}

func TestTopicManagementAndVerify(t *testing.T) {
	now := time.Unix(1700000000, 0)
	var lastTopicCreate map[string]string
	var lastTopicUpdate channels.Topic
	var lastClear map[string]any
	var deletedTopicID string
	verifyMode := "pass"

	group := channels.Channel{
		ID:         "g1",
		Kind:       channels.ChannelGroup,
		Name:       "Team Alpha",
		ProjectKey: "my-app",
		Members: []channels.Member{
			{ID: "m1", ChannelID: "g1", Handle: "bot-aaa111", DisplayName: "Builder", AgentKind: "claudeCode", Kind: channels.MemberExec, Remote: "", WorkDir: "/workspace/my-app", Enabled: true},
		},
		Topics: []channels.Topic{
			{
				ID:            "t-main",
				ChannelID:     "g1",
				Title:         "Main",
				Kind:          channels.TopicGeneral,
				Status:        channels.TopicOpen,
				IsMain:        true,
				VerifyCommand: "go test ./...",
				VerifyRemote:  "",
				CreatedAt:     now,
				UpdatedAt:     now,
			},
			{
				ID:               "t-sub",
				ChannelID:        "g1",
				Title:            "API review",
				Kind:             channels.TopicFeature,
				Status:           channels.TopicResolved,
				IsMain:           false,
				ParentMsgID:      12,
				Description:      "Desktop description",
				DoneMeans:        "All checks pass",
				VerifyCommand:    "go test ./pkg",
				VerifyRemote:     "",
				VerifyWorkDir:    "/workspace/api",
				IsolationMode:    channels.IsolationWorktree,
				WorkDirOverrides: map[string]string{"m1": "/workspace/api"},
				Verify:           channels.Verify{State: channels.VerifyPass, ExitCode: 0, Output: "ok", At: now},
				CreatedAt:        now,
				UpdatedAt:        now,
			},
			{
				ID:            "t-remote",
				ChannelID:     "g1",
				Title:         "Remote check",
				Kind:          channels.TopicBug,
				Status:        channels.TopicOpen,
				VerifyCommand: "go test ./...",
				VerifyRemote:  "dev-server",
			},
			{
				ID:        "t-nocmd",
				ChannelID: "g1",
				Title:     "No cmd",
				Kind:      channels.TopicInvestigate,
				Status:    channels.TopicOpen,
			},
		},
	}

	server, fake := newBridgeWithIPC(t, func(method string, params json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsGet:
			return group, nil
		case protocol.MethodChannelsTopicCreate:
			_ = json.Unmarshal(params, &lastTopicCreate)
			return map[string]any{
				"id":         "t-created",
				"channel_id": lastTopicCreate["channel_id"],
				"title":      lastTopicCreate["title"],
				"kind":       lastTopicCreate["kind"],
				"done_means": lastTopicCreate["done_means"],
				"status":     "open",
			}, nil
		case protocol.MethodChannelsTopicUpdate:
			if err := json.Unmarshal(params, &lastTopicUpdate); err != nil {
				return nil, err
			}
			return lastTopicUpdate, nil
		case protocol.MethodChannelsTopicClear:
			_ = json.Unmarshal(params, &lastClear)
			if b, _ := lastClear["backup"].(bool); b {
				return map[string]any{"ok": true, "archive": map[string]string{"id": "arc-1", "title": "Backup 1"}}, nil
			}
			return map[string]bool{"ok": true}, nil
		case protocol.MethodChannelsTopicDelete:
			var p struct {
				TopicID string `json:"topic_id"`
			}
			_ = json.Unmarshal(params, &p)
			deletedTopicID = p.TopicID
			return map[string]string{"channel_id": "g1"}, nil
		case protocol.MethodVerifyRun:
			var p verifyapi.Params
			_ = json.Unmarshal(params, &p)
			if p.Cwd == "" {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "cwd required")
			}
			switch verifyMode {
			case "pass":
				return verifyapi.Result{ExitCode: 0, Output: "PASS", DurationMs: 42}, nil
			case "fail":
				return verifyapi.Result{ExitCode: 1, Output: "FAIL", DurationMs: 55}, nil
			default:
				return verifyapi.Result{ExitCode: -1, Output: "timeout", TimedOut: true, DurationMs: 15000}, nil
			}
		default:
			return nil, protocol.Errorf(protocol.CodeInternal, "unexpected %s", method)
		}
	})

	// Legacy create without kind/done_means stays compatible.
	recLegacy := request(server, http.MethodPost, "/v1/topics", `{"group_id":"g1","title":"Legacy Topic"}`, workspaceAuth)
	if recLegacy.Code != http.StatusOK {
		t.Fatalf("legacy create status=%d body=%s", recLegacy.Code, recLegacy.Body.String())
	}

	// Extended create passes kind & done_means.
	recExt := request(server, http.MethodPost, "/v1/topics", `{"group_id":"g1","title":"Bug fix","kind":"bug","done_means":"Unit test green"}`, workspaceAuth)
	if recExt.Code != http.StatusOK {
		t.Fatalf("extended create status=%d body=%s", recExt.Code, recExt.Body.String())
	}
	if lastTopicCreate["kind"] != "bug" || lastTopicCreate["done_means"] != "Unit test green" {
		t.Fatalf("unexpected topic create params: %#v", lastTopicCreate)
	}

	// Topic detail reports can_verify & disabled reasons.
	recDet := request(server, http.MethodGet, "/v1/topics/detail?group_id=g1&topic_id=t-sub", "", workspaceAuth)
	if recDet.Code != http.StatusOK {
		t.Fatalf("detail status=%d body=%s", recDet.Code, recDet.Body.String())
	}
	var det TopicDetail
	_ = json.Unmarshal(recDet.Body.Bytes(), &det)
	if !det.CanVerify || det.VerifyCommand != "go test ./pkg" || det.Status != "resolved" {
		t.Fatalf("unexpected detail: %+v", det)
	}
	recRemoteDet := request(server, http.MethodGet, "/v1/topics/detail?group_id=g1&topic_id=t-remote", "", workspaceAuth)
	var detRemote TopicDetail
	_ = json.Unmarshal(recRemoteDet.Body.Bytes(), &detRemote)
	if detRemote.CanVerify || detRemote.VerifyDisabledReason != "remote_desktop_only" {
		t.Fatalf("unexpected remote detail: %+v", detRemote)
	}
	recNoCmdDet := request(server, http.MethodGet, "/v1/topics/detail?group_id=g1&topic_id=t-nocmd", "", workspaceAuth)
	var detNoCmd TopicDetail
	_ = json.Unmarshal(recNoCmdDet.Body.Bytes(), &detNoCmd)
	if detNoCmd.CanVerify || detNoCmd.VerifyDisabledReason != "no_command" {
		t.Fatalf("unexpected no-cmd detail: %+v", detNoCmd)
	}

	// Update topic preserves desktop-owned verify, status, description, isolation, overrides, parent_msg_id.
	recUpd := request(server, http.MethodPost, "/v1/topics/update", `{"group_id":"g1","topic_id":"t-sub","title":"API review v2","kind":"investigate","read_only":true}`, workspaceAuth)
	if recUpd.Code != http.StatusOK {
		t.Fatalf("update status=%d body=%s", recUpd.Code, recUpd.Body.String())
	}
	if lastTopicUpdate.Title != "API review v2" || lastTopicUpdate.Kind != channels.TopicInvestigate || lastTopicUpdate.ExecMode != "read_only" ||
		lastTopicUpdate.VerifyCommand != "go test ./pkg" || lastTopicUpdate.VerifyWorkDir != "/workspace/api" ||
		lastTopicUpdate.Status != channels.TopicResolved || lastTopicUpdate.Description != "Desktop description" ||
		lastTopicUpdate.ParentMsgID != 12 || lastTopicUpdate.WorkDirOverrides["m1"] != "/workspace/api" {
		t.Fatalf("update wiped fields: %+v", lastTopicUpdate)
	}

	// Clear plain & archive backup.
	recClear := request(server, http.MethodPost, "/v1/topics/clear", `{"group_id":"g1","topic_id":"t-sub"}`, workspaceAuth)
	if recClear.Code != http.StatusOK {
		t.Fatalf("clear status=%d", recClear.Code)
	}
	recArc := request(server, http.MethodPost, "/v1/topics/clear", `{"group_id":"g1","topic_id":"t-sub","backup":true,"title":"Backup 1"}`, workspaceAuth)
	if recArc.Code != http.StatusOK {
		t.Fatalf("archive clear status=%d", recArc.Code)
	}
	var clearRes TopicClearResult
	_ = json.Unmarshal(recArc.Body.Bytes(), &clearRes)
	if !clearRes.OK || clearRes.ArchiveID != "arc-1" {
		t.Fatalf("unexpected clearRes: %+v", clearRes)
	}

	// Delete rejects main topic, deletes sub topic.
	recDelMain := request(server, http.MethodPost, "/v1/topics/delete", `{"group_id":"g1","topic_id":"t-main"}`, workspaceAuth)
	if recDelMain.Code != http.StatusBadRequest {
		t.Fatalf("main topic delete expected 400, got %d", recDelMain.Code)
	}
	recDelSub := request(server, http.MethodPost, "/v1/topics/delete", `{"group_id":"g1","topic_id":"t-sub"}`, workspaceAuth)
	if recDelSub.Code != http.StatusOK || deletedTopicID != "t-sub" {
		t.Fatalf("sub topic delete failed: code=%d id=%q", recDelSub.Code, deletedTopicID)
	}

	// Verify pass / fail / timeout / remote rejected / no command rejected.
	if rec := request(server, http.MethodPost, "/v1/topics/verify", `{"group_id":"g1","topic_id":"t-nocmd"}`, workspaceAuth); rec.Code != http.StatusBadRequest {
		t.Fatalf("no cmd verify expected 400, got %d", rec.Code)
	}
	if rec := request(server, http.MethodPost, "/v1/topics/verify", `{"group_id":"g1","topic_id":"t-remote"}`, workspaceAuth); rec.Code != http.StatusBadRequest {
		t.Fatalf("remote verify expected 400, got %d", rec.Code)
	}
	verifyMode = "pass"
	recPass := request(server, http.MethodPost, "/v1/topics/verify", `{"group_id":"g1","topic_id":"t-main"}`, workspaceAuth)
	if recPass.Code != http.StatusOK {
		t.Fatalf("pass verify status=%d body=%s", recPass.Code, recPass.Body.String())
	}
	var passRes TopicVerifyResult
	_ = json.Unmarshal(recPass.Body.Bytes(), &passRes)
	if passRes.State != "pass" || passRes.Cwd != "/workspace/my-app" {
		t.Fatalf("unexpected passRes: %+v", passRes)
	}
	verifyMode = "fail"
	recFail := request(server, http.MethodPost, "/v1/topics/verify", `{"group_id":"g1","topic_id":"t-sub"}`, workspaceAuth)
	var failRes TopicVerifyResult
	_ = json.Unmarshal(recFail.Body.Bytes(), &failRes)
	if failRes.State != "fail" || failRes.ExitCode != 1 {
		t.Fatalf("unexpected failRes: %+v", failRes)
	}
	verifyMode = "timeout"
	recTimeout := request(server, http.MethodPost, "/v1/topics/verify", `{"group_id":"g1","topic_id":"t-sub"}`, workspaceAuth)
	var timeoutRes TopicVerifyResult
	_ = json.Unmarshal(recTimeout.Body.Bytes(), &timeoutRes)
	if timeoutRes.State != "error" || !timeoutRes.TimedOut {
		t.Fatalf("unexpected timeoutRes: %+v", timeoutRes)
	}
	if fake.Count(protocol.MethodVerifyRun) != 3 {
		t.Fatalf("expected 3 verify.run calls, got %d", fake.Count(protocol.MethodVerifyRun))
	}
}
