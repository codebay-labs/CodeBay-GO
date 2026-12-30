package projectsapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type capturedEvent struct {
	kind    string
	payload map[string]any
}

// newRecordingService wires a service whose broadcast sink records each event
// so assertions cover both the store and the wire payload.
func newRecordingService(t *testing.T) (*Service, *projects.Store, *[]capturedEvent) {
	t.Helper()
	store := projects.Open(filepath.Join(t.TempDir(), "projects.json"))
	events := &[]capturedEvent{}
	svc := New(store, nil)
	svc.SetBroadcast(func(kind string, payload any) {
		m, _ := payload.(map[string]any)
		*events = append(*events, capturedEvent{kind: kind, payload: m})
	})
	return svc, store, events
}

func TestAddCarriesRemoteSharingMirrorGitReposAndGroup(t *testing.T) {
	svc, store, events := newRecordingService(t)
	body := json.RawMessage(`{
		"id":"p1","name":"api","path":"/tmp/api",
		"remote":"dev-server","shared":true,"mirror":"/tmp/api-mirror",
		"git_repos":[" services/api ","","services/api","web"],
		"group_path":"/tmp"
	}`)
	if _, err := svc.Add(context.Background(), body); err != nil {
		t.Fatal(err)
	}
	list, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("loaded %d projects, want 1", len(list))
	}
	p := list[0]
	if p.Remote != "dev-server" || !p.Shared || p.LocalMirror != "/tmp/api-mirror" {
		t.Fatalf("remote/sharing/mirror not stored: %+v", p)
	}
	if !reflect.DeepEqual(p.GitRepos, []string{"services/api", "web"}) {
		t.Fatalf("gitRepos = %v, want normalized list", p.GitRepos)
	}
	if p.GroupPath == nil || *p.GroupPath != "/tmp" {
		t.Fatalf("groupPath = %v, want /tmp", p.GroupPath)
	}
	if len(*events) != 1 || (*events)[0].kind != protocol.EventProjectsChanged {
		t.Fatalf("events = %+v, want one projects.changed", *events)
	}
	if got := (*events)[0].payload; !reflect.DeepEqual(got, map[string]any{"id": "p1", "action": "add"}) {
		t.Fatalf("add payload = %#v", got)
	}
}

func TestAddDuplicateIDStaysNoOp(t *testing.T) {
	svc, store, _ := newRecordingService(t)
	ctx := context.Background()
	if _, err := svc.Add(ctx, json.RawMessage(`{"id":"p1","name":"first","path":"/tmp/first"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Add(ctx, json.RawMessage(`{"id":"p1","name":"second","path":"/tmp/second"}`)); err != nil {
		t.Fatalf("duplicate add failed: %v", err)
	}
	list, _ := store.Load()
	if len(list) != 1 || list[0].Name != "first" || list[0].Path != "/tmp/first" {
		t.Fatalf("duplicate add mutated list: %+v", list)
	}
}

func TestEveryMutatingProjectBroadcastsItsAction(t *testing.T) {
	svc, _, events := newRecordingService(t)
	ctx := context.Background()
	steps := []struct {
		params json.RawMessage
		action string
	}{
		{json.RawMessage(`{"id":"p1","name":"api","path":"/tmp/api"}`), "add"},
		{json.RawMessage(`{"id":"p1","name":"api2"}`), "rename"},
		{json.RawMessage(`{"id":"p1","path":"/tmp/api2"}`), "relocate"},
		{json.RawMessage(`{"id":"p1","at":"2026-10-21T10:00:00Z"}`), "touch"},
		{json.RawMessage(`{"id":"p1","group_path":"/tmp"}`), "setGroupPath"},
		{json.RawMessage(`{"id":"p1","remote":"dev-server"}`), "setRemote"},
		{json.RawMessage(`{"id":"p1","shared":true,"mirror":"/tmp/api-mirror"}`), "setSharing"},
		{json.RawMessage(`{"id":"p1","git_repos":["api"]}`), "setGitRepos"},
		{json.RawMessage(`{"id":"p1"}`), "remove"},
	}
	handlers := map[string]func(context.Context, json.RawMessage) (any, error){
		"add": svc.Add, "rename": svc.Rename, "relocate": svc.Relocate, "touch": svc.Touch,
		"setGroupPath": svc.SetGroupPath, "setRemote": svc.SetRemote,
		"setSharing": svc.SetSharing, "setGitRepos": svc.SetGitRepos, "remove": svc.Remove,
	}
	for i, step := range steps {
		if _, err := handlers[step.action](ctx, step.params); err != nil {
			t.Fatalf("step %d (%s): %v", i, step.action, err)
		}
	}
	if len(*events) != len(steps) {
		t.Fatalf("broadcast count = %d, want %d: %+v", len(*events), len(steps), *events)
	}
	for i, step := range steps {
		ev := (*events)[i]
		if ev.kind != protocol.EventProjectsChanged {
			t.Fatalf("event %d kind = %q, want %q", i, ev.kind, protocol.EventProjectsChanged)
		}
		want := map[string]any{"id": "p1", "action": step.action}
		if !reflect.DeepEqual(ev.payload, want) {
			t.Fatalf("event %d payload = %#v, want %#v", i, ev.payload, want)
		}
	}
}

func TestProjectSettersPersistAndEchoTheirFields(t *testing.T) {
	svc, store, _ := newRecordingService(t)
	ctx := context.Background()
	if _, err := svc.Add(ctx, json.RawMessage(`{"id":"p1","name":"api","path":"/tmp/api"}`)); err != nil {
		t.Fatal(err)
	}
	got, err := svc.SetRemote(ctx, json.RawMessage(`{"id":"p1","remote":"dev-server"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]any{"id": "p1", "remote": "dev-server"}) {
		t.Fatalf("setRemote result = %#v", got)
	}
	got, err = svc.SetSharing(ctx, json.RawMessage(`{"id":"p1","shared":true,"mirror":"/tmp/api-mirror"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]any{"id": "p1", "shared": true, "mirror": "/tmp/api-mirror"}) {
		t.Fatalf("setSharing result = %#v", got)
	}
	got, err = svc.SetGitRepos(ctx, json.RawMessage(`{"id":"p1","git_repos":[" api ","","api","web"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]any{"id": "p1", "git_repos": []string{"api", "web"}}) {
		t.Fatalf("setGitRepos result = %#v", got)
	}
	list, _ := store.Load()
	if list[0].Remote != "dev-server" || !list[0].Shared || list[0].LocalMirror != "/tmp/api-mirror" {
		t.Fatalf("sharing did not persist: %+v", list[0])
	}
	if !reflect.DeepEqual(list[0].GitRepos, []string{"api", "web"}) {
		t.Fatalf("gitRepos = %v", list[0].GitRepos)
	}
	// An empty remote returns the project to the local machine; the mirror
	// folder is kept so sharing can be switched back on.
	if _, err := svc.SetRemote(ctx, json.RawMessage(`{"id":"p1","remote":""}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetGitRepos(ctx, json.RawMessage(`{"id":"p1","git_repos":[]}`)); err != nil {
		t.Fatal(err)
	}
	list, _ = store.Load()
	if list[0].Remote != "" {
		t.Fatalf("remote not cleared: %q", list[0].Remote)
	}
	if list[0].LocalMirror != "/tmp/api-mirror" {
		t.Fatalf("mirror loss on setRemote: %q", list[0].LocalMirror)
	}
	if len(list[0].GitRepos) != 0 {
		t.Fatalf("gitRepos not cleared: %v", list[0].GitRepos)
	}
}

func TestProjectSettersRejectBadParamsWithoutBroadcast(t *testing.T) {
	svc, _, events := newRecordingService(t)
	ctx := context.Background()
	if _, err := svc.Add(ctx, json.RawMessage(`{"id":"p1","name":"api","path":"/tmp/api"}`)); err != nil {
		t.Fatal(err)
	}
	*events = nil

	cases := []struct {
		name   string
		call   func(context.Context, json.RawMessage) (any, error)
		params json.RawMessage
	}{
		{"setRemote missing id", svc.SetRemote, json.RawMessage(`{"remote":"dev-server"}`)},
		{"setRemote unknown id", svc.SetRemote, json.RawMessage(`{"id":"missing","remote":"dev-server"}`)},
		{"setSharing missing id", svc.SetSharing, json.RawMessage(`{"shared":true}`)},
		{"setSharing unknown id", svc.SetSharing, json.RawMessage(`{"id":"missing","shared":true}`)},
		{"setGitRepos missing id", svc.SetGitRepos, json.RawMessage(`{"git_repos":["api"]}`)},
		{"setGitRepos unknown id", svc.SetGitRepos, json.RawMessage(`{"id":"missing","git_repos":["api"]}`)},
	}
	for _, tc := range cases {
		_, err := tc.call(ctx, tc.params)
		if err == nil {
			t.Fatalf("%s: expected error", tc.name)
		}
		apiErr, ok := err.(*protocol.Error)
		if !ok || apiErr.Code != protocol.CodeInvalidParams {
			t.Fatalf("%s: err = %#v, want invalid_params", tc.name, err)
		}
	}
	if len(*events) != 0 {
		t.Fatalf("failed calls broadcast %d events: %+v", len(*events), *events)
	}
}
