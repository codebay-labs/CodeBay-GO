package remotecache

import (
	"path/filepath"
	"reflect"
	"testing"
)

// TestCacheRoundTripAndPrefix proves the SWR cache stores, overwrites and
// drops a whole project subtree without touching its neighbours.
func TestCacheRoundTripAndPrefix(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "c.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, ok := s.Get("file", "p:a"); ok {
		t.Fatal("empty cache returned a value")
	}
	s.Put("file", "p:a", "one")
	s.Put("file", "p:b", "two")
	s.Put("file", "q:a", "other")
	s.Put("file", "p:a", "updated")
	if v, ok := s.Get("file", "p:a"); !ok || v != "updated" {
		t.Fatalf("get = %q %v", v, ok)
	}
	s.DeletePrefix("file", "p:")
	if _, ok := s.Get("file", "p:b"); ok {
		t.Fatal("prefix delete missed a key")
	}
	if v, ok := s.Get("file", "q:a"); !ok || v != "other" {
		t.Fatal("prefix delete touched another project")
	}
	var nilStore *Store
	nilStore.Put("file", "x", "y")
	if _, ok := nilStore.Get("file", "x"); ok {
		t.Fatal("nil store returned a value")
	}
}

// TestOpenEnablesWALAndBusyTimeout guards the SQLite concurrency settings that
// let the daemon and bridge share the cache database safely.
func TestOpenEnablesWALAndBusyTimeout(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "c.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var mode string
	if err := s.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
	var timeout int
	if err := s.db.QueryRow(`PRAGMA busy_timeout`).Scan(&timeout); err != nil {
		t.Fatal(err)
	}
	if timeout != 5000 {
		t.Fatalf("busy_timeout = %d, want 5000", timeout)
	}
}

// TestKeysListsOnlyRequestedTable verifies Keys is table-scoped and ordered,
// and that a nil store reads as empty.
func TestKeysListsOnlyRequestedTable(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "c.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Put("t1", "b", "2")
	s.Put("t1", "a", "1")
	s.Put("t2", "c", "3")
	if got := s.Keys("t1"); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("Keys(t1) = %v, want [a b]", got)
	}
	if got := s.Keys("missing"); len(got) != 0 {
		t.Fatalf("Keys(missing) = %v, want empty", got)
	}
	var nilStore *Store
	if got := nilStore.Keys("t1"); len(got) != 0 {
		t.Fatalf("nil Keys = %v, want empty", got)
	}
}
