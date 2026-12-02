package remotecache

import (
	"path/filepath"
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
