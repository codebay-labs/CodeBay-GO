package client

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestDependencyPurity pins internal/client to the transport contract: the SDK
// is shared by the desktop UI and future platform clients, so it must not pull
// in app UI, storage, or daemon internals.
func TestDependencyPurity(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	allowedInternal := map[string]bool{
		"github.com/codebay-labs/codebay-go/internal/ipc":        true,
		"github.com/codebay-labs/codebay-go/internal/protocol":   true,
		"github.com/codebay-labs/codebay-go/internal/channelmcp": true,
	}
	imported := map[string]bool{}
	var checked int
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, filepath.Join(".", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, spec := range file.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: bad import %s: %v", name, spec.Path.Value, err)
			}
			imported[path] = true
			if !strings.Contains(strings.Split(path, "/")[0], ".") {
				continue
			}
			if strings.HasPrefix(path, "github.com/codebay-labs/codebay-go") {
				if !allowedInternal[path] {
					t.Errorf("%s imports forbidden internal package %q", name, path)
				}
				continue
			}
			t.Errorf("%s imports non-stdlib package %q; internal/client may only use stdlib and internal/{ipc,protocol,channelmcp}", name, path)
		}
	}
	if checked == 0 {
		t.Fatal("no non-test Go files found in internal/client")
	}
	for _, banned := range []string{
		"mygo", "modernc.org/sqlite", "database/sql",
		"github.com/codebay-labs/codebay-go/internal/app",
		"github.com/codebay-labs/codebay-go/internal/daemoncmd",
		"github.com/codebay-labs/codebay-go/internal/channels",
		"github.com/codebay-labs/codebay-go/internal/chatbridge",
	} {
		if imported[banned] {
			t.Errorf("internal/client imports banned dependency %q", banned)
		}
	}
}
