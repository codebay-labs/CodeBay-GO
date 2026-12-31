package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// fakeLSPWindowDaemon keeps one workspace across UI windows, like the daemon
// does. Every document open replays the current diagnostics snapshot.
type fakeLSPWindowDaemon struct {
	mu        sync.Mutex
	methods   []string
	opens     int
	workspace protocol.LSPWorkspaceInfo
}

func (d *fakeLSPWindowDaemon) handle(_ context.Context, method string, params, out any) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.methods = append(d.methods, method)
	switch method {
	case protocol.MethodLSPDocumentOpen:
		d.opens++
		p, _ := params.(map[string]any)
		path, _ := p["path"].(string)
		version, _ := p["version"].(int)
		res := out.(*protocol.LSPDocumentOpenResult)
		res.Workspace = d.workspace
		res.URI = lspDocumentURI(path)
		res.Path = path
		res.Version = version
		res.Diagnostics = &protocol.LSPDiagnosticsSnapshot{
			URI: res.URI, Path: path, Version: version,
			Diagnostics: []protocol.LSPDiagnostic{{
				Range:       protocol.LSPRange{Start: protocol.LSPPosition{Line: 0, Character: 8}, End: protocol.LSPPosition{Line: 0, Character: 9}},
				Severity:    1,
				Message:     "undefined: x",
				Source:      "gopls",
				StartOffset: 8,
				EndOffset:   9,
			}},
		}
		return nil
	case protocol.MethodLSPDocumentChange, protocol.MethodLSPDocumentSave, protocol.MethodLSPDocumentClose:
		return nil
	default:
		return protocol.Errorf(protocol.CodeInvalidParams, "unexpected method %s", method)
	}
}

func waitAppState(t *testing.T, a *App, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a.stateMu.Lock()
		done := cond()
		a.stateMu.Unlock()
		if done {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestLSPWindowRestartReattachesDaemonWorkspace proves a reopened window
// attaches to the daemon's existing workspace through lsp.document.open
// instead of starting another server, and that the replayed diagnostics reach
// the editor.
func TestLSPWindowRestartReattachesDaemonWorkspace(t *testing.T) {
	root := filepath.Join(t.TempDir(), "my-app")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "main.go")
	text := "package main\n\nfunc main() {}\n"
	daemon := &fakeLSPWindowDaemon{workspace: protocol.LSPWorkspaceInfo{
		Workspace: root, Root: root, SpecID: "gopls", SpecName: "gopls", State: protocol.LSPStateRunning,
	}}
	openWindow := func() (*App, *readerTab) {
		a := &App{settingsValues: map[string]any{"editor": map[string]any{"lsp": true}}}
		a.SetLocalRPC(daemon.handle)
		state := &editor.State{Buffer: editor.NewBuffer(text)}
		tab := &readerTab{path: path, state: state}
		a.readerTabs = []*readerTab{tab}
		a.readerActive = tab
		a.ensureReaderLSP(tab)
		waitAppState(t, a, "LSP document open", func() bool { return tab.lspOpen })
		return a, tab
	}
	first, tab1 := openWindow()
	if !tab1.lspWorkspace.alive() {
		t.Fatal("first window workspace is not alive")
	}
	if got := len(tab1.state.Diagnostics()); got != 1 {
		t.Fatalf("first window diagnostics = %d, want 1", got)
	}
	// A live publish at the open version reaches the tab; an older version is
	// ignored by the version gate.
	payload, err := json.Marshal(protocol.LSPDiagnosticsEvent{
		Workspace: root, URI: tab1.lspURI, Path: path, Version: tab1.lspDaemonVersion,
		Diagnostics: []protocol.LSPDiagnostic{{
			Range:       protocol.LSPRange{Start: protocol.LSPPosition{Line: 0, Character: 4}, End: protocol.LSPPosition{Line: 0, Character: 7}},
			Severity:    2,
			Message:     "unused: main",
			Source:      "gopls",
			StartOffset: 4,
			EndOffset:   7,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !first.applyLSPEvent(protocol.Event{Type: protocol.EventLSPDiagnostics, Payload: payload}) {
		t.Fatal("diagnostics event was not handled")
	}
	if diags := tab1.state.Diagnostics(); len(diags) != 1 || diags[0].Message != "unused: main" || diags[0].Start != 4 {
		t.Fatalf("live diagnostics = %+v, want one diagnostic at bytes 4-7", diags)
	}

	// A second window has an empty mirror; reopening the same file must reuse
	// the daemon workspace and replay its diagnostics.
	second, tab2 := openWindow()
	if !tab2.lspWorkspace.alive() {
		t.Fatal("second window workspace is not alive")
	}
	if got := len(tab2.state.Diagnostics()); got != 1 {
		t.Fatalf("second window diagnostics = %d, want replayed 1", got)
	}
	if tab2.lspWorkspace.workspace != root || tab2.lspWorkspace.specID != "gopls" {
		t.Fatalf("second window workspace = %+v", tab2.lspWorkspace)
	}
	if len(second.lspSpaces) != 1 {
		t.Fatalf("second window mirrors %d workspaces, want 1", len(second.lspSpaces))
	}
	daemon.mu.Lock()
	opens, methods := daemon.opens, append([]string(nil), daemon.methods...)
	daemon.mu.Unlock()
	if opens != 2 {
		t.Fatalf("lsp.document.open calls = %d, want 2", opens)
	}
	for _, method := range methods {
		if method != protocol.MethodLSPDocumentOpen {
			t.Fatalf("reopen called %s; the daemon workspace should be reused, not restarted: %v", method, methods)
		}
	}
}

// TestLSPDocumentDefinitionAndRenameThroughDaemon drives the editor client the
// way jump-to-definition and rename do: pending text is flushed first, then
// the query goes to the daemon and its wires come back as editor types.
func TestLSPDocumentDefinitionAndRenameThroughDaemon(t *testing.T) {
	uri := "file:///work/my-app/main.go"
	oldText := "package main\n\nfunc main() {}\n"
	newText := oldText + "\nvar x = 1\n"
	type call struct {
		method string
		params map[string]any
	}
	var calls []call
	a := &App{}
	a.SetLocalRPC(func(_ context.Context, method string, params, out any) error {
		rawParams, err := json.Marshal(params)
		if err != nil {
			return err
		}
		var decoded map[string]any
		if err := json.Unmarshal(rawParams, &decoded); err != nil {
			return err
		}
		calls = append(calls, call{method: method, params: decoded})
		switch method {
		case protocol.MethodLSPDocumentChange:
			res := out.(*protocol.LSPDocumentChangeResult)
			res.URI, res.Version, res.Applied = uri, 3, true
			return nil
		case protocol.MethodLSPDefinition:
			out.(*protocol.LSPLocationsResult).Locations = []protocol.LSPLocation{{
				URI:   "file:///work/my-app/other.go",
				Range: protocol.LSPRange{Start: protocol.LSPPosition{Line: 2, Character: 5}, End: protocol.LSPPosition{Line: 2, Character: 8}},
			}}
			return nil
		case protocol.MethodLSPRename:
			out.(*protocol.LSPRenameResult).Edit = protocol.LSPWorkspaceEdit{Files: []protocol.LSPFileEdits{{
				URI: uri,
				Edits: []protocol.LSPTextEdit{{
					Range:   protocol.LSPRange{Start: protocol.LSPPosition{Line: 3, Character: 4}, End: protocol.LSPPosition{Line: 3, Character: 5}},
					NewText: "renamed",
				}},
			}}}
			return nil
		default:
			return protocol.Errorf(protocol.CodeInvalidParams, "unexpected method %s", method)
		}
	})
	doc := &rpcDocument{
		app: a, workspace: "/work/my-app", path: "/work/my-app/main.go", spec: "gopls",
		text: newText, version: 3, sent: 2,
	}
	ctx := context.Background()
	position := lsp.Position{Line: 3, Character: 4}
	locations, err := doc.Definition(ctx, uri, position)
	if err != nil {
		t.Fatalf("definition: %v", err)
	}
	if len(locations) != 1 || locations[0].URI != "file:///work/my-app/other.go" || locations[0].Range.Start.Line != 2 || locations[0].Range.Start.Character != 5 {
		t.Fatalf("locations = %+v", locations)
	}
	if len(calls) != 2 || calls[0].method != protocol.MethodLSPDocumentChange || calls[1].method != protocol.MethodLSPDefinition {
		t.Fatalf("definition calls = %+v, want document.change then definition", calls)
	}
	change := calls[0].params
	if change["workspace"] != "/work/my-app" || change["path"] != "/work/my-app/main.go" || change["spec_id"] != "gopls" || change["host"] != "" {
		t.Fatalf("document.change params = %v", change)
	}
	if got := change["version"]; got != float64(3) {
		t.Fatalf("document.change version = %v, want 3", got)
	}
	if got := change["text"]; got != newText {
		t.Fatalf("document.change text = %q, want newest text", got)
	}
	def := calls[1].params
	if def["workspace"] != "/work/my-app" || def["path"] != "/work/my-app/main.go" || def["spec_id"] != "gopls" || def["host"] != "" {
		t.Fatalf("definition params = %v", def)
	}
	pos, _ := def["position"].(map[string]any)
	if pos["line"] != float64(3) || pos["character"] != float64(4) {
		t.Fatalf("definition position = %v", def["position"])
	}

	edit, err := doc.Rename(ctx, uri, position, "renamed")
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if len(calls) != 3 || calls[2].method != protocol.MethodLSPRename {
		t.Fatalf("rename calls = %+v, want one rename after the flushed document", calls)
	}
	rename := calls[2].params
	if rename["new_name"] != "renamed" || rename["workspace"] != "/work/my-app" || rename["path"] != "/work/my-app/main.go" {
		t.Fatalf("rename params = %v", rename)
	}
	edits := edit.Changes[uri]
	if len(edits) != 1 || edits[0].NewText != "renamed" || edits[0].Range.Start.Line != 3 || edits[0].Range.Start.Character != 4 {
		t.Fatalf("rename edit = %+v", edit.Changes)
	}
}
