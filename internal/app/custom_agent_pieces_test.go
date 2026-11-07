package app

import (
	"encoding/json"
	"testing"
)

// TestCustomAgentPieces covers the editor's small transforms: the id a name
// becomes, the lists a field splits into, and the storage block it reads.
func TestCustomAgentPieces(t *testing.T) {
	if got := slugForAgent("  Aider CLI!  "); got != "aider-cli" {
		t.Fatalf("slug = %q", got)
	}
	if got := slugForAgent("!!!"); got != "agent" {
		t.Fatalf("empty slug = %q", got)
	}

	watch := splitCommas(" ~/.aider/index , , ~/.aider/cache ")
	if len(watch) != 2 || watch[0] != "~/.aider/index" || watch[1] != "~/.aider/cache" {
		t.Fatalf("watch = %v", watch)
	}
	if args := splitArguments("  --model  gpt-5 "); len(args) != 2 || args[1] != "gpt-5" {
		t.Fatalf("args = %v", args)
	}

	definition := customAgent{SQLite: json.RawMessage(`{"database":"~/db.sqlite","table":"sessions","idColumn":"id","titleColumn":"title"}`)}
	store, ok := definition.sqliteStore()
	if !ok || store.Database != "~/db.sqlite" || store.Table != "sessions" || store.TitleColumn != "title" {
		t.Fatalf("store = %+v ok=%v", store, ok)
	}
	if _, ok := (customAgent{}).sqliteStore(); ok {
		t.Fatal("a definition without a database should not report one")
	}

	if got := (customAgent{AccentHex: "#10B981"}).accentOf(); got != hex(0x10B981) {
		t.Fatalf("accent = %v, want 10B981", got)
	}
	if got := (customAgent{AccentHex: "nope"}).accentOf(); got != hex(0x3B82F6) {
		t.Fatalf("fallback accent = %v, want the brand blue", got)
	}
}
