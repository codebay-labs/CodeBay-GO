package sessionapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/indexdb"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const (
	p1 = "11111111-1111-1111-1111-111111111111"
	p2 = "22222222-2222-2222-2222-222222222222"
)

func newService(t *testing.T) *Service {
	t.Helper()
	store, err := indexdb.Open(filepath.Join(t.TempDir(), "i.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return New(store)
}

func seed(t *testing.T, s *Service, sessions ...agentsession.AgentSession) {
	t.Helper()
	if err := s.store.Upsert(context.Background(), sessions, "claudeCode", time.Unix(1700000000, 0)); err != nil {
		t.Fatal(err)
	}
}

func makeSession(id, project, title string, at time.Time) agentsession.AgentSession {
	u := agentsession.FileURLForPath("/tmp/" + id + ".jsonl")
	return agentsession.AgentSession{
		ID: id, Agent: agentsession.ClaudeCode, ProjectID: project,
		Title: title, LastActiveAt: at, FileURL: &u, RawMeta: map[string]string{},
	}
}

func decodeResult(t *testing.T, v any) sessionsResult {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out sessionsResult
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestListReturnsProjectSessionsNewestFirst(t *testing.T) {
	s := newService(t)
	now := time.Unix(1700000000, 0).UTC()
	seed(t, s,
		makeSession("a", p1, "older", now),
		makeSession("b", p1, "newer", now.Add(time.Minute)),
		makeSession("c", p2, "other", now),
	)
	got := decodeResult(t, must(t)(s.List(context.Background(),
		json.RawMessage(`{"project_id":"`+p1+`"}`))))
	if got.Count != 2 || got.Sessions[0].ID != "b" {
		t.Fatalf("result %+v", got)
	}
}

func TestListHonorsAgentFilterAndLimit(t *testing.T) {
	s := newService(t)
	now := time.Unix(1700000000, 0).UTC()
	other := makeSession("x", p1, "codex", now)
	other.Agent = agentsession.Codex
	seed(t, s, makeSession("a", p1, "claude", now), other)
	got := decodeResult(t, must(t)(s.List(context.Background(),
		json.RawMessage(`{"project_id":"`+p1+`","agents":["codex"],"limit":5}`))))
	if got.Count != 1 || got.Sessions[0].ID != "x" {
		t.Fatalf("filter result %+v", got)
	}
}

func TestListRequiresProject(t *testing.T) {
	s := newService(t)
	_, err := s.List(context.Background(), json.RawMessage(`{}`))
	assertCode(t, err, protocol.CodeInvalidParams)
}

func TestSearchRequiresQuery(t *testing.T) {
	s := newService(t)
	_, err := s.Search(context.Background(), json.RawMessage(`{"query":"  "}`))
	assertCode(t, err, protocol.CodeInvalidParams)
}

func TestSearchFindsTitle(t *testing.T) {
	s := newService(t)
	now := time.Unix(1700000000, 0).UTC()
	seed(t, s, makeSession("a", p1, "fix login flow", now))
	got := decodeResult(t, must(t)(s.Search(context.Background(),
		json.RawMessage(`{"query":"login"}`))))
	if got.Count != 1 || got.Sessions[0].ID != "a" {
		t.Fatalf("search result %+v", got)
	}
}

func TestMalformedParams(t *testing.T) {
	s := newService(t)
	_, err := s.List(context.Background(), json.RawMessage(`"not an object"`))
	assertCode(t, err, protocol.CodeInvalidParams)
}

func TestStatusReportsWriter(t *testing.T) {
	s := newService(t)
	got, err := s.Status(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	m, ok := got.(map[string]any)
	if !ok || m["writer"] != "go" {
		t.Fatalf("status %+v", got)
	}
}

func assertCode(t *testing.T, err error, code string) {
	t.Helper()
	var coded *protocol.Error
	if !asError(err, &coded) || coded.Code != code {
		t.Fatalf("want code %s, got %v", code, err)
	}
}

func asError(err error, target **protocol.Error) bool {
	for err != nil {
		if e, ok := err.(*protocol.Error); ok {
			*target = e
			return true
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapper.Unwrap()
	}
	return false
}

func must(t *testing.T) func(any, error) any {
	return func(v any, err error) any {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func TestArchiveMovesTheRowOut(t *testing.T) {
	s := newService(t)
	now := time.Unix(1700000000, 0).UTC()
	session := makeSession("a", p1, "keep me", now)
	seed(t, s, session)
	if _, err := s.Archive(context.Background(), json.RawMessage(`{"project_id":"`+p1+`","id":"a"}`)); err != nil {
		t.Fatal(err)
	}
	rows, err := s.store.Load(context.Background(), p1, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("row still live: %+v", rows)
	}
	archived, err := s.store.ArchivedStableIDs(context.Background())
	if err != nil || len(archived) != 1 {
		t.Fatalf("archived %v err %v", archived, err)
	}
}

func TestArchiveUnknownSessionIsInvalid(t *testing.T) {
	s := newService(t)
	_, err := s.Archive(context.Background(), json.RawMessage(`{"project_id":"p","id":"nope"}`))
	if err == nil {
		t.Fatal("expected an error")
	}
}
