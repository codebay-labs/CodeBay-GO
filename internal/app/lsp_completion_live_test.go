package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// TestReaderCompletionSendsTheTypedTextLive keeps the ordering the editor
// relies on: the completion request fires on the input event, before the
// frame's didChange, so the server must be told the newest text first or it
// answers for the old line and the caret sits past its end.
func TestReaderCompletionSendsTheTypedTextLive(t *testing.T) {
	if os.Getenv("CODEBAY_LIVE_LSP") == "" {
		t.Skip("set CODEBAY_LIVE_LSP=1")
	}
	gopls, err := exec.LookPath("gopls")
	if err != nil {
		t.Skipf("no gopls: %v", err)
	}
	nl := string([]byte{10})
	quote := string([]byte{34})
	old := "package probe" + nl + nl + "import " + quote + "time" + quote + nl + nl + "func main() {" + nl + "	var t time.Time" + nl + "	_" + nl + "}" + nl
	cur := strings.Replace(old, "	_"+nl, "	t."+nl, 1)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module probe"+nl+nl+"go 1.22"+nl), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "main.go")
	if err := os.WriteFile(path, []byte(cur), 0o644); err != nil {
		t.Fatal(err)
	}

	client, err := lsp.Start(gopls, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	root := lsp.DocumentURI(dir)
	uri := lsp.DocumentURI(path)
	client.SetRootURI(root)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx, lsp.InitializeParams{
		ProcessID:        os.Getpid(),
		ClientInfo:       lsp.ClientInfo{Name: "CodeBay", Version: "test"},
		RootPath:         dir,
		RootURI:          root,
		WorkspaceFolders: []lsp.WorkspaceFolder{{URI: root, Name: filepath.Base(dir)}},
		Capabilities: lsp.ClientCapabilities{"textDocument": map[string]any{
			"completion": map[string]any{"dynamicRegistration": false, "snippetSupport": false},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := client.Initialized(); err != nil {
		t.Fatal(err)
	}
	// The server knows the line before the dot.
	if err := client.DidOpen(uri, "go", 1, old); err != nil {
		t.Fatal(err)
	}

	// The typist has just turned the blank line into "t.": the buffer is one
	// version ahead of the document the server holds.
	state := &editor.State{Buffer: editor.NewBuffer(old)}
	at := strings.Index(old, "	_")
	state.Select(at+1, at+2)
	state.Insert("t.")
	off := strings.Index(cur, "	t.") + 3
	state.Select(off, off)
	if got := state.Buffer.String(); got != cur {
		t.Fatalf("buffer = %q, want %q", got, cur)
	}
	tab := &readerTab{
		state:        state,
		path:         path,
		lspURI:       uri,
		lspOpen:      true,
		lspVersion:   state.Buffer.Version() - 1,
		lspText:      old,
		lspWorkspace: &lspWorkspace{root: dir, client: client},
	}
	a := &App{settingsValues: map[string]any{"editor": map[string]any{"lsp": true}}}
	a.readerCompletion(tab, state, editor.CompletionRequest{Offset: off, Prefix: "", Version: state.Buffer.Version()})

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if state.CompletionMenuOpen() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("the list never opened: the server still holds the text before the dot")
}

// TestUnimportedPackageComesWithItsImportLive pins what gopls answers for a
// member of a package the file does not import: an additional edit that writes
// the import, which the editor applies with the word.
func TestUnimportedPackageComesWithItsImportLive(t *testing.T) {
	if os.Getenv("CODEBAY_LIVE_LSP") == "" {
		t.Skip("set CODEBAY_LIVE_LSP=1")
	}
	gopls, err := exec.LookPath("gopls")
	if err != nil {
		t.Skipf("no gopls: %v", err)
	}
	nl := string([]byte{10})
	quote := string([]byte{34})
	source := "package main" + nl + nl + "func main() {" + nl + "	fmt." + nl + "}" + nl
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module probe"+nl+nl+"go 1.22"+nl), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "main.go")
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	client, err := lsp.Start(gopls, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	root := lsp.DocumentURI(dir)
	uri := lsp.DocumentURI(path)
	client.SetRootURI(root)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx, lsp.InitializeParams{
		ProcessID:        os.Getpid(),
		ClientInfo:       lsp.ClientInfo{Name: "CodeBay", Version: "test"},
		RootPath:         dir,
		RootURI:          root,
		WorkspaceFolders: []lsp.WorkspaceFolder{{URI: root, Name: filepath.Base(dir)}},
		Capabilities: lsp.ClientCapabilities{"textDocument": map[string]any{
			"completion": map[string]any{
				"dynamicRegistration": false,
				"snippetSupport":      false,
				"documentationFormat": []string{"markdown", "plaintext"},
			},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := client.Initialized(); err != nil {
		t.Fatal(err)
	}
	if err := client.DidOpen(uri, "go", 1, source); err != nil {
		t.Fatal(err)
	}
	at := lsp.PositionAt(source, strings.Index(source, "fmt.")+len("fmt."))
	items, err := client.Completion(ctx, uri, at)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if len(item.AdditionalTextEdits) == 0 {
			continue
		}
		edits := completionEdits(source, item.AdditionalTextEdits)
		if len(edits) == 0 {
			t.Fatalf("%s: no edit after mapping", item.Label)
		}
		imported := false
		for _, edit := range edits {
			if strings.Contains(edit.Text, quote+"fmt"+quote) {
				imported = true
			}
		}
		if !imported {
			t.Fatalf("%s is offered with edits that import nothing: %+v", item.Label, edits)
		}
		return
	}
	t.Fatalf("%d items, none with the import fmt needs", len(items))
}
