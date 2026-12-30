package diffnotesapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/diffnotes"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

type capturedEvent struct {
	kind    string
	payload map[string]any
}

type serviceFixture struct {
	svc    *Service
	store  *diffnotes.Store
	path   string
	events *[]capturedEvent
	fixed  time.Time
}

func newFixture(t *testing.T) *serviceFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "diff-notes.json")
	store := diffnotes.Open(path)
	events := &[]capturedEvent{}
	svc := New(store)
	fixed := time.Date(2026, 10, 21, 10, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return fixed }
	svc.SetBroadcast(func(kind string, payload any) {
		m, _ := payload.(map[string]any)
		*events = append(*events, capturedEvent{kind: kind, payload: m})
	})
	return &serviceFixture{svc: svc, store: store, path: path, events: events, fixed: fixed}
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	apiErr, ok := err.(*protocol.Error)
	if !ok || apiErr.Code != code {
		t.Fatalf("err = %#v, want code %q", err, code)
	}
}

func listResult(t *testing.T, svc *Service, raw json.RawMessage) (map[string][]diffnotes.Note, int) {
	t.Helper()
	got, err := svc.List(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	m := got.(map[string]any)
	notes, ok := m["notes"].(map[string][]diffnotes.Note)
	if !ok {
		t.Fatalf("notes field type = %T", m["notes"])
	}
	count, ok := m["count"].(int)
	if !ok {
		t.Fatalf("count field type = %T", m["count"])
	}
	return notes, count
}

func TestListEmptyAndNilParams(t *testing.T) {
	f := newFixture(t)
	for _, raw := range []json.RawMessage{nil, json.RawMessage(`null`), json.RawMessage(`{}`), json.RawMessage(`{"paths":[]}`)} {
		notes, count := listResult(t, f.svc, raw)
		if len(notes) != 0 || count != 0 {
			t.Fatalf("params %q: notes=%+v count=%d, want empty", raw, notes, count)
		}
	}
}

func TestAddDefaultsCreatedAndPreservesText(t *testing.T) {
	f := newFixture(t)
	got, err := f.svc.Add(context.Background(), json.RawMessage(`{"path":"backend/api/main.go","side":1,"line":12,"text":"  keep surrounding spaces  "}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]any{"added": "backend/api/main.go", "index": 0}) {
		t.Fatalf("add result = %#v", got)
	}
	notes, count := listResult(t, f.svc, json.RawMessage(`{"paths":["backend/api/main.go"]}`))
	if count != 1 {
		t.Fatalf("count = %d, want 1", count)
	}
	n := notes["backend/api/main.go"][0]
	if n.Path != "backend/api/main.go" || n.Side != 1 || n.Line != 12 || n.Text != "  keep surrounding spaces  " {
		t.Fatalf("stored note = %+v", n)
	}
	if !n.Created.Equal(f.fixed) {
		t.Fatalf("created = %v, want %v", n.Created, f.fixed)
	}
	if len(*f.events) != 1 {
		t.Fatalf("events = %+v, want 1", *f.events)
	}
	ev := (*f.events)[0]
	if ev.kind != protocol.EventDiffnotesChanged {
		t.Fatalf("event kind = %q, want %q", ev.kind, protocol.EventDiffnotesChanged)
	}
	if !reflect.DeepEqual(ev.payload, map[string]any{"path": "backend/api/main.go", "action": "add"}) {
		t.Fatalf("add payload = %#v", ev.payload)
	}

	// A second add to the same path gets the next index.
	got, err = f.svc.Add(context.Background(), json.RawMessage(`{"path":"backend/api/main.go","side":0,"line":3,"text":"second"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got.(map[string]any)["index"] != 1 {
		t.Fatalf("second index = %#v, want 1", got)
	}
}

func TestAddExplicitCreatedNormalizesToUTC(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.Add(context.Background(), json.RawMessage(`{"path":"a.go","side":-1,"line":0,"text":"n","created":"2026-10-21T12:00:00+08:00"}`)); err != nil {
		t.Fatal(err)
	}
	notes, _ := listResult(t, f.svc, nil)
	want := time.Date(2026, 10, 21, 4, 0, 0, 0, time.UTC)
	if got := notes["a.go"][0].Created; !got.Equal(want) {
		t.Fatalf("created = %v, want %v", got, want)
	}
}

func TestAddValidationRejectsWithoutBroadcast(t *testing.T) {
	f := newFixture(t)
	cases := []json.RawMessage{
		nil,
		json.RawMessage(`null`),
		json.RawMessage(`{`),
		json.RawMessage(`{"text":"missing path"}`),
		json.RawMessage(`{"path":"a.go"}`),
		json.RawMessage(`{"path":"a.go","text":"   "}`),
		json.RawMessage(`{"path":"a.go","text":"n","created":"yesterday"}`),
	}
	for _, raw := range cases {
		_, err := f.svc.Add(context.Background(), raw)
		if err == nil {
			t.Fatalf("params %q: expected invalid params", raw)
		}
		wantCode(t, err, protocol.CodeInvalidParams)
	}
	if len(*f.events) != 0 {
		t.Fatalf("rejected adds broadcast %d events", len(*f.events))
	}
	notes, _ := listResult(t, f.svc, nil)
	if len(notes) != 0 {
		t.Fatalf("rejected adds persisted notes: %+v", notes)
	}
}

func TestListFiltersPaths(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, body := range []string{
		`{"path":"a.go","line":1,"text":"a1"}`,
		`{"path":"a.go","line":2,"text":"a2"}`,
		`{"path":"b.go","line":1,"text":"b1"}`,
		`{"path":"c.go","line":1,"text":"c1"}`,
	} {
		if _, err := f.svc.Add(ctx, json.RawMessage(body)); err != nil {
			t.Fatal(err)
		}
	}
	all, count := listResult(t, f.svc, nil)
	if count != 4 || len(all) != 3 {
		t.Fatalf("all notes: count=%d paths=%d", count, len(all))
	}
	filtered, count := listResult(t, f.svc, json.RawMessage(`{"paths":["a.go","c.go"]}`))
	if count != 3 || len(filtered) != 2 {
		t.Fatalf("filtered: count=%d paths=%d", count, len(filtered))
	}
	if _, ok := filtered["b.go"]; ok {
		t.Fatalf("b.go leaked into filter: %+v", filtered)
	}
	if len(filtered["a.go"]) != 2 || len(filtered["c.go"]) != 1 {
		t.Fatalf("filtered notes = %+v", filtered)
	}
	none, count := listResult(t, f.svc, json.RawMessage(`{"paths":["missing.go"]}`))
	if count != 0 || len(none) != 0 {
		t.Fatalf("missing filter = %+v count=%d", none, count)
	}
	// Unknown top-level fields are ignored; params remain backwards compatible.
	allAgain, count := listResult(t, f.svc, json.RawMessage(`{"paths":null,"extra":true}`))
	if count != 4 || len(allAgain) != 3 {
		t.Fatalf("null paths = %+v count=%d", allAgain, count)
	}
}

func TestDeleteAndClear(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, body := range []string{
		`{"path":"a.go","line":1,"text":"one"}`,
		`{"path":"a.go","line":2,"text":"two"}`,
		`{"path":"b.go","line":1,"text":"keep"}`,
	} {
		if _, err := f.svc.Add(ctx, json.RawMessage(body)); err != nil {
			t.Fatal(err)
		}
	}
	*f.events = nil

	got, err := f.svc.Delete(ctx, json.RawMessage(`{"path":"a.go","index":0}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]any{"deleted": "a.go"}) {
		t.Fatalf("delete result = %#v", got)
	}
	notes, count := listResult(t, f.svc, nil)
	if count != 2 || len(notes["a.go"]) != 1 || notes["a.go"][0].Text != "two" {
		t.Fatalf("after delete: count=%d notes=%+v", count, notes)
	}
	if len(*f.events) != 1 || (*f.events)[0].kind != protocol.EventDiffnotesChanged ||
		!reflect.DeepEqual((*f.events)[0].payload, map[string]any{"path": "a.go", "action": "delete"}) {
		t.Fatalf("delete events = %+v", *f.events)
	}

	// Out-of-range indices are a store-level no-op reported as success.
	*f.events = nil
	if _, err := f.svc.Delete(ctx, json.RawMessage(`{"path":"a.go","index":9}`)); err != nil {
		t.Fatalf("out-of-range delete: %v", err)
	}
	if len(*f.events) != 1 || !reflect.DeepEqual((*f.events)[0].payload, map[string]any{"path": "a.go", "action": "delete"}) {
		t.Fatalf("out-of-range delete events = %+v", *f.events)
	}

	*f.events = nil
	got, err = f.svc.Clear(ctx, json.RawMessage(`{"path":"a.go"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]any{"cleared": "a.go"}) {
		t.Fatalf("clear result = %#v", got)
	}
	notes, count = listResult(t, f.svc, nil)
	if count != 1 || len(notes) != 1 || len(notes["b.go"]) != 1 {
		t.Fatalf("after clear: count=%d notes=%+v", count, notes)
	}
	if len(*f.events) != 1 || (*f.events)[0].kind != protocol.EventDiffnotesChanged ||
		!reflect.DeepEqual((*f.events)[0].payload, map[string]any{"path": "a.go", "action": "clear"}) {
		t.Fatalf("clear events = %+v", *f.events)
	}
}

func TestDeleteAndClearValidationRejectsWithoutBroadcast(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Add(ctx, json.RawMessage(`{"path":"a.go","line":1,"text":"one"}`)); err != nil {
		t.Fatal(err)
	}
	*f.events = nil

	deleteCases := []json.RawMessage{
		nil, json.RawMessage(`null`), json.RawMessage(`{`),
		json.RawMessage(`{"index":0}`),
		json.RawMessage(`{"path":"a.go"}`),
	}
	for _, raw := range deleteCases {
		_, err := f.svc.Delete(ctx, raw)
		if err == nil {
			t.Fatalf("delete params %q: expected invalid params", raw)
		}
		wantCode(t, err, protocol.CodeInvalidParams)
	}
	clearCases := []json.RawMessage{
		nil, json.RawMessage(`null`), json.RawMessage(`{`), json.RawMessage(`{"path":""}`),
	}
	for _, raw := range clearCases {
		_, err := f.svc.Clear(ctx, raw)
		if err == nil {
			t.Fatalf("clear params %q: expected invalid params", raw)
		}
		wantCode(t, err, protocol.CodeInvalidParams)
	}
	if len(*f.events) != 0 {
		t.Fatalf("rejected delete/clear broadcast %d events", len(*f.events))
	}
	notes, count := listResult(t, f.svc, nil)
	if count != 1 || len(notes["a.go"]) != 1 {
		t.Fatalf("rejected calls changed notes: %+v", notes)
	}
}

func TestServicePersistsAcrossStores(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Add(ctx, json.RawMessage(`{"path":"a.go","line":4,"text":"persisted"}`)); err != nil {
		t.Fatal(err)
	}
	reopened := New(diffnotes.Open(f.path))
	notes, count := listResult(t, reopened, nil)
	if count != 1 || notes["a.go"][0].Text != "persisted" {
		t.Fatalf("reopened notes = %+v count=%d", notes, count)
	}
}

func authRegistry(t *testing.T) *rpc.Registry {
	t.Helper()
	path := filepath.Join(t.TempDir(), "diff-notes.json")
	svc := New(diffnotes.Open(path))
	reg := rpc.NewRegistry()
	reg.RegisterWithMeta(protocol.MethodDiffnotesList, rpc.LocalOnlyMeta(false, true), svc.List)
	reg.RegisterWithMeta(protocol.MethodDiffnotesAdd, rpc.LocalOnlyMeta(true, false), svc.Add)
	reg.RegisterWithMeta(protocol.MethodDiffnotesDelete, rpc.LocalOnlyMeta(true, false), svc.Delete)
	reg.RegisterWithMeta(protocol.MethodDiffnotesClear, rpc.LocalOnlyMeta(true, true), svc.Clear)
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

func TestDiffnotesMethodsAreLocalOnly(t *testing.T) {
	reg := authRegistry(t)
	if err := reg.ValidateAllMeta(); err != nil {
		t.Fatalf("ValidateAllMeta() = %v", err)
	}
	wantMeta := map[string]struct {
		mutating   bool
		idempotent bool
	}{
		protocol.MethodDiffnotesList:   {false, true},
		protocol.MethodDiffnotesAdd:    {true, false},
		protocol.MethodDiffnotesDelete: {true, false},
		protocol.MethodDiffnotesClear:  {true, true},
	}
	for method, want := range wantMeta {
		meta, ok := reg.MethodMeta(method)
		if !ok || !meta.LocalOnly || meta.Public || len(meta.RequiredScopes) != 0 {
			t.Fatalf("%s meta = %+v, want LocalOnly without scopes", method, meta)
		}
		if meta.Mutating != want.mutating || meta.Idempotent != want.idempotent {
			t.Fatalf("%s meta mutating/idempotent = %v/%v, want %v/%v",
				method, meta.Mutating, meta.Idempotent, want.mutating, want.idempotent)
		}
	}

	base := context.Background()
	localCtx := protocol.WithCaller(base, &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
	optionalCtx := protocol.WithCaller(base, &protocol.CallerContext{Kind: protocol.CallerOptionalToken})
	pairedCtx := protocol.WithCaller(base, &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-1",
		Scopes: []string{protocol.ScopeLocalAdmin}, ScopeRev: 1,
	})
	// Prime one note so delete/clear target something that exists.
	if resp := callRPC(t, reg, localCtx, protocol.MethodDiffnotesAdd, map[string]any{"path": "a.go", "line": 1, "text": "seed"}); resp.Error != nil {
		t.Fatalf("local add failed: %+v", resp.Error)
	}
	params := map[string]any{
		protocol.MethodDiffnotesList:   map[string]any{},
		protocol.MethodDiffnotesAdd:    map[string]any{"path": "a.go", "line": 2, "text": "n"},
		protocol.MethodDiffnotesDelete: map[string]any{"path": "a.go", "index": 0},
		protocol.MethodDiffnotesClear:  map[string]any{"path": "a.go"},
	}
	for _, method := range []string{
		protocol.MethodDiffnotesList, protocol.MethodDiffnotesAdd,
		protocol.MethodDiffnotesDelete, protocol.MethodDiffnotesClear,
	} {
		if resp := callRPC(t, reg, localCtx, method, params[method]); resp.Error != nil {
			t.Fatalf("local %s failed: %+v", method, resp.Error)
		}
		for name, ctx := range map[string]context.Context{"optional-token": optionalCtx, "paired-device": pairedCtx} {
			resp := callRPC(t, reg, ctx, method, params[method])
			if resp.Error == nil || resp.Error.Code != protocol.CodeLocalOnly {
				t.Fatalf("%s %s = %+v, want local_only", name, method, resp.Error)
			}
		}
	}
}

func TestServiceNilBroadcastIsSafe(t *testing.T) {
	svc := New(diffnotes.Open(filepath.Join(t.TempDir(), "diff-notes.json")))
	ctx := context.Background()
	if _, err := svc.Add(ctx, json.RawMessage(`{"path":"a.go","line":1,"text":"n"}`)); err != nil {
		t.Fatalf("add without broadcast sink: %v", err)
	}
	if _, err := svc.Delete(ctx, json.RawMessage(`{"path":"a.go","index":0}`)); err != nil {
		t.Fatalf("delete without broadcast sink: %v", err)
	}
	if _, err := svc.Clear(ctx, json.RawMessage(`{"path":"a.go"}`)); err != nil {
		t.Fatalf("clear without broadcast sink: %v", err)
	}
}
