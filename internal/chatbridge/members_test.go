package chatbridge

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func makeValidAvatarPhoto(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 160, 160))
	for y := 0; y < 160; y++ {
		for x := 0; x < 160; x++ {
			img.Set(x, y, color.RGBA{R: 51, G: 112, B: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 70}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return "photo:" + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func makeOversizedAvatarPhoto(t *testing.T) string {
	t.Helper()
	return "photo:" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("a"), 130<<10))
}

func TestMemberRoutesLifecycleAndGuards(t *testing.T) {
	validPhoto := makeValidAvatarPhoto(t)
	var lastAdd map[string]any
	var lastUpdate map[string]any
	var lastDelete map[string]any
	var lastEnabled map[string]any
	var lastReset map[string]any
	var copyCallCount int

	group := map[string]any{
		"id":   "g1",
		"kind": "group",
		"name": "Team",
		"topics": []map[string]any{
			{"id": "t-main", "title": "Main", "is_main": true, "status": "open"},
			{"id": "t-sub", "title": "Sub", "is_main": false, "status": "open"},
		},
		"members": []map[string]any{
			{
				"id":                "m1",
				"channel_id":        "g1",
				"handle":            "bot-aaa111",
				"display_name":      "Builder",
				"agent_kind":        "claudeCode",
				"model":             "sonnet",
				"kind":              "exec",
				"role_kind":         "dev",
				"work_dir":          "/workspace/my-app",
				"profile_id":        "prof-1",
				"profile_overrides": map[string]bool{"model": true},
				"skill_mode":        "manual",
				"skills":            []string{"go-test"},
				"enabled":           true,
				"config_version":    3,
			},
		},
	}
	targetGroup := map[string]any{
		"id":      "g2",
		"kind":    "group",
		"name":    "Review",
		"topics":  []map[string]any{{"id": "t-g2", "title": "Main", "is_main": true, "status": "open"}},
		"members": []map[string]any{},
	}
	dmChannel := map[string]any{
		"id":            "dm1",
		"kind":          "dm",
		"dm_profile_id": "prof-1",
		"name":          "Builder",
		"topics":        []map[string]any{{"id": "t-dm1", "title": "DM", "is_main": true, "status": "open"}},
		"members": []map[string]any{
			{
				"id":           "m-dm1",
				"channel_id":   "dm1",
				"handle":       "bot-aaa111",
				"display_name": "Builder",
				"agent_kind":   "claudeCode",
				"work_dir":     "/workspace/my-app",
				"profile_id":   "prof-1",
				"enabled":      true,
			},
		},
	}
	profile := map[string]any{
		"id":         "prof-1",
		"handle":     "bot-aaa111",
		"name":       "Builder",
		"avatar":     "portrait:2",
		"agent_kind": "claudeCode",
		"work_dir":   "/workspace/my-app",
		"kind":       "exec",
	}

	server, _ := newBridgeWithIPC(t, func(method string, raw json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsList:
			var p map[string]any
			_ = json.Unmarshal(raw, &p)
			if p["mobile"] == true {
				return []map[string]any{
					{
						"id":   "g1",
						"kind": "group",
						"name": "Team",
						"members": []map[string]any{
							{"id": "m1", "avatar": "portrait:5", "handle": "bot-aaa111", "display_name": "Builder"},
						},
					},
				}, nil
			}
			return []map[string]any{group, targetGroup, dmChannel}, nil
		case protocol.MethodChannelsGet:
			var p struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(raw, &p)
			switch p.ID {
			case "g1":
				return group, nil
			case "g2":
				return targetGroup, nil
			case "dm1":
				return dmChannel, nil
			default:
				return nil, protocol.Errorf(protocol.CodeNotFound, "not found")
			}
		case protocol.MethodChannelsProfilesList:
			return []map[string]any{profile}, nil
		case protocol.MethodChannelsMemberAdd:
			var p map[string]any
			_ = json.Unmarshal(raw, &p)
			lastAdd = p
			if p["channel_id"] == "g2" {
				copyCallCount++
			}
			out := map[string]any{
				"id":           "m-new",
				"channel_id":   p["channel_id"],
				"handle":       "bot-gen999",
				"display_name": p["display_name"],
				"avatar":       p["avatar"],
				"agent_kind":   p["agent_kind"],
				"work_dir":     p["work_dir"],
				"profile_id":   p["profile_id"],
				"enabled":      true,
			}
			return out, nil
		case protocol.MethodChannelsMemberUpdate:
			var p map[string]any
			_ = json.Unmarshal(raw, &p)
			lastUpdate = p
			return map[string]any{
				"member": map[string]any{
					"id":           p["id"],
					"channel_id":   p["channel_id"],
					"handle":       p["handle"],
					"display_name": p["display_name"],
					"avatar":       p["avatar"],
					"agent_kind":   p["agent_kind"],
					"work_dir":     p["work_dir"],
					"profile_id":   p["profile_id"],
					"enabled":      p["enabled"],
				},
				"endpoint_changed": true,
			}, nil
		case protocol.MethodChannelsMemberDelete:
			_ = json.Unmarshal(raw, &lastDelete)
			return map[string]any{"channel_id": "g1"}, nil
		case protocol.MethodChannelsMemberSetEnabled:
			_ = json.Unmarshal(raw, &lastEnabled)
			return map[string]any{"ok": true}, nil
		case protocol.MethodChannelsResetMember:
			_ = json.Unmarshal(raw, &lastReset)
			return map[string]any{"ok": true}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unexpected %s", method)
		}
	})

	// Auth and method guards.
	assertError(t, request(server, http.MethodGet, "/v1/members", "", func(r *http.Request) {
		r.Header.Del("Authorization")
	}), http.StatusUnauthorized)
	assertError(t, request(server, http.MethodPost, "/v1/members", `{}`, nil), http.StatusMethodNotAllowed)
	assertError(t, request(server, http.MethodGet, "/v1/members/add", "", nil), http.StatusMethodNotAllowed)

	// GET /v1/members merges mobile avatars.
	listRec := request(server, http.MethodGet, "/v1/members?group_id=g1", "", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/members status = %d body=%s", listRec.Code, listRec.Body.String())
	}
	var listBody struct {
		Members []MemberDetail `json:"members"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listBody); err != nil {
		t.Fatalf("decode members: %v", err)
	}
	if len(listBody.Members) != 1 || listBody.Members[0].Avatar != "portrait:5" || listBody.Members[0].Name != "Builder" {
		t.Fatalf("unexpected members: %+v", listBody.Members)
	}

	// POST /v1/members/add rejects invalid avatar and accepts 160x160 JPEG photo.
	assertError(t, request(server, http.MethodPost, "/v1/members/add",
		`{"group_id":"g1","agent_kind":"claudeCode","work_dir":"/workspace/api","avatar":"photo:not-valid"}`, nil),
		http.StatusBadRequest)
	assertError(t, request(server, http.MethodPost, "/v1/members/add",
		`{"group_id":"g1","agent_kind":"claudeCode","work_dir":"/workspace/api","avatar":"`+makeOversizedAvatarPhoto(t)+`"}`, nil),
		http.StatusBadRequest)
	assertError(t, request(server, http.MethodPost, "/v1/members/add",
		`{"group_id":"dm1","agent_kind":"claudeCode","work_dir":"/workspace/api"}`, nil),
		http.StatusBadRequest)

	addRec := request(server, http.MethodPost, "/v1/members/add",
		`{"group_id":"g1","name":"Helper","handle":"ignored-handle","agent_kind":"claudeCode","work_dir":"/workspace/api","avatar":"`+validPhoto+`"}`, nil)
	if addRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/members/add status = %d body=%s", addRec.Code, addRec.Body.String())
	}
	if h, _ := lastAdd["handle"].(string); h != "" {
		t.Fatalf("independent add must clear handle, got %q", h)
	}
	if lastAdd["avatar"] != validPhoto {
		t.Fatalf("avatar not forwarded on member add")
	}

	// POST /v1/members/add linked to profile reuses handle only if unused in target group.
	addLinkedRec := request(server, http.MethodPost, "/v1/members/add",
		`{"group_id":"g2","profile_id":"prof-1","name":"Builder","agent_kind":"claudeCode","work_dir":"/workspace/api"}`, nil)
	if addLinkedRec.Code != http.StatusOK {
		t.Fatalf("linked add status = %d body=%s", addLinkedRec.Code, addLinkedRec.Body.String())
	}
	if h, _ := lastAdd["handle"].(string); h != "bot-aaa111" {
		t.Fatalf("linked add expected profile handle bot-aaa111, got %q", h)
	}

	// POST /v1/members/update rejects changing immutable @handle.
	msg := assertError(t, request(server, http.MethodPost, "/v1/members/update",
		`{"group_id":"g1","member_id":"m1","handle":"renamed","agent_kind":"claudeCode","work_dir":"/workspace/my-app"}`, nil),
		http.StatusBadRequest)
	if msg != "handle is immutable" {
		t.Fatalf("error = %q, want handle is immutable", msg)
	}

	// POST /v1/members/update without avatar omits avatar field so daemon preserves old avatar.
	updRec := request(server, http.MethodPost, "/v1/members/update",
		`{"group_id":"g1","member_id":"m1","name":"Builder 2","agent_kind":"claudeCode","work_dir":"/workspace/my-app"}`, nil)
	if updRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/members/update status = %d body=%s", updRec.Code, updRec.Body.String())
	}
	if _, hasAvatar := lastUpdate["avatar"]; hasAvatar {
		t.Fatalf("expected avatar omitted when nil, got %v", lastUpdate["avatar"])
	}
	if lastUpdate["handle"] != "bot-aaa111" {
		t.Fatalf("expected immutable handle preserved, got %v", lastUpdate["handle"])
	}

	// POST /v1/members/copy decouples completely.
	copyCallCount = 0
	copyRec := request(server, http.MethodPost, "/v1/members/copy",
		`{"source_group_id":"g1","source_member_id":"m1","target_group_id":"g2"}`, nil)
	if copyRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/members/copy status = %d body=%s", copyRec.Code, copyRec.Body.String())
	}
	if copyCallCount != 1 {
		t.Fatalf("copyCallCount = %d, want 1", copyCallCount)
	}
	for _, field := range []string{"id", "handle", "profile_id", "session_id"} {
		if v, _ := lastAdd[field].(string); v != "" {
			t.Fatalf("copied member must clear %s, got %q", field, v)
		}
	}
	if _, hasOv := lastAdd["profile_overrides"]; hasOv && lastAdd["profile_overrides"] != nil {
		t.Fatalf("copied member must clear profile_overrides, got %v", lastAdd["profile_overrides"])
	}

	// POST /v1/members/enabled.
	enRec := request(server, http.MethodPost, "/v1/members/enabled",
		`{"group_id":"g1","member_id":"m1","enabled":false}`, nil)
	if enRec.Code != http.StatusOK || lastEnabled["enabled"] != false {
		t.Fatalf("set enabled failed: %d %v", enRec.Code, lastEnabled)
	}

	// POST /v1/members/reset (group default main topic + profile DM).
	resRec := request(server, http.MethodPost, "/v1/members/reset",
		`{"group_id":"g1","member_id":"m1"}`, nil)
	if resRec.Code != http.StatusOK || lastReset["topic_id"] != "t-main" || lastReset["member_id"] != "m1" {
		t.Fatalf("reset group member failed: %d %v", resRec.Code, lastReset)
	}
	resDMRec := request(server, http.MethodPost, "/v1/members/reset",
		`{"profile_id":"prof-1"}`, nil)
	if resDMRec.Code != http.StatusOK || lastReset["channel_id"] != "dm1" || lastReset["topic_id"] != "t-dm1" || lastReset["member_id"] != "m-dm1" {
		t.Fatalf("reset profile DM failed: %d %v", resDMRec.Code, lastReset)
	}

	// POST /v1/members/delete rejects DM channel and succeeds on group.
	assertError(t, request(server, http.MethodPost, "/v1/members/delete",
		`{"group_id":"dm1","member_id":"m-dm1"}`, nil), http.StatusBadRequest)
	delRec := request(server, http.MethodPost, "/v1/members/delete",
		`{"group_id":"g1","member_id":"m1"}`, nil)
	if delRec.Code != http.StatusOK || lastDelete["member_id"] != "m1" {
		t.Fatalf("delete member failed: %d %v", delRec.Code, lastDelete)
	}
}

func TestProfileRoutesAndDMByProfile(t *testing.T) {
	var savedProfile map[string]any
	var syncedProfile map[string]any
	var unlinkedID string
	var deletedID string
	var dupReq map[string]any
	var promoteReq map[string]any
	var dmReq map[string]any

	prof := map[string]any{
		"id":         "prof-1",
		"handle":     "bot-ppp111",
		"name":       "Planner",
		"avatar":     "portrait:3",
		"agent_kind": "codex",
		"work_dir":   "/workspace/web",
		"kind":       "design",
	}
	group := map[string]any{
		"id":   "g1",
		"kind": "group",
		"name": "Team",
		"members": []map[string]any{
			{"id": "m1", "channel_id": "g1", "handle": "bot-mmm111", "display_name": "Solo", "agent_kind": "codex", "work_dir": "/workspace/web", "enabled": true},
		},
	}

	server, _ := newBridgeWithIPC(t, func(method string, raw json.RawMessage) (any, error) {
		switch method {
		case protocol.MethodChannelsProfilesList:
			return []map[string]any{prof}, nil
		case protocol.MethodChannelsProfilesSave:
			_ = json.Unmarshal(raw, &savedProfile)
			return prof, nil
		case protocol.MethodChannelsProfilesSync:
			_ = json.Unmarshal(raw, &syncedProfile)
			return map[string]any{"profile": prof, "count": 2}, nil
		case protocol.MethodChannelsProfilesUnlinkAll:
			var p struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(raw, &p)
			unlinkedID = p.ID
			return map[string]any{"count": 2}, nil
		case protocol.MethodChannelsProfilesDelete:
			var p struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(raw, &p)
			deletedID = p.ID
			return map[string]any{"ok": true}, nil
		case protocol.MethodChannelsProfilesDuplicate:
			_ = json.Unmarshal(raw, &dupReq)
			return map[string]any{"id": "prof-2", "handle": "bot-ppp222", "name": "Planner (Copy)", "agent_kind": "codex", "kind": "design"}, nil
		case protocol.MethodChannelsProfilesPromote:
			_ = json.Unmarshal(raw, &promoteReq)
			return map[string]any{
				"profile": map[string]any{"id": "prof-3", "handle": "bot-mmm111", "name": "Solo", "agent_kind": "codex", "kind": "exec"},
				"member":  map[string]any{"id": "m1", "channel_id": "g1", "handle": "bot-mmm111", "display_name": "Solo", "agent_kind": "codex", "work_dir": "/workspace/web", "profile_id": "prof-3", "enabled": true},
			}, nil
		case protocol.MethodChannelsGet:
			return group, nil
		case protocol.MethodChannelsOpenDM:
			_ = json.Unmarshal(raw, &dmReq)
			return map[string]string{"id": "dm-prof-1"}, nil
		default:
			return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unexpected %s", method)
		}
	})

	// GET /v1/profiles.
	listRec := request(server, http.MethodGet, "/v1/profiles", "", nil)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), `"handle":"bot-ppp111"`) {
		t.Fatalf("GET /v1/profiles failed: %d %s", listRec.Code, listRec.Body.String())
	}

	// Create clears handle.
	createRec := request(server, http.MethodPost, "/v1/profiles/save",
		`{"name":"New Bot","handle":"custom-handle","agent_kind":"codex"}`, nil)
	if createRec.Code != http.StatusOK {
		t.Fatalf("create profile failed: %d %s", createRec.Code, createRec.Body.String())
	}
	if h, _ := savedProfile["handle"].(string); h != "" {
		t.Fatalf("new profile handle must be cleared, got %q", h)
	}

	// Update and sync reject handle mutation.
	if msg := assertError(t, request(server, http.MethodPost, "/v1/profiles/save",
		`{"id":"prof-1","name":"Planner","handle":"changed","agent_kind":"codex"}`, nil), http.StatusBadRequest); msg != "handle is immutable" {
		t.Fatalf("unexpected error: %q", msg)
	}
	if msg := assertError(t, request(server, http.MethodPost, "/v1/profiles/sync",
		`{"id":"prof-1","name":"Planner","handle":"changed","agent_kind":"codex"}`, nil), http.StatusBadRequest); msg != "handle is immutable" {
		t.Fatalf("unexpected error: %q", msg)
	}

	// Update keeps avatar when omitted.
	updRec := request(server, http.MethodPost, "/v1/profiles/save",
		`{"id":"prof-1","name":"Planner 2","agent_kind":"codex"}`, nil)
	if updRec.Code != http.StatusOK || savedProfile["avatar"] != "portrait:3" || savedProfile["handle"] != "bot-ppp111" {
		t.Fatalf("update profile failed: %d %v", updRec.Code, savedProfile)
	}

	// Sync returns profile + count.
	syncRec := request(server, http.MethodPost, "/v1/profiles/sync",
		`{"id":"prof-1","name":"Planner Sync","agent_kind":"codex"}`, nil)
	if syncRec.Code != http.StatusOK || syncedProfile["handle"] != "bot-ppp111" || !strings.Contains(syncRec.Body.String(), `"count":2`) {
		t.Fatalf("sync failed: %d %s", syncRec.Code, syncRec.Body.String())
	}

	// Duplicate, promote, unlink, delete.
	dupRec := request(server, http.MethodPost, "/v1/profiles/duplicate", `{"id":"prof-1","suffix":" (Copy)"}`, nil)
	if dupRec.Code != http.StatusOK || dupReq["id"] != "prof-1" {
		t.Fatalf("duplicate failed: %d %v", dupRec.Code, dupReq)
	}
	promRec := request(server, http.MethodPost, "/v1/profiles/promote", `{"group_id":"g1","member_id":"m1","name":"Solo"}`, nil)
	if promRec.Code != http.StatusOK || promoteReq["member_id"] != "m1" {
		t.Fatalf("promote failed: %d %v", promRec.Code, promoteReq)
	}
	unlinkRec := request(server, http.MethodPost, "/v1/profiles/unlink", `{"id":"prof-1"}`, nil)
	if unlinkRec.Code != http.StatusOK || unlinkedID != "prof-1" || !strings.Contains(unlinkRec.Body.String(), `"count":2`) {
		t.Fatalf("unlink failed: %d %s", unlinkRec.Code, unlinkRec.Body.String())
	}
	delRec := request(server, http.MethodPost, "/v1/profiles/delete", `{"id":"prof-1"}`, nil)
	if delRec.Code != http.StatusOK || deletedID != "prof-1" {
		t.Fatalf("delete failed: %d", delRec.Code)
	}

	// POST /v1/dm with profile_id works and rejects mixed payload.
	assertError(t, request(server, http.MethodPost, "/v1/dm",
		`{"profile_id":"prof-1","group_id":"g1","member_id":"m1"}`, nil), http.StatusBadRequest)
	dmRec := request(server, http.MethodPost, "/v1/dm", `{"profile_id":"prof-1"}`, nil)
	if dmRec.Code != http.StatusOK || dmReq["profile_id"] != "prof-1" || dmRec.Body.String() != "{\"id\":\"dm-prof-1\"}\n" {
		t.Fatalf("dm by profile failed: %d %s %v", dmRec.Code, dmRec.Body.String(), dmReq)
	}
}

func TestMemberBodyAndResponseLimits(t *testing.T) {
	bigPhoto := makeValidAvatarPhoto(t)
	manyProfiles := make([]map[string]any, 0, 14)
	for i := 0; i < 14; i++ {
		manyProfiles = append(manyProfiles, map[string]any{
			"id":         "p" + string(rune('a'+i)),
			"handle":     "bot-000001",
			"name":       "Bot",
			"avatar":     bigPhoto,
			"agent_kind": "claudeCode",
			"persona":    strings.Repeat("x", 10000),
		})
	}
	// Make photo payload push total past 960 KiB using valid high-entropy 160x160 JPEGs.
	noisy := image.NewRGBA(image.Rect(0, 0, 160, 160))
	var seed uint32 = 0x9e3779b9
	nextByte := func() uint8 {
		seed ^= seed << 13
		seed ^= seed >> 17
		seed ^= seed << 5
		return uint8(seed)
	}
	for y := 0; y < 160; y++ {
		for x := 0; x < 160; x++ {
			noisy.Set(x, y, color.RGBA{R: nextByte(), G: nextByte(), B: nextByte(), A: 255})
		}
	}
	var noisyBuf bytes.Buffer
	if err := jpeg.Encode(&noisyBuf, noisy, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatalf("jpeg.Encode noisy: %v", err)
	}
	noisyPhoto := "photo:" + base64.StdEncoding.EncodeToString(noisyBuf.Bytes())
	if safeAvatar(noisyPhoto) != noisyPhoto {
		t.Fatalf("noisy photo not accepted by safeAvatar (len=%d)", len(noisyPhoto))
	}
	for i := 0; i < 40; i++ {
		manyProfiles = append(manyProfiles, map[string]any{
			"id":         "np" + string(rune('a'+(i%26))) + string(rune('0'+(i/26))),
			"handle":     "bot-000002",
			"name":       "Bot",
			"avatar":     noisyPhoto,
			"agent_kind": "claudeCode",
		})
	}

	server, _ := newBridgeWithIPC(t, func(method string, _ json.RawMessage) (any, error) {
		if method == protocol.MethodChannelsProfilesList {
			return manyProfiles, nil
		}
		return nil, protocol.Errorf(protocol.CodeMethodNotFound, "unexpected %s", method)
	})

	// Request body > 1 MiB returns 413.
	tooBigBody := `{"name":"Big","agent_kind":"claudeCode","persona":"` + strings.Repeat("a", DefaultMaxMemberBodyBytes) + `"}`
	assertError(t, request(server, http.MethodPost, "/v1/profiles/save", tooBigBody, nil), http.StatusRequestEntityTooLarge)

	// List response strips photo: avatars to stay under 960 KiB.
	rec := request(server, http.MethodGet, "/v1/profiles", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/profiles status = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(rec.Body.Bytes()) > maxMemberResponseBytes {
		t.Fatalf("response exceeded budget: %d > %d", len(rec.Body.Bytes()), maxMemberResponseBytes)
	}
	if strings.Contains(rec.Body.String(), `"photo:`) {
		t.Fatalf("expected photo avatars stripped when response exceeded budget")
	}
}
