package paths

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionIndexSitsInTheDataDir(t *testing.T) {
	index := SessionIndex()
	data := DataDir()
	if filepath.Dir(index) != data {
		t.Fatalf("index %q not under %q", index, data)
	}
	if filepath.Base(index) != "session-index.sqlite" {
		t.Fatalf("index name %q", index)
	}
	for _, name := range []string{SettingsFile(), ProjectsFile(), TerminalTabsFile()} {
		if filepath.Dir(name) != data {
			t.Fatalf("%q not under %q", name, data)
		}
	}
}

func TestRPCIdempotencyDBSitsInTheDataDir(t *testing.T) {
	db := RPCIdempotencyDB()
	if filepath.Dir(db) != DataDir() {
		t.Fatalf("idempotency db %q not under data dir %q", db, DataDir())
	}
	if filepath.Base(db) != "rpc-idempotency.sqlite" {
		t.Fatalf("idempotency db name %q", filepath.Base(db))
	}
}

func TestRemoteCacheDBSitsInTheDataDir(t *testing.T) {
	db := RemoteCacheDB()
	if filepath.Dir(db) != DataDir() {
		t.Fatalf("remote cache db %q not under data dir %q", db, DataDir())
	}
	if filepath.Base(db) != "remote-cache.sqlite" {
		t.Fatalf("remote cache db name %q", filepath.Base(db))
	}
}

func TestDataDirIsAbsolute(t *testing.T) {
	if !filepath.IsAbs(DataDir()) {
		t.Fatalf("data dir %q is relative", DataDir())
	}
	if strings.HasSuffix(DataDir(), "/") {
		t.Fatalf("data dir has a trailing separator: %q", DataDir())
	}
}
