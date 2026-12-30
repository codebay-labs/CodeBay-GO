package daemoncmd

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/settingsapi"
)

func phase1Call(t *testing.T, h *handler, ctx context.Context, method string, params any) json.RawMessage {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	res := callHandlerRPC(t, h, ctx, string(payload))
	if res.Error != nil {
		t.Fatalf("%s failed: %+v", method, res.Error)
	}
	return res.Result
}

// expectPhase1Event decodes the ring entry at index and asserts its type and
// JSON payload match want exactly.
func expectPhase1Event(t *testing.T, h *handler, index int, kind string, want map[string]any) {
	t.Helper()
	if index >= len(h.evRing) {
		t.Fatalf("ring has %d entries, want event at %d (%s)", len(h.evRing), index, kind)
	}
	var ev protocol.Event
	if err := json.Unmarshal(h.evRing[index].body, &ev); err != nil {
		t.Fatalf("decode event %d: %v", index, err)
	}
	if ev.Type != kind {
		t.Fatalf("event %d type = %q, want %q", index, ev.Type, kind)
	}
	var got map[string]any
	if err := json.Unmarshal(ev.Payload, &got); err != nil {
		t.Fatalf("decode event %d payload %s: %v", index, ev.Payload, err)
	}
	if want == nil {
		want = map[string]any{}
	}
	if got == nil {
		got = map[string]any{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("event %d (%s) payload = %#v, want %#v", index, kind, got, want)
	}
}

func TestPhase1BroadcastsSettingsProjectsWorkspaceTabsDiffnotes(t *testing.T) {
	h := newMetaTestHandler(t)
	localCtx := protocol.WithCaller(context.Background(), localCaller())
	base := len(h.evRing)
	step := func(method string, params any, kind string, want map[string]any) {
		t.Helper()
		phase1Call(t, h, localCtx, method, params)
		expectPhase1Event(t, h, base, kind, want)
		base++
	}

	// settings.changed fires for patch, replace and markMigrated.
	step(protocol.MethodSettingsPatch, map[string]any{"patch": map[string]any{"language": "zh-Hans"}},
		protocol.EventSettingsChanged, map[string]any{})
	step(protocol.MethodSettingsReplace, map[string]any{"settings": map[string]any{"appearance": "dark"}},
		protocol.EventSettingsChanged, map[string]any{})
	step(settingsapi.MethodMarkMigrated, map[string]any{"name": "agentOptInMigrated"},
		protocol.EventSettingsChanged, map[string]any{})

	// projects.changed carries the project id and the verb for every mutation.
	for _, stepDef := range []struct {
		method string
		params map[string]any
		action string
	}{
		{protocol.MethodProjectsAdd, map[string]any{"id": "p1", "name": "api", "path": "/tmp/api"}, "add"},
		{protocol.MethodProjectsRename, map[string]any{"id": "p1", "name": "api2"}, "rename"},
		{protocol.MethodProjectsRelocate, map[string]any{"id": "p1", "path": "/tmp/api2"}, "relocate"},
		{protocol.MethodProjectsTouch, map[string]any{"id": "p1", "at": "2026-10-21T10:00:00Z"}, "touch"},
		{protocol.MethodProjectsSetGroup, map[string]any{"id": "p1", "group_path": "/tmp"}, "setGroupPath"},
		{protocol.MethodProjectsSetRemote, map[string]any{"id": "p1", "remote": "dev-server"}, "setRemote"},
		{protocol.MethodProjectsSetSharing, map[string]any{"id": "p1", "shared": true, "mirror": "/tmp/api-mirror"}, "setSharing"},
		{protocol.MethodProjectsSetGitRepos, map[string]any{"id": "p1", "git_repos": []string{"api"}}, "setGitRepos"},
		{protocol.MethodProjectsRemove, map[string]any{"id": "p1"}, "remove"},
	} {
		step(stepDef.method, stepDef.params, protocol.EventProjectsChanged,
			map[string]any{"id": "p1", "action": stepDef.action})
	}

	// tabs.changed carries an empty payload for save, reorder and remove.
	step(protocol.MethodTabsSave, map[string]any{
		"workspace": "/tmp/ws",
		"tabs":      []map[string]any{{"id": "tab-1", "projectID": "p1", "number": 1, "order": 1}},
	}, protocol.EventTabsChanged, map[string]any{})
	step(protocol.MethodTabsReorder, map[string]any{"ids": []string{"tab-1"}},
		protocol.EventTabsChanged, map[string]any{})
	step(protocol.MethodTabsRemoveWorkspace, map[string]any{"workspace": "/tmp/ws"},
		protocol.EventTabsChanged, map[string]any{})

	// workspace.save persists and broadcasts; workspace.get reads it back.
	saved := phase1Call(t, h, localCtx, protocol.MethodWorkspaceSave, map[string]any{
		"workspace": map[string]any{"p1": map[string]any{"mode": 1, "file": "main.go"}},
	})
	expectPhase1Event(t, h, base, protocol.EventWorkspaceChanged, map[string]any{})
	base++
	var saveRes map[string]any
	if err := json.Unmarshal(saved, &saveRes); err != nil {
		t.Fatalf("decode workspace.save: %v", err)
	}
	if saveRes["saved"] != true || saveRes["count"] != float64(1) {
		t.Fatalf("workspace.save result = %#v", saveRes)
	}
	gotWorkspace := phase1Call(t, h, localCtx, protocol.MethodWorkspaceGet, map[string]any{})
	var getRes struct {
		Workspace map[string]map[string]any `json:"workspace"`
	}
	if err := json.Unmarshal(gotWorkspace, &getRes); err != nil {
		t.Fatalf("decode workspace.get: %v", err)
	}
	if getRes.Workspace["p1"]["file"] != "main.go" || getRes.Workspace["p1"]["mode"] != float64(1) {
		t.Fatalf("workspace.get = %#v", getRes.Workspace)
	}

	// diffnotes.changed carries path and action for add, delete and clear.
	added := phase1Call(t, h, localCtx, protocol.MethodDiffnotesAdd, map[string]any{
		"path": "backend/api/main.go", "side": 1, "line": 7, "text": "rename this",
	})
	expectPhase1Event(t, h, base, protocol.EventDiffnotesChanged,
		map[string]any{"path": "backend/api/main.go", "action": "add"})
	base++
	var addRes map[string]any
	if err := json.Unmarshal(added, &addRes); err != nil {
		t.Fatalf("decode diffnotes.add: %v", err)
	}
	if addRes["added"] != "backend/api/main.go" || addRes["index"] != float64(0) {
		t.Fatalf("diffnotes.add result = %#v", addRes)
	}
	step(protocol.MethodDiffnotesDelete, map[string]any{"path": "backend/api/main.go", "index": 0},
		protocol.EventDiffnotesChanged, map[string]any{"path": "backend/api/main.go", "action": "delete"})
	step(protocol.MethodDiffnotesClear, map[string]any{"path": "backend/api/main.go"},
		protocol.EventDiffnotesChanged, map[string]any{"path": "backend/api/main.go", "action": "clear"})

	if len(h.evRing) != base {
		t.Fatalf("ring has %d entries, want %d", len(h.evRing), base)
	}
}

func TestPhase1RejectedCallsDoNotBroadcast(t *testing.T) {
	h := newMetaTestHandler(t)
	localCtx := protocol.WithCaller(context.Background(), localCaller())
	base := len(h.evRing)

	cases := []struct {
		method string
		params any
	}{
		{protocol.MethodSettingsPatch, map[string]any{"patch": map[string]any{"autoScan": "yes"}}},
		{protocol.MethodSettingsReplace, map[string]any{"settings": map[string]any{}}},
		{protocol.MethodProjectsAdd, map[string]any{"id": "p1"}},
		{protocol.MethodProjectsSetRemote, map[string]any{"id": "missing", "remote": "dev-server"}},
		{protocol.MethodProjectsSetSharing, map[string]any{"id": "missing", "shared": true}},
		{protocol.MethodProjectsSetGitRepos, map[string]any{"id": "missing", "git_repos": []string{"api"}}},
		{protocol.MethodTabsSave, map[string]any{"tabs": []any{}}},
		{protocol.MethodTabsReorder, map[string]any{"ids": []string{}}},
		{protocol.MethodTabsRemoveWorkspace, map[string]any{}},
		{protocol.MethodWorkspaceSave, map[string]any{}},
		{protocol.MethodDiffnotesAdd, map[string]any{"path": "a.go", "text": "   "}},
		{protocol.MethodDiffnotesDelete, map[string]any{"path": "a.go"}},
		{protocol.MethodDiffnotesClear, map[string]any{"path": ""}},
	}
	for _, tc := range cases {
		payload, err := json.Marshal(map[string]any{"id": 1, "method": tc.method, "params": tc.params})
		if err != nil {
			t.Fatal(err)
		}
		res := callHandlerRPC(t, h, localCtx, string(payload))
		if res.Error == nil {
			t.Fatalf("%s: expected error, got %s", tc.method, res.Result)
		}
	}
	if len(h.evRing) != base {
		t.Fatalf("rejected calls appended %d events", len(h.evRing)-base)
	}
}

// TestPhase1EventsAreLocalOnlyViaPoll proves the new events reach local IPC
// subscribers but never a paired device, even one holding every read scope.
func TestPhase1EventsAreLocalOnlyViaPoll(t *testing.T) {
	h := newMetaTestHandler(t)
	localCtx := protocol.WithCaller(context.Background(), localCaller())
	phase1Call(t, h, localCtx, protocol.MethodSettingsPatch, map[string]any{"patch": map[string]any{"language": "zh-Hans"}})
	phase1Call(t, h, localCtx, protocol.MethodProjectsAdd, map[string]any{"id": "p1", "name": "api", "path": "/tmp/api"})
	phase1Call(t, h, localCtx, protocol.MethodTabsSave, map[string]any{"workspace": "/tmp/ws", "tabs": []any{}})
	phase1Call(t, h, localCtx, protocol.MethodWorkspaceSave, map[string]any{"workspace": map[string]any{}})
	phase1Call(t, h, localCtx, protocol.MethodDiffnotesAdd, map[string]any{"path": "a.go", "line": 1, "text": "n"})

	localPoll := pollEventsForTest(t, h, localCaller(), `{"since_seq":0}`)
	if len(localPoll.Events) != 5 {
		t.Fatalf("local poll saw %d events, want 5", len(localPoll.Events))
	}
	wantTypes := []string{
		protocol.EventSettingsChanged, protocol.EventProjectsChanged, protocol.EventTabsChanged,
		protocol.EventWorkspaceChanged, protocol.EventDiffnotesChanged,
	}
	for i, raw := range localPoll.Events {
		var ev protocol.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Type != wantTypes[i] {
			t.Fatalf("local event %d type = %q, want %q", i, ev.Type, wantTypes[i])
		}
	}

	paired := pollEventsForTest(t, h, pairedCaller("dev-1",
		protocol.ScopeChatRead, protocol.ScopeRuntimeRead, protocol.ScopeWorkspaceRead, protocol.ScopeTerminalUse),
		`{"since_seq":0}`)
	if len(paired.Events) != 0 {
		t.Fatalf("paired device saw local-only events: %d", len(paired.Events))
	}
}
