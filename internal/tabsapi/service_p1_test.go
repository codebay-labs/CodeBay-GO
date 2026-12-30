package tabsapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/tabs"
)

func newRecordingService(t *testing.T) (*Service, *[]map[string]any, *[]string) {
	t.Helper()
	svc := New(tabs.Open(filepath.Join(t.TempDir(), "terminal-tabs.json")))
	var kinds []string
	var payloads []map[string]any
	svc.SetBroadcast(func(kind string, payload any) {
		kinds = append(kinds, kind)
		m, _ := payload.(map[string]any)
		payloads = append(payloads, m)
	})
	return svc, &payloads, &kinds
}

func TestTabMutationsBroadcastTabsChanged(t *testing.T) {
	s, payloads, kinds := newRecordingService(t)
	ctx := context.Background()
	id := "11111111-1111-1111-1111-111111111111"
	if _, err := s.Save(ctx, json.RawMessage(`{"workspace":"/tmp/ws","tabs":[{"id":"`+id+`","projectID":"22222222-2222-2222-2222-222222222222","number":1,"order":1}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reorder(ctx, json.RawMessage(`{"ids":["`+id+`"]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RemoveWorkspace(ctx, json.RawMessage(`{"workspace":"/tmp/ws"}`)); err != nil {
		t.Fatal(err)
	}
	if len(*kinds) != 3 {
		t.Fatalf("broadcast count = %d, want 3", len(*kinds))
	}
	for i, kind := range *kinds {
		if kind != protocol.EventTabsChanged {
			t.Fatalf("event %d kind = %q, want %q", i, kind, protocol.EventTabsChanged)
		}
		if got := (*payloads)[i]; !reflect.DeepEqual(got, map[string]any{}) {
			t.Fatalf("event %d payload = %#v, want empty object", i, got)
		}
	}
}

func TestTabRejectedCallsDoNotBroadcast(t *testing.T) {
	s, payloads, kinds := newRecordingService(t)
	ctx := context.Background()
	if _, err := s.Save(ctx, json.RawMessage(`{"tabs":[]}`)); err == nil {
		t.Fatal("expected invalid params")
	}
	if _, err := s.Reorder(ctx, json.RawMessage(`{"ids":[]}`)); err == nil {
		t.Fatal("expected invalid params")
	}
	if _, err := s.RemoveWorkspace(ctx, json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected invalid params")
	}
	if len(*kinds) != 0 || len(*payloads) != 0 {
		t.Fatalf("rejected calls broadcast %d events", len(*kinds))
	}
}
