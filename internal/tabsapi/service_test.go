package tabsapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/tabs"
)

func newService(t *testing.T) *Service {
	t.Helper()
	return New(tabs.Open(filepath.Join(t.TempDir(), "terminal-tabs.json")))
}

func TestSaveListReorder(t *testing.T) {
	s := newService(t)
	id := "11111111-1111-1111-1111-111111111111"
	body := json.RawMessage(`{"workspace":"/tmp/ws","tabs":[{"id":"` + id + `","projectID":"22222222-2222-2222-2222-222222222222","number":1,"order":1}]}`)
	if _, err := s.Save(context.Background(), body); err != nil {
		t.Fatal(err)
	}
	got, err := s.List(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.(map[string]any)["count"] != 1 {
		t.Fatalf("list %+v", got)
	}
	if _, err := s.Reorder(context.Background(), json.RawMessage(`{"ids":["`+id+`"]}`)); err != nil {
		t.Fatal(err)
	}
}

func TestSaveRequiresWorkspace(t *testing.T) {
	s := newService(t)
	if _, err := s.Save(context.Background(), json.RawMessage(`{"tabs":[]}`)); err == nil {
		t.Fatal("expected invalid params")
	}
}

func TestReorderRequiresIDs(t *testing.T) {
	s := newService(t)
	if _, err := s.Reorder(context.Background(), json.RawMessage(`{"ids":[]}`)); err == nil {
		t.Fatal("expected invalid params")
	}
}

func TestRemoveWorkspaceDropsStrip(t *testing.T) {
	s := newService(t)
	id := "11111111-1111-1111-1111-111111111111"
	body := json.RawMessage(`{"workspace":"/tmp/ws","tabs":[{"id":"` + id + `","projectID":"22222222-2222-2222-2222-222222222222","number":1,"order":1}]}`)
	if _, err := s.Save(context.Background(), body); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RemoveWorkspace(context.Background(), json.RawMessage(`{"workspace":"/tmp/ws"}`)); err != nil {
		t.Fatal(err)
	}
	got, _ := s.List(context.Background(), nil)
	if got.(map[string]any)["count"] != 0 {
		t.Fatalf("strip survived: %+v", got)
	}
}
