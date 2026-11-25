package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// TestSaveFormatsAndOrganizesImportsLive drives a real language server through
// the save path: the file on disk must come back with its import added and its
// text formatted, which is what ⌘S and the autosave tick ask for.
func TestSaveFormatsAndOrganizesImportsLive(t *testing.T) {
	if os.Getenv("CODEBAY_LIVE_LSP") == "" {
		t.Skip("set CODEBAY_LIVE_LSP=1")
	}
	gopls, err := exec.LookPath("gopls")
	if err != nil {
		t.Skipf("no gopls: %v", err)
	}
	nl := string([]byte{10})
	tabStop := string([]byte{9})
	quote := string([]byte{34})
	source := "package main" + nl + nl + "func main() {" + nl + tabStop + "fmt.Println( " + quote + "hi" + quote + " )" + nl + "}" + nl
	want := "package main" + nl + nl + "import " + quote + "fmt" + quote + nl + nl + "func main() {" + nl + tabStop + "fmt.Println(" + quote + "hi" + quote + ")" + nl + "}" + nl

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module probe"+nl+nl+"go 1.22"+nl), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}

	client, err := lsp.Start(gopls, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	rootURI := lsp.DocumentURI(dir)
	uri := lsp.DocumentURI(filepath.Join(dir, "main.go"))
	client.SetRootURI(rootURI)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx, lsp.InitializeParams{
		ProcessID:        os.Getpid(),
		ClientInfo:       lsp.ClientInfo{Name: "CodeBay", Version: "test"},
		RootPath:         dir,
		RootURI:          rootURI,
		WorkspaceFolders: []lsp.WorkspaceFolder{{URI: rootURI, Name: filepath.Base(dir)}},
		// The same code action announcement the app sends, or gopls answers a
		// Command that carries no edit.
		Capabilities: lsp.ClientCapabilities{"textDocument": map[string]any{
			"codeAction": map[string]any{
				"dynamicRegistration": false,
				"codeActionLiteralSupport": map[string]any{
					"codeActionKind": map[string]any{"valueSet": []string{"quickfix", "source.organizeImports"}},
				},
			},
			"formatting": map[string]any{"dynamicRegistration": false},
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

	// The buffer is one edit away from what the file holds, so the save has
	// something to write.
	state := &editor.State{Buffer: editor.NewBuffer("")}
	state.Insert(source)
	tab := &readerTab{
		state:        state,
		path:         "main.go",
		projectID:    "probe",
		lspURI:       uri,
		lspOpen:      true,
		lspVersion:   1,
		lspText:      source,
		lspWorkspace: &lspWorkspace{root: dir, client: client},
	}
	app := &App{
		settingsValues: map[string]any{"editor": map[string]any{"lsp": true}},
		projectList:    []projects.Project{{ID: "probe", Name: "probe", Path: dir}},
	}
	app.saveReaderTab(tab)

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		disk, err := os.ReadFile(filepath.Join(dir, "main.go"))
		if err == nil && string(disk) == want {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	disk, _ := os.ReadFile(filepath.Join(dir, "main.go"))
	t.Fatalf("the saved file = %q, want %q", string(disk), want)
}
