package workspaceapi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	apiErr, ok := err.(*protocol.Error)
	if !ok || apiErr.Code != code {
		t.Fatalf("err = %#v, want code %q", err, code)
	}
}

func newRecordingService(t *testing.T) (*Service, *workspace.Store, string, *[]capturedEvent) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "workspace-state.json")
	store := workspace.Open(path)
	events := &[]capturedEvent{}
	svc := New(store)
	svc.SetBroadcast(func(kind string, payload any) {
		m, _ := payload.(map[string]any)
		*events = append(*events, capturedEvent{kind: kind, payload: m})
	})
	return svc, store, path, events
}

type capturedEvent struct {
	kind    string
	payload map[string]any
}

func TestGetDefaultsToEmptyWorkspace(t *testing.T) {
	svc, _, _, _ := newRecordingService(t)
	got, err := svc.Get(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	m := got.(map[string]any)
	states, ok := m["workspace"].(workspace.States)
	if !ok || len(states) != 0 {
		t.Fatalf("get = %#v, want empty States", got)
	}
}

func TestSaveAndGetRoundTrip(t *testing.T) {
	svc, _, path, events := newRecordingService(t)
	states := workspace.States{
		"p1": {
			ChannelID: "c1", TopicID: "t1", Mode: workspace.Code,
			File: "main.go", Open: []string{"main.go", "util.go"}, Tab: "editor",
			DockCollapsed: true, DockWidth: 320.5,
			Diff: "main.go", DiffArea: 1, GitPane: 2,
		},
	}
	params, err := json.Marshal(map[string]any{"workspace": states})
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.Save(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]any{"saved": true, "count": 1}) {
		t.Fatalf("save result = %#v", got)
	}
	if len(*events) != 1 || (*events)[0].kind != protocol.EventWorkspaceChanged {
		t.Fatalf("events = %+v, want one workspace.changed", *events)
	}
	if !reflect.DeepEqual((*events)[0].payload, map[string]any{}) {
		t.Fatalf("workspace.changed payload = %#v, want empty object", (*events)[0].payload)
	}

	// A fresh store on the same path proves the state reached disk.
	reloaded, err := workspace.Open(path).Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reloaded, states) {
		t.Fatalf("on-disk states = %+v, want %+v", reloaded, states)
	}
	res, err := svc.Get(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotStates := res.(map[string]any)["workspace"].(workspace.States); !reflect.DeepEqual(gotStates, states) {
		t.Fatalf("get after save = %+v, want %+v", gotStates, states)
	}
}

func TestSaveAcceptsEmptyWorkspace(t *testing.T) {
	svc, _, _, _ := newRecordingService(t)
	got, err := svc.Save(context.Background(), json.RawMessage(`{"workspace":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]any{"saved": true, "count": 0}) {
		t.Fatalf("save empty = %#v", got)
	}
}

func TestSaveRequiresWorkspaceField(t *testing.T) {
	svc, _, _, events := newRecordingService(t)
	for _, raw := range []json.RawMessage{
		nil, json.RawMessage(`null`), json.RawMessage(`{}`), json.RawMessage(`{"workspace":null}`),
		json.RawMessage(`{"workspace":"bad"}`), json.RawMessage(`{`),
	} {
		_, err := svc.Save(context.Background(), raw)
		if err == nil {
			t.Fatalf("params %q: expected invalid params", raw)
		}
		wantCode(t, err, protocol.CodeInvalidParams)
	}
	if len(*events) != 0 {
		t.Fatalf("rejected saves broadcast %d events", len(*events))
	}
}

func TestGetSurfacesStoreError(t *testing.T) {
	svc, _, _, _ := newRecordingService(t)
	dir := t.TempDir()
	corruptPath := filepath.Join(dir, "workspace-state.json")
	if err := os.WriteFile(corruptPath, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	corrupt := New(workspace.Open(corruptPath))
	_, err := corrupt.Get(context.Background(), nil)
	if err == nil {
		t.Fatal("expected error for corrupt workspace file")
	}
	wantCode(t, err, protocol.CodeInternal)
	_ = svc
}

func authRegistry(t *testing.T) *rpc.Registry {
	t.Helper()
	path := filepath.Join(t.TempDir(), "workspace-state.json")
	svc := New(workspace.Open(path))
	reg := rpc.NewRegistry()
	reg.RegisterWithMeta(protocol.MethodWorkspaceGet, rpc.LocalOnlyMeta(false, true), svc.Get)
	reg.RegisterWithMeta(protocol.MethodWorkspaceSave, rpc.LocalOnlyMeta(true, true), svc.Save)
	reg.Use(rpc.AuthMiddleware(reg, func(deviceID string) (rpc.DeviceSnapshot, bool) {
		if deviceID != "dev-1" {
			return rpc.DeviceSnapshot{}, false
		}
		return rpc.DeviceSnapshot{
			DeviceID: "dev-1",
			Scopes:   []string{protocol.ScopeLocalAdmin, protocol.ScopeChatRead},
			ScopeRev: 1,
			Paired:   true,
		}, true
	}))
	return reg
}

func callRPC(t *testing.T, reg *rpc.Registry, ctx context.Context, method string, params any) protocol.Response {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	var resp protocol.Response
	if err := json.Unmarshal(reg.Handle(ctx, payload), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp
}

func TestWorkspaceMethodsAreLocalOnly(t *testing.T) {
	reg := authRegistry(t)
	if err := reg.ValidateAllMeta(); err != nil {
		t.Fatalf("ValidateAllMeta() = %v", err)
	}
	getMeta, ok := reg.MethodMeta(protocol.MethodWorkspaceGet)
	if !ok || !getMeta.LocalOnly || getMeta.Mutating || !getMeta.Idempotent {
		t.Fatalf("workspace.get meta = %+v, want LocalOnly non-mutating idempotent", getMeta)
	}
	saveMeta, ok := reg.MethodMeta(protocol.MethodWorkspaceSave)
	if !ok || !saveMeta.LocalOnly || !saveMeta.Mutating || !saveMeta.Idempotent {
		t.Fatalf("workspace.save meta = %+v, want LocalOnly mutating idempotent", saveMeta)
	}

	base := context.Background()
	localCtx := protocol.WithCaller(base, &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
	optionalCtx := protocol.WithCaller(base, &protocol.CallerContext{Kind: protocol.CallerOptionalToken})
	pairedCtx := protocol.WithCaller(base, &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-1",
		Scopes: []string{protocol.ScopeLocalAdmin}, ScopeRev: 1,
	})

	for _, method := range []string{protocol.MethodWorkspaceGet, protocol.MethodWorkspaceSave} {
		params := any(map[string]any{})
		if method == protocol.MethodWorkspaceSave {
			params = map[string]any{"workspace": map[string]any{}}
		}
		if resp := callRPC(t, reg, localCtx, method, params); resp.Error != nil {
			t.Fatalf("local %s failed: %+v", method, resp.Error)
		}
		for name, ctx := range map[string]context.Context{"optional-token": optionalCtx, "paired-device": pairedCtx} {
			resp := callRPC(t, reg, ctx, method, params)
			if resp.Error == nil || resp.Error.Code != protocol.CodeLocalOnly {
				t.Fatalf("%s %s = %+v, want local_only", name, method, resp.Error)
			}
		}
	}
}

func TestServiceNilBroadcastIsSafe(t *testing.T) {
	svc := New(workspace.Open(filepath.Join(t.TempDir(), "workspace-state.json")))
	if _, err := svc.Save(context.Background(), json.RawMessage(`{"workspace":{}}`)); err != nil {
		t.Fatalf("save without broadcast sink failed: %v", err)
	}
}
